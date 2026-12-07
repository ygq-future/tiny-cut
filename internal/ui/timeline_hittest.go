package ui

import (
	"math"
	"sort"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/theme"
)

type trackLaneGeometry struct {
	rulerH, waveTop, waveH, laneTop, clipH float32
}

func computeTrackLaneLayout(r mygoui.Rect) trackLaneGeometry {
	rulerH := min(theme.Spacing.TimelineRulerHeight, r.H)
	waveTop := r.Y + rulerH
	waveH := min(theme.Spacing.TimelineWaveformHeight, max(r.H-rulerH-40, 0))
	trackAvail := max(r.H-rulerH-waveH-theme.Spacing.TimelineScrollbarHeight, 0)
	padTop, padBottom := theme.Spacing.TimelineTrackPadTop, theme.Spacing.TimelineTrackPadBottom
	clipH := clampFloat32(trackAvail-padTop-padBottom, theme.Spacing.TimelineClipMinHeight, theme.Spacing.TimelineClipMaxHeight)
	if trackAvail < clipH+8 {
		clipH = max(trackAvail-8, 20)
	}
	slack := trackAvail - clipH - padTop - padBottom
	laneTop := waveTop + waveH + max(padTop+slack*0.5, min(padTop, (trackAvail-clipH)*0.5))
	return trackLaneGeometry{rulerH, waveTop, waveH, laneTop, clipH}
}

func computeTrackLaneGeometry(r mygoui.Rect) (rulerH, waveTop, waveH, laneTop, clipH float32) {
	g := computeTrackLaneLayout(r)
	return g.rulerH, g.waveTop, g.waveH, g.laneTop, g.clipH
}

// visibleClipRange returns the [start, end) slice indices of clips overlapping [rX-pad, rX+rW+pad] in O(log N).
func visibleClipRange(clips []timeline.Clip, vp timeline.Viewport, rW, pad float64) (int, int) {
	n := len(clips)
	if n == 0 {
		return 0, 0
	}
	pps := timeline.ClampPPS(vp.PixelsPerSecond)
	minSec := (vp.ScrollX - pad) / pps
	maxSec := (vp.ScrollX + rW + pad) / pps
	lo := sort.Search(n, func(i int) bool { return clips[i].TimelineEnd.Seconds() >= minSec })
	if lo >= n {
		return n, n
	}
	hi := sort.Search(n, func(i int) bool { return clips[i].TimelineStart.Seconds() > maxSec })
	return lo, hi
}

func resolveTrimEdge(x, x0, x1 float64) trimEdge {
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

func hitTestClip(clips []timeline.Clip, vp timeline.Viewport, x, y float64, laneTop, clipH float32) (int, timeline.Clip, trimEdge, bool) {
	n := len(clips)
	if y < float64(laneTop) || y > float64(laneTop+clipH) || n == 0 {
		return 0, timeline.Clip{}, trimEdgeNone, false
	}
	pps := timeline.ClampPPS(vp.PixelsPerSecond)
	targetSec := (x + vp.ScrollX) / pps
	idx := sort.Search(n, func(i int) bool { return clips[i].TimelineEnd.Seconds() >= targetSec })
	// Check idx (and idx-1 for exact boundary ties) in O(1).
	for _, cand := range [2]int{idx - 1, idx} {
		if cand < 0 || cand >= n {
			continue
		}
		c := clips[cand]
		x0, x1 := c.TimelineStart.Seconds()*pps-vp.ScrollX, c.TimelineEnd.Seconds()*pps-vp.ScrollX
		if x >= x0 && x <= x1 {
			return cand, c, resolveTrimEdge(x, x0, x1), true
		}
	}
	first := clips[0]
	firstX0, firstX1 := first.TimelineStart.Seconds()*pps-vp.ScrollX, first.TimelineEnd.Seconds()*pps-vp.ScrollX
	if x >= firstX0-2 && x < firstX0 {
		return 0, first, resolveTrimEdge(x, firstX0, firstX1), true
	}
	last := clips[n-1]
	lastX0, lastX1 := last.TimelineStart.Seconds()*pps-vp.ScrollX, last.TimelineEnd.Seconds()*pps-vp.ScrollX
	if x > lastX1 && x <= lastX1+2 {
		return n - 1, last, resolveTrimEdge(x, lastX0, lastX1), true
	}
	return 0, timeline.Clip{}, trimEdgeNone, false
}

func splitHandleCenterY(laneTop, clipH float32) float32 { return laneTop + clipH }

func hitTestSplitHandle(splits []timeline.SplitPoint, vp timeline.Viewport, x, y float64, laneTop, clipH float32) (timeline.SplitPoint, bool) {
	cy := float64(laneTop + clipH)
	if clipH <= 0 || y < cy-6 || y > cy+10 {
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
	n := len(splits)
	if n == 0 {
		return timeline.SplitPoint{}, false
	}
	pps := timeline.ClampPPS(vp.PixelsPerSecond)
	targetSec := (x + vp.ScrollX) / pps
	pos := sort.Search(n, func(i int) bool { return splits[i].Time.Seconds() >= targetSec })
	var best timeline.SplitPoint
	bestDist, found := math.Inf(1), false
	for _, i := range [2]int{pos - 1, pos} {
		if i < 0 || i >= n {
			continue
		}
		dist := math.Abs(x - (splits[i].Time.Seconds()*pps - vp.ScrollX))
		if dist <= hitR && (!found || dist < bestDist) {
			best, bestDist, found = splits[i], dist, true
		}
	}
	return best, found
}

func computeReorderSlot(clips []timeline.Clip, origIndex int, vp timeline.Viewport, draggedCenterX float64) int {
	pps := timeline.ClampPPS(vp.PixelsPerSecond)
	targetSec := (draggedCenterX + vp.ScrollX) / pps
	// Binary search count of clips with midpoint < targetSec, excluding origIndex.
	pos := sort.Search(len(clips), func(i int) bool {
		return (clips[i].TimelineStart+clips[i].TimelineEnd).Seconds()*0.5 >= targetSec
	})
	destIdx := pos
	if origIndex >= 0 && origIndex < pos {
		destIdx--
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
	var boundarySec float64
	if destIdx > 0 && len(clips) > 0 {
		switch {
		case origIndex < 0 || origIndex >= len(clips):
			boundarySec = clips[min(destIdx, len(clips))-1].TimelineEnd.Seconds()
		case destIdx <= origIndex:
			boundarySec = clips[destIdx-1].TimelineEnd.Seconds()
		default:
			endIdx := min(destIdx, len(clips)-1)
			boundarySec = (clips[endIdx].TimelineEnd - clips[origIndex].Duration()).Seconds()
		}
	}
	return float32(boundarySec*timeline.ClampPPS(vp.PixelsPerSecond) - vp.ScrollX)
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
	laneTop, clipH, canvasH := s.lastLaneTop, s.lastClipH, s.lastCanvasBounds.H
	s.mu.Unlock()
	if canvasH <= 0 {
		canvasH = 140
	}
	geom := computeTrackLaneLayout(mygoui.Rect{W: float32(fallbackVPWidth), H: canvasH})
	if clipH <= 0 {
		return geom.waveTop, geom.laneTop, geom.clipH
	}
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
