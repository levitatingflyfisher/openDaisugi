package web

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/opendaisugi/coppice/internal/datahome"
)

const defaultPersonaPack = "software-factory"

var validPersonaSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)

// PersonaRecord is the unified JSON view returned by GET /api/personas and
// POST /api/personas for Canopy and CLI clients.
type PersonaRecord struct {
	ID           string   `json:"id"`
	Slug         string   `json:"slug"`
	Pack         string   `json:"pack,omitempty"`
	Source       string   `json:"source"`
	Name         string   `json:"name"`
	Title        string   `json:"title"`
	Role         string   `json:"role"`
	Archetype    string   `json:"archetype,omitempty"`
	Badge        string   `json:"badge"`
	Accent       string   `json:"accent"`
	Domain       string   `json:"domain"`
	Quote        string   `json:"quote"`
	Command      string   `json:"command"`
	File         string   `json:"file"`
	File128      string   `json:"file128"`
	PandoStore   string   `json:"pando_store,omitempty"`
	WillowHandle string   `json:"willow_handle,omitempty"`
	SprigProfile string   `json:"sprig_profile,omitempty"`
	Priority     int      `json:"priority,omitempty"`
	Aliases      []string `json:"aliases,omitempty"`
	Tags         []string `json:"tags,omitempty"`
}

type PersonaPackSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Count       int    `json:"count"`
	Manifest    string `json:"manifest,omitempty"`
}

type PersonaAvatarOption struct {
	ID      string `json:"id"`
	Pack    string `json:"pack"`
	Name    string `json:"name"`
	File    string `json:"file"`
	File128 string `json:"file128"`
}

type embeddedPackIndex struct {
	Version     int                  `json:"version"`
	DefaultPack string               `json:"default_pack"`
	Packs       []PersonaPackSummary `json:"packs"`
}

