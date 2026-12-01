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
		soulText = fmt.Sprintf("# %s (%s)\n\nOperate inside the assigned fail-closed openDaisugi Warden envelope.", name, role)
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
	}, nil
}
