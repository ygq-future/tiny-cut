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
	scrubForwardFastWindow    = 1200 * time.Millisecond
	scrubForwardFastMaxFrames = 48
	scrubForwardExactWindow   = 400 * time.Millisecond
	scrubExactMaxFrames       = 640
	scrubExactMaxWall         = 750 * time.Millisecond
	scrubFrameTolerance       = 16 * time.Millisecond
	scrubEndFallbackStepHNS   = 5_000_000

	audioScrubMaxReaders    = 3
	audioScrubGrainDuration = 65 * time.Millisecond
	audioScrubFadeInDur     = 6 * time.Millisecond
	audioScrubFadeOutDur    = 10 * time.Millisecond
	audioScrubSampleRate    = 48000
	audioScrubChannels      = 2
	audioScrubBitsPerSample = 16
	audioScrubMaxBufferSize = 65536

	// COM vtable slots (Windows SDK 10.0.26100.0).
	vtRelease                         = 2
	vtAttrGetUINT32                   = 7
	vtAttrGetUINT64                   = 8
	vtAttrGetBlob                     = 15
	vtAttrSetUINT32                   = 21
	vtAttrSetGUID                     = 24
	vtReaderSetStreamSelection        = 4
	vtReaderGetNativeMediaType        = 5
	vtReaderGetCurrentMediaType       = 6
	vtReaderSetCurrentMediaType       = 7
	vtReaderSetCurrentPosition        = 8
	vtReaderReadSample                = 9
	vtSampleConvertToContiguousBuffer = 41
	vtBufferLock                      = 3
	vtBufferUnlock                    = 4

	mfReaderAllStreams        = uintptr(0xfffffffe)
	mfReaderFirstAudioStream  = uintptr(0xfffffffd)
	mfReaderFirstVideoStream  = uintptr(0xfffffffc)
	mfReaderFlagError         = uint32(0x1)
	mfReaderFlagEndOfStream   = uint32(0x2)
	mfReaderFlagCurTypeChange = uint32(0x20)
	vtI8                      = uint16(20)
	waveMapper                = uintptr(0xffffffff)
	waveFormatPCM             = uint16(1)
)

type mfGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type propVariantI8 struct {
	vt, r1, r2, r3 uint16
	val            int64
	pad            uint64
}

type mfVideoArea struct {
	oxF           uint16
	oxV           int16
	oyF           uint16
	oyV           int16
	width, height int32
}

type waveFormatEx struct {
	tag, channels           uint16
	samplesPerSec, avgBytes uint32
	blockAlign, bits, cb    uint16
}

type waveHdr struct {
	lpData         uintptr
	bufLen, recLen uint32
	user           uintptr
	flags, loops   uint32
	next, reserved uintptr
}

