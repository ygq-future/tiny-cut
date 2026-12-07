package ui

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/settings"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/theme"
)

func TestInspector_DefaultOpenPreviewModeAndBackToTrack(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"clip_a.mp4": {
			Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p",
			AvgFrameRate: 30, RealFrameRate: 30, Duration: 10 * time.Second,
			HasAudio: true, AudioCodec: "aac", AudioSampleRate: 48000, AudioChannels: 2,
			ContainerExt: ".mp4", Health: media.HealthNative,
		},
		"clip_b.mp4": {
			Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p",
			AvgFrameRate: 30, RealFrameRate: 30, Duration: 8 * time.Second,
			HasAudio: true, AudioCodec: "aac", AudioSampleRate: 48000, AudioChannels: 2,
			ContainerExt: ".mp4", Health: media.HealthNative,
		},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"clip_a.mp4": 10 * time.Second,
		"clip_b.mp4": 8 * time.Second,
	}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)
	if !shell.InspectorOpen() {
		t.Fatal("expected inspector to be open by default")
	}

	idA := assetIDByBaseName(pool, "clip_a.mp4")
	shell.Timeline().AppendAsset(idA)

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorTitle)) {
		t.Fatalf("expected inspector header %q; texts=%v", i18n.T(i18n.LangZhCN, i18n.KeyInspectorTitle), tester.Texts())
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorModeTrack)) {
		t.Fatal("expected inspector to show Track Preview mode")
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorDecodeOriginal)) {
		t.Fatal("expected inspector to show Original decode source")
	}

	// Switch to Asset Mode by clicking clip_b.mp4 -> Inspector updates and offers Back to Timeline button.
	if err := tester.Click("clip_b.mp4"); err != nil {
		t.Fatalf("click clip_b.mp4 failed: %v", err)
	}
	if shell.Preview().Mode() != PreviewModeAsset {
		t.Fatalf("expected PreviewModeAsset, got %v", shell.Preview().Mode())
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorModeAsset)) {
		t.Fatal("expected inspector to show Asset Preview mode")
	}
	backRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyPreviewBackToTrack))
	if !ok {
		t.Fatal("expected Back to Timeline button in inspector")
	}
	inspRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyInspectorTitle))
	if !ok {
		t.Fatal("expected inspector title rect")
	}
	if backRect.X < inspRect.X {
		t.Fatalf("expected Back to Timeline button inside right inspector (backX=%v, inspX=%v)", backRect.X, inspRect.X)
	}

	// Clicking Back to Timeline inside Inspector returns to Track Mode.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyPreviewBackToTrack)); err != nil {
		t.Fatalf("click back to track failed: %v", err)
	}
	if shell.Preview().Mode() != PreviewModeTrack {
		t.Fatalf("expected PreviewModeTrack after clicking Back to Timeline, got %v", shell.Preview().Mode())
	}
}

