package slack

import (
	"context"
	"errors"
	"strings"
	"testing"

	slackapi "github.com/slack-go/slack"
	"github.com/wangning19940904/AgentMux/core"
)

func TestApprovalInteractionLifecycleAndRedaction(t *testing.T) {
	fake := &fakeSlackAPI{}
	platform := newTestPlatform(t, fake)
	msg := &core.Message{ID: "1.1", ChatID: "C1", ChatType: "group", ReplyInThread: true}
	task := core.ChannelTask{ID: "task-9", ConversationKey: "root:1.1"}
	interaction := core.ChannelInteraction{
		ID: "int-1", TaskID: "task-9", Nonce: "secret-nonce",
		Request: core.AgentInteraction{
			ID: "int-1", Kind: core.AgentInteractionCommandApproval,
			Title: "允许执行命令", Command: "git status", HighRisk: false,
		},
	}
	ts, err := platform.ReplyAgentInteraction(context.Background(), msg, task, interaction)
	if err != nil || ts == "" {
		t.Fatalf("ReplyAgentInteraction = %q, %v", ts, err)
	}

	blocks, needsModal := buildAgentInteractionBlocks(msg, task, interaction, "")
	if needsModal {
		t.Fatal("command approval should not require modal")
	}
	var acceptVal string
	for _, block := range blocks {
		if actions, ok := block.(*slackapi.ActionBlock); ok {
			for _, elem := range actions.Elements.ElementSet {
				if btn, ok := elem.(*slackapi.ButtonBlockElement); ok && btn.ActionID == "agentmux_interact_accept" {
					acceptVal = btn.Value
				}
			}
		}
	}
	if acceptVal == "" {
		t.Fatal("missing accept button payload")
	}

	cb := slackapi.InteractionCallback{
		Type:      slackapi.InteractionTypeBlockActions,
		ActionTs:  "act-1",
		Channel:   slackapi.Channel{GroupConversation: slackapi.GroupConversation{Conversation: slackapi.Conversation{ID: "C1"}}},
		User:      slackapi.User{ID: "U_ALICE"},
		Container: slackapi.Container{MessageTs: ts, ThreadTs: "1.1"},
		ActionCallback: slackapi.ActionCallbacks{
			BlockActions: []*slackapi.BlockAction{{ActionID: "agentmux_interact_accept", Value: acceptVal, Type: "button"}},
		},
	}
	parsed := platform.messageFromInteractiveCallback(context.Background(), cb)
	if parsed == nil || parsed.AgentInteractionAction == nil {
		t.Fatalf("parsed = %+v", parsed)
	}
	if parsed.AgentInteractionAction.Decision != "accept" || parsed.AgentInteractionAction.Nonce != "secret-nonce" {
		t.Fatalf("action = %+v", parsed.AgentInteractionAction)
	}
	if parsed.InteractionMessageID != ts || parsed.ConversationKey != "root:1.1" {
		t.Fatalf("correlation = %+v", parsed)
	}
	if parsed.Callback != nil && strings.Contains(parsed.Callback.ActionValue, "secret-nonce") {
		t.Fatalf("nonce leaked into callback log: %q", parsed.Callback.ActionValue)
	}

	if err := platform.UpdateAgentInteraction(context.Background(), parsed, interaction, "accept"); err != nil {
		t.Fatalf("UpdateAgentInteraction: %v", err)
	}
	if len(fake.updates) != 1 || fake.updates[0].ts != ts {
		t.Fatalf("updates = %+v", fake.updates)
	}
}

func TestMultiQuestionModalInteractionFlow(t *testing.T) {
	fake := &fakeSlackAPI{}
	platform := newTestPlatform(t, fake)
	msg := &core.Message{ID: "2.1", ChatID: "D1", ChatType: "dm"}
	task := core.ChannelTask{ID: "task-2", ConversationKey: "chat:D1"}
	interaction := core.ChannelInteraction{
		ID: "int-modal", TaskID: "task-2", Nonce: "modal-nonce",
		Request: core.AgentInteraction{
			ID: "int-modal", Kind: core.AgentInteractionUserInput, Title: "需要确认部署配置",
			Questions: []core.InteractionQuestion{
				{ID: "env", Header: "环境", Question: "选择环境", Options: []core.InteractionOption{{Label: "staging"}, {Label: "prod"}}},
				{ID: "note", Header: "备注", Question: "补充说明"},
			},
		},
	}
	ts, err := platform.ReplyAgentInteraction(context.Background(), msg, task, interaction)
	if err != nil {
		t.Fatalf("ReplyAgentInteraction: %v", err)
	}
	openVal := encodeActionPayload(slackActionPayload{
		Kind: slackActionOpenModal, InteractionID: "int-modal", TaskID: "task-2", ChatID: "D1", ChatType: "dm", ConversationKey: "chat:D1",
	})
	openCB := slackapi.InteractionCallback{
		Type:      slackapi.InteractionTypeBlockActions,
		TriggerID: "trig-1",
		Container: slackapi.Container{MessageTs: ts},
		ActionCallback: slackapi.ActionCallbacks{
			BlockActions: []*slackapi.BlockAction{{ActionID: "agentmux_interact_open_modal", Value: openVal, Type: "button"}},
		},
	}
	if got := platform.messageFromInteractiveCallback(context.Background(), openCB); got != nil {
		t.Fatalf("open modal click should not emit message, got %+v", got)
	}
	if len(fake.views) != 1 || fake.views[0].triggerID != "trig-1" {
		t.Fatalf("opened views = %+v", fake.views)
	}

	submitCB := slackapi.InteractionCallback{
		Type:     slackapi.InteractionTypeViewSubmission,
		ActionTs: "sub-1",
		User:     slackapi.User{ID: "U_ALICE"},
		View: slackapi.View{
			CallbackID:      slackModalCallbackID,
			PrivateMetadata: fake.views[0].view.PrivateMetadata,
			State: &slackapi.ViewState{
				Values: map[string]map[string]slackapi.BlockAction{
					"q_env":  {"answer": {SelectedOption: slackapi.OptionBlockObject{Value: "1"}}},
					"q_note": {"answer": {Value: "go ahead"}},
				},
			},
		},
	}
	submitted := platform.messageFromInteractiveCallback(context.Background(), submitCB)
	if submitted == nil || submitted.AgentInteractionAction == nil {
		t.Fatalf("submitted = %+v", submitted)
	}
	answers := submitted.AgentInteractionAction.Answers
	if len(answers["env"]) != 1 || answers["env"][0] != "prod" {
		t.Fatalf("env answer = %+v, want [prod]", answers["env"])
	}
	if len(answers["note"]) != 1 || answers["note"][0] != "go ahead" {
		t.Fatalf("note answer = %+v, want [go ahead]", answers["note"])
	}
	if submitted.InteractionMessageID != ts || submitted.ConversationKey != "chat:D1" {
		t.Fatalf("modal metadata = %+v", submitted)
	}
}

