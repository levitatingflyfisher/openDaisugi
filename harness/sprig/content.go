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
	Bytes       int64  `json:"bytes,omitempty"`
	Width       int    `json:"width,omitempty"`
	Height      int    `json:"height,omitempty"`
	DurationMS  int64  `json:"duration_ms,omitempty"`
	Sensitivity string `json:"sensitivity,omitempty"` // "normal" | "private"
	FoldedText  string `json:"folded_text,omitempty"`
}

// MediaMeta mirrors the sidecar <sha256>.meta.json file written by Coppice and Sprig.
type MediaMeta struct {
	Handle       string `json:"handle"`
	MediaURI     string `json:"media_uri"`
	SHA256       string `json:"sha256"`
	MIME         string `json:"mime"`
	Ext          string `json:"ext"`
	Bytes        int64  `json:"bytes"`
	Width        int    `json:"width,omitempty"`
	Height       int    `json:"height,omitempty"`
	DurationMS   int64  `json:"duration_ms,omitempty"`
	ThumbExt     string `json:"thumb_ext,omitempty"`
	ThumbMIME    string `json:"thumb_mime,omitempty"`
	ThumbURL     string `json:"thumb_url,omitempty"`
	URL          string `json:"url,omitempty"`
	ExifStripped bool   `json:"exif_stripped"`
	Name         string `json:"name,omitempty"`
	Sensitivity  string `json:"sensitivity,omitempty"`
	CreatedAt    string `json:"created_at,omitempty"`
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
	if len(data) >= 4 && bytes.Equal(data[:4], []byte("OggS")) {
		return "audio", "audio/ogg", ".ogg", true
	}
	if bytes.HasPrefix(data, []byte("ID3")) ||
		(data[0] == 0xff && (data[1] == 0xfb || data[1] == 0xf3 || data[1] == 0xf2 || data[1] == 0xfa)) {
		if strings.EqualFold(strings.TrimSpace(mimeHint), "audio/mp3") {
			return "audio", "audio/mp3", ".mp3", true
		}
		return "audio", "audio/mpeg", ".mp3", true
	}
	if bytes.Equal(data[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}) {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(mimeHint)), "audio/webm") {
			return "audio", "audio/webm", ".webm", true
		}
		return "video", "video/webm", ".webm", true
	}
	if len(data) >= 12 && bytes.Equal(data[4:8], []byte("ftyp")) {
		brand := string(data[8:12])
		lowHint := strings.ToLower(strings.TrimSpace(mimeHint))
		if brand == "M4A " || brand == "M4B " || lowHint == "audio/m4a" || lowHint == "audio/mp4" || lowHint == "audio/x-m4a" {
			return "audio", "audio/m4a", ".m4a", true
		}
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
	sensitivity := "normal"
	if _, err := os.Stat(metaPath); os.IsNotExist(err) {
		meta := MediaMeta{
			Handle:       handle,
			MediaURI:     handle,
			SHA256:       hexSum,
			MIME:         mimeType,
			Ext:          ext,
			Bytes:        int64(len(stored)),
			Width:        width,
			Height:       height,
			ThumbURL:     "/api/media/" + hexSum + "?thumb=1",
			URL:          "/api/media/" + hexSum,
			ExifStripped: exifStripped,
			Name:         alt,
			Sensitivity:  sensitivity,
			CreatedAt:    time.Now().UTC().Format(time.RFC3339),
		}
		if rawMeta, err := json.MarshalIndent(meta, "", "  "); err == nil {
			_ = writeMediaAtomic(metaPath, append(rawMeta, '\n'))
		}
	} else if existing, rerr := ReadMediaMeta(mediaDir, hexSum); rerr == nil {
		if existing.Sensitivity != "" {
			sensitivity = existing.Sensitivity
		}
		if width == 0 {
			width = existing.Width
		}
		if height == 0 {
			height = existing.Height
		}
	}
	return ContentPart{
		Type:        partType,
		MediaHandle: handle,
		Path:        blobPath,
		MIME:        mimeType,
		SHA256:      hexSum,
		Alt:         alt,
		Bytes:       int64(len(stored)),
		Width:       width,
		Height:      height,
		Sensitivity: sensitivity,
	}, nil
}

