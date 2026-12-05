//go:build e2e

package postgres_e2e

import (
	"os"
	"testing"
)

// TestCleanupOnFailure forces a failure after TestMain has provisioned the
// shared container. It is skipped unless E2E_FORCE_FAILURE=1, and is used to
// verify that the suite still terminates its container on the failure path.
func TestCleanupOnFailure(t *testing.T) {
	if os.Getenv("E2E_FORCE_FAILURE") != "1" {
		t.Skip("set E2E_FORCE_FAILURE=1 to exercise teardown on failure")
	}
	t.Fatal("forced failure: verify container teardown")
}