var (
	mfScrubOnce, mfAudioOnce, mfScrubSysDirOnce sync.Once
	mfScrubErr, mfAudioErr                      error
	mfScrubSysDir                               string

	dllMFPlat, dllMFReadWrite, dllOle32, dllWinmm                                    *syscall.LazyDLL
	procMFScrubStartup, procMFScrubCreateAttributes, procMFScrubCreateMediaType      *syscall.LazyProc
	procMFScrubCreateReaderURL, procMFScrubCoInitializeEx, procMFScrubCoUninitialize *syscall.LazyProc
	procAudioCoTaskMemAlloc, procAudioCoTaskMemFree                                  *syscall.LazyProc
	procWaveOutOpen, procWaveOutClose, procWaveOutPrepareHeader                      *syscall.LazyProc
	procWaveOutUnprepareHeader, procWaveOutWrite, procWaveOutReset                   *syscall.LazyProc
	procMFScrubGetSystemDirW                                                         = syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemDirectoryW")

	guidNull                       = mfGUID{}
	guidMFMediaTypeVideo           = mfGUID{0x73646976, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	guidMFVideoFormatNV12          = mfGUID{0x3231564e, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	guidMFMTMajorType              = mfGUID{0x48eba18e, 0xf8c9, 0x4687, [8]byte{0xbf, 0x11, 0x0a, 0x74, 0xc9, 0xf9, 0x6a, 0x8f}}
	guidMFMTSubtype                = mfGUID{0xf7e34c9a, 0x42e8, 0x4714, [8]byte{0xb7, 0x4b, 0xcb, 0x29, 0xd7, 0x2c, 0x35, 0xe5}}
	guidMFMTFrameSize              = mfGUID{0x1652c33d, 0xd6b2, 0x4012, [8]byte{0xb8, 0x34, 0x72, 0x03, 0x08, 0x49, 0xa3, 0x7d}}
	guidMFMTDefaultStride          = mfGUID{0x644b4e48, 0x1e02, 0x4516, [8]byte{0xb0, 0xeb, 0xc0, 0x1c, 0xa9, 0xd4, 0x9a, 0xc6}}
	guidMFMTYUVMatrix              = mfGUID{0x3e23d450, 0x2c75, 0x4d25, [8]byte{0xa0, 0x0e, 0xb9, 0x16, 0x70, 0xd1, 0x23, 0x27}}
	guidMFMTVideoNominalRange      = mfGUID{0xc21b8ee5, 0xb956, 0x4071, [8]byte{0x8d, 0xaf, 0x32, 0x5e, 0xdf, 0x5c, 0xab, 0x11}}
	guidMFMTMinimumDisplayAperture = mfGUID{0xd7388766, 0x18fe, 0x48c6, [8]byte{0xa1, 0x77, 0xee, 0x89, 0x48, 0x67, 0xc8, 0xc4}}
	guidMFMTVideoRotation          = mfGUID{0xc380465d, 0x2271, 0x428c, [8]byte{0x9b, 0x83, 0xec, 0xea, 0x3b, 0x4a, 0x85, 0xc1}}
	guidMFLowLatency               = mfGUID{0x9c27891a, 0xed7a, 0x40e1, [8]byte{0x88, 0xe8, 0xb2, 0x27, 0x27, 0xa0, 0x24, 0xee}}
	guidMFMediaTypeAudio           = mfGUID{0x73647561, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	guidMFAudioFormatPCM           = mfGUID{0x00000001, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	guidMFMTAudioNumChannels       = mfGUID{0x37e48bf5, 0x645e, 0x4c5b, [8]byte{0x89, 0xde, 0xad, 0xa9, 0xe2, 0x9b, 0x69, 0x6a}}
	guidMFMTAudioSamplesPerSec     = mfGUID{0x5faeeae7, 0x0290, 0x4c31, [8]byte{0x9e, 0x8a, 0xc5, 0x34, 0xf6, 0x8d, 0x9d, 0xba}}
	guidMFMTAudioAvgBytesPerSec    = mfGUID{0x1aab75c8, 0xcfef, 0x451c, [8]byte{0xab, 0x95, 0xac, 0x03, 0x4b, 0x8e, 0x17, 0x31}}
	guidMFMTAudioBlockAlignment    = mfGUID{0x322de230, 0x9eeb, 0x43bd, [8]byte{0xab, 0x7a, 0xff, 0x41, 0x22, 0x51, 0x54, 0x1d}}
	guidMFMTAudioBitsPerSample     = mfGUID{0xf2deb57f, 0x40fa, 0x4764, [8]byte{0xaa, 0x33, 0xed, 0x4f, 0x2d, 0x1f, 0xf6, 0x69}}
)

func mfSystemDir() string {
	mfScrubSysDirOnce.Do(func() {
		buf := make([]uint16, 260)
		if n, _, _ := procMFScrubGetSystemDirW.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); n > 0 && int(n) <= len(buf) {
			mfScrubSysDir = syscall.UTF16ToString(buf[:n])
		} else {
			mfScrubSysDir = `C:\Windows\System32`
		}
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
		for _, p := range []*syscall.LazyProc{procMFScrubStartup, procMFScrubCreateAttributes, procMFScrubCreateMediaType, procMFScrubCreateReaderURL, procMFScrubCoInitializeEx, procMFScrubCoUninitialize} {
			if err := p.Find(); err != nil {
				mfScrubErr = fmt.Errorf("%w: %w", ErrScrubUnsupported, err)
				return
			}
		}
		if hr, _, _ := procMFScrubStartup.Call(0x00020070, 0); mfFailed(hr) {
			mfScrubErr = fmt.Errorf("%w: MFStartup %#x", ErrScrubUnsupported, uint32(hr))
		}
	})
	return mfScrubErr
}

func loadMFAudioScrub() error {
	if err := loadMFScrub(); err != nil {
		return err
	}
	mfAudioOnce.Do(func() {
		dllWinmm = syscall.NewLazyDLL(mfSystemDir() + `\winmm.dll`)
		procAudioCoTaskMemAlloc = dllOle32.NewProc("CoTaskMemAlloc")
		procAudioCoTaskMemFree = dllOle32.NewProc("CoTaskMemFree")
		procWaveOutOpen = dllWinmm.NewProc("waveOutOpen")
		procWaveOutClose = dllWinmm.NewProc("waveOutClose")
		procWaveOutPrepareHeader = dllWinmm.NewProc("waveOutPrepareHeader")
		procWaveOutUnprepareHeader = dllWinmm.NewProc("waveOutUnprepareHeader")
		procWaveOutWrite = dllWinmm.NewProc("waveOutWrite")
		procWaveOutReset = dllWinmm.NewProc("waveOutReset")
		for _, p := range []*syscall.LazyProc{procAudioCoTaskMemAlloc, procAudioCoTaskMemFree, procWaveOutOpen, procWaveOutClose, procWaveOutPrepareHeader, procWaveOutUnprepareHeader, procWaveOutWrite, procWaveOutReset} {
			if err := p.Find(); err != nil {
				mfAudioErr = fmt.Errorf("%w: %w", ErrAudioScrubUnsupported, err)
				return
			}
		}
	})
	return mfAudioErr
}

func initCOMThread(inited *bool) error {
	if *inited {
		return nil
	}
	hr, _, _ := procMFScrubCoInitializeEx.Call(0, 0)
	switch {
	case hr == 0 || hr == 1:
		*inited = true
	case uint32(hr) == 0x80010106:
	case mfFailed(hr):
		return fmt.Errorf("CoInitializeEx: %#x", uint32(hr))
	}
	return nil
}

func mfFailed(hr uintptr) bool { return int32(uint32(hr)) < 0 }

//go:uintptrescapes
func mfCall(obj uintptr, slot int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(*(*unsafe.Pointer)(unsafe.Pointer(&obj)))
	addr := vtbl + uintptr(slot)*unsafe.Sizeof(uintptr(0))
	fn := *(*uintptr)(*(*unsafe.Pointer)(unsafe.Pointer(&addr)))
	var a [10]uintptr
	a[0] = obj
	n := copy(a[1:], args) + 1
	r1, _, _ := syscall.SyscallN(fn, a[:n]...)
	return r1
}

func mfRelease(p *uintptr) {
	if *p != 0 {
		mfCall(*p, vtRelease)
		*p = 0
	}
}

func mfSeekHNS(reader uintptr, hns int64) uintptr {
	pv := propVariantI8{vt: vtI8, val: max(hns, 0)}
	return mfCall(reader, vtReaderSetCurrentPosition, uintptr(unsafe.Pointer(&guidNull)), uintptr(unsafe.Pointer(&pv)))
}

// mfLRUReaderCache manages a bounded LRU cache of open Media Foundation readers.
type mfLRUReaderCache[R interface{ close() }] struct {
	maxReaders int
	readers    map[string]R
	lastUsed   map[string]uint64
	useSeq     uint64
}

func newMFLRUReaderCache[R interface{ close() }](maxReaders int) mfLRUReaderCache[R] {
	return mfLRUReaderCache[R]{maxReaders: maxReaders, readers: make(map[string]R), lastUsed: make(map[string]uint64)}
}

func (c *mfLRUReaderCache[R]) acquire(path string, openFn func(key, path string) (R, error)) (R, error) {
	var zero R
	key := NormalizePathKey(path)
	c.useSeq++
	if existing, ok := c.readers[key]; ok {
		c.lastUsed[key] = c.useSeq
		return existing, nil
	}
	for len(c.readers) >= c.maxReaders {
		var oldestKey string
		oldestSeq := uint64(math.MaxUint64)
		for k := range c.readers {
			if c.lastUsed[k] < oldestSeq {
				oldestSeq, oldestKey = c.lastUsed[k], k
			}
		}
		if oldestKey == "" {
			break
		}
		c.readers[oldestKey].close()
		delete(c.readers, oldestKey)
		delete(c.lastUsed, oldestKey)
	}
	opened, err := openFn(key, path)
	if err != nil {
		return zero, err
	}
	c.readers[key] = opened
	c.lastUsed[key] = c.useSeq
	return opened, nil
}

func (c *mfLRUReaderCache[R]) evict(path string) {
	key := NormalizePathKey(path)
	if r, ok := c.readers[key]; ok {
		r.close()
		delete(c.readers, key)
		delete(c.lastUsed, key)
	}
}

func (c *mfLRUReaderCache[R]) closeAll() {
	for k, r := range c.readers {
		r.close()
		delete(c.readers, k)
		delete(c.lastUsed, k)
	}
}

// --- Video Scrub Decoder ---

type mfScrubReader struct {
	key, path                                       string
	reader                                          uintptr
	bufW, bufH, offX, offY, visW, visH, stride, rot int
	matrix                                          ScrubColorMatrix
	fullRange, hasLastPTS, lastEOF                  bool
	lastPTS                                         time.Duration
}

func (r *mfScrubReader) close() {
	mfRelease(&r.reader)
	r.hasLastPTS, r.lastPTS, r.lastEOF = false, 0, false
}

type mfScrubDecoder struct {
	cache     mfLRUReaderCache[*mfScrubReader]
	comInited bool
	closed    bool
}

// NewScrubDecoder constructs a Windows Media Foundation IMFSourceReader scrub decoder.
func NewScrubDecoder() ScrubDecoder {
	return &mfScrubDecoder{cache: newMFLRUReaderCache[*mfScrubReader](scrubMaxCachedReaders)}
}

func (d *mfScrubDecoder) ensureInit() error {
	if err := loadMFScrub(); err != nil {
		return err
	}
	return initCOMThread(&d.comInited)
}

func (d *mfScrubDecoder) Evict(path string) { d.cache.evict(path) }

func (d *mfScrubDecoder) Close() {
	if d.closed {
		return
	}
	d.closed = true
	d.cache.closeAll()
	if d.comInited && procMFScrubCoUninitialize != nil {
		_, _, _ = procMFScrubCoUninitialize.Call()
		d.comInited = false
	}
}

func (d *mfScrubDecoder) acquireReader(path string) (*mfScrubReader, error) {
	return d.cache.acquire(path, openMFScrubReader)
}

func (d *mfScrubDecoder) DecodeFrame(req ScrubDecodeRequest) (ScrubFrame, error) {
	if d.closed || req.Path == "" {
		return ScrubFrame{}, errors.New("scrub decoder closed or empty path")
	}
	if err := d.ensureInit(); err != nil {
		return ScrubFrame{}, err
	}
	maxW, maxH := req.MaxWidth, req.MaxHeight
	if maxW <= 0 {
		maxW = DefaultScrubMaxWidth
	}
	if maxH <= 0 {
		maxH = DefaultScrubMaxHeight
	}
	r, err := d.acquireReader(req.Path)
	if err != nil {
		return ScrubFrame{}, err
	}
	frame, err := r.decode(max(req.Target, 0), req.Mode, maxW, maxH, req.Buf, req.ShouldCancel)
	if err != nil && !errors.Is(err, ErrScrubCanceled) {
		d.Evict(req.Path)
		return ScrubFrame{}, err
	}
	return frame, err
}

func openMFScrubReader(key, path string) (*mfScrubReader, error) {
	var attrs, reader uintptr
	if hr, _, _ := procMFScrubCreateAttributes.Call(uintptr(unsafe.Pointer(&attrs)), 1); mfFailed(hr) {
		return nil, fmt.Errorf("scrub: MFCreateAttributes: %#x", uint32(hr))
	}
	defer mfRelease(&attrs)
	mfCall(attrs, vtAttrSetUINT32, uintptr(unsafe.Pointer(&guidMFLowLatency)), 1)
	urlPtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, fmt.Errorf("scrub: invalid path: %w", err)
	}
	if hr, _, _ := procMFScrubCreateReaderURL.Call(uintptr(unsafe.Pointer(urlPtr)), attrs, uintptr(unsafe.Pointer(&reader))); mfFailed(hr) {
		return nil, fmt.Errorf("scrub: MFCreateSourceReaderFromURL: %#x", uint32(hr))
	}
	r := &mfScrubReader{key: key, path: path, reader: reader, matrix: ScrubMatrixBT709}
	ok := false
	defer func() {
		if !ok {
			r.close()
		}
	}()
	mfCall(reader, vtReaderSetStreamSelection, mfReaderAllStreams, 0)
	if hr := mfCall(reader, vtReaderSetStreamSelection, mfReaderFirstVideoStream, 1); mfFailed(hr) {
		return nil, fmt.Errorf("scrub: select video stream: %#x", uint32(hr))
	}
	var nativeType uintptr
	if !mfFailed(mfCall(reader, vtReaderGetNativeMediaType, mfReaderFirstVideoStream, 0, uintptr(unsafe.Pointer(&nativeType)))) {
		nw, nh := readMFFrameSize(nativeType)
		var rot uint32
		if !mfFailed(mfCall(nativeType, vtAttrGetUINT32, uintptr(unsafe.Pointer(&guidMFMTVideoRotation)), uintptr(unsafe.Pointer(&rot)))) {
			r.rot = NormalizeScrubRotation(int(rot))
		}
		r.matrix, r.fullRange = readMFColorInfo(nativeType, nw, nh)
		mfRelease(&nativeType)
	}
	var mt uintptr
	if hr, _, _ := procMFScrubCreateMediaType.Call(uintptr(unsafe.Pointer(&mt))); mfFailed(hr) {
		return nil, fmt.Errorf("scrub: MFCreateMediaType: %#x", uint32(hr))
	}
	defer mfRelease(&mt)
	mfCall(mt, vtAttrSetGUID, uintptr(unsafe.Pointer(&guidMFMTMajorType)), uintptr(unsafe.Pointer(&guidMFMediaTypeVideo)))
	mfCall(mt, vtAttrSetGUID, uintptr(unsafe.Pointer(&guidMFMTSubtype)), uintptr(unsafe.Pointer(&guidMFVideoFormatNV12)))
	if hr := mfCall(r.reader, vtReaderSetCurrentMediaType, mfReaderFirstVideoStream, 0, mt); mfFailed(hr) {
		return nil, fmt.Errorf("scrub: SetCurrentMediaType(NV12): %#x", uint32(hr))
	}
	if err := r.refreshCurrentMediaType(); err != nil {
		return nil, err
	}
	ok = true
	return r, nil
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
	r.bufW, r.bufH, r.offX, r.offY, r.visW, r.visH, r.stride = bufW, bufH, 0, 0, bufW, bufH, bufW
	var area mfVideoArea
	var blobSize uint32
	if !mfFailed(mfCall(cur, vtAttrGetBlob, uintptr(unsafe.Pointer(&guidMFMTMinimumDisplayAperture)), uintptr(unsafe.Pointer(&area)), unsafe.Sizeof(area), uintptr(unsafe.Pointer(&blobSize)))) &&
		blobSize >= uint32(unsafe.Sizeof(area)) && area.width > 0 && area.height > 0 {
		ax, ay := max(int(area.oxV), 0), max(int(area.oyV), 0)
		aw, ah := min(int(area.width), bufW-ax), min(int(area.height), bufH-ay)
		if aw >= 2 && ah >= 2 {
			r.offX, r.offY, r.visW, r.visH = ax, ay, aw, ah
		}
	}
	var rawStride uint32
	if !mfFailed(mfCall(cur, vtAttrGetUINT32, uintptr(unsafe.Pointer(&guidMFMTDefaultStride)), uintptr(unsafe.Pointer(&rawStride)))) {
		if s := int(int32(rawStride)); s >= bufW {
			r.stride = s
		}
	}
	r.matrix, r.fullRange = readMFColorInfo(cur, r.visW, r.visH)
	return nil
}

func readMFFrameSize(mt uintptr) (int, int) {
	var packed uint64
	if mfFailed(mfCall(mt, vtAttrGetUINT64, uintptr(unsafe.Pointer(&guidMFMTFrameSize)), uintptr(unsafe.Pointer(&packed)))) {
		return 0, 0
	}
	return int(uint32(packed >> 32)), int(uint32(packed))
}

func readMFColorInfo(mt uintptr, w, h int) (ScrubColorMatrix, bool) {
	matrix := ScrubMatrixBT709
	if w > 0 && h > 0 && w < 1280 && h < 720 {
		matrix = ScrubMatrixBT601
	}
	var rawMat, rawRange uint32
	if !mfFailed(mfCall(mt, vtAttrGetUINT32, uintptr(unsafe.Pointer(&guidMFMTYUVMatrix)), uintptr(unsafe.Pointer(&rawMat)))) {
		switch rawMat {
		case 1:
			matrix = ScrubMatrixBT709
		case 2:
			matrix = ScrubMatrixBT601
		case 4, 5:
			matrix = ScrubMatrixBT2020
		}
	}
	fullRange := !mfFailed(mfCall(mt, vtAttrGetUINT32, uintptr(unsafe.Pointer(&guidMFMTVideoNominalRange)), uintptr(unsafe.Pointer(&rawRange)))) && rawRange == 1
	return matrix, fullRange
}

func (r *mfScrubReader) seekHNS(hns int64) error {
	if hr := mfSeekHNS(r.reader, hns); mfFailed(hr) {
		return fmt.Errorf("scrub: SetCurrentPosition(%d): %#x", hns, uint32(hr))
	}
	r.hasLastPTS, r.lastEOF = false, false
	return nil
}

func (r *mfScrubReader) readNextSample() (uintptr, time.Duration, bool, error) {
	for range 8 {
		var actualStream, flags uint32
		var tsHNS int64
		var s uintptr
		hr := mfCall(r.reader, vtReaderReadSample, mfReaderFirstVideoStream, 0,
			uintptr(unsafe.Pointer(&actualStream)), uintptr(unsafe.Pointer(&flags)),
			uintptr(unsafe.Pointer(&tsHNS)), uintptr(unsafe.Pointer(&s)))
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
			r.hasLastPTS, r.lastPTS, r.lastEOF = true, p, flags&mfReaderFlagEndOfStream != 0
			return s, p, r.lastEOF, nil
		}
		if flags&mfReaderFlagEndOfStream != 0 {
			r.lastEOF = true
			return 0, 0, true, nil
		}
	}
	return 0, 0, false, errors.New("scrub: no video sample returned")
}

func (r *mfScrubReader) seekNearKeyframe(target time.Duration, shouldCancel func() bool) (uintptr, time.Duration, bool, error) {
	const (
		maxCorrections = 3
		maxEarlyDrift  = 12 * time.Second
		maxLateDrift   = 2 * time.Second
		maxStepClamp   = 5 * time.Minute
		minAdjustDelta = 500 * time.Millisecond
	)
	seekOnce := func(seekAt time.Duration) (uintptr, time.Duration, bool, error) {
		hns := max(seekAt.Nanoseconds()/100, 0)
		if err := r.seekHNS(hns); err != nil {
			return 0, 0, false, err
		}
		s, pts, eof, err := r.readNextSample()
		if err != nil {
			return 0, 0, false, err
		}
		if s == 0 && eof && hns > 0 {
			if err := r.seekHNS(max(hns-scrubEndFallbackStepHNS, 0)); err != nil {
				return 0, 0, false, err
			}
			s, pts, eof, err = r.readNextSample()
			if err != nil {
				return 0, 0, false, err
			}
		}
		return s, pts, eof, nil
	}

	curSeek := target
	bestSample, bestPTS, bestEOF, err := seekOnce(curSeek)
	if err != nil || bestSample == 0 {
		return bestSample, bestPTS, bestEOF, err
	}
	// Closed-loop correction only triggers on unindexed VBR containers (e.g. MPEG-TS)
	// where Media Foundation's linear byte-offset guess lands far from target.
	for range maxCorrections {
		if bestPTS <= target && target-bestPTS <= maxEarlyDrift {
			break
		}
		if bestPTS > target && bestPTS-target <= maxLateDrift {
			break
		}
		if shouldCancel != nil && shouldCancel() {
			mfRelease(&bestSample)
			return 0, 0, false, ErrScrubCanceled
		}
		drift := min(max(target-bestPTS, -maxStepClamp), maxStepClamp)
		nextSeek := max(curSeek+drift, 0)
		if absScrubDuration(nextSeek-curSeek) < minAdjustDelta {
			break
		}
		curSeek = nextSeek
		s, pts, eof, sErr := seekOnce(curSeek)
		if sErr != nil {
			mfRelease(&bestSample)
			return 0, 0, false, sErr
		}
		if s == 0 {
			continue
		}
		// Prefer a keyframe <= target within one GOP, otherwise strictly closer to target.
		curGood := bestPTS <= target && target-bestPTS <= maxEarlyDrift
		newGood := pts <= target && target-pts <= maxEarlyDrift
		if (newGood && !curGood) || (newGood == curGood && absScrubDuration(target-pts) < absScrubDuration(target-bestPTS)) {
			mfRelease(&bestSample)
			bestSample, bestPTS, bestEOF = s, pts, eof
		} else {
			mfRelease(&s)
			break
		}
	}
	return bestSample, bestPTS, bestEOF, nil
}

func (r *mfScrubReader) decode(target time.Duration, mode ScrubMode, maxW, maxH int, dstBuf []byte, shouldCancel func() bool) (ScrubFrame, error) {
	targetHNS := max(target.Nanoseconds()/100, 0)
	var bestSample uintptr
	var bestPTS time.Duration
	defer mfRelease(&bestSample)
	exact := false

	stepForward := func(maxFrames int, wallLimit time.Duration) error {
		start := time.Now()
		for range maxFrames {
			if shouldCancel != nil && shouldCancel() {
				return ErrScrubCanceled
			}
			s, pts, eof, err := r.readNextSample()
			if err != nil {
				return err
			}
			if s != 0 {
				mfRelease(&bestSample)
				bestSample, bestPTS = s, pts
			}
			if eof {
				if bestSample == 0 && targetHNS > 0 {
					if err := r.seekHNS(max(targetHNS-scrubEndFallbackStepHNS, 0)); err != nil {
						return err
					}
					if s2, pts2, _, err2 := r.readNextSample(); err2 != nil {
						return err2
					} else {
						bestSample, bestPTS = s2, pts2
					}
				}
				exact = bestSample != 0
				return nil
			}
			if bestSample != 0 && pts >= target-scrubFrameTolerance {
				exact = true
				return nil
			}
			if wallLimit > 0 && bestSample != 0 && time.Since(start) >= wallLimit {
				return nil
			}
		}
		return nil
	}

	if mode == ScrubFast {
		if r.hasLastPTS && !r.lastEOF && target > r.lastPTS+scrubFrameTolerance && target-r.lastPTS <= scrubForwardFastWindow {
			if err := stepForward(scrubForwardFastMaxFrames, 0); err != nil {
				return ScrubFrame{}, err
			}
		} else {
			s, pts, _, err := r.seekNearKeyframe(target, shouldCancel)
			if err != nil {
				return ScrubFrame{}, err
			}
			bestSample, bestPTS = s, pts
			exact = bestSample != 0 && absScrubDuration(pts-target) <= scrubFrameTolerance*2
		}
	} else {
		reuseCursor := r.hasLastPTS && !r.lastEOF && target > r.lastPTS+scrubFrameTolerance && target-r.lastPTS <= scrubForwardExactWindow
		if !reuseCursor {
			s, pts, eof, err := r.seekNearKeyframe(target, shouldCancel)
			if err != nil {
				return ScrubFrame{}, err
			}
			bestSample, bestPTS = s, pts
			if eof || (bestSample != 0 && bestPTS >= target-scrubFrameTolerance) {
				exact = bestSample != 0
				if bestSample == 0 {
					return ScrubFrame{}, errors.New("scrub: failed to decode frame")
				}
				return r.extractNV12Frame(bestSample, bestPTS, exact, maxW, maxH, dstBuf)
			}
		}
		if err := stepForward(scrubExactMaxFrames, scrubExactMaxWall); err != nil {
			return ScrubFrame{}, err
		}
	}
	if bestSample == 0 {
		return ScrubFrame{}, errors.New("scrub: failed to decode frame")
	}
	return r.extractNV12Frame(bestSample, bestPTS, exact, maxW, maxH, dstBuf)
}

func (r *mfScrubReader) extractNV12Frame(sample uintptr, pts time.Duration, exact bool, maxW, maxH int, dstBuf []byte) (ScrubFrame, error) {
	var buf, dataPtr uintptr
	var maxLen, curLen uint32
	if hr := mfCall(sample, vtSampleConvertToContiguousBuffer, uintptr(unsafe.Pointer(&buf))); mfFailed(hr) {
		return ScrubFrame{}, fmt.Errorf("scrub: ConvertToContiguousBuffer: %#x", uint32(hr))
	}
	defer mfRelease(&buf)
	if hr := mfCall(buf, vtBufferLock, uintptr(unsafe.Pointer(&dataPtr)), uintptr(unsafe.Pointer(&maxLen)), uintptr(unsafe.Pointer(&curLen))); mfFailed(hr) {
		return ScrubFrame{}, fmt.Errorf("scrub: IMFMediaBuffer.Lock: %#x", uint32(hr))
	}
	defer mfCall(buf, vtBufferUnlock)
	if dataPtr == 0 || curLen == 0 {
		return ScrubFrame{}, errors.New("scrub: empty sample buffer")
	}
	stride := max(r.stride, r.bufW)
	yPlaneBytes := stride * r.bufH
	if need := yPlaneBytes + stride*((r.bufH+1)/2); int(curLen) < need {
		if altY := stride * r.visH; altY+stride*((r.visH+1)/2) <= int(curLen) {
			yPlaneBytes = altY
		} else {
			return ScrubFrame{}, fmt.Errorf("scrub: NV12 buffer too small (%d < %d)", curLen, need)
		}
	}
	raw := unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&dataPtr))), int(curLen))
	outW, outH, yPlane, uvPlane, backing, ok := PackNV12(dstBuf, raw[:yPlaneBytes], raw[yPlaneBytes:], stride, stride, r.offX, r.offY, r.visW, r.visH, maxW, maxH, r.rot)
	if !ok {
		return ScrubFrame{}, errors.New("scrub: failed to pack NV12 frame")
	}
	return ScrubFrame{
		Path: r.path, Timestamp: pts, Width: outW, Height: outH, Y: yPlane, UV: uvPlane,
		YStride: outW, UVStride: outW, Matrix: r.matrix, FullRange: r.fullRange, Exact: exact, backing: backing,
	}, nil
}

