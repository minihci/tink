package main

import (
	"bytes"
	"testing"

	"github.com/minihci/tink/internal/incusapi"
)

// run executes the real root command with args and returns its error. Only commands that refuse before
// touching Incus are run this way.
func runRoot(t *testing.T, args ...string) error {
	t.Helper()
	t.Cleanup(func() { incusapi.UseRemote("") })
	var out, errb bytes.Buffer
	root := newRootCmd()
	root.SetArgs(args)
	root.SetOut(&out)
	root.SetErr(&errb)
	return root.Execute()
}

// The server is chosen once, in the root command, for whatever subcommand runs: `version` touches no server, so it shows the choice alone.
func TestTheRemoteFlagChoosesTheServer(t *testing.T) {
	if err := runRoot(t, "--remote", "homelab", "version"); err != nil {
		t.Fatal(err)
	}
	if got := incusapi.Remote(); got != "homelab" {
		t.Errorf("remote = %q, want the one --remote names", got)
	}
}

func TestEnvironmentChoosesTheRemoteToo(t *testing.T) {
	t.Setenv("TINK_REMOTE", "homelab")
	if err := runRoot(t, "version"); err != nil {
		t.Fatal(err)
	}
	if got := incusapi.Remote(); got != "homelab" {
		t.Errorf("$TINK_REMOTE must apply: remote = %q", got)
	}
}

func TestTheFlagBeatsTheEnvironment(t *testing.T) {
	t.Setenv("TINK_REMOTE", "homelab")
	if err := runRoot(t, "--remote", "other", "version"); err != nil {
		t.Fatal(err)
	}
	if got := incusapi.Remote(); got != "other" {
		t.Errorf("--remote must win over $TINK_REMOTE: remote = %q", got)
	}
}

func TestLocalIsNotARemote(t *testing.T) {
	t.Cleanup(func() { incusapi.UseRemote("") })
	incusapi.UseRemote("local")
	if incusapi.IsRemote() {
		t.Error("'local' is the local daemon, not a remote")
	}
}
