package ui

import (
	"fmt"
	"math"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/assets"
	"tiny-cut/internal/ui/components"
	"tiny-cut/internal/ui/theme"
)

type popoverOption struct {
	key, label string
	selected   bool
	onSelect   func()
}

// renderCompactPopoverPicker renders a monochrome badge trigger with an animated floating option list
// (shared by playback speed selector and timeline target-FPS selector).
func renderCompactPopoverPicker(
	c *mygoui.Context, pal theme.Palette,
	triggerKey, stateKey, animPrefix, ariaLabel, badgeText, tooltip, shortcut string,
	activeHighlight bool, options []popoverOption,
) {
	trigger := mygoui.Box(c).Key(triggerKey).
		MinWidth(theme.Spacing.SpeedBtnMinWidth).Height(theme.Spacing.SpeedBtnHeight).
		Padding(0, theme.Spacing.BadgePadX).Radius(theme.Radius.SM).Center().
		Role(mygoui.RoleButton).Label(ariaLabel).Cursor(mygoui.CursorPointer)

	openPtr := mygoui.Local(trigger, stateKey, func() bool { return false })
	hovered, pressed := trigger.Hovered(), trigger.Pressed()
	anim := components.HoverColorAnimation(pressed)

	targetBG, targetBorder, targetFG := mygoui.Transparent, mygoui.Transparent, pal.TextMuted
	switch {
	case activeHighlight:
		targetBG, targetBorder, targetFG = pal.BadgeBg, pal.BorderHover, pal.Text
		if pressed {
			targetBG = pal.ControlPressed
		} else if hovered || *openPtr {
			targetBG = pal.ControlHover
		}
	case pressed:
		targetBG, targetFG = pal.ControlPressed, pal.Text
	case hovered || *openPtr:
		targetBG, targetFG = pal.ControlHover, pal.Text
	}
	if bg := trigger.AnimateColor(animPrefix+"-bg", targetBG, anim); bg.A > 0 {
		trigger = trigger.Background(bg)
	}
	if bdr := trigger.AnimateColor(animPrefix+"-border", targetBorder, anim); bdr.A > 0 {
		trigger = trigger.Border(1, bdr)
	}
	fg := trigger.AnimateColor(animPrefix+"-fg", targetFG, anim)
	components.Tooltip(c, pal, trigger, tooltip, shortcut)

	services := c.Services()
	trigger.HandleInput(func(ev mygoui.InputEvent) bool {
		if ev.Kind == mygoui.InputPointerUp && ev.Button == 0 && !ev.Canceled {
			*openPtr = !*openPtr
			services.Invalidate()
			return true
		}
		return false
	})
	trigger.Children(func() {
		mygoui.Text(c, badgeText).SingleLine().Font(theme.Typography.MonoFamily).
			FontFeatures(theme.Typography.TabularNums).FontSize(theme.Typography.SizeXS).
			FontWeight(theme.Typography.WeightMedium).TextColor(fg)
	})

	target := float32(0)
	if *openPtr {
		target = 1
	}
	progress := trigger.Animate(animPrefix+"-popover-presence", target, theme.Motion.Fast)
	if !*openPtr && progress <= 0.001 {
		return
	}
	shadowAlpha := float32(0.14)
	if pal.Dark {
		shadowAlpha = 0.28
	}
	visible := true
	mygoui.PopoverBase(c, trigger, &visible, func(panel mygoui.Element) {
		scale := 0.94 + 0.06*progress
		panel.AttachTo(trigger, mygoui.AnchorTop, mygoui.AnchorBottom).Margin(0, 0, theme.Spacing.XS, 0).
			Width(theme.Spacing.SpeedPopoverWidth).Padding(theme.Spacing.XS).Gap(2).
			Background(pal.SurfaceElevated).Border(1, pal.Border).Radius(theme.Radius.MD).
			Shadow(0, 8, 20, 0, mygoui.RGBA(0, 0, 0, shadowAlpha*progress)).
			Opacity(progress).Scale(scale, scale).Translate(0, (1-progress)*6)
		if !*openPtr {
			panel.IgnoreInput(true)
		}
		for _, opt := range options {
			o := opt
			item := mygoui.Box(c).Key(o.key).FillWidth().Height(theme.Spacing.SpeedOptionHeight).
				Radius(theme.Radius.SM).Center().Role(mygoui.RoleButton).Label(o.label).Cursor(mygoui.CursorPointer)
			itemHover, itemPress := *openPtr && item.Hovered(), *openPtr && item.Pressed()
			itemAnim := components.HoverColorAnimation(itemPress)
			optBG, optFG := mygoui.Transparent, pal.TextMuted
			switch {
			case o.selected:
				optBG, optFG = pal.Accent, pal.AccentText
			case itemPress:
				optBG, optFG = pal.ControlPressed, pal.Text
			case itemHover:
				optBG, optFG = pal.ControlHover, pal.Text
			}
			if bg := item.AnimateColor(animPrefix+"-opt-bg", optBG, itemAnim); bg.A > 0 {
				item = item.Background(bg)
			}
			itemFG := item.AnimateColor(animPrefix+"-opt-fg", optFG, itemAnim)
			item.HandleInput(func(ev mygoui.InputEvent) bool {
				if *openPtr && ev.Kind == mygoui.InputPointerUp && ev.Button == 0 && !ev.Canceled {
					if o.onSelect != nil {
						o.onSelect()
					}
					*openPtr = false
					services.Invalidate()
					return true
				}
				return false
			})
			item.Children(func() {
				mygoui.Text(c, o.label).SingleLine().Font(theme.Typography.MonoFamily).
					FontFeatures(theme.Typography.TabularNums).FontSize(theme.Typography.SizeXS).
					FontWeight(theme.Typography.WeightMedium).TextColor(itemFG)
			})
		}
	})
	if !visible && *openPtr {
		*openPtr = false
		services.Invalidate()
	}
}

