package ui

import (
	"fmt"
	"math"
	"sort"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/components"
	"tiny-cut/internal/ui/theme"
)

func renderTimelineCanvas(
	c *mygoui.Context, s *TimelineState, pal theme.Palette, lang i18n.Language,
	clips []timeline.Clip, total, playhead time.Duration, assetMeta map[string]timelineAssetMeta, services mygoui.Services,
) {
	canvasEl := mygoui.Box(c).Key("timeline-canvas").Fill().Clip().Focusable().Background(pal.TimelineBg)
	if bounds := canvasEl.Bounds(); bounds.W > 0 {
		s.setViewportWidth(float64(bounds.W))
		geom := computeTrackLaneLayout(mygoui.Rect{W: bounds.W, H: bounds.H})
		s.setCanvasLayout(bounds, geom.laneTop, geom.clipH)
	}
	vp := s.DisplayViewport()
	canvasEl.Cursor(s.canvasCursorShape())
	frameNow, instant := c.Now(), c.Instant()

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
		s.handleMediaDragOver(clips, vp, float64(px), pOver, now, !instant)
	case didDrop:
		if s.handleMediaDrop(clips, vp, dropped.AssetIDs, float64(px), pOver, now, !instant) {
			clips, total, playhead, vp = s.track.Clips(), s.track.TotalDuration(), s.track.Playhead(), s.DisplayViewport()
			assetMeta = snapshotTimelineAssetMeta(s.pool, clips)
		}
	default:
		s.clearMediaDrag(now, !instant)
	}

	frame := s.snapshotRenderFrame(pal, lang, now, instant, clips, total, playhead, vp, s.track.SelectedSet(), assetMeta, services)
	cache := s.media

	canvasEl.Children(func() {
		staticLayer := mygoui.Box(c).Key("timeline-static-layer").Fill().IgnoreInput(true)
		if !frame.hasDynamicLayer {
			staticLayer = staticLayer.Cache()
		}
		staticLayer.Draw(func(p *mygoui.Painter, r mygoui.Rect) { drawTimelineStaticLayer(p, r, cache, frame) })
		mygoui.Box(c).Key("timeline-playhead-overlay").Absolute().Fill().IgnoreInput(true).
			Draw(func(p *mygoui.Painter, r mygoui.Rect) { drawTimelineDynamicOverlay(p, r, cache, frame) })

		if len(clips) == 0 {
			titleKey := i18n.KeyTimelineEmptyTitle
			if frame.dragActive {
				titleKey = i18n.KeyTimelineDropInsertHint
			}
			mygoui.Column(c).Absolute().Left(0).Top(theme.Spacing.TimelineRulerHeight).Right(0).Bottom(0).
				Center().Padding(theme.Spacing.MD).Gap(theme.Spacing.XS).IgnoreInput(true).Children(func() {
				mygoui.Text(c, i18n.T(lang, titleKey)).FontSize(theme.Typography.SizeSM).FontWeight(theme.Typography.WeightMedium).TextColor(pal.Text)
				if !frame.dragActive {
					mygoui.Text(c, i18n.T(lang, i18n.KeyTimelineEmptyHint)).FontSize(theme.Typography.SizeXS).TextColor(pal.TextMuted)
				}
			})
		}
		renderTimelineContextMenu(c, s, pal, lang, services)
	})
}

func drawTimelineStaticLayer(p *mygoui.Painter, r mygoui.Rect, cache *timelineMediaCache, frame timelineRenderFrame) {
	if r.W <= 0 || r.H <= 0 {
		return
	}
	if frame.vp.Width <= 0 {
		frame.vp.Width = float64(r.W)
	}
	drawTimelineStaticContent(p, r, cache, frame, computeTrackLaneLayout(r))
}

