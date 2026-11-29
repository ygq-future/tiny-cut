package ui

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/settings"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/theme"
)

type fakePreviewPlayer struct {
	mu          sync.Mutex
	path        string
	ready       bool
	playing     bool
	ended       bool
	err         error
	duration    time.Duration
	position    time.Duration
	volume      float64
	rate        float64
	w, h        int
	closed      bool
	videoPlayer *mygoui.VideoPlayer

	seeks       []time.Duration
	playCalls   int
	pauseCalls  int
	volumeCalls []float64
	closeCalls  int
}

func newFakePreviewPlayer(path string, dur time.Duration, ready bool) *fakePreviewPlayer {
	return &fakePreviewPlayer{
		path:     path,
		duration: dur,
		ready:    ready,
		volume:   1.0,
		rate:     1.0,
		w:        1920,
		h:        1080,
	}
}

func (p *fakePreviewPlayer) Play() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.playCalls++
	if !p.closed && p.err == nil {
		p.playing = true
		p.ended = false
	}
}

func (p *fakePreviewPlayer) Pause() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pauseCalls++
	p.playing = false
}

func (p *fakePreviewPlayer) Playing() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.playing
}

func (p *fakePreviewPlayer) Ended() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ended
}

func (p *fakePreviewPlayer) Ready() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ready
}

func (p *fakePreviewPlayer) Buffering() bool { return false }

func (p *fakePreviewPlayer) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *fakePreviewPlayer) Duration() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.duration
}

func (p *fakePreviewPlayer) Position() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.position
}

func (p *fakePreviewPlayer) Seek(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if d < 0 {
		d = 0
	}
	p.seeks = append(p.seeks, d)
	p.position = d
	if p.duration > 0 && d >= p.duration {
		p.ended = true
	} else {
		p.ended = false
	}
}

func (p *fakePreviewPlayer) SetVolume(v float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.volume = v
	p.volumeCalls = append(p.volumeCalls, v)
}

func (p *fakePreviewPlayer) Volume() float64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.volume
}

func (p *fakePreviewPlayer) SetRate(r float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rate = r
}

func (p *fakePreviewPlayer) Rate() float64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rate
}

func (p *fakePreviewPlayer) Size() (w, h int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.w, p.h
}

func (p *fakePreviewPlayer) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closeCalls++
	p.closed = true
	p.playing = false
}

func (p *fakePreviewPlayer) VideoPlayer() *mygoui.VideoPlayer {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.videoPlayer
}

func (p *fakePreviewPlayer) setPosition(pos time.Duration) {
	p.mu.Lock()
	p.position = pos
	p.mu.Unlock()
}

func (p *fakePreviewPlayer) setReady(ready bool, dur time.Duration) {
	p.mu.Lock()
	p.ready = ready
	if dur > 0 {
		p.duration = dur
	}
	p.mu.Unlock()
}

func (p *fakePreviewPlayer) seekCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.seeks)
}

func (p *fakePreviewPlayer) lastSeek() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.seeks) == 0 {
		return -1
	}
	return p.seeks[len(p.seeks)-1]
}

func (p *fakePreviewPlayer) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

type fakePlayerFactory struct {
	mu           sync.Mutex
	durations    map[string]time.Duration
	initialReady bool
	opened       []*fakePreviewPlayer
	openCounts   map[string]int
}

func newFakePlayerFactory(durations map[string]time.Duration, initialReady bool) *fakePlayerFactory {
	return &fakePlayerFactory{
		durations:    durations,
		initialReady: initialReady,
		openCounts:   make(map[string]int),
	}
}

func (f *fakePlayerFactory) open(path string) (PreviewPlayer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	dur := 10 * time.Second
	if d, ok := f.durations[path]; ok {
		dur = d
	} else if d, ok := f.durations[filepath.Base(path)]; ok {
		dur = d
	}
	p := newFakePreviewPlayer(path, dur, f.initialReady)
	f.opened = append(f.opened, p)
	f.openCounts[path]++
	return p, nil
}

func (f *fakePlayerFactory) openedByBase(base string) []*fakePreviewPlayer {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*fakePreviewPlayer
	for _, p := range f.opened {
		if filepath.Base(p.path) == base {
			out = append(out, p)
		}
	}
	return out
}

func stubPreviewOpener(path string) (PreviewPlayer, error) {
	return newFakePreviewPlayer(path, 10*time.Second, true), nil
}

func stubDetectEncoder(context.Context, string) string {
	return "libx264"
}

func stubThumbFunc(_ context.Context, _, _, _ string, _ time.Duration) (string, error) {
	return "", nil
}

func stubFilmstripExtract(_ context.Context, _, _, _ string, _ time.Duration, _, _, _ int) (string, error) {
	return "", nil
}

func stubWaveformExtract(_ context.Context, _, _, _ string, _ time.Duration, _ int) (media.Waveform, error) {
	return media.Waveform{}, nil
}

func setupPreviewTestShell(t *testing.T, specs map[string]media.ProbeResult, factory *fakePlayerFactory) (*ShellState, *media.Pool) {
	t.Helper()
	srcDir := t.TempDir()
	allPaths := make([]string, 0, len(specs))
	for name := range specs {
		p := filepath.Join(srcDir, name)
		if err := os.WriteFile(p, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
		allPaths = append(allPaths, p)
	}

	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		CacheDir:    t.TempDir(),
		Workers:     2,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, filePath string) (media.ProbeResult, error) {
			if spec, ok := specs[filepath.Base(filePath)]; ok {
				return spec, nil
			}
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative,
			}, nil
		},
		ThumbFunc: stubThumbFunc,
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})
	t.Cleanup(pool.Close)

	shell = NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:    t.TempDir(),
			CacheDir:    t.TempDir(),
			Initial:     settings.Default(),
			InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        factory.open,
		},
	})
	t.Cleanup(shell.Close)

	shell.MediaBin().ImportPaths(allPaths, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle failed: %v", err)
	}
	return shell, pool
}

func assetIDByBaseName(pool *media.Pool, name string) string {
	for _, a := range pool.Snapshot() {
		if a.Name == name {
			return a.ID
		}
	}
	return ""
}

