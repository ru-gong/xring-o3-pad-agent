package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"yingtian/bridge/internal/downstream"
)

var errState = errors.New("状态、版本或授权已变化，操作未执行")

func required(op string) string {
	switch op {
	case "project_tree", "project_read", "project_search", "project_diff", "project_git_status", "propose":
		return "A"
	case "capability_query", "capability_propose":
		return "B"
	case "analyze", "continue":
		return "C"
	}
	return ""
}
func (e *Engine) Call(ctx context.Context, op string, r Request, local bool) (any, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.epoch == "" {
		return nil, errors.New("请先配置连接器")
	}
	if r.Patch != nil && (op != "propose" || r.Content != "") {
		return nil, denied
	}
	e.prune()
	if op == "project_list" {
		list := []any{}
		for _, p := range e.config.Projects {
			if p.Enabled {
				list = append(list, e.info(p))
			}
		}
		return list, nil
	}
	if local && op == "tasks" {
		return e.tasksFor(r.Project, true), nil
	}
	if local && r.ID != "" && r.Project == "" {
		t, err := e.task(r, true)
		if err != nil {
			return nil, err
		}
		if op == "get" {
			return t.copy(), nil
		}
		r.Project = t.Project
	}
	p, err := e.project(r.Project)
	if err != nil {
		return nil, err
	}
	if !local && p.toolsOnly() {
		switch op {
		case "project_info", "capability_list", "capability_query", "agent_list":
		case "tasks":
			return []any{}, nil
		default:
			return nil, denied
		}
	}
	mode := r.Mode
	if mode == "" {
		mode = p.DefaultMode
	}
	if !local && mode != "" && mode != "auto" && required(op) != "" && mode != required(op) {
		label := map[string]string{"A": "项目文件", "B": "MCP 工具", "C": "独立分析"}[required(op)]
		return nil, fmt.Errorf("请切换到「%s」模式后重试", label)
	}
	switch op {
	case "project_info":
		return e.info(p), nil
	case "agent_list":
		if p.AllowAgent && e.config.Agent.Enabled {
			return []string{"isolated"}, nil
		}
		return []string{}, nil
	case "project_tree":
		return p.tree(r.Path, r.Offset, r.Limit)
	case "project_search":
		return p.search(r.Path, r.Query, r.Offset, r.Limit)
	case "project_read":
		if r.Offset != 0 || r.Limit != 0 {
			return p.readRange(r.Path, r.Offset, r.Limit)
		}
		text, err := p.read(r.Path)
		if err != nil {
			return nil, denied
		}
		return map[string]any{"path": r.Path, "text": text, "sha256": digest([]byte(text))}, nil
	case "project_git_status":
		return p.gitStatus()
	case "project_diff":
		return p.gitDiff(r.Path)
	case "capability_list":
		out := []any{}
		for _, id := range p.Services {
			s, _ := e.service(p, id)
			for _, ru := range s.Rules {
				if ru.Mode == "write" && !p.AllowWrite {
					continue
				}
				item := map[string]any{"service": s.ID, "tool": ru.Tool, "mode": ru.Mode, "params": ru.Params}
				if s.ScopeName != "" {
					item["scope"] = s.ScopeName
				}
				out = append(out, item)
			}
		}
		return out, nil
	case "capability_query":
		s, err := e.service(p, r.Service)
		if err != nil {
			return nil, err
		}
		if err = downstream.Check(s, r.Tool, r.Arguments, "read"); err != nil {
			return nil, err
		}
		epoch := e.epoch
		e.mu.Unlock()
		result, err := e.client.Call(ctx, s, r.Tool, r.Arguments, "read")
		e.mu.Lock()
		if epoch != e.epoch {
			return nil, denied
		}
		return result, err
	case "tasks":
		return e.tasksFor(p.ID, false), nil
	case "propose", "capability_propose", "analyze":
		return e.create(p, r, op, local)
	}
	t, err := e.task(r, local)
	if err != nil {
		return nil, err
	}
	if op == "get" {
		return t.copy(), nil
	}
	if op == "challenge" && e.verifier != nil && t.Status == "approved" && time.Now().Unix() < t.Deadline {
		if err := e.checkReviewRules(p, t); err != nil {
			return nil, err
		}
		return map[string]any{"payload": e.signedPayload(t), "task": t.copy()}, nil
	}
	if t.Version != r.Version || t.Scope != e.epoch || !safeText(r.Text) || len(r.Text) > MaxFile {
		return nil, errState
	}
	if op == "cancel" || op == "reject" {
		if terminal(t.Status) || t.Status == "running" && t.Kind != "analysis" {
			return nil, errState
		}
		if cancel := e.jobs[t.ID]; cancel != nil {
			cancel()
		}
		t.Version++
		t.Status = "cancelled"
		if op == "reject" && local {
			t.Status = "rejected"
		}
		t.Nonce = ""
		return t.copy(), e.save()
	}
	if e.jobs[t.ID] != nil {
		return nil, errState
	}
	if op == "continue" && t.Kind == "analysis" && t.Status == "completed" && p.AllowAgent && len(r.Text) > 0 && len(r.Text) < 12000 && len(t.Messages) < 20 {
		next := t.copy()
		next.Version++
		next.Messages = append(next.Messages, Message{"user", r.Text})
		return e.run(&next, p)
	}
	if terminal(t.Status) || t.Kind == "analysis" {
		return nil, errState
	}
	switch op {
	case "approve", "signed":
		if op == "approve" && !local || op == "signed" && !e.verified(t, r.Signature) {
			return nil, denied
		}
		if !p.AllowWrite || t.Status != "approved" || t.Nonce == "" || time.Now().Unix() >= t.Deadline {
			return nil, errState
		}
		return e.execute(p, t)
	case "revise", "review", "discuss":
		if len(t.Messages) >= 32 || !e.config.Agent.Enabled {
			return nil, errors.New("未配置独立评审或提案讨论已达上限")
		}
		next := t.copy()
		if op == "revise" {
			if err = e.prepare(p, &next, r.Text, nil); err != nil {
				return nil, err
			}
			next.Messages = append(next.Messages, Message{"user", "请重新评审最新草案"})
		}
		if op == "discuss" {
			if strings.TrimSpace(r.Text) == "" || len(r.Text) > 12000 {
				return nil, denied
			}
			next.Messages = append(next.Messages, Message{"user", r.Text})
		}
		next.Version++
		next.Nonce = ""
		next.Deadline = 0
		return e.run(&next, p)
	}
	return nil, denied
}
func (e *Engine) info(p Project) any {
	return map[string]any{"id": p.ID, "name": p.Name, "directories": p.Dirs, "canPropose": p.AllowWrite, "agent": p.AllowAgent && e.config.Agent.Enabled, "defaultMode": p.DefaultMode}
}

