package ui

import (
	"context"
	"errors"
	"strings"
	"sync"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/applog"
	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/ui/components"
	"tiny-cut/internal/ui/theme"
)

// FFmpegSetupConfig configures callbacks and target paths for FFmpegSetupState.
type FFmpegSetupConfig struct {
	BinDir   string
	Discover func() media.Binaries
	Download func(ctx context.Context, onProgress func(media.DownloadProgress)) error
	OpenDir  func(dir string) error
	OnReady  func(bins media.Binaries)
}

type localizedMsg struct {
	key  i18n.Key
	args []any
}

func (m localizedMsg) empty() bool {
	return m.key == ""
}

func (m localizedMsg) render(lang i18n.Language) string {
	if m.key == "" {
		return ""
	}
	if len(m.args) == 0 {
		return i18n.T(lang, m.key)
	}
	return i18n.Tf(lang, m.key, m.args...)
}

// FFmpegSetupState manages the state of the missing-FFmpeg setup overlay.
type FFmpegSetupState struct {
	cfg FFmpegSetupConfig

	mu          sync.Mutex
	bins        media.Binaries
	downloading bool
	progress    media.DownloadProgress
	cancelFn    context.CancelFunc
	errMsg      localizedMsg
	statusMsg   localizedMsg
}

// NewFFmpegSetupState creates a new setup overlay controller with initial discovery results.
func NewFFmpegSetupState(initial media.Binaries, cfg FFmpegSetupConfig) *FFmpegSetupState {
	return &FFmpegSetupState{
		cfg:  cfg,
		bins: initial,
	}
}

// Ready reports whether both ffmpeg and ffprobe have been discovered.
func (s *FFmpegSetupState) Ready() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bins.Ready()
}

// Binaries returns the latest discovered binaries.
func (s *FFmpegSetupState) Binaries() media.Binaries {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bins
}

// Redetect re-runs binary discovery and invokes OnReady if both binaries are now available.
func (s *FFmpegSetupState) Redetect(services mygoui.Services) bool {
	if s.cfg.Discover == nil {
		return false
	}
	bins := s.cfg.Discover()

	s.mu.Lock()
	s.bins = bins
	if bins.Ready() {
		s.errMsg = localizedMsg{}
		s.statusMsg = localizedMsg{}
	} else {
		s.errMsg = localizedMsg{}
		s.statusMsg = localizedMsg{key: i18n.KeyFFmpegStillMissing}
	}
	s.mu.Unlock()

	if bins.Ready() && s.cfg.OnReady != nil {
		s.cfg.OnReady(bins)
	}
	services.Invalidate()
	return bins.Ready()
}