func renderTimecodePair(c *mygoui.Context, pal theme.Palette, cur, total time.Duration) {
	mygoui.Row(c).Shrink(0).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
		mygoui.Text(c, timeline.FormatTimecode(cur)).SingleLine().Font(theme.Typography.MonoFamily).
			FontFeatures(theme.Typography.TabularNums).FontSize(theme.Typography.SizeSM).
			FontWeight(theme.Typography.WeightMedium).TextColor(pal.Text)
		mygoui.Text(c, "/").SingleLine().Font(theme.Typography.MonoFamily).FontSize(theme.Typography.SizeSM).TextColor(pal.TextMuted)
		mygoui.Text(c, timeline.FormatTimecode(total)).SingleLine().Font(theme.Typography.MonoFamily).
			FontFeatures(theme.Typography.TabularNums).FontSize(theme.Typography.SizeSM).TextColor(pal.TextMuted)
	})
}

// RenderPreview renders the center low-latency video preview stage,
// optional standalone asset scrub bar, and compact transport controls.
func RenderPreview(c *mygoui.Context, s *PreviewState, pal theme.Palette, lang i18n.Language, allowShortcuts, showBackToTrackInBar bool) {
	if s == nil {
		return
	}
	if needNext, after := s.Tick(c.Now()); needNext {
		c.After(after)
	}

	volumeShortcutTriggered := false
	if allowShortcuts && !c.FocusTakesText() {
		if c.Shortcut(0, mygoui.KeySpace) && !c.ShortcutRepeated() {
			s.TogglePlay()
		}
		if c.Shortcut(0, mygoui.KeyLeft) {
			s.jumpWithMeta(-previewFineJumpStep, c.ShortcutRepeated(), c.Now())
		}
		if c.Shortcut(0, mygoui.KeyRight) {
			s.jumpWithMeta(previewFineJumpStep, c.ShortcutRepeated(), c.Now())
		}
		if c.Shortcut(mygoui.Ctrl, mygoui.KeyLeft) {
			s.StepFrame(-1)
		}
		if c.Shortcut(mygoui.Ctrl, mygoui.KeyRight) {
			s.StepFrame(1)
		}
		if c.Shortcut(mygoui.Shift, mygoui.KeyLeft) {
			s.jumpWithMeta(-previewJumpStep, c.ShortcutRepeated(), c.Now())
		}
		if c.Shortcut(mygoui.Shift, mygoui.KeyRight) {
			s.jumpWithMeta(previewJumpStep, c.ShortcutRepeated(), c.Now())
		}
		if c.Shortcut(0, mygoui.KeyUp) {
			s.StepVolume(previewVolumeStep)
			volumeShortcutTriggered = true
		}
		if c.Shortcut(0, mygoui.KeyDown) {
			s.StepVolume(-previewVolumeStep)
			volumeShortcutTriggered = true
		}
		if c.Shortcut(mygoui.Ctrl, mygoui.KeyUp) {
			s.StepRate(1)
		}
		if c.Shortcut(mygoui.Ctrl, mygoui.KeyDown) {
			s.StepRate(-1)
		}
		if c.Shortcut(mygoui.Shift, mygoui.KeyS) && !c.ShortcutRepeated() {
			s.TriggerSnapshot()
		}
	}

	mode := s.Mode()
	pos, total := s.CurrentTime()
	vp, playerReady, playing, fastForward, playErr := s.activeVideoSnapshot()
	scrubBmp := s.consumeScrubBitmap()
	vol, muted, effVol, rate := s.Volume(), s.Muted(), s.EffectiveVolume(), s.Rate()

	var (
		hasPlayableSource, hasAssetItem, hasMissing bool
		assetItem, missingAsset                     media.Asset
		trackClipID                                 string
	)
	if mode == PreviewModeAsset {
		if s.pool != nil {
			if a, ok := s.pool.AssetByID(s.ActiveAssetID()); ok {
				assetItem, hasAssetItem, hasPlayableSource = a, true, assetEligibleForTimeline(a)
				if a.IsMissing() {
					hasMissing, missingAsset = true, a
				}
			}
		}
	} else if s.track != nil && s.track.ClipCount() > 0 {
		if loc, ok := s.track.MapTimelineToClip(pos); ok {
			trackClipID = loc.Clip.ID
			if s.pool != nil {
				if a, aOK := s.pool.AssetByID(loc.Clip.AssetID); aOK {
					hasPlayableSource = assetEligibleForTimeline(a)
					if a.IsMissing() {
						hasMissing, missingAsset = true, a
					}
				} else {
					hasMissing = true
					missingAsset = media.Asset{ID: loc.Clip.AssetID, Name: loc.Clip.Name, Status: media.HealthError, ErrKind: media.ProbeErrFileNotFound}
				}
			}
		}
	}

	mygoui.Column(c).Fill().Background(pal.PreviewStageBg).Children(func() {
		renderPreviewStage(c, s, pal, lang, mode, vp, scrubBmp, playerReady, playing, fastForward, playErr,
			hasPlayableSource, hasAssetItem, assetItem, trackClipID, hasMissing, missingAsset)
		showScrub := mode == PreviewModeAsset && hasPlayableSource && total > 0
		showBackToTrack := showBackToTrackInBar && mode == PreviewModeAsset && s.track != nil && s.track.ClipCount() > 0
		renderPreviewControlBar(c, s, pal, lang, playing, hasPlayableSource, showScrub, showBackToTrack, volumeShortcutTriggered,
			pos, total, vol, muted, effVol, rate)
	})
}

