//go:build e2e

package creds

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
)

// go test -tags e2e: in a test's world, nothing of the account's is asked.
func TestE2EAsksNothingOfTheAccounts(t *testing.T) {
	if os.Getenv("AGENTYARD_E2E_PROVIDERS") == "" {
		c := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
		c.Env = append(os.Environ(), "AGENTYARD_E2E_PROVIDERS=127.0.0.1:1")
		if out, err := c.CombinedOutput(); err != nil || !strings.Contains(string(out), "PASS") {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	if StoredVariable != nil {
		t.Error("the account's stored variables are read")
	}
	_, err := (&Host{OS: "windows"}).Secret(context.Background(), harness.SecretItem{Target: "x"})
	if err == nil || !strings.Contains(err.Error(), "not in an end-to-end test") {
		t.Errorf("the Credential Manager is asked: %v", err)
	}
}
