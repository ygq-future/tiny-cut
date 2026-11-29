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

// RenderPreview renders the center low-latency video preview stage,
// optional standalone asset scrub bar, and compact transport controls.
func RenderPreview(
	c *mygoui.Context,
	s *PreviewState,
	pal theme.Palette,
	lang i18n.Language,
	allowShortcuts bool,
	showBackToTrackInBar bool,
) {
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
			s.Jump(-previewFineJumpStep)
		}
		if c.Shortcut(0, mygoui.KeyRight) {
			s.Jump(previewFineJumpStep)
		}
		if c.Shortcut(mygoui.Ctrl, mygoui.KeyLeft) {
			s.StepFrame(-1)
		}
		if c.Shortcut(mygoui.Ctrl, mygoui.KeyRight) {
			s.StepFrame(1)
		}
		if c.Shortcut(mygoui.Shift, mygoui.KeyLeft) {
			s.Jump(-previewJumpStep)
		}
		if c.Shortcut(mygoui.Shift, mygoui.KeyRight) {
			s.Jump(previewJumpStep)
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
	vol := s.Volume()
	muted := s.Muted()
	effVol := s.EffectiveVolume()
	rate := s.Rate()

	var (
		hasPlayableSource bool
		assetItem         media.Asset
		hasAssetItem      bool
		trackClipID       string
		hasMissing        bool
		missingAsset      media.Asset
	)
	if mode == PreviewModeAsset {
		if s.pool != nil {
			if a, ok := s.pool.AssetByID(s.ActiveAssetID()); ok {
				assetItem = a
				hasAssetItem = true
				hasPlayableSource = assetEligibleForTimeline(a)
				if a.IsMissing() {
					hasMissing = true
					missingAsset = a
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
						hasMissing = true
						missingAsset = a
					}
				} else {
					hasMissing = true
					missingAsset = media.Asset{ID: loc.Clip.AssetID, Name: loc.Clip.Name, Status: media.HealthError, ErrKind: media.ProbeErrFileNotFound}
				}
			}
		}
	}

	mygoui.Column(c).Fill().Background(pal.PreviewStageBg).Children(func() {
		renderPreviewStage(
			c, s, pal, lang,
			mode, vp, scrubBmp, playerReady, playing, fastForward, playErr,
			hasPlayableSource, hasAssetItem, assetItem,
			trackClipID,
			hasMissing, missingAsset,
		)
		showScrub := mode == PreviewModeAsset && hasPlayableSource && total > 0
		showBackToTrack := showBackToTrackInBar && mode == PreviewModeAsset && s.track != nil && s.track.ClipCount() > 0
		renderPreviewControlBar(
			c, s, pal, lang,
			playing, hasPlayableSource, showScrub, showBackToTrack, volumeShortcutTriggered,
			pos, total,
			vol, muted, effVol, rate,
		)
	})
}

func renderPreviewStage(
	c *mygoui.Context,
	s *PreviewState,
	pal theme.Palette,
	lang i18n.Language,
	mode PreviewMode,
	vp *mygoui.VideoPlayer,
	scrubBmp *mygoui.Bitmap,
	playerReady bool,
	playing bool,
	fastForward bool,
	playErr string,
	hasPlayableSource bool,
	hasAssetItem bool,
	assetItem media.Asset,
	trackClipID string,
	hasMissing bool,
	missingAsset media.Asset,
) {
	stage := mygoui.Box(c).
		Key("preview-stage").
		FillWidth().
		Grow(1).
		Clip().
		Background(pal.PreviewStageBg)

	if hasPlayableSource {
		stage.HandleInput(func(ev mygoui.InputEvent) bool {
			switch ev.Kind {
			case mygoui.InputPointerDown:
				return ev.Button == 0
			case mygoui.InputPointerUp:
				if ev.Button == 0 && !ev.Canceled {
					s.TogglePlay()
					return true
				}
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
				mygoui.Image(c, scrubBmp).
					Absolute().
					Left(0).
					Top(0).
					Fill().
					Background(pal.PreviewStageBg).
					Fit(mygoui.Contain).
					IgnoreInput(true)
			}
		}

		switch {
		case hasMissing:
			renderPreviewMissingMedia(c, s, pal, lang, mode, missingAsset, trackClipID)
		case playErr != "":
			mygoui.Column(c).Fill().Center().Padding(theme.Spacing.LG).Gap(theme.Spacing.SM).Children(func() {
				mygoui.Text(c, i18n.Tf(lang, i18n.KeyPreviewPlaybackError, playErr)).
					FontSize(theme.Typography.SizeSM).
					TextColor(pal.Danger)
			})
		case hasPlayableSource && scrubBmp == nil && vp != nil && !playerReady:
			mygoui.Row(c).
				Absolute().
				Left(0).
				Right(0).
				Bottom(theme.Spacing.MD).
				Center().
				Gap(theme.Spacing.XS).
				IgnoreInput(true).
				Children(func() {
					components.Spinner(c, pal, theme.Spacing.SpinnerSizeSM, i18n.T(lang, i18n.KeyPreviewLoading), true)
					mygoui.Text(c, i18n.T(lang, i18n.KeyPreviewLoading)).
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.TextMuted)
				})
		case !hasPlayableSource && mode == PreviewModeAsset && hasAssetItem:
			renderPreviewAssetStatusEmpty(c, pal, lang, assetItem)
		case !hasPlayableSource:
			renderPreviewEmptyStage(c, pal, lang)
		}
	})
}

