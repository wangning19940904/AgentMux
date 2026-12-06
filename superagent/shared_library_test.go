package superagent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/library"
)

// libraryStub is a shared library with one skill and one memory topic.
type libraryStub struct {
	catalog library.Catalog
	inline  []bool
}

func (l *libraryStub) Catalog(context.Context) library.Catalog { return l.catalog }

func (l *libraryStub) Select(_ context.Context, selection library.Selection, inline bool) library.Selected {
	l.inline = append(l.inline, inline)
	selected := library.Selected{Instructions: l.catalog.Instructions}
	for _, name := range selection.Skills {
		if name != "review" {
			selected.Unknown = append(selected.Unknown, "skill "+name)
			continue
		}
		skill := library.SelectedSkill{Name: "review", Description: "Review a diff", Path: "/lib/skills/review/SKILL.md"}
		if inline {
			skill.Body = "Read the diff first."
		}
		selected.Skills = append(selected.Skills, skill)
	}
	for _, name := range selection.Topics {
		if name != "people.md" {
			selected.Unknown = append(selected.Unknown, "memory topic "+name)
			continue
		}
		selected.Topics = append(selected.Topics, library.Topic{File: "people.md", Title: "People", Content: "Ana owns billing."})
	}
	return selected
}

func newLibraryStub() *libraryStub {
	return &libraryStub{catalog: library.Catalog{
		InstructionsPath: "/lib/AGENTS.md", Instructions: "Never push to main.", MemoryDir: "/lib/memory",
		Skills: []library.Entry{{Name: "review", Description: "Review a diff"}},
		Topics: []library.Entry{{Name: "people.md", Description: "People: who owns what"}},
	}}
}

// onFirstEvent answers the first event with answer and later ones, such as a
// worker's report, with nothing.
func onFirstEvent(answer func(core.InvocationRequest) (string, error)) func(core.InvocationRequest) (string, error) {
	calls := 0
	return func(req core.InvocationRequest) (string, error) {
		if calls++; calls > 1 {
			return "", nil
		}
		return answer(req)
	}
}

// captureInputs records what each worker turn is sent.
func captureInputs(h *harness) func() []string {
	var mu sync.Mutex
	var inputs []string
	h.workers.run = func(_ context.Context, call workerCall) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		inputs = append(inputs, call.input)
		return "done", nil
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(inputs)
	}
}

func TestTheBrainIsShownTheSharedLibrary(t *testing.T) {
	var prompt strings.Builder
	catalog := newLibraryStub().catalog
	writeRouterContext(&prompt, core.SuperAgent{Name: "sa"}, nil, routerContext{Library: &catalog})
	text := prompt.String()
	for _, want := range []string{"SHARED INSTRUCTIONS (/lib/AGENTS.md", "Never push to main.", "SHARED LIBRARY", `"name": "review"`, `"name": "people.md"`, "/lib/memory"} {
		if !strings.Contains(text, want) {
			t.Errorf("the brain's context lacks %q:\n%s", want, text)
		}
	}
	if strings.Index(text, "SHARED LIBRARY") > strings.Index(text, "MEMORY INDEX") {
		t.Error("the agent's own memory index must stay last")
	}

	prompt.Reset()
	writeRouterContext(&prompt, core.SuperAgent{Name: "sa"}, nil, routerContext{})
	if strings.Contains(prompt.String(), "SHARED") {
		t.Errorf("an agent without a library is told of one:\n%s", prompt.String())
	}
	prompt.Reset()
	writeRouterContext(&prompt, core.SuperAgent{Name: "sa"}, nil, routerContext{Library: &library.Catalog{Instructions: "Rules."}})
	if text := prompt.String(); !strings.Contains(text, "SHARED INSTRUCTIONS") || strings.Contains(text, "SHARED LIBRARY") {
		t.Errorf("a library with instructions only:\n%s", text)
	}
}

