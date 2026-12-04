// Package library is what AgentMux keeps for every agent on a machine, beyond
// the skill library (skills/) and the MCP registry (mcp/): one AGENTS.md of
// shared instructions and a shared memory, one topic per file. It also reads
// what each agent framework already holds in its own user-level files, so an
// operator can bring that into the library instead of writing it twice.
//
// Reading a framework never changes it: a scan only opens files, and nothing
// in this package writes outside the library's own directory.
package library

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/skills"
	"gopkg.in/yaml.v3"
)

// What a scan finds in a framework.
const (
	KindInstructions = "instructions"
	KindMemory       = "memory"
	KindMCPServer    = "mcp_server"
	KindSkill        = "skill"
)

// How a found item stands against the library.
const (
	// StateNew is not in the library.
	StateNew = "new"
	// StateImported is in the library as it is in the framework.
	StateImported = "imported"
	// StateDiffers is in the library under the same name with other content:
	// imported from an earlier version, changed there, or unrelated.
	StateDiffers = "differs"
)

const (
	// maxDocumentBytes is the largest instruction or memory file a scan
	// reads. A larger one is listed with a note and cannot be imported.
	maxDocumentBytes = 256 << 10
	// maxItemsPerKind bounds what one framework contributes of one kind.
	maxItemsPerKind = 400
	previewRunes    = 400
)

