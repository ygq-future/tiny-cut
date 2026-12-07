package ui

import (
	"image"
	"sync"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/applog"
	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
)

type playerSlot struct {
	path, clipID, assetID       string
	player                      PreviewPlayer
	hasPendingSeek, seekApplied bool
	pendingSeek                 time.Duration
}

// playerDeck manages active and pre-warmed standby Media Foundation player slots under PreviewState.mu.
type playerDeck struct {
	opener                 PreviewPlayerOpener
	active, standby        *playerSlot
	playErr, lastLoggedErr string
}

func (d *playerDeck) openSlot(path, clipID, assetID string, vol, rate float64) (*playerSlot, bool) {
	p, err := d.opener(path)
	if err != nil {
		d.recordError(path, err)
		return nil, false
	}
	p.Pause()
	p.SetVolume(vol)
	p.SetRate(rate)
	return &playerSlot{path: path, clipID: clipID, assetID: assetID, player: p}, true
}

func (d *playerDeck) seekSlot(slot *playerSlot, target time.Duration) {
	if slot == nil {
		return
	}
	target = max(target, 0)
	slot.pendingSeek = target
	if slot.player.Ready() || slot.player.Duration() > 0 {
		slot.player.Seek(target)
		slot.hasPendingSeek, slot.seekApplied = false, true
		return
	}
	slot.hasPendingSeek, slot.seekApplied = true, false
}

func (d *playerDeck) flushPendingSeek(slot *playerSlot, rate float64) bool {
	if slot == nil || !slot.hasPendingSeek {
		return true
	}
	if !slot.player.Ready() && slot.player.Duration() <= 0 {
		return false
	}
	slot.player.Seek(slot.pendingSeek)
	slot.player.SetRate(rate)
	slot.hasPendingSeek, slot.seekApplied = false, true
	return true
}

func closeSlot(slot **playerSlot) {
	if *slot != nil {
		(*slot).player.Pause()
		(*slot).player.Close()
		*slot = nil
	}
}

func (d *playerDeck) pauseActive() {
	if d.active != nil {
		d.active.player.Pause()
	}
}
func (d *playerDeck) closeActive()  { closeSlot(&d.active) }
func (d *playerDeck) closeStandby() { closeSlot(&d.standby) }
func (d *playerDeck) closeAll()     { closeSlot(&d.standby); closeSlot(&d.active) }
func (d *playerDeck) evictStandbyForAsset(assetID string) {
	if d.standby != nil && d.standby.assetID == assetID {
		closeSlot(&d.standby)
	}
}
func (d *playerDeck) applyVolume(vol float64) {
	if d.active != nil {
		d.active.player.SetVolume(vol)
	}
	if d.standby != nil {
		d.standby.player.SetVolume(vol)
	}
}
func (d *playerDeck) applyRate(rate float64) {
	if d.active != nil {
		d.active.player.SetRate(rate)
	}
	if d.standby != nil {
		d.standby.player.SetRate(rate)
	}
}
func (d *playerDeck) playIfReady() bool {
	if d.active != nil && !d.active.hasPendingSeek {
		d.active.player.Play()
		return d.active.player.Ready()
	}
	return false
}
func (d *playerDeck) promoteStandby(clipID, assetID string, vol, rate float64) {
	closeSlot(&d.active)
	d.active, d.standby = d.standby, nil
	d.active.clipID, d.active.assetID = clipID, assetID
	d.active.player.SetVolume(vol)
	d.active.player.SetRate(rate)
}

func (d *playerDeck) syncFile(path, clipID, assetID string, target time.Duration, vol, rate float64, allowStandby bool) {
	if d.active != nil && d.active.path == path {
		d.active.clipID, d.active.assetID = clipID, assetID
		d.seekSlot(d.active, target)
		return
	}
	if allowStandby && d.standby != nil && d.standby.path == path {
		d.promoteStandby(clipID, assetID, vol, rate)
		d.seekSlot(d.active, target)
		return
	}
	closeSlot(&d.active)
	if slot, ok := d.openSlot(path, clipID, assetID, vol, rate); ok {
		d.active = slot
		d.seekSlot(d.active, target)
	}
}

