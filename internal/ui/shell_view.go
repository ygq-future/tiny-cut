package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/project"
	"tiny-cut/internal/settings"
	"tiny-cut/internal/ui/assets"
	"tiny-cut/internal/ui/components"
	"tiny-cut/internal/ui/theme"
)

// RenderShell renders the complete tiny-cut window: immersive title bar, main content, and modals.
func RenderShell(c *mygoui.Context, s *ShellState) {
	s.setServices(c.Services())

	systemDark := c.Theme().Dark
	cur := s.Settings()
	pal := theme.Resolve(cur.Theme, systemDark)
	c.SetTheme(theme.ToMyGoTheme(pal))

	sysLocale := s.env.systemLocale
	if sysLocale == "" {
		sysLocale = c.Locale()
	}
	lang := i18n.ResolveLanguage(cur.Language, sysLocale)

	if !s.export.IsOpen() && !s.export.CancelConfirmOpen() && !s.ExportCloseConfirmOpen() && !s.UnsavedCloseConfirmOpen() && c.Shortcut(mygoui.Ctrl, mygoui.KeyComma) {
		s.ToggleSettings()
	}

	mygoui.Column(c).Fill().Background(pal.Background).Children(func() {
		renderTitleBar(c, s, pal, lang, systemDark)

		// Main body
		body := mygoui.Column(c).FillWidth().Grow(1).Shrink(1).Clip()
		if s.env.setup != nil && !s.env.setup.Ready() {
			body.Children(func() {
				RenderFFmpegSetup(c, s.env.setup, pal, lang)
			})
			return
		}

		dropped := body.DroppedFiles()
		dragOver := body.FileDragOver()
		modalOpen := s.SettingsOpen() || s.mediaBin.ConfirmOpen() || s.export.IsOpen() || s.export.CancelConfirmOpen() || s.ExportCloseConfirmOpen() || s.UnsavedCloseConfirmOpen()
		if len(dropped) > 0 && !modalOpen && !s.mediaBin.Busy() {
			s.handleDroppedFiles(dropped, c.Services())
		}

		body.Children(func() {
			renderProjectBanner(c, s, pal, lang)
			renderUpdateBanner(c, s, pal, lang)
			renderWorkspace(c, s, pal, lang, dragOver)
		})
	})

	renderSettingsModal(c, s, pal, lang)
	renderMediaConfirmModal(c, s.mediaBin, pal, lang)
	RenderExportModal(c, s.export, pal, lang)
	renderExportCancelConfirmModal(c, s.export, pal, lang)
	renderExportCloseConfirmModal(c, s, pal, lang)
	renderUnsavedCloseConfirmModal(c, s, pal, lang)
}

func clampSidebarWidth(width, windowWidth float32) float32 {
	minW := theme.Spacing.SidebarMinWidth
	maxW := theme.Spacing.SidebarMaxWidth
	if windowWidth > 0 {
		half := windowWidth * 0.48
		if half < minW {
			maxW = minW
		} else if half < maxW {
			maxW = half
		}
	}
	if width < minW {
		return minW
	}
	if width > maxW {
		return maxW
	}
	return width
}

func clampTimelineHeight(height, bodyHeight float32) float32 {
	minH := theme.Spacing.TimelineMinHeight
	if bodyHeight <= 0 {
		return max(height, minH)
	}
	maxH := max(minH, bodyHeight-theme.Spacing.PreviewMinHeight-1)
	return clampFloat32(height, minH, maxH)
}

func computeSidebarSplitterSpans(
	wsBounds, canvasBounds mygoui.Rect,
	bodyH, effectiveTimelineH, laneTop, clipH float32,
) (upperH, lowerTop, lowerH float32) {
	var clipTop, clipBottom float32
	if wsBounds.H > 0 && canvasBounds.H > 0 && clipH > 0 {
		clipTop = (canvasBounds.Y - wsBounds.Y) + laneTop
		clipBottom = clipTop + clipH
	} else {
		canvasTop := max(bodyH-effectiveTimelineH, 0) + 1 + theme.Spacing.TimelineToolbarHeight
		canvasH := max(effectiveTimelineH-1-theme.Spacing.TimelineToolbarHeight, 0)
		_, _, _, lt, ch := computeTrackLaneGeometry(mygoui.Rect{H: canvasH})
		clipTop = canvasTop + lt
		clipBottom = clipTop + ch
	}
	gapPad := theme.Spacing.XS / 2
	upperH = clampFloat32(clipTop-gapPad, 0, bodyH)
	lowerTop = clampFloat32(clipBottom+gapPad, upperH, bodyH)
	lowerH = max(bodyH-lowerTop, 0)
	return upperH, lowerTop, lowerH
}

