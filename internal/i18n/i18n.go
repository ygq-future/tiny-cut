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

var catalogs = map[Language]map[Key]string{
	LangZhCN: zhCNCatalog,
	LangEnUS: enUSCatalog,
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
