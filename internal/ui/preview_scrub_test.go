package ui

import (
	"context"
	"errors"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/theme"
)

type fakeScrubCall struct {
	base   string
	target time.Duration
	mode   media.ScrubMode
}

type fakeScrubDecoder struct {
	mu         sync.Mutex
	calls      []fakeScrubCall
	evicts     []string
	closed     bool
	failPaths  map[string]error
	blockFirst chan struct{}
	firstHit   chan struct{}
	firstDone  bool
	yForTarget func(time.Duration) byte
	decodedCh  chan fakeScrubCall
}

func newFakeScrubDecoder() *fakeScrubDecoder {
	return &fakeScrubDecoder{
		failPaths: make(map[string]error),
		decodedCh: make(chan fakeScrubCall, 64),
	}
}

func (d *fakeScrubDecoder) DecodeFrame(req media.ScrubDecodeRequest) (media.ScrubFrame, error) {
	base := filepath.Base(req.Path)
	call := fakeScrubCall{base: base, target: req.Target, mode: req.Mode}

	d.mu.Lock()
	d.calls = append(d.calls, call)
	err := d.failPaths[base]
	blockCh := d.blockFirst
	hitCh := d.firstHit
	shouldBlock := blockCh != nil && !d.firstDone
	if shouldBlock {
		d.firstDone = true
	}
	d.mu.Unlock()

	if shouldBlock {
		if hitCh != nil {
			close(hitCh)
		}
		<-blockCh
	}

	if req.ShouldCancel != nil && req.ShouldCancel() {
		return media.ScrubFrame{}, media.ErrScrubCanceled
	}

	if err != nil {
		return media.ScrubFrame{}, err
	}

	const w, h = 16, 8
	yLen := w * h
	uvLen := w * (h / 2)
	buf := req.Buf
	if cap(buf) < yLen+uvLen {
		buf = make([]byte, yLen+uvLen)
	}
	buf = buf[:yLen+uvLen]
	yVal := byte(128)
	d.mu.Lock()
	yFn := d.yForTarget
	d.mu.Unlock()
	if yFn != nil {
		yVal = yFn(req.Target)
	}
	for i := range yLen {
		buf[i] = yVal
	}
	for i := yLen; i < yLen+uvLen; i++ {
		buf[i] = 128
	}

	select {
	case d.decodedCh <- call:
	default:
	}

	return media.ScrubFrame{
		Path:      req.Path,
		Timestamp: req.Target,
		Width:     w,
		Height:    h,
		Y:         buf[:yLen],
		UV:        buf[yLen : yLen+uvLen],
		YStride:   w,
		UVStride:  w,
		Matrix:    media.ScrubMatrixBT709,
		Exact:     req.Mode == media.ScrubExact,
	}, nil
}

func (d *fakeScrubDecoder) Evict(path string) {
	d.mu.Lock()
	d.evicts = append(d.evicts, filepath.Base(path))
	d.mu.Unlock()
}

func (d *fakeScrubDecoder) Close() {
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
}

func (d *fakeScrubDecoder) waitCall(t *testing.T) fakeScrubCall {
	t.Helper()
	select {
	case c := <-d.decodedCh:
		return c
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async scrub decode")
		return fakeScrubCall{}
	}
}

func (d *fakeScrubDecoder) snapshotCalls() []fakeScrubCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]fakeScrubCall(nil), d.calls...)
}

func (d *fakeScrubDecoder) isClosed() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closed
}

func setupFastScrubTestShell(
	t *testing.T,
	specs map[string]media.ProbeResult,
	factory *fakePlayerFactory,
	dec *fakeScrubDecoder,
) (*ShellState, *media.Pool) {
	t.Helper()
	shell, pool := setupPreviewTestShell(t, specs, factory)
	// Replace PreviewState with one wired to dec while preserving timeline/pool callbacks.
	old := shell.preview
	shell.preview = NewPreviewState(PreviewConfig{
		Pool:            pool,
		Track:           shell.timeline.Track(),
		OpenVideo:       factory.open,
		NewScrubDecoder: func() media.ScrubDecoder { return dec },
		OnInvalidate:    shell.Invalidate,
	})
	old.Close()
	return shell, pool
}

func TestPreview_FastScrubCoalescesCrossClipSettlesAndHandsOffOnPlay(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
		"b.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"a.mp4": 10 * time.Second,
		"b.mp4": 10 * time.Second,
	}, true)
	dec := newFakeScrubDecoder()
	dec.blockFirst = make(chan struct{})
	dec.firstHit = make(chan struct{})

	shell, pool := setupFastScrubTestShell(t, specs, factory, dec)
	idA := assetIDByBaseName(pool, "a.mp4")
	idB := assetIDByBaseName(pool, "b.mp4")
	shell.Timeline().track.Append(
		timeline.ClipInput{AssetID: idA, Name: "a.mp4", SourceDuration: 10 * time.Second},
		timeline.ClipInput{AssetID: idB, Name: "b.mp4", SourceDuration: 10 * time.Second},
	)

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()

	t0 := tester.Now()
	// Start drag at 1s -> blocks in worker on first decode.
	shell.Preview().BeginTrackScrub(1*time.Second, t0)
	select {
	case <-dec.firstHit:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for worker to start first scrub decode")
	}

	// Burst 15 rapid drag moves across Clip A and Clip B while worker is busy.
	for i := 1; i <= 15; i++ {
		target := time.Duration(i) * time.Second
		shell.Preview().UpdateTrackScrub(target, t0.Add(time.Duration(i)*5*time.Millisecond))
	}

	// MediaEngine players must NOT be opened or seeked at all during fast drag!
	if got := len(factory.openedByBase("a.mp4")) + len(factory.openedByBase("b.mp4")); got != 0 {
		t.Fatalf("expected 0 PreviewPlayer opens during fast scrub drag, got %d", got)
	}

	// Unblock first request -> worker must drop all intermediate targets and decode latest (15s -> Clip B 5s).
	close(dec.blockFirst)
	got := dec.waitCall(t)
	if got.base != "b.mp4" || got.target != 5*time.Second || got.mode != media.ScrubFast {
		t.Fatalf("expected coalesced latest fast decode for b.mp4@5s, got %+v", got)
	}

	// Wait for onScrubFrameReady to mark scrub frame active and render via RenderPreview (UpdateYUV).
	deadline := time.Now().Add(2 * time.Second)
	for !shell.Preview().ShowingScrubFrame() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !shell.Preview().ShowingScrubFrame() {
		t.Fatal("expected ShowingScrubFrame() == true after async scrub frame landed")
	}

	// Render with tester clock still before settle deadline (t0 + 80ms < t0 + 75ms + 120ms).
	tester.Advance(80 * time.Millisecond)
	tester.Frame()

	// Verify coalescing actually skipped the intermediate drag positions (<= 2 calls: first + latest).
	if calls := dec.snapshotCalls(); len(calls) > 2 {
		t.Fatalf("expected latest-wins coalescing (<=2 decode calls), got %d: %+v", len(calls), calls)
	}

	// Holding pointer still past settle delay (120ms after last drag move at t0+75ms) upgrades to ScrubExact via Tick.
	needNext, waitDur := shell.Preview().Tick(t0.Add(100 * time.Millisecond))
	if !needNext || waitDur <= 0 {
		t.Fatalf("expected pending settle timer before 120ms, needNext=%v wait=%v", needNext, waitDur)
	}
	shell.Preview().Tick(t0.Add(250 * time.Millisecond))
	settled := dec.waitCall(t)
	if settled.base != "b.mp4" || settled.target != 5*time.Second || settled.mode != media.ScrubExact {
		t.Fatalf("expected settle upgrade to ScrubExact b.mp4@5s, got %+v", settled)
	}

	// Release at 16.5s -> unconditional exact scrub to Clip B 6.5s, still 0 PreviewPlayer opens.
	shell.Preview().EndTrackScrub(16500*time.Millisecond, t0.Add(350*time.Millisecond))
	released := dec.waitCall(t)
	if released.base != "b.mp4" || released.target != 6500*time.Millisecond || released.mode != media.ScrubExact {
		t.Fatalf("expected exact scrub to b.mp4@6.5s on release, got %+v", released)
	}
	if got := len(factory.openedByBase("b.mp4")); got != 0 {
		t.Fatalf("expected PreviewPlayer deferred until Play(), got %d opens", got)
	}

	// Pressing Play syncs PreviewPlayer ONCE to Clip B 6.5s and hands off cleanly from scrub bitmap.
	shell.Preview().Play()
	bPlayers := factory.openedByBase("b.mp4")
	if len(bPlayers) != 1 || bPlayers[0].lastSeek() != 6500*time.Millisecond || !bPlayers[0].Playing() {
		t.Fatalf("expected Play() to open b.mp4 once at 6.5s and start playback, bPlayers=%d", len(bPlayers))
	}
	if shell.Preview().ShowingScrubFrame() {
		t.Fatal("expected ShowingScrubFrame() == false once ready player starts playback")
	}

	shell.Preview().Close()
	if !dec.isClosed() {
		t.Fatal("expected PreviewState.Close() to shut down scrub worker and close decoder")
	}
}

