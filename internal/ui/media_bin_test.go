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
		DataRoot:    t.TempDir(),
		CacheDir:    t.TempDir(),
		Initial:     settings.Default(),
		InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		Pool:        pool,
		PickFiles: func() ([]string, error) {
			return []string{p1}, nil
		},
	})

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
		DataRoot:    t.TempDir(),
		CacheDir:    t.TempDir(),
		Initial:     settings.Default(),
		InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		Pool:        pool,
		PickFiles: func() ([]string, error) {
			return []string{p1, p2, p3}, nil
		},
	})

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
		DataRoot:    t.TempDir(),
		CacheDir:    t.TempDir(),
		Initial:     settings.Default(),
		InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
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
	})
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
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})
	defer pool.Close()

	var pickerCalls int
	shell = NewShellState(ShellConfig{
		DataRoot:    t.TempDir(),
		CacheDir:    t.TempDir(),
		Initial:     settings.Default(),
		InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		Pool:        pool,
		PickFiles: func() ([]string, error) {
			pickerCalls++
			return nil, nil
		},
	})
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
	})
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
