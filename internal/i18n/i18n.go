package i18n

import (
	"fmt"
	"maps"
	"strings"
)

// Language selects the UI localization preference.
type Language string

const (
	LangAuto Language = "auto"
	LangZhCN Language = "zh-CN"
	LangEnUS Language = "en-US"
)

// Key is a strongly-typed localization key.
type Key string

const (
	// Application & Title Bar
	KeyAppName              Key = "app.name"
	KeyUntitledProject      Key = "titlebar.untitled_project"
	KeyActionOpen           Key = "titlebar.open"
	KeyActionRecent         Key = "titlebar.recent"
	KeyActionSave           Key = "titlebar.save"
	KeyBadgePortable        Key = "titlebar.portable_badge"
	KeyToggleThemeDark      Key = "titlebar.switch_to_dark"
	KeyToggleThemeLight     Key = "titlebar.switch_to_light"
	KeyOpenSettings         Key = "titlebar.settings"
	KeyWindowMinimize       Key = "titlebar.window_minimize"
	KeyWindowMaximize       Key = "titlebar.window_maximize"
	KeyWindowRestore        Key = "titlebar.window_restore"
	KeyWindowClose          Key = "titlebar.window_close"
	KeyWorkspacePlaceholder Key = "workspace.placeholder"

	// FFmpeg Setup Overlay
	KeyFFmpegTitle          Key = "ffmpeg.title"
	KeyFFmpegMissingBoth    Key = "ffmpeg.missing_both"
	KeyFFmpegMissingFFmpeg  Key = "ffmpeg.missing_ffmpeg"
	KeyFFmpegMissingFFprobe Key = "ffmpeg.missing_ffprobe"
	KeyFFmpegReady          Key = "ffmpeg.ready"
	KeyFFmpegDownloadBtn    Key = "ffmpeg.download_btn"
	KeyFFmpegCancelBtn      Key = "ffmpeg.cancel_btn"
	KeyFFmpegOfflineTitle   Key = "ffmpeg.offline_title"
	KeyFFmpegCopyWinget     Key = "ffmpeg.copy_winget"
	KeyFFmpegOpenBinDir     Key = "ffmpeg.open_bin_dir"
	KeyFFmpegRedetect       Key = "ffmpeg.redetect"
	KeyFFmpegStillMissing   Key = "ffmpeg.still_missing"
	KeyFFmpegVerifyFailed   Key = "ffmpeg.verify_failed"
	KeyFFmpegCopiedPrefix   Key = "ffmpeg.copied_prefix"
	KeyFFmpegOpenDirFailed  Key = "ffmpeg.open_dir_failed"
	KeyFFmpegExtracting     Key = "ffmpeg.extracting"
	KeyFFmpegDownloadingPct Key = "ffmpeg.downloading_pct"
	KeyFFmpegDownloadingMB  Key = "ffmpeg.downloading_mb"
	KeyFFmpegErrCanceled    Key = "ffmpeg.err_canceled"
	KeyFFmpegErrTimeout     Key = "ffmpeg.err_timeout"
	KeyFFmpegErrHTTP        Key = "ffmpeg.err_http"
	KeyFFmpegErrCorruptZip  Key = "ffmpeg.err_corrupt_zip"
	KeyFFmpegErrMissingBins Key = "ffmpeg.err_missing_bins"
	KeyFFmpegErrGeneric     Key = "ffmpeg.err_generic"

	// Settings Panel
	KeySettingsTitle            Key = "settings.title"
	KeySettingsClose            Key = "settings.close"
	KeySettingsAppearance       Key = "settings.appearance"
	KeySettingsTheme            Key = "settings.theme"
	KeyThemeSystem              Key = "settings.theme.system"
	KeyThemeDark                Key = "settings.theme.dark"
	KeyThemeLight               Key = "settings.theme.light"
	KeySettingsLanguage         Key = "settings.language"
	KeyLangAuto                 Key = "settings.language.auto"
	KeyLangZhCN                 Key = "settings.language.zh_cn"
	KeyLangEnUS                 Key = "settings.language.en_us"
	KeySettingsStorageEngine    Key = "settings.storage_engine"
	KeySettingsRunMode          Key = "settings.run_mode"
	KeyRunModePortable          Key = "settings.run_mode.portable"
	KeyRunModeStandard          Key = "settings.run_mode.standard"
	KeySettingsDataDir          Key = "settings.data_dir"
	KeySettingsOpenDataDir      Key = "settings.open_data_dir"
	KeySettingsLogsDir          Key = "settings.logs_dir"
	KeySettingsOpenLogsDir      Key = "settings.open_logs_dir"
	KeySettingsCacheSize        Key = "settings.cache_size"
	KeySettingsClearCache       Key = "settings.clear_cache"
	KeySettingsCacheCleared     Key = "settings.cache_cleared"
	KeySettingsClearCacheFailed Key = "settings.clear_cache_failed"
	KeySettingsClearCacheOnExit Key = "settings.clear_cache_on_exit"
	KeySettingsFFmpegStatus     Key = "settings.ffmpeg_status"
	KeySettingsFFmpegReady      Key = "settings.ffmpeg_ready"
	KeySettingsFFmpegMissing    Key = "settings.ffmpeg_missing"
	KeySettingsFFmpegPath       Key = "settings.ffmpeg_path"
	KeySettingsOpenFFmpegDir    Key = "settings.open_ffmpeg_dir"
	KeySettingsFFprobePath      Key = "settings.ffprobe_path"
	KeySettingsEncoder          Key = "settings.encoder"
	KeySettingsEncoderNone      Key = "settings.encoder_none"
	KeySettingsRedetectFFmpeg   Key = "settings.redetect_ffmpeg"
	KeySettingsBehavior         Key = "settings.behavior"
	KeySettingsExportDir        Key = "settings.export_dir"
	KeyExportDirSource          Key = "settings.export_dir.source"
	KeyExportDirLast            Key = "settings.export_dir.last"
	KeySettingsAfterExport      Key = "settings.after_export"
	KeyAfterExportNone          Key = "settings.after_export.none"
	KeyAfterExportReveal        Key = "settings.after_export.reveal"
	KeyAfterExportPlay          Key = "settings.after_export.play"

	// Media Pool & Workspace (Slice 01)
	KeyMediaBinTitle                 Key = "media_bin.title"
	KeyMediaBinAdd                   Key = "media_bin.add"
	KeyMediaBinRemove                Key = "media_bin.remove"
	KeyMediaBinRemoveCount           Key = "media_bin.remove_count"
	KeyMediaBinClearUnused           Key = "media_bin.clear_unused"
	KeyMediaBinEmptyTitle            Key = "media_bin.empty_title"
	KeyMediaBinEmptyHint             Key = "media_bin.empty_hint"
	KeyMediaBinDropHint              Key = "media_bin.drop_hint"
	KeyMediaBinPickerTitle           Key = "media_bin.picker_title"
	KeyMediaBinPickerFilter          Key = "media_bin.picker_filter"
	KeyMediaImportSummary            Key = "media_bin.import_summary"
	KeyMediaImportSkippedDup         Key = "media_bin.import_skipped_dup"
	KeyMediaImportIgnored            Key = "media_bin.import_ignored"
	KeyMediaProbing                  Key = "media_bin.probing"
	KeyMediaHealthNative             Key = "media_bin.health_native"
	KeyMediaHealthRemux              Key = "media_bin.health_remux"
	KeyMediaHealthTranscode          Key = "media_bin.health_transcode"
	KeyMediaHealthError              Key = "media_bin.health_error"
	KeyMediaSpecMismatch             Key = "media_bin.spec_mismatch"
	KeyMediaMismatchBanner           Key = "media_bin.mismatch_banner"
	KeyMediaPreprocessBanner         Key = "media_bin.preprocess_banner"
	KeyMediaRefCount                 Key = "media_bin.ref_count"
	KeyMediaErrFileNotFound          Key = "media_bin.err_file_not_found"
	KeyMediaErrNotVideo              Key = "media_bin.err_not_video"
	KeyMediaErrCorrupt               Key = "media_bin.err_corrupt"
	KeyMediaErrTimeout               Key = "media_bin.err_timeout"
	KeyMediaErrExec                  Key = "media_bin.err_exec"
	KeyMediaShowLog                  Key = "media_bin.show_log"
	KeyMediaHideLog                  Key = "media_bin.hide_log"
	KeyMediaConfirmRemoveTitle       Key = "media_bin.confirm_remove_title"
	KeyMediaConfirmRemoveBody        Key = "media_bin.confirm_remove_body"
	KeyMediaConfirmRemoveMultiTitle  Key = "media_bin.confirm_remove_multi_title"
	KeyMediaConfirmRemoveMultiBody   Key = "media_bin.confirm_remove_multi_body"
	KeyMediaConfirmRemoveMultiRef    Key = "media_bin.confirm_remove_multi_ref"
	KeyMediaConfirmClearUnusedTitle  Key = "media_bin.confirm_clear_unused_title"
	KeyMediaConfirmClearUnusedBody   Key = "media_bin.confirm_clear_unused_body"
	KeyMediaConfirmClearUnusedAction Key = "media_bin.confirm_clear_unused_action"
	KeyMediaConfirmRemoveAction      Key = "media_bin.confirm_remove_action"
	KeyMediaConfirmCancel            Key = "media_bin.confirm_cancel"
	KeyMediaBinLoadingDefault        Key = "media_bin.loading_default"
	KeyMediaBinLoadingImport         Key = "media_bin.loading_import"
	KeyPreviewEmptyTitle             Key = "preview.empty_title"
	KeyPreviewAssetSelected          Key = "preview.asset_selected"

	// Media Preprocessing (Slice 02)
	KeyMediaPreprocessActionRemux    Key = "media_bin.preprocess_action_remux"
	KeyMediaPreprocessActionCFR      Key = "media_bin.preprocess_action_cfr"
	KeyMediaPreprocessActionUnify    Key = "media_bin.preprocess_action_unify"
	KeyMediaPreprocessActionAll      Key = "media_bin.preprocess_action_all"
	KeyMediaPreprocessActionUnifyAll Key = "media_bin.preprocess_action_unify_all"
	KeyMediaPreprocessCancel         Key = "media_bin.preprocess_cancel"
	KeyMediaPreprocessCancelAll      Key = "media_bin.preprocess_cancel_all"
	KeyMediaPreprocessRetry          Key = "media_bin.preprocess_retry"
	KeyMediaPreprocessQueued         Key = "media_bin.preprocess_queued"
	KeyMediaPreprocessRemuxing       Key = "media_bin.preprocess_remuxing"
	KeyMediaPreprocessTranscoding    Key = "media_bin.preprocess_transcoding"
	KeyMediaPreprocessBannerActive   Key = "media_bin.preprocess_banner_active"
	KeyMediaPreprocessBannerCount    Key = "media_bin.preprocess_banner_count"
	KeyMediaPreprocessDoneRemux      Key = "media_bin.preprocess_done_remux"
	KeyMediaPreprocessDoneCFR        Key = "media_bin.preprocess_done_cfr"
	KeyMediaPreprocessFailed         Key = "media_bin.preprocess_failed"
	KeyMediaPreprocessCanceledNotice Key = "media_bin.preprocess_canceled_notice"
	KeySettingsUnusedCacheCleared    Key = "settings.unused_cache_cleared"

	// Single Magnetic Timeline (Slice 03)
	KeyMediaBinAddToTimeline  Key = "media_bin.add_to_timeline"
	KeyTimelineEmptyTitle     Key = "timeline.empty_title"
	KeyTimelineEmptyHint      Key = "timeline.empty_hint"
	KeyTimelineDropInsertHint Key = "timeline.drop_insert_hint"
	KeyTimelineClipCount      Key = "timeline.clip_count"
	KeyTimelineClipCountOne   Key = "timeline.clip_count_one"
	KeyTimelineZoomIn         Key = "timeline.zoom_in"
	KeyTimelineZoomOut        Key = "timeline.zoom_out"
	KeyTimelineFitWindow      Key = "timeline.fit_window"

	// Center Preview & Playback (Slice 04)
	KeyPreviewBackToTrack      Key = "preview.back_to_track"
	KeyPreviewPlay             Key = "preview.play"
	KeyPreviewPause            Key = "preview.pause"
	KeyPreviewMute             Key = "preview.mute"
	KeyPreviewUnmute           Key = "preview.unmute"
	KeyPreviewVolume           Key = "preview.volume"
	KeyPreviewLoading          Key = "preview.loading"
	KeyPreviewPlaybackError    Key = "preview.playback_error"
	KeyPreviewAssetScrub       Key = "preview.asset_scrub"
	KeyPreviewSpeed            Key = "preview.speed"
	KeyPreviewSnapshot         Key = "preview.snapshot"
	KeySnapshotSaveDialogTitle Key = "snapshot.save_dialog_title"
	KeySnapshotFilterPNG       Key = "snapshot.filter_png"
	KeySnapshotFilterJPEG      Key = "snapshot.filter_jpeg"
	KeySnapshotSavedNotice     Key = "snapshot.saved_notice"
	KeySnapshotReveal          Key = "snapshot.reveal"
	KeySnapshotOpen            Key = "snapshot.open"
	KeySnapshotErrNoFFmpeg     Key = "snapshot.err_no_ffmpeg"
	KeySnapshotErrNoSource     Key = "snapshot.err_no_source"
	KeySnapshotErrFailed       Key = "snapshot.err_failed"

	// Timeline Editing & Undo/Redo (Slice 05)
	KeyTimelineSplit              Key = "timeline.split"
	KeyTimelineRippleLeft         Key = "timeline.ripple_left"
	KeyTimelineRippleRight        Key = "timeline.ripple_right"
	KeyTimelineDelete             Key = "timeline.delete"
	KeyTimelineUndo               Key = "timeline.undo"
	KeyTimelineRedo               Key = "timeline.redo"
	KeyTimelineTrimIn             Key = "timeline.trim_in"
	KeyTimelineTrimOut            Key = "timeline.trim_out"
	KeyTimelineDeleteSplit        Key = "timeline.delete_split"
	KeyTimelineContextDeleteSplit Key = "timeline.context.delete_split"
	KeyTimelineContextSplitHere   Key = "timeline.context.split_here"
	KeyTimelineContextDeleteClip  Key = "timeline.context.delete_clip"

	// Anti-Freeze Export Pipeline (Slice 06)
	KeyTimelineExport             Key = "timeline.export"
	KeyExportTitle                Key = "export.title"
	KeyExportClose                Key = "export.close"
	KeyExportCancel               Key = "export.cancel"
	KeyExportCancelRunning        Key = "export.cancel_running"
	KeyExportStart                Key = "export.start"
	KeyExportRetry                Key = "export.retry"
	KeyExportFormatLabel          Key = "export.format_label"
	KeyExportFormatStandard       Key = "export.format_standard"
	KeyExportFormatLossless       Key = "export.format_lossless"
	KeyExportSpecLabel            Key = "export.spec_label"
	KeyExportSpecValue            Key = "export.spec_value"
	KeyExportEncoderLabel         Key = "export.encoder_label"
	KeyExportEncoderCopy          Key = "export.encoder_copy"
	KeyExportPathLabel            Key = "export.path_label"
	KeyExportBrowse               Key = "export.browse"
	KeyExportSaveDialogTitle      Key = "export.save_dialog_title"
	KeyExportSaveDialogFilter     Key = "export.save_dialog_filter"
	KeyExportLosslessLabel        Key = "export.lossless_label"
	KeyExportLosslessHint         Key = "export.lossless_hint"
	KeyExportRunningLabel         Key = "export.running_label"
	KeyExportProgressLine         Key = "export.progress_line"
	KeyExportSpeedETA             Key = "export.speed_eta"
	KeyExportDoneTitle            Key = "export.done_title"
	KeyExportDoneMeta             Key = "export.done_meta"
	KeyExportReveal               Key = "export.reveal"
	KeyExportPlay                 Key = "export.play"
	KeyExportCanceledTitle        Key = "export.canceled_title"
	KeyExportCanceledBody         Key = "export.canceled_body"
	KeyExportFailedTitle          Key = "export.failed_title"
	KeyExportErrNoFFmpeg          Key = "export.err_no_ffmpeg"
	KeyExportErrNoClips           Key = "export.err_no_clips"
	KeyExportErrGeneric           Key = "export.err_generic"
	KeyExportErrAction            Key = "export.err_action"
	KeyExportConfirmCloseTitle    Key = "export.confirm_close_title"
	KeyExportConfirmCloseBody     Key = "export.confirm_close_body"
	KeyExportConfirmCloseContinue Key = "export.confirm_close_continue"
	KeyExportConfirmCloseExit     Key = "export.confirm_close_exit"
	KeyTargetFPSLabel             Key = "project.target_fps_label"
	KeyTargetFPSAuto              Key = "project.target_fps_auto"
	KeyTargetFPSBadgeAuto         Key = "project.target_fps_badge_auto"

	// Project Save, Auto-Recovery & Missing Media (Slice 07)
	KeyProjectOpenDialogTitle       Key = "project.open_dialog_title"
	KeyProjectSaveDialogTitle       Key = "project.save_dialog_title"
	KeyProjectDialogFilter          Key = "project.dialog_filter"
	KeyProjectRecoveredBanner       Key = "project.recovered_banner"
	KeyProjectRecoveredMissing      Key = "project.recovered_missing"
	KeyProjectResetWorkspace        Key = "project.reset_workspace"
	KeyProjectBannerDismiss         Key = "project.banner_dismiss"
	KeyProjectStatusSaved           Key = "project.status.saved"
	KeyProjectStatusUnsaved         Key = "project.status.unsaved"
	KeyProjectOpenedNotice          Key = "project.opened_notice"
	KeyProjectOpenedMissing         Key = "project.opened_missing"
	KeyProjectErrOpen               Key = "project.err_open"
	KeyProjectErrNotFound           Key = "project.err_not_found"
	KeyProjectErrSave               Key = "project.err_save"
	KeyProjectErrUnsupportedVersion Key = "project.err_unsupported_version"
	KeyProjectErrInvalidFormat      Key = "project.err_invalid_format"
	KeyRecentProjectsEmpty          Key = "recent.empty"
	KeyRecentProjectsClear          Key = "recent.clear"
	KeyRecentProjectsRemove         Key = "recent.remove"
	KeyMediaMissingBadge            Key = "media_bin.missing_badge"
	KeyMediaRelocate                Key = "media_bin.relocate"
	KeyMediaRelocateDialogTitle     Key = "media_bin.relocate_dialog_title"
	KeyMediaRelocateDuplicate       Key = "media_bin.relocate_duplicate"
	KeyMediaRelocateFailed          Key = "media_bin.relocate_failed"
	KeyTimelineRemoveClip           Key = "timeline.remove_clip"
	KeyExportErrMissingClips        Key = "export.err_missing_clips"

	// Close Confirmation & System Tray
	KeySettingsCloseToTray      Key = "settings.close_to_tray"
	KeyCloseConfirmTitle        Key = "close_confirm.title"
	KeyCloseConfirmBody         Key = "close_confirm.body"
	KeyCloseConfirmTrayCheckbox Key = "close_confirm.tray_checkbox"
	KeyCloseConfirmCancel       Key = "close_confirm.cancel"
	KeyCloseConfirmDiscard      Key = "close_confirm.discard"
	KeyCloseConfirmSaveExit     Key = "close_confirm.save_exit"
	KeyCloseConfirmHideTray     Key = "close_confirm.hide_tray"
	KeyTrayShow                 Key = "tray.show"
	KeyTraySettings             Key = "tray.settings"
	KeyTrayQuit                 Key = "tray.quit"

	// About, Self-Update & Update Banner
	KeySettingsAboutUpdates     Key = "settings.about_updates"
	KeySettingsVersion          Key = "settings.version"
	KeySettingsOpenGitHub       Key = "settings.open_github"
	KeySettingsAutoCheckUpdates Key = "settings.auto_check_updates"
	KeyUpdateCheck              Key = "update.check"
	KeyUpdateChecking           Key = "update.checking"
	KeyUpdateUpToDate           Key = "update.up_to_date"
	KeyUpdateAvailable          Key = "update.available"
	KeyUpdateDownloadInstall    Key = "update.download_install"
	KeyUpdateViewRelease        Key = "update.view_release"
	KeyUpdateDownloadManual     Key = "update.download_manual"
	KeyUpdateCancel             Key = "update.cancel"
	KeyUpdateRetry              Key = "update.retry"
	KeyUpdateDownloadingPct     Key = "update.downloading_pct"
	KeyUpdateDownloadingMB      Key = "update.downloading_mb"
	KeyUpdateVerifying          Key = "update.verifying"
	KeyUpdateApplying           Key = "update.applying"
	KeyUpdateErrNoRelease       Key = "update.err_no_release"
	KeyUpdateErrRateLimited     Key = "update.err_rate_limited"
	KeyUpdateErrPermission      Key = "update.err_permission"
	KeyUpdateErrVerify          Key = "update.err_verify"
	KeyUpdateErrExportRunning   Key = "update.err_export_running"
	KeyUpdateErrGeneric         Key = "update.err_generic"
	KeyUpdateBannerAvailable    Key = "update.banner_available"
	KeyUpdateBannerAction       Key = "update.banner_action"
	KeyUpdateBannerDismiss      Key = "update.banner_dismiss"

	// Action Tooltips & Shortcut Hints
	KeyTooltipActionOpen           Key = "tooltip.titlebar.open"
	KeyTooltipActionRecent         Key = "tooltip.titlebar.recent"
	KeyTooltipActionSave           Key = "tooltip.titlebar.save"
	KeyTooltipToggleThemeDark      Key = "tooltip.titlebar.theme_dark"
	KeyTooltipToggleThemeLight     Key = "tooltip.titlebar.theme_light"
	KeyTooltipOpenSettings         Key = "tooltip.titlebar.settings"
	KeyTooltipMediaAdd             Key = "tooltip.media_bin.add"
	KeyTooltipMediaRemove          Key = "tooltip.media_bin.remove"
	KeyTooltipMediaClearUnused     Key = "tooltip.media_bin.clear_unused"
	KeyTooltipMediaAddToTimeline   Key = "tooltip.media_bin.add_to_timeline"
	KeyTooltipMediaPreprocessRemux Key = "tooltip.media_bin.preprocess_remux"
	KeyTooltipMediaPreprocessCFR   Key = "tooltip.media_bin.preprocess_cfr"
	KeyTooltipMediaPreprocessUnify Key = "tooltip.media_bin.preprocess_unify"
	KeyTooltipMediaRelocate        Key = "tooltip.media_bin.relocate"
	KeyTooltipPreviewBackToTrack   Key = "tooltip.preview.back_to_track"
	KeyTooltipPreviewPlay          Key = "tooltip.preview.play"
	KeyTooltipPreviewPause         Key = "tooltip.preview.pause"
	KeyTooltipPreviewSpeed         Key = "tooltip.preview.speed"
	KeyTooltipPreviewSnapshot      Key = "tooltip.preview.snapshot"
	KeyTooltipPreviewMute          Key = "tooltip.preview.mute"
	KeyTooltipPreviewUnmute        Key = "tooltip.preview.unmute"
	KeyTooltipTimelineSplit        Key = "tooltip.timeline.split"
	KeyTooltipTimelineDeleteSplit  Key = "tooltip.timeline.delete_split"
	KeyTooltipTimelineRippleLeft   Key = "tooltip.timeline.ripple_left"
	KeyTooltipTimelineRippleRight  Key = "tooltip.timeline.ripple_right"
	KeyTooltipTimelineDelete       Key = "tooltip.timeline.delete"
	KeyTooltipTimelineUndo         Key = "tooltip.timeline.undo"
	KeyTooltipTimelineRedo         Key = "tooltip.timeline.redo"
	KeyTooltipTimelineZoomOut      Key = "tooltip.timeline.zoom_out"
	KeyTooltipTimelineZoomIn       Key = "tooltip.timeline.zoom_in"
	KeyTooltipTimelineFitWindow    Key = "tooltip.timeline.fit_window"
	KeyTooltipTargetFPS            Key = "tooltip.timeline.target_fps"
	KeyTooltipTimelineExport       Key = "tooltip.timeline.export"
	KeyShortcutCtrlWheel           Key = "shortcut.ctrl_wheel"

	// Right Collapsible Inspector & Status Drawer
	KeyInspectorTitle              Key = "inspector.title"
	KeyInspectorToggle             Key = "inspector.toggle"
	KeyTooltipToggleInspector      Key = "tooltip.inspector.toggle"
	KeyTooltipCollapseInspector    Key = "tooltip.inspector.collapse"
	KeyInspectorSectionPreview     Key = "inspector.section.preview"
	KeyInspectorModeTrack          Key = "inspector.mode.track"
	KeyInspectorModeAsset          Key = "inspector.mode.asset"
	KeyInspectorPreviewIdle        Key = "inspector.preview.idle"
	KeyInspectorSourceTime         Key = "inspector.preview.source_time"
	KeyInspectorAssetPos           Key = "inspector.preview.asset_pos"
	KeyInspectorDecodeSource       Key = "inspector.preview.decode_source"
	KeyInspectorDecodeOriginal     Key = "inspector.preview.decode_original"
	KeyInspectorDecodeCache        Key = "inspector.preview.decode_cache"
	KeyInspectorSectionClip        Key = "inspector.section.clip"
	KeyInspectorMultiSelected      Key = "inspector.clip.multi_selected"
	KeyInspectorClipRange          Key = "inspector.clip.range"
	KeyInspectorClipDuration       Key = "inspector.clip.duration"
	KeyInspectorTrackRange         Key = "inspector.clip.track_range"
	KeyInspectorSectionMedia       Key = "inspector.section.media"
	KeyInspectorResolution         Key = "inspector.media.resolution"
	KeyInspectorFrameRate          Key = "inspector.media.frame_rate"
	KeyInspectorVideoCodec         Key = "inspector.media.video_codec"
	KeyInspectorBitrate            Key = "inspector.media.bitrate"
	KeyInspectorAudio              Key = "inspector.media.audio"
	KeyInspectorNoAudio            Key = "inspector.media.no_audio"
	KeyInspectorContainer          Key = "inspector.media.container"
	KeyInspectorTimelineRefs       Key = "inspector.media.timeline_refs"
	KeyInspectorReasonVFR          Key = "inspector.reason.vfr"
	KeyInspectorReasonContainer    Key = "inspector.reason.container"
	KeyInspectorReasonVideoCodec   Key = "inspector.reason.video_codec"
	KeyInspectorReasonAudioCodec   Key = "inspector.reason.audio_codec"
	KeyInspectorReasonTimestamp    Key = "inspector.reason.timestamp"
	KeyInspectorReasonSpecMismatch Key = "inspector.reason.spec_mismatch"
	KeyInspectorSectionExport      Key = "inspector.section.export"
	KeyInspectorExportEmpty        Key = "inspector.export.empty"
	KeyInspectorExportTarget       Key = "inspector.export.target"
	KeyInspectorExportClips        Key = "inspector.export.clips"
	KeyInspectorExportMode         Key = "inspector.export.mode"
	KeyInspectorExportEncoder      Key = "inspector.export.encoder"
	KeyInspectorExportLossless     Key = "inspector.export.lossless"
	KeyInspectorExportReencode     Key = "inspector.export.reencode"
	KeyInspectorExportMissing      Key = "inspector.export.missing"
	KeyInspectorExportReasonVFR    Key = "inspector.export.reason_vfr"
	KeyInspectorExportReasonCodec  Key = "inspector.export.reason_codec"
	KeyInspectorExportReasonSpec   Key = "inspector.export.reason_spec"
	KeyInspectorExportReasonAudio  Key = "inspector.export.reason_audio"
	KeyInspectorExportBrowse       Key = "inspector.export.browse"
	KeyInspectorExportLosslessSw   Key = "inspector.export.lossless_switch"
	KeyInspectorExportAction       Key = "inspector.export.action"
	KeyInspectorExportCancel       Key = "inspector.export.cancel"
	KeyInspectorExportReveal       Key = "inspector.export.reveal"
	KeyInspectorExportPlay         Key = "inspector.export.play"
	KeyInspectorExportSnapshot     Key = "inspector.export.snapshot_note"
	KeyInspectorPreprocessActive   Key = "inspector.export.preprocess_active"
	KeyInspectorSectionShortcuts   Key = "inspector.section.shortcuts"
	KeyInspectorShortcutPlay       Key = "inspector.shortcut.play"
	KeyInspectorShortcutSplit      Key = "inspector.shortcut.split"
	KeyInspectorShortcutRipple     Key = "inspector.shortcut.ripple"
	KeyInspectorShortcutStep       Key = "inspector.shortcut.step"
	KeyInspectorShortcutSnapshot   Key = "inspector.shortcut.snapshot"
	KeyInspectorShortcutInspector  Key = "inspector.shortcut.inspector"
)

