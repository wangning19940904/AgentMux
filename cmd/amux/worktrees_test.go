package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/workspace"
)

func TestPrintCommandRecordShowsStatusAndOutput(t *testing.T) {
	code := 3
	var out bytes.Buffer
	printCommandRecord(&out, workspace.ProjectCommandRecord{
		Kind: workspace.ProjectSetup, Status: workspace.CommandsFailed, ProjectFile: "/repo/agentmux.json",
		Note: "setup command 1 of 2 failed; the rest did not run", StartedAt: time.Now(),
		Steps: []workspace.ProjectCommandStep{
			{Command: "npm ci", Status: workspace.CommandsFailed, ExitCode: &code, Output: "npm ERR! missing\nsecond line\n", DurationMS: 1500},
			{Command: "make env", Status: workspace.CommandNotRun},
		},
	})
	for _, want := range []string{"setup failed", "[failed] npm ci (exit 3, 1.5s)", "    | npm ERR! missing", "    | second line", "[not_run] make env"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}
