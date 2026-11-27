package superagent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// routerPrompts is a copy of the prompts the router was sent.
func (h *harness) routerPrompts() []string {
	h.router.mu.Lock()
	defer h.router.mu.Unlock()
	return append([]string(nil), h.router.prompts...)
}

func (h *harness) eventsBySource(sourceID string) []core.SuperAgentTrigger {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	var out []core.SuperAgentTrigger
	for _, trigger := range h.store.triggers {
		if trigger.SourceID == sourceID && trigger.Kind == "" {
			out = append(out, trigger)
		}
	}
	return out
}

func TestEventsArrivingTogetherAreAnsweredInOneTurn(t *testing.T) {
	h := newHarness(t)
	triggerSources(t, h, "", meegoSource(map[string]string{"batch_seconds": "60"}))
	h.router.answer = func(core.InvocationRequest) (string, error) {
		return "王宁，三个需求澄清节点都在等你确认，详情见各需求单。", nil
	}
	for _, body := range []string{
		`{"id":"a","thread":"item-a","actor":"meego","title":"DeepSeek Harness 支持 Page Tools","text":"node started"}`,
		`{"id":"b","thread":"item-b","actor":"meego","title":"Codex Runtime Page Tools 问题修复","text":"node started"}`,
		`{"id":"c","thread":"item-c","actor":"meego","title":"Sandbox 模型尝试支持 Page Tools","text":"node started"}`,
	} {
		h.callback("meego", body)
	}
	h.settle()
	if prompts := h.routerPrompts(); len(prompts) != 0 {
		t.Fatalf("events wait out the batch window first: %d router turns", len(prompts))
	}

	h.advance(61 * time.Second)
	h.settle()
	prompts := h.routerPrompts()
	if len(prompts) != 1 {
		t.Fatalf("router turns = %d, want one for the batch", len(prompts))
	}
	for _, want := range []string{"3 events from this trigger arrived together", "--- Event 1 of 3: DeepSeek Harness 支持 Page Tools", "--- Event 3 of 3: Sandbox 模型尝试支持 Page Tools", "callback:meego:item-b"} {
		if !strings.Contains(prompts[0], want) {
			t.Fatalf("the batch prompt lacks %q:\n%s", want, prompts[0])
		}
	}
	if sent := h.replies.sent(); len(sent) != 1 || !strings.Contains(sent[0], "三个需求澄清节点") {
		t.Fatalf("one reply for the batch: %q", sent)
	}
	events := h.eventsBySource("meego")
	batched := 0
	for _, event := range events {
		switch event.Disposition {
		case core.SuperAgentDispositionBatched:
			batched++
			if !strings.Contains(event.Reason, "answered together with event "+events[0].ID) {
				t.Fatalf("batched reason = %q", event.Reason)
			}
		case core.SuperAgentDispositionAnswered:
			if event.ID != events[0].ID || !strings.HasPrefix(event.Title, "3 events: ") {
				t.Fatalf("lead = %+v", event)
			}
		default:
			t.Fatalf("event %s is %s", event.ID, event.Disposition)
		}
	}
	if batched != 2 {
		t.Fatalf("batched = %d", batched)
	}

	// A redelivery of a batched event is still a repeat.
	trigger, _ := parseCallback(h.sourceByID("meego"), []byte(`{"id":"b","thread":"item-b","actor":"meego","title":"Codex Runtime Page Tools 问题修复","text":"node started"}`))
	if fresh, err := h.service.Ingest(context.Background(), h.agent, h.sourceByID("meego"), trigger); err != nil || fresh {
		t.Fatalf("redelivery: fresh = %v, err = %v", fresh, err)
	}
}

func TestATriggerWithoutABatchWindowAnswersEachEvent(t *testing.T) {
	h := newHarness(t)
	triggerSources(t, h, "", meegoSource(nil))
	h.router.answer = func(core.InvocationRequest) (string, error) { return "", nil }
	h.callback("meego", `{"id":"a","thread":"item-a","actor":"meego","text":"one"}`)
	h.callback("meego", `{"id":"b","thread":"item-b","actor":"meego","text":"two"}`)
	h.settle()
	if prompts := h.routerPrompts(); len(prompts) != 2 {
		t.Fatalf("router turns = %d", len(prompts))
	}
}

func TestTheRouterSeesWhatItToldTheChatLately(t *testing.T) {
	h := newHarness(t)
	triggerSources(t, h, "", meegoSource(nil))
	answers := []string{"王宁，Meego 命令行未登录，暂时无法读取需求单。", ""}
	h.router.answer = func(core.InvocationRequest) (string, error) {
		answer := answers[0]
		if len(answers) > 1 {
			answers = answers[1:]
		}
		return answer, nil
	}
	h.callback("meego", `{"id":"a","thread":"item-a","actor":"meego","text":"one"}`)
	h.settle()
	h.advance(10 * time.Minute)
	h.callback("meego", `{"id":"b","thread":"item-b","actor":"meego","text":"two"}`)
	h.settle()
	prompts := h.routerPrompts()
	if len(prompts) != 2 || strings.Contains(prompts[0], "SENT HERE LATELY") {
		t.Fatalf("the first turn has nothing sent before: %d prompts", len(prompts))
	}
	for _, want := range []string{"SENT HERE LATELY", `"text": "王宁，Meego 命令行未登录，暂时无法读取需求单。"`, `"sent": "10m ago"`, "Do not tell anyone here again what one of these already says and still holds"} {
		if !strings.Contains(prompts[1], want) {
			t.Fatalf("the second turn lacks %q:\n%s", want, prompts[1])
		}
	}

	// Past the window, or in another chat, it is not shown.
	h.advance(recentSentWindow)
	h.router.answer = func(core.InvocationRequest) (string, error) { return "", nil }
	h.callback("meego", `{"id":"c","thread":"item-c","actor":"meego","text":"three"}`)
	h.settle()
	if last := h.routerPrompts()[2]; strings.Contains(last, "SENT HERE LATELY") {
		t.Fatalf("an old message is shown:\n%s", last)
	}
}

func TestSaveChecksBatchSeconds(t *testing.T) {
	h := newHarness(t)
	for _, value := range []string{"-1", "601", "soon"} {
		_, err := h.service.Save(context.Background(), core.SuperAgent{
			ID: h.agent.ID, Name: "sa", RouterAgentID: "router", Enabled: true, Workers: h.agent.Workers,
			Sources: []core.SuperAgentSource{meegoSource(map[string]string{"batch_seconds": value})},
		})
		if err == nil || !strings.Contains(err.Error(), "batch_seconds") {
			t.Fatalf("%q: err = %v", value, err)
		}
	}
	triggerSources(t, h, "", meegoSource(map[string]string{"batch_seconds": " 90 "}))
	if got := h.sourceByID("meego").Config["batch_seconds"]; got != "90" {
		t.Fatalf("saved = %q", got)
	}
}
