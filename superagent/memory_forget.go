package superagent

import (
	"context"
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

	"github.com/wangning19940904/AgentMux/core"
)

// Forgetting. The brain's memory only grows, and its index travels with every
// event, so a topic nobody needs any more costs context for ever and, past
// maxMemoryIndexRunes, pushes newer lines out of sight. AgentMux therefore
// keeps the memory in two tiers:
//
//	memory/<topic>.md        hot: its line is in memory/MEMORY.md, shown with every event
//	memory/cold/<topic>.md   cold: its line is in memory/cold/MEMORY.md, which is not shown
//
// A topic is used when the brain opens it (a tool call whose input names the
// file, seen on the observation bus) or changes it (the guard's comparison
// around each turn). At the end of a brain turn, with no other turn of the
// agent running:
//
//   - a hot topic unused for CoolAfterDays goes cold, with its index line;
//   - a cold topic used since it went cold comes back, with its index line;
//   - a cold topic unused for DeleteAfterDays is deleted, when that is set.
//
// Time alone forgets nothing: the brain must also have worked, on a third as
// many days as the period has, without using the topic. An agent nobody wrote
// to for two months does not come back to an empty index.
//
// A topic whose index line holds #keep never goes cold. Every move keeps the
// earlier version in the memory history, so a person can see and undo it.
//
// Nothing goes cold or is deleted while AgentMux cannot see the brain open
// files: without the observation bus, or from a framework that does not
// report tool inputs, every topic would look unused. When seeing resumes,
// every clock starts again.

const (
	coldDirName          = "cold"
	memoryKeepMark       = "#keep"
	defaultCoolAfterDays = 30
	maxForgettingDays    = 3650
	memoryUseDirName     = "memory-use"
	brainAgentsLifetime  = time.Minute
	toolsSeenSaveEvery   = time.Hour
)

// coldIndexStarter is memory/cold/MEMORY.md before any topic went cold.
const coldIndexStarter = `# Cold memory

Topics that went unused for a while. They are not shown with events. Open one
when you need it and AgentMux moves it back to memory/.
`

// topicUse is what AgentMux knows about the use of one topic file.
type topicUse struct {
	// Since is when AgentMux first saw the topic.
	Since time.Time `json:"since"`
	// Used is when the brain last opened or changed it; Since until it does.
	Used time.Time `json:"used"`
	// Reads counts the tool calls that named it.
	Reads int `json:"reads,omitempty"`
	// ColdSince is when it went cold; zero while it is hot.
	ColdSince time.Time `json:"cold_since,omitzero"`
	// Recalled says the brain opened or changed it while it was cold, so it
	// comes back at the next pass.
	Recalled bool `json:"recalled,omitempty"`
	// WorkDay is the agent's count of working days (memoryUse.WorkDays) when
	// the topic was last used or changed tier.
	WorkDay int `json:"work_day,omitempty"`
}

// memoryUse is the use of one agent's topics, by file name.
type memoryUse struct {
	Topics map[string]*topicUse `json:"topics"`
	// ToolsSeen is when a tool call of the brain last arrived with its input.
	ToolsSeen time.Time `json:"tools_seen,omitzero"`
	// ToolsGap is the longest silence between two tool calls since the last
	// pass. One as long as the cooling period counts as not watching.
	ToolsGap time.Duration `json:"tools_gap,omitempty"`
	// Blind says the brain may have opened topics unseen, so every clock
	// starts again at the next watched pass.
	Blind bool `json:"blind,omitempty"`
	// WorkDays counts the days on which a turn of the brain ended, and
	// WorkedOn is the last of them, as 2006-01-02 in UTC.
	WorkDays int    `json:"work_days,omitempty"`
	WorkedOn string `json:"worked_on,omitempty"`
}

// workedFor reports whether the brain worked on enough days since a topic's
// work day for a period of that length to count as unused.
func (u *memoryUse) workedFor(topic *topicUse, period time.Duration) bool {
	return u.WorkDays-topic.WorkDay >= max(1, int(period.Hours()/24)/3)
}

// memoryUseTracker holds every agent's memoryUse, and which agents a brain
// thinks for.
type memoryUseTracker struct {
	mu       sync.Mutex
	watching bool
	agents   map[string]*memoryUse
	brains   map[string]brainAgents
}

type brainAgents struct {
	ids []string
	at  time.Time
}

