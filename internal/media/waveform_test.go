package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func TestWaveformBucketCountAndCachePath(t *testing.T) {
	if got := WaveformBucketCount(0); got != 0 {
		t.Fatalf("WaveformBucketCount(0) = %d, want 0", got)
	}
	if got := WaveformBucketCount(-time.Second); got != 0 {
		t.Fatalf("WaveformBucketCount(-1s) = %d, want 0", got)
	}
	if got := WaveformBucketCount(500 * time.Millisecond); got != WaveformMinBuckets {
		t.Fatalf("WaveformBucketCount(0.5s) = %d, want min %d", got, WaveformMinBuckets)
	}
	if got := WaveformBucketCount(10 * time.Second); got != 400 {
		t.Fatalf("WaveformBucketCount(10s) = %d, want 400", got)
	}
	if got := WaveformBucketCount(2 * time.Hour); got != WaveformMaxBuckets {
		t.Fatalf("WaveformBucketCount(2h) = %d, want max %d", got, WaveformMaxBuckets)
	}

	p1 := WaveformCachePath(`C:\cache`, `D:\Videos\Demo.MP4`, 1000, 2048, 400)
	p2 := WaveformCachePath(`C:\cache`, `d:\videos\demo.mp4`, 1000, 2048, 400)
	if p1 != p2 {
		t.Fatalf("expected case-insensitive normalized cache path match, got %q vs %q", p1, p2)
	}
	if filepath.Ext(p1) != ".wf" {
		t.Fatalf("expected .wf extension, got %q", p1)
	}
	p3 := WaveformCachePath(`C:\cache`, `D:\Videos\Demo.MP4`, 1001, 2048, 400)
	if p3 == p1 {
		t.Fatal("expected different mtime to yield distinct cache path")
	}

	args := BuildWaveformArgs("clip.mp4")
	iIdx := slices.Index(args, "-i")
	if iIdx < 2 || args[iIdx-2] != "-threads" || args[iIdx-1] != "1" {
		t.Fatalf("expected -threads 1 immediately before -i in %v", args)
	}
}

func TestParseWaveformPCM_SilenceInt16MinAndChunkAlignment(t *testing.T) {
	// 1 second @ 8000Hz = 8000 samples split across 4 buckets (2000 samples/bucket):
	// Bucket 0: silence (below floor 99) -> peak 0
	// Bucket 1: int16 min (-32768) -> abs 32768 -> peak 255
	// Bucket 2: ~half scale (16384) -> perceptual pow(0.5, 0.65) * 255
	// Bucket 3: low quiet (50) -> peak 0
	const totalSamples = WaveformSampleRate
	pcm := make([]byte, totalSamples*2)
	setSample := func(idx int, v int16) {
		binary.LittleEndian.PutUint16(pcm[idx*2:], uint16(v))
	}
	setSample(100, 99)
	setSample(2500, -32768)
	setSample(4500, 16384)
	setSample(6500, -50)

	// Feed through an odd-sized chunk reader to test 1-byte carry alignment.
	r := &oddChunkReader{data: pcm, chunkSize: 101}
	peaks, hasAudio, err := ParseWaveformPCM(r, time.Second, 4)
	if err != nil {
		t.Fatalf("ParseWaveformPCM failed: %v", err)
	}
	if !hasAudio {
		t.Fatal("expected hasAudio=true when PCM samples were read")
	}
	if len(peaks) != 4 {
		t.Fatalf("expected 4 peaks, got %d", len(peaks))
	}
	if peaks[0] != 0 {
		t.Fatalf("bucket 0 below silence floor = %d, want 0", peaks[0])
	}
	if peaks[1] != 255 {
		t.Fatalf("bucket 1 (-32768) = %d, want 255", peaks[1])
	}
	wantMid := uint8(math.Round(math.Pow(0.5, 0.65) * 255))
	if peaks[2] != wantMid {
		t.Fatalf("bucket 2 (16384) = %d, want %d", peaks[2], wantMid)
	}
	if peaks[3] != 0 {
		t.Fatalf("bucket 3 below silence floor = %d, want 0", peaks[3])
	}

	// Empty PCM stream -> hasAudio=false, all zeros.
	emptyPeaks, hasEmpty, err := ParseWaveformPCM(bytes.NewReader(nil), time.Second, 4)
	if err != nil {
		t.Fatalf("ParseWaveformPCM empty failed: %v", err)
	}
	if hasEmpty {
		t.Fatal("expected hasAudio=false for empty PCM stream")
	}
	if !slices.Equal(emptyPeaks, []uint8{0, 0, 0, 0}) {
		t.Fatalf("expected all-zero peaks for empty stream, got %v", emptyPeaks)
	}
}

