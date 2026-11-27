package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/applog"
	"tiny-cut/internal/i18n"
	"tiny-cut/internal/settings"
	"tiny-cut/internal/ui/components"
	"tiny-cut/internal/ui/theme"
)

func renderSettingsModal(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
) {
	snap := s.settingsModalSnapshot()
	open := snap.open
	cur := snap.current
	bins := snap.bins
	encoder := snap.encoder
	cacheSize := snap.cacheSize
	cacheNotice := snap.cacheNotice
	saveErr := snap.saveErr

	services := c.Services()
	_, winH := c.Size()
	maxBodyH := max(winH-theme.Spacing.SettingsModalChromeReserve, theme.Spacing.SettingsModalMinBodyHeight)

	components.Modal(c, pal, &open, components.ModalOptions{
		Title:           i18n.T(lang, i18n.KeySettingsTitle),
		CloseLabel:      i18n.T(lang, i18n.KeySettingsClose),
		MaxWidth:        theme.Spacing.ModalMaxWidth,
		ScrollMaxHeight: maxBodyH,
	}, func() {
		// Group 1: Appearance
		renderSettingsSection(c, pal, i18n.T(lang, i18n.KeySettingsAppearance), func() {
			themeMode := cur.Theme
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsTheme), func() {
				if components.RadioGroup(c, pal, i18n.T(lang, i18n.KeySettingsTheme), &themeMode, []components.RadioOption[theme.Mode]{
					{Value: theme.ModeSystem, Label: i18n.T(lang, i18n.KeyThemeSystem)},
					{Value: theme.ModeDark, Label: i18n.T(lang, i18n.KeyThemeDark)},
					{Value: theme.ModeLight, Label: i18n.T(lang, i18n.KeyThemeLight)},
				}) {
					s.updateSettings(func(st *settings.Settings) { st.Theme = themeMode })
				}
			})

			langPref := cur.Language
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsLanguage), func() {
				if components.RadioGroup(c, pal, i18n.T(lang, i18n.KeySettingsLanguage), &langPref, []components.RadioOption[i18n.Language]{
					{Value: i18n.LangAuto, Label: i18n.T(lang, i18n.KeyLangAuto)},
					{Value: i18n.LangZhCN, Label: i18n.T(lang, i18n.KeyLangZhCN)},
					{Value: i18n.LangEnUS, Label: i18n.T(lang, i18n.KeyLangEnUS)},
				}) {
					s.updateSettings(func(st *settings.Settings) { st.Language = langPref })
				}
			})
		})

		// Group 2: Behavior (ordered from compact toggle to longer policy choices)
		renderSettingsSection(c, pal, i18n.T(lang, i18n.KeySettingsBehavior), func() {
			closeToTray := cur.CloseToTray
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsCloseToTray), func() {
				if components.Switch(c, pal, &closeToTray, i18n.T(lang, i18n.KeySettingsCloseToTray)).Changed() {
					s.updateSettings(func(st *settings.Settings) {
						st.CloseToTray = closeToTray
					})
				}
			})

			afterExport := cur.AfterExport
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsAfterExport), func() {
				if components.RadioGroup(c, pal, i18n.T(lang, i18n.KeySettingsAfterExport), &afterExport, []components.RadioOption[settings.AfterExportAction]{
					{Value: settings.AfterExportNone, Label: i18n.T(lang, i18n.KeyAfterExportNone)},
					{Value: settings.AfterExportReveal, Label: i18n.T(lang, i18n.KeyAfterExportReveal)},
					{Value: settings.AfterExportPlay, Label: i18n.T(lang, i18n.KeyAfterExportPlay)},
				}) {
					s.updateSettings(func(st *settings.Settings) { st.AfterExport = afterExport })
				}
			})

			exportDir := cur.DefaultExportDir
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsExportDir), func() {
				if components.RadioGroup(c, pal, i18n.T(lang, i18n.KeySettingsExportDir), &exportDir, []components.RadioOption[settings.ExportDirPolicy]{
					{Value: settings.ExportDirSource, Label: i18n.T(lang, i18n.KeyExportDirSource)},
					{Value: settings.ExportDirLast, Label: i18n.T(lang, i18n.KeyExportDirLast)},
				}) {
					s.updateSettings(func(st *settings.Settings) { st.DefaultExportDir = exportDir })
				}
			})
		})

		// Group 3: Storage & Engine (ordered from short status/toggles to long paths)
		renderSettingsSection(c, pal, i18n.T(lang, i18n.KeySettingsStorageEngine), func() {
			modeKey := i18n.KeyRunModeStandard
			if s.env.portable {
				modeKey = i18n.KeyRunModePortable
			}
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsRunMode), func() {
				mygoui.Text(c, i18n.T(lang, modeKey)).
					FontSize(theme.Typography.SizeSM).
					TextColor(pal.TextMuted)
			})

			encLabel := encoder
			if encLabel == "" {
				encLabel = i18n.T(lang, i18n.KeySettingsEncoderNone)
			}
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsEncoder), func() {
				mygoui.Text(c, encLabel).
					Font(theme.Typography.MonoFamily).
					FontSize(theme.Typography.SizeSM).
					TextColor(pal.TextMuted)
			})

			clearOnExit := cur.ClearCacheOnExit
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsClearCacheOnExit), func() {
				if components.Switch(c, pal, &clearOnExit, i18n.T(lang, i18n.KeySettingsClearCacheOnExit)).Changed() {
					s.updateSettings(func(st *settings.Settings) {
						st.ClearCacheOnExit = clearOnExit
					})
				}
			})

			statusKey := i18n.KeySettingsFFmpegMissing
			statusColor := pal.Danger
			if bins.Ready() {
				statusKey = i18n.KeySettingsFFmpegReady
				statusColor = pal.Success
			}
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsFFmpegStatus), func() {
				mygoui.Text(c, i18n.T(lang, statusKey)).
					FontSize(theme.Typography.SizeSM).
					FontWeight(theme.Typography.WeightMedium).
					TextColor(statusColor)
				if components.Button(c, pal, i18n.T(lang, i18n.KeySettingsRedetectFFmpeg), components.ButtonOptions{
					Variant: components.ButtonDefault,
					Size:    components.ButtonSizeSM,
				}).Clicked() {
					s.redetectEngine(services)
				}
			})

			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsCacheSize), func() {
				mygoui.Text(c, formatByteSize(cacheSize)).
					Font(theme.Typography.MonoFamily).
					FontFeatures(theme.Typography.TabularNums).
					FontSize(theme.Typography.SizeSM).
					TextColor(pal.TextMuted)
				if components.Button(c, pal, i18n.T(lang, i18n.KeySettingsClearCache), components.ButtonOptions{
					Variant: components.ButtonDefault,
					Size:    components.ButtonSizeSM,
				}).Clicked() {
					s.clearCache(services)
				}
			})
			if !cacheNotice.empty() {
				mygoui.Text(c, cacheNotice.render(lang)).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted)
			}

			renderSettingPathRow(
				c, pal, "settings-open-data-dir",
				i18n.T(lang, i18n.KeySettingsDataDir),
				s.env.dataRoot,
				i18n.T(lang, i18n.KeySettingsOpenDataDir),
				func() {
					if s.env.openDir != nil {
						if err := s.env.openDir(s.env.dataRoot); err != nil {
							applog.Error("open data directory failed", "dir", s.env.dataRoot, "err", err)
						}
					}
				},
			)

			if strings.TrimSpace(s.env.logsDir) != "" {
				renderSettingPathRow(
					c, pal, "settings-open-logs-dir",
					i18n.T(lang, i18n.KeySettingsLogsDir),
					s.env.logsDir,
					i18n.T(lang, i18n.KeySettingsOpenLogsDir),
					func() {
						if s.env.openDir != nil {
							if err := s.env.openDir(s.env.logsDir); err != nil {
								applog.Error("open logs directory failed", "dir", s.env.logsDir, "err", err)
							}
						}
					},
				)
			}

			if bins.FFmpeg != "" {
				renderSettingPathRow(
					c, pal, "settings-open-ffmpeg-dir",
					i18n.T(lang, i18n.KeySettingsFFmpegPath),
					bins.FFmpeg,
					i18n.T(lang, i18n.KeySettingsOpenFFmpegDir),
					func() {
						if s.env.openDir != nil {
							ffmpegDir := filepath.Dir(bins.FFmpeg)
							if err := s.env.openDir(ffmpegDir); err != nil {
								applog.Error("open ffmpeg directory failed", "dir", ffmpegDir, "err", err)
							}
						}
					},
				)
			}
		})

		// Group 4: About & Updates (short switch first, version second, bottom check/update row)
		renderSettingsSection(c, pal, i18n.T(lang, i18n.KeySettingsAboutUpdates), func() {
			autoCheck := cur.AutoCheckUpdates
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsAutoCheckUpdates), func() {
				if components.Switch(c, pal, &autoCheck, i18n.T(lang, i18n.KeySettingsAutoCheckUpdates)).Changed() {
					s.updateSettings(func(st *settings.Settings) {
						st.AutoCheckUpdates = autoCheck
					})
				}
			})

			verLabel := strings.TrimPrefix(strings.TrimSpace(s.env.appVersion), "v")
			if verLabel == "" {
				verLabel = "0.1.0"
			}
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsVersion), func() {
				mygoui.Text(c, fmt.Sprintf("%s v%s", i18n.T(lang, i18n.KeyAppName), verLabel)).
					Font(theme.Typography.MonoFamily).
					FontFeatures(theme.Typography.TabularNums).
					FontSize(theme.Typography.SizeSM).
					TextColor(pal.TextMuted)
				if strings.TrimSpace(s.env.repoURL) != "" {
					if components.Button(c, pal, i18n.T(lang, i18n.KeySettingsOpenGitHub), components.ButtonOptions{
						Variant: components.ButtonDefault,
						Size:    components.ButtonSizeSM,
					}).Clicked() {
						s.openExternalURL(s.env.repoURL)
					}
				}
			})

			renderAboutUpdateControls(c, s, pal, lang)
		})

		if saveErr != "" {
			mygoui.Text(c, saveErr).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.Danger)
		}
	})

	if open != snap.open {
		s.setSettingsOpen(open)
	}
}

