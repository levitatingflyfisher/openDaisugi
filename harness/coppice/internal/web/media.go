package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/opendaisugi/coppice/internal/datahome"
)

const (
	maxMediaUploadBytes = 25 << 20 // 25 MiB hard upload cap
	mediaThumbMaxEdge   = 160
)

// MediaRecord is the persisted sidecar metadata stored next to a media blob.
type MediaRecord struct {
	Handle       string `json:"handle"`
	MediaURI     string `json:"media_uri"`
	SHA256       string `json:"sha256"`
	MIME         string `json:"mime"`
	Ext          string `json:"ext"`
	Bytes        int64  `json:"bytes"`
	Width        int    `json:"width,omitempty"`
	Height       int    `json:"height,omitempty"`
	ThumbExt     string `json:"thumb_ext,omitempty"`
	ThumbMIME    string `json:"thumb_mime,omitempty"`
	ThumbURL     string `json:"thumb_url"`
	URL          string `json:"url"`
	ExifStripped bool   `json:"exif_stripped"`
	Name         string `json:"name,omitempty"`
	Sensitivity  string `json:"sensitivity,omitempty"`
	CreatedAt    string `json:"created_at"`
}

func (s *Server) mediaRootDir() string {
	if d := strings.TrimSpace(s.opts.MediaDir); d != "" {
		return filepath.Clean(d)
	}
	if d := strings.TrimSpace(daisugiDataDir()); d != "" {
		home, _ := os.UserHomeDir()
		if expanded := expandUserPath(d, home); expanded != "" {
			return filepath.Join(expanded, "media")
		}
	}
	return filepath.Join(datahome.Default(), "media")
}

func (s *Server) mediaRoutes() {
	s.mux.HandleFunc("POST /api/media", s.operator(s.handleMediaUpload))
	s.mux.HandleFunc("GET /api/media/{sha256}", s.operator(s.handleMediaGet))
	s.mux.HandleFunc("PATCH /api/media/{sha256}", s.operator(s.handleMediaPatch))
	s.mux.HandleFunc("/api/media/", s.guard(s.handleMediaMalformed))
}

func isStrictSHA256Hex(s string) bool {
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

func hasRawMediaTraversal(r *http.Request) bool {
	raw := strings.ToLower(r.URL.EscapedPath())
	return strings.Contains(raw, "%2f") || strings.Contains(raw, "%5c") || strings.Contains(raw, "..")
}

func (s *Server) handleMediaMalformed(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if hasRawMediaTraversal(r) {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"code":  "invalid_media_id",
			"error": "invalid media sha256: path traversal is not allowed",
		})
		return
	}
	writeJSON(w, http.StatusBadRequest, map[string]any{
		"ok":    false,
		"code":  "invalid_media_id",
		"error": "invalid media path: expected /api/media/<64-hex-sha256>",
	})
}

// sniffAllowedMediaMIME performs strict magic-byte verification independent of
// client-declared Content-Type or filename extension. SVG, HTML, JS, and unknown
// payloads are rejected fail-closed.
func sniffAllowedMediaMIME(data []byte, declaredCT string) (mimeType, ext string, isImage bool, ok bool) {
	if len(data) < 4 {
		return "", "", false, false
	}
	// PNG: 89 50 4E 47 0D 0A 1A 0A
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return "image/png", ".png", true, true
	}
	// JPEG: FF D8 FF
	if data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return "image/jpeg", ".jpg", true, true
	}
	// GIF: GIF87a or GIF89a
	if len(data) >= 6 && (bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a"))) {
		return "image/gif", ".gif", true, true
	}
	// WebP: RIFF....WEBP
	if len(data) >= 12 && bytes.Equal(data[0:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return "image/webp", ".webp", true, true
	}
	// PDF: %PDF-
	if len(data) >= 5 && bytes.Equal(data[:5], []byte("%PDF-")) {
		return "application/pdf", ".pdf", false, true
	}
	// WAV: RIFF....WAVE
	if len(data) >= 12 && bytes.Equal(data[0:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WAVE")) {
		return "audio/wav", ".wav", false, true
	}
	// MP3: ID3 tag or MPEG frame sync (FF FB / FF F3 / FF F2 / FF FA)
	if bytes.HasPrefix(data, []byte("ID3")) ||
		(data[0] == 0xff && (data[1] == 0xfb || data[1] == 0xf3 || data[1] == 0xf2 || data[1] == 0xfa)) {
		return "audio/mpeg", ".mp3", false, true
	}
	// WebM: EBML header 1A 45 DF A3
	if bytes.Equal(data[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}) {
		mt := "video/webm"
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(declaredCT)), "audio/webm") {
			mt = "audio/webm"
		}
		return mt, ".webm", false, true
	}
	// MP4: ISO BMFF 'ftyp' box at bytes 4..8
	if len(data) >= 12 && bytes.Equal(data[4:8], []byte("ftyp")) {
		return "video/mp4", ".mp4", false, true
	}
	return "", "", false, false
}

