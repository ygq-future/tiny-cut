package ui

import (
	"fmt"
	"image"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/video"

	"tiny-cut/internal/applog"
	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
)

const (
	previewScrubThrottle            = 40 * time.Millisecond
	previewScrubSettleDelay         = 120 * time.Millisecond
	previewFineJumpStep             = 1 * time.Second
	previewJumpStep                 = 5 * time.Second
	previewPrewarmLead              = 2 * time.Second
	previewSameFileContiguousEps    = 40 * time.Millisecond
	previewMaxBoundaryOvershoot     = 50 * time.Millisecond
	previewStandbySeekTolerance     = 20 * time.Millisecond
	previewMonotonicJitterGuard     = 100 * time.Millisecond
	previewTickInterval             = 16 * time.Millisecond
	previewVolumeStep               = 0.05
	previewMinRate                  = 0.5
	previewMaxRate                  = 4.0
	previewNativeMaxRate            = 3.0
	previewFastForwardFrameInterval = 33 * time.Millisecond
	previewFastForwardMaxTickDt     = 100 * time.Millisecond
	previewFastForwardStallTimeout  = 300 * time.Millisecond
)

// PlaybackRatePresets defines the standard monochrome speed selector presets.
var PlaybackRatePresets = []float64{0.5, 0.75, 1.0, 1.25, 1.5, 2.0, 3.0, 4.0}

// FormatPlaybackRate formats a playback speed multiplier concisely (e.g. "1.0x", "0.75x", "1.5x").
func FormatPlaybackRate(r float64) string {
	r = normalizePlaybackRate(r)
	hundredths := math.Round(r * 100)
	if int(hundredths)%10 != 0 {
		return fmt.Sprintf("%.2fx", hundredths/100)
	}
	return fmt.Sprintf("%.1fx", hundredths/100)
}

func normalizePlaybackRate(r float64) float64 {
	if r <= 0 || math.IsNaN(r) || math.IsInf(r, 0) {
		return 1.0
	}
	return min(max(r, previewMinRate), previewMaxRate)
}

// PreviewMode selects whether the center preview targets the stitched timeline
// or a standalone asset from the left media pool.
type PreviewMode uint8

const (
	PreviewModeTrack PreviewMode = iota
	PreviewModeAsset
)

// PreviewPlayer abstracts video playback so Media Foundation can be used in production
// while deterministic fake players drive headless unit tests.
type PreviewPlayer interface {
	Play()
	Pause()
	Playing() bool
	Ended() bool
	Ready() bool
	Buffering() bool
	Err() error
	Duration() time.Duration
	Position() time.Duration
	Seek(d time.Duration)
	SetVolume(v float64)
	Volume() float64
	SetRate(r float64)
	Rate() float64
	Size() (w, h int)
	Close()
	VideoPlayer() *mygoui.VideoPlayer
}

// PreviewPlayerOpener opens a video path as a paused PreviewPlayer.
type PreviewPlayerOpener func(path string) (PreviewPlayer, error)

type mfPreviewPlayer struct {
	vp *mygoui.VideoPlayer
}

// OpenMediaFoundationPlayer opens path using MyGo's Windows Media Foundation backend
// in a paused initial state so playback never starts before an initial seek lands.
func OpenMediaFoundationPlayer(path string) (PreviewPlayer, error) {
	vp, err := video.Open(path)
	if err != nil {
		return nil, err
	}
	vp.Pause()
	return &mfPreviewPlayer{vp: vp}, nil
}

func (p *mfPreviewPlayer) Play()                            { p.vp.Play() }
func (p *mfPreviewPlayer) Pause()                           { p.vp.Pause() }
func (p *mfPreviewPlayer) Playing() bool                    { return p.vp.Playing() }
func (p *mfPreviewPlayer) Ended() bool                      { return p.vp.Ended() }
func (p *mfPreviewPlayer) Ready() bool                      { return p.vp.Ready() }
func (p *mfPreviewPlayer) Buffering() bool                  { return p.vp.Buffering() }
func (p *mfPreviewPlayer) Err() error                       { return p.vp.Err() }
func (p *mfPreviewPlayer) Duration() time.Duration          { return p.vp.Duration() }
func (p *mfPreviewPlayer) Position() time.Duration          { return p.vp.Position() }
func (p *mfPreviewPlayer) Seek(d time.Duration)             { p.vp.Seek(d) }
func (p *mfPreviewPlayer) SetVolume(v float64)              { p.vp.SetVolume(v) }
func (p *mfPreviewPlayer) Volume() float64                  { return p.vp.Volume() }
func (p *mfPreviewPlayer) SetRate(r float64)                { p.vp.SetRate(r) }
func (p *mfPreviewPlayer) Rate() float64                    { return p.vp.Rate() }
func (p *mfPreviewPlayer) Size() (w, h int)                 { return p.vp.Size() }
func (p *mfPreviewPlayer) Close()                           { p.vp.Close() }
func (p *mfPreviewPlayer) VideoPlayer() *mygoui.VideoPlayer { return p.vp }

// SnapshotSource identifies the active video file and source timestamp for frame snapshot capture.
type SnapshotSource struct {
	VideoPath  string
	SourcePath string
	Name       string
	Timestamp  time.Duration
	Duration   time.Duration
}

// PreviewConfig configures a PreviewState controller.
type PreviewConfig struct {
	Pool                   *media.Pool
	Timeline               *TimelineState
	OpenVideo              PreviewPlayerOpener
	NewScrubDecoder        func() media.ScrubDecoder
	NewAudioScrubber       func() media.AudioScrubber
	OnInvalidate           func()
	OnTrackPlaybackTick    func(playhead time.Duration, now time.Time)
	OnResumeAutoFollow     func()
	OnPlayheadSettled      func(playhead time.Duration)
	OnPlaybackStateChanged func()
	OnRelocateAsset        func(assetID string)
	OnRemoveMissingClip    func(clipID string)
	OnRemoveMissingAsset   func(assetID string)
	OnSnapshot             func()
	IsSnapshotBusy         func() bool
}

type playerSlot struct {
	path           string
	clipID         string
	assetID        string
	player         PreviewPlayer
	hasPendingSeek bool
	pendingSeek    time.Duration
	seekApplied    bool
}

// PreviewState coordinates low-latency dual-mode video preview, seamless cross-clip
// playback with standby pre-warming, scrub throttling, and stepping/jump controls.
type PreviewState struct {
	pool                   *media.Pool
	timeline               *TimelineState
	opener                 PreviewPlayerOpener
	onInvalidate           func()
	onTrackPlaybackTick    func(playhead time.Duration, now time.Time)
	onResumeAutoFollow     func()
	onPlayheadSettled      func(playhead time.Duration)
	onRelocateAsset        func(assetID string)
	onPlaybackStateChanged func()
	onRemoveMissingClip    func(clipID string)
	onRemoveMissingAsset   func(assetID string)
	onSnapshot             func()
	isSnapshotBusy         func() bool
	mu                     sync.Mutex
	mode                   PreviewMode
	assetID                string
	assetPos               time.Duration

	playing bool
	volume  float64
	muted   bool
	rate    float64

	active        *playerSlot
	standby       *playerSlot
	playErr       string
	lastLoggedErr string

	scrubbing          bool
	lastScrubSeekAt    time.Time
	scrubDeferred      bool
	scrubTarget        time.Duration
	assetScrubbing     bool
	lastAssetScrubAt   time.Time
	assetScrubDeferred bool
	assetScrubTarget   time.Duration

	trimPreviewActive bool
	trimAssetID       string
	trimSourceTime    time.Duration
	lastTrimSeekAt    time.Time
	trimDeferred      bool

	scrubWorker          *scrubWorker
	audioWorker          *audioScrubWorker
	scrubFailedPaths     map[string]bool
	scrubSettlePending   bool
	scrubSettleAt        time.Time
	scrubSettlePath      string
	scrubSettleTarget    time.Duration
	playerSyncDirty      bool
	showingScrubFrame    bool
	hasPendingScrubFrame bool
	pendingScrubFrame    media.ScrubFrame

	fastForwardActive   bool
	ffLastTickAt        time.Time
	ffLastReqAt         time.Time
	ffDecodeInFlight    bool
	ffNeedExactSync     bool
	ffLastPath          string
	ffLastClipID        string
	ffLastDispatchedSrc time.Duration

	// Main-thread-only YUV bitmap state (accessed exclusively in consumeScrubBitmap during RenderPreview).
	scrubBitmap      *mygoui.Bitmap
	scrubBitmapReady bool
	scrubCurBuf      []byte
	scrubPrevBuf     []byte

	closed              bool
	pendingAutoPlay     bool
	suppressStateNotify bool
}

// NewPreviewState creates a PreviewState wired to cfg.Pool and cfg.Timeline.
func NewPreviewState(cfg PreviewConfig) *PreviewState {
	opener := cfg.OpenVideo
	scrubFactory := cfg.NewScrubDecoder
	audioFactory := cfg.NewAudioScrubber
	if opener == nil {
		opener = OpenMediaFoundationPlayer
		if scrubFactory == nil {
			scrubFactory = media.NewScrubDecoder
		}
		if audioFactory == nil {
			audioFactory = media.NewAudioScrubber
		}
	}
	s := &PreviewState{
		pool:                   cfg.Pool,
		timeline:               cfg.Timeline,
		opener:                 opener,
		onInvalidate:           cfg.OnInvalidate,
		onTrackPlaybackTick:    cfg.OnTrackPlaybackTick,
		onResumeAutoFollow:     cfg.OnResumeAutoFollow,
		onPlayheadSettled:      cfg.OnPlayheadSettled,
		onPlaybackStateChanged: cfg.OnPlaybackStateChanged,
		onRelocateAsset:        cfg.OnRelocateAsset,
		onRemoveMissingClip:    cfg.OnRemoveMissingClip,
		onRemoveMissingAsset:   cfg.OnRemoveMissingAsset,
		onSnapshot:             cfg.OnSnapshot,
		isSnapshotBusy:         cfg.IsSnapshotBusy,
		mode:                   PreviewModeTrack,
		volume:                 1.0,
		rate:                   1.0,
		scrubFailedPaths:       make(map[string]bool),
	}
	if scrubFactory != nil {
		s.scrubWorker = newScrubWorker(scrubFactory, s.onScrubFrameReady, s.onScrubFrameError)
	}
	if audioFactory != nil {
		s.audioWorker = newAudioScrubWorker(audioFactory)
	}
	return s
}

// Mode returns the current preview mode (track timeline vs standalone asset).
func (s *PreviewState) Mode() PreviewMode {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mode
}

// Playing reports whether playback is currently active.
func (s *PreviewState) Playing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.playing
}

// Volume returns the stored unmuted volume level in [0, 1].
func (s *PreviewState) Volume() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.volume
}

// Muted reports whether preview audio is currently muted.
func (s *PreviewState) Muted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.muted
}

// EffectiveVolume returns 0 when muted, otherwise Volume().
func (s *PreviewState) EffectiveVolume() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.effectiveVolumeLocked()
}

