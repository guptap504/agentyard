package cli

import "fmt"

// runWindow has no Windows form yet: a sandboxed agent's windows there run
// unfiltered (spec.sandboxWindow).
func runWindow(_ []string, env Env) int {
	fmt.Fprintln(env.Stderr, "agentyard guest window: not on Windows yet")
	return exitUsage
}
