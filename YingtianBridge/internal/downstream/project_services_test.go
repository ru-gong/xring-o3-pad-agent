package downstream

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func projectDir(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func writeManifest(t *testing.T, root, path, content string) {
	t.Helper()
	dst := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestProjectServicesOnlySuggestsNames(t *testing.T) {
	root := projectDir(t)
	writeManifest(t, root, ".mcp.json", `{"mcpServers": {
		"local":{"command":"/missing/PRIVATE","args":["PRIVATE"],"env":{"key":"PRIVATE"}},
		"other":{"enabled":false},"alpha":{"enabled":true},"bad/PRIVATE":{},
		"ignored":{"disabled":true},"node_repl":{},"computer-use":{},
		"agy-powertools_external":{},"enterprise-agent-memory":{}
	}}`)
	writeManifest(t, root, ".vscode/mcp.json", `{"servers":{
		"Other":{"disabled":false},"other":{},"alpha":{},"vscode":{"url":"https://PRIVATE.invalid"},
		"disabled":{"enabled":"false"},"skipped":{"disabled":null},"override":{}
	},"inputs":[{"id":"PRIVATE"}]}`)
	writeManifest(t, root, ".codex/config.toml", `
[mcp_servers.override]
enabled=false
[mcp_servers.local]
command="/missing/PRIVATE"
[mcp_servers.codex]
url="https://PRIVATE.invalid"
enabled=true
[mcp_servers.codex.http_headers]
x="PRIVATE"
`)
	writeManifest(t, root, "nested/.mcp.json", `{"mcpServers":{"PRIVATE":{}}}`)
	result := DiscoverProject(root)
	out, err := json.Marshal(result)
	if err != nil || string(out) != `{"names":["Other","alpha","codex","local","vscode"],"issues":[]}` {
		t.Fatal("expected only enabled, distinct, unprotected, case-sensitive service names")
	}
}

func TestProjectServiceLimitsAndSanitizedIssues(t *testing.T) {
	root := projectDir(t)
	if b, err := json.Marshal(DiscoverProject(root)); err != nil || string(b) != `{"names":[],"issues":[]}` {
		t.Fatal("a project without manifests should have no suggestions or issues")
	}
	writeManifest(t, root, ".vscode/mcp.json", `{"servers":{"valid":{}}}`)
	writeManifest(t, root, ".codex/config.toml", `[mcp_servers.PRIVATE`)
	for _, body := range []string{
		`{"mcpServers":{"PRIVATE":{}}} trailing`,
		`{"mcpServers":{"PRIVATE":null}}`,
		`{"mcpServers":{"PRIVATE":{"enabled":false},"PRIVATE":{}}}`,
		`{"mcpServers":{"PRIVATE":{"disabled":true,"disabled":false}}}`,
		`{"mcpServers":{"PRIVATE":{}}}` + strings.Repeat(" ", manifestLimit),
	} {
		writeManifest(t, root, ".mcp.json", body)
		r := DiscoverProject(root)
		issues := strings.Join(r.Issues, " ")
		if !slices.Equal(r.Names, []string{"valid"}) || len(r.Issues) != 2 ||
			strings.Contains(issues, "PRIVATE") || strings.Contains(issues, root) {
			t.Fatal("malformed manifests must return only sanitized file diagnostics")
		}
	}
	ids := make(map[string]any)
	for i := 0; i < serviceLimit; i++ {
		ids[fmt.Sprintf("service%d", i)] = struct{}{}
	}
	many, err := json.Marshal(map[string]any{"mcpServers": ids})
	if err != nil {
		t.Fatal(err)
	}
	writeManifest(t, root, ".mcp.json", string(many))
	if r := DiscoverProject(root); len(r.Names) > 0 || len(r.Issues) == 0 {
		t.Fatal("should not suggest a partial set on a combined manifest overflow")
	}
}

func TestProjectServicesNoLinksOrSpecialFiles(t *testing.T) {
	root, other := projectDir(t), projectDir(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	denied := func(dir string) {
		t.Helper()
		if r := DiscoverProject(dir); len(r.Names) != 0 || len(r.Issues) == 0 {
			t.Fatal("unsafe project manifest not blocked")
		}
	}
	writeManifest(t, other, ".mcp.json", `{"mcpServers":{"outside":{}}}`)
	writeManifest(t, other, ".codex/config.toml", `[mcp_servers.outside]`)
	writeManifest(t, other, ".vscode/mcp.json", `{"servers":{"outside":{}}}`)
	for _, item := range []string{".mcp.json", ".codex", ".vscode"} {
		loc := filepath.Join(root, item)
		must(os.Symlink(filepath.Join(other, item), loc))
		denied(root)
		must(os.Remove(loc))
	}
	manifest := filepath.Join(root, ".mcp.json")
	must(os.Link(filepath.Join(other, ".mcp.json"), manifest))
	denied(root)
	must(os.Remove(manifest))
	must(unix.Mkfifo(manifest, 0600))
	denied(root)
	must(os.Remove(manifest))
	alias := filepath.Join(root, "alias")
	writeManifest(t, other, "nested/.mcp.json", `{"mcpServers":{"outside":{}}}`)
	must(os.Symlink(other, alias))
	denied(alias)
	denied(alias + "/nested")
	denied(root + "/../other")
	denied("relative")
	denied("/")
}
