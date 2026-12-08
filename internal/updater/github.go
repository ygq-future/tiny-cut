package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"time"

	"tiny-cut/internal/media"
)

const (
	defaultGitHubAPIBase  = "https://api.github.com"
	defaultAPITimeout     = 15 * time.Second
	defaultProxyTimeout   = 8 * time.Second
	maxReleaseJSONBytes   = 2 * 1024 * 1024
	defaultCheckUserAgent = "tiny-cut-updater"
)

var (
	// ErrRateLimited indicates GitHub API rejected the request due to rate limiting.
	ErrRateLimited = errors.New("github api rate limit exceeded")
	// ErrNoRelease indicates the repository has no published non-draft release yet.
	ErrNoRelease = errors.New("no published github release found")
	// ErrNoCompatibleAsset indicates the release does not contain a compatible binary for the current platform.
	ErrNoCompatibleAsset = errors.New("no compatible platform asset in release")
)

// ReleaseAsset describes a single downloadable file attached to a GitHub Release.
type ReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

// ReleaseInfo summarizes a parsed GitHub release and its selected Windows x64 asset.
type ReleaseInfo struct {
	TagName     string
	Version     string
	Name        string
	Body        string
	HTMLURL     string
	PublishedAt time.Time
	AssetName   string
	AssetURL    string
	AssetSize   int64
	AssetIsZip  bool
	ChecksumURL string
}

// CheckResult holds the outcome of comparing the current version against GitHub's latest release.
type CheckResult struct {
	CurrentVersion  string
	LatestVersion   string
	UpdateAvailable bool
	Release         ReleaseInfo
}

// CheckOptions configures CheckLatest.
type CheckOptions struct {
	Owner          string
	Repo           string
	CurrentVersion string
	APIBaseURL     string
	HTTPClient     *http.Client
	ResolveProxy   func(*http.Request) (*url.URL, error)
}

type githubReleasePayload struct {
	TagName     string         `json:"tag_name"`
	Name        string         `json:"name"`
	Body        string         `json:"body"`
	HTMLURL     string         `json:"html_url"`
	Draft       bool           `json:"draft"`
	Prerelease  bool           `json:"prerelease"`
	PublishedAt time.Time      `json:"published_at"`
	Assets      []ReleaseAsset `json:"assets"`
}

