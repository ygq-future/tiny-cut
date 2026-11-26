package media

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPool_ConcurrentImport50Videos(t *testing.T) {
	srcDir := t.TempDir()
	cacheDir := filepath.Join(t.TempDir(), "cache")

	inputs := make([]string, 0, 50)
	for i := 50; i >= 1; i-- {
		p := filepath.Join(srcDir, fmt.Sprintf("%d.mp4", i))
		if err := os.WriteFile(p, []byte("video"), 0o644); err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, p)
	}

	var active atomic.Int32
	var maxActive atomic.Int32
	var thumbCalls atomic.Int32

	pool := NewPool(PoolOptions{
		CacheDir: cacheDir,
		Workers:  4,
		GetBinaries: func() Binaries {
			return Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"}
		},
		ProbeFunc: func(ctx context.Context, _, _ string) (ProbeResult, error) {
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			select {
			case <-time.After(12 * time.Millisecond):
			case <-ctx.Done():
				active.Add(-1)
				return ProbeResult{}, ctx.Err()
			}
			active.Add(-1)

			return ProbeResult{
				Width:        1920,
				Height:       1080,
				VideoCodec:   "h264",
				AvgFrameRate: 30,
				Duration:     10 * time.Second,
				Health:       HealthNative,
			}, nil
		},
		ThumbFunc: func(_ context.Context, _, _, destPath string, _ time.Duration) (string, error) {
			thumbCalls.Add(1)
			if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
				return "", err
			}
			if err := os.WriteFile(destPath, []byte("jpg"), 0o644); err != nil {
				return "", err
			}
			return destPath, nil
		},
	})
	defer pool.Close()

	start := time.Now()
	summary := pool.AddPaths(inputs)
	elapsed := time.Since(start)
	if elapsed > 200*time.Millisecond {
		t.Fatalf("AddPaths blocked caller too long (%v); expected immediate non-blocking enqueue", elapsed)
	}
	if summary.Added != 50 {
		t.Fatalf("expected 50 added assets, got %+v", summary)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle failed: %v", err)
	}

	if maxActive.Load() < 2 {
		t.Fatalf("expected concurrent background probing across workers, maxActive=%d", maxActive.Load())
	}
	if thumbCalls.Load() != 50 {
		t.Fatalf("expected 50 thumbnail extractions, got %d", thumbCalls.Load())
	}

	snap := pool.Snapshot()
	if len(snap) != 50 {
		t.Fatalf("expected 50 assets in snapshot, got %d", len(snap))
	}
	if snap[0].Name != "1.mp4" || snap[1].Name != "2.mp4" || snap[9].Name != "10.mp4" || snap[49].Name != "50.mp4" {
		t.Fatalf("expected natural filename order, got first=%q second=%q tenth=%q last=%q",
			snap[0].Name, snap[1].Name, snap[9].Name, snap[49].Name)
	}

	// Ensure thumbnails reside strictly inside cacheDir and never pollute srcDir.
	for _, a := range snap {
		if a.Status != HealthNative {
			t.Fatalf("asset %q unexpected status %q", a.Name, a.Status)
		}
		if filepath.Dir(a.ThumbPath) != filepath.Join(cacheDir, "thumbs") {
			t.Fatalf("thumbnail path %q escaped cacheDir/thumbs", a.ThumbPath)
		}
	}
}

