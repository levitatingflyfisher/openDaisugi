package warden

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"daisugi-verify/internal/verify"
)

// This file ports two standing rules: secret_rule.py (no
// agent reads a .env file, a key file or a password store) and
// warden_state_rule.warden_read_hit (no agent reads the warden's own
// folder).

const (
	secretRefusal     = "this is a secret file. An agent never reads one. Ask the owner."
	wardenReadRefusal = "this is the warden's own folder. Only the operator reads it."
)

var (
	secretKeyNames = set("id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "id_ecdsa_sk", "id_ed25519_sk")
	envKept        = []string{".example", ".sample", ".template", ".dist"}
	secretParts    = set(".gnupg", ".password-store")
)

// namesSecret is secret_rule.names_secret.
func namesSecret(path string) bool {
	var ps []string
	for _, p := range strings.Split(path, "/") {
		if p != "" {
			ps = append(ps, p)
		}
	}
	if len(ps) == 0 {
		return false
	}
	name := ps[len(ps)-1]
	if name == ".env" {
		return true
	}
	if strings.HasPrefix(name, ".env.") {
		kept := false
		for _, k := range envKept {
			kept = kept || strings.HasSuffix(name, k)
		}
		if !kept {
			return true
		}
	}
	if secretKeyNames[name] {
		return true
	}
	if strings.HasSuffix(name, ".key") && len([]rune(name)) > 4 {
		return true
	}
	for i, p := range ps {
		if secretParts[p] {
			return true
		}
		if p == ".config" && i+1 < len(ps) && ps[i+1] == "cloudflare" {
			return true
		}
	}
	return false
}

// resolveSymlinksClean resolves symlinks component-by-component (including
// dangling write targets) without emitting depthLog events. Returns
// (resolved, isLoop). Non-existent targets resolve through any existing
// symlinked ancestors and append the remaining lexical suffix.
func resolveSymlinksClean(raw, cwd string) (string, bool) {
	if raw == "" {
		return "", false
	}
	p := raw
	if !filepath.IsAbs(p) {
		if cwd == "" || !filepath.IsAbs(cwd) {
			return p, false
		}
		p = filepath.Join(cwd, p)
	}
	p = filepath.Clean(p)
	cur := "/"
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	const maxHops = 40
	hops := 0
	for i := 0; i < len(parts); i++ {
		seg := parts[i]
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, seg)
		fi, err := os.Lstat(next)
		if err != nil {
			var errno syscall.Errno
			if errors.As(err, &errno) && errno == syscall.ELOOP {
				return "", true
			}
			// Component does not exist on disk yet: append remaining lexical segments.
			cur = next
			for j := i + 1; j < len(parts); j++ {
				if parts[j] != "" && parts[j] != "." {
					cur = filepath.Join(cur, parts[j])
				}
			}
			return filepath.Clean(cur), false
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			hops++
			if hops > maxHops {
				return "", true
			}
			target, err := os.Readlink(next)
			if err != nil {
				return "", true
			}
			var rest []string
			if i+1 < len(parts) {
				rest = parts[i+1:]
			}
			if filepath.IsAbs(target) {
				cur = "/"
				parts = append(strings.Split(strings.TrimPrefix(target, "/"), "/"), rest...)
			} else {
				parts = append(strings.Split(target, "/"), rest...)
			}
			i = -1
			continue
		}
		cur = next
	}
	return filepath.Clean(cur), false
}

func (r *runner) pathNamesSecretWithSymlinks(raw string) bool {
	if namesSecret(raw) {
		return true
	}
	resolved, loop := resolveSymlinksClean(raw, r.dialectBase)
	if loop {
		return true
	}
	return resolved != "" && resolved != raw && namesSecret(resolved)
}

func (r *runner) wordNamesSecretWithSymlinks(w string) bool {
	if wordNamesSecret(w) {
		return true
	}
	cand := w
	if strings.HasPrefix(w, "-") && strings.Contains(w, "=") {
		_, cand, _ = strings.Cut(w, "=")
	}
	if cand == "" || strings.HasPrefix(cand, "-") {
		return false
	}
	placed := cand
	if !filepath.IsAbs(placed) && r.dialectBase != "" && filepath.IsAbs(r.dialectBase) {
		placed = filepath.Join(r.dialectBase, placed)
	}
	if !filepath.IsAbs(placed) {
		return false
	}
	if _, err := os.Lstat(placed); err == nil {
		return r.pathNamesSecretWithSymlinks(placed)
	}
	return false
}

