package allotment

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// An applied rule at the door (ADR-0036, points 2(b) and 4). The
// improver proposes that a caller's step, one template on one model, runs
// on a smaller model; the owner applies the proposal. The door then sends
// each call of that caller, template and model to the rule's model, and
// the caller's own config does not change. The door sends the first
// applied call of a rule, and every ShadowEvery-th after it, to the
// original model as well, in the background: the rule book holds the two
// answers against each other with the proposal's own check, and turns the
// rule off when the small model misses too often.
//
// Where the rule's model runs:
//   - On the door's own server (the rule's base URL is the door's
//     upstream, or the door itself): only the model in the body changes,
//     every header of the caller goes unchanged, and the local door claims
//     the card for the rule's model.
//   - On another server: the call goes there on the same route. The
//     caller's keys were meant for the door's upstream, so every header
//     that could hold a key is left out, and the profile's own key, when
//     it has one, goes as a bearer token. The local door claims nothing
//     for it: that server's card is not this ledger's. When that server is
//     another door, that door claims and records, and it applies no rule
//     to the call (AppliedHeader).

// AppliedHeader names the rule that sent a call on. A door applies no
// rule to a call that carries it, and records the call as applied.
const AppliedHeader = "X-Allotment-Applied"

// DoorRoute is where an applied rule sends one call.
type DoorRoute struct {
	// Group is the rule's group id (16 hex digits).
	Group string
	// Stamp names this apply of the rule: a shadow judged after a revert
	// and a new apply is not counted against the new rule.
	Stamp string
	// BaseURL is the rule's profile's base URL, as the profile names it
	// (a trailing /v1 is the wire's, not the server's). "" is the door's
	// own server.
	BaseURL string
	// Model is the rule's model.
	Model string
	// Key is the profile's key, sent only to another server. Never
	// recorded.
	Key string
	// ShadowEvery is N: the first applied call and every Nth after it are
	// also sent to the original model.
	ShadowEvery int
}

// ShadowResult is the rule book's verdict on one shadow.
type ShadowResult struct {
	// Verdict is "pass", "miss", or "none: why" when the shadow gave no
	// verdict (the original model did not answer, the rule is gone).
	Verdict string
	// Demoted is the reason the rule was turned off by this shadow, or "".
	Demoted string
}

// DoorRules is the applied rules a door reads.
type DoorRules interface {
	// Route answers the rule for a call of a caller, template and model.
	Route(caller, template, model string) (DoorRoute, bool)
	// Judge holds the small model's answer against the original's and
	// keeps the rule's running pass rate.
	Judge(r DoorRoute, small Answer, smallStatus int, orig Answer, origStatus int) ShadowResult
	// Fallback counts an applied call the small model could not answer,
	// sent to the original model instead, as a miss of the rule.
	Fallback(r DoorRoute, reason string) ShadowResult
}

// ScriptOutcome is the result of running a local script rule on one call
// (ADR-0036, points 2(a) and 2(c)).
type ScriptOutcome struct {
	Answer Answer
	// PassThrough is true when a parameterized script's lookup score is
	// below its threshold: the call goes to the original model without
	// counting as a rule miss or demoting the rule.
	PassThrough bool
	// Err is a matched-call failure (extraction, schema validation,
	// sandbox error, or integrity mismatch): the door falls back once to
	// the original model and counts a miss toward demotion.
	Err string
}

// DoorScriptRoute is a verified local script rule served at the door
// with zero GPU lease and zero token cost.
type DoorScriptRoute struct {
	Group       string
	Stamp       string
	Form        string
	ShadowEvery int
	Run         func(ctx context.Context, body []byte) ScriptOutcome
}

// DoorScriptRules is an optional interface implemented by a DoorRules
// book that also serves verified local script rules (ADR-0036 2(a) and
// 2(c)).
type DoorScriptRules interface {
	ScriptRoute(caller, template, model string) (DoorScriptRoute, bool)
}

// ShadowLedger is a ledger that can claim the card for a shadow call in
// the scavenger band: a shadow fits or waits, and never takes the card
// from a lead.
type ShadowLedger interface {
	HoldShadow(ctx context.Context, holder, model string) (context.Context, func(), error)
}

// ShadowHolder is the caller name of a shadow call: the improver's.
const ShadowHolder = "improver"

// shadowWait bounds one shadow: the wait for the card and the answer. A
// local model call takes up to about 90 s on this kind of step; the
// improver's replays take up to 5 minutes, and a shadow waits behind the
// leads as well.
const shadowWait = 10 * time.Minute

