package allotment

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// DoorStatusPath answers GET with the door's record counts as JSON. No
// model server has this path.
const DoorStatusPath = "/allotment/door"

func (d *Door) status(w http.ResponseWriter) {
	c := RecorderCounts{}
	if d.Recorder != nil {
		c = d.Recorder.Counts()
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(c)
}

type callKey struct{}

// callState is what the proxy learns of one call's answer.
type callState struct {
	status int
	asm    *assembler
	// fallback, on an applied call, sends the call to the original model
	// when the small model cannot answer. It is nil on any other call.
	fallback func(http.ResponseWriter, string)
	// fellBack is the reason it was sent, and fb what the original's
	// answer was.
	fellBack string
	fb       *callState
}

// smallStatus is a 5xx answer of the small model, which the proxy turns
// into a fallback before a byte of it reaches the caller.
type smallStatus int

func (s smallStatus) Error() string { return fmt.Sprintf("the small model answered %d", int(s)) }

// proxyError is the proxies' ErrorHandler. Nothing has reached the
// caller yet. On an applied call it falls back to the original model;
// otherwise it answers 502, as the proxy does by default.
func (d *Door) proxyError(w http.ResponseWriter, r *http.Request, err error) {
	st, _ := r.Context().Value(callKey{}).(*callState)
	if st != nil && st.fallback != nil && st.fellBack == "" && r.Context().Err() == nil {
		var ss smallStatus
		var ne net.Error
		reason := "the small model could not be reached"
		switch {
		case errors.As(err, &ss):
			reason = ss.Error()
		case errors.As(err, &ne) && ne.Timeout(), errors.Is(err, context.DeadlineExceeded):
			reason = fmt.Sprintf("the small model did not answer within %s", ruleHeaderWait)
		}
		st.fellBack = reason
		st.fallback(w, reason)
		return
	}
	d.Log("door: proxy error: " + err.Error())
	w.WriteHeader(http.StatusBadGateway)
}

// readAnswer is the proxy's ModifyResponse: it notes the status and
// lets the assembler read the body as it streams to the caller.
func readAnswer(resp *http.Response) error {
	st, _ := resp.Request.Context().Value(callKey{}).(*callState)
	if st == nil {
		return nil
	}
	st.status = resp.StatusCode
	if st.fallback != nil && st.fellBack == "" && resp.StatusCode >= 500 {
		// The proxy closes the body and calls proxyError.
		return smallStatus(resp.StatusCode)
	}
	st.asm = newAssembler(resp.Header.Get("Content-Type"), resp.StatusCode)
	resp.Body = teeBody{resp.Body, st.asm}
	return nil
}

// teeBody gives the assembler each piece as the proxy reads it, so the
// caller gets the piece at once.
type teeBody struct {
	io.ReadCloser
	to io.Writer
}

func (t teeBody) Read(p []byte) (int, error) {
	n, err := t.ReadCloser.Read(p)
	if n > 0 {
		t.to.Write(p[:n])
	}
	return n, err
}

// secretsOf are the values of a call that could be keys: every header
// whose name speaks of a key, a token, a secret, auth or a cookie, the
// token of an Authorization header, and every query value. The record
// keeps no header and no query; these are cut from it as well, in case
// a body or an error answer echoes one.
func secretsOf(r *http.Request) []string {
	var out []string
	for name, vals := range r.Header {
		n := strings.ToLower(name)
		if !strings.Contains(n, "key") && !strings.Contains(n, "token") && !strings.Contains(n, "secret") &&
			!strings.Contains(n, "auth") && !strings.Contains(n, "cookie") {
			continue
		}
		for _, v := range vals {
			out = append(out, v)
			if _, tok, ok := strings.Cut(v, " "); ok {
				out = append(out, strings.TrimSpace(tok))
			}
		}
	}
	for _, vals := range r.URL.Query() {
		out = append(out, vals...)
	}
	return out
}

// recordBody is a body as the record keeps it: the JSON as sent, or a
// JSON string of its first RecordBodyCap bytes and a marker.
func recordBody(body []byte) (json.RawMessage, []string) {
	if len(body) <= RecordBodyCap && json.Valid(body) {
		return body, nil
	}
	s, _ := capText(strings.ToValidUTF8(string(body), "?"), RecordBodyCap)
	b, _ := json.Marshal(s)
	return b, []string{"request"}
}

// pass sends a model call on and records it. c is the applied rule that
// sends it to a smaller model, or nil.
func (d *Door) pass(w http.ResponseWriter, r *http.Request, route string, body []byte, model, template string, c *ruled) {
	proxy, out := d.proxy, r
	if c != nil {
		proxy, out = c.proxy, c.outbound(r)
		// Counted once the call passes: a call the ledger refused is no
		// applied call.
		c.shadow = d.sample(c.rt)
	}
	record := d.Recorder != nil && !isUnrecordedCall(route)
	if !record && c == nil {
		proxy.ServeHTTP(w, out)
		return
	}
	start := time.Now()
	var orig <-chan shadowAnswer
	if c != nil && c.shadow {
		orig = d.startShadow(r, route, c)
	}
	peer := make(chan string, 1)
	local, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	remote, err := net.ResolveTCPAddr("tcp", r.RemoteAddr)
	if record && local != nil && err == nil {
		// The lookup reads /proc while the caller's socket is open.
		go func() { peer <- peerCommand(local, remote) }()
	} else {
		peer <- ""
	}
	st := &callState{}
	if c != nil {
		st.fallback = func(w http.ResponseWriter, reason string) { d.fallBack(w, r, c, st) }
	}
	proxy.ServeHTTP(w, out.WithContext(context.WithValue(out.Context(), callKey{}, st)))

	var verdict ShadowResult
	if st.fellBack != "" {
		// The caller got the original model's answer: record that one.
		verdict = d.Rules.Fallback(c.rt, st.fellBack)
		if verdict.Demoted != "" {
			d.Log(fmt.Sprintf("door: rule %s demoted: %s", c.rt.Group, verdict.Demoted))
		}
		reason := st.fellBack
		st = st.fb
		st.fellBack = reason
	}
	status := st.status
	if status == 0 {
		// The proxy could not reach the upstream and answered 502.
		status = http.StatusBadGateway
	}
	var ans Answer
	cut := false
	if st.asm != nil {
		ans.Error = st.asm.finish()
		ans.Output, cut = st.asm.output()
		for _, t := range st.asm.tools {
			ans.ToolCalls = append(ans.ToolCalls, *t)
		}
		ans.Stop, ans.TokensIn, ans.TokensOut = st.asm.stop, st.asm.in, st.asm.out
	}
	secrets := secretsOf(r)
	if c != nil && c.rt.Key != "" {
		secrets = append(secrets, c.rt.Key)
	}
	if template == "" {
		template = TemplateHash(body)
	}
	if orig != nil {
		d.judgeShadow(c, route, template, start.UTC().Format(time.RFC3339Nano), ans, status, orig, secrets, st.fellBack != "")
	}
	if !record {
		return
	}
	rec := CallRecord{
		Time: start.UTC().Format(time.RFC3339Nano), Door: d.Name, Caller: callerOf(r), Route: route,
		Model: model, Template: template, Status: status, Applied: appliedOf(r),
		Seconds: float64(time.Since(start).Milliseconds()) / 1000,
	}
	switch {
	case c != nil && st.fellBack != "":
		// The original model answered after all.
		rec.Applied, rec.Fallback, rec.Demoted = c.rt.Group, st.fellBack, verdict.Demoted
	case c != nil:
		// The model that answered, the model asked for, and the rule.
		rec.Model, rec.AskedModel, rec.Applied = c.rt.Model, model, c.rt.Group
	}
	rec.Request, rec.Truncated = recordBody(body)
	if st.asm != nil {
		rec.Error = ans.Error
		rec.Output = ans.Output
		if cut {
			rec.Truncated = append(rec.Truncated, "output")
		}
		rec.ToolCalls = ans.ToolCalls
		rec.Stop, rec.TokensIn, rec.TokensOut = ans.Stop, ans.TokensIn, ans.TokensOut
		rec.CacheReadTokens, rec.CacheWriteTokens = st.asm.cacheRead, st.asm.cacheWrite
	}
	d.Recorder.addWithPeer(rec, secrets, peer)
}

// fallBack sends an applied call the small model could not answer to the
// original model, once, on the door's own path: the caller's own body and
// headers to the door's upstream, with a claim on the card for the
// original model on the local door. Nothing has reached the caller yet.
func (d *Door) fallBack(w http.ResponseWriter, r *http.Request, c *ruled, st *callState) {
	fb := &callState{}
	st.fb = fb
	if c.release != nil {
		c.release()
	}
	orig := r.Clone(r.Context())
	orig.Body = io.NopCloser(bytes.NewReader(c.asked))
	orig.ContentLength = int64(len(c.asked))
	if d.Ledger != nil {
		runs, err := d.Ledger.Runs(r.Context(), c.askedModel)
		if err != nil {
			fb.status = http.StatusServiceUnavailable
			d.refuse(w, fb.status, "the allotment door cannot read the ledger, so no model call passes: "+err.Error())
			return
		}
		if !runs {
			holder := holderOf(r)
			ctx, cancel := context.WithTimeout(r.Context(), d.Wait)
			_, done, err := d.Ledger.Hold(ctx, holder, c.askedModel)
			cancel()
			if err != nil {
				fb.status = http.StatusServiceUnavailable
				d.refuse(w, fb.status, fmt.Sprintf("no lease on the card for %s, after the smaller model failed (%v)", c.askedModel, err))
				return
			}
			defer done()
			d.Log(fmt.Sprintf("door: claimed for %s, model %s (fallback)", holder, c.askedModel))
		}
	}
	d.proxy.ServeHTTP(w, orig.WithContext(context.WithValue(r.Context(), callKey{}, fb)))
}
