package ui

import (
	"fmt"
	"math"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/components"
	"tiny-cut/internal/ui/theme"
)

// RenderTimeline renders the bottom single magnetic timeline toolbar, GPU-drawn ruler/clips/playhead,
// drag-and-drop insertion indicator, and horizontal scrollbar.
func RenderTimeline(
	c *mygoui.Context,
	s *TimelineState,
	pal theme.Palette,
	lang i18n.Language,
	allowShortcuts bool,
) {
	if s == nil {
		return
	}

	services := c.Services()
	mods := c.Modifiers()
	s.setFrameInputContext(services, mods)

	clips := s.track.Clips()
	total := s.track.TotalDuration()
	playhead := s.track.Playhead()
	now := c.Now()
	instant := c.Instant()

	if allowShortcuts && !c.FocusTakesText() {
		delEnabled, gestureActive := s.shortcutGuardState()

		switch {
		case gestureActive && c.Shortcut(0, mygoui.KeyEscape):
			s.cancelActiveGesture(now, !instant)
		case !gestureActive && len(clips) > 0 && c.Shortcut(mygoui.Ctrl, mygoui.KeyA):
			s.SelectAll()
			if s.onTrackInteracted != nil {
				s.onTrackInteracted()
			}
		case !gestureActive && len(s.track.SelectedClipIDs()) > 0 && c.Shortcut(0, mygoui.KeyEscape):
			s.ClearSelection()
		case c.Shortcut(0, mygoui.KeyS) || c.Shortcut(mygoui.Ctrl, mygoui.KeyK):
			s.SplitAtPlayhead(now, !instant)
		case !gestureActive && c.Shortcut(0, mygoui.KeyM):
			s.DeleteSplitAtPlayhead(now, !instant)
		case c.Shortcut(0, mygoui.KeyQ):
			s.RippleTrimLeftAtPlayhead(now, !instant)
		case c.Shortcut(0, mygoui.KeyW):
			s.RippleTrimRightAtPlayhead(now, !instant)
		case !gestureActive && delEnabled && len(s.track.SelectedClipIDs()) > 0 && (c.Shortcut(0, mygoui.KeyDelete) || c.Shortcut(0, mygoui.KeyBackspace) || c.Shortcut(0, mygoui.KeyD)):
			s.DeleteSelected(now, !instant)
		case !gestureActive && len(clips) > 0 && c.Shortcut(0, mygoui.KeyF):
			s.ToggleFitToWindow(now, !instant)
		}

		clips = s.track.Clips()
		total = s.track.TotalDuration()
		playhead = s.track.Playhead()
	}

	animActive := s.stepTimelineAnimations(now, instant)
	scrubScrolling := s.stepScrubAutoScroll(now)
	if scrubScrolling {
		clips = s.track.Clips()
		total = s.track.TotalDuration()
		playhead = s.track.Playhead()
	}

	assetMeta := snapshotTimelineAssetMeta(s.pool, clips)
	if animActive || scrubScrolling {
		c.AnimationFrame()
	}

	mygoui.Column(c).
		Fill().
		Background(pal.Surface).
		BorderWidth(1, 0, 0, 0).
		BorderColor(pal.Border).
		Children(func() {
			renderTimelineToolbar(c, s, pal, lang, len(clips), playhead, total)
			mygoui.Box(c).
				Key("timeline-body").
				FillWidth().
				Grow(1).
				Clip().
				Children(func() {
					renderTimelineCanvas(c, s, pal, lang, clips, total, playhead, assetMeta, services)
					renderTimelineScrollbar(c, s, pal, total)
				})
		})
}