type embeddedPackManifest struct {
	Version     int             `json:"version"`
	Pack        string          `json:"pack"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Portraits   []PersonaRecord `json:"portraits"`
}

type overlayMeta struct {
	Mode   string `json:"mode"`
	Source string `json:"source"`
}

type soulJSONFile struct {
	SchemaVersion  int            `json:"schema_version,omitempty"`
	Spec           string         `json:"spec,omitempty"`
	ID             string         `json:"id,omitempty"`
	Slug           string         `json:"slug,omitempty"`
	Pack           string         `json:"pack,omitempty"`
	Name           string         `json:"name,omitempty"`
	Title          string         `json:"title,omitempty"`
	Role           string         `json:"role,omitempty"`
	Archetype      string         `json:"archetype,omitempty"`
	Badge          string         `json:"badge,omitempty"`
	Accent         string         `json:"accent,omitempty"`
	Domain         string         `json:"domain,omitempty"`
	Quote          string         `json:"quote,omitempty"`
	Command        string         `json:"command,omitempty"`
	Portrait       string         `json:"portrait,omitempty"`
	Portrait128    string         `json:"portrait_128,omitempty"`
	PandoStore     string         `json:"pando_store,omitempty"`
	WardenEnvelope map[string]any `json:"warden_envelope,omitempty"`
	WillowHandle   string         `json:"willow_handle,omitempty"`
	SprigProfile   string         `json:"sprig_profile,omitempty"`
	Priority       int            `json:"priority,omitempty"`
	Aliases        []string       `json:"aliases,omitempty"`
	Tags           []string       `json:"tags,omitempty"`
}

func (s *Server) personasDir() string {
	if d := strings.TrimSpace(s.opts.PersonasDir); d != "" {
		return filepath.Clean(d)
	}
	if env := strings.TrimSpace(os.Getenv("OPENDAISUGI_PERSONAS_DIR")); env != "" {
		home, _ := os.UserHomeDir()
		return expandUserPath(env, home)
	}
	if base := strings.TrimSpace(datahome.Default()); base != "" {
		return filepath.Join(base, "personas")
	}
	home, _ := os.UserHomeDir()
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".opendaisugi", "personas")
}

func (s *Server) personaOverlayRoutes() {
	s.mux.HandleFunc("GET /portraits/overlay/{slug}/{file}", s.handleOverlayPortrait)
}

func (s *Server) handleOverlayPortrait(w http.ResponseWriter, r *http.Request) {
	slug := strings.TrimSpace(r.PathValue("slug"))
	file := strings.TrimSpace(r.PathValue("file"))
	if !validPersonaSlug.MatchString(slug) {
		http.NotFound(w, r)
		return
	}
	if file == "" || strings.Contains(file, "/") || strings.Contains(file, "\\") || strings.HasPrefix(file, ".") || strings.HasPrefix(file, "_") {
		http.NotFound(w, r)
		return
	}
	ext := strings.ToLower(path.Ext(file))
	var contentType string
	switch ext {
	case ".webp":
		contentType = "image/webp"
	case ".png":
		contentType = "image/png"
	default:
		http.NotFound(w, r)
		return
	}
	root := s.personasDir()
	if root == "" {
		http.NotFound(w, r)
		return
	}
	pdir := filepath.Join(root, slug)
	st, err := os.Stat(pdir)
	if err != nil || !st.IsDir() {
		http.NotFound(w, r)
		return
	}
	target := filepath.Join(pdir, file)
	// Lstat, not Stat: this route has no token check, so a symlink placed in
	// the persona folder must not serve a file from elsewhere.
	info, err := os.Lstat(target)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4*1024*1024 {
		http.NotFound(w, r)
		return
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func loadEmbeddedPacks() ([]PersonaPackSummary, map[string][]PersonaRecord, []PersonaAvatarOption) {
	static := StaticFiles()
	rawIdx, err := fs.ReadFile(static, "portraits/packs/index.json")
	if err != nil {
		return nil, map[string][]PersonaRecord{}, nil
	}
	var idx embeddedPackIndex
	if err := json.Unmarshal(rawIdx, &idx); err != nil {
		return nil, map[string][]PersonaRecord{}, nil
	}
	byPack := make(map[string][]PersonaRecord, len(idx.Packs))
	avatars := make([]PersonaAvatarOption, 0, 20)
	for _, p := range idx.Packs {
		raw, err := fs.ReadFile(static, "portraits/packs/"+p.ID+"/manifest.json")
		if err != nil {
			continue
		}
		var m embeddedPackManifest
		if err := json.Unmarshal(raw, &m); err != nil {
			continue
		}
		for i := range m.Portraits {
			if m.Portraits[i].Source == "" {
				m.Portraits[i].Source = "pack"
			}
			if m.Portraits[i].Pack == "" {
				m.Portraits[i].Pack = p.ID
			}
			if m.Portraits[i].Slug == "" {
				m.Portraits[i].Slug = m.Portraits[i].ID
			}
			avatars = append(avatars, PersonaAvatarOption{
				ID:      p.ID + "/" + m.Portraits[i].ID,
				Pack:    p.ID,
				Name:    m.Portraits[i].Name,
				File:    m.Portraits[i].File,
				File128: m.Portraits[i].File128,
			})
		}
		byPack[p.ID] = m.Portraits
	}
	return idx.Packs, byPack, avatars
}

func parseSoulMarkdownFallback(slug, text string) (name, title, quote, domain string) {
	name = strings.ReplaceAll(slug, "-", " ")
	if len(name) > 0 {
		name = strings.ToUpper(name[:1]) + name[1:]
	}
	title = "Custom Persona"
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "# ") {
			h := strings.TrimSpace(strings.TrimPrefix(line, "# "))
			if idx := strings.Index(h, "("); idx > 0 && strings.HasSuffix(h, ")") {
				name = strings.TrimSpace(h[:idx])
				title = strings.TrimSpace(h[idx+1 : len(h)-1])
			} else if h != "" {
				name = h
			}
		} else if strings.HasPrefix(line, "> ") && quote == "" {
			quote = strings.TrimSpace(strings.TrimPrefix(line, "> "))
		} else if strings.HasPrefix(strings.ToLower(line), "- **domain:**") && domain == "" {
			domain = strings.TrimSpace(line[len("- **domain:**"):])
		}
	}
	if quote == "" {
		quote = "Loaded from SOUL.md overlay."
	}
	return name, title, quote, domain
}

func loadOverlayPersonas(dir string) ([]PersonaRecord, overlayMeta) {
	var meta overlayMeta
	if dir == "" {
		return nil, meta
	}
	if raw, err := os.ReadFile(filepath.Join(dir, ".overlay.json")); err == nil {
		_ = json.Unmarshal(raw, &meta)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, meta
	}
	var out []PersonaRecord
	for _, ent := range entries {
		slug := ent.Name()
		if strings.HasPrefix(slug, ".") || !validPersonaSlug.MatchString(slug) {
			continue
		}
		pdir := filepath.Join(dir, slug)
		st, err := os.Stat(pdir)
		if err != nil || !st.IsDir() {
			continue
		}
		soulJSONPath := filepath.Join(pdir, "soul.json")
		soulMDPath := filepath.Join(pdir, "SOUL.md")
		rawJSON, errJSON := os.ReadFile(soulJSONPath)
		rawMD, errMD := os.ReadFile(soulMDPath)
		if errJSON != nil && errMD != nil {
			continue
		}
		var sf soulJSONFile
		if errJSON == nil {
			_ = json.Unmarshal(rawJSON, &sf)
		}
		mdName, mdTitle, mdQuote, mdDomain := "", "", "", ""
		if errMD == nil {
			mdName, mdTitle, mdQuote, mdDomain = parseSoulMarkdownFallback(slug, string(rawMD))
		}
		rec := PersonaRecord{
			ID:           slug,
			Slug:         slug,
			Source:       "overlay",
			Name:         firstNonEmpty(sf.Name, mdName, slug),
			Title:        firstNonEmpty(sf.Title, sf.Role, mdTitle, "Custom Resident"),
			Role:         firstNonEmpty(sf.Role, sf.Title, mdTitle, "Custom Resident"),
			Archetype:    firstNonEmpty(sf.Archetype, sf.Title, "Resident"),
			Badge:        firstNonEmpty(sf.Badge, "OVERLAY"),
			Accent:       firstNonEmpty(sf.Accent, "#3b6ea5"),
			Domain:       firstNonEmpty(sf.Domain, mdDomain, "Custom SOUL.md resident"),
			Quote:        firstNonEmpty(sf.Quote, mdQuote, "Ready for instructions."),
			Command:      firstNonEmpty(sf.Command, "sprig --persona "+slug),
			PandoStore:   firstNonEmpty(sf.PandoStore, "work"),
			WillowHandle: firstNonEmpty(sf.WillowHandle, "@"+slug),
			SprigProfile: firstNonEmpty(sf.SprigProfile, "default"),
			Priority:     sf.Priority,
			Aliases:      sf.Aliases,
			Tags:         sf.Tags,
		}
		if rec.Priority <= 0 {
			rec.Priority = 50
		}
		// Resolve portrait paths cleanly (overlay files win, else embedded pack reference)
		if fileExists(filepath.Join(pdir, "portrait.webp")) {
			rec.File = "portraits/overlay/" + slug + "/portrait.webp"
		} else if fileExists(filepath.Join(pdir, "portrait.png")) {
			rec.File = "portraits/overlay/" + slug + "/portrait.png"
		} else if strings.HasPrefix(sf.Portrait, "portraits/packs/") {
			rec.File = sf.Portrait
		} else {
			rec.File = "portraits/packs/software-factory/planner.webp"
		}

		if fileExists(filepath.Join(pdir, "portrait-128.webp")) {
			rec.File128 = "portraits/overlay/" + slug + "/portrait-128.webp"
		} else if strings.HasPrefix(sf.Portrait128, "portraits/packs/") {
			rec.File128 = sf.Portrait128
		} else {
			rec.File128 = rec.File
		}

		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, meta
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func (s *Server) handlePersonasList(w http.ResponseWriter, r *http.Request) {
	packs, byPack, avatars := loadEmbeddedPacks()
	overlay, meta := loadOverlayPersonas(s.personasDir())

	reqPack := strings.TrimSpace(strings.ToLower(r.URL.Query().Get("pack")))
	activePack := defaultPersonaPack
	overlayMode := "none"
	var result []PersonaRecord

	if reqPack != "" && reqPack != "overlay" {
		if packList, ok := byPack[reqPack]; ok {
			activePack = reqPack
			result = append(result, packList...)
			if len(overlay) > 0 && meta.Mode != "replace" {
				result = mergeOverlayOntoPack(overlay, packList)
				overlayMode = "merge"
			} else {
				overlayMode = "pack-only"
			}
		} else {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("Unknown starter pack %q.", reqPack))
			return
		}
	} else if len(overlay) > 0 && (reqPack == "overlay" || strings.EqualFold(meta.Mode, "replace")) {
		activePack = "overlay"
		overlayMode = "replace"
		result = append(result, overlay...)
	} else if len(overlay) > 0 {
		activePack = defaultPersonaPack
		overlayMode = "merge"
		result = mergeOverlayOntoPack(overlay, byPack[defaultPersonaPack])
	} else {
		activePack = defaultPersonaPack
		overlayMode = "none"
		result = append(result, byPack[defaultPersonaPack]...)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"active_pack":    activePack,
		"default_pack":   defaultPersonaPack,
		"overlay_active": len(overlay) > 0,
		"overlay_count":  len(overlay),
		"overlay_mode":   overlayMode,
		"packs":          packs,
		"avatars":        avatars,
		"personas":       result,
	})
}

func mergeOverlayOntoPack(overlay, pack []PersonaRecord) []PersonaRecord {
	seen := make(map[string]bool, len(overlay)+len(pack))
	out := make([]PersonaRecord, 0, len(overlay)+len(pack))
	for _, p := range overlay {
		seen[p.ID] = true
		out = append(out, p)
	}
	for _, p := range pack {
		if !seen[p.ID] {
			out = append(out, p)
		}
	}
	return out
}

func slugifyPersona(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	prevDash := false
	for _, r := range low {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	s := strings.Trim(b.String(), "-")
	if len(s) > 48 {
		s = strings.TrimRight(s[:48], "-")
	}
	return s
}

func (s *Server) handlePersonasCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Slug         string `json:"slug"`
		Name         string `json:"name"`
		Title        string `json:"title"`
		Role         string `json:"role"`
		Badge        string `json:"badge"`
		Accent       string `json:"accent"`
		Domain       string `json:"domain"`
		Quote        string `json:"quote"`
		Avatar       string `json:"avatar"`
		Profile      string `json:"profile"`
		PandoStore   string `json:"pando_store"`
		WillowHandle string `json:"willow_handle"`
		SoulMD       string `json:"soul_md"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 128<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "Request body must be valid JSON.")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeErr(w, http.StatusBadRequest, "Persona name is required.")
		return
	}
	slug := strings.TrimSpace(strings.ToLower(body.Slug))
	if slug == "" {
		slug = slugifyPersona(name)
	}
	if !validPersonaSlug.MatchString(slug) {
		writeErr(w, http.StatusBadRequest, "Persona slug must start with a-z or 0-9 and use only a-z, 0-9, -, or _.")
		return
	}
	role := firstNonEmpty(body.Role, body.Title, "Custom Resident")
	title := firstNonEmpty(body.Title, body.Role, "Custom Resident")
	badge := strings.ToUpper(firstNonEmpty(body.Badge, "CUSTOM"))
	if len(badge) > 16 {
		badge = badge[:16]
	}
	accent := firstNonEmpty(body.Accent, "#3b6ea5")
	domain := firstNonEmpty(body.Domain, role)
	quote := firstNonEmpty(body.Quote, "Ready inside the active Warden envelope.")
	profile := firstNonEmpty(strings.ToLower(body.Profile), "default")
	if profile != "default" && profile != "freehand" {
		profile = "default"
	}
	pandoStore := firstNonEmpty(body.PandoStore, "work")
	willowHandle := firstNonEmpty(body.WillowHandle, "@"+slug)

	root := s.personasDir()
	if root == "" {
		writeErr(w, http.StatusInternalServerError, "Personas directory could not be resolved.")
		return
	}
	pdir := filepath.Join(root, slug)
	if err := os.MkdirAll(pdir, 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, "Could not create persona directory.")
		return
	}

	// Copy chosen built-in pack avatar into the new persona directory if specified.
	portraitRel := "portraits/packs/software-factory/planner.webp"
	portrait128Rel := "portraits/packs/software-factory/planner-128.webp"
	avatar := strings.TrimSpace(body.Avatar)
	if avatar != "" {
		if copied256, copied128, ok := copyEmbeddedAvatar(avatar, pdir); ok {
			portraitRel = "portraits/overlay/" + slug + "/" + copied256
			portrait128Rel = "portraits/overlay/" + slug + "/" + copied128
		}
	}

	soulText := strings.TrimSpace(body.SoulMD)
	if soulText == "" {
		soulText = fmt.Sprintf(
			"# %s (%s)\n\n- **Slug:** `%s`\n- **Role:** %s\n- **Domain:** %s\n\n## Voice\n\n> %s\n\n## Operating Principles\n\n- Read primary files and verify facts before proposing edits.\n- Respect the fail-closed openDaisugi Warden boundary on every tool call.\n- Keep answers concise, concrete, and free of filler.\n",
			name, title, slug, role, domain, quote,
		)
	}
	agentsText := fmt.Sprintf(
		"# AGENTS.md (%s)\n\nLoad `SOUL.md` as the primary persona identity and `soul.json` for runtime metadata.\n- Pando store: `%s`\n- Willow handle: `%s`\n- Sprig profile: `%s`\n",
		name, pandoStore, willowHandle, profile,
	)
	sf := soulJSONFile{
		SchemaVersion: 1,
		Spec:          "soulspec/v1",
		ID:            slug,
		Slug:          slug,
		Name:          name,
		Title:         title,
		Role:          role,
		Archetype:     role,
		Badge:         badge,
		Accent:        accent,
		Domain:        domain,
		Quote:         quote,
		Command:       "sprig --persona " + slug,
		Portrait:      "portrait.webp",
		Portrait128:   "portrait-128.webp",
		PandoStore:    pandoStore,
		WardenEnvelope: map[string]any{
			"mode":                            "enforce",
			"allow_outbound_without_approval": false,
		},
		WillowHandle: willowHandle,
		SprigProfile: profile,
		Priority:     5,
		Tags:         []string{"custom", profile},
	}
	if !fileExists(filepath.Join(pdir, "portrait.webp")) {
		sf.Portrait = portraitRel
		sf.Portrait128 = portrait128Rel
	}

	rawJSON, err := json.MarshalIndent(sf, "", "  ")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "Failed to encode soul.json.")
		return
	}
	if err := os.WriteFile(filepath.Join(pdir, "SOUL.md"), []byte(soulText+"\n"), 0o644); err != nil {
		writeErr(w, http.StatusInternalServerError, "Failed to write SOUL.md.")
		return
	}
	if err := os.WriteFile(filepath.Join(pdir, "AGENTS.md"), []byte(agentsText), 0o644); err != nil {
		writeErr(w, http.StatusInternalServerError, "Failed to write AGENTS.md.")
		return
	}
	if err := os.WriteFile(filepath.Join(pdir, "soul.json"), append(rawJSON, '\n'), 0o644); err != nil {
		writeErr(w, http.StatusInternalServerError, "Failed to write soul.json.")
		return
	}

	rec := PersonaRecord{
		ID:           slug,
		Slug:         slug,
		Source:       "overlay",
		Name:         name,
		Title:        title,
		Role:         role,
		Archetype:    role,
		Badge:        badge,
		Accent:       accent,
		Domain:       domain,
		Quote:        quote,
		Command:      sf.Command,
		File:         portraitRel,
		File128:      portrait128Rel,
		PandoStore:   pandoStore,
		WillowHandle: willowHandle,
		SprigProfile: profile,
		Priority:     sf.Priority,
		Tags:         sf.Tags,
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":      true,
		"persona": rec,
	})
}

