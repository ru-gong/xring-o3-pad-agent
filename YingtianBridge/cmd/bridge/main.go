// Command bridge is a private child process. The parent's pipes are the only
// management channel; there is no HTTP admin API and no host-network fallback.
package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"sync"
	"time"
	"yingtian/bridge/internal/core"
	"yingtian/bridge/internal/downstream"
	"yingtian/bridge/internal/transport"
	"yingtian/bridge/internal/tunnel"
)

type obj = map[string]any
type config struct {
	core.Config
	Network  tunnel.Config      `json:"network"`
	Identity transport.Identity `json:"identity"`
}
type cmd struct {
	ID   string          `json:"id"`
	Op   string          `json:"op"`
	Args json.RawMessage `json:"args"`
}
type host struct {
	sync.Mutex
	cfg         config
	ready       bool
	oauth       sync.Mutex
	cancelProbe context.CancelFunc
	generation  uint64
	e           *core.Engine
	wg          *tunnel.Tunnel
	srv         *http.Server
	admin       *downstream.Manager
	adminCtx    context.Context
	cancelAdmin context.CancelFunc
	grants      map[string]*downstream.Authorization
}

func newHost(path string) *host {
	ctx, cancel := context.WithCancel(context.Background())
	return &host{e: core.New(path), admin: downstream.New(), adminCtx: ctx, cancelAdmin: cancel, grants: map[string]*downstream.Authorization{}}
}
func (h *host) stop() {
	// Include probes still resolving a service or reading its registration
	// before Manager.run. They must not warm a slot after this reset.
	h.cancelAdmin()
	if h.cancelProbe != nil {
		h.cancelProbe()
	}
	if h.srv != nil {
		_ = h.srv.Close()
		h.srv = nil
	}
	if h.wg != nil {
		_ = h.wg.Close()
		h.wg = nil
	}
	h.admin.Reset()
	h.e.ResetDownstream()
	h.adminCtx, h.cancelAdmin = context.WithCancel(context.Background())
}

// Run outside the management lock so emergency stop and policy changes can
// cancel the request. Never accept a caller-supplied prompt, key or endpoint.
func (h *host) testAgent(probe func(context.Context, core.AgentConfig) error) error {
	h.Lock()
	if !h.ready || h.cancelProbe != nil {
		h.Unlock()
		return errors.New("策略尚未应用或正在自检")
	}
	cfg := h.cfg.Agent
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	h.cancelProbe = cancel
	h.Unlock()

	err := probe(ctx, cfg)
	h.Lock()
	defer h.Unlock()
	h.cancelProbe = nil
	if ctx.Err() == context.Canceled {
		return errors.New("独立 Agent 自检已取消")
	}
	if ctx.Err() == context.DeadlineExceeded {
		return errors.New("独立 Agent 自检超时")
	}
	return err
}