// shadowAnswerCap is the most bytes of a shadow's answer the door reads.
const shadowAnswerCap = 8 << 20

// ruleHeaderWait bounds the wait for the small model's first byte. Past
// it the call goes to the original model. A local model can take some 90 s
// before the first byte of an answer that does not stream; five minutes
// is the improver's own bound for a replay.
var ruleHeaderWait = 5 * time.Minute

var groupRe = regexp.MustCompile(`^[0-9a-f]{16}$`)

// appliedOf is the rule a call came through another door by, or "".
func appliedOf(r *http.Request) string {
	g := strings.TrimSpace(r.Header.Get(AppliedHeader))
	if groupRe.MatchString(g) {
		return g
	}
	return ""
}

// serverOf is a profile base URL with the wire's /v1 taken off.
func serverOf(base string) string {
	return strings.TrimSuffix(strings.TrimRight(base, "/"), "/v1")
}

// sameServer reports whether a rule's model runs on the door's own server.
func (d *Door) sameServer(rt DoorRoute) bool {
	if rt.BaseURL == "" {
		return true
	}
	return SameEndpoint(rt.BaseURL, d.upstream.String()) || (d.Self != "" && SameEndpoint(rt.BaseURL, d.Self))
}

// withModel is a body with its model changed. Every other field keeps its
// bytes.
func withModel(body []byte, model string) ([]byte, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(body, &m) != nil {
		return nil, false
	}
	b, _ := json.Marshal(model)
	m["model"] = b
	out, err := json.Marshal(m)
	return out, err == nil
}

// keyHeader reports whether a header could hold a key, as secretsOf reads
// it.
func keyHeader(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "key") || strings.Contains(n, "token") || strings.Contains(n, "secret") ||
		strings.Contains(n, "auth") || strings.Contains(n, "cookie")
}

// proxyTo is the door's proxy to another server, made once for each.
func (d *Door) proxyTo(server string) (*httputil.ReverseProxy, error) {
	if p, ok := d.proxies.Load(server); ok {
		return p.(*httputil.ReverseProxy), nil
	}
	u, err := url.Parse(server)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("the rule's base URL %q is not a server's URL", server)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = ruleHeaderWait
	p := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(u)
			r.Out.Host = u.Host
			r.Out.Header.Del("Accept-Encoding")
		},
		Transport:      tr,
		FlushInterval:  -1,
		ModifyResponse: readAnswer,
		ErrorHandler:   d.proxyError,
	}
	got, _ := d.proxies.LoadOrStore(server, p)
	return got.(*httputil.ReverseProxy), nil
}

// ruled is one call that an applied rule sends on.
type ruled struct {
	rt DoorRoute
	// same is true when the rule's model runs on the door's server.
	same bool
	// asked is the caller's body and model.
	asked      []byte
	askedModel string
	// proxy is the proxy to the rule's server.
	proxy *httputil.ReverseProxy
	// outPath overrides r.URL.Path on routes that name the model in the URL
	// path (such as Gemini :generateContent).
	outPath string
	// shadow is true when this call is also sent to the original model.
	shadow bool
	// release gives back the local door's lease on the rule's model, or
	// is nil.
	release func()
}

// applyRule finds the rule for a call and readies it, or answers nil. A
// rule that cannot be followed is logged and the call goes as asked.
func (d *Door) applyRule(r *http.Request, route string, body []byte, model, template string) *ruled {
	if d.Rules == nil || isUnrecordedCall(route) || appliedOf(r) != "" {
		return nil
	}
	rt, ok := d.Rules.Route(callerOf(r), template, model)
	if !ok || rt.Model == "" || SameModel(rt.Model, model) {
		return nil
	}
	gPrefix, _, gAction, isGemini := geminiCall(route)
	nb := body
	if !isGemini {
		var ok bool
		nb, ok = withModel(body, rt.Model)
		if !ok {
			return nil
		}
	}
	c := &ruled{rt: rt, same: d.sameServer(rt), asked: body, askedModel: model}
	// Even on the door's own server the rule's call has its own proxy: it
	// waits for the first byte at most ruleHeaderWait, then falls back.
	server := d.upstream.String()
	if !c.same {
		server = serverOf(rt.BaseURL)
		u, err := url.Parse(server)
		if err == nil && u.Scheme == "http" && !LoopbackHost(u.Hostname()) && rt.Key != "" {
			d.Log(fmt.Sprintf("door: rule %s would send its key in clear text to %s; the call goes as asked", rt.Group, u.Host))
			return nil
		}
	}
	p, err := d.proxyTo(server)
	if err != nil {
		d.Log(fmt.Sprintf("door: rule %s: %v; the call goes as asked", rt.Group, err))
		return nil
	}
	c.proxy = p
	if isGemini {
		c.outPath = gPrefix + rt.Model + ":" + gAction
	}
	// The body goes on with the rule's model.
	r.Body = io.NopCloser(bytes.NewReader(nb))
	r.ContentLength = int64(len(nb))
	return c
}

