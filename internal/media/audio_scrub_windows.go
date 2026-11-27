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
	audioScrubMaxReaders    = 3
	audioScrubGrainDuration = 65 * time.Millisecond
	audioScrubFadeInDur     = 6 * time.Millisecond
	audioScrubFadeOutDur    = 10 * time.Millisecond
	audioScrubSampleRate    = 48000
	audioScrubChannels      = 2
	audioScrubBitsPerSample = 16
	audioScrubMaxBufferSize = 65536
)

const (
	mfReaderFirstAudioStream = uintptr(0xfffffffd)
	waveMapper               = uintptr(0xffffffff)
	whdrDone                 = uint32(0x1)
	whdrPrepared             = uint32(0x2)
	waveFormatPCM            = uint16(1)
)

var (
	mfAudioOnce sync.Once
	mfAudioErr  error

	dllWinmm *syscall.LazyDLL

	procAudioCoTaskMemAlloc *syscall.LazyProc
	procAudioCoTaskMemFree  *syscall.LazyProc

	procWaveOutOpen            *syscall.LazyProc
	procWaveOutClose           *syscall.LazyProc
	procWaveOutPrepareHeader   *syscall.LazyProc
	procWaveOutUnprepareHeader *syscall.LazyProc
	procWaveOutWrite           *syscall.LazyProc
	procWaveOutReset           *syscall.LazyProc

	guidMFMediaTypeAudio        = mfGUID{0x73647561, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	guidMFAudioFormatPCM        = mfGUID{0x00000001, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	guidMFMTAudioNumChannels    = mfGUID{0x37e48bf5, 0x645e, 0x4c5b, [8]byte{0x89, 0xde, 0xad, 0xa9, 0xe2, 0x9b, 0x69, 0x6a}}
	guidMFMTAudioSamplesPerSec  = mfGUID{0x5faeeae7, 0x0290, 0x4c31, [8]byte{0x9e, 0x8a, 0xc5, 0x34, 0xf6, 0x8d, 0x9d, 0xba}}
	guidMFMTAudioAvgBytesPerSec = mfGUID{0x1aab75c8, 0xcfef, 0x451c, [8]byte{0xab, 0x95, 0xac, 0x03, 0x4b, 0x8e, 0x17, 0x31}}
	guidMFMTAudioBlockAlignment = mfGUID{0x322de230, 0x9eeb, 0x43bd, [8]byte{0xab, 0x7a, 0xff, 0x41, 0x22, 0x51, 0x54, 0x1d}}
	guidMFMTAudioBitsPerSample  = mfGUID{0xf2deb57f, 0x40fa, 0x4764, [8]byte{0xaa, 0x33, 0xed, 0x4f, 0x2d, 0x1f, 0xf6, 0x69}}
)

type waveFormatEx struct {
	wFormatTag      uint16
	nChannels       uint16
	nSamplesPerSec  uint32
	nAvgBytesPerSec uint32
	nBlockAlign     uint16
	wBitsPerSample  uint16
	cbSize          uint16
}

type waveHdr struct {
	lpData          uintptr
	dwBufferLength  uint32
	dwBytesRecorded uint32
	dwUser          uintptr
	dwFlags         uint32
	dwLoops         uint32
	lpNext          uintptr
	reserved        uintptr
}

func loadMFAudioScrub() error {
	if err := loadMFScrub(); err != nil {
		return err
	}
	mfAudioOnce.Do(func() {
		sysDir := mfSystemDir()
		dllWinmm = syscall.NewLazyDLL(sysDir + `\winmm.dll`)

		procAudioCoTaskMemAlloc = dllOle32.NewProc("CoTaskMemAlloc")
		procAudioCoTaskMemFree = dllOle32.NewProc("CoTaskMemFree")

		procWaveOutOpen = dllWinmm.NewProc("waveOutOpen")
		procWaveOutClose = dllWinmm.NewProc("waveOutClose")
		procWaveOutPrepareHeader = dllWinmm.NewProc("waveOutPrepareHeader")
		procWaveOutUnprepareHeader = dllWinmm.NewProc("waveOutUnprepareHeader")
		procWaveOutWrite = dllWinmm.NewProc("waveOutWrite")
		procWaveOutReset = dllWinmm.NewProc("waveOutReset")

		for _, p := range []*syscall.LazyProc{
			procAudioCoTaskMemAlloc,
			procAudioCoTaskMemFree,
			procWaveOutOpen,
			procWaveOutClose,
			procWaveOutPrepareHeader,
			procWaveOutUnprepareHeader,
			procWaveOutWrite,
			procWaveOutReset,
		} {
			if err := p.Find(); err != nil {
				mfAudioErr = fmt.Errorf("%w: %w", ErrAudioScrubUnsupported, err)
				return
			}
		}
	})
	return mfAudioErr
}

type mfAudioReader struct {
	key        string
	path       string
	reader     uintptr
	channels   int
	sampleRate int
	bits       int
	lastUsed   uint64
}

func (r *mfAudioReader) close() {
	mfRelease(&r.reader)
}

type mfAudioScrubber struct {
	maxReaders int
	readers    map[string]*mfAudioReader
	noAudio    map[string]bool
	useSeq     uint64
	comInited  bool
	closed     bool

	hWaveOut    uintptr
	outRate     int
	outChannels int
	outBits     int

	// Unmanaged heap block holding WAVEHDR followed by PCM bytes (GC-safe for async waveOutWrite).
	unmanagedMem uintptr
	hdrPrepared  bool

	pcmScratch []byte
}

// NewAudioScrubber constructs a Windows Media Foundation + waveOut audio scrub player
// for low-latency audible scrubbing when dragging timeline or asset scrub bars.
func NewAudioScrubber() AudioScrubber {
	return &mfAudioScrubber{
		maxReaders: audioScrubMaxReaders,
		readers:    make(map[string]*mfAudioReader),
		noAudio:    make(map[string]bool),
	}
}

func (s *mfAudioScrubber) ensureInit() error {
	if err := loadMFAudioScrub(); err != nil {
		return err
	}
	if !s.comInited {
		const (
			coinitMultithreaded = 0
			rpcEChangedMode     = 0x80010106
		)
		hr, _, _ := procMFScrubCoInitializeEx.Call(0, coinitMultithreaded)
		switch {
		case hr == 0 || hr == 1:
			s.comInited = true
		case uint32(hr) == rpcEChangedMode:
		case mfFailed(hr):
			return fmt.Errorf("audio scrub: CoInitializeEx: %#x", uint32(hr))
		}
	}
	if s.unmanagedMem == 0 {
		total := unsafe.Sizeof(waveHdr{}) + audioScrubMaxBufferSize
		ptr, _, _ := procAudioCoTaskMemAlloc.Call(total)
		if ptr == 0 {
			return errors.New("audio scrub: CoTaskMemAlloc failed")
		}
		s.unmanagedMem = ptr
	}
	return nil
}

func (s *mfAudioScrubber) Stop() {
	if s.hWaveOut == 0 {
		return
	}
	_, _, _ = procWaveOutReset.Call(s.hWaveOut)
	s.unprepareHeader()
}

func (s *mfAudioScrubber) Evict(path string) {
	key := NormalizePathKey(path)
	if key == "" {
		return
	}
	delete(s.noAudio, key)
	if r, ok := s.readers[key]; ok {
		r.close()
		delete(s.readers, key)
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
	for k, r := range s.readers {
		r.close()
		delete(s.readers, k)
	}
	if s.comInited && procMFScrubCoUninitialize != nil {
		_, _, _ = procMFScrubCoUninitialize.Call()
		s.comInited = false
	}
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

	target := max(req.Target, 0)
	pcm, err := r.decodeGrain(target, audioScrubGrainDuration, s.pcmScratch[:0], req.ShouldCancel)
	if err != nil {
		if errors.Is(err, ErrAudioScrubCanceled) {
			return err
		}
		s.Evict(req.Path)
		return err
	}
	s.pcmScratch = pcm[:0]
	if len(pcm) == 0 {
		return nil
	}

	applyScrubEnvelopeAndGain(pcm, r.sampleRate, r.channels, min(max(req.Volume, 0), 1))
	return s.playPCM(pcm, r.sampleRate, r.channels, r.bits)
}

func (s *mfAudioScrubber) acquireReader(path string) (*mfAudioReader, error) {
	key := NormalizePathKey(path)
	s.useSeq++

	if existing, ok := s.readers[key]; ok {
		existing.lastUsed = s.useSeq
		return existing, nil
	}

	for len(s.readers) >= s.maxReaders {
		var oldestKey string
		var oldestSeq uint64 = math.MaxUint64
		for k, r := range s.readers {
			if r.lastUsed < oldestSeq {
				oldestSeq = r.lastUsed
				oldestKey = k
			}
		}
		if oldestKey == "" {
			break
		}
		s.readers[oldestKey].close()
		delete(s.readers, oldestKey)
	}

	opened, err := openMFAudioReader(key, path)
	if err != nil {
		return nil, err
	}
	opened.lastUsed = s.useSeq
	s.readers[key] = opened
	return opened, nil
}

func openMFAudioReader(key, path string) (*mfAudioReader, error) {
	urlPtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, fmt.Errorf("audio scrub: invalid path: %w", err)
	}

	var reader uintptr
	if hr, _, _ := procMFScrubCreateReaderURL.Call(
		uintptr(unsafe.Pointer(urlPtr)),
		0,
		uintptr(unsafe.Pointer(&reader)),
	); mfFailed(hr) {
		return nil, fmt.Errorf("audio scrub: MFCreateSourceReaderFromURL: %#x", uint32(hr))
	}

	r := &mfAudioReader{
		key:    key,
		path:   path,
		reader: reader,
	}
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
	var mt uintptr
	if hr, _, _ := procMFScrubCreateMediaType.Call(uintptr(unsafe.Pointer(&mt))); mfFailed(hr) {
		return fmt.Errorf("audio scrub: MFCreateMediaType: %#x", uint32(hr))
	}
	defer mfRelease(&mt)

	mfCall(mt, vtAttrSetGUID, uintptr(unsafe.Pointer(&guidMFMTMajorType)), uintptr(unsafe.Pointer(&guidMFMediaTypeAudio)))
	mfCall(mt, vtAttrSetGUID, uintptr(unsafe.Pointer(&guidMFMTSubtype)), uintptr(unsafe.Pointer(&guidMFAudioFormatPCM)))
	mfCall(mt, vtAttrSetUINT32, uintptr(unsafe.Pointer(&guidMFMTAudioBitsPerSample)), audioScrubBitsPerSample)
	mfCall(mt, vtAttrSetUINT32, uintptr(unsafe.Pointer(&guidMFMTAudioNumChannels)), audioScrubChannels)
	mfCall(mt, vtAttrSetUINT32, uintptr(unsafe.Pointer(&guidMFMTAudioSamplesPerSec)), audioScrubSampleRate)
	blockAlign := uint32(audioScrubChannels * (audioScrubBitsPerSample / 8))
	mfCall(mt, vtAttrSetUINT32, uintptr(unsafe.Pointer(&guidMFMTAudioBlockAlignment)), uintptr(blockAlign))
	mfCall(mt, vtAttrSetUINT32, uintptr(unsafe.Pointer(&guidMFMTAudioAvgBytesPerSec)), uintptr(audioScrubSampleRate*blockAlign))

	if hr := mfCall(r.reader, vtReaderSetCurrentMediaType, mfReaderFirstAudioStream, 0, mt); mfFailed(hr) {
		// Fallback to minimal PCM request if source refuses explicit rate/channel conversion.
		var mtFallback uintptr
		if hr2, _, _ := procMFScrubCreateMediaType.Call(uintptr(unsafe.Pointer(&mtFallback))); mfFailed(hr2) {
			return fmt.Errorf("audio scrub: SetCurrentMediaType(PCM): %#x", uint32(hr))
		}
		defer mfRelease(&mtFallback)
		mfCall(mtFallback, vtAttrSetGUID, uintptr(unsafe.Pointer(&guidMFMTMajorType)), uintptr(unsafe.Pointer(&guidMFMediaTypeAudio)))
		mfCall(mtFallback, vtAttrSetGUID, uintptr(unsafe.Pointer(&guidMFMTSubtype)), uintptr(unsafe.Pointer(&guidMFAudioFormatPCM)))
		mfCall(mtFallback, vtAttrSetUINT32, uintptr(unsafe.Pointer(&guidMFMTAudioBitsPerSample)), audioScrubBitsPerSample)
		if hr2 := mfCall(r.reader, vtReaderSetCurrentMediaType, mfReaderFirstAudioStream, 0, mtFallback); mfFailed(hr2) {
			return fmt.Errorf("audio scrub: SetCurrentMediaType(PCM fallback): %#x", uint32(hr2))
		}
	}

	var cur uintptr
	if hr := mfCall(r.reader, vtReaderGetCurrentMediaType, mfReaderFirstAudioStream, uintptr(unsafe.Pointer(&cur))); mfFailed(hr) {
		return fmt.Errorf("audio scrub: GetCurrentMediaType: %#x", uint32(hr))
	}
	defer mfRelease(&cur)

	var ch, rate, bits uint32
	if mfFailed(mfCall(cur, vtAttrGetUINT32, uintptr(unsafe.Pointer(&guidMFMTAudioNumChannels)), uintptr(unsafe.Pointer(&ch)))) {
		ch = audioScrubChannels
	}
	if mfFailed(mfCall(cur, vtAttrGetUINT32, uintptr(unsafe.Pointer(&guidMFMTAudioSamplesPerSec)), uintptr(unsafe.Pointer(&rate)))) {
		rate = audioScrubSampleRate
	}
	if mfFailed(mfCall(cur, vtAttrGetUINT32, uintptr(unsafe.Pointer(&guidMFMTAudioBitsPerSample)), uintptr(unsafe.Pointer(&bits)))) {
		bits = audioScrubBitsPerSample
	}
	if ch == 0 || ch > 8 || rate < 8000 || bits != 16 {
		return fmt.Errorf("audio scrub: unsupported PCM output %dHz %dch %dbit", rate, ch, bits)
	}
	r.channels = int(ch)
	r.sampleRate = int(rate)
	r.bits = int(bits)
	return nil
}

func (r *mfAudioReader) decodeGrain(
	target time.Duration,
	grainDur time.Duration,
	dst []byte,
	shouldCancel func() bool,
) ([]byte, error) {
	hns := max(int64(target/100), 0)
	pv := propVariantI8{vt: vtI8, val: hns}
	if hr := mfCall(r.reader, vtReaderSetCurrentPosition, uintptr(unsafe.Pointer(&guidNull)), uintptr(unsafe.Pointer(&pv))); mfFailed(hr) {
		return nil, fmt.Errorf("audio scrub: SetCurrentPosition(%d): %#x", hns, uint32(hr))
	}

	bytesPerFrame := r.channels * (r.bits / 8)
	wantFrames := int(float64(r.sampleRate) * grainDur.Seconds())
	wantBytes := min(max(wantFrames*bytesPerFrame, bytesPerFrame), audioScrubMaxBufferSize)
	wantBytes = (wantBytes / bytesPerFrame) * bytesPerFrame

	out := dst[:0]
	for iter := 0; iter < 16 && len(out) < wantBytes; iter++ {
		if shouldCancel != nil && shouldCancel() {
			return nil, ErrAudioScrubCanceled
		}
		var actualStream uint32
		var flags uint32
		var tsHNS int64
		var sample uintptr
		hr := mfCall(
			r.reader,
			vtReaderReadSample,
			mfReaderFirstAudioStream,
			0,
			uintptr(unsafe.Pointer(&actualStream)),
			uintptr(unsafe.Pointer(&flags)),
			uintptr(unsafe.Pointer(&tsHNS)),
			uintptr(unsafe.Pointer(&sample)),
		)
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
		if sample == 0 {
			if flags&mfReaderFlagEndOfStream != 0 {
				break
			}
			continue
		}

		var buf uintptr
		if hr := mfCall(sample, vtSampleConvertToContiguousBuffer, uintptr(unsafe.Pointer(&buf))); !mfFailed(hr) && buf != 0 {
			var ptr uintptr
			var maxLen, curLen uint32
			if hr := mfCall(buf, vtBufferLock, uintptr(unsafe.Pointer(&ptr)), uintptr(unsafe.Pointer(&maxLen)), uintptr(unsafe.Pointer(&curLen))); !mfFailed(hr) && ptr != 0 && curLen > 0 {
				chunk := unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&ptr))), int(curLen))
				remain := wantBytes - len(out)
				if len(chunk) > remain {
					chunk = chunk[:remain]
				}
				// Keep frame alignment.
				aligned := (len(chunk) / bytesPerFrame) * bytesPerFrame
				if aligned > 0 {
					out = append(out, chunk[:aligned]...)
				}
				mfCall(buf, vtBufferUnlock)
			}
			mfRelease(&buf)
		}
		mfRelease(&sample)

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

	blockAlign := uint16(channels * (bits / 8))
	wfx := waveFormatEx{
		wFormatTag:      waveFormatPCM,
		nChannels:       uint16(channels),
		nSamplesPerSec:  uint32(rate),
		nAvgBytesPerSec: uint32(rate) * uint32(blockAlign),
		nBlockAlign:     blockAlign,
		wBitsPerSample:  uint16(bits),
		cbSize:          0,
	}

	var hwo uintptr
	res, _, _ := procWaveOutOpen.Call(
		uintptr(unsafe.Pointer(&hwo)),
		waveMapper,
		uintptr(unsafe.Pointer(&wfx)),
		0,
		0,
		0,
	)
	if res != 0 || hwo == 0 {
		return fmt.Errorf("audio scrub: waveOutOpen failed: %d", res)
	}
	s.hWaveOut = hwo
	s.outRate = rate
	s.outChannels = channels
	s.outBits = bits
	return nil
}

