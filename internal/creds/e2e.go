//go:build e2e

package creds

import (
	"errors"
	"os"
)

// The end-to-end tests' agentyard (see internal/daemon/e2e.go) looks for
// logins in its test's own files alone. On Windows no throwaway home keeps it
// from the account's stored environment and its Credential Manager, so it
// doesn't ask those at all.
func init() {
	if os.Getenv("AGENTYARD_E2E_PROVIDERS") == "" {
		return
	}
	StoredVariable = nil
	readCredential = func(string) ([]byte, error) { return nil, errors.New("not in an end-to-end test") }
}