// StartDownload begins downloading FFmpeg essentials in the background.
func (s *FFmpegSetupState) StartDownload(services mygoui.Services) {
	if s.cfg.Download == nil {
		return
	}

	s.mu.Lock()
	if s.downloading {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.downloading = true
	s.cancelFn = cancel
	s.errMsg = localizedMsg{}
	s.statusMsg = localizedMsg{}
	s.progress = media.DownloadProgress{Stage: media.StageDownloading, Total: -1}
	s.mu.Unlock()

	services.Invalidate()

	go func() {
		err := s.cfg.Download(ctx, func(p media.DownloadProgress) {
			s.mu.Lock()
			s.progress = p
			s.mu.Unlock()
			services.Invalidate()
		})

		s.mu.Lock()
		s.downloading = false
		s.cancelFn = nil
		if err != nil {
			if errors.Is(err, context.Canceled) {
				applog.Info("ffmpeg essentials download canceled")
			} else {
				applog.Error("ffmpeg essentials download failed", "err", err)
			}
			s.errMsg = classifyDownloadError(err)
			s.mu.Unlock()
			services.Invalidate()
			return
		}
		s.mu.Unlock()

		if !s.Redetect(services) {
			applog.Error("ffmpeg essentials verification failed after download", "bin_dir", s.cfg.BinDir)
			s.mu.Lock()
			s.errMsg = localizedMsg{key: i18n.KeyFFmpegVerifyFailed}
			s.mu.Unlock()
			services.Invalidate()
		}
	}()
}

// CancelDownload cancels an active download if one is running.
func (s *FFmpegSetupState) CancelDownload() {
	s.mu.Lock()
	cancel := s.cancelFn
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// RenderFFmpegSetup renders the minimal missing-FFmpeg setup overlay using centralized theme and i18n.
func RenderFFmpegSetup(c *mygoui.Context, s *FFmpegSetupState, pal theme.Palette, lang i18n.Language) {
	services := c.Services()

	s.mu.Lock()
	bins := s.bins
	downloading := s.downloading
	progress := s.progress
	errMsg := s.errMsg
	statusMsg := s.statusMsg
	s.mu.Unlock()

	mygoui.Column(c).Fill().Center().Padding(theme.Spacing.XL).Background(pal.Background).Children(func() {
		mygoui.Column(c).
			MaxWidth(theme.Spacing.CardMaxWidth).
			FillWidth().
			Padding(theme.Spacing.XL).
			Gap(theme.Spacing.LG).
			Background(pal.Surface).
			Border(1, pal.Border).
			Radius(theme.Radius.XL).
			Children(func() {
				// Header
				mygoui.Column(c).Gap(theme.Spacing.XS).Children(func() {
					mygoui.Text(c, i18n.T(lang, i18n.KeyFFmpegTitle)).
						FontSize(theme.Typography.SizeXL).
						FontWeight(theme.Typography.WeightSemibold).
						TextColor(pal.Text)
					mygoui.Text(c, i18n.T(lang, missingSummaryKey(bins))).
						FontSize(theme.Typography.SizeBase).
						TextColor(pal.TextMuted)
				})

				// Primary action or active progress
				if downloading {
					mygoui.Column(c).Gap(theme.Spacing.SM).Children(func() {
						frac := progressFraction(progress)
						components.ProgressBar(c, pal, "ffmpeg-download-progress", frac, theme.Spacing.SM)

						mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).Children(func() {
							mygoui.Text(c, formatProgressLabel(lang, progress)).
								Font(theme.Typography.MonoFamily).
								FontFeatures(theme.Typography.TabularNums).
								FontSize(theme.Typography.SizeSM).
								TextColor(pal.TextMuted).
								Grow(1)
							if components.Button(c, pal, i18n.T(lang, i18n.KeyFFmpegCancelBtn), components.ButtonOptions{
								Variant: components.ButtonDefault,
								Size:    components.ButtonSizeSM,
							}).Clicked() {
								s.CancelDownload()
							}
						})
					})
				} else if components.Button(c, pal, i18n.T(lang, i18n.KeyFFmpegDownloadBtn), components.ButtonOptions{
					Variant:   components.ButtonPrimary,
					Size:      components.ButtonSizeMD,
					FillWidth: true,
				}).Clicked() {
					s.StartDownload(services)
				}

				// Error or status feedback
				if !errMsg.empty() {
					mygoui.Text(c, errMsg.render(lang)).
						FontSize(theme.Typography.SizeSM).
						TextColor(pal.Danger)
				} else if !statusMsg.empty() {
					mygoui.Text(c, statusMsg.render(lang)).
						FontSize(theme.Typography.SizeSM).
						TextColor(pal.TextMuted)
				}

				// Offline / manual fallback actions
				mygoui.Column(c).
					Gap(theme.Spacing.SM).
					Padding(theme.Spacing.MD, 0, 0, 0).
					BorderWidth(1, 0, 0, 0).
					BorderColor(pal.Border).
					Children(func() {
						mygoui.Text(c, i18n.T(lang, i18n.KeyFFmpegOfflineTitle)).
							FontSize(theme.Typography.SizeSM).
							TextColor(pal.TextMuted)
						mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).Children(func() {
							if components.Button(c, pal, i18n.T(lang, i18n.KeyFFmpegCopyWinget), components.ButtonOptions{
								Variant:  components.ButtonDefault,
								Size:     components.ButtonSizeSM,
								Disabled: downloading,
							}).Clicked() {
								services.WriteClipboard(media.WingetInstallCommand)
								s.mu.Lock()
								s.errMsg = localizedMsg{}
								s.statusMsg = localizedMsg{
									key:  i18n.KeyFFmpegCopiedPrefix,
									args: []any{media.WingetInstallCommand},
								}
								s.mu.Unlock()
							}
							if components.Button(c, pal, i18n.T(lang, i18n.KeyFFmpegOpenBinDir), components.ButtonOptions{
								Variant:  components.ButtonDefault,
								Size:     components.ButtonSizeSM,
								Disabled: downloading,
							}).Clicked() {
								if s.cfg.OpenDir != nil {
									if err := s.cfg.OpenDir(s.cfg.BinDir); err != nil {
										s.mu.Lock()
										s.errMsg = localizedMsg{
											key:  i18n.KeyFFmpegOpenDirFailed,
											args: []any{err.Error()},
										}
										s.mu.Unlock()
									}
								}
							}
							if components.Button(c, pal, i18n.T(lang, i18n.KeyFFmpegRedetect), components.ButtonOptions{
								Variant:  components.ButtonDefault,
								Size:     components.ButtonSizeSM,
								Disabled: downloading,
							}).Clicked() {
								s.Redetect(services)
							}
						})
					})
			})
	})
}

func missingSummaryKey(bins media.Binaries) i18n.Key {
	switch {
	case bins.FFmpeg == "" && bins.FFprobe == "":
		return i18n.KeyFFmpegMissingBoth
	case bins.FFmpeg == "":
		return i18n.KeyFFmpegMissingFFmpeg
	case bins.FFprobe == "":
		return i18n.KeyFFmpegMissingFFprobe
	default:
		return i18n.KeyFFmpegReady
	}
}

func progressFraction(p media.DownloadProgress) float64 {
	if p.Stage == media.StageExtracting {
		return -1
	}
	pct := p.Percent()
	if pct < 0 {
		return -1
	}
	return pct / 100
}

func formatProgressLabel(lang i18n.Language, p media.DownloadProgress) string {
	if p.Stage == media.StageExtracting {
		return i18n.T(lang, i18n.KeyFFmpegExtracting)
	}
	pct := p.Percent()
	speedMB := p.BytesPerSec / (1024 * 1024)
	if pct >= 0 {
		return i18n.Tf(lang, i18n.KeyFFmpegDownloadingPct, pct, speedMB)
	}
	downloadedMB := float64(p.Downloaded) / (1024 * 1024)
	return i18n.Tf(lang, i18n.KeyFFmpegDownloadingMB, downloadedMB, speedMB)
}

func classifyDownloadError(err error) localizedMsg {
	if errors.Is(err, context.Canceled) {
		return localizedMsg{key: i18n.KeyFFmpegErrCanceled}
	}
	if media.IsDownloadTimeout(err) {
		return localizedMsg{key: i18n.KeyFFmpegErrTimeout}
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "HTTP "):
		return localizedMsg{key: i18n.KeyFFmpegErrHTTP, args: []any{msg}}
	case strings.Contains(msg, "open zip archive"):
		return localizedMsg{key: i18n.KeyFFmpegErrCorruptZip}
	case strings.Contains(msg, "archive missing required binaries"):
		return localizedMsg{key: i18n.KeyFFmpegErrMissingBins}
	default:
		return localizedMsg{key: i18n.KeyFFmpegErrGeneric, args: []any{msg}}
	}
}
