//go:build windows && (amd64 || arm64)

package media

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	scrubMaxCachedReaders     = 3
	scrubForwardFastWindow    = 600 * time.Millisecond
	scrubForwardFastMaxFrames = 16
	scrubForwardExactWindow   = 400 * time.Millisecond
	scrubExactMaxFrames       = 240
	scrubExactMaxWall         = 600 * time.Millisecond
	scrubFrameTolerance       = 16 * time.Millisecond
	scrubEndFallbackStepHNS   = 5_000_000 // 500ms in 100ns Media Foundation ticks
)

type mfGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

// propVariantI8 matches Windows x64 PROPVARIANT for VT_I8 (24 bytes).
type propVariantI8 struct {
	vt        uint16
	reserved1 uint16
	reserved2 uint16
	reserved3 uint16
	val       int64
	pad       uint64
}

// mfVideoArea matches Windows MFVideoArea (16 bytes).
type mfVideoArea struct {
	offsetXFract uint16
	offsetXValue int16
	offsetYFract uint16
	offsetYValue int16
	width        int32
	height       int32
}

var (
	mfScrubOnce sync.Once
	mfScrubErr  error

	mfScrubSysDirOnce sync.Once
	mfScrubSysDir     string

	dllMFPlat      *syscall.LazyDLL
	dllMFReadWrite *syscall.LazyDLL
	dllOle32       *syscall.LazyDLL

	procMFScrubStartup          *syscall.LazyProc
	procMFScrubCreateAttributes *syscall.LazyProc
	procMFScrubCreateMediaType  *syscall.LazyProc
	procMFScrubCreateReaderURL  *syscall.LazyProc
	procMFScrubCoInitializeEx   *syscall.LazyProc
	procMFScrubCoUninitialize   *syscall.LazyProc
	procMFScrubGetSystemDirW    = syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemDirectoryW")

	guidNull = mfGUID{}

	// Verified against Windows SDK 10.0.26100.0 (mfapi.h / mfreadwrite.h / mfobjects.h).
	guidMFMediaTypeVideo  = mfGUID{0x73646976, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	guidMFVideoFormatNV12 = mfGUID{0x3231564e, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}

	guidMFMTMajorType              = mfGUID{0x48eba18e, 0xf8c9, 0x4687, [8]byte{0xbf, 0x11, 0x0a, 0x74, 0xc9, 0xf9, 0x6a, 0x8f}}
	guidMFMTSubtype                = mfGUID{0xf7e34c9a, 0x42e8, 0x4714, [8]byte{0xb7, 0x4b, 0xcb, 0x29, 0xd7, 0x2c, 0x35, 0xe5}}
	guidMFMTFrameSize              = mfGUID{0x1652c33d, 0xd6b2, 0x4012, [8]byte{0xb8, 0x34, 0x72, 0x03, 0x08, 0x49, 0xa3, 0x7d}}
	guidMFMTDefaultStride          = mfGUID{0x644b4e48, 0x1e02, 0x4516, [8]byte{0xb0, 0xeb, 0xc0, 0x1c, 0xa9, 0xd4, 0x9a, 0xc6}}
	guidMFMTYUVMatrix              = mfGUID{0x3e23d450, 0x2c75, 0x4d25, [8]byte{0xa0, 0x0e, 0xb9, 0x16, 0x70, 0xd1, 0x23, 0x27}}
	guidMFMTVideoNominalRange      = mfGUID{0xc21b8ee5, 0xb956, 0x4071, [8]byte{0x8d, 0xaf, 0x32, 0x5e, 0xdf, 0x5c, 0xab, 0x11}}
	guidMFMTMinimumDisplayAperture = mfGUID{0xd7388766, 0x18fe, 0x48c6, [8]byte{0xa1, 0x77, 0xee, 0x89, 0x48, 0x67, 0xc8, 0xc4}}
	guidMFMTVideoRotation          = mfGUID{0xc380465d, 0x2271, 0x428c, [8]byte{0x9b, 0x83, 0xec, 0xea, 0x3b, 0x4a, 0x85, 0xc1}}
	guidMFLowLatency               = mfGUID{0x9c27891a, 0xed7a, 0x40e1, [8]byte{0x88, 0xe8, 0xb2, 0x27, 0x27, 0xa0, 0x24, 0xee}}
)

// COM vtable slot indices verified against Windows SDK 10.0.26100.0.
const (
	vtRelease = 2

	// IMFAttributes / IMFMediaType
	vtAttrGetUINT32 = 7
	vtAttrGetUINT64 = 8
	vtAttrGetBlob   = 15
	vtAttrSetUINT32 = 21
	vtAttrSetGUID   = 24

	// IMFSourceReader
	vtReaderSetStreamSelection  = 4
	vtReaderGetNativeMediaType  = 5
	vtReaderGetCurrentMediaType = 6
	vtReaderSetCurrentMediaType = 7
	vtReaderSetCurrentPosition  = 8
	vtReaderReadSample          = 9

	// IMFSample
	vtSampleConvertToContiguousBuffer = 41

	// IMFMediaBuffer
	vtBufferLock   = 3
	vtBufferUnlock = 4

	// IMFSourceReader constants
	mfReaderAllStreams        = uintptr(0xfffffffe)
	mfReaderFirstVideoStream  = uintptr(0xfffffffc)
	mfReaderFlagError         = uint32(0x1)
	mfReaderFlagEndOfStream   = uint32(0x2)
	mfReaderFlagCurTypeChange = uint32(0x20)

	vtI8 = uint16(20)
)

func mfSystemDir() string {
	mfScrubSysDirOnce.Do(func() {
		buf := make([]uint16, 260)
		n, _, _ := procMFScrubGetSystemDirW.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n == 0 || int(n) > len(buf) {
			mfScrubSysDir = `C:\Windows\System32`
			return
		}
		mfScrubSysDir = syscall.UTF16ToString(buf[:n])
	})
	return mfScrubSysDir
}

func loadMFScrub() error {
	mfScrubOnce.Do(func() {
		sysDir := mfSystemDir()
		dllMFPlat = syscall.NewLazyDLL(sysDir + `\mfplat.dll`)
		dllMFReadWrite = syscall.NewLazyDLL(sysDir + `\mfreadwrite.dll`)
		dllOle32 = syscall.NewLazyDLL(sysDir + `\ole32.dll`)

		procMFScrubStartup = dllMFPlat.NewProc("MFStartup")
		procMFScrubCreateAttributes = dllMFPlat.NewProc("MFCreateAttributes")
		procMFScrubCreateMediaType = dllMFPlat.NewProc("MFCreateMediaType")
		procMFScrubCreateReaderURL = dllMFReadWrite.NewProc("MFCreateSourceReaderFromURL")
		procMFScrubCoInitializeEx = dllOle32.NewProc("CoInitializeEx")
		procMFScrubCoUninitialize = dllOle32.NewProc("CoUninitialize")

		for _, p := range []*syscall.LazyProc{
			procMFScrubStartup,
			procMFScrubCreateAttributes,
			procMFScrubCreateMediaType,
			procMFScrubCreateReaderURL,
			procMFScrubCoInitializeEx,
			procMFScrubCoUninitialize,
		} {
			if err := p.Find(); err != nil {
				mfScrubErr = fmt.Errorf("%w: %w", ErrScrubUnsupported, err)
				return
			}
		}

		const mfVersion = 0x00020070
		const mfStartupFull = 0
		if hr, _, _ := procMFScrubStartup.Call(mfVersion, mfStartupFull); mfFailed(hr) {
			mfScrubErr = fmt.Errorf("%w: MFStartup %#x", ErrScrubUnsupported, uint32(hr))
			return
		}
	})
	return mfScrubErr
}

func mfFailed(hr uintptr) bool {
	return int32(uint32(hr)) < 0
}

//go:uintptrescapes
func mfCall(obj uintptr, slot int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(*(*unsafe.Pointer)(unsafe.Pointer(&obj)))
	fn := *(*uintptr)(*(*unsafe.Pointer)(unsafe.Pointer(&vtbl)))
	if slot > 0 {
		addr := vtbl + uintptr(slot)*unsafe.Sizeof(uintptr(0))
		fn = *(*uintptr)(*(*unsafe.Pointer)(unsafe.Pointer(&addr)))
	}
	a := make([]uintptr, 0, len(args)+1)
	a = append(a, obj)
	a = append(a, args...)
	r1, _, _ := syscall.SyscallN(fn, a...)
	return r1
}

func mfRelease(p *uintptr) {
	if *p != 0 {
		mfCall(*p, vtRelease)
		*p = 0
	}
}

type mfScrubReader struct {
	key    string
	path   string
	reader uintptr

	bufW, bufH int
	offX, offY int
	visW, visH int
	stride     int
	rotation   int
	matrix     ScrubColorMatrix
	fullRange  bool

	hasLastPTS bool
	lastPTS    time.Duration
	lastEOF    bool
	lastUsed   uint64
}

func (r *mfScrubReader) close() {
	mfRelease(&r.reader)
	r.hasLastPTS = false
	r.lastPTS = 0
	r.lastEOF = false
}

type mfScrubDecoder struct {
	maxReaders int
	readers    map[string]*mfScrubReader
	useSeq     uint64
	comInited  bool
	closed     bool
}

// NewScrubDecoder constructs a Windows Media Foundation IMFSourceReader scrub decoder
// with a bounded LRU cache of open readers and preview-scaled NV12 output.
func NewScrubDecoder() ScrubDecoder {
	return &mfScrubDecoder{
		maxReaders: scrubMaxCachedReaders,
		readers:    make(map[string]*mfScrubReader),
	}
}

func (d *mfScrubDecoder) ensureInit() error {
	if err := loadMFScrub(); err != nil {
		return err
	}
	if !d.comInited {
		const (
			coinitMultithreaded = 0
			rpcEChangedMode     = 0x80010106
		)
		hr, _, _ := procMFScrubCoInitializeEx.Call(0, coinitMultithreaded)
		switch {
		case hr == 0 || hr == 1:
			// S_OK and S_FALSE both increment the thread COM init refcount and require CoUninitialize.
			d.comInited = true
		case uint32(hr) == rpcEChangedMode:
			// COM is already initialized on this thread in another apartment; safe to proceed.
		case mfFailed(hr):
			return fmt.Errorf("scrub: CoInitializeEx: %#x", uint32(hr))
		}
	}
	return nil
}

func (d *mfScrubDecoder) Evict(path string) {
	key := NormalizePathKey(path)
	if key == "" {
		return
	}
	if r, ok := d.readers[key]; ok {
		r.close()
		delete(d.readers, key)
	}
}

func (d *mfScrubDecoder) Close() {
	if d.closed {
		return
	}
	d.closed = true
	for k, r := range d.readers {
		r.close()
		delete(d.readers, k)
	}
	if d.comInited && procMFScrubCoUninitialize != nil {
		_, _, _ = procMFScrubCoUninitialize.Call()
		d.comInited = false
	}
}

func (d *mfScrubDecoder) DecodeFrame(req ScrubDecodeRequest) (ScrubFrame, error) {
	if d.closed {
		return ScrubFrame{}, errors.New("scrub decoder closed")
	}
	if req.Path == "" {
		return ScrubFrame{}, errors.New("scrub path is empty")
	}
	if err := d.ensureInit(); err != nil {
		return ScrubFrame{}, err
	}

	maxW := req.MaxWidth
	if maxW <= 0 {
		maxW = DefaultScrubMaxWidth
	}
	maxH := req.MaxHeight
	if maxH <= 0 {
		maxH = DefaultScrubMaxHeight
	}
	target := max(req.Target, 0)

	r, err := d.acquireReader(req.Path)
	if err != nil {
		return ScrubFrame{}, err
	}

	frame, err := r.decode(target, req.Mode, maxW, maxH, req.Buf, req.ShouldCancel)
	if err != nil && !errors.Is(err, ErrScrubCanceled) {
		// Evict broken reader so a subsequent request starts clean.
		d.Evict(req.Path)
		return ScrubFrame{}, err
	}
	return frame, err
}

func (d *mfScrubDecoder) acquireReader(path string) (*mfScrubReader, error) {
	key := NormalizePathKey(path)
	d.useSeq++

	if existing, ok := d.readers[key]; ok {
		existing.lastUsed = d.useSeq
		return existing, nil
	}

	for len(d.readers) >= d.maxReaders {
		var oldestKey string
		var oldestSeq uint64 = math.MaxUint64
		for k, r := range d.readers {
			if r.lastUsed < oldestSeq {
				oldestSeq = r.lastUsed
				oldestKey = k
			}
		}
		if oldestKey == "" {
			break
		}
		d.readers[oldestKey].close()
		delete(d.readers, oldestKey)
	}

	opened, err := openMFScrubReader(key, path)
	if err != nil {
		return nil, err
	}
	opened.lastUsed = d.useSeq
	d.readers[key] = opened
	return opened, nil
}

func openMFScrubReader(key, path string) (*mfScrubReader, error) {
	var attrs uintptr
	if hr, _, _ := procMFScrubCreateAttributes.Call(uintptr(unsafe.Pointer(&attrs)), 1); mfFailed(hr) {
		return nil, fmt.Errorf("scrub: MFCreateAttributes: %#x", uint32(hr))
	}
	defer mfRelease(&attrs)

	// Request low-latency direct NV12 decoding without inserting MF's CPU Video Processor MFT,
	// avoiding wasted per-frame scaling on discarded inter-frames; PackNV12 scales only the output frame.
	mfCall(attrs, vtAttrSetUINT32, uintptr(unsafe.Pointer(&guidMFLowLatency)), 1)
	urlPtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, fmt.Errorf("scrub: invalid path: %w", err)
	}

	var reader uintptr
	if hr, _, _ := procMFScrubCreateReaderURL.Call(
		uintptr(unsafe.Pointer(urlPtr)),
		attrs,
		uintptr(unsafe.Pointer(&reader)),
	); mfFailed(hr) {
		return nil, fmt.Errorf("scrub: MFCreateSourceReaderFromURL: %#x", uint32(hr))
	}

	r := &mfScrubReader{
		key:    key,
		path:   path,
		reader: reader,
		matrix: ScrubMatrixBT709,
	}
	ok := false
	defer func() {
		if !ok {
			r.close()
		}
	}()

	// Disable all streams (especially audio) and enable only the first video stream.
	mfCall(reader, vtReaderSetStreamSelection, mfReaderAllStreams, 0)
	if hr := mfCall(reader, vtReaderSetStreamSelection, mfReaderFirstVideoStream, 1); mfFailed(hr) {
		return nil, fmt.Errorf("scrub: select video stream: %#x", uint32(hr))
	}

	// Inspect native media type for source dimensions, rotation, and color metadata.
	var nativeW, nativeH int
	var nativeType uintptr
	if !mfFailed(mfCall(reader, vtReaderGetNativeMediaType, mfReaderFirstVideoStream, 0, uintptr(unsafe.Pointer(&nativeType)))) {
		nativeW, nativeH = readMFFrameSize(nativeType)
		var rot uint32
		if !mfFailed(mfCall(nativeType, vtAttrGetUINT32, uintptr(unsafe.Pointer(&guidMFMTVideoRotation)), uintptr(unsafe.Pointer(&rot)))) {
			r.rotation = NormalizeScrubRotation(int(rot))
		}
		r.matrix, r.fullRange = readMFColorInfo(nativeType, nativeW, nativeH)
		mfRelease(&nativeType)
	}

	// Configure direct NV12 output from the decoder (PackNV12 downscales the single winning frame).
	if err := r.configureNV12Output(); err != nil {
		return nil, err
	}

	if err := r.refreshCurrentMediaType(); err != nil {
		return nil, err
	}

	ok = true
	return r, nil
}

