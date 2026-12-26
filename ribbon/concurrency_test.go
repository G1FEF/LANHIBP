package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type simulatedRequest struct {
	path     string
	response chan *http.Response
}

func (r simulatedRequest) finish(code int, delay string) {
	h := http.Header{}
	if delay != "" {
		h.Set("Retry-After", delay)
	}
	r.response <- &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader(strings.Repeat("B", 35) + ":1"))}
}

func TestConcurrentSync(t *testing.T) {
	for _, scenario := range []string{"success", "backoff", "shutdown", "refresh", "refresh-backoff"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			refresh := strings.HasPrefix(scenario, "refresh")
			requests := make(chan simulatedRequest, 8)
			m := mirror{dir: t.TempDir(), client: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				if refresh && r.Header.Get("If-None-Match") != r.URL.Path {
					t.Errorf("missing or wrong ETag for %s", r.URL.Path)
				}
				req := simulatedRequest{r.URL.Path, make(chan *http.Response, 1)}
				requests <- req
				select {
				case resp := <-req.response:
					return resp, nil
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
			})}}
			start := progress{Next: total - 4}
			if refresh {
				start.Completed = time.Now().UTC()
				for p := start.Next; p < total; p++ {
					f, err := build(sample(p, 10), fmt.Sprintf("/range/%05X", p))
					if err != nil {
						t.Fatal(err)
					}
					if err = save(file(m.dir, p), f.encode()); err != nil {
						t.Fatal(err)
					}
				}
			}
			if e := m.checkpoint(start); e != nil {
				t.Fatal(e)
			}
			done := make(chan error, 1)
			go func() {
				done <- m.run(ctx, config{InitialWorkers: 3, InitialRate: 50, RefreshWorkers: 2, Rate: 100, Days: 7})
			}()
			defer func() {
				cancel()
				if e := <-done; e != nil {
					t.Error(e)
				}
				phase := "initial"
				if refresh {
					phase = "refresh"
				}
				state := "completed"
				if strings.HasSuffix(scenario, "backoff") {
					state = "paused"
				} else if scenario == "shutdown" {
					state = "stopped"
				}
				b, err := os.ReadFile(filepath.Join(m.dir, "progress.log"))
				if err != nil || !strings.Contains(string(b), "phase="+phase+" state="+state) {
					t.Errorf("unexpected progress log %s (%v)", b, err)
				}
			}()
			get := func(i int) simulatedRequest {
				select {
				case r := <-requests:
					if r.path != fmt.Sprintf("/range/%05X", start.Next+i) {
						t.Fatal(r.path)
					}
					return r
				case <-ctx.Done():
					t.Fatal("request timed out")
					return simulatedRequest{}
				}
			}
			quiet := func() {
				select {
				case r := <-requests:
					t.Fatal("unexpected request", r.path)
				case <-time.After(60 * time.Millisecond):
				}
			}
			waitFor := func(ok func(progress) bool) {
				for !ok(*m.status.Load()) {
					if ctx.Err() != nil {
						t.Fatal("timeout", *m.status.Load())
					}
					time.Sleep(time.Millisecond)
				}
			}
			first := get(0)
			if refresh {
				second := get(1)
				quiet()
				if scenario == "refresh-backoff" {
					second.finish(429, "900")
					waitFor(func(p progress) bool { return p.Failures == 1 })
					first.finish(304, "")
					waitFor(func(p progress) bool { return p.Next == start.Next+1 })
					quiet()
					restored := mirror{dir: m.dir}
					if e := restored.restore(); e != nil || restored.status.Load().Target != 50 || restored.status.Load().Next != start.Next+1 || time.Until(restored.status.Load().Resume) < 14*time.Minute || !restored.status.Load().Completed.Equal(start.Completed) {
						t.Fatal("refresh checkpoint")
					}
					return
				}
				second.finish(304, "")
				third := get(2)
				third.finish(200, "")
				last := get(3)
				last.finish(304, "")
				quiet()
				if *m.status.Load() != start {
					t.Fatal("advanced over refresh gap")
				}
				first.finish(304, "")
				waitFor(func(p progress) bool { return p.Next == 0 && p.Completed.After(start.Completed) })
				for i, want := range []int{10, 10, 1, 10} {
					f, e := load(m.dir, start.Next+i)
					if e != nil || f.Count != want {
						t.Fatal("incorrect refresh result", i, e)
					}
				}
				return
			}
			before := time.Now()
			second, third := get(1), get(2)
			if time.Since(before) < 30*time.Millisecond {
				t.Fatal("aggregate pacing")
			}
			quiet()
			if scenario == "backoff" {
				second.finish(429, "900")
				waitFor(func(p progress) bool { return p.Failures == 1 })
				first.finish(200, "")
				third.finish(503, "1800")
				waitFor(func(p progress) bool { return p.Next == start.Next+1 && time.Until(p.Resume) > 29*time.Minute })
				quiet()
				restored := mirror{dir: m.dir}
				if e := restored.restore(); e != nil || restored.status.Load().Target != 25 || restored.status.Load().Next != start.Next+1 || time.Until(restored.status.Load().Resume) < 29*time.Minute {
					t.Fatal("bad checkpoint")
				}
				return
			}
			third.finish(200, "")
			last := get(3)
			last.finish(200, "")
			second.finish(200, "")
			quiet()
			if *m.status.Load() != start {
				t.Fatal("advanced over gap")
			}
			if scenario == "shutdown" {
				return
			}
			first.finish(200, "")
			waitFor(func(p progress) bool {
				return p.Next == 0 && !p.Completed.IsZero() && time.Until(p.Resume) > 6*24*time.Hour
			})
			quiet()
		})
	}
}

func TestParallelLive(t *testing.T) {
	if os.Getenv("LANHIBP_PARALLEL_LIVE") != "1" {
		t.Skip()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConnsPerHost = 8
	tr.MaxConnsPerHost = 8
	m := mirror{dir: t.TempDir(), client: &http.Client{Transport: tr, Timeout: 20 * time.Second}}
	const count = 128
	s := progress{Next: total - count}
	if err := m.checkpoint(s); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	earliest := start
	if err := m.sweep(ctx, 7, 8, 50, &s, &earliest); err != nil {
		t.Fatal(err)
	}
	if s.Completed.IsZero() {
		t.Fatal(s)
	}
	elapsed := time.Since(start)
	for p := total - count; p < total; p++ {
		if _, e := load(m.dir, p); e != nil {
			t.Fatal(e)
		}
	}
	t.Logf("%d validated filters in %v (%.1f ranges/sec)", count, elapsed, count/elapsed.Seconds())

	var unchanged, conditional atomic.Int32
	m.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("If-None-Match") != "" {
			conditional.Add(1)
		}
		resp, err := tr.RoundTrip(r)
		if err == nil && resp.StatusCode == 304 {
			unchanged.Add(1)
		}
		return resp, err
	})
	s.Next = total - count
	s.Resume = time.Time{}
	start = time.Now()
	if err := m.sweep(ctx, 7, 8, 50, &s, &earliest); err != nil {
		t.Fatal(err)
	}
	if !s.Completed.After(start) {
		t.Fatal(s)
	}
	elapsed = time.Since(start)
	t.Logf("%d refreshed in %v (%.1f ranges/sec), %d conditional, %d unchanged", count, elapsed, count/elapsed.Seconds(), conditional.Load(), unchanged.Load())
}
