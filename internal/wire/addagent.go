package wire

import (
	"errors"
	"fmt"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

// The kinds of agent agentyard_add_agent adds, as the app's Add does.
const (
	AddProject      = "project"      // in a folder
	AddScratch      = "scratch"      // with none, and it manages no other agent
	AddOrchestrator = "orchestrator" // with none, and it manages others
)

// AddAgentParams is agentyard_add_agent.
type AddAgentParams struct {
	Kind        string   `json:"kind,omitempty"` // default: a project with a Path, else a scratch agent
	Path        string   `json:"path,omitempty"`
	Name        string   `json:"name,omitempty"`
	Host        string   `json:"host,omitempty"`
	Description string   `json:"description,omitempty"`
	Harness     string   `json:"harness,omitempty"`
	Model       string   `json:"model,omitempty"`
	Isolation   string   `json:"isolation,omitempty"`
	Toolchains  []string `json:"toolchains,omitempty"`
	// Coordinates are the agents a new orchestrator manages.
	Coordinates []string `json:"coordinates,omitempty"`
	// Coordinate makes it one of the calling orchestrator's own (default
	// true; an orchestrator never is).
	Coordinate *bool  `json:"coordinate,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// Check fills in the kind, and says what doesn't go with it.
func (p *AddAgentParams) Check() error {
	p.Path = strings.TrimSpace(p.Path)
	if p.Kind == "" {
		p.Kind = AddScratch
		if p.Path != "" {
			p.Kind = AddProject
		} else if len(p.Coordinates) > 0 {
			p.Kind = AddOrchestrator
		}
	}
	switch p.Kind {
	case AddProject:
		if p.Path == "" {
			return errors.New("a project needs its folder: give path, or kind scratch for an agent with none")
		}
	case AddScratch, AddOrchestrator:
		switch {
		case p.Path != "":
			return fmt.Errorf("%s has no folder: leave path out, or use kind project", p.What())
		case p.Host != "":
			return fmt.Errorf("%s is added on this machine: only a project may be on another", p.What())
		case len(p.Toolchains) > 0:
			return fmt.Errorf("%s has no toolchains to set: it installs what it needs in its sandbox", p.What())
		case p.Isolation == harness.IsolationNone:
			return fmt.Errorf("%s needs a sandbox: it has no folder of yours to work in", p.What())
		}
		if p.Name == "" && p.Kind == AddOrchestrator {
			p.Name = "lead"
		}
		if p.Name == "" {
			return errors.New("give it a name")
		}
	default:
		return fmt.Errorf("kind %q is none of project, scratch and orchestrator", p.Kind)
	}
	if len(p.Coordinates) > 0 && p.Kind != AddOrchestrator {
		return errors.New("only an orchestrator coordinates other agents: use kind orchestrator, or link them")
	}
	return nil
}

// What is its kind in a sentence.
func (p AddAgentParams) What() string {
	switch p.Kind {
	case AddScratch:
		return "a scratch agent"
	case AddOrchestrator:
		return "an orchestrator"
	}
	return "a project"
}

// Mine is whether it's to be one of the calling orchestrator's own.
func (p AddAgentParams) Mine() bool {
	return p.Kind != AddOrchestrator && (p.Coordinate == nil || *p.Coordinate)
}

// The tools' arguments below are the same for an orchestrator and for a
// program outside agentyard, so that neither falls behind the app.

func strArg(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
func boolArg(d string) map[string]any {
	return map[string]any{"type": "boolean", "description": d}
}
func listArg(d string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": d}
}

// AddAgentAbout says what agentyard_add_agent adds.
const AddAgentAbout = "Add an agent, as the app's Add does. Its kind is project: it works in a folder, given as path, on this machine or on host. " +
	"Or scratch: it has no folder and works in a sandbox of its own, for a question, research or an experiment. " +
	"Or orchestrator: it has no folder either, and plans across the agents it coordinates, sends them tasks and may start, stop and restart them. "

// AddAgentArgs are agentyard_add_agent's arguments.
func AddAgentArgs() map[string]any {
	names := harness.Names()
	if len(names) > 0 {
		names[0] += " (the default)"
	}
	return map[string]any{
		"kind": map[string]any{"type": "string", "enum": []string{AddProject, AddScratch, AddOrchestrator},
			"description": "What to add. Default: project when path is given, else scratch."},
		"path":        strArg("A project's folder: absolute, or starting with ~/. Leave it out for the other kinds."),
		"name":        strArg("The agent's name ([a-z0-9-], unique on its machine). Default: the folder's name; lead for an orchestrator. A scratch agent needs one."),
		"host":        strArg("A project on another machine: its name, as agentyard_status lists machines. Default: this one."),
		"description": strArg("What the agent is for, in a line, for the other agents."),
		"harness":     strArg("The coding agent: " + strings.Join(names, ", ") + "."),
		"model":       strArg("The model: agentyard_machine lists a harness's. Default: the harness's."),
		"isolation":   strArg("vm, gvisor, devcontainer or none (a project only: it runs as the user, with their files). agentyard_machine says which the machine has. Default: its best."),
		"toolchains":  listArg("Toolchains a project's sandbox gets: go, node, python, rust, ruby, java, cmake. Default: what the folder's files call for."),
		"coordinates": listArg("The agents an orchestrator manages, by address. Default: none yet."),
	}
}

// MaxInstances is config.MaxInstances, which this package can't use.
const MaxInstances = 16

// AddSubagentArgs are agentyard_add_subagent's arguments, less whose it is.
func AddSubagentArgs() map[string]any {
	return map[string]any{
		"name":         strArg("Its name, short and in lower case: review."),
		"description":  strArg("What it's for, in a sentence: agents read it to know what to send it."),
		"harness":      strArg("The coding agent it runs: " + strings.Join(harness.Names(), ", ") + ". Default: its agent's."),
		"model":        strArg("Its model, as that coding agent calls it. Default: its agent's, or another coding agent's own."),
		"instructions": strArg("What it's told at the start of each session, beside the project's own instructions."),
		"session": map[string]any{"type": "string", "enum": []string{"resume", "fresh"},
			"description": "resume: each start goes on with its conversation. fresh: each start begins a new one. Default: its agent's, which is resume unless the user changed it."},
		"instances": map[string]any{"type": "integer", "minimum": 1, "maximum": MaxInstances,
			"description": "How many tasks it works on at once, for a job that comes in pieces that don't depend on each other. With more than 1, each task begins a new conversation, so say in it all there is to know. Default: 1, with one conversation that it keeps."},
	}
}

// MachineParams is agentyard_machine.
type MachineParams struct {
	Host   string `json:"host,omitempty"`
	Models string `json:"models,omitempty"` // a harness, to list its models
}

// MachineAbout says what agentyard_machine answers.
const MachineAbout = "What a machine offers its agents: the isolation levels it has (and why not the others), the coding agents, whether each has a login to reuse, " +
	"and the versions of the coding agents and tools installed there, with newer ones. With models, also the models that coding agent can use there. Look here before adding an agent or choosing its settings."

// MachineArgs are agentyard_machine's arguments.
func MachineArgs() map[string]any {
	return map[string]any{
		"host":   strArg("The machine, as agentyard_status lists them. Default: this one."),
		"models": strArg("A coding agent (harness) whose models to list too. It's asked there, which takes a few seconds."),
	}
}

// VersionParams is agentyard_set_version.
type VersionParams struct {
	Host    string `json:"host,omitempty"`
	Program string `json:"program"`
	Version string `json:"version,omitempty"`
	Remove  bool   `json:"remove,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// Check says what's missing.
func (p VersionParams) Check() error {
	if p.Program == "" {
		return errors.New("name the program, as agentyard_machine lists them")
	}
	if p.Remove && p.Version != "" {
		return errors.New("give either version or remove")
	}
	return nil
}

// What is the change in words.
func (p VersionParams) What() string {
	on := "on this machine"
	if _, ok := harness.Get(p.Program); ok {
		on = "on all machines"
	} else if p.Host != "" {
		on = "on " + p.Host
	}
	switch {
	case p.Remove:
		return "remove " + p.Program + " " + on
	case p.Version != "":
		return "keep " + p.Program + " at " + p.Version + " " + on
	}
	return "have " + p.Program + " at the newest version that works " + on
}

// VersionAbout says what agentyard_set_version does.
const VersionAbout = "Choose the version of a coding agent, which is the same on all machines, or of a tool such as smolvm on one machine. A tool can be installed before any agent needs it, or removed when none uses it. " +
	"Agents have it from their next start. "

// VersionArgs are agentyard_set_version's arguments.
func VersionArgs() map[string]any {
	return map[string]any{
		"host":    strArg("The machine, as agentyard_status lists them. Default: this one. Not for a coding agent."),
		"program": strArg("Which, by the program name agentyard_machine gives it, or a coding agent's name."),
		"version": strArg("To stay at: for a tool one of its choices in agentyard_machine, for a coding agent any. Default: the newest that works, now and later."),
		"remove":  boolArg("Remove a tool instead (agentyard_machine: removable)."),
	}
}

// SettingsAbout names the settings, for agentyard_get_settings.
const SettingsAbout = "An agent's settings, as the app's settings show them: description, harness, model, isolation, lifecycle, inbound, approval_required, " +
	"check (the command that says whether its project works), shell_start (commands its shells start with), subagent_idle_timeout (how long its subagents are idle before they stop: 5m if not set, or off), max_running_subagents (how many of them messages have running at once: no limit if not set), toolchains, egress, reads, ports, mounts, mcp and the rest. " +
	"read_only names those that agentyard_set_settings doesn't take from you. Null or empty: not set, so the default applies."
