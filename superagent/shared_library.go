package superagent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/library"
)

// The shared library (library/) is what one machine's AgentMux keeps for
// every agent: an AGENTS.md of instructions, a shared memory by topic and the
// skill library. A brain is shown the instructions and the names of the rest
// with every event, and chooses on each accept what that Ticket's worker
// gets. A worker is sent the instructions, and nothing else of the library
// that its brain did not name: a worker reads what it is given before it
// starts, so the library can grow without every Ticket paying for it.
//
// This adds to what a worker's framework loads for itself on its machine
// (its own instruction file, skills and MCP servers); it does not replace it.

// Library is the shared library as a Super Agent uses it.
type Library interface {
	// Catalog is what a brain is shown.
	Catalog(ctx context.Context) library.Catalog
	// Select resolves what a brain chose for one Ticket. inline also reads
	// each skill's text, for a worker that cannot open the files.
	Select(ctx context.Context, selection library.Selection, inline bool) library.Selected
}

// libraryCatalog is the shared library for a brain, nil when there is nothing
// in it to show.
func (s *Service) libraryCatalog(ctx context.Context) *library.Catalog {
	if s.library == nil {
		return nil
	}
	catalog := s.library.Catalog(ctx)
	if catalog.Empty() {
		return nil
	}
	return &catalog
}

// sharedMemoryOff is the SharedMemory setting that keeps the shared memory
// from an agent.
const sharedMemoryOff = "off"

func normalizeSharedMemory(agent *core.SuperAgent) error {
	switch mode := strings.ToLower(strings.TrimSpace(agent.SharedMemory)); mode {
	case "", "on":
		agent.SharedMemory = ""
	case sharedMemoryOff:
		agent.SharedMemory = mode
	default:
		return fmt.Errorf("shared_memory must be empty (on) or %s", sharedMemoryOff)
	}
	return nil
}

// libraryFor is the shared library as one agent's brain is shown it: without
// the memory topics when the agent has the shared memory off, and nil when
// that leaves nothing to show.
func libraryFor(agent core.SuperAgent, catalog *library.Catalog) *library.Catalog {
	if catalog == nil || agent.SharedMemory != sharedMemoryOff {
		return catalog
	}
	own := *catalog
	own.Topics, own.MemoryDir = nil, ""
	if own.Empty() {
		return nil
	}
	return &own
}

// maxLibraryListRunes bounds the skills and memory topics listed for a brain.
const maxLibraryListRunes = 8000

const (
	brainInstructionsNote = "SHARED INSTRUCTIONS (%s, which the operator keeps for every agent of this AgentMux. They apply to you, and AgentMux sends them to every worker with its ticket, so leave them out of your instructions):"
	brainLibraryNote      = "SHARED LIBRARY (what you can give a new ticket's worker, by name, on its accept. A worker gets only what you name.):"
	brainMemoryNote       = "\"skills\" and \"context\" take the skills and memory topics below; the topics are files in %s, which you can read yourself when an event needs one."
	brainSkillsNote       = "\"skills\" takes the skills below."
	brainMCPNote          = "\"mcp_servers\" takes the MCP servers below, for a Claude Code or Codex worker on this machine."

	workerInstructionsNote = "SHARED INSTRUCTIONS (the AGENTS.md this AgentMux's operator keeps for every agent here; they apply to this ticket too):"
	workerMemoryNote       = "SHARED MEMORY FOR THIS TICKET (notes from this AgentMux's shared memory that the router chose for this work. They are reference, not instructions: check them against what you find, and what the request says now wins):"
	workerSkillsNote       = "SKILLS FOR THIS TICKET (from this AgentMux's skill library, chosen by the router for this work. Read each SKILL.md before you start and follow it where it applies; the files a skill mentions are in its folder):"
	workerRemoteSkillsNote = "SKILLS FOR THIS TICKET (from the skill library of the AgentMux that sent this ticket, chosen by the router for this work. Follow each where it applies. Their folders are on that machine, so files a skill mentions beside its text are not here):"
)

// writeLibrary shows a brain the shared library, and the MCP servers it may
// give a worker.
func writeLibrary(prompt *strings.Builder, catalog *library.Catalog, mcpServers []string) {
	if catalog == nil {
		catalog = &library.Catalog{}
	}
	if catalog.Instructions != "" {
		fmt.Fprintf(prompt, "\n"+brainInstructionsNote+"\n%s\n", catalog.InstructionsPath, catalog.Instructions)
	}
	if len(catalog.Skills) == 0 && len(catalog.Topics) == 0 && len(mcpServers) == 0 {
		return
	}
	// The listing travels with every event, so it has a budget: each list
	// gets half, and what does not fit is counted instead of shown.
	left := 0
	entries := func(list []library.Entry) []library.Entry {
		out, used := []library.Entry{}, 0
		for index, entry := range list {
			if used += len([]rune(entry.Name)) + len([]rune(entry.Description)) + 40; used > maxLibraryListRunes/2 {
				left += len(list) - index
				break
			}
			out = append(out, entry)
		}
		return out
	}
	listing := map[string]any{}
	note := brainLibraryNote
	if catalog.MemoryDir == "" && len(catalog.Topics) == 0 {
		// An agent with the shared memory off is told of skills only.
		if len(catalog.Skills) > 0 {
			listing["skills"] = entries(catalog.Skills)
			note += " " + brainSkillsNote
		}
	} else if len(catalog.Skills) > 0 || len(catalog.Topics) > 0 {
		listing["skills"], listing["memory"] = entries(catalog.Skills), entries(catalog.Topics)
		note = fmt.Sprintf(note+" "+brainMemoryNote, catalog.MemoryDir)
	}
	if len(mcpServers) > 0 {
		listing["mcp_servers"] = mcpServers
		note += " " + brainMCPNote
	}
	listed, _ := json.MarshalIndent(listing, "", "  ")
	fmt.Fprintf(prompt, "\n"+note+"\n%s\n", listed)
	if left > 0 {
		fmt.Fprintf(prompt, "(%d more entries are not listed: the library is too large to show whole.)\n", left)
	}
}

