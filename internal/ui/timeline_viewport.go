package ui

import (
	"math"
	"time"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/theme"
)

func (s *TimelineState) clearFitToggleLocked() {
	s.fitToggleActive = false
	s.fitPrevPPS = 0
	s.fitPrevScrollX = 0
}

func (s *TimelineState) applyViewportTransitionLocked(fromPPS, fromScrollX float64, dur time.Duration, now time.Time, animate bool) {
	if !animate || now.IsZero() {
		s.displayVP = s.targetVP
		s.animActive = false
		return
	}
	s.animActive = true
	s.animStart = now
	s.animDur = dur
	s.animFromPPS = fromPPS
	s.animToPPS = s.targetVP.PixelsPerSecond
	s.animFromScrollX = fromScrollX
	s.animToScrollX = s.targetVP.ScrollX
	s.animAnchored = false
}

func (s *TimelineState) syncViewportAfterInsertLocked(prevCount int, total time.Duration) bool {
	s.clearFitToggleLocked()
	if prevCount != 0 || total <= 0 {
		return false
	}
	s.targetVP.FitInitial(total)
	s.displayVP = s.targetVP
	s.animActive = false
	return true
}

// EnsurePlayheadVisible smoothly scrolls the timeline viewport when playhead nears the edges.
func (s *TimelineState) EnsurePlayheadVisible(playhead time.Duration, now time.Time, animate bool) {
	total := s.track.TotalDuration()
	s.mu.Lock()
	if s.autoFollowPaused || s.scrubbing || s.trim.active || s.reorder.active {
		s.mu.Unlock()
		return
	}
	if s.targetVP.Width <= 0 || total <= 0 {
		s.mu.Unlock()
		return
	}
	px := s.targetVP.TimeToX(playhead)
	rightTrigger := s.targetVP.Width * 0.92
	if s.targetVP.Width < 250 {
		rightTrigger = max(s.targetVP.Width-20, 0)
	}
	if px >= 0 && px <= rightTrigger {
		s.mu.Unlock()
		return
	}
	desiredScroll := playhead.Seconds()*timeline.ClampPPS(s.targetVP.PixelsPerSecond) - s.targetVP.Width*0.15
	maxScroll := s.targetVP.MaxScrollX(total)
	if desiredScroll < 0 {
		desiredScroll = 0
	} else if desiredScroll > maxScroll {
		desiredScroll = maxScroll
	}
	if math.Abs(desiredScroll-s.targetVP.ScrollX) < 1 {
		s.mu.Unlock()
		return
	}
	s.targetVP.ScrollX = desiredScroll
	if !animate || now.IsZero() {
		s.displayVP = s.targetVP
		s.animActive = false
	} else {
		s.animActive = true
		s.animStart = now
		s.animDur = theme.Motion.Smooth
		s.animFromPPS = s.targetVP.PixelsPerSecond
		s.animToPPS = s.targetVP.PixelsPerSecond
		s.animFromScrollX = s.displayVP.ScrollX
		s.animToScrollX = desiredScroll
		s.animAnchored = false
	}
	s.mu.Unlock()
	s.invalidate()
}

// ZoomAt zooms the timeline viewport around local canvas coordinate anchorX.
func (s *TimelineState) ZoomAt(anchorX, factor float64, now time.Time, animate bool) {
	total := s.track.TotalDuration()

	s.mu.Lock()
	if s.trim.active || s.reorder.active {
		s.mu.Unlock()
		return
	}
	s.clearFitToggleLocked()
	fromPPS := s.displayVP.PixelsPerSecond
	fromScrollX := s.displayVP.ScrollX
	var anchorTimeSec float64
	if s.animActive {
		if factor <= 0 || math.IsNaN(factor) || math.IsInf(factor, 0) {
			factor = 1
		}
		curPPS := timeline.ClampPPS(fromPPS)
		anchorTimeSec = max((anchorX+fromScrollX)/curPPS, 0)
		newPPS := timeline.ClampPPS(s.targetVP.PixelsPerSecond * factor)
		s.targetVP.PixelsPerSecond = newPPS
		s.targetVP.ScrollX = anchorTimeSec*newPPS - anchorX
		s.targetVP.ClampScroll(total)
	} else {
		anchorTimeSec = s.targetVP.ZoomAt(anchorX, factor, total)
	}
	if !animate || now.IsZero() {
		s.displayVP = s.targetVP
		s.animActive = false
	} else {
		s.animActive = true
		s.animStart = now
		s.animDur = theme.Motion.Fast
		s.animFromPPS = fromPPS
		s.animToPPS = s.targetVP.PixelsPerSecond
		s.animFromScrollX = fromScrollX
		s.animToScrollX = s.targetVP.ScrollX
		s.animAnchored = true
		s.animAnchorX = anchorX
		s.animAnchorTimeSec = anchorTimeSec
	}
	s.mu.Unlock()
	s.notifyViewportChanged()
	s.invalidate()
}

