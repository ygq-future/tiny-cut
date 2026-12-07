package ui

import (
	"math"
	"time"

	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/theme"
)

// AppendAsset appends a single ready asset from the media pool onto the end of the timeline.
func (s *TimelineState) AppendAsset(assetID string) bool {
	return s.InsertAssetsAt(s.track.ClipCount(), []string{assetID}) > 0
}

// InsertAssetsAt inserts one or more ready pool assets contiguously at index.
func (s *TimelineState) InsertAssetsAt(index int, assetIDs []string) int {
	if s.pool == nil || len(assetIDs) == 0 {
		return 0
	}
	inputs := make([]timeline.ClipInput, 0, len(assetIDs))
	for _, id := range assetIDs {
		if id == "" {
			continue
		}
		if a, ok := s.pool.AssetByID(id); ok && assetEligibleForTimeline(a) {
			inputs = append(inputs, timeline.ClipInput{AssetID: a.ID, Name: a.Name, SourceDuration: a.Probe.Duration})
		}
	}
	if len(inputs) == 0 {
		return 0
	}
	insertedCount := 0
	s.commitEdit(timelineEditOpts{now: time.Now(), animate: true, recordHistory: true, fitOnFirstInsert: true, resetAutoFollow: true}, func() (string, bool) {
		inserted := s.track.InsertAt(index, inputs...)
		if len(inserted) == 0 {
			return "", false
		}
		s.track.SelectClip(inserted[0].ID, false)
		for _, c := range inserted[1:] {
			s.track.SelectClip(c.ID, true)
		}
		insertedCount = len(inserted)
		return inserted[0].ID, true
	})
	return insertedCount
}

func (s *TimelineState) RemoveByAssetIDs(assetIDs []string) int {
	removed := 0
	s.commitEdit(timelineEditOpts{now: time.Now(), animate: true, recordHistory: true, clampScroll: true}, func() (string, bool) {
		removed = s.track.RemoveByAssetIDs(assetIDs)
		return "", removed > 0
	})
	return removed
}

func (s *TimelineState) RemoveByAssetIDsNoHistory(assetIDs []string, now time.Time, animate bool) int {
	removed := 0
	s.commitEdit(timelineEditOpts{now: now, animate: animate, clampScroll: true}, func() (string, bool) {
		removed = s.track.RemoveByAssetIDs(assetIDs)
		return "", removed > 0
	})
	return removed
}

func (s *TimelineState) RecordMediaRemoval(beforeTL, afterTL timeline.Snapshot, removedAssets []media.Asset, mediaSelBefore []string, mediaActiveBefore string) {
	s.history.Push(timelineHistoryEntry{
		Before: beforeTL, After: afterTL,
		RemovedAssets:       append([]media.Asset(nil), removedAssets...),
		MediaSelectedBefore: append([]string(nil), mediaSelBefore...),
		MediaActiveBefore:   mediaActiveBefore,
	})
}

func (s *TimelineState) TrimClipLeft(clipID string, newSourceIn time.Duration, now time.Time, animate bool) bool {
	return s.commitEdit(timelineEditOpts{now: now, animate: animate, recordHistory: true, clampScroll: true}, func() (string, bool) {
		_, ok := s.track.TrimLeft(clipID, newSourceIn)
		return "", ok
	})
}

func (s *TimelineState) TrimClipRight(clipID string, newSourceOut time.Duration, now time.Time, animate bool) bool {
	return s.commitEdit(timelineEditOpts{now: now, animate: animate, recordHistory: true, clampScroll: true}, func() (string, bool) {
		_, ok := s.track.TrimRight(clipID, newSourceOut)
		return "", ok
	})
}

func (s *TimelineState) SplitAtPlayhead(now time.Time, animate bool) bool {
	return s.splitAt(s.track.Playhead(), now, animate, false)
}

func (s *TimelineState) SplitAtTime(t time.Duration, now time.Time, animate bool) bool {
	return s.splitAt(t, now, animate, true)
}

