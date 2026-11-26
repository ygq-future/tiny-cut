package media

import (
	"errors"
	"os"
	"slices"
	"testing"
	"time"
)

func WriteTestDummyFile(path string) error {
	return os.WriteFile(path, []byte("stub"), 0o644)
}

func TestParseFractionAndDetectVFR(t *testing.T) {
	if got := ParseFraction("30000/1001"); got < 29.96 || got > 29.98 {
		t.Fatalf("unexpected fraction for 30000/1001: %v", got)
	}
	if got := ParseFraction("0/0"); got != 0 {
		t.Fatalf("expected 0 for 0/0, got %v", got)
	}
	if got := ParseFraction("60"); got != 60 {
		t.Fatalf("expected 60 for scalar 60, got %v", got)
	}

	if DetectVFR(29.97, 30000.0/1001.0) {
		t.Fatal("expected 29.97 vs 30000/1001 to be treated as CFR")
	}
	if !DetectVFR(28.5, 30.0) {
		t.Fatal("expected >2% deviation between avg_frame_rate and r_frame_rate to be VFR")
	}
	if !DetectVFR(30.0, 1000.0) {
		t.Fatal("expected 1000fps timebase with 30fps avg to be flagged as VFR")
	}
}

func TestParseFFprobeJSONAndDiagnoseHealth(t *testing.T) {
	t.Run("native CFR MP4", func(t *testing.T) {
		raw := []byte(`{
			"streams": [
				{"codec_type":"video","codec_name":"h264","width":1920,"height":1080,"pix_fmt":"yuv420p","avg_frame_rate":"30/1","r_frame_rate":"30/1","duration":"12.50"},
				{"codec_type":"audio","codec_name":"aac","sample_rate":"48000","channels":2}
			],
			"format": {"format_name":"mov,mp4,m4a,3gp,3g2,mj2","duration":"12.50","bit_rate":"4000000","start_time":"0.000"}
		}`)
		res, err := ParseFFprobeJSON("clip.mp4", raw)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Health != HealthNative {
			t.Fatalf("expected HealthNative, got %q (reasons=%v)", res.Health, res.Reasons)
		}
		if got := FormatSpecSummary(res); got != "1080p · 30fps · H.264" {
			t.Fatalf("unexpected spec summary: %q", got)
		}
	})

	t.Run("MKV CFR H264+AAC remuxable", func(t *testing.T) {
		raw := []byte(`{
			"streams": [
				{"codec_type":"video","codec_name":"h264","width":1280,"height":720,"avg_frame_rate":"60/1","r_frame_rate":"60/1"},
				{"codec_type":"audio","codec_name":"aac","sample_rate":"48000","channels":2}
			],
			"format": {"format_name":"matroska,webm","duration":"45.00","start_time":"0.000"}
		}`)
		res, err := ParseFFprobeJSON("capture.mkv", raw)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Health != HealthRemux {
			t.Fatalf("expected HealthRemux, got %q (reasons=%v)", res.Health, res.Reasons)
		}
	})

	t.Run("VFR MP4 needs CFR transcode", func(t *testing.T) {
		raw := []byte(`{
			"streams": [
				{"codec_type":"video","codec_name":"h264","width":1920,"height":1080,"avg_frame_rate":"27.4","r_frame_rate":"30/1"}
			],
			"format": {"format_name":"mov,mp4,m4a,3gp,3g2,mj2","duration":"10.00","start_time":"0.000"}
		}`)
		res, err := ParseFFprobeJSON("screen_vfr.mp4", raw)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Health != HealthTranscode || !res.IsVFR {
			t.Fatalf("expected HealthTranscode with IsVFR=true, got %q / %v", res.Health, res.IsVFR)
		}
	})

	t.Run("skips attached cover art stream", func(t *testing.T) {
		raw := []byte(`{
			"streams": [
				{"codec_type":"video","codec_name":"mjpeg","width":500,"height":500,"disposition":{"attached_pic":1}},
				{"codec_type":"video","codec_name":"h264","width":1080,"height":1920,"avg_frame_rate":"30000/1001","r_frame_rate":"30000/1001"}
			],
			"format": {"format_name":"mov,mp4,m4a,3gp,3g2,mj2","duration":"8.00"}
		}`)
		res, err := ParseFFprobeJSON("vertical.mp4", raw)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Width != 1080 || res.Height != 1920 || res.Health != HealthNative {
			t.Fatalf("expected 1080x1920 HealthNative after skipping cover art, got %+v", res)
		}
		if got := FormatSpecSummary(res); got != "1080x1920 · 29.97fps · H.264" {
			t.Fatalf("unexpected vertical spec summary: %q", got)
		}
	})

	t.Run("audio only returns ProbeErrNotVideo", func(t *testing.T) {
		raw := []byte(`{
			"streams": [{"codec_type":"audio","codec_name":"aac"}],
			"format": {"format_name":"mp3","duration":"5.00"}
		}`)
		_, err := ParseFFprobeJSON("audio.mp4", raw)
		var pErr *ProbeError
		if !errors.As(err, &pErr) || pErr.Kind != ProbeErrNotVideo {
			t.Fatalf("expected ProbeErrNotVideo, got %v", err)
		}
	})
}