// --- Audio Scrub Decoder (Media Foundation + waveOut) ---

type mfAudioReader struct {
	key, path                  string
	reader                     uintptr
	channels, sampleRate, bits int
}

func (r *mfAudioReader) close() { mfRelease(&r.reader) }

type mfAudioScrubber struct {
	cache                          mfLRUReaderCache[*mfAudioReader]
	noAudio                        map[string]bool
	comInited, closed, hdrPrepared bool
	hWaveOut, unmanagedMem         uintptr
	outRate, outChannels, outBits  int
	pcmScratch                     []byte
}

// NewAudioScrubber constructs a Windows Media Foundation + waveOut audio scrub player.
func NewAudioScrubber() AudioScrubber {
	return &mfAudioScrubber{cache: newMFLRUReaderCache[*mfAudioReader](audioScrubMaxReaders), noAudio: make(map[string]bool)}
}

func (s *mfAudioScrubber) ensureInit() error {
	if err := loadMFAudioScrub(); err != nil {
		return err
	}
	if err := initCOMThread(&s.comInited); err != nil {
		return fmt.Errorf("audio scrub: %w", err)
	}
	if s.unmanagedMem == 0 {
		ptr, _, _ := procAudioCoTaskMemAlloc.Call(unsafe.Sizeof(waveHdr{}) + audioScrubMaxBufferSize)
		if ptr == 0 {
			return errors.New("audio scrub: CoTaskMemAlloc failed")
		}
		s.unmanagedMem = ptr
	}
	return nil
}

