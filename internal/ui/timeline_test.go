package ui

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/settings"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/theme"
)

func makeTestJPEGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: 120, G: 120, B: 124, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatalf("encode test jpeg: %v", err)
	}
	return buf.Bytes()
}

func assertGaplessClips(t *testing.T, clips []timeline.Clip, wantNames ...string) {
	t.Helper()
	if len(clips) != len(wantNames) {
		got := make([]string, len(clips))
		for i, c := range clips {
			got[i] = c.Name
		}
		t.Fatalf("clip count mismatch: got %d (%v), want %d (%v)", len(clips), got, len(wantNames), wantNames)
	}
	var cursor time.Duration
	for i, c := range clips {
		if c.Name != wantNames[i] {
			t.Fatalf("clip[%d] name = %q, want %q", i, c.Name, wantNames[i])
		}
		if c.TimelineStart != cursor {
			t.Fatalf("clip[%d] (%s) gap invariant broken: TimelineStart=%v, want %v", i, c.Name, c.TimelineStart, cursor)
		}
		dur := c.Duration()
		if dur <= 0 || c.TimelineEnd != cursor+dur {
			t.Fatalf("clip[%d] (%s) invalid TimelineEnd=%v for start=%v dur=%v", i, c.Name, c.TimelineEnd, cursor, dur)
		}
		cursor = c.TimelineEnd
	}
}

