package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"
)

func captureDebug(t *testing.T, level logLevel) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := journal.debug
	journal.debug = newJournal(&buf, level, true).debug
	t.Cleanup(func() { journal.debug = old })
	return &buf
}

func TestProgressOnlyAtDebug(t *testing.T) {
	for _, level := range []logLevel{logNone, logError, logWarn, logInfo, logDebug} {
		buf := captureDebug(t, level)
		m := mirror{dir: t.TempDir()}
		start := time.Now()
		m.newLog(progress{}, start).report(start.Add(30*time.Second), "running", 300, time.Time{})
		m.logScan(start, true)
		if level == logDebug {
			if strings.Count(buf.String(), "<7>") != 2 {
				t.Fatal(buf.String())
			}
		} else if buf.Len() != 0 {
			t.Fatal(level, buf.String())
		}
		if got := m.metrics(progress{Next: 300}); got.Rate != 10 || got.ETA == nil {
			t.Fatal(got)
		}
		if files, err := os.ReadDir(m.dir); err != nil || len(files) != 0 {
			t.Fatal(files, err)
		}
	}
}

func TestProgressLog(t *testing.T) {
	m := mirror{dir: t.TempDir()}
	buf := captureDebug(t, logDebug)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := progress{Next: total/2 - 1500}
	m.bodyBytes.Store(500)
	stats := m.newLog(s, start)
	stats.report(start, "started", s.Next, time.Time{})
	m.bodyBytes.Add(30 << 20)
	stats.report(start.Add(30*time.Second), "running", total/2, time.Time{})
	stats.report(start.Add(time.Minute), "running", total/2, time.Time{})
	stats.report(start.Add(61*time.Second), "paused", total/2, start.Add(time.Hour))
	s.Next = total / 2
	stats = m.newLog(s, start.Add(time.Hour))
	stats.report(start.Add(time.Hour+30*time.Second), "running", total/2+750, time.Time{})
	s.Completed = start
	s.Next = total - 31
	stats = m.newLog(s, start)
	stats.report(start.Add(30*time.Second), "running", total-1, time.Time{})
	stats.report(start.Add(31*time.Second), "completed", total, time.Time{})
	b := buf.String()
	lines := strings.Split(strings.TrimSpace(b), "\n")
	wants := []string{
		"phase=initial state=started",
		"(50.00%) rate=50.00 ranges/s payload=1.000 MiB/s eta=2h54m46s",
		"rate=0.00 ranges/s payload=0.000 MiB/s eta=unknown",
		"eta=unknown resume_at=2026-01-01T01:00:00Z",
		"rate=25.00 ranges/s payload=0.000 MiB/s",
		"phase=refresh state=running progress=1048575/1048576 (99.99%) rate=1.00 ranges/s payload=0.000 MiB/s eta=1s",
		"phase=refresh state=completed progress=1048576/1048576 (100.00%) rate=1.00 ranges/s payload=0.000 MiB/s eta=0s",
	}
	if len(lines) != len(wants) {
		t.Fatal(b)
	}
	for i, w := range wants {
		if !strings.Contains(lines[i], w) {
			t.Errorf("want %s in %s", w, lines[i])
		}
	}
}

func TestScanLogTicks(t *testing.T) {
	buf := captureDebug(t, logDebug)
	m := mirror{dir: t.TempDir()}
	start := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	m.db.stats = databaseStats{Scanning: true, ScanDone: 15000, ScanTotal: 60000}
	m.db.verificationStart = start
	ticks := make(chan time.Time)
	finished := make(chan struct{})
	done := make(chan struct{})
	go func() { m.logScanTicks(ticks, finished); close(done) }()
	ticks <- start.Add(300 * time.Second)
	ticks <- start.Add(600 * time.Second)
	close(finished)
	<-done
	b := buf.String()
	lines := strings.Split(strings.TrimSpace(b), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], "12:05:00Z phase=scan state=running progress=15000/60000 (25.00%) rate=50.00 files/s eta=15m0s") ||
		!strings.Contains(lines[1], "12:10:00Z phase=scan state=running progress=15000/60000 (25.00%) rate=25.00 files/s eta=30m0s") ||
		!strings.Contains(lines[2], "state=stopped") {
		t.Fatal(b)
	}
	if m.sample.Load() != nil {
		t.Fatal("scan replaced download rate")
	}
}

func TestScanLogLifecycle(t *testing.T) {
	buf := captureDebug(t, logDebug)
	m := mirror{dir: t.TempDir()}
	m.db.stats.Scanning = true
	now := time.Now()
	m.logScan(now, false)
	m.db.verificationStart = now
	m.db.stats = databaseStats{ScanDone: 600, ScanTotal: 600, Invalid: 1}
	m.logScan(now.Add(6*time.Second), false)
	m.logScan(now.Add(6*time.Second), true)
	b := buf.String()
	if strings.Count(b, "phase=scan") != 2 ||
		!strings.Contains(b, "state=listing progress=0/0 (0.00%) rate=0.00 files/s eta=unknown") ||
		!strings.Contains(b, "state=completed progress=600/600 (100.00%) rate=100.00 files/s eta=0s invalid=1") {
		t.Fatal(b)
	}
}
