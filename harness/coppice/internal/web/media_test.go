package web

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8((x * 255) / max(1, w)),
				G: uint8((y * 255) / max(1, h)),
				B: 140,
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// makeTestJPEGWithEXIF produces a valid JPEG carrying a fake APP1 EXIF/GPS
// segment containing the marker string "GPS_SECRET_COORD_42" so tests can prove
// server-side EXIF stripping eliminates it completely.
func makeTestJPEGWithEXIF(t *testing.T, w, h int, secretMarker string) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 40, G: 120, B: 200, A: 255})
		}
	}
	var base bytes.Buffer
	if err := jpeg.Encode(&base, img, &jpeg.Options{Quality: 88}); err != nil {
		t.Fatal(err)
	}
	raw := base.Bytes()
	if len(raw) < 2 || raw[0] != 0xff || raw[1] != 0xd8 {
		t.Fatal("invalid base jpeg")
	}
	exifPayload := append([]byte("Exif\x00\x00"), []byte(secretMarker)...)
	segLen := uint16(len(exifPayload) + 2)
	var out bytes.Buffer
	out.Write(raw[:2]) // SOI
	out.Write([]byte{0xff, 0xe1})
	_ = binary.Write(&out, binary.BigEndian, segLen)
	out.Write(exifPayload)
	out.Write(raw[2:])
	return out.Bytes()
}

