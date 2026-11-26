package timeline

import (
	"testing"
	"time"
)

func TestTimeline_AppendInsertRemoveMagneticInvariants(t *testing.T) {
	tl := New()

	// Invalid inputs are ignored safely.
	if got := tl.Append(
		ClipInput{AssetID: "", Name: "empty.mp4", SourceDuration: 5 * time.Second},
		ClipInput{AssetID: "a0", Name: "zero.mp4", SourceDuration: 0},
		ClipInput{AssetID: "a0", Name: "badtrim.mp4", SourceDuration: 5 * time.Second, SourceIn: 4 * time.Second, SourceOut: 3 * time.Second},
	); len(got) != 0 || tl.ClipCount() != 0 {
		t.Fatalf("expected invalid clip inputs to be ignored, got %+v", got)
	}

	// Append two clips.
	appended := tl.Append(
		ClipInput{AssetID: "a1", Name: "one.mp4", SourceDuration: 10 * time.Second},
		ClipInput{AssetID: "a2", Name: "two.mp4", SourceDuration: 20 * time.Second, SourceIn: 2 * time.Second, SourceOut: 12 * time.Second},
	)
	if len(appended) != 2 {
		t.Fatalf("expected 2 appended clips, got %d", len(appended))
	}
	if tl.TotalDuration() != 20*time.Second {
		t.Fatalf("expected total duration 20s, got %v", tl.TotalDuration())
	}

	// Insert multi-clip batch at index 1 (middle), plus boundary clamp checks.
	inserted := tl.InsertAt(1,
		ClipInput{AssetID: "a3", Name: "three.mp4", SourceDuration: 5 * time.Second},
		ClipInput{AssetID: "a1", Name: "one_again.mp4", SourceDuration: 10 * time.Second, SourceIn: 1 * time.Second, SourceOut: 6 * time.Second},
	)
	if len(inserted) != 2 {
		t.Fatalf("expected 2 inserted clips, got %d", len(inserted))
	}

	clips := tl.Clips()
	if len(clips) != 4 {
		t.Fatalf("expected 4 clips, got %d", len(clips))
	}
	wantStarts := []time.Duration{0, 10 * time.Second, 15 * time.Second, 20 * time.Second}
	wantEnds := []time.Duration{10 * time.Second, 15 * time.Second, 20 * time.Second, 30 * time.Second}
	for i, c := range clips {
		if c.TimelineStart != wantStarts[i] || c.TimelineEnd != wantEnds[i] {
			t.Fatalf("clip[%d] gapless invariant broken: got [%v, %v], want [%v, %v]",
				i, c.TimelineStart, c.TimelineEnd, wantStarts[i], wantEnds[i])
		}
	}

	// Verify asset reference counts.
	refs := tl.AssetRefCounts()
	if refs["a1"] != 2 || refs["a2"] != 1 || refs["a3"] != 1 {
		t.Fatalf("unexpected asset ref counts: %+v", refs)
	}

	// Select a clip belonging to a1 and move playhead to end; removing a1 reflows track & clamps playhead.
	tl.SelectClip(clips[0].ID, false)
	tl.SetPlayhead(28 * time.Second)
	removed := tl.RemoveByAssetIDs([]string{"a1"})
	if removed != 2 {
		t.Fatalf("expected 2 clips removed for a1, got %d", removed)
	}
	if tl.TotalDuration() != 15*time.Second {
		t.Fatalf("expected total duration 15s after reflow, got %v", tl.TotalDuration())
	}
	if tl.Playhead() != 15*time.Second {
		t.Fatalf("expected playhead clamped to 15s, got %v", tl.Playhead())
	}
	if len(tl.SelectedClipIDs()) != 0 {
		t.Fatalf("expected removed clip selection cleared, got %v", tl.SelectedClipIDs())
	}
	remaining := tl.Clips()
	if remaining[0].TimelineStart != 0 || remaining[0].TimelineEnd != 5*time.Second ||
		remaining[1].TimelineStart != 5*time.Second || remaining[1].TimelineEnd != 15*time.Second {
		t.Fatalf("unexpected remaining clip bounds after remove: %+v", remaining)
	}
}