func TestPreview_FastScrubAssetModeTrimAndErrorFallback(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"good.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
		"bad.mp4":  {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"good.mp4": 10 * time.Second,
		"bad.mp4":  10 * time.Second,
	}, true)
	dec := newFakeScrubDecoder()
	dec.failPaths["bad.mp4"] = errors.New("unsupported codec in scrub reader")

	shell, pool := setupFastScrubTestShell(t, specs, factory, dec)
	idGood := assetIDByBaseName(pool, "good.mp4")
	idBad := assetIDByBaseName(pool, "bad.mp4")
	shell.Timeline().AppendAsset(idGood)
	shell.Timeline().AppendAsset(idBad)

	t0 := time.Unix(6000, 0)

	// 1. Asset Mode scrub bar uses async ScrubWorker without seeking PreviewPlayer during drag.
	shell.Preview().EnterAssetMode(idGood)
	// Drain any background decode triggered by initial AppendAsset -> OnTimelineChanged.
	for len(dec.decodedCh) > 0 {
		<-dec.decodedCh
	}
	pGood := factory.openedByBase("good.mp4")[0]
	baseSeeks := pGood.seekCount()
	shell.Preview().ScrubAsset(4*time.Second, t0, false)
	c1 := dec.waitCall(t)
	if c1.base != "good.mp4" || c1.target != 4*time.Second || c1.mode != media.ScrubFast {
		t.Fatalf("expected Asset Mode fast scrub for good.mp4@4s, got %+v", c1)
	}
	shell.Preview().ScrubAsset(6*time.Second, t0.Add(50*time.Millisecond), true)
	c2 := dec.waitCall(t)
	if c2.base != "good.mp4" || c2.target != 6*time.Second || c2.mode != media.ScrubExact {
		t.Fatalf("expected Asset Mode exact scrub for good.mp4@6s on release, got %+v", c2)
	}
	if pGood.seekCount() != baseSeeks {
		t.Fatalf("expected 0 PreviewPlayer seeks during Asset Mode fast scrub, got %d", pGood.seekCount()-baseSeeks)
	}

	// 2. Trim live preview uses async ScrubWorker.
	shell.Preview().EnterTrackMode()
	shell.Preview().BeginTrimPreview(idGood, 2*time.Second, t0.Add(100*time.Millisecond))
	c3 := dec.waitCall(t)
	if c3.base != "good.mp4" || c3.target != 2*time.Second || c3.mode != media.ScrubFast {
		t.Fatalf("expected TrimPreview fast scrub for good.mp4@2s, got %+v", c3)
	}
	shell.Preview().EndTrimPreview(t0.Add(150 * time.Millisecond))
	c4 := dec.waitCall(t)
	if c4.mode != media.ScrubExact {
		t.Fatalf("expected EndTrimPreview to restore track playhead with ScrubExact, got %+v", c4)
	}

	// 3. When ScrubDecoder fails on bad.mp4, PreviewState automatically falls back to PreviewPlayer.
	shell.Preview().BeginTrackScrub(13*time.Second, t0.Add(200*time.Millisecond))
	deadline := time.Now().Add(2 * time.Second)
	for len(factory.openedByBase("bad.mp4")) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	badPlayers := factory.openedByBase("bad.mp4")
	if len(badPlayers) == 0 || badPlayers[0].lastSeek() != 3*time.Second {
		t.Fatalf("expected automatic fallback seek to bad.mp4@3s on scrub decoder error, players=%d", len(badPlayers))
	}

	// 4. Dragging from good.mp4 (showing scrub frame + pending settle timer) onto already-failed bad.mp4
	// must clear ShowingScrubFrame() and cancel the stale good.mp4 settle timer.
	shell.Preview().BeginTrackScrub(2*time.Second, t0.Add(300*time.Millisecond))
	_ = dec.waitCall(t)
	deadline = time.Now().Add(2 * time.Second)
	for !shell.Preview().ShowingScrubFrame() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !shell.Preview().ShowingScrubFrame() {
		t.Fatal("expected ShowingScrubFrame() == true on good.mp4")
	}
	shell.Preview().UpdateTrackScrub(14*time.Second, t0.Add(350*time.Millisecond))
	if shell.Preview().ShowingScrubFrame() {
		t.Fatal("expected ShowingScrubFrame() == false after falling back from good.mp4 to failed bad.mp4")
	}
	if badPlayers[len(badPlayers)-1].lastSeek() != 4*time.Second {
		t.Fatalf("expected fallback seek to bad.mp4@4s, got %v", badPlayers[len(badPlayers)-1].lastSeek())
	}
	// Advancing Tick past 120ms settle window must NOT fire a stale good.mp4 ScrubExact decode.
	shell.Preview().Tick(t0.Add(600 * time.Millisecond))
	select {
	case stale := <-dec.decodedCh:
		t.Fatalf("unexpected stale settle decode after fallback to MediaEngine: %+v", stale)
	case <-time.After(40 * time.Millisecond):
	}
}

type fakeAudioScrubCall struct {
	base   string
	target time.Duration
	volume float64
}

type fakeAudioScrubber struct {
	mu     sync.Mutex
	calls  []fakeAudioScrubCall
	stops  int
	evicts []string
	closed bool
	callCh chan fakeAudioScrubCall
	stopCh chan struct{}
}

func newFakeAudioScrubber() *fakeAudioScrubber {
	return &fakeAudioScrubber{
		callCh: make(chan fakeAudioScrubCall, 64),
		stopCh: make(chan struct{}, 16),
	}
}

func (f *fakeAudioScrubber) ScrubAudio(req media.AudioScrubRequest) error {
	c := fakeAudioScrubCall{base: filepath.Base(req.Path), target: req.Target, volume: req.Volume}
	f.mu.Lock()
	f.calls = append(f.calls, c)
	f.mu.Unlock()
	select {
	case f.callCh <- c:
	default:
	}
	return nil
}

func (f *fakeAudioScrubber) Stop() {
	f.mu.Lock()
	f.stops++
	f.mu.Unlock()
	select {
	case f.stopCh <- struct{}{}:
	default:
	}
}

func (f *fakeAudioScrubber) Evict(path string) {
	f.mu.Lock()
	f.evicts = append(f.evicts, filepath.Base(path))
	f.mu.Unlock()
}

func (f *fakeAudioScrubber) Close() {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
}

func (f *fakeAudioScrubber) waitCall(t *testing.T) fakeAudioScrubCall {
	t.Helper()
	select {
	case c := <-f.callCh:
		return c
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for audio scrub call")
		return fakeAudioScrubCall{}
	}
}

func (f *fakeAudioScrubber) waitStop(t *testing.T) {
	t.Helper()
	select {
	case <-f.stopCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for audio scrub stop")
	}
}

