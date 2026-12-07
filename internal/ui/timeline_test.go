package ui

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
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
		ThumbFunc: stubThumbFunc,
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})
	defer pool.Close()

	shell = NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:    t.TempDir(),
			CacheDir:    t.TempDir(),
			Initial:     settings.Default(),
			InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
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
		ThumbFunc: stubThumbFunc,
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})
	defer pool.Close()

	shell = NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:    t.TempDir(),
			CacheDir:    t.TempDir(),
			Initial:     settings.Default(),
			InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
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
	wantFitW := vp.Width - timeline.FitRightMarginPx
	if diff := math.Abs(vp.ContentWidth(time.Hour) - wantFitW); diff > 1.5 {
		t.Fatalf("expected Fit (F) to span ~%.2f (viewport %.2f - %.0fpx margin), got contentW=%.2f",
			wantFitW, vp.Width, timeline.FitRightMarginPx, vp.ContentWidth(time.Hour))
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
	if shell.Preview().Mode() != PreviewModeTrack {
		t.Fatalf("expected preview mode PreviewModeTrack on track interaction, got %v", shell.Preview().Mode())
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorModeTrack)) || !tester.HasText("hour_clip.mp4") {
		t.Fatalf("expected inspector to display track preview clip hour_clip.mp4; texts=%v", tester.Texts())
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
		ThumbFunc: stubThumbFunc,
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})
	defer pool.Close()

	shell = NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:    t.TempDir(),
			CacheDir:    t.TempDir(),
			Initial:     settings.Default(),
			InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:            pool,
			DetectEncoder:   stubDetectEncoder,
			WaveformExtract: stubWaveformExtract,
			OpenVideo:       stubPreviewOpener,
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

func TestTimelineUI_EdgeTrimDragLivePreviewAndFloatingHUD(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
		"b.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"a.mp4": 10 * time.Second,
		"b.mp4": 10 * time.Second,
	}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)
	idA := assetIDByBaseName(pool, "a.mp4")
	idB := assetIDByBaseName(pool, "b.mp4")
	if !shell.Timeline().AppendAsset(idA) || !shell.Timeline().AppendAsset(idB) {
		t.Fatal("failed to append a.mp4 and b.mp4")
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	fitRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyTimelineFitWindow))
	if !ok {
		t.Fatal("expected Fit button in timeline toolbar")
	}
	vp := shell.Timeline().DisplayViewport()
	canvasLeftX := float32(1280) - float32(vp.Width)
	laneMidY := fitRect.Y + fitRect.H + 5 + shell.Timeline().lastLaneTop + shell.Timeline().lastClipH*0.5
	dx2s := float32(2.0 * vp.PixelsPerSecond)

	// 1. Drag LEFT edge of clip A inward by +2s (80px at 40pps).
	leftEdgeX := canvasLeftX + float32(vp.TimeToX(0)) + 5
	tester.Press(leftEdgeX, laneMidY)
	tester.Advance(50 * time.Millisecond)
	tester.Move(leftEdgeX+dx2s, laneMidY)
	tester.Frame()

	hud := shell.Timeline().TrimHUD()
	if !hud.Active || hud.IsRight || hud.SourceTime != 2*time.Second || hud.Delta != 2*time.Second {
		t.Fatalf("unexpected left-trim HUD state: %+v", hud)
	}
	if !shell.Preview().TrimPreviewActive() {
		t.Fatal("expected PreviewState.TrimPreviewActive() == true during left edge trim")
	}
	aPlayers := factory.openedByBase("a.mp4")
	if len(aPlayers) == 0 || aPlayers[len(aPlayers)-1].lastSeek() != 2*time.Second {
		t.Fatalf("expected live trim preview seek to 2s on a.mp4, players=%d", len(aPlayers))
	}

	tester.Release(leftEdgeX+dx2s, laneMidY)
	tester.Frame()

	if shell.Timeline().TrimHUD().Active {
		t.Fatal("expected TrimHUD().Active == false after release")
	}
	if shell.Preview().TrimPreviewActive() {
		t.Fatal("expected PreviewState.TrimPreviewActive() == false after release")
	}
	clips := shell.Timeline().Clips()
	assertGaplessClips(t, clips, "a.mp4", "b.mp4")
	if clips[0].SourceIn != 2*time.Second || clips[0].SourceOut != 10*time.Second || clips[0].Duration() != 8*time.Second {
		t.Fatalf("unexpected clip A after left trim: %+v", clips[0])
	}
	if clips[1].TimelineStart != 8*time.Second || clips[1].TimelineEnd != 18*time.Second {
		t.Fatalf("expected clip B magnetically shifted to [8s, 18s], got [%v, %v]", clips[1].TimelineStart, clips[1].TimelineEnd)
	}
	if !shell.CanUndo() {
		t.Fatal("expected CanUndo() == true after trim")
	}

	// 2. Drag LEFT edge of clip A back outward to restore SourceIn == 0s (non-destructive trim).
	tester.Press(leftEdgeX, laneMidY)
	tester.Advance(50 * time.Millisecond)
	tester.Move(leftEdgeX-dx2s, laneMidY)
	tester.Frame()
	tester.Release(leftEdgeX-dx2s, laneMidY)
	tester.Frame()

	clips = shell.Timeline().Clips()
	assertGaplessClips(t, clips, "a.mp4", "b.mp4")
	if clips[0].SourceIn != 0 || clips[0].Duration() != 10*time.Second {
		t.Fatalf("expected SourceIn=0s restored cleanly, got SourceIn=%v dur=%v", clips[0].SourceIn, clips[0].Duration())
	}

	// 3. Drag RIGHT edge of clip A inward by -3s.
	vp = shell.Timeline().DisplayViewport()
	rightEdgeX := canvasLeftX + float32(vp.TimeToX(10*time.Second)) - 2
	dxMinus3s := float32(3.0 * vp.PixelsPerSecond)
	tester.Press(rightEdgeX, laneMidY)
	tester.Advance(50 * time.Millisecond)
	tester.Move(rightEdgeX-dxMinus3s, laneMidY)
	tester.Frame()

	hud = shell.Timeline().TrimHUD()
	if !hud.Active || !hud.IsRight || hud.Delta != -3*time.Second || hud.SourceTime != 7*time.Second {
		t.Fatalf("unexpected right-trim HUD state: %+v", hud)
	}
	if !shell.Preview().TrimPreviewActive() {
		t.Fatal("expected PreviewState.TrimPreviewActive() == true during right edge trim")
	}
	aPlayers = factory.openedByBase("a.mp4")
	if got := aPlayers[len(aPlayers)-1].lastSeek(); got != 7*time.Second {
		t.Fatalf("expected live right-trim preview seek to 7s, got %v", got)
	}

	tester.Release(rightEdgeX-dxMinus3s, laneMidY)
	tester.Frame()

	clips = shell.Timeline().Clips()
	assertGaplessClips(t, clips, "a.mp4", "b.mp4")
	if clips[0].SourceOut != 7*time.Second || clips[0].Duration() != 7*time.Second {
		t.Fatalf("unexpected clip A after right trim: %+v", clips[0])
	}
	if clips[1].TimelineStart != 7*time.Second || clips[1].TimelineEnd != 17*time.Second {
		t.Fatalf("expected clip B magnetically shifted to [7s, 17s], got [%v, %v]", clips[1].TimelineStart, clips[1].TimelineEnd)
	}
}

func TestTimelineUI_SplitRippleTrimDeleteAndDragReorder(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
		"b.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"a.mp4": 10 * time.Second,
		"b.mp4": 10 * time.Second,
	}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)
	idA := assetIDByBaseName(pool, "a.mp4")
	idB := assetIDByBaseName(pool, "b.mp4")
	if !shell.Timeline().AppendAsset(idA) || !shell.Timeline().AppendAsset(idB) {
		t.Fatal("failed to append clips")
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	// 1. Split at 4s with S shortcut.
	shell.Timeline().SetPlayhead(4 * time.Second)
	tester.Frame()
	tester.Key(0, mygoui.KeyS)

	clips := shell.Timeline().Clips()
	assertGaplessClips(t, clips, "a.mp4", "a.mp4", "b.mp4")
	if clips[0].TimelineEnd != 4*time.Second || clips[1].TimelineStart != 4*time.Second || clips[1].TimelineEnd != 10*time.Second {
		t.Fatalf("unexpected split ranges: %+v", clips)
	}
	if !shell.Timeline().HasActiveAnimations() {
		t.Fatal("expected split animation to be active")
	}
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()
	if shell.Timeline().HasActiveAnimations() {
		t.Fatal("expected split animations to finish after Smooth duration")
	}

	// 2. Move playhead to 6s (inside 2nd clip 4..10s) and press Q (ripple trim left).
	shell.Timeline().SetPlayhead(6 * time.Second)
	tester.Frame()
	tester.Key(0, mygoui.KeyQ)

	clips = shell.Timeline().Clips()
	assertGaplessClips(t, clips, "a.mp4", "a.mp4", "b.mp4")
	if clips[1].SourceIn != 6*time.Second || clips[1].Duration() != 4*time.Second {
		t.Fatalf("expected 2nd clip SourceIn=6s dur=4s after Q, got %+v", clips[1])
	}
	if shell.Timeline().Playhead() != 4*time.Second {
		t.Fatalf("expected playhead to snap to 4s after Q, got %v", shell.Timeline().Playhead())
	}
	if clips[2].TimelineStart != 8*time.Second || clips[2].TimelineEnd != 18*time.Second {
		t.Fatalf("expected 3rd clip shifted to [8s, 18s], got [%v, %v]", clips[2].TimelineStart, clips[2].TimelineEnd)
	}
	if !shell.Timeline().HasActiveAnimations() {
		t.Fatal("expected reflow animation active after Q")
	}
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	// 3. Move playhead to 12s (inside 3rd clip 8..18s) and press W (ripple trim right).
	shell.Timeline().SetPlayhead(12 * time.Second)
	tester.Frame()
	tester.Key(0, mygoui.KeyW)

	clips = shell.Timeline().Clips()
	assertGaplessClips(t, clips, "a.mp4", "a.mp4", "b.mp4")
	if clips[2].Duration() != 4*time.Second || clips[2].TimelineStart != 8*time.Second || clips[2].TimelineEnd != 12*time.Second {
		t.Fatalf("expected 3rd clip [8s, 12s] dur=4s after W, got %+v", clips[2])
	}
	if shell.Timeline().TotalDuration() != 12*time.Second {
		t.Fatalf("expected total 12s after W, got %v", shell.Timeline().TotalDuration())
	}
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	// 4. Select 2nd clip and press Delete.
	fitRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyTimelineFitWindow))
	if !ok {
		t.Fatal("expected Fit button")
	}
	vp := shell.Timeline().DisplayViewport()
	canvasLeftX := float32(1280) - float32(vp.Width)
	laneMidY := fitRect.Y + fitRect.H + 5 + shell.Timeline().lastLaneTop + shell.Timeline().lastClipH*0.5
	clip1MidX := canvasLeftX + float32(vp.TimeToX(6*time.Second))
	tester.ClickAt(clip1MidX, laneMidY)
	tester.Frame()
	tester.Key(0, mygoui.KeyDelete)
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	clips = shell.Timeline().Clips()
	assertGaplessClips(t, clips, "a.mp4", "b.mp4")
	if clips[0].TimelineEnd != 4*time.Second || clips[1].TimelineStart != 4*time.Second || clips[1].TimelineEnd != 8*time.Second {
		t.Fatalf("expected gapless [0..4s, 4..8s] after Delete, got %+v", clips)
	}

	// 5. Drag clip 0 body past clip 1 midpoint to reorder, then Undo.
	vp = shell.Timeline().DisplayViewport()
	dragStartX := canvasLeftX + float32(vp.TimeToX(2*time.Second))
	dragDestX := canvasLeftX + float32(vp.TimeToX(7*time.Second))
	tester.Press(dragStartX, laneMidY)
	tester.Move(dragStartX+20, laneMidY)
	tester.Move(dragDestX, laneMidY)
	tester.Frame()
	tester.Release(dragDestX, laneMidY)
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	assertGaplessClips(t, shell.Timeline().Clips(), "b.mp4", "a.mp4")

	tester.Key(mygoui.Ctrl, mygoui.KeyZ)
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()
	assertGaplessClips(t, shell.Timeline().Clips(), "a.mp4", "b.mp4")
}