func renderPreviewStage(
	c *mygoui.Context, s *PreviewState, pal theme.Palette, lang i18n.Language,
	mode PreviewMode, vp *mygoui.VideoPlayer, scrubBmp *mygoui.Bitmap,
	playerReady, playing, fastForward bool, playErr string,
	hasPlayableSource, hasAssetItem bool, assetItem media.Asset,
	trackClipID string, hasMissing bool, missingAsset media.Asset,
) {
	stage := mygoui.Box(c).Key("preview-stage").FillWidth().Grow(1).Clip().Background(pal.PreviewStageBg)
	if hasPlayableSource {
		stage.HandleInput(func(ev mygoui.InputEvent) bool {
			if ev.Kind == mygoui.InputPointerDown {
				return ev.Button == 0
			}
			if ev.Kind == mygoui.InputPointerUp && ev.Button == 0 && !ev.Canceled {
				s.TogglePlay()
				return true
			}
			return false
		})
	}
	stage.Children(func() {
		if hasPlayableSource {
			if vp != nil && ((playing && !fastForward) || scrubBmp == nil) {
				mygoui.Video(c, vp).Fill().Fit(mygoui.Contain)
			}
			if scrubBmp != nil {
				mygoui.Image(c, scrubBmp).Absolute().Left(0).Top(0).Fill().Background(pal.PreviewStageBg).Fit(mygoui.Contain).IgnoreInput(true)
			}
		}
		switch {
		case hasMissing:
			renderPreviewMissingMedia(c, s, pal, lang, mode, missingAsset, trackClipID)
		case playErr != "":
			mygoui.Column(c).Fill().Center().Padding(theme.Spacing.LG).Gap(theme.Spacing.SM).Children(func() {
				mygoui.Text(c, i18n.Tf(lang, i18n.KeyPreviewPlaybackError, playErr)).FontSize(theme.Typography.SizeSM).TextColor(pal.Danger)
			})
		case hasPlayableSource && scrubBmp == nil && vp != nil && !playerReady:
			mygoui.Row(c).Absolute().Left(0).Right(0).Bottom(theme.Spacing.MD).Center().Gap(theme.Spacing.XS).IgnoreInput(true).Children(func() {
				components.Spinner(c, pal, theme.Spacing.SpinnerSizeSM, i18n.T(lang, i18n.KeyPreviewLoading), true)
				mygoui.Text(c, i18n.T(lang, i18n.KeyPreviewLoading)).FontSize(theme.Typography.SizeXS).TextColor(pal.TextMuted)
			})
		case !hasPlayableSource && mode == PreviewModeAsset && hasAssetItem:
			mygoui.Column(c).Fill().Center().Padding(theme.Spacing.LG).Gap(theme.Spacing.SM).Children(func() {
				mygoui.Text(c, assetItem.Name).FontSize(theme.Typography.SizeMD).FontWeight(theme.Typography.WeightMedium).TextColor(pal.Text)
				switch assetItem.Status {
				case media.HealthPending:
					mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
						label := i18n.T(lang, i18n.KeyMediaProbing)
						components.Spinner(c, pal, theme.Spacing.SpinnerSizeSM, label, true)
						mygoui.Text(c, label).FontSize(theme.Typography.SizeSM).TextColor(pal.TextMuted)
					})
				case media.HealthError:
					mygoui.Text(c, i18n.T(lang, probeErrorKey(assetItem.ErrKind))).FontSize(theme.Typography.SizeSM).TextColor(pal.Danger)
				}
			})
		case !hasPlayableSource:
			mygoui.Column(c).Fill().Center().Padding(theme.Spacing.LG).Gap(theme.Spacing.SM).Children(func() {
				mygoui.Icon(c, assets.MarkSVG()).Size(theme.Spacing.EmptyIconSize, theme.Spacing.EmptyIconSize).TextColor(pal.TextMuted)
				mygoui.Text(c, i18n.T(lang, i18n.KeyPreviewEmptyTitle)).FontSize(theme.Typography.SizeBase).TextColor(pal.TextMuted)
			})
		}
	})
}

