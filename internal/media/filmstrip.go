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
	"sync"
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
func FilmstripCachePath(
	cacheDir, videoPath string,
	modTimeUnix, fileSize int64,
	frameCount, frameW, frameH int,
) string {
	h := sha256.Sum256(fmt.Appendf(
		nil,
		"%s|%d|%d|%d|%dx%d",
		NormalizePathKey(videoPath),
		modTimeUnix,
		fileSize,
		frameCount,
		frameW,
		frameH,
	))
	return filepath.Join(cacheDir, "filmstrips", hex.EncodeToString(h[:8])+".jpg")
}

// BuildFilmstripArgs builds fast input-seeking (-ss before -i) FFmpeg arguments
// that horizontally stack sampled frames into a single sprite-sheet JPEG.
func BuildFilmstripArgs(
	videoPath, outPath string,
	duration time.Duration,
	count, frameW, frameH int,
) []string {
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
		args = append(args, "-frames:v", "1", "-vf", scaleCrop, "-q:v", "3", outPath)
		return args
	}

	var filter strings.Builder
	for i := range stamps {
		fmt.Fprintf(&filter, "[%d:v]%s[v%d];", i, scaleCrop, i)
	}
	for i := range stamps {
		fmt.Fprintf(&filter, "[v%d]", i)
	}
	fmt.Fprintf(&filter, "hstack=inputs=%d[out]", len(stamps))

	args = append(args,
		"-filter_complex_threads", "2",
		"-filter_complex", filter.String(),
		"-map", "[out]",
		"-frames:v", "1",
		"-threads", "1",
		"-q:v", "3",
		outPath,
	)
	return args
}