func TestPreview_CrossClipSeamlessPlaybackAndEndAutoPause(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
		"b.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 12 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"a.mp4": 10 * time.Second,
		"b.mp4": 12 * time.Second,
	}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)

	idA := assetIDByBaseName(pool, "a.mp4")
	idB := assetIDByBaseName(pool, "b.mp4")

	// Clip A: [2s, 7s] (5s) -> Clip B: [1s, 5s] (4s) -> Clip C (same file b.mp4 contiguous): [5s, 8s] (3s). Total = 12s.
	shell.Timeline().track.Append(
		timeline.ClipInput{AssetID: idA, Name: "a.mp4", SourceDuration: 10 * time.Second, SourceIn: 2 * time.Second, SourceOut: 7 * time.Second},
		timeline.ClipInput{AssetID: idB, Name: "b.mp4", SourceDuration: 12 * time.Second, SourceIn: 1 * time.Second, SourceOut: 5 * time.Second},
		timeline.ClipInput{AssetID: idB, Name: "b.mp4", SourceDuration: 12 * time.Second, SourceIn: 5 * time.Second, SourceOut: 8 * time.Second},
	)
	shell.Preview().OnTimelineChanged()

	now := time.Unix(1000, 0)
	shell.Preview().Play()
	if !shell.Preview().Playing() {
		t.Fatal("expected preview to be playing")
	}

	aPlayers := factory.openedByBase("a.mp4")
	if len(aPlayers) != 1 {
		t.Fatalf("expected 1 player opened for a.mp4, got %d", len(aPlayers))
	}
	pA := aPlayers[0]
	if pA.lastSeek() != 2*time.Second || !pA.Playing() {
		t.Fatalf("expected Clip A player seeked to SourceIn 2s and playing, got seek=%v playing=%v", pA.lastSeek(), pA.Playing())
	}

	// Advance inside Clip A (3.5s -> timeline 1.5s, then 5.5s -> timeline 3.5s, which triggers standby prewarm).
	pA.setPosition(3500 * time.Millisecond)
	shell.Preview().Tick(now.Add(16 * time.Millisecond))
	if got := shell.Timeline().Playhead(); got != 1500*time.Millisecond {
		t.Fatalf("expected playhead 1.5s, got %v", got)
	}
	if len(factory.openedByBase("b.mp4")) != 0 {
		t.Fatal("expected standby b.mp4 not to prewarm while >2s from SourceOut")
	}

	pA.setPosition(5500 * time.Millisecond)
	shell.Preview().Tick(now.Add(32 * time.Millisecond))
	if got := shell.Timeline().Playhead(); got != 3500*time.Millisecond {
		t.Fatalf("expected playhead 3.5s, got %v", got)
	}
	bPlayers := factory.openedByBase("b.mp4")
	if len(bPlayers) != 1 {
		t.Fatalf("expected standby b.mp4 prewarmed once within 2s of SourceOut, got %d opens", len(bPlayers))
	}
	pB := bPlayers[0]
	if pB.lastSeek() != 1*time.Second || pB.Playing() {
		t.Fatalf("expected standby b.mp4 paused and pre-seeked to 1s, got seek=%v playing=%v", pB.lastSeek(), pB.Playing())
	}

	// Cross Clip A's SourceOut (7.01s) -> seamless promotion of standby b.mp4 without reopening.
	pA.setPosition(7010 * time.Millisecond)
	shell.Preview().Tick(now.Add(48 * time.Millisecond))

	if !shell.Preview().Playing() {
		t.Fatal("expected playback to continue seamlessly across Clip A -> Clip B")
	}
	if !pA.isClosed() {
		t.Fatal("expected old Clip A player to be closed on handoff")
	}
	if len(factory.openedByBase("b.mp4")) != 1 {
		t.Fatalf("expected standby b.mp4 reused without reopening, got %d opens", len(factory.openedByBase("b.mp4")))
	}
	if !pB.Playing() {
		t.Fatal("expected promoted Clip B player to start playing immediately")
	}
	if got := shell.Timeline().Playhead(); got != 5010*time.Millisecond {
		t.Fatalf("expected continuous monotonic playhead 5.01s across boundary, got %v", got)
	}

	// Advance within Clip B up to 4.98s -> timeline 8.98s.
	pB.setPosition(4980 * time.Millisecond)
	shell.Preview().Tick(now.Add(64 * time.Millisecond))
	if got := shell.Timeline().Playhead(); got != 8980*time.Millisecond {
		t.Fatalf("expected playhead 8.98s in Clip B, got %v", got)
	}

	// Cross Clip B -> contiguous Clip C (b.mp4 SourceIn=5s) -> same player keeps playing with no reopen or extra seek.
	seeksBeforeC := pB.seekCount()
	pB.setPosition(5005 * time.Millisecond)
	shell.Preview().Tick(now.Add(80 * time.Millisecond))
	if len(factory.openedByBase("b.mp4")) != 1 || pB.isClosed() || !pB.Playing() {
		t.Fatal("expected same player to continue seamlessly across contiguous same-file Clip B -> Clip C")
	}
	if pB.seekCount() != seeksBeforeC {
		t.Fatalf("expected zero seek glitches for contiguous same-file Clip B -> Clip C, seeks went %d -> %d", seeksBeforeC, pB.seekCount())
	}
	if got := shell.Timeline().Playhead(); got != 9005*time.Millisecond {
		t.Fatalf("expected playhead 9.005s at Clip C transition, got %v", got)
	}

	// Reach end of Clip C (SourceOut=8s) -> auto-pause cleanly at TotalDuration() = 12s.
	pB.setPosition(8020 * time.Millisecond)
	needNext, _ := shell.Preview().Tick(now.Add(96 * time.Millisecond))
	if needNext {
		t.Fatal("expected Tick to return needNext=false after auto-pausing at timeline end")
	}
	if shell.Preview().Playing() || pB.Playing() {
		t.Fatal("expected playback to auto-pause at timeline end")
	}
	if got := shell.Timeline().Playhead(); got != 12*time.Second {
		t.Fatalf("expected playhead clamped at TotalDuration 12s, got %v", got)
	}

	// Pressing Play again while at TotalDuration rewinds to 0s and plays Clip A from SourceIn=2s.
	shell.Preview().Play()
	if !shell.Preview().Playing() {
		t.Fatal("expected Play at end to rewind and start playing")
	}
	if got := shell.Timeline().Playhead(); got != 0 {
		t.Fatalf("expected playhead rewound to 0s, got %v", got)
	}
	aPlayers = factory.openedByBase("a.mp4")
	if len(aPlayers) != 2 || aPlayers[1].lastSeek() != 2*time.Second || !aPlayers[1].Playing() {
		t.Fatalf("expected Clip A reopened at SourceIn 2s and playing on replay, opens=%d", len(aPlayers))
	}
}

func TestPreview_ScrubThrottleAndExactReleaseSeek(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
		"b.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"a.mp4": 10 * time.Second,
		"b.mp4": 10 * time.Second,
	}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)

	idA := assetIDByBaseName(pool, "a.mp4")
	idB := assetIDByBaseName(pool, "b.mp4")
	shell.Timeline().track.Append(
		timeline.ClipInput{AssetID: idA, Name: "a.mp4", SourceDuration: 10 * time.Second},
		timeline.ClipInput{AssetID: idB, Name: "b.mp4", SourceDuration: 10 * time.Second},
	)
	shell.Preview().OnTimelineChanged()

	t0 := time.Unix(2000, 0)
	pA := factory.openedByBase("a.mp4")[0]
	baseSeeks := pA.seekCount()

	// Press at t=1s (0ms elapsed): seeks immediately.
	shell.Preview().BeginTrackScrub(1*time.Second, t0)
	if pA.seekCount() != baseSeeks+1 || pA.lastSeek() != 1*time.Second {
		t.Fatalf("expected immediate seek to 1s on scrub start, seeks=%v", pA.seeks)
	}

	// Rapid moves at +10ms, +20ms, +30ms (< 40ms throttle): playhead updates immediately, decoder Seek throttled.
	shell.Preview().UpdateTrackScrub(2*time.Second, t0.Add(10*time.Millisecond))
	shell.Preview().UpdateTrackScrub(3*time.Second, t0.Add(20*time.Millisecond))
	shell.Preview().UpdateTrackScrub(4*time.Second, t0.Add(30*time.Millisecond))
	if shell.Timeline().Playhead() != 4*time.Second {
		t.Fatalf("expected playhead UI to track 4s immediately during throttle, got %v", shell.Timeline().Playhead())
	}
	if pA.seekCount() != baseSeeks+1 {
		t.Fatalf("expected decoder seeks throttled during <40ms drag moves, got %d seeks (%v)", pA.seekCount()-baseSeeks, pA.seeks)
	}

	// Move at +40ms: dispatches throttled seek to 5s.
	shell.Preview().UpdateTrackScrub(5*time.Second, t0.Add(40*time.Millisecond))
	if pA.seekCount() != baseSeeks+2 || pA.lastSeek() != 5*time.Second {
		t.Fatalf("expected throttled seek at 40ms to 5s, got seeks=%v", pA.seeks)
	}

	// Release at +50ms (only 10ms after last throttled seek!) crossing into Clip B (13.25s -> Clip B 3.25s):
	// EndTrackScrub must unconditionally dispatch an exact seek!
	shell.Preview().EndTrackScrub(13250*time.Millisecond, t0.Add(50*time.Millisecond))
	bPlayers := factory.openedByBase("b.mp4")
	if len(bPlayers) != 1 || bPlayers[0].lastSeek() != 3250*time.Millisecond {
		t.Fatalf("expected unconditional exact seek to Clip B 3.25s on release, bPlayers=%d", len(bPlayers))
	}
	if shell.Timeline().Playhead() != 13250*time.Millisecond {
		t.Fatalf("expected final playhead 13.25s, got %v", shell.Timeline().Playhead())
	}
}

func TestPreview_ShortcutsSteppingJumpVolumeAndMute(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a30.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
		"b60.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 60, Duration: 10 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"a30.mp4": 10 * time.Second,
		"b60.mp4": 10 * time.Second,
	}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)

	idA := assetIDByBaseName(pool, "a30.mp4")
	idB := assetIDByBaseName(pool, "b60.mp4")
	shell.Timeline().AppendAsset(idA)
	shell.Timeline().AppendAsset(idB)

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// Volume slider stays collapsed until hovering the volume icon button.
	if _, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyPreviewVolume)); ok {
		t.Fatal("expected inline volume slider to be hidden until hovering volume icon")
	}

	// Mute button silences effective volume to 0 while keeping stored volume=1, and does NOT steal Space focus.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyPreviewMute)); err != nil {
		t.Fatalf("click mute failed: %v", err)
	}
	if !shell.Preview().Muted() || shell.Preview().EffectiveVolume() != 0 || shell.Preview().Volume() != 1.0 {
		t.Fatalf("unexpected mute state: muted=%v eff=%v vol=%v", shell.Preview().Muted(), shell.Preview().EffectiveVolume(), shell.Preview().Volume())
	}

	// Space toggles play immediately after clicking Mute button.
	tester.Key(0, mygoui.KeySpace)
	if !shell.Preview().Playing() {
		t.Fatal("expected Space to start playback even after clicking Mute button")
	}

	// Space auto-repeat does not flicker Play/Pause.
	tester.KeyRepeat(0, mygoui.KeySpace)
	if !shell.Preview().Playing() {
		t.Fatal("expected Space auto-repeat not to toggle playback")
	}

	// Unmute restores full volume to active player.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyPreviewUnmute)); err != nil {
		t.Fatalf("click unmute failed: %v", err)
	}
	if shell.Preview().Muted() || shell.Preview().EffectiveVolume() != 1.0 {
		t.Fatalf("expected unmute to restore volume 1.0, got muted=%v eff=%v", shell.Preview().Muted(), shell.Preview().EffectiveVolume())
	}

	// Hover volume button to reveal vertical volume popover and percentage label.
	muteRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyPreviewMute))
	if !ok {
		t.Fatal("expected mute/volume button in transport bar")
	}
	muteCX := muteRect.X + muteRect.W*0.5
	muteCY := muteRect.Y + muteRect.H*0.5
	tester.Move(muteCX, muteCY)
	tester.Frame()

	volRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyPreviewVolume))
	if !ok {
		t.Fatal("expected vertical volume slider in hover popover")
	}
	if volRect.H <= volRect.W {
		t.Fatalf("expected vertical volume slider bounds (H > W), got %+v", volRect)
	}
	if !tester.HasText("100%") {
		t.Fatalf("expected 100%% label in hover volume popover, got texts %q", tester.Texts())
	}

	// Drag vertical volume slider downward to ~40% from bottom.
	volCX := volRect.X + volRect.W*0.5
	targetY := volRect.Y + volRect.H - 6 - (volRect.H-12)*0.4
	tester.Press(volCX, volRect.Y+6)
	tester.Move(volCX, targetY)
	tester.Release(volCX, targetY)
	tester.Frame()
	if vol := shell.Preview().Volume(); vol <= 0.25 || vol >= 0.55 {
		t.Fatalf("expected dragged vertical volume around 0.4, got %v", vol)
	}

	// Mouse wheel over the volume button/popover steps volume up and down.
	beforeWheel := shell.Preview().Volume()
	tester.Wheel(muteCX, muteCY, 0, -40)
	tester.Frame()
	if got := shell.Preview().Volume(); math.Abs(got-min(beforeWheel+0.05, 1)) > 1e-6 {
		t.Fatalf("expected scroll up to raise volume from %v to %v, got %v", beforeWheel, min(beforeWheel+0.05, 1), got)
	}
	tester.Wheel(muteCX, muteCY, 0, 40)
	tester.Frame()
	if got := shell.Preview().Volume(); math.Abs(got-beforeWheel) > 1e-6 {
		t.Fatalf("expected scroll down to restore volume %v, got %v", beforeWheel, got)
	}

	// Moving away closes the hover popover after close grace + exit animation.
	tester.Move(10, 10)
	tester.Advance(volumeHoverCloseGrace + theme.Motion.Fast + 40*time.Millisecond)
	if _, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyPreviewVolume)); ok {
		t.Fatal("expected hover volume slider to dismiss after pointer leaves")
	}

	// Space pauses playback.
	tester.Key(0, mygoui.KeySpace)
	if shell.Preview().Playing() {
		t.Fatal("expected Space to pause playback")
	}

	// Play button uses the compact TransportBtnSize (24x24).
	playRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyPreviewPlay))
	if !ok {
		t.Fatal("expected play button in preview control bar")
	}
	if playRect.W != theme.Spacing.TransportBtnSize || playRect.H != theme.Spacing.TransportBtnSize {
		t.Fatalf("expected play button size %vx%v, got %vx%v",
			theme.Spacing.TransportBtnSize, theme.Spacing.TransportBtnSize, playRect.W, playRect.H)
	}

	// Single-frame step forward (30fps) and backward with Ctrl+Right / Ctrl+Left.
	shell.Timeline().SetPlayhead(0)
	tester.Frame()
	tester.Key(mygoui.Ctrl, mygoui.KeyRight)
	want30 := timeline.FrameDuration(30)
	if got := shell.Timeline().Playhead(); got != want30 {
		t.Fatalf("expected Ctrl+KeyRight step by 30fps frame (%v), got %v", want30, got)
	}
	tester.Key(mygoui.Ctrl, mygoui.KeyLeft)
	if got := shell.Timeline().Playhead(); got != 0 {
		t.Fatalf("expected Ctrl+KeyLeft step back to 0, got %v", got)
	}

	// Shift + Right / Left jumps ±5s across clip boundary (0 -> 5s -> 10s -> 15s -> 10s).
	tester.Key(mygoui.Shift, mygoui.KeyRight)
	tester.Key(mygoui.Shift, mygoui.KeyRight)
	tester.Key(mygoui.Shift, mygoui.KeyRight)
	if got := shell.Timeline().Playhead(); got != 15*time.Second {
		t.Fatalf("expected 3x Shift+Right to jump to 15s in Clip B, got %v", got)
	}
	// Step forward inside 60fps Clip B uses 60fps frame duration via Ctrl+Right.
	tester.Key(mygoui.Ctrl, mygoui.KeyRight)
	want60 := 15*time.Second + timeline.FrameDuration(60)
	if got := shell.Timeline().Playhead(); got != want60 {
		t.Fatalf("expected Ctrl+KeyRight in 60fps Clip B to land at %v, got %v", want60, got)
	}

	// Step across boundary backwards (10s - 1 frame lands back in Clip A via Ctrl+Left).
	shell.Timeline().SetPlayhead(10 * time.Second)
	tester.Frame()
	tester.Key(mygoui.Ctrl, mygoui.KeyLeft)
	if got := shell.Timeline().Playhead(); got >= 10*time.Second {
		t.Fatalf("expected Ctrl+KeyLeft at 10s boundary to step back into Clip A, got %v", got)
	}
}

func TestPreview_DualModeAssetAndTrackSwitching(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"clip_one.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
		"clip_two.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 8 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"clip_one.mp4": 10 * time.Second,
		"clip_two.mp4": 8 * time.Second,
	}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)

	idOne := assetIDByBaseName(pool, "clip_one.mp4")
	shell.Timeline().AppendAsset(idOne)

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// Default mode is Track Preview showing clip_one.mp4 in the right Inspector (with no floating overlay badge).
	if shell.Preview().Mode() != PreviewModeTrack {
		t.Fatalf("expected initial mode PreviewModeTrack, got %v", shell.Preview().Mode())
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorModeTrack)) || !tester.HasText("clip_one.mp4") {
		t.Fatalf("expected inspector track mode & clip_one.mp4; texts=%v", tester.Texts())
	}

	// Single-click clip_two.mp4 in left MediaBin -> enters Asset Mode reflected in Inspector.
	if err := tester.Click("clip_two.mp4"); err != nil {
		t.Fatalf("click clip_two.mp4 failed: %v", err)
	}
	if shell.Preview().Mode() != PreviewModeAsset {
		t.Fatalf("expected PreviewModeAsset after clicking media card, got %v", shell.Preview().Mode())
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorModeAsset)) || !tester.HasText("clip_two.mp4") {
		t.Fatalf("expected inspector asset mode & clip_two.mp4; texts=%v", tester.Texts())
	}

	// Jump +5s inside standalone Asset Mode and verify timeline playhead is untouched.
	tester.Key(mygoui.Shift, mygoui.KeyRight)
	pos, total := shell.Preview().CurrentTime()
	if pos != 5*time.Second || total != 8*time.Second {
		t.Fatalf("expected asset mode time 5s/8s, got %v/%v", pos, total)
	}
	if shell.Timeline().Playhead() != 0 {
		t.Fatalf("expected timeline playhead untouched at 0 during asset preview, got %v", shell.Timeline().Playhead())
	}

	// Click bottom timeline ruler -> immediately switches back to Track Mode.
	fitRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyTimelineFitWindow))
	if !ok {
		t.Fatal("expected timeline Fit button")
	}
	tester.ClickAt(theme.Spacing.SidebarDefaultWidth+180, fitRect.Y+fitRect.H+theme.Spacing.TimelineRulerHeight*0.5)
	tester.Frame()

	if shell.Preview().Mode() != PreviewModeTrack {
		t.Fatalf("expected timeline interaction to switch back to PreviewModeTrack, got %v", shell.Preview().Mode())
	}
	if !tester.HasText(i18n.T(i18n.LangZhCN, i18n.KeyInspectorModeTrack)) || !tester.HasText("clip_one.mp4") {
		t.Fatalf("expected track preview mode restored after clicking timeline; texts=%v", tester.Texts())
	}
}

func TestPreview_SourceReplacementPreservesPosition(t *testing.T) {
	srcDir := t.TempDir()
	cacheDir := t.TempDir()
	srcPath := filepath.Join(srcDir, "clip.mkv")
	if err := os.WriteFile(srcPath, []byte("mkv"), 0o644); err != nil {
		t.Fatal(err)
	}
	newPath := filepath.Join(cacheDir, "preprocessed", "preprocessed.mp4")
	if err := os.MkdirAll(filepath.Dir(newPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newPath, []byte("mp4"), 0o644); err != nil {
		t.Fatal(err)
	}

	factory := newFakePlayerFactory(map[string]time.Duration{
		"clip.mkv":         10 * time.Second,
		"preprocessed.mp4": 10 * time.Second,
	}, true)

	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		CacheDir:          cacheDir,
		Workers:           1,
		PreprocessWorkers: 1,
		GetBinaries:       func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, filePath string) (media.ProbeResult, error) {
			health := media.HealthRemux
			if filePath == newPath {
				health = media.HealthNative
			}
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, Duration: 10 * time.Second, Health: health,
			}, nil
		},
		PreprocessFunc: func(_ context.Context, _ media.PreprocessRequest, _ func(media.PreprocessProgress)) (media.PreprocessResult, error) {
			return media.PreprocessResult{OutputPath: newPath, Mode: media.PreprocessRemux, Encoder: "copy"}, nil
		},
		ThumbFunc: stubThumbFunc,
		OnSourceReplaced: func(assetID, effectivePath string) {
			if shell != nil {
				shell.Preview().OnSourceReplaced(assetID, effectivePath)
			}
		},
	})
	t.Cleanup(pool.Close)

	shell = NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:    t.TempDir(),
			CacheDir:    cacheDir,
			Initial:     settings.Default(),
			InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        factory.open,
		},
	})
	t.Cleanup(shell.Close)

	shell.MediaBin().ImportPaths([]string{srcPath}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}

	id := assetIDByBaseName(pool, "clip.mkv")
	shell.Timeline().AppendAsset(id)
	shell.Timeline().SetPlayhead(4 * time.Second)
	shell.Preview().Play()

	oldOpened := factory.openedByBase("clip.mkv")
	if len(oldOpened) != 1 {
		t.Fatalf("expected original clip.mkv player open before preprocess replacement, got %d", len(oldOpened))
	}

	if !pool.PreprocessAsset(id) {
		t.Fatal("expected PreprocessAsset to enqueue clip.mkv")
	}
	if err := pool.WaitPreprocessIdle(ctx); err != nil {
		t.Fatal(err)
	}

	if !oldOpened[0].isClosed() {
		t.Fatal("expected old clip.mkv player to be closed on source replacement")
	}
	replaced := factory.openedByBase("preprocessed.mp4")
	if len(replaced) != 1 {
		t.Fatalf("expected preprocessed.mp4 player opened on source replacement, got %d", len(replaced))
	}
	if replaced[0].lastSeek() != 4*time.Second || !replaced[0].Playing() {
		t.Fatalf("expected replaced player seeked to 4s and playing, got seek=%v playing=%v", replaced[0].lastSeek(), replaced[0].Playing())
	}
	if got := shell.Timeline().Playhead(); got != 4*time.Second {
		t.Fatalf("expected playhead preserved at 4s during OnSourceReplaced, got %v", got)
	}
	if !shell.Preview().Playing() {
		t.Fatal("expected playing state preserved across OnSourceReplaced")
	}
}

func TestPreview_EarlySeekDeferredUntilPlayerReady(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"trimmed.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 20 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"trimmed.mp4": 0, // initialReady=false and Duration()=0 simulates HAVE_NOTHING
	}, false)
	shell, pool := setupPreviewTestShell(t, specs, factory)

	id := assetIDByBaseName(pool, "trimmed.mp4")
	shell.Timeline().track.Append(timeline.ClipInput{
		AssetID:        id,
		Name:           "trimmed.mp4",
		SourceDuration: 20 * time.Second,
		SourceIn:       6 * time.Second,
		SourceOut:      12 * time.Second,
	})
	shell.Preview().OnTimelineChanged()
	shell.Preview().Play()

	p := factory.openedByBase("trimmed.mp4")[0]
	if p.seekCount() != 0 {
		t.Fatalf("expected Seek(SourceIn) deferred while player not ready and duration=0, got %v", p.seeks)
	}
	if p.Playing() {
		t.Fatal("expected Play() held while initial SourceIn seek is pending so audio does not burst from t=0")
	}

	// Player becomes ready -> Tick flushes deferred Seek(6s) and starts playback.
	p.setReady(true, 20*time.Second)
	shell.Preview().Tick(time.Unix(3000, 0))
	if p.seekCount() != 1 || p.lastSeek() != 6*time.Second {
		t.Fatalf("expected pending seek 6s flushed once ready, got seeks=%v", p.seeks)
	}
	if !p.Playing() {
		t.Fatal("expected playback to begin immediately after deferred seek flushes")
	}
}

func TestPreview_CtrlFineJumpAndPlaybackRate(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 6 * time.Second, Health: media.HealthNative},
		"b.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 6 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"a.mp4": 6 * time.Second,
		"b.mp4": 6 * time.Second,
	}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)

	idA := assetIDByBaseName(pool, "a.mp4")
	idB := assetIDByBaseName(pool, "b.mp4")
	shell.Timeline().AppendAsset(idA)
	shell.Timeline().AppendAsset(idB)

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// Default rate is 1.0x.
	if !tester.HasText("1.0x") {
		t.Fatalf("expected 1.0x speed trigger in control bar; texts=%v", tester.Texts())
	}

	// Right / Left jumps ±1s across boundary (5s -> 7s in Clip B, 7s -> 5s in Clip A, clamps at 0).
	shell.Timeline().SetPlayhead(5 * time.Second)
	tester.Frame()
	tester.Key(0, mygoui.KeyRight)
	tester.Key(0, mygoui.KeyRight)
	if got := shell.Timeline().Playhead(); got != 7*time.Second {
		t.Fatalf("expected 2x Right from 5s to jump to 7s in Clip B, got %v", got)
	}

	// Left jumps -1s back across boundary to 5s in Clip A, and clamps cleanly at 0.
	tester.Key(0, mygoui.KeyLeft)
	tester.Key(0, mygoui.KeyLeft)
	if got := shell.Timeline().Playhead(); got != 5*time.Second {
		t.Fatalf("expected 2x Left from 7s to jump to 5s in Clip A, got %v", got)
	}
	shell.Timeline().SetPlayhead(400 * time.Millisecond)
	tester.Frame()
	tester.Key(0, mygoui.KeyLeft)
	if got := shell.Timeline().Playhead(); got != 0 {
		t.Fatalf("expected Left near start to clamp to 0, got %v", got)
	}

	// Right preserves playing state while playing.
	tester.Key(0, mygoui.KeySpace)
	if !shell.Preview().Playing() {
		t.Fatal("expected Space to start playback")
	}
	tester.Key(0, mygoui.KeyRight)
	if !shell.Preview().Playing() || shell.Timeline().Playhead() != 1*time.Second {
		t.Fatalf("expected playing state preserved and playhead 1s after Right, playing=%v pos=%v",
			shell.Preview().Playing(), shell.Timeline().Playhead())
	}
	tester.Key(0, mygoui.KeySpace)

	// Open speed popover (smooth enter animation), select 1.5x, verify exit transition completes.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyPreviewSpeed)); err != nil {
		t.Fatalf("click speed trigger failed: %v", err)
	}
	if !tester.FramePending() {
		t.Fatal("expected speed popover open transition frame pending")
	}
	tester.Advance(theme.Motion.Fast + 20*time.Millisecond)
	tester.Frame()
	for _, wantOpt := range []string{"0.5x", "0.75x", "1.5x", "3.0x", "4.0x"} {
		if !tester.HasText(wantOpt) {
			t.Fatalf("expected speed popover option %s; texts=%v", wantOpt, tester.Texts())
		}
	}
	if err := tester.Click("1.5x"); err != nil {
		t.Fatalf("click 1.5x option failed: %v", err)
	}
	if shell.Preview().Rate() != 1.5 {
		t.Fatalf("expected PreviewState.Rate() = 1.5, got %v", shell.Preview().Rate())
	}
	aPlayers := factory.openedByBase("a.mp4")
	pA := aPlayers[len(aPlayers)-1]
	if pA.Rate() != 1.5 {
		t.Fatalf("expected active player rate 1.5, got %v", pA.Rate())
	}
	if !tester.FramePending() {
		t.Fatal("expected speed popover close transition frame pending")
	}
	tester.Advance(theme.Motion.Fast + 20*time.Millisecond)
	tester.Frame()
	if tester.HasText("0.75x") {
		t.Fatal("expected speed popover to finish closing after exit animation")
	}

	// Select 2.0x and verify prewarmed standby & cross-clip handoff inherit 2.0x rate,
	// and keyboard shortcuts (Space, Right) still work without focus loss.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyPreviewSpeed)); err != nil {
		t.Fatalf("reopen speed popover failed: %v", err)
	}
	tester.Advance(theme.Motion.Fast + 20*time.Millisecond)
	tester.Frame()
	if err := tester.Click("2.0x"); err != nil {
		t.Fatalf("click 2.0x option failed: %v", err)
	}
	tester.Advance(theme.Motion.Fast + 20*time.Millisecond)
	tester.Frame()
	if shell.Preview().Rate() != 2.0 || pA.Rate() != 2.0 {
		t.Fatalf("expected rate 2.0 on preview and active player, got preview=%v player=%v", shell.Preview().Rate(), pA.Rate())
	}

	tester.Key(0, mygoui.KeySpace)
	if !shell.Preview().Playing() {
		t.Fatal("expected Space shortcut to keep working after selecting speed preset")
	}
	// At 2.0x rate, scaled prewarm lead (4s) prewarms Clip B while 3.5s from end.
	pA.setPosition(2500 * time.Millisecond)
	now := time.Unix(4000, 0)
	shell.Preview().Tick(now)
	bPlayers := factory.openedByBase("b.mp4")
	if len(bPlayers) == 0 {
		t.Fatal("expected standby b.mp4 prewarmed with 2.0x scaled lead")
	}
	standbyB := bPlayers[len(bPlayers)-1]
	if standbyB.Rate() != 2.0 {
		t.Fatalf("expected prewarmed standby player to inherit 2.0x rate, got %v", standbyB.Rate())
	}

	// Handoff across Clip A -> Clip B keeps 2.0x rate on promoted player.
	pA.setPosition(6010 * time.Millisecond)
	shell.Preview().Tick(now.Add(16 * time.Millisecond))
	if standbyB.Rate() != 2.0 || !standbyB.Playing() {
		t.Fatalf("expected promoted Clip B player playing at 2.0x, rate=%v playing=%v", standbyB.Rate(), standbyB.Playing())
	}
	tester.Key(0, mygoui.KeySpace)

	// Asset mode also supports Left / Right 1s jump.
	if err := tester.Click("a.mp4"); err != nil {
		t.Fatalf("click a.mp4 in media bin failed: %v", err)
	}
	tester.Key(0, mygoui.KeyRight)
	pos, _ := shell.Preview().CurrentTime()
	if pos != 1*time.Second {
		t.Fatalf("expected Right in Asset Mode to seek to 1s, got %v", pos)
	}
	tester.Key(0, mygoui.KeyLeft)
	pos, _ = shell.Preview().CurrentTime()
	if pos != 0 {
		t.Fatalf("expected Left in Asset Mode to seek back to 0, got %v", pos)
	}

	// Rate normalization & bounds clamping.
	shell.Preview().SetRate(0)
	if shell.Preview().Rate() != 1.0 {
		t.Fatalf("expected SetRate(0) fallback to 1.0, got %v", shell.Preview().Rate())
	}
	shell.Preview().SetRate(math.NaN())
	if shell.Preview().Rate() != 1.0 {
		t.Fatalf("expected SetRate(NaN) fallback to 1.0, got %v", shell.Preview().Rate())
	}
	shell.Preview().SetRate(0.05)
	if shell.Preview().Rate() != previewMinRate {
		t.Fatalf("expected SetRate(0.05) clamped to %v, got %v", previewMinRate, shell.Preview().Rate())
	}
	shell.Preview().SetRate(10.0)
	if shell.Preview().Rate() != previewMaxRate {
		t.Fatalf("expected SetRate(10.0) clamped to %v, got %v", previewMaxRate, shell.Preview().Rate())
	}

	// Ctrl + Up / Down steps through 0.5 -> 0.75 -> 1.0 -> 1.25 -> 1.5 -> 2.0 -> 3.0 -> 4.0 and back.
	shell.Preview().SetRate(0.5)
	tester.Frame()
	wantUp := []float64{0.75, 1.0, 1.25, 1.5, 2.0, 3.0, 4.0, 4.0}
	for _, want := range wantUp {
		tester.Key(mygoui.Ctrl, mygoui.KeyUp)
		if got := shell.Preview().Rate(); got != want {
			t.Fatalf("expected Ctrl+Up to step rate to %v, got %v", want, got)
		}
	}
	wantDown := []float64{3.0, 2.0, 1.5, 1.25, 1.0, 0.75, 0.5, 0.5}
	for _, want := range wantDown {
		tester.Key(mygoui.Ctrl, mygoui.KeyDown)
		if got := shell.Preview().Rate(); got != want {
			t.Fatalf("expected Ctrl+Down to step rate to %v, got %v", want, got)
		}
	}

	// Up / Down adjusts volume by 5% steps, clamps to [0, 1], and unmutes when raising from mute.
	shell.Preview().SetVolume(0.5)
	shell.Preview().SetMuted(false)
	tester.Frame()
	tester.Key(0, mygoui.KeyUp)
	if got := shell.Preview().EffectiveVolume(); got != 0.55 {
		t.Fatalf("expected KeyUp to raise volume to 0.55, got %v", got)
	}
	tester.Key(0, mygoui.KeyDown)
	tester.Key(0, mygoui.KeyDown)
	if got := shell.Preview().EffectiveVolume(); got != 0.45 {
		t.Fatalf("expected 2x KeyDown to lower volume to 0.45, got %v", got)
	}
	shell.Preview().SetMuted(true)
	tester.Frame()
	tester.Key(0, mygoui.KeyDown)
	if got := shell.Preview().EffectiveVolume(); got != 0 {
		t.Fatalf("expected KeyDown while muted to stay at 0, got %v", got)
	}
	tester.Key(0, mygoui.KeyUp)
	if shell.Preview().Muted() || shell.Preview().EffectiveVolume() != 0.05 {
		t.Fatalf("expected KeyUp from muted to unmute at 0.05, muted=%v eff=%v", shell.Preview().Muted(), shell.Preview().EffectiveVolume())
	}
}