func TestPreview_ScrubAudioAndKeepPlayingDuringTimelineDrag(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
		"b.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"a.mp4": 10 * time.Second,
		"b.mp4": 10 * time.Second,
	}, true)
	dec := newFakeScrubDecoder()
	aud := newFakeAudioScrubber()

	shell, pool := setupPreviewTestShell(t, specs, factory)
	old := shell.preview
	shell.preview = NewPreviewState(PreviewConfig{
		Pool:             pool,
		Track:            shell.timeline.Track(),
		OpenVideo:        factory.open,
		NewScrubDecoder:  func() media.ScrubDecoder { return dec },
		NewAudioScrubber: func() media.AudioScrubber { return aud },
		OnInvalidate:     shell.Invalidate,
	})
	old.Close()

	idA := assetIDByBaseName(pool, "a.mp4")
	idB := assetIDByBaseName(pool, "b.mp4")
	shell.Timeline().track.Append(
		timeline.ClipInput{AssetID: idA, Name: "a.mp4", SourceDuration: 10 * time.Second},
		timeline.ClipInput{AssetID: idB, Name: "b.mp4", SourceDuration: 10 * time.Second},
	)

	t0 := time.Unix(7000, 0)

	// 1. Paused timeline scrub triggers audio grain at dragged position and stops on release.
	shell.Preview().BeginTrackScrub(2*time.Second, t0)
	c1 := aud.waitCall(t)
	if c1.base != "a.mp4" || c1.target != 2*time.Second || c1.volume != 1.0 {
		t.Fatalf("expected audio scrub at a.mp4@2s vol=1, got %+v", c1)
	}
	shell.Preview().UpdateTrackScrub(13*time.Second, t0.Add(60*time.Millisecond))
	c2 := aud.waitCall(t)
	if c2.base != "b.mp4" || c2.target != 3*time.Second {
		t.Fatalf("expected audio scrub across clip boundary at b.mp4@3s, got %+v", c2)
	}
	// Releasing on a new position while paused plays the landed audio grain.
	shell.Preview().EndTrackScrub(14*time.Second, t0.Add(120*time.Millisecond))
	cEnd := aud.waitCall(t)
	if cEnd.base != "b.mp4" || cEnd.target != 4*time.Second {
		t.Fatalf("expected paused click/release to play audio grain at b.mp4@4s, got %+v", cEnd)
	}
	if shell.Preview().Playing() {
		t.Fatal("expected paused scrub release to remain paused")
	}

	// 2. Start playing, then scrub timeline -> Playing() must remain true during drag and resume on release!
	shell.Preview().Play()
	if !shell.Preview().Playing() {
		t.Fatal("expected preview playing before scrub")
	}
	shell.Preview().BeginTrackScrub(14*time.Second, t0.Add(200*time.Millisecond))
	if !shell.Preview().Playing() {
		t.Fatal("expected Playing() to stay true when timeline drag begins during playback")
	}
	_ = aud.waitCall(t)

	// Simulate frame Tick while still holding drag at 15s: playback tick must not overwrite dragged playhead.
	shell.Preview().UpdateTrackScrub(15*time.Second, t0.Add(260*time.Millisecond))
	shell.Preview().Tick(t0.Add(276 * time.Millisecond))
	if got := shell.Timeline().Playhead(); got != 15*time.Second {
		t.Fatalf("expected dragged playhead 15s preserved during tick while scrubbing, got %v", got)
	}
	if !shell.Preview().Playing() {
		t.Fatal("expected Playing() to remain true during scrub move")
	}

	// Releasing drag resumes active video player playback from 15s (Clip B 5s).
	shell.Preview().EndTrackScrub(15*time.Second, t0.Add(320*time.Millisecond))
	aud.waitStop(t)
	if !shell.Preview().Playing() {
		t.Fatal("expected Playing() to remain true after releasing timeline drag")
	}
	bPlayers := factory.openedByBase("b.mp4")
	lastB := bPlayers[len(bPlayers)-1]
	if !lastB.Playing() || lastB.lastSeek() != 5*time.Second {
		t.Fatalf("expected active player resumed at Clip B 5s after release, playing=%v seek=%v", lastB.Playing(), lastB.lastSeek())
	}

	// 3. Muting suppresses scrub audio.
	shell.Preview().Pause()
	shell.Preview().SetMuted(true)
	for len(aud.callCh) > 0 {
		<-aud.callCh
	}
	shell.Preview().BeginTrackScrub(4*time.Second, t0.Add(400*time.Millisecond))
	select {
	case unexpected := <-aud.callCh:
		t.Fatalf("expected no audio scrub when muted, got %+v", unexpected)
	case <-time.After(60 * time.Millisecond):
	}
	shell.Preview().EndTrackScrub(4*time.Second, t0.Add(450*time.Millisecond))
}

