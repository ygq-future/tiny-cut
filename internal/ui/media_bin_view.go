package ui

import (
	"fmt"
	"strings"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/ui/assets"
	"tiny-cut/internal/ui/components"
	"tiny-cut/internal/ui/theme"
)

// RenderMediaBin renders the left media pool sidebar with drop zone, natural-ordered cards,
// health badges, reference counts, and inline diagnostic logs.
func RenderMediaBin(
	c *mygoui.Context,
	s *MediaBinState,
	pal theme.Palette,
	lang i18n.Language,
	workspaceDragOver bool,
	allowShortcuts bool,
) {
	if s == nil {
		return
	}

	services := c.Services()
	snap := s.renderSnapshot(services)

	if allowShortcuts && snap.deleteEnabled && !snap.confirmOpen && !snap.busy && snap.hasSelected {
		if c.Shortcut(0, mygoui.KeyDelete) || c.Shortcut(0, mygoui.KeyBackspace) {
			s.RequestRemoveSelected()
		}
	}

	var items []media.Asset
	hasMismatch := false
	var prepSummary media.PreprocessSummary
	if s.pool != nil {
		items = s.pool.Snapshot()
		hasMismatch = s.pool.HasSpecMismatch()
		prepSummary = s.pool.PreprocessSummary()
	}

	selectedCount := 0
	unusedCount := 0
	pendingCount := 0
	for _, a := range items {
		if snap.selected[a.ID] {
			selectedCount++
		}
		if a.RefCount == 0 {
			unusedCount++
		}
		if a.Status == media.HealthPending {
			pendingCount++
		}
	}

	root := mygoui.Column(c).
		Fill().
		MinWidth(theme.Spacing.SidebarMinWidth).
		Clip().
		Background(pal.Surface).
		BorderWidth(0, 1, 0, 0).
		BorderColor(pal.Border)

	root.Children(func() {
		renderMediaBinHeader(c, s, pal, lang, len(items), selectedCount, unusedCount, pendingCount, snap.busy, services)
		renderMediaBinBanners(c, s, pal, lang, workspaceDragOver, hasMismatch, prepSummary, snap.notice, services)

		mygoui.Box(c).Key("media-bin-content").FillWidth().Grow(1).Clip().Transition(mediaContentTransition()).Children(func() {
			mygoui.Scroll(c).
				Fill().
				Padding(theme.Spacing.SM).
				Gap(theme.Spacing.SM).
				Children(func() {
					for _, asset := range items {
						renderMediaCard(
							c,
							s,
							pal,
							lang,
							items,
							asset,
							snap.selected[asset.ID],
							snap.expandedLogs[asset.ID],
							services,
						)
					}
				})

			if len(items) == 0 {
				renderMediaBinEmpty(c, s, pal, lang, services)
			}
		})

		busyLabel := ""
		if snap.busyLabelKey != "" {
			busyLabel = i18n.T(lang, snap.busyLabelKey)
		}
		components.LoadingOverlay(c, pal, snap.busy, busyLabel)
	})
}

