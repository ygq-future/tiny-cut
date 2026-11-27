package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tiny-cut/internal/media"
	"tiny-cut/internal/project"
)

func TestResolveDataPaths_StandardMode(t *testing.T) {
	tmp := t.TempDir()
	exeDir := filepath.Join(tmp, "install")
	localAppData := filepath.Join(tmp, "LocalAppData")
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}

	paths, err := ResolveDataPaths(filepath.Join(exeDir, "tiny-cut.exe"), localAppData)
	if err != nil {
		t.Fatalf("ResolveDataPaths failed: %v", err)
	}
	if paths.Portable {
		t.Fatal("expected Portable=false when no portable marker exists")
	}

	wantRoot := filepath.Join(localAppData, Name)
	if paths.Root != wantRoot {
		t.Fatalf("expected Root %q, got %q", wantRoot, paths.Root)
	}
	if paths.CacheDir != filepath.Join(wantRoot, "cache") {
		t.Fatalf("unexpected CacheDir %q", paths.CacheDir)
	}
	if paths.BinDir != filepath.Join(wantRoot, "bin") {
		t.Fatalf("unexpected BinDir %q", paths.BinDir)
	}
	if paths.LogsDir != filepath.Join(wantRoot, "logs") {
		t.Fatalf("unexpected LogsDir %q", paths.LogsDir)
	}
	if paths.LogsDir != filepath.Join(wantRoot, "logs") {
		t.Fatalf("unexpected LogsDir %q", paths.LogsDir)
	}

	if err := paths.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs failed: %v", err)
	}
	for _, dir := range []string{paths.Root, paths.CacheDir, paths.BinDir, paths.LogsDir} {
		if info, statErr := os.Stat(dir); statErr != nil || !info.IsDir() {
			t.Fatalf("expected directory %q to exist", dir)
		}
	}
}

func TestResolveDataPaths_PortableModeDoesNotTouchLocalAppData(t *testing.T) {
	tmp := t.TempDir()
	exeDir := filepath.Join(tmp, "portable-app")
	localAppData := filepath.Join(tmp, "LocalAppData")
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(exeDir, "portable"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	paths, err := ResolveDataPaths(filepath.Join(exeDir, "tiny-cut.exe"), localAppData)
	if err != nil {
		t.Fatalf("ResolveDataPaths failed: %v", err)
	}
	if !paths.Portable {
		t.Fatal("expected Portable=true when portable marker exists")
	}

	wantRoot := filepath.Join(exeDir, "data")
	if paths.Root != wantRoot {
		t.Fatalf("expected Root %q, got %q", wantRoot, paths.Root)
	}
	if paths.CacheDir != filepath.Join(wantRoot, "cache") {
		t.Fatalf("unexpected CacheDir %q", paths.CacheDir)
	}
	if paths.BinDir != filepath.Join(wantRoot, "bin") {
		t.Fatalf("unexpected BinDir %q", paths.BinDir)
	}
	if paths.LogsDir != filepath.Join(wantRoot, "logs") {
		t.Fatalf("unexpected LogsDir %q", paths.LogsDir)
	}

	if err := paths.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs failed: %v", err)
	}
	if _, statErr := os.Stat(localAppData); !os.IsNotExist(statErr) {
		t.Fatalf("portable mode must not create or write to LOCALAPPDATA %q", localAppData)
	}
}

func TestPreprocessCachePath_PortableAndStandardIsolation(t *testing.T) {
	tmp := t.TempDir()
	portableExeDir := filepath.Join(tmp, "portable-app")
	standardExeDir := filepath.Join(tmp, "standard-app")
	localAppData := filepath.Join(tmp, "LocalAppData")
	sourceDir := filepath.Join(tmp, "source-videos")

	for _, d := range []string{portableExeDir, standardExeDir, sourceDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(portableExeDir, "portable"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	portablePaths, err := ResolveDataPaths(filepath.Join(portableExeDir, "tiny-cut.exe"), localAppData)
	if err != nil {
		t.Fatal(err)
	}
	standardPaths, err := ResolveDataPaths(filepath.Join(standardExeDir, "tiny-cut.exe"), localAppData)
	if err != nil {
		t.Fatal(err)
	}

	sourceVideo := filepath.Join(sourceDir, "input.mkv")
	spec := media.TargetSpec{Width: 1920, Height: 1080, FPS: 30}

	portableCache := media.PreprocessCachePath(portablePaths.CacheDir, sourceVideo, 1700000000, 1024, media.PreprocessRemux, spec)
	standardCache := media.PreprocessCachePath(standardPaths.CacheDir, sourceVideo, 1700000000, 1024, media.PreprocessRemux, spec)

	wantPortableDir := filepath.Join(portableExeDir, "data", "cache", "preprocessed")
	if filepath.Dir(portableCache) != wantPortableDir {
		t.Fatalf("expected portable preprocess cache under %q, got %q", wantPortableDir, portableCache)
	}
	if strings.HasPrefix(strings.ToLower(portableCache), strings.ToLower(localAppData)) {
		t.Fatalf("portable preprocess cache %q must not point into LOCALAPPDATA %q", portableCache, localAppData)
	}
	if strings.HasPrefix(strings.ToLower(portableCache), strings.ToLower(sourceDir)) {
		t.Fatalf("preprocess cache %q must never write inside source directory %q", portableCache, sourceDir)
	}

	wantStandardDir := filepath.Join(localAppData, Name, "cache", "preprocessed")
	if filepath.Dir(standardCache) != wantStandardDir {
		t.Fatalf("expected standard preprocess cache under %q, got %q", wantStandardDir, standardCache)
	}
}

func TestAutosavePath_PortableAndStandardIsolation(t *testing.T) {
	tmp := t.TempDir()
	portableExeDir := filepath.Join(tmp, "portable-app")
	standardExeDir := filepath.Join(tmp, "standard-app")
	localAppData := filepath.Join(tmp, "LocalAppData")

	for _, d := range []string{portableExeDir, standardExeDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(portableExeDir, "portable"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	portablePaths, err := ResolveDataPaths(filepath.Join(portableExeDir, "tiny-cut.exe"), localAppData)
	if err != nil {
		t.Fatal(err)
	}
	if err := portablePaths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	standardPaths, err := ResolveDataPaths(filepath.Join(standardExeDir, "tiny-cut.exe"), localAppData)
	if err != nil {
		t.Fatal(err)
	}

	portableAutosave := project.AutosavePath(portablePaths.Root)
	wantPortable := filepath.Join(portableExeDir, "data", "autosave.json")
	if portableAutosave != wantPortable {
		t.Fatalf("expected portable autosave path %q, got %q", wantPortable, portableAutosave)
	}
	if _, statErr := os.Stat(localAppData); !os.IsNotExist(statErr) {
		t.Fatalf("portable mode must not touch LOCALAPPDATA %q", localAppData)
	}

	standardAutosave := project.AutosavePath(standardPaths.Root)
	wantStandard := filepath.Join(localAppData, Name, "autosave.json")
	if standardAutosave != wantStandard {
		t.Fatalf("expected standard autosave path %q, got %q", wantStandard, standardAutosave)
	}
}
