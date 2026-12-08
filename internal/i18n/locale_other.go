//go:build !windows

package i18n

import (
	"os"
	"strings"
)

// DetectSystemLocale returns the OS user's BCP-47 locale tag from POSIX locale environment variables.
func DetectSystemLocale() string {
	for _, envKey := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		raw := strings.TrimSpace(os.Getenv(envKey))
		if raw == "" || strings.EqualFold(raw, "C") || strings.EqualFold(raw, "POSIX") {
			continue
		}
		if idx := strings.IndexAny(raw, ".@"); idx > 0 {
			raw = raw[:idx]
		}
		return strings.ReplaceAll(raw, "_", "-")
	}
	return ""
}
