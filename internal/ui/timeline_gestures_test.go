package ui

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
)

func setupStandaloneTimelineForGestures(t *testing.T, specs map[string]media.ProbeResult) (*TimelineState, *media.Pool) {
	t.Helper()
	dir := t.TempDir()
	cacheDir := filepath.Join(dir, "cache")
	pool := media.NewPool(media.PoolOptions{
		CacheDir:    cacheDir,
		Workers:     2,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, filePath string) (media.ProbeResult, error) {
			if res, ok := specs[filepath.Base(filePath)]; ok {
				return res, nil
			}
			return media.ProbeResult{Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative}, nil
		},
		ThumbFunc: stubThumbFunc,
	})
	t.Cleanup(pool.Close)

	paths := make([]string, 0, len(specs))
	for name := range specs {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("fake"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		paths = append(paths, p)
	}
	res := pool.AddPaths(paths)
	if len(res.AddedIDs) != len(specs) {
		t.Fatalf("expected %d added assets, got %d", len(specs), len(res.AddedIDs))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatalf("pool.WaitIdle: %v", err)
	}

	tl := NewTimelineState(TimelineConfig{
		Pool:             pool,
		CacheDir:         cacheDir,
		FilmstripExtract: stubFilmstripExtract,
		WaveformExtract:  stubWaveformExtract,
	})
	t.Cleanup(tl.Close)
	tl.setViewportWidth(1000)
	tl.setCanvasLayout(mygoui.Rect{W: 1000, H: 140}, 60, 56)
	return tl, pool
}

func TestTimelineGestures_TrimLeftRightCommitUndoAndCancel(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
		"b.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
	}
	tl, pool := setupStandaloneTimelineForGestures(t, specs)
	var previewStarts, previewMoves, previewEnds, clipChanges int
	tl.onTrimPreviewStart = func(_ string, _ time.Duration, _ time.Time) { previewStarts++ }
	tl.onTrimPreviewMove = func(_ string, _ time.Duration, _ time.Time) { previewMoves++ }
	tl.onTrimPreviewEnd = func(_ time.Time) { previewEnds++ }
	tl.onClipsChanged = func() { clipChanges++ }

	tl.AppendAsset(assetIDByBaseName(pool, "a.mp4"))
	tl.AppendAsset(assetIDByBaseName(pool, "b.mp4"))
	clipChanges = 0

	vp := tl.DisplayViewport()
	laneTop, clipH := tl.laneGeometry(vp.Width)
	midY := float64(laneTop + clipH*0.5)
	bLeftX := vp.TimeToX(10*time.Second) + 2
	dx2s := 2.0 * timeline.ClampPPS(vp.PixelsPerSecond)
	t0 := time.Unix(100, 0)

	// 1. Left-edge trim drag + commit
	if !tl.handleCanvasPointerDown(bLeftX, midY, 0, 1, 0, t0, false) {
		t.Fatal("expected pointer down on left trim edge to be handled")
	}
	if tl.canvasCursorShape() != mygoui.CursorResizeEW {
		t.Fatalf("expected ResizeEW cursor during trim, got %v", tl.canvasCursorShape())
	}
	tl.handleCanvasPointerMove(bLeftX+dx2s, midY, 0, t0.Add(16*time.Millisecond), false)
	hud := tl.TrimHUD()
	if !hud.Active || hud.IsRight || hud.SourceTime != 2*time.Second || hud.Delta != 2*time.Second {
		t.Fatalf("unexpected left-trim HUD: %+v", hud)
	}
	clips := tl.Clips()
	if clips[1].TimelineStart != 10*time.Second || clips[1].TimelineEnd != 18*time.Second {
		t.Fatalf("expected magnetic trim to 10..18s, got %+v", clips[1])
	}
	tl.handleCanvasPointerUp(bLeftX+dx2s, false, t0.Add(32*time.Millisecond), false)
	if tl.TrimHUD().Active || previewStarts != 1 || previewMoves == 0 || previewEnds != 1 || clipChanges == 0 {
		t.Fatalf("unexpected trim end state: hud=%+v starts=%d moves=%d ends=%d changes=%d", tl.TrimHUD(), previewStarts, previewMoves, previewEnds, clipChanges)
	}
	if !tl.CanUndo() {
		t.Fatal("expected trim commit to push undo entry")
	}

	// Undo restores 20s duration, Redo re-applies 18s duration.
	if !tl.Undo(t0.Add(50*time.Millisecond), false) || tl.TotalDuration() != 20*time.Second {
		t.Fatalf("expected undo to restore 20s total, got %v", tl.TotalDuration())
	}
	if !tl.Redo(t0.Add(60*time.Millisecond), false) || tl.TotalDuration() != 18*time.Second {
		t.Fatalf("expected redo to restore 18s total, got %v", tl.TotalDuration())
	}

	// 2. Right-edge trim drag canceled via Escape restores state and calls onTrimPreviewEnd.
	vp = tl.DisplayViewport()
	bRightX := vp.TimeToX(18*time.Second) - 2
	if !tl.handleCanvasPointerDown(bRightX, midY, 0, 1, 0, t0.Add(80*time.Millisecond), false) {
		t.Fatal("expected pointer down on right trim edge to be handled")
	}
	tl.handleCanvasPointerMove(bRightX-dx2s, midY, 0, t0.Add(90*time.Millisecond), false)
	if tl.TotalDuration() >= 18*time.Second {
		t.Fatalf("expected live right trim to shrink total duration below 18s, got %v", tl.TotalDuration())
	}
	if !tl.cancelActiveGesture(t0.Add(100*time.Millisecond), false) {
		t.Fatal("expected cancelActiveGesture to cancel active trim")
	}
	if tl.TotalDuration() != 18*time.Second || tl.TrimHUD().Active || previewEnds != 2 {
		t.Fatalf("expected Escape cancel to restore 18s and fire onTrimPreviewEnd, total=%v ends=%d", tl.TotalDuration(), previewEnds)
	}

	// 3. PointerUp with canceled=true also restores beforeSnap.
	bRightX = tl.DisplayViewport().TimeToX(18*time.Second) - 2
	tl.handleCanvasPointerDown(bRightX, midY, 0, 1, 0, t0.Add(120*time.Millisecond), false)
	tl.handleCanvasPointerMove(bRightX-dx2s, midY, 0, t0.Add(130*time.Millisecond), false)
	tl.handleCanvasPointerUp(bRightX-dx2s, true, t0.Add(140*time.Millisecond), false)
	if tl.TotalDuration() != 18*time.Second || previewEnds != 3 {
		t.Fatalf("expected canceled pointer up to restore 18s and fire end callback, total=%v ends=%d", tl.TotalDuration(), previewEnds)
	}
}