func TestPreview_StepJumpAudioScrubAndPlayAfterScrub(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"a.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 15 * time.Second, Health: media.HealthNative},
		"b.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 15 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"a.mp4": 15 * time.Second,
		"b.mp4": 15 * time.Second,
	}, false) // initially not Ready until explicitly readied, mimicking real MF async load
	dec := newFakeScrubDecoder()
	aud := newFakeAudioScrubber()

	shell, pool := setupPreviewTestShell(t, specs, factory)
	old := shell.preview
	shell.preview = NewPreviewState(PreviewConfig{
		Pool:             pool,
		Track:            shell.timeline.Track(),
		OpenVideo:        factory.open,
		NewScrubDecoder:  func() media.ScrubDecoder { return dec },
		NewAudioScrubber: func() media.AudioScrubber { return aud },
		OnInvalidate:     shell.Invalidate,
	})
	old.Close()

	idA := assetIDByBaseName(pool, "a.mp4")
	idB := assetIDByBaseName(pool, "b.mp4")
	shell.Timeline().track.Append(
		timeline.ClipInput{AssetID: idA, Name: "a.mp4", SourceDuration: 15 * time.Second},
		timeline.ClipInput{AssetID: idB, Name: "b.mp4", SourceDuration: 15 * time.Second},
	)

	t0 := time.Unix(8000, 0)

	// 1. Scrub to a spot while paused (fast scrub bitmap shown), then press Play() immediately.
	shell.Preview().BeginTrackScrub(6*time.Second, t0)
	_ = aud.waitCall(t)
	shell.Preview().EndTrackScrub(6*time.Second, t0.Add(60*time.Millisecond))

	// Simulate scrub frame arrived.
	dec.waitCall(t)
	waitForCondition(t, "scrub frame ready", func() bool {
		return shell.Preview().ShowingScrubFrame()
	})

	// Play() right after scrub: Playing() becomes true immediately and active player starts playing.
	shell.Preview().Play()
	if !shell.Preview().Playing() {
		t.Fatal("expected Play() after timeline scrub to enter playing state immediately")
	}
	aPlayers := factory.openedByBase("a.mp4")
	if len(aPlayers) == 0 {
		t.Fatal("expected active player opened on Play()")
	}
	pA := aPlayers[len(aPlayers)-1]
	pA.setReady(true, 15*time.Second)
	pA.setPosition(6*time.Second + 300*time.Millisecond)
	needNext, _ := shell.Preview().Tick(t0.Add(150 * time.Millisecond))
	if !needNext {
		t.Fatal("expected Tick() to continue advancing playback")
	}
	if shell.Preview().ShowingScrubFrame() {
		t.Fatal("expected scrub frame overlay cleared once active player is ready and playing")
	}
	if got := shell.Timeline().Playhead(); got <= 6*time.Second {
		t.Fatalf("expected playhead to advance past 6s, got %v", got)
	}

	// 2. Ctrl/Shift + Arrow fast-forward while playing still emits scrub audio grains.
	for len(aud.callCh) > 0 {
		<-aud.callCh
	}
	shell.Preview().Jump(5 * time.Second)
	jPlay := aud.waitCall(t)
	if jPlay.base != "a.mp4" {
		t.Fatalf("expected Jump while playing to emit audio scrub grain, got %+v", jPlay)
	}

	// 3. Paused StepFrame and Jump emit audio scrub grains in both Track and Asset modes.
	shell.Preview().Pause()
	for len(aud.callCh) > 0 {
		<-aud.callCh
	}
	shell.Preview().StepFrame(1)
	cStep := aud.waitCall(t)
	if cStep.base != "a.mp4" || cStep.target <= 0 {
		t.Fatalf("expected StepFrame in track mode to play audio scrub grain, got %+v", cStep)
	}
	shell.Preview().Jump(10 * time.Second)
	cJump := aud.waitCall(t)
	if cJump.base != "b.mp4" {
		t.Fatalf("expected Jump across clip boundary to play b.mp4 audio scrub grain, got %+v", cJump)
	}

	shell.Preview().EnterAssetMode(idA)
	shell.Preview().StepFrame(1)
	cAssetStep := aud.waitCall(t)
	if cAssetStep.base != "a.mp4" {
		t.Fatalf("expected StepFrame in asset mode to play audio scrub grain, got %+v", cAssetStep)
	}
	shell.Preview().Jump(2 * time.Second)
	cAssetJump := aud.waitCall(t)
	if cAssetJump.base != "a.mp4" || cAssetJump.target < 2*time.Second {
		t.Fatalf("expected Jump in asset mode to play audio scrub grain, got %+v", cAssetJump)
	}
}

