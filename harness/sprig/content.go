package sprig

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// MediaHandlePrefix is the content-addressed URI scheme shared by Coppice,
// Willow, and Sprig.
const MediaHandlePrefix = "media://sha256:"

const maxSprigMediaBytes = 25 << 20 // 25 MiB cap matching Coppice

// ContentPart represents a single multimodal piece on a Message or tool Result.
type ContentPart struct {
	Type        string `json:"type"` // "text" | "image" | "audio" | "video" | "file"
	Text        string `json:"text,omitempty"`
	MediaHandle string `json:"media_handle,omitempty"`
	Path        string `json:"path,omitempty"`
	MIME        string `json:"mime,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	Alt         string `json:"alt,omitempty"`
}

// DefaultMediaDir returns <data_home>/media matching Coppice and openDaisugi's
// datahome rules (overridable with OPENDAISUGI_MEDIA_DIR for tests).
func DefaultMediaDir() string {
	if override := strings.TrimSpace(os.Getenv("OPENDAISUGI_MEDIA_DIR")); override != "" {
		return filepath.Clean(override)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(sprigDataHome(os.Getenv, home), "media")
}

func isStrictHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < 64; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// ParseMediaHandle extracts the lowercase 64-hex SHA-256 from a media://sha256:<hex> handle.
func ParseMediaHandle(handle string) (string, error) {
	trimmed := strings.TrimSpace(handle)
	if !strings.HasPrefix(trimmed, MediaHandlePrefix) {
		return "", fmt.Errorf("invalid media handle %q: expected prefix %s", handle, MediaHandlePrefix)
	}
	hexSum := strings.TrimPrefix(trimmed, MediaHandlePrefix)
	if !isStrictHex64(hexSum) {
		return "", fmt.Errorf("invalid media handle %q: sha256 must be 64 lowercase hex characters", handle)
	}
	return hexSum, nil
}

func sniffMediaType(data []byte, mimeHint string) (partType, mimeType, ext string, ok bool) {
	if len(data) < 4 {
		return "", "", "", false
	}
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return "image", "image/png", ".png", true
	}
	if data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return "image", "image/jpeg", ".jpg", true
	}
	if len(data) >= 6 && (bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a"))) {
		return "image", "image/gif", ".gif", true
	}
	if len(data) >= 12 && bytes.Equal(data[0:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return "image", "image/webp", ".webp", true
	}
	if len(data) >= 5 && bytes.Equal(data[:5], []byte("%PDF-")) {
		return "file", "application/pdf", ".pdf", true
	}
	if len(data) >= 12 && bytes.Equal(data[0:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WAVE")) {
		return "audio", "audio/wav", ".wav", true
	}
	if bytes.HasPrefix(data, []byte("ID3")) ||
		(data[0] == 0xff && (data[1] == 0xfb || data[1] == 0xf3 || data[1] == 0xf2 || data[1] == 0xfa)) {
		return "audio", "audio/mpeg", ".mp3", true
	}
	if bytes.Equal(data[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}) {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(mimeHint)), "audio/webm") {
			return "audio", "audio/webm", ".webm", true
		}
		return "video", "video/webm", ".webm", true
	}
	if len(data) >= 12 && bytes.Equal(data[4:8], []byte("ftyp")) {
		return "video", "video/mp4", ".mp4", true
	}
	return "", "", "", false
}

func partTypeFromMIME(mimeType string) string {
	low := strings.ToLower(strings.TrimSpace(mimeType))
	switch {
	case strings.HasPrefix(low, "image/"):
		return "image"
	case strings.HasPrefix(low, "audio/"):
		return "audio"
	case strings.HasPrefix(low, "video/"):
		return "video"
	default:
		return "file"
	}
}

func sanitizeImageBytes(raw []byte, mimeType string) ([]byte, int, int, error) {
	switch mimeType {
	case "image/png", "image/jpeg", "image/gif":
		img, _, err := image.Decode(bytes.NewReader(raw))
		if err != nil {
			return nil, 0, 0, fmt.Errorf("invalid %s image: %w", mimeType, err)
		}
		b := img.Bounds()
		var out bytes.Buffer
		switch mimeType {
		case "image/png":
			err = png.Encode(&out, img)
		case "image/jpeg":
			err = jpeg.Encode(&out, img, &jpeg.Options{Quality: 90})
		case "image/gif":
			err = gif.Encode(&out, img, nil)
		}
		if err != nil {
			return nil, 0, 0, err
		}
		return out.Bytes(), b.Dx(), b.Dy(), nil
	case "image/webp":
		return stripWebPExif(raw)
	default:
		return raw, 0, 0, nil
	}
}

func stripWebPExif(raw []byte) ([]byte, int, int, error) {
	if len(raw) < 20 || !bytes.Equal(raw[0:4], []byte("RIFF")) || !bytes.Equal(raw[8:12], []byte("WEBP")) {
		return nil, 0, 0, errors.New("invalid webp container")
	}
	var body bytes.Buffer
	body.WriteString("WEBP")
	width, height := 0, 0
	found := false
	pos := 12
	for pos+8 <= len(raw) {
		fourcc := string(raw[pos : pos+4])
		size := int(binary.LittleEndian.Uint32(raw[pos+4 : pos+8]))
		if size < 0 || pos+8+size > len(raw) {
			return nil, 0, 0, errors.New("truncated webp chunk")
		}
		payload := raw[pos+8 : pos+8+size]
		pos += 8 + size + (size & 1)
		switch fourcc {
		case "EXIF", "XMP ":
			continue
		case "VP8X":
			if len(payload) < 10 {
				return nil, 0, 0, errors.New("invalid VP8X chunk")
			}
			cp := append([]byte(nil), payload...)
			cp[0] &^= 0x0c
			width = (int(cp[4]) | int(cp[5])<<8 | int(cp[6])<<16) + 1
			height = (int(cp[7]) | int(cp[8])<<8 | int(cp[9])<<16) + 1
			writeWebPChunk(&body, fourcc, cp)
		case "VP8 ":
			found = true
			if width == 0 && len(payload) >= 10 && payload[3] == 0x9d && payload[4] == 0x01 && payload[5] == 0x2a {
				width = int(binary.LittleEndian.Uint16(payload[6:8])) & 0x3fff
				height = int(binary.LittleEndian.Uint16(payload[8:10])) & 0x3fff
			}
			writeWebPChunk(&body, fourcc, payload)
		case "VP8L":
			found = true
			if width == 0 && len(payload) >= 5 && payload[0] == 0x2f {
				bits := binary.LittleEndian.Uint32(payload[1:5])
				width = int(bits&0x3fff) + 1
				height = int((bits>>14)&0x3fff) + 1
			}
			writeWebPChunk(&body, fourcc, payload)
		default:
			if fourcc == "ANMF" {
				found = true
			}
			writeWebPChunk(&body, fourcc, payload)
		}
	}
	if !found {
		return nil, 0, 0, errors.New("webp missing image bitstream")
	}
	out := make([]byte, 8+body.Len())
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(body.Len()))
	copy(out[8:], body.Bytes())
	return out, width, height, nil
}

func writeWebPChunk(dst *bytes.Buffer, fourcc string, payload []byte) {
	dst.WriteString(fourcc)
	var sz [4]byte
	binary.LittleEndian.PutUint32(sz[:], uint32(len(payload)))
	dst.Write(sz[:])
	dst.Write(payload)
	if len(payload)&1 == 1 {
		dst.WriteByte(0)
	}
}

func writeMediaAtomic(dst string, data []byte) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".sprig-media-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	ok = true
	return nil
}

// StoreMediaBytes validates magic bytes, strips image EXIF metadata, writes the
// content-addressed blob under mediaDir/<sha256[:2]>/<sha256>.<ext>, and returns
// a clean ContentPart referencing media://sha256:<hex>.
func StoreMediaBytes(mediaDir string, data []byte, mimeHint, alt string) (ContentPart, error) {
	if len(data) == 0 {
		return ContentPart{}, errors.New("media payload is empty")
	}
	if len(data) > maxSprigMediaBytes {
		return ContentPart{}, fmt.Errorf("media payload exceeds %d byte limit", maxSprigMediaBytes)
	}
	partType, mimeType, ext, ok := sniffMediaType(data, mimeHint)
	if !ok {
		return ContentPart{}, fmt.Errorf("unsupported media payload (hint %q)", mimeHint)
	}
	stored := data
	width, height := 0, 0
	exifStripped := false
	if partType == "image" {
		clean, w, h, err := sanitizeImageBytes(data, mimeType)
		if err != nil {
			return ContentPart{}, err
		}
		stored = clean
		width, height = w, h
		exifStripped = true
	}
	sum := sha256.Sum256(stored)
	hexSum := hex.EncodeToString(sum[:])
	if mediaDir == "" {
		mediaDir = DefaultMediaDir()
	}
	shardDir := filepath.Join(mediaDir, hexSum[:2])
	blobPath := filepath.Join(shardDir, hexSum+ext)
	if _, err := os.Stat(blobPath); os.IsNotExist(err) {
		if err := writeMediaAtomic(blobPath, stored); err != nil {
			return ContentPart{}, err
		}
	}
	handle := MediaHandlePrefix + hexSum
	metaPath := filepath.Join(shardDir, hexSum+".meta.json")
	if _, err := os.Stat(metaPath); os.IsNotExist(err) {
		meta := map[string]any{
			"handle":        handle,
			"media_uri":     handle,
			"sha256":        hexSum,
			"mime":          mimeType,
			"ext":           ext,
			"bytes":         len(stored),
			"width":         width,
			"height":        height,
			"thumb_url":     "/api/media/" + hexSum + "?thumb=1",
			"url":           "/api/media/" + hexSum,
			"exif_stripped": exifStripped,
			"name":          alt,
			"created_at":    time.Now().UTC().Format(time.RFC3339),
		}
		if rawMeta, err := json.MarshalIndent(meta, "", "  "); err == nil {
			_ = writeMediaAtomic(metaPath, append(rawMeta, '\n'))
		}
	}
	return ContentPart{
		Type:        partType,
		MediaHandle: handle,
		Path:        blobPath,
		MIME:        mimeType,
		SHA256:      hexSum,
		Alt:         alt,
	}, nil
}

// ResolveAttachment resolves either a media://sha256:<hex> handle from mediaDir
// or a local file path (which is validated, EXIF-stripped for images, and stored
// into mediaDir) into a ContentPart.
func ResolveAttachment(mediaDir, spec string) (ContentPart, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return ContentPart{}, errors.New("attachment spec is empty")
	}
	if mediaDir == "" {
		mediaDir = DefaultMediaDir()
	}
	if strings.HasPrefix(trimmed, MediaHandlePrefix) {
		hexSum, err := ParseMediaHandle(trimmed)
		if err != nil {
			return ContentPart{}, err
		}
		return loadStoredMediaPart(mediaDir, hexSum)
	}
	info, err := os.Stat(trimmed)
	if err != nil {
		return ContentPart{}, fmt.Errorf("cannot stat attachment %q: %w", trimmed, err)
	}
	if info.IsDir() {
		return ContentPart{}, fmt.Errorf("attachment %q is a directory", trimmed)
	}
	if info.Size() > maxSprigMediaBytes {
		return ContentPart{}, fmt.Errorf("attachment %q exceeds 25 MiB limit", trimmed)
	}
	data, err := os.ReadFile(trimmed)
	if err != nil {
		return ContentPart{}, fmt.Errorf("cannot read attachment %q: %w", trimmed, err)
	}
	return StoreMediaBytes(mediaDir, data, "", filepath.Base(trimmed))
}

func loadStoredMediaPart(mediaDir, hexSum string) (ContentPart, error) {
	shardDir := filepath.Join(mediaDir, hexSum[:2])
	metaPath := filepath.Join(shardDir, hexSum+".meta.json")
	if rawMeta, err := os.ReadFile(metaPath); err == nil {
		var meta struct {
			MIME string `json:"mime"`
			Ext  string `json:"ext"`
			Name string `json:"name"`
		}
		if json.Unmarshal(rawMeta, &meta) == nil && meta.Ext != "" {
			blobPath := filepath.Join(shardDir, hexSum+meta.Ext)
			if st, serr := os.Stat(blobPath); serr == nil && !st.IsDir() {
				return ContentPart{
					Type:        partTypeFromMIME(meta.MIME),
					MediaHandle: MediaHandlePrefix + hexSum,
					Path:        blobPath,
					MIME:        meta.MIME,
					SHA256:      hexSum,
					Alt:         meta.Name,
				}, nil
			}
		}
	}
	for _, pair := range []struct {
		ext      string
		mime     string
		partType string
	}{
		{".png", "image/png", "image"},
		{".jpg", "image/jpeg", "image"},
		{".webp", "image/webp", "image"},
		{".gif", "image/gif", "image"},
		{".pdf", "application/pdf", "file"},
		{".wav", "audio/wav", "audio"},
		{".mp3", "audio/mpeg", "audio"},
		{".webm", "video/webm", "video"},
		{".mp4", "video/mp4", "video"},
	} {
		blobPath := filepath.Join(shardDir, hexSum+pair.ext)
		if st, err := os.Stat(blobPath); err == nil && !st.IsDir() {
			return ContentPart{
				Type:        pair.partType,
				MediaHandle: MediaHandlePrefix + hexSum,
				Path:        blobPath,
				MIME:        pair.mime,
				SHA256:      hexSum,
			}, nil
		}
	}
	return ContentPart{}, fmt.Errorf("media blob %s%s not found in %s", MediaHandlePrefix, hexSum, mediaDir)
}

// LoadPartImageBase64 loads the bytes and MIME type of an image ContentPart and
// encodes them as standard base64 for Anthropic or OpenAI vision wires.
func LoadPartImageBase64(part ContentPart, mediaDir string) (mimeType, b64 string, err error) {
	if part.Type != "image" {
		return "", "", fmt.Errorf("content part type %q is not an image", part.Type)
	}
	blobPath := strings.TrimSpace(part.Path)
	mimeType = strings.TrimSpace(part.MIME)
	if blobPath == "" && part.MediaHandle != "" {
		resolved, rerr := ResolveAttachment(mediaDir, part.MediaHandle)
		if rerr != nil {
			return "", "", rerr
		}
		blobPath = resolved.Path
		if mimeType == "" {
			mimeType = resolved.MIME
		}
	}
	if blobPath == "" && isStrictHex64(part.SHA256) {
		resolved, rerr := loadStoredMediaPart(mediaDir, part.SHA256)
		if rerr != nil {
			return "", "", rerr
		}
		blobPath = resolved.Path
		if mimeType == "" {
			mimeType = resolved.MIME
		}
	}
	if blobPath == "" {
		return "", "", errors.New("image content part has no resolvable path or media_handle")
	}
	data, err := os.ReadFile(blobPath)
	if err != nil {
		return "", "", err
	}
	if mimeType == "" {
		_, detected, _, ok := sniffMediaType(data, "")
		if !ok {
			return "", "", errors.New("could not determine image MIME type")
		}
		mimeType = detected
	}
	return mimeType, base64.StdEncoding.EncodeToString(data), nil
}

// formatAttachmentHandles returns compact media://sha256:... citations for logs
// and session trees so base64 payloads never enter text logs.
func formatAttachmentHandles(parts []ContentPart) string {
	var handles []string
	for _, p := range parts {
		if p.MediaHandle != "" {
			handles = append(handles, fmt.Sprintf("[%s: %s]", p.Type, p.MediaHandle))
		} else if p.Path != "" {
			handles = append(handles, fmt.Sprintf("[%s: %s]", p.Type, filepath.Base(p.Path)))
		}
	}
	return strings.Join(handles, " ")
}
