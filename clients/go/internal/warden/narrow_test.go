package warden

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// loadNarrow refuses every file that is not a regular file holding an
// envelope, with the same fixed words as warden.load_narrow. The verdicts
// are in the shared cases tagged narrow.
func TestLoadNarrowRefusesWhatIsNotAnEnvelope(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.json")
	body := `{"generated_by":"t","task":"t","permissions":{"file_read":["/work/**"]}}`
	if err := os.WriteFile(good, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if env, why := loadNarrow(good); env == nil || why != "" {
		t.Fatalf("a real envelope was refused: %q", why)
	}
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, want string }{
		{filepath.Join(dir, "absent.json"), "cannot read "},
		{link, " is not a regular file"},
		{dir, " is not a regular file"},
		{write("old.json", `{"mode":"enforce","allow_outbound_without_approval":false}`), " is not an envelope"},
		{write("text.json", "not json"), " is not an envelope"},
		{write("list.json", "[]"), " is not an envelope"},
		{write("big.json", strings.Repeat(" ", narrowMaxBytes+1)), " bytes"},
	} {
		env, why := loadNarrow(tc.path)
		if env != nil || !strings.Contains(why, tc.want) {
			t.Errorf("%s: env=%v why=%q, want a refusal with %q", tc.path, env != nil, why, tc.want)
		}
	}
}
