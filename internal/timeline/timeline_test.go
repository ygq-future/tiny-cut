package timeline

import (
	"slices"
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

func TestTimeline_TrimLeftAndRight(t *testing.T) {
	tl := New()
	clips := tl.Append(
		ClipInput{AssetID: "a1", Name: "c1.mp4", SourceDuration: 10 * time.Second},
		ClipInput{AssetID: "a2", Name: "c2.mp4", SourceDuration: 5 * time.Second},
	)
	c1ID := clips[0].ID

	// TrimLeft inward by 2s -> SourceIn=2s, gapless reflow pulls c2 to start at 8s.
	updated, ok := tl.TrimLeft(c1ID, 2*time.Second)
	if !ok || updated.SourceIn != 2*time.Second || updated.Duration() != 8*time.Second {
		t.Fatalf("unexpected TrimLeft result: %+v ok=%v", updated, ok)
	}
	all := tl.Clips()
	if all[1].TimelineStart != 8*time.Second || tl.TotalDuration() != 13*time.Second {
		t.Fatalf("expected gapless reflow after TrimLeft, got c2Start=%v total=%v", all[1].TimelineStart, tl.TotalDuration())
	}

	// TrimLeft past SourceOut - MinClipDuration clamps to 9.9s.
	updated, ok = tl.TrimLeft(c1ID, 20*time.Second)
	if !ok || updated.SourceIn != 10*time.Second-MinClipDuration || updated.Duration() != MinClipDuration {
		t.Fatalf("expected TrimLeft clamp to MinClipDuration, got %+v ok=%v", updated, ok)
	}

	// No-op when clamping produces same SourceIn.
	if _, ok := tl.TrimLeft(c1ID, 15*time.Second); ok {
		t.Fatal("expected unchanged TrimLeft to return false")
	}

	// Non-destructive outward restore to 0.
	updated, ok = tl.TrimLeft(c1ID, -5*time.Second)
	if !ok || updated.SourceIn != 0 || updated.Duration() != 10*time.Second {
		t.Fatalf("expected TrimLeft outward restore to 0, got %+v ok=%v", updated, ok)
	}

	// TrimRight inward to 6s, then clamp to MinClipDuration, then outward restore to 10s.
	updated, ok = tl.TrimRight(c1ID, 6*time.Second)
	if !ok || updated.SourceOut != 6*time.Second || tl.TotalDuration() != 11*time.Second {
		t.Fatalf("unexpected TrimRight result: %+v ok=%v total=%v", updated, ok, tl.TotalDuration())
	}
	updated, ok = tl.TrimRight(c1ID, 10*time.Millisecond)
	if !ok || updated.SourceOut != MinClipDuration {
		t.Fatalf("expected TrimRight clamp to MinClipDuration, got %+v ok=%v", updated, ok)
	}
	updated, ok = tl.TrimRight(c1ID, 99*time.Second)
	if !ok || updated.SourceOut != 10*time.Second || tl.TotalDuration() != 15*time.Second {
		t.Fatalf("expected TrimRight outward restore to SourceDuration, got %+v ok=%v", updated, ok)
	}
}

func TestTimeline_SplitAtAndPlayhead(t *testing.T) {
	tl := New()
	clips := tl.Append(
		ClipInput{AssetID: "a1", Name: "one.mp4", SourceDuration: 10 * time.Second, SourceIn: 2 * time.Second, SourceOut: 8 * time.Second},
	)
	origID := clips[0].ID

	// Boundary & too-close splits fail.
	if tl.CanSplitAt(0) || tl.CanSplitAt(6*time.Second) || tl.CanSplitAt(50*time.Millisecond) || tl.CanSplitAt(6*time.Second-50*time.Millisecond) {
		t.Fatal("expected boundary/sub-minDuration split checks to be false")
	}
	if _, _, ok := tl.SplitAt(50 * time.Millisecond); ok {
		t.Fatal("expected SplitAt too close to start to fail")
	}

	// Valid split at playhead = 2.5s (source 4.5s).
	tl.SetPlayhead(2500 * time.Millisecond)
	if !tl.CanSplitAt(2500 * time.Millisecond) {
		t.Fatal("expected CanSplitAt(2.5s) to be true")
	}
	left, right, ok := tl.SplitAtPlayhead()
	if !ok {
		t.Fatal("expected SplitAtPlayhead to succeed")
	}
	if left.ID != origID || right.ID == origID || right.ID == "" {
		t.Fatalf("unexpected split IDs: left=%q right=%q", left.ID, right.ID)
	}
	if left.SourceIn != 2*time.Second || left.SourceOut != 4500*time.Millisecond || left.TimelineStart != 0 || left.TimelineEnd != 2500*time.Millisecond {
		t.Fatalf("unexpected left clip: %+v", left)
	}
	if right.SourceIn != 4500*time.Millisecond || right.SourceOut != 8*time.Second || right.TimelineStart != 2500*time.Millisecond || right.TimelineEnd != 6*time.Second {
		t.Fatalf("unexpected right clip: %+v", right)
	}
	if sel := tl.SelectedClipIDs(); !slices.Equal(sel, []string{right.ID}) {
		t.Fatalf("expected right clip %q selected after split, got %v", right.ID, sel)
	}
	if tl.Playhead() != 2500*time.Millisecond {
		t.Fatalf("expected playhead preserved at 2.5s, got %v", tl.Playhead())
	}
}

func TestTimeline_RippleTrimLeftAndRight(t *testing.T) {
	tl := New()
	clips := tl.Append(
		ClipInput{AssetID: "a1", Name: "c1.mp4", SourceDuration: 4 * time.Second},
		ClipInput{AssetID: "a2", Name: "c2.mp4", SourceDuration: 10 * time.Second},
	)
	c2ID := clips[1].ID

	// RippleTrimLeft (Q) at 7s (3s into c2): c2.SourceIn becomes 3s, playhead stays on cut frame (4s).
	tl.SetPlayhead(7 * time.Second)
	if !tl.CanRippleTrimLeftAt(7 * time.Second) {
		t.Fatal("expected CanRippleTrimLeftAt(7s) to be true")
	}
	trimmed, ok := tl.RippleTrimLeftAtPlayhead()
	if !ok || trimmed.ID != c2ID || trimmed.SourceIn != 3*time.Second || trimmed.TimelineStart != 4*time.Second || trimmed.TimelineEnd != 11*time.Second {
		t.Fatalf("unexpected RippleTrimLeft result: %+v ok=%v", trimmed, ok)
	}
	if tl.Playhead() != 4*time.Second {
		t.Fatalf("expected playhead at cut frame 4s, got %v", tl.Playhead())
	}
	if sel := tl.SelectedClipIDs(); !slices.Equal(sel, []string{c2ID}) {
		t.Fatalf("expected c2 selected, got %v", sel)
	}

	// RippleTrimRight (W) at 8s (4s into c2 -> SourceOut = 3s+4s = 7s), playhead at new TimelineEnd (8s).
	tl.SetPlayhead(8 * time.Second)
	if !tl.CanRippleTrimRightAt(8 * time.Second) {
		t.Fatal("expected CanRippleTrimRightAt(8s) to be true")
	}
	trimmed, ok = tl.RippleTrimRightAtPlayhead()
	if !ok || trimmed.SourceOut != 7*time.Second || trimmed.TimelineEnd != 8*time.Second || tl.TotalDuration() != 8*time.Second {
		t.Fatalf("unexpected RippleTrimRight result: %+v ok=%v total=%v", trimmed, ok, tl.TotalDuration())
	}
	if tl.Playhead() != 8*time.Second {
		t.Fatalf("expected playhead at new end 8s, got %v", tl.Playhead())
	}

	// Clamping to MinClipDuration when ripple-trimming near end.
	tl.SetPlayhead(7950 * time.Millisecond)
	trimmed, ok = tl.RippleTrimLeftAtPlayhead()
	if !ok || trimmed.Duration() != MinClipDuration {
		t.Fatalf("expected RippleTrimLeft clamp to MinClipDuration, got %+v ok=%v", trimmed, ok)
	}
	// Further RippleTrimLeft at same duration is a no-op.
	if tl.CanRippleTrimLeftAt(trimmed.TimelineStart + 10*time.Millisecond) {
		t.Fatal("expected CanRippleTrimLeftAt at MinClipDuration to be false")
	}
}

func TestTimeline_RemoveClipsDeleteSelectedAndMove(t *testing.T) {
	tl := New()
	clips := tl.Append(
		ClipInput{AssetID: "a1", Name: "1.mp4", SourceDuration: 2 * time.Second},
		ClipInput{AssetID: "a2", Name: "2.mp4", SourceDuration: 3 * time.Second},
		ClipInput{AssetID: "a3", Name: "3.mp4", SourceDuration: 4 * time.Second},
	)
	id1, id2, id3 := clips[0].ID, clips[1].ID, clips[2].ID

	// Adjacent slots are no-ops.
	if tl.MoveClipToSlot(id1, 0) || tl.MoveClipToSlot(id1, 1) {
		t.Fatal("expected adjacent slot moves to return false")
	}
	// Move id1 to end (slot 3 -> destIndex 2).
	if !tl.MoveClipToSlot(id1, 3) {
		t.Fatal("expected MoveClipToSlot(id1, 3) to succeed")
	}
	got := tl.Clips()
	if got[0].ID != id2 || got[1].ID != id3 || got[2].ID != id1 {
		t.Fatalf("unexpected order after MoveClipToSlot: %v, %v, %v", got[0].ID, got[1].ID, got[2].ID)
	}
	if got[0].TimelineStart != 0 || got[1].TimelineStart != 3*time.Second || got[2].TimelineStart != 7*time.Second {
		t.Fatalf("expected gapless reflow after move, got %+v", got)
	}

	// MoveClip id1 back to start (0).
	if !tl.MoveClip(id1, 0) {
		t.Fatal("expected MoveClip(id1, 0) to succeed")
	}
	if tl.MoveClip(id1, 0) {
		t.Fatal("expected MoveClip to same index to return false")
	}

	// DeleteSelected & RemoveClips.
	tl.SelectClip(id2, false)
	if removed := tl.DeleteSelected(); removed != 1 {
		t.Fatalf("expected DeleteSelected=1, got %d", removed)
	}
	if len(tl.SelectedClipIDs()) != 0 || tl.ClipCount() != 2 || tl.TotalDuration() != 6*time.Second {
		t.Fatalf("unexpected state after DeleteSelected: count=%d total=%v", tl.ClipCount(), tl.TotalDuration())
	}
	if removed := tl.RemoveClips([]string{id3}); removed != 1 || tl.ClipCount() != 1 {
		t.Fatalf("expected RemoveClips=1, got %d", removed)
	}
}

func TestTimeline_SnapshotRestoreAndPreferredClip(t *testing.T) {
	tl := New()
	clips := tl.Append(
		ClipInput{AssetID: "a1", Name: "first.mp4", SourceDuration: 3 * time.Second},
		ClipInput{AssetID: "a1", Name: "second.mp4", SourceDuration: 4 * time.Second},
	)
	tl.SelectClip(clips[1].ID, false)
	tl.SetPlayhead(5 * time.Second)

	if first, ok := tl.FirstClipForAsset("a1"); !ok || first.ID != clips[0].ID {
		t.Fatalf("expected FirstClipForAsset=%q, got %+v ok=%v", clips[0].ID, first, ok)
	}
	if pref, ok := tl.PreferredClipForAsset("a1"); !ok || pref.ID != clips[1].ID {
		t.Fatalf("expected PreferredClipForAsset=%q (selected), got %+v ok=%v", clips[1].ID, pref, ok)
	}

	snap := tl.Snapshot()
	tl.RemoveClips([]string{clips[0].ID, clips[1].ID})
	if tl.ClipCount() != 0 {
		t.Fatal("expected empty timeline after removing all clips")
	}

	// Restore into a fresh timeline to verify nextSeq advances past restored clip IDs.
	tl2 := New()
	tl2.Restore(snap)
	if tl2.ClipCount() != 2 || tl2.Playhead() != 5*time.Second {
		t.Fatalf("unexpected restored state: count=%d playhead=%v", tl2.ClipCount(), tl2.Playhead())
	}
	if sel := tl2.SelectedClipIDs(); !slices.Equal(sel, []string{clips[1].ID}) {
		t.Fatalf("expected restored selection [%q], got %v", clips[1].ID, sel)
	}
	added := tl2.Append(ClipInput{AssetID: "a2", Name: "third.mp4", SourceDuration: 2 * time.Second})
	if added[0].ID == clips[0].ID || added[0].ID == clips[1].ID {
		t.Fatalf("expected non-colliding ID after Restore, got %q", added[0].ID)
	}
}

func TestFormatTrimDelta(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want string
	}{
		{0, "+0.00s"},
		{-1 * time.Millisecond, "+0.00s"},
		{2100 * time.Millisecond, "+2.10s"},
		{-1500 * time.Millisecond, "-1.50s"},
	}
	for _, tc := range cases {
		if got := FormatTrimDelta(tc.in); got != tc.want {
			t.Fatalf("FormatTrimDelta(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestHistory_Bounded100StepsAndBranchClear(t *testing.T) {
	h := NewHistory[int](0) // defaults to DefaultHistoryLimit (100)
	for i := 1; i <= 105; i++ {
		h.Push(i)
	}
	if h.UndoLen() != DefaultHistoryLimit || !h.CanUndo() || h.CanRedo() {
		t.Fatalf("unexpected history len: undo=%d redo=%d", h.UndoLen(), h.RedoLen())
	}

	// Undo twice: 105, 104.
	if v, ok := h.Undo(); !ok || v != 105 {
		t.Fatalf("expected first Undo=105, got %d ok=%v", v, ok)
	}
	if v, ok := h.Undo(); !ok || v != 104 {
		t.Fatalf("expected second Undo=104, got %d ok=%v", v, ok)
	}
	if h.RedoLen() != 2 || !h.CanRedo() {
		t.Fatalf("expected RedoLen=2, got %d", h.RedoLen())
	}

	// Redo once: 104.
	if v, ok := h.Redo(); !ok || v != 104 {
		t.Fatalf("expected Redo=104, got %d ok=%v", v, ok)
	}

	// New Push clears redo branch.
	h.Push(999)
	if h.CanRedo() || h.RedoLen() != 0 {
		t.Fatal("expected Push to clear redo stack")
	}

	// Drain undo stack and verify oldest retained was 6 (1..5 evicted).
	var oldest int
	for h.CanUndo() {
		oldest, _ = h.Undo()
	}
	if oldest != 6 {
		t.Fatalf("expected oldest retained entry to be 6, got %d", oldest)
	}
	if _, ok := h.Undo(); ok {
		t.Fatal("expected empty Undo to return false")
	}
	h.Clear()
	if h.CanUndo() || h.CanRedo() {
		t.Fatal("expected Clear to empty undo and redo stacks")
	}
}

func TestTimeline_SelectAllAndSelectRange(t *testing.T) {
	tl := New()
	if got := tl.SelectAll(); got != 0 {
		t.Fatalf("expected SelectAll on empty timeline to return 0, got %d", got)
	}

	clips := tl.Append(
		ClipInput{AssetID: "a1", Name: "c1", SourceDuration: 4 * time.Second},
		ClipInput{AssetID: "a2", Name: "c2", SourceDuration: 4 * time.Second},
		ClipInput{AssetID: "a3", Name: "c3", SourceDuration: 4 * time.Second},
		ClipInput{AssetID: "a4", Name: "c4", SourceDuration: 4 * time.Second},
	)
	if len(clips) != 4 {
		t.Fatalf("expected 4 clips, got %d", len(clips))
	}

	// SelectAll selects all clips in timeline order.
	if got := tl.SelectAll(); got != 4 {
		t.Fatalf("expected SelectAll to return 4, got %d", got)
	}
	wantAll := []string{clips[0].ID, clips[1].ID, clips[2].ID, clips[3].ID}
	if got := tl.SelectedClipIDs(); !slices.Equal(got, wantAll) {
		t.Fatalf("SelectedClipIDs() = %v, want %v", got, wantAll)
	}

	// Forward SelectRange (non-additive): [1..3].
	if !tl.SelectRange(clips[1].ID, clips[3].ID, false) {
		t.Fatal("expected forward SelectRange to succeed")
	}
	want13 := []string{clips[1].ID, clips[2].ID, clips[3].ID}
	if got := tl.SelectedClipIDs(); !slices.Equal(got, want13) {
		t.Fatalf("forward SelectRange = %v, want %v", got, want13)
	}

	// Reverse SelectRange from same anchor (non-additive): [0..1].
	if !tl.SelectRange(clips[1].ID, clips[0].ID, false) {
		t.Fatal("expected reverse SelectRange to succeed")
	}
	want01 := []string{clips[0].ID, clips[1].ID}
	if got := tl.SelectedClipIDs(); !slices.Equal(got, want01) {
		t.Fatalf("reverse SelectRange = %v, want %v", got, want01)
	}

	// Additive SelectRange: keep [0..1] and add [2..3].
	if !tl.SelectRange(clips[2].ID, clips[3].ID, true) {
		t.Fatal("expected additive SelectRange to succeed")
	}
	if got := tl.SelectedClipIDs(); !slices.Equal(got, wantAll) {
		t.Fatalf("additive SelectRange = %v, want %v", got, wantAll)
	}

	// Missing anchor falls back to selecting target alone; missing target returns false.
	if !tl.SelectRange("missing-anchor", clips[2].ID, false) {
		t.Fatal("expected missing anchor SelectRange to fall back to target")
	}
	if got := tl.SelectedClipIDs(); !slices.Equal(got, []string{clips[2].ID}) {
		t.Fatalf("missing anchor SelectRange = %v, want [%s]", got, clips[2].ID)
	}
	if tl.SelectRange(clips[0].ID, "missing-target", false) {
		t.Fatal("expected missing target SelectRange to return false")
	}
}

func TestTimeline_RenameAndSyncAssetDuration(t *testing.T) {
	tl := New()
	tl.Append(
		ClipInput{AssetID: "asset-1", Name: "old.mp4", SourceDuration: 10 * time.Second, SourceIn: 1 * time.Second, SourceOut: 9 * time.Second},
		ClipInput{AssetID: "asset-2", Name: "keep.mp4", SourceDuration: 5 * time.Second, SourceIn: 0, SourceOut: 5 * time.Second},
	)

	if n := tl.RenameAssetClips("asset-1", "new.mp4"); n != 1 {
		t.Fatalf("expected 1 renamed clip, got %d", n)
	}
	if clips := tl.Clips(); clips[0].Name != "new.mp4" || clips[1].Name != "keep.mp4" {
		t.Fatalf("unexpected clip names after rename: %+v", clips)
	}

	if !tl.SyncAssetDuration("asset-1", 6*time.Second) {
		t.Fatal("expected SyncAssetDuration to clamp out point and return true")
	}
	clips := tl.Clips()
	if clips[0].SourceDuration != 6*time.Second || clips[0].SourceOut != 6*time.Second || clips[0].TimelineEnd != 5*time.Second {
		t.Fatalf("unexpected synced clip timings: %+v", clips[0])
	}
	if clips[1].TimelineStart != 5*time.Second || clips[1].TimelineEnd != 10*time.Second {
		t.Fatalf("expected following clip reflowed to [5s, 10s], got %+v", clips[1])
	}
	if tl.SyncAssetDuration("asset-1", 6*time.Second) {
		t.Fatal("expected no-op SyncAssetDuration to return false")
	}
}

func TestTimeline_SplitPointsAndDeleteSpecificSplitPoint(t *testing.T) {
	tl := New()
	tl.Append(
		ClipInput{AssetID: "a1", Name: "one.mp4", SourceDuration: 15 * time.Second},
		ClipInput{AssetID: "a2", Name: "two.mp4", SourceDuration: 5 * time.Second},
	)
	// Boundary between different assets is not a split point.
	if pts := tl.SplitPoints(); len(pts) != 0 {
		t.Fatalf("expected 0 split points between distinct assets, got %+v", pts)
	}
	if tl.CanDeleteSplitAt(15 * time.Second) {
		t.Fatal("expected different-asset seam at 15s not to be deletable")
	}

	// Split a1 at 4s, 9s, and 12s -> 4 clips from a1 ([0..4], [4..9], [9..12], [12..15]) + a2 ([15..20]).
	if _, _, ok := tl.SplitAt(4 * time.Second); !ok {
		t.Fatal("split at 4s failed")
	}
	if _, _, ok := tl.SplitAt(9 * time.Second); !ok {
		t.Fatal("split at 9s failed")
	}
	if _, _, ok := tl.SplitAt(12 * time.Second); !ok {
		t.Fatal("split at 12s failed")
	}

	pts := tl.SplitPoints()
	if len(pts) != 3 {
		t.Fatalf("expected 3 split points, got %d (%+v)", len(pts), pts)
	}
	if pts[0].Time != 4*time.Second || pts[1].Time != 9*time.Second || pts[2].Time != 12*time.Second {
		t.Fatalf("unexpected split point timestamps: %+v", pts)
	}

	// Delete ONLY the middle split point (at 9s) by clip pair IDs; keep 4s and 12s intact.
	tl.SelectClip(pts[1].RightClipID, false)
	merged, ok := tl.DeleteSplitPoint(pts[1].LeftClipID, pts[1].RightClipID)
	if !ok {
		t.Fatal("expected DeleteSplitPoint for 9s seam to succeed")
	}
	if merged.ID != pts[1].LeftClipID || merged.SourceIn != 4*time.Second || merged.SourceOut != 12*time.Second {
		t.Fatalf("unexpected merged clip: %+v", merged)
	}
	if sel := tl.SelectedClipIDs(); !slices.Equal(sel, []string{merged.ID}) {
		t.Fatalf("expected selection to migrate to merged clip %q, got %v", merged.ID, sel)
	}
	if tl.TotalDuration() != 20*time.Second {
		t.Fatalf("expected total duration preserved at 20s, got %v", tl.TotalDuration())
	}
	ptsAfter := tl.SplitPoints()
	if len(ptsAfter) != 2 || ptsAfter[0].Time != 4*time.Second || ptsAfter[1].Time != 12*time.Second {
		t.Fatalf("expected remaining split points at 4s and 12s, got %+v", ptsAfter)
	}

	// Delete split point at playhead (12s) via DeleteSplitAtPlayhead.
	tl.SetPlayhead(12 * time.Second)
	if !tl.CanDeleteSplitAt(12 * time.Second) {
		t.Fatal("expected CanDeleteSplitAt(12s) to be true")
	}
	merged2, ok := tl.DeleteSplitAtPlayhead()
	if !ok || merged2.SourceIn != 4*time.Second || merged2.SourceOut != 15*time.Second {
		t.Fatalf("expected DeleteSplitAtPlayhead to merge [4..15], got %+v ok=%v", merged2, ok)
	}
	if tl.Playhead() != 12*time.Second {
		t.Fatalf("expected playhead preserved at 12s, got %v", tl.Playhead())
	}

	// Trimming a gap between two parts of the same asset makes the seam non-joinable.
	clips := tl.Clips()
	if _, ok := tl.TrimRight(clips[0].ID, 3*time.Second); !ok {
		t.Fatal("expected TrimRight on left clip to succeed")
	}
	if ptsTrim := tl.SplitPoints(); len(ptsTrim) != 0 {
		t.Fatalf("expected trimmed gap seam not to be joinable, got %+v", ptsTrim)
	}
	if _, ok := tl.DeleteSplitPoint(clips[0].ID, clips[1].ID); ok {
		t.Fatal("expected DeleteSplitPoint on non-contiguous source seam to fail")
	}
}
