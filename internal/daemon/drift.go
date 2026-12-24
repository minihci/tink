package daemon

import (
	"context"
	"fmt"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"github.com/minihci/tink/internal/drift"
	"github.com/minihci/tink/internal/helper"
)

// DriftOptions is what keeping the server as it was applied needs: the daemon compares every object a stack owns with its applied record and, unless it
// is told to report only, puts back what differs and starts a stopped instance that is declared running (internal/drift, which says what it never
// does: it has no call that deletes, stops or creates).
type DriftOptions struct {
	Server drift.Server
	// Mode is drift.Correct or drift.Report.
	Mode drift.Mode
	// After is the grace period (default drift.DefaultAfter).
	After time.Duration
	// Pause reads the stored pause (helper.PauseKey) from where the daemon keeps its status document: the text, "" when there is none. Nil is a daemon
	// that cannot be paused, because it has no such place.
	Pause func() (string, error)
	// Watch subscribes to the server's lifecycle events (see Reconciler.Watch).
	Watch func(ctx context.Context, ready func(), handle func(action string)) error
	// Resync is the longest between two passes (default DriftResync), and Debounce the quiet time after an event before one (the reconciler's default).
	Resync, Debounce time.Duration
}

// DriftResync is how often the daemon compares when no event woke it. Events cover every change a person makes through Incus; this is the backstop for
// a dropped event, and it is what makes "it has differed for two minutes" true to within this much.
const DriftResync = time.Minute

// driftActions are the lifecycle events after which an object a stack owns may differ from its record, or may have stopped differing: an instance, a
// profile, a custom volume, a network or a network ACL was created, edited or renamed, or an instance changed its run state. A read is not in it, and
// neither is anything about files, exec, snapshots, images or operations. The daemon's own writes are in it (an edit, a start): the pass they wake
// finds nothing and writes nothing.
var driftActions = map[string]bool{
	api.EventLifecycleInstanceCreated:      true,
	api.EventLifecycleInstanceUpdated:      true,
	api.EventLifecycleInstanceRenamed:      true,
	api.EventLifecycleInstanceRestored:     true,
	api.EventLifecycleInstanceStarted:      true,
	api.EventLifecycleInstanceStopped:      true,
	api.EventLifecycleInstanceShutdown:     true,
	api.EventLifecycleInstanceDeleted:      true,
	api.EventLifecycleProfileUpdated:       true,
	api.EventLifecycleStorageVolumeUpdated: true,
	api.EventLifecycleNetworkUpdated:       true,
	api.EventLifecycleNetworkACLUpdated:    true,
}

// WakesDrift says whether a lifecycle action is a reason to compare again.
func WakesDrift(action string) bool { return driftActions[action] }

// reconciler builds the loop that runs the comparison: the corrector is its pass, the pause is read through it and told to the status document, and
// the corrector's own instants (the end of a grace period, of a pause, of the wait between two starts) bring the next pass.
func (o DriftOptions) reconciler(live *Live, logf func(format string, args ...any)) *Reconciler {
	c := &drift.Corrector{Server: o.Server, Mode: o.Mode, After: o.After}
	if o.Pause != nil {
		var ignored string
		c.Paused = func() (time.Time, error) {
			text, err := o.Pause()
			if err != nil {
				return time.Time{}, err
			}
			now := time.Now()
			until := helper.PausedUntil(text, now)
			if until.IsZero() && text != ignored && helper.PauseTooLong(text, now) {
				ignored = text // said once for each value
				logf("the stored pause ends more than %s from now, which no pause does: it is ignored", helper.MaxPause)
			}
			if live != nil {
				live.setPaused(until)
			}
			return until, nil
		}
	}
	resync := o.Resync
	if resync <= 0 {
		resync = DriftResync
	}
	return &Reconciler{Watch: o.Watch, Reconcile: c.Pass, Again: c.Again, Wakes: WakesDrift, Resync: resync, Debounce: o.Debounce, Live: live, Logf: logf}
}

func (o DriftOptions) describe() string {
	what := "compares what stacks own with what was applied and reports what differs (it puts nothing back: --drift report)"
	if o.Mode == drift.Correct {
		after := o.After
		if after <= 0 {
			after = drift.DefaultAfter
		}
		what = fmt.Sprintf("compares what stacks own with what was applied, puts back what has differed for %s and starts what is stopped and declared running", after)
	}
	return what
}
