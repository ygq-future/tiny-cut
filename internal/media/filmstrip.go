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
	"time"
)

const (
	// FilmstripFrameWidth is the default pixel width of each sampled filmstrip tile.
	FilmstripFrameWidth = 320
	// FilmstripFrameHeight is the default pixel height of each sampled filmstrip tile.
	FilmstripFrameHeight = 180
)

// Filmstrip describes a cached horizontal sprite-sheet JPEG extracted for a video clip.
type Filmstrip struct {
	Path        string
	FrameCount  int
	FrameWidth  int
	FrameHeight int
}

// FilmstripFrameCount selects a lightweight number of sampled frames based on clip duration.
func FilmstripFrameCount(duration time.Duration) int {
	switch {
	case duration <= 0:
		return 0
	case duration <= 2*time.Second:
		return 2
	case duration <= 10*time.Second:
		return 4
	case duration <= 60*time.Second:
		return 8
	case duration <= 5*time.Minute:
		return 12
	default:
		return 16
	}
}

// FilmstripSampleTimestamps returns centered bucket timestamps across duration for count frames.
func FilmstripSampleTimestamps(duration time.Duration, count int) []time.Duration {
	if duration <= 0 || count <= 0 {
		return nil
	}
	stamps := make([]time.Duration, count)
	step := float64(duration) / float64(count)
	for i := range count {
		stamps[i] = time.Duration((float64(i) + 0.5) * step)
	}
	return stamps
}

// FilmstripCachePath computes a deterministic sprite-sheet JPEG path under <cacheDir>/filmstrips/.
func FilmstripCachePath(cacheDir, videoPath string, modTimeUnix, fileSize int64, frameCount, frameW, frameH int) string {
	h := sha256.Sum256(fmt.Appendf(nil, "%s|%d|%d|%d|%dx%d", NormalizePathKey(videoPath), modTimeUnix, fileSize, frameCount, frameW, frameH))
	return filepath.Join(cacheDir, "filmstrips", hex.EncodeToString(h[:8])+".jpg")
}

// BuildFilmstripArgs builds fast input-seeking (-ss before -i) FFmpeg arguments
// that horizontally stack sampled frames into a single sprite-sheet JPEG.
func BuildFilmstripArgs(videoPath, outPath string, duration time.Duration, count, frameW, frameH int) []string {
	if frameW <= 0 {
		frameW = FilmstripFrameWidth
	}
	if frameH <= 0 {
		frameH = FilmstripFrameHeight
	}
	if count <= 0 {
		count = 1
	}
	stamps := FilmstripSampleTimestamps(duration, count)
	if len(stamps) == 0 {
		stamps = []time.Duration{0}
	}
	args := make([]string, 0, 14+len(stamps)*6)
	args = append(args, "-hide_banner", "-loglevel", "error", "-y")
	for _, ts := range stamps {
		args = append(args, "-ss", fmt.Sprintf("%.3f", ts.Seconds()), "-threads", "1", "-i", videoPath)
	}
	scaleCrop := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=increase:flags=lanczos,crop=%d:%d", frameW, frameH, frameW, frameH)
	if len(stamps) == 1 {
		return append(args, "-frames:v", "1", "-vf", scaleCrop, "-q:v", "3", outPath)
	}
	var filter strings.Builder
	for i := range stamps {
		fmt.Fprintf(&filter, "[%d:v]%s[v%d];", i, scaleCrop, i)
	}
	for i := range stamps {
		fmt.Fprintf(&filter, "[v%d]", i)
	}
	fmt.Fprintf(&filter, "hstack=inputs=%d[out]", len(stamps))
	return append(args,
		"-filter_complex_threads", "2", "-filter_complex", filter.String(),
		"-map", "[out]", "-frames:v", "1", "-threads", "1", "-q:v", "3", outPath,
	)
}

// ExtractFilmstrip generates (or reuses) a cached filmstrip sprite-sheet JPEG at destPath.
func ExtractFilmstrip(ctx context.Context, ffmpegPath, videoPath, destPath string, duration time.Duration, frameCount, frameW, frameH int) (string, error) {
	if strings.TrimSpace(ffmpegPath) == "" || strings.TrimSpace(destPath) == "" || frameCount <= 0 {
		return "", errors.New("invalid filmstrip extraction parameters")
	}
	if frameW <= 0 {
		frameW = FilmstripFrameWidth
	}
	if frameH <= 0 {
		frameH = FilmstripFrameHeight
	}
	if info, err := os.Stat(destPath); err == nil && !info.IsDir() && info.Size() > 0 {
		return destPath, nil
	}
	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create filmstrip directory: %w", err)
	}
	absVideo := videoPath
	if abs, err := filepath.Abs(videoPath); err == nil {
		absVideo = abs
	}
	tmpFile, err := os.CreateTemp(dir, "strip-*.tmp.jpg")
	if err != nil {
		return "", fmt.Errorf("create temp filmstrip: %w", err)
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	success := false
	defer func() {
		if !success {
			_ = os.Remove(tmpPath)
		}
	}()
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, ffmpegPath, BuildFilmstripArgs(absVideo, tmpPath, duration, frameCount, frameW, frameH)...)
	configureBackgroundCmd(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("ffmpeg filmstrip failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	if info, err := os.Stat(tmpPath); err != nil || info.Size() == 0 {
		return "", errors.New("ffmpeg produced an empty filmstrip")
	}
	_ = os.Remove(destPath)
	if err := os.Rename(tmpPath, destPath); err != nil {
		return "", fmt.Errorf("install filmstrip %q: %w", destPath, err)
	}
	success = true
	return destPath, nil
}

