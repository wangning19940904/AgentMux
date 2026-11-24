package feishu

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wangning19940904/AgentMux/core"
)

// maxChatCardBytes keeps a card under the size Feishu accepts for a message
// (30 KB), with room for the envelope.
const maxChatCardBytes = 26_000

// PostCard posts a card, in msg's thread when it has one. It implements
// core.CardMessenger. A card Feishu refuses in its full layout is sent again
// in the plain one.
func (p *Platform) PostCard(ctx context.Context, msg *core.Message, card core.ChatCard) (string, error) {
	if p.client == nil {
		return "", fmt.Errorf("%s: client not started", p.name)
	}
	client, ok := p.client.(statusCardClient)
	if !ok {
		return "", core.ErrCardUnsupported
	}
	post := func(content string) (string, error) {
		if replyTo := threadReplyMessageID(msg); replyTo != "" {
			return client.ReplyRawCard(ctx, replyTo, content)
		}
		return client.SendRawCard(ctx, msg.ChatID, content)
	}
	id, err := post(buildChatCard(card, false))
	if err != nil && ctx.Err() == nil {
		if plainID, plainErr := post(buildChatCard(card, true)); plainErr == nil {
			return plainID, nil
		}
	}
	return id, err
}

// UpdateCard replaces a card PostCard posted.
func (p *Platform) UpdateCard(ctx context.Context, messageID string, card core.ChatCard) error {
	if p.client == nil {
		return fmt.Errorf("%s: client not started", p.name)
	}
	client, ok := p.client.(statusCardClient)
	if !ok {
		return core.ErrCardUnsupported
	}
	err := client.PatchRawCard(ctx, messageID, buildChatCard(card, false))
	if err != nil && ctx.Err() == nil {
		if client.PatchRawCard(ctx, messageID, buildChatCard(card, true)) == nil {
			return nil
		}
	}
	return err
}

// buildChatCard draws a card as a shared Feishu card, which the sender may
// replace for everyone. Text is cut shorter, section by section, until the
// card fits in a message. The plain layout uses only text, rules and
// full-width buttons, for a client or tenant that refuses the rest.
func buildChatCard(card core.ChatCard, plain bool) string {
	limit := 0
	for _, section := range card.Sections {
		limit = max(limit, len([]rune(section.Markdown)))
	}
	for {
		content := renderChatCard(card, limit, plain)
		if len(content) <= maxChatCardBytes || limit <= 80 {
			return content
		}
		limit = limit * 2 / 3
	}
}

func renderChatCard(card core.ChatCard, limit int, plain bool) string {
	elements := make([]map[string]any, 0, len(card.Sections)*2+1)
	subtitle := strings.TrimSpace(card.Subtitle)
	if plain && subtitle != "" {
		elements = append(elements, map[string]any{"tag": "markdown", "content": "<font color='grey'>" + subtitle + "</font>"})
	}
	for _, section := range card.Sections {
		if section.Divider && len(elements) > 0 {
			elements = append(elements, map[string]any{"tag": "hr"})
		}
		if text := strings.TrimSpace(section.Markdown); text != "" {
			if runes := []rune(text); len(runes) > limit {
				text = strings.TrimSpace(string(runes[:limit])) + "…"
			}
			elements = append(elements, map[string]any{"tag": "markdown", "content": linkifyFeishuMarkdown(text)})
		}
		if len(section.Stats) > 0 {
			elements = append(elements, chatCardStats(section.Stats, plain))
		}
		if len(section.Buttons) > 0 {
			elements = append(elements, chatCardButtons(section.Buttons, plain))
		}
	}
	if len(elements) == 0 {
		elements = append(elements, map[string]any{"tag": "markdown", "content": " "})
	}
	template := "blue"
	switch card.Tone {
	case core.ChatCardToneAttention:
		template = "orange"
	case core.ChatCardToneDone:
		template = "green"
	}
	title := strings.TrimSpace(card.Title)
	if title == "" {
		title = "AgentMux"
	}
	header := map[string]any{
		"template": template,
		"title":    map[string]any{"tag": "plain_text", "content": title},
	}
	if subtitle != "" && !plain {
		header["subtitle"] = map[string]any{"tag": "plain_text", "content": subtitle}
	}
	if tag := strings.TrimSpace(card.Tag); tag != "" {
		header["text_tag_list"] = []map[string]any{{
			"tag":   "text_tag",
			"text":  map[string]any{"tag": "plain_text", "content": tag},
			"color": template,
		}}
	}
	encoded, err := json.Marshal(map[string]any{
		"schema": "2.0",
		"config": map[string]any{"update_multi": true, "width_mode": "fill"},
		"header": header,
		"body":   map[string]any{"elements": elements},
	})
	if err != nil {
		return `{"schema":"2.0","config":{"update_multi":true},"body":{"elements":[{"tag":"markdown","content":" "}]}}`
	}
	return string(encoded)
}

// chatCardStats draws figures side by side on a grey strip, each over what
// it counts; the plain layout writes them on one line.
func chatCardStats(stats []core.ChatCardStat, plain bool) map[string]any {
	if plain {
		parts := make([]string, 0, len(stats))
		for _, stat := range stats {
			parts = append(parts, "**"+stat.Value+"** "+stat.Label)
		}
		return map[string]any{"tag": "markdown", "content": strings.Join(parts, " · ")}
	}
	columns := make([]map[string]any, 0, len(stats))
	for _, stat := range stats {
		columns = append(columns, map[string]any{
			"tag": "column", "width": "weighted", "weight": 1, "vertical_align": "center",
			"elements": []map[string]any{
				{"tag": "markdown", "content": "**" + stat.Value + "**", "text_align": "center", "text_size": "heading"},
				{"tag": "markdown", "content": "<font color='grey'>" + stat.Label + "</font>", "text_align": "center", "text_size": "notation"},
			},
		})
	}
	return map[string]any{"tag": "column_set", "flex_mode": "none", "background_style": "grey", "horizontal_spacing": "8px", "columns": columns}
}

// chatCardButtons draws a row of small buttons at the left; the plain layout
// gives each an equal share of the width.
func chatCardButtons(buttons []core.ChatCardButton, plain bool) map[string]any {
	drawn := make([]map[string]any, 0, len(buttons))
	for _, button := range buttons {
		value := map[string]any{modelPickerActionKey: button.Action}
		for key, entry := range button.Value {
			value[key] = entry
		}
		style := "default"
		if button.Style == "primary" || button.Style == "danger" {
			style = button.Style
		}
		drawn = append(drawn, modelPickerButton(button.Label, style, value))
	}
	if plain {
		return controlButtonRow(drawn)
	}
	columns := make([]map[string]any, 0, len(drawn))
	for _, button := range drawn {
		button["width"], button["size"] = "default", "small"
		columns = append(columns, map[string]any{"tag": "column", "width": "auto", "elements": []map[string]any{button}})
	}
	return map[string]any{"tag": "column_set", "flex_mode": "none", "horizontal_align": "left", "horizontal_spacing": "8px", "columns": columns}
}