func (s *mfAudioScrubber) Stop() {
	if s.hWaveOut != 0 {
		_, _, _ = procWaveOutReset.Call(s.hWaveOut)
		s.unprepareHeader()
	}
}

func (s *mfAudioScrubber) Evict(path string) {
	if key := NormalizePathKey(path); key != "" {
		delete(s.noAudio, key)
		s.cache.evict(path)
	}
}

func (s *mfAudioScrubber) Close() {
	if s.closed {
		return
	}
	s.closed = true
	s.closeWaveOut()
	if s.unmanagedMem != 0 && procAudioCoTaskMemFree != nil {
		_, _, _ = procAudioCoTaskMemFree.Call(s.unmanagedMem)
		s.unmanagedMem = 0
	}
	s.cache.closeAll()
	if s.comInited && procMFScrubCoUninitialize != nil {
		_, _, _ = procMFScrubCoUninitialize.Call()
		s.comInited = false
	}
}

func (s *mfAudioScrubber) acquireReader(path string) (*mfAudioReader, error) {
	return s.cache.acquire(path, openMFAudioReader)
}

func (s *mfAudioScrubber) ScrubAudio(req AudioScrubRequest) error {
	if s.closed {
		return errors.New("audio scrubber closed")
	}
	if req.Path == "" || req.Volume <= 0 {
		s.Stop()
		return nil
	}
	if err := s.ensureInit(); err != nil {
		return err
	}
	key := NormalizePathKey(req.Path)
	if s.noAudio[key] {
		return ErrAudioScrubNoStream
	}
	r, err := s.acquireReader(req.Path)
	if err != nil {
		if errors.Is(err, ErrAudioScrubNoStream) {
			s.noAudio[key] = true
		}
		return err
	}
	pcm, err := r.decodeGrain(max(req.Target, 0), audioScrubGrainDuration, s.pcmScratch[:0], req.ShouldCancel)
	if err != nil {
		if !errors.Is(err, ErrAudioScrubCanceled) {
			s.Evict(req.Path)
		}
		return err
	}
	s.pcmScratch = pcm[:0]
	if len(pcm) == 0 {
		return nil
	}
	applyScrubEnvelopeAndGain(pcm, r.sampleRate, r.channels, min(max(req.Volume, 0), 1))
	return s.playPCM(pcm, r.sampleRate, r.channels, r.bits)
}