func TestInspector_ToggleCollapsePersistAndControlBarFallback(t *testing.T) {
	dataRoot := t.TempDir()
	settingsPath := settings.FilePath(dataRoot)
	srcDir := t.TempDir()
	pA := filepath.Join(srcDir, "clip_a.mp4")
	pB := filepath.Join(srcDir, "clip_b.mp4")
	for _, p := range []string{pA, pB} {
		if err := os.WriteFile(p, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		CacheDir:    t.TempDir(),
		Workers:     2,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, _ string) (media.ProbeResult, error) {
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, RealFrameRate: 30, Duration: 10 * time.Second,
				Health: media.HealthNative,
			}, nil
		},
		ThumbFunc: stubThumbFunc,
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})
	defer pool.Close()

	factory := newFakePlayerFactory(map[string]time.Duration{
		"clip_a.mp4": 10 * time.Second,
		"clip_b.mp4": 10 * time.Second,
	}, true)

	shell = NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:     dataRoot,
			CacheDir:     t.TempDir(),
			SettingsPath: settingsPath,
			Initial:      settings.Default(),
			InitialBins:  media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool,
			DetectEncoder:    func(context.Context, string) string { return "h264_nvenc" },
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        factory.open,
		},
	})
	defer shell.Close()

	shell.MediaBin().ImportPaths([]string{pA, pB}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle failed: %v", err)
	}
	shell.Timeline().AppendAsset(assetIDByBaseName(pool, "clip_a.mp4"))

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// Collapse via title bar toggle button.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyInspectorToggle)); err != nil {
		t.Fatalf("click title bar inspector toggle failed: %v", err)
	}
	if shell.InspectorOpen() {
		t.Fatal("expected inspector closed after clicking titlebar toggle")
	}
	tester.Advance(theme.Motion.Fast + 40*time.Millisecond)
	tester.Frame()

	if tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorTitle)) {
		t.Fatal("expected inspector panel to collapse and unmount after exit transition")
	}

	persisted, err := settings.Load(settingsPath)
	if err != nil {
		t.Fatalf("load settings failed: %v", err)
	}
	if persisted.InspectorOpen {
		t.Fatal("expected InspectorOpen=false persisted to settings.json")
	}

	// While collapsed, entering Asset Mode provides a compact Back to Timeline button in the control bar.
	if err := tester.Click("clip_b.mp4"); err != nil {
		t.Fatalf("click clip_b.mp4 failed: %v", err)
	}
	backRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyPreviewBackToTrack))
	if !ok {
		t.Fatal("expected collapsed fallback Back to Timeline button in preview control bar")
	}
	if backRect.Y < 450 {
		t.Fatalf("expected fallback Back to Timeline button in bottom preview control bar, got y=%v", backRect.Y)
	}
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyPreviewBackToTrack)); err != nil {
		t.Fatalf("click fallback Back to Timeline failed: %v", err)
	}
	if shell.Preview().Mode() != PreviewModeTrack {
		t.Fatalf("expected PreviewModeTrack after clicking fallback Back to Timeline, got %v", shell.Preview().Mode())
	}

	// Expand again via Ctrl+I.
	tester.Key(mygoui.Ctrl, mygoui.KeyI)
	if !shell.InspectorOpen() {
		t.Fatal("expected Ctrl+I to reopen inspector")
	}
	tester.Advance(theme.Motion.Standard + 40*time.Millisecond)
	tester.Frame()
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorTitle)) {
		t.Fatal("expected inspector title visible after reopening via Ctrl+I")
	}

	// Collapse via the inspector header chevron button.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyTooltipCollapseInspector)); err != nil {
		t.Fatalf("click inspector header collapse button failed: %v", err)
	}
	if shell.InspectorOpen() {
		t.Fatal("expected inspector header collapse button to close inspector")
	}
}

