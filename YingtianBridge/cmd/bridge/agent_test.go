package main

import (
	"context"
	"testing"
	"time"

	"yingtian/bridge/internal/core"
)

func TestAgentCheckOnlyUsesAppliedSettings(t *testing.T) {
	h := isolatedHost(t, "")
	controlRequest(t, h, "test_agent", obj{}, false)
	cfg := config{}
	cfg.Agent.Enabled = true
	cfg.Agent.Model = "fixture"
	controlRequest(t, h, "configure", cfg, true)
	if _, err := h.control(cmd{Op: "test_agent", Args: []byte("{}")}); err != core.ErrCredential {
		t.Fatal("missing credential did not fail before dispatch")
	}
	for _, params := range []any{nil, obj{"project": "lab"}, obj{"apiKey": "fixture"}, obj{"text": "injected"}} {
		if _, err := h.control(cmd{Op: "test_agent", Args: []byte(controlJSON(t, params))}); err == nil || err == core.ErrCredential {
			t.Fatal("probe accepted arguments")
		}
	}
	if err := h.testAgent(func(ctx context.Context, got core.AgentConfig) error {
		deadline, ok := ctx.Deadline()
		if got != cfg.Agent || !ok || time.Until(deadline) > time.Minute {
			t.Fatal("unexpected configuration or deadline")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if tasks := controlRequest(t, h, "task_heads", obj{}, true).([]core.Task); len(tasks) != 0 || h.cancelProbe != nil {
		t.Fatal("probe left task or lock")
	}
}

func TestAgentCheckInterruptible(t *testing.T) {
	for _, op := range []string{"stop", "configure"} {
		t.Run(op, func(t *testing.T) {
			h := isolatedHost(t, "")
			controlRequest(t, h, "configure", obj{}, true)
			started := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				done <- h.testAgent(func(ctx context.Context, _ core.AgentConfig) error {
					close(started)
					select {
					case <-ctx.Done():
					case <-time.After(3 * time.Second):
					}
					return nil // a late success may not survive cancellation
				})
			}()
			<-started
			if err := h.testAgent(func(context.Context, core.AgentConfig) error {
				t.Fatal("concurrent probe")
				return nil
			}); err == nil {
				t.Fatal("parallel probe allowed")
			}
			controlRequest(t, h, op, obj{}, true)
			select {
			case err := <-done:
				if err == nil || h.cancelProbe != nil {
					t.Fatal("late success or lock retained")
				}
			case <-time.After(time.Second):
				t.Fatal("probe failed to stop")
			}
		})
	}
}
