package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yingtian/bridge/internal/core"
	"yingtian/bridge/internal/downstream"
	"yingtian/bridge/internal/transport"
)

func testHome(t *testing.T) string {
	t.Helper()
	home, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Setenv("HOME", home)
	return home
}
func isolatedHost(t *testing.T, path string) *host {
	t.Helper()
	h := newHost(path)
	t.Cleanup(func() { h.stop(); h.e.Close() })
	return h
}

func controlRequest(t *testing.T, h *host, op string, args any, success bool) any {
	t.Helper()
	b, e := json.Marshal(args)
	if e != nil {
		t.Fatal(e)
	}
	v, e := h.control(cmd{ID: "demo", Op: op, Args: b})
	if (e == nil) != success {
		t.Fatalf("management %q wanted success=%t error=%v", op, success, e)
	}
	return v
}

func controlJSON(t *testing.T, v any) string {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}

// Pairing generates only temporary secrets in memory. No valid peer, UDP
// endpoint, MCP transport, model command, original Keychain or user config.
func TestControlPairingAndStop(t *testing.T) {
	home := testHome(t)
	h := isolatedHost(t, "")
	controlRequest(t, h, "start", obj{}, false)
	controlRequest(t, h, "pair", obj{"address": "203.0.113.7"}, false)
	if _, e := h.control(cmd{Op: "configure", Args: []byte(`{"projects":}`)}); e == nil {
		t.Fatal("malformed args")
	}
	controlRequest(t, h, "configure", obj{"projects": "invalid"}, false)
	controlRequest(t, h, "configure", obj{"padApprovalKey": "broken"}, false)
	key := controlRequest(t, h, "generate", obj{}, true).(obj)
	priv := key["privateKey"].(string)
	pub := key["publicKey"].(string)
	if priv == "" || pub == "" || priv == pub {
		t.Fatal("invalid key pair")
	}
	const ip = "10.81.9.4"
	pair := controlRequest(t, h, "pair", obj{"address": ip}, true).(transport.Identity)
	if pair.ClientKey == "" || pair.ServerKey == "" || pair.ClientKey == pair.ServerKey {
		t.Fatal("invalid ephemeral pairing")
	}
	cfg := config{Identity: pair}
	cfg.DeviceName = "fixture-tablet"
	cfg.Network.Address = "10.81.9.5"
	cfg.Network.PrivateKey = priv
	controlRequest(t, h, "configure", cfg, false)
	cfg.Network.Address = ip
	controlRequest(t, h, "configure", cfg, true)
	if !h.ready || h.cfg.Identity.ClientKey != "" {
		t.Fatal("client private key must remain out of configured host")
	}
	status := controlRequest(t, h, "status", obj{}, true).(obj)
	if status["publicKey"] != pub || status["running"] != false || status["deviceName"] != "fixture-tablet" {
		t.Fatal("host state mismatch")
	}
	serialized := controlJSON(t, status)
	if strings.Contains(serialized, priv) || strings.Contains(serialized, "PRIVATE KEY") || strings.Contains(serialized, "CERTIFICATE") {
		t.Fatal("secrets in status")
	}
	// Deliberately omit endpoint, WG peer and client IP. Failure precedes all IO.
	controlRequest(t, h, "start", obj{}, false)
	controlRequest(t, h, "stop", obj{}, true)
	controlRequest(t, h, "stop", obj{}, true)
	if h.srv != nil || h.wg != nil {
		t.Fatal("unexpected live server")
	}
	if e := os.MkdirAll(filepath.Join(home, ".codex"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte("[mcp_servers.synthetic]\ncommand='/unit-test/no-executable'\nenabled=false\n"), 0600); e != nil {
		t.Fatal(e)
	}
	discovered := controlRequest(t, h, "discover", obj{}, true).([]map[string]string)
	if len(discovered) != 1 || discovered[0]["id"] != "synthetic" || discovered[0]["enabled"] != "false" || strings.Contains(controlJSON(t, discovered), "no-executable") {
		t.Fatal("discovery should be metadata only")
	}
	controlRequest(t, h, "configure", obj{"stateKey": 54}, false)
	if h.ready {
		t.Fatal("invalid configuration allowed startup")
	}
	controlRequest(t, h, "start", obj{}, false)
}

func TestControlProjectAndTaskLifecycle(t *testing.T) {
	home := testHome(t)
	state := filepath.Join(home, "state", "ledger.bin")
	h := isolatedHost(t, state)
	root := filepath.Join(home, "fixture")
	if e := os.Mkdir(root, 0700); e != nil {
		t.Fatal(e)
	}
	file := filepath.Join(root, "report.md")
	if e := os.WriteFile(file, []byte("original content"), 0600); e != nil {
		t.Fatal(e)
	}
	p := core.Project{ID: "lab", Name: "人工导入", Enabled: true, Root: root, Dirs: []string{"."}, AllowWrite: true}
	stateKey := make([]byte, 32)
	rand.Read(stateKey)
	cfg := config{Config: core.Config{Projects: []core.Project{p}, StateKey: base64.StdEncoding.EncodeToString(stateKey)}}
	controlRequest(t, h, "task_heads", obj{}, false)
	controlRequest(t, h, "configure", cfg, true)
	if !strings.Contains(controlJSON(t, controlRequest(t, h, "project_list", obj{}, true)), "人工导入") {
		t.Fatal("missing configured project")
	}
	controlRequest(t, h, "project_read", obj{"project": "lab", "path": "report.md"}, true)
	controlRequest(t, h, "project_read", obj{"project": "lab", "path": "../state/ledger.bin"}, false)
	const draft = "pending proposal data"
	task := controlRequest(t, h, "propose", obj{"project": "lab", "path": "report.md", "content": draft}, true).(core.Task)
	if task.ID == "" || task.Status != "pending" || task.Content != draft || !strings.Contains(task.Diff, draft) {
		t.Fatal("proposal not retained for review")
	}
	request := obj{"id": task.ID, "version": task.Version}
	for _, op := range []string{"approve", "review", "challenge", "signed", "unknown"} {
		controlRequest(t, h, op, request, false)
	}
	heads := controlRequest(t, h, "task_heads", obj{}, true).([]core.Task)
	if len(heads) != 1 || heads[0].ID != task.ID || strings.Contains(controlJSON(t, heads), draft) || heads[0].Diff != "" || heads[0].Nonce != "" {
		t.Fatal("task heads leaked proposal body")
	}
	full := controlRequest(t, h, "get", request, true).(core.Task)
	if full.Content != draft || full.Diff != task.Diff {
		t.Fatal("metadata retrieval damaged stored proposal")
	}
	result := controlRequest(t, h, "reject", request, true).(core.Task)
	if result.Status != "rejected" || result.Version <= task.Version {
		t.Fatal("rejection was not recorded")
	}
	controlRequest(t, h, "approve", request, false)
	b, e := os.ReadFile(state)
	if e != nil || bytes.Contains(b, []byte(draft)) || len(b) < 32 {
		t.Fatal("task state was not encrypted")
	}
	restored := isolatedHost(t, state)
	wrong := cfg
	wrong.StateKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{42}, 32))
	controlRequest(t, restored, "configure", wrong, false)
	controlRequest(t, restored, "configure", cfg, true)
	if controlRequest(t, restored, "get", request, true).(core.Task).Status != "rejected" {
		t.Fatal("rejected task not restored")
	}
	// A failed reconfiguration must close the previous scope immediately.
	// Deliberately fail before the old engine configuration is replaced.
	controlRequest(t, h, "configure", obj{"projects": "invalid"}, false)
	controlRequest(t, h, "task_heads", obj{}, false)
	controlRequest(t, h, "get", request, false)
	controlRequest(t, h, "project_list", obj{}, false)
	controlRequest(t, h, "project_read", obj{"project": "lab", "path": "report.md"}, false)
	controlRequest(t, h, "status", obj{}, true)
	controlRequest(t, h, "stop", obj{}, true)
	cfg.Projects[0].Enabled = false
	controlRequest(t, h, "configure", cfg, true)
	controlRequest(t, h, "project_read", obj{"project": "lab", "path": "report.md"}, false)
	if raw, e := os.ReadFile(file); e != nil || string(raw) != "original content" {
		t.Fatal("unexpected project write")
	}
}

