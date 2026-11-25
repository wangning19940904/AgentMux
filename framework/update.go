package framework

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// UpdateCheck reports whether an installed framework has a newer version.
type UpdateCheck struct {
	Kind            string    `json:"kind"`
	Display         string    `json:"display,omitempty"`
	Installed       bool      `json:"installed"`
	CurrentVersion  string    `json:"current_version,omitempty"`
	LatestVersion   string    `json:"latest_version,omitempty"`
	UpdateAvailable bool      `json:"update_available"`
	CheckedAt       time.Time `json:"checked_at"`
	Error           string    `json:"error,omitempty"`
	// Repairable marks an installed CLI whose version command fails but whose
	// update command can reinstall it in place, such as an npm install that
	// lost its platform binary.
	Repairable bool `json:"repairable,omitempty"`
	// ManagedBy names the application that ships and updates this copy of
	// the CLI (for example "ChatGPT.app"). AgentMux cannot update it.
	ManagedBy string `json:"managed_by,omitempty"`
}

// CheckUpdate compares an installed framework with its catalog-owned latest
// version source. It never mutates the installation.
func CheckUpdate(ctx context.Context, kind string) UpdateCheck {
	return CheckUpdateWithSettings(ctx, kind, InstallSettings{})
}

// CheckUpdateWithSettings is CheckUpdate reading the latest version from the
// registry the machine's install settings select. Successful latest-version
// lookups are cached briefly because the Console checks every installed
// framework on every machine each time the frameworks page opens.
func CheckUpdateWithSettings(ctx context.Context, kind string, settings InstallSettings) UpdateCheck {
	res, _ := checkUpdate(ctx, kind, settings, false)
	return res
}

// checkUpdate is CheckUpdateWithSettings that also reports, separately, an
// error that came only from the latest-version lookup. The installation was
// then detected and its current version is known, so an explicit update can
// still run. fresh bypasses the latest-version cache.
func checkUpdate(ctx context.Context, kind string, settings InstallSettings, fresh bool) (UpdateCheck, error) {
	kind = strings.TrimSpace(kind)
	res := UpdateCheck{Kind: kind, CheckedAt: time.Now()}
	spec, ok := Lookup(kind)
	if !ok {
		res.Error = fmt.Sprintf("unknown framework %q", kind)
		return res, nil
	}
	res.Display = spec.Display
	if !spec.Supported || !spec.UpdateSupported {
		res.Error = fmt.Sprintf("framework %q does not support update checks", kind)
		return res, nil
	}

	pre := DetectPrereqs()
	status := Detect(spec, pre)
	res.Installed = status.Installed
	if !status.Installed {
		res.Error = fmt.Sprintf("framework %q is not installed", kind)
		return res, nil
	}
	current := normalizeSDKVersion(status.Version)
	if current == "" {
		res.Error = unrunnableCLIError(spec, status)
		res.Repairable = cliRepairable(spec)
		return res, nil
	}
	res.CurrentVersion = current
	if inst, found := installedCLI(spec); found && inst.Method == cliInstallAppBundle {
		res.ManagedBy = appBundleName(inst)
	}

	latest, err := cachedLatestFrameworkVersion(ctx, spec, pre, settings, fresh)
	if err != nil {
		res.Error = fmt.Sprintf("check update failed: %v", err)
		return res, err
	}
	res.LatestVersion = latest
	res.UpdateAvailable = frameworkUpdateAvailable(spec, latest, current)
	return res, nil
}

// unrunnableCLIError explains an installed CLI whose version command fails,
// such as a link left pointing at a binary that is gone. It names the
// executable that ran, since another copy earlier on PATH can hide the one an
// update just replaced, and quotes the line of the output that states the
// cause.
func unrunnableCLIError(spec Spec, status Status) string {
	if status.Version != "" {
		return fmt.Sprintf("could not parse installed version from %q", status.Version)
	}
	command := strings.TrimSpace(spec.Bin + " " + strings.Join(versionArgs(spec), " "))
	subject := spec.Display + " is installed"
	if status.Path != "" {
		subject = fmt.Sprintf("%s is installed at %s", spec.Display, status.Path)
	}
	if reason := failureReason(status.Detail); reason != "" {
		return fmt.Sprintf("%s but `%s` fails: %s", subject, command, reason)
	}
	return fmt.Sprintf("%s but `%s` printed no version", subject, command)
}

