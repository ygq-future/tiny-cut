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
	if snap[0].Name != "50.mp4" || snap[1].Name != "49.mp4" || snap[9].Name != "41.mp4" || snap[49].Name != "1.mp4" {
		t.Fatalf("expected input drag order [50.mp4..1.mp4], got first=%q second=%q tenth=%q last=%q",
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

func stubPoolThumbFunc(_ context.Context, _, _, _ string, _ time.Duration) (string, error) {
	return "", nil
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
		ThumbFunc:   stubPoolThumbFunc,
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

	// Cross-batch newest-first drag order: adding 2.mp4 after 10.mp4 places newest 2.mp4 at the front.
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
		t.Fatalf("expected cross-batch newest-first order [2.mp4, 10.mp4], got %+v", merged)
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
		ThumbFunc:   stubPoolThumbFunc,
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
	if len(before) != 2 || before[0].Name != "10.mp4" || before[1].Name != "1.mp4" {
		t.Fatalf("unexpected initial drag snapshot: %+v", before)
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
		ThumbFunc:   stubPoolThumbFunc,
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
		t.Fatalf("expected restored import order [10.mp4, 1.mp4] with preserved IDs, got %+v", restored)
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
		DetectEncoders:    func(context.Context, string) []string { return []string{"libx264"} },
		ThumbFunc:         stubPoolThumbFunc,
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

func TestPool_ReplaceWithProjectAndRelocateAsset(t *testing.T) {
	dir := t.TempDir()
	present := filepath.Join(dir, "present.mp4")
	missing := filepath.Join(dir, "missing.mp4")
	relocated := filepath.Join(dir, "relocated.mp4")
	cached := filepath.Join(dir, "cached.mp4")
	for _, p := range []string{present, relocated, cached} {
		if err := os.WriteFile(p, []byte("video"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	pool := NewPool(PoolOptions{
		Workers:     1,
		GetBinaries: func() Binaries { return Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ThumbFunc:   stubPoolThumbFunc,
		ProbeFunc: func(_ context.Context, _, _ string) (ProbeResult, error) {
			return ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p",
				AvgFrameRate: 30, RealFrameRate: 30, Duration: 7 * time.Second, Health: HealthNative,
			}, nil
		},
	})
	defer pool.Close()

	missingCount := pool.ReplaceWithProject([]ProjectAssetSpec{
		{ID: "asset-2", Path: present, Name: "present.mp4", Duration: 5 * time.Second, PreprocessedPath: cached, PreprocessMode: PreprocessRemux},
		{ID: "asset-4", Path: missing, Name: "missing.mp4", Duration: 6 * time.Second},
	}, 30)
	if missingCount != 1 {
		t.Fatalf("expected 1 missing asset, got %d", missingCount)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	a2, ok := pool.AssetByID("asset-2")
	if !ok || a2.PreprocessedPath != cached || a2.PreprocessMode != PreprocessRemux {
		t.Fatalf("expected asset-2 to reuse hinted preprocessed cache %q, got %+v", cached, a2)
	}
	a4, ok := pool.AssetByID("asset-4")
	if !ok || !a4.IsMissing() || a4.Probe.Duration != 6*time.Second {
		t.Fatalf("expected asset-4 marked missing with preserved duration, got %+v", a4)
	}

	// Relocating to an already present asset path must fail with ErrDuplicateAssetPath.
	if _, err := pool.RelocateAsset("asset-4", present); !errors.Is(err, ErrDuplicateAssetPath) {
		t.Fatalf("expected ErrDuplicateAssetPath, got %v", err)
	}
	// Relocating to a non-existent path must fail with ErrMissingAssetFile.
	if _, err := pool.RelocateAsset("asset-4", filepath.Join(dir, "nope.mp4")); !errors.Is(err, ErrMissingAssetFile) {
		t.Fatalf("expected ErrMissingAssetFile, got %v", err)
	}

	updated, err := pool.RelocateAsset("asset-4", relocated)
	if err != nil {
		t.Fatalf("RelocateAsset failed: %v", err)
	}
	if updated.Path != relocated || updated.Name != "relocated.mp4" {
		t.Fatalf("unexpected relocated asset metadata: %+v", updated)
	}
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	a4After, ok := pool.AssetByID("asset-4")
	if !ok || a4After.IsMissing() || a4After.Status != HealthNative || a4After.Probe.Duration != 7*time.Second {
		t.Fatalf("expected relocated asset-4 to become healthy, got %+v", a4After)
	}
}
