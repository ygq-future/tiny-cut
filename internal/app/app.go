package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/applog"
	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/project"
	"tiny-cut/internal/settings"
	appUI "tiny-cut/internal/ui"
	"tiny-cut/internal/ui/assets"
	"tiny-cut/internal/ui/theme"
	"tiny-cut/internal/updater"
)

// Name is the canonical application slug for directories, binaries, and CLI version output.
const Name = "tiny-cut"

// DisplayName is the canonical user-facing application name shown in window titles, UI, and tray.
const DisplayName = "TinyCut"

// Repository identity constants for GitHub Releases and About links.
const (
	RepoOwner = "ygq-future"
	RepoName  = "tiny-cut"
	RepoSlug  = RepoOwner + "/" + RepoName
	RepoURL   = "https://github.com/" + RepoSlug
)

// Version is the application semantic version, overridden at build time via -ldflags.
var Version = "0.1.2"

// Metadata describes runtime build identity for diagnostics and CLI version output.
type Metadata struct {
	Name        string
	DisplayName string
	Version     string
	RepoURL     string
}

// NewMetadata returns the current application identity metadata.
func NewMetadata() Metadata {
	return Metadata{
		Name:        Name,
		DisplayName: DisplayName,
		Version:     Version,
		RepoURL:     RepoURL,
	}
}

// VersionString formats the canonical single-line version banner.
func (m Metadata) VersionString() string {
	return fmt.Sprintf("%s v%s", m.Name, m.Version)
}

// DefaultWindowOptions builds the baseline main-window configuration for tiny-cut.
func DefaultWindowOptions(meta Metadata) mygo.WindowOptions {
	shell := appUI.NewShellState(appUI.ShellConfig{
		Runtime: appUI.ShellRuntimeConfig{
			AppVersion: meta.Version,
			Initial:    settings.Default(),
		},
	})
	return WindowOptionsWithShell(meta, shell)
}

// WindowOptionsWithShell builds the main-window configuration with an immersive hidden title bar
// backed by the given ShellState.
func WindowOptionsWithShell(meta Metadata, shell *appUI.ShellState) mygo.WindowOptions {
	title := meta.DisplayName
	if title == "" {
		title = DisplayName
	}
	return mygo.WindowOptions{
		Title:             title,
		Width:             1280,
		Height:            760,
		MinWidth:          1024,
		MinHeight:         640,
		TitleBarStyle:     mygo.TitleBarHidden,
		TitleBarHeight:    int(theme.Spacing.TitleBarHeight),
		HideWindowButtons: true,
		BackgroundColor:   theme.WindowBackgroundCSS,
		StateKey:          "main",
		Content: mygoui.View(func(c *mygoui.Context) {
			appUI.RenderShell(c, shell)
		}),
	}
}

type windowPresenter interface {
	IsMinimized() bool
	Restore()
	Show()
	Focus()
}

func presentWindow(win windowPresenter) {
	if win == nil {
		return
	}
	if win.IsMinimized() {
		win.Restore()
	}
	win.Show()
	win.Focus()
}

func configureAppIdentity(meta Metadata) {
	name := meta.Name
	if name == "" {
		name = Name
	}
	mygo.App.SetName(name)
	if meta.Version != "" {
		mygo.App.SetVersion(meta.Version)
	}
}

