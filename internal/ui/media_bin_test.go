package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/settings"
	"tiny-cut/internal/ui/theme"
)

func TestMediaBinUI_DropNaturalOrderHealthErrorsAndRefConfirm(t *testing.T) {
	srcDir := t.TempDir()
	nestedDir := filepath.Join(srcDir, "sub")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}

	p10 := filepath.Join(srcDir, "10.mp4")
	p2 := filepath.Join(nestedDir, "2.mkv")
	p1 := filepath.Join(srcDir, "1.mp4")
	pBad := filepath.Join(srcDir, "99_corrupt.mp4")
	pTxt := filepath.Join(srcDir, "readme.txt")
	for _, p := range []string{p10, p2, p1, pBad, pTxt} {
		if err := os.WriteFile(p, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var shell *ShellState
	imported := make(chan struct{}, 1)
	pool := media.NewPool(media.PoolOptions{
		CacheDir: filepath.Join(t.TempDir(), "cache"),
		Workers:  2,
		GetBinaries: func() media.Binaries {
			return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"}
		},
		ProbeFunc: func(_ context.Context, _, filePath string) (media.ProbeResult, error) {
			switch filepath.Base(filePath) {
			case "1.mp4":
				return media.ProbeResult{
					Width: 1920, Height: 1080, VideoCodec: "h264",
					AvgFrameRate: 30, Duration: 12 * time.Second, Health: media.HealthNative,
				}, nil
			case "2.mkv":
				return media.ProbeResult{
					Width: 1920, Height: 1080, VideoCodec: "h264",
					AvgFrameRate: 30, Duration: 8 * time.Second, Health: media.HealthRemux,
				}, nil
			case "10.mp4":
				return media.ProbeResult{
					Width: 1280, Height: 720, VideoCodec: "h264",
					AvgFrameRate: 28, RealFrameRate: 30, IsVFR: true, Duration: 20 * time.Second, Health: media.HealthTranscode,
				}, nil
			default:
				return media.ProbeResult{}, &media.ProbeError{
					Kind:   media.ProbeErrCorruptOrUnsupported,
					RawLog: "ffprobe stderr: Invalid data found when processing input",
					Err:    errors.New("exit status 1"),
				}
			}
		},
		ThumbFunc: stubThumbFunc,
		OnChange: func() {
			select {
			case imported <- struct{}{}:
			default:
			}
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
		Dialogs: ShellDialogs{
			PickFiles: func() ([]string, error) {
				return []string{p1}, nil
			},
		},
	})
	defer shell.Close()

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// Empty state shows drop guidance.
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaBinEmptyTitle)) {
		t.Fatal("expected empty media bin drop title before import")
	}

	// Drop folder + duplicate + non-video file into the workspace.
	if !tester.DropFiles(200, 300, srcDir, p10, pTxt) {
		t.Fatal("expected workspace body to accept dropped files")
	}
	select {
	case <-imported:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async drop import")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle failed: %v", err)
	}
	tester.Advance(theme.Motion.Fast + 20*time.Millisecond)
	tester.Frame()

	// Verify natural sort order inside pool: 1.mp4, 2.mkv, 10.mp4, 99_corrupt.mp4.
	snap := pool.Snapshot()
	if len(snap) != 4 {
		t.Fatalf("expected 4 unique video assets, got %d", len(snap))
	}
	if snap[0].Name != "1.mp4" || snap[1].Name != "2.mkv" || snap[2].Name != "10.mp4" || snap[3].Name != "99_corrupt.mp4" {
		t.Fatalf("unexpected natural order: %+v", []string{snap[0].Name, snap[1].Name, snap[2].Name, snap[3].Name})
	}

	// Verify health badges and monospace spec summaries render.
	for _, wantText := range []string{
		i18n.T(i18n.LangZhCN, i18n.KeyMediaHealthNative),
		i18n.T(i18n.LangZhCN, i18n.KeyMediaHealthRemux),
		i18n.T(i18n.LangZhCN, i18n.KeyMediaHealthTranscode),
		"1080p · 30fps · H.264",
		i18n.T(i18n.LangZhCN, i18n.KeyMediaErrCorrupt),
	} {
		if !tester.HasText(wantText) {
			t.Fatalf("expected text %q in media bin UI; texts=%v", wantText, tester.Texts())
		}
	}

	// Raw error log is collapsed by default, then revealed by clicking Show Log.
	if tester.HasText("Invalid data found when processing input") {
		t.Fatal("expected raw ffprobe stderr log to be collapsed by default")
	}
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaShowLog)); err != nil {
		t.Fatalf("click show log failed: %v", err)
	}
	foundRaw := false
	for _, txt := range tester.Texts() {
		if strings.Contains(txt, "Invalid data found when processing input") {
			foundRaw = true
			break
		}
	}
	if !foundRaw {
		t.Fatal("expected raw ffprobe stderr log after expanding log drawer")
	}

	// Mark 1.mp4 as referenced twice on the timeline.
	pool.SetRefCount(snap[0].ID, 2)
	tester.Frame()
	if !tester.HasText("×2") {
		t.Fatal("expected ×2 reference badge on 1.mp4")
	}

	// Select 1.mp4 and click Remove -> should open confirmation modal because RefCount == 2.
	if err := tester.Click("1.mp4"); err != nil {
		t.Fatalf("click 1.mp4 failed: %v", err)
	}
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaBinRemove)); err != nil {
		t.Fatalf("click remove failed: %v", err)
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaConfirmRemoveTitle)) {
		t.Fatal("expected confirmation modal when removing referenced asset")
	}

	// Cancel keeps 1.mp4 in the pool.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaConfirmCancel)); err != nil {
		t.Fatalf("click cancel failed: %v", err)
	}
	tester.Advance(theme.Motion.Standard * 2)
	tester.Frame()
	if _, ok := pool.AssetByID(snap[0].ID); !ok {
		t.Fatal("expected canceled removal to keep 1.mp4")
	}

	// Clear Unused opens a confirmation modal listing the 3 unused items (2.mkv, 10.mp4, 99_corrupt.mp4).
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaBinClearUnused)); err != nil {
		t.Fatalf("click clear unused failed: %v", err)
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaConfirmClearUnusedTitle)) {
		t.Fatal("expected confirmation modal when clearing unused assets")
	}
	if !tester.HasText(i18n.Tf(i18n.LangZhCN, i18n.KeyMediaConfirmClearUnusedBody, 3)) {
		t.Fatal("expected clear-unused modal summary for 3 assets")
	}
	if pending := shell.MediaBin().PendingRemoveIDs(); len(pending) != 3 ||
		pending[0] != snap[1].ID || pending[1] != snap[2].ID || pending[2] != snap[3].ID {
		t.Fatalf("expected pending clear-unused IDs [2.mkv, 10.mp4, 99_corrupt.mp4], got %v", pending)
	}

	// Cancel keeps all 4 items.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaConfirmCancel)); err != nil {
		t.Fatalf("click cancel clear unused failed: %v", err)
	}
	tester.Advance(theme.Motion.Standard * 2)
	tester.Frame()
	if len(pool.Snapshot()) != 4 {
		t.Fatalf("expected 4 items kept after canceling clear unused, got %d", len(pool.Snapshot()))
	}

	// Confirm Clear Unused removes the 3 unreferenced assets while keeping 1.mp4.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaBinClearUnused)); err != nil {
		t.Fatalf("click clear unused failed: %v", err)
	}
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaConfirmClearUnusedAction)); err != nil {
		t.Fatalf("click confirm clear unused failed: %v", err)
	}
	tester.Advance(theme.Motion.Standard * 2)
	tester.Frame()
	if remaining := pool.Snapshot(); len(remaining) != 1 || remaining[0].ID != snap[0].ID {
		t.Fatalf("expected only referenced 1.mp4 to remain after Clear Unused, got %+v", remaining)
	}

	// Confirm removal deletes the referenced asset.
	if err := tester.Click("1.mp4"); err != nil {
		t.Fatalf("click 1.mp4 failed: %v", err)
	}
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaBinRemove)); err != nil {
		t.Fatalf("click remove failed: %v", err)
	}
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaConfirmRemoveAction)); err != nil {
		t.Fatalf("click confirm remove failed: %v", err)
	}
	if remaining := pool.Snapshot(); len(remaining) != 0 {
		t.Fatalf("expected pool to be empty after confirmed removal, got %d items", len(remaining))
	}
}

