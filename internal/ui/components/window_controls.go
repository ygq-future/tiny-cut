package components

import (
	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/ui/theme"
)

// WindowControlsConfig wires embedded rounded titlebar window control buttons.
type WindowControlsConfig struct {
	MinimizeLabel string
	MaximizeLabel string
	RestoreLabel  string
	CloseLabel    string
	IsMaximized   bool
	OnMinimize    func()
	OnMaximize    func()
	OnClose       func()
}

// WindowControls renders embedded shadcn-style monochrome minimize, maximize/restore,
// and close buttons matching the compact rounded title bar chrome.
func WindowControls(c *mygoui.Context, pal theme.Palette, cfg WindowControlsConfig) {
	mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
		if windowControlBtn(c, pal, "win-min", cfg.MinimizeLabel, func(p *mygoui.Painter, r mygoui.Rect, fg mygoui.Color) {
			y := r.Y + r.H/2
			p.Line(r.X+7, y, r.X+r.W-7, y, 1.25, fg)
		}).Clicked() && cfg.OnMinimize != nil {
			cfg.OnMinimize()
		}

		maxLabel := cfg.MaximizeLabel
		if cfg.IsMaximized && cfg.RestoreLabel != "" {
			maxLabel = cfg.RestoreLabel
		}
		if windowControlBtn(c, pal, "win-max", maxLabel, func(p *mygoui.Painter, r mygoui.Rect, fg mygoui.Color) {
			if cfg.IsMaximized {
				// Overlapping restore squares
				back := mygoui.Rect{X: r.X + 8.5, Y: r.Y + 6.5, W: 7.5, H: 7.5}
				front := mygoui.Rect{X: r.X + 6.5, Y: r.Y + 8.5, W: 7.5, H: 7.5}
				p.Stroke(back, fg, 1.5, 1.1)
				p.Fill(front, pal.TitleBarBg, 1.5)
				p.Stroke(front, fg, 1.5, 1.1)
				return
			}
			box := mygoui.Rect{X: r.X + 7, Y: r.Y + 7, W: r.W - 14, H: r.H - 14}
			p.Stroke(box, fg, 1.5, 1.2)
		}).Clicked() && cfg.OnMaximize != nil {
			cfg.OnMaximize()
		}

		if windowControlBtn(c, pal, "win-close", cfg.CloseLabel, func(p *mygoui.Painter, r mygoui.Rect, fg mygoui.Color) {
			pad := float32(7.5)
			p.StrokePolyline([][2]float32{
				{r.X + pad, r.Y + pad},
				{r.X + r.W - pad, r.Y + r.H - pad},
			}, 1.25, fg)
			p.StrokePolyline([][2]float32{
				{r.X + r.W - pad, r.Y + pad},
				{r.X + pad, r.Y + r.H - pad},
			}, 1.25, fg)
		}).Clicked() && cfg.OnClose != nil {
			cfg.OnClose()
		}
	})
}

func windowControlBtn(
	c *mygoui.Context,
	pal theme.Palette,
	key string,
	label string,
	paintIcon func(p *mygoui.Painter, r mygoui.Rect, fg mygoui.Color),
) mygoui.Element {
	btnCtx := c
	if key != "" {
		btnCtx = c.Key(key)
	}
	btn := mygoui.ButtonBase(btnCtx).
		Size(24, 24).
		Radius(theme.Radius.MD).
		Center().
		Cursor(mygoui.CursorPointer)
	if label != "" {
		btn = btn.Label(label)
	}

	hovered := btn.Hovered()
	pressed := btn.Pressed()
	anim := HoverColorAnimation(pressed)

	targetBG := mygoui.Transparent
	targetFG := pal.TitleBarButtonText
	if pressed {
		targetBG = pal.ControlPressed.Alpha(0.88)
		targetFG = pal.Text
	} else if hovered {
		targetBG = pal.ControlHover.Alpha(0.76)
		targetFG = pal.Text
	}

	animBG := btn.AnimateColor("wctrl-bg", targetBG, anim)
	if animBG.A > 0 {
		btn = btn.Background(animBG)
	}
	fg := btn.AnimateColor("wctrl-fg", targetFG, anim)

	if label != "" {
		Tooltip(c, pal, btn, label, "")
	}

	btn.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
		paintIcon(p, r, fg)
	})
	return btn
}
