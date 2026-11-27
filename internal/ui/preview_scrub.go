package ui

import (
	"image"
	"sync"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/media"
)

// scrubStage coordinates asynchronous video/audio scrub workers, settle refinement,
// failure fallback tracking, and main-thread NV12 GPU bitmap double-buffering.
type scrubStage struct {
	videoWorker *scrubWorker
	audioWorker *audioScrubWorker

	failedPaths     map[string]bool
	settlePending   bool
	settleAt        time.Time
	settlePath      string
	settleTarget    time.Duration
	playerSyncDirty bool
	showingFrame    bool
	hasPendingFrame bool
	pendingFrame    media.ScrubFrame

	// Main-thread-only YUV bitmap state (accessed exclusively in consumeBitmap during RenderPreview).
	bitmap      *mygoui.Bitmap
	bitmapReady bool
	curBuf      []byte
	prevBuf     []byte
}

func newScrubStage(
	scrubFactory func() media.ScrubDecoder,
	audioFactory func() media.AudioScrubber,
	onFrame func(frame media.ScrubFrame, gen uint64),
	onError func(path string, gen uint64, err error),
) *scrubStage {
	st := &scrubStage{
		failedPaths: make(map[string]bool),
	}
	if scrubFactory != nil {
		st.videoWorker = newScrubWorker(scrubFactory, onFrame, onError)
	}
	if audioFactory != nil {
		st.audioWorker = newAudioScrubWorker(audioFactory)
	}
	return st
}

func (st *scrubStage) canUseVideo(effPath string) bool {
	if st == nil || st.videoWorker == nil || effPath == "" {
		return false
	}
	return !st.failedPaths[media.NormalizePathKey(effPath)]
}

func (st *scrubStage) requestFast(effPath string, srcTime time.Duration, now time.Time) bool {
	if !st.canUseVideo(effPath) {
		return false
	}
	srcTime = max(srcTime, 0)
	st.playerSyncDirty = true
	st.videoWorker.Request(effPath, srcTime, media.ScrubFast)
	st.settlePending = true
	st.settleAt = now.Add(previewScrubSettleDelay)
	st.settlePath = effPath
	st.settleTarget = srcTime
	return true
}

func (st *scrubStage) requestExact(effPath string, srcTime time.Duration) bool {
	if !st.canUseVideo(effPath) {
		return false
	}
	st.settlePending = false
	st.playerSyncDirty = true
	st.videoWorker.Request(effPath, max(srcTime, 0), media.ScrubExact)
	return true
}

func (st *scrubStage) requestDirect(effPath string, srcTime time.Duration, mode media.ScrubMode) {
	if st == nil || st.videoWorker == nil {
		return
	}
	st.videoWorker.Request(effPath, max(srcTime, 0), mode)
}

func (st *scrubStage) tickSettle(now time.Time, allowDispatch bool) (needWait bool, wait time.Duration) {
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
		if st.videoWorker != nil {
			st.videoWorker.Recycle(st.pendingFrame.Backing())
		}
		st.pendingFrame = media.ScrubFrame{}
		st.hasPendingFrame = false
	}
}

func (st *scrubStage) clearDisplay() {
	if st == nil {
		return
	}
	st.cancelVideo()
	st.showingFrame = false
}

func (st *scrubStage) prepareEngineFallback() {
	if st == nil {
		return
	}
	st.clearDisplay()
	st.playerSyncDirty = false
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
	if st == nil {
		return
	}
	st.failedPaths[media.NormalizePathKey(path)] = true
	st.settlePending = false
	st.showingFrame = false
	st.playerSyncDirty = false
}

func (st *scrubStage) resetAll() {
	if st == nil {
		return
	}
	st.clearDisplay()
	st.stopAudio()
	clear(st.failedPaths)
	st.playerSyncDirty = false
}

func (st *scrubStage) matchesGeneration(gen uint64) bool {
	return st != nil && st.videoWorker != nil && gen == st.videoWorker.Generation()
}

func (st *scrubStage) acceptFrame(frame media.ScrubFrame) {
	if st.hasPendingFrame && st.videoWorker != nil {
		st.videoWorker.Recycle(st.pendingFrame.Backing())
	}
	st.pendingFrame = frame
	st.hasPendingFrame = true
	st.showingFrame = true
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
	st.settlePending = false
	st.showingFrame = false
	st.hasPendingFrame = false
	st.pendingFrame = media.ScrubFrame{}
	return st.videoWorker, st.audioWorker
}

// consumeBitmap updates the reusable GPU YUV bitmap on the UI main thread and returns it
// whenever a fast-scrub frame should be displayed instead of the Media Engine video surface.
func (st *scrubStage) consumeBitmap(mu *sync.Mutex) *mygoui.Bitmap {
	if st == nil {
		return nil
	}
	mu.Lock()
	showing := st.showingFrame
	hasPending := st.hasPendingFrame
	pending := st.pendingFrame
	if hasPending {
		st.hasPendingFrame = false
		st.pendingFrame = media.ScrubFrame{}
	}
	worker := st.videoWorker
	mu.Unlock()

	if hasPending {
		if showing && pending.Width > 0 && pending.Height > 0 && len(pending.Y) > 0 && len(pending.UV) > 0 {
			if st.bitmap == nil {
				st.bitmap = mygoui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 2, 2)))
			}
			st.bitmap.UpdateYUV(&mygoui.YUVImage{
				Format:    mygoui.NV12,
				Width:     pending.Width,
				Height:    pending.Height,
				Planes:    [3][]byte{pending.Y, pending.UV},
				Strides:   [3]int{pending.YStride, pending.UVStride},
				Matrix:    scrubColorMatrixToMyGo(pending.Matrix),
				FullRange: pending.FullRange,
			})
			st.bitmapReady = true
			retired := st.prevBuf
			st.prevBuf = st.curBuf
			st.curBuf = pending.Backing()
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