func renderMediaBinHeader(
	c *mygoui.Context,
	s *MediaBinState,
	pal theme.Palette,
	lang i18n.Language,
	totalCount int,
	selectedCount int,
	unusedCount int,
	pendingCount int,
	busy bool,
	services mygoui.Services,
) {
	mygoui.Row(c).
		FillWidth().
		Height(theme.Spacing.TitleBarHeight).
		Padding(0, theme.Spacing.MD).
		Gap(theme.Spacing.XS).
		AlignItems(mygoui.Center).
		BorderWidth(0, 0, 1, 0).
		BorderColor(pal.Border).
		Children(func() {
			mygoui.Row(c).Grow(1).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
				mygoui.Text(c, i18n.T(lang, i18n.KeyMediaBinTitle)).
					SingleLine().
					FontSize(theme.Typography.SizeSM).
					FontWeight(theme.Typography.WeightSemibold).
					TextColor(pal.Text)

				if totalCount > 0 {
					mygoui.Row(c).
						Padding(theme.Spacing.CountBadgePadY, theme.Spacing.CountBadgePadX).
						Background(pal.BadgeBg).
						Radius(theme.Radius.Pill).
						Children(func() {
							mygoui.Text(c, fmt.Sprintf("%d", totalCount)).
								Font(theme.Typography.MonoFamily).
								FontFeatures(theme.Typography.TabularNums).
								FontSize(theme.Typography.SizeXS).
								TextColor(pal.BadgeText)
						})
				}

				if pendingCount > 0 && !busy {
					components.Spinner(c, pal, theme.Spacing.SpinnerSizeSM, i18n.T(lang, i18n.KeyMediaProbing), true)
				}
			})

			if selectedCount > 0 {
				removeLabel := i18n.T(lang, i18n.KeyMediaBinRemove)
				if selectedCount > 1 {
					removeLabel = i18n.Tf(lang, i18n.KeyMediaBinRemoveCount, selectedCount)
				}
				if components.Button(c, pal, removeLabel, components.ButtonOptions{
					Key:      "mb-remove",
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSizeXS,
					Tooltip:  i18n.T(lang, i18n.KeyTooltipMediaRemove),
					Shortcut: "Del",
				}).Clicked() {
					s.RequestRemoveSelected()
				}
			}

			if unusedCount > 0 {
				if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaBinClearUnused), components.ButtonOptions{
					Key:     "mb-clear-unused",
					Variant: components.ButtonGhost,
					Size:    components.ButtonSizeXS,
					Tooltip: i18n.T(lang, i18n.KeyTooltipMediaClearUnused),
				}).Clicked() {
					s.RequestClearUnused()
				}
			}

			addVariant := components.ButtonDefault
			if totalCount == 0 {
				addVariant = components.ButtonPrimary
			}
			if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaBinAdd), components.ButtonOptions{
				Key:     "mb-add",
				Variant: addVariant,
				Size:    components.ButtonSizeXS,
				Tooltip: i18n.T(lang, i18n.KeyTooltipMediaAdd),
			}).Clicked() {
				s.TriggerFilePicker(services)
			}
		})
}

func renderMediaBinBanners(
	c *mygoui.Context,
	s *MediaBinState,
	pal theme.Palette,
	lang i18n.Language,
	dragOver bool,
	hasMismatch bool,
	prep media.PreprocessSummary,
	notice localizedMsg,
	services mygoui.Services,
) {
	if dragOver {
		mygoui.Row(c).
			Key("media-bin-banner-drop").
			FillWidth().
			Clip().
			Padding(theme.Spacing.XS, theme.Spacing.MD).
			Background(pal.SurfaceElevated).
			BorderWidth(0, 0, 1, 0).
			BorderColor(pal.Border).
			Transition(mediaBannerTransition()).
			Children(func() {
				mygoui.Text(c, i18n.T(lang, i18n.KeyMediaBinDropHint)).
					FontSize(theme.Typography.SizeXS).
					FontWeight(theme.Typography.WeightMedium).
					TextColor(pal.Text)
			})
	}

	if prep.Running > 0 || prep.Queued > 0 {
		step := min(prep.Completed+1, prep.BatchTotal)
		mygoui.Column(c).
			Key("media-bin-banner-prep-active").
			FillWidth().
			Clip().
			Padding(theme.Spacing.XS, theme.Spacing.MD).
			Gap(theme.Spacing.XS).
			Background(pal.SurfaceElevated).
			BorderWidth(0, 0, 1, 0).
			BorderColor(pal.Border).
			Transition(mediaBannerTransition()).
			Children(func() {
				mygoui.Row(c).
					FillWidth().
					Gap(theme.Spacing.XS).
					AlignItems(mygoui.Center).
					Children(func() {
						components.Spinner(c, pal, theme.Spacing.SpinnerSizeSM, "", false)
						mygoui.Text(c, i18n.Tf(lang, i18n.KeyMediaPreprocessBannerActive, step, prep.BatchTotal)).
							SingleLine().
							FontSize(theme.Typography.SizeXS).
							FontWeight(theme.Typography.WeightMedium).
							TextColor(pal.Text).
							Grow(1)
						if prep.OverallPercent >= 0 {
							mygoui.Text(c, fmt.Sprintf("%5.1f%%", prep.OverallPercent)).
								SingleLine().
								Font(theme.Typography.MonoFamily).
								FontFeatures(theme.Typography.TabularNums).
								FontSize(theme.Typography.SizeXS).
								TextColor(pal.TextMuted)
						}
						if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaPreprocessCancelAll), components.ButtonOptions{
							Variant: components.ButtonDefault,
							Size:    components.ButtonSize2XS,
						}).Clicked() {
							s.CancelAllPreprocess(services)
						}
					})
				components.ProgressBar(c, pal, "prep-banner-progress", preprocessBarFraction(prep.OverallPercent), theme.Spacing.ProgressBarHeight)
			})
	} else if needCount := prep.NeedsRemux + prep.NeedsTranscode + prep.NeedsUnify; hasMismatch || needCount > 0 {
		bannerText := i18n.T(lang, i18n.KeyMediaPreprocessBanner)
		actionKey := i18n.KeyMediaPreprocessActionAll
		if hasMismatch {
			bannerText = i18n.T(lang, i18n.KeyMediaMismatchBanner)
			if prep.NeedsRemux == 0 && prep.NeedsTranscode == 0 {
				actionKey = i18n.KeyMediaPreprocessActionUnifyAll
			}
		} else if prep.NeedsRemux+prep.NeedsTranscode > 0 {
			bannerText = i18n.Tf(lang, i18n.KeyMediaPreprocessBannerCount, prep.NeedsRemux+prep.NeedsTranscode)
		}

		mygoui.Row(c).
			Key("media-bin-banner-prep-prompt").
			FillWidth().
			Clip().
			Padding(theme.Spacing.XS, theme.Spacing.MD).
			Gap(theme.Spacing.XS).
			AlignItems(mygoui.Center).
			Background(pal.SurfaceElevated).
			BorderWidth(0, 0, 1, 0).
			BorderColor(pal.Border).
			Transition(mediaBannerTransition()).
			Children(func() {
				mygoui.Box(c).Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).Radius(theme.Radius.Pill).Background(pal.Warning)
				mygoui.Text(c, bannerText).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted).
					Grow(1)
				if components.Button(c, pal, i18n.T(lang, actionKey), components.ButtonOptions{
					Variant: components.ButtonPrimary,
					Size:    components.ButtonSize2XS,
				}).Clicked() {
					s.PreprocessAll(services)
				}
			})
	}

	if !notice.empty() {
		mygoui.Row(c).
			Key("media-bin-banner-notice").
			FillWidth().
			Clip().
			Padding(theme.Spacing.XS, theme.Spacing.MD).
			Background(pal.Background).
			BorderWidth(0, 0, 1, 0).
			BorderColor(pal.Border).
			Transition(mediaBannerTransition()).
			Children(func() {
				mygoui.Text(c, notice.render(lang)).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted).
					Grow(1)
			})
	}
}

