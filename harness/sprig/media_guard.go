package sprig

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	// DefaultMaxImagesPerTurn limits visual attachments per outbound request.
	DefaultMaxImagesPerTurn = 8
	// DefaultMaxMediaBytesPerTurn limits total inline media payload bytes per turn.
	DefaultMaxMediaBytesPerTurn int64 = 25 << 20 // 25 MiB

	// LocalVLMURLEnv configures the local OpenAI-compatible VLM fallback endpoint.
	LocalVLMURLEnv = "DAISUGI_LOCAL_VLM_URL"
	// LocalVLMModelEnv overrides the local fallback VLM model name (subject to OriginGuard).
	LocalVLMModelEnv = "DAISUGI_LOCAL_VLM_MODEL"

	// DefaultLocalVLMURL is the default local llama-server endpoint for private media fallback.
	DefaultLocalVLMURL = "http://127.0.0.1:8080/v1"
	// DefaultLocalVLMModel is the default Western/non-Chinese open-weight VLM for private media.
	DefaultLocalVLMModel = "gemma-4-e4b-it"
)

// MediaGuard error codes for programmatic handling and audit logs.
const (
	MediaGuardCodeExifUnstripped = "exif_unstripped"
	MediaGuardCodePrivateBlocked = "private_media_cloud_blocked"
	MediaGuardCodeCapExceeded    = "media_cap_exceeded"
	MediaGuardCodeOriginBlocked  = "local_vlm_origin_blocked"
	MediaGuardCodeUnsafeFallback = "local_vlm_not_local"
)

// MediaGuardError is a fail-closed refusal from MediaGuard.
type MediaGuardError struct {
	Code       string
	Wire       string
	Endpoint   string
	EgressZone string
	Handle     string
	Reason     string
}

func (e *MediaGuardError) Error() string {
	return fmt.Sprintf("MediaGuard blocked (%s, wire=%s, zone=%s): %s", e.Code, e.Wire, e.EgressZone, e.Reason)
}

// MediaGuardAudit records a single egress decision for session logging.
type MediaGuardAudit struct {
	Timestamp    time.Time `json:"ts"`
	Wire         string    `json:"wire"`
	Endpoint     string    `json:"endpoint"`
	EgressZone   string    `json:"egress_zone"`
	SHA256       string    `json:"sha256,omitempty"`
	MIME         string    `json:"mime,omitempty"`
	Bytes        int64     `json:"bytes,omitempty"`
	ExifStripped bool      `json:"exif_stripped"`
	Sensitivity  string    `json:"sensitivity,omitempty"`
	Allow        bool      `json:"allow"`
	Code         string    `json:"code,omitempty"`
	Reason       string    `json:"reason,omitempty"`
}

// MediaGuard enforces fail-closed privacy, EXIF-strip, sensitivity, and per-turn
// byte/image caps strictly BEFORE outbound model wire serialization.
type MediaGuard struct {
	MediaDir              string
	MaxImagesPerTurn      int
	MaxMediaBytesPerTurn  int64
	AutoStripExif         bool
	ForcePrivate          bool
	AllowRestrictedOrigin bool
	LocalVLMURL           string
	LocalVLMModel         string
	Getenv                func(string) string
	OnAudit               func(MediaGuardAudit)
}

func (g MediaGuard) getenv(k string) string {
	if g.Getenv != nil {
		return g.Getenv(k)
	}
	return os.Getenv(k)
}

func (g MediaGuard) maxImages() int {
	if g.MaxImagesPerTurn > 0 {
		return g.MaxImagesPerTurn
	}
	return DefaultMaxImagesPerTurn
}

func (g MediaGuard) maxBytes() int64 {
	if g.MaxMediaBytesPerTurn > 0 {
		return g.MaxMediaBytesPerTurn
	}
	return DefaultMaxMediaBytesPerTurn
}

func (g MediaGuard) mediaDir() string {
	if strings.TrimSpace(g.MediaDir) != "" {
		return strings.TrimSpace(g.MediaDir)
	}
	return DefaultMediaDir()
}

func (g MediaGuard) emitAudit(a MediaGuardAudit) {
	if g.OnAudit != nil {
		if a.Timestamp.IsZero() {
			a.Timestamp = time.Now().UTC()
		}
		g.OnAudit(a)
	}
}

