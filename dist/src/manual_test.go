package main

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestManualUpdate(t *testing.T) {
	root := t.TempDir()
	for _, scenario := range []string{"idle", "retry", "upstream wait", "initial"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			requests := make(chan string, 4)
			dir, err := os.MkdirTemp(root, "u")
			if err != nil {
				t.Fatal(err)
			}
			m := mirror{dir: dir, manual: make(chan chan error), client: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				requests <- r.URL.Path
				<-r.Context().Done()
				return nil, r.Context().Err()
			})}}
			now := time.Now().UTC()
			s := progress{Completed: now.Add(-time.Hour), Resume: now.Add(24 * time.Hour)}
			switch scenario {
			case "retry":
				s.Failures = 1
				s.Next = 10
			case "upstream wait":
				s.RetryUntil = now.Add(time.Minute)
			case "initial":
				s = progress{}
			}
			if err := m.checkpoint(s); err != nil {
				t.Fatal(err)
			}
			l, err := m.listenLocal("update.sock")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			go m.serveUpdates(ctx, l)
			done := make(chan error, 1)
			go func() {
				done <- m.run(ctx, config{InitialWorkers: 1, InitialRate: 5, RefreshWorkers: 1, Rate: 10, Days: 7})
			}()
			defer func() {
				cancel()
				if err := <-done; err != nil {
					t.Error(err)
				}
			}()
			var output bytes.Buffer
			run := func() error { return start([]string{"--update", "--config", "missing", "--data", m.dir}, &output) }
			if scenario == "idle" {
				if err := run(); err != nil || !strings.Contains(output.String(), "refresh started") {
					t.Fatal(err, output.String())
				}
				restored := mirror{dir: m.dir}
				if err := restored.restore(); err != nil || !restored.status.Load().Resume.IsZero() || !restored.status.Load().Completed.Equal(s.Completed) {
					t.Fatal("manual refresh not checkpointed")
				}
			}
			if scenario == "idle" || scenario == "initial" {
				select {
				case path := <-requests:
					if path != "/range/00000" {
						t.Fatal(path)
					}
				case <-ctx.Done():
					t.Fatal("scheduler did not start")
				}
				if err := run(); err == nil || !strings.Contains(err.Error(), "already in progress") {
					t.Fatal(err)
				}
			} else {
				if err := run(); err == nil || !strings.Contains(err.Error(), "paused") {
					t.Fatal(err)
				}
				if *m.status.Load() != s {
					t.Fatal("changed backoff")
				}
			}
			if len(requests) != 0 {
				t.Fatal("unexpected download")
			}
		})
	}
}

func TestUpdateWithoutService(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	var output bytes.Buffer
	if err := start([]string{"--update", "--data", dir}, &output); err == nil {
		t.Fatal("unexpected success")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("started service")
	}
}
