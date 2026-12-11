package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/settings"
	"tiny-cut/internal/ui/theme"
)

func TestShellUI_ThemeToggleAndSettingsPersistence(t *testing.T) {
	dataRoot := t.TempDir()
	cacheDir := filepath.Join(dataRoot, "cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "clip.mp4"), make([]byte, 2048), 0o644); err != nil {
		t.Fatal(err)
	}

	settingsPath := settings.FilePath(dataRoot)
	redetected := false
	shell := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			AppVersion:   "0.1.0",
			DataRoot:     dataRoot,
			CacheDir:     cacheDir,
			Portable:     true,
			SettingsPath: settingsPath,
			Initial:      settings.Default(),
			InitialBins:  media.Binaries{FFmpeg: `C:\ffmpeg\ffmpeg.exe`, FFprobe: `C:\ffmpeg\ffprobe.exe`},
		},
		Media: ShellMediaHooks{
			Discover: func() media.Binaries {
				redetected = true
				return media.Binaries{FFmpeg: `C:\ffmpeg\ffmpeg.exe`, FFprobe: `C:\ffmpeg\ffprobe.exe`}
			},
			DetectEncoder: func(context.Context, string) string {
				return "h264_nvenc"
			},
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})
	defer shell.Close()

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// One-click theme toggle switches from default Dark to Light and persists to settings.json.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyToggleThemeLight)); err != nil {
		t.Fatalf("click theme toggle failed: %v", err)
	}
	if got := shell.Settings().Theme; got != theme.ModeLight {
		t.Fatalf("expected theme ModeLight after toggle, got %q", got)
	}

	// Open settings modal via Ctrl+, shortcut.
	tester.Key(mygoui.Ctrl, mygoui.KeyComma)
	if !shell.SettingsOpen() {
		t.Fatal("expected Ctrl+, to open settings modal")
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeySettingsAppearance)) {
		t.Fatal("expected Appearance section in settings modal")
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeySettingsStorageEngine)) {
		t.Fatal("expected Storage & Engine section in settings modal")
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeySettingsBehavior)) {
		t.Fatal("expected Behavior section in settings modal")
	}
	if !tester.HasText("h264_nvenc") {
		t.Fatal("expected detected hardware encoder in settings modal")
	}

	// Clear cache button empties cache directory.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeySettingsClearCache)); err != nil {
		t.Fatalf("click clear cache failed: %v", err)
	}
	if size, err := settings.DirSize(cacheDir); err != nil || size != 0 {
		t.Fatalf("expected cache size 0 after clear, got %d (err=%v)", size, err)
	}

	// Redetect FFmpeg button invokes Discover.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeySettingsRedetectFFmpeg)); err != nil {
		t.Fatalf("click redetect failed: %v", err)
	}
	if !redetected {
		t.Fatal("expected Discover callback to be called on redetect")
	}

	// Switch language to English live.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyLangEnUS)); err != nil {
		t.Fatalf("click English language failed: %v", err)
	}
	if !tester.HasText(i18n.T(i18n.LangEnUS, i18n.KeySettingsAppearance)) {
		t.Fatal("expected UI to immediately refresh to English")
	}

	// Reload settings.json from disk and verify persistence.
	persisted, err := settings.Load(settingsPath)
	if err != nil {
		t.Fatalf("reload settings.json failed: %v", err)
	}
	if persisted.Theme != theme.ModeLight || persisted.Language != i18n.LangEnUS {
		t.Fatalf("persisted settings mismatch: %+v", persisted)
	}
}