func normalizeMemoryForgetting(agent *core.SuperAgent) error {
	forgetting := agent.MemoryForgetting
	if forgetting == nil {
		return nil
	}
	for _, days := range []int{forgetting.CoolAfterDays, forgetting.DeleteAfterDays} {
		if days < 0 || days > maxForgettingDays {
			return fmt.Errorf("memory_forgetting: days must be between 0 and %d", maxForgettingDays)
		}
	}
	if *forgetting == (core.SuperAgentMemoryForgetting{}) {
		agent.MemoryForgetting = nil
	}
	return nil
}

// forgettingPace is whether an agent's memory forgets, after how long a hot
// topic goes cold, and after how long a cold one is deleted (zero: never).
func forgettingPace(agent core.SuperAgent) (enabled bool, coolAfter, deleteAfter time.Duration) {
	days, deleteDays := defaultCoolAfterDays, 0
	enabled = true
	if forgetting := agent.MemoryForgetting; forgetting != nil {
		enabled = !forgetting.Disabled
		if forgetting.CoolAfterDays > 0 {
			days = forgetting.CoolAfterDays
		}
		deleteDays = forgetting.DeleteAfterDays
	}
	return enabled, time.Duration(days) * 24 * time.Hour, time.Duration(deleteDays) * 24 * time.Hour
}

// WatchMemoryUse says that ObserveMemoryUse now receives the tool calls of
// this machine's agents. Until it is called, no memory goes cold.
func (s *Service) WatchMemoryUse() {
	s.memoryUse.mu.Lock()
	s.memoryUse.watching = true
	s.memoryUse.mu.Unlock()
}

// ObserveMemoryUse is an observation bus handler. It notes the topics a
// brain's tool call names, whatever the tool: a file read, a shell command, a
// search limited to one file.
func (s *Service) ObserveMemoryUse(ctx context.Context, envelope core.ObservationEnvelope) error {
	if envelope.Kind != "tool.call" || envelope.Lifecycle == core.ObservationLifecycleEnd ||
		envelope.AgentID == "" || envelope.Content == nil || len(envelope.Content.Data) == 0 {
		return nil
	}
	now := s.now().UTC()
	tracker := &s.memoryUse
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	ids := s.agentsOfBrain(ctx, envelope.AgentID, now)
	if len(ids) == 0 {
		return nil
	}
	// Tool inputs are JSON, where a path may carry escaped separators.
	input := strings.NewReplacer(`\\`, "/", `\/`, "/").Replace(string(envelope.Content.Data))
	// One brain may think for several agents. A call that names an agent's
	// home is that agent's; one that names none counts for each of them.
	var named []string
	for _, id := range ids {
		if home, err := s.homeDir(id); err == nil && strings.Contains(input, filepath.ToSlash(home)+"/") {
			named = append(named, id)
		}
	}
	if len(named) > 0 {
		ids = named
	}
	for _, id := range ids {
		use := s.memoryUseOf(id)
		save := now.Sub(use.ToolsSeen) >= toolsSeenSaveEvery
		// What the brain opened before its tool calls were seen, or during a
		// long silence of them, is unknown.
		if use.ToolsSeen.IsZero() {
			use.Blind = true
		} else if gap := now.Sub(use.ToolsSeen); gap > use.ToolsGap {
			use.ToolsGap = gap
		}
		use.ToolsSeen = now
		if strings.Contains(input, memoryDirName+"/") {
			hot, cold := s.topicFiles(id)
			for _, name := range hot {
				if strings.Contains(input, memoryDirName+"/"+name) {
					use.touch(name, now, false).Reads++
					save = true
				}
			}
			for _, name := range cold {
				if strings.Contains(input, memoryDirName+"/"+coldDirName+"/"+name) {
					use.touch(name, now, true).Reads++
					save = true
				}
			}
		}
		if save {
			s.saveMemoryUse(id, use)
		}
	}
	return nil
}

// agentsOfBrain lists the agents whose brain is the given Agent. The tracker's
// lock is held.
func (s *Service) agentsOfBrain(ctx context.Context, brainID string, now time.Time) []string {
	tracker := &s.memoryUse
	if cached, ok := tracker.brains[brainID]; ok && now.Sub(cached.at) < brainAgentsLifetime && !now.Before(cached.at) {
		return cached.ids
	}
	agents, err := s.store.ListSuperAgents(ctx)
	if err != nil {
		return nil
	}
	if tracker.brains == nil {
		tracker.brains = map[string]brainAgents{}
	}
	// One listing answers for every brain, so the other Agents' tool calls
	// do not each ask the store.
	byBrain := map[string][]string{brainID: nil}
	for _, agent := range agents {
		if agent.RouterAgentID != "" {
			byBrain[agent.RouterAgentID] = append(byBrain[agent.RouterAgentID], agent.ID)
		}
	}
	for id, ids := range byBrain {
		tracker.brains[id] = brainAgents{ids: ids, at: now}
	}
	return byBrain[brainID]
}

