package tools

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDetectCLIReadsVersionFromPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	bin := t.TempDir()
	writeExecutable(t, filepath.Join(bin, "lark-cli"), "#!/bin/sh\necho 'lark-cli version 9.9.9'\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	st := DetectCLI(context.Background(), CLISpec{ID: "lark-cli", Name: "Lark CLI", Bin: "lark-cli"})
	if !st.Installed || !strings.Contains(st.Version, "9.9.9") {
		t.Fatalf("status = %+v", st)
	}
}

func TestInstallCLIUsesWhitelistAndVerifiesCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	bin := t.TempDir()
	writeExecutable(t, filepath.Join(bin, "npm"), "#!/bin/sh\ncat > '"+filepath.Join(bin, "lark-cli")+"' <<'EOS'\n#!/bin/sh\nif [ \"$1\" = \"update\" ]; then echo updated; exit 0; fi\necho 'lark-cli version 1.2.3'\nEOS\nchmod +x '"+filepath.Join(bin, "lark-cli")+"'\necho installed\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	res := InstallCLIWithProgressOptions(context.Background(), "lark-cli", "install", CLIInstallOptions{}, nil)
	if !res.OK || !strings.Contains(res.Version, "1.2.3") {
		t.Fatalf("install result = %+v", res)
	}
}

func TestInstallAgentBrowserRunsBrowserSetup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	bin := t.TempDir()
	setupMarker := filepath.Join(bin, "browser-installed")
	agentBrowser := filepath.Join(bin, "agent-browser")
	writeExecutable(t, filepath.Join(bin, "npm"), "#!/bin/sh\ncat > '"+agentBrowser+"' <<'EOS'\n#!/bin/sh\nif [ \"$1\" = \"install\" ]; then touch '"+setupMarker+"'; echo browser-installed; exit 0; fi\necho 'agent-browser 1.2.3'\nEOS\nchmod +x '"+agentBrowser+"'\necho cli-installed\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	res := InstallCLIWithProgressOptions(context.Background(), "agent-browser", "install", CLIInstallOptions{}, nil)
	if !res.OK || !strings.Contains(res.Version, "1.2.3") {
		t.Fatalf("install result = %+v", res)
	}
	if res.Command != "npm install -g agent-browser@latest && agent-browser install" {
		t.Fatalf("command = %q", res.Command)
	}
	if _, err := os.Stat(setupMarker); err != nil {
		t.Fatalf("browser setup did not run: %v", err)
	}
}

func TestCLICatalogIncludesAgentBrowser(t *testing.T) {
	spec, ok := LookupCLI("agent-browser")
	if !ok {
		t.Fatal("agent-browser missing from CLI catalog")
	}
	if spec.Bin != "agent-browser" || spec.Package != "agent-browser" {
		t.Fatalf("spec = %+v", spec)
	}
	if strings.Join(spec.PostInstallCommand, " ") != "agent-browser install" {
		t.Fatalf("post-install command = %v", spec.PostInstallCommand)
	}
}

func TestCLICatalogIncludesGitHubCLI(t *testing.T) {
	spec, ok := LookupCLI("github-cli")
	if !ok {
		t.Fatal("github-cli missing from CLI catalog")
	}
	if spec.Name != "GitHub CLI" || spec.Bin != "gh" || spec.Package != "gh" || !spec.LoginSupported {
		t.Fatalf("spec = %+v", spec)
	}
	if strings.Join(spec.InstallCommand, " ") != "brew install gh" {
		t.Fatalf("install command = %v", spec.InstallCommand)
	}
	if strings.Join(spec.UpdateCommand, " ") != "brew upgrade gh" {
		t.Fatalf("update command = %v", spec.UpdateCommand)
	}
	if spec.LatestVersionURL != "https://api.github.com/repos/cli/cli/releases/latest" {
		t.Fatalf("latest version URL = %q", spec.LatestVersionURL)
	}
}

func TestCLICatalogMarksLarkLoginSupported(t *testing.T) {
	spec, ok := LookupCLI("lark-cli")
	if !ok || !spec.LoginSupported {
		t.Fatalf("lark-cli spec = %+v, ok = %v", spec, ok)
	}
}

