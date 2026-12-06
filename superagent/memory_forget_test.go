package superagent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

const day = 24 * time.Hour

// brainTurn runs one turn of the brain, the owner's, in which it does write.
func (h *harness) brainTurn(write func(home string)) {
	h.t.Helper()
	if write == nil {
		write = func(string) {}
	}
	h.writingRouter(write)
	if _, err := h.service.TriggerManually(context.Background(), h.agent.ID, "event"); err != nil {
		h.t.Fatal(err)
	}
	h.settle()
}

// brainOpens reports a tool call of the brain to the service, as the
// observation bus would.
func (h *harness) brainOpens(input string) {
	h.t.Helper()
	err := h.service.ObserveMemoryUse(context.Background(), core.ObservationEnvelope{
		Kind: "tool.call", Lifecycle: core.ObservationLifecycleStart, AgentID: h.agent.RouterAgentID,
		Content: &core.ObservationContent{ContentType: "application/json", Data: []byte(input)},
	})
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) later(d time.Duration) { *h.clock = h.clock.Add(d) }

// watched starts the watching of the brain's tool calls and reports a first
// one, so the topics' clocks run from the first turn.
func (h *harness) watched() {
	h.t.Helper()
	h.service.WatchMemoryUse()
	h.brainOpens(`{"command":"ls"}`)
}

// works lets time pass with the brain at work every other day, opening no
// topic, so the days count as days it could have used its memory. With seen
// unset, its tool calls are not reported.
func (h *harness) works(d time.Duration, seen bool) {
	h.t.Helper()
	for ; d >= 2*day; d -= 2 * day {
		h.later(2 * day)
		if seen {
			h.brainOpens(`{"command":"ls"}`)
		}
		h.brainTurn(nil)
	}
	h.later(d)
}

func (h *harness) memoryFileExists(file string) bool {
	h.t.Helper()
	home, _ := h.service.homeDir(h.agent.ID)
	_, err := os.Stat(filepath.Join(home, filepath.FromSlash(file)))
	return err == nil
}

// twoTopics has the brain write two topics and their index lines.
func twoTopics(t *testing.T) func(home string) {
	return func(home string) {
		appendMemory(t, home, "deploys.md", "# Deploys\nDeploy on Fridays.\n")
		appendMemory(t, home, "people.md", "# People\nAlice decides releases.\n")
		appendMemory(t, home, memoryIndexFile, "- [Deploys](deploys.md) — how we ship\n- [People](people.md) — who decides what\n")
	}
}

func TestAnUnusedTopicGoesColdAndComesBackWhenOpened(t *testing.T) {
	h := newHarness(t)
	h.watched()
	h.brainTurn(twoTopics(t))
	home, _ := h.service.homeDir(h.agent.ID)

	// The brain opens people.md after 20 days, by its absolute path.
	h.works(20*day, true)
	h.brainOpens(`{"file_path":"` + filepath.ToSlash(home) + `/memory/people.md"}`)
	h.brainTurn(nil)
	if !h.memoryFileExists("memory/deploys.md") {
		t.Fatal("deploys.md went cold after 20 days")
	}

	h.works(11*day, true)
	h.brainTurn(nil)
	if h.memoryFileExists("memory/deploys.md") || !h.memoryFileExists("memory/cold/deploys.md") {
		t.Fatal("deploys.md, unused for 31 days, did not move to memory/cold/")
	}
	if !h.memoryFileExists("memory/people.md") {
		t.Fatal("people.md was opened 11 days ago and still went cold")
	}
	index := readMemory(t, h, "memory/MEMORY.md")
	if strings.Contains(index, "deploys.md") || !strings.Contains(index, "- [People](people.md) — who decides what") {
		t.Fatalf("index after cooling:\n%s", index)
	}
	if cold := readMemory(t, h, "memory/cold/MEMORY.md"); !strings.Contains(cold, "- [Deploys](deploys.md) — how we ship") {
		t.Fatalf("cold index:\n%s", cold)
	}
	if shown := h.service.memoryIndex(h.agent.ID); !strings.Contains(shown, "1 more in memory/cold/") {
		t.Fatalf("the brain is not told about cold topics:\n%s", shown)
	}
	versions, err := h.service.MemoryVersions(context.Background(), h.agent.ID, "memory/deploys.md")
	if err != nil || len(versions) == 0 || !strings.Contains(versions[0].Cause, "went cold: not opened or changed in 30 days") {
		t.Fatalf("history of the cooled topic = %+v, %v", versions, err)
	}

	// The move is AgentMux's: the next turn, someone else's, tags nothing.
	h.writingRouter(func(string) {})
	h.ingest("mallory", "github:o/r#1", "hello", true)
	h.settle()
	if cold := readMemory(t, h, "memory/cold/MEMORY.md"); strings.Contains(cold, provenanceMark) {
		t.Fatalf("a moved line was tagged as if a turn wrote it:\n%s", cold)
	}

	// Opening the cold topic, by a relative path in a shell command, brings
	// it back at the end of the next turn.
	h.brainOpens(`{"command":"cat memory/cold/deploys.md"}`)
	h.brainTurn(nil)
	if !h.memoryFileExists("memory/deploys.md") || h.memoryFileExists("memory/cold/deploys.md") {
		t.Fatal("an opened cold topic did not come back")
	}
	if index := readMemory(t, h, "memory/MEMORY.md"); !strings.Contains(index, "- [Deploys](deploys.md) — how we ship") {
		t.Fatalf("index after the topic came back:\n%s", index)
	}
	if cold := readMemory(t, h, "memory/cold/MEMORY.md"); strings.Contains(cold, "deploys.md") {
		t.Fatalf("cold index still lists the topic:\n%s", cold)
	}
	if shown := h.service.memoryIndex(h.agent.ID); strings.Contains(shown, "memory/cold/") {
		t.Fatalf("nothing is cold, and the brain is told otherwise:\n%s", shown)
	}
}

