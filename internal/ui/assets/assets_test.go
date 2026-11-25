package assets

import (
	"bytes"
	"image/png"
	"testing"
)

func TestEmbeddedIconsValid(t *testing.T) {
	if svg := AppIconSVG(); svg == nil || len(svg.Unsupported()) > 0 {
		t.Fatalf("invalid AppIconSVG: %v", svg)
	}
	if svg := MarkSVG(); svg == nil || len(svg.Unsupported()) > 0 {
		t.Fatalf("invalid MarkSVG: %v", svg)
	}

	trayBytes := TrayIconPNG()
	if len(trayBytes) == 0 {
		t.Fatal("TrayIconPNG is empty")
	}
	img, err := png.Decode(bytes.NewReader(trayBytes))
	if err != nil {
		t.Fatalf("decode TrayIconPNG: %v", err)
	}
	b := img.Bounds()
	if b.Dx() != 32 || b.Dy() != 32 {
		t.Fatalf("expected 32x32 tray PNG, got %dx%d", b.Dx(), b.Dy())
	}
}
