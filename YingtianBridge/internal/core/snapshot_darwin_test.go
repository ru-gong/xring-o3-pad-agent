package core

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"yingtian/bridge/internal/downstream"
)

// Each test gets a private copy of the acceptance fixture. Check every file,
// including the snapshot and denied subtree, after the engine stops.
func acceptanceProject(t *testing.T) (string, Project) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "lab")
	fixture := func(action string) {
		t.Helper()
		cmd := exec.Command("python3", "-I", "-B", "../../scripts/lab.py", action, root)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("lab.py %s: %v: %s", action, err, out)
		}
	}
	fixture("init")
	t.Cleanup(func() { fixture("check") })
	return dir, Project{
		ID: "lab", Name: "YTB-Lab", Root: filepath.Join(root, "YTB-Lab"), Enabled: true,
		Dirs: []string{"public"}, RulesFile: "public/rules.md", DefaultMode: "auto",
	}
}

// M05/J04 uses the actual CLI and Mac stdio sandbox.
func TestLabRoleSnapshot(t *testing.T) {
	dir, project := acceptanceProject(t)
	exe := filepath.Join(dir, "role-search")
	build := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-buildvcs=false", "-o", exe, "../../cmd/role-search")
	build.Env = append(build.Environ(), "GOPROXY=off", "GOTOOLCHAIN=local")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build role-search: %v: %s", err, out)
	}
	service := downstream.Service{
		ID: "role-snapshot-lab", Kind: "stdio", Command: exe,
		Args:  []string{"-snapshot", filepath.Join(filepath.Dir(project.Root), "lab-role.json"), "-role", "lab_quality"},
		Rules: []downstream.Rule{{Tool: "snapshot_search", Mode: "read", Params: []string{"query", "limit"}}},
	}
	project.Services = []string{service.ID}
	h := &harness{T: t, e: New("")}
	t.Cleanup(h.e.Close)
	if err := h.e.Configure(Config{Projects: []Project{project}, Services: []downstream.Service{service}}, "lab-device"); err != nil {
		t.Fatal(err)
	}
	req := Request{Project: project.ID, Mode: "B"}
	list := h.call("capability_list", req, false)
	want := []any{map[string]any{"service": service.ID, "tool": "snapshot_search", "mode": "read", "params": []string{"query", "limit"}}}
	if !reflect.DeepEqual(list, want) {
		t.Fatalf("unexpected catalog: %v", list)
	}
	req.Service, req.Tool = service.ID, "snapshot_search"
	req.Arguments = map[string]any{"query": "YTB_LAB_QUERY", "limit": 1}
	var response struct {
		StructuredContent struct {
			Role, SourceType string
			Results          []struct{ ID, Snippet string }
		}
	}
	if err := json.Unmarshal(marshal(h.call("capability_query", req, false)), &response); err != nil {
		t.Fatal(err)
	}
	data := response.StructuredContent
	if data.Role != "lab_quality" || data.SourceType != "offline_snapshot" || len(data.Results) != 1 ||
		data.Results[0].ID != "LAB-01" || data.Results[0].Snippet != "YTB_LAB_MATCH_V1" {
		t.Fatalf("unexpected search result: %+v", data)
	}

	// A child process error would also fail the query. Require a policy denial.
	extra, other := req, req
	extra.Arguments = map[string]any{"query": "YTB_LAB_QUERY", "limit": 1, "role": "other"}
	other.Tool = "snapshot_export"
	for _, bad := range []Request{extra, other} {
		denial := downstream.Check(service, bad.Tool, bad.Arguments, "read")
		if _, err := h.e.Call(t.Context(), "capability_query", bad, false); denial == nil || !errors.Is(err, denial) {
			t.Fatalf("expected allowlist rejection for %s, got %v", bad.Tool, err)
		}
	}
	if len(h.call("tasks", req, false).([]Task)) != 0 {
		t.Fatal("snapshot query left a task")
	}
}

// M06/J05 exercises the real isolated command path. The test double validates
// its input and conversation history. It cannot issue an approving decision.
func TestLabAnalysisAndFollowUp(t *testing.T) {
	dir, project := acceptanceProject(t)
	exe := filepath.Join(dir, "lab-analysis")
	const script = `#!/bin/sh
set -eu
test "$HOME" = "$TMPDIR" && test "$HOME" = "$CODEX_HOME" || exit 2
test -z "${OPENAI_API_KEY:-}${CODEX_API_KEY:-}" || exit 3
input=$(cat)
case "$input" in *YTB_DENIED_V1*|*lab_quality*) exit 4;; esac
case "$input" in *'"project":"YTB-Lab"'*'"kind":"analysis"'*'public/probe.txt'*'联调专用'*'YTB_PROBE_V1'*) ;; *) exit 5;; esac
case "$input" in
  *'"version":1'*'"messages":[]'*) echo '{"decision":"revise","text":"probe matched"}';;
  *'"version":2'*'"text":"probe matched"'*'"text":"follow up"'*) echo '{"decision":"revise","text":"history matched"}';;
  *) exit 6;;
esac
`
	if err := os.WriteFile(exe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_API_KEY", "unused-test-value")
	t.Setenv("CODEX_API_KEY", "unused-test-value")
	project.AllowAgent = true
	h := &harness{T: t, e: New("")}
	t.Cleanup(h.e.Close)
	cfg := Config{Projects: []Project{project}, Agent: AgentConfig{Enabled: true, Command: exe}}
	if err := h.e.Configure(cfg, "lab-device"); err != nil {
		t.Fatal(err)
	}
	r := Request{Project: project.ID, Mode: "C", Path: "public/probe.txt", Text: "check probe", RequestID: randID()}
	if !reflect.DeepEqual(h.call("agent_list", r, false), []string{"isolated"}) {
		t.Fatal("expected isolated analysis only")
	}
	forbidden := r
	forbidden.Path = "denied/probe.txt"
	h.blocked("analyze", forbidden, false)
	first := h.wait(h.call("analyze", r, false).(Task))
	if first.Status != "completed" || first.Version != 1 || first.Receipt != "probe matched" {
		t.Fatalf("analysis status %s: %s", first.Status, first.Error)
	}
	next := ref(first)
	next.Mode, next.Text = "C", "follow up"
	second := h.wait(h.call("continue", next, false).(Task))
	if second.Status != "completed" || second.ID != first.ID || second.Version != 2 || second.Receipt != "history matched" {
		t.Fatalf("follow-up status %s: %s", second.Status, second.Error)
	}
	h.blocked("continue", next, false)
	h.blocked("approve", ref(second), true)
	h.blocked("propose", Request{Project: project.ID, Mode: "A", RequestID: randID(), Path: "public/change.txt", Content: "no"}, false)
	read := Request{Project: project.ID, Mode: "auto", Path: r.Path}
	if h.call("project_read", read, false).(map[string]any)["text"] != "YTB_PROBE_V1\n" || len(h.call("tasks", read, false).([]Task)) != 1 {
		t.Fatal("auto read must return the probe without creating another task")
	}
	if err := h.e.Configure(cfg, "lab-device"); err != nil {
		t.Fatal(err)
	}
	h.blocked("get", ref(second), false)
}