// ReadMediaMeta reads the sidecar <sha256>.meta.json file for a stored media blob.
func ReadMediaMeta(mediaDir, hexSum string) (MediaMeta, error) {
	if !isStrictHex64(hexSum) {
		return MediaMeta{}, fmt.Errorf("invalid media sha256 %q", hexSum)
	}
	if mediaDir == "" {
		mediaDir = DefaultMediaDir()
	}
	metaPath := filepath.Join(mediaDir, hexSum[:2], hexSum+".meta.json")
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		return MediaMeta{}, err
	}
	var meta MediaMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return MediaMeta{}, err
	}
	return meta, nil
}

// WriteMediaMeta atomically writes the sidecar <sha256>.meta.json file.
func WriteMediaMeta(mediaDir string, meta MediaMeta) error {
	if !isStrictHex64(meta.SHA256) {
		return fmt.Errorf("invalid media sha256 %q", meta.SHA256)
	}
	if mediaDir == "" {
		mediaDir = DefaultMediaDir()
	}
	metaPath := filepath.Join(mediaDir, meta.SHA256[:2], meta.SHA256+".meta.json")
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return writeMediaAtomic(metaPath, append(raw, '\n'))
}

// SetMediaSensitivity updates sensitivity ("normal" or "private") in a blob's sidecar metadata.
func SetMediaSensitivity(mediaDir, hexSum, sensitivity string) error {
	s := strings.ToLower(strings.TrimSpace(sensitivity))
	if s != "private" {
		s = "normal"
	}
	meta, err := ReadMediaMeta(mediaDir, hexSum)
	if err != nil {
		return err
	}
	meta.Sensitivity = s
	return WriteMediaMeta(mediaDir, meta)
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
	hint := mimeHintFromFilename(trimmed)
	return StoreMediaBytes(mediaDir, data, hint, filepath.Base(trimmed))
}

func mimeHintFromFilename(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".m4a":
		return "audio/m4a"
	case ".ogg", ".oga":
		return "audio/ogg"
	case ".mp3":
		return "audio/mpeg"
	case ".wav":
		return "audio/wav"
	case ".webp":
		return "image/webp"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	default:
		return ""
	}
}

// ResolveBase64Attachment decodes an inline base64 attachment specification
// in either "<mime>:<base64>" or "data:<mime>;base64,<base64>" form, verifies
// magic bytes (and strips EXIF for images), stores it content-addressed under
// mediaDir, and returns a clean ContentPart.
func ResolveBase64Attachment(mediaDir, spec string) (ContentPart, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return ContentPart{}, errors.New("base64 attachment spec is empty")
	}
	var mimeType, b64Payload string
	if strings.HasPrefix(strings.ToLower(trimmed), "data:") {
		rest := trimmed[len("data:"):]
		meta, payload, ok := strings.Cut(rest, ",")
		if !ok {
			return ContentPart{}, errors.New("invalid data URI attachment: expected data:<mime>;base64,<data>")
		}
		if !strings.Contains(strings.ToLower(meta), ";base64") {
			return ContentPart{}, errors.New("data URI attachment must be base64-encoded")
		}
		mimeType = strings.TrimSpace(strings.SplitN(meta, ";", 2)[0])
		b64Payload = payload
	} else {
		var ok bool
		mimeType, b64Payload, ok = strings.Cut(trimmed, ":")
		if !ok {
			return ContentPart{}, errors.New("invalid --attach-b64 format: expected <mime>:<base64>")
		}
	}
	mimeType = strings.ToLower(strings.TrimSpace(mimeType))
	if mimeType == "image/jpg" {
		mimeType = "image/jpeg"
	}
	if mimeType == "audio/x-m4a" {
		mimeType = "audio/m4a"
	}
	if mimeType == "" || !strings.Contains(mimeType, "/") {
		return ContentPart{}, fmt.Errorf("invalid --attach-b64 mime type %q", mimeType)
	}
	cleanB64 := strings.Join(strings.Fields(b64Payload), "")
	if cleanB64 == "" {
		return ContentPart{}, errors.New("--attach-b64 payload is empty")
	}
	raw, err := base64.StdEncoding.DecodeString(cleanB64)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(cleanB64)
		if err != nil {
			return ContentPart{}, fmt.Errorf("invalid base64 in --attach-b64: %w", err)
		}
	}
	if len(raw) == 0 {
		return ContentPart{}, errors.New("--attach-b64 decoded to zero bytes")
	}
	if mediaDir == "" {
		mediaDir = DefaultMediaDir()
	}
	ext := "bin"
	if _, sub, ok := strings.Cut(mimeType, "/"); ok && sub != "" {
		ext = sub
	}
	return StoreMediaBytes(mediaDir, raw, mimeType, "inline."+ext)
}