func TestTimeline_BidirectionalTimeMappingAndFormatting(t *testing.T) {
	tl := New()
	if _, ok := tl.MapTimelineToClip(0); ok {
		t.Fatal("expected empty timeline mapping to return false")
	}

	tl.Append(
		ClipInput{AssetID: "a1", Name: "first.mp4", SourceDuration: 15 * time.Second, SourceIn: 3 * time.Second, SourceOut: 11 * time.Second},  // 8s -> [0, 8s)
		ClipInput{AssetID: "a2", Name: "second.mp4", SourceDuration: 20 * time.Second, SourceIn: 5 * time.Second, SourceOut: 15 * time.Second}, // 10s -> [8s, 18s]
	)
	clips := tl.Clips()

	// Negative / start -> clip 0 at SourceIn.
	loc, ok := tl.MapTimelineToClip(-2 * time.Second)
	if !ok || loc.ClipIndex != 0 || loc.LocalOffset != 0 || loc.SourceTime != 3*time.Second {
		t.Fatalf("unexpected start mapping: %+v ok=%v", loc, ok)
	}

	// Interior of clip 0.
	loc, ok = tl.MapTimelineToClip(4500 * time.Millisecond)
	if !ok || loc.ClipIndex != 0 || loc.LocalOffset != 4500*time.Millisecond || loc.SourceTime != 7500*time.Millisecond {
		t.Fatalf("unexpected clip 0 interior mapping: %+v ok=%v", loc, ok)
	}

	// Exact boundary at 8s maps to clip 1 at its SourceIn (5s).
	loc, ok = tl.MapTimelineToClip(8 * time.Second)
	if !ok || loc.ClipIndex != 1 || loc.LocalOffset != 0 || loc.SourceTime != 5*time.Second {
		t.Fatalf("unexpected boundary mapping at 8s: %+v ok=%v", loc, ok)
	}

	// Past total maps to clip 1 end at SourceOut (15s).
	loc, ok = tl.MapTimelineToClip(99 * time.Second)
	if !ok || loc.ClipIndex != 1 || loc.LocalOffset != 10*time.Second || loc.SourceTime != 15*time.Second {
		t.Fatalf("unexpected end mapping: %+v ok=%v", loc, ok)
	}

	// Reverse mapping (clip source time -> timeline time, with clamping).
	if got, ok := tl.MapClipToTimeline(clips[1].ID, 9*time.Second); !ok || got != 12*time.Second {
		t.Fatalf("expected reverse map 9s -> 12s, got %v (ok=%v)", got, ok)
	}
	if got, ok := tl.MapClipToTimeline(clips[1].ID, 1*time.Second); !ok || got != 8*time.Second {
		t.Fatalf("expected clamped reverse map below SourceIn -> 8s, got %v (ok=%v)", got, ok)
	}
	if _, ok := tl.MapClipToTimeline("missing", 0); ok {
		t.Fatal("expected unknown clip ID reverse map to return false")
	}

	// Timecode and ruler label formatting.
	if got := FormatTimecode(83*time.Second + 154*time.Millisecond); got != "00:01:23.15" {
		t.Fatalf("unexpected FormatTimecode: %q", got)
	}
	if got := FormatRulerLabel(3665*time.Second, time.Minute); got != "01:01:05" {
		t.Fatalf("unexpected FormatRulerLabel >= 1h: %q", got)
	}
	if got := FormatRulerLabel(12500*time.Millisecond, 500*time.Millisecond); got != "00:12.5" {
		t.Fatalf("unexpected sub-second FormatRulerLabel: %q", got)
	}
}

func TestTimeline_StepPlayheadAndFrameDuration(t *testing.T) {
	if got := FrameDuration(30); got != 33333333*time.Nanosecond {
		t.Fatalf("FrameDuration(30) = %v, want 33.333333ms", got)
	}
	if got := FrameDuration(60); got != 16666667*time.Nanosecond {
		t.Fatalf("FrameDuration(60) = %v, want 16.666667ms", got)
	}
	if got := FrameDuration(0); got != time.Second/30 {
		t.Fatalf("FrameDuration(0) = %v, want 30fps fallback", got)
	}
	if got := FrameDuration(-24); got != time.Second/30 {
		t.Fatalf("FrameDuration(-24) = %v, want 30fps fallback", got)
	}

	tl := New()
	tl.Append(ClipInput{AssetID: "a1", Name: "one.mp4", SourceDuration: 10 * time.Second})
	if got := tl.StepPlayhead(5 * time.Second); got != 5*time.Second {
		t.Fatalf("StepPlayhead(+5s) = %v, want 5s", got)
	}
	if got := tl.StepPlayhead(20 * time.Second); got != 10*time.Second {
		t.Fatalf("StepPlayhead(+20s) = %v, want clamped 10s", got)
	}
	if got := tl.StepPlayhead(-30 * time.Second); got != 0 {
		t.Fatalf("StepPlayhead(-30s) = %v, want clamped 0", got)
	}
}
