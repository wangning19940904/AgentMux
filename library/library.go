package library

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// The library's own files, under its directory:
//
//	AGENTS.md          instructions for every agent on this machine
//	memory/MEMORY.md   the index of the shared memory, one line per topic
//	memory/<topic>.md  one topic
//
// Skills and MCP servers stay where AgentMux already keeps them: the skill
// library (core.SkillManager) and the MCP registry (core.MCPRegistry).
const (
	instructionsFile = "AGENTS.md"
	memoryDir        = "memory"
	memoryIndexFile  = "MEMORY.md"

	// MaxInstructionsBytes and MaxTopicBytes bound what the library stores.
	MaxInstructionsBytes = 64 << 10
	MaxTopicBytes        = maxDocumentBytes
)

const memoryIndexStarter = "# Shared memory\n\nOne line per topic file in this folder: - [Title](file.md) — what it holds.\n"

// SkillLibrary is the part of the skill manager the library uses.
type SkillLibrary interface {
	List(ctx context.Context) ([]core.Skill, error)
	Install(ctx context.Context, ref string) (*core.Skill, error)
}

// Library is the shared instructions and memory of one machine, with the
// skill library and MCP registry it imports into.
type Library struct {
	dir     string
	skills  SkillLibrary
	mcp     core.MCPRegistry
	scanner Scanner
	// mu serializes changes to the library's files.
	mu sync.Mutex
	// cache holds the catalog a brain was last shown; see Catalog.
	cache struct {
		sync.Mutex
		at      time.Time
		catalog Catalog
	}
}

// New builds the library kept in dir. skills and mcp may be nil; importing a
// skill or an MCP server then fails, and the rest works.
func New(dir string, skills SkillLibrary, mcp core.MCPRegistry, scanner Scanner) *Library {
	return &Library{dir: dir, skills: skills, mcp: mcp, scanner: scanner}
}

// DefaultDir is the library's directory for the current user:
// ~/.agentmux/library.
func DefaultDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".agentmux", "library")
}

// Dir is the directory that holds AGENTS.md and memory/.
func (l *Library) Dir() string { return l.dir }

// InstructionsPath is where the shared AGENTS.md is, whether or not it exists.
func (l *Library) InstructionsPath() string { return filepath.Join(l.dir, instructionsFile) }

// Instructions returns the shared AGENTS.md, empty when there is none yet.
func (l *Library) Instructions() (string, error) {
	data, err := os.ReadFile(l.InstructionsPath())
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return string(data), err
}

// SetInstructions replaces the shared AGENTS.md.
func (l *Library) SetInstructions(text string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	defer l.changed()
	if l.Following() {
		return ErrFollowing
	}
	return l.writeInstructions(text)
}

func (l *Library) writeInstructions(text string) error {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if len(text) > MaxInstructionsBytes {
		return fmt.Errorf("the shared AGENTS.md may hold at most %d KB; it would hold %d KB", MaxInstructionsBytes>>10, len(text)>>10)
	}
	if text != "" {
		text += "\n"
	}
	return writeAtomic(l.InstructionsPath(), []byte(text))
}

// Topic is one file of the shared memory.
type Topic struct {
	File        string `json:"file"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Bytes       int64  `json:"bytes"`
	// Source is the scan item the topic was imported from, if it was.
	Source string `json:"source,omitempty"`
	// Content is set when one topic is read, not in a list.
	Content string `json:"content,omitempty"`
}

var (
	topicFileName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,95}\.md$`)
	indexLine     = regexp.MustCompile(`^\s*[-*]\s*\[([^\]]*)\]\(([^)]+)\)\s*(?:[—–-]+\s*(.*))?$`)
	// originLine is the first line of an imported topic, and the opening
	// line of an imported block of AGENTS.md.
	originLine = regexp.MustCompile(`<!-- agentmux:from (\S+) sha256=([0-9a-f]{64}) -->`)
)

const originClose = "<!-- /agentmux:from -->"

func originMark(id, sum string) string {
	return "<!-- agentmux:from " + id + " sha256=" + sum + " -->"
}

func validTopicFile(file string) error {
	if !topicFileName.MatchString(file) || strings.EqualFold(file, memoryIndexFile) {
		return fmt.Errorf("invalid topic file %q: use lowercase letters, digits, dots and dashes, ending in .md", file)
	}
	return nil
}

func (l *Library) memoryPath(file string) string { return filepath.Join(l.dir, memoryDir, file) }

// Topics lists the shared memory, by file name.
func (l *Library) Topics() ([]Topic, error) {
	entries, err := os.ReadDir(filepath.Join(l.dir, memoryDir))
	if errors.Is(err, os.ErrNotExist) {
		return []Topic{}, nil
	}
	if err != nil {
		return nil, err
	}
	indexed := l.indexed()
	topics := []Topic{}
	for _, entry := range entries {
		if entry.IsDir() || validTopicFile(entry.Name()) != nil {
			continue
		}
		topic, err := l.readTopic(entry.Name(), indexed)
		if err != nil {
			continue
		}
		topic.Content = ""
		topics = append(topics, topic)
	}
	sort.Slice(topics, func(i, j int) bool { return topics[i].File < topics[j].File })
	return topics, nil
}

