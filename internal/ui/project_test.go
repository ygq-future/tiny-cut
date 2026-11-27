package ui

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/project"
	"tiny-cut/internal/settings"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/theme"
)

func newProjectTestPool(cacheDir string, durations map[string]time.Duration) *media.Pool {
	return media.NewPool(media.PoolOptions{
		CacheDir:    cacheDir,
		Workers:     1,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ThumbFunc:   stubThumbFunc,
		ProbeFunc: func(_ context.Context, _, filePath string) (media.ProbeResult, error) {
			dur := 10 * time.Second
			if d, ok := durations[filepath.Base(filePath)]; ok {
				dur = d
			}
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p",
				AvgFrameRate: 30, RealFrameRate: 30,
				HasAudio: true, AudioCodec: "aac", AudioSampleRate: 48000, AudioChannels: 2,
				Duration: dur, Health: media.HealthNative,
			}, nil
		},
	})
}

func waitForCondition(t *testing.T, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", desc)
}

func TestShellProject_AutosaveDebounceAndCrashRecovery(t *testing.T) {
	dataRoot := t.TempDir()
	cacheDir := filepath.Join(dataRoot, "cache")
	srcDir := t.TempDir()
	vidA := filepath.Join(srcDir, "a.mp4")
	vidB := filepath.Join(srcDir, "b.mp4")
	for _, p := range []string{vidA, vidB} {
		if err := os.WriteFile(p, []byte("video"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	durs := map[string]time.Duration{"a.mp4": 10 * time.Second, "b.mp4": 8 * time.Second}
	pool1 := newProjectTestPool(cacheDir, durs)
	defer pool1.Close()

	shell1 := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:         dataRoot,
			CacheDir:         cacheDir,
			SettingsPath:     settings.FilePath(dataRoot),
			AutosaveDebounce: 25 * time.Millisecond,
			Initial:          settings.Default(),
			InitialBins:      media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool1,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})

	shell1.MediaBin().ImportPaths([]string{vidA, vidB}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool1.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	snap1 := pool1.Snapshot()
	if len(snap1) != 2 {
		t.Fatalf("expected 2 assets, got %d", len(snap1))
	}
	shell1.Timeline().AppendAsset(snap1[0].ID)
	shell1.Timeline().AppendAsset(snap1[1].ID)
	clips1 := shell1.Timeline().Clips()
	shell1.Timeline().TrimClipLeft(clips1[0].ID, 2*time.Second, time.Now(), false)
	shell1.Timeline().TrimClipRight(clips1[0].ID, 7*time.Second, time.Now(), false)
	shell1.SetTargetFPS(60)
	shell1.Timeline().SetPlayhead(3500 * time.Millisecond)
	shell1.Timeline().ZoomByCenter(1.5, time.Now(), false)
	shell1.Timeline().ScrollBy(40)
	wantVP := shell1.Timeline().Viewport()

	autosaveFile := project.AutosavePath(dataRoot)
	var recoveredDoc project.Document
	waitForCondition(t, "debounced autosave.json write", func() bool {
		doc, err := project.Load(autosaveFile)
		if err != nil {
			return false
		}
		if len(doc.Clips) == 2 && doc.TargetFPS == 60 && doc.PlayheadNS == int64(3500*time.Millisecond) && doc.ZoomPPS == wantVP.PixelsPerSecond && doc.ScrollX == wantVP.ScrollX {
			recoveredDoc = doc
			return true
		}
		return false
	})
	if recoveredDoc.Clips[0].SourceInNS != int64(2*time.Second) || recoveredDoc.Clips[0].SourceOutNS != int64(7*time.Second) {
		t.Fatalf("unexpected cut points in autosave.json: %+v", recoveredDoc.Clips[0])
	}

	// Simulate abrupt process exit: close workers without calling shell1.Close().
	pool1.Close()

	// Re-launch on the same DataRoot and verify automatic recovery + UI banner.
	pool2 := newProjectTestPool(cacheDir, durs)
	defer pool2.Close()
	shell2 := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:         dataRoot,
			CacheDir:         cacheDir,
			SettingsPath:     settings.FilePath(dataRoot),
			AutosaveDebounce: 25 * time.Millisecond,
			Initial:          settings.Default(),
			InitialBins:      media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool2,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})
	defer shell2.Close()

	if !shell2.RecoveredBannerOpen() {
		t.Fatal("expected crash recovery banner to be open on restart")
	}
	if shell2.TargetFPS() != 60 {
		t.Fatalf("expected restored TargetFPS 60, got %d", shell2.TargetFPS())
	}
	if err := pool2.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	clips2 := shell2.Timeline().Clips()
	if len(clips2) != 2 || clips2[0].SourceIn != 2*time.Second || clips2[0].SourceOut != 7*time.Second {
		t.Fatalf("expected recovered timeline clips with preserved In/Out, got %+v", clips2)
	}
	if got := shell2.Timeline().Playhead(); got != 3500*time.Millisecond {
		t.Fatalf("expected recovered playhead 3.5s, got %v", got)
	}
	gotVP := shell2.Timeline().Viewport()
	if gotVP.PixelsPerSecond != wantVP.PixelsPerSecond || gotVP.ScrollX != wantVP.ScrollX {
		t.Fatalf("expected recovered viewport %+v, got %+v", wantVP, gotVP)
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell2)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyProjectRecoveredBanner)) {
		t.Fatalf("expected recovery banner text; texts=%v", tester.Texts())
	}

	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyProjectResetWorkspace)); err != nil {
		t.Fatalf("click reset workspace failed: %v", err)
	}
	if shell2.RecoveredBannerOpen() || shell2.Timeline().ClipCount() != 0 || len(pool2.Snapshot()) != 0 {
		t.Fatal("expected workspace reset to clear banner, timeline, and media pool")
	}
	if _, err := os.Stat(autosaveFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected autosave.json removed after reset, got err=%v", err)
	}
}