func TestTimelineUI_AddByPlusButtonDoubleClickAndDragInsert(t *testing.T) {
	srcDir := t.TempDir()
	pA := filepath.Join(srcDir, "a.mp4")
	pB := filepath.Join(srcDir, "b.mp4")
	pC := filepath.Join(srcDir, "c.mp4")
	for _, p := range []string{pA, pB, pC} {
		if err := os.WriteFile(p, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		CacheDir:    t.TempDir(),
		Workers:     2,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, filePath string) (media.ProbeResult, error) {
			dur := 10 * time.Second
			switch filepath.Base(filePath) {
			case "b.mp4":
				dur = 15 * time.Second
			case "c.mp4":
				dur = 8 * time.Second
			}
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, Duration: dur, Health: media.HealthNative,
			}, nil
		},
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})
	defer pool.Close()

	shell = NewShellState(ShellConfig{
		DataRoot:    t.TempDir(),
		CacheDir:    t.TempDir(),
		Initial:     settings.Default(),
		InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		Pool:        pool,
		OpenVideo:   stubPreviewOpener,
	})
	defer shell.Close()

	shell.MediaBin().ImportPaths([]string{pA, pB, pC}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	// 1. Click "+" button on a.mp4 (first "+" in tree belongs to first media card a.mp4).
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaBinAddToTimeline)); err != nil {
		t.Fatalf("click + on a.mp4 failed: %v", err)
	}
	assertGaplessClips(t, shell.Timeline().Clips(), "a.mp4")
	if !tester.HasText("×1") {
		t.Fatal("expected ×1 reference badge on a.mp4 after + append")
	}

	// 2. Double-click b.mp4 card to append to end of timeline.
	bRect, ok := tester.Find("b.mp4")
	if !ok {
		t.Fatal("expected b.mp4 card in media bin")
	}
	bx, by := bRect.X+10, bRect.Y+10
	tester.ClickAt(bx, by)
	tester.Advance(40 * time.Millisecond)
	tester.ClickAt(bx, by)
	tester.Frame()
	assertGaplessClips(t, shell.Timeline().Clips(), "a.mp4", "b.mp4")

	// 3. Drag c.mp4 from MediaBin onto the left edge of the timeline canvas -> insert at slot 0.
	fitRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyTimelineFitWindow))
	if !ok {
		t.Fatal("expected Fit button in timeline toolbar")
	}
	canvasLeftX := theme.Spacing.SidebarDefaultWidth + 24
	canvasMidY := fitRect.Y + fitRect.H + theme.Spacing.TimelineRulerHeight + 36

	cRect, ok := tester.Find("c.mp4")
	if !ok {
		t.Fatal("expected c.mp4 card in media bin")
	}
	tester.Press(cRect.X+10, cRect.Y+10)
	tester.Move(cRect.X+35, cRect.Y+10)
	tester.Move(canvasLeftX, canvasMidY)
	tester.Frame()

	active, slot := shell.Timeline().DragInsertPreview()
	if !active || slot.Index != 0 {
		t.Fatalf("expected active drag insertion preview at slot 0, got active=%v slot=%+v", active, slot)
	}

	tester.Release(canvasLeftX, canvasMidY)
	tester.Frame()
	assertGaplessClips(t, shell.Timeline().Clips(), "c.mp4", "a.mp4", "b.mp4")

	// 4. Multi-select a.mp4 + b.mp4 and drag onto timeline after c.mp4's midpoint (slot 1).
	if err := tester.Click("a.mp4"); err != nil {
		t.Fatal(err)
	}
	if err := tester.ClickWith(mygoui.Ctrl, "b.mp4"); err != nil {
		t.Fatal(err)
	}
	if got := len(shell.MediaBin().SelectedIDs()); got != 2 {
		t.Fatalf("expected 2 selected media assets, got %d", got)
	}

	vp := shell.Timeline().DisplayViewport()
	// c.mp4 is 8s at index 0 ([0, 8s]); midpoint of a.mp4 [8s, 18s] is 13s; target between c and a is ~8s.
	slot1WinX := theme.Spacing.SidebarDefaultWidth + float32(vp.TimeToX(8*time.Second))
	aRect, ok := tester.Find("a.mp4")
	if !ok {
		t.Fatal("expected a.mp4 card")
	}
	tester.Press(aRect.X+10, aRect.Y+10)
	tester.Move(aRect.X+35, aRect.Y+10)
	tester.Move(slot1WinX, canvasMidY)
	tester.Frame()
	tester.Release(slot1WinX, canvasMidY)
	tester.Frame()

	assertGaplessClips(t, shell.Timeline().Clips(), "c.mp4", "a.mp4", "b.mp4", "a.mp4", "b.mp4")
	if !tester.HasText("×2") {
		t.Fatal("expected ×2 reference badge after second insertion")
	}

	// 5. Removing referenced a.mp4 from MediaBin opens confirm modal and removes its timeline clips on confirm.
	if err := tester.Click("a.mp4"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaBinRemove)); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaConfirmRemoveAction)); err != nil {
		t.Fatal(err)
	}
	tester.Advance(theme.Motion.Standard * 2)
	tester.Frame()

	assertGaplessClips(t, shell.Timeline().Clips(), "c.mp4", "b.mp4", "b.mp4")
}

