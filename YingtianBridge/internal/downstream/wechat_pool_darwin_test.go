//go:build darwin

package downstream

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// An isolated copy of the test binary. Only the test supplies a launcher;
// the production entry point always builds a sandbox-exec command.
func TestWechatPoolChild(t *testing.T) {
	if os.Args[len(os.Args)-1] != "wechat-fixture" {
		return
	}
	dec, enc := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	home := os.Getenv("HOME")
	lists, calls, lastID := 0, 0, 0
	for {
		var req struct {
			ID     int
			Method string
			Params struct{ Arguments map[string]string }
		}
		if dec.Decode(&req) != nil {
			os.Exit(1)
		}
		if req.ID != 0 {
			if req.ID != lastID+1 {
				os.Exit(2)
			}
			lastID = req.ID
		}
		var result any
		switch req.Method {
		case "initialize":
			if req.ID != 1 {
				os.Exit(3)
			}
			result = map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{"tools": struct{}{}}}
		case "notifications/initialized":
			continue
		case "tools/list":
			lists++
			_, err := os.Stat(filepath.Join(home, "drift"))
			result = map[string]any{"tools": []any{map[string]any{
				"name": "wechat_gateway_status", "inputSchema": map[string]any{"type": "object"},
				"annotations": map[string]bool{"readOnlyHint": true, "destructiveHint": err == nil},
			}}}
		case "tools/call":
			calls++
			switch req.Params.Arguments["q"] {
			case "bad-id":
				req.ID++
			case "exit":
				os.Exit(4)
			case "hang":
				if os.WriteFile(filepath.Join(home, "waiting"), nil, 0600) != nil {
					os.Exit(5)
				}
				time.Sleep(20 * time.Second)
			}
			result = map[string]any{"structuredContent": map[string]any{
				"pid": os.Getpid(), "lists": lists, "calls": calls, "text": "private-output",
			}}
		default:
			os.Exit(6)
		}
		if enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}) != nil {
			os.Exit(7)
		}
	}
}

func poolHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	app, err := os.UserConfigDir()
	if err != nil || os.MkdirAll(app, 0700) != nil {
		t.Fatal("temporary config directory")
	}
}

func poolFixture(t *testing.T) (*Manager, Service) {
	t.Helper()
	poolHome(t)
	m := New()
	t.Cleanup(m.Reset)
	s := Service{ID: "wechat-demo", Kind: "stdio", Profile: "wechat", Command: "/synthetic/fixture",
		Rules: []Rule{{Tool: "wechat_gateway_status", Mode: "read", Params: []string{"q"}}}}
	return m, s
}

// Seed a new wire via the real checkout path. All protocol exchanges below
// go through Manager.Call/Tools, including initialization on the first call.
func seedWechat(t *testing.T, m *Manager, s Service, previous *stdioWire) *stdioWire {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	slot, err := m.checkoutWechat(t.Context(), s, m.epoch(), func(Service, wechatEnv) (*stdioWire, error) {
		if previous != nil {
			assertWechatGone(t, previous)
		}
		dir, err := os.MkdirTemp("", "yingtian-mcp-fixture-*")
		if err != nil {
			return nil, err
		}
		return startStdio(exec.Command(exe, "-test.run=^TestWechatPoolChild$", "--", "wechat-fixture"), dir)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.releaseWechat(t.Context(), slot, true); err != nil {
		t.Fatal(err)
	}
	if slot.wire == previous {
		t.Fatal("unexpected reuse")
	}
	return slot.wire
}

func assertWechatGone(t *testing.T, w *stdioWire) {
	t.Helper()
	if _, err := os.Stat(w.dir); !os.IsNotExist(err) {
		t.Fatal("temporary directory retained")
	}
	if err := syscall.Kill(-w.cmd.Process.Pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("process group remains: %v", err)
	}
}

func callWechat(ctx context.Context, m *Manager, s Service, q string) (any, error) {
	return m.Call(ctx, s, "wechat_gateway_status", map[string]any{"q": q}, "read")
}

func checkWechatCall(t *testing.T, m *Manager, s Service, w *stdioWire, n int) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	v, err := callWechat(ctx, m, s, "private-input")
	cancel() // completed calls must not own the idle process
	if err != nil {
		t.Fatal(err)
	}
	row := v.(map[string]any)["structuredContent"].(map[string]any)
	if row["pid"] != json.Number(strconv.Itoa(w.cmd.Process.Pid)) ||
		row["lists"] != json.Number(strconv.Itoa(n)) || row["calls"] != json.Number(strconv.Itoa(n)) {
		t.Fatal("wrong PID, replay, or missing tools/list")
	}
}

func TestWechatPoolReuseAndReset(t *testing.T) {
	m, s := poolFixture(t)
	w := seedWechat(t, m, s, nil)
	checkWechatCall(t, m, s, w, 1)
	checkWechatCall(t, m, s, w, 2)
	snapshot := m.Metrics()
	row := snapshot[s.ID]
	b, _ := json.Marshal(snapshot)
	if row.LastStatus != "ok" || !row.PoolWarm || row.LastLatencyMs < 0 || strings.Contains(string(b), "private-") {
		t.Fatal("unsafe or incomplete metrics")
	}
	delete(snapshot, s.ID)
	if len(m.Metrics()) != 1 {
		t.Fatal("mutable metrics")
	}
	m.Reset()
	m.Reset()
	assertWechatGone(t, w)
	if len(m.Metrics()) != 0 {
		t.Fatal("stale metrics")
	}
}

func TestWechatPoolIdleCleanup(t *testing.T) {
	for _, reason := range []string{"ttl", "child-exit"} {
		t.Run(reason, func(t *testing.T) {
			m, s := poolFixture(t)
			w := seedWechat(t, m, s, nil)
			if reason == "ttl" {
				m.wechatTTL = 150 * time.Millisecond
			}
			checkWechatCall(t, m, s, w, 1)
			if reason == "child-exit" {
				if err := w.cmd.Process.Kill(); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case <-w.cleaned:
			case <-time.After(3 * time.Second):
				t.Fatal("idle child not collected")
			}
			assertWechatGone(t, w)
			if m.Metrics()[s.ID].PoolWarm {
				t.Fatal("dead pool marked warm")
			}
		})
	}
}

func TestWechatPoolFailureRebuild(t *testing.T) {
	for _, reason := range []string{"bad-id", "exit", "timeout", "cancel-before-call", "drift"} {
		t.Run(reason, func(t *testing.T) {
			m, s := poolFixture(t)
			w := seedWechat(t, m, s, nil)
			checkWechatCall(t, m, s, w, 1)
			ctx, q, want := t.Context(), reason, errProtocol
			switch reason {
			case "cancel-before-call":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
				want = context.Canceled
			case "timeout":
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 150*time.Millisecond)
				defer cancel()
				q, want = "hang", context.DeadlineExceeded
			case "drift":
				if err := os.WriteFile(filepath.Join(w.dir, "drift"), nil, 0600); err != nil {
					t.Fatal(err)
				}
				want = errUnsafe
			}
			if v, err := callWechat(ctx, m, s, q); v != nil || !errors.Is(err, want) {
				t.Fatal("unexpected failure", err)
			}
			assertWechatGone(t, w)
			if row := m.Metrics()[s.ID]; row.LastStatus != "error" || row.PoolWarm {
				t.Fatal("wrong failure metrics")
			}
			next := seedWechat(t, m, s, w)
			checkWechatCall(t, m, s, next, 1)
		})
	}
}

