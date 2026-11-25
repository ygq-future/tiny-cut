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
	KeySettingsCacheSize        Key = "settings.cache_size"
	KeySettingsClearCache       Key = "settings.clear_cache"
	KeySettingsCacheCleared     Key = "settings.cache_cleared"
	KeySettingsClearCacheFailed Key = "settings.clear_cache_failed"
	KeySettingsClearCacheOnExit Key = "settings.clear_cache_on_exit"
	KeySettingsFFmpegStatus     Key = "settings.ffmpeg_status"
	KeySettingsFFmpegReady      Key = "settings.ffmpeg_ready"
	KeySettingsFFmpegMissing    Key = "settings.ffmpeg_missing"
	KeySettingsFFmpegPath       Key = "settings.ffmpeg_path"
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
)

var catalogs = map[Language]map[Key]string{
	LangZhCN: {
		KeyAppName:              "tiny-cut",
		KeyUntitledProject:      "未命名工程",
		KeyActionOpen:           "打开",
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
		KeyFFmpegCancelBtn:      "取消下载",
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
		KeyRunModePortable:          "便携模式 (Portable)",
		KeyRunModeStandard:          "标准模式",
		KeySettingsDataDir:          "数据目录",
		KeySettingsOpenDataDir:      "打开目录",
		KeySettingsCacheSize:        "缓存占用",
		KeySettingsClearCache:       "清理缓存",
		KeySettingsCacheCleared:     "缓存已清理",
		KeySettingsClearCacheFailed: "清理缓存失败：%s",
		KeySettingsClearCacheOnExit: "退出时自动清理缓存",
		KeySettingsFFmpegStatus:     "FFmpeg 状态",
		KeySettingsFFmpegReady:      "已就绪",
		KeySettingsFFmpegMissing:    "未检测到",
		KeySettingsFFmpegPath:       "ffmpeg 路径",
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
	},
	LangEnUS: {
		KeyAppName:              "tiny-cut",
		KeyUntitledProject:      "Untitled",
		KeyActionOpen:           "Open",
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
		KeySettingsCacheSize:        "Cache Size",
		KeySettingsClearCache:       "Clear Cache",
		KeySettingsCacheCleared:     "Cache cleared",
		KeySettingsClearCacheFailed: "Failed to clear cache: %s",
		KeySettingsClearCacheOnExit: "Clear cache automatically on exit",
		KeySettingsFFmpegStatus:     "FFmpeg Status",
		KeySettingsFFmpegReady:      "Ready",
		KeySettingsFFmpegMissing:    "Missing",
		KeySettingsFFmpegPath:       "ffmpeg Path",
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
