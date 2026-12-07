package ui

import (
	"fmt"
	mygoui "github.com/egoist/mygo/ui"
	"strings"
	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/components"
	"tiny-cut/internal/ui/theme"
)

func renderInspectorPreviewCard(
	c *mygoui.Context,
	act inspectorActions,
	pal theme.Palette,
	lang i18n.Language,
	snap inspectorSnapshot,
) {
	renderInspectorCard(c, pal, func() {
		modeKey := i18n.KeyInspectorModeTrack
		if snap.mode == PreviewModeAsset {
			modeKey = i18n.KeyInspectorModeAsset
		}
		dotColor := pal.TextMuted
		switch {
		case snap.previewMissing:
			dotColor = pal.Danger
		case snap.playing:
			dotColor = pal.Accent
		}

		renderInspectorSectionHeader(c, pal, i18n.T(lang, i18n.KeyInspectorSectionPreview), func() {
			mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
				mygoui.Box(c).
					Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).
					Radius(theme.Radius.Pill).
					Background(dotColor)
				mygoui.Text(c, i18n.T(lang, modeKey)).
					SingleLine().
					FontSize(theme.Typography.SizeXS).
					FontWeight(theme.Typography.WeightMedium).
					TextColor(pal.Text)
			})
		})

		if snap.previewName != "" {
			if snap.hasPreviewAsset && !snap.previewMissing {
				srcKey := i18n.KeyInspectorDecodeOriginal
				if snap.previewAsset.PreprocessedPath != "" {
					srcKey = i18n.KeyInspectorDecodeCache
				}
				renderInspectorKVRow(c, pal, i18n.T(lang, i18n.KeyInspectorDecodeSource), i18n.T(lang, srcKey), false, pal.TextMuted)
			}

			tcLabelKey := i18n.KeyInspectorSourceTime
			if snap.mode == PreviewModeAsset {
				tcLabelKey = i18n.KeyInspectorAssetPos
			}
			renderInspectorKVRow(c, pal, i18n.T(lang, tcLabelKey), timeline.FormatTimecode(snap.previewSourceTC), true, pal.Text)

			// Unlabeled filename at the bottom.
			mygoui.Text(c, snap.previewName).
				SingleLine().
				TruncateMiddle().
				FontSize(theme.Typography.SizeSM).
				FontWeight(theme.Typography.WeightMedium).
				TextColor(pal.Text)
		} else {
			mygoui.Text(c, i18n.T(lang, i18n.KeyInspectorPreviewIdle)).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.TextMuted)
		}

		if snap.mode == PreviewModeAsset && snap.timelineClipCount > 0 && act.onBackToTrack != nil {
			if components.Button(c, pal, i18n.T(lang, i18n.KeyPreviewBackToTrack), components.ButtonOptions{
				Key:       "inspector-back-to-track",
				Variant:   components.ButtonDefault,
				Size:      components.ButtonSize2XS,
				FillWidth: true,
				Tooltip:   i18n.T(lang, i18n.KeyTooltipPreviewBackToTrack),
			}).Clicked() {
				act.onBackToTrack()
			}
		}
	})
}

