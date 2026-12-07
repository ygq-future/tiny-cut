package ui

import (
	"fmt"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/components"
	"tiny-cut/internal/ui/theme"
)

// RenderExportModal renders the single-standard anti-freeze export dialog.
func RenderExportModal(
	c *mygoui.Context,
	s *ExportState,
	pal theme.Palette,
	lang i18n.Language,
) {
	if s == nil {
		return
	}

	services := c.Services()
	snap := s.modalSnapshot(services)

	modalOpen := snap.open
	components.Modal(c, pal, &modalOpen, components.ModalOptions{
		Title:          i18n.T(lang, i18n.KeyExportTitle),
		CloseLabel:     i18n.T(lang, i18n.KeyExportClose),
		MaxWidth:       theme.Spacing.ModalMaxWidth,
		PreventDismiss: snap.status == ExportRunning,
	}, func() {
		useLossless := snap.lossless && snap.elig.Eligible
		useCompress := snap.compress && !useLossless
		formatText := i18n.T(lang, i18n.KeyExportFormatStandard)
		encoderText := snap.prefEnc
		if encoderText == "" {
			encoderText = "libx264"
		}
		if useLossless {
			formatText = i18n.T(lang, i18n.KeyExportFormatLossless)
			encoderText = i18n.T(lang, i18n.KeyExportEncoderCopy)
		} else if useCompress {
			formatText = i18n.T(lang, i18n.KeyExportFormatCompressed)
		}
		if snap.status == ExportRunning && snap.prog.Encoder != "" {
			if snap.prog.Encoder == "copy" {
				encoderText = i18n.T(lang, i18n.KeyExportEncoderCopy)
			} else {
				encoderText = snap.prog.Encoder
			}
		}

		resTag := media.FormatResolutionLabel(snap.target.Width, snap.target.Height)
		fpsTag := media.FormatFPSLabel(snap.target.FPS)
		specSummary := i18n.Tf(
			lang,
			i18n.KeyExportSpecValue,
			resTag,
			fpsTag,
			snap.clipCount,
			timeline.FormatTimecode(snap.totalDur),
		)

		// Summary card: canonical format, target spec, active encoder, and output path
		mygoui.Column(c).
			FillWidth().
			Padding(theme.Spacing.MD).
			Gap(theme.Spacing.SM).
			Background(pal.SurfaceElevated).
			Border(1, pal.Border).
			Radius(theme.Radius.LG).
			Children(func() {
				renderExportMetaRow(c, pal, i18n.T(lang, i18n.KeyExportFormatLabel), formatText, false)
				renderExportMetaRow(c, pal, i18n.T(lang, i18n.KeyExportSpecLabel), specSummary, true)
				renderExportMetaRow(c, pal, i18n.T(lang, i18n.KeyExportEncoderLabel), encoderText, true)

				if snap.status != ExportRunning {
					fpsVal := snap.targetFPS
					fpsOptions := make([]components.RadioOption[int], 0, len(media.TargetFPSPresets))
					for _, preset := range media.TargetFPSPresets {
						label := i18n.T(lang, i18n.KeyTargetFPSAuto)
						if preset > 0 {
							label = media.FormatFPSLabel(float64(preset))
						}
						fpsOptions = append(fpsOptions, components.RadioOption[int]{
							Value: preset,
							Label: label,
						})
					}
					mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
						mygoui.Text(c, i18n.T(lang, i18n.KeyTargetFPSLabel)).
							SingleLine().
							FontSize(theme.Typography.SizeSM).
							TextColor(pal.TextMuted).
							Grow(1)
						if components.RadioGroup(c, pal, i18n.T(lang, i18n.KeyTargetFPSLabel), &fpsVal, fpsOptions) {
							s.SetTargetFPS(fpsVal)
						}
					})
				}

				mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
					mygoui.Text(c, i18n.T(lang, i18n.KeyExportPathLabel)).
						SingleLine().
						FontSize(theme.Typography.SizeSM).
						TextColor(pal.TextMuted)
					mygoui.Text(c, snap.outPath).
						SingleLine().
						Font(theme.Typography.MonoFamily).
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.Text).
						Grow(1)
					if snap.status != ExportRunning {
						if components.Button(c, pal, i18n.T(lang, i18n.KeyExportBrowse), components.ButtonOptions{
							Variant:  components.ButtonDefault,
							Size:     components.ButtonSizeXS,
							Disabled: !snap.canBrowse,
						}).Clicked() {
							s.BrowseOutputPath(services)
						}
					}
				})
			})

		// Fast lossless concat toggle (shown strictly when 100% identical CFR H.264 specs)
		if snap.elig.Eligible && snap.status != ExportRunning {
			toggleVal := snap.lossless
			mygoui.Column(c).
				FillWidth().
				Padding(theme.Spacing.SM, theme.Spacing.MD).
				Gap(theme.Spacing.XS).
				Background(pal.SurfaceElevated).
				Border(1, pal.Border).
				Radius(theme.Radius.MD).
				Children(func() {
					mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
						mygoui.Text(c, i18n.T(lang, i18n.KeyExportLosslessLabel)).
							FontSize(theme.Typography.SizeBase).
							FontWeight(theme.Typography.WeightMedium).
							TextColor(pal.Text).
							Grow(1)
						if components.Switch(c, pal, &toggleVal, i18n.T(lang, i18n.KeyExportLosslessLabel)).Changed() {
							s.SetLossless(toggleVal)
						}
					})
					mygoui.Text(c, i18n.T(lang, i18n.KeyExportLosslessHint)).
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.TextMuted)
				})
		}

		// Default compression preset toggle (mutually exclusive with lossless stream-copy)
		if snap.status != ExportRunning {
			compressVal := useCompress
			mygoui.Column(c).
				FillWidth().
				Padding(theme.Spacing.SM, theme.Spacing.MD).
				Gap(theme.Spacing.XS).
				Background(pal.SurfaceElevated).
				Border(1, pal.Border).
				Radius(theme.Radius.MD).
				Children(func() {
					mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
						mygoui.Text(c, i18n.T(lang, i18n.KeyExportCompressLabel)).
							FontSize(theme.Typography.SizeBase).
							FontWeight(theme.Typography.WeightMedium).
							TextColor(pal.Text).
							Grow(1)
						if components.Switch(c, pal, &compressVal, i18n.T(lang, i18n.KeyExportCompressLabel)).Changed() {
							s.SetCompress(compressVal)
						}
					})
					mygoui.Text(c, i18n.T(lang, i18n.KeyExportCompressHint)).
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.TextMuted)
				})
		}

		// Live progress / result / error state
		if snap.missingClips > 0 && snap.status != ExportRunning {
			mygoui.Row(c).
				FillWidth().
				Padding(theme.Spacing.SM, theme.Spacing.MD).
				Background(pal.SurfaceElevated).
				Border(1, pal.Danger).
				Radius(theme.Radius.MD).
				Children(func() {
					mygoui.Text(c, i18n.Tf(lang, i18n.KeyExportErrMissingClips, snap.missingClips)).
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.Danger)
				})
		}

		switch snap.status {
		case ExportRunning:
			renderExportRunningState(c, s, pal, lang, snap.stage, snap.prepDone, snap.prepTotal, snap.prog, snap.totalDur)
		case ExportDone:
			renderExportDoneState(c, s, pal, lang, snap.res, snap.actionErr)
		case ExportCanceled:
			renderExportCanceledState(c, s, pal, lang, services)
		case ExportFailed:
			renderExportFailedState(c, s, pal, lang, snap.errKind, snap.errDetail, snap.missingClips, snap.rawLog, snap.logExpanded, services)
		default:
			renderExportIdleActions(c, s, pal, lang, snap.missingClips > 0, services)
		}
	})

	if !modalOpen && snap.status != ExportRunning && s.IsOpen() {
		s.CloseModal()
	}
}

