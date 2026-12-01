package web

import (
	"encoding/json"
	"image"
	_ "image/png"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestTheAppShellLoadsWithoutAToken(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	ts, _, _ := newTestServer(t, Options{Dial: d})
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("GET / returned %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	html := string(body)
	for _, want := range []string{`id="view-stage"`, `data-view="workbench"`, `data-view="approvals"`, `data-view="rooms"`, `data-view="fleet"`, `data-view="canopy"`, `/core/shell.js`} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html is missing %s", want)
		}
	}
	if strings.Contains(strings.ToLower(html), "<iframe") {
		t.Errorf("index.html must not contain <iframe> elements")
	}
}

func TestTheManifestAndServiceWorkerAreServedCorrectly(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	ts, _, _ := newTestServer(t, Options{Dial: d})
	resp, err := http.Get(ts.URL + "/manifest.webmanifest")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/manifest+json") {
		t.Errorf("manifest content type is %q", ct)
	}
	var m map[string]any
	json.NewDecoder(resp.Body).Decode(&m)
	if m["start_url"] != "/" || m["display"] != "standalone" {
		t.Errorf("manifest is %v", m)
	}

	sw, err := http.Get(ts.URL + "/sw.js")
	if err != nil {
		t.Fatal(err)
	}
	defer sw.Body.Close()
	if sw.StatusCode != 200 {
		t.Fatalf("GET /sw.js returned %d, so the worker cannot take the root scope", sw.StatusCode)
	}
}

func TestStaticSetsNoCacheNoSniffAndAContentSecurityPolicy(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	ts, _, _ := newTestServer(t, Options{Dial: d})
	resp, err := http.Get(ts.URL + "/core/shell.js")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Cache-Control") != "no-cache" {
		t.Errorf("Cache-Control is %q", resp.Header.Get("Cache-Control"))
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("X-Content-Type-Options is %q", resp.Header.Get("X-Content-Type-Options"))
	}
	cspHdr := resp.Header.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", "base-uri 'none'", "img-src 'self';", "frame-ancestors 'none'"} {
		if !strings.Contains(cspHdr, want) {
			t.Errorf("CSP %q is missing %q", cspHdr, want)
		}
	}
	if strings.Contains(cspHdr, "unsafe-inline") {
		t.Errorf("CSP allows inline script or style: %q", cspHdr)
	}
}

func TestKyotoGardenWebPAssetsAreEmbeddedUnderSizeBudgetAndImmutable(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	ts, _, _ := newTestServer(t, Options{Dial: d})

	var totalBytes int64
	webpCount := 0
	err := fs.WalkDir(StaticFiles(), "skins/kyoto-garden", func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if strings.HasSuffix(p, ".png") {
			t.Errorf("unexpected PNG inside embedded kyoto-garden pack: %s", p)
		}
		if strings.HasSuffix(p, ".webp") {
			webpCount++
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		totalBytes += info.Size()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if webpCount < 55 {
		t.Fatalf("expected at least 55 embedded Kyoto WebP assets (base + Pack A + Pack B + base flora), got %d", webpCount)
	}
	if totalBytes >= 2*1024*1024 {
		t.Fatalf("embedded kyoto-garden pack is %d bytes, exceeds 2 MiB budget", totalBytes)
	}

	resp, err := http.Get(ts.URL + "/skins/kyoto-garden/sprites/k01.webp")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("GET k01.webp returned %d", resp.StatusCode)
	}
	if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("expected immutable Cache-Control on Kyoto WebP, got %q", cc)
	}
}

