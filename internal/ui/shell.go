package ui

import (
	"context"
	"fmt"
	"sync"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/settings"
	"tiny-cut/internal/ui/assets"
	"tiny-cut/internal/ui/components"
	"tiny-cut/internal/ui/theme"
)

// ShellConfig configures the main application window shell and settings panel.
type ShellConfig struct {
	AppVersion       string
	DataRoot         string
	CacheDir         string
	Portable         bool
	SystemLocale     string
	SettingsPath     string
	Initial          settings.Settings
	InitialBins      media.Binaries
	Setup            *FFmpegSetupState
	Discover         func() media.Binaries
	DetectEncoder    func(ctx context.Context, ffmpegPath string) string
	OpenDir          func(dir string) error
	SaveSettings     func(path string, s settings.Settings) error
	CalcCacheSize    func(dir string) (int64, error)
	ClearCache       func(dir string) error
	OnMinimize       func()
	OnToggleMaximize func()
	IsMaximized      func() bool
	OnClose          func()
}

// ShellState holds reactive UI state for the main window chrome and settings panel.
type ShellState struct {
	cfg ShellConfig

	mu             sync.Mutex
	current        settings.Settings
	bins           media.Binaries
	encoder        string
	settingsOpen   bool
	cacheSizeBytes int64
	cacheNotice    localizedMsg
	saveErr        string
	onMinimize     func()
	onToggleMax    func()
	isMaximized    func() bool
	onClose        func()
}

// NewShellState initializes ShellState with normalized settings and initial runtime diagnostics.
func NewShellState(cfg ShellConfig) *ShellState {
	if cfg.SaveSettings == nil {
		cfg.SaveSettings = settings.Save
	}
	if cfg.CalcCacheSize == nil {
		cfg.CalcCacheSize = settings.DirSize
	}
	if cfg.ClearCache == nil {
		cfg.ClearCache = settings.ClearDir
	}
	if cfg.DetectEncoder == nil {
		cfg.DetectEncoder = media.DetectBestEncoder
	}

	s := &ShellState{
		cfg:         cfg,
		current:     settings.Normalize(cfg.Initial),
		bins:        cfg.InitialBins,
		onMinimize:  cfg.OnMinimize,
		onToggleMax: cfg.OnToggleMaximize,
		isMaximized: cfg.IsMaximized,
		onClose:     cfg.OnClose,
	}
	if size, err := cfg.CalcCacheSize(cfg.CacheDir); err == nil {
		s.cacheSizeBytes = size
	}
	if cfg.InitialBins.FFmpeg != "" {
		s.encoder = cfg.DetectEncoder(context.Background(), cfg.InitialBins.FFmpeg)
	}
	return s
}

// BindWindowControls attaches native window control actions once the window is created.
func (s *ShellState) BindWindowControls(
	onMinimize func(),
	onToggleMaximize func(),
	isMaximized func() bool,
	onClose func(),
) {
	s.mu.Lock()
	s.onMinimize = onMinimize
	s.onToggleMax = onToggleMaximize
	s.isMaximized = isMaximized
	s.onClose = onClose
	s.mu.Unlock()
}

// Settings returns a snapshot of the current user settings.
func (s *ShellState) Settings() settings.Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current
}

// SettingsOpen reports whether the settings modal is currently visible.
func (s *ShellState) SettingsOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settingsOpen
}

// OpenSettings opens the settings modal and refreshes cache size.
func (s *ShellState) OpenSettings() {
	size, err := s.cfg.CalcCacheSize(s.cfg.CacheDir)
	s.mu.Lock()
	s.settingsOpen = true
	s.cacheNotice = localizedMsg{}
	if err == nil {
		s.cacheSizeBytes = size
	}
	s.mu.Unlock()
}

