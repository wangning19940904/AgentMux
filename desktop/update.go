//go:build desktop

package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

const (
	desktopLatestReleaseURL = "https://github.com/wangning19940904/AgentMux/releases/latest"
	maxDesktopUpdateBytes   = int64(512 << 20)
)

var (
	desktopUpdateCheckClient    = &http.Client{Timeout: 15 * time.Second}
	desktopUpdateDownloadClient = &http.Client{Timeout: 5 * time.Minute}
)

// DesktopUpdateStatus is the native update state shown under System > Settings.
type DesktopUpdateStatus struct {
	Supported       bool   `json:"supported"`
	CurrentVersion  string `json:"current_version"`
	LatestVersion   string `json:"latest_version,omitempty"`
	UpdateAvailable bool   `json:"update_available"`
	ReleaseURL      string `json:"release_url,omitempty"`
	PublishedAt     string `json:"published_at,omitempty"`
	Restarting      bool   `json:"restarting,omitempty"`
}

type githubRelease struct {
	TagName     string               `json:"tag_name"`
	HTMLURL     string               `json:"html_url"`
	PublishedAt string               `json:"published_at"`
	Assets      []githubReleaseAsset `json:"assets"`
}

type githubReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type desktopRelease struct {
	status      DesktopUpdateStatus
	downloadURL string
	checksumURL string
}

// CheckDesktopUpdate compares this build with the latest published desktop
// release. Development binaries can check, but only a packaged .app can install.
func (a *App) CheckDesktopUpdate() (DesktopUpdateStatus, error) {
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	release, err := checkDesktopRelease(ctx, desktopUpdateCheckClient, desktopLatestReleaseURL, version, packagedDesktopApp())
	return release.status, err
}

// InstallDesktopUpdate downloads the architecture-matched .app, verifies its
// published SHA-256 checksum and signature, atomically swaps the bundle, then
// restarts AgentMux. The previous bundle remains in place until relaunch starts.
func (a *App) InstallDesktopUpdate() (DesktopUpdateStatus, error) {
	a.updateMu.Lock()
	defer a.updateMu.Unlock()

	ctx := a.ctx
	if ctx == nil {
		return DesktopUpdateStatus{}, errors.New("desktop app is not ready")
	}
	release, err := checkDesktopRelease(ctx, desktopUpdateCheckClient, desktopLatestReleaseURL, version, packagedDesktopApp())
	if err != nil {
		return release.status, err
	}
	if !release.status.UpdateAvailable {
		return release.status, nil
	}
	if !release.status.Supported {
		return release.status, errors.New("automatic updates require the packaged macOS app and a matching release asset")
	}
	if err := installDesktopRelease(ctx, desktopUpdateDownloadClient, release); err != nil {
		return release.status, err
	}

	release.status.Restarting = true
	go func() {
		time.Sleep(600 * time.Millisecond)
		wailsruntime.Quit(ctx)
	}()
	return release.status, nil
}

func packagedDesktopApp() bool {
	executable, err := os.Executable()
	return err == nil && appBundlePath(executable) != ""
}