// CheckLatest queries GitHub's `/releases/latest` endpoint and compares it against CurrentVersion.
func CheckLatest(ctx context.Context, opts CheckOptions) (CheckResult, error) {
	owner := strings.TrimSpace(opts.Owner)
	repo := strings.TrimSpace(opts.Repo)
	if owner == "" || repo == "" {
		return CheckResult{}, errors.New("repository owner and name are required")
	}
	curVer := strings.TrimSpace(opts.CurrentVersion)
	if _, err := ParseSemVer(curVer); err != nil {
		return CheckResult{}, fmt.Errorf("invalid current version %q: %w", curVer, err)
	}

	apiBase := strings.TrimRight(strings.TrimSpace(opts.APIBaseURL), "/")
	if apiBase == "" {
		apiBase = defaultGitHubAPIBase
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/releases/latest", apiBase, owner, repo)

	userAgent := defaultCheckUserAgent
	if curVer != "" {
		userAgent = "tiny-cut/" + strings.TrimPrefix(curVer, "v")
	}

	body, err := fetchBytesWithProxyFallback(ctx, endpoint, userAgent, "application/vnd.github+json", opts.HTTPClient, opts.ResolveProxy)
	if err != nil {
		return CheckResult{}, err
	}

	var rel githubReleasePayload
	if err := json.Unmarshal(body, &rel); err != nil {
		return CheckResult{}, fmt.Errorf("parse github release json: %w", err)
	}

	parsedLatest, err := ParseSemVer(rel.TagName)
	if err != nil {
		return CheckResult{}, fmt.Errorf("parse release tag %q: %w", rel.TagName, err)
	}
	latestVer := fmt.Sprintf("%d.%d.%d", parsedLatest.Major, parsedLatest.Minor, parsedLatest.Patch)
	if len(parsedLatest.PreRelease) > 0 {
		latestVer += "-" + strings.Join(parsedLatest.PreRelease, ".")
	}

	asset, isZip, ok := SelectAssetForPlatform(latestVer, runtime.GOOS, runtime.GOARCH, rel.Assets)
	if !ok {
		return CheckResult{}, ErrNoCompatibleAsset
	}

	newer, err := IsNewer(curVer, rel.TagName)
	if err != nil {
		return CheckResult{}, err
	}

	checksumURL := selectChecksumAssetURL(asset.Name, rel.Assets)

	return CheckResult{
		CurrentVersion:  strings.TrimPrefix(curVer, "v"),
		LatestVersion:   latestVer,
		UpdateAvailable: newer,
		Release: ReleaseInfo{
			TagName:     rel.TagName,
			Version:     latestVer,
			Name:        rel.Name,
			Body:        rel.Body,
			HTMLURL:     rel.HTMLURL,
			PublishedAt: rel.PublishedAt,
			AssetName:   asset.Name,
			AssetURL:    asset.BrowserDownloadURL,
			AssetSize:   asset.Size,
			AssetIsZip:  isZip,
			ChecksumURL: checksumURL,
		},
	}, nil
}

// SelectWindowsAMD64Asset chooses the best Windows x64 distribution artifact from release assets.
// It prefers the standalone single-file `.exe` and falls back to the portable `.zip`.
func SelectWindowsAMD64Asset(version string, assets []ReleaseAsset) (asset ReleaseAsset, isZip bool, ok bool) {
	return SelectAssetForPlatform(version, "windows", "amd64", assets)
}

// SelectAssetForPlatform chooses the best distribution artifact for the given OS/arch pair.
// It prefers the standalone executable and falls back to the portable `.zip` archive.
func SelectAssetForPlatform(version, goos, goarch string, assets []ReleaseAsset) (asset ReleaseAsset, isZip bool, ok bool) {
	ver := strings.TrimPrefix(strings.TrimSpace(version), "v")
	goos = strings.ToLower(strings.TrimSpace(goos))
	goarch = strings.ToLower(strings.TrimSpace(goarch))
	ext := ""
	if goos == "windows" {
		ext = ".exe"
	}
	exactBin := fmt.Sprintf("TinyCut-v%s-%s-%s%s", ver, goos, goarch, ext)
	exactZip := fmt.Sprintf("TinyCut-v%s-%s-%s-portable.zip", ver, goos, goarch)

	for _, a := range assets {
		if strings.EqualFold(a.Name, exactBin) && a.BrowserDownloadURL != "" {
			return a, false, true
		}
	}
	for _, a := range assets {
		lower := strings.ToLower(a.Name)
		if a.BrowserDownloadURL == "" || !strings.Contains(lower, goos) || !strings.Contains(lower, goarch) {
			continue
		}
		if goos == "windows" {
			if strings.HasSuffix(lower, ".exe") {
				return a, false, true
			}
		} else if !strings.HasSuffix(lower, ".zip") && !strings.HasSuffix(lower, ".sha256") && !strings.HasSuffix(lower, ".txt") {
			return a, false, true
		}
	}
	for _, a := range assets {
		if strings.EqualFold(a.Name, exactZip) && a.BrowserDownloadURL != "" {
			return a, true, true
		}
	}
	for _, a := range assets {
		lower := strings.ToLower(a.Name)
		if strings.HasSuffix(lower, ".zip") && strings.Contains(lower, goos) && strings.Contains(lower, goarch) && a.BrowserDownloadURL != "" {
			return a, true, true
		}
	}
	return ReleaseAsset{}, false, false
}

func selectChecksumAssetURL(assetName string, assets []ReleaseAsset) string {
	perAsset := strings.ToLower(assetName + ".sha256")
	for _, candidate := range []string{"sha256sums.txt", "checksums.txt", perAsset} {
		for _, a := range assets {
			if strings.ToLower(a.Name) == candidate && a.BrowserDownloadURL != "" {
				return a.BrowserDownloadURL
			}
		}
	}
	return ""
}

func fetchBytesWithProxyFallback(
	ctx context.Context,
	targetURL string,
	userAgent string,
	accept string,
	injected *http.Client,
	resolveProxy func(*http.Request) (*url.URL, error),
) ([]byte, error) {
	if injected != nil {
		return doGETBytes(ctx, injected, targetURL, userAgent, accept)
	}
	if resolveProxy == nil {
		resolveProxy = media.ResolveSystemProxy
	}

	var proxyURL *url.URL
	if probeReq, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil); err == nil {
		if u, pErr := resolveProxy(probeReq); pErr == nil && u != nil {
			proxyURL = u
		}
	}

	if proxyURL != nil {
		tr := cloneTransport(http.ProxyURL(proxyURL), defaultProxyTimeout, defaultProxyTimeout)
		defer tr.CloseIdleConnections()
		client := &http.Client{Transport: tr, Timeout: defaultAPITimeout}
		data, err := doGETBytes(ctx, client, targetURL, userAgent, accept)
		if err == nil {
			return data, nil
		}
		if ctx.Err() != nil || errors.Is(err, ErrNoRelease) || errors.Is(err, ErrRateLimited) {
			return nil, err
		}
	}

	directTr := cloneTransport(nil, defaultAPITimeout, defaultAPITimeout)
	defer directTr.CloseIdleConnections()
	directClient := &http.Client{Transport: directTr, Timeout: defaultAPITimeout}
	return doGETBytes(ctx, directClient, targetURL, userAgent, accept)
}

func doGETBytes(ctx context.Context, client *http.Client, targetURL, userAgent, accept string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("http get %s: %w", targetURL, err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	switch resp.StatusCode {
	case http.StatusOK:
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxReleaseJSONBytes))
		if readErr != nil {
			return nil, fmt.Errorf("read response: %w", readErr)
		}
		return data, nil
	case http.StatusNotFound:
		return nil, ErrNoRelease
	case http.StatusTooManyRequests:
		return nil, ErrRateLimited
	case http.StatusForbidden:
		if resp.Header.Get("X-RateLimit-Remaining") == "0" {
			return nil, ErrRateLimited
		}
		return nil, fmt.Errorf("http %d", resp.StatusCode)
	default:
		return nil, fmt.Errorf("http %d", resp.StatusCode)
	}
}

func cloneTransport(
	proxy func(*http.Request) (*url.URL, error),
	connectTimeout time.Duration,
	headerTimeout time.Duration,
) *http.Transport {
	var tr *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}
	dialer := &net.Dialer{
		Timeout:   connectTimeout,
		KeepAlive: 30 * time.Second,
	}
	tr.Proxy = proxy
	tr.DialContext = dialer.DialContext
	tr.TLSHandshakeTimeout = connectTimeout
	tr.ResponseHeaderTimeout = headerTimeout
	return tr
}