func versionArgs(spec Spec) []string {
	if len(spec.VersionArgs) == 0 {
		return []string{"--version"}
	}
	return spec.VersionArgs
}

var (
	// nodeVersionFooterRE matches the line Node prints after an uncaught
	// exception, such as "Node.js v24.13.0". It says nothing about the cause.
	nodeVersionFooterRE = regexp.MustCompile(`^Node\.js v\d+(\.\d+)*$`)
	// stackFrameRE matches a Node stack frame ("at fn (file:1:2)").
	stackFrameRE = regexp.MustCompile(`^at \S`)
	// errorLineRE matches the line naming an exception, as Node and Python
	// print it: "Error: ...", "TypeError [ERR_X]: ...", "ModuleNotFoundError: ...".
	errorLineRE = regexp.MustCompile(`^([A-Za-z_$][\w$.]*)?(Error|Exception)( \[[A-Z0-9_]+\])?: \S`)
)

// failureReason picks the line of a failed command's output that states the
// cause. An exception line wins: Python prints it last, but Node prints it
// above the stack trace and then its own version. Otherwise it is the last
// line, where shells put the cause, skipping Node's footer and stack frames.
func failureReason(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	reason := ""
	for index := len(lines) - 1; index >= 0; index-- {
		line := strings.TrimSpace(lines[index])
		if errorLineRE.MatchString(line) {
			reason = line
			break
		}
		if reason == "" && line != "" && !nodeVersionFooterRE.MatchString(line) && !stackFrameRE.MatchString(line) {
			reason = line
		}
	}
	if len(reason) > 300 {
		reason = reason[:300] + "…"
	}
	return reason
}

func frameworkUpdateAvailable(spec Spec, latest, current string) bool {
	if spec.ExactLatest {
		// Self-updating native CLIs may use date+build identifiers whose hash
		// suffix has no semantic ordering. The official endpoint is the source of
		// truth, so any different build identifier is an available update.
		return latest != current
	}
	return sdkVersionGreater(latest, current)
}

// latestVersionCacheTTL bounds how long a successful latest-version lookup is
// reused. Failures are never cached so a transient registry error does not
// stick.
const latestVersionCacheTTL = 10 * time.Minute

type latestVersionCacheEntry struct {
	version  string
	storedAt time.Time
}

var (
	latestVersionCache = struct {
		sync.Mutex
		entries map[string]latestVersionCacheEntry
	}{entries: map[string]latestVersionCacheEntry{}}
	// latestVersionLookups collapses concurrent identical lookups, such as a
	// page checking several machines that forward to the same daemon.
	latestVersionLookups singleflight.Group
	latestVersionNow     = time.Now
)

// latestVersionCacheKey covers every input that can change the answer: the
// framework, its official endpoint, the registries the settings select, and
// the npm whose configuration `npm view` would read.
func latestVersionCacheKey(spec Spec, pre Prereqs, settings InstallSettings) string {
	return strings.Join([]string{
		spec.Kind, spec.LatestURL, settings.override(spec.Kind).Registry,
		latestVersionRegistry(spec, settings), pre.NPMPath,
	}, "\x00")
}

func cachedLatestFrameworkVersion(ctx context.Context, spec Spec, pre Prereqs, settings InstallSettings, fresh bool) (string, error) {
	key := latestVersionCacheKey(spec, pre, settings)
	if !fresh {
		latestVersionCache.Lock()
		entry, ok := latestVersionCache.entries[key]
		latestVersionCache.Unlock()
		if ok && latestVersionNow().Sub(entry.storedAt) < latestVersionCacheTTL {
			return entry.version, nil
		}
	}
	value, err, _ := latestVersionLookups.Do(key, func() (any, error) {
		latest, err := latestFrameworkVersion(ctx, spec, pre, settings)
		if err != nil {
			return "", err
		}
		latest = normalizeSDKVersion(latest)
		if latest == "" {
			return "", fmt.Errorf("registry did not return a latest version")
		}
		latestVersionCache.Lock()
		latestVersionCache.entries[key] = latestVersionCacheEntry{version: latest, storedAt: latestVersionNow()}
		latestVersionCache.Unlock()
		return latest, nil
	})
	if err != nil {
		return "", err
	}
	return value.(string), nil
}

