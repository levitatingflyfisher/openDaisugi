package web

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// allotUpstream is a fake coppice server that accepts a hello and answers
// every allotment verb with result.
func allotUpstream(t *testing.T, result map[string]any) (*fakeServer, Dialer) {
	t.Helper()
	return newFakeServer(t, func(req map[string]any) []map[string]any {
		if req["cmd"] == "hello" {
			return []map[string]any{{"id": req["id"], "ok": true, "result": map[string]any{}}}
		}
		return []map[string]any{{"id": req["id"], "ok": true, "result": result}}
	})
}

func allotDo(t *testing.T, base, tok, method, path, body string) (*http.Response, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	json.Unmarshal(raw, &out)
	return resp, out
}

// lines decodes what the fake upstream received.
func lines(t *testing.T, f *fakeServer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, raw := range f.Received() {
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("the upstream got a line that is not JSON: %s", raw)
		}
		out = append(out, m)
	}
	return out
}

// A claim that came over HTTP is always marked remote, whatever its body
// says, so the guard of an offered card applies. The body cannot pick
// the verb or the id either.
func TestAClaimOverHTTPIsAlwaysMarkedRemote(t *testing.T) {
	f, d := allotUpstream(t, map[string]any{"granted": true})
	ts, _, tok := newTestServer(t, Options{Dial: d})
	resp, body := allotDo(t, ts.URL, tok, "POST", "/api/allotment/claim",
		`{"holder":"h","band":"lead","remote":false,"cmd":"allotment.release","id":"x"}`)
	if resp.StatusCode != 200 || body["granted"] != true {
		t.Fatalf("status %d, body %v", resp.StatusCode, body)
	}
	got := lines(t, f)
	if len(got) != 2 {
		t.Fatalf("the upstream got %d lines, want a hello and the claim: %v", len(got), got)
	}
	if got[0]["cmd"] != "hello" || got[0]["name_from"] != "token" {
		t.Fatalf("the first line is not the hello that names the client: %v", got[0])
	}
	claim := got[1]
	if claim["cmd"] != "allotment.claim" || claim["remote"] != true || claim["holder"] != "h" || claim["id"] == "x" {
		t.Fatalf("claim = %v", claim)
	}
}

// The owner of a remote claim is the name the token carries. The hello
// that says it goes first, on the same connection.
func TestTheHelloCarriesTheTokensName(t *testing.T) {
	f, d := allotUpstream(t, map[string]any{"granted": true})
	_, s, _ := newTestServer(t, Options{Dial: d})
	req := httptest.NewRequest("POST", "/api/allotment/claim", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	s.handleAllotment("claim")(rec, withName(req, "laptop"))
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	got := lines(t, f)
	if got[0]["cmd"] != "hello" || got[0]["name"] != "laptop" || got[0]["name_from"] != "token" {
		t.Fatalf("hello = %v", got[0])
	}
	// The operator's own token carries no name, and the hello gives none.
	f2, d2 := allotUpstream(t, map[string]any{"granted": true})
	ts, _, tok := newTestServer(t, Options{Dial: d2})
	allotDo(t, ts.URL, tok, "POST", "/api/allotment/claim", `{}`)
	if h := lines(t, f2)[0]; h["name"] != nil {
		t.Fatalf("the operator's token gave a name: %v", h)
	}
}

func TestRenewAndReleaseAreForwardedAsTheyAre(t *testing.T) {
	for _, verb := range []string{"renew", "release"} {
		f, d := allotUpstream(t, map[string]any{"now": "x"})
		ts, _, tok := newTestServer(t, Options{Dial: d})
		resp, _ := allotDo(t, ts.URL, tok, "POST", "/api/allotment/"+verb, `{"token":7}`)
		if resp.StatusCode != 200 {
			t.Fatalf("%s: status %d", verb, resp.StatusCode)
		}
		got := lines(t, f)[1]
		if got["cmd"] != "allotment."+verb || got["token"] != 7.0 || got["remote"] != nil {
			t.Fatalf("%s = %v", verb, got)
		}
	}
}

func TestStatusAndAdsOverHTTP(t *testing.T) {
	for _, verb := range []string{"status", "ads"} {
		f, d := allotUpstream(t, map[string]any{"epoch": 3.0})
		ts, _, tok := newTestServer(t, Options{Dial: d})
		resp, body := allotDo(t, ts.URL, tok, "GET", "/api/allotment/"+verb, "")
		if resp.StatusCode != 200 || body["epoch"] != 3.0 {
			t.Fatalf("%s: status %d, body %v", verb, resp.StatusCode, body)
		}
		got := lines(t, f)[1]
		if got["cmd"] != "allotment."+verb || len(got) != 2 {
			t.Fatalf("%s sent %v, want only id and cmd", verb, got)
		}
		// A read verb is not a POST, and a write verb is not a GET.
		if resp, _ := allotDo(t, ts.URL, tok, "POST", "/api/allotment/"+verb, `{}`); resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("POST %s: status %d", verb, resp.StatusCode)
		}
	}
	_, d := allotUpstream(t, map[string]any{})
	ts, _, tok := newTestServer(t, Options{Dial: d})
	if resp, _ := allotDo(t, ts.URL, tok, "GET", "/api/allotment/claim", ""); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET claim: status %d", resp.StatusCode)
	}
}

