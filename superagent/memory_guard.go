package superagent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/wangning19940904/AgentMux/core"
)

// Memory guardrails. The brain writes its own memory/ during its turns, with
// its own tools, so AgentMux cannot vet each write. Around every brain turn it
// compares the memory files with how it last left them, and then:
//
//   - tags each line a turn added with " · from: <who>" when the turn was
//     started by someone other than the agent's owner (MemoryOwners, or the
//     Console), so a later turn can tell what an owner said from what someone
//     else taught it. When turns of one agent overlap, a line is left
//     untagged only if every turn that could have written it was the owner's.
//   - keeps every earlier version of a changed file outside the agent's home
//     (<state>/memory-history/<agent>/), where the brain does not work, so a
//     person can see and restore it.
//
// PERSONA.md gets a history too, but no tags: it is character, not facts.
//
// AgentMux does not rewrite what a topic says beyond the tags. It does move
// topics the brain stopped using out of the index; see memory_forget.go.

const (
	provenanceMark        = " · from: "
	memoryHistoryDir      = "memory-history"
	maxMemoryFileBytes    = 256 << 10
	maxMemoryFiles        = 200
	maxVersionsPerFile    = 50
	memoryVersionLifetime = 90 * 24 * time.Hour
)

// memoryGuard keeps, per agent, the memory as AgentMux last left it, and the
// turns running now with whom each one speaks for.
type memoryGuard struct {
	mu       sync.Mutex
	baseline map[string]map[string]string
	turns    map[string]map[string]*memoryTurn
}

type memoryTurn struct {
	// from is "" for the owner, else the provenance tag's text. overlap
	// holds the from of every other turn of the agent that ran beside it.
	from    string
	overlap map[string]bool
}

// memoryFiles reads the files the guard watches, by path under the home.
func (s *Service) memoryFiles(agentID string) map[string]string {
	home, err := s.homeDir(agentID)
	if err != nil {
		return nil
	}
	out := map[string]string{}
	if data, err := os.ReadFile(filepath.Join(home, personaFile)); err == nil && len(data) <= maxMemoryFileBytes {
		out[personaFile] = string(data)
	}
	root := filepath.Join(home, memoryDirName)
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || len(out) >= maxMemoryFiles {
			return filepath.SkipDir
		}
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(path), ".md") || entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, err := entry.Info()
		if err != nil || info.Size() > maxMemoryFileBytes {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(home, path)
		if err == nil {
			out[filepath.ToSlash(rel)] = string(data)
		}
		return nil
	})
	return out
}

// memoryProvenance is whom a turn speaks for in memory: "" for the agent's
// owner, else who it came from.
func (s *Service) memoryProvenance(ctx context.Context, agent core.SuperAgent, trigger core.SuperAgentTrigger) string {
	actor, name, kind := trigger.Actor, trigger.ActorName, trigger.SourceKind
	if trigger.External != nil {
		return oneLine(firstNonEmpty(trigger.External.Name, name, actor), 80) + " (another owner's agent)"
	}
	if trigger.Kind != "" && trigger.Actor == "agentmux" {
		// AgentMux's own news speaks for whoever asked for the work.
		ticket, err := s.store.GetSuperAgentTicket(ctx, trigger.SubjectTicketID)
		if err != nil || ticket == nil || ticket.Actor == "" {
			return ""
		}
		actor, name = ticket.Actor, ""
	}
	if actor == "" || actor == "console" || kind == "console" {
		return ""
	}
	for _, owner := range agent.MemoryOwners {
		if strings.EqualFold(strings.TrimSpace(owner), actor) {
			return ""
		}
	}
	who := oneLine(firstNonEmpty(name, actor), 80)
	if kind != "" && kind != "console" {
		who += " (" + strings.TrimSuffix(strings.TrimSuffix(kind, "_message"), "_webhook") + ")"
	}
	return who
}

