package library

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/wangning19940904/AgentMux/core"
)

// Discover scans the frameworks and says, for each item, whether the library
// already holds it.
func (l *Library) Discover(ctx context.Context, frameworks ...string) (Scan, error) {
	scan := l.scanner.Scan(frameworks...)
	state, err := l.snapshot(ctx)
	if err != nil {
		return Scan{}, err
	}
	for f := range scan.Frameworks {
		for i := range scan.Frameworks[f].Items {
			item := &scan.Frameworks[f].Items[i]
			item.State = state.of(*item)
		}
	}
	return scan, nil
}

// snapshot is what the library holds, as far as an item's state needs it.
type snapshot struct {
	// origins maps a scan item to the digest it was imported with, for the
	// blocks of AGENTS.md and the topics of the shared memory.
	origins map[string]string
	// skills maps a library skill's name to the digest of its SKILL.md.
	skills  map[string]string
	servers map[string]core.MCPServer
}

func (l *Library) snapshot(ctx context.Context) (snapshot, error) {
	state := snapshot{origins: map[string]string{}, skills: map[string]string{}, servers: map[string]core.MCPServer{}}
	instructions, err := l.Instructions()
	if err != nil {
		return state, err
	}
	for _, match := range originLine.FindAllStringSubmatch(instructions, -1) {
		state.origins[match[1]] = match[2]
	}
	entries, _ := os.ReadDir(filepath.Join(l.dir, memoryDir))
	for _, entry := range entries {
		if entry.IsDir() || validTopicFile(entry.Name()) != nil {
			continue
		}
		data, err := os.ReadFile(l.memoryPath(entry.Name()))
		if err != nil {
			continue
		}
		first, _, _ := strings.Cut(string(data), "\n")
		if match := originLine.FindStringSubmatch(first); match != nil {
			state.origins[match[1]] = match[2]
		}
	}
	if l.skills != nil {
		installed, err := l.skills.List(ctx)
		if err != nil {
			return state, fmt.Errorf("list the skill library: %w", err)
		}
		for _, skill := range installed {
			data, err := os.ReadFile(skill.Path)
			if err != nil {
				continue
			}
			state.skills[skill.Name] = digest(string(data))
		}
	}
	if l.mcp != nil {
		servers, err := l.mcp.List(ctx)
		if err != nil {
			return state, fmt.Errorf("list the MCP registry: %w", err)
		}
		for _, server := range servers {
			state.servers[server.Name] = server
		}
	}
	return state, nil
}

func (s snapshot) of(item Item) string {
	compare := func(have string, ok bool, want string) string {
		switch {
		case !ok:
			return StateNew
		case have == want:
			return StateImported
		}
		return StateDiffers
	}
	switch item.Kind {
	case KindInstructions, KindMemory:
		have, ok := s.origins[item.ID]
		return compare(have, ok, digest(item.content))
	case KindSkill:
		have, ok := s.skills[item.Name]
		data, _ := os.ReadFile(item.Path)
		return compare(have, ok, digest(string(data)))
	case KindMCPServer:
		have, ok := s.servers[item.Name]
		if !ok {
			return StateNew
		}
		if item.server != nil && sameServer(have, *item.server) {
			return StateImported
		}
		return StateDiffers
	}
	return StateNew
}

func sameServer(a, b core.MCPServer) bool {
	transport := func(s core.MCPServer) string {
		if s.Transport == "" {
			return "stdio"
		}
		return strings.ToLower(s.Transport)
	}
	return transport(a) == transport(b) && a.Command == b.Command && slices.Equal(a.Args, b.Args) &&
		a.URL == b.URL && maps.Equal(a.Env, b.Env) && a.BearerTokenEnv == b.BearerTokenEnv
}

// ImportResult says what became of one item of an import.
type ImportResult struct {
	ID string `json:"id"`
	// Target is what the library now holds for the item: AGENTS.md, a memory
	// file, a skill's name or an MCP server's name.
	Target string `json:"target,omitempty"`
	Error  string `json:"error,omitempty"`
}