// touch notes a use of a topic. cold says where the file is now.
func (u *memoryUse) touch(name string, now time.Time, cold bool) *topicUse {
	topic := u.adopt(name, now, cold)
	topic.Used, topic.WorkDay = now, u.WorkDays
	topic.Recalled = cold
	return topic
}

// adopt returns the record of a topic, starting its clock when it is new.
func (u *memoryUse) adopt(name string, now time.Time, cold bool) *topicUse {
	if u.Topics == nil {
		u.Topics = map[string]*topicUse{}
	}
	topic := u.Topics[name]
	if topic == nil {
		topic = &topicUse{Since: now, Used: now, WorkDay: u.WorkDays}
		u.Topics[name] = topic
	}
	switch {
	case !cold:
		topic.ColdSince, topic.Recalled = time.Time{}, false
	case topic.ColdSince.IsZero():
		// The brain put it in cold/ itself.
		topic.ColdSince = now
	}
	return topic
}

func (s *Service) memoryUsePath(agentID string) (string, error) {
	if err := validSuperAgentID(agentID); err != nil {
		return "", err
	}
	state, err := s.stateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(state, memoryUseDirName, agentID+".json"), nil
}

// memoryUseOf loads an agent's record. The tracker's lock is held.
func (s *Service) memoryUseOf(agentID string) *memoryUse {
	tracker := &s.memoryUse
	if use := tracker.agents[agentID]; use != nil {
		return use
	}
	use := &memoryUse{}
	if path, err := s.memoryUsePath(agentID); err == nil {
		if data, err := os.ReadFile(path); err == nil {
			if err := json.Unmarshal(data, use); err != nil {
				s.log.Warn("read memory use; starting its clocks again", "super_agent", agentID, "err", err)
				use = &memoryUse{}
			}
		}
	}
	if use.Topics == nil {
		use.Topics = map[string]*topicUse{}
	}
	if tracker.agents == nil {
		tracker.agents = map[string]*memoryUse{}
	}
	tracker.agents[agentID] = use
	return use
}

// saveMemoryUse writes an agent's record. The tracker's lock is held.
func (s *Service) saveMemoryUse(agentID string, use *memoryUse) {
	path, err := s.memoryUsePath(agentID)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o700)
	}
	if err == nil {
		var data []byte
		if data, err = json.Marshal(use); err == nil {
			err = writeFileAtomic(path, data)
		}
	}
	if err != nil {
		s.log.Warn("save memory use", "super_agent", agentID, "err", err)
	}
}

// brainsChanged makes the next tool call look up again which agents each
// brain thinks for.
func (s *Service) brainsChanged() {
	s.memoryUse.mu.Lock()
	s.memoryUse.brains = nil
	s.memoryUse.mu.Unlock()
}

// forgetMemoryUse drops the record of a deleted agent, so one saved later
// with the same id starts its clocks again.
func (s *Service) forgetMemoryUse(agentID string) {
	tracker := &s.memoryUse
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	delete(tracker.agents, agentID)
	tracker.brains = nil
	if path, err := s.memoryUsePath(agentID); err == nil {
		_ = os.Remove(path)
	}
}

// topicFiles lists an agent's topic files by name, hot and cold.
func (s *Service) topicFiles(agentID string) (hot, cold []string) {
	home, err := s.homeDir(agentID)
	if err != nil {
		return nil, nil
	}
	dir := filepath.Join(home, memoryDirName)
	return topicsIn(dir), topicsIn(filepath.Join(dir, coldDirName))
}

func topicsIn(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.Type().IsRegular() && strings.EqualFold(filepath.Ext(name), ".md") && name != memoryIndexFile {
			names = append(names, name)
		}
	}
	return names
}

