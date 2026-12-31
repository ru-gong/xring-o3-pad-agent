package core

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestPatchProposalReviewApplyAndRetry(t *testing.T) {
	h := lab(t)
	const before, after = "first\r\n旧值\r\nlast", "first\r\n新值\r\nlast"
	fixtureWrite(t, h.c.Projects[0], "demo.txt", before)
	base := digest([]byte(before))
	req := Request{Project: "lab", Path: "demo.txt", RequestID: randID(), Patch: &Patch{"旧值", "新值", base}}
	task := h.wait(h.call("propose", req, false).(Task))
	if task.Status != "approved" || task.Base != base || task.Content != after || task.Diff != fileDiff(req.Path, before, after) {
		t.Fatal("review did not use the full proposed file and original baseline")
	}
	h.expect(before)
	if retry := h.call("propose", req, false).(Task); retry.ID != task.ID || retry.Nonce != task.Nonce {
		t.Fatal("patch retry issued a new approval")
	}
	other := req
	other.Patch = &Patch{"旧值", "另一值", base}
	h.blocked("propose", other, false)
	done := h.call("signed", h.sign(task), false).(Task)
	if done.Status != "completed" || !strings.Contains(done.Receipt, digest([]byte(after))) {
		t.Fatal("missing patch readback receipt")
	}
	h.expect(after)
	// After a restart the original fragment is gone, but the receipt survives.
	h.e.Close()
	h.e = New(h.e.stateFile)
	t.Cleanup(h.e.Close)
	if err := h.e.Configure(h.c, "device"); err != nil {
		t.Fatal(err)
	}
	if retry := h.call("propose", req, false).(Task); retry.ID != task.ID || retry.Receipt != done.Receipt || retry.Status != "completed" {
		t.Fatal("lost patch receipt")
	}
	h.blocked("propose", other, false)
	h.expect(after)
}

func TestPatchRejectsInvalidOrAmbiguousChanges(t *testing.T) {
	h := lab(t)
	const before = "aaa x x"
	base := digest([]byte(before))
	fixtureWrite(t, h.c.Projects[0], "demo.txt", before)
	for _, tc := range []struct {
		patch Patch
		want  string
	}{
		{Patch{"", "new", base}, "不能为空"},
		{Patch{"absent", "new", base}, "未找到"},
		{Patch{"x", "new", base}, "多次"},
		{Patch{"aa", "new", base}, "多次"},
		{Patch{"aaa", "new", strings.ToUpper(base)}, "小写"},
		{Patch{"aaa", "new", base[1:]}, "64"},
		{Patch{"aaa", "new", strings.Repeat("z", 64)}, "十六进制"},
		{Patch{"aaa", "aaa", base}, "未变化"},
		{Patch{"aaa", "abc\x00", base}, denied.Error()},
		{Patch{"aaa", "PRIVATE KEY-----", base}, denied.Error()},
		{Patch{"aaa", strings.Repeat("a", MaxFile), base}, denied.Error()},
	} {
		req := Request{Project: "lab", Path: "demo.txt", RequestID: randID(), Patch: &tc.patch}
		if _, err := h.e.Call(t.Context(), "propose", req, false); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("expected rejection containing %q, got %v", tc.want, err)
		}
	}
	req := Request{Project: "lab", Path: "demo.txt", RequestID: randID(), Patch: &Patch{"aaa", "new", base}}
	req.Text = "analyse"
	h.blocked("analyze", req, false)
	h.blocked("capability_propose", req, false)
	req.Text = ""
	req.Content = "also supplied"
	h.blocked("propose", req, false)
	req.Content = ""
	req.Path = "new.txt"
	h.blocked("propose", req, false)
	req.Path = "large.txt"
	large := before + strings.Repeat("x", MaxFile)
	fixtureWrite(t, h.c.Projects[0], req.Path, large)
	req.Patch.ExpectedBaseSHA = digest([]byte(large))
	h.blocked("propose", req, false)
	req.Path = "demo.txt"
	if _, err := h.e.Call(t.Context(), "propose", req, false); !errors.Is(err, conflict) {
		t.Fatal("expected a conflict for the wrong base", err)
	}
	if len(h.call("tasks", Request{Project: req.Project}, false).([]Task)) != 0 {
		t.Fatal("rejected patch published a task")
	}
	req.Patch = &Patch{"aaa ", "", base}
	task := h.wait(h.call("propose", req, false).(Task))
	if task.Content != "x x" || task.Status != "approved" {
		t.Fatal("partial deletion failed")
	}
	fixtureWrite(t, h.c.Projects[0], req.Path, "concurrent edit")
	if h.call("approve", ref(task), true).(Task).Status != "conflict" {
		t.Fatal("patch overwrote a concurrent edit")
	}
	h.expect("concurrent edit")
}

func TestApprovalTTLMinutes(t *testing.T) {
	h := lab(t)
	for _, invalid := range []int{-1, 1, 9, 11, 16, 29, 31, 60} {
		h.c.ApprovalTTLMinutes = invalid
		if err := h.e.Configure(h.c, "device"); err == nil {
			t.Errorf("accepted %d minutes", invalid)
		}
	}
	for configured, minutes := range map[int]int{0: 15, 10: 10, 15: 15, 30: 30} {
		h.c.ApprovalTTLMinutes = configured
		if err := h.e.Configure(h.c, "device"); err != nil {
			t.Fatal(err)
		}
		ttl := time.Duration(minutes) * time.Minute
		earliest := time.Now().Add(ttl).Unix()
		task := h.stage("test TTL")
		if task.Status != "approved" || task.Deadline < earliest || task.Deadline > time.Now().Add(ttl).Unix() {
			t.Errorf("configured %d, expected a %d minute window", configured, minutes)
		}
	}
}
