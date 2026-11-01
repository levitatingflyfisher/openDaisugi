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
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The door is the one way to a model server. The hooks of the router and
// of Pando claim before they call, but a caller that goes straight to the
// server's port claims nothing, and the ledger then grants the card to a
// job while the server loads a model on it. So the server listens where
// only the door reaches it, and the door stands on the port the callers
// know. Its rule: no call that can load a model goes through unless a
// live lease runs that model. A caller with no lease gets one from the
// door, in the queue like any other claim.

// DoorLedger is the door's whole view of the ledger.
type DoorLedger interface {
	// Runs reports whether a live lease on a graphics card of this
	// machine runs the model.
	Runs(ctx context.Context, model string) (bool, error)
	// Hold waits for a lease of the holder and the model. The function
	// it answers is called when the call is over.
	Hold(ctx context.Context, holder, model string) (context.Context, func(), error)
}

// DoorHolder is the holder of a claim the door makes for a caller that
// did not name itself.
const DoorHolder = "door"

// DoorHolderHeader lets a caller name itself. The name is a label in the
// ledger and gives no rights: the owner of the claim is the door.
const DoorHolderHeader = "X-Allotment-Holder"

// maxDoorBody is the largest body of a model call the door reads. A
// chat with pictures is large; nothing honest is larger than this.
const maxDoorBody = 64 << 20

// doorRetryS is the Retry-After of a call that got no lease.
const doorRetryS = 5

// modelCalls are the calls that can load a model. Each names its model
// in the JSON body.
var modelCalls = map[string]bool{
	"/api/generate":        true,
	"/api/chat":            true,
	"/api/embed":           true,
	"/api/embeddings":      true,
	"/v1/chat/completions": true,
	"/v1/completions":      true,
	"/v1/embeddings":       true,
	"/v1/responses":        true,
	// The Anthropic Messages wire. Token counting names a model too, and
	// a local server may load it to count.
	"/v1/messages":              true,
	"/v1/messages/count_tokens": true,
}

// unrecordedCalls pass as model calls but are not recorded: they ask no
// question of the model.
var unrecordedCalls = map[string]bool{
	"/v1/messages/count_tokens": true,
}

// geminiRoute matches native Gemini generateContent, streamGenerateContent,
// and countTokens routes, capturing the model name and action.
var geminiRoute = regexp.MustCompile(`^(/v1(?:beta)?/models/)([A-Za-z0-9._-]+):(generateContent|streamGenerateContent|countTokens)$`)

func geminiCall(path string) (prefix, model, action string, ok bool) {
	m := geminiRoute.FindStringSubmatch(path)
	if m == nil {
		return "", "", "", false
	}
	return m[1], m[2], m[3], true
}

func isModelCall(path string) bool {
	if modelCalls[path] {
		return true
	}
	_, _, _, ok := geminiCall(path)
	return ok
}

func isUnrecordedCall(path string) bool {
	if unrecordedCalls[path] {
		return true
	}
	_, _, action, ok := geminiCall(path)
	return ok && action == "countTokens"
}

// plainPosts are the calls with a body that load no model on the card.
var plainPosts = map[string]bool{
	"POST /api/show":     true,
	"POST /api/pull":     true,
	"POST /api/push":     true,
	"POST /api/create":   true,
	"POST /api/copy":     true,
	"DELETE /api/delete": true,
}

// Door is the handler. Make one with NewDoor.
type Door struct {
	Ledger DoorLedger
	// Wait is how long a call waits for the card before it gets 503.
	Wait time.Duration
	// Log gets one line for each claim the door makes and each refusal.
	Log func(string)
	// Sizes is the table the door's claims are sized from, for the caller
	// to keep fresh with its Run. Nil when the claims have no size.
	Sizes *ModelSizes
	// Name is "local" for the door in front of this machine's model
	// server, or the name of a record door.
	Name string
	// Recorder gets a record of each model call the door passes, or nil
	// for none.
	Recorder *Recorder
	// Rules is the improver's applied rules, or nil for none.
	Rules DoorRules
	// Self is the URL the callers reach this door at, or "". A rule whose
	// base URL is the door itself runs on the door's own server.
	Self     string
	proxy    *httputil.ReverseProxy
	upstream *url.URL
	// proxies are the proxies to the servers of applied rules.
	proxies      sync.Map
	shadowClient *http.Client
	shadowState
}

