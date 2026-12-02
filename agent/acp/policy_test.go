package acp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
)

func testRoot(t *testing.T) (workspaceRoot, string) {
	t.Helper()
	dir := t.TempDir()
	root, err := newWorkspaceRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	return root, dir
}

func TestWorkspaceRootContainment(t *testing.T) {
	root, dir := testRoot(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "escape")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path string
		ok   bool
	}{
		{filepath.Join(dir, "a.txt"), true},
		{filepath.Join(dir, "new", "deep", "b.txt"), true},
		{"relative.txt", true},
		{filepath.Join(dir, "..", filepath.Base(outside), "x"), false},
		{filepath.Join(outside, "x"), false},
		{filepath.Join(dir, "escape", "x"), false},
		{"/etc/passwd", false},
	} {
		_, err := root.resolve(tc.path)
		if (err == nil) != tc.ok {
			t.Errorf("resolve(%q) err = %v, want ok=%v", tc.path, err, tc.ok)
		}
	}
}

// macOS temp directories live behind the /var -> /private/var symlink; a
// workspace given by its symlinked path must still contain its own files.
func TestWorkspaceRootThroughSymlink(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	root, err := newWorkspaceRoot(link)
	if err != nil {
		t.Fatal(err)
	}
	if root.dir != link {
		t.Fatalf("cwd sent to the agent = %q, want the configured %q", root.dir, link)
	}
	for _, path := range []string{filepath.Join(link, "a.txt"), filepath.Join(real, "a.txt")} {
		if _, err := root.resolve(path); err != nil {
			t.Errorf("resolve(%q): %v", path, err)
		}
	}
}

