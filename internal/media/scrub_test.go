package media

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func TestComputeScrubDimensions(t *testing.T) {
	cases := []struct {
		name         string
		srcW, srcH   int
		maxW, maxH   int
		wantW, wantH int
	}{
		{"4K to 720p", 3840, 2160, 1280, 720, 1280, 720},
		{"1080p to 720p", 1920, 1080, 1280, 720, 1280, 720},
		{"portrait 1080x1920 to max 1280x720", 1080, 1920, 1280, 720, 404, 720},
		{"never upscales 640x360", 640, 360, 1280, 720, 640, 360},
		{"odd source rounds down to even", 641, 361, 1280, 720, 640, 360},
		{"invalid zero", 0, 1080, 1280, 720, 0, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotW, gotH := ComputeScrubDimensions(tc.srcW, tc.srcH, tc.maxW, tc.maxH)
			if gotW != tc.wantW || gotH != tc.wantH {
				t.Fatalf("ComputeScrubDimensions(%d,%d,%d,%d) = %dx%d, want %dx%d",
					tc.srcW, tc.srcH, tc.maxW, tc.maxH, gotW, gotH, tc.wantW, tc.wantH)
			}
			if gotW%2 != 0 || gotH%2 != 0 {
				t.Fatalf("dimensions must be even, got %dx%d", gotW, gotH)
			}
		})
	}
}

func TestPackNV12_FastCopyDownscaleAndRotation(t *testing.T) {
	// 4x4 NV12 with stride=6 (2 bytes padding per row) and distinct Y/UV values.
	stride := 6
	srcY := make([]byte, stride*4)
	for y := range 4 {
		for x := range 4 {
			srcY[y*stride+x] = byte(10 + y*10 + x)
		}
	}
	srcUV := make([]byte, stride*2)
	for cy := range 2 {
		for cx := range 2 {
			srcUV[cy*stride+cx*2] = byte(100 + cy*10 + cx)
			srcUV[cy*stride+cx*2+1] = byte(200 + cy*10 + cx)
		}
	}

	// 1. Fast path (no scale, no rotation) reuses preallocated buffer.
	reuse := make([]byte, 0, 64)
	w, h, yP, uvP, backing, ok := PackNV12(reuse, srcY, srcUV, stride, stride, 0, 0, 4, 4, 1280, 720, 0)
	if !ok || w != 4 || h != 4 {
		t.Fatalf("expected 4x4 packed NV12, ok=%v %dx%d", ok, w, h)
	}
	if len(yP) != 16 || len(uvP) != 8 || len(backing) != 24 {
		t.Fatalf("unexpected plane sizes y=%d uv=%d backing=%d", len(yP), len(uvP), len(backing))
	}
	if yP[0] != 10 || yP[3] != 13 || yP[12] != 40 || yP[15] != 43 {
		t.Fatalf("unexpected Y values: %v", yP)
	}
	if uvP[0] != 100 || uvP[1] != 200 || uvP[6] != 111 || uvP[7] != 211 {
		t.Fatalf("unexpected UV values: %v", uvP)
	}

	// 2. 90-degree clockwise rotation on 4x2 -> becomes 2x4.
	w90, h90, y90, uv90, _, ok := PackNV12(backing, srcY, srcUV, stride, stride, 0, 0, 4, 2, 1280, 720, 90)
	if !ok || w90 != 2 || h90 != 4 {
		t.Fatalf("expected 2x4 rotated NV12, ok=%v %dx%d", ok, w90, h90)
	}
	// Top-left (0,0) had Y=10 -> rotates to (h-1-0, 0) = (1, 0).
	// Bottom-left (0,1) had Y=20 -> rotates to (h-1-1, 0) = (0, 0).
	if y90[0] != 20 || y90[1] != 10 {
		t.Fatalf("unexpected rotated Y top row: got (%d,%d), want (20,10)", y90[0], y90[1])
	}
	if len(uv90) != 2*2 {
		t.Fatalf("unexpected rotated UV length %d", len(uv90))
	}

	// 3. Downscale 4x4 -> 2x2.
	wd, hd, yd, uvd, _, ok := PackNV12(nil, srcY, srcUV, stride, stride, 0, 0, 4, 4, 2, 2, 0)
	if !ok || wd != 2 || hd != 2 || len(yd) != 4 || len(uvd) != 2 {
		t.Fatalf("expected 2x2 downscaled NV12, ok=%v %dx%d y=%d uv=%d", ok, wd, hd, len(yd), len(uvd))
	}
}