func checkDesktopRelease(
	ctx context.Context,
	client *http.Client,
	endpoint, currentVersion string,
	packaged bool,
) (desktopRelease, error) {
	result := desktopRelease{status: DesktopUpdateStatus{CurrentVersion: strings.TrimPrefix(strings.TrimSpace(currentVersion), "v")}}
	probeClient := noRedirectClient(client)

	response, err := doUpdateProbe(ctx, probeClient, http.MethodHead, endpoint, false)
	if err != nil {
		return result, fmt.Errorf("check for updates: %w", err)
	}
	if response.StatusCode == http.StatusMethodNotAllowed ||
		response.StatusCode == http.StatusNotImplemented ||
		(response.StatusCode == http.StatusOK && isJSONContentType(response.Header.Get("Content-Type"))) {
		response.Body.Close()
		response, err = doUpdateProbe(ctx, probeClient, http.MethodGet, endpoint, true)
		if err != nil {
			return result, fmt.Errorf("check for updates: %w", err)
		}
	}
	defer response.Body.Close()

	if isRedirectStatus(response.StatusCode) {
		tag, releaseURL, releasesBase, parseErr := parseReleaseRedirect(endpoint, response.Header.Get("Location"))
		if parseErr != nil {
			return result, parseErr
		}
		latest := strings.TrimPrefix(strings.TrimSpace(tag), "v")
		if _, ok := parseVersion(latest); !ok {
			return result, fmt.Errorf("check for updates: invalid release version %q", tag)
		}
		result.status.LatestVersion = latest
		result.status.ReleaseURL = releaseURL
		result.status.UpdateAvailable = versionLess(result.status.CurrentVersion, latest)
		if packaged && result.status.UpdateAvailable {
			assetName := desktopAssetName(runtime.GOOS, runtime.GOARCH)
			downloadURL := releasesBase + "/download/" + url.PathEscape(tag) + "/" + assetName
			checksumURL := downloadURL + ".sha256"
			if desktopReleaseAssetAvailable(ctx, probeClient, downloadURL) {
				result.downloadURL = downloadURL
			}
			if desktopReleaseAssetAvailable(ctx, probeClient, checksumURL) {
				result.checksumURL = checksumURL
			}
		}
		result.status.Supported = packaged && runtime.GOOS == "darwin" && result.downloadURL != "" && result.checksumURL != ""
		return result, nil
	}

	if response.StatusCode == http.StatusOK {
		var release githubRelease
		if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&release); err != nil {
			return result, fmt.Errorf("check for updates: decode release: %w", err)
		}
		latest := strings.TrimPrefix(strings.TrimSpace(release.TagName), "v")
		if _, ok := parseVersion(latest); !ok {
			return result, fmt.Errorf("check for updates: invalid release version %q", release.TagName)
		}
		result.status.LatestVersion = latest
		result.status.ReleaseURL = release.HTMLURL
		result.status.PublishedAt = release.PublishedAt
		result.status.UpdateAvailable = versionLess(result.status.CurrentVersion, latest)

		assetName := desktopAssetName(runtime.GOOS, runtime.GOARCH)
		for _, asset := range release.Assets {
			switch asset.Name {
			case assetName:
				result.downloadURL = asset.BrowserDownloadURL
			case assetName + ".sha256":
				result.checksumURL = asset.BrowserDownloadURL
			}
		}
		result.status.Supported = packaged && runtime.GOOS == "darwin" && result.downloadURL != "" && result.checksumURL != ""
		return result, nil
	}

	if response.StatusCode == http.StatusTooManyRequests ||
		(response.StatusCode == http.StatusForbidden && response.Header.Get("X-RateLimit-Remaining") == "0") {
		return result, errors.New("check for updates: GitHub rate limit exceeded; try again later")
	}
	return result, fmt.Errorf("check for updates: release service returned %s", response.Status)
}

func noRedirectClient(client *http.Client) *http.Client {
	if client == nil {
		client = desktopUpdateCheckClient
	}
	cloned := *client
	cloned.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &cloned
}

func doUpdateProbe(ctx context.Context, client *http.Client, method, endpoint string, acceptJSON bool) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if acceptJSON {
		req.Header.Set("Accept", "application/vnd.github+json")
	}
	req.Header.Set("User-Agent", "AgentMux-Desktop-Updater")
	return client.Do(req)
}

func isRedirectStatus(statusCode int) bool {
	switch statusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	default:
		return false
	}
}

func isJSONContentType(contentType string) bool {
	return strings.Contains(strings.ToLower(contentType), "application/json")
}

func parseReleaseRedirect(endpoint, location string) (string, string, string, error) {
	trimmedLocation := strings.TrimSpace(location)
	if trimmedLocation == "" {
		return "", "", "", errors.New("check for updates: release redirect had no location")
	}
	baseURL, err := url.Parse(endpoint)
	if err != nil {
		return "", "", "", fmt.Errorf("check for updates: invalid release endpoint: %w", err)
	}
	targetURL, err := baseURL.Parse(trimmedLocation)
	if err != nil || targetURL.Host == "" || (targetURL.Scheme != "https" && targetURL.Scheme != "http") {
		return "", "", "", fmt.Errorf("check for updates: invalid release redirect %q", location)
	}
	prefix, rawTag, found := strings.Cut(targetURL.Path, "/releases/tag/")
	if !found {
		return "", "", "", fmt.Errorf("check for updates: no published release at %s", targetURL.String())
	}
	rawTag = strings.TrimRight(rawTag, "/")
	if rawTag == "" || strings.Contains(rawTag, "/") {
		return "", "", "", fmt.Errorf("check for updates: invalid release redirect %q", location)
	}
	tag, err := url.PathUnescape(rawTag)
	if err != nil || strings.TrimSpace(tag) == "" || strings.Contains(tag, "/") {
		return "", "", "", fmt.Errorf("check for updates: invalid release version %q", rawTag)
	}
	releasesBaseURL := *targetURL
	releasesBaseURL.Path = prefix + "/releases"
	releasesBaseURL.RawPath = ""
	releasesBaseURL.RawQuery = ""
	releasesBaseURL.Fragment = ""
	return tag, targetURL.String(), releasesBaseURL.String(), nil
}