// ToggleSettings toggles the settings modal visibility.
func (s *ShellState) ToggleSettings() {
	s.mu.Lock()
	open := s.settingsOpen
	s.mu.Unlock()
	if open {
		s.mu.Lock()
		s.settingsOpen = false
		s.mu.Unlock()
		return
	}
	s.OpenSettings()
}

// UpdateBinaries updates the known FFmpeg binaries and refreshes hardware encoder detection.
func (s *ShellState) UpdateBinaries(bins media.Binaries) {
	enc := ""
	if bins.FFmpeg != "" && s.cfg.DetectEncoder != nil {
		enc = s.cfg.DetectEncoder(context.Background(), bins.FFmpeg)
	}
	s.mu.Lock()
	s.bins = bins
	s.encoder = enc
	s.mu.Unlock()
}

func (s *ShellState) updateSettings(mut func(*settings.Settings)) {
	s.mu.Lock()
	next := s.current
	mut(&next)
	next = settings.Normalize(next)
	s.current = next
	s.mu.Unlock()

	if s.cfg.SettingsPath != "" && s.cfg.SaveSettings != nil {
		if err := s.cfg.SaveSettings(s.cfg.SettingsPath, next); err != nil {
			s.mu.Lock()
			s.saveErr = err.Error()
			s.mu.Unlock()
		} else {
			s.mu.Lock()
			s.saveErr = ""
			s.mu.Unlock()
		}
	}
}

func (s *ShellState) redetectEngine(services mygoui.Services) {
	if s.cfg.Discover == nil {
		return
	}
	bins := s.cfg.Discover()
	s.UpdateBinaries(bins)
	services.Invalidate()
}

func (s *ShellState) clearCache(services mygoui.Services) {
	if s.cfg.ClearCache == nil {
		return
	}
	if err := s.cfg.ClearCache(s.cfg.CacheDir); err != nil {
		s.mu.Lock()
		s.cacheNotice = localizedMsg{key: i18n.KeySettingsClearCacheFailed, args: []any{err.Error()}}
		s.mu.Unlock()
		services.Invalidate()
		return
	}
	size, _ := s.cfg.CalcCacheSize(s.cfg.CacheDir)
	s.mu.Lock()
	s.cacheSizeBytes = size
	s.cacheNotice = localizedMsg{key: i18n.KeySettingsCacheCleared}
	s.mu.Unlock()
	services.Invalidate()
}

// RenderShell renders the complete tiny-cut window: immersive title bar, main content, and settings modal.
func RenderShell(c *mygoui.Context, s *ShellState) {
	systemDark := c.Theme().Dark
	cur := s.Settings()
	pal := theme.Resolve(cur.Theme, systemDark)
	c.SetTheme(theme.ToMyGoTheme(pal))

	sysLocale := s.cfg.SystemLocale
	if sysLocale == "" {
		sysLocale = c.Locale()
	}
	lang := i18n.ResolveLanguage(cur.Language, sysLocale)

	if c.Shortcut(mygoui.Ctrl, mygoui.KeyComma) {
		s.ToggleSettings()
	}

	mygoui.Column(c).Fill().Background(pal.Background).Children(func() {
		renderTitleBar(c, s, pal, lang, systemDark)

		// Main body
		mygoui.Column(c).Fill().Grow(1).Children(func() {
			if s.cfg.Setup != nil && !s.cfg.Setup.Ready() {
				RenderFFmpegSetup(c, s.cfg.Setup, pal, lang)
				return
			}
			mygoui.Column(c).Fill().Center().Gap(theme.Spacing.SM).Children(func() {
				mygoui.Text(c, i18n.T(lang, i18n.KeyAppName)).
					FontSize(theme.Typography.SizeXL).
					FontWeight(theme.Typography.WeightSemibold).
					TextColor(pal.Text)
				mygoui.Text(c, i18n.T(lang, i18n.KeyWorkspacePlaceholder)).
					FontSize(theme.Typography.SizeBase).
					TextColor(pal.TextMuted)
			})
		})
	})

	renderSettingsModal(c, s, pal, lang)
}