func (r *mfScrubReader) configureNV12Output() error {
	var mt uintptr
	if hr, _, _ := procMFScrubCreateMediaType.Call(uintptr(unsafe.Pointer(&mt))); mfFailed(hr) {
		return fmt.Errorf("scrub: MFCreateMediaType: %#x", uint32(hr))
	}
	defer mfRelease(&mt)

	mfCall(mt, vtAttrSetGUID, uintptr(unsafe.Pointer(&guidMFMTMajorType)), uintptr(unsafe.Pointer(&guidMFMediaTypeVideo)))
	mfCall(mt, vtAttrSetGUID, uintptr(unsafe.Pointer(&guidMFMTSubtype)), uintptr(unsafe.Pointer(&guidMFVideoFormatNV12)))
	if hr := mfCall(r.reader, vtReaderSetCurrentMediaType, mfReaderFirstVideoStream, 0, mt); mfFailed(hr) {
		return fmt.Errorf("scrub: SetCurrentMediaType(NV12): %#x", uint32(hr))
	}
	return nil
}

func (r *mfScrubReader) refreshCurrentMediaType() error {
	var cur uintptr
	if hr := mfCall(r.reader, vtReaderGetCurrentMediaType, mfReaderFirstVideoStream, uintptr(unsafe.Pointer(&cur))); mfFailed(hr) {
		return fmt.Errorf("scrub: GetCurrentMediaType: %#x", uint32(hr))
	}
	defer mfRelease(&cur)

	bufW, bufH := readMFFrameSize(cur)
	if bufW <= 0 || bufH <= 0 {
		return errors.New("scrub: invalid output frame size")
	}
	r.bufW, r.bufH = bufW, bufH
	r.offX, r.offY, r.visW, r.visH = 0, 0, bufW, bufH

	var area mfVideoArea
	var blobSize uint32
	if !mfFailed(mfCall(cur, vtAttrGetBlob,
		uintptr(unsafe.Pointer(&guidMFMTMinimumDisplayAperture)),
		uintptr(unsafe.Pointer(&area)),
		unsafe.Sizeof(area),
		uintptr(unsafe.Pointer(&blobSize)),
	)) && blobSize >= uint32(unsafe.Sizeof(area)) && area.width > 0 && area.height > 0 {
		ax := max(int(area.offsetXValue), 0)
		ay := max(int(area.offsetYValue), 0)
		aw := min(int(area.width), bufW-ax)
		ah := min(int(area.height), bufH-ay)
		if aw >= 2 && ah >= 2 {
			r.offX, r.offY, r.visW, r.visH = ax, ay, aw, ah
		}
	}

	r.stride = bufW
	var rawStride uint32
	if !mfFailed(mfCall(cur, vtAttrGetUINT32, uintptr(unsafe.Pointer(&guidMFMTDefaultStride)), uintptr(unsafe.Pointer(&rawStride)))) {
		if s := int(int32(rawStride)); s >= bufW {
			r.stride = s
		}
	}

	mat, full := readMFColorInfo(cur, r.visW, r.visH)
	r.matrix = mat
	r.fullRange = full
	return nil
}

