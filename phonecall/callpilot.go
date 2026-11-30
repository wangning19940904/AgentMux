package phonecall

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// CallpilotName is the provider id of the o-callpilot skill.
const CallpilotName = "callpilot"

// CallpilotVoices are the voices the skill accepts.
var CallpilotVoices = []string{"default", "amateur_male", "amateur_female"}

const (
	callpilotScript        = "scripts/call_agent.py"
	callpilotStatusTTL     = 30 * time.Second
	callpilotCommandTimout = 90 * time.Second
)

// CallpilotOptions locate the o-callpilot skill. Every field is optional.
type CallpilotOptions struct {
	// Dir is the skill folder (the one holding SKILL.md). Empty searches
	// SearchDirs.
	Dir string
	// SearchDirs are tried in order when Dir is empty.
	SearchDirs []string
	// Python is the interpreter; empty looks for python3.
	Python string
	// StateDir is the skill's sign-in folder; empty uses the skill default.
	StateDir string
	// run replaces the process call in tests.
	run commandRunner
}

// commandRunner runs the skill with args and stdin and returns its stdout.
// A non-zero exit is not an error when stdout holds the JSON envelope.
type commandRunner func(ctx context.Context, args []string, stdin []byte) (stdout, stderr []byte, err error)

// DefaultCallpilotSearchDirs are the folders agents install skills into,
// globally, under home.
func DefaultCallpilotSearchDirs(home string) []string {
	if home == "" {
		return nil
	}
	var out []string
	for _, base := range []string{".claude/skills", ".agents/skills", ".codex/skills", ".trae/skills", ".cursor/skills"} {
		out = append(out, filepath.Join(home, base, "o-callpilot"))
	}
	return out
}

// Callpilot drives the o-callpilot skill's CLI (scripts/call_agent.py). The
// call itself runs in the provider's cloud; the CLI submits, polls and ends it.
type Callpilot struct {
	opts CallpilotOptions

	mu       sync.Mutex
	status   core.PhoneCallProviderStatus
	statusAt time.Time
}

// NewCallpilot builds the provider. Nothing is checked until first use, so a
// machine without the skill still starts.
func NewCallpilot(opts CallpilotOptions) *Callpilot {
	return &Callpilot{opts: opts}
}

func (c *Callpilot) Name() string { return CallpilotName }

// Voices are the voices the skill accepts.
func (c *Callpilot) Voices() []string { return CallpilotVoices }

// dir returns the skill folder in use, or "" when none is installed.
func (c *Callpilot) dir() string {
	candidates := c.opts.SearchDirs
	if strings.TrimSpace(c.opts.Dir) != "" {
		candidates = []string{expandHome(c.opts.Dir)}
	}
	for _, dir := range candidates {
		if info, err := os.Stat(filepath.Join(dir, callpilotScript)); err == nil && !info.IsDir() {
			return dir
		}
	}
	return ""
}

func (c *Callpilot) python() (string, error) {
	if p := strings.TrimSpace(c.opts.Python); p != "" {
		return expandHome(p), nil
	}
	if p, err := exec.LookPath("python3"); err == nil {
		return p, nil
	}
	// A desktop app starts with a short PATH; try the usual places.
	for _, p := range []string{"/usr/bin/python3", "/opt/homebrew/bin/python3", "/usr/local/bin/python3"} {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("python3 was not found; set [phone_calls] python")
}

func (c *Callpilot) exec(ctx context.Context, args []string, stdin []byte) ([]byte, []byte, error) {
	if c.opts.run != nil {
		return c.opts.run(ctx, args, stdin)
	}
	dir := c.dir()
	if dir == "" {
		return nil, nil, &Error{Code: CodeUnavailable, Message: "the o-callpilot skill is not installed"}
	}
	python, err := c.python()
	if err != nil {
		return nil, nil, &Error{Code: CodeUnavailable, Message: err.Error()}
	}
	full := []string{filepath.Join(dir, callpilotScript)}
	if c.opts.StateDir != "" {
		full = append(full, "--state-dir", expandHome(c.opts.StateDir))
	}
	full = append(full, args...)
	ctx, cancel := context.WithTimeout(ctx, callpilotCommandTimout)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PYTHONIOENCODING=utf-8", "PYTHONDONTWRITEBYTECODE=1")
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

// callpilotEnvelope is the CLI's --json output.
type callpilotEnvelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code      string         `json:"code"`
		Message   string         `json:"message"`
		Retryable bool           `json:"retryable"`
		Details   map[string]any `json:"details"`
	} `json:"error"`
}

