package resolve

import (
	"errors"
	"fmt"
	"strings"
	"time"

	incus "github.com/lxc/incus/v7/client"

	"github.com/minihci/tink/internal/finding"
	"github.com/minihci/tink/internal/incusapi"
	"github.com/minihci/tink/internal/instance"
)

// A start is not done when the start call returns (#247).
//
// An instance whose process exits at once is accepted by the start call and is Stopped a moment later, with the reason in its console log. Every start a
// stack makes (a created instance, a stopped one that is declared running, restart: true, the restart after a file, the start after a rebuild) therefore
// goes through startInstance: it starts, waits the settle time and asks whether the instance is still running. One that is not fails its resource with the
// last lines of its console log, so the summary says "failed", the exit status is not 0, and no later level (its files, its execs, what depends on it) is
// applied. `plan`, which only reads, gives the same lines as a note when it plans a start of an instance that is stopped.
//
// It is a look at one moment, as in `tink run`: an instance with boot.autorestart that crashes in a loop may be running when it is asked. An instance that
// is meant to run and end has no way to say so; one that is declared `state: stopped` is never started, so never asked.

// settleAfterStart is how long a start waits before it asks whether the instance is still running. A variable so the tests do not wait.
var settleAfterStart = instance.DefaultSettle

// startInstance starts or restarts the instance (instance.EnsureRunningWithin) and fails when it is not running a moment later. server must be scoped to the
// instance's project. limit is the deadline of each call (zero: none).
func startInstance(server incus.InstanceServer, name string, ephemeral bool, limit time.Duration) error {
	if err := instance.EnsureRunningWithin(server, name, limit); err != nil {
		if abandoned(err) {
			return err
		}
		// A start that failed often names a device that was never the problem (a proxy that found no process); the console says what the app said.
		if lines := consoleLines(server, name, limit); len(lines) > 0 {
			return fmt.Errorf("%w; the last lines of %s's console log:\n%s", err, name, strings.Join(lines, "\n"))
		}
		return err
	}
	err := incusapi.BoundedDo(limit, "checking that "+name+" is still running", func() error {
		return instance.StillRunning(server, name, ephemeral, settleAfterStart, nil)
	})
	var exited *instance.Exited
	if errors.As(err, &exited) {
		return errors.New(exited.Detail())
	}
	return err
}

// consoleLines is the end of the instance's console log, indented and redacted with the instance's own secret-looking environment values, or nothing when
// it has none or cannot be read.
func consoleLines(server incus.InstanceServer, name string, limit time.Duration) []string {
	lines, _ := incusapi.Bounded(limit, "reading the console log of "+name, func() ([]string, error) {
		inst, _, found, err := incusapi.LookupInstance(server, name)
		if err != nil || !found {
			return nil, err
		}
		return instance.ConsoleTail(server, name, instance.SecretValues(inst.Config))
	})
	for i := range lines {
		lines[i] = "  " + lines[i]
	}
	return lines
}

// stoppedNote is what plan says about an instance it plans to start: the end of its console log, which is where a process that exited says why. Nothing
// when there is no log to show: a stopped instance with an empty console is not news.
func stoppedNote(server incus.InstanceServer, name string, config map[string]string) []finding.Finding {
	lines, err := instance.ConsoleTail(server, name, instance.SecretValues(config))
	if err != nil || len(lines) == 0 {
		return nil
	}
	return []finding.Finding{finding.Notef(reasonStoppedConsole, "", "it is stopped; the last lines of its console log:\n          %s", strings.Join(lines, "\n          "))}
}