func TestMediaBinUI_FilePickerAndCtrlMultiSelectRemoval(t *testing.T) {
	srcDir := t.TempDir()
	p1 := filepath.Join(srcDir, "alpha.mp4")
	p2 := filepath.Join(srcDir, "beta.mp4")
	p3 := filepath.Join(srcDir, "gamma.mp4")
	for _, p := range []string{p1, p2, p3} {
		if err := os.WriteFile(p, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var shell *ShellState
	imported := make(chan struct{}, 1)
	pool := media.NewPool(media.PoolOptions{
		Workers:     2,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, _ string) (media.ProbeResult, error) {
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, Duration: 5 * time.Second, Health: media.HealthNative,
			}, nil
		},
		ThumbFunc: stubThumbFunc,
		OnChange: func() {
			select {
			case imported <- struct{}{}:
			default:
			}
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
		Dialogs: ShellDialogs{
			PickFiles: func() ([]string, error) {
				return []string{p1, p2, p3}, nil
			},
		},
	})
	defer shell.Close()

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// Click Add button in header to trigger PickFiles.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaBinAdd)); err != nil {
		t.Fatalf("click Add button failed: %v", err)
	}
	select {
	case <-imported:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for PickFiles import to enqueue")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	tester.Advance(theme.Motion.Fast + 20*time.Millisecond)
	tester.Frame()

	if len(pool.Snapshot()) != 3 {
		t.Fatalf("expected 3 assets imported via picker, got %d", len(pool.Snapshot()))
	}

	// Select alpha.mp4, Shift+Click gamma.mp4 to select all 3, then Ctrl+Click beta.mp4 to toggle it off.
	if err := tester.Click("alpha.mp4"); err != nil {
		t.Fatal(err)
	}
	if err := tester.ClickWith(mygoui.Shift, "gamma.mp4"); err != nil {
		t.Fatal(err)
	}
	if got := len(shell.MediaBin().SelectedIDs()); got != 3 {
		t.Fatalf("expected 3 selected assets after Shift+Click range, got %d", got)
	}
	if err := tester.ClickWith(mygoui.Ctrl, "beta.mp4"); err != nil {
		t.Fatal(err)
	}
	if got := len(shell.MediaBin().SelectedIDs()); got != 2 {
		t.Fatalf("expected 2 selected assets after Ctrl+Click toggle, got %d", got)
	}

	// Press Delete -> opens multi-remove confirmation modal listing alpha.mp4 and gamma.mp4.
	tester.Key(0, mygoui.KeyDelete)
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaConfirmRemoveMultiTitle)) {
		t.Fatal("expected confirmation modal when removing multiple selected assets")
	}
	if !tester.HasText(i18n.Tf(i18n.LangZhCN, i18n.KeyMediaConfirmRemoveMultiBody, 2)) {
		t.Fatal("expected multi-remove modal body for 2 assets")
	}
	if pending := shell.MediaBin().PendingRemoveIDs(); len(pending) != 2 {
		t.Fatalf("expected 2 pending items in multi-remove modal, got %v", pending)
	}
	tester.Advance(theme.Motion.Standard * 2)
	tester.Frame()
	if bodyRect, ok := tester.Find(i18n.Tf(i18n.LangZhCN, i18n.KeyMediaConfirmRemoveMultiBody, 2)); ok {
		if cancelRect, ok2 := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyMediaConfirmCancel)); ok2 {
			listRegionHeight := cancelRect.Y - (bodyRect.Y + bodyRect.H)
			if listRegionHeight <= 0 || listRegionHeight > 105 {
				t.Fatalf("expected 2-item preview list to shrink-wrap tightly without blank space, got region height=%v (body=%+v cancel=%+v)",
					listRegionHeight, bodyRect, cancelRect)
			}
		}
	}

	// Cancel keeps all 3 items.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaConfirmCancel)); err != nil {
		t.Fatalf("click cancel multi-remove failed: %v", err)
	}
	tester.Advance(theme.Motion.Standard * 2)
	tester.Frame()
	if len(pool.Snapshot()) != 3 {
		t.Fatalf("expected all 3 items kept after canceling multi-remove, got %d", len(pool.Snapshot()))
	}

	// Press Delete again and confirm -> removes alpha.mp4 & gamma.mp4, keeping beta.mp4.
	tester.Key(0, mygoui.KeyDelete)
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaConfirmRemoveAction)); err != nil {
		t.Fatalf("click confirm multi-remove failed: %v", err)
	}
	tester.Advance(theme.Motion.Standard * 2)
	tester.Frame()

	remaining := pool.Snapshot()
	if len(remaining) != 1 || remaining[0].Name != "beta.mp4" {
		t.Fatalf("expected only beta.mp4 to remain after multi-select removal, got %+v", remaining)
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaBinTitle)) {
		t.Fatal("expected media bin header to stay rendered after Delete shortcut")
	}

	// Single unreferenced selection removes immediately without confirmation modal.
	if err := tester.Click("beta.mp4"); err != nil {
		t.Fatal(err)
	}
	tester.Key(0, mygoui.KeyDelete)
	if shell.MediaBin().ConfirmOpen() {
		t.Fatal("expected single unreferenced removal not to open confirmation modal")
	}
	if len(pool.Snapshot()) != 0 {
		t.Fatalf("expected empty pool after single unreferenced delete, got %d", len(pool.Snapshot()))
	}
}

