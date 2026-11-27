package media

import (
	"errors"
	"time"
)

var (
	// ErrAudioScrubCanceled is returned when an in-flight audio scrub grain is preempted.
	ErrAudioScrubCanceled = errors.New("audio scrub canceled")
	// ErrAudioScrubUnsupported is returned on platforms without native audio scrub support.
	ErrAudioScrubUnsupported = errors.New("native audio scrubber unavailable")
	// ErrAudioScrubNoStream indicates the target media file does not contain an audio stream.
	ErrAudioScrubNoStream = errors.New("media file has no audio stream")
)

// AudioScrubRequest configures playback of a short audio scrub grain at Target.
type AudioScrubRequest struct {
	Path         string
	Target       time.Duration
	Volume       float64
	ShouldCancel func() bool
}

// AudioScrubber decodes and plays brief audio grains during timeline/asset scrubbing.
// Implementations are driven sequentially from a single worker goroutine.
type AudioScrubber interface {
	ScrubAudio(req AudioScrubRequest) error
	Stop()
	Evict(path string)
	Close()
}