func renderPreviewMissingMedia(c *mygoui.Context, s *PreviewState, pal theme.Palette, lang i18n.Language, mode PreviewMode, asset media.Asset, clipID string) {
	mygoui.Column(c).Fill().Center().Padding(theme.Spacing.LG).Gap(theme.Spacing.SM).Children(func() {
		mygoui.Text(c, asset.Name).FontSize(theme.Typography.SizeMD).FontWeight(theme.Typography.WeightMedium).TextColor(pal.Text)
		mygoui.Text(c, i18n.T(lang, i18n.KeyMediaMissingBadge)).FontSize(theme.Typography.SizeSM).FontWeight(theme.Typography.WeightMedium).TextColor(pal.Danger)
		if asset.Path != "" {
			mygoui.Text(c, asset.Path).SingleLine().TruncateMiddle().Font(theme.Typography.MonoFamily).FontSize(theme.Typography.SizeXS).TextColor(pal.TextMuted)
		}
		mygoui.Row(c).Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
			if asset.ID != "" && s.onRelocateAsset != nil && components.Button(c, pal, i18n.T(lang, i18n.KeyMediaRelocate), components.ButtonOptions{Variant: components.ButtonPrimary, Size: components.ButtonSizeSM}).Clicked() {
				s.onRelocateAsset(asset.ID)
			}
			if mode == PreviewModeTrack && clipID != "" && s.onRemoveMissingClip != nil {
				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineRemoveClip), components.ButtonOptions{Variant: components.ButtonDefault, Size: components.ButtonSizeSM}).Clicked() {
					s.onRemoveMissingClip(clipID)
				}
			} else if asset.ID != "" && s.onRemoveMissingAsset != nil {
				if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaBinRemove), components.ButtonOptions{Variant: components.ButtonDefault, Size: components.ButtonSizeSM}).Clicked() {
					s.onRemoveMissingAsset(asset.ID)
				}
			}
		})
	})
}

