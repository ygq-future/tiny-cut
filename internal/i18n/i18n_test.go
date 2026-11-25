package i18n

import (
	"strings"
	"testing"
)

func TestCatalogKeyParityAcrossAllLocales(t *testing.T) {
	locales := SupportedLocales()
	if len(locales) < 2 {
		t.Fatalf("expected at least 2 locales, got %d", len(locales))
	}

	baseLocale := locales[0]
	baseCatalog := Catalog(baseLocale)
	if len(baseCatalog) == 0 {
		t.Fatalf("base catalog %q is empty", baseLocale)
	}

	for _, locale := range locales {
		cat := Catalog(locale)
		if len(cat) != len(baseCatalog) {
			t.Errorf("locale %q has %d keys, want %d (same as %q)", locale, len(cat), len(baseCatalog), baseLocale)
		}
		for k := range baseCatalog {
			val, ok := cat[k]
			if !ok {
				t.Errorf("locale %q is missing key %q", locale, k)
				continue
			}
			if strings.TrimSpace(val) == "" {
				t.Errorf("locale %q has empty value for key %q", locale, k)
			}
		}
		for k := range cat {
			if _, ok := baseCatalog[k]; !ok {
				t.Errorf("locale %q has extra key %q missing from %q", locale, k, baseLocale)
			}
		}
	}
}

func TestResolveLanguage(t *testing.T) {
	tests := []struct {
		pref   Language
		system string
		want   Language
	}{
		{LangAuto, "zh-CN", LangZhCN},
		{LangAuto, "zh-Hans", LangZhCN},
		{LangAuto, "en-US", LangEnUS},
		{LangAuto, "fr-FR", LangEnUS},
		{LangZhCN, "en-US", LangZhCN},
		{LangEnUS, "zh-CN", LangEnUS},
		{Language("invalid"), "zh-TW", LangZhCN},
	}

	for _, tc := range tests {
		if got := ResolveLanguage(tc.pref, tc.system); got != tc.want {
			t.Errorf("ResolveLanguage(%q, %q) = %q, want %q", tc.pref, tc.system, got, tc.want)
		}
	}
}

func TestDetectSystemLocaleReturnsNonEmptyTag(t *testing.T) {
	tag := DetectSystemLocale()
	if strings.TrimSpace(tag) == "" {
		t.Fatal("expected Windows DetectSystemLocale to return a non-empty BCP-47 tag")
	}
}
