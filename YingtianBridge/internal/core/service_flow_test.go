package core

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"yingtian/bridge/internal/downstream"
)

// Count operations at the actual HTTP boundary, including any automatic retries.
// No live credentials, external trust roots, model or business service are used.
type serviceFixture struct {
	h                       *harness
	reads, writes, sessions atomic.Int32
	received                chan struct{}
	release                 func()
}

func newServiceFixture(t *testing.T, disconnect bool) *serviceFixture {
	t.Helper()
	release := make(chan struct{})
	f := &serviceFixture{h: lab(t), received: make(chan struct{}), release: sync.OnceFunc(func() { close(release) })}
	const credential = "synthetic-bridge-grant"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rpc struct {
			ID     int
			Method string
			Params struct {
				Name      string
				Arguments map[string]any
			}
		}
		if r.Method != http.MethodPost || r.URL.Path != "/mcp" || r.Header.Get("Authorization") != "Bearer "+credential || json.NewDecoder(r.Body).Decode(&rpc) != nil {
			t.Error("invalid MCP envelope")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var result any
		switch rpc.Method {
		case "initialize":
			f.sessions.Add(1)
			result = json.RawMessage(`{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"fixture","version":"1"}}`)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			return
		case "tools/list":
			result = json.RawMessage(`{"tools":[
				{"name":"lookup","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},
				{"name":"update_note","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":false}},
				{"name":"other_tool","inputSchema":{"type":"object"}}
			]}`)
		case "tools/call":
			args := rpc.Params.Arguments
			if args["workspace"] != "permitted-only" || len(args) != 2 {
				t.Error("unbound argument or workspace scope")
			}
			switch rpc.Params.Name {
			case "lookup":
				f.reads.Add(1)
				if args["query"] != "find me" {
					t.Error("incorrect lookup")
				}
				result = json.RawMessage(`{"content":[{"type":"text","text":"synthetic answer"}],"_meta":{"hidden":"private metadata"}}`)
			case "update_note":
				if args["text"] != "exact approved text" {
					t.Error("dispatched unreviewed content")
				}
				if f.writes.Add(1) != 1 {
					t.Error("duplicate downstream write")
					w.WriteHeader(http.StatusConflict)
					return
				}
				// Simulate committing the effect before the response reaches the client.
				close(f.received)
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
				if disconnect {
					panic(http.ErrAbortHandler)
				}
				result = json.RawMessage(`{"content":[{"type":"text","text":"receipt-123"}]}`)
			default:
				t.Error("unexpected tool")
			}
		default:
			t.Error("unexpected MCP method")
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": rpc.ID, "result": result})
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(f.release)
	f.h.c.Projects[0].Services = []string{"notes"}
	f.h.c.Services = []downstream.Service{{
		ID: "notes", Kind: "http", URL: srv.URL + "/mcp", Token: credential,
		CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})),
		Rules: []downstream.Rule{
			{Tool: "lookup", Mode: "read", Params: []string{"query"}, Fixed: map[string]any{"workspace": "permitted-only"}},
			{Tool: "update_note", Mode: "write", Params: []string{"text"}, Fixed: map[string]any{"workspace": "permitted-only"}},
		},
	}}
	if err := f.h.e.Configure(f.h.c, "device"); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestCapabilityQueryIsolation(t *testing.T) {
	f := newServiceFixture(t, false)
	h := f.h
	r := Request{Project: "lab", Mode: "B", Service: "notes", Tool: "lookup", Arguments: map[string]any{"query": "find me"}}
	list := string(marshal(h.call("capability_list", r, false)))
	if !strings.Contains(list, "lookup") || !strings.Contains(list, "update_note") || strings.Contains(list, "other_tool") || strings.Contains(list, "synthetic-bridge-grant") {
		t.Fatal("catalog did not match the local allowlist")
	}
	blocked := r
	blocked.Mode = "A"
	h.blocked("capability_query", blocked, false)
	blocked = r
	blocked.Arguments = map[string]any{"workspace": "another"}
	h.blocked("capability_query", blocked, false)
	blocked = r
	blocked.Tool = "other_tool"
	h.blocked("capability_query", blocked, false)
	blocked.Tool = "update_note"
	blocked.Arguments = map[string]any{"text": "exact approved text"}
	h.blocked("capability_query", blocked, false)
	blocked = r
	blocked.RequestID = randID()
	h.blocked("capability_propose", blocked, false)
	if f.sessions.Load() != 0 {
		t.Fatal("denied operation or catalog contacted MCP")
	}
	answer := string(marshal(h.call("capability_query", r, false)))
	if !strings.Contains(answer, "synthetic answer") || strings.Contains(answer, "private metadata") || f.reads.Load() != 1 || f.writes.Load() != 0 || f.sessions.Load() != 1 {
		t.Fatal("unexpected result or side effect on read")
	}
	if len(h.call("tasks", r, false).([]Task)) != 0 {
		t.Fatal("read left a task")
	}
}