func TestMediaBinUI_SidebarMinWidthClamped(t *testing.T) {
	shell := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:    t.TempDir(),
			CacheDir:    t.TempDir(),
			Initial:     settings.Default(),
			InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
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

	// Drag the vertical split divider far left (below SidebarMinWidth).
	dividerX := theme.Spacing.SidebarDefaultWidth
	tester.Press(dividerX, 300)
	tester.Move(40, 300)
	tester.Release(40, 300)
	tester.Frame()

	if got := shell.SidebarWidth(); got < theme.Spacing.SidebarMinWidth {
		t.Fatalf("expected sidebar width clamped to >= %v, got %v", theme.Spacing.SidebarMinWidth, got)
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaBinTitle)) {
		t.Fatal("expected media bin header to remain visible when divider is dragged left")
	}
}

func TestMediaBinUI_ConfirmListShrinkWrapsAndCapsAtMaxHeight(t *testing.T) {
	srcDir := t.TempDir()
	paths := make([]string, 0, 15)
	for i := 1; i <= 15; i++ {
		p := filepath.Join(srcDir, "clip_"+string(rune('a'+i-1))+".mp4")
		if err := os.WriteFile(p, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}

	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		Workers:     2,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, _ string) (media.ProbeResult, error) {
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, Duration: 5 * time.Second, Health: media.HealthNative,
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
	shell.MediaBin().ImportPaths(paths, mygoui.Services{})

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

	// Clear unused opens modal with 15 items; modal height stays bounded by ConfirmListMaxHeight.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaBinClearUnused)); err != nil {
		t.Fatal(err)
	}
	tester.Advance(theme.Motion.Standard * 2)
	tester.Frame()

	bodyRect, okBody := tester.Find(i18n.Tf(i18n.LangZhCN, i18n.KeyMediaConfirmClearUnusedBody, 15))
	cancelRect, okCancel := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyMediaConfirmCancel))
	if !okBody || !okCancel {
		t.Fatal("expected modal summary and cancel button for 15-item list")
	}
	listRegionHeight := cancelRect.Y - (bodyRect.Y + bodyRect.H)
	if listRegionHeight <= 0 || listRegionHeight > theme.Spacing.ConfirmListMaxHeight+40 {
		t.Fatalf("expected 15-item confirm list to cap around ConfirmListMaxHeight (%v), got %v",
			theme.Spacing.ConfirmListMaxHeight, listRegionHeight)
	}
}