var catalogs = map[Language]map[Key]string{
	LangZhCN: {
		KeyAppName:              "TinyCut",
		KeyUntitledProject:      "未命名",
		KeyActionOpen:           "打开",
		KeyActionRecent:         "最近",
		KeyActionSave:           "保存",
		KeyBadgePortable:        "便携",
		KeyToggleThemeDark:      "深色",
		KeyToggleThemeLight:     "浅色",
		KeyOpenSettings:         "设置",
		KeyWindowMinimize:       "最小化",
		KeyWindowMaximize:       "最大化",
		KeyWindowRestore:        "还原",
		KeyWindowClose:          "关闭",
		KeyWorkspacePlaceholder: "拖拽视频到此处或点击打开开始剪辑",

		KeyFFmpegTitle:          "需要 FFmpeg 媒体引擎",
		KeyFFmpegMissingBoth:    "未检测到 ffmpeg.exe 与 ffprobe.exe，可一键下载官方精简版至应用目录。",
		KeyFFmpegMissingFFmpeg:  "未检测到 ffmpeg.exe，可一键下载官方精简版至应用目录。",
		KeyFFmpegMissingFFprobe: "未检测到 ffprobe.exe，可一键下载官方精简版至应用目录。",
		KeyFFmpegReady:          "媒体引擎已就绪。",
		KeyFFmpegDownloadBtn:    "一键下载 FFmpeg",
		KeyFFmpegCancelBtn:      "取消",
		KeyFFmpegOfflineTitle:   "离线或手动安装",
		KeyFFmpegCopyWinget:     "复制 winget 命令",
		KeyFFmpegOpenBinDir:     "打开 bin 目录",
		KeyFFmpegRedetect:       "重新检测",
		KeyFFmpegStillMissing:   "仍未检测到完整的 ffmpeg.exe 与 ffprobe.exe",
		KeyFFmpegVerifyFailed:   "下载完成但未能验证 ffmpeg.exe 与 ffprobe.exe，请检查 bin 目录",
		KeyFFmpegCopiedPrefix:   "已复制: %s",
		KeyFFmpegOpenDirFailed:  "无法打开目录：%s",
		KeyFFmpegExtracting:     "正在解压 ffmpeg.exe 与 ffprobe.exe...",
		KeyFFmpegDownloadingPct: "下载中 %5.1f%% · %.2f MB/s",
		KeyFFmpegDownloadingMB:  "下载中 %.1f MB · %.2f MB/s",
		KeyFFmpegErrCanceled:    "已取消下载",
		KeyFFmpegErrTimeout:     "下载超时，请检查网络后重试，或使用下方离线方式安装",
		KeyFFmpegErrHTTP:        "下载服务器返回异常（%s），请稍后重试或使用下方离线方式",
		KeyFFmpegErrCorruptZip:  "下载的压缩包已损坏，请重试或手动放入 bin 目录",
		KeyFFmpegErrMissingBins: "下载包中缺少 ffmpeg.exe 或 ffprobe.exe，请手动放入 bin 目录",
		KeyFFmpegErrGeneric:     "下载失败，请检查网络连接或使用下方离线方式：%s",

		KeySettingsTitle:            "设置",
		KeySettingsClose:            "关闭",
		KeySettingsAppearance:       "外观",
		KeySettingsTheme:            "主题",
		KeyThemeSystem:              "跟随系统",
		KeyThemeDark:                "深色",
		KeyThemeLight:               "浅色",
		KeySettingsLanguage:         "语言",
		KeyLangAuto:                 "跟随系统",
		KeyLangZhCN:                 "简体中文",
		KeyLangEnUS:                 "English",
		KeySettingsStorageEngine:    "存储与引擎",
		KeySettingsRunMode:          "运行模式",
		KeyRunModePortable:          "便携模式",
		KeyRunModeStandard:          "标准模式",
		KeySettingsDataDir:          "数据目录",
		KeySettingsOpenDataDir:      "打开目录",
		KeySettingsLogsDir:          "日志目录",
		KeySettingsOpenLogsDir:      "打开目录",
		KeySettingsCacheSize:        "缓存占用",
		KeySettingsClearCache:       "清理缓存",
		KeySettingsCacheCleared:     "缓存已清理",
		KeySettingsClearCacheFailed: "清理缓存失败：%s",
		KeySettingsClearCacheOnExit: "退出时自动清理缓存",
		KeySettingsFFmpegStatus:     "FFmpeg 状态",
		KeySettingsFFmpegReady:      "已就绪",
		KeySettingsFFmpegMissing:    "未检测到",
		KeySettingsFFmpegPath:       "ffmpeg 路径",
		KeySettingsOpenFFmpegDir:    "打开目录",
		KeySettingsFFprobePath:      "ffprobe 路径",
		KeySettingsEncoder:          "硬件编码器",
		KeySettingsEncoderNone:      "未检测 / 软件回退",
		KeySettingsRedetectFFmpeg:   "重新检测",
		KeySettingsBehavior:         "行为",
		KeySettingsExportDir:        "默认导出目录",
		KeyExportDirSource:          "跟随首个素材目录",
		KeyExportDirLast:            "记住上次导出目录",
		KeySettingsAfterExport:      "导出完成后",
		KeyAfterExportNone:          "无操作",
		KeyAfterExportReveal:        "打开所在位置",
		KeyAfterExportPlay:          "立即播放",

		KeyMediaBinTitle:                 "素材池",
		KeyMediaBinAdd:                   "添加",
		KeyMediaBinRemove:                "移除",
		KeyMediaBinRemoveCount:           "移除 (%d)",
		KeyMediaBinClearUnused:           "清空未使用",
		KeyMediaBinEmptyTitle:            "拖入视频或文件夹",
		KeyMediaBinEmptyHint:             "支持 MP4 / MOV / MKV / FLV / TS 等常见格式",
		KeyMediaBinDropHint:              "松开以导入到素材池",
		KeyMediaBinPickerTitle:           "选择视频文件",
		KeyMediaBinPickerFilter:          "视频文件",
		KeyMediaImportSummary:            "已导入 %d 个视频",
		KeyMediaImportSkippedDup:         "跳过 %d 个重复文件",
		KeyMediaImportIgnored:            "已过滤 %d 个非视频文件",
		KeyMediaProbing:                  "正在体检分析...",
		KeyMediaHealthNative:             "原生可用",
		KeyMediaHealthRemux:              "可转封装",
		KeyMediaHealthTranscode:          "建议转 CFR",
		KeyMediaHealthError:              "读取失败",
		KeyMediaSpecMismatch:             "规格不一致",
		KeyMediaMismatchBanner:           "素材池存在不同分辨率、帧率或编码规格的视频",
		KeyMediaPreprocessBanner:         "检测到需兼容处理的素材，建议后续转为统一 CFR 格式",
		KeyMediaRefCount:                 "×%d",
		KeyMediaErrFileNotFound:          "文件不存在或已被移动",
		KeyMediaErrNotVideo:              "未检测到有效的视频流",
		KeyMediaErrCorrupt:               "视频文件已损坏或格式不受支持",
		KeyMediaErrTimeout:               "媒体探测超时，请检查文件是否可读",
		KeyMediaErrExec:                  "无法执行 ffprobe，请检查媒体引擎配置",
		KeyMediaShowLog:                  "查看日志",
		KeyMediaHideLog:                  "收起日志",
		KeyMediaConfirmRemoveTitle:       "确认移除已引用素材",
		KeyMediaConfirmRemoveBody:        "选中的素材中有 %d 个正在轨道中使用（共 %d 处引用），确定要从素材池移除吗？",
		KeyMediaConfirmRemoveMultiTitle:  "确认移除所选素材",
		KeyMediaConfirmRemoveMultiBody:   "即将从素材池移除以下 %d 个素材，确定继续吗？",
		KeyMediaConfirmRemoveMultiRef:    "即将移除以下 %d 个素材，其中 %d 个正在轨道中使用（共 %d 处引用），确定继续吗？",
		KeyMediaConfirmClearUnusedTitle:  "确认清空未使用素材",
		KeyMediaConfirmClearUnusedBody:   "即将清空以下 %d 个未在轨道中使用的素材，确定继续吗？",
		KeyMediaConfirmClearUnusedAction: "确认清空",
		KeyMediaConfirmRemoveAction:      "确认移除",
		KeyMediaConfirmCancel:            "取消",
		KeyMediaBinLoadingDefault:        "处理中...",
		KeyMediaBinLoadingImport:         "正在导入素材...",
		KeyPreviewEmptyTitle:             "选择左侧素材或向轨道添加片段",
		KeyPreviewAssetSelected:          "已选中素材: %s",

		KeyMediaPreprocessActionRemux:    "转封装",
		KeyMediaPreprocessActionCFR:      "转 CFR",
		KeyMediaPreprocessActionUnify:    "统一",
		KeyMediaPreprocessActionAll:      "一键转换",
		KeyMediaPreprocessActionUnifyAll: "统一格式",
		KeyMediaPreprocessCancel:         "取消",
		KeyMediaPreprocessCancelAll:      "全部取消",
		KeyMediaPreprocessRetry:          "重试",
		KeyMediaPreprocessQueued:         "等待转换...",
		KeyMediaPreprocessRemuxing:       "正在转封装",
		KeyMediaPreprocessTranscoding:    "正在转 CFR",
		KeyMediaPreprocessBannerActive:   "正在转换 %d/%d",
		KeyMediaPreprocessBannerCount:    "%d 个素材建议预处理",
		KeyMediaPreprocessDoneRemux:      "已转封装",
		KeyMediaPreprocessDoneCFR:        "已转 CFR",
		KeyMediaPreprocessFailed:         "转换失败",
		KeyMediaPreprocessCanceledNotice: "已取消预处理",
		KeySettingsUnusedCacheCleared:    "已清理 %d 个无用缓存文件",

		KeyMediaBinAddToTimeline:  "+",
		KeyTimelineEmptyTitle:     "拖入或双击左侧素材开始拼接",
		KeyTimelineEmptyHint:      "支持点击卡片 + 追加，或拖拽到轨道任意位置插入",
		KeyTimelineDropInsertHint: "松开以插入到轨道",
		KeyTimelineClipCount:      "%d 片段",
		KeyTimelineClipCountOne:   "1 片段",
		KeyTimelineZoomIn:         "+",
		KeyTimelineZoomOut:        "−",
		KeyTimelineFitWindow:      "适应",

		KeyPreviewBackToTrack:      "返回轨道",
		KeyPreviewPlay:             "播放",
		KeyPreviewPause:            "暂停",
		KeyPreviewMute:             "静音",
		KeyPreviewUnmute:           "取消静音",
		KeyPreviewVolume:           "音量",
		KeyPreviewLoading:          "正在加载画面...",
		KeyPreviewPlaybackError:    "无法播放预览画面：%s",
		KeyPreviewAssetScrub:       "素材预览进度",
		KeyPreviewSpeed:            "播放倍速",
		KeyPreviewSnapshot:         "截帧",
		KeySnapshotSaveDialogTitle: "保存截帧图片",
		KeySnapshotFilterPNG:       "PNG 无损图片",
		KeySnapshotFilterJPEG:      "JPEG 图片",
		KeySnapshotSavedNotice:     "已保存截帧：%s",
		KeySnapshotReveal:          "打开所在位置",
		KeySnapshotOpen:            "查看图片",
		KeySnapshotErrNoFFmpeg:     "未检测到可用的 FFmpeg，无法截帧",
		KeySnapshotErrNoSource:     "当前没有可截帧的视频画面",
		KeySnapshotErrFailed:       "截帧保存失败：%s",

		KeyTimelineSplit:              "切分",
		KeyTimelineRippleLeft:         "裁左",
		KeyTimelineRippleRight:        "裁右",
		KeyTimelineDelete:             "删除",
		KeyTimelineUndo:               "撤销",
		KeyTimelineRedo:               "重做",
		KeyTimelineTrimIn:             "入点",
		KeyTimelineTrimOut:            "出点",
		KeyTimelineDeleteSplit:        "去分割",
		KeyTimelineContextDeleteSplit: "删除分割点",
		KeyTimelineContextSplitHere:   "在此处切分",
		KeyTimelineContextDeleteClip:  "删除片段",

		KeyTimelineExport:             "导出",
		KeyExportTitle:                "导出视频",
		KeyExportClose:                "关闭",
		KeyExportCancel:               "取消",
		KeyExportCancelRunning:        "取消导出",
		KeyExportStart:                "开始导出",
		KeyExportRetry:                "重试",
		KeyExportFormatLabel:          "输出格式",
		KeyExportFormatStandard:       "MP4 · H.264 CFR · AAC 48kHz 立体声",
		KeyExportFormatLossless:       "MP4 · 无损直拼 (-c copy)",
		KeyExportSpecLabel:            "目标规格",
		KeyExportSpecValue:            "%s · %s · %d 片段 · %s",
		KeyExportEncoderLabel:         "视频编码器",
		KeyExportEncoderCopy:          "无损流复制 (copy)",
		KeyExportPathLabel:            "输出路径",
		KeyExportBrowse:               "浏览...",
		KeyExportSaveDialogTitle:      "选择导出位置",
		KeyExportSaveDialogFilter:     "MP4 视频",
		KeyExportLosslessLabel:        "极速无损直拼",
		KeyExportLosslessHint:         "所有片段规格一致且为恒定帧率，启用 -c copy（切点吸附关键帧）",
		KeyExportRunningLabel:         "正在导出...",
		KeyExportProgressLine:         "%5.1f%% · %s / %s",
		KeyExportSpeedETA:             "倍速 %s · 剩余 %s",
		KeyExportDoneTitle:            "导出完成",
		KeyExportDoneMeta:             "%s · 耗时 %s · %s",
		KeyExportReveal:               "打开所在位置",
		KeyExportPlay:                 "立即播放",
		KeyExportCanceledTitle:        "已取消导出",
		KeyExportCanceledBody:         "已终止导出任务并清理临时文件。",
		KeyExportFailedTitle:          "导出失败",
		KeyExportErrNoFFmpeg:          "未检测到可用的 FFmpeg，请先配置媒体引擎",
		KeyExportErrNoClips:           "时间轴为空或没有可导出的有效片段",
		KeyExportErrGeneric:           "导出过程中出现错误：%s",
		KeyExportErrAction:            "操作失败：%s",
		KeyExportConfirmCloseTitle:    "正在导出视频",
		KeyExportConfirmCloseBody:     "当前仍有导出任务正在进行，关闭窗口将终止导出并删除未完成的文件，确定要退出吗？",
		KeyExportConfirmCloseContinue: "继续导出",
		KeyExportConfirmCloseExit:     "取消导出并退出",
		KeyTargetFPSLabel:             "目标帧率",
		KeyTargetFPSAuto:              "自动",
		KeyTargetFPSBadgeAuto:         "FPS 自动",

		KeyProjectOpenDialogTitle:       "打开工程文件",
		KeyProjectSaveDialogTitle:       "保存工程文件",
		KeyProjectDialogFilter:          "TinyCut 工程",
		KeyProjectRecoveredBanner:       "已恢复上次未完成的剪辑",
		KeyProjectRecoveredMissing:      "已恢复上次未完成的剪辑（%d 个素材文件缺失）",
		KeyProjectResetWorkspace:        "清空重新开始",
		KeyProjectBannerDismiss:         "知道了",
		KeyProjectStatusSaved:           "已保存",
		KeyProjectStatusUnsaved:         "未保存更改",
		KeyProjectOpenedNotice:          "已打开工程：%s",
		KeyProjectOpenedMissing:         "已打开工程：%s（%d 个素材文件缺失，可重新定位或移除）",
		KeyProjectErrOpen:               "打开工程失败：%s",
		KeyProjectErrNotFound:           "工程文件不存在或已被移动：%s",
		KeyProjectErrSave:               "保存工程失败：%s",
		KeyProjectErrUnsupportedVersion: "工程文件版本不受支持，请升级 TinyCut 后再试",
		KeyProjectErrInvalidFormat:      "工程文件格式无效或已损坏",
		KeyRecentProjectsEmpty:          "暂无最近项目",
		KeyRecentProjectsClear:          "清空记录",
		KeyRecentProjectsRemove:         "从列表移除",
		KeyMediaMissingBadge:            "文件缺失",
		KeyMediaRelocate:                "重新定位",
		KeyMediaRelocateDialogTitle:     "重新定位视频文件",
		KeyMediaRelocateDuplicate:       "该视频文件已在素材池中存在",
		KeyMediaRelocateFailed:          "重新定位失败：%s",
		KeyTimelineRemoveClip:           "移除片段",
		KeyExportErrMissingClips:        "时间轴中有 %d 个片段的原视频文件缺失，请先重新定位或移除后再导出",

		KeySettingsCloseToTray:      "关闭窗口时驻留托盘",
		KeyCloseConfirmTitle:        "未保存的更改",
		KeyCloseConfirmBody:         "当前工作区有未保存的变更，直接退出将丢弃未保存的编辑并清空暂存，是否先保存？",
		KeyCloseConfirmTrayCheckbox: "关闭后驻留托盘",
		KeyCloseConfirmCancel:       "取消",
		KeyCloseConfirmDiscard:      "不保存并退出",
		KeyCloseConfirmSaveExit:     "保存并退出",
		KeyCloseConfirmHideTray:     "驻留托盘",
		KeyTrayShow:                 "打开 TinyCut",
		KeyTraySettings:             "设置",
		KeyTrayQuit:                 "退出",

		KeySettingsAboutUpdates:     "关于与更新",
		KeySettingsVersion:          "当前版本",
		KeySettingsOpenGitHub:       "GitHub",
		KeySettingsAutoCheckUpdates: "启动时自动检查更新",
		KeyUpdateCheck:              "检查更新",
		KeyUpdateChecking:           "正在检查更新...",
		KeyUpdateUpToDate:           "当前已是最新版本",
		KeyUpdateAvailable:          "发现新版本 v%s",
		KeyUpdateDownloadInstall:    "更新并重启",
		KeyUpdateViewRelease:        "查看发布页",
		KeyUpdateDownloadManual:     "手动下载",
		KeyUpdateCancel:             "取消",
		KeyUpdateRetry:              "重试",
		KeyUpdateDownloadingPct:     "下载更新 %5.1f%% · %.2f MB/s",
		KeyUpdateDownloadingMB:      "下载更新 %.1f MB · %.2f MB/s",
		KeyUpdateVerifying:          "正在校验安装包...",
		KeyUpdateApplying:           "正在替换并重启...",
		KeyUpdateErrNoRelease:       "暂无已发布的 GitHub Release 版本",
		KeyUpdateErrRateLimited:     "GitHub API 请求过于频繁，请稍后重试",
		KeyUpdateErrPermission:      "当前安装目录无写入权限，请手动下载替换",
		KeyUpdateErrVerify:          "更新包校验失败，已自动清理临时文件",
		KeyUpdateErrExportRunning:   "请等待当前导出完成后再更新",
		KeyUpdateErrGeneric:         "检查或更新失败：%s",
		KeyUpdateBannerAvailable:    "发现新版本 TinyCut v%s",
		KeyUpdateBannerAction:       "查看更新",
		KeyUpdateBannerDismiss:      "稍后",

		KeyTooltipActionOpen:           "打开工程文件",
		KeyTooltipActionRecent:         "打开最近的项目",
		KeyTooltipActionSave:           "保存工程文件",
		KeyTooltipToggleThemeDark:      "切换深色主题",
		KeyTooltipToggleThemeLight:     "切换浅色主题",
		KeyTooltipOpenSettings:         "打开设置",
		KeyTooltipMediaAdd:             "导入视频文件",
		KeyTooltipMediaRemove:          "从素材池移除所选素材",
		KeyTooltipMediaClearUnused:     "清空未在轨道中使用的素材",
		KeyTooltipMediaAddToTimeline:   "追加到时间轴末尾",
		KeyTooltipMediaPreprocessRemux: "无损转封装为标准 MP4",
		KeyTooltipMediaPreprocessCFR:   "转换为恒定帧率 (CFR)",
		KeyTooltipMediaPreprocessUnify: "转换为统一工程规格",
		KeyTooltipMediaRelocate:        "重新定位缺失的视频文件",
		KeyTooltipPreviewBackToTrack:   "返回时间轴轨道预览",
		KeyTooltipPreviewPlay:          "播放",
		KeyTooltipPreviewPause:         "暂停",
		KeyTooltipPreviewSpeed:         "调整播放倍速",
		KeyTooltipPreviewSnapshot:      "保存当前画面为完整图片",
		KeyTooltipPreviewMute:          "静音",
		KeyTooltipPreviewUnmute:        "取消静音",
		KeyTooltipTimelineSplit:        "在播放头处切分片段",
		KeyTooltipTimelineDeleteSplit:  "删除播放头处的分割点",
		KeyTooltipTimelineRippleLeft:   "波纹裁剪片段左侧",
		KeyTooltipTimelineRippleRight:  "波纹裁剪片段右侧",
		KeyTooltipTimelineDelete:       "删除选中片段",
		KeyTooltipTimelineUndo:         "撤销上一步操作",
		KeyTooltipTimelineRedo:         "重做",
		KeyTooltipTimelineZoomOut:      "缩小时间轴",
		KeyTooltipTimelineZoomIn:       "放大时间轴",
		KeyTooltipTimelineFitWindow:    "适应窗口全览 / 恢复局部缩放",
		KeyTooltipTargetFPS:            "设置工程统一目标帧率",
		KeyTooltipTimelineExport:       "导出合并后的视频",
		KeyShortcutCtrlWheel:           "Ctrl+滚轮",

		KeyInspectorTitle:              "状态与检查器",
		KeyInspectorToggle:             "状态",
		KeyTooltipToggleInspector:      "展开或收起右侧状态与检查器面板",
		KeyTooltipCollapseInspector:    "收起右侧面板",
		KeyInspectorSectionPreview:     "预览状态",
		KeyInspectorModeTrack:          "轨道预览",
		KeyInspectorModeAsset:          "素材预览",
		KeyInspectorPreviewIdle:        "未加载预览画面",
		KeyInspectorSourceTime:         "源时间码",
		KeyInspectorAssetPos:           "素材进度",
		KeyInspectorDecodeSource:       "解码源",
		KeyInspectorDecodeOriginal:     "原始文件",
		KeyInspectorDecodeCache:        "预处理缓存",
		KeyInspectorSectionClip:        "当前片段",
		KeyInspectorMultiSelected:      "已选 %d 个片段",
		KeyInspectorClipRange:          "裁剪区间",
		KeyInspectorClipDuration:       "片段时长",
		KeyInspectorTrackRange:         "轨道位置",
		KeyInspectorSectionMedia:       "媒体规格",
		KeyInspectorResolution:         "分辨率",
		KeyInspectorFrameRate:          "帧率",
		KeyInspectorVideoCodec:         "视频",
		KeyInspectorBitrate:            "码率",
		KeyInspectorAudio:              "音频",
		KeyInspectorNoAudio:            "无音轨",
		KeyInspectorContainer:          "容器",
		KeyInspectorTimelineRefs:       "轨道引用",
		KeyInspectorReasonVFR:          "可变帧率 (VFR)",
		KeyInspectorReasonContainer:    "容器不兼容原生预览",
		KeyInspectorReasonVideoCodec:   "视频编码非 H.264",
		KeyInspectorReasonAudioCodec:   "音频编码不兼容",
		KeyInspectorReasonTimestamp:    "时间戳异常",
		KeyInspectorReasonSpecMismatch: "与主规格不一致",
		KeyInspectorSectionExport:      "快速导出",
		KeyInspectorExportEmpty:        "将素材加入轨道后显示导出规格",
		KeyInspectorExportTarget:       "目标规格",
		KeyInspectorExportClips:        "片段 / 时长",
		KeyInspectorExportMode:         "导出方式",
		KeyInspectorExportEncoder:      "编码器",
		KeyInspectorExportLossless:     "支持无损直拼 (-c copy)",
		KeyInspectorExportReencode:     "统一重编码 (防冻帧)",
		KeyInspectorExportMissing:      "%d 个片段文件缺失",
		KeyInspectorExportReasonVFR:    "含可变帧率素材，将转为恒定帧率",
		KeyInspectorExportReasonCodec:  "含非 H.264 编码，将统一转码",
		KeyInspectorExportReasonSpec:   "片段分辨率或帧率不一致",
		KeyInspectorExportReasonAudio:  "片段音轨规格不一致",
		KeyInspectorExportBrowse:       "选择",
		KeyInspectorExportLosslessSw:   "极速无损",
		KeyInspectorExportAction:       "立即导出",
		KeyInspectorExportCancel:       "终止导出",
		KeyInspectorExportReveal:       "打开目录",
		KeyInspectorExportPlay:         "播放",
		KeyInspectorExportSnapshot:     "已锁定导出快照，可继续浏览或编辑",
		KeyInspectorPreprocessActive:   "后台预处理 %d/%d",
		KeyInspectorSectionShortcuts:   "快捷操作",
		KeyInspectorShortcutPlay:       "播放 / 暂停",
		KeyInspectorShortcutSplit:      "切分片段",
		KeyInspectorShortcutRipple:     "裁左 / 裁右",
		KeyInspectorShortcutStep:       "逐帧微调",
		KeyInspectorShortcutSnapshot:   "画面截帧",
		KeyInspectorShortcutInspector:  "收起 / 展开状态栏",
	},
	LangEnUS: {
		KeyAppName:              "TinyCut",
		KeyUntitledProject:      "Untitled",
		KeyActionOpen:           "Open",
		KeyActionRecent:         "Recent",
		KeyActionSave:           "Save",
		KeyBadgePortable:        "Portable",
		KeyToggleThemeDark:      "Dark",
		KeyToggleThemeLight:     "Light",
		KeyOpenSettings:         "Settings",
		KeyWindowMinimize:       "Minimize",
		KeyWindowMaximize:       "Maximize",
		KeyWindowRestore:        "Restore",
		KeyWindowClose:          "Close",
		KeyWorkspacePlaceholder: "Drop videos here or click Open to start editing",

		KeyFFmpegTitle:          "FFmpeg Media Engine Required",
		KeyFFmpegMissingBoth:    "ffmpeg.exe and ffprobe.exe were not found. Download the official essentials build to the app directory.",
		KeyFFmpegMissingFFmpeg:  "ffmpeg.exe was not found. Download the official essentials build to the app directory.",
		KeyFFmpegMissingFFprobe: "ffprobe.exe was not found. Download the official essentials build to the app directory.",
		KeyFFmpegReady:          "Media engine is ready.",
		KeyFFmpegDownloadBtn:    "Download FFmpeg",
		KeyFFmpegCancelBtn:      "Cancel",
		KeyFFmpegOfflineTitle:   "Offline or Manual Install",
		KeyFFmpegCopyWinget:     "Copy winget command",
		KeyFFmpegOpenBinDir:     "Open bin folder",
		KeyFFmpegRedetect:       "Redetect",
		KeyFFmpegStillMissing:   "ffmpeg.exe and ffprobe.exe are still not detected",
		KeyFFmpegVerifyFailed:   "Download finished but ffmpeg.exe and ffprobe.exe could not be verified",
		KeyFFmpegCopiedPrefix:   "Copied: %s",
		KeyFFmpegOpenDirFailed:  "Failed to open folder: %s",
		KeyFFmpegExtracting:     "Extracting ffmpeg.exe and ffprobe.exe...",
		KeyFFmpegDownloadingPct: "Downloading %5.1f%% · %.2f MB/s",
		KeyFFmpegDownloadingMB:  "Downloading %.1f MB · %.2f MB/s",
		KeyFFmpegErrCanceled:    "Download canceled",
		KeyFFmpegErrTimeout:     "Download timed out. Check your network or use manual install below.",
		KeyFFmpegErrHTTP:        "Server returned an error (%s). Retry later or use manual install below.",
		KeyFFmpegErrCorruptZip:  "Downloaded archive is corrupted. Retry or place binaries in bin folder manually.",
		KeyFFmpegErrMissingBins: "Archive is missing ffmpeg.exe or ffprobe.exe. Place binaries in bin folder manually.",
		KeyFFmpegErrGeneric:     "Download failed. Check your connection or use manual install below: %s",

		KeySettingsTitle:            "Settings",
		KeySettingsClose:            "Close",
		KeySettingsAppearance:       "Appearance",
		KeySettingsTheme:            "Theme",
		KeyThemeSystem:              "System",
		KeyThemeDark:                "Dark",
		KeyThemeLight:               "Light",
		KeySettingsLanguage:         "Language",
		KeyLangAuto:                 "System",
		KeyLangZhCN:                 "简体中文",
		KeyLangEnUS:                 "English",
		KeySettingsStorageEngine:    "Storage & Engine",
		KeySettingsRunMode:          "Runtime Mode",
		KeyRunModePortable:          "Portable",
		KeyRunModeStandard:          "Standard",
		KeySettingsDataDir:          "Data Directory",
		KeySettingsOpenDataDir:      "Open Folder",
		KeySettingsLogsDir:          "Logs Directory",
		KeySettingsOpenLogsDir:      "Open Folder",
		KeySettingsCacheSize:        "Cache Size",
		KeySettingsClearCache:       "Clear Cache",
		KeySettingsCacheCleared:     "Cache cleared",
		KeySettingsClearCacheFailed: "Failed to clear cache: %s",
		KeySettingsClearCacheOnExit: "Clear cache automatically on exit",
		KeySettingsFFmpegStatus:     "FFmpeg Status",
		KeySettingsFFmpegReady:      "Ready",
		KeySettingsFFmpegMissing:    "Missing",
		KeySettingsFFmpegPath:       "ffmpeg Path",
		KeySettingsOpenFFmpegDir:    "Open Folder",
		KeySettingsFFprobePath:      "ffprobe Path",
		KeySettingsEncoder:          "Hardware Encoder",
		KeySettingsEncoderNone:      "Unavailable / Software",
		KeySettingsRedetectFFmpeg:   "Redetect",
		KeySettingsBehavior:         "Behavior",
		KeySettingsExportDir:        "Default Export Folder",
		KeyExportDirSource:          "Same as first source clip",
		KeyExportDirLast:            "Remember last export folder",
		KeySettingsAfterExport:      "After Export",
		KeyAfterExportNone:          "Do nothing",
		KeyAfterExportReveal:        "Reveal in Explorer",
		KeyAfterExportPlay:          "Play immediately",

		KeyMediaBinTitle:                 "Media Pool",
		KeyMediaBinAdd:                   "Add",
		KeyMediaBinRemove:                "Remove",
		KeyMediaBinRemoveCount:           "Remove (%d)",
		KeyMediaBinClearUnused:           "Clear Unused",
		KeyMediaBinEmptyTitle:            "Drop videos or folders here",
		KeyMediaBinEmptyHint:             "Supports MP4, MOV, MKV, FLV, TS, WebM, AVI, and more",
		KeyMediaBinDropHint:              "Release to import into Media Pool",
		KeyMediaBinPickerTitle:           "Select Video Files",
		KeyMediaBinPickerFilter:          "Video Files",
		KeyMediaImportSummary:            "Imported %d video(s)",
		KeyMediaImportSkippedDup:         "%d duplicate(s) skipped",
		KeyMediaImportIgnored:            "%d non-video file(s) ignored",
		KeyMediaProbing:                  "Inspecting...",
		KeyMediaHealthNative:             "Native Ready",
		KeyMediaHealthRemux:              "Fast Remux",
		KeyMediaHealthTranscode:          "CFR Recommended",
		KeyMediaHealthError:              "Inspect Failed",
		KeyMediaSpecMismatch:             "Mixed Specs",
		KeyMediaMismatchBanner:           "Mixed resolutions, frame rates, or codecs detected",
		KeyMediaPreprocessBanner:         "Some clips need remuxing or CFR conversion for smooth editing",
		KeyMediaRefCount:                 "×%d",
		KeyMediaErrFileNotFound:          "File does not exist or was moved",
		KeyMediaErrNotVideo:              "No valid video stream found",
		KeyMediaErrCorrupt:               "Corrupted or unsupported media file",
		KeyMediaErrTimeout:               "Media inspection timed out",
		KeyMediaErrExec:                  "Failed to run ffprobe; check media engine settings",
		KeyMediaShowLog:                  "Show Log",
		KeyMediaHideLog:                  "Hide Log",
		KeyMediaConfirmRemoveTitle:       "Remove Referenced Media",
		KeyMediaConfirmRemoveBody:        "%d selected asset(s) are currently used on the timeline (%d reference(s)). Remove them from the media pool?",
		KeyMediaConfirmRemoveMultiTitle:  "Remove Selected Media",
		KeyMediaConfirmRemoveMultiBody:   "Remove the following %d item(s) from the media pool?",
		KeyMediaConfirmRemoveMultiRef:    "Remove the following %d item(s)? %d of them are used on the timeline (%d reference(s)).",
		KeyMediaConfirmClearUnusedTitle:  "Clear Unused Media",
		KeyMediaConfirmClearUnusedBody:   "Remove the following %d unused item(s) from the media pool?",
		KeyMediaConfirmClearUnusedAction: "Clear Unused",
		KeyMediaConfirmRemoveAction:      "Remove",
		KeyMediaConfirmCancel:            "Cancel",
		KeyMediaBinLoadingDefault:        "Working...",
		KeyMediaBinLoadingImport:         "Importing media...",
		KeyPreviewEmptyTitle:             "Select media on the left or add clips to the timeline",
		KeyPreviewAssetSelected:          "Selected media: %s",

		KeyMediaPreprocessActionRemux:    "Remux",
		KeyMediaPreprocessActionCFR:      "To CFR",
		KeyMediaPreprocessActionUnify:    "Unify",
		KeyMediaPreprocessActionAll:      "Convert All",
		KeyMediaPreprocessActionUnifyAll: "Unify All",
		KeyMediaPreprocessCancel:         "Cancel",
		KeyMediaPreprocessCancelAll:      "Cancel All",
		KeyMediaPreprocessRetry:          "Retry",
		KeyMediaPreprocessQueued:         "Queued...",
		KeyMediaPreprocessRemuxing:       "Remuxing",
		KeyMediaPreprocessTranscoding:    "Converting CFR",
		KeyMediaPreprocessBannerActive:   "Converting %d/%d",
		KeyMediaPreprocessBannerCount:    "%d clip(s) need preprocessing",
		KeyMediaPreprocessDoneRemux:      "Remuxed",
		KeyMediaPreprocessDoneCFR:        "CFR Ready",
		KeyMediaPreprocessFailed:         "Convert Failed",
		KeyMediaPreprocessCanceledNotice: "Preprocessing canceled",
		KeySettingsUnusedCacheCleared:    "Cleared %d unused cache file(s)",

		KeyMediaBinAddToTimeline:  "+",
		KeyTimelineEmptyTitle:     "Drop or double-click media to build your timeline",
		KeyTimelineEmptyHint:      "Click + on any clip to append, or drag here to insert at any position",
		KeyTimelineDropInsertHint: "Release to insert into timeline",
		KeyTimelineClipCount:      "%d clips",
		KeyTimelineClipCountOne:   "1 clip",
		KeyTimelineZoomIn:         "+",
		KeyTimelineZoomOut:        "−",
		KeyTimelineFitWindow:      "Fit",

		KeyPreviewBackToTrack:      "Back to Timeline",
		KeyPreviewPlay:             "Play",
		KeyPreviewPause:            "Pause",
		KeyPreviewMute:             "Mute",
		KeyPreviewUnmute:           "Unmute",
		KeyPreviewVolume:           "Volume",
		KeyPreviewLoading:          "Loading video...",
		KeyPreviewPlaybackError:    "Unable to play preview: %s",
		KeyPreviewAssetScrub:       "Media preview position",
		KeyPreviewSpeed:            "Playback speed",
		KeyPreviewSnapshot:         "Snapshot",
		KeySnapshotSaveDialogTitle: "Save Frame Snapshot",
		KeySnapshotFilterPNG:       "PNG Image",
		KeySnapshotFilterJPEG:      "JPEG Image",
		KeySnapshotSavedNotice:     "Saved snapshot: %s",
		KeySnapshotReveal:          "Reveal in Explorer",
		KeySnapshotOpen:            "Open Image",
		KeySnapshotErrNoFFmpeg:     "FFmpeg is not available to capture snapshot",
		KeySnapshotErrNoSource:     "No active video frame to capture",
		KeySnapshotErrFailed:       "Failed to save snapshot: %s",

		KeyTimelineSplit:              "Split",
		KeyTimelineRippleLeft:         "Trim Left",
		KeyTimelineRippleRight:        "Trim Right",
		KeyTimelineDelete:             "Delete",
		KeyTimelineUndo:               "Undo",
		KeyTimelineRedo:               "Redo",
		KeyTimelineTrimIn:             "In",
		KeyTimelineTrimOut:            "Out",
		KeyTimelineDeleteSplit:        "Unsplit",
		KeyTimelineContextDeleteSplit: "Delete Split Point",
		KeyTimelineContextSplitHere:   "Split Here",
		KeyTimelineContextDeleteClip:  "Delete Clip",

		KeyTimelineExport:             "Export",
		KeyExportTitle:                "Export Video",
		KeyExportClose:                "Close",
		KeyExportCancel:               "Cancel",
		KeyExportCancelRunning:        "Cancel Export",
		KeyExportStart:                "Start Export",
		KeyExportRetry:                "Retry",
		KeyExportFormatLabel:          "Output Format",
		KeyExportFormatStandard:       "MP4 · H.264 CFR · AAC 48kHz Stereo",
		KeyExportFormatLossless:       "MP4 · Lossless Copy (-c copy)",
		KeyExportSpecLabel:            "Target Spec",
		KeyExportSpecValue:            "%s · %s · %d clip(s) · %s",
		KeyExportEncoderLabel:         "Video Encoder",
		KeyExportEncoderCopy:          "Lossless Copy",
		KeyExportPathLabel:            "Output Path",
		KeyExportBrowse:               "Browse...",
		KeyExportSaveDialogTitle:      "Choose Export Location",
		KeyExportSaveDialogFilter:     "MP4 Video",
		KeyExportLosslessLabel:        "Fast Lossless Concat",
		KeyExportLosslessHint:         "All clips match CFR H.264 specs; uses -c copy with keyframe-snapped cuts",
		KeyExportRunningLabel:         "Exporting...",
		KeyExportProgressLine:         "%5.1f%% · %s / %s",
		KeyExportSpeedETA:             "Speed %s · ETA %s",
		KeyExportDoneTitle:            "Export Complete",
		KeyExportDoneMeta:             "%s · Elapsed %s · %s",
		KeyExportReveal:               "Reveal in Explorer",
		KeyExportPlay:                 "Play Now",
		KeyExportCanceledTitle:        "Export Canceled",
		KeyExportCanceledBody:         "Export stopped and temporary files were cleaned up.",
		KeyExportFailedTitle:          "Export Failed",
		KeyExportErrNoFFmpeg:          "FFmpeg is not available; configure the media engine first",
		KeyExportErrNoClips:           "Timeline is empty or contains no exportable clips",
		KeyExportErrGeneric:           "Export failed: %s",
		KeyExportErrAction:            "Action failed: %s",
		KeyExportConfirmCloseTitle:    "Export in Progress",
		KeyExportConfirmCloseBody:     "An export is still running. Closing the window will cancel it and remove incomplete files. Exit anyway?",
		KeyExportConfirmCloseContinue: "Keep Exporting",
		KeyExportConfirmCloseExit:     "Cancel Export & Exit",
		KeyTargetFPSLabel:             "Target FPS",
		KeyTargetFPSAuto:              "Auto",
		KeyTargetFPSBadgeAuto:         "Auto FPS",

		KeyProjectOpenDialogTitle:       "Open Project",
		KeyProjectSaveDialogTitle:       "Save Project",
		KeyProjectDialogFilter:          "TinyCut Project",
		KeyProjectRecoveredBanner:       "Restored your previous unfinished session",
		KeyProjectRecoveredMissing:      "Restored previous session (%d missing media file(s))",
		KeyProjectResetWorkspace:        "Clear & Start Fresh",
		KeyProjectBannerDismiss:         "Dismiss",
		KeyProjectStatusSaved:           "Saved",
		KeyProjectStatusUnsaved:         "Unsaved changes",
		KeyProjectOpenedNotice:          "Opened project: %s",
		KeyProjectOpenedMissing:         "Opened project: %s (%d missing media file(s))",
		KeyProjectErrOpen:               "Failed to open project: %s",
		KeyProjectErrNotFound:           "Project file not found or was moved: %s",
		KeyProjectErrSave:               "Failed to save project: %s",
		KeyProjectErrUnsupportedVersion: "Unsupported project version; please update TinyCut",
		KeyProjectErrInvalidFormat:      "Invalid or corrupted project file",
		KeyRecentProjectsEmpty:          "No recent projects",
		KeyRecentProjectsClear:          "Clear Recent",
		KeyRecentProjectsRemove:         "Remove from recent",
		KeyMediaMissingBadge:            "File Missing",
		KeyMediaRelocate:                "Relocate",
		KeyMediaRelocateDialogTitle:     "Relocate Video File",
		KeyMediaRelocateDuplicate:       "That video file is already in the media pool",
		KeyMediaRelocateFailed:          "Failed to relocate file: %s",
		KeyTimelineRemoveClip:           "Remove Clip",
		KeyExportErrMissingClips:        "%d clip(s) on the timeline have missing source files; relocate or remove them before exporting",

		KeySettingsCloseToTray:      "Minimize to tray on close",
		KeyCloseConfirmTitle:        "Unsaved Changes",
		KeyCloseConfirmBody:         "You have unsaved changes. Exiting without saving will discard them and clear the recovery session.",
		KeyCloseConfirmTrayCheckbox: "Keep running in tray on close",
		KeyCloseConfirmCancel:       "Cancel",
		KeyCloseConfirmDiscard:      "Discard & Exit",
		KeyCloseConfirmSaveExit:     "Save & Exit",
		KeyCloseConfirmHideTray:     "Minimize to Tray",
		KeyTrayShow:                 "Show TinyCut",
		KeyTraySettings:             "Settings",
		KeyTrayQuit:                 "Quit",

		KeySettingsAboutUpdates:     "About & Updates",
		KeySettingsVersion:          "Version",
		KeySettingsOpenGitHub:       "GitHub",
		KeySettingsAutoCheckUpdates: "Check for updates on startup",
		KeyUpdateCheck:              "Check for Updates",
		KeyUpdateChecking:           "Checking for updates...",
		KeyUpdateUpToDate:           "You are up to date",
		KeyUpdateAvailable:          "Update available: v%s",
		KeyUpdateDownloadInstall:    "Update & Restart",
		KeyUpdateViewRelease:        "Release Page",
		KeyUpdateDownloadManual:     "Download Manually",
		KeyUpdateCancel:             "Cancel",
		KeyUpdateRetry:              "Retry",
		KeyUpdateDownloadingPct:     "Downloading %5.1f%% · %.2f MB/s",
		KeyUpdateDownloadingMB:      "Downloading %.1f MB · %.2f MB/s",
		KeyUpdateVerifying:          "Verifying update package...",
		KeyUpdateApplying:           "Applying update and restarting...",
		KeyUpdateErrNoRelease:       "No published GitHub releases yet",
		KeyUpdateErrRateLimited:     "GitHub API rate limit reached; try again later",
		KeyUpdateErrPermission:      "No write permission in install folder; download manually",
		KeyUpdateErrVerify:          "Update verification failed; temporary files cleaned up",
		KeyUpdateErrExportRunning:   "Wait for the active export to finish before updating",
		KeyUpdateErrGeneric:         "Update failed: %s",
		KeyUpdateBannerAvailable:    "TinyCut v%s is available",
		KeyUpdateBannerAction:       "View Update",
		KeyUpdateBannerDismiss:      "Later",

		KeyTooltipActionOpen:           "Open project",
		KeyTooltipActionRecent:         "Open recent projects",
		KeyTooltipActionSave:           "Save project",
		KeyTooltipToggleThemeDark:      "Switch to dark theme",
		KeyTooltipToggleThemeLight:     "Switch to light theme",
		KeyTooltipOpenSettings:         "Open settings",
		KeyTooltipMediaAdd:             "Import video files",
		KeyTooltipMediaRemove:          "Remove selected media from pool",
		KeyTooltipMediaClearUnused:     "Clear unused media from pool",
		KeyTooltipMediaAddToTimeline:   "Append to end of timeline",
		KeyTooltipMediaPreprocessRemux: "Losslessly remux to MP4",
		KeyTooltipMediaPreprocessCFR:   "Convert to constant frame rate",
		KeyTooltipMediaPreprocessUnify: "Unify to project spec",
		KeyTooltipMediaRelocate:        "Relocate missing video file",
		KeyTooltipPreviewBackToTrack:   "Return to timeline preview",
		KeyTooltipPreviewPlay:          "Play",
		KeyTooltipPreviewPause:         "Pause",
		KeyTooltipPreviewSpeed:         "Playback speed",
		KeyTooltipPreviewSnapshot:      "Save current frame as full-resolution image",
		KeyTooltipPreviewMute:          "Mute",
		KeyTooltipPreviewUnmute:        "Unmute",
		KeyTooltipTimelineSplit:        "Split clip at playhead",
		KeyTooltipTimelineDeleteSplit:  "Delete split point at playhead",
		KeyTooltipTimelineRippleLeft:   "Ripple trim clip start to playhead",
		KeyTooltipTimelineRippleRight:  "Ripple trim clip end to playhead",
		KeyTooltipTimelineDelete:       "Delete selected clips",
		KeyTooltipTimelineUndo:         "Undo",
		KeyTooltipTimelineRedo:         "Redo",
		KeyTooltipTimelineZoomOut:      "Zoom out timeline",
		KeyTooltipTimelineZoomIn:       "Zoom in timeline",
		KeyTooltipTimelineFitWindow:    "Fit timeline to window / restore zoom",
		KeyTooltipTargetFPS:            "Set project target frame rate",
		KeyTooltipTimelineExport:       "Export timeline video",
		KeyShortcutCtrlWheel:           "Ctrl+Wheel",

		KeyInspectorTitle:              "Inspector",
		KeyInspectorToggle:             "Inspector",
		KeyTooltipToggleInspector:      "Toggle right status & inspector panel",
		KeyTooltipCollapseInspector:    "Collapse right panel",
		KeyInspectorSectionPreview:     "Preview",
		KeyInspectorModeTrack:          "Track Preview",
		KeyInspectorModeAsset:          "Asset Preview",
		KeyInspectorPreviewIdle:        "No active preview",
		KeyInspectorSourceTime:         "Source TC",
		KeyInspectorAssetPos:           "Position",
		KeyInspectorDecodeSource:       "Source",
		KeyInspectorDecodeOriginal:     "Original",
		KeyInspectorDecodeCache:        "Preprocessed",
		KeyInspectorSectionClip:        "Active Clip",
		KeyInspectorMultiSelected:      "%d clips selected",
		KeyInspectorClipRange:          "Trim Range",
		KeyInspectorClipDuration:       "Duration",
		KeyInspectorTrackRange:         "Track Range",
		KeyInspectorSectionMedia:       "Media Specs",
		KeyInspectorResolution:         "Resolution",
		KeyInspectorFrameRate:          "Frame Rate",
		KeyInspectorVideoCodec:         "Video",
		KeyInspectorBitrate:            "Bitrate",
		KeyInspectorAudio:              "Audio",
		KeyInspectorNoAudio:            "No audio",
		KeyInspectorContainer:          "Container",
		KeyInspectorTimelineRefs:       "Track Refs",
		KeyInspectorReasonVFR:          "Variable frame rate (VFR)",
		KeyInspectorReasonContainer:    "Non-native container",
		KeyInspectorReasonVideoCodec:   "Non-H.264 video codec",
		KeyInspectorReasonAudioCodec:   "Non-native audio codec",
		KeyInspectorReasonTimestamp:    "Timestamp anomaly",
		KeyInspectorReasonSpecMismatch: "Spec mismatch",
		KeyInspectorSectionExport:      "Quick Export",
		KeyInspectorExportEmpty:        "Add clips to timeline to inspect export readiness",
		KeyInspectorExportTarget:       "Target",
		KeyInspectorExportClips:        "Clips",
		KeyInspectorExportMode:         "Pipeline",
		KeyInspectorExportEncoder:      "Encoder",
		KeyInspectorExportLossless:     "Lossless copy ready",
		KeyInspectorExportReencode:     "Standard re-encode",
		KeyInspectorExportMissing:      "%d missing clip(s)",
		KeyInspectorExportReasonVFR:    "Contains VFR clips; will normalize to CFR",
		KeyInspectorExportReasonCodec:  "Contains non-H.264 clips; will re-encode",
		KeyInspectorExportReasonSpec:   "Clip resolution or FPS mismatch",
		KeyInspectorExportReasonAudio:  "Clip audio stream mismatch",
		KeyInspectorExportBrowse:       "Choose",
		KeyInspectorExportLosslessSw:   "Lossless Copy",
		KeyInspectorExportAction:       "Export Now",
		KeyInspectorExportCancel:       "Stop Export",
		KeyInspectorExportReveal:       "Reveal",
		KeyInspectorExportPlay:         "Play",
		KeyInspectorExportSnapshot:     "Export snapshot locked; you can keep editing",
		KeyInspectorPreprocessActive:   "Preprocessing %d/%d",
		KeyInspectorSectionShortcuts:   "Shortcuts",
		KeyInspectorShortcutPlay:       "Play / Pause",
		KeyInspectorShortcutSplit:      "Split clip",
		KeyInspectorShortcutRipple:     "Trim left / right",
		KeyInspectorShortcutStep:       "Step frame",
		KeyInspectorShortcutSnapshot:   "Capture frame",
		KeyInspectorShortcutInspector:  "Toggle inspector",
	},
}