func (s *TimelineState) splitAt(t time.Duration, now time.Time, animate, notifyPlayhead bool) bool {
	before := s.track.Snapshot()
	left, right, ok := s.track.SplitAt(t)
	if !ok {
		return false
	}
	s.history.Push(timelineHistoryEntry{Before: before, After: s.track.Snapshot()})
	s.mu.Lock()
	s.selectionAnchorID, s.contextMenu = right.ID, timelineContextMenuState{}
	if animate && !now.IsZero() {
		s.splitPulse = splitPulseAnim{active: true, cutTime: t, leftID: left.ID, rightID: right.ID, start: now, dur: theme.Motion.Smooth}
	}
	s.mu.Unlock()
	if notifyPlayhead {
		s.notifyPlayheadChanged(s.track.Playhead())
	}
	s.notifyClipsChanged()
	return true
}

func (s *TimelineState) DeleteSplitPoint(leftClipID, rightClipID string, now time.Time, animate bool) bool {
	sp, ok := s.track.SplitPointBetween(leftClipID, rightClipID)
	if !ok {
		return false
	}
	before := s.track.Snapshot()
	merged, ok := s.track.DeleteSplitPoint(leftClipID, rightClipID)
	if !ok {
		return false
	}
	s.history.Push(timelineHistoryEntry{Before: before, After: s.track.Snapshot()})
	s.mu.Lock()
	delete(s.clipAnims, leftClipID)
	delete(s.clipAnims, rightClipID)
	if s.selectionAnchorID == rightClipID {
		s.selectionAnchorID = merged.ID
	}
	s.hasHoverSplit, s.hoverSplit = false, timeline.SplitPoint{}
	s.splitHoverAnim.setTarget(0, now, theme.Motion.Fast, animate)
	s.pendingSplit, s.contextMenu = splitClickState{}, timelineContextMenuState{}
	if animate && !now.IsZero() {
		s.splitPulse = splitPulseAnim{active: true, cutTime: sp.Time, start: now, dur: theme.Motion.Smooth}
	}
	s.mu.Unlock()
	s.notifyClipsChanged()
	return true
}

func (s *TimelineState) DeleteSplitAtPlayhead(now time.Time, animate bool) bool {
	sp, ok := s.track.FindSplitPointAt(s.track.Playhead(), 0)
	return ok && s.DeleteSplitPoint(sp.LeftClipID, sp.RightClipID, now, animate)
}

func (s *TimelineState) RippleTrimLeftAtPlayhead(now time.Time, animate bool) bool {
	ok := s.commitEdit(timelineEditOpts{now: now, animate: animate, recordHistory: true, clampScroll: true, resetAutoFollow: true}, func() (string, bool) {
		_, trimmed := s.track.RippleTrimLeftAtPlayhead()
		return "", trimmed
	})
	if ok {
		s.EnsurePlayheadVisible(s.track.Playhead(), now, animate)
	}
	return ok
}

func (s *TimelineState) RippleTrimRightAtPlayhead(now time.Time, animate bool) bool {
	ok := s.commitEdit(timelineEditOpts{now: now, animate: animate, recordHistory: true, clampScroll: true, resetAutoFollow: true}, func() (string, bool) {
		_, trimmed := s.track.RippleTrimRightAtPlayhead()
		return "", trimmed
	})
	if ok {
		s.EnsurePlayheadVisible(s.track.Playhead(), now, animate)
	}
	return ok
}

func (s *TimelineState) DeleteSelected(now time.Time, animate bool) int {
	removed := 0
	s.commitEdit(timelineEditOpts{now: now, animate: animate, recordHistory: true, clampScroll: true}, func() (string, bool) {
		removed = s.track.DeleteSelected()
		return "", removed > 0
	})
	return removed
}

func (s *TimelineState) MoveClip(clipID string, destIndex int, now time.Time, animate bool) bool {
	return s.commitEdit(timelineEditOpts{now: now, animate: animate, recordHistory: true}, func() (string, bool) {
		return "", s.track.MoveClip(clipID, destIndex)
	})
}

