package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/settings"
)

func waitExportUntil(t *testing.T, pred func() bool) {
	t.Helper()
	const timeout = 2 * time.Second
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if pred() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for export condition", timeout)
}

func newExportTestShell(
	t *testing.T,
	initialSettings settings.Settings,
	probes map[string]media.ProbeResult,
	runExport func(ctx context.Context, req media.ExportRequest, onProgress func(media.ExportProgress)) (media.ExportResult, error),
	revealFile func(path string) error,
	playFile func(path string) error,
	onForceClose func(),
) (*ShellState, *media.Pool) {
	t.Helper()
	dataRoot := t.TempDir()
	cacheDir := filepath.Join(dataRoot, "cache")
	settingsPath := settings.FilePath(dataRoot)

	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		CacheDir: cacheDir,
		Workers:  1,
		GetBinaries: func() media.Binaries {
			return media.Binaries{FFmpeg: `C:\ffmpeg\ffmpeg.exe`, FFprobe: `C:\ffmpeg\ffprobe.exe`}
		},
		ProbeFunc: func(_ context.Context, _, filePath string) (media.ProbeResult, error) {
			if p, ok := probes[filepath.Base(filePath)]; ok {
				return p, nil
			}
			return media.ProbeResult{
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
				Duration:        5 * time.Second,
				Health:          media.HealthNative,
			}, nil
		},
		ThumbFunc: func(_ context.Context, _, _, _ string, _ time.Duration) (string, error) {
			return "", nil
		},
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})

	shell = NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			AppVersion:   "0.1.0",
			DataRoot:     dataRoot,
			CacheDir:     cacheDir,
			SettingsPath: settingsPath,
			Initial:      initialSettings,
			InitialBins:  media.Binaries{FFmpeg: `C:\ffmpeg\ffmpeg.exe`, FFprobe: `C:\ffmpeg\ffprobe.exe`},
		},
		Media: ShellMediaHooks{
			Pool:             pool,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
			RunExport:        runExport,
		},
		Dialogs: ShellDialogs{
			RevealFile: revealFile,
			PlayFile:   playFile,
		},
		Window: ShellWindowHooks{
			OnForceClose: onForceClose,
		},
	})
	return shell, pool
}