func TestControlNoImplicitMCPOrOAuth(t *testing.T) {
	testHome(t)
	h := isolatedHost(t, "")
	s := downstream.Service{ID: "sample", Kind: "http", URL: "https://example.invalid/mcp"}
	scm := s
	scm.ID = "scm-fixture"
	scm.Profile = "scm"
	cfg := config{Config: core.Config{Services: []downstream.Service{s, scm}}}
	controlRequest(t, h, "oauth_begin", obj{"service": scm.ID}, false)
	controlRequest(t, h, "configure", cfg, true)
	controlRequest(t, h, "tools", obj{"service": "not-registered"}, false)
	controlRequest(t, h, "oauth_begin", obj{"service": s.ID}, false)
	controlRequest(t, h, "oauth_complete", obj{"service": scm.ID, "callbackUrl": "http://127.0.0.1:11881/callback?code=fake"}, false)
	h.oauth.Lock()
	_, e := h.control(cmd{ID: "busy", Op: "oauth_refresh", Args: []byte(`{"service":"scm-fixture"}`)})
	h.oauth.Unlock()
	if e == nil {
		t.Fatal("parallel refresh permitted")
	}
	h.grants["old"] = &downstream.Authorization{}
	controlRequest(t, h, "configure", cfg, true)
	if len(h.grants) != 0 {
		t.Fatal("stale OAuth state retained across configuration")
	}
}