func TestTimelineUI_ZoomAnchorScrollFitAndPlayheadScrub(t *testing.T) {
	srcDir := t.TempDir()
	pLong := filepath.Join(srcDir, "hour_clip.mp4")
	if err := os.WriteFile(pLong, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}

	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		CacheDir:    t.TempDir(),
		Workers:     1,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, _ string) (media.ProbeResult, error) {
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, Duration: 5 * time.Minute, Health: media.HealthNative,
			}, nil
		},
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})
	defer pool.Close()

	shell = NewShellState(ShellConfig{
		DataRoot:    t.TempDir(),
		CacheDir:    t.TempDir(),
		Initial:     settings.Default(),
		InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		Pool:        pool,
		OpenVideo:   stubPreviewOpener,
	})
	defer shell.Close()

	shell.MediaBin().ImportPaths([]string{pLong}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	assetID := pool.Snapshot()[0].ID
	for range 12 {
		if !shell.Timeline().AppendAsset(assetID) {
			t.Fatal("failed to append 5m clip")
		}
	}
	if got := shell.Timeline().TotalDuration(); got != time.Hour {
		t.Fatalf("expected 1h total duration, got %v", got)
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// Fit 1-hour timeline to window via F key.
	tester.Key(0, mygoui.KeyF)
	tester.Advance(theme.Motion.Standard + 30*time.Millisecond)
	tester.Frame()

	vp := shell.Timeline().DisplayViewport()
	if vp.Width <= 0 {
		t.Fatalf("expected positive timeline viewport width, got %v", vp.Width)
	}
	if diff := math.Abs(vp.ContentWidth(time.Hour) - vp.Width); diff > 1.5 {
		t.Fatalf("expected Fit (F) to span viewport width %.2f, got contentW=%.2f", vp.Width, vp.ContentWidth(time.Hour))
	}
	if vp.ScrollX != 0 {
		t.Fatalf("expected ScrollX=0 after Fit, got %v", vp.ScrollX)
	}

	// Ctrl + Wheel zoom anchored under pointer X.
	fitRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyTimelineFitWindow))
	if !ok {
		t.Fatal("expected Fit button")
	}
	canvasLeftX := float32(1280) - float32(vp.Width)
	localAnchorX := vp.Width * 0.4
	winAnchorX := canvasLeftX + float32(localAnchorX)
	winCanvasY := fitRect.Y + fitRect.H + theme.Spacing.TimelineRulerHeight + 36
	anchorTimeBefore := vp.XToTime(localAnchorX)

	for range 3 {
		tester.HoldModifiers(mygoui.Ctrl)
		tester.Wheel(winAnchorX, winCanvasY, 0, -120)
	}
	tester.HoldModifiers(0)
	tester.Advance(theme.Motion.Fast + 30*time.Millisecond)
	tester.Frame()

	vpAfterZoom := shell.Timeline().DisplayViewport()
	if vpAfterZoom.PixelsPerSecond <= vp.PixelsPerSecond*1.5 {
		t.Fatalf("expected Ctrl+Wheel zoom-in to increase PPS substantially: before=%.4f after=%.4f",
			vp.PixelsPerSecond, vpAfterZoom.PixelsPerSecond)
	}
	anchorTimeAfter := vpAfterZoom.XToTime(localAnchorX)
	if drift := math.Abs(anchorTimeAfter.Seconds() - anchorTimeBefore.Seconds()); drift > 1.5 {
		t.Fatalf("expected Ctrl+Wheel zoom to stay anchored at %v, got %v (drift=%.2fs)",
			anchorTimeBefore, anchorTimeAfter, drift)
	}

	// Pinch zoom anchored under pointer.
	ppsBeforePinch := vpAfterZoom.PixelsPerSecond
	tester.Pinch(winAnchorX, winCanvasY, 1.5)
	tester.Frame()
	if gotPPS := shell.Timeline().DisplayViewport().PixelsPerSecond; gotPPS <= ppsBeforePinch {
		t.Fatalf("expected Pinch(1.5) to zoom in: before=%.4f after=%.4f", ppsBeforePinch, gotPPS)
	}

	// Plain wheel pans horizontally.
	scrollBefore := shell.Timeline().DisplayViewport().ScrollX
	tester.Wheel(winAnchorX, winCanvasY, 0, 140)
	tester.Frame()
	scrollAfter := shell.Timeline().DisplayViewport().ScrollX
	if scrollAfter <= scrollBefore {
		t.Fatalf("expected plain Wheel to pan right: before=%.2f after=%.2f", scrollBefore, scrollAfter)
	}

	// Scrub playhead via ruler press + drag.
	rulerY := fitRect.Y + fitRect.H + theme.Spacing.TimelineRulerHeight*0.5
	scrubStartX := theme.Spacing.SidebarDefaultWidth + 100
	scrubEndX := theme.Spacing.SidebarDefaultWidth + 400
	tester.Press(scrubStartX, rulerY)
	tester.Move(scrubEndX, rulerY)
	tester.Release(scrubEndX, rulerY)
	tester.Frame()

	playhead := shell.Timeline().Playhead()
	if playhead <= 0 {
		t.Fatalf("expected positive playhead after ruler scrub, got %v", playhead)
	}
	if !tester.HasText(timeline.FormatTimecode(playhead)) {
		t.Fatalf("expected toolbar to display tabular playhead timecode %s", timeline.FormatTimecode(playhead))
	}
	if !tester.HasText(i18n.Tf(i18n.LangZhCN, i18n.KeyPreviewTrackClip, "hour_clip.mp4")) {
		t.Fatalf("expected preview area to switch to timeline clip on track interaction; texts=%v", tester.Texts())
	}
}

