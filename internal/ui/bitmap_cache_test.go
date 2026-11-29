package ui

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/media"
)

func waitCacheUntil(t *testing.T, desc string, pred func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if pred() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func writeTestJPEGFile(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, makeTestJPEGBytes(t, 64, 36), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAsyncBitmapCache_DeduplicatesDecodeAndCachesSuccess(t *testing.T) {
	dir := t.TempDir()
	imgPath := writeTestJPEGFile(t, dir, "frame.jpg")

	started := make(chan struct{}, 4)
	release := make(chan struct{})
	var decodeCalls atomic.Int32

	cache := newAsyncBitmapCache(asyncBitmapCacheOptions{
		MaxConcurrent: 2,
		Decode: func(data []byte) (*mygoui.Bitmap, error) {
			decodeCalls.Add(1)
			started <- struct{}{}
			<-release
			return mygoui.DecodeBitmap(data)
		},
	})
	defer cache.Close()

	bmp, failed := cache.GetOrDecode(imgPath, mygoui.Services{})
	if bmp != nil || failed {
		t.Fatalf("expected initial GetOrDecode to return (nil, false), got (%v, %v)", bmp, failed)
	}
	<-started

	// Second request while still loading must deduplicate without calling Decode again.
	bmp, failed = cache.GetOrDecode(imgPath, mygoui.Services{})
	if bmp != nil || failed {
		t.Fatalf("expected in-flight GetOrDecode to return (nil, false), got (%v, %v)", bmp, failed)
	}
	close(release)

	waitCacheUntil(t, "bitmap decoded", func() bool {
		b, f := cache.GetOrDecode(imgPath, mygoui.Services{})
		return b != nil && !f
	})

	if got := decodeCalls.Load(); got != 1 {
		t.Fatalf("expected 1 decode call, got %d", got)
	}
	if cache.Len() != 1 {
		t.Fatalf("expected cache Len()==1, got %d", cache.Len())
	}
	hasBmp, isFailed, _, _ := cache.State(imgPath)
	if !hasBmp || isFailed {
		t.Fatalf("expected State=(true, false), got (%v, %v)", hasBmp, isFailed)
	}
}

func TestAsyncBitmapCache_CachesFailureAndInvalidateAllowsRetry(t *testing.T) {
	dir := t.TempDir()
	badPath := filepath.Join(dir, "bad.jpg")
	if err := os.WriteFile(badPath, []byte("not-a-jpeg"), 0o644); err != nil {
		t.Fatal(err)
	}

	var decodeCalls atomic.Int32
	cache := newAsyncBitmapCache(asyncBitmapCacheOptions{
		Decode: func(data []byte) (*mygoui.Bitmap, error) {
			decodeCalls.Add(1)
			return mygoui.DecodeBitmap(data)
		},
	})
	defer cache.Close()

	cache.GetOrDecode(badPath, mygoui.Services{})
	waitCacheUntil(t, "failed state recorded", func() bool {
		_, failed, _, _ := cache.State(badPath)
		return failed
	})

	bmp, failed := cache.GetOrDecode(badPath, mygoui.Services{})
	if bmp != nil || !failed {
		t.Fatalf("expected cached failure (nil, true), got (%v, %v)", bmp, failed)
	}
	if got := decodeCalls.Load(); got != 1 {
		t.Fatalf("expected failed entry to avoid re-decoding, calls=%d", got)
	}

	// Replace with valid image and invalidate; cache should decode and succeed.
	if err := os.WriteFile(badPath, makeTestJPEGBytes(t, 64, 36), 0o644); err != nil {
		t.Fatal(err)
	}
	cache.Invalidate(badPath)
	cache.GetOrDecode(badPath, mygoui.Services{})
	waitCacheUntil(t, "decoded after invalidate", func() bool {
		b, f := cache.GetOrDecode(badPath, mygoui.Services{})
		return b != nil && !f
	})
	if got := decodeCalls.Load(); got != 2 {
		t.Fatalf("expected 2 decode calls after invalidate, got %d", got)
	}
}

func TestAsyncBitmapCache_ResetAndInvalidateDiscardStaleInFlightDecode(t *testing.T) {
	dir := t.TempDir()
	pathA := writeTestJPEGFile(t, dir, "a.jpg")
	pathB := writeTestJPEGFile(t, dir, "b.jpg")

	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var closeOnce sync.Once
	defer closeOnce.Do(func() { close(release) })

	cache := newAsyncBitmapCache(asyncBitmapCacheOptions{
		MaxConcurrent: 2,
		Decode: func(data []byte) (*mygoui.Bitmap, error) {
			started <- struct{}{}
			<-release
			return mygoui.DecodeBitmap(data)
		},
	})
	defer cache.Close()

	cache.GetOrDecode(pathA, mygoui.Services{})
	<-started
	cache.Invalidate(pathA)

	cache.GetOrDecode(pathB, mygoui.Services{})
	<-started
	cache.Reset()

	closeOnce.Do(func() { close(release) })
	// Wait for workers to finish before asserting cache remained clean.
	cache.Close()

	if cache.Len() != 0 {
		t.Fatalf("expected stale in-flight decodes to be discarded, Len=%d", cache.Len())
	}
	for _, p := range []string{pathA, pathB} {
		hasBmp, failed, _, _ := cache.State(p)
		if hasBmp || failed {
			t.Fatalf("expected clean state for %s after invalidate/reset, got hasBmp=%v failed=%v", p, hasBmp, failed)
		}
	}
}

func TestAsyncBitmapCache_PruneRemovesInactiveAndDiscardsStaleInFlight(t *testing.T) {
	dir := t.TempDir()
	keepPath := writeTestJPEGFile(t, dir, "keep.jpg")
	dropPath := writeTestJPEGFile(t, dir, "drop.jpg")
	inflightDropPath := writeTestJPEGFile(t, dir, "inflight_drop.jpg")

	inflightStarted := make(chan struct{}, 1)
	releaseInflight := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(releaseInflight) })

	var gateInflight atomic.Bool
	cache := newAsyncBitmapCache(asyncBitmapCacheOptions{
		MaxConcurrent: 4,
		Decode: func(data []byte) (*mygoui.Bitmap, error) {
			if gateInflight.Load() {
				inflightStarted <- struct{}{}
				<-releaseInflight
			}
			return mygoui.DecodeBitmap(data)
		},
	})
	defer cache.Close()

	cache.GetOrDecode(keepPath, mygoui.Services{})
	cache.GetOrDecode(dropPath, mygoui.Services{})
	waitCacheUntil(t, "initial bitmaps cached", func() bool {
		return cache.Len() == 2
	})

	gateInflight.Store(true)
	cache.GetOrDecode(inflightDropPath, mygoui.Services{})
	<-inflightStarted

	cache.Prune(func(path string) bool {
		return path == keepPath
	})
	releaseOnce.Do(func() { close(releaseInflight) })
	cache.Close()

	if cache.Len() != 1 {
		t.Fatalf("expected only keepPath in cache after Prune, Len=%d", cache.Len())
	}
	hasKeep, _, _, _ := cache.State(keepPath)
	hasDrop, _, _, _ := cache.State(dropPath)
	hasInflight, _, _, _ := cache.State(inflightDropPath)
	if !hasKeep || hasDrop || hasInflight {
		t.Fatalf("unexpected cache state after Prune: keep=%v drop=%v inflight=%v", hasKeep, hasDrop, hasInflight)
	}
}

