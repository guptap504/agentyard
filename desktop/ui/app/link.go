package app

import (
	"strconv"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/control"
)

// DaemonStatus is how this computer is, for people: whether its daemon runs.
func DaemonStatus(m core.Snapshot) (s.Color, string) {
	switch {
	case m.Daemon != nil:
		return kit.Green, "daemon running"
	case m.DaemonStarting:
		return kit.Amber, "starting the daemon"
	case m.DaemonStartError != "":
		return kit.Red, "the daemon didn't start"
	}
	return kit.Red, "the daemon isn't running"
}

// HostStatus is that of a machine in the mesh, "" for this computer.
func HostStatus(m core.Snapshot, host string, now time.Time) (s.Color, string) {
	if host == "" {
		return DaemonStatus(m)
	}
	for _, l := range m.Links {
		if l.Host == host {
			return LinkStatus(m.Daemon != nil, l, true, now)
		}
	}
	return LinkStatus(m.Daemon != nil, control.LinkInfo{}, false, now)
}

// LinkStatus is how a machine's link is, for people.
func LinkStatus(daemon bool, l control.LinkInfo, ok bool, now time.Time) (s.Color, string) {
	since := func(word string) string {
		if l.Since.IsZero() {
			return ""
		}
		return word + Ago(l.Since, now)
	}
	switch {
	case !daemon:
		return s.Palette.TextMuted, "not linked: the daemon isn't running"
	case !ok:
		return s.Palette.TextMuted, "linking…"
	case l.Up:
		rtt := ""
		if l.RTTMs > 0 {
			rtt = " · " + strconv.Itoa(int(l.RTTMs+0.5)) + " ms"
		}
		return kit.Green, "linked" + rtt + since(" · since ")
	case l.Dials:
		return kit.Red, "not linked" + since(" since ")
	}
	return kit.Red, "waits for it to link in"
}

// Ago is how long ago something was, or when.
func Ago(t, now time.Time) string {
	switch d := now.Sub(t); {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + " min ago"
	case d < 24*time.Hour:
		return t.Local().Format("15:04")
	}
	return t.Local().Format("Jan 2")
}