// topicOfPath is the topic a guarded path names, and whether it is cold.
// The indexes, PERSONA.md and files in other folders are no topics.
func topicOfPath(path string) (name string, cold, ok bool) {
	rest, found := strings.CutPrefix(path, memoryDirName+"/")
	if !found {
		return "", false, false
	}
	rest, cold = strings.CutPrefix(rest, coldDirName+"/")
	if strings.Contains(rest, "/") || rest == memoryIndexFile {
		return "", false, false
	}
	return rest, cold, true
}

// tierMemory notes what a turn changed and, when move is set, moves topics
// between the tiers. The guard's lock is held, and with move no other turn
// of the agent is running. It reports whether it changed a file.
func (s *Service) tierMemory(agent core.SuperAgent, changed []string, move bool) bool {
	home, err := s.homeDir(agent.ID)
	if err != nil {
		return false
	}
	now := s.now().UTC()
	tracker := &s.memoryUse
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	use := s.memoryUseOf(agent.ID)
	defer s.saveMemoryUse(agent.ID, use)
	if today := now.Format(time.DateOnly); today != use.WorkedOn {
		use.WorkedOn = today
		use.WorkDays++
	}

	hot, cold := s.topicFiles(agent.ID)
	isHot := map[string]bool{}
	for _, name := range hot {
		isHot[name] = true
		use.adopt(name, now, false)
	}
	onlyCold := cold[:0:0]
	for _, name := range cold {
		// A name in both folders is the hot file's; the cold one waits.
		if !isHot[name] {
			onlyCold = append(onlyCold, name)
			use.adopt(name, now, true)
		}
	}
	for name := range use.Topics {
		if !isHot[name] && !slices.Contains(onlyCold, name) {
			delete(use.Topics, name)
		}
	}
	for _, path := range changed {
		if name, inCold, ok := topicOfPath(path); ok && use.Topics[name] != nil && inCold != isHot[name] {
			use.touch(name, now, inCold)
		}
	}
	if !move {
		return false
	}

	enabled, coolAfter, deleteAfter := forgettingPace(agent)
	if use.ToolsGap >= coolAfter {
		use.Blind = true
	}
	use.ToolsGap = 0
	switch {
	case !tracker.watching:
		use.Blind = true
	case use.Blind:
		// What the brain opened meanwhile is unknown: every clock starts
		// again.
		use.Blind = false
		for _, topic := range use.Topics {
			topic.Used, topic.WorkDay = now, use.WorkDays
			if !topic.ColdSince.IsZero() && !topic.Recalled {
				topic.ColdSince = now
			}
		}
	}
	// Forget only while the brain's tool calls are seen arriving.
	forgets := enabled && tracker.watching && !use.ToolsSeen.IsZero() && now.Sub(use.ToolsSeen) < coolAfter

	tiers := &memoryTiers{service: s, agentID: agent.ID, dir: filepath.Join(home, memoryDirName)}
	tiers.load()
	for _, name := range onlyCold {
		if topic := use.Topics[name]; topic.Recalled && tiers.move(name, false, "came back: opened or changed while cold") {
			topic.ColdSince, topic.Recalled = time.Time{}, false
		}
	}
	if forgets {
		for _, name := range hot {
			topic := use.Topics[name]
			if tiers.kept(name) || now.Sub(topic.Used) < coolAfter || !use.workedFor(topic, coolAfter) {
				continue
			}
			cause := fmt.Sprintf("went cold: not opened or changed in %d days", int(coolAfter.Hours()/24))
			if tiers.move(name, true, cause) {
				topic.ColdSince, topic.WorkDay = now, use.WorkDays
			}
		}
	}
	if forgets && deleteAfter > 0 {
		for _, name := range onlyCold {
			topic := use.Topics[name]
			if topic.ColdSince.IsZero() || now.Sub(topic.ColdSince) < deleteAfter || now.Sub(topic.Used) < deleteAfter || !use.workedFor(topic, deleteAfter) {
				continue
			}
			cause := fmt.Sprintf("forgotten: cold and unopened for %d days", int(deleteAfter.Hours()/24))
			if tiers.delete(name, cause) {
				delete(use.Topics, name)
			}
		}
	}
	return tiers.save()
}

// memoryTiers moves topic files and their index lines between memory/ and
// memory/cold/. The indexes are read once and written once.
type memoryTiers struct {
	service *Service
	agentID string
	dir     string
	// hot and cold are the indexes as they will be written; hotWas and
	// coldWas as they were read.
	hot, cold, hotWas, coldWas string
	moved                      bool
}

