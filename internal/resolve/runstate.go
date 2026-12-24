package resolve

import (
	"fmt"

	"github.com/minihci/tink/internal/applied"
)

// The declared run state of an instance (#145; the MVP design, section 4).
//
// An instance is declared running unless its document says `state: stopped`. Apply converges it both ways: a stopped instance that is declared running
// is started (as it always was), and a running one that is declared stopped is stopped. The declared state travels in the applied record
// (applied.Record.State), so the daemon knows it without a stack file: it starts a stopped instance that is declared running, and leaves one that is
// declared stopped alone.
const (
	StateRunning = "running"
	StateStopped = "stopped"
)

// declaredStopped says r is an instance declared `state: stopped`.
func (r Resource) declaredStopped() bool { return r.State == StateStopped }

// runState is the declared run state as the applied record keeps it, and "" for a kind that does not run.
func (r Resource) runState() string {
	if r.Kind != KindInstance {
		return ""
	}
	if r.declaredStopped() {
		return applied.Stopped
	}
	return applied.Running
}

// validateRunState rejects a state that is not one of the two words, and the two fields that contradict a stopped instance: restart: true asks for a
// restart after an update, and an ephemeral instance is deleted by Incus when it stops.
func validateRunState(r Resource) error {
	switch r.State {
	case "", StateRunning:
		return nil
	case StateStopped:
	default:
		return fmt.Errorf("resource %q: state must be %q or %q, got %q", r.Name, StateRunning, StateStopped, r.State)
	}
	if r.Restart {
		return fmt.Errorf("resource %q: state: stopped and restart: true contradict each other: a stopped instance is not restarted", r.Name)
	}
	if r.Ephemeral {
		return fmt.Errorf("resource %q: state: stopped cannot be combined with ephemeral: true: Incus deletes an ephemeral instance when it stops", r.Name)
	}
	return nil
}
