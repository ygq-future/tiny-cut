package ui

import (
	"context"
	"fmt"
	"sync"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/media"
)

const monoFontFamily = "Cascadia Mono"

// FFmpegSetupConfig configures callbacks and target paths for FFmpegSetupState.
type FFmpegSetupConfig struct {
	BinDir   string
	Discover func() media.Binaries
	Download func(ctx context.Context, onProgress func(media.DownloadProgress)) error
	OpenDir  func(dir string) error
	OnReady  func(bins media.Binaries)
}

// FFmpegSetupState manages the state of the missing-FFmpeg setup overlay.
type FFmpegSetupState struct {
	cfg FFmpegSetupConfig

	mu          sync.Mutex
	bins        media.Binaries
	downloading bool
	progress    media.DownloadProgress
	cancelFn    context.CancelFunc
	errMsg      string
	statusMsg   string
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
		s.errMsg = ""
		s.statusMsg = ""
	} else {
		s.errMsg = ""
		s.statusMsg = "仍未检测到完整的 ffmpeg.exe 与 ffprobe.exe"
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
	s.errMsg = ""
	s.statusMsg = ""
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
			s.errMsg = media.FormatUserError(err)
			s.mu.Unlock()
			services.Invalidate()
			return
		}
		s.mu.Unlock()

		if !s.Redetect(services) {
			s.mu.Lock()
			s.errMsg = "下载完成但未能验证 ffmpeg.exe 与 ffprobe.exe，请检查 bin 目录"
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

// RenderFFmpegSetup renders the minimal missing-FFmpeg setup overlay.
func RenderFFmpegSetup(c *mygoui.Context, s *FFmpegSetupState) {
	theme := c.Theme()
	services := c.Services()

	s.mu.Lock()
	bins := s.bins
	downloading := s.downloading
	progress := s.progress
	errMsg := s.errMsg
	statusMsg := s.statusMsg
	s.mu.Unlock()

	mygoui.Column(c).Fill().Center().Padding(24).Children(func() {
		mygoui.Column(c).
			MaxWidth(480).
			FillWidth().
			Padding(24).
			Gap(16).
			Background(theme.Surface).
			Border(1, theme.Border).
			Radius(12).
			Children(func() {
				// Header
				mygoui.Column(c).Gap(6).Children(func() {
					mygoui.Text(c, "需要 FFmpeg 媒体引擎").FontSize(18).FontWeight(600).TextColor(theme.Text)
					mygoui.Text(c, missingSummary(bins)).FontSize(13).TextColor(theme.TextMuted)
				})

				// Primary action or active progress
				if downloading {
					mygoui.Column(c).Gap(10).Children(func() {
						frac := progressFraction(progress)
						mygoui.Progress(c, frac).FillWidth().Height(8)

						mygoui.Row(c).FillWidth().Gap(8).Children(func() {
							mygoui.Text(c, formatProgressLabel(progress)).
								Font(monoFontFamily).
								FontFeatures("tnum").
								FontSize(12).
								TextColor(theme.TextMuted).
								Grow(1)
							if mygoui.Button(c, "取消下载").Clicked() {
								s.CancelDownload()
							}
						})
					})
				} else if mygoui.Button(c, "一键下载 FFmpeg").
					FillWidth().
					Background(theme.Accent).
					TextColor(theme.AccentText).
					Clicked() {
					s.StartDownload(services)
				}

				// Error or status feedback
				if errMsg != "" {
					mygoui.Text(c, errMsg).FontSize(12).TextColor(theme.Danger)
				} else if statusMsg != "" {
					mygoui.Text(c, statusMsg).FontSize(12).TextColor(theme.TextMuted)
				}

				// Offline / manual fallback actions
				mygoui.Column(c).
					Gap(8).
					Padding(12, 0, 0, 0).
					BorderWidth(1, 0, 0, 0).
					BorderColor(theme.Border).
					Children(func() {
						mygoui.Text(c, "离线或手动安装").FontSize(12).TextColor(theme.TextMuted)
						mygoui.Row(c).FillWidth().Gap(8).Children(func() {
							if mygoui.Button(c, "复制 winget 命令").Disabled(downloading).Clicked() {
								services.WriteClipboard(media.WingetInstallCommand)
								s.mu.Lock()
								s.errMsg = ""
								s.statusMsg = "已复制: " + media.WingetInstallCommand
								s.mu.Unlock()
							}
							if mygoui.Button(c, "打开 bin 目录").Disabled(downloading).Clicked() {
								if s.cfg.OpenDir != nil {
									if err := s.cfg.OpenDir(s.cfg.BinDir); err != nil {
										s.mu.Lock()
										s.errMsg = "无法打开目录：" + err.Error()
										s.mu.Unlock()
									}
								}
							}
							if mygoui.Button(c, "重新检测").Disabled(downloading).Clicked() {
								s.Redetect(services)
							}
						})
					})
			})
	})
}

func missingSummary(bins media.Binaries) string {
	switch {
	case bins.FFmpeg == "" && bins.FFprobe == "":
		return "未检测到 ffmpeg.exe 与 ffprobe.exe，可一键下载官方精简版至应用目录。"
	case bins.FFmpeg == "":
		return "未检测到 ffmpeg.exe，可一键下载官方精简版至应用目录。"
	case bins.FFprobe == "":
		return "未检测到 ffprobe.exe，可一键下载官方精简版至应用目录。"
	default:
		return "媒体引擎已就绪。"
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

func formatProgressLabel(p media.DownloadProgress) string {
	if p.Stage == media.StageExtracting {
		return "正在解压 ffmpeg.exe 与 ffprobe.exe..."
	}
	pct := p.Percent()
	speedMB := p.BytesPerSec / (1024 * 1024)
	if pct >= 0 {
		return fmt.Sprintf("下载中 %5.1f%% · %.2f MB/s", pct, speedMB)
	}
	downloadedMB := float64(p.Downloaded) / (1024 * 1024)
	return fmt.Sprintf("下载中 %.1f MB · %.2f MB/s", downloadedMB, speedMB)
}