func TestPreview_LeftMediaBinSyncsToTimelinePlayheadAndSegmentFirstFrame(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 20 * time.Second, Health: media.HealthNative},
		"b.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 20 * time.Second, Health: media.HealthNative},
		"c.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 15 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"a.mp4": 20 * time.Second,
		"b.mp4": 20 * time.Second,
		"c.mp4": 15 * time.Second,
	}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)

	idA := assetIDByBaseName(pool, "a.mp4")
	idB := assetIDByBaseName(pool, "b.mp4")
	idC := assetIDByBaseName(pool, "c.mp4")

	if !shell.Timeline().AppendAsset(idA) || !shell.Timeline().AppendAsset(idB) {
		t.Fatal("failed to append a.mp4 and b.mp4")
	}
	clips := shell.Timeline().Clips()
	shell.Timeline().TrimClipLeft(clips[0].ID, 4*time.Second, time.Now(), false)
	shell.Timeline().TrimClipRight(clips[0].ID, 14*time.Second, time.Now(), false)
	shell.Timeline().TrimClipLeft(clips[1].ID, 6*time.Second, time.Now(), false)
	shell.Timeline().TrimClipRight(clips[1].ID, 16*time.Second, time.Now(), false)

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	// Move timeline playhead to 3.5s (inside a.mp4 at SourceTime = 4s + 3.5s = 7.5s).
	shell.Timeline().SetPlayhead(3500 * time.Millisecond)
	tester.Frame()

	// Case 1: Current timeline playhead's video -> syncs to 7.5s.
	if err := tester.Click("a.mp4"); err != nil {
		t.Fatalf("click a.mp4 failed: %v", err)
	}
	if shell.Preview().Mode() != PreviewModeAsset {
		t.Fatalf("expected PreviewModeAsset, got %v", shell.Preview().Mode())
	}
	pos, _ := shell.Preview().CurrentTime()
	if pos != 7500*time.Millisecond {
		t.Fatalf("expected a.mp4 Asset Mode synced to 7.5s, got %v", pos)
	}
	aPlayers := factory.openedByBase("a.mp4")
	if len(aPlayers) == 0 || aPlayers[len(aPlayers)-1].lastSeek() != 7500*time.Millisecond {
		t.Fatalf("expected a.mp4 player sought to 7.5s, got %v", aPlayers[len(aPlayers)-1].lastSeek())
	}

	// Case 2: Non-current video already trimmed on timeline -> syncs to first frame SourceIn (6s).
	if err := tester.Click("b.mp4"); err != nil {
		t.Fatalf("click b.mp4 failed: %v", err)
	}
	if shell.Preview().Mode() != PreviewModeAsset {
		t.Fatalf("expected PreviewModeAsset, got %v", shell.Preview().Mode())
	}
	pos, _ = shell.Preview().CurrentTime()
	if pos != 6*time.Second {
		t.Fatalf("expected b.mp4 Asset Mode synced to 6s, got %v", pos)
	}
	bPlayers := factory.openedByBase("b.mp4")
	if len(bPlayers) == 0 || bPlayers[len(bPlayers)-1].lastSeek() != 6*time.Second {
		t.Fatalf("expected b.mp4 player sought to 6s, got %v", bPlayers[len(bPlayers)-1].lastSeek())
	}

	// Case 3: Video NOT on timeline -> starts at 0s.
	if err := tester.Click("c.mp4"); err != nil {
		t.Fatalf("click c.mp4 failed: %v", err)
	}
	if shell.Preview().Mode() != PreviewModeAsset {
		t.Fatalf("expected PreviewModeAsset, got %v", shell.Preview().Mode())
	}
	pos, _ = shell.Preview().CurrentTime()
	if pos != 0 {
		t.Fatalf("expected c.mp4 Asset Mode at 0s, got %v", pos)
	}

	// Case 4: Split b.mp4 at 14s, select segment 2 while playhead is at 2s -> syncs to 10s;
	// clear selection -> syncs to first segment's 6s.
	shell.Timeline().SetPlayhead(14 * time.Second)
	if !shell.Timeline().SplitAtPlayhead(time.Now(), false) {
		t.Fatal("failed to split b.mp4 at 14s")
	}
	shell.Timeline().SetPlayhead(2 * time.Second)
	tester.Frame()

	fitRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyTimelineFitWindow))
	if !ok {
		t.Fatal("expected Fit button")
	}
	vp := shell.Timeline().DisplayViewport()
	canvasLeftX := float32(1280) - float32(vp.Width)
	laneMidY := fitRect.Y + fitRect.H + 5 + shell.Timeline().lastLaneTop + shell.Timeline().lastClipH*0.5
	seg2X := canvasLeftX + float32(vp.TimeToX(17*time.Second))
	tester.ClickAt(seg2X, laneMidY)
	shell.Timeline().SetPlayhead(2 * time.Second)
	tester.Frame()
	if err := tester.Click("b.mp4"); err != nil {
		t.Fatalf("click b.mp4 with seg2 selected failed: %v", err)
	}
	pos, _ = shell.Preview().CurrentTime()
	if pos != 10*time.Second {
		t.Fatalf("expected b.mp4 Asset Mode synced to selected segment 2 SourceIn=10s, got %v", pos)
	}

	// Clear timeline selection by clicking empty track area past 20s, then restore playhead to 2s.
	emptyX := canvasLeftX + float32(vp.TimeToX(23*time.Second))
	tester.ClickAt(emptyX, laneMidY)
	shell.Timeline().SetPlayhead(2 * time.Second)
	tester.Frame()

	if err := tester.Click("b.mp4"); err != nil {
		t.Fatalf("click b.mp4 with no selection failed: %v", err)
	}
	pos, _ = shell.Preview().CurrentTime()
	if pos != 6*time.Second {
		t.Fatalf("expected b.mp4 Asset Mode synced to first segment SourceIn=6s, got %v", pos)
	}
	_ = idC
}

func TestPreview_TrimLivePreviewThrottleAndTrackRestore(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{"a.mp4": 10 * time.Second}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)
	idA := assetIDByBaseName(pool, "a.mp4")
	if !shell.Timeline().AppendAsset(idA) {
		t.Fatal("failed to append a.mp4")
	}
	shell.Timeline().SetPlayhead(1 * time.Second)

	t0 := time.Unix(2000, 0)
	shell.Preview().BeginTrimPreview(idA, 2*time.Second, t0)
	if !shell.Preview().TrimPreviewActive() {
		t.Fatal("expected TrimPreviewActive() == true after BeginTrimPreview")
	}
	aPlayers := factory.openedByBase("a.mp4")
	if len(aPlayers) == 0 {
		t.Fatal("expected player opened for a.mp4")
	}
	pA := aPlayers[len(aPlayers)-1]
	if pA.lastSeek() != 2*time.Second {
		t.Fatalf("expected immediate seek to 2s, got %v", pA.lastSeek())
	}
	seeksAfterBegin := pA.seekCount()

	// Throttled (<40ms).
	shell.Preview().UpdateTrimPreview(idA, 3*time.Second, t0.Add(10*time.Millisecond))
	shell.Preview().UpdateTrimPreview(idA, 4*time.Second, t0.Add(20*time.Millisecond))
	if pA.seekCount() != seeksAfterBegin || pA.lastSeek() != 2*time.Second {
		t.Fatalf("expected throttled seeks within 40ms, count=%d lastSeek=%v", pA.seekCount(), pA.lastSeek())
	}

	// Past 40ms -> seeks to 5s.
	shell.Preview().UpdateTrimPreview(idA, 5*time.Second, t0.Add(45*time.Millisecond))
	if pA.lastSeek() != 5*time.Second || pA.seekCount() != seeksAfterBegin+1 {
		t.Fatalf("expected seek to 5s after 40ms throttle, count=%d lastSeek=%v", pA.seekCount(), pA.lastSeek())
	}

	// EndTrimPreview restores track playhead frame (1s).
	shell.Preview().EndTrimPreview(t0.Add(55 * time.Millisecond))
	if shell.Preview().TrimPreviewActive() {
		t.Fatal("expected TrimPreviewActive() == false after EndTrimPreview")
	}
	if pA.lastSeek() != 1*time.Second {
		t.Fatalf("expected player reconciled back to playhead 1s, got %v", pA.lastSeek())
	}
}