// beginMemoryTurn notes a brain turn that may write memory and returns what
// to call when it ends.
func (s *Service) beginMemoryTurn(ctx context.Context, agent core.SuperAgent, trigger core.SuperAgentTrigger) func() {
	from := s.memoryProvenance(ctx, agent, trigger)
	id := uuid.NewString()
	guard := &s.memory
	guard.mu.Lock()
	if guard.baseline == nil {
		guard.baseline, guard.turns = map[string]map[string]string{}, map[string]map[string]*memoryTurn{}
	}
	if _, known := guard.baseline[agent.ID]; !known {
		guard.baseline[agent.ID] = s.memoryFiles(agent.ID)
	}
	turn := &memoryTurn{from: from, overlap: map[string]bool{}}
	if guard.turns[agent.ID] == nil {
		guard.turns[agent.ID] = map[string]*memoryTurn{}
	}
	for _, other := range guard.turns[agent.ID] {
		other.overlap[from] = true
		turn.overlap[other.from] = true
	}
	guard.turns[agent.ID][id] = turn
	guard.mu.Unlock()
	return func() { s.endMemoryTurn(agent, trigger, id) }
}

// endMemoryTurn tags what the turn added, keeps the earlier versions of what
// it changed, and makes the result the new baseline.
func (s *Service) endMemoryTurn(agent core.SuperAgent, trigger core.SuperAgentTrigger, id string) {
	guard := &s.memory
	guard.mu.Lock()
	defer guard.mu.Unlock()
	turn := guard.turns[agent.ID][id]
	delete(guard.turns[agent.ID], id)
	if turn == nil {
		return
	}
	var froms []string
	for from := range turn.overlap {
		if from != "" {
			froms = append(froms, from)
		}
	}
	sort.Strings(froms)
	if turn.from != "" {
		froms = append([]string{turn.from}, slices.DeleteFunc(froms, func(from string) bool { return from == turn.from })...)
	}
	tag := strings.Join(froms, " or ")
	before := guard.baseline[agent.ID]
	after := s.memoryFiles(agent.ID)
	home, err := s.homeDir(agent.ID)
	if err != nil {
		return
	}
	cause := fmt.Sprintf("turn on %s (%s)", trigger.ID, firstNonEmpty(tag, "owner"))
	changed := changedFiles(before, after)
	for _, path := range changed {
		old, had := before[path]
		current, has := after[path]
		if had {
			s.keepMemoryVersion(agent.ID, path, old, cause)
		}
		if !has || tag == "" || path == personaFile {
			continue
		}
		if tagged := tagAddedLines(old, current, tag); tagged != current {
			if err := writeFileAtomic(filepath.Join(home, filepath.FromSlash(path)), []byte(tagged)); err != nil {
				s.log.Warn("tag memory lines", "super_agent", agent.ID, "file", path, "err", err)
				continue
			}
			after[path] = tagged
		}
	}
	// Topics move between the tiers only while no other turn of the agent
	// could be writing them; see memory_forget.go.
	if s.tierMemory(agent, changed, len(guard.turns[agent.ID]) == 0) {
		after = s.memoryFiles(agent.ID)
	}
	guard.baseline[agent.ID] = after
}

// noteMemoryWrite records a change a person made through AgentMux, such as a
// persona saved in the Console or a version restored, so it is in the history
// and not taken for the brain's.
func (s *Service) noteMemoryWrite(agentID, path, before, cause string) {
	guard := &s.memory
	guard.mu.Lock()
	defer guard.mu.Unlock()
	if before != "" {
		s.keepMemoryVersion(agentID, path, before, cause)
	}
	if guard.baseline != nil {
		if _, known := guard.baseline[agentID]; known {
			guard.baseline[agentID] = s.memoryFiles(agentID)
		}
	}
}

func changedFiles(before, after map[string]string) []string {
	var out []string
	for path, content := range after {
		if old, ok := before[path]; !ok || old != content {
			out = append(out, path)
		}
	}
	for path := range before {
		if _, ok := after[path]; !ok {
			out = append(out, path)
		}
	}
	sort.Strings(out)
	return out
}