func renderExportMetaRow(c *mygoui.Context, pal theme.Palette, label, value string, mono bool) {
	mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
		mygoui.Text(c, label).
			SingleLine().
			FontSize(theme.Typography.SizeSM).
			TextColor(pal.TextMuted).
			Grow(1)
		txt := mygoui.Text(c, value).
			SingleLine().
			FontSize(theme.Typography.SizeSM).
			TextColor(pal.Text)
		if mono {
			txt.Font(theme.Typography.MonoFamily).
				FontFeatures(theme.Typography.TabularNums)
		}
	})
}

func renderExportIdleActions(
	c *mygoui.Context,
	s *ExportState,
	pal theme.Palette,
	lang i18n.Language,
	disableStart bool,
	services mygoui.Services,
) {
	mygoui.Row(c).FillWidth().AlignItems(mygoui.Center).Gap(theme.Spacing.SM).Children(func() {
		mygoui.Box(c).Grow(1)
		if components.Button(c, pal, i18n.T(lang, i18n.KeyExportCancel), components.ButtonOptions{
			Variant: components.ButtonGhost,
			Size:    components.ButtonSizeSM,
		}).Clicked() {
			s.CloseModal()
		}
		if components.Button(c, pal, i18n.T(lang, i18n.KeyExportStart), components.ButtonOptions{
			Variant:  components.ButtonPrimary,
			Size:     components.ButtonSizeSM,
			Disabled: disableStart,
		}).Clicked() {
			s.Start(services)
		}
	})
}