// Item is one thing a framework holds that the library could take.
type Item struct {
	// ID names the item for an import. It is derived from where the item was
	// found, so a client never sends a path.
	ID        string `json:"id"`
	Framework string `json:"framework"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	// Description is a skill's or memory file's own, when it states one.
	Description string `json:"description,omitempty"`
	// Group is the project a memory file belongs to in its framework.
	Group string `json:"group,omitempty"`
	Path  string `json:"path"`
	Bytes int64  `json:"bytes,omitempty"`
	// Preview is the start of a document, for the operator to judge it by.
	Preview string `json:"preview,omitempty"`
	// MCP describes an MCP server without the values of its environment.
	MCP   *MCPView `json:"mcp,omitempty"`
	State string   `json:"state"`
	// Note says what an import would leave out, or why there can be none.
	Note string `json:"note,omitempty"`
	// Blocked says the item cannot be imported; Note says why.
	Blocked bool `json:"blocked,omitempty"`

	// content is a document's text, dir a skill's directory and server an
	// MCP server's full definition. None of them leaves the process.
	content string
	dir     string
	server  *core.MCPServer
}

// MCPView is an MCP server as a scan shows it: no environment values, no
// headers, and arguments that look like credentials masked.
type MCPView struct {
	Transport string   `json:"transport"`
	Command   string   `json:"command,omitempty"`
	Args      []string `json:"args,omitempty"`
	URL       string   `json:"url,omitempty"`
	EnvKeys   []string `json:"env_keys,omitempty"`
}

// FrameworkScan is what one framework holds on this machine.
type FrameworkScan struct {
	Framework string `json:"framework"`
	Name      string `json:"name"`
	// Root is the framework's own configuration directory.
	Root  string `json:"root"`
	Items []Item `json:"items"`
}

// Scan is what the frameworks on this machine hold.
type Scan struct {
	Frameworks []FrameworkScan `json:"frameworks"`
	ScannedAt  time.Time       `json:"scanned_at"`
}

// Scanner reads frameworks' user-level files under one home directory.
type Scanner struct {
	// Home is the user's home directory; empty means the current user's.
	Home string
	// Getenv reads the variables that move a framework's directory, such as
	// CODEX_HOME; nil means os.Getenv.
	Getenv func(string) string
	// Skip are directories whose skills are not a framework's own: the
	// library's skill roots, which a framework's folder may link to.
	Skip []string
}

func (s Scanner) home() string {
	if s.Home != "" {
		return s.Home
	}
	home, _ := os.UserHomeDir()
	return home
}

func (s Scanner) getenv(name string) string {
	if s.Getenv != nil {
		return s.Getenv(name)
	}
	return os.Getenv(name)
}

// Frameworks lists the frameworks a scan knows how to read.
func Frameworks() []string {
	kinds := make([]string, 0, len(sources))
	for _, source := range sources {
		kinds = append(kinds, source.kind)
	}
	return kinds
}

// Scan reads the named frameworks, or every known one when none is named. A
// framework that keeps nothing on this machine is left out. Every item's
// State is StateNew: Library.Discover compares them with the library.
func (s Scanner) Scan(frameworks ...string) Scan {
	result := Scan{Frameworks: []FrameworkScan{}, ScannedAt: time.Now().UTC()}
	home := s.home()
	if home == "" {
		return result
	}
	for _, source := range sources {
		if len(frameworks) > 0 && !slices.Contains(frameworks, source.kind) {
			continue
		}
		root := source.root(home, s.getenv)
		found := FrameworkScan{Framework: source.kind, Name: source.name, Root: root, Items: []Item{}}
		add := func(items []Item) {
			if len(items) > maxItemsPerKind {
				items = items[:maxItemsPerKind]
			}
			found.Items = append(found.Items, items...)
		}
		add(s.documents(source, KindInstructions, root, source.instructions))
		add(s.documents(source, KindMemory, root, source.memory))
		add(s.servers(source, home, root))
		add(s.skills(source, home, root))
		if len(found.Items) > 0 {
			result.Frameworks = append(result.Frameworks, found)
		}
	}
	return result
}

// documents reads the files matching patterns, which are relative to root.
func (s Scanner) documents(source source, kind, root string, patterns []string) []Item {
	var items []Item
	seen := map[string]bool{}
	for _, pattern := range patterns {
		paths, _ := filepath.Glob(filepath.Join(root, filepath.FromSlash(pattern)))
		sort.Strings(paths)
		for _, path := range paths {
			info, err := os.Stat(path)
			if err != nil || info.IsDir() || seen[path] {
				continue
			}
			seen[path] = true
			relative, err := filepath.Rel(root, path)
			if err != nil {
				continue
			}
			relative = filepath.ToSlash(relative)
			if kind == KindMemory && source.skipMemory != nil && source.skipMemory(relative) {
				continue
			}
			item := Item{
				ID: itemID(source.kind, kind, relative), Framework: source.kind, Kind: kind,
				Name: filepath.Base(path), Path: path, Bytes: info.Size(), State: StateNew,
			}
			if kind == KindMemory && source.memoryGroup != nil {
				item.Group = source.memoryGroup(relative)
			}
			if info.Size() > maxDocumentBytes {
				item.Blocked, item.Note = true, "larger than 256 KB; shorten it in the framework first"
				items = append(items, item)
				continue
			}
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			text := strings.TrimSpace(strings.ReplaceAll(string(data), "\r\n", "\n"))
			if text == "" {
				continue
			}
			title, description, body := documentHeader(text)
			if title != "" && kind == KindMemory {
				item.Name = title
			}
			item.Description = description
			item.content = text
			item.Preview = truncate(body, previewRunes)
			items = append(items, item)
		}
	}
	return items
}

// documentHeader reads the name and description a memory file states in its
// front matter, and returns the text after it. Without front matter, the
// first heading or line describes the file.
func documentHeader(text string) (title, description, body string) {
	body = text
	if strings.HasPrefix(text, "---\n") {
		if end := strings.Index(text[4:], "\n---"); end >= 0 {
			var header struct {
				Name        string `yaml:"name"`
				Description string `yaml:"description"`
			}
			if yaml.Unmarshal([]byte(text[4:4+end]), &header) == nil {
				title, description = strings.TrimSpace(header.Name), strings.TrimSpace(header.Description)
			}
			body = strings.TrimSpace(strings.TrimPrefix(text[4+end:], "\n---"))
		}
	}
	if description == "" {
		for _, line := range strings.Split(body, "\n") {
			if line = strings.TrimSpace(strings.TrimLeft(line, "# ")); line != "" {
				description = truncate(line, 160)
				break
			}
		}
	}
	return title, oneLine(description), body
}

// skills finds a framework's own skills: a SKILL.md in a folder directly
// under one of its skill roots, or one level below.
func (s Scanner) skills(source source, home, root string) []Item {
	var items []Item
	seen := map[string]bool{}
	ids := map[string]bool{}
	visit := func(skillRoot, dir string) bool {
		file := filepath.Join(dir, "SKILL.md")
		info, err := os.Stat(file)
		if err != nil || info.IsDir() {
			return false
		}
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil || s.skipped(resolved) {
			return true
		}
		skill := skills.ParseSkillFile(file)
		if skill.Name == "" || seen[skill.Name] {
			return true
		}
		seen[skill.Name] = true
		relative, _ := filepath.Rel(skillRoot, dir)
		id := itemID(source.kind, KindSkill, filepath.ToSlash(filepath.Join(filepath.Base(skillRoot), relative)))
		if ids[id] {
			// Two of the framework's skill roots hold a folder of this name.
			id += "@" + filepath.Base(filepath.Dir(skillRoot))
		}
		ids[id] = true
		item := Item{
			ID: id, Framework: source.kind, Kind: KindSkill,
			Name: skill.Name, Description: oneLine(skill.Description), Path: file, Bytes: info.Size(), State: StateNew, dir: dir,
		}
		if !validSkillName(skill.Name) {
			item.Blocked, item.Note = true, "its name is not a plain folder name"
		}
		items = append(items, item)
		return true
	}
	for _, skillRoot := range source.skillRoots(home, root) {
		for _, entry := range subdirectories(skillRoot) {
			if visit(skillRoot, entry) {
				continue
			}
			for _, nested := range subdirectories(entry) {
				visit(skillRoot, nested)
			}
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items
}

func (s Scanner) skipped(dir string) bool {
	for _, skip := range s.Skip {
		resolved, err := filepath.EvalSymlinks(skip)
		if err != nil {
			continue
		}
		if relative, err := filepath.Rel(resolved, dir); err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// subdirectories lists the directories in dir, following links, without the
// hidden ones a framework keeps for itself.
func subdirectories(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") || entry.Name() == "node_modules" {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			out = append(out, path)
		}
	}
	return out
}

// validSkillName reports whether a skill's name can be the folder the skill
// library keeps it in.
func validSkillName(name string) bool {
	return name != "" && name == filepath.Base(name) && name != "." && name != ".." && !strings.ContainsAny(name, `/\`)
}

func itemID(framework, kind, key string) string { return framework + ":" + kind + ":" + key }

func digest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func truncate(text string, limit int) string {
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return text
}

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }
