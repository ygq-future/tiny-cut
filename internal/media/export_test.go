package media

import (
	"context"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestResolveExportTarget(t *testing.T) {
	clips := []ExportClip{
		{
			Path:      "a.mov",
			SourceIn:  0,
			SourceOut: 2 * time.Second,
			Probe: ProbeResult{
				Width:         1921,
				Height:        1081,
				AvgFrameRate:  29.97,
				RealFrameRate: 30,
				Duration:      2 * time.Second,
			},
		},
		{
			Path:      "b.mp4",
			SourceIn:  0,
			SourceOut: 3 * time.Second,
			Probe: ProbeResult{
				Width:         1080,
				Height:        1920,
				AvgFrameRate:  60,
				RealFrameRate: 60,
				Duration:      3 * time.Second,
			},
		},
	}

	got := ResolveExportTarget(clips)
	if got.Width != 1920 || got.Height != 1080 || got.FPS != 30 {
		t.Fatalf("ResolveExportTarget = %+v, want 1920x1080@30", got)
	}

	fallback := ResolveExportTarget(nil)
	if fallback.Width != 1920 || fallback.Height != 1080 || fallback.FPS != 30 {
		t.Fatalf("ResolveExportTarget(nil) = %+v, want 1920x1080@30", fallback)
	}
}

func TestResolveExportTargetWithFPSAndLosslessGate(t *testing.T) {
	probe30 := ProbeResult{
		Width:           1920,
		Height:          1080,
		VideoCodec:      "h264",
		PixFmt:          "yuv420p",
		AvgFrameRate:    30,
		RealFrameRate:   30,
		HasAudio:        true,
		AudioCodec:      "aac",
		AudioSampleRate: 48000,
		AudioChannels:   2,
		Duration:        4 * time.Second,
	}
	clips := []ExportClip{
		{Path: "a.mp4", SourceOut: 2 * time.Second, Probe: probe30},
		{Path: "b.mp4", SourceOut: 2 * time.Second, Probe: probe30},
	}

	if got := ResolveExportTargetWithFPS(clips, 60); got.FPS != 60 || got.Width != 1920 || got.Height != 1080 {
		t.Fatalf("ResolveExportTargetWithFPS(60) = %+v, want 1920x1080@60", got)
	}
	if elig := CheckLosslessEligibilityForTarget(clips, TargetFPSAuto); !elig.Eligible {
		t.Fatalf("expected lossless eligible for Auto FPS, got %+v", elig)
	}
	if elig := CheckLosslessEligibilityForTarget(clips, 30); !elig.Eligible {
		t.Fatalf("expected lossless eligible when targetFPS matches 30fps clips, got %+v", elig)
	}
	if elig := CheckLosslessEligibilityForTarget(clips, 60); elig.Eligible || elig.Reason != LosslessReasonSpecMismatch {
		t.Fatalf("expected lossless ineligible when targetFPS overrides 30fps to 60fps, got %+v", elig)
	}
}

func TestCheckLosslessEligibility(t *testing.T) {
	baseProbe := ProbeResult{
		Width:           1920,
		Height:          1080,
		VideoCodec:      "h264",
		PixFmt:          "yuv420p",
		AvgFrameRate:    30,
		RealFrameRate:   30,
		HasAudio:        true,
		AudioCodec:      "aac",
		AudioSampleRate: 48000,
		AudioChannels:   2,
		Duration:        5 * time.Second,
	}

	eligible := []ExportClip{
		{Path: "a.mp4", SourceIn: 0, SourceOut: 3 * time.Second, Probe: baseProbe},
		{Path: "b.mp4", SourceIn: time.Second, SourceOut: 4 * time.Second, Probe: baseProbe},
	}
	if res := CheckLosslessEligibility(eligible); !res.Eligible || res.Reason != LosslessReasonNone {
		t.Fatalf("expected identical CFR H.264 clips to be lossless eligible, got %+v", res)
	}

	// Empty list
	if res := CheckLosslessEligibility(nil); res.Eligible || res.Reason != LosslessReasonNoClips {
		t.Fatalf("expected empty clips to fail with LosslessReasonNoClips, got %+v", res)
	}

	// VFR clip
	vfrProbe := baseProbe
	vfrProbe.IsVFR = true
	if res := CheckLosslessEligibility([]ExportClip{
		{Path: "vfr.mp4", SourceOut: 2 * time.Second, Probe: vfrProbe},
	}); res.Eligible || res.Reason != LosslessReasonVFR {
		t.Fatalf("expected VFR clip to be rejected, got %+v", res)
	}

	// Non-H.264 codec
	hevcProbe := baseProbe
	hevcProbe.VideoCodec = "hevc"
	if res := CheckLosslessEligibility([]ExportClip{
		{Path: "hevc.mp4", SourceOut: 2 * time.Second, Probe: hevcProbe},
	}); res.Eligible || res.Reason != LosslessReasonUnsupportedCodec {
		t.Fatalf("expected HEVC clip to be rejected, got %+v", res)
	}

	// Frame rate mismatch (29.97 vs 30.00)
	ntscProbe := baseProbe
	ntscProbe.AvgFrameRate = 29.97
	if res := CheckLosslessEligibility([]ExportClip{
		{Path: "a.mp4", SourceOut: 2 * time.Second, Probe: baseProbe},
		{Path: "b.mp4", SourceOut: 2 * time.Second, Probe: ntscProbe},
	}); res.Eligible || res.Reason != LosslessReasonSpecMismatch {
		t.Fatalf("expected 30fps vs 29.97fps to fail lossless check, got %+v", res)
	}

	// Resolution mismatch
	portraitProbe := baseProbe
	portraitProbe.Width = 1080
	portraitProbe.Height = 1920
	if res := CheckLosslessEligibility([]ExportClip{
		{Path: "a.mp4", SourceOut: 2 * time.Second, Probe: baseProbe},
		{Path: "b.mp4", SourceOut: 2 * time.Second, Probe: portraitProbe},
	}); res.Eligible || res.Reason != LosslessReasonSpecMismatch {
		t.Fatalf("expected mixed resolution to fail lossless check, got %+v", res)
	}

	// Pixel format mismatch
	tenBitProbe := baseProbe
	tenBitProbe.PixFmt = "yuv420p10le"
	if res := CheckLosslessEligibility([]ExportClip{
		{Path: "a.mp4", SourceOut: 2 * time.Second, Probe: baseProbe},
		{Path: "b.mp4", SourceOut: 2 * time.Second, Probe: tenBitProbe},
	}); res.Eligible || res.Reason != LosslessReasonSpecMismatch {
		t.Fatalf("expected pix_fmt mismatch to fail lossless check, got %+v", res)
	}

	// Audio vs silent mismatch
	silentProbe := baseProbe
	silentProbe.HasAudio = false
	silentProbe.AudioCodec = ""
	silentProbe.AudioSampleRate = 0
	silentProbe.AudioChannels = 0
	if res := CheckLosslessEligibility([]ExportClip{
		{Path: "a.mp4", SourceOut: 2 * time.Second, Probe: baseProbe},
		{Path: "b.mp4", SourceOut: 2 * time.Second, Probe: silentProbe},
	}); res.Eligible || res.Reason != LosslessReasonAudioMismatch {
		t.Fatalf("expected mixed audio/silent to fail lossless check, got %+v", res)
	}

	// Audio sample rate mismatch
	sr44Probe := baseProbe
	sr44Probe.AudioSampleRate = 44100
	if res := CheckLosslessEligibility([]ExportClip{
		{Path: "a.mp4", SourceOut: 2 * time.Second, Probe: baseProbe},
		{Path: "b.mp4", SourceOut: 2 * time.Second, Probe: sr44Probe},
	}); res.Eligible || res.Reason != LosslessReasonAudioMismatch {
		t.Fatalf("expected sample rate mismatch to fail lossless check, got %+v", res)
	}
}

func TestBuildExportFilterComplex_MixedResolutionVFRAndSilentAudio(t *testing.T) {
	clips := []ExportClip{
		{
			Path:      "landscape.mp4",
			SourceIn:  time.Second,
			SourceOut: 3500 * time.Millisecond,
			Probe: ProbeResult{
				Width:    1920,
				Height:   1080,
				HasAudio: true,
			},
		},
		{
			Path:      "portrait_silent.mp4",
			SourceIn:  0,
			SourceOut: 2 * time.Second,
			Probe: ProbeResult{
				Width:    1080,
				Height:   1920,
				HasAudio: false,
			},
		},
	}

	graph, vOut, aOut := BuildExportFilterComplex(clips, TargetSpec{Width: 1920, Height: 1080, FPS: 30})
	if vOut != "[vout]" || aOut != "[aout]" {
		t.Fatalf("unexpected concat output pads v=%q a=%q", vOut, aOut)
	}
	for _, want := range []string{
		"[0:v]setpts=PTS-STARTPTS,fps=30,scale=1920:1080:force_original_aspect_ratio=decrease,pad=1920:1080:(ow-iw)/2:(oh-ih)/2:black,setsar=1,format=yuv420p,trim=duration=2.500000,setpts=PTS-STARTPTS[v0]",
		"[0:a]aresample=48000:async=1:first_pts=0,aformat=sample_fmts=fltp:sample_rates=48000:channel_layouts=stereo,apad=whole_dur=2.500000,atrim=duration=2.500000,asetpts=PTS-STARTPTS[a0]",
		"[1:v]setpts=PTS-STARTPTS,fps=30,scale=1920:1080:force_original_aspect_ratio=decrease,pad=1920:1080:(ow-iw)/2:(oh-ih)/2:black,setsar=1,format=yuv420p,trim=duration=2.000000,setpts=PTS-STARTPTS[v1]",
		"anullsrc=channel_layout=stereo:sample_rate=48000,atrim=duration=2.000000,asetpts=PTS-STARTPTS[a1]",
		"[v0][a0][v1][a1]concat=n=2:v=1:a=1[vout][aout]",
	} {
		if !strings.Contains(graph, want) {
			t.Fatalf("expected filter_complex to contain %q\ngraph: %s", want, graph)
		}
	}

	// Single clip skips concat node and maps [v0]/[a0] directly.
	singleGraph, svOut, saOut := BuildExportFilterComplex(clips[:1], TargetSpec{Width: 1280, Height: 720, FPS: 60})
	if svOut != "[v0]" || saOut != "[a0]" {
		t.Fatalf("unexpected single clip output pads v=%q a=%q", svOut, saOut)
	}
	if strings.Contains(singleGraph, "concat=") {
		t.Fatalf("single clip filter_complex should not include concat node: %s", singleGraph)
	}
}

func TestBuildExportReencodeArgs_SingleAndMultiClipEncoders(t *testing.T) {
	clips := []ExportClip{
		{
			Path:      `C:\media\a.mp4`,
			SourceIn:  1500 * time.Millisecond,
			SourceOut: 4000 * time.Millisecond,
			Probe:     ProbeResult{Width: 1920, Height: 1080, HasAudio: true, AvgFrameRate: 30},
		},
		{
			Path:      `C:\media\b.mp4`,
			SourceIn:  0,
			SourceOut: 2000 * time.Millisecond,
			Probe:     ProbeResult{Width: 1280, Height: 720, HasAudio: false, AvgFrameRate: 60},
		},
	}
	target := TargetSpec{Width: 1920, Height: 1080, FPS: 30}

	cases := []struct {
		encoder   string
		wantFlags []string
	}{
		{"h264_nvenc", []string{"-c:v", "h264_nvenc", "-preset", "p4", "-rc", "vbr", "-cq", "20"}},
		{"h264_qsv", []string{"-c:v", "h264_qsv", "-preset", "medium", "-global_quality", "20"}},
		{"h264_amf", []string{"-c:v", "h264_amf", "-quality", "balanced", "-rc", "cqp"}},
		{"libx264", []string{"-c:v", "libx264", "-preset", "fast", "-crf", "18"}},
	}

	for _, tc := range cases {
		t.Run(tc.encoder, func(t *testing.T) {
			args := BuildExportReencodeArgs(clips, target, tc.encoder, `C:\out\tinycut_20261126_01.mp4`)
			joined := strings.Join(args, " ")
			for _, f := range tc.wantFlags {
				if !slices.Contains(args, f) {
					t.Fatalf("expected flag %q in %v", f, args)
				}
			}
			for _, want := range []string{
				"-progress pipe:1",
				"-ss 1.500000 -t 2.500000 -i C:\\media\\a.mp4",
				"-t 2.000000 -i C:\\media\\b.mp4",
				"-map [vout] -map [aout]",
				"-pix_fmt yuv420p",
				"-fps_mode cfr",
				"-r 30",
				"-c:a aac -ar 48000 -ac 2 -b:a 192k",
				"-movflags +faststart",
				"-f mp4 C:\\out\\tinycut_20261126_01.mp4",
			} {
				if !strings.Contains(joined, want) {
					t.Fatalf("expected %q in args %q", want, joined)
				}
			}
		})
	}
}

func TestBuildExportCompressedArgs_EncodersAndAudio(t *testing.T) {
	clips := []ExportClip{
		{
			Path:      `C:\media\a.mp4`,
			SourceIn:  0,
			SourceOut: 3000 * time.Millisecond,
			Probe:     ProbeResult{Width: 1920, Height: 1080, HasAudio: true, AvgFrameRate: 30},
		},
	}
	target := TargetSpec{Width: 1920, Height: 1080, FPS: 30}

	cases := []struct {
		encoder  string
		wantArgs string
	}{
		{"h264_nvenc", "-c:v h264_nvenc -preset p5 -tune hq -rc vbr -cq 39 -b:v 0"},
		{"h264_qsv", "-c:v h264_qsv -preset slow -global_quality 36"},
		{"h264_amf", "-c:v h264_amf -quality quality -rc cqp -qp_i 36 -qp_p 38"},
		{"libx264", "-c:v libx264 -preset slow -crf 31"},
	}

	for _, tc := range cases {
		t.Run(tc.encoder, func(t *testing.T) {
			args := BuildExportCompressedArgs(clips, target, tc.encoder, `C:\out\compressed.mp4`)
			joined := strings.Join(args, " ")
			if !strings.Contains(joined, tc.wantArgs) {
				t.Fatalf("expected %q in args %q", tc.wantArgs, joined)
			}
			for _, want := range []string{
				"-pix_fmt yuv420p",
				"-fps_mode cfr",
				"-r 30",
				"-c:a aac -ar 48000 -ac 2 -b:a 96k",
				"-map_metadata -1 -map_chapters -1",
				"-movflags +faststart",
			} {
				if !strings.Contains(joined, want) {
					t.Fatalf("expected %q in args %q", want, joined)
				}
			}
		})
	}
}

func TestBuildExportLosslessConcatListAndArgs(t *testing.T) {
	clips := []ExportClip{
		{
			Path:      `D:\clips\it's_one.mp4`,
			SourceIn:  time.Second,
			SourceOut: 4 * time.Second,
			Probe:     ProbeResult{Duration: 10 * time.Second},
		},
		{
			Path:      `D:\clips\two.mp4`,
			SourceIn:  0,
			SourceOut: 5 * time.Second,
			Probe:     ProbeResult{Duration: 5 * time.Second},
		},
	}

	list := BuildExportLosslessConcatList(clips)
	for _, want := range []string{
		"ffconcat version 1.0",
		"file 'D:/clips/it'\\''s_one.mp4'",
		"inpoint 1.000000",
		"outpoint 4.000000",
		"file 'D:/clips/two.mp4'",
	} {
		if !strings.Contains(list, want) {
			t.Fatalf("expected %q in concat list:\n%s", want, list)
		}
	}
	if strings.Contains(list, "outpoint 5.000000") {
		t.Fatalf("did not expect redundant outpoint matching source duration:\n%s", list)
	}

	args := BuildExportLosslessArgs(`D:\tmp\concat.txt`, `D:\out\final.mp4`)
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"-f concat -safe 0 -i D:\\tmp\\concat.txt",
		"-map 0:v:0 -map 0:a:0?",
		"-c copy",
		"-movflags +faststart",
		"-f mp4 D:\\out\\final.mp4",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in lossless args %q", want, joined)
		}
	}
}