func renderInspectorClipCard(
	c *mygoui.Context,
	pal theme.Palette,
	lang i18n.Language,
	snap inspectorSnapshot,
) {
	renderInspectorCard(c, pal, func() {
		renderInspectorSectionHeader(c, pal, i18n.T(lang, i18n.KeyInspectorSectionClip), nil)

		if snap.multiSelectedCount > 1 {
			renderInspectorKVRow(c, pal, i18n.T(lang, i18n.KeyInspectorClipDuration), timeline.FormatTimecode(snap.multiSelectedDur), true, pal.Text)
			mygoui.Text(c, i18n.Tf(lang, i18n.KeyInspectorMultiSelected, snap.multiSelectedCount)).
				SingleLine().
				FontSize(theme.Typography.SizeXS).
				FontWeight(theme.Typography.WeightMedium).
				TextColor(pal.TextMuted)
			return
		}

		clip := snap.inspectedClip
		// Short duration row first, longer range rows below, unlabeled clip name at the bottom.
		renderInspectorKVRow(
			c, pal,
			i18n.T(lang, i18n.KeyInspectorClipDuration),
			timeline.FormatTimecode(clip.Duration()),
			true, pal.Text,
		)
		renderInspectorKVRow(
			c, pal,
			i18n.T(lang, i18n.KeyInspectorClipRange),
			fmt.Sprintf("%s → %s", timeline.FormatTimecode(clip.SourceIn), timeline.FormatTimecode(clip.SourceOut)),
			true, pal.Text,
		)
		renderInspectorKVRow(
			c, pal,
			i18n.T(lang, i18n.KeyInspectorTrackRange),
			fmt.Sprintf("%s → %s", timeline.FormatTimecode(clip.TimelineStart), timeline.FormatTimecode(clip.TimelineEnd)),
			true, pal.TextMuted,
		)
		if clip.Name != "" && clip.Name != snap.previewName {
			mygoui.Text(c, clip.Name).
				SingleLine().
				TruncateMiddle().
				FontSize(theme.Typography.SizeXS).
				FontWeight(theme.Typography.WeightMedium).
				TextColor(pal.TextMuted)
		}
	})
}

