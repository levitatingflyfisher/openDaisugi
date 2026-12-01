package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// SessionCookieName is the HttpOnly, SameSite=Strict session cookie minted by
// POST /api/login after validating an operator or named bearer token.
const SessionCookieName = "coppice_session"

const sessionCookieDomainTag = "coppice-session-v1:"

func computeSessionMAC(token, name string) string {
	mac := hmac.New(sha256.New, []byte(token))
	_, _ = mac.Write([]byte(sessionCookieDomainTag + name))
	return hex.EncodeToString(mac.Sum(nil))
}

func formatSessionCookie(token, name string) string {
	return name + ":" + computeSessionMAC(token, name)
}

// sameOriginOK rejects cross-origin mutating requests when authenticating via
// session cookie or exchanging a token at /api/login.
func sameOriginOK(r *http.Request) bool {
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if origin == "null" {
			return false
		}
		ou, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(ou.Host, r.Host) {
			return false
		}
	}
	if sfs := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")); sfs != "" && strings.EqualFold(sfs, "cross-site") {
		return false
	}
	return true
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// cookieWho verifies the HMAC-signed coppice_session cookie against the current
// TokenStore. Rotating the operator token or revoking a named token immediately
// invalidates any previously issued session cookie.
func (s *Server) cookieWho(r *http.Request) (name string, present bool, ok bool) {
	ck, err := r.Cookie(SessionCookieName)
	if err != nil || ck == nil {
		return "", false, false
	}
	raw := strings.TrimSpace(ck.Value)
	if raw == "" {
		return "", false, false
	}
	colon := strings.IndexByte(raw, ':')
	if colon < 0 {
		return "", true, false
	}
	who := raw[:colon]
	gotMAC := raw[colon+1:]
	if gotMAC == "" {
		return "", true, false
	}

	var stored string
	if who == "" {
		stored, err = s.opts.Tokens.Load()
	} else {
		if CheckName(who) != nil {
			return "", true, false
		}
		stored, err = s.opts.Tokens.Lookup(who)
	}
	if err != nil || stored == "" {
		return "", true, false
	}
	wantMAC := computeSessionMAC(stored, who)
	if subtle.ConstantTimeCompare([]byte(gotMAC), []byte(wantMAC)) != 1 {
		return "", true, false
	}
	return who, true, true
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	isHTTPS := r.TLS != nil
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   maxAge,
	})
}

// handleLogin exchanges a bearer token (from Authorization header or JSON body
// {"token":"..."}) for an HMAC-signed HttpOnly; SameSite=Strict session cookie.
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if refuseView(w, r) {
		return
	}
	if !sameOriginOK(r) {
		writeErr(w, http.StatusForbidden, "Cross-origin POST /api/login is forbidden.")
		return
	}
	addr := clientAddr(r)
	if s.bans.Banned(addr) {
		s.opts.Log.Warn("web: refused a banned address", "addr", addr, "path", r.URL.Path)
		writeErr(w, http.StatusTooManyRequests, "Too many bad tokens. Wait one minute.")
		return
	}

	candidate := bearerFrom(r)
	if candidate == "" {
		body, err := io.ReadAll(io.LimitReader(r.Body, 4096))
		if err == nil && len(body) > 0 && utf8.Valid(body) {
			var req struct {
				Token string `json:"token"`
			}
			if json.Unmarshal(body, &req) == nil {
				candidate = strings.TrimSpace(req.Token)
			}
		}
	}
	if candidate == "" {
		refuseNoToken(w)
		return
	}
	name, ok := s.opts.Tokens.Who(candidate)
	if !ok {
		s.bans.Fail(addr)
		s.opts.Log.Warn("web: refused a bad login token", "addr", addr, "path", r.URL.Path)
		writeErr(w, http.StatusUnauthorized, "Bad token. Run coppice web token to see the current one.")
		return
	}

	s.setSessionCookie(w, r, formatSessionCookie(candidate, name), 7*24*3600)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"authenticated": true,
		"name":          name,
	})
}

// handleLogout clears the HttpOnly session cookie.
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if refuseView(w, r) {
		return
	}
	if !sameOriginOK(r) {
		writeErr(w, http.StatusForbidden, "Cross-origin POST /api/logout is forbidden.")
		return
	}
	s.setSessionCookie(w, r, "", -1)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"authenticated": false,
	})
}