func importTestClipAndAddToTimeline(t *testing.T, shell *ShellState, pool *media.Pool, filePath string) {
	t.Helper()
	if err := os.WriteFile(filePath, []byte("video-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	summary := shell.MediaBin().ImportPaths([]string{filePath}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if len(summary.AddedIDs) == 0 {
		t.Fatal("expected imported asset ID in summary")
	}
	if !shell.Timeline().AppendAsset(summary.AddedIDs[0]) {
		t.Fatalf("failed to append asset %q to timeline", filePath)
	}
}

func TestExportUI_OpenToolbarAndCtrlE_DefaultPathAndPreviewPause(t *testing.T) {
	srcDir := t.TempDir()
	lastDir := t.TempDir()
	clipPath := filepath.Join(srcDir, "intro.mp4")

	shell, pool := newExportTestShell(t, settings.Default(), nil, nil, nil, nil, nil)
	defer shell.Close()
	defer pool.Close()

	importTestClipAndAddToTimeline(t, shell, pool, clipPath)
	shell.Preview().Play()
	if !shell.Preview().Playing() {
		t.Fatal("expected preview playing before export opens")
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyTimelineExport)); err != nil {
		t.Fatalf("click Export button failed: %v", err)
	}
	if !shell.Export().IsOpen() {
		t.Fatal("expected export modal open after clicking toolbar Export")
	}
	if shell.Preview().Playing() {
		t.Fatal("expected preview paused when export modal opens")
	}

	todayTag := time.Now().Format("20060102")
	wantFirst := filepath.Join(srcDir, fmt.Sprintf("tinycut_%s_01.mp4", todayTag))
	if got := shell.Export().OutputPath(); got != wantFirst {
		t.Fatalf("default export path = %q, want %q", got, wantFirst)
	}

	// Simulate existing file on disk and reopen via Ctrl+E -> auto-increments to _02.
	if err := os.WriteFile(wantFirst, []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !shell.Export().CloseModal() {
		t.Fatal("expected idle export modal to close")
	}
	tester.Frame()

	tester.Key(mygoui.Ctrl, mygoui.KeyE)
	if !shell.Export().IsOpen() {
		t.Fatal("expected Ctrl+E to open export modal")
	}
	wantSecond := filepath.Join(srcDir, fmt.Sprintf("tinycut_%s_02.mp4", todayTag))
	if got := shell.Export().OutputPath(); got != wantSecond {
		t.Fatalf("incremented export path = %q, want %q", got, wantSecond)
	}

	if got := ResolveDefaultExportDir(settings.ExportDirLast, lastDir, clipPath, dataDirFallback(t)); got != lastDir {
		t.Fatalf("ResolveDefaultExportDir(ExportDirLast) = %q, want %q", got, lastDir)
	}

	// BrowseOutputPath updates output path and enforces .mp4 extension.
	customOut := filepath.Join(lastDir, "custom_render")
	shell.SetPickSavePath(func(defaultPath string) (string, error) {
		if defaultPath != wantSecond {
			t.Errorf("BrowseOutputPath passed defaultPath=%q, want %q", defaultPath, wantSecond)
		}
		return customOut, nil
	})
	tester.Frame()
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyExportBrowse)); err != nil {
		t.Fatalf("click Browse failed: %v", err)
	}
	waitExportUntil(t, func() bool {
		return shell.Export().OutputPath() == customOut+".mp4"
	})

	shell.Export().SetOutputPath(filepath.Join(lastDir, "renamed.mov"))
	if got := shell.Export().OutputPath(); got != filepath.Join(lastDir, "renamed.mov.mp4") {
		t.Fatalf("expected non-mp4 extension normalized to .mp4, got %q", got)
	}
}

func dataDirFallback(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

func TestExportUI_LosslessVisibilityAndKeyframeSnapHint(t *testing.T) {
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
		Duration:        4 * time.Second,
		Health:          media.HealthNative,
	}
	mixedProbe := media.ProbeResult{
		Width:         1280,
		Height:        720,
		VideoCodec:    "h264",
		PixFmt:        "yuv420p",
		AvgFrameRate:  28,
		RealFrameRate: 60,
		HasAudio:      false,
		Duration:      4 * time.Second,
		IsVFR:         true,
		Health:        media.HealthTranscode,
	}

	shell, pool := newExportTestShell(t, settings.Default(), map[string]media.ProbeResult{
		"a.mp4":     sameProbe,
		"b.mp4":     sameProbe,
		"mixed.mp4": mixedProbe,
	}, nil, nil, nil, nil)
	defer shell.Close()
	defer pool.Close()

	importTestClipAndAddToTimeline(t, shell, pool, filepath.Join(srcDir, "a.mp4"))
	importTestClipAndAddToTimeline(t, shell, pool, filepath.Join(srcDir, "b.mp4"))

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	tester.Key(mygoui.Ctrl, mygoui.KeyE)
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyExportLosslessLabel)) {
		t.Fatalf("expected lossless toggle for identical CFR H.264 clips; texts=%v", tester.Texts())
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyExportLosslessHint)) {
		t.Fatal("expected keyframe-snapped lossless hint")
	}
	if !shell.Export().SetLossless(true) {
		t.Fatal("expected SetLossless(true) to succeed when eligible")
	}
	tester.Frame()
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyExportFormatLossless)) {
		t.Fatal("expected lossless output format badge when lossless toggled on")
	}
	if !shell.Export().CloseModal() {
		t.Fatal("expected modal close")
	}

	// Add mismatched VFR clip -> lossless toggle disappears and cannot be enabled.
	importTestClipAndAddToTimeline(t, shell, pool, filepath.Join(srcDir, "mixed.mp4"))
	tester.Frame()
	tester.Key(mygoui.Ctrl, mygoui.KeyE)
	if tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyExportLosslessLabel)) {
		t.Fatal("lossless toggle must be hidden when timeline contains VFR/mismatched clips")
	}
	if shell.Export().SetLossless(true) {
		t.Fatal("SetLossless(true) must fail when ineligible")
	}
}

