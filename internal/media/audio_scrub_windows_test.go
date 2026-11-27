//go:build windows && (amd64 || arm64)

package media

import (
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func writeTestSineWAV(t *testing.T, path string, sampleRate, channels int, dur time.Duration) {
	t.Helper()
	totalFrames := int(float64(sampleRate) * dur.Seconds())
	dataBytes := totalFrames * channels * 2
	buf := make([]byte, 44+dataBytes)

	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataBytes))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1)
	binary.LittleEndian.PutUint16(buf[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(buf[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(buf[28:32], uint32(sampleRate*channels*2))
	binary.LittleEndian.PutUint16(buf[32:34], uint16(channels*2))
	binary.LittleEndian.PutUint16(buf[34:36], 16)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataBytes))

	for f := range totalFrames {
		val := int16(12000 * math.Sin(2*math.Pi*440*float64(f)/float64(sampleRate)))
		for ch := range channels {
			off := 44 + (f*channels+ch)*2
			binary.LittleEndian.PutUint16(buf[off:off+2], uint16(val))
		}
	}
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMFAudioScrubber_RealDecodeEnvelopeAndEvict(t *testing.T) {
	dir := t.TempDir()
	wavPath := filepath.Join(dir, "tone.wav")
	writeTestSineWAV(t, wavPath, 48000, 2, 2*time.Second)

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	raw := NewAudioScrubber()
	s, ok := raw.(*mfAudioScrubber)
	if !ok {
		t.Fatalf("expected *mfAudioScrubber, got %T", raw)
	}
	defer s.Close()

	if err := s.ensureInit(); err != nil {
		t.Fatalf("ensureInit failed: %v", err)
	}

	r, err := s.acquireReader(wavPath)
	if err != nil {
		t.Fatalf("acquireReader failed: %v", err)
	}
	if r.sampleRate != 48000 || r.channels != 2 || r.bits != 16 {
		t.Fatalf("unexpected PCM format: rate=%d ch=%d bits=%d", r.sampleRate, r.channels, r.bits)
	}

	pcm, err := r.decodeGrain(500*time.Millisecond, audioScrubGrainDuration, nil, nil)
	if err != nil {
		t.Fatalf("decodeGrain failed: %v", err)
	}
	if len(pcm) == 0 {
		t.Fatal("expected non-empty decoded PCM grain")
	}

	applyScrubEnvelopeAndGain(pcm, r.sampleRate, r.channels, 0.5)
	// First and last sample must be smoothly ramped to 0 to prevent click/pop artifacts.
	first := int16(binary.LittleEndian.Uint16(pcm[0:2]))
	last := int16(binary.LittleEndian.Uint16(pcm[len(pcm)-4 : len(pcm)-2]))
	if first != 0 || last != 0 {
		t.Fatalf("expected fade-in/out endpoints to reach 0, got first=%d last=%d", first, last)
	}

	// Cooperative cancel returns ErrAudioScrubCanceled cleanly.
	_, err = r.decodeGrain(500*time.Millisecond, audioScrubGrainDuration, nil, func() bool { return true })
	if !errors.Is(err, ErrAudioScrubCanceled) {
		t.Fatalf("expected ErrAudioScrubCanceled, got %v", err)
	}

	// Exercise real winmm.dll waveOut pipeline at near-zero gain (silent) + Stop().
	if err := s.ScrubAudio(AudioScrubRequest{Path: wavPath, Target: 250 * time.Millisecond, Volume: 0.0001}); err != nil {
		t.Logf("waveOut ScrubAudio returned (acceptable on headless audio-less hosts): %v", err)
	}
	s.Stop()
	// Evict releases the Windows file handle cleanly.
	s.Evict(wavPath)
	if err := os.Remove(wavPath); err != nil {
		t.Fatalf("expected Evict to release file handle: %v", err)
	}
}