// NewDoor makes a door in front of the model server at upstream.
func NewDoor(upstream string, ledger DoorLedger) (*Door, error) {
	u, err := url.Parse(upstream)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("the door needs the URL of the model server, not %q", upstream)
	}
	p := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(u)
			r.Out.Host = u.Host
			// The transport then asks for gzip itself and unpacks it, so
			// the record reads the answer as text.
			r.Out.Header.Del("Accept-Encoding")
		},
		// A model server streams its answer token by token.
		FlushInterval:  -1,
		ModifyResponse: readAnswer,
	}
	d := &Door{Ledger: ledger, Wait: 20 * time.Second, Log: func(string) {}, Name: "local", proxy: p,
		upstream: u, shadowClient: &http.Client{}}
	d.shadowCtx, d.shadowStop = context.WithCancel(context.Background())
	p.ErrorHandler = d.proxyError
	return d, nil
}

// recordDoorName is the form of a record door's name.
var recordDoorName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// NewRecordDoor makes a door that records and claims nothing: in front of
// a paid OpenAI- or Anthropic-compatible upstream (a Bifrost-style base
// URL, or https://api.anthropic.com), or a local model server that holds
// a serving lease of its own. It passes every header of the caller
// untouched: Authorization, x-api-key and the anthropic-* headers. A key goes only over
// https, so an http upstream must be on this machine.
func NewRecordDoor(name, upstream string) (*Door, error) {
	if !recordDoorName.MatchString(name) || name == "local" {
		return nil, fmt.Errorf("a record door's name is lower-case letters, digits, dashes and underscores, and not \"local\": not %q", name)
	}
	u, err := url.Parse(upstream)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("the record door %s needs the URL of its upstream, not %q", name, upstream)
	}
	if u.Scheme == "http" && !LoopbackHost(u.Hostname()) {
		return nil, fmt.Errorf("the record door %s would send keys in clear text to %s: use https", name, u.Host)
	}
	d, err := NewDoor(upstream, nil)
	if err != nil {
		return nil, err
	}
	d.Name = name
	return d, nil
}

// LoopbackHost reports whether a host name or address is this machine.
func LoopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// SameModel reports whether a lease's model is the model a call names.
// A name with no tag means the tag "latest", as the model server reads it.
func SameModel(a, b string) bool {
	return a != "" && b != "" && withTag(a) == withTag(b)
}

// doorCall is what the door reads of a model call's body.
type doorCall struct {
	Model     any             `json:"model"`
	KeepAlive json.RawMessage `json:"keep_alive"`
	Prompt    json.RawMessage `json:"prompt"`
	Messages  []any           `json:"messages"`
	Input     json.RawMessage `json:"input"`
}

// unloads reports whether a call only unloads its model: keep_alive 0
// and nothing to answer. The allotment itself sends this form.
func (c doorCall) unloads() bool {
	k := strings.Trim(string(bytes.TrimSpace(c.KeepAlive)), `"`)
	zero := k == "0" || k == "0s" || k == "0m"
	empty := func(r json.RawMessage) bool {
		s := string(bytes.TrimSpace(r))
		return s == "" || s == "null" || s == `""`
	}
	return zero && empty(c.Prompt) && empty(c.Input) && len(c.Messages) == 0
}

func (d *Door) refuse(w http.ResponseWriter, code int, msg string) {
	d.Log(fmt.Sprintf("door: %d %s", code, msg))
	w.Header().Set("Content-Type", "application/json")
	if code == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", fmt.Sprint(doorRetryS))
	}
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// holderOf is the holder of the door's claim for a call: "door", or
// "door:<name>" when the caller named itself. The name keeps letters,
// digits, dots, dashes and underscores; anything else becomes a dash.
func holderOf(r *http.Request) string {
	name := callerOf(r)
	if name == DoorHolder {
		return DoorHolder
	}
	return DoorHolder + ":" + name
}

// callerOf is the name a caller gave itself, cleaned as holderOf says,
// or "door".
func callerOf(r *http.Request) string {
	name := strings.TrimSpace(r.Header.Get(DoorHolderHeader))
	if name == "" {
		return DoorHolder
	}
	if len(name) > 40 {
		name = name[:40]
	}
	clean := strings.Map(func(c rune) rune {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '-', c == '_':
			return c
		}
		return '-'
	}, name)
	return clean
}