// Rate returns the current playback speed multiplier.
func (s *PreviewState) Rate() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rate
}

// SetRate updates the playback speed multiplier and propagates it to active/standby players.
func (s *PreviewState) SetRate(r float64) {
	norm := normalizePlaybackRate(r)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.applyRateChangeLocked(norm)
	notify := s.playbackNotifyLocked()
	s.mu.Unlock()
	if notify != nil {
		notify()
	}
	s.invalidate()
}

// StepRate advances (dir > 0) or reduces (dir < 0) the playback speed along PlaybackRatePresets.
func (s *PreviewState) StepRate(dir int) float64 {
	if dir == 0 {
		return s.Rate()
	}
	s.mu.Lock()
	if s.closed {
		rate := s.rate
		s.mu.Unlock()
		return rate
	}
	const eps = 1e-6
	var next float64
	if dir > 0 {
		next = PlaybackRatePresets[len(PlaybackRatePresets)-1]
		for _, preset := range PlaybackRatePresets {
			if preset > s.rate+eps {
				next = preset
				break
			}
		}
	} else {
		next = PlaybackRatePresets[0]
		for _, preset := range slices.Backward(PlaybackRatePresets) {
			if preset < s.rate-eps {
				next = preset
				break
			}
		}
	}
	s.applyRateChangeLocked(next)
	notify := s.playbackNotifyLocked()
	s.mu.Unlock()
	if notify != nil {
		notify()
	}
	s.invalidate()
	return next
}

func (s *PreviewState) applyRateChangeLocked(next float64) {
	s.rate = next
	if s.active != nil {
		s.active.player.SetRate(next)
	}
	if s.standby != nil {
		s.standby.player.SetRate(next)
	}
	if !s.playing {
		return
	}
	if !s.fastForwardActive {
		if s.active != nil && !s.active.hasPendingSeek && s.active.player.Ready() {
			if s.mode == PreviewModeAsset {
				dur := s.assetDurationLocked(s.assetID)
				pos := max(s.active.player.Position(), 0)
				if dur > 0 {
					pos = min(pos, dur)
				}
				s.assetPos = pos
			} else if s.timeline != nil {
				if loc, ok := s.timeline.MapTimelineToClip(s.timeline.Playhead()); ok && loc.Clip.ID == s.active.clipID {
					srcPos := min(max(s.active.player.Position(), loc.Clip.SourceIn), loc.Clip.SourceOut)
					s.timeline.SetPlayheadQuiet(loc.Clip.TimelineStart + (srcPos - loc.Clip.SourceIn))
				}
			}
		}
		if effPath, clipID, srcTime, ok := s.resolveCurrentFastForwardTargetLocked(); ok && s.shouldUseFastForwardLocked(effPath) {
			s.enterFastForwardLocked(effPath, clipID, srcTime, time.Time{})
		}
		return
	}
	if next <= previewNativeMaxRate {
		s.clearFastForwardLocked()
		s.cancelScrubLocked()
		s.playerSyncDirty = false
		if s.mode == PreviewModeAsset {
			s.syncAssetToTimeLocked(s.assetPos)
		} else if s.timeline != nil {
			s.syncTrackToTimeLocked(s.timeline.Playhead())
		}
		if s.active != nil && !s.active.hasPendingSeek {
			s.active.player.Play()
			if s.active.player.Ready() {
				s.showingScrubFrame = false
			}
		}
	}
}

// PlaybackError returns the latest playback error message, if any.
func (s *PreviewState) PlaybackError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.playErr
}

// ActiveAssetID returns the asset ID currently selected for standalone Asset Mode preview.
func (s *PreviewState) ActiveAssetID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mode != PreviewModeAsset {
		return ""
	}
	return s.assetID
}

// CurrentSnapshotSource resolves the active video path and source timestamp for a full-res snapshot.
func (s *PreviewState) CurrentSnapshotSource() (SnapshotSource, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.pool == nil {
		return SnapshotSource{}, false
	}

	var assetID string
	var ts time.Duration
	if s.mode == PreviewModeAsset {
		assetID = s.assetID
		ts = s.assetPos
		if s.playing && !s.fastForwardActive && s.active != nil && s.active.assetID == assetID && !s.active.hasPendingSeek && s.active.player.Ready() {
			ts = s.active.player.Position()
		}
	} else {
		if s.timeline == nil || s.timeline.ClipCount() == 0 {
			return SnapshotSource{}, false
		}
		loc, ok := s.timeline.MapTimelineToClip(s.timeline.Playhead())
		if !ok {
			return SnapshotSource{}, false
		}
		assetID = loc.Clip.AssetID
		ts = loc.SourceTime
	}

	a, ok := s.pool.AssetByID(assetID)
	if !ok || a.IsMissing() || !assetEligibleForTimeline(a) {
		return SnapshotSource{}, false
	}
	effPath := a.EffectivePath()
	if strings.TrimSpace(effPath) == "" {
		return SnapshotSource{}, false
	}
	if ts < 0 {
		ts = 0
	}
	if a.Probe.Duration > 0 && ts > a.Probe.Duration {
		ts = a.Probe.Duration
	}
	srcPath := a.Path
	if strings.TrimSpace(srcPath) == "" {
		srcPath = effPath
	}
	return SnapshotSource{
		VideoPath:  effPath,
		SourcePath: srcPath,
		Name:       a.Name,
		Timestamp:  ts,
		Duration:   a.Probe.Duration,
	}, true
}

// SnapshotBusy reports whether a background frame snapshot operation is currently running.
func (s *PreviewState) SnapshotBusy() bool {
	s.mu.Lock()
	fn := s.isSnapshotBusy
	s.mu.Unlock()
	return fn != nil && fn()
}

// TriggerSnapshot invokes the configured snapshot capture callback for the active preview frame.
func (s *PreviewState) TriggerSnapshot() {
	s.mu.Lock()
	closed := s.closed
	fn := s.onSnapshot
	s.mu.Unlock()
	if !closed && fn != nil {
		fn()
	}
}

// PlaybackSnapshot returns a consistent snapshot of mode, active asset, asset position,
// volume, muted state, playback speed multiplier, and active playing flag.
func (s *PreviewState) PlaybackSnapshot() (
	mode PreviewMode,
	assetID string,
	assetPos time.Duration,
	volume float64,
	muted bool,
	rate float64,
	playing bool,
) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pos := s.assetPos
	if s.mode == PreviewModeAsset && s.playing && !s.fastForwardActive && s.active != nil && s.active.assetID == s.assetID && !s.active.hasPendingSeek && s.active.player.Ready() {
		pos = max(s.active.player.Position(), 0)
	}
	return s.mode, s.assetID, pos, s.volume, s.muted, s.rate, s.playing || s.pendingAutoPlay
}

// RestorePlaybackState applies persisted volume, muted, playback speed, mode, and playing state
// from a loaded or recovered project without firing spurious autosave notifications.
func (s *PreviewState) RestorePlaybackState(
	volume *float64,
	muted bool,
	rate float64,
	mode PreviewMode,
	activeAssetID string,
	assetPos time.Duration,
	playing bool,
) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.suppressStateNotify = true

	vol := 1.0
	if volume != nil {
		vol = min(max(*volume, 0), 1)
	}
	s.volume = vol
	s.muted = muted
	normRate := 1.0
	if rate > 0 {
		normRate = normalizePlaybackRate(rate)
	}
	s.rate = normRate
	s.applyVolumeLocked()
	if s.active != nil {
		s.active.player.SetRate(normRate)
	}
	if s.standby != nil {
		s.standby.player.SetRate(normRate)
	}
	s.mu.Unlock()

	if mode == PreviewModeAsset && activeAssetID != "" {
		s.EnterAssetMode(activeAssetID)
		if assetPos > 0 {
			s.ScrubAsset(assetPos, time.Now(), true)
		}
	}
	s.mu.Lock()
	s.pendingAutoPlay = playing
	s.mu.Unlock()
	if playing {
		s.Play()
	}

	s.mu.Lock()
	s.suppressStateNotify = false
	s.mu.Unlock()
}

// CurrentTime returns the current position and total duration for the active preview mode.
func (s *PreviewState) CurrentTime() (pos, total time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mode == PreviewModeAsset {
		return s.assetPos, s.assetDurationLocked(s.assetID)
	}
	if s.timeline == nil {
		return 0, 0
	}
	return s.timeline.Playhead(), s.timeline.TotalDuration()
}

// EnterAssetMode switches the center preview to standalone preview of assetID,
// syncing the initial frame to the timeline playhead or preferred clip when present.
func (s *PreviewState) EnterAssetMode(assetID string) {
	if assetID == "" {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.pauseLocked()
	s.clearFastForwardLocked()
	s.pendingAutoPlay = false
	s.closeStandbyLocked()
	s.clearScrubDisplayLocked()
	s.playerSyncDirty = false
	s.mode = PreviewModeAsset
	s.assetID = assetID
	s.playErr = ""
	s.scrubbing = false
	s.scrubDeferred = false
	s.assetScrubbing = false
	s.assetScrubDeferred = false
	s.trimPreviewActive = false
	s.trimDeferred = false
	s.trimAssetID = ""
	startPos := s.resolveAssetInitialPosLocked(assetID)
	s.assetPos = startPos
	s.syncAssetToTimeLocked(startPos)
	notify := s.playbackNotifyLocked()
	s.mu.Unlock()
	if notify != nil {
		notify()
	}
	s.invalidate()
}

func (s *PreviewState) resolveAssetInitialPosLocked(assetID string) time.Duration {
	if s.timeline == nil || s.timeline.ClipCount() == 0 {
		return 0
	}
	dur := s.assetDurationLocked(assetID)
	clampPos := func(t time.Duration) time.Duration {
		if t < 0 {
			return 0
		}
		if dur > 0 && t > dur {
			return dur
		}
		return t
	}
	playhead := s.timeline.Playhead()
	if loc, ok := s.timeline.MapTimelineToClip(playhead); ok && loc.Clip.AssetID == assetID {
		return clampPos(loc.SourceTime)
	}
	if clip, ok := s.timeline.PreferredClipForAsset(assetID); ok {
		return clampPos(clip.SourceIn)
	}
	return 0
}

// EnterTrackMode switches the center preview back to the stitched timeline at the current playhead.
func (s *PreviewState) EnterTrackMode() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.pendingAutoPlay = false
	wasAsset := s.mode == PreviewModeAsset
	if wasAsset {
		s.pauseLocked()
		s.clearFastForwardLocked()
		s.closeStandbyLocked()
	} else if s.playing {
		s.mode = PreviewModeTrack
		s.playErr = ""
		s.mu.Unlock()
		return
	}
	s.playerSyncDirty = false
	s.mode = PreviewModeTrack
	s.playErr = ""
	s.assetScrubbing = false
	s.assetScrubDeferred = false
	s.trimPreviewActive = false
	s.trimDeferred = false
	s.trimAssetID = ""
	if s.timeline != nil {
		s.syncTrackToTimeLocked(s.timeline.Playhead())
	}
	notify := s.playbackNotifyLocked()
	s.mu.Unlock()
	if notify != nil {
		notify()
	}
	s.invalidate()
}