func TestNextExportFilePath_IncrementsWithoutOverwriting(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 26, 10, 0, 0, 0, time.Local)

	first := NextExportFilePath(dir, now)
	want1 := filepath.Join(dir, "tinycut_20261126_01.mp4")
	if first != want1 {
		t.Fatalf("first = %q, want %q", first, want1)
	}
	if err := os.WriteFile(first, []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}

	second := NextExportFilePath(dir, now)
	want2 := filepath.Join(dir, "tinycut_20261126_02.mp4")
	if second != want2 {
		t.Fatalf("second = %q, want %q", second, want2)
	}
}

func TestComputeExportETAAndFormatETA(t *testing.T) {
	eta := ComputeExportETA(2*time.Second, 10*time.Second, 2.0, time.Second)
	if eta != 4*time.Second {
		t.Fatalf("ComputeExportETA = %v, want 4s", eta)
	}
	if got := FormatETA(eta); got != "00:04" {
		t.Fatalf("FormatETA(4s) = %q, want 00:04", got)
	}
	if got := FormatETA(3665 * time.Second); got != "01:01:05" {
		t.Fatalf("FormatETA(1h1m5s) = %q, want 01:01:05", got)
	}
	if got := FormatETA(0); got != "--" {
		t.Fatalf("FormatETA(0) = %q, want --", got)
	}
}

