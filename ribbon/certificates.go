package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

type letsEncrypt struct {
	Domain  string `json:"domain"`
	Email   string `json:"email"`
	Agree   bool   `json:"agree_tos"`
	Staging bool   `json:"staging"`
}

type certificates struct {
	current atomic.Pointer[tls.Certificate]
	options letsEncrypt
	dir     string
	issue   func(context.Context, []string) error
}

func (o letsEncrypt) validate() error {
	if !o.Agree || !strings.Contains(o.Email, "@") {
		return errors.New("letsencrypt requires email and explicit agree_tos")
	}
	if len(o.Domain) > 253 || !strings.Contains(o.Domain, ".") {
		return errors.New("expected DNS hostname")
	}
	if _, err := netip.ParseAddr(o.Domain); err == nil {
		return errors.New("expected DNS hostname")
	}
	label := regexp.MustCompile("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$")
	for _, v := range strings.Split(o.Domain, ".") {
		if !label.MatchString(v) {
			return errors.New("expected lowercase DNS hostname")
		}
	}
	return nil
}

func (c *certificates) args() []string {
	o := c.options

	server := "https://acme-v02.api.letsencrypt.org/directory"
	if o.Staging {
		server = "https://acme-staging-v02.api.letsencrypt.org/directory"
	}
	args := []string{"certonly", "--non-interactive", "--agree-tos", "--keep-until-expiring", "--server", server,
		"--email", o.Email, "--cert-name", o.Domain, "--domains", o.Domain,
		"--config-dir", c.dir, "--work-dir", filepath.Join(c.dir, "work"), "--logs-dir", filepath.Join(c.dir, "logs"),
		"--webroot", "--webroot-path", filepath.Join(c.dir, "webroot"), "--preferred-challenges", "http"}
	return args
}

var challengePath = regexp.MustCompile("^/\\.well-known/acme-challenge/([a-zA-Z0-9_-]{1,255})$")

func challengeHandler(root string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		match := challengePath.FindStringSubmatch(r.URL.Path)
		if r.Method != "GET" || match == nil || r.URL.RawQuery != "" {
			setOutcome(w, "not_found")
			http.NotFound(w, r)
			return
		}
		token, err := os.ReadFile(filepath.Join(root, ".well-known", "acme-challenge", match[1]))
		if err != nil {
			setOutcome(w, "not_found")
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Cache-Control", "no-store")
		setOutcome(w, "challenge_served")
		w.Write(token)
	})
}

func (c *certificates) certbot(ctx context.Context, args []string) error {
	root := filepath.Join(c.dir, "webroot")
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	l, err := net.Listen("tcp", ":80")
	if err != nil {
		return err
	}
	srv := http.Server{Handler: challengeHandler(root), ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8192}
	journal.logConnections(&srv, "http01")
	go func() {
		if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
			journal.err.Printf("HTTP-01 listener: %v", err)
		}
	}()
	defer srv.Close()
	journal.info.Print("HTTP-01 challenge listener active on port 80 during Certbot check")

	cmd := exec.CommandContext(ctx, "/usr/bin/certbot", args...)
	// Certbot writes its detailed log in the private state directory.
	return cmd.Run()
}
func (c *certificates) load() error {
	dir := filepath.Join(c.dir, "live", c.options.Domain)
	pair, err := tls.LoadX509KeyPair(filepath.Join(dir, "fullchain.pem"), filepath.Join(dir, "privkey.pem"))
	if err != nil {
		return err
	}
	leaf := pair.Leaf
	if leaf == nil || time.Now().Before(leaf.NotBefore) || !time.Now().Before(leaf.NotAfter) {
		return errors.New("certificate not currently valid")
	}
	if err = leaf.VerifyHostname(c.options.Domain); err != nil {
		return err
	}
	c.current.Store(&pair)
	return nil
}
func (c *certificates) refresh(ctx context.Context) error {
	timeout, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	if err := c.issue(timeout, c.args()); err != nil {
		return fmt.Errorf("certbot: %w (see %s/logs)", err, c.dir)
	}
	return c.load()
}
func (c *certificates) maintain(ctx context.Context) {
	delay := 12 * time.Hour
	if time.Until(c.current.Load().Leaf.NotAfter) < 24*time.Hour {
		delay = 0
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
			delay = 12 * time.Hour
		}
		if err := c.refresh(ctx); err != nil {
			journal.err.Printf("certificate renewal check failed, keeping current certificate: %v", err)
		} else {
			journal.info.Printf("TLS certificate valid until %s", c.current.Load().Leaf.NotAfter)
		}
	}
}
func (c *certificates) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return c.current.Load(), nil
}

func setupTLS(ctx context.Context, c config, dir string) (*tls.Config, error) {
	tc := &tls.Config{MinVersion: tls.VersionTLS12}
	if c.ACME == nil {
		pair, err := tls.LoadX509KeyPair(c.Cert, c.Key)
		if err != nil {
			return nil, err
		}
		tc.Certificates = []tls.Certificate{pair}
		return tc, nil
	}
	if c.Cert != "" || c.Key != "" {
		return nil, errors.New("choose letsencrypt or manual certificate files")
	}
	o := *c.ACME
	if err := o.validate(); err != nil {
		return nil, err
	}
	name := "letsencrypt"
	if o.Staging {
		name += "-staging"
	}
	manager := &certificates{options: o, dir: filepath.Join(dir, name)}
	manager.issue = manager.certbot
	if err := os.MkdirAll(manager.dir, 0700); err != nil {
		return nil, err
	}
	if err := manager.load(); err != nil {
		for {
			err = manager.refresh(ctx)
			if err == nil {
				break
			}
			journal.err.Printf("certificate acquisition failed: %v; retrying in one hour", err)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Hour):
			}
		}
	}
	journal.info.Printf("managed TLS certificate for %s valid until %s", o.Domain, manager.current.Load().Leaf.NotAfter)
	tc.GetCertificate = manager.get
	go manager.maintain(ctx)
	return tc, nil
}
