package downstream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The fixture's fake interpreter is a copy of this test binary. No Python,
// WeChat data, gateway process or real credential file is needed.
func init() {
	if len(os.Args) != 2 || filepath.Base(os.Args[0]) != "python" || !strings.HasSuffix(os.Args[1], wechatLauncher) {
		return
	}
	root := strings.TrimSuffix(os.Args[1], wechatLauncher)
	home := filepath.Dir(root)
	if os.Getenv("WECHAT_CLI_CONFIG") != filepath.Join(home, ".config/wxcli/config.json") ||
		os.Getenv("WECHAT_CLI_STATE_DIR") != filepath.Join(home, ".wechat-cli") ||
		os.Getenv("WECHAT_CODEX_CLI") != filepath.Join(root, "bin/wechat-cli") ||
		os.Getenv("WECHAT_CODEX_POLICY") != filepath.Join(root, "service-policy.json") ||
		os.Getenv("WECHAT_CLI_STRICT_READ_ONLY") != "1" || os.Getenv("WECHAT_CLI_DISABLE_AUTO_REFRESH") != "1" ||
		filepath.Base(os.Getenv("WECHAT_CODEX_AUDIT")) != "read.jsonl" || os.Getenv("HOME") == home ||
		os.Getenv("PRIVATE") != "" || os.Getenv("PYTHONPATH") != "" {
		os.Exit(30)
	}
	dec := json.NewDecoder(os.Stdin)
	for {
		var req struct {
			ID     int
			Method string
			Params struct {
				Name      string
				Arguments map[string]any
			}
		}
		if dec.Decode(&req) != nil {
			os.Exit(0)
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{"tools": struct{}{}}}
		case "notifications/initialized":
			continue
		case "tools/list":
			_, e := os.Stat(filepath.Join(home, "drift"))
			list := []any{}
			for _, name := range []string{wechatResolve, "wechat_search_messages", "wechat_search_with_context", "wechat_find_chats"} {
				props := map[string]any{"query": map[string]any{"type": "string"}, "keyword": map[string]any{"type": "string"}, "limit": map[string]any{"type": "integer"}}
				for _, p := range []string{"after", "before", "talker"} {
					props[p] = map[string]any{"anyOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "null"}}}
				}
				list = append(list, map[string]any{"name": name, "description": fmt.Sprint(e == nil), "inputSchema": map[string]any{"type": "object", "properties": props},
					"annotations": map[string]any{"readOnlyHint": true, "destructiveHint": false}})
			}
			result = map[string]any{"tools": list}
		case "tools/call":
			switch req.Params.Name {
			case wechatResolve:
				if req.Params.Arguments["query"] != "合成" || req.Params.Arguments["limit"] != float64(8) {
					os.Exit(31)
				}
				result = map[string]any{"structuredContent": map[string]any{"ok": true, "data": map[string]any{"candidates": []any{
					map[string]any{"username": "123@chatroom", "display_name": "合成群", "preview": "PRIVATE"},
					map[string]any{"username": "123@chatroom", "display_name": "duplicate"},
					map[string]any{"username": "仅显示名", "display_name": "ambiguous"},
				}}}}
			case "wechat_search_messages", "wechat_search_with_context":
				if req.Params.Arguments["talker"] != "123@chatroom" || req.Params.Arguments["limit"] != float64(5) {
					os.Exit(32)
				}
				result = map[string]any{"structuredContent": wechatFakeReply(req.Params.Name), "content": []any{map[string]any{"type": "text", "text": "PRIVATE"}}}
			default:
				os.Exit(33)
			}
		default:
			os.Exit(34)
		}
		if json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}) != nil {
			os.Exit(35)
		}
	}
}