func renderInspectorMediaCard(
	c *mygoui.Context,
	act inspectorActions,
	pal theme.Palette,
	lang i18n.Language,
	snap inspectorSnapshot,
) {
	asset := snap.inspectedAsset
	renderInspectorCard(c, pal, func() {
		dotColor, badgeKey := healthBadgeSpec(pal, asset.Status)
		if asset.IsMissing() {
			dotColor = pal.Danger
			badgeKey = i18n.KeyMediaMissingBadge
		}

		renderInspectorSectionHeader(c, pal, i18n.T(lang, i18n.KeyInspectorSectionMedia), func() {
			mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
				mygoui.Box(c).
					Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).
					Radius(theme.Radius.Pill).
					Background(dotColor)
				labelColor := pal.TextMuted
				if asset.Status == media.HealthError || asset.IsMissing() {
					labelColor = pal.Danger
				}
				mygoui.Text(c, i18n.T(lang, badgeKey)).
					SingleLine().
					FontSize(theme.Typography.SizeXS).
					TextColor(labelColor)
			})
		})

		if asset.IsMissing() {
			if asset.Name != "" && asset.Name != snap.previewName {
				mygoui.Text(c, asset.Name).
					SingleLine().
					TruncateMiddle().
					FontSize(theme.Typography.SizeXS).
					FontWeight(theme.Typography.WeightMedium).
					TextColor(pal.Text)
			}
			if asset.Path != "" {
				mygoui.Text(c, asset.Path).
					SingleLine().
					TruncateMiddle().
					Font(theme.Typography.MonoFamily).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted)
			}
			if asset.ID != "" && act.onRelocateAsset != nil {
				if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaRelocate), components.ButtonOptions{
					Key:       "inspector-relocate-" + asset.ID,
					Variant:   components.ButtonDefault,
					Size:      components.ButtonSize2XS,
					FillWidth: true,
					Tooltip:   i18n.T(lang, i18n.KeyTooltipMediaRelocate),
				}).Clicked() {
					act.onRelocateAsset(asset.ID)
				}
			}
			return
		}

		switch asset.Status {
		case media.HealthPending:
			mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
				label := i18n.T(lang, i18n.KeyMediaProbing)
				components.Spinner(c, pal, theme.Spacing.SpinnerSizeSM, label, true)
				mygoui.Text(c, label).
					SingleLine().
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted)
			})
			if asset.Name != "" && asset.Name != snap.previewName {
				mygoui.Text(c, asset.Name).
					SingleLine().
					TruncateMiddle().
					FontSize(theme.Typography.SizeXS).
					FontWeight(theme.Typography.WeightMedium).
					TextColor(pal.Text)
			}
		case media.HealthError:
			mygoui.Text(c, i18n.T(lang, probeErrorKey(asset.ErrKind))).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.Danger)
			if asset.Name != "" && asset.Name != snap.previewName {
				mygoui.Text(c, asset.Name).
					SingleLine().
					TruncateMiddle().
					FontSize(theme.Typography.SizeXS).
					FontWeight(theme.Typography.WeightMedium).
					TextColor(pal.Text)
			}
		default:
			p := asset.Probe
			// Short labeled rows first -> longer composite spec rows below.
			renderInspectorKVRow(c, pal, i18n.T(lang, i18n.KeyInspectorTimelineRefs), fmt.Sprintf("%d", asset.RefCount), true, pal.TextMuted)
			if container := formatContainerLabel(p); container != "" {
				renderInspectorKVRow(c, pal, i18n.T(lang, i18n.KeyInspectorContainer), container, true, pal.TextMuted)
			}
			if p.BitRate > 0 {
				renderInspectorKVRow(c, pal, i18n.T(lang, i18n.KeyInspectorBitrate), formatBitrate(p.BitRate), true, pal.TextMuted)
			}
			if p.Width > 0 && p.Height > 0 {
				renderInspectorKVRow(c, pal, i18n.T(lang, i18n.KeyInspectorResolution), fmt.Sprintf("%dx%d", p.Width, p.Height), true, pal.Text)
			}
			if fps := media.EffectiveFPS(p); fps > 0 {
				fpsVal := media.FormatFPSLabel(fps)
				fpsColor := pal.Text
				if p.IsVFR {
					fpsVal += " · VFR"
					fpsColor = pal.Warning
				} else {
					fpsVal += " · CFR"
				}
				renderInspectorKVRow(c, pal, i18n.T(lang, i18n.KeyInspectorFrameRate), fpsVal, true, fpsColor)
			}
			if codec := media.FormatCodecLabel(p.VideoCodec); codec != "" {
				val := codec
				if p.PixFmt != "" {
					val += " · " + p.PixFmt
				}
				renderInspectorKVRow(c, pal, i18n.T(lang, i18n.KeyInspectorVideoCodec), val, true, pal.Text)
			}
			audioVal := i18n.T(lang, i18n.KeyInspectorNoAudio)
			audioMono := false
			if p.HasAudio {
				audioVal = formatAudioSummary(p)
				audioMono = true
			}
			renderInspectorKVRow(c, pal, i18n.T(lang, i18n.KeyInspectorAudio), audioVal, audioMono, pal.TextMuted)

			// Unlabeled asset name and diagnostic reasons strictly at the bottom.
			if asset.Name != "" && asset.Name != snap.previewName {
				mygoui.Text(c, asset.Name).
					SingleLine().
					TruncateMiddle().
					FontSize(theme.Typography.SizeXS).
					FontWeight(theme.Typography.WeightMedium).
					TextColor(pal.TextMuted)
			}

			for _, reason := range inspectorHealthReasons(lang, asset) {
				mygoui.Text(c, "• "+reason).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.Warning)
			}

			if asset.PreprocessState != media.PreprocessQueued && asset.PreprocessState != media.PreprocessRunning {
				if actionKey, ok := cardPreprocessActionKey(asset); ok && act.onPreprocessAsset != nil {
					if components.Button(c, pal, i18n.T(lang, actionKey), components.ButtonOptions{
						Key:       "inspector-prep-" + asset.ID,
						Variant:   components.ButtonDefault,
						Size:      components.ButtonSize2XS,
						FillWidth: true,
						Tooltip:   i18n.T(lang, cardPreprocessTooltipKey(actionKey)),
					}).Clicked() {
						act.onPreprocessAsset(asset.ID, c.Services())
					}
				}
			}
		}
	})
}