func TestRunExport_HardwareFailureFallsBackToLibx264(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	outDir := t.TempDir()
	outPath := filepath.Join(outDir, "tinycut_20261126_01.mp4")

	t.Setenv("TINY_CUT_FAKE_FFMPEG", "fail_nvenc_pass_x264")

	var updates []ExportProgress
	res, err := RunExport(context.Background(), ExportRequest{
		Clips: []ExportClip{
			{
				Path:      "clip.mp4",
				SourceIn:  0,
				SourceOut: time.Second,
				Probe:     ProbeResult{Width: 1920, Height: 1080, AvgFrameRate: 30, HasAudio: true, Duration: time.Second},
			},
		},
		OutputPath: outPath,
		Mode:       ExportModeReencode,
		FFmpegPath: exe,
		Encoders:   []string{"h264_nvenc"},
	}, func(p ExportProgress) {
		updates = append(updates, p)
	})
	if err != nil {
		t.Fatalf("RunExport failed: %v", err)
	}
	if res.Encoder != "libx264" {
		t.Fatalf("expected automatic fallback to libx264, got %q", res.Encoder)
	}
	if res.OutputPath != outPath || res.FileSize == 0 {
		t.Fatalf("unexpected export result: %+v", res)
	}
	if len(updates) == 0 || !updates[len(updates)-1].Done || updates[len(updates)-1].Percent != 100 {
		t.Fatalf("expected completion progress update, got %+v", updates)
	}

	entries, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "tinycut_20261126_01.mp4" {
		t.Fatalf("expected only final mp4 in outDir, got %+v", entries)
	}
}