func quickWechatFixture(t *testing.T) (string, string, string) {
	t.Helper()
	home, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Setenv("HOME", home)
	t.Setenv("PRIVATE", "forbidden")
	for _, sub := range []string{".codex", ".wechat-cli", ".config/wxcli", "Library/Application Support", "gateway/.venv/bin", "gateway/bin", "gateway/src/wechat_codex_gateway"} {
		if e := os.MkdirAll(filepath.Join(home, sub), 0700); e != nil {
			t.Fatal(e)
		}
	}
	write := func(rel string, data []byte, mode os.FileMode) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(home, rel), data, mode); e != nil {
			t.Fatal(e)
		}
	}
	root := filepath.Join(home, "gateway")
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(exe)
	if e != nil {
		t.Fatal(e)
	}
	write("gateway/.venv/bin/python", b, 0700)
	write("gateway/.venv/bin/wechat-codex-mcp", []byte("#!"+root+"/.venv/bin/python\n"), 0700)
	write("gateway/bin/wechat-cli", []byte("dummy"), 0700)
	for _, name := range []string{".config/wxcli/config.json", "gateway/service-policy.json", "gateway/bin/libWCDB.dylib", "gateway/src/wechat_codex_gateway/__init__.py", "gateway/src/wechat_codex_gateway/gateway.py", "gateway/src/wechat_codex_gateway/server.py"} {
		write(name, []byte("synthetic"), 0600)
	}
	doc := fmt.Sprintf(`[mcp_servers.local-wechat-readonly]
command="%s/.venv/bin/wechat-codex-mcp"
enabled=true
[mcp_servers.local-wechat-readonly.env]
WECHAT_CODEX_CLI="%s/bin/wechat-cli"
WECHAT_CODEX_POLICY="%s/service-policy.json"
WECHAT_CODEX_AUDIT="PRIVATE"
PYTHONPATH="PRIVATE"
PRIVATE="PRIVATE"`, root, root, root)
	write(".codex/config.toml", []byte(doc), 0600)
	return home, root, doc
}

func TestWechatQuickSource(t *testing.T) {
	home, root, doc := quickWechatFixture(t)
	id := ScopedID("wechat", "sample", "123@chatroom")
	s, e := wechatSource(home, id)
	if e != nil || Validate(s) != nil {
		t.Fatal("expected pinned safe service", e)
	}
	data, _ := json.Marshal(s)
	if strings.Contains(string(data), "PRIVATE") || strings.Contains(string(data), "wxcli") {
		t.Fatal("source leak")
	}
	env, e := quickWechatEnvironment(s)
	if e != nil || strings.Contains(strings.Join(env, " "), "PRIVATE") {
		t.Fatal("untrusted env leak", e)
	}
	write := func(d string) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(home, ".codex/config.toml"), []byte(d), 0600); e != nil {
			t.Fatal(e)
		}
	}
	for _, bad := range []string{"enabled=false", "disabled=true", `url="https://example.invalid"`, `args=["PRIVATE"]`} {
		write(strings.Replace(doc, "enabled=true", bad, 1))
		if _, e := quickWechatEnvironment(s); e == nil || strings.Contains(e.Error(), "PRIVATE") {
			t.Fatal("accepted unsafe source or leaked config")
		}
	}
	write(doc)
	if e := os.WriteFile(filepath.Join(root, "bin/wechat-cli"), []byte("edited"), 0700); e != nil {
		t.Fatal(e)
	}
	if _, e := quickWechatEnvironment(s); e == nil {
		t.Fatal("accepted source drift")
	}
	policy := filepath.Join(root, "service-policy.json")
	if e := os.Remove(policy); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(filepath.Join(root, "bin/wechat-cli"), policy); e != nil {
		t.Fatal(e)
	}
	if _, e := wechatSource(home, id); e == nil {
		t.Fatal("accepted symlink")
	}
}

