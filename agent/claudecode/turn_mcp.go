package claudecode

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"github.com/wangning19940904/AgentMux/core"
)

// turnMCPArgs gives one claude process the MCP servers its turn adds to the
// Agent's own (core.WithTurnMCPDefinitions): a --mcp-config file that only
// this user can read, since a definition may carry credentials in its
// environment and a command line is visible to others. Claude loads it beside
// the project's and the user's servers. cleanup removes the file once the
// process has ended; it is never nil.
func turnMCPArgs(ctx context.Context) (args []string, cleanup func(), err error) {
	cleanup = func() {}
	data := turnMCPConfig(core.TurnMCPDefinitionsFrom(ctx))
	if data == nil {
		return nil, cleanup, nil
	}
	file, err := os.CreateTemp("", "agentmux-turn-mcp-*.json")
	if err != nil {
		return nil, cleanup, err
	}
	cleanup = func() { _ = os.Remove(file.Name()) }
	if _, err := file.Write(data); err != nil {
		file.Close()
		cleanup()
		return nil, func() {}, err
	}
	if err := file.Close(); err != nil {
		cleanup()
		return nil, func() {}, err
	}
	// --mcp-config takes several values, so it goes first: the flags after it
	// end its list, and the prompt, which is last, is never read as a file.
	return []string{"--mcp-config", file.Name()}, cleanup, nil
}

// turnMCPConfig renders definitions as Claude Code's MCP configuration, or
// nil when none can be rendered.
func turnMCPConfig(definitions []core.MCPServer) []byte {
	servers := map[string]map[string]any{}
	for _, definition := range definitions {
		name := strings.TrimSpace(definition.Name)
		entry := map[string]any{}
		switch transport := strings.ToLower(strings.TrimSpace(definition.Transport)); transport {
		case "", "stdio":
			if strings.TrimSpace(definition.Command) == "" {
				continue
			}
			entry["command"] = definition.Command
			if len(definition.Args) > 0 {
				entry["args"] = definition.Args
			}
			if len(definition.Env) > 0 {
				entry["env"] = definition.Env
			}
		case "http", "sse":
			if strings.TrimSpace(definition.URL) == "" {
				continue
			}
			entry["type"], entry["url"] = transport, definition.URL
			if variable := strings.TrimSpace(definition.BearerTokenEnv); variable != "" {
				entry["headers"] = map[string]string{"Authorization": "Bearer ${" + variable + ":-}"}
			}
		default:
			continue
		}
		servers[name] = entry
	}
	if len(servers) == 0 {
		return nil
	}
	data, _ := json.Marshal(map[string]any{"mcpServers": servers})
	return data
}
