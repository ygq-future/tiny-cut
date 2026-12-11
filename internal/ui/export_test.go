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
	"tiny-cut/internal/project"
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
	st.ClearCacheOnExit = true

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
	if !shell.ShouldClearCacheOnExit() {
		t.Fatal("untitled workspace should follow the enabled global cache cleanup switch")
	}
	projPath := filepath.Join(t.TempDir(), "clean.tinycut.json")
	if err := shell.SaveProjectToPath(projPath); err != nil {
		t.Fatal(err)
	}
	if shell.ShouldClearCacheOnExit() {
		t.Fatal("newly saved project should keep its cache by default")
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyProjectCacheKeepOnExit)); err != nil {
		t.Fatalf("click project cache keep toggle failed: %v", err)
	}
	if !shell.ShouldClearCacheOnExit() || !shell.project.ClearCacheOnExit() {
		t.Fatal("expected title bar toggle to enable cache cleanup for the project")
	}
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyProjectCacheClearOnExit)); err != nil {
		t.Fatalf("click project cache clear toggle failed: %v", err)
	}
	if shell.ShouldClearCacheOnExit() || shell.project.ClearCacheOnExit() {
		t.Fatal("expected title bar toggle to keep the project cache again")
	}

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

	waitExportUntil(t, func() bool {
		doc, err := project.Load(projPath)
		return err == nil && doc.ExportCount == 1 && !doc.ClearsCacheOnExit()
	})
	if shell.project.ExportCount() != 1 || shell.project.ClearCacheOnExit() {
		t.Fatalf("expected project to record one export and retain cache, got count=%d clear=%v", shell.project.ExportCount(), shell.project.ClearCacheOnExit())
	}
	if shell.ShouldClearCacheOnExit() {
		t.Fatal("successful export must keep the project cache despite the global cleanup switch")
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
	tester.Frame()
	if !shell.Export().Running() || !shell.Export().CancelConfirmOpen() {
		t.Fatalf("expected cancel confirmation dialog while export remains running (running=%v confirm=%v)",
			shell.Export().Running(), shell.Export().CancelConfirmOpen())
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyExportConfirmCancelTitle)) {
		t.Fatalf("expected KeyExportConfirmCancelTitle; texts=%v", tester.Texts())
	}

	// Dismissing confirmation keeps the export running.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyExportConfirmCloseContinue)); err != nil {
		t.Fatalf("click Keep Exporting failed: %v", err)
	}
	tester.Frame()
	if !shell.Export().Running() || shell.Export().CancelConfirmOpen() {
		t.Fatalf("expected export to continue running after dismissing confirm (running=%v confirm=%v)",
			shell.Export().Running(), shell.Export().CancelConfirmOpen())
	}

	// Re-open cancel confirmation and confirm termination.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyExportCancelRunning)); err != nil {
		t.Fatalf("click Cancel Export second time failed: %v", err)
	}
	tester.Frame()
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyExportConfirmCancelAction)); err != nil {
		t.Fatalf("click Confirm Stop Export failed: %v", err)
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

func TestExport_SeamlessPreprocessHandoffProgressAndCancel(t *testing.T) {
	srcDir := t.TempDir()
	dataRoot := t.TempDir()
	cacheDir := filepath.Join(dataRoot, "cache")
	rawPath := filepath.Join(srcDir, "raw_ts.ts")
	if err := os.WriteFile(rawPath, []byte("ts-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	remuxOut := filepath.Join(cacheDir, "preprocessed", "raw_ts_remux.mp4")

	prepHalfway := make(chan struct{})
	allowPrepFinish := make(chan struct{})

	var (
		mu                 sync.Mutex
		exportStartedPaths []string
		exportCalled       bool
		taskbarFractions   []float64
	)
	exportRelease := make(chan struct{})
	exportEntered := make(chan struct{})

	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		CacheDir: cacheDir,
		Workers:  1,
		GetBinaries: func() media.Binaries {
			return media.Binaries{FFmpeg: `C:\ffmpeg\ffmpeg.exe`, FFprobe: `C:\ffmpeg\ffprobe.exe`}
		},
		ProbeFunc: func(_ context.Context, _, filePath string) (media.ProbeResult, error) {
			if filePath == remuxOut {
				return media.ProbeResult{
					Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p",
					AvgFrameRate: 30, RealFrameRate: 30, HasAudio: true, AudioCodec: "aac",
					AudioSampleRate: 48000, AudioChannels: 2, Duration: 10 * time.Second,
					Health: media.HealthNative,
				}, nil
			}
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p",
				AvgFrameRate: 30, RealFrameRate: 30, HasAudio: true, AudioCodec: "aac",
				AudioSampleRate: 48000, AudioChannels: 2, Duration: 10 * time.Second,
				Health: media.HealthRemux,
			}, nil
		},
		ThumbFunc: func(_ context.Context, _, _, _ string, _ time.Duration) (string, error) { return "", nil },
		PreprocessFunc: func(ctx context.Context, _ media.PreprocessRequest, onProgress func(media.PreprocessProgress)) (media.PreprocessResult, error) {
			onProgress(media.PreprocessProgress{
				Processed: 6 * time.Second, Total: 10 * time.Second, Speed: 8.0, Percent: 60,
			})
			select {
			case <-prepHalfway:
			default:
				close(prepHalfway)
			}
			select {
			case <-allowPrepFinish:
			case <-ctx.Done():
				return media.PreprocessResult{}, ctx.Err()
			}
			if err := os.MkdirAll(filepath.Dir(remuxOut), 0o755); err != nil {
				return media.PreprocessResult{}, err
			}
			if err := os.WriteFile(remuxOut, []byte("mp4-remuxed"), 0o644); err != nil {
				return media.PreprocessResult{}, err
			}
			onProgress(media.PreprocessProgress{
				Processed: 10 * time.Second, Total: 10 * time.Second, Speed: 8.0, Percent: 100, Done: true,
			})
			return media.PreprocessResult{OutputPath: remuxOut, Mode: media.PreprocessRemux, Encoder: "copy"}, nil
		},
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})
	defer pool.Close()

	shell = NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			AppVersion: "0.1.0", DataRoot: dataRoot, CacheDir: cacheDir,
			SettingsPath: settings.FilePath(dataRoot), Initial: settings.Default(),
			InitialBins: media.Binaries{FFmpeg: `C:\ffmpeg\ffmpeg.exe`, FFprobe: `C:\ffmpeg\ffprobe.exe`},
		},
		Media: ShellMediaHooks{
			Pool: pool, DetectEncoder: stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract, WaveformExtract: stubWaveformExtract,
			OpenVideo: stubPreviewOpener,
			RunExport: func(ctx context.Context, req media.ExportRequest, onProgress func(media.ExportProgress)) (media.ExportResult, error) {
				mu.Lock()
				exportCalled = true
				for _, c := range req.Clips {
					exportStartedPaths = append(exportStartedPaths, c.Path)
				}
				mu.Unlock()
				select {
				case <-exportEntered:
				default:
					close(exportEntered)
				}
				onProgress(media.ExportProgress{
					Processed: 5 * time.Second, Total: 10 * time.Second, Speed: 2.0, Percent: 50, Encoder: "libx264",
				})
				select {
				case <-exportRelease:
				case <-ctx.Done():
					return media.ExportResult{}, ctx.Err()
				}
				return media.ExportResult{OutputPath: req.OutputPath, Mode: req.Mode, Encoder: "libx264", Duration: 10 * time.Second, FileSize: 2048}, nil
			},
		},
	})
	defer shell.Close()

	shell.Export().SetTaskbarProgress(func(active bool, frac float64) {
		if active && frac > 0 {
			mu.Lock()
			taskbarFractions = append(taskbarFractions, frac)
			mu.Unlock()
		}
	})

	importTestClipAndAddToTimeline(t, shell, pool, rawPath)
	assetID := pool.Snapshot()[0].ID
	if !pool.PreprocessAsset(assetID) {
		t.Fatal("expected PreprocessAsset to enqueue remux job")
	}
	<-prepHalfway

	// Open export modal and start while preprocessing is at 60%.
	tester := mygoui.NewTester(func(c *mygoui.Context) { RenderShell(c, shell) }, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	if !shell.Export().Open() {
		t.Fatal("expected Export().Open() to succeed")
	}
	if !shell.Export().Start(mygoui.Services{}) {
		t.Fatal("expected Export().Start() to succeed while preprocessing is active")
	}

	// Export must immediately attach to preprocessing progress (60% * 0.20 = 12%) without starting RunExport yet.
	waitExportUntil(t, func() bool {
		return shell.Export().Stage() == ExportStagePreprocess && shell.Export().Progress().Percent >= 11.9
	})
	mu.Lock()
	calledEarly := exportCalled
	mu.Unlock()
	if calledEarly {
		t.Fatal("expected RunExport to wait until active preprocessing finishes")
	}
	tester.Frame()
	if !tester.HasText(i18n.Tf(i18n.LangZhCN, i18n.KeyExportPreprocessLabel, 1, 1)) {
		t.Fatalf("expected export modal to show preprocess stage label; texts=%v", tester.Texts())
	}

	// Allow preprocessing to finish -> export must seamlessly hand off using remuxOut and monotonic progress.
	close(allowPrepFinish)
	select {
	case <-exportEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for RunExport after preprocessing completed")
	}

	// During RunExport at 50%, combined progress must be 20% + 50%*80% = 60%.
	waitExportUntil(t, func() bool {
		return shell.Export().Stage() == ExportStageExport && shell.Export().Progress().Percent >= 59.9
	})
	close(exportRelease)
	waitExportUntil(t, func() bool { return shell.Export().Status() == ExportDone })

	mu.Lock()
	gotPaths := append([]string(nil), exportStartedPaths...)
	fracs := append([]float64(nil), taskbarFractions...)
	mu.Unlock()
	if len(gotPaths) != 1 || gotPaths[0] != remuxOut {
		t.Fatalf("expected RunExport to receive freshly preprocessed path %q, got %v", remuxOut, gotPaths)
	}
	for i := 1; i < len(fracs); i++ {
		if fracs[i]+1e-6 < fracs[i-1] {
			t.Fatalf("expected monotonic taskbar progress across preprocess->export handoff, got %v", fracs)
		}
	}
}