// Import brings the named scan items into the library. The frameworks are
// read again, so an item is imported as it is now. An item whose name the
// library already holds with other content is replaced only when replace is
// set. One item's failure does not stop the others.
func (l *Library) Import(ctx context.Context, ids []string, replace bool) ([]ImportResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	defer l.changed()
	if l.Following() {
		return nil, ErrFollowing
	}
	scan := l.scanner.Scan()
	items := map[string]Item{}
	for _, framework := range scan.Frameworks {
		for _, item := range framework.Items {
			items[item.ID] = item
		}
	}
	results := make([]ImportResult, 0, len(ids))
	for _, id := range ids {
		result := ImportResult{ID: id}
		item, ok := items[id]
		switch {
		case !ok:
			result.Error = "not found in any framework on this machine; it may have been moved or removed"
		case item.Blocked:
			result.Error = "cannot be imported: " + item.Note
		default:
			// Each item sees the items before it, so two frameworks holding
			// the same skill do not overwrite each other unasked.
			state, err := l.snapshot(ctx)
			if err != nil {
				return nil, err
			}
			target, err := l.importItem(ctx, item, state.of(item), replace)
			result.Target = target
			if err != nil {
				result.Error = err.Error()
			}
		}
		results = append(results, result)
	}
	return results, nil
}

func (l *Library) importItem(ctx context.Context, item Item, state string, replace bool) (string, error) {
	switch item.Kind {
	case KindInstructions:
		return instructionsFile, l.importInstructions(item)
	case KindMemory:
		file := topicFile(item)
		_, _, body := documentHeader(item.content)
		return file, l.putTopic(Topic{File: file, Title: item.Name, Description: item.Description, Content: body}, originMark(item.ID, digest(item.content)))
	case KindSkill:
		if l.skills == nil {
			return "", errors.New("the skill library is unavailable")
		}
		if state == StateImported {
			return item.Name, nil
		}
		if state == StateDiffers && !replace {
			return "", fmt.Errorf("the skill library already has a skill named %q with other content; import it with replace to overwrite that one", item.Name)
		}
		installed, err := l.skills.Install(ctx, item.dir)
		if err != nil {
			return "", err
		}
		return installed.Name, nil
	case KindMCPServer:
		if l.mcp == nil {
			return "", errors.New("the MCP registry is unavailable")
		}
		if state == StateImported {
			return item.Name, nil
		}
		if state == StateDiffers && !replace {
			return "", fmt.Errorf("the MCP registry already has a server named %q with other settings; import it with replace to overwrite that one", item.Name)
		}
		server := *item.server
		return server.Name, l.mcp.Upsert(ctx, &server)
	}
	return "", fmt.Errorf("unknown kind %q", item.Kind)
}

// importInstructions puts a framework's instruction file into the shared
// AGENTS.md as one marked block, replacing the block of an earlier import.
// Everything outside the block is the operator's and stays as it is.
func (l *Library) importInstructions(item Item) error {
	current, err := l.Instructions()
	if err != nil {
		return err
	}
	_, _, body := documentHeader(item.content)
	display := item.Framework
	for _, source := range sources {
		if source.kind == item.Framework {
			display = source.name
		}
	}
	// A file that carries marks of its own would be read as blocks.
	body = strings.TrimSpace(strings.ReplaceAll(originLine.ReplaceAllString(body, ""), originClose, ""))
	block := originMark(item.ID, digest(item.content)) + "\n## From " + display + " (" + item.Name + ")\n\n" +
		body + "\n" + originClose
	open := regexp.MustCompile(`<!-- agentmux:from ` + regexp.QuoteMeta(item.ID) + ` sha256=[0-9a-f]{64} -->`)
	if at := open.FindStringIndex(current); at != nil {
		end := strings.Index(current[at[1]:], originClose)
		if end < 0 {
			return fmt.Errorf("the block imported earlier from %s has lost its closing line %q in AGENTS.md; restore or remove the block first", display, originClose)
		}
		return l.writeInstructions(current[:at[0]] + block + current[at[1]+end+len(originClose):])
	}
	if strings.TrimSpace(current) != "" {
		current = strings.TrimRight(current, "\n") + "\n\n"
	}
	return l.writeInstructions(current + block)
}

var unsafeFileRune = regexp.MustCompile(`[^a-z0-9]+`)

// topicFile names the shared memory file of an imported memory item. The
// end of the name comes from the item's ID, so files of the same name in two
// projects stay apart and an import always finds its earlier file.
func topicFile(item Item) string {
	base := strings.TrimSuffix(strings.ToLower(filepath.Base(item.Path)), ".md")
	base = strings.Trim(unsafeFileRune.ReplaceAllString(base, "-"), "-")
	if len(base) > 60 {
		base = strings.Trim(base[:60], "-")
	}
	if base == "" {
		base = "memory"
	}
	return item.Framework + "-" + base + "-" + digest(item.ID)[:6] + ".md"
}