func TestRomanVillaWebPAssetsAreEmbeddedUnderSizeBudgetAndImmutable(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	ts, _, _ := newTestServer(t, Options{Dial: d})

	var totalBytes int64
	webpCount := 0
	err := fs.WalkDir(StaticFiles(), "skins/roman-villa", func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if strings.HasSuffix(p, ".png") {
			t.Errorf("unexpected PNG inside embedded roman-villa pack: %s", p)
		}
		if strings.HasSuffix(p, ".webp") {
			webpCount++
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		totalBytes += info.Size()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if webpCount < 18 {
		t.Fatalf("expected at least 18 embedded Roman Villa WebP assets, got %d", webpCount)
	}
	if totalBytes >= 1200*1024 {
		t.Fatalf("embedded roman-villa pack is %d bytes, exceeds 1.2 MiB budget", totalBytes)
	}

	// Ensure zero PNGs anywhere under embedded skins/
	if err := fs.WalkDir(StaticFiles(), "skins", func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && strings.HasSuffix(strings.ToLower(p), ".png") {
			t.Errorf("unexpected PNG under skins/: %s", p)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	resp, err := http.Get(ts.URL + "/skins/roman-villa/b01.webp")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("GET /skins/roman-villa/b01.webp returned %d", resp.StatusCode)
	}
	if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("expected immutable Cache-Control on Roman Villa WebP, got %q", cc)
	}
}

func TestCustomSkinDirServesValidAssetsAndBlocksTraversal(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	skinDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(skinDir, "skin.json"), []byte(`{"id":"custom"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skinDir, ".secret.json"), []byte(`nope`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skinDir, "bad.txt"), []byte(`nope`), 0o644); err != nil {
		t.Fatal(err)
	}

	ts, _, _ := newTestServer(t, Options{Dial: d, SkinDir: skinDir})

	resp, err := http.Get(ts.URL + "/skins/custom/skin.json")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"custom"`) {
		t.Fatalf("GET /skins/custom/skin.json returned %d %q", resp.StatusCode, string(body))
	}

	for _, bad := range []string{
		"/skins/custom/..%2Fskin.json",
		"/skins/custom/.secret.json",
		"/skins/custom/bad.txt",
		"/skins/custom/missing.webp",
	} {
		r, err := http.Get(ts.URL + bad)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s returned %d, want 404", bad, r.StatusCode)
		}
	}
}

func TestNoStaticFileUsesInlineScriptOrStyle(t *testing.T) {
	onAttr := regexp.MustCompile(`\bon[a-z]+\s*=`)
	scriptTag := regexp.MustCompile(`<script\b[^>]*>`)
	err := fs.WalkDir(StaticFiles(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".html") {
			return nil
		}
		raw, err := fs.ReadFile(StaticFiles(), path)
		if err != nil {
			return err
		}
		html := string(raw)
		if m := onAttr.FindString(html); m != "" {
			t.Errorf("%s contains %q, which the CSP forbids", path, m)
		}
		for _, bad := range []string{"<style", "srcdoc=", "javascript:", "style="} {
			if strings.Contains(html, bad) {
				t.Errorf("%s contains %q, which the CSP forbids", path, bad)
			}
		}
		for _, tag := range scriptTag.FindAllString(html, -1) {
			if !strings.Contains(tag, "src=") {
				t.Errorf("%s has a <script> tag with no src, which the CSP forbids: %q", path, tag)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestEveryFileTheShellNeedsIsEmbedded(t *testing.T) {
	for _, name := range []string{
		"index.html", "styles.css",
		"core/bus.js", "core/grid.js", "core/kyoto_composer.js", "core/liquid_surface.js", "core/media_tray.js", "core/shell.js", "core/speedrun.js",
		"views/workbench.js", "views/approvals.js", "views/rooms.js", "views/fleet.js", "views/canopy.js",
		"skins/kyoto-garden/skin.json",
		"skins/kyoto-garden/sprites/sprites.json",
		"skins/kyoto-garden/terrain/terrain.json",
		"skins/kyoto-garden/sprites/k01.webp",
		"skins/kyoto-garden/terrain/meadow_a.webp",
		"skins/kyoto-garden/pack_paths/manifest.json",
		"skins/kyoto-garden/pack_paths/bridge_arch_nw_se.webp",
		"skins/kyoto-garden/pack_flora_props/manifest.json",
		"skins/kyoto-garden/pack_flora_props/k10_willow_room_pavilion.webp",
		"skins/kyoto-garden/base_flora/trees.json",
		"skins/kyoto-garden/base_flora/biome/biome.json",
		"skins/roman-villa/manifest.json",
		"skins/roman-villa/b01.webp",
		"skins/roman-villa/b14.webp",
		"skins/roman-villa/grove_cypress.webp",
		"skins/roman-villa/roman_low_wall_lantern.webp",
		"skins/roman-villa/path_flagstone_a.webp",
		"sw.js", "sw-policy.js", "manifest.webmanifest",
		"icons/icon-192.png", "icons/icon-512.png",
	} {
		if _, err := fs.Stat(StaticFiles(), name); err != nil {
			t.Errorf("%s is not embedded: %v", name, err)
		}
	}
}

func TestTheTestsDirectoryIsNotShipped(t *testing.T) {
	if _, err := fs.Stat(StaticFiles(), "_tests"); err == nil {
		t.Fatal("the JS unit tests were embedded into the binary")
	}
	if _, err := fs.Stat(StaticFiles(), "_icongen"); err == nil {
		t.Fatal("the icon generator was embedded into the binary")
	}
}

func parsedShell(t *testing.T) map[string]bool {
	t.Helper()
	raw, err := fs.ReadFile(StaticFiles(), "sw-policy.js")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`SHELL\s*=\s*\[([^\]]*)\]`).FindStringSubmatch(string(raw))
	if m == nil {
		t.Fatal("sw-policy.js has no SHELL array")
	}
	got := map[string]bool{}
	for _, tok := range strings.Split(m[1], ",") {
		path := strings.Trim(strings.TrimSpace(tok), "'\"")
		if path != "" {
			got[path] = true
		}
	}
	return got
}

func embeddedShellPaths(t *testing.T) map[string]bool {
	t.Helper()
	want := map[string]bool{"/": true}
	err := fs.WalkDir(StaticFiles(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || path == "sw.js" || path == "index.html" || strings.HasPrefix(path, "skins/") || strings.HasPrefix(path, "portraits/") {
			return nil
		}
		want["/"+path] = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return want
}

func TestServiceWorkerShellListMatchesTheEmbedExactly(t *testing.T) {
	got := parsedShell(t)
	want := embeddedShellPaths(t)
	for path := range want {
		if !got[path] {
			t.Errorf("SHELL is missing %q, which the embed carries and the shell needs", path)
		}
	}
	for path := range got {
		if !want[path] {
			t.Errorf("SHELL names %q, which the embed does not carry or the shell should not cache", path)
		}
	}
}

func TestGridAttrMatchesThePinnedBits(t *testing.T) {
	pins, err := os.ReadFile("../../PINS.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(pins), "bold 1, faint 2, italic 4, underline 8, blink 16, inverse 32, strike 64") {
		t.Fatal("PINS.md no longer records the seven attrs bits this test checks grid.js against")
	}

	raw, err := fs.ReadFile(StaticFiles(), "core/grid.js")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`ATTR\s*=\s*\{([^}]*)\}`).FindStringSubmatch(string(raw))
	if m == nil {
		t.Fatal("core/grid.js has no ATTR object")
	}
	for name, bit := range map[string]string{
		"BOLD": "1", "FAINT": "2", "ITALIC": "4", "UNDERLINE": "8",
		"BLINK": "16", "INVERSE": "32", "STRIKE": "64",
	} {
		re := regexp.MustCompile(name + `\s*:\s*` + bit + `\b`)
		if !re.MatchString(m[1]) {
			t.Errorf("core/grid.js ATTR does not set %s to %s", name, bit)
		}
	}
}

func TestStaticRoutesLeaveAPIMethodMismatchesToTheAPI(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	ts, _, tok := newTestServer(t, Options{Dial: d})

	req, _ := http.NewRequest("POST", ts.URL+"/api/panes", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST /api/panes returned %d, want %d", resp.StatusCode, http.StatusMethodNotAllowed)
	}
	if allow := resp.Header.Get("Allow"); allow != "GET, HEAD" {
		t.Errorf("Allow header is %q, want %q", allow, "GET, HEAD")
	}

	dir, err := http.Get(ts.URL + "/icons/")
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Body.Close()
	if dir.StatusCode != http.StatusNotFound {
		t.Errorf("GET /icons/ returned %d, want %d, not a generated listing", dir.StatusCode, http.StatusNotFound)
	}

	for path := range embeddedShellPaths(t) {
		r, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Errorf("GET %s returned %d, want 200", path, r.StatusCode)
		}
	}
}

func assertSecurityHeaders(t *testing.T, resp *http.Response, where string) {
	t.Helper()
	if resp.Header.Get("Cache-Control") != "no-cache" {
		t.Errorf("%s: Cache-Control is %q", where, resp.Header.Get("Cache-Control"))
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("%s: X-Content-Type-Options is %q", where, resp.Header.Get("X-Content-Type-Options"))
	}
	if resp.Header.Get("Content-Security-Policy") == "" {
		t.Errorf("%s: Content-Security-Policy is empty", where)
	}
	if resp.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("%s: Referrer-Policy is %q", where, resp.Header.Get("Referrer-Policy"))
	}
}

func TestEveryResponseCarriesTheSecurityHeadersEvenAMuxRefusal(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	ts, _, tok := newTestServer(t, Options{Dial: d})

	notFound, err := http.Get(ts.URL + "/_tests/x.mjs")
	if err != nil {
		t.Fatal(err)
	}
	defer notFound.Body.Close()
	if notFound.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /_tests/x.mjs returned %d, want 404", notFound.StatusCode)
	}
	assertSecurityHeaders(t, notFound, "GET /_tests/x.mjs, 404")

	req, _ := http.NewRequest("POST", ts.URL+"/api/panes", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	mismatch, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer mismatch.Body.Close()
	if mismatch.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/panes returned %d, want 405", mismatch.StatusCode)
	}
	if allow := mismatch.Header.Get("Allow"); allow != "GET, HEAD" {
		t.Errorf("Allow header is %q, want %q", allow, "GET, HEAD")
	}
	assertSecurityHeaders(t, mismatch, "POST /api/panes, 405")
}

func TestTheIconsAreRealPNGsAtTheDeclaredSizes(t *testing.T) {
	for name, want := range map[string]int{"icons/icon-192.png": 192, "icons/icon-512.png": 512} {
		f, err := StaticFiles().Open(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		cfg, format, err := image.DecodeConfig(f)
		f.Close()
		if err != nil || format != "png" {
			t.Fatalf("%s is not a PNG: %v", name, err)
		}
		if cfg.Width != want || cfg.Height != want {
			t.Errorf("%s is %dx%d, want %dx%d", name, cfg.Width, cfg.Height, want, want)
		}
	}
}
