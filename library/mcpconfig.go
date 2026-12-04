package library

import (
	"encoding/json"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/wangning19940904/AgentMux/core"
)

// servers reads the MCP servers a framework loads for every project.
func (s Scanner) servers(source source, home, root string) []Item {
	if source.mcp == nil {
		return nil
	}
	var items []Item
	seen := map[string]bool{}
	for _, file := range source.mcp(home, root) {
		data, err := os.ReadFile(file.path)
		if err != nil {
			continue
		}
		found := parseMCP(file.format, data)
		names := make([]string, 0, len(found))
		for name := range found {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			entry := found[name]
			if seen[name] {
				continue
			}
			seen[name] = true
			server := entry.server
			server.Name, server.Enabled = name, true
			item := Item{
				ID: itemID(source.kind, KindMCPServer, name), Framework: source.kind, Kind: KindMCPServer,
				Name: name, Path: file.path, State: StateNew, MCP: mcpView(server), server: &server,
			}
			var notes []string
			switch {
			case server.Transport == "stdio" && server.Command == "":
				item.Blocked = true
				notes = append(notes, "it names no command")
			case server.Transport != "stdio" && server.URL == "":
				item.Blocked = true
				notes = append(notes, "it names no URL")
			}
			if entry.headers {
				notes = append(notes, "its request headers are not carried over; give it a bearer token variable in the MCP registry if it needs one")
			}
			if entry.disabled {
				notes = append(notes, "it is turned off in "+source.name)
			}
			item.Note = strings.Join(notes, "; ")
			items = append(items, item)
		}
	}
	return items
}

// foundServer is one server of a framework's file, and what a core.MCPServer
// cannot say about it.
type foundServer struct {
	server   core.MCPServer
	headers  bool
	disabled bool
}

func parseMCP(format string, data []byte) map[string]foundServer {
	out := map[string]foundServer{}
	switch format {
	case mcpJSON:
		var file struct {
			MCPServers map[string]struct {
				Type     string            `json:"type"`
				Command  string            `json:"command"`
				Args     []string          `json:"args"`
				Env      map[string]string `json:"env"`
				URL      string            `json:"url"`
				HTTPURL  string            `json:"httpUrl"`
				Headers  map[string]any    `json:"headers"`
				Disabled bool              `json:"disabled"`
			} `json:"mcpServers"`
		}
		if json.Unmarshal(data, &file) != nil {
			return out
		}
		for name, entry := range file.MCPServers {
			server := core.MCPServer{Command: entry.Command, Args: entry.Args, Env: entry.Env, URL: entry.URL}
			server.Transport = transportOf(entry.Type, server.URL != "" || entry.HTTPURL != "")
			if entry.HTTPURL != "" {
				// Gemini CLI: "url" is an SSE endpoint, "httpUrl" streamable HTTP.
				server.URL, server.Transport = entry.HTTPURL, "http"
			} else if entry.Type == "" && entry.URL != "" && strings.HasSuffix(strings.TrimRight(entry.URL, "/"), "/sse") {
				server.Transport = "sse"
			}
			out[name] = foundServer{server: server, headers: len(entry.Headers) > 0, disabled: entry.Disabled}
		}
	case mcpCodexTOML:
		var file struct {
			MCPServers map[string]struct {
				Command        string            `toml:"command"`
				Args           []string          `toml:"args"`
				Env            map[string]string `toml:"env"`
				URL            string            `toml:"url"`
				BearerTokenEnv string            `toml:"bearer_token_env_var"`
				HTTPHeaders    map[string]string `toml:"http_headers"`
				EnvHTTPHeaders map[string]string `toml:"env_http_headers"`
				Enabled        *bool             `toml:"enabled"`
			} `toml:"mcp_servers"`
		}
		if _, err := toml.Decode(string(data), &file); err != nil {
			return out
		}
		for name, entry := range file.MCPServers {
			server := core.MCPServer{Command: entry.Command, Args: entry.Args, Env: entry.Env, URL: entry.URL, BearerTokenEnv: entry.BearerTokenEnv}
			server.Transport = transportOf("", server.URL != "")
			out[name] = foundServer{
				server: server, headers: len(entry.HTTPHeaders)+len(entry.EnvHTTPHeaders) > 0,
				disabled: entry.Enabled != nil && !*entry.Enabled,
			}
		}
	case mcpOpenCode:
		var file struct {
			MCP map[string]struct {
				Type        string            `json:"type"`
				Command     []string          `json:"command"`
				Environment map[string]string `json:"environment"`
				URL         string            `json:"url"`
				Headers     map[string]any    `json:"headers"`
				Enabled     *bool             `json:"enabled"`
			} `json:"mcp"`
		}
		if json.Unmarshal(data, &file) != nil {
			return out
		}
		for name, entry := range file.MCP {
			server := core.MCPServer{Env: entry.Environment, URL: entry.URL}
			if len(entry.Command) > 0 {
				server.Command, server.Args = entry.Command[0], entry.Command[1:]
			}
			server.Transport = transportOf("", entry.Type == "remote" || server.URL != "")
			out[name] = foundServer{server: server, headers: len(entry.Headers) > 0, disabled: entry.Enabled != nil && !*entry.Enabled}
		}
	}
	for name, entry := range out {
		if len(entry.server.Args) == 0 {
			entry.server.Args = nil
		}
		if len(entry.server.Env) == 0 {
			entry.server.Env = nil
		}
		out[name] = entry
	}
	return out
}