func handleSidebarSplitter(
	c *mygoui.Context,
	s *ShellState,
	handle mygoui.Element,
	effectiveSidebarW, winW float32,
) bool {
	overshoot := mygoui.Local(handle, "overshoot", func() float32 { return 0 })
	dx, _, held := handle.Dragged()
	switch {
	case handle.DoubleClicked():
		*overshoot = 0
		if s.setSidebarWidth(theme.Spacing.SidebarDefaultWidth) {
			c.Services().Invalidate()
		}
	case held:
		if dx != 0 {
			want := effectiveSidebarW + dx + *overshoot
			clamped := clampSidebarWidth(want, winW)
			*overshoot = want - clamped
			if s.setSidebarWidth(clamped) {
				c.Services().Invalidate()
			}
		}
	default:
		*overshoot = 0
	}
	return held || handle.Hovered()
}

func renderWorkspace(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
	dragOver bool,
) {
	allowShortcuts := !s.SettingsOpen() && !s.export.IsOpen() && !s.export.CancelConfirmOpen() && !s.ExportCloseConfirmOpen() && !s.UnsavedCloseConfirmOpen()
	if allowShortcuts && !s.mediaBin.ConfirmOpen() && !c.FocusTakesText() {
		switch {
		case c.Shortcut(mygoui.Ctrl|mygoui.Shift, mygoui.KeyS):
			s.TriggerSaveProjectAs()
		case c.Shortcut(mygoui.Ctrl, mygoui.KeyS):
			s.TriggerSaveProject()
		case c.Shortcut(mygoui.Ctrl, mygoui.KeyO):
			s.TriggerOpenProject()
		case c.Shortcut(mygoui.Ctrl, mygoui.KeyE):
			s.export.Open()
		case c.Shortcut(mygoui.Ctrl, mygoui.KeyI):
			s.ToggleInspector()
		case c.Shortcut(mygoui.Ctrl|mygoui.Shift, mygoui.KeyZ) || c.Shortcut(mygoui.Ctrl, mygoui.KeyY):
			s.timeline.Redo(c.Now(), !c.Instant())
		case c.Shortcut(mygoui.Ctrl, mygoui.KeyZ):
			s.timeline.Undo(c.Now(), !c.Instant())
		}
	}

	pane, desiredSidebarW, desiredTimelineH := s.workspaceLayoutState()

	mediaDeleteEnabled := pane == paneMediaBin || len(s.timeline.SelectedClipIDs()) == 0
	s.mediaBin.SetDeleteEnabled(mediaDeleteEnabled)
	s.timeline.SetDeleteEnabled(!mediaDeleteEnabled)

	winW, winH := c.Size()
	ws := mygoui.Row(c).
		Key("workspace-root").
		FillWidth().
		Grow(1).
		Shrink(1).
		Clip().
		AlignItems(mygoui.Stretch)

	bodyH := ws.Bounds().H
	if bodyH <= 0 {
		tbH := max(theme.Spacing.TitleBarHeight, c.TitleBar().Height)
		bodyH = max(winH-tbH, 0)
	}

	effectiveSidebarW := clampSidebarWidth(desiredSidebarW, winW)
	effectiveTimelineH := clampTimelineHeight(desiredTimelineH, bodyH)
	childShortcuts := allowShortcuts && !s.mediaBin.ConfirmOpen()
	grip := theme.Spacing.SplitHandleGrip
	canvasBounds, laneTop, clipH := s.timeline.TrackLaneVerticalSpan()
	upperH, lowerTop, lowerH := computeSidebarSplitterSpans(
		ws.Bounds(), canvasBounds, bodyH, effectiveTimelineH, laneTop, clipH,
	)

	ws.Children(func() {
		vActive := false

		mygoui.Box(c).
			Width(effectiveSidebarW).
			FillHeight().
			Shrink(0).
			Clip().
			Children(func() {
				RenderMediaBin(c, s.mediaBin, pal, lang, dragOver, allowShortcuts)
			})

		vDiv := mygoui.Box(c).Width(1).FillHeight().Shrink(0)
		vDiv.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
			p.Fill(r, pal.Border, 0)
			if vActive {
				topSegH := min(upperH, r.H)
				if topSegH > 0 {
					p.Fill(mygoui.Rect{X: r.X, Y: r.Y, W: r.W, H: topSegH}, pal.Accent, 0)
				}
				if lowerH > 0 && lowerTop < r.H {
					botSegH := min(lowerH, r.H-lowerTop)
					if botSegH > 0 {
						p.Fill(mygoui.Rect{X: r.X, Y: r.Y + lowerTop, W: r.W, H: botSegH}, pal.Accent, 0)
					}
				}
			}
		})

		rightCol := mygoui.Column(c).
			Key("workspace-right").
			Grow(1).
			Shrink(1).
			FillHeight().
			Clip()

		rightCol.Children(func() {
			hActive := false

			availRightW := winW - effectiveSidebarW - 1
			inspectorFits := winW <= 0 || availRightW >= theme.Spacing.PreviewMinWidth+theme.Spacing.InspectorMinWidth+1
			effectiveInspectorW := theme.Spacing.InspectorDefaultWidth
			if winW > 0 && inspectorFits {
				maxInspectorW := availRightW - theme.Spacing.PreviewMinWidth - 1
				effectiveInspectorW = clampFloat32(
					theme.Spacing.InspectorDefaultWidth,
					theme.Spacing.InspectorMinWidth,
					max(theme.Spacing.InspectorMinWidth, maxInspectorW),
				)
			}
			inspectorVisible := s.InspectorOpen() && inspectorFits

			mygoui.Row(c).
				Key("workspace-upper-right").
				FillWidth().
				Grow(1).
				Shrink(1).
				Clip().
				AlignItems(mygoui.Stretch).
				Children(func() {
					mygoui.Box(c).
						Key("workspace-preview-pane").
						Grow(1).
						Shrink(1).
						MinWidth(0).
						FillHeight().
						Clip().
						Children(func() {
							RenderPreview(c, s.preview, pal, lang, childShortcuts, !inspectorVisible)
						})

					renderInspectorPane(c, s, pal, lang, inspectorVisible, effectiveInspectorW)
				})

			hDiv := mygoui.Box(c).FillWidth().Height(1).Shrink(0)
			hDiv.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
				line := pal.Border
				if hActive {
					line = pal.Accent
				}
				p.Fill(r, line, 0)
			})

			mygoui.Box(c).
				Key("workspace-timeline-pane").
				FillWidth().
				Height(effectiveTimelineH).
				Shrink(0).
				Clip().
				Children(func() {
					RenderTimeline(c, s.timeline, pal, lang, childShortcuts)
				})

			hHandle := mygoui.Box(c).
				Key("workspace-timeline-splitter").
				Absolute().
				Left(0).
				Right(0).
				Bottom(effectiveTimelineH - (grip-1)/2).
				Height(grip).
				Cursor(mygoui.CursorResizeNS)
			hOvershoot := mygoui.Local(hHandle, "overshoot", func() float32 { return 0 })
			_, dy, hHeld := hHandle.Dragged()
			switch {
			case hHandle.DoubleClicked():
				*hOvershoot = 0
				if s.setTimelineHeight(theme.Spacing.TimelineDefaultHeight) {
					c.Services().Invalidate()
				}
			case hHeld:
				if dy != 0 {
					want := effectiveTimelineH - dy + *hOvershoot
					clamped := clampTimelineHeight(want, bodyH)
					*hOvershoot = want - clamped
					if s.setTimelineHeight(clamped) {
						c.Services().Invalidate()
					}
				}
			default:
				*hOvershoot = 0
			}
			hActive = hHeld || hHandle.Hovered()
		})

		vTopHandle := mygoui.Box(c).
			Key("workspace-sidebar-splitter-top").
			Absolute().
			Left(effectiveSidebarW - (grip-1)/2).
			Top(0).
			Width(grip).
			Height(upperH).
			Cursor(mygoui.CursorResizeEW)
		vTopActive := handleSidebarSplitter(c, s, vTopHandle, effectiveSidebarW, winW)

		vBottomActive := false
		if lowerH > 0 {
			vBottomHandle := mygoui.Box(c).
				Key("workspace-sidebar-splitter-bottom").
				Absolute().
				Left(effectiveSidebarW - (grip-1)/2).
				Top(lowerTop).
				Width(grip).
				Height(lowerH).
				Cursor(mygoui.CursorResizeEW)
			vBottomActive = handleSidebarSplitter(c, s, vBottomHandle, effectiveSidebarW, winW)
		}
		vActive = vTopActive || vBottomActive
	})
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
		Shrink(0).
		Background(pal.TitleBarBg).
		BorderWidth(0, 0, 1, 0).
		BorderColor(pal.TitleBarBorder).
		Padding(0, rightInset, 0, leftInset).
		Gap(theme.Spacing.SM).
		AlignItems(mygoui.Center).
		Children(func() {
			// Left zone: brand icon, app name, project name indicator, compact open/save actions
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
				projPath, projDirty := s.project.TitleBarStatus()
				projName := project.DisplayName(projPath)
				if projName == "" {
					projName = i18n.T(lang, i18n.KeyUntitledProject)
				}
				mygoui.Row(c).Height(24).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
					mygoui.Text(c, projName).
						SingleLine().
						TruncateMiddle().
						FontSize(theme.Typography.SizeSM).
						TextColor(pal.TextMuted)
					statusColor := pal.Success
					statusText := i18n.T(lang, i18n.KeyProjectStatusSaved)
					if projDirty {
						statusColor = pal.Warning
						statusText = i18n.T(lang, i18n.KeyProjectStatusUnsaved)
					}
					statusDot := mygoui.Box(c).
						Key("tb-project-status-dot").
						Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).
						Radius(theme.Radius.Pill).
						Background(statusColor).
						Label(statusText)
					components.Tooltip(c, pal, statusDot, statusText, "")
				})
				exportRunning := s.export != nil && s.export.Running()
				renderProjectCacheControl(c, s, pal, lang, projPath)
				if components.Button(c, pal, i18n.T(lang, i18n.KeyActionOpen), components.ButtonOptions{
					Key:      "tb-open",
					Variant:  components.ButtonTitleBar,
					Size:     components.ButtonSizeXS,
					Disabled: exportRunning,
					Tooltip:  i18n.T(lang, i18n.KeyTooltipActionOpen),
					Shortcut: "Ctrl+O",
				}).Clicked() {
					s.TriggerOpenProject()
				}
				renderRecentProjectsControl(c, s, pal, lang, exportRunning)
				if components.Button(c, pal, i18n.T(lang, i18n.KeyActionSave), components.ButtonOptions{
					Key:      "tb-save",
					Variant:  components.ButtonTitleBar,
					Size:     components.ButtonSizeXS,
					Disabled: exportRunning,
					Tooltip:  i18n.T(lang, i18n.KeyTooltipActionSave),
					Shortcut: "Ctrl+S",
				}).Clicked() {
					s.TriggerSaveProject()
				}
			})

			// Center zone: draggable title bar handle
			mygoui.Row(c).
				Grow(1).
				FillHeight().
				DragWindow()

			// Right zone: inspector toggle, dark/light toggle, settings trigger, and embedded window controls
			mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
				if components.Button(c, pal, i18n.T(lang, i18n.KeyInspectorToggle), components.ButtonOptions{
					Key:      "tb-inspector",
					Variant:  components.ButtonTitleBar,
					Size:     components.ButtonSizeXS,
					Active:   s.InspectorOpen(),
					Tooltip:  i18n.T(lang, i18n.KeyTooltipToggleInspector),
					Shortcut: "Ctrl+I",
				}).Clicked() {
					s.ToggleInspector()
				}
				toggleKey := i18n.KeyToggleThemeDark
				toggleTooltipKey := i18n.KeyTooltipToggleThemeDark
				if pal.Dark {
					toggleKey = i18n.KeyToggleThemeLight
					toggleTooltipKey = i18n.KeyTooltipToggleThemeLight
				}
				if components.Button(c, pal, i18n.T(lang, toggleKey), components.ButtonOptions{
					Key:     "tb-theme",
					Variant: components.ButtonTitleBar,
					Size:    components.ButtonSizeXS,
					Tooltip: i18n.T(lang, toggleTooltipKey),
				}).Clicked() {
					cur := s.Settings()
					nextMode := theme.ToggleDarkLight(cur.Theme, systemDark)
					s.updateSettings(func(st *settings.Settings) {
						st.Theme = nextMode
					})
				}
				mygoui.Box(c).Key("titlebar-settings-wrap").Shrink(0).Children(func() {
					if components.Button(c, pal, i18n.T(lang, i18n.KeyOpenSettings), components.ButtonOptions{
						Key:      "tb-settings",
						Variant:  components.ButtonTitleBar,
						Size:     components.ButtonSizeXS,
						Tooltip:  i18n.T(lang, i18n.KeyTooltipOpenSettings),
						Shortcut: "Ctrl+,",
					}).Clicked() {
						s.ToggleSettings()
					}
					if s.env.updater != nil && s.env.updater.HasAvailableUpdate() {
						mygoui.Box(c).
							Absolute().
							Top(2).
							Right(2).
							Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).
							Radius(theme.Radius.Pill).
							Background(pal.Success).
							IgnoreInput(true)
					}
				})

				win := s.windowControlsSnapshot()
				if win.onMinimize != nil || win.onToggleMax != nil || win.onClose != nil {
					mygoui.Box(c).
						Size(1, 14).
						Margin(0, theme.Spacing.XS).
						Background(pal.Border)
					maximized := win.isMaximized != nil && win.isMaximized()
					components.WindowControls(c, pal, components.WindowControlsConfig{
						MinimizeLabel: i18n.T(lang, i18n.KeyWindowMinimize),
						MaximizeLabel: i18n.T(lang, i18n.KeyWindowMaximize),
						RestoreLabel:  i18n.T(lang, i18n.KeyWindowRestore),
						CloseLabel:    i18n.T(lang, i18n.KeyWindowClose),
						IsMaximized:   maximized,
						OnMinimize:    win.onMinimize,
						OnMaximize:    win.onToggleMax,
						OnClose:       win.onClose,
					})
				}
			})
		})
}

