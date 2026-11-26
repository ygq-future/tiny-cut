package media

import (
	"bytes"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestAnalyzeSTTSVFR(t *testing.T) {
	t.Parallel()

	overflowEntries := make([]STTSEntry, maxDistinctSTTSDeltas+120)
	for i := range overflowEntries {
		overflowEntries[i] = STTSEntry{Count: 1, Delta: uint32(1000 + i)}
	}

	tests := []struct {
		name    string
		entries []STTSEntry
		wantVFR bool
		wantOK  bool
	}{
		{
			name:    "empty entries",
			entries: nil,
			wantVFR: false,
			wantOK:  false,
		},
		{
			name:    "fewer than 4 samples",
			entries: []STTSEntry{{Count: 3, Delta: 3000}},
			wantVFR: false,
			wantOK:  false,
		},
		{
			name:    "single delta CFR",
			entries: []STTSEntry{{Count: 512, Delta: 1000}},
			wantVFR: false,
			wantOK:  true,
		},
		{
			name: "CFR with truncated first and last frames",
			entries: []STTSEntry{
				{Count: 1, Delta: 450},
				{Count: 512, Delta: 1000},
				{Count: 1, Delta: 128},
			},
			wantVFR: false,
			wantOK:  true,
		},
		{
			name: "CFR 60fps in 1000Hz Bresenham +/-1 tick",
			entries: func() []STTSEntry {
				out := make([]STTSEntry, 0, 120)
				for range 60 {
					out = append(out,
						STTSEntry{Count: 2, Delta: 17},
						STTSEntry{Count: 1, Delta: 16},
					)
				}
				return out
			}(),
			wantVFR: false,
			wantOK:  true,
		},
		{
			name: "CFR 29.97fps in 1000Hz +/-1 tick",
			entries: func() []STTSEntry {
				out := make([]STTSEntry, 0, 100)
				for range 50 {
					out = append(out,
						STTSEntry{Count: 2, Delta: 33},
						STTSEntry{Count: 1, Delta: 34},
					)
				}
				return out
			}(),
			wantVFR: false,
			wantOK:  true,
		},
		{
			name: "CFR with 1 mid-stream glitch frame only",
			entries: []STTSEntry{
				{Count: 200, Delta: 3000},
				{Count: 1, Delta: 9000},
				{Count: 200, Delta: 3000},
			},
			wantVFR: false,
			wantOK:  true,
		},
		{
			name: "mild clock drift under 5 percent",
			entries: []STTSEntry{
				{Count: 300, Delta: 3000},
				{Count: 300, Delta: 3020},
			},
			wantVFR: false,
			wantOK:  true,
		},
		{
			name: "surveillance multi-rate VFR",
			entries: []STTSEntry{
				{Count: 4000, Delta: 5420},
				{Count: 2000, Delta: 6320},
				{Count: 700, Delta: 10840},
			},
			wantVFR: true,
			wantOK:  true,
		},
		{
			name: "static-screen pause VFR detected by duration ratio",
			entries: []STTSEntry{
				{Count: 500, Delta: 3000},
				{Count: 3, Delta: 135000}, // 3 long 1.5s frames (<2% frame count, >20% duration)
				{Count: 500, Delta: 3000},
			},
			wantVFR: true,
			wantOK:  true,
		},
		{
			name: "two-speed 50/50 VFR (30fps and 24fps)",
			entries: []STTSEntry{
				{Count: 300, Delta: 3000},
				{Count: 300, Delta: 3750},
			},
			wantVFR: true,
			wantOK:  true,
		},
		{
			name:    "overflow over 4096 distinct deltas",
			entries: overflowEntries,
			wantVFR: true,
			wantOK:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotVFR, gotOK := AnalyzeSTTSVFR(tc.entries)
			if gotVFR != tc.wantVFR || gotOK != tc.wantOK {
				t.Fatalf("AnalyzeSTTSVFR() = (%v, %v), want (%v, %v)", gotVFR, gotOK, tc.wantVFR, tc.wantOK)
			}
		})
	}
}

