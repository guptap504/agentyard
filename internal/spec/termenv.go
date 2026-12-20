package spec

// TermEnv is the terminal every agent window and shell gets, whatever runs
// it: unisolated, smolvm, gVisor or a dev container. Left to each tool,
// they differ (docker exec -t says TERM=xterm, eight colours; smolvm and
// runsc pass what their own process had), so nvim, the shell and the
// harness would see a different terminal in each. The window is the app's
// or Rex.app's terminal either way: 256 colours, truecolor, UTF-8, Rex.
func TermEnv(tz string) []string {
	return []string{
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
		"TERM_PROGRAM=rex",
		"LANG=C.UTF-8", // in every glibc and musl image; the host keeps its own (HostExec)
		"TZ=" + tz,
	}
}

// guestEnv is TermEnv as flag pairs for an exec command line (-e K=V).
func guestEnv(flag, tz string) []string {
	var out []string
	for _, kv := range TermEnv(tz) {
		out = append(out, flag, kv)
	}
	return out
}

// hostPrelude is TermEnv for a window on the host, at the head of its sh
// -c: what Rex already set (its TERM, TERM_PROGRAM and version) and the
// user's own LANG stay; what's missing gets TermEnv's value (an app opened
// from Finder, and so the Rex server it starts, has no LANG). TZ is the
// host's own.
// (macOS's sh says TERM=dumb when there's none.)
const hostPrelude = `case "${TERM:-dumb}" in dumb) TERM=xterm-256color ;; esac; export TERM COLORTERM=truecolor TERM_PROGRAM="${TERM_PROGRAM:-rex}" LANG="${LANG:-C.UTF-8}" && `
