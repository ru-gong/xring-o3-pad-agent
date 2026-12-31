package downstream

import (
	"bufio"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Test binary re-executes itself as the sole stdio fixture. No real local MCP
// programs, user profiles, credentials, or chats are involved.
func TestIsolatedChild(t *testing.T) {
	if os.Args[len(os.Args)-1] != "fixture" {
		return
	}
	if os.Getenv("SHOULD_NOT_INHERIT") != "" {
		os.Exit(32)
	}
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var req struct {
			Method string
			ID     int
			Params struct {
				Name      string
				Arguments map[string]any
			}
		}
		if e := json.Unmarshal(sc.Bytes(), &req); e != nil {
			os.Exit(33)
		}
		var out any
		switch req.Method {
		case "initialize":
			out = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": struct{}{}}}
		case "notifications/initialized":
			continue
		case "tools/list":
			list := []any{}
			for _, name := range []string{"lookup", "hang", "edit_note", "hidden", "unsafe"} {
				list = append(list, map[string]any{"name": name, "description": "test", "inputSchema": map[string]any{"type": "object"}, "annotations": map[string]bool{"readOnlyHint": name != "unsafe" && name != "edit_note"}})
			}
			out = map[string]any{"tools": list}
		case "tools/call":
			if req.Params.Name == "hang" {
				time.Sleep(10 * time.Second)
			}
			out = map[string]any{"structuredContent": map[string]any{"args": req.Params.Arguments, "home": os.Getenv("HOME"), "pid": os.Getpid()}, "_meta": map[string]string{"private": "should-not-reach-model"}}
		default:
			os.Exit(34)
		}
		fmt.Println(`{"jsonrpc":"2.0","method":"notifications/message","params":{"level":"info","data":"ignored"}}`)
		json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": out})
	}
	os.Exit(0)
}

func childService(t *testing.T) Service {
	t.Helper()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	return Service{ID: "fixture", Kind: "stdio", Command: exe, Args: []string{"-test.run=TestIsolatedChild", "--", "fixture"}, Rules: []Rule{
		{Tool: "lookup", Mode: "read", Params: []string{"query"}, Fixed: map[string]any{"workspace": "EXAMPLE"}},
		{Tool: "edit_note", Mode: "write"},
		{Tool: "unsafe", Mode: "read"},
		{Tool: "hang", Mode: "read"},
	}}
}

func TestStdioClient(t *testing.T) {
	t.Setenv("SHOULD_NOT_INHERIT", "private")
	s := childService(t)
	m := New()
	ctx := context.Background()
	list, e := m.Tools(ctx, s)
	if e != nil {
		t.Fatal(e)
	}
	first := list.([]Tool)[0]
	if first.Name != "lookup" || first.Digest == "" || first.ReadOnlyHint == nil || !*first.ReadOnlyHint {
		t.Fatal(first)
	}
	if _, e := m.Call(ctx, s, "hidden", nil, "read"); !errors.Is(e, errDenied) {
		t.Fatal(e)
	}
	if _, e := m.Call(ctx, s, "unsafe", nil, "read"); !errors.Is(e, errUnsafe) {
		t.Fatal(e)
	}
	s.Rules[0].Digest = strings.Repeat("a", 64)
	if _, e := m.Call(ctx, s, "lookup", nil, "read"); !errors.Is(e, errUnsafe) {
		t.Fatal(e)
	}
	s.Rules[0].Digest = first.Digest
	var last string
	for range 2 {
		res, e := m.Call(ctx, s, "lookup", map[string]any{"query": "采购"}, "read")
		if e != nil {
			t.Fatal(e)
		}
		obj := res.(map[string]any)
		if _, ok := obj["_meta"]; ok {
			t.Fatal("leaked metadata")
		}
		data := obj["structuredContent"].(map[string]any)
		args := data["args"].(map[string]any)
		if args["workspace"] != "EXAMPLE" || args["query"] != "采购" {
			t.Fatal(data)
		}
		home := data["home"].(string)
		if home == last || home == os.Getenv("HOME") || home == "" {
			t.Fatal("shared home")
		}
		if _, e := os.Stat(home); !errors.Is(e, os.ErrNotExist) {
			t.Fatal("temp home persisted")
		}
		last = home
	}
	if _, e := m.Call(ctx, s, "edit_note", nil, "read"); !errors.Is(e, errDenied) {
		t.Fatal(e)
	}
	if _, e := m.Call(ctx, s, "edit_note", nil, "write"); e != nil {
		t.Fatal(e)
	}
}

