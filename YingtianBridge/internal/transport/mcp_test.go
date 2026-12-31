package transport

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yingtian/bridge/internal/core"
)

// Only the synthetic certificate SAN uses a private address. The TCP server
// and every test request stay on the ephemeral loopback httptest listener.
const sampleAddress = "10.81.7.2"

type fixture struct {
	server   *httptest.Server
	engine   *core.Engine
	project  core.Project
	identity Identity
	client   *http.Client
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	for _, dir := range []string{"public", "other"} {
		if e = os.Mkdir(filepath.Join(root, dir), 0700); e != nil {
			t.Fatal(e)
		}
	}
	for _, file := range []string{"public/brief.md", "public/.env", "other/brief.md"} {
		content := "fixture-only-hidden-data"
		if file == "public/brief.md" {
			content = "approved notes"
		}
		if e = os.WriteFile(filepath.Join(root, file), []byte(content), 0600); e != nil {
			t.Fatal(e)
		}
	}
	if e = os.Symlink(filepath.Join(root, "other", "brief.md"), filepath.Join(root, "public", "alias.md")); e != nil {
		t.Fatal(e)
	}
	p := core.Project{ID: "sales", Name: "Example", Root: root, Enabled: true, Dirs: []string{"public"}, AllowWrite: true}
	hidden := p
	hidden.ID = "off-project"
	hidden.Name = "unsupported"
	hidden.Enabled = false
	engine := core.New("")
	t.Cleanup(engine.Close)
	id, e := Pair(sampleAddress)
	if e != nil {
		t.Fatal(e)
	}
	if e = engine.Configure(core.Config{Projects: []core.Project{p, hidden}}, id.ClientCert); e != nil {
		t.Fatal(e)
	}
	cfg, e := id.TLS(sampleAddress)
	if e != nil {
		t.Fatal(e)
	}
	handler := Server(engine)
	server := httptest.NewUnstartedServer(handler.Handler)
	server.Config.ErrorLog = handler.ErrorLog
	server.TLS = cfg
	server.StartTLS()
	t.Cleanup(server.Close)
	f := &fixture{server: server, engine: engine, project: p, identity: id}
	f.client = f.session(t, &id)
	return f
}

func (f *fixture) session(t *testing.T, id *Identity) *http.Client {
	t.Helper()
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(f.identity.CA)) {
		t.Fatal("invalid CA")
	}
	cfg := &tls.Config{RootCAs: roots, ServerName: sampleAddress, MinVersion: tls.VersionTLS13}
	if id != nil {
		cert, e := tls.X509KeyPair([]byte(id.ClientCert), []byte(id.ClientKey))
		if e != nil {
			t.Fatal(e)
		}
		// Force sending an explicitly unpaired certificate on the negative path.
		cfg.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &cert, nil }
	}
	c := &http.Client{Transport: &http.Transport{TLSClientConfig: cfg}, Timeout: 5 * time.Second}
	t.Cleanup(c.CloseIdleConnections)
	return c
}

func (f *fixture) send(t *testing.T, path, method, media, origin string, b []byte, status int) []byte {
	t.Helper()
	req, e := http.NewRequest(method, f.server.URL+path, bytes.NewReader(b))
	if e != nil {
		t.Fatal(e)
	}
	req.Header.Set("Content-Type", media)
	req.Header.Set("Accept", "application/json, text/event-stream")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, e := f.client.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	out, e := io.ReadAll(resp.Body)
	if e != nil || resp.StatusCode != status || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%s status=%d, expected=%d, read=%v", path, resp.StatusCode, status, e)
	}
	if strings.Contains(string(out), f.project.Root) || strings.Contains(string(out), "fixture-only-hidden-data") {
		t.Fatal("path or data leak")
	}
	return out
}

type rpcResult struct {
	JSONRPC string              `json:"jsonrpc"`
	ID      string              `json:"id"`
	Error   *struct{ Code int } `json:"error"`
	Result  struct {
		IsError         bool                           `json:"isError"`
		ProtocolVersion string                         `json:"protocolVersion"`
		ServerInfo      struct{ Name, Version string } `json:"serverInfo"`
		Tools           []struct {
			Name        string
			InputSchema map[string]any
		} `json:"tools"`
		Content []struct{ Type, Text string } `json:"content"`
	} `json:"result"`
}

