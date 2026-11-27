package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// WaveformSampleRate is the mono PCM sample rate used for peak extraction.
	WaveformSampleRate = 8000
	// WaveformTargetBucketsPerSec controls horizontal peak density before clamping.
	WaveformTargetBucketsPerSec = 40
	// WaveformMinBuckets is the minimum number of peak buckets extracted for any non-zero clip.
	WaveformMinBuckets = 64
	// WaveformMaxBuckets caps memory and disk cache size for very long videos.
	WaveformMaxBuckets = 8192

	waveformSilenceFloor = 100
	waveformCacheMagic   = "TCWF"
	waveformCacheVersion = 1
	waveformHeaderSize   = 12
)

// Waveform describes a cached mono audio peak envelope extracted for a video file.
type Waveform struct {
	Path     string
	Peaks    []uint8
	HasAudio bool
}

// WaveformBucketCount selects the number of peak buckets based on clip duration.
func WaveformBucketCount(duration time.Duration) int {
	if duration <= 0 {
		return 0
	}
	n := int(math.Round(duration.Seconds() * WaveformTargetBucketsPerSec))
	if n < WaveformMinBuckets {
		return WaveformMinBuckets
	}
	if n > WaveformMaxBuckets {
		return WaveformMaxBuckets
	}
	return n
}

// WaveformCachePath computes a deterministic binary waveform cache path under <cacheDir>/waveforms/.
func WaveformCachePath(
	cacheDir, videoPath string,
	modTimeUnix, fileSize int64,
	bucketCount int,
) string {
	h := sha256.Sum256(fmt.Appendf(
		nil,
		"%s|%d|%d|%d",
		NormalizePathKey(videoPath),
		modTimeUnix,
		fileSize,
		bucketCount,
	))
	return filepath.Join(cacheDir, "waveforms", hex.EncodeToString(h[:8])+".wf")
}

// BuildWaveformArgs builds FFmpeg arguments that decode only the primary audio stream
// into mono 8kHz signed 16-bit little-endian PCM written to stdout.
func BuildWaveformArgs(videoPath string) []string {
	return []string{
		"-hide_banner",
		"-loglevel", "error",
		"-vn", "-sn", "-dn",
		"-i", videoPath,
		"-ac", "1",
		"-ar", fmt.Sprintf("%d", WaveformSampleRate),
		"-f", "s16le",
		"pipe:1",
	}
}

