package transport

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPairIssuerIdentifiers(t *testing.T) {
	id, err := Pair(sampleAddress)
	if err != nil {
		t.Fatal(err)
	}
	parse := func(role, encoded string) *x509.Certificate {
		t.Helper()
		block, _ := pem.Decode([]byte(encoded))
		if block == nil {
			t.Fatalf("%s: missing certificate", role)
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		if cert.SerialNumber.Sign() <= 0 || cert.SerialNumber.BitLen() > 159 {
			t.Errorf("%s: invalid serial length or sign", role)
		}
		return cert
	}
	ca := parse("issuer", id.CA)
	if len(ca.SubjectKeyId) == 0 {
		t.Fatal("issuer has no subject key identifier")
	}
	for role, encoded := range map[string]string{"server": id.ServerCert, "client": id.ClientCert} {
		leaf := parse(role, encoded)
		if !bytes.Equal(leaf.AuthorityKeyId, ca.SubjectKeyId) {
			t.Errorf("%s: missing or mismatched authority key identifier", role)
		}
	}
}

// Exercise Python's strict chain verifier against the actual mTLS handler.
// Only the dial address is loopback. The SAN must match the test tunnel IP.
func TestPairPythonStrictMTLS(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("Python 3 is required for the strict mTLS integration")
	}
	f := newFixture(t)
	addr := f.server.Listener.Addr().(*net.TCPAddr)
	if addr.IP.String() != "127.0.0.1" {
		t.Fatal("loopback required")
	}
	home := t.TempDir()
	client := filepath.Join(home, "client.pem")
	if err := os.WriteFile(client, []byte(f.identity.ClientCert+f.identity.ClientKey), 0600); err != nil {
		t.Fatal(err)
	}
	const check = `
import http.client, socket, ssl, sys
host, port = sys.argv[1:]
ctx = ssl.create_default_context(cadata=sys.stdin.read())
ctx.verify_flags |= ssl.VERIFY_X509_STRICT
ctx.minimum_version = ssl.TLSVersion.TLSv1_3
ctx.load_cert_chain("client.pem")
with socket.create_connection(("127.0.0.1", int(port)), timeout=5) as sock:
    with ctx.wrap_socket(sock, server_hostname=host) as tls:
        tls.sendall(b"GET /mcp HTTP/1.1\r\nHost: test\r\nConnection: close\r\n\r\n")
        res = http.client.HTTPResponse(tls)
        res.begin()
        if res.status != 405:
            raise SystemExit("did not reach the authenticated MCP handler")
`
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-I", "-B", "-c", check, sampleAddress, strconv.Itoa(addr.Port))
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home}
	cmd.Stdin = strings.NewReader(f.identity.CA)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Python strict mTLS: %v: %s", err, out)
	}
}
