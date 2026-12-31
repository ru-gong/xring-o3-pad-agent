package core

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"yingtian/bridge/internal/downstream"
)

type harness struct {
	*testing.T
	e    *Engine
	c    Config
	path string
	key  *ecdsa.PrivateKey
}

func lab(t *testing.T) *harness {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(root, "demo.txt")
	if err = os.WriteFile(name, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "state.enc")
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	pub, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	state := make([]byte, 32)
	rand.Read(state)
	c := Config{Projects: []Project{{ID: "lab", Name: "Test", Root: root, Enabled: true, AllowAgent: true, AllowWrite: true, Dirs: []string{"."}}}, StateKey: base64.StdEncoding.EncodeToString(state), PadApprovalKey: base64.StdEncoding.EncodeToString(pub), Agent: AgentConfig{Enabled: true}}
	e := New(file)
	e.model = func(_ context.Context, c AgentConfig, msg AgentInput) (Decision, error) {
		if msg.Task.Content == "deny" {
			return Decision{"reject", "拒绝"}, nil
		}
		if msg.Task.Content == "fix" {
			return Decision{"revise", "请修改"}, nil
		}
		return Decision{"approve", "测试通过"}, nil
	}
	if err := e.Configure(c, "device"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	return &harness{t, e, c, name, k}
}
func (h *harness) call(op string, r Request, local bool) any {
	h.Helper()
	v, err := h.e.Call(context.Background(), op, r, local)
	if err != nil {
		h.Fatalf("%s: %v", op, err)
	}
	return v
}
func (h *harness) blocked(op string, r Request, local bool) {
	h.Helper()
	if _, e := h.e.Call(context.Background(), op, r, local); e == nil {
		h.Fatal(op, "unexpectedly allowed")
	}
}
func (h *harness) wait(t Task) Task {
	h.Helper()
	for i := 0; i < 150; i++ {
		v := h.call("get", ref(t), false).(Task)
		if v.Status != "running" && v.Status != "reviewing" {
			return v
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.Fatal("request timed out")
	return Task{}
}
func (h *harness) stage(content string) Task {
	h.Helper()
	return h.wait(h.call("propose", Request{Project: "lab", RequestID: randID(), Path: "demo.txt", Content: content}, false).(Task))
}
func (h *harness) expect(s string) {
	h.Helper()
	b, err := os.ReadFile(h.path)
	if err != nil || string(b) != s {
		h.Fatal(err, "unexpected file contents")
	}
}
func ref(t Task) Request { return Request{Project: "lab", ID: t.ID, Version: t.Version} }
func (h *harness) sign(t Task) Request {
	a := ref(t)
	payload := h.call("challenge", a, false).(map[string]any)["payload"].(string)
	sum := sha256.Sum256([]byte(payload))
	sig, _ := ecdsa.SignASN1(rand.Reader, h.key, sum[:])
	a.Signature = base64.StdEncoding.EncodeToString(sig)
	return a
}
func TestUpdateServiceToken(t *testing.T) {
	s := downstream.Service{ID: downstream.QuickSCMID, Kind: "http", Profile: "scm", URL: "https://lab.invalid/mcp", Token: "old",
		Rules: []downstream.Rule{{Tool: "scm_search_materials", Mode: "read", Params: []string{"q"}, Digest: strings.Repeat("a", 64)}}}
	manual := s
	manual.ID = "scm-manual"
	h := lab(t)
	h.c.Projects[0].Services = []string{s.ID}
	h.c.Services = []downstream.Service{manual, s}
	if err := h.e.Configure(h.c, "device"); err != nil {
		t.Fatal(err)
	}
	pending := h.stage("reviewed")
	if pending.Status != "approved" {
		t.Fatal("missing test approval")
	}
	epoch, ctx := h.e.epoch, h.e.ctx
	before, err := os.ReadFile(h.e.stateFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][3]string{
		{manual.ID, s.URL, "new"}, {s.ID, "https://other.invalid/mcp", "new"}, {s.ID, s.URL, ""},
		{s.ID, s.URL, " "}, {s.ID, s.URL, "bad\nheader"}, {s.ID, s.URL, strings.Repeat("a", 8193)},
	} {
		if h.e.UpdateServiceToken(args[0], args[1], args[2]) == nil {
			t.Fatal("invalid rotation accepted")
		}
	}
	snapshot, err := h.e.Service(s.ID)
	if err != nil || !reflect.DeepEqual(snapshot, s) {
		t.Fatal("rejection changed service")
	}
	if err := h.e.UpdateServiceToken(s.ID, s.URL, "fresh"); err != nil {
		t.Fatal(err)
	}
	current, err := h.e.Service(s.ID)
	s.Token = "fresh"
	if err != nil || !reflect.DeepEqual(current, s) || snapshot.Token != "old" || h.c.Services[1].Token != "old" ||
		!reflect.DeepEqual(h.e.config.Services[0], manual) || h.e.epoch != epoch || h.e.ctx != ctx || ctx.Err() != nil {
		t.Fatal("refresh changed service scope or interrupted a snapshot")
	}
	if got := h.call("get", ref(pending), false); !reflect.DeepEqual(got, pending) {
		t.Fatal("refresh invalidated pending approval")
	}
	if after, err := os.ReadFile(h.e.stateFile); err != nil || !bytes.Equal(before, after) {
		t.Fatal("refresh persisted state")
	}
}

func TestUpdateServiceTokenRejectsInvalidScope(t *testing.T) {
	s := downstream.Service{ID: downstream.QuickSCMID, Kind: "http", Profile: "scm", URL: "https://lab.invalid/mcp", Token: "old"}
	for _, change := range []func(*Engine){
		func(e *Engine) { e.epoch = "" },
		func(e *Engine) { e.config.Services = nil },
		func(e *Engine) { e.config.Services[0].Kind = "stdio" },
		func(e *Engine) { e.config.Services[0].Profile = "generic" },
		func(e *Engine) { e.config.Services[0].CAPEM = "fixture" },
		func(e *Engine) { e.config.Services[0].Rules = []downstream.Rule{{Mode: "write"}} },
	} {
		e := New("")
		e.epoch = "fixture"
		e.config.Services = []downstream.Service{s}
		change(e)
		if e.UpdateServiceToken(s.ID, s.URL, "new") == nil || len(e.config.Services) > 0 && e.config.Services[0].Token != "old" {
			t.Fatal("invalid engine scope accepted or mutated")
		}
	}
}

func TestWorkflowVariants(t *testing.T) {
	h := lab(t)
	x := h.stage("deny")
	if x.Status != "rejected" {
		t.Fatal(x.Status)
	}
	h.blocked("approve", ref(x), true)
	y := h.stage("fix")
	if y.Status != "revise" {
		t.Fatal(y.Status)
	}
	h.blocked("approve", ref(y), true)
	a := ref(y)
	a.Text = "revision"
	y = h.wait(h.call("revise", a, false).(Task))
	if y.Version != 2 || y.Status != "approved" {
		t.Fatal(y)
	}
	h.blocked("approve", a, true)
	h.blocked("approve", ref(y), false)
	h.blocked("signed", ref(y), false)
	sig := h.sign(y)
	u := ref(y)
	u.Text = "需要补充什么？"
	z := h.wait(h.call("discuss", u, false).(Task))
	if z.Version != 3 || len(z.Messages) != 5 {
		t.Fatal(z)
	}
	h.blocked("signed", sig, false)
	h.expect("old")
	r := h.sign(z)
	if v := h.call("signed", r, false).(Task); v.Status != "completed" || v.Receipt == "" {
		t.Fatal(v)
	}
	h.expect("revision")
	h.blocked("signed", r, false)
	h.blocked("approve", ref(z), true)
}
func TestConcurrentConfirmation(t *testing.T) {
	h := lab(t)
	x := h.stage("test")
	r := h.sign(x)
	results := make(chan error, 2)
	for _, op := range []string{"approve", "signed"} {
		go func() { _, err := h.e.Call(context.Background(), op, r, op == "approve"); results <- err }()
	}
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		t.Fatal(first, second)
	}
	h.expect("test")
}
func TestStateRestartAndTamper(t *testing.T) {
	h := lab(t)
	task := h.stage("sensitive body")
	raw, _ := os.ReadFile(h.e.stateFile)
	if bytes.Contains(raw, []byte(task.Content)) {
		t.Fatal("plaintext state")
	}
	old := h.sign(task)
	for i := 0; i < 2; i++ {
		store := h.e.stateFile
		h.e.Close()
		h.e = New(store)
		defer h.e.Close()
		if e := h.e.Configure(h.c, "device"); e != nil {
			t.Fatal(e)
		}
		h.blocked("signed", old, false)
		v := h.call("get", old, false).(Task)
		if i == 0 {
			if v.Status != "pending" {
				t.Fatal(v.Status)
			}
			h.e.tasks[task.ID].Status = "running"
			if err := h.e.save(); err != nil {
				t.Fatal(err)
			}
		} else if v.Status != "uncertain" {
			t.Fatal(v.Status)
		}
	}
	h.expect("old")
	raw[15] ^= 3
	os.WriteFile(h.e.stateFile, raw, 0600)
	if err := New(h.e.stateFile).Configure(h.c, "device"); err == nil {
		t.Fatal("tampered state accepted")
	}
}
func TestVersionConflictAndExpiry(t *testing.T) {
	h := lab(t)
	x := h.stage("write")
	os.WriteFile(h.path, []byte("other"), 0600)
	if h.call("approve", ref(x), true).(Task).Status != "conflict" {
		t.Fatal("changed original written")
	}
	h.expect("other")
	x = h.stage("late")
	h.e.tasks[x.ID].Deadline = 1
	h.blocked("approve", ref(x), true)
	h.expect("other")
}
func TestScopeRotation(t *testing.T) {
	h := lab(t)
	x := h.stage("do not send")
	sig := h.sign(x)
	if err := h.e.Configure(h.c, "rotated"); err != nil {
		t.Fatal(err)
	}
	h.blocked("get", ref(x), false)
	h.blocked("signed", sig, false)
	h.blocked("approve", ref(x), true)
	h.expect("old")
}
func TestModeAndAnalysis(t *testing.T) {
	h := lab(t)
	h.blocked("project_read", Request{Project: "lab", Mode: "B", Path: "demo.txt"}, false)
	h.blocked("analyze", Request{Project: "lab", Mode: "A", Text: "read", RequestID: randID()}, false)
	a := Request{Project: "lab", Mode: "C", Text: "analyse", Path: "demo.txt", RequestID: randID()}
	r := h.wait(h.call("analyze", a, false).(Task))
	if r.Status != "completed" {
		t.Fatal(r)
	}
	req := ref(r)
	req.Text = "继续"
	r = h.wait(h.call("continue", req, false).(Task))
	if len(r.Messages) != 3 {
		t.Fatal(r)
	}
	h.blocked("approve", ref(r), true)
	h.blocked("signed", ref(r), false)
	h.expect("old")
	if err := h.e.Configure(h.c, "device"); err != nil {
		t.Fatal(err)
	}
	h.blocked("get", ref(r), false)
}
func TestBadReviewNeverGrants(t *testing.T) {
	h := lab(t)
	h.e.model = func(context.Context, AgentConfig, AgentInput) (Decision, error) {
		return Decision{"approve", ""}, errors.New("bad")
	}
	x := h.stage("new")
	h.blocked("approve", ref(x), true)
	h.expect("old")
	for _, s := range []string{"{}", "approve", `{"decision":"yes","text":"ok"}`, `{"decision":"approve","text":""}`, `{"decision":"approve","text":"ok","extra":1}`} {
		if _, err := parseDecision([]byte(s)); err == nil {
			t.Fatal("invalid decision")
		}
	}
}
func TestSandboxAgentInput(t *testing.T) {
	h := lab(t)
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	exe := filepath.Join(dir, "test-review")
	script := "#!/bin/sh\nif test -n \"$YT_PRIVATE\" || test -n \"$OPENAI_API_KEY\"; then exit 3; fi\ncat >/dev/null\nprintf '%s' '{\"decision\":\"revise\",\"text\":\"comment\"}'\n"
	if err := os.WriteFile(exe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("YT_PRIVATE", "fake")
	c := AgentConfig{Command: exe, Enabled: true}
	d, err := RunAgent(context.Background(), c, AgentInput{Project: "lab"})
	if err != nil || d.Text != "comment" {
		t.Fatal(d, err)
	}
	h.expect("old")
}
func TestAndroidChallengeLayout(t *testing.T) {
	h := lab(t)
	x := h.stage("演示文件")
	parts := strings.Split(h.e.signedPayload(&x), "|")
	if len(parts) != 11 || parts[0] != "YTB1" || parts[9] != digest([]byte(x.Content)) || parts[10] != digest([]byte(x.Base)) {
		t.Fatal(parts)
	}
	data, _ := json.Marshal(x)
	if !bytes.Contains(data, []byte(`"version":1`)) {
		t.Fatal("bad wire type")
	}
}