func readMFFrameSize(mt uintptr) (w, h int) {
	var packed uint64
	if mfFailed(mfCall(mt, vtAttrGetUINT64, uintptr(unsafe.Pointer(&guidMFMTFrameSize)), uintptr(unsafe.Pointer(&packed)))) {
		return 0, 0
	}
	return int(uint32(packed >> 32)), int(uint32(packed))
}

func readMFColorInfo(mt uintptr, w, h int) (ScrubColorMatrix, bool) {
	// Default HD (>= 720p) to BT.709, SD to BT.601 when stream omits matrix metadata.
	matrix := ScrubMatrixBT709
	if w > 0 && h > 0 && w < 1280 && h < 720 {
		matrix = ScrubMatrixBT601
	}
	var rawMat uint32
	if !mfFailed(mfCall(mt, vtAttrGetUINT32, uintptr(unsafe.Pointer(&guidMFMTYUVMatrix)), uintptr(unsafe.Pointer(&rawMat)))) {
		switch rawMat {
		case 1: // MFVideoTransferMatrix_BT709
			matrix = ScrubMatrixBT709
		case 2: // MFVideoTransferMatrix_BT601
			matrix = ScrubMatrixBT601
		case 4, 5: // MFVideoTransferMatrix_BT2020_10 / 12
			matrix = ScrubMatrixBT2020
		}
	}

	fullRange := false
	var rawRange uint32
	if !mfFailed(mfCall(mt, vtAttrGetUINT32, uintptr(unsafe.Pointer(&guidMFMTVideoNominalRange)), uintptr(unsafe.Pointer(&rawRange)))) {
		// MFNominalRange_0_255 == 1 (MFNominalRange_Normal).
		fullRange = rawRange == 1
	}
	return matrix, fullRange
}

