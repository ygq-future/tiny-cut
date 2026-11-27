package timeline

import (
	"math"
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
	PixelsPerSecond float64
	ScrollX         float64
	Width           float64
}

// NewViewport constructs a Viewport initialized with DefaultPixelsPerSecond.
func NewViewport(width float64) Viewport {
	if width < 0 || math.IsNaN(width) || math.IsInf(width, 0) {
		width = 0
	}
	return Viewport{
		PixelsPerSecond: DefaultPixelsPerSecond,
		Width:           width,
	}
}

// ClampPPS constrains pps to [MinPixelsPerSecond, MaxPixelsPerSecond].
func ClampPPS(pps float64) float64 {
	if math.IsNaN(pps) || math.IsInf(pps, 0) || pps <= 0 {
		return DefaultPixelsPerSecond
	}
	if pps < MinPixelsPerSecond {
		return MinPixelsPerSecond
	}
	if pps > MaxPixelsPerSecond {
		return MaxPixelsPerSecond
	}
	return pps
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
	maxX := v.ContentWidth(total) - max(v.Width, 0)
	if maxX < 0 {
		return 0
	}
	return maxX
}

// ClampScroll constrains ScrollX to [0, MaxScrollX(total)].
func (v *Viewport) ClampScroll(total time.Duration) {
	v.PixelsPerSecond = ClampPPS(v.PixelsPerSecond)
	if v.Width < 0 || math.IsNaN(v.Width) || math.IsInf(v.Width, 0) {
		v.Width = 0
	}
	maxX := v.MaxScrollX(total)
	if math.IsNaN(v.ScrollX) || v.ScrollX < 0 {
		v.ScrollX = 0
		return
	}
	if v.ScrollX > maxX {
		v.ScrollX = maxX
	}
}

// TimeToX converts a timeline duration to a horizontal offset relative to the viewport left edge.
func (v Viewport) TimeToX(t time.Duration) float64 {
	return t.Seconds()*ClampPPS(v.PixelsPerSecond) - v.ScrollX
}

// XToTime converts a horizontal viewport offset to a non-negative timeline duration.
func (v Viewport) XToTime(x float64) time.Duration {
	pps := ClampPPS(v.PixelsPerSecond)
	sec := (x + v.ScrollX) / pps
	if sec <= 0 || math.IsNaN(sec) || math.IsInf(sec, 0) {
		return 0
	}
	return time.Duration(math.Round(sec * float64(time.Second)))
}

// ZoomAt scales PixelsPerSecond by factor while keeping the timeline timestamp under anchorX fixed,
// returning the anchored timeline time in seconds.
func (v *Viewport) ZoomAt(anchorX, factor float64, total time.Duration) float64 {
	oldPPS := ClampPPS(v.PixelsPerSecond)
	anchorTimeSec := (anchorX + v.ScrollX) / oldPPS
	if anchorTimeSec < 0 || math.IsNaN(anchorTimeSec) || math.IsInf(anchorTimeSec, 0) {
		anchorTimeSec = 0
	}
	if factor <= 0 || math.IsNaN(factor) || math.IsInf(factor, 0) {
		factor = 1
	}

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
	fitPPS := ClampPPS(v.fitUsableWidth() / total.Seconds())
	v.PixelsPerSecond = min(fitPPS, DefaultPixelsPerSecond)
}

// FocusRange zooms and centers the viewport around [start, start+dur] within total.
func (v *Viewport) FocusRange(start, dur, total time.Duration) {
	if dur <= 0 || v.Width <= 0 {
		return
	}
	targetPPS := ClampPPS((v.Width * 0.55) / dur.Seconds())
	v.PixelsPerSecond = targetPPS
	centerSec := start.Seconds() + dur.Seconds()*0.5
	v.ScrollX = centerSec*targetPPS - v.Width*0.5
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
	{major: 100 * time.Millisecond, subdivision: 2},
	{major: 200 * time.Millisecond, subdivision: 2},
	{major: 500 * time.Millisecond, subdivision: 5},
	{major: 1 * time.Second, subdivision: 5},
	{major: 2 * time.Second, subdivision: 4},
	{major: 5 * time.Second, subdivision: 5},
	{major: 10 * time.Second, subdivision: 5},
	{major: 15 * time.Second, subdivision: 3},
	{major: 30 * time.Second, subdivision: 3},
	{major: 1 * time.Minute, subdivision: 4},
	{major: 2 * time.Minute, subdivision: 4},
	{major: 5 * time.Minute, subdivision: 5},
	{major: 10 * time.Minute, subdivision: 5},
	{major: 15 * time.Minute, subdivision: 3},
	{major: 30 * time.Minute, subdivision: 3},
	{major: 1 * time.Hour, subdivision: 4},
}

// ComputeRulerTicks generates only the visible major and minor ticks for v,
// ensuring O(viewportWidth) work regardless of total timeline duration.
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

	minorStep := spec.major / time.Duration(spec.subdivision)
	if minorStep <= 0 {
		minorStep = spec.major
	}

	startTime := v.XToTime(-minMajorPx)
	endTime := v.XToTime(v.Width + minMajorPx)
	if endTime < startTime {
		return nil
	}

	firstIdx := max(int64(startTime/minorStep), 0)
	lastIdx := int64(endTime/minorStep) + 1
	count := max(int(lastIdx-firstIdx+1), 0)
	ticks := make([]RulerTick, 0, count)

	for i := firstIdx; i <= lastIdx; i++ {
		t := time.Duration(i) * minorStep
		major := i%spec.subdivision == 0
		label := ""
		if major {
			label = FormatRulerLabel(t, spec.major)
		}
		ticks = append(ticks, RulerTick{
			Time:  t,
			X:     v.TimeToX(t),
			Major: major,
			Label: label,
		})
	}
	return ticks
}

// InsertSlot describes the magnetic insertion index and visual boundary coordinate for a drop X.
type InsertSlot struct {
	Index        int
	BoundaryTime time.Duration
	X            float64
}

// ComputeInsertSlot resolves which magnetic boundary index localX snaps to among clips.
func ComputeInsertSlot(clips []Clip, v Viewport, localX float64) InsertSlot {
	if len(clips) == 0 {
		return InsertSlot{
			Index:        0,
			BoundaryTime: 0,
			X:            v.TimeToX(0),
		}
	}
	for i, c := range clips {
		midX := (v.TimeToX(c.TimelineStart) + v.TimeToX(c.TimelineEnd)) * 0.5
		if localX < midX {
			return InsertSlot{
				Index:        i,
				BoundaryTime: c.TimelineStart,
				X:            v.TimeToX(c.TimelineStart),
			}
		}
	}
	last := clips[len(clips)-1]
	return InsertSlot{
		Index:        len(clips),
		BoundaryTime: last.TimelineEnd,
		X:            v.TimeToX(last.TimelineEnd),
	}
}