func loadStoredMediaPart(mediaDir, hexSum string) (ContentPart, error) {
	shardDir := filepath.Join(mediaDir, hexSum[:2])
	if meta, err := ReadMediaMeta(mediaDir, hexSum); err == nil && meta.Ext != "" {
		blobPath := filepath.Join(shardDir, hexSum+meta.Ext)
		if st, serr := os.Stat(blobPath); serr == nil && !st.IsDir() {
			sz := meta.Bytes
			if sz == 0 {
				sz = st.Size()
			}
			return ContentPart{
				Type:        partTypeFromMIME(meta.MIME),
				MediaHandle: MediaHandlePrefix + hexSum,
				Path:        blobPath,
				MIME:        meta.MIME,
				SHA256:      hexSum,
				Alt:         meta.Name,
				Bytes:       sz,
				Width:       meta.Width,
				Height:      meta.Height,
				DurationMS:  meta.DurationMS,
				Sensitivity: meta.Sensitivity,
			}, nil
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
		{".ogg", "audio/ogg", "audio"},
		{".mp3", "audio/mpeg", "audio"},
		{".m4a", "audio/m4a", "audio"},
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
				Bytes:       st.Size(),
			}, nil
		}
	}
	return ContentPart{}, fmt.Errorf("media blob %s%s not found in %s", MediaHandlePrefix, hexSum, mediaDir)
}

// LoadPartBytes loads raw bytes, MIME type, and resolved path for any media ContentPart.
func LoadPartBytes(part ContentPart, mediaDir string) (mimeType string, data []byte, blobPath string, err error) {
	if mediaDir == "" {
		mediaDir = DefaultMediaDir()
	}
	blobPath = strings.TrimSpace(part.Path)
	mimeType = strings.TrimSpace(part.MIME)
	if blobPath == "" && part.MediaHandle != "" {
		resolved, rerr := ResolveAttachment(mediaDir, part.MediaHandle)
		if rerr != nil {
			return "", nil, "", rerr
		}
		blobPath = resolved.Path
		if mimeType == "" {
			mimeType = resolved.MIME
		}
	}
	if blobPath == "" && isStrictHex64(part.SHA256) {
		resolved, rerr := loadStoredMediaPart(mediaDir, part.SHA256)
		if rerr != nil {
			return "", nil, "", rerr
		}
		blobPath = resolved.Path
		if mimeType == "" {
			mimeType = resolved.MIME
		}
	}
	if blobPath == "" {
		return "", nil, "", fmt.Errorf("%s content part has no resolvable path or media_handle", part.Type)
	}
	data, err = os.ReadFile(blobPath)
	if err != nil {
		return "", nil, "", err
	}
	if mimeType == "" {
		_, detected, _, ok := sniffMediaType(data, "")
		if !ok {
			return "", nil, "", errors.New("could not determine media MIME type")
		}
		mimeType = detected
	}
	return mimeType, data, blobPath, nil
}

// LoadPartBase64 loads any media ContentPart and encodes its bytes as standard base64.
func LoadPartBase64(part ContentPart, mediaDir string) (mimeType, b64 string, err error) {
	mt, data, _, err := LoadPartBytes(part, mediaDir)
	if err != nil {
		return "", "", err
	}
	return mt, base64.StdEncoding.EncodeToString(data), nil
}

// LoadPartImageBase64 loads the bytes and MIME type of an image ContentPart and
// encodes them as standard base64 for Anthropic, OpenAI, or Gemini vision wires.
func LoadPartImageBase64(part ContentPart, mediaDir string) (mimeType, b64 string, err error) {
	if part.Type != "image" {
		return "", "", fmt.Errorf("content part type %q is not an image", part.Type)
	}
	return LoadPartBase64(part, mediaDir)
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