func (s *TimelineState) Undo(now time.Time, animate bool) bool {
	s.mu.Lock()
	dragging := s.trim.active || s.reorder.active
	s.mu.Unlock()
	if dragging {
		return false
	}
	entry, ok := s.history.Undo()
	if !ok {
		return false
	}
	if len(entry.RemovedAssets) > 0 && s.onRestoreMedia != nil {
		s.onRestoreMedia(entry.RemovedAssets, entry.MediaSelectedBefore, entry.MediaActiveBefore)
	}
	s.restoreHistorySnapshot(entry.Before, now, animate)
	return true
}

func (s *TimelineState) Redo(now time.Time, animate bool) bool {
	s.mu.Lock()
	dragging := s.trim.active || s.reorder.active
	s.mu.Unlock()
	if dragging {
		return false
	}
	entry, ok := s.history.Redo()
	if !ok {
		return false
	}
	if len(entry.RemovedAssets) > 0 && s.onRemoveMedia != nil {
		ids := make([]string, len(entry.RemovedAssets))
		for i, a := range entry.RemovedAssets {
			ids[i] = a.ID
		}
		s.onRemoveMedia(ids)
	}
	s.restoreHistorySnapshot(entry.After, now, animate)
	return true
}

func (s *TimelineState) LoadProject(clips []timeline.Clip, playhead time.Duration, zoomPPS, scrollX float64) {
	s.mu.Lock()
	clear(s.clipAnims)
	s.exitingClips, s.splitPulse, s.trim, s.reorder = nil, splitPulseAnim{}, trimDragState{}, reorderDragState{}
	s.hoverClipID, s.hoverEdge, s.hoverSplit, s.hasHoverSplit = "", trimEdgeNone, timeline.SplitPoint{}, false
	s.lastHoverSplit, s.hasLastHoverSplit = timeline.SplitPoint{}, false
	s.pendingSplit, s.contextMenu, s.splitHoverAnim = splitClickState{}, timelineContextMenuState{}, floatAnim{}
	s.selectionAnchorID, s.autoFollowPaused, s.scrubbing = "", false, false
	s.lastInsertLocalX, s.hasLastInsertX = 0, false
	s.mu.Unlock()

	s.history.Clear()
	s.track.Restore(timeline.Snapshot{Clips: clips, Playhead: playhead})
	total, clampedPH := s.track.TotalDuration(), s.track.Playhead()

	s.mu.Lock()
	s.clearFitToggleLocked()
	if zoomPPS > 0 {
		s.targetVP.PixelsPerSecond, s.targetVP.ScrollX = timeline.ClampPPS(zoomPPS), max(scrollX, 0)
	} else {
		s.targetVP.PixelsPerSecond, s.targetVP.ScrollX = timeline.DefaultPixelsPerSecond, 0
		if clampedPH > 0 && s.targetVP.Width > 0 && s.targetVP.TimeToX(clampedPH) > s.targetVP.Width*0.85 {
			s.targetVP.ScrollX = max(clampedPH.Seconds()*s.targetVP.PixelsPerSecond-s.targetVP.Width*0.25, 0)
		}
	}
	s.targetVP.ClampScroll(total)
	s.displayVP, s.animActive = s.targetVP, false
	s.mu.Unlock()
	s.notifyClipsChanged()
}

func (s *TimelineState) Reset() { s.LoadProject(nil, 0, 0, 0) }

func (s *TimelineState) RenameAssetClips(assetID, newName string) {
	if s.track.RenameAssetClips(assetID, newName) > 0 {
		s.invalidate()
	}
}

func (s *TimelineState) SyncAssetDuration(assetID string, dur time.Duration) {
	if s.track.SyncAssetDuration(assetID, dur) {
		s.notifyClipsChanged()
	}
}

func (s *TimelineState) RemoveClipByID(clipID string, now time.Time, animate bool) bool {
	if clipID == "" {
		return false
	}
	return s.commitEdit(timelineEditOpts{now: now, animate: animate, recordHistory: true, clampScroll: true}, func() (string, bool) {
		return "", s.track.RemoveClips([]string{clipID}) > 0
	})
}

// --- Viewport navigation & smooth zoom/scroll animations ---

