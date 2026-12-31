package downstream

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"sync"
	"time"
)

const maxMessage = 2 << 20

var (
	errProtocol = errors.New("MCP 回复无效、通信中断或超过限制")
	errRemote   = errors.New("MCP 工具未成功完成，请核实下游结果")
	errUnsafe   = errors.New("MCP 工具定义变化或存在未批准的副作用")
	secretField = regexp.MustCompile("(?i)(^|[^a-z])(access_token|refresh_token|confirmation_token|client_secret|api_key|private_key|authorization|password)([^a-z]|$)")
)

type Tool struct {
	Name         string         `json:"name"`
	Description  string         `json:"description"`
	InputSchema  map[string]any `json:"inputSchema"`
	ReadOnlyHint *bool          `json:"readOnlyHint,omitempty"`
	Digest       string         `json:"digest"`
	destructive  *bool
}

// Manager serializes each service independently. Only WeChat stdio can
// retain a session, behind its shared gate and the short idle deadline.
type Manager struct {
	gates sync.Map

	// Process startup and cleanup must not block other services. Where both
	// locks are needed (snapshot/reset), always acquire poolMu first.
	metricsMu  sync.Mutex
	generation uint64
	metrics    map[string]ServiceMetric
	poolMu     sync.Mutex
	wechat     *wechatSlot
	wechatTTL  time.Duration
}

func New() *Manager { return &Manager{} }

type ServiceMetric struct {
	LastLatencyMs int64  `json:"lastLatencyMs"`
	LastStatus    string `json:"lastStatus"`
	PoolWarm      bool   `json:"poolWarm"`
}

// Metrics returns only service-level timing and state. No arguments, errors
// or response fields are retained. Derive warmth at snapshot time so expiry,
// eviction and child exit are reflected even without a subsequent call.
func (m *Manager) Metrics() map[string]ServiceMetric {
	m.poolMu.Lock()
	defer m.poolMu.Unlock()
	m.metricsMu.Lock()
	defer m.metricsMu.Unlock()
	out := make(map[string]ServiceMetric, len(m.metrics))
	maps.Copy(out, m.metrics)
	if slot := m.wechat; slot != nil && slot.idle() {
		if row, ok := out[slot.id]; ok {
			row.PoolWarm = true
			out[slot.id] = row
		}
	}
	return out
}

func (m *Manager) epoch() uint64 {
	m.metricsMu.Lock()
	defer m.metricsMu.Unlock()
	return m.generation
}

func (m *Manager) record(id string, generation uint64, started time.Time, err *error) {
	if !eligibleServiceID(id) {
		return
	}
	row := ServiceMetric{LastLatencyMs: time.Since(started).Milliseconds(), LastStatus: "ok"}
	if *err != nil {
		row.LastStatus = "error"
	}
	m.metricsMu.Lock()
	defer m.metricsMu.Unlock()
	if generation != m.generation {
		return
	}
	if m.metrics == nil {
		m.metrics = make(map[string]ServiceMetric)
	}
	m.metrics[id] = row
}

// Reset closes the WeChat slot and discards past metrics. Queued MCP calls
// from the old policy cannot reopen the slot or publish a late metric.
func (m *Manager) Reset() {
	m.poolMu.Lock()
	defer m.poolMu.Unlock()
	m.metricsMu.Lock()
	m.generation++
	m.metrics = nil
	m.metricsMu.Unlock()
	m.closeWechatLocked()
}

