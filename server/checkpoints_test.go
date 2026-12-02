package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/wangning19940904/AgentMux/checkpoint"
	"github.com/wangning19940904/AgentMux/core"
)

func TestCheckpointRoutes(t *testing.T) {
	srv, st := newTestServer(t)
	if rec := doJSON(t, srv, http.MethodGet, "/api/v1/checkpoints?conversation_id=x", nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("without the service: %d", rec.Code)
	}

	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.name=T", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "first"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	conv, _, err := st.GetOrCreateConversation(ctx, core.Conversation{Scope: "channel:c", ConversationKey: "chat:1", ChatID: "1", WorkDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	service := checkpoint.New(checkpoint.Options{Conversations: st, Settings: st, Tickets: st})
	srv.SetCheckpoints(service)
	if _, _, err := service.Capture(ctx, conv.ID, dir); err != nil {
		t.Fatal(err)
	}

	rec := doJSON(t, srv, http.MethodGet, "/api/v1/checkpoints?conversation_id="+conv.ID, nil)
	var listing checkpoint.Listing
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &listing) != nil || len(listing.Checkpoints) != 1 || listing.Restorable {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	rec = doJSON(t, srv, http.MethodGet, "/api/v1/checkpoints/diff?conversation_id="+conv.ID, nil)
	var diff checkpoint.Diff
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &diff) != nil || len(diff.Files) != 1 || diff.Files[0].Path != "a.txt" {
		t.Fatalf("diff: %d %s", rec.Code, rec.Body)
	}
	for _, tc := range []struct {
		body any
		code int
	}{
		{map[string]any{"conversation_id": conv.ID, "number": 1}, http.StatusBadRequest},                     // files_only missing
		{map[string]any{"conversation_id": conv.ID, "number": 1, "files_only": true}, http.StatusConflict},   // not a worktree
		{map[string]any{"conversation_id": "missing", "number": 1, "files_only": true}, http.StatusNotFound}, // no such conversation
	} {
		if rec := doJSON(t, srv, http.MethodPost, "/api/v1/checkpoints/restore", tc.body); rec.Code != tc.code {
			t.Errorf("restore %v: %d %s, want %d", tc.body, rec.Code, rec.Body, tc.code)
		}
	}
	if rec := doJSON(t, srv, http.MethodGet, "/api/v1/checkpoints/diff?conversation_id="+conv.ID+"&number=x", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad number: %d", rec.Code)
	}
}
