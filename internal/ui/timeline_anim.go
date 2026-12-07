package ui

import (
	"math"
	"time"

	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/theme"
)

const (
	timelineReorderDragThreshold = 4.0
	timelineMakeWayShiftPx       = 10.0
	timelineReorderLiftY         = -4.0
	timelineSplitNudgePx         = 2.5
	timelineTrimMinVisualPx      = 24.0
	timelineTrimHotzoneMinClipPx = 18.0
)

// TrimHUDState describes the active trim edge overlay state.
type TrimHUDState struct {
	Active, IsRight   bool
	ClipID            string
	SourceTime, Delta time.Duration
	AnchorX           float64
}

type timelineHistoryEntry struct {
	Before, After       timeline.Snapshot
	RemovedAssets       []media.Asset
	MediaSelectedBefore []string
	MediaActiveBefore   string
}

type clipVisualAnim struct {
	fromStartSec, toStartSec, fromDurSec, toDurSec float64
	fromYOff, toYOff, fromAlpha, toAlpha           float32
	start                                          time.Time
	dur                                            time.Duration
}

func (a clipVisualAnim) eval(now time.Time) (startSec, durSec float64, yOff, alpha float32, done bool) {
	if a.dur <= 0 || now.IsZero() || now.Sub(a.start) >= a.dur {
		return a.toStartSec, a.toDurSec, a.toYOff, a.toAlpha, true
	}
	e := easeOutCubic(float64(now.Sub(a.start)) / float64(a.dur))
	return a.fromStartSec + (a.toStartSec-a.fromStartSec)*e,
		a.fromDurSec + (a.toDurSec-a.fromDurSec)*e,
		a.fromYOff + (a.toYOff-a.fromYOff)*float32(e),
		a.fromAlpha + (a.toAlpha-a.fromAlpha)*float32(e),
		false
}

type exitingClipAnim struct {
	clip             timeline.Clip
	startSec, durSec float64
	isAltColor       bool
	start            time.Time
	dur              time.Duration
}

type splitPulseAnim struct {
	active          bool
	cutTime         time.Duration
	leftID, rightID string
	start           time.Time
	dur             time.Duration
}

type splitClickState struct {
	pending bool
	split   timeline.SplitPoint
}

type timelineContextMenuState struct {
	open, hasSplit, hasClip bool
	localX, localY          float32
	split                   timeline.SplitPoint
	timelineAt              time.Duration
}

type trimEdge uint8

const (
	trimEdgeNone trimEdge = iota
	trimEdgeLeft
	trimEdgeRight
)

type trimDragState struct {
	active                              bool
	clipID                              string
	edge                                trimEdge
	origDur, sourceDur, origIn, origOut time.Duration
	lastSource, lastDelta               time.Duration
	pps, anchorX, hudAnchorX            float64
	beforeSnap                          timeline.Snapshot
}

func minInteractiveTrimDuration(pps float64, sourceDur, origDur time.Duration) time.Duration {
	minDur := timeline.MinClipDuration
	if pps > 0 {
		minDur = max(minDur, time.Duration(math.Ceil((timelineTrimMinVisualPx/pps)*float64(time.Second))))
	}
	if origDur > 0 {
		minDur = min(minDur, origDur)
	}
	if sourceDur > 0 {
		minDur = min(minDur, sourceDur)
	}
	return max(minDur, time.Millisecond)
}

type reorderDragState struct {
	pending, active              bool
	clipID                       string
	pressX, grabOffsetX, cursorX float64
	origIndex, targetSlot        int
}

type floatAnim struct {
	active        bool
	from, to, cur float32
	start         time.Time
	dur           time.Duration
}

func (a *floatAnim) setTarget(target float32, now time.Time, dur time.Duration, animate bool) {
	if math.Abs(float64(a.to-target)) < 1e-4 && (a.active || math.Abs(float64(a.cur-target)) < 1e-4) {
		return
	}
	if !animate || now.IsZero() || dur <= 0 {
		a.active, a.from, a.to, a.cur = false, target, target, target
		return
	}
	a.active, a.from, a.to, a.start, a.dur = true, a.cur, target, now, dur
}

func (a *floatAnim) step(now time.Time, instant bool) bool {
	if !a.active {
		return false
	}
	if instant || a.dur <= 0 || now.IsZero() || now.Sub(a.start) >= a.dur {
		a.cur, a.active = a.to, false
		return false
	}
	a.cur = a.from + (a.to-a.from)*float32(easeOutCubic(float64(now.Sub(a.start))/float64(a.dur)))
	return true
}

func easeOutCubic(u float64) float64 {
	if u <= 0 {
		return 0
	}
	if u >= 1 {
		return 1
	}
	inv := 1 - u
	return 1 - inv*inv*inv
}

func (s *TimelineState) captureClipVisualPositionsLocked(clips []timeline.Clip, now time.Time) map[string][2]float64 {
	pos := make(map[string][2]float64, len(clips))
	for _, c := range clips {
		if anim, ok := s.clipAnims[c.ID]; ok {
			if startSec, durSec, _, _, done := anim.eval(now); !done {
				pos[c.ID] = [2]float64{startSec, durSec}
				continue
			}
		}
		pos[c.ID] = [2]float64{c.TimelineStart.Seconds(), c.Duration().Seconds()}
	}
	return pos
}