func openMFAudioReader(key, path string) (*mfAudioReader, error) {
	urlPtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, fmt.Errorf("audio scrub: invalid path: %w", err)
	}
	var reader uintptr
	if hr, _, _ := procMFScrubCreateReaderURL.Call(uintptr(unsafe.Pointer(urlPtr)), 0, uintptr(unsafe.Pointer(&reader))); mfFailed(hr) {
		return nil, fmt.Errorf("audio scrub: MFCreateSourceReaderFromURL: %#x", uint32(hr))
	}
	r := &mfAudioReader{key: key, path: path, reader: reader}
	ok := false
	defer func() {
		if !ok {
			r.close()
		}
	}()
	mfCall(reader, vtReaderSetStreamSelection, mfReaderAllStreams, 0)
	if hr := mfCall(reader, vtReaderSetStreamSelection, mfReaderFirstAudioStream, 1); mfFailed(hr) {
		return nil, ErrAudioScrubNoStream
	}
	if err := r.configurePCMOutput(); err != nil {
		return nil, err
	}
	ok = true
	return r, nil
}

func (r *mfAudioReader) configurePCMOutput() error {
	setPCM := func(full bool) uintptr {
		var mt uintptr
		if hr, _, _ := procMFScrubCreateMediaType.Call(uintptr(unsafe.Pointer(&mt))); mfFailed(hr) {
			return hr
		}
		defer mfRelease(&mt)
		mfCall(mt, vtAttrSetGUID, uintptr(unsafe.Pointer(&guidMFMTMajorType)), uintptr(unsafe.Pointer(&guidMFMediaTypeAudio)))
		mfCall(mt, vtAttrSetGUID, uintptr(unsafe.Pointer(&guidMFMTSubtype)), uintptr(unsafe.Pointer(&guidMFAudioFormatPCM)))
		mfCall(mt, vtAttrSetUINT32, uintptr(unsafe.Pointer(&guidMFMTAudioBitsPerSample)), audioScrubBitsPerSample)
		if full {
			ba := uint32(audioScrubChannels * (audioScrubBitsPerSample / 8))
			mfCall(mt, vtAttrSetUINT32, uintptr(unsafe.Pointer(&guidMFMTAudioNumChannels)), audioScrubChannels)
			mfCall(mt, vtAttrSetUINT32, uintptr(unsafe.Pointer(&guidMFMTAudioSamplesPerSec)), audioScrubSampleRate)
			mfCall(mt, vtAttrSetUINT32, uintptr(unsafe.Pointer(&guidMFMTAudioBlockAlignment)), uintptr(ba))
			mfCall(mt, vtAttrSetUINT32, uintptr(unsafe.Pointer(&guidMFMTAudioAvgBytesPerSec)), uintptr(audioScrubSampleRate*ba))
		}
		return mfCall(r.reader, vtReaderSetCurrentMediaType, mfReaderFirstAudioStream, 0, mt)
	}
	if hr := setPCM(true); mfFailed(hr) {
		if hr2 := setPCM(false); mfFailed(hr2) {
			return fmt.Errorf("audio scrub: SetCurrentMediaType(PCM): %#x", uint32(hr2))
		}
	}
	var cur uintptr
	if hr := mfCall(r.reader, vtReaderGetCurrentMediaType, mfReaderFirstAudioStream, uintptr(unsafe.Pointer(&cur))); mfFailed(hr) {
		return fmt.Errorf("audio scrub: GetCurrentMediaType: %#x", uint32(hr))
	}
	defer mfRelease(&cur)
	ch, rate, bits := uint32(audioScrubChannels), uint32(audioScrubSampleRate), uint32(audioScrubBitsPerSample)
	_ = mfCall(cur, vtAttrGetUINT32, uintptr(unsafe.Pointer(&guidMFMTAudioNumChannels)), uintptr(unsafe.Pointer(&ch)))
	_ = mfCall(cur, vtAttrGetUINT32, uintptr(unsafe.Pointer(&guidMFMTAudioSamplesPerSec)), uintptr(unsafe.Pointer(&rate)))
	_ = mfCall(cur, vtAttrGetUINT32, uintptr(unsafe.Pointer(&guidMFMTAudioBitsPerSample)), uintptr(unsafe.Pointer(&bits)))
	if ch == 0 || ch > 8 || rate < 8000 || bits != 16 {
		return fmt.Errorf("audio scrub: unsupported PCM output %dHz %dch %dbit", rate, ch, bits)
	}
	r.channels, r.sampleRate, r.bits = int(ch), int(rate), int(bits)
	return nil
}