// Topic reads one topic with its content.
func (l *Library) Topic(file string) (Topic, error) {
	if err := validTopicFile(file); err != nil {
		return Topic{}, err
	}
	return l.readTopic(file, l.indexed())
}

func (l *Library) readTopic(file string, indexed map[string][2]string) (Topic, error) {
	data, err := os.ReadFile(l.memoryPath(file))
	if err != nil {
		return Topic{}, err
	}
	topic := Topic{File: file, Bytes: int64(len(data)), Content: string(data)}
	if first, rest, _ := strings.Cut(topic.Content, "\n"); originLine.MatchString(first) {
		topic.Source = originLine.FindStringSubmatch(first)[1]
		topic.Content = strings.TrimLeft(rest, "\n")
	}
	if line, ok := indexed[file]; ok {
		topic.Title, topic.Description = line[0], line[1]
	}
	if topic.Title == "" {
		topic.Title = strings.TrimSuffix(file, ".md")
	}
	if topic.Description == "" {
		_, topic.Description, _ = documentHeader(strings.TrimSpace(topic.Content))
	}
	return topic, nil
}

// indexed reads MEMORY.md: for each file it lists, its title and description.
func (l *Library) indexed() map[string][2]string {
	out := map[string][2]string{}
	data, err := os.ReadFile(l.memoryPath(memoryIndexFile))
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(data), "\n") {
		if match := indexLine.FindStringSubmatch(line); match != nil {
			out[strings.TrimSpace(match[2])] = [2]string{strings.TrimSpace(match[1]), strings.TrimSpace(match[3])}
		}
	}
	return out
}

// PutTopic writes a topic and its line in the index. A topic that was
// imported keeps the mark of its import, so an edit made here is not offered
// for import again, and so not overwritten, until the framework's own file
// changes.
func (l *Library) PutTopic(topic Topic) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	defer l.changed()
	if l.Following() {
		return ErrFollowing
	}
	origin := ""
	if validTopicFile(topic.File) == nil {
		if data, err := os.ReadFile(l.memoryPath(topic.File)); err == nil {
			first, _, _ := strings.Cut(string(data), "\n")
			origin = originLine.FindString(first)
		}
	}
	return l.putTopic(topic, origin)
}

func (l *Library) putTopic(topic Topic, origin string) error {
	if err := validTopicFile(topic.File); err != nil {
		return err
	}
	content := strings.TrimSpace(strings.ReplaceAll(topic.Content, "\r\n", "\n"))
	if content == "" {
		return errors.New("a memory topic needs content")
	}
	if len(content) > MaxTopicBytes {
		return fmt.Errorf("a memory topic may hold at most %d KB", MaxTopicBytes>>10)
	}
	title := oneLine(topic.Title)
	if title == "" {
		title = strings.TrimSuffix(topic.File, ".md")
	}
	description := oneLine(topic.Description)
	if description == "" {
		_, description, _ = documentHeader(content)
	}
	if origin != "" {
		content = origin + "\n\n" + content
	}
	if err := writeAtomic(l.memoryPath(topic.File), []byte(content+"\n")); err != nil {
		return err
	}
	line := "- [" + strings.NewReplacer("[", "(", "]", ")").Replace(title) + "](" + topic.File + ")"
	if description != "" {
		line += " — " + description
	}
	return l.rewriteIndex(topic.File, line)
}

// DeleteTopic removes a topic and its line in the index.
func (l *Library) DeleteTopic(file string) error {
	if err := validTopicFile(file); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	defer l.changed()
	if l.Following() {
		return ErrFollowing
	}
	if err := os.Remove(l.memoryPath(file)); err != nil {
		return err
	}
	return l.rewriteIndex(file, "")
}

// rewriteIndex sets the index's line for file, or removes it when line is
// empty. Lines the operator wrote for other files stay as they are.
func (l *Library) rewriteIndex(file, line string) error {
	path := l.memoryPath(memoryIndexFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		data, err = []byte(memoryIndexStarter), nil
	}
	if err != nil {
		return err
	}
	var kept []string
	replaced := false
	for _, existing := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if match := indexLine.FindStringSubmatch(existing); match != nil && strings.TrimSpace(match[2]) == file {
			if line != "" && !replaced {
				kept, replaced = append(kept, line), true
			}
			continue
		}
		kept = append(kept, existing)
	}
	if line != "" && !replaced {
		kept = append(kept, line)
	}
	return writeAtomic(path, []byte(strings.Join(kept, "\n")+"\n"))
}

// changed drops the cached catalog after the library's files changed.
func (l *Library) changed() {
	l.cache.Lock()
	l.cache.at = time.Time{}
	l.cache.Unlock()
}

func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Chmod(0o644); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}