func renderMediaBinEmpty(
	c *mygoui.Context,
	s *MediaBinState,
	pal theme.Palette,
	lang i18n.Language,
	services mygoui.Services,
) {
	mygoui.Column(c).
		Key("media-bin-empty").
		Absolute().
		Left(0).
		Top(0).
		Right(0).
		Bottom(0).
		Center().
		Padding(theme.Spacing.LG).
		Transition(mediaEmptyTransition()).
		Children(func() {
			mygoui.Column(c).
				FillWidth().
				Center().
				Padding(theme.Spacing.XL, theme.Spacing.LG).
				Gap(theme.Spacing.SM).
				Background(pal.SurfaceElevated).
				Border(1, pal.Border).
				Radius(theme.Radius.LG).
				Children(func() {
					mygoui.Icon(c, assets.MarkSVG()).
						Size(theme.Spacing.EmptyIconSize, theme.Spacing.EmptyIconSize).
						TextColor(pal.TextMuted)
					mygoui.Text(c, i18n.T(lang, i18n.KeyMediaBinEmptyTitle)).
						FontSize(theme.Typography.SizeBase).
						FontWeight(theme.Typography.WeightMedium).
						TextColor(pal.Text)
					mygoui.Text(c, i18n.T(lang, i18n.KeyMediaBinEmptyHint)).
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.TextMuted)
					if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaBinAdd), components.ButtonOptions{
						Variant: components.ButtonDefault,
						Size:    components.ButtonSizeSM,
					}).Clicked() {
						s.TriggerFilePicker(services)
					}
				})
		})
}

func renderMediaCard(
	c *mygoui.Context,
	s *MediaBinState,
	pal theme.Palette,
	lang i18n.Language,
	ordered []media.Asset,
	asset media.Asset,
	selected bool,
	logExpanded bool,
	services mygoui.Services,
) {
	bg := pal.SurfaceElevated
	border := pal.Border
	if selected {
		bg = pal.Selection
		border = pal.Focus
	}

	canAddToTimeline := assetEligibleForTimeline(asset)

	card := mygoui.Column(c).
		Key(asset.ID).
		FillWidth().
		Padding(theme.Spacing.SM).
		Gap(theme.Spacing.XS).
		Background(bg).
		Border(1, border).
		Radius(theme.Radius.MD).
		Focusable().
		Cursor(mygoui.CursorPointer).
		Transition(mediaCardTransition())

	if canAddToTimeline {
		card = card.Drag(s.dragPayloadFor(ordered, asset.ID))
	}

	if card.Hovered() && !selected {
		card = card.Background(pal.SurfaceHover)
	}

	childActionClicked := false
	rawLogText := strings.TrimSpace(asset.RawLog)
	if asset.PreprocessState == media.PreprocessFailed && strings.TrimSpace(asset.PreprocessRawLog) != "" {
		rawLogText = strings.TrimSpace(asset.PreprocessRawLog)
	}

	card.Children(func() {
		mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
			// Thumbnail slot
			bmp := s.getOrLoadThumb(asset.ThumbPath, services)
			mygoui.Box(c).
				Size(theme.Spacing.ThumbWidth, theme.Spacing.ThumbHeight).
				Radius(theme.Radius.SM).
				Background(pal.Background).
				Border(1, pal.Border).
				Clip().
				Center().
				Children(func() {
					if bmp != nil {
						mygoui.Image(c, bmp).Fill().Fit(mygoui.Cover)
					} else {
						mygoui.Icon(c, assets.MarkSVG()).
							Size(theme.Spacing.ThumbIconSize, theme.Spacing.ThumbIconSize).
							TextColor(pal.TextMuted)
					}
				})

			// Metadata & status column
			mygoui.Column(c).Grow(1).Clip().Gap(theme.Spacing.CardInfoGap).Children(func() {
				// Row 1: filename + duration + reference count badge
				mygoui.Row(c).FillWidth().Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
					mygoui.Text(c, asset.Name).
						SingleLine().
						TruncateMiddle().
						FontSize(theme.Typography.SizeSM).
						FontWeight(theme.Typography.WeightMedium).
						TextColor(pal.Text).
						Grow(1)

					if asset.Status != media.HealthPending && asset.Status != media.HealthError {
						mygoui.Text(c, media.FormatDuration(asset.Probe.Duration)).
							SingleLine().
							Font(theme.Typography.MonoFamily).
							FontFeatures(theme.Typography.TabularNums).
							FontSize(theme.Typography.SizeXS).
							TextColor(pal.TextMuted)
					}

					if asset.RefCount > 0 {
						mygoui.Row(c).
							Padding(theme.Spacing.BadgePadY, theme.Spacing.BadgePadX).
							Background(pal.Accent).
							Radius(theme.Radius.Pill).
							Children(func() {
								mygoui.Text(c, i18n.Tf(lang, i18n.KeyMediaRefCount, asset.RefCount)).
									SingleLine().
									Font(theme.Typography.MonoFamily).
									FontFeatures(theme.Typography.TabularNums).
									FontSize(theme.Typography.SizeXS).
									FontWeight(theme.Typography.WeightMedium).
									TextColor(pal.AccentText)
							})
					}

					if canAddToTimeline {
						if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaBinAddToTimeline), components.ButtonOptions{
							Key:     "mb-add-tl-" + asset.ID,
							Variant: components.ButtonGhost,
							Size:    components.ButtonSize2XS,
							Tooltip: i18n.T(lang, i18n.KeyTooltipMediaAddToTimeline),
						}).Clicked() {
							childActionClicked = true
							s.selectCard(ordered, asset.ID, 0)
							s.triggerAddToTimeline(asset.ID)
						}
					}
				})

				// Row 2: spec summary or probing status
				switch asset.Status {
				case media.HealthPending:
					mygoui.Row(c).FillWidth().Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
						probingLabel := i18n.T(lang, i18n.KeyMediaProbing)
						components.Spinner(c, pal, theme.Spacing.SpinnerSizeSM, probingLabel, true)
						mygoui.Text(c, probingLabel).
							SingleLine().
							FontSize(theme.Typography.SizeXS).
							TextColor(pal.TextMuted)
					})
				case media.HealthError:
					mygoui.Text(c, i18n.T(lang, probeErrorKey(asset.ErrKind))).
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.Danger)
					if asset.IsMissing() && asset.Path != "" {
						mygoui.Text(c, asset.Path).
							SingleLine().
							TruncateMiddle().
							Font(theme.Typography.MonoFamily).
							FontSize(theme.Typography.SizeXS).
							TextColor(pal.TextMuted)
					}
				default:
					if summary := media.FormatSpecSummary(asset.Probe); summary != "" {
						mygoui.Text(c, summary).
							SingleLine().
							Font(theme.Typography.MonoFamily).
							FontFeatures(theme.Typography.TabularNums).
							FontSize(theme.Typography.SizeXS).
							TextColor(pal.TextMuted)
					}
				}

				// Row 3: health badge, preprocessing progress/actions, or log toggle
				if asset.Status != media.HealthPending {
					renderMediaCardStatusRow(c, s, pal, lang, asset, logExpanded, rawLogText, &childActionClicked, services)
				}
				if asset.PreprocessState == media.PreprocessRunning {
					components.ProgressBar(c, pal, "prep-card-progress-"+asset.ID, preprocessBarFraction(asset.PreprocessPercent), theme.Spacing.ProgressBarHeight)
				}
			})
		})

		showLogDrawer := logExpanded && rawLogText != "" && (asset.Status == media.HealthError || asset.PreprocessState == media.PreprocessFailed)
		if showLogDrawer {
			mygoui.Column(c).
				Key(asset.ID+":log").
				FillWidth().
				Padding(theme.Spacing.SM).
				Background(pal.Background).
				Border(1, pal.Border).
				Radius(theme.Radius.SM).
				Transition(mediaLogTransition()).
				Children(func() {
					mygoui.Text(c, rawLogText).
						Font(theme.Typography.MonoFamily).
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.TextMuted)
				})
		}
	})

	if !childActionClicked {
		if card.DoubleClicked() {
			s.selectCard(ordered, asset.ID, card.ClickModifiers())
			if canAddToTimeline {
				s.triggerAddToTimeline(asset.ID)
			}
		} else if card.Clicked() {
			s.selectCard(ordered, asset.ID, card.ClickModifiers())
			s.triggerAssetActivated(asset.ID)
		}
	}
}