// ParseWaveformPCM aggregates raw s16le mono PCM samples from r into bucketCount perceptual peak bytes.
// It returns the peak slice, whether any PCM samples were read, and any I/O error.
func ParseWaveformPCM(r io.Reader, duration time.Duration, bucketCount int) ([]uint8, bool, error) {
	if bucketCount <= 0 {
		return nil, false, errors.New("waveform bucket count must be positive")
	}
	if duration <= 0 {
		return nil, false, errors.New("waveform duration must be positive")
	}

	samplesPerBucket := (duration.Seconds() * WaveformSampleRate) / float64(bucketCount)
	if samplesPerBucket < 1 {
		samplesPerBucket = 1
	}

	maxAbs := make([]int32, bucketCount)
	buf := make([]byte, 16*1024)
	var carry byte
	hasCarry := false
	var sampleIdx int64
	readAny := false

	for {
		n, err := r.Read(buf)
		if n > 0 {
			i := 0
			if hasCarry {
				raw := int16(uint16(carry) | uint16(buf[0])<<8)
				recordWaveformSample(maxAbs, sampleIdx, samplesPerBucket, raw)
				sampleIdx++
				readAny = true
				hasCarry = false
				i = 1
			}
			for i+1 < n {
				raw := int16(uint16(buf[i]) | uint16(buf[i+1])<<8)
				recordWaveformSample(maxAbs, sampleIdx, samplesPerBucket, raw)
				sampleIdx++
				readAny = true
				i += 2
			}
			if i < n {
				carry = buf[i]
				hasCarry = true
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, readAny, err
		}
	}

	peaks := make([]uint8, bucketCount)
	for i, mag := range maxAbs {
		if mag < waveformSilenceFloor {
			peaks[i] = 0
			continue
		}
		linear := min(float64(mag)/32768.0, 1.0)
		shaped := math.Pow(linear, 0.65)
		peaks[i] = uint8(math.Round(shaped * 255))
	}
	return peaks, readAny, nil
}

func recordWaveformSample(maxAbs []int32, sampleIdx int64, samplesPerBucket float64, sample int16) {
	mag := int32(sample)
	if mag < 0 {
		mag = -mag
	}
	bucket := int(float64(sampleIdx) / samplesPerBucket)
	if bucket < 0 {
		bucket = 0
	} else if bucket >= len(maxAbs) {
		bucket = len(maxAbs) - 1
	}
	if mag > maxAbs[bucket] {
		maxAbs[bucket] = mag
	}
}

// SaveWaveformCache atomically writes wf to destPath in compact binary format.
func SaveWaveformCache(destPath string, wf Waveform) error {
	if strings.TrimSpace(destPath) == "" {
		return errors.New("waveform cache path is empty")
	}
	if len(wf.Peaks) == 0 {
		return errors.New("waveform peaks must not be empty")
	}

	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create waveform directory: %w", err)
	}

	tmpFile, err := os.CreateTemp(dir, "wave-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp waveform: %w", err)
	}
	tmpPath := tmpFile.Name()
	success := false
	defer func() {
		_ = tmpFile.Close()
		if !success {
			_ = os.Remove(tmpPath)
		}
	}()

	buf := make([]byte, waveformHeaderSize+len(wf.Peaks))
	copy(buf[0:4], waveformCacheMagic)
	buf[4] = waveformCacheVersion
	if wf.HasAudio {
		buf[5] = 1
	}
	binary.BigEndian.PutUint32(buf[8:12], uint32(len(wf.Peaks)))
	copy(buf[waveformHeaderSize:], wf.Peaks)

	if _, err := tmpFile.Write(buf); err != nil {
		return fmt.Errorf("write temp waveform: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp waveform: %w", err)
	}

	_ = os.Remove(destPath)
	if err := os.Rename(tmpPath, destPath); err != nil {
		return fmt.Errorf("install waveform %q: %w", destPath, err)
	}
	success = true
	return nil
}

// LoadWaveformCache reads and validates a cached waveform binary file from path.
func LoadWaveformCache(path string) (Waveform, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Waveform{}, err
	}
	if len(data) < waveformHeaderSize {
		return Waveform{}, errors.New("waveform cache truncated")
	}
	if string(data[0:4]) != waveformCacheMagic {
		return Waveform{}, errors.New("invalid waveform cache magic")
	}
	if data[4] != waveformCacheVersion {
		return Waveform{}, fmt.Errorf("unsupported waveform cache version %d", data[4])
	}
	count := int(binary.BigEndian.Uint32(data[8:12]))
	if count <= 0 || len(data) != waveformHeaderSize+count {
		return Waveform{}, errors.New("waveform cache size mismatch")
	}
	peaks := make([]uint8, count)
	copy(peaks, data[waveformHeaderSize:])
	return Waveform{
		Path:     path,
		Peaks:    peaks,
		HasAudio: data[5]&1 != 0,
	}, nil
}

