package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPersonasDefaultPackAndPackSwitching(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	emptyPersonas := t.TempDir()
	ts, _, tok := newTestServer(t, Options{Dial: d, PersonasDir: emptyPersonas})

	req, _ := http.NewRequest("GET", ts.URL+"/api/personas", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/personas status %d, want 200", resp.StatusCode)
	}
	var payload struct {
		OK            bool                  `json:"ok"`
		ActivePack    string                `json:"active_pack"`
		OverlayActive bool                  `json:"overlay_active"`
		Packs         []PersonaPackSummary  `json:"packs"`
		Avatars       []PersonaAvatarOption `json:"avatars"`
		Personas      []PersonaRecord       `json:"personas"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if !payload.OK || payload.ActivePack != "software-factory" || payload.OverlayActive {
		t.Fatalf("unexpected default payload: %+v", payload)
	}
	if len(payload.Packs) != 3 {
		t.Fatalf("expected 3 starter packs, got %d", len(payload.Packs))
	}
	if len(payload.Personas) != 6 {
		t.Fatalf("expected 6 software-factory personas, got %d", len(payload.Personas))
	}
	if len(payload.Avatars) != 16 {
		t.Fatalf("expected 16 built-in pack avatars, got %d", len(payload.Avatars))
	}

	// Switch to research-lab pack
	req2, _ := http.NewRequest("GET", ts.URL+"/api/personas?pack=research-lab", nil)
	req2.Header.Set("Authorization", "Bearer "+tok)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	var labPayload struct {
		ActivePack string          `json:"active_pack"`
		Personas   []PersonaRecord `json:"personas"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&labPayload); err != nil {
		t.Fatal(err)
	}
	if labPayload.ActivePack != "research-lab" || len(labPayload.Personas) != 5 {
		t.Fatalf("unexpected research-lab payload: %+v", labPayload)
	}
}

func TestPersonasCreateAndOverlayPortraitServing(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	personasDir := t.TempDir()
	ts, _, tok := newTestServer(t, Options{Dial: d, PersonasDir: personasDir})

	body := map[string]any{
		"name":    "Bench Auditor",
		"role":    "Lab Metrology",
		"avatar":  "research-lab/lab-scientist",
		"profile": "freehand",
		"quote":   "Check every sensor calibration before trusting the plot.",
	}
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", ts.URL+"/api/personas", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/personas status %d, want 201", resp.StatusCode)
	}
	var created struct {
		OK      bool          `json:"ok"`
		Persona PersonaRecord `json:"persona"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	if created.Persona.Slug != "bench-auditor" || created.Persona.SprigProfile != "freehand" {
		t.Fatalf("unexpected created persona: %+v", created.Persona)
	}

	// Verify SOUL.md, soul.json, AGENTS.md, and portrait.webp exist on disk
	for _, fn := range []string{"SOUL.md", "soul.json", "AGENTS.md", "portrait.webp", "portrait-128.webp"} {
		if _, err := os.Stat(filepath.Join(personasDir, "bench-auditor", fn)); err != nil {
			t.Errorf("missing generated file %s: %v", fn, err)
		}
	}

	// Verify overlay portrait serves cleanly and blocks path traversal
	imgResp, err := http.Get(ts.URL + "/portraits/overlay/bench-auditor/portrait.webp")
	if err != nil {
		t.Fatal(err)
	}
	imgResp.Body.Close()
	if imgResp.StatusCode != http.StatusOK || !strings.Contains(imgResp.Header.Get("Content-Type"), "image/webp") {
		t.Fatalf("overlay portrait status=%d ct=%q", imgResp.StatusCode, imgResp.Header.Get("Content-Type"))
	}

	badResp, err := http.Get(ts.URL + "/portraits/overlay/bench-auditor/SOUL.md")
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for non-image overlay file, got %d", badResp.StatusCode)
	}

	// Verify GET /api/personas now merges the custom resident ahead of default pack
	reqList, _ := http.NewRequest("GET", ts.URL+"/api/personas", nil)
	reqList.Header.Set("Authorization", "Bearer "+tok)
	listResp, err := http.DefaultClient.Do(reqList)
	if err != nil {
		t.Fatal(err)
	}
	defer listResp.Body.Close()
	var listPayload struct {
		OverlayActive bool            `json:"overlay_active"`
		OverlayMode   string          `json:"overlay_mode"`
		Personas      []PersonaRecord `json:"personas"`
	}
	if err := json.NewDecoder(listResp.Body).Decode(&listPayload); err != nil {
		t.Fatal(err)
	}
	if !listPayload.OverlayActive || listPayload.OverlayMode != "merge" || len(listPayload.Personas) != 7 {
		t.Fatalf("unexpected merged overlay payload: %+v", listPayload)
	}
	if listPayload.Personas[0].Slug != "bench-auditor" {
		t.Fatalf("expected custom overlay resident first, got %q", listPayload.Personas[0].Slug)
	}
}

func TestPersonasReplaceOverlayModeWithSymlink(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	srcDir := t.TempDir()
	customDir := filepath.Join(srcDir, "alpha-lead")
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(customDir, "SOUL.md"), []byte("# Alpha Lead (Lead)\n\n> Keep it crisp.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(customDir, "soul.json"), []byte(`{"id":"alpha-lead","name":"Alpha Lead","title":"Lead","priority":1}`), 0o644); err != nil {
		t.Fatal(err)
	}

	overlayDir := t.TempDir()
	if err := os.Symlink(customDir, filepath.Join(overlayDir, "alpha-lead")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(overlayDir, ".overlay.json"), []byte(`{"mode":"replace"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	ts, _, tok := newTestServer(t, Options{Dial: d, PersonasDir: overlayDir})
	req, _ := http.NewRequest("GET", ts.URL+"/api/personas", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var payload struct {
		ActivePack  string          `json:"active_pack"`
		OverlayMode string          `json:"overlay_mode"`
		Personas    []PersonaRecord `json:"personas"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if payload.ActivePack != "overlay" || payload.OverlayMode != "replace" || len(payload.Personas) != 1 || payload.Personas[0].Name != "Alpha Lead" {
		t.Fatalf("unexpected replace overlay payload: %+v", payload)
	}
}

// The portrait route has no token check, so it must serve only a real image
// file in the persona's folder: a symlink placed there could point anywhere
// (the 7 Dec security review, low 8). A symlinked persona folder stays allowed.
func TestOverlayPortraitRefusesASymlinkedFile(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	personasDir := t.TempDir()
	pdir := filepath.Join(personasDir, "alpha-lead")
	if err := os.MkdirAll(pdir, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "private.png")
	if err := os.WriteFile(outside, []byte("\x89PNG private"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(pdir, "portrait.png")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pdir, "portrait.webp"), []byte("RIFFxxxxWEBP"), 0o644); err != nil {
		t.Fatal(err)
	}
	ts, _, _ := newTestServer(t, Options{Dial: d, PersonasDir: personasDir})
	for file, want := range map[string]int{"portrait.png": http.StatusNotFound, "portrait.webp": http.StatusOK} {
		resp, err := http.Get(ts.URL + "/portraits/overlay/alpha-lead/" + file)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%s: status %d, want %d", file, resp.StatusCode, want)
		}
	}
}