func renderMediaCardStatusRow(
	c *mygoui.Context,
	s *MediaBinState,
	pal theme.Palette,
	lang i18n.Language,
	asset media.Asset,
	logExpanded bool,
	rawLogText string,
	childActionClicked *bool,
	services mygoui.Services,
) {
	mygoui.Row(c).FillWidth().Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
		switch asset.PreprocessState {
		case media.PreprocessQueued:
			components.Spinner(c, pal, theme.Spacing.SpinnerSizeSM, "", true)
			mygoui.Text(c, i18n.T(lang, i18n.KeyMediaPreprocessQueued)).
				SingleLine().
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.TextMuted).
				Grow(1)
			if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaPreprocessCancel), components.ButtonOptions{
				Variant: components.ButtonGhost,
				Size:    components.ButtonSize2XS,
			}).Clicked() {
				*childActionClicked = true
				s.CancelPreprocess(asset.ID, services)
			}
			return
		case media.PreprocessRunning:
			stateKey := i18n.KeyMediaPreprocessRemuxing
			if asset.PreprocessMode == media.PreprocessTranscode {
				stateKey = i18n.KeyMediaPreprocessTranscoding
			}
			components.Spinner(c, pal, theme.Spacing.SpinnerSizeSM, "", false)
			mygoui.Text(c, i18n.T(lang, stateKey)).
				SingleLine().
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.Text).
				Grow(1)
			if asset.PreprocessPercent >= 0 {
				mygoui.Text(c, fmt.Sprintf("%5.1f%%", asset.PreprocessPercent)).
					SingleLine().
					Font(theme.Typography.MonoFamily).
					FontFeatures(theme.Typography.TabularNums).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted)
			}
			if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaPreprocessCancel), components.ButtonOptions{
				Variant: components.ButtonGhost,
				Size:    components.ButtonSize2XS,
			}).Clicked() {
				*childActionClicked = true
				s.CancelPreprocess(asset.ID, services)
			}
			return
		case media.PreprocessFailed:
			mygoui.Box(c).Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).Radius(theme.Radius.Pill).Background(pal.Danger)
			mygoui.Text(c, i18n.T(lang, i18n.KeyMediaPreprocessFailed)).
				SingleLine().
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.Danger).
				Grow(1)
			if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaPreprocessRetry), components.ButtonOptions{
				Variant: components.ButtonDefault,
				Size:    components.ButtonSize2XS,
			}).Clicked() {
				*childActionClicked = true
				s.PreprocessAsset(asset.ID, services)
			}
			if rawLogText != "" {
				toggleKey := i18n.KeyMediaShowLog
				if logExpanded {
					toggleKey = i18n.KeyMediaHideLog
				}
				if components.Button(c, pal, i18n.T(lang, toggleKey), components.ButtonOptions{
					Variant: components.ButtonGhost,
					Size:    components.ButtonSize2XS,
				}).Clicked() {
					*childActionClicked = true
					s.toggleLog(asset.ID)
				}
			}
			return
		}

		if asset.IsMissing() {
			mygoui.Box(c).Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).Radius(theme.Radius.Pill).Background(pal.Danger)
			mygoui.Text(c, i18n.T(lang, i18n.KeyMediaMissingBadge)).
				SingleLine().
				FontSize(theme.Typography.SizeXS).
				FontWeight(theme.Typography.WeightMedium).
				TextColor(pal.Danger).
				Grow(1)
			if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaRelocate), components.ButtonOptions{
				Key:     "mb-relocate-" + asset.ID,
				Variant: components.ButtonDefault,
				Size:    components.ButtonSize2XS,
				Tooltip: i18n.T(lang, i18n.KeyTooltipMediaRelocate),
			}).Clicked() {
				*childActionClicked = true
				s.triggerRelocateRequest(asset.ID)
			}
			if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaBinRemove), components.ButtonOptions{
				Key:     "mb-missing-remove-" + asset.ID,
				Variant: components.ButtonGhost,
				Size:    components.ButtonSize2XS,
				Tooltip: i18n.T(lang, i18n.KeyTooltipMediaRemove),
			}).Clicked() {
				*childActionClicked = true
				s.removeIDs([]string{asset.ID})
			}
			return
		}

		dotColor, labelKey := healthBadgeSpec(pal, asset.Status)
		mygoui.Box(c).Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).Radius(theme.Radius.Pill).Background(dotColor)
		mygoui.Text(c, i18n.T(lang, labelKey)).
			SingleLine().
			FontSize(theme.Typography.SizeXS).
			TextColor(pal.TextMuted).
			Grow(1)

		if asset.SpecMismatch && asset.Status != media.HealthError {
			mygoui.Row(c).
				Padding(theme.Spacing.BadgePadY, theme.Spacing.BadgePadX).
				Background(pal.BadgeBg).
				Radius(theme.Radius.SM).
				Children(func() {
					mygoui.Text(c, i18n.T(lang, i18n.KeyMediaSpecMismatch)).
						SingleLine().
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.BadgeText)
				})
		}

		if asset.PreprocessState == media.PreprocessDone && asset.PreprocessedPath != "" {
			doneKey := i18n.KeyMediaPreprocessDoneCFR
			if asset.PreprocessMode == media.PreprocessRemux {
				doneKey = i18n.KeyMediaPreprocessDoneRemux
			}
			mygoui.Row(c).
				Padding(theme.Spacing.BadgePadY, theme.Spacing.BadgePadX).
				Background(pal.BadgeBg).
				Radius(theme.Radius.SM).
				Children(func() {
					mygoui.Text(c, i18n.T(lang, doneKey)).
						SingleLine().
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.BadgeText)
				})
		}

		if actionKey, ok := cardPreprocessActionKey(asset); ok {
			if components.Button(c, pal, i18n.T(lang, actionKey), components.ButtonOptions{
				Key:     "mb-prep-" + asset.ID,
				Variant: components.ButtonDefault,
				Size:    components.ButtonSize2XS,
				Tooltip: i18n.T(lang, cardPreprocessTooltipKey(actionKey)),
			}).Clicked() {
				*childActionClicked = true
				s.PreprocessAsset(asset.ID, services)
			}
		}

		if asset.Status == media.HealthError && rawLogText != "" {
			toggleKey := i18n.KeyMediaShowLog
			if logExpanded {
				toggleKey = i18n.KeyMediaHideLog
			}
			if components.Button(c, pal, i18n.T(lang, toggleKey), components.ButtonOptions{
				Variant: components.ButtonGhost,
				Size:    components.ButtonSize2XS,
			}).Clicked() {
				*childActionClicked = true
				s.toggleLog(asset.ID)
			}
		}
	})
}