// A request the ledger cannot read is the caller's fault: 400 with the
// code kept. Any other refusal is the server's: 502.
func TestAServerRefusalKeepsItsCode(t *testing.T) {
	for code, want := range map[string]int{"bad_request": 400, "internal": 502} {
		_, d := newFakeServer(t, func(req map[string]any) []map[string]any {
			if req["cmd"] == "hello" {
				return []map[string]any{{"id": req["id"], "ok": true}}
			}
			return []map[string]any{{"id": req["id"], "ok": false, "error": map[string]any{"code": code, "message": "no such card"}}}
		})
		ts, _, tok := newTestServer(t, Options{Dial: d})
		resp, body := allotDo(t, ts.URL, tok, "POST", "/api/allotment/claim", `{"gpu":"7"}`)
		if resp.StatusCode != want || body["code"] != code || !strings.Contains(body["error"].(string), "no such card") {
			t.Errorf("%s: status %d, body %v", code, resp.StatusCode, body)
		}
	}
}

func TestABodyThatIsNotAnObjectIs400AndNothingGoesUpstream(t *testing.T) {
	for name, body := range map[string]string{
		"a list":    `[1]`,
		"not json":  `claim`,
		"too large": `{"holder":"` + strings.Repeat("x", 70000) + `"}`,
	} {
		f, d := allotUpstream(t, map[string]any{})
		ts, _, tok := newTestServer(t, Options{Dial: d})
		resp, _ := allotDo(t, ts.URL, tok, "POST", "/api/allotment/claim", body)
		if resp.StatusCode != 400 || len(f.Received()) != 0 {
			t.Errorf("%s: status %d, %d lines upstream", name, resp.StatusCode, len(f.Received()))
		}
	}
	// An empty body is an empty claim.
	_, d := allotUpstream(t, map[string]any{"granted": true})
	ts, _, tok := newTestServer(t, Options{Dial: d})
	if resp, _ := allotDo(t, ts.URL, tok, "POST", "/api/allotment/claim", ""); resp.StatusCode != 200 {
		t.Errorf("an empty body: status %d", resp.StatusCode)
	}
}

// A hello the server refuses leaves the client unnamed, so nothing may
// follow it.
func TestAHelloTheServerRefusesIs502AndNoClaimFollows(t *testing.T) {
	f, d := newFakeServer(t, func(req map[string]any) []map[string]any {
		return []map[string]any{{"id": req["id"], "ok": false, "error": map[string]any{"code": "bad_request", "message": "names are one word"}}}
	})
	ts, _, tok := newTestServer(t, Options{Dial: d})
	resp, _ := allotDo(t, ts.URL, tok, "POST", "/api/allotment/claim", `{}`)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status %d", resp.StatusCode)
	}
	for _, l := range lines(t, f) {
		if l["cmd"] != "hello" {
			t.Fatalf("a line followed a refused hello: %v", l)
		}
	}
}

func TestAnAllotmentReplyIsJSON(t *testing.T) {
	_, d := allotUpstream(t, map[string]any{"granted": true})
	ts, _, tok := newTestServer(t, Options{Dial: d})
	req, _ := http.NewRequest("POST", ts.URL+"/api/allotment/claim", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content type %q", ct)
	}
}

// A run measured on another machine says nothing of this machine's
// memory: a release over HTTP reaches the ledger with its token and no run
// report (ADR-0035).
func TestAReleaseOverHTTPCarriesNoRunReport(t *testing.T) {
	f, d := allotUpstream(t, map[string]any{"unload": false})
	ts, _, tok := newTestServer(t, Options{Dial: d})
	resp, _ := allotDo(t, ts.URL, tok, "POST", "/api/allotment/release",
		`{"token":7,"run":{"kind":"go test","peak_mb":1,"end":"self"}}`)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	got := lines(t, f)
	if len(got) != 2 || got[1]["cmd"] != "allotment.release" || got[1]["token"] != float64(7) {
		t.Fatalf("the upstream got %v", got)
	}
	if _, ok := got[1]["run"]; ok {
		t.Fatalf("a remote run report reached the ledger: %v", got[1])
	}
}