func TestWechatQuickRules(t *testing.T) {
	s := Service{ID: ScopedID("wechat", "sample", "wxid_fixture"), Command: "/fixture" + wechatLauncher, Kind: "stdio", Profile: "wechat", TimeoutSeconds: wechatTimeout, SourceDigest: strings.Repeat("a", 64)}
	for _, name := range wechatSearches {
		s.Rules = append(s.Rules, Rule{Tool: name, Mode: "read", Digest: strings.Repeat("b", 64), Params: wechatParams, Fixed: map[string]any{"talker": "wxid_fixture"}})
	}
	if Validate(s) != nil || !InProject(s, "sample") || InProject(s, "other") {
		t.Fatal("project scope")
	}
	for _, tool := range wechatSearches {
		args, e := BoundArguments(s, tool, map[string]any{"keyword": "合成", "limit": json.Number("3")}, "read")
		if e != nil || args["talker"] != "wxid_fixture" {
			t.Fatal("scope lost", e)
		}
		for _, bad := range []map[string]any{{}, {"keyword": " "}, {"keyword": 1}, {"keyword": "a", "talker": "other"}, {"keyword": "a", "chat": "other"}, {"keyword": "a", "offset": 0}, {"keyword": "a", "limit": 11}, {"keyword": "a", "limit": "8"}, {"keyword": "a", "limit": 1.5}, {"keyword": "a", "after": 12}} {
			if Check(s, tool, bad, "read") == nil {
				t.Fatal("forbidden arguments")
			}
		}
		if Check(s, tool, map[string]any{"keyword": "a"}, "write") == nil {
			t.Fatal("write allowed")
		}
	}
	if Check(s, wechatResolve, map[string]any{"query": "合成"}, "read") == nil {
		t.Fatal("discovery exposed")
	}
	for _, bad := range []string{"合成群", "wxid_", "123@chatroom ", "456@chatroom", ""} {
		s.Rules[1].Fixed["talker"] = bad
		if Validate(s) == nil {
			t.Fatal("ambiguous or split scope")
		}
	}
	s.Rules[1].Fixed["talker"] = "wxid_fixture"
	s.Rules[1].Digest = ""
	if Validate(s) == nil {
		t.Fatal("missing digest accepted")
	}
	no, yes := false, true
	unsafe := Tool{Name: wechatResolve, ReadOnlyHint: &yes, destructive: &yes, Digest: strings.Repeat("d", 64)}
	if _, e := wechatTool([]Tool{unsafe}, wechatResolve); e == nil {
		t.Fatal("destructive tool accepted")
	}
	unsafe.ReadOnlyHint = &no
	unsafe.destructive = &no
	if _, e := wechatTool([]Tool{unsafe}, wechatResolve); e == nil {
		t.Fatal("non-readonly tool accepted")
	}
}