func TestCLIAuthWorkflowChainsLarkSetupAndLogin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	home := t.TempDir()
	bin := t.TempDir()
	state := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLI_AUTH_TEST_DIR", state)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	writeExecutable(t, filepath.Join(bin, "lark-cli"), `#!/bin/sh
state="$CLI_AUTH_TEST_DIR"
if [ "$1" = "--version" ]; then
  echo 'lark-cli version 1.0.85'
  exit 0
fi
if [ "$1" = "auth" ] && [ "$2" = "status" ]; then
  if [ -f "$state/authenticated" ]; then
    echo '{"appId":"cli_test","identities":{"bot":{"status":"ready","available":true},"user":{"status":"ready","available":true}}}'
    exit 0
  fi
  if [ -f "$state/configured" ]; then
    echo '{"appId":"cli_test","identities":{"bot":{"status":"ready","available":true},"user":{"status":"not_logged_in","available":false}}}'
    exit 3
  fi
  echo '{"ok":false,"error":{"type":"config","subtype":"not_configured"}}'
  exit 3
fi
if [ "$1" = "config" ] && [ "$2" = "init" ]; then
  echo 'Open https://open.feishu.cn/page/cli?user_code=INIT-CODE to configure'
  while [ ! -f "$state/setup-approved" ]; do sleep 0.05; done
  touch "$state/configured"
  exit 0
fi
if [ "$1" = "auth" ] && [ "$2" = "login" ]; then
  echo '{"verification_uri":"https://open.feishu.cn/device","user_code":"AUTH-CODE"}'
  while [ ! -f "$state/login-approved" ]; do sleep 0.05; done
  touch "$state/authenticated"
  exit 0
fi
exit 2
`)

	before := CheckCLIAuth(context.Background(), "lark-cli")
	if before.State != CLIAuthSetupRequired || !before.LoginSupported {
		t.Fatalf("initial auth status = %+v", before)
	}

	session, err := StartCLIAuth("lark-cli", false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = CancelCLIAuthSession(session.SessionID) }()
	if session.Phase != "setup" || !strings.Contains(session.LoginURL, "open.feishu.cn/page/cli") || session.VerificationCode != "INIT-CODE" {
		t.Fatalf("setup session = %+v", session)
	}
	if err := os.WriteFile(filepath.Join(state, "setup-approved"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	login := waitForCLIAuthTest(t, session.SessionID, func(snapshot CLIAuthSession) bool {
		return snapshot.Phase == "login" && snapshot.State == CLIAuthSessionWaiting && strings.Contains(snapshot.LoginURL, "/device")
	})
	if login.VerificationCode != "AUTH-CODE" {
		t.Fatalf("login session = %+v", login)
	}
	if err := os.WriteFile(filepath.Join(state, "login-approved"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitForCLIAuthTest(t, session.SessionID, func(snapshot CLIAuthSession) bool {
		return snapshot.State == CLIAuthSessionSucceeded
	})
	after := CheckCLIAuth(context.Background(), "lark-cli")
	if after.State != CLIAuthAuthenticated {
		t.Fatalf("final auth status = %+v", after)
	}
}

func TestClassifyGitHubCLIAuth(t *testing.T) {
	if got := classifyGitHubCLIAuth([]byte("Logged in to github.com account octocat\nActive account: true"), nil); got != CLIAuthAuthenticated {
		t.Fatalf("authenticated classification = %q", got)
	}
	if got := classifyGitHubCLIAuth([]byte("You are not logged into any GitHub hosts"), fmt.Errorf("exit 1")); got != CLIAuthUnauthenticated {
		t.Fatalf("unauthenticated classification = %q", got)
	}
}

func waitForCLIAuthTest(t *testing.T, sessionID string, ready func(CLIAuthSession) bool) CLIAuthSession {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snapshot, ok := GetCLIAuthSession(sessionID)
		if !ok {
			t.Fatalf("auth session %s disappeared", sessionID)
		}
		if ready(snapshot) {
			return snapshot
		}
		if snapshot.State == CLIAuthSessionFailed || snapshot.State == CLIAuthSessionCancelled {
			t.Fatalf("auth session stopped early: %+v", snapshot)
		}
		time.Sleep(25 * time.Millisecond)
	}
	snapshot, _ := GetCLIAuthSession(sessionID)
	t.Fatalf("timed out waiting for auth session: %+v", snapshot)
	return CLIAuthSession{}
}

func TestInstallGitHubCLIUsesHomebrew(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS Homebrew installation")
	}
	bin := t.TempDir()
	gh := filepath.Join(bin, "gh")
	writeExecutable(t, filepath.Join(bin, "brew"), fmt.Sprintf(`#!/bin/sh