func (d *playerDeck) prewarmStandby(nextClip timeline.Clip, nextPath, activePath string, remaining time.Duration, vol, rate float64) {
	if remaining > time.Duration(float64(previewPrewarmLead)*max(rate, 1.0)) || nextPath == "" || nextPath == activePath {
		return
	}
	if d.standby != nil && (d.standby.path != nextPath || d.standby.clipID != nextClip.ID) {
		closeSlot(&d.standby)
	}
	if d.standby == nil {
		slot, ok := d.openSlot(nextPath, nextClip.ID, nextClip.AssetID, vol, rate)
		if !ok {
			return
		}
		slot.pendingSeek, slot.hasPendingSeek = nextClip.SourceIn, true
		d.standby = slot
	}
	if !d.standby.seekApplied && (d.standby.player.Ready() || d.standby.player.Duration() > 0) {
		d.seekSlot(d.standby, nextClip.SourceIn)
	}
}

func (d *playerDeck) transitionToNextClip(nextClip timeline.Clip, nextPath string, prevSrcPos, nextSourcePos time.Duration, prevEnded bool, vol, rate float64) bool {
	if nextPath == "" {
		d.pauseActive()
		return false
	}
	if d.active != nil && d.active.path == nextPath {
		d.active.clipID, d.active.assetID = nextClip.ID, nextClip.AssetID
		if !prevEnded && absDuration(prevSrcPos-nextSourcePos) <= previewSameFileContiguousEps {
			if !d.active.player.Playing() {
				d.active.player.Play()
			}
			return true
		}
		d.seekSlot(d.active, nextSourcePos)
		d.playIfReady()
		return true
	}
	if d.standby != nil && d.standby.path == nextPath {
		d.promoteStandby(nextClip.ID, nextClip.AssetID, vol, rate)
		if d.active.seekApplied && absDuration(d.active.pendingSeek-nextSourcePos) <= previewStandbySeekTolerance {
			d.active.hasPendingSeek = false
			d.active.player.Play()
			return true
		}
		d.seekSlot(d.active, nextSourcePos)
		d.playIfReady()
		return true
	}
	d.closeAll()
	slot, ok := d.openSlot(nextPath, nextClip.ID, nextClip.AssetID, vol, rate)
	if !ok {
		return false
	}
	d.active = slot
	d.seekSlot(d.active, nextSourcePos)
	d.playIfReady()
	return true
}

func (d *playerDeck) recordError(path string, err error) {
	if err == nil {
		return
	}
	msg := err.Error()
	d.playErr = msg
	if key := path + "|" + msg; d.lastLoggedErr != key {
		d.lastLoggedErr = key
		applog.Error("preview playback failed", "path", path, "err", err)
	}
}
func (d *playerDeck) clearError()          { d.playErr = "" }
func (d *playerDeck) errorMessage() string { return d.playErr }

func (d *playerDeck) activeVideoSnapshot() (vp *mygoui.VideoPlayer, ready bool, playErr string) {
	playErr = d.playErr
	if d.active == nil {
		return nil, false, playErr
	}
	if err := d.active.player.Err(); err != nil && playErr == "" {
		playErr = err.Error()
	}
	return d.active.player.VideoPlayer(), d.active.player.Ready(), playErr
}

// fastForwardDriver paces high-speed (>3x) synthetic playback via async scrub decoding.
type fastForwardDriver struct {
	active, decodeInFlight, needExactSync bool
	lastTickAt, lastReqAt                 time.Time
	lastPath, lastClipID                  string
	lastDispatchedSrc                     time.Duration
}

func (f *fastForwardDriver) shouldUse(rate float64, canUseScrub bool) bool {
	return rate > previewNativeMaxRate && canUseScrub
}
func (f *fastForwardDriver) clear()          { *f = fastForwardDriver{} }
func (f *fastForwardDriver) onFrameArrived() { f.decodeInFlight = false }
func (f *fastForwardDriver) onDecodeError() bool {
	was := f.active
	f.decodeInFlight = false
	if was {
		f.clear()
	}
	return was
}

func (f *fastForwardDriver) enter(effPath, clipID string, srcTime time.Duration, now time.Time, scrub *scrubStage) {
	scrub.settlePending, scrub.playerSyncDirty = false, true
	clamped := max(srcTime, 0)
	*f = fastForwardDriver{active: true, decodeInFlight: true, lastTickAt: now, lastReqAt: now, lastPath: effPath, lastClipID: clipID, lastDispatchedSrc: clamped}
	scrub.requestDirect(effPath, clamped, media.ScrubExact)
}