func (s *TimelineState) clearFitToggleLocked() {
	s.fitToggleActive, s.fitPrevPPS, s.fitPrevScrollX = false, 0, 0
}

func (s *TimelineState) applyViewportTransitionLocked(fromPPS, fromScrollX float64, dur time.Duration, now time.Time, animate bool) {
	if !animate || now.IsZero() {
		s.displayVP, s.animActive = s.targetVP, false
		return
	}
	s.animActive, s.animStart, s.animDur = true, now, dur
	s.animFromPPS, s.animToPPS = fromPPS, s.targetVP.PixelsPerSecond
	s.animFromScrollX, s.animToScrollX, s.animAnchored = fromScrollX, s.targetVP.ScrollX, false
}

func (s *TimelineState) syncViewportAfterInsertLocked(prevCount int, total time.Duration) bool {
	s.clearFitToggleLocked()
	if prevCount != 0 || total <= 0 {
		return false
	}
	s.targetVP.FitInitial(total)
	s.displayVP, s.animActive = s.targetVP, false
	return true
}

func (s *TimelineState) EnsurePlayheadVisible(playhead time.Duration, now time.Time, animate bool) {
	total := s.track.TotalDuration()
	s.mu.Lock()
	if s.autoFollowPaused || s.scrubbing || s.trim.active || s.reorder.active || s.targetVP.Width <= 0 || total <= 0 {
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
	desired := min(max(playhead.Seconds()*timeline.ClampPPS(s.targetVP.PixelsPerSecond)-s.targetVP.Width*0.15, 0), s.targetVP.MaxScrollX(total))
	if math.Abs(desired-s.targetVP.ScrollX) < 1 {
		s.mu.Unlock()
		return
	}
	fromScroll := s.displayVP.ScrollX
	s.targetVP.ScrollX = desired
	s.applyViewportTransitionLocked(s.targetVP.PixelsPerSecond, fromScroll, theme.Motion.Smooth, now, animate)
	s.mu.Unlock()
	s.invalidate()
}

func (s *TimelineState) ZoomAt(anchorX, factor float64, now time.Time, animate bool) {
	total := s.track.TotalDuration()
	s.mu.Lock()
	if s.trim.active || s.reorder.active {
		s.mu.Unlock()
		return
	}
	s.clearFitToggleLocked()
	fromPPS, fromScrollX := s.displayVP.PixelsPerSecond, s.displayVP.ScrollX
	var anchorTimeSec float64
	if s.animActive {
		if factor <= 0 || math.IsNaN(factor) || math.IsInf(factor, 0) {
			factor = 1
		}
		anchorTimeSec = max((anchorX+fromScrollX)/timeline.ClampPPS(fromPPS), 0)
		newPPS := timeline.ClampPPS(s.targetVP.PixelsPerSecond * factor)
		s.targetVP.PixelsPerSecond, s.targetVP.ScrollX = newPPS, anchorTimeSec*newPPS-anchorX
		s.targetVP.ClampScroll(total)
	} else {
		anchorTimeSec = s.targetVP.ZoomAt(anchorX, factor, total)
	}
	s.applyViewportTransitionLocked(fromPPS, fromScrollX, theme.Motion.Fast, now, animate)
	if s.animActive {
		s.animAnchored, s.animAnchorX, s.animAnchorTimeSec = true, anchorX, anchorTimeSec
	}
	s.mu.Unlock()
	s.notifyViewportChanged()
	s.invalidate()
}

func (s *TimelineState) ZoomByCenter(factor float64, now time.Time, animate bool) {
	s.mu.Lock()
	anchorX := s.targetVP.Width * 0.5
	s.mu.Unlock()
	s.ZoomAt(anchorX, factor, now, animate)
}

func (s *TimelineState) ScrollBy(deltaX float64) {
	total := s.track.TotalDuration()
	s.mu.Lock()
	s.autoFollowPaused = true
	s.clearFitToggleLocked()
	s.targetVP.ScrollBy(deltaX, total)
	s.displayVP, s.animActive = s.targetVP, false
	s.mu.Unlock()
	s.notifyViewportChanged()
	s.invalidate()
}

func (s *TimelineState) SetScrollX(scrollX float64) {
	total := s.track.TotalDuration()
	s.mu.Lock()
	s.autoFollowPaused = true
	s.clearFitToggleLocked()
	s.targetVP.ScrollX = scrollX
	s.targetVP.ClampScroll(total)
	s.displayVP, s.animActive = s.targetVP, false
	s.mu.Unlock()
	s.notifyViewportChanged()
	s.invalidate()
}

func (s *TimelineState) FitToWindow(now time.Time, animate bool) {
	total := s.track.TotalDuration()
	s.mu.Lock()
	if s.trim.active || s.reorder.active {
		s.mu.Unlock()
		return
	}
	s.autoFollowPaused = false
	s.clearFitToggleLocked()
	fromPPS, fromScrollX := s.displayVP.PixelsPerSecond, s.displayVP.ScrollX
	s.targetVP.FitToWindow(total)
	s.applyViewportTransitionLocked(fromPPS, fromScrollX, theme.Motion.Standard, now, animate)
	s.mu.Unlock()
	s.notifyViewportChanged()
	s.invalidate()
}

func (s *TimelineState) ToggleFitToWindow(now time.Time, animate bool) {
	total := s.track.TotalDuration()
	s.mu.Lock()
	if s.trim.active || s.reorder.active {
		s.mu.Unlock()
		return
	}
	s.autoFollowPaused = false
	fromPPS, fromScrollX := s.displayVP.PixelsPerSecond, s.displayVP.ScrollX
	switch {
	case total <= 0:
		s.clearFitToggleLocked()
		s.targetVP.FitToWindow(total)
	case s.fitToggleActive:
		s.targetVP.PixelsPerSecond, s.targetVP.ScrollX = timeline.ClampPPS(s.fitPrevPPS), s.fitPrevScrollX
		s.targetVP.ClampScroll(total)
		s.clearFitToggleLocked()
	default:
		fitVP := s.targetVP
		fitVP.FitToWindow(total)
		if math.Abs(s.targetVP.PixelsPerSecond-fitVP.PixelsPerSecond)/max(fitVP.PixelsPerSecond, 1e-6) > 0.02 || math.Abs(s.targetVP.ScrollX-fitVP.ScrollX) > 2.0 {
			s.fitPrevPPS, s.fitPrevScrollX, s.fitToggleActive = s.targetVP.PixelsPerSecond, s.targetVP.ScrollX, true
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
	fromPPS, fromScrollX := s.displayVP.PixelsPerSecond, s.displayVP.ScrollX
	s.targetVP.FocusRange(clip.TimelineStart, clip.Duration(), total)
	s.applyViewportTransitionLocked(fromPPS, fromScrollX, theme.Motion.Standard, now, animate)
	s.mu.Unlock()
	s.notifyViewportChanged()
	s.invalidate()
	return true
}

func (s *TimelineState) SetPlayhead(t time.Duration) time.Duration {
	clamped := s.track.SetPlayhead(t)
	s.notifyPlayheadChanged(clamped)
	s.invalidate()
	return clamped
}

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
	return s.track.SetPlayhead(vp.XToTime(localX))
}

func (s *TimelineState) setViewportWidth(w float64) {
	if w <= 0 {
		return
	}
	total := s.track.TotalDuration()
	s.mu.Lock()
	if math.Abs(s.targetVP.Width-w) > 0.5 || math.Abs(s.displayVP.Width-w) > 0.5 {
		s.targetVP.Width, s.displayVP.Width = w, w
		s.targetVP.ClampScroll(total)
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
	if instant || s.animDur <= 0 || now.Sub(s.animStart) >= s.animDur {
		s.displayVP, s.animActive = s.targetVP, false
		return false
	}
	eased := easeOutCubic(float64(now.Sub(s.animStart)) / float64(s.animDur))
	fromPPS, toPPS := timeline.ClampPPS(s.animFromPPS), timeline.ClampPPS(s.animToPPS)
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