func TestInspector_ClipTrimMediaSpecsAndQuickPreprocess(t *testing.T) {
	srcDir := t.TempDir()
	vfrPath := filepath.Join(srcDir, "vfr_clip.mkv")
	if err := os.WriteFile(vfrPath, []byte("mkv"), 0o644); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var preprocessed bool
	var shell *ShellState

	pool := media.NewPool(media.PoolOptions{
		CacheDir:    t.TempDir(),
		Workers:     2,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, _ string) (media.ProbeResult, error) {
			return media.ProbeResult{
				FormatName:      "matroska,webm",
				ContainerExt:    ".mkv",
				Duration:        12 * time.Second,
				BitRate:         4_500_000,
				Width:           1920,
				Height:          1080,
				VideoCodec:      "hevc",
				PixFmt:          "yuv420p",
				AvgFrameRate:    30,
				RealFrameRate:   60,
				HasAudio:        true,
				AudioCodec:      "opus",
				AudioSampleRate: 48000,
				AudioChannels:   2,
				IsVFR:           true,
				Health:          media.HealthTranscode,
				Reasons:         []media.HealthReason{media.ReasonVFR, media.ReasonContainerUnsupported, media.ReasonCodecUnsupported},
			}, nil
		},
		PreprocessFunc: func(_ context.Context, req media.PreprocessRequest, _ func(media.PreprocessProgress)) (media.PreprocessResult, error) {
			mu.Lock()
			preprocessed = true
			mu.Unlock()
			out := filepath.Join(req.CacheDir, "vfr_cfr.mp4")
			if err := os.WriteFile(out, []byte("mp4"), 0o644); err != nil {
				return media.PreprocessResult{}, err
			}
			return media.PreprocessResult{
				OutputPath: out,
				Mode:       req.Mode,
				Encoder:    "h264_nvenc",
			}, nil
		},
		ThumbFunc: stubThumbFunc,
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})
	defer pool.Close()

	factory := newFakePlayerFactory(map[string]time.Duration{
		"vfr_clip.mkv": 12 * time.Second,
		"vfr_cfr.mp4":  12 * time.Second,
	}, true)

	shell = NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:    t.TempDir(),
			CacheDir:    t.TempDir(),
			Initial:     settings.Default(),
			InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool,
			DetectEncoder:    func(context.Context, string) string { return "h264_nvenc" },
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        factory.open,
		},
	})
	defer shell.Close()

	shell.MediaBin().ImportPaths([]string{vfrPath}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle failed: %v", err)
	}

	id := assetIDByBaseName(pool, "vfr_clip.mkv")
	shell.Timeline().AppendAsset(id)
	shell.Timeline().SetPlayhead(4 * time.Second)
	shell.Timeline().SplitAtPlayhead(time.Now(), false)

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	for _, want := range []string{
		"1920x1080",
		"30fps · VFR",
		"H.265 · yuv420p",
		"4.5 Mbps",
		"OPUS · 48kHz · 2ch",
		".mkv",
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorSectionClip),
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportReencode),
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportReasonVFR),
		"h264_nvenc",
	} {
		if !tester.HasText(want) {
			t.Fatalf("expected inspector text %q; texts=%v", want, tester.Texts())
		}
	}

	// Trigger quick preprocess directly from Inspector button.
	// Use inspector's lower button explicitly via Find/Click or inspect button position below preview area.
	prepLabel := i18n.T(i18n.LangZhCN, i18n.KeyMediaPreprocessActionCFR)
	if err := tester.Click(prepLabel); err != nil {
		t.Fatalf("click preprocess action %q failed: %v", prepLabel, err)
	}
	if err := pool.WaitPreprocessIdle(ctx); err != nil {
		t.Fatalf("WaitPreprocessIdle failed: %v", err)
	}
	mu.Lock()
	didPreprocess := preprocessed
	mu.Unlock()
	if !didPreprocess {
		t.Fatal("expected preprocess job to run")
	}
}

func TestInspector_ExportReadinessLosslessVsMismatchAndNarrowAutoCollapse(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"c1.mp4": {
			Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p",
			AvgFrameRate: 30, RealFrameRate: 30, Duration: 6 * time.Second,
			HasAudio: true, AudioCodec: "aac", AudioSampleRate: 48000, AudioChannels: 2,
			ContainerExt: ".mp4", Health: media.HealthNative,
		},
		"c2.mp4": {
			Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p",
			AvgFrameRate: 30, RealFrameRate: 30, Duration: 6 * time.Second,
			HasAudio: true, AudioCodec: "aac", AudioSampleRate: 48000, AudioChannels: 2,
			ContainerExt: ".mp4", Health: media.HealthNative,
		},
		"c3_720p.mp4": {
			Width: 1280, Height: 720, VideoCodec: "h264", PixFmt: "yuv420p",
			AvgFrameRate: 30, RealFrameRate: 30, Duration: 6 * time.Second,
			HasAudio: true, AudioCodec: "aac", AudioSampleRate: 48000, AudioChannels: 2,
			ContainerExt: ".mp4", Health: media.HealthNative,
		},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"c1.mp4":      6 * time.Second,
		"c2.mp4":      6 * time.Second,
		"c3_720p.mp4": 6 * time.Second,
	}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)

	id1 := assetIDByBaseName(pool, "c1.mp4")
	id2 := assetIDByBaseName(pool, "c2.mp4")
	id3 := assetIDByBaseName(pool, "c3_720p.mp4")

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// Empty workspace shows shortcuts card and empty export guidance.
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportEmpty)) {
		t.Fatal("expected empty export readiness message")
	}

	// Identical CFR H.264 clips qualify for lossless concat.
	shell.Timeline().AppendAsset(id1)
	shell.Timeline().AppendAsset(id2)
	tester.Frame()
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportLossless)) {
		t.Fatalf("expected lossless copy readiness; texts=%v", tester.Texts())
	}

	// Adding mismatched resolution switches export readiness to re-encode with spec mismatch reason.
	shell.Timeline().AppendAsset(id3)
	tester.Frame()
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportReencode)) {
		t.Fatal("expected standard re-encode readiness after adding 720p clip")
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportReasonSpec)) {
		t.Fatal("expected spec mismatch export reason")
	}

	// Narrow window auto-collapses inspector to preserve PreviewMinWidth, while keeping user preference true.
	tester.SetSize(800, 760)
	tester.Frame()
	tester.Advance(theme.Motion.Fast + 40*time.Millisecond)
	tester.Frame()
	if !shell.InspectorOpen() {
		t.Fatal("expected InspectorOpen preference to stay true during responsive narrow auto-collapse")
	}
	if tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorTitle)) {
		t.Fatal("expected inspector to auto-collapse on narrow window")
	}

	// Restoring normal width brings inspector back smoothly.
	tester.SetSize(1280, 760)
	tester.Frame()
	tester.Advance(theme.Motion.Standard + 40*time.Millisecond)
	tester.Frame()
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorTitle)) {
		t.Fatal("expected inspector to restore when window widens again")
	}

	// Missing source file in timeline triggers missing clip warning in Export Readiness.
	missingPath := filepath.Join(t.TempDir(), "deleted.mp4")
	pool.Restore([]media.Asset{{
		ID:      "missing-1",
		Path:    missingPath,
		Name:    "deleted.mp4",
		Status:  media.HealthError,
		ErrKind: media.ProbeErrFileNotFound,
	}})
	shell.Timeline().track.Append(timeline.ClipInput{
		AssetID:        "missing-1",
		Name:           "deleted.mp4",
		SourceDuration: 5 * time.Second,
	})
	tester.Frame()
	if !tester.HasText(i18n.Tf(i18n.LangZhCN, i18n.KeyInspectorExportMissing, 1)) {
		t.Fatalf("expected missing clip export warning; texts=%v", tester.Texts())
	}
}