func preprocessBarFraction(percent float64) float64 {
	if percent < 0 {
		return -1
	}
	return percent / 100
}

func cardPreprocessActionKey(asset media.Asset) (i18n.Key, bool) {
	switch asset.Status {
	case media.HealthRemux:
		return i18n.KeyMediaPreprocessActionRemux, true
	case media.HealthTranscode:
		return i18n.KeyMediaPreprocessActionCFR, true
	case media.HealthNative:
		if asset.NeedsUnify {
			return i18n.KeyMediaPreprocessActionUnify, true
		}
	}
	return "", false
}

func cardPreprocessTooltipKey(actionKey i18n.Key) i18n.Key {
	switch actionKey {
	case i18n.KeyMediaPreprocessActionRemux:
		return i18n.KeyTooltipMediaPreprocessRemux
	case i18n.KeyMediaPreprocessActionCFR:
		return i18n.KeyTooltipMediaPreprocessCFR
	default:
		return i18n.KeyTooltipMediaPreprocessUnify
	}
}

func mediaCardTransition() mygoui.ElementTransition {
	return mygoui.ElementTransition{
		Duration:     theme.Motion.Smooth,
		Ease:         mygoui.EaseOut,
		Position:     true,
		Colors:       true,
		Enter:        &mygoui.Motion{Y: -6, Scale: 0.98, Opacity: 0},
		ExitDuration: theme.Motion.Standard,
		ExitEase:     mygoui.EaseOut,
		Exit:         &mygoui.Motion{X: -18, Scale: 0.96, Opacity: 0, Collapse: true},
	}
}

