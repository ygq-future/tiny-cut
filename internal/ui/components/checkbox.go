package components

import (
	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/ui/theme"
)

const checkboxBoxSize float32 = 16

// Checkbox renders a shadcn-style monochrome checkbox with an inline label built on CheckboxBase.
func Checkbox(c *mygoui.Context, pal theme.Palette, checked *bool, label string) mygoui.Element {
	cb := mygoui.CheckboxBase(c, checked).
		Gap(theme.Spacing.SM).
		AlignItems(mygoui.Center).
		Cursor(mygoui.CursorPointer)
	if label != "" {
		cb = cb.Label(label)
	}

	target := float32(0)
	if *checked {
		target = 1
	}
	progress := cb.Animate("checked", target, theme.Motion.Fast)
	hovered := cb.Hovered()
	pressed := cb.Pressed()

	hoverBorder := pal.Border
	if hovered || pressed {
		hoverBorder = pal.BorderHover
	}
	animBorder := cb.AnimateColor("cb-border", hoverBorder, HoverColorAnimation(pressed))

	cb.Children(func() {
		boxBg := pal.SurfaceElevated.Mix(pal.Accent, progress)
		border := animBorder.Mix(pal.Accent, progress)

		box := mygoui.Box(c).
			Size(checkboxBoxSize, checkboxBoxSize).
			Radius(theme.Radius.SM).
			Background(boxBg).
			Border(1, border)

		box.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
			if progress <= 0.05 {
				return
			}
			check := (&mygoui.Path{}).
				MoveTo(r.X+r.W*0.24, r.Y+r.H*0.52).
				LineTo(r.X+r.W*0.43, r.Y+r.H*0.72).
				LineTo(r.X+r.W*0.78, r.Y+r.H*0.30).
				Trim(0, progress)
			p.StrokePath(check, 1.75, pal.AccentText.Alpha(progress))
		})

		if label != "" {
			mygoui.Text(c, label).
				FontSize(theme.Typography.SizeSM).
				TextColor(pal.Text)
		}
	})

	return cb
}