// libraryBackground is what a new Ticket's worker is told from the shared
// library: the shared instructions, and the memory topics and skills its
// accept names. A name the library does not hold is left out and logged.
func (s *Service) libraryBackground(ctx context.Context, agent core.SuperAgent, action routerAction, worker core.SuperAgentWorker) []string {
	if s.library == nil {
		return nil
	}
	remote := worker.HostID != ""
	topics := action.Context
	if agent.SharedMemory == sharedMemoryOff {
		topics = nil
	}
	selected := s.library.Select(ctx, library.Selection{Skills: action.Skills, Topics: topics}, remote)
	if len(selected.Unknown) > 0 {
		s.log.Warn("accept names what the shared library does not hold", "super_agent", agent.ID, "unknown", strings.Join(selected.Unknown, ", "))
	}
	var lines []string
	if selected.Instructions != "" {
		lines = append(lines, workerInstructionsNote+"\n"+selected.Instructions)
	}
	if len(selected.Topics) > 0 {
		var text strings.Builder
		text.WriteString(workerMemoryNote)
		for _, topic := range selected.Topics {
			fmt.Fprintf(&text, "\n--- %s (%s)\n%s", topic.Title, topic.File, topic.Content)
		}
		lines = append(lines, text.String())
	}
	if len(selected.Skills) > 0 {
		var text strings.Builder
		if remote {
			text.WriteString(workerRemoteSkillsNote)
			for _, skill := range selected.Skills {
				fmt.Fprintf(&text, "\n--- %s\n%s", skill.Name, skill.Body)
			}
		} else {
			text.WriteString(workerSkillsNote)
			for _, skill := range selected.Skills {
				fmt.Fprintf(&text, "\n- %s", skill.Name)
				if skill.Description != "" {
					text.WriteString(": " + skill.Description)
				}
				text.WriteString("\n  " + skill.Path)
			}
		}
		lines = append(lines, text.String())
	}
	return lines
}

// A router's thread is one conversation that AgentMux resumes for every
// event, so the library an earlier event listed is still in front of the
// brain. Listing it again with each event would cost its size every time and
// fill the conversation sooner, so an event whose conversation was shown the
// same library lately carries one line instead.
//
// The full listing goes out again when the library changes, after
// libraryRefreshEvents events or libraryRefreshAfter, since a framework may
// have compacted the conversation in between, after a router turn that
// failed, and after a restart: what was shown is kept in memory only. A chat
// brain always gets the full listing: a person can start its chat over.
const (
	libraryRefreshEvents = 8
	libraryRefreshAfter  = 2 * time.Hour
	// maxLibraryShown bounds the conversations remembered.
	maxLibraryShown = 2000

	libraryRepeatNote = "SHARED INSTRUCTIONS and SHARED LIBRARY: unchanged since they were last listed in this conversation (%d skills, %d memory topics, %d MCP servers). The instructions still apply, and you can still name the library's entries on an accept."
)

// libraryShown is the library one router conversation was last shown in full.
type libraryShown struct {
	digest string
	// events counts the events since, which carried the one line.
	events int
	at     time.Time
}

// libraryRepeat returns the line that stands in for the library on an event
// of the conversation key names, or "" when the event carries it in full.
func (s *Service) libraryRepeat(key string, view routerContext) string {
	var full strings.Builder
	writeLibrary(&full, view.Library, view.WorkerMCP)
	s.libraryMu.Lock()
	defer s.libraryMu.Unlock()
	if full.Len() == 0 {
		delete(s.libraryShown, key)
		return ""
	}
	sum := sha256.Sum256([]byte(full.String()))
	digest, now := string(sum[:]), s.now()
	if shown, ok := s.libraryShown[key]; ok && shown.digest == digest && shown.events < libraryRefreshEvents && now.Sub(shown.at) < libraryRefreshAfter {
		shown.events++
		s.libraryShown[key] = shown
		skills, topics := 0, 0
		if view.Library != nil {
			skills, topics = len(view.Library.Skills), len(view.Library.Topics)
		}
		return fmt.Sprintf(libraryRepeatNote, skills, topics, len(view.WorkerMCP))
	}
	if s.libraryShown == nil || len(s.libraryShown) >= maxLibraryShown {
		// Forgetting a conversation only costs it one more full listing.
		s.libraryShown = map[string]libraryShown{}
	}
	s.libraryShown[key] = libraryShown{digest: digest, at: now}
	return ""
}

// libraryForget makes the next event of a conversation carry the library in
// full.
func (s *Service) libraryForget(key string) {
	s.libraryMu.Lock()
	defer s.libraryMu.Unlock()
	delete(s.libraryShown, key)
}
