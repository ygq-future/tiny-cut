package ui

import (
	"fmt"
	mygoui "github.com/egoist/mygo/ui"
	"tiny-cut/internal/i18n"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/components"
	"tiny-cut/internal/ui/theme"
)

func drawTrimHUD(
	p *mygoui.Painter,
	r mygoui.Rect,
	pal theme.Palette,
	lang i18n.Language,
	hud TrimHUDState,
	laneTop float32,
	alpha float32,
) {
	labelKey := i18n.KeyTimelineTrimIn
	if hud.IsRight {
		labelKey = i18n.KeyTimelineTrimOut
	}
	text := fmt.Sprintf("%s: %s (%s)",
		i18n.T(lang, labelKey),
		timeline.FormatTimecode(hud.SourceTime),
		timeline.FormatTrimDelta(hud.Delta),
	)
	drawTimelineFloatingHUD(p, r, pal, text, float32(hud.AnchorX), laneTop, alpha)
}

func drawTimelineFloatingHUD(
	p *mygoui.Painter,
	r mygoui.Rect,
	pal theme.Palette,
	text string,
	anchorLocalX, laneTop, alpha float32,
) {
	span := mygoui.Span{
		Text:     text,
		Font:     theme.Typography.MonoFamily,
		Features: theme.Typography.TabularNums,
		Size:     theme.Typography.SizeXS,
		Weight:   theme.Typography.WeightMedium,
		Color:    pal.PreviewOverlayText.Alpha(alpha),
	}
	tw, th := p.MeasureText(0, span)
	padX := float32(7)
	padY := float32(3)
	pillW := tw + padX*2
	pillH := th + padY*2
	slideY := (1 - alpha) * 4

	pillX := clampFloat32(r.X+anchorLocalX-pillW*0.5, r.X+4, max(r.X+r.W-pillW-4, r.X+4))
	pillY := max(laneTop-pillH-6+slideY, r.Y+2)

	pillRect := mygoui.Rect{X: pillX, Y: pillY, W: pillW, H: pillH}
	p.Fill(pillRect, pal.PreviewOverlayBg.Alpha(alpha), theme.Radius.SM)
	p.Stroke(pillRect, pal.Border.Alpha(alpha), theme.Radius.SM, 1)
	p.RichText(pillX+padX, pillY+padY, 0, span)
}

func drawSplitPointMarkers(
	p *mygoui.Painter,
	r mygoui.Rect,
	frame timelineRenderFrame,
	geom trackLaneGeometry,
) {
	if len(frame.splitPoints) == 0 {
		return
	}
	half := theme.Spacing.TimelineSplitMarkerSize * 0.5
	cy := splitHandleCenterY(geom.laneTop, geom.clipH)
	for _, sp := range frame.splitPoints {
		if frame.reorder.active && (sp.LeftClipID == frame.reorder.clipID || sp.RightClipID == frame.reorder.clipID) {
			continue
		}
		if _, animL := frame.clipAnims[sp.LeftClipID]; animL {
			continue
		}
		if _, animR := frame.clipAnims[sp.RightClipID]; animR {
			continue
		}
		sx := r.X + float32(frame.vp.TimeToX(sp.Time))
		if sx < r.X-10 || sx > r.X+r.W+10 {
			continue
		}
		p.Line(sx, geom.laneTop+1, sx, geom.laneTop+5, 1.25, frame.pal.BorderHover.Alpha(0.75))
		p.Line(sx, geom.laneTop+geom.clipH-5, sx, geom.laneTop+geom.clipH-1, 1.25, frame.pal.BorderHover.Alpha(0.75))
		diamond := (&mygoui.Path{}).
			MoveTo(sx, cy-half).
			LineTo(sx+half, cy).
			LineTo(sx, cy+half).
			LineTo(sx-half, cy).
			Close()
		p.FillPath(diamond, frame.pal.SurfaceElevated)
		p.StrokePath(diamond, 1, frame.pal.BorderHover)
	}
}

func drawSplitHoverOverlay(
	p *mygoui.Painter,
	r mygoui.Rect,
	frame timelineRenderFrame,
	geom trackLaneGeometry,
) {
	var (
		sp    timeline.SplitPoint
		ok    bool
		alpha = frame.splitHoverAlpha
	)
	switch {
	case frame.hasContextSplit:
		sp = frame.contextSplit
		ok = true
		if alpha < 1 {
			alpha = 1
		}
	case frame.hasHoverSplit:
		sp = frame.hoverSplit
		ok = true
	case frame.hasLastHoverSplit:
		sp = frame.lastHoverSplit
		ok = true
	}
	if !ok || alpha <= 0.01 {
		return
	}

	sx := r.X + float32(frame.vp.TimeToX(sp.Time))
	if sx < r.X-16 || sx > r.X+r.W+16 {
		return
	}

	p.Line(sx, geom.laneTop, sx, geom.laneTop+geom.clipH, 1.5, frame.pal.TimelineClipSelected.Alpha(0.85*alpha))

	cy := splitHandleCenterY(geom.laneTop, geom.clipH)
	pillSize := theme.Spacing.TimelineSplitPillSize * (0.85 + 0.15*alpha)
	half := pillSize * 0.5
	pillRect := mygoui.Rect{X: sx - half, Y: cy - half, W: pillSize, H: pillSize}
	p.Fill(pillRect, frame.pal.Accent.Alpha(alpha), theme.Radius.Pill)
	p.Stroke(pillRect, frame.pal.Background.Alpha(0.65*alpha), theme.Radius.Pill, 1)

	cross := float32(3.2)
	crossCol := frame.pal.AccentText.Alpha(alpha)
	p.Line(sx-cross, cy-cross, sx+cross, cy+cross, 1.5, crossCol)
	p.Line(sx-cross, cy+cross, sx+cross, cy-cross, 1.5, crossCol)

	if frame.splitHoverAlpha > 0.01 && !frame.hasContextSplit {
		label := fmt.Sprintf("%s · %s", i18n.T(frame.lang, i18n.KeyTimelineContextDeleteSplit), timeline.FormatTimecode(sp.Time))
		drawTimelineFloatingHUD(p, r, frame.pal, label, sx-r.X, geom.laneTop, alpha)
	}
}