// ClassifyEgressZone classifies an outbound wire endpoint as "local" (loopback,
// RFC1918 private LAN, Tailscale CGNAT/ts.net, or .local) or fail-closed "cloud".
func ClassifyEgressZone(endpoint string) string {
	raw := strings.TrimSpace(endpoint)
	if raw == "" {
		return "cloud"
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "cloud"
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return "cloud"
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".ts.net") {
		return "local"
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
			return "local"
		}
		// Tailscale CGNAT range 100.64.0.0/10
		if ip4 := ip.To4(); ip4 != nil && ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return "local"
		}
		return "cloud"
	}
	return "cloud"
}

// CheckHistory inspects every active non-text ContentPart in history strictly
// before wire serialization. It enforces:
//  1. Per-turn image count and total media byte caps.
//  2. Private-media cloud egress hard-block (sensitivity == "private" or ForcePrivate).
//  3. EXIF/GPS strip verification on all cloud-bound images (refuses unless
//     exif_stripped == true in sidecar .meta.json, or strips on the fly when
//     AutoStripExif is enabled).
func (g MediaGuard) CheckHistory(wire, endpoint string, history []Message) ([]Message, error) {
	zone := ClassifyEgressZone(endpoint)
	mediaDir := g.mediaDir()
	maxImgs := g.maxImages()
	maxTotalBytes := g.maxBytes()

	imgCount := 0
	var totalBytes int64
	out := cloneHistoryShallow(history)

	for mi := range out {
		if len(out[mi].Parts) == 0 {
			continue
		}
		for pi := range out[mi].Parts {
			p := &out[mi].Parts[pi]
			if p.Type == "text" || p.Type == "" {
				continue
			}

			// Resolve metadata and byte size.
			hexSum := strings.TrimSpace(p.SHA256)
			if hexSum == "" && p.MediaHandle != "" {
				if parsed, err := ParseMediaHandle(p.MediaHandle); err == nil {
					hexSum = parsed
				}
			}
			var meta MediaMeta
			hasMeta := false
			if isStrictHex64(hexSum) {
				if m, merr := ReadMediaMeta(mediaDir, hexSum); merr == nil {
					meta = m
					hasMeta = true
				}
			}

			partBytes := p.Bytes
			if partBytes <= 0 && hasMeta && meta.Bytes > 0 {
				partBytes = meta.Bytes
			}
			if partBytes <= 0 {
				if _, data, _, err := LoadPartBytes(*p, mediaDir); err == nil {
					partBytes = int64(len(data))
				}
			}
			if p.Type == "image" {
				imgCount++
				if imgCount > maxImgs {
					err := &MediaGuardError{
						Code:       MediaGuardCodeCapExceeded,
						Wire:       wire,
						Endpoint:   endpoint,
						EgressZone: zone,
						Handle:     p.MediaHandle,
						Reason:     fmt.Sprintf("turn exceeds max_images_per_turn limit (%d > %d)", imgCount, maxImgs),
					}
					g.emitAudit(MediaGuardAudit{
						Wire: wire, Endpoint: endpoint, EgressZone: zone, SHA256: hexSum,
						MIME: p.MIME, Bytes: partBytes, Allow: false, Code: err.Code, Reason: err.Reason,
					})
					return nil, err
				}
			}
			totalBytes += partBytes
			if totalBytes > maxTotalBytes {
				err := &MediaGuardError{
					Code:       MediaGuardCodeCapExceeded,
					Wire:       wire,
					Endpoint:   endpoint,
					EgressZone: zone,
					Handle:     p.MediaHandle,
					Reason:     fmt.Sprintf("turn exceeds max_media_bytes limit (%d > %d bytes)", totalBytes, maxTotalBytes),
				}
				g.emitAudit(MediaGuardAudit{
					Wire: wire, Endpoint: endpoint, EgressZone: zone, SHA256: hexSum,
					MIME: p.MIME, Bytes: partBytes, Allow: false, Code: err.Code, Reason: err.Reason,
				})
				return nil, err
			}

			// Determine sensitivity: explicit flag, part field, or sidecar meta.
			sensitivity := "normal"
			if g.ForcePrivate ||
				strings.EqualFold(strings.TrimSpace(p.Sensitivity), "private") ||
				(hasMeta && strings.EqualFold(strings.TrimSpace(meta.Sensitivity), "private")) {
				sensitivity = "private"
			}
			if sensitivity == "private" && zone == "cloud" {
				err := &MediaGuardError{
					Code:       MediaGuardCodePrivateBlocked,
					Wire:       wire,
					Endpoint:   endpoint,
					EgressZone: zone,
					Handle:     p.MediaHandle,
					Reason: fmt.Sprintf(
						"media %s is tagged sensitivity=private and cannot leave for cloud endpoint %q; "+
							"configure %s (default %s, model %s) or switch to --route local",
						nonEmptyRef(*p), endpoint, LocalVLMURLEnv, DefaultLocalVLMURL, DefaultLocalVLMModel,
					),
				}
				g.emitAudit(MediaGuardAudit{
					Wire: wire, Endpoint: endpoint, EgressZone: zone, SHA256: hexSum,
					MIME: p.MIME, Bytes: partBytes, Sensitivity: sensitivity,
					ExifStripped: hasMeta && meta.ExifStripped,
					Allow:        false, Code: err.Code, Reason: err.Reason,
				})
				return nil, err
			}

			// EXIF/GPS strip check for cloud-bound images.
			exifOK := !hasMeta && p.Type != "image"
			if p.Type == "image" {
				exifOK = hasMeta && meta.ExifStripped
				if zone == "cloud" && !exifOK {
					if g.AutoStripExif {
						stripped, serr := g.stripPartOnTheFly(mediaDir, *p)
						if serr != nil {
							err := &MediaGuardError{
								Code:       MediaGuardCodeExifUnstripped,
								Wire:       wire,
								Endpoint:   endpoint,
								EgressZone: zone,
								Handle:     p.MediaHandle,
								Reason:     fmt.Sprintf("auto EXIF strip failed for %s: %v", nonEmptyRef(*p), serr),
							}
							g.emitAudit(MediaGuardAudit{
								Wire: wire, Endpoint: endpoint, EgressZone: zone, SHA256: hexSum,
								MIME: p.MIME, Bytes: partBytes, Sensitivity: sensitivity,
								ExifStripped: false, Allow: false, Code: err.Code, Reason: err.Reason,
							})
							return nil, err
						}
						*p = stripped
						hexSum = stripped.SHA256
						partBytes = stripped.Bytes
						exifOK = true
					} else {
						err := &MediaGuardError{
							Code:       MediaGuardCodeExifUnstripped,
							Wire:       wire,
							Endpoint:   endpoint,
							EgressZone: zone,
							Handle:     p.MediaHandle,
							Reason: fmt.Sprintf(
								"cloud upload refused for image %s: sidecar .meta.json does not confirm exif_stripped=true",
								nonEmptyRef(*p),
							),
						}
						g.emitAudit(MediaGuardAudit{
							Wire: wire, Endpoint: endpoint, EgressZone: zone, SHA256: hexSum,
							MIME: p.MIME, Bytes: partBytes, Sensitivity: sensitivity,
							ExifStripped: false, Allow: false, Code: err.Code, Reason: err.Reason,
						})
						return nil, err
					}
				}
			}

			g.emitAudit(MediaGuardAudit{
				Wire: wire, Endpoint: endpoint, EgressZone: zone, SHA256: hexSum,
				MIME: p.MIME, Bytes: partBytes, Sensitivity: sensitivity,
				ExifStripped: exifOK, Allow: true,
			})
		}
	}
	return out, nil
}

