package sprig

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// MaxStoryboardSheets caps extracted 3x3 contact sheets to 3 (27 keyframes),
	// giving ~60x token reduction vs raw 1 FPS video frames.
	MaxStoryboardSheets = 3
	// StoryboardTileCols and StoryboardTileRows define the 3x3 contact-sheet grid.
	StoryboardTileCols = 3
	StoryboardTileRows = 3
	// DefaultStoryboardSceneThreshold is the ffmpeg scene-change threshold.
	DefaultStoryboardSceneThreshold = 0.3
	// DefaultStoryboardIntervalSec guarantees at least one frame every N seconds.
	DefaultStoryboardIntervalSec = 5.0
	// DefaultStoryboardTileWidth and DefaultStoryboardTileHeight size each grid cell.
	DefaultStoryboardTileWidth  = 384
	DefaultStoryboardTileHeight = 216
)

// VideoMetadata records container duration, video dimensions, and audio presence.
type VideoMetadata struct {
	DurationMS int64 `json:"duration_ms"`
	Width      int   `json:"width"`
	Height     int   `json:"height"`
	HasAudio   bool  `json:"has_audio"`
}

// VideoExtractOptions configures deterministic storyboard + audio extraction.
type VideoExtractOptions struct {
	MediaDir       string
	MaxSheets      int
	SceneThreshold float64
	IntervalSec    float64
	TileWidth      int
	TileHeight     int
	Sensitivity    string
	FFmpegPath     string
	FFprobePath    string
	Timeout        time.Duration
	Transcriber    AudioTranscriber
	SkipAudio      bool
}

// VideoStoryboardResult holds the stored storyboard sheets and optional audio transcript.
type VideoStoryboardResult struct {
	Source            ContentPart
	Metadata          VideoMetadata
	Sheets            []ContentPart
	Transcript        string
	AudioEngine       string
	AudioFallbackNote string
}