func renderPreviewControlBar(
	c *mygoui.Context, s *PreviewState, pal theme.Palette, lang i18n.Language,
	playing, enabled, showScrub, showBackToTrack, volumeShortcutTriggered bool,
	pos, total time.Duration, vol float64, muted bool, effVol, rate float64,
) {
	mygoui.Row(c).FillWidth().Height(theme.Spacing.PreviewControlBarHeight).Padding(0, theme.Spacing.MD).
		Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Background(pal.Surface).BorderWidth(1, 0, 0, 0).BorderColor(pal.Border).
		Children(func() {
			mygoui.Row(c).Shrink(0).AlignItems(mygoui.Center).Children(func() {
				playLabel, playTooltip := i18n.T(lang, i18n.KeyPreviewPlay), i18n.T(lang, i18n.KeyTooltipPreviewPlay)
				if playing {
					playLabel, playTooltip = i18n.T(lang, i18n.KeyPreviewPause), i18n.T(lang, i18n.KeyTooltipPreviewPause)
				}
				transportIconButton(c, pal, "preview-play", playLabel, playTooltip, "Space", true, !enabled, s.TogglePlay,
					func(p *mygoui.Painter, r mygoui.Rect, fg mygoui.Color) {
						if playing {
							drawPauseIcon(p, r, fg)
						} else {
							drawPlayIcon(p, r, fg)
						}
					})
			})
			renderTimecodePair(c, pal, pos, total)
			if showBackToTrack && components.Button(c, pal, i18n.T(lang, i18n.KeyPreviewBackToTrack), components.ButtonOptions{
				Key: "preview-back-to-track", Variant: components.ButtonDefault, Size: components.ButtonSize2XS,
				Tooltip: i18n.T(lang, i18n.KeyTooltipPreviewBackToTrack),
			}).Clicked() {
				s.EnterTrackMode()
			}
			if showScrub {
				posSec, totalSec, now := pos.Seconds(), max(total.Seconds(), 0.001), c.Now()
				mygoui.Row(c).Key("preview-asset-scrub").Grow(1).Shrink(1).MinWidth(0).AlignItems(mygoui.Center).Children(func() {
					components.Slider(c, pal, &posSec, 0, totalSec, components.SliderOptions{
						FillWidth: true, Height: theme.Spacing.SliderHeight, Label: i18n.T(lang, i18n.KeyPreviewAssetScrub), NonFocusable: true,
						OnChange: func(v float64, final bool) {
							s.ScrubAsset(time.Duration(math.Round(v*float64(time.Second))), now, final)
						},
					})
				})
			} else {
				mygoui.Box(c).Grow(1)
			}
			mygoui.Row(c).Shrink(0).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
				transportIconButton(c, pal, "preview-snapshot", i18n.T(lang, i18n.KeyPreviewSnapshot),
					i18n.T(lang, i18n.KeyTooltipPreviewSnapshot), "Shift+S", false, !enabled || s.SnapshotBusy(), s.TriggerSnapshot, drawSnapshotIcon)
				mygoui.Box(c).Width(1).Height(14).Background(pal.Border)
				renderPlaybackSpeedControl(c, s, pal, lang, rate)
				renderVolumeControl(c, s, pal, lang, vol, muted, effVol, volumeShortcutTriggered)
			})
		})
}

const (
	volumeHoverCloseGrace      = 140 * time.Millisecond
	volumeShortcutHoldDuration = 1100 * time.Millisecond
)

type volumeHoverState struct {
	open, dragging         bool
	leaveAt, shortcutUntil time.Time
}

