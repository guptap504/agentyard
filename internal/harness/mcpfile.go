package harness

import (
	"encoding/json"
	"sort"
)

// ParseMCPServers reads the common MCP config shape,
// {"mcpServers": {name: {"command": …, "args": […], "env": {…}}}}, in
// name order. A server with no command is a remote one: its URL is the
// first of urlKeys it sets. A file with no mcpServers has no servers.
func ParseMCPServers(b []byte, urlKeys ...string) ([]MCPServer, error) {
	var f struct {
		Servers map[string]map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	var out []MCPServer
	for name, raw := range f.Servers {
		srv := MCPServer{Name: name}
		var cmd string
		if json.Unmarshal(raw["command"], &cmd) == nil && cmd != "" {
			var args []string
			_ = json.Unmarshal(raw["args"], &args) // no args, or not a list: the command alone
			srv.Command = append([]string{cmd}, args...)
			_ = json.Unmarshal(raw["env"], &srv.Env)
		} else {
			for _, k := range urlKeys {
				if json.Unmarshal(raw[k], &srv.URL) == nil && srv.URL != "" {
					break
				}
			}
		}
		out = append(out, srv)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