func renderTimelineToolbar(
	c *mygoui.Context,
	s *TimelineState,
	pal theme.Palette,
	lang i18n.Language,
	clipCount int,
	playhead time.Duration,
	total time.Duration,
) {
	vp := s.DisplayViewport()

	mygoui.Row(c).
		FillWidth().
		Height(theme.Spacing.TimelineToolbarHeight).
		Padding(0, theme.Spacing.MD).
		Gap(theme.Spacing.SM).
		AlignItems(mygoui.Center).
		Background(pal.Surface).
		BorderWidth(0, 0, 1, 0).
		BorderColor(pal.Border).
		Children(func() {
			// Left: tabular playhead / total duration + clip count badge
			mygoui.Row(c).Grow(1).Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
				mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
					mygoui.Text(c, timeline.FormatTimecode(playhead)).
						SingleLine().
						Font(theme.Typography.MonoFamily).
						FontFeatures(theme.Typography.TabularNums).
						FontSize(theme.Typography.SizeSM).
						FontWeight(theme.Typography.WeightMedium).
						TextColor(pal.Text)

					mygoui.Text(c, "/").
						SingleLine().
						Font(theme.Typography.MonoFamily).
						FontSize(theme.Typography.SizeSM).
						TextColor(pal.TextMuted)

					mygoui.Text(c, timeline.FormatTimecode(total)).
						SingleLine().
						Font(theme.Typography.MonoFamily).
						FontFeatures(theme.Typography.TabularNums).
						FontSize(theme.Typography.SizeSM).
						TextColor(pal.TextMuted)
				})

				if clipCount > 0 {
					countText := i18n.Tf(lang, i18n.KeyTimelineClipCount, clipCount)
					if clipCount == 1 {
						countText = i18n.T(lang, i18n.KeyTimelineClipCountOne)
					}
					mygoui.Row(c).
						Padding(theme.Spacing.BadgePadY, theme.Spacing.BadgePadX).
						Background(pal.BadgeBg).
						Radius(theme.Radius.Pill).
						Children(func() {
							mygoui.Text(c, countText).
								SingleLine().
								Font(theme.Typography.MonoFamily).
								FontFeatures(theme.Typography.TabularNums).
								FontSize(theme.Typography.SizeXS).
								TextColor(pal.BadgeText)
						})
				}
			})

			// Center-left: core editing & undo/redo actions
			mygoui.Box(c).Width(1).Height(14).Background(pal.Border)
			mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineSplit), components.ButtonOptions{
					Key:      "tl-split",
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSize2XS,
					Disabled: !s.track.CanSplitAt(playhead),
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineSplit),
					Shortcut: "S",
				}).Clicked() {
					s.SplitAtPlayhead(c.Now(), !c.Instant())
				}

				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineDeleteSplit), components.ButtonOptions{
					Key:      "tl-delete-split",
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSize2XS,
					Disabled: !s.track.CanDeleteSplitAt(playhead),
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineDeleteSplit),
					Shortcut: "M",
				}).Clicked() {
					s.DeleteSplitAtPlayhead(c.Now(), !c.Instant())
				}

				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineRippleLeft), components.ButtonOptions{
					Key:      "tl-ripple-left",
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSize2XS,
					Disabled: !s.track.CanRippleTrimLeftAt(playhead),
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineRippleLeft),
					Shortcut: "Q",
				}).Clicked() {
					s.RippleTrimLeftAtPlayhead(c.Now(), !c.Instant())
				}

				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineRippleRight), components.ButtonOptions{
					Key:      "tl-ripple-right",
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSize2XS,
					Disabled: !s.track.CanRippleTrimRightAt(playhead),
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineRippleRight),
					Shortcut: "W",
				}).Clicked() {
					s.RippleTrimRightAtPlayhead(c.Now(), !c.Instant())
				}

				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineDelete), components.ButtonOptions{
					Key:      "tl-delete",
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSize2XS,
					Disabled: len(s.track.SelectedClipIDs()) == 0,
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineDelete),
					Shortcut: "Del / D",
				}).Clicked() {
					s.DeleteSelected(c.Now(), !c.Instant())
				}

				mygoui.Box(c).Width(1).Height(14).Background(pal.Border)

				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineUndo), components.ButtonOptions{
					Key:      "tl-undo",
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSize2XS,
					Disabled: !s.CanUndo(),
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineUndo),
					Shortcut: "Ctrl+Z",
				}).Clicked() {
					s.Undo(c.Now(), !c.Instant())
				}

				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineRedo), components.ButtonOptions{
					Key:      "tl-redo",
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSize2XS,
					Disabled: !s.CanRedo(),
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineRedo),
					Shortcut: "Ctrl+Shift+Z",
				}).Clicked() {
					s.Redo(c.Now(), !c.Instant())
				}
			})

			// Right: zoom controls + fit-to-window button
			mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
				ctrlWheel := i18n.T(lang, i18n.KeyShortcutCtrlWheel)
				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineZoomOut), components.ButtonOptions{
					Key:      "tl-zoom-out",
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSize2XS,
					Disabled: clipCount == 0,
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineZoomOut),
					Shortcut: ctrlWheel,
				}).Clicked() {
					s.ZoomByCenter(1/timelineZoomButtonFactor, c.Now(), !c.Instant())
				}

				mygoui.Text(c, formatZoomScale(vp.PixelsPerSecond)).
					SingleLine().
					Font(theme.Typography.MonoFamily).
					FontFeatures(theme.Typography.TabularNums).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted)

				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineZoomIn), components.ButtonOptions{
					Key:      "tl-zoom-in",
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSize2XS,
					Disabled: clipCount == 0,
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineZoomIn),
					Shortcut: ctrlWheel,
				}).Clicked() {
					s.ZoomByCenter(timelineZoomButtonFactor, c.Now(), !c.Instant())
				}

				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineFitWindow), components.ButtonOptions{
					Key:      "tl-fit",
					Variant:  components.ButtonDefault,
					Size:     components.ButtonSize2XS,
					Disabled: clipCount == 0,
					Active:   s.IsFitToggleActive(),
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineFitWindow),
					Shortcut: "F",
				}).Clicked() {
					s.ToggleFitToWindow(c.Now(), !c.Instant())
				}

				mygoui.Box(c).Width(1).Height(14).Background(pal.Border)

				renderTargetFPSControl(c, s, pal, lang)

				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineExport), components.ButtonOptions{
					Key:      "tl-export",
					Variant:  components.ButtonPrimary,
					Size:     components.ButtonSize2XS,
					Disabled: clipCount == 0,
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineExport),
					Shortcut: "Ctrl+E",
				}).Clicked() {
					if s.onOpenExport != nil {
						s.onOpenExport()
					}
				}
			})
		})
}