func drawTimelineDynamicOverlay(p *mygoui.Painter, r mygoui.Rect, cache *timelineMediaCache, frame timelineRenderFrame) {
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

	if len(frame.clips) > 0 && frame.total >= 0 {
		px := r.X + float32(frame.vp.TimeToX(frame.playhead))
		if px >= r.X-8 && px <= r.X+r.W+8 {
			hw, hh := theme.Spacing.TimelinePlayheadHeadW*0.5, theme.Spacing.TimelinePlayheadHeadH
			topY, botY := max(r.Y+geom.rulerH-hh-2, r.Y+1), r.Y+geom.rulerH
			head := (&mygoui.Path{}).MoveTo(px-hw, topY).LineTo(px+hw, topY).LineTo(px+hw, topY+hh*0.55).LineTo(px, botY).LineTo(px-hw, topY+hh*0.55).Close()
			p.FillPath(head, frame.pal.TimelinePlayhead)
			p.Line(px, botY, px, r.Y+r.H, 1.5, frame.pal.TimelinePlayhead)
		}
	}
	if frame.trimHUDAlpha > 0.01 {
		hud := frame.lastTrimHUD
		if frame.trim.active {
			hud = TrimHUDState{Active: true, ClipID: frame.trim.clipID, IsRight: frame.trim.edge == trimEdgeRight, SourceTime: frame.trim.lastSource, Delta: frame.trim.lastDelta, AnchorX: frame.trim.hudAnchorX}
		}
		labelKey := i18n.KeyTimelineTrimIn
		if hud.IsRight {
			labelKey = i18n.KeyTimelineTrimOut
		}
		text := fmt.Sprintf("%s: %s (%s)", i18n.T(frame.lang, labelKey), timeline.FormatTimecode(hud.SourceTime), timeline.FormatTrimDelta(hud.Delta))
		drawTimelineFloatingHUD(p, r, frame.pal, text, float32(hud.AnchorX), geom.laneTop, frame.trimHUDAlpha)
	}
	if frame.splitHoverAlpha > 0.01 || frame.hasContextSplit {
		drawSplitHoverOverlay(p, r, frame, geom)
	}
}

func drawClipBlock(
	p *mygoui.Painter, cache *timelineMediaCache, frame timelineRenderFrame, geom trackLaneGeometry,
	clip timeline.Clip, altColor, selected, floating bool, rawX0, drawX0, drawX1, y, alpha float32,
	edgeAlpha float32, activeEdge trimEdge,
) {
	pal := frame.pal
	drawW := max(drawX1-drawX0, 3)
	if floating {
		drawW = max(drawX1-drawX0, 1)
		p.Fill(mygoui.Rect{X: drawX0 + 1, Y: y + 4, W: drawW, H: geom.clipH}, pal.Background.Alpha(0.35*frame.reorderLift), theme.Radius.SM)
	}
	meta := frame.assetMeta[clip.AssetID]
	clipRect := mygoui.Rect{X: drawX0, Y: y, W: drawW, H: geom.clipH}
	clipBg := pal.TimelineClipA
	if altColor {
		clipBg = pal.TimelineClipB
	}
	p.Fill(clipRect, clipBg.Alpha(alpha), theme.Radius.SM)
	if meta.missing {
		p.Fill(clipRect, pal.Danger.Alpha(0.14*alpha), theme.Radius.SM)
	}
	p.Clip(clipRect, theme.Radius.SM, func() {
		drawClipFilmstrip(p, cache, pal, frame.now, frame.instant, clip, meta, rawX0, drawX0, drawX1, y, geom.clipH, frame.vp, frame.services, alpha)
		drawClipHeaderOverlay(p, cache, pal, frame.lang, clip, meta.missing, drawX0, y, drawW, geom.clipH, alpha)
	})
	borderCol, borderW := pal.TimelineClipBorder.Alpha(alpha), theme.Spacing.TimelineClipBorderWidth
	switch {
	case meta.missing && selected:
		borderCol, borderW = pal.Danger.Alpha(alpha), theme.Spacing.TimelineClipSelectedBorderWidth
	case meta.missing:
		borderCol = pal.Danger.Alpha(0.85 * alpha)
	case selected:
		borderCol, borderW = pal.TimelineClipSelected.Alpha(alpha), theme.Spacing.TimelineClipSelectedBorderWidth
	}
	p.Stroke(clipRect, borderCol, theme.Radius.SM, borderW)
	if edgeAlpha > 0.01 {
		barW, barX := theme.Spacing.TimelineTrimHandleWidth, drawX0
		if activeEdge == trimEdgeRight {
			barX = drawX0 + drawW - barW
		}
		p.Clip(clipRect, theme.Radius.SM, func() {
			p.Fill(mygoui.Rect{X: barX, Y: y, W: barW, H: geom.clipH}, pal.TimelineTrimHandle.Alpha(edgeAlpha), 0)
		})
	}
	drawClipHalfWaveform(p, cache, pal, clip, meta, selected, rawX0, drawX0, drawX1, geom.waveTop, geom.waveH, frame.vp, alpha)
}