func (s *TimelineState) scheduleClipReflowLocked(prevClips []timeline.Clip, prevPos map[string][2]float64, newClips []timeline.Clip, now time.Time, animate bool) {
	if !animate || now.IsZero() {
		clear(s.clipAnims)
		s.exitingClips = nil
		return
	}
	newSet := make(map[string]struct{}, len(newClips))
	for _, c := range newClips {
		newSet[c.ID] = struct{}{}
		toStart, toDur := c.TimelineStart.Seconds(), c.Duration().Seconds()
		if p, ok := prevPos[c.ID]; ok {
			if math.Abs(p[0]-toStart) > 1e-4 || math.Abs(p[1]-toDur) > 1e-4 {
				fromY, fromA := float32(0), float32(1)
				if existing, hasAnim := s.clipAnims[c.ID]; hasAnim {
					if _, _, curY, curA, done := existing.eval(now); !done {
						fromY, fromA = curY, curA
					}
				}
				s.clipAnims[c.ID] = clipVisualAnim{p[0], toStart, p[1], toDur, fromY, 0, fromA, 1, now, theme.Motion.Standard}
			}
		} else {
			s.clipAnims[c.ID] = clipVisualAnim{toStart, toStart, toDur, toDur, 4, 0, 0, 1, now, theme.Motion.Fast}
		}
	}
	for i, pc := range prevClips {
		if _, kept := newSet[pc.ID]; kept {
			continue
		}
		delete(s.clipAnims, pc.ID)
		startSec, durSec := pc.TimelineStart.Seconds(), pc.Duration().Seconds()
		if p, ok := prevPos[pc.ID]; ok {
			startSec, durSec = p[0], p[1]
		}
		s.exitingClips = append(s.exitingClips, exitingClipAnim{pc, startSec, durSec, i%2 == 1, now, theme.Motion.Fast})
	}
}

func (s *TimelineState) scheduleReorderMakeWayLocked(clips []timeline.Clip, dragID string, targetSlot int, now time.Time, animate bool) {
	origIdx := -1
	var dragClip timeline.Clip
	others := make([]timeline.Clip, 0, len(clips))
	for i, c := range clips {
		if c.ID == dragID {
			origIdx, dragClip = i, c
		} else {
			others = append(others, c)
		}
	}
	if origIdx < 0 {
		return
	}
	destIdx := targetSlot
	if targetSlot > origIdx {
		destIdx--
	}
	destIdx = min(max(destIdx, 0), len(others))

	curStartSec := 0.0
	visit := func(c timeline.Clip) {
		durSec := c.Duration().Seconds()
		if c.ID != dragID {
			curRenderStart := c.TimelineStart.Seconds()
			if anim, ok := s.clipAnims[c.ID]; ok {
				if rs, _, _, _, done := anim.eval(now); !done {
					curRenderStart = rs
				} else {
					curRenderStart = anim.toStartSec
				}
			}
			if !animate || now.IsZero() {
				s.clipAnims[c.ID] = clipVisualAnim{curStartSec, curStartSec, durSec, durSec, 0, 0, 1, 1, now, 0}
			} else if math.Abs(curRenderStart-curStartSec) > 1e-4 {
				s.clipAnims[c.ID] = clipVisualAnim{curRenderStart, curStartSec, durSec, durSec, 0, 0, 1, 1, now, theme.Motion.Standard}
			}
		}
		curStartSec += durSec
	}
	for _, c := range others[:destIdx] {
		visit(c)
	}
	visit(dragClip)
	for _, c := range others[destIdx:] {
		visit(c)
	}
}

func (s *TimelineState) stepTimelineAnimations(now time.Time, instant bool) bool {
	active := s.stepAnimation(now, instant)
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, anim := range s.clipAnims {
		if _, _, _, _, done := anim.eval(now); instant || done {
			if s.reorder.active && id != s.reorder.clipID {
				anim.fromStartSec, anim.fromDurSec, anim.fromYOff, anim.fromAlpha, anim.dur = anim.toStartSec, anim.toDurSec, anim.toYOff, anim.toAlpha, 0
				s.clipAnims[id] = anim
			} else {
				delete(s.clipAnims, id)
			}
		} else {
			active = true
		}
	}
	if len(s.exitingClips) > 0 {
		kept := s.exitingClips[:0]
		for _, ex := range s.exitingClips {
			if !instant && ex.dur > 0 && !now.IsZero() && now.Sub(ex.start) < ex.dur {
				kept = append(kept, ex)
				active = true
			}
		}
		s.exitingClips = kept
	}
	if s.splitPulse.active {
		if instant || s.splitPulse.dur <= 0 || now.IsZero() || now.Sub(s.splitPulse.start) >= s.splitPulse.dur {
			s.splitPulse.active = false
		} else {
			active = true
		}
	}
	for _, a := range []*floatAnim{&s.insertLineAnim, &s.trimHUDAnim, &s.trimHoverAnim, &s.reorderLiftAnim, &s.makeWayAnim, &s.splitHoverAnim} {
		if a.step(now, instant) {
			active = true
		}
	}
	return active
}

func (s *TimelineState) HasActiveAnimations() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.animActive || len(s.exitingClips) > 0 || s.splitPulse.active || (!s.reorder.active && len(s.clipAnims) > 0) ||
		s.insertLineAnim.active || s.trimHUDAnim.active || s.trimHoverAnim.active ||
		s.splitHoverAnim.active || s.reorderLiftAnim.active || s.makeWayAnim.active
}
