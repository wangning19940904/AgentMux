package feishu

import (
	"encoding/json"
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

func TestChatCardIsSharedAndCarriesItsButtons(t *testing.T) {
	content := buildChatCard(core.ChatCard{
		Title: "工作日报 · Work Agent", Tag: "2026-11-22", Tone: core.ChatCardToneAttention,
		Sections: []core.ChatCardSection{
			{Markdown: "Five regions done."},
			{Markdown: "**1. Multi-region DDL tickets**", Divider: true, Buttons: []core.ChatCardButton{
				{Label: "确认", Style: "primary", Action: "super_agent_report", Value: map[string]string{"report": "rpt_1", "lesson": "l1", "verdict": "confirm"}},
				{Label: "拒绝", Style: "danger", Action: "super_agent_report", Value: map[string]string{"report": "rpt_1", "lesson": "l1", "verdict": "reject"}},
			}},
		},
	})
	var card chatCardJSON
	if err := json.Unmarshal([]byte(content), &card); err != nil {
		t.Fatal(err)
	}
	// Feishu replaces a card for everyone only when it is shared.
	if card.Schema != "2.0" || card.Config["update_multi"] != true {
		t.Fatalf("card = %s", content)
	}
	if card.Header.Template != "orange" || card.Header.Title.Content != "工作日报 · Work Agent" || len(card.Header.Tags) != 1 || card.Header.Tags[0].Text.Content != "2026-11-22" {
		t.Fatalf("header = %+v", card.Header)
	}
	elements := card.Body.Elements
	if len(elements) != 4 || elements[0]["tag"] != "markdown" || elements[1]["tag"] != "hr" || elements[2]["content"] != "**1. Multi-region DDL tickets**" || elements[3]["tag"] != "column_set" {
		t.Fatalf("elements = %v", elements)
	}
	columns := elements[3]["columns"].([]any)
	if len(columns) != 2 {
		t.Fatalf("columns = %v", columns)
	}
	button := columns[1].(map[string]any)["elements"].([]any)[0].(map[string]any)
	value := button["behaviors"].([]any)[0].(map[string]any)["value"].(map[string]any)
	if button["type"] != "danger" || value[core.ChatCardActionKey] != "super_agent_report" || value["lesson"] != "l1" || value["verdict"] != "reject" {
		t.Fatalf("button = %v", button)
	}
}

func TestChatCardIsCutToFitAMessage(t *testing.T) {
	long := strings.Repeat("记", 20_000)
	content := buildChatCard(core.ChatCard{Title: "Report", Sections: []core.ChatCardSection{{Markdown: long}, {Markdown: long}, {Markdown: "short"}}})
	if len(content) > maxChatCardBytes {
		t.Fatalf("card is %d bytes", len(content))
	}
	var card chatCardJSON
	if err := json.Unmarshal([]byte(content), &card); err != nil {
		t.Fatal(err)
	}
	first := card.Body.Elements[0]["content"].(string)
	if !strings.HasSuffix(first, "…") || card.Body.Elements[2]["content"] != "short" {
		t.Fatalf("elements = %d, last = %v", len(card.Body.Elements), card.Body.Elements[2]["content"])
	}
	if empty := buildChatCard(core.ChatCard{}); !strings.Contains(empty, `"AgentMux"`) {
		t.Fatalf("an empty card = %s", empty)
	}
}
