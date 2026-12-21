package creds

import (
	"github.com/guptap504/agentyard/internal/harness/agy"
	"github.com/guptap504/agentyard/internal/harness/claude"
)

// The adapters' host logins the tests read.
var (
	claudeHost = claude.Adapter{}.Auth().Host
	agyHost    = agy.Adapter{}.Auth().Host
)