func TestWechatPoolInterrupt(t *testing.T) {
	for _, reason := range []string{"cancel", "reset"} {
		t.Run(reason, func(t *testing.T) {
			m, s := poolFixture(t)
			w := seedWechat(t, m, s, nil)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := callWechat(ctx, m, s, "hang"); done <- err }()
			for until := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
				if _, err := os.Stat(filepath.Join(w.dir, "waiting")); err == nil {
					break
				}
				if time.Now().After(until) {
					t.Fatal("request never started")
				}
			}
			if reason == "reset" {
				m.Reset()
				assertWechatGone(t, w)
			} else {
				waiter, stop := context.WithCancel(t.Context())
				stop()
				if _, err := callWechat(waiter, m, s, "queued"); !errors.Is(err, context.Canceled) || !w.alive() {
					t.Fatal("cancelled waiter disrupted an active session", err)
				}
				cancel()
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("interrupted call succeeded")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("blocked call not interrupted")
			}
			assertWechatGone(t, w)
			if reason == "reset" && len(m.Metrics()) != 0 {
				t.Fatal("late result after reset")
			}
		})
	}
}

func TestWechatPoolConcurrent(t *testing.T) {
	m, s := poolFixture(t)
	w := seedWechat(t, m, s, nil)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := callWechat(t.Context(), m, s, "demo"); err != nil {
				t.Error(err)
			}
			_ = m.Metrics()
		})
	}
	wg.Wait()
	checkWechatCall(t, m, s, w, 9)
}

func TestWechatPoolKeyAndSource(t *testing.T) {
	m, s := poolFixture(t)
	w := seedWechat(t, m, s, nil)
	for _, change := range []func(){
		func() { s.ID = "wechat-other" },
		func() { s.Command += "-new" },
		func() { s.Args = []string{"first", "second"} },
		func() { s.Args = []string{"second", "first"} },
		func() { poolHome(t) }, // independent HOME and audit directory
	} {
		change()
		w = seedWechat(t, m, s, w)
	}
	home, root, _ := quickWechatFixture(t)
	id := ScopedID("wechat", "sample", "123@chatroom")
	quick, err := wechatSource(home, id)
	if err != nil {
		t.Fatal(err)
	}
	w = seedWechat(t, m, quick, w)
	if _, err = m.Tools(t.Context(), quick); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "bin/wechat-cli"), []byte("changed"), 0700); err != nil {
		t.Fatal(err)
	}
	updated, err := wechatSource(home, id)
	if err != nil || updated.SourceDigest == quick.SourceDigest {
		t.Fatal("unchanged test digest", err)
	}
	w = seedWechat(t, m, updated, w)
	if _, err = m.Tools(t.Context(), updated); err != nil {
		t.Fatal(err)
	}
	// Break the registration for the current key without changing that key.
	if err = os.Chmod(filepath.Join(home, ".config/wxcli/config.json"), 0640); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Tools(t.Context(), updated); !errors.Is(err, errWechatSetup) {
		t.Fatal("reused stale source", err)
	}
	assertWechatGone(t, w)
}
