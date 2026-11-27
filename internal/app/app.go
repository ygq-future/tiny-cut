package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/egoist/mygo"
	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/project"
	"tiny-cut/internal/settings"
	appUI "tiny-cut/internal/ui"
	"tiny-cut/internal/ui/assets"
	"tiny-cut/internal/ui/theme"
)

// Name is the canonical application slug for directories, binaries, and CLI version output.
const Name = "tiny-cut"

// DisplayName is the canonical user-facing application name shown in window titles, UI, and tray.
const DisplayName = "TinyCut"

// Version is the application semantic version, overridden at build time via -ldflags.
var Version = "0.1.0"

// Metadata describes runtime build identity for diagnostics and CLI version output.
type Metadata struct {
	Name        string
	DisplayName string
	Version     string
}

// NewMetadata returns the current application identity metadata.
func NewMetadata() Metadata {
	return Metadata{
		Name:        Name,
		DisplayName: DisplayName,
		Version:     Version,
	}
}

// VersionString formats the canonical single-line version banner.
func (m Metadata) VersionString() string {
	return fmt.Sprintf("%s v%s", m.Name, m.Version)
}

// DefaultWindowOptions builds the baseline main-window configuration for tiny-cut.
func DefaultWindowOptions(meta Metadata) mygo.WindowOptions {
	shell := appUI.NewShellState(appUI.ShellConfig{
		AppVersion: meta.Version,
		Initial:    settings.Default(),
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

	settingsPath := settings.FilePath(paths.Root)
	loadedSettings, _ := settings.Load(settingsPath)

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
		absPath, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		if _, err := os.Stat(absPath); err != nil {
			return err
		}
		mygo.Shell.ShowItemInFolder(absPath)
		return nil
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

	shell = appUI.NewShellState(appUI.ShellConfig{
		AppVersion:   meta.Version,
		DataRoot:     paths.Root,
		CacheDir:     paths.CacheDir,
		Portable:     paths.Portable,
		SystemLocale: i18n.DetectSystemLocale(),
		SettingsPath: settingsPath,
		AutosavePath: project.AutosavePath(paths.Root),
		Initial:      loadedSettings,
		InitialBins:  initialBins,
		Setup:        setupState,
		Discover:     discover,
		OpenDir:      openDir,
		RevealFile:   revealFile,
		PlayFile:     playFile,
	})

	var mainWin *mygo.Window
	mygo.App.OnSecondInstance(func(_ []string, _ string) {
		if mainWin != nil {
			presentWindow(mainWin)
		}
	})

	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(WindowOptionsWithShell(meta, shell))
		mainWin = win
		win.OnClosed(func() {
			mainWin = nil
		})
		applyProcessWindowIcons()
		var forceClosing atomic.Bool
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
		shell.SetPickOpenProject(func(defaultDir string) (string, error) {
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
		tray, _ := mygo.NewTray(mygo.TrayOptions{
			ID:             meta.Name,
			Icon:           assets.TrayIconPNG(),
			IconIsTemplate: true,
			ToolTip:        meta.DisplayName,
			Menu:           trayMenu,
		})
		if tray != nil {
			tray.OnClick(onShow)
			shell.SetOnLanguageChanged(func(lang i18n.Language) {
				tray.SetMenu(buildTrayMenu(lang, onShow, onSettings, onQuit))
			})
		}
	})

	runErr := mygo.App.Run()
	shell.Close()
	if shell.Settings().ClearCacheOnExit {
		_ = settings.ClearDir(paths.CacheDir)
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