func TestRunExport_LosslessSuccessWithFakeFFmpeg(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	outDir := t.TempDir()
	outPath := filepath.Join(outDir, "lossless.mp4")
	t.Setenv("TINY_CUT_FAKE_FFMPEG", "export_lossless_ok")

	probe := ProbeResult{
		Width:           1920,
		Height:          1080,
		VideoCodec:      "h264",
		PixFmt:          "yuv420p",
		AvgFrameRate:    30,
		RealFrameRate:   30,
		HasAudio:        true,
		AudioCodec:      "aac",
		AudioSampleRate: 48000,
		AudioChannels:   2,
		Duration:        time.Second,
	}

	res, err := RunExport(context.Background(), ExportRequest{
		Clips: []ExportClip{
			{Path: "a.mp4", SourceOut: 500 * time.Millisecond, Probe: probe},
			{Path: "b.mp4", SourceOut: 500 * time.Millisecond, Probe: probe},
		},
		OutputPath: outPath,
		Mode:       ExportModeLossless,
		FFmpegPath: exe,
	}, nil)
	if err != nil {
		t.Fatalf("RunExport lossless failed: %v", err)
	}
	if res.Mode != ExportModeLossless || res.Encoder != "copy" {
		t.Fatalf("unexpected lossless result: %+v", res)
	}
	entries, _ := os.ReadDir(outDir)
	if len(entries) != 1 || entries[0].Name() != "lossless.mp4" {
		t.Fatalf("expected temporary concat list cleaned up, got %+v", entries)
	}
}