func renderInspectorExportCard(
	c *mygoui.Context,
	act inspectorActions,
	pal theme.Palette,
	lang i18n.Language,
	snap inspectorSnapshot,
) {
	if !snap.hasExportSnap {
		return
	}
	exp := snap.exportSnap
	services := c.Services()

	renderInspectorCard(c, pal, func() {
		renderInspectorSectionHeader(c, pal, i18n.T(lang, i18n.KeyInspectorSectionExport), nil)

		encLabel := snap.encoder
		if encLabel == "" {
			encLabel = i18n.T(lang, i18n.KeySettingsEncoderNone)
		}

		if !exp.Running && snap.timelineClipCount == 0 {
			renderInspectorKVRow(c, pal, i18n.T(lang, i18n.KeyInspectorExportEncoder), encLabel, snap.encoder != "", pal.TextMuted)
			mygoui.Text(c, i18n.T(lang, i18n.KeyInspectorExportEmpty)).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.TextMuted)
		} else {
			activeEncText := exp.PreferredEncoder
			if activeEncText == "" {
				activeEncText = encLabel
			}
			useLossless := exp.Lossless && exp.Eligibility.Eligible
			useCompress := exp.Compress && !useLossless
			if useLossless {
				activeEncText = i18n.T(lang, i18n.KeyExportEncoderCopy)
			}
			if exp.Running && exp.Progress.Encoder != "" {
				if exp.Progress.Encoder == "copy" {
					activeEncText = i18n.T(lang, i18n.KeyExportEncoderCopy)
				} else {
					activeEncText = exp.Progress.Encoder
				}
			}

			// 1. Short labeled rows first -> longer rows below.
			renderInspectorKVRow(c, pal, i18n.T(lang, i18n.KeyInspectorExportEncoder), activeEncText, !useLossless && snap.encoder != "", pal.TextMuted)

			if exp.Target.Width > 0 && exp.Target.Height > 0 {
				targetStr := fmt.Sprintf(
					"%s · %s",
					media.FormatResolutionLabel(exp.Target.Width, exp.Target.Height),
					media.FormatFPSLabel(exp.Target.FPS),
				)
				renderInspectorKVRow(c, pal, i18n.T(lang, i18n.KeyInspectorExportTarget), targetStr, true, pal.Text)
			}

			clipsStr := fmt.Sprintf("%d · %s", exp.ClipCount, timeline.FormatTimecode(exp.TotalDur))
			renderInspectorKVRow(c, pal, i18n.T(lang, i18n.KeyInspectorExportClips), clipsStr, true, pal.Text)

			var (
				pipeDot   mygoui.Color
				pipeText  string
				pipeColor = pal.Text
				reasonKey i18n.Key
			)
			switch {
			case exp.MissingClips > 0:
				pipeDot = pal.Danger
				pipeText = i18n.Tf(lang, i18n.KeyInspectorExportMissing, exp.MissingClips)
				pipeColor = pal.Danger
			case useCompress:
				pipeDot = pal.Accent
				pipeText = i18n.T(lang, i18n.KeyInspectorExportCompress)
				pipeColor = pal.Text
			case exp.Eligibility.Eligible:
				pipeDot = pal.Success
				pipeText = i18n.T(lang, i18n.KeyInspectorExportLossless)
			default:
				pipeDot = pal.TextMuted
				pipeText = i18n.T(lang, i18n.KeyInspectorExportReencode)
				reasonKey = losslessIneligibleReasonKey(exp.Eligibility.Reason)
			}
			if exp.MissingClips == 0 && !exp.Eligibility.Eligible && reasonKey == "" {
				reasonKey = losslessIneligibleReasonKey(exp.Eligibility.Reason)
			}

			mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
				mygoui.Text(c, i18n.T(lang, i18n.KeyInspectorExportMode)).
					SingleLine().
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted).
					Shrink(0)
				mygoui.Box(c).Grow(1)
				mygoui.Row(c).Shrink(1).MinWidth(0).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
					mygoui.Box(c).
						Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).
						Radius(theme.Radius.Pill).
						Background(pipeDot).
						Shrink(0)
					mygoui.Text(c, pipeText).
						SingleLine().
						TruncateMiddle().
						FontSize(theme.Typography.SizeXS).
						TextColor(pipeColor)
				})
			})

			if exp.Eligibility.Eligible {
				swRow := mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center)
				if exp.Running {
					swRow = swRow.Opacity(0.55).IgnoreInput(true)
				}
				swRow.Children(func() {
					mygoui.Text(c, i18n.T(lang, i18n.KeyInspectorExportLosslessSw)).
						SingleLine().
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.Text).
						Grow(1)
					toggleVal := exp.Lossless
					if components.Switch(c, pal, &toggleVal, i18n.T(lang, i18n.KeyInspectorExportLosslessSw)).Changed() && !exp.Running && act.export != nil {
						act.export.SetLossless(toggleVal)
					}
				})
			}

			compRow := mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center)
			if exp.Running {
				compRow = compRow.Opacity(0.55).IgnoreInput(true)
			}
			compRow.Children(func() {
				mygoui.Text(c, i18n.T(lang, i18n.KeyInspectorExportCompressSw)).
					SingleLine().
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.Text).
					Grow(1)
				compVal := useCompress
				if components.Switch(c, pal, &compVal, i18n.T(lang, i18n.KeyInspectorExportCompressSw)).Changed() && !exp.Running && act.export != nil {
					act.export.SetCompress(compVal)
				}
			})

			// Output path labeled row + browse trigger, with truncated path directly below.
			mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
				mygoui.Text(c, i18n.T(lang, i18n.KeyExportPathLabel)).
					SingleLine().
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted).
					Grow(1)
				if components.Button(c, pal, i18n.T(lang, i18n.KeyInspectorExportBrowse), components.ButtonOptions{
					Key:      "inspector-export-browse",
					Variant:  components.ButtonDefault,
					Size:     components.ButtonSize2XS,
					Disabled: exp.Running || exp.Browsing,
				}).Clicked() && act.export != nil {
					act.export.BrowseOutputPath(services)
				}
			})
			if exp.OutputPath != "" {
				mygoui.Text(c, exp.OutputPath).
					SingleLine().
					TruncateMiddle().
					Font(theme.Typography.MonoFamily).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.Text)
			}

			// 2. Unlabeled hints & outcome notices strictly below all labeled rows.
			switch {
			case exp.Running:
				mygoui.Text(c, i18n.T(lang, i18n.KeyInspectorExportSnapshot)).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted)
			case reasonKey != "":
				mygoui.Text(c, i18n.T(lang, reasonKey)).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted)
			}

			switch exp.Status {
			case ExportDone:
				mygoui.Text(c, i18n.T(lang, i18n.KeyExportDoneTitle)).
					SingleLine().
					FontSize(theme.Typography.SizeXS).
					FontWeight(theme.Typography.WeightSemibold).
					TextColor(pal.Success)
				mygoui.Text(c, i18n.Tf(
					lang,
					i18n.KeyExportDoneMeta,
					formatByteSize(exp.Result.FileSize),
					timeline.FormatTimecode(exp.Result.Elapsed),
					exp.Result.Encoder,
				)).
					SingleLine().
					TruncateMiddle().
					Font(theme.Typography.MonoFamily).
					FontFeatures(theme.Typography.TabularNums).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted)
				mygoui.Row(c).FillWidth().Gap(theme.Spacing.XS).Children(func() {
					if components.Button(c, pal, i18n.T(lang, i18n.KeyInspectorExportReveal), components.ButtonOptions{
						Key:       "inspector-export-reveal",
						Variant:   components.ButtonDefault,
						Size:      components.ButtonSize2XS,
						FillWidth: true,
					}).Clicked() && act.export != nil {
						_ = act.export.RevealOutput()
					}
					if components.Button(c, pal, i18n.T(lang, i18n.KeyInspectorExportPlay), components.ButtonOptions{
						Key:       "inspector-export-play",
						Variant:   components.ButtonDefault,
						Size:      components.ButtonSize2XS,
						FillWidth: true,
					}).Clicked() && act.export != nil {
						_ = act.export.PlayOutput()
					}
				})
				if exp.ActionErr != "" {
					mygoui.Text(c, i18n.Tf(lang, i18n.KeyExportErrAction, exp.ActionErr)).
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.Danger)
				}
			case ExportFailed:
				mygoui.Text(c, exportErrorMessage(lang, exp.ErrKind, exp.ErrDetail, exp.MissingClips)).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.Danger)
			case ExportCanceled:
				mygoui.Text(c, i18n.T(lang, i18n.KeyExportCanceledTitle)).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted)
			}

			// 3. Primary inline export / stop button.
			if exp.Running {
				if components.Button(c, pal, i18n.T(lang, i18n.KeyInspectorExportCancel), components.ButtonOptions{
					Key:       "inspector-export-cancel",
					Variant:   components.ButtonDefault,
					Size:      components.ButtonSizeSM,
					FillWidth: true,
				}).Clicked() && act.export != nil {
					act.export.RequestCancel()
				}
			} else {
				if components.Button(c, pal, i18n.T(lang, i18n.KeyInspectorExportAction), components.ButtonOptions{
					Key:       "inspector-export-start",
					Variant:   components.ButtonPrimary,
					Size:      components.ButtonSizeSM,
					FillWidth: true,
					Disabled:  exp.MissingClips > 0 || exp.ClipCount == 0,
				}).Clicked() && act.export != nil {
					act.export.StartInline(services)
				}
			}

			// 4. Bottom-anchored progress bar while running or immediately after completion.
			if exp.Running {
				frac := -1.0
				pctDisplay := 0.0
				if exp.Progress.Percent >= 0 {
					pctDisplay = min(max(exp.Progress.Percent, 0), 100)
					frac = pctDisplay / 100
				}
				speedStr := "--"
				if exp.Progress.Speed > 0 {
					speedStr = fmt.Sprintf("%.1fx", exp.Progress.Speed)
				}
				progressLine := fmt.Sprintf("%5.1f%% · %s · %s", pctDisplay, speedStr, media.FormatETA(exp.Progress.ETA))
				if exp.Stage == ExportStagePreprocess {
					totalItems := max(exp.PrepTotal, 1)
					curItem := min(exp.PrepDone+1, totalItems)
					progressLine = fmt.Sprintf("%5.1f%% · %s · %s", pctDisplay, i18n.Tf(lang, i18n.KeyInspectorExportPreprocess, curItem, totalItems), media.FormatETA(exp.Progress.ETA))
				}
				mygoui.Text(c, progressLine).
					SingleLine().
					Font(theme.Typography.MonoFamily).
					FontFeatures(theme.Typography.TabularNums).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted)
				components.ProgressBar(c, pal, "inspector-export-progress", frac, theme.Spacing.ProgressBarHeight)
			} else if exp.Status == ExportDone {
				components.ProgressBar(c, pal, "inspector-export-progress", 1.0, theme.Spacing.ProgressBarHeight)
			}
		}

		if (!exp.Running || exp.Stage != ExportStagePreprocess) && (snap.prepSummary.Running > 0 || snap.prepSummary.Queued > 0) {
			done := min(snap.prepSummary.Completed+snap.prepSummary.Running, max(snap.prepSummary.BatchTotal, snap.prepSummary.Running))
			total := max(snap.prepSummary.BatchTotal, done)
			mygoui.Text(c, i18n.Tf(lang, i18n.KeyInspectorPreprocessActive, done, total)).
				SingleLine().
				Font(theme.Typography.MonoFamily).
				FontFeatures(theme.Typography.TabularNums).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.TextMuted)
			components.ProgressBar(c, pal, "inspector-prep-progress", preprocessBarFraction(snap.prepSummary.OverallPercent), theme.Spacing.ProgressBarHeight)
		}
	})
}

