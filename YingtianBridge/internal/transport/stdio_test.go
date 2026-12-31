package transport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"yingtian/bridge/internal/core"
)

// To regenerate after a reviewed MCP schema change, run:
// go test ./internal/transport -run '^TestHermesToolCatalog$' -v -args -update-hermes-catalog
// Update CATALOG_SHA256 in bridge_stdio.py to the printed digest.
var updateHermesCatalog = flag.Bool("update-hermes-catalog", false, "regenerate the tablet's public MCP schemas")

func TestHermesToolCatalog(t *testing.T) {
	path := "../../pad/hermes/tool_catalog.json"
	data, err := json.MarshalIndent(catalog(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	if *updateHermesCatalog {
		if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
			t.Fatal("refusing nonregular catalog path")
		}
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
		t.Logf("CATALOG_SHA256 = %q", fmt.Sprintf("%x", sha256.Sum256(data)))
	}
	file, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(file, data) {
		t.Fatal("offline directory differs from the Mac MCP schemas, regenerate with -update-hermes-catalog")
	}
}

// Redirect only the socket address, preserving the actual HTTPS hostname,
// IP SAN verification, trust roots, client certificate, and stdio protocol.
// Any other socket destination, including DNS, is a test failure.
const loopbackStdio = `
import http.client, runpy, socket, sys
script, folder, virtual, port, count, *tail = sys.argv[1:]
target = ("127.0.0.1", int(port))
connections = []
def limit(event, args):
    if event == "socket.connect" and args[1] != target:
        raise SystemExit(60)
    if event == "socket.getaddrinfo" and args[:2] != target:
        raise SystemExit(61)
sys.addaudithook(limit)
dial = socket.create_connection
def local(address, *args, **kwargs):
    if address != (virtual, 8443):
        raise SystemExit(62)
    if (args[0] if args else kwargs.get("timeout")) != 15:
        raise SystemExit(64)
    connections.append(address)
    return dial(target, *args, **kwargs)
socket.create_connection = local
receive = http.client.HTTPSConnection.getresponse
def check_read_timeout(conn):
    if conn.sock.gettimeout() != 125:
        raise SystemExit(65)
    return receive(conn)
http.client.HTTPSConnection.getresponse = check_read_timeout
sys.argv = [script, "--pair", folder, *tail]
try:
    runpy.run_path(script, run_name="__main__")
finally:
    if (not connections if count == "any" else len(connections) != int(count)):
        raise SystemExit(63)
`

func TestHermesStdioToMCP(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("Python 3 is required for the tablet stdio integration")
	}
	script, err := filepath.Abs("../../pad/hermes/bridge_stdio.py")
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t)
	listener := f.server.Listener.Addr().(*net.TCPAddr)
	if listener.IP.String() != "127.0.0.1" {
		t.Fatal("loopback required")
	}
	home := t.TempDir()
	pair := filepath.Join(home, "pair")
	if err := os.Mkdir(pair, 0700); err != nil {
		t.Fatal(err)
	}
	// Match the four files exported by the Mac app. No real user profile,
	// environment proxy settings, or production certificate files are used.
	export := func(id Identity) {
		t.Helper()
		config, err := json.Marshal(obj{"url": "https://" + sampleAddress + ":8443/mcp", "ca": id.CA, "clientCert": id.ClientCert, "clientKey": id.ClientKey})
		if err != nil {
			t.Fatal(err)
		}
		for name, data := range map[string]string{"ca.pem": id.CA, "client.pem": id.ClientCert, "client.key": id.ClientKey, "pad.json": string(config)} {
			if err := os.WriteFile(filepath.Join(pair, name), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	export(f.identity)
	run := func(requests []obj, attempts, exit int, options ...string) []rpcResult {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, python, "-I", "-B", "-c", loopbackStdio, script, pair, sampleAddress, fmt.Sprint(listener.Port), fmt.Sprint(attempts))
		cmd.Args = append(cmd.Args, options...)
		cmd.Dir = home
		cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home, "LC_ALL=en_US.UTF-8"}
		var input, output, diagnostic bytes.Buffer
		for _, request := range requests {
			if err := json.NewEncoder(&input).Encode(request); err != nil {
				t.Fatal(err)
			}
		}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = &input, &output, &diagnostic
		err := cmd.Run()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != exit {
			t.Fatalf("stdio failed (expected exit %d): %v", exit, err)
		}
		for _, value := range []string{home, f.project.Root, "fixture-only-hidden-data", "PRIVATE KEY", "BEGIN CERTIFICATE"} {
			if strings.Contains(output.String(), value) || strings.Contains(diagnostic.String(), value) {
				t.Fatal("stdio leaked private data")
			}
		}
		if exit != 0 {
			if output.Len() != 0 || !strings.Contains(diagnostic.String(), "权限") {
				t.Fatal("expected private credential permission diagnostic only")
			}
			return nil
		}
		if diagnostic.Len() > 0 {
			t.Fatal("unexpected stdio diagnostics")
		}
		var replies []rpcResult
		for _, req := range requests {
			id, ok := req["id"]
			if !ok {
				continue // Notifications have no stdio response.
			}
			line, err := output.ReadBytes('\n')
			var reply rpcResult
			if err != nil || json.Unmarshal(line, &reply) != nil || reply.ID != id || reply.JSONRPC != "2.0" {
				t.Fatalf("missing or malformed response for %s", id)
			}
			replies = append(replies, reply)
		}
		if output.Len() != 0 {
			t.Fatal("unexpected stdio output")
		}
		return replies
	}
	rpc := func(id, method string, params obj) obj {
		return obj{"id": id, "jsonrpc": "2.0", "method": method, "params": params}
	}
	t.Run("LocalDiscovery", func(t *testing.T) {
		got := run([]obj{
			{"jsonrpc": "2.0", "method": "server/discover"},
			rpc("probe", "server/discover", obj{}),
			rpc("next", "ping", obj{}),
		}, 1, 0)
		if len(got) != 2 || got[0].Error == nil || got[0].Error.Code != -32601 || got[1].Error != nil {
			t.Fatal("discovery must be refused locally without breaking the next request")
		}
	})
	read := func(id, project, path, mode string) obj {
		return rpc(id, "tools/call", obj{"name": "project_read", "arguments": obj{"project": project, "path": path, "mode": mode}})
	}
	const path = "public/项目简介.md"
	const notes = "仅测试文件\n第二行"
	if err := os.WriteFile(filepath.Join(f.project.Root, path), []byte(notes), 0600); err != nil {
		t.Fatal(err)
	}
	requests := []obj{
		rpc("init", "initialize", obj{"protocolVersion": "2025-06-18", "capabilities": obj{}, "clientInfo": obj{"name": "hermes-fixture", "version": "1"}}),
		{"jsonrpc": "2.0", "method": "notifications/initialized"},
		rpc("tools", "tools/list", obj{}),
		read("allowed", "sales", path, "A"),
		read("scope", "sales", "other/brief.md", "A"),
		read("traversal", "sales", "public/../other/brief.md", "A"),
		read("hidden", "sales", "public/.env", "A"),
		read("link", "sales", "public/alias.md", "A"),
		read("disabled", "off-project", path, "A"),
		read("mode", "sales", path, "B"),
		rpc("admin_tool", "tools/call", obj{"name": "approve", "arguments": obj{}}),
		rpc("admin_method", "approve", obj{}),
	}
	// An unknown method is blocked locally; it must not reach HTTPS.
	got := run(requests, len(requests)-1, 0)
	if got[0].Result.ProtocolVersion != "2025-06-18" || got[0].Result.ServerInfo.Name != "yingtian-bridge" {
		t.Fatal("MCP initialization failed")
	}
	catalog := map[string]bool{}
	for _, item := range got[1].Result.Tools {
		catalog[item.Name] = true
	}
	if !catalog["project_read"] || !catalog["proposal_create"] || catalog["approve"] {
		t.Fatal("incorrect MCP tool scope")
	}
	var file struct{ Path, Text, SHA256 string }
	readResult := got[2].Result
	if got[2].Error != nil || readResult.IsError || len(readResult.Content) != 1 || readResult.Content[0].Type != "text" ||
		json.Unmarshal([]byte(readResult.Content[0].Text), &file) != nil || file.Path != path || file.Text != notes ||
		file.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(notes))) {
		t.Fatal("incorrect approved document")
	}
	for _, r := range got[3 : len(got)-2] {
		if r.Error != nil || !r.Result.IsError || len(r.Result.Content) != 1 || strings.Contains(r.Result.Content[0].Text, notes) {
			t.Fatalf("expected an MCP permission error for %s", r.ID)
		}
	}
	for i, code := range []int{-32602, -32002} {
		reply := got[len(got)-2+i]
		if reply.Error == nil || reply.Error.Code != code {
			t.Fatalf("expected refusal for %s", reply.ID)
		}
	}
	t.Run("OfflineCatalogOnlineCalls", func(t *testing.T) {
		// Local metadata makes no network connections. Keep every real call,
		// including denied reads, on the same pinned mTLS path.
		discovery := append([]obj{}, requests[:3]...)
		discovery = append(discovery, rpc("ping", "ping", obj{}))
		local := run(discovery, 0, 0, "--local-catalog")
		if len(local) != 3 || local[0].Result.ProtocolVersion != got[0].Result.ProtocolVersion ||
			local[0].Result.ServerInfo.Name != got[0].Result.ServerInfo.Name || !reflect.DeepEqual(local[1], got[1]) || local[2].Error != nil {
			t.Fatal("unexpected offline tool discovery")
		}
		actual := run(requests, len(requests)-4, 0, "--local-catalog")
		if !reflect.DeepEqual(actual[1:], got[1:]) {
			t.Fatal("offline discovery changed subsequent tool responses")
		}
	})
	// An unpaired client should fail mTLS, with one attempt and no retry.
	other, err := Pair(sampleAddress)
	if err != nil {
		t.Fatal(err)
	}
	other.CA = f.identity.CA
	export(other)
	unpaired := run(requests[:1], 1, 0)[0]
	if unpaired.Error == nil || unpaired.Error.Code != -32002 {
		t.Fatal("unpaired client accepted")
	}
	// A structurally valid bundle does not establish trust on the server.
	local := run(requests[:4], 1, 0, "--local-catalog")
	if len(local) != 3 || local[0].Error != nil || local[1].Error != nil ||
		local[2].Error == nil || local[2].Error.Code != -32002 {
		t.Fatal("offline discovery must not grant access with an unpaired client")
	}
	export(f.identity)
	t.Run("TabletSmoke", func(t *testing.T) {
		probe := filepath.Join(filepath.Dir(script), "smoke.py")
		runProbe := func(ok bool, count string, stage string) {
			t.Helper()
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, python, "-I", "-B", "-c", loopbackStdio, probe, pair, sampleAddress, fmt.Sprint(listener.Port), count, "--project", f.project.ID)
			cmd.Dir = home
			cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home, "LC_ALL=en_US.UTF-8"}
			out, err := cmd.CombinedOutput()
			if (err == nil) != ok || !bytes.Contains(out, []byte(stage)) || bytes.Contains(out, []byte(home)) || bytes.Contains(out, []byte("YTB_PROBE_V1")) {
				t.Fatalf("probe mismatch %v, %s", err, out)
			}
		}
		runProbe(false, "4", "FAIL ytb-probe-v1 lab_scope")
		p := f.project
		p.Name = "YTB-Lab"
		p.AllowWrite = false
		if err := f.engine.Configure(core.Config{Projects: []core.Project{p}}, f.identity.ClientCert); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(p.Root, "denied"), 0700); err != nil {
			t.Fatal(err)
		}
		for _, d := range []string{"public", "denied"} {
			if err := os.WriteFile(filepath.Join(p.Root, d, "probe.txt"), []byte("YTB_PROBE_V1\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		runProbe(true, "9", "PASS ytb-probe-v1")
		if err := os.WriteFile(filepath.Join(p.Root, "public", "probe.txt"), []byte("wrong"), 0600); err != nil {
			t.Fatal(err)
		}
		runProbe(false, "7", "FAIL ytb-probe-v1 read_probe")
	})
	if err := os.Chmod(filepath.Join(pair, "client.key"), 0644); err != nil {
		t.Fatal(err)
	}
	run(requests[:1], 0, 2)
	run(requests[:1], 0, 2, "--local-catalog")
}