// sanitizeImage decodes and re-encodes raster images (PNG, JPEG, GIF) via Go's
// standard image codecs so all EXIF, GPS, ICC, and text metadata chunks are
// guaranteed stripped. For WebP, it strips RIFF EXIF and XMP chunks directly in
// pure Go and parses exact dimensions.
func sanitizeImage(raw []byte, mimeType string) (clean []byte, width, height int, thumbBytes []byte, thumbExt, thumbMIME string, err error) {
	switch mimeType {
	case "image/png", "image/jpeg", "image/gif":
		img, _, decErr := image.Decode(bytes.NewReader(raw))
		if decErr != nil {
			return nil, 0, 0, nil, "", "", fmt.Errorf("invalid %s image payload: %w", mimeType, decErr)
		}
		bounds := img.Bounds()
		width, height = bounds.Dx(), bounds.Dy()
		if width <= 0 || height <= 0 {
			return nil, 0, 0, nil, "", "", errors.New("image has zero dimensions")
		}
		var out bytes.Buffer
		switch mimeType {
		case "image/png":
			if err := png.Encode(&out, img); err != nil {
				return nil, 0, 0, nil, "", "", err
			}
		case "image/jpeg":
			if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 90}); err != nil {
				return nil, 0, 0, nil, "", "", err
			}
		case "image/gif":
			if err := gif.Encode(&out, img, nil); err != nil {
				return nil, 0, 0, nil, "", "", err
			}
		}
		thumbImg := resizeImageMaxEdge(img, mediaThumbMaxEdge)
		var tb bytes.Buffer
		if mimeType == "image/jpeg" {
			if err := jpeg.Encode(&tb, thumbImg, &jpeg.Options{Quality: 82}); err == nil {
				thumbBytes = tb.Bytes()
				thumbExt = ".thumb.jpg"
				thumbMIME = "image/jpeg"
			}
		} else {
			if err := png.Encode(&tb, thumbImg); err == nil {
				thumbBytes = tb.Bytes()
				thumbExt = ".thumb.png"
				thumbMIME = "image/png"
			}
		}
		return out.Bytes(), width, height, thumbBytes, thumbExt, thumbMIME, nil

	case "image/webp":
		stripped, w, h, werr := stripWebPMetadata(raw)
		if werr != nil {
			return nil, 0, 0, nil, "", "", werr
		}
		return stripped, w, h, nil, "", "", nil
	default:
		return nil, 0, 0, nil, "", "", fmt.Errorf("unsupported image mime %q", mimeType)
	}
}

