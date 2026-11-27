package components

import (
	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/ui/theme"
)

// RadioOption describes a single selectable item in a RadioGroup.
type RadioOption[T comparable] struct {
	Value T
	Label string
}

// RadioGroup renders a compact shadcn-style monochrome segmented radio group
// with a smoothly sliding active indicator built on RadioGroup + RadioBase.
// It returns true if the user selected a new value on this frame.
func RadioGroup[T comparable](
	c *mygoui.Context,
	pal theme.Palette,
	groupLabel string,
	selected *T,
	options []RadioOption[T],
) bool {
	changed := false
	var activeBounds mygoui.Rect

	group := mygoui.RadioGroup(c, func() {
		for _, opt := range options {
			active := *selected == opt.Value
			item := mygoui.RadioBase(c, selected, opt.Value).
				Height(24).
				Padding(0, 10).
				Radius(theme.Radius.SM).
				Center().
				Cursor(mygoui.CursorPointer)

			ib := item.LayoutBounds()
			if active {
				activeBounds = ib
			}

			activeTarget := float32(0)
			if active {
				activeTarget = 1
			}
			activeAnim := item.Animate("radio-active", activeTarget, theme.Motion.Standard)

			hovered := item.Hovered()
			pressed := item.Pressed()
			hoverBG := mygoui.Transparent
			if !active && hovered {
				hoverBG = pal.SurfaceHover
			}
			animBG := item.AnimateColor("radio-hover-bg", hoverBG, HoverColorAnimation(pressed))

			if active && ib.W == 0 {
				// First-frame fallback before LayoutBounds is populated.
				item = item.Background(pal.Accent)
			} else if !active && animBG.A > 0 {
				item = item.Background(animBG)
			}

			idleTarget := pal.TextMuted
			if !active && hovered {
				idleTarget = pal.Text
			}
			idleText := item.AnimateColor("radio-idle-fg", idleTarget, HoverColorAnimation(pressed))
			textColor := idleText.Mix(pal.AccentText, activeAnim)

			item.Children(func() {
				mygoui.Text(c, opt.Label).
					SingleLine().
					FontSize(theme.Typography.SizeSM).
					FontWeight(theme.Typography.WeightMedium).
					TextColor(textColor)
			})

			if item.Changed() {
				changed = true
			}
		}
	}).
		Row().
		Gap(2).
		Padding(2).
		Background(pal.SurfaceElevated).
		Border(1, pal.Border).
		Radius(theme.Radius.MD)

	if groupLabel != "" {
		group.Label(groupLabel)
	}

	gb := group.LayoutBounds()
	if gb.W > 0 && activeBounds.W > 0 {
		targetX := activeBounds.X - gb.X
		targetY := activeBounds.Y - gb.Y
		targetW := activeBounds.W
		targetH := activeBounds.H

		animX := group.Animate("radio-ind-x", targetX, theme.Motion.Standard)
		animW := group.Animate("radio-ind-w", targetW, theme.Motion.Standard)

		group.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
			pill := mygoui.Rect{
				X: r.X + animX,
				Y: r.Y + targetY,
				W: animW,
				H: targetH,
			}
			p.Fill(pill, pal.Accent, theme.Radius.SM)
		})
	}

	return changed
}