func (s *mfAudioScrubber) unprepareHeader() {
	if s.hWaveOut == 0 || !s.hdrPrepared || s.unmanagedMem == 0 {
		s.hdrPrepared = false
		return
	}
	_, _, _ = procWaveOutUnprepareHeader.Call(s.hWaveOut, s.unmanagedMem, unsafe.Sizeof(waveHdr{}))
	s.hdrPrepared = false
}

func (s *mfAudioScrubber) closeWaveOut() {
	if s.hWaveOut == 0 {
		return
	}
	_, _, _ = procWaveOutReset.Call(s.hWaveOut)
	s.unprepareHeader()
	_, _, _ = procWaveOutClose.Call(s.hWaveOut)
	s.hWaveOut = 0
	s.outRate = 0
	s.outChannels = 0
	s.outBits = 0
}

func (s *mfAudioScrubber) playPCM(pcm []byte, rate, channels, bits int) error {
	if len(pcm) == 0 || s.unmanagedMem == 0 {
		return nil
	}
	if len(pcm) > audioScrubMaxBufferSize {
		pcm = pcm[:audioScrubMaxBufferSize]
	}
	if err := s.ensureWaveOut(rate, channels, bits); err != nil {
		return err
	}

	// Halt any prior scrub grain before queueing the latest one so audio never lags behind cursor.
	_, _, _ = procWaveOutReset.Call(s.hWaveOut)
	s.unprepareHeader()

	hdrPtr := s.unmanagedMem
	dataPtr := s.unmanagedMem + unsafe.Sizeof(waveHdr{})
	dst := unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&dataPtr))), len(pcm))
	copy(dst, pcm)

	hdr := (*waveHdr)(*(*unsafe.Pointer)(unsafe.Pointer(&hdrPtr)))
	*hdr = waveHdr{
		lpData:         dataPtr,
		dwBufferLength: uint32(len(pcm)),
	}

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
	bytesPerFrame := channels * 2
	if bytesPerFrame <= 0 || len(pcm) < bytesPerFrame {
		return
	}
	totalFrames := len(pcm) / bytesPerFrame
	fadeInFrames := min(int(float64(sampleRate)*audioScrubFadeInDur.Seconds()), totalFrames/2)
	fadeOutFrames := min(int(float64(sampleRate)*audioScrubFadeOutDur.Seconds()), totalFrames/2)

	for f := range totalFrames {
		env := volume
		if fadeInFrames > 0 && f < fadeInFrames {
			env *= float64(f) / float64(fadeInFrames)
		}
		if fadeOutFrames > 0 && f >= totalFrames-fadeOutFrames {
			rem := totalFrames - 1 - f
			env *= float64(rem) / float64(fadeOutFrames)
		}
		for ch := range channels {
			off := (f*channels + ch) * 2
			raw := int16(uint16(pcm[off]) | uint16(pcm[off+1])<<8)
			scaled := int(math.Round(float64(raw) * env))
			if scaled > math.MaxInt16 {
				scaled = math.MaxInt16
			} else if scaled < math.MinInt16 {
				scaled = math.MinInt16
			}
			v := uint16(int16(scaled))
			pcm[off] = byte(v)
			pcm[off+1] = byte(v >> 8)
		}
	}
}