func (h *host) start() error {
	if !h.ready || h.wg != nil {
		return errors.New("未就绪或已启动")
	}
	cfg, err := h.cfg.Identity.TLS(h.cfg.Network.Address)
	if err != nil {
		return err
	}
	wg, err := tunnel.Open(h.cfg.Network)
	if err != nil {
		return err
	}
	listener, err := wg.Listen()
	if err != nil {
		wg.Close()
		return err
	}
	server := transport.Server(h.e)
	h.wg = wg
	h.srv = server
	go func() {
		_ = server.Serve(tls.NewListener(listener, cfg))
		h.Lock()
		defer h.Unlock()
		if h.srv == server {
			h.stop()
		}
	}()
	return nil
}
func (h *host) control(q cmd) (any, error) {
	var args struct {
		core.Request
		Address string
		Root    string `json:"root"`
		downstream.OAuthConfig
		CallbackURL, RefreshToken string
	}
	if q.Op != "configure" && len(q.Args) > 0 && json.Unmarshal(q.Args, &args) != nil {
		return nil, errors.New("控制请求无效")
	}
	// Reject stale local operations after a failed reconfiguration as well.
	var adminCtx context.Context
	switch q.Op {
	case "configure", "generate", "discover", "project_services", "pair", "status", "stop", "start", "scm_token_update":
	default:
		h.Lock()
		ready := h.ready
		adminCtx = h.adminCtx
		h.Unlock()
		if !ready {
			return nil, errors.New("请先应用有效配置")
		}
	}
	ok := obj{"ok": true}
	switch q.Op {
	case "test_agent":
		var params obj
		if len(q.Args) != 0 && (json.Unmarshal(q.Args, &params) != nil || params == nil || len(params) != 0) {
			return nil, errors.New("自检不接受参数")
		}
		if err := h.testAgent(core.ProbeResponses); err != nil {
			return nil, err
		}
		return ok, nil
	case "generate":
		priv, pub, err := tunnel.GenerateKey()
		if err != nil {
			return nil, err
		}
		return obj{"privateKey": priv, "publicKey": pub}, nil
	case "pair":
		return transport.Pair(args.Address)
	case "discover":
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		return downstream.Discover(home), nil
	case "memory_roles", "memory_preset", "wechat_choices", "wechat_preset", "scm_preset", "scm_rules":
		return h.quick(adminCtx, q)
	case "project_services":
		// Local import preview only. A Finder selection can precede configure.
		return downstream.DiscoverProject(args.Root), nil
	case "task_heads":
		data, err := h.e.Call(context.Background(), "tasks", args.Request, true)
		if err != nil {
			return nil, err
		}
		rows := data.([]core.Task)
		for i := range rows {
			t := &rows[i]
			t.Content = ""
			t.Diff = ""
			t.Messages = []core.Message{}
			t.Receipt = ""
			t.Error = ""
			t.Review = ""
			t.Nonce = ""
		}
		return rows, nil
	case "tools":
		s, err := h.e.Service(args.Service)
		if err != nil {
			return nil, err
		}
		return h.admin.Tools(adminCtx, s)
	case "status", "configure", "start", "stop", "scm_token_update":
		h.Lock()
		defer h.Unlock()
		switch q.Op {
		case "scm_token_update":
			if err := h.updateSCMTokenLocked(q.Args); err != nil {
				return nil, err
			}
			return ok, nil
		case "status":
			var public string
			if h.cfg.Network.PrivateKey != "" {
				public, _ = tunnel.PublicKey(h.cfg.Network.PrivateKey)
			}
			stats := obj{}
			if h.wg != nil {
				stats = h.wg.Stats()
			}
			services := make(map[string]downstream.ServiceMetric)
			maps.Copy(services, h.admin.Metrics())
			// Prefer actual project calls over admin probes for the same service.
			maps.Copy(services, h.e.DownstreamMetrics())
			return obj{
				"running": h.srv != nil, "stats": stats, "active": h.e.Active(),
				"deviceName": h.cfg.DeviceName, "publicKey": public, "projects": len(h.cfg.Projects),
				"metrics": obj{"services": services},
			}, nil
		case "configure":
			h.stop()
			h.generation++
			h.ready = false
			h.cfg = config{}
			h.grants = map[string]*downstream.Authorization{}
			var c config
			if len(q.Args) == 0 || q.Args[0] != '{' || json.Unmarshal(q.Args, &c) != nil {
				return nil, errors.New("配置格式无效")
			}
			c.Identity.ClientKey = ""
			if c.Identity.ServerCert != "" {
				if _, err := c.Identity.TLS(c.Network.Address); err != nil {
					return nil, err
				}
			}
			if err := h.e.Configure(c.Config, c.Identity.ClientCert); err != nil {
				return nil, err
			}
			h.cfg = c
			h.cfg.Services = snapshotQuickSCM(c.Services)
			h.ready = true
			h.grants = map[string]*downstream.Authorization{}
			return ok, nil
		case "start":
			return ok, h.start()
		case "stop":
			h.stop()
			return ok, nil
		}
	case "oauth_begin", "oauth_complete", "oauth_refresh", "scm_begin", "scm_complete", "scm_refresh":
		if !h.oauth.TryLock() {
			return nil, errors.New("授权任务进行中")
		}
		defer h.oauth.Unlock()
		h.Lock()
		generation := h.generation
		ready := h.ready
		h.Unlock()
		if !ready {
			return nil, errors.New("请先应用服务配置")
		}
		var s downstream.Service
		var err error
		isQuick := q.Op == "scm_begin" || q.Op == "scm_complete" || q.Op == "scm_refresh"
		if isQuick {
			s, err = quickEndpoint(q.Args)
		} else {
			s, err = h.e.Service(args.Service)
		}
		if err != nil || s.Kind != "http" || s.Profile != "scm" {
			return nil, errors.New("仅允许已登记的 SCM 独立授权")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		c := args.OAuthConfig
		c.Endpoint = s.URL
		c.CAPEM = s.CAPEM
		if c.Scope != "" && c.Scope != "read" {
			return nil, errors.New("仅允许 SCM 只读授权")
		}
		grantKey := s.ID
		if isQuick {
			grantKey = "quick:" + s.URL
		}
		if q.Op == "oauth_begin" || q.Op == "scm_begin" {
			auth, err := downstream.BeginOAuth(ctx, c)
			if err != nil {
				return nil, err
			}
			h.Lock()
			if h.generation != generation {
				h.Unlock()
				return nil, errors.New("配置已经变化，请重新授权")
			}
			h.grants[grantKey] = auth
			h.Unlock()
			return auth, nil
		}
		if q.Op == "oauth_complete" || q.Op == "scm_complete" {
			h.Lock()
			auth := h.grants[grantKey]
			delete(h.grants, grantKey)
			h.Unlock()
			if auth == nil {
				return nil, errors.New("请重新开始 OAuth 授权")
			}
			return auth.Complete(ctx, args.CallbackURL)
		}
		return downstream.Refresh(ctx, c, args.RefreshToken)
	}
	return h.e.Call(context.Background(), q.Op, args.Request, true)
}
func main() {
	h := newHost(os.Getenv("YT_BRIDGE_STATE"))
	defer h.e.Close()
	defer func() { h.Lock(); defer h.Unlock(); h.stop() }()
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 65536), 8<<20)
	enc := json.NewEncoder(os.Stdout)
	var mu sync.Mutex
	handle := func(q cmd) {
		result, err := h.control(q)
		response := obj{"id": q.ID}
		if err != nil {
			response["error"] = err.Error()
		} else {
			response["result"] = result
		}
		mu.Lock()
		defer mu.Unlock()
		_ = enc.Encode(response)
	}
	for in.Scan() {
		var q cmd
		if json.Unmarshal(in.Bytes(), &q) != nil || q.ID == "" {
			mu.Lock()
			_ = enc.Encode(obj{"id": "", "error": "无效管理请求"})
			mu.Unlock()
			continue
		}
		switch q.Op {
		case "tools", "test_agent", "oauth_begin", "oauth_complete", "oauth_refresh",
			"scm_begin", "scm_complete", "scm_refresh", "scm_rules", "wechat_choices", "wechat_preset", "memory_roles", "memory_preset":
			go handle(q)
		default:
			handle(q)
		}
	}
}