func TestShellProject_NormalExitClearsAutosaveWhenSavedOrEmptyTrack(t *testing.T) {
	dataRoot := t.TempDir()
	cacheDir := filepath.Join(dataRoot, "cache")
	srcDir := t.TempDir()
	vidA := filepath.Join(srcDir, "a.mp4")
	if err := os.WriteFile(vidA, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Case 1: Empty timeline on clean Close clears autosave.json.
	pool1 := newProjectTestPool(cacheDir, nil)
	shell1 := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:         dataRoot,
			CacheDir:         cacheDir,
			SettingsPath:     settings.FilePath(dataRoot),
			AutosaveDebounce: 20 * time.Millisecond,
			Initial:          settings.Default(),
			InitialBins:      media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool1,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})
	shell1.MediaBin().ImportPaths([]string{vidA}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool1.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	autosaveFile := project.AutosavePath(dataRoot)
	waitForCondition(t, "autosave written before empty-track exit", func() bool {
		_, err := os.Stat(autosaveFile)
		return err == nil
	})
	shell1.Close()
	if _, err := os.Stat(autosaveFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected clean exit with empty track to remove autosave.json, got err=%v", err)
	}

	// Case 2: Cleanly saved project clears autosave.json and stays absent after Close.
	pool2 := newProjectTestPool(cacheDir, nil)
	shell2 := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:         dataRoot,
			CacheDir:         cacheDir,
			SettingsPath:     settings.FilePath(dataRoot),
			AutosaveDebounce: 20 * time.Millisecond,
			Initial:          settings.Default(),
			InitialBins:      media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool2,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})
	shell2.MediaBin().ImportPaths([]string{vidA}, mygoui.Services{})
	if err := pool2.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	shell2.Timeline().AppendAsset(pool2.Snapshot()[0].ID)
	waitForCondition(t, "autosave written before SaveProjectToPath", func() bool {
		_, err := os.Stat(autosaveFile)
		return err == nil
	})

	projPath := filepath.Join(t.TempDir(), "clean.tinycut.json")
	if err := shell2.SaveProjectToPath(projPath); err != nil {
		t.Fatalf("SaveProjectToPath failed: %v", err)
	}
	shell2.Close()
	if _, err := os.Stat(autosaveFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected clean exit after save to leave autosave.json cleared, got err=%v", err)
	}

	// Case 3: Manually closing a recovered dirty session clears autosave.json so next launch starts clean.
	seedDoc := project.Document{
		Version: project.FormatVersion,
		Assets:  []project.AssetRef{{ID: "asset-1", Path: vidA, Name: "a.mp4", DurationNS: int64(10 * time.Second)}},
		Clips:   []project.ClipRef{{ID: "clip-1", AssetID: "asset-1", Name: "a.mp4", SourceDurationNS: int64(10 * time.Second), SourceInNS: 0, SourceOutNS: int64(5 * time.Second)}},
		Dirty:   true,
	}
	if err := project.Save(autosaveFile, seedDoc); err != nil {
		t.Fatal(err)
	}
	pool3 := newProjectTestPool(cacheDir, nil)
	shell3 := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:     dataRoot,
			CacheDir:     cacheDir,
			SettingsPath: settings.FilePath(dataRoot),
			Initial:      settings.Default(),
			InitialBins:  media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool3,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})
	if !shell3.RecoveredBannerOpen() || shell3.Timeline().ClipCount() != 1 {
		t.Fatal("expected shell3 to recover seeded autosave session")
	}
	shell3.Close()
	if _, err := os.Stat(autosaveFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected manual Close() on recovered session to remove autosave.json, got err=%v", err)
	}

	pool4 := newProjectTestPool(cacheDir, nil)
	defer pool4.Close()
	shell4 := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:     dataRoot,
			CacheDir:     cacheDir,
			SettingsPath: settings.FilePath(dataRoot),
			Initial:      settings.Default(),
			InitialBins:  media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool4,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})
	defer shell4.Close()
	if shell4.RecoveredBannerOpen() || shell4.Timeline().ClipCount() != 0 {
		t.Fatal("expected clean startup without re-recovery after manual Close()")
	}
}

