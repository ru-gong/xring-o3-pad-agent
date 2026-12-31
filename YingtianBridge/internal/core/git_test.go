package core

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func fixtureProject(t *testing.T) Project {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	return Project{ID: "fixture", Name: "测试项目", Root: root, Enabled: true, Dirs: []string{"docs"}, AllowWrite: true}
}

func fixtureWrite(t *testing.T, p Project, name, value string) {
	t.Helper()
	path := filepath.Join(p.Root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
}

// Only use git to generate fixtures under t.TempDir. No user config, worktree,
// hooks or network. The application code itself never starts a Git process.
func fixtureGit(t *testing.T, p Project, input string, args ...string) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git required to create temporary fixtures")
	}
	cmd := exec.Command(git, args...)
	cmd.Dir = p.Root
	cmd.Env = []string{"HOME=" + p.Root, "PATH=/usr/bin:/bin:/usr/local/bin", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C"}
	cmd.Stdin = strings.NewReader(input)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture failed %v %s", err, out)
	}
}

func TestGitScopedReadOnly(t *testing.T) {
	p := fixtureProject(t)
	fixtureGit(t, p, "", "init", "--template=", "--quiet")
	const original = "This is a line long enough to use two pack size bytes.\n"
	fixtureWrite(t, p, "docs/note.md", original)
	fixtureWrite(t, p, "docs/gone.md", "deleted\n")
	fixtureWrite(t, p, "docs/same.md", "same")
	fixtureWrite(t, p, "docs/key.pem", "protected")
	fixtureWrite(t, p, "docs/redacted.md", "-----BEGIN PRIVATE KEY-----")
	fixtureWrite(t, p, "restricted/secret.md", "other project")
	fixtureGit(t, p, "", "add", "docs", "restricted")
	fixtureWrite(t, p, "docs/note.md", "updated\n")
	fixtureWrite(t, p, "docs/new.md", "not staged")
	fixtureWrite(t, p, "docs/key.pem", "changed")
	fixtureWrite(t, p, "docs/redacted.md", "changed")
	fixtureWrite(t, p, "restricted/secret.md", "changed")
	if err := os.Remove(filepath.Join(p.Root, "docs/gone.md")); err != nil {
		t.Fatal(err)
	}
	old, err := os.ReadFile(filepath.Join(p.Root, ".git/index"))
	if err != nil {
		t.Fatal(err)
	}
	// A CLI-based implementation would execute these configured commands.
	fixtureWrite(t, p, ".git/config", "[core]\n\tfsmonitor = !touch marker\n[diff]\n\texternal = touch marker\n")
	fixtureWrite(t, p, ".gitattributes", "*.md filter=untrusted diff=untrusted\n")
	view, err := p.gitStatus()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(view)
	for _, word := range []string{"docs/gone.md", "deleted", "docs/note.md", "modified", "worktree-vs-index"} {
		if !bytes.Contains(raw, []byte(word)) {
			t.Fatalf("missing %q in %s", word, raw)
		}
	}
	for _, word := range []string{"restricted", "secret.md", "key.pem", "new.md", "same.md"} {
		if bytes.Contains(raw, []byte(word)) {
			t.Fatalf("unexpected path %s", word)
		}
	}
	for _, name := range []string{"docs/redacted.md", "docs/key.pem", "restricted/secret.md", "docs/../restricted/secret.md", "docs/new.md", ".git/config", "."} {
		if _, err := p.gitDiff(name); err == nil {
			t.Fatalf("should not diff %q", name)
		}
	}
	view, err = p.gitDiff("docs/gone.md")
	if err != nil || view.(map[string]any)["deleted"] != true {
		t.Fatal("deletion", err)
	}
	view, err = p.gitDiff("docs/same.md")
	if err != nil || view.(map[string]any)["diff"] != "" {
		t.Fatal("unchanged diff", err)
	}
	view, err = p.gitDiff("docs/note.md")
	if err != nil {
		t.Fatal(err)
	}
	if diff := view.(map[string]any)["diff"].(string); !strings.Contains(diff, "-This is a line") || !strings.Contains(diff, "+updated") {
		t.Fatal("bad diff", diff)
	}
	after, err := os.ReadFile(filepath.Join(p.Root, ".git/index"))
	if err != nil || !bytes.Equal(old, after) {
		t.Fatal("index modified")
	}
	for _, s := range []string{"marker", ".git/index.lock"} {
		if _, err := os.Stat(filepath.Join(p.Root, s)); !os.IsNotExist(err) {
			t.Fatal("git side effect")
		}
	}
	p.Enabled = false
	if _, err := p.gitStatus(); err == nil {
		t.Fatal("disabled project")
	}
}

func TestGitPackedAndMetadataRestrictions(t *testing.T) {
	p := fixtureProject(t)
	fixtureGit(t, p, "", "init", "--template=", "--quiet")
	const base = "only the staged base version of this note"
	fixtureWrite(t, p, "docs/note.md", base)
	fixtureGit(t, p, "", "add", "docs")
	fixtureWrite(t, p, "docs/note.md", "new")
	id := gitBlobHash(base)
	hash := hex.EncodeToString(id[:])
	loose := filepath.Join(p.Root, ".git/objects", hash[:2], hash[2:])
	moved := filepath.Join(p.Root, "temporary-copy")
	if err := os.Rename(loose, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, loose); err != nil {
		t.Fatal(err)
	}
	if _, err := p.gitDiff("docs/note.md"); err == nil {
		t.Fatal("object symlink accepted")
	}
	if err := os.Remove(loose); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(moved, loose); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, p, hash+"\n", "pack-objects", "--no-reuse-delta", ".git/objects/pack/pack")
	if err := os.Rename(loose, moved); err != nil {
		t.Fatal(err)
	}
	diff, err := p.gitDiff("docs/note.md")
	if err != nil || !strings.Contains(diff.(map[string]any)["diff"].(string), base) {
		t.Fatal("full packed object", err)
	}
	index := filepath.Join(p.Root, ".git/index")
	if err := os.Rename(index, index+".tmp"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(index+".tmp", index); err != nil {
		t.Fatal(err)
	}
	if _, err := p.gitStatus(); err == nil {
		t.Fatal("index symlink accepted")
	}
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	fixtureWrite(t, p, ".git/index", "DIRC"+strings.Repeat("x", 96))
	if _, err := p.gitStatus(); err == nil {
		t.Fatal("corrupt index accepted")
	}
}
