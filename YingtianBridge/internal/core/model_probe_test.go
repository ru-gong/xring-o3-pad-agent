package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

// In-memory transport: these tests never open a socket or use ambient credentials.
type probeRoundTrip func(*http.Request) (*http.Response, error)

func (f probeRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func probeReply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func probeEnvelope(text string) string {
	return fmt.Sprintf(`{"status":"completed","output":[{"type":"reasoning"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":%q}]}]}`, text)
}

func TestResponseProbeUsesOnlySyntheticInput(t *testing.T) {
	cfg := AgentConfig{Enabled: true, APIKey: "  fake-credential\n", Model: "fixture-model"}
	calls := 0
	rt := probeRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		defer r.Body.Close()
		if r.URL.String() != "https://api.openai.com/v1/responses" || r.Method != "POST" ||
			r.Header.Get("Authorization") != "Bearer fake-credential" {
			t.Fatal("unexpected target or credential source")
		}
		raw, err := io.ReadAll(r.Body)
		var payload struct {
			Model, Input string
			Store        *bool
			Tools        []any
			Text         struct {
				Format struct {
					Type   string
					Strict bool
				}
			}
		}
		if err != nil || strings.Contains(string(raw), "fake-credential") || json.Unmarshal(raw, &payload) != nil ||
			payload.Model != cfg.Model || payload.Store == nil || *payload.Store || payload.Tools == nil ||
			len(payload.Tools) != 0 || payload.Text.Format.Type != "json_schema" || !payload.Text.Format.Strict {
			t.Fatal("probe exposed credentials or requested unexpected capabilities")
		}
		var in AgentInput
		if json.Unmarshal([]byte(payload.Input), &in) != nil || in.Project != "YTB-SelfCheck" ||
			in.Original != "YTB_AGENT_CHECK_V1" || in.Rules != "" || in.Task.Kind != "analysis" ||
			in.Task.Path != "" || in.Task.Project != "" || in.Task.Scope != "" || len(in.Task.Messages) != 0 {
			t.Fatal("probe input was not isolated")
		}
		return probeReply(200, probeEnvelope(`{"decision":"revise","text":"YTB_AGENT_CHECK_V1"}`)), nil
	})
	if err := probeResponses(context.Background(), cfg, rt); err != nil || calls != 1 {
		t.Fatal("expected a single successful probe", err)
	}
	for _, invalid := range []AgentConfig{
		{}, {Enabled: true, Command: "/not-launched", Model: cfg.Model, APIKey: cfg.APIKey},
		{Enabled: true, Model: cfg.Model}, {Enabled: true, APIKey: cfg.APIKey},
		{Enabled: true, APIKey: "bad\nheader", Model: cfg.Model},
	} {
		if probeResponses(context.Background(), invalid, rt) == nil || calls != 1 {
			t.Fatal("invalid settings reached transport")
		}
	}
}

func TestResponseProbeRejectsUnexpectedOrAmbiguousOutput(t *testing.T) {
	cfg := AgentConfig{Enabled: true, Model: "fixture", APIKey: "fake"}
	valid := probeEnvelope(`{"decision":"revise","text":"YTB_AGENT_CHECK_V1"}`)
	for _, body := range []string{
		probeEnvelope(`{"decision":"revise","text":"provider-private-detail"}`),
		probeEnvelope(`{"decision":"approve","text":"YTB_AGENT_CHECK_V1"}`),
		strings.Replace(valid, "completed", "incomplete", 1),
		strings.Replace(valid, "assistant", "user", 1),
		strings.Replace(valid, "output_text", "refusal", 1),
		strings.Replace(valid, "reasoning", "function_call", 1),
		strings.Replace(valid, `"content":[`, `"content":[{"type":"refusal"},`, 1),
		valid + "{}", valid + strings.Repeat(" ", 1<<20), "",
	} {
		err := probeResponses(context.Background(), cfg, probeRoundTrip(func(*http.Request) (*http.Response, error) {
			return probeReply(200, body), nil
		}))
		if err == nil || strings.Contains(err.Error(), "provider-private-detail") {
			t.Fatal("invalid probe output accepted or echoed")
		}
	}
}