func TestPreview_FastForward4xUsesSequentialScrubAndPreservesSmoothPacing(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"ff_a.mp4": {
			Width: 1920, Height: 1080, VideoCodec: "h264",
			AvgFrameRate: 30, RealFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative,
		},
		"ff_b.mp4": {
			Width: 1920, Height: 1080, VideoCodec: "h264",
			AvgFrameRate: 30, RealFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative,
		},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"ff_a.mp4": 10 * time.Second,
		"ff_b.mp4": 10 * time.Second,
	}, true)
	dec := newFakeScrubDecoder()

	shell, pool := setupFastScrubTestShell(t, specs, factory, dec)
	idA := assetIDByBaseName(pool, "ff_a.mp4")
	idB := assetIDByBaseName(pool, "ff_b.mp4")
	shell.Timeline().AppendAsset(idA)
	shell.Timeline().AppendAsset(idB)

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.Frame()

	for len(dec.decodedCh) > 0 {
		<-dec.decodedCh
	}

	// Switch to 4.0x and play -> enters sequential NV12 fast-forward without driving IMFMediaEngine.
	shell.Preview().SetRate(4.0)
	shell.Preview().Play()

	first := dec.waitCall(t)
	if first.base != "ff_a.mp4" || first.mode != media.ScrubExact || first.target != 0 {
		t.Fatalf("expected initial ScrubExact at ff_a.mp4@0, got %+v", first)
	}
	if playersA := factory.openedByBase("ff_a.mp4"); len(playersA) > 0 && playersA[len(playersA)-1].Playing() {
		t.Fatal("expected IMFMediaEngine player paused during 4x fast-forward")
	}

	tester.Frame()
	tester.Advance(40 * time.Millisecond)
	tester.Frame()

	step1 := dec.waitCall(t)
	if step1.base != "ff_a.mp4" || step1.mode != media.ScrubFast || step1.target <= 0 || step1.target > 160*time.Millisecond {
		t.Fatalf("expected ScrubFast in (0, 160ms], got %+v", step1)
	}
	if got := shell.Timeline().Playhead(); got != 160*time.Millisecond {
		t.Fatalf("expected playhead advanced to 160ms, got %v", got)
	}

	// Cross clip boundary into ff_b.mp4 -> triggers ScrubExact sync at clip 2 entry.
	shell.Preview().Pause()
	_ = dec.waitCall(t)
	shell.Timeline().SetPlayhead(9900 * time.Millisecond)
	shell.Preview().Play()
	_ = dec.waitCall(t)

	tester.Frame()
	tester.Advance(40 * time.Millisecond)
	tester.Frame()

	// Drain any intermediate ff_a.mp4 step before crossing into ff_b.mp4.
	var cross fakeScrubCall
	for range 4 {
		c := dec.waitCall(t)
		if c.base == "ff_b.mp4" {
			cross = c
			break
		}
	}
	if cross.base != "ff_b.mp4" || cross.mode != media.ScrubExact || cross.target <= 0 || cross.target > 60*time.Millisecond {
		t.Fatalf("expected clip transition ScrubExact at ff_b.mp4 in (0, 60ms], got %+v", cross)
	}

	// Dropping rate back to 2.0x seamlessly hands playback back to IMFMediaEngine at the current playhead.
	shell.Preview().SetRate(2.0)
	playersB := factory.openedByBase("ff_b.mp4")
	if len(playersB) == 0 {
		t.Fatal("expected native player opened for ff_b.mp4 on return to 2.0x")
	}
	lastB := playersB[len(playersB)-1]
	if !lastB.Playing() || lastB.Rate() != 2.0 {
		t.Fatalf("expected native player playing at 2.0x, got playing=%v rate=%v", lastB.Playing(), lastB.Rate())
	}
	if absDuration(lastB.Position()-60*time.Millisecond) > 10*time.Millisecond {
		t.Fatalf("expected native player resumed near 60ms, got %v", lastB.Position())
	}

	// Verify Asset Mode 4x fast-forward as well.
	shell.Preview().EnterAssetMode(idA)
	for len(dec.decodedCh) > 0 {
		<-dec.decodedCh
	}
	shell.Preview().SetRate(4.0)
	shell.Preview().Play()
	assetStart := dec.waitCall(t)
	if assetStart.base != "ff_a.mp4" || assetStart.mode != media.ScrubExact {
		t.Fatalf("expected Asset Mode initial ScrubExact, got %+v", assetStart)
	}
	tester.Frame()
	tester.Advance(40 * time.Millisecond)
	tester.Frame()
	assetStep := dec.waitCall(t)
	if assetStep.base != "ff_a.mp4" || assetStep.mode != media.ScrubFast || assetStep.target <= 0 || assetStep.target > 160*time.Millisecond {
		t.Fatalf("expected Asset Mode ScrubFast in (0, 160ms], got %+v", assetStep)
	}
	if pos, _ := shell.Preview().CurrentTime(); pos != 160*time.Millisecond {
		t.Fatalf("expected Asset Mode position advanced to 160ms, got %v", pos)
	}

	// Verify scrub decoder error during 4x cleanly falls back to native player.
	dec.mu.Lock()
	dec.failPaths["ff_a.mp4"] = errors.New("decode error")
	dec.mu.Unlock()
	tester.Advance(40 * time.Millisecond)
	tester.Frame()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tester.Frame()
		playersA := factory.openedByBase("ff_a.mp4")
		if len(playersA) > 0 && playersA[len(playersA)-1].Playing() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected fallback to native IMFMediaEngine playback when scrub decoder errors during 4x")
}

func setupStandalonePreview(
	t *testing.T,
	specs map[string]media.ProbeResult,
	factory *fakePlayerFactory,
	dec *fakeScrubDecoder,
) (*PreviewState, *media.Pool, *timeline.Timeline, string) {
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
	})
	t.Cleanup(pool.Close)

	pool.AddPaths(allPaths)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle failed: %v", err)
	}

	tl := timeline.New()
	pv := NewPreviewState(PreviewConfig{
		Pool:            pool,
		Track:           tl,
		OpenVideo:       factory.open,
		NewScrubDecoder: func() media.ScrubDecoder { return dec },
	})
	t.Cleanup(pv.Close)
	return pv, pool, tl, srcDir
}

func TestPreview_StandaloneTrackPlaybackAndScrub(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"solo.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{"solo.mp4": 10 * time.Second}, true)
	dec := newFakeScrubDecoder()

	pv, pool, tl, _ := setupStandalonePreview(t, specs, factory, dec)
	id := assetIDByBaseName(pool, "solo.mp4")
	tl.Append(timeline.ClipInput{AssetID: id, Name: "solo.mp4", SourceDuration: 10 * time.Second})

	t0 := time.Unix(9000, 0)
	pv.BeginTrackScrub(3*time.Second, t0)
	c := dec.waitCall(t)
	if c.base != "solo.mp4" || c.mode != media.ScrubFast || c.target != 3*time.Second {
		t.Fatalf("expected ScrubFast at solo.mp4@3s, got %+v", c)
	}
	pv.EndTrackScrub(4*time.Second, t0.Add(30*time.Millisecond))
	cEnd := dec.waitCall(t)
	if cEnd.base != "solo.mp4" || cEnd.mode != media.ScrubExact || cEnd.target != 4*time.Second {
		t.Fatalf("expected ScrubExact at solo.mp4@4s, got %+v", cEnd)
	}
	waitForCondition(t, "standalone scrub frame ready", pv.ShowingScrubFrame)

	pv.Play()
	if !pv.Playing() {
		t.Fatal("expected standalone PreviewState to enter Playing state")
	}
	players := factory.openedByBase("solo.mp4")
	if len(players) == 0 {
		t.Fatal("expected native player opened for solo.mp4")
	}
	players[len(players)-1].setPosition(6 * time.Second)
	pv.Tick(t0.Add(60 * time.Millisecond))
	if got := tl.Playhead(); got != 6*time.Second {
		t.Fatalf("expected domain timeline playhead updated to 6s, got %v", got)
	}
}

