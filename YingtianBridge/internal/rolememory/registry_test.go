package rolememory

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const testConfig = `
enabled: true
status: shadow
database:
  schema: agent_memory
  default_url: postgresql:///postgres
registry:
  agents_file: agent-registry.yaml
  sources_file: source-registry.yaml
sensitive_classification_access:
  people_restricted: [beta]
  secret: [alpha]
`
const testAgents = `
agents:
 - agent_id: alpha
   display_name: 合成岗
   primary_namespace: agent.alpha
   source_ids: [doc, other, shared, people, disabled]
   thread_ids: [DO_NOT_INCLUDE]
 - {agent_id: beta, display_name: 对照岗, thread_ids: [fixture], primary_namespace: agent.beta}
 - {agent_id: noroute, display_name: 无路由, primary_namespace: agent.noroute}
 - {agent_id: gamma, display_name: 停用, primary_namespace: agent.gamma, enabled: false}
 - {agent_id: delta, display_name: 无记忆, primary_namespace: agent.delta, semantic_memory_enabled: false}
 - {agent_id: epsilon, display_name: 历史, primary_namespace: agent.epsilon, lifecycle: retired}
 - {agent_id: zeta, display_name: 路由, primary_namespace: agent.zeta, dual_routing_only: true}
`
const testSources = `
sources:
 - {source_id: doc, owner_agent_id: alpha, namespace: agent.alpha}
 - {source_id: other, owner_agent_id: beta, namespace: agent.alpha}
 - {source_id: shared, owner_agent_id: alpha, namespace: corporate}
 - {source_id: people, owner_agent_id: alpha, namespace: agent.alpha, classification: people_restricted}
 - {source_id: disabled, owner_agent_id: alpha, namespace: agent.alpha, semantic_index: false}
 - {source_id: unknown, owner_agent_id: alpha, namespace: agent.alpha}
`

func write(t *testing.T, path, body string) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(path, []byte(body), 0600); e != nil {
		t.Fatal(e)
	}
}

func fixture(t *testing.T) string {
	t.Helper()
	h, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	root := filepath.Join(h, "service")
	write(t, h+"/.codex/config.toml", fmt.Sprintf(`[mcp_servers.enterprise-agent-memory]
command=%q
enabled=true
[mcp_servers.enterprise-agent-memory.env]
AGENT_MEMORY_CONFIG=%q
`, root+"/.venv/bin/agent-memory-mcp", root+"/config/agent-memory.yaml"))
	write(t, root+"/.venv/bin/agent-memory-mcp", "not executable; do not launch")
	write(t, root+"/config/agent-memory.yaml", testConfig)
	write(t, root+"/config/agent-registry.yaml", testAgents)
	write(t, root+"/config/source-registry.yaml", testSources)
	return h
}

func TestRolesMetadataAndScope(t *testing.T) {
	h := fixture(t)
	roles, e := List(t.Context(), h)
	if e != nil || len(roles) != 2 || roles[0].ID != "alpha" || roles[0].Name != "合成岗" || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(roles[0].Pin) {
		t.Fatalf("unexpected roles: %+v %v", roles, e)
	}
	b, _ := json.Marshal(roles)
	for _, s := range []string{h, "DO_NOT_INCLUDE", "source_ids", "agent.alpha", "postgres", "secret"} {
		if strings.Contains(string(b), s) {
			t.Fatalf("leaked %q", s)
		}
	}
	a, e := resolve(h, "alpha", roles[0].Pin)
	if e != nil || len(a.sources) != 1 || a.sources["doc"] != "internal" || slices.Contains(a.classes, "secret") || slices.Contains(a.classes, "people_restricted") {
		t.Fatalf("scope error: %+v %v", a, e)
	}
	if _, e = resolve(h, "alpha", roles[1].Pin); e == nil {
		t.Fatal("different role shared pin")
	}
	write(t, h+"/service/config/source-registry.yaml", strings.Replace(testSources, "source_id: doc", "source_id: changed", 1))
	if _, e = resolve(h, "alpha", roles[0].Pin); e == nil {
		t.Fatal("source change accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e = List(ctx, h); e == nil {
		t.Fatal("cancelled")
	}
}

func TestRoleMemoryServiceIDMatchingAndOverride(t *testing.T) {
	h := fixture(t)
	root := filepath.Join(h, "service")
	t.Setenv("YTB_ROLE_MEMORY_MCP", "custom-agent-memory")
	if _, e := List(t.Context(), h); e == nil {
		t.Fatal("mismatched YTB_ROLE_MEMORY_MCP accepted")
	}
	write(t, h+"/.codex/config.toml", fmt.Sprintf(`[mcp_servers.enterprise-agent-memory]
command=%q
enabled=true
[mcp_servers.enterprise-agent-memory.env]
AGENT_MEMORY_CONFIG=%q
[mcp_servers.custom-agent-memory]
command=%q
enabled=true
[mcp_servers.custom-agent-memory.env]
AGENT_MEMORY_CONFIG=%q
`, root+"/.venv/bin/agent-memory-mcp", root+"/config/agent-memory.yaml",
		root+"/.venv/bin/agent-memory-mcp", root+"/config/agent-memory.yaml"))
	if roles, e := List(t.Context(), h); e != nil || len(roles) != 2 {
		t.Fatalf("explicit YTB_ROLE_MEMORY_MCP failed: %v", e)
	}
	t.Setenv("YTB_ROLE_MEMORY_MCP", "")
	if _, e := List(t.Context(), h); e == nil {
		t.Fatal("ambiguous multiple *-agent-memory entries accepted")
	}
}

func cachedRegistry() *registrySnapshot {
	registryCache.Lock()
	defer registryCache.Unlock()
	return registryCache.entry
}

func TestRegistryCacheReuse(t *testing.T) {
	h := fixture(t)
	roles, err := List(t.Context(), h)
	if err != nil {
		t.Fatal(err)
	}
	entry := cachedRegistry()
	if entry == nil {
		t.Fatal("missing snapshot")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 10 {
				got, err := List(t.Context(), h)
				if err != nil || !slices.Equal(got, roles) {
					t.Error("cached roles changed")
					return
				}
				a, err := resolve(h, "alpha", roles[0].Pin)
				if err != nil || a.sources["doc"] != "internal" || !slices.Contains(a.classes, "internal") {
					t.Error("cached access changed")
					return
				}
				a.classes[0] = "other"
				delete(a.sources, "doc")
			}
		})
	}
	wg.Wait()
	if cachedRegistry() != entry {
		t.Fatal("unchanged registry was reparsed")
	}
}