func (t *memoryTiers) load() {
	hot, _ := os.ReadFile(filepath.Join(t.dir, memoryIndexFile))
	cold, _ := os.ReadFile(filepath.Join(t.dir, coldDirName, memoryIndexFile))
	t.hot, t.hotWas = string(hot), string(hot)
	t.cold, t.coldWas = string(cold), string(cold)
}

// kept reports whether a hot topic's index line asks to stay.
func (t *memoryTiers) kept(name string) bool {
	_, lines := takeIndexLines(t.hot, name)
	for _, line := range lines {
		if strings.Contains(strings.ToLower(line), memoryKeepMark) {
			return true
		}
	}
	return false
}

// move takes a topic to the cold tier, or back from it, with its index lines.
func (t *memoryTiers) move(name string, toCold bool, cause string) bool {
	hotPath, coldPath := filepath.Join(t.dir, name), filepath.Join(t.dir, coldDirName, name)
	from, to := coldPath, hotPath
	fromRel, toRel := memoryDirName+"/"+coldDirName+"/"+name, memoryDirName+"/"+name
	if toCold {
		from, to, fromRel, toRel = hotPath, coldPath, toRel, fromRel
	}
	content, err := os.ReadFile(from)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(to), 0o755)
	}
	if err != nil {
		t.service.log.Warn("move a memory topic", "super_agent", t.agentID, "file", fromRel, "err", err)
		return false
	}
	// A file already at the destination is an older copy; its content stays
	// in the history.
	if replaced, err := os.ReadFile(to); err == nil {
		t.service.keepMemoryVersion(t.agentID, toRel, string(replaced), "replaced: "+cause)
	}
	if err := os.Rename(from, to); err != nil {
		t.service.log.Warn("move a memory topic", "super_agent", t.agentID, "file", fromRel, "err", err)
		return false
	}
	t.service.keepMemoryVersion(t.agentID, fromRel, string(content), cause)
	source, target := &t.cold, &t.hot
	starter := memoryStarter
	if toCold {
		source, target, starter = &t.hot, &t.cold, coldIndexStarter
	}
	rest, lines := takeIndexLines(*source, name)
	*source = rest
	if len(lines) == 0 {
		lines = []string{fmt.Sprintf("- [%s](%s)", topicTitle(string(content), name), name)}
	}
	*target, _ = takeIndexLines(*target, name)
	*target = addIndexLines(*target, lines, starter)
	t.moved = true
	t.service.log.Info("memory topic moved", "super_agent", t.agentID, "file", fromRel, "to", toRel, "cause", cause)
	return true
}

// delete forgets a cold topic. Its last version stays in the history.
func (t *memoryTiers) delete(name, cause string) bool {
	path, rel := filepath.Join(t.dir, coldDirName, name), memoryDirName+"/"+coldDirName+"/"+name
	content, err := os.ReadFile(path)
	if err == nil {
		err = os.Remove(path)
	}
	if err != nil {
		t.service.log.Warn("forget a memory topic", "super_agent", t.agentID, "file", rel, "err", err)
		return false
	}
	t.service.keepMemoryVersion(t.agentID, rel, string(content), cause)
	t.cold, _ = takeIndexLines(t.cold, name)
	t.moved = true
	t.service.log.Info("memory topic forgotten", "super_agent", t.agentID, "file", rel, "cause", cause)
	return true
}

// save writes the indexes that changed and reports whether anything moved.
func (t *memoryTiers) save() bool {
	if !t.moved {
		return false
	}
	for _, index := range []struct{ rel, was, now string }{
		{memoryDirName + "/" + memoryIndexFile, t.hotWas, t.hot},
		{memoryDirName + "/" + coldDirName + "/" + memoryIndexFile, t.coldWas, t.cold},
	} {
		if index.was == index.now {
			continue
		}
		path := filepath.Join(filepath.Dir(t.dir), filepath.FromSlash(index.rel))
		err := os.MkdirAll(filepath.Dir(path), 0o755)
		if err == nil {
			err = writeFileAtomic(path, []byte(index.now))
		}
		if err != nil {
			t.service.log.Warn("write a memory index", "super_agent", t.agentID, "file", index.rel, "err", err)
			continue
		}
		if index.was != "" {
			t.service.keepMemoryVersion(t.agentID, index.rel, index.was, "topics moved between memory/ and memory/cold/")
		}
	}
	return true
}

