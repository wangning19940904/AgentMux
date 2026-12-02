package replay

import (
	"bufio"
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/wangning19940904/AgentMux/core"
)

// FormatVersion is the fixture format this package reads and writes.
const FormatVersion = 1

// Control record kinds. A line whose "replay" field is empty is an event.
const (
	recordHeader = "header"
	recordTurn   = "turn"
)

// Record is one NDJSON line of a fixture. The first line is a header
// ({"replay":"header",...}); every turn starts with {"replay":"turn",...};
// every other line is one core.Event in the snake_case shape of Event plus
// the timing and branching fields below.
type Record struct {
	// Control lines.
	Replay      string `json:"replay,omitempty"`
	Version     int    `json:"version,omitempty"`
	Scenario    string `json:"scenario,omitempty"`
	Description string `json:"description,omitempty"`
	// Prompt on a turn line is the prompt the turn was recorded with. It is
	// informational: replay does not match it against what was sent.
	Prompt string `json:"prompt,omitempty"`

	// AfterMs is the delay since the previous event of the turn (or since
	// Send, or since the permission answer, for the first event after them).
	AfterMs int64 `json:"after_ms,omitempty"`
	// When plays the event only if the turn's latest permission answer
	// matches: "accept" (accept, acceptForSession, answered), "decline"
	// (decline, cancel) or an exact decision.
	When string `json:"when,omitempty"`
	// Delta appends to the turn's accumulated output (or thinking) text, so a
	// long streamed answer does not repeat itself on every line. Text wins
	// when both are set.
	Delta string `json:"delta,omitempty"`

	// Event fields, mirroring core.Event.
	Type          core.EventType         `json:"type,omitempty"`
	EventID       string                 `json:"event_id,omitempty"`
	TurnID        string                 `json:"turn_id,omitempty"`
	ItemID        string                 `json:"item_id,omitempty"`
	Text          string                 `json:"text,omitempty"`
	Final         bool                   `json:"final,omitempty"`
	Error         string                 `json:"error,omitempty"`
	Status        string                 `json:"status,omitempty"`
	DurationMs    int64                  `json:"duration_ms,omitempty"`
	Usage         *Usage                 `json:"usage,omitempty"`
	ToolUse       string                 `json:"tool_use,omitempty"`
	ToolCallID    string                 `json:"tool_call_id,omitempty"`
	ToolName      string                 `json:"tool_name,omitempty"`
	ToolInput     string                 `json:"tool_input,omitempty"`
	ToolInputRaw  string                 `json:"tool_input_raw,omitempty"`
	ToolResult    string                 `json:"tool_result,omitempty"`
	ToolResultRaw string                 `json:"tool_result_raw,omitempty"`
	Metadata      map[string]string      `json:"metadata,omitempty"`
	Interaction   *core.AgentInteraction `json:"interaction,omitempty"`
}

