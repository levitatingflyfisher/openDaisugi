package web

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
)

// The media and surface routes are the operator's. A pane process that
// holds the web token still cannot upload media, read it, lift its private
// tag or drive a surface: each would reach past the pane's own warden.
func TestMediaAndSurfaceRoutesRefuseAPane(t *testing.T) {
	old := peerOf
	peerOf = func(*http.Request) map[string]any { return map[string]any{"peer_pids": []int{4242}} }
	t.Cleanup(func() { peerOf = old })
	_, d := newFakeServer(t, func(req map[string]any) []map[string]any {
		return []map[string]any{{"id": req["id"], "ok": true, "result": map[string]any{"allow": false}}}
	})
	ts, _, tok := newTestServer(t, Options{Dial: d})
	sum := strings.Repeat("ab", 32)
	for _, rt := range []struct{ method, path, body string }{
		{"POST", "/api/media", "x"},
		{"GET", "/api/media/" + sum, ""},
		{"PATCH", "/api/media/" + sum, `{"sensitivity":"normal"}`},
		{"POST", "/api/surfaces/s1/event", `{}`},
	} {
		req, _ := http.NewRequest(rt.method, ts.URL+rt.path, strings.NewReader(rt.body))
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(buf.String(), PaneRefusal) {
			t.Errorf("%s %s: a pane got %d: %s", rt.method, rt.path, resp.StatusCode, buf.String())
		}
	}
}