func TestTimelineUI_AutoFollowAndManualScrollPause(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{"a.mp4": 10 * time.Second}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)
	idA := assetIDByBaseName(pool, "a.mp4")
	for range 6 {
		if !shell.Timeline().AppendAsset(idA) {
			t.Fatal("failed to append 10s clip")
		}
	}

	// Window width 1080 minus SidebarDefaultWidth leaves a ~780px timeline canvas; PPS=40 -> ~19.5s visible.
	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1080, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	t0 := time.Unix(1000, 0)
	shell.Timeline().EnsurePlayheadVisible(19500*time.Millisecond, t0, true)
	if shell.Timeline().Viewport().ScrollX <= 0 {
		t.Fatalf("expected targetVP.ScrollX > 0 when playhead passes 92%% margin, got %v", shell.Timeline().Viewport().ScrollX)
	}
	if !shell.Timeline().HasActiveAnimations() {
		t.Fatal("expected smooth auto-follow animation to be active")
	}
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	vp := shell.Timeline().DisplayViewport()
	px := vp.TimeToX(19500 * time.Millisecond)
	if px < 0 || px > vp.Width {
		t.Fatalf("expected playhead inside visible viewport [0, %.2f], got %.2f", vp.Width, px)
	}

	// Manual scroll pauses auto-follow.
	shell.Timeline().ScrollBy(120)
	if !shell.Timeline().AutoFollowPaused() {
		t.Fatal("expected AutoFollowPaused() == true after manual ScrollBy")
	}
	scrollPaused := shell.Timeline().Viewport().ScrollX
	shell.Timeline().EnsurePlayheadVisible(50*time.Second, t0.Add(time.Second), true)
	if got := shell.Timeline().Viewport().ScrollX; got != scrollPaused {
		t.Fatalf("expected auto-follow paused not to change ScrollX (want %v, got %v)", scrollPaused, got)
	}

	// ResumeAutoFollow re-enables auto-follow.
	shell.Timeline().ResumeAutoFollow()
	if shell.Timeline().AutoFollowPaused() {
		t.Fatal("expected AutoFollowPaused() == false after ResumeAutoFollow")
	}
	shell.Timeline().EnsurePlayheadVisible(50*time.Second, t0.Add(2*time.Second), true)
	if got := shell.Timeline().Viewport().ScrollX; got <= scrollPaused {
		t.Fatalf("expected auto-follow to scroll after ResumeAutoFollow, before=%v after=%v", scrollPaused, got)
	}
}

func TestTimelineUI_UndoRedo100StepsAndMediaBinRemoval(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
		"b.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
		"c.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"a.mp4": 10 * time.Second,
		"b.mp4": 10 * time.Second,
		"c.mp4": 10 * time.Second,
	}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)
	idA := assetIDByBaseName(pool, "a.mp4")
	idB := assetIDByBaseName(pool, "b.mp4")
	idC := assetIDByBaseName(pool, "c.mp4")

	if !shell.Timeline().AppendAsset(idA) || !shell.Timeline().AppendAsset(idB) {
		t.Fatal("failed to append a.mp4 and b.mp4")
	}
	clipA := shell.Timeline().Clips()[0]
	if !shell.Timeline().TrimClipLeft(clipA.ID, 2*time.Second, time.Now(), false) {
		t.Fatal("failed to trim clipA left to 2s")
	}
	if !shell.Timeline().TrimClipRight(clipA.ID, 8*time.Second, time.Now(), false) {
		t.Fatal("failed to trim clipA right to 8s")
	}
	shell.Timeline().SetPlayhead(3 * time.Second) // SourceTime = 5s in a.mp4

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	// Part A1: Remove unreferenced c.mp4 -> Undo (Ctrl+Z) -> Redo (Ctrl+Shift+Z) -> Undo.
	if err := tester.Click("c.mp4"); err != nil {
		t.Fatalf("click c.mp4 failed: %v", err)
	}
	shell.MediaBin().RequestRemoveSelected()
	tester.Frame()
	if got := assetIDByBaseName(pool, "c.mp4"); got != "" {
		t.Fatalf("expected c.mp4 removed from pool, got id=%s", got)
	}
	tester.Key(mygoui.Ctrl, mygoui.KeyZ)
	tester.Frame()
	if got := assetIDByBaseName(pool, "c.mp4"); got != idC {
		t.Fatalf("expected c.mp4 restored with original ID %s, got %s", idC, got)
	}
	tester.Key(mygoui.Ctrl|mygoui.Shift, mygoui.KeyZ)
	tester.Frame()
	if got := assetIDByBaseName(pool, "c.mp4"); got != "" {
		t.Fatalf("expected c.mp4 removed again on Ctrl+Shift+Z, got %s", got)
	}
	if !shell.Undo() {
		t.Fatal("expected Undo() to restore c.mp4")
	}
	tester.Frame()

	// Part A2: Remove referenced a.mp4 -> Confirm -> Undo (Ctrl+Z) -> Redo (Ctrl+Y).
	if err := tester.Click("a.mp4"); err != nil {
		t.Fatalf("click a.mp4 failed: %v", err)
	}
	shell.MediaBin().RequestRemoveSelected()
	shell.MediaBin().ConfirmRemove()
	tester.Advance(theme.Motion.Standard * 2)
	tester.Frame()

	if got := assetIDByBaseName(pool, "a.mp4"); got != "" {
		t.Fatalf("expected a.mp4 removed from pool, got %s", got)
	}
	if shell.Timeline().ClipCount() != 1 || shell.Timeline().Clips()[0].Name != "b.mp4" {
		t.Fatalf("expected only b.mp4 on timeline after removing a.mp4, got %+v", shell.Timeline().Clips())
	}

	tester.Key(mygoui.Ctrl, mygoui.KeyZ)
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	if got := assetIDByBaseName(pool, "a.mp4"); got != idA {
		t.Fatalf("expected a.mp4 restored to pool with ID %s, got %s", idA, got)
	}
	if refs := shell.Timeline().AssetRefCounts()[idA]; refs != 1 {
		t.Fatalf("expected a.mp4 RefCount == 1, got %d", refs)
	}
	clips := shell.Timeline().Clips()
	if len(clips) != 2 || clips[0].AssetID != idA || clips[0].SourceIn != 2*time.Second || clips[0].SourceOut != 8*time.Second {
		t.Fatalf("expected trimmed a.mp4 clip restored at index 0, got %+v", clips)
	}
	if shell.Timeline().Playhead() != 3*time.Second {
		t.Fatalf("expected playhead restored to 3s, got %v", shell.Timeline().Playhead())
	}
	aPlayers := factory.openedByBase("a.mp4")
	if len(aPlayers) == 0 || aPlayers[len(aPlayers)-1].lastSeek() != 5*time.Second {
		t.Fatalf("expected PreviewState a.mp4 player sought back to 5s, got %v", aPlayers[len(aPlayers)-1].lastSeek())
	}

	tester.Key(mygoui.Ctrl, mygoui.KeyY)
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()
	if got := assetIDByBaseName(pool, "a.mp4"); got != "" || shell.Timeline().ClipCount() != 1 {
		t.Fatalf("expected a.mp4 and its clip removed again on Ctrl+Y, id=%s count=%d", got, shell.Timeline().ClipCount())
	}

	// Part B: 100-Step Undo/Redo Capacity.
	for range 105 {
		if !shell.Timeline().AppendAsset(idB) {
			t.Fatal("failed to append b.mp4 in 105-step capacity test")
		}
	}
	if got := shell.Timeline().UndoLen(); got != 100 {
		t.Fatalf("expected UndoLen() == 100 after 105 edits, got %d", got)
	}
	finalCount := shell.Timeline().ClipCount()

	for i := range 100 {
		if !shell.Undo() {
			t.Fatalf("Undo failed at step %d", i)
		}
	}
	if shell.CanUndo() || shell.Timeline().RedoLen() != 100 {
		t.Fatalf("expected CanUndo=false and RedoLen=100, got canUndo=%v redoLen=%d", shell.CanUndo(), shell.Timeline().RedoLen())
	}
	for i := range 100 {
		if !shell.Redo() {
			t.Fatalf("Redo failed at step %d", i)
		}
	}
	if shell.CanRedo() || shell.Timeline().UndoLen() != 100 || shell.Timeline().ClipCount() != finalCount {
		t.Fatalf("expected CanRedo=false, UndoLen=100, ClipCount=%d; got canRedo=%v undoLen=%d count=%d",
			finalCount, shell.CanRedo(), shell.Timeline().UndoLen(), shell.Timeline().ClipCount())
	}
}