func renderSettingsSection(c *mygoui.Context, pal theme.Palette, title string, content func()) {
	mygoui.Column(c).
		FillWidth().
		Gap(theme.Spacing.SM).
		Padding(theme.Spacing.SM, 0, 0, 0).
		BorderWidth(1, 0, 0, 0).
		BorderColor(pal.Border).
		Children(func() {
			mygoui.Text(c, title).
				FontSize(theme.Typography.SizeSM).
				FontWeight(theme.Typography.WeightSemibold).
				TextColor(pal.TextMuted)
			content()
		})
}

func renderSettingRow(c *mygoui.Context, pal theme.Palette, label string, controls func()) {
	mygoui.Row(c).
		FillWidth().
		Gap(theme.Spacing.SM).
		AlignItems(mygoui.Center).
		Children(func() {
			mygoui.Text(c, label).
				SingleLine().
				FontSize(theme.Typography.SizeBase).
				TextColor(pal.Text).
				Grow(1).
				Shrink(0)
			mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(controls)
		})
}

func renderSettingPathRow(
	c *mygoui.Context,
	pal theme.Palette,
	btnKey string,
	label string,
	pathValue string,
	openLabel string,
	onOpen func(),
) {
	mygoui.Row(c).
		FillWidth().
		Gap(theme.Spacing.SM).
		AlignItems(mygoui.Center).
		Children(func() {
			mygoui.Text(c, label).
				SingleLine().
				FontSize(theme.Typography.SizeBase).
				TextColor(pal.Text).
				Shrink(0)
			mygoui.Text(c, pathValue).
				SingleLine().
				TruncateMiddle().
				Font(theme.Typography.MonoFamily).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.TextMuted).
				Grow(1).
				Shrink(1).
				MinWidth(0).
				TextAlign(mygoui.End)
			mygoui.Box(c).Key(btnKey).Shrink(0).Children(func() {
				if components.Button(c, pal, openLabel, components.ButtonOptions{
					Variant: components.ButtonDefault,
					Size:    components.ButtonSizeSM,
				}).Clicked() && onOpen != nil {
					onOpen()
				}
			})
		})
}