// sample counts an applied call of a rule and reports whether it is
// shadowed: the first, and every Nth after it. While a shadow of the rule
// runs, no other starts; the next call is shadowed in its place.
func (d *Door) sample(rt DoorRoute) bool {
	n := rt.ShadowEvery
	if n < 1 {
		n = 1
	}
	d.shadowMu.Lock()
	defer d.shadowMu.Unlock()
	if d.shadowCount == nil {
		d.shadowCount, d.shadowDue, d.shadowBusy = map[string]int{}, map[string]bool{}, map[string]bool{}
	}
	key := rt.Group + "\x00" + rt.Stamp
	k := d.shadowCount[key]
	d.shadowCount[key] = k + 1
	due := k%n == 0 || d.shadowDue[key]
	if !due {
		return false
	}
	if d.shadowBusy[key] {
		d.shadowDue[key] = true
		return false
	}
	d.shadowDue[key] = false
	d.shadowBusy[key] = true
	return true
}

func (d *Door) shadowDone(rt DoorRoute, verdict bool) {
	d.shadowMu.Lock()
	defer d.shadowMu.Unlock()
	key := rt.Group + "\x00" + rt.Stamp
	d.shadowBusy[key] = false
	if !verdict {
		// No verdict: the next applied call tries again.
		d.shadowDue[key] = true
	}
}

// outbound is the request the rule's server gets: the caller's, with the
// caller's keys left out and the profile's key set when that server is
// another one.
func (c *ruled) outbound(r *http.Request) *http.Request {
	out := r.Clone(r.Context())
	out.Body = r.Body
	if c.outPath != "" {
		out.URL.Path = c.outPath
		out.URL.RawPath = ""
	}
	out.Header.Set(AppliedHeader, c.rt.Group)
	if c.same {
		return out
	}
	for name := range out.Header {
		if keyHeader(name) {
			out.Header.Del(name)
		}
	}
	q := out.URL.Query()
	if len(q) > 0 {
		// A key in the query was meant for the door's upstream too.
		out.URL.RawQuery = ""
	}
	if c.rt.Key != "" {
		out.Header.Set("Authorization", "Bearer "+c.rt.Key)
	}
	return out
}

// shadowAnswer is the original model's answer to a shadow call.
type shadowAnswer struct {
	ans     Answer
	status  int
	seconds float64
	// none is why there is no answer to judge, or "".
	none string
	// truncated names the output when it was cut at the record's cap.
	cut bool
}

// startShadow sends the caller's own call to the original model on the
// door's own upstream, in the background. The answer comes on the
// channel. The caller's headers go as they came: they were meant for this
// upstream. On the local door the call waits for a scavenger claim on
// the original model, unless a live lease runs it.
func (d *Door) startShadow(r *http.Request, route string, c *ruled) <-chan shadowAnswer {
	out := make(chan shadowAnswer, 1)
	hdr := r.Header.Clone()
	hdr.Del("Accept-Encoding")
	hdr.Del(AppliedHeader)
	hdr.Set(DoorHolderHeader, ShadowHolder)
	target := *d.upstream
	target.Path = strings.TrimRight(target.Path, "/") + r.URL.Path
	target.RawQuery = r.URL.RawQuery
	d.shadows.Add(1)
	go func() {
		defer d.shadows.Done()
		out <- d.shadowCall(target.String(), hdr, c)
	}()
	return out
}

