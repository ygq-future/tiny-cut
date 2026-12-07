package ui

import (
	"math"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/theme"
)

func (s *TimelineState) cancelActiveGesture(now time.Time, animate bool) bool {
	s.mu.Lock()
	trimActive, reorderActive, splitPending, menuOpen := s.trim.active, s.reorder.active || s.reorder.pending, s.pendingSplit.pending, s.contextMenu.open
	s.mu.Unlock()
	if trimActive {
		prevClips := s.track.Clips()
		s.mu.Lock()
		snap, prevPos := s.trim.beforeSnap, s.captureClipVisualPositionsLocked(prevClips, now)
		s.trim = trimDragState{}
		s.trimHUDAnim.setTarget(0, now, theme.Motion.Fast, animate)
		s.mu.Unlock()
		s.track.Restore(snap)
		newClips := s.track.Clips()
		s.mu.Lock()
		s.scheduleClipReflowLocked(prevClips, prevPos, newClips, now, animate)
		s.mu.Unlock()
		if s.onTrimPreviewEnd != nil {
			s.onTrimPreviewEnd(now)
		}
		s.notifyClipsChanged()
		return true
	}
	if reorderActive {
		curClips := s.track.Clips()
		s.mu.Lock()
		if s.reorder.active {
			s.lastInsertLocalX, s.hasLastInsertX = reorderInsertLocalX(curClips, s.reorder.origIndex, s.reorder.targetSlot, s.displayVP), true
		}
		s.reorder = reorderDragState{}
		s.insertLineAnim.setTarget(0, now, theme.Motion.Fast, animate)
		s.reorderLiftAnim.setTarget(0, now, theme.Motion.Fast, animate)
		s.scheduleClipReflowLocked(curClips, s.captureClipVisualPositionsLocked(curClips, now), curClips, now, animate)
		s.mu.Unlock()
		s.invalidate()
		return true
	}
	if splitPending || menuOpen {
		s.mu.Lock()
		s.pendingSplit, s.contextMenu = splitClickState{}, timelineContextMenuState{}
		s.mu.Unlock()
		s.invalidate()
		return true
	}
	return false
}

func (s *TimelineState) handleCanvasScroll(localX float64, dx, dy float32, mods mygoui.Modifiers, evTime time.Time, animate bool) bool {
	s.mu.Lock()
	if s.trim.active || s.reorder.active {
		s.mu.Unlock()
		return false
	}
	heldMods := s.lastHeldMods
	s.lastHeldMods = mods
	s.mu.Unlock()
	if mods&mygoui.Ctrl != 0 || heldMods&mygoui.Ctrl != 0 {
		delta := dy
		if delta == 0 {
			delta = dx
		}
		if delta != 0 {
			s.ZoomAt(localX, min(max(math.Pow(timelineWheelZoomBase, -float64(delta)/40.0), 0.5), 2.0), evTime, animate)
		}
		return true
	}
	delta := dx
	if delta == 0 {
		delta = dy
	}
	if delta != 0 {
		s.ScrollBy(float64(delta))
	}
	return true
}

func (s *TimelineState) handleCanvasZoom(localX, scale float64, evTime time.Time) bool {
	s.mu.Lock()
	dragging := s.trim.active || s.reorder.active
	s.mu.Unlock()
	if dragging {
		return false
	}
	if scale > 0 && scale != 1 {
		s.ZoomAt(localX, scale, evTime, false)
	}
	return true
}

