package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestPackedWidths(t *testing.T) {
	dir := t.TempDir()
	keys := sample(0xabcde, 2100)
	sizes := map[int]int{}
	for _, width := range []int{32, 24, 16} {
		f, e := buildWidth(keys, "test", width)
		if e != nil {
			t.Fatal(e)
		}
		data := f.encode()
		sizes[width] = len(data)
		if width < 32 && sizes[32]-len(data) != len(f.Cells)*(32-width)/8 {
			t.Fatal("unexpected packing", width)
		}
		if e = save(file(dir, f.Prefix), data); e != nil {
			t.Fatal(e)
		}
		g, e := load(dir, f.Prefix)
		if e != nil || g.Width != width || g.Count != len(keys) {
			t.Fatal(e, width)
		}
		for _, k := range keys {
			if !g.has(k) {
				t.Fatal("missing key", width)
			}
		}
		for _, v := range g.Cells {
			if uint64(v) >= uint64(1)<<width {
				t.Fatal("high bits")
			}
		}
	}
}
func TestInvalidFilterBits(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config.json")
	if err := os.WriteFile(config, []byte(`{"filter_bits":20}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := start([]string{"--config", config}, io.Discard); err == nil || !strings.Contains(err.Error(), "filter_bits") {
		t.Fatal(err)
	}
}

func TestDatabaseAccounting(t *testing.T) {
	dir := t.TempDir()
	const p = 0x12345
	f, _ := build(sample(p, 2200), "etag")
	if err := save(file(dir, p), f.encode()); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file(dir, p))
	if err != nil {
		t.Fatal(err)
	}
	size := int64(info.Sys().(*syscall.Stat_t).Blocks) * 512
	if err = os.WriteFile(file(dir, p+1), nil, 0600); err != nil {
		t.Fatal(err)
	}
	m := mirror{dir: dir, width: 16}
	if err = m.restore(); err != nil {
		t.Fatal(err)
	}
	m.db.stats.Scanning = true
	m.scanDatabase(context.Background())
	got := m.snapshot()
	if got.Scanning || got.ScanRate != 0 || got.ScanDone != 2 || got.ScanTotal != 2 || got.ScanPercent != 100 || got.ScanETA == nil || *got.ScanETA != 0 || got.Pending != 1 || got.Bytes != size || got.Hashes != 2200 || got.Invalid != 1 {
		t.Fatal(got)
	}
	allow, _ := rules([]string{"127.0.0.1"})
	req := httptest.NewRequest("GET", "/v1/status", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	w := httptest.NewRecorder()
	m.handler(allow).ServeHTTP(w, req)
	var status map[string]any
	if json.Unmarshal(w.Body.Bytes(), &status) != nil || status["total_hashes"] != 2200.0 || status["database_size_bytes"] != float64(size) || status["filter_bits"] != 16.0 {
		t.Fatal(w.Body.String())
	}
	var buf bytes.Buffer
	if err = got.print(&buf); err != nil || !strings.Contains(buf.String(), fmt.Sprintf("(%d bytes)", size)) || !strings.Contains(buf.String(), "2200") {
		t.Fatal(buf.String())
	}
	// Simulate a replacement racing an in-flight scan of the old inode.
	smaller, _ := buildWidth(sample(p, 100), "new", 16)
	if err = m.publish(smaller); err != nil {
		t.Fatal(err)
	}
	m.record(p, info, f, true)
	repair, _ := buildWidth(sample(p+1, 42), "new", 16)
	if err = m.publish(repair); err != nil {
		t.Fatal(err)
	}
	var disk int64
	for _, id := range []int{p, p + 1} {
		st, e := os.Stat(file(dir, id))
		if e != nil {
			t.Fatal(e)
		}
		disk += int64(st.Sys().(*syscall.Stat_t).Blocks) * 512
	}
	got = m.snapshot()
	if got.Bytes != disk || got.Hashes != 142 || got.Invalid != 0 || got.Pending != 0 {
		t.Fatal(got)
	}
}

func TestWidthConversion(t *testing.T) {
	dir := t.TempDir()
	first := mirror{dir: dir}
	keys := sample(0, 300)
	old, _ := build(keys, "old")
	if err := first.publish(old); err != nil {
		t.Fatal(err)
	}
	if err := first.checkpoint(progress{Completed: time.Now(), Resume: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	for _, width := range []int{24, 16, 32} {
		m := mirror{dir: dir, width: width}
		if err := m.restore(); err != nil {
			t.Fatal(err)
		}
		s := m.snapshot()
		if !s.Ready || s.Next != 0 || !s.Resume.IsZero() || s.FilterBits != width {
			t.Fatal(s)
		}
		m.client = &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			tag := r.Header.Get("If-None-Match")
			if width != 32 {
				if tag != "old" {
					t.Fatal("missing conditional request")
				}
				return &http.Response{StatusCode: 304, Body: http.NoBody}, nil
			}
			if tag != "" {
				t.Fatal("must refetch on widening")
			}
			var b strings.Builder
			for _, k := range keys {
				fmt.Fprintf(&b, "%s:12\r\n", fmt.Sprintf("%X", k)[5:])
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(b.String()))}, nil
		})}
		if _, err := m.download(context.Background(), 0); err != nil {
			t.Fatal(err)
		}
		f, err := load(dir, 0)
		if err != nil || f.Width != width {
			t.Fatal(err, f.Width)
		}
		for _, k := range keys {
			if !f.has(k) {
				t.Fatal("lost membership", width)
			}
		}
	}
}

func TestScanProgress(t *testing.T) {
	now := time.Now()
	m := mirror{dir: t.TempDir()}
	m.db.stats.Scanning = true
	if s := m.database(); s.ScanETA != nil || s.ScanRate != 0 || s.ScanPercent != 0 {
		t.Fatal(s)
	}
	m.db.verificationStart = now.Add(-10 * time.Second)
	m.db.stats.ScanTotal = 400
	m.db.stats.ScanDone = 100
	s := m.db.snapshot(now)
	if s.ScanRate != 10 || s.ScanPercent != 25 || s.ScanETA == nil || *s.ScanETA != 30 {
		t.Fatal(s)
	}
	m.status.Store(&progress{Next: total / 2})
	allow, _ := rules([]string{"127.0.0.1"})
	req := httptest.NewRequest("GET", "/v1/status", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	w := httptest.NewRecorder()
	m.handler(allow).ServeHTTP(w, req)
	var fields map[string]any
	if json.Unmarshal(w.Body.Bytes(), &fields) != nil || fields["database_scan_percent_complete"] != 25.0 || fields["database_scan_files_processed"] != 100.0 || fields["database_scan_files_total"] != 400.0 || fields["database_scan_eta_seconds"] == nil || fields["percent_complete"] != 50.0 || fields["eta_seconds"] != nil {
		t.Fatal(w.Body.String())
	}
	if rate, ok := fields["database_scan_files_per_second"].(float64); !ok || rate <= 0 || rate > 10 {
		t.Fatal(fields)
	}
	if slower := m.db.snapshot(now.Add(20 * time.Second)); slower.ScanRate != 3.33 {
		t.Fatal(slower)
	}
	report := m.snapshot()
	report.databaseStats = s
	var output bytes.Buffer
	if err := report.print(&output); err != nil || !strings.Contains(output.String(), "25.00% (100/400 files) | 10.00 files/s | ETA 30s") || !strings.Contains(output.String(), "50.00% (524288/1048576 ranges)") {
		t.Fatal(err, output.String())
	}
	m.db.stats = databaseStats{Scanning: true}
	m.scanDatabase(context.Background())
	if end := m.database(); end.Scanning || end.ScanTotal != 0 || end.ScanPercent != 100 || end.ScanETA == nil || *end.ScanETA != 0 {
		t.Fatal(end)
	}
}