if [ "$1" != "install" ] || [ "$2" != "gh" ]; then
  exit 2
fi
cat > %q <<'EOS'
#!/bin/sh
echo 'gh version 2.93.0 (test)'
EOS
chmod +x %q
echo installed
`, gh, gh))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	var phases []string
	res := InstallCLIWithProgressOptions(context.Background(), "github-cli", "install", CLIInstallOptions{}, func(phase, _ string, _ int) {
		phases = append(phases, phase)
	})
	if !res.OK || res.Command != "brew install gh" || !strings.Contains(res.Version, "2.93.0") {
		t.Fatalf("install result = %+v", res)
	}
	if got := strings.Join(phases, ","); got != "preparing,installing,verifying" {
		t.Fatalf("progress phases = %q", got)
	}
}

func TestInstallGitHubCLIFindsHomebrewOutsideServicePath(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS Homebrew installation")
	}
	prefix := t.TempDir()
	brewBin := filepath.Join(prefix, "bin")
	if err := os.MkdirAll(brewBin, 0o755); err != nil {
		t.Fatal(err)
	}
	gh := filepath.Join(brewBin, "gh")
	writeExecutable(t, filepath.Join(brewBin, "brew"), fmt.Sprintf(`#!/bin/sh
if [ "$1" != "install" ] || [ "$2" != "gh" ]; then
  exit 2
fi
/bin/cat > %q <<'EOS'
#!/bin/sh
echo 'gh version 2.93.0 (test)'
EOS
/bin/chmod +x %q
echo installed
`, gh, gh))
	t.Setenv("HOMEBREW_PREFIX", prefix)
	t.Setenv("PATH", t.TempDir())

	res := InstallCLIWithProgressOptions(context.Background(), "github-cli", "install", CLIInstallOptions{}, nil)
	if !res.OK || res.Command != "brew install gh" || !strings.Contains(res.Version, "2.93.0") {
		t.Fatalf("install result = %+v", res)
	}
	if status := DetectCLI(context.Background(), CLISpec{ID: "github-cli", Bin: "gh"}); !status.Installed || status.Path != gh {
		t.Fatalf("status = %+v", status)
	}
}

func TestLatestCLIVersionUsesReleaseEndpoint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Accept"); got != "application/vnd.github+json" {
			t.Errorf("Accept header = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v2.94.0"}`))
	}))
	defer server.Close()

	got, err := latestCLIVersion(context.Background(), CLISpec{LatestVersionURL: server.URL})
	if err != nil || got != "v2.94.0" {
		t.Fatalf("latest version = %q, err = %v", got, err)
	}
}

func addCatalogTool(t *testing.T, spec CLISpec) {
	t.Helper()
	previous := cliCatalog
	cliCatalog = append(append([]CLISpec(nil), cliCatalog...), spec)
	t.Cleanup(func() { cliCatalog = previous })
}

func workspaceFixture(t *testing.T) {
	t.Helper()
	addCatalogTool(t, CLISpec{
		ID: "sample-workspace-cli", Name: "Sample Workspace CLI", Bin: "sample-workspace-cli",
		Package: "@sample/workspace-cli", InternalOnly: true,
		InstallCommand: []string{"npm", "install", "-g", "@sample/workspace-cli@latest"},
		LinkedSkills: []CLILinkedSkillSpec{{
			ID: "sample-workspace-cli", Name: "Sample Workspace Skill",
			InstallCommand:  []string{"sample-workspace-cli", "install-skills", "--dir", agentMuxSkillsDirToken, "--force"},
			MatchCLIVersion: true,
		}},
	})
}