// TogglePlay toggles play/pause for the active preview mode.
func (s *PreviewState) TogglePlay() {
	s.mu.Lock()
	playing := s.playing
	s.mu.Unlock()
	if playing {
		s.Pause()
	} else {
		s.Play()
	}
}

// Play starts or resumes playback in the active preview mode, rewinding if at the end.
func (s *PreviewState) Play() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.playErr = ""
	s.cancelScrubLocked()
	s.stopAudioScrubLocked()

	if s.mode == PreviewModeAsset {
		dur := s.assetDurationLocked(s.assetID)
		if dur <= 0 {
			s.mu.Unlock()
			return
		}
		if s.assetPos >= dur {
			s.assetPos = 0
		}
		if effPath, ok := s.effectiveAssetPath(s.assetID); ok && s.shouldUseFastForwardLocked(effPath) {
			s.playing = true
			s.pendingAutoPlay = false
			s.enterFastForwardLocked(effPath, "", s.assetPos, time.Time{})
			notify := s.playbackNotifyLocked()
			s.mu.Unlock()
			if notify != nil {
				notify()
			}
			s.invalidate()
			return
		}
		s.clearFastForwardLocked()
		if s.assetPos == 0 || s.active == nil || s.active.assetID != s.assetID || s.playerSyncDirty {
			s.playerSyncDirty = false
			s.syncAssetToTimeLocked(s.assetPos)
		}
		if s.active == nil {
			s.showingScrubFrame = false
			s.mu.Unlock()
			s.invalidate()
			return
		}
		s.playing = true
		s.pendingAutoPlay = false
		if !s.active.hasPendingSeek {
			s.active.player.Play()
			if s.active.player.Ready() {
				s.showingScrubFrame = false
			}
		}
		notify := s.playbackNotifyLocked()
		s.mu.Unlock()
		if notify != nil {
			notify()
		}
		s.invalidate()
		return
	}

	if s.timeline == nil || s.timeline.ClipCount() == 0 {
		s.mu.Unlock()
		return
	}
	total := s.timeline.TotalDuration()
	if total <= 0 {
		s.mu.Unlock()
		return
	}
	playhead := s.timeline.Playhead()
	if playhead >= total {
		playhead = 0
		s.timeline.SetPlayheadQuiet(0)
	}
	loc, ok := s.timeline.MapTimelineToClip(playhead)
	if !ok {
		s.mu.Unlock()
		return
	}
	effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	if !pathOK {
		s.mu.Unlock()
		return
	}
	if s.shouldUseFastForwardLocked(effPath) {
		s.playing = true
		s.pendingAutoPlay = false
		s.enterFastForwardLocked(effPath, loc.Clip.ID, loc.SourceTime, time.Time{})
		onResume := s.onResumeAutoFollow
		notify := s.playbackNotifyLocked()
		s.mu.Unlock()
		if onResume != nil {
			onResume()
		}
		if notify != nil {
			notify()
		}
		s.invalidate()
		return
	}
	s.clearFastForwardLocked()
	if playhead == 0 || s.active == nil || s.active.clipID != loc.Clip.ID || s.active.path != effPath || s.playerSyncDirty {
		s.playerSyncDirty = false
		s.syncTrackToTimeLocked(playhead)
	}
	if s.active == nil {
		s.showingScrubFrame = false
		s.mu.Unlock()
		s.invalidate()
		return
	}
	s.playing = true
	s.pendingAutoPlay = false
	if !s.active.hasPendingSeek {
		s.active.player.Play()
		if s.active.player.Ready() {
			s.showingScrubFrame = false
		}
	}
	onResume := s.onResumeAutoFollow
	notify := s.playbackNotifyLocked()
	s.mu.Unlock()
	if onResume != nil {
		onResume()
	}
	if notify != nil {
		notify()
	}
	s.invalidate()
}

// Pause pauses active playback while holding the current frame.
func (s *PreviewState) Pause() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	wasTrack := s.mode == PreviewModeTrack
	wasPlaying := s.playing
	wasFastForward := s.fastForwardActive
	s.pendingAutoPlay = false
	s.pauseLocked()
	s.clearFastForwardLocked()
	if wasFastForward {
		if s.mode == PreviewModeAsset {
			s.requestAssetScrubExactLocked(s.assetPos)
		} else if s.timeline != nil {
			s.requestTrackScrubExactLocked(s.timeline.Playhead())
		}
	}
	s.stopAudioScrubLocked()
	onSettled := s.onPlayheadSettled
	notify := s.playbackNotifyLocked()
	var playhead time.Duration
	if wasTrack && wasPlaying && s.timeline != nil {
		playhead = s.timeline.Playhead()
	}
	s.mu.Unlock()
	if wasTrack && wasPlaying && onSettled != nil {
		onSettled(playhead)
	}
	if wasPlaying && notify != nil {
		notify()
	}
	s.invalidate()
}

// Reset stops playback, releases active/standby players, and returns to empty Track Mode.
func (s *PreviewState) Reset() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.pendingAutoPlay = false
	s.pauseLocked()
	s.clearFastForwardLocked()
	s.closeStandbyLocked()
	s.closeActiveLocked()
	s.clearScrubDisplayLocked()
	s.stopAudioScrubLocked()
	clear(s.scrubFailedPaths)
	s.playerSyncDirty = false
	s.mode = PreviewModeTrack
	s.assetID = ""
	s.assetPos = 0
	s.playErr = ""
	s.scrubbing = false
	s.scrubDeferred = false
	s.assetScrubbing = false
	s.assetScrubDeferred = false
	s.trimPreviewActive = false
	s.trimDeferred = false
	s.trimAssetID = ""
	s.mu.Unlock()
	s.invalidate()
}

// StepFrame pauses playback and steps forward (dir > 0) or backward (dir < 0) by one frame.
func (s *PreviewState) StepFrame(dir int) {
	if dir == 0 {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.pauseLocked()
	s.clearFastForwardLocked()
	s.closeStandbyLocked()
	s.playErr = ""

	sign := time.Duration(1)
	if dir < 0 {
		sign = -1
	}

	if s.mode == PreviewModeAsset {
		dur := s.assetDurationLocked(s.assetID)
		if dur <= 0 {
			s.mu.Unlock()
			return
		}
		step := timeline.FrameDuration(s.assetFPSLocked(s.assetID))
		next := min(max(s.assetPos+sign*step, 0), dur)
		s.assetPos = next
		if !s.requestAssetScrubExactLocked(next) {
			s.preparePlayerFallbackLocked()
			s.syncAssetToTimeLocked(next)
		}
		s.requestAssetAudioScrubLocked(next)
		notify := s.playbackNotifyLocked()
		s.mu.Unlock()
		if notify != nil {
			notify()
		}
		s.invalidate()
		return
	}

	if s.timeline == nil || s.timeline.ClipCount() == 0 {
		s.mu.Unlock()
		return
	}
	playhead := s.timeline.Playhead()
	var fps float64
	if loc, ok := s.timeline.MapTimelineToClip(playhead); ok {
		fps = s.assetFPSLocked(loc.Clip.AssetID)
	}
	step := timeline.FrameDuration(fps)
	next := s.timeline.StepPlayhead(sign * step)
	if !s.requestTrackScrubExactLocked(next) {
		s.preparePlayerFallbackLocked()
		s.syncTrackToTimeLocked(next)
	}
	s.requestTrackAudioScrubLocked(next)
	onResume := s.onResumeAutoFollow
	onTick := s.onTrackPlaybackTick
	onSettled := s.onPlayheadSettled
	notify := s.playbackNotifyLocked()
	s.mu.Unlock()
	if onResume != nil {
		onResume()
	}
	if onTick != nil {
		onTick(next, time.Now())
	}
	if onSettled != nil {
		onSettled(next)
	}
	if notify != nil {
		notify()
	}
	s.invalidate()
}

// Jump moves the playhead by delta (e.g. ±5s), preserving playing state unless clamped at end.
func (s *PreviewState) Jump(delta time.Duration) {
	if delta == 0 {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	wasPlaying := s.playing
	wasFastForward := s.fastForwardActive
	s.closeStandbyLocked()
	s.playErr = ""

	if s.mode == PreviewModeAsset {
		dur := s.assetDurationLocked(s.assetID)
		if dur <= 0 {
			s.mu.Unlock()
			return
		}
		next := min(max(s.assetPos+delta, 0), dur)
		s.assetPos = next
		if next >= dur && wasPlaying {
			s.pauseLocked()
			s.clearFastForwardLocked()
			wasPlaying = false
		}
		if wasPlaying {
			if p, ok := s.effectiveAssetPath(s.assetID); ok && s.shouldUseFastForwardLocked(p) {
				s.enterFastForwardLocked(p, "", next, time.Time{})
				notify := s.playbackNotifyLocked()
				s.mu.Unlock()
				if notify != nil {
					notify()
				}
				s.invalidate()
				return
			}
			if wasFastForward {
				s.clearFastForwardLocked()
			}
		}
		s.requestAssetAudioScrubLocked(next)
		if !wasPlaying && s.requestAssetScrubExactLocked(next) {
			notify := s.playbackNotifyLocked()
			s.mu.Unlock()
			if notify != nil {
				notify()
			}
			s.invalidate()
			return
		}
		s.clearScrubDisplayLocked()
		s.playerSyncDirty = false
		s.syncAssetToTimeLocked(next)
		if wasPlaying && s.active != nil && !s.active.hasPendingSeek {
			s.active.player.Play()
		}
		notify := s.playbackNotifyLocked()
		s.mu.Unlock()
		if notify != nil {
			notify()
		}
		s.invalidate()
		return
	}

	if s.timeline == nil || s.timeline.ClipCount() == 0 {
		s.mu.Unlock()
		return
	}
	total := s.timeline.TotalDuration()
	next := s.timeline.StepPlayhead(delta)
	if next >= total && wasPlaying {
		s.pauseLocked()
		s.clearFastForwardLocked()
		wasPlaying = false
	}
	if wasPlaying {
		if loc, ok := s.timeline.MapTimelineToClip(next); ok {
			if p, pathOK := s.effectiveAssetPath(loc.Clip.AssetID); pathOK && s.shouldUseFastForwardLocked(p) {
				s.enterFastForwardLocked(p, loc.Clip.ID, loc.SourceTime, time.Time{})
				onResume := s.onResumeAutoFollow
				onTick := s.onTrackPlaybackTick
				onSettled := s.onPlayheadSettled
				notify := s.playbackNotifyLocked()
				s.mu.Unlock()
				if onResume != nil {
					onResume()
				}
				if onTick != nil {
					onTick(next, time.Now())
				}
				if onSettled != nil {
					onSettled(next)
				}
				if notify != nil {
					notify()
				}
				s.invalidate()
				return
			}
		}
		if wasFastForward {
			s.clearFastForwardLocked()
		}
	}
	s.requestTrackAudioScrubLocked(next)
	if !wasPlaying && s.requestTrackScrubExactLocked(next) {
		onResume := s.onResumeAutoFollow
		onTick := s.onTrackPlaybackTick
		onSettled := s.onPlayheadSettled
		notify := s.playbackNotifyLocked()
		s.mu.Unlock()
		if onResume != nil {
			onResume()
		}
		if onTick != nil {
			onTick(next, time.Now())
		}
		if onSettled != nil {
			onSettled(next)
		}
		if notify != nil {
			notify()
		}
		s.invalidate()
		return
	}
	s.clearScrubDisplayLocked()
	s.playerSyncDirty = false
	s.syncTrackToTimeLocked(next)
	if wasPlaying && s.active != nil && !s.active.hasPendingSeek {
		s.active.player.Play()
	}
	onResume := s.onResumeAutoFollow
	onTick := s.onTrackPlaybackTick
	onSettled := s.onPlayheadSettled
	notify := s.playbackNotifyLocked()
	s.mu.Unlock()
	if onResume != nil {
		onResume()
	}
	if onTick != nil {
		onTick(next, time.Now())
	}
	if onSettled != nil {
		onSettled(next)
	}
	if notify != nil {
		notify()
	}
	s.invalidate()
}

// SetVolume updates the stored volume in [0, 1], automatically unmuting when v > 0.
func (s *PreviewState) SetVolume(v float64) {
	v = min(max(v, 0), 1)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.volume = v
	if v > 0 && s.muted {
		s.muted = false
	}
	s.applyVolumeLocked()
	if s.effectiveVolumeLocked() <= 0 {
		s.stopAudioScrubLocked()
	}
	notify := s.playbackNotifyLocked()
	s.mu.Unlock()
	if notify != nil {
		notify()
	}
	s.invalidate()
}

// StepVolume adjusts effective playback volume by delta, unmuting smoothly when raising above 0.
func (s *PreviewState) StepVolume(delta float64) float64 {
	if delta == 0 {
		return s.EffectiveVolume()
	}
	s.mu.Lock()
	if s.closed {
		eff := s.effectiveVolumeLocked()
		s.mu.Unlock()
		return eff
	}
	next := math.Round(min(max(s.effectiveVolumeLocked()+delta, 0), 1)*100) / 100
	if next > 0 {
		s.muted = false
		s.volume = next
	} else if !s.muted {
		s.volume = 0
	}
	s.applyVolumeLocked()
	if s.effectiveVolumeLocked() <= 0 {
		s.stopAudioScrubLocked()
	}
	notify := s.playbackNotifyLocked()
	s.mu.Unlock()
	if notify != nil {
		notify()
	}
	s.invalidate()
	return next
}

// ToggleMute toggles the muted state while retaining the stored volume level.
func (s *PreviewState) ToggleMute() {
	s.mu.Lock()
	muted := s.muted
	s.mu.Unlock()
	s.SetMuted(!muted)
}

// SetMuted sets the muted state while retaining the stored volume level.
func (s *PreviewState) SetMuted(m bool) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.muted = m
	if !m && s.volume == 0 {
		s.volume = 0.5
	}
	s.applyVolumeLocked()
	if s.effectiveVolumeLocked() <= 0 {
		s.stopAudioScrubLocked()
	}
	notify := s.playbackNotifyLocked()
	s.mu.Unlock()
	if notify != nil {
		notify()
	}
	s.invalidate()
}

// BeginTrackScrub starts a timeline scrub gesture, switching to track mode and seeking immediately.
func (s *PreviewState) BeginTrackScrub(t time.Duration, now time.Time) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if s.active != nil {
		s.active.player.Pause()
	}
	s.clearFastForwardLocked()
	s.closeStandbyLocked()
	s.mode = PreviewModeTrack
	s.playErr = ""
	s.scrubbing = true
	s.scrubDeferred = false
	s.trimPreviewActive = false
	s.trimDeferred = false
	s.trimAssetID = ""
	s.lastScrubSeekAt = now
	s.scrubTarget = t
	if !s.requestTrackScrubFastLocked(t, now) {
		s.preparePlayerFallbackLocked()
		s.syncTrackToTimeLocked(t)
	}
	s.requestTrackAudioScrubLocked(t)
	s.mu.Unlock()
	s.invalidate()
}