func TestTimelineUI_HorizontalScrollbarHoverAndDrag(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"long.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 60 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"long.mp4": 60 * time.Second,
	}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)
	id := assetIDByBaseName(pool, "long.mp4")
	if !shell.Timeline().AppendAsset(id) {
		t.Fatal("failed to append long.mp4")
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()
	shell.Timeline().ZoomByCenter(4.0, time.Now(), false)
	tester.Frame()

	vp := shell.Timeline().DisplayViewport()
	if vp.ContentWidth(shell.Timeline().TotalDuration()) <= vp.Width {
		t.Fatalf("expected horizontal overflow so scrollbar renders, contentW=%v vpW=%v",
			vp.ContentWidth(shell.Timeline().TotalDuration()), vp.Width)
	}

	canvasLeftX := float32(1280) - float32(vp.Width)
	scrollbarY := float32(760) - theme.Spacing.TimelineScrollbarHeight*0.5

	// Hovering over the scrollbar between build passes must never panic with expired Element.Bounds().
	tester.Move(canvasLeftX+40, scrollbarY)
	tester.Frame()
	tester.Move(canvasLeftX+80, scrollbarY)
	tester.Frame()

	// Dragging the scrollbar thumb updates ScrollX and pauses playhead auto-follow.
	tester.Press(canvasLeftX+20, scrollbarY)
	tester.Move(canvasLeftX+300, scrollbarY)
	tester.Frame()
	tester.Release(canvasLeftX+300, scrollbarY)
	tester.Frame()

	if got := shell.Timeline().Viewport().ScrollX; got <= 0 {
		t.Fatalf("expected scrollbar drag to advance ScrollX > 0, got %v", got)
	}
	if !shell.Timeline().AutoFollowPaused() {
		t.Fatal("expected manual scrollbar drag to pause playhead auto-follow")
	}
}

func TestTimelineUI_TrimMinimumVisualWidthAndLeftEdgeAnchoring(t *testing.T) {
	// Part 1: Low-zoom long timeline (2 x 10min fitted to window, ~1.3 px/s) must never collapse clips into invisibility.
	specs := map[string]media.ProbeResult{
		"longA.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Minute, Health: media.HealthNative},
		"longB.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Minute, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"longA.mp4": 10 * time.Minute,
		"longB.mp4": 10 * time.Minute,
	}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)
	idA := assetIDByBaseName(pool, "longA.mp4")
	idB := assetIDByBaseName(pool, "longB.mp4")
	if !shell.Timeline().AppendAsset(idA) || !shell.Timeline().AppendAsset(idB) {
		t.Fatal("failed to append longA.mp4 and longB.mp4")
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()
	shell.Timeline().FitToWindow(time.Now(), false)
	tester.Frame()

	fitRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyTimelineFitWindow))
	if !ok {
		t.Fatal("expected Fit button")
	}
	vp := shell.Timeline().DisplayViewport()
	canvasLeftX := float32(1280) - float32(vp.Width)
	laneMidY := fitRect.Y + fitRect.H + 5 + shell.Timeline().lastLaneTop + shell.Timeline().lastClipH*0.5

	// Drag clip A right edge far past clip A start -> must stop at >= timelineTrimMinVisualPx width.
	rightEdgeX := canvasLeftX + float32(vp.TimeToX(10*time.Minute)) - 3
	tester.Press(rightEdgeX, laneMidY)
	tester.Advance(50 * time.Millisecond)
	tester.Move(canvasLeftX+2, laneMidY)
	tester.Frame()
	tester.Release(canvasLeftX+2, laneMidY)
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	clips := shell.Timeline().Clips()
	widthPx := clips[0].Duration().Seconds() * vp.PixelsPerSecond
	if widthPx < timelineTrimMinVisualPx-0.5 {
		t.Fatalf("expected trimmed clip to keep >= %.1fpx visual width at low zoom, got %.2fpx (dur=%v pps=%.2f)",
			timelineTrimMinVisualPx, widthPx, clips[0].Duration(), vp.PixelsPerSecond)
	}
	settledVP := shell.Timeline().DisplayViewport()
	minTrimRightX := settledVP.TimeToX(clips[0].TimelineEnd) - 1
	_, minHitClip, minEdge, minHit := hitTestClip(clips, settledVP, minTrimRightX, float64(shell.Timeline().lastLaneTop+shell.Timeline().lastClipH*0.5), shell.Timeline().lastLaneTop, shell.Timeline().lastClipH)
	if !minHit || minHitClip.ID != clips[0].ID || minEdge != trimEdgeRight {
		t.Fatalf("expected min-trimmed clip to keep active right trim hotzone, got hit=%v id=%q edge=%v", minHit, minHitClip.ID, minEdge)
	}

	// Part 2: Live magnetic ripple on both left-edge and right-edge trims, plus no-op when dragging left past SourceIn == 0.
	shortSpecs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
		"b.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
		"c.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
	}
	shortFactory := newFakePlayerFactory(map[string]time.Duration{
		"a.mp4": 10 * time.Second,
		"b.mp4": 10 * time.Second,
		"c.mp4": 10 * time.Second,
	}, true)
	shell2, pool2 := setupPreviewTestShell(t, shortSpecs, shortFactory)
	shortA := assetIDByBaseName(pool2, "a.mp4")
	shortB := assetIDByBaseName(pool2, "b.mp4")
	shortC := assetIDByBaseName(pool2, "c.mp4")
	shell2.Timeline().AppendAsset(shortA)
	shell2.Timeline().AppendAsset(shortB)
	shell2.Timeline().AppendAsset(shortC)

	tester2 := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell2)
	}, 1280, 760)
	tester2.SetLocale("zh-CN")
	tester2.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester2.Frame()
	tester2.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester2.Frame()

	fitRect2, ok := tester2.Find(i18n.T(i18n.LangZhCN, i18n.KeyTimelineFitWindow))
	if !ok {
		t.Fatal("expected Fit button in shell2")
	}
	vp2 := shell2.Timeline().DisplayViewport()
	canvasLeft2 := float32(1280) - float32(vp2.Width)
	laneMidY2 := fitRect2.Y + fitRect2.H + 5 + shell2.Timeline().lastLaneTop + shell2.Timeline().lastClipH*0.5

	// 1. Drag clip B left edge LEFT when SourceIn == 0 -> must be a complete no-op.
	bLeftX := canvasLeft2 + float32(vp2.TimeToX(10*time.Second)) + 3
	dx1s := float32(vp2.PixelsPerSecond)
	dx2s := float32(2.0 * vp2.PixelsPerSecond)
	tester2.Press(bLeftX, laneMidY2)
	tester2.Advance(50 * time.Millisecond)
	tester2.Move(bLeftX-dx2s, laneMidY2)
	tester2.Frame()
	if hud := shell2.Timeline().TrimHUD(); hud.Delta != 0 || hud.SourceTime != 0 {
		t.Fatalf("expected left-drag past SourceIn=0 to be no-op, got HUD=%+v", hud)
	}
	tester2.Release(bLeftX-dx2s, laneMidY2)
	tester2.Frame()
	if got := shell2.Timeline().Clips()[1]; got.SourceIn != 0 || got.SourceOut != 10*time.Second {
		t.Fatalf("expected clip B unchanged after dragging left past SourceIn=0, got %+v", got)
	}

	// 2. Drag clip B left edge RIGHT by +3s -> clip A stays [0..10s], clip B shrinks to [10..17s], clip C pulls left live to [17..27s].
	dx3s := float32(3.0 * vp2.PixelsPerSecond)
	tester2.Press(bLeftX, laneMidY2)
	tester2.Advance(50 * time.Millisecond)
	tester2.Move(bLeftX+dx3s, laneMidY2)
	tester2.Frame()
	hud := shell2.Timeline().TrimHUD()
	wantAnchorX := vp2.TimeToX(10 * time.Second)
	if !hud.Active || hud.SourceTime != 3*time.Second || hud.Delta != 3*time.Second || math.Abs(hud.AnchorX-wantAnchorX) > 2.0 {
		t.Fatalf("expected left-trim HUD anchored at 10s (~%.1fpx), got %+v", wantAnchorX, hud)
	}
	liveClips := shell2.Timeline().Clips()
	assertGaplessClips(t, liveClips, "a.mp4", "b.mp4", "c.mp4")
	if liveClips[0].TimelineEnd != 10*time.Second || liveClips[1].TimelineStart != 10*time.Second || liveClips[1].TimelineEnd != 17*time.Second || liveClips[2].TimelineStart != 17*time.Second || liveClips[2].TimelineEnd != 27*time.Second {
		t.Fatalf("expected live magnetic pull during left-edge trim right: %+v", liveClips)
	}
	tester2.Release(bLeftX+dx3s, laneMidY2)
	tester2.Frame()
	if clipAnimCount := shell2.Timeline().activeClipAnimCount(); clipAnimCount != 0 {
		t.Fatalf("expected no clip snap-back reflow animations after releasing live magnetic left-trim, got %d", clipAnimCount)
	}

	// 3. Drag clip B left edge LEFT by -2s -> clip A stays [0..10s] (never overlapped), clip B grows to [10..19s], clip C pushes right live to [19..29s].
	tester2.Press(bLeftX, laneMidY2)
	tester2.Advance(50 * time.Millisecond)
	tester2.Move(bLeftX-dx2s, laneMidY2)
	tester2.Frame()
	hud = shell2.Timeline().TrimHUD()
	if !hud.Active || hud.SourceTime != 1*time.Second || hud.Delta != -2*time.Second || math.Abs(hud.AnchorX-wantAnchorX) > 2.0 {
		t.Fatalf("expected leftward head-restore HUD anchored at 10s (~%.1fpx, SourceIn=1s, Delta=-2s), got %+v", wantAnchorX, hud)
	}
	liveClips = shell2.Timeline().Clips()
	assertGaplessClips(t, liveClips, "a.mp4", "b.mp4", "c.mp4")
	if liveClips[0].TimelineEnd != 10*time.Second || liveClips[1].TimelineStart != 10*time.Second || liveClips[1].TimelineEnd != 19*time.Second || liveClips[2].TimelineStart != 19*time.Second || liveClips[2].TimelineEnd != 29*time.Second {
		t.Fatalf("expected live magnetic push right during left-edge extend left: %+v", liveClips)
	}
	tester2.Release(bLeftX-dx2s, laneMidY2)
	tester2.Frame()
	if got := shell2.Timeline().Clips()[1]; got.SourceIn != 1*time.Second || got.SourceOut != 10*time.Second || got.Duration() != 9*time.Second {
		t.Fatalf("expected clip B restored to SourceIn=1s SourceOut=10s dur=9s, got %+v", got)
	}

	// 4. Drag clip B right edge LEFT (-2s) then RIGHT (+1s) -> clip C follows live in both directions.
	bRightX := canvasLeft2 + float32(vp2.TimeToX(19*time.Second)) - 3
	tester2.Press(bRightX, laneMidY2)
	tester2.Advance(50 * time.Millisecond)
	tester2.Move(bRightX-dx2s, laneMidY2)
	tester2.Frame()
	liveClips = shell2.Timeline().Clips()
	assertGaplessClips(t, liveClips, "a.mp4", "b.mp4", "c.mp4")
	if liveClips[1].TimelineEnd != 17*time.Second || liveClips[2].TimelineStart != 17*time.Second || liveClips[2].TimelineEnd != 27*time.Second {
		t.Fatalf("expected clip C to pull left live during right-edge trim left: %+v", liveClips)
	}
	tester2.Move(bRightX-dx1s, laneMidY2)
	tester2.Frame()
	liveClips = shell2.Timeline().Clips()
	assertGaplessClips(t, liveClips, "a.mp4", "b.mp4", "c.mp4")
	if liveClips[1].TimelineEnd != 18*time.Second || liveClips[2].TimelineStart != 18*time.Second || liveClips[2].TimelineEnd != 28*time.Second {
		t.Fatalf("expected clip C to push right live during right-edge trim right: %+v", liveClips)
	}
	tester2.Release(bRightX-dx1s, laneMidY2)
	tester2.Frame()
	assertGaplessClips(t, shell2.Timeline().Clips(), "a.mp4", "b.mp4", "c.mp4")
}

