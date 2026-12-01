package web

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"rsc.io/qr"
)

var tailscaleCGNATPrefixes = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("fd7a:115c:a1e0::/48"),
}

// IsTailscaleOnlyIP returns true strictly for Tailscale CGNAT (100.64.0.0/10)
// or Tailscale ULA IPv6 (fd7a:115c:a1e0::/48) addresses.
func IsTailscaleOnlyIP(host string) bool {
	trimmed := strings.Trim(strings.TrimSpace(host), "[]")
	addr, err := netip.ParseAddr(trimmed)
	if err != nil || addr.Zone() != "" || addr.IsUnspecified() || addr.IsLoopback() {
		return false
	}
	addr = addr.Unmap()
	for _, p := range tailscaleCGNATPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// RequireTailscaleHTTP enforces that a plain-HTTP Tailscale bind address uses
// a strict Tailscale CGNAT or ULA IP literal and never 0.0.0.0, LAN, or public IPs.
func RequireTailscaleHTTP(listen string) error {
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return fmt.Errorf("invalid --listen %q: %w", listen, err)
	}
	if !IsTailscaleOnlyIP(host) {
		return fmt.Errorf("refusing --bind-tailscale-http on non-Tailscale address %q (strictly restricted to 100.64.0.0/10 or fd7a:115c:a1e0::/48)", host)
	}
	return nil
}

// SanitizePublicPairingURL removes any secret token from query parameters or
// URL fragments before exposing a pairing URL in /api/state or /api/qr.svg.
func SanitizePublicPairingURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if u.RawQuery != "" {
		q := u.Query()
		q.Del("token")
		q.Del("t")
		u.RawQuery = q.Encode()
	}
	if u.Fragment != "" {
		low := strings.ToLower(u.Fragment)
		if strings.Contains(low, "token=") || strings.Contains(low, "t=") {
			u.Fragment = ""
		}
	}
	return u.String()
}

// RenderQRSVG generates a self-contained SVG QR code with zero external assets.
func RenderQRSVG(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("qr payload is empty")
	}
	code, err := qr.Encode(text, qr.L)
	if err != nil {
		return "", fmt.Errorf("encode qr: %w", err)
	}
	size := code.Size
	const margin = 2
	total := size + margin*2

	var b strings.Builder
	b.Grow(total * total * 12)
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges" role="img" aria-label="Mobile pairing QR code">`, total, total)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#ffffff"/>`, total, total)
	b.WriteString(`<path fill="#111827" d="`)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if code.Black(x, y) {
				fmt.Fprintf(&b, "M%d,%dh1v1h-1z", x+margin, y+margin)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String(), nil
}

func (s *Server) publicPairingURL(r *http.Request) string {
	if u := SanitizePublicPairingURL(s.opts.PairingURL); u != "" {
		return u
	}
	if r != nil && r.Host != "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		return SanitizePublicPairingURL(scheme + "://" + r.Host + "/")
	}
	return "http://127.0.0.1:9443/"
}

func (s *Server) handleQRSVG(w http.ResponseWriter, r *http.Request) {
	u := s.publicPairingURL(r)
	svg, err := RenderQRSVG(u)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, svg)
}
