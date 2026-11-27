//go:build !windows

package i18n

// DetectSystemLocale returns the OS user's BCP-47 locale tag when supported by the platform.
func DetectSystemLocale() string {
	return ""
}