func TestTimelineUI_ScrollbarToggleDoesNotChangeTrackGeometry(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 2 * time.Minute, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{"a.mp4": 2 * time.Minute}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)
	idA := assetIDByBaseName(pool, "a.mp4")
	if !shell.Timeline().AppendAsset(idA) {
		t.Fatal("failed to append a.mp4")
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()
	shell.Timeline().ZoomByCenter(4.0, time.Now(), false)
	tester.Frame()

	// Zoomed in at 4x -> overflows viewport -> scrollbar is visible.
	vpOver := shell.Timeline().DisplayViewport()
	if vpOver.ContentWidth(shell.Timeline().TotalDuration()) <= vpOver.Width {
		t.Fatalf("expected overflow so scrollbar renders: contentW=%v vpW=%v",
			vpOver.ContentWidth(shell.Timeline().TotalDuration()), vpOver.Width)
	}
	laneTopWithBar := shell.Timeline().lastLaneTop
	clipHWithBar := shell.Timeline().lastClipH

	// FitToWindow hides scrollbar -> track lane geometry must stay completely invariant.
	shell.Timeline().FitToWindow(time.Now(), false)
	tester.Frame()
	vpFit := shell.Timeline().DisplayViewport()
	if vpFit.ContentWidth(shell.Timeline().TotalDuration()) > vpFit.Width+1 {
		t.Fatalf("expected FitToWindow to hide scrollbar: contentW=%v vpW=%v",
			vpFit.ContentWidth(shell.Timeline().TotalDuration()), vpFit.Width)
	}
	laneTopWithoutBar := shell.Timeline().lastLaneTop
	clipHWithoutBar := shell.Timeline().lastClipH

	if laneTopWithBar != laneTopWithoutBar || clipHWithBar != clipHWithoutBar {
		t.Fatalf("expected scrollbar toggle not to change track geometry: withBar=(laneTop=%v clipH=%v) withoutBar=(laneTop=%v clipH=%v)",
			laneTopWithBar, clipHWithBar, laneTopWithoutBar, clipHWithoutBar)
	}
}

func TestTimelineUI_TrimDuringFitAnimationRespectsTargetMinWidth(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"longA.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Minute, Health: media.HealthNative},
		"longB.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Minute, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"longA.mp4": 10 * time.Minute,
		"longB.mp4": 10 * time.Minute,
	}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)
	idA := assetIDByBaseName(pool, "longA.mp4")
	idB := assetIDByBaseName(pool, "longB.mp4")
	if !shell.Timeline().AppendAsset(idA) || !shell.Timeline().AppendAsset(idB) {
		t.Fatal("failed to append clips")
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// Trigger animated FitToWindow and advance only 40ms (mid-animation).
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyTimelineFitWindow)); err != nil {
		t.Fatalf("click Fit button failed: %v", err)
	}
	tester.Advance(40 * time.Millisecond)
	tester.Frame()

	fitRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyTimelineFitWindow))
	if !ok {
		t.Fatal("expected Fit button")
	}

	targetVP := shell.Timeline().Viewport()
	canvasLeftX := float32(1280) - float32(targetVP.Width)
	laneMidY := fitRect.Y + fitRect.H + 5 + shell.Timeline().lastLaneTop + shell.Timeline().lastClipH*0.5

	// Note: mid-animation displayVP would have been much higher PPS, but pointer-down settles to targetVP.
	rightEdgeX := canvasLeftX + float32(targetVP.TimeToX(10*time.Minute)) - 3
	tester.Press(rightEdgeX, laneMidY)
	tester.Advance(20 * time.Millisecond)
	tester.Move(canvasLeftX+2, laneMidY)
	tester.Frame()

	// FitToWindow / ZoomAt called mid-trim drag must be ignored.
	shell.Timeline().ZoomByCenter(4.0, tester.Now(), false)
	shell.Timeline().FitToWindow(tester.Now(), false)

	tester.Release(canvasLeftX+2, laneMidY)
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	clips := shell.Timeline().Clips()
	settledVP := shell.Timeline().DisplayViewport()
	widthPx := clips[0].Duration().Seconds() * settledVP.PixelsPerSecond
	if widthPx < timelineTrimMinVisualPx-0.5 {
		t.Fatalf("expected clip A visual width >= %.1fpx after trim during Fit animation, got %.2fpx (dur=%v pps=%.4f)",
			timelineTrimMinVisualPx, widthPx, clips[0].Duration(), settledVP.PixelsPerSecond)
	}
}

func TestTimelineUI_SelectionShortcutsShiftRangeCtrlAAndEscape(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 4 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{"a.mp4": 4 * time.Second}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)
	idA := assetIDByBaseName(pool, "a.mp4")
	for range 4 {
		if !shell.Timeline().AppendAsset(idA) {
			t.Fatal("failed to append clip")
		}
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	fitRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyTimelineFitWindow))
	if !ok {
		t.Fatal("expected Fit button")
	}
	clips := shell.Timeline().Clips()
	vp := shell.Timeline().DisplayViewport()
	canvasLeftX := float32(1280) - float32(vp.Width)
	laneMidY := fitRect.Y + fitRect.H + 5 + shell.Timeline().lastLaneTop + shell.Timeline().lastClipH*0.5
	clipCenterX := func(idx int) float32 {
		c := clips[idx]
		mid := c.TimelineStart + c.Duration()/2
		return canvasLeftX + float32(vp.TimeToX(mid))
	}

	// 1. Click clip 1 (second clip) as anchor, then Shift+Click clip 3 near its right edge -> selects [1, 2, 3].
	tester.ClickAt(clipCenterX(1), laneMidY)
	tester.Frame()
	c3RightEdgeX := canvasLeftX + float32(vp.TimeToX(clips[3].TimelineEnd)) - 2
	tester.ClickAtWith(mygoui.Shift, c3RightEdgeX, laneMidY)
	tester.Frame()

	want13 := []string{clips[1].ID, clips[2].ID, clips[3].ID}
	if got := shell.Timeline().SelectedClipIDs(); !slices.Equal(got, want13) {
		t.Fatalf("Shift+Click forward = %v, want %v", got, want13)
	}

	// 2. Shift+Click clip 0 (backward from anchor clip 1) -> selects [0, 1].
	tester.ClickAtWith(mygoui.Shift, clipCenterX(0), laneMidY)
	tester.Frame()

	want01 := []string{clips[0].ID, clips[1].ID}
	if got := shell.Timeline().SelectedClipIDs(); !slices.Equal(got, want01) {
		t.Fatalf("Shift+Click backward = %v, want %v", got, want01)
	}

	// 3. Ctrl+Click clip 3 -> additive toggle selects [0, 1, 3].
	tester.ClickAtWith(mygoui.Ctrl, clipCenterX(3), laneMidY)
	tester.Frame()

	want013 := []string{clips[0].ID, clips[1].ID, clips[3].ID}
	if got := shell.Timeline().SelectedClipIDs(); !slices.Equal(got, want013) {
		t.Fatalf("Ctrl+Click additive = %v, want %v", got, want013)
	}

	// 4. Esc clears clip selection.
	tester.Key(0, mygoui.KeyEscape)
	tester.Frame()
	if got := shell.Timeline().SelectedClipIDs(); len(got) != 0 {
		t.Fatalf("expected Esc to clear selection, got %v", got)
	}

	// 5. Ctrl+A selects all 4 clips, and clicking a media asset first still routes Delete to timeline after Ctrl+A.
	if err := tester.Click("a.mp4"); err != nil {
		t.Fatalf("click a.mp4 in media bin failed: %v", err)
	}
	tester.Key(mygoui.Ctrl, mygoui.KeyA)
	tester.Frame()
	wantAll := []string{clips[0].ID, clips[1].ID, clips[2].ID, clips[3].ID}
	if got := shell.Timeline().SelectedClipIDs(); !slices.Equal(got, wantAll) {
		t.Fatalf("Ctrl+A = %v, want %v", got, wantAll)
	}

	tester.Key(0, mygoui.KeyDelete)
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()
	if got := shell.Timeline().ClipCount(); got != 0 {
		t.Fatalf("expected Delete after Ctrl+A to delete all 4 timeline clips, remaining=%d", got)
	}
}

func TestTimelineUI_FirstInsertAutoFitsLongClip(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"long.mp4":  {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Minute, Health: media.HealthNative},
		"short.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 5 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"long.mp4":  10 * time.Minute,
		"short.mp4": 5 * time.Second,
	}, true)

	// Long clip inserted into an empty track should auto-fit to 100% of viewport width.
	shellLong, poolLong := setupPreviewTestShell(t, specs, factory)
	testerLong := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shellLong)
	}, 1280, 760)
	testerLong.SetLocale("zh-CN")
	testerLong.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	testerLong.Frame()

	longID := assetIDByBaseName(poolLong, "long.mp4")
	if !shellLong.Timeline().AppendAsset(longID) {
		t.Fatal("failed to append long.mp4")
	}
	testerLong.Frame()
	vpLong := shellLong.Timeline().DisplayViewport()
	wantLongW := vpLong.Width - timeline.FitRightMarginPx
	if vpLong.ScrollX != 0 || math.Abs(vpLong.ContentWidth(10*time.Minute)-wantLongW) > 1.5 {
		t.Fatalf("expected 10m first insert to auto-fit ~%.2fpx, got contentW=%.2f ScrollX=%.2f",
			wantLongW, vpLong.ContentWidth(10*time.Minute), vpLong.ScrollX)
	}

	// Short clip inserted into an empty track should cap at DefaultPixelsPerSecond.
	shellShort, poolShort := setupPreviewTestShell(t, specs, factory)
	testerShort := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shellShort)
	}, 1280, 760)
	testerShort.SetLocale("zh-CN")
	testerShort.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	testerShort.Frame()

	shortID := assetIDByBaseName(poolShort, "short.mp4")
	if !shellShort.Timeline().AppendAsset(shortID) {
		t.Fatal("failed to append short.mp4")
	}
	testerShort.Frame()
	vpShort := shellShort.Timeline().DisplayViewport()
	if vpShort.PixelsPerSecond != timeline.DefaultPixelsPerSecond {
		t.Fatalf("expected 5s first insert to keep DefaultPixelsPerSecond (%v), got %v",
			timeline.DefaultPixelsPerSecond, vpShort.PixelsPerSecond)
	}
}