func TestInspector_InlineExportSnapshotIsolationAndConcurrentEditing(t *testing.T) {
	srcDir := t.TempDir()
	sameProbe := media.ProbeResult{
		Width:           1920,
		Height:          1080,
		VideoCodec:      "h264",
		PixFmt:          "yuv420p",
		AvgFrameRate:    30,
		RealFrameRate:   30,
		HasAudio:        true,
		AudioCodec:      "aac",
		AudioSampleRate: 48000,
		AudioChannels:   2,
		ContainerExt:    ".mp4",
		Duration:        5 * time.Second,
		Health:          media.HealthNative,
	}

	var (
		mu          sync.Mutex
		capturedReq media.ExportRequest
	)
	startedCh := make(chan struct{})
	finishCh := make(chan struct{})

	shell, pool := newExportTestShell(
		t,
		settings.Default(),
		map[string]media.ProbeResult{
			"a.mp4": sameProbe,
			"b.mp4": sameProbe,
		},
		func(_ context.Context, req media.ExportRequest, onProgress func(media.ExportProgress)) (media.ExportResult, error) {
			mu.Lock()
			capturedReq = req
			mu.Unlock()
			onProgress(media.ExportProgress{
				Processed: 5 * time.Second,
				Total:     10 * time.Second,
				Speed:     8.5,
				Percent:   50,
				ETA:       1 * time.Second,
				Encoder:   "copy",
			})
			close(startedCh)
			<-finishCh
			return media.ExportResult{
				OutputPath: req.OutputPath,
				Mode:       req.Mode,
				Encoder:    "copy",
				Target:     req.Target,
				Duration:   10 * time.Second,
				FileSize:   1024 * 1024,
				Elapsed:    600 * time.Millisecond,
			}, nil
		},
		nil,
		nil,
		nil,
	)
	defer shell.Close()
	defer pool.Close()

	importTestClipAndAddToTimeline(t, shell, pool, filepath.Join(srcDir, "a.mp4"))
	importTestClipAndAddToTimeline(t, shell, pool, filepath.Join(srcDir, "b.mp4"))

	// Start playback so we can prove inline export never interrupts previewing.
	shell.Preview().Play()
	if !shell.Preview().Playing() {
		t.Fatal("expected preview playing before inline export")
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// Inspector shows lossless switch and inline Export Now button; scroll inspector into view on 760px height.
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportLosslessSw)) {
		t.Fatalf("expected lossless switch in inspector; texts=%v", tester.Texts())
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportAction)) {
		t.Fatalf("expected inline export action button; texts=%v", tester.Texts())
	}
	inspRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyInspectorTitle))
	if !ok {
		t.Fatal("expected inspector title")
	}
	tester.Scroll(inspRect.X+40, inspRect.Y+120, 0, 300)
	tester.Frame()

	// Toggle lossless copy ON directly inside the inspector.
	swInfo, ok := tester.AccessByRole(mygoui.RoleSwitch, i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportLosslessSw))
	if !ok {
		t.Fatal("expected accessible lossless switch element in inspector")
	}
	tester.ClickAt(swInfo.Bounds.X+swInfo.Bounds.W*0.5, swInfo.Bounds.Y+swInfo.Bounds.H*0.5)
	tester.Frame()
	if !shell.Export().LosslessEnabled() {
		t.Fatal("expected lossless mode enabled from inspector switch")
	}

	// Click Export Now -> runs in background without opening modal or pausing preview.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportAction)); err != nil {
		t.Fatalf("click inline export action failed: %v", err)
	}
	<-startedCh
	tester.Frame()

	if !shell.Export().Running() {
		t.Fatal("expected export running")
	}
	if shell.Export().IsOpen() {
		t.Fatal("expected export modal to stay closed during inline export")
	}
	if !shell.Preview().Playing() {
		t.Fatal("expected preview playback to continue uninterrupted during inline export")
	}

	mu.Lock()
	req := capturedReq
	mu.Unlock()
	if req.Mode != media.ExportModeLossless || len(req.Clips) != 2 {
		t.Fatalf("expected lossless request with 2 clips, got mode=%s clips=%d", req.Mode, len(req.Clips))
	}

	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportSnapshot)) {
		t.Fatalf("expected frozen snapshot notice during running export; texts=%v", tester.Texts())
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportCancel)) {
		t.Fatal("expected Stop Export button while export is running")
	}

	// Mutate timeline while export is running (delete clip 2 -> track is now 1 clip / 5s).
	clips := shell.Timeline().Clips()
	if !shell.Timeline().RemoveClipByID(clips[1].ID, time.Now(), false) {
		t.Fatal("expected RemoveClipByID to succeed during inline export")
	}
	tester.Frame()

	// Frozen running snapshot in Inspector must still display 2 clips / 00:00:10.00.
	if !tester.HasText("2 · 00:00:10.00") {
		t.Fatalf("expected frozen running export snapshot 2 · 00:00:10.00 despite timeline edit; texts=%v", tester.Texts())
	}
	if shell.Export().Open() && shell.Export().ClipCount() != 2 {
		t.Fatalf("expected modal open mid-run to preserve frozen 2-clip snapshot, got %d", shell.Export().ClipCount())
	}
	_ = shell.Export().CloseModal()

	// Let export finish cleanly.
	close(finishCh)
	waitExportUntil(t, func() bool {
		return shell.Export().Status() == ExportDone
	})
	tester.Frame()

	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyExportDoneTitle)) {
		t.Fatalf("expected ExportDoneTitle in inspector; texts=%v", tester.Texts())
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportReveal)) || !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportPlay)) {
		t.Fatal("expected inline reveal/play actions after export completion")
	}
}