func drawTimelineStaticContent(p *mygoui.Painter, r mygoui.Rect, cache *timelineMediaCache, frame timelineRenderFrame, geom trackLaneGeometry) {
	pal, drawVP := frame.pal, frame.vp
	p.Fill(mygoui.Rect{X: r.X, Y: r.Y, W: r.W, H: geom.rulerH}, pal.TimelineRulerBg, 0)
	p.Line(r.X, r.Y+geom.rulerH, r.X+r.W, r.Y+geom.rulerH, 1, pal.Border)

	for _, tk := range timeline.ComputeRulerTicks(drawVP, float64(theme.Spacing.TimelineRulerMinMajorPx)) {
		tx := r.X + float32(tk.X)
		if tx < r.X-1 || tx > r.X+r.W+1 {
			continue
		}
		if tk.Major {
			p.Line(tx, r.Y+geom.rulerH-10, tx, r.Y+geom.rulerH, 1, pal.TimelineTickMajor)
			if tk.Label != "" && tx+4 < r.X+r.W-18 {
				p.RichText(tx+4, r.Y+3, 0, mygoui.Span{Text: tk.Label, Font: theme.Typography.MonoFamily, Features: theme.Typography.TabularNums, Size: theme.Typography.SizeXS, Color: pal.TextMuted})
			}
		} else {
			p.Line(tx, r.Y+geom.rulerH-5, tx, r.Y+geom.rulerH, 1, pal.TimelineTickMinor)
		}
	}

	pps := timeline.ClampPPS(drawVP.PixelsPerSecond)
	for _, ex := range frame.exitingClips {
		alpha := float32(0)
		if ex.dur > 0 && !frame.now.IsZero() {
			alpha = float32(1 - easeOutCubic(float64(frame.now.Sub(ex.start))/float64(ex.dur)))
		}
		if alpha <= 0.01 {
			continue
		}
		rawX0 := r.X + float32(ex.startSec*pps-drawVP.ScrollX)
		rawX1 := r.X + float32((ex.startSec+ex.durSec)*pps-drawVP.ScrollX)
		if rawX1 < r.X-4 || rawX0 > r.X+r.W+4 {
			continue
		}
		drawClipBlock(p, cache, frame, geom, ex.clip, ex.isAltColor, false, false, rawX0, max(rawX0, r.X-2), min(rawX1, r.X+r.W+2), geom.laneTop, alpha, 0, trimEdgeNone)
	}

	var draggedClip *timeline.Clip
	draggedAltColor := false
	clipStart, clipEnd := 0, len(frame.clips)
	if len(frame.clipAnims) == 0 && !frame.reorder.active && !frame.dragActive && frame.splitNudge == 0 {
		clipStart, clipEnd = visibleClipRange(frame.clips, drawVP, float64(r.W), 8)
	}
	for i := clipStart; i < clipEnd; i++ {
		clip := frame.clips[i]
		if frame.reorder.active && clip.ID == frame.reorder.clipID {
			cCopy := clip
			draggedClip, draggedAltColor = &cCopy, i%2 == 1
			continue
		}
		startSec, durSec := clip.TimelineStart.Seconds(), clip.Duration().Seconds()
		var yOff, alpha float32 = 0, 1
		if !frame.trim.active && len(frame.clipAnims) > 0 {
			if anim, ok := frame.clipAnims[clip.ID]; ok {
				startSec, durSec, yOff, alpha, _ = anim.eval(frame.now)
			}
		}
		shiftX := clipHorizontalShift(frame, i, clip.ID)
		rawX0 := r.X + float32(startSec*pps-drawVP.ScrollX) + shiftX
		rawX1 := r.X + float32((startSec+durSec)*pps-drawVP.ScrollX) + shiftX
		if rawX1 < r.X-4 || rawX0 > r.X+r.W+4 {
			continue
		}
		var edgeAlpha float32
		var activeEdge trimEdge
		if frame.trim.active && frame.trim.clipID == clip.ID {
			edgeAlpha, activeEdge = 1, frame.trim.edge
		} else if !frame.reorder.active && frame.hoverClipID == clip.ID && frame.hoverEdge != trimEdgeNone && frame.trimHoverAlpha > 0.01 {
			edgeAlpha, activeEdge = frame.trimHoverAlpha, frame.hoverEdge
		}
		drawClipBlock(p, cache, frame, geom, clip, i%2 == 1, frame.selected[clip.ID], false, rawX0, max(rawX0, r.X-2), min(rawX1, r.X+r.W+2), geom.laneTop+yOff, alpha, edgeAlpha, activeEdge)
	}

	if !frame.trim.active {
		drawSplitPointMarkers(p, r, frame, geom)
	}
	if frame.splitAlpha > 0.01 {
		if sx := r.X + float32(drawVP.TimeToX(frame.splitPulse.cutTime)); sx >= r.X-4 && sx <= r.X+r.W+4 {
			p.Line(sx, geom.laneTop-4, sx, geom.laneTop+geom.clipH+4, 2, pal.TimelinePlayhead.Alpha(frame.splitAlpha))
		}
	}
	if draggedClip != nil {
		rawX0 := r.X + float32(frame.reorder.cursorX-frame.reorder.grabOffsetX)
		rawX1 := rawX0 + float32(draggedClip.Duration().Seconds()*pps)
		drawClipBlock(p, cache, frame, geom, *draggedClip, draggedAltColor, true, true, rawX0, max(rawX0, r.X-2), min(rawX1, r.X+r.W+2), geom.laneTop+float32(timelineReorderLiftY)*frame.reorderLift, 1, 0, trimEdgeNone)
	}
	if frame.insertAlpha > 0.01 {
		var ix float32
		showLine := false
		switch {
		case frame.dragActive:
			ix, showLine = clampFloat32(r.X+float32(frame.dragSlot.X), r.X+1, r.X+r.W-1), true
		case frame.reorder.active:
			ix, showLine = clampFloat32(r.X+reorderInsertLocalX(frame.clips, frame.reorder.origIndex, frame.reorder.targetSlot, drawVP), r.X+1, r.X+r.W-1), true
		case frame.hasLastInsertX:
			ix, showLine = clampFloat32(r.X+frame.lastInsertLocalX, r.X+1, r.X+r.W-1), true
		}
		if showLine {
			col := pal.TimelineInsertLine.Alpha(frame.insertAlpha)
			p.Line(ix, geom.laneTop-4, ix, geom.laneTop+geom.clipH+4, 2, col)
			p.Fill(mygoui.Rect{X: ix - 3, Y: geom.laneTop - 6, W: 6, H: 3}, col, 1)
			p.Fill(mygoui.Rect{X: ix - 3, Y: geom.laneTop + geom.clipH + 3, W: 6, H: 3}, col, 1)
		}
	}
}

