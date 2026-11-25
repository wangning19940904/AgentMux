package framework

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// What Node prints when the Codex launcher cannot find its platform package,
// as on a machine where npm was stopped while unpacking it.
const nodeMissingPlatformPackage = `file:///home/u/.local/lib/node_modules/@openai/codex/bin/codex.js:108
  throw new Error(
        ^

Error: Missing optional dependency @openai/codex-linux-x64. Reinstall Codex: npm install -g @openai/codex@latest
    at findCodexExecutable (file:///home/u/.local/lib/node_modules/@openai/codex/bin/codex.js:108:9)
    at ModuleJob.run (node:internal/modules/esm/module_job:413:25)

Node.js v24.13.0`

func TestFailureReasonQuotesTheCause(t *testing.T) {
	for _, tc := range []struct{ name, output, want string }{
		{"node exception", nodeMissingPlatformPackage,
			"Error: Missing optional dependency @openai/codex-linux-x64. Reinstall Codex: npm install -g @openai/codex@latest"},
		{"node coded error", "node:internal/modules/cjs/loader:1228\n  throw err;\n  ^\n\nError [ERR_MODULE_NOT_FOUND]: Cannot find package 'x'\n    at f (a.js:1:2) {\n  code: 'ERR_MODULE_NOT_FOUND'\n}\n\nNode.js v22.1.0",
			"Error [ERR_MODULE_NOT_FOUND]: Cannot find package 'x'"},
		{"python traceback", "Traceback (most recent call last):\n  File \"x.py\", line 1, in <module>\nModuleNotFoundError: No module named 'y'\n",
			"ModuleNotFoundError: No module named 'y'"},
		{"shell", "sh: 1: /opt/bin/claude: not found\n", "sh: 1: /opt/bin/claude: not found"},
		{"node footer only", "\nNode.js v24.13.0\n", ""},
		{"empty", "", ""},
	} {
		if got := failureReason(tc.output); got != tc.want {
			t.Errorf("%s: failureReason = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A copy of the CLI earlier on PATH can hide the one an update replaced, so
// the error names the executable that ran and the exception, never only the
// Node version footer.
func TestUnrunnableCLIErrorNamesExecutableAndCause(t *testing.T) {
	spec := mustLookup(t, "codex")
	got := unrunnableCLIError(spec, Status{Installed: true, Path: "/home/u/.nvm/versions/node/v24.13.0/bin/codex", Detail: nodeMissingPlatformPackage})
	want := "Codex is installed at /home/u/.nvm/versions/node/v24.13.0/bin/codex but `codex --version` fails: " +
		"Error: Missing optional dependency @openai/codex-linux-x64. Reinstall Codex: npm install -g @openai/codex@latest"
	if got != want {
		t.Fatalf("error = %q\nwant    %q", got, want)
	}
	if got := unrunnableCLIError(spec, Status{Installed: true}); got != "Codex is installed but `codex --version` printed no version" {
		t.Fatalf("no output error = %q", got)
	}
}

func TestDetectReportsExecutablePath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	bin := t.TempDir()
	codex := filepath.Join(bin, "codex")
	writeFrameworkExecutable(t, codex, "#!/bin/sh\necho 'codex-cli 0.172.0'\n")
	isolateFrameworkPath(t, bin)
	if status := Detect(mustLookup(t, "codex"), Prereqs{}); status.Path != codex || status.Version != "0.172.0" {
		t.Fatalf("status = %+v", status)
	}
}

// npm rolls back an interrupted install on SIGTERM but cannot on SIGKILL, so
// a command that runs out of time is asked to stop first.
func TestPackageManagerCommandIsAskedToStop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX signal test")
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "rolled-back")
	ready := filepath.Join(dir, "ready")
	script := filepath.Join(dir, "npm")
	writeFrameworkExecutable(t, script, "#!/bin/sh\ntrap 'touch \""+marker+"\"; exit 143' TERM\ntouch \""+ready+"\"\nwhile :; do sleep 0.05; done\n")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		// Stop the command once its trap is installed, as a deadline would.
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(ready); err == nil {
				break
			}
		}
		cancel()
	}()
	if err := packageManagerCommandContext(ctx, script).Run(); err == nil {
		t.Fatal("command that ran out of time succeeded")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("command was not given the chance to stop: %v", err)
	}
}

// An update that runs out of time says so, and its updater is stopped
// gracefully rather than killed.
func TestUpdateThatRunsOutOfTimeIsStoppedAndExplained(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	mockFrameworkLatestVersion(t, "codex", "0.172.0")
	bin := t.TempDir()
	marker := filepath.Join(t.TempDir(), "stopped")
	writeFrameworkExecutable(t, filepath.Join(bin, "codex"), "#!/bin/sh\n"+
		"if [ \"$1\" = update ]; then trap 'touch \""+marker+"\"; exit 143' TERM; while :; do sleep 0.05; done; fi\n"+
		"echo 'codex-cli 0.171.0'\n")
	isolateFrameworkPath(t, bin)
	previous := cliUpdateTimeout
	// Long enough for the script to install its trap on a busy machine.
	cliUpdateTimeout = 3 * time.Second
	t.Cleanup(func() { cliUpdateTimeout = previous })

	res := UpdateWithProgress(context.Background(), "codex", nil)
	if res.OK || !strings.Contains(res.Error, "`codex update` did not finish in time and was stopped") {
		t.Fatalf("update = %+v", res)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("updater was not asked to stop: %v", err)
	}
}