func renderVolumeControl(c *mygoui.Context, s *PreviewState, pal theme.Palette, lang i18n.Language, vol float64, muted bool, effVol float64, volumeShortcutTriggered bool) {
	muteLabel, muteTooltip := i18n.T(lang, i18n.KeyPreviewMute), i18n.T(lang, i18n.KeyTooltipPreviewMute)
	if muted || effVol == 0 {
		muteLabel, muteTooltip = i18n.T(lang, i18n.KeyPreviewUnmute), i18n.T(lang, i18n.KeyTooltipPreviewUnmute)
	}
	size := theme.Spacing.TransportBtnSize
	trigger := mygoui.Box(c).Key("preview-mute").Size(size, size).Radius(theme.Radius.MD).Center().
		Role(mygoui.RoleButton).Label(muteLabel).Description(muteTooltip + " (↑/↓)").Cursor(mygoui.CursorPointer)
	st := mygoui.Local(trigger, "volume-hover", func() volumeHoverState { return volumeHoverState{} })
	now := c.Now()
	if volumeShortcutTriggered {
		st.shortcutUntil, st.open, st.leaveAt = now.Add(volumeShortcutHoldDuration), true, time.Time{}
		c.After(volumeShortcutHoldDuration)
	}
	shortcutActive := !st.shortcutUntil.IsZero() && now.Before(st.shortcutUntil)
	triggerHover, pressed := trigger.Hovered(), trigger.Pressed()
	if triggerHover || st.dragging || shortcutActive {
		st.open, st.leaveAt = true, time.Time{}
	}
	anim := components.HoverColorAnimation(pressed)
	targetBG, targetFG := mygoui.Transparent, pal.TextMuted
	switch {
	case pressed:
		targetBG, targetFG = pal.ControlPressed, pal.Text
	case triggerHover || st.open:
		targetBG, targetFG = pal.ControlHover, pal.Text
	}
	if bg := trigger.AnimateColor("vol-btn-bg", targetBG, anim); bg.A > 0 {
		trigger = trigger.Background(bg)
	}
	fg := trigger.AnimateColor("vol-btn-fg", targetFG, anim)
	handleScroll := func(ev mygoui.InputEvent) bool {
		if ev.Kind != mygoui.InputScroll || ev.DY == 0 {
			return false
		}
		if ev.DY < 0 {
			s.StepVolume(previewVolumeStep)
		} else {
			s.StepVolume(-previewVolumeStep)
		}
		return true
	}
	trigger.HandleInput(func(ev mygoui.InputEvent) bool {
		if ev.Kind == mygoui.InputPointerUp && ev.Button == 0 && !ev.Canceled {
			s.ToggleMute()
			return true
		}
		return handleScroll(ev)
	})
	trigger.Draw(func(p *mygoui.Painter, r mygoui.Rect) { drawVolumeIcon(p, r, fg, muted || effVol == 0) })

	target := float32(0)
	if st.open {
		target = 1
	}
	progress := trigger.Animate("volume-popover-presence", target, theme.Motion.Fast)
	if !st.open && progress <= 0.001 {
		return
	}
	shadowAlpha := float32(0.14)
	if pal.Dark {
		shadowAlpha = 0.28
	}
	services := c.Services()
	outerHover := false
	mygoui.Overlay(c, func() {
		scale := 0.94 + 0.06*progress
		outer := mygoui.Box(c).Key("volume-popover-bridge").AttachTo(trigger, mygoui.AnchorTop, mygoui.AnchorBottom).Padding(0, 0, theme.Spacing.XS, 0)
		if !st.open {
			outer = outer.IgnoreInput(true)
		}
		if st.open && outer.OverlayShortcut(0, mygoui.KeyEscape) {
			*st = volumeHoverState{}
			services.Invalidate()
		}
		outer.HandleInput(handleScroll)
		sliderVal := vol
		if muted {
			sliderVal = 0
		}
		outer.Children(func() {
			mygoui.Column(c).Key("volume-popover-card").Width(theme.Spacing.VolumePopoverWidth).
				Padding(theme.Spacing.SM, theme.Spacing.XS).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).
				Background(pal.SurfaceElevated).Border(1, pal.Border).Radius(theme.Radius.MD).
				Shadow(0, 8, 20, 0, mygoui.RGBA(0, 0, 0, shadowAlpha*progress)).
				Opacity(progress).Scale(scale, scale).Translate(0, (1-progress)*6).
				Children(func() {
					mygoui.Text(c, fmt.Sprintf("%.0f%%", effVol*100)).SingleLine().Font(theme.Typography.MonoFamily).
						FontFeatures(theme.Typography.TabularNums).FontSize(theme.Typography.SizeXS).TextColor(pal.TextMuted)
					components.Slider(c, pal, &sliderVal, 0, 1, components.SliderOptions{
						Vertical: true, Width: theme.Spacing.SliderHeight, Height: theme.Spacing.VolumeSliderHeight,
						Step: 0.02, Label: i18n.T(lang, i18n.KeyPreviewVolume), NonFocusable: true, CutoutBg: pal.SurfaceElevated,
						OnDragChange: func(dragging bool) {
							st.dragging = dragging
							if dragging {
								st.open, st.leaveAt, st.shortcutUntil = true, time.Time{}, time.Time{}
							}
							services.Invalidate()
						},
						OnChange: func(v float64, _ bool) { s.SetVolume(v) },
					})
				})
		})
		outerHover = outer.Hovered()
	})
	if st.open {
		switch {
		case triggerHover || outerHover || st.dragging:
			st.leaveAt, st.shortcutUntil = time.Time{}, time.Time{}
		case shortcutActive:
			c.After(st.shortcutUntil.Sub(now))
		case !st.shortcutUntil.IsZero():
			st.shortcutUntil, st.open, st.leaveAt = time.Time{}, false, time.Time{}
			services.Invalidate()
		case st.leaveAt.IsZero():
			st.leaveAt = now
			c.After(volumeHoverCloseGrace)
		case now.Sub(st.leaveAt) >= volumeHoverCloseGrace:
			st.open, st.leaveAt = false, time.Time{}
			services.Invalidate()
		default:
			c.After(volumeHoverCloseGrace - now.Sub(st.leaveAt))
		}
	}
}

