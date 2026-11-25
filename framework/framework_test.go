package framework

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestCatalogHasKnownFrameworks(t *testing.T) {
	want := map[string]KindType{
		"claudecode":  KindCLI,
		"traecli":     KindCLI,
		"doubao":      KindCLI,
		"antigravity": KindCLI,
		"deepagents":  KindSDK,
	}
	for kind, kt := range want {
		spec, ok := Lookup(kind)
		if !ok {
			t.Fatalf("catalog missing %q", kind)
		}
		if spec.KindType != kt {
			t.Fatalf("%q kind_type = %q, want %q", kind, spec.KindType, kt)
		}
	}
	for _, removed := range []string{"claude-agent-sdk", "openai-agents"} {
		if _, ok := Lookup(removed); ok {
			t.Fatalf("removed Node SDK %q is still catalogued", removed)
		}
	}
}

func TestCatalogIncludesCompactDisplayMetadata(t *testing.T) {
	for _, spec := range Catalog() {
		if strings.TrimSpace(spec.Company) == "" {
			t.Errorf("framework %q has no company metadata", spec.Kind)
		}
	}
	codex, ok := Lookup("codex")
	if !ok || codex.Company != "OpenAI" || !codex.UninstallSupported {
		t.Fatalf("Codex metadata = %+v", codex)
	}
}

func TestCatalogOmitsHiddenFrameworks(t *testing.T) {
	visible := map[string]bool{}
	for _, spec := range Catalog() {
		visible[spec.Kind] = true
	}
	for _, kind := range []string{"iflow", "kimi"} {
		if visible[kind] {
			t.Fatalf("hidden framework %q is present in the public catalog", kind)
		}
		spec, ok := Lookup(kind)
		if !ok || !spec.Hidden {
			t.Fatalf("hidden framework %q is unavailable for persisted configuration compatibility", kind)
		}
	}
}

func TestTraeCatalogIsInternalAndPlatformLimited(t *testing.T) {
	spec, ok := Lookup("traecli")
	if !ok || !spec.InternalOnly || !spec.InstallSupported || !spec.UpdateSupported || spec.Bin != "traecli" {
		t.Fatalf("TRAE spec = %+v", spec)
	}
	if !installPlatformSupported(spec, "darwin") || !installPlatformSupported(spec, "linux") || installPlatformSupported(spec, "windows") {
		t.Fatalf("TRAE install platforms = %v", spec.InstallPlatforms)
	}
	if got := strings.Join(spec.UpdateCommand, " "); got != "traecli update" {
		t.Fatalf("TRAE update command = %q", got)
	}
}

func TestAntigravityInstallsWithOfficialScriptAndSelfUpdates(t *testing.T) {
	spec, ok := Lookup("antigravity")
	if !ok || spec.Bin != "agy" || !spec.Supported || !spec.InstallSupported {
		t.Fatalf("antigravity = %+v", spec)
	}
	if got := strings.Join(spec.InstallCommand, " "); !strings.Contains(got, "https://antigravity.google/cli/install.sh") {
		t.Fatalf("install command = %q", got)
	}
	// agy updates itself as it runs and has no documented update or uninstall
	// command, so AgentMux must not offer one.
	if spec.UpdateSupported || spec.UninstallSupported || len(spec.UpdateCommand) > 0 {
		t.Fatalf("antigravity must leave updates to agy: %+v", spec)
	}
}

func TestTraeInstallRequiresInternalAcknowledgement(t *testing.T) {
	res := InstallWithProgressOptions(context.Background(), "traecli", InstallOptions{}, nil)
	if res.OK || !strings.Contains(res.Error, "explicit acknowledgement") {
		t.Fatalf("install result = %+v", res)
	}
}

func TestUninstallNPMFrameworkPreservesCatalogOwnedCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	home := t.TempDir()
	bin := t.TempDir()
	codexPath := filepath.Join(bin, "codex")
	writeFrameworkExecutable(t, codexPath, "#!/bin/sh\necho 'codex-cli 0.151.0'\n")
	writeFrameworkExecutable(t, filepath.Join(bin, "npm"), "#!/bin/sh\n/bin/rm -f \""+codexPath+"\"\n")
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)
	t.Setenv("NVM_DIR", filepath.Join(home, ".nvm-missing"))
	t.Setenv("PNPM_HOME", filepath.Join(home, ".pnpm-missing"))

	res := UninstallWithProgress(context.Background(), "codex", nil)
	if !res.OK || res.Command != "npm uninstall -g @openai/codex" || res.Error != "" {
		t.Fatalf("uninstall result = %+v", res)
	}
	if IsInstalled("codex") {
		t.Fatal("Codex remained installed after uninstall")
	}
}

