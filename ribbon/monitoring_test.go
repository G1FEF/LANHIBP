package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStatusMetrics(t *testing.T) {
	m := mirror{dir: t.TempDir()}
	allow, _ := rules([]string{"127.0.0.1"})
	request := func(s progress) map[string]any {
		m.status.Store(&s)
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/v1/status", nil)
		r.RemoteAddr = "127.0.0.1:1234"
		m.handler(allow).ServeHTTP(w, r)
		var out map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatal(w.Body.String())
		}
		if out["version"] != version {
			t.Fatalf("unexpected version %v", out["version"])
		}
		return out
	}
	s := progress{Next: total / 2}
	if got := request(s); got["percent_complete"] != 50.0 || got["eta_seconds"] != nil {
		t.Fatal(got)
	}
	m.sample.Store(&rates{50, 1.125})
	got := request(s)
	if got["ranges_per_second"] != 50.0 || got["download_mib_per_second"] != 1.125 || got["eta_seconds"] != 10486.0 {
		t.Fatal(got)
	}
	s.Completed = time.Now()
	s.Resume = s.Completed.Add(time.Hour)
	s.Failures = 1
	if got = request(s); got["eta_seconds"] != nil || got["ranges_per_second"] != 0.0 || got["ready"] != true {
		t.Fatal(got)
	}
	s.Failures = 0
	s.Next = 0
	if got = request(s); got["percent_complete"] != 100.0 || got["eta_seconds"] != 0.0 {
		t.Fatal(got)
	}
}

func testPair(t *testing.T, dir, host string, serial int64) {
	t.Helper()
	k, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(serial), DNSNames: []string{host}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(48 * time.Hour)}
	der, e := x509.CreateCertificate(rand.Reader, template, template, &k.PublicKey, k)
	if e != nil {
		t.Fatal(e)
	}
	priv, e := x509.MarshalPKCS8PrivateKey(k)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	for name, block := range map[string]*pem.Block{"fullchain.pem": {Type: "CERTIFICATE", Bytes: der}, "privkey.pem": {Type: "PRIVATE KEY", Bytes: priv}} {
		if e = os.WriteFile(filepath.Join(dir, name), pem.EncodeToMemory(block), 0600); e != nil {
			t.Fatal(e)
		}
	}
}

func TestManagedTLS(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	root := t.TempDir()
	o := letsEncrypt{Domain: "hibp.example.org", Email: "admin@example.org", Staging: true}
	if o.validate() == nil {
		t.Fatal("accepted without consent")
	}
	o.Agree = true
	if e := o.validate(); e != nil {
		t.Fatal(e)
	}
	c := certificates{dir: filepath.Join(root, "letsencrypt-staging"), options: o}
	dir := filepath.Join(c.dir, "live", o.Domain)
	c.issue = func(ctx context.Context, args []string) error {
		cmd := strings.Join(args, " ")
		for _, part := range []string{"--keep-until-expiring", "--webroot --webroot-path", "acme-staging-v02", "--domains hibp.example.org"} {
			if !strings.Contains(cmd, part) {
				t.Fatal(cmd)
			}
		}
		testPair(t, dir, o.Domain, 1)
		return nil
	}
	if e := c.refresh(ctx); e != nil {
		t.Fatal(e)
	}
	tc, e := setupTLS(ctx, config{ACME: &o}, root)
	if e != nil {
		t.Fatal(e)
	}
	if got, e := tc.GetCertificate(nil); e != nil || got.Leaf.SerialNumber.Int64() != 1 {
		t.Fatal("cached certificate")
	}
	c.issue = func(context.Context, []string) error { return errors.New("challenge unavailable") }
	if c.refresh(ctx) == nil {
		t.Fatal("ignored error")
	}
	testPair(t, dir, "wrong.example.org", 2)
	if c.load() == nil {
		t.Fatal("accepted wrong name")
	}
	tc = &tls.Config{GetCertificate: c.get}
	if got, _ := tc.GetCertificate(nil); got.Leaf.SerialNumber.Int64() != 1 {
		t.Fatal("lost working certificate")
	}
	testPair(t, dir, o.Domain, 3)
	if e = c.load(); e != nil {
		t.Fatal(e)
	}
	if got, _ := tc.GetCertificate(nil); got.Leaf.SerialNumber.Int64() != 3 {
		t.Fatal("reload failed")
	}
	if _, e = setupTLS(ctx, config{Cert: filepath.Join(dir, "fullchain.pem"), Key: filepath.Join(dir, "privkey.pem")}, root); e != nil {
		t.Fatal(e)
	}
}

func TestHTTP01(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".well-known", "acme-challenge")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Ab_9-"), []byte("Ab_9-.thumbprint"), 0600); err != nil {
		t.Fatal(err)
	}
	h := challengeHandler(root)
	for _, path := range []string{"/.well-known/acme-challenge/Ab_9-", "/v1/status", "/v1/check", "/", "/.well-known/acme-challenge/", "/.well-known/acme-challenge/..%2Fprivkey.pem", "/.well-known/acme-challenge/missing"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if path == "/.well-known/acme-challenge/Ab_9-" {
			if w.Code != 200 || w.Body.String() != "Ab_9-.thumbprint" {
				t.Fatal(w)
			}
		} else if w.Code != 404 {
			t.Fatal(path)
		}
	}
}
