package ui

import (
	"fmt"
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
func RenderTimeline(c *mygoui.Context, s *TimelineState, pal theme.Palette, lang i18n.Language, allowShortcuts bool) {
	if s == nil {
		return
	}
	services := c.Services()
	s.setFrameInputContext(services, c.Modifiers())

	clips, total, playhead := s.track.Clips(), s.track.TotalDuration(), s.track.Playhead()
	now, instant := c.Now(), c.Instant()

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
		case !gestureActive && s.track.SelectedCount() > 0 && c.Shortcut(0, mygoui.KeyEscape):
			s.ClearSelection()
		case c.Shortcut(0, mygoui.KeyS) || c.Shortcut(mygoui.Ctrl, mygoui.KeyK):
			s.SplitAtPlayhead(now, !instant)
		case !gestureActive && c.Shortcut(0, mygoui.KeyM):
			s.DeleteSplitAtPlayhead(now, !instant)
		case c.Shortcut(0, mygoui.KeyQ):
			s.RippleTrimLeftAtPlayhead(now, !instant)
		case c.Shortcut(0, mygoui.KeyW):
			s.RippleTrimRightAtPlayhead(now, !instant)
		case !gestureActive && delEnabled && s.track.SelectedCount() > 0 && (c.Shortcut(0, mygoui.KeyDelete) || c.Shortcut(0, mygoui.KeyBackspace) || c.Shortcut(0, mygoui.KeyD)):
			s.DeleteSelected(now, !instant)
		case !gestureActive && len(clips) > 0 && c.Shortcut(0, mygoui.KeyF):
			s.ToggleFitToWindow(now, !instant)
		}
		clips, total, playhead = s.track.Clips(), s.track.TotalDuration(), s.track.Playhead()
	}

	animActive := s.stepTimelineAnimations(now, instant)
	scrubScrolling := s.stepScrubAutoScroll(now)
	if scrubScrolling {
		clips, total, playhead = s.track.Clips(), s.track.TotalDuration(), s.track.Playhead()
	}
	assetMeta := snapshotTimelineAssetMeta(s.pool, clips)
	if animActive || scrubScrolling {
		c.AnimationFrame()
	}

	mygoui.Column(c).Fill().Background(pal.Surface).BorderWidth(1, 0, 0, 0).BorderColor(pal.Border).Children(func() {
		renderTimelineToolbar(c, s, pal, lang, len(clips), playhead, total)
		mygoui.Box(c).Key("timeline-body").FillWidth().Grow(1).Clip().Children(func() {
			renderTimelineCanvas(c, s, pal, lang, clips, total, playhead, assetMeta, services)
			renderTimelineScrollbar(c, s, pal, total)
		})
	})
}

func renderTimelineToolbar(c *mygoui.Context, s *TimelineState, pal theme.Palette, lang i18n.Language, clipCount int, playhead, total time.Duration) {
	vp := s.DisplayViewport()
	now, anim := c.Now(), !c.Instant()
	tbBtn := func(key string, labelKey, tipKey i18n.Key, shortcut string, variant components.ButtonVariant, disabled, active bool, fn func()) {
		if components.Button(c, pal, i18n.T(lang, labelKey), components.ButtonOptions{
			Key: key, Variant: variant, Size: components.ButtonSize2XS, Disabled: disabled, Active: active,
			Tooltip: i18n.T(lang, tipKey), Shortcut: shortcut,
		}).Clicked() && fn != nil {
			fn()
		}
	}

	mygoui.Row(c).FillWidth().Height(theme.Spacing.TimelineToolbarHeight).Padding(0, theme.Spacing.MD).
		Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Background(pal.Surface).BorderWidth(0, 0, 1, 0).BorderColor(pal.Border).
		Children(func() {
			mygoui.Row(c).Grow(1).Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
				renderTimecodePair(c, pal, playhead, total)
				if clipCount > 0 {
					countText := i18n.Tf(lang, i18n.KeyTimelineClipCount, clipCount)
					if clipCount == 1 {
						countText = i18n.T(lang, i18n.KeyTimelineClipCountOne)
					}
					mygoui.Row(c).Padding(theme.Spacing.BadgePadY, theme.Spacing.BadgePadX).Background(pal.BadgeBg).Radius(theme.Radius.Pill).Children(func() {
						mygoui.Text(c, countText).SingleLine().Font(theme.Typography.MonoFamily).FontFeatures(theme.Typography.TabularNums).
							FontSize(theme.Typography.SizeXS).TextColor(pal.BadgeText)
					})
				}
			})

			mygoui.Box(c).Width(1).Height(14).Background(pal.Border)
			mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
				tbBtn("tl-split", i18n.KeyTimelineSplit, i18n.KeyTooltipTimelineSplit, "S", components.ButtonGhost, !s.track.CanSplitAt(playhead), false, func() { s.SplitAtPlayhead(now, anim) })
				tbBtn("tl-delete-split", i18n.KeyTimelineDeleteSplit, i18n.KeyTooltipTimelineDeleteSplit, "M", components.ButtonGhost, !s.track.CanDeleteSplitAt(playhead), false, func() { s.DeleteSplitAtPlayhead(now, anim) })
				tbBtn("tl-ripple-left", i18n.KeyTimelineRippleLeft, i18n.KeyTooltipTimelineRippleLeft, "Q", components.ButtonGhost, !s.track.CanRippleTrimLeftAt(playhead), false, func() { s.RippleTrimLeftAtPlayhead(now, anim) })
				tbBtn("tl-ripple-right", i18n.KeyTimelineRippleRight, i18n.KeyTooltipTimelineRippleRight, "W", components.ButtonGhost, !s.track.CanRippleTrimRightAt(playhead), false, func() { s.RippleTrimRightAtPlayhead(now, anim) })
				tbBtn("tl-delete", i18n.KeyTimelineDelete, i18n.KeyTooltipTimelineDelete, "Del / D", components.ButtonGhost, s.track.SelectedCount() == 0, false, func() { s.DeleteSelected(now, anim) })
				mygoui.Box(c).Width(1).Height(14).Background(pal.Border)
				tbBtn("tl-undo", i18n.KeyTimelineUndo, i18n.KeyTooltipTimelineUndo, "Ctrl+Z", components.ButtonGhost, !s.CanUndo(), false, func() { s.Undo(now, anim) })
				tbBtn("tl-redo", i18n.KeyTimelineRedo, i18n.KeyTooltipTimelineRedo, "Ctrl+Shift+Z", components.ButtonGhost, !s.CanRedo(), false, func() { s.Redo(now, anim) })
			})

			mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
				ctrlWheel := i18n.T(lang, i18n.KeyShortcutCtrlWheel)
				tbBtn("tl-zoom-out", i18n.KeyTimelineZoomOut, i18n.KeyTooltipTimelineZoomOut, ctrlWheel, components.ButtonGhost, clipCount == 0, false, func() { s.ZoomByCenter(1/timelineZoomButtonFactor, now, anim) })
				mygoui.Text(c, formatZoomScale(vp.PixelsPerSecond)).SingleLine().Font(theme.Typography.MonoFamily).
					FontFeatures(theme.Typography.TabularNums).FontSize(theme.Typography.SizeXS).TextColor(pal.TextMuted)
				tbBtn("tl-zoom-in", i18n.KeyTimelineZoomIn, i18n.KeyTooltipTimelineZoomIn, ctrlWheel, components.ButtonGhost, clipCount == 0, false, func() { s.ZoomByCenter(timelineZoomButtonFactor, now, anim) })
				tbBtn("tl-fit", i18n.KeyTimelineFitWindow, i18n.KeyTooltipTimelineFitWindow, "F", components.ButtonDefault, clipCount == 0, s.IsFitToggleActive(), func() { s.ToggleFitToWindow(now, anim) })
				mygoui.Box(c).Width(1).Height(14).Background(pal.Border)
				renderTargetFPSControl(c, s, pal, lang)
				tbBtn("tl-export", i18n.KeyTimelineExport, i18n.KeyTooltipTimelineExport, "Ctrl+E", components.ButtonPrimary, clipCount == 0, false, s.onOpenExport)
			})
		})
}