// call runs a --json command and decodes its result into out.
func (c *Callpilot) call(ctx context.Context, out any, stdin []byte, args ...string) error {
	stdout, stderr, runErr := c.exec(ctx, append([]string{"--json"}, args...), stdin)
	var env callpilotEnvelope
	if err := json.Unmarshal(lastJSONLine(stdout), &env); err != nil {
		if runErr != nil {
			var perr *Error
			if errors.As(runErr, &perr) {
				return perr
			}
			return &Error{Code: CodeUnavailable, Message: firstLine(string(stderr), runErr.Error())}
		}
		return &Error{Code: "INVALID_OUTPUT", Message: "the calling skill printed no JSON result"}
	}
	if !env.OK || env.Error != nil {
		if env.Error == nil {
			return &Error{Code: "UNKNOWN", Message: "the calling skill reported a failure"}
		}
		perr := &Error{Code: env.Error.Code, Message: env.Error.Message, Retryable: env.Error.Retryable}
		if ms, ok := env.Error.Details["retry_after_ms"].(float64); ok && ms > 0 {
			perr.RetryAfter = time.Duration(ms) * time.Millisecond
		}
		return perr
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(env.Result, out); err != nil {
		return &Error{Code: "INVALID_OUTPUT", Message: fmt.Sprintf("unexpected result from the calling skill: %v", err)}
	}
	return nil
}

// Status reports the installed version and the sign-in. It is cached for
// callpilotStatusTTL since `auth status` checks the sign-in online.
func (c *Callpilot) Status(ctx context.Context) core.PhoneCallProviderStatus {
	c.mu.Lock()
	if !c.statusAt.IsZero() && time.Since(c.statusAt) < callpilotStatusTTL {
		cached := c.status
		c.mu.Unlock()
		return cached
	}
	c.mu.Unlock()

	status := core.PhoneCallProviderStatus{
		Provider: CallpilotName, DisplayName: "o-callpilot", Voices: CallpilotVoices, CheckedAt: time.Now().UTC(),
	}
	if c.opts.run == nil {
		status.Location = c.dir()
		if status.Location == "" {
			status.Error = "The o-callpilot skill is not installed. Install it with AgentBuddy, or set [phone_calls] callpilot_dir."
			return c.remember(status)
		}
	}
	version, _, err := c.exec(ctx, []string{"--version"}, nil)
	if err != nil {
		status.Error = firstLine(err.Error(), "the calling skill could not start")
		return c.remember(status)
	}
	status.Version = strings.TrimSpace(string(version))
	status.Available = true
	stdout, stderr, err := c.exec(ctx, []string{"auth", "status"}, nil)
	status.SignedIn, status.Account, status.Error = parseCallpilotAuthStatus(string(stdout) + "\n" + string(stderr))
	if err != nil && !status.SignedIn && status.Error == "" {
		status.Error = firstLine(string(stderr), err.Error())
	}
	return c.remember(status)
}

func (c *Callpilot) remember(status core.PhoneCallProviderStatus) core.PhoneCallProviderStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.status, c.statusAt = status, time.Now()
	return status
}

func (c *Callpilot) forgetStatus() {
	c.mu.Lock()
	c.statusAt = time.Time{}
	c.mu.Unlock()
}

// parseCallpilotAuthStatus reads the text `auth status` prints (it has no
// JSON form): "登录态有效。" then "豆包用户：<name>（UID …）". Only the display
// name is kept.
func parseCallpilotAuthStatus(out string) (signedIn bool, account, problem string) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.Contains(line, "登录态有效"):
			signedIn = true
		case strings.HasPrefix(line, "豆包用户："):
			account = strings.TrimPrefix(line, "豆包用户：")
			if i := strings.Index(account, "（"); i >= 0 {
				account = account[:i]
			}
			account = strings.TrimSpace(account)
		}
	}
	if !signedIn {
		text := strings.TrimSpace(out)
		if !strings.Contains(text, "未登录") && !strings.Contains(text, "过期") && text != "" {
			problem = firstLine(text, "")
		}
	}
	return signedIn, account, problem
}

// Submit places the call. Each successful Submit rings a real phone.
func (c *Callpilot) Submit(ctx context.Context, req core.PhoneCallRequest) (Submission, error) {
	task := map[string]string{
		"name": req.Name, "target_phone": req.TargetPhone, "target_name": req.TargetName,
		"caller_phone": req.CallerPhone, "language": req.Language,
		"objective": req.Objective, "background": req.Background, "strategy": req.Strategy,
		"user_profile": req.UserProfile, "constraints": req.Constraints,
	}
	if req.Voice != "" {
		task["voice"] = req.Voice
	}
	body, err := json.Marshal(task)
	if err != nil {
		return Submission{}, err
	}
	var result struct {
		TaskID   string `json:"task_id"`
		WatchURL string `json:"watch_url"`
	}
	if err := c.call(ctx, &result, body, "run", "--request", "-"); err != nil {
		return Submission{}, err
	}
	if result.TaskID == "" {
		return Submission{}, &Error{Code: CodeAcceptanceUnknown, Message: "the service returned no task id"}
	}
	return Submission{TaskID: result.TaskID, WatchURL: result.WatchURL}, nil
}