func renderInspectorShortcutsCard(
	c *mygoui.Context,
	pal theme.Palette,
	lang i18n.Language,
) {
	shortcuts := []struct {
		key   string
		label i18n.Key
	}{
		{"Space", i18n.KeyInspectorShortcutPlay},
		{"S", i18n.KeyInspectorShortcutSplit},
		{"Q / W", i18n.KeyInspectorShortcutRipple},
		{"← / →", i18n.KeyInspectorShortcutStep},
		{"Shift+S", i18n.KeyInspectorShortcutSnapshot},
		{"Ctrl+I", i18n.KeyInspectorShortcutInspector},
	}

	renderInspectorCard(c, pal, func() {
		renderInspectorSectionHeader(c, pal, i18n.T(lang, i18n.KeyInspectorSectionShortcuts), nil)
		for _, item := range shortcuts {
			mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
				mygoui.Text(c, i18n.T(lang, item.label)).
					SingleLine().
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted).
					Grow(1)
				mygoui.Row(c).
					Padding(theme.Spacing.KbdPadY, theme.Spacing.KbdPadX).
					Background(pal.TooltipKbdBg).
					Radius(theme.Radius.SM).
					Shrink(0).
					Children(func() {
						mygoui.Text(c, item.key).
							SingleLine().
							Font(theme.Typography.MonoFamily).
							FontSize(theme.Typography.SizeXS).
							TextColor(pal.TooltipKbdText)
					})
			})
		}
	})
}

