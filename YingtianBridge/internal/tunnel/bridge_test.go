package tunnel

// A true end-to-end local integration test. The tablet is simulated by a
// second user-space WG endpoint. The real project engine and production
// transport, including its pairing certificates, are used unchanged.

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"yingtian/bridge/internal/core"
	"yingtian/bridge/internal/transport"
)

type bridgeObject = map[string]any

func TestLocalBridgeWGToMCP(t *testing.T) {
	const (
		macIP  = "10.77.5.2"
		padIP  = "10.77.5.3"
		path   = "docs/报告.md"
		text   = "Test-only approved content"
		hidden = "not visible in this project"
	)
	macPrivate, macPub := keys(t)
	padPrivate, padPub := keys(t)
	macPSK, _ := keys(t)
	padPSK, _ := keys(t)
	relay := newRelay(t, map[string][2]string{macIP: {macPub, macPSK}, padIP: {padPub, padPSK}})
	mac := openTest(t, Config{Address: macIP, ClientIP: padIP, PrivateKey: macPrivate, PresharedKey: macPSK, PeerPublicKey: relay.public, Endpoint: relay.endpoint})
	pad := openTest(t, Config{Address: padIP, ClientIP: macIP, PrivateKey: padPrivate, PresharedKey: padPSK, PeerPublicKey: relay.public, Endpoint: relay.endpoint})
	listener, err := mac.Listen()
	if err != nil {
		t.Fatal(err)
	}
	id, err := transport.Pair(macIP)
	if err != nil {
		t.Fatal(err)
	}
	serverTLS, err := id.TLS(macIP)
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{path: text, "other.md": hidden} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	engine := core.New("")
	defer engine.Close()
	cfg := core.Config{DeviceName: "local-test-tablet", Projects: []core.Project{
		{ID: "fixture", Name: "测试项目", Root: root, Enabled: true, Dirs: []string{"docs"}, AllowWrite: true},
		{ID: "off", Name: "DisabledProject", Root: root, Dirs: []string{"."}},
	}}
	if err := engine.Configure(cfg, id.ClientCert); err != nil {
		t.Fatal(err)
	}
	srv := transport.Server(engine)
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve(tls.NewListener(listener, serverTLS)) }()
	defer func() {
		if err := srv.Close(); err != nil {
			t.Error(err)
		}
		if err := <-serveDone; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	}()
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(id.CA)) {
		t.Fatal("invalid temporary CA")
	}
	cert, err := tls.X509KeyPair([]byte(id.ClientCert), []byte(id.ClientKey))
	if err != nil {
		t.Fatal(err)
	}
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13},
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			// No host TCP sockets, system DNS or proxy settings can be used.
			return pad.stack.DialContextTCPAddrPort(ctx, mac.local)
		},
	}
	client := &http.Client{Transport: tr, Timeout: 4 * time.Second}
	defer client.CloseIdleConnections()
	type obj = bridgeObject
	post := func(endpoint string, data obj) obj {
		t.Helper()
		request, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest("POST", "https://"+mac.local.String()+endpoint, bytes.NewReader(request))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("MCP-Protocol-Version", "2025-11-25")
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != 200 || res.TLS == nil || res.TLS.Version != tls.VersionTLS13 {
			t.Fatal("authenticated access failed", res.StatusCode, err)
		}
		if bytes.Contains(body, []byte(root)) || bytes.Contains(body, []byte(hidden)) || bytes.Contains(body, []byte("DisabledProject")) {
			t.Fatal("response leaks out-of-scope data")
		}
		var response obj
		if err := json.Unmarshal(body, &response); err != nil {
			t.Fatal("invalid HTTPS response", err)
		}
		return response
	}
	nextID := 0
	rpc := func(method string, params obj) obj {
		t.Helper()
		nextID++
		response := post("/mcp", obj{"jsonrpc": "2.0", "method": method, "params": params, "id": nextID})
		if response["id"] != float64(nextID) {
			t.Fatal("RPC response mismatch")
		}
		return response
	}
	call := func(name string, args obj, wantError bool) string {
		t.Helper()
		response := rpc("tools/call", obj{"name": name, "arguments": args})
		result, ok := response["result"].(obj)
		if !ok || result["isError"] != wantError {
			t.Fatalf("%s response %#v", name, response)
		}
		return result["content"].([]any)[0].(obj)["text"].(string)
	}
	init := rpc("initialize", obj{"protocolVersion": "2025-11-25", "clientInfo": obj{"name": "local fixture", "version": "1.0"}, "capabilities": obj{}})
	if init["result"].(obj)["serverInfo"].(obj)["name"] != "yingtian-bridge" {
		t.Fatal("wrong server")
	}
	list := rpc("tools/list", obj{})
	var names []string
	for _, tool := range list["result"].(obj)["tools"].([]any) {
		names = append(names, tool.(obj)["name"].(string))
	}
	if !slices.Contains(names, "project_read") || !slices.Contains(names, "proposal_create") || slices.Contains(names, "approve") {
		t.Fatalf("unexpected tool list %v", names)
	}
	if !strings.Contains(call("project_list", obj{}, false), "fixture") {
		t.Fatal("missing project")
	}
	args := obj{"project": "fixture", "mode": "A", "path": path}
	if !strings.Contains(call("project_read", args, false), text) {
		t.Fatal("missing approved content")
	}
	call("project_read", obj{"project": "fixture", "path": "other.md"}, true)
	call("project_read", obj{"project": "fixture", "path": "docs/../other.md"}, true)
	call("project_read", obj{"project": "off", "path": path}, true)
	call("project_read", obj{"project": "fixture", "mode": "B", "path": path}, true)
	var proposal core.Task
	propose := obj{"project": "fixture", "path": path, "content": "proposed change", "requestId": "fixture-proposal-001"}
	if err := json.Unmarshal([]byte(call("proposal_create", propose, false)), &proposal); err != nil || proposal.ID == "" || proposal.Status != "pending" {
		t.Fatal("expected pending proposal", err)
	}
	var same core.Task
	if err := json.Unmarshal([]byte(call("proposal_create", propose, false)), &same); err != nil || same.ID != proposal.ID {
		t.Fatal("proposal retry did not deduplicate")
	}
	result := rpc("tools/call", obj{"name": "approve", "arguments": obj{"project": "fixture", "id": proposal.ID, "version": proposal.Version}})
	if result["error"] == nil {
		t.Fatal("untrusted approval reached engine")
	}
	if !strings.Contains(call("task_status", obj{"project": "fixture", "id": proposal.ID}, false), "pending") {
		t.Fatal("invalid state after rejection")
	}
	if b, err := os.ReadFile(filepath.Join(root, path)); err != nil || string(b) != text {
		t.Fatal("unapproved change applied")
	}
	if entries, err := os.ReadDir(filepath.Join(root, "docs")); err != nil || len(entries) != 1 {
		t.Fatal("files left in project")
	}
	// A second proposal uses the production isolated command runner, then
	// the separate device approval endpoint on the same TLS + WG transport.
	testSignedWrite(t, engine, &cfg, id.ClientCert, path, text, call, post)
	cfg.Projects[0].Enabled = false
	if err := engine.Configure(cfg, id.ClientCert); err != nil {
		t.Fatal(err)
	}
	call("project_read", args, true)
	if relay.packets.Load() == 0 || relay.plaintext.Load() {
		t.Fatal("application plaintext seen by relay")
	}
}

