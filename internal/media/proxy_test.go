package media

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseWindowsProxyServer(t *testing.T) {
	tests := []struct {
		name         string
		proxyStr     string
		targetScheme string
		want         string
		wantErr      bool
	}{
		{name: "empty", proxyStr: "  ", targetScheme: "https", want: ""},
		{name: "plain host port", proxyStr: "127.0.0.1:7890", targetScheme: "https", want: "http://127.0.0.1:7890"},
		{name: "explicit scheme", proxyStr: "http://127.0.0.1:8080", targetScheme: "https", want: "http://127.0.0.1:8080"},
		{name: "socks5 scheme", proxyStr: "socks5://127.0.0.1:1080", targetScheme: "https", want: "socks5://127.0.0.1:1080"},
		{name: "per scheme selects https", proxyStr: "http=127.0.0.1:7890;https=127.0.0.1:7891", targetScheme: "https", want: "http://127.0.0.1:7891"},
		{name: "per scheme falls back to http", proxyStr: "http=127.0.0.1:7890;ftp=127.0.0.1:2121", targetScheme: "https", want: "http://127.0.0.1:7890"},
		{name: "per scheme socks", proxyStr: "socks=127.0.0.1:10808", targetScheme: "https", want: "socks5://127.0.0.1:10808"},
		{name: "invalid", proxyStr: "://bad", targetScheme: "https", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseWindowsProxyServer(tc.proxyStr, tc.targetScheme)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil (url=%v)", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.want == "" {
				if got != nil {
					t.Fatalf("expected nil url, got %v", got)
				}
				return
			}
			if got == nil || got.String() != tc.want {
				t.Fatalf("got %v, want %q", got, tc.want)
			}
		})
	}
}

func TestShouldBypassWindowsProxy(t *testing.T) {
	u := func(raw string) *url.URL {
		parsed, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return parsed
	}

	if !shouldBypassWindowsProxy("<local>", u("http://localhost:8080/a")) {
		t.Fatal("expected <local> to bypass localhost")
	}
	if !shouldBypassWindowsProxy("<local>", u("http://127.0.0.1:8080/a")) {
		t.Fatal("expected <local> to bypass loopback IP")
	}
	if !shouldBypassWindowsProxy("<local>", u("http://intranet/a")) {
		t.Fatal("expected <local> to bypass single-label hostname")
	}
	if shouldBypassWindowsProxy("<local>", u("https://www.gyan.dev/ffmpeg")) {
		t.Fatal("did not expect <local> to bypass external domain")
	}
	if !shouldBypassWindowsProxy("127.*;*.local;*.example.com", u("https://cdn.example.com/file.zip")) {
		t.Fatal("expected wildcard *.example.com to match")
	}
	if shouldBypassWindowsProxy("127.*;*.local", u("https://www.gyan.dev/ffmpeg")) {
		t.Fatal("did not expect external host to match bypass list")
	}
}

func TestResolveSystemProxy_UsesEnvFirst(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:17890")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:17890")
	req, err := http.NewRequest(http.MethodGet, "https://www.gyan.dev/ffmpeg/builds/ffmpeg-release-essentials.zip", nil)
	if err != nil {
		t.Fatal(err)
	}
	u, err := ResolveSystemProxy(req)
	if err != nil {
		t.Fatalf("ResolveSystemProxy returned error: %v", err)
	}
	if u == nil || u.String() != "http://127.0.0.1:17890" {
		t.Fatalf("expected env proxy http://127.0.0.1:17890, got %v", u)
	}
}