func sameProjectPath(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	return media.NormalizePathKey(a) == media.NormalizePathKey(b)
}

func renderProjectCacheControl(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
	projectPath string,
) {
	if s.project == nil || strings.TrimSpace(projectPath) == "" {
		return
	}
	clearOnExit := s.project.ClearCacheOnExit()
	exportCount := s.project.ExportCount()

	labelKey := i18n.KeyProjectCacheKeepOnExit
	tooltipKey := i18n.KeyTooltipProjectCacheKeep
	if clearOnExit {
		labelKey = i18n.KeyProjectCacheClearOnExit
		tooltipKey = i18n.KeyTooltipProjectCacheClear
	}
	tooltip := i18n.T(lang, tooltipKey)
	if exportCount > 0 {
		tooltip = i18n.Tf(lang, i18n.KeyTooltipProjectCacheExported, exportCount)
	}

	if components.Button(c, pal, i18n.T(lang, labelKey), components.ButtonOptions{
		Key:      "tb-project-cache",
		Variant:  components.ButtonTitleBar,
		Size:     components.ButtonSizeXS,
		Active:   clearOnExit,
		Disabled: exportCount > 0,
		Tooltip:  tooltip,
	}).Clicked() {
		s.project.SetClearCacheOnExit(!clearOnExit)
	}
}

