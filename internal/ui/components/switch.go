package components

import (
	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/ui/theme"
)

const (
	switchWidth  float32 = 36
	switchHeight float32 = 20
	switchInset  float32 = 2
)

// Switch renders a shadcn-style monochrome toggle switch built on SwitchBase.
// When enabled, the track uses pal.Accent (white in dark mode, black in light mode)
// and the knob dot uses pal.AccentText (black in dark mode, white in light mode)
// so contrast is always crisp and unambiguous.
func Switch(c *mygoui.Context, pal theme.Palette, on *bool, label string) mygoui.Element {
	sw := mygoui.SwitchBase(c, on).
		Size(switchWidth, switchHeight).
		Radius(switchHeight / 2).
		Cursor(mygoui.CursorPointer)
	if label != "" {
		sw = sw.Label(label)
	}

	target := float32(0)
	if *on {
		target = 1
	}
	pos := sw.Animate("knob", target, theme.Motion.Standard)

	offTrack := pal.SurfaceHover
	trackColor := offTrack.Mix(pal.Accent, pos)
	sw = sw.Background(trackColor)
	if pos < 0.5 {
		sw = sw.Border(1, pal.Border)
	}

	knobColor := SwitchKnobColor(pal, pos)
	sw.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
		diameter := r.H - 2*switchInset
		knob := mygoui.Rect{
			X: r.X + switchInset + pos*(r.W-r.H),
			Y: r.Y + switchInset,
			W: diameter,
			H: diameter,
		}
		p.Fill(knob, knobColor, diameter/2)
	})

	return sw
}

// SwitchKnobColor returns the monochrome knob dot color for a switch at animation position pos in [0, 1].
// At pos == 1 (enabled), it returns pal.AccentText (black on white track in dark mode; white on black track in light mode).
// At pos == 0 (disabled), it returns a high-contrast neutral dot color against the muted track.
func SwitchKnobColor(pal theme.Palette, pos float32) mygoui.Color {
	offKnob := pal.Text
	if !pal.Dark {
		offKnob = pal.Background
	}
	return offKnob.Mix(pal.AccentText, pos)
}
