package tunnel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
)

// Tunnel owns the only open UDP sockets and a private userspace IP stack.
// Its virtual TCP listener should always serve mutually authenticated TLS.
type Tunnel struct {
	dev            *device.Device
	stack          *privateNetwork
	local          netip.AddrPort
	client         netip.Addr
	mtu, keepalive int
	relay          endpoint
	peer           device.NoisePublicKey

	mu       sync.Mutex
	listener net.Listener
	closed   bool
	cancel   context.CancelFunc
	stopped  chan struct{}
}

// Open initiates WireGuard with one hub peer. The hub serves as a router,
// preserving the tablet's tunnel IP. No broad subnet or forwarding is allowed.
func Open(c Config) (*Tunnel, error) {
	cfg, err := normalize(c)
	if err != nil {
		return nil, err
	}
	defer clear(cfg.private[:])
	defer clear(cfg.psk[:])
	addr, err := cfg.relay.resolve(context.Background(), 0)
	if err != nil {
		return nil, err
	}

	stack, err := newNetwork(cfg.local, cfg.client, cfg.mtu)
	if err != nil {
		return nil, fmt.Errorf("create private network: %w", err)
	}
	dev := device.NewDevice(stack, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	var cmd bytes.Buffer
	cmd.Grow(512)
	fmt.Fprintf(&cmd, "private_key=%x\npublic_key=%x\n", cfg.private, cfg.peer)
	if cfg.psk != [32]byte{} {
		fmt.Fprintf(&cmd, "preshared_key=%x\n", cfg.psk)
	}
	fmt.Fprintf(&cmd, "endpoint=%s\nallowed_ip=%s\npersistent_keepalive_interval=%d\n",
		addr, netip.PrefixFrom(cfg.client, cfg.client.BitLen()), cfg.keepalive)
	// Never expose WireGuard's raw configuration or parse errors to the UI.
	err = dev.IpcSetOperation(bytes.NewReader(cmd.Bytes()))
	clear(cmd.Bytes())
	if err != nil || dev.LookupPeer(cfg.peer) == nil {
		dev.Close()
		return nil, errors.New("WireGuard rejected its configuration")
	}
	if err = dev.Up(); err != nil {
		dev.Close()
		return nil, fmt.Errorf("WireGuard UDP transport unavailable: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t := &Tunnel{dev: dev, stack: stack, local: netip.AddrPortFrom(cfg.local, cfg.port),
		client: cfg.client, mtu: cfg.mtu, keepalive: cfg.keepalive, relay: cfg.relay, peer: cfg.peer,
		cancel: cancel, stopped: make(chan struct{})}
	go t.watch(ctx)
	return t, nil
}

// Listen exposes exactly one address and port on the virtual interface, never
// on the underlying Mac TCP stack. Close the tunnel to release all resources.
func (t *Tunnel) Listen() (net.Listener, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, net.ErrClosed
	}
	if t.listener != nil {
		return nil, errors.New("tunnel already listening")
	}
	l, err := t.stack.listen(t.local)
	if err != nil {
		return nil, err
	}
	t.listener = &clientListener{Listener: l, client: t.client}
	return t.listener, nil
}

type clientListener struct {
	net.Listener
	client netip.Addr
}

func (l *clientListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		remote, ok := c.RemoteAddr().(*net.TCPAddr)
		if ok && remote.AddrPort().Addr().Unmap() == l.client {
			return c, nil
		}
		_ = c.Close()
	}
}

// The UAPI dump contains private key material. Parse only whitelisted counters
// in place. Do not turn the complete dump into a string, log it, or retain it.
type counters struct {
	handshake int64
	tx, rx    uint64
}

func (v *counters) Write(buf []byte) (int, error) {
	for line := range bytes.Lines(buf) {
		name, value, ok := bytes.Cut(bytes.TrimSpace(line), []byte("="))
		if !ok {
			continue
		}
		switch string(name) {
		case "last_handshake_time_sec":
			v.handshake, _ = strconv.ParseInt(string(value), 10, 64)
		case "rx_bytes":
			v.rx, _ = strconv.ParseUint(string(value), 10, 64)
		case "tx_bytes":
			v.tx, _ = strconv.ParseUint(string(value), 10, 64)
		}
	}
	return len(buf), nil
}

func (t *Tunnel) fresh(v counters) bool {
	maxAge := max(180, 120+2*t.keepalive)
	age := time.Now().Unix() - v.handshake
	return v.handshake > 0 && age >= 0 && age < int64(maxAge)
}

// Stats reports relay handshake freshness, not tablet reachability or
// successful end-to-end authentication.
func (t *Tunnel) Stats() map[string]any {
	t.mu.Lock()
	defer t.mu.Unlock()
	var v counters
	running := !t.closed && t.dev.IpcGetOperation(&v) == nil
	return map[string]any{
		"running": running, "handshakeFresh": running && t.fresh(v), "lastHandshake": v.handshake,
		"txBytes": v.tx, "rxBytes": v.rx, "address": t.local.Addr().String(),
		"clientIP": t.client.String(), "port": int(t.local.Port()), "mtu": t.mtu, "keepalive": t.keepalive,
	}
}

// WireGuard handles authenticated roaming and regular keepalives. Resolve
// again on prolonged loss of handshakes, including after sleep/network changes.
// Rotate through DNS answers on failures without disturbing a working peer.
func (t *Tunnel) watch(ctx context.Context) {
	defer close(t.stopped)
	ticker := time.NewTicker(45 * time.Second)
	defer ticker.Stop()
	attempt := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			var v counters
			if t.dev.IpcGetOperation(&v) == nil && t.fresh(v) {
				attempt = 0
				continue
			}
			attempt++
			t.reconnect(ctx, attempt)
		}
	}
}

func (t *Tunnel) reconnect(ctx context.Context, attempt int) {
	address, err := t.relay.resolve(ctx, attempt)
	if ctx.Err() != nil {
		return
	}
	// Refresh sockets even after a failed DNS lookup. The peer retains
	// its last usable endpoint unless a new answer is available.
	if t.dev.BindUpdate() != nil {
		return
	}
	if err == nil {
		_ = t.dev.IpcSet(fmt.Sprintf("public_key=%x\nupdate_only=true\nendpoint=%s\n", t.peer, address))
	}
	if peer := t.dev.LookupPeer(t.peer); peer != nil {
		peer.SendKeepalive()
	}
}

func (t *Tunnel) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	t.closed = true
	t.cancel()
	<-t.stopped
	if t.listener != nil {
		_ = t.listener.Close()
	}
	t.dev.Close()
	return nil
}