func renderRecentProjectsControl(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
	disabled bool,
) {
	label := i18n.T(lang, i18n.KeyActionRecent)
	wrap := mygoui.Box(c).Key("tb-recent-wrap").Shrink(0)
	openPtr := mygoui.Local(wrap, "recent-open", func() bool { return false })
	if disabled && *openPtr {
		*openPtr = false
	}

	var trigger mygoui.Element
	wrap.Children(func() {
		btn := mygoui.ButtonBase(c).
			Height(24).
			Padding(0, 8).
			Radius(theme.Radius.MD).
			Center().
			Disabled(disabled)
		if !disabled {
			btn = btn.Cursor(mygoui.CursorPointer)
		}

		hovered := !disabled && btn.Hovered()
		pressed := !disabled && btn.Pressed()
		anim := components.HoverColorAnimation(pressed)

		targetBG := mygoui.Transparent
		if pressed {
			targetBG = pal.ControlPressed.Alpha(0.88)
		} else if hovered || *openPtr {
			targetBG = pal.ControlHover.Alpha(0.76)
		}
		targetFG := pal.TitleBarButtonText
		if disabled {
			targetFG = pal.TextMuted
		} else if hovered || pressed || *openPtr {
			targetFG = pal.Text
		}

		animBG := btn.AnimateColor("tb-recent-bg", targetBG, anim)
		if animBG.A > 0 {
			btn = btn.Background(animBG)
		}
		fg := btn.AnimateColor("tb-recent-fg", targetFG, anim)

		btn.Children(func() {
			mygoui.Text(c, label).
				SingleLine().
				FontSize(theme.Typography.SizeSM).
				FontWeight(theme.Typography.WeightMedium).
				TextColor(fg)
		})
		trigger = btn
	})

	if disabled {
		components.Tooltip(c, pal, wrap, i18n.T(lang, i18n.KeyTooltipActionRecent), "")
	} else {
		components.Tooltip(c, pal, trigger, i18n.T(lang, i18n.KeyTooltipActionRecent), "")
	}

	services := c.Services()
	if !disabled && trigger.Clicked() {
		*openPtr = !*openPtr
		services.Invalidate()
	}

	target := float32(0)
	if *openPtr {
		target = 1
	}
	progress := wrap.Animate("recent-popover-presence", target, theme.Motion.Fast)
	if !*openPtr && progress <= 0.001 {
		return
	}

	recents := s.RecentProjects()
	activePath := s.ProjectPath()

	shadowAlpha := float32(0.14)
	if pal.Dark {
		shadowAlpha = 0.28
	}
	visible := true
	mygoui.PopoverBase(c, trigger, &visible, func(panel mygoui.Element) {
		scale := 0.96 + 0.04*progress
		offsetY := -(1 - progress) * 4

		panel.
			Margin(theme.Spacing.XS, 0, 0, 0).
			Width(theme.Spacing.RecentPopoverWidth).
			Padding(theme.Spacing.XS).
			Background(pal.SurfaceElevated).
			Border(1, pal.Border).
			Radius(theme.Radius.MD).
			Shadow(0, 8, 20, 0, mygoui.RGBA(0, 0, 0, shadowAlpha*progress)).
			Opacity(progress).
			Scale(scale, scale).
			Translate(0, offsetY)

		if !*openPtr {
			panel.IgnoreInput(true)
		}

		if len(recents) == 0 {
			mygoui.Box(c).
				FillWidth().
				Padding(theme.Spacing.MD, theme.Spacing.SM).
				Center().
				Children(func() {
					mygoui.Text(c, i18n.T(lang, i18n.KeyRecentProjectsEmpty)).
						SingleLine().
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.TextMuted)
				})
			return
		}

		mygoui.Scroll(c).
			FillWidth().
			MaxHeight(theme.Spacing.RecentPopoverMaxHeight).
			Gap(1).
			Children(func() {
				for i, itemPath := range recents {
					p := itemPath
					isActive := sameProjectPath(p, activePath)
					name := project.DisplayName(p)
					dir := filepath.Dir(p)

					row := mygoui.Row(c).
						Key(fmt.Sprintf("recent-row-%d", i)).
						FillWidth().
						Padding(theme.Spacing.XS, theme.Spacing.SM).
						Gap(theme.Spacing.XS).
						AlignItems(mygoui.Center).
						Radius(theme.Radius.SM)

					rowHover := *openPtr && row.Hovered()
					rowAnim := components.HoverColorAnimation(false)
					targetBG := mygoui.Transparent
					switch {
					case rowHover:
						targetBG = pal.ControlHover
					case isActive:
						targetBG = pal.Selection.Alpha(0.55)
					}
					animBG := row.AnimateColor("recent-row-bg", targetBG, rowAnim)
					if animBG.A > 0 {
						row = row.Background(animBG)
					}

					row.Children(func() {
						openItem := mygoui.ButtonBase(c).
							Key(fmt.Sprintf("recent-item-%d", i)).
							Grow(1).
							Shrink(1).
							MinWidth(0).
							Cursor(mygoui.CursorPointer)

						if openItem.Clicked() && *openPtr {
							*openPtr = false
							services.Invalidate()
							_ = s.OpenProjectFile(p)
						}

						openItem.Children(func() {
							mygoui.Column(c).FillWidth().Gap(1).Children(func() {
								mygoui.Text(c, name).
									SingleLine().
									TruncateMiddle().
									FontSize(theme.Typography.SizeBase).
									FontWeight(theme.Typography.WeightMedium).
									TextColor(pal.Text).
									FillWidth().
									MinWidth(0)
								mygoui.Text(c, dir).
									SingleLine().
									TruncateMiddle().
									FontSize(theme.Typography.SizeXS).
									TextColor(pal.TextMuted).
									FillWidth().
									MinWidth(0)
							})
						})

						rmBtn := mygoui.ButtonBase(c).
							Key(fmt.Sprintf("recent-remove-%d", i)).
							Size(18, 18).
							Radius(theme.Radius.SM).
							Shrink(0).
							Center().
							Label(i18n.T(lang, i18n.KeyRecentProjectsRemove)).
							Cursor(mygoui.CursorPointer)

						rmHover := *openPtr && rmBtn.Hovered()
						rmPress := *openPtr && rmBtn.Pressed()
						rmAnim := components.HoverColorAnimation(rmPress)
						rmTargetBG := mygoui.Transparent
						rmTargetFG := pal.TextMuted
						switch {
						case rmPress:
							rmTargetBG = pal.BorderHover.Alpha(0.45)
							rmTargetFG = pal.Text
						case rmHover:
							rmTargetBG = pal.ControlPressed
							rmTargetFG = pal.Text
						}
						rmAnimBG := rmBtn.AnimateColor("recent-rm-bg", rmTargetBG, rmAnim)
						if rmAnimBG.A > 0 {
							rmBtn = rmBtn.Background(rmAnimBG)
						}
						rmFG := rmBtn.AnimateColor("recent-rm-fg", rmTargetFG, rmAnim)

						if rmBtn.Clicked() && *openPtr {
							s.RemoveRecentProject(p)
						}
						rmBtn.Draw(func(painter *mygoui.Painter, r mygoui.Rect) {
							cx := r.X + r.W*0.5
							cy := r.Y + r.H*0.5
							const half = float32(3)
							painter.StrokePolyline([][2]float32{
								{cx - half, cy - half},
								{cx + half, cy + half},
							}, 1.2, rmFG)
							painter.StrokePolyline([][2]float32{
								{cx + half, cy - half},
								{cx - half, cy + half},
							}, 1.2, rmFG)
						})
					})
				}
			})

		mygoui.Box(c).
			FillWidth().
			Height(1).
			Margin(theme.Spacing.XS, 0, theme.Spacing.XS, 0).
			Background(pal.Border)

		mygoui.Row(c).FillWidth().AlignItems(mygoui.Center).Children(func() {
			mygoui.Box(c).Grow(1)
			if components.Button(c, pal, i18n.T(lang, i18n.KeyRecentProjectsClear), components.ButtonOptions{
				Key:     "recent-clear",
				Variant: components.ButtonGhost,
				Size:    components.ButtonSizeXS,
			}).Clicked() && *openPtr {
				*openPtr = false
				s.ClearRecentProjects()
			}
		})
	})

	if !visible && *openPtr {
		*openPtr = false
		services.Invalidate()
	}
}