func mediaEmptyTransition() mygoui.ElementTransition {
	return mygoui.ElementTransition{
		Duration:     theme.Motion.Standard,
		Ease:         mygoui.EaseOut,
		Enter:        &mygoui.Motion{Scale: 0.98, Opacity: 0},
		ExitDuration: theme.Motion.Fast,
		ExitEase:     mygoui.EaseOut,
		Exit:         &mygoui.Motion{Scale: 0.98, Opacity: 0},
	}
}

func mediaLogTransition() mygoui.ElementTransition {
	return mygoui.ElementTransition{
		Duration: theme.Motion.Fast,
		Ease:     mygoui.EaseOut,
		Enter:    &mygoui.Motion{Collapse: true, Opacity: 0},
		Exit:     &mygoui.Motion{Collapse: true, Opacity: 0},
	}
}

func mediaBannerTransition() mygoui.ElementTransition {
	return mygoui.ElementTransition{
		Duration:     theme.Motion.Standard,
		Ease:         mygoui.EaseOut,
		Enter:        &mygoui.Motion{Collapse: true, Opacity: 0, Y: -4},
		ExitDuration: theme.Motion.Fast,
		ExitEase:     mygoui.EaseOut,
		Exit:         &mygoui.Motion{Collapse: true, Opacity: 0, Y: -4},
	}
}

func mediaContentTransition() mygoui.ElementTransition {
	return mygoui.ElementTransition{
		Duration: theme.Motion.Standard,
		Ease:     mygoui.EaseOut,
		Position: true,
		Size:     true,
	}
}

