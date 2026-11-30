package slack

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	slackapi "github.com/slack-go/slack"
	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/platform/settingsui"
)

const (
	maxSlackSectionChars = 2850
	maxSlackBodyBlocks   = 38
	maxSlackHeaderRunes  = 145
	maxSlackButtonRunes  = 72
	maxSlackModalTitle   = 24
	maxSlackOptionRunes  = 72
)

var (
	mdLinkPattern      = regexp.MustCompile(`\[([^\]\n]+)\]\(((?:https?|mailto):[^\s)]+)\)`)
	mdBoldPattern      = regexp.MustCompile(`\*\*([^\*\n]+)\*\*`)
	mdStrikePattern    = regexp.MustCompile(`~~([^~\n]+)~~`)
	mdHeadingRe        = regexp.MustCompile(`^(#{1,6})\s+(.+)$`)
	mdFontTagRe        = regexp.MustCompile(`(?i)</?font(?:\s+[^<>]*)?>`)
	slackInlineStyleRe = regexp.MustCompile("`[^`\n]+`|\\*[^*\n]+\\*")
)

type slackRuntimeSettingsAction struct {
	Scope   string `json:"s"`
	Setting string `json:"k"`
	Value   string `json:"v,omitempty"`
	Reset   bool   `json:"r,omitempty"`
}

type streamCardControl struct {
	taskID          string
	feedbackNonce   string
	chatID          string
	chatType        string
	conversationKey string
}

func truncateRunes(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= limit {
		return string(runes)
	}
	if limit == 1 {
		return "…"
	}
	return strings.TrimSpace(string(runes[:limit-1])) + "…"
}

func fallbackPlainText(text, defaultText string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return defaultText
	}
	return truncateRunes(trimmed, 300)
}

func markdownToMrkdwn(input string) string {
	if input == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(input, "\r\n", "\n"), "\n")
	inFence := false
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if inFence {
			out = append(out, line)
			if trimmed == "```" {
				inFence = false
			}
			continue
		}
		if info, ok := strings.CutPrefix(trimmed, "```"); ok && !strings.Contains(info, "`") {
			out = append(out, "```")
			inFence = true
			continue
		}
		if trimmed == "---" {
			out = append(out, "────────")
			continue
		}
		out = append(out, spaceSlackStyles(convertInlineMarkdownLine(line)))
	}
	return strings.Join(out, "\n")
}

func convertInlineMarkdownLine(line string) string {
	if match := mdHeadingRe.FindStringSubmatch(line); match != nil {
		content := convertInlineNonCode(strings.TrimSpace(match[2]))
		return "*" + strings.Trim(content, "*") + "*"
	}
	return convertInlineNonCode(line)
}

func convertInlineNonCode(line string) string {
	if !strings.Contains(line, "`") {
		return convertMarkdownTokens(line)
	}
	var builder strings.Builder
	segments := strings.Split(line, "`")
	for index, segment := range segments {
		if index%2 == 1 {
			builder.WriteByte('`')
			builder.WriteString(segment)
			if index < len(segments)-1 {
				builder.WriteByte('`')
			}
			continue
		}
		builder.WriteString(convertMarkdownTokens(segment))
	}
	return builder.String()
}

func convertMarkdownTokens(text string) string {
	text = mdFontTagRe.ReplaceAllString(text, "")
	text = mdLinkPattern.ReplaceAllString(text, "<$2|$1>")
	text = mdBoldPattern.ReplaceAllString(text, "*$1*")
	text = mdStrikePattern.ReplaceAllString(text, "~$1~")
	return text
}

// Slack can show the delimiters literally when CJK punctuation touches the
// outside of a formatted span. Keep punctuation inside code and bold intact.
func spaceSlackStyles(line string) string {
	const punctuation = "：，。；！？、（）【】"
	if !strings.ContainsAny(line, punctuation) {
		return line
	}
	var out strings.Builder
	last := 0
	for _, span := range slackInlineStyleRe.FindAllStringIndex(line, -1) {
		start, end := span[0], span[1]
		out.WriteString(line[last:start])
		before, _ := utf8.DecodeLastRuneInString(line[:start])
		if strings.ContainsRune(punctuation, before) {
			out.WriteByte(' ')
		}
		out.WriteString(line[start:end])
		after, _ := utf8.DecodeRuneInString(line[end:])
		if strings.ContainsRune(punctuation, after) {
			out.WriteByte(' ')
		}
		last = end
	}
	if last == 0 {
		return line
	}
	out.WriteString(line[last:])
	return out.String()
}