func renderExportCloseConfirmModal(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
) {
	open := s.ExportCloseConfirmOpen()
	modalOpen := open
	components.Modal(c, pal, &modalOpen, components.ModalOptions{
		Title:      i18n.T(lang, i18n.KeyExportConfirmCloseTitle),
		CloseLabel: i18n.T(lang, i18n.KeyExportClose),
		MaxWidth:   theme.Spacing.CardMaxWidth,
	}, func() {
		mygoui.Text(c, i18n.T(lang, i18n.KeyExportConfirmCloseBody)).
			FontSize(theme.Typography.SizeBase).
			TextColor(pal.TextMuted)

		mygoui.Row(c).FillWidth().AlignItems(mygoui.Center).Gap(theme.Spacing.SM).Children(func() {
			mygoui.Box(c).Grow(1)
			if components.Button(c, pal, i18n.T(lang, i18n.KeyExportConfirmCloseContinue), components.ButtonOptions{
				Variant: components.ButtonDefault,
				Size:    components.ButtonSizeSM,
			}).Clicked() {
				s.setExportCloseConfirmOpen(false)
				s.Invalidate()
			}
			if components.Button(c, pal, i18n.T(lang, i18n.KeyExportConfirmCloseExit), components.ButtonOptions{
				Variant: components.ButtonPrimary,
				Size:    components.ButtonSizeSM,
			}).Clicked() {
				s.confirmExportForceClose()
			}
		})
	})

	if !modalOpen && open {
		s.setExportCloseConfirmOpen(false)
	}
}