func TestPool_DedupSpecMismatchErrorAndRefs(t *testing.T) {
	srcDir := t.TempDir()
	aPath := filepath.Join(srcDir, "a.mp4")
	bPath := filepath.Join(srcDir, "b.mkv")
	badPath := filepath.Join(srcDir, "bad.mp4")
	for _, p := range []string{aPath, bPath, badPath} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	pool := NewPool(PoolOptions{
		Workers:     2,
		GetBinaries: func() Binaries { return Binaries{FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, filePath string) (ProbeResult, error) {
			switch filepath.Base(filePath) {
			case "a.mp4":
				return ProbeResult{Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 5 * time.Second, Health: HealthNative}, nil
			case "b.mkv":
				return ProbeResult{Width: 1280, Height: 720, VideoCodec: "h264", AvgFrameRate: 60, Duration: 6 * time.Second, Health: HealthRemux}, nil
			default:
				return ProbeResult{}, &ProbeError{
					Kind:   ProbeErrCorruptOrUnsupported,
					RawLog: "moov atom not found",
					Err:    errors.New("exit status 1"),
				}
			}
		},
	})
	defer pool.Close()

	first := pool.AddPaths([]string{aPath, bPath, badPath})
	if first.Added != 3 {
		t.Fatalf("expected 3 added, got %+v", first)
	}
	dup := pool.AddPaths([]string{aPath})
	if dup.Added != 0 || dup.SkippedDuplicate != 1 {
		t.Fatalf("expected duplicate path to be skipped, got %+v", dup)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	if !pool.HasSpecMismatch() {
		t.Fatal("expected HasSpecMismatch()=true for 1080p@30 vs 720p@60")
	}

	snap := pool.Snapshot()
	if snap[2].Status != HealthError || snap[2].RawLog != "moov atom not found" {
		t.Fatalf("expected bad.mp4 to preserve error state & raw log, got %+v", snap[2])
	}

	// Reference count & unused cleanup
	pool.SetRefCount(snap[0].ID, 2)
	refIDs, total := pool.HasReferenced([]string{snap[0].ID, snap[1].ID})
	if !slices.Equal(refIDs, []string{snap[0].ID}) || total != 2 {
		t.Fatalf("unexpected HasReferenced result: ids=%v total=%d", refIDs, total)
	}

	removedUnused := pool.RemoveUnused()
	if removedUnused != 2 {
		t.Fatalf("expected 2 unused assets removed, got %d", removedUnused)
	}
	if remaining := pool.Snapshot(); len(remaining) != 1 || remaining[0].ID != snap[0].ID {
		t.Fatalf("expected only referenced asset a.mp4 to remain, got %+v", remaining)
	}
	if pool.HasSpecMismatch() {
		t.Fatal("expected HasSpecMismatch() to clear after removing differing asset")
	}

	// Cross-batch natural order: adding 2.mp4 after 10.mp4 merges in natural order.
	p10 := filepath.Join(srcDir, "10.mp4")
	p2 := filepath.Join(srcDir, "2.mp4")
	for _, p := range []string{p10, p2} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pool.Remove([]string{snap[0].ID})
	pool.AddPaths([]string{p10})
	pool.AddPaths([]string{p2})
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	merged := pool.Snapshot()
	if len(merged) != 2 || merged[0].Name != "2.mp4" || merged[1].Name != "10.mp4" {
		t.Fatalf("expected cross-batch natural order [2.mp4, 10.mp4], got %+v", merged)
	}
}

func TestPool_RemoveReturningAndRestore(t *testing.T) {
	srcDir := t.TempDir()
	p1 := filepath.Join(srcDir, "1.mp4")
	p2 := filepath.Join(srcDir, "2.mp4")
	p10 := filepath.Join(srcDir, "10.mp4")
	for _, p := range []string{p1, p2, p10} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	pool := NewPool(PoolOptions{
		Workers:     2,
		GetBinaries: func() Binaries { return Binaries{FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, _ string) (ProbeResult, error) {
			return ProbeResult{Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 5 * time.Second, Health: HealthNative}, nil
		},
	})
	defer pool.Close()

	pool.AddPaths([]string{p10, p1})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	before := pool.Snapshot()
	if len(before) != 2 || before[0].Name != "1.mp4" || before[1].Name != "10.mp4" {
		t.Fatalf("unexpected initial snapshot: %+v", before)
	}
	removed := pool.RemoveReturning([]string{before[0].ID})
	if len(removed) != 1 || removed[0].ID != before[0].ID || removed[0].Probe.Width != 1920 {
		t.Fatalf("unexpected RemoveReturning result: %+v", removed)
	}
	if pool.Snapshot()[0].ID != before[1].ID {
		t.Fatal("expected only 10.mp4 to remain after RemoveReturning")
	}

	// Restore into a fresh pool to verify ID preservation, natural sort, and non-colliding nextSeq.
	pool2 := NewPool(PoolOptions{
		Workers:     1,
		GetBinaries: func() Binaries { return Binaries{FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, _ string) (ProbeResult, error) {
			return ProbeResult{Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 5 * time.Second, Health: HealthNative}, nil
		},
	})
	defer pool2.Close()

	removed[0].PreprocessedPath = filepath.Join(srcDir, "cached.mp4")
	removed[0].PreprocessState = PreprocessRunning // should be sanitized to Idle
	if n := pool2.Restore(before[1:]); n != 1 {
		t.Fatalf("expected Restore count 1, got %d", n)
	}
	if n := pool2.Restore(removed); n != 1 {
		t.Fatalf("expected Restore count 1, got %d", n)
	}

	restored := pool2.Snapshot()
	if len(restored) != 2 || restored[0].ID != before[0].ID || restored[1].ID != before[1].ID {
		t.Fatalf("expected restored natural order [1.mp4, 10.mp4] with preserved IDs, got %+v", restored)
	}
	if restored[0].PreprocessedPath != filepath.Join(srcDir, "cached.mp4") || restored[0].PreprocessState != PreprocessIdle {
		t.Fatalf("expected preserved PreprocessedPath and sanitized PreprocessIdle, got %+v", restored[0])
	}

	added := pool2.AddPaths([]string{p2})
	if added.Added != 1 || added.AddedIDs[0] == before[0].ID || added.AddedIDs[0] == before[1].ID {
		t.Fatalf("expected non-colliding ID on subsequent AddPaths, got %+v", added)
	}
}

func TestPool_SetTargetFPSUnifiesAndTranscodesFromOriginal(t *testing.T) {
	srcDir := t.TempDir()
	cacheDir := filepath.Join(t.TempDir(), "cache")
	p1 := filepath.Join(srcDir, "clip1.mp4")
	if err := os.WriteFile(p1, []byte("clip1"), 0o644); err != nil {
		t.Fatal(err)
	}

	var gotReq PreprocessRequest
	pool := NewPool(PoolOptions{
		CacheDir:          cacheDir,
		Workers:           1,
		PreprocessWorkers: 1,
		GetBinaries:       func() Binaries { return Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, filePath string) (ProbeResult, error) {
			if strings.Contains(filePath, "preprocessed") {
				return ProbeResult{Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p", AvgFrameRate: 60, RealFrameRate: 60, HasAudio: true, AudioCodec: "aac", AudioSampleRate: 48000, AudioChannels: 2, Duration: 5 * time.Second, Health: HealthNative}, nil
			}
			return ProbeResult{Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p", AvgFrameRate: 30, RealFrameRate: 30, HasAudio: true, AudioCodec: "aac", AudioSampleRate: 48000, AudioChannels: 2, Duration: 5 * time.Second, Health: HealthNative}, nil
		},
		PreprocessFunc: func(_ context.Context, req PreprocessRequest, _ func(PreprocessProgress)) (PreprocessResult, error) {
			gotReq = req
			out := filepath.Join(cacheDir, "preprocessed", "unified60.mp4")
			if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
				return PreprocessResult{}, err
			}
			if err := os.WriteFile(out, []byte("mp4-60"), 0o644); err != nil {
				return PreprocessResult{}, err
			}
			return PreprocessResult{OutputPath: out, Mode: PreprocessTranscode, Encoder: "libx264"}, nil
		},
	})
	defer pool.Close()

	pool.AddPaths([]string{p1})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	if snap := pool.Snapshot(); snap[0].NeedsUnify || snap[0].SpecMismatch {
		t.Fatalf("expected 30fps native clip clean under TargetFPSAuto, got %+v", snap[0])
	}

	pool.SetTargetFPS(60)
	if pool.TargetFPS() != 60 {
		t.Fatalf("expected pool TargetFPS 60, got %d", pool.TargetFPS())
	}
	snap := pool.Snapshot()
	if !snap[0].NeedsUnify || !snap[0].SpecMismatch {
		t.Fatalf("expected 30fps clip flagged NeedsUnify under 60fps target, got %+v", snap[0])
	}
	if sum := pool.PreprocessSummary(); sum.NeedsUnify != 1 {
		t.Fatalf("expected PreprocessSummary.NeedsUnify=1, got %+v", sum)
	}

	if queued := pool.PreprocessAll(); queued != 1 {
		t.Fatalf("expected PreprocessAll to queue 1 job, got %d", queued)
	}
	if err := pool.WaitPreprocessIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if gotReq.InputPath != p1 || gotReq.Target.FPS != 60 || gotReq.Mode != PreprocessTranscode {
		t.Fatalf("unexpected preprocess request: %+v", gotReq)
	}
	after := pool.Snapshot()[0]
	if after.NeedsUnify || after.SpecMismatch || after.Probe.AvgFrameRate != 60 {
		t.Fatalf("expected asset unified to 60fps without mismatch, got %+v", after)
	}
}
