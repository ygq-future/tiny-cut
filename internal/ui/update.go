package ui

import (
	"context"
	"errors"
	"strings"
	"sync"

	"tiny-cut/internal/applog"
	"tiny-cut/internal/i18n"
	"tiny-cut/internal/updater"
)

// UpdateStatus tracks the lifecycle of checking, downloading, verifying, and applying an app update.
type UpdateStatus uint8

const (
	UpdateIdle UpdateStatus = iota
	UpdateChecking
	UpdateUpToDate
	UpdateAvailable
	UpdateDownloading
	UpdateVerifying
	UpdateApplying
	UpdateError
)

// UpdateConfig configures an UpdateState controller.
type UpdateConfig struct {
	CurrentVersion  string
	CheckFunc       func(ctx context.Context) (updater.CheckResult, error)
	StageFunc       func(ctx context.Context, rel updater.ReleaseInfo, onProgress func(updater.DownloadProgress)) (string, error)
	ApplyFunc       func(stagedPath string) error
	CanApply        func() bool
	OnBeforeRestart func()
	OnRestartExit   func()
	OnInvalidate    func()
}

// UpdateSnapshot is an immutable snapshot of UpdateState for UI rendering and tests.
type UpdateSnapshot struct {
	Status        UpdateStatus
	Release       updater.ReleaseInfo
	Progress      updater.DownloadProgress
	ErrMsg        localizedMsg
	BannerVisible bool
}

// UpdateState manages background update checks, staged downloads, and restart handoff.
type UpdateState struct {
	cfg        UpdateConfig
	rootCtx    context.Context
	rootCancel context.CancelFunc
	wg         sync.WaitGroup

	mu            sync.Mutex
	closed        bool
	status        UpdateStatus
	release       updater.ReleaseInfo
	progress      updater.DownloadProgress
	errMsg        localizedMsg
	bannerVisible bool
	dismissedTag  string
	installCancel context.CancelFunc
}

// NewUpdateState creates an UpdateState controller.
func NewUpdateState(cfg UpdateConfig) *UpdateState {
	rootCtx, rootCancel := context.WithCancel(context.Background())
	return &UpdateState{
		cfg:        cfg,
		rootCtx:    rootCtx,
		rootCancel: rootCancel,
	}
}

// Snapshot returns an immutable copy of the current update state.
func (s *UpdateState) Snapshot() UpdateSnapshot {
	if s == nil {
		return UpdateSnapshot{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return UpdateSnapshot{
		Status:        s.status,
		Release:       s.release,
		Progress:      s.progress,
		ErrMsg:        s.errMsg,
		BannerVisible: s.bannerVisible,
	}
}

// HasAvailableUpdate reports whether a newer release has been discovered or is being installed.
func (s *UpdateState) HasAvailableUpdate() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch s.status {
	case UpdateAvailable, UpdateDownloading, UpdateVerifying, UpdateApplying:
		return true
	case UpdateError:
		return s.release.Version != ""
	default:
		return false
	}
}

// BannerVisible reports whether the non-intrusive top update notification banner should be displayed.
func (s *UpdateState) BannerVisible() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bannerVisible
}

// DismissBanner hides the top update banner for the currently discovered release tag.
func (s *UpdateState) DismissBanner() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.bannerVisible = false
	if s.release.TagName != "" {
		s.dismissedTag = s.release.TagName
	}
	s.mu.Unlock()
	s.invalidate()
}