func TestExportUI_ProgressCompletionRevealPlayAndLastDirPersistence(t *testing.T) {
	srcDir := t.TempDir()
	var (
		mu          sync.Mutex
		revealCalls []string
		playCalls   []string
	)
	startedCh := make(chan struct{})
	finishCh := make(chan struct{})

	st := settings.Default()
	st.AfterExport = settings.AfterExportReveal

	var shell *ShellState
	var pool *media.Pool
	shell, pool = newExportTestShell(
		t,
		st,
		nil,
		func(_ context.Context, req media.ExportRequest, onProgress func(media.ExportProgress)) (media.ExportResult, error) {
			onProgress(media.ExportProgress{
				Processed: 2500 * time.Millisecond,
				Total:     5 * time.Second,
				Speed:     9.2,
				Percent:   50,
				ETA:       4 * time.Second,
				Encoder:   "h264_nvenc",
			})
			close(startedCh)
			<-finishCh
			return media.ExportResult{
				OutputPath: req.OutputPath,
				Mode:       req.Mode,
				Encoder:    "h264_nvenc",
				Target:     req.Target,
				Duration:   5 * time.Second,
				FileSize:   2048 * 1024,
				Elapsed:    1200 * time.Millisecond,
			}, nil
		},
		func(path string) error {
			mu.Lock()
			revealCalls = append(revealCalls, path)
			mu.Unlock()
			return nil
		},
		func(path string) error {
			mu.Lock()
			playCalls = append(playCalls, path)
			mu.Unlock()
			return nil
		},
		nil,
	)
	defer shell.Close()
	defer pool.Close()

	importTestClipAndAddToTimeline(t, shell, pool, filepath.Join(srcDir, "clip.mp4"))
	if err := shell.SaveProjectToPath(filepath.Join(t.TempDir(), "clean.tinycut.json")); err != nil {
		t.Fatal(err)
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	tester.Key(mygoui.Ctrl, mygoui.KeyE)
	outPath := shell.Export().OutputPath()

	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyExportStart)); err != nil {
		t.Fatalf("click Start Export failed: %v", err)
	}
	<-startedCh
	tester.Frame()

	if !tester.HasText("h264_nvenc") {
		t.Fatalf("expected active encoder badge during export; texts=%v", tester.Texts())
	}
	if !tester.HasText("50.0%") {
		t.Fatalf("expected tabular percentage 50.0%% during export; texts=%v", tester.Texts())
	}
	if !tester.HasText("9.2x") || !tester.HasText("00:04") {
		t.Fatalf("expected speed 9.2x and ETA 00:04 during export; texts=%v", tester.Texts())
	}
	if shell.Export().CloseModal() {
		t.Fatal("modal must not close while export is running")
	}

	close(finishCh)
	waitExportUntil(t, func() bool {
		return shell.Export().Status() == ExportDone
	})
	tester.Frame()

	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyExportDoneTitle)) {
		t.Fatalf("expected completion title; texts=%v", tester.Texts())
	}
	mu.Lock()
	if len(revealCalls) != 1 || revealCalls[0] != outPath {
		t.Fatalf("expected AfterExportReveal to call RevealFile once with %q, got %v", outPath, revealCalls)
	}
	mu.Unlock()

	persisted, err := settings.Load(shell.env.settingsPath)
	if err != nil {
		t.Fatalf("reload settings: %v", err)
	}
	if persisted.LastExportDir != filepath.Dir(outPath) {
		t.Fatalf("expected LastExportDir %q persisted, got %q", filepath.Dir(outPath), persisted.LastExportDir)
	}

	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyExportPlay)); err != nil {
		t.Fatalf("click Play Now failed: %v", err)
	}
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyExportReveal)); err != nil {
		t.Fatalf("click Reveal failed: %v", err)
	}

	mu.Lock()
	if len(playCalls) != 1 || playCalls[0] != outPath {
		t.Fatalf("expected PlayFile called with %q, got %v", outPath, playCalls)
	}
	if len(revealCalls) != 2 {
		t.Fatalf("expected RevealFile called twice total, got %v", revealCalls)
	}
	mu.Unlock()
}

