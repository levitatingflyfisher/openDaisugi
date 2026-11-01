package cli

import (
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

// unconfinedLine is the line shown when the warden is on and coppice's
// config turns the fence off. Only a fence stops a file access (ADR-0028).
// The Python oracle holds the same text and rule (fence_notice.py).
const unconfinedLine = "Files are not confined: the warden checks commands, but only a fence stops " +
	"a file access. Turn the fence on with fence = \"auto\" in coppice.toml."

// The floor's lines for agent work unfenced with the warden off (O43): there
// "auto" would not fence either, so they name "on". The Python oracle holds
// the same texts (fence_notice.LINE_OFF, LINE_WARDEN_OFF).
const unconfinedLineOff = "Files are not confined: the fence is off, and so is the warden. " +
	"Turn the fence on with fence = \"on\" in coppice.toml."

const unconfinedLineWardenOff = "Files are not confined: fence = \"auto\" fences agent panes only while " +
	"the warden is on, and the warden is off. Turn the warden on, or set fence = \"on\" in coppice.toml."

// unconfinedLineUnknown is the line for a fence setting that cannot be read
// (security Low on 003217b3): say so, warden on or off, rather than fall quietly
// to "auto". The Python oracle holds the same text (fence_notice.LINE_UNKNOWN).
const unconfinedLineUnknown = "Cannot tell whether files are confined: the fence setting in coppice.toml " +
	"cannot be read. coppice pane list shows each pane's fence."

// coppiceConfigPath is where coppice reads its config:
// $XDG_CONFIG_HOME/coppice/coppice.toml, else ~/.config/coppice/coppice.toml.
func (e *Env) coppiceConfigPath() string {
	base := e.env["XDG_CONFIG_HOME"]
	if base == "" {
		base = filepath.Join(e.home, ".config")
	}
	return filepath.Join(base, "coppice", "coppice.toml")
}

// configFenceMode is the top-level fence setting of the file, read as TOML
// with the parser coppice uses: "on", "off" or "auto" (unset reads as
// "auto"); "unknown" when the file does not parse or the value is not one of
// those. ok is false when the file is missing or unreadable: coppice is not
// in use here.
func configFenceMode(path string) (mode string, ok bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	var data map[string]any
	if _, err := toml.Decode(string(raw), &data); err != nil {
		return "unknown", true
	}
	v, set := data["fence"]
	if !set {
		return "auto", true
	}
	switch v {
	case "on", "off", "auto":
		return v.(string), true
	}
	return "unknown", true
}

// fenceNotice is the floor's notice for the config's part of the rule, as
// fence_notice.notice: "off" gives unconfinedLine with the warden on and
// unconfinedLineOff without it; "auto" with the warden off gives
// unconfinedLineWardenOff; anything else "".
func fenceNotice(mode string, wardenOn bool) string {
	switch mode {
	case "on":
		return ""
	case "unknown":
		return unconfinedLineUnknown
	case "off":
		if wardenOn {
			return unconfinedLine
		}
		return unconfinedLineOff
	}
	if wardenOn {
		return ""
	}
	return unconfinedLineWardenOff
}

// wardenIsOn is true when the root holds envelopes and no DISARMED marker.
func wardenIsOn(root string) bool {
	if _, err := os.Stat(filepath.Join(root, "envelopes")); err != nil {
		return false
	}
	_, err := os.Lstat(filepath.Join(root, "DISARMED"))
	return err != nil
}

// unconfinedNotice is what the status commands show, as
// fence_notice.unconfined_notice: the floor's line, warden on or off, or ""
// when no coppice.toml exists, so a plain daisugi user is not told about a
// floor they do not run (O43).
func (e *Env) unconfinedNotice(root string) string {
	mode, ok := configFenceMode(e.coppiceConfigPath())
	if !ok {
		return ""
	}
	return fenceNotice(mode, wardenIsOn(root))
}