func TestDownloadEssentials_ProxySuccessAndDirectFallbacks(t *testing.T) {
	zipData := buildMockEssentialsZip(t, map[string][]byte{
		"ffmpeg-7.1/bin/ffmpeg.exe":  []byte("PROXY_OR_DIRECT_FFMPEG"),
		"ffmpeg-7.1/bin/ffprobe.exe": []byte("PROXY_OR_DIRECT_FFPROBE"),
	})

	t.Run("uses proxy when healthy", func(t *testing.T) {
		var directHits, proxyHits atomic.Int32
		directSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			directHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(zipData)
		}))
		defer directSrv.Close()

		proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			proxyHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(zipData)
		}))
		defer proxySrv.Close()
		proxyURL, _ := url.Parse(proxySrv.URL)

		destDir := filepath.Join(t.TempDir(), "bin")
		err := DownloadEssentials(context.Background(), DownloadOptions{
			URL:     directSrv.URL,
			DestDir: destDir,
			ResolveProxy: func(*http.Request) (*url.URL, error) {
				return proxyURL, nil
			},
		})
		if err != nil {
			t.Fatalf("DownloadEssentials via healthy proxy failed: %v", err)
		}
		if proxyHits.Load() != 1 || directHits.Load() != 0 {
			t.Fatalf("expected 1 proxy hit and 0 direct hits, got proxy=%d direct=%d", proxyHits.Load(), directHits.Load())
		}
		got, err := os.ReadFile(filepath.Join(destDir, FFmpegBinaryName))
		if err != nil || string(got) != "PROXY_OR_DIRECT_FFMPEG" {
			t.Fatalf("unexpected ffmpeg binary: %q (err=%v)", string(got), err)
		}
	})

	t.Run("falls back to direct on proxy header timeout", func(t *testing.T) {
		var directHits, proxyHits atomic.Int32
		directSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			directHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(zipData)
		}))
		defer directSrv.Close()

		proxySrv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			proxyHits.Add(1)
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}))
		defer proxySrv.Close()
		proxyURL, _ := url.Parse(proxySrv.URL)

		destDir := filepath.Join(t.TempDir(), "bin")
		err := DownloadEssentials(context.Background(), DownloadOptions{
			URL:                directSrv.URL,
			DestDir:            destDir,
			ProxyHeaderTimeout: 120 * time.Millisecond,
			ResolveProxy: func(*http.Request) (*url.URL, error) {
				return proxyURL, nil
			},
		})
		if err != nil {
			t.Fatalf("expected direct fallback after proxy header timeout, got err: %v", err)
		}
		if proxyHits.Load() != 1 || directHits.Load() != 1 {
			t.Fatalf("expected 1 proxy hit and 1 direct fallback hit, got proxy=%d direct=%d", proxyHits.Load(), directHits.Load())
		}
	})

	t.Run("falls back to direct when proxy unreachable", func(t *testing.T) {
		var directHits atomic.Int32
		directSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			directHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(zipData)
		}))
		defer directSrv.Close()

		// Create and immediately close a server to obtain a refused port.
		closedProxy := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		closedURL, _ := url.Parse(closedProxy.URL)
		closedProxy.Close()

		destDir := filepath.Join(t.TempDir(), "bin")
		err := DownloadEssentials(context.Background(), DownloadOptions{
			URL:                 directSrv.URL,
			DestDir:             destDir,
			ProxyConnectTimeout: 200 * time.Millisecond,
			ResolveProxy: func(*http.Request) (*url.URL, error) {
				return closedURL, nil
			},
		})
		if err != nil {
			t.Fatalf("expected direct fallback when proxy unreachable, got err: %v", err)
		}
		if directHits.Load() != 1 {
			t.Fatalf("expected 1 direct fallback hit, got %d", directHits.Load())
		}
	})

	t.Run("falls back to direct on mid-stream proxy stall and resets temp file", func(t *testing.T) {
		var directHits atomic.Int32
		directSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			directHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(zipData)
		}))
		defer directSrv.Close()

		proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "999999")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("CORRUPT_PREFIX"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}))
		defer proxySrv.Close()
		proxyURL, _ := url.Parse(proxySrv.URL)

		destDir := filepath.Join(t.TempDir(), "bin")
		err := DownloadEssentials(context.Background(), DownloadOptions{
			URL:              directSrv.URL,
			DestDir:          destDir,
			ProxyIdleTimeout: 120 * time.Millisecond,
			ResolveProxy: func(*http.Request) (*url.URL, error) {
				return proxyURL, nil
			},
		})
		if err != nil {
			t.Fatalf("expected direct fallback after proxy stall, got err: %v", err)
		}
		if directHits.Load() != 1 {
			t.Fatalf("expected 1 direct fallback hit, got %d", directHits.Load())
		}
		got, err := os.ReadFile(filepath.Join(destDir, FFmpegBinaryName))
		if err != nil || string(got) != "PROXY_OR_DIRECT_FFMPEG" {
			t.Fatalf("expected clean ffmpeg binary after temp truncation, got %q (err=%v)", string(got), err)
		}
	})

	t.Run("user cancel during proxy attempt skips direct fallback", func(t *testing.T) {
		var directHits atomic.Int32
		directSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			directHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(zipData)
		}))
		defer directSrv.Close()

		ctx, cancel := context.WithCancel(context.Background())
		proxySrv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			cancel()
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}))
		defer proxySrv.Close()
		proxyURL, _ := url.Parse(proxySrv.URL)

		destDir := filepath.Join(t.TempDir(), "bin")
		err := DownloadEssentials(ctx, DownloadOptions{
			URL:     directSrv.URL,
			DestDir: destDir,
			ResolveProxy: func(*http.Request) (*url.URL, error) {
				return proxyURL, nil
			},
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if directHits.Load() != 0 {
			t.Fatalf("expected 0 direct hits after user cancel, got %d", directHits.Load())
		}
	})
}