// ExtractFilmstrip generates (or reuses) a cached filmstrip sprite-sheet JPEG at destPath.
func ExtractFilmstrip(
	ctx context.Context,
	ffmpegPath, videoPath, destPath string,
	duration time.Duration,
	frameCount, frameW, frameH int,
) (string, error) {
	if strings.TrimSpace(ffmpegPath) == "" {
		return "", errors.New("ffmpeg executable is not configured")
	}
	if strings.TrimSpace(destPath) == "" {
		return "", errors.New("filmstrip destination path is empty")
	}
	if frameCount <= 0 {
		return "", errors.New("filmstrip frame count must be positive")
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

	args := BuildFilmstripArgs(absVideo, tmpPath, duration, frameCount, frameW, frameH)
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(runCtx, ffmpegPath, args...)
	configureBackgroundCmd(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("ffmpeg filmstrip failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}

	info, err := os.Stat(tmpPath)
	if err != nil || info.Size() == 0 {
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
type FilmstripExtractFunc func(
	ctx context.Context,
	ffmpegPath, videoPath, destPath string,
	duration time.Duration,
	frameCount, frameW, frameH int,
) (string, error)

// FilmstripManagerOptions configures a bounded background FilmstripManager.
type FilmstripManagerOptions struct {
	CacheDir    string
	Workers     int
	GetBinaries func() Binaries
	ExtractFunc FilmstripExtractFunc
	OnReady     func(videoPath string, strip Filmstrip)
}

type filmstripEntryState uint8

const (
	stripPending filmstripEntryState = iota
	stripReady
	stripFailed
)

// FilmstripStatus describes the background extraction readiness for a requested filmstrip.
type FilmstripStatus uint8

const (
	FilmstripPending FilmstripStatus = iota
	FilmstripReady
	FilmstripFailed
)

type filmstripEntry struct {
	state filmstripEntryState
	strip Filmstrip
	epoch uint64
}

type filmstripJob struct {
	key        string
	videoPath  string
	duration   time.Duration
	frameCount int
	frameW     int
	frameH     int
	epoch      uint64
}

// FilmstripManager asynchronously extracts and caches clip filmstrip sprite-sheets
// off the UI rendering thread.
type FilmstripManager struct {
	opts FilmstripManagerOptions

	rootCtx    context.Context
	rootCancel context.CancelFunc

	mu      sync.Mutex
	cond    *sync.Cond
	closed  bool
	epoch   uint64
	entries map[string]filmstripEntry
	queue   []filmstripJob
	wg      sync.WaitGroup
}

// NewFilmstripManager creates and starts a bounded background filmstrip extraction pool.
func NewFilmstripManager(opts FilmstripManagerOptions) *FilmstripManager {
	if opts.Workers <= 0 {
		opts.Workers = 2
	}
	if opts.ExtractFunc == nil {
		opts.ExtractFunc = ExtractFilmstrip
	}
	rootCtx, rootCancel := context.WithCancel(context.Background())
	m := &FilmstripManager{
		opts:       opts,
		rootCtx:    rootCtx,
		rootCancel: rootCancel,
		entries:    make(map[string]filmstripEntry),
	}
	m.cond = sync.NewCond(&m.mu)

	for range opts.Workers {
		m.wg.Add(1)
		go m.workerLoop()
	}
	return m
}

// RequestStatus returns the current filmstrip status (ready, pending extraction, or failed/unavailable),
// enqueuing background extraction once when needed without blocking the UI thread.
func (m *FilmstripManager) RequestStatus(videoPath string, duration time.Duration) (Filmstrip, FilmstripStatus) {
	if strings.TrimSpace(videoPath) == "" || duration <= 0 || m.opts.CacheDir == "" {
		return Filmstrip{}, FilmstripFailed
	}
	count := FilmstripFrameCount(duration)
	if count <= 0 {
		return Filmstrip{}, FilmstripFailed
	}
	key := NormalizePathKey(videoPath)

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return Filmstrip{}, FilmstripFailed
	}
	if entry, exists := m.entries[key]; exists {
		m.mu.Unlock()
		switch entry.state {
		case stripReady:
			return entry.strip, FilmstripReady
		case stripFailed:
			return Filmstrip{}, FilmstripFailed
		default:
			return Filmstrip{}, FilmstripPending
		}
	}

	if m.opts.GetBinaries != nil && strings.TrimSpace(m.opts.GetBinaries().FFmpeg) == "" {
		m.mu.Unlock()
		return Filmstrip{}, FilmstripFailed
	}

	epoch := m.epoch
	m.entries[key] = filmstripEntry{state: stripPending, epoch: epoch}
	m.queue = append(m.queue, filmstripJob{
		key:        key,
		videoPath:  videoPath,
		duration:   duration,
		frameCount: count,
		frameW:     FilmstripFrameWidth,
		frameH:     FilmstripFrameHeight,
		epoch:      epoch,
	})
	m.cond.Signal()
	m.mu.Unlock()
	return Filmstrip{}, FilmstripPending
}

// Request returns a ready Filmstrip immediately if cached in memory; otherwise it enqueues
// background extraction once and returns false without blocking.
func (m *FilmstripManager) Request(videoPath string, duration time.Duration) (Filmstrip, bool) {
	strip, status := m.RequestStatus(videoPath, duration)
	return strip, status == FilmstripReady
}

// ActiveCachePaths returns all generated filmstrip cache file paths currently known in memory.
func (m *FilmstripManager) ActiveCachePaths() []string {
	m.mu.Lock()
	defer m.mu.Unlock()

	paths := make([]string, 0, len(m.entries))
	for _, entry := range m.entries {
		if entry.state == stripReady && entry.strip.Path != "" {
			paths = append(paths, entry.strip.Path)
		}
	}
	return paths
}

// InvalidatePath drops the cached entry for videoPath so future Requests re-extract from disk/source,
// returning the previously cached disk path if one existed.
func (m *FilmstripManager) InvalidatePath(videoPath string) string {
	if strings.TrimSpace(videoPath) == "" {
		return ""
	}
	key := NormalizePathKey(videoPath)
	m.mu.Lock()
	var prev string
	if entry, ok := m.entries[key]; ok {
		prev = entry.strip.Path
	}
	delete(m.entries, key)
	m.mu.Unlock()
	return prev
}

// Reset clears all cached and pending in-memory filmstrip entries.
func (m *FilmstripManager) Reset() {
	m.mu.Lock()
	m.epoch++
	clear(m.entries)
	m.queue = nil
	m.mu.Unlock()
}

// Close cancels background extraction workers and waits for clean shutdown.
func (m *FilmstripManager) Close() {
	m.rootCancel()

	m.mu.Lock()
	m.closed = true
	m.queue = nil
	m.cond.Broadcast()
	m.mu.Unlock()

	m.wg.Wait()
}

func (m *FilmstripManager) workerLoop() {
	defer m.wg.Done()

	for {
		m.mu.Lock()
		for !m.closed && len(m.queue) == 0 {
			m.cond.Wait()
		}
		if m.closed {
			m.mu.Unlock()
			return
		}
		job := m.queue[0]
		m.queue = m.queue[1:]
		m.mu.Unlock()

		m.processJob(job)
	}
}

func (m *FilmstripManager) processJob(job filmstripJob) {
	if m.rootCtx.Err() != nil {
		return
	}

	var bins Binaries
	if m.opts.GetBinaries != nil {
		bins = m.opts.GetBinaries()
	}
	if strings.TrimSpace(bins.FFmpeg) == "" {
		// Leave retryable until FFmpeg binaries are resolved/installed.
		m.clearPending(job)
		return
	}

	info, err := os.Stat(job.videoPath)
	if err != nil || info.IsDir() {
		m.markFailed(job)
		return
	}

	destPath := FilmstripCachePath(
		m.opts.CacheDir,
		job.videoPath,
		info.ModTime().Unix(),
		info.Size(),
		job.frameCount,
		job.frameW,
		job.frameH,
	)

	outPath, extractErr := m.opts.ExtractFunc(
		m.rootCtx,
		bins.FFmpeg,
		job.videoPath,
		destPath,
		job.duration,
		job.frameCount,
		job.frameW,
		job.frameH,
	)
	if m.rootCtx.Err() != nil {
		return
	}
	if extractErr != nil || strings.TrimSpace(outPath) == "" {
		m.markFailed(job)
		return
	}

	strip := Filmstrip{
		Path:        outPath,
		FrameCount:  job.frameCount,
		FrameWidth:  job.frameW,
		FrameHeight: job.frameH,
	}

	m.mu.Lock()
	if m.closed || m.epoch != job.epoch {
		m.mu.Unlock()
		return
	}
	if cur, ok := m.entries[job.key]; !ok || cur.epoch != job.epoch {
		m.mu.Unlock()
		return
	}
	m.entries[job.key] = filmstripEntry{
		state: stripReady,
		strip: strip,
		epoch: job.epoch,
	}
	onReady := m.opts.OnReady
	m.mu.Unlock()

	if onReady != nil {
		onReady(job.videoPath, strip)
	}
}

func (m *FilmstripManager) clearPending(job filmstripJob) {
	m.mu.Lock()
	if !m.closed && m.epoch == job.epoch {
		if cur, ok := m.entries[job.key]; ok && cur.epoch == job.epoch && cur.state == stripPending {
			delete(m.entries, job.key)
		}
	}
	m.mu.Unlock()
}

func (m *FilmstripManager) markFailed(job filmstripJob) {
	m.mu.Lock()
	if !m.closed && m.epoch == job.epoch {
		if cur, ok := m.entries[job.key]; ok && cur.epoch == job.epoch {
			m.entries[job.key] = filmstripEntry{state: stripFailed, epoch: job.epoch}
		}
	}
	m.mu.Unlock()
}