func renderTargetFPSControl(c *mygoui.Context, s *TimelineState, pal theme.Palette, lang i18n.Language) {
	curFPS := media.TargetFPSAuto
	if s.getTargetFPS != nil {
		curFPS = media.NormalizeTargetFPS(s.getTargetFPS())
	}
	badgeLabel := i18n.T(lang, i18n.KeyTargetFPSBadgeAuto)
	if curFPS > 0 {
		badgeLabel = media.FormatFPSLabel(float64(curFPS))
	}
	opts := make([]popoverOption, len(media.TargetFPSPresets))
	for i, preset := range media.TargetFPSPresets {
		p := preset
		lbl := i18n.T(lang, i18n.KeyTargetFPSAuto)
		if p > 0 {
			lbl = media.FormatFPSLabel(float64(p))
		}
		opts[i] = popoverOption{
			key: "target-fps-opt-" + lbl, label: lbl, selected: curFPS == p,
			onSelect: func() {
				if s.onTargetFPSChanged != nil {
					s.onTargetFPSChanged(p)
				}
			},
		}
	}
	renderCompactPopoverPicker(c, pal, "timeline-target-fps-trigger", "target-fps-open", "fps",
		i18n.T(lang, i18n.KeyTargetFPSLabel), badgeLabel,
		i18n.T(lang, i18n.KeyTooltipTargetFPS), "", curFPS != media.TargetFPSAuto, opts)
}

func renderTimelineScrollbar(c *mygoui.Context, s *TimelineState, pal theme.Palette, total time.Duration) {
	vp := s.DisplayViewport()
	if vp.Width <= 0 || vp.ContentWidth(total) <= vp.Width+1 {
		s.clearScrollbarDragging()
		return
	}
	bar := mygoui.Box(c).Key("timeline-scrollbar").Absolute().Left(0).Right(0).Bottom(0).
		Height(theme.Spacing.TimelineScrollbarHeight).Background(pal.TimelineScrollbarTrack).Cursor(mygoui.CursorPointer)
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
	dragging := s.isScrollbarDragging()
	targetThumb := pal.TimelineScrollbarThumb
	if bar.Hovered() || dragging {
		targetThumb = pal.TimelineScrollbarThumbHover
	}
	thumbColor := bar.AnimateColor("tl-scrollbar-thumb", targetThumb, components.HoverColorAnimation(dragging))
	bar.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
		thumbW, maxThumbX, maxScroll, _, ok := computeScrollbarMetrics(vp, float64(r.W), total)
		if !ok {
			return
		}
		thumbX := min(max((vp.ScrollX/maxScroll)*maxThumbX, 0), maxThumbX)
		p.Fill(mygoui.Rect{X: r.X + float32(thumbX), Y: r.Y + 2, W: float32(thumbW), H: max(r.H-4, 2)}, thumbColor, theme.Radius.Pill)
	})
}

func formatZoomScale(pps float64) string {
	pps = timeline.ClampPPS(pps)
	switch {
	case pps >= 10:
		return fmt.Sprintf("%.0f px/s", pps)
	case pps >= 1:
		return fmt.Sprintf("%.1f px/s", pps)
	default:
		return fmt.Sprintf("%.2f px/s", pps)
	}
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

func clampFloat32(v, lo, hi float32) float32 { return min(max(v, lo), hi) }