// ZoomByCenter zooms the timeline around the horizontal center of the viewport.
func (s *TimelineState) ZoomByCenter(factor float64, now time.Time, animate bool) {
	s.mu.Lock()
	anchorX := s.targetVP.Width * 0.5
	s.mu.Unlock()
	s.ZoomAt(anchorX, factor, now, animate)
}

// ScrollBy pans the timeline viewport horizontally by deltaX DIPs.
func (s *TimelineState) ScrollBy(deltaX float64) {
	total := s.track.TotalDuration()
	s.mu.Lock()
	s.autoFollowPaused = true
	s.clearFitToggleLocked()
	s.targetVP.ScrollBy(deltaX, total)
	s.displayVP = s.targetVP
	s.animActive = false
	s.mu.Unlock()
	s.notifyViewportChanged()
	s.invalidate()
}

// SetScrollX sets the horizontal scroll offset directly (e.g. from scrollbar interaction).
func (s *TimelineState) SetScrollX(scrollX float64) {
	total := s.track.TotalDuration()
	s.mu.Lock()
	s.autoFollowPaused = true
	s.clearFitToggleLocked()
	s.targetVP.ScrollX = scrollX
	s.targetVP.ClampScroll(total)
	s.displayVP = s.targetVP
	s.animActive = false
	s.mu.Unlock()
	s.notifyViewportChanged()
	s.invalidate()
}

// FitToWindow scales the timeline so the entire sequence fits within the visible viewport width.
func (s *TimelineState) FitToWindow(now time.Time, animate bool) {
	total := s.track.TotalDuration()
	s.mu.Lock()
	if s.trim.active || s.reorder.active {
		s.mu.Unlock()
		return
	}
	s.autoFollowPaused = false
	s.clearFitToggleLocked()
	fromPPS := s.displayVP.PixelsPerSecond
	fromScrollX := s.displayVP.ScrollX
	s.targetVP.FitToWindow(total)
	s.applyViewportTransitionLocked(fromPPS, fromScrollX, theme.Motion.Standard, now, animate)
	s.mu.Unlock()
	s.notifyViewportChanged()
	s.invalidate()
}

// ToggleFitToWindow switches between fitting the full timeline in view and restoring
// the prior local zoom/scroll position captured before entering Fit mode.
func (s *TimelineState) ToggleFitToWindow(now time.Time, animate bool) {
	total := s.track.TotalDuration()
	s.mu.Lock()
	if s.trim.active || s.reorder.active {
		s.mu.Unlock()
		return
	}
	s.autoFollowPaused = false
	fromPPS := s.displayVP.PixelsPerSecond
	fromScrollX := s.displayVP.ScrollX

	switch {
	case total <= 0:
		s.clearFitToggleLocked()
		s.targetVP.FitToWindow(total)
	case s.fitToggleActive:
		s.targetVP.PixelsPerSecond = timeline.ClampPPS(s.fitPrevPPS)
		s.targetVP.ScrollX = s.fitPrevScrollX
		s.targetVP.ClampScroll(total)
		s.clearFitToggleLocked()
	default:
		fitVP := s.targetVP
		fitVP.FitToWindow(total)
		ppsDiffRatio := math.Abs(s.targetVP.PixelsPerSecond-fitVP.PixelsPerSecond) / max(fitVP.PixelsPerSecond, 1e-6)
		scrollDiff := math.Abs(s.targetVP.ScrollX - fitVP.ScrollX)
		if ppsDiffRatio > 0.02 || scrollDiff > 2.0 {
			s.fitPrevPPS = s.targetVP.PixelsPerSecond
			s.fitPrevScrollX = s.targetVP.ScrollX
			s.fitToggleActive = true
		} else {
			s.clearFitToggleLocked()
		}
		s.targetVP = fitVP
	}

	s.applyViewportTransitionLocked(fromPPS, fromScrollX, theme.Motion.Standard, now, animate)
	s.mu.Unlock()
	s.notifyViewportChanged()
	s.invalidate()
}