func renderTargetFPSControl(
	c *mygoui.Context,
	s *TimelineState,
	pal theme.Palette,
	lang i18n.Language,
) {
	curFPS := media.TargetFPSAuto
	if s.getTargetFPS != nil {
		curFPS = media.NormalizeTargetFPS(s.getTargetFPS())
	}

	badgeLabel := i18n.T(lang, i18n.KeyTargetFPSBadgeAuto)
	if curFPS > 0 {
		badgeLabel = media.FormatFPSLabel(float64(curFPS))
	}

	trigger := mygoui.Box(c).
		Key("timeline-target-fps-trigger").
		MinWidth(theme.Spacing.SpeedBtnMinWidth).
		Height(theme.Spacing.SpeedBtnHeight).
		Padding(0, theme.Spacing.BadgePadX).
		Radius(theme.Radius.SM).
		Center().
		Role(mygoui.RoleButton).
		Label(i18n.T(lang, i18n.KeyTargetFPSLabel)).
		Cursor(mygoui.CursorPointer)

	openPtr := mygoui.Local(trigger, "target-fps-open", func() bool { return false })
	activeOverride := curFPS != media.TargetFPSAuto
	hovered := trigger.Hovered()
	pressed := trigger.Pressed()
	anim := components.HoverColorAnimation(pressed)

	targetBG := mygoui.Transparent
	targetBorder := mygoui.Transparent
	targetFG := pal.TextMuted
	switch {
	case activeOverride:
		targetBG = pal.BadgeBg
		targetBorder = pal.BorderHover
		if pressed {
			targetBG = pal.ControlPressed
		} else if hovered || *openPtr {
			targetBG = pal.ControlHover
		}
		targetFG = pal.Text
	case pressed:
		targetBG = pal.ControlPressed
		targetFG = pal.Text
	case hovered || *openPtr:
		targetBG = pal.ControlHover
		targetFG = pal.Text
	}
	animBG := trigger.AnimateColor("fps-bg", targetBG, anim)
	if animBG.A > 0 {
		trigger = trigger.Background(animBG)
	}
	animBorder := trigger.AnimateColor("fps-border", targetBorder, anim)
	if animBorder.A > 0 {
		trigger = trigger.Border(1, animBorder)
	}
	fg := trigger.AnimateColor("fps-fg", targetFG, anim)
	components.Tooltip(c, pal, trigger, i18n.T(lang, i18n.KeyTooltipTargetFPS), "")

	services := c.Services()
	trigger.HandleInput(func(ev mygoui.InputEvent) bool {
		if ev.Kind == mygoui.InputPointerUp && ev.Button == 0 && !ev.Canceled {
			*openPtr = !*openPtr
			services.Invalidate()
			return true
		}
		return false
	})

	trigger.Children(func() {
		mygoui.Text(c, badgeLabel).
			SingleLine().
			Font(theme.Typography.MonoFamily).
			FontFeatures(theme.Typography.TabularNums).
			FontSize(theme.Typography.SizeXS).
			FontWeight(theme.Typography.WeightMedium).
			TextColor(fg)
	})

	target := float32(0)
	if *openPtr {
		target = 1
	}
	progress := trigger.Animate("target-fps-popover-presence", target, theme.Motion.Fast)
	if !*openPtr && progress <= 0.001 {
		return
	}

	shadowAlpha := float32(0.14)
	if pal.Dark {
		shadowAlpha = 0.28
	}
	visible := true
	mygoui.PopoverBase(c, trigger, &visible, func(panel mygoui.Element) {
		scale := 0.94 + 0.06*progress
		offsetY := (1 - progress) * 6

		panel.
			AttachTo(trigger, mygoui.AnchorTop, mygoui.AnchorBottom).
			Margin(0, 0, theme.Spacing.XS, 0).
			Width(theme.Spacing.SpeedPopoverWidth).
			Padding(theme.Spacing.XS).
			Gap(2).
			Background(pal.SurfaceElevated).
			Border(1, pal.Border).
			Radius(theme.Radius.MD).
			Shadow(0, 8, 20, 0, mygoui.RGBA(0, 0, 0, shadowAlpha*progress)).
			Opacity(progress).
			Scale(scale, scale).
			Translate(0, offsetY)

		if !*openPtr {
			panel.IgnoreInput(true)
		}

		for _, preset := range media.TargetFPSPresets {
			presetVal := preset
			optLabel := i18n.T(lang, i18n.KeyTargetFPSAuto)
			if presetVal > 0 {
				optLabel = media.FormatFPSLabel(float64(presetVal))
			}
			selected := curFPS == presetVal

			item := mygoui.Box(c).
				Key("target-fps-opt-" + optLabel).
				FillWidth().
				Height(theme.Spacing.SpeedOptionHeight).
				Radius(theme.Radius.SM).
				Center().
				Role(mygoui.RoleButton).
				Label(optLabel).
				Cursor(mygoui.CursorPointer)

			itemHover := *openPtr && item.Hovered()
			itemPress := *openPtr && item.Pressed()
			itemAnim := components.HoverColorAnimation(itemPress)
			targetItemBG := mygoui.Transparent
			targetItemFG := pal.TextMuted
			switch {
			case selected:
				targetItemBG = pal.Accent
				targetItemFG = pal.AccentText
			case itemPress:
				targetItemBG = pal.ControlPressed
				targetItemFG = pal.Text
			case itemHover:
				targetItemBG = pal.ControlHover
				targetItemFG = pal.Text
			}
			animItemBG := item.AnimateColor("fps-opt-bg", targetItemBG, itemAnim)
			if animItemBG.A > 0 {
				item = item.Background(animItemBG)
			}
			itemFG := item.AnimateColor("fps-opt-fg", targetItemFG, itemAnim)

			item.HandleInput(func(ev mygoui.InputEvent) bool {
				if *openPtr && ev.Kind == mygoui.InputPointerUp && ev.Button == 0 && !ev.Canceled {
					if s.onTargetFPSChanged != nil {
						s.onTargetFPSChanged(presetVal)
					}
					*openPtr = false
					services.Invalidate()
					return true
				}
				return false
			})

			item.Children(func() {
				mygoui.Text(c, optLabel).
					SingleLine().
					Font(theme.Typography.MonoFamily).
					FontFeatures(theme.Typography.TabularNums).
					FontSize(theme.Typography.SizeXS).
					FontWeight(theme.Typography.WeightMedium).
					TextColor(itemFG)
			})
		}
	})

	if !visible && *openPtr {
		*openPtr = false
		services.Invalidate()
	}
}

func renderTimelineCanvas(
	c *mygoui.Context,
	s *TimelineState,
	pal theme.Palette,
	lang i18n.Language,
	clips []timeline.Clip,
	total time.Duration,
	playhead time.Duration,
	assetMeta map[string]timelineAssetMeta,
	services mygoui.Services,
) {
	canvasEl := mygoui.Box(c).
		Key("timeline-canvas").
		Fill().
		Clip().
		Focusable().
		Background(pal.TimelineBg)

	if bounds := canvasEl.Bounds(); bounds.W > 0 {
		s.setViewportWidth(float64(bounds.W))
		geom := computeTrackLaneLayout(mygoui.Rect{W: bounds.W, H: bounds.H})
		s.setCanvasLayout(bounds, geom.laneTop, geom.clipH)
	}

	vp := s.DisplayViewport()
	canvasEl.Cursor(s.canvasCursorShape())
	frameNow := c.Now()
	instant := c.Instant()

	canvasEl.HandleInput(func(ev mygoui.InputEvent) bool {
		switch ev.Kind {
		case mygoui.InputScroll:
			return s.handleCanvasScroll(float64(ev.X), ev.DX, ev.DY, ev.Mods, ev.Time, !instant)
		case mygoui.InputZoom:
			return s.handleCanvasZoom(float64(ev.X), float64(ev.Scale), ev.Time)
		case mygoui.InputPointerDown:
			return s.handleCanvasPointerDown(float64(ev.X), float64(ev.Y), ev.Button, ev.Clicks, ev.Mods, scrubEventTime(ev.Time, frameNow), !instant)
		case mygoui.InputPointerMove:
			return s.handleCanvasPointerMove(float64(ev.X), float64(ev.Y), ev.Mods, scrubEventTime(ev.Time, frameNow), !instant)
		case mygoui.InputPointerUp:
			return s.handleCanvasPointerUp(float64(ev.X), float64(ev.Y), ev.Button, ev.Canceled, scrubEventTime(ev.Time, frameNow), !instant)
		default:
			return false
		}
	})

	_, over := mygoui.DragOver[mediaDragPayload](canvasEl)
	dropped, didDrop := mygoui.Drop[mediaDragPayload](canvasEl)
	px, _, pOver := canvasEl.PointerPosition()
	now := c.Now()

	switch {
	case over:
		s.handleMediaDragOver(clips, vp, float64(px), pOver, now, !c.Instant())
	case didDrop:
		if s.handleMediaDrop(clips, vp, dropped.AssetIDs, float64(px), pOver, now, !c.Instant()) {
			clips = s.track.Clips()
			total = s.track.TotalDuration()
			playhead = s.track.Playhead()
			vp = s.DisplayViewport()
			assetMeta = snapshotTimelineAssetMeta(s.pool, clips)
		}
	default:
		s.clearMediaDrag(now, !c.Instant())
	}

	selectedIDs := s.track.SelectedClipIDs()
	selectedMap := make(map[string]bool, len(selectedIDs))
	for _, id := range selectedIDs {
		selectedMap[id] = true
	}

	frame := s.snapshotRenderFrame(pal, lang, now, instant, clips, total, playhead, vp, selectedMap, assetMeta, services)
	cache := s.media

	canvasEl.Children(func() {
		staticLayer := mygoui.Box(c).
			Key("timeline-static-layer").
			Fill().
			IgnoreInput(true)
		if !frame.hasDynamicLayer {
			staticLayer = staticLayer.Cache()
		}
		staticLayer.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
			drawTimelineStaticLayer(p, r, cache, frame)
		})

		mygoui.Box(c).
			Key("timeline-playhead-overlay").
			Absolute().
			Fill().
			IgnoreInput(true).
			Draw(func(p *mygoui.Painter, r mygoui.Rect) {
				drawTimelineDynamicOverlay(p, r, cache, frame)
			})

		if len(clips) == 0 {
			renderTimelineEmptyOverlay(c, pal, lang, frame.dragActive)
		}
		renderTimelineContextMenu(c, s, pal, lang, services)
	})
}

