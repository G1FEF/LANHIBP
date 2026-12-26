package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
)

func sample(p, n int) []key {
	keys := make([]key, n)
	for i := range keys {
		binary.BigEndian.PutUint32(keys[i][:], uint32(p)<<12)
		binary.BigEndian.PutUint64(keys[i][12:], uint64(i))
	}
	return keys
}
func TestFilter(t *testing.T) {
	dir := t.TempDir()
	for p := range 100 {
		keys := sample(p, 1800+p*10)
		f, e := build(keys, "tag")
		if e != nil {
			t.Fatal(e)
		}
		if e = save(file(dir, p), f.encode()); e != nil {
			t.Fatal(e)
		}
		g, e := load(dir, p)
		if e != nil {
			t.Fatal(e)
		}
		for _, k := range keys {
			if !g.has(k) {
				t.Fatal("false negative")
			}
		}
		for _, k := range keys {
			k[5] = 1
			if g.has(k) {
				t.Fatal("unexpected match in fixed test set")
			}
		}
	}
}
func TestAPI(t *testing.T) {
	dir := t.TempDir()
	m := mirror{dir: dir}
	if e := m.restore(); e != nil {
		t.Fatal(e)
	}
	a, err := rules([]string{"10.2.0.0/25", "2001:db8::/65", "127.0.0.1", "::1"})
	if err != nil || !a.allows("[::ffff:10.2.0.127]:1") || a.allows("10.2.0.128:1") || !a.allows("[2001:db8::1]:42") || a.allows("[2001:db8:0:0:8000::]:42") || acl(nil).allows("127.0.0.1:2") {
		t.Fatal("ACL")
	}
	if _, e := rules([]string{"::/130"}); e == nil {
		t.Fatal("accepted bad rule")
	}
	keys := sample(0, 2200)
	f, _ := build(keys, "")
	if e := save(file(dir, 0), f.encode()); e != nil {
		t.Fatal(e)
	}
	post := func(peer, body string, status int, want string) {
		r := httptest.NewRequest("POST", "/v1/check", strings.NewReader(body))
		r.Header.Set("X-Forwarded-For", "127.0.0.1")
		r.Header.Set("Content-Type", "text/plain")
		r.RemoteAddr = peer
		w := httptest.NewRecorder()
		m.handler(a).ServeHTTP(w, r)
		if w.Code != status || !strings.Contains(w.Body.String(), want) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	k := strings.Repeat("0", 40)
	post("10.1.2.3:1", k, 403, "forbidden")
	post("[::1]:1", k, 503, "initial_sync")
	if e := m.checkpoint(progress{Completed: time.Now()}); e != nil {
		t.Fatal(e)
	}
	post("[::1]:1", k, 200, "true")
	post("[::1]:1", strings.Repeat("0", 34)+"ffffff", 200, "false")
	post("[::1]:1", k+"a", 400, "invalid")
	post("[::1]:1", strings.Repeat("G", 40), 400, "invalid")
	post("[::1]:1", strings.Repeat("F", 40), 503, "range_unavailable")
	b := f.encode()
	b[len(b)-1] ^= 1
	if e := save(file(dir, 0), b); e != nil {
		t.Fatal(e)
	}
	post("[::1]:1", k, 503, "range_unavailable")
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestRefresh(t *testing.T) {
	ctx := context.Background()
	status := 200
	body := strings.Repeat("A", 35) + ":42\r\n"
	m := mirror{dir: t.TempDir(), client: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if status == 304 && r.Header.Get("If-None-Match") != "test" {
			t.Fatal("missing etag")
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Etag": {"test"}, "Retry-After": {"7200"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}}
	if _, e := m.download(ctx, 1); e != nil {
		t.Fatal(e)
	}
	status = 304
	if _, e := m.download(ctx, 1); e != nil {
		t.Fatal(e)
	}
	status = 200
	body = "malformed"
	if _, e := m.download(ctx, 1); e == nil {
		t.Fatal("accepted malformed")
	}
	status = 429
	if retry, e := m.download(ctx, 1); e == nil || time.Until(retry) < 119*time.Minute {
		t.Fatal("throttle")
	}
	if _, e := load(m.dir, 1); e != nil {
		t.Fatal(e)
	}
	if e := m.checkpoint(progress{Next: 1}); e != nil {
		t.Fatal(e)
	}
	timed, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if e := m.run(timed, config{InitialWorkers: 8, InitialRate: 50, Rate: 5, Days: 7}); e != nil {
		t.Fatal(e)
	}
	if e := m.restore(); e != nil || m.status.Load().Next != 1 || time.Until(m.status.Load().Resume) < 119*time.Minute {
		t.Fatal("restart")
	}
}

func TestLive(t *testing.T) {
	if os.Getenv("LANHIBP_LIVE") != "1" {
		t.Skip()
	}
	m := mirror{dir: t.TempDir(), client: &http.Client{Timeout: 20 * time.Second}}
	var raw, allocated, keys int
	for i := range 32 {
		p := i*32768 + 31
		if _, e := m.download(context.Background(), p); e != nil {
			t.Fatal(e)
		}
		f, e := load(m.dir, p)
		if e != nil {
			t.Fatal(e)
		}
		n := len(f.encode())
		raw += n
		allocated += (n + 4095) / 4096 * 4096
		keys += f.Count
		time.Sleep(210 * time.Millisecond)
	}
	t.Logf("%d keys, projected %.2f GiB payload %.2f GiB with 4K blocks", keys, float64(raw)/32768, float64(allocated)/32768)
}
func TestLoad(t *testing.T) {
	if os.Getenv("LANHIBP_LOAD") != "1" {
		t.Skip()
	}
	m := mirror{dir: t.TempDir()}
	m.status.Store(&progress{Completed: time.Now()})
	a, _ := rules([]string{"127.0.0.1", "::1"})
	srv := httptest.NewTLSServer(m.handler(a))
	defer srv.Close()
	c := srv.Client()
	c.Timeout = time.Second
	var inputs []string
	for i := range 256 {
		keys := sample(i, 2200)
		f, e := build(keys, "")
		if e != nil {
			t.Fatal(e)
		}
		if e = save(file(m.dir, i), f.encode()); e != nil {
			t.Fatal(e)
		}
		inputs = append(inputs, hex.EncodeToString(keys[1][:]))
	}
	var times []time.Duration
	start := time.Now()
	for i := range 1000 {
		time.Sleep(time.Until(start.Add(time.Duration(i) * 10 * time.Millisecond)))
		t0 := time.Now()
		r, e := c.Post(srv.URL+"/v1/check", "text/plain", strings.NewReader(inputs[i%256]))
		if e != nil {
			t.Fatal(e)
		}
		b, e := io.ReadAll(r.Body)
		r.Body.Close()
		if e != nil || r.StatusCode != 200 || !bytes.Contains(b, []byte("true")) {
			t.Fatal(fmt.Sprint(r.StatusCode))
		}
		times = append(times, time.Since(t0))
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	t.Logf("1000 TLS checks in %v p95 %v p99 %v", time.Since(start), times[949], times[989])
}