func splitMrkdwnChunks(text string, maxChars, maxBlocks int) ([]string, bool) {
	converted := markdownToMrkdwn(text)
	if strings.TrimSpace(converted) == "" {
		return []string{" "}, false
	}
	if maxChars <= 0 {
		maxChars = maxSlackSectionChars
	}
	if maxBlocks <= 0 {
		maxBlocks = maxSlackBodyBlocks
	}

	lines := strings.Split(converted, "\n")
	chunks := make([]string, 0, 4)
	var current strings.Builder
	inFence := false

	flush := func(reopenFence bool) {
		if current.Len() == 0 {
			return
		}
		if reopenFence {
			if !strings.HasSuffix(current.String(), "\n") {
				current.WriteByte('\n')
			}
			current.WriteString("```")
		}
		chunks = append(chunks, current.String())
		current.Reset()
		if reopenFence {
			current.WriteString("```\n")
		}
	}

	for _, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		isFenceToggle := trimmed == "```"
		lineParts := splitLongLine(rawLine, maxChars-16)
		for _, part := range lineParts {
			needed := len(part)
			if current.Len() > 0 {
				needed++
			}
			reserve := 0
			if inFence {
				reserve = 5
			}
			if current.Len() > 0 && current.Len()+needed+reserve > maxChars {
				flush(inFence)
			}
			if current.Len() > 0 {
				current.WriteByte('\n')
			}
			current.WriteString(part)
		}
		if isFenceToggle {
			inFence = !inFence
		}
	}
	if current.Len() > 0 {
		if inFence {
			current.WriteString("\n```")
		}
		chunks = append(chunks, current.String())
	}
	if len(chunks) == 0 {
		return []string{" "}, false
	}
	if len(chunks) > maxBlocks {
		return chunks[:maxBlocks], true
	}
	return chunks, false
}

func splitLongLine(line string, limit int) []string {
	if limit <= 0 || len(line) <= limit {
		return []string{line}
	}
	runes := []rune(line)
	parts := make([]string, 0, len(line)/limit+1)
	var buf strings.Builder
	for _, char := range runes {
		encodedLen := len(string(char))
		if buf.Len() > 0 && buf.Len()+encodedLen > limit {
			parts = append(parts, buf.String())
			buf.Reset()
		}
		buf.WriteRune(char)
	}
	if buf.Len() > 0 {
		parts = append(parts, buf.String())
	}
	return parts
}

func mrkdwnSectionBlocks(text string, maxBlocks int) ([]slackapi.Block, bool) {
	chunks, truncated := splitMrkdwnChunks(text, maxSlackSectionChars, maxBlocks)
	blocks := make([]slackapi.Block, 0, len(chunks))
	for _, chunk := range chunks {
		blocks = append(blocks, slackapi.NewSectionBlock(
			slackapi.NewTextBlockObject(slackapi.MarkdownType, chunk, false, false),
			nil, nil,
		))
	}
	return blocks, truncated
}

