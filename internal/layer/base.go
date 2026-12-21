package layer

import "slices"

import "strings"

// BasePackages are the Debian packages every template gets, before any
// layer or init step: the agent's own tools, and make and a C toolchain,
// which so many projects need that a template of their own for each would
// cost more than carrying them (cargo links with cc; most repos have a
// Makefile), and vim, for editing in its shells. libatomic1: Node's official Linux binaries need it, and a
// layer can't apt-get (P14).
var BasePackages = []string{
	"ca-certificates", "curl", "git", "ripgrep", "openssh-client", "procps", "less", "jq", "util-linux", "libatomic1",
	"make", "build-essential", "vim",
	"libreadline8t64", // a pyenv layer's Python links it (the rest it links is here already)
	// Python for the harnesses and the scripts models write (Codex's
	// bundled skills and agy's subagents run python3; every model reaches
	// for python3 -c), with venv and the python name. A project's own
	// python, pyenv or conda layer comes first on the PATH.
	"python3", "python3-venv", "python-is-python3",
}

// InBase reports whether pkg comes with every template.
func InBase(pkg string) bool {
	return slices.Contains(BasePackages, pkg)
}

// OnlyBase reports whether an init step only apt-installs base packages,
// as detection wrote before they joined the base (apt-get install -yqq
// --no-install-recommends make >/dev/null): such a step adds nothing.
func OnlyBase(step string) bool {
	f := strings.Fields(step)
	if len(f) < 3 || f[0] != "apt-get" || f[1] != "install" {
		return false
	}
	n := 0
	for _, w := range f[2:] {
		switch {
		case strings.HasPrefix(w, "-"), w == ">/dev/null":
		case strings.ContainsAny(w, ";&|<>$`'\"()"):
			return false // more than a plain install
		case InBase(w):
			n++
		default:
			return false
		}
	}
	return n > 0
}