// resizeImageMaxEdge produces a deterministic bilinear downscale capped at
// maxEdge pixels on the longest side. Images already <= maxEdge keep their size.
func resizeImageMaxEdge(src image.Image, maxEdge int) image.Image {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return src
	}
	dw, dh := sw, sh
	if sw > maxEdge || sh > maxEdge {
		if sw >= sh {
			dw = maxEdge
			dh = max(1, (sh*maxEdge+sw/2)/sw)
		} else {
			dh = maxEdge
			dw = max(1, (sw*maxEdge+sh/2)/sh)
		}
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	if dw == sw && dh == sh {
		for y := 0; y < dh; y++ {
			for x := 0; x < dw; x++ {
				dst.Set(x, y, src.At(b.Min.X+x, b.Min.Y+y))
			}
		}
		return dst
	}
	for y := 0; y < dh; y++ {
		sy := float64(y) * float64(sh-1) / float64(max(1, dh-1))
		y0 := int(sy)
		y1 := min(y0+1, sh-1)
		fy := sy - float64(y0)
		for x := 0; x < dw; x++ {
			sx := float64(x) * float64(sw-1) / float64(max(1, dw-1))
			x0 := int(sx)
			x1 := min(x0+1, sw-1)
			fx := sx - float64(x0)

			c00 := color.RGBAModel.Convert(src.At(b.Min.X+x0, b.Min.Y+y0)).(color.RGBA)
			c10 := color.RGBAModel.Convert(src.At(b.Min.X+x1, b.Min.Y+y0)).(color.RGBA)
			c01 := color.RGBAModel.Convert(src.At(b.Min.X+x0, b.Min.Y+y1)).(color.RGBA)
			c11 := color.RGBAModel.Convert(src.At(b.Min.X+x1, b.Min.Y+y1)).(color.RGBA)

			blend := func(a, b2, c, d uint8) uint8 {
				top := float64(a)*(1-fx) + float64(b2)*fx
				bot := float64(c)*(1-fx) + float64(d)*fx
				v := top*(1-fy) + bot*fy + 0.5
				if v < 0 {
					return 0
				}
				if v > 255 {
					return 255
				}
				return uint8(v)
			}
			dst.SetRGBA(x, y, color.RGBA{
				R: blend(c00.R, c10.R, c01.R, c11.R),
				G: blend(c00.G, c10.G, c01.G, c11.G),
				B: blend(c00.B, c10.B, c01.B, c11.B),
				A: blend(c00.A, c10.A, c01.A, c11.A),
			})
		}
	}
	return dst
}

// stripWebPMetadata validates a RIFF WebP container, parses its canvas width
// and height, and drops any EXIF or XMP metadata chunks while updating VP8X
// feature flags and RIFF size cleanly.
func stripWebPMetadata(raw []byte) ([]byte, int, int, error) {
	if len(raw) < 20 || !bytes.Equal(raw[0:4], []byte("RIFF")) || !bytes.Equal(raw[8:12], []byte("WEBP")) {
		return nil, 0, 0, errors.New("invalid webp container header")
	}
	var body bytes.Buffer
	body.WriteString("WEBP")
	width, height := 0, 0
	foundImageChunk := false

	pos := 12
	for pos+8 <= len(raw) {
		fourcc := string(raw[pos : pos+4])
		size := int(binary.LittleEndian.Uint32(raw[pos+4 : pos+8]))
		if size < 0 || pos+8+size > len(raw) {
			return nil, 0, 0, errors.New("truncated webp chunk")
		}
		payload := raw[pos+8 : pos+8+size]
		padded := size + (size & 1)
		pos += 8 + padded

		switch fourcc {
		case "EXIF", "XMP ":
			// Strip EXIF and XMP metadata chunks completely.
			continue
		case "VP8X":
			if len(payload) < 10 {
				return nil, 0, 0, errors.New("invalid VP8X chunk")
			}
			cp := append([]byte(nil), payload...)
			// Clear EXIF (bit 3 = 0x08) and XMP (bit 2 = 0x04) flags.
			cp[0] &^= 0x0c
			wMinus1 := int(cp[4]) | int(cp[5])<<8 | int(cp[6])<<16
			hMinus1 := int(cp[7]) | int(cp[8])<<8 | int(cp[9])<<16
			width, height = wMinus1+1, hMinus1+1
			writeRIFFChunk(&body, fourcc, cp)
		case "VP8 ":
			foundImageChunk = true
			if width == 0 && len(payload) >= 10 && payload[3] == 0x9d && payload[4] == 0x01 && payload[5] == 0x2a {
				width = int(binary.LittleEndian.Uint16(payload[6:8])) & 0x3fff
				height = int(binary.LittleEndian.Uint16(payload[8:10])) & 0x3fff
			}
			writeRIFFChunk(&body, fourcc, payload)
		case "VP8L":
			foundImageChunk = true
			if width == 0 && len(payload) >= 5 && payload[0] == 0x2f {
				bits := binary.LittleEndian.Uint32(payload[1:5])
				width = int(bits&0x3fff) + 1
				height = int((bits>>14)&0x3fff) + 1
			}
			writeRIFFChunk(&body, fourcc, payload)
		default:
			if fourcc == "ANMF" {
				foundImageChunk = true
			}
			writeRIFFChunk(&body, fourcc, payload)
		}
	}
	if !foundImageChunk {
		return nil, 0, 0, errors.New("webp container missing image bitstream chunk")
	}
	out := make([]byte, 8+body.Len())
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(body.Len()))
	copy(out[8:], body.Bytes())
	return out, width, height, nil
}