func renderTitleBar(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
	systemDark bool,
) {
	tb := c.TitleBar()
	height := theme.Spacing.TitleBarHeight
	if tb.Height > height {
		height = tb.Height
	}
	leftInset := tb.Left + theme.Spacing.MD
	rightInset := tb.Right + theme.Spacing.SM

	mygoui.Row(c).
		FillWidth().
		Height(height).
		Background(pal.TitleBarBg).
		BorderWidth(0, 0, 1, 0).
		BorderColor(pal.TitleBarBorder).
		Padding(0, rightInset, 0, leftInset).
		Gap(theme.Spacing.SM).
		AlignItems(mygoui.Center).
		Children(func() {
			// Left zone: brand icon, app name, project name placeholder, compact open/save actions
			mygoui.Row(c).Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
				mygoui.Row(c).Height(24).Gap(6).AlignItems(mygoui.Center).Children(func() {
					mygoui.Icon(c, assets.MarkSVG()).
						Size(15, 15).
						TextColor(pal.Text)
					mygoui.Text(c, i18n.T(lang, i18n.KeyAppName)).
						SingleLine().
						FontSize(theme.Typography.SizeSM).
						FontWeight(theme.Typography.WeightSemibold).
						TextColor(pal.Text)
				})
				mygoui.Row(c).Height(24).AlignItems(mygoui.Center).Children(func() {
					mygoui.Text(c, i18n.T(lang, i18n.KeyUntitledProject)).
						SingleLine().
						FontSize(theme.Typography.SizeSM).
						TextColor(pal.TextMuted)
				})
				components.Button(c, pal, i18n.T(lang, i18n.KeyActionOpen), components.ButtonOptions{
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSizeXS,
					Disabled: true,
				})
				components.Button(c, pal, i18n.T(lang, i18n.KeyActionSave), components.ButtonOptions{
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSizeXS,
					Disabled: true,
				})
			})

			// Center zone: draggable title bar handle + portable badge
			mygoui.Row(c).
				Grow(1).
				FillHeight().
				Center().
				Gap(theme.Spacing.SM).
				DragWindow().
				Children(func() {
					if s.cfg.Portable {
						mygoui.Row(c).
							Padding(theme.Spacing.XS/2, theme.Spacing.SM).
							Background(pal.BadgeBg).
							Radius(theme.Radius.Pill).
							Children(func() {
								mygoui.Text(c, i18n.T(lang, i18n.KeyBadgePortable)).
									FontSize(theme.Typography.SizeXS).
									FontWeight(theme.Typography.WeightMedium).
									TextColor(pal.BadgeText)
							})
					}
				})

			// Right zone: compact one-click dark/light toggle, settings trigger, and embedded window controls
			mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
				toggleKey := i18n.KeyToggleThemeDark
				if pal.Dark {
					toggleKey = i18n.KeyToggleThemeLight
				}
				if components.Button(c, pal, i18n.T(lang, toggleKey), components.ButtonOptions{
					Variant: components.ButtonGhost,
					Size:    components.ButtonSizeXS,
				}).Clicked() {
					cur := s.Settings()
					nextMode := theme.ToggleDarkLight(cur.Theme, systemDark)
					s.updateSettings(func(st *settings.Settings) {
						st.Theme = nextMode
					})
				}
				if components.Button(c, pal, i18n.T(lang, i18n.KeyOpenSettings), components.ButtonOptions{
					Variant: components.ButtonGhost,
					Size:    components.ButtonSizeXS,
				}).Clicked() {
					s.ToggleSettings()
				}

				s.mu.Lock()
				onMin := s.onMinimize
				onMax := s.onToggleMax
				isMaxFn := s.isMaximized
				onClose := s.onClose
				s.mu.Unlock()

				if onMin != nil || onMax != nil || onClose != nil {
					mygoui.Box(c).
						Size(1, 14).
						Margin(0, theme.Spacing.XS).
						Background(pal.Border)
					maximized := isMaxFn != nil && isMaxFn()
					components.WindowControls(c, pal, components.WindowControlsConfig{
						MinimizeLabel: i18n.T(lang, i18n.KeyWindowMinimize),
						MaximizeLabel: i18n.T(lang, i18n.KeyWindowMaximize),
						RestoreLabel:  i18n.T(lang, i18n.KeyWindowRestore),
						CloseLabel:    i18n.T(lang, i18n.KeyWindowClose),
						IsMaximized:   maximized,
						OnMinimize:    onMin,
						OnMaximize:    onMax,
						OnClose:       onClose,
					})
				}
			})
		})
}

