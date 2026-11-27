package media

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// ResolveSystemProxy resolves the HTTP proxy URL for req, checking standard proxy
// environment variables first and falling back to the OS proxy configuration.
func ResolveSystemProxy(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	if u, err := http.ProxyFromEnvironment(req); u != nil || err != nil {
		return u, err
	}
	return resolveOSProxy(req)
}

func parseWindowsProxyServer(proxyStr, targetScheme string) (*url.URL, error) {
	raw := strings.TrimSpace(proxyStr)
	if raw == "" {
		return nil, nil
	}

	// Windows IE/WinHTTP proxy strings can be either a single endpoint ("127.0.0.1:7890")
	// or semicolon-delimited scheme mappings ("http=127.0.0.1:7890;https=127.0.0.1:7890;socks=127.0.0.1:7891").
	if !strings.Contains(raw, "=") {
		first := strings.Fields(strings.Split(raw, ";")[0])
		if len(first) == 0 {
			return nil, nil
		}
		return normalizeProxyURL(first[0], "http")
	}

	entries := make(map[string]string)
	for part := range strings.SplitSeq(raw, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		schemeKey := strings.ToLower(strings.TrimSpace(k))
		addr := strings.TrimSpace(v)
		if schemeKey != "" && addr != "" {
			entries[schemeKey] = addr
		}
	}

	target := strings.ToLower(strings.TrimSpace(targetScheme))
	candidates := []struct {
		key           string
		defaultScheme string
	}{
		{target, "http"},
		{"https", "http"},
		{"http", "http"},
		{"socks", "socks5"},
		{"socks5", "socks5"},
	}
	for _, cand := range candidates {
		if cand.key == "" {
			continue
		}
		if addr, ok := entries[cand.key]; ok {
			return normalizeProxyURL(addr, cand.defaultScheme)
		}
	}
	return nil, nil
}

func normalizeProxyURL(raw, defaultScheme string) (*url.URL, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	if !strings.Contains(s, "://") {
		s = defaultScheme + "://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, err
	}
	if u.Host == "" {
		return nil, fmt.Errorf("invalid proxy URL %q", raw)
	}
	return u, nil
}

func shouldBypassWindowsProxy(bypassStr string, targetURL *url.URL) bool {
	if strings.TrimSpace(bypassStr) == "" || targetURL == nil {
		return false
	}
	host := strings.ToLower(targetURL.Hostname())
	if host == "" {
		return false
	}

	for rule := range strings.SplitSeq(bypassStr, ";") {
		rule = strings.ToLower(strings.TrimSpace(rule))
		if rule == "" {
			continue
		}
		if rule == "<local>" {
			if !strings.Contains(host, ".") || host == "localhost" {
				return true
			}
			if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
				return true
			}
			continue
		}
		// Strip optional port suffix on non-IPv6 bypass patterns (e.g. "*.local:8080").
		if idx := strings.LastIndex(rule, ":"); idx > 0 && !strings.Contains(rule, "]") {
			rule = rule[:idx]
		}
		if wildcardMatch(rule, host) {
			return true
		}
	}
	return false
}

func wildcardMatch(pattern, s string) bool {
	if pattern == "*" {
		return true
	}
	if !strings.Contains(pattern, "*") {
		return pattern == s
	}
	parts := strings.Split(pattern, "*")
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	rest := s[len(parts[0]):]
	for i := 1; i < len(parts)-1; i++ {
		if parts[i] == "" {
			continue
		}
		idx := strings.Index(rest, parts[i])
		if idx < 0 {
			return false
		}
		rest = rest[idx+len(parts[i]):]
	}
	return strings.HasSuffix(rest, parts[len(parts)-1])
}
