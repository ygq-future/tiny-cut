package ui

import (
	mygoui "github.com/egoist/mygo/ui"
	"time"
	"tiny-cut/internal/i18n"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/theme"
)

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