func TestTimelineUI_FitToggleAndDoubleClickFocusNarrowClip(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"long.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Minute, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"long.mp4": 10 * time.Minute,
	}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	longID := assetIDByBaseName(pool, "long.mp4")
	if !shell.Timeline().AppendAsset(longID) {
		t.Fatal("failed to append long.mp4")
	}
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	// Split at 30s and 33s to produce a narrow 3s middle clip.
	now := tester.Now()
	shell.Timeline().SetPlayhead(30 * time.Second)
	if !shell.Timeline().SplitAtPlayhead(now, false) {
		t.Fatal("failed to split at 30s")
	}
	shell.Timeline().SetPlayhead(33 * time.Second)
	if !shell.Timeline().SplitAtPlayhead(now, false) {
		t.Fatal("failed to split at 33s")
	}
	tester.Frame()

	// Zoom into a local region around the middle clip before pressing Fit.
	shell.Timeline().ZoomByCenter(25.0, tester.Now(), false)
	shell.Timeline().ScrollBy(400)
	tester.Frame()
	localVP := shell.Timeline().DisplayViewport()

	// First F press: fit overview and enter toggle-active state.
	tester.Key(0, mygoui.KeyF)
	tester.Advance(theme.Motion.Standard + 30*time.Millisecond)
	tester.Frame()

	if !shell.Timeline().IsFitToggleActive() {
		t.Fatal("expected IsFitToggleActive() == true after pressing F from zoomed view")
	}
	fitVP := shell.Timeline().DisplayViewport()
	if fitVP.PixelsPerSecond >= localVP.PixelsPerSecond*0.5 {
		t.Fatalf("expected Fit overview PPS (%v) to be much smaller than local PPS (%v)", fitVP.PixelsPerSecond, localVP.PixelsPerSecond)
	}

	// Narrow 3s clip under Fit must have < 24px width and disable trim edge hotzones.
	clips := shell.Timeline().Clips()
	if len(clips) != 3 {
		t.Fatalf("expected 3 clips after 2 splits, got %d", len(clips))
	}
	narrowClip := clips[1]
	narrowWidthPx := narrowClip.Duration().Seconds() * fitVP.PixelsPerSecond
	if narrowWidthPx >= timelineTrimHotzoneMinClipPx {
		t.Fatalf("expected narrow 3s clip width %.2fpx < %.1fpx in Fit overview", narrowWidthPx, timelineTrimHotzoneMinClipPx)
	}
	fitRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyTimelineFitWindow))
	if !ok {
		t.Fatal("expected Fit button")
	}
	canvasLeftX := float32(1280) - float32(fitVP.Width)
	laneTop := shell.Timeline().lastLaneTop
	clipH := shell.Timeline().lastClipH
	laneMidY := fitRect.Y + fitRect.H + 5 + laneTop + clipH*0.5
	narrowStartX := fitVP.TimeToX(narrowClip.TimelineStart)
	_, hitClip, edge, hit := hitTestClip(clips, fitVP, narrowStartX+0.5, float64(laneTop+clipH*0.5), laneTop, clipH)
	if !hit || hitClip.ID != narrowClip.ID || edge != trimEdgeNone {
		t.Fatalf("expected narrow clip hit with trimEdgeNone, got hit=%v id=%q edge=%v", hit, hitClip.ID, edge)
	}

	// Second F press: restore exact prior local zoom & scroll.
	tester.Key(0, mygoui.KeyF)
	tester.Advance(theme.Motion.Standard + 30*time.Millisecond)
	tester.Frame()

	if shell.Timeline().IsFitToggleActive() {
		t.Fatal("expected IsFitToggleActive() == false after toggling Fit off")
	}
	restoredVP := shell.Timeline().DisplayViewport()
	if math.Abs(restoredVP.PixelsPerSecond-localVP.PixelsPerSecond) > 1e-2 || math.Abs(restoredVP.ScrollX-localVP.ScrollX) > 1.5 {
		t.Fatalf("expected second F press to restore localVP %+v, got %+v", localVP, restoredVP)
	}

	// Entering Fit and manually zooming clears the Fit toggle state.
	tester.Key(0, mygoui.KeyF)
	tester.Advance(theme.Motion.Standard + 30*time.Millisecond)
	tester.Frame()
	if !shell.Timeline().IsFitToggleActive() {
		t.Fatal("expected IsFitToggleActive() == true before manual zoom")
	}
	shell.Timeline().ZoomByCenter(1.25, tester.Now(), false)
	tester.Frame()
	if shell.Timeline().IsFitToggleActive() {
		t.Fatal("expected manual zoom to clear IsFitToggleActive()")
	}

	// Re-enter Fit overview, then double-click the narrow 3s clip to zoom and center onto it.
	tester.Key(0, mygoui.KeyF)
	tester.Advance(theme.Motion.Standard + 30*time.Millisecond)
	tester.Frame()
	fitVP = shell.Timeline().DisplayViewport()
	narrowMidX := canvasLeftX + float32(fitVP.TimeToX(narrowClip.TimelineStart+narrowClip.Duration()/2))
	tester.ClickAt(narrowMidX, laneMidY)
	tester.Advance(100 * time.Millisecond)
	tester.ClickAt(narrowMidX, laneMidY)
	tester.Advance(theme.Motion.Standard + 30*time.Millisecond)
	tester.Frame()

	if shell.Timeline().IsFitToggleActive() {
		t.Fatal("expected double-click focus to clear IsFitToggleActive()")
	}
	if sel := shell.Timeline().SelectedClipIDs(); !slices.Equal(sel, []string{narrowClip.ID}) {
		t.Fatalf("expected double-click to select narrow clip %q, got %v", narrowClip.ID, sel)
	}
	focusedVP := shell.Timeline().DisplayViewport()
	focusedNarrowW := narrowClip.Duration().Seconds() * focusedVP.PixelsPerSecond
	if focusedNarrowW < focusedVP.Width*0.45 {
		t.Fatalf("expected double-click focus to zoom narrow clip to ~55%% of viewport (%.1fpx), got %.1fpx",
			focusedVP.Width*0.55, focusedNarrowW)
	}
	focusedMidX := focusedVP.TimeToX(narrowClip.TimelineStart + narrowClip.Duration()/2)
	if math.Abs(focusedMidX-focusedVP.Width*0.5) > 2.0 {
		t.Fatalf("expected double-click focused clip centered at ~%.1fpx, got %.1fpx", focusedVP.Width*0.5, focusedMidX)
	}
}

func TestTimeline_ToolbarDisabledTooltipAndShortcuts(t *testing.T) {
	shell := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:     t.TempDir(),
			CacheDir:     t.TempDir(),
			SettingsPath: settings.FilePath(t.TempDir()),
			Initial:      settings.Default(),
			InitialBins:  media.Binaries{FFmpeg: `C:\ffmpeg\ffmpeg.exe`, FFprobe: `C:\ffmpeg\ffprobe.exe`},
		},
		Media: ShellMediaHooks{
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})
	defer shell.Close()

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	splitRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyTimelineSplit))
	if !ok {
		t.Fatal("expected timeline Split button")
	}
	tester.Move(splitRect.X+splitRect.W*0.5, splitRect.Y+splitRect.H*0.5)
	tester.Advance(theme.Motion.TooltipDelay + 40*time.Millisecond)

	wantTip := i18n.T(i18n.LangZhCN, i18n.KeyTooltipTimelineSplit)
	if !tester.HasText(wantTip) || !tester.HasText("S") {
		t.Fatalf("expected disabled Split button tooltip %q + S, got texts %q", wantTip, tester.Texts())
	}
}

