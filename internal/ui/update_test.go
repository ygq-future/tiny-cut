package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/project"
	"tiny-cut/internal/settings"
	"tiny-cut/internal/updater"
)

func TestShellUI_UpdateBannerAboutSettingsLogsAndRestartPreservesAutosave(t *testing.T) {
	dataRoot := t.TempDir()
	cacheDir := filepath.Join(dataRoot, "cache")
	logsDir := filepath.Join(dataRoot, "logs")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcDir := t.TempDir()
	srcVideo := filepath.Join(srcDir, "demo.mp4")
	if err := os.WriteFile(srcVideo, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}

	autosavePath := project.AutosavePath(dataRoot)
	var shell *ShellState

	pool := media.NewPool(media.PoolOptions{
		CacheDir:    cacheDir,
		Workers:     1,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(context.Context, string, string) (media.ProbeResult, error) {
			return media.ProbeResult{Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 4 * time.Second, Health: media.HealthNative}, nil
		},
		ThumbFunc: stubThumbFunc,
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})
	defer pool.Close()

	var appliedPath string
	var restartCalled atomic.Bool
	var openedURL string
	var openedDir string

	upd := NewUpdateState(UpdateConfig{
		CurrentVersion: "0.1.0",
		CheckFunc: func(context.Context) (updater.CheckResult, error) {
			return updater.CheckResult{
				CurrentVersion:  "0.1.0",
				LatestVersion:   "0.2.0",
				UpdateAvailable: true,
				Release: updater.ReleaseInfo{
					TagName:   "v0.2.0",
					Version:   "0.2.0",
					Body:      "Added self-updater and rolling crash logs.",
					HTMLURL:   "https://github.com/ygq-future/tiny-cut/releases/tag/v0.2.0",
					AssetName: "tiny-cut-v0.2.0-windows-amd64.exe",
					AssetURL:  "https://example.invalid/tiny-cut-v0.2.0-windows-amd64.exe",
					AssetSize: 1024,
				},
			}, nil
		},
		StageFunc: func(_ context.Context, _ updater.ReleaseInfo, onProgress func(updater.DownloadProgress)) (string, error) {
			onProgress(updater.DownloadProgress{Stage: updater.StageDownloading, Downloaded: 512, Total: 1024, BytesPerSec: 1024})
			onProgress(updater.DownloadProgress{Stage: updater.StageVerifying})
			return `C:\temp\staged.tmp`, nil
		},
		ApplyFunc: func(stagedPath string) error {
			appliedPath = stagedPath
			return nil
		},
		CanApply: func() bool { return true },
		OnBeforeRestart: func() {
			if shell != nil {
				shell.PrepareUpdateRestart()
			}
		},
		OnRestartExit: func() {
			restartCalled.Store(true)
		},
		OnInvalidate: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})

	shell = NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			AppVersion:       "0.1.0",
			DataRoot:         dataRoot,
			CacheDir:         cacheDir,
			LogsDir:          logsDir,
			RepoURL:          "https://github.com/ygq-future/tiny-cut",
			SettingsPath:     settings.FilePath(dataRoot),
			AutosavePath:     autosavePath,
			AutosaveDebounce: 10 * time.Millisecond,
			Initial:          settings.Default(),
			InitialBins:      media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
			Updater:          upd,
		},
		Media: ShellMediaHooks{
			Pool:             pool,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
		Dialogs: ShellDialogs{
			OpenDir: func(dir string) error {
				openedDir = dir
				return nil
			},
			OpenURL: func(u string) error {
				openedURL = u
				return nil
			},
		},
	})
	defer shell.Close()

	// Seed active workspace item so autosave recovery across restart is exercised.
	shell.MediaBin().ImportPaths([]string{srcVideo}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	upd.CheckAsync(false)
	waitForCondition(t, "available update and banner", func() bool {
		return upd.HasAvailableUpdate() && upd.BannerVisible()
	})

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// Top update banner should be visible with action button.
	wantBanner := i18n.Tf(i18n.LangZhCN, i18n.KeyUpdateBannerAvailable, "0.2.0")
	if !tester.HasText(wantBanner) {
		t.Fatalf("expected update banner text %q; texts=%v", wantBanner, tester.Texts())
	}

	// Click "查看更新" to open Settings modal at About & Updates.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyUpdateBannerAction)); err != nil {
		t.Fatalf("click update banner action failed: %v", err)
	}
	if !shell.SettingsOpen() {
		t.Fatal("expected settings modal to open from update banner")
	}

	for _, expected := range []string{
		i18n.T(i18n.LangZhCN, i18n.KeySettingsAboutUpdates),
		"TinyCut v0.1.0",
		i18n.T(i18n.LangZhCN, i18n.KeySettingsLogsDir),
		i18n.Tf(i18n.LangZhCN, i18n.KeyUpdateAvailable, "0.2.0"),
		"Added self-updater and rolling crash logs.",
	} {
		if !tester.HasText(expected) {
			t.Fatalf("expected %q in settings modal; texts=%v", expected, tester.Texts())
		}
	}

	// Verify About & Updates ordering: Switch first, Version second, green update row at bottom.
	aboutRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeySettingsAboutUpdates))
	if !ok {
		t.Fatal("expected About & Updates section header")
	}
	autoCheckRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeySettingsAutoCheckUpdates))
	if !ok {
		t.Fatal("expected AutoCheckUpdates switch row")
	}
	versionRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeySettingsVersion))
	if !ok {
		t.Fatal("expected Version row")
	}
	availRect, ok := tester.Find(i18n.Tf(i18n.LangZhCN, i18n.KeyUpdateAvailable, "0.2.0"))
	if !ok {
		t.Fatal("expected bottom update available notice")
	}
	if !(aboutRect.Y < autoCheckRect.Y && autoCheckRect.Y < versionRect.Y && versionRect.Y < availRect.Y) {
		t.Fatalf("unexpected About & Updates vertical order: header=%v switch=%v version=%v avail=%v",
			aboutRect.Y, autoCheckRect.Y, versionRect.Y, availRect.Y)
	}

	// Clicking GitHub button opens RepoURL.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeySettingsOpenGitHub)); err != nil {
		t.Fatalf("click GitHub button failed: %v", err)
	}
	if openedURL != "https://github.com/ygq-future/tiny-cut" {
		t.Fatalf("openedURL = %q, want repo URL", openedURL)
	}

	// Clicking Logs directory Open Folder button opens LogsDir.
	logsLabelRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeySettingsLogsDir))
	if !ok {
		t.Fatal("expected logs directory label in settings modal")
	}
	logsPathRect, ok := tester.Find(logsDir)
	if !ok {
		t.Fatal("expected logs directory path in settings modal")
	}
	tester.ClickAt(logsPathRect.X+logsPathRect.W+40, logsLabelRect.Y+logsLabelRect.H*0.5)
	tester.Frame()
	if openedDir != logsDir {
		t.Fatalf("openedDir = %q, want %q", openedDir, logsDir)
	}

	// Clicking "更新并重启" stages, applies, preserves autosave, and invokes restart exit.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyUpdateDownloadInstall)); err != nil {
		t.Fatalf("click Update & Restart failed: %v", err)
	}
	waitForCondition(t, "restart exit callback", restartCalled.Load)
	if appliedPath != `C:\temp\staged.tmp` {
		t.Fatalf("appliedPath = %q, want staged path", appliedPath)
	}

	shell.Close()
	if _, err := os.Stat(autosavePath); err != nil {
		t.Fatalf("expected autosave.json preserved across update restart, got err=%v", err)
	}
}