// wordNamesSecret is secret_rule._word_names_secret.
func wordNamesSecret(w string) bool {
	if namesSecret(w) {
		return true
	}
	if strings.HasPrefix(w, "-") && strings.Contains(w, "=") {
		_, v, _ := strings.Cut(w, "=")
		return namesSecret(v)
	}
	return false
}

// secretFileHit is secret_rule.secret_file_hit. Any error is a hit.
func (r *runner) secretFileHit(rec *record) (hit bool) {
	defer r.enter()()
	if exc := catch(func() { hit = r.secretFileBody(rec) }); exc != nil {
		return true
	}
	return hit
}

func (r *runner) secretFileBody(rec *record) bool {
	if rec == nil {
		return false
	}
	switch rec.StepType {
	case "file_read":
		return r.pathNamesSecretWithSymlinks(rec.Path)
	case "shell":
	default:
		return false
	}
	// Text the line gives a shell to run reads what it names. It is read as
	// a line, and split on blanks for a form the reader gives whole.
	for _, fed := range r.feeds(rec.Command) {
		if r.lineNamesSecret(fed) {
			return true
		}
		for _, w := range pySplit(fed) {
			if r.wordNamesSecretWithSymlinks(w) {
				return true
			}
		}
	}
	return r.lineNamesSecret(rec.Command)
}

// lineNamesSecret is secret_rule._line_names_secret: a word of the line, or
// a file it reads, is a secret file.
func (r *runner) lineNamesSecret(command string) bool {
	defer r.enter()()
	line := r.readLine(command)
	if line.OK {
		for _, c := range line.Commands {
			for _, w := range c.Words {
				if r.wordNamesSecretWithSymlinks(w.Text) {
					return true
				}
			}
		}
	} else {
		words, err := verify.ShlexSplit(command)
		if err != nil {
			words = pySplit(command)
		}
		for _, w := range words {
			if r.wordNamesSecretWithSymlinks(w) {
				return true
			}
		}
	}
	d, exc := r.decompose(command)
	if exc != nil {
		panic(exc)
	}
	if d.OK {
		for _, p := range d.Reads {
			if r.pathNamesSecretWithSymlinks(p) {
				return true
			}
		}
	}
	return false
}

// wardenReadForms is warden_state_rule._warden_read_forms.
func (r *runner) wardenReadForms() []string {
	defer r.enter()()
	tops := []string{normpath(r.expanduser(r.root))}
	for _, d := range r.guardedUnder("warden") {
		tops = appendNew(tops, normpath(d))
	}
	var out []string
	for _, t := range tops {
		for _, s := range r.stateSpell(t) {
			out = appendNew(out, s)
		}
	}
	return out
}

// wardenReadHit is warden_state_rule.warden_read_hit. Any error is a hit.
func (r *runner) wardenReadHit(cwd string, rec *record) (hit bool) {
	defer r.enter()()
	if exc := catch(func() { hit = r.wardenReadBody(cwd, rec) }); exc != nil {
		return true
	}
	return hit
}

func (r *runner) wardenReadBody(cwd string, rec *record) bool {
	if rec == nil {
		return false
	}
	forms := r.wardenReadForms()
	switch rec.StepType {
	case "file_read":
		entries := make([]stateEntry, len(forms))
		for i, f := range forms {
			entries[i] = stateEntry{name: f, forms: []string{f}}
		}
		_, hit := r.stateHitOf(r.statePlaced(rec.Path, cwd), entries, false)
		return hit
	case "shell":
		roots := make([]string, len(forms))
		for i, f := range forms {
			roots[i] = pathStr(f)
		}
		g := guard{roots: func(*runner) []string { return roots }, names: never, text: never}
		if cwd != "" && r.pathInFloor(".", cwd, g) {
			return true
		}
		hit, _ := r.shellHit(rec.Command, cwd, g)
		return hit
	}
	return false
}

// NamesSecretFile is pathway_run.names_secret_file: whether raw, as typed,
// normalized from cwd and resolved through its links, names a secret file
// by the rules the warden applies to a Read (namesSecret and the
// pane_rule._SECRET_FILE search). Run by id never returns such a file's
// text (the recall-by-id security review). A path that cannot be resolved counts
// as a secret: fail closed.
func NamesSecretFile(raw, cwd string) bool {
	p := raw
	if !filepath.IsAbs(p) {
		p = filepath.Join(cwd, p)
	}
	norm := filepath.Clean(p)
	real, err := filepath.EvalSymlinks(norm)
	if err != nil {
		return true
	}
	for _, s := range []string{raw, norm, real} {
		if namesSecret(s) || secretFileSearch(s) {
			return true
		}
	}
	return false
}
