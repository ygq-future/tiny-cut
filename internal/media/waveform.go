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
	"time"
	"unsafe"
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

var (
	waveformPCMChunkPool = sync.Pool{New: func() any { b := make([]byte, 64*1024); return &b }}
	waveformMaxAbsPool   = sync.Pool{New: func() any { s := make([]int32, WaveformMaxBuckets); return &s }}
	waveformShapeLUT     = func() [32769]uint8 {
		var lut [32769]uint8
		for mag := waveformSilenceFloor; mag <= 32768; mag++ {
			linear := min(float64(mag)/32768.0, 1.0)
			lut[mag] = uint8(math.Round(math.Pow(linear, 0.65) * 255))
		}
		return lut
	}()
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
	return min(max(int(math.Round(duration.Seconds()*WaveformTargetBucketsPerSec)), WaveformMinBuckets), WaveformMaxBuckets)
}

// WaveformCachePath computes a deterministic binary waveform cache path under <cacheDir>/waveforms/.
func WaveformCachePath(cacheDir, videoPath string, modTimeUnix, fileSize int64, bucketCount int) string {
	h := sha256.Sum256(fmt.Appendf(nil, "%s|%d|%d|%d", NormalizePathKey(videoPath), modTimeUnix, fileSize, bucketCount))
	return filepath.Join(cacheDir, "waveforms", hex.EncodeToString(h[:8])+".wf")
}

// BuildWaveformArgs builds FFmpeg arguments that decode only the primary audio stream into mono 8kHz s16le PCM.
func BuildWaveformArgs(videoPath string) []string {
	return []string{
		"-hide_banner", "-loglevel", "error", "-vn", "-sn", "-dn",
		"-threads", "1", "-i", videoPath,
		"-ac", "1", "-ar", fmt.Sprintf("%d", WaveformSampleRate), "-f", "s16le", "pipe:1",
	}
}