func TestPreview_SourceReplacedDuringFastForwardNoDeadlock(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"orig.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{
		"orig.mp4":     10 * time.Second,
		"replaced.mp4": 10 * time.Second,
	}, true)
	dec := newFakeScrubDecoder()

	pv, pool, tl, srcDir := setupStandalonePreview(t, specs, factory, dec)
	id := assetIDByBaseName(pool, "orig.mp4")
	tl.Append(timeline.ClipInput{AssetID: id, Name: "orig.mp4", SourceDuration: 10 * time.Second})

	replacedPath := filepath.Join(srcDir, "replaced.mp4")
	if err := os.WriteFile(replacedPath, []byte("stub-cfr"), 0o644); err != nil {
		t.Fatal(err)
	}

	t0 := time.Unix(10000, 0)
	pv.SetRate(4.0)
	pv.Play()
	_ = dec.waitCall(t)

	// 1. Track Mode 4x fast-forward replacement must release PreviewState.mu and switch decode path.
	done := make(chan struct{})
	go func() {
		pv.OnSourceReplaced(id, replacedPath)
		_ = pv.Playing()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("OnSourceReplaced deadlocked during Track Mode fast-forward")
	}
	trackCall := dec.waitCall(t)
	if trackCall.base != "replaced.mp4" || trackCall.mode != media.ScrubExact {
		t.Fatalf("expected Track Mode fast-forward switched to replaced.mp4 ScrubExact, got %+v", trackCall)
	}

	// 2. Asset Mode 4x fast-forward replacement must also release PreviewState.mu cleanly.
	pv.EnterAssetMode(id)
	for len(dec.decodedCh) > 0 {
		<-dec.decodedCh
	}
	pv.SetRate(4.0)
	pv.Play()
	_ = dec.waitCall(t)

	assetDone := make(chan struct{})
	go func() {
		pv.OnSourceReplaced(id, replacedPath)
		_, _ = pv.Tick(t0.Add(40 * time.Millisecond))
		close(assetDone)
	}()
	select {
	case <-assetDone:
	case <-time.After(2 * time.Second):
		t.Fatal("OnSourceReplaced deadlocked during Asset Mode fast-forward")
	}
	assetCall := dec.waitCall(t)
	if assetCall.base != "replaced.mp4" {
		t.Fatalf("expected Asset Mode fast-forward switched to replaced.mp4, got %+v", assetCall)
	}
}

type solidVideoDecoder struct {
	col color.RGBA
}

func (d *solidVideoDecoder) Next() (mygoui.VideoFrame, error) {
	img := image.NewRGBA(image.Rect(0, 0, 16, 8))
	for y := range 8 {
		for x := range 16 {
			img.SetRGBA(x, y, d.col)
		}
	}
	return mygoui.VideoFrame{Image: img, Duration: 100 * time.Millisecond}, nil
}

func (d *solidVideoDecoder) Rewind() error { return nil }

