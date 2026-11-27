//go:build !windows || (!amd64 && !arm64)

package media

type unsupportedScrubDecoder struct{}

// NewScrubDecoder returns an unsupported ScrubDecoder stub on non-Windows platforms.
func NewScrubDecoder() ScrubDecoder {
	return unsupportedScrubDecoder{}
}

func (unsupportedScrubDecoder) DecodeFrame(ScrubDecodeRequest) (ScrubFrame, error) {
	return ScrubFrame{}, ErrScrubUnsupported
}
func (unsupportedScrubDecoder) Evict(string) {}
func (unsupportedScrubDecoder) Close()       {}