func TestExportUI_CancelAndFailureLogDrawer(t *testing.T) {
	srcDir := t.TempDir()
	var modeFail bool
	var mu sync.Mutex
	startedCh := make(chan struct{})

	shell, pool := newExportTestShell(
		t,
		settings.Default(),
		nil,
		func(ctx context.Context, _ media.ExportRequest, _ func(media.ExportProgress)) (media.ExportResult, error) {
			mu.Lock()
			fail := modeFail
			mu.Unlock()
			if fail {
				return media.ExportResult{}, &media.ExportError{
					Mode:    media.ExportModeReencode,
					Encoder: "libx264",
					RawLog:  "ffmpeg.exe -i clip.mp4\nstderr:\nSimulated encoder crash",
					Err:     errors.New("exit status 1"),
				}
			}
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

	importTestClipAndAddToTimeline(t, shell, pool, filepath.Join(srcDir, "clip.mp4"))
	if err := shell.SaveProjectToPath(filepath.Join(t.TempDir(), "clean.tinycut.json")); err != nil {
		t.Fatal(err)
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	tester.Key(mygoui.Ctrl, mygoui.KeyE)
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyExportStart)); err != nil {
		t.Fatal(err)
	}
	<-startedCh
	tester.Frame()

	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyExportCancelRunning)); err != nil {
		t.Fatalf("click Cancel Export failed: %v", err)
	}
	waitExportUntil(t, func() bool {
		return shell.Export().Status() == ExportCanceled
	})
	tester.Frame()
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyExportCanceledTitle)) {
		t.Fatalf("expected ExportCanceledTitle; texts=%v", tester.Texts())
	}

	// Switch mock to fail with raw log and retry from canceled state.
	mu.Lock()
	modeFail = true
	mu.Unlock()
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyExportStart)); err != nil {
		t.Fatalf("click Start after cancel failed: %v", err)
	}
	waitExportUntil(t, func() bool {
		return shell.Export().Status() == ExportFailed
	})
	tester.Frame()
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyExportFailedTitle)) {
		t.Fatalf("expected ExportFailedTitle; texts=%v", tester.Texts())
	}
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaShowLog)); err != nil {
		t.Fatalf("click Show Log failed: %v", err)
	}
	if !tester.HasText("Simulated encoder crash") {
		t.Fatalf("expected raw FFmpeg failure log expanded; texts=%v", tester.Texts())
	}
}