// --- Filmstrip, half-waveform, and clip header overlays ---

func drawTimelineFilmstripOverlay(p *mygoui.Painter, r mygoui.Rect, cache *timelineMediaCache, frame timelineRenderFrame, now time.Time, laneTop, clipH float32) {
	if frame.instant || now.IsZero() || !cache.HasFilmstrips() || len(frame.clips) == 0 || clipH <= 2 {
		return
	}
	const periodNs = int64(1150 * time.Millisecond)
	phase := float64(now.UnixNano()%periodNs) / float64(periodNs)
	if phase < 0 {
		phase++
	}
	peakAlpha := float32(0.09)
	if !frame.pal.Dark {
		peakAlpha = 0.08
	}
	pps, needsFrame := timeline.ClampPPS(frame.vp.PixelsPerSecond), false
	clipStart, clipEnd := 0, len(frame.clips)
	if len(frame.clipAnims) == 0 && !frame.reorder.active && !frame.dragActive && frame.splitNudge == 0 {
		clipStart, clipEnd = visibleClipRange(frame.clips, frame.vp, float64(r.W), 8)
	}
	for i := clipStart; i < clipEnd; i++ {
		clip := frame.clips[i]
		if frame.reorder.active && clip.ID == frame.reorder.clipID {
			continue
		}
		startSec, durSec := clip.TimelineStart.Seconds(), clip.Duration().Seconds()
		var yOff, clipAlpha float32 = 0, 1
		if !frame.trim.active && len(frame.clipAnims) > 0 {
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
		drawX0, drawX1 := max(rawX0, r.X), min(rawX1, r.X+r.W)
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
		drawVeil, veilAlpha := false, float32(1)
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
				veilAlpha, drawVeil = 1-fadeAlpha, 1-fadeAlpha > 0.001
			}
		}
		needsFrame = true
		y := laneTop + yOff
		p.Clip(mygoui.Rect{X: drawX0, Y: y, W: span, H: clipH}, theme.Radius.SM, func() {
			if drawVeil {
				if headerH := min(float32(20), clipH); clipH > headerH {
					bg := frame.pal.TimelineClipA
					if i%2 == 1 {
						bg = frame.pal.TimelineClipB
					}
					p.Fill(mygoui.Rect{X: drawX0, Y: y + headerH, W: span, H: clipH - headerH}, bg.Alpha(veilAlpha*clipAlpha), 0)
				}
			}
			bandW := clampFloat32(span*0.42, 48, 160)
			halfW := bandW * 0.5
			center := (drawX0 - bandW*0.6) + float32(phase)*(span+bandW*1.2)
			edgeCol, peakCol := frame.pal.Text.Alpha(0), frame.pal.Text.Alpha(peakAlpha*veilAlpha*clipAlpha)
			if center > drawX0 && center-halfW < drawX1 {
				p.FillGradient(mygoui.Rect{X: center - halfW, Y: y, W: halfW, H: clipH}, mygoui.LinearGradient{From: edgeCol, To: peakCol, Angle: 90}, 0)
			}
			if center+halfW > drawX0 && center < drawX1 {
				p.FillGradient(mygoui.Rect{X: center, Y: y, W: halfW, H: clipH}, mygoui.LinearGradient{From: peakCol, To: edgeCol, Angle: 90}, 0)
			}
		})
	}
	if needsFrame {
		p.AnimationFrame()
	}
}