func (r *mfAudioReader) decodeGrain(target, grainDur time.Duration, dst []byte, shouldCancel func() bool) ([]byte, error) {
	if hr := mfSeekHNS(r.reader, int64(target/100)); mfFailed(hr) {
		return nil, fmt.Errorf("audio scrub: SetCurrentPosition: %#x", uint32(hr))
	}
	bpf := r.channels * (r.bits / 8)
	wantBytes := (min(max(int(float64(r.sampleRate)*grainDur.Seconds())*bpf, bpf), audioScrubMaxBufferSize) / bpf) * bpf
	out := dst[:0]
	for iter := 0; iter < 16 && len(out) < wantBytes; iter++ {
		if shouldCancel != nil && shouldCancel() {
			return nil, ErrAudioScrubCanceled
		}
		var actualStream, flags uint32
		var tsHNS int64
		var sample uintptr
		hr := mfCall(r.reader, vtReaderReadSample, mfReaderFirstAudioStream, 0,
			uintptr(unsafe.Pointer(&actualStream)), uintptr(unsafe.Pointer(&flags)),
			uintptr(unsafe.Pointer(&tsHNS)), uintptr(unsafe.Pointer(&sample)))
		if mfFailed(hr) {
			return nil, fmt.Errorf("audio scrub: ReadSample: %#x", uint32(hr))
		}
		if flags&mfReaderFlagError != 0 {
			mfRelease(&sample)
			return nil, errors.New("audio scrub: stream error")
		}
		if flags&mfReaderFlagCurTypeChange != 0 {
			_ = r.configurePCMOutput()
		}
		if sample != 0 {
			var buf, ptr uintptr
			var maxLen, curLen uint32
			if hr := mfCall(sample, vtSampleConvertToContiguousBuffer, uintptr(unsafe.Pointer(&buf))); !mfFailed(hr) && buf != 0 {
				if hr := mfCall(buf, vtBufferLock, uintptr(unsafe.Pointer(&ptr)), uintptr(unsafe.Pointer(&maxLen)), uintptr(unsafe.Pointer(&curLen))); !mfFailed(hr) && ptr != 0 && curLen > 0 {
					chunk := unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&ptr))), min(int(curLen), wantBytes-len(out)))
					if aligned := (len(chunk) / bpf) * bpf; aligned > 0 {
						out = append(out, chunk[:aligned]...)
					}
					mfCall(buf, vtBufferUnlock)
				}
				mfRelease(&buf)
			}
			mfRelease(&sample)
		}
		if flags&mfReaderFlagEndOfStream != 0 {
			break
		}
	}
	return out, nil
}