// FocusClip zooms and centers the viewport around clipID so narrow clips are easy to inspect and trim.
func (s *TimelineState) FocusClip(clipID string, now time.Time, animate bool) bool {
	clip, ok := s.track.ClipByID(clipID)
	if !ok {
		return false
	}
	total := s.track.TotalDuration()
	s.mu.Lock()
	if s.trim.active || s.reorder.active {
		s.mu.Unlock()
		return false
	}
	s.autoFollowPaused = false
	s.clearFitToggleLocked()
	fromPPS := s.displayVP.PixelsPerSecond
	fromScrollX := s.displayVP.ScrollX
	s.targetVP.FocusRange(clip.TimelineStart, clip.Duration(), total)
	s.applyViewportTransitionLocked(fromPPS, fromScrollX, theme.Motion.Standard, now, animate)
	s.mu.Unlock()
	s.notifyViewportChanged()
	s.invalidate()
	return true
}

// SetPlayhead clamps t to [0, TotalDuration()], updates the playhead, and invalidates the UI.
func (s *TimelineState) SetPlayhead(t time.Duration) time.Duration {
	clamped := s.track.SetPlayhead(t)
	s.notifyPlayheadChanged(clamped)
	s.invalidate()
	return clamped
}

// ScrubToX updates the playhead to the timeline timestamp corresponding to localX.
func (s *TimelineState) ScrubToX(localX float64) time.Duration {
	clamped := s.scrubToXQuiet(localX)
	s.invalidate()
	return clamped
}

func (s *TimelineState) scrubToXQuiet(localX float64) time.Duration {
	s.mu.Lock()
	s.autoFollowPaused = false
	vp := s.displayVP
	s.mu.Unlock()

	t := vp.XToTime(localX)
	return s.track.SetPlayhead(t)
}

func (s *TimelineState) setViewportWidth(w float64) {
	if w <= 0 {
		return
	}
	total := s.track.TotalDuration()
	s.mu.Lock()
	if math.Abs(s.targetVP.Width-w) > 0.5 || math.Abs(s.displayVP.Width-w) > 0.5 {
		s.targetVP.Width = w
		s.targetVP.ClampScroll(total)
		s.displayVP.Width = w
		s.displayVP.ClampScroll(total)
	}
	s.mu.Unlock()
}

func (s *TimelineState) stepAnimation(now time.Time, instant bool) bool {
	total := s.track.TotalDuration()

	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.animActive {
		return false
	}
	if instant || s.animDur <= 0 {
		s.displayVP = s.targetVP
		s.animActive = false
		return false
	}
	elapsed := now.Sub(s.animStart)
	if elapsed >= s.animDur {
		s.displayVP = s.targetVP
		s.animActive = false
		return false
	}
	u := float64(elapsed) / float64(s.animDur)
	if u < 0 {
		u = 0
	}
	inv := 1 - u
	eased := 1 - inv*inv*inv

	fromPPS := timeline.ClampPPS(s.animFromPPS)
	toPPS := timeline.ClampPPS(s.animToPPS)
	curPPS := timeline.ClampPPS(math.Exp(math.Log(fromPPS) + (math.Log(toPPS)-math.Log(fromPPS))*eased))
	s.displayVP.PixelsPerSecond = curPPS

	if s.animAnchored {
		s.displayVP.ScrollX = s.animAnchorTimeSec*curPPS - s.animAnchorX
	} else {
		s.displayVP.ScrollX = s.animFromScrollX + (s.animToScrollX-s.animFromScrollX)*eased
	}
	s.displayVP.ClampScroll(total)
	return true
}
