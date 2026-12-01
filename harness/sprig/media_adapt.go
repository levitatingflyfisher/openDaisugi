package sprig

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// WireCapabilities describes which native multimodal inputs a wire+model pair accepts.
type WireCapabilities struct {
	Vision  bool
	AudioIn bool
	VideoIn bool
	PDF     bool
}

// CapabilitiesForWire declares native multimodal support for each sprig wire and model.
func CapabilitiesForWire(wire, model string) WireCapabilities {
	w := strings.ToLower(strings.TrimSpace(wire))
	switch w {
	case "gemini":
		return WireCapabilities{Vision: true, AudioIn: true, VideoIn: true, PDF: true}
	case "anthropic":
		return WireCapabilities{Vision: true, AudioIn: false, VideoIn: false, PDF: true}
	case "openai":
		return WireCapabilities{Vision: true, AudioIn: supportsOpenAINativeAudio(model), VideoIn: false, PDF: false}
	default:
		return WireCapabilities{}
	}
}

// supportsOpenAINativeAudio reports whether an OpenAI-compatible wire model accepts
// native input_audio parts (Google Gemma 4 E4B/E2B, OpenAI audio models, Ultravox).
func supportsOpenAINativeAudio(model string) bool {
	low := strings.ToLower(strings.TrimSpace(model))
	if low == "" {
		return true
	}
	for _, token := range []string{"gemma-4", "gemma4", "audio", "ultravox", "realtime"} {
		if strings.Contains(low, token) {
			return true
		}
	}
	return false
}

// AudioTranscriptResult captures a local STT result or graceful fallback note.
type AudioTranscriptResult struct {
	Engine       string // "parakeet-cli" | "moonshine-cli" | "custom" | "unavailable"
	Text         string
	DurationMS   int64
	Formatted    string
	FallbackNote string
}

// AudioTranscriber abstracts local STT execution for deterministic testing and
// resident/CLI parakeet-cli / moonshine-cli backends.
type AudioTranscriber interface {
	TranscribeWAV(ctx context.Context, wavPath string) (engine string, text string, err error)
}

// AudioTranscriberFunc adapts a plain function into an AudioTranscriber.
type AudioTranscriberFunc func(ctx context.Context, wavPath string) (engine string, text string, err error)

func (f AudioTranscriberFunc) TranscribeWAV(ctx context.Context, wavPath string) (string, string, error) {
	return f(ctx, wavPath)
}

// LocalCLITranscriber invokes locally installed parakeet-cli or moonshine-cli
// against cached non-Chinese STT weights (parakeet-tdt-0.6b-v2 / moonshine-v2).
type LocalCLITranscriber struct {
	LookPath func(string) (string, error)
	Getenv   func(string) string
	CacheDir string
}

func (t LocalCLITranscriber) lookPath(bin string) (string, error) {
	if t.LookPath != nil {
		return t.LookPath(bin)
	}
	return exec.LookPath(bin)
}

func (t LocalCLITranscriber) getenv(key string) string {
	if t.Getenv != nil {
		return t.Getenv(key)
	}
	return os.Getenv(key)
}

func (t LocalCLITranscriber) modelsRoot() string {
	if strings.TrimSpace(t.CacheDir) != "" {
		return filepath.Clean(t.CacheDir)
	}
	if xdg := strings.TrimSpace(t.getenv("XDG_CACHE_HOME")); xdg != "" {
		return filepath.Join(xdg, "opendaisugi", "models")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".cache", "opendaisugi", "models")
}

// TranscribeWAV tries parakeet-cli first, then moonshine-cli, returning
// ErrSTTUnavailable if neither binary+model pair is installed.
func (t LocalCLITranscriber) TranscribeWAV(ctx context.Context, wavPath string) (string, string, error) {
	if bin, err := t.lookPath("parakeet-cli"); err == nil {
		if modelPath := t.findParakeetModel(); modelPath != "" {
			text, rerr := runSTTCommand(ctx, bin, "-m", modelPath, "-f", wavPath)
			if rerr == nil {
				return "parakeet-cli", text, nil
			}
		}
	}
	if bin, err := t.lookPath("moonshine-cli"); err == nil {
		if modelDir, arch := t.findMoonshineModel(); modelDir != "" {
			text, rerr := runSTTCommand(ctx, bin, "-m", modelDir, "-a", arch, "-f", wavPath)
			if rerr == nil {
				return "moonshine-cli", text, nil
			}
		}
	}
	return "unavailable", "", ErrSTTUnavailable
}