func (r *mfScrubReader) seekHNS(hns int64) error {
	hns = max(hns, 0)
	pv := propVariantI8{vt: vtI8, val: hns}
	if hr := mfCall(r.reader, vtReaderSetCurrentPosition, uintptr(unsafe.Pointer(&guidNull)), uintptr(unsafe.Pointer(&pv))); mfFailed(hr) {
		return fmt.Errorf("scrub: SetCurrentPosition(%d): %#x", hns, uint32(hr))
	}
	r.hasLastPTS = false
	r.lastEOF = false
	return nil
}

func (r *mfScrubReader) readNextSample() (sample uintptr, pts time.Duration, eof bool, err error) {
	for range 8 {
		var actualStream uint32
		var flags uint32
		var tsHNS int64
		var s uintptr
		hr := mfCall(
			r.reader,
			vtReaderReadSample,
			mfReaderFirstVideoStream,
			0,
			uintptr(unsafe.Pointer(&actualStream)),
			uintptr(unsafe.Pointer(&flags)),
			uintptr(unsafe.Pointer(&tsHNS)),
			uintptr(unsafe.Pointer(&s)),
		)
		if mfFailed(hr) {
			mfRelease(&s)
			return 0, 0, false, fmt.Errorf("scrub: ReadSample: %#x", uint32(hr))
		}
		if flags&mfReaderFlagCurTypeChange != 0 {
			_ = r.refreshCurrentMediaType()
		}
		if flags&mfReaderFlagError != 0 {
			mfRelease(&s)
			return 0, 0, false, errors.New("scrub: reader reported stream error")
		}
		if s != 0 {
			p := time.Duration(max(tsHNS, 0)) * 100 * time.Nanosecond
			r.hasLastPTS = true
			r.lastPTS = p
			r.lastEOF = flags&mfReaderFlagEndOfStream != 0
			return s, p, r.lastEOF, nil
		}
		if flags&mfReaderFlagEndOfStream != 0 {
			r.lastEOF = true
			return 0, 0, true, nil
		}
	}
	return 0, 0, false, errors.New("scrub: no video sample returned")
}