// ExtractVideoStoryboard takes a local MP4/WebM path or media://sha256:... handle,
// deterministically extracts up to 3 timestamped 3x3 scene-change contact-sheet PNGs
// into mediaDir as content-addressed handles, and in parallel demuxes mono 16 kHz WAV
// audio for local STT transcription (with a clean fallback note when STT is absent).
func ExtractVideoStoryboard(input string, opts VideoExtractOptions) (VideoStoryboardResult, error) {
	mediaDir := strings.TrimSpace(opts.MediaDir)
	if mediaDir == "" {
		mediaDir = DefaultMediaDir()
	}
	part, err := ResolveAttachment(mediaDir, input)
	if err != nil {
		return VideoStoryboardResult{}, err
	}
	if part.Type != "video" && !strings.HasPrefix(strings.ToLower(part.MIME), "video/") {
		return VideoStoryboardResult{}, fmt.Errorf("input %q is %s (%s), expected video", input, part.Type, part.MIME)
	}
	sensitivity := strings.ToLower(strings.TrimSpace(opts.Sensitivity))
	if sensitivity == "" {
		sensitivity = strings.ToLower(strings.TrimSpace(part.Sensitivity))
	}
	if sensitivity == "" && isStrictHex64(part.SHA256) {
		if meta, merr := ReadMediaMeta(mediaDir, part.SHA256); merr == nil && meta.Sensitivity != "" {
			sensitivity = strings.ToLower(strings.TrimSpace(meta.Sensitivity))
		}
	}

	maxSheets := opts.MaxSheets
	if maxSheets <= 0 || maxSheets > MaxStoryboardSheets {
		maxSheets = MaxStoryboardSheets
	}
	sceneThresh := opts.SceneThreshold
	if sceneThresh <= 0 {
		sceneThresh = DefaultStoryboardSceneThreshold
	}
	intervalSec := opts.IntervalSec
	if intervalSec <= 0 {
		intervalSec = DefaultStoryboardIntervalSec
	}
	tileW := opts.TileWidth
	if tileW <= 0 {
		tileW = DefaultStoryboardTileWidth
	}
	tileH := opts.TileHeight
	if tileH <= 0 {
		tileH = DefaultStoryboardTileHeight
	}
	ffmpegBin := strings.TrimSpace(opts.FFmpegPath)
	if ffmpegBin == "" {
		ffmpegBin = "ffmpeg"
	}
	ffprobeBin := strings.TrimSpace(opts.FFprobePath)
	if ffprobeBin == "" {
		ffprobeBin = "ffprobe"
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 90 * time.Second
	}

	if _, err := exec.LookPath(ffmpegBin); err != nil {
		return VideoStoryboardResult{}, fmt.Errorf("ffmpeg is required for video storyboard extraction: %w", err)
	}

	tmpDir, err := os.MkdirTemp("", "sprig-video-*")
	if err != nil {
		return VideoStoryboardResult{}, fmt.Errorf("create video work dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	meta := probeVideoMetadata(ffprobeBin, part.Path, timeout)
	if meta.DurationMS > 0 {
		part.DurationMS = meta.DurationMS
	}
	if meta.Width > 0 {
		part.Width = meta.Width
	}
	if meta.Height > 0 {
		part.Height = meta.Height
	}

	var (
		wg            sync.WaitGroup
		sheets        []ContentPart
		sheetsErr     error
		transcript    string
		audioEngine   = "none"
		audioFallback string
	)

	wg.Add(1)
	go func() {
		defer wg.Done()
		sheets, sheetsErr = runStoryboardFFmpeg(
			ffmpegBin, part, tmpDir, mediaDir,
			maxSheets, sceneThresh, intervalSec, tileW, tileH, sensitivity, timeout,
		)
	}()

	if !opts.SkipAudio && meta.HasAudio {
		wg.Add(1)
		go func() {
			defer wg.Done()
			wavPath := filepath.Join(tmpDir, "audio_16k.wav")
			if err := extractAudioTrackWAV(ffmpegBin, part.Path, wavPath, timeout); err != nil {
				audioEngine = "none"
				audioFallback = fmt.Sprintf("[Audio track unavailable (%s)]", formatDurationMMSS(meta.DurationMS))
				return
			}
			info, serr := os.Stat(wavPath)
			if serr != nil || info.Size() <= 44 {
				audioEngine = "none"
				return
			}
			tr := transcribeWAVWithFallback(wavPath, meta.DurationMS, opts.Transcriber, timeout)
			audioEngine = tr.Engine
			transcript = tr.Formatted
			audioFallback = tr.FallbackNote
		}()
	}

	wg.Wait()
	if sheetsErr != nil {
		return VideoStoryboardResult{}, sheetsErr
	}

	// Update source video sidecar metadata with probed dimensions/duration if known.
	if isStrictHex64(part.SHA256) && (meta.DurationMS > 0 || meta.Width > 0 || meta.Height > 0) {
		if existing, merr := ReadMediaMeta(mediaDir, part.SHA256); merr == nil {
			changed := false
			if meta.DurationMS > 0 && existing.DurationMS == 0 {
				existing.DurationMS = meta.DurationMS
				changed = true
			}
			if meta.Width > 0 && existing.Width == 0 {
				existing.Width = meta.Width
				changed = true
			}
			if meta.Height > 0 && existing.Height == 0 {
				existing.Height = meta.Height
				changed = true
			}
			if changed {
				_ = WriteMediaMeta(mediaDir, existing)
			}
		}
	}

	return VideoStoryboardResult{
		Source:            part,
		Metadata:          meta,
		Sheets:            sheets,
		Transcript:        transcript,
		AudioEngine:       audioEngine,
		AudioFallbackNote: audioFallback,
	}, nil
}

func probeVideoMetadata(ffprobeBin, videoPath string, timeout time.Duration) VideoMetadata {
	meta := VideoMetadata{HasAudio: true}
	if _, err := exec.LookPath(ffprobeBin); err != nil {
		return meta
	}
	ctx, cancel := context.WithTimeout(context.Background(), minDuration(timeout, 15*time.Second))
	defer cancel()
	cmd := exec.CommandContext(ctx, ffprobeBin,
		"-v", "error",
		"-show_entries", "format=duration:stream=codec_type,width,height",
		"-of", "json",
		videoPath,
	)
	cmd.Env = ChildEnv("")
	out, err := cmd.Output()
	if err != nil {
		return meta
	}
	var parsed struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			CodecType string `json:"codec_type"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return meta
	}
	if secs, err := strconv.ParseFloat(strings.TrimSpace(parsed.Format.Duration), 64); err == nil && secs > 0 {
		meta.DurationMS = int64(secs * 1000)
	}
	meta.HasAudio = false
	for _, st := range parsed.Streams {
		switch st.CodecType {
		case "video":
			if meta.Width == 0 && st.Width > 0 {
				meta.Width = st.Width
				meta.Height = st.Height
			}
		case "audio":
			meta.HasAudio = true
		}
	}
	return meta
}

func buildStoryboardFilter(sceneThresh, intervalSec float64, tileW, tileH int, withTimestamp bool) string {
	sel := fmt.Sprintf("select='gt(scene,%0.2f)+isnan(prev_selected_t)+gte(t-prev_selected_t,%0.2f)'", sceneThresh, intervalSec)
	scale := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2:color=black", tileW, tileH, tileW, tileH)
	tile := fmt.Sprintf("tile=%dx%d", StoryboardTileCols, StoryboardTileRows)
	if !withTimestamp {
		return sel + "," + scale + "," + tile
	}
	draw := "drawtext=text='%{pts\\:hms}':x=8:y=8:fontsize=16:fontcolor=white:box=1:boxcolor=black@0.65"
	return sel + "," + scale + "," + draw + "," + tile
}

func runStoryboardFFmpeg(
	ffmpegBin string,
	source ContentPart,
	tmpDir, mediaDir string,
	maxSheets int,
	sceneThresh, intervalSec float64,
	tileW, tileH int,
	sensitivity string,
	timeout time.Duration,
) ([]ContentPart, error) {
	pattern := filepath.Join(tmpDir, "storyboard_%03d.png")
	runOnce := func(filter string) error {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, ffmpegBin,
			"-hide_banner", "-v", "error", "-y",
			"-i", source.Path,
			"-vf", filter,
			"-fps_mode", "vfr",
			"-frames:v", strconv.Itoa(maxSheets),
			"-bitexact",
			pattern,
		)
		cmd.Env = ChildEnv("")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("ffmpeg storyboard failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
		}
		return nil
	}

	err := runOnce(buildStoryboardFilter(sceneThresh, intervalSec, tileW, tileH, true))
	if err != nil {
		// Retry without drawtext in headless environments lacking freetype/fontconfig.
		cleanPattern(tmpDir, "storyboard_*.png")
		if err2 := runOnce(buildStoryboardFilter(sceneThresh, intervalSec, tileW, tileH, false)); err2 != nil {
			return nil, err
		}
	}

	matches, err := filepath.Glob(filepath.Join(tmpDir, "storyboard_*.png"))
	if err != nil {
		return nil, err
	}
	sort.Strings(matches)
	if len(matches) == 0 {
		// Ultra-short video fallback: grab the very first keyframe as a single 3x3 sheet.
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		fallbackFilter := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2:color=black,tile=%dx%d",
			tileW, tileH, tileW, tileH, StoryboardTileCols, StoryboardTileRows)
		cmd := exec.CommandContext(ctx, ffmpegBin,
			"-hide_banner", "-v", "error", "-y",
			"-i", source.Path,
			"-vf", fallbackFilter,
			"-frames:v", "1",
			"-bitexact",
			filepath.Join(tmpDir, "storyboard_001.png"),
		)
		cmd.Env = ChildEnv("")
		if ferr := cmd.Run(); ferr != nil {
			return nil, fmt.Errorf("ffmpeg produced no storyboard frames for %q: %w", source.Path, ferr)
		}
		matches, _ = filepath.Glob(filepath.Join(tmpDir, "storyboard_*.png"))
		sort.Strings(matches)
	}
	if len(matches) == 0 {
		return nil, errors.New("ffmpeg produced zero storyboard sheets")
	}
	if len(matches) > maxSheets {
		matches = matches[:maxSheets]
	}

	baseName := strings.TrimSpace(source.Alt)
	if baseName == "" {
		baseName = filepath.Base(source.Path)
	}
	sheets := make([]ContentPart, 0, len(matches))
	for i, path := range matches {
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil, fmt.Errorf("read storyboard sheet %s: %w", filepath.Base(path), rerr)
		}
		alt := fmt.Sprintf("video storyboard %d/%d (3x3 keyframes, %s)", i+1, len(matches), baseName)
		stored, serr := StoreMediaBytes(mediaDir, data, "image/png", alt)
		if serr != nil {
			return nil, fmt.Errorf("store storyboard sheet %d: %w", i+1, serr)
		}
		if sensitivity == "private" {
			stored.Sensitivity = "private"
			_ = SetMediaSensitivity(mediaDir, stored.SHA256, "private")
		}
		sheets = append(sheets, stored)
	}
	return sheets, nil
}

func extractAudioTrackWAV(ffmpegBin, videoPath, wavPath string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpegBin,
		"-hide_banner", "-v", "error", "-y",
		"-i", videoPath,
		"-vn",
		"-ac", "1",
		"-ar", "16000",
		"-f", "wav",
		wavPath,
	)
	cmd.Env = ChildEnv("")
	return cmd.Run()
}

func cleanPattern(dir, pattern string) {
	matches, _ := filepath.Glob(filepath.Join(dir, pattern))
	for _, p := range matches {
		_ = os.Remove(p)
	}
}

func formatDurationMMSS(ms int64) string {
	if ms <= 0 {
		return "00:00"
	}
	totalSec := ms / 1000
	mins := totalSec / 60
	secs := totalSec % 60
	return fmt.Sprintf("%02d:%02d", mins, secs)
}

func minDuration(a, b time.Duration) time.Duration {
	if a <= 0 || b < a {
		return b
	}
	return a
}
