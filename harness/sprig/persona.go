package sprig

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var validSprigPersonaSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)

// PersonaConfig holds the stateless SoulSpec identity loaded by `sprig --persona <slug>`.
type PersonaConfig struct {
	Slug         string
	Name         string
	Role         string
	SystemPrompt string
	SprigProfile string
	PandoStore   string
	WillowHandle string
	Dir          string
	// EnvelopePath is the persona's warden-envelope.json, or "" when the
	// folder has none. Every tool call must pass it as well as the run's own
	// envelope (warden check --narrow): a persona narrows, never widens.
	EnvelopePath string
}

type sprigSoulJSON struct {
	ID           string `json:"id"`
	Slug         string `json:"slug"`
	Name         string `json:"name"`
	Title        string `json:"title"`
	Role         string `json:"role"`
	PandoStore   string `json:"pando_store"`
	WillowHandle string `json:"willow_handle"`
	SprigProfile string `json:"sprig_profile"`
}

func resolvePersonasRoot(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	home := getenv("HOME")
	if d := usableDataPath(getenv("OPENDAISUGI_PERSONAS_DIR"), home); d != "" {
		return d
	}
	return filepath.Join(sprigDataHome(getenv, home), "personas")
}

// loadPersonaConfig loads ~/.opendaisugi/personas/<slug>/{SOUL.md,soul.json}
// for a stateless Hermes-style sprig run.
func loadPersonaConfig(slug string, getenv func(string) string) (*PersonaConfig, error) {
	clean := strings.ToLower(strings.TrimSpace(slug))
	if !validSprigPersonaSlug.MatchString(clean) {
		return nil, fmt.Errorf("invalid persona slug %q", slug)
	}
	root := resolvePersonasRoot(getenv)
	pdir := filepath.Join(root, clean)
	st, err := os.Stat(pdir)
	if err != nil || !st.IsDir() {
		return nil, fmt.Errorf("persona %q not found in %s", clean, root)
	}

	rawMD, errMD := os.ReadFile(filepath.Join(pdir, "SOUL.md"))
	rawJSON, errJSON := os.ReadFile(filepath.Join(pdir, "soul.json"))
	if errMD != nil && errJSON != nil {
		return nil, fmt.Errorf("persona %q at %s has neither SOUL.md nor soul.json", clean, pdir)
	}

	var sj sprigSoulJSON
	if errJSON == nil {
		if err := json.Unmarshal(rawJSON, &sj); err != nil {
			return nil, fmt.Errorf("parse %s/soul.json: %w", pdir, err)
		}
	}

	name := strings.TrimSpace(sj.Name)
	if name == "" {
		name = clean
	}
	role := strings.TrimSpace(sj.Role)
	if role == "" {
		role = strings.TrimSpace(sj.Title)
	}
	soulText := strings.TrimSpace(string(rawMD))
	if soulText == "" {
		soulText = fmt.Sprintf("# %s (%s)\n\n%s", name, role, PersonaWardenLine)
	}
	envPath, err := personaEnvelope(pdir)
	if err != nil {
		return nil, fmt.Errorf("persona %q: %w", clean, err)
	}

	return &PersonaConfig{
		Slug:         clean,
		Name:         name,
		Role:         role,
		SystemPrompt: soulText,
		SprigProfile: strings.TrimSpace(sj.SprigProfile),
		PandoStore:   strings.TrimSpace(sj.PandoStore),
		WillowHandle: strings.TrimSpace(sj.WillowHandle),
		Dir:          pdir,
		EnvelopePath: envPath,
	}, nil
}

// PersonaWardenLine is what a persona is told about its warden. Every
// writer of SOUL.md uses the same words.
const PersonaWardenLine = "Every tool call is checked against the warden envelope this run is under, " +
	"narrowed by this persona's warden-envelope.json when the folder has one; " +
	"a persona can narrow it, never widen it."

// personaEnvelope is the path of pdir's warden-envelope.json, "" when there
// is none, or an error when there is one sprig must not use: not a regular
// file, a path with white space (the warden command is split at white
// space), or not an envelope object. The warden validates the envelope in
// full on every call; this check only fails the start early and plainly.
func personaEnvelope(pdir string) (string, error) {
	p := filepath.Join(pdir, "warden-envelope.json")
	if _, err := os.Lstat(p); os.IsNotExist(err) {
		return "", nil
	}
	return narrowFile(p)
}

// narrowFile is p when sprig may hand it to warden check --narrow, or an
// error that says why not.
func narrowFile(p string) (string, error) {
	st, err := os.Lstat(p)
	if err != nil {
		return "", fmt.Errorf("cannot read %s: %w", p, err)
	}
	if !st.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", p)
	}
	if strings.ContainsAny(p, " \t\n\r\v\f") {
		return "", fmt.Errorf("%s has white space in its path; move the personas folder", p)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return "", fmt.Errorf("cannot read %s: %w", p, err)
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return "", fmt.Errorf("%s is not an envelope; write a real envelope there or delete the file", p)
	}
	if _, ok := doc["permissions"].(map[string]any); !ok {
		return "", fmt.Errorf("%s is not an envelope (no permissions object); write a real envelope there or delete the file", p)
	}
	return p, nil
}