func (d *Door) shadowCall(target string, hdr http.Header, c *ruled) shadowAnswer {
	ctx, cancel := context.WithTimeout(d.shadowCtx, shadowWait)
	defer cancel()
	if d.Ledger != nil {
		runs, err := d.Ledger.Runs(ctx, c.askedModel)
		if err != nil {
			return shadowAnswer{none: "none: the ledger cannot be read"}
		}
		if !runs {
			sl, ok := d.Ledger.(ShadowLedger)
			if !ok {
				return shadowAnswer{none: "none: no scavenger claim can be made"}
			}
			lctx, done, err := sl.HoldShadow(ctx, ShadowHolder, c.askedModel)
			if err != nil {
				return shadowAnswer{none: "none: the card was not free for the original model"}
			}
			defer done()
			cctx, ccancel := context.WithCancel(ctx)
			defer ccancel()
			stop := context.AfterFunc(lctx, ccancel)
			defer stop()
			ctx = cctx
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(c.asked))
	if err != nil {
		return shadowAnswer{none: "none: " + err.Error()}
	}
	req.Header = hdr
	start := time.Now()
	resp, err := d.shadowClient.Do(req)
	if err != nil {
		return shadowAnswer{none: "none: the original model's server did not answer", seconds: time.Since(start).Seconds()}
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, shadowAnswerCap))
	sec := float64(time.Since(start).Milliseconds()) / 1000
	if err != nil {
		return shadowAnswer{none: "none: the original model's answer broke off", status: resp.StatusCode, seconds: sec}
	}
	a := ReadAnswer(resp.Header.Get("Content-Type"), resp.StatusCode, b)
	var cut bool
	a.Output, cut = capText(a.Output, RecordBodyCap)
	return shadowAnswer{ans: a, status: resp.StatusCode, seconds: sec, cut: cut}
}

// judgeShadow waits for the shadow's answer, has the rule book judge it,
// and records the shadow as the improver's call. It runs after the caller
// has its answer.
func (d *Door) judgeShadow(c *ruled, route, template, start string, small Answer, smallStatus int, orig <-chan shadowAnswer, secrets []string, fellBack bool) {
	d.shadows.Add(1)
	go func() {
		defer d.shadows.Done()
		o := <-orig
		res := ShadowResult{Verdict: o.none}
		if fellBack {
			// The fallback counted the miss already.
			res.Verdict = "none: the call fell back to the original model"
		} else if o.none == "" {
			res = d.Rules.Judge(c.rt, small, smallStatus, o.ans, o.status)
		}
		d.shadowDone(c.rt, res.Verdict == "pass" || res.Verdict == "miss")
		if res.Demoted != "" {
			d.Log(fmt.Sprintf("door: rule %s demoted: %s", c.rt.Group, res.Demoted))
		}
		if d.Recorder == nil {
			return
		}
		rec := CallRecord{Time: start, Door: d.Name, Caller: ShadowHolder, Route: route, Model: c.askedModel,
			Template: template, Status: o.status, Seconds: o.seconds, Applied: c.rt.Group,
			Shadow: res.Verdict, Demoted: res.Demoted}
		rec.Request, rec.Truncated = recordBody(c.asked)
		if o.none == "" {
			rec.Output, rec.ToolCalls, rec.Stop = o.ans.Output, o.ans.ToolCalls, o.ans.Stop
			rec.TokensIn, rec.TokensOut = o.ans.TokensIn, o.ans.TokensOut
			if o.status >= 400 {
				rec.Error, _ = capText(o.ans.Error, errorCap)
			}
			if o.cut {
				rec.Truncated = append(rec.Truncated, "output")
			}
		}
		d.Recorder.Add(rec, secrets)
	}()
}