func renderExportRunningState(
	c *mygoui.Context,
	s *ExportState,
	pal theme.Palette,
	lang i18n.Language,
	stage ExportStage,
	prepDone int,
	prepTotal int,
	prog media.ExportProgress,
	totalDur time.Duration,
) {
	total := prog.Total
	if total <= 0 {
		total = totalDur
	}
	frac := -1.0
	pctDisplay := 0.0
	if prog.Percent >= 0 {
		pctDisplay = min(max(prog.Percent, 0), 100)
		frac = pctDisplay / 100
	}
	speedStr := "--"
	if prog.Speed > 0 {
		speedStr = fmt.Sprintf("%.1fx", prog.Speed)
	}
	stageLabel := i18n.T(lang, i18n.KeyExportRunningLabel)
	if stage == ExportStagePreprocess {
		totalItems := max(prepTotal, 1)
		curItem := min(prepDone+1, totalItems)
		stageLabel = i18n.Tf(lang, i18n.KeyExportPreprocessLabel, curItem, totalItems)
	}

	mygoui.Column(c).FillWidth().Gap(theme.Spacing.SM).Children(func() {
		mygoui.Row(c).FillWidth().Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
			components.Spinner(c, pal, theme.Spacing.SpinnerSizeSM, "", false)
			mygoui.Text(c, stageLabel).
				SingleLine().
				FontSize(theme.Typography.SizeSM).
				FontWeight(theme.Typography.WeightMedium).
				TextColor(pal.Text).
				Grow(1)
			if prog.Encoder != "" {
				mygoui.Row(c).
					Padding(theme.Spacing.BadgePadY, theme.Spacing.BadgePadX).
					Background(pal.BadgeBg).
					Radius(theme.Radius.Pill).
					Children(func() {
						mygoui.Text(c, prog.Encoder).
							SingleLine().
							Font(theme.Typography.MonoFamily).
							FontSize(theme.Typography.SizeXS).
							TextColor(pal.BadgeText)
					})
			}
		})

		components.ProgressBar(c, pal, "export-progress-bar", frac, theme.Spacing.ProgressBarHeight)

		mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
			mygoui.Text(c, i18n.Tf(
				lang,
				i18n.KeyExportProgressLine,
				pctDisplay,
				timeline.FormatTimecode(prog.Processed),
				timeline.FormatTimecode(total),
			)).
				SingleLine().
				Font(theme.Typography.MonoFamily).
				FontFeatures(theme.Typography.TabularNums).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.Text).
				Grow(1)

			mygoui.Text(c, i18n.Tf(
				lang,
				i18n.KeyExportSpeedETA,
				speedStr,
				media.FormatETA(prog.ETA),
			)).
				SingleLine().
				Font(theme.Typography.MonoFamily).
				FontFeatures(theme.Typography.TabularNums).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.TextMuted)
		})
	})

	mygoui.Row(c).FillWidth().AlignItems(mygoui.Center).Gap(theme.Spacing.SM).Children(func() {
		mygoui.Box(c).Grow(1)
		if components.Button(c, pal, i18n.T(lang, i18n.KeyExportCancelRunning), components.ButtonOptions{
			Variant: components.ButtonDefault,
			Size:    components.ButtonSizeSM,
		}).Clicked() {
			s.RequestCancel()
		}
	})
}

