package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

const version = "1.24.0"

type config struct {
	LogLevel       logLevel     `json:"log_level"`
	FilterBits     int          `json:"filter_bits"`
	ACME           *letsEncrypt `json:"letsencrypt"`
	Listen         string       `json:"listen"`
	Allow          []string     `json:"allow"`
	Cert           string       `json:"certificate"`
	Key            string       `json:"private_key"`
	InitialWorkers int          `json:"initial_concurrency"`
	InitialRate    int          `json:"initial_requests_per_second"`
	RefreshWorkers int          `json:"refresh_concurrency"`
	Rate           int          `json:"requests_per_second"`
	Days           int          `json:"refresh_days"`
}
type acl []netip.Prefix

func rules(entries []string) (acl, error) {
	var a acl
	for _, v := range entries {
		if ip, e := netip.ParseAddr(v); e == nil && ip.Zone() == "" {
			ip = ip.Unmap()
			a = append(a, netip.PrefixFrom(ip, ip.BitLen()))
			continue
		}
		p, e := netip.ParsePrefix(v)
		if e != nil || p.Addr().Is4In6() {
			return nil, errors.New("invalid allowlist address or CIDR: " + v)
		}
		a = append(a, p.Masked())
	}
	return a, nil
}
func (a acl) allowedPeer(remote string) netip.Addr {
	peer, e := netip.ParseAddrPort(remote)
	if e != nil {
		return netip.Addr{}
	}
	addr := peer.Addr().Unmap().WithZone("")
	for _, p := range a {
		if p.Contains(addr) {
			return addr
		}
	}
	return netip.Addr{}
}
func (m *mirror) handler(a acl) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		send := func(code int, result any) { w.WriteHeader(code); json.NewEncoder(w).Encode(result) }
		fail := func(code int, msg string) { setOutcome(w, msg); send(code, map[string]string{"error": msg}) }
		peer := a.allowedPeer(r.RemoteAddr)
		if !peer.IsValid() {
			fail(403, "forbidden")
			return
		}
		if r.URL.RawQuery != "" {
			fail(400, "query_not_allowed")
			return
		}
		switch r.URL.Path {
		case "/v1/status":
			if r.Method != "GET" {
				w.Header().Set("Allow", "GET")
				fail(405, "method_not_allowed")
				return
			}
			setOutcome(w, "status")
			send(200, m.snapshot())
		case "/v1/check":
			if r.Method != "POST" {
				w.Header().Set("Allow", "POST")
				fail(405, "method_not_allowed")
				return
			}
			typ, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if e != nil || typ != "text/plain" {
				fail(415, "expected_text_plain")
				return
			}
			b, e := io.ReadAll(io.LimitReader(r.Body, 41))
			var k key
			if e != nil || len(b) != 40 {
				fail(400, "invalid_sha1")
				return
			}
			if _, e = hex.Decode(k[:], b); e != nil {
				fail(400, "invalid_sha1")
				return
			}
			if m.status.Load().Completed.IsZero() {
				fail(503, "initial_sync")
				return
			}
			f, e := load(m.dir, k.prefix())
			if e != nil {
				fail(503, "range_unavailable")
				return
			}
			matched := f.has(k)
			m.lookups.record(m.started, matched, peer)
			if matched {
				setOutcome(w, "positive_match")
			} else {
				setOutcome(w, "no_match")
			}
			send(200, map[string]bool{"possibly_pwned": matched})
		default:
			fail(404, "not_found")
		}
	})
}