// serveScript checks whether an applied local script rule matches the
// call and serves it with zero GPU lease. It returns true when the call
// has been answered (either by the script or by its one-shot fallback to
// the original model), or false when no script rule applies (or on a
// low-similarity pass-through) so the normal path handles the call.
func (d *Door) serveScript(w http.ResponseWriter, r *http.Request, route string, body []byte, model, template string) bool {
	if d.Rules == nil || unrecordedCalls[route] || appliedOf(r) != "" {
		return false
	}
	sr, ok := d.Rules.(DoorScriptRules)
	if !ok {
		return false
	}
	sroute, matched := sr.ScriptRoute(callerOf(r), template, model)
	if !matched || sroute.Run == nil {
		return false
	}
	start := time.Now()
	out := sroute.Run(r.Context(), body)
	if out.PassThrough {
		return false
	}
	rt := DoorRoute{Group: sroute.Group, Stamp: sroute.Stamp, Model: "script", ShadowEvery: sroute.ShadowEvery}
	c := &ruled{rt: rt, asked: body, askedModel: model}
	record := d.Recorder != nil && !unrecordedCalls[route]
	peer := make(chan string, 1)
	local, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	remote, rerr := net.ResolveTCPAddr("tcp", r.RemoteAddr)
	if record && local != nil && rerr == nil {
		go func() { peer <- peerCommand(local, remote) }()
	} else {
		peer <- ""
	}
	if out.Err == "" {
		ct, respBody, synthOK := SynthAnswer(route, body, "script", out.Answer)
		if !synthOK {
			out.Err = fmt.Sprintf("route %s cannot synthesize a script response", route)
		} else {
			w.Header().Set("Content-Type", ct)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(respBody)
			secrets := secretsOf(r)
			if d.sample(rt) {
				orig := d.startShadow(r, route, c)
				d.judgeShadow(c, route, template, start.UTC().Format(time.RFC3339Nano), out.Answer, http.StatusOK, orig, secrets, false)
			}
			if record {
				zero := 0
				stop := out.Answer.Stop
				if stop == "" {
					stop = "stop"
				}
				rec := CallRecord{
					Time:       start.UTC().Format(time.RFC3339Nano),
					Door:       d.Name,
					Caller:     callerOf(r),
					Route:      route,
					Model:      "script",
					AskedModel: model,
					Template:   template,
					Status:     http.StatusOK,
					Applied:    sroute.Group,
					Seconds:    float64(time.Since(start).Milliseconds()) / 1000,
					Output:     out.Answer.Output,
					ToolCalls:  out.Answer.ToolCalls,
					Stop:       stop,
					TokensIn:   &zero,
					TokensOut:  &zero,
				}
				rec.Request, rec.Truncated = recordBody(body)
				d.Recorder.addWithPeer(rec, secrets, peer)
			}
			return true
		}
	}
	// Matched-template script error: count the miss (and demote if past bar)
	// before falling back once to the original model so concurrent calls
	// stop hitting the broken script right away.
	verdict := d.Rules.Fallback(rt, out.Err)
	if verdict.Demoted != "" {
		d.Log(fmt.Sprintf("door: rule %s demoted: %s", rt.Group, verdict.Demoted))
	}
	st := &callState{fellBack: out.Err}
	d.fallBack(w, r, c, st)
	fb := st.fb
	status := fb.status
	if status == 0 {
		status = http.StatusBadGateway
	}
	var ans Answer
	cut := false
	if fb.asm != nil {
		ans.Error = fb.asm.finish()
		ans.Output, cut = fb.asm.output()
		for _, t := range fb.asm.tools {
			ans.ToolCalls = append(ans.ToolCalls, *t)
		}
		ans.Stop, ans.TokensIn, ans.TokensOut = fb.asm.stop, fb.asm.in, fb.asm.out
	}
	if record {
		rec := CallRecord{
			Time:     start.UTC().Format(time.RFC3339Nano),
			Door:     d.Name,
			Caller:   callerOf(r),
			Route:    route,
			Model:    model,
			Template: template,
			Status:   status,
			Applied:  sroute.Group,
			Fallback: out.Err,
			Demoted:  verdict.Demoted,
			Seconds:  float64(time.Since(start).Milliseconds()) / 1000,
		}
		rec.Request, rec.Truncated = recordBody(body)
		if fb.asm != nil {
			rec.Error = ans.Error
			rec.Output = ans.Output
			if cut {
				rec.Truncated = append(rec.Truncated, "output")
			}
			rec.ToolCalls = ans.ToolCalls
			rec.Stop, rec.TokensIn, rec.TokensOut = ans.Stop, ans.TokensIn, ans.TokensOut
			rec.CacheReadTokens, rec.CacheWriteTokens = fb.asm.cacheRead, fb.asm.cacheWrite
		}
		d.Recorder.addWithPeer(rec, secretsOf(r), peer)
	}
	return true
}

// WaitShadows waits for the shadows that run: their calls, their
// verdicts and their records.
func (d *Door) WaitShadows() { d.shadows.Wait() }

// StopShadows ends the shadow calls that run, with no verdict, and every
// later one at once: the door is closing.
func (d *Door) StopShadows() { d.shadowStop() }

// shadowState is the door's count of applied calls, for the sampling.
type shadowState struct {
	shadowCtx   context.Context
	shadowStop  context.CancelFunc
	shadowMu    sync.Mutex
	shadowCount map[string]int
	shadowDue   map[string]bool
	shadowBusy  map[string]bool
	shadows     sync.WaitGroup
}