type oddChunkReader struct {
	data      []byte
	pos       int
	chunkSize int
}

func (r *oddChunkReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := min(len(p), r.chunkSize, len(r.data)-r.pos)
	copy(p[:n], r.data[r.pos:r.pos+n])
	r.pos += n
	return n, nil
}

func TestSaveAndLoadWaveformCache(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "waveforms", "sample.wf")
	want := Waveform{
		Path:     path,
		Peaks:    []uint8{0, 12, 64, 180, 255, 42},
		HasAudio: true,
	}
	if err := SaveWaveformCache(path, want); err != nil {
		t.Fatalf("SaveWaveformCache failed: %v", err)
	}
	got, err := LoadWaveformCache(path)
	if err != nil {
		t.Fatalf("LoadWaveformCache failed: %v", err)
	}
	if got.HasAudio != want.HasAudio || !slices.Equal(got.Peaks, want.Peaks) {
		t.Fatalf("loaded waveform mismatch: got %+v, want %+v", got, want)
	}

	badPath := filepath.Join(dir, "bad.wf")
	if err := os.WriteFile(badPath, []byte("BAD!"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadWaveformCache(badPath); err == nil {
		t.Fatal("expected corrupt waveform cache to fail validation")
	}
}

func TestWaveformManager_AsyncExtractInvalidateAndReset(t *testing.T) {
	srcDir := t.TempDir()
	cacheDir := t.TempDir()
	videoPath := filepath.Join(srcDir, "clip.mp4")
	if err := os.WriteFile(videoPath, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	readyCh := make(chan Waveform, 4)

	mgr := NewWaveformManager(WaveformManagerOptions{
		CacheDir:    cacheDir,
		Workers:     1,
		GetBinaries: func() Binaries { return Binaries{FFmpeg: "ffmpeg.exe"} },
		ExtractFunc: func(_ context.Context, _, _, destPath string, _ time.Duration, bucketCount int) (Waveform, error) {
			calls.Add(1)
			wf := Waveform{
				Path:     destPath,
				Peaks:    bytes.Repeat([]uint8{120}, bucketCount),
				HasAudio: true,
			}
			if err := SaveWaveformCache(destPath, wf); err != nil {
				return Waveform{}, err
			}
			return wf, nil
		},
		OnReady: func(_ string, wf Waveform) {
			readyCh <- wf
		},
	})
	defer mgr.Close()

	if _, ok := mgr.Request(videoPath, 5*time.Second); ok {
		t.Fatal("first Request should miss and enqueue async extraction")
	}

	select {
	case <-readyCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for waveform extraction")
	}

	wf, ok := mgr.Request(videoPath, 5*time.Second)
	if !ok || !wf.HasAudio || len(wf.Peaks) != WaveformBucketCount(5*time.Second) {
		t.Fatalf("expected cached waveform on second Request, got ok=%v wf=%+v", ok, wf)
	}
	if len(mgr.ActiveCachePaths()) != 1 {
		t.Fatalf("expected 1 active cache path, got %v", mgr.ActiveCachePaths())
	}

	prev := mgr.InvalidatePath(videoPath)
	if prev != wf.Path {
		t.Fatalf("InvalidatePath returned %q, want %q", prev, wf.Path)
	}
	if _, ok := mgr.Request(videoPath, 5*time.Second); ok {
		t.Fatal("expected Request after InvalidatePath to re-enqueue")
	}
	select {
	case <-readyCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for re-extraction after InvalidatePath")
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 extraction calls after invalidate, got %d", calls.Load())
	}

	mgr.Reset()
	if len(mgr.ActiveCachePaths()) != 0 {
		t.Fatalf("expected 0 active cache paths after Reset, got %v", mgr.ActiveCachePaths())
	}

	// Verify ExtractWaveform fails gracefully without ffmpeg binary.
	if _, err := ExtractWaveform(context.Background(), "", videoPath, filepath.Join(cacheDir, "x.wf"), time.Second, 64); err == nil {
		t.Fatal("expected error when ffmpeg path is empty")
	}
}
