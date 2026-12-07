package ui

import (
	mygoui "github.com/egoist/mygo/ui"
	"strings"
	"time"
	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/components"
	"tiny-cut/internal/ui/theme"
)

type inspectorDataSource struct {
	encoder  string
	pool     *media.Pool
	timeline *TimelineState
	preview  *PreviewState
	mediaBin *MediaBinState
	export   *ExportState
}

type inspectorActions struct {
	onCollapse        func()
	onBackToTrack     func()
	onRelocateAsset   func(assetID string)
	onPreprocessAsset func(assetID string, services mygoui.Services)
	export            *ExportState
}

type inspectorSnapshot struct {
	mode               PreviewMode
	playing            bool
	previewPos         time.Duration
	previewName        string
	previewSourceTC    time.Duration
	previewAsset       media.Asset
	hasPreviewAsset    bool
	previewMissing     bool
	timelineClipCount  int
	hasInspectedClip   bool
	inspectedClip      timeline.Clip
	multiSelectedCount int
	multiSelectedDur   time.Duration
	hasInspectedAsset  bool
	inspectedAsset     media.Asset
	exportSnap         ExportInlineSnapshot
	hasExportSnap      bool
	encoder            string
	prepSummary        media.PreprocessSummary
	isEmptyWorkspace   bool
}

func collectInspectorSnapshot(src inspectorDataSource) inspectorSnapshot {
	var snap inspectorSnapshot

	snap.encoder = strings.TrimSpace(src.encoder)

	var poolAssets []media.Asset
	if src.pool != nil {
		poolAssets = src.pool.Snapshot()
		snap.prepSummary = src.pool.PreprocessSummary()
	}

	var (
		tlClips     []timeline.Clip
		selectedIDs []string
	)
	if src.timeline != nil {
		tlClips = src.timeline.Clips()
		selectedIDs = src.timeline.SelectedClipIDs()
		snap.timelineClipCount = len(tlClips)
	}
	snap.isEmptyWorkspace = len(poolAssets) == 0 && len(tlClips) == 0

	if src.preview != nil {
		snap.mode = src.preview.Mode()
		snap.playing = src.preview.Playing()
		snap.previewPos, _ = src.preview.CurrentTime()

		if snap.mode == PreviewModeAsset {
			activeID := src.preview.ActiveAssetID()
			snap.previewSourceTC = snap.previewPos
			if activeID != "" && src.pool != nil {
				if a, ok := src.pool.AssetByID(activeID); ok {
					snap.hasPreviewAsset = true
					snap.previewAsset = a
					snap.previewName = a.Name
					snap.previewMissing = a.IsMissing()
				}
			}
		} else if src.timeline != nil && len(tlClips) > 0 {
			if loc, ok := src.timeline.MapTimelineToClip(snap.previewPos); ok {
				snap.previewName = loc.Clip.Name
				snap.previewSourceTC = loc.SourceTime
				snap.hasInspectedClip = true
				snap.inspectedClip = loc.Clip
				if src.pool != nil {
					if a, aOK := src.pool.AssetByID(loc.Clip.AssetID); aOK {
						snap.hasPreviewAsset = true
						snap.previewAsset = a
						snap.previewMissing = a.IsMissing()
					} else {
						snap.previewMissing = true
					}
				}
			}
		}
	}

	if snap.mode == PreviewModeTrack && len(tlClips) > 0 {
		if len(selectedIDs) > 1 {
			snap.multiSelectedCount = len(selectedIDs)
			selSet := make(map[string]struct{}, len(selectedIDs))
			for _, id := range selectedIDs {
				selSet[id] = struct{}{}
			}
			for _, c := range tlClips {
				if _, ok := selSet[c.ID]; ok {
					snap.multiSelectedDur += c.Duration()
				}
			}
		} else if len(selectedIDs) == 1 {
			targetID := selectedIDs[0]
			for _, c := range tlClips {
				if c.ID == targetID {
					snap.hasInspectedClip = true
					snap.inspectedClip = c
					break
				}
			}
		}
	}

	switch {
	case snap.mode == PreviewModeAsset && snap.hasPreviewAsset:
		snap.hasInspectedAsset = true
		snap.inspectedAsset = snap.previewAsset
	case snap.hasInspectedClip && src.pool != nil:
		if a, ok := src.pool.AssetByID(snap.inspectedClip.AssetID); ok {
			snap.hasInspectedAsset = true
			snap.inspectedAsset = a
		}
	case snap.hasPreviewAsset:
		snap.hasInspectedAsset = true
		snap.inspectedAsset = snap.previewAsset
	case src.mediaBin != nil:
		if a, ok := src.mediaBin.ActiveAsset(); ok {
			snap.hasInspectedAsset = true
			snap.inspectedAsset = a
		}
	}

	if src.export != nil {
		snap.exportSnap = src.export.InlineSnapshot()
		snap.hasExportSnap = true
	}

	return snap
}

func renderInspectorPane(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
	visible bool,
	width float32,
) {
	wrap := mygoui.Box(c).
		Key("workspace-inspector-wrap").
		FillHeight().
		Shrink(0).
		Clip()

	target := float32(0)
	dur := theme.Motion.Fast
	if visible {
		target = 1
		dur = theme.Motion.Standard
	}
	progress := wrap.Animate("inspector-presence", target, dur)
	if !visible && progress <= 0.001 {
		wrap.Width(0)
		return
	}

	panelW := width + 1
	wrap.Width(panelW * progress).Opacity(progress).Children(func() {
		inner := mygoui.Column(c).
			Key("workspace-inspector-panel").
			Width(panelW).
			FillHeight().
			Background(pal.Surface).
			BorderWidth(0, 0, 0, 1).
			BorderColor(pal.Border)
		if !visible {
			inner = inner.IgnoreInput(true)
		}
		inner.Children(func() {
			RenderInspector(c, s, pal, lang)
		})
	})
}