func TestInspector_CardLayoutShortBeforeLongAndUnlabeledLast(t *testing.T) {
	srcDir := t.TempDir()
	vfrPath := filepath.Join(srcDir, "vfr_sample.mkv")
	if err := os.WriteFile(vfrPath, []byte("mkv"), 0o644); err != nil {
		t.Fatal(err)
	}

	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		CacheDir:    t.TempDir(),
		Workers:     1,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, _ string) (media.ProbeResult, error) {
			return media.ProbeResult{
				FormatName:      "matroska,webm",
				ContainerExt:    ".mkv",
				Duration:        12 * time.Second,
				BitRate:         4_500_000,
				Width:           1920,
				Height:          1080,
				VideoCodec:      "hevc",
				PixFmt:          "yuv420p",
				AvgFrameRate:    30,
				RealFrameRate:   60,
				HasAudio:        true,
				AudioCodec:      "opus",
				AudioSampleRate: 48000,
				AudioChannels:   2,
				IsVFR:           true,
				Health:          media.HealthTranscode,
				Reasons:         []media.HealthReason{media.ReasonVFR, media.ReasonCodecUnsupported},
			}, nil
		},
		ThumbFunc: stubThumbFunc,
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})
	defer pool.Close()

	factory := newFakePlayerFactory(map[string]time.Duration{"vfr_sample.mkv": 12 * time.Second}, true)
	shell = NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:    t.TempDir(),
			CacheDir:    t.TempDir(),
			Initial:     settings.Default(),
			InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        factory.open,
		},
	})
	defer shell.Close()

	shell.MediaBin().ImportPaths([]string{vfrPath}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	shell.Timeline().AppendAsset(assetIDByBaseName(pool, "vfr_sample.mkv"))

	pal := theme.Resolve(theme.ModeDark, true)
	tester := mygoui.NewTester(func(c *mygoui.Context) {
		mygoui.Column(c).Fill().Children(func() {
			RenderInspector(c, shell, pal, i18n.LangZhCN)
		})
	}, 260, 900)
	tester.SetLocale("zh-CN")
	tester.Frame()

	assertOrder := func(labels ...string) {
		t.Helper()
		var prevY float32 = -1
		var prev string
		for _, lbl := range labels {
			r, ok := tester.Find(lbl)
			if !ok {
				t.Fatalf("expected label %q in inspector; texts=%v", lbl, tester.Texts())
			}
			if prevY >= 0 && r.Y <= prevY {
				t.Fatalf("expected %q (y=%v) below %q (y=%v)", lbl, r.Y, prev, prevY)
			}
			prevY = r.Y
			prev = lbl
		}
	}

	// Preview card: Decode Source -> Source TC -> unlabeled filename at bottom.
	assertOrder(
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorDecodeSource),
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorSourceTime),
		"vfr_sample.mkv",
	)
	// Clip card: Duration (short) -> Trim Range -> Track Range.
	assertOrder(
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorClipDuration),
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorClipRange),
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorTrackRange),
	)
	// Media card: Refs -> Container -> Bitrate -> Resolution -> FrameRate -> Video -> Audio -> unlabeled reason bullet.
	assertOrder(
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorTimelineRefs),
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorContainer),
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorBitrate),
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorResolution),
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorFrameRate),
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorVideoCodec),
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorAudio),
		"• "+i18n.T(i18n.LangZhCN, i18n.KeyInspectorReasonVFR),
	)
	// Export card: Encoder -> Target -> Clips -> Pipeline -> Output Path -> unlabeled reencode reason -> Export Now button.
	assertOrder(
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportEncoder),
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportTarget),
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportClips),
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportMode),
		i18n.T(i18n.LangZhCN, i18n.KeyExportPathLabel),
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportReasonVFR),
		i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportAction),
	)
}