func copyEmbeddedAvatar(avatarSpec, destDir string) (string, string, bool) {
	spec := strings.TrimPrefix(strings.TrimSpace(avatarSpec), "/")
	spec = strings.TrimPrefix(spec, "portraits/packs/")
	spec = strings.TrimSuffix(spec, "-128.webp")
	spec = strings.TrimSuffix(spec, ".webp")
	parts := strings.Split(spec, "/")
	if len(parts) != 2 {
		return "", "", false
	}
	packID, memberID := parts[0], parts[1]
	if !validPersonaSlug.MatchString(packID) || !validPersonaSlug.MatchString(memberID) {
		return "", "", false
	}
	static := StaticFiles()
	src256 := "portraits/packs/" + packID + "/" + memberID + ".webp"
	src128 := "portraits/packs/" + packID + "/" + memberID + "-128.webp"
	b256, err := fs.ReadFile(static, src256)
	if err != nil {
		return "", "", false
	}
	if err := os.WriteFile(filepath.Join(destDir, "portrait.webp"), b256, 0o644); err != nil {
		return "", "", false
	}
	if b128, err := fs.ReadFile(static, src128); err == nil {
		_ = os.WriteFile(filepath.Join(destDir, "portrait-128.webp"), b128, 0o644)
		return "portrait.webp", "portrait-128.webp", true
	}
	return "portrait.webp", "portrait.webp", true
}