func TestUninstallRejectsFrameworkWithoutSafeCommand(t *testing.T) {
	res := UninstallWithProgress(context.Background(), "cursor", nil)
	if res.OK || !strings.Contains(res.Error, "does not support automatic uninstall") {
		t.Fatalf("uninstall result = %+v", res)
	}
}

func TestLookupUnknownReturnsFalse(t *testing.T) {
	if _, ok := Lookup("does-not-exist"); ok {
		t.Fatal("expected unknown framework lookup to fail")
	}
}

func TestDetectCLIUsesLookPath(t *testing.T) {
	// A CLI whose binary is almost certainly not present must report as not
	// installed rather than erroring.
	spec := Spec{Kind: "fake-cli", KindType: KindCLI, Bin: "definitely-not-a-real-binary-xyz"}
	st := Detect(spec, DetectPrereqs())
	if st.Installed {
		t.Fatal("expected fake CLI to be not installed")
	}
}

func TestIsInstalledCLIOnlyChecksExecutableAvailability(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	home := t.TempDir()
	bin := t.TempDir()
	writeFrameworkExecutable(t, filepath.Join(bin, "codex"), "#!/bin/sh\nexit 9\n")
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)
	t.Setenv("NVM_DIR", filepath.Join(home, ".nvm-missing"))
	t.Setenv("PNPM_HOME", filepath.Join(home, ".pnpm-missing"))

	if !IsInstalled("codex") {
		t.Fatal("executable Codex runtime was reported as not installed")
	}
	if IsInstalled("claudecode") {
		t.Fatal("missing Claude Code runtime was reported as installed")
	}
	if IsInstalled("does-not-exist") {
		t.Fatal("unknown runtime was reported as installed")
	}
}

func TestDetectCLIReadsNormalizedVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	bin := t.TempDir()
	writeFrameworkExecutable(t, filepath.Join(bin, "claude"), "#!/bin/sh\necho '2.1.211 (Claude Code)'\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	spec, ok := Lookup("claudecode")
	if !ok {
		t.Fatal("claudecode missing from catalog")
	}
	st := Detect(spec, DetectPrereqs())
	if !st.Installed || st.Version != "2.1.211" || st.Detail != "" {
		t.Fatalf("status = %+v", st)
	}
}

func TestClassifyFrameworkAuth(t *testing.T) {
	tests := []struct {
		kind   string
		output string
		err    error
		want   AuthState
	}{
		{"claudecode", `{"loggedIn":true,"email":"must-not-leak@example.test"}`, nil, AuthStateAuthenticated},
		{"claudecode", `{"loggedIn":false}`, nil, AuthStateUnauthenticated},
		{"codex", "Not logged in", os.ErrNotExist, AuthStateUnauthenticated},
		{"cursor", "Authenticated", nil, AuthStateAuthenticated},
		{"cursor", "unrecognized output", nil, AuthStateUnknown},
		{"doubao", "用户 ID：123456\n设备 ID：789\n", nil, AuthStateAuthenticated},
		{"doubao", "当前未登录，请运行 `doubao login` 登录\n", errors.New("exit status 1"), AuthStateUnauthenticated},
		{"doubao", "登录状态已失效。请运行 `doubao login` 后重试。", nil, AuthStateUnauthenticated},
		{"doubao", "检测到保存的会话，但尚未进行在线验证；当前无法确认登录状态。", nil, AuthStateUnknown},
		{"doubao", "用户 ID：123456", errors.New("exit status 1"), AuthStateUnknown},
	}
	for _, test := range tests {
		if got := classifyFrameworkAuth(test.kind, []byte(test.output), test.err); got != test.want {
			t.Errorf("classifyFrameworkAuth(%s, %q) = %q, want %q", test.kind, test.output, got, test.want)
		}
	}
}