func renderExportDoneState(
	c *mygoui.Context,
	s *ExportState,
	pal theme.Palette,
	lang i18n.Language,
	res media.ExportResult,
	actionErr string,
) {
	mygoui.Column(c).
		FillWidth().
		Padding(theme.Spacing.MD).
		Gap(theme.Spacing.XS).
		Background(pal.SurfaceElevated).
		Border(1, pal.Border).
		Radius(theme.Radius.MD).
		Children(func() {
			mygoui.Text(c, i18n.T(lang, i18n.KeyExportDoneTitle)).
				FontSize(theme.Typography.SizeBase).
				FontWeight(theme.Typography.WeightSemibold).
				TextColor(pal.Success)
			mygoui.Text(c, i18n.Tf(
				lang,
				i18n.KeyExportDoneMeta,
				formatByteSize(res.FileSize),
				timeline.FormatTimecode(res.Elapsed),
				res.Encoder,
			)).
				SingleLine().
				Font(theme.Typography.MonoFamily).
				FontFeatures(theme.Typography.TabularNums).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.TextMuted)
			mygoui.Text(c, res.OutputPath).
				Font(theme.Typography.MonoFamily).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.Text)
		})

	if actionErr != "" {
		mygoui.Text(c, i18n.Tf(lang, i18n.KeyExportErrAction, actionErr)).
			FontSize(theme.Typography.SizeXS).
			TextColor(pal.Danger)
	}

	mygoui.Row(c).FillWidth().AlignItems(mygoui.Center).Gap(theme.Spacing.SM).Children(func() {
		mygoui.Box(c).Grow(1)
		if components.Button(c, pal, i18n.T(lang, i18n.KeyExportClose), components.ButtonOptions{
			Variant: components.ButtonGhost,
			Size:    components.ButtonSizeSM,
		}).Clicked() {
			s.CloseModal()
		}
		if components.Button(c, pal, i18n.T(lang, i18n.KeyExportPlay), components.ButtonOptions{
			Variant: components.ButtonDefault,
			Size:    components.ButtonSizeSM,
		}).Clicked() {
			_ = s.PlayOutput()
		}
		if components.Button(c, pal, i18n.T(lang, i18n.KeyExportReveal), components.ButtonOptions{
			Variant: components.ButtonPrimary,
			Size:    components.ButtonSizeSM,
		}).Clicked() {
			_ = s.RevealOutput()
		}
	})
}

func renderExportCanceledState(
	c *mygoui.Context,
	s *ExportState,
	pal theme.Palette,
	lang i18n.Language,
	services mygoui.Services,
) {
	mygoui.Column(c).
		FillWidth().
		Padding(theme.Spacing.MD).
		Gap(theme.Spacing.XS).
		Background(pal.SurfaceElevated).
		Border(1, pal.Border).
		Radius(theme.Radius.MD).
		Children(func() {
			mygoui.Text(c, i18n.T(lang, i18n.KeyExportCanceledTitle)).
				FontSize(theme.Typography.SizeBase).
				FontWeight(theme.Typography.WeightMedium).
				TextColor(pal.Text)
			mygoui.Text(c, i18n.T(lang, i18n.KeyExportCanceledBody)).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.TextMuted)
		})

	mygoui.Row(c).FillWidth().AlignItems(mygoui.Center).Gap(theme.Spacing.SM).Children(func() {
		mygoui.Box(c).Grow(1)
		if components.Button(c, pal, i18n.T(lang, i18n.KeyExportClose), components.ButtonOptions{
			Variant: components.ButtonGhost,
			Size:    components.ButtonSizeSM,
		}).Clicked() {
			s.CloseModal()
		}
		if components.Button(c, pal, i18n.T(lang, i18n.KeyExportStart), components.ButtonOptions{
			Variant: components.ButtonPrimary,
			Size:    components.ButtonSizeSM,
		}).Clicked() {
			s.Start(services)
		}
	})
}

func exportErrorMessage(lang i18n.Language, errKind exportErrorKind, errDetail string, missingClips int) string {
	switch errKind {
	case exportErrNoFFmpeg:
		return i18n.T(lang, i18n.KeyExportErrNoFFmpeg)
	case exportErrNoClips:
		return i18n.T(lang, i18n.KeyExportErrNoClips)
	case exportErrMissingClips:
		return i18n.Tf(lang, i18n.KeyExportErrMissingClips, missingClips)
	default:
		return i18n.Tf(lang, i18n.KeyExportErrGeneric, errDetail)
	}
}