func TestAsyncBitmapCache_FadeAlphaProgressionAndInstantMode(t *testing.T) {
	cache := newAsyncBitmapCache(asyncBitmapCacheOptions{})
	defer cache.Close()

	t0 := time.Unix(1000, 0)
	dur := 150 * time.Millisecond

	if got := cache.FadeAlpha("strip.jpg", t0, true, dur); got != 1 {
		t.Fatalf("expected instant fade alpha 1, got %v", got)
	}
	if got := cache.FadeAlpha("strip.jpg", t0, false, dur); got != 0.02 {
		t.Fatalf("expected initial fade alpha 0.02, got %v", got)
	}
	mid := cache.FadeAlpha("strip.jpg", t0.Add(75*time.Millisecond), false, dur)
	if mid <= 0.02 || mid >= 1 {
		t.Fatalf("expected intermediate fade alpha in (0.02, 1), got %v", mid)
	}
	if done := cache.FadeAlpha("strip.jpg", t0.Add(dur), false, dur); done != 1 {
		t.Fatalf("expected completed fade alpha 1, got %v", done)
	}
}

func TestAsyncBitmapCache_CloseWaitsForInFlightAndRejectsNewWork(t *testing.T) {
	dir := t.TempDir()
	imgPath := writeTestJPEGFile(t, dir, "close.jpg")

	started := make(chan struct{}, 1)
	release := make(chan struct{})
	cache := newAsyncBitmapCache(asyncBitmapCacheOptions{
		Decode: func(data []byte) (*mygoui.Bitmap, error) {
			started <- struct{}{}
			<-release
			return mygoui.DecodeBitmap(data)
		},
	})

	cache.GetOrDecode(imgPath, mygoui.Services{})
	<-started

	closedDone := make(chan struct{})
	go func() {
		cache.Close()
		close(closedDone)
	}()

	select {
	case <-closedDone:
		t.Fatal("expected Close() to wait for in-flight decode")
	case <-time.After(30 * time.Millisecond):
	}

	close(release)
	select {
	case <-closedDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Close() did not return after unblocking decode")
	}

	if cache.Len() != 0 {
		t.Fatalf("expected closed cache not to store post-close decode, Len=%d", cache.Len())
	}
	bmp, failed := cache.GetOrDecode(imgPath, mygoui.Services{})
	if bmp != nil || failed {
		t.Fatalf("expected GetOrDecode after Close to return (nil, false), got (%v, %v)", bmp, failed)
	}
}

