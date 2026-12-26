package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStartupVersion(t *testing.T) {
	dir := t.TempDir()
	logStartup(dir)
	b, err := os.ReadFile(filepath.Join(dir, "progress.log"))
	if err != nil || !strings.HasSuffix(string(b), " state=starting version="+version+"\n") {
		t.Fatalf("startup log: %q %v", b, err)
	}
}

func TestProgressLog(t *testing.T) {
	m := mirror{dir: t.TempDir()}
	path := filepath.Join(m.dir, "progress.log")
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
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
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
		t.Fatal(string(b))
	}
	for i, w := range wants {
		if !strings.Contains(lines[i], w) {
			t.Errorf("want %s in %s", w, lines[i])
		}
	}
	if e = os.Truncate(path, logLimit); e != nil {
		t.Fatal(e)
	}
	if e = appendProgress(path, "next\n"); e != nil {
		t.Fatal(e)
	}
	if info, e := os.Stat(path + ".1"); e != nil || info.Size() != logLimit {
		t.Fatal("rotation failed")
	}
	if b, e = os.ReadFile(path); e != nil || string(b) != "next\n" {
		t.Fatal("new log missing")
	}
}

func TestScanLogTicks(t *testing.T) {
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
	b, err := os.ReadFile(filepath.Join(m.dir, "progress.log"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], "12:05:00Z phase=scan state=running progress=15000/60000 (25.00%) rate=50.00 files/s eta=15m0s") ||
		!strings.Contains(lines[1], "12:10:00Z phase=scan state=running progress=15000/60000 (25.00%) rate=25.00 files/s eta=30m0s") ||
		!strings.Contains(lines[2], "state=stopped") {
		t.Fatal(string(b))
	}
	if m.sample.Load() != nil {
		t.Fatal("scan replaced download rate")
	}
}

func TestScanLogLifecycle(t *testing.T) {
	m := mirror{dir: t.TempDir()}
	m.db.stats.Scanning = true
	now := time.Now()
	m.logScan(now, false)
	m.db.verificationStart = now
	m.db.stats = databaseStats{ScanDone: 600, ScanTotal: 600, Invalid: 1}
	m.logScan(now.Add(6*time.Second), false)
	m.logScan(now.Add(6*time.Second), true)
	b, err := os.ReadFile(filepath.Join(m.dir, "progress.log"))
	if err != nil || strings.Count(string(b), "phase=scan") != 2 ||
		!strings.Contains(string(b), "state=listing progress=0/0 (0.00%) rate=0.00 files/s eta=unknown") ||
		!strings.Contains(string(b), "state=completed progress=600/600 (100.00%) rate=100.00 files/s eta=0s invalid=1") {
		t.Fatal(err, string(b))
	}
}