func TestMediaBinUI_ScopedLoadingBlocksSidebarOnly(t *testing.T) {
	srcDir := t.TempDir()
	p1 := filepath.Join(srcDir, "one.mp4")
	if err := os.WriteFile(p1, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}

	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		Workers:     1,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, _ string) (media.ProbeResult, error) {
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, Duration: 5 * time.Second, Health: media.HealthNative,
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

	var pickerCalls int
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
		Dialogs: ShellDialogs{
			PickFiles: func() ([]string, error) {
				pickerCalls++
				return nil, nil
			},
		},
	})
	defer shell.Close()
	shell.MediaBin().ImportPaths([]string{p1}, mygoui.Services{})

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

	// Select one.mp4 and begin nested busy operations on the left sidebar.
	if err := tester.Click("one.mp4"); err != nil {
		t.Fatal(err)
	}
	doneImport := shell.MediaBin().BeginBusy(i18n.KeyMediaBinLoadingImport)
	doneDefault := shell.MediaBin().BeginBusy(i18n.KeyMediaBinLoadingDefault)
	tester.Advance(theme.Motion.Fast)
	tester.Frame()

	if !shell.MediaBin().Busy() {
		t.Fatal("expected MediaBinState.Busy()=true")
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaBinLoadingDefault)) {
		t.Fatal("expected top nested loading label in sidebar overlay")
	}

	// Sidebar actions & Delete shortcut must be blocked while busy.
	_ = tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaBinAdd))
	if pickerCalls != 0 {
		t.Fatalf("expected Add button to be blocked by sidebar loading overlay, got %d calls", pickerCalls)
	}
	tester.Key(0, mygoui.KeyDelete)
	if len(pool.Snapshot()) != 1 {
		t.Fatal("expected Delete shortcut to be blocked while sidebar is busy")
	}

	// Global UI outside the left sidebar (e.g. title bar theme toggle) must remain interactive.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyToggleThemeLight)); err != nil {
		t.Fatalf("expected title bar theme toggle outside sidebar to stay clickable, got: %v", err)
	}
	if got := shell.Settings().Theme; got != theme.ModeLight {
		t.Fatalf("expected global theme toggle to switch to ModeLight while sidebar busy, got %q", got)
	}

	// Releasing inner busy restores outer import label; releasing outer (idempotently twice) clears overlay.
	doneDefault()
	tester.Frame()
	if !shell.MediaBin().Busy() || !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaBinLoadingImport)) {
		t.Fatal("expected outer import loading label after inner busy released")
	}

	doneImport()
	doneImport()
	tester.Advance(theme.Motion.Fast + 20*time.Millisecond)
	tester.Frame()
	if shell.MediaBin().Busy() {
		t.Fatal("expected MediaBinState.Busy()=false after all busy handles released")
	}
	if tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaBinLoadingImport)) {
		t.Fatal("expected loading overlay to unmount after fade out")
	}

	// Sidebar Delete shortcut works again once loading finishes.
	tester.Key(0, mygoui.KeyDelete)
	if len(pool.Snapshot()) != 0 {
		t.Fatal("expected Delete shortcut to work once sidebar loading finishes")
	}
}