func TestWechatQuickMacPickerAndCalls(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Mac sandbox")
	}
	home, _, _ := quickWechatFixture(t)
	m := New()
	t.Cleanup(m.Reset)
	ctx := context.Background()
	out, e := m.WechatChoices(ctx, home, "合成")
	if e != nil || len(out) != 1 || out[0].ID != "123@chatroom" || out[0].Name != "合成群" || !validDigest.MatchString(out[0].Pin) {
		t.Fatal("picker", e)
	}
	id := ScopedID("wechat", "sample", out[0].ID)
	s, e := m.WechatPreset(ctx, home, id, out[0].ID)
	if e != nil || len(s.Rules) != 2 || s.SourceDigest != out[0].Pin || !InProject(s, "sample") {
		t.Fatal("preset", e)
	}
	pooled := func() *stdioWire {
		t.Helper()
		m.poolMu.Lock()
		defer m.poolMu.Unlock()
		if m.wechat == nil || !m.wechat.idle() {
			t.Fatal("missing idle sandboxed process")
		}
		return m.wechat.wire
	}
	w := pooled()
	for _, tool := range wechatSearches {
		reply, e := m.Call(ctx, s, tool, map[string]any{"keyword": "合成"}, "read")
		if e != nil {
			t.Fatal(e)
		}
		verifyWechatProjection(t, reply)
		if pooled() != w {
			t.Fatal("sandboxed calls did not reuse the same process")
		}
	}
	if e := os.WriteFile(filepath.Join(home, "drift"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := m.Call(ctx, s, wechatSearches[0], map[string]any{"keyword": "合成"}, "read"); !errors.Is(e, errUnsafe) {
		t.Fatal("unexpected digest drift result", e)
	}
	if _, e := os.Stat(w.dir); !os.IsNotExist(e) || w.alive() {
		t.Fatal("sandboxed process retained after definition drift")
	}
	if e := os.Remove(filepath.Join(home, "drift")); e != nil {
		t.Fatal(e)
	}
	if _, e := m.Call(ctx, s, wechatSearches[0], map[string]any{"keyword": "合成"}, "read"); e != nil || pooled() == w {
		t.Fatal("expected a clean process after drift", e)
	}
}

func wechatFakeReply(tool string) map[string]any {
	id := map[string]any{"talker": "123@chatroom", "local_id": 12345}
	message := map[string]any{"id": id, "chat": map[string]any{"talker": "123@chatroom", "display_name": "PRIVATE"},
		"sender": "示例成员", "sender_wxid": "wxid_hidden", "text": "合成消息 wxid_hidden /Users/example/PRIVATE",
		"time_iso": "2026-12-05T09:15:00+08:00", "debug": "PRIVATE", "quote": map[string]any{"text": "PRIVATE"}}
	data := map[string]any{"query": map[string]any{"chat": "123@chatroom"}, "candidates": []any{"PRIVATE"}}
	reply := map[string]any{"ok": true, "data": data}
	if tool == "wechat_search_messages" {
		reply["tool"] = "search"
		data["messages"] = []any{message}
	} else {
		reply["tool"] = "search_with_context"
		contextRow := map[string]any{"id": map[string]any{"talker": "123@chatroom"}, "text": "合成上下文", "sender": "wxid_hidden", "context_role": "before"}
		window := map[string]any{"messages": []any{contextRow}, "query": map[string]any{"talker": "123@chatroom", "anchor": id}}
		data["hits"] = []any{map[string]any{"anchor_id": id, "message": message, "context": window, "context_error": "PRIVATE"}}
	}
	return reply
}
func verifyWechatProjection(t *testing.T, result any) {
	t.Helper()
	b, e := json.Marshal(result)
	if e != nil || !strings.Contains(string(b), "合成消息") || !strings.Contains(string(b), "示例成员") {
		t.Fatal("missing expected search result")
	}
	for _, bad := range []string{"wxid_hidden", "PRIVATE", "123@chatroom", "/Users/", "local_id", "sender_wxid", "anchor_id"} {
		if strings.Contains(string(b), bad) {
			t.Fatal("private field echoed")
		}
	}
}
func TestWechatQuickReplyScope(t *testing.T) {
	bound := map[string]any{"talker": "123@chatroom", "limit": 1}
	for _, tool := range wechatSearches {
		reply := wechatFakeReply(tool)
		out, e := wechatFiltered(tool, bound, reply)
		if e != nil {
			t.Fatal(e)
		}
		verifyWechatProjection(t, out)
		data := wechatObject(reply["data"])
		if tool == "wechat_search_messages" {
			row := wechatObject(data["messages"].([]any)[0])
			wechatObject(row["chat"])["talker"] = "wxid_other"
		} else {
			hit := wechatObject(data["hits"].([]any)[0])
			row := wechatObject(wechatObject(hit["context"])["messages"].([]any)[0])
			delete(row, "id")
			b, _ := json.Marshal(out)
			if !strings.Contains(string(b), "合成上下文") {
				t.Fatal("missing scoped context")
			}
		}
		if _, e := wechatFiltered(tool, bound, reply); !errors.Is(e, errUnsafe) {
			t.Fatal("cross-chat or unscoped reply")
		}
	}
	reply := wechatFakeReply(wechatSearches[0])
	data := wechatObject(reply["data"])
	data["messages"] = []any{}
	if _, e := wechatFiltered(wechatSearches[0], bound, reply); e != nil {
		t.Fatal("expected empty results")
	}
	wechatObject(data["query"])["chat"] = "other"
	if _, e := wechatFiltered(wechatSearches[0], bound, reply); !errors.Is(e, errUnsafe) {
		t.Fatal("wrong scope")
	}
}
func TestWechatSnippetRedactsBeforeRuneLimit(t *testing.T) {
	const talker = "123@chatroom"
	full := strings.Repeat("语🙂", 400)
	prefix := strings.Repeat("文", 796)
	for _, tc := range []struct {
		text, want          string
		upstream, truncated bool
	}{
		{full, full, false, false},
		{full + "尾", full, false, true},
		{prefix + "/Users/fixture/hidden 后", prefix + "[隐去]", false, true},
		{prefix + "wxid_hidden 后", prefix + "[隐去]", false, true},
		{"wxid_" + strings.Repeat("x", 900), "[隐去]", false, true},
		{"短消息", "短消息", true, true},
	} {
		msg := map[string]any{"id": map[string]any{"talker": talker}, "text": tc.text, "text_truncated": tc.upstream}
		out, err := wechatSnippet(msg, talker)
		if err != nil || out["text"] != tc.want || out["text_truncated"] != tc.truncated {
			t.Fatalf("unexpected redaction or truncation: %v", err)
		}
	}
	// An oversized nested fallback must not discard the rest of the response.
	reply := wechatFakeReply(wechatSearches[1])
	hit := wechatObject(wechatObject(reply["data"])["hits"].([]any)[0])
	row := wechatObject(wechatObject(hit["context"])["messages"].([]any)[0])
	delete(row, "text")
	row["match"] = full + "尾"
	out, err := wechatFiltered(wechatSearches[1], map[string]any{"talker": talker, "limit": 1}, reply)
	if err != nil {
		t.Fatal(err)
	}
	nested := out["hits"].([]map[string]any)[0]["context"].(map[string]any)["messages"].([]map[string]any)[0]
	if nested["text"] != full || nested["text_truncated"] != true {
		t.Fatal("long context was lost")
	}
	verifyWechatProjection(t, out)
}

func TestWechatQuickStableSource(t *testing.T) {
	home, root, _ := quickWechatFixture(t)
	s, err := wechatSource(home, ScopedID("wechat", "sample", "123@chatroom"))
	if err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		if _, e := quickWechatEnvironment(s); (e == nil) != want {
			t.Fatalf("expected source match %t: %v", want, e)
		}
	}
	config := filepath.Join(home, ".config/wxcli/config.json")
	if err := os.Chtimes(config, time.Unix(1, 0), time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := os.WriteFile(config, []byte("in-place synthetic refresh"), 0600); err != nil {
		t.Fatal(err)
	}
	check(true)
	for _, mode := range []os.FileMode{0400, 0644, 0640, 0601, 0700, 0600} {
		if err := os.Chmod(config, mode); err != nil {
			t.Fatal(err)
		}
		check(mode == 0400 || mode == 0600 || mode == 0700)
	}
	alias := home + "/alias"
	if err := os.Link(config, alias); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{0777, 0700} {
		if err := os.Chmod(home+"/.wechat-cli", mode); err != nil {
			t.Fatal(err)
		}
		check(mode == 0700)
	}
	py := filepath.Join(root, ".venv/bin/python")
	if err := os.Remove(py); err != nil {
		t.Fatal(err)
	}
	check(false)
	for _, target := range []string{home + "/python3.13.1", home + "/python3.13.2", t.TempDir() + "/python3"} {
		if err := os.WriteFile(target, []byte("synthetic "+target), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, py); err != nil {
			t.Fatal(err)
		}
		check(false)
		if err := os.Chmod(target, 0700); err != nil {
			t.Fatal(err)
		}
		check(strings.HasPrefix(target, home+"/"))
		if err := os.Remove(py); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(py, []byte("synthetic interpreter"), 0700); err != nil {
		t.Fatal(err)
	}
	check(true)
	for _, rel := range []string{wechatLauncher, "/bin/wechat-cli", "/service-policy.json", "/bin/libWCDB.dylib",
		"/src/wechat_codex_gateway/__init__.py", "/src/wechat_codex_gateway/gateway.py", "/src/wechat_codex_gateway/server.py"} {
		path := root + rel
		original, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(original, 'x'), 0600); err != nil {
			t.Fatal(err)
		}
		check(false)
		if err := os.WriteFile(path, original, 0600); err != nil {
			t.Fatal(err)
		}
		check(true)
	}
	if err := os.Rename(config, alias); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := os.Symlink(alias, config); err != nil {
		t.Fatal(err)
	}
	check(false)
}

func TestWechatQuickAccountRotation(t *testing.T) {
	home, _, _ := quickWechatFixture(t)
	s, e := wechatSource(home, ScopedID("wechat", "sample", "123@chatroom"))
	if e != nil {
		t.Fatal(e)
	}
	temp := filepath.Join(home, "replacement")
	if e := os.WriteFile(temp, []byte("synthetic"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Rename(temp, filepath.Join(home, ".config/wxcli/config.json")); e != nil {
		t.Fatal(e)
	}
	if _, e := quickWechatEnvironment(s); e == nil {
		t.Fatal("rotated reader configuration accepted")
	}
	if _, e := quickWechatReply(s, wechatSearches[0], map[string]any{"talker": "123@chatroom", "limit": 1}, wechatFakeReply(wechatSearches[0])); e == nil {
		t.Fatal("in-flight account change ignored")
	}
}