func desktopReleaseAssetAvailable(ctx context.Context, probeClient *http.Client, rawURL string) bool {
	response, err := doUpdateProbe(ctx, probeClient, http.MethodHead, rawURL, false)
	if err != nil {
		return false
	}
	if response.StatusCode == http.StatusMethodNotAllowed || response.StatusCode == http.StatusNotImplemented {
		response.Body.Close()
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if reqErr != nil {
			return false
		}
		req.Header.Set("Range", "bytes=0-0")
		req.Header.Set("User-Agent", "AgentMux-Desktop-Updater")
		response, err = probeClient.Do(req)
		if err != nil {
			return false
		}
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusOK || response.StatusCode == http.StatusPartialContent {
		return true
	}
	if isRedirectStatus(response.StatusCode) {
		location := strings.TrimSpace(response.Header.Get("Location"))
		if location == "" {
			return false
		}
		baseURL, parseErr := url.Parse(rawURL)
		if parseErr != nil {
			return false
		}
		targetURL, parseErr := baseURL.Parse(location)
		if parseErr != nil || targetURL.Host == "" || (targetURL.Scheme != "https" && targetURL.Scheme != "http") {
			return false
		}
		return !strings.HasPrefix(targetURL.Path, "/login")
	}
	return false
}

func desktopAssetName(goos, goarch string) string {
	return "agentmux-desktop_" + goos + "_" + goarch + ".zip"
}

func parseVersion(value string) ([3]int, bool) {
	var parsed [3]int
	core := strings.SplitN(strings.TrimPrefix(strings.TrimSpace(value), "v"), "-", 2)[0]
	parts := strings.Split(core, ".")
	if len(parts) != len(parsed) {
		return parsed, false
	}
	for index, part := range parts {
		number, err := strconv.Atoi(part)
		if err != nil || number < 0 {
			return parsed, false
		}
		parsed[index] = number
	}
	return parsed, true
}

func versionLess(current, latest string) bool {
	currentParts, currentOK := parseVersion(current)
	latestParts, latestOK := parseVersion(latest)
	if !latestOK {
		return false
	}
	if !currentOK {
		return true
	}
	for index := range currentParts {
		if currentParts[index] != latestParts[index] {
			return currentParts[index] < latestParts[index]
		}
	}
	// Local builds are X.Y.Z-dev.DATE.N builds made before release X.Y.Z, so
	// the release supersedes them. A git-describe suffix (X.Y.Z-N-gSHA) marks a
	// build after X.Y.Z and stays current.
	return isDevBuildVersion(current) && !isDevBuildVersion(latest)
}

func isDevBuildVersion(value string) bool {
	_, suffix, found := strings.Cut(strings.TrimSpace(value), "-")
	return found && strings.HasPrefix(suffix, "dev.")
}

func installDesktopRelease(ctx context.Context, client *http.Client, release desktopRelease) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve current application: %w", err)
	}
	targetApp := appBundlePath(executable)
	if targetApp == "" {
		return errors.New("automatic updates require AgentMux.app")
	}
	parent := filepath.Dir(targetApp)
	stageRoot, err := os.MkdirTemp(parent, ".agentmux-update-")
	if err != nil {
		return fmt.Errorf("prepare update beside AgentMux.app: %w", err)
	}
	defer os.RemoveAll(stageRoot)

	archivePath := filepath.Join(stageRoot, "update.zip")
	actualChecksum, err := downloadUpdateFile(ctx, client, release.downloadURL, archivePath, maxDesktopUpdateBytes)
	if err != nil {
		return err
	}
	expectedChecksum, err := downloadUpdateChecksum(ctx, client, release.checksumURL)
	if err != nil {
		return err
	}
	if !strings.EqualFold(actualChecksum, expectedChecksum) {
		return fmt.Errorf("verify update: SHA-256 mismatch (got %s, want %s)", actualChecksum, expectedChecksum)
	}

	extractRoot := filepath.Join(stageRoot, "expanded")
	if err := os.Mkdir(extractRoot, 0o700); err != nil {
		return fmt.Errorf("prepare update extraction: %w", err)
	}
	if output, err := exec.CommandContext(ctx, "/usr/bin/ditto", "-x", "-k", archivePath, extractRoot).CombinedOutput(); err != nil {
		return fmt.Errorf("extract update: %w: %s", err, strings.TrimSpace(string(output)))
	}
	stagedApp, err := findStagedDesktopApp(extractRoot)
	if err != nil {
		return err
	}
	if output, err := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", stagedApp).CombinedOutput(); err != nil {
		return fmt.Errorf("verify update signature: %w: %s", err, strings.TrimSpace(string(output)))
	}

	backupApp := filepath.Join(parent, fmt.Sprintf(".%s.previous-%d", filepath.Base(targetApp), time.Now().Unix()))
	if err := os.Rename(targetApp, backupApp); err != nil {
		return fmt.Errorf("replace AgentMux.app: move current version aside: %w", err)
	}
	if err := os.Rename(stagedApp, targetApp); err != nil {
		_ = os.Rename(backupApp, targetApp)
		return fmt.Errorf("replace AgentMux.app: activate new version: %w", err)
	}
	if err := startDesktopUpdateRelaunch(targetApp, backupApp); err != nil {
		_ = os.Rename(targetApp, stagedApp)
		_ = os.Rename(backupApp, targetApp)
		return err
	}
	return nil
}

