package claudecode

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

func startRelaySession(t *testing.T, cfg map[string]any) core.AgentSession {
	t.Helper()
	agent, err := core.CreateAgent("claudecode", cfg)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := agent.(*Agent).StartSession(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return sess
}

func relayOn() map[string]any {
	return map[string]any{AgentConfigPermissionRelay: true, "model": "sonnet", "supported_models": []string{"sonnet"}}
}

// runTurn sends text and handles each permission event with answer, then
// returns every event of the turn.
func runTurn(t *testing.T, ctx context.Context, sess core.AgentSession, text string, answer func(*core.Event)) []*core.Event {
	t.Helper()
	events, err := sess.Send(ctx, text)
	if err != nil {
		t.Fatal(err)
	}
	var all []*core.Event
	timeout := time.After(20 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				return all
			}
			all = append(all, ev)
			if ev.Type == core.EventPermission && answer != nil {
				answer(ev)
			}
		case <-timeout:
			t.Fatal("turn did not finish")
		}
	}
}

func finalText(events []*core.Event) string {
	for _, ev := range events {
		if ev.Type == core.EventFinal {
			return ev.Text
		}
	}
	return ""
}

func eventsOf(events []*core.Event, kind core.EventType) []*core.Event {
	var out []*core.Event
	for _, ev := range events {
		if ev.Type == kind {
			out = append(out, ev)
		}
	}
	return out
}

