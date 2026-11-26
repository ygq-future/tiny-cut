package media

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
)

const (
	maxDistinctSTTSDeltas = 4096
	sttsChunkEntries      = 512 // 512 * 8 = 4096 bytes per chunk read
)

var errMalformedBMFF = errors.New("malformed ISO BMFF box")

// STTSEntry represents one run-length entry in an ISO BMFF `stts` (Time-to-Sample) box.
type STTSEntry struct {
	Count uint32
	Delta uint32
}

type boxRange struct {
	boxType string
	start   int64 // payload start
	end     int64 // box end
}

type sttsAccumulator struct {
	totalSamples  uint64
	totalDuration float64
	hasFirst      bool
	firstDelta    uint32
	lastDelta     uint32
	deltaCounts   map[uint32]uint64
	mapOverflow   bool
}

func newSTTSAccumulator() sttsAccumulator {
	return sttsAccumulator{
		deltaCounts: make(map[uint32]uint64),
	}
}

func (a *sttsAccumulator) add(e STTSEntry) {
	if e.Count == 0 {
		return
	}
	if !a.hasFirst {
		a.firstDelta = e.Delta
		a.hasFirst = true
	}
	a.lastDelta = e.Delta
	cnt := uint64(e.Count)
	a.totalSamples += cnt
	a.totalDuration += float64(cnt) * float64(e.Delta)

	if a.mapOverflow {
		return
	}
	if _, exists := a.deltaCounts[e.Delta]; !exists && len(a.deltaCounts) >= maxDistinctSTTSDeltas {
		a.mapOverflow = true
		a.deltaCounts = nil
		return
	}
	a.deltaCounts[e.Delta] += cnt
}

func (a *sttsAccumulator) trimLayout() (interiorSamples uint64, interiorDuration float64, trimStart, trimEnd uint64) {
	if a.totalSamples >= 5 {
		return a.totalSamples - 2,
			a.totalDuration - float64(a.firstDelta) - float64(a.lastDelta),
			1,
			1
	}
	return a.totalSamples, a.totalDuration, 0, 0
}

func (a *sttsAccumulator) finalizeFromMap() (isVFR bool, ok bool) {
	if a.totalSamples < 4 {
		return false, false
	}
	interiorSamples, interiorDuration, trimStart, _ := a.trimLayout()
	if trimStart > 0 {
		decrementDeltaCount(a.deltaCounts, a.firstDelta)
		decrementDeltaCount(a.deltaCounts, a.lastDelta)
	}
	if len(a.deltaCounts) <= 1 {
		return false, true
	}

	var refDelta uint32
	var maxCount uint64
	for delta, cnt := range a.deltaCounts {
		if cnt > maxCount || (cnt == maxCount && delta < refDelta) {
			refDelta = delta
			maxCount = cnt
		}
	}

	var outlierSamples uint64
	var outlierDuration float64
	for delta, cnt := range a.deltaCounts {
		if isOutlierSTTSDelta(uint64(delta), uint64(refDelta)) {
			outlierSamples += cnt
			outlierDuration += float64(cnt) * float64(delta)
		}
	}
	return evalOutlierRatios(outlierSamples, outlierDuration, interiorSamples, interiorDuration), true
}

func (a *sttsAccumulator) overflowReferenceDelta() uint64 {
	interiorSamples, interiorDuration, _, _ := a.trimLayout()
	if interiorSamples == 0 || interiorDuration <= 0 {
		return 0
	}
	return uint64(math.Round(interiorDuration / float64(interiorSamples)))
}

type sttsOutlierPass2 struct {
	totalSamples uint64
	trimStart    uint64
	trimEnd      uint64
	refDelta     uint64
	seen         uint64
	outlierCount uint64
	outlierDur   float64
}

func newSTTSOutlierPass2(acc *sttsAccumulator) sttsOutlierPass2 {
	_, _, trimStart, trimEnd := acc.trimLayout()
	return sttsOutlierPass2{
		totalSamples: acc.totalSamples,
		trimStart:    trimStart,
		trimEnd:      trimEnd,
		refDelta:     acc.overflowReferenceDelta(),
	}
}

func (p *sttsOutlierPass2) add(e STTSEntry) {
	if e.Count == 0 {
		return
	}
	cnt := uint64(e.Count)
	start := max(p.seen, p.trimStart)
	end := min(p.seen+cnt, p.totalSamples-p.trimEnd)
	p.seen += cnt
	if end <= start {
		return
	}
	effective := end - start
	if isOutlierSTTSDelta(uint64(e.Delta), p.refDelta) {
		p.outlierCount += effective
		p.outlierDur += float64(effective) * float64(e.Delta)
	}
}

func (p *sttsOutlierPass2) result(interiorSamples uint64, interiorDuration float64) bool {
	return evalOutlierRatios(p.outlierCount, p.outlierDur, interiorSamples, interiorDuration)
}

