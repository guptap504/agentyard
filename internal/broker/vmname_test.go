package broker

import (
	"regexp"
	"strings"
)

// homePrefix is a home's VMPrefix (spec.VMPrefix) at the start of a VM's
// name: a test's home is never the default one, so its VMs have one.
var homePrefix = regexp.MustCompile(`^ay[0-9a-f]{6}-`)

// agentOfVM is the agent whose VM is vm, for the fake VMs: its name
// without its home's prefix or the -agent suffix.
func agentOfVM(vm string) string {
	return strings.TrimSuffix(homePrefix.ReplaceAllString(vm, ""), "-agent")
}