func TestRunExport_CancelTerminatesSubprocessAndCleansPartialFile(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	outDir := t.TempDir()
	outPath := filepath.Join(outDir, "canceled.mp4")

	t.Setenv("TINY_CUT_FAKE_FFMPEG", "hang_until_killed")
	ctx, cancel := context.WithCancel(context.Background())

	var mu sync.Mutex
	var sawProgress atomic.Bool
	_, runErr := RunExport(ctx, ExportRequest{
		Clips: []ExportClip{
			{
				Path:      "long.mp4",
				SourceOut: 10 * time.Second,
				Probe:     ProbeResult{Width: 1920, Height: 1080, AvgFrameRate: 30, Duration: 10 * time.Second},
			},
		},
		OutputPath: outPath,
		Mode:       ExportModeReencode,
		FFmpegPath: exe,
		Encoders:   []string{"libx264"},
	}, func(p ExportProgress) {
		mu.Lock()
		defer mu.Unlock()
		if p.Processed > 0 && sawProgress.CompareAndSwap(false, true) {
			cancel()
		}
	})
	if !errors.Is(runErr, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", runErr)
	}
	if _, statErr := os.Stat(outPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected no final output on cancel, statErr=%v", statErr)
	}
	entries, _ := os.ReadDir(outDir)
	if len(entries) != 0 {
		t.Fatalf("expected all temporary export files deleted on cancel, found %+v", entries)
	}
}

