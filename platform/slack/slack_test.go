package slack

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	slackapi "github.com/slack-go/slack"
	"github.com/slack-go/slack/slackevents"
	"github.com/slack-go/slack/socketmode"
	"github.com/wangning19940904/AgentMux/core"
)

type fakePostCall struct {
	channel string
	options []slackapi.MsgOption
}

type fakeUpdateCall struct {
	channel string
	ts      string
	options []slackapi.MsgOption
}

type fakeReactionCall struct {
	name    string
	channel string
	ts      string
}

type fakeSlackAPI struct {
	mu sync.Mutex

	authResp   *slackapi.AuthTestResponse
	authErr    error
	postCalls  []fakePostCall
	postSeq    int
	postErr    error
	updates    []fakeUpdateCall
	updateErrs []error
	addedRx    []fakeReactionCall
	removedRx  []fakeReactionCall
	addRxErr   error
	remRxErr   error
	uploads    []slackapi.UploadFileV2Parameters
	uploadData [][]byte
	uploadErr  error
	files      map[string][]byte
	fileErr    error
	channels   map[string]*slackapi.Channel
	chanErr    error
	users      map[string]*slackapi.User
	userErr    error
	createdCh  *slackapi.Channel
	createErr  error
	invited    map[string][]string
	inviteErr  error
	views      []struct {
		triggerID string
		view      slackapi.ModalViewRequest
	}
	viewErr error
}

func (fake *fakeSlackAPI) AuthTestContext(ctx context.Context) (*slackapi.AuthTestResponse, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	return fake.authResp, fake.authErr
}

func (fake *fakeSlackAPI) PostMessageContext(ctx context.Context, channelID string, options ...slackapi.MsgOption) (string, string, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.postErr != nil {
		return "", "", fake.postErr
	}
	fake.postSeq++
	ts := fmt.Sprintf("1700000000.%06d", fake.postSeq)
	fake.postCalls = append(fake.postCalls, fakePostCall{channel: channelID, options: append([]slackapi.MsgOption(nil), options...)})
	return channelID, ts, nil
}

func (fake *fakeSlackAPI) UpdateMessageContext(ctx context.Context, channelID, timestamp string, options ...slackapi.MsgOption) (string, string, string, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.updates = append(fake.updates, fakeUpdateCall{channel: channelID, ts: timestamp, options: append([]slackapi.MsgOption(nil), options...)})
	if len(fake.updateErrs) > 0 {
		err := fake.updateErrs[0]
		fake.updateErrs = fake.updateErrs[1:]
		if err != nil {
			return "", "", "", err
		}
	}
	return channelID, timestamp, "", nil
}

func (fake *fakeSlackAPI) AddReactionContext(ctx context.Context, name string, item slackapi.ItemRef) error {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.addedRx = append(fake.addedRx, fakeReactionCall{name: name, channel: item.Channel, ts: item.Timestamp})
	return fake.addRxErr
}

func (fake *fakeSlackAPI) RemoveReactionContext(ctx context.Context, name string, item slackapi.ItemRef) error {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.removedRx = append(fake.removedRx, fakeReactionCall{name: name, channel: item.Channel, ts: item.Timestamp})
	return fake.remRxErr
}

func (fake *fakeSlackAPI) UploadFileV2Context(ctx context.Context, params slackapi.UploadFileV2Parameters) (*slackapi.FileSummary, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.uploadErr != nil {
		return nil, fake.uploadErr
	}
	var payload []byte
	if params.Reader != nil {
		payload, _ = io.ReadAll(params.Reader)
	}
	fake.uploads = append(fake.uploads, params)
	fake.uploadData = append(fake.uploadData, payload)
	return &slackapi.FileSummary{ID: "F1", Title: params.Title}, nil
}

func (fake *fakeSlackAPI) GetFileContext(ctx context.Context, downloadURL string, writer io.Writer) error {
	fake.mu.Lock()
	err := fake.fileErr
	content, ok := fake.files[downloadURL]
	fake.mu.Unlock()
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("not_found")
	}
	_, writeErr := io.Copy(writer, bytes.NewReader(content))
	return writeErr
}

func (fake *fakeSlackAPI) GetConversationInfoContext(ctx context.Context, input *slackapi.GetConversationInfoInput) (*slackapi.Channel, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.chanErr != nil {
		return nil, fake.chanErr
	}
	return fake.channels[input.ChannelID], nil
}

