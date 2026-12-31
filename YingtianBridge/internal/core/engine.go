package core

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"yingtian/bridge/internal/downstream"
)

func randID() string { var b [16]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }

var validID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,64}$").MatchString

type Config struct {
	Projects           []Project            `json:"projects"`
	Services           []downstream.Service `json:"services"`
	Agent              AgentConfig          `json:"agent"`
	DeviceName         string               `json:"deviceName"`
	PadApprovalKey     string               `json:"padApprovalKey"`
	ApprovalTTLMinutes int                  `json:"approvalTTLMinutes,omitempty"`
	StateKey           string               `json:"stateKey"`
}
type Message struct {
	Role string `json:"role"`
	Text string `json:"text"`
}
type Task struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Project   string    `json:"project"`
	Title     string    `json:"title"`
	Status    string    `json:"status"`
	Version   int       `json:"version"`
	Created   string    `json:"created"`
	Content   string    `json:"content"`
	Path      string    `json:"path"`
	Paths     []string  `json:"paths,omitempty"`
	PatchHash string    `json:"patchHash,omitempty"`
	Diff      string    `json:"diff"`
	Review    string    `json:"review"`
	Messages  []Message `json:"messages"`
	Receipt   string    `json:"receipt"`
	Error     string    `json:"error"`
	Base      string    `json:"base"`
	Service   string    `json:"service"`
	Tool      string    `json:"tool"`
	Scope     string    `json:"scope"`
	Deadline  int64     `json:"deadline"`
	Nonce     string    `json:"nonce"`
	RulesHash string    `json:"rulesHash,omitempty"`
}

func (t Task) copy() Task {
	t.Messages = append([]Message{}, t.Messages...)
	t.Paths = slices.Clone(t.Paths)
	return t
}

type Patch struct {
	OldText         string `json:"oldText"`
	NewText         string `json:"newText"`
	ExpectedBaseSHA string `json:"expectedBaseSha"`
}

type Request struct {
	ID        string         `json:"id"`
	Version   int            `json:"version"`
	Project   string         `json:"project"`
	Mode      string         `json:"mode"`
	Service   string         `json:"service"`
	Tool      string         `json:"tool"`
	Arguments map[string]any `json:"arguments"`
	Path      string         `json:"path"`
	Paths     []string       `json:"paths,omitempty"`
	Text      string         `json:"text"`
	Content   string         `json:"content"`
	Patch     *Patch         `json:"patch,omitempty"`
	Title     string         `json:"title"`
	Query     string         `json:"query"`
	Offset    int            `json:"offset"`
	Limit     int            `json:"limit"`
	RequestID string         `json:"requestId"`
	Signature string         `json:"signature"`
}
type Engine struct {
	mu        sync.Mutex
	config    Config
	epoch     string
	tasks     map[string]*Task
	jobs      map[string]context.CancelFunc
	stateFile string
	aead      cipher.AEAD
	verifier  *ecdsa.PublicKey
	client    *downstream.Manager
	model     Model
	ctx       context.Context
	cancel    context.CancelFunc
}

func New(stateFile string) *Engine {
	return NewWithModel(stateFile, RunAgent)
}