func decrementDeltaCount(counts map[uint32]uint64, delta uint32) {
	c, ok := counts[delta]
	if !ok {
		return
	}
	if c <= 1 {
		delete(counts, delta)
		return
	}
	counts[delta] = c - 1
}

func isOutlierSTTSDelta(delta, ref uint64) bool {
	if delta == 0 || ref == 0 {
		return delta != ref
	}
	hi := max(delta, ref)
	lo := min(delta, ref)
	diff := hi - lo
	if diff <= 2 {
		return false
	}
	return float64(diff)/float64(hi) > 0.05
}

func evalOutlierRatios(outlierSamples uint64, outlierDuration float64, interiorSamples uint64, interiorDuration float64) bool {
	if outlierSamples < 2 || interiorSamples == 0 {
		return false
	}
	if float64(outlierSamples)/float64(interiorSamples) >= 0.02 {
		return true
	}
	return interiorDuration > 0 && outlierDuration/interiorDuration >= 0.02
}

// AnalyzeSTTSVFR evaluates run-length `stts` sample durations to distinguish true VFR
// streams from CFR streams with ±1/±2 tick timescale quantization or boundary truncation.
// It returns ok=false when fewer than 4 video samples are present.
func AnalyzeSTTSVFR(entries []STTSEntry) (isVFR bool, ok bool) {
	acc := newSTTSAccumulator()
	for _, e := range entries {
		acc.add(e)
	}
	if acc.totalSamples < 4 {
		return false, false
	}
	if !acc.mapOverflow {
		return acc.finalizeFromMap()
	}

	interiorSamples, interiorDuration, _, _ := acc.trimLayout()
	pass2 := newSTTSOutlierPass2(&acc)
	for _, e := range entries {
		pass2.add(e)
	}
	return pass2.result(interiorSamples, interiorDuration), true
}

// DetectMP4VFR inspects an MP4/MOV file's primary video `stts` box without spawning ffprobe.
// Returns ok=false when no usable video `stts` table is present (e.g. fragmented MP4 or corrupt header).
func DetectMP4VFR(filePath string) (isVFR bool, ok bool, err error) {
	f, err := os.Open(filePath)
	if err != nil {
		return false, false, err
	}
	defer func() {
		_ = f.Close()
	}()

	info, err := f.Stat()
	if err != nil {
		return false, false, err
	}
	return DetectMP4VFRReader(f, info.Size())
}

// DetectMP4VFRReader streams ISO BMFF boxes from r of known byte length size and analyzes
// the first usable video track's `stts` table for true variable frame rate timing.
func DetectMP4VFRReader(r io.ReadSeeker, size int64) (isVFR bool, ok bool, err error) {
	if size < 8 {
		return false, false, nil
	}

	moov, found, err := findFirstChildBox(r, 0, size, "moov")
	if err != nil {
		if errors.Is(err, errMalformedBMFF) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return false, false, nil
		}
		return false, false, err
	}
	if !found {
		return false, false, nil
	}

	offset := moov.start
	for offset < moov.end {
		child, nextOffset, err := readNextBoxHeader(r, offset, moov.end)
		if err != nil {
			if errors.Is(err, errMalformedBMFF) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return false, false, nil
			}
			return false, false, err
		}
		offset = nextOffset
		if child.boxType != "trak" {
			continue
		}

		vfr, usable, inspectErr := inspectTrakSTTS(r, child.start, child.end)
		if inspectErr != nil {
			if errors.Is(inspectErr, errMalformedBMFF) || errors.Is(inspectErr, io.EOF) || errors.Is(inspectErr, io.ErrUnexpectedEOF) {
				return false, false, nil
			}
			return false, false, inspectErr
		}
		if usable {
			return vfr, true, nil
		}
	}

	return false, false, nil
}

func inspectTrakSTTS(r io.ReadSeeker, trakStart, trakEnd int64) (isVFR bool, ok bool, err error) {
	mdia, found, err := findFirstChildBox(r, trakStart, trakEnd, "mdia")
	if err != nil || !found {
		return false, false, err
	}

	var isVideo bool
	var minfRange boxRange
	var hasMinf bool

	offset := mdia.start
	for offset < mdia.end {
		child, nextOffset, readErr := readNextBoxHeader(r, offset, mdia.end)
		if readErr != nil {
			return false, false, readErr
		}
		offset = nextOffset

		switch child.boxType {
		case "hdlr":
			handler, hdlrErr := readHandlerType(r, child.start, child.end)
			if hdlrErr != nil {
				return false, false, hdlrErr
			}
			isVideo = handler == "vide"
		case "minf":
			minfRange = child
			hasMinf = true
		}
	}

	if !isVideo || !hasMinf {
		return false, false, nil
	}

	stbl, found, err := findFirstChildBox(r, minfRange.start, minfRange.end, "stbl")
	if err != nil || !found {
		return false, false, err
	}
	stts, found, err := findFirstChildBox(r, stbl.start, stbl.end, "stts")
	if err != nil || !found {
		return false, false, err
	}

	return readSTTSAndAnalyze(r, stts.start, stts.end)
}