// Run starts the MyGo desktop application shell.
func Run() error {
	meta := NewMetadata()
	configureAppIdentity(meta)
	if !mygo.App.RequestSingleInstanceLock() {
		return nil
	}

	paths, err := ResolveCurrentDataPaths()
	if err != nil {
		return fmt.Errorf("resolve data paths: %w", err)
	}
	if err := paths.EnsureDirs(); err != nil {
		return fmt.Errorf("prepare data directories: %w", err)
	}

	logSession, logErr := applog.Init(applog.Options{
		LogsDir:    paths.LogsDir,
		AppVersion: meta.Version,
		Portable:   paths.Portable,
	})
	if logErr != nil {
		fmt.Fprintf(os.Stderr, "%s: init logger: %v\n", Name, logErr)
	} else {
		defer func() {
			_ = logSession.Close()
		}()
	}
	defer applog.RecoverAndRethrow("app.Run")

	settingsPath := settings.FilePath(paths.Root)
	loadedSettings, loadErr := settings.Load(settingsPath)
	if loadErr != nil {
		applog.Warn("failed to load settings, using defaults", "path", settingsPath, "err", loadErr)
	}

	discover := func() media.Binaries {
		return media.DiscoverBinaries(media.DiscoverOptions{
			ExeDir:        paths.ExeDir,
			AppDataBinDir: paths.BinDir,
		})
	}
	openDir := func(dir string) error {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		return mygo.Shell.OpenPath(dir)
	}
	revealFile := func(path string) error {
		return revealPath(path, revealItemWithShellAPI, mygo.Shell.ShowItemInFolder)
	}
	playFile := func(path string) error {
		absPath, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		if _, err := os.Stat(absPath); err != nil {
			return err
		}
		return mygo.Shell.OpenPath(absPath)
	}

	initialBins := discover()
	var shell *appUI.ShellState
	var forceClosing atomic.Bool
	var mainWin *mygo.Window

	var setupState *appUI.FFmpegSetupState
	if !initialBins.Ready() {
		setupState = appUI.NewFFmpegSetupState(initialBins, appUI.FFmpegSetupConfig{
			BinDir:   paths.BinDir,
			Discover: discover,
			Download: func(ctx context.Context, onProgress func(media.DownloadProgress)) error {
				return media.DownloadEssentials(ctx, media.DownloadOptions{
					DestDir:    paths.BinDir,
					OnProgress: onProgress,
				})
			},
			OpenDir: openDir,
			OnReady: func(bins media.Binaries) {
				if shell != nil {
					shell.UpdateBinaries(bins)
				}
			},
		})
	}

	exePath, _ := os.Executable()
	updaterState := appUI.NewUpdateState(appUI.UpdateConfig{
		CurrentVersion: meta.Version,
		CheckFunc: func(ctx context.Context) (updater.CheckResult, error) {
			return updater.CheckLatest(ctx, updater.CheckOptions{
				Owner:          RepoOwner,
				Repo:           RepoName,
				CurrentVersion: meta.Version,
			})
		},
		StageFunc: func(ctx context.Context, rel updater.ReleaseInfo, onProgress func(updater.DownloadProgress)) (string, error) {
			return updater.StageUpdate(ctx, updater.StageOptions{
				Release:       rel,
				TargetExePath: exePath,
				OnProgress:    onProgress,
			})
		},
		ApplyFunc: func(stagedPath string) error {
			return updater.ApplyAndRelaunch(exePath, stagedPath, updater.ApplyOptions{})
		},
		CanApply: func() bool {
			return shell == nil || shell.Export() == nil || !shell.Export().Running()
		},
		OnBeforeRestart: func() {
			if shell != nil {
				shell.PrepareUpdateRestart()
			}
		},
		OnRestartExit: func() {
			mygo.RunOnMain(func() {
				forceClosing.Store(true)
				if mainWin != nil {
					mainWin.Close()
					return
				}
				mygo.App.Quit()
			})
		},
		OnInvalidate: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})

	shell = appUI.NewShellState(appUI.ShellConfig{
		Runtime: appUI.ShellRuntimeConfig{
			AppVersion:   meta.Version,
			RepoURL:      meta.RepoURL,
			Portable:     paths.Portable,
			AutoRemux:    true,
			SystemLocale: i18n.DetectSystemLocale(),
			DataRoot:     paths.Root,
			CacheDir:     paths.CacheDir,
			LogsDir:      paths.LogsDir,
			AutosavePath: project.AutosavePath(paths.Root),
			Initial:      loadedSettings,
			InitialBins:  initialBins,
			Setup:        setupState,
			Updater:      updaterState,
		},
		Media: appUI.ShellMediaHooks{
			Discover: discover,
		},
		Dialogs: appUI.ShellDialogs{
			OpenDir:    openDir,
			OpenURL:    mygo.Shell.OpenExternal,
			RevealFile: revealFile,
			PlayFile:   playFile,
		},
	})

	applog.Info("application started",
		"version", meta.Version,
		"go", runtime.Version(),
		"os", runtime.GOOS,
		"arch", runtime.GOARCH,
		"cpus", runtime.NumCPU(),
		"portable", paths.Portable,
		"data_root", paths.Root,
		"logs_dir", paths.LogsDir,
		"ffmpeg", initialBins.FFmpeg,
		"ffprobe", initialBins.FFprobe,
		"ffmpeg_source", string(initialBins.FFmpegSource),
		"encoder", shell.PreferredEncoder(),
	)

	mygo.App.OnSecondInstance(func(_ []string, _ string) {
		if mainWin != nil {
			presentWindow(mainWin)
		}
	})

	var watchdog *applog.Watchdog
	startupDone := make(chan struct{})
	var closeStartupOnce sync.Once
	cancelStartup := func() {
		closeStartupOnce.Do(func() {
			close(startupDone)
		})
	}
	defer cancelStartup()

	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(WindowOptionsWithShell(meta, shell))
		mainWin = win
		win.OnClosed(func() {
			mainWin = nil
		})
		applyProcessWindowIcons()
		watchdog = applog.StartWatchdog(applog.WatchdogOptions{
			Dispatch: mygo.RunOnMain,
		})
		win.OnClose(func(e *mygo.CloseEvent) {
			if forceClosing.Load() {
				return
			}
			if !shell.RequestWindowClose() {
				e.PreventDefault()
			}
		})
		shell.SetHideToTray(win.Hide)
		shell.SetForceClose(func() {
			forceClosing.Store(true)
			win.Close()
		})
		shell.SetPickFiles(func() ([]string, error) {
			watchdog.Pause()
			defer watchdog.Resume()
			lang := i18n.ResolveLanguage(shell.Settings().Language, i18n.DetectSystemLocale())
			return mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:   win,
				Title:    i18n.T(lang, i18n.KeyMediaBinPickerTitle),
				Multiple: true,
				Filters: []mygo.FileFilter{
					{
						Name:       i18n.T(lang, i18n.KeyMediaBinPickerFilter),
						Extensions: media.VideoExtensions(),
					},
				},
			})
		})
		shell.SetPickSavePath(func(defaultPath string) (string, error) {
			watchdog.Pause()
			defer watchdog.Resume()
			lang := i18n.ResolveLanguage(shell.Settings().Language, i18n.DetectSystemLocale())
			return mygo.Dialog.Save(mygo.SaveDialogOptions{
				Parent:            win,
				Title:             i18n.T(lang, i18n.KeyExportSaveDialogTitle),
				DefaultPath:       defaultPath,
				CreateDirectories: true,
				Filters: []mygo.FileFilter{
					{
						Name:       i18n.T(lang, i18n.KeyExportSaveDialogFilter),
						Extensions: []string{"mp4"},
					},
				},
			})
		})
		shell.SetPickSaveSnapshot(func(defaultPath string) (string, error) {
			watchdog.Pause()
			defer watchdog.Resume()
			lang := i18n.ResolveLanguage(shell.Settings().Language, i18n.DetectSystemLocale())
			return mygo.Dialog.Save(mygo.SaveDialogOptions{
				Parent:            win,
				Title:             i18n.T(lang, i18n.KeySnapshotSaveDialogTitle),
				DefaultPath:       defaultPath,
				CreateDirectories: true,
				Filters: []mygo.FileFilter{
					{
						Name:       i18n.T(lang, i18n.KeySnapshotFilterPNG),
						Extensions: []string{"png"},
					},
					{
						Name:       i18n.T(lang, i18n.KeySnapshotFilterJPEG),
						Extensions: []string{"jpg", "jpeg"},
					},
				},
			})
		})
		shell.SetPickOpenProject(func(defaultDir string) (string, error) {
			watchdog.Pause()
			defer watchdog.Resume()
			lang := i18n.ResolveLanguage(shell.Settings().Language, i18n.DetectSystemLocale())
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:      win,
				Title:       i18n.T(lang, i18n.KeyProjectOpenDialogTitle),
				DefaultPath: defaultDir,
				Multiple:    false,
				Filters: []mygo.FileFilter{
					{
						Name:       i18n.T(lang, i18n.KeyProjectDialogFilter),
						Extensions: []string{"json"},
					},
				},
			})
			if err != nil || len(paths) == 0 {
				return "", err
			}
			return paths[0], nil
		})
		shell.SetPickSaveProject(func(defaultPath string) (string, error) {
			watchdog.Pause()
			defer watchdog.Resume()
			lang := i18n.ResolveLanguage(shell.Settings().Language, i18n.DetectSystemLocale())
			return mygo.Dialog.Save(mygo.SaveDialogOptions{
				Parent:            win,
				Title:             i18n.T(lang, i18n.KeyProjectSaveDialogTitle),
				DefaultPath:       defaultPath,
				CreateDirectories: true,
				Filters: []mygo.FileFilter{
					{
						Name:       i18n.T(lang, i18n.KeyProjectDialogFilter),
						Extensions: []string{"json"},
					},
				},
			})
		})
		shell.SetPickRelocateFile(func(defaultDir string) (string, error) {
			watchdog.Pause()
			defer watchdog.Resume()
			lang := i18n.ResolveLanguage(shell.Settings().Language, i18n.DetectSystemLocale())
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:      win,
				Title:       i18n.T(lang, i18n.KeyMediaRelocateDialogTitle),
				DefaultPath: defaultDir,
				Multiple:    false,
				Filters: []mygo.FileFilter{
					{
						Name:       i18n.T(lang, i18n.KeyMediaBinPickerFilter),
						Extensions: media.VideoExtensions(),
					},
				},
			})
			if err != nil || len(paths) == 0 {
				return "", err
			}
			return paths[0], nil
		})
		shell.SetTaskbarProgress(func(active bool, fraction float64) {
			if !active {
				win.SetProgressBar(mygo.ProgressBar{})
				return
			}
			state := mygo.ProgressNormal
			if fraction < 0 {
				state = mygo.ProgressIndeterminate
				fraction = 0
			}
			win.SetProgressBar(mygo.ProgressBar{
				State: state,
				Value: min(max(fraction, 0), 1),
			})
		})
		shell.BindWindowControls(
			win.Minimize,
			func() {
				if win.IsMaximized() {
					win.Unmaximize()
				} else {
					win.Maximize()
				}
			},
			win.IsMaximized,
			win.Close,
		)

		trayLang := i18n.ResolveLanguage(shell.Settings().Language, i18n.DetectSystemLocale())
		onShow := func() {
			presentWindow(win)
		}
		onSettings := func() {
			shell.OpenSettings()
			presentWindow(win)
		}
		onQuit := func() {
			if shell.RequestAppQuit() {
				forceClosing.Store(true)
				win.Close()
				return
			}
			presentWindow(win)
		}
		trayMenu := buildTrayMenu(trayLang, onShow, onSettings, onQuit)
		tray, trayErr := mygo.NewTray(mygo.TrayOptions{
			ID:             meta.Name,
			Icon:           assets.TrayIconPNG(),
			IconIsTemplate: true,
			ToolTip:        meta.DisplayName,
			Menu:           trayMenu,
		})
		if trayErr != nil {
			applog.Warn("failed to initialize system tray", "err", trayErr)
		}
		if tray != nil {
			tray.OnClick(onShow)
			shell.SetOnLanguageChanged(func(lang i18n.Language) {
				tray.SetMenu(buildTrayMenu(lang, onShow, onSettings, onQuit))
			})
		}

		if loadedSettings.AutoCheckUpdates {
			go func() {
				timer := time.NewTimer(2 * time.Second)
				defer timer.Stop()
				select {
				case <-startupDone:
					return
				case <-timer.C:
					updaterState.CheckAsync(false)
				}
			}()
		}
	})

	runErr := mygo.App.Run()
	cancelStartup()
	if watchdog != nil {
		watchdog.Stop()
	}
	clearCacheOnExit := shell.ShouldClearCacheOnExit()
	shell.Close()
	if clearCacheOnExit {
		_ = settings.ClearDir(paths.CacheDir)
	}
	if runErr != nil {
		applog.Error("application exited with error", "err", runErr)
	} else {
		applog.Info("application shutting down")
	}
	return runErr
}