func buildStreamCardBlocks(text string, done, failed bool, control *streamCardControl) ([]slackapi.Block, bool) {
	bodyBlocks, truncated := mrkdwnSectionBlocks(text, maxSlackBodyBlocks)
	blocks := make([]slackapi.Block, 0, len(bodyBlocks)+4)

	header := "AgentMux"
	statusNote := "⏳ 正在生成…"
	switch {
	case failed:
		header = "AgentMux · 出错"
		statusNote = "✕ 执行失败"
	case done:
		header = "AgentMux · 已完成"
		statusNote = ""
	case strings.TrimSpace(text) == "正在处理…":
		statusNote = ""
	}
	blocks = append(blocks, slackapi.NewHeaderBlock(
		slackapi.NewTextBlockObject(slackapi.PlainTextType, truncateRunes(header, maxSlackHeaderRunes), true, false),
	))
	blocks = append(blocks, bodyBlocks...)
	if truncated {
		blocks = append(blocks, slackapi.NewContextBlock(
			"agentmux_stream_truncated",
			slackapi.NewTextBlockObject(slackapi.MarkdownType, "_内容较长，完整结果已作为 Markdown 文件上传。_", false, false),
		))
	}
	if statusNote != "" {
		blocks = append(blocks, slackapi.NewContextBlock(
			"agentmux_stream_status",
			slackapi.NewTextBlockObject(slackapi.MarkdownType, statusNote, false, false),
		))
	}
	if !done && control != nil && control.taskID != "" {
		stopValue := encodeActionPayload(slackActionPayload{
			Kind:            slackActionTaskStop,
			TaskID:          control.taskID,
			ChatID:          control.chatID,
			ChatType:        control.chatType,
			ConversationKey: control.conversationKey,
		})
		stopButton := slackapi.NewButtonBlockElement(
			"agentmux_task_stop",
			stopValue,
			slackapi.NewTextBlockObject(slackapi.PlainTextType, "停止任务", false, false),
		).WithStyle(slackapi.StyleDanger)
		blocks = append(blocks, slackapi.NewActionBlock("agentmux_stream_controls", stopButton))
	} else if done && !failed && control != nil && control.taskID != "" {
		newButton := slackapi.NewButtonBlockElement(
			"agentmux_session_new",
			encodeActionPayload(slackActionPayload{
				Kind:            slackActionSession,
				TaskID:          control.taskID,
				Action:          core.ChannelSessionActionNew,
				ChatID:          control.chatID,
				ChatType:        control.chatType,
				ConversationKey: control.conversationKey,
			}),
			slackapi.NewTextBlockObject(slackapi.PlainTextType, "新会话", false, false),
		)
		statusButton := slackapi.NewButtonBlockElement(
			"agentmux_session_status",
			encodeActionPayload(slackActionPayload{
				Kind:            slackActionSession,
				TaskID:          control.taskID,
				Action:          core.ChannelSessionActionStatus,
				ChatID:          control.chatID,
				ChatType:        control.chatType,
				ConversationKey: control.conversationKey,
			}),
			slackapi.NewTextBlockObject(slackapi.PlainTextType, "会话状态", false, false),
		)
		blocks = append(blocks, slackapi.NewActionBlock("agentmux_session_actions", newButton, statusButton))
		if control.feedbackNonce != "" {
			feedbackOptions := []struct {
				semantic string
				label    string
			}{
				{core.FeedbackPositive, "结论可用"},
				{core.FeedbackProgress, "有效推进"},
				{core.FeedbackNegative, "结论有误"},
			}
			buttons := make([]slackapi.BlockElement, 0, len(feedbackOptions))
			for _, option := range feedbackOptions {
				buttons = append(buttons, slackapi.NewButtonBlockElement(
					"agentmux_feedback_"+option.semantic,
					encodeActionPayload(slackActionPayload{
						Kind:            slackActionFeedback,
						TaskID:          control.taskID,
						Nonce:           control.feedbackNonce,
						Semantic:        option.semantic,
						ChatID:          control.chatID,
						ChatType:        control.chatType,
						ConversationKey: control.conversationKey,
					}),
					slackapi.NewTextBlockObject(slackapi.PlainTextType, option.label, false, false),
				))
			}
			blocks = append(blocks, slackapi.NewActionBlock("agentmux_feedback_actions", buttons...))
		}
	}
	return blocks, truncated
}

func buildStatusCardBlocks(text string, done, failed bool) ([]slackapi.Block, bool) {
	title := "AgentMux · 进行中"
	switch {
	case failed:
		title = "AgentMux · 未完成"
	case done:
		title = "AgentMux · 已结束"
	}
	bodyBlocks, truncated := mrkdwnSectionBlocks(text, maxSlackBodyBlocks)
	blocks := make([]slackapi.Block, 0, len(bodyBlocks)+1)
	blocks = append(blocks, slackapi.NewHeaderBlock(
		slackapi.NewTextBlockObject(slackapi.PlainTextType, truncateRunes(title, maxSlackHeaderRunes), true, false),
	))
	blocks = append(blocks, bodyBlocks...)
	return blocks, truncated
}

