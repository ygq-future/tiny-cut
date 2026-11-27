package ui

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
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
	for i := range yLen {
		buf[i] = 128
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
		Timeline:        shell.timeline,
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
