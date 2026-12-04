//go:build desktop

package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return fn(request)
}

func makeResponse(statusCode int, headers map[string]string, body string) *http.Response {
	header := make(http.Header, len(headers))
	for key, value := range headers {
		header.Set(key, value)
	}
	return &http.Response{
		StatusCode: statusCode,
		Status:     fmt.Sprintf("%d %s", statusCode, http.StatusText(statusCode)),
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestVersionLessHandlesDevelopmentSuffixes(t *testing.T) {
	tests := []struct {
		current string
		latest  string
		want    bool
	}{
		{"0.1.3-12-geec7b8f", "0.1.3", false},
		{"v0.1.3", "v0.1.4", true},
		{"0.2.0", "0.1.9", false},
		{"development", "0.1.0", true},
		// Local builds are dev builds of the release after the newest tag.
		{"0.1.15-dev.20261203.483", "0.1.14", false},
		{"0.1.15-dev.20261203.483", "v0.1.15", true},
		{"0.1.15-dev.20261203.483", "0.1.16", true},
		// The old fixed 0.1.1 base made every local build look outdated.
		{"0.1.1-dev.20261203.483", "0.1.14", true},
	}
	for _, test := range tests {
		if got := versionLess(test.current, test.latest); got != test.want {
			t.Errorf("versionLess(%q, %q) = %t, want %t", test.current, test.latest, got, test.want)
		}
	}
}

func TestCheckDesktopReleaseRequiresArchiveAndChecksum(t *testing.T) {
	asset := desktopAssetName(runtime.GOOS, runtime.GOARCH)
	client := &http.Client{
		Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
			if request.Method == http.MethodHead {
				return makeResponse(http.StatusOK, map[string]string{"Content-Type": "application/json"}, ""), nil
			}
			body := fmt.Sprintf(`{
			"tag_name":"v0.2.0",
			"html_url":"https://example.test/release",
			"published_at":"2026-08-30T00:00:00Z",
			"assets":[
				{"name":%q,"browser_download_url":"https://example.test/app.zip"},
				{"name":%q,"browser_download_url":"https://example.test/app.sha256"}
			]
		}`, asset, asset+".sha256")
			return makeResponse(http.StatusOK, map[string]string{"Content-Type": "application/json"}, body), nil
		}),
	}

	got, err := checkDesktopRelease(context.Background(), client, "https://api.example.test/releases/latest", "0.1.0", true)
	if err != nil {
		t.Fatal(err)
	}
	if !got.status.UpdateAvailable || got.status.LatestVersion != "0.2.0" {
		t.Fatalf("status = %+v", got.status)
	}
	// The test runner's architecture controls native installation support; the
	// release selection itself must still resolve both URLs only on a match.
	if got.downloadURL == "" || got.checksumURL == "" {
		t.Fatalf("release URLs were not selected: %+v", got)
	}
}