func drawClipFilmstripPlaceholders(p *mygoui.Painter, pal theme.Palette, rawX0, drawX0, drawX1, laneTop, clipH, alpha float32) {
	if drawX1-drawX0 <= 1 || clipH <= 2 || alpha <= 0.01 {
		return
	}
	tileW := max(clipH*16.0/9.0, 24)
	firstTile := max(int(math.Floor(float64((drawX0-rawX0)/tileW))), 0)
	lastTile := max(int(math.Ceil(float64((drawX1-rawX0)/tileW))), firstTile)
	col := pal.Text.Alpha(0.06 * alpha)
	for idx := firstTile + 1; idx < lastTile; idx++ {
		if lx := rawX0 + float32(idx)*tileW; lx > drawX0+1 && lx < drawX1-1 {
			p.Line(lx, laneTop+1, lx, laneTop+clipH-1, 1, col)
		}
	}
}

func drawClipFilmstrip(p *mygoui.Painter, cache *timelineMediaCache, pal theme.Palette, now time.Time, instant bool, clip timeline.Clip, meta timelineAssetMeta, rawX0, drawX0, drawX1, laneTop, clipH float32, vp timeline.Viewport, services mygoui.Services, alpha float32) {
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
	frameW, frameH := float32(bw)/float32(strip.FrameCount), float32(bh)
	tileW := max(clipH*float32(strip.FrameWidth)/float32(max(strip.FrameHeight, 1)), 24)
	firstTile := max(int(math.Floor(float64((drawX0-rawX0)/tileW))), 0)
	lastTile := max(int(math.Ceil(float64((drawX1-rawX0)/tileW))), firstTile)
	srcDurSec := clip.SourceDuration.Seconds()
	if srcDurSec <= 0 {
		return
	}
	pps := timeline.ClampPPS(vp.PixelsPerSecond)
	for tileIdx := firstTile; tileIdx < lastTile; tileIdx++ {
		tx := rawX0 + float32(tileIdx)*tileW
		srcTime := clip.SourceIn + time.Duration((float64(tx+tileW*0.5-rawX0)/pps)*float64(time.Second))
		ratio := min(max(srcTime.Seconds()/srcDurSec, 0), 0.9999)
		fIdx := min(max(int(ratio*float64(strip.FrameCount)), 0), strip.FrameCount-1)
		p.ImageRegion(bmp, mygoui.Rect{X: float32(fIdx) * frameW, W: frameW, H: frameH}, mygoui.Rect{X: tx, Y: laneTop, W: tileW + 0.5, H: clipH}, imgOpts)
	}
}