func TestMFScrubDecoder_RealVideoFastExactAndCancel(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Media Foundation scrub decoder is Windows-only")
	}
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not found on PATH; skipping real video scrub test")
	}

	dir := t.TempDir()
	vidA := filepath.Join(dir, "long_gop_1080p.mp4")
	vidB := filepath.Join(dir, "second_clip.mp4")

	// Generate a 4-second 1080p 30fps H.264 MP4 with 2-second GOP (keyframe at 0s and 2s).
	genVideo := func(out string, color string) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, ffmpegPath,
			"-hide_banner", "-loglevel", "error", "-y",
			"-f", "lavfi", "-i", "testsrc2=size=1920x1080:rate=30:duration=4",
			"-vf", "drawbox=x=0:y=0:w=100:h=100:color="+color+":t=fill",
			"-c:v", "libx264", "-preset", "ultrafast", "-g", "60", "-keyint_min", "60", "-sc_threshold", "0",
			"-pix_fmt", "yuv420p", "-movflags", "+faststart",
			out,
		)
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("generate test video %s failed: %v (%s)", out, err, stderr.String())
		}
	}
	genVideo(vidA, "red")
	genVideo(vidB, "blue")

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	dec := NewScrubDecoder()
	if dec == nil {
		t.Fatal("expected non-nil NewScrubDecoder on Windows")
	}
	defer dec.Close()

	// 1. Fast scrub to 1.5s -> should decode quickly (keyframe) and downscale 1920x1080 -> 1280x720.
	tStart := time.Now()
	f1, err := dec.DecodeFrame(ScrubDecodeRequest{
		Path:      vidA,
		Target:    1500 * time.Millisecond,
		Mode:      ScrubFast,
		MaxWidth:  1280,
		MaxHeight: 720,
	})
	fastDur := time.Since(tStart)
	if err != nil {
		t.Fatalf("fast scrub decode failed: %v", err)
	}
	if f1.Width != 1280 || f1.Height != 720 {
		t.Fatalf("expected 1280x720 scaled scrub frame, got %dx%d", f1.Width, f1.Height)
	}
	if len(f1.Y) != 1280*720 || len(f1.UV) != 1280*360 {
		t.Fatalf("unexpected NV12 plane lengths y=%d uv=%d", len(f1.Y), len(f1.UV))
	}
	t.Logf("1080p->720p fast scrub decode: pts=%v exact=%v elapsed=%v", f1.Timestamp, f1.Exact, fastDur)

	// 2. Exact scrub to 2.5s -> should land within 50ms of 2.5s and reuse backing buffer.
	tExact := time.Now()
	f2, err := dec.DecodeFrame(ScrubDecodeRequest{
		Path:      vidA,
		Target:    2500 * time.Millisecond,
		Mode:      ScrubExact,
		MaxWidth:  1280,
		MaxHeight: 720,
		Buf:       f1.Backing(),
	})
	exactDur := time.Since(tExact)
	if err != nil {
		t.Fatalf("exact scrub decode failed: %v", err)
	}
	if !f2.Exact || absScrubDuration(f2.Timestamp-2500*time.Millisecond) > 50*time.Millisecond {
		t.Fatalf("expected exact frame near 2.5s, got pts=%v exact=%v", f2.Timestamp, f2.Exact)
	}
	t.Logf("1080p->720p exact scrub decode: pts=%v exact=%v elapsed=%v", f2.Timestamp, f2.Exact, exactDur)

	// 3. Forward sequential fast scrub (2.5s -> 2.7s) steps forward without resetting to keyframe.
	f3, err := dec.DecodeFrame(ScrubDecodeRequest{
		Path:      vidA,
		Target:    2700 * time.Millisecond,
		Mode:      ScrubFast,
		MaxWidth:  1280,
		MaxHeight: 720,
		Buf:       f2.Backing(),
	})
	if err != nil {
		t.Fatalf("forward fast scrub failed: %v", err)
	}
	if f3.Timestamp < 2600*time.Millisecond {
		t.Fatalf("expected forward fast scrub to step near 2.7s, got %v", f3.Timestamp)
	}

	// 4. Cross-clip scrub to vidB and back to vidA (LRU reader cache) + Evict releases file handle.
	fB, err := dec.DecodeFrame(ScrubDecodeRequest{
		Path:      vidB,
		Target:    1000 * time.Millisecond,
		Mode:      ScrubFast,
		MaxWidth:  1280,
		MaxHeight: 720,
		Buf:       f3.Backing(),
	})
	if err != nil {
		t.Fatalf("second clip scrub failed: %v", err)
	}
	if fB.Width != 1280 || fB.Height != 720 {
		t.Fatalf("expected 1280x720 from second clip, got %dx%d", fB.Width, fB.Height)
	}

	// 5. Cooperative cancellation during exact walk.
	var calls atomic.Int32
	_, err = dec.DecodeFrame(ScrubDecodeRequest{
		Path:      vidA,
		Target:    1800 * time.Millisecond,
		Mode:      ScrubExact,
		MaxWidth:  1280,
		MaxHeight: 720,
		ShouldCancel: func() bool {
			return calls.Add(1) > 1
		},
	})
	if !errors.Is(err, ErrScrubCanceled) {
		t.Fatalf("expected ErrScrubCanceled on preempted exact walk, got %v", err)
	}

	// 6. Evict releases file lock on Windows so file can be removed cleanly.
	dec.Evict(vidB)
	if err := os.Remove(vidB); err != nil {
		t.Fatalf("expected Evict to release Windows file handle on vidB: %v", err)
	}
}
