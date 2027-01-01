package broker

import (
	"encoding/json"
	"slices"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/spec"
)

// widens says, in words, what of changes (agentyard_set_settings's keys
// and values) widens what the agent may reach or do, against cur, its
// settings now (agentyard_get_settings's result; nil if they couldn't be
// read, when every such key counts). Taking away, and the keys that stay
// inside its sandbox (its model, description, instructions, resources,
// lifecycle), aren't listed: they apply at once.
func widens(cur, changes map[string]json.RawMessage) []string {
	var out []string
	strs := func(raw json.RawMessage) []string {
		var v []string
		_ = json.Unmarshal(raw, &v)
		return v
	}
	str := func(raw json.RawMessage) string {
		var v string
		_ = json.Unmarshal(raw, &v)
		return v
	}
	added := func(key, what string) {
		for _, x := range strs(changes[key]) {
			if !slices.Contains(strs(cur[key]), x) {
				out = append(out, key+" +"+x+" ("+what+")")
			}
		}
	}
	for _, key := range slices.Sorted(func(yield func(string) bool) {
		for k := range changes {
			if !yield(k) {
				return
			}
		}
	}) {
		v := changes[key]
		switch key {
		case "egress":
			added(key, "a host it may reach")
		case "reads":
			added(key, "that project's folder, read-only")
		case "ports":
			added(key, "a port of this machine forwarded into it")
		case "allow":
			added(key, "a tool it may use without asking")
		case "toolchains":
			added(key, "its setup commands and the hosts they need")
		case "check", "shell_start":
			if a, b := str(cur[key]), str(v); b != "" && a != b {
				what := map[string]string{"check": "its check runs", "shell_start": "its shells and its harness start with"}[key]
				out = append(out, what+" `"+oneLine(b, 200)+"`")
			}
		case "init":
			for _, c := range strs(v) {
				if !slices.Contains(strs(cur[key]), c) {
					out = append(out, "setup command `"+oneLine(c, 120)+"` (run while its template is built, with the network open)")
				}
			}
		case "mcp":
			type srv struct {
				Name    string
				Command []string
				URL     string
				Env     map[string]string
			}
			var now, next []srv
			_ = json.Unmarshal(cur[key], &now)
			_ = json.Unmarshal(v, &next)
			for _, n := range next {
				i := slices.IndexFunc(now, func(o srv) bool { return o.Name == n.Name })
				if i >= 0 && sameJSON(now[i], n) {
					continue
				}
				what := n.URL
				if what == "" {
					what = "runs `" + oneLine(spec.ShellJoin(n.Command), 120) + "`"
				}
				out = append(out, "MCP server "+n.Name+" ("+what+")")
			}
		case "permissions":
			// Unset is whatever mesh.yaml's defaults say: any mode but
			// default may be looser than that.
			a, b := str(cur[key]), or(str(v), config.PermSkip)
			if a == "" && b != config.PermDefault || a != "" && permRank[b] > permRank[a] {
				out = append(out, "permissions "+or(a, "(the default)")+" → "+b+" (tools run with fewer questions)")
			}
		case "isolation":
			if a, b := str(cur[key]), str(v); isoRank(b) < isoRank(a) || (cur == nil && b != "") {
				w := "isolation " + or(a, "(the machine's best)") + " → " + or(b, "(the machine's best)")
				if b == spec.IsolationNone {
					w += " (it runs as you, with your files)"
				}
				out = append(out, w)
			}
		case "harness":
			if a, b := str(cur[key]), str(v); a != b {
				out = append(out, "harness "+or(a, "(the default)")+" → "+or(b, "(the default)")+" (it gets that harness's login)")
			}
		case "approval_required":
			var a, b *bool
			_ = json.Unmarshal(cur[key], &a)
			_ = json.Unmarshal(v, &b)
			if (a != nil && *a || cur == nil) && (b == nil || !*b) {
				out = append(out, "approval_required off (tasks to it no longer wait for you)")
			}
		case "inbound":
			if a, b := str(cur[key]), str(v); b == "auto" && a != "auto" && a != "" || cur == nil && b == "auto" {
				out = append(out, "inbound "+or(a, "(default)")+" → auto (tasks are typed in without asking you)")
			}
		case "python":
			if a, b := str(cur[key]), str(v); a != b {
				out = append(out, "python "+or(a, "(none)")+" → "+b+" (its setup commands and the hosts they need)")
			}
		}
	}
	return out
}

// isoRank orders isolations from the one that contains an agent most:
// the machine's best ("") counts as a microVM.
func isoRank(iso string) int {
	return map[string]int{"": 3, spec.IsolationVM: 3, spec.IsolationGVisor: 2, spec.IsolationContainer: 1, spec.IsolationNone: 0}[iso]
}

func sameJSON(a, b any) bool {
	ja, err1 := json.Marshal(a)
	jb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(ja) == string(jb)
}

// permRank orders the permission modes from the one that asks most.
var permRank = map[string]int{config.PermDefault: 0, config.PermAllow: 1, config.PermAuto: 2, config.PermSkip: 3}