func buildChatCardBlocks(card core.ChatCard) []slackapi.Block {
	blocks := make([]slackapi.Block, 0, len(card.Sections)*2+3)
	title := strings.TrimSpace(card.Title)
	if title == "" {
		title = "AgentMux"
	}
	if tag := strings.TrimSpace(card.Tag); tag != "" {
		title = title + " · " + tag
	}
	blocks = append(blocks, slackapi.NewHeaderBlock(
		slackapi.NewTextBlockObject(slackapi.PlainTextType, truncateRunes(title, maxSlackHeaderRunes), true, false),
	))
	if subtitle := strings.TrimSpace(card.Subtitle); subtitle != "" {
		blocks = append(blocks, slackapi.NewContextBlock(
			"agentmux_card_subtitle",
			slackapi.NewTextBlockObject(slackapi.MarkdownType, subtitle, false, false),
		))
	}
	actionRowCount := 0
	for _, section := range card.Sections {
		if len(blocks) >= 48 {
			break
		}
		if section.Divider && len(blocks) > 1 {
			blocks = append(blocks, slackapi.NewDividerBlock())
		}
		if body := strings.TrimSpace(section.Markdown); body != "" {
			remaining := 46 - len(blocks)
			if remaining > 0 {
				sectionBlocks, _ := mrkdwnSectionBlocks(body, remaining)
				blocks = append(blocks, sectionBlocks...)
			}
		}
		if len(section.Stats) > 0 && len(blocks) < 48 {
			parts := make([]string, 0, len(section.Stats))
			for _, stat := range section.Stats {
				parts = append(parts, "*"+stat.Value+"* "+stat.Label)
			}
			blocks = append(blocks, slackapi.NewSectionBlock(
				slackapi.NewTextBlockObject(slackapi.MarkdownType, strings.Join(parts, "  ·  "), false, false),
				nil, nil,
			))
		}
		if len(section.Buttons) > 0 && len(blocks) < 48 {
			buttons := make([]slackapi.BlockElement, 0, len(section.Buttons))
			for index, button := range section.Buttons {
				payload := map[string]string{core.ChatCardActionKey: button.Action}
				for key, val := range button.Value {
					payload[key] = val
				}
				rawValue, _ := json.Marshal(payload)
				element := slackapi.NewButtonBlockElement(
					fmt.Sprintf("agentmux_card_btn_%d_%d", actionRowCount, index),
					string(rawValue),
					slackapi.NewTextBlockObject(slackapi.PlainTextType, truncateRunes(button.Label, maxSlackButtonRunes), false, false),
				)
				if button.Style == "primary" {
					element.WithStyle(slackapi.StylePrimary)
				} else if button.Style == "danger" {
					element.WithStyle(slackapi.StyleDanger)
				}
				buttons = append(buttons, element)
			}
			for start := 0; start < len(buttons) && len(blocks) < 49; start += 5 {
				end := min(start+5, len(buttons))
				blocks = append(blocks, slackapi.NewActionBlock(fmt.Sprintf("agentmux_card_actions_%d", actionRowCount), buttons[start:end]...))
				actionRowCount++
			}
		}
	}
	if len(blocks) == 1 {
		blocks = append(blocks, slackapi.NewSectionBlock(
			slackapi.NewTextBlockObject(slackapi.MarkdownType, " ", false, false), nil, nil,
		))
	}
	return blocks
}

func slackRuntimeSettingsBlocks(state core.RuntimeSettingsPickerState) []slackapi.Block {
	summary := settingsui.SummaryText(state, settingsui.Format{
		Bold: func(text string) string { return "*" + text + "*" },
		Code: func(text string) string { return " `" + text + "`" },
	})
	blocks := []slackapi.Block{slackapi.NewSectionBlock(
		slackapi.NewTextBlockObject(slackapi.MarkdownType, summary, false, false), nil, nil,
	)}
	if state.Notice != "" {
		blocks = append(blocks, slackapi.NewSectionBlock(slackapi.NewTextBlockObject(slackapi.MarkdownType, ":warning: "+state.Notice, false, false), nil, nil))
	}
	if state.Hint != "" {
		blocks = append(blocks, slackapi.NewContextBlock("agentmux_settings_hint", slackapi.NewTextBlockObject(slackapi.MarkdownType, state.Hint, false, false)))
	}
	for _, group := range settingsui.Groups(state) {
		blocks = append(blocks, slackSettingsSelect(group))
	}
	return blocks
}