func (s *TimelineState) handleCanvasPointerDown(localX, localY float64, button, clicks int, mods mygoui.Modifiers, now time.Time, animate bool) bool {
	if button == 1 {
		if s.onTrackInteracted != nil {
			s.onTrackInteracted()
		}
		return true
	}
	if button != 0 {
		return false
	}
	if s.onTrackInteracted != nil {
		s.onTrackInteracted()
	}
	curClips := s.track.Clips()
	s.mu.Lock()
	if s.animActive {
		s.displayVP, s.animActive = s.targetVP, false
	}
	curVP := s.displayVP
	s.mu.Unlock()
	laneTop, clipH := s.laneGeometry(curVP.Width)
	idx, hitClip, edge, hit := hitTestClip(curClips, curVP, localX, localY, laneTop, clipH)

	if mods&(mygoui.Shift|mygoui.Ctrl) == 0 {
		if sp, hitSplit := hitTestSplitHandle(s.track.SplitPoints(), curVP, localX, localY, laneTop, clipH); hitSplit {
			s.mu.Lock()
			s.lastHeldMods, s.contextMenu = mods, timelineContextMenuState{}
			s.pendingSplit = splitClickState{pending: true, split: sp}
			s.hoverSplit, s.hasHoverSplit, s.lastHoverSplit, s.hasLastHoverSplit = sp, true, sp, true
			s.hoverClipID, s.hoverEdge = "", trimEdgeNone
			s.trimHoverAnim.setTarget(0, now, theme.Motion.Fast, animate)
			s.splitHoverAnim.setTarget(1, now, theme.Motion.Fast, animate)
			s.mu.Unlock()
			s.invalidate()
			return true
		}
	}

	s.mu.Lock()
	s.contextMenu = timelineContextMenuState{}
	s.mu.Unlock()
	if hit && clicks >= 2 && mods&(mygoui.Shift|mygoui.Ctrl) == 0 && edge == trimEdgeNone {
		s.track.SelectClip(hitClip.ID, false)
		s.mu.Lock()
		s.lastHeldMods, s.selectionAnchorID, s.reorder = mods, hitClip.ID, reorderDragState{}
		s.mu.Unlock()
		s.FocusClip(hitClip.ID, now, animate)
		return true
	}
	if hit && mods&(mygoui.Shift|mygoui.Ctrl) != 0 {
		if mods&mygoui.Shift != 0 {
			s.mu.Lock()
			anchorID := s.selectionAnchorID
			s.mu.Unlock()
			if _, ok := s.track.ClipByID(anchorID); anchorID == "" || !ok {
				if sel := s.track.SelectedClipIDs(); len(sel) > 0 {
					anchorID = sel[0]
				} else {
					anchorID = hitClip.ID
				}
			}
			s.track.SelectRange(anchorID, hitClip.ID, mods&mygoui.Ctrl != 0)
			s.mu.Lock()
			s.lastHeldMods, s.selectionAnchorID = mods, anchorID
			s.mu.Unlock()
			s.invalidate()
			return true
		}
		s.track.SelectClip(hitClip.ID, true)
		s.mu.Lock()
		s.lastHeldMods, s.selectionAnchorID = mods, hitClip.ID
		s.mu.Unlock()
		s.invalidate()
		return true
	}
	if hit && edge != trimEdgeNone {
		s.track.SelectClip(hitClip.ID, false)
		beforeSnap := s.track.Snapshot()
		cutSource, anchorX := hitClip.SourceIn, curVP.TimeToX(hitClip.TimelineStart)
		if edge == trimEdgeRight {
			cutSource, anchorX = hitClip.SourceOut, curVP.TimeToX(hitClip.TimelineEnd)
		}
		s.mu.Lock()
		clear(s.clipAnims)
		s.lastHeldMods, s.selectionAnchorID = mods, hitClip.ID
		s.trim = trimDragState{
			active: true, clipID: hitClip.ID, edge: edge, origDur: hitClip.Duration(), sourceDur: hitClip.SourceDuration,
			pps: timeline.ClampPPS(curVP.PixelsPerSecond), anchorX: localX, origIn: hitClip.SourceIn, origOut: hitClip.SourceOut,
			beforeSnap: beforeSnap, lastSource: cutSource, hudAnchorX: anchorX,
		}
		s.trimHUDAnim.setTarget(1, now, theme.Motion.Fast, animate)
		s.mu.Unlock()
		if s.onTrimPreviewStart != nil {
			s.onTrimPreviewStart(hitClip.AssetID, cutSource, now)
		}
		s.invalidate()
		return true
	}
	if hit {
		s.track.SelectClip(hitClip.ID, false)
		clipX0 := curVP.TimeToX(hitClip.TimelineStart)
		s.mu.Lock()
		s.lastHeldMods, s.selectionAnchorID = mods, hitClip.ID
		s.reorder = reorderDragState{
			pending: true, clipID: hitClip.ID, pressX: localX, grabOffsetX: localX - clipX0,
			origIndex: idx, targetSlot: idx, cursorX: localX,
		}
		s.mu.Unlock()
		s.invalidate()
		return true
	}
	if localY >= float64(laneTop) && mods&(mygoui.Ctrl|mygoui.Shift) == 0 {
		s.track.ClearSelection()
		s.mu.Lock()
		s.selectionAnchorID = ""
		s.mu.Unlock()
	}
	s.mu.Lock()
	s.lastHeldMods, s.scrubbing, s.scrubPointerX = mods, true, localX
	s.scrubAutoScrolling, s.lastScrubAutoScrollAt, s.scrubViewportDirty = false, time.Time{}, false
	s.mu.Unlock()
	if s.onScrubStart != nil {
		s.onScrubStart(s.scrubToXQuiet(localX), now)
	} else {
		s.ScrubToX(localX)
	}
	return true
}

