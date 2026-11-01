package web

import (
	"bufio"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The Pando view: the summary tree of one store, its branches, what was
// said today, and a zoom down to any message word for word. The floor reads
// it through `daisugi pando`, as it reads the cards and the tree, and never
// writes it. The home store holds family matters and is never shown on the
// floor: the page can be open on a phone or a shared screen.

const pandoHome = "home"

var (
	pandoStoreRE  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	pandoBranchRE = regexp.MustCompile(`^[a-z0-9_][a-z0-9_.-]{0,63}(/[a-z0-9_][a-z0-9_.-]{0,63}){0,15}$`)
	pandoNumRE    = regexp.MustCompile(`^[0-9]{1,15}$`)
)

func (s *Server) pandoRoutes() {
	s.mux.HandleFunc("GET /api/pando", s.guard(s.handlePando))
	s.mux.HandleFunc("GET /api/pando/zoom", s.guard(s.handlePandoZoom))
}

// pandoScope reads store and branch from the query. It answers the request
// and returns ok false on a bad or refused value.
func pandoScope(w http.ResponseWriter, r *http.Request) (store, branch string, ok bool) {
	store = r.URL.Query().Get("store")
	if store == "" {
		store = "work"
	}
	if strings.EqualFold(store, pandoHome) {
		writeErr(w, http.StatusForbidden, "The home store is never shown on the floor.")
		return "", "", false
	}
	if !pandoStoreRE.MatchString(store) {
		writeErr(w, http.StatusBadRequest, "A store name is lower-case letters, digits and dashes.")
		return "", "", false
	}
	branch = r.URL.Query().Get("branch")
	if branch != "" && !pandoBranchRE.MatchString(branch) {
		writeErr(w, http.StatusBadRequest, "That is not a branch path.")
		return "", "", false
	}
	return store, branch, true
}

// pandoArgs is a pando read with the store and the branch.
func pandoArgs(store, branch string, verb ...string) []string {
	args := append([]string{"pando"}, verb...)
	args = append(args, "--store", store)
	if branch != "" {
		args = append(args, "--branch", branch)
	}
	return args
}

// pandoRead runs one pando read. It answers the request and returns ok
// false when the read fails: 404 for a store or node that is not there,
// 502 for anything else.
func (s *Server) pandoRead(w http.ResponseWriter, r *http.Request, args []string) (string, bool) {
	stdout, stderr, code, err := runDaisugi(r.Context(), args...)
	if err == nil && code == 0 {
		return stdout, true
	}
	why := firstLine(stderr)
	if err != nil {
		why = err.Error()
	}
	s.opts.Log.Warn("web: daisugi "+strings.Join(args[:2], " ")+" failed", "why", why)
	status := http.StatusBadGateway
	if err == nil && code == 1 && (strings.HasPrefix(why, "no store") || strings.HasPrefix(why, "pando: node") || strings.HasPrefix(why, "no branch")) {
		status = http.StatusNotFound
	}
	writeJSON(w, status, map[string]any{"error": "daisugi " + strings.Join(args[:2], " ") + " failed: " + why})
	return "", false
}

func (s *Server) handlePando(w http.ResponseWriter, r *http.Request) {
	store, branch, ok := pandoScope(w, r)
	if !ok {
		return
	}
	day := time.Now().UTC().Format("2006-01-02")
	reply := map[string]any{"store": store, "branch": branch, "source": "daisugi pando"}
	reads := []struct {
		key  string
		args []string
	}{
		{"status", pandoArgs(store, branch, "status", "--json")},
		{"view", pandoArgs(store, branch, "view", "--json")},
		{"branches", pandoArgs(store, branch, "branches", "--json")},
	}
	for _, rd := range reads {
		out, ok := s.pandoRead(w, r, rd.args)
		if !ok {
			return
		}
		var v any
		if json.Unmarshal([]byte(out), &v) != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "daisugi pando " + rd.key + " failed: its output is not JSON"})
			return
		}
		reply[rd.key] = v
	}
	// Today's messages, one JSON object a line, newest last.
	out, ok := s.pandoRead(w, r, pandoArgs(store, branch, "log", "--day", day, "--json"))
	if !ok {
		return
	}
	msgs := []any{}
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 0, 64<<10), daisugiMaxOut)
	for sc.Scan() {
		var m map[string]any
		if json.Unmarshal(sc.Bytes(), &m) == nil {
			msgs = append(msgs, m)
		}
	}
	reply["today"] = map[string]any{"day": day, "messages": msgs}
	// The stores the page may switch to: every one but home. A failed list
	// is not an error; the page then shows this store alone.
	stores := []string{}
	if out, _, code, err := runDaisugi(r.Context(), "pando", "stores", "--json"); err == nil && code == 0 {
		var names []string
		if json.Unmarshal([]byte(out), &names) == nil {
			for _, n := range names {
				if !strings.EqualFold(n, pandoHome) && pandoStoreRE.MatchString(n) {
					stores = append(stores, n)
				}
			}
		}
	}
	reply["stores"] = stores
	if rows, ok := reply["branches"].([]any); ok {
		ventures := s.pandoVentures(r, store)
		for _, row := range rows {
			if m, ok := row.(map[string]any); ok {
				p, _ := m["path"].(string)
				m["venture"] = ventureOf(ventures, p)
			}
		}
	}
	writeJSON(w, http.StatusOK, reply)
}

