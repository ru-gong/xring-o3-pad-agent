package core

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"golang.org/x/sys/unix"
)

func TestFileScopeAndScan(t *testing.T) {
	p := fixtureProject(t)
	if err := p.validate(); err != nil {
		t.Fatal(err)
	}
	fixtureWrite(t, p, "docs/说明.md", "A fact\nFoo bar\n")
	fixtureWrite(t, p, "docs/sub/read.txt", "foo NEXT")
	fixtureWrite(t, p, "docs/sub/hidden.env", "foo")
	fixtureWrite(t, p, "docs/.git/config", "foo")
	fixtureWrite(t, p, "docs/secrets/note.txt", "foo")
	fixtureWrite(t, p, "docs/vendor/lib.txt", "foo")
	fixtureWrite(t, p, "docs/node_modules/index.js", "foo")
	fixtureWrite(t, p, "docs/private.md", "-----BEGIN PRIVATE KEY-----\nfoo")
	fixtureWrite(t, p, "docs/file.bin", "foo\x00")
	fixtureWrite(t, p, "docs/invalid.txt", "foo\xff")
	fixtureWrite(t, p, "docs/large.md", strings.Repeat("A", MaxFile+1))
	fixtureWrite(t, p, "docs/oversized.bin", strings.Repeat("A", MaxLargeFile+1))
	fixtureWrite(t, p, "docs-archive/private.md", "foo")
	fixtureWrite(t, p, "private/secret.md", "unapproved foo")
	mustLink := func(src, target string, hard bool) {
		f := os.Symlink
		if hard {
			f = os.Link
		}
		if err := f(filepath.Join(p.Root, src), filepath.Join(p.Root, target)); err != nil {
			t.Fatal(err)
		}
	}
	mustLink("private", "docs/redirect", false)
	mustLink("private/secret.md", "docs/alias.md", false)
	mustLink("private/secret.md", "docs/hard.md", true)
	if err := unix.Mkfifo(filepath.Join(p.Root, "docs/pipe"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", "/etc/hosts", ".", "..", "docs//说明.md", "docs/../private/secret.md", "docs/./说明.md", "docs/sub/hidden.env", "docs/redirect/secret.md", "docs/alias.md", "docs/hard.md", "docs-archive/private.md", "docs/sub", "docs/private.md", "docs/.git/config", "docs/secrets/note.txt", "docs/node_modules/index.js", "docs/vendor/lib.txt", "docs/file.bin", "docs/invalid.txt", "docs/large.md", "docs/pipe", "docs/alias.md:fork", "docs/x\u202emd.txt"} {
		if _, err := p.read(path); err == nil {
			t.Errorf("accepted %q", path)
		}
	}
	result, err := p.search(".", "foo", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	items := result["items"].([]Entry)
	if len(items) != 2 {
		t.Fatalf("scope mismatch: %#v", items)
	}
	for _, e := range items {
		if e.Path != "docs/说明.md" && e.Path != "docs/sub/read.txt" {
			t.Fatal("leaked", e.Path)
		}
	}
	list, err := p.tree(".", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range list["items"].([]Entry) {
		if !strings.HasPrefix(e.Path, "docs/") || strings.Contains(e.Path, "alias") || strings.Contains(e.Path, "hard") ||
			strings.Contains(e.Path, "redirect") || strings.Contains(e.Path, "secret") || strings.Contains(e.Path, ".git") ||
			e.Path == "docs/pipe" || e.Path == "docs/oversized.bin" {
			t.Fatal("unsafe listing", e.Path)
		}
	}
	if _, err = p.search("private", "foo", 0, 2); err == nil {
		t.Fatal("scanned private path")
	}
	if _, err = p.search("docs", strings.Repeat("x", 257), 0, 10); err == nil {
		t.Fatal("unbounded search")
	}
	result, err = p.search("docs", "foo", 0, 1)
	if err != nil || result["limited"] != true || len(result["items"].([]Entry)) != 1 {
		t.Fatal("pagination", err)
	}
	p.Enabled = false
	if _, err = p.read("docs/说明.md"); err == nil {
		t.Fatal("disabled access")
	}
}

func TestFileSwapAndIdentity(t *testing.T) {
	p := fixtureProject(t)
	fixtureWrite(t, p, "docs/note.md", "before")
	fixtureWrite(t, p, "restricted/note.md", "other")
	before, hash, err := p.snapshot("docs/note.md")
	if err != nil || before != "before" {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(p.Root, "docs"), filepath.Join(p.Root, "old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(p.Root, "restricted"), filepath.Join(p.Root, "docs")); err != nil {
		t.Fatal(err)
	}
	if _, err := p.read("docs/note.md"); err == nil {
		t.Fatal("followed redirected directory")
	}
	if err := p.apply("docs/note.md", hash, "change"); err == nil {
		t.Fatal("modified redirected file")
	}
	if err := p.apply("docs/new.md", "missing", "new"); err == nil {
		t.Fatal("wrote into redirected directory")
	}
	if b, err := os.ReadFile(filepath.Join(p.Root, "restricted/note.md")); err != nil || string(b) != "other" {
		t.Fatal("outside scope write")
	}
	if _, err := os.Stat(filepath.Join(p.Root, "restricted/new.md")); !os.IsNotExist(err) {
		t.Fatal("outside scope create")
	}
	if err := p.validate(); err == nil {
		t.Fatal("symlink grant accepted")
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(p.Root, alias); err != nil {
		t.Fatal(err)
	}
	p.Root = alias
	p.Dirs = []string{"."}
	if err := p.validate(); err == nil {
		t.Fatal("symlink root accepted")
	}
}

func TestFileVersionedWrite(t *testing.T) {
	p := fixtureProject(t)
	p.RulesFile = "docs/policy.md"
	fixtureWrite(t, p, p.RulesFile, "policy")
	for _, path := range []string{"docs/POLICY.md", "docs/Agents.MD", "docs/AGENT.md", "docs/memory.md", "docs/当前交接.md", "docs/skill.md", "docs/run.sh", "docs/new", "outside/note.md", "docs/../note.md", "docs/cred.pem", "docs/.env", "docs/config.yaml", "docs/.git/config", "docs/credentials.json", "docs/token.db"} {
		if p.writable(path) || p.apply(path, "missing", "attempt") == nil {
			t.Fatalf("writable %q", path)
		}
	}
	const path = "docs/hello.md"
	old, base, err := p.snapshot(path)
	if err != nil || old != "" || base != "missing" {
		t.Fatal("expected missing", err)
	}
	p.AllowWrite = false
	if err = p.apply(path, base, "write"); err == nil {
		t.Fatal("write with read-only grant")
	}
	p.AllowWrite = true
	if err = p.apply(path, base, "-----BEGIN PRIVATE KEY-----"); err == nil {
		t.Fatal("secret write")
	}
	if err = p.apply(path, base, "first"); err != nil {
		t.Fatal("create", err)
	}
	if err = p.apply(path, base, "overwrite"); !errors.Is(err, conflict) {
		t.Fatal("missing guard", err)
	}
	old, base, err = p.snapshot(path)
	if err != nil || old != "first" || base != digest([]byte("first")) {
		t.Fatal("bad readback")
	}
	file := filepath.Join(p.Root, path)
	if err := os.Chmod(file, 0640); err != nil {
		t.Fatal(err)
	}
	if err = p.apply(path, base, "second"); err != nil {
		t.Fatal("update", err)
	}
	if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0640 {
		t.Fatal("changed permission")
	}
	if err = p.apply(path, base, "third"); !errors.Is(err, conflict) {
		t.Fatal("stale update", err)
	}
	if text, err := p.read(path); err != nil || text != "second" {
		t.Fatal("stale content won")
	}
	if err := os.Chmod(file, 0755); err != nil {
		t.Fatal(err)
	}
	if err = p.apply(path, digest([]byte("second")), "bad"); err == nil {
		t.Fatal("overwrote executable")
	}
	if err := os.Chmod(file, 0400); err != nil {
		t.Fatal(err)
	}
	if err = p.apply(path, digest([]byte("second")), "bad"); err == nil {
		t.Fatal("overwrote read-only file")
	}
	if matches, _ := filepath.Glob(filepath.Join(p.Root, "docs/.yt-*")); len(matches) != 0 {
		t.Fatal("left temp files")
	}
}

func TestFileConcurrentCreateAndEdit(t *testing.T) {
	p := fixtureProject(t)
	const path = "docs/once.md"
	race := func(base string) {
		var wg sync.WaitGroup
		results := make(chan error, 2)
		ready := make(chan struct{})
		for _, s := range []string{"alpha" + base, "beta" + base} {
			wg.Go(func() { <-ready; results <- p.apply(path, base, s) })
		}
		close(ready)
		wg.Wait()
		close(results)
		wins := 0
		for err := range results {
			if err == nil {
				wins++
			} else if !errors.Is(err, conflict) {
				t.Fatalf("unexpected error %v", err)
			}
		}
		if wins != 1 {
			t.Fatalf("writes committed %d", wins)
		}
	}
	race("missing")
	_, base, err := p.snapshot(path)
	if err != nil {
		t.Fatal(err)
	}
	race(base)
	if matches, _ := filepath.Glob(filepath.Join(p.Root, "docs/.yt-*")); len(matches) != 0 {
		t.Fatal("left temp files")
	}
}

func TestFilePairingSecretsExcluded(t *testing.T) {
	p := fixtureProject(t)
	for _, name := range []string{"docs/YingtianPad-fixture/readme.md", "docs/yingtianpad-test.json", "docs/Pad.json", "docs/Hermes_Config.json", "docs/state.enc", "docs/settings.ENC"} {
		fixtureWrite(t, p, name, "pairingfixture")
		if p.allows(name) || p.writable(name) {
			t.Fatalf("pairing material allowed: %s", name)
		}
		if _, err := p.read(name); err == nil {
			t.Fatal("read pairing secret")
		}
	}
	list, err := p.tree(".", 0, 100)
	if err != nil || len(list["items"].([]Entry)) != 0 {
		t.Fatal("pairing material listed", err)
	}
	hits, err := p.search(".", "pairingfixture", 0, 100)
	if err != nil || len(hits["items"].([]Entry)) != 0 {
		t.Fatal("pairing material searchable", err)
	}
}

func TestInactiveProjectCanWaitForDirectorySelection(t *testing.T) {
	p := fixtureProject(t)
	p.Dirs = []string{}
	p.Enabled = false
	if err := p.validate(); err != nil || p.allows("docs/file.txt") {
		t.Fatal("inactive draft without directories should grant nothing")
	}
	p.Enabled = true
	if p.validate() == nil || p.allows("docs/file.txt") {
		t.Fatal("empty directory list must never grant access")
	}
}

func TestTreeAndSearchDraftPagination(t *testing.T) {
	p := fixtureProject(t)
	if err := p.pinDirectories(); err != nil {
		t.Fatal(err)
	}

	// Specify the exact order independently of creation order and filesystem order.
	var want []Entry
	for i := range 40 {
		want = append(want, Entry{Path: fmt.Sprintf("docs/业务%02d", i), Dir: true})
	}
	for i := range 12 {
		want = append(want, Entry{Path: fmt.Sprintf("docs/%02d.txt", i)})
	}
	for i := range 350 {
		want = append(want, Entry{Path: fmt.Sprintf("docs/draft_%03d_folder", i), Dir: true})
	}
	want = append(want, Entry{Path: "docs/DRAFT_notes.txt"})
	for _, entry := range slices.Backward(want) {
		switch {
		case !entry.Dir:
			fixtureWrite(t, p, entry.Path, "note")
		case strings.HasPrefix(entry.Path, "docs/draft_"):
			fixtureWrite(t, p, entry.Path+"/noise.txt", "目标草稿")
		default:
			if err := os.Mkdir(filepath.Join(p.Root, entry.Path), 0700); err != nil {
				t.Fatal(err)
			}
		}
	}
	const target = "docs/业务39/正文.txt"
	// A draft inside the first business directory must not preempt a later sibling.
	fixtureWrite(t, p, "docs/业务00/DrAfT_nested/noise.txt", "目标草稿")
	fixtureWrite(t, p, target, "目标一\n无关\n目标二")

	for offset := 0; offset < len(want); {
		page, err := p.tree("", offset, 0)
		if err != nil {
			t.Fatal(err)
		}
		next := min(offset+200, len(want))
		if page["total"] != len(want) || page["offset"] != offset || page["nextOffset"] != next ||
			page["limited"] != (next < len(want)) || !slices.Equal(page["items"].([]Entry), want[offset:next]) {
			t.Fatalf("unexpected tree page at %d: %.300v", offset, page)
		}
		offset = page["nextOffset"].(int)
	}

	for offset, hit := range []Entry{{Path: target, Line: 1, Text: "目标一"}, {Path: target, Line: 3, Text: "目标二"}} {
		page, err := p.search("", "目标", offset, 1)
		if err != nil || page["offset"] != offset || page["nextOffset"] != offset+1 ||
			page["limited"] != true || !slices.Equal(page["items"].([]Entry), []Entry{hit}) {
			t.Fatalf("unexpected search page at %d: %v %v", offset, page, err)
		}
	}
	page, err := p.search("docs", "目标", 2, 0)
	if err != nil || page["nextOffset"] != 102 || page["limited"] != true || len(page["items"].([]Entry)) != 100 {
		t.Fatalf("unexpected default search page: %.300v %v", page, err)
	}
	// Both business hits and all 351 draft hits must remain reachable.
	page, err = p.search("docs", "目标", 352, 1000)
	if err != nil || page["nextOffset"] != 353 || page["limited"] != false || len(page["items"].([]Entry)) != 1 {
		t.Fatalf("unexpected final search page: %.300v %v", page, err)
	}
}

func TestTreeAndSearchOffsetBounds(t *testing.T) {
	p := fixtureProject(t)
	fixtureWrite(t, p, "docs/a.txt", "a")
	if _, err := p.tree(".", -1, 1); err == nil {
		t.Error("negative tree offset accepted")
	}
	if _, err := p.search(".", "a", -1, 1); err == nil {
		t.Error("negative search offset accepted")
	}
	tree, err := p.tree(".", math.MaxInt, 1000)
	if err != nil || tree["total"] != 1 {
		t.Fatalf("past-end tree: %v %v", tree, err)
	}
	search, err := p.search(".", "a", math.MaxInt, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, page := range []map[string]any{tree, search} {
		if page["offset"] != math.MaxInt || page["nextOffset"] != math.MaxInt || page["limited"] != false ||
			len(page["items"].([]Entry)) != 0 {
			t.Errorf("unexpected past-end page: %v", page)
		}
	}
}

func TestTreeAndSearchMultipleGrants(t *testing.T) {
	p := fixtureProject(t)
	p.Dirs = []string{"draft_x/sub", "业务/子目录", "业务", "业务"}
	for _, path := range []string{"draft_x/sub/noise.txt", "业务/子目录/target.txt", "业务/readme.txt"} {
		fixtureWrite(t, p, path, "match")
	}
	if err := p.pinDirectories(); err != nil {
		t.Fatal(err)
	}
	want := []Entry{
		{Path: "业务/子目录", Dir: true},
		{Path: "业务/readme.txt"},
		{Path: "业务/子目录/target.txt"},
		{Path: "draft_x/sub/noise.txt"},
	}
	tree, err := p.tree(".", 0, -1)
	if err != nil || tree["total"] != 4 || !slices.Equal(tree["items"].([]Entry), want) {
		t.Fatalf("virtual root: %v %v", tree, err)
	}
	hits, err := p.search(".", "MATCH", 0, 10)
	if err != nil || hits["nextOffset"] != 3 || hits["limited"] != false {
		t.Fatalf("overlapping grants: %v %v", hits, err)
	}
	wantHits := []string{"业务/子目录/target.txt", "业务/readme.txt", "draft_x/sub/noise.txt"}
	for i, hit := range hits["items"].([]Entry) {
		if hit.Path != wantHits[i] {
			t.Fatalf("hit %d: %v", i, hit)
		}
	}
	// A second directory under the same name must not inherit the grant.
	if err := os.Rename(filepath.Join(p.Root, "业务/子目录"), filepath.Join(p.Root, "moved")); err != nil {
		t.Fatal(err)
	}
	fixtureWrite(t, p, "业务/子目录/replaced.txt", "match")
	list, err := p.tree("业务", 0, 10)
	if err != nil || !slices.Equal(list["items"].([]Entry), []Entry{{Path: "业务/readme.txt"}}) {
		t.Fatalf("replaced grant appeared in parent: %v %v", list, err)
	}
	if _, err := p.search("业务/子目录", "match", 0, 10); err == nil {
		t.Error("searched replaced directory")
	}
}

func TestTreeDirectoryCapacity(t *testing.T) {
	if testing.Short() {
		t.Skip("creates 50,001 directory entries")
	}
	p := fixtureProject(t)
	if err := p.pinDirectories(); err != nil {
		t.Fatal(err)
	}
	for i := range 49999 {
		name := fmt.Sprintf("draft_%05d.txt", i)
		if err := os.WriteFile(filepath.Join(p.Root, "docs", name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	fixtureWrite(t, p, "docs/业务/target.txt", "match")
	for _, check := range []struct {
		offset int
		first  string
		more   bool
	}{
		{0, "docs/业务", true},
		{49500, "docs/draft_49499.txt", false},
	} {
		page, err := p.tree(".", check.offset, 1000)
		if err != nil || page["total"] != 50000 || page["nextOffset"] != check.offset+500 ||
			page["limited"] != check.more || page["items"].([]Entry)[0].Path != check.first {
			t.Fatalf("at capacity: %.300v %v", page, err)
		}
	}
	page, err := p.search(".", "match", 0, 1)
	if err != nil || page["nextOffset"] != 1 || page["items"].([]Entry)[0].Path != "docs/业务/target.txt" {
		t.Fatalf("large search: %v %v", page, err)
	}
	fixtureWrite(t, p, "docs/draft_49999.txt", "")
	page, err = p.tree(".", 50000, 1000)
	if err != nil || page["total"] != 50000 || page["nextOffset"] != 50000 || page["limited"] != true || len(page["items"].([]Entry)) != 0 {
		t.Fatalf("overflow: %v %v", page, err)
	}
}