func renderUnsavedCloseConfirmModal(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
) {
	open, closeToTray, hasTray := s.unsavedCloseModalState()

	modalOpen := open
	components.Modal(c, pal, &modalOpen, components.ModalOptions{
		Title:      i18n.T(lang, i18n.KeyCloseConfirmTitle),
		CloseLabel: i18n.T(lang, i18n.KeySettingsClose),
		MaxWidth:   theme.Spacing.CardMaxWidth,
	}, func() {
		mygoui.Text(c, i18n.T(lang, i18n.KeyCloseConfirmBody)).
			FontSize(theme.Typography.SizeBase).
			TextColor(pal.TextMuted)

		if components.Checkbox(c, pal, &closeToTray, i18n.T(lang, i18n.KeyCloseConfirmTrayCheckbox)).Changed() {
			s.updateSettings(func(st *settings.Settings) {
				st.CloseToTray = closeToTray
			})
		}

		mygoui.Row(c).FillWidth().AlignItems(mygoui.Center).Gap(theme.Spacing.SM).Children(func() {
			mygoui.Box(c).Grow(1)
			if components.Button(c, pal, i18n.T(lang, i18n.KeyCloseConfirmCancel), components.ButtonOptions{
				Variant: components.ButtonGhost,
				Size:    components.ButtonSizeSM,
			}).Clicked() {
				s.setUnsavedCloseConfirmOpen(false)
				s.Invalidate()
			}
			if components.Button(c, pal, i18n.T(lang, i18n.KeyCloseConfirmDiscard), components.ButtonOptions{
				Variant: components.ButtonDefault,
				Size:    components.ButtonSizeSM,
			}).Clicked() {
				s.discardAndForceClose()
			}
			if closeToTray && hasTray {
				if components.Button(c, pal, i18n.T(lang, i18n.KeyCloseConfirmHideTray), components.ButtonOptions{
					Variant: components.ButtonPrimary,
					Size:    components.ButtonSizeSM,
				}).Clicked() {
					s.hideToTrayFromUnsavedModal()
				}
			} else {
				if components.Button(c, pal, i18n.T(lang, i18n.KeyCloseConfirmSaveExit), components.ButtonOptions{
					Variant: components.ButtonPrimary,
					Size:    components.ButtonSizeSM,
				}).Clicked() {
					s.saveAndForceClose()
				}
			}
		})
	})

	if !modalOpen && open {
		s.setUnsavedCloseConfirmOpen(false)
	}
}