// ErrSTTUnavailable indicates that neither parakeet-cli nor moonshine-cli
// (with a local model weight) is present on this host.
var ErrSTTUnavailable = errors.New("local STT (parakeet-cli / moonshine-cli) not installed or model unavailable")

func (t LocalCLITranscriber) findParakeetModel() string {
	if env := strings.TrimSpace(t.getenv("OPENDAISUGI_PARAKEET_MODEL")); env != "" {
		if st, err := os.Stat(env); err == nil && !st.IsDir() {
			return env
		}
	}
	root := filepath.Join(t.modelsRoot(), "parakeet")
	var found []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d == nil || d.IsDir() {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(d.Name()), ".gguf") {
			found = append(found, p)
		}
		return nil
	})
	if len(found) == 0 {
		return ""
	}
	sort.Strings(found)
	return found[0]
}

func (t LocalCLITranscriber) findMoonshineModel() (string, string) {
	if env := strings.TrimSpace(t.getenv("OPENDAISUGI_MOONSHINE_MODEL")); env != "" {
		if st, err := os.Stat(env); err == nil && st.IsDir() {
			arch := strings.TrimSpace(t.getenv("OPENDAISUGI_MOONSHINE_ARCH"))
			if arch == "" {
				arch = "small"
			}
			return env, arch
		}
	}
	root := filepath.Join(t.modelsRoot(), "moonshine")
	for _, arch := range []string{"small", "medium", "tiny"} {
		cand := filepath.Join(root, arch)
		if st, err := os.Stat(cand); err == nil && st.IsDir() {
			return cand, arch
		}
	}
	return "", ""
}

func runSTTCommand(ctx context.Context, bin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = ChildEnv("")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s failed: %w (%s)", filepath.Base(bin), err, strings.TrimSpace(stderr.String()))
	}
	return cleanTranscriptText(stdout.String()), nil
}

func cleanTranscriptText(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var kept []string
	for _, line := range lines {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		kept = append(kept, s)
	}
	return strings.TrimSpace(strings.Join(kept, " "))
}

func transcribeWAVWithFallback(wavPath string, durationMS int64, tr AudioTranscriber, timeout time.Duration) AudioTranscriptResult {
	if durationMS <= 0 {
		durationMS = wavFileDurationMS(wavPath)
	}
	if tr == nil {
		tr = LocalCLITranscriber{}
	}
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	durLabel := formatDurationMMSS(durationMS)
	engine, text, err := tr.TranscribeWAV(ctx, wavPath)
	if err != nil {
		note := fmt.Sprintf("[Audio transcript (%s): local STT unavailable (install parakeet-cli or moonshine-cli)]", durLabel)
		return AudioTranscriptResult{
			Engine:       "unavailable",
			DurationMS:   durationMS,
			Formatted:    note,
			FallbackNote: note,
		}
	}
	if strings.TrimSpace(text) == "" {
		note := fmt.Sprintf("[Audio transcript (%s): (no speech detected)]", durLabel)
		return AudioTranscriptResult{
			Engine:     engine,
			DurationMS: durationMS,
			Formatted:  note,
		}
	}
	return AudioTranscriptResult{
		Engine:     engine,
		Text:       text,
		DurationMS: durationMS,
		Formatted:  fmt.Sprintf("[Audio transcript (%s): %s]", durLabel, text),
	}
}

