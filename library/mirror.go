package library

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// A machine that follows a hub keeps what it mirrored in hub-sync.json, in
// the library's directory. While that file says it follows, the library is
// the hub's: this machine's routes refuse to change it, and the next mirror
// would undo a change made by hand.
//
// What a mirror does to each part:
//
//   - AGENTS.md and memory/ become the hub's, file for file. What this
//     machine held before its first mirror is kept once, in before-hub/.
//   - A skill the hub shares is installed, and replaced when the hub's
//     changes. A skill this machine got from the hub and the hub no longer
//     shares is removed.
//   - An MCP server the hub shares is registered without credentials: its
//     environment's values, and whether it is on, are this machine's own
//     and survive every mirror.
//   - A skill or server this machine already had under the same name, with
//     other content, is left as it is and reported as a conflict: the hub
//     never overwrites what it did not put there.
const (
	syncStateFile = "hub-sync.json"
	backupDir     = "before-hub"
)

// SyncState is what a machine remembers of the hub's library.
type SyncState struct {
	// Following says this machine's library is its hub's.
	Following bool `json:"following"`
	// Digest names the bundle last mirrored.
	Digest   string    `json:"digest,omitempty"`
	SyncedAt time.Time `json:"synced_at,omitzero"`
	// Skills and MCPServers are what this machine got from the hub: a
	// skill's name with the digest it had, and servers' names.
	Skills     map[string]string `json:"skills,omitempty"`
	MCPServers []string          `json:"mcp_servers,omitempty"`
	// Conflicts are the hub's skills and servers this machine did not take,
	// and why. NeedsCredentials are the servers whose environment variables
	// this machine has not set, with the variables' names.
	Conflicts        []string            `json:"conflicts,omitempty"`
	NeedsCredentials map[string][]string `json:"needs_credentials,omitempty"`
	// Skipped is what the hub holds and does not share, as it said.
	Skipped []string `json:"skipped,omitempty"`
}

func (l *Library) syncStatePath() string { return filepath.Join(l.dir, syncStateFile) }

// SyncState reads what this machine remembers of its hub's library. A
// machine that never mirrored one has the zero state.
func (l *Library) SyncState() SyncState {
	var state SyncState
	data, err := os.ReadFile(l.syncStatePath())
	if err != nil {
		return state
	}
	if json.Unmarshal(data, &state) != nil {
		return SyncState{}
	}
	return state
}

func (l *Library) writeSyncState(state SyncState) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(l.syncStatePath(), append(data, '\n'))
}

// Following reports whether this machine's library is its hub's, so it may
// not be changed here.
func (l *Library) Following() bool { return l.SyncState().Following }

// ErrFollowing is returned by a change to a library that follows a hub.
var ErrFollowing = errors.New("this machine's shared library follows its hub: change it on the hub, and it arrives here within minutes")

// Unfollow makes the library this machine's own again, as it stands: what it
// mirrored stays, and can be changed here. A machine that leaves its hub, or
// becomes the hub, calls it.
func (l *Library) Unfollow() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	state := l.SyncState()
	if !state.Following {
		return nil
	}
	state.Following = false
	return l.writeSyncState(state)
}

// skillRemover is a skill library that can remove a skill.
type skillRemover interface {
	Uninstall(ctx context.Context, name string) error
}

// Mirror makes this machine's library match the hub's bundle. fetchSkill
// returns one skill's files, as the hub's SkillFiles gave them; it is asked
// only for skills this machine lacks or holds in another version. A skill or
// server that cannot be mirrored is reported in the state and does not stop
// the rest.
func (l *Library) Mirror(ctx context.Context, bundle Bundle, fetchSkill func(ctx context.Context, name string) (map[string]string, error)) (SyncState, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	defer l.changed()
	previous := l.SyncState()
	if !previous.Following {
		if err := l.backupOwn(); err != nil {
			return previous, fmt.Errorf("keep this machine's own library aside: %w", err)
		}
	}
	state := SyncState{
		Following: true, Digest: bundle.Digest(), SyncedAt: time.Now().UTC(),
		Skills: map[string]string{}, NeedsCredentials: map[string][]string{}, Skipped: bundle.Skipped,
	}
	// Following is recorded before anything is replaced, so a mirror that
	// stops halfway is finished by the next one instead of backed up as this
	// machine's own.
	started := previous
	started.Following = true
	if err := l.writeSyncState(started); err != nil {
		return previous, err
	}
	if err := l.mirrorDocuments(bundle); err != nil {
		return previous, err
	}
	if err := l.mirrorSkills(ctx, bundle, previous, &state, fetchSkill); err != nil {
		return previous, err
	}
	if err := l.mirrorServers(ctx, bundle, previous, &state); err != nil {
		return previous, err
	}
	sort.Strings(state.Conflicts)
	sort.Strings(state.MCPServers)
	if len(state.NeedsCredentials) == 0 {
		state.NeedsCredentials = nil
	}
	return state, l.writeSyncState(state)
}