func TestDetectCLIReportsLinkedSkillVersionDrift(t *testing.T) {
	workspaceFixture(t)
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	home := t.TempDir()
	bin := t.TempDir()
	writeExecutable(t, filepath.Join(bin, "sample-workspace-cli"), "#!/bin/sh\necho '0.41.0'\n")
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	skillDir := filepath.Join(home, ".agentmux", "tools", "skills", "sample-workspace-cli")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: sample-workspace-cli\nversion: \"0.40.0\"\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	spec, _ := LookupCLI("sample-workspace-cli")
	st := DetectCLI(context.Background(), spec)
	if len(st.LinkedSkills) != 1 || !st.LinkedSkills[0].Installed || st.LinkedSkills[0].InSync {
		t.Fatalf("status = %+v", st)
	}
	if !strings.Contains(st.LinkedSkills[0].Detail, "does not match") {
		t.Fatalf("detail = %q", st.LinkedSkills[0].Detail)
	}
}

func TestSyncCLILinkedSkillsInstallsIntoAgentMuxLibrary(t *testing.T) {
	workspaceFixture(t)
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	home := t.TempDir()
	bin := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	writeExecutable(t, filepath.Join(bin, "sample-workspace-cli"), `#!/bin/sh
if [ "$1" = "--version" ]; then
  echo '0.41.0'
  exit 0
fi
if [ "$1" = "install-skills" ] && [ "$2" = "--dir" ]; then
  mkdir -p "$3/sample-workspace-cli"
  printf '%s\n' '---' 'name: sample-workspace-cli' 'version: "0.41.0"' '---' > "$3/sample-workspace-cli/SKILL.md"
  echo 'skills-synced'
  exit 0
fi
exit 1
`)

	res := SyncCLILinkedSkills(context.Background(), "sample-workspace-cli")
	if !res.OK || res.Action != "sync-skills" || len(res.LinkedSkills) != 1 || !res.LinkedSkills[0].OK {
		t.Fatalf("sync result = %+v", res)
	}
	wantDir := filepath.Join(home, ".agentmux", "tools", "skills")
	if !strings.Contains(res.Command, "sample-workspace-cli install-skills --dir "+wantDir+" --force") {
		t.Fatalf("command = %q", res.Command)
	}
	if res.LinkedSkills[0].Version != "0.41.0" {
		t.Fatalf("linked skill = %+v", res.LinkedSkills[0])
	}
}

func TestUninstallCLIAlsoRemovesLinkedSkills(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	home := t.TempDir()
	bin := t.TempDir()
	testCLI := filepath.Join(bin, "agentmux-uninstall-test")
	originalCatalog := cliCatalog
	cliCatalog = append(append([]CLISpec(nil), cliCatalog...), CLISpec{
		ID: "agentmux-uninstall-test", Name: "Uninstall Test", Bin: "agentmux-uninstall-test", Package: "agentmux-uninstall-test",
		UninstallSupported: true,
		LinkedSkills:       []CLILinkedSkillSpec{{ID: "agentmux-uninstall-test", Name: "Uninstall Test Skill"}},
	})
	defer func() { cliCatalog = originalCatalog }()
	t.Setenv("HOME", home)
	t.Setenv("CLI_UNINSTALL_BIN", testCLI)
	t.Setenv("PATH", bin)
	writeExecutable(t, testCLI, "#!/bin/sh\necho '0.44.0'\n")
	writeExecutable(t, filepath.Join(bin, "npm"), `#!/bin/sh
if [ "$1" = "uninstall" ] && [ "$2" = "-g" ] && [ "$3" = "agentmux-uninstall-test" ]; then
  /bin/rm -f "$CLI_UNINSTALL_BIN"
  echo removed
  exit 0
fi
exit 2
`)
	skillDir := filepath.Join(home, ".agentmux", "tools", "skills", "agentmux-uninstall-test")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: agentmux-uninstall-test\nversion: 0.44.0\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res := InstallCLIWithProgressOptions(context.Background(), "agentmux-uninstall-test", "uninstall", CLIInstallOptions{}, nil)
	if !res.OK || res.Action != "uninstall" || res.Command != "npm uninstall -g agentmux-uninstall-test" {
		t.Fatalf("uninstall result = %+v", res)
	}
	if _, err := os.Stat(testCLI); !os.IsNotExist(err) {
		t.Fatalf("CLI still exists: %v", err)
	}
	if _, err := os.Stat(skillDir); !os.IsNotExist(err) {
		t.Fatalf("linked Skill still exists: %v", err)
	}
	if len(res.LinkedSkills) != 1 || !res.LinkedSkills[0].OK {
		t.Fatalf("linked Skill result = %+v", res.LinkedSkills)
	}
}