func renderTimelineEmptyOverlay(
	c *mygoui.Context,
	pal theme.Palette,
	lang i18n.Language,
	dragActive bool,
) {
	titleKey := i18n.KeyTimelineEmptyTitle
	if dragActive {
		titleKey = i18n.KeyTimelineDropInsertHint
	}

	mygoui.Column(c).
		Absolute().
		Left(0).
		Top(theme.Spacing.TimelineRulerHeight).
		Right(0).
		Bottom(0).
		Center().
		Padding(theme.Spacing.MD).
		Gap(theme.Spacing.XS).
		IgnoreInput(true).
		Children(func() {
			mygoui.Text(c, i18n.T(lang, titleKey)).
				FontSize(theme.Typography.SizeSM).
				FontWeight(theme.Typography.WeightMedium).
				TextColor(pal.Text)
			if !dragActive {
				mygoui.Text(c, i18n.T(lang, i18n.KeyTimelineEmptyHint)).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted)
			}
		})
}

func drawTimelineStaticLayer(
	p *mygoui.Painter,
	r mygoui.Rect,
	cache *timelineMediaCache,
	frame timelineRenderFrame,
) {
	if r.W <= 0 || r.H <= 0 {
		return
	}

	if frame.vp.Width <= 0 {
		frame.vp.Width = float64(r.W)
	}
	geom := computeTrackLaneLayout(r)
	drawTimelineStaticContent(p, r, cache, frame, geom)
}

func drawTimelineDynamicOverlay(
	p *mygoui.Painter,
	r mygoui.Rect,
	cache *timelineMediaCache,
	frame timelineRenderFrame,
) {
	if r.W <= 0 || r.H <= 0 {
		return
	}

	if frame.vp.Width <= 0 {
		frame.vp.Width = float64(r.W)
	}
	now := p.Now()
	if now.IsZero() {
		now = frame.now
	}
	geom := computeTrackLaneLayout(r)
	drawTimelineFilmstripOverlay(p, r, cache, frame, now, geom.laneTop, geom.clipH)

	// Playhead cursor (changes on every scrub/playback frame).
	if len(frame.clips) > 0 && frame.total >= 0 {
		px := r.X + float32(frame.vp.TimeToX(frame.playhead))
		if px >= r.X-8 && px <= r.X+r.W+8 {
			hw := theme.Spacing.TimelinePlayheadHeadW * 0.5
			hh := theme.Spacing.TimelinePlayheadHeadH
			topY := max(r.Y+geom.rulerH-hh-2, r.Y+1)
			botY := r.Y + geom.rulerH
			head := (&mygoui.Path{}).
				MoveTo(px-hw, topY).
				LineTo(px+hw, topY).
				LineTo(px+hw, topY+hh*0.55).
				LineTo(px, botY).
				LineTo(px-hw, topY+hh*0.55).
				Close()
			p.FillPath(head, frame.pal.TimelinePlayhead)
			p.Line(px, botY, px, r.Y+r.H, 1.5, frame.pal.TimelinePlayhead)
		}
	}

	// Floating tabular Trim HUD pill.
	if frame.trimHUDAlpha > 0.01 {
		hud := frame.lastTrimHUD
		if frame.trim.active {
			hud = TrimHUDState{
				Active:     true,
				ClipID:     frame.trim.clipID,
				IsRight:    frame.trim.edge == trimEdgeRight,
				SourceTime: frame.trim.lastSource,
				Delta:      frame.trim.lastDelta,
				AnchorX:    frame.trim.hudAnchorX,
			}
		}
		drawTrimHUD(p, r, frame.pal, frame.lang, hud, geom.laneTop, frame.trimHUDAlpha)
	}

	if frame.splitHoverAlpha > 0.01 || frame.hasContextSplit {
		drawSplitHoverOverlay(p, r, frame, geom)
	}
}

