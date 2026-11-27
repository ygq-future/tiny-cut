package ui

import (
	"time"

	"tiny-cut/internal/media"
)

// fastForwardDriver paces high-speed (>3x) synthetic playback via async scrub decoding
// when playback speed exceeds native Media Foundation rate limits.
type fastForwardDriver struct {
	active            bool
	lastTickAt        time.Time
	lastReqAt         time.Time
	decodeInFlight    bool
	needExactSync     bool
	lastPath          string
	lastClipID        string
	lastDispatchedSrc time.Duration
}

func (f *fastForwardDriver) shouldUse(rate float64, canUseScrub bool) bool {
	return rate > previewNativeMaxRate && canUseScrub
}

func (f *fastForwardDriver) clear() {
	*f = fastForwardDriver{}
}

func (f *fastForwardDriver) enter(effPath, clipID string, srcTime time.Duration, now time.Time, scrub *scrubStage) {
	scrub.settlePending = false
	scrub.playerSyncDirty = true
	f.active = true
	f.lastTickAt = now
	f.lastReqAt = now
	f.decodeInFlight = true
	f.needExactSync = false
	f.lastPath = effPath
	f.lastClipID = clipID
	clampedSrc := max(srcTime, 0)
	f.lastDispatchedSrc = clampedSrc
	scrub.requestDirect(effPath, clampedSrc, media.ScrubExact)
}

func (f *fastForwardDriver) onFrameArrived() {
	f.decodeInFlight = false
}

func (f *fastForwardDriver) onDecodeError() bool {
	wasActive := f.active
	f.decodeInFlight = false
	if wasActive {
		f.clear()
	}
	return wasActive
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
	clampedSrc := max(srcTime, 0)
	if f.lastPath != effPath || f.lastClipID != clipID {
		f.lastPath = effPath
		f.lastClipID = clipID
		f.needExactSync = true
	}
	if !f.needExactSync && absDuration(clampedSrc-f.lastDispatchedSrc) <= scrubWorkerDedupTolerance {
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
		mode = media.ScrubExact
		f.needExactSync = false
	}
	f.decodeInFlight = true
	f.lastReqAt = now
	f.lastDispatchedSrc = clampedSrc
	scrub.requestDirect(effPath, clampedSrc, mode)
}
