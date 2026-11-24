package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
)

type chatCardJSON struct {
	Schema string         `json:"schema"`
	Config map[string]any `json:"config"`
	Header struct {
		Template string `json:"template"`
		Title    struct {
			Content string `json:"content"`
		} `json:"title"`
		Subtitle struct {
			Content string `json:"content"`
		} `json:"subtitle"`
		Tags []struct {
			Text struct {
				Content string `json:"content"`
			} `json:"text"`
		} `json:"text_tag_list"`
	} `json:"header"`
	Body struct {
		Elements []map[string]any `json:"elements"`
	} `json:"body"`
}

var sampleChatCard = core.ChatCard{
	Title: "工作日报 · Work Agent", Subtitle: "11-23 09:00 → 11-24 09:00", Tag: "2026-11-24", Tone: core.ChatCardToneAttention,
	Sections: []core.ChatCardSection{
		{Markdown: "Five regions done.", Stats: []core.ChatCardStat{{Value: "18", Label: "已完成"}, {Value: "2", Label: "等待中"}}},
		{Markdown: "**Multi-region DDL tickets**", Divider: true, Buttons: []core.ChatCardButton{
			{Label: "确认", Style: "primary", Action: "super_agent_report", Value: map[string]string{"report": "rpt_1", "lesson": "l1", "verdict": "confirm"}},
			{Label: "拒绝", Style: "danger", Action: "super_agent_report", Value: map[string]string{"report": "rpt_1", "lesson": "l1", "verdict": "reject"}},
		}},
	},
}

func parseChatCard(t *testing.T, content string) chatCardJSON {
	t.Helper()
	var card chatCardJSON
	if err := json.Unmarshal([]byte(content), &card); err != nil {
		t.Fatal(err)
	}
	return card
}

func TestChatCardIsSharedAndCarriesItsButtons(t *testing.T) {
	content := buildChatCard(sampleChatCard, false)
	card := parseChatCard(t, content)
	// Feishu replaces a card for everyone only when it is shared.
	if card.Schema != "2.0" || card.Config["update_multi"] != true {
		t.Fatalf("card = %s", content)
	}
	if card.Header.Template != "orange" || card.Header.Title.Content != "工作日报 · Work Agent" || card.Header.Subtitle.Content != "11-23 09:00 → 11-24 09:00" ||
		len(card.Header.Tags) != 1 || card.Header.Tags[0].Text.Content != "2026-11-24" {
		t.Fatalf("header = %+v", card.Header)
	}
	elements := card.Body.Elements
	if len(elements) != 5 || elements[0]["tag"] != "markdown" || elements[1]["tag"] != "column_set" || elements[2]["tag"] != "hr" ||
		elements[3]["content"] != "**Multi-region DDL tickets**" || elements[4]["tag"] != "column_set" {
		t.Fatalf("elements = %v", elements)
	}
	// The counts stand side by side, each figure over what it counts.
	stats := elements[1]["columns"].([]any)
	figure := stats[0].(map[string]any)["elements"].([]any)
	if len(stats) != 2 || elements[1]["background_style"] != "grey" || figure[0].(map[string]any)["content"] != "**18**" || !strings.Contains(figure[1].(map[string]any)["content"].(string), "已完成") {
		t.Fatalf("stats = %v", elements[1])
	}
	columns := elements[4]["columns"].([]any)
	if len(columns) != 2 || columns[0].(map[string]any)["width"] != "auto" {
		t.Fatalf("columns = %v", columns)
	}
	button := columns[1].(map[string]any)["elements"].([]any)[0].(map[string]any)
	value := button["behaviors"].([]any)[0].(map[string]any)["value"].(map[string]any)
	if button["type"] != "danger" || button["size"] != "small" || value[core.ChatCardActionKey] != "super_agent_report" || value["lesson"] != "l1" || value["verdict"] != "reject" {
		t.Fatalf("button = %v", button)
	}
}

func TestPlainChatCardUsesOnlyTextRulesAndWideButtons(t *testing.T) {
	card := parseChatCard(t, buildChatCard(sampleChatCard, true))
	elements := card.Body.Elements
	if card.Header.Subtitle.Content != "" || len(elements) != 6 || !strings.Contains(elements[0]["content"].(string), "11-23 09:00 → 11-24 09:00") ||
		elements[2]["content"] != "**18** 已完成 · **2** 等待中" || elements[3]["tag"] != "hr" {
		t.Fatalf("elements = %v", elements)
	}
	button := elements[5]["columns"].([]any)[0].(map[string]any)["elements"].([]any)[0].(map[string]any)
	if button["width"] != "fill" || button["size"] != nil {
		t.Fatalf("button = %v", button)
	}
}

// refusingCardClient takes only cards in the plain layout.
type refusingCardClient struct {
	clientAPI
	sent, patched []string
}

func (c *refusingCardClient) take(content string, into *[]string) error {
	*into = append(*into, content)
	if strings.Contains(content, `"background_style"`) {
		return errors.New("card schema refused")
	}
	return nil
}

func (c *refusingCardClient) SendRawCard(_ context.Context, _, content string) (string, error) {
	return "om_1", c.take(content, &c.sent)
}

func (c *refusingCardClient) ReplyRawCard(_ context.Context, _, content string) (string, error) {
	return "om_1", c.take(content, &c.sent)
}

func (c *refusingCardClient) PatchRawCard(_ context.Context, _, content string) error {
	return c.take(content, &c.patched)
}

func TestACardFeishuRefusesIsSentAgainInThePlainLayout(t *testing.T) {
	client := &refusingCardClient{}
	platform := &Platform{name: "feishu", client: client}
	id, err := platform.PostCard(context.Background(), &core.Message{ChatID: "oc_1"}, sampleChatCard)
	if err != nil || id != "om_1" || len(client.sent) != 2 || strings.Contains(client.sent[1], `"background_style"`) {
		t.Fatalf("post: %q, %v, sent %d", id, err, len(client.sent))
	}
	if err := platform.UpdateCard(context.Background(), "om_1", sampleChatCard); err != nil || len(client.patched) != 2 {
		t.Fatalf("update: %v, patched %d", err, len(client.patched))
	}
}

func TestChatCardIsCutToFitAMessage(t *testing.T) {
	long := strings.Repeat("记", 20_000)
	content := buildChatCard(core.ChatCard{Title: "Report", Sections: []core.ChatCardSection{{Markdown: long}, {Markdown: long}, {Markdown: "short"}}}, false)
	if len(content) > maxChatCardBytes {
		t.Fatalf("card is %d bytes", len(content))
	}
	card := parseChatCard(t, content)
	first := card.Body.Elements[0]["content"].(string)
	if !strings.HasSuffix(first, "…") || card.Body.Elements[2]["content"] != "short" {
		t.Fatalf("elements = %d, last = %v", len(card.Body.Elements), card.Body.Elements[2]["content"])
	}
	if empty := buildChatCard(core.ChatCard{}, false); !strings.Contains(empty, `"AgentMux"`) {
		t.Fatalf("an empty card = %s", empty)
	}
}
