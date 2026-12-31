package tunnel

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/tuntest"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
)

func keys(t *testing.T) (string, string) {
	t.Helper()
	k, p, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	p2, err := PublicKey(k)
	if err != nil || p2 != p {
		t.Fatal("key mismatch")
	}
	return k, p
}

func TestConfig(t *testing.T) {
	a, ap := keys(t)
	_, bp := keys(t)
	c := Config{Address: "10.66.0.2/24", ClientIP: "10.66.0.3", Endpoint: "relay.invalid:51820", PrivateKey: a, PeerPublicKey: bp}
	cfg, err := normalize(c)
	if err != nil || cfg.port != 8443 || cfg.keepalive != 25 || cfg.mtu != 1380 || cfg.local.String() != "10.66.0.2" {
		t.Fatal("unexpected defaults", err)
	}
	for _, f := range []func(*Config){
		func(c *Config) { c.ClientIP = "0.0.0.0/0" },
		func(c *Config) { c.ClientIP = "10.66.0.0/24" },
		func(c *Config) { c.Address = "127.0.0.1" },
		func(c *Config) { c.Address = "::ffff:10.66.0.1" },
		func(c *Config) { c.ClientIP = "10.66.0.2" },
		func(c *Config) { c.ClientIP = "fd00::3" },
		func(c *Config) { c.Endpoint = "0.0.0.0:0" },
		func(c *Config) { c.Endpoint = "relay.invalid\npublic_key=:20" },
		func(c *Config) { c.Endpoint = ":51820" },
		func(c *Config) { c.Endpoint = "https://example.invalid:443" },
		func(c *Config) { c.PrivateKey = "bad" },
		func(c *Config) { c.PeerPublicKey = ap },
		func(c *Config) { c.PeerPublicKey = base64.StdEncoding.EncodeToString(make([]byte, 32)) },
		func(c *Config) {
			c.PeerPublicKey = base64.StdEncoding.EncodeToString(append([]byte{1}, make([]byte, 31)...))
		},
		func(c *Config) { c.PresharedKey = "bad" },
		func(c *Config) { c.Port = -1 },
		func(c *Config) { c.MTU = 100 },
		func(c *Config) { c.Keepalive = 65536 },
	} {
		bad := c
		f(&bad)
		if err := Validate(bad); err == nil || strings.Contains(err.Error(), a) {
			t.Fatal("bad config accepted or secret in error")
		}
	}
	c.Address = "fd77::2/64"
	c.ClientIP = "fd77::3/128"
	c.Endpoint = "[::1]:51820"
	if err := Validate(c); err != nil {
		t.Fatal(err)
	}
}

func hexKey(t *testing.T, s string) string {
	t.Helper()
	b, err := decodeKey(s)
	if err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b[:])
}

// A real, ephemeral third WG peer on localhost, routing authenticated packets
// between two exact host routes. No OS forwarding or host TUN device.
type relay struct {
	endpoint  string
	public    string
	packets   atomic.Int32
	plaintext atomic.Bool
}

func newRelay(t *testing.T, peers map[string][2]string) *relay {
	t.Helper()
	k, p := keys(t)
	ch := tuntest.NewChannelTUN()
	wg := device.NewDevice(ch.TUN(), conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	t.Cleanup(wg.Close)
	cfg := "private_key=" + hexKey(t, k) + "\n"
	for ip, info := range peers {
		cfg += fmt.Sprintf("public_key=%s\npreshared_key=%s\nallowed_ip=%s/32\n", hexKey(t, info[0]), hexKey(t, info[1]), ip)
	}
	if err := wg.IpcSet(cfg); err != nil {
		t.Fatal("bad test fixture")
	}
	if err := wg.Up(); err != nil {
		t.Fatal(err)
	}
	r := &relay{public: p}
	dump, err := wg.IpcGet()
	if err != nil {
		t.Fatal("test hub not up")
	}
	for _, line := range strings.Split(dump, "\n") {
		if port, ok := strings.CutPrefix(line, "listen_port="); ok && port != "0" {
			r.endpoint = "127.0.0.1:" + port
		}
	}
	if r.endpoint == "" {
		t.Fatal("test hub did not bind")
	}
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go func() {
		for {
			select {
			case <-done:
				return
			case pkt := <-ch.Inbound:
				r.packets.Add(1)
				if bytes.Contains(pkt, []byte("tools/list")) {
					r.plaintext.Store(true)
				}
				select {
				case <-done:
					return
				case ch.Outbound <- pkt:
				}
			}
		}
	}()
	return r
}

func openTest(t *testing.T, c Config) *Tunnel {
	t.Helper()
	tun, err := Open(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tun.Close() })
	deadline := time.Now().Add(6 * time.Second)
	for tun.Stats()["handshakeFresh"] != true {
		if time.Now().After(deadline) {
			t.Fatal("no handshake")
		}
		time.Sleep(10 * time.Millisecond)
	}
	out, _ := json.Marshal(tun.Stats())
	for _, secret := range []string{c.PrivateKey, c.PeerPublicKey, c.PresharedKey} {
		if bytes.Contains(out, []byte(secret)) || bytes.Contains(out, []byte(hexKey(t, secret))) {
			t.Fatal("secret in stats")
		}
	}
	return tun
}