func TestShellProject_SaveSaveAsOpenDropAndDirtyIndicator(t *testing.T) {
	dataRoot := t.TempDir()
	cacheDir := filepath.Join(dataRoot, "cache")
	srcDir := t.TempDir()
	projDir := t.TempDir()
	vidA := filepath.Join(srcDir, "a.mp4")
	if err := os.WriteFile(vidA, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}

	proj1 := filepath.Join(projDir, "first.tinycut.json")
	proj2 := filepath.Join(projDir, "second.tinycut.json")
	saveQueue := []string{proj1, proj2}
	saveCalls := 0
	saveDone := make(chan string, 4)

	pool := newProjectTestPool(cacheDir, map[string]time.Duration{"a.mp4": 10 * time.Second})
	defer pool.Close()

	shell := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:         dataRoot,
			CacheDir:         cacheDir,
			SettingsPath:     settings.FilePath(dataRoot),
			AutosaveDebounce: 20 * time.Millisecond,
			Initial:          settings.Default(),
			InitialBins:      media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
		Dialogs: ShellDialogs{
			PickSaveProject: func(string) (string, error) {
				p := saveQueue[saveCalls]
				saveCalls++
				saveDone <- p
				return p, nil
			},
			PickOpenProject: func(string) (string, error) {
				return proj1, nil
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

	shell.MediaBin().ImportPaths([]string{vidA}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	shell.Timeline().AppendAsset(pool.Snapshot()[0].ID)
	tester.Frame()

	if !shell.ProjectDirty() {
		t.Fatal("expected project dirty after edit")
	}
	unsavedLabel := i18n.T(i18n.LangZhCN, i18n.KeyProjectStatusUnsaved)
	savedLabel := i18n.T(i18n.LangZhCN, i18n.KeyProjectStatusSaved)
	unsavedRect, ok := tester.Find(unsavedLabel)
	if !ok {
		t.Fatalf("expected unsaved status dot %q in title bar", unsavedLabel)
	}
	if _, ok := tester.Find(savedLabel); ok {
		t.Fatalf("did not expect saved status dot %q while dirty", savedLabel)
	}
	unsavedPx := tester.Image().RGBAAt(int(unsavedRect.X+unsavedRect.W*0.5), int(unsavedRect.Y+unsavedRect.H*0.5))
	if unsavedPx.R <= unsavedPx.B || unsavedPx.G <= unsavedPx.B {
		t.Fatalf("expected yellow/amber unsaved dot pixel, got RGBA=%+v", unsavedPx)
	}

	// Ctrl+S when untitled invokes Save As picker -> saves proj1 and turns title bar status dot green without banner.
	tester.Key(mygoui.Ctrl, mygoui.KeyS)
	select {
	case <-saveDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Ctrl+S save picker")
	}
	waitForCondition(t, "proj1 saved and clean", func() bool {
		return shell.ProjectPath() == proj1 && !shell.ProjectDirty()
	})
	tester.Frame()
	if !tester.HasText("first.tinycut.json") {
		t.Fatalf("expected clean title bar with first.tinycut.json; texts=%v", tester.Texts())
	}
	if _, ok := tester.Find(unsavedLabel); ok {
		t.Fatalf("did not expect unsaved dot %q after save", unsavedLabel)
	}
	savedRect, ok := tester.Find(savedLabel)
	if !ok {
		t.Fatalf("expected saved status dot %q in title bar", savedLabel)
	}
	savedPx := tester.Image().RGBAAt(int(savedRect.X+savedRect.W*0.5), int(savedRect.Y+savedRect.H*0.5))
	if savedPx.G <= savedPx.R || savedPx.G <= savedPx.B {
		t.Fatalf("expected green saved dot pixel, got RGBA=%+v", savedPx)
	}

	// Trim clip -> dirty returns (yellow dot) -> Ctrl+S saves directly without calling picker.
	clipID := shell.Timeline().Clips()[0].ID
	shell.Timeline().TrimClipRight(clipID, 6*time.Second, time.Now(), false)
	tester.Frame()
	if !shell.ProjectDirty() {
		t.Fatal("expected dirty state after trim")
	}
	if _, ok := tester.Find(unsavedLabel); !ok {
		t.Fatalf("expected yellow unsaved dot %q after trim", unsavedLabel)
	}
	tester.Key(mygoui.Ctrl, mygoui.KeyS)
	tester.Frame()
	if saveCalls != 1 || shell.ProjectDirty() {
		t.Fatalf("expected Ctrl+S on named project to save directly without picker (saveCalls=%d, dirty=%v)", saveCalls, shell.ProjectDirty())
	}

	// Ctrl+Shift+S always triggers Save As picker -> saves proj2.
	tester.Key(mygoui.Ctrl|mygoui.Shift, mygoui.KeyS)
	select {
	case <-saveDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Ctrl+Shift+S save-as picker")
	}
	waitForCondition(t, "proj2 saved", func() bool {
		return shell.ProjectPath() == proj2 && !shell.ProjectDirty()
	})

	// Reset workspace, then Ctrl+O opens proj1.
	shell.ResetWorkspace()
	if shell.Timeline().ClipCount() != 0 {
		t.Fatal("expected empty timeline after reset")
	}
	tester.Key(mygoui.Ctrl, mygoui.KeyO)
	waitForCondition(t, "proj1 opened via Ctrl+O", func() bool {
		return shell.ProjectPath() == proj1 && shell.Timeline().ClipCount() == 1
	})
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if clips := shell.Timeline().Clips(); clips[0].SourceOut != 6*time.Second {
		t.Fatalf("expected proj1 trim SourceOut=6s, got %v", clips[0].SourceOut)
	}

	// Drop proj2 onto the workspace -> loads proj2 directly.
	shell.ResetWorkspace()
	tester.Frame()
	if !tester.DropFiles(600, 300, proj2) {
		t.Fatal("expected DropFiles onto workspace to be handled")
	}
	tester.Frame()
	waitForCondition(t, "proj2 loaded via drag-and-drop", func() bool {
		return shell.ProjectPath() == proj2 && shell.Timeline().ClipCount() == 1
	})
}

func TestShellProject_MissingAssetHighlightRelocateAndSafeRemove(t *testing.T) {
	dataRoot := t.TempDir()
	cacheDir := filepath.Join(dataRoot, "cache")
	srcDir := t.TempDir()
	vidA := filepath.Join(srcDir, "a.mp4")
	vidB := filepath.Join(srcDir, "b.mp4")
	vidC := filepath.Join(srcDir, "b_relocated.mp4")
	for _, p := range []string{vidA, vidB, vidC} {
		if err := os.WriteFile(p, []byte("video"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	durs := map[string]time.Duration{
		"a.mp4":           6 * time.Second,
		"b.mp4":           8 * time.Second,
		"b_relocated.mp4": 9 * time.Second,
	}
	pool1 := newProjectTestPool(cacheDir, durs)
	defer pool1.Close()

	shell1 := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:     dataRoot,
			CacheDir:     cacheDir,
			SettingsPath: settings.FilePath(dataRoot),
			Initial:      settings.Default(),
			InitialBins:  media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool1,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})
	defer shell1.Close()

	shell1.MediaBin().ImportPaths([]string{vidA, vidB}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool1.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	for _, a := range pool1.Snapshot() {
		shell1.Timeline().AppendAsset(a.ID)
	}
	projPath := filepath.Join(t.TempDir(), "missing_test.tinycut.json")
	if err := shell1.SaveProjectToPath(projPath); err != nil {
		t.Fatal(err)
	}

	// Delete vidB from disk before reopening.
	if err := os.Remove(vidB); err != nil {
		t.Fatal(err)
	}

	pool2 := newProjectTestPool(cacheDir, durs)
	defer pool2.Close()
	shell2 := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:     t.TempDir(),
			CacheDir:     cacheDir,
			SettingsPath: settings.FilePath(dataRoot),
			Initial:      settings.Default(),
			InitialBins:  media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool2,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
		Dialogs: ShellDialogs{
			PickRelocateFile: func(string) (string, error) {
				return vidC, nil
			},
		},
	})
	defer shell2.Close()

	if err := shell2.OpenProjectFile(projPath); err != nil {
		t.Fatalf("OpenProjectFile with missing asset should succeed without crash, got %v", err)
	}
	if err := pool2.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if shell2.Timeline().ClipCount() != 2 {
		t.Fatalf("expected both clips preserved on timeline, got %d", shell2.Timeline().ClipCount())
	}

	var missingID string
	for _, a := range pool2.Snapshot() {
		if a.Name == "b.mp4" {
			missingID = a.ID
			if !a.IsMissing() {
				t.Fatalf("expected b.mp4 marked IsMissing, got %+v", a)
			}
		}
	}
	if missingID == "" {
		t.Fatal("missing b.mp4 asset not found in pool")
	}

	// Export blocks when any timeline clip references a missing source file.
	if !shell2.Export().Open() {
		t.Fatal("expected Export modal to open with missing-clip warning")
	}
	if shell2.Export().MissingClips() != 1 {
		t.Fatalf("expected MissingClips=1, got %d", shell2.Export().MissingClips())
	}
	if shell2.Export().Start(mygoui.Services{}) {
		t.Fatal("expected Export().Start to refuse when missing clips exist")
	}
	shell2.Export().CloseModal()

	// Move playhead onto clip 2 so preview also displays missing-file recovery UI.
	shell2.Timeline().SetPlayhead(7 * time.Second)
	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell2)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyMediaMissingBadge)) {
		t.Fatalf("expected missing badge text in UI; texts=%v", tester.Texts())
	}

	// Relocate missing asset -> restores healthy status and updates clip label.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyMediaRelocate)); err != nil {
		t.Fatalf("click relocate button failed: %v", err)
	}
	waitForCondition(t, "relocated asset probed healthy", func() bool {
		a, ok := pool2.AssetByID(missingID)
		return ok && !a.IsMissing() && a.Status == media.HealthNative && a.Name == "b_relocated.mp4"
	})
	clipsAfterRelocate := shell2.Timeline().Clips()
	if clipsAfterRelocate[1].Name != "b_relocated.mp4" {
		t.Fatalf("expected relocated clip name b_relocated.mp4, got %q", clipsAfterRelocate[1].Name)
	}
	if !shell2.Export().Open() || shell2.Export().MissingClips() != 0 {
		t.Fatalf("expected export ready after relocation, missing=%d", shell2.Export().MissingClips())
	}
	shell2.Export().CloseModal()

	// Also verify safe removal of a missing asset clears its pool entry and timeline clip.
	if err := os.Remove(vidC); err != nil {
		t.Fatal(err)
	}
	if err := shell2.OpenProjectFile(projPath); err != nil {
		t.Fatal(err)
	}
	if err := pool2.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	shell2.removeAssetsAndClips([]string{missingID})
	if shell2.Timeline().ClipCount() != 1 || len(pool2.Snapshot()) != 1 {
		t.Fatalf("expected safe removal to leave 1 clip and 1 asset, got clips=%d assets=%d",
			shell2.Timeline().ClipCount(), len(pool2.Snapshot()))
	}
}