func TestShellUI_ClearUnusedCachePreservesActivePreprocessedFile(t *testing.T) {
	dataRoot := t.TempDir()
	cacheDir := filepath.Join(dataRoot, "cache")
	prepDir := filepath.Join(cacheDir, "preprocessed")
	srcDir := t.TempDir()
	if err := os.MkdirAll(prepDir, 0o755); err != nil {
		t.Fatal(err)
	}

	srcVideo := filepath.Join(srcDir, "clip.mkv")
	if err := os.WriteFile(srcVideo, []byte("src"), 0o644); err != nil {
		t.Fatal(err)
	}
	activeCache := filepath.Join(prepDir, "active.mp4")
	orphanCache := filepath.Join(prepDir, "orphan.mp4")
	if err := os.WriteFile(activeCache, make([]byte, 1024), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(orphanCache, make([]byte, 2048), 0o644); err != nil {
		t.Fatal(err)
	}

	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		CacheDir:          cacheDir,
		Workers:           1,
		PreprocessWorkers: 1,
		GetBinaries:       func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ThumbFunc:         stubThumbFunc,
		ProbeFunc: func(_ context.Context, _, filePath string) (media.ProbeResult, error) {
			health := media.HealthRemux
			if filePath == activeCache {
				health = media.HealthNative
			}
			return media.ProbeResult{Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 5 * time.Second, Health: health}, nil
		},
		PreprocessFunc: func(_ context.Context, _ media.PreprocessRequest, _ func(media.PreprocessProgress)) (media.PreprocessResult, error) {
			return media.PreprocessResult{OutputPath: activeCache, Mode: media.PreprocessRemux, Encoder: "copy"}, nil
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
			AppVersion:   "0.1.0",
			DataRoot:     dataRoot,
			CacheDir:     cacheDir,
			SettingsPath: settings.FilePath(dataRoot),
			Initial:      settings.Default(),
			InitialBins:  media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool: pool,
			DetectEncoder: func(context.Context, string) string {
				return "libx264"
			},
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})
	defer shell.Close()

	shell.MediaBin().ImportPaths([]string{srcVideo}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if !pool.PreprocessAsset(pool.Snapshot()[0].ID) {
		t.Fatal("expected PreprocessAsset to enqueue activeCache")
	}
	if err := pool.WaitPreprocessIdle(ctx); err != nil {
		t.Fatal(err)
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	tester.Key(mygoui.Ctrl, mygoui.KeyComma)
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeySettingsClearCache)); err != nil {
		t.Fatalf("click clear cache failed: %v", err)
	}

	if _, err := os.Stat(activeCache); err != nil {
		t.Fatalf("expected active preprocessed cache to be preserved, got err=%v", err)
	}
	if _, err := os.Stat(orphanCache); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected orphan cache to be deleted, got err=%v", err)
	}
	if !tester.HasText(i18n.Tf(i18n.LangZhCN, i18n.KeySettingsUnusedCacheCleared, 1)) {
		t.Fatalf("expected unused cache cleared notice for 1 file; texts=%v", tester.Texts())
	}
}

