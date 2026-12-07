package media

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv("TINY_CUT_FAKE_FFMPEG"); mode != "" {
		os.Exit(runFakeFFmpegSubprocess(mode, os.Args[1:]))
	}
	os.Exit(m.Run())
}

func runFakeFFmpegSubprocess(mode string, args []string) int {
	if len(args) == 0 {
		return 1
	}
	outPath := args[len(args)-1]

	switch mode {
	case "fail_nvenc_pass_x264":
		if slices.Contains(args, "h264_nvenc") {
			fmt.Fprintln(os.Stderr, "Cannot load nvcuda.dll")
			_ = os.WriteFile(outPath, []byte("partial-nvenc"), 0o644)
			return 1
		}
		if slices.Contains(args, "libx264") {
			fmt.Println("out_time_us=500000")
			fmt.Println("speed=4.2x")
			fmt.Println("progress=continue")
			fmt.Println("out_time_us=1000000")
			fmt.Println("speed=5.0x")
			fmt.Println("progress=end")
			if err := os.WriteFile(outPath, []byte("valid-x264-mp4"), 0o644); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
			return 0
		}
		return 1
	case "hang_until_killed":
		_ = os.WriteFile(outPath, []byte("partial-in-flight"), 0o644)
		fmt.Println("out_time_us=250000")
		fmt.Println("speed=1.5x")
		fmt.Println("progress=continue")
		time.Sleep(10 * time.Second)
		return 1
	case "export_lossless_ok":
		if !slices.Contains(args, "copy") || !slices.Contains(args, "concat") {
			fmt.Fprintln(os.Stderr, "expected lossless concat copy flags")
			return 1
		}
		fmt.Println("out_time_us=500000")
		fmt.Println("speed=18.0x")
		fmt.Println("progress=continue")
		fmt.Println("out_time_us=1000000")
		fmt.Println("speed=20.0x")
		fmt.Println("progress=end")
		if err := os.WriteFile(outPath, []byte("lossless-mp4"), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	case "export_compressed_ok":
		joined := strings.Join(args, " ")
		if !strings.Contains(joined, "-c:v libx264 -preset slow -crf 31") ||
			!strings.Contains(joined, "-b:a 96k") ||
			!strings.Contains(joined, "-map_metadata -1 -map_chapters -1") {
			fmt.Fprintf(os.Stderr, "expected compressed preset flags, got: %s\n", joined)
			return 1
		}
		fmt.Println("out_time_us=500000")
		fmt.Println("speed=3.5x")
		fmt.Println("progress=continue")
		fmt.Println("out_time_us=1000000")
		fmt.Println("speed=4.0x")
		fmt.Println("progress=end")
		if err := os.WriteFile(outPath, []byte("compressed-mp4"), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	default:
		return 1
	}
}

func TestBuildRemuxArgs_UsesStreamCopyAndFaststart(t *testing.T) {
	args := BuildRemuxArgs(`C:\videos\clip.mkv`, `C:\cache\preprocessed\out.mp4`)

	joined := strings.Join(args, " ")
	for _, want := range []string{
		"-stats_period 0.1",
		"-progress pipe:1",
		"-i C:\\videos\\clip.mkv",
		"-map 0:v:0",
		"-map 0:a:0?",
		"-c copy",
		"-movflags +faststart",
		"-f mp4",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in remux args %v", want, args)
		}
	}
	for _, forbidden := range []string{"-c:v", "libx264", "h264_nvenc", "-fps_mode"} {
		if slices.Contains(args, forbidden) {
			t.Fatalf("remux must not re-encode; found forbidden flag %q in %v", forbidden, args)
		}
	}
}

func TestBuildTranscodeArgs_CFRHardwareAndFallbackFlags(t *testing.T) {
	srcAudio := ProbeResult{Width: 1280, Height: 720, HasAudio: true, AvgFrameRate: 28.4, RealFrameRate: 30}
	target := TargetSpec{Width: 1920, Height: 1080, FPS: 30}

	cases := []struct {
		encoder   string
		wantFlags []string
	}{
		{"h264_nvenc", []string{"-c:v", "h264_nvenc", "-preset", "p4", "-rc", "vbr", "-cq", "20"}},
		{"h264_qsv", []string{"-c:v", "h264_qsv", "-preset", "medium", "-global_quality", "20"}},
		{"h264_amf", []string{"-c:v", "h264_amf", "-quality", "balanced", "-rc", "cqp"}},
		{"libx264", []string{"-c:v", "libx264", "-preset", "fast", "-crf", "18"}},
	}

	for _, tc := range cases {
		t.Run(tc.encoder, func(t *testing.T) {
			args := BuildTranscodeArgs("in.mov", "out.mp4", srcAudio, target, tc.encoder)
			joined := strings.Join(args, " ")
			for _, flag := range tc.wantFlags {
				if !slices.Contains(args, flag) {
					t.Fatalf("expected flag %q in %v", flag, args)
				}
			}
			for _, want := range []string{
				"-stats_period 0.1",
				"-progress pipe:1",
				"-fps_mode cfr",
				"-r 30",
				"-g 30",
				"-pix_fmt yuv420p",
				"-c:a aac -ar 48000 -ac 2 -b:a 192k",
				"-movflags +faststart",
				"-f mp4",
				"scale=1920:1080:force_original_aspect_ratio=decrease,pad=1920:1080:(ow-iw)/2:(oh-ih)/2:black,setsar=1,format=yuv420p",
			} {
				if !strings.Contains(joined, want) {
					t.Fatalf("expected %q in args %q", want, joined)
				}
			}
		})
	}

	srcNoAudio := ProbeResult{Width: 1920, Height: 1080, HasAudio: false, AvgFrameRate: 60}
	silentArgs := BuildTranscodeArgs("silent.mp4", "out.mp4", srcNoAudio, TargetSpec{Width: 1920, Height: 1080, FPS: 60}, "libx264")
	if !slices.Contains(silentArgs, "-an") {
		t.Fatalf("expected -an for video without audio stream, got %v", silentArgs)
	}
	if !strings.Contains(strings.Join(silentArgs, " "), "-g 60") {
		t.Fatalf("expected 1-second GOP (-g 60) for 60fps transcode, got %v", silentArgs)
	}
	if slices.Contains(silentArgs, "aac") {
		t.Fatalf("did not expect audio encoding flags for silent source, got %v", silentArgs)
	}
}

func TestParseAvailableEncodersAndSelectWorkingFallback(t *testing.T) {
	raw := `Encoders:
 V....D libx264              libx264 H.264 / AVC
 V..... h264_amf             AMD AMF H.264 Encoder
 V..... h264_nvenc           NVIDIA NVENC H.264 encoder
 V..... h264_qsv             H.264 / AVC (Intel Quick Sync Video)`

	got := ParseAvailableEncoders(raw)
	want := []string{"h264_nvenc", "h264_qsv", "h264_amf", "libx264"}
	if !slices.Equal(got, want) {
		t.Fatalf("expected priority order %v, got %v", want, got)
	}

	var probed []string
	selected := SelectWorkingEncoder(context.Background(), "ffmpeg.exe", got, func(_ context.Context, _, enc string) error {
		probed = append(probed, enc)
		if enc == "h264_nvenc" || enc == "h264_qsv" {
			return errors.New("device unavailable")
		}
		return nil
	})
	if selected != "h264_amf" {
		t.Fatalf("expected fallback to h264_amf, got %q", selected)
	}
	if !slices.Equal(probed, []string{"h264_nvenc", "h264_qsv", "h264_amf"}) {
		t.Fatalf("unexpected probe sequence %v", probed)
	}

	// All hardware encoders fail -> falls back to libx264 without probing libx264.
	probed = nil
	selected = SelectWorkingEncoder(context.Background(), "ffmpeg.exe", got, func(_ context.Context, _, enc string) error {
		probed = append(probed, enc)
		return errors.New("no hardware")
	})
	if selected != "libx264" {
		t.Fatalf("expected final fallback to libx264, got %q", selected)
	}
	if !slices.Equal(probed, []string{"h264_nvenc", "h264_qsv", "h264_amf"}) {
		t.Fatalf("expected only hardware candidates probed before libx264, got %v", probed)
	}
}

func TestParseFFmpegProgress_MicrosecondAndTimeFallback(t *testing.T) {
	stream := strings.Join([]string{
		"out_time_us=N/A",
		"out_time=N/A",
		"speed=N/A",
		"progress=continue",
		"out_time_us=5000000",
		"speed=9.2x",
		"progress=continue",
		"out_time_ms=10500000",
		"speed=10.0x",
		"progress=continue",
		"out_time=00:00:10.000000",
		"speed=10.0x",
		"progress=end",
	}, "\n")

	var updates []PreprocessProgress
	err := ParseFFmpegProgress(strings.NewReader(stream), 10*time.Second, func(p PreprocessProgress) {
		updates = append(updates, p)
	})
	if err != nil {
		t.Fatalf("ParseFFmpegProgress failed: %v", err)
	}
	if len(updates) < 2 {
		t.Fatalf("expected progress updates, got %+v", updates)
	}
	if updates[0].Percent != 0 {
		t.Fatalf("expected N/A progress to start at 0%%, got %.2f", updates[0].Percent)
	}
	last := updates[len(updates)-1]
	if !last.Done || last.Percent != 100 || last.Speed != 10.0 {
		t.Fatalf("unexpected final progress update: %+v", last)
	}
}

func TestNormalizeCFRFrameRate(t *testing.T) {
	if got := NormalizeCFRFrameRate(ProbeResult{AvgFrameRate: 29.97, RealFrameRate: 30}); got != 30 {
		t.Fatalf("expected 29.97 to snap to 30, got %v", got)
	}
	if got := NormalizeCFRFrameRate(ProbeResult{AvgFrameRate: 59.94, RealFrameRate: 60}); got != 60 {
		t.Fatalf("expected 59.94 to snap to 60, got %v", got)
	}
	if got := NormalizeCFRFrameRate(ProbeResult{AvgFrameRate: 0, RealFrameRate: 1000}); got != 30 {
		t.Fatalf("expected 1000fps timebase fallback to 30, got %v", got)
	}
}

func TestRunPreprocess_HardwareRuntimeFailureFallsBackToLibx264(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	srcDir := t.TempDir()
	cacheDir := filepath.Join(t.TempDir(), "cache")
	inputPath := filepath.Join(srcDir, "vfr.mp4")
	if err := os.WriteFile(inputPath, []byte("source-video"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("TINY_CUT_FAKE_FFMPEG", "fail_nvenc_pass_x264")

	var seen []PreprocessProgress
	res, err := RunPreprocess(context.Background(), PreprocessRequest{
		InputPath:  inputPath,
		CacheDir:   cacheDir,
		Mode:       PreprocessTranscode,
		Source:     ProbeResult{Width: 1920, Height: 1080, HasAudio: true, Duration: time.Second, AvgFrameRate: 28, RealFrameRate: 30},
		Target:     TargetSpec{Width: 1920, Height: 1080, FPS: 30},
		FFmpegPath: exe,
		Encoders:   []string{"h264_nvenc", "libx264"},
	}, func(p PreprocessProgress) {
		seen = append(seen, p)
	})
	if err != nil {
		t.Fatalf("RunPreprocess failed: %v", err)
	}
	if res.Encoder != "libx264" {
		t.Fatalf("expected automatic fallback to libx264, got %q", res.Encoder)
	}
	if filepath.Dir(res.OutputPath) != filepath.Join(cacheDir, "preprocessed") {
		t.Fatalf("output escaped cacheDir/preprocessed: %q", res.OutputPath)
	}
	if len(seen) == 0 || !seen[len(seen)-1].Done || seen[len(seen)-1].Percent != 100 {
		t.Fatalf("expected completion progress update, got %+v", seen)
	}

	// Ensure source directory was never polluted and no .tmp files remain in cache.
	srcEntries, _ := os.ReadDir(srcDir)
	if len(srcEntries) != 1 || srcEntries[0].Name() != "vfr.mp4" {
		t.Fatalf("source directory polluted: %+v", srcEntries)
	}
	cacheEntries, _ := os.ReadDir(filepath.Dir(res.OutputPath))
	if len(cacheEntries) != 1 || cacheEntries[0].Name() != filepath.Base(res.OutputPath) {
		t.Fatalf("expected only final mp4 in cache dir, got %+v", cacheEntries)
	}
}

func TestRunPreprocess_CancelCleansTempFiles(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	srcDir := t.TempDir()
	cacheDir := filepath.Join(t.TempDir(), "cache")
	inputPath := filepath.Join(srcDir, "long.mp4")
	if err := os.WriteFile(inputPath, []byte("source-video"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("TINY_CUT_FAKE_FFMPEG", "hang_until_killed")
	ctx, cancel := context.WithCancel(context.Background())

	var canceled atomic.Bool
	_, runErr := RunPreprocess(ctx, PreprocessRequest{
		InputPath:  inputPath,
		CacheDir:   cacheDir,
		Mode:       PreprocessTranscode,
		Source:     ProbeResult{Width: 1920, Height: 1080, Duration: 10 * time.Second, AvgFrameRate: 30},
		Target:     TargetSpec{Width: 1920, Height: 1080, FPS: 30},
		FFmpegPath: exe,
		Encoders:   []string{"libx264"},
	}, func(_ PreprocessProgress) {
		if canceled.CompareAndSwap(false, true) {
			cancel()
		}
	})
	if !errors.Is(runErr, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", runErr)
	}

	entries, readErr := os.ReadDir(filepath.Join(cacheDir, "preprocessed"))
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("expected zero leftover temp files after cancel, found %d", len(entries))
	}
}

func TestCleanUnusedCache_PreservesActiveRemovesOrphansAndTemps(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "cache")
	prepDir := filepath.Join(cacheDir, "preprocessed")
	thumbDir := filepath.Join(cacheDir, "thumbs")
	for _, d := range []string{prepDir, thumbDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	activePrep := filepath.Join(prepDir, "active.mp4")
	activeThumb := filepath.Join(thumbDir, "active.jpg")
	orphanPrep := filepath.Join(prepDir, "orphan.mp4")
	staleTemp := filepath.Join(prepDir, "prep-123.tmp.mp4")

	for p, content := range map[string]string{
		activePrep:  "keep-mp4",
		activeThumb: "keep-jpg",
		orphanPrep:  "remove-orphan-123",
		staleTemp:   "remove-tmp",
	} {
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	res, err := CleanUnusedCache(cacheDir, []string{activePrep, activeThumb, staleTemp})
	if err != nil {
		t.Fatalf("CleanUnusedCache failed: %v", err)
	}
	if res.RemovedFiles != 2 || res.FreedBytes != int64(len("remove-orphan-123")+len("remove-tmp")) {
		t.Fatalf("unexpected cleanup result: %+v", res)
	}

	if _, err := os.Stat(activePrep); err != nil {
		t.Fatalf("expected active preprocessed cache kept: %v", err)
	}
	if _, err := os.Stat(activeThumb); err != nil {
		t.Fatalf("expected active thumbnail cache kept: %v", err)
	}
	if _, err := os.Stat(orphanPrep); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected orphan cache removed, got err=%v", err)
	}
	if _, err := os.Stat(staleTemp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale tmp file removed even if listed, got err=%v", err)
	}
}

func TestPool_RemuxAndTranscodeQueueSeamlessReplacement(t *testing.T) {
	srcDir := t.TempDir()
	cacheDir := filepath.Join(t.TempDir(), "cache")
	mkvPath := filepath.Join(srcDir, "1_clip.mkv")
	vfrPath := filepath.Join(srcDir, "2_vfr.mp4")
	for _, p := range []string{mkvPath, vfrPath} {
		if err := os.WriteFile(p, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	type timelineClip struct {
		AssetID string
		In      time.Duration
		Out     time.Duration
	}

	var mu sync.Mutex
	var modesSeen []PreprocessMode
	var replaced []string

	pool := NewPool(PoolOptions{
		CacheDir:          cacheDir,
		Workers:           2,
		PreprocessWorkers: 1,
		GetBinaries: func() Binaries {
			return Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"}
		},
		ThumbFunc: stubPoolThumbFunc,
		DetectEncoders: func(context.Context, string) []string {
			return []string{"h264_nvenc", "libx264"}
		},
		ProbeFunc: func(_ context.Context, _, filePath string) (ProbeResult, error) {
			if strings.HasPrefix(filepath.Clean(filePath), filepath.Clean(cacheDir)) {
				return ProbeResult{
					Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p",
					AvgFrameRate: 30, RealFrameRate: 30, Duration: 10 * time.Second,
					HasAudio: true, AudioCodec: "aac", Health: HealthNative,
				}, nil
			}
			if filepath.Base(filePath) == "1_clip.mkv" {
				return ProbeResult{
					FormatName: "matroska,webm", ContainerExt: ".mkv",
					Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p",
					AvgFrameRate: 30, RealFrameRate: 30, Duration: 10 * time.Second,
					HasAudio: true, AudioCodec: "aac", Health: HealthRemux,
				}, nil
			}
			return ProbeResult{
				FormatName: "mov,mp4", ContainerExt: ".mp4",
				Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p",
				AvgFrameRate: 28, RealFrameRate: 30, IsVFR: true, Duration: 10 * time.Second,
				HasAudio: true, AudioCodec: "aac", Health: HealthTranscode,
			}, nil
		},
		PreprocessFunc: func(_ context.Context, req PreprocessRequest, onProgress func(PreprocessProgress)) (PreprocessResult, error) {
			mu.Lock()
			modesSeen = append(modesSeen, req.Mode)
			mu.Unlock()

			onProgress(PreprocessProgress{Percent: 50, Done: false})
			outPath := filepath.Join(req.CacheDir, "preprocessed", filepath.Base(req.InputPath)+".mp4")
			if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
				return PreprocessResult{}, err
			}
			if err := os.WriteFile(outPath, []byte("preprocessed"), 0o644); err != nil {
				return PreprocessResult{}, err
			}
			onProgress(PreprocessProgress{Percent: 100, Done: true})
			enc := "copy"
			if req.Mode == PreprocessTranscode {
				enc = "h264_nvenc"
			}
			return PreprocessResult{OutputPath: outPath, Mode: req.Mode, Encoder: enc}, nil
		},
		OnSourceReplaced: func(assetID, effectivePath string) {
			mu.Lock()
			replaced = append(replaced, assetID+"->"+effectivePath)
			mu.Unlock()
		},
	})
	defer pool.Close()

	pool.AddPaths([]string{mkvPath, vfrPath})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	snap := pool.Snapshot()
	if len(snap) != 2 {
		t.Fatalf("expected 2 assets, got %d", len(snap))
	}
	// Simulate timeline clip referencing 1_clip.mkv with existing In/Out trim points.
	clip := timelineClip{AssetID: snap[0].ID, In: 2 * time.Second, Out: 7 * time.Second}
	pool.SetRefCount(snap[0].ID, 1)

	if queued := pool.PreprocessAll(); queued != 2 {
		t.Fatalf("expected 2 assets queued for preprocessing, got %d", queued)
	}
	if err := pool.WaitPreprocessIdle(ctx); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	gotModes := append([]PreprocessMode(nil), modesSeen...)
	gotReplaced := append([]string(nil), replaced...)
	mu.Unlock()

	if !slices.Equal(gotModes, []PreprocessMode{PreprocessRemux, PreprocessTranscode}) {
		t.Fatalf("expected [remux, transcode], got %v", gotModes)
	}
	if len(gotReplaced) != 2 {
		t.Fatalf("expected 2 source replacement callbacks, got %v", gotReplaced)
	}

	// Verify asset ID, original Path, RefCount, and clip In/Out remain intact while EffectivePath switches to cache.
	updatedSnap := pool.Snapshot()
	for _, a := range updatedSnap {
		if a.Status != HealthNative || a.PreprocessState != PreprocessDone {
			t.Fatalf("expected asset %q to become HealthNative/PreprocessDone, got %+v", a.Name, a)
		}
		if a.EffectivePath() == a.Path || !strings.HasPrefix(a.EffectivePath(), filepath.Join(cacheDir, "preprocessed")) {
			t.Fatalf("expected EffectivePath in cacheDir/preprocessed, got %q (orig=%q)", a.EffectivePath(), a.Path)
		}
	}
	if updatedSnap[0].ID != clip.AssetID || updatedSnap[0].RefCount != 1 || clip.In != 2*time.Second || clip.Out != 7*time.Second {
		t.Fatalf("seamless replacement mutated clip metadata or refcount: asset=%+v clip=%+v", updatedSnap[0], clip)
	}
}

func TestPool_CancelSingleAndCancelAllDrainsQueue(t *testing.T) {
	srcDir := t.TempDir()
	cacheDir := filepath.Join(t.TempDir(), "cache")
	p1 := filepath.Join(srcDir, "1.mkv")
	p2 := filepath.Join(srcDir, "2.mkv")
	for _, p := range []string{p1, p2} {
		if err := os.WriteFile(p, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	started := make(chan string, 2)
	pool := NewPool(PoolOptions{
		CacheDir:          cacheDir,
		Workers:           2,
		PreprocessWorkers: 1,
		GetBinaries:       func() Binaries { return Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		DetectEncoders:    func(context.Context, string) []string { return []string{"libx264"} },
		ThumbFunc:         stubPoolThumbFunc,
		ProbeFunc: func(context.Context, string, string) (ProbeResult, error) {
			return ProbeResult{Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 5 * time.Second, Health: HealthRemux}, nil
		},
		PreprocessFunc: func(ctx context.Context, req PreprocessRequest, _ func(PreprocessProgress)) (PreprocessResult, error) {
			started <- req.InputPath
			<-ctx.Done()
			return PreprocessResult{}, ctx.Err()
		},
	})
	defer pool.Close()

	pool.AddPaths([]string{p1, p2})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	if queued := pool.PreprocessAll(); queued != 2 {
		t.Fatalf("expected 2 queued jobs, got %d", queued)
	}

	// Wait until first job is running, then cancel all.
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first preprocess job to start")
	}

	canceled := pool.CancelAllPreprocess()
	if canceled != 2 {
		t.Fatalf("expected 2 jobs canceled, got %d", canceled)
	}
	if err := pool.WaitPreprocessIdle(ctx); err != nil {
		t.Fatal(err)
	}

	for _, a := range pool.Snapshot() {
		if a.PreprocessState != PreprocessIdle || a.PreprocessedPath != "" {
			t.Fatalf("expected canceled asset to revert cleanly, got %+v", a)
		}
	}
}

func TestPool_CancelThenReenqueuePreservesNewCancelFunc(t *testing.T) {
	srcDir := t.TempDir()
	cacheDir := filepath.Join(t.TempDir(), "cache")
	p1 := filepath.Join(srcDir, "clip.mkv")
	if err := os.WriteFile(p1, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}

	var runSeq atomic.Int32
	firstStarted := make(chan struct{})
	allowFirstExit := make(chan struct{})
	secondStarted := make(chan struct{})

	pool := NewPool(PoolOptions{
		CacheDir:          cacheDir,
		Workers:           1,
		PreprocessWorkers: 2,
		GetBinaries:       func() Binaries { return Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		DetectEncoders:    func(context.Context, string) []string { return []string{"libx264"} },
		ThumbFunc:         stubPoolThumbFunc,
		ProbeFunc: func(context.Context, string, string) (ProbeResult, error) {
			return ProbeResult{Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 5 * time.Second, Health: HealthRemux}, nil
		},
		PreprocessFunc: func(ctx context.Context, _ PreprocessRequest, _ func(PreprocessProgress)) (PreprocessResult, error) {
			seq := runSeq.Add(1)
			if seq == 1 {
				close(firstStarted)
				<-ctx.Done()
				<-allowFirstExit
				return PreprocessResult{}, ctx.Err()
			}
			close(secondStarted)
			<-ctx.Done()
			return PreprocessResult{}, ctx.Err()
		},
	})
	defer pool.Close()

	pool.AddPaths([]string{p1})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	id := pool.Snapshot()[0].ID

	if !pool.PreprocessAsset(id) {
		t.Fatal("expected first PreprocessAsset to enqueue")
	}
	<-firstStarted

	// Cancel job 1 while it lingers before exiting, then immediately re-enqueue job 2.
	if !pool.CancelPreprocess(id) {
		t.Fatal("expected CancelPreprocess(job1) to succeed")
	}
	if !pool.PreprocessAsset(id) {
		t.Fatal("expected second PreprocessAsset to enqueue immediately")
	}
	<-secondStarted

	// Now let job 1 finish exiting its worker loop; it must NOT erase job 2's CancelFunc.
	close(allowFirstExit)
	time.Sleep(30 * time.Millisecond)

	if !pool.CancelPreprocess(id) {
		t.Fatal("expected CancelPreprocess(job2) to remain effective after job1 cleanup")
	}
	if err := pool.WaitPreprocessIdle(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestPool_ReimportAutoAttachesExistingPreprocessCache(t *testing.T) {
	srcDir := t.TempDir()
	cacheDir := filepath.Join(t.TempDir(), "cache")
	mkvPath := filepath.Join(srcDir, "1_clip.mkv")
	vfrPath := filepath.Join(srcDir, "2_vfr.mp4")
	for _, p := range []string{mkvPath, vfrPath} {
		if err := os.WriteFile(p, []byte("original-media-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	probeFn := func(_ context.Context, _, filePath string) (ProbeResult, error) {
		if strings.HasPrefix(filepath.Clean(filePath), filepath.Clean(cacheDir)) {
			return ProbeResult{
				FormatName: "mov,mp4", ContainerExt: ".mp4",
				Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p",
				AvgFrameRate: 30, RealFrameRate: 30, Duration: 10 * time.Second,
				HasAudio: true, AudioCodec: "aac", Health: HealthNative,
			}, nil
		}
		if filepath.Base(filePath) == "1_clip.mkv" {
			return ProbeResult{
				FormatName: "matroska,webm", ContainerExt: ".mkv",
				Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p",
				AvgFrameRate: 30, RealFrameRate: 30, Duration: 10 * time.Second,
				HasAudio: true, AudioCodec: "aac", Health: HealthRemux,
			}, nil
		}
		return ProbeResult{
			FormatName: "mov,mp4", ContainerExt: ".mp4",
			Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p",
			AvgFrameRate: 28, RealFrameRate: 30, IsVFR: true, Duration: 10 * time.Second,
			HasAudio: true, AudioCodec: "aac", Health: HealthTranscode,
		}, nil
	}

	// Phase 1: import and preprocess both files into cacheDir.
	pool1 := NewPool(PoolOptions{
		CacheDir:          cacheDir,
		Workers:           2,
		PreprocessWorkers: 1,
		GetBinaries:       func() Binaries { return Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ThumbFunc:         stubPoolThumbFunc,
		DetectEncoders:    func(context.Context, string) []string { return []string{"libx264"} },
		ProbeFunc:         probeFn,
		PreprocessFunc: func(_ context.Context, req PreprocessRequest, _ func(PreprocessProgress)) (PreprocessResult, error) {
			info, err := os.Stat(req.InputPath)
			if err != nil {
				return PreprocessResult{}, err
			}
			outPath := PreprocessCachePath(req.CacheDir, req.InputPath, info.ModTime().Unix(), info.Size(), req.Mode, req.Target)
			if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
				return PreprocessResult{}, err
			}
			if err := os.WriteFile(outPath, []byte("cached-mp4"), 0o644); err != nil {
				return PreprocessResult{}, err
			}
			return PreprocessResult{OutputPath: outPath, Mode: req.Mode, Encoder: "libx264"}, nil
		},
	})
	defer pool1.Close()

	pool1.AddPaths([]string{mkvPath, vfrPath})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := pool1.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if queued := pool1.PreprocessAll(); queued != 2 {
		t.Fatalf("expected 2 jobs queued in phase 1, got %d", queued)
	}
	if err := pool1.WaitPreprocessIdle(ctx); err != nil {
		t.Fatal(err)
	}

	snap1 := pool1.Snapshot()
	wantCacheByName := map[string]string{
		snap1[0].Name: snap1[0].PreprocessedPath,
		snap1[1].Name: snap1[1].PreprocessedPath,
	}

	// Remove both assets from pool (cache stays on disk), then re-import with PreprocessFunc forbidden.
	pool1.Remove([]string{snap1[0].ID, snap1[1].ID})

	var forbiddenCalls atomic.Int32
	pool2 := NewPool(PoolOptions{
		CacheDir:          cacheDir,
		Workers:           2,
		PreprocessWorkers: 1,
		GetBinaries:       func() Binaries { return Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		DetectEncoders:    func(context.Context, string) []string { return []string{"libx264"} },
		ThumbFunc:         stubPoolThumbFunc,
		ProbeFunc:         probeFn,
		PreprocessFunc: func(context.Context, PreprocessRequest, func(PreprocessProgress)) (PreprocessResult, error) {
			forbiddenCalls.Add(1)
			return PreprocessResult{}, errors.New("unexpected conversion on cached re-import")
		},
	})
	defer pool2.Close()

	pool2.AddPaths([]string{mkvPath, vfrPath})
	if err := pool2.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	if forbiddenCalls.Load() != 0 {
		t.Fatalf("expected zero conversion calls on cached re-import, got %d", forbiddenCalls.Load())
	}
	prepSummary := pool2.PreprocessSummary()
	if prepSummary.NeedsRemux != 0 || prepSummary.NeedsTranscode != 0 {
		t.Fatalf("expected zero pending preprocess work after auto-reuse, got %+v", prepSummary)
	}
	for _, a := range pool2.Snapshot() {
		if a.Status != HealthNative || a.PreprocessState != PreprocessDone || a.PreprocessEncoder != "cached" {
			t.Fatalf("expected auto-attached native cached asset, got %+v", a)
		}
		if a.EffectivePath() != wantCacheByName[a.Name] {
			t.Fatalf("expected EffectivePath %q, got %q", wantCacheByName[a.Name], a.EffectivePath())
		}
	}

	// Modify source file size/mtime -> stale cache must NOT be reused.
	if err := os.WriteFile(vfrPath, []byte("modified-source-media-bytes-longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	pool3 := NewPool(PoolOptions{
		CacheDir:    cacheDir,
		Workers:     1,
		GetBinaries: func() Binaries { return Binaries{FFprobe: "ffprobe.exe"} },
		ThumbFunc:   stubPoolThumbFunc,
		ProbeFunc:   probeFn,
	})
	defer pool3.Close()

	pool3.AddPaths([]string{vfrPath})
	if err := pool3.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	stale := pool3.Snapshot()[0]
	if stale.PreprocessedPath != "" || stale.Status != HealthTranscode {
		t.Fatalf("expected modified source file not to reuse stale cache, got %+v", stale)
	}
}

func TestPool_RemuxAutoUpgradesToTranscodeWhenOutputIsHiddenVFR(t *testing.T) {
	srcDir := t.TempDir()
	cacheDir := filepath.Join(t.TempDir(), "cache")
	tsPath := filepath.Join(srcDir, "cam_hidden_vfr.ts")
	if err := os.WriteFile(tsPath, []byte("mpegts-hidden-vfr"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(tsPath)
	if err != nil {
		t.Fatal(err)
	}

	remuxOut := PreprocessCachePath(cacheDir, tsPath, info.ModTime().Unix(), info.Size(), PreprocessRemux, TargetSpec{})
	transcodeOut := PreprocessCachePath(
		cacheDir,
		tsPath,
		info.ModTime().Unix(),
		info.Size(),
		PreprocessTranscode,
		TargetSpec{Width: 360, Height: 480, FPS: 15},
	)

	var mu sync.Mutex
	var seenModes []PreprocessMode
	var seenInputs []string
	var replacedPaths []string

	probeFn := func(_ context.Context, _, filePath string) (ProbeResult, error) {
		switch filepath.Clean(filePath) {
		case filepath.Clean(tsPath):
			return ProbeResult{
				FormatName: "mpegts", ContainerExt: ".ts",
				Width: 360, Height: 480, VideoCodec: "h264", PixFmt: "yuv420p",
				AvgFrameRate: 14.45, RealFrameRate: 14.25, Duration: 10 * time.Minute,
				HasAudio: true, AudioCodec: "aac", Health: HealthRemux,
			}, nil
		case filepath.Clean(remuxOut):
			return ProbeResult{
				FormatName: "mov,mp4", ContainerExt: ".mp4",
				Width: 360, Height: 480, VideoCodec: "h264", PixFmt: "yuv420p",
				AvgFrameRate: 14.45, RealFrameRate: 14.25, IsVFR: true, Duration: 10 * time.Minute,
				HasAudio: true, AudioCodec: "aac", Health: HealthTranscode, Reasons: []HealthReason{ReasonVFR},
			}, nil
		case filepath.Clean(transcodeOut):
			return ProbeResult{
				FormatName: "mov,mp4", ContainerExt: ".mp4",
				Width: 360, Height: 480, VideoCodec: "h264", PixFmt: "yuv420p",
				AvgFrameRate: 15, RealFrameRate: 15, IsVFR: false, Duration: 10 * time.Minute,
				HasAudio: true, AudioCodec: "aac", Health: HealthNative,
			}, nil
		default:
			return ProbeResult{}, fmt.Errorf("unexpected probe path %q", filePath)
		}
	}

	prepFn := func(_ context.Context, req PreprocessRequest, onProgress func(PreprocessProgress)) (PreprocessResult, error) {
		mu.Lock()
		seenModes = append(seenModes, req.Mode)
		seenInputs = append(seenInputs, req.InputPath)
		mu.Unlock()

		st, statErr := os.Stat(req.InputPath)
		if statErr != nil {
			return PreprocessResult{}, statErr
		}
		outPath := PreprocessCachePath(req.CacheDir, req.InputPath, st.ModTime().Unix(), st.Size(), req.Mode, req.Target)
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			return PreprocessResult{}, err
		}
		if err := os.WriteFile(outPath, []byte("cache-"+string(req.Mode)), 0o644); err != nil {
			return PreprocessResult{}, err
		}
		onProgress(PreprocessProgress{Percent: 100, Done: true})
		enc := "copy"
		if req.Mode == PreprocessTranscode {
			enc = "h264_nvenc"
		}
		return PreprocessResult{OutputPath: outPath, Mode: req.Mode, Encoder: enc}, nil
	}

	pool := NewPool(PoolOptions{
		CacheDir:          cacheDir,
		Workers:           1,
		PreprocessWorkers: 1,
		GetBinaries:       func() Binaries { return Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ThumbFunc:         stubPoolThumbFunc,
		DetectEncoders:    func(context.Context, string) []string { return []string{"h264_nvenc", "libx264"} },
		ProbeFunc:         probeFn,
		PreprocessFunc:    prepFn,
		OnSourceReplaced: func(_, effectivePath string) {
			mu.Lock()
			replacedPaths = append(replacedPaths, effectivePath)
			mu.Unlock()
		},
	})
	defer pool.Close()

	pool.AddPaths([]string{tsPath})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	id := pool.Snapshot()[0].ID
	if !pool.PreprocessAsset(id) {
		t.Fatal("expected PreprocessAsset to enqueue initial remux job")
	}
	if err := pool.WaitPreprocessIdle(ctx); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	gotModes := append([]PreprocessMode(nil), seenModes...)
	gotInputs := append([]string(nil), seenInputs...)
	gotReplaced := append([]string(nil), replacedPaths...)
	mu.Unlock()

	if !slices.Equal(gotModes, []PreprocessMode{PreprocessRemux, PreprocessTranscode}) {
		t.Fatalf("expected upgrade sequence [remux, transcode], got %v", gotModes)
	}
	if !slices.Equal(gotInputs, []string{tsPath, tsPath}) {
		t.Fatalf("expected both steps to use original source %q, got %v", tsPath, gotInputs)
	}
	if !slices.Equal(gotReplaced, []string{transcodeOut}) {
		t.Fatalf("expected single OnSourceReplaced with %q, got %v", transcodeOut, gotReplaced)
	}
	if _, statErr := os.Stat(remuxOut); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected discarded remux cache %q to be removed, stat err=%v", remuxOut, statErr)
	}

	asset := pool.Snapshot()[0]
	if asset.Status != HealthNative || asset.PreprocessState != PreprocessDone ||
		asset.PreprocessMode != PreprocessTranscode || asset.PreprocessErr != "" ||
		asset.EffectivePath() != transcodeOut {
		t.Fatalf("unexpected upgraded asset state: %+v", asset)
	}

	// Re-importing the same hidden-VFR .ts file must automatically attach the CFR cache without re-running FFmpeg.
	var forbiddenCalls atomic.Int32
	pool2 := NewPool(PoolOptions{
		CacheDir:    cacheDir,
		Workers:     1,
		GetBinaries: func() Binaries { return Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ThumbFunc:   stubPoolThumbFunc,
		ProbeFunc:   probeFn,
		PreprocessFunc: func(context.Context, PreprocessRequest, func(PreprocessProgress)) (PreprocessResult, error) {
			forbiddenCalls.Add(1)
			return PreprocessResult{}, errors.New("unexpected preprocessing on cached re-import")
		},
	})
	defer pool2.Close()

	pool2.AddPaths([]string{tsPath})
	if err := pool2.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if forbiddenCalls.Load() != 0 {
		t.Fatalf("expected zero preprocess calls on re-import, got %d", forbiddenCalls.Load())
	}
	reimported := pool2.Snapshot()[0]
	if reimported.Status != HealthNative || reimported.PreprocessState != PreprocessDone ||
		reimported.PreprocessMode != PreprocessTranscode || reimported.PreprocessEncoder != "cached" ||
		reimported.EffectivePath() != transcodeOut {
		t.Fatalf("expected re-imported .ts to auto-attach upgraded CFR cache %q, got %+v", transcodeOut, reimported)
	}
}

func TestPool_TranscodeOutputStillTranscodeFailsWithoutLoop(t *testing.T) {
	srcDir := t.TempDir()
	cacheDir := filepath.Join(t.TempDir(), "cache")
	srcPath := filepath.Join(srcDir, "broken.mp4")
	if err := os.WriteFile(srcPath, []byte("broken-vfr"), 0o644); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	pool := NewPool(PoolOptions{
		CacheDir:          cacheDir,
		Workers:           1,
		PreprocessWorkers: 1,
		GetBinaries:       func() Binaries { return Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		DetectEncoders:    func(context.Context, string) []string { return []string{"libx264"} },
		ThumbFunc:         stubPoolThumbFunc,
		ProbeFunc: func(_ context.Context, _, _ string) (ProbeResult, error) {
			return ProbeResult{
				FormatName: "mov,mp4", ContainerExt: ".mp4",
				Width: 1280, Height: 720, VideoCodec: "h264",
				AvgFrameRate: 30, RealFrameRate: 30, IsVFR: true, Duration: 5 * time.Second,
				Health: HealthTranscode, Reasons: []HealthReason{ReasonVFR},
			}, nil
		},
		PreprocessFunc: func(_ context.Context, req PreprocessRequest, _ func(PreprocessProgress)) (PreprocessResult, error) {
			calls.Add(1)
			outPath := filepath.Join(req.CacheDir, "preprocessed", "out.mp4")
			if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
				return PreprocessResult{}, err
			}
			if err := os.WriteFile(outPath, []byte("still-vfr"), 0o644); err != nil {
				return PreprocessResult{}, err
			}
			return PreprocessResult{OutputPath: outPath, Mode: PreprocessTranscode, Encoder: "libx264"}, nil
		},
	})
	defer pool.Close()

	pool.AddPaths([]string{srcPath})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	id := pool.Snapshot()[0].ID
	if !pool.PreprocessAsset(id) {
		t.Fatal("expected PreprocessAsset to enqueue")
	}
	if err := pool.WaitPreprocessIdle(ctx); err != nil {
		t.Fatal(err)
	}

	if calls.Load() != 1 {
		t.Fatalf("expected transcode to run once without looping, got %d calls", calls.Load())
	}
	a := pool.Snapshot()[0]
	if a.PreprocessState != PreprocessFailed || a.PreprocessErr == "" {
		t.Fatalf("expected PreprocessFailed when transcode output remains HealthTranscode, got %+v", a)
	}
}
