package main

import (
	"errors"
	"fmt"
	"net/http"
	"time"
)

type upstreamStatus int

func (status upstreamStatus) Error() string { return fmt.Sprintf("upstream HTTP %d", status) }

func (r result) congestion(now time.Time) bool {
	var status upstreamStatus
	return r.retry.After(now) || errors.As(r.err, &status) && (status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable)
}

// A zero target means the operator's ceiling applies. Only the scheduler
// updates these fields. Both sweep modes share the same upstream.
type pacing struct {
	Target int `json:"adaptive_target_rps,omitempty"`
	Guard  int `json:"adaptive_guard_rps,omitempty"`
}

func (p pacing) rate(ceiling int) int {
	if p.Target <= 0 {
		return ceiling
	}
	return min(ceiling, p.Target)
}
func (p *pacing) reduce(ceiling int) {
	current := p.rate(ceiling)
	p.Target = max(1, current/2)
	p.Guard = max(1, current*9/10)
}

// Recover on successful responses only. Do not count idle time, retries,
// or time spent below the guard towards the longer observation interval.
func (p *pacing) recover(ceiling int, healthy time.Duration) bool {
	if p.Target == 0 || p.Target >= ceiling {
		return false
	}
	if p.Target < p.Guard {
		if healthy < time.Minute {
			return false
		}
		p.Target = min(ceiling, p.Guard, p.Target+max(1, p.Target/10))
	} else {
		if healthy < 30*time.Minute {
			return false
		}
		p.Target++
	}
	if p.Target == ceiling && ceiling > p.Guard {
		*p = pacing{}
	}
	return true
}
