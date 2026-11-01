package install

import (
	_ "embed"
	"errors"
	"os"
	"strings"

	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/wardenroot"
)

// The extensions, byte for byte the files Python ships in
// harness_pi/extension/index.ts, harness_pi/pando/index.ts and
// harness_opencode/plugin/daisugi-warden.ts. A test fails when they drift.
var (
	//go:embed assets/pi-index.ts
	PiExtension string
	//go:embed assets/pi-pando.ts
	PiPando string
	//go:embed assets/opencode-daisugi-warden.ts
	OpenCodePlugin string
)

// Harnesses is install.SUPPORTED_HARNESSES.
var Harnesses = []string{"pi", "opencode"}

// PiDir is install.pi_extension_dir.
func PiDir(home string) string { return wardenroot.Join(home, ".pi/agent/extensions/daisugi-warden") }

// PiPandoDir is install.pi_pando_dir: pi's Pando memory extension.
func PiPandoDir(home string) string {
	return wardenroot.Join(home, ".pi/agent/extensions/pando-memory")
}

// piPandoExeLine is the one line of the Pando extension install fills in
// with the absolute path of this daisugi (install._PI_PANDO_EXE_LINE).
const piPandoExeLine = `const DAISUGI = "daisugi";`

// piPandoText is install._pi_pando_text.
func piPandoText() (string, error) {
	if strings.Count(PiPando, piPandoExeLine) != 1 {
		return "", errors.New("harness_pi/pando/index.ts must hold " + pyjson.Repr(piPandoExeLine) + " once")
	}
	self, err := SelfEntry()
	if err != nil {
		return "", err
	}
	return strings.Replace(PiPando, piPandoExeLine, "const DAISUGI = "+pyjson.Dumps(self, true)+";", 1), nil
}

// OpenCodePath is install.opencode_plugin_path: under $XDG_CONFIG_HOME
// when it is absolute, else ~/.config.
func OpenCodePath(home string, env map[string]string) string {
	base := wardenroot.Join(home, ".config")
	if x := env["XDG_CONFIG_HOME"]; x != "" && strings.HasPrefix(x, "/") {
		base = wardenroot.PathStr(x)
	}
	return wardenroot.Join(base, "opencode/plugins/daisugi-warden.ts")
}

// Targets is install.harness_extension_targets.
func Targets(name, home string, env map[string]string) []string {
	if name == "opencode" {
		return []string{OpenCodePath(home, env)}
	}
	return []string{wardenroot.Join(PiDir(home), "index.ts"), wardenroot.Join(PiPandoDir(home), "index.ts")}
}

func isSymlink(p string) bool {
	st, err := os.Lstat(p)
	return err == nil && st.Mode()&os.ModeSymlink != 0
}

// HarnessError is the ValueError _install_opencode_plugin raises.
type HarnessError struct{ Msg string }

func (e *HarnessError) Error() string { return e.Msg }

// InstallHarness is install_harness_extension: each file written unless
// it already holds the same text; a symlink at a file is replaced, never
// written through. pi gets the warden extension and the Pando memory one.
func InstallHarness(name, home string, env map[string]string) ([]string, error) {
	if name == "opencode" {
		out := OpenCodePath(home, env)
		parent := wardenroot.Parent(out)
		if isSymlink(parent) {
			return nil, &HarnessError{Msg: parent + " is a symlink, so the plugin would land somewhere else. " +
				"Replace it with a directory, then run this again."}
		}
		return writeHarnessFile(out, OpenCodePlugin)
	}
	pando, err := piPandoText()
	if err != nil {
		return nil, err
	}
	// The OpenCode check on each file's own directory (security review, 14 Nov 2026),
	// before either file is written: install._refuse_symlinked_parent. A
	// symlinked ~/.pi/agent/extensions (dotfiles) stays allowed.
	for _, d := range []string{PiDir(home), PiPandoDir(home)} {
		if isSymlink(d) {
			return nil, &HarnessError{Msg: d + " is a symlink, so the extension would land somewhere else. " +
				"Replace it with a directory, then run this again."}
		}
	}
	written, err := writeHarnessFile(wardenroot.Join(PiDir(home), "index.ts"), PiExtension)
	if err != nil {
		return written, err
	}
	more, err := writeHarnessFile(wardenroot.Join(PiPandoDir(home), "index.ts"), pando)
	return append(written, more...), err
}

// writeHarnessFile is install._write_pi_file: out written unless it holds
// text, a symlink at out replaced, never written through.
func writeHarnessFile(out, text string) ([]string, error) {
	if err := os.MkdirAll(wardenroot.Parent(out), 0o777); err != nil {
		return nil, err
	}
	if isSymlink(out) {
		if err := os.Remove(out); err != nil {
			return nil, err
		}
	}
	if cur, err := os.ReadFile(out); err == nil && string(cur) == text {
		return nil, nil
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := wardenroot.ReplaceFile(out, text); err != nil {
		return nil, err
	}
	return []string{out}, nil
}

// UninstallHarness is uninstall_harness_extension: pi's two extension
// directories, or OpenCode's one plugin file (its directory may hold the
// user's own plugins). The directory that held them goes too when it is
// left empty, since install made it; the harness's own root stays.
func UninstallHarness(name, home string, env map[string]string) ([]string, error) {
	if name != "pi" {
		return removeHarnessPath(name, OpenCodePath(home, env))
	}
	removed, err := removeHarnessPath(name, PiDir(home))
	if err != nil {
		return removed, err
	}
	more, err := removeHarnessPath(name, PiPandoDir(home))
	return append(removed, more...), err
}

func removeHarnessPath(name, target string) ([]string, error) {
	if !isSymlink(target) && !pathExists(target) {
		return nil, nil
	}
	var err error
	if name == "pi" && isDirNoFollow(target) {
		err = os.RemoveAll(target)
	} else {
		err = os.Remove(target)
	}
	if err == nil {
		removeEmptyDir(wardenroot.Parent(target)) // a real, empty dir only
	}
	return []string{target}, err
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func isDirNoFollow(p string) bool {
	st, err := os.Lstat(p)
	return err == nil && st.IsDir()
}