func TestExportUI_WindowCloseConfirmGuard(t *testing.T) {
	srcDir := t.TempDir()
	startedCh := make(chan struct{})
	forceClosedCh := make(chan struct{})

	shell, pool := newExportTestShell(
		t,
		settings.Default(),
		nil,
		func(ctx context.Context, _ media.ExportRequest, _ func(media.ExportProgress)) (media.ExportResult, error) {
			select {
			case <-startedCh:
			default:
				close(startedCh)
			}
			<-ctx.Done()
			return media.ExportResult{}, ctx.Err()
		},
		nil,
		nil,
		func() {
			close(forceClosedCh)
		},
	)
	defer shell.Close()
	defer pool.Close()

	importTestClipAndAddToTimeline(t, shell, pool, filepath.Join(srcDir, "clip.mp4"))
	if err := shell.SaveProjectToPath(filepath.Join(t.TempDir(), "clean.tinycut.json")); err != nil {
		t.Fatal(err)
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// Idle window closes immediately.
	if !shell.RequestWindowClose() {
		t.Fatal("expected RequestWindowClose to allow immediate close when idle")
	}

	tester.Key(mygoui.Ctrl, mygoui.KeyE)
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyExportStart)); err != nil {
		t.Fatal(err)
	}
	<-startedCh
	tester.Frame()

	if shell.RequestWindowClose() {
		t.Fatal("expected RequestWindowClose to block close while export is running")
	}
	tester.Frame()
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyExportConfirmCloseTitle)) {
		t.Fatalf("expected window-close confirmation modal; texts=%v", tester.Texts())
	}

	// Keep Exporting dismisses confirm modal and keeps export alive.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyExportConfirmCloseContinue)); err != nil {
		t.Fatal(err)
	}
	if !shell.Export().Running() || shell.ExportCloseConfirmOpen() {
		t.Fatal("expected export to continue running after Keep Exporting")
	}

	// Request close again and confirm Cancel Export & Exit.
	if shell.RequestWindowClose() {
		t.Fatal("expected RequestWindowClose to re-open confirmation")
	}
	tester.Frame()
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyExportConfirmCloseExit)); err != nil {
		t.Fatal(err)
	}

	select {
	case <-forceClosedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for forced window close after confirming export exit")
	}
	if strings.TrimSpace(shell.Export().OutputPath()) == "" {
		t.Fatal("unexpected empty output path")
	}
}

func TestExportUI_ProjectTargetFPSSyncsToolbarPoolAndExportModal(t *testing.T) {
	srcDir := t.TempDir()
	probe30 := media.ProbeResult{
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
		Duration:        4 * time.Second,
		Health:          media.HealthNative,
	}

	shell, pool := newExportTestShell(t, settings.Default(), map[string]media.ProbeResult{
		"a.mp4": probe30,
	}, nil, nil, nil, nil)
	defer shell.Close()
	defer pool.Close()

	importTestClipAndAddToTimeline(t, shell, pool, filepath.Join(srcDir, "a.mp4"))

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// 1. Select 60fps from the timeline toolbar target-FPS popover.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyTargetFPSBadgeAuto)); err != nil {
		t.Fatalf("click toolbar target FPS trigger failed: %v", err)
	}
	if err := tester.Click("60fps"); err != nil {
		t.Fatalf("select 60fps from toolbar popover failed: %v", err)
	}
	if shell.TargetFPS() != 60 || pool.TargetFPS() != 60 {
		t.Fatalf("expected shared targetFPS=60, got shell=%d pool=%d", shell.TargetFPS(), pool.TargetFPS())
	}
	if !pool.Snapshot()[0].NeedsUnify {
		t.Fatal("expected 30fps pool asset flagged NeedsUnify under 60fps project target")
	}

	// 2. Open export modal -> inherits 60fps target and hides lossless toggle (30fps != 60fps).
	tester.Key(mygoui.Ctrl, mygoui.KeyE)
	if shell.Export().Target().FPS != 60 {
		t.Fatalf("expected export target FPS=60, got %v", shell.Export().Target().FPS)
	}
	if tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyExportLosslessLabel)) {
		t.Fatal("expected lossless switch hidden when target FPS overrides clip FPS")
	}

	// 3. Switch back to 30fps inside the export modal -> propagates to pool and re-enables lossless switch.
	if err := tester.Click("30fps"); err != nil {
		t.Fatalf("click 30fps in export modal failed: %v", err)
	}
	if shell.TargetFPS() != 30 || pool.TargetFPS() != 30 || shell.Export().Target().FPS != 30 {
		t.Fatalf("expected synced targetFPS=30, got shell=%d pool=%d export=%v", shell.TargetFPS(), pool.TargetFPS(), shell.Export().Target().FPS)
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyExportLosslessLabel)) {
		t.Fatal("expected lossless switch enabled when target FPS matches 30fps clip")
	}
	if pool.Snapshot()[0].NeedsUnify {
		t.Fatal("expected 30fps asset no longer flagged NeedsUnify under 30fps target")
	}
}