func TestAWorkerGetsOnlyWhatItsAcceptNames(t *testing.T) {
	h := newHarness(t)
	stub := newLibraryStub()
	h.service.library = stub
	h.router.answer = onFirstEvent(actions("Two tasks.",
		`{"action":"accept","worker_id":"local","title":"Review the fix","skills":["review","gone"],"context":["people.md"]}`,
		`{"action":"accept","worker_id":"remote","title":"Plain work"}`))
	inputs := captureInputs(h)
	h.ingest("alice", "github:o/r#1", "review then build", true)
	h.settle()
	var chosen, plain string
	for _, input := range inputs() {
		if strings.Contains(input, "Ticket: Review the fix") {
			chosen = input
		} else {
			plain = input
		}
	}
	if chosen == "" || plain == "" {
		t.Fatalf("both workers must have been started: %q", inputs())
	}
	for _, want := range []string{"SHARED INSTRUCTIONS", "Never push to main.", "SHARED MEMORY FOR THIS TICKET", "Ana owns billing.", "SKILLS FOR THIS TICKET", "/lib/skills/review/SKILL.md"} {
		if !strings.Contains(chosen, want) {
			t.Errorf("the worker's assignment lacks %q:\n%s", want, chosen)
		}
	}
	if strings.Contains(chosen, "gone") {
		t.Errorf("a skill the library does not hold reached the worker:\n%s", chosen)
	}
	if !strings.Contains(plain, "Never push to main.") {
		t.Errorf("every worker gets the shared instructions:\n%s", plain)
	}
	for _, unwanted := range []string{"SHARED MEMORY", "SKILLS FOR THIS TICKET", "Ana owns billing."} {
		if strings.Contains(plain, unwanted) {
			t.Errorf("a worker whose accept names nothing was given %q:\n%s", unwanted, plain)
		}
	}
}

func TestAWorkerOnAnotherMachineGetsASkillsText(t *testing.T) {
	h := newHarness(t)
	stub := newLibraryStub()
	h.service.library = stub
	h.router.answer = onFirstEvent(actions("On it.", `{"action":"accept","worker_id":"remote","title":"Review there","skills":["review"]}`))
	inputs := captureInputs(h)
	h.ingest("alice", "github:o/r#1", "review on the other machine", true)
	h.settle()
	if len(inputs()) != 1 {
		t.Fatalf("worker turns = %d", len(inputs()))
	}
	input := inputs()[0]
	if !strings.Contains(input, "Read the diff first.") || strings.Contains(input, "/lib/skills/review/SKILL.md") {
		t.Errorf("a remote worker must get the skill's text, not a path it cannot open:\n%s", input)
	}
}

func TestALargeLibraryIsListedWithinItsBudget(t *testing.T) {
	catalog := library.Catalog{MemoryDir: "/lib/memory"}
	for index := range 200 {
		catalog.Skills = append(catalog.Skills, library.Entry{Name: fmt.Sprintf("skill-%03d", index), Description: strings.Repeat("d", 150)})
	}
	var prompt strings.Builder
	writeLibrary(&prompt, &catalog, nil)
	text := prompt.String()
	if len([]rune(text)) > maxLibraryListRunes {
		t.Errorf("the listing holds %d characters", len([]rune(text)))
	}
	if !strings.Contains(text, "skill-000") || strings.Contains(text, "skill-199") || !strings.Contains(text, "more entries are not listed") {
		t.Errorf("the listing must keep the first entries and count the rest:\n%s", text[len(text)-300:])
	}
}

func TestARouterConversationIsShownTheLibraryOnceUntilItChanges(t *testing.T) {
	h := newHarness(t)
	stub := newLibraryStub()
	h.service.library = stub
	h.router.answer = func(core.InvocationRequest) (string, error) { return "", nil }
	event := func(text string) string {
		t.Helper()
		before := len(h.router.prompts)
		h.ingest("alice", "github:o/r#1", text, true)
		h.settle()
		if len(h.router.prompts) != before+1 {
			t.Fatalf("router turns for %q = %d", text, len(h.router.prompts)-before)
		}
		return h.router.prompts[before]
	}
	full := func(prompt string) bool {
		return strings.Contains(prompt, "Never push to main.") && strings.Contains(prompt, `"name": "review"`)
	}
	brief := func(prompt string) bool {
		return strings.Contains(prompt, "unchanged since they were last listed") && !strings.Contains(prompt, "Never push to main.") && !strings.Contains(prompt, `"name": "review"`)
	}
	if first := event("one"); !full(first) {
		t.Fatalf("the first event must list the library:\n%s", first)
	}
	if second := event("two"); !brief(second) || !strings.Contains(second, "1 skills, 1 memory topics, 0 MCP servers") {
		t.Fatalf("the second event must only say it is unchanged:\n%s", second)
	}
	// Another thread is another conversation.
	before := len(h.router.prompts)
	h.ingest("alice", "github:o/r#2", "elsewhere", true)
	h.settle()
	if !full(h.router.prompts[before]) {
		t.Fatal("another thread's first event must list the library")
	}
	// A change shows at once.
	stub.catalog.Instructions = "Never push to main. Ask before deleting."
	if changed := event("three"); !strings.Contains(changed, "Ask before deleting.") || !strings.Contains(changed, `"name": "review"`) {
		t.Fatalf("a changed library must be listed again:\n%s", changed)
	}
	// So does a turn the brain may not have read.
	for range libraryRefreshEvents {
		if !brief(event("more")) {
			t.Fatal("an unchanged library is listed again too early")
		}
	}
	if again := event("refresh"); !strings.Contains(again, "Ask before deleting.") {
		t.Fatalf("the library must be listed again after %d events:\n%s", libraryRefreshEvents, again)
	}
	*h.clock = h.clock.Add(libraryRefreshAfter + time.Minute)
	if later := event("later"); !strings.Contains(later, "Ask before deleting.") {
		t.Fatalf("the library must be listed again after %s:\n%s", libraryRefreshAfter, later)
	}
}