func writeRIFFChunk(dst *bytes.Buffer, fourcc string, payload []byte) {
	dst.WriteString(fourcc)
	var sz [4]byte
	binary.LittleEndian.PutUint32(sz[:], uint32(len(payload)))
	dst.Write(sz[:])
	dst.Write(payload)
	if len(payload)&1 == 1 {
		dst.WriteByte(0)
	}
}

func writeFileAtomic(dst string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".media-*")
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
	if err := tmp.Chmod(perm); err != nil {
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

func (s *Server) handleMediaUpload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.ContentLength > maxMediaUploadBytes+64*1024 {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
			"ok":    false,
			"code":  "payload_too_large",
			"error": "media upload exceeds 25 MiB limit",
		})
		return
	}

	rawCT := strings.TrimSpace(r.Header.Get("Content-Type"))
	mediaType, _, _ := mime.ParseMediaType(rawCT)
	var raw []byte
	var declaredCT string
	fileName := strings.TrimSpace(r.Header.Get("X-Media-Name"))

	if strings.EqualFold(mediaType, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxMediaUploadBytes+256*1024)
		mr, err := r.MultipartReader()
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"ok":    false,
				"code":  "invalid_multipart",
				"error": "invalid multipart form upload",
			})
			return
		}
		var found bool
		for {
			part, perr := mr.NextPart()
			if errors.Is(perr, io.EOF) {
				break
			}
			if perr != nil {
				var mbe *http.MaxBytesError
				if errors.As(perr, &mbe) {
					writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
						"ok":    false,
						"code":  "payload_too_large",
						"error": "media upload exceeds 25 MiB limit",
					})
					return
				}
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"ok":    false,
					"code":  "invalid_multipart",
					"error": "failed to read multipart upload",
				})
				return
			}
			if part.FileName() == "" && part.FormName() != "file" {
				_ = part.Close()
				continue
			}
			if fileName == "" {
				fileName = filepath.Base(strings.TrimSpace(part.FileName()))
			}
			declaredCT = part.Header.Get("Content-Type")
			buf, rerr := io.ReadAll(io.LimitReader(part, maxMediaUploadBytes+1))
			_ = part.Close()
			if rerr != nil {
				var mbe *http.MaxBytesError
				if errors.As(rerr, &mbe) {
					writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
						"ok":    false,
						"code":  "payload_too_large",
						"error": "media upload exceeds 25 MiB limit",
					})
					return
				}
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"ok":    false,
					"code":  "read_failed",
					"error": "could not read uploaded file",
				})
				return
			}
			raw = buf
			found = true
			break
		}
		if !found {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"ok":    false,
				"code":  "missing_file",
				"error": "multipart request must contain a file part",
			})
			return
		}
	} else {
		declaredCT = rawCT
		var err error
		raw, err = io.ReadAll(io.LimitReader(r.Body, maxMediaUploadBytes+1))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"ok":    false,
				"code":  "read_failed",
				"error": "could not read media upload body",
			})
			return
		}
	}

	if len(raw) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"code":  "empty_upload",
			"error": "media upload body is empty",
		})
		return
	}
	if int64(len(raw)) > maxMediaUploadBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
			"ok":    false,
			"code":  "payload_too_large",
			"error": "media upload exceeds 25 MiB limit",
		})
		return
	}

	detectedMIME, ext, isImage, allowed := sniffAllowedMediaMIME(raw, declaredCT)
	if !allowed {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]any{
			"ok":    false,
			"code":  "unsupported_media_type",
			"error": "unsupported or spoofed media payload; allowed types are PNG, JPEG, WebP, GIF, PDF, WAV, MP3, WebM, and MP4",
		})
		return
	}

	stored := raw
	width, height := 0, 0
	var thumbBytes []byte
	thumbExt, thumbMIME := "", ""
	exifStripped := false

	if isImage {
		clean, wPx, hPx, tb, tExt, tMIME, serr := sanitizeImage(raw, detectedMIME)
		if serr != nil {
			writeJSON(w, http.StatusUnsupportedMediaType, map[string]any{
				"ok":    false,
				"code":  "invalid_image",
				"error": "could not decode image payload: " + serr.Error(),
			})
			return
		}
		stored = clean
		width, height = wPx, hPx
		thumbBytes = tb
		thumbExt = tExt
		thumbMIME = tMIME
		exifStripped = true
	}

	sum := sha256.Sum256(stored)
	hexSum := hex.EncodeToString(sum[:])
	shardDir := filepath.Join(s.mediaRootDir(), hexSum[:2])
	blobPath := filepath.Join(shardDir, hexSum+ext)
	metaPath := filepath.Join(shardDir, hexSum+".meta.json")

	if _, err := os.Stat(blobPath); os.IsNotExist(err) {
		if err := writeFileAtomic(blobPath, stored, 0o600); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{
				"ok":    false,
				"code":  "store_failed",
				"error": "failed to store media blob",
			})
			return
		}
	}
	if len(thumbBytes) > 0 && thumbExt != "" {
		thumbPath := filepath.Join(shardDir, hexSum+thumbExt)
		if _, err := os.Stat(thumbPath); os.IsNotExist(err) {
			_ = writeFileAtomic(thumbPath, thumbBytes, 0o600)
		}
	}

	// New media is private: it stays on this box until the operator marks it
	// shareable, here (X-Media-Sensitivity: normal or ?private=0) or later
	// with PATCH. Privacy by default; the cloud is opt-in.
	sensitivity := "private"
	hdr := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Media-Sensitivity")))
	qPriv := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("private")))
	if hdr == "normal" || qPriv == "0" || qPriv == "false" || qPriv == "no" {
		sensitivity = "normal"
	}
	if hdr == "private" || qPriv == "1" || qPriv == "true" || qPriv == "yes" {
		sensitivity = "private"
	}
	handle := "media://sha256:" + hexSum
	rec := MediaRecord{
		Handle:       handle,
		MediaURI:     handle,
		SHA256:       hexSum,
		MIME:         detectedMIME,
		Ext:          ext,
		Bytes:        int64(len(stored)),
		Width:        width,
		Height:       height,
		ThumbExt:     thumbExt,
		ThumbMIME:    thumbMIME,
		ThumbURL:     "/api/media/" + hexSum + "?thumb=1",
		URL:          "/api/media/" + hexSum,
		ExifStripped: exifStripped,
		Name:         fileName,
		Sensitivity:  sensitivity,
		CreatedAt:    s.opts.Now().UTC().Format(time.RFC3339),
	}
	if metaRaw, err := json.MarshalIndent(rec, "", "  "); err == nil {
		_ = writeFileAtomic(metaPath, append(metaRaw, '\n'), 0o600)
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":            true,
		"handle":        rec.Handle,
		"media_uri":     rec.MediaURI,
		"sha256":        rec.SHA256,
		"mime":          rec.MIME,
		"bytes":         rec.Bytes,
		"width":         rec.Width,
		"height":        rec.Height,
		"thumb_url":     rec.ThumbURL,
		"url":           rec.URL,
		"exif_stripped": rec.ExifStripped,
		"sensitivity":   rec.Sensitivity,
	})
}