type request struct {
	Version string `json:"jsonrpc"`
	ID      int    `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type transport interface {
	do(context.Context, request) (json.RawMessage, error)
	close()
	protocol(string)
}

type session struct {
	transport
	next int
}

func (c *session) request(ctx context.Context, method string, params any, target any) error {
	id := 0
	if target != nil {
		c.next++
		id = c.next
	}
	raw, e := c.do(ctx, request{"2.0", id, method, params})
	if e != nil || target == nil {
		return e
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(target) != nil {
		return errProtocol
	}
	return nil
}

// No callbacks into the model or local filesystem. Only informational
// notifications can precede the matching response.
func response(data []byte, id int) (json.RawMessage, error) {
	var m struct {
		Version       string `json:"jsonrpc"`
		ID            *int
		Method        string
		Result, Error json.RawMessage
	}
	if json.Unmarshal(data, &m) != nil || m.Version != "2.0" {
		return nil, errProtocol
	}
	if m.ID == nil && strings.HasPrefix(m.Method, "notifications/") {
		return nil, nil
	}
	if m.ID == nil || *m.ID != id || m.Method != "" {
		return nil, errProtocol
	}
	if len(m.Error) != 0 {
		return nil, errRemote
	}
	if len(m.Result) == 0 || m.Result[0] != '{' {
		return nil, errProtocol
	}
	return m.Result, nil
}

func (c *session) initialize(ctx context.Context) error {
	var init struct {
		ProtocolVersion string
		Capabilities    struct{ Tools *struct{} }
	}
	if e := c.request(ctx, "initialize", map[string]any{"protocolVersion": "2025-11-25", "capabilities": struct{}{}, "clientInfo": map[string]string{"name": "Yingtian Bridge", "version": "1.0"}}, &init); e != nil {
		return e
	}
	switch init.ProtocolVersion {
	case "2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05":
	default:
		return errProtocol
	}
	if init.Capabilities.Tools == nil {
		return errProtocol
	}
	c.protocol(init.ProtocolVersion)
	return c.request(ctx, "notifications/initialized", nil, nil)
}

func (c *session) tools(ctx context.Context) ([]Tool, error) {
	if c.next == 0 {
		if e := c.initialize(ctx); e != nil {
			return nil, e
		}
	}
	list := []Tool{}
	seen := map[string]bool{}
	cursor := ""
	total := 0
	for range 16 {
		var out struct {
			Tools      []json.RawMessage
			NextCursor string
		}
		params := map[string]string{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		if e := c.request(ctx, "tools/list", params, &out); e != nil {
			return nil, e
		}
		if out.Tools == nil || len(list)+len(out.Tools) > 512 {
			return nil, errProtocol
		}
		for _, raw := range out.Tools {
			total += len(raw)
			if total > maxMessage {
				return nil, errProtocol
			}
			var entry struct {
				Name, Description string
				InputSchema       map[string]any
				Annotations       struct{ ReadOnlyHint, DestructiveHint *bool }
			}
			if json.Unmarshal(raw, &entry) != nil || !validName.MatchString(entry.Name) || seen[entry.Name] || entry.InputSchema == nil || entry.InputSchema["type"] != "object" {
				return nil, errProtocol
			}
			seen[entry.Name] = true
			var definition map[string]any
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			if decoder.Decode(&definition) != nil {
				return nil, errProtocol
			}
			canonical, _ := json.Marshal(definition)
			list = append(list, Tool{entry.Name, entry.Description, entry.InputSchema, entry.Annotations.ReadOnlyHint, fmt.Sprintf("%x", sha256.Sum256(canonical)), entry.Annotations.DestructiveHint})
		}
		if out.NextCursor == "" {
			return list, nil
		}
		if cursor == out.NextCursor || len(out.NextCursor) > 4096 {
			return nil, errProtocol
		}
		cursor = out.NextCursor
	}
	return nil, errProtocol
}

func (m *Manager) run(ctx context.Context, s Service, fn func(context.Context, *session, []Tool) (any, error)) (value any, err error) {
	generation := m.epoch()
	defer m.record(s.ID, generation, time.Now(), &err)
	if e := Validate(s); e != nil {
		return nil, e
	}
	if s.Kind == "memory" {
		return nil, errDenied
	}
	if s.profile() == "scm" && s.Token == "" {
		return nil, errCredentials
	}
	ctx, cancel := limit(ctx, s)
	defer cancel()
	wechat := s.profile() == "wechat"
	key := s.ID
	if wechat {
		key = "wechat:single"
	}
	gate, _ := m.gates.LoadOrStore(key, make(chan struct{}, 1))
	lock := gate.(chan struct{})
	select {
	case lock <- struct{}{}:
		defer func() { <-lock }()
	case <-ctx.Done():
	}
	if generation != m.epoch() {
		return nil, context.Canceled
	}
	if e := ctx.Err(); e != nil {
		if wechat {
			m.discardIdleWechat(s.ID, generation)
		}
		return nil, e
	}
	if s.ID == QuickSCMID {
		if e := checkQuickSCMSource(s); e != nil {
			return nil, e
		}
	}
	var c *session
	var slot *wechatSlot
	if wechat {
		slot, err = m.checkoutWechat(ctx, s, generation, openStdio)
		if err != nil {
			return nil, err
		}
		c = slot.session
		defer func() {
			if e := m.releaseWechat(ctx, slot, err == nil && value != nil); e != nil && err == nil {
				value, err = nil, e
			}
		}()
	} else {
		var t transport
		if s.Kind == "http" {
			t, err = openHTTP(s)
		} else {
			t, err = openStdio(s, wechatEnv{})
		}
		if err != nil {
			return nil, err
		}
		defer t.close()
		c = &session{transport: t}
	}
	if wire, ok := c.transport.(*stdioWire); ok {
		// Detach the call's cancellation before releasing a healthy slot.
		stop := context.AfterFunc(ctx, wire.terminate)
		defer stop()
	}
	tools, e := c.tools(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if e != nil {
		return nil, e
	}
	if slot != nil && !slot.checkTools(tools) {
		return nil, errUnsafe
	}
	result, e := fn(ctx, c, tools)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if e != nil {
		return nil, e
	}
	// Don't return a reflected bearer or credential-bearing response.
	b, e := json.Marshal(result)
	if e != nil || len(b) > maxMessage || (s.Token != "" && strings.Contains(string(b), s.Token)) {
		return nil, errProtocol
	}
	return result, nil
}

// Tools probes a service for the Mac administrator only. Discovery is separate;
// remote callers must receive only their authorized subset.
func (m *Manager) Tools(ctx context.Context, s Service) (any, error) {
	return m.run(ctx, s, func(_ context.Context, _ *session, tools []Tool) (any, error) { return tools, nil })
}

// Call does not grant write authority. The caller must already have obtained a
// valid, single-use approval for the bound call in write mode.
func (m *Manager) Call(ctx context.Context, s Service, tool string, args map[string]any, mode string) (value any, err error) {
	rule, bound, e := bind(s, tool, args, mode)
	if e != nil || s.Kind == "memory" {
		defer m.record(s.ID, m.epoch(), time.Now(), &err)
	}
	if e != nil {
		return nil, e
	}
	if s.Kind == "memory" {
		return m.memoryRead(ctx, s, bound)
	}
	return m.run(ctx, s, func(ctx context.Context, c *session, tools []Tool) (any, error) {
		for _, t := range tools {
			if t.Name != tool {
				continue
			}
			if rule.Digest != "" && rule.Digest != t.Digest {
				return nil, errUnsafe
			}
			if mode == "read" && ((t.ReadOnlyHint != nil && !*t.ReadOnlyHint) || (t.destructive != nil && *t.destructive)) {
				return nil, errUnsafe
			}
			var result struct {
				IsError    bool                          `json:"isError"`
				Content    []struct{ Type, Text string } `json:"content"`
				Structured map[string]any                `json:"structuredContent"`
			}
			if e := c.request(ctx, "tools/call", map[string]any{"name": tool, "arguments": bound}, &result); e != nil {
				return nil, e
			}
			if result.IsError {
				return nil, errRemote
			}
			if strings.HasPrefix(s.ID, "wechat-quick-") {
				return quickWechatReply(s, tool, bound, result.Structured)
			}
			// Only return text and structured data; never relay _meta, UI rendering
			// instructions, executable resources or embedded binary objects.
			out := map[string]any{}
			if len(result.Structured) > 0 {
				out["structuredContent"] = result.Structured
			}
			var content []map[string]string
			for _, item := range result.Content {
				if item.Type == "text" && strings.TrimSpace(item.Text) != "" {
					content = append(content, map[string]string{"type": "text", "text": item.Text})
				}
			}
			if content != nil {
				out["content"] = content
			}
			if len(out) == 0 {
				return nil, errProtocol
			}
			b, _ := json.Marshal(out)
			if secretField.Match(b) {
				return nil, errUnsafe
			}
			return out, nil
		}
		return nil, errDenied
	})
}
