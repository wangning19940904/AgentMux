package acp

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/wangning19940904/AgentMux/core"
)

// ApprovalModes are the AgentMux approval modes this client can honour. They
// are enforced at the client boundary, by how it answers the agent's
// session/request_permission calls; the agent itself is not told the mode.
// plan is left out: answering permission requests cannot make an agent plan
// instead of act. The list lives in core's shared catalogue so instance
// validation and this adapter agree.
var ApprovalModes = core.ApprovalModeValuesForRuntime(Name)

type disposition int

const (
	dispositionAsk disposition = iota
	dispositionAllow
)

// decide says how to answer one permission request under mode.
//
//   - manual: every request goes to a human.
//   - auto_edit: edit, delete and move requests whose every changed path is
//     known and inside the workspace are approved; everything else goes to a
//     human.
//   - auto, yolo: approved.
//
// Nothing is ever denied without a human: the policy either approves or asks.
func decide(mode string, root workspaceRoot, call toolCallFields) disposition {
	switch mode {
	case core.ApprovalModeAuto, core.ApprovalModeYolo:
		return dispositionAllow
	case core.ApprovalModeAutoEdit:
		kind := ""
		if call.Kind != nil {
			kind = *call.Kind
		}
		if kind != "edit" && kind != "delete" && kind != "move" {
			return dispositionAsk
		}
		paths, complete := changedPaths(call)
		if !complete || len(paths) == 0 {
			return dispositionAsk
		}
		for _, path := range paths {
			if _, err := root.resolve(path); err != nil {
				return dispositionAsk
			}
		}
		return dispositionAllow
	default:
		return dispositionAsk
	}
}

// rawInputPathKeys are the keys of a tool call's raw input that name a file
// it changes. ACP leaves rawInput free-form; these are the common spellings.
var rawInputPathKeys = []string{"path", "filePath", "file_path"}

// changedPaths collects every path a tool call says it touches: its
// locations, its diffs and the path keys of its raw input. complete is false
// when some part cannot be checked (content of a type this client does not
// know, or a path key holding a non-string), so callers can refuse to
// auto-approve what they cannot see.
func changedPaths(call toolCallFields) (paths []string, complete bool) {
	complete = true
	seen := map[string]bool{}
	add := func(path string) {
		if path == "" {
			complete = false
			return
		}
		if !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	for _, location := range call.Locations {
		add(location.Path)
	}
	for _, item := range call.ToolContent {
		switch item.Type {
		case "content", "terminal":
		case "diff":
			add(item.Path)
		default:
			complete = false
		}
	}
	if len(call.RawInput) > 0 {
		var input map[string]any
		if json.Unmarshal(call.RawInput, &input) == nil {
			for _, key := range rawInputPathKeys {
				value, ok := input[key]
				if !ok || value == nil {
					continue
				}
				text, ok := value.(string)
				if !ok {
					complete = false
					continue
				}
				add(text)
			}
		}
	}
	return paths, complete
}

// workspaceRoot is the session's root set: its working directory.
type workspaceRoot struct {
	// dir is the absolute working directory as configured (sent as cwd).
	dir string
	// canonical is dir with symlinks resolved, for containment checks.
	canonical string
}

func newWorkspaceRoot(dir string) (workspaceRoot, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return workspaceRoot{}, err
	}
	canonical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return workspaceRoot{}, err
	}
	return workspaceRoot{dir: abs, canonical: canonical}, nil
}

var errOutsideRoot = errors.New("path is outside the session's workspace root")

// resolve returns the canonical form of path when it lies inside the root.
// Relative paths are taken against the root, as the spec makes cwd the base
// for relative paths. Symlinks are resolved for the longest existing prefix
// at the time of the call and the rest is compared by path component, so a
// symlink inside the workspace cannot point a write outside it.
func (r workspaceRoot) resolve(path string) (string, error) {
	if r.canonical == "" {
		return "", errOutsideRoot
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(r.dir, path)
	}
	path = filepath.Clean(path)
	canonical, err := canonicalize(path)
	if err != nil {
		return "", err
	}
	if !within(canonical, r.canonical) {
		return "", errOutsideRoot
	}
	return canonical, nil
}

