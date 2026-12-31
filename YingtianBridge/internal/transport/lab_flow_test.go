//go:build darwin

package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yingtian/bridge/internal/core"
	"yingtian/bridge/internal/downstream"
)

// J04–J06 from the tablet diagnostic script to the Mac engine. Only the
// model, owner confirmation, and tunnel are simulated. All data and pairing
// material are newly generated under t.TempDir.
func TestHermesLabFlow(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(home, "fixture")
	verify := func(action string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "python3", "-I", "-B", "../../scripts/lab.py", action, root)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("lab.py %s: %v: %s", action, err, out)
		}
	}
	verify("init")
	role := filepath.Join(home, "role-search")
	build := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-buildvcs=false", "-o", role, "../../cmd/role-search")
	build.Env = append(build.Environ(), "GOPROXY=off", "GOTOOLCHAIN=local")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build role-search: %v: %s", err, out)
	}
	service := downstream.Service{
		ID: "role-snapshot-12345678", Kind: "stdio", Command: role,
		Args:  []string{"-snapshot", filepath.Join(root, "lab-role.json"), "-role", "lab_quality"},
		Rules: []downstream.Rule{{Tool: "snapshot_search", Mode: "read", Params: []string{"query", "limit"}}},
	}
	reviewer := filepath.Join(home, "fake-reviewer")
	const script = `#!/bin/sh
set -eu
test -z "${OPENAI_API_KEY:-}${CODEX_API_KEY:-}" || exit 2
input=$(cat)
case "$input" in
  *YTB_DENIED_V1*|*lab_quality*) exit 3;;
  *'"kind":"analysis"'*'public/probe.txt'*'YTB_PROBE_V1'*) echo '{"decision":"revise","text":"YTB_PROBE_V1"}';;
  *'"kind":"file"'*'public/change.txt'*'联调专用'*'YTB_BEFORE_V1'*) echo '{"decision":"approve","text":"test review only"}';;
  *) exit 4;;
esac
`
	if err := os.WriteFile(reviewer, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	f := newFixture(t)
	listener := f.server.Listener.Addr().(*net.TCPAddr)
	if listener.IP.String() != "127.0.0.1" {
		t.Fatal("loopback required")
	}
	p := core.Project{
		ID: "p-12345678-0", Name: "YTB-Lab", Root: filepath.Join(root, "YTB-Lab"),
		Enabled: true, Dirs: []string{"public"}, RulesFile: "public/rules.md",
		DefaultMode: "auto", Services: []string{service.ID},
	}
	configure := func(agent, write bool) {
		t.Helper()
		p.AllowAgent, p.AllowWrite = agent, write
		cfg := core.Config{
			Projects: []core.Project{p}, Services: []downstream.Service{service},
			Agent: core.AgentConfig{Enabled: agent, Command: reviewer},
		}
		if err := f.engine.Configure(cfg, f.identity.ClientCert); err != nil {
			t.Fatal(err)
		}
	}
	pair := filepath.Join(home, "pair")
	if err := os.Mkdir(pair, 0700); err != nil {
		t.Fatal(err)
	}
	id := f.identity
	config, err := json.Marshal(obj{"url": "https://" + sampleAddress + ":8443/mcp", "ca": id.CA, "clientCert": id.ClientCert, "clientKey": id.ClientKey})
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"ca.pem": id.CA, "client.pem": id.ClientCert, "client.key": id.ClientKey, "pad.json": string(config)} {
		if err := os.WriteFile(filepath.Join(pair, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	probe, err := filepath.Abs("../../pad/hermes/lab_flow.py")
	if err != nil {
		t.Fatal(err)
	}
	// Task polling makes the connection count variable. Keep all the
	// DNS, socket, mTLS and timeout guards in the stdio test harness.
	run := func(stage, stopAt string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "python3", "-I", "-B", "-c", loopbackStdio, probe, pair,
			sampleAddress, fmt.Sprint(listener.Port), "any", "--project", p.ID, "--run", "testrun001", stage)
		cmd.Dir = home
		cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home, "LC_ALL=en_US.UTF-8"}
		data, err := cmd.CombinedOutput()
		out := string(data)
		for _, value := range []string{home, sampleAddress, "PRIVATE KEY", "BEGIN CERTIFICATE", "YTB_DENIED_V1", "YTB_BEFORE_V1", "YTB_AFTER_V1", "YTB_PROBE_V1"} {
			if strings.Contains(out, value) {
				t.Fatalf("%s: sensitive diagnostic", stage)
			}
		}
		if stopAt != "" {
			if err == nil || !strings.HasPrefix(out, "STOP "+stage+" "+stopAt+" ") {
				t.Fatalf("%s: expected stop at %s, got %v: %s", stage, stopAt, err, out)
			}
			return
		}
		if err != nil || !strings.HasSuffix(out, "PASS ytb-lab "+stage+"\n") || (stage == "propose" && !strings.HasPrefix(out, "WAIT ")) {
			t.Fatalf("%s: expected success, got %v: %s", stage, err, out)
		}
	}
	tasks := func() []core.Task {
		t.Helper()
		result, err := f.engine.Call(t.Context(), "tasks", core.Request{Project: p.ID}, true)
		if err != nil {
			t.Fatal(err)
		}
		return result.([]core.Task)
	}

	configure(false, false)
	run("tools", "")
	run("propose", "project_list")
	if len(tasks()) != 0 {
		t.Fatal("tools-only policy must not create tasks")
	}
	configure(true, false)
	run("analysis", "")
	if list := tasks(); len(list) != 1 || list[0].Kind != "analysis" || list[0].Status != "completed" || list[0].Version != 2 {
		t.Fatal("expected a completed analysis with a follow-up")
	}
	configure(true, true)
	run("rehearse", "")
	if list := tasks(); len(list) != 1 || list[0].Status != "cancelled" || list[0].Version < 4 {
		t.Fatal("expected a discussed, revised and cancelled rehearsal")
	}
	run("propose", "")
	run("propose", "task_list")    // already awaiting the owner
	run("receipt", "project_read") // no receipt while waiting
	list := tasks()
	if len(list) != 2 {
		t.Fatal("expected a separate final proposal")
	}
	proposal := list[0]
	if proposal.Status == "cancelled" {
		proposal = list[1]
	}
	if proposal.Kind != "file" || proposal.Status != "approved" || proposal.Path != "public/change.txt" || proposal.Content != "YTB_AFTER_V1\n" {
		t.Fatal("unexpected change or missing independent review")
	}
	verify("check")
	// Only the local test harness can simulate the authenticated Mac decision.
	req := core.Request{ID: proposal.ID, Version: proposal.Version, Project: p.ID}
	if _, err := f.engine.Call(t.Context(), "approve", req, false); err == nil {
		t.Fatal("remote approval accepted")
	}
	done, err := f.engine.Call(t.Context(), "approve", req, true)
	if err != nil || done.(core.Task).Status != "completed" {
		t.Fatalf("local approval failed: %v", err)
	}
	run("receipt", "")
	if len(tasks()) != 2 {
		t.Fatal("receipt check created another proposal")
	}
	verify("applied")
}
