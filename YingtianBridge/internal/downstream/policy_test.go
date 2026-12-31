package downstream

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDiscoveryDoesNotLaunchOrExpose(t *testing.T) {
	home := t.TempDir()
	for _, p := range []string{".codex", ".gemini/antigravity/mcp/testA", ".gemini/antigravity-cli/mcp/testA"} {
		if e := os.MkdirAll(filepath.Join(home, p), 0700); e != nil {
			t.Fatal(e)
		}
	}
	const config = `
[mcp_servers.api]
url="https://example.invalid/mcp?token=PRIVATE"
[mcp_servers.process]
command="/missing/PRIVATE"
enabled=false
args=["PRIVATE"]
[mcp_servers.process.env]
key="PRIVATE"
`
	if e := os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte(config), 0600); e != nil {
		t.Fatal(e)
	}
	list := Discover(home)
	b, _ := json.Marshal(list)
	if len(list) != 4 || list[0]["kind"] != "http" || list[1]["kind"] != "stdio" || list[1]["enabled"] != "false" || list[2]["source"] != "antigravity" || list[3]["source"] != "antigravity-cli" || strings.Contains(string(b), "PRIVATE") {
		t.Fatalf("bad discovery %s", b)
	}
}

func TestRules(t *testing.T) {
	r := Rule{Tool: "lookup", Mode: "read", Params: []string{"query"}, Fixed: map[string]any{"project": "LAB-01"}}
	s := Service{ID: "lab", Kind: "http", URL: "https://example.invalid/mcp", Rules: []Rule{r}}
	ok := map[string]any{"query": "approved"}
	check := func(s Service, args map[string]any, mode string, want bool) {
		t.Helper()
		got, e := BoundArguments(s, "lookup", args, mode)
		if want != (e == nil) {
			t.Fatalf("wrong check %v: %v", s, e)
		}
		if want && (got["project"] != "LAB-01" || got["query"] != "approved") {
			t.Fatalf("bound %v", got)
		}
	}
	check(s, ok, "read", true)
	if len(ok) != 1 {
		t.Fatal("input modified")
	}
	for _, params := range []map[string]any{
		{"project": "OTHER"}, {"project": "LAB-01"}, {"unknown": true}, {"query": nil}, {"query": map[string]any{"query": "nested"}}, {"query": strings.Repeat("x", 8193)},
	} {
		check(s, params, "read", false)
	}
	check(s, ok, "write", false)
	for _, url := range []string{"http://example.invalid/mcp", "https://secret@example.invalid", "https://example.invalid#anchor", "https://example.invalid?k=v", "file:///x", "https://"} {
		u := s
		u.URL = url
		check(u, ok, "read", false)
	}
	for _, key := range []string{"path", "url", "headers", "token", "threadID", "agent_id", "api_key", "profile", "query", "project", "args", "accessToken", "authorization", "__proto__"} {
		u := s
		u.Rules = slices.Clone(s.Rules)
		u.Rules[0].Params = []string{"query", key}
		check(u, ok, "read", false)
	}
	for _, tool := range []string{"write_output", "execute", "run", "bash_shell", "deleteAccount", "role_lookup", "business_impact_read", "memory_search", "scm_get_operation_plan", "wechat_gateway_status", "script.eval", "tools/call", "*"} {
		r := Rule{Tool: tool, Mode: "read"}
		u := s
		u.Rules = []Rule{r}
		if Validate(u) == nil {
			t.Errorf("allowed unsafe tool %s", tool)
		}
	}
	for _, name := range []string{"agent-memory", "enterprise-agent-memory", "node_repl", "computer-use", "agy-powertools_external"} {
		u := s
		u.ID = name
		u.Rules = nil
		if Validate(u) == nil {
			t.Errorf("allowed service %s", name)
		}
	}
}

func TestKnownServiceRestrictions(t *testing.T) {
	scm := Service{ID: "scm-local", Kind: "http", URL: "https://example.invalid/mcp"}
	for _, name := range []string{"scm_get_operation_plan", "scm_prepare_bom_add_existing", "scm_commit_operation_plan", "scm_cancel_operation_plan", "scm_future_tool"} {
		for _, mode := range []string{"read", "write"} {
			scm.Rules = []Rule{{Tool: name, Mode: mode}}
			if Validate(scm) == nil {
				t.Errorf("scm: %s/%s", mode, name)
			}
		}
	}
	scm.Rules = []Rule{{Tool: "scm_get_current_capabilities", Mode: "read"}}
	if _, e := New().Tools(context.Background(), scm); !errors.Is(e, errCredentials) {
		t.Fatalf("missing token: %v", e)
	}
	wx := Service{ID: "local-wechat-readonly", Kind: "stdio", Command: "/fixture/only", Rules: []Rule{{Tool: "wechat_search_messages", Mode: "read", Params: []string{"keyword"}}}}
	if Validate(wx) == nil {
		t.Fatal("wechat search without chat")
	}
	wx.Rules[0].Fixed = map[string]any{"chat": "sample"}
	if e := Validate(wx); e != nil {
		t.Fatal(e)
	}
	if _, e := BoundArguments(wx, "wechat_search_messages", map[string]any{"keyword": "query", "talker": "x"}, "read"); e == nil {
		t.Fatal("scope override")
	}
	wx.Rules[0].Mode = "write"
	if Validate(wx) == nil {
		t.Fatal("wechat write")
	}
}