func TestResponseErrorsAreRedactedAndNeverRetried(t *testing.T) {
	cfg := AgentConfig{Enabled: true, Model: "fixture", APIKey: "fake"}
	for _, tc := range []struct {
		status        int
		failure, want error
	}{
		{307, nil, errModelRequest}, {400, nil, errModelRequest}, {401, nil, errModelAuth},
		{403, nil, errModelAccess}, {404, nil, errModelMissing}, {429, nil, errModelQuota},
		{503, nil, errModelService}, {504, nil, errModelTimeout},
		{0, errors.New("private-diagnostic"), errModelConnect},
		{0, context.DeadlineExceeded, errModelTimeout}, {0, context.Canceled, errModelCanceled},
	} {
		calls := 0
		err := probeResponses(context.Background(), cfg, probeRoundTrip(func(*http.Request) (*http.Response, error) {
			calls++
			if tc.failure != nil {
				return nil, tc.failure
			}
			r := probeReply(tc.status, "private-diagnostic")
			r.Header = http.Header{"Location": []string{"https://example.invalid/test"}}
			return r, nil
		}))
		if err != tc.want || calls != 1 || modelError(fmt.Errorf("private-diagnostic: %w", err)) != tc.want {
			t.Fatalf("expected one sanitized failure for %d, got %v (%d requests)", tc.status, err, calls)
		}
	}
	if modelError(errors.New("private-diagnostic")) != errModel {
		t.Fatal("unknown error surfaced")
	}
}

func TestFailedFollowupHasNoStaleApprovalOrReceipt(t *testing.T) {
	for _, op := range []string{"continue", "discuss", "revise", "review"} {
		t.Run(op, func(t *testing.T) {
			h := lab(t)
			var original Task
			if op == "continue" {
				original = h.wait(h.call("analyze", Request{Project: "lab", RequestID: randID(), Text: "test"}, false).(Task))
			} else {
				original = h.stage("original proposal")
			}
			h.e.model = func(_ context.Context, _ AgentConfig, in AgentInput) (Decision, error) {
				if in.Task.Review != "" || in.Task.Receipt != "" || in.Task.Nonce != "" ||
					len(in.Task.Messages) == 0 || in.Task.Messages[0].Text != original.Review {
					t.Error("unexpected prior version fields or missing history")
				}
				return Decision{}, fmt.Errorf("private-diagnostic: %w", errModelAuth)
			}
			req := ref(original)
			req.Text = "updated"
			updated := h.wait(h.call(op, req, false).(Task))
			if updated.Receipt != "" || updated.Review != "" || updated.Nonce != "" ||
				updated.Deadline != 0 || updated.Error != errModelAuth.Error() ||
				updated.Version != original.Version+1 || updated.Messages[0].Text != original.Review {
				t.Fatal("stale outcome, unredacted error or lost history")
			}
			h.blocked("approve", ref(original), true)
			h.blocked("approve", ref(updated), true)
			h.expect("old")
		})
	}
}

func TestResponsesAnalysisSeparatesQuestionFromSnapshot(t *testing.T) {
	input := AgentInput{Project: "lab", Task: Task{Kind: "analysis", Path: "public/probe.txt", Content: "What is in this file?"}, Original: "probe-line\n"}
	transport := probeRoundTrip(func(r *http.Request) (*http.Response, error) {
		var payload struct{ Input, Instructions string }
		var actual AgentInput
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || json.Unmarshal([]byte(payload.Input), &actual) != nil ||
			actual.Task.Path != input.Task.Path || actual.Task.Content != input.Task.Content || actual.Original != input.Original ||
			!strings.Contains(payload.Instructions, "original") || !strings.Contains(payload.Instructions, "task.content") ||
			strings.Contains(payload.Instructions, "probe-line") || strings.Contains(payload.Instructions, input.Task.Content) {
			t.Fatal("the model must receive file evidence as data, separate from instructions and question")
		}
		return probeReply(200, probeEnvelope(`{"decision":"revise","text":"probe-line"}`)), nil
	})
	d, err := responses(t.Context(), AgentConfig{Enabled: true, APIKey: "fixture", Model: "fixture"}, input, instructions, transport)
	if err != nil || d.Text != "probe-line" {
		t.Fatalf("unexpected response: %v", err)
	}
}
