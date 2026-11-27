package components

import (
	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/ui/theme"
)

// ButtonVariant selects the visual hierarchy of a Button.
type ButtonVariant uint8

const (
	// ButtonDefault renders a restrained bordered surface button.
	ButtonDefault ButtonVariant = iota
	// ButtonPrimary renders a solid monochrome high-contrast primary button.
	ButtonPrimary
	// ButtonGhost renders a borderless chrome button (e.g. toolbar actions).
	ButtonGhost
	// ButtonTitleBar renders a borderless titlebar action with off-white/off-black resting text.
	ButtonTitleBar
)

// ButtonSize selects the compact height and horizontal padding of a Button.
type ButtonSize uint8

const (
	// ButtonSizeSM is the standard compact control size (28px height).
	ButtonSizeSM ButtonSize = iota
	// ButtonSizeXS is an ultra-compact chrome size (24px height, fits 36px title bars cleanly).
	ButtonSizeXS
	// ButtonSize2XS is an inline height-matched size (18px height) for SizeXS banner/status rows.
	ButtonSize2XS
	// ButtonSizeMD is a prominent CTA button size (32px height).
	ButtonSizeMD
)

// ButtonOptions configures a reusable shadcn-style monochrome Button.
type ButtonOptions struct {
	Key       string
	Variant   ButtonVariant
	Size      ButtonSize
	Disabled  bool
	Active    bool
	FillWidth bool
	Tooltip   string
	Shortcut  string
}

// Button renders a theme-aware monochrome button built on ButtonBase.
func Button(c *mygoui.Context, pal theme.Palette, label string, opts ButtonOptions) mygoui.Element {
	var height, padX, fontSize float32
	radius := theme.Radius.MD
	switch opts.Size {
	case ButtonSize2XS:
		height = 18
		padX = 6
		fontSize = theme.Typography.SizeXS
		radius = theme.Radius.SM
	case ButtonSizeXS:
		height = 24
		padX = 8
		fontSize = theme.Typography.SizeSM
	case ButtonSizeMD:
		height = 32
		padX = 14
		fontSize = theme.Typography.SizeBase
	default:
		height = 28
		padX = 10
		fontSize = theme.Typography.SizeSM
	}

	buildAndStyle := func(keyed bool) mygoui.Element {
		btnCtx := c
		if keyed && opts.Key != "" {
			btnCtx = c.Key(opts.Key)
		}
		btn := mygoui.ButtonBase(btnCtx).
			Height(height).
			Padding(0, padX).
			Radius(radius).
			Center().
			Disabled(opts.Disabled)

		if opts.FillWidth {
			btn = btn.FillWidth()
		}
		if !opts.Disabled {
			btn = btn.Cursor(mygoui.CursorPointer)
		}

		hovered := !opts.Disabled && btn.Hovered()
		pressed := !opts.Disabled && btn.Pressed()
		anim := HoverColorAnimation(pressed)

		var targetBG, targetBorder, targetFG mygoui.Color
		hasBorder := false

		switch opts.Variant {
		case ButtonPrimary:
			targetBG = pal.Accent
			if pressed {
				targetBG = pal.AccentPressed
			} else if hovered {
				targetBG = pal.AccentHover
			}
			targetFG = pal.AccentText
		case ButtonGhost:
			targetBG = mygoui.Transparent
			if pressed {
				targetBG = pal.ControlPressed
			} else if hovered {
				targetBG = pal.ControlHover
			}
			targetFG = pal.TextMuted
			if hovered || pressed {
				targetFG = pal.Text
			}
		case ButtonTitleBar:
			targetBG = mygoui.Transparent
			switch {
			case pressed:
				targetBG = pal.ControlPressed.Alpha(0.88)
			case hovered:
				targetBG = pal.ControlHover.Alpha(0.76)
			case opts.Active:
				targetBG = pal.ControlHover.Alpha(0.55)
			}
			targetFG = pal.TitleBarButtonText
			if opts.Disabled {
				targetFG = pal.TextMuted
			} else if hovered || pressed || opts.Active {
				targetFG = pal.Text
			}
		default:
			hasBorder = true
			targetBG = pal.SurfaceElevated
			targetBorder = pal.Border
			switch {
			case pressed:
				targetBG = pal.ControlPressed
				targetBorder = pal.BorderHover
			case opts.Active:
				targetBG = pal.BadgeBg
				targetBorder = pal.BorderHover
				if hovered {
					targetBG = pal.ControlHover
				}
			case hovered:
				targetBG = pal.ControlHover
				targetBorder = pal.BorderHover
			}
			targetFG = pal.Text
		}

		animBG := btn.AnimateColor("btn-bg", targetBG, anim)
		if animBG.A > 0 {
			btn = btn.Background(animBG)
		}
		if hasBorder {
			animBorder := btn.AnimateColor("btn-border", targetBorder, anim)
			btn = btn.Border(1, animBorder)
		}
		textColor := btn.AnimateColor("btn-fg", targetFG, anim)

		btn.Children(func() {
			mygoui.Text(c, label).
				SingleLine().
				FontSize(fontSize).
				FontWeight(theme.Typography.WeightMedium).
				TextColor(textColor)
		})

		return btn
	}

	hasTooltip := opts.Tooltip != "" || opts.Shortcut != ""
	var btn mygoui.Element
	if hasTooltip {
		wrapCtx := c
		if opts.Key != "" {
			wrapCtx = c.Key(opts.Key)
		}
		wrap := mygoui.Box(wrapCtx).Shrink(0)
		if opts.FillWidth {
			wrap = wrap.FillWidth()
		}
		wrap.Children(func() {
			btn = buildAndStyle(false)
		})
		if opts.Disabled {
			Tooltip(c, pal, wrap, opts.Tooltip, opts.Shortcut)
		} else {
			Tooltip(c, pal, btn, opts.Tooltip, opts.Shortcut)
		}
	} else {
		btn = buildAndStyle(true)
	}

	return btn
}