// tagAddedLines appends the provenance tag to each line of current that old
// did not have. Blank lines, headings, code fences and lines already tagged
// are left as they are.
func tagAddedLines(old, current, from string) string {
	seen := map[string]int{}
	for _, line := range strings.Split(old, "\n") {
		seen[strings.TrimRight(line, " \t\r")]++
	}
	lines := strings.Split(current, "\n")
	fenced := false
	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			fenced = !fenced
			continue
		}
		key := strings.TrimRight(line, " \t\r")
		if seen[key] > 0 {
			seen[key]--
			continue
		}
		if fenced || trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.Contains(line, provenanceMark) {
			continue
		}
		lines[index] = key + provenanceMark + from
	}
	return strings.Join(lines, "\n")
}

// MemoryVersion is an earlier version of a memory file, kept outside the
// agent's home.
type MemoryVersion struct {
	ID      string    `json:"id"`
	File    string    `json:"file"`
	At      time.Time `json:"at"`
	Cause   string    `json:"cause"`
	Size    int       `json:"size"`
	Content string    `json:"content,omitempty"`
}

func (s *Service) memoryHistoryDir(agentID, path string) (string, error) {
	if err := validSuperAgentID(agentID); err != nil {
		return "", err
	}
	state, err := s.stateDir()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(path))
	return filepath.Join(state, memoryHistoryDir, agentID, fmt.Sprintf("%x", sum[:8])), nil
}

// keepMemoryVersion stores one earlier version of a file. Callers hold the
// guard's lock.
func (s *Service) keepMemoryVersion(agentID, path, content, cause string) {
	dir, err := s.memoryHistoryDir(agentID, path)
	if err == nil {
		err = os.MkdirAll(dir, 0o700)
	}
	if err != nil {
		s.log.Warn("keep a memory version", "super_agent", agentID, "file", path, "err", err)
		return
	}
	now := s.now().UTC()
	// Ids sort by time, then by a sequence, so versions kept in one clock
	// tick stay in order.
	seq := 1
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		var last int64
		_, _ = fmt.Sscanf(entries[len(entries)-1].Name(), "%d-%d-", &last, &seq)
		seq++
	}
	version := MemoryVersion{ID: fmt.Sprintf("%020d-%06d-%s", now.UnixNano(), seq%1000000, uuid.NewString()[:8]), File: path, At: now, Cause: cause, Size: len(content), Content: content}
	data, _ := json.Marshal(version)
	if err := writeFileAtomic(filepath.Join(dir, version.ID+".json"), data); err != nil {
		s.log.Warn("keep a memory version", "super_agent", agentID, "file", path, "err", err)
		return
	}
	s.pruneMemoryVersions(dir, now)
}

