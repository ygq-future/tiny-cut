package settings

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/ui/theme"
)

func TestLoadMissingReturnsDefault(t *testing.T) {
	path := FilePath(t.TempDir())
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load missing file returned error: %v", err)
	}
	if !reflect.DeepEqual(got, Default()) {
		t.Fatalf("Load missing = %+v, want %+v", got, Default())
	}
}

func TestSaveAndLoadAtomicRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := FilePath(dir)

	want := Settings{
		Theme:            theme.ModeLight,
		Language:         i18n.LangEnUS,
		ClearCacheOnExit: true,
		CloseToTray:      true,
		AutoCheckUpdates: false,
		DefaultExportDir: ExportDirLast,
		AfterExport:      AfterExportPlay,
		LastExportDir:    `D:\Exports\tiny-cut`,
		RecentProjects:   []string{`D:\Projects\a.tinycut.json`, `D:\Projects\b.tinycut.json`},
		InspectorOpen:    false,
	}

	if err := Save(path, want); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round-trip got %+v, want %+v", got, want)
	}

	// Verify no leftover .tmp files exist.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "settings.json" {
		t.Fatalf("expected only settings.json in dir, got %v", entries)
	}
}

func TestLoadCorruptAndInvalidFieldsFallback(t *testing.T) {
	dir := t.TempDir()
	corruptPath := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corruptPath, []byte("{bad-json"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := Load(corruptPath)
	if err == nil {
		t.Fatal("expected error for corrupt JSON")
	}
	if !reflect.DeepEqual(got, Default()) {
		t.Fatalf("expected Default() on corrupt JSON, got %+v", got)
	}

	invalidPath := filepath.Join(dir, "invalid.json")
	if err := os.WriteFile(invalidPath, []byte(`{"theme":"neon","language":"xx","default_export_dir":"mars","after_export":"explode"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err = Load(invalidPath)
	if err != nil {
		t.Fatalf("unexpected error for invalid enum values: %v", err)
	}
	if !reflect.DeepEqual(got, Default()) {
		t.Fatalf("expected invalid enums normalized to Default(), got %+v", got)
	}
	if !got.AutoCheckUpdates {
		t.Fatal("expected legacy JSON omitting auto_check_updates to default to true")
	}
	if !got.InspectorOpen {
		t.Fatal("expected legacy JSON omitting inspector_open to default to true")
	}
}

func TestRecentProjects_RecordDedupCapRemoveAndRoundTrip(t *testing.T) {
	var recent []string
	for i := 1; i <= MaxRecentProjects+2; i++ {
		p := filepath.Join(`C:\Projects`, string(rune('a'+i-1))+".tinycut.json")
		recent = RecordRecentProject(recent, p)
	}
	if len(recent) != MaxRecentProjects {
		t.Fatalf("expected capped len=%d, got %d", MaxRecentProjects, len(recent))
	}
	if filepath.Base(recent[0]) != "l.tinycut.json" {
		t.Fatalf("expected most recent first, got %q", recent[0])
	}

	// Re-recording an existing entry with different casing/slashes promotes it to front without duplicating.
	promoted := `c:/projects/k.tinycut.json`
	recent = RecordRecentProject(recent, promoted)
	if len(recent) != MaxRecentProjects {
		t.Fatalf("expected deduped len=%d, got %d", MaxRecentProjects, len(recent))
	}
	if filepath.Base(recent[0]) != "k.tinycut.json" {
		t.Fatalf("expected promoted item first, got %q", recent[0])
	}

	// Removing removes case/slash-insensitively.
	recent = RemoveRecentProject(recent, `C:\Projects\K.tinycut.json`)
	if len(recent) != MaxRecentProjects-1 {
		t.Fatalf("expected len=%d after removal, got %d", MaxRecentProjects-1, len(recent))
	}
	if filepath.Base(recent[0]) == "k.tinycut.json" {
		t.Fatalf("expected k.tinycut.json removed, got %v", recent)
	}

	// Persistence round-trip.
	path := FilePath(t.TempDir())
	st := Default()
	st.RecentProjects = recent
	if err := Save(path, st); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if !reflect.DeepEqual(loaded.RecentProjects, recent) {
		t.Fatalf("persisted RecentProjects = %v, want %v", loaded.RecentProjects, recent)
	}
}

func TestDirSizeAndClearDir(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "cache")
	if err := os.MkdirAll(filepath.Join(cacheDir, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "a.tmp"), make([]byte, 128), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "nested", "b.tmp"), make([]byte, 256), 0o644); err != nil {
		t.Fatal(err)
	}

	size, err := DirSize(cacheDir)
	if err != nil {
		t.Fatalf("DirSize failed: %v", err)
	}
	if size != 384 {
		t.Fatalf("DirSize = %d, want 384", size)
	}

	if err := ClearDir(cacheDir); err != nil {
		t.Fatalf("ClearDir failed: %v", err)
	}
	sizeAfter, err := DirSize(cacheDir)
	if err != nil {
		t.Fatalf("DirSize after clear failed: %v", err)
	}
	if sizeAfter != 0 {
		t.Fatalf("DirSize after clear = %d, want 0", sizeAfter)
	}
}
