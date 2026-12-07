package ui

import (
	"time"
	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/theme"
)

// AppendAsset appends a single ready asset from the media pool onto the end of the timeline.
func (s *TimelineState) AppendAsset(assetID string) bool {
	if s.pool == nil || assetID == "" {
		return false
	}
	a, ok := s.pool.AssetByID(assetID)
	if !ok || !assetEligibleForTimeline(a) {
		return false
	}
	return s.commitEdit(timelineEditOpts{
		now:              time.Now(),
		animate:          true,
		recordHistory:    true,
		fitOnFirstInsert: true,
		resetAutoFollow:  true,
	}, func() (string, bool) {
		inserted := s.track.Append(timeline.ClipInput{
			AssetID:        a.ID,
			Name:           a.Name,
			SourceDuration: a.Probe.Duration,
		})
		if len(inserted) == 0 {
			return "", false
		}
		s.track.SelectClip(inserted[0].ID, false)
		return inserted[0].ID, true
	})
}

// InsertAssetsAt inserts one or more ready pool assets contiguously at index.
func (s *TimelineState) InsertAssetsAt(index int, assetIDs []string) int {
	if s.pool == nil || len(assetIDs) == 0 {
		return 0
	}
	inputs := make([]timeline.ClipInput, 0, len(assetIDs))
	for _, id := range assetIDs {
		a, ok := s.pool.AssetByID(id)
		if !ok || !assetEligibleForTimeline(a) {
			continue
		}
		inputs = append(inputs, timeline.ClipInput{
			AssetID:        a.ID,
			Name:           a.Name,
			SourceDuration: a.Probe.Duration,
		})
	}
	if len(inputs) == 0 {
		return 0
	}
	insertedCount := 0
	s.commitEdit(timelineEditOpts{
		now:              time.Now(),
		animate:          true,
		recordHistory:    true,
		fitOnFirstInsert: true,
		resetAutoFollow:  true,
	}, func() (string, bool) {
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

// RemoveByAssetIDs removes every timeline clip referencing any ID in assetIDs.
func (s *TimelineState) RemoveByAssetIDs(assetIDs []string) int {
	removed := 0
	s.commitEdit(timelineEditOpts{
		now:           time.Now(),
		animate:       true,
		recordHistory: true,
		clampScroll:   true,
	}, func() (string, bool) {
		removed = s.track.RemoveByAssetIDs(assetIDs)
		return "", removed > 0
	})
	return removed
}

// RemoveByAssetIDsNoHistory removes clips referencing assetIDs with smooth reflow without pushing undo history.
func (s *TimelineState) RemoveByAssetIDsNoHistory(assetIDs []string, now time.Time, animate bool) int {
	removed := 0
	s.commitEdit(timelineEditOpts{
		now:           now,
		animate:       animate,
		recordHistory: false,
		clampScroll:   true,
	}, func() (string, bool) {
		removed = s.track.RemoveByAssetIDs(assetIDs)
		return "", removed > 0
	})
	return removed
}

// RecordMediaRemoval pushes a single atomic undo entry combining media pool asset removal and timeline removal.
func (s *TimelineState) RecordMediaRemoval(
	beforeTL, afterTL timeline.Snapshot,
	removedAssets []media.Asset,
	mediaSelBefore []string,
	mediaActiveBefore string,
) {
	s.history.Push(timelineHistoryEntry{
		Before:              beforeTL,
		After:               afterTL,
		RemovedAssets:       append([]media.Asset(nil), removedAssets...),
		MediaSelectedBefore: append([]string(nil), mediaSelBefore...),
		MediaActiveBefore:   mediaActiveBefore,
	})
}

// TrimClipLeft updates a clip's SourceIn and records an undo entry.
func (s *TimelineState) TrimClipLeft(clipID string, newSourceIn time.Duration, now time.Time, animate bool) bool {
	return s.commitEdit(timelineEditOpts{
		now:           now,
		animate:       animate,
		recordHistory: true,
		clampScroll:   true,
	}, func() (string, bool) {
		_, ok := s.track.TrimLeft(clipID, newSourceIn)
		return "", ok
	})
}

// TrimClipRight updates a clip's SourceOut and records an undo entry.
func (s *TimelineState) TrimClipRight(clipID string, newSourceOut time.Duration, now time.Time, animate bool) bool {
	return s.commitEdit(timelineEditOpts{
		now:           now,
		animate:       animate,
		recordHistory: true,
		clampScroll:   true,
	}, func() (string, bool) {
		_, ok := s.track.TrimRight(clipID, newSourceOut)
		return "", ok
	})
}

// SplitAtPlayhead splits the clip under the playhead and triggers a subtle split seam pulse.
func (s *TimelineState) SplitAtPlayhead(now time.Time, animate bool) bool {
	return s.splitAt(s.track.Playhead(), now, animate, false)
}

// SplitAtTime splits the clip spanning timeline timestamp t and moves the playhead to t.
func (s *TimelineState) SplitAtTime(t time.Duration, now time.Time, animate bool) bool {
	return s.splitAt(t, now, animate, true)
}

func (s *TimelineState) splitAt(t time.Duration, now time.Time, animate, notifyPlayhead bool) bool {
	before := s.track.Snapshot()
	left, right, ok := s.track.SplitAt(t)
	if !ok {
		return false
	}
	after := s.track.Snapshot()
	s.history.Push(timelineHistoryEntry{Before: before, After: after})

	s.mu.Lock()
	s.selectionAnchorID = right.ID
	s.contextMenu = timelineContextMenuState{}
	if animate && !now.IsZero() {
		s.splitPulse = splitPulseAnim{
			active:  true,
			cutTime: t,
			leftID:  left.ID,
			rightID: right.ID,
			start:   now,
			dur:     theme.Motion.Smooth,
		}
	}
	s.mu.Unlock()

	if notifyPlayhead {
		s.notifyPlayheadChanged(s.track.Playhead())
	}
	s.notifyClipsChanged()
	return true
}

// DeleteSplitPoint removes the contiguous split boundary between leftClipID and rightClipID,
// merging both adjacent clips into one clip and recording an undo entry.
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
	after := s.track.Snapshot()
	s.history.Push(timelineHistoryEntry{Before: before, After: after})

	s.mu.Lock()
	delete(s.clipAnims, leftClipID)
	delete(s.clipAnims, rightClipID)
	if s.selectionAnchorID == rightClipID {
		s.selectionAnchorID = merged.ID
	}
	s.hasHoverSplit = false
	s.hoverSplit = timeline.SplitPoint{}
	s.splitHoverAnim.setTarget(0, now, theme.Motion.Fast, animate)
	s.pendingSplit = splitClickState{}
	s.contextMenu = timelineContextMenuState{}
	if animate && !now.IsZero() {
		s.splitPulse = splitPulseAnim{
			active:  true,
			cutTime: sp.Time,
			start:   now,
			dur:     theme.Motion.Smooth,
		}
	}
	s.mu.Unlock()

	s.notifyClipsChanged()
	return true
}

// DeleteSplitAtPlayhead removes the contiguous split boundary under the current playhead.
func (s *TimelineState) DeleteSplitAtPlayhead(now time.Time, animate bool) bool {
	sp, ok := s.track.FindSplitPointAt(s.track.Playhead(), 0)
	if !ok {
		return false
	}
	return s.DeleteSplitPoint(sp.LeftClipID, sp.RightClipID, now, animate)
}

// RippleTrimLeftAtPlayhead trims the start of the clip at playhead up to playhead.
func (s *TimelineState) RippleTrimLeftAtPlayhead(now time.Time, animate bool) bool {
	ok := s.commitEdit(timelineEditOpts{
		now:             now,
		animate:         animate,
		recordHistory:   true,
		clampScroll:     true,
		resetAutoFollow: true,
	}, func() (string, bool) {
		_, trimmed := s.track.RippleTrimLeftAtPlayhead()
		return "", trimmed
	})
	if ok {
		s.EnsurePlayheadVisible(s.track.Playhead(), now, animate)
	}
	return ok
}

// RippleTrimRightAtPlayhead trims the end of the clip at playhead down to playhead.
func (s *TimelineState) RippleTrimRightAtPlayhead(now time.Time, animate bool) bool {
	ok := s.commitEdit(timelineEditOpts{
		now:             now,
		animate:         animate,
		recordHistory:   true,
		clampScroll:     true,
		resetAutoFollow: true,
	}, func() (string, bool) {
		_, trimmed := s.track.RippleTrimRightAtPlayhead()
		return "", trimmed
	})
	if ok {
		s.EnsurePlayheadVisible(s.track.Playhead(), now, animate)
	}
	return ok
}

// DeleteSelected removes all currently selected clips with smooth reflow and records an undo entry.
func (s *TimelineState) DeleteSelected(now time.Time, animate bool) int {
	removed := 0
	s.commitEdit(timelineEditOpts{
		now:           now,
		animate:       animate,
		recordHistory: true,
		clampScroll:   true,
	}, func() (string, bool) {
		removed = s.track.DeleteSelected()
		return "", removed > 0
	})
	return removed
}

// MoveClip reorders clipID to destIndex with smooth reflow and records an undo entry.
func (s *TimelineState) MoveClip(clipID string, destIndex int, now time.Time, animate bool) bool {
	return s.commitEdit(timelineEditOpts{
		now:           now,
		animate:       animate,
		recordHistory: true,
	}, func() (string, bool) {
		return "", s.track.MoveClip(clipID, destIndex)
	})
}

// Undo reverts the most recent timeline or combined media-removal action.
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

// Redo re-applies the most recently undone timeline or combined media-removal action.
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

// LoadProject replaces the timeline sequence, playhead, and viewport zoom/scroll from a loaded
// or recovered project, clearing undo/redo history and active visual transitions.
func (s *TimelineState) LoadProject(clips []timeline.Clip, playhead time.Duration, zoomPPS, scrollX float64) {
	s.mu.Lock()
	clear(s.clipAnims)
	s.exitingClips = nil
	s.splitPulse = splitPulseAnim{}
	s.trim = trimDragState{}
	s.reorder = reorderDragState{}
	s.hoverClipID = ""
	s.hoverEdge = trimEdgeNone
	s.hoverSplit = timeline.SplitPoint{}
	s.hasHoverSplit = false
	s.lastHoverSplit = timeline.SplitPoint{}
	s.hasLastHoverSplit = false
	s.pendingSplit = splitClickState{}
	s.contextMenu = timelineContextMenuState{}
	s.splitHoverAnim = floatAnim{}
	s.selectionAnchorID = ""
	s.autoFollowPaused = false
	s.scrubbing = false
	s.lastInsertLocalX = 0
	s.hasLastInsertX = false
	s.mu.Unlock()

	s.history.Clear()
	s.track.Restore(timeline.Snapshot{
		Clips:    clips,
		Playhead: playhead,
	})
	total := s.track.TotalDuration()
	clampedPlayhead := s.track.Playhead()

	s.mu.Lock()
	s.clearFitToggleLocked()
	if zoomPPS > 0 {
		s.targetVP.PixelsPerSecond = timeline.ClampPPS(zoomPPS)
		s.targetVP.ScrollX = max(scrollX, 0)
	} else {
		s.targetVP.PixelsPerSecond = timeline.DefaultPixelsPerSecond
		s.targetVP.ScrollX = 0
		if clampedPlayhead > 0 && s.targetVP.Width > 0 && s.targetVP.TimeToX(clampedPlayhead) > s.targetVP.Width*0.85 {
			s.targetVP.ScrollX = max(clampedPlayhead.Seconds()*s.targetVP.PixelsPerSecond-s.targetVP.Width*0.25, 0)
		}
	}
	s.targetVP.ClampScroll(total)
	s.displayVP = s.targetVP
	s.animActive = false
	s.mu.Unlock()

	s.notifyClipsChanged()
}

// Reset clears the timeline, playhead, selection, and undo/redo history.
func (s *TimelineState) Reset() {
	s.LoadProject(nil, 0, 0, 0)
}

// RenameAssetClips updates clip labels referencing assetID (e.g. after relocating a missing file).
func (s *TimelineState) RenameAssetClips(assetID, newName string) {
	if s.track.RenameAssetClips(assetID, newName) > 0 {
		s.invalidate()
	}
}

// SyncAssetDuration reconciles clip durations after background probing completes without pushing undo history.
func (s *TimelineState) SyncAssetDuration(assetID string, dur time.Duration) {
	if s.track.SyncAssetDuration(assetID, dur) {
		s.notifyClipsChanged()
	}
}

// RemoveClipByID removes a single clip by ID with smooth reflow and records an undo entry.
func (s *TimelineState) RemoveClipByID(clipID string, now time.Time, animate bool) bool {
	if clipID == "" {
		return false
	}
	return s.commitEdit(timelineEditOpts{
		now:           now,
		animate:       animate,
		recordHistory: true,
		clampScroll:   true,
	}, func() (string, bool) {
		return "", s.track.RemoveClips([]string{clipID}) > 0
	})
}
