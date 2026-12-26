package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
)

type databaseStats struct {
	Bytes    int64 `json:"database_size_bytes"`
	Hashes   int64 `json:"total_hashes"`
	Scanning bool  `json:"database_scanning"`
	Invalid  int   `json:"invalid_filters"`
	Pending  int   `json:"filters_pending_conversion"`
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
	mu      sync.Mutex
	entries []fileStats
	stats   databaseStats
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
	return m.db.stats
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
			path := filepath.Join(dir, name)
			info, e := item.Info()
			if e != nil || !info.Mode().IsRegular() {
				failures++
				continue
			}
			var f filter
			if b, e := os.ReadFile(path); e == nil {
				f, _, _ = decodeHeader(b, int(n))
			}
			m.record(int(n), info, f, true)
		}
	}
	m.db.mu.Lock()
	m.db.stats.Scanning = false
	m.db.stats.Invalid += failures
	stats := m.db.stats
	m.db.mu.Unlock()
	log.Printf("database inventory: %d hashes, %d allocated bytes, %d invalid or unreadable entries", stats.Hashes, stats.Bytes, stats.Invalid)
}
