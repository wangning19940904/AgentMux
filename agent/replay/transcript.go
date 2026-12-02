package replay

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/sessions"
)

// transcript is a session's native transcript, the counterpart of a Codex
// or Claude Code session file: the Console's Sessions page reads it through
// the sessions package. Writing is best effort and never fails a turn.
type transcript struct {
	path      string
	sessionID string
	workDir   string

	mu       sync.Mutex
	warned   bool
	turnID   string
	answer   string // last answer written this turn
	pending  *core.Event
	pendings string // type and item of pending
	// written is the text already written per type and item this turn: an
	// item that resumes after a tool call writes only what is new.
	written map[string]string
}

func newTranscript(dir, sessionID, workDir string) *transcript {
	if dir == "" {
		return nil
	}
	return &transcript{path: filepath.Join(dir, sessionID+".jsonl"), sessionID: sessionID, workDir: workDir}
}

func (t *transcript) write(msg sessions.Message) {
	now := time.Now().UTC()
	msg.Timestamp = now
	var lines []sessions.ReplayRecord
	if _, err := os.Stat(t.path); os.IsNotExist(err) {
		lines = append(lines, sessions.ReplayRecord{
			Type: sessions.ReplayRecordSession, SessionID: t.sessionID, ProjectDir: t.workDir, Timestamp: now,
		})
	}
	lines = append(lines, sessions.ReplayRecord{Type: sessions.ReplayRecordMessage, Timestamp: now, Message: &msg})
	var data []byte
	for _, line := range lines {
		encoded, err := json.Marshal(line)
		if err != nil {
			t.warn(err)
			return
		}
		data = append(append(data, encoded...), '\n')
	}
	err := os.MkdirAll(filepath.Dir(t.path), 0o700)
	if err == nil {
		var f *os.File
		if f, err = os.OpenFile(t.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			_, err = f.Write(data)
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
		}
	}
	if err != nil {
		t.warn(err)
	}
}

func (t *transcript) warn(err error) {
	if !t.warned {
		t.warned = true
		slog.Warn("replay transcript not written", "path", t.path, "err", err)
	}
}

// beginTurn records the prompt.
func (t *transcript) beginTurn(turnID, prompt string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.turnID, t.answer, t.pending, t.pendings = turnID, "", nil, ""
	t.written = map[string]string{}
	t.write(sessions.Message{Role: "user", Kind: "message", Content: prompt})
}

// event records one delivered event. Streamed output and reasoning are kept
// until their item ends, so the transcript holds whole messages.
func (t *transcript) event(ev *core.Event) {
	if t == nil || ev == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if ev.Type == core.EventOutput || ev.Type == core.EventThinking {
		key := string(ev.Type) + "\x00" + ev.ItemID
		if t.pending != nil && t.pendings != key {
			t.flushLocked()
		}
		if ev.Text != "" {
			copied := *ev
			t.pending, t.pendings = &copied, key
		}
		return
	}
	t.flushLocked()
	switch ev.Type {
	case core.EventToolUse:
		callID := firstNonEmpty(ev.ToolCallID, ev.ItemID)
		if callID != "" {
			// Fixtures reuse call ids; keep each turn's rows apart.
			callID = t.turnID + ":" + callID
		}
		t.write(sessions.Message{
			Role: "tool", Kind: "tool_call", ToolCallID: callID, ToolName: ev.ToolName,
			ToolInput:  firstNonEmpty(ev.ToolInputRaw, ev.ToolInput),
			ToolOutput: firstNonEmpty(ev.ToolResultRaw, ev.ToolResult),
			ToolStatus: ev.Status,
		})
	case core.EventPermission:
		if in := ev.Interaction; in != nil {
			t.write(sessions.Message{Role: "assistant", Kind: "approval", Content: "Approval requested: " + firstNonEmpty(in.Command, in.Title, string(in.Kind))})
		}
	case core.EventFinal:
		if ev.Text != "" && ev.Text != t.answer {
			t.answer = ev.Text
			t.write(sessions.Message{Role: "assistant", Kind: "message", Content: ev.Text})
		}
	case core.EventError:
		t.write(sessions.Message{Role: "assistant", Kind: "error", Content: errText(ev.Err)})
	case core.EventModelResponse:
		if ev.Status == "interrupted" {
			t.write(sessions.Message{Role: "assistant", Kind: "error", Content: "Turn interrupted"})
		}
	}
}

// decision records the answer to a permission request.
func (t *transcript) decision(decision string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.write(sessions.Message{Role: "assistant", Kind: "approval", Content: "Approval answered: " + decision})
}

// endTurn writes any output still pending.
func (t *transcript) endTurn() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.flushLocked()
}

func (t *transcript) flushLocked() {
	ev, key := t.pending, t.pendings
	t.pending, t.pendings = nil, ""
	if ev == nil {
		return
	}
	content := ev.Text
	if previous := t.written[key]; previous != "" && strings.HasPrefix(content, previous) {
		content = strings.TrimSpace(content[len(previous):])
	}
	if t.written == nil {
		t.written = map[string]string{}
	}
	t.written[key] = ev.Text
	if ev.Type == core.EventOutput {
		t.answer = ev.Text
	}
	if content == "" {
		return
	}
	kind := "message"
	if ev.Type == core.EventThinking {
		kind = "reasoning"
	}
	t.write(sessions.Message{Role: "assistant", Kind: kind, Content: content})
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func errText(err error) string {
	if err == nil {
		return "error"
	}
	return err.Error()
}