func drawClipHalfWaveform(p *mygoui.Painter, cache *timelineMediaCache, pal theme.Palette, clip timeline.Clip, meta timelineAssetMeta, isSelected bool, rawX0, drawX0, drawX1, waveTop, waveH float32, vp timeline.Viewport, alpha float32) {
	span := drawX1 - drawX0
	if waveH <= 1 || span <= 0.5 || !cache.HasWaveforms() || !meta.hasAudio || meta.missing || meta.effectivePath == "" || meta.duration <= 0 || clip.SourceDuration <= 0 {
		return
	}
	paths := cache.WaveformPaths(meta.effectivePath, meta.duration, clip, rawX0, drawX0, drawX1, waveTop, waveH, timeline.ClampPPS(vp.PixelsPerSecond))
	if len(paths) == 0 {
		return
	}
	col := pal.TimelineWaveformFill
	if isSelected {
		col = pal.TimelineWaveformSelected
	}
	col = col.Alpha(alpha)
	p.Clip(mygoui.Rect{X: drawX0, Y: waveTop, W: span, H: waveH}, 0, func() {
		for _, path := range paths {
			p.FillPath(path, col)
		}
	})
}

func drawClipHeaderOverlay(p *mygoui.Painter, cache *timelineMediaCache, pal theme.Palette, lang i18n.Language, clip timeline.Clip, missing bool, drawX0, laneTop, drawW, clipH, alpha float32) {
	if drawW < 36 {
		return
	}
	p.Fill(mygoui.Rect{X: drawX0, Y: laneTop, W: drawW, H: min(float32(20), clipH)}, pal.TimelineClipScrim.Alpha(alpha), 0)
	padX, textY := float32(6), laneTop+3
	durSpan := mygoui.Span{
		Text: timeline.FormatTimecode(clip.Duration()), Font: theme.Typography.MonoFamily, Features: theme.Typography.TabularNums,
		Size: theme.Typography.SizeXS, Weight: theme.Typography.WeightMedium, Color: pal.TextMuted.Alpha(alpha),
	}
	if missing {
		durSpan.Text, durSpan.Font, durSpan.Features, durSpan.Color = i18n.T(lang, i18n.KeyMediaMissingBadge), theme.Typography.SansFamily, "", pal.Danger.Alpha(alpha)
	}
	durW, _ := p.MeasureText(0, durSpan)
	nameMaxW := drawW - padX*2
	if drawW >= durW+48 {
		p.RichText(drawX0+drawW-padX-durW, textY, 0, durSpan)
		nameMaxW -= durW + 8
	}
	if nameMaxW >= 18 && clip.Name != "" {
		if fitted := cache.FitHeaderText(p, clip.Name, nameMaxW); fitted != "" {
			col := pal.Text.Alpha(alpha)
			if missing {
				col = pal.Danger.Alpha(alpha)
			}
			p.RichText(drawX0+padX, textY, 0, mygoui.Span{Text: fitted, Size: theme.Typography.SizeXS, Weight: theme.Typography.WeightMedium, Color: col})
		}
	}
}

// --- Floating HUD, split point markers, and context menu overlays ---

func drawTimelineFloatingHUD(p *mygoui.Painter, r mygoui.Rect, pal theme.Palette, text string, anchorLocalX, laneTop, alpha float32) {
	span := mygoui.Span{Text: text, Font: theme.Typography.MonoFamily, Features: theme.Typography.TabularNums, Size: theme.Typography.SizeXS, Weight: theme.Typography.WeightMedium, Color: pal.PreviewOverlayText.Alpha(alpha)}
	tw, th := p.MeasureText(0, span)
	padX, padY := float32(7), float32(3)
	pillW, pillH := tw+padX*2, th+padY*2
	pillX := clampFloat32(r.X+anchorLocalX-pillW*0.5, r.X+4, max(r.X+r.W-pillW-4, r.X+4))
	pillY := max(laneTop-pillH-6+(1-alpha)*4, r.Y+2)
	rect := mygoui.Rect{X: pillX, Y: pillY, W: pillW, H: pillH}
	p.Fill(rect, pal.PreviewOverlayBg.Alpha(alpha), theme.Radius.SM)
	p.Stroke(rect, pal.Border.Alpha(alpha), theme.Radius.SM, 1)
	p.RichText(pillX+padX, pillY+padY, 0, span)
}

