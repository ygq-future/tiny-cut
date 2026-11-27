package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // register JPEG decoder for snapshot dimension verification
	_ "image/png"  // register PNG decoder for snapshot dimension verification
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const snapshotAccurateSeekLead = 2 * time.Second

// SnapshotRequest configures a full-resolution frame capture at Timestamp.
type SnapshotRequest struct {
	FFmpegPath string
	VideoPath  string
	OutputPath string
	Timestamp  time.Duration
	Duration   time.Duration
}

// SnapshotResult describes a successfully written full-resolution frame image.
type SnapshotResult struct {
	OutputPath string
	FileSize   int64
	Width      int
	Height     int
}

// SnapshotFunc captures a single full-resolution video frame and writes it to OutputPath.
type SnapshotFunc func(ctx context.Context, req SnapshotRequest) (SnapshotResult, error)

// EnsureSnapshotExtension preserves .png/.jpg/.jpeg extensions and appends .png otherwise.
func EnsureSnapshotExtension(path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ""
	}
	ext := strings.ToLower(filepath.Ext(trimmed))
	switch ext {
	case ".png", ".jpg", ".jpeg":
		return trimmed
	default:
		return trimmed + ".png"
	}
}

// NextSnapshotFilePath returns a non-colliding snapshot file path formatted as
// tinycut_snapshot_YYYYMMDD_NN.png inside dir.
func NextSnapshotFilePath(dir string, now time.Time) string {
	cleanDir := filepath.Clean(dir)
	if cleanDir == "" || cleanDir == "." {
		cleanDir = "."
	}
	dateTag := now.Format("20060102")
	for seq := 1; seq <= 9999; seq++ {
		name := fmt.Sprintf("tinycut_snapshot_%s_%02d.png", dateTag, seq)
		candidate := filepath.Join(cleanDir, name)
		if _, err := os.Stat(candidate); errors.Is(err, os.ErrNotExist) {
			return candidate
		}
	}
	return filepath.Join(cleanDir, fmt.Sprintf("tinycut_snapshot_%s_%d.png", dateTag, now.Unix()))
}

// BuildSnapshotArgs constructs FFmpeg arguments for full-resolution frame capture at timestamp
// using a two-stage seek (fast keyframe pre-seek + accurate post-input decode seek) with zero scaling.
func BuildSnapshotArgs(videoPath, outPath string, timestamp time.Duration) []string {
	args := []string{"-hide_banner", "-loglevel", "error", "-y"}
	switch {
	case timestamp <= 0:
		args = append(args, "-i", videoPath)
	case timestamp <= snapshotAccurateSeekLead:
		args = append(args, "-i", videoPath, "-ss", formatSecondsArg(timestamp))
	default:
		preSeek := timestamp - snapshotAccurateSeekLead
		args = append(args, "-ss", formatSecondsArg(preSeek), "-i", videoPath, "-ss", formatSecondsArg(snapshotAccurateSeekLead))
	}
	args = append(args, "-frames:v", "1")
	args = append(args, snapshotFormatArgs(outPath)...)
	args = append(args, outPath)
	return args
}

// BuildSnapshotEOFArgs builds a fallback FFmpeg command targeting the final video frame via -sseof.
func BuildSnapshotEOFArgs(videoPath, outPath string) []string {
	fmtArgs := snapshotFormatArgs(outPath)
	args := make([]string, 0, 11+len(fmtArgs))
	args = append(args,
		"-hide_banner", "-loglevel", "error", "-y",
		"-sseof", "-0.100000",
		"-i", videoPath,
		"-frames:v", "1",
	)
	args = append(args, fmtArgs...)
	args = append(args, outPath)
	return args
}

func snapshotFormatArgs(outPath string) []string {
	switch strings.ToLower(filepath.Ext(outPath)) {
	case ".jpg", ".jpeg":
		return []string{"-q:v", "2"}
	default:
		return []string{"-compression_level", "6"}
	}
}

// CaptureSnapshot extracts a single full-resolution frame from req.VideoPath into req.OutputPath
// atomically via a sibling temporary file.
func CaptureSnapshot(ctx context.Context, req SnapshotRequest) (SnapshotResult, error) {
	ffmpegPath := strings.TrimSpace(req.FFmpegPath)
	if ffmpegPath == "" {
		return SnapshotResult{}, errors.New("ffmpeg executable is not configured")
	}
	if strings.TrimSpace(req.VideoPath) == "" {
		return SnapshotResult{}, errors.New("snapshot video path is empty")
	}
	destPath := EnsureSnapshotExtension(req.OutputPath)
	if destPath == "" {
		return SnapshotResult{}, errors.New("snapshot output path is empty")
	}
	if absDest, err := filepath.Abs(destPath); err == nil {
		destPath = absDest
	}

	absVideo := req.VideoPath
	if abs, err := filepath.Abs(req.VideoPath); err == nil {
		absVideo = abs
	}

	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return SnapshotResult{}, fmt.Errorf("create snapshot directory: %w", err)
	}

	ext := filepath.Ext(destPath)
	tmpFile, err := os.CreateTemp(dir, "snap-*.tmp"+ext)
	if err != nil {
		return SnapshotResult{}, fmt.Errorf("create temp snapshot: %w", err)
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()

	success := false
	defer func() {
		if !success {
			removeFileWithRetry(tmpPath)
		}
	}()

	ts := max(req.Timestamp, 0)
	if req.Duration > 0 && ts >= req.Duration {
		ts = max(req.Duration-50*time.Millisecond, 0)
	}

	args := BuildSnapshotArgs(absVideo, tmpPath, ts)
	runErr := runSnapshotCommand(ctx, ffmpegPath, args)
	info, statErr := os.Stat(tmpPath)
	nearEOF := req.Duration > 0 && ts >= max(req.Duration-250*time.Millisecond, 0)
	if (runErr != nil || statErr != nil || info.Size() == 0) && nearEOF && ctx.Err() == nil {
		eofArgs := BuildSnapshotEOFArgs(absVideo, tmpPath)
		if eofErr := runSnapshotCommand(ctx, ffmpegPath, eofArgs); eofErr == nil {
			runErr = nil
			info, statErr = os.Stat(tmpPath)
		}
	}
	if runErr != nil {
		return SnapshotResult{}, runErr
	}
	if statErr != nil || info.Size() == 0 {
		return SnapshotResult{}, errors.New("ffmpeg produced an empty snapshot image")
	}

	cfg, decodeErr := decodeImageConfig(tmpPath)
	if decodeErr != nil {
		return SnapshotResult{}, fmt.Errorf("verify snapshot image: %w", decodeErr)
	}

	_ = os.Remove(destPath)
	if err := os.Rename(tmpPath, destPath); err != nil {
		return SnapshotResult{}, fmt.Errorf("install snapshot %q: %w", destPath, err)
	}
	success = true

	return SnapshotResult{
		OutputPath: destPath,
		FileSize:   info.Size(),
		Width:      cfg.Width,
		Height:     cfg.Height,
	}, nil
}

func runSnapshotCommand(ctx context.Context, ffmpegPath string, args []string) error {
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(runCtx, ffmpegPath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ffmpeg snapshot failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func decodeImageConfig(path string) (image.Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return image.Config{}, err
	}
	defer func() {
		_ = f.Close()
	}()
	cfg, _, err := image.DecodeConfig(f)
	return cfg, err
}
