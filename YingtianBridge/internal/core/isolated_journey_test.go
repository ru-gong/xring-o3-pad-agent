package core

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// J06–J07. Only the model and the Mac owner's decision are simulated.
// Use the deployment fixture, real file executor and encrypted state, all
// under a private temporary directory. No network or installed app is used.
func TestLabMacReviewAndRecovery(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "lab")
	verify := func(action string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "python3", "-I", "-B", "../../scripts/lab.py", action, root)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("lab.py %s: %v: %s", action, err, out)
		}
	}
	verify("init")
	const (
		path   = "public/change.txt"
		before = "YTB_BEFORE_V1\n"
		after  = "YTB_AFTER_V1\n"
	)
	p := Project{
		ID: "lab", Name: "YTB-Lab", Root: filepath.Join(root, "YTB-Lab"),
		Enabled: true, Dirs: []string{"public"}, RulesFile: "public/rules.md",
		DefaultMode: "auto", AllowAgent: true, AllowWrite: true,
	}
	rules, err := os.ReadFile(filepath.Join(p.Root, p.RulesFile))
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	rand.Read(key)
	h := &harness{T: t, c: Config{
		Projects: []Project{p}, Agent: AgentConfig{Enabled: true},
		StateKey: base64.StdEncoding.EncodeToString(key),
	}}
	reopen := func() {
		t.Helper()
		if h.e != nil {
			if h.e.Active() != 0 {
				t.Fatal("restart attempted during an active job")
			}
			h.e.Close()
		}
		h.e = New(filepath.Join(dir, "state.enc"))
		t.Cleanup(h.e.Close)
		h.e.model = func(_ context.Context, _ AgentConfig, in AgentInput) (Decision, error) {
			if in.Project != p.Name || in.Rules != string(rules) || in.Original != before ||
				in.Task.Kind != "file" || in.Task.Path != path || in.Task.Base != digest([]byte(before)) {
				return Decision{"reject", "incorrect review context"}, nil
			}
			if in.Task.Content != after {
				return Decision{"revise", "preserve final newline"}, nil
			}
			return Decision{"approve", "single line change, awaiting owner"}, nil
		}
		if err := h.e.Configure(h.c, "lab-device"); err != nil {
			t.Fatal(err)
		}
	}
	reopen()
	proposal := func(content string) Request {
		return Request{Project: p.ID, Mode: "A", RequestID: randID(), Path: path, Content: content}
	}
	review := func(op string, req Request, status string, version int) Task {
		t.Helper()
		result := h.wait(h.call(op, req, false).(Task))
		if result.Status != status || result.Version != version || result.RulesHash != digest(rules) {
			t.Fatalf("%s: got %s v%d, wanted %s v%d with matching rules", op, result.Status, result.Version, status, version)
		}
		return result
	}

	// Rehearsal: discuss an incomplete proposal, then revise and cancel it.
	draft := review("propose", proposal(strings.TrimSuffix(after, "\n")), "revise", 1)
	discuss := ref(draft)
	discuss.Text = "Which line ending?"
	answer := review("discuss", discuss, "revise", 2)
	if len(answer.Messages) != 3 || answer.Messages[1] != (Message{"user", discuss.Text}) {
		t.Fatal("review discussion lost")
	}
	edit := ref(answer)
	edit.Text = after
	revised := review("revise", edit, "approved", 3)
	h.blocked("approve", ref(answer), true)
	h.blocked("approve", ref(revised), false)
	h.blocked("challenge", ref(revised), false) // Mac-only policy
	cancelled := h.call("cancel", ref(revised), false).(Task)
	if cancelled.Status != "cancelled" || cancelled.Nonce != "" || cancelled.Version != 4 {
		t.Fatal("cancellation did not invalidate the reviewed version")
	}
	h.blocked("approve", ref(revised), true)
	h.blocked("approve", ref(cancelled), true)
	verify("check")

	// Simulate elapsed time without touching the machine clock. An expired
	// review cannot execute. Restarting cannot restore approval either.
	expired := review("propose", proposal(after), "approved", 1)
	h.e.mu.Lock()
	h.e.tasks[expired.ID].Deadline = 1
	h.e.mu.Unlock()
	h.blocked("approve", ref(expired), true)
	h.call("cancel", ref(expired), false)
	req := proposal(after)
	ready := review("propose", req, "approved", 1)
	reopen()
	pending := h.call("get", ref(ready), false).(Task)
	if pending.Status != "pending" || pending.Nonce != "" || pending.Deadline != 0 {
		t.Fatal("restart retained an executable approval")
	}
	h.blocked("approve", ref(ready), true)
	fresh := review("review", ref(pending), "approved", 2)
	if fresh.Nonce == "" || fresh.Nonce == ready.Nonce || fresh.ID != ready.ID {
		t.Fatal("re-review did not issue a fresh decision for the original task")
	}
	h.blocked("approve", ref(ready), true)
	verify("check")

	done := h.call("approve", ref(fresh), true).(Task)
	want := digest([]byte(after))
	if done.Status != "completed" || !strings.Contains(done.Receipt, want) {
		t.Fatalf("unexpected owner confirmation result: %s", done.Status)
	}
	verify("applied")
	h.blocked("approve", ref(fresh), true)
	reopen()
	// A lost response must remain queryable under the same ID. Repeating
	// the identical request must only return the stored receipt.
	for _, got := range []Task{
		h.call("get", ref(done), false).(Task),
		h.call("propose", req, false).(Task),
	} {
		if got.ID != done.ID || got.Status != "completed" || got.Receipt != done.Receipt || got.Version != done.Version {
			t.Fatal("lost receipt or duplicated the task after restart")
		}
	}
	req.Content = "different request\n"
	h.blocked("propose", req, false)
	h.blocked("approve", ref(done), true)
	read := h.call("project_read", Request{Project: p.ID, Mode: "A", Path: path}, false).(map[string]any)
	if read["sha256"] != want || read["text"] != after || len(h.call("tasks", ref(done), false).([]Task)) != 3 {
		t.Fatal("readback or task count changed after recovery")
	}
	verify("applied")
}