// canonicalize resolves symlinks in the longest existing prefix of path and
// appends the components that do not exist yet.
func canonicalize(path string) (string, error) {
	var rest []string
	current := path
	for {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			parts := append([]string{resolved}, rest...)
			return filepath.Join(parts...), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", err
		}
		rest = append([]string{filepath.Base(current)}, rest...)
		current = parent
	}
}

func within(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

// protectedWritePath reports whether a write to canonical (inside root) would
// change something that controls execution or approval: version-control
// internals, or agent, editor and MCP configuration. The spec asks clients to
// get a human's consent for such writes; fs/write_text_file has no way to ask
// mid-call, so outside yolo mode they are refused and the agent has to change
// them through its own tools, under its own permission request.
func protectedWritePath(root workspaceRoot, canonical string) bool {
	rel, err := filepath.Rel(root.canonical, canonical)
	if err != nil {
		return true
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for _, part := range parts {
		if part == ".git" {
			return true
		}
	}
	switch parts[0] {
	case ".claude", ".codex", ".gemini", ".cursor", ".qoder", ".vscode", ".idea", ".agentmux":
		return true
	case ".mcp.json":
		return len(parts) == 1
	}
	return false
}

// readTextFile implements fs/read_text_file inside root.
func readTextFile(root workspaceRoot, p readTextFileParams) (string, error) {
	if !filepath.IsAbs(p.Path) {
		return "", &RPCError{Code: codeInvalidParams, Message: "path must be absolute"}
	}
	canonical, err := root.resolve(p.Path)
	if err != nil {
		return "", &RPCError{Code: codeInvalidParams, Message: err.Error()}
	}
	data, err := os.ReadFile(canonical)
	if errors.Is(err, fs.ErrNotExist) {
		return "", &RPCError{Code: codeResourceNotFound, Message: "file not found: " + p.Path}
	}
	if err != nil {
		return "", err
	}
	text := string(data)
	if p.Line == nil && p.Limit == nil {
		return text, nil
	}
	lines := strings.SplitAfter(text, "\n")
	start := 0
	if p.Line != nil && *p.Line > 1 {
		start = *p.Line - 1
	}
	if start >= len(lines) {
		return "", nil
	}
	end := len(lines)
	if p.Limit != nil && *p.Limit >= 0 && start+*p.Limit < end {
		end = start + *p.Limit
	}
	return strings.Join(lines[start:end], ""), nil
}

// writeTextFile implements fs/write_text_file inside root. Missing parent
// directories inside the root are created; the spec requires the file be
// created when it does not exist.
func writeTextFile(root workspaceRoot, p writeTextFileParams, allowProtected bool) error {
	if !filepath.IsAbs(p.Path) {
		return &RPCError{Code: codeInvalidParams, Message: "path must be absolute"}
	}
	canonical, err := root.resolve(p.Path)
	if err != nil {
		return &RPCError{Code: codeInvalidParams, Message: err.Error()}
	}
	if canonical == root.canonical {
		return &RPCError{Code: codeInvalidParams, Message: "path names the workspace root itself"}
	}
	if !allowProtected && protectedWritePath(root, canonical) {
		return &RPCError{Code: codeInvalidParams, Message: "AgentMux does not let fs/write_text_file change version-control, agent or editor configuration; use the agent's own tools so the change goes through a permission request"}
	}
	if err := os.MkdirAll(filepath.Dir(canonical), 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(canonical); err == nil {
		if info.IsDir() {
			return &RPCError{Code: codeInvalidParams, Message: "path is a directory"}
		}
		mode = info.Mode().Perm()
	}
	return os.WriteFile(canonical, []byte(p.Content), mode)
}