func TestShellProject_LoadWithoutSavedZoomUsesDefaultScale(t *testing.T) {
	dataRoot := t.TempDir()
	cacheDir := filepath.Join(dataRoot, "cache")
	srcDir := t.TempDir()
	vid := filepath.Join(srcDir, "long.mp4")
	if err := os.WriteFile(vid, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Simulate a 10-minute video split into short 3-4s leading clips without saved zoom_pps,
	// ensuring recovery keeps DefaultPixelsPerSecond (40 px/s) instead of squashing to FitToWindow (~1.3 px/s).
	doc := project.Document{
		Version:    project.FormatVersion,
		PlayheadNS: int64(11475 * time.Millisecond),
		Assets: []project.AssetRef{
			{ID: "asset-1", Path: vid, Name: "long.mp4", DurationNS: int64(600 * time.Second)},
		},
		Clips: []project.ClipRef{
			{ID: "clip-1", AssetID: "asset-1", Name: "long.mp4", SourceDurationNS: int64(600 * time.Second), SourceInNS: 0, SourceOutNS: int64(3935 * time.Millisecond)},
			{ID: "clip-2", AssetID: "asset-1", Name: "long.mp4", SourceDurationNS: int64(600 * time.Second), SourceInNS: int64(3935 * time.Millisecond), SourceOutNS: int64(8275 * time.Millisecond)},
			{ID: "clip-3", AssetID: "asset-1", Name: "long.mp4", SourceDurationNS: int64(600 * time.Second), SourceInNS: int64(8275 * time.Millisecond), SourceOutNS: int64(11475 * time.Millisecond)},
			{ID: "clip-4", AssetID: "asset-1", Name: "long.mp4", SourceDurationNS: int64(600 * time.Second), SourceInNS: int64(11475 * time.Millisecond), SourceOutNS: int64(600 * time.Second)},
		},
		Dirty: true,
	}
	if err := project.Save(project.AutosavePath(dataRoot), doc); err != nil {
		t.Fatal(err)
	}

	pool := newProjectTestPool(cacheDir, map[string]time.Duration{"long.mp4": 600 * time.Second})
	defer pool.Close()
	shell := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:     dataRoot,
			CacheDir:     cacheDir,
			SettingsPath: settings.FilePath(dataRoot),
			Initial:      settings.Default(),
			InitialBins:  media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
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

	vp := shell.Timeline().Viewport()
	if vp.PixelsPerSecond != timeline.DefaultPixelsPerSecond {
		t.Fatalf("expected restored zoom %v px/s without saved zoom_pps, got %v px/s", timeline.DefaultPixelsPerSecond, vp.PixelsPerSecond)
	}
}

func TestShellProject_RecoveryBannerKeepsTimelinePinnedAndAnimates(t *testing.T) {
	dataRoot := t.TempDir()
	cacheDir := filepath.Join(dataRoot, "cache")
	srcDir := t.TempDir()
	vid := filepath.Join(srcDir, "clip.mp4")
	if err := os.WriteFile(vid, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}

	doc := project.Document{
		Version: project.FormatVersion,
		Assets:  []project.AssetRef{{ID: "asset-1", Path: vid, Name: "clip.mp4", DurationNS: int64(10 * time.Second)}},
		Clips:   []project.ClipRef{{ID: "clip-1", AssetID: "asset-1", Name: "clip.mp4", SourceDurationNS: int64(10 * time.Second), SourceInNS: 0, SourceOutNS: int64(10 * time.Second)}},
		Dirty:   true,
	}
	if err := project.Save(project.AutosavePath(dataRoot), doc); err != nil {
		t.Fatal(err)
	}

	pool := newProjectTestPool(cacheDir, nil)
	defer pool.Close()
	shell := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:     dataRoot,
			CacheDir:     cacheDir,
			SettingsPath: settings.FilePath(dataRoot),
			Initial:      settings.Default(),
			InitialBins:  media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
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

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()
	tester.Advance(theme.Motion.Standard + 20*time.Millisecond)
	tester.Frame()

	mediaTitleLabel := i18n.T(i18n.LangZhCN, i18n.KeyMediaBinTitle)
	mediaBinTitleWithBanner, ok := tester.Find(mediaTitleLabel)
	if !ok {
		t.Fatal("expected media bin title with recovery banner visible")
	}
	fitLabel := i18n.T(i18n.LangZhCN, i18n.KeyTimelineFitWindow)
	fitWithBanner, ok := tester.Find(fitLabel)
	if !ok {
		t.Fatal("expected timeline Fit button with recovery banner visible")
	}

	// Dismissing recovery banner smoothly collapses banner height while keeping bottom timeline pinned.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyProjectBannerDismiss)); err != nil {
		t.Fatalf("click dismiss banner failed: %v", err)
	}
	if !tester.FramePending() {
		t.Fatal("expected exit collapse animation to keep frames pending after dismissing recovery banner")
	}
	tester.Advance(theme.Motion.Fast / 2)
	tester.Frame()
	mediaBinTitleExitMid, ok := tester.Find(mediaTitleLabel)
	if !ok {
		t.Fatal("expected media bin title mid-collapse")
	}
	fitMid, ok := tester.Find(fitLabel)
	if !ok {
		t.Fatal("expected timeline Fit button mid-collapse")
	}
	if fitMid.Y != fitWithBanner.Y {
		t.Fatalf("expected timeline pinned mid-collapse: mid=%v withBanner=%v", fitMid.Y, fitWithBanner.Y)
	}

	tester.Advance(theme.Motion.Fast + 30*time.Millisecond)
	tester.Frame()

	if tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyProjectRecoveredBanner)) {
		t.Fatal("expected recovery banner to unmount after collapse transition completes")
	}
	mediaBinTitleCollapsed, ok := tester.Find(mediaTitleLabel)
	if !ok {
		t.Fatal("expected media bin title after collapse")
	}
	if !(mediaBinTitleExitMid.Y < mediaBinTitleWithBanner.Y && mediaBinTitleExitMid.Y > mediaBinTitleCollapsed.Y) {
		t.Fatalf("expected smooth mid-collapse Y between %v and %v, got %v",
			mediaBinTitleCollapsed.Y, mediaBinTitleWithBanner.Y, mediaBinTitleExitMid.Y)
	}
	collapseDelta := (mediaBinTitleWithBanner.Y - mediaBinTitleCollapsed.Y) - theme.Spacing.ProjectBannerHeight
	if collapseDelta < -0.5 || collapseDelta > 0.5 {
		t.Fatalf("expected media bin title to shift up by ProjectBannerHeight (%v), got %v -> %v",
			theme.Spacing.ProjectBannerHeight, mediaBinTitleWithBanner.Y, mediaBinTitleCollapsed.Y)
	}
	fitWithoutBanner, ok := tester.Find(fitLabel)
	if !ok {
		t.Fatal("expected timeline Fit button after dismissing banner")
	}
	if fitWithBanner.Y != fitWithoutBanner.Y {
		t.Fatalf("expected timeline position invariant whether banner is shown or hidden: with=%v without=%v",
			fitWithBanner.Y, fitWithoutBanner.Y)
	}

	// Saving turns status dot green without showing any project saved banner.
	savedPath := filepath.Join(t.TempDir(), "anim.tinycut.json")
	if err := shell.SaveProjectToPath(savedPath); err != nil {
		t.Fatalf("SaveProjectToPath failed: %v", err)
	}
	tester.Frame()
	if _, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyProjectStatusSaved)); !ok {
		t.Fatal("expected green saved status dot in title bar after SaveProjectToPath")
	}
	mediaBinTitleAfterSave, ok := tester.Find(mediaTitleLabel)
	if !ok || math.Abs(float64(mediaBinTitleAfterSave.Y-mediaBinTitleCollapsed.Y)) > 0.5 {
		t.Fatalf("expected no banner expansion after saving: collapsedY=%v afterSave=%+v", mediaBinTitleCollapsed.Y, mediaBinTitleAfterSave)
	}

	// Opening the project triggers the notice banner entry with smooth downward height expansion.
	if err := shell.OpenProjectFile(savedPath); err != nil {
		t.Fatalf("OpenProjectFile failed: %v", err)
	}
	tester.Frame()
	if !tester.FramePending() {
		t.Fatal("expected enter expand animation to keep frames pending when notice banner appears")
	}
	tester.Advance(theme.Motion.Standard / 2)
	tester.Frame()
	mediaBinTitleEnterMid, ok := tester.Find(mediaTitleLabel)
	if !ok {
		t.Fatal("expected media bin title mid-expand")
	}
	fitEnterMid, ok := tester.Find(fitLabel)
	if !ok {
		t.Fatal("expected timeline Fit button mid-expand")
	}
	if fitEnterMid.Y != fitWithBanner.Y {
		t.Fatalf("expected timeline pinned mid-expand: mid=%v withBanner=%v", fitEnterMid.Y, fitWithBanner.Y)
	}
	if !(mediaBinTitleEnterMid.Y > mediaBinTitleCollapsed.Y && mediaBinTitleEnterMid.Y < mediaBinTitleWithBanner.Y) {
		t.Fatalf("expected smooth mid-expand Y between %v and %v, got %v",
			mediaBinTitleCollapsed.Y, mediaBinTitleWithBanner.Y, mediaBinTitleEnterMid.Y)
	}

	tester.Advance(theme.Motion.Standard + 30*time.Millisecond)
	tester.Frame()
	mediaBinTitleEnterSettled, ok := tester.Find(mediaTitleLabel)
	if !ok {
		t.Fatal("expected media bin title after enter expand settles")
	}
	settleDelta := mediaBinTitleEnterSettled.Y - mediaBinTitleWithBanner.Y
	if settleDelta < -0.5 || settleDelta > 0.5 {
		t.Fatalf("expected settled expand Y (%v) to match banner-visible Y (%v)",
			mediaBinTitleEnterSettled.Y, mediaBinTitleWithBanner.Y)
	}
	if !tester.HasText(i18n.Tf(i18n.LangZhCN, i18n.KeyProjectOpenedNotice, "anim.tinycut.json")) {
		t.Fatalf("expected project opened notice text after expand settles; texts=%v", tester.Texts())
	}
}