func TestShellUI_TimelineHeightFixedAcrossWindowResizeAndMinClamped(t *testing.T) {
	shell := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:    t.TempDir(),
			CacheDir:    t.TempDir(),
			Initial:     settings.Default(),
			InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})
	defer shell.Close()

	if shell.TimelineHeight() != theme.Spacing.TimelineDefaultHeight {
		t.Fatalf("expected initial TimelineHeight %v, got %v", theme.Spacing.TimelineDefaultHeight, shell.TimelineHeight())
	}
	if theme.Spacing.TimelineMinHeight != theme.Spacing.TimelineDefaultHeight {
		t.Fatalf("expected TimelineMinHeight == TimelineDefaultHeight, got %v vs %v",
			theme.Spacing.TimelineMinHeight, theme.Spacing.TimelineDefaultHeight)
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// 1. Drag horizontal splitter DOWN -> clamped at TimelineMinHeight (cannot shrink).
	splitX := float32(720)
	splitY := float32(760) - shell.TimelineHeight()
	tester.Press(splitX, splitY)
	tester.Move(splitX, splitY+60)
	tester.Release(splitX, splitY+60)
	tester.Frame()

	if got := shell.TimelineHeight(); got != theme.Spacing.TimelineMinHeight {
		t.Fatalf("expected timeline height clamped at min %v when dragged down, got %v", theme.Spacing.TimelineMinHeight, got)
	}

	// 2. Drag horizontal splitter UP by 80px -> timeline height grows to ~240px.
	splitY = float32(760) - shell.TimelineHeight()
	tester.Press(splitX, splitY)
	tester.Move(splitX, splitY-80)
	tester.Release(splitX, splitY-80)
	tester.Frame()

	customH := shell.TimelineHeight()
	if customH < theme.Spacing.TimelineDefaultHeight+70 || customH > theme.Spacing.TimelineDefaultHeight+90 {
		t.Fatalf("expected timeline height ~%v after dragging up 80px, got %v", theme.Spacing.TimelineDefaultHeight+80, customH)
	}

	fitLabel := i18n.T(i18n.LangZhCN, i18n.KeyTimelineFitWindow)
	fitAt760, ok := tester.Find(fitLabel)
	if !ok {
		t.Fatal("expected timeline Fit button at 1280x760")
	}
	distFromBottom760 := float32(760) - fitAt760.Y

	// 3. Resize window to maximized (1920x1080) and smaller (1024x640):
	// both stored TimelineHeight and rendered pixel height must stay invariant.
	tester.SetSize(1920, 1080)
	tester.Frame()
	if got := shell.TimelineHeight(); got != customH {
		t.Fatalf("expected TimelineHeight %v preserved after maximizing to 1920x1080, got %v", customH, got)
	}
	fitAt1080, ok := tester.Find(fitLabel)
	if !ok {
		t.Fatal("expected timeline Fit button at 1920x1080")
	}
	distFromBottom1080 := float32(1080) - fitAt1080.Y
	if distFromBottom1080 != distFromBottom760 {
		t.Fatalf("expected rendered timeline height unchanged on maximize: 760->%v, 1080->%v", distFromBottom760, distFromBottom1080)
	}

	tester.SetSize(1024, 640)
	tester.Frame()
	if got := shell.TimelineHeight(); got != customH {
		t.Fatalf("expected TimelineHeight %v preserved after resizing to 1024x640, got %v", customH, got)
	}
	fitAt640, ok := tester.Find(fitLabel)
	if !ok {
		t.Fatal("expected timeline Fit button at 1024x640")
	}
	distFromBottom640 := float32(640) - fitAt640.Y
	if distFromBottom640 != distFromBottom760 {
		t.Fatalf("expected rendered timeline height unchanged on shrink: 760->%v, 640->%v", distFromBottom760, distFromBottom640)
	}

	// 4. Double-click horizontal splitter resets timeline height to default.
	tester.SetSize(1280, 760)
	tester.Frame()
	resetY := float32(760) - shell.TimelineHeight()
	tester.ClickAt(splitX, resetY)
	tester.Advance(40 * time.Millisecond)
	tester.ClickAt(splitX, resetY)
	tester.Frame()
	if got := shell.TimelineHeight(); got != theme.Spacing.TimelineDefaultHeight {
		t.Fatalf("expected double-click on timeline splitter to reset height to %v, got %v", theme.Spacing.TimelineDefaultHeight, got)
	}
}