// ExtractWaveform generates (or reuses) a cached waveform peak file at destPath.
func ExtractWaveform(
	ctx context.Context,
	ffmpegPath, videoPath, destPath string,
	duration time.Duration,
	bucketCount int,
) (Waveform, error) {
	if strings.TrimSpace(ffmpegPath) == "" {
		return Waveform{}, errors.New("ffmpeg executable is not configured")
	}
	if strings.TrimSpace(destPath) == "" {
		return Waveform{}, errors.New("waveform destination path is empty")
	}
	if duration <= 0 {
		return Waveform{}, errors.New("waveform duration must be positive")
	}
	if bucketCount <= 0 {
		return Waveform{}, errors.New("waveform bucket count must be positive")
	}

	if cached, err := LoadWaveformCache(destPath); err == nil && len(cached.Peaks) == bucketCount {
		return cached, nil
	}

	absVideo := videoPath
	if abs, err := filepath.Abs(videoPath); err == nil {
		absVideo = abs
	}

	args := BuildWaveformArgs(absVideo)
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(runCtx, ffmpegPath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Waveform{}, fmt.Errorf("open waveform pipe: %w", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return Waveform{}, fmt.Errorf("start ffmpeg waveform: %w", err)
	}

	peaks, anySample, parseErr := ParseWaveformPCM(stdout, duration, bucketCount)
	waitErr := cmd.Wait()

	if runCtx.Err() != nil {
		return Waveform{}, runCtx.Err()
	}
	if waitErr != nil {
		errLower := strings.ToLower(stderr.String())
		if isNoAudioStreamError(errLower) {
			silent := Waveform{
				Path:     destPath,
				Peaks:    make([]uint8, bucketCount),
				HasAudio: false,
			}
			if saveErr := SaveWaveformCache(destPath, silent); saveErr != nil {
				return Waveform{}, saveErr
			}
			return silent, nil
		}
		return Waveform{}, fmt.Errorf("ffmpeg waveform failed: %w (%s)", waitErr, strings.TrimSpace(stderr.String()))
	}
	if parseErr != nil {
		return Waveform{}, fmt.Errorf("parse waveform pcm: %w", parseErr)
	}

	wf := Waveform{
		Path:     destPath,
		Peaks:    peaks,
		HasAudio: anySample,
	}
	if err := SaveWaveformCache(destPath, wf); err != nil {
		return Waveform{}, err
	}
	return wf, nil
}

func isNoAudioStreamError(stderrLower string) bool {
	return strings.Contains(stderrLower, "does not contain any stream") ||
		strings.Contains(stderrLower, "matches no streams")
}

// WaveformExtractFunc extracts audio waveform peaks and returns the cached Waveform.
type WaveformExtractFunc func(
	ctx context.Context,
	ffmpegPath, videoPath, destPath string,
	duration time.Duration,
	bucketCount int,
) (Waveform, error)

// WaveformManagerOptions configures a bounded background WaveformManager.
type WaveformManagerOptions struct {
	CacheDir    string
	Workers     int
	GetBinaries func() Binaries
	ExtractFunc WaveformExtractFunc
	OnReady     func(videoPath string, wf Waveform)
}

type waveformEntryState uint8

const (
	wavePending waveformEntryState = iota
	waveReady
	waveFailed
)

type waveformEntry struct {
	state waveformEntryState
	wf    Waveform
	epoch uint64
}

type waveformJob struct {
	key         string
	videoPath   string
	duration    time.Duration
	bucketCount int
	epoch       uint64
}

// WaveformManager asynchronously extracts and caches clip audio waveforms off the UI rendering thread.
type WaveformManager struct {
	opts WaveformManagerOptions

	rootCtx    context.Context
	rootCancel context.CancelFunc

	mu      sync.Mutex
	cond    *sync.Cond
	closed  bool
	epoch   uint64
	entries map[string]waveformEntry
	queue   []waveformJob
	wg      sync.WaitGroup
}

// NewWaveformManager creates and starts a bounded background waveform extraction pool.
func NewWaveformManager(opts WaveformManagerOptions) *WaveformManager {
	if opts.Workers <= 0 {
		opts.Workers = 2
	}
	if opts.ExtractFunc == nil {
		opts.ExtractFunc = ExtractWaveform
	}
	rootCtx, rootCancel := context.WithCancel(context.Background())
	m := &WaveformManager{
		opts:       opts,
		rootCtx:    rootCtx,
		rootCancel: rootCancel,
		entries:    make(map[string]waveformEntry),
	}
	m.cond = sync.NewCond(&m.mu)

	for range opts.Workers {
		m.wg.Add(1)
		go m.workerLoop()
	}
	return m
}

// Request returns a ready Waveform immediately if cached in memory; otherwise it enqueues
// background extraction once and returns false without blocking.
func (m *WaveformManager) Request(videoPath string, duration time.Duration) (Waveform, bool) {
	if strings.TrimSpace(videoPath) == "" || duration <= 0 || m.opts.CacheDir == "" {
		return Waveform{}, false
	}
	buckets := WaveformBucketCount(duration)
	if buckets <= 0 {
		return Waveform{}, false
	}
	key := NormalizePathKey(videoPath)

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return Waveform{}, false
	}
	if entry, exists := m.entries[key]; exists {
		m.mu.Unlock()
		if entry.state == waveReady {
			return entry.wf, true
		}
		return Waveform{}, false
	}

	epoch := m.epoch
	m.entries[key] = waveformEntry{state: wavePending, epoch: epoch}
	m.queue = append(m.queue, waveformJob{
		key:         key,
		videoPath:   videoPath,
		duration:    duration,
		bucketCount: buckets,
		epoch:       epoch,
	})
	m.cond.Signal()
	m.mu.Unlock()
	return Waveform{}, false
}

