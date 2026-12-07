package timeline

import (
	"math"
	"sort"
	"time"
)

const (
	// DefaultPixelsPerSecond is the initial zoom scale for a fresh timeline viewport.
	DefaultPixelsPerSecond = 40.0
	// MinPixelsPerSecond allows multi-hour timelines to fit inside standard desktop windows.
	MinPixelsPerSecond = 0.05
	// MaxPixelsPerSecond allows sub-frame-level inspection when zoomed in.
	MaxPixelsPerSecond = 600.0
	// FitRightMarginPx keeps a subtle right breathing margin so window resize edges remain easy to avoid.
	FitRightMarginPx = 12.0
)

// Viewport maps between timeline durations and horizontal canvas DIP coordinates.
type Viewport struct {
	Width           float64
	PixelsPerSecond float64
	ScrollX         float64
}

// NewViewport constructs a Viewport initialized with DefaultPixelsPerSecond.
func NewViewport(width float64) Viewport {
	return Viewport{Width: max(width, 0), PixelsPerSecond: DefaultPixelsPerSecond}
}

// ClampPPS constrains pps to [MinPixelsPerSecond, MaxPixelsPerSecond].
func ClampPPS(pps float64) float64 {
	if pps <= 0 || math.IsNaN(pps) || math.IsInf(pps, 0) {
		return DefaultPixelsPerSecond
	}
	return min(max(pps, MinPixelsPerSecond), MaxPixelsPerSecond)
}

// ContentWidth returns the total pixel width of total at the current zoom level.
func (v Viewport) ContentWidth(total time.Duration) float64 {
	if total <= 0 {
		return 0
	}
	return total.Seconds() * ClampPPS(v.PixelsPerSecond)
}

// MaxScrollX returns the maximum valid horizontal scroll offset for total.
func (v Viewport) MaxScrollX(total time.Duration) float64 {
	if v.Width <= 0 {
		return 0
	}
	return max(v.ContentWidth(total)-v.Width, 0)
}

// ClampScroll constrains ScrollX to [0, MaxScrollX(total)].
func (v *Viewport) ClampScroll(total time.Duration) {
	if math.IsNaN(v.ScrollX) || math.IsInf(v.ScrollX, 0) {
		v.ScrollX = 0
		return
	}
	v.ScrollX = min(max(v.ScrollX, 0), v.MaxScrollX(total))
}

// TimeToX converts a timeline duration to a horizontal offset relative to the viewport left edge.
func (v Viewport) TimeToX(t time.Duration) float64 {
	return t.Seconds()*ClampPPS(v.PixelsPerSecond) - v.ScrollX
}

// XToTime converts a horizontal viewport offset to a non-negative timeline duration.
func (v Viewport) XToTime(x float64) time.Duration {
	sec := (x + v.ScrollX) / ClampPPS(v.PixelsPerSecond)
	if sec <= 0 || math.IsNaN(sec) || math.IsInf(sec, 0) {
		return 0
	}
	return time.Duration(math.Round(sec * float64(time.Second)))
}

// ZoomAt scales PixelsPerSecond by factor while keeping the timeline timestamp under anchorX fixed.
func (v *Viewport) ZoomAt(anchorX, factor float64, total time.Duration) float64 {
	if factor <= 0 || math.IsNaN(factor) || math.IsInf(factor, 0) {
		factor = 1
	}
	oldPPS := ClampPPS(v.PixelsPerSecond)
	anchorTimeSec := max((anchorX+v.ScrollX)/oldPPS, 0)
	newPPS := ClampPPS(oldPPS * factor)
	v.PixelsPerSecond = newPPS
	v.ScrollX = anchorTimeSec*newPPS - anchorX
	v.ClampScroll(total)
	return anchorTimeSec
}

// ScrollBy shifts ScrollX by deltaX and clamps within [0, MaxScrollX(total)].
func (v *Viewport) ScrollBy(deltaX float64, total time.Duration) {
	if math.IsNaN(deltaX) || math.IsInf(deltaX, 0) {
		return
	}
	v.ScrollX += deltaX
	v.ClampScroll(total)
}

func (v Viewport) fitUsableWidth() float64 {
	if v.Width > FitRightMarginPx*2 {
		return v.Width - FitRightMarginPx
	}
	return v.Width
}

// FitToWindow adjusts PixelsPerSecond and resets ScrollX so total fits the viewport width cleanly.
func (v *Viewport) FitToWindow(total time.Duration) {
	v.ScrollX = 0
	if total <= 0 || v.Width <= 0 {
		v.PixelsPerSecond = DefaultPixelsPerSecond
		return
	}
	v.PixelsPerSecond = ClampPPS(v.fitUsableWidth() / total.Seconds())
}

// FitInitial adjusts an empty timeline's initial zoom so long clips fit cleanly in view
// while short clips retain at most DefaultPixelsPerSecond.
func (v *Viewport) FitInitial(total time.Duration) {
	v.ScrollX = 0
	if total <= 0 || v.Width <= 0 {
		v.PixelsPerSecond = DefaultPixelsPerSecond
		return
	}
	v.PixelsPerSecond = ClampPPS(min(v.fitUsableWidth()/total.Seconds(), DefaultPixelsPerSecond))
}