func TestChangingATopicCountsAsUse(t *testing.T) {
	h := newHarness(t)
	h.watched()
	h.brainTurn(twoTopics(t))
	h.works(20*day, true)
	h.brainTurn(func(home string) { appendMemory(t, home, "deploys.md", "Never on holidays.\n") })
	h.works(15*day, true)
	h.brainTurn(nil)
	if !h.memoryFileExists("memory/deploys.md") {
		t.Fatal("deploys.md was changed 15 days ago and went cold")
	}
	if h.memoryFileExists("memory/people.md") {
		t.Fatal("people.md, untouched for 35 days, stayed")
	}
	// Writing to a cold topic brings it back too.
	h.brainTurn(func(home string) { appendMemory(t, home, "cold/people.md", "Bob decides budgets.\n") })
	if got := readMemory(t, h, "memory/people.md"); !strings.Contains(got, "Bob decides budgets.") {
		t.Fatalf("people.md = %q", got)
	}
}

func TestNothingGoesColdWhileTheBrainIsNotWatched(t *testing.T) {
	h := newHarness(t)
	h.brainTurn(twoTopics(t))
	h.works(60*day, false)
	if !h.memoryFileExists("memory/deploys.md") {
		t.Fatal("a topic went cold with no observation bus")
	}

	// Watching starts, but the brain's framework reports no tool call.
	h.service.WatchMemoryUse()
	h.works(60*day, false)
	if !h.memoryFileExists("memory/deploys.md") {
		t.Fatal("a topic went cold before any tool call of the brain was seen")
	}

	// The first tool call seen starts the clocks: the 120 days before it,
	// in which the brain may have opened anything, do not count.
	h.works(28*day, true)
	if !h.memoryFileExists("memory/deploys.md") {
		t.Fatal("days the brain was not watched counted as unused")
	}
	h.works(6*day, true)
	if h.memoryFileExists("memory/deploys.md") {
		t.Fatal("a topic unused for 30 watched days stayed")
	}
}

func TestTimeWithoutWorkForgetsNothing(t *testing.T) {
	h := newHarness(t)
	h.watched()
	h.brainTurn(twoTopics(t))
	// Nobody writes to the agent for 25 days. Then it works on three days.
	h.later(25 * day)
	h.works(6*day, true)
	if !h.memoryFileExists("memory/deploys.md") {
		t.Fatal("a topic went cold after 31 days of which the agent worked on four")
	}
	// Once it has worked on ten days without opening the topic, it goes.
	h.works(14*day, true)
	if h.memoryFileExists("memory/deploys.md") {
		t.Fatal("a topic unused over ten working days stayed")
	}

	// An agent away for longer than the period comes back to its index.
	away := newHarness(t)
	away.watched()
	away.brainTurn(twoTopics(t))
	away.works(24*day, true)
	away.later(60 * day)
	away.works(4*day, true)
	if !away.memoryFileExists("memory/deploys.md") {
		t.Fatal("an agent nobody wrote to for 60 days lost its index on the day it came back")
	}
}

func TestKeptTopicsAndDisabledForgettingStay(t *testing.T) {
	h := newHarness(t)
	h.watched()
	h.brainTurn(func(home string) {
		appendMemory(t, home, "deploys.md", "Deploy on Fridays.\n")
		appendMemory(t, home, "people.md", "Alice decides releases.\n")
		appendMemory(t, home, memoryIndexFile, "- [Deploys](deploys.md) — how we ship\n- [People](people.md) — Alice decides releases #keep\n")
	})
	h.works(40*day, true)
	if !h.memoryFileExists("memory/people.md") || h.memoryFileExists("memory/deploys.md") {
		t.Fatal("#keep should hold people.md, and deploys.md should have gone cold")
	}

	other := newHarness(t)
	other.watched()
	other.agent.MemoryForgetting = &core.SuperAgentMemoryForgetting{Disabled: true}
	if err := other.store.UpsertSuperAgent(context.Background(), other.agent); err != nil {
		t.Fatal(err)
	}
	other.brainTurn(twoTopics(t))
	other.works(80*day, true)
	if !other.memoryFileExists("memory/deploys.md") {
		t.Fatal("a topic went cold with forgetting turned off")
	}
}

func TestAColdTopicIsDeletedOnlyWhenTheAgentAsksForIt(t *testing.T) {
	h := newHarness(t)
	h.watched()
	h.brainTurn(twoTopics(t))
	h.works(100*day, true)
	if !h.memoryFileExists("memory/cold/deploys.md") {
		t.Fatal("a cold topic was deleted though delete_after_days is not set")
	}

	h.agent.MemoryForgetting = &core.SuperAgentMemoryForgetting{CoolAfterDays: 7, DeleteAfterDays: 60}
	if err := h.store.UpsertSuperAgent(context.Background(), h.agent); err != nil {
		t.Fatal(err)
	}
	// people.md is opened while cold, so it comes back and is not deleted.
	h.brainOpens(`{"command":"cat memory/cold/people.md"}`)
	h.brainTurn(nil)
	if h.memoryFileExists("memory/cold/deploys.md") {
		t.Fatal("a topic cold and unopened for 70 days was not deleted")
	}
	if !h.memoryFileExists("memory/people.md") {
		t.Fatal("the opened topic did not come back")
	}
	if cold := readMemory(t, h, "memory/cold/MEMORY.md"); strings.Contains(cold, "deploys.md") {
		t.Fatalf("cold index still lists the deleted topic:\n%s", cold)
	}
	versions, err := h.service.MemoryVersions(context.Background(), h.agent.ID, "memory/cold/deploys.md")
	if err != nil || len(versions) == 0 || !strings.Contains(versions[0].Cause, "forgotten: cold and unopened for 60 days") {
		t.Fatalf("history of the deleted topic = %+v, %v", versions, err)
	}
	restored, err := h.service.MemoryVersionContent(context.Background(), h.agent.ID, "memory/cold/deploys.md", versions[0].ID)
	if err != nil || !strings.Contains(restored.Content, "Deploy on Fridays.") {
		t.Fatalf("the deleted topic's last version = %+v, %v", restored, err)
	}
}

func TestMemoryTopicsListsTiersAndAPersonCanMoveATopic(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.brainTurn(twoTopics(t))
	tiers, err := h.service.MemoryTopics(ctx, h.agent.ID)
	if err != nil || len(tiers.Topics) != 2 || tiers.Forgetting || !strings.Contains(tiers.Reason, "observability is off") {
		t.Fatalf("unwatched: %+v, %v", tiers, err)
	}
	h.service.WatchMemoryUse()
	h.brainOpens(`{"command":"cat memory/people.md"}`)
	tiers, err = h.service.MemoryTopics(ctx, h.agent.ID)
	if err != nil || !tiers.Forgetting || tiers.CoolAfterDays != 30 || tiers.DeleteAfterDays != 0 {
		t.Fatalf("watched: %+v, %v", tiers, err)
	}
	people := tiers.Topics[1]
	if people.File != "memory/people.md" || people.Reads != 1 || people.Cold || people.CoolsAt == nil ||
		!people.CoolsAt.Equal(h.clock.Add(30*day)) || people.Line != "- [People](people.md) — who decides what" {
		t.Fatalf("people.md = %+v", people)
	}

	if err := h.service.MoveMemoryTopic(ctx, h.agent.ID, "memory/people.md", true, "ning"); err != nil {
		t.Fatal(err)
	}
	tiers, _ = h.service.MemoryTopics(ctx, h.agent.ID)
	if got := tiers.Topics[1]; got.File != "memory/cold/people.md" || !got.Cold || got.ColdSince == nil || got.DeletedAt != nil {
		t.Fatalf("after a person sent it away: %+v", got)
	}
	// It stays cold through turns that do not open it, and the move is not
	// taken for a turn's change.
	h.brainTurn(nil)
	if !h.memoryFileExists("memory/cold/people.md") {
		t.Fatal("a topic a person sent to cold storage came back by itself")
	}
	if err := h.service.MoveMemoryTopic(ctx, h.agent.ID, "memory/cold/people.md", false, "ning"); err != nil {
		t.Fatal(err)
	}
	if !h.memoryFileExists("memory/people.md") {
		t.Fatal("a person could not bring a topic back")
	}
	if err := h.service.MoveMemoryTopic(ctx, h.agent.ID, "memory/MEMORY.md", true, ""); err == nil {
		t.Fatal("the index was accepted as a topic")
	}
	if err := h.service.MoveMemoryTopic(ctx, h.agent.ID, "memory/missing.md", true, ""); err != ErrNotFound {
		t.Fatalf("a missing topic: %v", err)
	}
}

