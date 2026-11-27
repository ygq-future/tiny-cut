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
	Active     bool
	ClipID     string
	IsRight    bool
	SourceTime time.Duration
	Delta      time.Duration
	AnchorX    float64
}

type timelineHistoryEntry struct {
	Before              timeline.Snapshot
	After               timeline.Snapshot
	RemovedAssets       []media.Asset
	MediaSelectedBefore []string
	MediaActiveBefore   string
}

type clipVisualAnim struct {
	fromStartSec, toStartSec float64
	fromDurSec, toDurSec     float64
	fromYOff, toYOff         float32
	fromAlpha, toAlpha       float32
	start                    time.Time
	dur                      time.Duration
}

func (a clipVisualAnim) eval(now time.Time) (startSec, durSec float64, yOff, alpha float32, done bool) {
	if a.dur <= 0 || now.IsZero() {
		return a.toStartSec, a.toDurSec, a.toYOff, a.toAlpha, true
	}
	elapsed := now.Sub(a.start)
	if elapsed >= a.dur {
		return a.toStartSec, a.toDurSec, a.toYOff, a.toAlpha, true
	}
	eased := easeOutCubic(float64(elapsed) / float64(a.dur))
	startSec = a.fromStartSec + (a.toStartSec-a.fromStartSec)*eased
	durSec = a.fromDurSec + (a.toDurSec-a.fromDurSec)*eased
	yOff = a.fromYOff + (a.toYOff-a.fromYOff)*float32(eased)
	alpha = a.fromAlpha + (a.toAlpha-a.fromAlpha)*float32(eased)
	return startSec, durSec, yOff, alpha, false
}

type exitingClipAnim struct {
	clip       timeline.Clip
	startSec   float64
	durSec     float64
	isAltColor bool
	start      time.Time
	dur        time.Duration
}

type splitPulseAnim struct {
	active          bool
	cutTime         time.Duration
	leftID, rightID string
	start           time.Time
	dur             time.Duration
}

type trimEdge uint8

const (
	trimEdgeNone trimEdge = iota
	trimEdgeLeft
	trimEdgeRight
)

type trimDragState struct {
	active     bool
	clipID     string
	edge       trimEdge
	origIndex  int
	origStart  time.Duration
	origEnd    time.Duration
	sourceDur  time.Duration
	origStarts map[string]float64
	pps        float64
	anchorX    float64
	origIn     time.Duration
	origOut    time.Duration
	beforeSnap timeline.Snapshot
	lastSource time.Duration
	lastDelta  time.Duration
	hudAnchorX float64
}

// minInteractiveTrimDuration enforces a minimum visible pixel width while dragging trim handles
// so clips can never be collapsed to sub-pixel invisibility at low zoom levels, while never
// forcibly expanding an existing clip that is already shorter than the visual floor.
func minInteractiveTrimDuration(pps float64, sourceDur, origDur time.Duration) time.Duration {
	minDur := timeline.MinClipDuration
	if pps > 0 {
		visDur := time.Duration(math.Ceil((timelineTrimMinVisualPx / pps) * float64(time.Second)))
		if visDur > minDur {
			minDur = visDur
		}
	}
	if origDur > 0 && minDur > origDur {
		minDur = origDur
	}
	if sourceDur > 0 && minDur > sourceDur {
		minDur = sourceDur
	}
	return max(minDur, time.Millisecond)
}

// activeVisualSpan returns the on-screen (startSec, durSec) of the clip currently being trimmed.
// Left-edge trims anchor the right edge at origEnd so dragging right cuts the head under the cursor
// and dragging left extends the head leftward (clamped at 0s); right-edge trims anchor the left edge.
func (tr trimDragState) activeVisualSpan(curClip timeline.Clip) (startSec, durSec float64) {
	durSec = curClip.Duration().Seconds()
	if tr.edge == trimEdgeLeft {
		startSec = tr.origEnd.Seconds() - durSec
		if startSec < 0 {
			startSec = 0
		}
		return startSec, durSec
	}
	return tr.origStart.Seconds(), durSec
}

