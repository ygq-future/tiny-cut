//go:build !windows

package app

// HandleUpdateHandoff is a no-op on non-Windows platforms.
func HandleUpdateHandoff(int, string) {}
