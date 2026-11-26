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
		AppVersion:   "0.1.0",
		DataRoot:     dataRoot,
		CacheDir:     cacheDir,
		Portable:     true,
		SettingsPath: settingsPath,
		Initial:      settings.Default(),
		InitialBins:  media.Binaries{FFmpeg: `C:\ffmpeg\ffmpeg.exe`, FFprobe: `C:\ffmpeg\ffprobe.exe`},
		Discover: func() media.Binaries {
			redetected = true
			return media.Binaries{FFmpeg: `C:\ffmpeg\ffmpeg.exe`, FFprobe: `C:\ffmpeg\ffprobe.exe`}
		},
		DetectEncoder: func(context.Context, string) string {
			return "h264_nvenc"
		},
		OpenVideo: stubPreviewOpener,
	})
	defer shell.Close()

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// Portable badge is visible in portable mode.
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyBadgePortable)) {
		t.Fatal("expected portable badge in title bar")
	}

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
		AppVersion:   "0.1.0",
		DataRoot:     dataRoot,
		CacheDir:     cacheDir,
		SettingsPath: settings.FilePath(dataRoot),
		Initial:      settings.Default(),
		InitialBins:  media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		Pool:         pool,
		DetectEncoder: func(context.Context, string) string {
			return "libx264"
		},
		OpenVideo: stubPreviewOpener,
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
		DataRoot:    t.TempDir(),
		CacheDir:    t.TempDir(),
		Initial:     settings.Default(),
		InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		OpenVideo:   stubPreviewOpener,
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
		DataRoot:    t.TempDir(),
		CacheDir:    t.TempDir(),
		Initial:     settings.Default(),
		InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		OpenVideo:   stubPreviewOpener,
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

	// Dragging horizontally on the divider line inside the timeline height region must NOT resize the sidebar.
	timelineY := float32(760) - shell.TimelineHeight()*0.5
	tester.Press(dividerX, timelineY)
	tester.Move(dividerX+90, timelineY)
	tester.Release(dividerX+90, timelineY)
	tester.Frame()

	if got := shell.SidebarWidth(); got != initialW {
		t.Fatalf("expected sidebar width unchanged (%v) when dragging in timeline region, got %v", initialW, got)
	}

	// Dragging horizontally on the divider line in the upper preview region DOES resize the sidebar.
	previewY := float32(200)
	tester.Press(dividerX, previewY)
	tester.Move(dividerX+80, previewY)
	tester.Release(dividerX+80, previewY)
	tester.Frame()

	if got := shell.SidebarWidth(); got <= initialW+60 {
		t.Fatalf("expected sidebar width to increase when dragging in preview region (initial=%v, got=%v)", initialW, got)
	}
}
