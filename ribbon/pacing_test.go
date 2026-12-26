package main

import (
	"errors"
	"testing"
	"time"
)

func TestPacing(t *testing.T) {
	var p pacing
	if p.rate(50) != 50 {
		t.Fatal("initial ceiling")
	}
	p.reduce(50)
	if p.rate(50) != 25 || p.Guard != 45 || p.rate(5) != 5 {
		t.Fatal(p)
	}
	if p.recover(50, 59*time.Second) {
		t.Fatal("early recovery")
	}
	for _, want := range []int{27, 29, 31, 34, 37, 40, 44, 45} {
		if !p.recover(50, time.Minute) || p.rate(50) != want {
			t.Fatal(p, want)
		}
	}
	if p.recover(50, 29*time.Minute) {
		t.Fatal("ignored recovery guard")
	}
	for want := 46; want <= 50; want++ {
		if !p.recover(50, 30*time.Minute) || p.rate(50) != want {
			t.Fatal(p, want)
		}
	}
	if p != (pacing{}) || p.recover(50, time.Hour) {
		t.Fatal("exceeded ceiling")
	}
	for range 10 {
		p.reduce(50)
	}
	if p.rate(50) != 1 || p.recover(1, time.Hour) {
		t.Fatal("bad floor")
	}
	if !p.recover(50, 30*time.Minute) || p.rate(50) != 2 {
		t.Fatal("stuck at floor")
	}
}

func TestCongestionSignals(t *testing.T) {
	now := time.Now()
	for _, r := range []result{{err: upstreamStatus(429)}, {err: upstreamStatus(503)}, {retry: now.Add(time.Minute)}} {
		if !r.congestion(now) {
			t.Fatal("missed", r)
		}
	}
	for _, r := range []result{{err: errors.New("disk full")}, {err: upstreamStatus(404)}, {retry: now.Add(-time.Minute)}, {}} {
		if r.congestion(now) {
			t.Fatal("unrelated", r)
		}
	}
}

func TestAdaptiveStatus(t *testing.T) {
	m := mirror{initialRate: 50, refreshRate: 20}
	var s progress
	if m.metrics(s).Limit != 50 {
		t.Fatal("initial")
	}
	s.reduce(50)
	if m.metrics(s).Limit != 25 {
		t.Fatal("backoff")
	}
	s.Completed = time.Now()
	if m.metrics(s).Limit != 20 {
		t.Fatal("refresh ceiling")
	}
}