// takeIndexLines splits an index into the lines that link to a topic file
// and the rest.
func takeIndexLines(index, name string) (rest string, taken []string) {
	if index == "" {
		return "", nil
	}
	links := []string{"](" + name + ")", "](./" + name + ")"}
	lines := strings.Split(index, "\n")
	kept := lines[:0:0]
	for _, line := range lines {
		if strings.Contains(line, links[0]) || strings.Contains(line, links[1]) {
			taken = append(taken, strings.TrimRight(line, " \t\r"))
			continue
		}
		kept = append(kept, line)
	}
	if len(taken) == 0 {
		return index, nil
	}
	return strings.Join(kept, "\n"), taken
}

// addIndexLines appends lines to an index, starting it when it is empty.
func addIndexLines(index string, lines []string, starter string) string {
	if strings.TrimSpace(index) == "" {
		index = starter
	}
	return strings.TrimRight(index, "\n") + "\n" + strings.Join(lines, "\n") + "\n"
}

// topicTitle is a topic's first heading, or its file name without ".md".
func topicTitle(content, name string) string {
	for _, line := range strings.Split(content, "\n") {
		if title, ok := strings.CutPrefix(strings.TrimSpace(line), "# "); ok && strings.TrimSpace(title) != "" {
			return oneLine(title, 80)
		}
	}
	return strings.TrimSuffix(name, filepath.Ext(name))
}

// coldMemoryNote tells the brain, below the index, how many topics are cold.
func (s *Service) coldMemoryNote(agentID string) string {
	_, cold := s.topicFiles(agentID)
	if len(cold) == 0 {
		return ""
	}
	return fmt.Sprintf("(%d more in %s/%s/, unused for a while and not shown; their index is %s/%s/%s. Opening one brings it back.)",
		len(cold), memoryDirName, coldDirName, memoryDirName, coldDirName, memoryIndexFile)
}