func (g MediaGuard) stripPartOnTheFly(mediaDir string, p ContentPart) (ContentPart, error) {
	mimeType, raw, _, err := LoadPartBytes(p, mediaDir)
	if err != nil {
		return ContentPart{}, err
	}
	stored, err := StoreMediaBytes(mediaDir, raw, mimeType, p.Alt)
	if err != nil {
		return ContentPart{}, err
	}
	if strings.EqualFold(p.Sensitivity, "private") {
		stored.Sensitivity = "private"
		_ = SetMediaSensitivity(mediaDir, stored.SHA256, "private")
	}
	return stored, nil
}

func nonEmptyRef(p ContentPart) string {
	if p.MediaHandle != "" {
		return p.MediaHandle
	}
	if p.SHA256 != "" {
		return MediaHandlePrefix + p.SHA256
	}
	if p.Path != "" {
		return p.Path
	}
	return p.Type
}

// ResolveLocalVLMFallback resolves a configured local non-Chinese OpenAI-compatible
// VLM endpoint for private-media fallback. Returns configured=false when neither
// LocalVLMURL nor DAISUGI_LOCAL_VLM_URL is set. Strictly enforces both local egress
// zone classification and OriginGuard non-Chinese model weight compliance.
func (g MediaGuard) ResolveLocalVLMFallback() (baseURL, model string, configured bool, err error) {
	baseURL = strings.TrimSpace(g.LocalVLMURL)
	if baseURL == "" {
		baseURL = strings.TrimSpace(g.getenv(LocalVLMURLEnv))
	}
	if baseURL == "" {
		return "", "", false, nil
	}
	if ClassifyEgressZone(baseURL) != "local" {
		return "", "", true, &MediaGuardError{
			Code:       MediaGuardCodeUnsafeFallback,
			Wire:       "openai",
			Endpoint:   baseURL,
			EgressZone: "cloud",
			Reason:     fmt.Sprintf("%s=%q is not a local endpoint; refusing private media fallback", LocalVLMURLEnv, baseURL),
		}
	}
	model = strings.TrimSpace(g.LocalVLMModel)
	if model == "" {
		model = strings.TrimSpace(g.getenv(LocalVLMModelEnv))
	}
	if model == "" {
		model = DefaultLocalVLMModel
	}
	og := OriginGuard{AllowRestricted: g.AllowRestrictedOrigin, Getenv: g.Getenv}
	if oerr := og.Check(model); oerr != nil {
		return "", "", true, &MediaGuardError{
			Code:       MediaGuardCodeOriginBlocked,
			Wire:       "openai",
			Endpoint:   baseURL,
			EgressZone: "local",
			Reason:     oerr.Error(),
		}
	}
	return strings.TrimRight(baseURL, "/"), model, true, nil
}