func (fake *fakeSlackAPI) GetUserInfoContext(ctx context.Context, user string) (*slackapi.User, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.userErr != nil {
		return nil, fake.userErr
	}
	return fake.users[user], nil
}

func (fake *fakeSlackAPI) CreateConversationContext(ctx context.Context, params slackapi.CreateConversationParams) (*slackapi.Channel, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.createErr != nil {
		return nil, fake.createErr
	}
	if fake.createdCh != nil {
		return fake.createdCh, nil
	}
	return &slackapi.Channel{GroupConversation: slackapi.GroupConversation{Conversation: slackapi.Conversation{ID: "G_NEW"}, Name: params.ChannelName}}, nil
}

func (fake *fakeSlackAPI) InviteUsersToConversationContext(ctx context.Context, channelID string, users ...string) (*slackapi.Channel, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.inviteErr != nil {
		return nil, fake.inviteErr
	}
	if fake.invited == nil {
		fake.invited = map[string][]string{}
	}
	fake.invited[channelID] = append(fake.invited[channelID], users...)
	return &slackapi.Channel{}, nil
}

func (fake *fakeSlackAPI) OpenViewContext(ctx context.Context, triggerID string, view slackapi.ModalViewRequest) (*slackapi.ViewResponse, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.viewErr != nil {
		return nil, fake.viewErr
	}
	fake.views = append(fake.views, struct {
		triggerID string
		view      slackapi.ModalViewRequest
	}{triggerID: triggerID, view: view})
	return &slackapi.ViewResponse{}, nil
}

func newTestPlatform(t *testing.T, fake *fakeSlackAPI) *Platform {
	t.Helper()
	return &Platform{
		botToken:      "xoxb-test",
		appToken:      "xapp-test",
		api:           fake,
		botUserID:     "U_BOT",
		attachmentDir: t.TempDir(),
	}
}

func TestRuntimeSettingsBlocksExposeNativeSelections(t *testing.T) {
	blocks := slackRuntimeSettingsBlocks(core.RuntimeSettingsPickerState{
		Scope:                 core.RuntimeSettingsScopeConversation,
		Settings:              core.RuntimeSettings{Model: "gpt-5", ReasoningEffort: "high", ServiceTier: "priority", ApprovalMode: core.ApprovalModeManual},
		AgentDefaultsEditable: true,
		Capabilities: core.RuntimeSettingsCapabilities{
			Models:           []core.RuntimeOption{{Value: "gpt-5"}},
			ReasoningEfforts: []core.RuntimeOption{{Value: "high"}},
			ServiceTiers:     []core.RuntimeOption{{Value: "priority"}},
			ApprovalModes:    []core.RuntimeOption{{Value: core.ApprovalModeManual}},
		},
	})
	if len(blocks) != 6 { // summary + scope + model + effort + tier + approval
		t.Fatalf("block count = %d, want 6", len(blocks))
	}
	if text := blocks[0].(*slackapi.SectionBlock).Text.Text; !strings.Contains(text, "模型： `gpt-5`") {
		t.Errorf("picker summary = %q", text)
	}
}

func TestHelpBlocksExposeCommandButtons(t *testing.T) {
	state := core.HelpCardState{
		AgentName: "代码助手", RuntimeName: "codex", Introduction: "你好，我是代码助手。",
		Commands: []core.HelpCommand{
			{Command: "/model", Description: "切换模型", Actionable: true},
			{Command: "/clear", Description: "清除上下文", Actionable: true},
			{Command: "/effort", Description: "切换思考强度"},
		},
	}
	blocks := slackHelpBlocks(state)
	if len(blocks) != 3 {
		t.Fatalf("help block count = %d, want 3", len(blocks))
	}
	intro := blocks[0].(*slackapi.SectionBlock).Text.Text
	for _, want := range []string{"`!help`", "`/amux help`", "*当前运行时：* `codex`"} {
		if !strings.Contains(intro, want) {
			t.Errorf("help intro missing %q in %q", want, intro)
		}
	}
	if text := blocks[1].(*slackapi.SectionBlock).Text.Text; !strings.Contains(text, "`!effort`") {
		t.Errorf("help command list = %q", text)
	}
	actions, ok := blocks[2].(*slackapi.ActionBlock)
	if !ok || actions.Elements == nil || len(actions.Elements.ElementSet) != 2 {
		t.Fatalf("help actions = %#v", blocks[2])
	}
	var values []string
	for _, element := range actions.Elements.ElementSet {
		button, ok := element.(*slackapi.ButtonBlockElement)
		if !ok {
			t.Fatalf("help action is %T", element)
		}
		values = append(values, button.Value)
		if button.Text.Text != "!"+strings.TrimPrefix(button.Value, "/") {
			t.Errorf("help button label %q for action %q", button.Text.Text, button.Value)
		}
	}
	if got := strings.Join(values, ","); got != "/model,/clear" {
		t.Fatalf("help button values = %q", got)
	}
}

