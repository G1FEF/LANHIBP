package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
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
	m := mirror{dir: dir, started: time.Now().Add(-time.Hour)}
	if e := m.restore(); e != nil {
		t.Fatal(e)
	}
	a, err := rules([]string{"10.2.0.0/25", "2001:db8::/65", "127.0.0.1", "::1"})
	if err != nil || !a.allowedPeer("[::ffff:10.2.0.127]:1").IsValid() || a.allowedPeer("10.2.0.128:1").IsValid() || !a.allowedPeer("[2001:db8::1]:42").IsValid() || a.allowedPeer("[2001:db8:0:0:8000::]:42").IsValid() || acl(nil).allowedPeer("127.0.0.1:2").IsValid() {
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
	post("[2001:db8::1]:44321", k, 200, "true")
	hit := m.snapshot()
	if hit.LastLookupAt == nil || hit.LastPositiveMatchAt == nil || !hit.LastLookupAt.Equal(*hit.LastPositiveMatchAt) {
		t.Fatal(hit)
	}
	post("[::ffff:10.2.0.127]:54321", strings.Repeat("0", 34)+"ffffff", 200, "false")
	miss := m.snapshot()
	if miss.LastLookupAt == nil || miss.LastLookupAt.Before(*hit.LastLookupAt) {
		t.Fatal(miss)
	}
	post("[::1]:1", k+"a", 400, "invalid")
	post("[::1]:1", strings.Repeat("G", 40), 400, "invalid")
	post("[::1]:1", strings.Repeat("F", 40), 503, "range_unavailable")
	b := f.encode()
	b[len(b)-1] ^= 1
	if e := save(file(dir, 0), b); e != nil {
		t.Fatal(e)
	}
	post("[::1]:1", k, 503, "range_unavailable")
	for range 2 {
		req := httptest.NewRequest("GET", "/v1/status", nil)
		req.RemoteAddr = "[::1]:1"
		w := httptest.NewRecorder()
		m.handler(a).ServeHTTP(w, req)
		var obj map[string]any
		if json.Unmarshal(w.Body.Bytes(), &obj) != nil || obj["total_lookups"] != 2.0 || obj["positive_matches"] != 1.0 || obj["positive_match_percentage"] != 50.0 || obj["uptime_seconds"] == nil || obj["uptime_seconds"].(float64) < 3600 {
			t.Fatal(w.Body.String())
		}
		if _, present := obj["log_level"]; present {
			t.Fatal("HTTP status exposed log_level")
		}
		if obj["lookups_per_second_60s"] != 2.0/60 || obj["peak_lookups_per_second"] == nil || obj["peak_lookups_per_second"].(float64) < 1 {
			t.Fatal(w.Body.String())
		}
		if obj["last_lookup_ip"] != "10.2.0.127" || obj["last_positive_match_ip"] != "2001:db8::1" {
			t.Fatal(w.Body.String())
		}
		if obj["last_lookup_at"] != miss.LastLookupAt.Format(time.RFC3339Nano) || obj["last_positive_match_at"] != hit.LastPositiveMatchAt.Format(time.RFC3339Nano) {
			t.Fatal(w.Body.String())
		}
		peakAt, _ := obj["peak_lookups_per_second_at"].(string)
		if at, err := time.Parse(time.RFC3339Nano, peakAt); err != nil || at.Before(m.started) || at.After(time.Now()) || !strings.HasSuffix(peakAt, "Z") {
			t.Fatal(w.Body.String())
		}
		rate, ok := obj["average_lookups_per_second"].(float64)
		seconds := obj["uptime_seconds"].(float64)
		if !ok || rate > 2/seconds || rate < 2/(seconds+1) {
			t.Fatal(w.Body.String())
		}
	}
}

func TestConcurrentLookupCounters(t *testing.T) {
	m := mirror{dir: t.TempDir(), started: time.Now().Add(-time.Hour)}
	if err := m.checkpoint(progress{Completed: time.Now()}); err != nil {
		t.Fatal(err)
	}
	f, err := build(sample(0, 10), "")
	if err != nil {
		t.Fatal(err)
	}
	if err = m.publish(f); err != nil {
		t.Fatal(err)
	}
	a, _ := rules([]string{"127.0.0.1"})
	handler := m.handler(a)
	var wg sync.WaitGroup
	for i := range 100 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := httptest.NewRequest("POST", "/v1/check", strings.NewReader(fmt.Sprintf("%040x", i%4*10)))
			r.Header.Set("Content-Type", "text/plain")
			r.RemoteAddr = "127.0.0.1:1234"
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != 200 {
				t.Errorf("status %d", w.Code)
			}
		}()
	}
	wg.Wait()
	if err = m.checkpoint(progress{Completed: time.Now()}); err != nil {
		t.Fatal(err)
	}
	got := m.snapshot()
	if got.Lookups != 100 || got.Matches != 25 || got.RecentRate != 100.0/60 {
		t.Fatal(got)
	}
	var out strings.Builder
	if err = got.print(&out); err != nil || !strings.Contains(out.String(), "Lookups/s (last 60s): 1.6667") || !strings.Contains(out.String(), "Lookups since start:  100") || !strings.Contains(out.String(), "Positive matches:     25 (25.00%)") {
		t.Fatal(out.String(), err)
	}
	restarted := mirror{dir: m.dir}
	if err = restarted.restore(); err != nil {
		t.Fatal(err)
	}
	if got = restarted.snapshot(); got.Lookups != 0 || got.Matches != 0 || got.MatchPercent != 0 || got.LookupsPerSecond != 0 || got.RecentRate != 0 || got.PeakRate != 0 || got.PeakAt != nil || got.LastLookupAt != nil || got.LastPositiveMatchAt != nil || got.LastLookupIP != nil || got.LastPositiveMatchIP != nil {
		t.Fatal(got)
	}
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