func TestInspector_InlineCompressSwitchMutualExclusivityAndExport(t *testing.T) {
	srcDir := t.TempDir()
	sameProbe := media.ProbeResult{
		Width:           1920,
		Height:          1080,
		VideoCodec:      "h264",
		PixFmt:          "yuv420p",
		AvgFrameRate:    30,
		RealFrameRate:   30,
		HasAudio:        true,
		AudioCodec:      "aac",
		AudioSampleRate: 48000,
		AudioChannels:   2,
		ContainerExt:    ".mp4",
		Duration:        5 * time.Second,
		Health:          media.HealthNative,
	}

	var (
		mu          sync.Mutex
		capturedReq media.ExportRequest
	)
	doneCh := make(chan struct{}, 1)
	shell, pool := newExportTestShell(
		t,
		settings.Default(),
		map[string]media.ProbeResult{"a.mp4": sameProbe},
		func(_ context.Context, req media.ExportRequest, _ func(media.ExportProgress)) (media.ExportResult, error) {
			mu.Lock()
			capturedReq = req
			mu.Unlock()
			close(doneCh)
			return media.ExportResult{
				OutputPath: req.OutputPath,
				Mode:       req.Mode,
				Encoder:    "libx264",
				Target:     req.Target,
				Duration:   5 * time.Second,
				FileSize:   400 * 1024,
				Elapsed:    300 * time.Millisecond,
				Compressed: req.Compress,
			}, nil
		},
		nil,
		nil,
		nil,
	)
	defer shell.Close()
	defer pool.Close()

	importTestClipAndAddToTimeline(t, shell, pool, filepath.Join(srcDir, "a.mp4"))

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	inspRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyInspectorTitle))
	if !ok {
		t.Fatal("expected inspector title")
	}
	tester.Scroll(inspRect.X+40, inspRect.Y+120, 0, 300)
	tester.Frame()

	// Enable lossless first, then click the inspector compress switch -> lossless disables, compress enables.
	if !shell.Export().SetLossless(true) {
		t.Fatal("expected SetLossless(true) to succeed")
	}
	tester.Frame()

	compSw, ok := tester.AccessByRole(mygoui.RoleSwitch, i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportCompressSw))
	if !ok {
		t.Fatalf("expected accessible compress switch in inspector; texts=%v", tester.Texts())
	}
	tester.ClickAt(compSw.Bounds.X+compSw.Bounds.W*0.5, compSw.Bounds.Y+compSw.Bounds.H*0.5)
	tester.Frame()

	if !shell.Export().CompressEnabled() || shell.Export().LosslessEnabled() {
		t.Fatalf("expected compress=true lossless=false, got compress=%v lossless=%v", shell.Export().CompressEnabled(), shell.Export().LosslessEnabled())
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportCompress)) {
		t.Fatal("expected inspector mode label to reflect compressed preset")
	}

	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportAction)); err != nil {
		t.Fatalf("click inline export action failed: %v", err)
	}
	<-doneCh
	waitExportUntil(t, func() bool { return shell.Export().Status() == ExportDone })

	mu.Lock()
	req := capturedReq
	mu.Unlock()
	if req.Mode != media.ExportModeReencode || !req.Compress {
		t.Fatalf("expected inline export request Mode=reencode Compress=true, got mode=%s compress=%v", req.Mode, req.Compress)
	}
}