func TestExport_CancelDuringPreprocessWaitLeavesPreprocessAliveAndFallbackOnFailure(t *testing.T) {
	srcDir := t.TempDir()
	dataRoot := t.TempDir()
	cacheDir := filepath.Join(dataRoot, "cache")
	rawPath := filepath.Join(srcDir, "vfr.mp4")
	unrelatedPath := filepath.Join(srcDir, "other.ts")
	if err := os.WriteFile(rawPath, []byte("vfr-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unrelatedPath, []byte("other-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	prepEntered := make(chan struct{})
	releasePrep := make(chan struct{})
	var failPrep sync.Once
	var exportPaths []string
	var exportMu sync.Mutex

	pool := media.NewPool(media.PoolOptions{
		CacheDir: cacheDir,
		Workers:  1,
		GetBinaries: func() media.Binaries {
			return media.Binaries{FFmpeg: `C:\ffmpeg\ffmpeg.exe`, FFprobe: `C:\ffmpeg\ffprobe.exe`}
		},
		ProbeFunc: func(_ context.Context, _, _ string) (media.ProbeResult, error) {
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p",
				AvgFrameRate: 30, RealFrameRate: 30, HasAudio: true, AudioCodec: "aac",
				AudioSampleRate: 48000, AudioChannels: 2, Duration: 6 * time.Second,
				Health: media.HealthTranscode, IsVFR: true,
			}, nil
		},
		ThumbFunc: func(_ context.Context, _, _, _ string, _ time.Duration) (string, error) { return "", nil },
		PreprocessFunc: func(ctx context.Context, _ media.PreprocessRequest, onProgress func(media.PreprocessProgress)) (media.PreprocessResult, error) {
			onProgress(media.PreprocessProgress{Processed: 2 * time.Second, Total: 6 * time.Second, Percent: 33})
			failPrep.Do(func() { close(prepEntered) })
			select {
			case <-releasePrep:
				return media.PreprocessResult{}, errors.New("simulated preprocess failure")
			case <-ctx.Done():
				return media.PreprocessResult{}, ctx.Err()
			}
		},
	})
	defer pool.Close()

	shell := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			AppVersion: "0.1.0", DataRoot: dataRoot, CacheDir: cacheDir,
			SettingsPath: settings.FilePath(dataRoot), Initial: settings.Default(),
			InitialBins: media.Binaries{FFmpeg: `C:\ffmpeg\ffmpeg.exe`, FFprobe: `C:\ffmpeg\ffprobe.exe`},
		},
		Media: ShellMediaHooks{
			Pool: pool, DetectEncoder: stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract, WaveformExtract: stubWaveformExtract,
			OpenVideo: stubPreviewOpener,
			RunExport: func(_ context.Context, req media.ExportRequest, _ func(media.ExportProgress)) (media.ExportResult, error) {
				exportMu.Lock()
				for _, c := range req.Clips {
					exportPaths = append(exportPaths, c.Path)
				}
				exportMu.Unlock()
				return media.ExportResult{OutputPath: req.OutputPath, Mode: req.Mode, Encoder: "libx264", Duration: 6 * time.Second, FileSize: 1024}, nil
			},
		},
	})
	defer shell.Close()

	importTestClipAndAddToTimeline(t, shell, pool, rawPath)
	assetID := pool.Snapshot()[0].ID
	if !pool.PreprocessAsset(assetID) {
		t.Fatal("expected PreprocessAsset to enqueue")
	}
	<-prepEntered

	// 1. Start inline export while preprocessing runs, then cancel export -> preprocessing stays running!
	if !shell.Export().StartInline(mygoui.Services{}) {
		t.Fatal("expected StartInline to succeed")
	}
	waitExportUntil(t, func() bool { return shell.Export().Stage() == ExportStagePreprocess })
	shell.Export().Cancel()
	waitExportUntil(t, func() bool { return shell.Export().Status() == ExportCanceled })
	if a, ok := pool.AssetByID(assetID); !ok || a.PreprocessState != media.PreprocessRunning {
		t.Fatalf("expected canceling export to keep background preprocessing alive, got state=%v", a.PreprocessState)
	}

	// 2. Start export again and simulate preprocessing failure -> export falls back to rawPath and succeeds.
	if !shell.Export().StartInline(mygoui.Services{}) {
		t.Fatal("expected second StartInline to succeed")
	}
	waitExportUntil(t, func() bool { return shell.Export().Stage() == ExportStagePreprocess })
	close(releasePrep)
	waitExportUntil(t, func() bool { return shell.Export().Status() == ExportDone })

	exportMu.Lock()
	got := append([]string(nil), exportPaths...)
	exportMu.Unlock()
	if len(got) != 1 || got[0] != rawPath {
		t.Fatalf("expected fallback export from raw source %q after preprocess failure, got %v", rawPath, got)
	}
}

