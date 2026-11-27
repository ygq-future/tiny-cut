//go:build !windows

package media

import (
	"net/http"
	"net/url"
)

func resolveOSProxy(*http.Request) (*url.URL, error) {
	return nil, nil
}
