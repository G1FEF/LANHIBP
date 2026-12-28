package main

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalStatus(t *testing.T) {
	m := mirror{dir: t.TempDir(), initialRate: 50, refreshRate: 25}
	var output bytes.Buffer
	run := func() error {
		output.Reset()
		return start([]string{"--status", "--data", m.dir, "--config", filepath.Join(m.dir, "missing.json")}, &output)
	}
	if err := run(); err == nil || !strings.Contains(err.Error(), "live status unavailable") {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(m.dir)
	if err != nil || len(entries) > 0 {
		t.Fatal("unexpected startup files", entries, err)
	}
	l, err := m.listenLocal("status.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go m.serveStatus(l)
	verify := func(s progress, parts ...string) {
		t.Helper()
		m.status.Store(&s)
		if err := run(); err != nil {
			t.Fatal(err)
		}
		for _, part := range parts {
			if !strings.Contains(output.String(), part) {
				t.Fatal(part, output.String())
			}
		}
	}
	s := progress{Next: total / 2}
	verify(s, "Log level:     info", "Last lookup:          never", "Last positive match:  never")
	start := time.Date(2026, 12, 26, 1, 0, 0, 0, time.FixedZone("UTC+1", 3600))
	m.lookups.mu.Lock()
	m.lookups.recordAt(start, start.Add(time.Second), false, netip.MustParseAddr("192.0.2.5"))
	m.lookups.mu.Unlock()
	verify(s, "Last lookup:          2026-12-26T00:00:01Z", "Last positive match:  never")
	m.lookups.mu.Lock()
	m.lookups.recordAt(start, start.Add(2*time.Second), true, netip.MustParseAddr("2001:db8::1"))
	m.lookups.recordAt(start, start.Add(3*time.Second), false, netip.MustParseAddr("192.0.2.5"))
	m.lookups.mu.Unlock()
	verify(s, "Last lookup:          2026-12-26T00:00:03Z from 192.0.2.5", "Last positive match:  2026-12-26T00:00:02Z from 2001:db8::1")
	m.sample.Store(&rates{50, 3.25})
	verify(s, "lanhibp "+version, "1 (33.33%)", "Initial download", "50.00% (524288/1048576 ranges)", "50.00 ranges/s", "3.250 MiB/s", "2h54m46s")
	s.Completed = time.Now().UTC()
	verify(s, "Refresh", "limit 25/s", "yes")
	s.Resume = s.Completed.Add(time.Hour)
	s.Failures = 1
	verify(s, "Refresh (paused)", "Retry after", "unknown", "0.00 ranges/s")
	s.Next = 0
	s.Failures = 0
	verify(s, "Idle between refreshes", "Next refresh", "100.00% (1048576/1048576 ranges)")
}

func TestStatusUptimeAndPercentage(t *testing.T) {
	m := mirror{started: time.Now().Add(-2 * time.Hour)}
	m.status.Store(&progress{})
	if s := m.snapshot(); s.Uptime < 7200 || s.MatchPercent != 0 {
		t.Fatal(s)
	}
	m.lookups.total, m.lookups.matches = 2, 2
	if s := m.snapshot(); s.MatchPercent != 100 {
		t.Fatal(s)
	}
	m.lookups.total++
	report := m.snapshot()
	if report.MatchPercent != 66.67 {
		t.Fatal(report)
	}
	report.Uptime = 90061
	var out bytes.Buffer
	if err := report.print(&out); err != nil || !strings.Contains(out.String(), "25h1m1s") || !strings.Contains(out.String(), "2 (66.67%)") {
		t.Fatal(out.String(), err)
	}
}

func TestLookupRate(t *testing.T) {
	for _, tc := range []struct {
		count   uint64
		elapsed time.Duration
		want    float64
	}{
		{1, 0, 0},
		{0, time.Hour, 0},
		{2, 250 * time.Millisecond, 8},
		{4500, time.Hour, 1.25},
	} {
		if got := lookupRate(tc.count, tc.elapsed); got != tc.want {
			t.Errorf("lookupRate(%d, %v) = %g, want %g", tc.count, tc.elapsed, got, tc.want)
		}
	}
	var out bytes.Buffer
	report := statusReport{LookupsPerSecond: 1.25}
	if err := report.print(&out); err != nil || !strings.Contains(out.String(), "Average lookups/s:    1.25") {
		t.Fatal(out.String(), err)
	}
}

func TestRollingLookupRate(t *testing.T) {
	l := lookupStats{recent: []time.Duration{0, time.Second, time.Second + 1, 60 * time.Second}}
	l.expire(61 * time.Second)
	if len(l.recent) != 2 || l.recent[0] != time.Second+1 {
		t.Fatal(l.recent)
	}
	l.expire(120 * time.Second)
	if len(l.recent) != 0 {
		t.Fatal(l.recent)
	}
	m := mirror{started: time.Now().Add(-10 * time.Second)}
	m.status.Store(&progress{})
	m.lookups.record(m.started, true, netip.MustParseAddr("2001:db8::1"))
	if s := m.snapshot(); s.RecentRate <= 0 || s.RecentRate != s.LookupsPerSecond {
		t.Fatal(s)
	}
	m.started = time.Now().Add(-2 * time.Minute)
	if s := m.snapshot(); s.RecentRate != 0 || s.Lookups != 1 {
		t.Fatal(s)
	}
}

func TestPeakLookupRate(t *testing.T) {
	m := mirror{started: time.Now().Add(-3 * time.Minute)}
	m.status.Store(&progress{})
	empty := m.snapshot()
	data, err := json.Marshal(empty)
	var out bytes.Buffer
	if !bytes.Contains(data, []byte(`"last_lookup_ip":null`)) || !bytes.Contains(data, []byte(`"last_positive_match_ip":null`)) {
		t.Fatal(string(data))
	}
	if !bytes.Contains(data, []byte(`"last_lookup_at":null`)) || !bytes.Contains(data, []byte(`"last_positive_match_at":null`)) {
		t.Fatal(string(data))
	}
	if err != nil || !bytes.Contains(data, []byte(`"peak_lookups_per_second_at":null`)) || empty.print(&out) != nil || !strings.Contains(out.String(), "Peak recorded at:     never") {
		t.Fatal(string(data), out.String(), err)
	}
	out.Reset()
	start := time.Date(2026, 12, 26, 1, 0, 0, 0, time.FixedZone("UTC+1", 3600))
	// Cross a whole-second boundary, then expire the first completion exactly.
	for _, ms := range []int{900, 1000, 1100, 1900} {
		m.lookups.recordAt(start, start.Add(time.Duration(ms)*time.Millisecond), ms == 900, netip.MustParseAddr("192.0.2.5"))
	}
	if m.lookups.events.PeakRate != 3 || m.lookups.lastSecond != 3 {
		t.Fatal(m.lookups.events, m.lookups.lastSecond)
	}
	if at := m.lookups.events.PeakAt; at == nil || at.Format(time.RFC3339Nano) != "2026-12-26T00:00:01.1Z" {
		t.Fatal(at)
	}
	// The peak survives a long gap and can be exceeded by a later burst.
	m.lookups.recordAt(start, start.Add(90*time.Second), false, netip.MustParseAddr("192.0.2.5"))
	if m.lookups.events.PeakRate != 3 || m.lookups.lastSecond != 1 {
		t.Fatal(m.lookups.events, m.lookups.lastSecond)
	}
	for range 3 {
		m.lookups.recordAt(start, start.Add(90*time.Second), true, netip.MustParseAddr("2001:db8::1"))
	}
	s := m.snapshot()
	if s.PeakRate != 4 || s.RecentRate != 0 || s.Lookups != 8 {
		t.Fatal(s)
	}
	if err := s.print(&out); err != nil || !strings.Contains(out.String(), "Peak lookups/s:       4") || !strings.Contains(out.String(), "Peak recorded at:     2026-12-26T00:01:30Z") {
		t.Fatal(out.String(), err)
	}
}