func TestDetectMP4VFRReader(t *testing.T) {
	t.Parallel()

	vfrEntries := []STTSEntry{
		{Count: 300, Delta: 5420},
		{Count: 150, Delta: 6320},
		{Count: 80, Delta: 10840},
	}
	cfrEntries := []STTSEntry{
		{Count: 1, Delta: 2900},
		{Count: 240, Delta: 3000},
		{Count: 1, Delta: 1500},
	}

	t.Run("moov before mdat VFR", func(t *testing.T) {
		data := concatBoxes(
			makeBox("ftyp", make([]byte, 16)),
			makeBox("moov", makeVideoTrakBox(vfrEntries)),
			makeBox("mdat", make([]byte, 64)),
		)
		vfr, ok, err := DetectMP4VFRReader(bytes.NewReader(data), int64(len(data)))
		if err != nil || !ok || !vfr {
			t.Fatalf("got (%v, %v, %v), want (true, true, nil)", vfr, ok, err)
		}
	})

	t.Run("moov after 64-bit largesize mdat and size32==0 moov", func(t *testing.T) {
		moovPayload := makeVideoTrakBox(cfrEntries)
		var buf bytes.Buffer
		buf.Write(makeBox("ftyp", make([]byte, 12)))
		buf.Write(makeLargeBox("mdat", make([]byte, 32)))
		// size32 == 0 box extending to EOF
		var hdr [8]byte
		binary.BigEndian.PutUint32(hdr[:4], 0)
		copy(hdr[4:8], "moov")
		buf.Write(hdr[:])
		buf.Write(moovPayload)

		data := buf.Bytes()
		vfr, ok, err := DetectMP4VFRReader(bytes.NewReader(data), int64(len(data)))
		if err != nil || !ok || vfr {
			t.Fatalf("got (%v, %v, %v), want (false, true, nil)", vfr, ok, err)
		}
	})

	t.Run("skips sound track and 1-sample cover art video track", func(t *testing.T) {
		soundTrak := makeTrakBox("soun", []STTSEntry{{Count: 500, Delta: 1024}}, true)
		coverTrak := makeTrakBox("vide", []STTSEntry{{Count: 1, Delta: 90000}}, true)
		mainTrak := makeTrakBox("vide", vfrEntries, false) // minf before hdlr!
		data := concatBoxes(
			makeBox("ftyp", make([]byte, 12)),
			makeBox("moov", concatBoxes(soundTrak, coverTrak, mainTrak)),
		)
		vfr, ok, err := DetectMP4VFRReader(bytes.NewReader(data), int64(len(data)))
		if err != nil || !ok || !vfr {
			t.Fatalf("got (%v, %v, %v), want (true, true, nil)", vfr, ok, err)
		}
	})

	t.Run("reader pass 2 overflow path", func(t *testing.T) {
		entries := make([]STTSEntry, maxDistinctSTTSDeltas+64)
		for i := range entries {
			entries[i] = STTSEntry{Count: 1, Delta: uint32(1000 + i)}
		}
		data := makeBox("moov", makeVideoTrakBox(entries))
		vfr, ok, err := DetectMP4VFRReader(bytes.NewReader(data), int64(len(data)))
		if err != nil || !ok || !vfr {
			t.Fatalf("got (%v, %v, %v), want (true, true, nil)", vfr, ok, err)
		}
	})

	t.Run("fragmented MP4 empty stts returns ok=false", func(t *testing.T) {
		data := makeBox("moov", makeVideoTrakBox(nil))
		vfr, ok, err := DetectMP4VFRReader(bytes.NewReader(data), int64(len(data)))
		if err != nil || ok || vfr {
			t.Fatalf("got (%v, %v, %v), want (false, false, nil)", vfr, ok, err)
		}
	})

	t.Run("malformed huge entry_count or non-MP4 does not OOM or panic", func(t *testing.T) {
		// Forge an stts box claiming entry_count = 0xFFFFFFFF inside a tiny 16-byte payload.
		sttsPayload := make([]byte, 16)
		binary.BigEndian.PutUint32(sttsPayload[4:8], 0xFFFFFFFF)
		minf := makeBox("minf", makeBox("stbl", makeBox("stts", sttsPayload)))
		hdlr := makeHandlerBox("vide")
		data := makeBox("moov", makeBox("trak", makeBox("mdia", concatBoxes(hdlr, minf))))
		vfr, ok, err := DetectMP4VFRReader(bytes.NewReader(data), int64(len(data)))
		if err != nil || ok || vfr {
			t.Fatalf("got (%v, %v, %v), want (false, false, nil)", vfr, ok, err)
		}

		junk := []byte("this is definitely not an mp4 container file")
		vfr, ok, err = DetectMP4VFRReader(bytes.NewReader(junk), int64(len(junk)))
		if err != nil || ok || vfr {
			t.Fatalf("junk input got (%v, %v, %v), want (false, false, nil)", vfr, ok, err)
		}
	})
}

