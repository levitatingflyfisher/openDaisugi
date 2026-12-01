package web

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/opendaisugi/coppice/internal/willow"
)

// Options is everything the phone server needs. Dial is the only door to
// coppice-server; Tokens is the only wall in front of it. VoiceURL is a
// daisugi voice serve the owner started, for the record buttons; empty
// means the coppice server says where voice is, in voice.status.
type Options struct {
	Dial     Dialer
	Tokens   TokenStore
	Warden   AskChannel
	Push     *Publisher
	VoiceURL string
	// VoiceTokenFile is the token file VoiceURL's server checks. With none,
	// the web token goes to VoiceURL only when it is on this machine.
	VoiceTokenFile string
	// Views are the view plugins served under /plugins.
	Views []View
	// ExtraDataDirs are daisugi data directories beside the configured one
	// whose cards the floor shows too: the steward's work dir, where its
	// branching spawns open their cards.
	ExtraDataDirs []string
	// ViewLib is the library the views share, served at /plugins/_lib/.
	// Only its JavaScript files are served.
	ViewLib fs.FS
	// Events is the ring of recent state events that /api/events reads.
	// Serve makes one and feeds it. With none, the route refuses.
	Events *EventRing
	Log    *slog.Logger
	Now    func() time.Time
	// Listening, when set, gets the addresses Serve listens on, once every
	// one of them is bound.
	Listening func(addrs []string)
	// CertCheckEvery is how often Serve checks a tailscale certificate
	// again while it runs. Zero means CertCheckEvery, once a day.
	CertCheckEvery time.Duration
	// WaitForTailnet is true for a saved phone server at boot: when the
	// tailnet is not up yet, loopback serves at once and the tailnet is
	// bound when it comes. A foreground serve fails instead.
	WaitForTailnet bool
	// TailnetRetry is the first wait between two tries to bind the
	// tailnet. Zero means TailnetRetryFirst.
	TailnetRetry time.Duration
	// ServingFile, when set, is where a tailscale serve says which
	// certificate it serves, for floor.facts.
	ServingFile string
	// BusyRetry is how long AutoStart waits before it tries a taken port
	// again. Zero means BusyRetryEvery.
	BusyRetry time.Duration
	// WillowRoomsRoot overrides the directory holding local Willow rooms.
	// Empty resolves <data_dir>/rooms via daisugi/datahome rules.
	WillowRoomsRoot string
	// WillowResponder, when non-nil, listens for qualifying human Willow room
	// posts (via HTTP POST and background disk watching in Serve) and posts
	// verified bot_reply responses back into the room.
	WillowResponder *willow.Responder
	// WillowAutoSync optionally injects a configured AutoSync manager. When nil,
	// New creates a default AutoSync manager so remote rooms auto-sync in Serve
	// and manual /sync requests serialize cleanly with background syncs.
	WillowAutoSync *willow.AutoSync
	// LookPath overrides exec.LookPath for fresh-install agent discovery in tests.
	LookPath func(string) (string, error)
	// BackendProbeTimeout overrides the default 40ms loopback probe timeout.
	BackendProbeTimeout time.Duration
	// BackendProbeSpecs optionally overrides local runtime probe URLs for tests.
	BackendProbeSpecs []BackendDiscoverSpec
	// SkinDir optionally mounts an external skin directory at /skins/custom/
	// via os.DirFS with strict path traversal protection.
	SkinDir string
	// PersonasDir overrides ~/.opendaisugi/personas for runtime SOUL.md + soul.json
	// overlay loading and POST /api/personas creation.
	PersonasDir string
	// MediaDir overrides <data_home>/media for content-addressed media uploads.
	MediaDir string
	// RAMHUDPath overrides ~/.local/state/ram-checkin/hud.json for GET /api/system/ram tests.
	RAMHUDPath string
	// ProcDir overrides /proc for GET /api/system/ram fallback tests.
	ProcDir string
	// PairingURL is the public base URL rendered in /api/state and /api/qr.svg.
	// Any secret token in query or fragment is stripped before exposure.
	PairingURL string
	// Tailscale indicates HTTPS Tailscale serve mode.
	Tailscale bool
	// TailscaleHTTP indicates plain-HTTP strict Tailscale CGNAT bind mode.
	TailscaleHTTP bool
}

// BusyRetryEvery is how often the coppice server's phone server tries a
// port another process holds.
const BusyRetryEvery = 10 * time.Second

// Server is the HTTP surface for the websocket that carries coppice's own
// protocol to the phone.
type Server struct {
	opts           Options
	bans           *Banlist
	mux            *http.ServeMux
	willowAutoSync *willow.AutoSync
	wsLive         atomic.Int64
	rev            atomic.Uint64
}

