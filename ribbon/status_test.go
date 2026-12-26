package main

import (
	"bytes"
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
	m.matches.Store(1)
	m.misses.Store(2)
	s := progress{Next: total / 2}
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
	m.matches.Store(2)
	if s := m.snapshot(); s.MatchPercent != 100 {
		t.Fatal(s)
	}
	m.misses.Store(1)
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
