package transport

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"net"
	"strings"
	"time"
)

type Identity struct {
	CA         string `json:"ca"`
	ServerCert string `json:"serverCert"`
	ServerKey  string `json:"serverKey"`
	ClientCert string `json:"clientCert"`
	ClientKey  string `json:"clientKey"`
}

func addr(s string) net.IP { return net.ParseIP(strings.Split(s, "/")[0]) }
func Pair(address string) (Identity, error) {
	var out Identity
	ip := addr(address)
	if ip == nil || !ip.IsPrivate() {
		return out, errors.New("使用连接器在 WG 内的私网地址")
	}
	now := time.Now()
	issue := func(name string) *x509.Certificate {
		// Leave SerialNumber unset for x509's random RFC 5280 serial.
		return &x509.Certificate{Subject: pkix.Name{CommonName: name}, NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(1, 0, 0), BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature}
	}
	encode := func(kind string, b []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: b}))
	}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return out, err
	}
	ca := issue("Yingtian private device issuer")
	ca.IsCA = true
	ca.KeyUsage |= x509.KeyUsageCertSign
	ca.MaxPathLenZero = true
	b, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		return out, err
	}
	// CreateCertificate adds the issuer's SubjectKeyId to the DER, not the
	// template. Use the issued CA so both leaves inherit its AuthorityKeyId.
	ca, err = x509.ParseCertificate(b)
	if err != nil {
		return out, err
	}
	out.CA = encode("CERTIFICATE", b)
	leaf := func(server bool) (string, string, error) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return "", "", err
		}
		tpl := issue("Pad")
		tpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		if server {
			tpl.Subject.CommonName = "Yingtian Bridge"
			tpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
			tpl.IPAddresses = []net.IP{ip}
		}
		crt, err := x509.CreateCertificate(rand.Reader, tpl, ca, &key.PublicKey, caKey)
		if err != nil {
			return "", "", err
		}
		pk, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return "", "", err
		}
		return encode("CERTIFICATE", crt), encode("PRIVATE KEY", pk), nil
	}
	if out.ServerCert, out.ServerKey, err = leaf(true); err != nil {
		return Identity{}, err
	}
	out.ClientCert, out.ClientKey, err = leaf(false)
	return out, err
}
func (i Identity) TLS(address string) (*tls.Config, error) {
	roots := x509.NewCertPool()
	invalid := errors.New("证书未配对、已过期或隧道地址不匹配")
	if !roots.AppendCertsFromPEM([]byte(i.CA)) {
		return nil, invalid
	}
	cert, err := tls.X509KeyPair([]byte(i.ServerCert), []byte(i.ServerKey))
	if err != nil {
		return nil, invalid
	}
	if _, err = cert.Leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: addr(address).String()}); err != nil {
		return nil, invalid
	}
	data, _ := pem.Decode([]byte(i.ClientCert))
	if data == nil {
		return nil, invalid
	}
	pin, err := x509.ParseCertificate(data.Bytes)
	if err != nil {
		return nil, invalid
	}
	if _, err = pin.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		return nil, invalid
	}
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots, SessionTicketsDisabled: true, NextProtos: []string{"http/1.1"}, VerifyConnection: func(s tls.ConnectionState) error {
		if len(s.PeerCertificates) == 0 || !pin.Equal(s.PeerCertificates[0]) {
			return invalid
		}
		return nil
	}}, nil
}
