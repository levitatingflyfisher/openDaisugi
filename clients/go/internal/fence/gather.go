package fence

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Options is what the command line and the environment say.
type Options struct {
	Harness    string   // "" picks it from the command's name
	Workspace  string   // "" is Cwd
	Allow      []string // PATH or PATH:rw
	Workdirs   []string // more dirs to read and write, checked like the workspace
	Envelope   string   // an envelope file; "" looks in the warden root
	WardenRoot string
	Tmpdir     string   // the private temp dir a caller made (coppice); "" makes one
	Sockets    []string // the coppice socket, connect only
	Cmd        []string
	Environ    []string // KEY=VALUE
	Cwd        string
	SelfExe    string // this binary's path, "" if unknown
	PwHome     string // the password entry's home; "" when unknown
	Pid        int    // the pid the harness will have (this one: exec keeps it)
	// Which resolves a mise shim to its real binary: it runs the mise at
	// the absolute path it is given (`MISE which NAME`) before the fence;
	// nil when there is no resolver.
	Which func(mise, name string) (string, error)
}

func envMap(environ []string) map[string]string {
	m := map[string]string{}
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	return m
}

// real is the path with its symlinks followed, or the path itself when it
// does not exist.
func real(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// lookPath finds name on the PATH in env, as the shell would.
func lookPath(name string, env map[string]string, cwd string) string {
	if strings.Contains(name, "/") {
		if !strings.HasPrefix(name, "/") {
			name = filepath.Join(cwd, name)
		}
		return name
	}
	for _, d := range strings.Split(env["PATH"], ":") {
		if !strings.HasPrefix(d, "/") {
			continue
		}
		p := filepath.Join(d, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// FindCommand is the binary the fence runs for name under environ: found
// on its PATH as the shell would, then a mise shim resolved through which.
// "" with no error means it is not on the PATH.
func FindCommand(name string, environ []string, cwd string, which func(mise, name string) (string, error)) (string, error) {
	return resolveShim(name, lookPath(name, envMap(environ), cwd), which)
}

// HarnessName is the table key for a command: the base name of its path.
func HarnessName(cmd0 string) string {
	b := filepath.Base(cmd0)
	if _, ok := Harness[b]; ok {
		return b
	}
	return ""
}

// Gather reads the environment and the disk and builds the pure input. It
// resolves every symlink first, so the rule list names the real paths, and
// it passes the other spellings of each protected path along. HOME is the
// one the harness sees; the password entry's home, when it differs, keeps
// its secrets shut too (FN-R-15).
func Gather(o Options) (Input, string, error) {
	env := envMap(o.Environ)
	home := env["HOME"]
	if !strings.HasPrefix(home, "/") {
		home = o.PwHome
	}
	if !strings.HasPrefix(home, "/") {
		return Input{}, "", os.ErrInvalid
	}
	home = real(filepath.Clean(home))
	ws := o.Workspace
	if ws == "" {
		ws = o.Cwd
	}
	if !strings.HasPrefix(ws, "/") {
		ws = filepath.Join(o.Cwd, ws)
	}
	ws = real(filepath.Clean(ws))

	in := Input{Home: home, Workspace: ws, Harness: o.Harness, OtherHomes: []string{},
		Env: map[string]string{}, PathDirs: []string{}, ExeDirs: []string{}, Allow: []string{},
		Workdirs: []string{}, Sockets: []string{}, Real: map[string]string{},
		Envelope: Envelope{FileRead: []string{}, FileWrite: []string{}}, NeverExtra: []string{}, StateExtra: []string{}}
	if strings.HasPrefix(o.PwHome, "/") {
		if pw := real(filepath.Clean(o.PwHome)); pw != home {
			in.OtherHomes = append(in.OtherHomes, pw)
		}
	}
	for _, k := range []string{"OPENDAISUGI_HOME", "XDG_DATA_HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME",
		"XDG_RUNTIME_DIR", "COPPICE_DATA_DIR"} {
		if v, ok := env[k]; ok {
			in.Env[k] = v
		}
	}

	exe := ""
	if len(o.Cmd) > 0 {
		exe = lookPath(o.Cmd[0], env, o.Cwd)
		r, err := resolveShim(o.Cmd[0], exe, o.Which)
		if err != nil {
			return Input{}, "", err
		}
		exe = r
	}
	if in.Harness == "" && len(o.Cmd) > 0 {
		in.Harness = HarnessName(o.Cmd[0])
	}
	for _, d := range strings.Split(env["PATH"], ":") {
		if strings.HasPrefix(d, "/") {
			if r, err := filepath.EvalSymlinks(d); err == nil {
				in.PathDirs = append(in.PathDirs, r)
			}
		}
	}
	for _, e := range []string{exe, o.SelfExe} {
		if e != "" {
			if r, err := filepath.EvalSymlinks(e); err == nil {
				in.ExeDirs = append(in.ExeDirs, filepath.Dir(r))
			}
		}
	}

	tmpOptOut := false
	for _, spec := range o.Allow {
		p, suffix := spec, ""
		for _, s := range []string{":rw", ":ro"} {
			if strings.HasSuffix(spec, s) {
				p, suffix = spec[:len(spec)-3], s
			}
		}
		rp := real(Expand(p, home, ws))
		if suffix == ":rw" && rp == real("/tmp") {
			tmpOptOut = true
		}
		in.Allow = append(in.Allow, rp+suffix)
	}
	for _, d := range o.Workdirs {
		in.Workdirs = append(in.Workdirs, real(Expand(d, home, ws)))
	}
	// No git special case: a linked worktree gets no grant of its repo's
	// common dir, since that dir holds the config and hooks the owner's git
	// runs (review fix 3, H1). A Pando lead works in a clone of its own.
	for _, sck := range o.Sockets {
		if strings.HasPrefix(sck, "/") {
			sck = filepath.Clean(sck)
			in.Sockets = append(in.Sockets, filepath.Join(real(filepath.Dir(sck)), filepath.Base(sck)))
		}
	}
	if o.WardenRoot != "" {
		in.WardenRoot = real(Expand(o.WardenRoot, home, ws))
	}
	switch {
	case o.Tmpdir != "":
		in.Tmpdir = real(Expand(o.Tmpdir, home, ws))
	case !tmpOptOut:
		in.Tmpdir = OwnTmpdir(env, home, o.Pid)
	}

	// Other spellings: a protected path that is a link, as it resolves.
	var secrets, state []string
	for _, h := range Homes(home, in.OtherHomes) {
		for _, s := range Secrets {
			secrets = append(secrets, norm(h+"/"+s))
		}
		secrets = append(secrets, CoppiceDirs(in.Env, h)...)
		state = append(state, DataDirs(in.Env, h)...)
	}
	for _, p := range secrets {
		if r := real(p); r != p {
			in.NeverExtra = append(in.NeverExtra, r)
		}
	}
	for _, p := range state {
		if r := real(p); r != p {
			in.StateExtra = append(in.StateExtra, r)
		}
	}
	// The memory stores, as they resolve: a store that is a link shuts at its
	// target. (A data dir that is a link is a StateExtra above, and Plan
	// closes the stores under it.)
	for _, d := range state {
		for _, m := range Memory {
			p := d + "/" + m
			if r := real(p); r != p && r != real(d)+"/"+m {
				in.NeverExtra = append(in.NeverExtra, r)
			}
		}
	}
	// The harness table's roots, as they resolve (FN-R-16).
	for _, h := range Harness[in.Harness] {
		p := norm(home + "/" + h.rel)
		if r := real(p); r != p {
			in.Real[p] = r
		}
	}

	envPath := o.Envelope
	if envPath == "" {
		roots := DataDirs(in.Env, home)
		if in.WardenRoot != "" {
			roots = []string{filepath.Dir(in.WardenRoot)}
		}
		for _, d := range roots {
			c := d + "/warden/envelopes/default.json"
			if in.WardenRoot != "" {
				c = in.WardenRoot + "/envelopes/default.json"
			}
			if _, err := os.Stat(c); err == nil {
				envPath = c
				break
			}
		}
	}
	if envPath != "" {
		if raw, err := os.ReadFile(envPath); err == nil {
			var doc struct {
				Permissions Envelope `json:"permissions"`
			}
			if json.Unmarshal(raw, &doc) == nil {
				if doc.Permissions.FileRead != nil {
					in.Envelope.FileRead = doc.Permissions.FileRead
				}
				if doc.Permissions.FileWrite != nil {
					in.Envelope.FileWrite = doc.Permissions.FileWrite
				}
			}
		}
	}
	// Each envelope prefix, as it resolves.
	for _, pats := range [][]string{in.Envelope.FileRead, in.Envelope.FileWrite} {
		for _, pat := range pats {
			p := GlobPrefix(pat, home, ws)
			if r := real(p); r != p {
				in.Real[p] = r
			}
		}
	}
	return in, exe, nil
}

// OwnTmpdir is a standalone fence's private temp dir:
// $XDG_DATA_HOME/opendaisugi/fence-tmp/<pid>-<random>, on disk, not the
// shared /tmp (FN-R-14). Each run gets a fresh leaf, so a reused pid never
// finds an earlier run's files (FN-R-23); the pid lets the next run sweep
// the leaves of dead ones.
func OwnTmpdir(env map[string]string, home string, pid int) string {
	data := env["XDG_DATA_HOME"]
	if !strings.HasPrefix(data, "/") {
		data = home + "/.local/share"
	}
	return filepath.Join(real(filepath.Clean(data)), "opendaisugi", "fence-tmp", strconv.Itoa(pid)+"-"+Nonce())
}

// Nonce is 16 random hex digits: a temp leaf name no earlier run used.
func Nonce() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// No randomness: the time still makes the name new, and Mkdir
		// refuses a leaf that is there.
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}

// MakeTmpdir makes the private temp dir 0700, fresh: it refuses a path
// that is already there, so no run reuses another run's files (FN-R-23).
// sweep also removes the leaves of dead runs next to it: a standalone fence
// execs, so nothing is left to remove its own dir at exit.
func MakeTmpdir(dir string, sweep bool) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		if os.IsExist(err) {
			return fmt.Errorf("%s is already there; each run needs a fresh one", dir)
		}
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !st.IsDir() || !ok || int(sys.Uid) != os.Getuid() {
		return fmt.Errorf("%s is not a directory of this user", dir)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	if sweep {
		parent := filepath.Dir(dir)
		ents, _ := os.ReadDir(parent)
		for _, e := range ents {
			pid, _, _ := strings.Cut(e.Name(), "-")
			n, err := strconv.Atoi(pid)
			if err != nil || filepath.Join(parent, e.Name()) == dir {
				continue
			}
			if _, err := os.Stat("/proc/" + strconv.Itoa(n)); os.IsNotExist(err) {
				_ = os.RemoveAll(filepath.Join(parent, e.Name()))
			}
		}
	}
	return nil
}

// EnsureHarnessDirs makes each read-write directory of the harness table
// under home that is missing while its parent is there: the parent is read
// only in the fence, so the harness could not make it later. Files
// (.json, .jsonl) are left alone; an empty one could break the harness.
// For claude it makes ~/.claude/projects and this workspace's project dir
// in it the same way (FN-R-31), and the MCP log dir and this workspace's
// dir in it (ClaudeMCPLogs). A private dir is never made: the sandbox
// mounts its own.
func EnsureHarnessDirs(harness, home, workspace string) {
	if harness == "claude" {
		if name, ok := ClaudeProjectName(workspace); ok {
			projects := home + "/.claude/projects"
			logs := home + "/" + ClaudeMCPLogs
			for _, p := range []string{projects, projects + "/" + name, logs, logs + "/" + name} {
				if _, err := os.Lstat(p); err == nil {
					continue
				}
				if st, err := os.Stat(filepath.Dir(p)); err == nil && st.IsDir() {
					_ = os.Mkdir(p, 0o700)
				}
			}
		}
	}
	for _, h := range Harness[harness] {
		if h.mode != "rw" || strings.HasSuffix(h.rel, ".json") || strings.HasSuffix(h.rel, ".jsonl") {
			continue
		}
		p := home + "/" + h.rel
		if _, err := os.Lstat(p); err == nil {
			continue
		}
		if st, err := os.Stat(filepath.Dir(p)); err == nil && st.IsDir() {
			_ = os.Mkdir(p, 0o700)
		}
	}
}

// WardenRoots are the warden roots this plan connects to: --warden-root, else
// each data dir's warden.
func WardenRoots(in Input) []string {
	if in.WardenRoot != "" {
		return []string{in.WardenRoot}
	}
	var out []string
	for _, d := range DataDirs(in.Env, in.Home) {
		out = append(out, d+"/warden")
	}
	return out
}

// WardenOn is true when a warden root is in use: its envelopes dir is there or
// cannot be read. Only a missing envelopes dir reads as off (FN-R-17).
func WardenOn(root string) bool {
	_, err := os.Stat(root + "/envelopes")
	return !errors.Is(err, os.ErrNotExist)
}

// IsSecretEnv reports whether k is an ambient credential or bypass env var
// that must never leak into a fenced child or persisted fence plan file.
func IsSecretEnv(k string) bool {
	if k == "OPENCODE_PURE" {
		return true
	}
	for _, suffix := range []string{
		"_API_KEY", "_TOKEN", "_SECRET", "_SECRET_KEY", "_PRIVATE_KEY", "_PASSWORD",
	} {
		if strings.HasSuffix(k, suffix) {
			return true
		}
	}
	return false
}

// StripEnv drops the variables that point the harness at a daemon outside
// the fence (FN-R-10): the fence stops the connect, and this saves the
// harness from trying. It also drops any DAISUGI_FENCED the caller set and
// ambient credential variables (*_API_KEY, *_TOKEN, *_SECRET*, *_PRIVATE_KEY,
// *_PASSWORD, OPENCODE_PURE).
func StripEnv(environ []string) []string {
	drop := map[string]bool{"SSH_AUTH_SOCK": true, "GPG_AGENT_INFO": true, "DBUS_SESSION_BUS_ADDRESS": true,
		"DISPLAY": true, "WAYLAND_DISPLAY": true, "DAISUGI_FENCED": true}
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		if !drop[k] && !IsSecretEnv(k) {
			out = append(out, kv)
		}
	}
	return out
}

// HarnessEnviron sets what a harness needs set inside the fence. A fenced
// claude gets DISABLE_AUTOUPDATER=1, whatever the caller set: its installer
// stages a new binary under ~/.cache/claude, which the fence keeps read
// only, and copies it to where unfenced sessions run it (security Low 4).
func HarnessEnviron(harness string, environ []string) []string {
	if harness != "claude" {
		return environ
	}
	out := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		if !strings.HasPrefix(kv, "DISABLE_AUTOUPDATER=") {
			out = append(out, kv)
		}
	}
	return append(out, "DISABLE_AUTOUPDATER=1")
}

// ShimError is a harness on the PATH as a mise shim that could not be
// resolved to its real binary. The fence does not start it: run inside the
// fence, mise would need to write its own folders, which unfenced processes
// run later.
type ShimError struct {
	Name string
	Why  string
}

func (e *ShimError) Error() string {
	return e.Name + " is a mise shim, and its real binary cannot be found (" + e.Why + ")"
}

// resolveShim gives the binary the fence runs for name, found at exe: exe
// itself, or, when exe is a link to mise and name is not mise, the real
// binary `mise which` names (security review, the one-pane trial of 15 Nov). The answer
// must be an absolute path to an executable file that is not mise again.
func resolveShim(name, exe string, which func(mise, name string) (string, error)) (string, error) {
	if exe == "" {
		return exe, nil
	}
	r, err := filepath.EvalSymlinks(exe)
	if err != nil || filepath.Base(r) != "mise" || filepath.Base(name) == "mise" {
		return exe, nil
	}
	tool := filepath.Base(name)
	if !trustedMise(r) {
		return "", &ShimError{Name: tool, Why: r + " is not a root-owned system file"}
	}
	if which == nil {
		return "", &ShimError{Name: tool, Why: "no resolver"}
	}
	got, err := which(r, tool)
	if err != nil {
		return "", &ShimError{Name: tool, Why: "mise which " + tool + ": " + err.Error()}
	}
	got = strings.TrimSpace(got)
	if !filepath.IsAbs(got) {
		return "", &ShimError{Name: tool, Why: "mise gave " + strconv.Quote(got) + ", not an absolute path"}
	}
	rr, err := filepath.EvalSymlinks(got)
	if err != nil {
		return "", &ShimError{Name: tool, Why: err.Error()}
	}
	if filepath.Base(rr) == "mise" {
		return "", &ShimError{Name: tool, Why: "mise gave another shim"}
	}
	fi, err := os.Stat(rr)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return "", &ShimError{Name: tool, Why: rr + " is not an executable file"}
	}
	// The fully resolved path: only the real folder is granted, and a link
	// such as installs/claude/latest is not inside the fence (trial w1:p280).
	return rr, nil
}

// trustedMise says whether the fence may run the mise at path outside the
// fence. A fenced parent picks a child pane's PATH, so a file named mise
// proves nothing (the security review of e576093a). The file and every folder
// above it must be owned by root and not writable by group or others. A
// test swaps this.
var trustedMise = rootOwnedSystemFile

func rootOwnedSystemFile(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		fi, err := os.Lstat(p)
		if err != nil {
			return false
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok || st.Uid != 0 || fi.Mode().Perm()&0o022 != 0 || fi.Mode()&os.ModeSymlink != 0 {
			return false
		}
		if p == "/" {
			return true
		}
	}
}