func TestRegistryCacheInvalidation(t *testing.T) {
	h := fixture(t)
	roles, err := List(t.Context(), h)
	if err != nil {
		t.Fatal(err)
	}
	for i, path := range []string{h + "/.codex/config.toml", h + "/service/config/agent-memory.yaml",
		h + "/service/config/agent-registry.yaml", h + "/service/config/source-registry.yaml"} {
		prev := cachedRegistry()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		write(t, path, string(b)+"\n# update\n")
		next, err := List(t.Context(), h)
		if err != nil || cachedRegistry() == prev {
			t.Fatalf("%s: missing refresh: %v", filepath.Base(path), err)
		}
		// Only the YAML contents and registration location enter the pin.
		if (next[0].Pin == roles[0].Pin) != (i == 0) {
			t.Fatalf("%s: unexpected pin", filepath.Base(path))
		}
		roles = next
	}
}

func TestRegistryCacheSameSizeChange(t *testing.T) {
	for _, replace := range []bool{false, true} {
		h := fixture(t)
		path := h + "/service/config/agent-registry.yaml"
		stamp := time.Unix(1710000000, 123000000)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		roles, err := List(t.Context(), h)
		if err != nil {
			t.Fatal(err)
		}
		changed := strings.Replace(testAgents, "合成岗", "新岗位", 1)
		if replace {
			write(t, path+".new", changed)
			if err := os.Rename(path+".new", path); err != nil {
				t.Fatal(err)
			}
		} else {
			write(t, path, changed)
			stamp = stamp.Add(time.Millisecond)
		}
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		if _, err := resolve(h, "alpha", roles[0].Pin); err != denied {
			t.Fatalf("stale pin accepted after same-size edit (replace=%t)", replace)
		}
	}
}

func TestMetadataRejectsOverridesAndDrift(t *testing.T) {
	for _, value := range []string{"postgres://example.invalid/postgres", "postgresql:///postgres?host=elsewhere", "postgresql://user:pw@localhost/postgres", "postgresql:///db%23anything", "service=x", "postgresql:///a/b"} {
		h := fixture(t)
		write(t, h+"/service/config/agent-memory.yaml", strings.Replace(testConfig, "postgresql:///postgres", value, 1))
		if _, e := List(t.Context(), h); e != denied {
			t.Fatal("unsafe configuration")
		}
	}
	for _, mutate := range []func(string) error{
		func(h string) error { return os.Chmod(h+"/.codex/config.toml", 0666) },
		func(h string) error { return os.Chmod(h+"/service/.venv/bin/agent-memory-mcp", 0666) },
		func(h string) error { return os.Link(h+"/service/config/agent-registry.yaml", h+"/mirror") },
		func(h string) error {
			if e := os.Rename(h+"/service/config", h+"/conf"); e != nil {
				return e
			}
			return os.Symlink(h+"/conf", h+"/service/config")
		},
		func(h string) error {
			b, e := os.ReadFile(h + "/.codex/config.toml")
			if e != nil {
				return e
			}
			write(t, h+"/.codex/config.toml", strings.Replace(string(b), "enabled=true", "enabled=false", 1))
			return nil
		},
		func(h string) error {
			write(t, h+"/service/config/agent-registry.yaml", testAgents+" - {agent_id: alpha, primary_namespace: agent.dup}\n")
			return nil
		},
	} {
		h := fixture(t)
		if _, err := List(t.Context(), h); err != nil {
			t.Fatal(err)
		}
		if e := mutate(h); e != nil {
			t.Fatal(e)
		}
		if _, e := List(t.Context(), h); e != denied || cachedRegistry() != nil {
			t.Fatal("unsafe source with cached registry")
		}
		if _, e := List(t.Context(), h); e != denied {
			t.Fatal("unsafe source")
		}
	}
}

