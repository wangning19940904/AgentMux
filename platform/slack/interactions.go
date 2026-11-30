package slack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	slackapi "github.com/slack-go/slack"
	"github.com/wangning19940904/AgentMux/core"
)

const (
	slackActionTaskStop    = "task_stop"
	slackActionFeedback    = "feedback"
	slackActionSession     = "session"
	slackActionQueue       = "queue"
	slackActionMode        = "mode"
	slackActionModelSelect = "model_select"
	slackActionModelReset  = "model_reset"
	slackActionInteract    = "interaction"
	slackActionOpenModal   = "open_modal"

	slackModalCallbackID = "agentmux_interaction_modal"
)

var slackChannelSlugRe = regexp.MustCompile(`[^a-z0-9]+`)

type slackActionPayload struct {
	Kind            string `json:"t"`
	TaskID          string `json:"tid,omitempty"`
	InteractionID   string `json:"iid,omitempty"`
	Nonce           string `json:"n,omitempty"`
	Action          string `json:"a,omitempty"`
	Semantic        string `json:"sem,omitempty"`
	Decision        string `json:"d,omitempty"`
	QuestionID      string `json:"qid,omitempty"`
	Answer          string `json:"ans,omitempty"`
	Mode            string `json:"m,omitempty"`
	UserID          string `json:"u,omitempty"`
	Value           string `json:"v,omitempty"`
	ChatID          string `json:"c,omitempty"`
	ChatType        string `json:"ct,omitempty"`
	ConversationKey string `json:"ck,omitempty"`
}

type pendingModalInteraction struct {
	interaction     core.ChannelInteraction
	taskID          string
	chatID          string
	chatType        string
	conversationKey string
	messageTS       string
	createdAt       time.Time
}

type slackModalMetadata struct {
	InteractionID   string `json:"iid"`
	TaskID          string `json:"tid"`
	Nonce           string `json:"n"`
	ChatID          string `json:"c"`
	ChatType        string `json:"ct"`
	ConversationKey string `json:"ck"`
	MessageTS       string `json:"ts"`
}

type cachedConversationInfo struct {
	channel *slackapi.Channel
	at      time.Time
}

type cachedUserAdmin struct {
	admin bool
	at    time.Time
}