// ActiveCachePaths returns all generated waveform cache file paths currently known in memory.
func (m *WaveformManager) ActiveCachePaths() []string {
	m.mu.Lock()
	defer m.mu.Unlock()

	paths := make([]string, 0, len(m.entries))
	for _, entry := range m.entries {
		if entry.state == waveReady && entry.wf.Path != "" {
			paths = append(paths, entry.wf.Path)
		}
	}
	return paths
}

// InvalidatePath drops the cached entry for videoPath so future Requests re-extract,
// returning the previously cached disk path if one existed.
func (m *WaveformManager) InvalidatePath(videoPath string) string {
	if strings.TrimSpace(videoPath) == "" {
		return ""
	}
	key := NormalizePathKey(videoPath)
	m.mu.Lock()
	var prev string
	if entry, ok := m.entries[key]; ok {
		prev = entry.wf.Path
	}
	delete(m.entries, key)
	m.mu.Unlock()
	return prev
}

// Reset clears all cached and pending in-memory waveform entries.
func (m *WaveformManager) Reset() {
	m.mu.Lock()
	m.epoch++
	clear(m.entries)
	m.queue = nil
	m.mu.Unlock()
}

// Close cancels background extraction workers and waits for clean shutdown.
func (m *WaveformManager) Close() {
	m.rootCancel()

	m.mu.Lock()
	m.closed = true
	m.queue = nil
	m.cond.Broadcast()
	m.mu.Unlock()

	m.wg.Wait()
}

func (m *WaveformManager) workerLoop() {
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

func (m *WaveformManager) processJob(job waveformJob) {
	if m.rootCtx.Err() != nil {
		return
	}

	var bins Binaries
	if m.opts.GetBinaries != nil {
		bins = m.opts.GetBinaries()
	}
	if strings.TrimSpace(bins.FFmpeg) == "" {
		m.clearPending(job)
		return
	}

	info, err := os.Stat(job.videoPath)
	if err != nil || info.IsDir() {
		m.markFailed(job)
		return
	}

	destPath := WaveformCachePath(
		m.opts.CacheDir,
		job.videoPath,
		info.ModTime().Unix(),
		info.Size(),
		job.bucketCount,
	)

	wf, extractErr := m.opts.ExtractFunc(
		m.rootCtx,
		bins.FFmpeg,
		job.videoPath,
		destPath,
		job.duration,
		job.bucketCount,
	)
	if m.rootCtx.Err() != nil {
		return
	}
	if extractErr != nil || len(wf.Peaks) == 0 {
		m.markFailed(job)
		return
	}
	if wf.Path == "" {
		wf.Path = destPath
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
	m.entries[job.key] = waveformEntry{
		state: waveReady,
		wf:    wf,
		epoch: job.epoch,
	}
	onReady := m.opts.OnReady
	m.mu.Unlock()

	if onReady != nil {
		onReady(job.videoPath, wf)
	}
}

func (m *WaveformManager) clearPending(job waveformJob) {
	m.mu.Lock()
	if !m.closed && m.epoch == job.epoch {
		if cur, ok := m.entries[job.key]; ok && cur.epoch == job.epoch && cur.state == wavePending {
			delete(m.entries, job.key)
		}
	}
	m.mu.Unlock()
}

func (m *WaveformManager) markFailed(job waveformJob) {
	m.mu.Lock()
	if !m.closed && m.epoch == job.epoch {
		if cur, ok := m.entries[job.key]; ok && cur.epoch == job.epoch {
			m.entries[job.key] = waveformEntry{state: waveFailed, epoch: job.epoch}
		}
	}
	m.mu.Unlock()
}
