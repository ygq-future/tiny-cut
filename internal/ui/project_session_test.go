package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"tiny-cut/internal/media"
	"tiny-cut/internal/project"
)

func setupStandaloneProjectSession(t *testing.T, dataRoot string, autosaveDebounce time.Duration, specs map[string]media.ProbeResult) (*ProjectSession, *media.Pool, *TimelineState) {
	t.Helper()
	cacheDir := filepath.Join(dataRoot, "cache")
	pool := media.NewPool(media.PoolOptions{
		CacheDir:    cacheDir,
		Workers:     1,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ThumbFunc:   stubThumbFunc,
		ProbeFunc: func(_ context.Context, _, filePath string) (media.ProbeResult, error) {
			if spec, ok := specs[filepath.Base(filePath)]; ok {
				return spec, nil
			}
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative,
			}, nil
		},
	})
	t.Cleanup(pool.Close)

	tl := NewTimelineState(TimelineConfig{
		Pool:             pool,
		CacheDir:         cacheDir,
		FilmstripExtract: stubFilmstripExtract,
		WaveformExtract:  stubWaveformExtract,
	})
	t.Cleanup(tl.Close)

	mb := NewMediaBinState(MediaBinConfig{Pool: pool})
	sess := NewProjectSession(ProjectSessionConfig{
		AutosavePath:     project.AutosavePath(dataRoot),
		AutosaveDebounce: autosaveDebounce,
		Pool:             pool,
		Timeline:         tl,
		MediaBin:         mb,
	})
	t.Cleanup(sess.Close)
	return sess, pool, tl
}

func TestProjectSession_StandaloneSaveOpenDirtyAndReset(t *testing.T) {
	dataRoot := t.TempDir()
	srcDir := t.TempDir()
	vidA := filepath.Join(srcDir, "a.mp4")
	if err := os.WriteFile(vidA, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}

	sess, pool, tl := setupStandaloneProjectSession(t, dataRoot, 20*time.Millisecond, map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
	})
	var recents []string
	var invalidated int
	sess.onRecordRecent = func(p string) { recents = append(recents, p) }
	sess.onInvalidate = func() { invalidated++ }

	pool.AddPaths([]string{vidA})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	idA := pool.Snapshot()[0].ID
	if !tl.AppendAsset(idA) {
		t.Fatal("failed to append clip")
	}
	sess.MarkEdited()
	if !sess.Dirty() {
		t.Fatal("expected ProjectSession.Dirty() == true after edit")
	}

	projPath := filepath.Join(t.TempDir(), "standalone.tinycut.json")
	if err := sess.SaveToPath(projPath); err != nil {
		t.Fatalf("SaveToPath failed: %v", err)
	}
	if sess.Dirty() || sess.Path() != projPath || len(recents) != 1 || recents[0] != projPath {
		t.Fatalf("unexpected post-save session state: dirty=%v path=%q recents=%v", sess.Dirty(), sess.Path(), recents)
	}

	sess.Reset()
	if sess.Path() != "" || sess.Dirty() || tl.ClipCount() != 0 || len(pool.Snapshot()) != 0 {
		t.Fatalf("expected Reset to clear path, dirty, timeline, and pool")
	}

	if err := sess.OpenFile(projPath); err != nil {
		t.Fatalf("OpenFile failed: %v", err)
	}
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if sess.Path() != projPath || sess.Dirty() || tl.ClipCount() != 1 {
		t.Fatalf("unexpected post-open state: path=%q dirty=%v clips=%d", sess.Path(), sess.Dirty(), tl.ClipCount())
	}
	banner := sess.BannerSnapshot()
	if banner.notice.empty() || banner.noticeDanger || invalidated == 0 {
		t.Fatalf("expected non-danger open notice banner & invalidations, got banner=%+v invalidated=%d", banner, invalidated)
	}
}

