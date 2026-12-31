package downstream

import (
	"context"
	"maps"
	"strings"
	"time"
)

// Both the sandbox command and the pool key use the same verified paths.
type wechatEnv struct {
	audit string
	quick []string
}

func prepareWechat(s Service) (env wechatEnv, err error) {
	if strings.HasPrefix(s.ID, "wechat-quick-") {
		env.quick, err = quickWechatEnvironment(s)
		if err != nil {
			return env, err
		}
	}
	env.audit, err = wechatAudit()
	return env, err
}

type wechatKey struct {
	source, audit string
	argc          int // distinguish no args from one empty arg
}

type wechatSlot struct {
	id      string
	key     wechatKey
	wire    *stdioWire
	session *session
	digests map[string]string
	timer   *time.Timer
	expires time.Time
}

func (slot *wechatSlot) idle() bool {
	return slot.timer != nil && time.Now().Before(slot.expires) && slot.wire.alive()
}

// The service gate protects session state. Check the complete live directory
// against this session's first listing, in addition to Call's approved pin.
func (slot *wechatSlot) checkTools(tools []Tool) bool {
	current := make(map[string]string, len(tools))
	for _, t := range tools {
		current[t.Name] = t.Digest
	}
	if slot.digests == nil {
		slot.digests = current
		return true
	}
	return maps.Equal(current, slot.digests)
}

// Caller holds m.poolMu. Finish killing and reaping the whole group before
// another process can acquire the slot, even on key change or Reset.
func (m *Manager) closeWechatLocked() {
	if slot := m.wechat; slot != nil {
		if slot.timer != nil {
			slot.timer.Stop()
		}
		slot.wire.close()
		m.wechat = nil
	}
}

// A cancelled waiter must never interrupt the current owner's request.
func (m *Manager) discardIdleWechat(id string, generation uint64) {
	m.poolMu.Lock()
	defer m.poolMu.Unlock()
	if slot := m.wechat; m.epoch() == generation && slot != nil && slot.id == id && slot.timer != nil {
		m.closeWechatLocked()
	}
}

// All WeChat calls share one gate. Check files before borrowing, without
// holding the manager mutex during source hashing or any MCP exchange.
func (m *Manager) checkoutWechat(ctx context.Context, s Service, generation uint64, open func(Service, wechatEnv) (*stdioWire, error)) (*wechatSlot, error) {
	env, err := prepareWechat(s)
	m.poolMu.Lock()
	defer m.poolMu.Unlock()
	if m.epoch() != generation {
		return nil, context.Canceled
	}
	if err != nil || ctx.Err() != nil {
		m.closeWechatLocked()
		if err != nil {
			return nil, err
		}
		return nil, ctx.Err()
	}
	key := wechatKey{
		source: s.ID + "\x00" + s.SourceDigest + "\x00" + s.Command + "\x00" + strings.Join(s.Args, "\x00"),
		audit:  env.audit, argc: len(s.Args),
	}
	if slot := m.wechat; slot != nil && slot.key == key && slot.idle() {
		slot.timer.Stop()
		slot.timer = nil
		return slot, nil
	}

	m.closeWechatLocked()
	wire, err := open(s, env)
	if err != nil {
		return nil, err
	}
	m.wechat = &wechatSlot{id: s.ID, key: key, wire: wire, session: &session{transport: wire}}
	return m.wechat, nil
}

func (m *Manager) releaseWechat(ctx context.Context, slot *wechatSlot, success bool) error {
	m.poolMu.Lock()
	defer m.poolMu.Unlock()
	if slot != m.wechat {
		return context.Canceled // Reset already closed the in-flight session.
	}
	if !success || ctx.Err() != nil || !slot.wire.alive() {
		m.closeWechatLocked()
		if err := ctx.Err(); err != nil {
			return err
		}
		return errProtocol
	}
	ttl := m.wechatTTL
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	slot.expires = time.Now().Add(ttl)
	var timer *time.Timer
	timer = time.AfterFunc(ttl, func() {
		m.poolMu.Lock()
		defer m.poolMu.Unlock()
		// A stopped callback may already be waiting on the mutex. Only
		// the current idle period may close this session.
		if m.wechat == slot && slot.timer == timer {
			m.closeWechatLocked()
		}
	})
	slot.timer = timer
	return nil
}
