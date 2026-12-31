// Package tunnel serves a single in-process TCP endpoint inside WireGuard.
// It does not install a VPN profile, expose a host TCP listener, or forward IP.
package tunnel

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// Config is the only trusted input to Open. PrivateKey and PresharedKey are
// secrets. Inject them from the key store, never persist or log this struct.
type Config struct {
	Address       string `json:"address"`
	PrivateKey    string `json:"privateKey,omitempty"`
	PeerPublicKey string `json:"peerPublicKey"`
	PresharedKey  string `json:"presharedKey,omitempty"`
	Endpoint      string `json:"endpoint"`
	ClientIP      string `json:"clientIP"`
	MTU           int    `json:"mtu"`
	Keepalive     int    `json:"keepalive"`
	Port          int    `json:"port"`
}

// GenerateKey generates a standard base64 WireGuard key pair.
func GenerateKey() (private, public string, err error) {
	var b [32]byte
	rand.Read(b[:])
	// Same X25519 clamping as wg genkey.
	b[0] &= 248
	b[31] &= 127
	b[31] |= 64
	private = base64.StdEncoding.EncodeToString(b[:])
	clear(b[:])
	public, err = PublicKey(private)
	return
}

func decodeKey(s string) ([32]byte, error) {
	var b [32]byte
	if len(s) != 44 || !strings.HasSuffix(s, "=") {
		return b, errors.New("expected a base64 WireGuard key")
	}
	n, err := base64.StdEncoding.Strict().Decode(b[:], []byte(s))
	if err != nil || n != 32 || b == [32]byte{} {
		return [32]byte{}, errors.New("invalid WireGuard key")
	}
	return b, nil
}

func PublicKey(private string) (string, error) {
	b, err := decodeKey(private)
	if err != nil {
		return "", err
	}
	p, err := ecdh.X25519().NewPrivateKey(b[:])
	clear(b[:])
	if err != nil {
		return "", errors.New("invalid WireGuard private key")
	}
	return base64.StdEncoding.EncodeToString(p.PublicKey().Bytes()), nil
}

type endpoint struct {
	host string
	port uint16
}

func parseEndpoint(s string) (endpoint, error) {
	host, port, err := net.SplitHostPort(s)
	n, perr := strconv.ParseUint(port, 10, 16)
	if err != nil || perr != nil || n == 0 || len(host) == 0 || len(host) > 253 ||
		strings.ContainsAny(host, "%/\\ \t\r\n\x00") {
		return endpoint{}, errors.New("expected WireGuard endpoint host:port")
	}
	return endpoint{host, uint16(n)}, nil
}

func (e endpoint) resolve(parent context.Context, attempt int) (netip.AddrPort, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", e.host)
	if err == nil && len(ips) > 0 {
		for i := range ips {
			ip := ips[(attempt+i)%len(ips)].Unmap()
			// Loopback permits isolated local fixtures. Reject unusable endpoints.
			if (ip.IsGlobalUnicast() || ip.IsLoopback()) && ip.Zone() == "" {
				return netip.AddrPortFrom(ip, e.port), nil
			}
		}
	}
	return netip.AddrPort{}, errors.New("cannot resolve a unicast WireGuard endpoint")
}

// The Mac's address may be copied from an existing Address=host/prefix.
// A subnet is never installed. The tablet must always be one exact host.
func innerIP(s string, client bool) (netip.Addr, error) {
	addr, err := netip.ParseAddr(s)
	if err != nil {
		p, parseErr := netip.ParsePrefix(s)
		if parseErr != nil || (client && !p.IsSingleIP()) {
			return netip.Addr{}, errors.New("expected a WireGuard host address")
		}
		addr = p.Addr()
	}
	if !addr.IsGlobalUnicast() || addr.Zone() != "" || addr.Is4In6() {
		return netip.Addr{}, errors.New("expected an unscoped unicast WireGuard address")
	}
	return addr, nil
}

type settings struct {
	local, client      netip.Addr
	relay              endpoint
	private, peer, psk [32]byte
	port               uint16
	mtu, keepalive     int
}

func normalize(c Config) (settings, error) {
	var cfg settings
	var err error
	if cfg.local, err = innerIP(c.Address, false); err != nil {
		return settings{}, err
	}
	if cfg.client, err = innerIP(c.ClientIP, true); err != nil || cfg.local.BitLen() != cfg.client.BitLen() || cfg.local == cfg.client {
		return settings{}, errors.New("clientIP must be a distinct WireGuard host of the same address family")
	}
	if cfg.relay, err = parseEndpoint(c.Endpoint); err != nil {
		return settings{}, err
	}
	if c.Port == 0 {
		c.Port = 8443
	}
	if c.MTU == 0 {
		c.MTU = 1380
	}
	if c.Keepalive == 0 {
		c.Keepalive = 25
	}
	if c.Port < 1 || c.Port > 65535 || c.MTU < 576 || c.MTU > 9000 || (cfg.local.Is6() && c.MTU < 1280) || c.Keepalive < 1 || c.Keepalive > 65535 {
		return settings{}, errors.New("invalid service port, WireGuard MTU, or keepalive")
	}
	cfg.port, cfg.mtu, cfg.keepalive = uint16(c.Port), c.MTU, c.Keepalive
	if cfg.private, err = decodeKey(c.PrivateKey); err != nil {
		return settings{}, errors.New("invalid WireGuard private key")
	}
	if cfg.peer, err = decodeKey(c.PeerPublicKey); err != nil {
		return settings{}, errors.New("invalid WireGuard relay public key")
	}
	if c.PresharedKey != "" {
		if cfg.psk, err = decodeKey(c.PresharedKey); err != nil {
			return settings{}, errors.New("invalid WireGuard preshared key")
		}
	}
	priv, err := ecdh.X25519().NewPrivateKey(cfg.private[:])
	if err != nil {
		return settings{}, errors.New("invalid WireGuard private key")
	}
	pub, err := ecdh.X25519().NewPublicKey(cfg.peer[:])
	if err != nil || priv.PublicKey().Equal(pub) {
		return settings{}, errors.New("invalid or self-referential WireGuard relay public key")
	}
	shared, err := priv.ECDH(pub)
	clear(shared)
	if err != nil {
		return settings{}, errors.New("invalid low-order WireGuard relay public key")
	}
	return cfg, nil
}

// Validate checks configuration without allocating a tunnel, resolving DNS,
// or sending any traffic.
func Validate(c Config) error {
	_, err := normalize(c)
	return err
}