func findStagedDesktopApp(extractRoot string) (string, error) {
	for _, bundleName := range []string{"AgentMux.app", "agentmux-desktop.app"} {
		candidate := filepath.Join(extractRoot, bundleName)
		executable := filepath.Join(candidate, "Contents", "MacOS", "AgentMux")
		if info, err := os.Stat(executable); err == nil && info.Mode().IsRegular() {
			return candidate, nil
		}
	}
	return "", errors.New("verify update: archive does not contain a valid AgentMux.app")
}

func downloadUpdateFile(ctx context.Context, client *http.Client, rawURL, destination string, maxBytes int64) (string, error) {
	response, err := updateDownload(ctx, client, rawURL)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.ContentLength > maxBytes {
		return "", errors.New("download update: release asset is too large")
	}
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", fmt.Errorf("download update: create archive: %w", err)
	}
	defer file.Close()
	hash := sha256.New()
	written, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(response.Body, maxBytes+1))
	if err != nil {
		return "", fmt.Errorf("download update: %w", err)
	}
	if written > maxBytes {
		return "", errors.New("download update: release asset is too large")
	}
	if err := file.Close(); err != nil {
		return "", fmt.Errorf("download update: save archive: %w", err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func downloadUpdateChecksum(ctx context.Context, client *http.Client, rawURL string) (string, error) {
	response, err := updateDownload(ctx, client, rawURL)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	scanner := bufio.NewScanner(io.LimitReader(response.Body, 1<<20))
	if !scanner.Scan() {
		return "", errors.New("verify update: checksum file is empty")
	}
	checksum := strings.Fields(scanner.Text())
	if len(checksum) == 0 || len(checksum[0]) != sha256.Size*2 {
		return "", errors.New("verify update: checksum file is invalid")
	}
	if _, err := hex.DecodeString(checksum[0]); err != nil {
		return "", errors.New("verify update: checksum file is invalid")
	}
	return strings.ToLower(checksum[0]), nil
}

func updateDownload(ctx context.Context, client *http.Client, rawURL string) (*http.Response, error) {
	if !strings.HasPrefix(rawURL, "https://") {
		return nil, errors.New("download update: release asset URL must use HTTPS")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("User-Agent", "AgentMux-Desktop-Updater")
	response, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download update: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("download update: release service returned %s", response.Status)
	}
	return response, nil
}

func startDesktopUpdateRelaunch(targetApp, backupApp string) error {
	script := `while /bin/kill -0 "$1" 2>/dev/null; do /bin/sleep 0.2; done
/usr/bin/open -n "$2"
status=$?
if [ "$status" -eq 0 ]; then
  /bin/sleep 8
  /bin/rm -rf -- "$3"
fi
exit "$status"`
	command := exec.Command("/bin/sh", "-c", script, "agentmux-updater", strconv.Itoa(os.Getpid()), targetApp, backupApp)
	command.Stdin = nil
	command.Stdout = nil
	command.Stderr = nil
	if err := command.Start(); err != nil {
		return fmt.Errorf("restart updated AgentMux: %w", err)
	}
	return nil
}
