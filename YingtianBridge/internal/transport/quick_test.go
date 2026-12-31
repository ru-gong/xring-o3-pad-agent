package transport

import (
	"strings"
	"testing"
	"yingtian/bridge/internal/core"
	"yingtian/bridge/internal/downstream"
	"yingtian/bridge/internal/rolememory"
)

func TestMCPQuickScopeIsLocalAndReadOnly(t *testing.T) {
	f := newFixture(t)
	p := f.project
	role := rolememory.Role{ID: "internal_fixture_role", Name: "内部名称", Pin: strings.Repeat("b", 64)}
	s, e := downstream.MemoryPreset(p.ID, role)
	if e != nil {
		t.Fatal(e)
	}
	s.ScopeName = "合成别名"
	p.Services = []string{s.ID}
	cfg := core.Config{Projects: []core.Project{p}, Services: []downstream.Service{s}}
	if e := f.engine.Configure(cfg, f.identity.ClientCert); e != nil {
		t.Fatal(e)
	}
	catalog := f.tool(t, "capability_list", obj{"project": p.ID}, true)
	for _, want := range []string{"memory_search", "合成别名", "query", "limit", s.ID} {
		if !strings.Contains(catalog, want) {
			t.Fatal("missing authorized info", want)
		}
	}
	for _, bad := range []string{role.ID, role.Name, role.Pin, "thread_id", "sourceDigest", "memory_stage_candidate"} {
		if strings.Contains(catalog, bad) {
			t.Fatal("metadata leak")
		}
	}
	for _, admin := range []string{"memory_roles", "memory_preset", "wechat_choices", "wechat_preset", "scm_begin", "scm_rules", "scm_refresh"} {
		f.tool(t, admin, obj{"project": p.ID}, false)
	}
	args := obj{"project": p.ID, "service": s.ID, "tool": "memory_search", "arguments": obj{"role": role.ID, "query": "never run"}}
	f.tool(t, "capability_query", args, false)
	args["requestId"] = "lab-demo-001"
	args["arguments"] = obj{"query": "x"}
	f.tool(t, "capability_propose", args, false)
	cfg.Projects[0].Dirs = []string{}
	if f.engine.Configure(cfg, f.identity.ClientCert) == nil {
		t.Fatal("empty scope with proposals allowed")
	}
	cfg.Projects[0].AllowWrite = false
	if e := f.engine.Configure(cfg, f.identity.ClientCert); e != nil {
		t.Fatal(e)
	}
	f.tool(t, "capability_list", obj{"project": p.ID}, true)
	for _, op := range []string{"project_tree", "project_git_status"} {
		f.tool(t, op, obj{"project": p.ID, "mode": "A"}, false)
	}
	f.tool(t, "project_read", obj{"project": p.ID, "path": "public/brief.md"}, false)
	cfg.Projects[0].ID = "another"
	if f.engine.Configure(cfg, f.identity.ClientCert) == nil {
		t.Fatal("cross project")
	}
}
