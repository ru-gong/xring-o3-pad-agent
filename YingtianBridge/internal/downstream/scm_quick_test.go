package downstream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSCMQuickPreset(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".codex")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const entry = "[mcp_servers.scm-local]\n"
	const url = "https://example.invalid/mcp"
	write(entry + "url='" + url + "'\nhttp_headers={Authorization='PRIVATE'}\nbearer_token_env_var='PRIVATE'")
	s, err := SCMPreset(home)
	if err != nil || s.ID != QuickSCMID || s.Kind != "http" || s.Profile != "scm" || s.URL != url || len(s.Rules) != 0 || s.Token != "" || Validate(s) != nil {
		t.Fatal("expected an unbound, credential-free SCM endpoint", err)
	}
	m := New()
	if _, err := m.SCMRules(context.Background(), s); !errors.Is(err, errCredentials) {
		t.Fatal("directory must require independent credentials")
	}
	for _, bad := range []string{
		entry + "enabled=false\nurl='" + url + "'",
		entry + "disabled=true\nurl='" + url + "'",
		entry + "command='/PRIVATE'\nurl='" + url + "'",
		entry + "url='http://example.invalid/mcp'",
		entry + "url='https://PRIVATE@example.invalid/mcp'",
		entry + "url='https://example.invalid/mcp?token=PRIVATE'",
		entry + "url='https://example.invalid/PRIVATE'",
		"[mcp_servers.scm-other]\nurl='" + url + "'",
		"[mcp_servers.scm-local\nPRIVATE",
	} {
		write(bad)
		if _, err := SCMPreset(home); err == nil || strings.Contains(err.Error(), "PRIVATE") {
			t.Fatal("accepted or disclosed invalid local metadata")
		}
	}
}