func (s *TimelineState) handleCanvasPointerMove(localX, localY float64, mods mygoui.Modifiers, now time.Time, animate bool) bool {
	s.mu.Lock()
	s.lastHeldMods = mods
	trimState, ro, scrub, splitPending, curVP := s.trim, s.reorder, s.scrubbing, s.pendingSplit.pending, s.displayVP
	s.mu.Unlock()

	if splitPending {
		return true
	}
	if trimState.active {
		pps := trimState.pps
		if pps <= 0 {
			pps = timeline.ClampPPS(curVP.PixelsPerSecond)
		}
		deltaDur := time.Duration(((localX - trimState.anchorX) / pps) * float64(time.Second))
		minDur := minInteractiveTrimDuration(pps, trimState.sourceDur, trimState.origDur)
		var updated timeline.Clip
		var ok bool
		var cutSrc, delta time.Duration
		var hudX float64
		if trimState.edge == trimEdgeLeft {
			target := min(max(trimState.origIn+deltaDur, 0), max(trimState.origOut-minDur, 0))
			if updated, ok = s.track.TrimLeft(trimState.clipID, target); ok {
				cutSrc, delta, hudX = updated.SourceIn, updated.SourceIn-trimState.origIn, updated.TimelineStart.Seconds()*pps-curVP.ScrollX
			}
		} else {
			target := max(min(trimState.origOut+deltaDur, trimState.sourceDur), min(trimState.origIn+minDur, trimState.sourceDur))
			if updated, ok = s.track.TrimRight(trimState.clipID, target); ok {
				cutSrc, delta, hudX = updated.SourceOut, updated.SourceOut-trimState.origOut, updated.TimelineEnd.Seconds()*pps-curVP.ScrollX
			}
		}
		if ok {
			s.mu.Lock()
			s.trim.lastSource, s.trim.lastDelta, s.trim.hudAnchorX = cutSrc, delta, hudX
			s.mu.Unlock()
			if s.onTrimPreviewMove != nil {
				s.onTrimPreviewMove(updated.AssetID, cutSrc, now)
			}
			s.invalidate()
		}
		return true
	}
	if ro.pending || ro.active {
		if !ro.active && math.Abs(localX-ro.pressX) >= timelineReorderDragThreshold {
			s.mu.Lock()
			s.reorder.active = true
			s.reorderLiftAnim.setTarget(1, now, theme.Motion.Fast, animate)
			s.insertLineAnim.setTarget(1, now, theme.Motion.Fast, animate)
			s.mu.Unlock()
			ro.active = true
		}
		if ro.active {
			curClips := s.track.Clips()
			draggedW := 0.0
			if ro.origIndex >= 0 && ro.origIndex < len(curClips) {
				draggedW = curClips[ro.origIndex].Duration().Seconds() * timeline.ClampPPS(curVP.PixelsPerSecond)
			}
			newSlot := computeReorderSlot(curClips, ro.origIndex, curVP, localX-ro.grabOffsetX+draggedW*0.5)
			insertLocalX := reorderInsertLocalX(curClips, ro.origIndex, newSlot, curVP)
			s.mu.Lock()
			s.reorder.cursorX = localX
			slotChanged := newSlot != s.reorder.targetSlot
			s.reorder.targetSlot, s.lastInsertLocalX, s.hasLastInsertX = newSlot, insertLocalX, true
			if slotChanged {
				s.scheduleReorderMakeWayLocked(curClips, s.reorder.clipID, newSlot, now, animate)
			}
			s.mu.Unlock()
			s.invalidate()
		}
		return true
	}
	if scrub {
		s.mu.Lock()
		s.scrubPointerX = localX
		s.mu.Unlock()
		if s.onScrubMove != nil {
			s.onScrubMove(s.scrubToXQuiet(localX), now)
		} else {
			s.ScrubToX(localX)
		}
		return true
	}
	laneTop, clipH := s.laneGeometry(curVP.Width)
	if sp, hitSplit := hitTestSplitHandle(s.track.SplitPoints(), curVP, localX, localY, laneTop, clipH); hitSplit {
		s.mu.Lock()
		changed := !s.hasHoverSplit || s.hoverSplit != sp || s.hoverClipID != "" || s.hoverEdge != trimEdgeNone
		s.hoverSplit, s.hasHoverSplit, s.lastHoverSplit, s.hasLastHoverSplit = sp, true, sp, true
		s.hoverClipID, s.hoverEdge = "", trimEdgeNone
		s.trimHoverAnim.setTarget(0, now, theme.Motion.Fast, animate)
		s.splitHoverAnim.setTarget(1, now, theme.Motion.Fast, animate)
		s.mu.Unlock()
		if changed {
			s.invalidate()
		}
		return false
	}
	_, hitClip, edge, hit := hitTestClip(s.track.Clips(), curVP, localX, localY, laneTop, clipH)
	newHoverID, newHoverEdge := "", trimEdgeNone
	if hit {
		newHoverID, newHoverEdge = hitClip.ID, edge
	}
	s.mu.Lock()
	changed := s.hasHoverSplit || newHoverID != s.hoverClipID || newHoverEdge != s.hoverEdge
	s.hasHoverSplit, s.hoverSplit = false, timeline.SplitPoint{}
	s.splitHoverAnim.setTarget(0, now, theme.Motion.Fast, animate)
	s.hoverClipID, s.hoverEdge = newHoverID, newHoverEdge
	targetHover := float32(0)
	if newHoverEdge != trimEdgeNone {
		targetHover = 1
	}
	s.trimHoverAnim.setTarget(targetHover, now, theme.Motion.Fast, animate)
	s.mu.Unlock()
	if changed {
		s.invalidate()
	}
	return false
}

