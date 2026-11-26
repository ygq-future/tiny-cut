package components

import (
	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/ui/theme"
)

// Spinner renders a strictly monochrome GPU progress indicator at size DIPs.
func Spinner(c *mygoui.Context, pal theme.Palette, size float32, label string, muted bool) mygoui.Element {
	color := pal.Text
	if muted {
		color = pal.TextMuted
	}
	el := mygoui.Spinner(c).
		Size(size, size).
		TextColor(color)
	if label != "" {
		el = el.Label(label)
	}
	return el
}

// ProgressBar renders a monochrome progress bar that smoothly interpolates determinate
// fraction updates in [0, 1] using a critically-damped spring, or shows indeterminate
// motion when fraction < 0.
func ProgressBar(c *mygoui.Context, pal theme.Palette, key string, fraction float64, height float32) mygoui.Element {
	box := mygoui.Box(c).Key(key).FillWidth().Height(height)
	if fraction < 0 {
		box.Children(func() {
			mygoui.Progress(c, -1).Fill().Background(pal.Border).TextColor(pal.Accent)
		})
		return box
	}
	target := float32(min(max(fraction, 0), 1))
	display := box.AnimateTo("progress-value", target, mygoui.Animation{
		Spring: mygoui.SpringOptions{
			Duration:  theme.Motion.ProgressSpringDuration,
			Bounce:    0,
			Precision: 0.0005,
		},
	})
	display = min(max(display, 0), 1)
	box.Children(func() {
		mygoui.Progress(c, float64(display)).Fill().Background(pal.Border).TextColor(pal.Accent)
	})
	return box
}

// LoadingOverlay renders a container-scoped monochrome loading veil with smooth 120ms
// enter/exit fade. It covers and absorbs clicks strictly inside its parent container without
// blocking sibling regions of the window.
func LoadingOverlay(c *mygoui.Context, pal theme.Palette, active bool, label string) {
	anchor := mygoui.Box(c)
	target := float32(0)
	if active {
		target = 1
	}
	progress := anchor.Animate("loading-overlay", target, theme.Motion.Fast)
	if !active && progress <= 0.001 {
		return
	}

	veil := mygoui.Box(c).
		Absolute().
		Left(0).
		Top(0).
		Right(0).
		Bottom(0).
		Center().
		Background(pal.Surface.Alpha(0.78 * progress)).
		Opacity(progress)

	if active {
		_ = veil.Clicked()
	} else {
		veil = veil.PassThrough()
	}

	scale := 0.97 + 0.03*progress
	veil.Children(func() {
		pill := mygoui.Row(c).
			Padding(theme.Spacing.MD, theme.Spacing.LG).
			Gap(theme.Spacing.SM).
			AlignItems(mygoui.Center).
			Background(pal.SurfaceElevated).
			Border(1, pal.Border).
			Radius(theme.Radius.LG).
			Shadow(0, 8, 24, 0, mygoui.RGBA(0, 0, 0, 0.25*progress)).
			Scale(scale, scale)
		if !active {
			pill = pill.PassThrough()
		}
		pill.Children(func() {
			Spinner(c, pal, theme.Spacing.SpinnerSizeMD, label, false)
			if label != "" {
				mygoui.Text(c, label).
					SingleLine().
					FontSize(theme.Typography.SizeSM).
					FontWeight(theme.Typography.WeightMedium).
					TextColor(pal.Text)
			}
		})
	})
}