func renderPlaybackSpeedControl(c *mygoui.Context, s *PreviewState, pal theme.Palette, lang i18n.Language, rate float64) {
	opts := make([]popoverOption, len(PlaybackRatePresets))
	for i, preset := range PlaybackRatePresets {
		p := preset
		lbl := FormatPlaybackRate(p)
		opts[i] = popoverOption{key: "speed-opt-" + lbl, label: lbl, selected: math.Abs(rate-p) <= 0.001, onSelect: func() { s.SetRate(p) }}
	}
	renderCompactPopoverPicker(c, pal, "preview-speed-trigger", "speed-open", "speed",
		i18n.T(lang, i18n.KeyPreviewSpeed), FormatPlaybackRate(rate),
		i18n.T(lang, i18n.KeyTooltipPreviewSpeed), "Ctrl+↑/↓", math.Abs(rate-1.0) > 0.001, opts)
}

func transportIconButton(
	c *mygoui.Context, pal theme.Palette, key, label, tooltip, shortcut string,
	primary, disabled bool, onClick func(), drawIcon func(p *mygoui.Painter, r mygoui.Rect, fg mygoui.Color),
) {
	size := theme.Spacing.TransportBtnSize
	buildBtn := func(keyed bool) mygoui.Element {
		btnCtx := c
		if keyed && key != "" {
			btnCtx = c.Key(key)
		}
		btn := mygoui.Box(btnCtx).Size(size, size).Radius(theme.Radius.MD).Center().Role(mygoui.RoleButton).Disabled(disabled)
		if label != "" {
			btn = btn.Label(label)
		}
		if !disabled {
			btn = btn.Cursor(mygoui.CursorPointer)
		}
		hovered, pressed := !disabled && btn.Hovered(), !disabled && btn.Pressed()
		anim := components.HoverColorAnimation(pressed)
		targetBG, targetBorder, targetFG, hasBorder := mygoui.Transparent, mygoui.Transparent, pal.TextMuted, false
		switch {
		case primary && disabled:
			hasBorder, targetBG, targetBorder = true, pal.SurfaceElevated, pal.Border
		case primary:
			targetBG, targetFG = pal.Accent, pal.AccentText
			if pressed {
				targetBG = pal.AccentPressed
			} else if hovered {
				targetBG = pal.AccentHover
			}
		case !disabled:
			if pressed {
				targetBG, targetFG = pal.ControlPressed, pal.Text
			} else if hovered {
				targetBG, targetFG = pal.ControlHover, pal.Text
			}
		}
		if bg := btn.AnimateColor("tbtn-bg", targetBG, anim); bg.A > 0 {
			btn = btn.Background(bg)
		}
		if hasBorder {
			btn = btn.Border(1, btn.AnimateColor("tbtn-border", targetBorder, anim))
		}
		fg := btn.AnimateColor("tbtn-fg", targetFG, anim)
		if !disabled && onClick != nil {
			btn.HandleInput(func(ev mygoui.InputEvent) bool {
				if ev.Kind == mygoui.InputPointerUp && ev.Button == 0 && !ev.Canceled {
					onClick()
					return true
				}
				return false
			})
		}
		btn.Draw(func(p *mygoui.Painter, r mygoui.Rect) { drawIcon(p, r, fg) })
		return btn
	}
	if tooltip != "" || shortcut != "" {
		wrapCtx := c
		if key != "" {
			wrapCtx = c.Key(key)
		}
		wrap := mygoui.Box(wrapCtx).Shrink(0)
		var btn mygoui.Element
		wrap.Children(func() { btn = buildBtn(false) })
		if disabled {
			components.Tooltip(c, pal, wrap, tooltip, shortcut)
		} else {
			components.Tooltip(c, pal, btn, tooltip, shortcut)
		}
		return
	}
	buildBtn(true)
}