func TestExport_UnrelatedAssetPreprocessDoesNotBlockExport(t *testing.T) {
	srcDir := t.TempDir()
	dataRoot := t.TempDir()
	cacheDir := filepath.Join(dataRoot, "cache")
	timelinePath := filepath.Join(srcDir, "ready.mp4")
	unrelatedPath := filepath.Join(srcDir, "unrelated.ts")
	if err := os.WriteFile(timelinePath, []byte("ready-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unrelatedPath, []byte("ts-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	unrelatedStarted := make(chan struct{})
	blockUnrelated := make(chan struct{})
	defer close(blockUnrelated)

	pool := media.NewPool(media.PoolOptions{
		CacheDir: cacheDir,
		Workers:  1,
		GetBinaries: func() media.Binaries {
			return media.Binaries{FFmpeg: `C:\ffmpeg\ffmpeg.exe`, FFprobe: `C:\ffmpeg\ffprobe.exe`}
		},
		ProbeFunc: func(_ context.Context, _, filePath string) (media.ProbeResult, error) {
			health := media.HealthNative
			if filepath.Base(filePath) == "unrelated.ts" {
				health = media.HealthRemux
			}
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p",
				AvgFrameRate: 30, RealFrameRate: 30, HasAudio: true, AudioCodec: "aac",
				AudioSampleRate: 48000, AudioChannels: 2, Duration: 5 * time.Second,
				Health: health,
			}, nil
		},
		ThumbFunc: func(_ context.Context, _, _, _ string, _ time.Duration) (string, error) { return "", nil },
		PreprocessFunc: func(ctx context.Context, _ media.PreprocessRequest, _ func(media.PreprocessProgress)) (media.PreprocessResult, error) {
			close(unrelatedStarted)
			select {
			case <-blockUnrelated:
				return media.PreprocessResult{}, context.Canceled
			case <-ctx.Done():
				return media.PreprocessResult{}, ctx.Err()
			}
		},
	})
	defer pool.Close()

	shell := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			AppVersion: "0.1.0", DataRoot: dataRoot, CacheDir: cacheDir,
			SettingsPath: settings.FilePath(dataRoot), Initial: settings.Default(),
			InitialBins: media.Binaries{FFmpeg: `C:\ffmpeg\ffmpeg.exe`, FFprobe: `C:\ffmpeg\ffprobe.exe`},
		},
		Media: ShellMediaHooks{
			Pool: pool, DetectEncoder: stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract, WaveformExtract: stubWaveformExtract,
			OpenVideo: stubPreviewOpener,
			RunExport: func(_ context.Context, req media.ExportRequest, _ func(media.ExportProgress)) (media.ExportResult, error) {
				return media.ExportResult{OutputPath: req.OutputPath, Mode: req.Mode, Encoder: "libx264", Duration: 5 * time.Second, FileSize: 1024}, nil
			},
		},
	})
	defer shell.Close()

	importTestClipAndAddToTimeline(t, shell, pool, timelinePath)
	summary := shell.MediaBin().ImportPaths([]string{unrelatedPath}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if !pool.PreprocessAsset(summary.AddedIDs[0]) {
		t.Fatal("expected unrelated asset preprocess to start")
	}
	<-unrelatedStarted

	// Exporting ready.mp4 must complete immediately even though unrelated.ts is still blocked in preprocessing.
	if !shell.Export().StartInline(mygoui.Services{}) {
		t.Fatal("expected StartInline to succeed")
	}
	waitExportUntil(t, func() bool { return shell.Export().Status() == ExportDone })
}