// UpdateTrackScrub updates playhead scrubbing via async latest-wins decoding (or 40ms fallback throttle).
func (s *PreviewState) UpdateTrackScrub(t time.Duration, now time.Time) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if !s.scrubbing {
		s.mu.Unlock()
		s.BeginTrackScrub(t, now)
		return
	}
	s.mode = PreviewModeTrack
	s.scrubTarget = t
	s.requestTrackAudioScrubLocked(t)
	if s.requestTrackScrubFastLocked(t, now) {
		s.scrubDeferred = false
		s.lastScrubSeekAt = now
		s.mu.Unlock()
		s.invalidate()
		return
	}
	s.preparePlayerFallbackLocked()
	if s.lastScrubSeekAt.IsZero() || now.Sub(s.lastScrubSeekAt) >= previewScrubThrottle {
		s.lastScrubSeekAt = now
		s.scrubDeferred = false
		s.syncTrackToTimeLocked(t)
	} else {
		s.scrubDeferred = true
		if s.timeline != nil {
			s.timeline.SetPlayheadQuiet(t)
		}
	}
	s.mu.Unlock()
	s.invalidate()
}

// EndTrackScrub completes a timeline scrub gesture with an unconditional exact seek to t,
// resuming active playback if the timeline was playing prior to the scrub.
func (s *PreviewState) EndTrackScrub(t time.Duration, now time.Time) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	wasPlaying := s.playing
	s.mode = PreviewModeTrack
	s.scrubbing = false
	s.scrubDeferred = false
	s.scrubSettlePending = false
	s.lastScrubSeekAt = now
	s.scrubTarget = t
	if wasPlaying {
		s.stopAudioScrubLocked()
		if s.timeline == nil || s.timeline.ClipCount() == 0 {
			s.pauseLocked()
		} else {
			total := s.timeline.TotalDuration()
			clamped := s.timeline.SetPlayheadQuiet(t)
			if total <= 0 || clamped >= total {
				s.clearFastForwardLocked()
				s.pauseLocked()
				s.syncTrackToTimeLocked(total)
			} else if loc, ok := s.timeline.MapTimelineToClip(clamped); ok {
				if effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID); pathOK && s.shouldUseFastForwardLocked(effPath) {
					s.enterFastForwardLocked(effPath, loc.Clip.ID, loc.SourceTime, now)
				} else {
					s.clearFastForwardLocked()
					s.clearScrubDisplayLocked()
					s.playerSyncDirty = false
					s.syncTrackToTimeLocked(clamped)
					if s.active != nil && !s.active.hasPendingSeek {
						s.active.player.Play()
					}
				}
			} else {
				s.clearFastForwardLocked()
				s.clearScrubDisplayLocked()
				s.playerSyncDirty = false
				s.syncTrackToTimeLocked(clamped)
				if s.active != nil && !s.active.hasPendingSeek {
					s.active.player.Play()
				}
			}
		}
		notify := s.playbackNotifyLocked()
		s.mu.Unlock()
		if notify != nil {
			notify()
		}
		s.invalidate()
		return
	}
	s.requestTrackAudioScrubLocked(t)
	if !s.requestTrackScrubExactLocked(t) {
		s.preparePlayerFallbackLocked()
		s.syncTrackToTimeLocked(t)
	}
	s.mu.Unlock()
	s.invalidate()
}

// BeginTrimPreview starts a live cut-point preview in Track Mode for assetID at sourceTime.
func (s *PreviewState) BeginTrimPreview(assetID string, sourceTime time.Duration, now time.Time) {
	if assetID == "" {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.pauseLocked()
	s.clearFastForwardLocked()
	s.closeStandbyLocked()
	s.mode = PreviewModeTrack
	s.playErr = ""
	s.scrubbing = false
	s.scrubDeferred = false
	s.trimPreviewActive = true
	s.trimAssetID = assetID
	s.trimSourceTime = max(sourceTime, 0)
	s.trimDeferred = false
	s.lastTrimSeekAt = now
	if !s.requestTrimScrubFastLocked(assetID, s.trimSourceTime, now) {
		s.preparePlayerFallbackLocked()
		s.syncTrimPreviewLocked(assetID, s.trimSourceTime)
	}
	s.mu.Unlock()
	s.invalidate()
}

// UpdateTrimPreview updates the live cut-point preview via async decoding (or 40ms fallback throttle).
func (s *PreviewState) UpdateTrimPreview(assetID string, sourceTime time.Duration, now time.Time) {
	if assetID == "" {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if !s.trimPreviewActive {
		s.mu.Unlock()
		s.BeginTrimPreview(assetID, sourceTime, now)
		return
	}
	s.trimAssetID = assetID
	s.trimSourceTime = max(sourceTime, 0)
	if s.requestTrimScrubFastLocked(assetID, s.trimSourceTime, now) {
		s.trimDeferred = false
		s.lastTrimSeekAt = now
		s.mu.Unlock()
		s.invalidate()
		return
	}
	s.preparePlayerFallbackLocked()
	if s.lastTrimSeekAt.IsZero() || now.Sub(s.lastTrimSeekAt) >= previewScrubThrottle {
		s.lastTrimSeekAt = now
		s.trimDeferred = false
		s.syncTrimPreviewLocked(assetID, s.trimSourceTime)
	} else {
		s.trimDeferred = true
	}
	s.mu.Unlock()
	s.invalidate()
}

// EndTrimPreview ends a live trim cut-point preview and restores the track playhead frame.
func (s *PreviewState) EndTrimPreview(now time.Time) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.trimPreviewActive = false
	s.trimDeferred = false
	s.scrubSettlePending = false
	s.trimAssetID = ""
	s.lastTrimSeekAt = now
	if s.mode == PreviewModeTrack && s.timeline != nil {
		playhead := s.timeline.Playhead()
		if !s.requestTrackScrubExactLocked(playhead) {
			s.preparePlayerFallbackLocked()
			s.syncTrackToTimeLocked(playhead)
		}
	}
	s.mu.Unlock()
	s.invalidate()
}

// TrimPreviewActive reports whether a live trim cut-point preview is currently active.
func (s *PreviewState) TrimPreviewActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.trimPreviewActive
}

