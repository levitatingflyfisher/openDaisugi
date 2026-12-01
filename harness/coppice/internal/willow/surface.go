package willow

import (
	"fmt"
	"math"
	"regexp"
	"strings"
)

const (
	// SurfaceSchemaVersion is the single declarative Liquid UI schema accepted by Willow.
	SurfaceSchemaVersion = "a2ui-1.0"
	maxSurfaceComponents = 16
	maxSurfaceBoxes      = 32
	maxSurfaceValues     = 32
)

var (
	surfaceIDPattern = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,64}$`)
	mediaURLPattern  = regexp.MustCompile(`^/api/media/[0-9a-f]{64}(\?thumb=1)?$`)
)

var allowedSurfaceComponentTypes = map[string]bool{
	"ImageAnnotator": true,
	"ApprovalDiff":   true,
	"ParamForm":      true,
	"DataCard":       true,
}

var allowedUIEventActions = map[string]bool{
	"annotate": true,
	"approve":  true,
	"deny":     true,
	"comment":  true,
	"submit":   true,
	"select":   true,
}

func isSafeSameOriginMediaRef(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	if isStrictMediaHandle(s) {
		return true
	}
	return mediaURLPattern.MatchString(s)
}

// ValidateUISurface enforces the strict fail-closed A2UI v1.0 declarative catalog.
// Unknown component types, untrusted script payloads, and non-same-origin media
// URLs are rejected before persisting to a Willow room.
func ValidateUISurface(raw map[string]any) (map[string]any, error) {
	if raw == nil {
		return nil, roomErrCoded("invalid_ui_surface", "", "ui_surface must be a JSON object")
	}
	ver, _ := raw["version"].(string)
	if strings.TrimSpace(ver) != SurfaceSchemaVersion {
		return nil, roomErrCoded("invalid_ui_surface", "Set ui_surface.version to a2ui-1.0.", "unsupported ui_surface version %q", ver)
	}
	surfaceID, _ := raw["surface_id"].(string)
	surfaceID = strings.TrimSpace(surfaceID)
	if !surfaceIDPattern.MatchString(surfaceID) {
		return nil, roomErrCoded("invalid_ui_surface", "", "invalid ui_surface.surface_id %q", surfaceID)
	}
	title, _ := raw["title"].(string)
	title = strings.TrimSpace(title)
	if title == "" || len([]rune(title)) > 160 {
		return nil, roomErrCoded("invalid_ui_surface", "", "ui_surface.title must be 1..160 characters")
	}

	rawComps, ok := raw["components"].([]any)
	if !ok || len(rawComps) == 0 {
		return nil, roomErrCoded("invalid_ui_surface", "", "ui_surface.components must be a non-empty array")
	}
	if len(rawComps) > maxSurfaceComponents {
		return nil, roomErrCoded("invalid_ui_surface", "", "ui_surface.components exceeds maximum of %d", maxSurfaceComponents)
	}

	cleanComps := make([]any, 0, len(rawComps))
	for i, item := range rawComps {
		comp, ok := item.(map[string]any)
		if !ok || comp == nil {
			return nil, roomErrCoded("invalid_ui_surface", "", "ui_surface.components[%d] must be an object", i)
		}
		typ, _ := comp["type"].(string)
		typ = strings.TrimSpace(typ)
		if !allowedSurfaceComponentTypes[typ] {
			return nil, roomErrCoded("invalid_ui_surface", "Allowed component types: ImageAnnotator, ApprovalDiff, ParamForm, DataCard.", "disallowed ui_surface component type %q", typ)
		}
		if typ == "ImageAnnotator" {
			mediaRef := ""
			if u, ok := comp["media_url"].(string); ok && strings.TrimSpace(u) != "" {
				mediaRef = u
			} else if u, ok := comp["media_uri"].(string); ok && strings.TrimSpace(u) != "" {
				mediaRef = u
			}
			if !isSafeSameOriginMediaRef(mediaRef) {
				return nil, roomErrCoded("invalid_ui_surface", "Use /api/media/<64-hex> or media://sha256:<64-hex>.", "ImageAnnotator requires a same-origin /api/media/<sha256> reference")
			}
		}
		cleanComps = append(cleanComps, cloneMap(comp))
	}

	out := cloneMap(raw)
	out["version"] = SurfaceSchemaVersion
	out["surface_id"] = surfaceID
	out["title"] = title
	out["components"] = cleanComps
	return out, nil
}

// ValidateUIEvent validates a typed user-activated ui_event turn emitted from
// Canopy's Liquid Inspector and stamps provenance role "user_ui_event".
func ValidateUIEvent(raw map[string]any) (map[string]any, error) {
	if raw == nil {
		return nil, roomErrCoded("invalid_ui_event", "", "ui_event must be a JSON object")
	}
	typ, _ := raw["type"].(string)
	if strings.TrimSpace(typ) != "ui_event" {
		return nil, roomErrCoded("invalid_ui_event", "", "ui_event.type must be 'ui_event'")
	}
	surfaceID, _ := raw["surface_id"].(string)
	surfaceID = strings.TrimSpace(surfaceID)
	if !surfaceIDPattern.MatchString(surfaceID) {
		return nil, roomErrCoded("invalid_ui_event", "", "invalid ui_event.surface_id %q", surfaceID)
	}
	action, _ := raw["action"].(string)
	action = strings.TrimSpace(action)
	if !allowedUIEventActions[action] {
		return nil, roomErrCoded("invalid_ui_event", "", "unsupported ui_event.action %q", action)
	}

	out := map[string]any{
		"type":       "ui_event",
		"role":       "user_ui_event",
		"surface_id": surfaceID,
		"action":     action,
	}
	if wid, ok := raw["widget_id"].(string); ok && strings.TrimSpace(wid) != "" {
		out["widget_id"] = truncateRunes(strings.TrimSpace(wid), 64)
	}
	if bh, ok := raw["base_hash"].(string); ok && strings.TrimSpace(bh) != "" {
		out["base_hash"] = truncateRunes(strings.TrimSpace(bh), 128)
	}
	if comment, ok := raw["comment"].(string); ok && strings.TrimSpace(comment) != "" {
		out["comment"] = truncateRunes(strings.TrimSpace(comment), 500)
	}
	if mediaRef, ok := raw["media_url"].(string); ok && strings.TrimSpace(mediaRef) != "" {
		if !isSafeSameOriginMediaRef(mediaRef) {
			return nil, roomErrCoded("invalid_ui_event", "", "ui_event.media_url must be a same-origin /api/media/<sha256> reference")
		}
		out["media_url"] = strings.TrimSpace(mediaRef)
	}

	if action == "annotate" {
		rawBoxes, ok := raw["boxes"].([]any)
		if !ok || len(rawBoxes) == 0 {
			return nil, roomErrCoded("invalid_ui_event", "", "annotate ui_event requires at least one box")
		}
		if len(rawBoxes) > maxSurfaceBoxes {
			return nil, roomErrCoded("invalid_ui_event", "", "annotate ui_event exceeds maximum of %d boxes", maxSurfaceBoxes)
		}
		cleanBoxes := make([]any, 0, len(rawBoxes))
		for i, item := range rawBoxes {
			bm, ok := item.(map[string]any)
			if !ok || bm == nil {
				return nil, roomErrCoded("invalid_ui_event", "", "boxes[%d] must be an object", i)
			}
			x, xok := extractUnitFloat(bm["x"])
			y, yok := extractUnitFloat(bm["y"])
			w, wok := extractUnitFloat(bm["w"])
			h, hok := extractUnitFloat(bm["h"])
			if !xok || !yok || !wok || !hok || w <= 0 || h <= 0 {
				return nil, roomErrCoded("invalid_ui_event", "", "boxes[%d] must contain normalized [0,1] x, y, w>0, h>0", i)
			}
			cleanBox := map[string]any{
				"x": math.Round(x*10000) / 10000,
				"y": math.Round(y*10000) / 10000,
				"w": math.Round(w*10000) / 10000,
				"h": math.Round(h*10000) / 10000,
			}
			if lbl, ok := bm["label"].(string); ok {
				if cleanLbl := truncateRunes(strings.TrimSpace(lbl), 80); cleanLbl != "" {
					cleanBox["label"] = cleanLbl
				}
			}
			cleanBoxes = append(cleanBoxes, cleanBox)
		}
		out["boxes"] = cleanBoxes
	}

	if vals, exists := raw["values"]; exists && vals != nil {
		vm, ok := vals.(map[string]any)
		if !ok {
			return nil, roomErrCoded("invalid_ui_event", "", "ui_event.values must be an object")
		}
		if len(vm) > maxSurfaceValues {
			return nil, roomErrCoded("invalid_ui_event", "", "ui_event.values exceeds maximum of %d keys", maxSurfaceValues)
		}
		cleanVals := make(map[string]any, len(vm))
		for k, v := range vm {
			ck := strings.TrimSpace(k)
			if !surfaceIDPattern.MatchString(ck) {
				return nil, roomErrCoded("invalid_ui_event", "", "invalid ui_event.values key %q", k)
			}
			switch tv := v.(type) {
			case string:
				cleanVals[ck] = truncateRunes(tv, 240)
			case bool:
				cleanVals[ck] = tv
			case float64:
				if math.IsNaN(tv) || math.IsInf(tv, 0) {
					return nil, roomErrCoded("invalid_ui_event", "", "ui_event.values[%q] must be finite", ck)
				}
				cleanVals[ck] = tv
			case int:
				cleanVals[ck] = float64(tv)
			case int64:
				cleanVals[ck] = float64(tv)
			default:
				return nil, roomErrCoded("invalid_ui_event", "", "ui_event.values[%q] must be string, number, or boolean", ck)
			}
		}
		out["values"] = cleanVals
	}

	return out, nil
}

func extractUnitFloat(v any) (float64, bool) {
	var f float64
	switch n := v.(type) {
	case float64:
		f = n
	case int:
		f = float64(n)
	case int64:
		f = float64(n)
	default:
		return 0, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > 1 {
		return 0, false
	}
	return f, true
}

func deriveSurfaceSummary(surface map[string]any) string {
	title, _ := surface["title"].(string)
	if clean := strings.TrimSpace(title); clean != "" {
		return truncateRunes("Surface: "+clean, MaxSummaryChars)
	}
	return "Surface ready"
}

func deriveUIEventSummary(ev map[string]any) string {
	action, _ := ev["action"].(string)
	surfaceID, _ := ev["surface_id"].(string)
	if action == "annotate" {
		if boxes, ok := ev["boxes"].([]any); ok {
			return truncateRunes(fmt.Sprintf("Annotated %d region(s) on %s", len(boxes), surfaceID), MaxSummaryChars)
		}
	}
	return truncateRunes(fmt.Sprintf("UI event: %s on %s", action, surfaceID), MaxSummaryChars)
}