func TestShellProject_UnsavedCloseModalAndCloseToTrayFlow(t *testing.T) {
	dataRoot := t.TempDir()
	cacheDir := filepath.Join(dataRoot, "cache")
	settingsPath := settings.FilePath(dataRoot)
	srcDir := t.TempDir()
	vid := filepath.Join(srcDir, "a.mp4")
	if err := os.WriteFile(vid, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}

	saveTarget := filepath.Join(t.TempDir(), "confirmed.tinycut.json")
	hideCalls := 0
	forceCloseCalls := 0

	pool := newProjectTestPool(cacheDir, nil)
	defer pool.Close()
	shell := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:     dataRoot,
			CacheDir:     cacheDir,
			SettingsPath: settingsPath,
			Initial:      settings.Default(),
			InitialBins:  media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
		Dialogs: ShellDialogs{
			PickSaveProject: func(string) (string, error) {
				return saveTarget, nil
			},
		},
		Window: ShellWindowHooks{
			OnHideToTray: func() {
				hideCalls++
			},
			OnForceClose: func() {
				forceCloseCalls++
			},
		},
	})
	defer shell.Close()

	shell.MediaBin().ImportPaths([]string{vid}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	shell.Timeline().AppendAsset(pool.Snapshot()[0].ID)

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// Dirty workspace with CloseToTray=false opens unsaved-changes confirmation modal.
	if shell.RequestWindowClose() {
		t.Fatal("expected RequestWindowClose to return false when workspace has unsaved edits")
	}
	if !shell.UnsavedCloseConfirmOpen() {
		t.Fatal("expected UnsavedCloseConfirmOpen=true")
	}
	tester.Frame()
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyCloseConfirmTitle)) {
		t.Fatalf("expected close confirmation modal title; texts=%v", tester.Texts())
	}

	// Checking "关闭后驻留托盘" persists setting immediately and switches primary action to "驻留托盘".
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyCloseConfirmTrayCheckbox)); err != nil {
		t.Fatalf("click tray checkbox failed: %v", err)
	}
	if !shell.Settings().CloseToTray {
		t.Fatal("expected CloseToTray=true after checking modal checkbox")
	}
	persisted, err := settings.Load(settingsPath)
	if err != nil || !persisted.CloseToTray {
		t.Fatalf("expected CloseToTray persisted in settings.json, got %+v err=%v", persisted, err)
	}
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyCloseConfirmHideTray)); err != nil {
		t.Fatalf("click minimize to tray failed: %v", err)
	}
	if hideCalls != 1 || forceCloseCalls != 0 {
		t.Fatalf("expected hideCalls=1 forceCloseCalls=0, got hide=%d force=%d", hideCalls, forceCloseCalls)
	}
	tester.Advance(theme.Motion.Standard + 20*time.Millisecond)
	tester.Frame()

	// With CloseToTray=true, subsequent RequestWindowClose hides directly without opening modal.
	if shell.RequestWindowClose() {
		t.Fatal("expected RequestWindowClose to intercept and hide to tray")
	}
	if hideCalls != 2 || shell.UnsavedCloseConfirmOpen() {
		t.Fatalf("expected direct hide to tray without modal, hide=%d modal=%v", hideCalls, shell.UnsavedCloseConfirmOpen())
	}

	// Tray Quit bypasses CloseToTray and opens unsaved-changes confirmation modal.
	if shell.RequestAppQuit() {
		t.Fatal("expected RequestAppQuit to return false when dirty")
	}
	tester.Frame()
	if !shell.UnsavedCloseConfirmOpen() {
		t.Fatal("expected RequestAppQuit to open unsaved confirmation modal")
	}

	// Uncheck CloseToTray -> click "保存并退出" -> saves project and invokes forceClose.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyCloseConfirmTrayCheckbox)); err != nil {
		t.Fatalf("uncheck tray checkbox failed: %v", err)
	}
	if shell.Settings().CloseToTray {
		t.Fatal("expected CloseToTray=false after unchecking")
	}
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyCloseConfirmSaveExit)); err != nil {
		t.Fatalf("click Save & Exit failed: %v", err)
	}
	waitForCondition(t, "Save & Exit saved project and triggered forceClose", func() bool {
		return forceCloseCalls == 1 && shell.ProjectPath() == saveTarget && !shell.ProjectDirty()
	})

	// Clean workspace now allows immediate quit.
	if !shell.RequestAppQuit() || !shell.RequestWindowClose() {
		t.Fatal("expected clean workspace with CloseToTray=false to close immediately")
	}

	// Make workspace dirty again and test "不保存并退出".
	shell.Timeline().SplitAtPlayhead(time.Now(), false)
	shell.Timeline().TrimClipRight(shell.Timeline().Clips()[0].ID, 5*time.Second, time.Now(), false)
	if shell.RequestWindowClose() {
		t.Fatal("expected dirty workspace to reopen close modal")
	}
	tester.Frame()
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyCloseConfirmDiscard)); err != nil {
		t.Fatalf("click Discard & Exit failed: %v", err)
	}
	if forceCloseCalls != 2 {
		t.Fatalf("expected Discard & Exit to trigger forceClose, got %d", forceCloseCalls)
	}
}

