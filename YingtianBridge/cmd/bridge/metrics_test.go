package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"yingtian/bridge/internal/core"
	"yingtian/bridge/internal/downstream"
)

func TestControlStatusServiceMetrics(t *testing.T) {
	testHome(t)
	h := isolatedHost(t, "")
	// Missing credentials fail before any network I/O.
	s := downstream.Service{ID: "scm-lab", Kind: "http", Profile: "scm", URL: "https://lab.invalid/PRIVATE"}
	cfg := obj{"services": []downstream.Service{s}}
	controlRequest(t, h, "configure", cfg, true)
	services := func() obj {
		t.Helper()
		status := controlRequest(t, h, "status", obj{}, true).(obj)
		var metrics obj
		if err := json.Unmarshal([]byte(controlJSON(t, status["metrics"])), &metrics); err != nil {
			t.Fatal(err)
		}
		rows, ok := metrics["services"].(obj)
		if !ok || len(metrics) != 1 {
			t.Fatal("expected only a services object in metrics")
		}
		return rows
	}
	for _, reset := range []struct {
		op   string
		args obj
		ok   bool
	}{
		{"stop", obj{}, true},
		{"configure", cfg, true},
		{"configure", obj{"projects": "invalid"}, false},
	} {
		controlRequest(t, h, "tools", obj{"service": s.ID}, false)
		rows := services()
		row, _ := rows[s.ID].(obj)
		ms, ok := row["lastLatencyMs"].(float64)
		if len(rows) != 1 || len(row) != 3 || !ok || ms < 0 || ms != float64(int64(ms)) ||
			row["lastStatus"] != "error" || row["poolWarm"] != false {
			t.Fatal("unexpected service metric fields or values")
		}
		controlRequest(t, h, reset.op, reset.args, reset.ok)
		if len(services()) != 0 {
			t.Fatalf("%s retained metrics from the previous policy", reset.op)
		}
	}
}

func TestControlStatusIncludesProjectMetrics(t *testing.T) {
	testHome(t)
	h := isolatedHost(t, "")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Both clients reject the missing token before any network I/O.
	probe := downstream.Service{ID: "scm-probe", Kind: "http", Profile: "scm", URL: "https://lab.invalid/PRIVATE"}
	project := probe
	project.ID = "scm-project"
	project.Rules = []downstream.Rule{{Tool: "scm_search_materials", Mode: "read", Params: []string{"q"}, Digest: strings.Repeat("a", 64)}}
	cfg := core.Config{
		Projects: []core.Project{{ID: "lab", Name: "Lab", Root: root, Dirs: []string{"."}, Enabled: true, Services: []string{project.ID}}},
		Services: []downstream.Service{probe, project},
	}
	controlRequest(t, h, "configure", cfg, true)
	controlRequest(t, h, "tools", obj{"service": probe.ID}, false)
	query := func() {
		t.Helper()
		controlRequest(t, h, "capability_query", obj{
			"project": "lab", "service": project.ID, "tool": "scm_search_materials", "arguments": obj{"q": "PRIVATE_QUERY"},
		}, false)
		if _, ok := h.e.DownstreamMetrics()[project.ID]; !ok {
			t.Fatal("missing project metric")
		}
	}
	query()
	metrics := func() string {
		t.Helper()
		return controlJSON(t, controlRequest(t, h, "status", obj{}, true).(obj)["metrics"])
	}
	want := controlJSON(t, obj{"services": map[string]downstream.ServiceMetric{
		probe.ID:   h.admin.Metrics()[probe.ID],
		project.ID: h.e.DownstreamMetrics()[project.ID],
	}})
	check := func() {
		t.Helper()
		if got := metrics(); got != want || strings.Contains(got, "PRIVATE") {
			t.Fatal("expected only redacted metrics with project calls taking precedence")
		}
	}
	check()
	controlRequest(t, h, "tools", obj{"service": project.ID}, false)
	check()
	controlRequest(t, h, "stop", obj{}, true)
	if metrics() != `{"services":{}}` {
		t.Fatal("stop retained downstream metrics")
	}

	// Engine clients also reset without a host stop.
	query()
	if err := h.e.Configure(cfg, ""); err != nil {
		t.Fatal(err)
	}
	if len(h.e.DownstreamMetrics()) != 0 {
		t.Fatal("engine reconfiguration retained project metrics")
	}
	query()
	h.e.Close()
	if len(h.e.DownstreamMetrics()) != 0 {
		t.Fatal("engine close retained project metrics")
	}
}