func TestPreview_PlayingScrubOverlaysLiveBitmapInStageAndFallsBackOnError(t *testing.T) {
	specs := map[string]media.ProbeResult{
		"live.mp4": {Width: 1920, Height: 1080, VideoCodec: "h264", AvgFrameRate: 30, Duration: 10 * time.Second, Health: media.HealthNative},
	}
	factory := newFakePlayerFactory(map[string]time.Duration{"live.mp4": 10 * time.Second}, true)
	dec := newFakeScrubDecoder()
	dec.yForTarget = func(target time.Duration) byte {
		if target >= 5*time.Second {
			return 225
		}
		return 32
	}

	shell, pool := setupFastScrubTestShell(t, specs, factory, dec)
	id := assetIDByBaseName(pool, "live.mp4")
	if !shell.Timeline().AppendAsset(id) {
		t.Fatal("failed to append live.mp4")
	}

	// Attach a real dark-blue VideoPlayer to every opened fakePreviewPlayer so mygoui.Video
	// actually mounts in renderPreviewStage underneath the scrub overlay while playing.
	vp, err := mygoui.NewVideoPlayer(&solidVideoDecoder{col: color.RGBA{R: 10, G: 20, B: 200, A: 255}})
	if err != nil {
		t.Fatalf("NewVideoPlayer failed: %v", err)
	}
	defer vp.Close()

	oldOpen := shell.preview.deck.opener
	shell.preview.deck.opener = func(path string) (PreviewPlayer, error) {
		pl, openErr := oldOpen(path)
		if openErr != nil {
			return nil, openErr
		}
		if fp, ok := pl.(*fakePreviewPlayer); ok {
			fp.mu.Lock()
			fp.videoPlayer = vp
			fp.mu.Unlock()
		}
		return pl, nil
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderShell(c, shell)
	}, 1280, 760)
	tester.SetLocale("zh-CN")
	tester.SetTitleBar(mygoui.TitleBar{Height: 36, Right: 138})
	tester.Frame()
	tester.Advance(theme.Motion.Smooth + 30*time.Millisecond)
	tester.Frame()

	// Start playback in Track Mode so vp != nil && playing && !fastForward.
	shell.Preview().Play()
	tester.Frame()
	if !shell.Preview().Playing() {
		t.Fatal("expected Track Mode playing")
	}

	// Stage center coordinates sit above the timeline (sidebar 300px, inspector 256px, stage top ~36px).
	stageCenterX := float32(300 + (1280-300-256)/2)
	stageCenterY := float32(250)

	// Locate timeline ruler for dragging while playing.
	fitRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyTimelineFitWindow))
	if !ok {
		t.Fatal("expected Fit button")
	}
	tlVP := shell.Timeline().DisplayViewport()
	canvasLeftX := float32(300)
	rulerY := fitRect.Y + fitRect.H + theme.Spacing.TimelineRulerHeight*0.5

	// 1. Begin dragging timeline playhead while playing -> live dark scrub frame (Y=32) must overlay Video.
	x2s := canvasLeftX + float32(tlVP.TimeToX(2*time.Second))
	x7s := canvasLeftX + float32(tlVP.TimeToX(7*time.Second))
	tester.Press(x2s, rulerY)
	_ = dec.waitCall(t)
	waitForCondition(t, "dark scrub frame ready", shell.Preview().ShowingScrubFrame)
	tester.Frame()

	darkPx := tester.Image().RGBAAt(int(stageCenterX), int(stageCenterY))
	if darkPx.B > darkPx.R+40 {
		t.Fatalf("expected scrub overlay to cover underlying blue Video frame at 2s while playing, got %+v", darkPx)
	}

	// Drag forward to 7s -> live bright scrub frame (Y=225) must immediately update stage pixels!
	tester.Move(x7s, rulerY)
	_ = dec.waitCall(t)
	waitForCondition(t, "bright scrub frame decoded", func() bool {
		calls := dec.snapshotCalls()
		return len(calls) >= 2
	})
	tester.Frame()

	brightPx := tester.Image().RGBAAt(int(stageCenterX), int(stageCenterY))
	if int(brightPx.R)-int(darkPx.R) < 100 || int(brightPx.G)-int(darkPx.G) < 100 {
		t.Fatalf("expected live scrub pixels to brighten significantly from 2s (%+v) to 7s (%+v) while playing", darkPx, brightPx)
	}
	tester.Release(x7s, rulerY)
	tester.Frame()

	// 2. Clicking the stage still toggles pause/play (overlay uses IgnoreInput(true)).
	tester.ClickAt(stageCenterX, stageCenterY)
	tester.Frame()
	if shell.Preview().Playing() {
		t.Fatal("expected clicking preview stage to pause playback")
	}
	tester.ClickAt(stageCenterX, stageCenterY)
	tester.Frame()
	if !shell.Preview().Playing() {
		t.Fatal("expected clicking preview stage again to resume playback")
	}

	// 3. Asset Mode progress bar drag while playing also overlays live scrub frames over Video.
	shell.Preview().EnterAssetMode(id)
	shell.Preview().Play()
	tester.Frame()
	if !shell.Preview().Playing() || shell.Preview().Mode() != PreviewModeAsset {
		t.Fatal("expected playing in Asset Mode")
	}
	scrubRect, ok := tester.Find(i18n.T(i18n.LangZhCN, i18n.KeyPreviewAssetScrub))
	if !ok {
		t.Fatal("expected asset scrub slider")
	}
	sliderY := scrubRect.Y + scrubRect.H*0.5
	sliderLowX := scrubRect.X + scrubRect.W*0.2
	sliderHighX := scrubRect.X + scrubRect.W*0.75

	tester.Press(sliderLowX, sliderY)
	_ = dec.waitCall(t)
	tester.Frame()
	assetLowPx := tester.Image().RGBAAt(int(stageCenterX), int(stageCenterY))

	tester.Move(sliderHighX, sliderY)
	_ = dec.waitCall(t)
	tester.Frame()
	assetHighPx := tester.Image().RGBAAt(int(stageCenterX), int(stageCenterY))
	if int(assetHighPx.R)-int(assetLowPx.R) < 100 {
		t.Fatalf("expected asset scrub bar drag while playing to update live preview pixels: low=%+v high=%+v", assetLowPx, assetHighPx)
	}
	tester.Release(sliderHighX, sliderY)
	tester.Frame()

	// 4. If fast-scrub decoder fails during active drag while playing, fallback clears scrub frame and seeks MediaEngine.
	shell.Preview().EnterTrackMode()
	shell.Preview().Play()
	tester.Frame()
	shell.Preview().BeginTrackScrub(2*time.Second, tester.Now())
	_ = dec.waitCall(t)
	waitForCondition(t, "active playing scrub frame ready before error", shell.Preview().ShowingScrubFrame)

	dec.mu.Lock()
	dec.failPaths["live.mp4"] = errors.New("mf seek failed")
	dec.mu.Unlock()

	shell.Preview().UpdateTrackScrub(3*time.Second, tester.Now().Add(20*time.Millisecond))
	waitForCondition(t, "active playing scrub fallback clears scrub frame", func() bool {
		return !shell.Preview().ShowingScrubFrame()
	})
	livePlayers := factory.openedByBase("live.mp4")
	lastPlayer := livePlayers[len(livePlayers)-1]
	if lastPlayer.lastSeek() != 3*time.Second {
		t.Fatalf("expected MediaEngine fallback seek to 3s on scrub decode error while playing, got %v", lastPlayer.lastSeek())
	}
	shell.Preview().EndTrackScrub(3*time.Second, tester.Now().Add(40*time.Millisecond))
}
