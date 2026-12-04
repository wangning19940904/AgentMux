package library

import (
	"path/filepath"
	"strings"
)

// source says where one framework keeps its user-level files. Patterns are
// relative to the framework's root and use forward slashes.
type source struct {
	kind string
	name string
	// root is the framework's configuration directory.
	root func(home string, getenv func(string) string) string
	// instructions are the files the framework reads for every project.
	instructions []string
	// memory are the files the framework wrote for itself.
	memory []string
	// skipMemory leaves out a memory file that holds no facts of its own.
	skipMemory func(relative string) bool
	// memoryGroup names the project a memory file belongs to.
	memoryGroup func(relative string) string
	// mcp are the files that list the framework's MCP servers.
	mcp func(home, root string) []mcpFile
	// skillRoots are the directories that hold the framework's own skills.
	skillRoots func(home, root string) []string
}

// mcpFile is one file listing MCP servers, and how it lists them.
type mcpFile struct {
	path   string
	format string
}

const (
	// mcpJSON is {"mcpServers": {name: {command, args, env, url, type}}}.
	mcpJSON = "json"
	// mcpCodexTOML is Codex's [mcp_servers.name] tables.
	mcpCodexTOML = "codex"
	// mcpOpenCode is OpenCode's {"mcp": {name: {type, command: [...], url}}}.
	mcpOpenCode = "opencode"
)

func fixedRoot(parts ...string) func(string, func(string) string) string {
	return func(home string, _ func(string) string) string {
		return filepath.Join(append([]string{home}, parts...)...)
	}
}

func envRoot(variable string, parts ...string) func(string, func(string) string) string {
	return func(home string, getenv func(string) string) string {
		if dir := strings.TrimSpace(getenv(variable)); dir != "" {
			return dir
		}
		return filepath.Join(append([]string{home}, parts...)...)
	}
}

func skillsUnder(names ...string) func(string, string) []string {
	return func(_, root string) []string {
		roots := make([]string, 0, len(names))
		for _, name := range names {
			roots = append(roots, filepath.Join(root, name))
		}
		return roots
	}
}

func noSkills(string, string) []string { return nil }

// sources lists the frameworks a scan reads, in the order of the framework
// catalog. A framework missing here keeps its settings somewhere a scan does
// not know, and reports nothing.
var sources = []source{
	{
		kind: "claudecode", name: "Claude Code",
		root:         envRoot("CLAUDE_CONFIG_DIR", ".claude"),
		instructions: []string{"CLAUDE.md"},
		// Each project's auto memory. MEMORY.md there only indexes the other
		// files, which carry their own descriptions.
		memory:      []string{"projects/*/memory/*.md"},
		skipMemory:  func(relative string) bool { return strings.EqualFold(filepath.Base(relative), "MEMORY.md") },
		memoryGroup: claudeProject,
		mcp: func(home, root string) []mcpFile {
			// With the default root, Claude Code keeps ~/.claude.json beside
			// the directory; a moved root holds it inside.
			user := filepath.Join(home, ".claude.json")
			if root != filepath.Join(home, ".claude") {
				user = filepath.Join(root, ".claude.json")
			}
			return []mcpFile{{user, mcpJSON}, {filepath.Join(root, "settings.json"), mcpJSON}}
		},
		skillRoots: skillsUnder("skills"),
	},
	{
		kind: "codex", name: "Codex",
		root:         envRoot("CODEX_HOME", ".codex"),
		instructions: []string{"AGENTS.override.md", "AGENTS.md"},
		memory:       []string{"memories/*.md"},
		// raw_memories.md is the unmerged input of MEMORY.md.
		skipMemory: func(relative string) bool { return strings.EqualFold(filepath.Base(relative), "raw_memories.md") },
		mcp: func(_, root string) []mcpFile {
			return []mcpFile{{filepath.Join(root, "config.toml"), mcpCodexTOML}}
		},
		skillRoots: func(home, root string) []string {
			return []string{filepath.Join(root, "skills"), filepath.Join(home, ".agents", "skills")}
		},
	},
	{
		kind: "cursor", name: "Cursor Agent",
		root: fixedRoot(".cursor"),
		mcp: func(_, root string) []mcpFile {
			return []mcpFile{{filepath.Join(root, "mcp.json"), mcpJSON}}
		},
		skillRoots: skillsUnder("skills"),
	},
	{
		kind: "gemini", name: "Gemini CLI",
		root:         fixedRoot(".gemini"),
		instructions: []string{"GEMINI.md"},
		mcp: func(_, root string) []mcpFile {
			return []mcpFile{{filepath.Join(root, "settings.json"), mcpJSON}}
		},
		skillRoots: noSkills,
	},
	{
		kind: "opencode", name: "OpenCode",
		root:         fixedRoot(".config", "opencode"),
		instructions: []string{"AGENTS.md"},
		mcp: func(_, root string) []mcpFile {
			return []mcpFile{{filepath.Join(root, "opencode.json"), mcpOpenCode}}
		},
		skillRoots: skillsUnder("skills"),
	},
	{
		kind: "iflow", name: "iFlow",
		root:         fixedRoot(".iflow"),
		instructions: []string{"IFLOW.md"},
		mcp: func(_, root string) []mcpFile {
			return []mcpFile{{filepath.Join(root, "settings.json"), mcpJSON}}
		},
		skillRoots: noSkills,
	},
	{
		kind: "kimi", name: "Kimi",
		root: fixedRoot(".kimi"),
		mcp: func(_, root string) []mcpFile {
			return []mcpFile{{filepath.Join(root, "mcp.json"), mcpJSON}}
		},
		skillRoots: skillsUnder("skills"),
	},
}

// claudeProject names the project of projects/<folder>/memory/<file>. Claude
// Code names the folder after the project's path with every separator turned
// into a dash, which cannot be turned back, so the folder name is shown.
func claudeProject(relative string) string {
	parts := strings.Split(relative, "/")
	if len(parts) < 2 {
		return ""
	}
	return strings.TrimPrefix(parts[1], "-")
}