func New(opts Options) (*Server, error) {
	if opts.Dial == nil {
		return nil, errors.New("web: no dialer. Pass Options.Dial")
	}
	if opts.Tokens.Path == "" {
		return nil, errors.New("web: no token store. Pass Options.Tokens")
	}
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	autoSync := opts.WillowAutoSync
	if autoSync == nil {
		autoSync = willow.NewAutoSync(willow.AutoSyncConfig{})
	}
	s := &Server{
		opts:           opts,
		bans:           NewBanlist(opts.Now),
		mux:            http.NewServeMux(),
		willowAutoSync: autoSync,
	}
	if opts.WillowResponder != nil {
		resp := opts.WillowResponder
		autoSync.SetOnSync(func(_ string, roomDir string, res willow.SyncResult, err error) {
			if err == nil && res.PulledEvents > 0 {
				go func() {
					_, _ = resp.ScanRoom(context.Background(), roomDir)
				}()
			}
		})
		resp.AttachOnReplyInDir(func(_ string, roomDir string, reply willow.RoomEvent) {
			autoSync.NotifyLocalPost(roomDir, reply)
		})
	}
	s.mux.HandleFunc("/ws", s.guard(s.handleWS))
	s.routes()
	s.viewRoutes()
	s.skinRoutes()
	s.personaOverlayRoutes()
	if err := RegisterStatic(s.mux); err != nil {
		return nil, err
	}
	return s, nil
}

// Handler wraps the mux so every response this server ever sends, the
// mux's own 404 or 405 included, carries the same security headers. A
// refusal is a response too, and the page holding the operator's token
// deserves the same protection whether the answer is yes or no.
func (s *Server) Handler() http.Handler { return securityHeaders(s.mux) }

// securityHeaders sets the four headers every response carries, then
// hands the request to next. Setting them here, once, ahead of routing,
// is what makes them stick even when no registered pattern matches the
// path or the method: the mux answers those itself, before any handler in
// this package would otherwise get the chance to set anything.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", csp)
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// liveWS is how many /ws handlers are running right now. A test drives this
// to zero to prove a closed browser connection actually ends its handler
// goroutine instead of leaving it running.
func (s *Server) liveWS() int64 { return s.wsLive.Load() }

// clientAddr is the host part of RemoteAddr. No supported path puts a proxy
// in front of this server, so a forwarding header is never trusted. Honoring
// one would let a caller pick its own ban bucket.
func clientAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// guard fails closed. A banned address, a missing token, or a wrong token
// never reaches the handler, and every refusal of a token is one log line.
// Only a wrong token is a strike toward a ban. A missing token guesses
// nothing, and a view on the floor page's address can send one with an
// image load, so it must not be able to ban that address.
func (s *Server) guard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if refuseView(w, r) {
			return
		}
		addr := clientAddr(r)
		if s.bans.Banned(addr) {
			s.opts.Log.Warn("web: refused a banned address", "addr", addr, "path", r.URL.Path)
			writeErr(w, http.StatusTooManyRequests, "Too many bad tokens. Wait one minute.")
			return
		}
		tok := bearerFrom(r)
		if tok != "" {
			name, ok := s.opts.Tokens.Who(tok)
			if !ok {
				s.bans.Fail(addr)
				s.opts.Log.Warn("web: refused a bad token", "addr", addr, "path", r.URL.Path)
				writeErr(w, http.StatusUnauthorized, "Bad token. Run coppice web token to see the current one.")
				return
			}
			next(w, withName(r, name))
			return
		}
		if name, present, ok := s.cookieWho(r); ok {
			if isMutatingMethod(r.Method) && !sameOriginOK(r) {
				writeErr(w, http.StatusForbidden, "Cross-origin mutating request refused.")
				return
			}
			next(w, withName(r, name))
			return
		} else if present {
			refuseNoToken(w)
			return
		}
		refuseNoToken(w)
	}
}

// nameKey marks a request with the name its token carries. The value is
// "" for the operator's own token.
type nameKey struct{}

// withName returns r marked with name.
func withName(r *http.Request, name string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), nameKey{}, name))
}

// nameOf is the name the request's token carries, or "" for none.
func nameOf(r *http.Request) string {
	name, _ := r.Context().Value(nameKey{}).(string)
	return name
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

// ViewRefusal is what a request from a view frame gets on every guarded
// route.
const ViewRefusal = "A view holds no token. It gets its data from the floor page."

// refuseView refuses a request whose Origin is null, which is what a
// sandboxed view frame sends. Such a request is never the floor page's
// own, so it is refused whatever token it carries. It is no ban strike:
// the floor page shares the address and must not be locked out by a view.
func refuseView(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Origin") != "null" {
		return false
	}
	writeErr(w, http.StatusForbidden, ViewRefusal)
	return true
}

// refuseNoToken answers a request that carries no token. It is no strike.
func refuseNoToken(w http.ResponseWriter) {
	writeErr(w, http.StatusUnauthorized, "Bad token. Run coppice web token to see the current one.")
}
