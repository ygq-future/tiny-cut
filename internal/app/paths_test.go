package app

import (
	"os"
	"path/filepath"
	"testing"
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

	if err := paths.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs failed: %v", err)
	}
	for _, dir := range []string{paths.Root, paths.CacheDir, paths.BinDir} {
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

	if err := paths.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs failed: %v", err)
	}
	if _, statErr := os.Stat(localAppData); !os.IsNotExist(statErr) {
		t.Fatalf("portable mode must not create or write to LOCALAPPDATA %q", localAppData)
	}
}
