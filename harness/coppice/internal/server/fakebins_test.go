package server

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The fakes of the worker tests. No test runs a real claude, sprig or
// daisugi: each is a shell script in the test's scratch dir that logs its
// argv and the size of each descriptor it was given, never a value.

// fakeRefuseScript stands in for claude and sprig. No worker test starts
// either: the worker's sprig is the fake daisugi's business. A call that
// reaches it fails, and never the real binary.
const fakeRefuseScript = `#!/bin/sh
echo "a fake that refuses: no test runs this binary" >&2
exit 2
`

// fakeDaisugiScript answers agent-profiles bundle with a table that holds the
// profile desk and its key, FAKE_SENTINEL, on the descriptor it is given
// (FAKE_DESK_WIRE and FAKE_DESK_BASE set the desk's wire and base URL), and
// the profile free, which has no key.
const fakeDaisugiScript = `#!/bin/sh
{ printf 'daisugi:'; for a in "$@"; do printf ' [%s]' "$a"; done; printf '\n'; } >> "$FAKE_LOG"
if [ "$1 $2" = "agent-profiles bundle" ]; then
  if [ -n "$FAKE_BUNDLE_GRANDCHILD" ]; then sleep 30 >/dev/null 2>&1 & fi
  if [ -n "$FAKE_BUNDLE_HANG" ]; then sleep 30; fi
  printf '{"default":{"wire":"claude-code","base_url":null,"model":null,"key_env":null,"key":null},"desk":{"wire":"%s","base_url":"%s","model":"desk-model","key_env":"DESK_API_KEY","key":"%s"},"free":{"wire":"openai","base_url":"%s","model":"free-model","key_env":null,"key":null},"cc":{"wire":"claude-code","base_url":null,"model":"sonnet","key_env":null,"key":null}}' "${FAKE_DESK_WIRE:-openai}" "${FAKE_DESK_BASE:-http://127.0.0.1:1/v1}" "$FAKE_SENTINEL" "${FAKE_FREE_BASE:-http://127.0.0.1:2/v1}" >&3
  exit 0
fi
if [ "$1 $2" = "tree root" ]; then
  echo "tree root pwd: $(pwd)" >> "$FAKE_LOG"
  echo "tree root env COPPICE_DATA_DIR=$COPPICE_DATA_DIR" >> "$FAKE_LOG"
  exit 0
fi
if [ "$1 $2" = "tree status" ] && [ -n "$FAKE_TREE_STATUS_DOC" ]; then
  printf '%s\n' "$FAKE_TREE_STATUS_DOC"
  exit 0
fi
if [ "$1 $2" = "rank queue" ] && [ -n "$FAKE_RANK_QUEUE" ]; then
  printf '%s\n' "$FAKE_RANK_QUEUE"
  exit 0
fi
if [ "$1 $2" = "rank show" ] && [ -n "$FAKE_RANK_SHOW" ]; then
  echo "rank show argv: $*" >> "$FAKE_LOG"
  printf '%s\n' "$FAKE_RANK_SHOW"
  exit 0
fi
if [ "$1 $2" = "tree run" ]; then
  echo "tree run argv: $*" >> "$FAKE_LOG"
  echo "tree run pwd: $(pwd)" >> "$FAKE_LOG"
  in=$(cat)
  echo "stdin: $in" >> "$FAKE_LOG"
  case " $* " in *" --keys-fd "*) has_keys=1 ;; *) has_keys= ;; esac
  if [ -n "$has_keys" ]; then
    bundle=$(cat <&3)
    echo "fd3: ${#bundle} bytes" >> "$FAKE_LOG"
    case "$bundle" in *"$FAKE_SENTINEL"*) echo "bundle: has the key" >> "$FAKE_LOG" ;; *) echo "bundle: lacks the key" >> "$FAKE_LOG" ;; esac
    echo "bundle urls: $(printf %s "$bundle" | grep -o '"base_url":"[^"]*"' | tr '\n' ' ')" >> "$FAKE_LOG"
    echo "run ids: $(printf %s "$*" | grep -o -e '--profile=[^ ]*' -e '--model=[^ ]*' | tr '\n' ' ')" >> "$FAKE_LOG"
  fi
  for u in $FAKE_FAIL_URL; do
    case "$bundle" in *"\"base_url\":\"$u\""*) echo "$FAKE_FAIL_ERR" >&2; exit 1 ;; esac
  done
  trap 'echo "tree run got TERM $$" >> "$FAKE_INFLIGHT"; exit 143' TERM
  echo "tree run start $$" >> "$FAKE_INFLIGHT"
  echo "tree run env COPPICE_DATA_DIR=$COPPICE_DATA_DIR" >> "$FAKE_LOG"
  echo "tree run env DAISUGI_PANDO_SKIP=$DAISUGI_PANDO_SKIP" >> "$FAKE_LOG"
  echo "tree run env DAISUGI_PANDO_SKIPLIST=$DAISUGI_PANDO_SKIPLIST" >> "$FAKE_LOG"
  if [ -n "$DAISUGI_SPRIG_FENCE" ]; then echo "tree run env DAISUGI_SPRIG_FENCE=$DAISUGI_SPRIG_FENCE" >> "$FAKE_LOG"; fi
  if [ -n "$FAKE_TREE_GRANDCHILD" ]; then setsid sleep 30 </dev/null >/dev/null 2>&1 & echo $! > "$FAKE_TREE_GRANDCHILD"; fi
  if [ -n "$FAKE_TREE_MS" ]; then sleep "$(awk "BEGIN{print $FAKE_TREE_MS/1000}")" & wait $!; fi
  echo "tree run end $$" >> "$FAKE_INFLIGHT"
  if [ -n "$FAKE_TREE_ERR_IF" ]; then case "$in" in *"$FAKE_TREE_ERR_IF"*) ;; *) FAKE_TREE_ERR=; FAKE_TREE_EXIT=0 ;; esac; fi
  if [ -n "$FAKE_TREE_ERR" ] && [ -n "$FAKE_TREE_ERR_ONCE" ]; then
    if [ -e "$FAKE_TREE_ERR_ONCE" ]; then FAKE_TREE_ERR=; FAKE_TREE_EXIT=0; else : > "$FAKE_TREE_ERR_ONCE"; fi
  fi
  case "$in" in *'"resume"'*) if [ -n "$FAKE_TREE_RESUME_STATUS" ]; then FAKE_TREE_STATUS="$FAKE_TREE_RESUME_STATUS"; fi ;; esac
  if [ -n "$FAKE_TREE_STATUS" ]; then printf '%s\n' "$FAKE_TREE_STATUS"; fi
  if [ -n "$FAKE_TREE_ERR" ]; then echo "$FAKE_TREE_ERR" >&2; fi
  exit "${FAKE_TREE_EXIT:-0}"
fi
echo "unknown verb" >&2
exit 2
`