func (s *Server) handleMediaPatch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if hasRawMediaTraversal(r) {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"code":  "invalid_media_id",
			"error": "invalid media sha256: path traversal is not allowed",
		})
		return
	}
	hexSum := strings.TrimSpace(r.PathValue("sha256"))
	if !isStrictSHA256Hex(hexSum) {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"code":  "invalid_media_id",
			"error": "invalid media sha256: expected 64 lowercase hex characters",
		})
		return
	}
	shardDir := filepath.Join(s.mediaRootDir(), hexSum[:2])
	metaPath := filepath.Join(shardDir, hexSum+".meta.json")
	rawMeta, err := os.ReadFile(metaPath)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"ok":    false,
			"code":  "media_not_found",
			"error": "media metadata not found",
		})
		return
	}
	var rec MediaRecord
	if err := json.Unmarshal(rawMeta, &rec); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"ok":    false,
			"code":  "invalid_metadata",
			"error": "corrupt media metadata",
		})
		return
	}
	var body struct {
		Sensitivity string `json:"sensitivity"`
		Private     *bool  `json:"private"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body)
	}
	next := strings.ToLower(strings.TrimSpace(body.Sensitivity))
	if body.Private != nil {
		if *body.Private {
			next = "private"
		} else {
			next = "normal"
		}
	}
	if q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("private"))); q != "" {
		if q == "1" || q == "true" || q == "yes" {
			next = "private"
		} else if q == "0" || q == "false" || q == "no" {
			next = "normal"
		}
	}
	if next != "private" && next != "normal" {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"code":  "invalid_sensitivity",
			"error": "sensitivity must be 'private' or 'normal'",
		})
		return
	}
	rec.Sensitivity = next
	metaOut, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"ok":    false,
			"code":  "store_failed",
			"error": "failed to encode media metadata",
		})
		return
	}
	if err := writeFileAtomic(metaPath, append(metaOut, '\n'), 0o600); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"ok":    false,
			"code":  "store_failed",
			"error": "failed to persist media sensitivity",
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"handle":      rec.Handle,
		"sha256":      rec.SHA256,
		"sensitivity": rec.Sensitivity,
	})
}

func (s *Server) handleMediaGet(w http.ResponseWriter, r *http.Request) {
	if hasRawMediaTraversal(r) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"code":  "invalid_media_id",
			"error": "invalid media sha256: path traversal is not allowed",
		})
		return
	}
	hexSum := strings.TrimSpace(r.PathValue("sha256"))
	if !isStrictSHA256Hex(hexSum) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"code":  "invalid_media_id",
			"error": "invalid media sha256: expected 64 lowercase hex characters",
		})
		return
	}

	shardDir := filepath.Join(s.mediaRootDir(), hexSum[:2])
	metaPath := filepath.Join(shardDir, hexSum+".meta.json")
	var rec MediaRecord
	if rawMeta, err := os.ReadFile(metaPath); err == nil {
		_ = json.Unmarshal(rawMeta, &rec)
	}

	wantThumb := r.URL.Query().Get("thumb") == "1" || strings.EqualFold(r.URL.Query().Get("thumb"), "true")
	var targetPath, contentType string
	if wantThumb && rec.ThumbExt != "" && rec.ThumbMIME != "" {
		cand := filepath.Join(shardDir, hexSum+rec.ThumbExt)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			targetPath = cand
			contentType = rec.ThumbMIME
		}
	}
	if targetPath == "" && rec.Ext != "" && rec.MIME != "" {
		cand := filepath.Join(shardDir, hexSum+rec.Ext)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			targetPath = cand
			contentType = rec.MIME
		}
	}
	if targetPath == "" {
		// Fallback lookup by known safe extensions if sidecar meta is absent.
		for _, pair := range []struct {
			ext  string
			mime string
		}{
			{".png", "image/png"},
			{".jpg", "image/jpeg"},
			{".webp", "image/webp"},
			{".gif", "image/gif"},
			{".pdf", "application/pdf"},
			{".wav", "audio/wav"},
			{".mp3", "audio/mpeg"},
			{".webm", "video/webm"},
			{".mp4", "video/mp4"},
		} {
			cand := filepath.Join(shardDir, hexSum+pair.ext)
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				targetPath = cand
				contentType = pair.mime
				break
			}
		}
	}
	if targetPath == "" {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusNotFound, map[string]any{
			"ok":    false,
			"code":  "media_not_found",
			"error": "media blob not found",
		})
		return
	}

	data, err := os.ReadFile(targetPath)
	if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusNotFound, map[string]any{
			"ok":    false,
			"code":  "media_not_found",
			"error": "media blob not found",
		})
		return
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", "inline")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