var validBaseSHA = regexp.MustCompile("^[0-9a-f]{64}$").MatchString

func (patch Patch) replace(old, base string) (string, error) {
	if !validBaseSHA(patch.ExpectedBaseSHA) {
		return "", errors.New("expectedBaseSha 须为 64 位小写十六进制 SHA-256")
	}
	if base == "missing" || patch.ExpectedBaseSHA != base {
		return "", conflict
	}
	if patch.OldText == "" {
		return "", errors.New("oldText 不能为空")
	}
	at := strings.Index(old, patch.OldText)
	if at < 0 {
		return "", errors.New("原文件中未找到 oldText")
	}
	// Count overlapping matches too (e.g. "aa" in "aaa").
	if strings.LastIndex(old, patch.OldText) != at {
		return "", errors.New("oldText 在原文件中出现多次，请提供唯一匹配的上下文")
	}
	if len(patch.NewText) > MaxFile {
		return "", denied
	}
	return old[:at] + patch.NewText + old[at+len(patch.OldText):], nil
}

func (e *Engine) prepare(p Project, t *Task, content string, patch *Patch) error {
	if !p.AllowWrite || patch != nil && (t.Kind != "file" || content != "") {
		return denied
	}
	switch t.Kind {
	case "file":
		if !p.writable(t.Path) {
			return denied
		}
		old, base, err := p.snapshot(t.Path)
		if err != nil {
			return err
		}
		if t.Base != "" && t.Base != base {
			return conflict
		}
		t.PatchHash = ""
		if patch != nil {
			content, err = patch.replace(old, base)
			if err != nil {
				return err
			}
			// Keep retries recognizable after apply or restart, without storing
			// the original fragment or reapplying it to the new file.
			t.PatchHash = digest(marshal(patch))
		}
		if content == "" || !safeText(content) {
			return denied
		}
		if old == content {
			return errors.New("内容未变化")
		}
		t.Base = base
		t.Content = content
		t.Diff = fileDiff(t.Path, old, content)
	case "tool":
		if content == "" || !safeText(content) {
			return denied
		}
		s, err := e.service(p, t.Service)
		if err != nil {
			return err
		}
		var args map[string]any
		if json.Unmarshal([]byte(content), &args) != nil || args == nil {
			return denied
		}
		if err = downstream.Check(s, t.Tool, args, "write"); err != nil {
			return err
		}
		b, _ := json.Marshal(args)
		t.Content = string(b)
		combined := map[string]any{}
		for k, v := range args {
			combined[k] = v
		}
		for _, rule := range s.Rules {
			if rule.Tool == t.Tool {
				for k, v := range rule.Fixed {
					combined[k] = v
				}
			}
		}
		b, _ = json.MarshalIndent(combined, "", "  ")
		t.Diff = t.Service + " / " + t.Tool + "\n" + string(b)
	default:
		return denied
	}
	return nil
}