func TestRunExport_RejectsIneligibleLossless(t *testing.T) {
	outPath := filepath.Join(t.TempDir(), "out.mp4")
	_, err := RunExport(context.Background(), ExportRequest{
		Clips: []ExportClip{
			{
				Path:      "vfr.mp4",
				SourceOut: 2 * time.Second,
				Probe:     ProbeResult{Width: 1920, Height: 1080, VideoCodec: "h264", PixFmt: "yuv420p", AvgFrameRate: 28, RealFrameRate: 30, IsVFR: true, Duration: 2 * time.Second},
			},
		},
		OutputPath: outPath,
		Mode:       ExportModeLossless,
		FFmpegPath: "ffmpeg.exe",
	}, nil)
	if err == nil {
		t.Fatal("expected error when lossless mode requested for VFR clip")
	}
}

func TestRunExport_CompressedSuccessAndRejectsLosslessCombo(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	outDir := t.TempDir()
	probe := ProbeResult{
		Width:           1920,
		Height:          1080,
		VideoCodec:      "h264",
		PixFmt:          "yuv420p",
		AvgFrameRate:    30,
		RealFrameRate:   30,
		HasAudio:        true,
		AudioCodec:      "aac",
		AudioSampleRate: 48000,
		AudioChannels:   2,
		Duration:        time.Second,
	}
	clips := []ExportClip{{Path: "a.mp4", SourceOut: time.Second, Probe: probe}}

	// Reject combining lossless stream-copy with compression.
	_, comboErr := RunExport(context.Background(), ExportRequest{
		Clips:      clips,
		OutputPath: filepath.Join(outDir, "invalid.mp4"),
		Mode:       ExportModeLossless,
		Compress:   true,
		FFmpegPath: exe,
	}, nil)
	if comboErr == nil {
		t.Fatal("expected error when combining ExportModeLossless with Compress=true")
	}

	t.Setenv("TINY_CUT_FAKE_FFMPEG", "export_compressed_ok")
	res, err := RunExport(context.Background(), ExportRequest{
		Clips:      clips,
		OutputPath: filepath.Join(outDir, "compressed.mp4"),
		Mode:       ExportModeReencode,
		Compress:   true,
		FFmpegPath: exe,
		Encoders:   []string{"libx264"},
	}, nil)
	if err != nil {
		t.Fatalf("RunExport compressed failed: %v", err)
	}
	if !res.Compressed || res.Encoder != "libx264" || res.FileSize == 0 {
		t.Fatalf("unexpected compressed export result: %+v", res)
	}
}