func start(args []string, stdout io.Writer) error {
	started := time.Now()
	flags := flag.NewFlagSet("lanhibp", flag.ExitOnError)
	help := flags.Bool("help", false, "Show this help and exit.")
	flags.BoolVar(help, "h", false, "Alias for --help.")
	checkUpgrade := flags.Bool("check-upgrade", false, "Check GitHub for a newer version without installing it.")
	upgrade := flags.Bool("upgrade", false, "Install a newer build from GitHub and restart the service (root).")
	update := flags.Bool("update", false, "Ask the running service to refresh the password database now.")
	showStatus := flags.Bool("status", false, "Show live sync progress, download rate and time remaining.")
	showVersion := flags.Bool("version", false, "Print the installed version and exit.")
	path := flags.String("config", "/etc/lanhibp/config.json", "Read service settings from this JSON `file`.")
	dir := flags.String("data", "/var/lib/lanhibp", "Use this `directory` for database filters, state and sockets.")
	flags.Usage = func() { printHelp(flags, flags.Output()) }
	flags.Parse(args)
	if *help {
		return printHelp(flags, stdout)
	}
	if *checkUpgrade {
		if *upgrade || *update || *showStatus || *showVersion || flags.NArg() != 0 {
			return errors.New("use --check-upgrade alone")
		}
		return releaseSource(fetchGitHub).checkUpgrade(stdout)
	}
	if *upgrade {
		if *update || *showStatus || *showVersion || flags.NArg() != 0 {
			return errors.New("use --upgrade alone, optionally with --data")
		}
		return upgradeService(*dir, stdout)
	}
	if *update {
		if *showStatus || *showVersion {
			return errors.New("--update cannot be combined with --version or --status")
		}
		return requestUpdate(*dir, stdout)
	}
	if *showVersion {
		_, err := fmt.Fprintln(stdout, "lanhibp", version)
		return err
	}
	if *showStatus {
		return readStatus(*dir, stdout)
	}
	in, e := os.Open(*path)
	if e != nil {
		return e
	}
	defer in.Close()
	c := config{LogLevel: logInfo, FilterBits: 32, InitialWorkers: 8, InitialRate: 50, RefreshWorkers: 8, Rate: 50}
	dec := json.NewDecoder(in)
	dec.DisallowUnknownFields()
	e = dec.Decode(&c)
	configureJournal(c.LogLevel)
	if e != nil {
		return e
	}
	journal.startup()
	if !validWidth(c.FilterBits) {
		return errors.New("filter_bits must be 16, 24 or 32")
	}
	if dec.Decode(new(any)) != io.EOF || c.InitialWorkers < 1 || c.InitialWorkers > 32 || c.InitialRate < 1 || c.InitialRate > 100 || c.RefreshWorkers < 1 || c.RefreshWorkers > 32 || c.Rate < 1 || c.Rate > 100 || c.Days < 1 || c.Days > 365 || c.Listen == "" {
		return errors.New("invalid configuration")
	}
	journal.debug.Printf("filter_bits=%d initial_workers=%d initial_limit=%d/s refresh_workers=%d refresh_limit=%d/s refresh_days=%d", c.FilterBits, c.InitialWorkers, c.InitialRate, c.RefreshWorkers, c.Rate, c.Days)
	a, e := rules(c.Allow)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(*dir, 0700); e != nil {
		return e
	}
	lock, e := os.OpenFile(filepath.Join(*dir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return e
	}
	defer lock.Close()
	if e = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		return e
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = max(c.InitialWorkers, c.RefreshWorkers)
	transport.MaxConnsPerHost = max(c.InitialWorkers, c.RefreshWorkers)
	m := mirror{started: started, dir: *dir, width: c.FilterBits, manual: make(chan chan error), initialRate: c.InitialRate, refreshRate: c.Rate, client: &http.Client{Transport: transport, Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	m.db.stats.Scanning = true
	if e = m.restore(); e != nil {
		return e
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	tlsConfig, e := setupTLS(ctx, c, *dir)
	if e != nil {
		return e
	}
	l, e := net.Listen("tcp", c.Listen)
	if e != nil {
		return e
	}
	local, err := m.listenLocal("status.sock")
	if err != nil {
		journal.err.Printf("local status unavailable: %v", err)
	} else {
		defer local.Close()
		go m.serveStatus(local)
	}
	control, err := m.listenLocal("update.sock")
	if err != nil {
		journal.err.Printf("manual update unavailable: %v", err)
	} else {
		defer control.Close()
		go m.serveUpdates(ctx, control)
	}
	srv := http.Server{Handler: m.handler(a), TLSConfig: tlsConfig,
		ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}

	journal.logConnections(&srv, "api")
	done := make(chan error, 1)
	go m.scanDatabase(ctx)
	go func() { done <- m.run(ctx, c) }()
	web := make(chan error, 1)
	go func() { web <- srv.ServeTLS(l, "", "") }()
	journal.info.Printf("listening on %s", l.Addr())
	select {
	case e = <-web:
		cancel()
		return errors.Join(e, <-done)
	case e = <-done:
		stop, release := context.WithTimeout(context.Background(), 10*time.Second)
		defer release()
		return errors.Join(e, srv.Shutdown(stop))
	}
}
func main() {
	if e := start(os.Args[1:], os.Stdout); e != nil {
		journal.err.Fatal(e)
	}
}