func drawTimelineStaticContent(
	p *mygoui.Painter,
	r mygoui.Rect,
	cache *timelineMediaCache,
	frame timelineRenderFrame,
	geom trackLaneGeometry,
) {
	pal := frame.pal
	drawVP := frame.vp

	rulerRect := mygoui.Rect{X: r.X, Y: r.Y, W: r.W, H: geom.rulerH}
	p.Fill(rulerRect, pal.TimelineRulerBg, 0)
	p.Line(r.X, r.Y+geom.rulerH, r.X+r.W, r.Y+geom.rulerH, 1, pal.Border)

	// Ruler ticks and monospace labels
	ticks := timeline.ComputeRulerTicks(drawVP, float64(theme.Spacing.TimelineRulerMinMajorPx))
	for _, tk := range ticks {
		tx := r.X + float32(tk.X)
		if tx < r.X-1 || tx > r.X+r.W+1 {
			continue
		}
		if tk.Major {
			p.Line(tx, r.Y+geom.rulerH-10, tx, r.Y+geom.rulerH, 1, pal.TimelineTickMajor)
			if tk.Label != "" && tx+4 < r.X+r.W-18 {
				p.RichText(tx+4, r.Y+3, 0, mygoui.Span{
					Text:     tk.Label,
					Font:     theme.Typography.MonoFamily,
					Features: theme.Typography.TabularNums,
					Size:     theme.Typography.SizeXS,
					Color:    pal.TextMuted,
				})
			}
		} else {
			p.Line(tx, r.Y+geom.rulerH-5, tx, r.Y+geom.rulerH, 1, pal.TimelineTickMinor)
		}
	}

	pps := timeline.ClampPPS(drawVP.PixelsPerSecond)
	for _, ex := range frame.exitingClips {
		alpha := float32(0)
		if ex.dur > 0 && !frame.now.IsZero() {
			u := float64(frame.now.Sub(ex.start)) / float64(ex.dur)
			alpha = float32(1 - easeOutCubic(u))
		}
		if alpha <= 0.01 {
			continue
		}
		rawX0 := r.X + float32(ex.startSec*pps-drawVP.ScrollX)
		rawX1 := r.X + float32((ex.startSec+ex.durSec)*pps-drawVP.ScrollX)
		if rawX1 < r.X-4 || rawX0 > r.X+r.W+4 {
			continue
		}
		drawX0 := max(rawX0, r.X-2)
		drawX1 := min(rawX1, r.X+r.W+2)
		drawW := max(drawX1-drawX0, 1)
		clipRect := mygoui.Rect{X: drawX0, Y: geom.laneTop, W: drawW, H: geom.clipH}
		clipBg := pal.TimelineClipA
		if ex.isAltColor {
			clipBg = pal.TimelineClipB
		}
		meta := frame.assetMeta[ex.clip.AssetID]
		p.Fill(clipRect, clipBg.Alpha(alpha), theme.Radius.SM)
		p.Clip(clipRect, theme.Radius.SM, func() {
			drawClipFilmstrip(p, cache, pal, frame.now, frame.instant, ex.clip, meta, rawX0, drawX0, drawX1, geom.laneTop, geom.clipH, drawVP, frame.services, alpha)
			drawClipHeaderOverlay(p, cache, pal, frame.lang, ex.clip, meta.missing, drawX0, geom.laneTop, drawW, geom.clipH, alpha)
		})
		p.Stroke(clipRect, pal.TimelineClipBorder.Alpha(alpha), theme.Radius.SM, theme.Spacing.TimelineClipBorderWidth)
		drawClipHalfWaveform(p, cache, pal, ex.clip, meta, false, rawX0, drawX0, drawX1, geom.waveTop, geom.waveH, drawVP, alpha)
	}

	// 2. Active clips (magnetic positions stay gapless during live trim and animate on reflow)
	var (
		draggedClip     *timeline.Clip
		draggedAltColor bool
	)

	drawActiveClip := func(i int, clip timeline.Clip, startSec, durSec float64, yOff, alpha float32) {
		shiftX := clipHorizontalShift(frame, i, clip.ID)
		rawX0 := r.X + float32(startSec*pps-drawVP.ScrollX) + shiftX
		rawX1 := r.X + float32((startSec+durSec)*pps-drawVP.ScrollX) + shiftX
		if rawX1 < r.X-4 || rawX0 > r.X+r.W+4 {
			return
		}
		drawX0 := max(rawX0, r.X-2)
		drawX1 := min(rawX1, r.X+r.W+2)
		drawW := max(drawX1-drawX0, 3)
		y := geom.laneTop + yOff

		meta := frame.assetMeta[clip.AssetID]
		clipRect := mygoui.Rect{X: drawX0, Y: y, W: drawW, H: geom.clipH}
		clipBg := pal.TimelineClipA
		if i%2 == 1 {
			clipBg = pal.TimelineClipB
		}
		p.Fill(clipRect, clipBg.Alpha(alpha), theme.Radius.SM)
		if meta.missing {
			p.Fill(clipRect, pal.Danger.Alpha(0.14*alpha), theme.Radius.SM)
		}

		p.Clip(clipRect, theme.Radius.SM, func() {
			drawClipFilmstrip(p, cache, pal, frame.now, frame.instant, clip, meta, rawX0, drawX0, drawX1, y, geom.clipH, drawVP, frame.services, alpha)
			drawClipHeaderOverlay(p, cache, pal, frame.lang, clip, meta.missing, drawX0, y, drawW, geom.clipH, alpha)
		})

		isSelected := frame.selected[clip.ID]
		switch {
		case meta.missing && isSelected:
			p.Stroke(clipRect, pal.Danger.Alpha(alpha), theme.Radius.SM, theme.Spacing.TimelineClipSelectedBorderWidth)
		case meta.missing:
			p.Stroke(clipRect, pal.Danger.Alpha(0.85*alpha), theme.Radius.SM, theme.Spacing.TimelineClipBorderWidth)
		case isSelected:
			p.Stroke(clipRect, pal.TimelineClipSelected.Alpha(alpha), theme.Radius.SM, theme.Spacing.TimelineClipSelectedBorderWidth)
		default:
			p.Stroke(clipRect, pal.TimelineClipBorder.Alpha(alpha), theme.Radius.SM, theme.Spacing.TimelineClipBorderWidth)
		}

		// Trim handle indicator on active/hovered edge
		var edgeAlpha float32
		var activeEdge trimEdge
		if frame.trim.active && frame.trim.clipID == clip.ID {
			edgeAlpha = 1
			activeEdge = frame.trim.edge
		} else if !frame.reorder.active && frame.hoverClipID == clip.ID && frame.hoverEdge != trimEdgeNone && frame.trimHoverAlpha > 0.01 {
			edgeAlpha = frame.trimHoverAlpha
			activeEdge = frame.hoverEdge
		}
		if edgeAlpha > 0.01 {
			barW := theme.Spacing.TimelineTrimHandleWidth
			barX := drawX0
			if activeEdge == trimEdgeRight {
				barX = drawX0 + drawW - barW
			}
			p.Clip(clipRect, theme.Radius.SM, func() {
				p.Fill(mygoui.Rect{X: barX, Y: y, W: barW, H: geom.clipH}, pal.TimelineTrimHandle.Alpha(edgeAlpha), 0)
			})
		}

		drawClipHalfWaveform(p, cache, pal, clip, meta, isSelected, rawX0, drawX0, drawX1, geom.waveTop, geom.waveH, drawVP, alpha)
	}

	for i, clip := range frame.clips {
		if frame.reorder.active && clip.ID == frame.reorder.clipID {
			cCopy := clip
			draggedClip = &cCopy
			draggedAltColor = i%2 == 1
			continue
		}

		startSec := clip.TimelineStart.Seconds()
		durSec := clip.Duration().Seconds()
		yOff := float32(0)
		alpha := float32(1)
		if !frame.trim.active {
			if anim, ok := frame.clipAnims[clip.ID]; ok {
				startSec, durSec, yOff, alpha, _ = anim.eval(frame.now)
			}
		}

		drawActiveClip(i, clip, startSec, durSec, yOff, alpha)
	}

	// 2b. Contiguous split-point seam markers
	if !frame.trim.active {
		drawSplitPointMarkers(p, r, frame, geom)
	}

	// 3. Split seam flash
	if frame.splitAlpha > 0.01 {
		sx := r.X + float32(drawVP.TimeToX(frame.splitPulse.cutTime))
		if sx >= r.X-4 && sx <= r.X+r.W+4 {
			p.Line(sx, geom.laneTop-4, sx, geom.laneTop+geom.clipH+4, 2, pal.TimelinePlayhead.Alpha(frame.splitAlpha))
		}
	}

	// 4. Dragged clip floating ON TOP during reorder
	if draggedClip != nil {
		clip := *draggedClip
		durPx := float32(clip.Duration().Seconds() * pps)
		rawX0 := r.X + float32(frame.reorder.cursorX-frame.reorder.grabOffsetX)
		rawX1 := rawX0 + durPx
		drawX0 := max(rawX0, r.X-2)
		drawX1 := min(rawX1, r.X+r.W+2)
		drawW := max(drawX1-drawX0, 1)
		y := geom.laneTop + float32(timelineReorderLiftY)*frame.reorderLift

		p.Fill(mygoui.Rect{X: drawX0 + 1, Y: y + 4, W: drawW, H: geom.clipH}, pal.Background.Alpha(0.35*frame.reorderLift), theme.Radius.SM)

		clipRect := mygoui.Rect{X: drawX0, Y: y, W: drawW, H: geom.clipH}
		clipBg := pal.TimelineClipA
		if draggedAltColor {
			clipBg = pal.TimelineClipB
		}
		p.Fill(clipRect, clipBg, theme.Radius.SM)
		dragMeta := frame.assetMeta[clip.AssetID]
		if dragMeta.missing {
			p.Fill(clipRect, pal.Danger.Alpha(0.14), theme.Radius.SM)
		}
		p.Clip(clipRect, theme.Radius.SM, func() {
			drawClipFilmstrip(p, cache, pal, frame.now, frame.instant, clip, dragMeta, rawX0, drawX0, drawX1, y, geom.clipH, drawVP, frame.services, 1)
			drawClipHeaderOverlay(p, cache, pal, frame.lang, clip, dragMeta.missing, drawX0, y, drawW, geom.clipH, 1)
		})
		dragBorder := pal.TimelineClipSelected
		if dragMeta.missing {
			dragBorder = pal.Danger
		}
		p.Stroke(clipRect, dragBorder, theme.Radius.SM, theme.Spacing.TimelineClipSelectedBorderWidth)

		drawClipHalfWaveform(p, cache, pal, clip, dragMeta, true, rawX0, drawX0, drawX1, geom.waveTop, geom.waveH, drawVP, 1)
	}

	// 5. Insertion indicator line (MediaBin drag-over OR clip reorder)
	if frame.insertAlpha > 0.01 {
		var ix float32
		showLine := false
		switch {
		case frame.dragActive:
			ix = clampFloat32(r.X+float32(frame.dragSlot.X), r.X+1, r.X+r.W-1)
			showLine = true
		case frame.reorder.active:
			localX := reorderInsertLocalX(frame.clips, frame.reorder.origIndex, frame.reorder.targetSlot, drawVP)
			ix = clampFloat32(r.X+localX, r.X+1, r.X+r.W-1)
			showLine = true
		case frame.hasLastInsertX:
			ix = clampFloat32(r.X+frame.lastInsertLocalX, r.X+1, r.X+r.W-1)
			showLine = true
		}
		if showLine {
			lineCol := pal.TimelineInsertLine.Alpha(frame.insertAlpha)
			p.Line(ix, geom.laneTop-4, ix, geom.laneTop+geom.clipH+4, 2, lineCol)
			p.Fill(mygoui.Rect{X: ix - 3, Y: geom.laneTop - 6, W: 6, H: 3}, lineCol, 1)
			p.Fill(mygoui.Rect{X: ix - 3, Y: geom.laneTop + geom.clipH + 3, W: 6, H: 3}, lineCol, 1)
		}
	}
}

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