func formatByteSize(bytes int64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case bytes >= gb:
		return fmt.Sprintf("%.2f GB", float64(bytes)/float64(gb))
	case bytes >= mb:
		return fmt.Sprintf("%.1f MB", float64(bytes)/float64(mb))
	case bytes >= kb:
		return fmt.Sprintf("%.1f KB", float64(bytes)/float64(kb))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

func renderAboutUpdateControls(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
) {
	upd := s.env.updater
	if upd == nil {
		return
	}
	snap := upd.Snapshot()
	releaseURL := updateReleasePageURL(snap.Release, s.env.repoURL)
	manualURL := updateManualDownloadURL(snap.Release, s.env.repoURL)

	switch snap.Status {
	case UpdateChecking:
		mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
			label := i18n.T(lang, i18n.KeyUpdateChecking)
			components.Spinner(c, pal, theme.Spacing.SpinnerSizeSM, label, true)
			mygoui.Text(c, label).
				FontSize(theme.Typography.SizeSM).
				TextColor(pal.TextMuted)
		})

	case UpdateDownloading, UpdateVerifying, UpdateApplying:
		mygoui.Column(c).FillWidth().Gap(theme.Spacing.XS).Children(func() {
			frac := -1.0
			var label string
			switch snap.Status {
			case UpdateVerifying:
				label = i18n.T(lang, i18n.KeyUpdateVerifying)
			case UpdateApplying:
				label = i18n.T(lang, i18n.KeyUpdateApplying)
			default:
				pct := snap.Progress.Percent()
				if pct >= 0 {
					frac = pct / 100
					label = i18n.Tf(lang, i18n.KeyUpdateDownloadingPct, pct, snap.Progress.BytesPerSec/(1024*1024))
				} else {
					label = i18n.Tf(lang, i18n.KeyUpdateDownloadingMB, float64(snap.Progress.Downloaded)/(1024*1024), snap.Progress.BytesPerSec/(1024*1024))
				}
			}
			components.ProgressBar(c, pal, "self-update-progress", frac, theme.Spacing.ProgressBarHeight)
			mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
				mygoui.Text(c, label).
					Font(theme.Typography.MonoFamily).
					FontFeatures(theme.Typography.TabularNums).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted).
					Grow(1)
				if snap.Status == UpdateDownloading {
					if components.Button(c, pal, i18n.T(lang, i18n.KeyUpdateCancel), components.ButtonOptions{
						Variant: components.ButtonDefault,
						Size:    components.ButtonSizeSM,
					}).Clicked() {
						upd.CancelInstall()
					}
				}
			})
		})

	case UpdateAvailable:
		mygoui.Column(c).FillWidth().Gap(theme.Spacing.XS).Children(func() {
			mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
				mygoui.Box(c).Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).Radius(theme.Radius.Pill).Background(pal.Success)
				mygoui.Text(c, i18n.Tf(lang, i18n.KeyUpdateAvailable, snap.Release.Version)).
					FontSize(theme.Typography.SizeSM).
					FontWeight(theme.Typography.WeightMedium).
					TextColor(pal.Success).
					Grow(1)
				if releaseURL != "" {
					if components.Button(c, pal, i18n.T(lang, i18n.KeyUpdateViewRelease), components.ButtonOptions{
						Variant: components.ButtonDefault,
						Size:    components.ButtonSizeSM,
					}).Clicked() {
						s.openExternalURL(releaseURL)
					}
				}
				if components.Button(c, pal, i18n.T(lang, i18n.KeyUpdateDownloadInstall), components.ButtonOptions{
					Variant: components.ButtonPrimary,
					Size:    components.ButtonSizeSM,
				}).Clicked() {
					upd.StartInstall()
				}
			})
			if strings.TrimSpace(snap.Release.Body) != "" {
				mygoui.Scroll(c).
					FillWidth().
					MaxHeight(theme.Spacing.UpdateNotesMaxHeight).
					Padding(theme.Spacing.XS).
					Background(pal.Background).
					Border(1, pal.Border).
					Radius(theme.Radius.SM).
					Children(func() {
						mygoui.Text(c, strings.TrimSpace(snap.Release.Body)).
							FontSize(theme.Typography.SizeXS).
							TextColor(pal.TextMuted)
					})
			}
		})

	case UpdateError:
		mygoui.Column(c).FillWidth().Gap(theme.Spacing.XS).Children(func() {
			mygoui.Text(c, snap.ErrMsg.render(lang)).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.Danger)
			mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
				mygoui.Box(c).Grow(1)
				if manualURL != "" {
					if components.Button(c, pal, i18n.T(lang, i18n.KeyUpdateDownloadManual), components.ButtonOptions{
						Variant: components.ButtonDefault,
						Size:    components.ButtonSizeSM,
					}).Clicked() {
						s.openExternalURL(manualURL)
					}
				}
				if components.Button(c, pal, i18n.T(lang, i18n.KeyUpdateRetry), components.ButtonOptions{
					Variant: components.ButtonPrimary,
					Size:    components.ButtonSizeSM,
				}).Clicked() {
					if snap.Release.AssetURL != "" {
						upd.StartInstall()
					} else {
						upd.CheckAsync(true)
					}
				}
			})
		})

	default:
		mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
			if snap.Status == UpdateUpToDate {
				mygoui.Text(c, i18n.T(lang, i18n.KeyUpdateUpToDate)).
					FontSize(theme.Typography.SizeSM).
					TextColor(pal.TextMuted).
					Grow(1)
			} else {
				mygoui.Box(c).Grow(1)
			}
			if components.Button(c, pal, i18n.T(lang, i18n.KeyUpdateCheck), components.ButtonOptions{
				Variant: components.ButtonDefault,
				Size:    components.ButtonSizeSM,
			}).Clicked() {
				upd.CheckAsync(true)
			}
		})
	}
}