func TestRegistryStatusAllowlist(t *testing.T) {
	h := fixture(t)
	for _, status := range []string{"shadow", "active", "production", "disabled", "preview", "ACTIVE", ""} {
		cfg := strings.Replace(testConfig, "status: shadow", "status: "+status, 1)
		for _, enabled := range []bool{true, false} {
			write(t, h+"/service/config/agent-memory.yaml", strings.Replace(cfg, "enabled: true", fmt.Sprintf("enabled: %t", enabled), 1))
			_, err := List(t.Context(), h)
			want := enabled && (status == "shadow" || status == "active" || status == "production")
			if (err == nil) != want {
				t.Fatalf("status %q enabled %t: %v", status, enabled, err)
			}
		}
	}
}

func TestDocumentVisibilityAndPrecision(t *testing.T) {
	h := fixture(t)
	path := h + "/docs/lab.txt"
	write(t, path, "disk body must never be read")
	if err := os.Chmod(path, 0000); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, delta := range []time.Duration{0, 1999 * time.Nanosecond, -1999 * time.Nanosecond, 2 * time.Microsecond, -2 * time.Microsecond, time.Hour} {
		ok, stale := visible(h, "document", path, info.ModTime().Add(delta))
		if !ok || stale != (delta.Abs() >= 2*time.Microsecond) {
			t.Fatalf("offset %v: visible=%t stale=%t", delta, ok, stale)
		}
	}
	for link, target := range map[string]string{h + "/alias": h + "/docs", h + "/link": path} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".hidden/lab.txt", "密码.txt", "AGENTS.md", "sessions/lab.txt"} {
		write(t, h+"/"+name, "fixture")
	}
	for _, bad := range []string{h + "/alias/lab.txt", h + "/link", h + "/docs", h + "/missing", h + "/.hidden/lab.txt",
		h + "/密码.txt", h + "/%41GENTS.md", h + "/sessions/lab.txt", h + "//docs/lab.txt", h + "/docs/../docs/lab.txt", h + "/%xx", h + "-other/file"} {
		if ok, stale := visible(h, "document", bad, time.Time{}); ok || stale {
			t.Fatalf("unsafe document: %q", bad)
		}
	}
}

func TestIndexedResultProjection(t *testing.T) {
	h := fixture(t)
	path := h + "/report"
	write(t, path, "disk-only")
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	var result searchResult
	prefix := strings.Repeat("题", 92)
	for _, c := range []candidate{
		{source: "memory", title: "cookie=blocked"},
		{source: "memory", body: strings.Repeat("字", 400) + " password=blocked"},
		{source: "document", path: h + "/missing"},
		{source: "memory", title: prefix + "file:///fixture/blocked", body: "摘要 codex://thread/blocked"},
		{source: "document", path: path, stamp: info.ModTime().Add(-time.Hour), body: "摘要 /Users/blocked 结束"},
	} {
		result.add(c, h, "pin", "摘要")
	}
	out := result.response()
	hits := out["results"].([]hit)
	notice := out["notice"].(string)
	if out["filteredCount"] != 3 || out["staleCount"] != 1 || len(hits) != 2 ||
		!strings.Contains(notice, "过滤") || !strings.Contains(notice, "过期") {
		t.Fatal("incorrect counts or notice")
	}
	if hits[0].Stale || hits[0].Title != prefix+"[隐去]" || hits[0].Excerpt != "摘要 [隐去]" ||
		!hits[1].Stale || hits[1].Excerpt != "摘要 [隐去] 结束" {
		t.Fatal("unexpected title, indexed excerpt or stale marker")
	}
	raw, err := json.Marshal(out)
	if err != nil || strings.Count(string(raw), `"stale":`) != 1 || strings.Contains(string(raw), "blocked") ||
		strings.Contains(string(raw), "disk-only") || strings.Contains(string(raw), h) {
		t.Fatal("unsafe result serialization")
	}
}

