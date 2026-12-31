package downstream

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestHTTPTransportIsolation(t *testing.T) {
	open := func() *http.Client {
		t.Helper()
		wire, err := openHTTP(Service{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(wire.close)
		return wire.(*httpWire).client
	}
	c := open()
	tr := c.Transport.(*http.Transport)
	if tr == open().Transport || tr.DisableKeepAlives || tr.IdleConnTimeout <= 0 {
		t.Fatal("expected a private, short-lived connection pool per wire")
	}
	if c.Jar != nil || tr.Proxy != nil || c.CheckRedirect == nil || c.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
		t.Fatal("cookies, proxy or redirects enabled")
	}
	if tr.TLSClientConfig == nil || tr.TLSClientConfig.MinVersion < tls.VersionTLS12 || tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("insecure TLS configuration")
	}
	if _, err := secureClient("invalid CA"); err == nil {
		t.Fatal("accepted invalid CA")
	}
}

func startKeepAliveFixture(t *testing.T, srv *httptest.Server) func(int) {
	t.Helper()
	steps := [...]string{"initialize", "notifications/initialized", "tools/list", "tools/call", "DELETE"}
	var requests, connections atomic.Int32
	closed := make(chan struct{}, 1)
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q request
		if r.Method == http.MethodDelete {
			q.Method = r.Method
		} else if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&q) != nil {
			t.Error("invalid MCP request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		n := int(requests.Add(1)) - 1
		if want := steps[n%len(steps)]; q.Method != want {
			t.Errorf("request %d = %s, want %s", n+1, q.Method, want)
		}
		w.Header().Set("Content-Type", "application/json")
		var result string
		switch q.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "fixture")
			result = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}`
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			if n >= len(steps) {
				// Some servers send a small acknowledgement that must be drained.
				fmt.Fprint(w, `{}`)
			}
			return
		case "tools/list":
			result = `{"tools":[{"name":"lookup","inputSchema":{"type":"object"}}]}`
		case "tools/call":
			result = `{"content":[{"type":"text","text":"OK"}]}`
		case "DELETE":
			w.WriteHeader(http.StatusNoContent)
			return
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":%s}`, q.ID, result)
	})
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			connections.Add(1)
		case http.StateClosed:
			select {
			case closed <- struct{}{}:
			default:
			}
		}
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return func(runs int) {
		t.Helper()
		if got, want := int(requests.Load()), runs*len(steps); got != want {
			t.Fatalf("got %d requests, want %d", got, want)
		}
		if got := int(connections.Load()); got != runs {
			t.Fatalf("got %d TLS connections after %d runs, want one per run", got, runs)
		}
		select {
		case <-closed:
		case <-time.After(2 * time.Second):
			t.Fatal("idle connection outlived run")
		}
	}
}

func TestHTTPKeepAlivePerRun(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	check := startKeepAliveFixture(t, srv)
	m := New()
	s := Service{Kind: "http", URL: srv.URL, CAPEM: caPEM(srv), Rules: []Rule{{Tool: "lookup", Mode: "read"}}}
	for i, id := range []string{"fixture", "fixture", "other"} {
		s.ID = id
		if _, err := m.Call(context.Background(), s, "lookup", nil, "read"); err != nil {
			t.Fatal(err)
		}
		check(i + 1)
	}
}

// Exercise the same TLS handshake, request sequence and cleanup without a
// TCP listener. Only dialing changes; both sides still use net/http and TLS.
type pipeListener struct {
	conns chan net.Conn
	done  <-chan struct{}
	stop  context.CancelFunc
}

func (p pipeListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 443} }
func (p pipeListener) Close() error {
	p.stop()
	return nil
}
func (p pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-p.conns:
		return c, nil
	case <-p.done:
		return nil, net.ErrClosed
	}
}
func (p pipeListener) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case p.conns <- server:
		return client, nil
	case <-ctx.Done():
	case <-p.done:
	}
	client.Close()
	server.Close()
	return nil, net.ErrClosed
}

func TestHTTPKeepAlivePipe(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	listener := pipeListener{make(chan net.Conn), ctx.Done(), cancel}
	srv := &httptest.Server{Listener: listener, Config: &http.Server{}}
	check := startKeepAliveFixture(t, srv)
	for i := range 2 {
		w, err := openHTTP(Service{Kind: "http", URL: srv.URL, CAPEM: caPEM(srv)})
		if err != nil {
			t.Fatal(err)
		}
		w.(*httpWire).client.Transport.(*http.Transport).DialContext = listener.dial
		c := &session{transport: w}
		if _, err = c.tools(ctx); err == nil {
			var result map[string]any
			err = c.request(ctx, "tools/call", map[string]any{"name": "lookup", "arguments": struct{}{}}, &result)
		}
		c.close()
		if err != nil {
			t.Fatal(err)
		}
		check(i + 1)
	}
}