// forgetLatestVersions drops cached latest versions for one framework.
func forgetLatestVersions(kind string) {
	prefix := kind + "\x00"
	latestVersionCache.Lock()
	defer latestVersionCache.Unlock()
	for key := range latestVersionCache.entries {
		if strings.HasPrefix(key, prefix) {
			delete(latestVersionCache.entries, key)
		}
	}
}

func latestFrameworkVersion(ctx context.Context, spec Spec, pre Prereqs, settings InstallSettings) (string, error) {
	switch spec.KindType {
	case KindSDK:
		return "", fmt.Errorf("SDK does not have a runnable adapter")
	case KindCLI:
		// A framework-specific registry is what its npm commands install from,
		// so it also decides the latest version. Otherwise the catalog's
		// official endpoint wins over the machine default.
		frameworkRegistry := settings.override(spec.Kind).Registry
		if spec.LatestURL != "" && (frameworkRegistry == "" || spec.NPMPackage == "") {
			version, err := officialCLIVersion(ctx, spec.LatestURL)
			if err == nil || spec.NPMPackage == "" || !pre.NPM || ctx.Err() != nil {
				return version, err
			}
			// The official endpoint can be unreachable while npm still works,
			// for example behind a proxy or mirror configured only in .npmrc.
			// npm resolves the same package, so ask it before giving up.
			npmVersion, npmErr := npmPackageVersion(ctx, spec.NPMPackage, latestVersionRegistry(spec, settings))
			if npmErr == nil && normalizeSDKVersion(npmVersion) != "" {
				return npmVersion, nil
			}
			if npmErr == nil {
				npmErr = fmt.Errorf("no recognizable version")
			}
			return "", fmt.Errorf("%v (npm view fallback: %v)", err, npmErr)
		}
		if spec.NPMPackage != "" {
			if !pre.NPM {
				return "", fmt.Errorf("npm not found on PATH; install Node.js first")
			}
			return npmPackageVersion(ctx, spec.NPMPackage, latestVersionRegistry(spec, settings))
		}
	}
	return "", fmt.Errorf("no latest-version source configured")
}