func TestStdioCancellation(t *testing.T) {
	s := childService(t)
	m := New()
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, e := m.Call(ctx, s, "hang", nil, "read")
	if !errors.Is(e, context.DeadlineExceeded) || time.Since(start) > 3*time.Second {
		t.Fatalf("%v after %s", e, time.Since(start))
	}
	if _, e := m.Tools(context.Background(), s); e != nil {
		t.Fatalf("call after interruption: %v", e)
	}
}

func caPEM(s *httptest.Server) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}))
}
func TestStreamableHTTPS(t *testing.T) {
	var started, active, called, closed atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer separate-grant" || r.Header.Get("Cookie") != "" {
			t.Error("authentication")
			w.WriteHeader(403)
			return
		}
		session := r.Header.Get("Mcp-Session-Id")
		if r.Method == "DELETE" {
			if session == "" {
				t.Error("empty cleanup session")
			}
			active.Add(-1)
			closed.Add(1)
			w.WriteHeader(204)
			return
		}
		if r.Method != "POST" || r.Header.Get("Accept") != "application/json, text/event-stream" {
			t.Error("request")
			w.WriteHeader(400)
			return
		}
		var req struct {
			ID     int
			Method string
			Params struct {
				Cursor string
				Name   string
			}
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("rpc")
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		reply := func(result string) { fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":%s}`, req.ID, result) }
		if req.Method == "initialize" {
			if session != "" || active.Add(1) != 1 {
				t.Error("session overlap/reuse")
			}
			w.Header().Set("Mcp-Session-Id", "new-"+strconv.Itoa(int(started.Add(1))))
			reply(`{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}`)
			return
		}
		if session == "" || r.Header.Get("MCP-Protocol-Version") != "2025-11-25" {
			t.Error("missing session/version")
		}
		switch req.Method {
		case "notifications/initialized":
			w.WriteHeader(202)
		case "tools/list":
			if req.Params.Cursor == "" {
				reply(`{"tools":[],"nextCursor":"second"}`)
				return
			}
			if req.Params.Cursor != "second" {
				t.Error("cursor")
			}
			reply(`{"tools":[{"name":"lookup","inputSchema":{"type":"object"}}]}`)
		case "tools/call":
			called.Add(1)
			if req.Params.Name != "lookup" {
				t.Error("wrong tool")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, ": hi\n\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\ndata: ")
			reply(`{"content":[{"type":"text","text":"OK"}]}`)
			fmt.Fprint(w, "\n\n")
		default:
			t.Error("unexpected method")
		}
	})
	srv := httptest.NewTLSServer(handler)
	defer srv.Close()
	service := Service{ID: "lab", Kind: "http", URL: srv.URL + "/mcp", CAPEM: caPEM(srv), Token: "separate-grant", Rules: []Rule{{Tool: "lookup", Mode: "read"}}}
	var wg sync.WaitGroup
	m := New()
	for range 4 {
		wg.Go(func() {
			res, e := m.Call(context.Background(), service, "lookup", nil, "read")
			if e != nil || !strings.Contains(fmt.Sprint(res), "OK") {
				t.Errorf("MCP %v %v", res, e)
			}
		})
	}
	wg.Wait()
	if started.Load() != 4 || called.Load() != 4 || closed.Load() != 4 || active.Load() != 0 {
		t.Fatal("unexpected session counts")
	}
}

func TestRefuseRedirectNoCredentialReplay(t *testing.T) {
	var count atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { count.Add(1); http.Redirect(w, r, "/redirect", 307) }))
	defer server.Close()
	_, e := New().Tools(context.Background(), Service{ID: "fixture", Kind: "http", URL: server.URL, CAPEM: caPEM(server), Token: "private"})
	if e == nil || strings.Contains(e.Error(), "private") || count.Load() != 1 {
		t.Fatal("redirect or exposed secret")
	}
}
