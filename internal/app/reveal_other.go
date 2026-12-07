//go:build !windows

package app

import "errors"

func revealItemWithShellAPI(string) error {
	return errors.New("native shell reveal only implemented on Windows")
}