func inspectorHealthReasons(lang i18n.Language, asset media.Asset) []string {
	reasons := make([]string, 0, len(asset.Probe.Reasons)+1)
	for _, r := range asset.Probe.Reasons {
		switch r {
		case media.ReasonVFR:
			reasons = append(reasons, i18n.T(lang, i18n.KeyInspectorReasonVFR))
		case media.ReasonContainerUnsupported:
			reasons = append(reasons, i18n.T(lang, i18n.KeyInspectorReasonContainer))
		case media.ReasonCodecUnsupported:
			reasons = append(reasons, i18n.T(lang, i18n.KeyInspectorReasonVideoCodec))
		case media.ReasonAudioCodecUnsupported:
			reasons = append(reasons, i18n.T(lang, i18n.KeyInspectorReasonAudioCodec))
		case media.ReasonTimestampAnomaly:
			reasons = append(reasons, i18n.T(lang, i18n.KeyInspectorReasonTimestamp))
		}
	}
	if asset.SpecMismatch {
		reasons = append(reasons, i18n.T(lang, i18n.KeyInspectorReasonSpecMismatch))
	}
	return reasons
}

func losslessIneligibleReasonKey(reason media.LosslessIneligibleReason) i18n.Key {
	switch reason {
	case media.LosslessReasonVFR:
		return i18n.KeyInspectorExportReasonVFR
	case media.LosslessReasonUnsupportedCodec:
		return i18n.KeyInspectorExportReasonCodec
	case media.LosslessReasonSpecMismatch:
		return i18n.KeyInspectorExportReasonSpec
	case media.LosslessReasonAudioMismatch:
		return i18n.KeyInspectorExportReasonAudio
	default:
		return ""
	}
}

func formatBitrate(bps int64) string {
	const (
		kbps = 1000
		mbps = 1000 * kbps
	)
	if bps >= mbps {
		return fmt.Sprintf("%.1f Mbps", float64(bps)/float64(mbps))
	}
	return fmt.Sprintf("%d kbps", (bps+kbps/2)/kbps)
}

func formatAudioSummary(p media.ProbeResult) string {
	parts := make([]string, 0, 3)
	if codec := media.FormatCodecLabel(p.AudioCodec); codec != "" {
		parts = append(parts, codec)
	}
	if p.AudioSampleRate > 0 {
		if p.AudioSampleRate%1000 == 0 {
			parts = append(parts, fmt.Sprintf("%dkHz", p.AudioSampleRate/1000))
		} else {
			parts = append(parts, fmt.Sprintf("%.1fkHz", float64(p.AudioSampleRate)/1000))
		}
	}
	if p.AudioChannels > 0 {
		parts = append(parts, fmt.Sprintf("%dch", p.AudioChannels))
	}
	return strings.Join(parts, " · ")
}

func formatContainerLabel(p media.ProbeResult) string {
	if ext := strings.TrimSpace(p.ContainerExt); ext != "" {
		return ext
	}
	return strings.TrimSpace(p.FormatName)
}