func readHandlerType(r io.ReadSeeker, start, end int64) (string, error) {
	if end-start < 12 {
		return "", nil
	}
	if _, err := r.Seek(start+8, io.SeekStart); err != nil {
		return "", err
	}
	var buf [4]byte
	if _, err := io.ReadFull(r, buf[:]); err != nil {
		return "", err
	}
	return string(buf[:]), nil
}

func readSTTSAndAnalyze(r io.ReadSeeker, start, end int64) (isVFR bool, ok bool, err error) {
	payloadSize := end - start
	if payloadSize < 8 {
		return false, false, nil
	}
	if _, err := r.Seek(start, io.SeekStart); err != nil {
		return false, false, err
	}

	var hdr [8]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return false, false, err
	}
	entryCount := binary.BigEndian.Uint32(hdr[4:8])
	maxEntries := uint64(payloadSize-8) / 8
	if uint64(entryCount) > maxEntries {
		return false, false, errMalformedBMFF
	}
	if entryCount == 0 {
		return false, false, nil
	}

	entriesOffset := start + 8
	var buf [sttsChunkEntries * 8]byte

	acc := newSTTSAccumulator()
	if err := streamSTTSEntries(r, entriesOffset, entryCount, buf[:], acc.add); err != nil {
		return false, false, err
	}
	if acc.totalSamples < 4 {
		return false, false, nil
	}
	if !acc.mapOverflow {
		vfr, usable := acc.finalizeFromMap()
		return vfr, usable, nil
	}

	interiorSamples, interiorDuration, _, _ := acc.trimLayout()
	pass2 := newSTTSOutlierPass2(&acc)
	if err := streamSTTSEntries(r, entriesOffset, entryCount, buf[:], pass2.add); err != nil {
		return false, false, err
	}
	return pass2.result(interiorSamples, interiorDuration), true, nil
}

func streamSTTSEntries(
	r io.ReadSeeker,
	entriesOffset int64,
	entryCount uint32,
	buf []byte,
	consume func(STTSEntry),
) error {
	if _, err := r.Seek(entriesOffset, io.SeekStart); err != nil {
		return err
	}
	remaining := uint64(entryCount)
	maxChunk := uint64(len(buf) / 8)
	for remaining > 0 {
		batch := min(remaining, maxChunk)
		bytesToRead := int(batch * 8)
		if _, err := io.ReadFull(r, buf[:bytesToRead]); err != nil {
			return err
		}
		for i := range int(batch) {
			off := i * 8
			consume(STTSEntry{
				Count: binary.BigEndian.Uint32(buf[off : off+4]),
				Delta: binary.BigEndian.Uint32(buf[off+4 : off+8]),
			})
		}
		remaining -= batch
	}
	return nil
}

func findFirstChildBox(r io.ReadSeeker, parentStart, parentEnd int64, targetType string) (boxRange, bool, error) {
	offset := parentStart
	for offset < parentEnd {
		child, nextOffset, err := readNextBoxHeader(r, offset, parentEnd)
		if err != nil {
			return boxRange{}, false, err
		}
		if child.boxType == targetType {
			return child, true, nil
		}
		offset = nextOffset
	}
	return boxRange{}, false, nil
}

func readNextBoxHeader(r io.ReadSeeker, offset, parentEnd int64) (boxRange, int64, error) {
	if parentEnd-offset < 8 {
		return boxRange{}, 0, errMalformedBMFF
	}
	if _, err := r.Seek(offset, io.SeekStart); err != nil {
		return boxRange{}, 0, err
	}

	var hdr [16]byte
	if _, err := io.ReadFull(r, hdr[:8]); err != nil {
		return boxRange{}, 0, err
	}

	size32 := binary.BigEndian.Uint32(hdr[:4])
	boxType := string(hdr[4:8])

	var hdrSize int64 = 8
	var boxSize int64

	switch size32 {
	case 0:
		boxSize = parentEnd - offset
	case 1:
		hdrSize = 16
		if parentEnd-offset < hdrSize {
			return boxRange{}, 0, errMalformedBMFF
		}
		if _, err := io.ReadFull(r, hdr[8:16]); err != nil {
			return boxRange{}, 0, err
		}
		largeSize := binary.BigEndian.Uint64(hdr[8:16])
		if largeSize > uint64(math.MaxInt64) {
			return boxRange{}, 0, errMalformedBMFF
		}
		boxSize = int64(largeSize)
	default:
		boxSize = int64(size32)
	}

	if boxSize < hdrSize || boxSize > parentEnd-offset {
		return boxRange{}, 0, errMalformedBMFF
	}

	end := offset + boxSize
	return boxRange{
		boxType: boxType,
		start:   offset + hdrSize,
		end:     end,
	}, end, nil
}