// FocusRange zooms and centers the viewport around [start, start+dur] within total.
func (v *Viewport) FocusRange(start, dur, total time.Duration) {
	if dur <= 0 || v.Width <= 0 {
		return
	}
	newPPS := ClampPPS((v.Width * 0.55) / dur.Seconds())
	centerSec := start.Seconds() + dur.Seconds()*0.5
	v.PixelsPerSecond = newPPS
	v.ScrollX = centerSec*newPPS - v.Width*0.5
	v.ClampScroll(total)
}

// RulerTick represents one major or minor tick along the timeline ruler.
type RulerTick struct {
	Time  time.Duration
	X     float64
	Major bool
	Label string
}

type rulerStepSpec struct {
	major       time.Duration
	subdivision int64
}

var rulerSteps = []rulerStepSpec{
	{100 * time.Millisecond, 2}, {200 * time.Millisecond, 2}, {500 * time.Millisecond, 5},
	{1 * time.Second, 5}, {2 * time.Second, 4}, {5 * time.Second, 5},
	{10 * time.Second, 5}, {15 * time.Second, 3}, {30 * time.Second, 3},
	{1 * time.Minute, 4}, {2 * time.Minute, 4}, {5 * time.Minute, 5},
	{10 * time.Minute, 5}, {15 * time.Minute, 3}, {30 * time.Minute, 3},
	{1 * time.Hour, 4},
}

// ComputeRulerTicks generates only the visible major and minor ticks for v in O(viewportWidth).
func ComputeRulerTicks(v Viewport, minMajorPx float64) []RulerTick {
	if v.Width <= 0 {
		return nil
	}
	if minMajorPx <= 0 {
		minMajorPx = 80
	}
	pps := ClampPPS(v.PixelsPerSecond)
	v.PixelsPerSecond = pps

	spec := rulerSteps[len(rulerSteps)-1]
	for _, cand := range rulerSteps {
		if cand.major.Seconds()*pps >= minMajorPx {
			spec = cand
			break
		}
	}
	minorStep := max(spec.major/time.Duration(spec.subdivision), time.Nanosecond)
	startTime := v.XToTime(-minMajorPx)
	endTime := v.XToTime(v.Width + minMajorPx)
	if endTime < startTime {
		return nil
	}
	firstIdx := max(int64(startTime/minorStep), 0)
	lastIdx := int64(endTime/minorStep) + 1
	count := max(int(lastIdx-firstIdx+1), 0)
	ticks := make([]RulerTick, 0, count)
	type labelSpan struct{ tickIdx, start, end int }
	var stackSpans [64]labelSpan
	spans := stackSpans[:0]
	var stackBuf [512]byte
	labelBuf := stackBuf[:0]
	minorSec := minorStep.Seconds() * pps
	scrollX := v.ScrollX
	for i := firstIdx; i <= lastIdx; i++ {
		t := time.Duration(i) * minorStep
		major := i%spec.subdivision == 0
		if major {
			start := len(labelBuf)
			labelBuf = appendRulerLabel(labelBuf, t, spec.major)
			spans = append(spans, labelSpan{len(ticks), start, len(labelBuf)})
		}
		ticks = append(ticks, RulerTick{Time: t, X: float64(i)*minorSec - scrollX, Major: major})
	}
	if len(labelBuf) > 0 {
		allLabels := string(labelBuf)
		for _, sp := range spans {
			ticks[sp.tickIdx].Label = allLabels[sp.start:sp.end]
		}
	}
	return ticks
}

// InsertSlot describes the magnetic insertion index and visual boundary coordinate for a drop X.
type InsertSlot struct {
	Index        int
	BoundaryTime time.Duration
	X            float64
}

// ComputeInsertSlot resolves which magnetic boundary index localX snaps to among clips in O(log N).
func ComputeInsertSlot(clips []Clip, v Viewport, localX float64) InsertSlot {
	pps := ClampPPS(v.PixelsPerSecond)
	if len(clips) == 0 {
		return InsertSlot{X: -v.ScrollX}
	}
	// Convert localX to timeline seconds once and binary-search clip midpoints.
	targetSec := (localX + v.ScrollX) / pps
	idx := sort.Search(len(clips), func(i int) bool {
		midSec := (clips[i].TimelineStart + clips[i].TimelineEnd).Seconds() * 0.5
		return targetSec < midSec
	})
	if idx < len(clips) {
		bt := clips[idx].TimelineStart
		return InsertSlot{Index: idx, BoundaryTime: bt, X: bt.Seconds()*pps - v.ScrollX}
	}
	bt := clips[len(clips)-1].TimelineEnd
	return InsertSlot{Index: len(clips), BoundaryTime: bt, X: bt.Seconds()*pps - v.ScrollX}
}
