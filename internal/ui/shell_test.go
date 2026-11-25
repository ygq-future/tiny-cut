package ui

import (
	"context"
	"os"
	"path/filepath"
	"testing"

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
	})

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