func renderProjectBanner(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
) {
	snap := s.project.BannerSnapshot()
	visible := snap.recovered || !snap.notice.empty()
	wrap := mygoui.Box(c).
		Key("project-banner-wrap").
		FillWidth().
		Shrink(0).
		Clip()

	last := mygoui.Local(wrap, "last-project-banner", func() projectBannerState { return projectBannerState{} })
	if visible {
		*last = snap
	}

	target := float32(0)
	dur := theme.Motion.Fast
	if visible {
		target = 1
		dur = theme.Motion.Standard
	}
	progress := wrap.Animate("project-banner-presence", target, dur)
	if !visible && progress <= 0.001 {
		wrap.Height(0)
		return
	}
	if !last.recovered && last.notice.empty() {
		wrap.Height(0)
		return
	}

	bannerH := theme.Spacing.ProjectBannerHeight
	rowKey := "project-notice-banner"
	if last.recovered {
		rowKey = "project-recovered-banner"
	}

	wrap.Height(bannerH * progress).Opacity(progress).Children(func() {
		row := mygoui.Row(c).
			Key(rowKey).
			FillWidth().
			Height(bannerH).
			Padding(0, theme.Spacing.MD).
			Gap(theme.Spacing.SM).
			AlignItems(mygoui.Center).
			Background(pal.SurfaceElevated).
			BorderWidth(0, 0, 1, 0).
			BorderColor(pal.Border)
		if !visible {
			row = row.IgnoreInput(true)
		}
		row.Children(func() {
			if last.recovered {
				msg := i18n.T(lang, i18n.KeyProjectRecoveredBanner)
				dotColor := pal.Success
				if last.recoveredMissing > 0 {
					msg = i18n.Tf(lang, i18n.KeyProjectRecoveredMissing, last.recoveredMissing)
					dotColor = pal.Danger
				}
				mygoui.Box(c).Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).Radius(theme.Radius.Pill).Background(dotColor)
				mygoui.Text(c, msg).
					SingleLine().
					FontSize(theme.Typography.SizeXS).
					FontWeight(theme.Typography.WeightMedium).
					TextColor(pal.Text).
					Grow(1)
				if components.Button(c, pal, i18n.T(lang, i18n.KeyProjectResetWorkspace), components.ButtonOptions{
					Variant: components.ButtonDefault,
					Size:    components.ButtonSize2XS,
				}).Clicked() && visible {
					s.ResetWorkspace()
				}
				if components.Button(c, pal, i18n.T(lang, i18n.KeyProjectBannerDismiss), components.ButtonOptions{
					Variant: components.ButtonGhost,
					Size:    components.ButtonSize2XS,
				}).Clicked() && visible {
					s.DismissRecoveredBanner()
				}
				return
			}

			textColor := pal.TextMuted
			dotColor := pal.Success
			if last.noticeDanger {
				textColor = pal.Danger
				dotColor = pal.Danger
			}
			mygoui.Box(c).Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).Radius(theme.Radius.Pill).Background(dotColor)
			mygoui.Text(c, last.notice.render(lang)).
				SingleLine().
				FontSize(theme.Typography.SizeXS).
				TextColor(textColor).
				Grow(1)
			if !last.noticeDanger && last.actionPath != "" {
				targetPath := last.actionPath
				if s.env.revealFile != nil {
					if components.Button(c, pal, i18n.T(lang, i18n.KeySnapshotReveal), components.ButtonOptions{
						Key:     "banner-snapshot-reveal",
						Variant: components.ButtonDefault,
						Size:    components.ButtonSize2XS,
					}).Clicked() && visible {
						_ = s.env.revealFile(targetPath)
					}
				}
				if s.env.playFile != nil {
					if components.Button(c, pal, i18n.T(lang, i18n.KeySnapshotOpen), components.ButtonOptions{
						Key:     "banner-snapshot-open",
						Variant: components.ButtonDefault,
						Size:    components.ButtonSize2XS,
					}).Clicked() && visible {
						_ = s.env.playFile(targetPath)
					}
				}
			}
			if components.Button(c, pal, i18n.T(lang, i18n.KeyProjectBannerDismiss), components.ButtonOptions{
				Variant: components.ButtonGhost,
				Size:    components.ButtonSize2XS,
			}).Clicked() && visible {
				s.DismissProjectNotice()
			}
		})
	})
}