func renderMediaConfirmModal(
	c *mygoui.Context,
	s *MediaBinState,
	pal theme.Palette,
	lang i18n.Language,
) {
	if s == nil {
		return
	}

	snap := s.confirmModalSnapshot()
	open := snap.open
	titleKey, bodyText, actionKey := confirmModalCopy(lang, snap.kind, len(snap.items), snap.refAssets, snap.refTotal)

	if !open {
		// Keep modal animation anchor mounted so close transition completes smoothly.
		components.Modal(c, pal, &open, components.ModalOptions{
			Title:      i18n.T(lang, titleKey),
			CloseLabel: i18n.T(lang, i18n.KeySettingsClose),
		}, nil)
		return
	}

	wasOpen := open
	components.Modal(c, pal, &open, components.ModalOptions{
		Title:      i18n.T(lang, titleKey),
		CloseLabel: i18n.T(lang, i18n.KeySettingsClose),
		MaxWidth:   theme.Spacing.CardMaxWidth,
	}, func() {
		mygoui.Text(c, bodyText).
			FontSize(theme.Typography.SizeBase).
			TextColor(pal.TextMuted)

		if len(snap.items) > 0 {
			mygoui.Scroll(c).
				FillWidth().
				MaxHeight(theme.Spacing.ConfirmListMaxHeight).
				Padding(theme.Spacing.SM).
				Gap(theme.Spacing.XS).
				Background(pal.Background).
				Border(1, pal.Border).
				Radius(theme.Radius.MD).
				Children(func() {
					for _, item := range snap.items {
						mygoui.Row(c).
							FillWidth().
							Gap(theme.Spacing.XS).
							AlignItems(mygoui.Center).
							Children(func() {
								mygoui.Text(c, item.Name).
									SingleLine().
									TruncateMiddle().
									FontSize(theme.Typography.SizeSM).
									TextColor(pal.Text).
									Grow(1)

								if item.HasDuration {
									mygoui.Text(c, media.FormatDuration(item.Duration)).
										SingleLine().
										Font(theme.Typography.MonoFamily).
										FontFeatures(theme.Typography.TabularNums).
										FontSize(theme.Typography.SizeXS).
										TextColor(pal.TextMuted)
								}

								if item.RefCount > 0 {
									mygoui.Row(c).
										Padding(theme.Spacing.BadgePadY, theme.Spacing.BadgePadX).
										Background(pal.Accent).
										Radius(theme.Radius.Pill).
										Children(func() {
											mygoui.Text(c, i18n.Tf(lang, i18n.KeyMediaRefCount, item.RefCount)).
												SingleLine().
												Font(theme.Typography.MonoFamily).
												FontFeatures(theme.Typography.TabularNums).
												FontSize(theme.Typography.SizeXS).
												FontWeight(theme.Typography.WeightMedium).
												TextColor(pal.AccentText)
										})
								}
							})
					}
				})
		}

		mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
			mygoui.Box(c).Grow(1)
			if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaConfirmCancel), components.ButtonOptions{
				Variant: components.ButtonDefault,
				Size:    components.ButtonSizeSM,
			}).Clicked() {
				s.CancelRemove()
			}
			if components.Button(c, pal, i18n.T(lang, actionKey), components.ButtonOptions{
				Variant: components.ButtonPrimary,
				Size:    components.ButtonSizeSM,
			}).Clicked() {
				s.ConfirmRemove()
			}
		})
	})

	if wasOpen && !open {
		s.CancelRemove()
	}
}

func confirmModalCopy(
	lang i18n.Language,
	kind removeConfirmKind,
	itemCount int,
	refAssets int,
	refTotal int,
) (titleKey i18n.Key, body string, actionKey i18n.Key) {
	switch kind {
	case confirmClearUnused:
		return i18n.KeyMediaConfirmClearUnusedTitle,
			i18n.Tf(lang, i18n.KeyMediaConfirmClearUnusedBody, itemCount),
			i18n.KeyMediaConfirmClearUnusedAction
	case confirmRemoveMultiple:
		if refAssets > 0 {
			return i18n.KeyMediaConfirmRemoveMultiTitle,
				i18n.Tf(lang, i18n.KeyMediaConfirmRemoveMultiRef, itemCount, refAssets, refTotal),
				i18n.KeyMediaConfirmRemoveAction
		}
		return i18n.KeyMediaConfirmRemoveMultiTitle,
			i18n.Tf(lang, i18n.KeyMediaConfirmRemoveMultiBody, itemCount),
			i18n.KeyMediaConfirmRemoveAction
	default:
		return i18n.KeyMediaConfirmRemoveTitle,
			i18n.Tf(lang, i18n.KeyMediaConfirmRemoveBody, refAssets, refTotal),
			i18n.KeyMediaConfirmRemoveAction
	}
}

func healthBadgeSpec(pal theme.Palette, status media.HealthStatus) (mygoui.Color, i18n.Key) {
	switch status {
	case media.HealthNative:
		return pal.Success, i18n.KeyMediaHealthNative
	case media.HealthRemux:
		return pal.Warning, i18n.KeyMediaHealthRemux
	case media.HealthTranscode:
		return pal.Warning, i18n.KeyMediaHealthTranscode
	case media.HealthError:
		return pal.Danger, i18n.KeyMediaHealthError
	default:
		return pal.TextMuted, i18n.KeyMediaProbing
	}
}

func probeErrorKey(kind media.ProbeErrorKind) i18n.Key {
	switch kind {
	case media.ProbeErrFileNotFound:
		return i18n.KeyMediaErrFileNotFound
	case media.ProbeErrNotVideo:
		return i18n.KeyMediaErrNotVideo
	case media.ProbeErrCorruptOrUnsupported:
		return i18n.KeyMediaErrCorrupt
	case media.ProbeErrTimeout:
		return i18n.KeyMediaErrTimeout
	default:
		return i18n.KeyMediaErrExec
	}
}
