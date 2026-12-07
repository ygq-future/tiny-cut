package media

import (
	"errors"
	"runtime"
	"sync"
	"time"
	"unsafe"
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

// DefaultScrubMaxWidth and DefaultScrubMaxHeight bound preview scrub frame dimensions.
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
func (f ScrubFrame) Backing() []byte { return f.backing }

// ScrubDecoder decodes random-access preview frames for local video files.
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
	w, h := evenAtLeast2(srcW), evenAtLeast2(srcH)
	if maxW <= 0 {
		maxW = DefaultScrubMaxWidth
	}
	if maxH <= 0 {
		maxH = DefaultScrubMaxHeight
	}
	if w <= maxW && h <= maxH {
		return w, h
	}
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

type nv12Scratch struct {
	xs, uvXs, ys, uvYs []int
}

var nv12ScratchPool = sync.Pool{
	New: func() any {
		return &nv12Scratch{
			xs:   make([]int, 2048),
			uvXs: make([]int, 1024),
			ys:   make([]int, 2048),
			uvYs: make([]int, 1024),
		}
	},
}

// nv12StripeTask carries parameters for one parallel worker stripe without closure captures.
type nv12StripeTask struct {
	op          uint8 // 0=copy, 1=scale0-exact, 2=scale0-lut, 3=rot180, 4=rot90, 5=rot270
	srcY, srcUV unsafe.Pointer
	dstY, dstUV unsafe.Pointer
	xs, uvXs    unsafe.Pointer
	ys, uvYs    unsafe.Pointer
	srcYStride  int
	srcUVStride int
	offX, offY  int
	uvOffY      int
	visW, visH  int
	uvVisH      int
	preW, preH  int
	uvPreW      int
	uvPreH      int
	outW, outH  int
	step        uintptr
	workers     int
}

var (
	nv12PoolOnce   sync.Once
	nv12Workers    int
	nv12WorkerChs  []chan int
	nv12DispatchMu sync.Mutex
	nv12ActiveTask nv12StripeTask
	nv12ActiveWG   sync.WaitGroup
)

func initNV12Workers() {
	nv12PoolOnce.Do(func() {
		n := min(runtime.GOMAXPROCS(0), 12)
		if n < 2 {
			nv12Workers = 1
			return
		}
		nv12Workers = n
		nv12WorkerChs = make([]chan int, n-1)
		for i := range nv12WorkerChs {
			ch := make(chan int, 1)
			nv12WorkerChs[i] = ch
			go func(c <-chan int) {
				for id := range c {
					nv12ActiveTask.runStripe(id)
					nv12ActiveWG.Done()
				}
			}(ch)
		}
	})
}

func (t *nv12StripeTask) dispatch(parallel bool) {
	if !parallel {
		t.workers = 1
		t.runStripe(0)
		return
	}
	initNV12Workers()
	if nv12Workers <= 1 || !nv12DispatchMu.TryLock() {
		t.workers = 1
		t.runStripe(0)
		return
	}
	nv12ActiveTask = *t
	nv12ActiveTask.workers = nv12Workers
	nv12ActiveWG.Add(nv12Workers - 1)
	for i := 1; i < nv12Workers; i++ {
		nv12WorkerChs[i-1] <- i
	}
	nv12ActiveTask.runStripe(0)
	nv12ActiveWG.Wait()
	nv12DispatchMu.Unlock()
}

func (t *nv12StripeTask) runStripe(id int) {
	stripe := func(total int) (int, int) {
		return (id * total) / t.workers, ((id + 1) * total) / t.workers
	}
	switch t.op {
	case 0: // Fast contiguous or strided unscaled copy
		y0, y1 := stripe(t.visH)
		if t.offX == 0 && t.srcYStride == t.outW {
			n := (y1 - y0) * t.outW
			s := unsafe.Slice((*byte)(unsafe.Add(t.srcY, uintptr((t.offY+y0)*t.srcYStride))), n)
			d := unsafe.Slice((*byte)(unsafe.Add(t.dstY, uintptr(y0*t.outW))), n)
			copy(d, s)
		} else {
			for y := y0; y < y1; y++ {
				s := unsafe.Slice((*byte)(unsafe.Add(t.srcY, uintptr((t.offY+y)*t.srcYStride+t.offX))), t.outW)
				d := unsafe.Slice((*byte)(unsafe.Add(t.dstY, uintptr(y*t.outW))), t.outW)
				copy(d, s)
			}
		}
		cy0, cy1 := stripe(t.uvVisH)
		if t.offX == 0 && t.srcUVStride == t.outW {
			n := (cy1 - cy0) * t.outW
			s := unsafe.Slice((*byte)(unsafe.Add(t.srcUV, uintptr((t.uvOffY+cy0)*t.srcUVStride))), n)
			d := unsafe.Slice((*byte)(unsafe.Add(t.dstUV, uintptr(cy0*t.outW))), n)
			copy(d, s)
		} else {
			for cy := cy0; cy < cy1; cy++ {
				s := unsafe.Slice((*byte)(unsafe.Add(t.srcUV, uintptr((t.uvOffY+cy)*t.srcUVStride+t.offX))), t.outW)
				d := unsafe.Slice((*byte)(unsafe.Add(t.dstUV, uintptr(cy*t.outW))), t.outW)
				copy(d, s)
			}
		}

	case 1: // Rot 0, integer X step (e.g. 4K->720p = 3x, 1080p->540p = 2x)
		step := t.step
		step2, step3, step4 := step*2, step*3, step*4
		y0, y1 := stripe(t.preH)
		for y := y0; y < y1; y++ {
			sRow := unsafe.Add(t.srcY, uintptr((t.offY+(y*t.visH)/t.preH)*t.srcYStride+t.offX))
			dRow := unsafe.Add(t.dstY, uintptr(y*t.outW))
			x, sOff := 0, uintptr(0)
			for ; x+7 < t.preW; x += 8 {
				v0 := uint64(*(*byte)(unsafe.Add(sRow, sOff))) |
					uint64(*(*byte)(unsafe.Add(sRow, sOff+step)))<<8 |
					uint64(*(*byte)(unsafe.Add(sRow, sOff+step2)))<<16 |
					uint64(*(*byte)(unsafe.Add(sRow, sOff+step3)))<<24
				sOff += step4
				v1 := uint64(*(*byte)(unsafe.Add(sRow, sOff))) |
					uint64(*(*byte)(unsafe.Add(sRow, sOff+step)))<<8 |
					uint64(*(*byte)(unsafe.Add(sRow, sOff+step2)))<<16 |
					uint64(*(*byte)(unsafe.Add(sRow, sOff+step3)))<<24
				sOff += step4
				*(*uint64)(unsafe.Add(dRow, x)) = v0 | (v1 << 32)
			}
			for ; x < t.preW; x++ {
				*(*byte)(unsafe.Add(dRow, x)) = *(*byte)(unsafe.Add(sRow, sOff))
				sOff += step
			}
		}
		uvStep := step * 2
		uvStep2, uvStep3, uvStep4 := uvStep*2, uvStep*3, uvStep*4
		cy0, cy1 := stripe(t.uvPreH)
		for cy := cy0; cy < cy1; cy++ {
			sRow := unsafe.Add(t.srcUV, uintptr((t.uvOffY+(cy*t.uvVisH)/t.uvPreH)*t.srcUVStride+t.offX))
			dRow := unsafe.Add(t.dstUV, uintptr(cy*t.outW))
			cx, sOff := 0, uintptr(0)
			for ; cx+3 < t.uvPreW; cx += 4 {
				*(*uint64)(unsafe.Add(dRow, cx*2)) = uint64(*(*uint16)(unsafe.Add(sRow, sOff))) |
					uint64(*(*uint16)(unsafe.Add(sRow, sOff+uvStep)))<<16 |
					uint64(*(*uint16)(unsafe.Add(sRow, sOff+uvStep2)))<<32 |
					uint64(*(*uint16)(unsafe.Add(sRow, sOff+uvStep3)))<<48
				sOff += uvStep4
			}
			for ; cx < t.uvPreW; cx++ {
				*(*uint16)(unsafe.Add(dRow, cx*2)) = *(*uint16)(unsafe.Add(sRow, sOff))
				sOff += uvStep
			}
		}

	case 2: // Rot 0, general LUT
		y0, y1 := stripe(t.preH)
		for y := y0; y < y1; y++ {
			sRow := unsafe.Add(t.srcY, uintptr((t.offY+(y*t.visH)/t.preH)*t.srcYStride))
			dRow := unsafe.Add(t.dstY, uintptr(y*t.outW))
			for x := range t.preW {
				sx := *(*int)(unsafe.Add(t.xs, uintptr(x)*unsafe.Sizeof(int(0))))
				*(*byte)(unsafe.Add(dRow, x)) = *(*byte)(unsafe.Add(sRow, sx))
			}
		}
		cy0, cy1 := stripe(t.uvPreH)
		for cy := cy0; cy < cy1; cy++ {
			sRow := unsafe.Add(t.srcUV, uintptr((t.uvOffY+(cy*t.uvVisH)/t.uvPreH)*t.srcUVStride))
			dRow := unsafe.Add(t.dstUV, uintptr(cy*t.outW))
			for cx := range t.uvPreW {
				sx := *(*int)(unsafe.Add(t.uvXs, uintptr(cx)*unsafe.Sizeof(int(0))))
				*(*uint16)(unsafe.Add(dRow, cx*2)) = *(*uint16)(unsafe.Add(sRow, sx))
			}
		}

	case 3: // Rot 180
		y0, y1 := stripe(t.preH)
		for y := y0; y < y1; y++ {
			sRow := unsafe.Add(t.srcY, uintptr((t.offY+(y*t.visH)/t.preH)*t.srcYStride))
			dRow := unsafe.Add(t.dstY, uintptr((t.preH-1-y)*t.outW))
			for x := range t.preW {
				sx := *(*int)(unsafe.Add(t.xs, uintptr(x)*unsafe.Sizeof(int(0))))
				*(*byte)(unsafe.Add(dRow, t.preW-1-x)) = *(*byte)(unsafe.Add(sRow, sx))
			}
		}
		cy0, cy1 := stripe(t.uvPreH)
		for cy := cy0; cy < cy1; cy++ {
			sRow := unsafe.Add(t.srcUV, uintptr((t.uvOffY+(cy*t.uvVisH)/t.uvPreH)*t.srcUVStride))
			dRow := unsafe.Add(t.dstUV, uintptr((t.uvPreH-1-cy)*t.outW))
			for cx := range t.uvPreW {
				sx := *(*int)(unsafe.Add(t.uvXs, uintptr(cx)*unsafe.Sizeof(int(0))))
				*(*uint16)(unsafe.Add(dRow, (t.uvPreW-1-cx)*2)) = *(*uint16)(unsafe.Add(sRow, sx))
			}
		}

	case 4, 5: // Rot 90 (op=4) or Rot 270 (op=5)
		rot90 := t.op == 4
		dy0, dy1 := stripe(t.outH)
		for dy := dy0; dy < dy1; dy++ {
			x := dy
			if !rot90 {
				x = t.preW - 1 - dy
			}
			sx := *(*int)(unsafe.Add(t.xs, uintptr(x)*unsafe.Sizeof(int(0))))
			dRow := unsafe.Add(t.dstY, uintptr(dy*t.outW))
			if rot90 {
				for dx := range t.outW {
					yOff := *(*int)(unsafe.Add(t.ys, uintptr(t.outW-1-dx)*unsafe.Sizeof(int(0))))
					*(*byte)(unsafe.Add(dRow, dx)) = *(*byte)(unsafe.Add(t.srcY, yOff+sx))
				}
			} else {
				for dx := range t.outW {
					yOff := *(*int)(unsafe.Add(t.ys, uintptr(dx)*unsafe.Sizeof(int(0))))
					*(*byte)(unsafe.Add(dRow, dx)) = *(*byte)(unsafe.Add(t.srcY, yOff+sx))
				}
			}
		}
		uvOutH, uvOutW := t.outH/2, t.outW/2
		dcy0, dcy1 := stripe(uvOutH)
		for dcy := dcy0; dcy < dcy1; dcy++ {
			cx := dcy
			if !rot90 {
				cx = t.uvPreW - 1 - dcy
			}
			sx := *(*int)(unsafe.Add(t.uvXs, uintptr(cx)*unsafe.Sizeof(int(0))))
			dRow := unsafe.Add(t.dstUV, uintptr(dcy*t.outW))
			if rot90 {
				for dcx := range uvOutW {
					yOff := *(*int)(unsafe.Add(t.uvYs, uintptr(uvOutW-1-dcx)*unsafe.Sizeof(int(0))))
					*(*uint16)(unsafe.Add(dRow, dcx*2)) = *(*uint16)(unsafe.Add(t.srcUV, yOff+sx))
				}
			} else {
				for dcx := range uvOutW {
					yOff := *(*int)(unsafe.Add(t.uvYs, uintptr(dcx)*unsafe.Sizeof(int(0))))
					*(*uint16)(unsafe.Add(dRow, dcx*2)) = *(*uint16)(unsafe.Add(t.srcUV, yOff+sx))
				}
			}
		}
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
	offX, offY = max(offX&^1, 0), max(offY&^1, 0)
	visW, visH = evenAtLeast2(visW), evenAtLeast2(visH)
	uvOffY, uvVisH := offY/2, visH/2
	if len(srcY) < (offY+visH-1)*srcYStride+offX+visW || len(srcUV) < (uvOffY+uvVisH-1)*srcUVStride+offX+visW {
		return 0, 0, nil, nil, dst, false
	}

	rot := NormalizeScrubRotation(rotation)
	preW, preH := ComputeScrubDimensions(visW, visH, maxW, maxH)
	if rot == 90 || rot == 270 {
		rotW, rotH := ComputeScrubDimensions(visH, visW, maxW, maxH)
		preW, preH = rotH, rotW
		outW, outH = preH, preW
	} else {
		outW, outH = preW, preH
	}

	ySize := outW * outH
	uvSize := outW * (outH / 2)
	total := ySize + uvSize
	if cap(dst) < total {
		dst = make([]byte, total)
	}
	backing = dst[:total]
	yPlane, uvPlane = backing[:ySize], backing[ySize:total]

	// Fast path: unrotated, unscaled (0 allocations).
	if rot == 0 && preW == visW && preH == visH {
		if ySize >= 256*1024 {
			var task nv12StripeTask
			task.op = 0
			task.srcY = unsafe.Pointer(unsafe.SliceData(srcY))
			task.srcUV = unsafe.Pointer(unsafe.SliceData(srcUV))
			task.dstY = unsafe.Pointer(unsafe.SliceData(yPlane))
			task.dstUV = unsafe.Pointer(unsafe.SliceData(uvPlane))
			task.srcYStride, task.srcUVStride = srcYStride, srcUVStride
			task.offX, task.offY, task.uvOffY = offX, offY, uvOffY
			task.visH, task.uvVisH, task.outW = visH, uvVisH, outW
			task.dispatch(true)
			return outW, outH, yPlane, uvPlane, backing, true
		}
		if offX == 0 && srcYStride == outW {
			copy(yPlane, srcY[offY*srcYStride:offY*srcYStride+ySize])
		} else {
			for y := range visH {
				s := (offY+y)*srcYStride + offX
				copy(yPlane[y*outW:y*outW+outW], srcY[s:s+outW])
			}
		}
		if offX == 0 && srcUVStride == outW {
			copy(uvPlane, srcUV[uvOffY*srcUVStride:uvOffY*srcUVStride+uvSize])
		} else {
			for y := range uvVisH {
				s := (uvOffY+y)*srcUVStride + offX
				copy(uvPlane[y*outW:y*outW+outW], srcUV[s:s+outW])
			}
		}
		return outW, outH, yPlane, uvPlane, backing, true
	}

	return packNV12Transform(srcY, srcUV, yPlane, uvPlane, backing, srcYStride, srcUVStride, offX, offY, uvOffY, visW, visH, uvVisH, preW, preH, outW, outH, rot)
}

// packNV12Transform handles scaling and rotation on a separate stack frame so the fast copy path stays zero-alloc.
func packNV12Transform(
	srcY, srcUV, yPlane, uvPlane, backing []byte,
	srcYStride, srcUVStride, offX, offY, uvOffY, visW, visH, uvVisH, preW, preH, outW, outH, rot int,
) (int, int, []byte, []byte, []byte, bool) {
	sc := nv12ScratchPool.Get().(*nv12Scratch)
	defer nv12ScratchPool.Put(sc)

	uvPreW, uvPreH, uvVisW := preW/2, preH/2, visW/2
	var task nv12StripeTask
	task.srcY = unsafe.Pointer(unsafe.SliceData(srcY))
	task.srcUV = unsafe.Pointer(unsafe.SliceData(srcUV))
	task.dstY = unsafe.Pointer(unsafe.SliceData(yPlane))
	task.dstUV = unsafe.Pointer(unsafe.SliceData(uvPlane))
	task.srcYStride, task.srcUVStride = srcYStride, srcUVStride
	task.offX, task.offY, task.uvOffY = offX, offY, uvOffY
	task.visW, task.visH, task.uvVisH = visW, visH, uvVisH
	task.preW, task.preH, task.uvPreW, task.uvPreH = preW, preH, uvPreW, uvPreH
	task.outW, task.outH = outW, outH

	if rot == 0 && visW%preW == 0 {
		task.op = 1
		task.step = uintptr(visW / preW)
	} else {
		if cap(sc.xs) < preW {
			sc.xs = make([]int, preW)
		}
		if cap(sc.uvXs) < uvPreW {
			sc.uvXs = make([]int, uvPreW)
		}
		srcXs, srcUVXs := sc.xs[:preW], sc.uvXs[:uvPreW]
		for x := range preW {
			srcXs[x] = offX + (x*visW)/preW
		}
		for cx := range uvPreW {
			srcUVXs[cx] = offX + ((cx*uvVisW)/uvPreW)*2
		}
		task.xs = unsafe.Pointer(unsafe.SliceData(srcXs))
		task.uvXs = unsafe.Pointer(unsafe.SliceData(srcUVXs))
		switch rot {
		case 0:
			task.op = 2
		case 180:
			task.op = 3
		default:
			if cap(sc.ys) < preH {
				sc.ys = make([]int, preH)
			}
			if cap(sc.uvYs) < uvPreH {
				sc.uvYs = make([]int, uvPreH)
			}
			srcYs, srcUVYs := sc.ys[:preH], sc.uvYs[:uvPreH]
			for y := range preH {
				srcYs[y] = (offY + (y*visH)/preH) * srcYStride
			}
			for cy := range uvPreH {
				srcUVYs[cy] = (uvOffY + (cy*uvVisH)/uvPreH) * srcUVStride
			}
			task.ys = unsafe.Pointer(unsafe.SliceData(srcYs))
			task.uvYs = unsafe.Pointer(unsafe.SliceData(srcUVYs))
			if rot == 90 {
				task.op = 4
			} else {
				task.op = 5
			}
		}
	}

	task.dispatch(outW*outH >= 128*1024)
	return outW, outH, yPlane, uvPlane, backing, true
}

func absScrubDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