// CheckAsync triggers a GitHub Release check in the background.
// When manual is false (silent startup check), errors or missing releases stay silent (UpdateIdle).
func (s *UpdateState) CheckAsync(manual bool) {
	if s == nil || s.cfg.CheckFunc == nil {
		return
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	switch s.status {
	case UpdateChecking, UpdateDownloading, UpdateVerifying, UpdateApplying:
		s.mu.Unlock()
		return
	}
	if manual {
		s.status = UpdateChecking
		s.errMsg = localizedMsg{}
	}
	s.wg.Add(1)
	s.mu.Unlock()

	if manual {
		s.invalidate()
	}

	go func() {
		defer s.wg.Done()
		defer applog.Recover("ui.update_check")

		res, err := s.cfg.CheckFunc(s.rootCtx)
		if s.rootCtx.Err() != nil {
			return
		}

		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		if err != nil {
			if manual {
				applog.Warn("manual update check failed", "err", err)
				s.status = UpdateError
				s.errMsg = classifyUpdateError(err)
			} else {
				applog.Warn("silent update check failed", "err", err)
				if s.status == UpdateChecking {
					s.status = UpdateIdle
				}
			}
			s.mu.Unlock()
			if manual {
				s.invalidate()
			}
			return
		}

		if res.UpdateAvailable {
			applog.Info("new update available", "current", s.cfg.CurrentVersion, "latest", res.LatestVersion, "asset", res.Release.AssetName)
			s.status = UpdateAvailable
			s.release = res.Release
			s.errMsg = localizedMsg{}
			if s.dismissedTag == "" || s.dismissedTag != res.Release.TagName {
				s.bannerVisible = true
			}
		} else {
			if manual {
				s.status = UpdateUpToDate
			} else {
				s.status = UpdateIdle
			}
			s.release = res.Release
			s.errMsg = localizedMsg{}
			s.bannerVisible = false
		}
		s.mu.Unlock()
		s.invalidate()
	}()
}

// StartInstall downloads, verifies, and applies the currently available release, then requests restart exit.
func (s *UpdateState) StartInstall() {
	if s == nil || s.cfg.StageFunc == nil || s.cfg.ApplyFunc == nil {
		return
	}
	if s.cfg.CanApply != nil && !s.cfg.CanApply() {
		s.mu.Lock()
		s.status = UpdateError
		s.errMsg = localizedMsg{key: i18n.KeyUpdateErrExportRunning}
		s.mu.Unlock()
		s.invalidate()
		return
	}

	s.mu.Lock()
	if s.closed || s.release.AssetURL == "" {
		s.mu.Unlock()
		return
	}
	switch s.status {
	case UpdateDownloading, UpdateVerifying, UpdateApplying:
		s.mu.Unlock()
		return
	}
	rel := s.release
	ctx, cancel := context.WithCancel(s.rootCtx)
	s.installCancel = cancel
	s.status = UpdateDownloading
	s.errMsg = localizedMsg{}
	s.progress = updater.DownloadProgress{
		Stage: updater.StageDownloading,
		Total: rel.AssetSize,
	}
	s.wg.Add(1)
	s.mu.Unlock()

	s.invalidate()

	go func() {
		defer s.wg.Done()
		defer cancel()
		defer applog.Recover("ui.update_install")

		applog.Info("starting self-update download", "version", rel.Version, "asset", rel.AssetName)
		stagedPath, err := s.cfg.StageFunc(ctx, rel, func(p updater.DownloadProgress) {
			s.mu.Lock()
			if !s.closed {
				s.progress = p
				if p.Stage == updater.StageVerifying {
					s.status = UpdateVerifying
				} else {
					s.status = UpdateDownloading
				}
			}
			s.mu.Unlock()
			s.invalidate()
		})
		if err != nil {
			s.mu.Lock()
			s.installCancel = nil
			if errors.Is(err, context.Canceled) {
				applog.Info("self-update download canceled")
				s.status = UpdateAvailable
				s.errMsg = localizedMsg{}
			} else {
				applog.Error("self-update stage failed", "version", rel.Version, "err", err)
				s.status = UpdateError
				s.errMsg = classifyUpdateError(err)
			}
			s.mu.Unlock()
			s.invalidate()
			return
		}

		if s.cfg.CanApply != nil && !s.cfg.CanApply() {
			s.mu.Lock()
			s.installCancel = nil
			s.status = UpdateError
			s.errMsg = localizedMsg{key: i18n.KeyUpdateErrExportRunning}
			s.mu.Unlock()
			s.invalidate()
			return
		}

		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		s.status = UpdateApplying
		s.progress = updater.DownloadProgress{Stage: updater.StageApplying}
		s.mu.Unlock()
		s.invalidate()

		if s.cfg.OnBeforeRestart != nil {
			s.cfg.OnBeforeRestart()
		}

		if err := s.cfg.ApplyFunc(stagedPath); err != nil {
			applog.Error("self-update apply failed", "version", rel.Version, "err", err)
			s.mu.Lock()
			s.installCancel = nil
			s.status = UpdateError
			s.errMsg = classifyUpdateError(err)
			s.mu.Unlock()
			s.invalidate()
			return
		}

		applog.Info("self-update applied, exiting for relaunch", "version", rel.Version)
		applog.Sync()

		s.mu.Lock()
		s.installCancel = nil
		s.mu.Unlock()

		if s.cfg.OnRestartExit != nil {
			s.cfg.OnRestartExit()
		}
	}()
}

// CancelInstall aborts an in-flight update download.
func (s *UpdateState) CancelInstall() {
	if s == nil {
		return
	}
	s.mu.Lock()
	cancel := s.installCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Close cancels any background check/download and waits for worker goroutines to exit.
func (s *UpdateState) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	cancel := s.installCancel
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	s.rootCancel()
	s.wg.Wait()
}

func (s *UpdateState) invalidate() {
	if s.cfg.OnInvalidate != nil {
		s.cfg.OnInvalidate()
	}
}

func classifyUpdateError(err error) localizedMsg {
	switch {
	case errors.Is(err, updater.ErrNoRelease):
		return localizedMsg{key: i18n.KeyUpdateErrNoRelease}
	case errors.Is(err, updater.ErrRateLimited):
		return localizedMsg{key: i18n.KeyUpdateErrRateLimited}
	case errors.Is(err, updater.ErrPermissionDenied):
		return localizedMsg{key: i18n.KeyUpdateErrPermission}
	case errors.Is(err, updater.ErrChecksumMismatch), errors.Is(err, updater.ErrInvalidBinary), errors.Is(err, updater.ErrVersionMismatch):
		return localizedMsg{key: i18n.KeyUpdateErrVerify}
	default:
		return localizedMsg{key: i18n.KeyUpdateErrGeneric, args: []any{err.Error()}}
	}
}

func updateReleasePageURL(rel updater.ReleaseInfo, repoURL string) string {
	if strings.TrimSpace(rel.HTMLURL) != "" {
		return rel.HTMLURL
	}
	if strings.TrimSpace(repoURL) != "" {
		return strings.TrimRight(repoURL, "/") + "/releases"
	}
	return ""
}

func updateManualDownloadURL(rel updater.ReleaseInfo, repoURL string) string {
	if strings.TrimSpace(rel.AssetURL) != "" {
		return rel.AssetURL
	}
	return updateReleasePageURL(rel, repoURL)
}