func (r *mfScrubReader) decode(
	target time.Duration,
	mode ScrubMode,
	maxW, maxH int,
	dstBuf []byte,
	shouldCancel func() bool,
) (ScrubFrame, error) {
	targetHNS := max(target.Nanoseconds()/100, 0)
	var bestSample uintptr
	var bestPTS time.Duration
	defer mfRelease(&bestSample)

	exact := false

	if mode == ScrubFast {
		canStepForward := r.hasLastPTS && !r.lastEOF && target > r.lastPTS+scrubFrameTolerance && target-r.lastPTS <= scrubForwardFastWindow
		if canStepForward {
			for range scrubForwardFastMaxFrames {
				if shouldCancel != nil && shouldCancel() {
					return ScrubFrame{}, ErrScrubCanceled
				}
				s, pts, eof, err := r.readNextSample()
				if err != nil {
					return ScrubFrame{}, err
				}
				if s != 0 {
					mfRelease(&bestSample)
					bestSample = s
					bestPTS = pts
				}
				if eof || pts >= target-scrubFrameTolerance {
					exact = true
					break
				}
			}
		} else {
			if err := r.seekHNS(targetHNS); err != nil {
				return ScrubFrame{}, err
			}
			s, pts, eof, err := r.readNextSample()
			if err != nil {
				return ScrubFrame{}, err
			}
			if s == 0 && eof && targetHNS > 0 {
				// Target was at/past final keyframe -> back up slightly to surface the last frame.
				if err := r.seekHNS(max(targetHNS-scrubEndFallbackStepHNS, 0)); err != nil {
					return ScrubFrame{}, err
				}
				s, pts, _, err = r.readNextSample()
				if err != nil {
					return ScrubFrame{}, err
				}
			}
			bestSample = s
			bestPTS = pts
			if bestSample != 0 && absScrubDuration(pts-target) <= scrubFrameTolerance*2 {
				exact = true
			}
		}
	} else {
		// ScrubExact: reuse forward cursor if within a short forward window; otherwise seek to preceding keyframe.
		reuseCursor := r.hasLastPTS && !r.lastEOF && target > r.lastPTS+scrubFrameTolerance && target-r.lastPTS <= scrubForwardExactWindow
		if !reuseCursor {
			if err := r.seekHNS(targetHNS); err != nil {
				return ScrubFrame{}, err
			}
		}

		start := time.Now()
		for range scrubExactMaxFrames {
			if shouldCancel != nil && shouldCancel() {
				return ScrubFrame{}, ErrScrubCanceled
			}
			s, pts, eof, err := r.readNextSample()
			if err != nil {
				return ScrubFrame{}, err
			}
			if s != 0 {
				mfRelease(&bestSample)
				bestSample = s
				bestPTS = pts
			}
			if eof {
				if bestSample == 0 && targetHNS > 0 {
					if err := r.seekHNS(max(targetHNS-scrubEndFallbackStepHNS, 0)); err != nil {
						return ScrubFrame{}, err
					}
					s2, pts2, _, err2 := r.readNextSample()
					if err2 != nil {
						return ScrubFrame{}, err2
					}
					bestSample = s2
					bestPTS = pts2
				}
				exact = bestSample != 0
				break
			}
			if bestSample != 0 && pts >= target-scrubFrameTolerance {
				exact = true
				break
			}
			if bestSample != 0 && time.Since(start) >= scrubExactMaxWall {
				break
			}
		}
	}

	if bestSample == 0 {
		return ScrubFrame{}, errors.New("scrub: failed to decode frame")
	}
	return r.extractNV12Frame(bestSample, bestPTS, exact, maxW, maxH, dstBuf)
}

