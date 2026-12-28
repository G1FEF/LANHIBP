package main

import (
	"math"
	"time"
)

type sweepLog struct {
	m      *mirror
	phase  string
	last   time.Time
	cursor int
	bytes  uint64
}

func (m *mirror) newLog(s progress, now time.Time) *sweepLog {
	phase := "refresh"
	if s.Completed.IsZero() {
		phase = "initial"
	}
	return &sweepLog{m, phase, now, s.Next, m.bodyBytes.Load()}
}

func (l *sweepLog) report(now time.Time, event string, next int, resume time.Time) {
	elapsed := now.Sub(l.last).Seconds()
	n := l.m.bodyBytes.Load()
	var rate, mib float64
	if elapsed > 0 {
		rate = float64(next-l.cursor) / elapsed
		mib = float64(n-l.bytes) / (1 << 20) / elapsed
	}
	l.m.sample.Store(&rates{rate, mib})
	eta := "unknown"
	if next == total {
		eta = "0s"
	} else if event == "running" && rate > 0 {
		eta = (time.Duration(math.Ceil(float64(total-next)/rate)) * time.Second).String()
	}
	extra := ""
	if !resume.IsZero() {
		extra = " resume_at=" + resume.UTC().Format(time.RFC3339)
	}
	// Truncate to avoid reporting 100% while the last prefixes are outstanding.
	percent := percentage(next)
	journal.debug.Printf("%s phase=%s state=%s progress=%d/%d (%.2f%%) rate=%.2f ranges/s payload=%.3f MiB/s eta=%s%s\n",
		now.UTC().Format(time.RFC3339), l.phase, event, next, total, percent, rate, mib, eta, extra)
	l.last, l.cursor, l.bytes = now, next, n
}

type rates struct{ ranges, payload float64 }

func percentage(next int) float64 { return float64(next*10000/total) / 100 }

type metrics struct {
	Limit   int     `json:"effective_limit_rps"`
	Percent float64 `json:"percent_complete"`
	Rate    float64 `json:"ranges_per_second"`
	Payload float64 `json:"download_mib_per_second"`
	ETA     *int64  `json:"eta_seconds"`
}

func (m *mirror) metrics(s progress) metrics {
	ceiling := m.refreshRate
	if s.Completed.IsZero() {
		ceiling = m.initialRate
	}
	v := metrics{Percent: percentage(s.Next), Limit: s.rate(ceiling)}
	if s.Failures > 0 || !s.Resume.IsZero() {
		if s.Failures == 0 && !s.Completed.IsZero() && s.Next == 0 {
			v.Percent = 100
			v.ETA = new(int64)
		}
		return v
	}
	r := m.sample.Load()
	if r != nil && r.ranges > 0 {
		v.Rate = math.Round(r.ranges*100) / 100
		seconds := int64(math.Ceil(float64(total-s.Next) / r.ranges))
		v.ETA = &seconds
	}
	if r != nil {
		v.Payload = math.Round(r.payload*1000) / 1000
	}
	return v
}

func (m *mirror) logScanTicks(ticks <-chan time.Time, finished <-chan struct{}) {
	for {
		select {
		case now := <-ticks:
			m.logScan(now, false)
		case <-finished:
			m.logScan(time.Now(), true)
			return
		}
	}
}

func (m *mirror) logScan(now time.Time, final bool) {
	m.db.mu.Lock()
	s := m.db.snapshot(now)
	rate := s.ScanRate
	if !s.Scanning {
		rate = m.db.scanRate(now)
	}
	m.db.mu.Unlock()
	if !final && !s.Scanning {
		return
	}

	state := "running"
	switch {
	case !s.Scanning:
		state = "completed"
	case final:
		state = "stopped"
	case s.ScanTotal == 0:
		state = "listing"
	}
	eta := "unknown"
	if s.ScanETA != nil {
		eta = (time.Duration(*s.ScanETA) * time.Second).String()
	}
	journal.debug.Printf("%s phase=scan state=%s progress=%d/%d (%.2f%%) rate=%.2f files/s eta=%s invalid=%d\n",
		now.UTC().Format(time.RFC3339), state, s.ScanDone, s.ScanTotal, s.ScanPercent, rate, eta, s.Invalid)
}