func (s *TimelineState) handleCanvasPointerUp(localX, localY float64, button int, canceled bool, now time.Time, animate bool) bool {
	if button == 1 {
		if canceled {
			return true
		}
		curClips, splits := s.track.Clips(), s.track.SplitPoints()
		curVP := s.DisplayViewport()
		waveTop, laneTop, clipH := s.trackGeom(curVP.Width)
		if sp, ok := hitTestSplitSeam(splits, curVP, localX, localY, waveTop, laneTop, clipH); ok {
			s.mu.Lock()
			s.contextMenu = timelineContextMenuState{open: true, localX: float32(localX), localY: float32(localY), hasSplit: true, split: sp, timelineAt: sp.Time}
			s.mu.Unlock()
			s.invalidate()
			return true
		}
		if _, hitClip, _, hit := hitTestClip(curClips, curVP, localX, localY, laneTop, clipH); hit {
			if !s.track.IsSelected(hitClip.ID) {
				s.track.SelectClip(hitClip.ID, false)
			}
			s.mu.Lock()
			s.selectionAnchorID = hitClip.ID
			s.contextMenu = timelineContextMenuState{open: true, localX: float32(localX), localY: float32(localY), hasClip: true, timelineAt: curVP.XToTime(localX)}
			s.mu.Unlock()
			s.invalidate()
			return true
		}
		s.closeContextMenu()
		return false
	}

	s.mu.Lock()
	trimState, ro, splitPending, scrub, scrubVPDirty := s.trim, s.reorder, s.pendingSplit, s.scrubbing, s.scrubViewportDirty
	s.pendingSplit = splitClickState{}
	s.scrubbing, s.scrubAutoScrolling, s.lastScrubAutoScrollAt, s.scrubViewportDirty = false, false, time.Time{}, false
	s.mu.Unlock()

	if splitPending.pending {
		if !canceled {
			curVP := s.DisplayViewport()
			laneTop, clipH := s.laneGeometry(curVP.Width)
			if sp, hit := hitTestSplitHandle(s.track.SplitPoints(), curVP, localX, localY, laneTop, clipH); hit &&
				sp.LeftClipID == splitPending.split.LeftClipID && sp.RightClipID == splitPending.split.RightClipID {
				s.DeleteSplitPoint(sp.LeftClipID, sp.RightClipID, now, animate)
			}
		}
		return true
	}
	if trimState.active {
		s.mu.Lock()
		s.lastTrimHUD = TrimHUDState{ClipID: trimState.clipID, IsRight: trimState.edge == trimEdgeRight, SourceTime: trimState.lastSource, Delta: trimState.lastDelta, AnchorX: trimState.hudAnchorX}
		s.trim = trimDragState{}
		s.trimHUDAnim.setTarget(0, now, theme.Motion.Fast, animate)
		s.mu.Unlock()
		if canceled {
			prevClips := s.track.Clips()
			s.mu.Lock()
			prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
			s.mu.Unlock()
			s.track.Restore(trimState.beforeSnap)
			newClips := s.track.Clips()
			s.mu.Lock()
			s.scheduleClipReflowLocked(prevClips, prevPos, newClips, now, animate)
			s.mu.Unlock()
			s.notifyClipsChanged()
		} else if curClip, ok := s.track.ClipByID(trimState.clipID); ok && (curClip.SourceIn != trimState.origIn || curClip.SourceOut != trimState.origOut) {
			s.history.Push(timelineHistoryEntry{Before: trimState.beforeSnap, After: s.track.Snapshot()})
			totalDur := s.track.TotalDuration()
			s.mu.Lock()
			fromScrollX := s.displayVP.ScrollX
			s.targetVP.ClampScroll(totalDur)
			if math.Abs(s.targetVP.ScrollX-fromScrollX) > 0.5 {
				s.applyViewportTransitionLocked(s.displayVP.PixelsPerSecond, fromScrollX, theme.Motion.Fast, now, animate)
			} else {
				s.displayVP.ClampScroll(totalDur)
			}
			s.mu.Unlock()
			s.notifyClipsChanged()
		}
		if s.onTrimPreviewEnd != nil {
			s.onTrimPreviewEnd(now)
		}
		s.invalidate()
		return true
	}
	if ro.active {
		curClips := s.track.Clips()
		s.mu.Lock()
		liftOff := timelineReorderLiftY * s.reorderLiftAnim.cur
		s.lastInsertLocalX, s.hasLastInsertX = reorderInsertLocalX(curClips, ro.origIndex, ro.targetSlot, s.displayVP), true
		s.reorder = reorderDragState{}
		s.insertLineAnim.setTarget(0, now, theme.Motion.Fast, animate)
		s.reorderLiftAnim.setTarget(0, now, theme.Motion.Fast, animate)
		s.mu.Unlock()
		if !canceled && ro.targetSlot != ro.origIndex && ro.targetSlot != ro.origIndex+1 {
			prevClips := s.track.Clips()
			s.mu.Lock()
			prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
			floatingStartSec := max((ro.cursorX-ro.grabOffsetX+s.displayVP.ScrollX)/timeline.ClampPPS(s.displayVP.PixelsPerSecond), 0)
			if p, ok := prevPos[ro.clipID]; ok {
				prevPos[ro.clipID] = [2]float64{floatingStartSec, p[1]}
			}
			s.mu.Unlock()
			destIdx := ro.targetSlot
			if ro.targetSlot > ro.origIndex {
				destIdx--
			}
			before := s.track.Snapshot()
			if s.track.MoveClip(ro.clipID, destIdx) {
				s.history.Push(timelineHistoryEntry{Before: before, After: s.track.Snapshot()})
				newClips := s.track.Clips()
				s.mu.Lock()
				s.scheduleClipReflowLocked(prevClips, prevPos, newClips, now, animate)
				if anim, ok := s.clipAnims[ro.clipID]; ok && animate && !now.IsZero() {
					anim.fromYOff = float32(liftOff)
					s.clipAnims[ro.clipID] = anim
				}
				s.mu.Unlock()
				s.notifyClipsChanged()
			}
		} else {
			s.mu.Lock()
			s.scheduleClipReflowLocked(curClips, s.captureClipVisualPositionsLocked(curClips, now), curClips, now, animate)
			s.mu.Unlock()
			s.invalidate()
		}
		return true
	}
	if ro.pending {
		s.mu.Lock()
		s.reorder = reorderDragState{}
		s.mu.Unlock()
		if !canceled {
			t := s.finishScrubAt(localX, now)
			s.notifyPlayheadChanged(t)
		}
		return true
	}
	if !scrub {
		return false
	}
	t := s.track.Playhead()
	if !canceled {
		vpNow := s.DisplayViewport()
		evalX := localX
		if vpNow.Width > 0 {
			evalX = min(max(evalX, 0), vpNow.Width)
		}
		t = s.finishScrubAt(evalX, now)
	} else if s.onScrubEnd != nil {
		s.onScrubEnd(t, now)
	}
	if scrubVPDirty {
		s.notifyViewportChanged()
	}
	s.notifyPlayheadChanged(t)
	return true
}

