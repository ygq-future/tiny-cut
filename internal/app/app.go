package app

import (
	"fmt"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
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
	return mygo.WindowOptions{
		Title:           meta.Name,
		Width:           1280,
		Height:          760,
		MinWidth:        1024,
		MinHeight:       640,
		BackgroundColor: "light-dark(#f5f5f7, #141416)",
		StateKey:        "main",
		Content: ui.View(func(c *ui.Context) {
			ui.Column(c).Fill().Center().Gap(8).Children(func() {
				ui.Text(c, meta.VersionString())
			})
		}),
	}
}

// Run starts the MyGo desktop application shell.
func Run() error {
	meta := NewMetadata()
	mygo.App.WhenReady(func() {
		mygo.NewWindow(DefaultWindowOptions(meta))
	})
	return mygo.App.Run()
}