func identity(t *testing.T, name string, usage x509.ExtKeyUsage) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{name}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Minute), ExtKeyUsage: []x509.ExtKeyUsage{usage}, KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, c, c, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	crt, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(crt)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: crt}, pool
}

func TestLocalRelayMTLS(t *testing.T) {
	const macIP = "10.77.8.2"
	const padIP = "10.77.8.3"
	const otherIP = "10.77.8.4"
	macKey, macPub := keys(t)
	padKey, padPub := keys(t)
	otherKey, otherPub := keys(t)
	macPSK, _ := keys(t)
	padPSK, _ := keys(t)
	otherPSK, _ := keys(t)
	hub := newRelay(t, map[string][2]string{macIP: {macPub, macPSK}, padIP: {padPub, padPSK}, otherIP: {otherPub, otherPSK}})
	c := Config{Address: macIP, ClientIP: padIP, PrivateKey: macKey, PresharedKey: macPSK, PeerPublicKey: hub.public, Endpoint: hub.endpoint}
	mac := openTest(t, c)
	c.Address = padIP
	c.ClientIP = macIP
	c.PrivateKey = padKey
	c.PresharedKey = padPSK
	pad := openTest(t, c)
	listener, err := mac.Listen()
	if err != nil {
		t.Fatal(err)
	}
	if listener.Addr().String() != macIP+":8443" {
		t.Fatal("unexpected virtual listener")
	}
	if _, err := mac.Listen(); err == nil {
		t.Fatal("listener reused")
	}
	serverCert, serverRoots := identity(t, "bridge.test", x509.ExtKeyUsageServerAuth)
	clientCert, clientRoots := identity(t, "pad.test", x509.ExtKeyUsageClientAuth)
	srv := &http.Server{TLSConfig: &tls.Config{Certificates: []tls.Certificate{serverCert}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: clientRoots, MinVersion: tls.VersionTLS13}, ErrorLog: log.New(io.Discard, "", 0),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.TLS == nil || len(r.TLS.VerifiedChains) != 1 || !strings.HasPrefix(r.RemoteAddr, padIP+":") {
				w.WriteHeader(403)
				return
			}
			body, _ := io.ReadAll(r.Body)
			w.Write(body)
		})}
	done := make(chan error, 1)
	go func() { done <- srv.ServeTLS(listener, "", "") }()
	t.Cleanup(func() { srv.Close() })
	client := func(cert bool) *http.Client {
		tlsCfg := &tls.Config{RootCAs: serverRoots, MinVersion: tls.VersionTLS13}
		if cert {
			tlsCfg.Certificates = []tls.Certificate{clientCert}
		}
		tr := &http.Transport{TLSClientConfig: tlsCfg, DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return pad.stack.DialContextTCPAddrPort(ctx, mac.local)
		}}
		// Allow SYN retransmission immediately after socket rebinding, including
		// under the race detector. Still fail on transport/echo mismatch.
		return &http.Client{Timeout: 12 * time.Second, Transport: tr}
	}
	request := func(ok bool) {
		t.Helper()
		msg := "{\"method\":\"tools/list\",\"padding\":" + strconv.Quote(strings.Repeat("x", 8000)) + "}"
		res, err := client(ok).Post("https://bridge.test/mcp", "application/json", strings.NewReader(msg))
		if !ok {
			if err == nil {
				res.Body.Close()
				t.Fatal("missing certificate accepted")
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		buf, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != 200 || string(buf) != msg {
			t.Fatal("bad TLS echo", res.StatusCode, err)
		}
	}
	request(true)
	request(false)
	mac.reconnect(context.Background(), 1)
	request(true)
	if hub.packets.Load() == 0 || hub.plaintext.Load() {
		t.Fatal("relay did not route opaque application traffic")
	}
	// A second authorized peer of the hub is still excluded by the Mac /32.
	c.Address = otherIP
	c.PrivateKey = otherKey
	c.PresharedKey = otherPSK
	other := openTest(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()
	if conn, err := other.stack.DialContextTCPAddrPort(ctx, mac.local); err == nil {
		conn.Close()
		t.Fatal("non-tablet WG host connected")
	}
	if mac.Stats()["rxBytes"].(uint64) == 0 || mac.Stats()["txBytes"].(uint64) == 0 {
		t.Fatal("empty counters")
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		t.Fatal(err)
	}
	if err := mac.Close(); err != nil {
		t.Fatal(err)
	}
	if err := mac.Close(); err != nil {
		t.Fatal(err)
	}
	if mac.Stats()["running"] != false {
		t.Fatal("tunnel still up")
	}
	if _, err := mac.Listen(); !errors.Is(err, net.ErrClosed) {
		t.Fatal("reopened closed listener")
	}
}

// Only the simulated tablet needs a dialer. The production app only listens.
func (n *privateNetwork) DialContextTCPAddrPort(ctx context.Context, a netip.AddrPort) (net.Conn, error) {
	return gonet.DialContextTCP(ctx, n.ip, fullAddress(a), n.proto)
}