func TestTimelineGestures_ReorderDragThresholdCommitAndCancel(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
		"b.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
	}
	tl, pool := setupStandaloneTimelineForGestures(t, specs)
	var scrubEnds int
	tl.onScrubEnd = func(_ time.Duration, _ time.Time) { scrubEnds++ }

	tl.AppendAsset(assetIDByBaseName(pool, "a.mp4"))
	tl.AppendAsset(assetIDByBaseName(pool, "b.mp4"))

	vp := tl.DisplayViewport()
	laneTop, clipH := tl.laneGeometry(vp.Width)
	midY := float64(laneTop + clipH*0.5)
	aMidX := vp.TimeToX(5 * time.Second)
	bMidX := vp.TimeToX(15 * time.Second)
	t0 := time.Unix(200, 0)

	// Sub-threshold click stays pending and scrubs playhead on release.
	tl.handleCanvasPointerDown(aMidX, midY, 0, 1, 0, t0, false)
	tl.handleCanvasPointerMove(aMidX+1.5, midY, 0, t0.Add(10*time.Millisecond), false)
	if tl.canvasCursorShape() == mygoui.CursorGrabbing {
		t.Fatal("did not expect active reorder before drag threshold")
	}
	tl.handleCanvasPointerUp(aMidX+1.5, false, t0.Add(20*time.Millisecond), false)
	if scrubEnds != 1 || math.Abs(tl.Playhead().Seconds()-5.0) > 0.2 {
		t.Fatalf("expected click-to-scrub around 5s, playhead=%v scrubEnds=%d", tl.Playhead(), scrubEnds)
	}

	// Reorder drag past threshold -> cancel with Escape preserves [a, b].
	tl.handleCanvasPointerDown(aMidX, midY, 0, 1, 0, t0.Add(30*time.Millisecond), false)
	tl.handleCanvasPointerMove(bMidX+30, midY, 0, t0.Add(40*time.Millisecond), false)
	if tl.canvasCursorShape() != mygoui.CursorGrabbing {
		t.Fatalf("expected Grabbing cursor during active reorder, got %v", tl.canvasCursorShape())
	}
	if !tl.cancelActiveGesture(t0.Add(50*time.Millisecond), false) {
		t.Fatal("expected Escape to cancel active reorder")
	}
	clips := tl.Clips()
	if clips[0].Name != "a.mp4" || clips[1].Name != "b.mp4" {
		t.Fatalf("expected canceled reorder to keep order [a, b], got [%s, %s]", clips[0].Name, clips[1].Name)
	}

	// Reorder drag commit swaps [a, b] -> [b, a] with undo entry.
	undoBefore := tl.UndoLen()
	tl.handleCanvasPointerDown(aMidX, midY, 0, 1, 0, t0.Add(60*time.Millisecond), false)
	tl.handleCanvasPointerMove(bMidX+30, midY, 0, t0.Add(70*time.Millisecond), false)
	tl.handleCanvasPointerUp(bMidX+30, false, t0.Add(80*time.Millisecond), false)
	clips = tl.Clips()
	if clips[0].Name != "b.mp4" || clips[1].Name != "a.mp4" || tl.UndoLen() != undoBefore+1 {
		t.Fatalf("expected committed reorder [b, a] with undo entry, got [%s, %s] undo=%d", clips[0].Name, clips[1].Name, tl.UndoLen())
	}
}

