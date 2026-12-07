package ui

import (
	mygoui "github.com/egoist/mygo/ui"
	"math"
	"time"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/theme"
)

type trackLaneGeometry struct {
	rulerH  float32
	waveTop float32
	waveH   float32
	laneTop float32
	clipH   float32
}

func computeTrackLaneLayout(r mygoui.Rect) trackLaneGeometry {
	rulerH := min(theme.Spacing.TimelineRulerHeight, r.H)
	waveTop := r.Y + rulerH
	waveH := min(theme.Spacing.TimelineWaveformHeight, max(r.H-rulerH-40, 0))
	scrollReserve := theme.Spacing.TimelineScrollbarHeight
	trackAvail := max(r.H-rulerH-waveH-scrollReserve, 0)
	padTop := theme.Spacing.TimelineTrackPadTop
	padBottom := theme.Spacing.TimelineTrackPadBottom
	clipH := clampFloat32(
		trackAvail-padTop-padBottom,
		theme.Spacing.TimelineClipMinHeight,
		theme.Spacing.TimelineClipMaxHeight,
	)
	if trackAvail < clipH+8 {
		clipH = max(trackAvail-8, 20)
	}
	slack := trackAvail - clipH - padTop - padBottom
	laneTop := waveTop + waveH + max(padTop+slack*0.5, min(padTop, (trackAvail-clipH)*0.5))
	return trackLaneGeometry{
		rulerH:  rulerH,
		waveTop: waveTop,
		waveH:   waveH,
		laneTop: laneTop,
		clipH:   clipH,
	}
}

func computeTrackLaneGeometry(r mygoui.Rect) (rulerH, waveTop, waveH, laneTop, clipH float32) {
	g := computeTrackLaneLayout(r)
	return g.rulerH, g.waveTop, g.waveH, g.laneTop, g.clipH
}

func hitTestClip(clips []timeline.Clip, vp timeline.Viewport, x, y float64, laneTop, clipH float32) (int, timeline.Clip, trimEdge, bool) {
	if y < float64(laneTop) || y > float64(laneTop+clipH) || len(clips) == 0 {
		return 0, timeline.Clip{}, trimEdgeNone, false
	}
	resolveEdge := func(x0, x1 float64) trimEdge {
		w := x1 - x0
		if w < timelineTrimHotzoneMinClipPx {
			return trimEdgeNone
		}
		hz := min(float64(theme.Spacing.TimelineTrimHotzoneWidth), max(w*0.3, 2))
		if x <= x0+hz {
			return trimEdgeLeft
		}
		if x >= x1-hz {
			return trimEdgeRight
		}
		return trimEdgeNone
	}
	for i, c := range clips {
		x0 := vp.TimeToX(c.TimelineStart)
		x1 := vp.TimeToX(c.TimelineEnd)
		if x >= x0 && x <= x1 {
			return i, c, resolveEdge(x0, x1), true
		}
	}
	first := clips[0]
	firstX0 := vp.TimeToX(first.TimelineStart)
	firstX1 := vp.TimeToX(first.TimelineEnd)
	if x >= firstX0-2 && x < firstX0 {
		return 0, first, resolveEdge(firstX0, firstX1), true
	}
	lastIdx := len(clips) - 1
	last := clips[lastIdx]
	lastX0 := vp.TimeToX(last.TimelineStart)
	lastX1 := vp.TimeToX(last.TimelineEnd)
	if x > lastX1 && x <= lastX1+2 {
		return lastIdx, last, resolveEdge(lastX0, lastX1), true
	}
	return 0, timeline.Clip{}, trimEdgeNone, false
}

func splitHandleCenterY(laneTop, clipH float32) float32 {
	return laneTop + clipH
}

func hitTestSplitHandle(splits []timeline.SplitPoint, vp timeline.Viewport, x, y float64, laneTop, clipH float32) (timeline.SplitPoint, bool) {
	if clipH <= 0 {
		return timeline.SplitPoint{}, false
	}
	cy := float64(splitHandleCenterY(laneTop, clipH))
	if y < cy-6 || y > cy+10 {
		return timeline.SplitPoint{}, false
	}
	return nearestSplitPoint(splits, vp, x, float64(theme.Spacing.TimelineSplitHitRadius))
}