func drawTimelineFilmstripOverlay(
	p *mygoui.Painter,
	r mygoui.Rect,
	cache *timelineMediaCache,
	frame timelineRenderFrame,
	now time.Time,
	laneTop, clipH float32,
) {
	if frame.instant || now.IsZero() || !cache.HasFilmstrips() || len(frame.clips) == 0 || clipH <= 2 {
		return
	}
	const periodNs = int64(1150 * time.Millisecond)
	phase := float64(now.UnixNano()%periodNs) / float64(periodNs)
	if phase < 0 {
		phase += 1
	}
	peakAlpha := float32(0.09)
	if !frame.pal.Dark {
		peakAlpha = 0.08
	}
	pps := timeline.ClampPPS(frame.vp.PixelsPerSecond)
	needsFrame := false

	for i, clip := range frame.clips {
		if frame.reorder.active && clip.ID == frame.reorder.clipID {
			continue
		}

		startSec := clip.TimelineStart.Seconds()
		durSec := clip.Duration().Seconds()
		yOff := float32(0)
		clipAlpha := float32(1)
		if !frame.trim.active {
			if anim, ok := frame.clipAnims[clip.ID]; ok {
				startSec, durSec, yOff, clipAlpha, _ = anim.eval(now)
			}
		}
		if clipAlpha <= 0.01 {
			continue
		}

		shiftX := clipHorizontalShift(frame, i, clip.ID)
		rawX0 := r.X + float32(startSec*pps-frame.vp.ScrollX) + shiftX
		rawX1 := r.X + float32((startSec+durSec)*pps-frame.vp.ScrollX) + shiftX
		if rawX1 < r.X-4 || rawX0 > r.X+r.W+4 {
			continue
		}
		drawX0 := max(rawX0, r.X)
		drawX1 := min(rawX1, r.X+r.W)
		span := drawX1 - drawX0
		if span < 8 {
			continue
		}

		meta := frame.assetMeta[clip.AssetID]
		if meta.missing || meta.effectivePath == "" || meta.duration <= 0 || clip.SourceDuration <= 0 {
			continue
		}
		strip, status := cache.RequestFilmstrip(meta.effectivePath, meta.duration)
		if status == media.FilmstripFailed {
			continue
		}

		drawVeil := false
		veilAlpha := float32(1)
		if status == media.FilmstripReady {
			hasBmp, failed, hasFade := cache.StripFadeState(strip.Path)
			if failed {
				continue
			}
			if hasBmp && hasFade {
				fadeAlpha := cache.FilmstripFadeAlpha(strip.Path, now, frame.instant)
				if fadeAlpha >= 0.999 {
					continue
				}
				veilAlpha = 1 - fadeAlpha
				drawVeil = veilAlpha > 0.001
			}
		}

		needsFrame = true
		y := laneTop + yOff
		clipRect := mygoui.Rect{X: drawX0, Y: y, W: span, H: clipH}
		p.Clip(clipRect, theme.Radius.SM, func() {
			if drawVeil {
				headerH := min(float32(20), clipH)
				if clipH > headerH {
					clipBg := frame.pal.TimelineClipA
					if i%2 == 1 {
						clipBg = frame.pal.TimelineClipB
					}
					p.Fill(mygoui.Rect{
						X: drawX0,
						Y: y + headerH,
						W: span,
						H: clipH - headerH,
					}, clipBg.Alpha(veilAlpha*clipAlpha), 0)
				}
			}
			bandW := clampFloat32(span*0.42, 48, 160)
			halfW := bandW * 0.5
			bandCenter := (drawX0 - bandW*0.6) + float32(phase)*(span+bandW*1.2)
			edgeCol := frame.pal.Text.Alpha(0)
			peakCol := frame.pal.Text.Alpha(peakAlpha * veilAlpha * clipAlpha)
			if bandCenter > drawX0 && bandCenter-halfW < drawX1 {
				p.FillGradient(mygoui.Rect{
					X: bandCenter - halfW,
					Y: y,
					W: halfW,
					H: clipH,
				}, mygoui.LinearGradient{
					From:  edgeCol,
					To:    peakCol,
					Angle: 90,
				}, 0)
			}
			if bandCenter+halfW > drawX0 && bandCenter < drawX1 {
				p.FillGradient(mygoui.Rect{
					X: bandCenter,
					Y: y,
					W: halfW,
					H: clipH,
				}, mygoui.LinearGradient{
					From:  peakCol,
					To:    edgeCol,
					Angle: 90,
				}, 0)
			}
		})
	}

	if needsFrame {
		p.AnimationFrame()
	}
}

