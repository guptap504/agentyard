package broker

import (
	"regexp"
	"strings"
)

// What another machine's daemon says of its agents is worded for a user at
// that machine: its agents have no @host, "this computer" is that one, and
// the commands it names run there.

var (
	// hereCommand is a command that takes an agent of another machine too.
	hereCommand = regexp.MustCompile(`\bagentyard (?:open|attach|up|restart|stop|approve) [\w.@-]+`)
	// thereCommand is one that's about the machine it runs on.
	thereCommand = regexp.MustCompile(`\bagentyard (?:spec|build|log|clean|status|setup|events|git)\b`)
	thisMachine  = regexp.MustCompile(`\bthis (?:computer|machine|Mac)\b`)
)

// LogOf is the command that shows agent's log, and where it runs.
func LogOf(agent string) string {
	name, host, _ := strings.Cut(agent, "@")
	return OnHost("agentyard log --agent "+name, name, host)
}

// OnHost is msg, said by host's daemon of its agent name, as it reads on this
// machine: name@host, host by its name, and which commands run there.
func OnHost(msg, name, host string) string {
	if msg == "" || host == "" {
		return msg
	}
	if at := name + "@" + host; name != "" {
		msg = hereCommand.ReplaceAllStringFunc(msg, func(cmd string) string {
			i := strings.LastIndexByte(cmd, ' ') + 1
			if of := strings.TrimRight(cmd[i:], "."); of == name {
				return cmd[:i] + at + cmd[i+len(of):]
			}
			return cmd
		})
		for _, after := range []string{": ", "'s "} {
			if rest, ok := strings.CutPrefix(msg, name+after); ok {
				msg = at + after + rest
			}
		}
		if rest, ok := strings.CutPrefix(msg, name+" didn't start within "); ok {
			msg = at + " didn't start within " + rest
		}
		msg = strings.ReplaceAll(msg, "; "+name+" starts by itself", "; "+at+" starts by itself")
	}
	msg = thisMachine.ReplaceAllLiteralString(msg, host)
	msg = strings.ReplaceAll(msg, " in mesh.yaml", " in "+host+"'s mesh.yaml")
	if i := thereCommand.FindStringIndex(msg); i != nil && !strings.HasSuffix(msg[:i[0]], "on "+host+", ") {
		msg = msg[:i[0]] + "on " + host + ", " + msg[i[0]:] // once: what follows is there too
	}
	return msg
}