func TestExportUI_CompressToggleMutualExclusivityAndRequest(t *testing.T) {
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

	var (
		mu          sync.Mutex
		capturedReq media.ExportRequest
	)
	doneCh := make(chan struct{}, 2)
	shell, pool := newExportTestShell(
		t,
		settings.Default(),
		map[string]media.ProbeResult{"a.mp4": sameProbe},
		func(_ context.Context, req media.ExportRequest, _ func(media.ExportProgress)) (media.ExportResult, error) {
			mu.Lock()
			capturedReq = req
			mu.Unlock()
			select {
			case doneCh <- struct{}{}:
			default:
			}
			return media.ExportResult{
				OutputPath: req.OutputPath,
				Mode:       req.Mode,
				Encoder:    "libx264",
				Target:     req.Target,
				Duration:   4 * time.Second,
				FileSize:   512 * 1024,
				Elapsed:    400 * time.Millisecond,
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

	tester.Key(mygoui.Ctrl, mygoui.KeyE)
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyExportCompressLabel)) {
		t.Fatalf("expected compress toggle label in export modal; texts=%v", tester.Texts())
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyExportCompressHint)) {
		t.Fatal("expected compress preset hint in export modal")
	}

	// Toggle compress ON via the modal switch.
	compSw, ok := tester.AccessByRole(mygoui.RoleSwitch, i18n.T(i18n.LangZhCN, i18n.KeyExportCompressLabel))
	if !ok {
		t.Fatal("expected accessible compress switch in export modal")
	}
	tester.ClickAt(compSw.Bounds.X+compSw.Bounds.W*0.5, compSw.Bounds.Y+compSw.Bounds.H*0.5)
	tester.Frame()
	if !shell.Export().CompressEnabled() {
		t.Fatal("expected CompressEnabled() true after toggling compress switch")
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyExportFormatCompressed)) {
		t.Fatalf("expected compressed output format badge; texts=%v", tester.Texts())
	}

	// Turning lossless ON disables compress; turning compress back ON disables lossless.
	if !shell.Export().SetLossless(true) {
		t.Fatal("expected SetLossless(true) to succeed on eligible clip")
	}
	tester.Frame()
	if shell.Export().CompressEnabled() || !shell.Export().LosslessEnabled() {
		t.Fatal("expected SetLossless(true) to disable compress")
	}
	shell.Export().SetCompress(true)
	tester.Frame()
	if !shell.Export().CompressEnabled() || shell.Export().LosslessEnabled() {
		t.Fatal("expected SetCompress(true) to disable lossless")
	}

	// Start export and verify ExportRequest propagates Compress=true.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyExportStart)); err != nil {
		t.Fatalf("click export start failed: %v", err)
	}
	<-doneCh
	waitExportUntil(t, func() bool { return shell.Export().Status() == ExportDone })

	mu.Lock()
	req := capturedReq
	mu.Unlock()
	if req.Mode != media.ExportModeReencode || !req.Compress {
		t.Fatalf("expected ExportModeReencode with Compress=true, got mode=%s compress=%v", req.Mode, req.Compress)
	}
}