func TestBangCommandsPreserveDisplayTextAndAddressing(t *testing.T) {
	for _, tc := range []struct {
		input, want, display string
		mention              bool
	}{
		{"!help", "/help", "!help", false},
		{"<@U_BOT> !MODE", "/mode", "!MODE", true},
		{"!queue\tReview <@U2>\nthen report", "/queue Review <@U2>\nthen report", "!queue\tReview <@U2>\nthen report", false},
		{"!steer-task id", "/steer-task id", "!steer-task id", false},
		{"!important here", "!important here", "!important here", false},
		{"! help", "! help", "! help", false},
		{"I typed !new", "I typed !new", "I typed !new", false},
	} {
		text, display, mentioned, _ := parseInboundSlackText(tc.input, "U_BOT", false)
		if text != tc.want || display != tc.display || mentioned != tc.mention {
			t.Errorf("%q -> (%q, %q, %v)", tc.input, text, display, mentioned)
		}
	}
}

func TestSocketSlashCommandsAckAndRouteOnce(t *testing.T) {
	p := newTestPlatform(t, &fakeSlackAPI{})
	p.project = "project"
	in := make(chan *core.Message, 2)
	var acknowledgements int
	ack := func(req socketmode.Request, payload ...any) {
		acknowledgements++
		if len(in) != 0 || req.EnvelopeID == "" {
			t.Fatal("ack must precede message dispatch")
		}
	}
	for _, tc := range []struct{ channel, args, want string }{
		{"D1", "", "/help"}, {"C1", "queue cancel task-1", "/queue cancel task-1"},
		{"G1", "/MODEL list", "/model list"}, {"D1", "typo", "/help"},
	} {
		t.Run(tc.channel+tc.args, func(t *testing.T) {
			req := &socketmode.Request{EnvelopeID: tc.channel + "-" + tc.args}
			cmd := slackapi.SlashCommand{Command: "/amux", ChannelID: tc.channel, UserID: "U1", Text: tc.args, TriggerID: req.EnvelopeID}
			ev := socketmode.Event{Type: socketmode.EventTypeSlashCommand, Request: req, Data: cmd}
			p.handleEvent(context.Background(), ack, ev, in)
			select {
			case msg := <-in:
				if msg.Text != tc.want || msg.ChatID != tc.channel || msg.ConversationKey != "chat:"+tc.channel ||
					msg.UserID != "U1" || msg.Project != "project" || !msg.MentionedBot || msg.ID != "" || slackThreadTS(msg) != "" {
					t.Fatalf("slash message = %+v", msg)
				}
			default:
				t.Fatal("slash command was not dispatched")
			}
			req.EnvelopeID += "-retry"
			p.handleEvent(context.Background(), ack, ev, in)
			if len(in) != 0 {
				t.Fatal("duplicate slash command dispatched")
			}
		})
	}
	p.handleEvent(context.Background(), ack, socketmode.Event{Type: socketmode.EventTypeSlashCommand, Request: &socketmode.Request{EnvelopeID: "foreign"}, Data: slackapi.SlashCommand{Command: "/other", UserID: "U1", ChannelID: "C1"}}, in)
	if acknowledgements != 9 || len(in) != 0 {
		t.Fatalf("acks = %d; unhandled inbound messages = %d", acknowledgements, len(in))
	}
}

