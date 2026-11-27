package media

import (
	"errors"
	"time"
)

// ErrScrubCanceled is returned when an in-flight scrub decode is preempted by a newer scrub target.
var ErrScrubCanceled = errors.New("scrub decode canceled")

// ErrScrubUnsupported is returned on platforms without a native scrub frame decoder.
var ErrScrubUnsupported = errors.New("native scrub decoder unavailable")

// ScrubMode controls the speed-vs-accuracy trade-off for a preview scrub decode request.
type ScrubMode uint8

const (
	// ScrubFast favors minimal latency during active pointer drags by decoding the nearest
	// keyframe on jumps/rewinds and stepping sequentially on short forward drags.
	ScrubFast ScrubMode = iota
	// ScrubExact decodes forward up to the exact target timestamp when dragging settles or finishes.
	ScrubExact
)

// ScrubColorMatrix identifies the YCbCr-to-RGB color matrix of a decoded NV12 ScrubFrame.
type ScrubColorMatrix uint8

const (
	ScrubMatrixBT601 ScrubColorMatrix = iota
	ScrubMatrixBT709
	ScrubMatrixBT2020
)

// DefaultScrubMaxWidth and DefaultScrubMaxHeight bound preview scrub frame dimensions
// so 4K/1080p footage decodes and uploads at preview scale with minimal GPU/memory load.
const (
	DefaultScrubMaxWidth  = 1280
	DefaultScrubMaxHeight = 720
)

// ScrubDecodeRequest configures a single random-access scrub frame decode.
type ScrubDecodeRequest struct {
	Path         string
	Target       time.Duration
	Mode         ScrubMode
	MaxWidth     int
	MaxHeight    int
	Buf          []byte
	ShouldCancel func() bool
}

// ScrubFrame holds a tightly-packed NV12 preview frame ready for GPU YUV upload.
type ScrubFrame struct {
	Path      string
	Timestamp time.Duration
	Width     int
	Height    int
	Y         []byte
	UV        []byte
	YStride   int
	UVStride  int
	Matrix    ScrubColorMatrix
	FullRange bool
	Exact     bool
	backing   []byte
}

// Backing returns the underlying contiguous buffer for buffer-ring recycling.
func (f ScrubFrame) Backing() []byte {
	return f.backing
}

// ScrubDecoder decodes random-access preview frames for local video files.
// Implementations are designed to be driven sequentially from a single worker goroutine.
type ScrubDecoder interface {
	DecodeFrame(req ScrubDecodeRequest) (ScrubFrame, error)
	Evict(path string)
	Close()
}

// ComputeScrubDimensions returns even preview dimensions fitting (srcW, srcH) within
// (maxW, maxH) while preserving aspect ratio and never upscaling.
func ComputeScrubDimensions(srcW, srcH, maxW, maxH int) (dstW, dstH int) {
	if srcW <= 0 || srcH <= 0 {
		return 0, 0
	}
	w := evenAtLeast2(srcW)
	h := evenAtLeast2(srcH)
	if maxW <= 0 {
		maxW = DefaultScrubMaxWidth
	}
	if maxH <= 0 {
		maxH = DefaultScrubMaxHeight
	}
	if w <= maxW && h <= maxH {
		return w, h
	}
	// Scale using integer cross-multiplication to preserve aspect ratio cleanly.
	if int64(w)*int64(maxH) >= int64(maxW)*int64(h) {
		dstW = evenAtLeast2(maxW)
		dstH = evenAtLeast2(int(int64(h) * int64(dstW) / int64(w)))
	} else {
		dstH = evenAtLeast2(maxH)
		dstW = evenAtLeast2(int(int64(w) * int64(dstH) / int64(h)))
	}
	return dstW, dstH
}

func evenAtLeast2(v int) int {
	if v <= 2 {
		return 2
	}
	return v &^ 1
}

// NormalizeScrubRotation normalizes a clockwise rotation angle in degrees to 0, 90, 180, or 270.
func NormalizeScrubRotation(deg int) int {
	deg %= 360
	if deg < 0 {
		deg += 360
	}
	switch {
	case deg >= 45 && deg < 135:
		return 90
	case deg >= 135 && deg < 225:
		return 180
	case deg >= 225 && deg < 315:
		return 270
	default:
		return 0
	}
}

