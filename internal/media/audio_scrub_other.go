//go:build !windows || (!amd64 && !arm64)

package media

type unsupportedAudioScrubber struct{}

// NewAudioScrubber returns an unsupported AudioScrubber stub on non-Windows platforms.
func NewAudioScrubber() AudioScrubber {
	return unsupportedAudioScrubber{}
}

func (unsupportedAudioScrubber) ScrubAudio(AudioScrubRequest) error { return ErrAudioScrubUnsupported }
func (unsupportedAudioScrubber) Stop()                              {}
func (unsupportedAudioScrubber) Evict(string)                       {}
func (unsupportedAudioScrubber) Close()                             {}