// clipVisualSpan resolves the visual (startSec, durSec) for any clip during an active trim drag.
// Neighboring clips stay visually anchored while trimming inward and reflow smoothly on release.
func (tr trimDragState) clipVisualSpan(idx int, clip, trimmedClip timeline.Clip) (startSec, durSec float64) {
	if clip.ID == tr.clipID {
		return tr.activeVisualSpan(trimmedClip)
	}
	origStartSec, ok := tr.origStarts[clip.ID]
	if !ok {
		origStartSec = clip.TimelineStart.Seconds()
	}
	durSec = clip.Duration().Seconds()
	if idx > tr.origIndex {
		trimStart, trimDur := tr.activeVisualSpan(trimmedClip)
		overflow := (trimStart + trimDur) - tr.origEnd.Seconds()
		if overflow > 0 {
			return origStartSec + overflow, durSec
		}
	}
	return origStartSec, durSec
}

type reorderDragState struct {
	pending     bool
	active      bool
	clipID      string
	pressX      float64
	grabOffsetX float64
	origIndex   int
	targetSlot  int
	cursorX     float64
}

type floatAnim struct {
	active bool
	from   float32
	to     float32
	cur    float32
	start  time.Time
	dur    time.Duration
}

func (a *floatAnim) setTarget(target float32, now time.Time, dur time.Duration, animate bool) {
	if math.Abs(float64(a.to-target)) < 1e-4 && (a.active || math.Abs(float64(a.cur-target)) < 1e-4) {
		return
	}
	if !animate || now.IsZero() || dur <= 0 {
		a.active = false
		a.from = target
		a.to = target
		a.cur = target
		return
	}
	a.active = true
	a.from = a.cur
	a.to = target
	a.start = now
	a.dur = dur
}

func (a *floatAnim) step(now time.Time, instant bool) bool {
	if !a.active {
		return false
	}
	if instant || a.dur <= 0 || now.IsZero() {
		a.cur = a.to
		a.active = false
		return false
	}
	elapsed := now.Sub(a.start)
	if elapsed >= a.dur {
		a.cur = a.to
		a.active = false
		return false
	}
	eased := float32(easeOutCubic(float64(elapsed) / float64(a.dur)))
	a.cur = a.from + (a.to-a.from)*eased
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
			startSec, durSec, _, _, done := anim.eval(now)
			if !done {
				pos[c.ID] = [2]float64{startSec, durSec}
				continue
			}
		}
		pos[c.ID] = [2]float64{c.TimelineStart.Seconds(), c.Duration().Seconds()}
	}
	return pos
}

func (s *TimelineState) scheduleClipReflowLocked(
	prevClips []timeline.Clip,
	prevPos map[string][2]float64,
	newClips []timeline.Clip,
	now time.Time,
	animate bool,
) {
	if !animate || now.IsZero() {
		clear(s.clipAnims)
		s.exitingClips = nil
		return
	}

	newSet := make(map[string]struct{}, len(newClips))
	for _, c := range newClips {
		newSet[c.ID] = struct{}{}
		toStart := c.TimelineStart.Seconds()
		toDur := c.Duration().Seconds()

		if p, ok := prevPos[c.ID]; ok {
			if math.Abs(p[0]-toStart) > 1e-4 || math.Abs(p[1]-toDur) > 1e-4 {
				fromY := float32(0)
				fromA := float32(1)
				if existing, hasAnim := s.clipAnims[c.ID]; hasAnim {
					_, _, curY, curA, done := existing.eval(now)
					if !done {
						fromY = curY
						fromA = curA
					}
				}
				s.clipAnims[c.ID] = clipVisualAnim{
					fromStartSec: p[0],
					toStartSec:   toStart,
					fromDurSec:   p[1],
					toDurSec:     toDur,
					fromYOff:     fromY,
					toYOff:       0,
					fromAlpha:    fromA,
					toAlpha:      1,
					start:        now,
					dur:          theme.Motion.Standard,
				}
			}
		} else {
			s.clipAnims[c.ID] = clipVisualAnim{
				fromStartSec: toStart,
				toStartSec:   toStart,
				fromDurSec:   toDur,
				toDurSec:     toDur,
				fromYOff:     4,
				toYOff:       0,
				fromAlpha:    0,
				toAlpha:      1,
				start:        now,
				dur:          theme.Motion.Fast,
			}
		}
	}

	for i, pc := range prevClips {
		if _, kept := newSet[pc.ID]; kept {
			continue
		}
		delete(s.clipAnims, pc.ID)
		startSec := pc.TimelineStart.Seconds()
		durSec := pc.Duration().Seconds()
		if p, ok := prevPos[pc.ID]; ok {
			startSec = p[0]
			durSec = p[1]
		}
		s.exitingClips = append(s.exitingClips, exitingClipAnim{
			clip:       pc,
			startSec:   startSec,
			durSec:     durSec,
			isAltColor: i%2 == 1,
			start:      now,
			dur:        theme.Motion.Fast,
		})
	}
}