func TestCheckTraeAuthUsesNativeStatus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	bin := t.TempDir()
	t.Setenv("TRAE_HOME", t.TempDir())
	writeFrameworkExecutable(t, filepath.Join(bin, "traecli"), `#!/bin/sh
if [ "$1" = "login" ] && [ "$2" = "status" ]; then
  echo 'Logged in using Trae'
  exit 0
fi
exit 2
`)
	t.Setenv("PATH", bin)
	status := CheckAuth(context.Background(), "traecli")
	if status.State != AuthStateAuthenticated || !status.LoginSupported {
		t.Fatalf("TRAE auth = %+v", status)
	}
}

func TestCheckDoubaoAuthReadsNativeStatus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	bin := t.TempDir()
	writeFrameworkExecutable(t, filepath.Join(bin, "doubao"), `#!/bin/sh
if [ "$1" = "auth" ] && [ "$2" = "status" ]; then
  printf '用户 ID：4242\n设备 ID：99\n'
  exit 0
fi
exit 2
`)
	t.Setenv("PATH", bin)
	status := CheckAuth(context.Background(), "doubao")
	if status.State != AuthStateAuthenticated || status.LoginSupported || !status.LogoutSupported {
		t.Fatalf("Doubao auth = %+v", status)
	}
	if status.Account == nil || status.Account.UserID != "4242" {
		t.Fatalf("Doubao account = %+v", status.Account)
	}
}

func TestFrameworkLogoutUsesNativeCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	bin := t.TempDir()
	state := filepath.Join(t.TempDir(), "authenticated")
	if err := os.WriteFile(state, []byte("ready"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeFrameworkExecutable(t, filepath.Join(bin, "cursor-agent"), `#!/bin/sh
if [ "$1" = "status" ]; then
  if [ -f "`+state+`" ]; then echo 'Authenticated'; else echo 'Not logged in'; fi
  exit 0
fi
if [ "$1" = "logout" ]; then
  rm -f "`+state+`"
  exit 0
fi
exit 2
`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/bin:/usr/bin")
	t.Setenv("CURSOR_API_KEY", "")
	before := CheckAuth(context.Background(), "cursor")
	if before.State != AuthStateAuthenticated || !before.LogoutSupported {
		t.Fatalf("auth before logout = %+v", before)
	}
	after, err := Logout(context.Background(), "cursor")
	if err != nil {
		t.Fatal(err)
	}
	if after.State != AuthStateUnauthenticated {
		t.Fatalf("auth after logout = %+v", after)
	}
}

func TestFrameworkLoginProcessLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	home := t.TempDir()
	bin := t.TempDir()
	state := t.TempDir()
	writeFrameworkExecutable(t, filepath.Join(bin, "claude"), `#!/bin/sh
if [ "$1 $2 $3" = "auth status --json" ]; then
  if [ -f "`+filepath.Join(state, "authenticated")+`" ]; then echo '{"loggedIn":true}'; else echo '{"loggedIn":false}'; fi
  exit 0
fi
if [ "$1 $2" = "auth login" ]; then
  echo 'Visit https://claude.example.test/oauth'
  printf 'Code: \033[94mABCD-EFGH\033[0m\n'
  read code
  [ "$code" = "returned-code" ] || exit 3
  : > "`+filepath.Join(state, "authenticated")+`"
  exit 0
fi
exit 2
`)
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)
	t.Setenv("NVM_DIR", filepath.Join(home, ".nvm-missing"))
	t.Setenv("PNPM_HOME", filepath.Join(home, ".pnpm-missing"))
	t.Setenv("ANTHROPIC_API_KEY", "")

	result, err := StartLogin("claudecode")
	if err != nil {
		t.Fatal(err)
	}
	if !result.InputRequired || result.LoginURL != "https://claude.example.test/oauth" || result.VerificationCode != "ABCD-EFGH" {
		t.Fatalf("login result = %+v", result)
	}
	if err := CompleteLogin(result.SessionID, "returned-code"); err != nil {
		t.Fatal(err)
	}
	session, ok := frameworkLoginSessions.Get(result.SessionID)
	if !ok {
		t.Fatal("login session disappeared before completion")
	}
	select {
	case <-session.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("login session did not reach a terminal state")
	}
	if status := GetLoginSession(result.SessionID); status.State != "succeeded" || status.Error != "" {
		t.Fatalf("completed login session = %+v", status)
	}
}