func TestAsyncBitmapCache_PrefetchNotifiesOnReadyAndDeduplicates(t *testing.T) {
	dir := t.TempDir()
	imgPath := writeTestJPEGFile(t, dir, "prefetch.jpg")

	started := make(chan struct{}, 4)
	release := make(chan struct{})
	var closeRelease sync.Once
	defer closeRelease.Do(func() { close(release) })

	var decodeCalls atomic.Int32
	var readyCalls atomic.Int32
	readyCh := make(chan struct{}, 4)

	cache := newAsyncBitmapCache(asyncBitmapCacheOptions{
		MaxConcurrent: 1,
		Decode: func(data []byte) (*mygoui.Bitmap, error) {
			decodeCalls.Add(1)
			started <- struct{}{}
			<-release
			return mygoui.DecodeBitmap(data)
		},
		OnReady: func() {
			readyCalls.Add(1)
			readyCh <- struct{}{}
		},
	})
	defer cache.Close()

	cache.Prefetch("")
	cache.Prefetch(imgPath)
	<-started

	// Duplicate Prefetch and GetOrDecode while in-flight must not start another decode.
	cache.Prefetch(imgPath)
	if bmp, failed := cache.GetOrDecode(imgPath, mygoui.Services{}); bmp != nil || failed {
		t.Fatalf("expected in-flight GetOrDecode to return (nil, false), got (%v, %v)", bmp, failed)
	}
	if got := readyCalls.Load(); got != 0 {
		t.Fatalf("expected 0 OnReady calls before decode finishes, got %d", got)
	}

	closeRelease.Do(func() { close(release) })
	select {
	case <-readyCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Prefetch OnReady callback")
	}

	if got := decodeCalls.Load(); got != 1 {
		t.Fatalf("expected 1 decode call, got %d", got)
	}
	if got := readyCalls.Load(); got != 1 {
		t.Fatalf("expected 1 OnReady call after decode, got %d", got)
	}
	if bmp, failed := cache.GetOrDecode(imgPath, mygoui.Services{}); bmp == nil || failed {
		t.Fatalf("expected decoded bitmap after Prefetch, got (%v, %v)", bmp, failed)
	}

	// Prefetch on an already-cached bitmap invokes OnReady without re-decoding.
	cache.Prefetch(imgPath)
	if got := decodeCalls.Load(); got != 1 {
		t.Fatalf("expected cached Prefetch not to re-decode, got %d", got)
	}
	if got := readyCalls.Load(); got != 2 {
		t.Fatalf("expected cached Prefetch to invoke OnReady once more (2 total), got %d", got)
	}
}

func TestMediaBinState_ThumbCacheDecodePruneAndReset(t *testing.T) {
	srcDir := t.TempDir()
	clipPath := filepath.Join(srcDir, "thumb_clip.mp4")
	if err := os.WriteFile(clipPath, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	jpegBytes := makeTestJPEGBytes(t, 320, 180)

	pool := media.NewPool(media.PoolOptions{
		CacheDir:    t.TempDir(),
		Workers:     1,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, _ string) (media.ProbeResult, error) {
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, Duration: 5 * time.Second, Health: media.HealthNative,
			}, nil
		},
		ThumbFunc: func(_ context.Context, _, _, thumbPath string, _ time.Duration) (string, error) {
			if err := os.MkdirAll(filepath.Dir(thumbPath), 0o755); err != nil {
				return "", err
			}
			if err := os.WriteFile(thumbPath, jpegBytes, 0o644); err != nil {
				return "", err
			}
			return thumbPath, nil
		},
	})
	defer pool.Close()

	bin := NewMediaBinState(MediaBinConfig{Pool: pool})
	defer bin.Close()

	bin.ImportPaths([]string{clipPath}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	assets := pool.Snapshot()
	if len(assets) != 1 || assets[0].ThumbPath == "" {
		t.Fatalf("expected 1 asset with ThumbPath, got %+v", assets)
	}
	thumbPath := assets[0].ThumbPath

	waitCacheUntil(t, "media bin thumbnail decoded", func() bool {
		return bin.getOrLoadThumb(thumbPath, mygoui.Services{}) != nil
	})

	bin.ResetThumbCache()
	if hasBmp, _, _, _ := bin.thumbCache.State(thumbPath); hasBmp {
		t.Fatal("expected ResetThumbCache to evict decoded thumbnail")
	}

	waitCacheUntil(t, "media bin thumbnail re-decoded after reset", func() bool {
		return bin.getOrLoadThumb(thumbPath, mygoui.Services{}) != nil
	})

	pool.Remove([]string{assets[0].ID})
	bin.PruneUIState()
	if bin.thumbCache.Len() != 0 {
		t.Fatalf("expected PruneUIState to evict removed asset thumbnail, Len=%d", bin.thumbCache.Len())
	}
}
