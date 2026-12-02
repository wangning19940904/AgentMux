package sessions

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeReplayTranscript(t *testing.T, dir, sessionID string, records ...ReplayRecord) string {
	t.Helper()
	var b strings.Builder
	for _, rec := range records {
		line, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	b.WriteString("not json\n")
	path := filepath.Join(dir, sessionID+".jsonl")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReplayScannerListsAndReadsTranscripts(t *testing.T) {
	root := t.TempDir()
	t.Setenv(ReplayRootEnv, root)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	start := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	msg := func(m Message) *Message { return &m }
	path := writeReplayTranscript(t, root, "replay-abc",
		ReplayRecord{Type: ReplayRecordSession, SessionID: "replay-abc", ProjectDir: "/home/user/acme/app", Timestamp: start},
		ReplayRecord{Type: ReplayRecordMessage, Timestamp: start, Message: msg(Message{Role: "user", Content: "Run the tests"})},
		ReplayRecord{Type: ReplayRecordMessage, Timestamp: start.Add(time.Second), Message: msg(Message{Role: "tool", ToolCallID: "t1:call", ToolName: "Bash", ToolInput: "go test ./...", ToolStatus: "in_progress"})},
		ReplayRecord{Type: ReplayRecordMessage, Timestamp: start.Add(2 * time.Second), Message: msg(Message{Role: "tool", ToolCallID: "t1:call", ToolOutput: "ok", ToolStatus: "completed"})},
		ReplayRecord{Type: ReplayRecordMessage, Timestamp: start.Add(3 * time.Second), Message: msg(Message{Role: "assistant", Content: "All tests pass."})},
	)
	// LastActiveAt starts from the file's mtime, so pin it below the records'
	// times; otherwise the result depends on when the test runs.
	if err := os.Chtimes(path, start, start); err != nil {
		t.Fatal(err)
	}

	svc := New()
	items, err := svc.List(context.Background(), ReplayProvider, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("items = %+v", items)
	}
	meta := items[0]
	if meta.SessionID != "replay-abc" || meta.ProviderID != ReplayProvider || meta.ProjectDir != "/home/user/acme/app" ||
		meta.Title != "Run the tests" || meta.MessageCount != 3 || !meta.CreatedAt.Equal(start) || !meta.LastActiveAt.Equal(start.Add(3*time.Second)) {
		t.Fatalf("meta = %+v", meta)
	}
	all, err := svc.List(context.Background(), "", "")
	if err != nil || len(all) != 1 {
		t.Fatalf("all providers = %+v, %v", all, err)
	}

	messages, err := svc.Messages(context.Background(), ResumeRequest{ProviderID: ReplayProvider, SessionID: "replay-abc"})
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 3 || messages[1].ToolInput != "go test ./..." || messages[1].ToolOutput != "ok" ||
		messages[1].ToolStatus != "completed" || messages[2].Content != "All tests pass." {
		t.Fatalf("messages = %+v", messages)
	}

	if err := svc.Delete(context.Background(), ResumeRequest{SourcePath: path}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("transcript not deleted: %v", err)
	}
}

func TestReplayScannerToleratesMissingRoot(t *testing.T) {
	t.Setenv(ReplayRootEnv, filepath.Join(t.TempDir(), "missing"))
	items, err := replayScanner{}.List(context.Background())
	if err != nil || len(items) != 0 {
		t.Fatalf("items = %+v, err = %v", items, err)
	}
}