func drawSplitPointMarkers(p *mygoui.Painter, r mygoui.Rect, frame timelineRenderFrame, geom trackLaneGeometry) {
	if len(frame.splitPoints) == 0 {
		return
	}
	pps := timeline.ClampPPS(frame.vp.PixelsPerSecond)
	minSec, maxSec := (frame.vp.ScrollX-10)/pps, (frame.vp.ScrollX+float64(r.W)+10)/pps
	lo := sort.Search(len(frame.splitPoints), func(i int) bool { return frame.splitPoints[i].Time.Seconds() >= minSec })
	half, cy := theme.Spacing.TimelineSplitMarkerSize*0.5, splitHandleCenterY(geom.laneTop, geom.clipH)
	for i := lo; i < len(frame.splitPoints); i++ {
		sp := frame.splitPoints[i]
		if sp.Time.Seconds() > maxSec {
			break
		}
		if frame.reorder.active && (sp.LeftClipID == frame.reorder.clipID || sp.RightClipID == frame.reorder.clipID) {
			continue
		}
		if _, animL := frame.clipAnims[sp.LeftClipID]; animL {
			continue
		}
		if _, animR := frame.clipAnims[sp.RightClipID]; animR {
			continue
		}
		sx := r.X + float32(sp.Time.Seconds()*pps-frame.vp.ScrollX)
		p.Line(sx, geom.laneTop+1, sx, geom.laneTop+5, 1.25, frame.pal.BorderHover.Alpha(0.75))
		p.Line(sx, geom.laneTop+geom.clipH-5, sx, geom.laneTop+geom.clipH-1, 1.25, frame.pal.BorderHover.Alpha(0.75))
		diamond := (&mygoui.Path{}).MoveTo(sx, cy-half).LineTo(sx+half, cy).LineTo(sx, cy+half).LineTo(sx-half, cy).Close()
		p.FillPath(diamond, frame.pal.SurfaceElevated)
		p.StrokePath(diamond, 1, frame.pal.BorderHover)
	}
}

func drawSplitHoverOverlay(p *mygoui.Painter, r mygoui.Rect, frame timelineRenderFrame, geom trackLaneGeometry) {
	var sp timeline.SplitPoint
	ok, alpha := false, frame.splitHoverAlpha
	switch {
	case frame.hasContextSplit:
		sp, ok, alpha = frame.contextSplit, true, max(alpha, 1)
	case frame.hasHoverSplit:
		sp, ok = frame.hoverSplit, true
	case frame.hasLastHoverSplit:
		sp, ok = frame.lastHoverSplit, true
	}
	if !ok || alpha <= 0.01 {
		return
	}
	sx := r.X + float32(frame.vp.TimeToX(sp.Time))
	if sx < r.X-16 || sx > r.X+r.W+16 {
		return
	}
	p.Line(sx, geom.laneTop, sx, geom.laneTop+geom.clipH, 1.5, frame.pal.TimelineClipSelected.Alpha(0.85*alpha))
	cy, pillSize := splitHandleCenterY(geom.laneTop, geom.clipH), theme.Spacing.TimelineSplitPillSize*(0.85+0.15*alpha)
	half := pillSize * 0.5
	pillRect := mygoui.Rect{X: sx - half, Y: cy - half, W: pillSize, H: pillSize}
	p.Fill(pillRect, frame.pal.Accent.Alpha(alpha), theme.Radius.Pill)
	p.Stroke(pillRect, frame.pal.Background.Alpha(0.65*alpha), theme.Radius.Pill, 1)
	cross, crossCol := float32(3.2), frame.pal.AccentText.Alpha(alpha)
	p.Line(sx-cross, cy-cross, sx+cross, cy+cross, 1.5, crossCol)
	p.Line(sx-cross, cy+cross, sx+cross, cy-cross, 1.5, crossCol)
	if frame.splitHoverAlpha > 0.01 && !frame.hasContextSplit {
		label := fmt.Sprintf("%s · %s", i18n.T(frame.lang, i18n.KeyTimelineContextDeleteSplit), timeline.FormatTimecode(sp.Time))
		drawTimelineFloatingHUD(p, r, frame.pal, label, sx-r.X, geom.laneTop, alpha)
	}
}

