package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	sessionstore "github.com/wangning19940904/AgentMux/sessions"
)

// A channel conversation on the replay agent shows its transcript in the
// Sessions page: the row merges with the replay session file and the
// messages endpoint reads it. The row offers no resume or terminal, which a
// replay session cannot do.
func TestSessionsReadReplayConversationTranscript(t *testing.T) {
	root := t.TempDir()
	t.Setenv(sessionstore.ReplayRootEnv, root)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	srv, st := newTestServer(t)
	ctx := context.Background()
	now := time.Now().UTC()
	workDir := t.TempDir()

	var lines []byte
	for _, rec := range []sessionstore.ReplayRecord{
		{Type: sessionstore.ReplayRecordSession, SessionID: "replay-0a1b", ProjectDir: workDir, Timestamp: now},
		{Type: sessionstore.ReplayRecordMessage, Timestamp: now, Message: &sessionstore.Message{Role: "user", Content: "What does this repository do?"}},
		{Type: sessionstore.ReplayRecordMessage, Timestamp: now, Message: &sessionstore.Message{Role: "assistant", Kind: "message", Content: "It serves a JSON API."}},
	} {
		line, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(append(lines, line...), '\n')
	}
	if err := os.WriteFile(filepath.Join(root, "replay-0a1b.jsonl"), lines, 0o600); err != nil {
		t.Fatal(err)
	}

	agent := core.AgentInstance{ID: "agent-replay", Name: "Replay dev", RuntimeID: "replay", Enabled: true, CreatedAt: now, UpdatedAt: now}
	if err := st.UpsertAgentInstance(ctx, &agent); err != nil {
		t.Fatal(err)
	}
	channel := core.Channel{ID: "channel-hook", Name: "Webhook", Type: "webhook", AgentID: agent.ID, Enabled: true, CreatedAt: now, UpdatedAt: now}
	if err := st.UpsertChannel(ctx, &channel); err != nil {
		t.Fatal(err)
	}
	conversation, _, err := st.GetOrCreateConversation(ctx, core.Conversation{
		Scope: "channel:" + channel.ID, ConversationKey: "chat:dev-1", ChatID: "dev-1", AgentID: agent.ID,
		WorkDir: workDir, NativeSessionID: "replay-0a1b",
	})
	if err != nil {
		t.Fatal(err)
	}

	rec := doJSON(t, srv, http.MethodGet, "/api/v1/sessions", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	var rows []sessionstore.Meta
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ConversationID != conversation.ID || rows[0].ProviderID != "replay" ||
		rows[0].MessageCount != 2 || rows[0].Title != "What does this repository do?" || rows[0].Available || rows[0].FileBacked {
		t.Fatalf("rows = %+v", rows)
	}

	rec = doJSON(t, srv, http.MethodGet, "/api/v1/sessions/messages?conversation_id="+conversation.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("messages: %d %s", rec.Code, rec.Body)
	}
	var messages []sessionstore.Message
	if err := json.Unmarshal(rec.Body.Bytes(), &messages); err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 || messages[0].Role != "user" || messages[1].Content != "It serves a JSON API." {
		t.Fatalf("messages = %+v", messages)
	}
}