func TestShellProject_RecentProjectsPopoverOpenMissingAndClear(t *testing.T) {
	dataRoot := t.TempDir()
	cacheDir := filepath.Join(dataRoot, "cache")
	settingsPath := settings.FilePath(dataRoot)
	srcDir := t.TempDir()
	projDir := t.TempDir()
	vidA := filepath.Join(srcDir, "a.mp4")
	if err := os.WriteFile(vidA, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}

	pool := media.NewPool(media.PoolOptions{
		CacheDir:    cacheDir,
		Workers:     1,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, _ string) (media.ProbeResult, error) {
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p",
				AvgFrameRate: 30, RealFrameRate: 30,
				HasAudio: true, AudioCodec: "aac", AudioSampleRate: 48000, AudioChannels: 2,
				Duration: 10 * time.Second, Health: media.HealthNative,
			}, nil
		},
		ThumbFunc: stubThumbFunc,
	})
	defer pool.Close()

	shell := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:     dataRoot,
			CacheDir:     cacheDir,
			SettingsPath: settingsPath,
			Initial:      settings.Default(),
			InitialBins:  media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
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

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// 1. Empty recent popover shows empty state text.
	recentLabel := i18n.T(i18n.LangZhCN, i18n.KeyActionRecent)
	if err := tester.Click(recentLabel); err != nil {
		t.Fatalf("click Recent button failed: %v", err)
	}
	tester.Advance(theme.Motion.Fast + 20*time.Millisecond)
	tester.Frame()
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyRecentProjectsEmpty)) {
		t.Fatalf("expected empty recent projects hint; texts=%v", tester.Texts())
	}

	// Dismiss empty popover via Escape.
	tester.Key(0, mygoui.KeyEscape)
	tester.Advance(theme.Motion.Fast + 20*time.Millisecond)
	tester.Frame()

	// 2. Import video, append clip, and save two distinct projects.
	shell.MediaBin().ImportPaths([]string{vidA}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	shell.Timeline().AppendAsset(pool.Snapshot()[0].ID)
	tester.Frame()

	proj1 := filepath.Join(projDir, "first.tinycut.json")
	proj2 := filepath.Join(projDir, "second.tinycut.json")
	proj3 := filepath.Join(projDir, "third.tinycut.json")
	if err := shell.SaveProjectToPath(proj1); err != nil {
		t.Fatalf("save proj1 failed: %v", err)
	}
	clipID := shell.Timeline().Clips()[0].ID
	shell.Timeline().TrimClipRight(clipID, 5*time.Second, time.Now(), false)
	if err := shell.SaveProjectToPath(proj2); err != nil {
		t.Fatalf("save proj2 failed: %v", err)
	}
	if err := shell.SaveProjectToPath(proj3); err != nil {
		t.Fatalf("save proj3 failed: %v", err)
	}

	recents := shell.RecentProjects()
	if len(recents) != 3 || recents[0] != proj3 || recents[1] != proj2 || recents[2] != proj1 {
		t.Fatalf("expected recent projects [%q, %q, %q], got %v", proj3, proj2, proj1, recents)
	}
	persisted, err := settings.Load(settingsPath)
	if err != nil {
		t.Fatalf("load settings failed: %v", err)
	}
	if len(persisted.RecentProjects) != 3 || persisted.RecentProjects[0] != proj3 || persisted.RecentProjects[1] != proj2 || persisted.RecentProjects[2] != proj1 {
		t.Fatalf("expected persisted recent projects [%q, %q, %q], got %v", proj3, proj2, proj1, persisted.RecentProjects)
	}

	// 2b. Remove top entry (proj3) via row remove button without opening it.
	shell.ResetWorkspace()
	tester.Frame()
	if err := tester.Click(recentLabel); err != nil {
		t.Fatalf("click Recent button failed: %v", err)
	}
	tester.Advance(theme.Motion.Fast + 20*time.Millisecond)
	tester.Frame()
	thirdRect, ok := tester.Find("third.tinycut.json")
	if !ok {
		t.Fatalf("expected third.tinycut.json in recent popover; texts=%v", tester.Texts())
	}
	clearRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyRecentProjectsClear))
	if !ok {
		t.Fatalf("expected Clear Recent button in recent popover; texts=%v", tester.Texts())
	}
	tester.ClickAt(clearRect.X+clearRect.W-12, thirdRect.Y+thirdRect.H)
	tester.Frame()
	recents = shell.RecentProjects()
	if len(recents) != 2 || recents[0] != proj2 || recents[1] != proj1 {
		t.Fatalf("expected [%q, %q] after removing top item, got %v", proj2, proj1, recents)
	}
	if shell.ProjectPath() != "" {
		t.Fatalf("expected removing recent row not to open project, got %q", shell.ProjectPath())
	}
	tester.Key(0, mygoui.KeyEscape)
	tester.Advance(theme.Motion.Fast + 20*time.Millisecond)
	tester.Frame()

	// 3. Open Recent popover, click first.tinycut.json -> loads proj1 and promotes it to front.
	if err := tester.Click(recentLabel); err != nil {
		t.Fatalf("click Recent button failed: %v", err)
	}
	tester.Advance(theme.Motion.Fast + 20*time.Millisecond)
	tester.Frame()
	if err := tester.Click("first.tinycut.json"); err != nil {
		t.Fatalf("click first.tinycut.json in recent popover failed: %v", err)
	}
	tester.Advance(theme.Motion.Fast + 20*time.Millisecond)
	tester.Frame()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	if shell.ProjectPath() != proj1 {
		t.Fatalf("expected opened project %q, got %q", proj1, shell.ProjectPath())
	}
	if clips := shell.Timeline().Clips(); len(clips) != 1 || clips[0].Duration() != 10*time.Second {
		t.Fatalf("expected proj1 10s clip restored, got %+v", clips)
	}
	recents = shell.RecentProjects()
	if len(recents) != 2 || recents[0] != proj1 || recents[1] != proj2 {
		t.Fatalf("expected proj1 promoted to front [%q, %q], got %v", proj1, proj2, recents)
	}

	// 4. Delete proj2 on disk and click second.tinycut.json -> shows missing-file notice and prunes proj2.
	if err := os.Remove(proj2); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click(recentLabel); err != nil {
		t.Fatalf("click Recent button failed: %v", err)
	}
	tester.Advance(theme.Motion.Fast + 20*time.Millisecond)
	tester.Frame()
	if err := tester.Click("second.tinycut.json"); err != nil {
		t.Fatalf("click deleted second.tinycut.json in recent popover failed: %v", err)
	}
	tester.Advance(theme.Motion.Standard + 20*time.Millisecond)
	tester.Frame()

	wantMissingNotice := i18n.Tf(i18n.LangZhCN, i18n.KeyProjectErrNotFound, "second.tinycut.json")
	if !tester.HasText(wantMissingNotice) {
		t.Fatalf("expected missing project notice %q; texts=%v", wantMissingNotice, tester.Texts())
	}
	recents = shell.RecentProjects()
	if len(recents) != 1 || recents[0] != proj1 {
		t.Fatalf("expected stale proj2 pruned leaving [%q], got %v", proj1, recents)
	}

	// 5. Clear Recent removes remaining history and persists empty list.
	if err := tester.Click(recentLabel); err != nil {
		t.Fatalf("click Recent button failed: %v", err)
	}
	tester.Advance(theme.Motion.Fast + 20*time.Millisecond)
	tester.Frame()
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyRecentProjectsClear)); err != nil {
		t.Fatalf("click Clear Recent failed: %v", err)
	}
	tester.Advance(theme.Motion.Fast + 20*time.Millisecond)
	tester.Frame()

	if got := shell.RecentProjects(); len(got) != 0 {
		t.Fatalf("expected empty recent projects after clear, got %v", got)
	}
	persisted, err = settings.Load(settingsPath)
	if err != nil {
		t.Fatalf("reload settings failed: %v", err)
	}
	if len(persisted.RecentProjects) != 0 {
		t.Fatalf("expected persisted RecentProjects empty after clear, got %v", persisted.RecentProjects)
	}
}

