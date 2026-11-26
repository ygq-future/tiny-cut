package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// ThumbnailCachePath computes a deterministic JPEG thumbnail path under <cacheDir>/thumbs/
// keyed by normalized path, modification time, and file size.
func ThumbnailCachePath(cacheDir, filePath string, modTimeUnix, fileSize int64) string {
	h := sha256.Sum256(fmt.Appendf(nil, "%s|%d|%d", NormalizePathKey(filePath), modTimeUnix, fileSize))
	return filepath.Join(cacheDir, "thumbs", hex.EncodeToString(h[:8])+".jpg")
}

// ExtractThumbnail extracts a scaled first-frame JPEG thumbnail from videoPath into destPath
// via atomic temporary file replacement.
func ExtractThumbnail(
	ctx context.Context,
	ffmpegPath, videoPath, destPath string,
	duration time.Duration,
) (string, error) {
	if strings.TrimSpace(ffmpegPath) == "" {
		return "", errors.New("ffmpeg executable is not configured")
	}
	if strings.TrimSpace(destPath) == "" {
		return "", errors.New("thumbnail destination path is empty")
	}

	if info, err := os.Stat(destPath); err == nil && !info.IsDir() && info.Size() > 0 {
		return destPath, nil
	}

	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create thumbnail directory: %w", err)
	}

	absVideo := videoPath
	if p, err := filepath.Abs(videoPath); err == nil {
		absVideo = p
	}

	var seekOffset time.Duration
	if duration > 200*time.Millisecond {
		seekOffset = min(duration/10, time.Second)
	}

	if seekOffset > 0 {
		if err := runThumbnailCommand(ctx, ffmpegPath, absVideo, destPath, seekOffset); err == nil {
			return destPath, nil
		}
	}
	if err := runThumbnailCommand(ctx, ffmpegPath, absVideo, destPath, 0); err != nil {
		return "", err
	}
	return destPath, nil
}

func runThumbnailCommand(
	ctx context.Context,
	ffmpegPath, absVideoPath, destPath string,
	seekOffset time.Duration,
) error {
	dir := filepath.Dir(destPath)
	tmpFile, err := os.CreateTemp(dir, "thumb-*.tmp.jpg")
	if err != nil {
		return fmt.Errorf("create temp thumbnail: %w", err)
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()

	success := false
	defer func() {
		if !success {
			_ = os.Remove(tmpPath)
		}
	}()

	args := []string{"-hide_banner", "-loglevel", "error", "-y"}
	if seekOffset > 0 {
		args = append(args, "-ss", fmt.Sprintf("%.3f", seekOffset.Seconds()))
	}
	args = append(args,
		"-i", absVideoPath,
		"-frames:v", "1",
		"-vf", "scale=240:-2:force_original_aspect_ratio=decrease",
		"-q:v", "5",
		tmpPath,
	)

	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	cmd := exec.CommandContext(runCtx, ffmpegPath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ffmpeg thumbnail failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}

	info, err := os.Stat(tmpPath)
	if err != nil || info.Size() == 0 {
		return errors.New("ffmpeg produced an empty thumbnail")
	}

	_ = os.Remove(destPath)
	if err := os.Rename(tmpPath, destPath); err != nil {
		return fmt.Errorf("install thumbnail %q: %w", destPath, err)
	}
	success = true
	return nil
}
