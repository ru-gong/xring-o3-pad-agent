package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"yingtian/bridge/internal/core"
	"yingtian/bridge/internal/downstream"
	"yingtian/bridge/internal/rolememory"
)

func quickSCMFixture(t *testing.T) (downstream.Service, func(string, bool)) {
	t.Helper()
	dir := filepath.Join(testHome(t), ".codex")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	register := func(url string, enabled bool) {
		t.Helper()
		text := fmt.Sprintf("[mcp_servers.scm-local]\nurl=%q\nenabled=%t\n", url, enabled)
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := downstream.Service{ID: downstream.QuickSCMID, URL: "https://lab.invalid/mcp", Kind: "http", Profile: "scm", Token: "old",
		Rules: []downstream.Rule{{Tool: "scm_search_materials", Mode: "read", Params: []string{"q"}, Digest: strings.Repeat("a", 64)}}}
	register(s.URL, true)
	return s, register
}

func TestSCMTokenUpdateControl(t *testing.T) {
	s, register := quickSCMFixture(t)
	h := isolatedHost(t, "")
	const op = "scm_token_update"
	refresh := obj{"url": s.URL, "accessToken": "new"}
	controlRequest(t, h, op, refresh, false)
	manual := s
	manual.ID = "scm-manual"
	controlRequest(t, h, "configure", core.Config{Services: []downstream.Service{manual}}, true)
	controlRequest(t, h, op, refresh, false)
	controlRequest(t, h, "configure", core.Config{Services: []downstream.Service{manual, s}}, true)
	generation := h.generation
	server := &http.Server{}
	h.srv = server // running sentinel, no listener
	probe, cancel := context.WithCancel(t.Context())
	defer cancel()
	h.cancelProbe = cancel
	grant := &downstream.Authorization{}
	h.grants["active"] = grant
	check := func(want downstream.Service) {
		t.Helper()
		got, err := h.e.Service(want.ID)
		if err != nil || !reflect.DeepEqual(got, want) || !reflect.DeepEqual(h.cfg.Services, []downstream.Service{manual, want}) {
			t.Fatal("host and engine must only change the quick bearer")
		}
		if h.generation != generation || !h.ready || h.srv != server || probe.Err() != nil || h.grants["active"] != grant {
			t.Fatal("token operation interrupted host or invalidated grant")
		}
	}
	for _, args := range []obj{
		{"accessToken": "new"}, {"url": "https://other.invalid/mcp", "accessToken": "new"},
		{"url": s.URL, "accessToken": ""}, {"url": s.URL, "accessToken": "bad\nheader"},
		{"url": s.URL, "accessToken": "new", "service": manual.ID}, {"url": s.URL, "accessToken": "new", "rules": []any{}},
		{"url": s.URL, "accessToken": "new", "caPem": "fixture"}, {"url": s.URL, "accessToken": "new", "project": "other"},
	} {
		controlRequest(t, h, op, args, false)
		check(s)
	}
	register(s.URL, false)
	controlRequest(t, h, op, refresh, false)
	check(s)
	register("https://other.invalid/mcp", true)
	controlRequest(t, h, op, refresh, false)
	check(s)
	register(s.URL, true)
	// A valid but different rule must be caught even before the first update.
	h.cfg.Services[1].Rules[0].Params[0] = "page"
	controlRequest(t, h, op, refresh, false)
	h.cfg.Services[1].Rules[0].Params[0] = "q"
	check(s)
	if got := controlRequest(t, h, op, refresh, true); !reflect.DeepEqual(got, obj{"ok": true}) {
		t.Fatal("unexpected output from token update")
	}
	s.Token = "new"
	check(s)
	h.cfg.Services[1].Rules = nil
	controlRequest(t, h, op, obj{"url": s.URL, "accessToken": "drift"}, false)
	h.cfg.Services[1].Rules = s.Rules
	check(s)
	controlRequest(t, h, "configure", obj{"projects": "broken"}, false)
	controlRequest(t, h, op, obj{"url": s.URL, "accessToken": "stale"}, false)
	if got, err := h.e.Service(s.ID); err != nil || got.Token != "new" || h.ready {
		t.Fatal("failed configuration left stale engine accessible")
	}
}

func TestSCMTokenUpdateConcurrentControl(t *testing.T) {
	s, _ := quickSCMFixture(t)
	h := isolatedHost(t, "")
	configure := func(service downstream.Service) cmd {
		raw, err := json.Marshal(core.Config{Services: []downstream.Service{service}})
		if err != nil {
			t.Fatal(err)
		}
		return cmd{Op: "configure", Args: raw}
	}
	other := s
	other.URL = "https://other.invalid/mcp"
	apply, change := configure(s), configure(other)
	update := cmd{Op: "scm_token_update", Args: []byte(controlJSON(t, obj{"url": s.URL, "accessToken": "new"}))}
	if _, err := h.control(apply); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, q := range []cmd{apply, change, update, update, {Op: "stop"}, {Op: "status"}} {
		wg.Go(func() {
			for range 40 {
				if _, err := h.control(q); err != nil && q.Op != update.Op {
					t.Error(err)
					return
				}
				current, err := h.e.Service(s.ID)
				if err != nil || current.URL != s.URL && current.Token != "old" {
					t.Error("token crossed configuration boundary")
					return
				}
			}
		})
	}
	wg.Wait()
	got, err := h.e.Service(s.ID)
	if err != nil || !reflect.DeepEqual(got, h.cfg.Services[0]) || h.generation != 81 {
		t.Fatal("inconsistent control and engine state")
	}
}

func TestQuickPrivateControlAndSourceRecheck(t *testing.T) {
	home := testHome(t)
	write := func(rel, body string) {
		path := filepath.Join(home, rel)
		if os.MkdirAll(filepath.Dir(path), 0700) != nil || os.WriteFile(path, []byte(body), 0600) != nil {
			t.Fatal("fixture")
		}
	}
	write(".codex/config.toml", fmt.Sprintf(`[mcp_servers.scm-local]
url = "https://lab.invalid/mcp"
[mcp_servers.enterprise-agent-memory]
command = "%s/service/.venv/bin/agent-memory-mcp"
[mcp_servers.enterprise-agent-memory.env]
AGENT_MEMORY_CONFIG = "%s/service/config/agent-memory.yaml"
`, home, home))
	write("service/.venv/bin/agent-memory-mcp", "never execute")
	write("service/config/agent-memory.yaml", `enabled: true
status: shadow
database: {schema: agent_memory, default_url: 'postgresql:///sample'}
registry: {agents_file: agent-registry.yaml, sources_file: source-registry.yaml}
`)
	write("service/config/agent-registry.yaml", `agents:
  - {agent_id: alpha, display_name: 合成岗, thread_ids: [PRIVATE_FIXTURE], primary_namespace: agent.alpha}
`)
	write("service/config/source-registry.yaml", "sources: []")
	h := isolatedHost(t, "")
	controlRequest(t, h, "memory_roles", obj{}, false)
	controlRequest(t, h, "configure", obj{}, true)
	roles := controlRequest(t, h, "memory_roles", obj{}, true).([]rolememory.Role)
	if len(roles) != 1 || strings.Contains(controlJSON(t, roles), "PRIVATE_FIXTURE") {
		t.Fatal("scope picker")
	}
	args := obj{"project": "lab", "selection": roles[0].ID, "pin": roles[0].Pin}
	service := controlRequest(t, h, "memory_preset", args, true).(downstream.Service)
	if !downstream.InProject(service, "lab") || service.Command != "" || len(service.Rules) != 1 {
		t.Fatal("scope")
	}
	write("service/config/source-registry.yaml", "sources: []\n")
	controlRequest(t, h, "memory_preset", args, false)
	controlRequest(t, h, "scm_preset", obj{}, true)
	for _, op := range []string{"scm_begin", "scm_complete", "scm_refresh", "scm_rules"} {
		controlRequest(t, h, op, obj{"url": "https://other.invalid/mcp"}, false)
	}
	controlRequest(t, h, "scm_begin", obj{"url": "https://lab.invalid/mcp", "scope": "read write"}, false)
	if h.wg != nil || h.srv != nil || len(h.grants) != 0 || len(h.cfg.Services) != 0 {
		t.Fatal("draft changed active policy")
	}
}