func TestShellProject_SavedProjectEditsAutosaveAndCrashRecovery(t *testing.T) {
	dataRoot := t.TempDir()
	cacheDir := filepath.Join(dataRoot, "cache")
	srcDir := t.TempDir()
	vidA := filepath.Join(srcDir, "a.mp4")
	vidB := filepath.Join(srcDir, "b.mp4")
	for _, p := range []string{vidA, vidB} {
		if err := os.WriteFile(p, []byte("video"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	durs := map[string]time.Duration{"a.mp4": 10 * time.Second, "b.mp4": 8 * time.Second}

	// 1. Create and save a clean .tinycut.json project.
	pool1 := newProjectTestPool(cacheDir, durs)
	shell1 := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:         dataRoot,
			CacheDir:         cacheDir,
			SettingsPath:     settings.FilePath(dataRoot),
			AutosaveDebounce: 20 * time.Millisecond,
			Initial:          settings.Default(),
			InitialBins:      media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool1,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})
	shell1.MediaBin().ImportPaths([]string{vidA}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool1.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	shell1.Timeline().AppendAsset(pool1.Snapshot()[0].ID)
	projPath := filepath.Join(t.TempDir(), "saved.tinycut.json")
	if err := shell1.SaveProjectToPath(projPath); err != nil {
		t.Fatal(err)
	}
	shell1.Close()
	pool1.Close()

	// 2. Open the saved .tinycut.json in a fresh session and verify clean probe does NOT create spurious autosave.
	pool2 := newProjectTestPool(cacheDir, durs)
	defer pool2.Close()
	shell2 := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:         dataRoot,
			CacheDir:         cacheDir,
			SettingsPath:     settings.FilePath(dataRoot),
			AutosaveDebounce: 20 * time.Millisecond,
			Initial:          settings.Default(),
			InitialBins:      media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool2,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})
	if err := shell2.OpenProjectFile(projPath); err != nil {
		t.Fatal(err)
	}
	if err := pool2.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	autosaveFile := project.AutosavePath(dataRoot)
	if _, err := os.Stat(autosaveFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no spurious autosave on unedited opened project, got err=%v", err)
	}

	// 3. Perform edits inside the opened saved project WITHOUT pressing Ctrl+S.
	shell2.MediaBin().ImportPaths([]string{vidB}, mygoui.Services{})
	if err := pool2.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	idB := pool2.Snapshot()[0].ID // newest-first: b.mp4 is at index 0
	shell2.Timeline().AppendAsset(idB)
	clips := shell2.Timeline().Clips()
	shell2.Timeline().TrimClipRight(clips[0].ID, 6*time.Second, time.Now(), false)
	shell2.Timeline().SetPlayhead(4 * time.Second)
	shell2.SetTargetFPS(60)

	waitForCondition(t, "autosave.json updated for edited saved project", func() bool {
		doc, err := project.Load(autosaveFile)
		if err != nil {
			return false
		}
		return doc.ProjectPath == projPath && doc.Dirty && len(doc.Assets) == 2 && len(doc.Clips) == 2 &&
			doc.Clips[0].SourceOutNS == int64(6*time.Second) && doc.PlayheadNS == int64(4*time.Second) && doc.TargetFPS == 60
	})

	// Simulate abrupt abnormal exit without Close() or Ctrl+S.
	pool2.Close()

	// 4. Restart and verify full recovery bound to projPath with dirty state preserved.
	pool3 := newProjectTestPool(cacheDir, durs)
	defer pool3.Close()
	shell3 := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:         dataRoot,
			CacheDir:         cacheDir,
			SettingsPath:     settings.FilePath(dataRoot),
			AutosaveDebounce: 20 * time.Millisecond,
			Initial:          settings.Default(),
			InitialBins:      media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool3,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})
	defer shell3.Close()

	if !shell3.RecoveredBannerOpen() || shell3.ProjectPath() != projPath || !shell3.ProjectDirty() {
		t.Fatalf("expected recovered dirty session bound to %q, got banner=%v path=%q dirty=%v",
			projPath, shell3.RecoveredBannerOpen(), shell3.ProjectPath(), shell3.ProjectDirty())
	}
	if gotClips := shell3.Timeline().Clips(); len(gotClips) != 2 || gotClips[0].SourceOut != 6*time.Second {
		t.Fatalf("expected recovered edits on timeline, got %+v", gotClips)
	}
	if snap3 := pool3.Snapshot(); len(snap3) != 2 || snap3[0].Name != "b.mp4" {
		t.Fatalf("expected newest-first asset order preserved across recovery, got %+v", snap3)
	}

	// 5. Saving writes directly to projPath and clears autosave.json.
	if err := shell3.SaveProject(); err != nil {
		t.Fatal(err)
	}
	if shell3.ProjectDirty() || shell3.RecoveredBannerOpen() {
		t.Fatal("expected clean state after SaveProject")
	}
	if _, err := os.Stat(autosaveFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected autosave.json cleared after SaveProject, got err=%v", err)
	}
}