func (s *TimelineState) finishScrubAt(x float64, now time.Time) time.Duration {
	if s.onScrubEnd != nil {
		t := s.scrubToXQuiet(x)
		s.onScrubEnd(t, now)
		return t
	}
	return s.ScrubToX(x)
}

// --- Media drag-over / drop, scrub edge auto-scroll, and horizontal scrollbar gestures ---

func (s *TimelineState) handleMediaDragOver(clips []timeline.Clip, vp timeline.Viewport, localX float64, hasPointer bool, now time.Time, animate bool) {
	s.mu.Lock()
	dragX := s.lastDragLocalX
	if hasPointer {
		dragX = localX
	}
	slot := timeline.ComputeInsertSlot(clips, vp, dragX)
	s.dragInsertActive, s.dragInsertSlot, s.lastDragLocalX = true, slot, dragX
	s.lastInsertLocalX, s.hasLastInsertX = float32(slot.X), true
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
	s.dragInsertActive, s.dragInsertSlot = false, timeline.InsertSlot{}
	s.lastInsertLocalX, s.hasLastInsertX = float32(slot.X), true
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
	s.dragInsertActive, s.dragInsertSlot = false, timeline.InsertSlot{}
	if !s.reorder.active {
		s.insertLineAnim.setTarget(0, now, theme.Motion.Fast, animate)
	}
	s.makeWayAnim.setTarget(0, now, theme.Motion.Fast, animate)
	s.mu.Unlock()
}

