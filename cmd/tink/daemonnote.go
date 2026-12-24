package main

import (
	"fmt"
	"io"
	"time"

	incus "github.com/lxc/incus/v7/client"

	"github.com/minihci/tink/internal/helper"
	"github.com/minihci/tink/internal/observe"
	"github.com/minihci/tink/internal/resolve"
)

// noteDaemon ends `plan` with what the daemon did and could not do about the objects this stack declares, read from the status document the daemon
// publishes (internal/helper), the way the helper's health is. A plan compares the declaration with the server; the daemon compares the server with
// what was applied, all the time. So a plan that says "no changes" a minute after the daemon put a limit back would hide that someone changed it, and one
// that says "would update" would not say that the daemon is already waiting to. The lines are:
//
//   - the pause, when the daemon is under one;
//   - each object of this stack that is not as applied: drifted (waiting, paused, told to leave it), blocked (it cannot put it back) or failing (it tried);
//   - what it put back and what it started again in the last day (planEventsFor), the most recent of each, from the short list of events it keeps.
//     `tink helper status` prints the whole list.
//
// They are information: none is a change, and none changes the exit status. Nothing is said when the daemon has nothing to say, when there is no helper,
// or when the helper is down (the note about the helper says that, and what a stopped daemon last saw is not news).
func noteDaemon(out io.Writer, server incus.InstanceServer, now time.Time, resources []resolve.Resource) {
	found, err := helper.Find(server)
	if err != nil || len(found) == 0 {
		return
	}
	mine := resolve.Addresses(resources)
	for _, r := range judgeHelpers(server, found, now) {
		if r.Status == nil || r.Health == helper.Down {
			continue
		}
		if end := r.Found.PausedUntil(now); !end.IsZero() {
			fmt.Fprintf(out, "daemon: paused until %s (%s left): it reports what differs and puts nothing back (tink daemon resume ends it)\n", end.Format("2006-01-02 15:04 MST"), roundAge(end.Sub(now)))
		} else if end := r.Status.Paused(now); !end.IsZero() {
			fmt.Fprintf(out, "daemon: paused until %s (%s left): it reports what differs and puts nothing back (tink daemon resume ends it)\n", end.Format("2006-01-02 15:04 MST"), roundAge(end.Sub(now)))
		}
		for _, rec := range r.Status.States {
			if rec.What != observe.WhatDeclared || !mine[rec.Resource] || rec.State == observe.Converged {
				continue
			}
			line := fmt.Sprintf("daemon: %s is %s", rec.Resource, rec.State)
			if rec.Reason != "" {
				line += ": " + rec.Reason
			}
			fmt.Fprintln(out, line+sinceText(rec, now))
		}
		// the most recent of each event for each object, in the order the daemon did them, and how often it is in the list
		type key struct{ event, resource string }
		last, times := map[key]int{}, map[key]int{}
		for i, e := range r.Status.Events {
			if e.What == observe.WhatDeclared && mine[e.Resource] && recent(e, now) {
				k := key{e.Event, e.Resource}
				last[k] = i
				times[k]++
			}
		}
		for i, e := range r.Status.Events {
			k := key{e.Event, e.Resource}
			if n, ok := last[k]; !ok || n != i || e.What != observe.WhatDeclared {
				continue
			}
			what := "put back " + e.Resource
			if e.Event == observe.Restarted {
				what = "started " + e.Resource + " again"
			}
			when := fmt.Sprintf("%s (%s ago", e.At.Format("2006-01-02 15:04 MST"), roundAge(now.Sub(e.At.Time)))
			if times[k] > 1 {
				when += fmt.Sprintf("; %d times in the last day", times[k])
			}
			when += ")"
			fmt.Fprintf(out, "daemon: %s, %s\n", what, when)
		}
	}
}

// planEventsFor is how far back `plan` repeats what the daemon did. The daemon keeps its last 20 events for as long as nothing pushes them out, and a
// plan that repeated a correction from last month every time would bury the one from this morning.
const planEventsFor = 24 * time.Hour

// recent says an event is one `plan` repeats: it says when it happened, and that is within planEventsFor.
func recent(e observe.Event, now time.Time) bool {
	return !e.At.IsZero() && now.Sub(e.At.Time) <= planEventsFor
}
