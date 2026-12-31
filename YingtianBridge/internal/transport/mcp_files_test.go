package transport

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"yingtian/bridge/internal/core"
)

func TestMCPFileSchemas(t *testing.T) {
	byName := map[string]obj{}
	for _, entry := range catalog() {
		byName[entry["name"].(string)] = entry["inputSchema"].(obj)
	}
	read := byName["project_read"]["properties"].(obj)
	offset, limit := read["offset"].(obj), read["limit"].(obj)
	if offset["type"] != "integer" || offset["minimum"] != 0 || limit["type"] != "integer" || limit["minimum"] != 1 || limit["maximum"] != 400 {
		t.Fatal("invalid read range schema")
	}
	for _, name := range []string{"project_tree", "project_search"} {
		schema := byName[name]
		props := schema["properties"].(obj)
		offset, _ := props["offset"].(obj)
		limit, _ := props["limit"].(obj)
		_, capped := limit["maximum"]
		if offset["type"] != "integer" || offset["minimum"] != 0 || limit["type"] != "integer" || limit["minimum"] != 1 || capped ||
			slices.Contains(schema["required"].([]string), "offset") || slices.Contains(schema["required"].([]string), "limit") {
			t.Fatalf("%s should allow optional offset and uncapped positive limit", name)
		}
	}
	proposal := byName["proposal_create"]
	props := proposal["properties"].(obj)
	patch := props["patch"].(obj)
	if !slices.Equal(proposal["required"].([]string), []string{"project", "path", "requestId"}) ||
		props["content"].(obj)["type"] != "string" || patch["type"] != "object" || patch["additionalProperties"] != false {
		t.Fatal("invalid proposal schema")
	}
	for _, key := range []string{"oldText", "newText", "expectedBaseSha"} {
		if !slices.Contains(patch["required"].([]string), key) || patch["properties"].(obj)[key].(obj)["type"] != "string" {
			t.Fatal("invalid patch field", key)
		}
	}
	paths := byName["agent_analyze"]["properties"].(obj)["paths"].(obj)
	if paths["type"] != "array" || paths["maxItems"] != 5 || paths["items"].(obj)["type"] != "string" {
		t.Fatal("invalid paths schema")
	}
}

func TestMCPFileArguments(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := core.Project{ID: "lab", Name: "YTB-Lab", Root: root, Enabled: true, AllowWrite: true, AllowAgent: true, Dirs: []string{"."}}
	const text = "one\r\n二\nlast"
	large := strings.Repeat("a\n", core.MaxFile)
	for path, content := range map[string]string{"a.txt": text, "b.txt": "second", "large.txt": large} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	e := core.NewWithModel("", func(context.Context, core.AgentConfig, core.AgentInput) (core.Decision, error) {
		return core.Decision{Decision: "revise", Text: "test"}, nil
	})
	defer e.Close()
	if err := e.Configure(core.Config{Projects: []core.Project{p}, Agent: core.AgentConfig{Enabled: true}}, "pad"); err != nil {
		t.Fatal(err)
	}
	handler := Server(e).Handler
	call := func(name string, args obj) rpcResult {
		t.Helper()
		var rpc rpcResult
		offlinePost(t, handler, "/mcp", obj{"jsonrpc": "2.0", "method": "tools/call", "id": "offline",
			"params": obj{"name": name, "arguments": args}}, &rpc)
		return rpc
	}
	invalid := func(name string, base, extra obj) {
		t.Helper()
		args := maps.Clone(base)
		maps.Copy(args, extra)
		if r := call(name, args); r.Error == nil || r.Error.Code != -32602 {
			t.Errorf("%s should reject %#v with -32602", name, extra)
		}
	}
	success := func(name string, args obj) obj {
		t.Helper()
		r := call(name, args)
		var result obj
		if r.Error != nil || r.Result.IsError || len(r.Result.Content) != 1 || json.Unmarshal([]byte(r.Result.Content[0].Text), &result) != nil {
			t.Fatalf("%s failed", name)
		}
		return result
	}

	read := obj{"project": p.ID, "path": "a.txt"}
	for _, extra := range []obj{{"offset": -1}, {"offset": nil}, {"offset": 1.5}, {"limit": 0}, {"limit": -1}, {"limit": nil}, {"limit": 1.5}} {
		invalid("project_tree", obj{"project": p.ID}, extra)
		invalid("project_search", obj{"project": p.ID, "query": "one"}, extra)
		invalid("project_read", read, extra)
	}
	invalid("project_read", read, obj{"limit": 401})
	full := success("project_read", read)
	if len(full) != 3 || full["text"] != text || full["sha256"] != fmt.Sprintf("%x", sha256.Sum256([]byte(text))) {
		t.Fatal("legacy full read changed")
	}
	read["path"] = "large.txt"
	if r := call("project_read", read); r.Error != nil || !r.Result.IsError {
		t.Fatal("large file available without paging")
	}
	read["offset"] = 1
	page := success("project_read", read)
	if page["text"] != strings.Repeat("a\n", 200) || page["sha256"] != fmt.Sprintf("%x", sha256.Sum256([]byte(large))) ||
		page["totalLines"] != float64(core.MaxFile) || page["offset"] != float64(1) || page["nextOffset"] != float64(201) || page["truncated"] != true {
		t.Fatal("invalid large file page or whole-file digest")
	}
	read["offset"], read["limit"] = 0, 1
	if success("project_read", read)["text"] != "a\n" {
		t.Fatal("first page incorrect")
	}

	proposal := obj{"project": p.ID, "path": "a.txt", "requestId": "patch-001"}
	patch := obj{"oldText": "二\n", "newText": "", "expectedBaseSha": full["sha256"]}
	for _, extra := range []obj{
		{}, {"content": "both", "patch": patch}, {"content": "", "patch": patch}, {"patch": nil},
		{"content": nil, "patch": patch}, {"content": "both", "patch": nil}, {"patch": "invalid"},
		{"patch": obj{"oldText": "二", "expectedBaseSha": full["sha256"]}},
		{"patch": obj{"oldText": "二", "newText": nil, "expectedBaseSha": full["sha256"]}},
		{"patch": obj{"oldText": "二", "newText": "2", "expectedBaseSha": full["sha256"], "extra": true}},
	} {
		invalid("proposal_create", proposal, extra)
	}
	proposal["patch"] = patch
	result := success("proposal_create", proposal)
	if result["content"] != "one\r\nlast" || result["base"] != full["sha256"] || success("proposal_create", proposal)["id"] != result["id"] {
		t.Fatal("invalid patch proposal or retry")
	}
	analysis := obj{"project": p.ID, "requestId": "analysis-001", "path": "a.txt", "text": "compare"}
	for _, paths := range []any{nil, "a.txt", []any{nil}, []int{1}, []string{"1", "2", "3", "4", "5", "6"}} {
		invalid("agent_analyze", analysis, obj{"paths": paths})
	}
	analysis["paths"] = []string{"a.txt", "b.txt"}
	if got := success("agent_analyze", analysis)["paths"].([]any); !slices.Equal(got, []any{"a.txt", "b.txt"}) {
		t.Fatal("analysis did not merge and deduplicate paths")
	}
}