// ScrubAsset scrubs standalone Asset Mode playback via async decoding (or 40ms fallback throttle) and exact release seek.
func (s *PreviewState) ScrubAsset(t time.Duration, now time.Time, final bool) {
	s.mu.Lock()
	if s.closed || s.mode != PreviewModeAsset {
		s.mu.Unlock()
		return
	}
	dur := s.assetDurationLocked(s.assetID)
	if dur <= 0 {
		s.mu.Unlock()
		return
	}
	t = min(max(t, 0), dur)
	if s.active != nil {
		s.active.player.Pause()
	}
	s.assetPos = t
	s.assetScrubTarget = t

	if final {
		wasPlaying := s.playing
		s.assetScrubbing = false
		s.assetScrubDeferred = false
		s.scrubSettlePending = false
		s.lastAssetScrubAt = now
		if wasPlaying {
			s.stopAudioScrubLocked()
			if t >= dur {
				s.clearFastForwardLocked()
				s.pauseLocked()
				s.syncAssetToTimeLocked(dur)
			} else if effPath, ok := s.effectiveAssetPath(s.assetID); ok && s.shouldUseFastForwardLocked(effPath) {
				s.enterFastForwardLocked(effPath, "", t, now)
			} else {
				s.clearFastForwardLocked()
				s.clearScrubDisplayLocked()
				s.playerSyncDirty = false
				s.syncAssetToTimeLocked(t)
				if s.active != nil && !s.active.hasPendingSeek {
					s.active.player.Play()
				}
			}
			notify := s.playbackNotifyLocked()
			s.mu.Unlock()
			if notify != nil {
				notify()
			}
			s.invalidate()
			return
		}
		s.requestAssetAudioScrubLocked(t)
		if !s.requestAssetScrubExactLocked(t) {
			s.preparePlayerFallbackLocked()
			s.syncAssetToTimeLocked(t)
		}
		notify := s.playbackNotifyLocked()
		s.mu.Unlock()
		if notify != nil {
			notify()
		}
		s.invalidate()
		return
	}

	s.assetScrubbing = true
	s.requestAssetAudioScrubLocked(t)
	if s.requestAssetScrubFastLocked(t, now) {
		s.lastAssetScrubAt = now
		s.mu.Unlock()
		s.invalidate()
		return
	}

	s.preparePlayerFallbackLocked()
	if s.lastAssetScrubAt.IsZero() || now.Sub(s.lastAssetScrubAt) >= previewScrubThrottle {
		s.assetScrubDeferred = false
		s.lastAssetScrubAt = now
		s.syncAssetToTimeLocked(t)
	} else {
		s.assetScrubDeferred = true
	}
	s.mu.Unlock()
	s.invalidate()
}

// OnTimelineChanged reconciles active/standby preview players after clips are added or removed.
func (s *PreviewState) OnTimelineChanged() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if s.mode == PreviewModeAsset {
		if s.pendingAutoPlay && !s.playing && s.assetDurationLocked(s.assetID) > 0 {
			s.mu.Unlock()
			s.Play()
			return
		}
		s.mu.Unlock()
		return
	}
	if s.mode != PreviewModeTrack {
		s.mu.Unlock()
		return
	}
	if s.trimPreviewActive {
		s.closeStandbyLocked()
		s.mu.Unlock()
		return
	}
	s.closeStandbyLocked()
	if s.timeline == nil || s.timeline.ClipCount() == 0 {
		s.clearFastForwardLocked()
		s.pauseLocked()
		s.closeActiveLocked()
		s.clearScrubDisplayLocked()
		s.playerSyncDirty = false
		s.playErr = ""
		s.mu.Unlock()
		s.invalidate()
		return
	}
	wasPlaying := s.playing
	playhead := s.timeline.Playhead()
	loc, ok := s.timeline.MapTimelineToClip(playhead)
	if !ok {
		s.clearFastForwardLocked()
		s.pauseLocked()
		s.closeActiveLocked()
		s.clearScrubDisplayLocked()
		s.playerSyncDirty = false
		s.mu.Unlock()
		s.invalidate()
		return
	}
	effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	if !pathOK {
		s.clearFastForwardLocked()
		s.pauseLocked()
		s.closeActiveLocked()
		s.clearScrubDisplayLocked()
		s.playerSyncDirty = false
		s.mu.Unlock()
		s.invalidate()
		return
	}
	if s.pendingAutoPlay && !wasPlaying {
		s.mu.Unlock()
		s.Play()
		return
	}
	if wasPlaying && s.fastForwardActive {
		if s.shouldUseFastForwardLocked(effPath) {
			s.enterFastForwardLocked(effPath, loc.Clip.ID, loc.SourceTime, time.Time{})
			s.mu.Unlock()
			s.invalidate()
			return
		}
		s.clearFastForwardLocked()
	}
	if !wasPlaying && s.requestTrackScrubExactLocked(playhead) {
		s.mu.Unlock()
		s.invalidate()
		return
	}
	if s.active == nil || s.active.clipID != loc.Clip.ID || s.active.path != effPath || !wasPlaying || s.playerSyncDirty || absDuration(s.active.player.Position()-loc.SourceTime) > previewSameFileContiguousEps {
		s.clearScrubDisplayLocked()
		s.playerSyncDirty = false
		s.syncTrackToTimeLocked(playhead)
		if wasPlaying && s.active != nil && !s.active.hasPendingSeek {
			s.active.player.Play()
		}
	}
	s.mu.Unlock()
	s.invalidate()
}

// OnAssetsRemoved closes preview playback if an asset currently shown in Asset Mode was deleted.
func (s *PreviewState) OnAssetsRemoved(assetIDs []string) {
	if len(assetIDs) == 0 {
		return
	}
	drop := make(map[string]struct{}, len(assetIDs))
	for _, id := range assetIDs {
		drop[id] = struct{}{}
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if s.scrubWorker != nil && s.pool != nil {
		for id := range drop {
			if a, ok := s.pool.AssetByID(id); ok {
				s.scrubWorker.Evict(a.Path)
				if a.PreprocessedPath != "" {
					s.scrubWorker.Evict(a.PreprocessedPath)
				}
			}
		}
	}
	if s.audioWorker != nil && s.pool != nil {
		for id := range drop {
			if a, ok := s.pool.AssetByID(id); ok {
				s.audioWorker.Evict(a.Path)
				if a.PreprocessedPath != "" {
					s.audioWorker.Evict(a.PreprocessedPath)
				}
			}
		}
	}
	if s.mode == PreviewModeAsset {
		if _, removed := drop[s.assetID]; removed {
			s.pauseLocked()
			s.closeStandbyLocked()
			s.closeActiveLocked()
			s.clearScrubDisplayLocked()
			s.playerSyncDirty = false
			s.assetID = ""
			s.assetPos = 0
			if s.timeline != nil && s.timeline.ClipCount() > 0 {
				s.mode = PreviewModeTrack
				s.syncTrackToTimeLocked(s.timeline.Playhead())
			}
		}
	}
	s.mu.Unlock()
	s.invalidate()
}

// OnSourceReplaced swaps active or standby players to effectivePath when background preprocessing finishes,
// preserving the current playhead/position and playing state.
func (s *PreviewState) OnSourceReplaced(assetID, effectivePath string) {
	if assetID == "" || effectivePath == "" {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if s.scrubWorker != nil {
		if s.active != nil && s.active.assetID == assetID && s.active.path != "" {
			s.scrubWorker.Evict(s.active.path)
		}
		s.scrubWorker.Evict(effectivePath)
	}
	if s.audioWorker != nil {
		if s.active != nil && s.active.assetID == assetID && s.active.path != "" {
			s.audioWorker.Evict(s.active.path)
		}
		s.audioWorker.Evict(effectivePath)
	}
	delete(s.scrubFailedPaths, media.NormalizePathKey(effectivePath))
	if s.standby != nil && s.standby.assetID == assetID {
		s.closeStandbyLocked()
	}
	if s.playing && s.fastForwardActive {
		if s.mode == PreviewModeAsset && s.assetID == assetID {
			s.clearScrubDisplayLocked()
			s.playerSyncDirty = false
			s.closeActiveLocked()
			if s.shouldUseFastForwardLocked(effectivePath) {
				s.enterFastForwardLocked(effectivePath, "", s.assetPos, time.Time{})
			} else {
				s.clearFastForwardLocked()
				s.syncAssetToTimeLocked(s.assetPos)
				if s.active != nil && !s.active.hasPendingSeek {
					s.active.player.Play()
				}
			}
			return
		}
		if s.mode != PreviewModeAsset && s.timeline != nil {
			pos := s.timeline.Playhead()
			if loc, ok := s.timeline.MapTimelineToClip(pos); ok && loc.Clip.AssetID == assetID {
				s.clearScrubDisplayLocked()
				s.playerSyncDirty = false
				s.closeActiveLocked()
				if s.shouldUseFastForwardLocked(effectivePath) {
					s.enterFastForwardLocked(effectivePath, loc.Clip.ID, loc.SourceTime, time.Time{})
				} else {
					s.clearFastForwardLocked()
					s.syncTrackToTimeLocked(pos)
					if s.active != nil && !s.active.hasPendingSeek {
						s.active.player.Play()
					}
				}
				return
			}
		}
	}
	if s.active != nil && s.active.assetID == assetID && s.active.path != effectivePath {
		wasPlaying := s.playing
		s.clearScrubDisplayLocked()
		s.playerSyncDirty = false
		if s.mode == PreviewModeAsset {
			pos := s.assetPos
			s.closeActiveLocked()
			s.syncAssetToTimeLocked(pos)
			if wasPlaying && s.active != nil && !s.active.hasPendingSeek {
				s.active.player.Play()
			}
		} else if s.timeline != nil {
			pos := s.timeline.Playhead()
			s.closeActiveLocked()
			s.syncTrackToTimeLocked(pos)
			if wasPlaying && s.active != nil && !s.active.hasPendingSeek {
				s.active.player.Play()
			}
		}
	}
	s.mu.Unlock()
	s.invalidate()
}

// Tick advances continuous playback, flushes deferred scrub/pending seeks, pre-warms
// upcoming clips, and performs seamless cross-clip boundary transitions.
func (s *PreviewState) Tick(now time.Time) (bool, time.Duration) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false, 0
	}

	if s.scrubSettlePending {
		if !now.Before(s.scrubSettleAt) {
			s.scrubSettlePending = false
			if s.scrubWorker != nil && s.scrubSettlePath != "" && (!s.playing || s.scrubbing || s.assetScrubbing) {
				s.scrubWorker.Request(s.scrubSettlePath, s.scrubSettleTarget, media.ScrubExact)
			}
		} else if !s.playing || s.scrubbing || s.assetScrubbing {
			wait := s.scrubSettleAt.Sub(now)
			s.mu.Unlock()
			return true, wait
		}
	}

	if s.scrubbing && s.scrubDeferred {
		elapsed := now.Sub(s.lastScrubSeekAt)
		if elapsed >= previewScrubThrottle {
			s.scrubDeferred = false
			s.lastScrubSeekAt = now
			s.syncTrackToTimeLocked(s.scrubTarget)
		} else {
			s.mu.Unlock()
			return true, previewScrubThrottle - elapsed
		}
	}

	if s.trimPreviewActive && s.trimDeferred {
		elapsed := now.Sub(s.lastTrimSeekAt)
		if elapsed >= previewScrubThrottle {
			s.trimDeferred = false
			s.lastTrimSeekAt = now
			s.syncTrimPreviewLocked(s.trimAssetID, s.trimSourceTime)
		} else {
			s.mu.Unlock()
			return true, previewScrubThrottle - elapsed
		}
	}

	if s.assetScrubbing && s.assetScrubDeferred {
		elapsed := now.Sub(s.lastAssetScrubAt)
		if elapsed >= previewScrubThrottle {
			s.assetScrubDeferred = false
			s.lastAssetScrubAt = now
			s.syncAssetToTimeLocked(s.assetScrubTarget)
		} else {
			s.mu.Unlock()
			return true, previewScrubThrottle - elapsed
		}
	}

	if !s.playing {
		if s.active != nil {
			if err := s.active.player.Err(); err != nil && s.playErr == "" {
				s.recordPlaybackErrorLocked(s.active.path, err)
			}
			if s.active.hasPendingSeek {
				if s.flushPendingSeekLocked(s.active) {
					s.mu.Unlock()
					return false, 0
				}
				s.mu.Unlock()
				return true, previewTickInterval
			}
		}
		s.mu.Unlock()
		return false, 0
	}

	if s.mode == PreviewModeAsset {
		var needNext bool
		var nextIn time.Duration
		if s.fastForwardActive {
			needNext, nextIn = s.tickFastForwardAssetLocked(now)
		} else {
			needNext, nextIn = s.tickAssetLocked()
		}
		s.mu.Unlock()
		return needNext, nextIn
	}

	var prevPlayhead time.Duration
	if s.timeline != nil {
		prevPlayhead = s.timeline.Playhead()
	}
	wasPlaying := s.playing
	var needNext bool
	var nextIn time.Duration
	if s.fastForwardActive {
		needNext, nextIn = s.tickFastForwardTrackLocked(now)
	} else {
		needNext, nextIn = s.tickTrackLocked()
	}
	var onTick func(time.Duration, time.Time)
	var onSettled func(time.Duration)
	var newPlayhead time.Duration
	if s.timeline != nil {
		newPlayhead = s.timeline.Playhead()
		if needNext || newPlayhead != prevPlayhead {
			onTick = s.onTrackPlaybackTick
		}
		if wasPlaying && !s.playing {
			onSettled = s.onPlayheadSettled
		}
	}
	s.mu.Unlock()
	if onTick != nil {
		onTick(newPlayhead, now)
	}
	if onSettled != nil {
		onSettled(newPlayhead)
	}
	return needNext, nextIn
}

