package library

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/wangning19940904/AgentMux/core"
)

// One machine of a fleet keeps the library: the hub. Every machine linked to
// it mirrors what the hub holds and changes nothing itself, so there is one
// place to edit and no merge. A Bundle is what the hub gives a machine that
// asks; Mirror (mirror.go) makes a machine's library match it.
//
// Credentials stay on each machine. A bundle carries an MCP server's
// command, arguments and address, and the names of its environment
// variables, never their values; a server whose arguments look like they
// hold a credential is left out and named in Skipped.

const (
	maxBundleSkillBytes = 16 << 20
	maxBundleBytes      = 48 << 20
)

// Bundle is the hub's library as a linked machine mirrors it.
type Bundle struct {
	Instructions string         `json:"instructions"`
	Topics       []BundleTopic  `json:"topics"`
	Skills       []BundleSkill  `json:"skills"`
	MCPServers   []BundleServer `json:"mcp_servers"`
	// Skipped names what the hub holds and does not share, and why.
	Skipped []string `json:"skipped,omitempty"`
}

// BundleTopic is one shared memory file: its text as stored, and its line in
// the index.
type BundleTopic struct {
	File        string `json:"file"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Raw         string `json:"raw"`
}

// BundleSkill names a skill of the hub's skill library. Its files are asked
// for by name, only when Digest differs from what the machine has.
type BundleSkill struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Digest      string `json:"digest"`
}

// BundleServer is an MCP server of the hub's registry without its
// environment's values.
type BundleServer struct {
	Name           string   `json:"name"`
	Transport      string   `json:"transport"`
	Command        string   `json:"command,omitempty"`
	Args           []string `json:"args,omitempty"`
	URL            string   `json:"url,omitempty"`
	BearerTokenEnv string   `json:"bearer_token_env,omitempty"`
	// EnvKeys are the variables the server reads, which each machine sets
	// for itself.
	EnvKeys []string `json:"env_keys,omitempty"`
}

// builtInRegistry is a registry that can tell its own servers apart.
type builtInRegistry interface{ IsBuiltIn(name string) bool }

// Export reads this machine's library as a bundle for the machines that
// mirror it.
func (l *Library) Export(ctx context.Context) (Bundle, error) {
	bundle := Bundle{Topics: []BundleTopic{}, Skills: []BundleSkill{}, MCPServers: []BundleServer{}}
	instructions, err := l.Instructions()
	if err != nil {
		return bundle, err
	}
	bundle.Instructions = instructions
	topics, err := l.Topics()
	if err != nil {
		return bundle, err
	}
	for _, topic := range topics {
		raw, err := os.ReadFile(l.memoryPath(topic.File))
		if err != nil {
			continue
		}
		bundle.Topics = append(bundle.Topics, BundleTopic{File: topic.File, Title: topic.Title, Description: topic.Description, Raw: string(raw)})
	}
	if l.skills != nil {
		installed, err := l.skills.List(ctx)
		if err != nil {
			return bundle, fmt.Errorf("list the skill library: %w", err)
		}
		total := int64(0)
		for _, skill := range installed {
			if !skill.Enabled {
				continue
			}
			sum, size, err := skillDigest(filepath.Dir(skill.Path))
			switch {
			case err != nil:
				bundle.Skipped = append(bundle.Skipped, fmt.Sprintf("skill %s: %v", skill.Name, err))
			case !validSkillName(skill.Name):
				bundle.Skipped = append(bundle.Skipped, fmt.Sprintf("skill %s: its name is not a plain folder name", skill.Name))
			case total+size > maxBundleBytes:
				bundle.Skipped = append(bundle.Skipped, fmt.Sprintf("skill %s: the shared skills together are larger than %d MB", skill.Name, maxBundleBytes>>20))
			default:
				total += size
				bundle.Skills = append(bundle.Skills, BundleSkill{Name: skill.Name, Description: oneLine(skill.Description), Digest: sum})
			}
		}
	}
	if l.mcp != nil {
		servers, err := l.mcp.List(ctx)
		if err != nil {
			return bundle, fmt.Errorf("list the MCP registry: %w", err)
		}
		own, _ := l.mcp.(builtInRegistry)
		for _, server := range servers {
			if !server.Enabled || (own != nil && own.IsBuiltIn(server.Name)) {
				continue
			}
			if view := mcpView(server); argsMasked(view) || view.URL != server.URL {
				bundle.Skipped = append(bundle.Skipped, fmt.Sprintf("MCP server %s: its arguments or address look like they hold a credential; move it into an environment variable to share the server", server.Name))
				continue
			}
			shared := BundleServer{
				Name: server.Name, Transport: server.Transport, Command: server.Command, Args: server.Args,
				URL: server.URL, BearerTokenEnv: server.BearerTokenEnv,
			}
			for key := range server.Env {
				shared.EnvKeys = append(shared.EnvKeys, key)
			}
			sort.Strings(shared.EnvKeys)
			bundle.MCPServers = append(bundle.MCPServers, shared)
		}
	}
	sort.Slice(bundle.Skills, func(i, j int) bool { return bundle.Skills[i].Name < bundle.Skills[j].Name })
	sort.Slice(bundle.MCPServers, func(i, j int) bool { return bundle.MCPServers[i].Name < bundle.MCPServers[j].Name })
	sort.Strings(bundle.Skipped)
	return bundle, nil
}

func argsMasked(view *MCPView) bool {
	for _, arg := range view.Args {
		if strings.Contains(arg, masked) {
			return true
		}
	}
	return false
}

// Digest names a bundle's content, so two machines can tell whether they
// hold the same library.
func (b Bundle) Digest() string {
	b.Skipped = nil
	data, _ := json.Marshal(b)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// SkillFiles reads one enabled skill of this machine's skill library: each
// file's path in the skill's folder and its content, base64-encoded.
func (l *Library) SkillFiles(ctx context.Context, name string) (map[string]string, error) {
	if l.skills == nil {
		return nil, errors.New("the skill library is unavailable")
	}
	installed, err := l.skills.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, skill := range installed {
		if skill.Name != name || !skill.Enabled {
			continue
		}
		files := map[string]string{}
		err := walkSkill(filepath.Dir(skill.Path), func(relative string, data []byte) {
			files[relative] = base64.StdEncoding.EncodeToString(data)
		})
		return files, err
	}
	return nil, fmt.Errorf("skill %q: %w", name, os.ErrNotExist)
}

// skillDigest names the content of a skill's folder and gives its size.
func skillDigest(dir string) (string, int64, error) {
	hash := sha256.New()
	size := int64(0)
	err := walkSkill(dir, func(relative string, data []byte) {
		sum := sha256.Sum256(data)
		fmt.Fprintf(hash, "%s\x00%x\n", relative, sum)
		size += int64(len(data))
	})
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(hash.Sum(nil)), size, nil
}

// walkSkill visits a skill's files in path order. A folder holding a link or
// anything but files and folders is refused: a link would be followed on the
// machine that reads it and mean something else on the one that gets it.
func walkSkill(dir string, visit func(relative string, data []byte)) error {
	var paths []string
	total := int64(0)
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("it holds a link or a special file")
		}
		if total += info.Size(); total > maxBundleSkillBytes {
			return fmt.Errorf("it is larger than %d MB", maxBundleSkillBytes>>20)
		}
		paths = append(paths, path)
		return nil
	})
	if err != nil {
		return err
	}
	sort.Strings(paths)
	for _, path := range paths {
		relative, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		visit(filepath.ToSlash(relative), data)
	}
	return nil
}

// server turns a shared server back into a registry entry, with the
// environment and the on/off state this machine keeps for it.
func (b BundleServer) server(env map[string]string, enabled bool) core.MCPServer {
	return core.MCPServer{
		Name: b.Name, Transport: b.Transport, Command: b.Command, Args: b.Args, URL: b.URL,
		BearerTokenEnv: b.BearerTokenEnv, Env: env, Enabled: enabled,
	}
}