// PackNV12 extracts the visible NV12 rectangle (offX, offY, visW, visH) from srcY/srcUV,
// optionally downscaling to fit (maxW, maxH) and applying clockwise rotation (0/90/180/270),
// and writes tightly-packed NV12 planes into a reusable backing buffer derived from dst.
func PackNV12(
	dst []byte,
	srcY, srcUV []byte,
	srcYStride, srcUVStride int,
	offX, offY, visW, visH int,
	maxW, maxH int,
	rotation int,
) (outW, outH int, yPlane, uvPlane, backing []byte, ok bool) {
	if visW < 2 || visH < 2 || srcYStride <= 0 || srcUVStride <= 0 {
		return 0, 0, nil, nil, dst, false
	}
	offX = max(offX&^1, 0)
	offY = max(offY&^1, 0)
	visW = evenAtLeast2(visW)
	visH = evenAtLeast2(visH)

	if len(srcY) < (offY+visH-1)*srcYStride+offX+visW {
		return 0, 0, nil, nil, dst, false
	}
	uvOffY := offY / 2
	uvVisH := visH / 2
	if len(srcUV) < (uvOffY+uvVisH-1)*srcUVStride+offX+visW {
		return 0, 0, nil, nil, dst, false
	}

	rot := NormalizeScrubRotation(rotation)
	preW, preH := ComputeScrubDimensions(visW, visH, maxW, maxH)
	if rot == 90 || rot == 270 {
		// Fit rotated dimensions against maxW/maxH as well.
		rotW, rotH := ComputeScrubDimensions(visH, visW, maxW, maxH)
		preW, preH = rotH, rotW
	}

	outW, outH = preW, preH
	if rot == 90 || rot == 270 {
		outW, outH = preH, preW
	}

	ySize := outW * outH
	uvSize := outW * (outH / 2)
	total := ySize + uvSize
	if cap(dst) < total {
		dst = make([]byte, total)
	}
	backing = dst[:total]
	yPlane = backing[:ySize]
	uvPlane = backing[ySize:total]

	// Fast path: no rotation and no scaling (common case when MF video processor scaled inline).
	if rot == 0 && preW == visW && preH == visH {
		for y := range visH {
			srcOff := (offY+y)*srcYStride + offX
			copy(yPlane[y*outW:y*outW+outW], srcY[srcOff:srcOff+outW])
		}
		for y := range uvVisH {
			srcOff := (uvOffY+y)*srcUVStride + offX
			copy(uvPlane[y*outW:y*outW+outW], srcUV[srcOff:srcOff+outW])
		}
		return outW, outH, yPlane, uvPlane, backing, true
	}

	// General nearest-pair downscale + optional 90/180/270 clockwise rotation.
	// Precompute X lookup tables to keep per-pixel work tight in pure Go.
	srcXs := make([]int, preW)
	for x := range preW {
		srcXs[x] = offX + (x*visW)/preW
	}
	uvPreW := preW / 2
	uvPreH := preH / 2
	srcUVXs := make([]int, uvPreW)
	for cx := range uvPreW {
		srcUVXs[cx] = offX + ((cx*(visW/2))/uvPreW)*2
	}

	for y := range preH {
		sy := offY + (y*visH)/preH
		yRow := srcY[sy*srcYStride:]
		for x := range preW {
			val := yRow[srcXs[x]]
			dx, dy := rotateCoord(x, y, preW, preH, rot)
			yPlane[dy*outW+dx] = val
		}
	}

	outChromaW := outW / 2
	for cy := range uvPreH {
		scy := uvOffY + (cy*uvVisH)/uvPreH
		uvRow := srcUV[scy*srcUVStride:]
		for cx := range uvPreW {
			sx := srcUVXs[cx]
			uVal := uvRow[sx]
			vVal := uvRow[sx+1]
			dcx, dcy := rotateCoord(cx, cy, uvPreW, uvPreH, rot)
			dstIdx := dcy*outW + dcx*2
			if dcx < outChromaW {
				uvPlane[dstIdx] = uVal
				uvPlane[dstIdx+1] = vVal
			}
		}
	}

	return outW, outH, yPlane, uvPlane, backing, true
}

func rotateCoord(x, y, w, h, rot int) (dx, dy int) {
	switch rot {
	case 90:
		return h - 1 - y, x
	case 180:
		return w - 1 - x, h - 1 - y
	case 270:
		return y, w - 1 - x
	default:
		return x, y
	}
}

func absScrubDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