// Close pauses and releases all active and standby video players.
func (s *PreviewState) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.playing = false
	s.clearFastForwardLocked()
	s.scrubSettlePending = false
	s.showingScrubFrame = false
	s.hasPendingScrubFrame = false
	s.pendingScrubFrame = media.ScrubFrame{}
	worker := s.scrubWorker
	audioWorker := s.audioWorker
	s.closeStandbyLocked()
	s.closeActiveLocked()
	s.mu.Unlock()
	if worker != nil {
		worker.Close()
	}
	if audioWorker != nil {
		audioWorker.Close()
	}
}

func (s *PreviewState) shouldUseFastForwardLocked(effPath string) bool {
	return s.rate > previewNativeMaxRate && s.canUseScrubWorkerLocked(effPath)
}

func (s *PreviewState) clearFastForwardLocked() {
	s.fastForwardActive = false
	s.ffDecodeInFlight = false
	s.ffNeedExactSync = false
	s.ffLastTickAt = time.Time{}
	s.ffLastReqAt = time.Time{}
	s.ffLastPath = ""
	s.ffLastClipID = ""
	s.ffLastDispatchedSrc = 0
}

func (s *PreviewState) enterFastForwardLocked(effPath, clipID string, srcTime time.Duration, now time.Time) {
	if s.active != nil {
		s.active.player.Pause()
	}
	s.closeStandbyLocked()
	s.scrubSettlePending = false
	s.playerSyncDirty = true
	s.fastForwardActive = true
	s.ffLastTickAt = now
	s.ffLastReqAt = now
	s.ffDecodeInFlight = true
	s.ffNeedExactSync = false
	s.ffLastPath = effPath
	s.ffLastClipID = clipID
	clampedSrc := max(srcTime, 0)
	s.ffLastDispatchedSrc = clampedSrc
	s.scrubWorker.Request(effPath, clampedSrc, media.ScrubExact)
}

func (s *PreviewState) resolveCurrentFastForwardTargetLocked() (effPath, clipID string, srcTime time.Duration, ok bool) {
	if s.mode == PreviewModeAsset {
		p, pathOK := s.effectiveAssetPath(s.assetID)
		if !pathOK {
			return "", "", 0, false
		}
		return p, "", s.assetPos, true
	}
	if s.timeline == nil {
		return "", "", 0, false
	}
	loc, locOK := s.timeline.MapTimelineToClip(s.timeline.Playhead())
	if !locOK {
		return "", "", 0, false
	}
	p, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	if !pathOK {
		return "", "", 0, false
	}
	return p, loc.Clip.ID, loc.SourceTime, true
}

func (s *PreviewState) dispatchFastForwardDecodeLocked(effPath, clipID string, srcTime time.Duration, now time.Time) {
	clampedSrc := max(srcTime, 0)
	if s.ffLastPath != effPath || s.ffLastClipID != clipID {
		s.ffLastPath = effPath
		s.ffLastClipID = clipID
		s.ffNeedExactSync = true
	}
	if !s.ffNeedExactSync && absDuration(clampedSrc-s.ffLastDispatchedSrc) <= scrubWorkerDedupTolerance {
		return
	}
	if s.ffDecodeInFlight {
		if s.ffLastReqAt.IsZero() || now.Sub(s.ffLastReqAt) < previewFastForwardStallTimeout {
			return
		}
	} else if !s.ffLastReqAt.IsZero() && now.Sub(s.ffLastReqAt) < previewFastForwardFrameInterval && !s.ffNeedExactSync {
		return
	}
	mode := media.ScrubFast
	if s.ffNeedExactSync {
		mode = media.ScrubExact
		s.ffNeedExactSync = false
	}
	s.ffDecodeInFlight = true
	s.ffLastReqAt = now
	s.ffLastDispatchedSrc = clampedSrc
	s.scrubWorker.Request(effPath, clampedSrc, mode)
}

func (s *PreviewState) tickFastForwardAssetLocked(now time.Time) (bool, time.Duration) {
	dur := s.assetDurationLocked(s.assetID)
	if s.assetScrubbing {
		return true, previewFastForwardFrameInterval
	}
	if dur <= 0 {
		s.clearFastForwardLocked()
		s.pauseLocked()
		return false, 0
	}
	effPath, ok := s.effectiveAssetPath(s.assetID)
	if !ok || !s.shouldUseFastForwardLocked(effPath) {
		s.clearFastForwardLocked()
		s.playerSyncDirty = false
		s.syncAssetToTimeLocked(s.assetPos)
		if s.active != nil && !s.active.hasPendingSeek {
			s.active.player.Play()
		}
		return s.tickAssetLocked()
	}
	var dt time.Duration
	if !s.ffLastTickAt.IsZero() && now.After(s.ffLastTickAt) {
		dt = min(now.Sub(s.ffLastTickAt), previewFastForwardMaxTickDt)
	}
	s.ffLastTickAt = now
	if dt > 0 {
		advance := time.Duration(float64(dt) * s.rate)
		s.assetPos = min(s.assetPos+advance, dur)
	}
	if s.assetPos >= dur {
		s.clearFastForwardLocked()
		s.playing = false
		s.assetPos = dur
		s.requestAssetScrubExactLocked(dur)
		return false, 0
	}
	s.dispatchFastForwardDecodeLocked(effPath, "", s.assetPos, now)
	return true, previewFastForwardFrameInterval
}

func (s *PreviewState) tickFastForwardTrackLocked(now time.Time) (bool, time.Duration) {
	if s.scrubbing {
		return true, previewFastForwardFrameInterval
	}
	if s.timeline == nil {
		s.clearFastForwardLocked()
		s.pauseLocked()
		return false, 0
	}
	clips := s.timeline.Clips()
	if len(clips) == 0 {
		s.clearFastForwardLocked()
		s.pauseLocked()
		s.closeStandbyLocked()
		s.closeActiveLocked()
		return false, 0
	}
	total := s.timeline.TotalDuration()
	playhead := s.timeline.Playhead()
	var dt time.Duration
	if !s.ffLastTickAt.IsZero() && now.After(s.ffLastTickAt) {
		dt = min(now.Sub(s.ffLastTickAt), previewFastForwardMaxTickDt)
	}
	s.ffLastTickAt = now
	if dt > 0 {
		advance := time.Duration(float64(dt) * s.rate)
		playhead = min(playhead+advance, total)
		s.timeline.SetPlayheadQuiet(playhead)
	}
	if playhead >= total {
		s.clearFastForwardLocked()
		s.playing = false
		s.timeline.SetPlayheadQuiet(total)
		s.requestTrackScrubExactLocked(total)
		return false, 0
	}
	loc, ok := s.timeline.MapTimelineToClip(playhead)
	if !ok {
		s.clearFastForwardLocked()
		s.pauseLocked()
		return false, 0
	}
	effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	if !pathOK {
		s.clearFastForwardLocked()
		s.pauseLocked()
		return false, 0
	}
	if !s.shouldUseFastForwardLocked(effPath) {
		s.clearFastForwardLocked()
		s.playerSyncDirty = false
		s.syncTrackToLocationLocked(loc, effPath)
		if s.active != nil && !s.active.hasPendingSeek {
			s.active.player.Play()
		}
		return s.tickTrackLocked()
	}
	s.dispatchFastForwardDecodeLocked(effPath, loc.Clip.ID, loc.SourceTime, now)
	return true, previewFastForwardFrameInterval
}

func (s *PreviewState) tickAssetLocked() (bool, time.Duration) {
	dur := s.assetDurationLocked(s.assetID)
	if s.assetScrubbing {
		return true, previewTickInterval
	}
	if dur <= 0 {
		s.pauseLocked()
		return false, 0
	}
	if s.active == nil || s.active.assetID != s.assetID {
		s.syncAssetToTimeLocked(s.assetPos)
	}
	if s.active == nil {
		s.playing = false
		return false, 0
	}
	if s.active.hasPendingSeek {
		if s.flushPendingSeekLocked(s.active) {
			s.active.player.Play()
			if s.active.player.Ready() {
				s.showingScrubFrame = false
			}
		}
		return true, previewTickInterval
	}
	if s.showingScrubFrame && s.active.player.Ready() {
		s.showingScrubFrame = false
	}
	if err := s.active.player.Err(); err != nil {
		s.recordPlaybackErrorLocked(s.active.path, err)
		s.pauseLocked()
		return false, 0
	}
	if !s.active.player.Playing() && !s.active.player.Ended() {
		s.active.player.Play()
	}

	pos := s.active.player.Position()
	if s.active.player.Ended() || pos >= dur {
		s.playing = false
		s.active.player.Pause()
		s.assetPos = dur
		return false, 0
	}
	if pos >= s.assetPos || s.assetPos-pos >= previewMonotonicJitterGuard {
		s.assetPos = min(max(pos, 0), dur)
	}
	return true, previewTickInterval
}