func TestMediaBinUI_RemoveCardAnimatesExitAndSiblingReflow(t *testing.T) {
	srcDir := t.TempDir()
	pA := filepath.Join(srcDir, "a.mp4")
	pB := filepath.Join(srcDir, "b.mp4")
	for _, p := range []string{pA, pB} {
		if err := os.WriteFile(p, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		Workers:     2,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, _ string) (media.ProbeResult, error) {
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, Duration: 5 * time.Second, Health: media.HealthNative,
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
	shell.MediaBin().ImportPaths([]string{pA, pB}, mygoui.Services{})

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

	initialB, ok := tester.Find("b.mp4")
	if !ok {
		t.Fatal("expected b.mp4 to be laid out")
	}

	// Delete a.mp4 -> triggers exit animation on a.mp4 and upward reflow on b.mp4.
	if err := tester.Click("a.mp4"); err != nil {
		t.Fatal(err)
	}
	tester.Key(0, mygoui.KeyDelete)
	if !tester.FramePending() {
		t.Fatal("expected active transition frames after deleting a.mp4")
	}

	tester.Advance(theme.Motion.Standard / 2)
	if !tester.FramePending() {
		t.Fatal("expected card exit/reflow transition to still be in progress mid-animation")
	}

	tester.Advance(theme.Motion.Smooth)
	tester.Frame()
	settledB, ok := tester.Find("b.mp4")
	if !ok {
		t.Fatal("expected b.mp4 to remain visible after a.mp4 exits")
	}
	if settledB.Y >= initialB.Y {
		t.Fatalf("expected b.mp4 to glide upward after a.mp4 removal, initialY=%v settledY=%v", initialB.Y, settledB.Y)
	}

	// Delete the final remaining item b.mp4 -> plays last-card exit + empty-state enter transition.
	if err := tester.Click("b.mp4"); err != nil {
		t.Fatal(err)
	}
	tester.Key(0, mygoui.KeyDelete)
	if !tester.FramePending() {
		t.Fatal("expected exit/empty-state transition frames when deleting the final item")
	}
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaBinEmptyTitle)) {
		t.Fatal("expected empty drop guidance after final card exit transition settles")
	}
}