func TestShellUI_SidebarSplitterDisabledInTimelineRegion(t *testing.T) {
	shell := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:    t.TempDir(),
			CacheDir:    t.TempDir(),
			Initial:     settings.Default(),
			InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})
	defer shell.Close()

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	initialW := shell.SidebarWidth()
	dividerX := initialW
	timelineTop := float32(760) - shell.TimelineHeight()

	// 1. Dragging horizontally inside the track clip lane gap must NOT resize the sidebar.
	clipGapY := timelineTop + 110
	tester.Press(dividerX, clipGapY)
	tester.Move(dividerX+90, clipGapY)
	tester.Release(dividerX+90, clipGapY)
	tester.Frame()

	if got := shell.SidebarWidth(); got != initialW {
		t.Fatalf("expected sidebar width unchanged (%v) when dragging in clip lane gap, got %v", initialW, got)
	}

	// 2. Dragging in the preview region resizes the sidebar.
	previewY := float32(200)
	tester.Press(dividerX, previewY)
	tester.Move(dividerX+60, previewY)
	tester.Release(dividerX+60, previewY)
	tester.Frame()

	afterPreviewW := shell.SidebarWidth()
	if afterPreviewW <= initialW+40 {
		t.Fatalf("expected sidebar width to increase when dragging in preview region (initial=%v, got=%v)", initialW, afterPreviewW)
	}

	// 3. Dragging in the timeline upper region (toolbar / ruler / top blank above clip lane) also resizes the sidebar.
	timelineUpperY := timelineTop + 45
	tester.Press(afterPreviewW, timelineUpperY)
	tester.Move(afterPreviewW+40, timelineUpperY)
	tester.Release(afterPreviewW+40, timelineUpperY)
	tester.Frame()

	afterUpperTLW := shell.SidebarWidth()
	if afterUpperTLW <= afterPreviewW+25 {
		t.Fatalf("expected sidebar width to increase when dragging in timeline upper blank/ruler region (prev=%v, got=%v)", afterPreviewW, afterUpperTLW)
	}

	// 4. Dragging in the bottom blank area below the clip lane also resizes the sidebar.
	bottomBlankY := float32(760) - 8
	tester.Press(afterUpperTLW, bottomBlankY)
	tester.Move(afterUpperTLW-50, bottomBlankY)
	tester.Release(afterUpperTLW-50, bottomBlankY)
	tester.Frame()

	afterBottomW := shell.SidebarWidth()
	if afterBottomW >= afterUpperTLW-30 {
		t.Fatalf("expected sidebar width to decrease when dragging in bottom blank area (prev=%v, got=%v)", afterUpperTLW, afterBottomW)
	}

	// 5. Double-clicking the bottom blank splitter resets sidebar width to default.
	tester.ClickAt(afterBottomW, bottomBlankY)
	tester.Advance(40 * time.Millisecond)
	tester.ClickAt(afterBottomW, bottomBlankY)
	tester.Frame()
	if got := shell.SidebarWidth(); got != theme.Spacing.SidebarDefaultWidth {
		t.Fatalf("expected double-click on bottom splitter to reset width to %v, got %v", theme.Spacing.SidebarDefaultWidth, got)
	}
}

