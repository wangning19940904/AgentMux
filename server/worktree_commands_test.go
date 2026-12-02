package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/workspace"
)

func worktreeTestRepository(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "project")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.email", "agentmux@example.test"},
		{"config", "user.name", "AgentMux Test"},
		{"commit", "-q", "--allow-empty", "-m", "initial"},
	} {
		if output, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	file := `{"setup": ["npm ci", "make env"], "teardown": "docker compose down"}`
	if err := os.WriteFile(filepath.Join(repo, workspace.ProjectFileName), []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}
	return repo
}

func TestWorktreeCommandApprovalAPI(t *testing.T) {
	s, st := newTestServer(t)
	repo := worktreeTestRepository(t)
	repository, _, err := workspace.RepositoryOf(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}

	rec := doJSON(t, s, http.MethodPost, "/api/v1/worktree-commands/approve", map[string]any{
		"repository": repo, "commands": []string{"npm ci"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("approve = %d %s", rec.Code, rec.Body)
	}
	if ok, err := st.WorktreeCommandApproved(context.Background(), repository, workspace.CommandDigest("npm ci")); err != nil || !ok {
		t.Fatalf("approved = %v, %v", ok, err)
	}
	// A command that could never run is not approved.
	rec = doJSON(t, s, http.MethodPost, "/api/v1/worktree-commands/approve", map[string]any{
		"repository": repo, "commands": []string{"npm ci && rm -rf /"},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("approve shell = %d %s", rec.Code, rec.Body)
	}

	rec = doJSON(t, s, http.MethodGet, "/api/v1/worktree-commands?repository="+url.QueryEscape(repo), nil)
	var listed worktreeCommandsResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &listed) != nil {
		t.Fatalf("list = %d %s", rec.Code, rec.Body)
	}
	if len(listed.Approvals) != 1 || listed.Approvals[0].Command != "npm ci" || listed.Approvals[0].ApprovedBy != "bridge token" {
		t.Fatalf("approvals = %+v", listed.Approvals)
	}
	file := listed.ProjectFile
	if file == nil || !file.Found || len(file.Commands) != 3 || !file.Commands[0].Approved || file.Commands[1].Approved || file.Commands[2].Kind != "teardown" {
		t.Fatalf("project file = %+v", file)
	}

	rec = doJSON(t, s, http.MethodDelete, "/api/v1/worktree-commands?repository="+url.QueryEscape(repo)+"&sha256="+workspace.CommandDigest("npm ci"), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke = %d %s", rec.Code, rec.Body)
	}
	if ok, _ := st.WorktreeCommandApproved(context.Background(), repository, workspace.CommandDigest("npm ci")); ok {
		t.Fatal("the approval stays after revoking")
	}
	rec = doJSON(t, s, http.MethodDelete, "/api/v1/worktree-commands?repository="+url.QueryEscape(repo)+"&sha256="+workspace.CommandDigest("npm ci"), nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("revoke again = %d", rec.Code)
	}

	rec = doJSON(t, s, http.MethodGet, "/api/v1/worktree-commands/runs?worktree="+url.QueryEscape(filepath.Join(repo, "missing")), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("runs = %d %s", rec.Code, rec.Body)
	}
}

func TestWorktreeCommandApprovalNeedsAnAdministrator(t *testing.T) {
	s, st := newTestServer(t)
	repo := worktreeTestRepository(t)
	member := &core.Principal{Account: &core.AccountIdentity{ID: "acct_member", Login: "member", Role: core.AccountRoleMember}}
	body := `{"repository": "` + repo + `", "commands": ["npm ci"]}`
	request := httptest.NewRequest(http.MethodPost, "/api/v1/worktree-commands/approve", strings.NewReader(body))
	request = request.WithContext(withPrincipal(request.Context(), member))
	recorder := httptest.NewRecorder()
	s.mux.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("member approve = %d %s", recorder.Code, recorder.Body)
	}
	approvals, err := st.ListWorktreeCommandApprovals(context.Background(), "")
	if err != nil || len(approvals) != 0 {
		t.Fatalf("approvals = %+v, %v", approvals, err)
	}
}
