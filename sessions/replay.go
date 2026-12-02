package sessions

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ReplayProvider is the provider id of the development replay agent
// (agent/replay), which keeps a transcript file per session the way the
// Codex and Claude Code CLIs do.
const ReplayProvider = "replay"

// ReplayRootEnv overrides where replay transcripts live.
const ReplayRootEnv = "AGENTMUX_REPLAY_SESSIONS"

// ReplayRoot returns the directory of replay transcripts:
// $AGENTMUX_REPLAY_SESSIONS, or ~/.agentmux/replay/sessions.
func ReplayRoot() string {
	if dir := strings.TrimSpace(os.Getenv(ReplayRootEnv)); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".agentmux", "replay", "sessions")
}

// Replay transcript record types.
const (
	ReplayRecordSession = "session"
	ReplayRecordMessage = "message"
)

// ReplayRecord is one line of a replay transcript, <ReplayRoot>/<session>.jsonl.
// The first line is a session record; every other line carries one Message.
// Tool messages with the same ToolCallID merge into one row.
type ReplayRecord struct {
	Type       string    `json:"type"`
	SessionID  string    `json:"session_id,omitempty"`
	ProjectDir string    `json:"project_dir,omitempty"`
	Timestamp  time.Time `json:"timestamp"`
	Message    *Message  `json:"message,omitempty"`
}

type replayScanner struct{}

func (replayScanner) List(ctx context.Context) ([]Meta, error) {
	entries, err := os.ReadDir(ReplayRoot())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Meta
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		path := filepath.Join(ReplayRoot(), entry.Name())
		meta, err := cachedSessionMeta(path, entry, parseReplayFile)
		if err == nil && meta.SessionID != "" {
			out = append(out, meta)
		}
	}
	return out, nil
}

func parseReplayFile(path string) (Meta, []Message, error) {
	f, err := os.Open(path)
	if err != nil {
		return Meta{}, nil, err
	}
	defer f.Close()
	// There is no CLI to resume a replay session in, so it is neither
	// Available (resume) nor FileBacked (open in a terminal); the Console
	// then offers only its transcript.
	meta := Meta{
		ProviderID: ReplayProvider,
		Surface:    "cli",
		SessionID:  strings.TrimSuffix(filepath.Base(path), ".jsonl"),
		SourcePath: path,
	}
	if info, err := f.Stat(); err == nil {
		meta.LastActiveAt = info.ModTime()
	}
	var messages []Message
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 32*1024*1024)
	for sc.Scan() {
		var rec ReplayRecord
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			continue
		}
		mergeTimes(&meta, rec.Timestamp)
		switch rec.Type {
		case ReplayRecordSession:
			if rec.SessionID != "" {
				meta.SessionID = rec.SessionID
			}
			meta.ProjectDir = rec.ProjectDir
		case ReplayRecordMessage:
			if rec.Message == nil {
				continue
			}
			msg := *rec.Message
			if msg.Timestamp.IsZero() {
				msg.Timestamp = rec.Timestamp
			}
			appendTranscriptMessage(&messages, msg)
			if meta.Title == "" && msg.Role == "user" && msg.Content != "" {
				meta.Title = truncate(msg.Content, 80)
			}
		}
	}
	if err := sc.Err(); err != nil {
		return Meta{}, nil, err
	}
	if meta.Title == "" {
		meta.Title = meta.SessionID
	}
	meta.MessageCount = len(messages)
	return meta, messages, nil
}