// wavFileDurationMS reads standard RIFF/WAVE header byte rate and data chunk size
// to estimate clip duration without invoking external tools.
func wavFileDurationMS(path string) int64 {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) < 44 {
		return 0
	}
	if !bytes.Equal(raw[0:4], []byte("RIFF")) || !bytes.Equal(raw[8:12], []byte("WAVE")) {
		return 0
	}
	var byteRate uint32
	var dataSize uint32
	pos := 12
	for pos+8 <= len(raw) {
		id := string(raw[pos : pos+4])
		sz := binary.LittleEndian.Uint32(raw[pos+4 : pos+8])
		if pos+8+int(sz) > len(raw) {
			break
		}
		payload := raw[pos+8 : pos+8+int(sz)]
		if id == "fmt " && len(payload) >= 12 {
			byteRate = binary.LittleEndian.Uint32(payload[8:12])
		} else if id == "data" {
			dataSize = sz
		}
		pos += 8 + int(sz) + int(sz&1)
	}
	if byteRate == 0 || dataSize == 0 {
		return 0
	}
	return int64(uint64(dataSize) * 1000 / uint64(byteRate))
}

// MediaAdaptOptions controls audio/video adaptation onto a target wire.
type MediaAdaptOptions struct {
	MediaDir    string
	RawVideo    bool
	FFmpegPath  string
	FFprobePath string
	Transcriber AudioTranscriber
	Timeout     time.Duration
}

// AdaptPartsForWire routes image, audio, video, and PDF ContentParts cleanly
// for the target wire and model:
//   - Audio: native pass-through on audio-capable wires (Gemini, Gemma 4 E4B /
//     OpenAI audio), or automatic local STT transcription fallback on text/image
//     wires (such as Anthropic or vision-only local VLMs).
//   - Video: deterministic 3x3 scene-change storyboard PNGs + parallel audio
//     transcript by default (~60x token reduction), unless RawVideo is set on
//     a video-capable wire (Gemini).
func AdaptPartsForWire(wire, model string, parts []ContentPart, opts MediaAdaptOptions) ([]ContentPart, error) {
	if len(parts) == 0 {
		return nil, nil
	}
	mediaDir := strings.TrimSpace(opts.MediaDir)
	if mediaDir == "" {
		mediaDir = DefaultMediaDir()
	}
	ffmpegBin := strings.TrimSpace(opts.FFmpegPath)
	if ffmpegBin == "" {
		ffmpegBin = "ffmpeg"
	}
	caps := CapabilitiesForWire(wire, model)
	out := make([]ContentPart, 0, len(parts))

	for _, p := range parts {
		switch p.Type {
		case "text":
			out = append(out, p)
		case "image":
			if caps.Vision {
				out = append(out, p)
			} else {
				ref := p.MediaHandle
				if ref == "" {
					ref = filepath.Base(p.Path)
				}
				out = append(out, ContentPart{
					Type:        "text",
					Text:        fmt.Sprintf("[Image attachment %s (%s): wire %s is text-only]", ref, p.MIME, wire),
					MediaHandle: p.MediaHandle,
					SHA256:      p.SHA256,
				})
			}
		case "audio":
			if caps.AudioIn {
				out = append(out, p)
				continue
			}
			adapted, err := adaptAudioToTranscriptPart(p, mediaDir, ffmpegBin, opts.Transcriber, opts.Timeout)
			if err != nil {
				return nil, err
			}
			out = append(out, adapted)
		case "video":
			if opts.RawVideo && caps.VideoIn {
				out = append(out, p)
				continue
			}
			spec := p.MediaHandle
			if spec == "" {
				spec = p.Path
			}
			res, err := ExtractVideoStoryboard(spec, VideoExtractOptions{
				MediaDir:    mediaDir,
				Sensitivity: p.Sensitivity,
				FFmpegPath:  ffmpegBin,
				FFprobePath: opts.FFprobePath,
				Timeout:     opts.Timeout,
				Transcriber: opts.Transcriber,
			})
			if err != nil {
				return nil, err
			}
			header := fmt.Sprintf("[Video %s (%s, %dx%d): %d storyboard sheet(s), 3x3 keyframes]",
				res.Source.MediaHandle,
				formatDurationMMSS(res.Metadata.DurationMS),
				res.Metadata.Width,
				res.Metadata.Height,
				len(res.Sheets),
			)
			if res.Transcript != "" {
				header += "\n" + res.Transcript
			}
			out = append(out, ContentPart{
				Type:        "text",
				Text:        header,
				MediaHandle: res.Source.MediaHandle,
				SHA256:      res.Source.SHA256,
			})
			if caps.Vision {
				out = append(out, res.Sheets...)
			}
		case "file":
			if caps.PDF {
				out = append(out, p)
			} else {
				ref := p.MediaHandle
				if ref == "" {
					ref = filepath.Base(p.Path)
				}
				out = append(out, ContentPart{
					Type:        "text",
					Text:        fmt.Sprintf("[File attachment %s (%s): wire %s does not accept native file blocks]", ref, p.MIME, wire),
					MediaHandle: p.MediaHandle,
					SHA256:      p.SHA256,
				})
			}
		default:
			out = append(out, p)
		}
	}
	return out, nil
}

