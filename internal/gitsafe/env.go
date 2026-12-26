// The environment: CleanEnv and Environ keep git pointed at the repo it's
// run in.
//
// Git takes the repository from the environment before its -C flag:
// GIT_DIR, GIT_WORK_TREE, GIT_INDEX_FILE and the rest, which git itself
// exports to hooks and to `git rebase -x` commands. A git run with them
// inherited works on that repo, not the folder it was given: agentyard
// started from a hook would checkpoint into the wrong repo, and tests
// that make throwaway repos would write into the real one.

package gitsafe

import (
	"os"
	"strings"
)

// EnvVars are the variables `git rev-parse --local-env-vars` lists: the
// ones that say which repository, index, objects and config git uses.
var EnvVars = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES",
	"GIT_CONFIG",
	"GIT_CONFIG_PARAMETERS",
	"GIT_CONFIG_COUNT",
	"GIT_OBJECT_DIRECTORY",
	"GIT_DIR",
	"GIT_WORK_TREE",
	"GIT_IMPLICIT_WORK_TREE",
	"GIT_GRAFT_FILE",
	"GIT_INDEX_FILE",
	"GIT_NO_REPLACE_OBJECTS",
	"GIT_REPLACE_REF_BASE",
	"GIT_PREFIX",
	"GIT_SHALLOW_FILE",
	"GIT_COMMON_DIR",
}

// localVar reports whether a NAME=value entry is one of Vars, or one of the
// numbered GIT_CONFIG_KEY_<n> / GIT_CONFIG_VALUE_<n> that GIT_CONFIG_COUNT
// counts.
func localVar(name string) bool {
	if strings.HasPrefix(name, "GIT_CONFIG_KEY_") || strings.HasPrefix(name, "GIT_CONFIG_VALUE_") {
		return true
	}
	for _, v := range EnvVars {
		if strings.EqualFold(name, v) { // Windows names are case-insensitive
			return true
		}
	}
	return false
}

// CleanEnv returns env without the variables that would point git at
// another repository.
func CleanEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if !localVar(name) {
			out = append(out, kv)
		}
	}
	return out
}

// Environ is os.Environ() without them: the environment for a git run.
func Environ() []string { return CleanEnv(os.Environ()) }

// UnsetEnv removes them from this process's environment. Tests that make
// throwaway repos call it from TestMain, so `go test` run from a git hook
// or `git rebase -x` can't touch the repo it was run in.
func UnsetEnv() {
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if localVar(name) {
			os.Unsetenv(name)
		}
	}
}