func TestMCPFilePagination(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i := range 500 {
		if err := os.Mkdir(filepath.Join(root, fmt.Sprintf("dir%03d", i)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "matches.txt"), []byte(strings.Repeat("命中\n", 201)), 0600); err != nil {
		t.Fatal(err)
	}
	p := core.Project{ID: "lab", Name: "YTB-Lab", Root: root, Enabled: true, Dirs: []string{"."}}
	engine := core.New("")
	defer engine.Close()
	if err := engine.Configure(core.Config{Projects: []core.Project{p}}, "pad"); err != nil {
		t.Fatal(err)
	}
	handler := Server(engine).Handler
	for _, tc := range []struct {
		name string
		size int
	}{
		{"project_tree", 500},
		{"project_search", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := obj{"project": p.ID, "limit": 1000}
			if tc.name == "project_search" {
				args["query"] = "命中"
			}
			for _, offset := range []int{0, tc.size} {
				var rpc rpcResult
				offlinePost(t, handler, "/mcp", obj{"jsonrpc": "2.0", "method": "tools/call", "id": "page",
					"params": obj{"name": tc.name, "arguments": args}}, &rpc)
				if rpc.Error != nil || rpc.Result.IsError || len(rpc.Result.Content) != 1 {
					t.Fatalf("offset %d limit 1000 rejected: rpc=%v isError=%v", offset, rpc.Error, rpc.Result.IsError)
				}
				var page obj
				if err := json.Unmarshal([]byte(rpc.Result.Content[0].Text), &page); err != nil {
					t.Fatal(err)
				}
				want := min(tc.size, tc.size+1-offset)
				items, _ := page["items"].([]any)
				if len(items) != want || page["offset"] != float64(offset) || page["nextOffset"] != float64(offset+want) || page["limited"] != (offset == 0) {
					t.Fatalf("requested offset %d, got %d items, offset=%v nextOffset=%v limited=%v", offset, len(items), page["offset"], page["nextOffset"], page["limited"])
				}
				if tc.name == "project_tree" && page["total"] != float64(501) {
					t.Fatalf("total=%v, want 501", page["total"])
				}
				if offset != 0 {
					last := items[0].(obj)
					if last["path"] != "matches.txt" || tc.name == "project_search" && last["line"] != float64(201) {
						t.Fatalf("unexpected last item: %v", last)
					}
				}
				args["offset"] = page["nextOffset"]
			}
		})
	}
}
