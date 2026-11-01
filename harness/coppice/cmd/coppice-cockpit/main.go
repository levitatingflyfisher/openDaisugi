// Command coppice-cockpit serves the live local Agent Bus (HTTP + SSE),
// live Phone Steward execution engine, and embedded modular command UI.
package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	_ "github.com/opendaisugi/coppice/internal/adapters/all"
	"github.com/opendaisugi/coppice/internal/cockpit"
	"github.com/opendaisugi/coppice/internal/web"
)

var tailscaleOnlyPrefixes = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("fd7a:115c:a1e0::/48"),
}

type cliConfig struct {
	addr              string
	token             string
	qr                bool
	tailscale            bool
	bindTailscaleHTTP    bool
	tailscaleAutoSession bool
	pulsePath         string
	siteCheckinPath   string
	trellisDir        string
	reposDir          string
	stateDir          string
	stewardBackend    string
	poll              time.Duration
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	cfg, err := parseFlags(args, stderr)
	if err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	if cfg.tailscale && cfg.bindTailscaleHTTP {
		fmt.Fprintf(stderr, "coppice-cockpit: --tailscale and --bind-tailscale-http are mutually exclusive\n")
		return 2
	}
	if cfg.tailscaleAutoSession && !cfg.tailscale && !cfg.bindTailscaleHTTP {
		fmt.Fprintf(stderr, "coppice-cockpit: --tailscale-auto-session requires --tailscale or --bind-tailscale-http\n")
		return 2
	}

	listenAddr := cfg.addr
	pairingHost := ""
	scheme := "http"
	var tlsCfg *tls.Config

	switch {
	case cfg.tailscale:
		ts, err := web.ReadTailscale()
		if err != nil {
			fmt.Fprintf(stderr, "coppice-cockpit: %s\n", rewriteTailscaleHint(err.Error()))
			return 1
		}
		_, port, err := net.SplitHostPort(listenAddr)
		if err != nil {
			fmt.Fprintf(stderr, "coppice-cockpit: invalid --addr %q: %v\n", listenAddr, err)
			return 2
		}
		listenAddr = net.JoinHostPort(ts.IPs[0], port)
		pairingHost = ts.Name
		if pairingHost == "" {
			pairingHost = ts.IPs[0]
		}
		if cfg.token == "" {
			cfg.token = generateToken()
		}
		certDir := tailscaleCertDir()
		certFile := filepath.Join(certDir, ts.Name+".crt")
		keyFile := filepath.Join(certDir, ts.Name+".key")
		if _, err := web.EnsureCert(ts.Name, certFile, keyFile, time.Now()); err != nil {
			fmt.Fprintf(stderr, "coppice-cockpit: %s\n", rewriteTailscaleHint(err.Error()))
			return 1
		}
		reloader, err := web.NewCertReloader(certFile, keyFile)
		if err != nil {
			fmt.Fprintf(stderr, "coppice-cockpit: load tailscale cert: %v\n", err)
			return 1
		}
		tlsCfg = &tls.Config{
			MinVersion:     tls.VersionTLS12,
			GetCertificate: reloader.GetCertificate,
		}
		scheme = "https"

	case cfg.bindTailscaleHTTP:
		host, port, err := net.SplitHostPort(listenAddr)
		if err != nil {
			fmt.Fprintf(stderr, "coppice-cockpit: invalid --addr %q: %v\n", listenAddr, err)
			return 2
		}
		if host == "" || isLoopbackHost(host) {
			ts, err := web.ReadTailscale()
			if err != nil {
				fmt.Fprintf(stderr, "coppice-cockpit: --bind-tailscale-http requires a Tailscale 100.64.0.0/10 IP or running tailscaled: %v\n", err)
				return 1
			}
			host = ts.IPs[0]
		}
		if !isTailscaleOnlyIP(host) {
			fmt.Fprintf(stderr, "coppice-cockpit: refusing --bind-tailscale-http on non-Tailscale address %q (strictly restricted to 100.64.0.0/10 or fd7a:115c:a1e0::/48)\n", host)
			return 2
		}
		listenAddr = net.JoinHostPort(host, port)
		pairingHost = host
		scheme = "http"
		if cfg.token == "" {
			cfg.token = generateToken()
		}

	default:
		host, _, err := net.SplitHostPort(listenAddr)
		if err != nil {
			fmt.Fprintf(stderr, "coppice-cockpit: invalid --addr %q: %v\n", listenAddr, err)
			return 2
		}
		if !isLoopbackHost(host) {
			fmt.Fprintf(stderr, "coppice-cockpit: refusing non-loopback --addr %q without --tailscale or --bind-tailscale-http\n", listenAddr)
			return 2
		}
	}

	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		fmt.Fprintf(stderr, "coppice-cockpit: listen %s: %v\n", listenAddr, err)
		return 1
	}
	defer ln.Close()
	if tlsCfg != nil {
		ln = tls.NewListener(ln, tlsCfg)
	}

	boundAddr := ln.Addr().String()
	_, boundPort, _ := net.SplitHostPort(boundAddr)
	if pairingHost == "" {
		pairingHost = "127.0.0.1"
	}

	// Never expose the secret Bearer token in public /api/state, /api/events, or /api/qr.svg;
	// only print the tokenized pairing URL + QR when explicitly requested via --qr or --tailscale.
	publicPairingURL := buildPairingURL(scheme, pairingHost, boundPort, "")
	terminalPairingURL := buildPairingURL(scheme, pairingHost, boundPort, cfg.token)

	var runner cockpit.StewardRunner
	defaultBackend := cfg.stewardBackend
	if strings.EqualFold(cfg.stewardBackend, "mock") || os.Getenv("COPPICE_STEWARD_MOCK") == "1" {
		runner = cockpit.MockStewardRunner{Delay: 20 * time.Millisecond}
		defaultBackend = "auto"
	} else {
		runner = cockpit.NewExecStewardRunner()
	}

	collector := cockpit.NewCollector(cockpit.CollectorConfig{
		PulsePath:       cfg.pulsePath,
		SiteCheckinPath: cfg.siteCheckinPath,
		TrellisDir:      cfg.trellisDir,
		ReposDir:        cfg.reposDir,
	})
	srv := cockpit.NewServer(cockpit.ServerConfig{
		Collector:      collector,
		StewardRunner:  runner,
		StateDir:       cfg.stateDir,
		DefaultBackend: defaultBackend,
		Token:          cfg.token,
		PollInterval:   cfg.poll,
		PairingURL:     publicPairingURL,
		Tailscale:            cfg.tailscale,
		TailscaleHTTP:        cfg.bindTailscaleHTTP,
		TailscaleAutoSession: cfg.tailscaleAutoSession,
	})
	defer srv.Close()

	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	// Register signal handlers and begin serving BEFORE printing the readiness banner
	// so callers that wait for the listening line never race SIGTERM/SIGINT.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	errCh := make(chan error, 1)
	go func() {
		if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
		close(errCh)
	}()

	fmt.Fprintf(stdout, "coppice-cockpit listening on %s://%s/\n", scheme, boundAddr)
	fmt.Fprintf(stdout, "  state   : %s://%s/api/state\n", scheme, boundAddr)
	fmt.Fprintf(stdout, "  events  : %s://%s/api/events\n", scheme, boundAddr)
	fmt.Fprintf(stdout, "  steward : %s://%s/api/steward\n", scheme, boundAddr)
	if cfg.token != "" {
		fmt.Fprintf(stdout, "  auth    : bearer token + HttpOnly session cookie enabled\n")
	}
	if cfg.qr || cfg.tailscale {
		fmt.Fprintf(stdout, "  pair    : %s\n", terminalPairingURL)
		cockpit.WriteTerminalQR(stdout, terminalPairingURL)
	}

	select {
	case <-sigCh:
		srv.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(ctx)
		return 0
	case err := <-errCh:
		if err != nil {
			fmt.Fprintf(stderr, "coppice-cockpit: server error: %v\n", err)
			return 1
		}
		return 0
	}
}

