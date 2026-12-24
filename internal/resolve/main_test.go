package resolve

import (
	"fmt"
	"os"
	"testing"
)

// TestMain points the Incus client configuration at an empty directory of the test run's own, so that no test in this package reads the configuration of
// the machine it runs on (#267: a machine whose `docker-oci` is a mirror failed the export test). A test that wants a configuration writes one and sets
// INCUS_CONF itself.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "tink-resolve-conf")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Setenv("INCUS_CONF", dir)
	settleAfterStart = 0 // a start is checked at once: the wait is for a real process
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