func TestUninstallCLIFailureKeepsLinkedSkills(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	home := t.TempDir()
	bin := t.TempDir()
	originalCatalog := cliCatalog
	cliCatalog = append(append([]CLISpec(nil), cliCatalog...), CLISpec{
		ID: "agentmux-uninstall-failure", Name: "Uninstall Failure", Bin: "agentmux-uninstall-failure", Package: "agentmux-uninstall-failure",
		UninstallSupported: true,
		LinkedSkills:       []CLILinkedSkillSpec{{ID: "agentmux-uninstall-failure", Name: "Uninstall Failure Skill"}},
	})
	defer func() { cliCatalog = originalCatalog }()
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)
	writeExecutable(t, filepath.Join(bin, "agentmux-uninstall-failure"), "#!/bin/sh\necho '0.44.0'\n")
	writeExecutable(t, filepath.Join(bin, "npm"), "#!/bin/sh\necho failed >&2\nexit 9\n")
	skillDir := filepath.Join(home, ".agentmux", "tools", "skills", "agentmux-uninstall-failure")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: agentmux-uninstall-failure\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res := InstallCLIWithProgressOptions(context.Background(), "agentmux-uninstall-failure", "uninstall", CLIInstallOptions{}, nil)
	if res.OK || !strings.Contains(res.Error, "uninstall failed") {
		t.Fatalf("uninstall result = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(skillDir, "SKILL.md")); err != nil {
		t.Fatalf("linked Skill should remain after CLI failure: %v", err)
	}
}

func TestCheckCLIUpdateDetectsAvailableVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	bin := t.TempDir()
	writeExecutable(t, filepath.Join(bin, "lark-cli"), "#!/bin/sh\necho 'lark-cli version 1.2.3'\n")
	writeExecutable(t, filepath.Join(bin, "npm"), "#!/bin/sh\nif [ \"$1\" = \"view\" ]; then echo '1.2.4'; exit 0; fi\nexit 1\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	res := CheckCLIUpdate(context.Background(), "lark-cli")
	if res.Error != "" || !res.UpdateAvailable || res.CurrentVersion != "1.2.3" || res.LatestVersion != "1.2.4" {
		t.Fatalf("check result = %+v", res)
	}
}

func TestInstallCLISkipsUpdateWhenLatestMatches(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "updated")
	writeExecutable(t, filepath.Join(bin, "lark-cli"), "#!/bin/sh\nif [ \"$1\" = \"update\" ]; then touch '"+marker+"'; echo updated; exit 0; fi\necho 'lark-cli version 1.2.3'\n")
	writeExecutable(t, filepath.Join(bin, "npm"), "#!/bin/sh\nif [ \"$1\" = \"view\" ]; then echo '1.2.3'; exit 0; fi\nexit 1\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	res := InstallCLIWithProgressOptions(context.Background(), "lark-cli", "update", CLIInstallOptions{}, nil)
	if !res.OK || res.Error != "" || res.Command != "" {
		t.Fatalf("update result = %+v", res)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("update command should not have run, marker err = %v", err)
	}
}

func TestInstallCLIRejectsUnknownID(t *testing.T) {
	res := InstallCLIWithProgressOptions(context.Background(), "curl", "install", CLIInstallOptions{}, nil)
	if res.OK || !strings.Contains(res.Error, "unknown CLI") {
		t.Fatalf("result = %+v", res)
	}
}

func TestInstallCLIRejectsUnknownAction(t *testing.T) {
	res := InstallCLIWithProgressOptions(context.Background(), "lark-cli", "remove-everything", CLIInstallOptions{}, nil)
	if res.OK || !strings.Contains(res.Error, "install, update, or uninstall") {
		t.Fatalf("result = %+v", res)
	}
}

func TestInternalCLIsRequireAcknowledgement(t *testing.T) {
	workspaceFixture(t)
	res := InstallCLIWithProgressOptions(context.Background(), "sample-workspace-cli", "install", CLIInstallOptions{}, nil)
	if res.OK || !strings.Contains(res.Error, "explicit acknowledgement") {
		t.Fatalf("install result = %+v", res)
	}
}