func TestDetectMP4VFR_FileAndRealFFmpegCFR(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	synPath := filepath.Join(tmpDir, "synthetic_vfr.mp4")
	synData := concatBoxes(
		makeBox("ftyp", make([]byte, 12)),
		makeBox("moov", makeVideoTrakBox([]STTSEntry{
			{Count: 200, Delta: 5420},
			{Count: 100, Delta: 10840},
		})),
	)
	if err := os.WriteFile(synPath, synData, 0o644); err != nil {
		t.Fatal(err)
	}
	vfr, ok, err := DetectMP4VFR(synPath)
	if err != nil || !ok || !vfr {
		t.Fatalf("DetectMP4VFR(synthetic VFR) = (%v, %v, %v), want (true, true, nil)", vfr, ok, err)
	}

	bins := DiscoverBinaries(DiscoverOptions{})
	if !bins.Ready() {
		t.Skip("ffmpeg/ffprobe not found on host; skipping live CFR integration check")
	}

	cfrPath := filepath.Join(tmpDir, "ffmpeg_cfr.mp4")
	cmd := exec.CommandContext(
		t.Context(),
		bins.FFmpeg,
		"-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=size=320x240:rate=30:duration=1.2",
		"-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo:d=1.2",
		"-fps_mode", "cfr", "-r", "30",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest",
		cfrPath,
	)
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		t.Fatalf("generate test CFR mp4 failed: %v\n%s", runErr, string(out))
	}

	vfr, ok, err = DetectMP4VFR(cfrPath)
	if err != nil || !ok || vfr {
		t.Fatalf("DetectMP4VFR(real FFmpeg CFR) = (%v, %v, %v), want (false, true, nil)", vfr, ok, err)
	}

	probed, probeErr := ProbeFile(t.Context(), bins.FFprobe, cfrPath)
	if probeErr != nil {
		t.Fatalf("ProbeFile(real FFmpeg CFR) failed: %v", probeErr)
	}
	if probed.IsVFR || probed.Health != HealthNative {
		t.Fatalf("expected CFR MP4 to remain HealthNative (IsVFR=false), got health=%q isVFR=%v reasons=%v",
			probed.Health, probed.IsVFR, probed.Reasons)
	}
}

func makeVideoTrakBox(entries []STTSEntry) []byte {
	return makeTrakBox("vide", entries, true)
}

func makeTrakBox(handler string, entries []STTSEntry, hdlrFirst bool) []byte {
	hdlr := makeHandlerBox(handler)
	sttsPayload := make([]byte, 8+len(entries)*8)
	binary.BigEndian.PutUint32(sttsPayload[4:8], uint32(len(entries)))
	for i, e := range entries {
		off := 8 + i*8
		binary.BigEndian.PutUint32(sttsPayload[off:off+4], e.Count)
		binary.BigEndian.PutUint32(sttsPayload[off+4:off+8], e.Delta)
	}
	minf := makeBox("minf", makeBox("stbl", makeBox("stts", sttsPayload)))
	var mdiaChildren []byte
	if hdlrFirst {
		mdiaChildren = concatBoxes(hdlr, minf)
	} else {
		mdiaChildren = concatBoxes(minf, hdlr)
	}
	return makeBox("trak", makeBox("mdia", mdiaChildren))
}

func makeHandlerBox(handler string) []byte {
	payload := make([]byte, 24)
	copy(payload[8:12], handler)
	return makeBox("hdlr", payload)
}

func makeBox(boxType string, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(out[:4], uint32(len(out)))
	copy(out[4:8], boxType)
	copy(out[8:], payload)
	return out
}

func makeLargeBox(boxType string, payload []byte) []byte {
	out := make([]byte, 16+len(payload))
	binary.BigEndian.PutUint32(out[:4], 1)
	copy(out[4:8], boxType)
	binary.BigEndian.PutUint64(out[8:16], uint64(len(out)))
	copy(out[16:], payload)
	return out
}

func concatBoxes(chunks ...[]byte) []byte {
	total := 0
	for _, c := range chunks {
		total += len(c)
	}
	out := make([]byte, 0, total)
	for _, c := range chunks {
		out = append(out, c...)
	}
	return out
}