func parseFlags(args []string, stderr io.Writer) (cliConfig, error) {
	home, _ := os.UserHomeDir()
	defaultPulse := os.Getenv("COPPICE_PULSE_PATH")
	defaultSiteCheckin := os.Getenv("COPPICE_SITE_CHECKIN_PATH")
	defaultTrellis := os.Getenv("COPPICE_TRELLIS_DIR")
	defaultRepos := os.Getenv("COPPICE_REPOS_DIR")
	if defaultRepos == "" && home != "" {
		defaultRepos = filepath.Join(home, "code")
	}
	defaultState := os.Getenv("COPPICE_STATE_DIR")
	if defaultState == "" && home != "" {
		defaultState = filepath.Join(home, ".config", "coppice")
	}
	defaultBackend := strings.TrimSpace(os.Getenv("COPPICE_STEWARD_BACKEND"))
	if defaultBackend == "" {
		defaultBackend = "auto"
	}

	var cfg cliConfig
	fs := flag.NewFlagSet("coppice-cockpit", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&cfg.addr, "addr", "127.0.0.1:8787", "listen address (loopback only unless --tailscale or --bind-tailscale-http is set)")
	fs.StringVar(&cfg.token, "token", "", "optional bearer token (falls back to COPPICE_COCKPIT_TOKEN env)")
	fs.BoolVar(&cfg.qr, "qr", false, "print terminal pairing QR code on startup")
	fs.BoolVar(&cfg.tailscale, "tailscale", false, "bind to this host's Tailscale IP over HTTPS and enable phone pairing URL")
	fs.BoolVar(&cfg.bindTailscaleHTTP, "bind-tailscale-http", false, "bind plain HTTP strictly to a Tailscale 100.64.0.0/10 CGNAT interface (WireGuard-encrypted)")
	fs.BoolVar(&cfg.tailscaleAutoSession, "tailscale-auto-session", false, "mint HttpOnly SameSite=Strict session cookie on GET / for verified Tailscale WireGuard peers (1-tap phone launch)")
	fs.StringVar(&cfg.pulsePath, "pulse", defaultPulse, "path to optional pulse.json snapshot")
	fs.StringVar(&cfg.siteCheckinPath, "site-checkin", defaultSiteCheckin, "path to optional site-checkin.json health snapshot")
	fs.StringVar(&cfg.trellisDir, "trellis-dir", defaultTrellis, "optional directory containing Trellis .ohcourse primers")
	fs.StringVar(&cfg.reposDir, "repos-dir", defaultRepos, "optional directory containing local git repositories")
	fs.StringVar(&cfg.stateDir, "state-dir", defaultState, "directory for steward-history.jsonl persistence")
	fs.StringVar(&cfg.stewardBackend, "steward-backend", defaultBackend, "default steward backend (auto|agy|opencode|local|mock)")
	fs.DurationVar(&cfg.poll, "poll", 2*time.Second, "telemetry poll interval")

	if err := fs.Parse(args); err != nil {
		return cfg, err
	}
	tokenPassed := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "token" {
			tokenPassed = true
		}
	})
	cfg.token = strings.TrimSpace(cfg.token)
	if tokenPassed && cfg.token == "" {
		err := fmt.Errorf("coppice-cockpit: --token must not be empty or whitespace-only")
		fmt.Fprintln(stderr, err)
		return cfg, err
	}
	if !tokenPassed {
		cfg.token = strings.TrimSpace(os.Getenv("COPPICE_COCKPIT_TOKEN"))
	}
	return cfg, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// isTailscaleOnlyIP returns true strictly for Tailscale CGNAT (100.64.0.0/10)