func (d *Door) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimRight(r.URL.Path, "/")
	if r.Method == http.MethodGet && path == DoorStatusPath {
		d.status(w)
		return
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead || plainPosts[r.Method+" "+path] ||
		(r.Method == http.MethodPost && strings.HasPrefix(path, "/api/blobs/")) {
		d.proxy.ServeHTTP(w, r)
		return
	}
	if r.Method != http.MethodPost || !isModelCall(path) {
		// A call the door does not know could load a model unseen.
		d.refuse(w, http.StatusForbidden, fmt.Sprintf("the allotment door does not know the call %s %s, so it does not pass it.", r.Method, r.URL.Path))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxDoorBody))
	if err != nil {
		d.refuse(w, http.StatusRequestEntityTooLarge, "the allotment door could not read the body of the call, or it is too large.")
		return
	}
	var call doorCall
	model := ""
	if _, gModel, _, isGemini := geminiCall(path); isGemini {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
			d.refuse(w, http.StatusBadRequest, "the allotment door needs a JSON object body for a Gemini model call.")
			return
		}
		model = gModel
	} else {
		if err := json.Unmarshal(body, &call); err == nil {
			model, _ = call.Model.(string)
		}
		if model == "" {
			d.refuse(w, http.StatusBadRequest, "the allotment door needs the name of the model in the body of the call.")
			return
		}
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	if call.unloads() {
		d.proxy.ServeHTTP(w, r)
		return
	}
	template := ""
	if d.Rules != nil || d.Recorder != nil {
		template = TemplateHash(body)
	}
	// A verified local script rule (ADR-0036 2(a) / 2(c)) answers on CPU
	// with zero GPU lease, falling back once to the original model on error.
	if d.serveScript(w, r, path, body, model, template) {
		return
	}
	// An applied rule may send the call to a smaller model.
	c := d.applyRule(r, path, body, model, template)
	sent := model
	if c != nil {
		sent = c.rt.Model
	}
	if d.Ledger == nil || (c != nil && !c.same) {
		// A record door: the upstream's card is not this ledger's. Nor is
		// the card of the server an applied rule sends the call to.
		d.pass(w, r, path, body, model, template, c)
		return
	}
	runs, err := d.Ledger.Runs(r.Context(), sent)
	if err != nil {
		// Closed, never open: with no ledger nobody knows who has the card.
		d.refuse(w, http.StatusServiceUnavailable, "the allotment door cannot read the ledger, so no model call passes: "+err.Error())
		return
	}
	if runs {
		d.pass(w, r, path, body, model, template, c)
		return
	}
	holder := holderOf(r)
	ctx, cancel := context.WithTimeout(r.Context(), d.Wait)
	_, done, err := d.Ledger.Hold(ctx, holder, sent)
	cancel()
	if err != nil {
		why := err.Error()
		if errors.Is(err, context.DeadlineExceeded) {
			why = fmt.Sprintf("the card was not free within %s", d.Wait)
		}
		d.refuse(w, http.StatusServiceUnavailable, fmt.Sprintf(
			"no lease on the card for %s (%s). Try again, or wait in the queue with: daisugi allotment run --model %s -- COMMAND", sent, why, sent))
		return
	}
	var once sync.Once
	release := func() { once.Do(done) }
	defer release()
	if c != nil {
		// A fallback gives the small model's lease back before it claims
		// the original model.
		c.release = release
	}
	d.Log(fmt.Sprintf("door: claimed for %s, model %s", holder, sent))
	d.pass(w, r, path, body, model, template, c)
}

// ledgerDoor is the real DoorLedger: the status of this machine's
// arbiter, and a leaser for the door's own claims.
type ledgerDoor struct {
	c *Client
	l *Leaser
	// shadow claims the card for the shadows of applied rules, in the
	// scavenger band.
	shadow *Leaser
	// cardMB is the size of the graphics card at the last status read.
	cardMB atomic.Int64
}

// NewDoorLedger is the ledger of a door whose own claims are of band.
// Its claims take their size from sizes. With nil, or for a model the
// table does not know, a claim is for the whole card.
func NewDoorLedger(c *Client, band Band, sizes *ModelSizes) DoorLedger {
	d := &ledgerDoor{c: c, l: NewLeaser(c, band, DoorHolder), shadow: NewLeaser(c, Scavenger, ShadowHolder)}
	if sizes != nil {
		d.l.size = func(model string) int {
			mb := sizes.MB(model)
			// A model larger than the card spills to the CPU and takes
			// all of the card. The ledger refuses a claim above the card.
			if card := int(d.cardMB.Load()); card == 0 || mb >= card {
				return 0
			}
			return mb
		}
		d.shadow.size = d.l.size
	}
	return d
}

func (d *ledgerDoor) Runs(ctx context.Context, model string) (bool, error) {
	var st StatusReply
	if err := d.c.Call(ctx, "allotment.status", struct{}{}, &st); err != nil {
		return false, err
	}
	if st.Refused != nil {
		return false, errors.New(st.Refused.Message)
	}
	for _, card := range st.Cards {
		if card.GPU == RAMCard {
			continue
		}
		d.cardMB.Store(int64(card.VRAMTotalMB))
		for _, l := range card.Leases {
			// A yielding lease still has the card until it is gone.
			if SameModel(l.Model, model) {
				return true, nil
			}
		}
	}
	return false, nil
}

func (d *ledgerDoor) Hold(ctx context.Context, holder, model string) (context.Context, func(), error) {
	return d.l.Hold(ctx, holder, model)
}

func (d *ledgerDoor) HoldShadow(ctx context.Context, holder, model string) (context.Context, func(), error) {
	return d.shadow.Hold(ctx, holder, model)
}