func (s *mfAudioScrubber) ensureWaveOut(rate, channels, bits int) error {
	if s.hWaveOut != 0 && s.outRate == rate && s.outChannels == channels && s.outBits == bits {
		return nil
	}
	s.closeWaveOut()
	ba := uint16(channels * (bits / 8))
	wfx := waveFormatEx{waveFormatPCM, uint16(channels), uint32(rate), uint32(rate) * uint32(ba), ba, uint16(bits), 0}
	var hwo uintptr
	if res, _, _ := procWaveOutOpen.Call(uintptr(unsafe.Pointer(&hwo)), waveMapper, uintptr(unsafe.Pointer(&wfx)), 0, 0, 0); res != 0 || hwo == 0 {
		return fmt.Errorf("audio scrub: waveOutOpen failed: %d", res)
	}
	s.hWaveOut, s.outRate, s.outChannels, s.outBits = hwo, rate, channels, bits
	return nil
}

func (s *mfAudioScrubber) unprepareHeader() {
	if s.hWaveOut != 0 && s.hdrPrepared && s.unmanagedMem != 0 {
		_, _, _ = procWaveOutUnprepareHeader.Call(s.hWaveOut, s.unmanagedMem, unsafe.Sizeof(waveHdr{}))
	}
	s.hdrPrepared = false
}

