package ui

import (
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/applog"
	"tiny-cut/internal/timeline"
)

type playerSlot struct {
	path           string
	clipID         string
	assetID        string
	player         PreviewPlayer
	hasPendingSeek bool
	pendingSeek    time.Duration
	seekApplied    bool
}

// playerDeck manages the active and pre-warmed standby Media Foundation player slots
// and coordinates seamless cross-clip transitions under PreviewState.mu.
type playerDeck struct {
	opener        PreviewPlayerOpener
	active        *playerSlot
	standby       *playerSlot
	playErr       string
	lastLoggedErr string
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
	return &playerSlot{
		path:    path,
		clipID:  clipID,
		assetID: assetID,
		player:  p,
	}, true
}

func (d *playerDeck) seekSlot(slot *playerSlot, target time.Duration) {
	if slot == nil {
		return
	}
	target = max(target, 0)
	if slot.player.Ready() || slot.player.Duration() > 0 {
		slot.player.Seek(target)
		slot.hasPendingSeek = false
		slot.pendingSeek = target
		slot.seekApplied = true
		return
	}
	slot.hasPendingSeek = true
	slot.pendingSeek = target
	slot.seekApplied = false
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
	slot.hasPendingSeek = false
	slot.seekApplied = true
	return true
}

func (d *playerDeck) pauseActive() {
	if d.active != nil {
		d.active.player.Pause()
	}
}

func (d *playerDeck) closeActive() {
	if d.active != nil {
		d.active.player.Pause()
		d.active.player.Close()
		d.active = nil
	}
}

func (d *playerDeck) closeStandby() {
	if d.standby != nil {
		d.standby.player.Pause()
		d.standby.player.Close()
		d.standby = nil
	}
}

func (d *playerDeck) closeAll() {
	d.closeStandby()
	d.closeActive()
}

func (d *playerDeck) evictStandbyForAsset(assetID string) {
	if d.standby != nil && d.standby.assetID == assetID {
		d.closeStandby()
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

func (d *playerDeck) playIfReady() (ready bool) {
	if d.active != nil && !d.active.hasPendingSeek {
		d.active.player.Play()
		return d.active.player.Ready()
	}
	return false
}

func (d *playerDeck) syncFile(
	path, clipID, assetID string,
	target time.Duration,
	vol, rate float64,
	allowStandby bool,
) {
	if d.active != nil && d.active.path == path {
		d.active.clipID = clipID
		d.active.assetID = assetID
		d.seekSlot(d.active, target)
		return
	}
	if allowStandby && d.standby != nil && d.standby.path == path {
		d.closeActive()
		d.active = d.standby
		d.standby = nil
		d.active.clipID = clipID
		d.active.assetID = assetID
		d.active.player.SetVolume(vol)
		d.active.player.SetRate(rate)
		d.seekSlot(d.active, target)
		return
	}
	d.closeActive()
	slot, ok := d.openSlot(path, clipID, assetID, vol, rate)
	if !ok {
		return
	}
	d.active = slot
	d.seekSlot(d.active, target)
}

func (d *playerDeck) prewarmStandby(
	nextClip timeline.Clip,
	nextPath, activePath string,
	remaining time.Duration,
	vol, rate float64,
) {
	lead := time.Duration(float64(previewPrewarmLead) * max(rate, 1.0))
	if remaining > lead || nextPath == "" || nextPath == activePath {
		return
	}
	if d.standby != nil && (d.standby.path != nextPath || d.standby.clipID != nextClip.ID) {
		d.closeStandby()
	}
	if d.standby == nil {
		slot, opened := d.openSlot(nextPath, nextClip.ID, nextClip.AssetID, vol, rate)
		if !opened {
			return
		}
		slot.pendingSeek = nextClip.SourceIn
		slot.hasPendingSeek = true
		slot.seekApplied = false
		d.standby = slot
	}
	if !d.standby.seekApplied && (d.standby.player.Ready() || d.standby.player.Duration() > 0) {
		d.standby.player.Seek(nextClip.SourceIn)
		d.standby.pendingSeek = nextClip.SourceIn
		d.standby.hasPendingSeek = false
		d.standby.seekApplied = true
	}
}

func (d *playerDeck) transitionToNextClip(
	nextClip timeline.Clip,
	nextPath string,
	prevSrcPos, nextSourcePos time.Duration,
	prevEnded bool,
	vol, rate float64,
) bool {
	if nextPath == "" {
		d.pauseActive()
		return false
	}

	// Same source file: reuse active player without closing/reopening.
	if d.active != nil && d.active.path == nextPath {
		d.active.clipID = nextClip.ID
		d.active.assetID = nextClip.AssetID
		if !prevEnded && absDuration(prevSrcPos-nextSourcePos) <= previewSameFileContiguousEps {
			if !d.active.player.Playing() {
				d.active.player.Play()
			}
			return true
		}
		d.seekSlot(d.active, nextSourcePos)
		if !d.active.hasPendingSeek {
			d.active.player.Play()
		}
		return true
	}

	// Pre-warmed standby matches next clip: promote instantaneously.
	if d.standby != nil && d.standby.path == nextPath {
		d.closeActive()
		d.active = d.standby
		d.standby = nil
		d.active.clipID = nextClip.ID
		d.active.assetID = nextClip.AssetID
		d.active.player.SetVolume(vol)
		d.active.player.SetRate(rate)
		if d.active.seekApplied && absDuration(d.active.pendingSeek-nextSourcePos) <= previewStandbySeekTolerance {
			d.active.hasPendingSeek = false
			d.active.player.Play()
			return true
		}
		d.seekSlot(d.active, nextSourcePos)
		if !d.active.hasPendingSeek {
			d.active.player.Play()
		}
		return true
	}

	// Fallback: open next clip player fresh.
	d.closeStandby()
	d.closeActive()
	slot, ok := d.openSlot(nextPath, nextClip.ID, nextClip.AssetID, vol, rate)
	if !ok {
		return false
	}
	d.active = slot
	d.seekSlot(d.active, nextSourcePos)
	if !d.active.hasPendingSeek {
		d.active.player.Play()
	}
	return true
}

func (d *playerDeck) recordError(path string, err error) {
	if err == nil {
		return
	}
	msg := err.Error()
	d.playErr = msg
	dedupKey := path + "|" + msg
	if d.lastLoggedErr != dedupKey {
		d.lastLoggedErr = dedupKey
		applog.Error("preview playback failed", "path", path, "err", err)
	}
}

func (d *playerDeck) clearError() {
	d.playErr = ""
}

func (d *playerDeck) errorMessage() string {
	return d.playErr
}

func (d *playerDeck) activeVideoSnapshot() (vp *mygoui.VideoPlayer, ready bool, playErr string) {
	playErr = d.playErr
	if d.active == nil {
		return nil, false, playErr
	}
	ready = d.active.player.Ready()
	if err := d.active.player.Err(); err != nil && playErr == "" {
		playErr = err.Error()
	}
	vp = d.active.player.VideoPlayer()
	return vp, ready, playErr
}