// transportOf maps a framework's own transport name to the registry's.
func transportOf(declared string, remote bool) string {
	switch strings.ToLower(strings.TrimSpace(declared)) {
	case "sse":
		return "sse"
	case "http", "streamable-http", "streamable_http", "streamablehttp":
		return "http"
	case "stdio":
		return "stdio"
	}
	if remote {
		return "http"
	}
	return "stdio"
}

var (
	secretFlag  = regexp.MustCompile(`(?i)(key|token|secret|password|passwd|credential|auth)`)
	secretValue = regexp.MustCompile(`^(sk-|ghp_|gho_|github_pat_|xox[abprs]-|AKIA|eyJ)[A-Za-z0-9_\-.]{8,}`)
)

const masked = "•••"

// mcpView is a server as a scan may show it. Environment values and headers
// never leave the process; an argument that follows or carries a flag named
// like a credential, or looks like a well-known token, is masked.
func mcpView(server core.MCPServer) *MCPView {
	view := &MCPView{Transport: server.Transport, Command: server.Command, URL: publicURL(server.URL)}
	hide := false
	for _, arg := range server.Args {
		switch {
		case hide:
			view.Args = append(view.Args, masked)
			hide = false
		case strings.HasPrefix(arg, "-") && strings.Contains(arg, "="):
			flag, value, _ := strings.Cut(arg, "=")
			if secretFlag.MatchString(flag) || secretValue.MatchString(value) {
				arg = flag + "=" + masked
			}
			view.Args = append(view.Args, arg)
		case strings.HasPrefix(arg, "-"):
			hide = secretFlag.MatchString(arg)
			view.Args = append(view.Args, arg)
		case secretValue.MatchString(arg):
			view.Args = append(view.Args, masked)
		case strings.Contains(arg, "://"):
			view.Args = append(view.Args, publicURL(arg))
		default:
			view.Args = append(view.Args, arg)
		}
	}
	for key := range server.Env {
		view.EnvKeys = append(view.EnvKeys, key)
	}
	sort.Strings(view.EnvKeys)
	if server.BearerTokenEnv != "" {
		view.EnvKeys = append(view.EnvKeys, server.BearerTokenEnv)
	}
	return view
}

// publicURL drops what a URL may carry a credential in: its user and query.
func publicURL(raw string) string {
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return raw
	}
	if parsed.User != nil || parsed.RawQuery != "" {
		parsed.User, parsed.RawQuery, parsed.Fragment = nil, "", ""
		return parsed.String() + " (" + masked + ")"
	}
	return raw
}
