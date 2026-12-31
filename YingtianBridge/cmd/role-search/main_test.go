package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"yingtian/bridge/internal/downstream"
)

const sample = `{"schema":"yingtian.role-snapshot/v1","role":"lab_quality","exportedAt":"2026-12-01T13:00:00+08:00","records":[{"id":"T1","title":"测试结果","source":"测试/原型.md","text":"LAB-01 测试通过"},{"id":"T2","title":"测试进度","source":"测试/进展.md","text":"LAB-02 等待测试"}]}`

func fixture(t *testing.T, raw string) string {
	t.Helper()
	dir, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	name := filepath.Join(dir, "snapshot.json")
	if e = os.WriteFile(name, []byte(raw), 0600); e != nil {
		t.Fatal(e)
	}
	return name
}

func TestRejectMismatchedExports(t *testing.T) {
	path := fixture(t, sample)
	if _, e := load(path, "lab_other"); e == nil {
		t.Fatal("role mismatch accepted")
	}
	for _, raw := range []string{
		"garbage", sample + sample, strings.Replace(sample, "测试/原型", "../hidden", 1), strings.Replace(sample, "T2", "T1", 1),
		strings.Replace(sample, `"schema":`, `"unknown":"x","schema":`, 1), strings.Replace(sample, "2026", "never", 1),
	} {
		if _, e := load(fixture(t, raw), "lab_quality"); e == nil {
			t.Fatal("invalid export accepted")
		}
	}
	sym := filepath.Join(filepath.Dir(path), "symlink.json")
	if e := os.Symlink(path, sym); e != nil {
		t.Fatal(e)
	}
	if _, e := load(sym, "lab_quality"); e == nil {
		t.Fatal("symlink accepted")
	}
	hard := filepath.Join(filepath.Dir(path), "hard.json")
	if e := os.Link(path, hard); e != nil {
		t.Fatal(e)
	}
	if _, e := load(path, "lab_quality"); e == nil {
		t.Fatal("hard link accepted")
	}
}

func TestBoundedQuery(t *testing.T) {
	doc, e := load(fixture(t, sample), "lab_quality")
	if e != nil {
		t.Fatal(e)
	}
	for _, text := range []string{"", "  ", "*", "a b c d e f g h i", strings.Repeat("a", 257)} {
		if _, e := doc.search(query{Query: text}); e == nil {
			t.Errorf("accepted %q", text)
		}
	}
	for _, limit := range []int{-1, 0, 11} {
		if _, e := doc.search(query{Query: "lab", Limit: &limit}); e == nil {
			t.Errorf("accepted %d", limit)
		}
	}
	n := 1
	out, e := doc.search(query{Query: "测试 LAB", Limit: &n})
	if e != nil || !out["more"].(bool) || out["results"].([]hit)[0].ID != "T1" {
		t.Fatal(out, e)
	}
}

func TestCallCannotSpecifyPathOrRole(t *testing.T) {
	doc, e := load(fixture(t, sample), "lab_quality")
	if e != nil {
		t.Fatal(e)
	}
	msgs := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"snapshot_search","arguments":{"query":"lab","role":"other"}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"snapshot_search","arguments":{"query":"lab","path":"other.json"}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"snapshot_search","arguments":{"query":"lab","limit":20}}}
`
	var out bytes.Buffer
	if e := serve(doc, strings.NewReader(msgs), &out); e != nil {
		t.Fatal(e)
	}
	if strings.Count(out.String(), `"error"`) != 3 || strings.Contains(out.String(), "LAB-") {
		t.Fatal(out.String())
	}
}

func TestRoleFixtureChild(t *testing.T) {
	if len(os.Args) < 5 || os.Args[len(os.Args)-2] != "--fixture-path" {
		return
	}
	s, e := load(os.Args[len(os.Args)-1], "lab_quality")
	if e != nil || serve(s, os.Stdin, os.Stdout) != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestBridgeStdioEndToEnd(t *testing.T) {
	name := fixture(t, sample)
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	service := downstream.Service{ID: "role-snapshot", Kind: "stdio", Command: exe, Args: []string{"-test.run=TestRoleFixtureChild", "--", "--fixture-path", name}, Rules: []downstream.Rule{{Tool: "snapshot_search", Mode: "read", Params: []string{"query", "limit"}}}}
	result, e := downstream.New().Call(context.Background(), service, toolName, map[string]any{"query": "lab-01 测试"}, "read")
	if e != nil {
		t.Fatal(e)
	}
	data, _ := json.Marshal(result)
	if !strings.Contains(string(data), "LAB-01") || strings.Contains(string(data), "LAB-02") {
		t.Fatal(string(data))
	}
	raw, e := os.ReadFile(name)
	if e != nil || string(raw) != sample {
		t.Fatal("changed snapshot")
	}
}
