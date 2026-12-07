//go:build windows

package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseItemPIDL_Windows(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "exported.mp4")
	if err := os.WriteFile(filePath, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := runWithSTACOM(func() error {
		pidl, err := parseItemPIDL(filePath)
		if err != nil {
			return err
		}
		_, _, _ = procCoTaskMemFree.Call(pidl)
		if _, err := parseItemPIDL(filepath.Join(dir, "nonexistent.mp4")); err == nil {
			t.Fatal("expected parseItemPIDL to fail on missing file")
		}
		return nil
	}); err != nil {
		t.Fatalf("parseItemPIDL failed: %v", err)
	}
}