// setSentinel sets the key the fake daisugi puts in the bundle, and the hash
// the fakes compare the key they read on descriptor 3 against, since the key
// itself is not in their environment.
func setSentinel(t *testing.T, key string) {
	t.Helper()
	sum := sha256.Sum256([]byte(key))
	t.Setenv("FAKE_SENTINEL", key)
	t.Setenv("FAKE_SENTINEL_SHA", hex.EncodeToString(sum[:]))
}

// fakeEnv is a test's scratch: its fake binaries and logs.
type fakeEnv struct {
	dir      string
	log      string
	inflight string
}

// newFakeEnv makes the scratch dir, writes the fakes, and points the
// environment at it: HOME and every XDG dir and OPENDAISUGI_HOME inside it,
// and COPPICE_CLAUDE_BIN, COPPICE_SPRIG_BIN and COPPICE_DAISUGI_BIN at the
// fakes. It fails the test when a binary the server would start is outside
// it, since the claude binary falls back to the real one.
func newFakeEnv(t *testing.T) *fakeEnv {
	t.Helper()
	dir, err := os.MkdirTemp("", "cfe-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	e := &fakeEnv{dir: dir, log: filepath.Join(dir, "fake.log"), inflight: filepath.Join(dir, "inflight.log")}
	for k, sub := range map[string]string{
		"HOME": "home", "XDG_STATE_HOME": "state", "XDG_DATA_HOME": "data", "XDG_CONFIG_HOME": "config",
		"OPENDAISUGI_HOME": "odhome",
	} {
		p := filepath.Join(dir, sub)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(k, p)
	}
	for env, body := range map[string]string{
		"COPPICE_SPRIG_BIN":   fakeRefuseScript,
		"COPPICE_DAISUGI_BIN": fakeDaisugiScript,
		"COPPICE_CLAUDE_BIN":  fakeRefuseScript,
	} {
		name := strings.ToLower(strings.TrimPrefix(env, "COPPICE_"))
		p := filepath.Join(dir, "fake-"+name)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv(env, p)
	}
	t.Setenv("FAKE_LOG", e.log)
	t.Setenv("FAKE_INFLIGHT", e.inflight)
	t.Setenv("FAKE_SENTINEL", "")
	t.Setenv("FAKE_TREE_MS", "")
	t.Setenv("FAKE_TREE_GRANDCHILD", "")
	t.Setenv("FAKE_TREE_ERR_IF", "")
	t.Setenv("FAKE_TREE_ERR_ONCE", "")
	t.Setenv("FAKE_BUNDLE_GRANDCHILD", "")
	t.Setenv("FAKE_BUNDLE_HANG", "")
	t.Setenv("FAKE_TREE_STATUS", "")
	t.Setenv("FAKE_TREE_EXIT", "")
	t.Setenv("FAKE_TREE_ERR", "")
	t.Setenv("FAKE_FAIL_URL", "")
	t.Setenv("FAKE_FAIL_ERR", "")
	t.Setenv("FAKE_DESK_WIRE", "")
	t.Setenv("FAKE_DESK_BASE", "")
	t.Setenv("FAKE_FREE_BASE", "")
	e.requireScratch(t)
	return e
}

// requireScratch fails the test when a binary the server resolves is not
// inside the test's scratch dir.
func (e *fakeEnv) requireScratch(t *testing.T) {
	t.Helper()
	for name, bin := range map[string]string{"claude": os.Getenv("COPPICE_CLAUDE_BIN"), "sprig": os.Getenv("COPPICE_SPRIG_BIN"), "daisugi": daisugiBin()} {
		if !filepath.IsAbs(bin) || !strings.HasPrefix(bin, e.dir+string(filepath.Separator)) {
			t.Fatalf("the %s binary resolves to %q, outside the test's scratch %s", name, bin, e.dir)
		}
	}
	for _, k := range []string{"HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_CONFIG_HOME", "OPENDAISUGI_HOME"} {
		if v := os.Getenv(k); !strings.HasPrefix(v, e.dir+string(filepath.Separator)) {
			t.Fatalf("%s is %q, outside the test's scratch %s", k, v, e.dir)
		}
	}
}

// read is a file's text, or "".
func read(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

// maxInflight is the most calls that ran at once, from the start/end lines.
func (e *fakeEnv) maxInflight() int {
	cur, max := 0, 0
	for _, l := range strings.Split(read(e.inflight), "\n") {
		switch {
		case strings.HasPrefix(l, "start "):
			cur++
			if cur > max {
				max = cur
			}
		case strings.HasPrefix(l, "end "):
			cur--
		}
	}
	return max
}

// waitFor polls cond until it holds or the time is up.
func waitUntil(t *testing.T, what string, within time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// noteTexts are the texts of the notes the server holds.
func noteTexts(s *Server) []string {
	s.notesMu.Lock()
	defer s.notesMu.Unlock()
	var out []string
	for _, n := range s.notes {
		out = append(out, n.Text)
	}
	return out
}

// grepTree lists every file under roots whose bytes hold needle.
func grepTree(roots []string, needle string) []string {
	var hits []string
	for _, root := range roots {
		_ = filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
			if err != nil || !fi.Mode().IsRegular() {
				return nil
			}
			if b, err := os.ReadFile(p); err == nil && strings.Contains(string(b), needle) {
				hits = append(hits, p)
			}
			return nil
		})
	}
	return hits
}
