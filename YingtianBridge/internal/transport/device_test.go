package transport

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
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"yingtian/bridge/internal/core"
)

// Exercise the HTTP handler after a simulated mTLS verification. No listener
// or device credentials are needed. TestMCPTLSAndHTTPBounds covers real TLS.
func offlinePost(t *testing.T, handler http.Handler, path string, body, reply any) {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "https://lab.invalid"+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.TLS.VerifiedChains = [][]*x509.Certificate{{{}}}
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("%s: HTTP %d", path, res.Code)
	}
	if err := json.Unmarshal(res.Body.Bytes(), reply); err != nil {
		t.Fatal(err)
	}
}

// Rebuild the bytes on the simulated Pad, independently of the Mac verifier.
func padPayload(task core.Task) string {
	hash := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
	return strings.Join([]string{
		"YTB1", task.ID, strconv.Itoa(task.Version), task.Project, task.Scope,
		hash(task.Diff), hash(task.Review), strconv.FormatInt(task.Deadline, 10),
		task.Nonce, hash(task.Content), hash(task.Base),
	}, "|")
}

func TestDeviceP256Approval(t *testing.T) {
	var sample struct {
		Task    core.Task
		Payload string
	}
	data, err := os.ReadFile("../../pad/native/app/src/test/resources/approval.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &sample); err != nil || padPayload(sample.Task) != sample.Payload {
		t.Fatalf("Pad payload differs from shared Android fixture: %v", err)
	}
	for _, scenario := range []string{"execute-and-replay", "expired", "key-removed"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				testDeviceApproval(t, scenario, sample.Task)
			})
		})
	}
}

func testDeviceApproval(t *testing.T, scenario string, sample core.Task) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const path = "change.txt"
	file := filepath.Join(root, path)
	if err := os.WriteFile(file, []byte("old\n"), 0600); err != nil {
		t.Fatal(err)
	}

	checkFile := func(want string) {
		t.Helper()
		if b, err := os.ReadFile(file); err != nil || string(b) != want {
			t.Fatalf("unexpected file after approval request: %q, %v", b, err)
		}
	}

	p := core.Project{ID: sample.Project, Name: "YTB-Lab", Root: root, Dirs: []string{"."}, Enabled: true, AllowWrite: true}
	cfg := core.Config{Projects: []core.Project{p}, Agent: core.AgentConfig{Enabled: true}, PadApprovalKey: base64.StdEncoding.EncodeToString(pub)}
	engine := core.NewWithModel("", func(context.Context, core.AgentConfig, core.AgentInput) (core.Decision, error) {
		return core.Decision{Decision: "approve", Text: sample.Review}, nil
	})
	defer engine.Close()
	if err := engine.Configure(cfg, "synthetic-pad"); err != nil {
		t.Fatal(err)
	}
	handler := Server(engine).Handler

	propose := func(id string) core.Task {
		t.Helper()
		args := obj{"project": p.ID, "path": path, "requestId": id, "content": sample.Content}
		var rpc rpcResult
		offlinePost(t, handler, "/mcp", obj{"jsonrpc": "2.0", "method": "tools/call", "id": id,
			"params": obj{"name": "proposal_create", "arguments": args}}, &rpc)
		var task core.Task
		if rpc.Error != nil || rpc.Result.IsError || len(rpc.Result.Content) != 1 || json.Unmarshal([]byte(rpc.Result.Content[0].Text), &task) != nil {
			t.Fatal("failed to create proposal")
		}
		synctest.Wait()
		current, err := engine.Call(t.Context(), "get", core.Request{Project: p.ID, ID: task.ID}, false)
		if err != nil || current.(core.Task).Status != "approved" {
			t.Fatalf("proposal not approved: %v", err)
		}
		return current.(core.Task)
	}

	device := func(op string, task core.Task, signature string, result any) {
		t.Helper()
		args := obj{"project": task.Project, "id": task.ID, "version": task.Version, "signature": signature}
		var reply struct {
			Result json.RawMessage
			Error  string
		}
		offlinePost(t, handler, "/device", obj{"op": op, "args": args}, &reply)
		if result == nil {
			if reply.Error == "" || reply.Result != nil {
				t.Fatalf("%s should be rejected", op)
			}
		} else if reply.Error != "" || json.Unmarshal(reply.Result, result) != nil {
			t.Fatalf("unexpected %s response: %s", op, reply.Error)
		}
	}

	sign := func(task core.Task) string {
		t.Helper()
		sum := sha256.Sum256([]byte(padPayload(task)))
		sig, err := ecdsa.SignASN1(rand.Reader, key, sum[:])
		if err != nil {
			t.Fatal(err)
		}
		return base64.StdEncoding.EncodeToString(sig)
	}

	task := propose("test-approval")
	var challenge struct {
		Task    core.Task
		Payload string
	}
	device("challenge", task, "", &challenge)
	if task.Nonce == "" || task.Deadline <= time.Now().Unix() ||
		challenge.Payload != padPayload(task) || challenge.Payload != padPayload(challenge.Task) {
		t.Fatal("challenge is not byte-for-byte bound to the reviewed task")
	}
	signature := sign(challenge.Task)
	switch scenario {
	case "execute-and-replay":
		wrongDiff, wrongReview, wrongNonce := task, task, task
		wrongDiff.Diff += "!"
		wrongReview.Review += "!"
		wrongNonce.Nonce = sample.Nonce
		for _, changed := range []core.Task{wrongDiff, wrongReview, wrongNonce} {
			device("signed", task, sign(changed), nil)
			checkFile("old\n")
		}
		var done core.Task
		device("signed", task, signature, &done)
		if done.ID != task.ID || done.Status != "completed" || done.Nonce != "" || done.Receipt == "" {
			t.Fatal("valid signature did not execute and consume the nonce")
		}
		device("signed", task, signature, nil)
		device("challenge", task, "", nil)
		checkFile(sample.Content)
	case "expired":
		time.Sleep(time.Until(time.Unix(task.Deadline, 0))) // virtual time
		device("challenge", task, "", nil)
		device("signed", task, signature, nil)
		checkFile("old\n")
	case "key-removed":
		cfg.PadApprovalKey = ""
		if err := engine.Configure(cfg, "synthetic-pad"); err != nil {
			t.Fatal(err)
		}
		device("challenge", task, "", nil)
		device("signed", task, signature, nil)
		// Even a fresh approval in the new scope must be Mac-only.
		fresh := propose("after-revocation")
		device("challenge", fresh, "", nil)
		device("signed", fresh, sign(fresh), nil)
		checkFile("old\n")
	}
}