func TestInboundMessageNormalizationAndDedup(t *testing.T) {
	fake := &fakeSlackAPI{}
	platform := newTestPlatform(t, fake)

	dmEvent := slackevents.EventsAPIEvent{
		Type: slackevents.CallbackEvent,
		InnerEvent: slackevents.EventsAPIInnerEvent{
			Data: &slackevents.MessageEvent{
				Channel:     "D123",
				ChannelType: "im",
				User:        "U_ALICE",
				Text:        "hello",
				TimeStamp:   "1700.1",
			},
		},
	}
	dmMsg := platform.messageFromEventsAPI(context.Background(), dmEvent)
	if dmMsg == nil || dmMsg.ChatType != "dm" || dmMsg.Text != "hello" || dmMsg.ThreadID != "" {
		t.Fatalf("dm msg = %+v", dmMsg)
	}

	channelEvent := slackevents.EventsAPIEvent{
		Type: slackevents.CallbackEvent,
		InnerEvent: slackevents.EventsAPIInnerEvent{
			Data: &slackevents.MessageEvent{
				Channel:         "C123",
				ChannelType:     "channel",
				User:            "U_ALICE",
				Text:            "<@U_BOT> /model <!here>",
				TimeStamp:       "1700.2",
				ThreadTimeStamp: "1700.0",
			},
		},
	}
	groupMsg := platform.messageFromEventsAPI(context.Background(), channelEvent)
	if groupMsg == nil || groupMsg.ChatType != "group" || !groupMsg.MentionedBot || !groupMsg.MentionAll {
		t.Fatalf("group msg = %+v", groupMsg)
	}
	if groupMsg.Text != "/model <!here>" || groupMsg.RootID != "1700.0" || groupMsg.ThreadID != "1700.0" {
		t.Fatalf("group text/thread = %+v", groupMsg)
	}

	dupMention := slackevents.EventsAPIEvent{
		Type: slackevents.CallbackEvent,
		InnerEvent: slackevents.EventsAPIInnerEvent{
			Data: &slackevents.AppMentionEvent{
				Channel:         "C123",
				User:            "U_ALICE",
				Text:            "<@U_BOT> /model <!here>",
				TimeStamp:       "1700.2",
				ThreadTimeStamp: "1700.0",
			},
		},
	}
	if dup := platform.messageFromEventsAPI(context.Background(), dupMention); dup != nil {
		t.Fatalf("expected duplicate app_mention to be ignored, got %+v", dup)
	}

	editedEvent := slackevents.EventsAPIEvent{
		Type: slackevents.CallbackEvent,
		InnerEvent: slackevents.EventsAPIInnerEvent{
			Data: &slackevents.MessageEvent{
				Channel:     "C123",
				ChannelType: "channel",
				SubType:     "message_changed",
				User:        "U_ALICE",
				Text:        "edited",
				TimeStamp:   "1700.3",
			},
		},
	}
	if edited := platform.messageFromEventsAPI(context.Background(), editedEvent); edited != nil {
		t.Fatalf("expected edited message to be ignored, got %+v", edited)
	}

	selfEvent := slackevents.EventsAPIEvent{
		Type: slackevents.CallbackEvent,
		InnerEvent: slackevents.EventsAPIInnerEvent{
			Data: &slackevents.MessageEvent{
				Channel:     "C123",
				ChannelType: "channel",
				User:        "U_BOT",
				Text:        "echo",
				TimeStamp:   "1700.4",
			},
		},
	}
	if self := platform.messageFromEventsAPI(context.Background(), selfEvent); self != nil {
		t.Fatalf("expected self message to be ignored, got %+v", self)
	}
}

func TestInboundFileDownloadAttachesLocalPaths(t *testing.T) {
	fake := &fakeSlackAPI{
		files: map[string][]byte{
			"https://files.slack.com/shot.png": []byte("png-bytes"),
			"https://files.slack.com/spec.txt": []byte("hello spec"),
		},
	}
	platform := newTestPlatform(t, fake)

	event := slackevents.EventsAPIEvent{
		Type: slackevents.CallbackEvent,
		InnerEvent: slackevents.EventsAPIInnerEvent{
			Data: &slackevents.MessageEvent{
				Channel:     "D999",
				ChannelType: "im",
				SubType:     "file_share",
				User:        "U_ALICE",
				Text:        "",
				TimeStamp:   "1701.1",
				Files: []slackevents.File{
					{Name: "shot.png", Mimetype: "image/png", Size: 9, URLPrivateDownload: "https://files.slack.com/shot.png"},
					{Name: "spec.txt", Mimetype: "text/plain", Size: 10, URLPrivateDownload: "https://files.slack.com/spec.txt"},
				},
			},
		},
	}
	msg := platform.messageFromEventsAPI(context.Background(), event)
	if msg == nil {
		t.Fatal("expected file-only message to be admitted")
	}
	if msg.Text == "" || len(msg.Attachments) != 2 {
		t.Fatalf("msg = %+v", msg)
	}
	if msg.Attachments[0].Kind != "image" || msg.Attachments[1].Kind != "file" {
		t.Fatalf("attachment kinds = %+v", msg.Attachments)
	}
	for _, attachment := range msg.Attachments {
		if !strings.HasPrefix(attachment.Path, platform.attachmentDir) {
			t.Fatalf("attachment path %q outside dir %q", attachment.Path, platform.attachmentDir)
		}
		if _, err := os.Stat(attachment.Path); err != nil {
			t.Fatalf("downloaded attachment missing: %v", err)
		}
	}
	if filepath.Base(msg.Attachments[0].Path) != "01-shot.png" {
		t.Fatalf("unexpected attachment filename: %q", msg.Attachments[0].Path)
	}
}