func drawClipFilmstripPlaceholders(
	p *mygoui.Painter,
	pal theme.Palette,
	rawX0, drawX0, drawX1, laneTop, clipH float32,
	alpha float32,
) {
	span := drawX1 - drawX0
	if span <= 1 || clipH <= 2 || alpha <= 0.01 {
		return
	}
	tileW := max(clipH*16.0/9.0, 24)
	firstTile := max(int(math.Floor(float64((drawX0-rawX0)/tileW))), 0)
	lastTile := max(int(math.Ceil(float64((drawX1-rawX0)/tileW))), firstTile)
	cellLineCol := pal.Text.Alpha(0.06 * alpha)
	for tileIdx := firstTile + 1; tileIdx < lastTile; tileIdx++ {
		lx := rawX0 + float32(tileIdx)*tileW
		if lx > drawX0+1 && lx < drawX1-1 {
			p.Line(lx, laneTop+1, lx, laneTop+clipH-1, 1, cellLineCol)
		}
	}
}

func drawClipFilmstrip(
	p *mygoui.Painter,
	cache *timelineMediaCache,
	pal theme.Palette,
	now time.Time,
	instant bool,
	clip timeline.Clip,
	meta timelineAssetMeta,
	rawX0, drawX0, drawX1, laneTop, clipH float32,
	vp timeline.Viewport,
	services mygoui.Services,
	alpha float32,
) {
	if !cache.HasFilmstrips() || meta.missing || meta.effectivePath == "" || meta.duration <= 0 || clip.SourceDuration <= 0 {
		return
	}
	strip, status := cache.RequestFilmstrip(meta.effectivePath, meta.duration)
	if status == media.FilmstripFailed {
		return
	}
	if status == media.FilmstripPending || strip.FrameCount <= 0 {
		drawClipFilmstripPlaceholders(p, pal, rawX0, drawX0, drawX1, laneTop, clipH, alpha)
		return
	}
	bmp, failed := cache.GetOrDecodeStrip(strip.Path, services)
	if bmp == nil {
		if !failed {
			drawClipFilmstripPlaceholders(p, pal, rawX0, drawX0, drawX1, laneTop, clipH, alpha)
		}
		return
	}
	bw, bh := bmp.Size()
	if bw <= 0 || bh <= 0 {
		return
	}

	cache.MarkFilmstripFadeStart(strip.Path, now, instant)
	var imgOpts mygoui.ImageOptions
	if alpha < 0.999 {
		imgOpts.Tint = mygoui.RGBA(255, 255, 255, alpha)
	}
	frameW := float32(bw) / float32(strip.FrameCount)
	frameH := float32(bh)
	tileW := clipH * float32(strip.FrameWidth) / float32(max(strip.FrameHeight, 1))
	if tileW < 24 {
		tileW = 24
	}

	firstTile := max(int(math.Floor(float64((drawX0-rawX0)/tileW))), 0)
	lastTile := max(int(math.Ceil(float64((drawX1-rawX0)/tileW))), firstTile)
	srcDurSec := clip.SourceDuration.Seconds()
	if srcDurSec <= 0 {
		return
	}

	pps := timeline.ClampPPS(vp.PixelsPerSecond)
	for tileIdx := firstTile; tileIdx < lastTile; tileIdx++ {
		tx := rawX0 + float32(tileIdx)*tileW
		localOffsetSec := float64(tx+tileW*0.5-rawX0) / pps
		srcTime := clip.SourceIn + time.Duration(localOffsetSec*float64(time.Second))
		ratio := srcTime.Seconds() / srcDurSec
		if ratio < 0 {
			ratio = 0
		} else if ratio >= 1 {
			ratio = 0.9999
		}
		frameIdx := min(max(int(ratio*float64(strip.FrameCount)), 0), strip.FrameCount-1)
		srcR := mygoui.Rect{
			X: float32(frameIdx) * frameW,
			Y: 0,
			W: frameW,
			H: frameH,
		}
		dstR := mygoui.Rect{
			X: tx,
			Y: laneTop,
			W: tileW + 0.5,
			H: clipH,
		}
		p.ImageRegion(bmp, srcR, dstR, imgOpts)
	}
}

