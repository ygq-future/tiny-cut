package ui

import (
	"math"
	"time"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/theme"
)

func (s *TimelineState) handleMediaDragOver(clips []timeline.Clip, vp timeline.Viewport, localX float64, hasPointer bool, now time.Time, animate bool) {
	s.mu.Lock()
	dragX := s.lastDragLocalX
	if hasPointer {
		dragX = localX
	}
	slot := timeline.ComputeInsertSlot(clips, vp, dragX)
	s.dragInsertActive = true
	s.dragInsertSlot = slot
	s.lastDragLocalX = dragX
	s.lastInsertLocalX = float32(slot.X)
	s.hasLastInsertX = true
	s.insertLineAnim.setTarget(1, now, theme.Motion.Fast, animate)
	s.makeWayAnim.setTarget(1, now, theme.Motion.Fast, animate)
	s.mu.Unlock()
}

func (s *TimelineState) handleMediaDrop(clips []timeline.Clip, vp timeline.Viewport, assetIDs []string, localX float64, hasPointer bool, now time.Time, animate bool) bool {
	s.mu.Lock()
	dropX := s.lastDragLocalX
	if hasPointer {
		dropX = localX
	}
	slot := timeline.ComputeInsertSlot(clips, vp, dropX)
	s.dragInsertActive = false
	s.dragInsertSlot = timeline.InsertSlot{}
	s.lastInsertLocalX = float32(slot.X)
	s.hasLastInsertX = true
	s.insertLineAnim.setTarget(0, now, theme.Motion.Fast, animate)
	s.makeWayAnim.setTarget(0, now, theme.Motion.Fast, animate)
	s.mu.Unlock()

	if len(assetIDs) > 0 && s.InsertAssetsAt(slot.Index, assetIDs) > 0 {
		if s.onTrackInteracted != nil {
			s.onTrackInteracted()
		}
		return true
	}
	return false
}

func (s *TimelineState) clearMediaDrag(now time.Time, animate bool) {
	s.mu.Lock()
	s.dragInsertActive = false
	s.dragInsertSlot = timeline.InsertSlot{}
	if !s.reorder.active {
		s.insertLineAnim.setTarget(0, now, theme.Motion.Fast, animate)
	}
	s.makeWayAnim.setTarget(0, now, theme.Motion.Fast, animate)
	s.mu.Unlock()
}

func (s *TimelineState) stepScrubAutoScroll(now time.Time) bool {
	total := s.track.TotalDuration()

	s.mu.Lock()
	if !s.scrubbing {
		s.scrubAutoScrolling = false
		s.lastScrubAutoScrollAt = time.Time{}
		s.mu.Unlock()
		return false
	}
	vp := s.displayVP
	contentW := vp.ContentWidth(total)
	maxScroll := vp.MaxScrollX(total)
	if vp.Width <= 0 || contentW <= vp.Width+1 || maxScroll <= 0.5 {
		s.scrubAutoScrolling = false
		s.lastScrubAutoScrollAt = time.Time{}
		s.mu.Unlock()
		return false
	}

	zone := min(timelineScrubAutoScrollZonePx, vp.Width*0.18)
	localX := s.scrubPointerX
	var dir, strength float64
	switch {
	case localX >= vp.Width-zone && vp.ScrollX < maxScroll-0.5:
		dir = 1.0
		strength = min(max((localX-(vp.Width-zone))/zone, 0.05), 2.0)
	case localX <= zone && vp.ScrollX > 0.5:
		dir = -1.0
		strength = min(max((zone-localX)/zone, 0.05), 2.0)
	default:
		s.scrubAutoScrolling = false
		s.lastScrubAutoScrollAt = time.Time{}
		s.mu.Unlock()
		return false
	}

	if !s.scrubAutoScrolling || s.lastScrubAutoScrollAt.IsZero() {
		s.scrubAutoScrolling = true
		s.lastScrubAutoScrollAt = now
		s.mu.Unlock()
		return true
	}
	dt := now.Sub(s.lastScrubAutoScrollAt)
	if dt <= 0 {
		s.mu.Unlock()
		return true
	}
	if dt > timelineScrubAutoScrollMaxDt {
		dt = timelineScrubAutoScrollMaxDt
	}
	s.lastScrubAutoScrollAt = now

	tNorm := min(strength, 1.0)
	speed := timelineScrubAutoScrollMinSpeed + (timelineScrubAutoScrollMaxSpeed-timelineScrubAutoScrollMinSpeed)*tNorm*tNorm
	if strength > 1.0 {
		speed += (strength - 1.0) * 450.0
	}
	newScroll := min(max(vp.ScrollX+dir*speed*dt.Seconds(), 0), maxScroll)
	if math.Abs(newScroll-vp.ScrollX) < 0.01 {
		s.scrubAutoScrolling = false
		s.mu.Unlock()
		return false
	}

	s.targetVP.ScrollX = newScroll
	s.displayVP.ScrollX = newScroll
	s.animActive = false
	s.autoFollowPaused = false
	s.clearFitToggleLocked()
	s.scrubViewportDirty = true
	evalVP := s.displayVP
	onMove := s.onScrubMove
	s.mu.Unlock()

	evalX := min(max(localX, 0), evalVP.Width)
	playhead := s.track.SetPlayhead(evalVP.XToTime(evalX))
	if onMove != nil {
		onMove(playhead, now)
	}
	return true
}