func (s *TimelineState) stepScrubAutoScroll(now time.Time) bool {
	total := s.track.TotalDuration()
	s.mu.Lock()
	reset := func() bool {
		s.scrubAutoScrolling, s.lastScrubAutoScrollAt = false, time.Time{}
		s.mu.Unlock()
		return false
	}
	if !s.scrubbing {
		return reset()
	}
	vp := s.displayVP
	maxScroll := vp.MaxScrollX(total)
	if vp.Width <= 0 || vp.ContentWidth(total) <= vp.Width+1 || maxScroll <= 0.5 {
		return reset()
	}
	zone, localX := min(timelineScrubAutoScrollZonePx, vp.Width*0.18), s.scrubPointerX
	var dir, strength float64
	switch {
	case localX >= vp.Width-zone && vp.ScrollX < maxScroll-0.5:
		dir, strength = 1.0, min(max((localX-(vp.Width-zone))/zone, 0.05), 2.0)
	case localX <= zone && vp.ScrollX > 0.5:
		dir, strength = -1.0, min(max((zone-localX)/zone, 0.05), 2.0)
	default:
		return reset()
	}
	if !s.scrubAutoScrolling || s.lastScrubAutoScrollAt.IsZero() {
		s.scrubAutoScrolling, s.lastScrubAutoScrollAt = true, now
		s.mu.Unlock()
		return true
	}
	dt := now.Sub(s.lastScrubAutoScrollAt)
	if dt <= 0 {
		s.mu.Unlock()
		return true
	}
	dt = min(dt, timelineScrubAutoScrollMaxDt)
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
	s.targetVP.ScrollX, s.displayVP.ScrollX, s.animActive, s.autoFollowPaused, s.scrubViewportDirty = newScroll, newScroll, false, false, true
	s.clearFitToggleLocked()
	evalVP, onMove := s.displayVP, s.onScrubMove
	s.mu.Unlock()
	playhead := s.track.SetPlayhead(evalVP.XToTime(min(max(localX, 0), evalVP.Width)))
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
	thumbW = min(max(trackW*(trackW/curContentW), timelineScrollbarMinPx), trackW)
	maxThumbX, maxScroll = max(trackW-thumbW, 1), max(curContentW-trackW, 1)
	return thumbW, maxThumbX, maxScroll, (vp.ScrollX / maxScroll) * maxThumbX, true
}