func renderSettingsModal(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
) {
	s.mu.Lock()
	open := s.settingsOpen
	cur := s.current
	bins := s.bins
	encoder := s.encoder
	cacheSize := s.cacheSizeBytes
	cacheNotice := s.cacheNotice
	saveErr := s.saveErr
	s.mu.Unlock()

	services := c.Services()
	components.Modal(c, pal, &open, components.ModalOptions{
		Title:      i18n.T(lang, i18n.KeySettingsTitle),
		CloseLabel: i18n.T(lang, i18n.KeySettingsClose),
		MaxWidth:   theme.Spacing.ModalMaxWidth,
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

		// Group 2: Storage & Engine
		renderSettingsSection(c, pal, i18n.T(lang, i18n.KeySettingsStorageEngine), func() {
			modeKey := i18n.KeyRunModeStandard
			if s.cfg.Portable {
				modeKey = i18n.KeyRunModePortable
			}
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsRunMode), func() {
				mygoui.Text(c, i18n.T(lang, modeKey)).
					FontSize(theme.Typography.SizeSM).
					TextColor(pal.TextMuted)
			})

			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsDataDir), func() {
				mygoui.Text(c, s.cfg.DataRoot).
					Font(theme.Typography.MonoFamily).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted).
					Grow(1)
				if components.Button(c, pal, i18n.T(lang, i18n.KeySettingsOpenDataDir), components.ButtonOptions{
					Variant: components.ButtonDefault,
					Size:    components.ButtonSizeSM,
				}).Clicked() {
					if s.cfg.OpenDir != nil {
						_ = s.cfg.OpenDir(s.cfg.DataRoot)
					}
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

			if bins.FFmpeg != "" {
				renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsFFmpegPath), func() {
					mygoui.Text(c, bins.FFmpeg).
						Font(theme.Typography.MonoFamily).
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.TextMuted)
				})
			}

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
		})

		// Group 3: Behavior
		renderSettingsSection(c, pal, i18n.T(lang, i18n.KeySettingsBehavior), func() {
			exportDir := cur.DefaultExportDir
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsExportDir), func() {
				if components.RadioGroup(c, pal, i18n.T(lang, i18n.KeySettingsExportDir), &exportDir, []components.RadioOption[settings.ExportDirPolicy]{
					{Value: settings.ExportDirSource, Label: i18n.T(lang, i18n.KeyExportDirSource)},
					{Value: settings.ExportDirLast, Label: i18n.T(lang, i18n.KeyExportDirLast)},
				}) {
					s.updateSettings(func(st *settings.Settings) { st.DefaultExportDir = exportDir })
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
		})

		if saveErr != "" {
			mygoui.Text(c, saveErr).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.Danger)
		}
	})

	s.mu.Lock()
	s.settingsOpen = open
	s.mu.Unlock()
}

func renderSettingsSection(c *mygoui.Context, pal theme.Palette, title string, content func()) {
	mygoui.Column(c).
		FillWidth().
		Gap(theme.Spacing.SM).
		Padding(theme.Spacing.MD, 0, 0, 0).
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
				FontSize(theme.Typography.SizeBase).
				TextColor(pal.Text).
				Grow(1)
			mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(controls)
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