func TestCheckDesktopReleaseViaGitHubRedirectAvoidsAPIRateLimit(t *testing.T) {
	asset := desktopAssetName(runtime.GOOS, runtime.GOARCH)
	var requests []string
	client := &http.Client{
		Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
			requests = append(requests, request.Method+" "+request.URL.String())
			switch request.URL.Path {
			case "/wangning19940904/AgentMux/releases/latest":
				return makeResponse(http.StatusFound, map[string]string{
					"Location": "https://github.com/wangning19940904/AgentMux/releases/tag/v0.2.0",
				}, ""), nil
			case "/wangning19940904/AgentMux/releases/download/v0.2.0/" + asset:
				return makeResponse(http.StatusFound, map[string]string{
					"Location": "https://release-assets.githubusercontent.com/app.zip",
				}, ""), nil
			case "/wangning19940904/AgentMux/releases/download/v0.2.0/" + asset + ".sha256":
				return makeResponse(http.StatusFound, map[string]string{
					"Location": "https://release-assets.githubusercontent.com/app.sha256",
				}, ""), nil
			default:
				return makeResponse(http.StatusNotFound, nil, ""), nil
			}
		}),
	}

	got, err := checkDesktopRelease(context.Background(), client, desktopLatestReleaseURL, "0.1.14", true)
	if err != nil {
		t.Fatal(err)
	}
	if !got.status.UpdateAvailable || got.status.LatestVersion != "0.2.0" {
		t.Fatalf("status = %+v", got.status)
	}
	wantReleaseURL := "https://github.com/wangning19940904/AgentMux/releases/tag/v0.2.0"
	if got.status.ReleaseURL != wantReleaseURL {
		t.Fatalf("ReleaseURL = %q, want %q", got.status.ReleaseURL, wantReleaseURL)
	}
	wantDownload := "https://github.com/wangning19940904/AgentMux/releases/download/v0.2.0/" + asset
	if got.downloadURL != wantDownload || got.checksumURL != wantDownload+".sha256" {
		t.Fatalf("downloadURL=%q checksumURL=%q", got.downloadURL, got.checksumURL)
	}
	if runtime.GOOS == "darwin" && !got.status.Supported {
		t.Fatalf("expected Supported=true on darwin: %+v", got.status)
	}
	if len(requests) != 3 {
		t.Fatalf("requests = %v, want 3 HEAD probes", requests)
	}
}

func TestCheckDesktopReleaseRedirectSkipsAssetProbesWhenUpToDate(t *testing.T) {
	calls := 0
	client := &http.Client{
		Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
			calls++
			return makeResponse(http.StatusFound, map[string]string{
				"Location": "/wangning19940904/AgentMux/releases/tag/v0.1.14",
			}, ""), nil
		}),
	}

	got, err := checkDesktopRelease(context.Background(), client, desktopLatestReleaseURL, "0.1.14", true)
	if err != nil {
		t.Fatal(err)
	}
	if got.status.UpdateAvailable || got.status.LatestVersion != "0.1.14" {
		t.Fatalf("status = %+v", got.status)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

func TestCheckDesktopReleaseRedirectMarksUnsupportedWhenAssetMissing(t *testing.T) {
	asset := desktopAssetName(runtime.GOOS, runtime.GOARCH)
	client := &http.Client{
		Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
			switch request.URL.Path {
			case "/wangning19940904/AgentMux/releases/latest":
				return makeResponse(http.StatusFound, map[string]string{
					"Location": "https://github.com/wangning19940904/AgentMux/releases/tag/v0.2.0",
				}, ""), nil
			case "/wangning19940904/AgentMux/releases/download/v0.2.0/" + asset:
				return makeResponse(http.StatusFound, map[string]string{
					"Location": "https://release-assets.githubusercontent.com/app.zip",
				}, ""), nil
			default:
				return makeResponse(http.StatusNotFound, nil, ""), nil
			}
		}),
	}

	got, err := checkDesktopRelease(context.Background(), client, desktopLatestReleaseURL, "0.1.14", true)
	if err != nil {
		t.Fatal(err)
	}
	if !got.status.UpdateAvailable || got.status.Supported {
		t.Fatalf("status = %+v, want UpdateAvailable=true Supported=false", got.status)
	}
	if got.checksumURL != "" {
		t.Fatalf("checksumURL = %q, want empty", got.checksumURL)
	}
}

func TestCheckDesktopReleaseRedirectFallsBackOnMethodNotAllowed(t *testing.T) {
	var methods []string
	client := &http.Client{
		Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
			methods = append(methods, request.Method)
			if request.Method == http.MethodHead {
				return makeResponse(http.StatusMethodNotAllowed, nil, ""), nil
			}
			return makeResponse(http.StatusFound, map[string]string{
				"Location": "https://github.com/wangning19940904/AgentMux/releases/tag/v0.2.0",
			}, ""), nil
		}),
	}

	got, err := checkDesktopRelease(context.Background(), client, desktopLatestReleaseURL, "0.2.0", false)
	if err != nil {
		t.Fatal(err)
	}
	if got.status.LatestVersion != "0.2.0" || len(methods) != 2 || methods[0] != http.MethodHead || methods[1] != http.MethodGet {
		t.Fatalf("got=%+v methods=%v", got.status, methods)
	}
}

