package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTLSChainSNIAndAtomicRotation(t *testing.T) {
	const host = "node.invalid"
	now := time.Now()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "fixture CA"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(365 * 24 * time.Hour), BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	ca, err = x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	issue := func(serial int64) *tls.Certificate {
		leafPub, leafKey, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			t.Fatal(e)
		}
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(serial), DNSNames: []string{host}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(90 * 24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		b, e := x509.CreateCertificate(rand.Reader, tmpl, ca, leafPub, key)
		if e != nil {
			t.Fatal(e)
		}
		return &tls.Certificate{Certificate: [][]byte{b}, PrivateKey: leafKey}
	}
	first, second := issue(2), issue(3)
	var served atomic.Pointer[tls.Certificate]
	served.Store(first)
	s := httptest.NewUnstartedServer(http.NotFoundHandler())
	s.TLS = &tls.Config{GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		if hello.ServerName != host {
			return nil, fmt.Errorf("unexpected SNI %q", hello.ServerName)
		}
		return served.Load(), nil
	}}
	s.StartTLS()
	defer s.Close()
	w := watchdog{}
	w.sni = host
	w.tlsAddr = s.Listener.Addr().String()
	w.timeout = 3 * time.Second
	w.cert = filepath.Join(t.TempDir(), "fullchain.pem")
	rotate := func(c *tls.Certificate) {
		b := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Certificate[0]})
		b = append(b, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw})...)
		if err := os.WriteFile(w.cert+".new", b, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(w.cert+".new", w.cert); err != nil {
			t.Fatal(err)
		}
	}
	rotate(first)
	if got := w.tlsCheckWithRoots(t.Context(), x509.NewCertPool()); got.level != bad || got.key == "hostname" {
		t.Fatalf("untrusted CA: %+v", got)
	}
	check := func(level string, leaf *tls.Certificate) {
		got := w.tlsCheckWithRoots(t.Context(), roots)
		fp := fmt.Sprintf("SHA256=%x", sha256.Sum256(leaf.Certificate[0]))
		if got.level != level || !strings.Contains(got.detail, fp) {
			t.Fatalf("expected %s %s, got %+v", level, fp, got)
		}
	}
	check(ok, first)
	rotate(second)
	check(warn, first)
	served.Store(second)
	check(ok, second)
}

func TestTLSMilestones(t *testing.T) {
	w := watchdog{records: map[string]*record{}}
	w.days = []int{30, 14, 7, 3, 1}
	w.failures = 2
	w.recoveries = 2
	expiry := time.Now().Add(-time.Hour)
	cert := &x509.Certificate{NotAfter: expiry}
	for _, d := range []int{31, 30, 14, 7, 3, 1, 0} {
		now := expiry.Add(-time.Duration(d) * 24 * time.Hour)
		level, key := warn, strconv.Itoa(d)
		switch d {
		case 31:
			level, key = ok, ""
		case 0:
			level, key = bad, "expired"
		}
		for i := range 4 {
			at := now.Add(time.Duration(i) * time.Second)
			v := w.certificate(cert, at)
			if v.level != level || v.key != key {
				t.Fatalf("day %d: %+v", d, v)
			}
			msg := w.observe("TLS", v, at)
			if (msg != "") != (i == 1 && level != ok) {
				t.Fatalf("day %d poll %d: %s", d, i, msg)
			}
		}
	}
}
