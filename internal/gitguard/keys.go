package gitguard

import "strings"

// The config keys that make git run a command, or decide which command or
// which config git reads. Section and key names are matched lower-case, as
// git prints them; "*" is any subsection.
//
// It is wider than checkpoint's -c overrides (internal/checkpoint/safe.go):
// those cover what agentyard's own git commands could trigger; this is
// everything the user's git might, from git status to git send-email.
var watched = []struct {
	section, sub, name string
	// only: the value must look like this for the key to matter (nil: any).
	only func(v string) bool
}{
	{"core", "", "fsmonitor", nil},
	{"core", "", "hookspath", nil},
	{"core", "", "sshcommand", nil},
	{"core", "", "pager", nil},
	{"core", "", "editor", nil},
	{"core", "", "askpass", nil},
	{"core", "", "alternaterefscommand", nil},
	{"core", "", "gitproxy", nil},
	{"core", "", "worktree", nil}, // where git thinks the work tree is
	{"credential", "", "helper", nil},
	{"credential", "*", "helper", nil},
	{"diff", "", "external", nil},
	{"diff", "*", "textconv", nil},
	{"diff", "*", "command", nil},
	{"filter", "*", "clean", nil},
	{"filter", "*", "smudge", nil},
	{"filter", "*", "process", nil},
	{"merge", "*", "driver", nil},
	{"gpg", "", "program", nil},
	{"gpg", "*", "program", nil},
	{"gpg", "ssh", "defaultkeycommand", nil},
	{"sequence", "", "editor", nil},
	{"uploadpack", "", "packobjectshook", nil},
	{"interactive", "", "difffilter", nil},
	{"pager", "", "*", nil}, // pager.<command>
	{"alias", "", "*", nil}, // a repo's alias beats the user's own of that name; ! runs a shell
	{"alias", "*", "command", nil},
	{"difftool", "*", "cmd", nil},
	{"mergetool", "*", "cmd", nil},
	{"submodule", "*", "update", func(v string) bool { return strings.HasPrefix(strings.TrimSpace(v), "!") }},
	{"remote", "*", "uploadpack", nil},
	{"remote", "*", "receivepack", nil},
	{"remote", "*", "vcs", nil},
	{"remote", "*", "url", extURL},
	{"remote", "*", "pushurl", extURL},
	{"protocol", "", "allow", nil},
	{"protocol", "*", "allow", nil},
	{"trailer", "*", "command", nil},
	{"trailer", "*", "cmd", nil},
	{"sendemail", "", "smtpserver", nil},
	{"sendemail", "", "tocmd", nil},
	{"sendemail", "", "cccmd", nil},
	{"sendemail", "", "headercmd", nil},
	{"browser", "*", "cmd", nil},
	{"man", "*", "cmd", nil},
	{"include", "", "path", nil},
	{"includeif", "*", "path", nil},
	{"extensions", "", "worktreeconfig", nil},
}

// extURL: a remote URL that runs a command (ext::, fd::), allowed by a
// protocol.ext.allow the repo can set too.
func extURL(v string) bool {
	v = strings.ToLower(strings.TrimSpace(v))
	return strings.HasPrefix(v, "ext::") || strings.HasPrefix(v, "fd::")
}

// splitKey splits a git config key into section, subsection and name
// (the subsection may hold dots).
func splitKey(key string) (section, sub, name string) {
	first := strings.IndexByte(key, '.')
	last := strings.LastIndexByte(key, '.')
	if first < 0 {
		return strings.ToLower(key), "", ""
	}
	section, name = strings.ToLower(key[:first]), strings.ToLower(key[last+1:])
	if last > first {
		sub = key[first+1 : last]
	}
	return section, sub, name
}

// Watched says whether a config key (with this value) can make git run a
// command, or change which config or hooks git reads.
func Watched(key, value string) bool {
	section, sub, name := splitKey(key)
	for _, w := range watched {
		if w.section != section || (w.name != "*" && w.name != name) {
			continue
		}
		switch {
		case w.sub == "" && sub != "":
			continue
		case w.sub == "*" && sub == "":
			continue
		case w.sub != "" && w.sub != "*" && !strings.EqualFold(w.sub, sub):
			continue
		}
		if w.only != nil && !w.only(value) {
			continue
		}
		return true
	}
	return false
}

// isInclude says whether a key names a config file to include.
func isInclude(key string) bool {
	section, sub, name := splitKey(key)
	return name == "path" && ((section == "include" && sub == "") || (section == "includeif" && sub != ""))
}