func TestTimelineUI_AsyncFilmstripNonBlockingAndLongVideo60fps(t *testing.T) {
	srcDir := t.TempDir()
	pClip := filepath.Join(srcDir, "long_src.mp4")
	if err := os.WriteFile(pClip, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	jpegBytes := makeTestJPEGBytes(t, media.FilmstripFrameWidth*4, media.FilmstripFrameHeight)

	gate := make(chan struct{})
	var closeGateOnce sync.Once
	var extractCalls int
	var extractMu sync.Mutex

	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		CacheDir:    t.TempDir(),
		Workers:     1,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, _ string) (media.ProbeResult, error) {
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, Duration: 75 * time.Second, Health: media.HealthNative,
			}, nil
		},
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})
	defer pool.Close()

	shell = NewShellState(ShellConfig{
		DataRoot:    t.TempDir(),
		CacheDir:    t.TempDir(),
		Initial:     settings.Default(),
		InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		Pool:        pool,
		OpenVideo:   stubPreviewOpener,
		FilmstripExtract: func(ctx context.Context, _, _, destPath string, _ time.Duration, _, _, _ int) (string, error) {
			extractMu.Lock()
			extractCalls++
			extractMu.Unlock()

			select {
			case <-gate:
			case <-ctx.Done():
				return "", ctx.Err()
			}
			if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
				return "", err
			}
			if err := os.WriteFile(destPath, jpegBytes, 0o644); err != nil {
				return "", err
			}
			return destPath, nil
		},
	})
	defer shell.Close()
	defer closeGateOnce.Do(func() { close(gate) })

	shell.MediaBin().ImportPaths([]string{pClip}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	// Build 60 clips totaling 75 minutes (4500s).
	assetID := pool.Snapshot()[0].ID
	for range 60 {
		if !shell.Timeline().AppendAsset(assetID) {
			t.Fatal("failed to append clip")
		}
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})

	// Initial frames complete immediately without waiting for blocked filmstrip extractor.
	start := time.Now()
	tester.Frame()
	tester.Key(0, mygoui.KeyF)
	tester.Advance(theme.Motion.Standard + 20*time.Millisecond)
	tester.Frame()
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("expected non-blocking frame render while filmstrip blocked, took %v", elapsed)
	}

	// Unblock filmstrip extraction and verify cache path + clean multi-frame zoom/scroll.
	closeGateOnce.Do(func() { close(gate) })
	deadline := time.Now().Add(2 * time.Second)
	for len(shell.Timeline().ActiveFilmstripPaths()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for async filmstrip extraction to finish")
		}
		time.Sleep(15 * time.Millisecond)
		tester.Frame()
	}

	extractMu.Lock()
	calls := extractCalls
	extractMu.Unlock()
	if calls != 1 {
		t.Fatalf("expected 1 deduplicated filmstrip extraction across 60 same-asset clips, got %d", calls)
	}

	// Stress zoom & pan across 10 frames on a 75-minute timeline.
	perfStart := time.Now()
	for range 10 {
		tester.HoldModifiers(mygoui.Ctrl)
		tester.Wheel(700, 620, 0, -60)
		tester.HoldModifiers(0)
		tester.Wheel(700, 620, 0, 80)
		tester.Advance(16 * time.Millisecond)
		tester.Frame()
	}
	if elapsed := time.Since(perfStart); elapsed > time.Second {
		t.Fatalf("expected smooth 75m timeline zoom/scroll loop, took %v", elapsed)
	}
}