func (f *fixture) rpc(t *testing.T, method string, params obj) rpcResult {
	t.Helper()
	b, e := json.Marshal(obj{"jsonrpc": "2.0", "id": "pad-123", "method": method, "params": params})
	if e != nil {
		t.Fatal(e)
	}
	data := f.send(t, "/mcp", "POST", "application/json", "", b, 200)
	var reply rpcResult
	if json.Unmarshal(data, &reply) != nil || reply.JSONRPC != "2.0" || reply.ID != "pad-123" {
		t.Fatalf("invalid reply %s", data)
	}
	return reply
}
func (f *fixture) tool(t *testing.T, name string, args obj, wantOK bool) string {
	t.Helper()
	r := f.rpc(t, "tools/call", obj{"name": name, "arguments": args})
	ok := r.Error == nil && !r.Result.IsError
	if ok != wantOK {
		t.Fatalf("tool=%s ok=%v want=%v", name, ok, wantOK)
	}
	if !ok {
		return ""
	}
	if len(r.Result.Content) != 1 || r.Result.Content[0].Type != "text" {
		t.Fatal("expected text")
	}
	return r.Result.Content[0].Text
}

func TestMCPInitializeVersion(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "https://lab.invalid/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":"fixture","method":"initialize"}`))
	req.Header.Set("Content-Type", "application/json")
	req.TLS.VerifiedChains = [][]*x509.Certificate{{{}}}
	response := httptest.NewRecorder()
	Server(nil).Handler.ServeHTTP(response, req)
	var reply rpcResult
	if err := json.Unmarshal(response.Body.Bytes(), &reply); err != nil || Version == "" || reply.Result.ServerInfo.Version != Version {
		t.Fatalf("unexpected server version %q, want %q: %v", reply.Result.ServerInfo.Version, Version, err)
	}
}

func TestMCPPairedRoundTripAndScope(t *testing.T) {
	f := newFixture(t)
	init := f.rpc(t, "initialize", obj{"protocolVersion": "2025-06-18", "capabilities": obj{}, "clientInfo": obj{"name": "synthetic-pad", "version": "1.0"}})
	if init.Result.ProtocolVersion != "2025-06-18" || init.Result.ServerInfo.Name != "yingtian-bridge" ||
		Version == "" || init.Result.ServerInfo.Version != Version {
		t.Fatalf("initialize: %v", init)
	}
	f.send(t, "/mcp", "POST", "application/json", "", []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`), 202)
	if f.rpc(t, "ping", obj{}).Error != nil {
		t.Fatal("ping failed")
	}
	list := f.rpc(t, "tools/list", obj{})
	names := map[string]bool{}
	for _, item := range list.Result.Tools {
		if names[item.Name] || item.InputSchema["type"] != "object" || item.InputSchema["additionalProperties"] != false {
			t.Fatal("invalid catalog entry", item.Name)
		}
		names[item.Name] = true
	}
	for _, name := range []string{"project_list", "project_read", "capability_list", "agent_list", "proposal_create", "review_discuss", "task_status"} {
		if !names[name] {
			t.Error("missing", name)
		}
	}
	for _, name := range []string{"approve", "signed", "configure", "start", "discover", "project_services", "pair", "tools", "oauth_complete"} {
		if names[name] {
			t.Error("admin tool exposed", name)
		}
	}
	projects := f.tool(t, "project_list", obj{}, true)
	if !strings.Contains(projects, "sales") || strings.Contains(projects, "off-project") {
		t.Fatal("project filtering")
	}
	read := func(project, path string, want bool) string {
		return f.tool(t, "project_read", obj{"project": project, "path": path, "mode": "A"}, want)
	}
	if !strings.Contains(read("sales", "public/brief.md", true), "approved notes") {
		t.Fatal("read failed")
	}
	for _, p := range []string{"other/brief.md", "public/../other/brief.md", "public/.env", "public/alias.md", "/etc/passwd"} {
		read("sales", p, false)
	}
	read("off-project", "public/brief.md", false)
	read("unknown", "public/brief.md", false)
	f.tool(t, "project_read", obj{"project": "sales", "path": "public/brief.md", "mode": "B"}, false)
	f.tool(t, "project_read", obj{"project": "sales", "path": "public/brief.md", "local": true}, false)
	f.tool(t, "capability_query", obj{"project": "sales", "service": "not-delegated", "tool": "lookup", "arguments": obj{}}, false)
	f.tool(t, "agent_analyze", obj{"project": "sales", "text": "check", "requestId": "example001"}, false)
	f.project.Enabled = false
	if e := f.engine.Configure(core.Config{Projects: []core.Project{f.project}}, f.identity.ClientCert); e != nil {
		t.Fatal(e)
	}
	read("sales", "public/brief.md", false)
}

