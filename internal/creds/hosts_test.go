package creds

import (
	"github.com/guptap504/agentyard/internal/harness"
)

// The adapters' host logins the tests read.
var (
	claudeHost = script("claude").Auth().Host
	agyHost    = script("agy").Auth().Host
)

// script is the plugin of the harness name.
func script(name string) harness.Adapter {
	a, ok := harness.Get(name)
	if !ok {
		panic("there's no harness " + name)
	}
	return a
}