type callpilotHistoryItem struct {
	ID          json.RawMessage `json:"id"`
	Type        string          `json:"type"`
	Role        string          `json:"role"`
	Content     string          `json:"content"`
	TS          float64         `json:"ts"`
	BargeIn     bool            `json:"barge_in"`
	ToolContent struct {
		ToolName string `json:"tool_name"`
	} `json:"tool_content"`
}

// Poll queries the call once.
func (c *Callpilot) Poll(ctx context.Context, taskID string) (Progress, error) {
	var result struct {
		Status       string                  `json:"status"`
		Terminal     bool                    `json:"terminal"`
		History      *[]callpilotHistoryItem `json:"conversation_history"`
		RetryAfterMS int                     `json:"retry_after_ms"`
	}
	if err := c.call(ctx, &result, nil, "get", "--task-id", taskID); err != nil {
		return Progress{}, err
	}
	progress := Progress{
		Stage: result.Status, Status: CallpilotStatus(result.Status, result.Terminal), Terminal: result.Terminal,
		RetryAfter: time.Duration(result.RetryAfterMS) * time.Millisecond,
	}
	if result.History != nil {
		progress.Transcript = make([]core.PhoneCallTranscriptEntry, 0, len(*result.History))
		for _, item := range *result.History {
			progress.Transcript = append(progress.Transcript, core.PhoneCallTranscriptEntry{
				ID: strings.Trim(string(item.ID), `"`), Type: item.Type, Role: item.Role, Content: item.Content,
				TS: item.TS, BargeIn: item.BargeIn, Tool: item.ToolContent.ToolName,
			})
		}
	}
	return progress, nil
}

// CallpilotStatus maps the CLI's call state onto core statuses.
func CallpilotStatus(stage string, terminal bool) string {
	switch stage {
	case "accepted", "prechecking":
		return core.PhoneCallQueued
	case "initializing", "ringing":
		return core.PhoneCallDialing
	case "listening", "thinking", "speaking", "interacting":
		return core.PhoneCallInProgress
	case "finished":
		return core.PhoneCallEnded
	case "precheck_failed":
		return core.PhoneCallFailed
	}
	if terminal {
		return core.PhoneCallEnded
	}
	return ""
}

// Hangup asks the service to end the call.
func (c *Callpilot) Hangup(ctx context.Context, taskID string) error {
	return c.call(ctx, nil, nil, "close", "--task-id", taskID)
}

type callpilotLogin struct {
	Status    string `json:"status"`
	LoginID   string `json:"login_id"`
	ExpiresAt string `json:"expires_at"`
	ImagePath string `json:"image_path"`
}

// BeginLogin fetches a QR code to scan with the Feishu or Doubao app. An
// unfinished request is reused, and a valid sign-in returns "success".
func (c *Callpilot) BeginLogin(ctx context.Context) (core.PhoneCallLogin, error) {
	var result callpilotLogin
	if err := c.call(ctx, &result, nil, "auth", "login", "--begin"); err != nil {
		return core.PhoneCallLogin{}, err
	}
	return c.login(result), nil
}

// CompleteLogin checks a sign-in begun with BeginLogin once.
func (c *Callpilot) CompleteLogin(ctx context.Context, loginID string) (core.PhoneCallLogin, error) {
	var result callpilotLogin
	if err := c.call(ctx, &result, nil, "auth", "login", "--complete", loginID); err != nil {
		return core.PhoneCallLogin{}, err
	}
	if result.LoginID == "" {
		result.LoginID = loginID
	}
	return c.login(result), nil
}

func (c *Callpilot) login(result callpilotLogin) core.PhoneCallLogin {
	login := core.PhoneCallLogin{LoginID: result.LoginID, Status: result.Status}
	if t, err := time.Parse(time.RFC3339, result.ExpiresAt); err == nil {
		login.ExpiresAt = t
	}
	if result.ImagePath != "" {
		if data, err := os.ReadFile(result.ImagePath); err == nil && len(data) < 1<<20 {
			login.QRImage = "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
		}
	}
	if login.Status == "success" {
		c.forgetStatus()
	}
	return login
}

func lastJSONLine(out []byte) []byte {
	out = bytes.TrimSpace(out)
	if i := bytes.LastIndexByte(out, '\n'); i >= 0 && !json.Valid(out) {
		return bytes.TrimSpace(out[i+1:])
	}
	return out
}

func firstLine(text, fallback string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return fallback
	}
	line, _, _ := strings.Cut(text, "\n")
	return strings.TrimSpace(line)
}

func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
	}
	return path
}