func TestRunExport_RealFFmpegMixedClipsAntiFreezeAndLossless(t *testing.T) {
	bins := DiscoverBinaries(DiscoverOptions{})
	if !bins.Ready() {
		t.Skip("ffmpeg/ffprobe not found on host; skipping real FFmpeg export integration test")
	}

	tmpDir := t.TempDir()
	clip1Path := filepath.Join(tmpDir, "landscape_2997_mono.mp4")
	clip2Path := filepath.Join(tmpDir, "portrait_60_silent.mp4")

	// Clip 1: 640x360 @ 29.97fps + 44100Hz mono audio (1.0s)
	runCmd := func(args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bins.FFmpeg, args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg %v failed: %v\n%s", args, err, string(out))
		}
	}

	runCmd("-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=duration=1.0:size=640x360:rate=30000/1001",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=44100:duration=1.0",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-ac", "1", "-ar", "44100",
		clip1Path,
	)

	// Clip 2: 360x640 portrait @ 60fps, silent (1.0s)
	runCmd("-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=duration=1.0:size=360x640:rate=60",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-an",
		clip2Path,
	)

	probeCtx, probeCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer probeCancel()
	p1, err := ProbeFile(probeCtx, bins.FFprobe, clip1Path)
	if err != nil {
		t.Fatalf("probe clip1: %v", err)
	}
	p2, err := ProbeFile(probeCtx, bins.FFprobe, clip2Path)
	if err != nil {
		t.Fatalf("probe clip2: %v", err)
	}

	mixedClips := []ExportClip{
		{Path: clip1Path, SourceIn: 0, SourceOut: time.Second, Probe: p1},
		{Path: clip2Path, SourceIn: 0, SourceOut: time.Second, Probe: p2},
	}
	if elig := CheckLosslessEligibility(mixedClips); elig.Eligible {
		t.Fatalf("mixed clips must not be lossless-eligible, got %+v", elig)
	}

	outReencode := filepath.Join(tmpDir, "exported_mixed.mp4")
	res, err := RunExport(context.Background(), ExportRequest{
		Clips:      mixedClips,
		OutputPath: outReencode,
		Mode:       ExportModeReencode,
		FFmpegPath: bins.FFmpeg,
		Encoders:   []string{"libx264"},
	}, nil)
	if err != nil {
		t.Fatalf("real RunExport mixed failed: %v", err)
	}
	if res.FileSize == 0 {
		t.Fatal("expected non-zero exported file")
	}

	outProbe, err := ProbeFile(probeCtx, bins.FFprobe, outReencode)
	if err != nil {
		t.Fatalf("probe exported mixed file: %v", err)
	}
	if outProbe.Width != 640 || outProbe.Height != 360 {
		t.Fatalf("expected target 640x360, got %dx%d", outProbe.Width, outProbe.Height)
	}
	if outProbe.VideoCodec != "h264" || outProbe.IsVFR {
		t.Fatalf("expected CFR h264 output, got codec=%q isVFR=%v", outProbe.VideoCodec, outProbe.IsVFR)
	}
	if math.Abs(EffectiveFPS(outProbe)-30) > 0.1 {
		t.Fatalf("expected 30fps CFR output, got %.3f", EffectiveFPS(outProbe))
	}
	if !outProbe.HasAudio || outProbe.AudioCodec != "aac" || outProbe.AudioSampleRate != 48000 || outProbe.AudioChannels != 2 {
		t.Fatalf("expected 48kHz stereo AAC audio, got %+v", outProbe)
	}
	if outProbe.Duration < 1850*time.Millisecond || outProbe.Duration > 2150*time.Millisecond {
		t.Fatalf("expected ~2.0s stitched duration, got %v", outProbe.Duration)
	}

	// Lossless concat test with two identical CFR H.264 + 48kHz stereo AAC clips.
	sameA := filepath.Join(tmpDir, "same_a.mp4")
	sameB := filepath.Join(tmpDir, "same_b.mp4")
	for _, p := range []string{sameA, sameB} {
		runCmd("-hide_banner", "-loglevel", "error", "-y",
			"-f", "lavfi", "-i", "testsrc=duration=1.0:size=640x360:rate=30",
			"-f", "lavfi", "-i", "sine=frequency=520:sample_rate=48000:duration=1.0",
			"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
			"-c:a", "aac", "-ac", "2", "-ar", "48000",
			p,
		)
	}
	pa, err := ProbeFile(probeCtx, bins.FFprobe, sameA)
	if err != nil {
		t.Fatalf("probe sameA: %v", err)
	}
	pb, err := ProbeFile(probeCtx, bins.FFprobe, sameB)
	if err != nil {
		t.Fatalf("probe sameB: %v", err)
	}
	sameClips := []ExportClip{
		{Path: sameA, SourceIn: 0, SourceOut: time.Second, Probe: pa},
		{Path: sameB, SourceIn: 0, SourceOut: time.Second, Probe: pb},
	}
	if elig := CheckLosslessEligibility(sameClips); !elig.Eligible {
		t.Fatalf("expected identical clips lossless eligible, got %+v", elig)
	}

	outLossless := filepath.Join(tmpDir, "exported_lossless.mp4")
	losslessRes, err := RunExport(context.Background(), ExportRequest{
		Clips:      sameClips,
		OutputPath: outLossless,
		Mode:       ExportModeLossless,
		FFmpegPath: bins.FFmpeg,
	}, nil)
	if err != nil {
		t.Fatalf("real RunExport lossless failed: %v", err)
	}
	if losslessRes.Encoder != "copy" || losslessRes.FileSize == 0 {
		t.Fatalf("unexpected lossless result: %+v", losslessRes)
	}
	lp, err := ProbeFile(probeCtx, bins.FFprobe, outLossless)
	if err != nil {
		t.Fatalf("probe exported lossless file: %v", err)
	}
	if lp.Width != 640 || lp.Height != 360 || lp.VideoCodec != "h264" || !lp.HasAudio {
		t.Fatalf("unexpected lossless probed output: %+v", lp)
	}
	if lp.Duration < 1850*time.Millisecond || lp.Duration > 2150*time.Millisecond {
		t.Fatalf("expected ~2.0s lossless stitched duration, got %v", lp.Duration)
	}
}

