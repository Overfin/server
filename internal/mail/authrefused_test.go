package mail

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A server refusing the username repeats it, as some do: the error's text
// keeps it out (it reaches the log, where addresses never go, rule 54);
// Detail has it, for the administrator.
func TestAuthRefusalKeepsTheUsernameOut(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	// Read once, when the system's roots are first needed: this test's.
	t.Setenv("SSL_CERT_FILE", ca)
	t.Setenv("SSL_CERT_DIR", t.TempDir())
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		w := func(s string) { c.Write([]byte(s + "\r\n")) }
		w("220 hi")
		for {
			l, err := r.ReadString('\n')
			if err != nil {
				return
			}
			switch l = strings.TrimSpace(l); {
			case strings.HasPrefix(l, "EHLO"):
				w("250-hi")
				w("250 AUTH PLAIN")
			case strings.HasPrefix(l, "AUTH"):
				w("535 5.7.8 bob@example.org: authentication failed")
			case strings.HasPrefix(l, "QUIT"):
				w("221 bye")
				return
			default:
				w("250 ok")
			}
		}
	}()
	s := &Sender{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, TLS: "tls", From: "noreply@example.org",
		Username: "bob@example.org", Password: "secret"}
	err = s.Send(context.Background(), "ann@example.org", "Hi", "Hello")
	if err == nil || strings.Contains(err.Error(), "bob") || !strings.Contains(err.Error(), "535") {
		t.Fatalf("error: %v", err)
	}
	if d := Detail(err); !strings.Contains(d, "bob@example.org") || !strings.Contains(d, "username or password") {
		t.Errorf("detail: %q", d)
	}
}
