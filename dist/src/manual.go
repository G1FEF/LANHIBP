package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Only the ordinary delay between completed sweeps may be skipped.
func (s progress) canUpdate(now time.Time) error {
	until := s.RetryUntil
	if s.Failures != 0 || s.Next != 0 || s.Completed.IsZero() {
		until = later(until, s.Resume)
	}
	if until.After(now) {
		return fmt.Errorf("sync paused until %s; retry delay remains in effect", until.UTC().Format(time.RFC3339))
	}
	if s.Completed.IsZero() || s.Next != 0 || s.Failures != 0 || !s.Resume.After(now) {
		return errors.New("database sync already in progress or due; use --status")
	}
	return nil
}

// Use a separate local socket so status readers cannot trigger a refresh.
func (m *mirror) serveUpdates(ctx context.Context, l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				journal.err.Printf("update listener: %v", err)
			}
			return
		}
		c.SetDeadline(time.Now().Add(4 * time.Second))
		if err = m.handleUpdate(ctx, c); err != nil {
			fmt.Fprintln(c, "error:", err)
		} else {
			fmt.Fprintln(c, "ok")
		}
		c.Close()
	}
}

func (m *mirror) handleUpdate(ctx context.Context, c net.Conn) error {
	var cmd [7]byte
	if _, err := io.ReadFull(c, cmd[:]); err != nil || string(cmd[:]) != "update\n" {
		return errors.New("expected update command")
	}
	reply := make(chan error, 1)
	wait, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	select {
	case m.manual <- reply:
	case <-wait.Done():
		return wait.Err()
	}
	select {
	case err := <-reply:
		return err
	case <-wait.Done():
		return errors.New("confirmation unavailable; check --status")
	}
}

func requestUpdate(dir string, out io.Writer) error {
	conn, err := net.DialTimeout("unix", filepath.Join(dir, "update.sock"), 2*time.Second)
	if errors.Is(err, os.ErrPermission) {
		return errors.New("update access denied; run as root or the lanhibp service user")
	}
	if err != nil {
		return fmt.Errorf("update unavailable; check that lanhibp 1.4.0 or later is running and --data is correct: %w", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err = io.WriteString(conn, "update\n"); err != nil {
		return err
	}
	b, err := io.ReadAll(io.LimitReader(conn, 1024))
	if err != nil {
		return err
	}
	if strings.HasPrefix(string(b), "error: ") {
		return errors.New(strings.TrimSpace(string(b[7:])))
	}
	if string(b) != "ok\n" {
		return errors.New("missing update confirmation; check --status")
	}
	_, err = fmt.Fprintln(out, "Database refresh started. Check progress with lanhibp --status.")
	return err
}