func adaptAudioToTranscriptPart(p ContentPart, mediaDir, ffmpegBin string, tr AudioTranscriber, timeout time.Duration) (ContentPart, error) {
	mimeType, _, blobPath, err := LoadPartBytes(p, mediaDir)
	if err != nil {
		return ContentPart{}, fmt.Errorf("load audio part: %w", err)
	}
	wavPath := blobPath
	var cleanupDir string
	if strings.ToLower(strings.TrimSpace(mimeType)) != "audio/wav" {
		tmpDir, merr := os.MkdirTemp("", "sprig-audio-*")
		if merr != nil {
			return ContentPart{}, merr
		}
		cleanupDir = tmpDir
		defer os.RemoveAll(cleanupDir)
		converted := filepath.Join(tmpDir, "clip_16k.wav")
		if err := extractAudioTrackWAV(ffmpegBin, blobPath, converted, minDuration(timeout, 60*time.Second)); err != nil {
			durLabel := formatDurationMMSS(p.DurationMS)
			return ContentPart{
				Type:        "text",
				Text:        fmt.Sprintf("[Audio transcript (%s): could not decode %s audio locally]", durLabel, mimeType),
				MediaHandle: p.MediaHandle,
				SHA256:      p.SHA256,
				MIME:        mimeType,
			}, nil
		}
		wavPath = converted
	}
	res := transcribeWAVWithFallback(wavPath, p.DurationMS, tr, timeout)
	return ContentPart{
		Type:        "text",
		Text:        res.Formatted,
		MediaHandle: p.MediaHandle,
		SHA256:      p.SHA256,
		MIME:        mimeType,
		DurationMS:  res.DurationMS,
	}, nil
}

// ConvertAudioToWAVBytes ensures an audio blob (WAV, MP3, or WebM) is encoded as
// 16 kHz mono WAV bytes when an OpenAI-compatible input_audio endpoint requires
// wav/mp3 format. Returns (format, bytes, err).
func ConvertAudioToWAVBytes(mimeType string, data []byte, ffmpegBin string) (string, []byte, error) {
	low := strings.ToLower(strings.TrimSpace(mimeType))
	switch low {
	case "audio/wav":
		return "wav", data, nil
	case "audio/mpeg", "audio/mp3":
		return "mp3", data, nil
	}
	if strings.TrimSpace(ffmpegBin) == "" {
		ffmpegBin = "ffmpeg"
	}
	tmpDir, err := os.MkdirTemp("", "sprig-audio-conv-*")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(tmpDir)
	inPath := filepath.Join(tmpDir, "in.bin")
	outPath := filepath.Join(tmpDir, "out.wav")
	if err := os.WriteFile(inPath, data, 0o600); err != nil {
		return "", nil, err
	}
	if err := extractAudioTrackWAV(ffmpegBin, inPath, outPath, 30*time.Second); err != nil {
		return "", nil, fmt.Errorf("transcode %s to wav: %w", mimeType, err)
	}
	outBytes, err := os.ReadFile(outPath)
	if err != nil {
		return "", nil, err
	}
	return "wav", outBytes, nil
}
