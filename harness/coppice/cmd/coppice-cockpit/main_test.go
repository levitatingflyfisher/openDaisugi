package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestParseFlagsAndLoopbackGuard(t *testing.T) {
	t.Setenv("COPPICE_COCKPIT_TOKEN", "")
	var errBuf bytes.Buffer
	cfg, err := parseFlags([]string{"--addr", "127.0.0.1:0", "--token", "abc123", "--qr"}, &errBuf)
	if err != nil {
		t.Fatalf("parseFlags failed: %v", err)
	}
	if cfg.addr != "127.0.0.1:0" || cfg.token != "abc123" || !cfg.qr {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}

	if !isLoopbackHost("127.0.0.1") || !isLoopbackHost("::1") || !isLoopbackHost("localhost") || !isLoopbackHost("LOCALHOST") {
		t.Fatal("expected loopback hosts to pass")
	}
	if isLoopbackHost("0.0.0.0") || isLoopbackHost("192.168.1.5") {
		t.Fatal("expected non-loopback hosts to be rejected")
	}

	errBuf.Reset()
	if _, err := parseFlags([]string{"--token", "   "}, &errBuf); err == nil {
		t.Fatal("expected whitespace-only --token to fail")
	}
	if cfg.pulsePath != "" {
		t.Fatalf("expected empty opt-in default pulsePath, got %q", cfg.pulsePath)
	}

	var outBuf bytes.Buffer
	errBuf.Reset()
	code := run([]string{"--addr", "0.0.0.0:8787"}, &outBuf, &errBuf)
	if code != 2 {
		t.Fatalf("expected exit 2 for non-loopback bind, got %d", code)
	}
	if !strings.Contains(errBuf.String(), "refusing non-loopback") {
		t.Fatalf("expected refusal message, got %q", errBuf.String())
	}
}

func TestTailscaleHTTPBindGuardAndEnvToken(t *testing.T) {
	// Strict CGNAT 100.64.0.0/10 and Tailscale ULA IPv6 validation.
	allowed := []string{"100.64.0.1", "100.64.0.10", "100.127.255.254", "fd7a:115c:a1e0::1"}
	for _, ip := range allowed {
		if !isTailscaleOnlyIP(ip) {
			t.Fatalf("expected Tailscale IP %q to be allowed", ip)
		}
	}

	rejected := []string{"", "0.0.0.0", "127.0.0.1", "::1", "192.168.1.10", "10.0.0.5", "8.8.8.8", "100.63.255.255", "100.128.0.1", "example.com"}
	for _, ip := range rejected {
		if isTailscaleOnlyIP(ip) {
			t.Fatalf("expected non-Tailscale address %q to be rejected", ip)
		}
	}

	// Refuse --bind-tailscale-http on LAN IP
	var outBuf, errBuf bytes.Buffer
	code := run([]string{"--bind-tailscale-http", "--addr", "192.168.1.5:8091"}, &outBuf, &errBuf)
	if code != 2 || !strings.Contains(errBuf.String(), "non-Tailscale address") {
		t.Fatalf("expected exit 2 refusal for LAN IP, got code=%d stderr=%q", code, errBuf.String())
	}

	// Refuse --bind-tailscale-http on 0.0.0.0
	errBuf.Reset()
	code = run([]string{"--bind-tailscale-http", "--addr", "0.0.0.0:8091"}, &outBuf, &errBuf)
	if code != 2 || !strings.Contains(errBuf.String(), "non-Tailscale address") {
		t.Fatalf("expected exit 2 refusal for 0.0.0.0, got code=%d stderr=%q", code, errBuf.String())
	}

	// Mutual exclusion between --tailscale and --bind-tailscale-http
	errBuf.Reset()
	code = run([]string{"--tailscale", "--bind-tailscale-http"}, &outBuf, &errBuf)
	if code != 2 || !strings.Contains(errBuf.String(), "mutually exclusive") {
		t.Fatalf("expected exit 2 for mutually exclusive flags, got code=%d stderr=%q", code, errBuf.String())
	}

	// COPPICE_COCKPIT_TOKEN env fallback
	t.Setenv("COPPICE_COCKPIT_TOKEN", "env-secret-99")
	errBuf.Reset()
	cfg, err := parseFlags([]string{"--addr", "127.0.0.1:0"}, &errBuf)
	if err != nil {
		t.Fatalf("parseFlags with env token failed: %v", err)
	}
	if cfg.token != "env-secret-99" {
		t.Fatalf("expected env token fallback, got %q", cfg.token)
	}
}

func TestBuildPairingURL(t *testing.T) {
	u := buildPairingURL("https", "my-box.ts.net", "8787", "tok-99")
	if u != "https://my-box.ts.net:8787/#token=tok-99" {
		t.Fatalf("unexpected pairing URL: %s", u)
	}
	uNoTok := buildPairingURL("http", "my-box.ts.net", "8787", "")
	if uNoTok != "http://my-box.ts.net:8787/" {
		t.Fatalf("unexpected pairing URL without token: %s", uNoTok)
	}
}
