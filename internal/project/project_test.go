package project

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProjectFileSaveAndLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	clipA := filepath.Join(dir, "a.mp4")
	clipB := filepath.Join(dir, "b.mkv")
	cacheB := filepath.Join(dir, "cache", "b_remux.mp4")

	rawPath := filepath.Join(dir, "my-edit")
	doc := Document{
		TargetFPS:   60,
		PlayheadNS:  int64(3500 * time.Millisecond),
		ZoomPPS:     52.5,
		ScrollX:     180,
		ProjectPath: "should-be-stripped",
		Dirty:       true,
		Assets: []AssetRef{
			{
				ID:         "asset-1",
				Path:       clipA,
				Name:       "a.mp4",
				DurationNS: int64(10 * time.Second),
			},
			{
				ID:               "asset-2",
				Path:             clipB,
				Name:             "b.mkv",
				DurationNS:       int64(8 * time.Second),
				PreprocessedPath: cacheB,
				PreprocessMode:   "remux",
			},
		},
		Clips: []ClipRef{
			{
				ID:               "clip-1",
				AssetID:          "asset-1",
				Name:             "a.mp4",
				SourceDurationNS: int64(10 * time.Second),
				SourceInNS:       int64(1 * time.Second),
				SourceOutNS:      int64(5 * time.Second),
			},
			{
				ID:               "clip-2",
				AssetID:          "asset-2",
				Name:             "b.mkv",
				SourceDurationNS: int64(8 * time.Second),
				SourceInNS:       int64(500 * time.Millisecond),
				SourceOutNS:      int64(6 * time.Second),
			},
		},
	}

	if err := SaveProjectFile(rawPath, doc); err != nil {
		t.Fatalf("SaveProjectFile failed: %v", err)
	}

	savedPath := EnsureProjectExtension(rawPath)
	if !IsProjectFile(savedPath) {
		t.Fatalf("expected .tinycut.json path, got %q", savedPath)
	}

	loaded, err := Load(savedPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if loaded.Version != FormatVersion {
		t.Fatalf("expected version %d, got %d", FormatVersion, loaded.Version)
	}
	if loaded.TargetFPS != 60 {
		t.Fatalf("expected TargetFPS 60, got %d", loaded.TargetFPS)
	}
	if loaded.PlayheadNS != int64(3500*time.Millisecond) {
		t.Fatalf("unexpected PlayheadNS %d", loaded.PlayheadNS)
	}
	if loaded.ZoomPPS != 52.5 || loaded.ScrollX != 180 {
		t.Fatalf("unexpected viewport fields: zoom=%v scroll=%v", loaded.ZoomPPS, loaded.ScrollX)
	}
	if loaded.ProjectPath != "" || loaded.Dirty {
		t.Fatalf("expected user project file to strip autosave metadata, got path=%q dirty=%v", loaded.ProjectPath, loaded.Dirty)
	}
	if len(loaded.Assets) != 2 || len(loaded.Clips) != 2 {
		t.Fatalf("unexpected asset/clip counts: %d/%d", len(loaded.Assets), len(loaded.Clips))
	}
	if loaded.Assets[1].PreprocessedPath != cacheB || loaded.Assets[1].PreprocessMode != "remux" {
		t.Fatalf("preprocessed cache mapping lost: %+v", loaded.Assets[1])
	}
	if loaded.Clips[0].SourceInNS != int64(time.Second) || loaded.Clips[0].SourceOutNS != int64(5*time.Second) {
		t.Fatalf("clip cut points lost: %+v", loaded.Clips[0])
	}

	// Overwrite atomically and verify no leftover .tmp files remain.
	doc.PlayheadNS = int64(4200 * time.Millisecond)
	if err := SaveProjectFile(savedPath, doc); err != nil {
		t.Fatalf("overwrite SaveProjectFile failed: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("unexpected leftover temp file %q", entry.Name())
		}
	}
}