// MemoryTopic is one topic of an agent's memory and how it has been used.
type MemoryTopic struct {
	// File is the path under the agent's home: memory/<name> or
	// memory/cold/<name>.
	File string `json:"file"`
	// Line is the topic's line in its index, empty when it has none.
	Line string `json:"line,omitempty"`
	Cold bool   `json:"cold"`
	// Kept says the index line holds #keep, so the topic never goes cold.
	Kept  bool  `json:"kept,omitempty"`
	Bytes int64 `json:"bytes"`
	// UsedAt is when the brain last opened or changed it, or when AgentMux
	// first saw it.
	UsedAt    *time.Time `json:"used_at,omitempty"`
	Reads     int        `json:"reads"`
	ColdSince *time.Time `json:"cold_since,omitempty"`
	// CoolsAt is the earliest a hot topic goes cold if it stays unused, and
	// DeletedAt the earliest a cold one is deleted; either waits longer
	// while the agent has little work. Both are empty when that will not
	// happen as things stand.
	CoolsAt   *time.Time `json:"cools_at,omitempty"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
}

// MemoryTiers is an agent's memory by tier, for the Console.
type MemoryTiers struct {
	Topics []MemoryTopic `json:"topics"`
	// Forgetting says whether topics go cold now; Reason says why not.
	Forgetting      bool   `json:"forgetting"`
	Reason          string `json:"reason,omitempty"`
	CoolAfterDays   int    `json:"cool_after_days"`
	DeleteAfterDays int    `json:"delete_after_days"`
}

// MemoryTopics lists an agent's topics, hot ones first, each tier by name.
func (s *Service) MemoryTopics(ctx context.Context, agentID string) (MemoryTiers, error) {
	agent, err := s.store.GetSuperAgent(ctx, agentID)
	if err != nil {
		return MemoryTiers{}, err
	}
	if agent == nil {
		return MemoryTiers{}, ErrNotFound
	}
	home, err := s.homeDir(agentID)
	if err != nil {
		return MemoryTiers{}, err
	}
	now := s.now().UTC()
	enabled, coolAfter, deleteAfter := forgettingPace(*agent)
	out := MemoryTiers{Topics: []MemoryTopic{}, CoolAfterDays: int(coolAfter.Hours() / 24), DeleteAfterDays: int(deleteAfter.Hours() / 24)}

	tracker := &s.memoryUse
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	use := s.memoryUseOf(agentID)
	switch {
	case !enabled:
		out.Reason = "turned off for this agent"
	case !tracker.watching:
		out.Reason = "observability is off on this machine, so AgentMux cannot see which topics the agent opens"
	case use.ToolsSeen.IsZero() || now.Sub(use.ToolsSeen) >= coolAfter:
		out.Reason = "no tool call of the agent's brain has been seen lately, so AgentMux cannot tell which topics it opens"
	default:
		out.Forgetting = true
	}

	dir := filepath.Join(home, memoryDirName)
	hot, cold := s.topicFiles(agentID)
	sort.Strings(hot)
	sort.Strings(cold)
	hotIndex, _ := os.ReadFile(filepath.Join(dir, memoryIndexFile))
	coldIndex, _ := os.ReadFile(filepath.Join(dir, coldDirName, memoryIndexFile))
	add := func(name string, isCold bool) {
		topic := MemoryTopic{File: memoryDirName + "/" + name, Cold: isCold}
		index, path := string(hotIndex), filepath.Join(dir, name)
		if isCold {
			topic.File = memoryDirName + "/" + coldDirName + "/" + name
			index, path = string(coldIndex), filepath.Join(dir, coldDirName, name)
		}
		if info, err := os.Stat(path); err == nil {
			topic.Bytes = info.Size()
		}
		if _, lines := takeIndexLines(index, name); len(lines) > 0 {
			topic.Line = strings.Join(lines, "\n")
			topic.Kept = !isCold && strings.Contains(strings.ToLower(topic.Line), memoryKeepMark)
		}
		if known := use.Topics[name]; known != nil {
			used := known.Used
			topic.UsedAt, topic.Reads = &used, known.Reads
			switch {
			case !isCold && out.Forgetting && !topic.Kept:
				at := used.Add(coolAfter)
				topic.CoolsAt = &at
			case isCold && !known.ColdSince.IsZero():
				since := known.ColdSince
				topic.ColdSince = &since
				if out.Forgetting && deleteAfter > 0 && !known.Recalled {
					at := since.Add(deleteAfter)
					if later := used.Add(deleteAfter); later.After(at) {
						at = later
					}
					topic.DeletedAt = &at
				}
			}
		}
		out.Topics = append(out.Topics, topic)
	}
	isHot := map[string]bool{}
	for _, name := range hot {
		isHot[name] = true
		add(name, false)
	}
	for _, name := range cold {
		if !isHot[name] {
			add(name, true)
		}
	}
	return out, nil
}

// MoveMemoryTopic brings a cold topic back at a person's request, or sends a
// hot one to cold storage, without waiting for the brain's next turn.
func (s *Service) MoveMemoryTopic(ctx context.Context, agentID, file string, toCold bool, by string) error {
	if err := s.knownAgent(ctx, agentID); err != nil {
		return err
	}
	path, err := memoryPath(file)
	if err != nil {
		return err
	}
	name, isCold, ok := topicOfPath(path)
	if !ok {
		return fmt.Errorf("%q is not a memory topic", file)
	}
	if isCold == toCold {
		return nil
	}
	home, err := s.homeDir(agentID)
	if err != nil {
		return err
	}
	now := s.now().UTC()
	guard := &s.memory
	guard.mu.Lock()
	defer guard.mu.Unlock()
	tracker := &s.memoryUse
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	tiers := &memoryTiers{service: s, agentID: agentID, dir: filepath.Join(home, memoryDirName)}
	tiers.load()
	if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(path))); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNotFound
		}
		return err
	}
	if _, err := os.Stat(filepath.Join(tiers.dir, name)); err == nil && !toCold {
		return fmt.Errorf("memory/%s already exists; rename or delete one of the two first", name)
	}
	cause := "brought back by " + firstNonEmpty(by, "a person")
	if toCold {
		cause = "sent to cold storage by " + firstNonEmpty(by, "a person")
	}
	if !tiers.move(name, toCold, cause) {
		return fmt.Errorf("could not move %s", path)
	}
	tiers.save()
	use := s.memoryUseOf(agentID)
	topic := use.adopt(name, now, toCold)
	// A topic a person brought back gets a full period before it can go
	// cold again; one they sent away stays until the brain opens it.
	topic.Used, topic.WorkDay, topic.Recalled = now, use.WorkDays, false
	if toCold {
		topic.ColdSince = now
	}
	s.saveMemoryUse(agentID, use)
	// The move is AgentMux's, not a turn's: the next turn starts from it.
	if guard.baseline != nil {
		if _, known := guard.baseline[agentID]; known {
			guard.baseline[agentID] = s.memoryFiles(agentID)
		}
	}
	return nil
}