// or Tailscale ULA IPv6 (fd7a:115c:a1e0::/48) addresses.
func isTailscaleOnlyIP(host string) bool {
	trimmed := strings.Trim(strings.TrimSpace(host), "[]")
	addr, err := netip.ParseAddr(trimmed)
	if err != nil || addr.Zone() != "" || addr.IsUnspecified() || addr.IsLoopback() {
		return false
	}
	addr = addr.Unmap()
	for _, p := range tailscaleOnlyPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func buildPairingURL(scheme, host, port, token string) string {
	u := url.URL{
		Scheme: scheme,
		Host:   net.JoinHostPort(host, port),
		Path:   "/",
	}
	if token != "" {
		q := url.Values{}
		q.Set("token", token)
		u.Fragment = q.Encode()
	}
	return u.String()
}

func tailscaleCertDir() string {
	if dir, err := os.UserCacheDir(); err == nil && dir != "" {
		return filepath.Join(dir, "opendaisugi", "coppice-cockpit", "tailscale")
	}
	return filepath.Join(os.TempDir(), "opendaisugi-coppice-cockpit-tailscale")
}

func rewriteTailscaleHint(msg string) string {
	return strings.ReplaceAll(msg, "coppice web serve --tls tailscale", "coppice-cockpit --tailscale")
}

func generateToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("coppice-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}