func TestShellUI_SettingsLayoutOrderAndFFmpegPathRow(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "very-long-workspace-data-directory-name-for-layout-testing")
	longFFmpegPath := `C:\Users\Administrator\AppData\Local\Programs\FFmpeg\Builds\ffmpeg-7.1.1-essentials_build\bin\ffmpeg.exe`
	var openedDirs []string

	shell := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:     dataRoot,
			CacheDir:     t.TempDir(),
			SettingsPath: settings.FilePath(t.TempDir()),
			Initial:      settings.Default(),
			InitialBins: media.Binaries{
				FFmpeg:  longFFmpegPath,
				FFprobe: `C:\Users\Administrator\AppData\Local\Programs\FFmpeg\Builds\ffmpeg-7.1.1-essentials_build\bin\ffprobe.exe`,
			},
		},
		Media: ShellMediaHooks{
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
		Dialogs: ShellDialogs{
			OpenDir: func(dir string) error {
				openedDirs = append(openedDirs, dir)
				return nil
			},
		},
	})
	defer shell.Close()

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	shell.OpenSettings()
	tester.Frame()
	if !shell.SettingsOpen() {
		t.Fatal("expected OpenSettings to open modal")
	}

	assertVerticalOrder := func(keys ...i18n.Key) {
		t.Helper()
		var prevY float32 = -1
		var prevLabel string
		for _, k := range keys {
			label := i18n.T(i18n.LangZhCN, k)
			rect, ok := tester.Find(label)
			if !ok {
				t.Fatalf("expected settings label %q to be rendered", label)
			}
			if prevY >= 0 && rect.Y <= prevY {
				t.Fatalf("expected %q (y=%v) below %q (y=%v)", label, rect.Y, prevLabel, prevY)
			}
			prevY = rect.Y
			prevLabel = label
		}
	}

	// Sections ordered: Appearance -> Behavior -> Storage & Engine.
	assertVerticalOrder(i18n.KeySettingsAppearance, i18n.KeySettingsBehavior, i18n.KeySettingsStorageEngine)
	// Behavior ordered short to long.
	assertVerticalOrder(i18n.KeySettingsCloseToTray, i18n.KeySettingsAfterExport, i18n.KeySettingsExportDir)
	// Storage & Engine ordered short to long.
	assertVerticalOrder(
		i18n.KeySettingsRunMode,
		i18n.KeySettingsEncoder,
		i18n.KeySettingsClearCacheOnExit,
		i18n.KeySettingsFFmpegStatus,
		i18n.KeySettingsCacheSize,
		i18n.KeySettingsDataDir,
		i18n.KeySettingsFFmpegPath,
	)

	ffmpegLabelRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeySettingsFFmpegPath))
	if !ok {
		t.Fatal("expected ffmpeg path row label")
	}
	if ffmpegLabelRect.H > 26 {
		t.Fatalf("expected ffmpeg label to stay single-line, got height %v", ffmpegLabelRect.H)
	}
	pathRect, ok := tester.Find(longFFmpegPath)
	if !ok {
		t.Fatal("expected ffmpeg path text element")
	}
	if pathRect.H > 24 {
		t.Fatalf("expected long ffmpeg path to stay single-line (middle-truncated), got height %v", pathRect.H)
	}
	if pathRect.X+pathRect.W > 1280 {
		t.Fatalf("expected ffmpeg path to fit inside modal/window bounds, got right edge %v", pathRect.X+pathRect.W)
	}

	// Open folder button on the FFmpeg path row opens filepath.Dir(longFFmpegPath).
	openBtnY := ffmpegLabelRect.Y + ffmpegLabelRect.H*0.5
	// Click near the right edge of the row where the "打开目录" button sits.
	tester.ClickAt(pathRect.X+pathRect.W+40, openBtnY)
	tester.Frame()

	wantDir := filepath.Dir(longFFmpegPath)
	if len(openedDirs) != 1 || openedDirs[0] != wantDir {
		t.Fatalf("expected OpenDir(%q), got %v", wantDir, openedDirs)
	}
}

func TestShellUI_TitleBarVerticalCenteringAndTooltips(t *testing.T) {
	shell := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:     t.TempDir(),
			CacheDir:     t.TempDir(),
			SettingsPath: settings.FilePath(t.TempDir()),
			Initial:      settings.Default(),
			InitialBins:  media.Binaries{FFmpeg: `C:\ffmpeg\ffmpeg.exe`, FFprobe: `C:\ffmpeg\ffprobe.exe`},
		},
		Media: ShellMediaHooks{
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})
	defer shell.Close()

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	wantCenterY := theme.Spacing.TitleBarHeight * 0.5
	for _, key := range []i18n.Key{
		i18n.KeyActionOpen,
		i18n.KeyActionRecent,
		i18n.KeyActionSave,
		i18n.KeyToggleThemeLight,
		i18n.KeyOpenSettings,
	} {
		label := i18n.T(i18n.LangZhCN, key)
		rect, ok := tester.Find(label)
		if !ok {
			t.Fatalf("expected titlebar button %q", label)
		}
		centerY := rect.Y + rect.H*0.5
		if centerY < wantCenterY-1.5 || centerY > wantCenterY+1.5 {
			t.Fatalf("titlebar button %q centerY=%v, want near %v (±1.5)", label, centerY, wantCenterY)
		}
	}

	saveRect, _ := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyActionSave))
	tester.Move(saveRect.X+saveRect.W*0.5, saveRect.Y+saveRect.H*0.5)
	tester.Advance(theme.Motion.TooltipDelay + 40*time.Millisecond)

	wantTip := i18n.T(i18n.LangZhCN, i18n.KeyTooltipActionSave)
	if !tester.HasText(wantTip) || !tester.HasText("Ctrl+S") {
		t.Fatalf("expected Save titlebar tooltip %q + Ctrl+S, got texts %q", wantTip, tester.Texts())
	}
}

