package checkpoint

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// SweepResult is what a sweep removed.
type SweepResult struct {
	Repositories int `json:"repositories"`
	Deleted      int `json:"deleted"`
}

// knownConversation is what the sweep needs of a stored conversation.
type knownConversation struct {
	ended   time.Time
	workDir string
}

// Sweep removes checkpoints nobody can use any more, in every repository
// known to hold some:
//   - those whose checkout is gone (a removed worktree);
//   - those of a conversation this AgentMux's database no longer has, or
//     that ended longer ago than the grace period. Only checkpoints this
//     database wrote are judged this way;
//   - past the per-conversation cap, the oldest.
func (s *Service) Sweep(ctx context.Context) (SweepResult, error) {
	var result SweepResult
	known := map[string]knownConversation{}
	listed := false
	if s.conversations != nil {
		if list, err := s.conversations.ListConversations(ctx, "", true); err == nil {
			listed = true
			for _, c := range list {
				known[c.ID] = knownConversation{ended: c.EndedAt, workDir: c.WorkDir}
			}
		} else {
			s.log.Warn("sweep checkpoints: list conversations", "err", err)
		}
	}
	repos := map[string]repo{}
	for _, common := range s.registry.load() {
		if r, err := openCommon(ctx, common); err == nil {
			repos[r.common] = r
		} else {
			s.registry.forget(common)
		}
	}
	dirs := map[string]bool{}
	for _, c := range known {
		if c.workDir == "" || dirs[c.workDir] {
			continue
		}
		dirs[c.workDir] = true
		if r, err := openRepo(ctx, c.workDir); err == nil {
			repos[r.common] = r
		}
	}
	store := ""
	if listed {
		store = s.storeID(ctx)
	}
	commons := make([]string, 0, len(repos))
	for common := range repos {
		commons = append(commons, common)
	}
	sort.Strings(commons)
	var errs []error
	for _, common := range commons {
		r := repos[common]
		result.Repositories++
		deleted, remaining, err := s.sweepRepo(ctx, r, known, listed, store)
		result.Deleted += deleted
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if remaining == 0 {
			s.registry.forget(r.common)
		}
	}
	return result, errors.Join(errs...)
}

func (s *Service) sweepRepo(ctx context.Context, r repo, known map[string]knownConversation, listed bool, store string) (int, int, error) {
	unlock := s.lock(r)
	defer unlock()
	all, err := r.listRefs(ctx, RefPrefix)
	if err != nil {
		return 0, 0, err
	}
	checkouts := map[string]bool{}
	alive := func(top string) bool {
		if ok, seen := checkouts[top]; seen {
			return ok
		}
		other, err := openRepo(ctx, top)
		ok := err == nil && other.common == r.common && other.top == top
		if err != nil && !errors.Is(err, ErrWorkDirGone) && !errors.Is(err, ErrNotRepository) {
			ok = true // cannot tell now: keep it
		}
		checkouts[top] = ok
		return ok
	}
	cutoff := s.now().Add(-s.endedGrace)
	gone := func(id string) bool {
		c, ok := known[id]
		return !ok || (!c.ended.IsZero() && c.ended.Before(cutoff))
	}
	var drop []Checkpoint
	perConversation := map[string][]Checkpoint{}
	for _, c := range all {
		switch {
		case c.Worktree == "" || !alive(c.Worktree):
			drop = append(drop, c)
		case listed && store != "" && c.store == store && gone(c.ConversationID):
			drop = append(drop, c)
		default:
			perConversation[c.ConversationID] = append(perConversation[c.ConversationID], c)
		}
	}
	remaining := 0
	for _, list := range perConversation {
		if over := len(list) - s.maxPerConversation; over > 0 {
			drop = append(drop, list[:over]...) // oldest first (listRefs)
			list = list[over:]
		}
		remaining += len(list)
	}
	if err := r.deleteRefs(ctx, drop); err != nil {
		return 0, remaining + len(drop), err
	}
	return len(drop), remaining, nil
}

// openCommon opens a repository by its shared git directory: through the
// checkout it belongs to for a .git directory, or the git directory itself
// for a bare repository.
func openCommon(ctx context.Context, common string) (repo, error) {
	if info, err := os.Stat(common); err != nil || !info.IsDir() {
		return repo{}, ErrWorkDirGone
	}
	if filepath.Base(common) == ".git" {
		if r, err := openRepo(ctx, filepath.Dir(common)); err == nil && r.common == common {
			return r, nil
		}
	}
	out, err := gitCmd{dir: common}.output(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || filepath.Clean(out) != common {
		return repo{}, ErrNotRepository
	}
	// No checkout: the refs and objects are reachable from the git
	// directory, which is all a sweep needs.
	return repo{top: common, common: common}, nil
}

// registry is the list of repositories holding checkpoints, kept in a file
// so a sweep still finds a repository after the worktree it was reached
// through has been removed. Losing it only means stale refs stay longer.
type registry struct {
	path string
	mu   sync.Mutex
	set  map[string]bool
	read bool
}

type registryFile struct {
	Repositories []string `json:"repositories"`
}

func (g *registry) loadLocked() {
	if g.read {
		return
	}
	g.read, g.set = true, map[string]bool{}
	if g.path == "" {
		return
	}
	data, err := os.ReadFile(g.path)
	if err != nil {
		return
	}
	var file registryFile
	if json.Unmarshal(data, &file) == nil {
		for _, repo := range file.Repositories {
			g.set[repo] = true
		}
	}
}

func (g *registry) load() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.loadLocked()
	out := make([]string, 0, len(g.set))
	for repo := range g.set {
		out = append(out, repo)
	}
	sort.Strings(out)
	return out
}

func (g *registry) update(common string, present bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.loadLocked()
	if g.set[common] == present {
		return
	}
	if present {
		g.set[common] = true
	} else {
		delete(g.set, common)
	}
	if g.path == "" {
		return
	}
	file := registryFile{Repositories: []string{}}
	for repo := range g.set {
		file.Repositories = append(file.Repositories, repo)
	}
	sort.Strings(file.Repositories)
	data, _ := json.MarshalIndent(file, "", "  ")
	if err := os.MkdirAll(filepath.Dir(g.path), 0o700); err != nil {
		return
	}
	tmp := g.path + ".tmp"
	if os.WriteFile(tmp, append(data, '\n'), 0o600) == nil {
		_ = os.Rename(tmp, g.path)
	}
}

func (g *registry) forget(common string) { g.update(common, false) }

// remember notes that r holds checkpoints.
func (s *Service) remember(r repo) { s.registry.update(r.common, true) }

// DefaultRegistryPath is where the daemon keeps its registry: beside the
// per-user config.
func DefaultRegistryPath() string {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		return ""
	}
	return filepath.Join(dir, "agentmux", "checkpoints", "repositories.json")
}