func (f *fastForwardDriver) stepDelta(now time.Time, rate float64) time.Duration {
	var dt time.Duration
	if !f.lastTickAt.IsZero() && now.After(f.lastTickAt) {
		dt = min(now.Sub(f.lastTickAt), previewFastForwardMaxTickDt)
	}
	f.lastTickAt = now
	if dt <= 0 {
		return 0
	}
	return time.Duration(float64(dt) * rate)
}

func (f *fastForwardDriver) dispatch(effPath, clipID string, srcTime time.Duration, now time.Time, scrub *scrubStage) {
	clamped := max(srcTime, 0)
	if f.lastPath != effPath || f.lastClipID != clipID {
		f.lastPath, f.lastClipID, f.needExactSync = effPath, clipID, true
	}
	if !f.needExactSync && absDuration(clamped-f.lastDispatchedSrc) <= scrubWorkerDedupTolerance {
		return
	}
	if f.decodeInFlight {
		if f.lastReqAt.IsZero() || now.Sub(f.lastReqAt) < previewFastForwardStallTimeout {
			return
		}
	} else if !f.lastReqAt.IsZero() && now.Sub(f.lastReqAt) < previewFastForwardFrameInterval && !f.needExactSync {
		return
	}
	mode := media.ScrubFast
	if f.needExactSync {
		mode, f.needExactSync = media.ScrubExact, false
	}
	f.decodeInFlight, f.lastReqAt, f.lastDispatchedSrc = true, now, clamped
	scrub.requestDirect(effPath, clamped, mode)
}

// scrubStage coordinates async video/audio scrub workers, settle refinement, and NV12 GPU bitmap recycling.
type scrubStage struct {
	videoWorker                                  *scrubWorker
	audioWorker                                  *audioScrubWorker
	failedPaths                                  map[string]bool
	settlePending, playerSyncDirty, showingFrame bool
	hasPendingFrame                              bool
	settleAt                                     time.Time
	settlePath                                   string
	settleTarget                                 time.Duration
	pendingFrame                                 media.ScrubFrame
	bitmap                                       *mygoui.Bitmap
	bitmapReady                                  bool
	curBuf, prevBuf                              []byte
}

func newScrubStage(sf func() media.ScrubDecoder, af func() media.AudioScrubber, onFrame func(media.ScrubFrame, uint64), onErr func(string, uint64, error)) *scrubStage {
	st := &scrubStage{failedPaths: make(map[string]bool)}
	if sf != nil {
		st.videoWorker = newScrubWorker(sf, onFrame, onErr)
	}
	if af != nil {
		st.audioWorker = newAudioScrubWorker(af)
	}
	return st
}

func (st *scrubStage) canUseVideo(effPath string) bool {
	if st == nil || st.videoWorker == nil || effPath == "" {
		return false
	}
	return len(st.failedPaths) == 0 || !st.failedPaths[media.NormalizePathKey(effPath)]
}

func (st *scrubStage) requestFast(effPath string, srcTime time.Duration, now time.Time) bool {
	if !st.canUseVideo(effPath) {
		return false
	}
	srcTime = max(srcTime, 0)
	st.playerSyncDirty = true
	st.videoWorker.Request(effPath, srcTime, media.ScrubFast)
	st.settlePending, st.settleAt, st.settlePath, st.settleTarget = true, now.Add(previewScrubSettleDelay), effPath, srcTime
	return true
}

func (st *scrubStage) requestExact(effPath string, srcTime time.Duration) bool {
	if !st.canUseVideo(effPath) {
		return false
	}
	st.settlePending, st.playerSyncDirty = false, true
	st.videoWorker.Request(effPath, max(srcTime, 0), media.ScrubExact)
	return true
}

func (st *scrubStage) requestDirect(effPath string, srcTime time.Duration, mode media.ScrubMode) {
	if st != nil && st.videoWorker != nil {
		st.videoWorker.Request(effPath, max(srcTime, 0), mode)
	}
}

func (st *scrubStage) tickSettle(now time.Time, allowDispatch bool) (bool, time.Duration) {
	if st == nil || !st.settlePending {
		return false, 0
	}
	if !now.Before(st.settleAt) {
		st.settlePending = false
		if st.videoWorker != nil && st.settlePath != "" && allowDispatch {
			st.videoWorker.Request(st.settlePath, st.settleTarget, media.ScrubExact)
		}
		return false, 0
	}
	if allowDispatch {
		return true, st.settleAt.Sub(now)
	}
	return false, 0
}

