package acp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// TestLiveAgent runs a real ACP agent. It is skipped unless ACP_LIVE_COMMAND
// names one, for example:
//
//	ACP_LIVE_COMMAND=coco ACP_LIVE_ARGS='["acp","serve"]' go test -run TestLiveAgent -v ./agent/acp
//
// It spends a few model calls with the agent's own sign-in, in a temporary
// workspace, in manual approval mode, and declines every permission request.
func TestLiveAgent(t *testing.T) {
	command := os.Getenv("ACP_LIVE_COMMAND")
	if command == "" {
		t.Skip("ACP_LIVE_COMMAND is not set")
	}
	var args []string
	if raw := os.Getenv("ACP_LIVE_ARGS"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			t.Fatalf("ACP_LIVE_ARGS: %v", err)
		}
	}
	agent, err := New(map[string]any{cfgCommand: command, cfgArgs: args, "approval_mode": core.ApprovalModeManual})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Stop(context.Background())
	workDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	started, err := agent.StartSession(ctx, workDir)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	s := started.(*session)
	t.Logf("agent %+v protocol %d caps %+v native session %q", s.agentInfo, ProtocolVersion, s.caps, s.NativeSessionID())

	run := func(prompt string) []*core.Event {
		events, err := s.Send(ctx, prompt)
		if err != nil {
			t.Fatalf("send: %v", err)
		}
		return collectLive(t, s, events)
	}
	answer := run("Reply with exactly one word: pong. Do not use any tools.")
	if final := answer[len(answer)-1]; final.Type != core.EventFinal || !strings.Contains(strings.ToLower(final.Text), "pong") {
		t.Fatalf("final = %+v", final)
	}

	tool := run("Create a file named hello.txt in the current directory containing the text hi. Use your file tool; do not ask me first.")
	asked := len(ofType(tool, core.EventPermission))
	_, statErr := os.Stat(filepath.Join(workDir, "hello.txt"))
	t.Logf("permission requests: %d, hello.txt exists: %v", asked, statErr == nil)
	if asked > 0 && statErr == nil {
		t.Fatal("the file was written although every permission request was declined")
	}

	if id := s.NativeSessionID(); id != "" {
		_ = s.Close(ctx)
		resumed, err := agent.StartSessionResume(ctx, workDir, id)
		if err != nil {
			t.Fatalf("resume: %v", err)
		}
		events, err := resumed.Send(ctx, "What one word did you reply with in your first answer in this conversation? Answer with that word only.")
		if err != nil {
			t.Fatal(err)
		}
		got := collectLive(t, resumed.(*session), events)
		t.Logf("after resume: %q", got[len(got)-1].Text)
	}
}

func collectLive(t *testing.T, s *session, events <-chan *core.Event) []*core.Event {
	var out []*core.Event
	for ev := range events {
		out = append(out, ev)
		switch ev.Type {
		case core.EventPermission:
			t.Logf("permission: kind=%s title=%q command=%q options=%s", ev.Interaction.Kind, ev.Interaction.Title, ev.Interaction.Command, ev.Metadata["acp_permission_options"])
			if err := s.RespondPermission(context.Background(), false); err != nil {
				t.Errorf("decline: %v", err)
			}
		case core.EventToolUse:
			t.Logf("tool: id=%s name=%q input=%q status=%s result=%q err=%v", ev.ToolCallID, ev.ToolName, ev.ToolInput, ev.Status, truncate(ev.ToolResult, 120), ev.Err)
		case core.EventFinal, core.EventError:
			t.Logf("%s: status=%s text=%q err=%v meta=%v", ev.Type, ev.Status, truncate(ev.Text, 300), ev.Err, ev.Metadata)
		}
	}
	return out
}