func encodeActionPayload(payload slackActionPayload) string {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

func (platform *Platform) ReplyAgentInteraction(ctx context.Context, msg *core.Message, task core.ChannelTask, interaction core.ChannelInteraction) (string, error) {
	if msg == nil || msg.ChatID == "" {
		return "", fmt.Errorf("slack: empty chat id")
	}
	blocks, needsModal := buildAgentInteractionBlocks(msg, task, interaction, "")
	fallback := strings.TrimSpace(interaction.Request.Title)
	if fallback == "" {
		fallback = "Agent 需要确认"
	}
	options := append([]slackapi.MsgOption{
		slackapi.MsgOptionText(fallback, false),
		slackapi.MsgOptionBlocks(blocks...),
	}, threadOptions(msg)...)
	channelID, ts, err := platform.slackAPI().PostMessageContext(ctx, msg.ChatID, options...)
	if err != nil {
		return "", fmt.Errorf("slack interaction card: %w", err)
	}
	if channelID == "" {
		channelID = msg.ChatID
	}
	platform.recordMessageChat(ts, channelID)
	if needsModal {
		platform.storePendingModal(pendingModalInteraction{
			interaction:     interaction,
			taskID:          task.ID,
			chatID:          channelID,
			chatType:        msg.ChatType,
			conversationKey: task.ConversationKey,
			messageTS:       ts,
			createdAt:       platform.now(),
		})
	}
	return ts, nil
}

func (platform *Platform) UpdateAgentInteraction(ctx context.Context, msg *core.Message, interaction core.ChannelInteraction, outcome string) error {
	if msg == nil || msg.ChatID == "" {
		return fmt.Errorf("slack: missing interaction chat id")
	}
	messageTS := strings.TrimSpace(msg.InteractionMessageID)
	if messageTS == "" {
		messageTS = strings.TrimSpace(msg.ID)
	}
	if messageTS == "" {
		return fmt.Errorf("slack: missing interaction message ts")
	}
	platform.modals.Delete(interaction.ID)
	blocks, _ := buildAgentInteractionBlocks(msg, core.ChannelTask{}, interaction, outcome)
	_, _, _, err := platform.slackAPI().UpdateMessageContext(ctx, msg.ChatID, messageTS,
		slackapi.MsgOptionText(interactionOutcomeLabel(outcome), false),
		slackapi.MsgOptionBlocks(blocks...),
	)
	if err != nil {
		return fmt.Errorf("slack update interaction card: %w", err)
	}
	return nil
}

func (platform *Platform) ReplyQueueTask(ctx context.Context, msg *core.Message, task core.ChannelTask, text string) (string, error) {
	if msg == nil || msg.ChatID == "" {
		return "", fmt.Errorf("slack: empty chat id")
	}
	blocks := buildQueueTaskBlocks(msg, task, text)
	fallback := fmt.Sprintf("等待队列：%s", task.ID)
	if task.ControlCardID != "" && task.ControlCardID != "text" {
		_, _, _, err := platform.slackAPI().UpdateMessageContext(ctx, msg.ChatID, task.ControlCardID,
			slackapi.MsgOptionText(fallback, false),
			slackapi.MsgOptionBlocks(blocks...),
		)
		if err != nil {
			return "", fmt.Errorf("slack update queue card: %w", err)
		}
		return task.ControlCardID, nil
	}
	options := append([]slackapi.MsgOption{
		slackapi.MsgOptionText(fallback, false),
		slackapi.MsgOptionBlocks(blocks...),
	}, threadOptions(msg)...)
	channelID, ts, err := platform.slackAPI().PostMessageContext(ctx, msg.ChatID, options...)
	if err != nil {
		return "", fmt.Errorf("slack post queue card: %w", err)
	}
	if channelID == "" {
		channelID = msg.ChatID
	}
	platform.recordMessageChat(ts, channelID)
	return ts, nil
}

func (platform *Platform) ReplyConversationMode(ctx context.Context, msg *core.Message, state core.ConversationModeState) error {
	if msg == nil || msg.ChatID == "" {
		return fmt.Errorf("slack: empty chat id")
	}
	options := append([]slackapi.MsgOption{
		slackapi.MsgOptionText("当前模式："+state.Mode, false),
		slackapi.MsgOptionBlocks(buildConversationModeBlocks(msg, state)...),
	}, threadOptions(msg)...)
	_, _, err := platform.slackAPI().PostMessageContext(ctx, msg.ChatID, options...)
	if err != nil {
		return fmt.Errorf("slack conversation mode card: %w", err)
	}
	return nil
}

func (platform *Platform) ConversationChat(ctx context.Context, channelID string) (core.ConversationChatInfo, error) {
	channel, err := platform.conversationInfo(ctx, channelID, false)
	if err != nil {
		return core.ConversationChatInfo{}, nil
	}
	return core.ConversationChatInfo{Topic: false, OwnerID: channel.Creator}, nil
}

func (platform *Platform) CanManageConversationChat(ctx context.Context, channelID, userID string) (bool, error) {
	if channelID == "" || userID == "" {
		return false, nil
	}
	if channel, err := platform.conversationInfo(ctx, channelID, true); err == nil && channel != nil {
		if channel.Creator != "" && channel.Creator == userID {
			return true, nil
		}
	}
	if admin, err := platform.isWorkspaceAdmin(ctx, userID); err == nil && admin {
		return true, nil
	}
	return false, nil
}

func (platform *Platform) CreateConversationGroup(ctx context.Context, userID, title, key string) (string, error) {
	if strings.TrimSpace(userID) == "" {
		return "", &core.ConversationGroupRejectedError{Reason: "missing user id"}
	}
	channelName := buildSlackPrivateChannelName(title, key)
	created, err := platform.slackAPI().CreateConversationContext(ctx, slackapi.CreateConversationParams{
		ChannelName: channelName,
		IsPrivate:   true,
	})
	if err != nil {
		if isPermanentSlackGroupError(err) {
			return "", &core.ConversationGroupRejectedError{Reason: err.Error()}
		}
		return "", err
	}
	if created == nil || created.ID == "" {
		return "", fmt.Errorf("slack create conversation: missing channel id")
	}
	if _, inviteErr := platform.slackAPI().InviteUsersToConversationContext(ctx, created.ID, userID); inviteErr != nil {
		return "", &core.ConversationGroupRejectedError{Reason: fmt.Sprintf("invite user failed: %v", inviteErr)}
	}
	return created.ID, nil
}

func buildSlackPrivateChannelName(title, key string) string {
	digest := sha256.Sum256([]byte(key))
	suffix := hex.EncodeToString(digest[:4])
	slug := strings.ToLower(strings.TrimSpace(title))
	slug = slackChannelSlugRe.ReplaceAllString(slug, "-")
	slug = strings.Trim(slug, "-")
	if len(slug) > 50 {
		slug = strings.TrimRight(slug[:50], "-")
	}
	if slug == "" {
		return "amux-" + suffix
	}
	return "amux-" + slug + "-" + suffix
}

func isPermanentSlackGroupError(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	for _, token := range []string{"missing_scope", "restricted_action", "name_taken", "invalid_name", "not_allowed", "no_permission", "is_archived"} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

func (platform *Platform) conversationInfo(ctx context.Context, channelID string, fresh bool) (*slackapi.Channel, error) {
	if !fresh {
		if cached, ok := platform.chatInfo.Load(channelID); ok {
			entry := cached.(cachedConversationInfo)
			if platform.now().Sub(entry.at) < time.Minute {
				return entry.channel, nil
			}
		}
	}
	info, err := platform.slackAPI().GetConversationInfoContext(ctx, &slackapi.GetConversationInfoInput{ChannelID: channelID})
	if err != nil {
		return nil, err
	}
	if info == nil {
		return nil, fmt.Errorf("slack conversation info: empty response")
	}
	platform.chatInfo.Store(channelID, cachedConversationInfo{channel: info, at: platform.now()})
	return info, nil
}

func (platform *Platform) isWorkspaceAdmin(ctx context.Context, userID string) (bool, error) {
	if cached, ok := platform.userAdmin.Load(userID); ok {
		entry := cached.(cachedUserAdmin)
		if platform.now().Sub(entry.at) < time.Minute {
			return entry.admin, nil
		}
	}
	user, err := platform.slackAPI().GetUserInfoContext(ctx, userID)
	if err != nil {
		return false, err
	}
	admin := user != nil && (user.IsAdmin || user.IsOwner || user.IsPrimaryOwner)
	platform.userAdmin.Store(userID, cachedUserAdmin{admin: admin, at: platform.now()})
	return admin, nil
}

func (platform *Platform) storePendingModal(item pendingModalInteraction) {
	now := platform.now()
	platform.modals.Range(func(key, value any) bool {
		entry, ok := value.(pendingModalInteraction)
		if !ok || now.Sub(entry.createdAt) > 30*time.Minute {
			platform.modals.Delete(key)
		}
		return true
	})
	platform.modals.Store(item.interaction.ID, item)
}

func buildAgentInteractionBlocks(msg *core.Message, task core.ChannelTask, interaction core.ChannelInteraction, outcome string) ([]slackapi.Block, bool) {
	request := interaction.Request
	title := strings.TrimSpace(request.Title)
	if title == "" {
		title = "Agent 需要确认"
	}
	blocks := []slackapi.Block{
		slackapi.NewHeaderBlock(slackapi.NewTextBlockObject(slackapi.PlainTextType, truncateRunes(title, maxSlackHeaderRunes), true, false)),
	}
	if outcome != "" {
		blocks = append(blocks, slackapi.NewSectionBlock(
			slackapi.NewTextBlockObject(slackapi.MarkdownType, "*已处理：* "+interactionOutcomeLabel(outcome), false, false),
			nil, nil,
		))
		return blocks, false
	}

	detail := strings.TrimSpace(request.Description)
	if request.Command != "" {
		command := request.Command
		if len(command) > 2400 {
			command = command[:2400] + "…"
		}
		detail = "```\n" + command + "\n```"
	}
	if request.Reason != "" {
		if detail != "" {
			detail += "\n"
		}
		detail += request.Reason
	}
	if request.Cwd != "" {
		detail += "\n\n工作目录： `" + request.Cwd + "`"
	}
	if request.HighRisk {
		detail += "\n\n:warning: *高风险操作：只能逐次允许。*"
	}
	if detail != "" {
		detailBlocks, _ := mrkdwnSectionBlocks(detail, 10)
		blocks = append(blocks, detailBlocks...)
	}

	if request.Kind == core.AgentInteractionUserInput {
		questionBlocks, needsModal := buildInteractionQuestionBlocks(msg, task, interaction)
		blocks = append(blocks, questionBlocks...)
		return blocks, needsModal
	}

	onceButton := slackapi.NewButtonBlockElement(
		"agentmux_interact_accept",
		encodeActionPayload(interactionPayload(msg, task, interaction, "accept", "", "")),
		slackapi.NewTextBlockObject(slackapi.PlainTextType, "允许一次", false, false),
	).WithStyle(slackapi.StylePrimary)
	declineButton := slackapi.NewButtonBlockElement(
		"agentmux_interact_decline",
		encodeActionPayload(interactionPayload(msg, task, interaction, "decline", "", "")),
		slackapi.NewTextBlockObject(slackapi.PlainTextType, "拒绝", false, false),
	).WithStyle(slackapi.StyleDanger)
	buttons := []slackapi.BlockElement{onceButton}
	if !request.HighRisk {
		sessionButton := slackapi.NewButtonBlockElement(
			"agentmux_interact_session",
			encodeActionPayload(interactionPayload(msg, task, interaction, "acceptForSession", "", "")),
			slackapi.NewTextBlockObject(slackapi.PlainTextType, "本会话允许", false, false),
		)
		sessionButton.Confirm = slackapi.NewConfirmationBlockObject(
			slackapi.NewTextBlockObject(slackapi.PlainTextType, "确认本会话允许", false, false),
			slackapi.NewTextBlockObject(slackapi.PlainTextType, "仅当前 AgentMux 会话有效，重启后失效。", false, false),
			slackapi.NewTextBlockObject(slackapi.PlainTextType, "确认允许", false, false),
			slackapi.NewTextBlockObject(slackapi.PlainTextType, "取消", false, false),
		)
		buttons = append(buttons, sessionButton)
	}
	buttons = append(buttons, declineButton)
	blocks = append(blocks, slackapi.NewActionBlock("agentmux_interact_actions", buttons...))
	return blocks, false
}

func buildInteractionQuestionBlocks(msg *core.Message, task core.ChannelTask, interaction core.ChannelInteraction) ([]slackapi.Block, bool) {
	request := interaction.Request
	for _, question := range request.Questions {
		if question.Secret {
			return []slackapi.Block{
				slackapi.NewSectionBlock(
					slackapi.NewTextBlockObject(slackapi.MarkdownType, ":lock: 此问题包含敏感输入，只能在本机 AgentMux 控制台处理。", false, false),
					nil, nil,
				),
			}, false
		}
	}
	if len(request.Questions) == 1 && len(request.Questions[0].Options) > 0 && !request.Questions[0].Other {
		question := request.Questions[0]
		prompt := question.Question
		if strings.TrimSpace(question.Header) != "" {
			prompt = "*" + question.Header + "*\n" + prompt
		}
		blocks, _ := mrkdwnSectionBlocks(prompt, 4)
		buttons := make([]slackapi.BlockElement, 0, len(question.Options))
		for index, option := range question.Options {
			buttons = append(buttons, slackapi.NewButtonBlockElement(
				fmt.Sprintf("agentmux_interact_opt_%d", index),
				encodeActionPayload(interactionPayload(msg, task, interaction, "answer", question.ID, option.Label)),
				slackapi.NewTextBlockObject(slackapi.PlainTextType, truncateRunes(option.Label, maxSlackButtonRunes), false, false),
			))
		}
		for start := 0; start < len(buttons); start += 5 {
			end := min(start+5, len(buttons))
			blocks = append(blocks, slackapi.NewActionBlock(fmt.Sprintf("agentmux_interact_opts_%d", start/5), buttons[start:end]...))
		}
		return blocks, false
	}

	var summary strings.Builder
	for index, question := range request.Questions {
		if index > 0 {
			summary.WriteString("\n\n")
		}
		if strings.TrimSpace(question.Header) != "" {
			summary.WriteString("*" + question.Header + "*\n")
		}
		summary.WriteString(question.Question)
	}
	blocks, _ := mrkdwnSectionBlocks(summary.String(), 8)
	openModalButton := slackapi.NewButtonBlockElement(
		"agentmux_interact_open_modal",
		encodeActionPayload(slackActionPayload{
			Kind:            slackActionOpenModal,
			InteractionID:   interaction.ID,
			TaskID:          task.ID,
			ChatID:          msg.ChatID,
			ChatType:        msg.ChatType,
			ConversationKey: task.ConversationKey,
		}),
		slackapi.NewTextBlockObject(slackapi.PlainTextType, "填写回答", false, false),
	).WithStyle(slackapi.StylePrimary)
	declineButton := slackapi.NewButtonBlockElement(
		"agentmux_interact_decline",
		encodeActionPayload(interactionPayload(msg, task, interaction, "cancel", "", "")),
		slackapi.NewTextBlockObject(slackapi.PlainTextType, "取消", false, false),
	).WithStyle(slackapi.StyleDanger)
	blocks = append(blocks, slackapi.NewActionBlock("agentmux_interact_modal_actions", openModalButton, declineButton))
	return blocks, true
}

func buildInteractionModalView(pending pendingModalInteraction) slackapi.ModalViewRequest {
	request := pending.interaction.Request
	title := truncateRunes(request.Title, maxSlackModalTitle)
	if title == "" {
		title = "Agent 需要补充信息"
	}
	blocks := make([]slackapi.Block, 0, len(request.Questions)*2)
	for index, question := range request.Questions {
		if question.Secret {
			continue
		}
		blockID := "q_" + question.ID
		label := strings.TrimSpace(question.Header)
		if label == "" {
			label = fmt.Sprintf("问题 %d", index+1)
		}
		hint := strings.TrimSpace(question.Question)
		var hintObj *slackapi.TextBlockObject
		if hint != "" {
			hintObj = slackapi.NewTextBlockObject(slackapi.PlainTextType, truncateRunes(hint, 1900), false, false)
		}
		var element slackapi.BlockElement
		if len(question.Options) > 0 && !question.Other {
			options := make([]*slackapi.OptionBlockObject, 0, len(question.Options))
			for optIdx, option := range question.Options {
				optLabel := truncateRunes(option.Label, maxSlackOptionRunes)
				optVal := fmt.Sprintf("%d", optIdx)
				options = append(options, slackapi.NewOptionBlockObject(
					optVal,
					slackapi.NewTextBlockObject(slackapi.PlainTextType, optLabel, false, false),
					nil,
				))
			}
			element = slackapi.NewOptionsSelectBlockElement(
				"static_select",
				slackapi.NewTextBlockObject(slackapi.PlainTextType, "请选择", false, false),
				"answer",
				options...,
			)
		} else {
			placeholder := "请输入答案"
			if len(question.Options) > 0 {
				labels := make([]string, 0, len(question.Options))
				for _, option := range question.Options {
					labels = append(labels, option.Label)
				}
				placeholder = truncateRunes("可选："+strings.Join(labels, " / "), 140)
			}
			input := slackapi.NewPlainTextInputBlockElement(
				slackapi.NewTextBlockObject(slackapi.PlainTextType, placeholder, false, false),
				"answer",
			)
			input.Multiline = true
			element = input
		}
		blocks = append(blocks, slackapi.NewInputBlock(
			blockID,
			slackapi.NewTextBlockObject(slackapi.PlainTextType, truncateRunes(label, 1900), false, false),
			hintObj,
			element,
		))
	}
	meta, _ := json.Marshal(slackModalMetadata{
		InteractionID:   pending.interaction.ID,
		TaskID:          pending.taskID,
		Nonce:           pending.interaction.Nonce,
		ChatID:          pending.chatID,
		ChatType:        pending.chatType,
		ConversationKey: pending.conversationKey,
		MessageTS:       pending.messageTS,
	})
	return slackapi.ModalViewRequest{
		Type:            slackapi.VTModal,
		CallbackID:      slackModalCallbackID,
		Title:           slackapi.NewTextBlockObject(slackapi.PlainTextType, title, false, false),
		Submit:          slackapi.NewTextBlockObject(slackapi.PlainTextType, "提交", false, false),
		Close:           slackapi.NewTextBlockObject(slackapi.PlainTextType, "取消", false, false),
		PrivateMetadata: string(meta),
		Blocks:          slackapi.Blocks{BlockSet: blocks},
	}
}

func interactionPayload(msg *core.Message, task core.ChannelTask, interaction core.ChannelInteraction, decision, questionID, answer string) slackActionPayload {
	return slackActionPayload{
		Kind:            slackActionInteract,
		InteractionID:   interaction.ID,
		TaskID:          task.ID,
		Nonce:           interaction.Nonce,
		Decision:        decision,
		QuestionID:      questionID,
		Answer:          answer,
		ChatID:          msg.ChatID,
		ChatType:        msg.ChatType,
		ConversationKey: task.ConversationKey,
	}
}

func interactionOutcomeLabel(outcome string) string {
	switch outcome {
	case "accept":
		return "已允许一次"
	case "acceptForSession":
		return "本会话已允许"
	case "decline", "cancel":
		return "已拒绝"
	case "expired":
		return "已过期"
	case "answered":
		return "已提交"
	default:
		return outcome
	}
}

func buildQueueTaskBlocks(msg *core.Message, task core.ChannelTask, text string) []slackapi.Block {
	title := "等待执行"
	detail := ""
	switch task.Status {
	case core.ChannelTaskQueued:
		detail = fmt.Sprintf("排队第 %d 项 · 当前任务结束后自动执行", task.QueuePosition)
	case core.ChannelTaskRunning, core.ChannelTaskWaitingInput:
		title = "执行中"
	case core.ChannelTaskSteering:
		title = "正在调整方向"
	case core.ChannelTaskSteered:
		title = "已追加到当前任务"
	case core.ChannelTaskCancelled:
		title = "已取消"
	case core.ChannelTaskSucceeded:
		title = "已完成"
	case core.ChannelTaskSteerUnknown:
		title = "追加结果待确认"
	default:
		title = "任务已结束"
	}
	summary := truncateRunes(text, 240)
	blocks := []slackapi.Block{
		slackapi.NewHeaderBlock(slackapi.NewTextBlockObject(slackapi.PlainTextType, title, false, false)),
		slackapi.NewSectionBlock(slackapi.NewTextBlockObject(slackapi.MarkdownType, escapeSlackMrkdwn(summary), false, false), nil, nil),
	}
	if detail != "" {
		blocks = append(blocks, slackapi.NewContextBlock("agentmux_queue_detail", slackapi.NewTextBlockObject(slackapi.MarkdownType, detail, false, false)))
	}
	if task.Error != "" {
		blocks = append(blocks, slackapi.NewSectionBlock(slackapi.NewTextBlockObject(slackapi.MarkdownType, ":warning: "+escapeSlackMrkdwn(task.Error), false, false), nil, nil))
	}
	if task.Status == core.ChannelTaskQueued {
		buttons := make([]slackapi.BlockElement, 0, 2)
		if task.CanSteer {
			buttons = append(buttons, slackapi.NewButtonBlockElement(
				"agentmux_queue_steer",
				encodeActionPayload(slackActionPayload{
					Kind:            slackActionQueue,
					TaskID:          task.ID,
					Nonce:           task.ControlNonce,
					Action:          core.ChannelTaskActionSteer,
					ChatID:          msg.ChatID,
					ChatType:        msg.ChatType,
					ConversationKey: task.ConversationKey,
				}),
				slackapi.NewTextBlockObject(slackapi.PlainTextType, "调整方向", false, false),
			).WithStyle(slackapi.StylePrimary))
		}
		buttons = append(buttons, slackapi.NewButtonBlockElement(
			"agentmux_queue_cancel",
			encodeActionPayload(slackActionPayload{
				Kind:            slackActionQueue,
				TaskID:          task.ID,
				Nonce:           task.ControlNonce,
				Action:          core.ChannelTaskActionCancel,
				ChatID:          msg.ChatID,
				ChatType:        msg.ChatType,
				ConversationKey: task.ConversationKey,
			}),
			slackapi.NewTextBlockObject(slackapi.PlainTextType, "取消", false, false),
		).WithStyle(slackapi.StyleDanger))
		blocks = append(blocks, slackapi.NewActionBlock("agentmux_queue_actions", buttons...))
		if !task.CanSteer {
			blocks = append(blocks, slackapi.NewContextBlock("agentmux_queue_note", slackapi.NewTextBlockObject(slackapi.MarkdownType, "当前任务暂不支持调整方向，消息会按顺序执行。", false, false)))
		}
	}
	return blocks
}

func buildConversationModeBlocks(msg *core.Message, state core.ConversationModeState) []slackapi.Block {
	title := "群聊模式"
	options := []struct{ mode, label, description string }{
		{"chat-topic", "chat-topic（默认）", "直接在频道发消息：在主频道回复，共享上下文；在 Thread 内发消息：在 Thread 内回复，各 Thread 独立上下文。"},
		{"new-topic", "new-topic", "每条直接发到频道的消息创建独立 Thread，机器人在 Thread 内回复；同一 Thread 共享上下文。"},
		{"chat", "chat", "频道内所有消息共用上下文，统一在主频道回复，包括从 Thread 发起的消息。"},
	}
	if state.Private {
		title = "私聊模式"
		options = []struct{ mode, label, description string }{
			{"chat", "chat（默认）", "机器人直接在私聊中回复，连续消息共享上下文。"},
			{"thread", "thread", "每条直接发送的消息创建独立 Thread，机器人在 Thread 内回复；同一 Thread 共享上下文。"},
			{"group", "group", "每条直接发送的消息创建你与机器人的专属私有频道（若缺少建频道权限则自动回退到 Thread）。"},
		}
	}
	summary := fmt.Sprintf("当前模式： *%s*", state.Mode)
	if strings.TrimSpace(state.Notice) != "" {
		summary += "\n" + state.Notice
	}
	blocks := []slackapi.Block{
		slackapi.NewHeaderBlock(slackapi.NewTextBlockObject(slackapi.PlainTextType, title, false, false)),
		slackapi.NewSectionBlock(slackapi.NewTextBlockObject(slackapi.MarkdownType, summary, false, false), nil, nil),
	}
	buttons := make([]slackapi.BlockElement, 0, len(options))
	for _, option := range options {
		blocks = append(blocks, slackapi.NewSectionBlock(
			slackapi.NewTextBlockObject(slackapi.MarkdownType, "*"+option.label+"*\n"+option.description, false, false),
			nil, nil,
		))
		button := slackapi.NewButtonBlockElement(
			"agentmux_mode_"+option.mode,
			encodeActionPayload(slackActionPayload{
				Kind:     slackActionMode,
				Mode:     option.mode,
				UserID:   state.UserID,
				ChatID:   msg.ChatID,
				ChatType: msg.ChatType,
			}),
			slackapi.NewTextBlockObject(slackapi.PlainTextType, option.label, false, false),
		)
		if option.mode == state.Mode {
			button.WithStyle(slackapi.StylePrimary)
		}
		buttons = append(buttons, button)
	}
	blocks = append(blocks, slackapi.NewActionBlock("agentmux_mode_actions", buttons...))
	return blocks
}

func escapeSlackMrkdwn(text string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(text)
}

func (platform *Platform) messageFromInteractiveCallback(ctx context.Context, callback slackapi.InteractionCallback) *core.Message {
	switch callback.Type {
	case slackapi.InteractionTypeViewSubmission:
		return platform.messageFromModalSubmission(callback)
	case slackapi.InteractionTypeBlockActions:
		if len(callback.ActionCallback.BlockActions) == 0 {
			return nil
		}
		return platform.messageFromBlockAction(ctx, callback, callback.ActionCallback.BlockActions[0])
	default:
		return nil
	}
}

func (platform *Platform) messageFromModalSubmission(callback slackapi.InteractionCallback) *core.Message {
	if callback.View.CallbackID != slackModalCallbackID {
		return nil
	}
	var meta slackModalMetadata
	if err := json.Unmarshal([]byte(callback.View.PrivateMetadata), &meta); err != nil {
		return nil
	}
	if meta.InteractionID == "" || meta.Nonce == "" || meta.ChatID == "" {
		return nil
	}
	var pending pendingModalInteraction
	if raw, ok := platform.modals.Load(meta.InteractionID); ok {
		pending, _ = raw.(pendingModalInteraction)
	}
	optionByQuestion := map[string][]core.InteractionOption{}
	for _, question := range pending.interaction.Request.Questions {
		optionByQuestion[question.ID] = question.Options
	}
	answers := map[string][]string{}
	if callback.View.State != nil {
		for blockID, actions := range callback.View.State.Values {
			questionID := strings.TrimPrefix(blockID, "q_")
			if questionID == "" {
				continue
			}
			action, exists := actions["answer"]
			if !exists {
				continue
			}
			val := strings.TrimSpace(action.Value)
			if action.SelectedOption.Value != "" {
				val = action.SelectedOption.Value
				if options := optionByQuestion[questionID]; len(options) > 0 {
					var index int
					if _, err := fmt.Sscanf(val, "%d", &index); err == nil && index >= 0 && index < len(options) {
						val = options[index].Label
					}
				}
			}
			if val != "" {
				answers[questionID] = []string{val}
			}
		}
	}
	redactedActionValue, _ := json.Marshal(map[string]any{
		"action":         slackActionInteract,
		"interaction_id": meta.InteractionID,
	})
	return &core.Message{
		ID:                   firstNonEmpty(callback.ActionTs, callback.View.Hash, meta.InteractionID),
		InteractionMessageID: meta.MessageTS,
		ChatID:               meta.ChatID,
		ChatType:             meta.ChatType,
		ConversationKey:      meta.ConversationKey,
		UserID:               callback.User.ID,
		MentionedBot:         true,
		Platform:             "slack",
		Project:              platform.project,
		Timestamp:            platform.now(),
		AgentInteractionAction: &core.AgentInteractionAction{
			InteractionID: meta.InteractionID,
			TaskID:        meta.TaskID,
			Nonce:         meta.Nonce,
			Answers:       answers,
		},
		Callback: &core.CallbackEvent{
			Type:        string(callback.Type),
			MessageID:   meta.MessageTS,
			ActionTag:   "modal_submit",
			ActionName:  callback.View.CallbackID,
			ActionValue: string(redactedActionValue),
		},
	}
}

func (platform *Platform) messageFromBlockAction(ctx context.Context, callback slackapi.InteractionCallback, action *slackapi.BlockAction) *core.Message {
	if action == nil {
		return nil
	}
	value := action.Value
	if action.SelectedOption.Value != "" {
		value = action.SelectedOption.Value
	}
	messageID := firstNonEmpty(callback.Container.MessageTs, callback.MessageTs, callback.Message.Timestamp)
	chatID := firstNonEmpty(callback.Channel.ID, callback.Container.ChannelID)
	eventID := firstNonEmpty(callback.ActionTs, action.ActionTs, messageID)
	threadTS := firstNonEmpty(callback.Container.ThreadTs, callback.Message.ThreadTimestamp)
	rootID, threadID := normalizeSlackThread(messageID, threadTS)

	if strings.HasPrefix(action.ActionID, "agentmux_help_") {
		command := strings.ToLower(strings.TrimSpace(value))
		if !core.IsHelpCommandAction(command) || chatID == "" {
			return nil
		}
		return &core.Message{
			ID:                   eventID,
			InteractionMessageID: messageID,
			ChatID:               chatID,
			ChatType:             slackChatTypeFromChannelID(chatID),
			RootID:               rootID,
			ThreadID:             threadID,
			UserID:               callback.User.ID,
			MentionedBot:         true,
			Platform:             "slack",
			Project:              platform.project,
			Text:                 command,
			Timestamp:            platform.now(),
		}
	}

	var typed slackActionPayload
	if err := json.Unmarshal([]byte(value), &typed); err == nil && typed.Kind != "" {
		if typed.ChatID != "" {
			chatID = typed.ChatID
		}
		chatType := firstNonEmpty(typed.ChatType, slackChatTypeFromChannelID(chatID))
		if typed.Kind == slackActionOpenModal {
			if raw, ok := platform.modals.Load(typed.InteractionID); ok {
				pending := raw.(pendingModalInteraction)
				if callback.TriggerID != "" {
					_, _ = platform.slackAPI().OpenViewContext(ctx, callback.TriggerID, buildInteractionModalView(pending))
				}
			}
			return nil
		}
		if chatID == "" {
			return nil
		}
		msg := &core.Message{
			ID:                   eventID,
			InteractionMessageID: messageID,
			ChatID:               chatID,
			ChatType:             chatType,
			RootID:               rootID,
			ThreadID:             threadID,
			ConversationKey:      typed.ConversationKey,
			UserID:               callback.User.ID,
			MentionedBot:         true,
			Platform:             "slack",
			Project:              platform.project,
			Timestamp:            platform.now(),
			Callback: &core.CallbackEvent{
				Type:        string(callback.Type),
				MessageID:   messageID,
				ActionTag:   string(action.Type),
				ActionName:  action.ActionID,
				ActionValue: redactedActionLog(typed),
			},
		}
		switch typed.Kind {
		case slackActionTaskStop:
			if typed.TaskID == "" {
				return nil
			}
			msg.ChannelTaskAction = &core.ChannelTaskAction{TaskID: typed.TaskID, Action: core.ChannelTaskActionStop}
			return msg
		case slackActionQueue:
			if typed.TaskID == "" || (typed.Action != core.ChannelTaskActionSteer && typed.Action != core.ChannelTaskActionCancel) {
				return nil
			}
			msg.ChannelTaskAction = &core.ChannelTaskAction{TaskID: typed.TaskID, Action: typed.Action, Nonce: typed.Nonce}
			return msg
		case slackActionFeedback:
			if typed.TaskID == "" || typed.Nonce == "" || !core.ValidFeedbackSemantic(typed.Semantic) {
				return nil
			}
			msg.ChannelFeedbackAction = &core.ChannelFeedbackAction{TaskID: typed.TaskID, Nonce: typed.Nonce, Semantic: typed.Semantic}
			return msg
		case slackActionSession:
			if typed.TaskID == "" || (typed.Action != core.ChannelSessionActionNew && typed.Action != core.ChannelSessionActionStatus) {
				return nil
			}
			msg.ChannelSessionAction = &core.ChannelSessionAction{TaskID: typed.TaskID, Action: typed.Action}
			return msg
		case slackActionMode:
			if typed.Mode == "" {
				return nil
			}
			msg.ConversationModeAction = &core.ConversationModeAction{Mode: typed.Mode, UserID: typed.UserID}
			return msg
		case slackActionModelSelect:
			if typed.Value == "" {
				return nil
			}
			msg.Text = "/model " + typed.Value
			return msg
		case slackActionModelReset:
			msg.Text = "/model reset"
			return msg
		case slackActionInteract:
			if typed.InteractionID == "" || typed.Nonce == "" {
				return nil
			}
			decision := typed.Decision
			answers := map[string][]string{}
			if typed.QuestionID != "" {
				answers[typed.QuestionID] = []string{typed.Answer}
			}
			if decision == "answer" {
				decision = ""
			}
			msg.AgentInteractionAction = &core.AgentInteractionAction{
				InteractionID: typed.InteractionID,
				TaskID:        typed.TaskID,
				Nonce:         typed.Nonce,
				Decision:      decision,
				Answers:       answers,
			}
			return msg
		}
	}

	var settingsAction slackRuntimeSettingsAction
	if err := json.Unmarshal([]byte(value), &settingsAction); err == nil && settingsAction.Setting != "" {
		if chatID == "" {
			return nil
		}
		return &core.Message{
			ID:                   eventID,
			InteractionMessageID: messageID,
			ChatID:               chatID,
			ChatType:             slackChatTypeFromChannelID(chatID),
			RootID:               rootID,
			ThreadID:             threadID,
			UserID:               callback.User.ID,
			MentionedBot:         true,
			Platform:             "slack",
			Project:              platform.project,
			Timestamp:            platform.now(),
			RuntimeSettingsAction: &core.RuntimeSettingsAction{
				Scope:   core.RuntimeSettingsScope(settingsAction.Scope),
				Setting: core.RuntimeSetting(settingsAction.Setting),
				Value:   settingsAction.Value,
				Reset:   settingsAction.Reset,
			},
		}
	}

	var genericCard map[string]string
	if err := json.Unmarshal([]byte(value), &genericCard); err == nil && genericCard[core.ChatCardActionKey] != "" && chatID != "" {
		return &core.Message{
			ID:                   eventID,
			InteractionMessageID: messageID,
			ChatID:               chatID,
			ChatType:             slackChatTypeFromChannelID(chatID),
			RootID:               rootID,
			ThreadID:             threadID,
			UserID:               callback.User.ID,
			MentionedBot:         true,
			Platform:             "slack",
			Project:              platform.project,
			Timestamp:            platform.now(),
			LogOnly:              true,
			Callback: &core.CallbackEvent{
				Type:        string(callback.Type),
				MessageID:   messageID,
				ActionTag:   string(action.Type),
				ActionName:  action.ActionID,
				ActionValue: value,
			},
		}
	}
	return nil
}

func redactedActionLog(payload slackActionPayload) string {
	safe := map[string]any{"kind": payload.Kind}
	if payload.TaskID != "" {
		safe["task_id"] = payload.TaskID
	}
	if payload.InteractionID != "" {
		safe["interaction_id"] = payload.InteractionID
	}
	if payload.Semantic != "" {
		safe["semantic"] = payload.Semantic
	}
	if payload.Action != "" {
		safe["action"] = payload.Action
	}
	if payload.Mode != "" {
		safe["mode"] = payload.Mode
	}
	encoded, _ := json.Marshal(safe)
	return string(encoded)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
