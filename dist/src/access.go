package main

import (
	"context"
	"crypto/tls"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"sync/atomic"
)

// Only log canonical, application-defined names. A client can put secrets
// anywhere in a request, including the path, method and challenge token.
func requestLabels(r *http.Request) (string, string) {
	method := r.Method
	switch method {
	case "GET", "POST", "HEAD", "PUT", "DELETE", "PATCH", "CONNECT", "OPTIONS", "TRACE":
	default:
		method = "other"
	}
	switch r.URL.Path {
	case "/v1/status", "/v1/check", "*":
		return method, r.URL.Path
	}
	if challengePath.MatchString(r.URL.Path) {
		return method, "/.well-known/acme-challenge/:token"
	}
	return method, "unknown"
}

type connectionKey struct{}
type accessConnection struct {
	id      uint64
	ip      string
	handled atomic.Bool
}

type accessResponse struct {
	http.ResponseWriter
	code    int
	outcome string
}

func (w *accessResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *accessResponse) WriteHeader(code int) {
	if w.code == 0 {
		w.code = code
	}
	w.ResponseWriter.WriteHeader(code)
}
func (w *accessResponse) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	if err != nil {
		w.outcome = "write_failed"
	}
	return n, err
}

// Only pass fixed outcome labels, never raw errors or request values.
func setOutcome(w http.ResponseWriter, outcome string) {
	if a, ok := w.(*accessResponse); ok {
		a.outcome = outcome
	}
}

// net/http diagnostics can include untrusted text. Keep the raw message
// out of the journal; connection failures are reported separately.
type serverErrorLog struct {
	logger   *log.Logger
	listener string
}

func (l serverErrorLog) Write(p []byte) (int, error) {
	l.logger.Printf("listener=%s HTTP server error (details suppressed)", l.listener)
	return len(p), nil
}

func (j journalLog) logConnections(s *http.Server, listener string) {
	if j.level != logDebug {
		return
	}
	s.ErrorLog = log.New(serverErrorLog{j.err, listener}, "", 0)
	var serial atomic.Uint64
	var connections sync.Map
	s.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
		ip := "-"
		if addr, err := netip.ParseAddrPort(c.RemoteAddr().String()); err == nil {
			ip = addr.Addr().Unmap().WithZone("").String()
		}
		entry := &accessConnection{id: serial.Add(1), ip: ip}
		connections.Store(c, entry)
		j.debug.Printf("listener=%s connection=%d source_ip=%s method=- endpoint=- status=- outcome=accepted", listener, entry.id, ip)
		return context.WithValue(ctx, connectionKey{}, entry)
	}
	s.ConnState = func(c net.Conn, state http.ConnState) {
		if state != http.StateClosed && state != http.StateHijacked {
			return
		}
		value, ok := connections.LoadAndDelete(c)
		if !ok {
			return
		}
		entry := value.(*accessConnection)
		if entry.handled.Load() {
			return
		}
		outcome := "closed_before_request"
		if tc, ok := c.(*tls.Conn); ok && !tc.ConnectionState().HandshakeComplete {
			outcome = "tls_handshake_failed"
		}
		j.debug.Printf("listener=%s connection=%d source_ip=%s method=- endpoint=- status=- outcome=%s", listener, entry.id, entry.ip, outcome)
	}
	handler := s.Handler
	s.DisableGeneralOptionsHandler = true
	s.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entry := r.Context().Value(connectionKey{}).(*accessConnection)
		entry.handled.Store(true)
		method, path := requestLabels(r)
		response := &accessResponse{ResponseWriter: w, outcome: "aborted"}
		defer func() {
			j.debug.Printf("listener=%s connection=%d source_ip=%s method=%s endpoint=%s status=%d outcome=%s", listener, entry.id, entry.ip, method, path, response.code, response.outcome)
		}()
		// Preserve net/http's server-wide OPTIONS response while logging it.
		if r.Method == "OPTIONS" && r.RequestURI == "*" {
			w.Header().Set("Content-Length", "0")
			if r.ContentLength != 0 {
				io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, 4096))
			}
			response.outcome = "options"
			response.WriteHeader(http.StatusOK)
			return
		}
		handler.ServeHTTP(response, r)
	})
}