func TestInboundFileDownloadErrorPreservesMessageWithNote(t *testing.T) {
	fake := &fakeSlackAPI{fileErr: errors.New("missing_scope")}
	platform := newTestPlatform(t, fake)
	event := slackevents.EventsAPIEvent{
		Type: slackevents.CallbackEvent,
		InnerEvent: slackevents.EventsAPIInnerEvent{
			Data: &slackevents.MessageEvent{
				Channel:     "D999",
				ChannelType: "im",
				SubType:     "file_share",
				User:        "U_ALICE",
				Text:        "看看这个",
				TimeStamp:   "1701.2",
				Files: []slackevents.File{
					{Name: "report.pdf", Mimetype: "application/pdf", Size: 120, URLPrivateDownload: "https://files.slack.com/report.pdf"},
				},
			},
		},
	}
	msg := platform.messageFromEventsAPI(context.Background(), event)
	if msg == nil || !strings.Contains(msg.Text, "看看这个") || !strings.Contains(msg.Text, "files:read") {
		t.Fatalf("msg = %+v", msg)
	}
}

func TestMentionedFileRetainedForEitherEventOrder(t *testing.T) {
	const payload = `{"type":"event_callback","event":{"type":"%s","text":"<@U_BOT> 看图","channel":"C1","user":"U1","ts":"1701.2","thread_ts":"1700.1","files":[{"name":"chart.png","mimetype":"image/png","url_private_download":"https://files.slack.com/chart"}]}}`
	for _, first := range []string{"app_mention", "message"} {
		t.Run(first, func(t *testing.T) {
			p := newTestPlatform(t, &fakeSlackAPI{files: map[string][]byte{"https://files.slack.com/chart": []byte("image")}})
			second := "message"
			if first == second {
				second = "app_mention"
			}
			for i, kind := range []string{first, second} {
				ev, err := slackevents.ParseEvent([]byte(fmt.Sprintf(payload, kind)), slackevents.OptionNoVerifyToken())
				if err != nil {
					t.Fatal(err)
				}
				msg := p.messageFromEventsAPI(context.Background(), ev)
				if i == 0 && (msg == nil || !msg.MentionedBot || msg.ThreadID != "1700.1" || len(msg.Attachments) != 1 || msg.Attachments[0].Kind != "image") {
					t.Fatalf("first %s lost the mentioned image: %+v", kind, msg)
				}
				if i == 1 && msg != nil {
					t.Fatalf("duplicate %s delivered: %+v", kind, msg)
				}
			}
		})
	}
}

func TestMarkdownToMrkdwnAndBalancedChunking(t *testing.T) {
	input := "# 标题\n这是 **加粗** 和 [官网](https://example.com) 以及 `**不改**`\n```go\n**code**\n```"
	got := markdownToMrkdwn(input)
	if !strings.Contains(got, "*标题*") || !strings.Contains(got, "*加粗*") || !strings.Contains(got, "<https://example.com|官网>") {
		t.Fatalf("mrkdwn = %q", got)
	}
	if !strings.Contains(got, "`**不改**`") || !strings.Contains(got, "```\n**code**\n```") {
		t.Fatalf("code spans/fences altered: %q", got)
	}

	longCode := "```go\n" + strings.Repeat("fmt.Println(\"hello world\")\n", 180) + "```"
	chunks, truncated := splitMrkdwnChunks(longCode, 600, 20)
	if truncated || len(chunks) < 2 {
		t.Fatalf("chunks = %d, truncated = %v", len(chunks), truncated)
	}
	for index, chunk := range chunks {
		if len(chunk) > 600 {
			t.Fatalf("chunk %d length %d exceeds 600", index, len(chunk))
		}
		if strings.Count(chunk, "```")%2 != 0 {
			t.Fatalf("chunk %d has unbalanced code fence: %q", index, chunk)
		}
	}
}