func TestPreview_AssetScrubInlineInControlBar(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{"a.mp4": 10 * time.Second}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)
	idA := assetIDByBaseName(pool, "a.mp4")
	if !shell.Timeline().AppendAsset(idA) {
		t.Fatal("failed to append a.mp4")
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()
	tester.Advance(theme.Motion.Smooth + 20*time.Millisecond)
	tester.Frame()

	scrubLabel := i18n.T(i18n.LangZhCN, i18n.KeyPreviewAssetScrub)
	if _, ok := tester.Find(scrubLabel); ok {
		t.Fatal("did not expect inline asset scrub bar in Track Mode")
	}
	playTrackRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyPreviewPlay))
	if !ok {
		t.Fatal("expected Play button in Track Mode control bar")
	}

	// Switch to Asset Mode -> scrub slider integrates inline on the same row as Play, timecode, and trailing actions.
	if err := tester.Click("a.mp4"); err != nil {
		t.Fatalf("click a.mp4 failed: %v", err)
	}
	tester.Advance(theme.Motion.Standard + 20*time.Millisecond)
	tester.Frame()

	playAssetRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyPreviewPlay))
	if !ok {
		t.Fatal("expected Play button in Asset Mode control bar")
	}
	scrubRect, ok := tester.Find(scrubLabel)
	if !ok {
		t.Fatal("expected inline asset scrub slider in Asset Mode control bar")
	}
	snapRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyPreviewSnapshot))
	if !ok {
		t.Fatal("expected Snapshot button in control bar")
	}

	if math.Abs(float64(playAssetRect.Y-playTrackRect.Y)) > 0.5 {
		t.Fatalf("expected inline scrub bar not to shift Play button vertically: trackY=%v assetY=%v", playTrackRect.Y, playAssetRect.Y)
	}
	playMidY := playAssetRect.Y + playAssetRect.H*0.5
	scrubMidY := scrubRect.Y + scrubRect.H*0.5
	if math.Abs(float64(scrubMidY-playMidY)) > 2.0 {
		t.Fatalf("expected asset scrub slider aligned inline with Play row: playMidY=%v scrubMidY=%v", playMidY, scrubMidY)
	}
	if scrubRect.X <= playAssetRect.X+playAssetRect.W || scrubRect.X+scrubRect.W >= snapRect.X {
		t.Fatalf("expected scrub slider between Play (%+v) and Snapshot (%+v), got %+v", playAssetRect, snapRect, scrubRect)
	}

	// Drag inline scrub bar to ~50% -> seeks asset preview near 5s.
	dragX := scrubRect.X + scrubRect.W*0.5
	tester.Press(scrubRect.X+8, scrubMidY)
	tester.Move(dragX, scrubMidY)
	tester.Release(dragX, scrubMidY)
	tester.Frame()
	if cur, _ := shell.Preview().CurrentTime(); cur < 4500*time.Millisecond || cur > 5500*time.Millisecond {
		t.Fatalf("expected inline scrub drag to seek near 5s, got %v", cur)
	}

	// Switch back to Track Mode -> inline asset scrub slider disappears cleanly.
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyPreviewBackToTrack)); err != nil {
		t.Fatalf("click Back to Track failed: %v", err)
	}
	tester.Frame()
	if _, ok := tester.Find(scrubLabel); ok {
		t.Fatal("expected inline asset scrub slider to disappear after returning to Track Mode")
	}
}

func TestPreview_TransportButtonTooltipAndShortcut(t *testing.T) {
	factory := newFakePlayerFactory(nil, true)
	shell, _ := setupPreviewTestShell(t, nil, factory)

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	playRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyPreviewPlay))
	if !ok {
		t.Fatal("expected preview Play transport button")
	}
	tester.Move(playRect.X+playRect.W*0.5, playRect.Y+playRect.H*0.5)
	tester.Advance(theme.Motion.TooltipDelay + 40*time.Millisecond)

	wantTip := i18n.T(i18n.LangZhCN, i18n.KeyTooltipPreviewPlay)
	if !tester.HasText(wantTip) || !tester.HasText("Space") {
		t.Fatalf("expected Play button tooltip %q + Space even when disabled, got texts %q", wantTip, tester.Texts())
	}
}