func TestShellUI_ClearUnusedCachePreservesActiveWaveformFile(t *testing.T) {
	dataRoot := t.TempDir()
	cacheDir := filepath.Join(dataRoot, "cache")
	waveDir := filepath.Join(cacheDir, "waveforms")
	srcDir := t.TempDir()
	if err := os.MkdirAll(waveDir, 0o755); err != nil {
		t.Fatal(err)
	}

	srcVideo := filepath.Join(srcDir, "clip.mp4")
	if err := os.WriteFile(srcVideo, []byte("src"), 0o644); err != nil {
		t.Fatal(err)
	}
	orphanWave := filepath.Join(waveDir, "orphan.wf")
	if err := media.SaveWaveformCache(orphanWave, media.Waveform{
		Path:     orphanWave,
		Peaks:    []uint8{10, 20, 30},
		HasAudio: true,
	}); err != nil {
		t.Fatal(err)
	}

	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		CacheDir:    cacheDir,
		Workers:     1,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ThumbFunc:   stubThumbFunc,
		ProbeFunc: func(_ context.Context, _, _ string) (media.ProbeResult, error) {
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, Duration: 5 * time.Second,
				HasAudio: true, Health: media.HealthNative,
			}, nil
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
			AppVersion:   "0.1.0",
			DataRoot:     dataRoot,
			CacheDir:     cacheDir,
			SettingsPath: settings.FilePath(dataRoot),
			Initial:      settings.Default(),
			InitialBins:  media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			OpenVideo:        stubPreviewOpener,
			WaveformExtract: func(_ context.Context, _, _, destPath string, _ time.Duration, bucketCount int) (media.Waveform, error) {
				wf := media.Waveform{
					Path:     destPath,
					Peaks:    make([]uint8, bucketCount),
					HasAudio: true,
				}
				if err := media.SaveWaveformCache(destPath, wf); err != nil {
					return media.Waveform{}, err
				}
				return wf, nil
			},
		},
	})
	defer shell.Close()

	shell.MediaBin().ImportPaths([]string{srcVideo}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if !shell.Timeline().AppendAsset(pool.Snapshot()[0].ID) {
		t.Fatal("failed to append clip")
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	deadline := time.Now().Add(2 * time.Second)
	for len(shell.Timeline().ActiveWaveformPaths()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for active waveform path")
		}
		time.Sleep(15 * time.Millisecond)
		tester.Frame()
	}
	activeWave := shell.Timeline().ActiveWaveformPaths()[0]

	tester.Key(mygoui.Ctrl, mygoui.KeyComma)
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeySettingsClearCache)); err != nil {
		t.Fatalf("click clear cache failed: %v", err)
	}

	if _, err := os.Stat(activeWave); err != nil {
		t.Fatalf("expected active waveform cache %q to be preserved, got err=%v", activeWave, err)
	}
	if _, err := os.Stat(orphanWave); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected orphan waveform cache to be deleted, got err=%v", err)
	}
}

func TestShellStateDerivesSettingsPathFromDataRoot(t *testing.T) {
	dataRoot := t.TempDir()
	shell := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot: dataRoot,
			CacheDir: filepath.Join(dataRoot, "cache"),
			Initial:  settings.Default(),
		},
	})
	defer shell.Close()

	projPath := filepath.Join(t.TempDir(), "demo.tinycut.json")
	shell.recordRecentProject(projPath)

	persisted, err := settings.Load(settings.FilePath(dataRoot))
	if err != nil {
		t.Fatalf("load persisted settings: %v", err)
	}
	if len(persisted.RecentProjects) != 1 || persisted.RecentProjects[0] != projPath {
		t.Fatalf("expected persisted recent projects [%q], got %v", projPath, persisted.RecentProjects)
	}
}
