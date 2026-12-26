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
	if got.Scanning || got.Pending != 1 || got.Bytes != size || got.Hashes != 2200 || got.Invalid != 1 {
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
