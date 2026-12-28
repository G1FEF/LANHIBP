package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type lookupStats struct {
	mu             sync.Mutex
	total, matches uint64
	// Monotonic completion offsets only, ordered under mu. No password data.
	recent     []time.Duration
	lastSecond int // Number of entries at the end of recent in the last second.
	events     lookupEvents
}

func (l *lookupStats) expire(elapsed time.Duration) {
	for l.lastSecond > 0 && l.recent[len(l.recent)-l.lastSecond] <= elapsed-time.Second {
		l.lastSecond--
	}
	for len(l.recent) > 0 && l.recent[0] <= elapsed-time.Minute {
		l.recent = l.recent[1:]
	}
}

func (l *lookupStats) record(started time.Time, matched bool, peer netip.Addr) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.recordAt(started, time.Now(), matched, peer)
}

// Called under mu. A rolling peak can only increase on a completion.
func (l *lookupStats) recordAt(started, now time.Time, matched bool, peer netip.Addr) {
	elapsed := now.Sub(started)
	l.expire(elapsed)
	l.recent = append(l.recent, elapsed)
	l.lastSecond++
	at := now.UTC()
	l.events.LastLookupAt = &at
	l.events.LastLookupIP = &peer
	if l.lastSecond > l.events.PeakRate {
		l.events.PeakRate = l.lastSecond
		l.events.PeakAt = &at
	}
	l.total++
	if matched {
		l.matches++
		l.events.LastPositiveMatchAt = &at
		l.events.LastPositiveMatchIP = &peer
	}
}

func (l *lookupStats) snapshot(started time.Time) (total, matches uint64, elapsed time.Duration, rate float64, events lookupEvents) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !started.IsZero() {
		elapsed = time.Since(started)
	}
	l.expire(elapsed)
	return l.total, l.matches, elapsed, lookupRate(uint64(len(l.recent)), min(elapsed, time.Minute)), l.events
}

type lookupEvents struct {
	LastLookupIP        *netip.Addr `json:"last_lookup_ip"`
	LastPositiveMatchIP *netip.Addr `json:"last_positive_match_ip"`
	LastLookupAt        *time.Time  `json:"last_lookup_at"`
	LastPositiveMatchAt *time.Time  `json:"last_positive_match_at"`
	PeakRate            int         `json:"peak_lookups_per_second"`
	PeakAt              *time.Time  `json:"peak_lookups_per_second_at"`
}

type statusReport struct {
	lookupEvents
	RecentRate float64 `json:"lookups_per_second_60s"`
	databaseStats
	progress
	metrics
	Uptime           int64   `json:"uptime_seconds"`
	LookupsPerSecond float64 `json:"average_lookups_per_second"`
	MatchPercent     float64 `json:"positive_match_percentage"`
	Lookups          uint64  `json:"total_lookups"`
	Matches          uint64  `json:"positive_matches"`
	Version          string  `json:"version"`
	LogLevel         string  `json:"log_level,omitempty"` // Private status socket only.
	Ready            bool    `json:"ready"`
	Total            int     `json:"total_prefixes"`
}

func lookupRate(lookups uint64, elapsed time.Duration) float64 {
	if elapsed <= 0 {
		return 0
	}
	return float64(lookups) / elapsed.Seconds()
}

func (m *mirror) snapshot() statusReport {
	s := *m.status.Load()
	s.FilterBits = m.filterBits()
	lookups, hits, elapsed, recentRate, events := m.lookups.snapshot(m.started)
	var percent float64
	if lookups > 0 {
		percent = math.Round(10000*float64(hits)/float64(lookups)) / 100
	}
	return statusReport{databaseStats: m.database(), progress: s, metrics: m.metrics(s),
		lookupEvents: events, RecentRate: recentRate, Uptime: int64(elapsed / time.Second), LookupsPerSecond: lookupRate(lookups, elapsed),
		MatchPercent: percent, Lookups: lookups, Matches: hits, Version: version, Ready: !s.Completed.IsZero(), Total: total}
}

// Only called with the exclusive data lock held. A crash can leave a socket
// behind. Never remove a regular file or symlink at this path.
func (m *mirror) listenLocal(name string) (net.Listener, error) {
	path := filepath.Join(m.dir, name)
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s is not a socket", path)
		}
		if err = os.Remove(path); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// Send one snapshot per connection. The local socket accepts no commands.
func (m *mirror) localSnapshot() statusReport {
	s := m.snapshot()
	s.LogLevel = logLevelNames[journal.level]
	return s
}

