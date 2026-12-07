package ui

import (
	"fmt"
	mygoui "github.com/egoist/mygo/ui"
	"time"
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
