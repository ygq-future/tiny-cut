package media

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFilmstripPlanningAndArgs(t *testing.T) {
	if FilmstripFrameWidth != 320 || FilmstripFrameHeight != 180 {
		t.Fatalf("expected default filmstrip tile 320x180, got %dx%d", FilmstripFrameWidth, FilmstripFrameHeight)
	}
	if got := FilmstripFrameCount(0); got != 0 {
		t.Fatalf("expected 0 frames for 0 duration, got %d", got)
	}
	if got := FilmstripFrameCount(1500 * time.Millisecond); got != 2 {
		t.Fatalf("expected 2 frames for 1.5s, got %d", got)
	}
	if got := FilmstripFrameCount(8 * time.Second); got != 4 {
		t.Fatalf("expected 4 frames for 8s, got %d", got)
	}
	if got := FilmstripFrameCount(45 * time.Second); got != 8 {
		t.Fatalf("expected 8 frames for 45s, got %d", got)
	}
	if got := FilmstripFrameCount(3 * time.Minute); got != 12 {
		t.Fatalf("expected 12 frames for 3m, got %d", got)
	}
	if got := FilmstripFrameCount(20 * time.Minute); got != 16 {
		t.Fatalf("expected 16 frames for 20m, got %d", got)
	}

	stamps := FilmstripSampleTimestamps(10*time.Second, 4)
	want := []time.Duration{1250 * time.Millisecond, 3750 * time.Millisecond, 6250 * time.Millisecond, 8750 * time.Millisecond}
	if !slices.Equal(stamps, want) {
		t.Fatalf("unexpected sample timestamps: got %v, want %v", stamps, want)
	}

	cacheDir := t.TempDir()
	p1 := FilmstripCachePath(cacheDir, `C:\Videos\Clip.MP4`, 1700000000, 12345, 8, 96, 54)
	p2 := FilmstripCachePath(cacheDir, `c:/videos/clip.mp4`, 1700000000, 12345, 8, 96, 54)
	if p1 != p2 {
		t.Fatalf("expected normalized cache paths to match: %q != %q", p1, p2)
	}
	if filepath.Dir(p1) != filepath.Join(cacheDir, "filmstrips") {
		t.Fatalf("expected filmstrip path inside cacheDir/filmstrips, got %q", p1)
	}

	// Verify fast input-seeking (-ss before -i), bounded decoder/filter threads (-threads 1 before -i,
	// -filter_complex_threads 2), Lanczos scaling, quality 3, and hstack filter_complex for multi-frame extraction.
	args := BuildFilmstripArgs("in.mp4", "out.jpg", 10*time.Second, 4, 0, 0)
	ssIdx := slices.Index(args, "-ss")
	iIdx := slices.Index(args, "-i")
	if ssIdx < 0 || iIdx < 0 || ssIdx > iIdx {
		t.Fatalf("expected fast-seek -ss before -i in %v", args)
	}
	inputCount := 0
	for idx, arg := range args {
		if arg == "-i" {
			inputCount++
			if idx < 2 || args[idx-2] != "-threads" || args[idx-1] != "1" {
				t.Fatalf("expected -threads 1 immediately before -i at index %d in %v", idx, args)
			}
		}
	}
	if inputCount != 4 {
		t.Fatalf("expected 4 -i inputs, got %d in %v", inputCount, args)
	}
	fctIdx := slices.Index(args, "-filter_complex_threads")
	if fctIdx < 0 || fctIdx+1 >= len(args) || args[fctIdx+1] != "2" {
		t.Fatalf("expected -filter_complex_threads 2 in %v", args)
	}
	fcIdx := slices.Index(args, "-filter_complex")
	if fcIdx < 0 || fcIdx+1 >= len(args) {
		t.Fatalf("expected -filter_complex with hstack for 4 frames in %v", args)
	}
	if !strings.Contains(args[fcIdx+1], "scale=320:180:force_original_aspect_ratio=increase:flags=lanczos,crop=320:180") {
		t.Fatalf("expected default 320x180 Lanczos scale+crop in filter_complex %q", args[fcIdx+1])
	}
	qIdx := slices.Index(args, "-q:v")
	if qIdx < 0 || qIdx+1 >= len(args) || args[qIdx+1] != "3" {
		t.Fatalf("expected -q:v 3 in %v", args)
	}
	outThreadsIdx := slices.Index(args[fcIdx:], "-threads")
	if outThreadsIdx < 0 || fcIdx+outThreadsIdx+1 >= len(args) || args[fcIdx+outThreadsIdx+1] != "1" {
		t.Fatalf("expected output -threads 1 after -filter_complex in %v", args)
	}

	// Single-frame args omit hstack, cap input threads, use -vf with Lanczos, and keep -q:v 3.
	singleArgs := BuildFilmstripArgs("in.mp4", "out.jpg", 2*time.Second, 1, 0, 0)
	singleI := slices.Index(singleArgs, "-i")
	if singleI < 2 || singleArgs[singleI-2] != "-threads" || singleArgs[singleI-1] != "1" {
		t.Fatalf("expected -threads 1 immediately before -i in single-frame args %v", singleArgs)
	}
	vfIdx := slices.Index(singleArgs, "-vf")
	if vfIdx < 0 || vfIdx+1 >= len(singleArgs) || slices.Contains(singleArgs, "-filter_complex") {
		t.Fatalf("expected -vf without -filter_complex for single frame in %v", singleArgs)
	}
	if !strings.Contains(singleArgs[vfIdx+1], "scale=320:180:force_original_aspect_ratio=increase:flags=lanczos,crop=320:180") {
		t.Fatalf("expected default 320x180 Lanczos scale+crop in -vf %q", singleArgs[vfIdx+1])
	}
	sqIdx := slices.Index(singleArgs, "-q:v")
	if sqIdx < 0 || sqIdx+1 >= len(singleArgs) || singleArgs[sqIdx+1] != "3" {
		t.Fatalf("expected -q:v 3 in single-frame args %v", singleArgs)
	}
}