func TestMediaBinUI_PreprocessBannerSingleAllCancelAndErrorLog(t *testing.T) {
	srcDir := t.TempDir()
	cacheDir := filepath.Join(t.TempDir(), "cache")
	p1 := filepath.Join(srcDir, "1_clip.mkv")
	p2 := filepath.Join(srcDir, "2_vfr.mp4")
	for _, p := range []string{p1, p2} {
		if err := os.WriteFile(p, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	allowRemuxFinish := make(chan struct{})
	allowCancelBlock := make(chan struct{})
	failVFR := true

	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		CacheDir:          cacheDir,
		Workers:           2,
		PreprocessWorkers: 1,
		GetBinaries:       func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		DetectEncoders:    func(context.Context, string) []string { return []string{"libx264"} },
		ThumbFunc:         stubThumbFunc,
		ProbeFunc: func(_ context.Context, _, filePath string) (media.ProbeResult, error) {
			if strings.HasPrefix(filepath.Clean(filePath), filepath.Clean(cacheDir)) {
				return media.ProbeResult{
					Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p",
					AvgFrameRate: 30, RealFrameRate: 30, Duration: 8 * time.Second,
					HasAudio: true, AudioCodec: "aac", Health: media.HealthNative,
				}, nil
			}
			if filepath.Base(filePath) == "1_clip.mkv" {
				return media.ProbeResult{
					Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30,
					Duration: 8 * time.Second, Health: media.HealthRemux,
				}, nil
			}
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 28,
				RealFrameRate: 30, IsVFR: true, Duration: 8 * time.Second, Health: media.HealthTranscode,
			}, nil
		},
		PreprocessFunc: func(ctx context.Context, req media.PreprocessRequest, onProgress func(media.PreprocessProgress)) (media.PreprocessResult, error) {
			onProgress(media.PreprocessProgress{Percent: 42.5})
			if filepath.Base(req.InputPath) == "1_clip.mkv" {
				select {
				case <-allowRemuxFinish:
				case <-ctx.Done():
					return media.PreprocessResult{}, ctx.Err()
				}
				outPath := filepath.Join(req.CacheDir, "preprocessed", "1_clip.mp4")
				_ = os.MkdirAll(filepath.Dir(outPath), 0o755)
				_ = os.WriteFile(outPath, []byte("ok"), 0o644)
				onProgress(media.PreprocessProgress{Percent: 100, Done: true})
				return media.PreprocessResult{OutputPath: outPath, Mode: media.PreprocessRemux, Encoder: "copy"}, nil
			}
			if failVFR {
				return media.PreprocessResult{}, &media.PreprocessError{
					Mode:    media.PreprocessTranscode,
					Encoder: "libx264",
					RawLog:  "ffmpeg stderr: encoder initialization failed",
					Err:     errors.New("exit status 1"),
				}
			}
			select {
			case <-allowCancelBlock:
			case <-ctx.Done():
				return media.PreprocessResult{}, ctx.Err()
			}
			return media.PreprocessResult{}, ctx.Err()
		},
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
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})
	defer shell.Close()
	shell.MediaBin().ImportPaths([]string{p1, p2}, mygoui.Services{})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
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

	// Banner shows Convert All CTA and cards show single-item actions.
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaPreprocessActionAll)) {
		t.Fatalf("expected Convert All button in banner; texts=%v", tester.Texts())
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaPreprocessActionRemux)) {
		t.Fatal("expected single-card Remux action on 1_clip.mkv")
	}

	// Click single-card Remux -> enters running state with tabular percentage & Cancel button.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaPreprocessActionRemux)); err != nil {
		t.Fatalf("click single remux failed: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tester.Frame()
		if tester.HasText("42.5%") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !tester.HasText("42.5%") {
		t.Fatalf("expected live progress percentage 42.5%% during remux; texts=%v", tester.Texts())
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaPreprocessCancelAll)) {
		t.Fatal("expected Cancel All button in active progress banner")
	}

	// Complete remux -> card updates to Native + Remuxed pill.
	close(allowRemuxFinish)
	if err := pool.WaitPreprocessIdle(ctx); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaPreprocessDoneRemux)) {
		t.Fatalf("expected Remuxed pill after remux completes; texts=%v", tester.Texts())
	}

	// Click Convert All while failVFR=true -> 2_vfr.mp4 shows Convert Failed + Retry + Show Log.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaPreprocessActionAll)); err != nil {
		t.Fatalf("click Convert All failed: %v", err)
	}
	if err := pool.WaitPreprocessIdle(ctx); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaPreprocessFailed)) {
		t.Fatalf("expected Convert Failed label on 2_vfr.mp4; texts=%v", tester.Texts())
	}
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaShowLog)); err != nil {
		t.Fatalf("click Show Log on failed preprocess failed: %v", err)
	}
	foundErrLog := false
	for _, txt := range tester.Texts() {
		if strings.Contains(txt, "encoder initialization failed") {
			foundErrLog = true
			break
		}
	}
	if !foundErrLog {
		t.Fatalf("expected raw ffmpeg error log after expanding drawer; texts=%v", tester.Texts())
	}

	// Retry 2_vfr.mp4 in blocking mode, then click Cancel All to verify UI cancel flow.
	failVFR = false
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaPreprocessRetry)); err != nil {
		t.Fatalf("click Retry failed: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tester.Frame()
		if tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaPreprocessCancelAll)) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	tester.Advance(theme.Motion.Standard + 20*time.Millisecond)
	tester.Frame()
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaPreprocessCancelAll)); err != nil {
		t.Fatalf("click Cancel All failed: %v", err)
	}
	if err := pool.WaitPreprocessIdle(ctx); err != nil {
		t.Fatal(err)
	}
	tester.Advance(theme.Motion.Standard + 20*time.Millisecond)
	tester.Frame()
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaPreprocessCanceledNotice)) {
		t.Fatalf("expected canceled notice after Cancel All; texts=%v", tester.Texts())
	}
}