const MaxAnalysisFiles = 5

func analysisPaths(path string, paths []string) ([]string, error) {
	var merged []string
	if path != "" {
		merged = append(merged, path)
	}
	for _, name := range paths {
		if name == "" {
			return nil, denied
		}
		if !slices.Contains(merged, name) {
			if len(merged) >= MaxAnalysisFiles {
				return nil, errors.New("独立分析最多可选择 5 个文件")
			}
			merged = append(merged, name)
		}
	}
	return merged, nil
}

func (t *Task) matchesRequest(op string, r Request) bool {
	switch op {
	case "propose":
		if t.Kind != "file" || t.Path != r.Path {
			return false
		}
		if r.Patch != nil {
			return t.PatchHash == digest(marshal(r.Patch))
		}
		return t.Content == r.Content
	case "analyze":
		return t.Kind == "analysis" && slices.Equal(t.Paths, r.Paths) && t.Content == r.Text
	case "capability_propose":
		return t.Kind == "tool" && t.Service == r.Service && t.Tool == r.Tool && t.Content == string(marshal(r.Arguments))
	}
	return false
}

func (e *Engine) create(p Project, r Request, op string, local bool) (any, error) {
	if len(r.Title) > 256 || !safeText(r.Title) {
		return nil, denied
	}
	if op == "analyze" {
		var err error
		r.Paths, err = analysisPaths(r.Path, r.Paths)
		if err != nil {
			return nil, err
		}
	}
	id := randID()
	if !local {
		if !validID(r.RequestID) || len(r.RequestID) < 8 {
			return nil, errors.New("请为本次任务提供唯一 requestId，重试沿用原值")
		}
		id = digest([]byte(e.epoch + "|" + p.ID + "|" + r.RequestID))[:32]
		if orig := e.tasks[id]; orig != nil {
			if orig.matchesRequest(op, r) {
				return orig.copy(), nil
			}
			return nil, errState
		}
	}
	if len(e.tasks) >= 128 {
		return nil, errors.New("近期任务已达上限，请先在 Mac 核对历史记录")
	}
	t := &Task{ID: id, Scope: e.epoch, Project: p.ID, Title: r.Title, Path: r.Path, Status: "pending", Version: 1, Created: time.Now().UTC().Format(time.RFC3339Nano), Messages: []Message{}}
	switch op {
	case "propose":
		t.Kind = "file"
		if t.Title == "" {
			t.Title = r.Path
		}
		if err := e.prepare(p, t, r.Content, r.Patch); err != nil {
			return nil, err
		}
	case "capability_propose":
		t.Kind = "tool"
		t.Service = r.Service
		t.Tool = r.Tool
		t.Path = ""
		if t.Title == "" {
			t.Title = t.Tool
		}
		if err := e.prepare(p, t, string(marshal(r.Arguments)), nil); err != nil {
			return nil, err
		}
	case "analyze":
		if !p.AllowAgent || !e.config.Agent.Enabled || !safeText(r.Text) || strings.TrimSpace(r.Text) == "" || len(r.Text) > 12000 {
			return nil, denied
		}
		t.Paths = r.Paths
		if len(t.Paths) == 1 {
			t.Path = t.Paths[0]
		}
		t.Kind = "analysis"
		t.Title = clip(r.Text, 40)
		t.Content = r.Text
	default:
		return nil, denied
	}
	if e.config.Agent.Enabled {
		return e.run(t, p)
	}
	if err := e.publish(t); err != nil {
		return nil, err
	}
	return t.copy(), nil
}
func marshal(v any) []byte { b, _ := json.Marshal(v); return b }

// Under e.mu, publish a detached candidate only after all preflight checks.
// A failed save must leave the last accepted version available for retry.
func (e *Engine) publish(t *Task) error {
	previous := e.tasks[t.ID]
	e.tasks[t.ID] = t
	if err := e.save(); err != nil {
		if previous == nil {
			delete(e.tasks, t.ID)
		} else {
			e.tasks[t.ID] = previous
		}
		return err
	}
	return nil
}