func testSignedWrite(t *testing.T, engine *core.Engine, cfg *core.Config, clientCert, path, original string,
	call func(string, bridgeObject, bool) string, post func(string, bridgeObject) bridgeObject) {
	t.Helper()
	type obj = bridgeObject
	// The reviewer is a test-only process outside the project. It consumes only
	// its supplied stdin and returns a fixed decision for the synthetic draft.
	const reviewer = `#!/bin/sh
IFS= read -r payload || [ -n "$payload" ] || exit 1
case "$payload" in
  *'"content":"reviewed change"'*'"original":"Test-only approved content"'*)
    printf '%s\n' '{"decision":"approve","text":"fixture review complete"}' ;;
  *) exit 2 ;;
esac
`
	program := filepath.Join(t.TempDir(), "fixture-review")
	if err := os.WriteFile(program, []byte(reviewer), 0500); err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Agent = core.AgentConfig{Enabled: true, Command: program}
	cfg.PadApprovalKey = base64.StdEncoding.EncodeToString(pub)
	if err := engine.Configure(*cfg, clientCert); err != nil {
		t.Fatal(err)
	}
	const change = "reviewed change"
	args := obj{"project": "fixture", "path": path, "content": change, "requestId": "fixture-reviewed-002"}
	var draft core.Task
	if err := json.Unmarshal([]byte(call("proposal_create", args, false)), &draft); err != nil || draft.Status != "reviewing" || draft.ID == "" {
		t.Fatal("review did not start", err)
	}
	ref := obj{"project": "fixture", "id": draft.ID, "version": draft.Version}
	status := func() core.Task {
		t.Helper()
		var current core.Task
		if err := json.Unmarshal([]byte(call("task_status", obj{"project": "fixture", "id": draft.ID}, false)), &current); err != nil || current.ID != draft.ID {
			t.Fatal("task_status failed", err)
		}
		return current
	}
	approved := status()
	deadline := time.Now().Add(8 * time.Second)
	for approved.Status == "reviewing" && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		approved = status()
	}
	sha := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
	if approved.Status != "approved" || approved.Version != draft.Version || approved.Review != "fixture review complete" ||
		approved.Path != path || approved.Content != change || approved.Base != sha(original) || approved.Nonce == "" ||
		approved.Deadline <= time.Now().Unix() || !strings.Contains(approved.Diff, "+"+change) {
		t.Fatalf("invalid review status %q: %s", approved.Status, approved.Error)
	}
	device := func(op string, args obj, dest any) {
		t.Helper()
		reply := post("/device", obj{"op": op, "args": args})
		if dest == nil {
			if reply["error"] == nil || reply["result"] != nil {
				t.Fatalf("device accepted invalid %s", op)
			}
			return
		}
		b, err := json.Marshal(reply["result"])
		if err != nil || reply["error"] != nil || reply["result"] == nil || json.Unmarshal(b, dest) != nil {
			t.Fatalf("device operation failed: %s", op)
		}
	}
	var challenge struct {
		Payload string
		Task    core.Task
	}
	device("challenge", ref, &challenge)
	// Independently build the exact payload the tablet displays and signs,
	// binding the confirmed file, review, nonce, deadline and authorization.
	expected := fmt.Sprintf("YTB1|%s|%d|%s|%s|%s|%s|%d|%s|%s|%s", approved.ID, approved.Version, approved.Project,
		approved.Scope, sha(approved.Diff), sha(approved.Review), approved.Deadline, approved.Nonce, sha(approved.Content), sha(approved.Base))
	if challenge.Payload != expected || !reflect.DeepEqual(challenge.Task, approved) {
		t.Fatal("device preview differs from the reviewed proposal")
	}
	sign := func(payload string) obj {
		t.Helper()
		digest := sha256.Sum256([]byte(payload))
		sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		return obj{"project": "fixture", "id": draft.ID, "version": draft.Version, "signature": base64.StdEncoding.EncodeToString(sig)}
	}
	device("signed", sign(expected+" altered"), nil)
	target := filepath.Join(cfg.Projects[0].Root, path)
	if b, err := os.ReadFile(target); err != nil || string(b) != original {
		t.Fatal("review or invalid signature modified the project")
	}
	confirm := sign(expected)
	var result core.Task
	device("signed", confirm, &result)
	if result.Status != "completed" || result.Nonce != "" || !strings.Contains(result.Receipt, sha(change)) || !reflect.DeepEqual(result, status()) {
		t.Fatal("write did not return a verifiable receipt")
	}
	beforeReplay, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	device("signed", confirm, nil)
	device("challenge", ref, nil)
	afterReplay, err := os.Stat(target)
	if err != nil || !os.SameFile(beforeReplay, afterReplay) || !reflect.DeepEqual(result, status()) {
		t.Fatal("replay changed the file or task")
	}
	var read struct{ Path, Text, SHA256 string }
	reply := call("project_read", obj{"project": "fixture", "path": path}, false)
	if json.Unmarshal([]byte(reply), &read) != nil || read.Path != path || read.Text != change || read.SHA256 != sha(change) {
		t.Fatal("MCP readback mismatch")
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != change {
		t.Fatal("disk readback mismatch")
	}
	if entries, err := os.ReadDir(filepath.Dir(target)); err != nil || len(entries) != 1 {
		t.Fatal("unexpected files left after approved write")
	}
}