// backupOwn keeps this machine's own AGENTS.md and memory aside, once, before
// the hub's replace them.
func (l *Library) backupOwn() error {
	backup := filepath.Join(l.dir, backupDir)
	if _, err := os.Stat(backup); err == nil {
		return nil
	}
	instructions, _ := os.ReadFile(l.InstructionsPath())
	entries, _ := os.ReadDir(filepath.Join(l.dir, memoryDir))
	var topics []string
	for _, entry := range entries {
		if !entry.IsDir() && validTopicFile(entry.Name()) == nil {
			topics = append(topics, entry.Name())
		}
	}
	if strings.TrimSpace(string(instructions)) != "" {
		if err := writeAtomic(filepath.Join(backup, instructionsFile), instructions); err != nil {
			return err
		}
	}
	if len(topics) == 0 {
		return nil
	}
	for _, name := range append(topics, memoryIndexFile) {
		data, err := os.ReadFile(l.memoryPath(name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := writeAtomic(filepath.Join(backup, memoryDir, name), data); err != nil {
			return err
		}
	}
	return nil
}

// mirrorDocuments makes AGENTS.md and memory/ the hub's, file for file.
func (l *Library) mirrorDocuments(bundle Bundle) error {
	if current, _ := l.Instructions(); current != bundle.Instructions {
		if len(bundle.Instructions) > MaxInstructionsBytes {
			return fmt.Errorf("the hub's AGENTS.md is larger than %d KB", MaxInstructionsBytes>>10)
		}
		if err := writeAtomic(l.InstructionsPath(), []byte(bundle.Instructions)); err != nil {
			return err
		}
	}
	index := strings.TrimRight(memoryIndexStarter, "\n")
	wanted := map[string]bool{}
	for _, topic := range bundle.Topics {
		if validTopicFile(topic.File) != nil || len(topic.Raw) > MaxTopicBytes+512 {
			continue
		}
		wanted[topic.File] = true
		if current, err := os.ReadFile(l.memoryPath(topic.File)); err != nil || string(current) != topic.Raw {
			if err := writeAtomic(l.memoryPath(topic.File), []byte(topic.Raw)); err != nil {
				return err
			}
		}
		line := "- [" + strings.NewReplacer("[", "(", "]", ")").Replace(oneLine(topic.Title)) + "](" + topic.File + ")"
		if description := oneLine(topic.Description); description != "" {
			line += " — " + description
		}
		index += "\n" + line
	}
	entries, _ := os.ReadDir(filepath.Join(l.dir, memoryDir))
	for _, entry := range entries {
		if !entry.IsDir() && validTopicFile(entry.Name()) == nil && !wanted[entry.Name()] {
			if err := os.Remove(l.memoryPath(entry.Name())); err != nil {
				return err
			}
		}
	}
	if len(wanted) == 0 && len(entries) == 0 {
		return nil
	}
	if current, err := os.ReadFile(l.memoryPath(memoryIndexFile)); err != nil || string(current) != index+"\n" {
		return writeAtomic(l.memoryPath(memoryIndexFile), []byte(index+"\n"))
	}
	return nil
}

func (l *Library) mirrorSkills(ctx context.Context, bundle Bundle, previous SyncState, state *SyncState, fetchSkill func(context.Context, string) (map[string]string, error)) error {
	if l.skills == nil {
		if len(bundle.Skills) > 0 {
			state.Conflicts = append(state.Conflicts, "skills: this machine has no skill library")
		}
		return nil
	}
	installed, err := l.skills.List(ctx)
	if err != nil {
		return fmt.Errorf("list the skill library: %w", err)
	}
	have := map[string]string{}
	for _, skill := range installed {
		if sum, _, err := skillDigest(filepath.Dir(skill.Path)); err == nil {
			have[skill.Name] = sum
		} else {
			have[skill.Name] = "unreadable"
		}
	}
	shared := map[string]bool{}
	for _, skill := range bundle.Skills {
		shared[skill.Name] = true
		_, fromHub := previous.Skills[skill.Name]
		local, exists := have[skill.Name]
		switch {
		case !validSkillName(skill.Name):
			state.Conflicts = append(state.Conflicts, fmt.Sprintf("skill %s: its name is not a plain folder name", skill.Name))
			continue
		case exists && local == skill.Digest:
			state.Skills[skill.Name] = skill.Digest
			continue
		case exists && !fromHub:
			state.Conflicts = append(state.Conflicts, fmt.Sprintf("skill %s: this machine has its own skill of that name; remove it here to take the hub's", skill.Name))
			continue
		}
		if err := l.installShared(ctx, skill, fetchSkill); err != nil {
			state.Conflicts = append(state.Conflicts, fmt.Sprintf("skill %s: %v", skill.Name, err))
			if fromHub {
				state.Skills[skill.Name] = previous.Skills[skill.Name]
			}
			continue
		}
		state.Skills[skill.Name] = skill.Digest
	}
	remover, _ := l.skills.(skillRemover)
	for name := range previous.Skills {
		if shared[name] {
			continue
		}
		if _, exists := have[name]; !exists || remover == nil {
			continue
		}
		if err := remover.Uninstall(ctx, name); err != nil && !errors.Is(err, os.ErrNotExist) {
			state.Conflicts = append(state.Conflicts, fmt.Sprintf("skill %s: the hub no longer shares it, and it could not be removed: %v", name, err))
			state.Skills[name] = previous.Skills[name]
		}
	}
	return nil
}

// installShared fetches one of the hub's skills, checks it is the version
// the bundle names and installs it over what this machine has.
func (l *Library) installShared(ctx context.Context, skill BundleSkill, fetchSkill func(context.Context, string) (map[string]string, error)) error {
	files, err := fetchSkill(ctx, skill.Name)
	if err != nil {
		return fmt.Errorf("fetch it from the hub: %w", err)
	}
	staging, err := os.MkdirTemp("", "agentmux-skill-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	root := filepath.Join(staging, skill.Name)
	for relative, encoded := range files {
		clean := filepath.Clean(filepath.FromSlash(relative))
		if clean == "." || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("it holds an unsafe path %q", relative)
		}
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return err
		}
		path := filepath.Join(root, clean)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return err
		}
	}
	sum, _, err := skillDigest(root)
	if err != nil {
		return err
	}
	if sum != skill.Digest {
		// The hub's skill changed between its bundle and its files; the
		// next mirror gets a bundle that names the new one.
		return errors.New("it changed on the hub while it was fetched; the next sync takes it")
	}
	installed, err := l.skills.Install(ctx, root)
	if err != nil {
		return err
	}
	if installed.Name != skill.Name {
		return fmt.Errorf("its SKILL.md names it %q", installed.Name)
	}
	return nil
}