func TestRelayAllowLetsTheToolRun(t *testing.T) {
	logPath := installRelayClaude(t, "bash", "2.1.330")
	sess := startRelaySession(t, relayOn())
	interactive, ok := sess.(core.InteractionResolver)
	if !ok {
		t.Fatalf("relay session %T cannot resolve interactions", sess)
	}
	var seen *core.AgentInteraction
	events := runTurn(t, context.Background(), sess, "write the probe", func(ev *core.Event) {
		seen = ev.Interaction
		if ev.TurnID == "" || ev.TurnID != ev.Interaction.TurnID {
			t.Errorf("turn id %q, interaction turn %q", ev.TurnID, ev.Interaction.TurnID)
		}
		if err := interactive.ResolveInteraction(context.Background(), ev.Interaction.ID, core.AgentInteractionResponse{Decision: "accept"}); err != nil {
			t.Error(err)
		}
	})
	if seen == nil || seen.Kind != core.AgentInteractionCommandApproval || seen.Command != "echo probe-ok > probe-out.txt" ||
		seen.ItemID != "toolu_b" || seen.ThreadID != "native-1" || seen.HighRisk {
		t.Fatalf("interaction = %+v", seen)
	}
	if got := finalText(events); got != "done: allowed" {
		t.Fatalf("final = %q, events = %+v", got, events)
	}
	if errs := eventsOf(events, core.EventError); len(errs) != 0 {
		t.Fatalf("errors = %v", errs[0].Err)
	}
	entries := readFakeLog(t, logPath)
	responses := permissionResponses(t, entries)
	if len(responses) != 1 || responses[0]["behavior"] != "allow" ||
		!reflect.DeepEqual(responses[0]["updatedInput"], map[string]any{"command": "echo probe-ok > probe-out.txt", "description": "Write probe"}) {
		t.Fatalf("responses = %+v", responses)
	}
	if _, has := responses[0]["updatedPermissions"]; has {
		t.Fatalf("allow once must not grant rules: %+v", responses[0])
	}
	args := turnArgs(entries)
	if len(args) != 1 {
		t.Fatalf("turn runs = %v", args)
	}
	want := []string{"--print", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages", "--model", "sonnet", "--permission-mode", "manual", "--permission-prompt-tool", "stdio"}
	if !reflect.DeepEqual(args[0], want) {
		t.Fatalf("args = %#v\nwant %#v", args[0], want)
	}
	if err := interactive.ResolveInteraction(context.Background(), seen.ID, core.AgentInteractionResponse{Decision: "accept"}); err == nil {
		t.Fatal("an answered request must not be answerable twice")
	}
	if sess.(core.NativeSessioned).NativeSessionID() != "native-1" {
		t.Fatal("native session id was not captured")
	}
}

func TestRelayDeclineReachesClaude(t *testing.T) {
	logPath := installRelayClaude(t, "bash", "2.1.330")
	sess := startRelaySession(t, relayOn())
	interactive := sess.(core.InteractionResolver)
	events := runTurn(t, context.Background(), sess, "write the probe", func(ev *core.Event) {
		if err := interactive.ResolveInteraction(context.Background(), ev.Interaction.ID, core.AgentInteractionResponse{Decision: "decline"}); err != nil {
			t.Error(err)
		}
	})
	if got := finalText(events); got != "done: denied: The user declined this action." {
		t.Fatalf("final = %q", got)
	}
	responses := permissionResponses(t, readFakeLog(t, logPath))
	if len(responses) != 1 || responses[0]["behavior"] != "deny" || responses[0]["interrupt"] != nil {
		t.Fatalf("responses = %+v", responses)
	}
}

func TestRelayCancelDeclinesAndStopsTheTurn(t *testing.T) {
	logPath := installRelayClaude(t, "bash", "2.1.330")
	sess := startRelaySession(t, relayOn())
	interactive := sess.(core.InteractionResolver)
	events := runTurn(t, context.Background(), sess, "write the probe", func(ev *core.Event) {
		if err := interactive.ResolveInteraction(context.Background(), ev.Interaction.ID, core.AgentInteractionResponse{Decision: "cancel"}); err != nil {
			t.Error(err)
		}
	})
	responses := permissionResponses(t, readFakeLog(t, logPath))
	if len(responses) != 1 || responses[0]["behavior"] != "deny" || responses[0]["interrupt"] != true {
		t.Fatalf("responses = %+v", responses)
	}
	// Claude exits with status 1 after a turn it interrupted; that is the
	// person's stop, not a failure.
	if errs := eventsOf(events, core.EventError); len(errs) != 0 {
		t.Fatalf("a cancelled turn is not an error: %v", errs[0].Err)
	}
	if len(eventsOf(events, core.EventFinal)) != 1 {
		t.Fatalf("events = %+v", events)
	}
}

func TestRelayEngineFallbackRespondPermissionDeclines(t *testing.T) {
	logPath := installRelayClaude(t, "bash", "2.1.330")
	sess := startRelaySession(t, relayOn())
	runTurn(t, context.Background(), sess, "write the probe", func(ev *core.Event) {
		if err := sess.RespondPermission(context.Background(), false); err != nil {
			t.Error(err)
		}
	})
	responses := permissionResponses(t, readFakeLog(t, logPath))
	if len(responses) != 1 || responses[0]["behavior"] != "deny" {
		t.Fatalf("responses = %+v", responses)
	}
	if err := sess.RespondPermission(context.Background(), true); err == nil {
		t.Fatal("answering with nothing pending should fail")
	}
}

func TestRelayAllowForSessionCarriesToLaterTurns(t *testing.T) {
	logPath := installRelayClaude(t, "bash", "2.1.330")
	sess := startRelaySession(t, relayOn())
	interactive := sess.(core.InteractionResolver)
	answer := func(ev *core.Event) {
		if err := interactive.ResolveInteraction(context.Background(), ev.Interaction.ID, core.AgentInteractionResponse{Decision: "acceptForSession"}); err != nil {
			t.Error(err)
		}
	}
	runTurn(t, context.Background(), sess, "first", answer)
	runTurn(t, context.Background(), sess, "second", answer)
	entries := readFakeLog(t, logPath)
	responses := permissionResponses(t, entries)
	if len(responses) != 2 {
		t.Fatalf("responses = %+v", responses)
	}
	updates, _ := responses[0]["updatedPermissions"].([]any)
	if len(updates) != 2 {
		t.Fatalf("updatedPermissions = %+v", responses[0])
	}
	for _, raw := range updates {
		if update := raw.(map[string]any); update["destination"] != "session" {
			t.Fatalf("grant must stay in the session, got %+v", update)
		}
	}
	args := turnArgs(entries)
	if len(args) != 2 {
		t.Fatalf("turn runs = %v", args)
	}
	second := strings.Join(args[1], " ")
	for _, want := range []string{"--allowedTools Bash(echo probe-ok *)", "--add-dir /tmp/extra", "--resume native-1"} {
		if !strings.Contains(second, want) {
			t.Fatalf("second turn args %q lack %q", second, want)
		}
	}
	if strings.Contains(strings.Join(args[0], " "), "--allowedTools") {
		t.Fatalf("first turn must not carry grants: %v", args[0])
	}
}

// AgentMux stops a turn (channel /stop, Console stop, timeout) by cancelling
// its context while a request is outstanding.
func TestRelayStoppedTurnSettlesOutstandingRequest(t *testing.T) {
	logPath := installRelayClaude(t, "bash", "2.1.330")
	sess := startRelaySession(t, relayOn())
	interactive := sess.(core.InteractionResolver)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var pendingID string
	events := runTurn(t, ctx, sess, "write the probe", func(ev *core.Event) {
		pendingID = ev.Interaction.ID
		cancel()
	})
	if pendingID == "" || len(eventsOf(events, core.EventError)) != 1 || len(eventsOf(events, core.EventFinal)) != 0 {
		t.Fatalf("events = %+v", events)
	}
	err := interactive.ResolveInteraction(context.Background(), pendingID, core.AgentInteractionResponse{Decision: "accept"})
	if err == nil || !strings.Contains(err.Error(), "not pending") {
		t.Fatalf("answer after stop = %v", err)
	}
	if responses := permissionResponses(t, readFakeLog(t, logPath)); len(responses) != 0 {
		t.Fatalf("no answer may reach Claude after the turn stopped: %+v", responses)
	}
	// The session takes the next turn normally.
	cancel()
	events = runTurn(t, context.Background(), sess, "again", func(ev *core.Event) {
		if err := interactive.ResolveInteraction(context.Background(), ev.Interaction.ID, core.AgentInteractionResponse{Decision: "accept"}); err != nil {
			t.Error(err)
		}
	})
	if finalText(events) != "done: allowed" {
		t.Fatalf("next turn events = %+v", events)
	}
}

func TestRelayAskUserQuestionIsAQuestion(t *testing.T) {
	logPath := installRelayClaude(t, "ask", "2.1.330")
	sess := startRelaySession(t, relayOn())
	interactive := sess.(core.InteractionResolver)
	var seen *core.AgentInteraction
	events := runTurn(t, context.Background(), sess, "ask me", func(ev *core.Event) {
		seen = ev.Interaction
		if err := interactive.ResolveInteraction(context.Background(), ev.Interaction.ID, core.AgentInteractionResponse{
			Answers: map[string][]string{"q1": {"Blue"}},
		}); err != nil {
			t.Error(err)
		}
	})
	if seen == nil || seen.Kind != core.AgentInteractionUserInput || len(seen.Questions) != 1 {
		t.Fatalf("interaction = %+v", seen)
	}
	q := seen.Questions[0]
	if q.ID != "q1" || q.Question != "Which color?" || q.Header != "Color" || len(q.Options) != 2 || q.Options[1].Label != "Blue" {
		t.Fatalf("question = %+v", q)
	}
	if got := finalText(events); got != `answers: {"Which color?":"Blue"}` {
		t.Fatalf("final = %q", got)
	}
	responses := permissionResponses(t, readFakeLog(t, logPath))
	if len(responses) != 1 || responses[0]["behavior"] != "allow" {
		t.Fatalf("responses = %+v", responses)
	}
}

func TestRelayQuestionCanBeDeclined(t *testing.T) {
	installRelayClaude(t, "ask", "2.1.330")
	sess := startRelaySession(t, relayOn())
	interactive := sess.(core.InteractionResolver)
	events := runTurn(t, context.Background(), sess, "ask me", func(ev *core.Event) {
		if err := interactive.ResolveInteraction(context.Background(), ev.Interaction.ID, core.AgentInteractionResponse{Decision: "decline"}); err != nil {
			t.Error(err)
		}
	})
	if got := finalText(events); got != "declined: The user declined to answer." {
		t.Fatalf("final = %q", got)
	}
}

func TestRelayAnswersUnknownControlRequests(t *testing.T) {
	logPath := installRelayClaude(t, "unknown-control", "2.1.330")
	sess := startRelaySession(t, relayOn())
	events := runTurn(t, context.Background(), sess, "hi", nil)
	if finalText(events) != "answered" {
		t.Fatalf("events = %+v", events)
	}
	found := false
	for _, entry := range readFakeLog(t, logPath) {
		if strings.Contains(string(entry.Stdin), `"request_id":"hook-1"`) && strings.Contains(string(entry.Stdin), `"subtype":"error"`) {
			found = true
		}
	}
	if !found {
		t.Fatal("unknown control request was not answered with an error")
	}
}

// A turn that never asks maps to the same events over either transport.
func TestRelayPlainTurnMatchesOneShotMapping(t *testing.T) {
	installRelayClaude(t, "plain", "2.1.330")
	sess := startRelaySession(t, relayOn())
	events := runTurn(t, context.Background(), sess, "hi", nil)
	var kinds []core.EventType
	for _, ev := range events {
		kinds = append(kinds, ev.Type)
	}
	want := []core.EventType{core.EventOutput, core.EventOutput, core.EventModelResponse, core.EventFinal}
	if !reflect.DeepEqual(kinds, want) {
		t.Fatalf("kinds = %v, want %v", kinds, want)
	}
	usage := eventsOf(events, core.EventModelResponse)[0].Usage
	if usage == nil || usage.InputTokens != 3 || usage.OutputTokens != 2 || usage.RequestedModel != "sonnet" {
		t.Fatalf("usage = %+v", usage)
	}
	if finalText(events) != "hello" || events[0].Text != "hel" {
		t.Fatalf("events = %+v", events)
	}
}

func TestRelayFallsBackOnOlderClaude(t *testing.T) {
	logPath := installRelayClaude(t, "bash", "2.1.329")
	sess := startRelaySession(t, relayOn())
	if _, ok := sess.(core.InteractionResolver); ok {
		t.Fatal("an older claude must keep the one-shot transport")
	}
	events := runTurn(t, context.Background(), sess, "hi", nil)
	if finalText(events) != "legacy: hi" {
		t.Fatalf("events = %+v", events)
	}
	args := turnArgs(readFakeLog(t, logPath))
	if len(args) != 1 || slices.Contains(args[0], "--input-format") || args[0][len(args[0])-1] != "hi" {
		t.Fatalf("args = %v", args)
	}
}

func TestRelayFallsBackOnUnreadableVersion(t *testing.T) {
	installRelayClaude(t, "bash", "unknown")
	if _, ok := startRelaySession(t, relayOn()).(core.InteractionResolver); ok {
		t.Fatal("an unrecognised version must keep the one-shot transport")
	}
}

func TestRelayIsOffByDefault(t *testing.T) {
	logPath := installRelayClaude(t, "bash", "2.1.330")
	sess := startRelaySession(t, map[string]any{"model": "sonnet", "supported_models": []string{"sonnet"}})
	if _, ok := sess.(core.InteractionResolver); ok {
		t.Fatal("the relay must be opt-in")
	}
	runTurn(t, context.Background(), sess, "hi", nil)
	for _, args := range turnArgs(readFakeLog(t, logPath)) {
		if slices.Contains(args, "--input-format") {
			t.Fatal("without the relay a claude older than 2.1.334 keeps the one-shot transport")
		}
	}
}

func TestRelayHealthCheckKeepsOneShot(t *testing.T) {
	installRelayClaude(t, "bash", "2.1.330")
	cfg := relayOn()
	cfg[core.AgentConfigHealthCheck] = true
	if _, ok := startRelaySession(t, cfg).(core.InteractionResolver); ok {
		t.Fatal("health checks keep the one-shot transport")
	}
}

func TestRelayEnvSwitch(t *testing.T) {
	installRelayClaude(t, "bash", "2.1.330")
	sess := startRelaySession(t, map[string]any{"env": map[string]string{permissionRelayEnv: "1"}, "model": "sonnet", "supported_models": []string{"sonnet"}})
	if _, ok := sess.(core.InteractionResolver); !ok {
		t.Fatal("the agent env switch should turn the relay on")
	}
	if permissionRelayRequested(map[string]any{AgentConfigPermissionRelay: false}, map[string]string{permissionRelayEnv: "1"}) {
		t.Fatal("explicit config wins over env")
	}
}

// The relay answers approvals but must not advertise steering it cannot do.
func TestRelayResolvesButDoesNotSteer(t *testing.T) {
	installRelayClaude(t, "bash", "2.1.330")
	sess := startRelaySession(t, relayOn())
	if _, ok := sess.(core.InteractionResolver); !ok {
		t.Fatal("relay session must resolve interactions")
	}
	if _, ok := sess.(core.InteractiveAgentSession); ok {
		t.Fatal("relay session must not claim to steer or interrupt")
	}
}

func TestParseClaudeVersion(t *testing.T) {
	for input, want := range map[string]claudeVersion{
		"2.1.330 (Claude Code)\n": {2, 1, 330},
		"claude 10.0.1":           {10, 0, 1},
	} {
		got, ok := parseClaudeVersion(input)
		if !ok || got != want {
			t.Fatalf("parse(%q) = %v %v", input, got, ok)
		}
	}
	if _, ok := parseClaudeVersion("Claude Code"); ok {
		t.Fatal("parsed a version from nothing")
	}
	if !(claudeVersion{2, 1, 99}).less(claudeVersion{2, 1, 330}) || (claudeVersion{3, 0, 0}).less(claudeVersion{2, 9, 9}) {
		t.Fatal("version ordering")
	}
}

func TestClaudeHighRisk(t *testing.T) {
	scoped := []map[string]any{{"type": "addRules", "behavior": "allow", "rules": []any{}}}
	cases := []struct {
		name    string
		req     canUseToolRequest
		command string
		want    bool
	}{
		{"scoped command", canUseToolRequest{PermissionSuggestions: scoped}, "echo hi > a.txt", false},
		{"nothing to scope", canUseToolRequest{}, "echo hi > a.txt", true},
		{"destructive", canUseToolRequest{PermissionSuggestions: scoped}, "rm -rf build", true},
		{"outside work dir", canUseToolRequest{PermissionSuggestions: scoped, BlockedPath: "/etc/hosts"}, "", true},
		{"inside work dir", canUseToolRequest{PermissionSuggestions: scoped, BlockedPath: "/tmp/work/a.txt"}, "", false},
	}
	for _, tc := range cases {
		if got := claudeHighRisk(tc.req, tc.command, "/tmp/work"); got != tc.want {
			t.Errorf("%s: high risk = %v", tc.name, got)
		}
	}
}
