package dockerrun

import (
	"errors"
	"time"

	incus "github.com/lxc/incus/v7/client"

	"github.com/minihci/tink/internal/instance"
)

// Say why when the process is gone (#176). The check and the reading of the console log are the instance engine's (instance.StillRunning, instance.Explain),
// which a stack's apply uses too (#247); here they are noted line by line as the run goes.

// DefaultSettle is how long Run waits after a start before it asks whether the instance is still running.
const DefaultSettle = instance.DefaultSettle

// explainConsole notes the end of the instance's console log, under a line that says what it is.
func explainConsole(server incus.InstanceServer, spec *instance.Spec, note func(string, ...any), what string) {
	for _, l := range instance.Explain(server, spec.Name, what, instance.SecretValues(spec.Config)) {
		note("%s", l)
	}
}

// checkStillRunning is asked after a start that succeeded. It waits settle, and when the instance is not running notes the end of its console log and returns an
// error. server must be scoped to the instance's project.
func checkStillRunning(server incus.InstanceServer, spec *instance.Spec, settle time.Duration, note func(string, ...any)) error {
	err := instance.StillRunning(server, spec.Name, spec.Ephemeral, settle, instance.SecretValues(spec.Config))
	var exited *instance.Exited
	if errors.As(err, &exited) {
		for _, l := range exited.Lines {
			note("%s", l)
		}
	}
	return err
}
