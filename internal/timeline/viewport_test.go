package timeline

import (
	"math"
	"testing"
	"time"
)

func TestViewport_ZoomAnchorScrollAndFit(t *testing.T) {
	total := 300 * time.Second
	vp := NewViewport(1000)

	// Scroll into middle and zoom in repeatedly around anchorX = 350.
	vp.ScrollBy(1200, total)
	anchorX := 350.0
	initialTime := vp.XToTime(anchorX)

	for range 4 {
		vp.ZoomAt(anchorX, 1.35, total)
		gotTime := vp.XToTime(anchorX)
		diff := math.Abs(gotTime.Seconds() - initialTime.Seconds())
		if diff > 0.03 {
			t.Fatalf("zoom-in drifted anchor time: want ~%v, got %v (diff=%.4fs)", initialTime, gotTime, diff)
		}
	}

	// Zoom back out around the same anchorX.
	for range 4 {
		vp.ZoomAt(anchorX, 1/1.35, total)
		gotTime := vp.XToTime(anchorX)
		diff := math.Abs(gotTime.Seconds() - initialTime.Seconds())
		if diff > 0.05 {
			t.Fatalf("zoom-out drifted anchor time: want ~%v, got %v (diff=%.4fs)", initialTime, gotTime, diff)
		}
	}

	// FitToWindow for both short (10s) and long (90min) durations.
	wantFitWidth := 1000.0 - FitRightMarginPx
	vp.FitToWindow(10 * time.Second)
	if vp.ScrollX != 0 || math.Abs(vp.ContentWidth(10*time.Second)-wantFitWidth) > 1e-6 {
		t.Fatalf("FitToWindow(10s) failed: %+v contentW=%.2f want=%.2f", vp, vp.ContentWidth(10*time.Second), wantFitWidth)
	}

	longTotal := 90 * time.Minute
	vp.FitToWindow(longTotal)
	if vp.ScrollX != 0 || math.Abs(vp.ContentWidth(longTotal)-wantFitWidth) > 1e-6 {
		t.Fatalf("FitToWindow(90m) failed: %+v contentW=%.2f want=%.2f", vp, vp.ContentWidth(longTotal), wantFitWidth)
	}

	// Scroll clamping boundaries.
	vp.PixelsPerSecond = 20
	vp.ScrollBy(-500, total)
	if vp.ScrollX != 0 {
		t.Fatalf("expected ScrollX clamped to >= 0, got %v", vp.ScrollX)
	}
	vp.ScrollBy(1e9, total)
	wantMax := vp.MaxScrollX(total)
	if math.Abs(vp.ScrollX-wantMax) > 1e-6 {
		t.Fatalf("expected ScrollX clamped to MaxScrollX (%v), got %v", wantMax, vp.ScrollX)
	}
}

func TestViewport_RulerTicksBoundedAndInsertSlot(t *testing.T) {
	// Even at MaxPixelsPerSecond scrolled deep into a 2-hour timeline, tick count is O(viewportWidth).
	vp := Viewport{
		PixelsPerSecond: MaxPixelsPerSecond,
		ScrollX:         3600 * MaxPixelsPerSecond,
		Width:           1200,
	}
	ticks := ComputeRulerTicks(vp, 88)
	if len(ticks) == 0 || len(ticks) > 120 {
		t.Fatalf("expected bounded visible ticks, got %d", len(ticks))
	}
	lastMajorX := -1e9
	for _, tk := range ticks {
		if tk.Major {
			if tk.Label == "" {
				t.Fatalf("major tick %+v missing label", tk)
			}
			if lastMajorX > -1e8 && tk.X-lastMajorX < 87 {
				t.Fatalf("major ticks too close: %.2fpx < 88px", tk.X-lastMajorX)
			}
			lastMajorX = tk.X
		}
	}

	// Insert slot midpoint resolution.
	tl := New()
	tl.Append(
		ClipInput{AssetID: "a1", Name: "c1.mp4", SourceDuration: 10 * time.Second},
		ClipInput{AssetID: "a2", Name: "c2.mp4", SourceDuration: 10 * time.Second},
	)
	clips := tl.Clips()
	v := Viewport{PixelsPerSecond: 10, Width: 500}
	// Clip 0 spans [0..100], Clip 1 spans [100..200].
	if slot := ComputeInsertSlot(clips, v, 25); slot.Index != 0 || slot.X != 0 {
		t.Fatalf("expected slot 0 at x=0 for localX=25, got %+v", slot)
	}
	if slot := ComputeInsertSlot(clips, v, 75); slot.Index != 1 || slot.X != 100 {
		t.Fatalf("expected slot 1 at x=100 for localX=75, got %+v", slot)
	}
	if slot := ComputeInsertSlot(clips, v, 175); slot.Index != 2 || slot.X != 200 {
		t.Fatalf("expected slot 2 at x=200 for localX=175, got %+v", slot)
	}
}

func TestViewport_FitInitialAndFocusRange(t *testing.T) {
	vp := NewViewport(1000)

	// Long clip auto-fits into viewport width minus FitRightMarginPx.
	wantLongW := 1000.0 - FitRightMarginPx
	vp.FitInitial(10 * time.Minute)
	if vp.ScrollX != 0 || math.Abs(vp.ContentWidth(10*time.Minute)-wantLongW) > 1e-6 {
		t.Fatalf("FitInitial(10m) = %+v contentW=%.2f want=%.2f", vp, vp.ContentWidth(10*time.Minute), wantLongW)
	}

	// Short clip caps at DefaultPixelsPerSecond instead of over-zooming.
	vp.FitInitial(5 * time.Second)
	if vp.ScrollX != 0 || vp.PixelsPerSecond != DefaultPixelsPerSecond {
		t.Fatalf("FitInitial(5s) = %+v, want PPS=%v ScrollX=0", vp, DefaultPixelsPerSecond)
	}

	// FocusRange zooms and centers a short segment inside a long timeline.
	total := 10 * time.Minute
	start := 300 * time.Second
	dur := 4 * time.Second
	vp.FocusRange(start, dur, total)
	wantPPS := ClampPPS((1000.0 * 0.55) / dur.Seconds())
	if math.Abs(vp.PixelsPerSecond-wantPPS) > 1e-6 {
		t.Fatalf("FocusRange PPS = %.4f, want %.4f", vp.PixelsPerSecond, wantPPS)
	}
	centerX := vp.TimeToX(start + dur/2)
	if math.Abs(centerX-500.0) > 1.0 {
		t.Fatalf("FocusRange centerX = %.2f, want ~500", centerX)
	}
}