func TestAFailedRouterTurnListsTheLibraryAgain(t *testing.T) {
	h := newHarness(t)
	catalog := newLibraryStub().catalog
	view := routerContext{Library: &catalog}
	if note := h.service.libraryRepeat("k", view); note != "" {
		t.Fatalf("a conversation's first event got %q", note)
	}
	if note := h.service.libraryRepeat("k", view); note == "" {
		t.Fatal("the second event must get the one line")
	}
	h.service.libraryForget("k")
	if note := h.service.libraryRepeat("k", view); note != "" {
		t.Fatalf("after a failed turn the event got %q", note)
	}
	if note := h.service.libraryRepeat("none", routerContext{}); note != "" {
		t.Fatalf("an agent without a library got %q", note)
	}
}

func TestAnAgentWithSharedMemoryOffIsNotShownIt(t *testing.T) {
	for mode, want := range map[string]string{"": "", " On ": "", "OFF": "off"} {
		agent := core.SuperAgent{SharedMemory: mode}
		if err := normalizeSharedMemory(&agent); err != nil || agent.SharedMemory != want {
			t.Errorf("shared_memory %q = %q, %v; want %q", mode, agent.SharedMemory, err, want)
		}
	}
	if err := normalizeSharedMemory(&core.SuperAgent{SharedMemory: "some"}); err == nil {
		t.Error("an unknown shared_memory must be refused")
	}

	catalog := newLibraryStub().catalog
	off := core.SuperAgent{Name: "sa", SharedMemory: "off"}
	if libraryFor(core.SuperAgent{Name: "sa"}, &catalog) != &catalog {
		t.Error("an agent with the shared memory on is shown the library as it is")
	}
	var prompt strings.Builder
	writeRouterContext(&prompt, off, nil, routerContext{Library: libraryFor(off, &catalog)})
	text := prompt.String()
	for _, want := range []string{"Never push to main.", "SHARED LIBRARY", `"name": "review"`} {
		if !strings.Contains(text, want) {
			t.Errorf("the brain's context lacks %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{"people.md", "/lib/memory", `"memory"`} {
		if strings.Contains(text, unwanted) {
			t.Errorf("an agent with the shared memory off is shown %q:\n%s", unwanted, text)
		}
	}
	if len(catalog.Topics) != 1 {
		t.Error("the library's own catalog must not change")
	}
	if shown := libraryFor(off, &library.Catalog{MemoryDir: "/lib/memory", Topics: catalog.Topics}); shown != nil {
		t.Errorf("a library of memory only leaves nothing to show: %+v", shown)
	}
}

func TestAWorkerOfAnAgentWithSharedMemoryOffGetsNoTopics(t *testing.T) {
	h := newHarness(t)
	h.service.library = newLibraryStub()
	h.agent.SharedMemory = "off"
	if _, err := h.service.Save(context.Background(), h.agent); err != nil {
		t.Fatal(err)
	}
	h.router.answer = onFirstEvent(actions("On it.",
		`{"action":"accept","worker_id":"local","title":"Review the fix","skills":["review"],"context":["people.md"]}`))
	inputs := captureInputs(h)
	h.ingest("alice", "github:o/r#1", "review it", true)
	h.settle()
	if len(inputs()) != 1 {
		t.Fatalf("worker turns = %d", len(inputs()))
	}
	input := inputs()[0]
	if strings.Contains(input, "SHARED MEMORY") || strings.Contains(input, "Ana owns billing.") {
		t.Errorf("a topic reached the worker of an agent with the shared memory off:\n%s", input)
	}
	if !strings.Contains(input, "SKILLS FOR THIS TICKET") || !strings.Contains(input, "Never push to main.") {
		t.Errorf("skills and shared instructions still reach the worker:\n%s", input)
	}
}