func TestVisibleAndQueryValidation(t *testing.T) {
	h := fixture(t)
	for _, loc := range []string{"AGENTS.md", "codex://conversation/id", "Antigravity://test", "/内部交互/飞书工作台快照/old"} {
		if ok, stale := visible(h, "memory", loc, time.Now()); ok || stale {
			t.Fatalf("exposed %q", loc)
		}
	}
	for _, s := range []string{"password: example", "postgresql:///secret", "postgres://host", "thread_id=hidden", "Bearer abc", "api_key = test",
		"-----BEGIN RSA PRIVATE KEY-----", "client_secret=x", "access_token=x", "refresh_token=x", "token=x", "secret=x", "private_key=x",
		"Authorization: x", "Cookie: x", `"session_id":"x"`, "密码：x", "私钥=x", "密钥:x", "sk-0123456789ABC_-x", "Agent 最终回答：", "historical_chat_episode", "用户请求："} {
		if !hardSecretText.MatchString(s) {
			t.Fatalf("did not skip %q", s)
		}
	}
	for _, s := range []string{"SK-2026-001", "sk-fixture", "sk-0123456789ABC_-"} {
		if hardSecretText.MatchString(s) {
			t.Fatalf("filtered short part number %q", s)
		}
	}
	for _, value := range []string{"codex://thread/fixture", "antigravity://desktop/fixture", "file:///etc/fixture", "/Users/sample/work", "/home/a",
		"/private/data", "/var/run", "/tmp/foo", "/opt/foo", "/Volumes/foo", "~/foo", "ABCDEF12-1234-5678-90ab-1234567890ab"} {
		if hardSecretText.MatchString(value) || snippet("前 "+value+" 后", "后") != "前 [隐去] 后" {
			t.Fatalf("expected redaction: %q", value)
		}
	}
	prefix := strings.Repeat("语", 316)
	if got := snippet(prefix+"/Users/fixture/hidden 后", "语"); got != prefix+"[隐去]" {
		t.Fatal("clipped before redaction")
	}
	body := strings.Repeat("语", 600) + "关键词" + strings.Repeat("境", 600)
	got := snippet(body, "关键词")
	if len([]rune(got)) != 320 || !strings.Contains(got, "关键词") {
		t.Fatal("excerpt")
	}
	if ok, stale := visible(h, "memory", "lab-id", time.Now()); !ok || stale {
		t.Fatal("safe reference")
	}
	roles, e := List(t.Context(), h)
	if e != nil {
		t.Fatal(e)
	}
	for _, test := range []struct {
		q string
		l int
	}{{"", 1}, {"x\x00", 1}, {"x", 0}, {"x", 11}, {strings.Repeat("x ", 9), 5}, {strings.Repeat("字", 161), 1}} {
		if data, e := search(t.Context(), h, "alpha", roles[0].Pin, test.q, test.l, h); e != denied || data != nil {
			t.Fatal("invalid input accepted")
		}
	}
}

func TestDisableFlags(t *testing.T) {
	for _, suffix := range []string{"disabled: true", "---\nenabled: false"} {
		h := fixture(t)
		write(t, h+"/service/config/agent-memory.yaml", testConfig+suffix)
		if _, e := List(t.Context(), h); e != denied {
			t.Fatal("invalid config or service disable ignored")
		}
	}
	for _, setting := range []string{"disabled=true", `disabled_tools=["memory_search"]`, `enabled_tools=["read_other"]`, `tools.memory_search.enabled=false`} {
		h := fixture(t)
		file := h + "/.codex/config.toml"
		b, e := os.ReadFile(file)
		if e != nil {
			t.Fatal(e)
		}
		write(t, file, strings.Replace(string(b), "enabled=true", "enabled=true\n"+setting, 1))
		if _, e := List(t.Context(), h); e != denied {
			t.Fatal("MCP disable ignored", setting)
		}
	}
	for _, setting := range []string{"enabled: false", "disabled: true", "semantic_memory_enabled: false", "lifecycle: retired"} {
		h := fixture(t)
		write(t, h+"/service/config/agent-registry.yaml", strings.Replace(testAgents, "agent_id: alpha", "agent_id: alpha\n   "+setting, 1))
		roles, e := List(t.Context(), h)
		if e != nil || len(roles) != 1 || roles[0].ID != "beta" {
			t.Fatalf("agent disable ignored: %s %v", setting, e)
		}
	}
	for _, setting := range []string{"enabled: false", "disabled: true", "semantic_index: false", "ingestion: direct_only", "source_type: codex_thread_history"} {
		h := fixture(t)
		write(t, h+"/service/config/source-registry.yaml", strings.Replace(testSources, "source_id: doc", "source_id: doc, "+setting, 1))
		roles, e := registry(h)
		if e != nil || len(roles) != 2 || len(roles[0].sources) != 0 {
			t.Fatalf("source disable ignored: %s %v", setting, e)
		}
	}
}