func renderTimelineContextMenu(c *mygoui.Context, s *TimelineState, pal theme.Palette, lang i18n.Language, services mygoui.Services) {
	menu := s.contextMenuSnapshot()
	anchor := mygoui.Box(c).Key("timeline-context-anchor").Absolute().Left(menu.localX).Top(menu.localY).Size(1, 1).IgnoreInput(true)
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
		panel.AttachTo(anchor, mygoui.AnchorBottomLeft, mygoui.AnchorTopLeft).Margin(theme.Spacing.XS, 0, 0, 0).
			Width(theme.Spacing.TimelineContextMenuWidth).Padding(theme.Spacing.XS).Gap(2).
			Background(pal.SurfaceElevated).Border(1, pal.Border).Radius(theme.Radius.MD).
			Shadow(0, 8, 20, 0, mygoui.RGBA(0, 0, 0, shadowAlpha*progress)).Opacity(progress).Scale(scale, scale).Translate(0, (1-progress)*4)
		if !menu.open {
			panel.IgnoreInput(true)
		}
		if menu.hasSplit {
			renderTimelineContextMenuItem(c, pal, "tl-ctx-delete-split", i18n.T(lang, i18n.KeyTimelineContextDeleteSplit), timeline.FormatTimecode(menu.split.Time), false, menu.open, func() {
				s.DeleteSplitPoint(menu.split.LeftClipID, menu.split.RightClipID, c.Now(), !c.Instant())
				services.Invalidate()
			})
			return
		}
		if menu.hasClip {
			renderTimelineContextMenuItem(c, pal, "tl-ctx-split-here", i18n.T(lang, i18n.KeyTimelineContextSplitHere), "S", !s.track.CanSplitAt(menu.timelineAt), menu.open, func() {
				s.SplitAtTime(menu.timelineAt, c.Now(), !c.Instant())
				services.Invalidate()
			})
			renderTimelineContextMenuItem(c, pal, "tl-ctx-delete-clip", i18n.T(lang, i18n.KeyTimelineContextDeleteClip), "Del", false, menu.open, func() {
				s.DeleteSelected(c.Now(), !c.Instant())
				s.closeContextMenu()
				services.Invalidate()
			})
		}
	})
	if !visible && menu.open {
		s.closeContextMenu()
	}
}

func renderTimelineContextMenuItem(c *mygoui.Context, pal theme.Palette, key, label, hint string, disabled, open bool, onActivate func()) {
	item := mygoui.Row(c).Key(key).FillWidth().Height(theme.Spacing.SpeedOptionHeight).Padding(0, theme.Spacing.SM).
		Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Radius(theme.Radius.SM).Role(mygoui.RoleButton).Label(label)
	if !disabled {
		item = item.Cursor(mygoui.CursorPointer)
	}
	hovered, pressed := open && !disabled && item.Hovered(), open && !disabled && item.Pressed()
	anim := components.HoverColorAnimation(pressed)
	targetBG, targetFG, hintFG := mygoui.Transparent, pal.Text, pal.TextMuted
	switch {
	case disabled:
		targetFG, hintFG = pal.TextMuted.Alpha(0.5), pal.TextMuted.Alpha(0.4)
	case pressed:
		targetBG = pal.ControlPressed
	case hovered:
		targetBG = pal.ControlHover
	}
	if bg := item.AnimateColor(key+"-bg", targetBG, anim); bg.A > 0 {
		item = item.Background(bg)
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
		mygoui.Text(c, label).SingleLine().FontSize(theme.Typography.SizeXS).FontWeight(theme.Typography.WeightMedium).TextColor(fg).Grow(1)
		if hint != "" {
			mygoui.Text(c, hint).SingleLine().Font(theme.Typography.MonoFamily).FontFeatures(theme.Typography.TabularNums).FontSize(theme.Typography.SizeXS).TextColor(hintFG).Shrink(0)
		}
	})
}