func TestRunExport_RealFFmpegCompressedSmallerThanStandard(t *testing.T) {
	bins := DiscoverBinaries(DiscoverOptions{})
	if !bins.Ready() {
		t.Skip("ffmpeg/ffprobe not found on host; skipping real FFmpeg compression test")
	}

	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "source.mp4")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bins.FFmpeg,
		"-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=duration=2.0:size=640x360:rate=30",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=2.0",
		"-c:v", "libx264", "-preset", "ultrafast", "-crf", "16", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-ac", "2", "-ar", "48000", "-b:a", "192k",
		srcPath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg generate source failed: %v\n%s", err, string(out))
	}

	probe, err := ProbeFile(ctx, bins.FFprobe, srcPath)
	if err != nil {
		t.Fatalf("probe source: %v", err)
	}
	clips := []ExportClip{{Path: srcPath, SourceIn: 0, SourceOut: 2 * time.Second, Probe: probe}}

	stdOut := filepath.Join(tmpDir, "standard.mp4")
	stdRes, err := RunExport(ctx, ExportRequest{
		Clips:      clips,
		OutputPath: stdOut,
		Mode:       ExportModeReencode,
		Compress:   false,
		FFmpegPath: bins.FFmpeg,
		Encoders:   []string{"libx264"},
	}, nil)
	if err != nil {
		t.Fatalf("standard RunExport failed: %v", err)
	}
	if stdRes.Compressed {
		t.Fatal("expected Compressed=false for standard export")
	}

	compOut := filepath.Join(tmpDir, "compressed.mp4")
	compRes, err := RunExport(ctx, ExportRequest{
		Clips:      clips,
		OutputPath: compOut,
		Mode:       ExportModeReencode,
		Compress:   true,
		FFmpegPath: bins.FFmpeg,
		Encoders:   []string{"libx264"},
	}, nil)
	if err != nil {
		t.Fatalf("compressed RunExport failed: %v", err)
	}
	if !compRes.Compressed {
		t.Fatal("expected Compressed=true for compressed export")
	}
	if compRes.FileSize <= 0 || compRes.FileSize >= stdRes.FileSize {
		t.Fatalf("expected compressed size (%d) < standard size (%d)", compRes.FileSize, stdRes.FileSize)
	}

	compProbe, err := ProbeFile(ctx, bins.FFprobe, compOut)
	if err != nil {
		t.Fatalf("probe compressed output: %v", err)
	}
	if compProbe.VideoCodec != "h264" || compProbe.IsVFR || !compProbe.HasAudio || compProbe.AudioCodec != "aac" {
		t.Fatalf("unexpected compressed probe: %+v", compProbe)
	}
}
