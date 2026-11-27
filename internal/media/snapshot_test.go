package media

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestEnsureSnapshotExtensionAndNextPath(t *testing.T) {
	if got := EnsureSnapshotExtension(""); got != "" {
		t.Fatalf("empty path = %q, want empty", got)
	}
	if got := EnsureSnapshotExtension(`C:\shots\frame`); got != `C:\shots\frame.png` {
		t.Fatalf("missing ext = %q, want .png appended", got)
	}
	if got := EnsureSnapshotExtension(`C:\shots\frame.PNG`); got != `C:\shots\frame.PNG` {
		t.Fatalf("PNG ext altered: %q", got)
	}
	if got := EnsureSnapshotExtension(`C:\shots\frame.jpg`); got != `C:\shots\frame.jpg` {
		t.Fatalf("jpg ext altered: %q", got)
	}
	if got := EnsureSnapshotExtension(`C:\shots\frame.jpeg`); got != `C:\shots\frame.jpeg` {
		t.Fatalf("jpeg ext altered: %q", got)
	}

	dir := t.TempDir()
	now := time.Date(2026, 11, 27, 15, 0, 0, 0, time.Local)
	first := NextSnapshotFilePath(dir, now)
	if filepath.Base(first) != "tinycut_snapshot_20261127_01.png" {
		t.Fatalf("first snapshot path = %q", first)
	}
	if err := os.WriteFile(first, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	second := NextSnapshotFilePath(dir, now)
	if filepath.Base(second) != "tinycut_snapshot_20261127_02.png" {
		t.Fatalf("second snapshot path = %q", second)
	}
}

func TestBuildSnapshotArgs(t *testing.T) {
	zeroArgs := BuildSnapshotArgs("in.mp4", "out.png", 0)
	if slices.Contains(zeroArgs, "-ss") {
		t.Fatalf("zero timestamp should omit -ss, got %v", zeroArgs)
	}
	if !slices.Contains(zeroArgs, "-compression_level") {
		t.Fatalf("PNG output should set -compression_level, got %v", zeroArgs)
	}

	shortArgs := BuildSnapshotArgs("in.mp4", "out.jpg", 1250*time.Millisecond)
	inIdx := slices.Index(shortArgs, "-i")
	ssIdx := slices.Index(shortArgs, "-ss")
	if inIdx < 0 || ssIdx < 0 || ssIdx < inIdx {
		t.Fatalf("timestamp <= 2s should place -ss after -i, got %v", shortArgs)
	}
	if !slices.Contains(shortArgs, "-q:v") {
		t.Fatalf("JPEG output should set -q:v, got %v", shortArgs)
	}

	longArgs := BuildSnapshotArgs("in.mp4", "out.png", 10*time.Second)
	if longArgs[4] != "-ss" || longArgs[5] != "8.000000" || longArgs[6] != "-i" || longArgs[8] != "-ss" || longArgs[9] != "2.000000" {
		t.Fatalf("timestamp > 2s should split pre-seek (8s) + accurate seek (2s), got %v", longArgs)
	}

	eofArgs := BuildSnapshotEOFArgs("in.mp4", "out.jpeg")
	if !slices.Contains(eofArgs, "-sseof") || !slices.Contains(eofArgs, "-q:v") {
		t.Fatalf("unexpected EOF args: %v", eofArgs)
	}
}

func TestCaptureSnapshotValidation(t *testing.T) {
	dir := t.TempDir()
	if _, err := CaptureSnapshot(context.Background(), SnapshotRequest{
		VideoPath:  "in.mp4",
		OutputPath: filepath.Join(dir, "out.png"),
	}); err == nil {
		t.Fatal("expected error when FFmpegPath is empty")
	}
	if _, err := CaptureSnapshot(context.Background(), SnapshotRequest{
		FFmpegPath: "ffmpeg.exe",
		OutputPath: filepath.Join(dir, "out.png"),
	}); err == nil {
		t.Fatal("expected error when VideoPath is empty")
	}
	if _, err := CaptureSnapshot(context.Background(), SnapshotRequest{
		FFmpegPath: "ffmpeg.exe",
		VideoPath:  "in.mp4",
	}); err == nil {
		t.Fatal("expected error when OutputPath is empty")
	}
}
