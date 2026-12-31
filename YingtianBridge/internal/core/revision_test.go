package core

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"yingtian/bridge/internal/downstream"
)

func revisionLab(t *testing.T) (*harness, string) {
	t.Helper()
	h := lab(t)
	p := &h.c.Projects[0]
	p.RulesFile = "rules.md"
	fixtureWrite(t, *p, p.RulesFile, "v1")
	if err := h.e.Configure(h.c, "device"); err != nil {
		t.Fatal(err)
	}
	return h, filepath.Join(p.Root, p.RulesFile)
}

func TestRevisionPreservesHistoryOnPreflightFailure(t *testing.T) {
	for _, reason := range []string{"busy", "missing rules", "state failure"} {
		t.Run(reason, func(t *testing.T) {
			h, rules := revisionLab(t)
			x := h.stage("fix")
			y := h.wait(h.call("analyze", Request{Project: "lab", RequestID: randID(), Text: "first"}, false).(Task))
			var restore func()
			switch reason {
			case "busy":
				release := make(chan struct{})
				h.e.model = func(ctx context.Context, _ AgentConfig, _ AgentInput) (Decision, error) {
					select {
					case <-release:
						return Decision{"approve", "done"}, nil
					case <-ctx.Done():
						return Decision{}, ctx.Err()
					}
				}
				var active []Task
				for i := 0; i < 3; i++ {
					active = append(active, h.call("analyze", Request{Project: "lab", RequestID: randID(), Text: "wait"}, false).(Task))
				}
				restore = func() {
					close(release)
					for _, task := range active {
						h.wait(task)
					}
				}
			case "missing rules":
				if err := os.Remove(rules); err != nil {
					t.Fatal(err)
				}
				restore = func() { fixtureWrite(t, h.c.Projects[0], "rules.md", "v1") }
			case "state failure":
				original := h.e.stateFile
				h.e.stateFile = filepath.Join(h.path, "not-a-directory")
				restore = func() { h.e.stateFile = original }
			}

			a, b := ref(x), ref(y)
			a.Text, b.Text = "updated", "next"
			before := h.call("tasks", Request{Project: "lab"}, false)
			h.blocked("revise", a, false)
			h.blocked("discuss", a, false)
			h.blocked("review", ref(x), false)
			h.blocked("continue", b, false)
			newReq := Request{Project: "lab", RequestID: randID(), Path: "demo.txt", Content: "another"}
			h.blocked("propose", newReq, false)
			if after := h.call("tasks", Request{Project: "lab"}, false); !reflect.DeepEqual(before, after) {
				t.Fatal("failed preflight changed the accepted task set or history")
			}

			restore()
			next := h.wait(h.call("revise", a, false).(Task))
			if next.Version != x.Version+1 || next.Content != a.Text || next.Status != "approved" {
				t.Fatal("retry failed", next)
			}
			continued := h.wait(h.call("continue", b, false).(Task))
			if continued.Version != y.Version+1 || len(continued.Messages) != len(y.Messages)+2 {
				t.Fatal("analysis lost its history", continued)
			}
			h.wait(h.call("propose", newReq, false).(Task))
			h.expect("old")
		})
	}
}

func TestReviewRulesMustStillMatch(t *testing.T) {
	for _, op := range []string{"approve", "challenge", "signed"} {
		t.Run(op, func(t *testing.T) {
			h, rules := revisionLab(t)
			x := h.stage("approved draft")
			if x.RulesHash != digest([]byte("v1")) {
				t.Fatal("missing hash of the rules read by the reviewer")
			}
			signature := h.sign(x)
			if op == "approve" {
				if err := os.Remove(rules); err != nil {
					t.Fatal(err)
				}
			} else {
				fixtureWrite(t, h.c.Projects[0], "rules.md", "v2")
			}
			h.blocked(op, signature, op == "approve")
			h.expect("old")
			stale := h.call("get", ref(x), false).(Task)
			if stale.Status != "revise" || stale.Deadline != 0 || stale.Nonce != "" || stale.Error == "" {
				t.Fatal("stale authorization survived rule change", stale)
			}
			fixtureWrite(t, h.c.Projects[0], "rules.md", "v1")
			h.blocked("signed", signature, false)
			h.blocked("approve", ref(x), true)
			fixtureWrite(t, h.c.Projects[0], "rules.md", "v2")
			fresh := h.wait(h.call("review", ref(stale), false).(Task))
			if fresh.RulesHash != digest([]byte("v2")) || fresh.Version != x.Version+1 {
				t.Fatal("review failed to capture the new rules")
			}
			h.blocked("signed", signature, false)
			h.call("signed", h.sign(fresh), false)
			h.expect("approved draft")
		})
	}
}

func TestRuleChangeWhileReviewingTool(t *testing.T) {
	h, _ := revisionLab(t)
	h.c.Projects[0].Services = []string{"demo"}
	h.c.Services = []downstream.Service{{
		ID: "demo", Kind: "stdio", Command: filepath.Join(t.TempDir(), "never-run"),
		Rules: []downstream.Rule{{Tool: "update_note", Mode: "write"}},
	}}
	if err := h.e.Configure(h.c, "device"); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	h.e.model = func(ctx context.Context, _ AgentConfig, in AgentInput) (Decision, error) {
		select {
		case <-ctx.Done():
			return Decision{}, ctx.Err()
		case <-release:
			return Decision{"approve", in.Rules}, nil
		}
	}
	req := Request{Project: "lab", Service: "demo", Tool: "update_note", Arguments: map[string]any{}, RequestID: randID()}
	x := h.call("capability_propose", req, false).(Task)
	fixtureWrite(t, h.c.Projects[0], "rules.md", "v2")
	close(release)
	x = h.wait(x)
	if x.Review != "v1" || x.RulesHash != digest([]byte("v1")) {
		t.Fatal("rule snapshot changed during review")
	}
	h.blocked("approve", ref(x), true)
	if h.e.Active() != 0 || h.call("get", ref(x), false).(Task).Status != "revise" {
		t.Fatal("tool dispatch not blocked")
	}
}
