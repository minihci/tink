// Package working is how tink tells its own daemon "I am working on this object, leave it alone".
//
// The daemon starts a stopped instance that is declared running, and puts back what differs from the applied record, once that has lasted two minutes
// (internal/drift). Some of tink's own work keeps an instance in such a state for longer: a new instance exists, configured and stopped, while its
// files are placed before its first start; a rebuild stops the instance, snapshots its volumes, replaces its root filesystem and starts it again. A
// daemon that started the instance in the middle would break the very thing that was being done.
//
// So whoever does such work marks the object first, in the same write that creates it or in a write of its own, and clears the mark when it is done.
// The mark is one outcome key (Key) holding the instant it ends, so that a tink that crashed, or lost its connection, does not keep the daemon away for
// ever: the mark ends by itself after For. The daemon reads it on the object it is about to touch and reports the object as skipped while it holds.
//
// It is an outcome key (what ran wrote it), so nothing declares it, a plan never reports it and never takes it back, and the applied record does not
// list it. The package imports only ownership and instant, so the resolver and the daemon can both use it.
package working

import (
	"time"

	"github.com/minihci/tink/internal/instant"
	"github.com/minihci/tink/internal/ownership"
)

// Key is the config key of the mark, on the object tink is working on.
const Key = ownership.OutcomePrefix + "working"

// For is how long a mark holds when nothing clears it. It is longer than the longest sequence tink runs on a stopped instance: a stop (5 minutes at
// most), a rebuild (30) and a start (5), each bounded by the resolver's own deadlines.
const For = time.Hour

// Value is the mark's value for work that may last until end.
func Value(end time.Time) string { return instant.Format(end) }

// Mark is config with a mark written at now, as a new map.
func Mark(config map[string]string, now time.Time) map[string]string {
	out := make(map[string]string, len(config)+1)
	for k, v := range config {
		out[k] = v
	}
	out[Key] = Value(now.Add(For))
	return out
}

// Clear is the merge that removes the mark: Incus drops a key that is written with an empty value (measured on Incus 7.8 with a PATCH, L-2026-12-24).
func Clear() map[string]string { return map[string]string{Key: ""} }

// Held says tink is working on the object that carries config, at now: it carries a mark that has not ended. A value that cannot be read is no mark, and
// neither is one that ends further ahead than tink ever writes (a hand-written far date would otherwise be a mark that never ends).
func Held(config map[string]string, now time.Time) bool {
	raw, ok := config[Key]
	if !ok {
		return false
	}
	end, err := instant.Parse(raw)
	if err != nil {
		return false
	}
	return now.Before(end) && !end.After(now.Add(For))
}