func slackModelPickerBlocks(state core.ModelPickerState) []slackapi.Block {
	current := state.CurrentModel
	if strings.TrimSpace(current) == "" {
		current = "默认"
	}
	defaultModel := state.DefaultModel
	if strings.TrimSpace(defaultModel) == "" {
		defaultModel = "默认"
	}
	summary := fmt.Sprintf("*当前模型：* `%s`\n*默认模型：* `%s`", current, defaultModel)
	blocks := []slackapi.Block{
		slackapi.NewSectionBlock(slackapi.NewTextBlockObject(slackapi.MarkdownType, summary, false, false), nil, nil),
	}
	buttons := make([]slackapi.BlockElement, 0, len(state.Options)+1)
	for index, option := range state.Options {
		model := strings.TrimSpace(option.Model)
		if model == "" {
			continue
		}
		button := slackapi.NewButtonBlockElement(
			fmt.Sprintf("agentmux_model_select_%d", index),
			encodeActionPayload(slackActionPayload{Kind: slackActionModelSelect, Value: model}),
			slackapi.NewTextBlockObject(slackapi.PlainTextType, truncateRunes(model, maxSlackButtonRunes), false, false),
		)
		if option.Current || model == state.CurrentModel {
			button.WithStyle(slackapi.StylePrimary)
		}
		buttons = append(buttons, button)
	}
	buttons = append(buttons, slackapi.NewButtonBlockElement(
		"agentmux_model_reset",
		encodeActionPayload(slackActionPayload{Kind: slackActionModelReset}),
		slackapi.NewTextBlockObject(slackapi.PlainTextType, "恢复默认", false, false),
	))
	for start := 0; start < len(buttons); start += 5 {
		end := min(start+5, len(buttons))
		blocks = append(blocks, slackapi.NewActionBlock(fmt.Sprintf("agentmux_model_actions_%d", start/5), buttons[start:end]...))
	}
	return blocks
}

func slackHelpBlocks(state core.HelpCardState) []slackapi.Block {
	intro := "*" + state.AgentName + " · 帮助*\n" + state.Introduction
	if state.RuntimeName != "" {
		intro += "\n*当前运行时：* `" + state.RuntimeName + "`"
	}
	intro += "\n在私聊和讨论串里可直接输入 `!help`，在频道里可先 @ 我再输入命令。工作区若已注册 `/amux`，也可在主对话输入 `/amux help`。"
	blocks := []slackapi.Block{slackapi.NewSectionBlock(
		slackapi.NewTextBlockObject(slackapi.MarkdownType, intro, false, false), nil, nil,
	)}
	commands := "*支持的命令*"
	buttons := make([]slackapi.BlockElement, 0)
	aliases := strings.NewReplacer("/new", "!new", "/reset", "!reset")
	for index, command := range state.Commands {
		label := "!" + strings.TrimPrefix(command.Command, "/")
		commands += "\n`" + label + "`  " + aliases.Replace(command.Description)
		if !command.Actionable || !core.IsHelpCommandAction(command.Command) {
			continue
		}
		button := slackapi.NewButtonBlockElement(
			fmt.Sprintf("agentmux_help_%d", index), command.Command,
			slackapi.NewTextBlockObject(slackapi.PlainTextType, label, false, false),
		)
		if command.Command == "/model" {
			button.WithStyle(slackapi.StylePrimary)
		} else if command.Command == "/clear" || command.Command == "/stop" {
			button.WithStyle(slackapi.StyleDanger)
		}
		buttons = append(buttons, button)
	}
	blocks = append(blocks, slackapi.NewSectionBlock(slackapi.NewTextBlockObject(slackapi.MarkdownType, commands, false, false), nil, nil))
	for start := 0; start < len(buttons); start += 5 {
		end := min(start+5, len(buttons))
		blocks = append(blocks, slackapi.NewActionBlock(fmt.Sprintf("agentmux_help_actions_%d", start/5), buttons[start:end]...))
	}
	return blocks
}

func slackSettingsSelect(group settingsui.Group) slackapi.Block {
	options := make([]*slackapi.OptionBlockObject, 0, len(group.Options))
	var initial *slackapi.OptionBlockObject
	for _, entry := range group.Options {
		action := slackRuntimeSettingsAction{
			Scope: string(entry.Action.Scope), Setting: string(entry.Action.Setting),
			Value: entry.Action.Value, Reset: entry.Action.Reset,
		}
		data, _ := json.Marshal(action)
		option := slackapi.NewOptionBlockObject(string(data), slackapi.NewTextBlockObject(slackapi.PlainTextType, truncateRunes(entry.Label, maxSlackOptionRunes), false, false), nil)
		options = append(options, option)
		if entry.Selected {
			initial = option
		}
	}
	selectElement := slackapi.NewOptionsSelectBlockElement("static_select", slackapi.NewTextBlockObject(slackapi.PlainTextType, group.Title, false, false), "agentmux_settings_"+group.ID, options...)
	if initial != nil {
		selectElement.WithInitialOption(initial)
	}
	return slackapi.NewActionBlock("agentmux_settings_"+group.ID, selectElement)
}
