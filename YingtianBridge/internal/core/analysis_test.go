package core

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAnalysisFilesAndFollowUp(t *testing.T) {
	h := lab(t)
	p := h.c.Projects[0]
	fixtureWrite(t, p, "other.md", "第二份\r\n")
	seen := make(chan AgentInput, 3)
	h.e.model = func(_ context.Context, _ AgentConfig, in AgentInput) (Decision, error) {
		seen <- in
		return Decision{"revise", "answer"}, nil
	}
	file := func(path, content string) AgentFile {
		return AgentFile{Path: path, Content: content, SHA256: digest([]byte(content))}
	}
	first := file("demo.txt", "old")
	req := Request{Project: "lab", RequestID: randID(), Text: "question", Path: first.Path}
	single := h.wait(h.call("analyze", req, false).(Task))
	if in := <-seen; single.Status != "completed" || in.Task.Path != first.Path || in.Original != first.Content ||
		!slices.Equal(in.Files, []AgentFile{first}) {
		t.Fatal("single-file analysis lost original or digest")
	}

	req.RequestID = randID()
	req.Paths = []string{"other.md", first.Path, "other.md"}
	x := h.wait(h.call("analyze", req, false).(Task))
	in := <-seen
	want := []string{first.Path, "other.md"}
	if x.Status != "completed" || !slices.Equal(x.Paths, want) || in.Original != "" ||
		!slices.Equal(in.Files, []AgentFile{first, file("other.md", "第二份\r\n")}) {
		t.Fatal("invalid multi-file input")
	}
	// Neither the caller nor the reviewer may change the stored path list.
	x.Paths[0], req.Paths[0], in.Task.Paths[1] = "a", "b", "c"
	h.blocked("analyze", req, false)
	req.Paths = []string{"other.md"}
	retry := h.call("analyze", req, false).(Task)
	if retry.ID != x.ID || !slices.Equal(retry.Paths, want) {
		t.Fatal("deduplicated request did not match the original task")
	}

	follow := ref(x)
	follow.Text = "follow up"
	if err := os.Remove(filepath.Join(p.Root, "other.md")); err != nil {
		t.Fatal(err)
	}
	h.blocked("continue", follow, false)
	if got := h.call("get", ref(x), false).(Task); got.Version != x.Version || got.Status != "completed" {
		t.Fatal("missing file changed prior result")
	}
	fixtureWrite(t, p, first.Path, "new")
	fixtureWrite(t, p, "other.md", "updated")
	y := h.wait(h.call("continue", follow, false).(Task))
	in = <-seen
	if y.Version != x.Version+1 || y.Status != "completed" || len(in.Task.Messages) != 2 ||
		!slices.Equal(in.Files, []AgentFile{file(first.Path, "new"), file("other.md", "updated")}) {
		t.Fatal("follow-up did not read fresh snapshots and preserve history")
	}
}

func TestAnalysisFileLimitsAndScope(t *testing.T) {
	h := lab(t)
	p := &h.c.Projects[0]
	p.Dirs = []string{"docs"}
	paths := []string{"docs/a", "docs/b", "docs/c", "docs/d", "docs/e"}
	for _, name := range paths {
		fixtureWrite(t, *p, name, "")
	}
	for _, name := range paths[:2] {
		fixtureWrite(t, *p, name, strings.Repeat("x", MaxFile))
	}
	fixtureWrite(t, *p, "docs/unsafe", "bad\x00")
	fixtureWrite(t, *p, "docs/large", strings.Repeat("x", MaxFile+1))
	fixtureWrite(t, *p, "docs/extra", "x")
	if err := h.e.Configure(h.c, "device"); err != nil {
		t.Fatal(err)
	}
	req := Request{Project: "lab", RequestID: randID(), Text: "compare", Path: paths[0]}
	for _, names := range [][]string{
		{"demo.txt"}, {"docs/../demo.txt"}, {"/absolute"}, {""}, {"docs/missing"}, {"docs/unsafe"}, {"docs/large"},
		{paths[1], "docs/extra"}, {paths[1], paths[2], paths[3], paths[4], "docs/extra"},
	} {
		req.Paths = names
		h.blocked("analyze", req, false)
	}
	req.Paths = paths
	task := h.wait(h.call("analyze", req, false).(Task))
	if task.Status != "completed" || !slices.Equal(task.Paths, paths) {
		t.Fatal("rejected exactly five files totaling 256 KiB")
	}
	fixtureWrite(t, *p, paths[2], "x")
	follow := ref(task)
	follow.Text = "again"
	h.blocked("continue", follow, false)
}
