package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// The allotment routes: how a machine with no coppice server of its own,
// or a peer on the tailnet, reaches this machine's GPU lease ledger
// (ADR-0031). Each one forwards one allotment verb to the coppice server
// and answers with its result.
//
// A claim that comes this way is always marked remote. Its owner is then
// the name the caller's token carries, and the guard of an offered card
// applies: the remote ceiling, and the host's free RAM. Nothing in the
// body can lift that.

// allotBodyMax bounds the body of an allotment request.
const allotBodyMax = 64 << 10

func (s *Server) allotmentRoutes() {
	for _, verb := range []string{"claim", "renew", "release"} {
		s.mux.HandleFunc("POST /api/allotment/"+verb, s.guard(s.handleAllotment(verb)))
	}
	for _, verb := range []string{"status", "ads"} {
		s.mux.HandleFunc("GET /api/allotment/"+verb, s.guard(s.handleAllotment(verb)))
	}
}

// handleAllotment forwards allotment.<verb>. The verb comes from the
// route, never from the body.
func (s *Server) handleAllotment(verb string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req := map[string]any{}
		if r.Method == http.MethodPost {
			raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, allotBodyMax))
			if err != nil {
				writeErr(w, http.StatusBadRequest, "The request body is too large.")
				return
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &req); err != nil || req == nil {
					writeErr(w, http.StatusBadRequest, "The request body must be a JSON object.")
					return
				}
			}
		}
		delete(req, "id")
		req["cmd"] = "allotment." + verb
		if verb == "claim" {
			req["remote"] = true
		}
		// A run measured on another machine says nothing of this
		// machine's memory: the run book takes local runs only (ADR-0035).
		if verb == "release" {
			delete(req, "run")
		}
		msg, err := s.callAs(r.Context(), nameOf(r), req)
		var refused *RefusedError
		switch {
		case errors.As(err, &refused):
			// A request the ledger cannot read is the caller's to fix. Any
			// other refusal is this server's.
			status := http.StatusBadGateway
			if refused.Code == "bad_request" {
				status = http.StatusBadRequest
			}
			writeJSON(w, status, map[string]any{"error": refused.Message, "code": refused.Code})
			return
		case err != nil:
			s.opts.Log.Warn("web: allotment."+verb+" failed", "err", err)
			writeErr(w, http.StatusBadGateway, "coppice-server did not answer. Run coppice server status.")
			return
		}
		result, ok := msg["result"].(map[string]any)
		if !ok {
			writeErr(w, http.StatusBadGateway, "coppice-server sent a reply this server could not read.")
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

// callAs runs one request for the client a token names. The coppice
// server hears who the client is first, on the same connection, the way
// a websocket says it: name_from token fixes the name. Nothing follows a
// hello the server did not accept.
func (s *Server) callAs(ctx context.Context, name string, req map[string]any) (map[string]any, error) {
	sess, err := Open(ctx, s.opts.Dial)
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	hello := map[string]any{"name_from": "token"}
	if name != "" {
		hello["name"] = name
	}
	line, err := helloLine(hello)
	if err != nil {
		return nil, err
	}
	if err := sess.Send(line); err != nil {
		return nil, err
	}
	if reason := awaitHello(ctx, sess); reason != "" {
		return nil, errors.New(reason)
	}
	return callOn(ctx, sess, req)
}