func renderPreviewAssetStatusEmpty(
	c *mygoui.Context,
	pal theme.Palette,
	lang i18n.Language,
	asset media.Asset,
) {
	mygoui.Column(c).Fill().Center().Padding(theme.Spacing.LG).Gap(theme.Spacing.SM).Children(func() {
		mygoui.Text(c, asset.Name).
			FontSize(theme.Typography.SizeMD).
			FontWeight(theme.Typography.WeightMedium).
			TextColor(pal.Text)

		switch asset.Status {
		case media.HealthPending:
			mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
				label := i18n.T(lang, i18n.KeyMediaProbing)
				components.Spinner(c, pal, theme.Spacing.SpinnerSizeSM, label, true)
				mygoui.Text(c, label).
					FontSize(theme.Typography.SizeSM).
					TextColor(pal.TextMuted)
			})
		case media.HealthError:
			mygoui.Text(c, i18n.T(lang, probeErrorKey(asset.ErrKind))).
				FontSize(theme.Typography.SizeSM).
				TextColor(pal.Danger)
		}
	})
}

func renderPreviewMissingMedia(
	c *mygoui.Context,
	s *PreviewState,
	pal theme.Palette,
	lang i18n.Language,
	mode PreviewMode,
	asset media.Asset,
	clipID string,
) {
	mygoui.Column(c).Fill().Center().Padding(theme.Spacing.LG).Gap(theme.Spacing.SM).Children(func() {
		mygoui.Text(c, asset.Name).
			FontSize(theme.Typography.SizeMD).
			FontWeight(theme.Typography.WeightMedium).
			TextColor(pal.Text)

		mygoui.Text(c, i18n.T(lang, i18n.KeyMediaMissingBadge)).
			FontSize(theme.Typography.SizeSM).
			FontWeight(theme.Typography.WeightMedium).
			TextColor(pal.Danger)

		if asset.Path != "" {
			mygoui.Text(c, asset.Path).
				SingleLine().
				TruncateMiddle().
				Font(theme.Typography.MonoFamily).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.TextMuted)
		}

		mygoui.Row(c).Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
			if asset.ID != "" && s.onRelocateAsset != nil {
				if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaRelocate), components.ButtonOptions{
					Variant: components.ButtonPrimary,
					Size:    components.ButtonSizeSM,
				}).Clicked() {
					s.onRelocateAsset(asset.ID)
				}
			}
			if mode == PreviewModeTrack && clipID != "" && s.onRemoveMissingClip != nil {
				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineRemoveClip), components.ButtonOptions{
					Variant: components.ButtonDefault,
					Size:    components.ButtonSizeSM,
				}).Clicked() {
					s.onRemoveMissingClip(clipID)
				}
			} else if asset.ID != "" && s.onRemoveMissingAsset != nil {
				if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaBinRemove), components.ButtonOptions{
					Variant: components.ButtonDefault,
					Size:    components.ButtonSizeSM,
				}).Clicked() {
					s.onRemoveMissingAsset(asset.ID)
				}
			}
		})
	})
}