func renderUpdateBanner(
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
	visible := snap.BannerVisible && snap.Release.Version != "" && !s.RecoveredBannerOpen()

	wrap := mygoui.Box(c).
		Key("update-banner-wrap").
		FillWidth().
		Shrink(0).
		Clip()

	lastVer := mygoui.Local(wrap, "last-update-ver", func() string { return "" })
	if visible {
		*lastVer = snap.Release.Version
	}

	target := float32(0)
	dur := theme.Motion.Fast
	if visible {
		target = 1
		dur = theme.Motion.Standard
	}
	progress := wrap.Animate("update-banner-presence", target, dur)
	if !visible && progress <= 0.001 {
		wrap.Height(0)
		return
	}
	if *lastVer == "" {
		wrap.Height(0)
		return
	}

	bannerH := theme.Spacing.ProjectBannerHeight
	wrap.Height(bannerH * progress).Opacity(progress).Children(func() {
		row := mygoui.Row(c).
			Key("update-available-banner").
			FillWidth().
			Height(bannerH).
			Padding(0, theme.Spacing.MD).
			Gap(theme.Spacing.SM).
			AlignItems(mygoui.Center).
			Background(pal.SurfaceElevated).
			BorderWidth(0, 0, 1, 0).
			BorderColor(pal.Border)
		if !visible {
			row = row.IgnoreInput(true)
		}
		row.Children(func() {
			mygoui.Box(c).Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).Radius(theme.Radius.Pill).Background(pal.Success)
			mygoui.Text(c, i18n.Tf(lang, i18n.KeyUpdateBannerAvailable, *lastVer)).
				SingleLine().
				FontSize(theme.Typography.SizeXS).
				FontWeight(theme.Typography.WeightMedium).
				TextColor(pal.Text).
				Grow(1)
			if components.Button(c, pal, i18n.T(lang, i18n.KeyUpdateBannerAction), components.ButtonOptions{
				Variant: components.ButtonDefault,
				Size:    components.ButtonSize2XS,
			}).Clicked() && visible {
				s.OpenSettings()
			}
			if components.Button(c, pal, i18n.T(lang, i18n.KeyUpdateBannerDismiss), components.ButtonOptions{
				Variant: components.ButtonGhost,
				Size:    components.ButtonSize2XS,
			}).Clicked() && visible {
				upd.DismissBanner()
			}
		})
	})
}