func TestSpecsDifferAndFormatDuration(t *testing.T) {
	a := ProbeResult{Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30}
	b := ProbeResult{Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 29.97}
	c := ProbeResult{Width: 1280, Height: 720, VideoCodec: "h264", AvgFrameRate: 30}
	d := ProbeResult{Width: 1920, Height: 1080, VideoCodec: "hevc", AvgFrameRate: 30}

	if SpecsDiffer(a, b) {
		t.Fatal("expected 30fps and 29.97fps of same resolution/codec not to trigger mismatch")
	}
	if !SpecsDiffer(a, c) {
		t.Fatal("expected differing resolution to trigger mismatch")
	}
	if !SpecsDiffer(a, d) {
		t.Fatal("expected differing video codec to trigger mismatch")
	}

	if got := FormatDuration(65*time.Second + 420*time.Millisecond); got != "01:05.42" {
		t.Fatalf("unexpected FormatDuration under 1h: %q", got)
	}
	if got := FormatDuration(3661*time.Second + 50*time.Millisecond); got != "01:01:01.05" {
		t.Fatalf("unexpected FormatDuration >= 1h: %q", got)
	}
}

func TestProbeFile_MissingAndUnconfiguredErrors(t *testing.T) {
	_, err := ProbeFile(t.Context(), "ffprobe.exe", t.TempDir()+"\\does-not-exist.mp4")
	var pErr *ProbeError
	if !errors.As(err, &pErr) || pErr.Kind != ProbeErrFileNotFound {
		t.Fatalf("expected ProbeErrFileNotFound, got %v", err)
	}

	tmp := t.TempDir() + "\\clip.mp4"
	if wErr := WriteTestDummyFile(tmp); wErr != nil {
		t.Fatal(wErr)
	}
	_, err = ProbeFile(t.Context(), "", tmp)
	if !errors.As(err, &pErr) || pErr.Kind != ProbeErrExecFailed {
		t.Fatalf("expected ProbeErrExecFailed for empty ffprobe path, got %v", err)
	}

	cacheA := ThumbnailCachePath(`C:\Cache`, `D:\Clips\Demo.MP4`, 123, 456)
	cacheB := ThumbnailCachePath(`C:\Cache`, `d:\clips\demo.mp4`, 123, 456)
	if cacheA != cacheB {
		t.Fatalf("expected case-insensitive thumbnail cache path parity, got %q vs %q", cacheA, cacheB)
	}
}

func TestApplyDetectedVFR(t *testing.T) {
	t.Parallel()

	native := ProbeResult{Health: HealthNative}
	applyDetectedVFR(&native)
	if !native.IsVFR || native.Health != HealthTranscode {
		t.Fatalf("expected HealthNative -> HealthTranscode with IsVFR=true, got %+v", native)
	}
	if !slices.Contains(native.Reasons, ReasonVFR) {
		t.Fatalf("expected ReasonVFR in reasons, got %v", native.Reasons)
	}

	remux := ProbeResult{
		Health:  HealthRemux,
		Reasons: []HealthReason{ReasonContainerUnsupported, ReasonVFR},
	}
	applyDetectedVFR(&remux)
	if remux.Health != HealthTranscode {
		t.Fatalf("expected HealthRemux -> HealthTranscode, got %q", remux.Health)
	}
	vfrCount := 0
	for _, r := range remux.Reasons {
		if r == ReasonVFR {
			vfrCount++
		}
	}
	if vfrCount != 1 {
		t.Fatalf("expected ReasonVFR without duplication, got %v", remux.Reasons)
	}
}