func renderPreviewEmptyStage(c *mygoui.Context, pal theme.Palette, lang i18n.Language) {
	mygoui.Column(c).Fill().Center().Padding(theme.Spacing.LG).Gap(theme.Spacing.SM).Children(func() {
		mygoui.Icon(c, assets.MarkSVG()).
			Size(theme.Spacing.EmptyIconSize, theme.Spacing.EmptyIconSize).
			TextColor(pal.TextMuted)
		mygoui.Text(c, i18n.T(lang, i18n.KeyPreviewEmptyTitle)).
			FontSize(theme.Typography.SizeBase).
			TextColor(pal.TextMuted)
	})
}

func renderPreviewControlBar(
	c *mygoui.Context,
	s *PreviewState,
	pal theme.Palette,
	lang i18n.Language,
	playing bool,
	enabled bool,
	showScrub bool,
	showBackToTrack bool,
	volumeShortcutTriggered bool,
	pos time.Duration,
	total time.Duration,
	vol float64,
	muted bool,
	effVol float64,
	rate float64,
) {
	mygoui.Row(c).
		FillWidth().
		Height(theme.Spacing.PreviewControlBarHeight).
		Padding(0, theme.Spacing.MD).
		Gap(theme.Spacing.SM).
		AlignItems(mygoui.Center).
		Background(pal.Surface).
		BorderWidth(1, 0, 0, 0).
		BorderColor(pal.Border).
		Children(func() {
			// Left: play/pause + tabular timecode
			mygoui.Row(c).Shrink(0).AlignItems(mygoui.Center).Children(func() {
				playLabel := i18n.T(lang, i18n.KeyPreviewPlay)
				playTooltip := i18n.T(lang, i18n.KeyTooltipPreviewPlay)
				if playing {
					playLabel = i18n.T(lang, i18n.KeyPreviewPause)
					playTooltip = i18n.T(lang, i18n.KeyTooltipPreviewPause)
				}
				transportIconButton(c, pal, "preview-play",
					playLabel, playTooltip, "Space",
					true, !enabled,
					func() { s.TogglePlay() },
					func(p *mygoui.Painter, r mygoui.Rect, fg mygoui.Color) {
						if playing {
							drawPauseIcon(p, r, fg)
						} else {
							drawPlayIcon(p, r, fg)
						}
					})
			})

			mygoui.Row(c).Shrink(0).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
				mygoui.Text(c, timeline.FormatTimecode(pos)).
					SingleLine().
					Font(theme.Typography.MonoFamily).
					FontFeatures(theme.Typography.TabularNums).
					FontSize(theme.Typography.SizeSM).
					FontWeight(theme.Typography.WeightMedium).
					TextColor(pal.Text)

				mygoui.Text(c, "/").
					SingleLine().
					Font(theme.Typography.MonoFamily).
					FontSize(theme.Typography.SizeSM).
					TextColor(pal.TextMuted)

				mygoui.Text(c, timeline.FormatTimecode(total)).
					SingleLine().
					Font(theme.Typography.MonoFamily).
					FontFeatures(theme.Typography.TabularNums).
					FontSize(theme.Typography.SizeSM).
					TextColor(pal.TextMuted)
			})

			if showBackToTrack {
				if components.Button(c, pal, i18n.T(lang, i18n.KeyPreviewBackToTrack), components.ButtonOptions{
					Key:     "preview-back-to-track",
					Variant: components.ButtonDefault,
					Size:    components.ButtonSize2XS,
					Tooltip: i18n.T(lang, i18n.KeyTooltipPreviewBackToTrack),
				}).Clicked() {
					s.EnterTrackMode()
				}
			}

			if showScrub {
				posSec := pos.Seconds()
				totalSec := max(total.Seconds(), 0.001)
				now := c.Now()
				mygoui.Row(c).
					Key("preview-asset-scrub").
					Grow(1).
					Shrink(1).
					MinWidth(0).
					AlignItems(mygoui.Center).
					Children(func() {
						components.Slider(c, pal, &posSec, 0, totalSec, components.SliderOptions{
							FillWidth:    true,
							Height:       theme.Spacing.SliderHeight,
							Label:        i18n.T(lang, i18n.KeyPreviewAssetScrub),
							NonFocusable: true,
							OnChange: func(v float64, final bool) {
								targetTime := time.Duration(math.Round(v * float64(time.Second)))
								s.ScrubAsset(targetTime, now, final)
							},
						})
					})
			} else {
				mygoui.Box(c).Grow(1)
			}

			// Right: snapshot, playback speed selector, hover vertical volume control
			mygoui.Row(c).Shrink(0).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
				transportIconButton(c, pal, "preview-snapshot",
					i18n.T(lang, i18n.KeyPreviewSnapshot),
					i18n.T(lang, i18n.KeyTooltipPreviewSnapshot),
					"Shift+S",
					false, !enabled || s.SnapshotBusy(),
					func() { s.TriggerSnapshot() },
					func(p *mygoui.Painter, r mygoui.Rect, fg mygoui.Color) {
						drawSnapshotIcon(p, r, fg)
					})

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
	open          bool
	dragging      bool
	leaveAt       time.Time
	shortcutUntil time.Time
}