func buildTrayMenu(lang i18n.Language, onShow, onSettings, onQuit func()) *mygo.Menu {
	return mygo.NewMenu([]*mygo.MenuItem{
		{
			Label: i18n.T(lang, i18n.KeyTrayShow),
			Click: func(*mygo.MenuItem, *mygo.Window) {
				if onShow != nil {
					onShow()
				}
			},
		},
		{
			Label: i18n.T(lang, i18n.KeyTraySettings),
			Click: func(*mygo.MenuItem, *mygo.Window) {
				if onSettings != nil {
					onSettings()
				}
			},
		},
		mygo.Separator(),
		{
			Label: i18n.T(lang, i18n.KeyTrayQuit),
			Click: func(*mygo.MenuItem, *mygo.Window) {
				if onQuit != nil {
					onQuit()
				}
			},
		},
	})
}

func revealPath(path string, shellReveal func(string) error, fallbackReveal func(string)) error {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if _, err := os.Stat(absPath); err != nil {
		return err
	}
	if shellReveal != nil {
		if err := shellReveal(absPath); err == nil {
			return nil
		} else {
			applog.Warn("native shell reveal failed; falling back", "path", absPath, "err", err)
		}
	}
	if fallbackReveal != nil {
		fallbackReveal(absPath)
	}
	return nil
}