// ParseLanguage converts a raw string into a valid Language, falling back to LangAuto.
func ParseLanguage(s string) Language {
	norm := strings.ToLower(strings.TrimSpace(s))
	switch norm {
	case "auto", "":
		return LangAuto
	case "zh", "zh-cn", "zh-hans", "zh_cn":
		return LangZhCN
	case "en", "en-us", "en_us":
		return LangEnUS
	default:
		return LangAuto
	}
}

// NormalizeLanguage ensures lang is one of the supported Language constants.
func NormalizeLanguage(lang Language) Language {
	return ParseLanguage(string(lang))
}

// ResolveLanguage resolves a user preference and system BCP-47 locale tag
// to a concrete catalog language (LangZhCN or LangEnUS).
func ResolveLanguage(pref Language, systemLocale string) Language {
	switch NormalizeLanguage(pref) {
	case LangZhCN:
		return LangZhCN
	case LangEnUS:
		return LangEnUS
	default:
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(systemLocale)), "zh") {
			return LangZhCN
		}
		return LangEnUS
	}
}

// SupportedLocales returns all concrete localization catalogs.
func SupportedLocales() []Language {
	return []Language{LangZhCN, LangEnUS}
}

// Catalog returns a copy of the string catalog for the given concrete language.
func Catalog(lang Language) map[Key]string {
	resolved := ResolveLanguage(lang, "")
	src := catalogs[resolved]
	out := make(map[Key]string, len(src))
	maps.Copy(out, src)
	return out
}

// T looks up a localized string for key in lang, falling back to English then the raw key.
func T(lang Language, key Key) string {
	resolved := ResolveLanguage(lang, "")
	if cat, ok := catalogs[resolved]; ok {
		if val, found := cat[key]; found {
			return val
		}
	}
	if val, found := catalogs[LangEnUS][key]; found {
		return val
	}
	return string(key)
}

// Tf formats a localized format string with args.
func Tf(lang Language, key Key, args ...any) string {
	return fmt.Sprintf(T(lang, key), args...)
}