func TestExtractFilmstrip_ReusesExistingDiskCache(t *testing.T) {
	cacheDir := t.TempDir()
	dest := filepath.Join(cacheDir, "filmstrips", "existing.jpg")
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte("jpeg-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := ExtractFilmstrip(context.Background(), "nonexistent-ffmpeg.exe", "video.mp4", dest, 10*time.Second, 4, 96, 54)
	if err != nil {
		t.Fatalf("expected existing disk cache hit without executing ffmpeg, got err=%v", err)
	}
	if got != dest {
		t.Fatalf("expected %q, got %q", dest, got)
	}
}

func TestFilmstripManager_AsyncDeduplicatedAndCancellable(t *testing.T) {
	srcDir := t.TempDir()
	cacheDir := t.TempDir()
	videoPath := filepath.Join(srcDir, "sample.mp4")
	if err := os.WriteFile(videoPath, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	readyCh := make(chan Filmstrip, 2)
	mgr := NewFilmstripManager(FilmstripManagerOptions{
		CacheDir:    cacheDir,
		Workers:     1,
		GetBinaries: func() Binaries { return Binaries{FFmpeg: "ffmpeg.exe"} },
		ExtractFunc: func(_ context.Context, _, _, destPath string, _ time.Duration, _, _, _ int) (string, error) {
			calls.Add(1)
			if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
				return "", err
			}
			if err := os.WriteFile(destPath, []byte("strip"), 0o644); err != nil {
				return "", err
			}
			return destPath, nil
		},
		OnReady: func(_ string, strip Filmstrip) {
			readyCh <- strip
		},
	})
	defer mgr.Close()

	// Multiple immediate requests for the same path enqueue only once and never block.
	if _, ok := mgr.Request(videoPath, 12*time.Second); ok {
		t.Fatal("expected initial async Request to return false")
	}
	if _, ok := mgr.Request(videoPath, 12*time.Second); ok {
		t.Fatal("expected duplicate pending Request to return false")
	}

	var readyStrip Filmstrip
	select {
	case readyStrip = <-readyCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async filmstrip extraction")
	}

	if calls.Load() != 1 {
		t.Fatalf("expected exactly 1 extraction call, got %d", calls.Load())
	}
	if readyStrip.FrameCount != 8 || readyStrip.Path == "" {
		t.Fatalf("unexpected ready filmstrip: %+v", readyStrip)
	}

	// Subsequent Request hits memory cache immediately.
	cached, ok := mgr.Request(videoPath, 12*time.Second)
	if !ok || cached.Path != readyStrip.Path {
		t.Fatalf("expected memory cache hit matching %+v, got %+v ok=%v", readyStrip, cached, ok)
	}
	if active := mgr.ActiveCachePaths(); len(active) != 1 || active[0] != readyStrip.Path {
		t.Fatalf("unexpected ActiveCachePaths: %v", active)
	}

	// InvalidatePath clears the entry so a subsequent Request re-extracts.
	mgr.InvalidatePath(videoPath)
	if _, ok := mgr.Request(videoPath, 12*time.Second); ok {
		t.Fatal("expected Request after InvalidatePath to re-enqueue")
	}
	select {
	case <-readyCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for re-extraction after InvalidatePath")
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 extraction calls after InvalidatePath, got %d", calls.Load())
	}
}