func drawPlayIcon(p *mygoui.Painter, r mygoui.Rect, fg mygoui.Color) {
	cx, cy := r.X+r.W*0.5+0.8, r.Y+r.H*0.5
	p.FillPath((&mygoui.Path{}).MoveTo(cx-3.8, cy-4.8).LineTo(cx+4.8, cy).LineTo(cx-3.8, cy+4.8).Close(), fg)
}

func drawPauseIcon(p *mygoui.Painter, r mygoui.Rect, fg mygoui.Color) {
	cx, cy := r.X+r.W*0.5, r.Y+r.H*0.5
	p.Fill(mygoui.Rect{X: cx - 4.2, Y: cy - 4.5, W: 3, H: 9}, fg, 0.8)
	p.Fill(mygoui.Rect{X: cx + 1.2, Y: cy - 4.5, W: 3, H: 9}, fg, 0.8)
}

func drawVolumeIcon(p *mygoui.Painter, r mygoui.Rect, fg mygoui.Color, muted bool) {
	cx, cy := r.X+r.W*0.5, r.Y+r.H*0.5
	cone := (&mygoui.Path{}).MoveTo(cx-6.5, cy-2.2).LineTo(cx-3.5, cy-2.2).LineTo(cx+0.5, cy-5.5).
		LineTo(cx+0.5, cy+5.5).LineTo(cx-3.5, cy+2.2).LineTo(cx-6.5, cy+2.2).Close()
	p.FillPath(cone, fg)
	if muted {
		p.Line(cx+2.5, cy-3, cx+6.5, cy+3, 1.4, fg)
		p.Line(cx+6.5, cy-3, cx+2.5, cy+3, 1.4, fg)
		return
	}
	p.StrokePolyline([][2]float32{{cx + 2.5, cy - 2.5}, {cx + 3.8, cy}, {cx + 2.5, cy + 2.5}}, 1.3, fg)
	p.StrokePolyline([][2]float32{{cx + 4.8, cy - 4.5}, {cx + 6.6, cy}, {cx + 4.8, cy + 4.5}}, 1.3, fg)
}

func drawSnapshotIcon(p *mygoui.Painter, r mygoui.Rect, fg mygoui.Color) {
	cx, cy := r.X+r.W*0.5, r.Y+r.H*0.5
	p.Stroke(mygoui.Rect{X: cx - 6.5, Y: cy - 3.5, W: 13, H: 8.5}, fg, 1.5, 1.3)
	p.FillPath((&mygoui.Path{}).MoveTo(cx-2.8, cy-3.5).LineTo(cx-1.8, cy-5.5).LineTo(cx+1.8, cy-5.5).LineTo(cx+2.8, cy-3.5).Close(), fg)
	p.Stroke(mygoui.Rect{X: cx - 2.4, Y: cy - 1.6, W: 4.8, H: 4.8}, fg, 2.4, 1.3)
}