// Launch only this test's child path. Supply an empty temporary HOME and a
// synthetic stdin stream to test the actual private JSON-lines protocol.
func TestControlProtocolChild(t *testing.T) {
	if os.Getenv("YT_TEST_PROTOCOL_CHILD") != "1" {
		return
	}
	main()
	os.Exit(0)
}
func TestControlProtocol(t *testing.T) {
	home := testHome(t)
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	p := exec.CommandContext(ctx, exe, "-test.run=^TestControlProtocolChild$")
	p.Dir = home
	p.Env = []string{"YT_TEST_PROTOCOL_CHILD=1", "HOME=" + home, "TMPDIR=" + home}
	in, e := p.StdinPipe()
	if e != nil {
		t.Fatal(e)
	}
	out, e := p.StdoutPipe()
	if e != nil {
		t.Fatal(e)
	}
	if e = p.Start(); e != nil {
		t.Fatal(e)
	}
	defer func() {
		if p.ProcessState == nil {
			p.Process.Kill()
			p.Wait()
		}
	}()
	scan := bufio.NewScanner(out)
	for i, req := range []struct {
		raw, id string
		ok      bool
	}{
		{`not-json`, "", false},
		{`{"op":"generate"}`, "", false},
		{`{"id":"001","op":"configure","args":{}}`, "001", true},
		{`{"id":"002","op":"status"}`, "002", true},
		{`{"id":"003","op":"stop"}`, "003", true},
		{`{"id":"004","op":"tools","args":{"service":"not-registered"}}`, "004", false},
		{`{"id":"005","op":"invalid-method"}`, "005", false},
	} {
		if _, e = fmt.Fprintln(in, req.raw); e != nil {
			t.Fatal(e)
		}
		if !scan.Scan() {
			t.Fatalf("request %d: %v", i, scan.Err())
		}
		var response obj
		if json.Unmarshal(scan.Bytes(), &response) != nil || response["id"] != req.id || (response["result"] != nil) != req.ok || (response["error"] != nil) == req.ok {
			t.Fatalf("malformed reply for %d", i)
		}
	}
	in.Close()
	if e = p.Wait(); e != nil {
		t.Fatal(e)
	}
}

func TestControlInvalidReconfigurationFailsClosed(t *testing.T) {
	testHome(t)
	h := isolatedHost(t, "")
	for _, bad := range []any{[]string{"bad"}, nil, "invalid", obj{"stateKey": 22}} {
		controlRequest(t, h, "configure", obj{}, true)
		controlRequest(t, h, "configure", bad, false)
		controlRequest(t, h, "project_list", obj{}, false)
		controlRequest(t, h, "task_heads", obj{}, false)
		if h.ready || h.srv != nil || h.wg != nil {
			t.Fatal("retained access after failure")
		}
	}
}

func TestControlProjectServicePreview(t *testing.T) {
	home := testHome(t)
	root := filepath.Join(home, "selected")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".mcp.json"), []byte(`{"mcpServers":{"sample":{"command":"PRIVATE"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	h := isolatedHost(t, filepath.Join(home, "state.enc"))
	preview := controlRequest(t, h, "project_services", obj{"root": root}, true)
	if controlJSON(t, preview) != `{"names":["sample"],"issues":[]}` || h.ready || h.srv != nil || h.wg != nil || len(h.cfg.Services) != 0 {
		t.Fatal("local preview must not mutate settings, expose credentials or start network access")
	}
	controlRequest(t, h, "project_services", obj{"root": true}, false)
}
