package phonecall

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
)

// scripted answers each CLI invocation by its subcommand.
func scripted(t *testing.T, answers map[string]string, seen *[][]string, stdins *[]string) commandRunner {
	return func(_ context.Context, args []string, stdin []byte) ([]byte, []byte, error) {
		*seen = append(*seen, args)
		if stdins != nil {
			*stdins = append(*stdins, string(stdin))
		}
		key := strings.Join(args, " ")
		for prefix, out := range answers {
			if strings.HasPrefix(key, prefix) {
				if strings.Contains(out, `"ok":false`) {
					return []byte(out), nil, errors.New("exit status 1")
				}
				return []byte(out), nil, nil
			}
		}
		t.Fatalf("unexpected command %q", key)
		return nil, nil, nil
	}
}

func TestCallpilotSubmitPollHangup(t *testing.T) {
	var seen [][]string
	var stdins []string
	c := NewCallpilot(CallpilotOptions{run: scripted(t, map[string]string{
		"--json run --request -": `{"ok":true,"result":{"task_id":"call-42","watch_url":"https://w.example/x","duration_ms":3}}`,
		"--json get --task-id call-42": `{"ok":true,"result":{"task_id":"call-42","status":"speaking","terminal":false,"retry_after_ms":3000,
			"conversation_history":[{"type":"text","role":"ai","content":"您好","id":17,"ts":1.5},
			{"type":"tool_request","role":"ai","tool_content":{"tool_call_id":"t1","tool_name":"hangup"}}]}}`,
		"--json close --task-id call-42": `{"ok":true,"result":{"task_id":"call-42","close_requested":true}}`,
	}, &seen, &stdins)})
	ctx := context.Background()
	sub, err := c.Submit(ctx, core.PhoneCallRequest{Name: "王", TargetPhone: "10086", Language: "zh", Voice: "amateur_female",
		Objective: "o", Background: "b", Strategy: "s", UserProfile: "u", Constraints: "c"})
	if err != nil || sub.TaskID != "call-42" || sub.WatchURL != "https://w.example/x" {
		t.Fatalf("sub=%+v err=%v", sub, err)
	}
	var task map[string]string
	if err := json.Unmarshal([]byte(stdins[0]), &task); err != nil || task["voice"] != "amateur_female" || task["target_phone"] != "10086" || len(task) != 11 {
		t.Fatalf("task=%v err=%v", task, err)
	}
	p, err := c.Poll(ctx, "call-42")
	if err != nil || p.Status != core.PhoneCallInProgress || p.Stage != "speaking" || p.RetryAfter.Seconds() != 3 {
		t.Fatalf("progress=%+v err=%v", p, err)
	}
	if len(p.Transcript) != 2 || p.Transcript[0].ID != "17" || p.Transcript[1].Tool != "hangup" {
		t.Fatalf("transcript=%+v", p.Transcript)
	}
	if err := c.Hangup(ctx, "call-42"); err != nil {
		t.Fatal(err)
	}
}

func TestCallpilotErrorsAndNullHistory(t *testing.T) {
	var seen [][]string
	c := NewCallpilot(CallpilotOptions{run: scripted(t, map[string]string{
		"--json run":  `{"ok":false,"error":{"code":"AUTH_REQUIRED","message":"登录态已失效","retryable":false}}`,
		"--json get ": `{"ok":true,"result":{"task_id":"call-1","status":"accepted","terminal":false,"conversation_history":null}}`,
	}, &seen, nil)})
	_, err := c.Submit(context.Background(), core.PhoneCallRequest{})
	if ErrorCode(err) != CodeAuthRequired {
		t.Fatalf("err = %v", err)
	}
	p, err := c.Poll(context.Background(), "call-1")
	if err != nil || p.Transcript != nil || p.Status != core.PhoneCallQueued {
		t.Fatalf("p=%+v err=%v", p, err)
	}
}

func TestCallpilotStatusMapping(t *testing.T) {
	for stage, want := range map[string]string{
		"accepted": core.PhoneCallQueued, "ringing": core.PhoneCallDialing, "thinking": core.PhoneCallInProgress,
		"finished": core.PhoneCallEnded, "precheck_failed": core.PhoneCallFailed, "mystery": "",
	} {
		if got := CallpilotStatus(stage, false); got != want {
			t.Errorf("%s -> %q, want %q", stage, got, want)
		}
	}
}

func TestParseCallpilotAuthStatus(t *testing.T) {
	in, account, problem := parseCallpilotAuthStatus("登录态有效。\n豆包用户：测试（UID 123）\n登录时间：x")
	if !in || account != "测试" || problem != "" {
		t.Fatalf("got %v %q %q", in, account, problem)
	}
	if in, _, problem := parseCallpilotAuthStatus("当前未登录。"); in || problem != "" {
		t.Fatalf("signed out: %v %q", in, problem)
	}
	if _, _, problem := parseCallpilotAuthStatus("无法连接代打服务\nmore"); problem != "无法连接代打服务" {
		t.Fatalf("problem = %q", problem)
	}
}

func TestCallpilotLoginReadsQRImage(t *testing.T) {
	png := filepath.Join(t.TempDir(), "qr.png")
	if err := os.WriteFile(png, []byte("\x89PNG"), 0o600); err != nil {
		t.Fatal(err)
	}
	var seen [][]string
	c := NewCallpilot(CallpilotOptions{run: scripted(t, map[string]string{
		"--json auth login --begin": `{"ok":true,"result":{"status":"waiting","login_id":"L1","expires_at":"2026-11-30T05:04:53Z","image_path":"` + png + `"}}`,
	}, &seen, nil)})
	login, err := c.BeginLogin(context.Background())
	if err != nil || login.LoginID != "L1" || !strings.HasPrefix(login.QRImage, "data:image/png;base64,") || login.ExpiresAt.IsZero() {
		t.Fatalf("login=%+v err=%v", login, err)
	}
}

func TestCallpilotFindsSkillDir(t *testing.T) {
	home := t.TempDir()
	dirs := DefaultCallpilotSearchDirs(home)
	c := NewCallpilot(CallpilotOptions{SearchDirs: dirs})
	if c.dir() != "" {
		t.Fatal("found a skill in an empty home")
	}
	skill := filepath.Join(home, ".agents/skills/o-callpilot")
	if err := os.MkdirAll(filepath.Join(skill, "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, callpilotScript), []byte("#"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c.dir() != skill {
		t.Fatalf("dir = %q", c.dir())
	}
	st := NewCallpilot(CallpilotOptions{Dir: filepath.Join(home, "missing")}).Status(context.Background())
	if st.Available || st.Error == "" {
		t.Fatalf("status = %+v", st)
	}
}