func TestSCMQuickRulesAndDrift(t *testing.T) {
	const query = "scm_search_materials"
	var drift, sensitiveOutput atomic.Bool
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer independent" || req.Method != "POST" || req.URL.Path != "/mcp" {
			t.Error("unexpected service request")
			w.WriteHeader(401)
			return
		}
		var rpc struct {
			ID     int
			Method string
			Params struct {
				Name      string
				Arguments map[string]any
			}
		}
		if json.NewDecoder(req.Body).Decode(&rpc) != nil {
			t.Error("invalid request")
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		reply := func(result string) { fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":%s}`, rpc.ID, result) }
		switch rpc.Method {
		case "initialize":
			reply(`{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}`)
		case "notifications/initialized":
			w.WriteHeader(202)
		case "tools/list":
			reply(fmt.Sprintf(`{"tools":[
				{"name":"scm_search_materials","description":"materials-%t","inputSchema":{"type":"object","properties":{"q":{"anyOf":[{"type":"string"},{"type":"null"}]},"classification_node_id":{"type":"string"},"page":{"type":"integer"},"page_size":{"type":"integer"},"other":{"type":"string"}}},"annotations":{"readOnlyHint":true}},
				{"name":"scm_get_bom_context","inputSchema":{"type":"object","required":["product_version_id","bom_item_id"],"properties":{"product_version_id":{"type":"string"},"bom_item_id":{"type":"string"}}},"annotations":{"readOnlyHint":true}},
				{"name":"scm_get_material_context","inputSchema":{"type":"object","required":["material_id"],"properties":{"material_id":{"type":"string"},"material_revision_id":{"type":"string"},"bom_item_id":{"type":"string"},"revision_page":{"type":"integer"},"revision_page_size":{"type":"integer"}}},"annotations":{"readOnlyHint":true}},
				{"name":"scm_list_business_objects","inputSchema":{"type":"object","required":["object_type"],"properties":{"object_type":{"type":"string"},"q":{"type":"string"},"page":{"type":"integer"},"page_size":{"type":"integer"}}},"annotations":{"readOnlyHint":true}},
				{"name":"scm_describe_operation","inputSchema":{"type":"object","required":["operation_key"],"properties":{"operation_key":{"type":"string"},"context":{"type":"object"}}},"annotations":{"readOnlyHint":true}},
				{"name":"scm_get_current_capabilities","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},
				{"name":"scm_get_operation_plan","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},
				{"name":"scm_commit_operation_plan","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}
			]}`, drift.Load()))
		case "tools/call":
			calls.Add(1)
			if rpc.Params.Name != query || rpc.Params.Arguments["q"] != "fixture" {
				t.Error("unexpected tool or scope")
			}
			if sensitiveOutput.Load() {
				reply(`{"structuredContent":{"access_token":"private"}}`)
			} else {
				reply(`{"structuredContent":{"data":{"items":[],"count":0,"total":0,"page":1,"page_size":20},"request_id":"fake"}}`)
			}
		default:
			t.Error("unexpected method")
			w.WriteHeader(400)
		}
	}))
	defer srv.Close()
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.Mkdir(filepath.Join(home, ".codex"), 0700); err != nil {
		t.Fatal(err)
	}
	register := func(rawURL string, enabled bool) {
		t.Helper()
		cfg := fmt.Sprintf("[mcp_servers.scm-local]\nurl='%s'\nenabled=%t", rawURL, enabled)
		if err := os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte(cfg), 0600); err != nil {
			t.Fatal(err)
		}
	}
	register(srv.URL+"/mcp", true)
	ctx := context.Background()
	m := New()
	s := Service{ID: QuickSCMID, Kind: "http", Profile: "scm", URL: srv.URL + "/mcp", CAPEM: caPEM(srv), Token: "independent"}
	rules, err := m.SCMRules(ctx, s)
	if err != nil || len(rules) != 5 || calls.Load() != 0 {
		t.Fatalf("binding should only read the directory: %v (%d)", err, len(rules))
	}
	for _, r := range rules {
		if !validDigest.MatchString(r.Digest) || !slices.Equal(r.Params, quickSCMParams[r.Tool]) || r.Mode != "read" {
			t.Fatalf("unexpected rules for %s", r.Tool)
		}
	}
	s.Rules = rules
	valid := map[string]any{"q": "fixture"}
	call := func() error { _, err := m.Call(ctx, s, query, valid, "read"); return err }
	if err := call(); err != nil {
		t.Fatal(err)
	}
	if Check(s, query, map[string]any{"other": "scope"}, "read") == nil || Check(s, query, valid, "write") == nil {
		t.Fatal("scope expansion")
	}
	register(s.URL, false)
	if call() == nil || calls.Load() != 1 {
		t.Fatal("disabled source still contacted")
	}
	register("https://elsewhere.invalid/mcp", true)
	if call() == nil || calls.Load() != 1 {
		t.Fatal("redirected registration still contacted")
	}
	register(s.URL, true)
	drift.Store(true)
	if !errors.Is(call(), errUnsafe) || calls.Load() != 1 {
		t.Fatal("changed definition must fail before dispatch")
	}
	drift.Store(false)
	sensitiveOutput.Store(true)
	if !errors.Is(call(), errUnsafe) {
		t.Fatal("secret field escaped")
	}
	for _, edit := range []func(*Rule){
		func(r *Rule) { r.Digest = "" },
		func(r *Rule) { r.Fixed = map[string]any{"q": "ignored"}; r.Params = []string{"page"} },
		func(r *Rule) { r.Params = []string{"other"} },
		func(r *Rule) { r.Tool = "scm_get_current_capabilities" },
		func(r *Rule) { r.Mode = "write" },
	} {
		changed := rules[0]
		edit(&changed)
		s.Rules = []Rule{changed}
		if Validate(s) == nil {
			t.Fatal("tampered rule accepted")
		}
	}
}

func TestSCMQuickDirectoryGuard(t *testing.T) {
	on, off := true, false
	for _, tc := range []struct {
		read, destructive *bool
		required          []any
	}{
		{nil, nil, nil}, {&off, nil, nil}, {&on, &on, nil}, {&on, nil, []any{"context"}},
	} {
		tool := Tool{Name: "scm_describe_operation", ReadOnlyHint: tc.read, destructive: tc.destructive, InputSchema: map[string]any{
			"properties": map[string]any{"operation_key": map[string]any{"type": "string"}}, "required": tc.required,
		}}
		if _, ok := quickSCMRule(tool); ok {
			t.Fatal("unsafe definition accepted")
		}
	}
}
