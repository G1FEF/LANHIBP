package main

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"
)

type databaseStats struct {
	Bytes       int64   `json:"database_size_bytes"`
	Hashes      int64   `json:"total_hashes"`
	Scanning    bool    `json:"database_scanning"`
	ScanDone    int     `json:"database_scan_files_processed"`
	ScanTotal   int     `json:"database_scan_files_total"`
	ScanRate    float64 `json:"database_scan_files_per_second"`
	ScanPercent float64 `json:"database_scan_percent_complete"`
	ScanETA     *int64  `json:"database_scan_eta_seconds"`
	Invalid     int     `json:"invalid_filters"`
	Pending     int     `json:"filters_pending_conversion"`
}

// A live write takes precedence over an older file observed by the startup
// scan. Each prefix contributes at most once, regardless of completion order.
type fileStats struct {
	blocks uint32
	hashes uint32
	width  uint8
	known  bool
}
type inventory struct {
	mu                sync.Mutex
	entries           []fileStats
	stats             databaseStats
	verificationStart time.Time
}

func (m *mirror) filterBits() int {
	if m.width == 0 {
		return 32
	}
	return m.width
}
func (m *mirror) database() databaseStats {
	m.db.mu.Lock()
	defer m.db.mu.Unlock()
	return m.db.snapshot(time.Now())
}

// Caller holds the inventory lock. Completion logs also use this average.
func (d *inventory) scanRate(now time.Time) float64 {
	elapsed := now.Sub(d.verificationStart).Seconds()
	if d.verificationStart.IsZero() || elapsed <= 0 {
		return 0
	}
	return math.Round(100*float64(d.stats.ScanDone)/elapsed) / 100
}

// Caller holds the inventory lock. Estimate only file verification work,
// excluding directory enumeration and unrelated network activity.
func (d *inventory) snapshot(now time.Time) databaseStats {
	s := d.stats
	if !s.Scanning {
		s.ScanPercent = 100
		s.ScanETA = new(int64)
	} else if s.ScanDone > 0 && s.ScanTotal > 0 {
		s.ScanRate = d.scanRate(now)
		s.ScanPercent = float64(s.ScanDone*10000/s.ScanTotal) / 100
		elapsed := now.Sub(d.verificationStart).Seconds()
		if elapsed > 0 {
			seconds := int64(math.Ceil(elapsed * float64(s.ScanTotal-s.ScanDone) / float64(s.ScanDone)))
			s.ScanETA = &seconds
		}
	}
	return s
}
func (m *mirror) record(p int, info os.FileInfo, f filter, scan bool) {
	entry := fileStats{uint32(info.Sys().(*syscall.Stat_t).Blocks), uint32(f.Count), uint8(f.Width), true}
	d := &m.db
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.entries == nil {
		d.entries = make([]fileStats, total)
	}
	previous := d.entries[p]
	if scan && previous.known {
		return
	}
	d.stats.Bytes += (int64(entry.blocks) - int64(previous.blocks)) * 512
	d.stats.Hashes += int64(entry.hashes) - int64(previous.hashes)
	if previous.known && previous.width == 0 {
		d.stats.Invalid--
	}
	if entry.width == 0 {
		d.stats.Invalid++
	}
	if previous.width != 0 && int(previous.width) != m.filterBits() {
		d.stats.Pending--
	}
	if entry.width != 0 && int(entry.width) != m.filterBits() {
		d.stats.Pending++
	}
	d.entries[p] = entry
}

func (m *mirror) publish(f filter) error {
	path := file(m.dir, f.Prefix)
	if err := save(path, f.encode()); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	m.record(f.Prefix, info, f, false)
	return nil
}

func (m *mirror) scanDatabase(ctx context.Context) {
	if journal.debug.Writer() == io.Discard {
		m.verifyDatabase(ctx)
		return
	}
	ticker := time.NewTicker(300 * time.Second)
	defer ticker.Stop()
	finished := make(chan struct{})
	logged := make(chan struct{})
	go func() {
		defer close(logged)
		m.logScanTicks(ticker.C, finished)
	}()
	m.verifyDatabase(ctx)
	close(finished)
	<-logged
}

// Keep the timer independent of filesystem reads, which can block on slow disks.
func (m *mirror) verifyDatabase(ctx context.Context) {
	// Collect only existing prefixes so partial mirrors have an accurate
	// denominator. New downloads are counted separately by publish.
	prefixes := make([]uint32, 0, total)
	failures := 0
	for shard := 0; shard < 4096; shard++ {
		if ctx.Err() != nil {
			return
		}
		dir := filepath.Join(m.dir, fmt.Sprintf("%03X", shard))
		files, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			failures++
			continue
		}
		for _, item := range files {
			if ctx.Err() != nil {
				return
			}
			name := item.Name()
			if len(name) != 9 || name[5:] != ".r32" {
				continue
			}
			n, e := strconv.ParseUint(name[:5], 16, 20)
			if e != nil || int(n)>>8 != shard || name != fmt.Sprintf("%05X.r32", n) {
				continue
			}
			prefixes = append(prefixes, uint32(n))
		}
	}
	d := &m.db
	d.mu.Lock()
	d.stats.ScanTotal = len(prefixes)
	d.stats.Invalid += failures
	d.verificationStart = time.Now()
	d.mu.Unlock()
	for _, prefix := range prefixes {
		if ctx.Err() != nil {
			return
		}
		p := int(prefix)
		path := file(m.dir, p)
		info, e := os.Lstat(path)
		unreadable := e != nil || !info.Mode().IsRegular()
		if !unreadable {
			var f filter
			if b, e := os.ReadFile(path); e == nil {
				f, _, _ = decodeHeader(b, p)
			}
			m.record(p, info, f, true)
		}
		d.mu.Lock()
		if unreadable {
			d.stats.Invalid++
		}
		d.stats.ScanDone++
		if d.stats.ScanDone == d.stats.ScanTotal {
			d.stats.Scanning = false
		}
		d.mu.Unlock()
	}
	d.mu.Lock()
	d.stats.Scanning = false
	stats := d.stats
	d.mu.Unlock()
	inventoryLog := journal.info
	if stats.Invalid > 0 {
		inventoryLog = journal.warn
	}
	inventoryLog.Printf("database inventory: %d hashes, %d allocated bytes, %d invalid or unreadable entries", stats.Hashes, stats.Bytes, stats.Invalid)
}