func TestNormalizeSDKVersionIgnoresWarningNumbers(t *testing.T) {
	raw := "WARNING: could not inspect cwd (os error 2)\ncodex-cli 0.145.0\n"
	if got := normalizeSDKVersion(raw); got != "0.145.0" {
		t.Fatalf("normalized version = %q, want 0.145.0", got)
	}
	if got := normalizeSDKVersion("failed after 30 seconds with error 2"); got != "" {
		t.Fatalf("warning-only output normalized to %q", got)
	}
}

func TestFrameworkCommandsSurviveDeletedDaemonWorkingDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("deleted working directory test")
	}
	originalDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFrameworkExecutable(t, filepath.Join(bin, "codex"), "#!/bin/sh\npwd >/dev/null || exit 7\necho 'codex-cli 0.145.0'\n")
	writeFrameworkExecutable(t, filepath.Join(bin, "npm"), "#!/bin/sh\npwd >/dev/null || exit 7\necho '0.146.0'\n")
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)

	staleDir, err := os.MkdirTemp("", "agentmux-deleted-cwd-")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(staleDir); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chdir(originalDir); err != nil {
			t.Errorf("restore working directory: %v", err)
		}
	}()
	if err := os.Remove(staleDir); err != nil {
		t.Fatal(err)
	}

	status := Detect(Spec{Kind: "codex", KindType: KindCLI, Bin: "codex"}, Prereqs{})
	if !status.Installed || status.Version != "0.145.0" || status.Detail != "" {
		t.Fatalf("status from deleted daemon cwd = %+v", status)
	}
	latest, err := npmPackageVersion(context.Background(), "@openai/codex", "")
	if err != nil || latest != "0.146.0" {
		t.Fatalf("npm version from deleted daemon cwd = %q, err = %v", latest, err)
	}
}

func TestInstallRejectsUnknown(t *testing.T) {
	res := InstallWithProgressOptions(context.Background(), "not-a-framework", InstallOptions{}, nil)
	if res.OK || !strings.Contains(res.Error, "unknown framework") {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestInstallCLIUsesCatalogNPMCommandAndVerifiesBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	bin := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	npmScript := "#!/bin/sh\n" +
		"case \" $* \" in *' install -g @google/gemini-cli@latest '*) ;; *) exit 2 ;; esac\n" +
		"cat > '" + filepath.Join(bin, "gemini") + "' <<'EOS'\n" +
		"#!/bin/sh\necho 'gemini 1.2.3'\nEOS\n" +
		"chmod +x '" + filepath.Join(bin, "gemini") + "'\n" +
		"echo installed\n"
	writeFrameworkExecutable(t, filepath.Join(bin, "npm"), npmScript)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	var phases []string
	res := InstallWithProgressOptions(context.Background(), "gemini", InstallOptions{}, func(phase, _ string, _ int) {
		phases = append(phases, phase)
	})
	if !res.OK || res.Error != "" || res.Version != "1.2.3" || res.Command != "npm install -g @google/gemini-cli@latest" {
		t.Fatalf("install result = %+v", res)
	}
	if got := strings.Join(phases, ","); got != "preparing,preparing,installing,verifying" {
		t.Fatalf("progress phases = %q", got)
	}
}

func TestDetectCLIFindsUserLocalBinaryAndRefreshesPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix user-local binary test")
	}
	home := t.TempDir()
	localBin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFrameworkExecutable(t, filepath.Join(localBin, "cursor-agent"), "#!/bin/sh\necho '2026.07.16-899851b'\n")
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())

	spec, ok := Lookup("cursor")
	if !ok {
		t.Fatal("cursor missing from catalog")
	}
	status := Detect(spec, DetectPrereqs())
	if !status.Installed || status.Version != "2026.07.16-899851b" {
		t.Fatalf("status = %+v", status)
	}
	if _, err := exec.LookPath("cursor-agent"); err != nil {
		t.Fatalf("user-local bin was not added to PATH: %v", err)
	}
}

