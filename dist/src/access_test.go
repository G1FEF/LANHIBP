package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type accessBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

func (b *accessBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}
func (b *accessBuffer) text() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.String()
}

func TestAccessLogging(t *testing.T) {
	var logs accessBuffer
	j := newJournal(&logs, logDebug, true)
	m := mirror{dir: t.TempDir(), started: time.Now()}
	m.status.Store(&progress{Completed: time.Now()})
	f, err := build(sample(0, 10), "")
	if err != nil {
		t.Fatal(err)
	}
	if err = m.publish(f); err != nil {
		t.Fatal(err)
	}
	a, _ := rules([]string{"127.0.0.1", "::1"})
	srv := httptest.NewUnstartedServer(m.handler(a))
	srv.EnableHTTP2 = true
	j.logConnections(srv.Config, "api")
	srv.StartTLS()
	defer srv.Close()
	hash := strings.Repeat("0", 40)
	miss := strings.Repeat("0", 34) + "ffffff"
	for _, tc := range []struct {
		method, path, body string
		code               int
		outcome            string
	}{
		{"POST", "/v1/check", hash, 200, "positive_match"},
		{"POST", "/v1/check", miss, 200, "no_match"},
		{"GET", "/v1/status", "", 200, "status"},
		{"GET", "/v1/check", "", 405, "method_not_allowed"},
		{"GET", "/v1/status?secret=" + hash, "", 400, "query_not_allowed"},
		{"POST", "/v1/check", "private-body", 400, "invalid_sha1"},
		{"GET", "/" + hash, "", 404, "not_found"},
		{hash, "/v1/check", "", 405, "method_not_allowed"},
		{"POST", "/v1/check", strings.Repeat("F", 40), 503, "range_unavailable"},
	} {
		req, err := http.NewRequest(tc.method, srv.URL+tc.path, strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "text/plain")
		req.Header.Set("X-Forwarded-For", "192.0.2.8")
		req.Header.Set("Authorization", "private-header")
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != tc.code || !strings.Contains(logs.text(), "status="+res.Status[:3]+" outcome="+tc.outcome+"\n") {
			t.Fatal(res.Status, logs.text())
		}
	}
	got := logs.text()
	if strings.Count(got, "outcome=accepted") != 1 || strings.Count(got, "connection=1 source_ip=127.0.0.1") != 10 {
		t.Fatal(got)
	}
	for _, want := range []string{"method=POST endpoint=/v1/check status=200 outcome=positive_match", "method=other endpoint=/v1/check", "endpoint=unknown status=404", "method=GET endpoint=/v1/status status=200"} {
		if !strings.Contains(got, want) {
			t.Fatal(got)
		}
	}
	for _, secret := range []string{hash, miss, "private-body", "private-header", "192.0.2.8", "secret=", strings.Repeat("F", 40)} {
		if strings.Contains(got, secret) {
			t.Fatal("sensitive value in journal")
		}
	}
	conn, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	io.WriteString(conn, "GET /"+hash+" HTTP/1.0\r\n\r\n")
	io.Copy(io.Discard, conn)
	conn.Close()
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(logs.text(), "outcome=tls_handshake_failed") && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got = logs.text(); !strings.Contains(got, "source_ip=127.0.0.1 method=- endpoint=- status=- outcome=tls_handshake_failed") || strings.Contains(got, hash) {
		t.Fatal("missing or unsafe handshake log")
	}
}

type testPeer struct{ net.Conn }

func (testPeer) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP("2001:db8::7"), Port: 1234}
}

func TestAccessRejectedAndChallenge(t *testing.T) {
	var logs bytes.Buffer
	j := newJournal(&logs, logDebug, true)
	m := mirror{}
	srv := http.Server{Handler: m.handler(nil)}
	j.logConnections(&srv, "api")
	c := &testPeer{}
	ctx := srv.ConnContext(context.Background(), c)
	req := httptest.NewRequest("GET", "/v1/status", nil).WithContext(ctx)
	req.RemoteAddr = c.RemoteAddr().String()
	srv.Handler.ServeHTTP(httptest.NewRecorder(), req)
	srv.ConnState(c, http.StateClosed)
	if !strings.Contains(logs.String(), "source_ip=2001:db8::7 method=GET endpoint=/v1/status status=403 outcome=forbidden") {
		t.Fatal(logs.String())
	}
	acme := http.Server{Handler: challengeHandler(t.TempDir())}
	j.logConnections(&acme, "http01")
	ctx = acme.ConnContext(context.Background(), c)
	req = httptest.NewRequest("GET", "/.well-known/acme-challenge/private-token", nil).WithContext(ctx)
	acme.Handler.ServeHTTP(httptest.NewRecorder(), req)
	acme.ConnState(c, http.StateClosed)
	acme.ConnContext(context.Background(), c)
	acme.ConnState(c, http.StateClosed)
	if strings.Contains(logs.String(), "private-token") || !strings.Contains(logs.String(), "endpoint=/.well-known/acme-challenge/:token status=404 outcome=not_found") || !strings.Contains(logs.String(), "outcome=closed_before_request") {
		t.Fatal(logs.String())
	}
}

func TestAccessDebugOnly(t *testing.T) {
	for _, level := range []logLevel{logNone, logError, logWarn, logInfo} {
		var buf bytes.Buffer
		j := newJournal(&buf, level, true)
		srv := http.Server{Handler: (&mirror{}).handler(nil)}
		j.logConnections(&srv, "api")
		srv.Handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/v1/status", nil))
		if srv.ConnContext != nil || srv.ConnState != nil || buf.Len() != 0 {
			t.Fatal(level, buf.String())
		}
	}
}
