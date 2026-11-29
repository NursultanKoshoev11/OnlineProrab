// Package testsupport holds helpers shared by the test suites.
package testsupport

import (
	"os"
	"testing"
)

// DatabaseURL returns the test database URL, failing the test when none is
// configured.
//
// These tests used to skip silently, so `go test ./...` — the command the
// release checklist names — reported "ok" while 38 tests covering payments,
// trials, account deletion and the security limits never ran. Set
// ALLOW_SKIP_DB_TESTS=1 to go back to skipping them deliberately.
func DatabaseURL(t *testing.T) string {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url != "" {
		return url
	}
	if os.Getenv("ALLOW_SKIP_DB_TESTS") == "1" {
		t.Skip("TEST_DATABASE_URL is not configured and ALLOW_SKIP_DB_TESTS=1")
		return ""
	}
	t.Fatal("TEST_DATABASE_URL is not set: these tests cover payments, trials, " +
		"account deletion and the auth limits. Run `make test-db`, or set " +
		"ALLOW_SKIP_DB_TESTS=1 to skip them on purpose.")
	return ""
}