func TestQueueModeAndSettingsCallbacks(t *testing.T) {
	fake := &fakeSlackAPI{}
	platform := newTestPlatform(t, fake)
	msg := &core.Message{ID: "3.1", ChatID: "C3", ChatType: "group"}
	task := core.ChannelTask{ID: "q1", ControlNonce: "qn1", Status: core.ChannelTaskQueued, QueuePosition: 1, CanSteer: true, ConversationKey: "chat:C3"}

	cardID, err := platform.ReplyQueueTask(context.Background(), msg, task, "next question")
	if err != nil || cardID == "" {
		t.Fatalf("ReplyQueueTask create = %q, %v", cardID, err)
	}
	task.ControlCardID = cardID
	task.Status = core.ChannelTaskCancelled
	if _, err := platform.ReplyQueueTask(context.Background(), msg, task, "next question"); err != nil {
		t.Fatalf("ReplyQueueTask update: %v", err)
	}
	if len(fake.updates) != 1 || fake.updates[0].ts != cardID {
		t.Fatalf("queue updates = %+v", fake.updates)
	}

	modeVal := encodeActionPayload(slackActionPayload{Kind: slackActionMode, Mode: "new-topic", UserID: "U_ALICE", ChatID: "C3", ChatType: "group"})
	modeMsg := platform.messageFromInteractiveCallback(context.Background(), slackapi.InteractionCallback{
		Type:      slackapi.InteractionTypeBlockActions,
		ActionTs:  "m-1",
		User:      slackapi.User{ID: "U_ALICE"},
		Container: slackapi.Container{MessageTs: "3.2", ThreadTs: "3.0"},
		ActionCallback: slackapi.ActionCallbacks{
			BlockActions: []*slackapi.BlockAction{{ActionID: "agentmux_mode_new-topic", Value: modeVal, Type: "button"}},
		},
	})
	if modeMsg == nil || modeMsg.ConversationModeAction == nil || modeMsg.ConversationModeAction.Mode != "new-topic" || modeMsg.ThreadID != "3.0" {
		t.Fatalf("mode callback = %+v", modeMsg)
	}

	settingsMsg := &core.Message{ID: "act-9", InteractionMessageID: "picker-ts", ChatID: "C3"}
	if err := platform.UpdateRuntimeSettingsPicker(context.Background(), settingsMsg, core.RuntimeSettingsPickerState{}); err != nil {
		t.Fatalf("UpdateRuntimeSettingsPicker: %v", err)
	}
	if fake.updates[len(fake.updates)-1].ts != "picker-ts" {
		t.Fatalf("settings update used wrong ts: %q", fake.updates[len(fake.updates)-1].ts)
	}
}

func TestConversationPermissionsAndGroupCreationFallback(t *testing.T) {
	fake := &fakeSlackAPI{
		channels: map[string]*slackapi.Channel{
			"C1": {GroupConversation: slackapi.GroupConversation{Creator: "U_CREATOR"}},
		},
		users: map[string]*slackapi.User{
			"U_ADMIN": {ID: "U_ADMIN", IsAdmin: true},
			"U_USER":  {ID: "U_USER", IsAdmin: false},
		},
	}
	platform := newTestPlatform(t, fake)

	if ok, err := platform.CanManageConversationChat(context.Background(), "C1", "U_CREATOR"); err != nil || !ok {
		t.Fatalf("creator should manage channel: %v, %v", ok, err)
	}
	if ok, err := platform.CanManageConversationChat(context.Background(), "C1", "U_ADMIN"); err != nil || !ok {
		t.Fatalf("workspace admin should manage channel: %v, %v", ok, err)
	}
	if ok, err := platform.CanManageConversationChat(context.Background(), "C1", "U_USER"); err != nil || ok {
		t.Fatalf("regular user should not manage channel: %v, %v", ok, err)
	}

	channelID, err := platform.CreateConversationGroup(context.Background(), "U_USER", "Fix Login Bug!", "k1")
	if err != nil || channelID != "G_NEW" || len(fake.invited["G_NEW"]) != 1 || fake.invited["G_NEW"][0] != "U_USER" {
		t.Fatalf("CreateConversationGroup = %q, %v, invited=%+v", channelID, err, fake.invited)
	}

	fake.createErr = errors.New("missing_scope")
	_, err = platform.CreateConversationGroup(context.Background(), "U_USER", "Another", "k2")
	var rejected *core.ConversationGroupRejectedError
	if !errors.As(err, &rejected) {
		t.Fatalf("expected ConversationGroupRejectedError, got %T: %v", err, err)
	}
}
