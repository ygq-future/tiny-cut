package components

import (
	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/ui/theme"
)

// HoverColorAnimation returns the NonMotion color interpolation curve for
// interactive hover and press transitions.
func HoverColorAnimation(pressed bool) mygoui.Animation {
	dur := theme.Motion.Hover
	if pressed {
		dur = theme.Motion.Press
	}
	return mygoui.Animation{
		Duration:  dur,
		Ease:      mygoui.EaseOut,
		NonMotion: true,
	}
}

// Tooltip attaches a monochrome floating tooltip (with optional shortcut keycap)
// to anchor using mygo's TooltipBase delay/warm-switch/dismiss lifecycle.
func Tooltip(c *mygoui.Context, pal theme.Palette, anchor mygoui.Element, text, shortcut string) mygoui.Element {
	if text == "" && shortcut == "" {
		return mygoui.Element{}
	}
	desc := text
	if desc == "" {
		desc = shortcut
	} else if shortcut != "" {
		desc = text + " (" + shortcut + ")"
	}
	anchor.Description(desc)

	shadowAlpha := float32(0.16)
	if pal.Dark {
		shadowAlpha = 0.32
	}

	return mygoui.TooltipBase(c, anchor, func(tip mygoui.Element) {
		tip.
			AttachTo(anchor, mygoui.AnchorTop, mygoui.AnchorBottom).
			Margin(0, 0, theme.Spacing.TooltipOffset, 0).
			Row().
			AlignItems(mygoui.Center).
			Gap(theme.Spacing.SM).
			Padding(theme.Spacing.TooltipPadY, theme.Spacing.TooltipPadX).
			Radius(theme.Radius.MD).
			Background(pal.TooltipBg).
			Border(1, pal.TooltipBorder).
			Shadow(0, 6, 16, 0, mygoui.RGBA(0, 0, 0, shadowAlpha)).
			Transition(mygoui.ElementTransition{
				Duration: theme.Motion.Fast,
				Ease:     mygoui.EaseOut,
				Enter:    &mygoui.Motion{Y: 2, Opacity: 0, Flip: true},
			}).
			Children(func() {
				if text != "" {
					mygoui.Text(c, text).
						SingleLine().
						FontSize(theme.Typography.SizeXS).
						FontWeight(theme.Typography.WeightMedium).
						TextColor(pal.TooltipText)
				}
				if shortcut != "" {
					mygoui.Row(c).
						Padding(theme.Spacing.KbdPadY, theme.Spacing.KbdPadX).
						Radius(theme.Radius.SM).
						Background(pal.TooltipKbdBg).
						Border(1, pal.TooltipBorder).
						Children(func() {
							mygoui.Text(c, shortcut).
								SingleLine().
								Font(theme.Typography.MonoFamily).
								FontSize(theme.Typography.SizeXS).
								FontWeight(theme.Typography.WeightMedium).
								TextColor(pal.TooltipKbdText)
						})
				}
			})
	})
}
