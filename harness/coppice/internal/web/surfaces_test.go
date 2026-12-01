package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestWillowSurfaceAndUIEventRoundTrip(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	roomsRoot := t.TempDir()
	ts, _, tok := newTestServer(t, Options{
		Dial:            d,
		WillowRoomsRoot: roomsRoot,
	})

	doJSON := func(method, path string, body any) (*http.Response, map[string]any) {
		t.Helper()
		var rdr *bytes.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			rdr = bytes.NewReader(raw)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req, _ := http.NewRequest(method, ts.URL+path, rdr)
		req.Header.Set("Authorization", "Bearer "+tok)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		return resp, out
	}

	// 1. Create a Willow room.
	resp, _ := doJSON("POST", "/api/willow/rooms", map[string]any{"name": "design-review"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create room returned %d", resp.StatusCode)
	}

	validMediaURL := "/api/media/" + strings.Repeat("a", 64)

	// 2. Reject unknown/malicious component types fail-closed.
	badResp, badBody := doJSON("POST", "/api/willow/rooms/design-review/post", map[string]any{
		"author": "agent",
		"kind":   "human",
		"ui_surface": map[string]any{
			"version":    "a2ui-1.0",
			"surface_id": "bad_surf",
			"title":      "Malicious",
			"components": []any{
				map[string]any{"type": "RawHTML", "html": "<script>alert(1)</script>"},
			},
		},
	})
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for disallowed component type, got %d (%v)", badResp.StatusCode, badBody)
	}

	// 3. Reject non-same-origin ImageAnnotator media_url fail-closed.
	badURLResp, _ := doJSON("POST", "/api/willow/rooms/design-review/post", map[string]any{
		"author": "agent",
		"kind":   "human",
		"ui_surface": map[string]any{
			"version":    "a2ui-1.0",
			"surface_id": "bad_img",
			"title":      "Remote image",
			"components": []any{
				map[string]any{"type": "ImageAnnotator", "media_url": "https://evil.example/a.png"},
			},
		},
	})
	if badURLResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for external ImageAnnotator URL, got %d", badURLResp.StatusCode)
	}

	// 4. Post a valid A2UI v1.0 surface into the Willow room.
	surfResp, surfBody := doJSON("POST", "/api/willow/rooms/design-review/post", map[string]any{
		"author": "steward",
		"kind":   "human",
		"ui_surface": map[string]any{
			"version":    "a2ui-1.0",
			"surface_id": "surf_img_01",
			"title":      "Inspect PCB layout",
			"components": []any{
				map[string]any{
					"type":      "ImageAnnotator",
					"id":        "annot_1",
					"media_url": validMediaURL,
				},
			},
		},
	})
	if surfResp.StatusCode != http.StatusOK || surfBody["ok"] != true {
		t.Fatalf("valid ui_surface post failed: %d %v", surfResp.StatusCode, surfBody)
	}

	// 5. Verify GET /api/surfaces discovers the room's surface.
	listResp, listBody := doJSON("GET", "/api/surfaces?room=design-review", nil)
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/surfaces returned %d", listResp.StatusCode)
	}
	surfaces, _ := listBody["surfaces"].([]any)
	if len(surfaces) != 1 {
		t.Fatalf("expected 1 discovered surface, got %d (%v)", len(surfaces), listBody)
	}

	// 6. Reject out-of-range bounding box ui_event fail-closed.
	badEvResp, _ := doJSON("POST", "/api/willow/rooms/design-review/post", map[string]any{
		"author": "operator",
		"kind":   "human",
		"ui_event": map[string]any{
			"type":       "ui_event",
			"surface_id": "surf_img_01",
			"action":     "annotate",
			"boxes": []any{
				map[string]any{"x": 1.4, "y": 0.1, "w": 0.2, "h": 0.2},
			},
		},
	})
	if badEvResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for out-of-range box, got %d", badEvResp.StatusCode)
	}

	// 7. Post a valid typed ui_event back into the Willow room.
	evResp, evBody := doJSON("POST", "/api/willow/rooms/design-review/post", map[string]any{
		"author": "operator",
		"kind":   "human",
		"ui_event": map[string]any{
			"type":       "ui_event",
			"surface_id": "surf_img_01",
			"action":     "annotate",
			"media_url":  validMediaURL,
			"boxes": []any{
				map[string]any{"x": 0.12, "y": 0.24, "w": 0.35, "h": 0.28, "label": "check_pad"},
			},
		},
	})
	if evResp.StatusCode != http.StatusOK || evBody["ok"] != true {
		t.Fatalf("valid ui_event post failed: %d %v", evResp.StatusCode, evBody)
	}

	// 8. Verify Willow room view carries both ui_surface and ui_event with provenance role.
	viewResp, viewBody := doJSON("GET", "/api/willow/rooms/design-review/view", nil)
	if viewResp.StatusCode != http.StatusOK {
		t.Fatalf("GET room view returned %d", viewResp.StatusCode)
	}
	events, _ := viewBody["events"].([]any)
	foundSurface := false
	foundEvent := false
	for _, rawEv := range events {
		em, _ := rawEv.(map[string]any)
		payload, _ := em["payload"].(map[string]any)
		if payload["ui_surface"] != nil {
			foundSurface = true
		}
		if ue, ok := payload["ui_event"].(map[string]any); ok {
			foundEvent = true
			if payload["role"] != "user_ui_event" || ue["role"] != "user_ui_event" {
				t.Fatalf("expected user_ui_event provenance role, got payload=%v", payload)
			}
			boxes, _ := ue["boxes"].([]any)
			if len(boxes) != 1 {
				t.Fatalf("expected 1 persisted box, got %v", boxes)
			}
		}
	}
	if !foundSurface || !foundEvent {
		t.Fatalf("expected both ui_surface and ui_event in room view, got surface=%v event=%v", foundSurface, foundEvent)
	}
}
