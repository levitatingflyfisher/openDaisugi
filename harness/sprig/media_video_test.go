package sprig

import (
	"context"
	"image"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func generateTestMP4(t *testing.T, dir, name string, durationSec int, withAudio bool) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed on host")
	}
	outPath := filepath.Join(dir, name)
	// Generate a multi-color changing test pattern (triggers scene changes) + optional 440Hz tone.
	args := []string{
		"-hide_banner", "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=320x180:rate=5:duration=" + intToStr(durationSec),
	}
	if withAudio {
		args = append(args, "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=16000:duration="+intToStr(durationSec))
	}
	args = append(args, "-c:v", "libx264", "-pix_fmt", "yuv420p", "-preset", "ultrafast")
	if withAudio {
		args = append(args, "-c:a", "aac", "-shortest")
	}
	args = append(args, outPath)
	cmd := exec.Command("ffmpeg", args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg generate test mp4 failed: %v\n%s", err, string(out))
	}
	return outPath
}

func generateTestWAV(t *testing.T, dir, name string, durationSec int) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed on host")
	}
	outPath := filepath.Join(dir, name)
	cmd := exec.Command("ffmpeg",
		"-hide_banner", "-v", "error", "-y",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=16000:duration="+intToStr(durationSec),
		"-ac", "1", "-ar", "16000", "-f", "wav", outPath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg generate test wav failed: %v\n%s", err, string(out))
	}
	return outPath
}

func intToStr(n int) string {
	if n <= 0 {
		return "1"
	}
	return string([]byte{byte('0' + (n/10)%10), byte('0' + n%10)})
}

func countSprigVideoTemps(t *testing.T) int {
	t.Helper()
	matches, _ := filepath.Glob(filepath.Join(os.TempDir(), "sprig-video-*"))
	return len(matches)
}

