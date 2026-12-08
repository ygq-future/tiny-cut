//go:build !windows

package media

import (
	"net/http"
	"net/url"
)

func resolveOSProxy(req *http.Request) (*url.URL, error) {
	return http.ProxyFromEnvironment(req)
}