func renderExportFailedState(
	c *mygoui.Context,
	s *ExportState,
	pal theme.Palette,
	lang i18n.Language,
	errKind exportErrorKind,
	errDetail string,
	missingClips int,
	rawLog string,
	logExpanded bool,
	services mygoui.Services,
) {
	msg := exportErrorMessage(lang, errKind, errDetail, missingClips)

	mygoui.Column(c).
		FillWidth().
		Padding(theme.Spacing.MD).
		Gap(theme.Spacing.XS).
		Background(pal.SurfaceElevated).
		Border(1, pal.Border).
		Radius(theme.Radius.MD).
		Children(func() {
			mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
				mygoui.Text(c, i18n.T(lang, i18n.KeyExportFailedTitle)).
					FontSize(theme.Typography.SizeBase).
					FontWeight(theme.Typography.WeightSemibold).
					TextColor(pal.Danger).
					Grow(1)
				if rawLog != "" {
					toggleKey := i18n.KeyMediaShowLog
					if logExpanded {
						toggleKey = i18n.KeyMediaHideLog
					}
					if components.Button(c, pal, i18n.T(lang, toggleKey), components.ButtonOptions{
						Variant: components.ButtonGhost,
						Size:    components.ButtonSize2XS,
					}).Clicked() {
						s.ToggleLogExpanded()
					}
				}
			})
			mygoui.Text(c, msg).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.Danger)

			if logExpanded && rawLog != "" {
				mygoui.Column(c).
					FillWidth().
					MaxHeight(theme.Spacing.ConfirmListMaxHeight).
					Padding(theme.Spacing.SM).
					Background(pal.Background).
					Border(1, pal.Border).
					Radius(theme.Radius.SM).
					Children(func() {
						mygoui.Scroll(c).FillWidth().Children(func() {
							mygoui.Text(c, rawLog).
								Font(theme.Typography.MonoFamily).
								FontSize(theme.Typography.SizeXS).
								TextColor(pal.TextMuted)
						})
					})
			}
		})

	mygoui.Row(c).FillWidth().AlignItems(mygoui.Center).Gap(theme.Spacing.SM).Children(func() {
		mygoui.Box(c).Grow(1)
		if components.Button(c, pal, i18n.T(lang, i18n.KeyExportClose), components.ButtonOptions{
			Variant: components.ButtonGhost,
			Size:    components.ButtonSizeSM,
		}).Clicked() {
			s.CloseModal()
		}
		if components.Button(c, pal, i18n.T(lang, i18n.KeyExportRetry), components.ButtonOptions{
			Variant: components.ButtonPrimary,
			Size:    components.ButtonSizeSM,
		}).Clicked() {
			s.Start(services)
		}
	})
}

func renderExportCancelConfirmModal(
	c *mygoui.Context,
	s *ExportState,
	pal theme.Palette,
	lang i18n.Language,
) {
	if s == nil {
		return
	}
	open := s.CancelConfirmOpen()
	modalOpen := open
	components.Modal(c, pal, &modalOpen, components.ModalOptions{
		Title:      i18n.T(lang, i18n.KeyExportConfirmCancelTitle),
		CloseLabel: i18n.T(lang, i18n.KeyExportClose),
		MaxWidth:   theme.Spacing.CardMaxWidth,
	}, func() {
		mygoui.Text(c, i18n.T(lang, i18n.KeyExportConfirmCancelBody)).
			FontSize(theme.Typography.SizeBase).
			TextColor(pal.TextMuted)

		mygoui.Row(c).FillWidth().AlignItems(mygoui.Center).Gap(theme.Spacing.SM).Children(func() {
			mygoui.Box(c).Grow(1)
			if components.Button(c, pal, i18n.T(lang, i18n.KeyExportConfirmCloseContinue), components.ButtonOptions{
				Key:     "export-cancel-confirm-keep",
				Variant: components.ButtonDefault,
				Size:    components.ButtonSizeSM,
			}).Clicked() {
				s.DismissCancelConfirm()
			}
			if components.Button(c, pal, i18n.T(lang, i18n.KeyExportConfirmCancelAction), components.ButtonOptions{
				Key:     "export-cancel-confirm-stop",
				Variant: components.ButtonPrimary,
				Size:    components.ButtonSizeSM,
			}).Clicked() {
				s.ConfirmCancel()
			}
		})
	})

	if !modalOpen && open {
		s.DismissCancelConfirm()
	}
}