func TestExtractVideoStoryboardDeterministicAndZeroTempLeaks(t *testing.T) {
	mediaDir := t.TempDir()
	workDir := t.TempDir()
	mp4Path := generateTestMP4(t, workDir, "demo.mp4", 3, true)

	beforeTemps := countSprigVideoTemps(t)

	stubSTT := AudioTranscriberFunc(func(ctx context.Context, wavPath string) (string, string, error) {
		st, err := os.Stat(wavPath)
		if err != nil || st.Size() <= 44 {
			t.Fatalf("expected non-empty extracted 16kHz wav, got err=%v", err)
		}
		return "parakeet-cli", "build finished cleanly on step two", nil
	})

	opts := VideoExtractOptions{
		MediaDir:    mediaDir,
		MaxSheets:   MaxStoryboardSheets,
		IntervalSec: 1.0,
		Transcriber: stubSTT,
	}

	res1, err := ExtractVideoStoryboard(mp4Path, opts)
	if err != nil {
		t.Fatalf("ExtractVideoStoryboard run 1 failed: %v", err)
	}
	afterTemps1 := countSprigVideoTemps(t)
	if afterTemps1 != beforeTemps {
		t.Fatalf("temp dir leak detected: before=%d after=%d", beforeTemps, afterTemps1)
	}

	if len(res1.Sheets) == 0 || len(res1.Sheets) > MaxStoryboardSheets {
		t.Fatalf("expected 1..%d storyboard sheets, got %d", MaxStoryboardSheets, len(res1.Sheets))
	}
	if res1.Metadata.Width != 320 || res1.Metadata.Height != 180 {
		t.Fatalf("expected probed 320x180 video dimensions, got %dx%d", res1.Metadata.Width, res1.Metadata.Height)
	}
	if !res1.Metadata.HasAudio || res1.Metadata.DurationMS < 2000 {
		t.Fatalf("expected HasAudio=true and DurationMS>=2000, got %+v", res1.Metadata)
	}
	if res1.AudioEngine != "parakeet-cli" || !strings.Contains(res1.Transcript, "build finished cleanly on step two") {
		t.Fatalf("unexpected audio transcript: engine=%q text=%q", res1.AudioEngine, res1.Transcript)
	}

	// Verify stored contact-sheet PNG is valid, 3x3 tiled, and persisted in mediaDir.
	sheet := res1.Sheets[0]
	if sheet.Type != "image" || sheet.MIME != "image/png" || !strings.HasPrefix(sheet.MediaHandle, MediaHandlePrefix) {
		t.Fatalf("unexpected sheet ContentPart: %+v", sheet)
	}
	f, err := os.Open(sheet.Path)
	if err != nil {
		t.Fatalf("open stored storyboard sheet: %v", err)
	}
	cfg, fmtName, err := image.DecodeConfig(f)
	_ = f.Close()
	if err != nil || fmtName != "png" {
		t.Fatalf("stored storyboard is not valid PNG: fmt=%q err=%v", fmtName, err)
	}
	wantW := StoryboardTileCols * DefaultStoryboardTileWidth
	wantH := StoryboardTileRows * DefaultStoryboardTileHeight
	if cfg.Width != wantW || cfg.Height != wantH {
		t.Fatalf("expected 3x3 sheet %dx%d, got %dx%d", wantW, wantH, cfg.Width, cfg.Height)
	}

	// Re-run via media://sha256:... handle and prove deterministic bit-identical SHA-256!
	res2, err := ExtractVideoStoryboard(res1.Source.MediaHandle, opts)
	if err != nil {
		t.Fatalf("ExtractVideoStoryboard run 2 via handle failed: %v", err)
	}
	if len(res2.Sheets) != len(res1.Sheets) {
		t.Fatalf("sheet count differed across runs: %d vs %d", len(res1.Sheets), len(res2.Sheets))
	}
	if res2.Sheets[0].SHA256 != res1.Sheets[0].SHA256 {
		t.Fatalf("storyboard PNG was not deterministic: %s vs %s", res1.Sheets[0].SHA256, res2.Sheets[0].SHA256)
	}
	if countSprigVideoTemps(t) != beforeTemps {
		t.Fatalf("temp dir leak after run 2")
	}
}

func TestExtractVideoStoryboardGracefulFallbackWhenSTTAbsentAndPrivatePropagates(t *testing.T) {
	mediaDir := t.TempDir()
	workDir := t.TempDir()
	mp4Path := generateTestMP4(t, workDir, "family.mp4", 2, true)

	// Store video and mark it private.
	vidPart, err := ResolveAttachment(mediaDir, mp4Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := SetMediaSensitivity(mediaDir, vidPart.SHA256, "private"); err != nil {
		t.Fatal(err)
	}

	absentSTT := LocalCLITranscriber{
		LookPath: func(string) (string, error) { return "", exec.ErrNotFound },
		CacheDir: t.TempDir(),
	}
	res, err := ExtractVideoStoryboard(vidPart.MediaHandle, VideoExtractOptions{
		MediaDir:    mediaDir,
		Transcriber: absentSTT,
	})
	if err != nil {
		t.Fatalf("expected clean fallback when STT absent, got error: %v", err)
	}
	if res.AudioEngine != "unavailable" || !strings.Contains(res.Transcript, "local STT unavailable") {
		t.Fatalf("expected graceful fallback note, got engine=%q transcript=%q", res.AudioEngine, res.Transcript)
	}
	if len(res.Sheets) == 0 {
		t.Fatalf("expected storyboard sheet even when STT absent")
	}
	// Verify derived storyboard sheet inherited sensitivity=private!
	meta, err := ReadMediaMeta(mediaDir, res.Sheets[0].SHA256)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Sensitivity != "private" || res.Sheets[0].Sensitivity != "private" {
		t.Fatalf("derived storyboard did not inherit private sensitivity: part=%q meta=%q", res.Sheets[0].Sensitivity, meta.Sensitivity)
	}
}