func TestTimelineGestures_ScrubAndEdgeAutoScroll(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"long.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 120 * time.Second, Health: media.HealthNative},
	}
	tl, pool := setupStandaloneTimelineForGestures(t, specs)
	var vpChanges int
	tl.onViewportChanged = func() { vpChanges++ }
	tl.AppendAsset(assetIDByBaseName(pool, "long.mp4"))

	t0 := time.Unix(300, 0)
	tl.ZoomByCenter(6.0, t0, false)
	tl.SetScrollX(0)
	vpChanges = 0

	vp := tl.DisplayViewport()
	if vp.MaxScrollX(tl.TotalDuration()) <= 100 {
		t.Fatalf("expected scrollable timeline, maxScroll=%v", vp.MaxScrollX(tl.TotalDuration()))
	}

	// Pointer down in ruler area (y=10) starts scrubbing without clearing selection.
	tl.handleCanvasPointerDown(vp.Width-8, 10, 0, 1, 0, t0, false)
	if !tl.stepScrubAutoScroll(t0.Add(16 * time.Millisecond)) {
		t.Fatal("expected first auto-scroll step to arm edge auto-scroll")
	}
	if !tl.stepScrubAutoScroll(t0.Add(48 * time.Millisecond)) {
		t.Fatal("expected second auto-scroll step to advance ScrollX")
	}
	if tl.DisplayViewport().ScrollX <= 0 || tl.Playhead() <= 0 {
		t.Fatalf("expected auto-scroll to advance scroll & playhead, scroll=%v playhead=%v", tl.DisplayViewport().ScrollX, tl.Playhead())
	}
	tl.handleCanvasPointerUp(vp.Width-8, false, t0.Add(64*time.Millisecond), false)
	if vpChanges == 0 {
		t.Fatal("expected scrub release after auto-scroll to fire onViewportChanged")
	}
}

func TestTimelineGestures_MediaDragOverDropAndClear(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 8 * time.Second, Health: media.HealthNative},
		"b.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 8 * time.Second, Health: media.HealthNative},
	}
	tl, pool := setupStandaloneTimelineForGestures(t, specs)
	var interactions int
	tl.onTrackInteracted = func() { interactions++ }

	idA := assetIDByBaseName(pool, "a.mp4")
	idB := assetIDByBaseName(pool, "b.mp4")
	tl.AppendAsset(idA)
	t0 := time.Unix(400, 0)

	clips := tl.Clips()
	vp := tl.DisplayViewport()
	tl.handleMediaDragOver(clips, vp, 4, true, t0, false)
	active, slot := tl.DragInsertPreview()
	if !active || slot.Index != 0 {
		t.Fatalf("expected drag insert preview at slot 0, got active=%v slot=%+v", active, slot)
	}

	if !tl.handleMediaDrop(clips, vp, []string{idB}, 4, true, t0.Add(16*time.Millisecond), false) {
		t.Fatal("expected handleMediaDrop to insert clip")
	}
	active, _ = tl.DragInsertPreview()
	if active || interactions != 1 {
		t.Fatalf("expected drag preview cleared and interaction recorded, active=%v interactions=%d", active, interactions)
	}
	clips = tl.Clips()
	if len(clips) != 2 || clips[0].Name != "b.mp4" || clips[1].Name != "a.mp4" {
		t.Fatalf("expected [b.mp4, a.mp4] after drop at index 0, got %+v", clips)
	}

	tl.handleMediaDragOver(clips, tl.DisplayViewport(), 10, true, t0.Add(30*time.Millisecond), false)
	tl.clearMediaDrag(t0.Add(40*time.Millisecond), false)
	if active, _ := tl.DragInsertPreview(); active {
		t.Fatal("expected clearMediaDrag to reset dragInsertActive")
	}
}