func TestSlackProgressMarkupPreservesCodeAndQuotes(t *testing.T) {
	input := "**结果**：`x：*z*`\n---\n> <font color=grey>💭 思考摘要（已折叠）</font>\n> <font color='grey'>最新：**完成**</font>\n```go\n---\n<font color=grey>：**literal**</font>\n```\n示例：`<font color='grey'>`"
	want := "*结果* ： `x：*z*`\n────────\n> 💭 思考摘要（已折叠）\n> 最新： *完成*\n```\n---\n<font color=grey>：**literal**</font>\n```\n示例： `<font color='grey'>`"
	if got := markdownToMrkdwn(input); got != want {
		t.Fatalf("Slack mrkdwn:\n%s\nwant:\n%s", got, want)
	}
}

func TestSlackCardLabelSpacing(t *testing.T) {
	msg := &core.Message{ChatID: "D1", ChatType: "dm"}
	mode := buildConversationModeBlocks(msg, core.ConversationModeState{Private: true, Mode: "chat"})
	picker := slackModelPickerBlocks(core.ModelPickerState{CurrentModel: "codex"})
	approval, _ := buildAgentInteractionBlocks(msg, core.ChannelTask{}, core.ChannelInteraction{}, "accept")
	for _, tc := range []struct {
		block slackapi.Block
		want  string
	}{
		{mode[1], "当前模式： *chat*"}, {picker[0], "*当前模型：* `codex`"}, {approval[1], "*已处理：* 已允许一次"},
	} {
		if got := tc.block.(*slackapi.SectionBlock).Text.Text; !strings.Contains(got, tc.want) {
			t.Errorf("card %q missing %q", got, tc.want)
		}
	}
}

func TestSlackThreadRoutingRules(t *testing.T) {
	if got := slackThreadTS(&core.Message{ChatID: "C1", ChatType: "group", ChatMode: "chat", ConversationKey: "chat:C1", ID: "1.1", ThreadID: "1.0", RootID: "1.0"}); got != "" {
		t.Fatalf("chat mode must reply in main channel, got %q", got)
	}
	if got := slackThreadTS(&core.Message{ChatID: "C1", ChatType: "group", ReplyInThread: true, ID: "1.2", RootID: "1.0", ThreadID: "1.0"}); got != "1.0" {
		t.Fatalf("thread reply must use root ts, got %q", got)
	}
	if got := slackThreadTS(&core.Message{ChatID: "D1", ChatType: "dm", ReplyInThread: true, ID: "2.1"}); got != "2.1" {
		t.Fatalf("private thread mode must anchor at message ts, got %q", got)
	}
	if got := slackThreadTS(&core.Message{ChatID: "D1", ChatType: "dm", ID: "2.2"}); got != "" {
		t.Fatalf("plain dm must not force thread, got %q", got)
	}
}

func TestNowDefaultDoesNotPanic(t *testing.T) {
	platform := &Platform{}
	if platform.now().Before(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected time: %v", platform.now())
	}
}

func TestInboundMentionAndSenderNameResolution(t *testing.T) {
	fake := &fakeSlackAPI{
		users: map[string]*slackapi.User{
			"U_SENDER": {ID: "U_SENDER", RealName: "Moe Winder"},
			"U_ALICE":  {ID: "U_ALICE", Profile: slackapi.UserProfile{DisplayNameNormalized: "Alice Chen"}},
		},
	}
	platform := newTestPlatform(t, fake)

	ev := slackevents.EventsAPIEvent{
		Type: slackevents.CallbackEvent,
		InnerEvent: slackevents.EventsAPIInnerEvent{
			Data: &slackevents.MessageEvent{
				Channel:     "C123",
				ChannelType: "channel",
				User:        "U_SENDER",
				Text:        "<@U_BOT> 请找 <@U_ALICE> 和 <@U_BOB|Bob> 还有 <@U_UNKNOWN> 确认",
				TimeStamp:   "1705.1",
			},
		},
	}
	msg := platform.messageFromEventsAPI(context.Background(), ev)
	if msg == nil {
		t.Fatal("expected inbound message")
	}
	if !msg.MentionedBot || msg.UserName != "Moe Winder" {
		t.Fatalf("mentioned=%v userName=%q", msg.MentionedBot, msg.UserName)
	}
	want := "请找 @Alice Chen 和 @Bob 还有 <@U_UNKNOWN> 确认"
	if msg.Text != want || msg.DisplayText == nil || *msg.DisplayText != want {
		t.Fatalf("resolved text = %q, display = %v; want %q", msg.Text, msg.DisplayText, want)
	}
}