// NewWithModel selects the reviewer at construction, never from a remote request.
func NewWithModel(stateFile string, model Model) *Engine {
	return &Engine{stateFile: stateFile, tasks: map[string]*Task{}, jobs: map[string]context.CancelFunc{}, client: downstream.New(), model: model}
}
func (e *Engine) Configure(c Config, device string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch c.ApprovalTTLMinutes {
	case 0, 10, 15, 30:
	default:
		return errors.New("审批有效期仅支持 10、15 或 30 分钟")
	}
	services := map[string]downstream.Service{}
	for _, s := range c.Services {
		if _, exists := services[s.ID]; exists {
			return denied
		}
		services[s.ID] = s
		if err := downstream.Validate(s); err != nil {
			return err
		}
	}
	ps := map[string]bool{}
	c.Projects = slices.Clone(c.Projects)
	var roots []string
	for i := range c.Projects {
		p := &c.Projects[i]
		if p.Enabled {
			root := strings.ToLower(p.Root) + "/"
			for _, other := range roots {
				if strings.HasPrefix(root, other) || strings.HasPrefix(other, root) {
					return errors.New("不允许重复或嵌套授权项目")
				}
			}
			roots = append(roots, root)
		}
		if ps[p.ID] {
			return denied
		}
		ps[p.ID] = true
		if err := p.validate(); err != nil {
			return fmt.Errorf("项目 %s 授权无效或目录无法访问", p.ID)
		}
		if p.Enabled {
			if err := p.pinDirectories(); err != nil {
				return denied
			}
		}
		if !slices.Contains([]string{"", "auto", "A", "B", "C"}, p.DefaultMode) {
			return denied
		}
		for _, id := range p.Services {
			service, ok := services[id]
			if !ok || !downstream.InProject(service, p.ID) {
				return fmt.Errorf("项目关联服务未登记或属于其他项目")
			}
			if p.Enabled && p.toolsOnly() && (len(service.Rules) == 0 || (service.Kind != "memory" && !strings.HasPrefix(id, "wechat-quick-") && id != downstream.QuickSCMID)) {
				return errors.New("不开放文件时仅可启用已绑定的只读快捷工具")
			}
		}
	}
	var pub *ecdsa.PublicKey
	if c.PadApprovalKey != "" {
		der, _ := base64.StdEncoding.DecodeString(c.PadApprovalKey)
		k, err := x509.ParsePKIXPublicKey(der)
		var ok bool
		if pub, ok = k.(*ecdsa.PublicKey); err != nil || !ok || pub.Curve != elliptic.P256() {
			return errors.New("平板确认公钥格式错误")
		}
	}
	// The epoch is persisted only as a fingerprint. Exclude credential material.
	sc := c
	sc.Services = slices.Clone(c.Services)
	sc.StateKey = ""
	sc.Agent.APIKey = ""
	for i := range sc.Services {
		sc.Services[i].Token = ""
	}
	raw, _ := json.Marshal(sc)
	epoch := digest(append(raw, device...))
	var cipherState cipher.AEAD
	stored := map[string]*Task{}
	if c.StateKey != "" && e.stateFile != "" {
		key, err := base64.StdEncoding.DecodeString(c.StateKey)
		if err != nil || len(key) != 32 || !filepath.IsAbs(e.stateFile) {
			return errors.New("无效的状态密钥或路径")
		}
		block, _ := aes.NewCipher(key)
		clear(key)
		cipherState, _ = cipher.NewGCMWithRandomNonce(block)
		buf, err := os.ReadFile(e.stateFile)
		if err == nil {
			plain, err := cipherState.Open(nil, nil, buf, []byte("YTB1"))
			if err != nil || json.Unmarshal(plain, &stored) != nil || stored == nil {
				return errors.New("任务记录认证失败，未覆盖原文件")
			}
		} else if !os.IsNotExist(err) {
			return errors.New("无法读取任务记录")
		}
	} else if e.epoch != "" {
		stored = e.tasks
	}
	if len(e.jobs) > 0 {
		return errors.New("有正在运行的任务，请先停止或等待结束")
	}
	if e.cancel != nil {
		e.cancel()
	}
	e.ResetDownstream()
	e.ctx, e.cancel = context.WithCancel(context.Background())
	e.aead = cipherState
	e.config = c
	e.verifier = pub
	e.epoch = epoch
	e.tasks = stored
	for id, t := range stored {
		if t.Kind == "analysis" {
			delete(stored, id)
			continue
		}
		if t.Status == "running" {
			t.Status = "uncertain"
			t.Error = "上次执行中断，需核实，禁止重试"
		}
		if t.Status == "approved" || t.Status == "reviewing" {
			t.Status = "pending"
			t.Nonce = ""
			t.Deadline = 0
		}
		if t.Scope != epoch && !terminal(t.Status) {
			t.Status = "conflict"
			t.Error = "授权范围变化，请重新提案"
		}
	}
	return e.save()
}
func (e *Engine) save() error {
	if e.aead == nil {
		return nil
	}
	stored := map[string]*Task{}
	for k, v := range e.tasks {
		if v.Kind != "analysis" {
			stored[k] = v
		}
	}
	b, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	buf := e.aead.Seal(nil, nil, b, []byte("YTB1"))
	dir := filepath.Dir(e.stateFile)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return errors.New("无法建立专用目录")
	}
	tmp, err := os.CreateTemp(dir, ".state-")
	if err != nil {
		return errors.New("无法持久化提案")
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(buf)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err != nil || closeErr != nil || os.Rename(tmp.Name(), e.stateFile) != nil {
		return errors.New("提案持久化失败")
	}
	if f, err := os.Open(dir); err == nil {
		_ = f.Sync()
		f.Close()
	}
	return nil
}
func (e *Engine) project(id string) (Project, error) {
	for _, p := range e.config.Projects {
		if p.Enabled && p.ID == id {
			return p, nil
		}
	}
	return Project{}, denied
}
func (e *Engine) Service(id string) (downstream.Service, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lookup(id)
}

