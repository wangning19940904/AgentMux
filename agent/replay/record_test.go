package replay_test

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	// Registers every real adapter so a turn can be recorded from any of them.
	_ "github.com/wangning19940904/AgentMux/agent"
	"github.com/wangning19940904/AgentMux/agent/replay"
	"github.com/wangning19940904/AgentMux/core"
)

// Recording a fixture from a real framework runs a real (billed) turn, so it
// only happens when -replay.record names the framework:
//
//	go test ./agent/replay -run TestRecordFixture -count=1 -v \
//	  -replay.record=codex -replay.out=/tmp/my_case.ndjson \
//	  -replay.prompt='List the files in this directory'
//
// See docs/architecture/replay-agent.md.
var (
	recordFramework = flag.String("replay.record", "", "framework to record a turn from, e.g. codex or claudecode (empty: skip)")
	recordPrompt    = flag.String("replay.prompt", "", "prompt to send; separate several turns with ' || '")
	recordOut       = flag.String("replay.out", "", "fixture file to write")
	recordScenario  = flag.String("replay.scenario", "", "scenario name (default: the -replay.out file name)")
	recordWorkDir   = flag.String("replay.workdir", "", "directory the agent works in (default: an empty temporary directory)")
	recordAnswer    = flag.String("replay.answer", "accept", "answer to every permission request: accept or decline")
	recordApproval  = flag.String("replay.approval_mode", core.ApprovalModeManual, "approval mode for the recorded agent")
	recordTimeout   = flag.Duration("replay.timeout", 10*time.Minute, "limit for the whole recording")
)

func TestRecordFixture(t *testing.T) {
	if *recordFramework == "" {
		t.Skip("set -replay.record=<framework> to record a fixture from a real turn")
	}
	if *recordOut == "" || strings.TrimSpace(*recordPrompt) == "" {
		t.Fatal("-replay.out and -replay.prompt are required")
	}
	scenario := *recordScenario
	if scenario == "" {
		scenario = strings.TrimSuffix(filepath.Base(*recordOut), filepath.Ext(*recordOut))
	}
	workDir := *recordWorkDir
	if workDir == "" {
		workDir = t.TempDir()
	}
	workDir, err := filepath.Abs(workDir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), *recordTimeout)
	defer cancel()

	agent, err := core.CreateAgent(*recordFramework, map[string]any{
		"work_dir":                 workDir,
		"approval_mode":            *recordApproval,
		"supported_approval_modes": core.ApprovalModeValuesForRuntime(*recordFramework),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = agent.Stop(context.Background()) }()
	inner, err := agent.StartSession(ctx, workDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = inner.Close(context.Background()) }()

	file, err := os.Create(*recordOut)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	recorder, err := replay.NewRecorder(file, replay.RecordOptions{
		Scenario:    scenario,
		Description: "Recorded from " + *recordFramework + ".",
		WorkDir:     workDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	session := recorder.Wrap(inner)
	for _, prompt := range strings.Split(*recordPrompt, " || ") {
		events, err := session.Send(ctx, prompt)
		if err != nil {
			t.Fatal(err)
		}
		for ev := range events {
			t.Logf("%s %s%s", ev.Type, ev.ToolName, firstLine(ev.Text))
			if ev.Type == core.EventPermission && ev.Interaction != nil {
				answer(ctx, t, session, ev.Interaction.ID)
			}
		}
	}
	if err := recorder.Err(); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s: read it before committing, a tool's output can carry anything", *recordOut)
}

func answer(ctx context.Context, t *testing.T, session core.AgentSession, interactionID string) {
	t.Helper()
	var err error
	if interactive, ok := session.(core.InteractiveAgentSession); ok {
		err = interactive.ResolveInteraction(ctx, interactionID, core.AgentInteractionResponse{Decision: *recordAnswer})
	} else {
		err = session.RespondPermission(ctx, *recordAnswer == "accept")
	}
	if err != nil {
		t.Fatalf("answer permission: %v", err)
	}
}

func firstLine(text string) string {
	if text == "" {
		return ""
	}
	line, _, _ := strings.Cut(text, "\n")
	if len(line) > 80 {
		line = line[:80] + "…"
	}
	return " " + line
}