func TestShellProject_PersistVolumeSpeedAndPlaybackState(t *testing.T) {
	dataRoot := t.TempDir()
	cacheDir := filepath.Join(dataRoot, "cache")
	srcDir := t.TempDir()
	vidA := filepath.Join(srcDir, "a.mp4")
	if err := os.WriteFile(vidA, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	durs := map[string]time.Duration{"a.mp4": 12 * time.Second}

	// 1. Configure volume, mute, speed, and active playback, then save to .tinycut.json.
	pool1 := newProjectTestPool(cacheDir, durs)
	shell1 := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:         dataRoot,
			CacheDir:         cacheDir,
			SettingsPath:     settings.FilePath(dataRoot),
			AutosaveDebounce: 20 * time.Millisecond,
			Initial:          settings.Default(),
			InitialBins:      media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool1,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})
	shell1.MediaBin().ImportPaths([]string{vidA}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool1.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	shell1.Timeline().AppendAsset(pool1.Snapshot()[0].ID)
	shell1.Preview().SetVolume(0.42)
	shell1.Preview().SetMuted(true)
	shell1.Preview().SetRate(1.5)
	shell1.Preview().Play()

	projPath := filepath.Join(t.TempDir(), "playback.tinycut.json")
	if err := shell1.SaveProjectToPath(projPath); err != nil {
		t.Fatal(err)
	}
	shell1.Close()
	pool1.Close()

	// 2. Open the saved project in a new session and verify volume, muted, speed, and playing state restored.
	pool2 := newProjectTestPool(cacheDir, durs)
	defer pool2.Close()
	shell2 := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:         dataRoot,
			CacheDir:         cacheDir,
			SettingsPath:     settings.FilePath(dataRoot),
			AutosaveDebounce: 20 * time.Millisecond,
			Initial:          settings.Default(),
			InitialBins:      media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool2,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})
	if err := shell2.OpenProjectFile(projPath); err != nil {
		t.Fatal(err)
	}
	if err := pool2.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if math.Abs(shell2.Preview().Volume()-0.42) > 1e-6 || !shell2.Preview().Muted() ||
		math.Abs(shell2.Preview().Rate()-1.5) > 1e-6 || !shell2.Preview().Playing() {
		t.Fatalf("expected opened project to restore vol=0.42 muted=true rate=1.5 playing=true, got vol=%v muted=%v rate=%v playing=%v",
			shell2.Preview().Volume(), shell2.Preview().Muted(), shell2.Preview().Rate(), shell2.Preview().Playing())
	}

	// 3. Adjust volume/speed/play state without Ctrl+S -> autosave persists them for crash recovery.
	shell2.Preview().Pause()
	shell2.Preview().SetMuted(false)
	shell2.Preview().SetVolume(0.85)
	shell2.Preview().SetRate(2.0)
	shell2.Preview().Play()

	autosaveFile := project.AutosavePath(dataRoot)
	waitForCondition(t, "autosave captures updated playback controls", func() bool {
		doc, err := project.Load(autosaveFile)
		if err != nil || doc.Volume == nil {
			return false
		}
		return math.Abs(*doc.Volume-0.85) < 1e-6 && !doc.Muted && math.Abs(doc.PlaybackRate-2.0) < 1e-6 && doc.Playing
	})

	// Simulate crash and verify recovery restores latest volume/speed/playing state.
	pool2.Close()
	pool3 := newProjectTestPool(cacheDir, durs)
	defer pool3.Close()
	shell3 := NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:         dataRoot,
			CacheDir:         cacheDir,
			SettingsPath:     settings.FilePath(dataRoot),
			AutosaveDebounce: 20 * time.Millisecond,
			Initial:          settings.Default(),
			InitialBins:      media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool3,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        stubPreviewOpener,
		},
	})
	defer shell3.Close()
	if err := pool3.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	if math.Abs(shell3.Preview().Volume()-0.85) > 1e-6 || shell3.Preview().Muted() ||
		math.Abs(shell3.Preview().Rate()-2.0) > 1e-6 || !shell3.Preview().Playing() {
		t.Fatalf("expected crash recovery to restore vol=0.85 muted=false rate=2.0 playing=true, got vol=%v muted=%v rate=%v playing=%v",
			shell3.Preview().Volume(), shell3.Preview().Muted(), shell3.Preview().Rate(), shell3.Preview().Playing())
	}
}