// RenderInspector renders the right-side collapsible status and clip/media/export inspector.
func RenderInspector(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
) {
	if s == nil {
		return
	}
	snap := collectInspectorSnapshot(s.inspectorSource())
	act := s.inspectorActions()

	renderInspectorHeader(c, act, pal, lang)

	mygoui.Box(c).
		FillWidth().
		Grow(1).
		Shrink(1).
		MinHeight(0).
		Clip().
		Children(func() {
			mygoui.Scroll(c).
				Fill().
				Padding(theme.Spacing.SM).
				Gap(theme.Spacing.SM).
				Children(func() {
					renderInspectorPreviewCard(c, act, pal, lang, snap)

					if snap.mode == PreviewModeTrack && (snap.multiSelectedCount > 1 || snap.hasInspectedClip) {
						renderInspectorClipCard(c, pal, lang, snap)
					}

					if snap.hasInspectedAsset {
						renderInspectorMediaCard(c, act, pal, lang, snap)
					}

					renderInspectorExportCard(c, act, pal, lang, snap)

					if snap.isEmptyWorkspace {
						renderInspectorShortcutsCard(c, pal, lang)
					}
				})
		})
}

func renderInspectorHeader(
	c *mygoui.Context,
	act inspectorActions,
	pal theme.Palette,
	lang i18n.Language,
) {
	mygoui.Row(c).
		FillWidth().
		Height(theme.Spacing.TitleBarHeight).
		Padding(0, theme.Spacing.SM, 0, theme.Spacing.MD).
		Gap(theme.Spacing.XS).
		AlignItems(mygoui.Center).
		BorderWidth(0, 0, 1, 0).
		BorderColor(pal.Border).
		Children(func() {
			mygoui.Text(c, i18n.T(lang, i18n.KeyInspectorTitle)).
				SingleLine().
				FontSize(theme.Typography.SizeSM).
				FontWeight(theme.Typography.WeightSemibold).
				TextColor(pal.Text).
				Grow(1)

			collapseBtn := mygoui.Box(c).
				Key("inspector-collapse").
				Size(22, 22).
				Radius(theme.Radius.SM).
				Center().
				Role(mygoui.RoleButton).
				Label(i18n.T(lang, i18n.KeyTooltipCollapseInspector)).
				Cursor(mygoui.CursorPointer)

			hovered := collapseBtn.Hovered()
			pressed := collapseBtn.Pressed()
			anim := components.HoverColorAnimation(pressed)
			targetBG := mygoui.Transparent
			targetFG := pal.TextMuted
			if pressed {
				targetBG = pal.ControlPressed
				targetFG = pal.Text
			} else if hovered {
				targetBG = pal.ControlHover
				targetFG = pal.Text
			}
			animBG := collapseBtn.AnimateColor("insp-collapse-bg", targetBG, anim)
			if animBG.A > 0 {
				collapseBtn = collapseBtn.Background(animBG)
			}
			fg := collapseBtn.AnimateColor("insp-collapse-fg", targetFG, anim)
			components.Tooltip(c, pal, collapseBtn, i18n.T(lang, i18n.KeyTooltipCollapseInspector), "Ctrl+I")

			collapseBtn.HandleInput(func(ev mygoui.InputEvent) bool {
				if ev.Kind == mygoui.InputPointerUp && ev.Button == 0 && !ev.Canceled {
					if act.onCollapse != nil {
						act.onCollapse()
					}
					return true
				}
				return false
			})

			collapseBtn.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
				cx := r.X + r.W*0.5
				cy := r.Y + r.H*0.5
				p.StrokePolyline([][2]float32{
					{cx - 2, cy - 4},
					{cx + 2.5, cy},
					{cx - 2, cy + 4},
				}, 1.4, fg)
			})
		})
}

func renderInspectorCard(c *mygoui.Context, pal theme.Palette, content func()) {
	mygoui.Column(c).
		FillWidth().
		Padding(theme.Spacing.SM).
		Gap(theme.Spacing.XS).
		Background(pal.SurfaceElevated).
		Border(1, pal.Border).
		Radius(theme.Radius.MD).
		Children(content)
}

func renderInspectorSectionHeader(c *mygoui.Context, pal theme.Palette, title string, right func()) {
	mygoui.Row(c).FillWidth().Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
		mygoui.Text(c, title).
			SingleLine().
			FontSize(theme.Typography.SizeXS).
			FontWeight(theme.Typography.WeightSemibold).
			TextColor(pal.TextMuted).
			Grow(1)
		if right != nil {
			right()
		}
	})
}

func renderInspectorKVRow(c *mygoui.Context, pal theme.Palette, label, value string, mono bool, valueColor mygoui.Color) {
	if valueColor == (mygoui.Color{}) {
		valueColor = pal.Text
	}
	mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
		mygoui.Text(c, label).
			SingleLine().
			FontSize(theme.Typography.SizeXS).
			TextColor(pal.TextMuted).
			Shrink(0)
		txt := mygoui.Text(c, value).
			SingleLine().
			TruncateMiddle().
			FontSize(theme.Typography.SizeXS).
			TextColor(valueColor).
			Grow(1).
			Shrink(1).
			MinWidth(0).
			TextAlign(mygoui.End)
		if mono {
			txt.Font(theme.Typography.MonoFamily).
				FontFeatures(theme.Typography.TabularNums)
		}
	})
}