func (s *PreviewState) tickTrackLocked() (bool, time.Duration) {
	if s.scrubbing {
		return true, previewTickInterval
	}
	if s.timeline == nil {
		s.pauseLocked()
		return false, 0
	}
	clips := s.timeline.Clips()
	if len(clips) == 0 {
		s.pauseLocked()
		s.closeStandbyLocked()
		s.closeActiveLocked()
		return false, 0
	}

	total := s.timeline.TotalDuration()
	playhead := s.timeline.Playhead()
	loc, ok := s.timeline.MapTimelineToClip(playhead)
	if !ok {
		s.pauseLocked()
		return false, 0
	}

	effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	if !pathOK {
		s.pauseLocked()
		return false, 0
	}
	if s.active == nil || s.active.clipID != loc.Clip.ID || s.active.path != effPath {
		s.syncTrackToLocationLocked(loc, effPath)
	}
	if s.active == nil {
		s.playing = false
		return false, 0
	}

	if s.active.hasPendingSeek {
		if s.flushPendingSeekLocked(s.active) {
			s.active.player.Play()
			if s.active.player.Ready() {
				s.showingScrubFrame = false
			}
		}
		return true, previewTickInterval
	}
	if s.showingScrubFrame && s.active.player.Ready() {
		s.showingScrubFrame = false
	}
	if err := s.active.player.Err(); err != nil {
		s.recordPlaybackErrorLocked(s.active.path, err)
		s.pauseLocked()
		return false, 0
	}

	if !s.active.player.Playing() && !s.active.player.Ended() {
		s.active.player.Play()
	}

	srcPos := s.active.player.Position()
	ended := s.active.player.Ended()

	if loc.ClipIndex+1 < len(clips) {
		s.prewarmStandbyLocked(clips[loc.ClipIndex+1], s.active.path, loc.Clip.SourceOut-srcPos)
	} else {
		s.closeStandbyLocked()
	}

	if ended || srcPos >= loc.Clip.SourceOut {
		if loc.ClipIndex+1 < len(clips) {
			s.transitionToNextClipLocked(loc.Clip, clips[loc.ClipIndex+1], srcPos, ended)
			return true, previewTickInterval
		}
		s.playing = false
		s.active.player.Pause()
		s.closeStandbyLocked()
		s.timeline.SetPlayheadQuiet(total)
		if !ended && srcPos > loc.Clip.SourceOut {
			s.seekSlotLocked(s.active, loc.Clip.SourceOut)
		}
		return false, 0
	}

	clampedSrc := min(max(srcPos, loc.Clip.SourceIn), loc.Clip.SourceOut)
	newPlayhead := loc.Clip.TimelineStart + (clampedSrc - loc.Clip.SourceIn)
	if newPlayhead >= playhead || playhead-newPlayhead >= previewMonotonicJitterGuard {
		s.timeline.SetPlayheadQuiet(newPlayhead)
	}
	return true, previewTickInterval
}

func (s *PreviewState) transitionToNextClipLocked(prevClip, nextClip timeline.Clip, prevSrcPos time.Duration, prevEnded bool) {
	var overshoot time.Duration
	if !prevEnded && prevSrcPos > prevClip.SourceOut {
		maxOvershoot := time.Duration(float64(previewMaxBoundaryOvershoot) * max(s.rate, 1.0))
		overshoot = min(prevSrcPos-prevClip.SourceOut, min(maxOvershoot, nextClip.Duration()))
	}

	nextTimelinePos := nextClip.TimelineStart + overshoot
	nextSourcePos := nextClip.SourceIn + overshoot
	s.timeline.SetPlayheadQuiet(nextTimelinePos)

	nextPath, pathOK := s.effectiveAssetPath(nextClip.AssetID)
	if !pathOK {
		s.playing = false
		if s.active != nil {
			s.active.player.Pause()
		}
		return
	}

	// Same source file: reuse active player without closing/reopening.
	if s.active != nil && s.active.path == nextPath {
		s.active.clipID = nextClip.ID
		s.active.assetID = nextClip.AssetID
		if !prevEnded && absDuration(prevSrcPos-nextSourcePos) <= previewSameFileContiguousEps {
			if !s.active.player.Playing() {
				s.active.player.Play()
			}
			return
		}
		s.seekSlotLocked(s.active, nextSourcePos)
		if !s.active.hasPendingSeek {
			s.active.player.Play()
		}
		return
	}

	// Pre-warmed standby matches next clip: promote instantaneously.
	if s.standby != nil && s.standby.path == nextPath {
		s.closeActiveLocked()
		s.active = s.standby
		s.standby = nil
		s.active.clipID = nextClip.ID
		s.active.assetID = nextClip.AssetID
		s.active.player.SetVolume(s.effectiveVolumeLocked())
		s.active.player.SetRate(s.rate)
		if s.active.seekApplied && absDuration(s.active.pendingSeek-nextSourcePos) <= previewStandbySeekTolerance {
			s.active.hasPendingSeek = false
			s.active.player.Play()
			return
		}
		s.seekSlotLocked(s.active, nextSourcePos)
		if !s.active.hasPendingSeek {
			s.active.player.Play()
		}
		return
	}

	// Fallback: open next clip player fresh.
	s.closeStandbyLocked()
	s.closeActiveLocked()
	slot, ok := s.openSlotLocked(nextPath, nextClip.ID, nextClip.AssetID)
	if !ok {
		s.playing = false
		return
	}
	s.active = slot
	s.seekSlotLocked(s.active, nextSourcePos)
	if !s.active.hasPendingSeek {
		s.active.player.Play()
	}
}

func (s *PreviewState) prewarmStandbyLocked(nextClip timeline.Clip, activePath string, remaining time.Duration) {
	lead := time.Duration(float64(previewPrewarmLead) * max(s.rate, 1.0))
	if remaining > lead {
		return
	}
	nextPath, ok := s.effectiveAssetPath(nextClip.AssetID)
	if !ok || nextPath == activePath {
		return
	}
	if s.standby != nil && (s.standby.path != nextPath || s.standby.clipID != nextClip.ID) {
		s.closeStandbyLocked()
	}
	if s.standby == nil {
		slot, opened := s.openSlotLocked(nextPath, nextClip.ID, nextClip.AssetID)
		if !opened {
			return
		}
		slot.pendingSeek = nextClip.SourceIn
		slot.hasPendingSeek = true
		slot.seekApplied = false
		s.standby = slot
	}
	if !s.standby.seekApplied && (s.standby.player.Ready() || s.standby.player.Duration() > 0) {
		s.standby.player.Seek(nextClip.SourceIn)
		s.standby.pendingSeek = nextClip.SourceIn
		s.standby.hasPendingSeek = false
		s.standby.seekApplied = true
	}
}

func (s *PreviewState) syncTrackToTimeLocked(t time.Duration) {
	if s.timeline == nil {
		return
	}
	clamped := s.timeline.SetPlayheadQuiet(t)
	loc, ok := s.timeline.MapTimelineToClip(clamped)
	if !ok {
		s.closeStandbyLocked()
		s.closeActiveLocked()
		return
	}
	effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	if !pathOK {
		s.closeStandbyLocked()
		s.closeActiveLocked()
		return
	}
	s.syncTrackToLocationLocked(loc, effPath)
}

func (s *PreviewState) syncTrackToLocationLocked(loc timeline.ClipLocation, effPath string) {
	if s.active != nil && s.active.path == effPath {
		s.active.clipID = loc.Clip.ID
		s.active.assetID = loc.Clip.AssetID
		s.seekSlotLocked(s.active, loc.SourceTime)
		return
	}

	if s.standby != nil && s.standby.path == effPath {
		s.closeActiveLocked()
		s.active = s.standby
		s.standby = nil
		s.active.clipID = loc.Clip.ID
		s.active.assetID = loc.Clip.AssetID
		s.active.player.SetVolume(s.effectiveVolumeLocked())
		s.active.player.SetRate(s.rate)
		s.seekSlotLocked(s.active, loc.SourceTime)
		return
	}

	s.closeActiveLocked()
	slot, ok := s.openSlotLocked(effPath, loc.Clip.ID, loc.Clip.AssetID)
	if !ok {
		return
	}
	s.active = slot
	s.seekSlotLocked(s.active, loc.SourceTime)
}

func (s *PreviewState) syncAssetToTimeLocked(t time.Duration) {
	if s.assetID == "" {
		s.closeActiveLocked()
		return
	}
	effPath, ok := s.effectiveAssetPath(s.assetID)
	if !ok {
		s.closeActiveLocked()
		return
	}
	if s.active != nil && s.active.path == effPath {
		s.active.assetID = s.assetID
		s.active.clipID = ""
		s.seekSlotLocked(s.active, t)
		return
	}
	s.closeActiveLocked()
	slot, opened := s.openSlotLocked(effPath, "", s.assetID)
	if !opened {
		return
	}
	s.active = slot
	s.seekSlotLocked(s.active, t)
}

func (s *PreviewState) syncTrimPreviewLocked(assetID string, sourceTime time.Duration) {
	effPath, ok := s.effectiveAssetPath(assetID)
	if !ok {
		s.closeActiveLocked()
		return
	}
	if s.active != nil && s.active.path == effPath {
		s.active.assetID = assetID
		s.active.clipID = ""
		s.seekSlotLocked(s.active, sourceTime)
		return
	}
	s.closeActiveLocked()
	slot, opened := s.openSlotLocked(effPath, "", assetID)
	if !opened {
		return
	}
	s.active = slot
	s.seekSlotLocked(s.active, sourceTime)
}

func (s *PreviewState) openSlotLocked(path, clipID, assetID string) (*playerSlot, bool) {
	p, err := s.opener(path)
	if err != nil {
		s.recordPlaybackErrorLocked(path, err)
		return nil, false
	}
	p.Pause()
	p.SetVolume(s.effectiveVolumeLocked())
	p.SetRate(s.rate)
	return &playerSlot{
		path:    path,
		clipID:  clipID,
		assetID: assetID,
		player:  p,
	}, true
}