func TestOnlyTheBrainsOwnToolCallsCount(t *testing.T) {
	h := newHarness(t)
	h.service.WatchMemoryUse()
	h.brainTurn(twoTopics(t))
	ctx := context.Background()
	observe := func(envelope core.ObservationEnvelope) {
		t.Helper()
		if err := h.service.ObserveMemoryUse(ctx, envelope); err != nil {
			t.Fatal(err)
		}
	}
	input := &core.ObservationContent{Data: []byte(`{"command":"cat memory/people.md"}`)}
	// Another Agent's call, a call's result and a turn are no use of it.
	observe(core.ObservationEnvelope{Kind: "tool.call", Lifecycle: core.ObservationLifecycleStart, AgentID: "someone-else", Content: input})
	observe(core.ObservationEnvelope{Kind: "tool.call", Lifecycle: core.ObservationLifecycleEnd, AgentID: h.agent.RouterAgentID, Content: input})
	observe(core.ObservationEnvelope{Kind: "agent.turn", Lifecycle: core.ObservationLifecycleStart, AgentID: h.agent.RouterAgentID, Content: input})
	// Nor is the index, which names every topic without a folder.
	h.brainOpens(`{"file_path":"memory/MEMORY.md","content":"- [People](people.md)\n- [Deploys](deploys.md)"}`)
	tiers, _ := h.service.MemoryTopics(ctx, h.agent.ID)
	for _, topic := range tiers.Topics {
		if topic.Reads != 0 {
			t.Fatalf("%s counted a read: %+v", topic.File, topic)
		}
	}
	// A path with escaped separators is still the file.
	h.brainOpens(`{"command":"type memory\\people.md"}`)
	h.brainOpens(`{"file_path":"memory\/people.md"}`)
	tiers, _ = h.service.MemoryTopics(ctx, h.agent.ID)
	if tiers.Topics[0].Reads != 0 || tiers.Topics[1].Reads != 2 {
		t.Fatalf("reads = %+v", tiers.Topics)
	}
}

func TestForgettingSettingsAreChecked(t *testing.T) {
	agent := core.SuperAgent{MemoryForgetting: &core.SuperAgentMemoryForgetting{}}
	if err := normalizeMemoryForgetting(&agent); err != nil || agent.MemoryForgetting != nil {
		t.Fatalf("an empty setting should be dropped: %+v, %v", agent.MemoryForgetting, err)
	}
	for _, bad := range []core.SuperAgentMemoryForgetting{{CoolAfterDays: -1}, {DeleteAfterDays: maxForgettingDays + 1}} {
		agent.MemoryForgetting = &bad
		if err := normalizeMemoryForgetting(&agent); err == nil {
			t.Fatalf("%+v was accepted", bad)
		}
	}
	enabled, cool, remove := forgettingPace(core.SuperAgent{})
	if !enabled || cool != 30*day || remove != 0 {
		t.Fatalf("defaults = %v, %v, %v", enabled, cool, remove)
	}
}

func TestIndexLinesMoveWholeAndATopicWithoutALineGetsOne(t *testing.T) {
	index := "# Memory\n\n- [Deploys](deploys.md) — how we ship · from: Bob (github)\n- [People](./people.md)\n- [Old deploys](old-deploys.md)\n"
	rest, taken := takeIndexLines(index, "deploys.md")
	if len(taken) != 1 || taken[0] != "- [Deploys](deploys.md) — how we ship · from: Bob (github)" || strings.Contains(rest, "](deploys.md)") || !strings.Contains(rest, "old-deploys.md") {
		t.Fatalf("taken = %q, rest:\n%s", taken, rest)
	}
	if _, taken := takeIndexLines(index, "people.md"); len(taken) != 1 {
		t.Fatalf("a ./ link was not found: %q", taken)
	}
	if got := addIndexLines("", []string{"- [A](a.md)"}, coldIndexStarter); got != coldIndexStarter+"- [A](a.md)\n" {
		t.Fatalf("a new cold index = %q", got)
	}
	if got := topicTitle("\n# Deploys\ntext", "deploys.md"); got != "Deploys" {
		t.Fatalf("title = %q", got)
	}
	if got := topicTitle("no heading", "deploys.md"); got != "deploys" {
		t.Fatalf("title = %q", got)
	}
}
