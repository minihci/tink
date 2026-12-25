package drift

import "github.com/minihci/tink/internal/observe"

// The reasons a state of this package carries. Each is a fixed phrase, written once, here: it never holds a name, a value or an error text, so it can
// go into the status document and into a message that leaves the server.
const (
	// Drifted, and the daemon will act or was told not to.
	ReasonWaiting        = "it differs from what was applied; it is put back once that has lasted the grace period"
	ReasonStoppedWaiting = "it is stopped and declared running; it is started once that has lasted the grace period"
	ReasonReportOnly     = "it differs from what was applied; this daemon reports and does not correct"
	ReasonPaused         = "it differs from what was applied; correction is paused"
	ReasonOptOut         = "it differs from what was applied; the resource opts out of correction"

	// Blocked: it differs, and the daemon cannot put it back.
	ReasonNeedsRestart = "a setting that needs a restart differs from what was applied; it is put back while the instance is stopped"
	ReasonNameOnly     = "a setting that is recorded by name only is gone; the next apply sets it"
	ReasonInUse        = "a network that instances are on differs from what was applied; the next apply decides"
	ReasonRunning      = "it runs and is declared stopped; the next apply stops it"
	ReasonUnreadable   = "its applied record cannot be read; the next apply writes it"

	// Failing: the daemon tried.
	ReasonWriteFailed  = "it could not be put back"
	ReasonStillDiffers = "it was put back and still differs"
	ReasonStartFailed  = "it did not start or did not stay up; the daemon tries again"
	ReasonGaveUp       = "it did not start or did not stay up in five attempts; the daemon gave up"
	ReasonCannotRead   = "the server could not be read"

	// Skipped: left alone on purpose.
	ReasonWorking = "tink is working on it"
)

// GaveUp reports that a state says the daemon has stopped trying: its last word on the object until something about it changes. It is what the
// alerts take as worth one more message about a problem that was already said (alert.Notifier.Final).
func GaveUp(r observe.Record) bool { return r.State == observe.Failing && r.Reason == ReasonGaveUp }

// blockedOrder is the order in which a blocked object's reasons are preferred when it has several: one state has one reason.
var blockedOrder = []string{ReasonRunning, ReasonNeedsRestart, ReasonInUse, ReasonNameOnly}