func TestMediaBinUI_DragOverBannerAnimatesSmoothly(t *testing.T) {
	srcDir := t.TempDir()
	p1 := filepath.Join(srcDir, "one.mp4")
	if err := os.WriteFile(p1, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}

	pool := media.NewPool(media.PoolOptions{
		Workers:     1,
		GetBinaries: func() media.Binaries { return media.Binaries{FFprobe: "ffprobe.exe"} },
		ThumbFunc:   stubThumbFunc,
		ProbeFunc: func(context.Context, string, string) (media.ProbeResult, error) {
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, Duration: 5 * time.Second, Health: media.HealthNative,
			}, nil
		},
	})
	defer pool.Close()

	bin := NewMediaBinState(MediaBinConfig{Pool: pool})
	bin.ImportPaths([]string{p1}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	pal := theme.Resolve(theme.ModeDark, true)
	dragOver := false
	tester := mygoui.NewTester(func(c *mygoui.Context) {
		mygoui.Box(c).Size(320, 600).Children(func() {
			RenderMediaBin(c, bin, pal, i18n.LangZhCN, dragOver, true)
		})
	}, 320, 600)
	tester.Frame()
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	initialCard, ok := tester.Find("one.mp4")
	if !ok {
		t.Fatal("expected one.mp4 card to render")
	}

	// Activate dragOver -> drop hint banner animates open smoothly instead of jumping.
	dragOver = true
	tester.Frame()
	if !tester.FramePending() {
		t.Fatal("expected active transition frames when dragOver banner enters")
	}
	tester.Advance(theme.Motion.Standard / 2)
	tester.Frame()
	midCard, ok := tester.Find("one.mp4")
	if !ok {
		t.Fatal("expected one.mp4 card mid-animation")
	}

	tester.Advance(theme.Motion.Standard)
	tester.Frame()
	settledCard, ok := tester.Find("one.mp4")
	if !ok {
		t.Fatal("expected one.mp4 card after dragOver banner settles")
	}
	if settledCard.Y <= initialCard.Y {
		t.Fatalf("expected card to shift downward under drop banner: initialY=%v settledY=%v", initialCard.Y, settledCard.Y)
	}
	if midCard.Y <= initialCard.Y || midCard.Y >= settledCard.Y {
		t.Fatalf("expected smooth intermediate Y during banner collapse-enter: initial=%v mid=%v settled=%v",
			initialCard.Y, midCard.Y, settledCard.Y)
	}

	// Deactivate dragOver -> banner collapses smoothly back to initial position.
	dragOver = false
	tester.Frame()
	if !tester.FramePending() {
		t.Fatal("expected active transition frames when dragOver banner exits")
	}
	tester.Advance(theme.Motion.Standard + 20*time.Millisecond)
	tester.Frame()
	closedCard, ok := tester.Find("one.mp4")
	if !ok {
		t.Fatal("expected one.mp4 card after dragOver exits")
	}
	if closedCard.Y != initialCard.Y {
		t.Fatalf("expected card to return to initialY=%v after dragOver exit, got %v", initialCard.Y, closedCard.Y)
	}
}