func TestBundleInstallsAllMissingComponents(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	spec := prepareBundleTest(t, false)

	res := InstallBundle(context.Background(), spec.ID, BundleInstallOptions{AcknowledgeInternal: true})
	if !res.OK || res.Error != "" || len(res.Components) != len(spec.Components) {
		t.Fatalf("bundle result = %+v", res)
	}
	for _, component := range res.Components {
		if !component.OK || component.Skipped {
			t.Fatalf("component = %+v", component)
		}
	}
	detected := DetectBundle(context.Background(), spec)
	if !detected.Installed || detected.ReadyComponents != len(spec.Components) {
		t.Fatalf("bundle status = %+v", detected)
	}

	retry := InstallBundle(context.Background(), spec.ID, BundleInstallOptions{AcknowledgeInternal: true})
	if !retry.OK {
		t.Fatalf("retry = %+v", retry)
	}
	for _, component := range retry.Components {
		if !component.Skipped {
			t.Fatalf("ready component was not skipped: %+v", component)
		}
	}
}

func TestBundleContinuesAfterComponentFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	spec := prepareBundleTest(t, true)
	res := InstallBundle(context.Background(), spec.ID, BundleInstallOptions{AcknowledgeInternal: true})
	if res.OK || len(res.Components) != len(spec.Components) || res.Components[0].OK || !res.Components[1].OK {
		t.Fatalf("partial bundle result = %+v", res)
	}
}

func TestBundleRejectsMissingAcknowledgementAndWindows(t *testing.T) {
	spec := prepareBundleTest(t, false)
	res := InstallBundle(context.Background(), spec.ID, BundleInstallOptions{})
	if res.OK || !strings.Contains(res.Error, "explicit acknowledgement") {
		t.Fatalf("unacknowledged result = %+v", res)
	}
	if bundlePlatformSupported(spec, "windows") || !strings.Contains(bundlePlatformError(spec, "windows"), "windows") {
		t.Fatalf("Windows platform policy = %+v", spec)
	}
}

func prepareBundleTest(t *testing.T, failFirst bool) BundleSpec {
	t.Helper()
	workspaceFixture(t)
	addCatalogTool(t, CLISpec{
		ID: "sample-dev-cli", Name: "Sample Dev CLI", Bin: "sample-dev-cli",
		Package: "@sample/dev-cli", InstallCommand: []string{"npm", "install", "-g", "@sample/dev-cli@latest"},
	})
	previous := bundleCatalog
	spec := BundleSpec{
		ID: "fixture-package", Name: "Fixture package", InternalOnly: true, InstallPlatforms: []string{"darwin", "linux"},
		Components: []BundleComponentSpec{
			{Kind: BundleComponentCLI, ID: "sample-dev-cli", Name: "Sample Dev CLI"},
			{Kind: BundleComponentCLI, ID: "sample-workspace-cli", Name: "Sample Workspace CLI"},
		},
	}
	bundleCatalog = []BundleSpec{spec}
	t.Cleanup(func() { bundleCatalog = previous })
	home, bin := t.TempDir(), t.TempDir()
	devPath := filepath.Join(bin, "sample-dev-cli")
	workspacePath := filepath.Join(bin, "sample-workspace-cli")
	firstInstall := ""
	if failFirst {
		firstInstall = "exit 17"
	}
	npmScript := fmt.Sprintf(`#!/bin/sh
case "$3" in
  @sample/dev-cli@latest)
    %s
    /bin/cat > %q <<'EOS'
#!/bin/sh
echo '1.2.3'
EOS
    /bin/chmod +x %q
    ;;
  @sample/workspace-cli@latest)
    /bin/cat > %q <<'EOS'
#!/bin/sh
if [ "$1" = "install-skills" ] && [ "$2" = "--dir" ]; then
  /bin/mkdir -p "$3/sample-workspace-cli"
  /usr/bin/printf '%%s\n' '---' 'name: sample-workspace-cli' 'version: "0.41.0"' '---' > "$3/sample-workspace-cli/SKILL.md"
  exit 0
fi
echo '0.41.0'
EOS
    /bin/chmod +x %q
    ;;
  *) exit 2;;
esac
`, firstInstall, devPath, devPath, workspacePath, workspacePath)
	writeExecutable(t, filepath.Join(bin, "npm"), npmScript)
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)
	return spec
}

func writeExecutable(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}
