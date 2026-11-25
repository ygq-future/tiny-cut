package app

import (
	"context"
	"fmt"
	"os"

	"github.com/egoist/mygo"
	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/media"
	appUI "tiny-cut/internal/ui"
)

// Name is the canonical application name.
const Name = "tiny-cut"

// Version is the application semantic version, overridden at build time via -ldflags.
var Version = "0.1.0"

// Metadata describes runtime build identity for diagnostics and CLI version output.
type Metadata struct {
	Name    string
	Version string
}

// NewMetadata returns the current application identity metadata.
func NewMetadata() Metadata {
	return Metadata{
		Name:    Name,
		Version: Version,
	}
}

// VersionString formats the canonical single-line version banner.
func (m Metadata) VersionString() string {
	return fmt.Sprintf("%s v%s", m.Name, m.Version)
}

// DefaultWindowOptions builds the baseline main-window configuration for tiny-cut.
func DefaultWindowOptions(meta Metadata) mygo.WindowOptions {
	return WindowOptionsWithSetup(meta, nil)
}

// WindowOptionsWithSetup builds the main-window configuration, rendering the
// FFmpeg setup overlay when setup is non-nil and binaries are not yet ready.
func WindowOptionsWithSetup(meta Metadata, setup *appUI.FFmpegSetupState) mygo.WindowOptions {
	return mygo.WindowOptions{
		Title:           meta.Name,
		Width:           1280,
		Height:          760,
		MinWidth:        1024,
		MinHeight:       640,
		BackgroundColor: "light-dark(#f5f5f7, #141416)",
		StateKey:        "main",
		Content: mygoui.View(func(c *mygoui.Context) {
			if setup != nil && !setup.Ready() {
				appUI.RenderFFmpegSetup(c, setup)
				return
			}
			mygoui.Column(c).Fill().Center().Gap(8).Children(func() {
				mygoui.Text(c, meta.VersionString())
			})
		}),
	}
}

// Run starts the MyGo desktop application shell.
func Run() error {
	meta := NewMetadata()

	paths, err := ResolveCurrentDataPaths()
	if err != nil {
		return fmt.Errorf("resolve data paths: %w", err)
	}
	if err := paths.EnsureDirs(); err != nil {
		return fmt.Errorf("prepare data directories: %w", err)
	}

	discover := func() media.Binaries {
		return media.DiscoverBinaries(media.DiscoverOptions{
			ExeDir:        paths.ExeDir,
			AppDataBinDir: paths.BinDir,
		})
	}
	initialBins := discover()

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
			OpenDir: func(dir string) error {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					return err
				}
				return mygo.Shell.OpenPath(dir)
			},
		})
	}

	mygo.App.WhenReady(func() {
		mygo.NewWindow(WindowOptionsWithSetup(meta, setupState))
	})
	return mygo.App.Run()
}