func TestCapabilityWriteConfirmationAndRecovery(t *testing.T) {
	for _, tc := range []struct {
		name, confirmation, status string
		disconnect                 bool
	}{
		{"Mac confirmation", "approve", "completed", false},
		{"Pad signature", "signed", "completed", false},
		{"lost reply", "signed", "uncertain", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newServiceFixture(t, tc.disconnect)
			h := f.h
			r := Request{Project: "lab", Mode: "B", Service: "notes", Tool: "update_note", RequestID: randID(), Arguments: map[string]any{"text": "exact approved text"}}
			var reviews atomic.Int32
			release := make(chan struct{})
			h.e.model = func(ctx context.Context, _ AgentConfig, in AgentInput) (Decision, error) {
				reviews.Add(1)
				if in.Task.Kind != "tool" || in.Task.Tool != r.Tool || in.Task.Service != r.Service || !strings.Contains(in.Task.Diff, "permitted-only") || !strings.Contains(in.Task.Diff, "exact approved text") {
					return Decision{"reject", "incomplete review"}, nil
				}
				select {
				case <-release:
					return Decision{"approve", "scope checked"}, nil
				case <-ctx.Done():
					return Decision{}, ctx.Err()
				}
			}
			task := h.call("capability_propose", r, false).(Task)
			if task.Status != "reviewing" {
				t.Fatal("missing independent review")
			}
			h.blocked("approve", ref(task), true)
			h.blocked("challenge", ref(task), false)
			close(release)
			task = h.wait(task)
			if task.Status != "approved" || task.Review != "scope checked" {
				t.Fatal("review failed")
			}
			h.blocked("approve", ref(task), false)
			h.blocked("signed", ref(task), false)
			sig := h.sign(task)
			if f.sessions.Load() != 0 {
				t.Fatal("downstream contacted before personal confirmation")
			}
			running := h.call(tc.confirmation, sig, tc.confirmation == "approve").(Task)
			if running.Status != "running" || running.Nonce != "" {
				t.Fatal("confirmation not consumed")
			}
			select {
			case <-f.received:
			case <-time.After(5 * time.Second):
				t.Fatal("write not dispatched")
			}
			// Capture exactly the encrypted bytes available if the host died now.
			ledger, err := os.ReadFile(h.e.stateFile)
			if err != nil {
				t.Fatal(err)
			}
			checkReplay := func(status string) {
				t.Helper()
				h.blocked("signed", sig, false)
				h.blocked("approve", ref(task), true)
				h.blocked("review", ref(task), true)
				same := h.call("capability_propose", r, false).(Task)
				if same.ID != task.ID || same.Status != status {
					t.Fatal("retry created or changed task", same.Status)
				}
				changed := r
				changed.Arguments = map[string]any{"text": "different"}
				h.blocked("capability_propose", changed, false)
			}
			checkReplay("running")
			f.release()
			final := h.wait(running)
			if final.Status != tc.status || final.Nonce != "" {
				t.Fatal("unexpected execution status", final.Status)
			}
			if tc.disconnect {
				if final.Error == "" || final.Receipt != "" {
					t.Fatal("lost response must require reconciliation")
				}
			} else if !strings.Contains(final.Receipt, "receipt-123") || final.Error != "" {
				t.Fatal("receipt missing")
			}
			checkReplay(tc.status)
			h.e.Close()
			restart := func(file, status string) {
				t.Helper()
				h.e = New(file)
				t.Cleanup(h.e.Close)
				h.e.model = func(context.Context, AgentConfig, AgentInput) (Decision, error) {
					reviews.Add(1)
					return Decision{"reject", "unexpected second review"}, nil
				}
				if err := h.e.Configure(h.c, "device"); err != nil {
					t.Fatal(err)
				}
				checkReplay(status)
				if h.e.Active() != 0 {
					t.Fatal("unexpected job after restart")
				}
			}
			restart(h.e.stateFile, tc.status)
			crash := filepath.Join(t.TempDir(), "interrupted.enc")
			if err := os.WriteFile(crash, ledger, 0600); err != nil {
				t.Fatal(err)
			}
			restart(crash, "uncertain")
			if reviews.Load() != 1 || f.sessions.Load() != 1 || f.writes.Load() != 1 || f.reads.Load() != 0 {
				t.Fatal("extra review, session or tool call")
			}
			h.expect("old")
		})
	}
}
