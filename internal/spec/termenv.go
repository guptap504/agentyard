package spec

import "fmt"

// TermEnv is the terminal every agent window and shell gets, whatever runs
// it: unisolated, smolvm, gVisor or a dev container. Left to each tool,
// they differ (docker exec -t says TERM=xterm, eight colours; smolvm and
// runsc pass what their own process had), so nvim, the shell and the
// harness would see a different terminal in each. The window is the app's
// or Rex.app's terminal either way: 256 colours, truecolor, UTF-8, Rex,
// and the kitty graphics protocol (KittyGraphics).
func TermEnv(tz string) []string {
	return []string{
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
		"TERM_PROGRAM=rex",
		KittyGraphics,
		"LANG=C.UTF-8", // in every glibc and musl image; the host keeps its own (HostExec)
		"TZ=" + tz,
	}
}

// GitEnv is the git config every sandboxed agent's programs get, as
// GIT_CONFIG_* (which wins over the repo's own config, as -c does):
//   - safe.directory *: in a sandbox the folders can belong to another
//     uid (root, in a shared container) than the agent's, and git would
//     refuse them as dubiously owned;
//   - core.checkStat minimal and core.trustctime false: the sandbox sees
//     the folder's files with other owners than the host does (1000 or 0
//     for your 501), so each side's git would rehash every file after the
//     other's and rewrite the index. Only size and whole-second mtime are
//     compared, as agentyard's own host git does (gitsafe).
func GitEnv() []string {
	kv := [][2]string{{"safe.directory", "*"}, {"core.checkStat", "minimal"}, {"core.trustctime", "false"}}
	out := []string{fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(kv))}
	for i, p := range kv {
		out = append(out, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, p[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, p[1]))
	}
	return out
}

// guestEnv is TermEnv and GitEnv as flag pairs for an exec command line
// (-e K=V).
func guestEnv(flag, tz string) []string {
	var out []string
	for _, kv := range append(TermEnv(tz), GitEnv()...) {
		out = append(out, flag, kv)
	}
	return out
}

// KittyGraphics tells snacks.nvim's images (Neovim's most used image
// plugin) the terminal draws kitty graphics, which a window's does: Rex
// takes them, and the app's terminal and kitty (agentyard attach) draw
// them. snacks goes by the terminal's name, which Rex answers itself as
// "rex", and knows only kitty, wezterm and ghostty by name; this is its own
// switch for a terminal it doesn't know. A value of the user's own wins.
const KittyGraphics = "SNACKS_KITTY=1"

// hostPrelude is TermEnv for a window on the host, at the head of its sh
// -c: what Rex already set (its TERM, TERM_PROGRAM and version) and the
// user's own LANG stay; what's missing gets TermEnv's value (an app opened
// from Finder, and so the Rex server it starts, has no LANG). TZ is the
// host's own.
// (macOS's sh says TERM=dumb when there's none.)
const hostPrelude = `case "${TERM:-dumb}" in dumb) TERM=xterm-256color ;; esac; export TERM COLORTERM=truecolor TERM_PROGRAM="${TERM_PROGRAM:-rex}" SNACKS_KITTY="${SNACKS_KITTY:-1}" LANG="${LANG:-C.UTF-8}" && `