func TestMCPProposalIsNotApproval(t *testing.T) {
	f := newFixture(t)
	args := obj{"project": "sales", "path": "public/brief.md", "content": "proposed new text", "requestId": "unique-demo-id"}
	result := f.tool(t, "proposal_create", args, true)
	var task core.Task
	if json.Unmarshal([]byte(result), &task) != nil || task.ID == "" || task.Status != "pending" {
		t.Fatalf("proposal result %s", result)
	}
	request := obj{"project": "sales", "id": task.ID, "version": task.Version}
	if same := f.tool(t, "proposal_create", args, true); same != result {
		t.Fatal("same requestId created another task")
	}
	args["content"] = "different"
	f.tool(t, "proposal_create", args, false)
	for _, admin := range []string{"approve", "apply", "configure", "discover", "project_services", "oauth_refresh", "stop", "signed"} {
		f.tool(t, admin, request, false)
		if f.rpc(t, admin, request).Error == nil {
			t.Errorf("RPC method exposed: %s", admin)
		}
	}
	f.send(t, "/device", "POST", "application/json", "", []byte(`{"op":"approve","args":{}}`), 403)
	b, _ := json.Marshal(obj{"op": "signed", "args": obj{"id": task.ID, "project": "sales", "version": task.Version, "signature": "not-signed"}})
	out := f.send(t, "/device", "POST", "application/json", "", b, 200)
	if !strings.Contains(string(out), `"error"`) {
		t.Fatal("unsigned approval accepted")
	}
	if !strings.Contains(f.tool(t, "task_status", obj{"id": task.ID, "project": "sales"}, true), `"pending"`) {
		t.Fatal("unexpected task status")
	}
	b, e := os.ReadFile(filepath.Join(f.project.Root, "public", "brief.md"))
	if e != nil || string(b) != "approved notes" {
		t.Fatal("remote request mutated the file")
	}
}

func TestMCPTLSAndHTTPBounds(t *testing.T) {
	f := newFixture(t)
	wrong, e := Pair(sampleAddress)
	if e != nil {
		t.Fatal(e)
	}
	for _, identity := range []*Identity{nil, &wrong} {
		c := f.session(t, identity)
		resp, e := c.Post(f.server.URL+"/mcp", "application/json", strings.NewReader("{}"))
		if e == nil {
			resp.Body.Close()
			t.Fatal("TLS accepted unpaired client")
		}
	}
	if _, e = f.identity.TLS("10.81.7.3"); e == nil {
		t.Fatal("wrong SAN")
	}
	swap := f.identity
	swap.ClientCert = wrong.ClientCert
	if _, e = swap.TLS(sampleAddress); e == nil {
		t.Fatal("wrong pinned client")
	}
	f.send(t, "/mcp", "GET", "application/json", "", nil, 405)
	f.send(t, "/mcp", "POST", "application/json", "https://cross-origin.invalid", nil, 403)
	f.send(t, "/mcp?token=bad", "POST", "application/json", "", nil, 403)
	f.send(t, "/admin", "POST", "application/json", "", nil, 404)
	f.send(t, "/mcp", "POST", "text/plain", "", nil, 415)
	f.send(t, "/mcp", "POST", "application/json", "", make([]byte, 1<<20+1), 413)
	h := Server(f.engine).Handler
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, httptest.NewRequest("POST", "http://localhost/mcp", nil))
	if recorder.Code != 403 {
		t.Fatal("accepted plaintext")
	}
}