func TestMediaBinUI_ReimportPreprocessedCacheSkipsConvertPrompt(t *testing.T) {
	srcDir := t.TempDir()
	cacheDir := filepath.Join(t.TempDir(), "cache")
	p1 := filepath.Join(srcDir, "clip.mkv")
	if err := os.WriteFile(p1, []byte("mkv-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(p1)
	if err != nil {
		t.Fatal(err)
	}
	cachedPath := media.PreprocessCachePath(cacheDir, p1, info.ModTime().Unix(), info.Size(), media.PreprocessRemux, media.TargetSpec{})
	if err := os.MkdirAll(filepath.Dir(cachedPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachedPath, []byte("remuxed-mp4"), 0o644); err != nil {
		t.Fatal(err)
	}

	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		CacheDir:    cacheDir,
		Workers:     1,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, filePath string) (media.ProbeResult, error) {
			if filePath == cachedPath {
				return media.ProbeResult{
					FormatName: "mov,mp4", ContainerExt: ".mp4",
					Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p",
					AvgFrameRate: 30, RealFrameRate: 30, Duration: 6 * time.Second, Health: media.HealthNative,
				}, nil
			}
			return media.ProbeResult{
				FormatName: "matroska,webm", ContainerExt: ".mkv",
				Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p",
				AvgFrameRate: 30, RealFrameRate: 30, Duration: 6 * time.Second, Health: media.HealthRemux,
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
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})
	defer shell.Close()
	shell.MediaBin().ImportPaths([]string{p1}, mygoui.Services{})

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

	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaHealthNative)) {
		t.Fatalf("expected Native Ready badge on cached re-import; texts=%v", tester.Texts())
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaPreprocessDoneRemux)) {
		t.Fatalf("expected Remuxed pill on cached re-import; texts=%v", tester.Texts())
	}
	if tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaPreprocessActionAll)) {
		t.Fatalf("did not expect Convert All banner when cached file was auto-reused; texts=%v", tester.Texts())
	}
}

func TestMediaBinUI_DragOrderNewestFirst(t *testing.T) {
	srcDir := t.TempDir()
	pA := filepath.Join(srcDir, "alpha.mp4")
	pZ := filepath.Join(srcDir, "zeta.mp4")
	pB := filepath.Join(srcDir, "beta.mp4")
	for _, p := range []string{pA, pZ, pB} {
		if err := os.WriteFile(p, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		CacheDir:    t.TempDir(),
		Workers:     1,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, _ string) (media.ProbeResult, error) {
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, Duration: 5 * time.Second, Health: media.HealthNative,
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

	shell.MediaBin().ImportPaths([]string{pA}, mygoui.Services{})
	shell.MediaBin().ImportPaths([]string{pZ}, mygoui.Services{})
	shell.MediaBin().ImportPaths([]string{pB}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	snap := pool.Snapshot()
	if len(snap) != 3 || snap[0].Name != "beta.mp4" || snap[1].Name != "zeta.mp4" || snap[2].Name != "alpha.mp4" {
		t.Fatalf("expected newest-first drag order [beta.mp4, zeta.mp4, alpha.mp4], got %+v", snap)
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	rBeta, okB := tester.Find("beta.mp4")
	rZeta, okZ := tester.Find("zeta.mp4")
	rAlpha, okA := tester.Find("alpha.mp4")
	if !okB || !okZ || !okA {
		t.Fatalf("expected all 3 media cards rendered; found=%v/%v/%v", okB, okZ, okA)
	}
	if !(rBeta.Y < rZeta.Y && rZeta.Y < rAlpha.Y) {
		t.Fatalf("expected vertical UI order beta < zeta < alpha, got Y=(%v, %v, %v)", rBeta.Y, rZeta.Y, rAlpha.Y)
	}
}