func TestInspector_InlineCancelRequiresConfirmation(t *testing.T) {
	srcDir := t.TempDir()
	probe := media.ProbeResult{
		Width:           1920,
		Height:          1080,
		VideoCodec:      "h264",
		PixFmt:          "yuv420p",
		AvgFrameRate:    30,
		RealFrameRate:   30,
		HasAudio:        true,
		AudioCodec:      "aac",
		AudioSampleRate: 48000,
		AudioChannels:   2,
		ContainerExt:    ".mp4",
		Duration:        5 * time.Second,
		Health:          media.HealthNative,
	}

	startedCh := make(chan struct{})
	shell, pool := newExportTestShell(
		t,
		settings.Default(),
		map[string]media.ProbeResult{"a.mp4": probe},
		func(ctx context.Context, _ media.ExportRequest, _ func(media.ExportProgress)) (media.ExportResult, error) {
			close(startedCh)
			<-ctx.Done()
			return media.ExportResult{}, ctx.Err()
		},
		nil,
		nil,
		nil,
	)
	defer shell.Close()
	defer pool.Close()

	importTestClipAndAddToTimeline(t, shell, pool, filepath.Join(srcDir, "a.mp4"))

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	inspRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyInspectorTitle))
	if !ok {
		t.Fatal("expected inspector title")
	}
	tester.Scroll(inspRect.X+40, inspRect.Y+120, 0, 300)
	tester.Frame()

	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportAction)); err != nil {
		t.Fatalf("click inline export start failed: %v", err)
	}
	<-startedCh
	tester.Frame()

	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportCancel)); err != nil {
		t.Fatalf("click inline cancel failed: %v", err)
	}
	tester.Frame()
	if !shell.Export().Running() || !shell.Export().CancelConfirmOpen() {
		t.Fatalf("expected inline stop button to open confirmation modal while export stays running")
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyExportConfirmCancelTitle)) {
		t.Fatalf("expected confirmation modal title; texts=%v", tester.Texts())
	}

	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyExportConfirmCloseContinue)); err != nil {
		t.Fatalf("click Keep Exporting failed: %v", err)
	}
	tester.Frame()
	if !shell.Export().Running() || shell.Export().CancelConfirmOpen() {
		t.Fatal("expected export to continue running after keeping export")
	}

	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyInspectorExportCancel)); err != nil {
		t.Fatalf("click inline cancel second time failed: %v", err)
	}
	tester.Frame()
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyExportConfirmCancelAction)); err != nil {
		t.Fatalf("click Confirm Stop Export failed: %v", err)
	}
	waitExportUntil(t, func() bool {
		return shell.Export().Status() == ExportCanceled
	})
	tester.Frame()
	if shell.Export().CancelConfirmOpen() {
		t.Fatal("expected CancelConfirmOpen false after export canceled")
	}
}