func TestWriteTextFile(t *testing.T) {
	root, dir := testRoot(t)
	write := func(path string, protected bool) error {
		return writeTextFile(root, writeTextFileParams{Path: path, Content: "x"}, protected)
	}
	if err := write(filepath.Join(dir, "sub", "f.txt"), false); err != nil {
		t.Fatalf("write inside: %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "sub", "f.txt")); string(data) != "x" {
		t.Fatalf("content = %q", data)
	}
	if err := write("f.txt", false); err == nil {
		t.Fatal("relative path accepted")
	}
	outside := filepath.Join(t.TempDir(), "f.txt")
	if err := write(outside, true); err == nil {
		t.Fatal("write outside the root accepted")
	}
	for _, protected := range []string{".git/hooks/pre-commit", "sub/.git/config", ".claude/settings.json", ".mcp.json", ".vscode/tasks.json"} {
		path := filepath.Join(dir, filepath.FromSlash(protected))
		err := write(path, false)
		var rpcErr *RPCError
		if !errors.As(err, &rpcErr) || !strings.Contains(rpcErr.Message, "configuration") {
			t.Errorf("write %s: err = %v", protected, err)
		}
		if err := write(path, true); err != nil {
			t.Errorf("write %s in yolo: %v", protected, err)
		}
	}
	if err := write(filepath.Join(dir, "docs", ".mcp.json"), false); err != nil {
		t.Errorf("a nested .mcp.json is not the project's MCP config: %v", err)
	}
}

func TestReadTextFileWindow(t *testing.T) {
	root, dir := testRoot(t)
	path := filepath.Join(dir, "lines.txt")
	if err := os.WriteFile(path, []byte("1\n2\n3\n4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	line, limit := 2, 2
	got, err := readTextFile(root, readTextFileParams{Path: path, Line: &line, Limit: &limit})
	if err != nil || got != "2\n3\n" {
		t.Fatalf("got %q, %v", got, err)
	}
	_, err = readTextFile(root, readTextFileParams{Path: filepath.Join(dir, "missing")})
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != codeResourceNotFound {
		t.Fatalf("missing file err = %v", err)
	}
}

func TestDecideAutoEditNeedsCheckablePaths(t *testing.T) {
	root, dir := testRoot(t)
	kind := func(k string) *string { return &k }
	inside := filepath.Join(dir, "a.go")
	for _, tc := range []struct {
		name string
		call toolCallFields
		want disposition
	}{
		{"edit with location inside", toolCallFields{Kind: kind("edit"), Locations: []toolCallLocation{{Path: inside}}}, dispositionAllow},
		{"edit with raw input path inside", toolCallFields{Kind: kind("edit"), RawInput: json.RawMessage(`{"file_path":"` + inside + `"}`)}, dispositionAllow},
		{"move out of the workspace", toolCallFields{Kind: kind("move"), Locations: []toolCallLocation{{Path: inside}, {Path: "/tmp/elsewhere"}}}, dispositionAsk},
		{"edit naming no path", toolCallFields{Kind: kind("edit")}, dispositionAsk},
		{"edit with unknown content", toolCallFields{Kind: kind("edit"), Locations: []toolCallLocation{{Path: inside}}, ToolContent: []toolCallContent{{Type: "future"}}}, dispositionAsk},
		{"edit with a non-string path", toolCallFields{Kind: kind("edit"), Locations: []toolCallLocation{{Path: inside}}, RawInput: json.RawMessage(`{"path":["a","b"]}`)}, dispositionAsk},
		{"execute", toolCallFields{Kind: kind("execute")}, dispositionAsk},
		{"no kind", toolCallFields{}, dispositionAsk},
	} {
		if got := decide(core.ApprovalModeAutoEdit, root, tc.call); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
	if decide(core.ApprovalModeManual, root, toolCallFields{Kind: kind("edit"), Locations: []toolCallLocation{{Path: inside}}}) != dispositionAsk {
		t.Error("manual approved an edit")
	}
}

func TestOutcomeFor(t *testing.T) {
	all := []permissionOption{
		{OptionID: "a1", Kind: optionAllowOnce}, {OptionID: "a2", Kind: optionAllowAlways},
		{OptionID: "r1", Kind: optionRejectOnce}, {OptionID: "r2", Kind: optionRejectAlways},
	}
	onlyAlways := []permissionOption{{OptionID: "a2", Kind: optionAllowAlways}, {OptionID: "r2", Kind: optionRejectAlways}}
	for _, tc := range []struct {
		options  []permissionOption
		decision string
		want     string
		err      bool
	}{
		{all, "accept", "selected:a1", false},
		// acceptForSession never becomes allow_always: the agent would
		// remember it beyond the AgentMux session the card promises.
		{all, "acceptForSession", "selected:a1", false},
		{all, "decline", "selected:r1", false},
		{all, "cancel", "cancelled:", false},
		{all, "r2", "selected:r2", false},
		{onlyAlways, "accept", "", true},
		{onlyAlways, "acceptForSession", "", true},
		{onlyAlways, "a2", "selected:a2", false},
		// reject_always is remembered by the agent, so a plain decline never
		// picks it; the cancelled outcome declines without remembering.
		{onlyAlways, "decline", "cancelled:", false},
		{all, "nope", "", true},
	} {
		got, err := outcomeFor(tc.options, tc.decision)
		if (err != nil) != tc.err {
			t.Errorf("%s: err = %v", tc.decision, err)
			continue
		}
		if !tc.err && got.Outcome+":"+got.OptionID != tc.want {
			t.Errorf("%s: got %+v, want %s", tc.decision, got, tc.want)
		}
	}
}

func TestAutoApproveOption(t *testing.T) {
	if _, ok := autoApproveOption([]permissionOption{{OptionID: "r", Kind: optionRejectOnce}}); ok {
		t.Fatal("approved with a reject option")
	}
	option, ok := autoApproveOption([]permissionOption{{OptionID: "a2", Kind: optionAllowAlways}, {OptionID: "a1", Kind: optionAllowOnce}})
	if !ok || option.OptionID != "a1" {
		t.Fatalf("auto approval picked %+v", option)
	}
}
