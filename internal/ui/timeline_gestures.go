package ui

import (
	mygoui "github.com/egoist/mygo/ui"
	"math"
	"time"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/theme"
)

func (s *TimelineState) cancelActiveGesture(now time.Time, animate bool) bool {
	s.mu.Lock()
	trimActive := s.trim.active
	reorderActive := s.reorder.active || s.reorder.pending
	splitPending := s.pendingSplit.pending
	menuOpen := s.contextMenu.open
	s.mu.Unlock()
	if trimActive {
		prevClips := s.track.Clips()
		s.mu.Lock()
		snap := s.trim.beforeSnap
		prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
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
		ro := s.reorder
		vp := s.displayVP
		if ro.active {
			s.lastInsertLocalX = reorderInsertLocalX(curClips, ro.origIndex, ro.targetSlot, vp)
			s.hasLastInsertX = true
		}
		s.reorder = reorderDragState{}
		s.insertLineAnim.setTarget(0, now, theme.Motion.Fast, animate)
		s.reorderLiftAnim.setTarget(0, now, theme.Motion.Fast, animate)
		prevPos := s.captureClipVisualPositionsLocked(curClips, now)
		s.scheduleClipReflowLocked(curClips, prevPos, curClips, now, animate)
		s.mu.Unlock()
		s.invalidate()
		return true
	}

	if splitPending || menuOpen {
		s.mu.Lock()
		s.pendingSplit = splitClickState{}
		s.contextMenu = timelineContextMenuState{}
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
	if mods == 0 {
		s.lastHeldMods = 0
	} else {
		s.lastHeldMods = mods
	}
	s.mu.Unlock()

	ctrl := mods&mygoui.Ctrl != 0 || heldMods&mygoui.Ctrl != 0
	if ctrl {
		delta := dy
		if delta == 0 {
			delta = dx
		}
		if delta != 0 {
			factor := math.Pow(timelineWheelZoomBase, -float64(delta)/40.0)
			if factor < 0.5 {
				factor = 0.5
			} else if factor > 2.0 {
				factor = 2.0
			}
			s.ZoomAt(localX, factor, evTime, animate)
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
		s.displayVP = s.targetVP
		s.animActive = false
	}
	curVP := s.displayVP
	s.mu.Unlock()
	laneTop, clipH := s.laneGeometry(curVP.Width)

	idx, hitClip, edge, hit := hitTestClip(curClips, curVP, localX, localY, laneTop, clipH)

	splits := s.track.SplitPoints()
	if mods&(mygoui.Shift|mygoui.Ctrl) == 0 {
		if sp, hitSplit := hitTestSplitHandle(splits, curVP, localX, localY, laneTop, clipH); hitSplit {
			s.mu.Lock()
			s.lastHeldMods = mods
			s.contextMenu = timelineContextMenuState{}
			s.pendingSplit = splitClickState{pending: true, split: sp}
			s.hoverSplit = sp
			s.hasHoverSplit = true
			s.lastHoverSplit = sp
			s.hasLastHoverSplit = true
			s.hoverClipID = ""
			s.hoverEdge = trimEdgeNone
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
		s.lastHeldMods = mods
		s.selectionAnchorID = hitClip.ID
		s.reorder = reorderDragState{}
		s.mu.Unlock()
		s.FocusClip(hitClip.ID, now, animate)
		return true
	}

	if hit && mods&(mygoui.Shift|mygoui.Ctrl) != 0 {
		if mods&mygoui.Shift != 0 {
			s.mu.Lock()
			anchorID := s.selectionAnchorID
			s.mu.Unlock()
			anchorExists := false
			if anchorID != "" {
				for _, c := range curClips {
					if c.ID == anchorID {
						anchorExists = true
						break
					}
				}
			}
			if !anchorExists {
				if sel := s.track.SelectedClipIDs(); len(sel) > 0 {
					anchorID = sel[0]
				} else {
					anchorID = hitClip.ID
				}
			}
			s.track.SelectRange(anchorID, hitClip.ID, mods&mygoui.Ctrl != 0)
			s.mu.Lock()
			s.lastHeldMods = mods
			s.selectionAnchorID = anchorID
			s.mu.Unlock()
			s.invalidate()
			return true
		}
		s.track.SelectClip(hitClip.ID, true)
		s.mu.Lock()
		s.lastHeldMods = mods
		s.selectionAnchorID = hitClip.ID
		s.mu.Unlock()
		s.invalidate()
		return true
	}

	if hit && edge != trimEdgeNone {
		s.track.SelectClip(hitClip.ID, false)
		beforeSnap := s.track.Snapshot()
		cutSource := hitClip.SourceIn
		anchorX := curVP.TimeToX(hitClip.TimelineStart)
		if edge == trimEdgeRight {
			cutSource = hitClip.SourceOut
			anchorX = curVP.TimeToX(hitClip.TimelineEnd)
		}
		lockedPPS := timeline.ClampPPS(curVP.PixelsPerSecond)
		s.mu.Lock()
		clear(s.clipAnims)
		s.lastHeldMods = mods
		s.selectionAnchorID = hitClip.ID
		s.trim = trimDragState{
			active:     true,
			clipID:     hitClip.ID,
			edge:       edge,
			origDur:    hitClip.Duration(),
			sourceDur:  hitClip.SourceDuration,
			pps:        lockedPPS,
			anchorX:    localX,
			origIn:     hitClip.SourceIn,
			origOut:    hitClip.SourceOut,
			beforeSnap: beforeSnap,
			lastSource: cutSource,
			lastDelta:  0,
			hudAnchorX: anchorX,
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
		s.lastHeldMods = mods
		s.selectionAnchorID = hitClip.ID
		s.reorder = reorderDragState{
			pending:     true,
			clipID:      hitClip.ID,
			pressX:      localX,
			grabOffsetX: localX - clipX0,
			origIndex:   idx,
			targetSlot:  idx,
			cursorX:     localX,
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
	s.lastHeldMods = mods
	s.scrubbing = true
	s.scrubPointerX = localX
	s.scrubAutoScrolling = false
	s.lastScrubAutoScrollAt = time.Time{}
	s.scrubViewportDirty = false
	s.mu.Unlock()
	if s.onScrubStart != nil {
		t := s.scrubToXQuiet(localX)
		s.onScrubStart(t, now)
	} else {
		s.ScrubToX(localX)
	}
	return true
}

func (s *TimelineState) handleCanvasPointerMove(localX, localY float64, mods mygoui.Modifiers, now time.Time, animate bool) bool {
	s.mu.Lock()
	s.lastHeldMods = mods
	trimState := s.trim
	ro := s.reorder
	scrub := s.scrubbing
	splitPending := s.pendingSplit.pending
	curVP := s.displayVP
	s.mu.Unlock()

	if splitPending {
		return true
	}
	if trimState.active {
		pps := trimState.pps
		if pps <= 0 {
			pps = timeline.ClampPPS(curVP.PixelsPerSecond)
		}
		deltaSec := (localX - trimState.anchorX) / pps
		deltaDur := time.Duration(deltaSec * float64(time.Second))
		minDur := minInteractiveTrimDuration(pps, trimState.sourceDur, trimState.origDur)
		if trimState.edge == trimEdgeLeft {
			maxIn := max(trimState.origOut-minDur, 0)
			targetIn := min(max(trimState.origIn+deltaDur, 0), maxIn)
			if updated, ok := s.track.TrimLeft(trimState.clipID, targetIn); ok {
				hudX := updated.TimelineStart.Seconds()*pps - curVP.ScrollX
				s.mu.Lock()
				s.trim.lastSource = updated.SourceIn
				s.trim.lastDelta = updated.SourceIn - trimState.origIn
				s.trim.hudAnchorX = hudX
				s.mu.Unlock()
				if s.onTrimPreviewMove != nil {
					s.onTrimPreviewMove(updated.AssetID, updated.SourceIn, now)
				}
				s.invalidate()
			}
		} else {
			minOut := min(trimState.origIn+minDur, trimState.sourceDur)
			targetOut := max(min(trimState.origOut+deltaDur, trimState.sourceDur), minOut)
			if updated, ok := s.track.TrimRight(trimState.clipID, targetOut); ok {
				hudX := updated.TimelineEnd.Seconds()*pps - curVP.ScrollX
				s.mu.Lock()
				s.trim.lastSource = updated.SourceOut
				s.trim.lastDelta = updated.SourceOut - trimState.origOut
				s.trim.hudAnchorX = hudX
				s.mu.Unlock()
				if s.onTrimPreviewMove != nil {
					s.onTrimPreviewMove(updated.AssetID, updated.SourceOut, now)
				}
				s.invalidate()
			}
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
			draggedCenterX := localX - ro.grabOffsetX + draggedW*0.5
			newSlot := computeReorderSlot(curClips, ro.origIndex, curVP, draggedCenterX)
			insertLocalX := reorderInsertLocalX(curClips, ro.origIndex, newSlot, curVP)
			s.mu.Lock()
			s.reorder.cursorX = localX
			slotChanged := newSlot != s.reorder.targetSlot
			s.reorder.targetSlot = newSlot
			s.lastInsertLocalX = insertLocalX
			s.hasLastInsertX = true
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
			t := s.scrubToXQuiet(localX)
			s.onScrubMove(t, now)
		} else {
			s.ScrubToX(localX)
		}
		return true
	}

	laneTop, clipH := s.laneGeometry(curVP.Width)
	splits := s.track.SplitPoints()
	if sp, hitSplit := hitTestSplitHandle(splits, curVP, localX, localY, laneTop, clipH); hitSplit {
		s.mu.Lock()
		changed := !s.hasHoverSplit || s.hoverSplit != sp || s.hoverClipID != "" || s.hoverEdge != trimEdgeNone
		s.hoverSplit = sp
		s.hasHoverSplit = true
		s.lastHoverSplit = sp
		s.hasLastHoverSplit = true
		s.hoverClipID = ""
		s.hoverEdge = trimEdgeNone
		s.trimHoverAnim.setTarget(0, now, theme.Motion.Fast, animate)
		s.splitHoverAnim.setTarget(1, now, theme.Motion.Fast, animate)
		s.mu.Unlock()
		if changed {
			s.invalidate()
		}
		return false
	}

	curClips := s.track.Clips()
	_, hitClip, edge, hit := hitTestClip(curClips, curVP, localX, localY, laneTop, clipH)
	newHoverID := ""
	newHoverEdge := trimEdgeNone
	if hit {
		newHoverID = hitClip.ID
		newHoverEdge = edge
	}
	s.mu.Lock()
	changed := s.hasHoverSplit || newHoverID != s.hoverClipID || newHoverEdge != s.hoverEdge
	s.hasHoverSplit = false
	s.hoverSplit = timeline.SplitPoint{}
	s.splitHoverAnim.setTarget(0, now, theme.Motion.Fast, animate)
	s.hoverClipID = newHoverID
	s.hoverEdge = newHoverEdge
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
		curClips := s.track.Clips()
		splits := s.track.SplitPoints()
		s.mu.Lock()
		curVP := s.displayVP
		s.mu.Unlock()
		waveTop, laneTop, clipH := s.trackGeom(curVP.Width)

		if sp, ok := hitTestSplitSeam(splits, curVP, localX, localY, waveTop, laneTop, clipH); ok {
			s.mu.Lock()
			s.contextMenu = timelineContextMenuState{
				open:       true,
				localX:     float32(localX),
				localY:     float32(localY),
				hasSplit:   true,
				split:      sp,
				timelineAt: sp.Time,
			}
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
			s.contextMenu = timelineContextMenuState{
				open:       true,
				localX:     float32(localX),
				localY:     float32(localY),
				hasClip:    true,
				timelineAt: curVP.XToTime(localX),
			}
			s.mu.Unlock()
			s.invalidate()
			return true
		}
		s.closeContextMenu()
		return false
	}

	s.mu.Lock()
	trimState := s.trim
	ro := s.reorder
	splitPending := s.pendingSplit
	scrub := s.scrubbing
	scrubVPDirty := s.scrubViewportDirty
	s.pendingSplit = splitClickState{}
	s.scrubbing = false
	s.scrubAutoScrolling = false
	s.lastScrubAutoScrollAt = time.Time{}
	s.scrubViewportDirty = false
	s.mu.Unlock()

	if splitPending.pending {
		if !canceled {
			s.mu.Lock()
			curVP := s.displayVP
			s.mu.Unlock()
			laneTop, clipH := s.laneGeometry(curVP.Width)
			if sp, hit := hitTestSplitHandle(s.track.SplitPoints(), curVP, localX, localY, laneTop, clipH); hit &&
				sp.LeftClipID == splitPending.split.LeftClipID &&
				sp.RightClipID == splitPending.split.RightClipID {
				s.DeleteSplitPoint(sp.LeftClipID, sp.RightClipID, now, animate)
			}
		}
		return true
	}
	if trimState.active {
		s.mu.Lock()
		s.lastTrimHUD = TrimHUDState{
			Active:     false,
			ClipID:     trimState.clipID,
			IsRight:    trimState.edge == trimEdgeRight,
			SourceTime: trimState.lastSource,
			Delta:      trimState.lastDelta,
			AnchorX:    trimState.hudAnchorX,
		}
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
			after := s.track.Snapshot()
			s.history.Push(timelineHistoryEntry{Before: trimState.beforeSnap, After: after})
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
		vp := s.displayVP
		s.lastInsertLocalX = reorderInsertLocalX(curClips, ro.origIndex, ro.targetSlot, vp)
		s.hasLastInsertX = true
		s.reorder = reorderDragState{}
		s.insertLineAnim.setTarget(0, now, theme.Motion.Fast, animate)
		s.reorderLiftAnim.setTarget(0, now, theme.Motion.Fast, animate)
		s.mu.Unlock()

		if !canceled && ro.targetSlot != ro.origIndex && ro.targetSlot != ro.origIndex+1 {
			prevClips := s.track.Clips()
			s.mu.Lock()
			curVP := s.displayVP
			prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
			floatingX := ro.cursorX - ro.grabOffsetX
			floatingStartSec := max((floatingX+curVP.ScrollX)/timeline.ClampPPS(curVP.PixelsPerSecond), 0)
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
				after := s.track.Snapshot()
				s.history.Push(timelineHistoryEntry{Before: before, After: after})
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
			prevPos := s.captureClipVisualPositionsLocked(curClips, now)
			s.scheduleClipReflowLocked(curClips, prevPos, curClips, now, animate)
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
			var t time.Duration
			if s.onScrubEnd != nil {
				t = s.scrubToXQuiet(localX)
				s.onScrubEnd(t, now)
			} else {
				t = s.ScrubToX(localX)
			}
			s.notifyPlayheadChanged(t)
		}
		return true
	}

	if !scrub {
		return false
	}
	var t time.Duration
	if !canceled {
		vpNow := s.DisplayViewport()
		evalX := localX
		if vpNow.Width > 0 {
			evalX = min(max(evalX, 0), vpNow.Width)
		}
		if s.onScrubEnd != nil {
			t = s.scrubToXQuiet(evalX)
		} else {
			t = s.ScrubToX(evalX)
		}
	} else {
		t = s.track.Playhead()
	}
	if s.onScrubEnd != nil {
		s.onScrubEnd(t, now)
	}
	if scrubVPDirty {
		s.notifyViewportChanged()
	}
	s.notifyPlayheadChanged(t)
	return true
}