// FilmstripExtractFunc extracts a filmstrip JPEG and returns its written path.
type FilmstripExtractFunc func(ctx context.Context, ffmpegPath, videoPath, destPath string, duration time.Duration, frameCount, frameW, frameH int) (string, error)

// FilmstripManagerOptions configures a bounded background FilmstripManager.
type FilmstripManagerOptions struct {
	CacheDir    string
	Workers     int
	GetBinaries func() Binaries
	ExtractFunc FilmstripExtractFunc
	OnReady     func(videoPath string, strip Filmstrip)
}

// FilmstripStatus describes the background extraction readiness for a requested filmstrip.
type FilmstripStatus uint8

const (
	FilmstripPending FilmstripStatus = iota
	FilmstripReady
	FilmstripFailed
)

type filmstripSpec struct {
	duration                   time.Duration
	frameCount, frameW, frameH int
}

// FilmstripManager asynchronously extracts and caches clip filmstrip sprite-sheets off the UI thread.
type FilmstripManager struct {
	pool *asyncMediaPool[Filmstrip, filmstripSpec]
}

// NewFilmstripManager creates and starts a bounded background filmstrip extraction pool.
func NewFilmstripManager(opts FilmstripManagerOptions) *FilmstripManager {
	extractFn := opts.ExtractFunc
	if extractFn == nil {
		extractFn = ExtractFilmstrip
	}
	return &FilmstripManager{
		pool: newAsyncMediaPool(
			opts.CacheDir, opts.Workers, opts.GetBinaries, opts.OnReady,
			func(ctx context.Context, ffmpegPath, videoPath string, info os.FileInfo, spec filmstripSpec) (Filmstrip, bool) {
				destPath := FilmstripCachePath(opts.CacheDir, videoPath, info.ModTime().Unix(), info.Size(), spec.frameCount, spec.frameW, spec.frameH)
				outPath, err := extractFn(ctx, ffmpegPath, videoPath, destPath, spec.duration, spec.frameCount, spec.frameW, spec.frameH)
				if err != nil || strings.TrimSpace(outPath) == "" {
					return Filmstrip{}, false
				}
				return Filmstrip{Path: outPath, FrameCount: spec.frameCount, FrameWidth: spec.frameW, FrameHeight: spec.frameH}, true
			},
			func(s Filmstrip) string { return s.Path },
		),
	}
}

// RequestStatus returns the current filmstrip status, enqueuing background extraction once when needed.
func (m *FilmstripManager) RequestStatus(videoPath string, duration time.Duration) (Filmstrip, FilmstripStatus) {
	count := FilmstripFrameCount(duration)
	if count <= 0 {
		return Filmstrip{}, FilmstripFailed
	}
	spec := filmstripSpec{duration: duration, frameCount: count, frameW: FilmstripFrameWidth, frameH: FilmstripFrameHeight}
	strip, st := m.pool.request(videoPath, spec, true)
	switch st {
	case cacheEntryReady:
		return strip, FilmstripReady
	case cacheEntryFailed:
		return Filmstrip{}, FilmstripFailed
	default:
		return Filmstrip{}, FilmstripPending
	}
}

// Request returns a ready Filmstrip immediately if cached; otherwise enqueues background extraction once.
func (m *FilmstripManager) Request(videoPath string, duration time.Duration) (Filmstrip, bool) {
	strip, st := m.RequestStatus(videoPath, duration)
	return strip, st == FilmstripReady
}

// ActiveCachePaths returns all generated filmstrip cache file paths currently known in memory.
func (m *FilmstripManager) ActiveCachePaths() []string { return m.pool.activeCachePaths() }

// InvalidatePath drops the cached entry for videoPath, returning the previously cached disk path.
func (m *FilmstripManager) InvalidatePath(videoPath string) string {
	return m.pool.invalidatePath(videoPath)
}

// Reset clears all cached and pending in-memory filmstrip entries.
func (m *FilmstripManager) Reset() { m.pool.reset() }

// Close cancels background extraction workers and waits for clean shutdown.
func (m *FilmstripManager) Close() { m.pool.close() }