func renderVolumeControl(
	c *mygoui.Context,
	s *PreviewState,
	pal theme.Palette,
	lang i18n.Language,
	vol float64,
	muted bool,
	effVol float64,
	volumeShortcutTriggered bool,
) {
	muteLabel := i18n.T(lang, i18n.KeyPreviewMute)
	muteTooltip := i18n.T(lang, i18n.KeyTooltipPreviewMute)
	if muted || effVol == 0 {
		muteLabel = i18n.T(lang, i18n.KeyPreviewUnmute)
		muteTooltip = i18n.T(lang, i18n.KeyTooltipPreviewUnmute)
	}

	size := theme.Spacing.TransportBtnSize
	trigger := mygoui.Box(c).
		Key("preview-mute").
		Size(size, size).
		Radius(theme.Radius.MD).
		Center().
		Role(mygoui.RoleButton).
		Label(muteLabel).
		Description(muteTooltip + " (↑/↓)").
		Cursor(mygoui.CursorPointer)

	st := mygoui.Local(trigger, "volume-hover", func() volumeHoverState {
		return volumeHoverState{}
	})
	now := c.Now()
	if volumeShortcutTriggered {
		st.shortcutUntil = now.Add(volumeShortcutHoldDuration)
		st.open = true
		st.leaveAt = time.Time{}
		c.After(volumeShortcutHoldDuration)
	}
	shortcutActive := !st.shortcutUntil.IsZero() && now.Before(st.shortcutUntil)

	triggerHover := trigger.Hovered()
	pressed := trigger.Pressed()
	if triggerHover || st.dragging || shortcutActive {
		st.open = true
		st.leaveAt = time.Time{}
	}

	anim := components.HoverColorAnimation(pressed)
	targetBG := mygoui.Transparent
	targetFG := pal.TextMuted
	switch {
	case pressed:
		targetBG = pal.ControlPressed
		targetFG = pal.Text
	case triggerHover || st.open:
		targetBG = pal.ControlHover
		targetFG = pal.Text
	}
	animBG := trigger.AnimateColor("vol-btn-bg", targetBG, anim)
	if animBG.A > 0 {
		trigger = trigger.Background(animBG)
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
	trigger.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
		drawVolumeIcon(p, r, fg, muted || effVol == 0)
	})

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
		offsetY := (1 - progress) * 6

		outer := mygoui.Box(c).
			Key("volume-popover-bridge").
			AttachTo(trigger, mygoui.AnchorTop, mygoui.AnchorBottom).
			Padding(0, 0, theme.Spacing.XS, 0)
		if !st.open {
			outer = outer.IgnoreInput(true)
		}
		if st.open && outer.OverlayShortcut(0, mygoui.KeyEscape) {
			st.open = false
			st.dragging = false
			st.leaveAt = time.Time{}
			st.shortcutUntil = time.Time{}
			services.Invalidate()
		}
		outer.HandleInput(handleScroll)

		sliderVal := vol
		if muted {
			sliderVal = 0
		}

		outer.Children(func() {
			mygoui.Column(c).
				Key("volume-popover-card").
				Width(theme.Spacing.VolumePopoverWidth).
				Padding(theme.Spacing.SM, theme.Spacing.XS).
				Gap(theme.Spacing.XS).
				AlignItems(mygoui.Center).
				Background(pal.SurfaceElevated).
				Border(1, pal.Border).
				Radius(theme.Radius.MD).
				Shadow(0, 8, 20, 0, mygoui.RGBA(0, 0, 0, shadowAlpha*progress)).
				Opacity(progress).
				Scale(scale, scale).
				Translate(0, offsetY).
				Children(func() {
					mygoui.Text(c, fmt.Sprintf("%.0f%%", effVol*100)).
						SingleLine().
						Font(theme.Typography.MonoFamily).
						FontFeatures(theme.Typography.TabularNums).
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.TextMuted)

					components.Slider(c, pal, &sliderVal, 0, 1, components.SliderOptions{
						Vertical:     true,
						Width:        theme.Spacing.SliderHeight,
						Height:       theme.Spacing.VolumeSliderHeight,
						Step:         0.02,
						Label:        i18n.T(lang, i18n.KeyPreviewVolume),
						NonFocusable: true,
						CutoutBg:     pal.SurfaceElevated,
						OnDragChange: func(dragging bool) {
							st.dragging = dragging
							if dragging {
								st.open = true
								st.leaveAt = time.Time{}
								st.shortcutUntil = time.Time{}
							}
							services.Invalidate()
						},
						OnChange: func(v float64, _ bool) {
							s.SetVolume(v)
						},
					})
				})
		})

		outerHover = outer.Hovered()
	})

	if st.open {
		if triggerHover || outerHover || st.dragging {
			st.leaveAt = time.Time{}
			st.shortcutUntil = time.Time{}
			return
		}
		if shortcutActive {
			c.After(st.shortcutUntil.Sub(now))
			return
		}
		if !st.shortcutUntil.IsZero() {
			st.shortcutUntil = time.Time{}
			st.open = false
			st.leaveAt = time.Time{}
			services.Invalidate()
			return
		}
		if st.leaveAt.IsZero() {
			st.leaveAt = now
			c.After(volumeHoverCloseGrace)
			return
		}
		elapsed := now.Sub(st.leaveAt)
		if elapsed >= volumeHoverCloseGrace {
			st.open = false
			st.leaveAt = time.Time{}
			services.Invalidate()
			return
		}
		c.After(volumeHoverCloseGrace - elapsed)
	}
}