func TestCheckDesktopReleaseRejectsRedirectWithoutTag(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
			return makeResponse(http.StatusFound, map[string]string{
				"Location": "https://github.com/wangning19940904/AgentMux/releases",
			}, ""), nil
		}),
	}

	if _, err := checkDesktopRelease(context.Background(), client, desktopLatestReleaseURL, "0.1.0", true); err == nil {
		t.Fatal("expected error when redirect does not include /releases/tag/")
	}
}

func TestFindStagedDesktopAppSupportsCurrentAndLegacyBundleNames(t *testing.T) {
	for _, bundleName := range []string{"AgentMux.app", "agentmux-desktop.app"} {
		t.Run(bundleName, func(t *testing.T) {
			root := t.TempDir()
			executable := filepath.Join(root, bundleName, "Contents", "MacOS", "AgentMux")
			if err := os.MkdirAll(filepath.Dir(executable), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(executable, []byte("binary"), 0o755); err != nil {
				t.Fatal(err)
			}
			got, err := findStagedDesktopApp(root)
			if err != nil {
				t.Fatal(err)
			}
			want := filepath.Join(root, bundleName)
			if got != want {
				t.Fatalf("findStagedDesktopApp() = %q, want %q", got, want)
			}
		})
	}

	t.Run("prefers AgentMux.app over legacy bundle", func(t *testing.T) {
		root := t.TempDir()
		for _, bundleName := range []string{"AgentMux.app", "agentmux-desktop.app"} {
			executable := filepath.Join(root, bundleName, "Contents", "MacOS", "AgentMux")
			if err := os.MkdirAll(filepath.Dir(executable), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(executable, []byte("binary"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		got, err := findStagedDesktopApp(root)
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Base(got) != "AgentMux.app" {
			t.Fatalf("findStagedDesktopApp() = %q, want AgentMux.app", got)
		}
	})

	t.Run("rejects archive without AgentMux executable", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "Other.app", "Contents", "MacOS"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := findStagedDesktopApp(root); err == nil {
			t.Fatal("expected error for missing AgentMux.app executable")
		}
	})
}

func TestExtractStagedDesktopArchiveRoundTrip(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("ditto archive verification is macOS-only")
	}
	for _, bundleName := range []string{"AgentMux.app", "agentmux-desktop.app"} {
		t.Run(bundleName, func(t *testing.T) {
			work := t.TempDir()
			sourceBundle := filepath.Join(work, "src", bundleName)
			executable := filepath.Join(sourceBundle, "Contents", "MacOS", "AgentMux")
			if err := os.MkdirAll(filepath.Dir(executable), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(executable, []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			archivePath := filepath.Join(work, "update.zip")
			if output, err := exec.Command("/usr/bin/ditto", "-c", "-k", "--sequesterRsrc", "--keepParent", sourceBundle, archivePath).CombinedOutput(); err != nil {
				t.Fatalf("ditto pack failed: %v: %s", err, output)
			}
			extractRoot := filepath.Join(work, "expanded")
			if err := os.Mkdir(extractRoot, 0o700); err != nil {
				t.Fatal(err)
			}
			if output, err := exec.Command("/usr/bin/ditto", "-x", "-k", archivePath, extractRoot).CombinedOutput(); err != nil {
				t.Fatalf("ditto extract failed: %v: %s", err, output)
			}
			stagedApp, err := findStagedDesktopApp(extractRoot)
			if err != nil {
				t.Fatalf("findStagedDesktopApp() error = %v", err)
			}
			if filepath.Base(stagedApp) != bundleName {
				t.Fatalf("stagedApp = %q, want base %q", stagedApp, bundleName)
			}
		})
	}
}