// ParseWaveformPCM aggregates raw s16le mono PCM samples from r into bucketCount perceptual peak bytes.
// Bucket boundaries are tracked with O(1) integer step ranges (zero per-sample float divisions).
func ParseWaveformPCM(r io.Reader, duration time.Duration, bucketCount int) ([]uint8, bool, error) {
	if bucketCount <= 0 {
		return nil, false, errors.New("waveform bucket count must be positive")
	}
	if duration <= 0 {
		return nil, false, errors.New("waveform duration must be positive")
	}
	samplesPerBucket := max((duration.Seconds()*WaveformSampleRate)/float64(bucketCount), 1.0)
	if br, ok := r.(*bytes.Reader); ok {
		return parseWaveformBytesReader(br, samplesPerBucket, bucketCount)
	}
	var maxAbs []int32
	if bucketCount <= WaveformMaxBuckets {
		maxPtr := waveformMaxAbsPool.Get().(*[]int32)
		defer waveformMaxAbsPool.Put(maxPtr)
		maxAbs = (*maxPtr)[:bucketCount]
		clear(maxAbs)
	} else {
		maxAbs = make([]int32, bucketCount)
	}

	bufPtr := waveformPCMChunkPool.Get().(*[]byte)
	buf := *bufPtr
	defer waveformPCMChunkPool.Put(bufPtr)

	var (
		carry     byte
		hasCarry  bool
		sampleIdx int64
		readAny   bool
		bucket    int
		nextEdge  = bucketSampleEdge(1, samplesPerBucket)
	)
	advanceBucket := func() {
		for bucket < bucketCount-1 && sampleIdx >= nextEdge {
			bucket++
			nextEdge = bucketSampleEdge(bucket+1, samplesPerBucket)
		}
		if bucket == bucketCount-1 {
			nextEdge = math.MaxInt64
		}
	}

	for {
		n, err := r.Read(buf)
		if n > 0 {
			i := 0
			if hasCarry {
				raw := int32(int16(uint16(carry) | uint16(buf[0])<<8))
				if raw < 0 {
					raw = -raw
				}
				if sampleIdx >= nextEdge {
					advanceBucket()
				}
				if raw > maxAbs[bucket] {
					maxAbs[bucket] = raw
				}
				sampleIdx++
				readAny = true
				hasCarry = false
				i = 1
			}
			availSamples := (n - i) / 2
			if availSamples > 0 {
				readAny = true
				basePtr := unsafe.Add(unsafe.Pointer(unsafe.SliceData(buf)), uintptr(i))
				off := 0
				for off < availSamples {
					if sampleIdx >= nextEdge {
						advanceBucket()
					}
					span := availSamples - off
					if bucket < bucketCount-1 {
						if rem := int(nextEdge - sampleIdx); rem < span {
							span = rem
						}
					}
					if span <= 0 {
						span = 1
					}
					maxAbs[bucket] = scanS16LEMax(unsafe.Add(basePtr, uintptr(off*2)), span, maxAbs[bucket])
					off += span
					sampleIdx += int64(span)
				}
				i += availSamples * 2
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
		if mag >= waveformSilenceFloor {
			if mag > 32768 {
				mag = 32768
			}
			peaks[i] = waveformShapeLUT[mag]
		}
	}
	return peaks, readAny, nil
}

func bucketSampleEdge(bucket int, samplesPerBucket float64) int64 {
	edge := int64(math.Ceil(float64(bucket) * samplesPerBucket))
	if edge <= 0 {
		edge = 1
	}
	for int(float64(edge)/samplesPerBucket) < bucket {
		edge++
	}
	return edge
}

func scanS16LEMax(ptr unsafe.Pointer, count int, curMax int32) int32 {
	i := 0
	for ; i+7 < count; i += 8 {
		w0 := *(*uint64)(unsafe.Add(ptr, uintptr(i*2)))
		w1 := *(*uint64)(unsafe.Add(ptr, uintptr(i*2+8)))
		s0, s1, s2, s3 := int32(int16(w0)), int32(int16(w0>>16)), int32(int16(w0>>32)), int32(int16(w0>>48))
		s4, s5, s6, s7 := int32(int16(w1)), int32(int16(w1>>16)), int32(int16(w1>>32)), int32(int16(w1>>48))
		m0, m1, m2, m3 := s0>>31, s1>>31, s2>>31, s3>>31
		s0, s1, s2, s3 = (s0^m0)-m0, (s1^m1)-m1, (s2^m2)-m2, (s3^m3)-m3
		m4, m5, m6, m7 := s4>>31, s5>>31, s6>>31, s7>>31
		s4, s5, s6, s7 = (s4^m4)-m4, (s5^m5)-m5, (s6^m6)-m6, (s7^m7)-m7
		if ab := max(max(max(s0, s1), max(s2, s3)), max(max(s4, s5), max(s6, s7))); ab > curMax {
			curMax = ab
		}
	}
	for ; i < count; i++ {
		s := int32(*(*int16)(unsafe.Add(ptr, uintptr(i*2))))
		m := s >> 31
		if a := (s ^ m) - m; a > curMax {
			curMax = a
		}
	}
	return curMax
}

func parseWaveformBytesReader(br *bytes.Reader, samplesPerBucket float64, bucketCount int) ([]uint8, bool, error) {
	rem := br.Len()
	if rem < 2 {
		_, _ = br.Seek(0, io.SeekEnd)
		return make([]uint8, bucketCount), false, nil
	}
	// Read into pooled scratch or directly if we can avoid extra copies via WriteTo-free slice read.
	// bytes.Reader exposes ReadAt without copying the whole buffer; read in parallel chunks across buckets.
	totalSamples := int64(rem / 2)
	peaks := make([]uint8, bucketCount)
	// Use persistent parallel workers via WriteTo? No, ReadAt into per-worker pooled 32KB buffers has 0 allocs and scales linearly!
	curOff := br.Size() - int64(rem)
	_, _ = br.Seek(0, io.SeekEnd)

	processBuckets := func(b0, b1 int) {
		bufPtr := waveformPCMChunkPool.Get().(*[]byte)
		buf := *bufPtr
		defer waveformPCMChunkPool.Put(bufPtr)
		for b := b0; b < b1; b++ {
			sStart := int64(0)
			if b > 0 {
				sStart = bucketSampleEdge(b, samplesPerBucket)
			}
			if sStart >= totalSamples {
				break
			}
			sEnd := totalSamples
			if b < bucketCount-1 {
				if e := bucketSampleEdge(b+1, samplesPerBucket); e < sEnd {
					sEnd = e
				}
			}
			if sEnd <= sStart {
				continue
			}
			var curMax int32
			for pos := sStart; pos < sEnd; {
				chunkSamples := min(int(sEnd-pos), len(buf)/2)
				n, _ := br.ReadAt(buf[:chunkSamples*2], curOff+pos*2)
				if n < 2 {
					break
				}
				curMax = scanS16LEMax(unsafe.Pointer(unsafe.SliceData(buf)), n/2, curMax)
				pos += int64(n / 2)
			}
			if curMax >= waveformSilenceFloor {
				if curMax > 32768 {
					curMax = 32768
				}
				peaks[b] = waveformShapeLUT[curMax]
			}
		}
	}

	if totalSamples >= 64*1024 && bucketCount >= 16 {
		workers := min(16, bucketCount/8)
		var wg sync.WaitGroup
		wg.Add(workers - 1)
		for w := 1; w < workers; w++ {
			b0 := (w * bucketCount) / workers
			b1 := ((w + 1) * bucketCount) / workers
			go func(a, b int) {
				defer wg.Done()
				processBuckets(a, b)
			}(b0, b1)
		}
		processBuckets(0, bucketCount/workers)
		wg.Wait()
	} else {
		processBuckets(0, bucketCount)
	}
	return peaks, true, nil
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
	if len(data) < waveformHeaderSize || string(data[0:4]) != waveformCacheMagic {
		return Waveform{}, errors.New("invalid waveform cache")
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
	return Waveform{Path: path, Peaks: peaks, HasAudio: data[5]&1 != 0}, nil
}

// ExtractWaveform generates (or reuses) a cached waveform peak file at destPath.
func ExtractWaveform(ctx context.Context, ffmpegPath, videoPath, destPath string, duration time.Duration, bucketCount int) (Waveform, error) {
	if strings.TrimSpace(ffmpegPath) == "" || strings.TrimSpace(destPath) == "" || duration <= 0 || bucketCount <= 0 {
		return Waveform{}, errors.New("invalid waveform extraction parameters")
	}
	if cached, err := LoadWaveformCache(destPath); err == nil && len(cached.Peaks) == bucketCount {
		return cached, nil
	}
	absVideo := videoPath
	if abs, err := filepath.Abs(videoPath); err == nil {
		absVideo = abs
	}
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, ffmpegPath, BuildWaveformArgs(absVideo)...)
	configureBackgroundCmd(cmd)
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
		if strings.Contains(errLower, "does not contain any stream") || strings.Contains(errLower, "matches no streams") {
			silent := Waveform{Path: destPath, Peaks: make([]uint8, bucketCount)}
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
	wf := Waveform{Path: destPath, Peaks: peaks, HasAudio: anySample}
	if err := SaveWaveformCache(destPath, wf); err != nil {
		return Waveform{}, err
	}
	return wf, nil
}

// WaveformExtractFunc extracts audio waveform peaks and returns the cached Waveform.
type WaveformExtractFunc func(ctx context.Context, ffmpegPath, videoPath, destPath string, duration time.Duration, bucketCount int) (Waveform, error)

// WaveformManagerOptions configures a bounded background WaveformManager.
type WaveformManagerOptions struct {
	CacheDir    string
	Workers     int
	GetBinaries func() Binaries
	ExtractFunc WaveformExtractFunc
	OnReady     func(videoPath string, wf Waveform)
}

type waveformSpec struct {
	duration    time.Duration
	bucketCount int
}

// WaveformManager asynchronously extracts and caches clip audio waveforms off the UI thread.
type WaveformManager struct {
	pool *asyncMediaPool[Waveform, waveformSpec]
}

// NewWaveformManager creates and starts a bounded background waveform extraction pool.
func NewWaveformManager(opts WaveformManagerOptions) *WaveformManager {
	extractFn := opts.ExtractFunc
	if extractFn == nil {
		extractFn = ExtractWaveform
	}
	return &WaveformManager{
		pool: newAsyncMediaPool(
			opts.CacheDir, opts.Workers, opts.GetBinaries, opts.OnReady,
			func(ctx context.Context, ffmpegPath, videoPath string, info os.FileInfo, spec waveformSpec) (Waveform, bool) {
				destPath := WaveformCachePath(opts.CacheDir, videoPath, info.ModTime().Unix(), info.Size(), spec.bucketCount)
				wf, err := extractFn(ctx, ffmpegPath, videoPath, destPath, spec.duration, spec.bucketCount)
				if err != nil || len(wf.Peaks) == 0 {
					return Waveform{}, false
				}
				if wf.Path == "" {
					wf.Path = destPath
				}
				return wf, true
			},
			func(wf Waveform) string { return wf.Path },
		),
	}
}

// Request returns a ready Waveform immediately if cached; otherwise enqueues background extraction once.
func (m *WaveformManager) Request(videoPath string, duration time.Duration) (Waveform, bool) {
	buckets := WaveformBucketCount(duration)
	if buckets <= 0 {
		return Waveform{}, false
	}
	wf, st := m.pool.request(videoPath, waveformSpec{duration: duration, bucketCount: buckets}, false)
	return wf, st == cacheEntryReady
}

// ActiveCachePaths returns all generated waveform cache file paths currently known in memory.
func (m *WaveformManager) ActiveCachePaths() []string { return m.pool.activeCachePaths() }

// InvalidatePath drops the cached entry for videoPath, returning the previously cached disk path.
func (m *WaveformManager) InvalidatePath(videoPath string) string {
	return m.pool.invalidatePath(videoPath)
}

// Reset clears all cached and pending in-memory waveform entries.
func (m *WaveformManager) Reset() { m.pool.reset() }

// Close cancels background extraction workers and waits for clean shutdown.
func (m *WaveformManager) Close() { m.pool.close() }