func TestTimelineUI_AudioWaveformLaneGeometryAsyncAndScrub(t *testing.T) {
	// 1. Verify ruler-attached half-wave band sits flush under ruler above video lane.
	for _, h := range []float32{167, 280, 120} {
		rulerH, waveTop, waveH, laneTop, clipH := computeTrackLaneGeometry(mygoui.Rect{W: 960, H: h})
		if waveTop != rulerH {
			t.Fatalf("h=%v: expected waveTop (%v) == rulerH (%v) flush beneath ruler", h, waveTop, rulerH)
		}
		if waveH <= 0 || clipH <= 0 {
			t.Fatalf("h=%v: expected positive waveH (%v) and clipH (%v)", h, waveH, clipH)
		}
		if laneTop < waveTop+waveH {
			t.Fatalf("h=%v: laneTop (%v) overlapped waveform strip bottom (%v)", h, laneTop, waveTop+waveH)
		}
		if laneTop+clipH > h {
			t.Fatalf("h=%v: clip lane bottom (%v) exceeded canvas height (%v)", h, laneTop+clipH, h)
		}
	}

	// Under the non-interactive waveform the clip lane keeps a tight top pad, while
	// the gap down to the scrollbar keeps the full bottom pad.
	{
		pads := theme.Spacing.TimelineTrackPadTop + theme.Spacing.TimelineTrackPadBottom
		h := theme.Spacing.TimelineRulerHeight + theme.Spacing.TimelineWaveformHeight +
			theme.Spacing.TimelineScrollbarHeight + pads + 80
		_, waveTop, waveH, laneTop, clipH := computeTrackLaneGeometry(mygoui.Rect{W: 960, H: h})
		gapAbove := laneTop - (waveTop + waveH)
		gapBelow := h - theme.Spacing.TimelineScrollbarHeight - (laneTop + clipH)
		if clipH != 80 || gapAbove != theme.Spacing.TimelineTrackPadTop || gapBelow != theme.Spacing.TimelineTrackPadBottom {
			t.Fatalf("expected clipH=80, gapAbove=%v, gapBelow=%v; got clipH=%v, gapAbove=%v, gapBelow=%v",
				theme.Spacing.TimelineTrackPadTop, theme.Spacing.TimelineTrackPadBottom, clipH, gapAbove, gapBelow)
		}
	}

	srcDir := t.TempDir()
	cacheDir := t.TempDir()
	pVoice := filepath.Join(srcDir, "voice.mp4")
	pSilent := filepath.Join(srcDir, "silent.mp4")
	for _, p := range []string{pVoice, pSilent} {
		if err := os.WriteFile(p, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var mu sync.Mutex
	extractCalls := 0
	var shell *ShellState

	pool := media.NewPool(media.PoolOptions{
		CacheDir:    cacheDir,
		Workers:     1,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, filePath string) (media.ProbeResult, error) {
			hasAudio := filepath.Base(filePath) == "voice.mp4"
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, Duration: 10 * time.Second,
				HasAudio: hasAudio, Health: media.HealthNative,
			}, nil
		},
		ThumbFunc: stubThumbFunc,
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})
	defer pool.Close()

	shell = NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:    t.TempDir(),
			CacheDir:    cacheDir,
			Initial:     settings.Default(),
			InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			OpenVideo:        stubPreviewOpener,
			WaveformExtract: func(_ context.Context, _, videoPath, destPath string, _ time.Duration, bucketCount int) (media.Waveform, error) {
				mu.Lock()
				extractCalls++
				mu.Unlock()
				peaks := make([]uint8, bucketCount)
				for i := range peaks {
					if i%4 == 0 {
						peaks[i] = 220
					} else {
						peaks[i] = 90
					}
				}
				wf := media.Waveform{
					Path:     destPath,
					Peaks:    peaks,
					HasAudio: filepath.Base(videoPath) == "voice.mp4",
				}
				if err := media.SaveWaveformCache(destPath, wf); err != nil {
					return media.Waveform{}, err
				}
				return wf, nil
			},
		},
	})
	defer shell.Close()

	shell.MediaBin().ImportPaths([]string{pVoice, pSilent}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	var voiceID, silentID string
	for _, a := range pool.Snapshot() {
		if a.Name == "voice.mp4" {
			voiceID = a.ID
		} else {
			silentID = a.ID
		}
	}
	if !shell.Timeline().AppendAsset(voiceID) || !shell.Timeline().AppendAsset(silentID) {
		t.Fatal("failed to append clips")
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	deadline := time.Now().Add(2 * time.Second)
	for len(shell.Timeline().ActiveWaveformPaths()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for async waveform extraction")
		}
		time.Sleep(15 * time.Millisecond)
		tester.Frame()
	}

	mu.Lock()
	calls := extractCalls
	mu.Unlock()
	if calls != 1 {
		t.Fatalf("expected 1 waveform extraction (silent.mp4 has HasAudio=false), got %d", calls)
	}

	// Clicking in the ruler-attached waveform strip scrubs the playhead while preserving selected clip.
	selBefore := shell.Timeline().SelectedClipIDs()
	if len(selBefore) == 0 {
		t.Fatal("expected last appended clip to be selected")
	}
	canvasBounds, _, _ := shell.Timeline().TrackLaneVerticalSpan()
	rulerH, waveTop, waveH, _, _ := computeTrackLaneGeometry(mygoui.Rect{W: canvasBounds.W, H: canvasBounds.H})
	_ = rulerH
	vp := shell.Timeline().DisplayViewport()
	waveClickX := canvasBounds.X + float32(vp.TimeToX(5*time.Second))
	waveClickY := canvasBounds.Y + waveTop + waveH*0.5
	tester.ClickAt(waveClickX, waveClickY)
	tester.Frame()

	if diff := math.Abs((shell.Timeline().Playhead() - 5*time.Second).Seconds()); diff > 0.25 {
		t.Fatalf("expected clicking audio waveform lane to scrub playhead to ~5s, got %v", shell.Timeline().Playhead())
	}
	if selAfter := shell.Timeline().SelectedClipIDs(); !slices.Equal(selAfter, selBefore) {
		t.Fatalf("expected clicking audio lane to preserve selection %v, got %v", selBefore, selAfter)
	}

	// InvalidateWaveform drops cached entry and triggers re-extraction on next frame.
	shell.Timeline().InvalidateWaveform(pVoice)
	tester.Frame()
	deadline = time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		c := extractCalls
		mu.Unlock()
		if c >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for waveform re-extraction after InvalidateWaveform")
		}
		time.Sleep(15 * time.Millisecond)
		tester.Frame()
	}

	shell.Timeline().ResetWaveformCache()
	if got := len(shell.Timeline().ActiveWaveformPaths()); got != 0 {
		t.Fatalf("expected 0 active waveform paths after ResetWaveformCache, got %d", got)
	}
}

func TestTimelineUI_PlayheadScrubReusesCachedWaveformPathsAndInvalidatesOnZoom(t *testing.T) {
	srcDir := t.TempDir()
	pClip := filepath.Join(srcDir, "voice.mp4")
	if err := os.WriteFile(pClip, []byte("voice"), 0o644); err != nil {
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
				AvgFrameRate: 30, Duration: 20 * time.Second,
				HasAudio: true, AudioCodec: "aac", Health: media.HealthNative,
			}, nil
		},
		ThumbFunc: stubThumbFunc,
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})
	defer pool.Close()

	peaks := make([]uint8, 400)
	for i := range peaks {
		peaks[i] = uint8(60 + (i*37)%180)
	}
	shell = NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:    t.TempDir(),
			CacheDir:    t.TempDir(),
			Initial:     settings.Default(),
			InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract: func(_ context.Context, _, _, destPath string, _ time.Duration, _ int) (media.Waveform, error) {
				wf := media.Waveform{Path: destPath, Peaks: peaks, HasAudio: true}
				if err := media.SaveWaveformCache(destPath, wf); err != nil {
					return media.Waveform{}, err
				}
				return wf, nil
			},
			OpenVideo: stubPreviewOpener,
		},
	})
	defer shell.Close()

	shell.MediaBin().ImportPaths([]string{pClip}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if !shell.Timeline().AppendAsset(pool.Snapshot()[0].ID) {
		t.Fatal("failed to append clip")
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	deadline := time.Now().Add(2 * time.Second)
	for shell.Timeline().waveformPathRebuilds() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for initial waveform path build")
		}
		time.Sleep(10 * time.Millisecond)
		tester.Frame()
	}

	rebuildsAfterInit := shell.Timeline().waveformPathRebuilds()
	// Scrub playhead across 25 distinct positions: cached waveform polygons must NOT rebuild!
	for i := 1; i <= 25; i++ {
		shell.Timeline().SetPlayhead(time.Duration(i*500) * time.Millisecond)
		tester.Frame()
	}
	if got := shell.Timeline().waveformPathRebuilds(); got != rebuildsAfterInit {
		t.Fatalf("expected 0 waveform path rebuilds during 25 playhead scrubs, got %d -> %d", rebuildsAfterInit, got)
	}

	// Zooming changes clip pixel geometry -> waveform polygons must rebuild cleanly.
	shell.Timeline().ZoomByCenter(1.5, tester.Now(), false)
	tester.Frame()
	if got := shell.Timeline().waveformPathRebuilds(); got <= rebuildsAfterInit {
		t.Fatalf("expected waveform path rebuild after zoom change, stayed at %d", got)
	}
}

func TestTimelineUI_FilmstripLoadingShimmerAndFadeIn(t *testing.T) {
	srcDir := t.TempDir()
	pClip := filepath.Join(srcDir, "shimmer.mp4")
	if err := os.WriteFile(pClip, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	jpegBytes := makeTestJPEGBytes(t, media.FilmstripFrameWidth*4, media.FilmstripFrameHeight)

	gate := make(chan struct{})
	var closeGateOnce sync.Once
	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		CacheDir:    t.TempDir(),
		Workers:     1,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, _ string) (media.ProbeResult, error) {
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative,
			}, nil
		},
		ThumbFunc: stubThumbFunc,
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})
	defer pool.Close()

	shell = NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:    t.TempDir(),
			CacheDir:    t.TempDir(),
			Initial:     settings.Default(),
			InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:            pool,
			DetectEncoder:   stubDetectEncoder,
			WaveformExtract: stubWaveformExtract,
			OpenVideo:       stubPreviewOpener,
			FilmstripExtract: func(ctx context.Context, _, _, destPath string, _ time.Duration, _, _, _ int) (string, error) {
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
	if !shell.Timeline().AppendAsset(pool.Snapshot()[0].ID) {
		t.Fatal("failed to append clip")
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})

	// While filmstrip extraction is pending, loading shimmer animation keeps frames pending.
	tester.Frame()
	if !tester.FramePending() {
		t.Fatal("expected FramePending() == true while filmstrip loading shimmer is animating")
	}

	// Unblock extraction and wait until JPEG is decoded into cache.
	closeGateOnce.Do(func() { close(gate) })
	waitForCondition(t, "filmstrip decoded into bitmap", func() bool {
		tester.Advance(16 * time.Millisecond)
		tester.Frame()
		paths := shell.Timeline().ActiveFilmstripPaths()
		if len(paths) == 0 {
			return false
		}
		return shell.Timeline().hasDecodedFilmstrip(paths[0])
	})

	// Advance past fade-in duration so animation settles cleanly and static caching resumes.
	tester.Advance(theme.Motion.Standard + 30*time.Millisecond)
	tester.Frame()
	if tester.FramePending() {
		t.Fatal("expected FramePending() == false once filmstrip fade-in completes")
	}
}

func TestTimelineUI_ScrubNearRightEdgeAutoSmoothScrolls(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"long.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 120 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"long.mp4": 120 * time.Second,
	}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)
	id := assetIDByBaseName(pool, "long.mp4")
	if !shell.Timeline().AppendAsset(id) {
		t.Fatal("failed to append long.mp4")
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// Zoom in so horizontal scrollbar is active and ScrollX starts at 0.
	shell.Timeline().ZoomByCenter(6.0, tester.Now(), false)
	shell.Timeline().SetScrollX(0)
	tester.Frame()

	vp := shell.Timeline().DisplayViewport()
	if vp.MaxScrollX(shell.Timeline().TotalDuration()) <= 200 {
		t.Fatalf("expected large horizontal overflow for auto-scroll test, maxScroll=%v", vp.MaxScrollX(shell.Timeline().TotalDuration()))
	}
	fitRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyTimelineFitWindow))
	if !ok {
		t.Fatal("expected Fit button")
	}
	canvasLeftX := float32(1280) - float32(vp.Width)
	rulerY := fitRect.Y + fitRect.H + theme.Spacing.TimelineRulerHeight*0.5

	// Press inside ruler and drag near the right edge WITHOUT releasing.
	tester.Press(canvasLeftX+200, rulerY)
	rightEdgeX := canvasLeftX + float32(vp.Width) - 8
	tester.Move(rightEdgeX, rulerY)
	tester.Frame()

	scroll0 := shell.Timeline().DisplayViewport().ScrollX
	playhead0 := shell.Timeline().Playhead()

	// Hold pointer stationary near right edge across multiple frames -> auto smooth-scroll advances both ScrollX and Playhead.
	for range 10 {
		tester.Advance(16 * time.Millisecond)
		tester.Frame()
	}
	scroll1 := shell.Timeline().DisplayViewport().ScrollX
	playhead1 := shell.Timeline().Playhead()
	if scroll1 <= scroll0+20 {
		t.Fatalf("expected automatic smooth scroll right while holding near right edge: scroll0=%v scroll1=%v", scroll0, scroll1)
	}
	if playhead1 <= playhead0 {
		t.Fatalf("expected playhead to advance alongside right-edge auto-scroll: %v -> %v", playhead0, playhead1)
	}

	// Drag near left edge without releasing -> auto smooth-scroll returns left.
	leftEdgeX := canvasLeftX + 8
	tester.Move(leftEdgeX, rulerY)
	tester.Frame()
	for range 10 {
		tester.Advance(16 * time.Millisecond)
		tester.Frame()
	}
	scroll2 := shell.Timeline().DisplayViewport().ScrollX
	if scroll2 >= scroll1-10 {
		t.Fatalf("expected automatic smooth scroll left while holding near left edge: scroll1=%v scroll2=%v", scroll1, scroll2)
	}

	tester.Release(leftEdgeX, rulerY)
	tester.Frame()
}