func renderPlaybackSpeedControl(
	c *mygoui.Context,
	s *PreviewState,
	pal theme.Palette,
	lang i18n.Language,
	rate float64,
) {
	trigger := mygoui.Box(c).
		Key("preview-speed-trigger").
		MinWidth(theme.Spacing.SpeedBtnMinWidth).
		Height(theme.Spacing.SpeedBtnHeight).
		Padding(0, theme.Spacing.BadgePadX).
		Radius(theme.Radius.SM).
		Center().
		Role(mygoui.RoleButton).
		Label(i18n.T(lang, i18n.KeyPreviewSpeed)).
		Cursor(mygoui.CursorPointer)

	openPtr := mygoui.Local(trigger, "speed-open", func() bool { return false })
	activeSpeed := math.Abs(rate-1.0) > 0.001
	hovered := trigger.Hovered()
	pressed := trigger.Pressed()
	anim := components.HoverColorAnimation(pressed)

	targetBG := mygoui.Transparent
	targetBorder := mygoui.Transparent
	targetFG := pal.TextMuted
	switch {
	case activeSpeed:
		targetBG = pal.BadgeBg
		targetBorder = pal.BorderHover
		if pressed {
			targetBG = pal.ControlPressed
		} else if hovered || *openPtr {
			targetBG = pal.ControlHover
		}
		targetFG = pal.Text
	case pressed:
		targetBG = pal.ControlPressed
		targetFG = pal.Text
	case hovered || *openPtr:
		targetBG = pal.ControlHover
		targetFG = pal.Text
	}
	animBG := trigger.AnimateColor("speed-bg", targetBG, anim)
	if animBG.A > 0 {
		trigger = trigger.Background(animBG)
	}
	animBorder := trigger.AnimateColor("speed-border", targetBorder, anim)
	if animBorder.A > 0 {
		trigger = trigger.Border(1, animBorder)
	}
	fg := trigger.AnimateColor("speed-fg", targetFG, anim)
	components.Tooltip(c, pal, trigger, i18n.T(lang, i18n.KeyTooltipPreviewSpeed), "Ctrl+↑/↓")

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
		mygoui.Text(c, FormatPlaybackRate(rate)).
			SingleLine().
			Font(theme.Typography.MonoFamily).
			FontFeatures(theme.Typography.TabularNums).
			FontSize(theme.Typography.SizeXS).
			FontWeight(theme.Typography.WeightMedium).
			TextColor(fg)
	})

	target := float32(0)
	if *openPtr {
		target = 1
	}
	progress := trigger.Animate("speed-popover-presence", target, theme.Motion.Fast)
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
		offsetY := (1 - progress) * 6

		panel.
			AttachTo(trigger, mygoui.AnchorTop, mygoui.AnchorBottom).
			Margin(0, 0, theme.Spacing.XS, 0).
			Width(theme.Spacing.SpeedPopoverWidth).
			Padding(theme.Spacing.XS).
			Gap(2).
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

		for _, preset := range PlaybackRatePresets {
			presetVal := preset
			label := FormatPlaybackRate(presetVal)
			selected := math.Abs(rate-presetVal) <= 0.001

			item := mygoui.Box(c).
				Key("speed-opt-" + label).
				FillWidth().
				Height(theme.Spacing.SpeedOptionHeight).
				Radius(theme.Radius.SM).
				Center().
				Role(mygoui.RoleButton).
				Label(label).
				Cursor(mygoui.CursorPointer)

			itemHover := *openPtr && item.Hovered()
			itemPress := *openPtr && item.Pressed()
			itemAnim := components.HoverColorAnimation(itemPress)
			targetItemBG := mygoui.Transparent
			targetItemFG := pal.TextMuted
			switch {
			case selected:
				targetItemBG = pal.Accent
				targetItemFG = pal.AccentText
			case itemPress:
				targetItemBG = pal.ControlPressed
				targetItemFG = pal.Text
			case itemHover:
				targetItemBG = pal.ControlHover
				targetItemFG = pal.Text
			}
			animItemBG := item.AnimateColor("speed-opt-bg", targetItemBG, itemAnim)
			if animItemBG.A > 0 {
				item = item.Background(animItemBG)
			}
			itemFG := item.AnimateColor("speed-opt-fg", targetItemFG, itemAnim)

			item.HandleInput(func(ev mygoui.InputEvent) bool {
				if *openPtr && ev.Kind == mygoui.InputPointerUp && ev.Button == 0 && !ev.Canceled {
					s.SetRate(presetVal)
					*openPtr = false
					services.Invalidate()
					return true
				}
				return false
			})

			item.Children(func() {
				mygoui.Text(c, label).
					SingleLine().
					Font(theme.Typography.MonoFamily).
					FontFeatures(theme.Typography.TabularNums).
					FontSize(theme.Typography.SizeXS).
					FontWeight(theme.Typography.WeightMedium).
					TextColor(itemFG)
			})
		}
	})

	// Propagate outside-click or Escape dismissal back to *openPtr so the exit transition plays.
	if !visible && *openPtr {
		*openPtr = false
		services.Invalidate()
	}
}