func hitTestSplitSeam(splits []timeline.SplitPoint, vp timeline.Viewport, x, y float64, waveTop, laneTop, clipH float32) (timeline.SplitPoint, bool) {
	if clipH <= 0 || y < float64(waveTop) || y > float64(laneTop+clipH+10) {
		return timeline.SplitPoint{}, false
	}
	return nearestSplitPoint(splits, vp, x, float64(theme.Spacing.TimelineSplitHitRadius)+2)
}

func nearestSplitPoint(splits []timeline.SplitPoint, vp timeline.Viewport, x, hitR float64) (timeline.SplitPoint, bool) {
	if len(splits) == 0 {
		return timeline.SplitPoint{}, false
	}
	var (
		best     timeline.SplitPoint
		bestDist float64
		found    bool
	)
	for _, sp := range splits {
		dist := math.Abs(x - vp.TimeToX(sp.Time))
		if dist <= hitR && (!found || dist < bestDist) {
			best = sp
			bestDist = dist
			found = true
		}
	}
	return best, found
}

func computeReorderSlot(clips []timeline.Clip, origIndex int, vp timeline.Viewport, draggedCenterX float64) int {
	destIdx := 0
	for i, c := range clips {
		if i == origIndex {
			continue
		}
		mid := (vp.TimeToX(c.TimelineStart) + vp.TimeToX(c.TimelineEnd)) * 0.5
		if draggedCenterX > mid {
			destIdx++
		}
	}
	if destIdx >= origIndex {
		return destIdx + 1
	}
	return destIdx
}

func reorderInsertLocalX(clips []timeline.Clip, origIndex, targetSlot int, vp timeline.Viewport) float32 {
	destIdx := targetSlot
	if targetSlot > origIndex {
		destIdx--
	}
	boundarySec := 0.0
	cnt := 0
	for i, c := range clips {
		if i == origIndex {
			continue
		}
		if cnt >= destIdx {
			break
		}
		boundarySec += c.Duration().Seconds()
		cnt++
	}
	pps := timeline.ClampPPS(vp.PixelsPerSecond)
	return float32(boundarySec*pps - vp.ScrollX)
}

func scrubEventTime(evTime, fallback time.Time) time.Time {
	if !evTime.IsZero() {
		return evTime
	}
	if !fallback.IsZero() {
		return fallback
	}
	return time.Now()
}

func (s *TimelineState) laneGeometry(fallbackVPWidth float64) (laneTop, clipH float32) {
	_, laneTop, clipH = s.trackGeom(fallbackVPWidth)
	return laneTop, clipH
}

func (s *TimelineState) trackGeom(fallbackVPWidth float64) (waveTop, laneTop, clipH float32) {
	s.mu.Lock()
	laneTop = s.lastLaneTop
	clipH = s.lastClipH
	canvasH := s.lastCanvasBounds.H
	s.mu.Unlock()
	if clipH <= 0 {
		geom := computeTrackLaneLayout(mygoui.Rect{W: float32(fallbackVPWidth), H: 140})
		return geom.waveTop, geom.laneTop, geom.clipH
	}
	if canvasH <= 0 {
		canvasH = 140
	}
	geom := computeTrackLaneLayout(mygoui.Rect{W: float32(fallbackVPWidth), H: canvasH})
	return geom.waveTop, laneTop, clipH
}

func (s *TimelineState) canvasCursorShape() mygoui.Cursor {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.hasHoverSplit || s.pendingSplit.pending:
		return mygoui.CursorPointer
	case s.trim.active || (s.hoverClipID != "" && s.hoverEdge != trimEdgeNone):
		return mygoui.CursorResizeEW
	case s.reorder.active:
		return mygoui.CursorGrabbing
	case s.hoverClipID != "":
		return mygoui.CursorGrab
	default:
		return mygoui.CursorDefault
	}
}
