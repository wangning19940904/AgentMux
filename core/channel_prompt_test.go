package core

import (
	"strings"
	"testing"
)

func TestChannelMessageForAgentInjectsFeishuMetadata(t *testing.T) {
	msg := &Message{
		ID:           "om_1",
		ChatID:       "oc_1",
		ChatType:     "group",
		ChannelID:    "c1",
		UserID:       "ou_sender",
		Text:         "@机器人 帮我处理\n这个问题",
		MentionedBot: true,
		MentionAll:   false,
		Platform:     "feishu",
		Project:      "channel:c1",
	}

	got := channelMessageForAgent(Channel{Type: "feishu"}, msg)
	want := feishuMessagePromptIntro + "\n\n" + channelInteractionContract + `

{"message_id":"om_1","chat_id":"oc_1","chat_type":"group","channel_id":"c1","conversation_key":"root:om_1","delivery_cli":"amux","sender_open_id":"ou_sender","text":"@机器人 帮我处理\n这个问题","mentioned_bot":true,"mention_all":false,"platform":"feishu","project":"channel:c1"}`
	if got == msg {
		t.Fatal("Feishu Agent message must be a copy")
	}
	if got.Text != want {
		t.Fatalf("Agent prompt = %q, want %q", got.Text, want)
	}
	if msg.Text != "@机器人 帮我处理\n这个问题" {
		t.Fatalf("original message text was mutated: %q", msg.Text)
	}
	if got.DisplayText == nil || *got.DisplayText != msg.Text || msg.DisplayText != nil {
		t.Fatalf("original question was not preserved for display: %+v", got)
	}
}

func TestChannelMessageForAgentPreservesDisplayText(t *testing.T) {
	for _, displayText := range []string{"记账打车 32", ""} {
		msg := &Message{Text: "@_user_1 " + displayText, DisplayText: &displayText}
		got := channelMessageForAgent(Channel{Type: "lark"}, msg)
		if got.DisplayText == nil || *got.DisplayText != displayText {
			t.Fatalf("display text = %v, want %q", got.DisplayText, displayText)
		}
	}
	got := channelMessageForAgent(Channel{Type: "feishu"}, &Message{Images: [][]byte{{1}}})
	if got.DisplayText == nil || *got.DisplayText != "" {
		t.Fatalf("image-only question lost its empty display text: %+v", got)
	}
}

func TestChannelMessageForAgentLeavesOtherChannelsUnchanged(t *testing.T) {
	msg := &Message{Text: "hello", Platform: "telegram"}
	if got := channelMessageForAgent(Channel{Type: "telegram"}, msg); got != msg {
		t.Fatalf("non-Feishu message was copied or changed: %+v", got)
	}
}

func TestChannelDefaultMessagePromptMatchesRuntimePrefix(t *testing.T) {
	want := feishuMessagePromptIntro + "\n\n" + channelInteractionContract
	for _, channelType := range []string{"feishu", "lark"} {
		if got := ChannelDefaultMessagePrompt(Channel{Type: channelType}); got != want {
			t.Fatalf("%s default prompt = %q, want %q", channelType, got, want)
		}
	}
	wantSlack := slackMessagePromptIntro + "\n\n" + channelInteractionContract
	if got := ChannelDefaultMessagePrompt(Channel{Type: "slack"}); got != wantSlack {
		t.Fatalf("slack default prompt = %q, want %q", got, wantSlack)
	}
	if got := ChannelDefaultMessagePrompt(Channel{Type: "telegram"}); got != "" {
		t.Fatalf("telegram default prompt = %q, want empty", got)
	}
}

func TestChannelMessageForAgentInjectsSlackMetadataAndExtractsText(t *testing.T) {
	msg := &Message{
		ID:           "1700.1",
		ChatID:       "C123",
		ChatType:     "group",
		ChannelID:    "ch-slack",
		UserID:       "U_ALICE",
		Text:         "check the build",
		MentionedBot: true,
		Platform:     "slack",
		Project:      "channel:ch-slack",
	}
	got := channelMessageForAgent(Channel{Type: "slack"}, msg)
	if got == msg || !strings.HasPrefix(got.Text, slackMessagePromptIntro) {
		t.Fatalf("slack prompt = %q", got.Text)
	}
	if extracted := ChannelPromptUserText(got.Text); extracted != "check the build" {
		t.Fatalf("ChannelPromptUserText = %q, want %q", extracted, "check the build")
	}
}

func TestChannelInteractionContractRequiresSplitFlow(t *testing.T) {
	for _, want := range []string{"禁止在 shell 前台阻塞", "request_user_input", "已完成", "<delivery_cli> send --channel-id", "统一 turn 超时"} {
		if !strings.Contains(channelInteractionContract, want) {
			t.Fatalf("channel interaction contract missing %q", want)
		}
	}
}

func TestChannelDeliveryCLIPathForDesktopAndDaemon(t *testing.T) {
	desktopExecutable := "/Applications/AgentMux.app/Contents/MacOS/AgentMux"
	wantDesktop := "/Applications/AgentMux.app/Contents/Resources/agentmux-remote/amux-darwin-arm64"
	gotDesktop := channelDeliveryCLIPathFor(desktopExecutable, "darwin", "arm64", func(path string) bool {
		return path == wantDesktop
	})
	if gotDesktop != wantDesktop {
		t.Fatalf("desktop delivery CLI = %q, want %q", gotDesktop, wantDesktop)
	}
	if got := channelDeliveryCLIPathFor("/home/tiger/.agentmux/bin/amux", "linux", "amd64", func(string) bool { return false }); got != "/home/tiger/.agentmux/bin/amux" {
		t.Fatalf("daemon delivery CLI = %q", got)
	}
}