// transportIconButton renders an accessible non-focus-stealing transport control button so
// clicking play/mute never hijacks global Space / Left / Right shortcuts.
func transportIconButton(
	c *mygoui.Context,
	pal theme.Palette,
	key string,
	label string,
	tooltip string,
	shortcut string,
	primary bool,
	disabled bool,
	onClick func(),
	drawIcon func(p *mygoui.Painter, r mygoui.Rect, fg mygoui.Color),
) {
	size := theme.Spacing.TransportBtnSize
	buildBtn := func(keyed bool) mygoui.Element {
		btnCtx := c
		if keyed && key != "" {
			btnCtx = c.Key(key)
		}
		btn := mygoui.Box(btnCtx).
			Size(size, size).
			Radius(theme.Radius.MD).
			Center().
			Role(mygoui.RoleButton).
			Disabled(disabled)
		if label != "" {
			btn = btn.Label(label)
		}
		if !disabled {
			btn = btn.Cursor(mygoui.CursorPointer)
		}

		hovered := !disabled && btn.Hovered()
		pressed := !disabled && btn.Pressed()
		anim := components.HoverColorAnimation(pressed)

		targetBG := mygoui.Transparent
		targetBorder := mygoui.Transparent
		targetFG := pal.TextMuted
		hasBorder := false

		switch {
		case primary && disabled:
			hasBorder = true
			targetBG = pal.SurfaceElevated
			targetBorder = pal.Border
			targetFG = pal.TextMuted
		case primary:
			targetBG = pal.Accent
			if pressed {
				targetBG = pal.AccentPressed
			} else if hovered {
				targetBG = pal.AccentHover
			}
			targetFG = pal.AccentText
		case disabled:
			targetFG = pal.TextMuted
		default:
			if pressed {
				targetBG = pal.ControlPressed
			} else if hovered {
				targetBG = pal.ControlHover
			}
			if hovered || pressed {
				targetFG = pal.Text
			}
		}

		animBG := btn.AnimateColor("tbtn-bg", targetBG, anim)
		if animBG.A > 0 {
			btn = btn.Background(animBG)
		}
		if hasBorder {
			animBorder := btn.AnimateColor("tbtn-border", targetBorder, anim)
			btn = btn.Border(1, animBorder)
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

		btn.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
			drawIcon(p, r, fg)
		})
		return btn
	}

	if tooltip != "" || shortcut != "" {
		wrapCtx := c
		if key != "" {
			wrapCtx = c.Key(key)
		}
		wrap := mygoui.Box(wrapCtx).Shrink(0)
		var btn mygoui.Element
		wrap.Children(func() {
			btn = buildBtn(false)
		})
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
	cx := r.X + r.W*0.5 + 0.8
	cy := r.Y + r.H*0.5
	path := (&mygoui.Path{}).
		MoveTo(cx-3.8, cy-4.8).
		LineTo(cx+4.8, cy).
		LineTo(cx-3.8, cy+4.8).
		Close()
	p.FillPath(path, fg)
}