// pandoVentures maps each branch to the project folder its dir route names,
// from `pando routes --json`. A failed read gives an empty map.
func (s *Server) pandoVentures(r *http.Request, store string) map[string]string {
	out := map[string]string{}
	stdout, _, code, err := runDaisugi(r.Context(), "pando", "routes", "--json", "--store", store)
	if err != nil || code != 0 {
		return out
	}
	var rows []struct {
		ID     string `json:"id"`
		Branch string `json:"branch"`
	}
	if json.Unmarshal([]byte(stdout), &rows) != nil {
		return out
	}
	for _, row := range rows {
		dir, ok := strings.CutPrefix(row.ID, "dir:")
		if !ok || row.Branch == "" {
			continue
		}
		if v := projectOf(dir); v != "" {
			if _, seen := out[row.Branch]; !seen {
				out[row.Branch] = v
			}
		}
	}
	return out
}

// projectOf names the project a folder belongs to: the folder's own name,
// or for a clone in <project>-worktrees/, the project's.
func projectOf(dir string) string {
	dir = strings.TrimRight(dir, "/")
	i := strings.LastIndexByte(dir, '/')
	if i < 0 {
		return ""
	}
	base, parent := dir[i+1:], dir[:i]
	if j := strings.LastIndexByte(parent, '/'); j >= 0 {
		if p, ok := strings.CutSuffix(parent[j+1:], "-worktrees"); ok && p != "" {
			return p
		}
	}
	return base
}

// ventureOf is the venture of branch path: its own route's project, else the
// nearest branch above it that has one, else "".
func ventureOf(ventures map[string]string, path string) string {
	for p := path; p != ""; {
		if v, ok := ventures[p]; ok {
			return v
		}
		i := strings.LastIndexByte(p, '/')
		if i < 0 {
			break
		}
		p = p[:i]
	}
	return ""
}

// handlePandoZoom opens one node. A message (n = 1) comes back word for
// word as text; a larger node as its two halves, each an id and its line.
func (s *Server) handlePandoZoom(w http.ResponseWriter, r *http.Request) {
	store, branch, ok := pandoScope(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	id, n := q.Get("id"), q.Get("n")
	nv, _ := strconv.ParseInt(n, 10, 64)
	iv, _ := strconv.ParseInt(id, 10, 64)
	if !pandoNumRE.MatchString(id) || !pandoNumRE.MatchString(n) || nv <= 0 || nv&(nv-1) != 0 || iv%nv != 0 {
		writeErr(w, http.StatusBadRequest, "A node is id and n: n a power of two, id a multiple of n.")
		return
	}
	if nv == 1 {
		out, ok := s.pandoRead(w, r, pandoArgs(store, branch, "zoom", id, n, "--json"))
		if !ok {
			return
		}
		var v map[string]any
		if json.Unmarshal([]byte(out), &v) != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "daisugi pando zoom failed: its output is not JSON"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": id + "+1", "text": v["text"]})
		return
	}
	out, ok := s.pandoRead(w, r, pandoArgs(store, branch, "zoom", id, n))
	if !ok {
		return
	}
	children := []map[string]string{}
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		name, text, found := strings.Cut(line, "|")
		if found && strings.Contains(name, "+") {
			children = append(children, map[string]string{"id": name, "text": text})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id + "+" + n, "children": children})
}