func TestMediaUploadPNGMultipartAndThumbServing(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	mediaDir := t.TempDir()
	ts, _, tok := newTestServer(t, Options{Dial: d, MediaDir: mediaDir})

	pngBytes := makeTestPNG(t, 400, 200)

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "screen.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(pngBytes); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/media", &body)
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST /api/media returned %d: %s", resp.StatusCode, string(b))
	}
	var res struct {
		OK           bool   `json:"ok"`
		Handle       string `json:"handle"`
		SHA256       string `json:"sha256"`
		MIME         string `json:"mime"`
		Bytes        int64  `json:"bytes"`
		Width        int    `json:"width"`
		Height       int    `json:"height"`
		ThumbURL     string `json:"thumb_url"`
		URL          string `json:"url"`
		ExifStripped bool   `json:"exif_stripped"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.MIME != "image/png" || res.Width != 400 || res.Height != 200 || !res.ExifStripped {
		t.Fatalf("unexpected upload response: %+v", res)
	}
	if !isStrictSHA256Hex(res.SHA256) || res.Handle != "media://sha256:"+res.SHA256 {
		t.Fatalf("unexpected handle/sha256: %+v", res)
	}
	if res.ThumbURL != "/api/media/"+res.SHA256+"?thumb=1" {
		t.Fatalf("unexpected thumb_url %q", res.ThumbURL)
	}

	// Fetch thumbnail and verify dimensions <= 160px and safe headers.
	tReq, _ := http.NewRequest(http.MethodGet, ts.URL+res.ThumbURL, nil)
	tReq.Header.Set("Authorization", "Bearer "+tok)
	tResp, err := http.DefaultClient.Do(tReq)
	if err != nil {
		t.Fatal(err)
	}
	defer tResp.Body.Close()
	if tResp.StatusCode != http.StatusOK {
		t.Fatalf("GET thumb returned %d", tResp.StatusCode)
	}
	if ct := tResp.Header.Get("Content-Type"); ct != "image/png" {
		t.Errorf("thumb Content-Type = %q, want image/png", ct)
	}
	if tResp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("missing nosniff header")
	}
	if cspHdr := tResp.Header.Get("Content-Security-Policy"); !strings.Contains(cspHdr, "img-src 'self';") {
		t.Errorf("CSP modified unexpectedly: %q", cspHdr)
	}
	thumbData, _ := io.ReadAll(tResp.Body)
	cfg, _, err := image.DecodeConfig(bytes.NewReader(thumbData))
	if err != nil {
		t.Fatalf("decode thumb failed: %v", err)
	}
	if cfg.Width != 160 || cfg.Height != 80 {
		t.Errorf("thumb dimensions = %dx%d, want 160x80", cfg.Width, cfg.Height)
	}
}

func TestMediaUploadStripsJPEGExifAndDeduplicates(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	mediaDir := t.TempDir()
	ts, _, tok := newTestServer(t, Options{Dial: d, MediaDir: mediaDir})

	secret := "GPS_SECRET_COORD_42_EXIF_PAYLOAD"
	jpgWithExif := makeTestJPEGWithEXIF(t, 320, 240, secret)
	if !bytes.Contains(jpgWithExif, []byte(secret)) {
		t.Fatal("test fixture missing EXIF marker")
	}

	upload := func(data []byte) map[string]any {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/media", bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "image/jpeg")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("upload returned %d: %s", resp.StatusCode, string(b))
		}
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	first := upload(jpgWithExif)
	second := upload(jpgWithExif)
	if first["sha256"] != second["sha256"] {
		t.Fatalf("expected deterministic dedup hash, got %v vs %v", first["sha256"], second["sha256"])
	}
	if first["exif_stripped"] != true {
		t.Fatalf("expected exif_stripped=true, got %v", first["exif_stripped"])
	}

	gReq, _ := http.NewRequest(http.MethodGet, ts.URL+first["url"].(string), nil)
	gReq.Header.Set("Authorization", "Bearer "+tok)
	gResp, err := http.DefaultClient.Do(gReq)
	if err != nil {
		t.Fatal(err)
	}
	defer gResp.Body.Close()
	served, _ := io.ReadAll(gResp.Body)
	if bytes.Contains(served, []byte(secret)) || bytes.Contains(served, []byte("Exif\x00\x00")) {
		t.Fatal("EXIF metadata survived server-side stripping!")
	}
	if _, _, err := image.Decode(bytes.NewReader(served)); err != nil {
		t.Fatalf("stripped JPEG is not decodable: %v", err)
	}
}

func TestMediaRejectsSpoofedAndOversizedAndTraversal(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	mediaDir := t.TempDir()
	ts, _, tok := newTestServer(t, Options{Dial: d, MediaDir: mediaDir})

	// 1. Magic-byte spoof: SVG/HTML claiming image/png -> 415
	for _, tc := range []struct {
		name string
		ct   string
		body string
	}{
		{"svg-as-png", "image/png", `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`},
		{"html-as-jpeg", "image/jpeg", `<!doctype html><html><script>alert(1)</script></html>`},
		{"text-as-webp", "image/webp", `not actually a webp file`},
	} {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/media", strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", tc.ct)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnsupportedMediaType {
			t.Errorf("%s: got status %d, want 415", tc.name, resp.StatusCode)
		}
	}

	// 2. Oversized (>25 MiB) -> 413
	huge := make([]byte, maxMediaUploadBytes+1024)
	copy(huge[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/media", bytes.NewReader(huge))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "image/png")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized upload: got status %d, want 413", resp.StatusCode)
	}

	// 3. Traversal & malformed sha256 -> 400
	for _, badPath := range []string{
		"/api/media/..%2F..%2Fetc%2Fpasswd",
		"/api/media/not-a-sha256",
		"/api/media/" + strings.Repeat("A", 64), // uppercase rejected
		"/api/media/" + strings.Repeat("a", 63), // too short
	} {
		gReq, _ := http.NewRequest(http.MethodGet, ts.URL+badPath, nil)
		gReq.Header.Set("Authorization", "Bearer "+tok)
		gResp, err := http.DefaultClient.Do(gReq)
		if err != nil {
			t.Fatal(err)
		}
		gResp.Body.Close()
		if gResp.StatusCode != http.StatusBadRequest {
			t.Errorf("GET %s: got status %d, want 400", badPath, gResp.StatusCode)
		}
	}
}

func TestWillowRoomPostWithMediaAttachmentPersistsHandles(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	mediaDir := t.TempDir()
	roomsDir := t.TempDir()
	ts, _, tok := newTestServer(t, Options{Dial: d, MediaDir: mediaDir, WillowRoomsRoot: roomsDir})

	// Upload a PNG first.
	upReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/media", bytes.NewReader(makeTestPNG(t, 64, 48)))
	upReq.Header.Set("Authorization", "Bearer "+tok)
	upReq.Header.Set("Content-Type", "image/png")
	upResp, err := http.DefaultClient.Do(upReq)
	if err != nil {
		t.Fatal(err)
	}
	var upOut struct {
		Handle string `json:"handle"`
	}
	_ = json.NewDecoder(upResp.Body).Decode(&upOut)
	upResp.Body.Close()
	if upResp.StatusCode != http.StatusCreated || upOut.Handle == "" {
		t.Fatalf("upload failed: status=%d handle=%q", upResp.StatusCode, upOut.Handle)
	}

	// Create room.
	crReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/willow/rooms", strings.NewReader(`{"name":"media-room"}`))
	crReq.Header.Set("Authorization", "Bearer "+tok)
	crReq.Header.Set("Content-Type", "application/json")
	crResp, err := http.DefaultClient.Do(crReq)
	if err != nil {
		t.Fatal(err)
	}
	crResp.Body.Close()
	if crResp.StatusCode != http.StatusOK {
		t.Fatalf("create room returned %d", crResp.StatusCode)
	}

	// Post image-only message (empty text, 1 attachment).
	postBody, _ := json.Marshal(map[string]any{
		"author":      "operator",
		"text":        "",
		"attachments": []string{upOut.Handle},
	})
	pReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/willow/rooms/media-room/post", bytes.NewReader(postBody))
	pReq.Header.Set("Authorization", "Bearer "+tok)
	pReq.Header.Set("Content-Type", "application/json")
	pResp, err := http.DefaultClient.Do(pReq)
	if err != nil {
		t.Fatal(err)
	}
	defer pResp.Body.Close()
	if pResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(pResp.Body)
		t.Fatalf("room post with attachment returned %d: %s", pResp.StatusCode, string(b))
	}

	// Fetch view and prove Payload["attachments"] persisted the handle.
	vReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/willow/rooms/media-room/view", nil)
	vReq.Header.Set("Authorization", "Bearer "+tok)
	vResp, err := http.DefaultClient.Do(vReq)
	if err != nil {
		t.Fatal(err)
	}
	defer vResp.Body.Close()
	var view struct {
		Events []struct {
			Payload map[string]any `json:"payload"`
		} `json:"events"`
	}
	if err := json.NewDecoder(vResp.Body).Decode(&view); err != nil {
		t.Fatal(err)
	}
	if len(view.Events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(view.Events))
	}
	atts, _ := view.Events[0].Payload["attachments"].([]any)
	if len(atts) != 1 || atts[0] != upOut.Handle {
		t.Fatalf("expected persisted attachment %q, got %#v", upOut.Handle, view.Events[0].Payload["attachments"])
	}
}

func TestMediaPrivateQueryParamAndPatchSensitivityToggle(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	mediaDir := t.TempDir()
	ts, _, tok := newTestServer(t, Options{Dial: d, MediaDir: mediaDir})

	// Upload with ?private=1 sets sensitivity=private in response and sidecar .meta.json.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/media?private=1", bytes.NewReader(makeTestPNG(t, 40, 30)))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "image/png")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var up struct {
		OK          bool   `json:"ok"`
		SHA256      string `json:"sha256"`
		Sensitivity string `json:"sensitivity"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&up)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || !up.OK || up.Sensitivity != "private" {
		t.Fatalf("POST /api/media?private=1 returned status=%d body=%+v", resp.StatusCode, up)
	}

	// Verify .meta.json recorded sensitivity=private on disk.
	metaPath := filepath.Join(mediaDir, up.SHA256[:2], up.SHA256+".meta.json")
	rawMeta, err := os.ReadFile(metaPath)
	if err != nil || !strings.Contains(string(rawMeta), `"sensitivity": "private"`) {
		t.Fatalf("expected sensitivity=private in meta.json, got err=%v raw=%s", err, string(rawMeta))
	}

	// Toggle back to normal via PATCH /api/media/{sha256}.
	patchReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/media/"+up.SHA256, strings.NewReader(`{"sensitivity":"normal"}`))
	patchReq.Header.Set("Authorization", "Bearer "+tok)
	patchReq.Header.Set("Content-Type", "application/json")
	patchResp, err := http.DefaultClient.Do(patchReq)
	if err != nil {
		t.Fatal(err)
	}
	var patched struct {
		OK          bool   `json:"ok"`
		Sensitivity string `json:"sensitivity"`
	}
	_ = json.NewDecoder(patchResp.Body).Decode(&patched)
	patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK || !patched.OK || patched.Sensitivity != "normal" {
		t.Fatalf("PATCH /api/media/%s returned status=%d body=%+v", up.SHA256, patchResp.StatusCode, patched)
	}

	// Toggle back to private via PATCH.
	patchReq2, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/media/"+up.SHA256, strings.NewReader(`{"sensitivity":"private"}`))
	patchReq2.Header.Set("Authorization", "Bearer "+tok)
	patchReq2.Header.Set("Content-Type", "application/json")
	patchResp2, err := http.DefaultClient.Do(patchReq2)
	if err != nil {
		t.Fatal(err)
	}
	patchResp2.Body.Close()
	if patchResp2.StatusCode != http.StatusOK {
		t.Fatalf("second PATCH returned %d", patchResp2.StatusCode)
	}
	rawMeta2, _ := os.ReadFile(metaPath)
	if !strings.Contains(string(rawMeta2), `"sensitivity": "private"`) {
		t.Fatalf("expected sensitivity=private after PATCH toggle, got %s", string(rawMeta2))
	}
}

// New media is private unless the operator marks it shareable, so a family
// photo dropped in the tray never goes to a cloud wire by default.
func TestMediaUploadIsPrivateByDefault(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	ts, _, tok := newTestServer(t, Options{Dial: d, MediaDir: t.TempDir()})
	for _, tc := range []struct {
		query, header, want string
	}{
		{"", "", "private"},
		{"", "normal", "normal"},
		{"?private=0", "", "normal"},
		{"?private=1", "", "private"},
		{"", "something", "private"},
	} {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/media"+tc.query, bytes.NewReader(makeTestPNG(t, 40, 30)))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "image/png")
		if tc.header != "" {
			req.Header.Set("X-Media-Sensitivity", tc.header)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var up struct {
			Sensitivity string `json:"sensitivity"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&up)
		resp.Body.Close()
		if resp.StatusCode != http.StatusCreated || up.Sensitivity != tc.want {
			t.Errorf("query %q header %q: status %d sensitivity %q, want %q", tc.query, tc.header, resp.StatusCode, up.Sensitivity, tc.want)
		}
	}
}