func drawPauseIcon(p *mygoui.Painter, r mygoui.Rect, fg mygoui.Color) {
	cx := r.X + r.W*0.5
	cy := r.Y + r.H*0.5
	p.Fill(mygoui.Rect{X: cx - 4.2, Y: cy - 4.5, W: 3, H: 9}, fg, 0.8)
	p.Fill(mygoui.Rect{X: cx + 1.2, Y: cy - 4.5, W: 3, H: 9}, fg, 0.8)
}

func drawVolumeIcon(p *mygoui.Painter, r mygoui.Rect, fg mygoui.Color, muted bool) {
	cx := r.X + r.W*0.5
	cy := r.Y + r.H*0.5
	cone := (&mygoui.Path{}).
		MoveTo(cx-6.5, cy-2.2).
		LineTo(cx-3.5, cy-2.2).
		LineTo(cx+0.5, cy-5.5).
		LineTo(cx+0.5, cy+5.5).
		LineTo(cx-3.5, cy+2.2).
		LineTo(cx-6.5, cy+2.2).
		Close()
	p.FillPath(cone, fg)

	if muted {
		p.Line(cx+2.5, cy-3, cx+6.5, cy+3, 1.4, fg)
		p.Line(cx+6.5, cy-3, cx+2.5, cy+3, 1.4, fg)
		return
	}
	p.StrokePolyline([][2]float32{
		{cx + 2.5, cy - 2.5},
		{cx + 3.8, cy},
		{cx + 2.5, cy + 2.5},
	}, 1.3, fg)
	p.StrokePolyline([][2]float32{
		{cx + 4.8, cy - 4.5},
		{cx + 6.6, cy},
		{cx + 4.8, cy + 4.5},
	}, 1.3, fg)
}

func drawSnapshotIcon(p *mygoui.Painter, r mygoui.Rect, fg mygoui.Color) {
	cx := r.X + r.W*0.5
	cy := r.Y + r.H*0.5
	body := mygoui.Rect{X: cx - 6.5, Y: cy - 3.5, W: 13, H: 8.5}
	p.Stroke(body, fg, 1.5, 1.3)
	bump := (&mygoui.Path{}).
		MoveTo(cx-2.8, cy-3.5).
		LineTo(cx-1.8, cy-5.5).
		LineTo(cx+1.8, cy-5.5).
		LineTo(cx+2.8, cy-3.5).
		Close()
	p.FillPath(bump, fg)
	p.Stroke(mygoui.Rect{X: cx - 2.4, Y: cy - 1.6, W: 4.8, H: 4.8}, fg, 2.4, 1.3)
}