func (st *scrubStage) cancelVideo() {
	if st == nil {
		return
	}
	st.settlePending = false
	if st.videoWorker != nil {
		st.videoWorker.Cancel()
	}
	if st.hasPendingFrame {
		st.recycleFrame(st.pendingFrame)
		st.pendingFrame, st.hasPendingFrame = media.ScrubFrame{}, false
	}
}

func (st *scrubStage) clearDisplay() {
	if st != nil {
		st.cancelVideo()
		st.showingFrame = false
	}
}

func (st *scrubStage) prepareEngineFallback() {
	if st != nil {
		st.clearDisplay()
		st.playerSyncDirty = false
	}
}

func (st *scrubStage) requestAudio(effPath string, srcTime time.Duration, vol float64) {
	if st == nil || st.audioWorker == nil {
		return
	}
	if vol <= 0 || effPath == "" {
		st.audioWorker.Stop()
		return
	}
	st.audioWorker.Request(effPath, max(srcTime, 0), vol)
}

func (st *scrubStage) stopAudio() {
	if st != nil && st.audioWorker != nil {
		st.audioWorker.Stop()
	}
}

func (st *scrubStage) evictPaths(paths ...string) {
	if st == nil {
		return
	}
	for _, p := range paths {
		if p == "" {
			continue
		}
		if st.videoWorker != nil {
			st.videoWorker.Evict(p)
		}
		if st.audioWorker != nil {
			st.audioWorker.Evict(p)
		}
	}
}

func (st *scrubStage) clearFailure(effPath string) {
	if st != nil && effPath != "" {
		delete(st.failedPaths, media.NormalizePathKey(effPath))
	}
}

func (st *scrubStage) markFailed(path string) {
	if st != nil {
		st.failedPaths[media.NormalizePathKey(path)] = true
		st.settlePending, st.showingFrame, st.playerSyncDirty = false, false, false
	}
}

func (st *scrubStage) resetAll() {
	if st != nil {
		st.clearDisplay()
		st.stopAudio()
		clear(st.failedPaths)
		st.playerSyncDirty = false
	}
}

func (st *scrubStage) matchesGeneration(gen uint64) bool {
	return st != nil && st.videoWorker != nil && gen == st.videoWorker.Generation()
}

func (st *scrubStage) acceptFrame(frame media.ScrubFrame) {
	if st.hasPendingFrame {
		st.recycleFrame(st.pendingFrame)
	}
	st.pendingFrame, st.hasPendingFrame, st.showingFrame = frame, true, true
}

func (st *scrubStage) recycleFrame(frame media.ScrubFrame) {
	if st != nil && st.videoWorker != nil {
		st.videoWorker.Recycle(frame.Backing())
	}
}

func (st *scrubStage) detachForClose() (*scrubWorker, *audioScrubWorker) {
	if st == nil {
		return nil, nil
	}
	st.settlePending, st.showingFrame, st.hasPendingFrame, st.pendingFrame = false, false, false, media.ScrubFrame{}
	return st.videoWorker, st.audioWorker
}

func (st *scrubStage) consumeBitmap(mu *sync.Mutex) *mygoui.Bitmap {
	if st == nil {
		return nil
	}
	mu.Lock()
	showing, hasPending, pending, worker := st.showingFrame, st.hasPendingFrame, st.pendingFrame, st.videoWorker
	if hasPending {
		st.hasPendingFrame, st.pendingFrame = false, media.ScrubFrame{}
	}
	mu.Unlock()
	if hasPending {
		if showing && pending.Width > 0 && pending.Height > 0 && len(pending.Y) > 0 && len(pending.UV) > 0 {
			if st.bitmap == nil {
				st.bitmap = mygoui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 2, 2)))
			}
			st.bitmap.UpdateYUV(&mygoui.YUVImage{
				Format: mygoui.NV12, Width: pending.Width, Height: pending.Height,
				Planes: [3][]byte{pending.Y, pending.UV}, Strides: [3]int{pending.YStride, pending.UVStride},
				Matrix: scrubColorMatrixToMyGo(pending.Matrix), FullRange: pending.FullRange,
			})
			st.bitmapReady = true
			retired := st.prevBuf
			st.prevBuf, st.curBuf = st.curBuf, pending.Backing()
			if len(retired) > 0 && worker != nil {
				worker.Recycle(retired)
			}
		} else if worker != nil {
			worker.Recycle(pending.Backing())
		}
	}
	if !showing || !st.bitmapReady {
		return nil
	}
	return st.bitmap
}
