package components

import (
	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/ui/theme"
)

// ModalOptions configures a single-layer shadcn-style Modal dialog.
type ModalOptions struct {
	Title          string
	CloseLabel     string
	MaxWidth       float32
	PreventDismiss bool
}

// Modal renders a clean single-layer dialog with smooth enter/exit transitions
// (fade, subtle scale, and vertical lift) over a dimmed backdrop using DialogBase.
func Modal(c *mygoui.Context, pal theme.Palette, open *bool, opts ModalOptions, content func()) mygoui.Element {
	// Persistent zero-size anchor keeps the animation clock alive across open -> close transitions.
	anchor := mygoui.Box(c)
	target := float32(0)
	if *open {
		target = 1
	}
	progress := anchor.Animate("modal-presence", target, theme.Motion.Standard)
	if !*open && progress <= 0.001 {
		return mygoui.Element{}
	}

	maxW := opts.MaxWidth
	if maxW <= 0 {
		maxW = theme.Spacing.ModalMaxWidth
	}

	visible := true
	panelEl := mygoui.DialogBase(c, &visible, func(backdrop, panel mygoui.Element) {
		backdrop.Background(mygoui.RGBA(0, 0, 0, 0.55*progress))

		scale := 0.96 + 0.04*progress
		liftY := (1 - progress) * 8

		panel.
			MaxWidth(maxW).
			FillWidth().
			Padding(theme.Spacing.LG).
			Gap(theme.Spacing.MD).
			Background(pal.Surface).
			Border(1, pal.Border).
			Radius(theme.Radius.XL).
			Shadow(0, 12, 32, 0, mygoui.RGBA(0, 0, 0, 0.35*progress)).
			Opacity(progress).
			Scale(scale, scale).
			Translate(0, liftY)

		if opts.Title != "" || (opts.CloseLabel != "" && !opts.PreventDismiss) {
			mygoui.Row(c).FillWidth().AlignItems(mygoui.Center).Gap(theme.Spacing.SM).Children(func() {
				if opts.Title != "" {
					mygoui.Text(c, opts.Title).
						FontSize(theme.Typography.SizeLG).
						FontWeight(theme.Typography.WeightSemibold).
						TextColor(pal.Text).
						Grow(1)
				}
				if opts.CloseLabel != "" && !opts.PreventDismiss {
					if Button(c, pal, opts.CloseLabel, ButtonOptions{
						Variant: ButtonGhost,
						Size:    ButtonSizeXS,
					}).Clicked() {
						*open = false
					}
				}
			})
		}

		if content != nil {
			content()
		}
	})

	// Propagate backdrop-click or Escape dismissal back to *open so the exit animation plays.
	if !opts.PreventDismiss && !visible && *open {
		*open = false
	}

	return panelEl
}
