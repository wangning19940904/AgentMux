package replay

import (
	"context"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/sessions"
)

// TestTranscriptIsReadableBySessions plays turns with a transcript directory
// and reads them back the way the Console's Sessions page does.
func TestTranscriptIsReadableBySessions(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(sessions.ReplayRootEnv, dir)
	a, err := New(Options{Fixture: "tool_calls", TranscriptDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	s := startSession(t, a)
	drainSend(t, s, "run the tests")
	drainSend(t, s, "run them again")
	perm, rest := playApproval(t, s)
	if err := s.ResolveInteraction(context.Background(), perm.Interaction.ID, core.AgentInteractionResponse{Decision: "decline"}); err != nil {
		t.Fatal(err)
	}
	drain(rest)

	svc := sessions.New()
	items, err := svc.List(context.Background(), sessions.ReplayProvider, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].SessionID != s.ID() || items[0].ProjectDir != "/home/user/acme/app" || items[0].Title != "run the tests" {
		t.Fatalf("sessions = %+v", items)
	}
	messages, err := svc.Messages(context.Background(), sessions.ResumeRequest{ProviderID: sessions.ReplayProvider, SessionID: s.ID()})
	if err != nil {
		t.Fatal(err)
	}
	var users, answers, tools, reasoning, approvals []sessions.Message
	for _, m := range messages {
		switch {
		case m.Role == "user":
			users = append(users, m)
		case m.Role == "tool":
			tools = append(tools, m)
		case m.Kind == "reasoning":
			reasoning = append(reasoning, m)
		case m.Kind == "approval":
			approvals = append(approvals, m)
		case m.Role == "assistant":
			answers = append(answers, m)
		}
	}
	if len(users) != 3 || users[2].Content != "replay:approval" {
		t.Fatalf("user messages = %+v", users)
	}
	// Two tool_calls turns of two tools each, plus the approval's command:
	// a fixture's call ids repeat, but each turn keeps its own rows.
	if len(tools) != 5 {
		t.Fatalf("tool rows = %d: %+v", len(tools), tools)
	}
	for _, tool := range tools[:4] {
		if tool.ToolStatus != "completed" || tool.ToolOutput == "" || tool.ToolInput == "" {
			t.Fatalf("tool row not merged: %+v", tool)
		}
	}
	if tools[4].ToolStatus != "declined" {
		t.Fatalf("approval tool row = %+v", tools[4])
	}
	if len(reasoning) != 2 {
		t.Fatalf("reasoning = %+v", reasoning)
	}
	// Each turn's answer appears once, as one whole message, though it was
	// streamed in pieces and repeated by the final event.
	// An answer resumed after a tool call adds only its new text.
	if len(answers) != 4 || !strings.HasPrefix(answers[0].Content, "One test fails") || !strings.HasSuffix(answers[0].Content, "passes.") ||
		answers[2].Content != "I need to remove `build/` before rebuilding." || !strings.HasPrefix(answers[3].Content, "You declined") {
		t.Fatalf("answers = %+v", answers)
	}
	if len(approvals) != 2 || !strings.Contains(approvals[0].Content, "rm -rf build") || !strings.HasSuffix(approvals[1].Content, "decline") {
		t.Fatalf("approvals = %+v", approvals)
	}
}

func TestTranscriptRecordsErrorsAndInterrupts(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(sessions.ReplayRootEnv, dir)
	a, err := New(Options{Fixture: "error", TranscriptDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	s := startSession(t, a)
	drainSend(t, s, "refactor")
	_, rest := playApproval(t, s)
	if err := s.Interrupt(context.Background()); err != nil {
		t.Fatal(err)
	}
	drain(rest)
	messages, err := sessions.New().Messages(context.Background(), sessions.ResumeRequest{ProviderID: sessions.ReplayProvider, SessionID: s.ID()})
	if err != nil {
		t.Fatal(err)
	}
	var errs []string
	for _, m := range messages {
		if m.Kind == "error" {
			errs = append(errs, m.Content)
		}
	}
	if len(errs) != 2 || !strings.Contains(errs[0], "stream disconnected") || errs[1] != "Turn interrupted" {
		t.Fatalf("errors = %q", errs)
	}
	// The partial answer before the failure is kept.
	found := false
	for _, m := range messages {
		found = found || strings.HasPrefix(m.Content, "The store package has three files")
	}
	if !found {
		t.Fatalf("partial answer missing: %+v", messages)
	}
}

func TestNoTranscriptWithoutADirectory(t *testing.T) {
	if newTranscript("", "id", "/w") != nil {
		t.Fatal("transcript without a directory")
	}
	// A nil transcript is a no-op.
	var tr *transcript
	tr.beginTurn("t", "p")
	tr.event(&core.Event{Type: core.EventOutput, Text: "x"})
	tr.decision("accept")
	tr.endTurn()
}