func (m *mirror) serveStatus(l net.Listener) {
	for {
		conn, err := l.Accept()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				journal.err.Printf("local status listener: %v", err)
			}
			return
		}
		conn.SetWriteDeadline(time.Now().Add(time.Second))
		json.NewEncoder(conn).Encode(m.localSnapshot())
		conn.Close()
	}
}

func liveStatus(dir string) (statusReport, error) {
	s := statusReport{LogLevel: "unknown"} // Older services omit log_level.
	conn, err := net.DialTimeout("unix", filepath.Join(dir, "status.sock"), 2*time.Second)
	if errors.Is(err, os.ErrPermission) {
		return s, errors.New("status access denied; run as root or the lanhibp service user")
	}
	if err != nil {
		return s, fmt.Errorf("live status unavailable; check that lanhibp 1.3.0 or later is running and --data is correct: %w", err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err = json.NewDecoder(io.LimitReader(conn, 16384)).Decode(&s); err != nil {
		return s, fmt.Errorf("reading local status: %w", err)
	}
	return s, nil
}

func readStatus(dir string, out io.Writer) error {
	s, err := liveStatus(dir)
	if err != nil {
		return err
	}
	return s.print(out)
}

func (s statusReport) print(out io.Writer) error {
	phase, ready := "Initial download", "no"
	last := "never"
	if s.Ready {
		phase, ready = "Refresh", "yes"
		last = s.Completed.UTC().Format(time.RFC3339)
	}
	count := s.Next
	schedule := ""
	if !s.Resume.IsZero() || s.Failures > 0 {
		if s.Ready && s.Next == 0 && s.Failures == 0 {
			phase = "Idle between refreshes"
			count = s.Total
			schedule = "Next refresh:  " + s.Resume.UTC().Format(time.RFC3339) + "\n"
		} else {
			phase += " (paused)"
			schedule = fmt.Sprintf("Retry after:   %s\nFailures:      %d\n", s.Resume.UTC().Format(time.RFC3339), s.Failures)
		}
	}
	eventTime := func(at *time.Time) string {
		if at == nil {
			return "never"
		}
		return at.UTC().Format(time.RFC3339)
	}
	eventSource := func(at *time.Time, ip *netip.Addr) string {
		if ip == nil {
			return eventTime(at)
		}
		return eventTime(at) + " from " + ip.String()
	}
	eta := "unknown"
	if s.ETA != nil {
		eta = (time.Duration(*s.ETA) * time.Second).String()
	}
	scan := "Startup scan:  Listing filter files | 0.00 files/s | ETA unknown\n"
	if !s.Scanning || s.ScanTotal > 0 {
		left := "unknown"
		if s.ScanETA != nil {
			left = (time.Duration(*s.ScanETA) * time.Second).String()
		}
		scan = fmt.Sprintf("Startup scan:  %.2f%% (%d/%d files) | %.2f files/s | ETA %s\n", s.ScanPercent, s.ScanDone, s.ScanTotal, s.ScanRate, left)
	}
	note := ""
	if s.Scanning {
		note = " (scanning, partial)"
	}
	if s.Invalid > 0 {
		note += fmt.Sprintf(" (%d invalid/unreadable)", s.Invalid)
	}
	width := fmt.Sprintf("%d-bit", s.FilterBits)
	if s.Pending > 0 {
		width += fmt.Sprintf(" (%d ranges awaiting conversion)", s.Pending)
	}
	db := scan + fmt.Sprintf("Database:      %.3f GiB (%d bytes)%s\nHashes:        %d%s\nFilter target: %s\n", float64(s.Bytes)/(1<<30), s.Bytes, note, s.Hashes, note, width)
	_, err := fmt.Fprintf(out, "lanhibp %s\nLog level:     %s\nUptime:        %s\nSync:          %s\nReady:         %s\nLookups since start:  %d\nAverage lookups/s:    %.5g\nLookups/s (last 60s): %.5g\nPeak lookups/s:       %d\nPeak recorded at:     %s\nLast lookup:          %s\nPositive matches:     %d (%.2f%%)\nLast positive match:  %s\n%sProgress:      %.2f%% (%d/%d ranges)\nRate:          %.2f ranges/s (limit %d/s)\nDownload:      %.3f MiB/s\nRemaining:     %s\nLast complete: %s\n%s", s.Version, s.LogLevel, time.Duration(s.Uptime)*time.Second, phase, ready, s.Lookups, s.LookupsPerSecond, s.RecentRate, s.PeakRate, eventTime(s.PeakAt), eventSource(s.LastLookupAt, s.LastLookupIP), s.Matches, s.MatchPercent, eventSource(s.LastPositiveMatchAt, s.LastPositiveMatchIP), db, s.Percent, count, s.Total, s.Rate, s.Limit, s.Payload, eta, last, schedule)
	return err
}