func (s *TimelineState) handleScrollbarPointerDown(localX, trackW float64, button int, total time.Duration) bool {
	if button != 0 {
		return false
	}
	thumbW, maxThumbX, maxScroll, curThumbX, ok := computeScrollbarMetrics(s.DisplayViewport(), trackW, total)
	if !ok {
		return false
	}
	grabOff := float32(localX - curThumbX)
	if localX < curThumbX || localX > curThumbX+thumbW {
		grabOff = float32(thumbW * 0.5)
		s.SetScrollX((min(max(localX-float64(grabOff), 0), maxThumbX) / maxThumbX) * maxScroll)
	}
	s.mu.Lock()
	s.scrollbarDragging, s.scrollbarGrabOffset = true, grabOff
	s.mu.Unlock()
	return true
}

func (s *TimelineState) handleScrollbarPointerMove(localX, trackW float64, total time.Duration) bool {
	s.mu.Lock()
	dragging, grabOff := s.scrollbarDragging, float64(s.scrollbarGrabOffset)
	s.mu.Unlock()
	if !dragging {
		return false
	}
	_, maxThumbX, maxScroll, _, ok := computeScrollbarMetrics(s.DisplayViewport(), trackW, total)
	if !ok {
		return false
	}
	s.SetScrollX((min(max(localX-grabOff, 0), maxThumbX) / maxThumbX) * maxScroll)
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
