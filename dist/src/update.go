package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"time"
)

const total = 1 << 20
const upstream = "https://api.pwnedpasswords.com/range/"

type progress struct {
	FilterBits int       `json:"filter_bits,omitempty"`
	RetryUntil time.Time `json:"retry_until,omitzero"`
	pacing
	Next      int       `json:"next_prefix_index"`
	Completed time.Time `json:"last_completed"`
	Resume    time.Time `json:"resume_at"`
	Failures  int       `json:"consecutive_failures"`
}
type mirror struct {
	started                  time.Time
	lookups                  lookupStats
	width                    int
	db                       inventory
	manual                   chan chan error
	dir                      string
	initialRate, refreshRate int
	status                   atomic.Pointer[progress]
	bodyBytes                atomic.Uint64
	sample                   atomic.Pointer[rates]
	client                   *http.Client
}

func (m *mirror) restore() error {
	var s progress
	b, err := os.ReadFile(filepath.Join(m.dir, "state.json"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil {
		if json.Unmarshal(b, &s) != nil || s.Next < 0 || s.Next >= total || s.Failures < 0 || s.Target < 0 || s.Target > 100 || s.Guard < 0 || s.Guard > 100 {
			return errors.New("invalid state")
		}
	}
	previous := s.FilterBits
	if previous == 0 {
		previous = 32
	}
	if !validWidth(previous) {
		return errors.New("invalid saved filter width")
	}
	if previous != m.filterBits() {
		journal.info.Printf("switching filters from %d to %d bits; restarting sweep", previous, m.filterBits())
		if s.Next == 0 && s.Failures == 0 && !s.Completed.IsZero() {
			s.Resume = s.RetryUntil
		}
		s.Next = 0
		s.FilterBits = m.filterBits()
		return m.checkpoint(s)
	}
	m.status.Store(&s)
	return nil
}
func (m *mirror) checkpoint(s progress) error {
	b, e := json.Marshal(s)
	if e != nil {
		return e
	}
	if e = save(filepath.Join(m.dir, "state.json"), b); e != nil {
		return e
	}
	m.status.Store(&s)
	journal.debug.Printf("checkpoint next_prefix=%d failures=%d resume_at=%s", s.Next, s.Failures, s.Resume.UTC().Format(time.RFC3339))
	return nil
}
func retryAfter(header string, now time.Time) time.Time {
	if n, e := strconv.ParseInt(header, 10, 64); e == nil && n >= 0 {
		if n > 1<<33 {
			n = 1 << 33
		}
		return now.Add(time.Duration(n) * time.Second)
	}
	t, _ := http.ParseTime(header)
	return t
}

func parse(p int, b []byte) ([]key, error) {
	keys := make([]key, 0, bytes.Count(b, []byte{'\n'})+1)
	seen := map[key]bool{}
	prefix := fmt.Sprintf("%05X", p)
	for line := range bytes.SplitSeq(bytes.TrimSuffix(b, []byte{'\n'}), []byte{'\n'}) {
		suffix, count, ok := bytes.Cut(bytes.TrimSuffix(line, []byte{'\r'}), []byte{':'})
		n, e := strconv.ParseUint(string(count), 10, 64)
		if !ok || len(suffix) != 35 || e != nil || n == 0 {
			return nil, errors.New("invalid range row")
		}
		var k key
		if _, e = hex.Decode(k[:], []byte(prefix+string(suffix))); e != nil || seen[k] {
			return nil, errors.New("invalid or duplicate suffix")
		}
		keys = append(keys, k)
		seen[k] = true
	}
	return keys, nil
}
func (m *mirror) download(ctx context.Context, p int) (time.Time, error) {
	req, e := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s%05X", upstream, p), nil)
	if e != nil {
		return time.Time{}, e
	}
	req.Header.Set("User-Agent", "LAN-Ribbon-Mirror/1.0")
	old, e := load(m.dir, p)
	conditional := e == nil && old.Tag != "" && old.Width >= m.filterBits()
	if conditional {
		req.Header.Set("If-None-Match", old.Tag)
	}
	r, e := m.client.Do(req)
	if e != nil {
		return time.Time{}, e
	}
	defer r.Body.Close()
	retry := retryAfter(r.Header.Get("Retry-After"), time.Now().UTC())
	if r.StatusCode == 304 && conditional {
		if old.Width != m.filterBits() {
			// Low bits of a wider solution solve the same XOR equations.
			old.Width = m.filterBits()
			return retry, m.publish(old)
		}
		return retry, nil
	}
	if r.StatusCode != 200 {
		return retry, upstreamStatus(r.StatusCode)
	}
	const maxBody = 4 << 20
	b, e := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	m.bodyBytes.Add(uint64(len(b)))
	if e != nil || len(b) > maxBody {
		return retry, errors.New("range unreadable or too large")
	}
	if want := r.Header.Get("Content-MD5"); want != "" {
		sum := md5.Sum(b)
		if base64.StdEncoding.EncodeToString(sum[:]) != want {
			return retry, errors.New("range checksum mismatch")
		}
	}
	keys, e := parse(p, b)
	if e != nil {
		return retry, e
	}
	f, e := buildWidth(keys, r.Header.Get("ETag"), m.filterBits())
	if e != nil {
		return retry, e
	}
	return retry, m.publish(f)
}

type result struct {
	prefix int
	retry  time.Time
	err    error
}

// Only the scheduler owns progress. Keep at most 64 outstanding or
// out-of-order prefixes so a slow download cannot create an unbounded gap.
func (m *mirror) run(ctx context.Context, c config) error {
	s := *m.status.Load()
	earliest := time.Now()
	if s.Resume.After(earliest) && (s.Failures > 0 || s.Next > 0 || s.Completed.IsZero()) {
		m.newLog(s, earliest).report(earliest, "paused", s.Next, s.Resume)
	}
	for {
		select {
		case <-ctx.Done():
			return m.checkpoint(s)
		case reply := <-m.manual:
			if err := s.canUpdate(time.Now()); err != nil {
				reply <- err
				continue
			}
			s.Resume = time.Time{}
			s.RetryUntil = time.Time{}
			m.sample.Store(nil)
			if err := m.checkpoint(s); err != nil {
				reply <- err
				return err
			}
			journal.info.Print("manual refresh requested")
			reply <- nil
		case <-time.After(time.Until(s.Resume)):
		}
		workers, rate := c.RefreshWorkers, c.Rate
		if s.Completed.IsZero() {
			workers, rate = c.InitialWorkers, c.InitialRate
		}
		journal.info.Printf("sync from %05X, concurrency %d, aggregate limit %d/s", s.Next, workers, s.rate(rate))
		if err := m.sweep(ctx, c.Days, workers, rate, &s, &earliest); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
	}
}

func (m *mirror) sweep(ctx context.Context, days, workers, rate int, s *progress, earliest *time.Time) error {
	work, cancel := context.WithCancel(ctx)
	results := make(chan result, workers)
	active := 0
	defer func() {
		cancel()
		for active > 0 {
			<-results
			active--
		}
	}()
	now := time.Now()
	stats := m.newLog(*s, now)
	stats.report(now, "started", s.Next, time.Time{})
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	next := s.Next
	finished := make(map[int]bool)
	s.Resume = time.Time{}
	s.RetryUntil = time.Time{}
	stopping, failed := false, false
	reduced := false
	healthySince := now
	done := ctx.Done()
	for {
		if active == 0 && (stopping || s.Next == total) {
			event := "stopped"
			count := s.Next
			if !s.Resume.IsZero() {
				event = "paused"
			}
			if s.Next == total {
				event = "completed"
				s.Next = 0
				s.Completed = time.Now().UTC()
				scheduled := s.Completed.Add(time.Duration(days) * 24 * time.Hour)
				if scheduled.After(s.Resume) {
					s.Resume = scheduled
				}
				journal.info.Printf("sweep completed, next start %s", s.Resume)
			}
			if err := m.checkpoint(*s); err != nil {
				return err
			}
			stats.report(time.Now(), event, count, s.Resume)
			return nil
		}
		var launch <-chan time.Time
		if !stopping && next < total && active < workers && next-s.Next < 64 {
			launch = time.After(time.Until(*earliest))
		}
		var r result
		// Process queued responses (especially Retry-After) before starting more.
		select {
		case r = <-results:
		default:
			select {
			case reply := <-m.manual:
				reply <- errors.New("database sync already in progress; use --status")
				continue
			case <-ticker.C:
				event := "running"
				if stopping {
					event = "draining"
				}
				stats.report(time.Now(), event, s.Next, s.Resume)
				continue
			case <-done:
				stopping = true
				done = nil
				continue
			case <-launch:
				if ctx.Err() != nil {
					stopping = true
					done = nil
					continue
				}
				*earliest = time.Now().Add(time.Second / time.Duration(s.rate(rate)))
				active++
				go func(p int) {
					retry, err := m.download(work, p)
					results <- result{p, retry, err}
				}(next)
				next++
				continue
			case r = <-results:
			}
		}
		active--
		now := time.Now().UTC()
		persist := false
		if !reduced && r.congestion(now) {
			previous := s.rate(rate)
			s.reduce(rate)
			reduced = true
			persist = true
			journal.warn.Printf("upstream backoff: %d/s to %d/s, recovery guard %d/s", previous, s.rate(rate), s.Guard)
		}
		if r.err != nil && !errors.Is(r.err, context.Canceled) {
			stopping = true
			if !failed {
				failed = true
				s.Resume = later(s.Resume, now.Add(min(24*time.Hour, time.Minute<<min(s.Failures, 11))))
				s.Failures++
				persist = true
			}
			journal.err.Printf("range %05X: %v; pausing downloads", r.prefix, r.err)
		} else if r.err == nil {
			finished[r.prefix] = true
			for finished[s.Next] {
				delete(finished, s.Next)
				s.Next++
				if !failed && s.Failures > 0 {
					s.Failures = 0
					persist = true
				}
				if s.Next%64 == 0 {
					persist = true
				}
			}
		} else {
			stopping = true
		}
		if r.retry.After(now) && r.retry.After(s.Resume) {
			s.RetryUntil = r.retry
			s.Resume = r.retry
			stopping = true
			persist = true
		}
		if !stopping && s.recover(rate, now.Sub(healthySince)) {
			healthySince = now
			persist = true
			journal.info.Printf("upstream recovery: aggregate limit %d/s", s.rate(rate))
		}
		// Drain already started requests on backoff, retaining the longest
		// server delay. Never publish a cursor past a failed or cancelled prefix.
		if s.Next == total {
			continue
		}
		if persist {
			if err := m.checkpoint(*s); err != nil {
				return err
			}
		} else {
			snapshot := *s
			m.status.Store(&snapshot)
		}
	}
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
