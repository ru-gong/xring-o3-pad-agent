package core

import (
	"context"
	"encoding/json"
	"os"
	"testing"
)

func TestAndroidSharedPayload(t *testing.T) {
	b, err := os.ReadFile("../../pad/native/app/src/test/resources/approval.json")
	if err != nil {
		t.Fatal(err)
	}
	var obj struct {
		Task    Task
		Payload string
	}
	if err = json.Unmarshal(b, &obj); err != nil {
		t.Fatal(err)
	}
	if got := New("").signedPayload(&obj.Task); got != obj.Payload {
		t.Fatal("approval payload drift", got)
	}
}
func TestNoAmbientAgentCredentials(t *testing.T) {
	t.Setenv("CODEX_API_KEY", "ambient")
	t.Setenv("OPENAI_API_KEY", "ambient")
	for _, command := range []string{"", "/unreachable/codex"} {
		if _, err := RunAgent(context.Background(), AgentConfig{Enabled: true, Command: command}, AgentInput{}); err != ErrCredential {
			t.Fatalf("unexpected fallback: %v", err)
		}
	}
}

func TestRealDirectorySwapInvalidatesGrant(t *testing.T) {
	for _, dir := range []string{".", "docs"} {
		t.Run("swap-"+dir, func(t *testing.T) {
			h := lab(t)
			p := &h.c.Projects[0]
			p.Dirs = []string{dir}
			fixtureWrite(t, *p, "docs/ok.txt", "safe")
			if err := h.e.Configure(h.c, "device"); err != nil {
				t.Fatal(err)
			}
			req := Request{Project: p.ID, Path: "docs/ok.txt"}
			h.call("project_read", req, false)
			name := p.Root
			if dir != "." {
				name += "/docs"
			}
			if err := os.Rename(name, name+".moved"); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if dir == "." {
					os.RemoveAll(name + ".moved")
				}
			}()
			fixtureWrite(t, *p, "docs/ok.txt", "unexpected data")
			h.blocked("project_read", req, false)
			req.RequestID = randID()
			req.Content = "overwrite?"
			h.blocked("propose", req, false)
		})
	}
}