func TestTimelineGestures_ScrollbarDragAndWheelZoomScroll(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"long.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 60 * time.Second, Health: media.HealthNative},
	}
	tl, pool := setupStandaloneTimelineForGestures(t, specs)
	tl.AppendAsset(assetIDByBaseName(pool, "long.mp4"))

	t0 := time.Unix(500, 0)
	pps0 := tl.DisplayViewport().PixelsPerSecond
	tl.handleCanvasScroll(400, 0, -40, mygoui.Ctrl, t0, false)
	if tl.DisplayViewport().PixelsPerSecond <= pps0 {
		t.Fatalf("expected Ctrl+wheel up to zoom in, before=%v after=%v", pps0, tl.DisplayViewport().PixelsPerSecond)
	}

	tl.ZoomByCenter(4.0, t0, false)
	total := tl.TotalDuration()
	trackW := tl.DisplayViewport().Width
	if !tl.handleScrollbarPointerDown(trackW*0.8, trackW, 0, total) {
		t.Fatal("expected scrollbar pointer down to handle track jump & begin drag")
	}
	if !tl.isScrollbarDragging() || tl.DisplayViewport().ScrollX <= 0 {
		t.Fatalf("expected scrollbar dragging with positive scroll, dragging=%v scroll=%v", tl.isScrollbarDragging(), tl.DisplayViewport().ScrollX)
	}
	scrollAfterDown := tl.DisplayViewport().ScrollX
	tl.handleScrollbarPointerMove(trackW*0.95, trackW, total)
	if tl.DisplayViewport().ScrollX <= scrollAfterDown {
		t.Fatalf("expected scrollbar drag right to increase ScrollX (%v -> %v)", scrollAfterDown, tl.DisplayViewport().ScrollX)
	}
	if !tl.handleScrollbarPointerUp() || tl.isScrollbarDragging() {
		t.Fatal("expected scrollbar pointer up to finish dragging")
	}
}

func TestTimelineGestures_CommitEditTransactions(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
		"b.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
	}
	tl, pool := setupStandaloneTimelineForGestures(t, specs)
	idA := assetIDByBaseName(pool, "a.mp4")
	idB := assetIDByBaseName(pool, "b.mp4")

	if n := tl.InsertAssetsAt(0, []string{idA, idB}); n != 2 {
		t.Fatalf("expected InsertAssetsAt to insert 2 clips, got %d", n)
	}
	t0 := time.Unix(600, 0)
	clips := tl.Clips()
	if !tl.MoveClip(clips[0].ID, 1, t0, false) {
		t.Fatal("expected MoveClip to swap order")
	}
	if got := tl.Clips(); got[0].Name != "b.mp4" || got[1].Name != "a.mp4" {
		t.Fatalf("expected [b.mp4, a.mp4] after MoveClip, got %+v", got)
	}

	tl.SetPlayhead(3 * time.Second)
	if !tl.RippleTrimLeftAtPlayhead(t0, false) {
		t.Fatal("expected RippleTrimLeftAtPlayhead to trim b.mp4 head")
	}
	if n := tl.RemoveByAssetIDsNoHistory([]string{idA}, t0, false); n != 1 || tl.ClipCount() != 1 {
		t.Fatalf("expected RemoveByAssetIDsNoHistory to remove 1 clip leaving 1 clip, removed=%d count=%d", n, tl.ClipCount())
	}
	if n := tl.RemoveByAssetIDs([]string{idB}); n != 1 || tl.ClipCount() != 0 {
		t.Fatalf("expected RemoveByAssetIDs to remove remaining clip, removed=%d count=%d", n, tl.ClipCount())
	}
}
