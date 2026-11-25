package assets

import (
	_ "embed"
	"sync"

	mygoui "github.com/egoist/mygo/ui"
)

var (
	//go:embed files/app-icon.svg
	appIconSVGBytes []byte

	//go:embed files/mark.svg
	markSVGBytes []byte

	//go:embed files/tray-32.png
	trayIconPNG []byte

	parseOnce  sync.Once
	appIconSVG *mygoui.SVG
	markSVG    *mygoui.SVG
)

func ensureParsed() {
	parseOnce.Do(func() {
		appIconSVG = mygoui.MustParseSVG(appIconSVGBytes)
		markSVG = mygoui.MustParseSVG(markSVGBytes)
	})
}

// AppIconSVG returns the parsed full rounded-squircle monochrome application icon SVG.
func AppIconSVG() *mygoui.SVG {
	ensureParsed()
	return appIconSVG
}

// MarkSVG returns the parsed transparent monochrome brand mark SVG for titlebar and UI chrome.
func MarkSVG() *mygoui.SVG {
	ensureParsed()
	return markSVG
}

// TrayIconPNG returns the 32x32 (@2x) monochrome template PNG bytes for the system tray.
func TrayIconPNG() []byte {
	return trayIconPNG
}