func (s *PreviewState) seekSlotLocked(slot *playerSlot, target time.Duration) {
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

func (s *PreviewState) flushPendingSeekLocked(slot *playerSlot) bool {
	if slot == nil || !slot.hasPendingSeek {
		return true
	}
	if !slot.player.Ready() && slot.player.Duration() <= 0 {
		return false
	}
	slot.player.Seek(slot.pendingSeek)
	slot.player.SetRate(s.rate)
	slot.hasPendingSeek = false
	slot.seekApplied = true
	return true
}

func (s *PreviewState) pauseLocked() {
	s.playing = false
	if s.active != nil {
		s.active.player.Pause()
	}
}

func (s *PreviewState) closeActiveLocked() {
	if s.active != nil {
		s.active.player.Pause()
		s.active.player.Close()
		s.active = nil
	}
}

func (s *PreviewState) closeStandbyLocked() {
	if s.standby != nil {
		s.standby.player.Pause()
		s.standby.player.Close()
		s.standby = nil
	}
}

func (s *PreviewState) applyVolumeLocked() {
	vol := s.effectiveVolumeLocked()
	if s.active != nil {
		s.active.player.SetVolume(vol)
	}
	if s.standby != nil {
		s.standby.player.SetVolume(vol)
	}
}

func (s *PreviewState) effectiveVolumeLocked() float64 {
	if s.muted {
		return 0
	}
	return s.volume
}

func (s *PreviewState) effectiveAssetPath(assetID string) (string, bool) {
	if s.pool == nil || assetID == "" {
		return "", false
	}
	a, ok := s.pool.AssetByID(assetID)
	if !ok || !assetEligibleForTimeline(a) {
		return "", false
	}
	eff := a.EffectivePath()
	if eff == "" {
		return "", false
	}
	return eff, true
}

func (s *PreviewState) assetDurationLocked(assetID string) time.Duration {
	if s.pool == nil || assetID == "" {
		return 0
	}
	a, ok := s.pool.AssetByID(assetID)
	if !ok || !assetEligibleForTimeline(a) {
		return 0
	}
	return a.Probe.Duration
}

func (s *PreviewState) assetFPSLocked(assetID string) float64 {
	if s.pool == nil || assetID == "" {
		return 0
	}
	a, ok := s.pool.AssetByID(assetID)
	if !ok {
		return 0
	}
	return media.EffectiveFPS(a.Probe)
}

func (s *PreviewState) canUseScrubWorkerLocked(effPath string) bool {
	if s.scrubWorker == nil || effPath == "" {
		return false
	}
	return !s.scrubFailedPaths[media.NormalizePathKey(effPath)]
}

func (s *PreviewState) scheduleScrubFastLocked(effPath string, srcTime time.Duration, now time.Time) {
	srcTime = max(srcTime, 0)
	s.playerSyncDirty = true
	s.scrubWorker.Request(effPath, srcTime, media.ScrubFast)
	s.scrubSettlePending = true
	s.scrubSettleAt = now.Add(previewScrubSettleDelay)
	s.scrubSettlePath = effPath
	s.scrubSettleTarget = srcTime
}

func (s *PreviewState) requestTrackScrubFastLocked(t time.Duration, now time.Time) bool {
	if s.timeline == nil {
		return false
	}
	clamped := s.timeline.SetPlayheadQuiet(t)
	loc, ok := s.timeline.MapTimelineToClip(clamped)
	if !ok {
		return false
	}
	effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	if !pathOK || !s.canUseScrubWorkerLocked(effPath) {
		return false
	}
	s.scheduleScrubFastLocked(effPath, loc.SourceTime, now)
	return true
}

func (s *PreviewState) requestTrackScrubExactLocked(t time.Duration) bool {
	if s.timeline == nil {
		return false
	}
	clamped := s.timeline.SetPlayheadQuiet(t)
	loc, ok := s.timeline.MapTimelineToClip(clamped)
	if !ok {
		return false
	}
	effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	if !pathOK || !s.canUseScrubWorkerLocked(effPath) {
		return false
	}
	s.scrubSettlePending = false
	s.playerSyncDirty = true
	s.scrubWorker.Request(effPath, max(loc.SourceTime, 0), media.ScrubExact)
	return true
}

func (s *PreviewState) requestAssetScrubFastLocked(t time.Duration, now time.Time) bool {
	effPath, ok := s.effectiveAssetPath(s.assetID)
	if !ok || !s.canUseScrubWorkerLocked(effPath) {
		return false
	}
	s.scheduleScrubFastLocked(effPath, t, now)
	return true
}

func (s *PreviewState) requestAssetScrubExactLocked(t time.Duration) bool {
	effPath, ok := s.effectiveAssetPath(s.assetID)
	if !ok || !s.canUseScrubWorkerLocked(effPath) {
		return false
	}
	s.scrubSettlePending = false
	s.playerSyncDirty = true
	s.scrubWorker.Request(effPath, max(t, 0), media.ScrubExact)
	return true
}

func (s *PreviewState) requestTrimScrubFastLocked(assetID string, sourceTime time.Duration, now time.Time) bool {
	effPath, ok := s.effectiveAssetPath(assetID)
	if !ok || !s.canUseScrubWorkerLocked(effPath) {
		return false
	}
	s.scheduleScrubFastLocked(effPath, sourceTime, now)
	return true
}

func (s *PreviewState) cancelScrubLocked() {
	s.scrubSettlePending = false
	if s.scrubWorker != nil {
		s.scrubWorker.Cancel()
	}
	if s.hasPendingScrubFrame {
		if s.scrubWorker != nil {
			s.scrubWorker.Recycle(s.pendingScrubFrame.Backing())
		}
		s.pendingScrubFrame = media.ScrubFrame{}
		s.hasPendingScrubFrame = false
	}
}

func (s *PreviewState) clearScrubDisplayLocked() {
	s.cancelScrubLocked()
	s.showingScrubFrame = false
}

func (s *PreviewState) preparePlayerFallbackLocked() {
	s.clearScrubDisplayLocked()
	s.playerSyncDirty = false
}

func (s *PreviewState) stopAudioScrubLocked() {
	if s.audioWorker != nil {
		s.audioWorker.Stop()
	}
}

func (s *PreviewState) requestTrackAudioScrubLocked(t time.Duration) {
	if s.audioWorker == nil || s.timeline == nil {
		return
	}
	vol := s.effectiveVolumeLocked()
	if vol <= 0 {
		s.audioWorker.Stop()
		return
	}
	clamped := min(max(t, 0), s.timeline.TotalDuration())
	loc, ok := s.timeline.MapTimelineToClip(clamped)
	if !ok {
		s.audioWorker.Stop()
		return
	}
	effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	if !pathOK {
		s.audioWorker.Stop()
		return
	}
	s.audioWorker.Request(effPath, max(loc.SourceTime, 0), vol)
}

func (s *PreviewState) requestAssetAudioScrubLocked(t time.Duration) {
	if s.audioWorker == nil {
		return
	}
	vol := s.effectiveVolumeLocked()
	if vol <= 0 {
		s.audioWorker.Stop()
		return
	}
	effPath, ok := s.effectiveAssetPath(s.assetID)
	if !ok {
		s.audioWorker.Stop()
		return
	}
	s.audioWorker.Request(effPath, max(t, 0), vol)
}

func (s *PreviewState) onScrubFrameReady(frame media.ScrubFrame, gen uint64) {
	s.mu.Lock()
	if s.closed || (s.playing && !s.scrubbing && !s.assetScrubbing && !s.fastForwardActive) || s.scrubWorker == nil || gen != s.scrubWorker.Generation() {
		worker := s.scrubWorker
		s.mu.Unlock()
		if worker != nil {
			worker.Recycle(frame.Backing())
		}
		return
	}
	s.ffDecodeInFlight = false
	if s.hasPendingScrubFrame {
		s.scrubWorker.Recycle(s.pendingScrubFrame.Backing())
	}
	s.pendingScrubFrame = frame
	s.hasPendingScrubFrame = true
	s.showingScrubFrame = true
	s.mu.Unlock()
	s.invalidate()
}

func (s *PreviewState) onScrubFrameError(path string, gen uint64, err error) {
	s.mu.Lock()
	if s.closed || s.scrubWorker == nil || gen != s.scrubWorker.Generation() {
		s.mu.Unlock()
		return
	}
	s.scrubFailedPaths[media.NormalizePathKey(path)] = true
	s.scrubSettlePending = false
	s.ffDecodeInFlight = false
	s.showingScrubFrame = false
	s.playerSyncDirty = false
	wasFastForward := s.fastForwardActive
	if wasFastForward {
		s.clearFastForwardLocked()
	}
	applog.Warn("fast scrub decoder fell back to media engine", "path", path, "err", err)
	if !s.playing || wasFastForward {
		switch {
		case s.trimPreviewActive && s.trimAssetID != "":
			s.syncTrimPreviewLocked(s.trimAssetID, s.trimSourceTime)
		case s.mode == PreviewModeAsset:
			s.syncAssetToTimeLocked(s.assetPos)
		case s.timeline != nil:
			s.syncTrackToTimeLocked(s.timeline.Playhead())
		}
		if s.playing && wasFastForward && s.active != nil && !s.active.hasPendingSeek {
			s.active.player.Play()
		}
	}
	s.mu.Unlock()
	s.invalidate()
}

// consumeScrubBitmap updates the reusable GPU YUV bitmap on the UI main thread and returns it
// whenever a fast-scrub frame should be displayed instead of the Media Engine video surface.
func (s *PreviewState) consumeScrubBitmap() *mygoui.Bitmap {
	s.mu.Lock()
	showing := s.showingScrubFrame
	hasPending := s.hasPendingScrubFrame
	pending := s.pendingScrubFrame
	if hasPending {
		s.hasPendingScrubFrame = false
		s.pendingScrubFrame = media.ScrubFrame{}
	}
	worker := s.scrubWorker
	s.mu.Unlock()

	if hasPending {
		if showing && pending.Width > 0 && pending.Height > 0 && len(pending.Y) > 0 && len(pending.UV) > 0 {
			if s.scrubBitmap == nil {
				s.scrubBitmap = mygoui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 2, 2)))
			}
			s.scrubBitmap.UpdateYUV(&mygoui.YUVImage{
				Format:    mygoui.NV12,
				Width:     pending.Width,
				Height:    pending.Height,
				Planes:    [3][]byte{pending.Y, pending.UV},
				Strides:   [3]int{pending.YStride, pending.UVStride},
				Matrix:    scrubColorMatrixToMyGo(pending.Matrix),
				FullRange: pending.FullRange,
			})
			s.scrubBitmapReady = true
			retired := s.scrubPrevBuf
			s.scrubPrevBuf = s.scrubCurBuf
			s.scrubCurBuf = pending.Backing()
			if len(retired) > 0 && worker != nil {
				worker.Recycle(retired)
			}
		} else if worker != nil {
			worker.Recycle(pending.Backing())
		}
	}

	if !showing || !s.scrubBitmapReady {
		return nil
	}
	return s.scrubBitmap
}

// ShowingScrubFrame reports whether the preview stage is currently presenting a fast-scrub YUV frame.
func (s *PreviewState) ShowingScrubFrame() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.showingScrubFrame
}

func (s *PreviewState) activeVideoSnapshot() (vp *mygoui.VideoPlayer, ready bool, playing bool, fastForward bool, playErr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	playing = s.playing
	fastForward = s.fastForwardActive
	playErr = s.playErr
	if s.active == nil {
		return nil, false, playing, fastForward, playErr
	}
	ready = s.active.player.Ready()
	if err := s.active.player.Err(); err != nil && playErr == "" {
		playErr = err.Error()
	}
	vp = s.active.player.VideoPlayer()
	return vp, ready, playing, fastForward, playErr
}
func (s *PreviewState) recordPlaybackErrorLocked(path string, err error) {
	if err == nil {
		return
	}
	msg := err.Error()
	s.playErr = msg
	dedupKey := path + "|" + msg
	if s.lastLoggedErr != dedupKey {
		s.lastLoggedErr = dedupKey
		applog.Error("preview playback failed", "path", path, "err", err)
	}
}

func (s *PreviewState) invalidate() {
	if s.onInvalidate != nil {
		s.onInvalidate()
	}
}

func (s *PreviewState) playbackNotifyLocked() func() {
	if s.closed || s.suppressStateNotify {
		return nil
	}
	return s.onPlaybackStateChanged
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