func TestProjectSession_RelocateAssetAndBannerState(t *testing.T) {
	dataRoot := t.TempDir()
	srcDir := t.TempDir()
	vidB := filepath.Join(srcDir, "missing_b.mp4")
	vidC := filepath.Join(srcDir, "relocated_b.mp4")
	if err := os.WriteFile(vidC, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Seed autosave document referencing missing vidB.
	autosaveFile := project.AutosavePath(dataRoot)
	seed := project.Document{
		Version: project.FormatVersion,
		Assets: []project.AssetRef{
			{ID: "asset-missing", Path: vidB, Name: "missing_b.mp4", DurationNS: int64(8 * time.Second)},
		},
		Clips: []project.ClipRef{
			{ID: "clip-1", AssetID: "asset-missing", Name: "missing_b.mp4", SourceDurationNS: int64(8 * time.Second), SourceInNS: 0, SourceOutNS: int64(8 * time.Second)},
		},
		Dirty: true,
	}
	if err := project.Save(autosaveFile, seed); err != nil {
		t.Fatal(err)
	}

	sess, pool, tl := setupStandaloneProjectSession(t, dataRoot, 20*time.Millisecond, map[string]media.ProbeResult{
		"relocated_b.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 8 * time.Second, Health: media.HealthNative},
	})
	recovered, missing := sess.RecoverAutosave()
	if !recovered || missing != 1 || !sess.RecoveredBannerOpen() {
		t.Fatalf("expected autosave recovery with 1 missing asset, recovered=%v missing=%d banner=%v", recovered, missing, sess.RecoveredBannerOpen())
	}

	if err := sess.RelocateAsset("asset-missing", vidC); err != nil {
		t.Fatalf("RelocateAsset failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if got := tl.Clips()[0].Name; got != "relocated_b.mp4" {
		t.Fatalf("expected relocated clip name relocated_b.mp4, got %q", got)
	}
	if banner := sess.BannerSnapshot(); banner.recoveredMissing != 0 {
		t.Fatalf("expected recoveredMissing == 0 after relocation, got %+v", banner)
	}

	sess.DismissRecoveredBanner()
	if sess.RecoveredBannerOpen() {
		t.Fatal("expected DismissRecoveredBanner to hide recovery banner")
	}
}

func TestProjectSession_PrepareUpdateRestartPreservesAutosave(t *testing.T) {
	dataRoot := t.TempDir()
	srcDir := t.TempDir()
	vidA := filepath.Join(srcDir, "a.mp4")
	if err := os.WriteFile(vidA, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}

	sess, pool, tl := setupStandaloneProjectSession(t, dataRoot, time.Second, nil)
	pool.AddPaths([]string{vidA})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	tl.AppendAsset(pool.Snapshot()[0].ID)
	sess.PrepareUpdateRestart()
	sess.Close()

	autosaveFile := project.AutosavePath(dataRoot)
	if _, err := os.Stat(autosaveFile); err != nil {
		t.Fatalf("expected autosave preserved after PrepareUpdateRestart+Close, got err=%v", err)
	}

	// Verify normal Close without PrepareUpdateRestart removes autosave.
	sess2, pool2, tl2 := setupStandaloneProjectSession(t, t.TempDir(), 10*time.Millisecond, nil)
	pool2.AddPaths([]string{vidA})
	if err := pool2.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	tl2.AppendAsset(pool2.Snapshot()[0].ID)
	sess2.MarkEdited()
	sess2.Close()
	if _, err := os.Stat(sess2.autosavePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected normal Close to clear autosave, got err=%v", err)
	}
}

func TestInspector_CollectSnapshotNarrowDataSource(t *testing.T) {
	dir := t.TempDir()
	cacheDir := filepath.Join(dir, "cache")
	vid := filepath.Join(dir, "insp.mp4")
	if err := os.WriteFile(vid, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}

	pool := media.NewPool(media.PoolOptions{
		CacheDir:    cacheDir,
		Workers:     1,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ThumbFunc:   stubThumbFunc,
		ProbeFunc: func(_ context.Context, _, _ string) (media.ProbeResult, error) {
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30,
				Duration: 10 * time.Second, Health: media.HealthNative,
			}, nil
		},
	})
	defer pool.Close()

	tl := NewTimelineState(TimelineConfig{
		Pool:             pool,
		CacheDir:         cacheDir,
		FilmstripExtract: stubFilmstripExtract,
		WaveformExtract:  stubWaveformExtract,
	})
	defer tl.Close()

	pool.AddPaths([]string{vid})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	tl.AppendAsset(pool.Snapshot()[0].ID)

	preview := NewPreviewState(PreviewConfig{
		Pool:  pool,
		Track: tl.Track(),
	})
	defer preview.Close()

	snap := collectInspectorSnapshot(inspectorDataSource{
		encoder:  "h264_nvenc",
		pool:     pool,
		timeline: tl,
		preview:  preview,
	})
	if snap.encoder != "h264_nvenc" || snap.timelineClipCount != 1 || !snap.hasInspectedClip || !snap.hasInspectedAsset {
		t.Fatalf("unexpected inspector snapshot from narrow data source: %+v", snap)
	}
	if snap.inspectedAsset.Name != "insp.mp4" || snap.isEmptyWorkspace {
		t.Fatalf("expected inspected asset insp.mp4 and non-empty workspace, got %+v", snap)
	}
}

func TestProjectSession_ProjectCachePreferenceAndExportMetadata(t *testing.T) {
	dataRoot := t.TempDir()
	sess, _, _ := setupStandaloneProjectSession(t, dataRoot, 20*time.Millisecond, nil)

	if sess.ClearCacheOnExit() || sess.ExportCount() != 0 {
		t.Fatalf("new project must default to keeping cache with zero exports, got clear=%v count=%d", sess.ClearCacheOnExit(), sess.ExportCount())
	}

	projPath := filepath.Join(t.TempDir(), "cache-pref.tinycut.json")
	if err := sess.SaveToPath(projPath); err != nil {
		t.Fatalf("SaveToPath failed: %v", err)
	}
	doc, err := project.Load(projPath)
	if err != nil {
		t.Fatal(err)
	}
	if doc.ClearsCacheOnExit() || doc.ExportCount != 0 {
		t.Fatalf("expected saved project to keep cache by default, got %+v", doc)
	}

	sess.SetClearCacheOnExit(true)
	if !sess.ClearCacheOnExit() {
		t.Fatal("expected in-memory project preference to update")
	}
	doc, err = project.Load(projPath)
	if err != nil {
		t.Fatal(err)
	}
	if !doc.ClearsCacheOnExit() {
		t.Fatalf("expected clear-cache preference persisted without an explicit save, got %+v", doc)
	}

	sess.RecordExportSuccess()
	if sess.ExportCount() != 1 || sess.ClearCacheOnExit() {
		t.Fatalf("expected export to record count and keep cache, got count=%d clear=%v", sess.ExportCount(), sess.ClearCacheOnExit())
	}
	doc, err = project.Load(projPath)
	if err != nil {
		t.Fatal(err)
	}
	if doc.ExportCount != 1 || doc.ClearsCacheOnExit() {
		t.Fatalf("expected export metadata persisted immediately, got %+v", doc)
	}

	sess.SetClearCacheOnExit(true)
	if sess.ClearCacheOnExit() {
		t.Fatal("exported project must not re-enable cache cleanup")
	}

	sess.Reset()
	if sess.ClearCacheOnExit() || sess.ExportCount() != 0 {
		t.Fatalf("Reset must restore new-project cache defaults, got clear=%v count=%d", sess.ClearCacheOnExit(), sess.ExportCount())
	}
	if err := sess.OpenFile(projPath); err != nil {
		t.Fatalf("OpenFile failed: %v", err)
	}
	if sess.ExportCount() != 1 || sess.ClearCacheOnExit() {
		t.Fatalf("expected reopened project to restore export metadata and retained cache, got clear=%v count=%d", sess.ClearCacheOnExit(), sess.ExportCount())
	}
}