func (s *TimelineState) scheduleReorderMakeWayLocked(
	clips []timeline.Clip,
	dragID string,
	targetSlot int,
	now time.Time,
	animate bool,
) {
	origIdx := -1
	var dragClip timeline.Clip
	others := make([]timeline.Clip, 0, len(clips))
	for i, c := range clips {
		if c.ID == dragID {
			origIdx = i
			dragClip = c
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
	if destIdx < 0 {
		destIdx = 0
	} else if destIdx > len(others) {
		destIdx = len(others)
	}

	preview := make([]timeline.Clip, 0, len(clips))
	preview = append(preview, others[:destIdx]...)
	preview = append(preview, dragClip)
	preview = append(preview, others[destIdx:]...)

	curStartSec := 0.0
	for _, c := range preview {
		durSec := c.Duration().Seconds()
		if c.ID != dragID {
			curRenderStart := c.TimelineStart.Seconds()
			if anim, ok := s.clipAnims[c.ID]; ok {
				rs, _, _, _, done := anim.eval(now)
				if !done {
					curRenderStart = rs
				} else {
					curRenderStart = anim.toStartSec
				}
			}
			if !animate || now.IsZero() {
				s.clipAnims[c.ID] = clipVisualAnim{
					fromStartSec: curStartSec,
					toStartSec:   curStartSec,
					fromDurSec:   durSec,
					toDurSec:     durSec,
					fromYOff:     0,
					toYOff:       0,
					fromAlpha:    1,
					toAlpha:      1,
					start:        now,
					dur:          0,
				}
			} else if math.Abs(curRenderStart-curStartSec) > 1e-4 {
				s.clipAnims[c.ID] = clipVisualAnim{
					fromStartSec: curRenderStart,
					toStartSec:   curStartSec,
					fromDurSec:   durSec,
					toDurSec:     durSec,
					fromYOff:     0,
					toYOff:       0,
					fromAlpha:    1,
					toAlpha:      1,
					start:        now,
					dur:          theme.Motion.Standard,
				}
			}
		}
		curStartSec += durSec
	}
}

func (s *TimelineState) stepTimelineAnimations(now time.Time, instant bool) bool {
	active := s.stepAnimation(now, instant)

	s.mu.Lock()
	defer s.mu.Unlock()

	for id, anim := range s.clipAnims {
		_, _, _, _, done := anim.eval(now)
		if instant || done {
			if s.reorder.active && id != s.reorder.clipID {
				anim.fromStartSec = anim.toStartSec
				anim.fromDurSec = anim.toDurSec
				anim.fromYOff = anim.toYOff
				anim.fromAlpha = anim.toAlpha
				anim.dur = 0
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

	if s.insertLineAnim.step(now, instant) {
		active = true
	}
	if s.trimHUDAnim.step(now, instant) {
		active = true
	}
	if s.trimHoverAnim.step(now, instant) {
		active = true
	}
	if s.reorderLiftAnim.step(now, instant) {
		active = true
	}
	if s.makeWayAnim.step(now, instant) {
		active = true
	}

	return active
}

// HasActiveAnimations reports whether any timeline viewport or clip animation is currently running.
func (s *TimelineState) HasActiveAnimations() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.animActive || len(s.exitingClips) > 0 || s.splitPulse.active {
		return true
	}
	if !s.reorder.active && len(s.clipAnims) > 0 {
		return true
	}
	if s.insertLineAnim.active || s.trimHUDAnim.active || s.trimHoverAnim.active || s.reorderLiftAnim.active || s.makeWayAnim.active {
		return true
	}
	return false
}