func TestTimelineUI_ManyClipsFilmstripLoadingPreservesWaveformCache(t *testing.T) {
	srcDir := t.TempDir()
	jpegBytes := makeTestJPEGBytes(t, media.FilmstripFrameWidth*4, media.FilmstripFrameHeight)
	filePaths := make([]string, 0, 12)
	for i := range 12 {
		p := filepath.Join(srcDir, fmt.Sprintf("clip_%02d.mp4", i))
		if err := os.WriteFile(p, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
		filePaths = append(filePaths, p)
	}

	gate := make(chan struct{})
	var closeGateOnce sync.Once
	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		CacheDir:    t.TempDir(),
		Workers:     2,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, _ string) (media.ProbeResult, error) {
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative,
				HasAudio: true, AudioCodec: "aac", AudioSampleRate: 48000, AudioChannels: 2,
			}, nil
		},
		ThumbFunc: stubThumbFunc,
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})
	defer pool.Close()

	shell = NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:    t.TempDir(),
			CacheDir:    t.TempDir(),
			Initial:     settings.Default(),
			InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:          pool,
			DetectEncoder: stubDetectEncoder,
			OpenVideo:     stubPreviewOpener,
			WaveformExtract: func(_ context.Context, _, _, destPath string, _ time.Duration, _ int) (media.Waveform, error) {
				wf := media.Waveform{
					Path:     destPath,
					HasAudio: true,
					Peaks:    []uint8{40, 120, 200, 140, 80, 160, 220, 90},
				}
				if err := media.SaveWaveformCache(destPath, wf); err != nil {
					return media.Waveform{}, err
				}
				return wf, nil
			},
			FilmstripExtract: func(ctx context.Context, _, _, destPath string, _ time.Duration, _, _, _ int) (string, error) {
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
		},
	})
	defer shell.Close()
	defer closeGateOnce.Do(func() { close(gate) })

	shell.MediaBin().ImportPaths(filePaths, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	for _, a := range pool.Snapshot() {
		if !shell.Timeline().AppendAsset(a.ID) {
			t.Fatalf("failed to append %s", a.ID)
		}
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()
	shell.Timeline().ToggleFitToWindow(tester.Now(), false)
	tester.Frame()

	// Wait until all 12 waveforms are built once.
	waitForCondition(t, "waveforms built", func() bool {
		tester.Frame()
		return len(shell.Timeline().ActiveWaveformPaths()) == 12
	})
	tester.Frame()
	rebuildsBeforeFilmstrips := shell.Timeline().waveformPathRebuilds()
	if rebuildsBeforeFilmstrips == 0 {
		t.Fatal("expected initial waveform paths built")
	}

	// Release all 12 filmstrips and wait until every bitmap decodes.
	closeGateOnce.Do(func() { close(gate) })
	waitForCondition(t, "all 12 filmstrips decoded", func() bool {
		tester.Advance(16 * time.Millisecond)
		tester.Frame()
		paths := shell.Timeline().ActiveFilmstripPaths()
		if len(paths) < 12 {
			return false
		}
		return shell.Timeline().decodedFilmstripCount() == 12
	})

	// Filmstrip completion must NOT wipe wavePathCache and force waveform rebuilds.
	if got := shell.Timeline().waveformPathRebuilds(); got != rebuildsBeforeFilmstrips {
		t.Fatalf("expected filmstrip loads not to invalidate waveform path cache: before=%d after=%d",
			rebuildsBeforeFilmstrips, got)
	}
}

func TestTimelineUI_FilmstripShimmerAndFadeRepaintWithoutViewRebuilds(t *testing.T) {
	srcDir := t.TempDir()
	pClip := filepath.Join(srcDir, "repaint_shimmer.mp4")
	if err := os.WriteFile(pClip, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	jpegBytes := makeTestJPEGBytes(t, media.FilmstripFrameWidth*4, media.FilmstripFrameHeight)

	gate := make(chan struct{})
	var closeGateOnce sync.Once
	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		CacheDir:    t.TempDir(),
		Workers:     1,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, _ string) (media.ProbeResult, error) {
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative,
			}, nil
		},
		ThumbFunc: stubThumbFunc,
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})
	defer pool.Close()

	shell = NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:    t.TempDir(),
			CacheDir:    t.TempDir(),
			Initial:     settings.Default(),
			InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:            pool,
			DetectEncoder:   stubDetectEncoder,
			WaveformExtract: stubWaveformExtract,
			OpenVideo:       stubPreviewOpener,
			FilmstripExtract: func(ctx context.Context, _, _, destPath string, _ time.Duration, _, _, _ int) (string, error) {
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
	if !shell.Timeline().AppendAsset(pool.Snapshot()[0].ID) {
		t.Fatal("failed to append clip")
	}

	var renderCalls atomic.Int32
	tester := mygoui.NewTester(func(c *mygoui.Context) {
		renderCalls.Add(1)
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// Settle initial clip insert reflow animation so only filmstrip shimmer remains active.
	tester.Advance(theme.Motion.Smooth + 30*time.Millisecond)
	buildsBeforeShimmer := renderCalls.Load()

	// Shimmer animation must advance purely via repaintParts without full RenderShell rebuilds.
	for i := range 6 {
		tester.Advance(16 * time.Millisecond)
		if !tester.FramePending() {
			t.Fatalf("expected FramePending() == true during shimmer tick %d", i)
		}
	}
	if got := renderCalls.Load(); got != buildsBeforeShimmer {
		t.Fatalf("expected 0 RenderShell rebuilds during shimmer animation, got %d (before=%d after=%d)",
			got-buildsBeforeShimmer, buildsBeforeShimmer, got)
	}

	// Unblock extraction and wait off-thread until Prefetch decodes the bitmap into cache.
	closeGateOnce.Do(func() { close(gate) })
	waitForCondition(t, "filmstrip prefetched off-thread", func() bool {
		paths := shell.Timeline().ActiveFilmstripPaths()
		return len(paths) > 0 && shell.Timeline().hasDecodedFilmstrip(paths[0])
	})

	// Process the single Invalidate() from Prefetch completion -> exactly 1 RenderShell rebuild.
	tester.Advance(16 * time.Millisecond)
	buildsAfterDecode := renderCalls.Load()
	if buildsAfterDecode != buildsBeforeShimmer+1 {
		t.Fatalf("expected exactly 1 RenderShell rebuild after Prefetch decode, got %d (before=%d after=%d)",
			buildsAfterDecode-buildsBeforeShimmer, buildsBeforeShimmer, buildsAfterDecode)
	}
	if !tester.FramePending() {
		t.Fatal("expected FramePending() == true while fade-in veil is active")
	}

	// Fade-in continues via repaintParts with 0 RenderShell rebuilds and settles cleanly.
	for range 4 {
		tester.Advance(20 * time.Millisecond)
		if !tester.FramePending() {
			t.Fatal("expected FramePending() == true mid-fade")
		}
	}
	if got := renderCalls.Load(); got != buildsAfterDecode {
		t.Fatalf("expected 0 RenderShell rebuilds during fade-in, got %d", got-buildsAfterDecode)
	}

	tester.Advance(theme.Motion.Standard + 30*time.Millisecond)
	if tester.FramePending() {
		t.Fatal("expected FramePending() == false once fade-in completes")
	}
	if got := renderCalls.Load(); got != buildsAfterDecode {
		t.Fatalf("expected 0 RenderShell rebuilds on fade settle, got %d", got-buildsAfterDecode)
	}
}

func TestTimelineUI_StaggeredWaveformCompletionsPreserveCachedPaths(t *testing.T) {
	srcDir := t.TempDir()
	gates := make(map[string]chan struct{}, 3)
	closeOnce := make(map[string]*sync.Once, 3)
	paths := make([]string, 0, 3)
	for i := range 3 {
		p := filepath.Join(srcDir, fmt.Sprintf("wf_%d.mp4", i))
		if err := os.WriteFile(p, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
		gates[media.NormalizePathKey(p)] = make(chan struct{})
		closeOnce[media.NormalizePathKey(p)] = &sync.Once{}
		paths = append(paths, p)
	}
	defer func() {
		for k, ch := range gates {
			closeOnce[k].Do(func() { close(ch) })
		}
	}()

	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		CacheDir:    t.TempDir(),
		Workers:     2,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, _ string) (media.ProbeResult, error) {
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative,
				HasAudio: true, AudioCodec: "aac", AudioSampleRate: 48000, AudioChannels: 2,
			}, nil
		},
		ThumbFunc: stubThumbFunc,
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})
	defer pool.Close()

	shell = NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:    t.TempDir(),
			CacheDir:    t.TempDir(),
			Initial:     settings.Default(),
			InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			OpenVideo:        stubPreviewOpener,
			WaveformExtract: func(ctx context.Context, _, videoPath, destPath string, _ time.Duration, _ int) (media.Waveform, error) {
				key := media.NormalizePathKey(videoPath)
				if ch := gates[key]; ch != nil {
					select {
					case <-ch:
					case <-ctx.Done():
						return media.Waveform{}, ctx.Err()
					}
				}
				wf := media.Waveform{
					Path:     destPath,
					HasAudio: true,
					Peaks:    []uint8{40, 120, 200, 140, 80, 160, 220, 90},
				}
				if err := media.SaveWaveformCache(destPath, wf); err != nil {
					return media.Waveform{}, err
				}
				return wf, nil
			},
		},
	})
	defer shell.Close()

	shell.MediaBin().ImportPaths(paths, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	for _, a := range pool.Snapshot() {
		if !shell.Timeline().AppendAsset(a.ID) {
			t.Fatalf("failed to append %s", a.ID)
		}
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()
	shell.Timeline().ToggleFitToWindow(tester.Now(), false)
	tester.Frame()

	if got := shell.Timeline().waveformPathRebuilds(); got != 0 {
		t.Fatalf("expected 0 waveform path rebuilds while all waveforms are pending, got %d", got)
	}

	for idx, p := range paths {
		key := media.NormalizePathKey(p)
		closeOnce[key].Do(func() { close(gates[key]) })
		wantReady := idx + 1
		waitForCondition(t, fmt.Sprintf("waveform %d ready", wantReady), func() bool {
			return len(shell.Timeline().ActiveWaveformPaths()) == wantReady
		})
		tester.Frame()
		if got := shell.Timeline().waveformPathRebuilds(); got != uint64(wantReady) {
			t.Fatalf("step %d: expected exactly %d cumulative waveform path builds (no prior cache wipe), got %d",
				wantReady, wantReady, got)
		}
	}
}

func TestTimelineUI_KeyDDeletesOnlySelectedClips(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 4 * time.Second, Health: media.HealthNative},
		"b.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 4 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"a.mp4": 4 * time.Second,
		"b.mp4": 4 * time.Second,
	}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)
	shell.Timeline().AppendAsset(assetIDByBaseName(pool, "a.mp4"))
	shell.Timeline().AppendAsset(assetIDByBaseName(pool, "b.mp4"))

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	// Select media asset in left bin while no timeline clip is selected -> KeyD does nothing.
	if err := tester.Click("a.mp4"); err != nil {
		t.Fatalf("click a.mp4 failed: %v", err)
	}
	tester.Key(0, mygoui.KeyD)
	tester.Frame()
	if len(pool.Snapshot()) != 2 || len(shell.Timeline().Clips()) != 2 {
		t.Fatalf("expected KeyD with no selected timeline clip to preserve media bin (2) and timeline (2), got pool=%d clips=%d",
			len(pool.Snapshot()), len(shell.Timeline().Clips()))
	}

	// Select the 2nd timeline clip and press KeyD -> deletes selected clip with gapless reflow.
	fitRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyTimelineFitWindow))
	if !ok {
		t.Fatal("expected Fit button")
	}
	vp := shell.Timeline().DisplayViewport()
	canvasLeftX := float32(1280) - float32(vp.Width)
	laneMidY := fitRect.Y + fitRect.H + 5 + shell.Timeline().lastLaneTop + shell.Timeline().lastClipH*0.5
	clip1MidX := canvasLeftX + float32(vp.TimeToX(6*time.Second))
	tester.ClickAt(clip1MidX, laneMidY)
	tester.Frame()

	tester.Key(0, mygoui.KeyD)
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	clips := shell.Timeline().Clips()
	assertGaplessClips(t, clips, "a.mp4")

	// Undo restores the deleted clip cleanly.
	tester.Key(mygoui.Ctrl, mygoui.KeyZ)
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()
	assertGaplessClips(t, shell.Timeline().Clips(), "a.mp4", "b.mp4")
}

