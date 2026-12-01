package cli

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/steward"
	"daisugi-verify/internal/verify"
)

// noteFileState is one entry of a folder snapshot: its kind, size, mtime and
// bytes.
type noteFileState struct {
	Mode  fs.FileMode
	Size  int64
	MTime int64
	Bytes string
}

// snapshot is every file and folder under the roots, by path. A root that
// does not exist is recorded as missing.
func noteSnapshot(t *testing.T, roots ...string) map[string]noteFileState {
	t.Helper()
	out := map[string]noteFileState{}
	for _, root := range roots {
		if _, err := os.Lstat(root); os.IsNotExist(err) {
			out[root] = noteFileState{Mode: fs.ModeIrregular, Size: -1}
			continue
		}
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			st, err := os.Lstat(p)
			if err != nil {
				return err
			}
			s := noteFileState{Mode: st.Mode(), Size: st.Size(), MTime: st.ModTime().UnixNano()}
			if st.Mode().IsRegular() {
				b, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				s.Bytes = string(b)
			}
			out[p] = s
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func sameNoteSnapshot(t *testing.T, what string, before, after map[string]noteFileState) {
	t.Helper()
	var diff []string
	for p, b := range before {
		if a, ok := after[p]; !ok || a != b {
			diff = append(diff, "changed or gone: "+p)
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			diff = append(diff, "new: "+p)
		}
	}
	sort.Strings(diff)
	if len(diff) > 0 {
		t.Fatalf("%s wrote to disk:\n%s", what, strings.Join(diff, "\n"))
	}
}

// L20: note-open never writes. It prints a memory file's text, cut at
// 8 KiB with a last line that says so; a refused name and a config with
// no memory_dir give exit 2. Over every call the state folder, the memory
// folder and the data home keep the same files, sizes, mtimes and bytes,
// and a state folder that is not there is not made.
func TestL20NoteOpenNeverWrites(t *testing.T) {
	h := newStewardHome(t)
	mem := filepath.Join(h.home, "memory")
	if err := os.MkdirAll(filepath.Join(mem, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	small := "---\nname: owner voice\n---\nWrite plainly.\n\n**Why:** the owner reads in short gaps.\n"
	big := strings.Repeat("why and how to apply. ", 1000) // 22000 bytes
	for name, text := range map[string]string{"owner-voice.md": small, "big.md": big, "sub/inner.md": "inner",
		"plain": "no md", "MEMORY.md": "- [Owner voice](owner-voice.md)\n"} {
		if err := os.WriteFile(filepath.Join(mem, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(h.home, "outside.md"), filepath.Join(mem, "link.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.home, "outside.md"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _ := json.Marshal(map[string]any{"memory_dir": mem})
	if err := os.WriteFile(filepath.Join(h.state, "config.json"), cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(h.home, "state-empty")
	if err := os.MkdirAll(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(h.home, "state-missing")
	roots := []string{h.state, mem, h.data, empty, missing, filepath.Join(h.home, "outside.md")}
	before := noteSnapshot(t, roots...)

	code, out, errs := h.run(t, "", "note-open", "owner-voice", "--state", h.state)
	if code != 0 || out != small {
		t.Fatalf("open: %d %q %q", code, out, errs)
	}
	code, out, _ = h.run(t, "", "note-open", "--state", h.state, "big")
	want := fmt.Sprintf("\ncut at 8 KiB of %d bytes\n", len(big))
	if code != 0 || !strings.HasSuffix(out, want) || len(out) > 8<<10+len(want) ||
		!strings.HasPrefix(big, strings.TrimSuffix(out, want)) || len(out) < 8<<10 {
		t.Fatalf("the cap: %d, %d bytes, ends %q", code, len(out), out[max(0, len(out)-60):])
	}
	for _, name := range []string{".", "..", "../outside", "sub/inner", "/etc/passwd", "", "a b", "owner-voice.md/x",
		"bad\x00name", "-x", strings.Repeat("a", 200)} {
		code, out, errs := h.run(t, "", "note-open", name, "--state", h.state)
		if code != 2 || out != "" || errs == "" {
			t.Fatalf("name %q: %d %q %q", name, code, out, errs)
		}
	}
	for _, name := range []string{"link", "sub", "nothing"} {
		if code, out, _ := h.run(t, "", "note-open", name, "--state", h.state); code != 1 || out != "" {
			t.Fatalf("name %q: %d %q", name, code, out)
		}
	}
	for _, st := range []string{empty, missing} {
		code, out, errs := h.run(t, "", "note-open", "owner-voice", "--state", st)
		if code != 2 || out != "" || !strings.Contains(errs, "memory_dir") {
			t.Fatalf("no memory_dir in %s: %d %q %q", st, code, out, errs)
		}
	}
	if code, _, _ := h.run(t, "", "note-open", "--state", h.state); code != 2 {
		t.Fatalf("no name: %d", code)
	}
	if code, _, _ := h.run(t, "", "note-open", "a", "b", "--state", h.state); code != 2 {
		t.Fatalf("two names: %d", code)
	}
	sameNoteSnapshot(t, "note-open", before, noteSnapshot(t, roots...))
}

// noteEnvelope is the narrow steward envelope of the guide: Bash may run
// only `daisugi steward note-open NAME --state STATE`. The invariant pins
// the whole command, so no other daisugi verb and no other shell command
// passes.
func noteEnvelope(ws, state string) string {
	return "id: steward\ngenerated_by: test\ntask: the steward\npermissions:\n  shell: true\n  shell_allowlist:\n  - daisugi\n" +
		"  mcp_allowlist: [pando/zoom, pando/date]\n" +
		"  file_read:\n  - " + ws + "/**\ninvariants:\n- type: note_open_only\n  description: Bash runs only note-open.\n" +
		"  expr:\n    op: forall_steps\n    pred:\n      op: implies\n      a: {op: equals, path: type, value: shell}\n" +
		"      b: {op: matches, path: command, regex: '^daisugi steward note-open [A-Za-z0-9._][A-Za-z0-9._-]{0,127} --state " +
		regexp.QuoteMeta(state) + "$'}\n"
}

// S35: with memory_dir set, a live call needs the Bash tool and an
// envelope whose shell_allowlist names daisugi; then its turn names the
// exact command. The guide's envelope lets that command through and no
// other.
func TestStewardLiveCallCanRunNoteOpenAndNothingElse(t *testing.T) {
	h := newStewardHome(t)
	st := "--state=" + h.state
	h.run(t, "", "send", st, "--from", "planner", "Shipped 1a2b3c4.")
	block := "```json\n" + `{"replies": [], "ledger": [], "notes": [], "summary": "s"}` + "\n```"
	result, _ := json.Marshal(map[string]any{"type": "result", "is_error": false, "result": "Done.\n" + block,
		"usage": map[string]int{"input_tokens": 30, "output_tokens": 10}})
	os.WriteFile(filepath.Join(h.home, "result.json"), result, 0o600)
	writeExec(t, filepath.Join(h.bin, "claude"), "printf '%s\\n' \"$@\" > "+filepath.Join(h.home, "args")+
		"\ncat > "+filepath.Join(h.home, "prompt")+"\ncat "+filepath.Join(h.home, "result.json")+"\n")
	writeExec(t, filepath.Join(h.bin, "coppice"), "exit 0\n")
	mem := filepath.Join(h.home, "memory")
	os.MkdirAll(mem, 0o700)
	narrow := filepath.Join(h.home, "narrow.yaml")
	os.WriteFile(narrow, []byte(noteEnvelope(h.ws, h.state)), 0o600)
	closed := filepath.Join(h.home, "closed.yaml")
	os.WriteFile(closed, []byte("id: steward\ngenerated_by: test\ntask: the steward\npermissions:\n  shell: false\n"+
		"  mcp_allowlist: [pando/zoom, pando/date]\n"), 0o600)
	config := func(env string, tools ...string) {
		cfg, _ := json.Marshal(map[string]any{"workspace": h.ws, "envelope": env, "tools": tools, "memory_dir": mem})
		os.WriteFile(filepath.Join(h.state, "config.json"), cfg, 0o600)
	}
	config(narrow, "Read")
	if code, _, errs := h.run(t, "", "run-once", st); code != 2 || !strings.Contains(errs, "Bash") {
		t.Fatalf("no Bash: %d %q", code, errs)
	}
	config(closed, "Read", "Bash")
	if code, _, errs := h.run(t, "", "run-once", st); code != 2 || !strings.Contains(errs, "shell_allowlist") {
		t.Fatalf("no daisugi in the allowlist: %d %q", code, errs)
	}
	config(narrow, "Read", "Bash")
	if code, out, errs := h.run(t, "", "run-once", st); code != 0 {
		t.Fatalf("run-once: %d %q %q", code, out, errs)
	}
	args, _ := os.ReadFile(filepath.Join(h.home, "args"))
	if !strings.Contains(string(args), "run `daisugi steward note-open NAME --state "+h.state+"`") {
		t.Fatalf("the call's system prompt has no note-open line:\n%s", args)
	}

	env, perr, refusal := loadModelYAML(narrow, "Envelope", pmodel.Envelope)
	if perr != "" || refusal != "" {
		t.Fatalf("the envelope: %s %s", perr, refusal)
	}
	venv, err := verify.ParseEnvelope(json.RawMessage(pathways.DumpJSON(env)))
	if err != nil {
		t.Fatal(err)
	}
	for cmd, ok := range map[string]bool{
		"daisugi steward note-open owner-voice --state " + h.state:  true,
		"daisugi steward note-open ../outside --state " + h.state:   false,
		"daisugi steward send --from x hi":                          false,
		"daisugi steward note-open a --state /elsewhere":            false,
		"daisugi steward note-open a --state " + h.state + "; rm x": false,
		"cat /etc/passwd": false,
	} {
		plan, _ := json.Marshal(map[string]any{"task": "t", "steps": []any{map[string]any{"id": "s0", "type": "shell",
			"command": cmd}}})
		p, err := verify.ParsePlan(plan)
		if err != nil {
			t.Fatal(err)
		}
		if got := verify.Verify(p, venv, verify.VerifyOptions{Z3TimeoutMs: 500}); got.OK != ok {
			t.Fatalf("%q: ok=%v, want %v: %+v", cmd, got.OK, ok, got.Violations)
		}
	}
}

// S12a: notes import adds each line as a note with its source, once; a
// file with a bad line writes nothing. The shadow store takes the same
// import with --state <state>/shadow.
func TestStewardNotesImport(t *testing.T) {
	h := newStewardHome(t)
	good := filepath.Join(h.home, "good.jsonl")
	os.WriteFile(good, []byte(`{"text": "write plainly; the owner reads in short gaps", "source": "owner-voice"}
{"text": "say it in plain words", "source": "plain-words"}
`), 0o600)
	bad := filepath.Join(h.home, "bad.jsonl")
	os.WriteFile(bad, []byte(`{"text": "fine", "source": "owner-voice"}
{"text": "`+strings.Repeat("x", 281)+`", "source": "owner-voice"}
`), 0o600)
	shadow := filepath.Join(h.state, "shadow")
	for _, st := range []string{h.state, shadow} {
		code, out, errs := h.run(t, "", "notes", "import", bad, "--state", st)
		if code != 2 || out != "" || !strings.Contains(errs, "line 2") || !strings.Contains(errs, "280") {
			t.Fatalf("bad file into %s: %d %q %q", st, code, out, errs)
		}
		if _, err := os.Stat(filepath.Join(st, "steward.db")); !os.IsNotExist(err) {
			t.Fatalf("a refused file made the store in %s: %v", st, err)
		}
		if code, out, errs := h.run(t, "", "notes", "import", "--state", st, good); code != 0 || out != "imported 2 notes, 0 already there\n" {
			t.Fatalf("good file into %s: %d %q %q", st, code, out, errs)
		}
		if code, out, _ := h.run(t, "", "notes", "import", good, "--state", st); code != 0 || out != "imported 0 notes, 2 already there\n" {
			t.Fatalf("again into %s: %d %q", st, code, out)
		}
		s, err := steward.OpenStore(filepath.Join(st, "steward.db"))
		if err != nil {
			t.Fatal(err)
		}
		notes, _ := s.Notes()
		s.Close()
		if len(notes) != 2 || notes[0].Source != "plain-words" || notes[1].Source != "owner-voice" {
			t.Fatalf("notes in %s: %+v", st, notes)
		}
	}
	if code, _, _ := h.run(t, "", "notes", "import", "--state", h.state); code != 2 {
		t.Fatalf("no file: %d", code)
	}
	if code, _, _ := h.run(t, "", "notes", "export", good, "--state", h.state); code != 2 {
		t.Fatalf("unknown notes verb: %d", code)
	}
}
