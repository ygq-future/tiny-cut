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
	Variant   ButtonVariant
	Size      ButtonSize
	Disabled  bool
	Active    bool
	FillWidth bool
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

	btn := mygoui.ButtonBase(c).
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

	var textColor mygoui.Color
	switch opts.Variant {
	case ButtonPrimary:
		bg := pal.Accent
		if pressed {
			bg = pal.AccentPressed
		} else if hovered {
			bg = pal.AccentHover
		}
		btn = btn.Background(bg)
		textColor = pal.AccentText
	case ButtonGhost:
		if pressed {
			btn = btn.Background(pal.ControlPressed)
		} else if hovered {
			btn = btn.Background(pal.ControlHover)
		}
		textColor = pal.TextMuted
		if hovered || pressed {
			textColor = pal.Text
		}
	case ButtonTitleBar:
		if pressed {
			btn = btn.Background(pal.ControlPressed)
		} else if hovered {
			btn = btn.Background(pal.ControlHover)
		}
		textColor = pal.TitleBarButtonText
		if opts.Disabled {
			textColor = pal.TextMuted
		} else if hovered || pressed {
			textColor = pal.Text
		}
	default:
		bg := pal.SurfaceElevated
		border := pal.Border
		switch {
		case pressed:
			bg = pal.ControlPressed
			border = pal.BorderHover
		case opts.Active:
			bg = pal.BadgeBg
			border = pal.BorderHover
			if hovered {
				bg = pal.ControlHover
			}
		case hovered:
			bg = pal.ControlHover
			border = pal.BorderHover
		}
		btn = btn.Background(bg).Border(1, border)
		textColor = pal.Text
	}

	btn.Children(func() {
		mygoui.Text(c, label).
			SingleLine().
			FontSize(fontSize).
			FontWeight(theme.Typography.WeightMedium).
			TextColor(textColor)
	})

	return btn
}