func TestTimelineUI_UndoRedoPreservesCurrentPlayhead(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
		"b.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"a.mp4": 10 * time.Second,
		"b.mp4": 10 * time.Second,
	}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)
	idA := assetIDByBaseName(pool, "a.mp4")
	idB := assetIDByBaseName(pool, "b.mp4")
	if !shell.Timeline().AppendAsset(idA) {
		t.Fatal("failed to append a.mp4")
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	// 1. Split at 3s, advance playhead to 7.5s, start playback, and press Ctrl+Z:
	// the split must undo cleanly while keeping playhead at 7.5s and avoiding backward seek.
	shell.Timeline().SetPlayhead(3 * time.Second)
	if !shell.Timeline().SplitAtPlayhead(tester.Now(), false) {
		t.Fatal("expected split at 3s to succeed")
	}
	if shell.Timeline().ClipCount() != 2 {
		t.Fatalf("expected 2 clips after split, got %d", shell.Timeline().ClipCount())
	}

	shell.Timeline().SetPlayhead(7500 * time.Millisecond)
	shell.Preview().Play()
	tester.Frame()
	aPlayers := factory.openedByBase("a.mp4")
	if len(aPlayers) == 0 {
		t.Fatal("expected player opened for a.mp4")
	}
	activePlayer := aPlayers[len(aPlayers)-1]
	activePlayer.setPosition(7500 * time.Millisecond)
	seeksBeforeUndo := activePlayer.seekCount()

	tester.Key(mygoui.Ctrl, mygoui.KeyZ)
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	if shell.Timeline().ClipCount() != 1 {
		t.Fatalf("expected 1 merged clip after Ctrl+Z, got %d", shell.Timeline().ClipCount())
	}
	if got := shell.Timeline().Playhead(); got != 7500*time.Millisecond {
		t.Fatalf("expected playhead preserved at 7.5s after Ctrl+Z, got %v", got)
	}
	if !shell.Preview().Playing() {
		t.Fatal("expected playback to stay active after undoing split")
	}
	if activePlayer.seekCount() != seeksBeforeUndo {
		t.Fatalf("expected contiguous playback without backward re-seek on split undo: seeks before=%d after=%d",
			seeksBeforeUndo, activePlayer.seekCount())
	}

	// 2. Move playhead to 8.5s and press Ctrl+Shift+Z (Redo): playhead stays at 8.5s.
	shell.Preview().Pause()
	shell.Timeline().SetPlayhead(8500 * time.Millisecond)
	tester.Frame()
	tester.Key(mygoui.Ctrl|mygoui.Shift, mygoui.KeyZ)
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	if shell.Timeline().ClipCount() != 2 {
		t.Fatalf("expected 2 clips after Redo, got %d", shell.Timeline().ClipCount())
	}
	if got := shell.Timeline().Playhead(); got != 8500*time.Millisecond {
		t.Fatalf("expected playhead preserved at 8.5s after Redo, got %v", got)
	}

	// 3. Append b.mp4 (total 20s), seek to 16s, undo append (total shrinks to 10s) -> clamps cleanly to 10s.
	if !shell.Timeline().AppendAsset(idB) {
		t.Fatal("failed to append b.mp4")
	}
	shell.Timeline().SetPlayhead(16 * time.Second)
	tester.Frame()
	tester.Key(mygoui.Ctrl, mygoui.KeyZ)
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	if got := shell.Timeline().TotalDuration(); got != 10*time.Second {
		t.Fatalf("expected total 10s after undoing b.mp4 append, got %v", got)
	}
	if got := shell.Timeline().Playhead(); got != 10*time.Second {
		t.Fatalf("expected playhead clamped to 10s when undo shrinks timeline, got %v", got)
	}
}

func TestTimelineUI_DeleteSpecificSplitPointByHandleContextMenuAndShortcut(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 15 * time.Second, Health: media.HealthNative},
		"b.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 5 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"a.mp4": 15 * time.Second,
		"b.mp4": 5 * time.Second,
	}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)
	if !shell.Timeline().AppendAsset(assetIDByBaseName(pool, "a.mp4")) ||
		!shell.Timeline().AppendAsset(assetIDByBaseName(pool, "b.mp4")) {
		t.Fatal("failed to append test assets")
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	for _, cut := range []time.Duration{4 * time.Second, 9 * time.Second, 12 * time.Second} {
		shell.Timeline().SetPlayhead(cut)
		if !shell.Timeline().SplitAtPlayhead(tester.Now(), false) {
			t.Fatalf("failed to split at %v", cut)
		}
	}
	tester.Frame()

	fitRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyTimelineFitWindow))
	if !ok {
		t.Fatal("expected Fit button in toolbar")
	}
	vp := shell.Timeline().DisplayViewport()
	canvasLeftX := float32(1280) - float32(vp.Width)
	canvasTopY := fitRect.Y + fitRect.H + 5
	handleY := canvasTopY + splitHandleCenterY(shell.Timeline().lastLaneTop, shell.Timeline().lastClipH)
	midY := canvasTopY + shell.Timeline().lastLaneTop + shell.Timeline().lastClipH*0.5

	// 1. Hover & click the 9s split handle on the canvas -> deletes ONLY the 9s split point.
	seam9WinX := canvasLeftX + float32(vp.TimeToX(9*time.Second))
	tester.Move(seam9WinX, handleY)
	tester.Advance(theme.Motion.Fast + 20*time.Millisecond)
	tester.Frame()
	if tester.Cursor() != mygoui.CursorPointer {
		t.Fatalf("expected CursorPointer when hovering split handle, got %v", tester.Cursor())
	}
	tester.ClickAt(seam9WinX, handleY)
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	pts := shell.Timeline().Track().SplitPoints()
	if len(pts) != 2 || pts[0].Time != 4*time.Second || pts[1].Time != 12*time.Second {
		t.Fatalf("expected 9s split deleted leaving [4s, 12s], got %+v", pts)
	}

	// 2. Right-click the 4s split seam -> context menu opens -> click "删除分割点" -> deletes 4s split point.
	seam4WinX := canvasLeftX + float32(vp.TimeToX(4*time.Second))
	tester.RightClickAt(seam4WinX, midY)
	tester.Advance(theme.Motion.Fast + 20*time.Millisecond)
	tester.Frame()

	deleteSplitLabel := i18n.T(i18n.LangZhCN, i18n.KeyTimelineContextDeleteSplit)
	if !tester.HasText(deleteSplitLabel) || !tester.HasText("00:00:04.00") {
		t.Fatalf("expected context menu item %q with 00:00:04.00, got texts %q", deleteSplitLabel, tester.Texts())
	}
	if err := tester.Click(deleteSplitLabel); err != nil {
		t.Fatalf("click context menu %q failed: %v", deleteSplitLabel, err)
	}
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	pts = shell.Timeline().Track().SplitPoints()
	if len(pts) != 1 || pts[0].Time != 12*time.Second {
		t.Fatalf("expected 4s split deleted leaving [12s], got %+v", pts)
	}

	// 3. Move playhead to 12s and press M -> deletes remaining 12s split point.
	shell.Timeline().SetPlayhead(12 * time.Second)
	tester.Frame()
	tester.Key(0, mygoui.KeyM)
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	if got := shell.Timeline().Track().SplitPoints(); len(got) != 0 {
		t.Fatalf("expected all split points deleted after M at 12s, got %+v", got)
	}
	assertGaplessClips(t, shell.Timeline().Clips(), "a.mp4", "b.mp4")

	// 4. Right-clicking boundary between different assets (a.mp4 / b.mp4 at 15s) does NOT offer Delete Split Point.
	seam15WinX := canvasLeftX + float32(vp.TimeToX(15*time.Second))
	tester.RightClickAt(seam15WinX, midY)
	tester.Advance(theme.Motion.Fast + 20*time.Millisecond)
	tester.Frame()
	if tester.HasText(deleteSplitLabel) {
		t.Fatalf("did not expect %q on different-asset boundary at 15s", deleteSplitLabel)
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyTimelineContextDeleteClip)) {
		t.Fatalf("expected clip context menu item %q on clip boundary, got texts %q",
			i18n.T(i18n.LangZhCN, i18n.KeyTimelineContextDeleteClip), tester.Texts())
	}
}