func TestLoadValidationErrors(t *testing.T) {
	dir := t.TempDir()

	corruptPath := filepath.Join(dir, "corrupt.tinycut.json")
	if err := os.WriteFile(corruptPath, []byte("{bad json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(corruptPath); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("expected ErrInvalidFormat for corrupt json, got %v", err)
	}

	futurePath := filepath.Join(dir, "future.tinycut.json")
	if err := os.WriteFile(futurePath, []byte(`{"version": 99, "assets": [], "clips": []}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(futurePath); !errors.Is(err, ErrUnsupportedVersion) {
		t.Fatalf("expected ErrUnsupportedVersion, got %v", err)
	}
}

func TestExtensionHelpers(t *testing.T) {
	if got := EnsureProjectExtension(`C:\proj\demo`); got != `C:\proj\demo.tinycut.json` {
		t.Fatalf("unexpected EnsureProjectExtension: %q", got)
	}
	if got := EnsureProjectExtension(`C:\proj\demo.tinycut`); got != `C:\proj\demo.tinycut.json` {
		t.Fatalf("unexpected EnsureProjectExtension for .tinycut: %q", got)
	}
	if got := EnsureProjectExtension(`C:\proj\demo.TINYCUT.JSON`); !IsProjectFile(got) || got != `C:\proj\demo.TINYCUT.JSON` {
		t.Fatalf("expected existing extension preserved, got %q", got)
	}
	if got := DisplayName(`C:\proj\demo.tinycut.json`); got != "demo.tinycut.json" {
		t.Fatalf("unexpected DisplayName %q", got)
	}
}

func TestAutosaverDebounceFlushAndClear(t *testing.T) {
	dir := t.TempDir()
	autosaveFile := AutosavePath(dir)

	errCh := make(chan error, 4)
	saver := NewAutosaver(autosaveFile, 40*time.Millisecond, func(err error) {
		errCh <- err
	})

	doc1 := Document{
		PlayheadNS: int64(time.Second),
		Assets:     []AssetRef{{ID: "asset-1", Path: `C:\v\1.mp4`, DurationNS: int64(5 * time.Second)}},
	}
	doc2 := Document{
		PlayheadNS: int64(2500 * time.Millisecond),
		Assets:     []AssetRef{{ID: "asset-1", Path: `C:\v\1.mp4`, DurationNS: int64(5 * time.Second)}},
		Clips: []ClipRef{{
			ID:               "clip-1",
			AssetID:          "asset-1",
			Name:             "1.mp4",
			SourceDurationNS: int64(5 * time.Second),
			SourceInNS:       0,
			SourceOutNS:      int64(3 * time.Second),
		}},
		ProjectPath: `C:\v\edit.tinycut.json`,
		Dirty:       true,
	}

	saver.Schedule(doc1)
	saver.Schedule(doc2)

	deadline := time.Now().Add(2 * time.Second)
	var loaded Document
	for time.Now().Before(deadline) {
		var err error
		loaded, err = Load(autosaveFile)
		if err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(loaded.Clips) != 1 || loaded.PlayheadNS != doc2.PlayheadNS || !loaded.Dirty {
		t.Fatalf("expected coalesced doc2 to be persisted, got %+v", loaded)
	}

	// Scheduling an empty workspace removes autosave.json when flushed.
	saver.Schedule(Document{})
	if err := saver.Flush(); err != nil {
		t.Fatalf("Flush failed: %v", err)
	}
	if _, err := os.Stat(autosaveFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected empty document flush to remove autosave.json, got err=%v", err)
	}

	// Scheduling and immediately calling Clear prevents stale timer writes.
	saver.Schedule(doc2)
	if err := saver.Clear(); err != nil {
		t.Fatalf("Clear failed: %v", err)
	}
	time.Sleep(80 * time.Millisecond)
	if _, err := os.Stat(autosaveFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected cleared autosave to remain absent, got err=%v", err)
	}

	if err := saver.Close(false); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	select {
	case err := <-errCh:
		t.Fatalf("unexpected async autosave error: %v", err)
	default:
	}
}

func TestCheckAssetFilesRelocateAndRemove(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "present.mp4")
	relocated := filepath.Join(dir, "found.mp4")
	missing := filepath.Join(dir, "missing.mp4")
	if err := os.WriteFile(existing, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(relocated, []byte("ok2"), 0o644); err != nil {
		t.Fatal(err)
	}

	doc := Document{
		Assets: []AssetRef{
			{ID: "asset-1", Path: existing, Name: "present.mp4", DurationNS: int64(5 * time.Second)},
			{ID: "asset-2", Path: missing, Name: "missing.mp4", DurationNS: int64(4 * time.Second), PreprocessedPath: filepath.Join(dir, "nope.mp4")},
		},
		Clips: []ClipRef{
			{ID: "clip-1", AssetID: "asset-1", Name: "present.mp4", SourceDurationNS: int64(5 * time.Second), SourceInNS: 0, SourceOutNS: int64(5 * time.Second)},
			{ID: "clip-2", AssetID: "asset-2", Name: "missing.mp4", SourceDurationNS: int64(4 * time.Second), SourceInNS: 0, SourceOutNS: int64(4 * time.Second)},
		},
	}

	statuses := CheckAssetFiles(doc)
	if len(statuses) != 2 || !statuses[0].SourceExists || statuses[1].SourceExists || statuses[1].CacheExists {
		t.Fatalf("unexpected CheckAssetFiles output: %+v", statuses)
	}

	if err := RelocateAsset(&doc, "asset-2", existing); !errors.Is(err, ErrDuplicateAssetPath) {
		t.Fatalf("expected ErrDuplicateAssetPath, got %v", err)
	}
	if err := RelocateAsset(&doc, "asset-2", filepath.Join(dir, "still-missing.mp4")); !errors.Is(err, ErrMissingFile) {
		t.Fatalf("expected ErrMissingFile, got %v", err)
	}
	if err := RelocateAsset(&doc, "asset-2", relocated); err != nil {
		t.Fatalf("RelocateAsset failed: %v", err)
	}
	if doc.Assets[1].Path != relocated || doc.Assets[1].Name != "found.mp4" || doc.Assets[1].PreprocessedPath != "" {
		t.Fatalf("unexpected relocated asset: %+v", doc.Assets[1])
	}
	if doc.Clips[1].Name != "found.mp4" {
		t.Fatalf("expected clip name to update on relocate, got %q", doc.Clips[1].Name)
	}

	removedAsset, removedClips := RemoveAsset(&doc, "asset-2")
	if !removedAsset || removedClips != 1 || len(doc.Assets) != 1 || len(doc.Clips) != 1 {
		t.Fatalf("unexpected RemoveAsset result: asset=%v clips=%d doc=%+v", removedAsset, removedClips, doc)
	}
}

func TestProjectFile_PlaybackSettingsRoundTripAndLegacyDefaults(t *testing.T) {
	dir := t.TempDir()
	clipA := filepath.Join(dir, "a.mp4")

	// Explicit zero volume (0.0) must round-trip distinct from omitted field.
	zeroVol := 0.0
	doc := Document{
		PlayheadNS:    int64(2 * time.Second),
		Volume:        &zeroVol,
		Muted:         true,
		PlaybackRate:  1.5,
		Playing:       true,
		PreviewMode:   "asset",
		ActiveAssetID: "asset-1",
		AssetPosNS:    int64(1200 * time.Millisecond),
		Assets: []AssetRef{
			{ID: "asset-1", Path: clipA, Name: "a.mp4", DurationNS: int64(5 * time.Second)},
		},
	}

	p := filepath.Join(dir, "state.tinycut.json")
	if err := SaveProjectFile(p, doc); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Volume == nil || *loaded.Volume != 0.0 || !loaded.Muted || loaded.PlaybackRate != 1.5 ||
		!loaded.Playing || loaded.PreviewMode != "asset" || loaded.ActiveAssetID != "asset-1" ||
		loaded.AssetPosNS != int64(1200*time.Millisecond) {
		t.Fatalf("playback state round-trip mismatch: %+v", loaded)
	}

	// Legacy JSON without volume/rate/playing keeps Volume == nil so UI defaults cleanly to 100%.
	legacyPath := filepath.Join(dir, "legacy.tinycut.json")
	legacyJSON := `{"version":1,"playhead_ns":1000000000,"assets":[],"clips":[]}`
	if err := os.WriteFile(legacyPath, []byte(legacyJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	legacyDoc, err := Load(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	if legacyDoc.Volume != nil || legacyDoc.Muted || legacyDoc.PlaybackRate != 0 || legacyDoc.Playing {
		t.Fatalf("unexpected legacy defaults: %+v", legacyDoc)
	}
}

func TestProjectDocumentCachePreferenceAndExportMetadata(t *testing.T) {
	dir := t.TempDir()

	legacyPath := filepath.Join(dir, "legacy-cache.tinycut.json")
	if err := os.WriteFile(legacyPath, []byte(`{"version":1,"assets":[],"clips":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	legacy, err := Load(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	if legacy.ClearsCacheOnExit() || legacy.HasExported() {
		t.Fatalf("expected legacy project defaults to keep cache and no exports, got %+v", legacy)
	}

	doc := Document{Version: FormatVersion}
	doc.SetClearCacheOnExit(false)
	cp := doc.Clone()
	*cp.ClearCacheOnExit = true
	if doc.ClearsCacheOnExit() {
		t.Fatal("Clone must deep-copy ClearCacheOnExit")
	}

	clearPref := Document{Version: FormatVersion}
	clearPref.SetClearCacheOnExit(true)
	if !clearPref.ClearsCacheOnExit() {
		t.Fatal("explicit clear-cache preference must be honored without exports")
	}

	doc.RecordExportSuccess()
	doc.RecordExportSuccess()
	if !doc.HasExported() || doc.ExportCount != 2 {
		t.Fatalf("unexpected export count after two successes: %d", doc.ExportCount)
	}
	if doc.ClearsCacheOnExit() {
		t.Fatal("successful exports must retain the project cache")
	}
	doc.SetClearCacheOnExit(true)
	if doc.ClearsCacheOnExit() {
		t.Fatal("exported projects must never clear their cache on exit")
	}
	doc.SetClearCacheOnExit(false)

	path := filepath.Join(dir, "exported.tinycut.json")
	if err := SaveProjectFile(path, doc); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ExportCount != 2 || loaded.ClearsCacheOnExit() {
		t.Fatalf("cache/export metadata round-trip mismatch: %+v", loaded)
	}

	// A tampered exported project still retains its cache after normalization.
	rawPath := filepath.Join(dir, "tampered.tinycut.json")
	if err := os.WriteFile(rawPath, []byte(`{"version":1,"assets":[],"clips":[],"clear_cache_on_exit":true,"export_count":3}`), 0o644); err != nil {
		t.Fatal(err)
	}
	tampered, err := Load(rawPath)
	if err != nil {
		t.Fatal(err)
	}
	if tampered.ClearsCacheOnExit() {
		t.Fatal("exported project must normalize to retain cache")
	}

	// A project that explicitly disabled cleanup round-trips that preference.
	keepPath := filepath.Join(dir, "keep.tinycut.json")
	keep := Document{Version: FormatVersion, Assets: []AssetRef{}, Clips: []ClipRef{}}
	keep.SetClearCacheOnExit(false)
	if err := SaveProjectFile(keepPath, keep); err != nil {
		t.Fatal(err)
	}
	kept, err := Load(keepPath)
	if err != nil {
		t.Fatal(err)
	}
	if kept.ClearsCacheOnExit() {
		t.Fatalf("expected explicit keep-cache preference to round-trip, got %+v", kept)
	}
}