func (e *Engine) run(t *Task, p Project) (any, error) {
	if len(e.jobs) >= 3 {
		return nil, errors.New("当前任务繁忙，请稍后重试")
	}
	msg := AgentInput{Project: p.Name}
	if p.RulesFile != "" {
		rules, err := p.read(p.RulesFile)
		if err != nil {
			return nil, denied
		}
		msg.Rules = rules
		t.RulesHash = digest([]byte(rules))
	}
	if t.Kind == "analysis" {
		total := 0
		for _, path := range t.Paths {
			if !p.allows(path) {
				return nil, denied
			}
			content, base, err := p.snapshot(path)
			if err != nil || base == "missing" {
				return nil, conflict
			}
			total += len(content)
			if total > 256<<10 {
				return nil, errors.New("独立分析的文件总大小不能超过 256 KiB")
			}
			msg.Files = append(msg.Files, AgentFile{Path: path, SHA256: base, Content: content})
		}
		if len(msg.Files) == 1 {
			msg.Original = msg.Files[0].Content
		}
	} else if t.Path != "" {
		content, base, readErr := p.snapshot(t.Path)
		if readErr != nil || base != t.Base {
			return nil, conflict
		}
		msg.Original = content
	}
	// Prior answers live in Messages. A new version must not show an old
	// approval or analysis receipt while it is running or if it fails.
	t.Error, t.Review, t.Receipt = "", "", ""
	t.Status = "reviewing"
	if t.Kind == "analysis" {
		t.Status = "running"
	}
	msg.Task = t.copy()
	if err := e.publish(t); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(e.ctx, 4*time.Minute)
	e.jobs[t.ID] = cancel
	cfg := e.config.Agent
	model := e.model
	go func() {
		defer cancel()
		result, err := model(ctx, cfg, msg)
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.jobs, t.ID)
		if t.Status == "cancelled" || t.Status == "rejected" {
			return
		}
		if err != nil || result.Text == "" || len(result.Text) > 24000 {
			t.Status = "revise"
			if t.Kind == "analysis" {
				t.Status = "failed"
			}
			t.Error = modelError(err).Error()
		} else {
			t.Messages = append(t.Messages, Message{"assistant", result.Text})
			t.Review = result.Text
			switch {
			case t.Kind == "analysis":
				t.Status = "completed"
				t.Receipt = result.Text
			case result.Decision == "approve":
				t.Status = "approved"
				t.Nonce = randID()
				ttl := e.config.ApprovalTTLMinutes
				if ttl == 0 {
					ttl = 15
				}
				t.Deadline = time.Now().Add(time.Duration(ttl) * time.Minute).Unix()
			case result.Decision == "reject":
				t.Status = "rejected"
			default:
				t.Status = "revise"
			}
		}
		if err := e.save(); err != nil {
			t.Status = "failed"
			t.Nonce = ""
			t.Error = err.Error()
		}
	}()
	return t.copy(), nil
}

// A device challenge is only a preview. Check again at execution for both
// local and signed approvals, including approvals obtained before a rule edit.
func (e *Engine) checkReviewRules(p Project, t *Task) error {
	if p.RulesFile == "" {
		return nil
	}
	rules, err := p.read(p.RulesFile)
	if err == nil && t.RulesHash == digest([]byte(rules)) {
		return nil
	}
	t.Status = "revise"
	t.Nonce = ""
	t.Deadline = 0
	t.Error = "项目规则已变更或无法读取，请重新评审"
	if err := e.save(); err != nil {
		return err
	}
	return errors.New(t.Error)
}

func (e *Engine) execute(p Project, t *Task) (any, error) {
	t.Nonce = ""
	t.Status = "running"
	if err := e.save(); err != nil {
		t.Status = "failed"
		return nil, err
	}
	if err := e.checkReviewRules(p, t); err != nil {
		return nil, err
	}
	if t.Kind == "file" {
		err := p.apply(t.Path, t.Base, t.Content)
		if err == nil {
			t.Status = "completed"
			t.Receipt = "回读一致 SHA-256 " + digest([]byte(t.Content))
		} else if errors.Is(err, conflict) || errors.Is(err, denied) {
			t.Status = "conflict"
			t.Error = err.Error()
		} else {
			t.Status = "uncertain"
			t.Error = "待核实，不能重发"
		}
		if e.save() != nil {
			t.Status = "uncertain"
			t.Error = "回执存储失败，请核实"
		}
		return t.copy(), nil
	}
	if t.Kind != "tool" {
		return nil, denied
	}
	s, err := e.service(p, t.Service)
	if err != nil {
		return nil, err
	}
	var args map[string]any
	_ = json.Unmarshal([]byte(t.Content), &args)
	ctx, cancel := context.WithTimeout(e.ctx, 2*time.Minute)
	e.jobs[t.ID] = cancel
	go func() {
		defer cancel()
		result, err := e.client.Call(ctx, s, t.Tool, args, "write")
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.jobs, t.ID)
		if err != nil {
			t.Status = "uncertain"
			t.Error = "下游结果待核实，禁止重发"
		} else {
			t.Status = "completed"
			t.Receipt = clip(string(marshal(result)), 4000)
		}
		if e.save() != nil {
			t.Status = "uncertain"
			t.Error = "回执存储失败，请核实"
		}
	}()
	return t.copy(), nil
}