// Usage is core.TurnUsage with snake_case JSON names.
type Usage struct {
	Model            string `json:"model,omitempty"`
	RequestID        string `json:"request_id,omitempty"`
	RequestedModel   string `json:"requested_model,omitempty"`
	ResolvedModel    string `json:"resolved_model,omitempty"`
	InputTokens      int64  `json:"input_tokens,omitempty"`
	OutputTokens     int64  `json:"output_tokens,omitempty"`
	CacheReadTokens  int64  `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64  `json:"cache_write_tokens,omitempty"`
	ReasoningTokens  int64  `json:"reasoning_tokens,omitempty"`
	TotalTokens      int64  `json:"total_tokens,omitempty"`
	Cumulative       bool   `json:"cumulative,omitempty"`
	Attempt          int    `json:"attempt,omitempty"`
	TTFTMs           int64  `json:"ttft_ms,omitempty"`
	DurationMs       int64  `json:"duration_ms,omitempty"`
}

func usageFromCore(u *core.TurnUsage) *Usage {
	if u == nil {
		return nil
	}
	return &Usage{
		Model: u.Model, RequestID: u.RequestID, RequestedModel: u.RequestedModel, ResolvedModel: u.ResolvedModel,
		InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, CacheReadTokens: u.CacheReadTokens,
		CacheWriteTokens: u.CacheWriteTokens, ReasoningTokens: u.ReasoningTokens, TotalTokens: u.TotalTokens,
		Cumulative: u.Cumulative, Attempt: u.Attempt, TTFTMs: u.TTFTMs, DurationMs: u.DurationMs,
	}
}

func (u *Usage) core() *core.TurnUsage {
	if u == nil {
		return nil
	}
	return &core.TurnUsage{
		Model: u.Model, RequestID: u.RequestID, RequestedModel: u.RequestedModel, ResolvedModel: u.ResolvedModel,
		InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, CacheReadTokens: u.CacheReadTokens,
		CacheWriteTokens: u.CacheWriteTokens, ReasoningTokens: u.ReasoningTokens, TotalTokens: u.TotalTokens,
		Cumulative: u.Cumulative, Attempt: u.Attempt, TTFTMs: u.TTFTMs, DurationMs: u.DurationMs,
	}
}

// recordFromEvent converts an adapter event into a fixture line.
func recordFromEvent(ev *core.Event) Record {
	r := Record{
		Type: ev.Type, EventID: ev.EventID, TurnID: ev.TurnID, ItemID: ev.ItemID, Text: ev.Text,
		Final: ev.Final, Status: ev.Status, DurationMs: ev.DurationMs, Usage: usageFromCore(ev.Usage),
		ToolUse: ev.ToolUse, ToolCallID: ev.ToolCallID, ToolName: ev.ToolName, ToolInput: ev.ToolInput,
		ToolInputRaw: ev.ToolInputRaw, ToolResult: ev.ToolResult, ToolResultRaw: ev.ToolResultRaw,
	}
	if ev.Err != nil {
		r.Error = ev.Err.Error()
	}
	if len(ev.Metadata) > 0 {
		r.Metadata = make(map[string]string, len(ev.Metadata))
		for k, v := range ev.Metadata {
			r.Metadata[k] = v
		}
	}
	if ev.Interaction != nil {
		interaction := *ev.Interaction
		interaction.RawParams = nil
		r.Interaction = &interaction
	}
	return r
}

// event builds the core.Event a fixture line replays. text is the resolved
// text (Delta already applied).
func (r Record) event(text string) *core.Event {
	ev := &core.Event{
		Type: r.Type, EventID: r.EventID, TurnID: r.TurnID, ItemID: r.ItemID, Text: text,
		Final: r.Final, Status: r.Status, DurationMs: r.DurationMs, Usage: r.Usage.core(),
		ToolUse: r.ToolUse, ToolCallID: r.ToolCallID, ToolName: r.ToolName, ToolInput: r.ToolInput,
		ToolInputRaw: r.ToolInputRaw, ToolResult: r.ToolResult, ToolResultRaw: r.ToolResultRaw,
	}
	if r.Error != "" {
		ev.Err = errors.New(r.Error)
	}
	if len(r.Metadata) > 0 {
		ev.Metadata = make(map[string]string, len(r.Metadata))
		for k, v := range r.Metadata {
			ev.Metadata[k] = v
		}
	}
	if r.Interaction != nil {
		interaction := *r.Interaction
		interaction.Questions = append([]core.InteractionQuestion(nil), r.Interaction.Questions...)
		ev.Interaction = &interaction
	}
	return ev
}

// Fixture is a parsed recording: a scenario name and its turns in order.
type Fixture struct {
	Scenario    string
	Description string
	Turns       []Turn
}

// Turn is one recorded agent turn.
type Turn struct {
	Prompt string
	Events []Record
}

var knownEventTypes = map[core.EventType]bool{
	core.EventOutput: true, core.EventThinking: true, core.EventToolUse: true,
	core.EventModelRequest: true, core.EventModelResponse: true, core.EventCompaction: true,
	core.EventPermission: true, core.EventFinal: true, core.EventError: true,
}

// ParseFixture reads an NDJSON fixture. Blank lines are skipped.
func ParseFixture(r io.Reader) (*Fixture, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	var fixture *Fixture
	line := 0
	for scanner.Scan() {
		line++
		raw := bytes.TrimSpace(scanner.Bytes())
		if len(raw) == 0 {
			continue
		}
		var rec Record
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&rec); err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		switch {
		case fixture == nil:
			if rec.Replay != recordHeader {
				return nil, fmt.Errorf("line %d: the first record must be {\"replay\":\"header\"}", line)
			}
			if rec.Version != FormatVersion {
				return nil, fmt.Errorf("line %d: fixture version %d, want %d", line, rec.Version, FormatVersion)
			}
			if strings.TrimSpace(rec.Scenario) == "" {
				return nil, fmt.Errorf("line %d: header has no scenario", line)
			}
			fixture = &Fixture{Scenario: rec.Scenario, Description: rec.Description}
		case rec.Replay == recordTurn:
			fixture.Turns = append(fixture.Turns, Turn{Prompt: rec.Prompt})
		case rec.Replay != "":
			return nil, fmt.Errorf("line %d: unknown control record %q", line, rec.Replay)
		default:
			if len(fixture.Turns) == 0 {
				return nil, fmt.Errorf("line %d: event before the first {\"replay\":\"turn\"}", line)
			}
			if !knownEventTypes[rec.Type] {
				return nil, fmt.Errorf("line %d: unknown event type %q", line, rec.Type)
			}
			if rec.Type == core.EventPermission && (rec.Interaction == nil || rec.Interaction.ID == "") {
				return nil, fmt.Errorf("line %d: a permission event needs an interaction with an id", line)
			}
			if rec.AfterMs < 0 {
				return nil, fmt.Errorf("line %d: after_ms is negative", line)
			}
			turn := &fixture.Turns[len(fixture.Turns)-1]
			turn.Events = append(turn.Events, rec)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if fixture == nil {
		return nil, fmt.Errorf("empty fixture")
	}
	if len(fixture.Turns) == 0 {
		return nil, fmt.Errorf("fixture %q has no turns", fixture.Scenario)
	}
	return fixture, nil
}

//go:embed testdata/*.ndjson
var builtinFixtures embed.FS

// Library holds fixtures by scenario name.
type Library struct {
	fixtures map[string]*Fixture
}

// Names returns the scenario names, sorted.
func (l *Library) Names() []string {
	names := make([]string, 0, len(l.fixtures))
	for name := range l.fixtures {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Get returns the named fixture.
func (l *Library) Get(name string) (*Fixture, bool) {
	f, ok := l.fixtures[name]
	return f, ok
}

// Add stores a fixture, replacing one with the same scenario.
func (l *Library) Add(f *Fixture) {
	if l.fixtures == nil {
		l.fixtures = map[string]*Fixture{}
	}
	l.fixtures[f.Scenario] = f
}

// BuiltinLibrary returns the fixtures shipped in testdata/.
func BuiltinLibrary() (*Library, error) {
	lib := &Library{fixtures: map[string]*Fixture{}}
	if err := lib.addFS(builtinFixtures, "testdata"); err != nil {
		return nil, err
	}
	return lib, nil
}

// LoadDir adds every *.ndjson fixture in dir, replacing built-in ones with
// the same scenario.
func (l *Library) LoadDir(dir string) error {
	return l.addFS(os.DirFS(dir), ".")
}

func (l *Library) addFS(fsys fs.FS, dir string) error {
	matches, err := fs.Glob(fsys, filepath.ToSlash(filepath.Join(dir, "*.ndjson")))
	if err != nil {
		return err
	}
	for _, name := range matches {
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		fixture, err := ParseFixture(bytes.NewReader(data))
		if err != nil {
			return fmt.Errorf("replay fixture %s: %w", name, err)
		}
		l.Add(fixture)
	}
	return nil
}