// UpdateServiceToken rotates only the applied quick SCM bearer. In-flight
// calls keep their service snapshot and the same authorization epoch.
func (e *Engine) UpdateServiceToken(id, url, token string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.epoch == "" || id != downstream.QuickSCMID || url == "" || token == "" {
		return denied
	}
	for i, s := range e.config.Services {
		if s.ID != id {
			continue
		}
		if s.Kind != "http" || s.Profile != "scm" || s.URL != url || s.CAPEM != "" {
			return denied
		}
		s.Token = token
		if err := downstream.Validate(s); err != nil {
			return err
		}
		// Configure may share the backing array with the management host.
		e.config.Services = slices.Clone(e.config.Services)
		e.config.Services[i].Token = token
		return nil
	}
	return denied
}

func (e *Engine) lookup(id string) (downstream.Service, error) {
	for _, s := range e.config.Services {
		if s.ID == id {
			return s, nil
		}
	}
	return downstream.Service{}, denied
}
func (e *Engine) service(p Project, id string) (downstream.Service, error) {
	if !slices.Contains(p.Services, id) {
		return downstream.Service{}, denied
	}
	return e.lookup(id)
}
func (e *Engine) Active() int      { e.mu.Lock(); defer e.mu.Unlock(); return len(e.jobs) }
func (e *Engine) ResetDownstream() { e.client.Reset() }
func (e *Engine) DownstreamMetrics() map[string]downstream.ServiceMetric {
	return e.client.Metrics()
}
func (e *Engine) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cancel != nil {
		e.cancel()
	}
	e.ResetDownstream()
}
func (e *Engine) tasksFor(project string, local bool) []Task {
	list := []Task{}
	for _, t := range e.tasks {
		if project != "" && t.Project != project {
			continue
		}
		if !local && t.Scope != e.epoch {
			continue
		}
		list = append(list, t.copy())
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Created > list[j].Created })
	return list
}
func (e *Engine) task(r Request, local bool) (*Task, error) {
	t := e.tasks[r.ID]
	if t == nil || (!local && (t.Scope != e.epoch || t.Project != r.Project)) {
		return nil, denied
	}
	return t, nil
}
func terminal(state string) bool {
	return slices.Contains([]string{"rejected", "cancelled", "completed", "conflict", "uncertain", "failed"}, state)
}
func (e *Engine) signedPayload(t *Task) string {
	return fmt.Sprintf("YTB1|%s|%d|%s|%s|%s|%s|%d|%s|%s|%s", t.ID, t.Version, t.Project, t.Scope, digest([]byte(t.Diff)), digest([]byte(t.Review)), t.Deadline, t.Nonce, digest([]byte(t.Content)), digest([]byte(t.Base)))
}
func (e *Engine) verified(t *Task, sig string) bool {
	if e.verifier == nil {
		return false
	}
	der, err := base64.StdEncoding.DecodeString(sig)
	h := sha256.Sum256([]byte(e.signedPayload(t)))
	return err == nil && ecdsa.VerifyASN1(e.verifier, h[:], der)
}
func (e *Engine) prune() {
	for id, t := range e.tasks {
		created, _ := time.Parse(time.RFC3339Nano, t.Created)
		if e.jobs[id] != nil || t.Status == "uncertain" {
			continue
		}
		if t.Kind == "analysis" && time.Since(created) > 2*time.Hour || time.Since(created) > 30*24*time.Hour {
			delete(e.tasks, id)
		}
	}
}