func renderTimelineContextMenu(
	c *mygoui.Context,
	s *TimelineState,
	pal theme.Palette,
	lang i18n.Language,
	services mygoui.Services,
) {
	menu := s.contextMenuSnapshot()
	anchor := mygoui.Box(c).
		Key("timeline-context-anchor").
		Absolute().
		Left(menu.localX).
		Top(menu.localY).
		Size(1, 1).
		IgnoreInput(true)

	target := float32(0)
	if menu.open {
		target = 1
	}
	progress := anchor.Animate("timeline-ctx-presence", target, theme.Motion.Fast)
	if !menu.open && progress <= 0.001 {
		return
	}

	shadowAlpha := float32(0.16)
	if pal.Dark {
		shadowAlpha = 0.32
	}
	visible := true
	mygoui.PopoverBase(c, anchor, &visible, func(panel mygoui.Element) {
		scale := 0.96 + 0.04*progress
		offsetY := (1 - progress) * 4

		panel.
			AttachTo(anchor, mygoui.AnchorBottomLeft, mygoui.AnchorTopLeft).
			Margin(theme.Spacing.XS, 0, 0, 0).
			Width(theme.Spacing.TimelineContextMenuWidth).
			Padding(theme.Spacing.XS).
			Gap(2).
			Background(pal.SurfaceElevated).
			Border(1, pal.Border).
			Radius(theme.Radius.MD).
			Shadow(0, 8, 20, 0, mygoui.RGBA(0, 0, 0, shadowAlpha*progress)).
			Opacity(progress).
			Scale(scale, scale).
			Translate(0, offsetY)

		if !menu.open {
			panel.IgnoreInput(true)
		}

		if menu.hasSplit {
			renderTimelineContextMenuItem(
				c, pal,
				"tl-ctx-delete-split",
				i18n.T(lang, i18n.KeyTimelineContextDeleteSplit),
				timeline.FormatTimecode(menu.split.Time),
				false,
				menu.open,
				func() {
					s.DeleteSplitPoint(menu.split.LeftClipID, menu.split.RightClipID, c.Now(), !c.Instant())
					services.Invalidate()
				},
			)
			return
		}

		if menu.hasClip {
			canSplit := s.track.CanSplitAt(menu.timelineAt)
			renderTimelineContextMenuItem(
				c, pal,
				"tl-ctx-split-here",
				i18n.T(lang, i18n.KeyTimelineContextSplitHere),
				"S",
				!canSplit,
				menu.open,
				func() {
					s.SplitAtTime(menu.timelineAt, c.Now(), !c.Instant())
					services.Invalidate()
				},
			)
			renderTimelineContextMenuItem(
				c, pal,
				"tl-ctx-delete-clip",
				i18n.T(lang, i18n.KeyTimelineContextDeleteClip),
				"Del",
				false,
				menu.open,
				func() {
					s.DeleteSelected(c.Now(), !c.Instant())
					s.closeContextMenu()
					services.Invalidate()
				},
			)
		}
	})

	if !visible && menu.open {
		s.closeContextMenu()
	}
}

func renderTimelineContextMenuItem(
	c *mygoui.Context,
	pal theme.Palette,
	key, label, hint string,
	disabled, open bool,
	onActivate func(),
) {
	item := mygoui.Row(c).
		Key(key).
		FillWidth().
		Height(theme.Spacing.SpeedOptionHeight).
		Padding(0, theme.Spacing.SM).
		Gap(theme.Spacing.SM).
		AlignItems(mygoui.Center).
		Radius(theme.Radius.SM).
		Role(mygoui.RoleButton).
		Label(label)

	if !disabled {
		item = item.Cursor(mygoui.CursorPointer)
	}

	hovered := open && !disabled && item.Hovered()
	pressed := open && !disabled && item.Pressed()
	anim := components.HoverColorAnimation(pressed)
	targetBG := mygoui.Transparent
	targetFG := pal.Text
	hintFG := pal.TextMuted
	switch {
	case disabled:
		targetFG = pal.TextMuted.Alpha(0.5)
		hintFG = pal.TextMuted.Alpha(0.4)
	case pressed:
		targetBG = pal.ControlPressed
	case hovered:
		targetBG = pal.ControlHover
	}
	animBG := item.AnimateColor(key+"-bg", targetBG, anim)
	if animBG.A > 0 {
		item = item.Background(animBG)
	}
	fg := item.AnimateColor(key+"-fg", targetFG, anim)

	item.HandleInput(func(ev mygoui.InputEvent) bool {
		if open && !disabled && ev.Kind == mygoui.InputPointerUp && ev.Button == 0 && !ev.Canceled {
			if onActivate != nil {
				onActivate()
			}
			return true
		}
		return false
	})

	item.Children(func() {
		mygoui.Text(c, label).
			SingleLine().
			FontSize(theme.Typography.SizeXS).
			FontWeight(theme.Typography.WeightMedium).
			TextColor(fg).
			Grow(1)
		if hint != "" {
			mygoui.Text(c, hint).
				SingleLine().
				Font(theme.Typography.MonoFamily).
				FontFeatures(theme.Typography.TabularNums).
				FontSize(theme.Typography.SizeXS).
				TextColor(hintFG).
				Shrink(0)
		}
	})
}