func (s *mfAudioScrubber) closeWaveOut() {
	if s.hWaveOut == 0 {
		return
	}
	_, _, _ = procWaveOutReset.Call(s.hWaveOut)
	s.unprepareHeader()
	_, _, _ = procWaveOutClose.Call(s.hWaveOut)
	s.hWaveOut, s.outRate, s.outChannels, s.outBits = 0, 0, 0, 0
}

func (s *mfAudioScrubber) playPCM(pcm []byte, rate, channels, bits int) error {
	if len(pcm) == 0 || s.unmanagedMem == 0 {
		return nil
	}
	pcm = pcm[:min(len(pcm), audioScrubMaxBufferSize)]
	if err := s.ensureWaveOut(rate, channels, bits); err != nil {
		return err
	}
	_, _, _ = procWaveOutReset.Call(s.hWaveOut)
	s.unprepareHeader()
	hdrPtr, dataPtr := s.unmanagedMem, s.unmanagedMem+unsafe.Sizeof(waveHdr{})
	copy(unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&dataPtr))), len(pcm)), pcm)
	*(*waveHdr)(*(*unsafe.Pointer)(unsafe.Pointer(&hdrPtr))) = waveHdr{lpData: dataPtr, bufLen: uint32(len(pcm))}
	if res, _, _ := procWaveOutPrepareHeader.Call(s.hWaveOut, hdrPtr, unsafe.Sizeof(waveHdr{})); res != 0 {
		return fmt.Errorf("audio scrub: waveOutPrepareHeader failed: %d", res)
	}
	s.hdrPrepared = true
	if res, _, _ := procWaveOutWrite.Call(s.hWaveOut, hdrPtr, unsafe.Sizeof(waveHdr{})); res != 0 {
		s.unprepareHeader()
		return fmt.Errorf("audio scrub: waveOutWrite failed: %d", res)
	}
	return nil
}

func applyScrubEnvelopeAndGain(pcm []byte, sampleRate, channels int, volume float64) {
	bpf := channels * 2
	if bpf <= 0 || len(pcm) < bpf {
		return
	}
	totalFrames := len(pcm) / bpf
	fadeIn := min(int(float64(sampleRate)*audioScrubFadeInDur.Seconds()), totalFrames/2)
	fadeOut := min(int(float64(sampleRate)*audioScrubFadeOutDur.Seconds()), totalFrames/2)
	fadeOutStart := totalFrames - fadeOut
	invIn, invOut := 0.0, 0.0
	if fadeIn > 0 {
		invIn = volume / float64(fadeIn)
	}
	if fadeOut > 0 {
		invOut = volume / float64(fadeOut)
	}
	base := unsafe.Pointer(unsafe.SliceData(pcm))
	for f := range totalFrames {
		env := volume
		if f < fadeIn {
			env = float64(f) * invIn
		} else if f >= fadeOutStart {
			env = float64(totalFrames-1-f) * invOut
		}
		framePtr := unsafe.Add(base, uintptr(f*bpf))
		for ch := range channels {
			p := (*int16)(unsafe.Add(framePtr, uintptr(ch*2)))
			*p = int16(min(max(int(math.Round(float64(*p)*env)), math.MinInt16), math.MaxInt16))
		}
	}
}