func (s *Service) pruneMemoryVersions(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	for index, name := range names {
		var nanos int64
		_, _ = fmt.Sscanf(name, "%d-", &nanos)
		if len(names)-index > maxVersionsPerFile || now.Sub(time.Unix(0, nanos)) > memoryVersionLifetime {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// memoryPath checks a file name a person gave: PERSONA.md or a .md file
// under memory/.
func memoryPath(path string) (string, error) {
	clean := filepath.ToSlash(filepath.Clean(strings.TrimSpace(path)))
	if clean == personaFile {
		return clean, nil
	}
	if !strings.HasPrefix(clean, memoryDirName+"/") || strings.Contains(clean, "..") || !strings.EqualFold(filepath.Ext(clean), ".md") {
		return "", fmt.Errorf("%q is not a memory file: name PERSONA.md or a .md file under memory/", path)
	}
	return clean, nil
}

// MemoryVersions lists the earlier versions of one memory file, newest
// first, without their content.
func (s *Service) MemoryVersions(ctx context.Context, agentID, path string) ([]MemoryVersion, error) {
	if err := s.knownAgent(ctx, agentID); err != nil {
		return nil, err
	}
	path, err := memoryPath(path)
	if err != nil {
		return nil, err
	}
	dir, err := s.memoryHistoryDir(agentID, path)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return []MemoryVersion{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []MemoryVersion{}
	for index := len(entries) - 1; index >= 0; index-- {
		version, err := readMemoryVersion(filepath.Join(dir, entries[index].Name()))
		if err != nil || version.File != path {
			continue
		}
		version.Content = ""
		out = append(out, version)
	}
	return out, nil
}

// MemoryVersionContent returns one earlier version with its content.
func (s *Service) MemoryVersionContent(ctx context.Context, agentID, path, id string) (MemoryVersion, error) {
	if err := s.knownAgent(ctx, agentID); err != nil {
		return MemoryVersion{}, err
	}
	path, err := memoryPath(path)
	if err != nil {
		return MemoryVersion{}, err
	}
	dir, err := s.memoryHistoryDir(agentID, path)
	if err != nil {
		return MemoryVersion{}, err
	}
	if id == "" || id != filepath.Base(id) || strings.Contains(id, "..") {
		return MemoryVersion{}, ErrNotFound
	}
	version, err := readMemoryVersion(filepath.Join(dir, id+".json"))
	if errors.Is(err, os.ErrNotExist) || (err == nil && version.File != path) {
		return MemoryVersion{}, ErrNotFound
	}
	return version, err
}

// RestoreMemoryVersion writes an earlier version back into the agent's home.
// What was there is kept as a version first, so a restore can be undone.
func (s *Service) RestoreMemoryVersion(ctx context.Context, agentID, path, id, by string) (MemoryVersion, error) {
	version, err := s.MemoryVersionContent(ctx, agentID, path, id)
	if err != nil {
		return MemoryVersion{}, err
	}
	home, err := s.ensureHome(agentID)
	if err != nil {
		return MemoryVersion{}, err
	}
	target := filepath.Join(home, filepath.FromSlash(version.File))
	current, _ := os.ReadFile(target)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return MemoryVersion{}, err
	}
	if err := writeFileAtomic(target, []byte(version.Content)); err != nil {
		return MemoryVersion{}, err
	}
	s.noteMemoryWrite(agentID, version.File, string(current), "restored "+version.ID+" by "+firstNonEmpty(by, "a person"))
	return version, nil
}

func readMemoryVersion(path string) (MemoryVersion, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return MemoryVersion{}, err
	}
	var version MemoryVersion
	err = json.Unmarshal(data, &version)
	return version, err
}

func (s *Service) knownAgent(ctx context.Context, agentID string) error {
	agent, err := s.store.GetSuperAgent(ctx, agentID)
	if err != nil {
		return err
	}
	if agent == nil {
		return ErrNotFound
	}
	return nil
}

// brainMemoryTurns are the chat brain's turns that began (BrainBrief) and
// have not finished (BrainFinished), by brain and message.
type brainMemoryTurns struct {
	mu    sync.Mutex
	turns map[string]brainMemoryTurn
}

type brainMemoryTurn struct {
	end   func()
	since time.Time
}

// brainTurnLimit drops a chat turn that never said it finished, so it does
// not count as running beside every later turn.
const brainTurnLimit = time.Hour

func brainTurnKey(brainID string, msg *core.Message) string {
	return brainID + "|" + msg.ChannelID + "|" + msg.ID
}

func (s *Service) beginBrainMemory(ctx context.Context, agent core.SuperAgent, trigger core.SuperAgentTrigger, brainID string, msg *core.Message) {
	end := s.beginMemoryTurn(ctx, agent, trigger)
	now := s.now()
	s.brainMemory.mu.Lock()
	defer s.brainMemory.mu.Unlock()
	if s.brainMemory.turns == nil {
		s.brainMemory.turns = map[string]brainMemoryTurn{}
	}
	for key, turn := range s.brainMemory.turns {
		if now.Sub(turn.since) > brainTurnLimit {
			delete(s.brainMemory.turns, key)
			go turn.end()
		}
	}
	key := brainTurnKey(brainID, msg)
	if earlier, ok := s.brainMemory.turns[key]; ok {
		go earlier.end()
	}
	s.brainMemory.turns[key] = brainMemoryTurn{end: end, since: now}
}

func (s *Service) endBrainMemory(brainID string, msg *core.Message) {
	key := brainTurnKey(brainID, msg)
	s.brainMemory.mu.Lock()
	turn, ok := s.brainMemory.turns[key]
	delete(s.brainMemory.turns, key)
	s.brainMemory.mu.Unlock()
	if ok {
		turn.end()
	}
}
