package spec

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/atomicfile"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/detect"
	"github.com/guptap504/agentyard/internal/harness"
)

// nodeCommands are the commands that run on Node: an MCP server started
// with one needs Node in the template.
var nodeCommands = map[string]bool{"npx": true, "npm": true, "node": true}

// NeedsNode reports whether an MCP server's command runs on Node (npx,
// npm exec, node), by its program's base name.
func NeedsNode(command []string) bool {
	if len(command) == 0 {
		return false
	}
	prog := path.Base(filepath.ToSlash(command[0]))
	prog = strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(prog), ".cmd"), ".exe")
	return nodeCommands[prog]
}

// nodeServer is an MCP server that starts with a Node command, and where
// it's listed.
type nodeServer struct {
	name, file string // file: "" for the spec's own
	src        Source
	prog       string
}

// NPMRegistry is where npx fetches an MCP server's package at start.
const NPMRegistry = "registry.npmjs.org"

// resolveNode adds the node layer (node@ the version agentyard pins by
// default, Toolchain.NodeLayer) when an MCP server starts with npx (or
// npm, node) and nothing else gives the agent Node: no node layer of the
// spec's, no mcp_packages (whose install brings Node). It looks at the
// spec's MCP servers and at the project's own MCP files its harness reads
// (harness.Context.ProjectMCP), so the agent follows the repo's file. It
// also warns when npx would have no registry to fetch from. An agent with
// no isolation uses the host's Node and network: nothing changes.
func (s *Spec) resolveNode() {
	if s.Isolation == config.IsolationNone {
		return
	}
	var found []nodeServer
	srcs := s.EntrySources["mcp"]
	for i, srv := range s.MCP {
		if NeedsNode(srv.Command) {
			src := FromMesh
			if i < len(srcs) {
				src = srcs[i]
			}
			found = append(found, nodeServer{name: srv.Name, src: src, prog: nodeProg(srv.Command)})
		}
	}
	found = append(found, s.projectNodeServers()...)
	if len(found) == 0 {
		return
	}
	if len(s.Toolchain.MCPPackages) == 0 && !containsStr(s.Egress, NPMRegistry) {
		for _, f := range found {
			if f.prog != "node" {
				s.Warnings = append(s.Warnings, fmt.Sprintf("MCP server %s: npx fetches packages from %s at start: add it to egress", f.name, NPMRegistry))
				break
			}
		}
	}
	for _, r := range s.Toolchain.Layers {
		if layerName(r) == "node" {
			return // the project picked its Node
		}
	}
	if len(s.Toolchain.MCPPackages) > 0 {
		return
	}
	f := found[0]
	what := "the MCP server " + f.name
	if f.file != "" {
		what += " (" + f.file + ")"
	}
	s.Toolchain.NodeLayer = "node@" + detect.NodeLatest[detect.NodeDefault]
	s.Toolchain.Node = what + " starts with " + f.prog
	if n := len(found) - 1; n == 1 {
		s.Toolchain.Node += ", and 1 more"
	} else if n > 1 {
		s.Toolchain.Node += fmt.Sprintf(", and %d more", n)
	}
	s.Sources["node"] = f.src
}

// projectNodeServers are the Node servers in the project's own MCP files
// that its harness reads. A file that can't be read or parsed is a
// warning (the harness won't load it either).
func (s *Spec) projectNodeServers() []nodeServer {
	if s.Kind != KindProject || !s.Local() || s.Path == "" {
		return nil
	}
	a, ok := harness.Get(s.Harness)
	if !ok {
		return nil
	}
	var out []nodeServer
	for _, f := range a.Context().ProjectMCP {
		b, err := atomicfile.ReadSmall(filepath.Join(s.Path, filepath.FromSlash(f.Rel)), 4<<20)
		if err != nil {
			if !os.IsNotExist(err) {
				s.Warnings = append(s.Warnings, fmt.Sprintf("couldn't read the project's %s: %v", f.Rel, err))
			}
			continue
		}
		servers, err := f.Parse(b)
		if err != nil {
			s.Warnings = append(s.Warnings, fmt.Sprintf("couldn't read the project's %s: %v", f.Rel, err))
			continue
		}
		for _, srv := range servers {
			if NeedsNode(srv.Command) {
				out = append(out, nodeServer{name: srv.Name, file: f.Rel, src: FromRepo, prog: nodeProg(srv.Command)})
			}
		}
	}
	return out
}

// nodeProg names how a server starts: its program, with npm's subcommand.
func nodeProg(argv []string) string {
	prog := strings.TrimSuffix(strings.TrimSuffix(path.Base(filepath.ToSlash(argv[0])), ".cmd"), ".exe")
	if prog == "npm" && len(argv) > 1 {
		return prog + " " + argv[1]
	}
	return prog
}