func (r *mfScrubReader) extractNV12Frame(
	sample uintptr,
	pts time.Duration,
	exact bool,
	maxW, maxH int,
	dstBuf []byte,
) (ScrubFrame, error) {
	var buf uintptr
	if hr := mfCall(sample, vtSampleConvertToContiguousBuffer, uintptr(unsafe.Pointer(&buf))); mfFailed(hr) {
		return ScrubFrame{}, fmt.Errorf("scrub: ConvertToContiguousBuffer: %#x", uint32(hr))
	}
	defer mfRelease(&buf)

	var dataPtr uintptr
	var maxLen, curLen uint32
	if hr := mfCall(buf, vtBufferLock, uintptr(unsafe.Pointer(&dataPtr)), uintptr(unsafe.Pointer(&maxLen)), uintptr(unsafe.Pointer(&curLen))); mfFailed(hr) {
		return ScrubFrame{}, fmt.Errorf("scrub: IMFMediaBuffer.Lock: %#x", uint32(hr))
	}
	defer mfCall(buf, vtBufferUnlock)

	if dataPtr == 0 || curLen == 0 {
		return ScrubFrame{}, errors.New("scrub: empty sample buffer")
	}

	stride := max(r.stride, r.bufW)
	bufH := r.bufH
	// Verify NV12 buffer size: Y plane = stride * bufH, UV plane = stride * (bufH / 2).
	yPlaneBytes := stride * bufH
	uvHeight := (bufH + 1) / 2
	needBytes := yPlaneBytes + stride*uvHeight
	if int(curLen) < needBytes {
		// Some decoders report unpadded buffer height matching visH rather than aligned bufH.
		if altY := stride * r.visH; altY+stride*((r.visH+1)/2) <= int(curLen) {
			yPlaneBytes = altY
		} else {
			return ScrubFrame{}, fmt.Errorf("scrub: NV12 buffer too small (%d < %d)", curLen, needBytes)
		}
	}

	raw := unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&dataPtr))), int(curLen))
	srcY := raw[:yPlaneBytes]
	srcUV := raw[yPlaneBytes:]

	outW, outH, yPlane, uvPlane, backing, ok := PackNV12(
		dstBuf,
		srcY, srcUV,
		stride, stride,
		r.offX, r.offY, r.visW, r.visH,
		maxW, maxH,
		r.rotation,
	)
	if !ok {
		return ScrubFrame{}, errors.New("scrub: failed to pack NV12 frame")
	}

	return ScrubFrame{
		Path:      r.path,
		Timestamp: pts,
		Width:     outW,
		Height:    outH,
		Y:         yPlane,
		UV:        uvPlane,
		YStride:   outW,
		UVStride:  outW,
		Matrix:    r.matrix,
		FullRange: r.fullRange,
		Exact:     exact,
		backing:   backing,
	}, nil
}

func absScrubDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