// PrivateFallbackModel wraps a primary cloud Model so that when MediaGuard
// blocks a turn containing private-tagged media, it automatically reroutes that
// turn to a configured local non-Chinese OpenAI-compatible VLM endpoint
// (DAISUGI_LOCAL_VLM_URL, default model gemma-4-e4b-it) if configured, or
// returns the fail-closed MediaGuardError otherwise.
type PrivateFallbackModel struct {
	Primary   Model
	Guard     MediaGuard
	NewLocal  func(baseURL, model string) (Model, error)
	LastRoute string // "primary" or "local_fallback"
}

func (m *PrivateFallbackModel) Next(history []Message) (Message, error) {
	msg, err := m.Primary.Next(history)
	if err == nil {
		m.LastRoute = "primary"
		return msg, nil
	}
	var mgErr *MediaGuardError
	if !asMediaGuardError(err, &mgErr) || mgErr.Code != MediaGuardCodePrivateBlocked {
		return Message{}, err
	}
	baseURL, modelName, configured, ferr := m.Guard.ResolveLocalVLMFallback()
	if ferr != nil {
		return Message{}, ferr
	}
	if !configured {
		return Message{}, err
	}
	newLocal := m.NewLocal
	if newLocal == nil {
		newLocal = func(u, mod string) (Model, error) {
			lm, lerr := newOpenAIModelChecked("", false, u, mod, m.Guard.AllowRestrictedOrigin)
			if lerr != nil {
				return nil, lerr
			}
			lm.MediaGuard = &m.Guard
			return lm, nil
		}
	}
	localModel, lerr := newLocal(baseURL, modelName)
	if lerr != nil {
		return Message{}, lerr
	}
	m.LastRoute = "local_fallback"
	return localModel.Next(history)
}

func (m *PrivateFallbackModel) ModelName() string {
	if n, ok := m.Primary.(interface{ ModelName() string }); ok {
		return n.ModelName()
	}
	return ""
}

func (m *PrivateFallbackModel) HeldKey() string {
	if kh, ok := m.Primary.(interface{ HeldKey() string }); ok {
		return kh.HeldKey()
	}
	return ""
}

func asMediaGuardError(err error, target **MediaGuardError) bool {
	if err == nil {
		return false
	}
	if mg, ok := err.(*MediaGuardError); ok {
		*target = mg
		return true
	}
	return false
}