func computeScrollbarMetrics(vp timeline.Viewport, trackW float64, total time.Duration) (thumbW, maxThumbX, maxScroll, curThumbX float64, ok bool) {
	curContentW := vp.ContentWidth(total)
	if trackW <= 0 {
		trackW = vp.Width
	}
	if trackW <= 0 || curContentW <= trackW {
		return 0, 0, 0, 0, false
	}
	thumbW = max(trackW*(trackW/curContentW), timelineScrollbarMinPx)
	if thumbW > trackW {
		thumbW = trackW
	}
	maxThumbX = max(trackW-thumbW, 1)
	maxScroll = max(curContentW-trackW, 1)
	curThumbX = (vp.ScrollX / maxScroll) * maxThumbX
	return thumbW, maxThumbX, maxScroll, curThumbX, true
}

func (s *TimelineState) handleScrollbarPointerDown(localX, trackW float64, button int, total time.Duration) bool {
	if button != 0 {
		return false
	}
	thumbW, maxThumbX, maxScroll, curThumbX, ok := computeScrollbarMetrics(s.DisplayViewport(), trackW, total)
	if !ok {
		return false
	}
	var grabOff float32
	if localX >= curThumbX && localX <= curThumbX+thumbW {
		grabOff = float32(localX - curThumbX)
	} else {
		grabOff = float32(thumbW * 0.5)
		targetThumbX := min(max(localX-float64(grabOff), 0), maxThumbX)
		s.SetScrollX((targetThumbX / maxThumbX) * maxScroll)
	}
	s.mu.Lock()
	s.scrollbarDragging = true
	s.scrollbarGrabOffset = grabOff
	s.mu.Unlock()
	return true
}

func (s *TimelineState) handleScrollbarPointerMove(localX, trackW float64, total time.Duration) bool {
	s.mu.Lock()
	dragging := s.scrollbarDragging
	grabOff := float64(s.scrollbarGrabOffset)
	s.mu.Unlock()
	if !dragging {
		return false
	}
	_, maxThumbX, maxScroll, _, ok := computeScrollbarMetrics(s.DisplayViewport(), trackW, total)
	if !ok {
		return false
	}
	targetThumbX := min(max(localX-grabOff, 0), maxThumbX)
	s.SetScrollX((targetThumbX / maxThumbX) * maxScroll)
	return true
}

func (s *TimelineState) handleScrollbarPointerUp() bool {
	s.mu.Lock()
	dragging := s.scrollbarDragging
	s.scrollbarDragging = false
	s.mu.Unlock()
	return dragging
}

func (s *TimelineState) isScrollbarDragging() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scrollbarDragging
}

func (s *TimelineState) clearScrollbarDragging() {
	s.mu.Lock()
	s.scrollbarDragging = false
	s.mu.Unlock()
}