func npmPackageVersion(ctx context.Context, pkg, registry string) (string, error) {
	runCtx := ctx
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	args := []string{"view", pkg, "version", "--silent"}
	if registry != "" {
		args = append(args, "--registry="+registry)
	}
	cmd := frameworkCommandContext(runCtx, "npm", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(out))
		if detail != "" {
			return "", fmt.Errorf("%w: %s", err, detail)
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// latestVersionRetryDelays are the waits before each retry of an official
// latest-version request. Registries and corporate proxies occasionally drop
// a connection (surfacing as EOF or a reset) or answer 5xx under load.
var latestVersionRetryDelays = []time.Duration{500 * time.Millisecond, 1500 * time.Millisecond}

func officialCLIVersion(ctx context.Context, url string) (string, error) {
	runCtx := ctx
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	var lastErr error
	for attempt := 0; ; attempt++ {
		version, retryable, err := fetchOfficialCLIVersion(runCtx, url)
		if err == nil {
			return version, nil
		}
		lastErr = err
		if !retryable || attempt >= len(latestVersionRetryDelays) || runCtx.Err() != nil {
			break
		}
		timer := time.NewTimer(latestVersionRetryDelays[attempt])
		select {
		case <-runCtx.Done():
			timer.Stop()
			return "", lastErr
		case <-timer.C:
		}
	}
	return "", lastErr
}

// fetchOfficialCLIVersion makes one request. retryable reports a transport
// failure or a server-side status that a later attempt may not repeat.
func fetchOfficialCLIVersion(ctx context.Context, url string) (string, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", false, err
	}
	// http.DefaultClient honours HTTP(S)_PROXY/NO_PROXY, which the daemon
	// imports from the login shell at startup.
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", ctx.Err() == nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		retryable := resp.StatusCode >= http.StatusInternalServerError || resp.StatusCode == http.StatusTooManyRequests
		return "", retryable, fmt.Errorf("latest-version endpoint returned %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", ctx.Err() == nil, err
	}
	version := officialVersionFromBody(body)
	if version == "" {
		return "", false, fmt.Errorf("latest-version endpoint returned no recognizable version")
	}
	return version, false, nil
}

func officialVersionFromBody(body []byte) string {
	var payload struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(body, &payload) == nil {
		if version := normalizeSDKVersion(payload.Version); version != "" {
			return version
		}
	}
	return cursorInstallerVersion(string(body))
}

var cursorInstallerVersionRE = regexp.MustCompile(`(?:/lab/|versions/)(\d{4}\.\d{2}\.\d{2}-[0-9A-Za-z]+)(?:/|\b)`)

func cursorInstallerVersion(raw string) string {
	match := cursorInstallerVersionRE.FindStringSubmatch(raw)
	if len(match) != 2 {
		return ""
	}
	return match[1]
}

var sdkVersionRE = regexp.MustCompile(`\d+(?:\.\d+){0,3}(?:[-+][0-9A-Za-z.-]+)?`)

func normalizeSDKVersion(raw string) string {
	matches := sdkVersionRE.FindAllString(strings.TrimSpace(raw), -1)
	for i := len(matches) - 1; i >= 0; i-- {
		// Framework and npm versions are dotted. Ignoring standalone numbers
		// prevents a harmless warning such as "os error 2" from becoming v2.
		if strings.Contains(matches[i], ".") {
			return matches[i]
		}
	}
	return ""
}

func sdkVersionGreater(candidate, current string) bool {
	candidateParts, ok := sdkNumericVersionParts(candidate)
	if !ok {
		return false
	}
	currentParts, ok := sdkNumericVersionParts(current)
	if !ok {
		return false
	}
	for i := range candidateParts {
		if candidateParts[i] > currentParts[i] {
			return true
		}
		if candidateParts[i] < currentParts[i] {
			return false
		}
	}
	candidatePre := sdkPrerelease(candidate)
	currentPre := sdkPrerelease(current)
	if candidatePre == currentPre {
		return false
	}
	if candidatePre == "" {
		return currentPre != ""
	}
	if currentPre == "" {
		return false
	}
	return compareSDKPrerelease(candidatePre, currentPre) > 0
}

func sdkPrerelease(version string) string {
	withoutBuild := strings.SplitN(strings.TrimSpace(version), "+", 2)[0]
	parts := strings.SplitN(withoutBuild, "-", 2)
	if len(parts) != 2 {
		return ""
	}
	return parts[1]
}

func compareSDKPrerelease(candidate, current string) int {
	candidateParts := strings.Split(candidate, ".")
	currentParts := strings.Split(current, ".")
	for i := 0; i < len(candidateParts) && i < len(currentParts); i++ {
		if candidateParts[i] == currentParts[i] {
			continue
		}
		candidateNumber, candidateErr := strconv.Atoi(candidateParts[i])
		currentNumber, currentErr := strconv.Atoi(currentParts[i])
		switch {
		case candidateErr == nil && currentErr == nil:
			if candidateNumber > currentNumber {
				return 1
			}
			return -1
		case candidateErr == nil:
			return -1
		case currentErr == nil:
			return 1
		case candidateParts[i] > currentParts[i]:
			return 1
		default:
			return -1
		}
	}
	if len(candidateParts) > len(currentParts) {
		return 1
	}
	if len(candidateParts) < len(currentParts) {
		return -1
	}
	return 0
}

func sdkNumericVersionParts(version string) ([4]int, bool) {
	var parts [4]int
	base := strings.SplitN(strings.SplitN(strings.TrimSpace(version), "-", 2)[0], "+", 2)[0]
	if base == "" {
		return parts, false
	}
	for i, raw := range strings.Split(base, ".") {
		if i >= len(parts) || raw == "" {
			return parts, false
		}
		value, err := strconv.Atoi(raw)
		if err != nil {
			return parts, false
		}
		parts[i] = value
	}
	return parts, true
}