func drawClipHalfWaveform(
	p *mygoui.Painter,
	cache *timelineMediaCache,
	pal theme.Palette,
	clip timeline.Clip,
	meta timelineAssetMeta,
	isSelected bool,
	rawX0, drawX0, drawX1, waveTop, waveH float32,
	vp timeline.Viewport,
	alpha float32,
) {
	if waveH <= 1 || drawX1 <= drawX0 || !cache.HasWaveforms() || !meta.hasAudio || meta.missing || meta.effectivePath == "" || meta.duration <= 0 || clip.SourceDuration <= 0 {
		return
	}
	span := drawX1 - drawX0
	if span <= 0.5 {
		return
	}
	pps := timeline.ClampPPS(vp.PixelsPerSecond)
	paths := cache.WaveformPaths(meta.effectivePath, meta.duration, clip, rawX0, drawX0, drawX1, waveTop, waveH, pps)
	if len(paths) == 0 {
		return
	}

	waveCol := pal.TimelineWaveformFill
	if isSelected {
		waveCol = pal.TimelineWaveformSelected
	}
	col := waveCol.Alpha(alpha)

	p.Clip(mygoui.Rect{X: drawX0, Y: waveTop, W: span, H: waveH}, 0, func() {
		for _, path := range paths {
			p.FillPath(path, col)
		}
	})
}

func drawClipHeaderOverlay(
	p *mygoui.Painter,
	cache *timelineMediaCache,
	pal theme.Palette,
	lang i18n.Language,
	clip timeline.Clip,
	missing bool,
	drawX0, laneTop, drawW, clipH float32,
	alpha float32,
) {
	if drawW < 36 {
		return
	}

	scrimH := min(float32(20), clipH)
	p.Fill(mygoui.Rect{X: drawX0, Y: laneTop, W: drawW, H: scrimH}, pal.TimelineClipScrim.Alpha(alpha), 0)

	padX := float32(6)
	textY := laneTop + 3
	rightText := timeline.FormatTimecode(clip.Duration())
	rightColor := pal.TextMuted.Alpha(alpha)
	if missing {
		rightText = i18n.T(lang, i18n.KeyMediaMissingBadge)
		rightColor = pal.Danger.Alpha(alpha)
	}
	durSpan := mygoui.Span{
		Text:     rightText,
		Font:     theme.Typography.MonoFamily,
		Features: theme.Typography.TabularNums,
		Size:     theme.Typography.SizeXS,
		Weight:   theme.Typography.WeightMedium,
		Color:    rightColor,
	}
	if missing {
		durSpan.Font = theme.Typography.SansFamily
		durSpan.Features = ""
	}
	durW, _ := p.MeasureText(0, durSpan)
	showDur := drawW >= durW+48
	nameMaxW := drawW - padX*2
	if showDur {
		p.RichText(drawX0+drawW-padX-durW, textY, 0, durSpan)
		nameMaxW -= durW + 8
	}

	if nameMaxW >= 18 && clip.Name != "" {
		fitted := cache.FitHeaderText(p, clip.Name, nameMaxW)
		if fitted != "" {
			nameColor := pal.Text.Alpha(alpha)
			if missing {
				nameColor = pal.Danger.Alpha(alpha)
			}
			p.RichText(drawX0+padX, textY, 0, mygoui.Span{
				Text:   fitted,
				Size:   theme.Typography.SizeXS,
				Weight: theme.Typography.WeightMedium,
				Color:  nameColor,
			})
		}
	}
}

func renderTimelineScrollbar(
	c *mygoui.Context,
	s *TimelineState,
	pal theme.Palette,
	total time.Duration,
) {
	vp := s.DisplayViewport()
	contentW := vp.ContentWidth(total)
	if vp.Width <= 0 || contentW <= vp.Width+1 {
		s.clearScrollbarDragging()
		return
	}

	bar := mygoui.Box(c).
		Key("timeline-scrollbar").
		Absolute().
		Left(0).
		Right(0).
		Bottom(0).
		Height(theme.Spacing.TimelineScrollbarHeight).
		Background(pal.TimelineScrollbarTrack).
		Cursor(mygoui.CursorPointer)

	barBounds := bar.Bounds()
	bar.HandleInput(func(ev mygoui.InputEvent) bool {
		trackW := float64(barBounds.W)
		switch ev.Kind {
		case mygoui.InputPointerDown:
			return s.handleScrollbarPointerDown(float64(ev.X), trackW, ev.Button, total)
		case mygoui.InputPointerMove:
			return s.handleScrollbarPointerMove(float64(ev.X), trackW, total)
		case mygoui.InputPointerUp:
			return s.handleScrollbarPointerUp()
		default:
			return false
		}
	})

	hovered := bar.Hovered()
	dragging := s.isScrollbarDragging()

	targetThumb := pal.TimelineScrollbarThumb
	if hovered || dragging {
		targetThumb = pal.TimelineScrollbarThumbHover
	}
	thumbColor := bar.AnimateColor("tl-scrollbar-thumb", targetThumb, components.HoverColorAnimation(dragging))

	bar.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
		thumbW, maxThumbX, maxScroll, _, ok := computeScrollbarMetrics(vp, float64(r.W), total)
		if !ok {
			return
		}
		thumbX := min(max((vp.ScrollX/maxScroll)*maxThumbX, 0), maxThumbX)

		p.Fill(mygoui.Rect{
			X: r.X + float32(thumbX),
			Y: r.Y + 2,
			W: float32(thumbW),
			H: max(r.H-4, 2),
		}, thumbColor, theme.Radius.Pill)
	})
}

func formatZoomScale(pps float64) string {
	pps = timeline.ClampPPS(pps)
	if pps >= 10 {
		return fmt.Sprintf("%.0f px/s", pps)
	}
	if pps >= 1 {
		return fmt.Sprintf("%.1f px/s", pps)
	}
	return fmt.Sprintf("%.2f px/s", pps)
}

func clipHorizontalShift(frame timelineRenderFrame, clipIndex int, clipID string) float32 {
	var shift float32
	if frame.dragActive && frame.makeWayAlpha > 0.01 && clipIndex >= frame.dragSlot.Index {
		shift += float32(timelineMakeWayShiftPx) * frame.makeWayAlpha
	}
	if frame.splitNudge > 0 {
		switch clipID {
		case frame.splitPulse.leftID:
			shift -= frame.splitNudge
		case frame.splitPulse.rightID:
			shift += frame.splitNudge
		}
	}
	return shift
}

func clampFloat32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