func (l *Library) mirrorServers(ctx context.Context, bundle Bundle, previous SyncState, state *SyncState) error {
	if l.mcp == nil {
		if len(bundle.MCPServers) > 0 {
			state.Conflicts = append(state.Conflicts, "MCP servers: this machine has no MCP registry")
		}
		return nil
	}
	registered, err := l.mcp.List(ctx)
	if err != nil {
		return fmt.Errorf("list the MCP registry: %w", err)
	}
	shared := map[string]bool{}
	for _, server := range bundle.MCPServers {
		shared[server.Name] = true
		fromHub := slices.Contains(previous.MCPServers, server.Name)
		index := slices.IndexFunc(registered, func(local core.MCPServer) bool { return strings.EqualFold(local.Name, server.Name) })
		if index < 0 {
			// New here: on at once when it needs no credentials, otherwise
			// off until this machine's operator has set them.
			definition := server.server(nil, len(server.EnvKeys) == 0)
			if err := l.mcp.Upsert(ctx, &definition); err != nil {
				state.Conflicts = append(state.Conflicts, fmt.Sprintf("MCP server %s: %v", server.Name, err))
				continue
			}
			state.MCPServers = append(state.MCPServers, server.Name)
			if len(server.EnvKeys) > 0 {
				state.NeedsCredentials[server.Name] = server.EnvKeys
			}
			continue
		}
		local := registered[index]
		wanted := server.server(local.Env, local.Enabled)
		wanted.Name = local.Name
		if !sameServer(local, wanted) {
			if !fromHub {
				state.Conflicts = append(state.Conflicts, fmt.Sprintf("MCP server %s: this machine has its own server of that name; remove it here to take the hub's", server.Name))
				continue
			}
			if err := l.mcp.Upsert(ctx, &wanted); err != nil {
				state.Conflicts = append(state.Conflicts, fmt.Sprintf("MCP server %s: %v", server.Name, err))
				continue
			}
		}
		state.MCPServers = append(state.MCPServers, server.Name)
		var missing []string
		for _, key := range server.EnvKeys {
			if strings.TrimSpace(local.Env[key]) == "" {
				missing = append(missing, key)
			}
		}
		if len(missing) > 0 {
			state.NeedsCredentials[server.Name] = missing
		}
	}
	for _, name := range previous.MCPServers {
		if shared[name] {
			continue
		}
		if err := l.mcp.Delete(ctx, name); err != nil {
			state.Conflicts = append(state.Conflicts, fmt.Sprintf("MCP server %s: the hub no longer shares it, and it could not be removed: %v", name, err))
			state.MCPServers = append(state.MCPServers, name)
		}
	}
	return nil
}