func TestDetectCLIsAndPrereqsFromNVMForBackgroundService(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix nvm layout test")
	}
	home := t.TempDir()
	nvmBin := filepath.Join(home, ".nvm", "versions", "node", "v24.13.0", "bin")
	if err := os.MkdirAll(nvmBin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFrameworkExecutable(t, filepath.Join(nvmBin, "node"), "#!/bin/sh\necho 'v24.13.0'\n")
	writeFrameworkExecutable(t, filepath.Join(nvmBin, "npm"), "#!/bin/sh\necho '11.6.2'\n")
	writeFrameworkExecutable(t, filepath.Join(nvmBin, "claude"), "#!/bin/sh\necho '2.1.211 (Claude Code)'\n")
	writeFrameworkExecutable(t, filepath.Join(nvmBin, "codex"), "#!/bin/sh\necho 'codex-cli 0.144.1'\n")
	t.Setenv("HOME", home)
	t.Setenv("NVM_DIR", "")
	t.Setenv("PNPM_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("PATH", t.TempDir())

	pre := DetectPrereqs()
	if !pre.Node || !pre.NPM || pre.NodePth != filepath.Join(nvmBin, "node") || pre.NPMPath != filepath.Join(nvmBin, "npm") {
		t.Fatalf("prereqs = %+v", pre)
	}
	for _, bin := range []string{"claude", "codex"} {
		if path, err := exec.LookPath(bin); err != nil || path != filepath.Join(nvmBin, bin) {
			t.Fatalf("startup PATH did not expose %s: path=%q err=%v", bin, path, err)
		}
	}
	for kind, version := range map[string]string{"claudecode": "2.1.211", "codex": "0.144.1"} {
		spec, ok := Lookup(kind)
		if !ok {
			t.Fatalf("%s missing from catalog", kind)
		}
		status := Detect(spec, pre)
		if !status.Installed || status.Version != version {
			t.Fatalf("%s status = %+v", kind, status)
		}
	}
}

func TestUpdateCodexConfiguresPNPMHomeForBackgroundService(t *testing.T) {
	mockFrameworkLatestVersion(t, "codex", "0.146.0")
	if runtime.GOOS == "windows" {
		t.Skip("shell script and pnpm layout test")
	}
	home := t.TempDir()
	localBin := filepath.Join(home, ".local", "bin")
	pnpmHome := filepath.Join(home, ".local", "share", "pnpm")
	for _, dir := range []string{localBin, pnpmHome} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	versionFile := filepath.Join(home, "codex-version")
	if err := os.WriteFile(versionFile, []byte("0.145.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeFrameworkExecutable(t, filepath.Join(pnpmHome, "codex"), "#!/bin/sh\n"+
		"if [ \"$1\" = \"update\" ]; then\n"+
		"  if [ \"$PNPM_HOME\" != '"+pnpmHome+"' ]; then echo 'PNPM_HOME missing' >&2; exit 8; fi\n"+
		"  echo '0.146.0' > '"+versionFile+"'\n"+
		"  echo updated\n"+
		"  exit 0\n"+
		"fi\n"+
		"read version < '"+versionFile+"'\n"+
		"printf '%s\\n' \"$version\"\n")
	writeFrameworkExecutable(t, filepath.Join(localBin, "npm"), "#!/bin/sh\nif [ \"$1\" = \"view\" ]; then echo '0.146.0'; exit 0; fi\nexit 1\n")
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("PNPM_HOME", "")
	t.Setenv("PATH", t.TempDir())

	res := UpdateWithProgress(context.Background(), "codex", nil)
	if !res.OK || res.Error != "" || res.Version != "0.146.0" || res.Command != "codex update" {
		t.Fatalf("update result = %+v", res)
	}
	if got := os.Getenv("PNPM_HOME"); got != pnpmHome {
		t.Fatalf("PNPM_HOME = %q, want %q", got, pnpmHome)
	}
}

func TestInstallRejectsUnsupportedFramework(t *testing.T) {
	// deepagents is catalogued but not supported for automatic install.
	res := InstallWithProgressOptions(context.Background(), "deepagents", InstallOptions{}, nil)
	if res.OK {
		t.Fatalf("expected deepagents install to be refused, got: %+v", res)
	}
	if !strings.Contains(res.Error, "not yet supported") && !strings.Contains(res.Error, "runtime") {
		t.Fatalf("unexpected deepagents error: %q", res.Error)
	}
}

func TestCheckUpdateDetectsNewerCLIVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	// No npm: an app started from Finder may not see it, and Claude Code's
	// native install does not need it, so the check reads the registry.
	mockFrameworkLatestVersion(t, "claudecode", "2.1.211")
	bin := t.TempDir()
	writeFrameworkExecutable(t, filepath.Join(bin, "claude"), "#!/bin/sh\necho 'claude 2.1.210'\n")
	t.Setenv("PATH", bin)

	res := CheckUpdate(context.Background(), "claudecode")
	if res.Error != "" || !res.Installed || !res.UpdateAvailable || res.CurrentVersion != "2.1.210" || res.LatestVersion != "2.1.211" {
		t.Fatalf("check result = %+v", res)
	}
}

func TestUpdateRunsCataloguedCLICommandAndVerifiesVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	mockFrameworkLatestVersion(t, "claudecode", "2.1.211")
	bin := t.TempDir()
	versionFile := filepath.Join(bin, "claude-version")
	if err := os.WriteFile(versionFile, []byte("2.1.210\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	claudeScript := "#!/bin/sh\n" +
		"if [ \"$1\" = \"update\" ]; then echo '2.1.211' > '" + versionFile + "'; echo updated; exit 0; fi\n" +
		"cat '" + versionFile + "'\n"
	writeFrameworkExecutable(t, filepath.Join(bin, "claude"), claudeScript)
	writeFrameworkExecutable(t, filepath.Join(bin, "npm"), "#!/bin/sh\nif [ \"$1\" = \"view\" ]; then echo '2.1.211'; exit 0; fi\nexit 1\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	res := UpdateWithProgress(context.Background(), "claudecode", nil)
	if !res.OK || res.Error != "" || res.Action != "update" || res.Command != "claude update" || res.Version != "2.1.211" {
		t.Fatalf("update result = %+v", res)
	}
}

// A package manager can exit non-zero after the upgrade itself succeeded, as
// Homebrew does when it cannot generate shell completions for the new binary.
// The installed version decides, and the exit status becomes a warning.
func TestUpdateThatExitsNonZeroAfterUpgradingSucceedsWithWarning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	for _, tc := range []struct {
		name    string
		bumps   bool
		wantOK  bool
		version string
	}{
		{name: "upgraded", bumps: true, wantOK: true, version: "2.1.211"},
		{name: "not upgraded", bumps: false, wantOK: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mockFrameworkLatestVersion(t, "claudecode", "2.1.211")
			bin := t.TempDir()
			versionFile := filepath.Join(bin, "claude-version")
			if err := os.WriteFile(versionFile, []byte("2.1.210\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			bump := ""
			if tc.bumps {
				bump = "echo '2.1.211' > '" + versionFile + "'; "
			}
			claudeScript := "#!/bin/sh\n" +
				"if [ \"$1\" = \"update\" ]; then " + bump + "echo 'upgrading'; echo 'completions failed' >&2; exit 1; fi\n" +
				"cat '" + versionFile + "'\n"
			writeFrameworkExecutable(t, filepath.Join(bin, "claude"), claudeScript)
			writeFrameworkExecutable(t, filepath.Join(bin, "npm"), "#!/bin/sh\nif [ \"$1\" = \"view\" ]; then echo '2.1.211'; exit 0; fi\nexit 1\n")
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			ForgetVersion("claudecode")
			forgetLatestVersions("claudecode")

			var streamed strings.Builder
			res := UpdateWithProgressOptions(context.Background(), "claudecode", InstallOptions{
				Output: func(chunk []byte) { streamed.Write(chunk) },
			}, nil)
			if res.OK != tc.wantOK {
				t.Fatalf("update result = %+v, want ok=%v", res, tc.wantOK)
			}
			if !strings.Contains(streamed.String(), "upgrading") || !strings.Contains(streamed.String(), "completions failed") {
				t.Fatalf("streamed output = %q, want stdout and stderr", streamed.String())
			}
			if tc.wantOK {
				if res.Version != tc.version || res.Error != "" || !strings.Contains(res.Warning, "exit status 1") || !strings.Contains(res.Log, res.Warning) {
					t.Fatalf("update result = %+v", res)
				}
				return
			}
			if res.Warning != "" || !strings.Contains(res.Error, "update failed: exit status 1") || strings.Contains(res.Error, "after the update") {
				t.Fatalf("update result = %+v", res)
			}
		})
	}
}

// A package manager can leave the CLI's link pointing at a binary that is
// gone, as when macOS Gatekeeper moves a new binary to the Trash on its first
// run. The check and a failed update both say so instead of "could not parse".
func TestBrokenCLIInstallIsExplained(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink and shell script test")
	}
	mockFrameworkLatestVersion(t, "claudecode", "2.1.211")
	bin := t.TempDir()
	missing := filepath.Join(t.TempDir(), "Caskroom", "claude", "bin", "claude")
	brokenLink := filepath.Join(bin, "claude")
	if err := os.Symlink(missing, brokenLink); err != nil {
		t.Fatal(err)
	}
	// A wrapper earlier on PATH that execs the dangling link, like a user's
	// ~/.local/bin shim in front of Homebrew.
	front := t.TempDir()
	writeFrameworkExecutable(t, filepath.Join(front, "claude"), "#!/bin/sh\necho 'Traceback (most recent call last):' >&2\nexec '"+brokenLink+"' \"$@\"\n")
	t.Setenv("PATH", front+string(os.PathListSeparator)+"/usr/bin:/bin")
	ForgetVersion("claudecode")

	check := CheckUpdate(context.Background(), "claudecode")
	// Shells phrase missing-executable errors differently. Verify the failing
	// executable path in the diagnostic.
	if !strings.Contains(check.Error, "`claude --version` fails") || !strings.Contains(check.Error, brokenLink) {
		t.Fatalf("check error = %q", check.Error)
	}
	status := Detect(mustLookup(t, "claudecode"), Prereqs{})
	if got := unrunnableCLIError(mustLookup(t, "claudecode"), status); got != check.Error {
		t.Fatalf("unrunnable error = %q, check error = %q", got, check.Error)
	}
	if _, advanced, broken := versionAdvancedAfterFailure(mustLookup(t, "claudecode"), UpdateCheck{CurrentVersion: "2.1.210"}); advanced || !strings.Contains(broken, brokenLink) {
		t.Fatalf("after failure: advanced=%v broken=%q", advanced, broken)
	}
}

func mustLookup(t *testing.T, kind string) Spec {
	t.Helper()
	spec, ok := Lookup(kind)
	if !ok {
		t.Fatalf("%s missing from catalog", kind)
	}
	return spec
}

func TestUpdateCodexUsesHomebrewCommandThroughSymlink(t *testing.T) {
	mockFrameworkLatestVersion(t, "codex", "0.144.6")
	if runtime.GOOS == "windows" {
		t.Skip("shell script and Homebrew layout test")
	}
	root := t.TempDir()
	prefix := filepath.Join(root, "homebrew")
	brewBin := filepath.Join(prefix, "bin")
	caskBin := filepath.Join(prefix, "Caskroom", "codex", "0.144.1", "codex-aarch64-apple-darwin")
	frontBin := filepath.Join(root, "front-bin")
	if err := os.MkdirAll(brewBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(caskBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(frontBin, 0o755); err != nil {
		t.Fatal(err)
	}

	versionFile := filepath.Join(root, "codex-version")
	if err := os.WriteFile(versionFile, []byte("0.144.1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeFrameworkExecutable(t, caskBin, "#!/bin/sh\ncat '"+versionFile+"'\n")
	brewPath := filepath.Join(brewBin, "brew")
	brewScript := "#!/bin/sh\n" +
		"if [ \"$1 $2 $3\" != \"upgrade --cask codex\" ]; then exit 2; fi\n" +
		"echo '0.144.6' > '" + versionFile + "'\n" +
		"echo upgraded\n"
	writeFrameworkExecutable(t, brewPath, brewScript)
	writeFrameworkExecutable(t, filepath.Join(frontBin, "npm"), "#!/bin/sh\nif [ \"$1 $2 $3\" = \"view @openai/codex version\" ]; then echo '0.144.6'; exit 0; fi\nexit 1\n")

	homebrewCodex := filepath.Join(brewBin, "codex")
	if err := os.Symlink(caskBin, homebrewCodex); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(homebrewCodex, filepath.Join(frontBin, "codex")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", frontBin+string(os.PathListSeparator)+"/usr/bin:/bin")

	res := UpdateWithProgress(context.Background(), "codex", nil)
	resolvedBrewPath, err := filepath.EvalSymlinks(brewPath)
	if err != nil {
		t.Fatal(err)
	}
	wantCommand := resolvedBrewPath + " upgrade --cask codex"
	if !res.OK || res.Error != "" || res.Command != wantCommand || res.Version != "0.144.6" || !strings.Contains(res.Log, "upgraded") {
		t.Fatalf("update result = %+v, want command %q", res, wantCommand)
	}
}

func TestCodexOutsideHomebrewKeepsNativeUpdateCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	bin := t.TempDir()
	writeFrameworkExecutable(t, filepath.Join(bin, "codex"), "#!/bin/sh\necho 'codex-cli 0.144.1'\n")
	t.Setenv("PATH", bin)

	spec, ok := Lookup("codex")
	if !ok {
		t.Fatal("codex missing from catalog")
	}
	command, err := resolvedCLIUpdateCommand(spec)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(command, " "); got != "codex update" {
		t.Fatalf("update command = %q, want %q", got, "codex update")
	}
}

func TestCursorInstallerVersion(t *testing.T) {
	raw := `DOWNLOAD_URL="https://downloads.cursor.com/lab/2026.07.09-a3815c0/darwin/arm64/agent-cli-package.tar.gz"`
	if got := cursorInstallerVersion(raw); got != "2026.07.09-a3815c0" {
		t.Fatalf("cursor installer version = %q", got)
	}
	if !frameworkUpdateAvailable(Spec{LatestURL: "https://cursor.com/install", ExactLatest: true}, "2026.07.09-a3815c0", "2026.07.09-fffffff") {
		t.Fatal("different native build identifiers should be treated as an available update")
	}
}

func TestOfficialVersionFromJSONManifest(t *testing.T) {
	if got := officialVersionFromBody([]byte(`{"version":"0.201.6","channel":"stable"}`)); got != "0.201.6" {
		t.Fatalf("manifest version = %q", got)
	}
	if frameworkUpdateAvailable(Spec{}, "0.201.5", "0.201.6") {
		t.Fatal("ordered versions must not downgrade TRAE")
	}
}

func TestCursorUpdateUsesOfficialInstallerAndExactNativeBuild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	home := t.TempDir()
	localBin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatal(err)
	}
	versionFile := filepath.Join(home, "cursor-version")
	if err := os.WriteFile(versionFile, []byte("2026.07.23-fffffff\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeFrameworkExecutable(t, filepath.Join(localBin, "cursor-agent"), "#!/bin/sh\nread version < '"+versionFile+"'\nprintf '%s\\n' \"$version\"\n")
	fakeBin := t.TempDir()
	writeFrameworkExecutable(t, filepath.Join(fakeBin, "bash"), "#!/bin/sh\necho '2026.07.23-0000000' > '"+versionFile+"'\necho installed\n")
	t.Setenv("HOME", home)
	t.Setenv("PATH", fakeBin)

	spec, ok := Lookup("cursor")
	if !ok {
		t.Fatal("cursor missing from catalog")
	}
	res := updateCLIWithProgress(context.Background(), spec, UpdateCheck{
		CurrentVersion: "2026.07.23-fffffff",
		LatestVersion:  "2026.07.23-0000000",
	}, InstallOptions{}, nil)
	if !res.OK || res.Error != "" || res.Version != "2026.07.23-0000000" ||
		res.Command != "bash -c curl https://cursor.com/install -fsS | bash" {
		t.Fatalf("update result = %+v", res)
	}
}

func TestSDKVersionGreaterHandlesPrerelease(t *testing.T) {
	if !sdkVersionGreater("1.2.3", "1.2.3-beta.1") {
		t.Fatal("stable release should be newer than matching prerelease")
	}
	if !sdkVersionGreater("1.2.3-beta.2", "1.2.3-beta.1") {
		t.Fatal("later prerelease should compare newer")
	}
	if sdkVersionGreater("1.2.3-beta.1", "1.2.3") {
		t.Fatal("prerelease should not be newer than stable release")
	}
}

func writeFrameworkExecutable(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestPackageManagerDirsCoverHomebrewOnMac(t *testing.T) {
	if got := defaultPackageManagerDirs("darwin"); len(got) != 2 || got[0] != "/opt/homebrew/bin" || got[1] != "/usr/local/bin" {
		t.Fatalf("darwin dirs = %v", got)
	}
	if got := defaultPackageManagerDirs("linux"); got != nil {
		t.Fatalf("linux dirs = %v", got)
	}
}