func TestUpdateState_SilentFailureExportGuardAndManualError(t *testing.T) {
	stageCalled := false
	canApply := false
	var checkErr error

	upd := NewUpdateState(UpdateConfig{
		CurrentVersion: "0.1.0",
		CheckFunc: func(context.Context) (updater.CheckResult, error) {
			if checkErr != nil {
				return updater.CheckResult{}, checkErr
			}
			return updater.CheckResult{
				CurrentVersion:  "0.1.0",
				LatestVersion:   "0.2.0",
				UpdateAvailable: true,
				Release: updater.ReleaseInfo{
					TagName:   "v0.2.0",
					Version:   "0.2.0",
					AssetName: "tiny-cut-v0.2.0-windows-amd64.exe",
					AssetURL:  "https://example.invalid/exe",
				},
			}, nil
		},
		StageFunc: func(context.Context, updater.ReleaseInfo, func(updater.DownloadProgress)) (string, error) {
			stageCalled = true
			return "", errors.New("should not run")
		},
		ApplyFunc: func(string) error { return nil },
		CanApply:  func() bool { return canApply },
	})
	defer upd.Close()

	// 1. Silent startup failure must stay UpdateIdle with no banner.
	checkErr = updater.ErrNoRelease
	upd.CheckAsync(false)
	time.Sleep(50 * time.Millisecond)
	snap := upd.Snapshot()
	if snap.Status != UpdateIdle || snap.BannerVisible {
		t.Fatalf("expected silent check failure to remain idle without banner, got %+v", snap)
	}

	// 2. Manual check failure surfaces localized UpdateError.
	upd.CheckAsync(true)
	waitForCondition(t, "manual check UpdateError", func() bool {
		return upd.Snapshot().Status == UpdateError
	})
	if upd.Snapshot().ErrMsg.key != i18n.KeyUpdateErrNoRelease {
		t.Fatalf("expected KeyUpdateErrNoRelease, got %+v", upd.Snapshot().ErrMsg)
	}

	// 3. Available update blocked when export is running (CanApply=false).
	checkErr = nil
	upd.CheckAsync(true)
	waitForCondition(t, "manual check UpdateAvailable", func() bool {
		return upd.Snapshot().Status == UpdateAvailable
	})
	upd.StartInstall()
	snap = upd.Snapshot()
	if snap.Status != UpdateError || snap.ErrMsg.key != i18n.KeyUpdateErrExportRunning || stageCalled {
		t.Fatalf("expected active export to block update without staging, got snap=%+v stageCalled=%v", snap, stageCalled)
	}
}