func TestPreview_SnapshotSourceAndCaptureFlow(t *testing.T) {
	srcDir := t.TempDir()
	cacheDir := t.TempDir()
	pA := filepath.Join(srcDir, "alpha.mp4")
	if err := os.WriteFile(pA, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}

	factory := newFakePlayerFactory(map[string]time.Duration{"alpha.mp4": 20 * time.Second}, true)
	var shell *ShellState
	pool := media.NewPool(media.PoolOptions{
		CacheDir:    cacheDir,
		Workers:     1,
		GetBinaries: func() media.Binaries { return media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"} },
		ProbeFunc: func(_ context.Context, _, _ string) (media.ProbeResult, error) {
			return media.ProbeResult{
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AvgFrameRate: 30, Duration: 20 * time.Second, Health: media.HealthNative,
			}, nil
		},
		ThumbFunc: stubThumbFunc,
		OnChange: func() {
			if shell != nil {
				shell.Invalidate()
			}
		},
	})
	defer pool.Close()

	var (
		mu             sync.Mutex
		pickedDefaults []string
		capturedReqs   []media.SnapshotRequest
		revealedPaths  []string
		openedPaths    []string
		nextReturnPath = filepath.Join(srcDir, "shot_01.png")
		captureErr     error
	)

	shell = NewShellState(ShellConfig{
		Runtime: ShellRuntimeConfig{
			DataRoot:    t.TempDir(),
			CacheDir:    cacheDir,
			Initial:     settings.Default(),
			InitialBins: media.Binaries{FFmpeg: "ffmpeg.exe", FFprobe: "ffprobe.exe"},
		},
		Media: ShellMediaHooks{
			Pool:             pool,
			DetectEncoder:    stubDetectEncoder,
			FilmstripExtract: stubFilmstripExtract,
			WaveformExtract:  stubWaveformExtract,
			OpenVideo:        factory.open,
			RunSnapshot: func(_ context.Context, req media.SnapshotRequest) (media.SnapshotResult, error) {
				mu.Lock()
				capturedReqs = append(capturedReqs, req)
				err := captureErr
				mu.Unlock()
				if err != nil {
					return media.SnapshotResult{}, err
				}
				return media.SnapshotResult{
					OutputPath: req.OutputPath,
					FileSize:   1024,
					Width:      1920,
					Height:     1080,
				}, nil
			},
		},
		Dialogs: ShellDialogs{
			PickSaveSnapshot: func(defaultPath string) (string, error) {
				mu.Lock()
				pickedDefaults = append(pickedDefaults, defaultPath)
				ret := nextReturnPath
				mu.Unlock()
				return ret, nil
			},
			RevealFile: func(path string) error {
				mu.Lock()
				revealedPaths = append(revealedPaths, path)
				mu.Unlock()
				return nil
			},
			PlayFile: func(path string) error {
				mu.Lock()
				openedPaths = append(openedPaths, path)
				mu.Unlock()
				return nil
			},
		},
	})
	defer shell.Close()

	shell.MediaBin().ImportPaths([]string{pA}, mygoui.Services{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	idA := assetIDByBaseName(pool, "alpha.mp4")

	// Empty timeline has no snapshot source.
	if _, ok := shell.Preview().CurrentSnapshotSource(); ok {
		t.Fatal("expected no snapshot source on empty timeline")
	}

	if !shell.Timeline().AppendAsset(idA) {
		t.Fatal("failed to append alpha.mp4")
	}
	clipID := shell.Timeline().Clips()[0].ID
	if !shell.Timeline().TrimClipLeft(clipID, 4*time.Second, time.Now(), false) {
		t.Fatal("failed to trim left")
	}
	shell.Preview().BeginTrackScrub(3*time.Second, time.Now())
	shell.Preview().EndTrackScrub(3*time.Second, time.Now())

	src, ok := shell.Preview().CurrentSnapshotSource()
	if !ok || src.VideoPath != pA || src.Timestamp != 7*time.Second {
		t.Fatalf("expected track snapshot source at 7s (4s In + 3s playhead), got ok=%v src=%+v", ok, src)
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	// Start playback, then click the Snapshot transport button -> must pause preview and capture frame.
	shell.Preview().Play()
	if !shell.Preview().Playing() {
		t.Fatal("expected preview playing before snapshot")
	}
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeyPreviewSnapshot)); err != nil {
		t.Fatalf("click snapshot button failed: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := len(capturedReqs)
		mu.Unlock()
		if n >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for RunSnapshot call")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if shell.Preview().Playing() {
		t.Fatal("expected snapshot action to pause active playback")
	}
	mu.Lock()
	defPath := pickedDefaults[0]
	req := capturedReqs[0]
	mu.Unlock()
	if filepath.Dir(defPath) != srcDir || filepath.Ext(defPath) != ".png" {
		t.Fatalf("expected default snapshot path in %q with .png ext, got %q", srcDir, defPath)
	}
	if req.VideoPath != pA || req.OutputPath != filepath.Join(srcDir, "shot_01.png") || req.Timestamp != 7*time.Second {
		t.Fatalf("unexpected snapshot request: %+v", req)
	}

	// Banner shows saved notice with Reveal and Open Image buttons.
	tester.Advance(theme.Motion.Standard + 20*time.Millisecond)
	tester.Frame()
	wantNotice := i18n.Tf(i18n.LangZhCN, i18n.KeySnapshotSavedNotice, "shot_01.png")
	if !tester.HasText(wantNotice) {
		t.Fatalf("expected snapshot saved notice %q, got texts %v", wantNotice, tester.Texts())
	}
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeySnapshotReveal)); err != nil {
		t.Fatalf("click reveal snapshot failed: %v", err)
	}
	if err := tester.Click(i18n.T(i18n.LangZhCN, i18n.KeySnapshotOpen)); err != nil {
		t.Fatalf("click open snapshot failed: %v", err)
	}
	mu.Lock()
	gotRevealed := append([]string(nil), revealedPaths...)
	gotOpened := append([]string(nil), openedPaths...)
	mu.Unlock()
	if len(gotRevealed) != 1 || gotRevealed[0] != filepath.Join(srcDir, "shot_01.png") {
		t.Fatalf("expected RevealFile called with saved snapshot path, got %v", gotRevealed)
	}
	if len(gotOpened) != 1 || gotOpened[0] != filepath.Join(srcDir, "shot_01.png") {
		t.Fatalf("expected PlayFile called with saved snapshot path, got %v", gotOpened)
	}

	// Switch to Asset Mode, scrub to 12s, and trigger via Shift+S shortcut with .jpg output.
	shell.Preview().EnterAssetMode(idA)
	shell.Preview().ScrubAsset(12*time.Second, time.Now(), true)
	mu.Lock()
	nextReturnPath = filepath.Join(srcDir, "shot_02.jpg")
	mu.Unlock()

	tester.Frame()
	tester.Key(mygoui.Shift, mygoui.KeyS)
	deadline = time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := len(capturedReqs)
		mu.Unlock()
		if n >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for Shift+S snapshot capture")
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	req2 := capturedReqs[1]
	mu.Unlock()
	if req2.Timestamp != 12*time.Second || req2.OutputPath != filepath.Join(srcDir, "shot_02.jpg") {
		t.Fatalf("unexpected Asset Mode snapshot request: %+v", req2)
	}

	// Error case shows localized failure banner without Reveal/Open action buttons.
	mu.Lock()
	captureErr = errors.New("disk full")
	nextReturnPath = filepath.Join(srcDir, "shot_03.png")
	mu.Unlock()
	tester.Key(mygoui.Shift, mygoui.KeyS)
	deadline = time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := len(capturedReqs)
		mu.Unlock()
		if n >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for failed snapshot attempt")
		}
		time.Sleep(10 * time.Millisecond)
	}
	tester.Advance(theme.Motion.Standard + 20*time.Millisecond)
	tester.Frame()
	if !tester.HasText(i18n.Tf(i18n.LangZhCN, i18n.KeySnapshotErrFailed, "disk full")) {
		t.Fatalf("expected snapshot error notice, got texts %v", tester.Texts())
	}
	if _, hasReveal := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeySnapshotReveal)); hasReveal {
		t.Fatal("did not expect Reveal button on failed snapshot notice")
	}
}

func TestPreview_VolumeShortcutAutoShowsAndSmoothlyDismissesPopover(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{"a.mp4": 10 * time.Second}, true)
	shell, pool := setupPreviewTestShell(t, specs, factory)
	shell.Timeline().AppendAsset(assetIDByBaseName(pool, "a.mp4"))

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Move(10, 10)
	tester.Frame()

	volLabel := i18n.T(i18n.LangZhCN, i18n.KeyPreviewVolume)
	if _, ok := tester.Find(volLabel); ok {
		t.Fatal("expected volume popover hidden initially when pointer is away")
	}

	// Pressing KeyDown lowers volume to 95% and automatically opens the volume popover.
	tester.Key(0, mygoui.KeyDown)
	if shell.Preview().EffectiveVolume() != 0.95 {
		t.Fatalf("expected KeyDown to adjust volume to 0.95, got %v", shell.Preview().EffectiveVolume())
	}
	if _, ok := tester.Find(volLabel); !ok {
		t.Fatal("expected KeyDown volume shortcut to reveal vertical volume popover")
	}
	if !tester.HasText("95%") {
		t.Fatalf("expected 95%% text in auto-revealed volume popover, got texts %q", tester.Texts())
	}

	// Halfway through the hold window, pressing KeyUp resets the deadline and updates to 100%.
	tester.Advance(volumeShortcutHoldDuration / 2)
	tester.Frame()
	if _, ok := tester.Find(volLabel); !ok {
		t.Fatal("expected volume popover to remain open mid-hold")
	}
	tester.Key(0, mygoui.KeyUp)
	if shell.Preview().EffectiveVolume() != 1.0 {
		t.Fatalf("expected KeyUp to restore volume to 1.0, got %v", shell.Preview().EffectiveVolume())
	}
	if !tester.HasText("100%") {
		t.Fatalf("expected 100%% text after KeyUp, got texts %q", tester.Texts())
	}

	// Still open before the refreshed deadline expires.
	tester.Advance(volumeShortcutHoldDuration / 2)
	tester.Frame()
	if _, ok := tester.Find(volLabel); !ok {
		t.Fatal("expected refreshed hold deadline to keep volume popover open")
	}

	// Once the hold window elapses, exit animation runs smoothly before unmounting.
	tester.Advance(volumeShortcutHoldDuration/2 + 20*time.Millisecond)
	tester.Frame()
	if !tester.FramePending() {
		t.Fatal("expected smooth exit animation frame pending after shortcut hold expires")
	}
	tester.Advance(theme.Motion.Fast + 40*time.Millisecond)
	tester.Frame()
	if _, ok := tester.Find(volLabel); ok {
		t.Fatal("expected volume popover to unmount after auto-dismiss animation completes")
	}
}
