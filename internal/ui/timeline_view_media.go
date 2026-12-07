package ui

import (
	mygoui "github.com/egoist/mygo/ui"
	"math"
	"time"
	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/theme"
)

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
