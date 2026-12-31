package downstream

import (
	"encoding/json"
	"strings"
	"testing"
	"yingtian/bridge/internal/rolememory"
)

func TestMemoryIsNotAnMCPForwarder(t *testing.T) {
	role := rolememory.Role{ID: "demo", Name: "合成", Pin: strings.Repeat("a", 64)}
	s, e := MemoryPreset("sample", role)
	if e != nil || !InProject(s, "sample") || InProject(s, "other") {
		t.Fatal("project scope")
	}
	if _, e := New().Tools(t.Context(), s); e == nil {
		t.Fatal("tried original tools")
	}
	if args, e := BoundArguments(s, "memory_search", map[string]any{"query": "demo", "limit": json.Number("2")}, "read"); e != nil || args["role"] != "demo" {
		t.Fatal("scope")
	}
	for _, bad := range []map[string]any{
		{}, {"query": ""}, {"query": "x", "role": "demo"}, {"query": "x", "thread_id": "secret"}, {"query": "x", "limit": true},
		{"query": "x", "agent_id": "other"}, {"query": "x", "path": "/tmp"}, {"query": "x", "limit": 0}, {"query": "x", "limit": 2.5}, {"query": "x", "limit": 11}, {"query": "x", "sql": "anything"}, {"query": "x", "limit": "3"},
	} {
		if Check(s, "memory_search", bad, "read") == nil {
			t.Fatal("unsafe query")
		}
	}
	if Check(s, "memory_search", map[string]any{"query": "demo"}, "write") == nil {
		t.Fatal("write")
	}
	for _, mutate := range []func(*Service){
		func(v *Service) { v.Kind = "stdio"; v.Command = "/tmp/demo" },
		func(v *Service) { v.Kind = "http"; v.URL = "https://fixture.invalid/mcp" },
		func(v *Service) { v.Command = "/tmp/agent-memory-mcp" },
		func(v *Service) { v.Rules[0].Mode = "write" },
		func(v *Service) { v.Rules[0].Digest = "" },
		func(v *Service) { v.Rules[0].Fixed["role"] = "unbound" },
		func(v *Service) { v.Rules[0].Params = []string{"session_id"} },
		func(v *Service) { v.Rules[0].Tool = "memory_stage_candidate" },
		func(v *Service) { v.Rules[0].Tool = "role_dialogue_read" },
		func(v *Service) { v.ScopeName = "/secret" },
		func(v *Service) { v.ScopeName = role.ID },
	} {
		v, _ := MemoryPreset("sample", role)
		mutate(&v)
		if Validate(v) == nil {
			t.Fatal("accepted altered policy")
		}
	}
}
