package resolve

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	incus "github.com/lxc/incus/v7/client"

	"github.com/minihci/tink/internal/incusapi"
	"github.com/minihci/tink/internal/ownership"
)

// outcome is how one resource ended an apply.
type outcome int

const (
	outConverged outcome = iota // already matched
	outChanged                  // differences found and fixed
	outBlocked                  // differences found, deliberately not fixed
	outDeferred                 // left alone on purpose until the next apply, and not a failure (ActionDeferred)
)

// NotConvergedError is returned when apply finished but left resources
// blocked, so a non-zero exit status means "not converged", not just "failed".
type NotConvergedError struct{ Blocked int }

func (e *NotConvergedError) Error() string {
	return fmt.Sprintf("%d resource(s) not converged (BLOCKED or SKIPPED, see above)", e.Blocked)
}

// ApplyPrepared converges a stack that has been prepared (the caller loaded it, qualified its images and built levels from it, and holds the
// connection, so nothing here connects again or builds the graph a second time: Levels changes its input in place and is run once). It
// goes level by level, every resource within a level concurrently, and returns the notes to print (ending with a summary
// line). Resources that error stop the apply after their level, and every one of that level's errors is returned (joined, one per line, in the level's order); a
// resource that is blocked does not, but the final error is a *NotConvergedError.
//
// resources is the whole stack the levels were built from; opts is completed from it where the caller left it unset.
//
// When ctx ends (Ctrl-C), the level in flight is allowed to finish, so a resource is never left half-converged between two of its own
// steps by tink's choice, no further level starts, and the error wraps ctx's error. A guest exec in flight is abandoned at once.
func ApplyPrepared(ctx context.Context, server incus.InstanceServer, resources []Resource, levels [][]Resource, opts PlanOptions) ([]string, error) {
	if opts.env == nil {
		opts.env = newImageEnv(opts.Offline)
	}
	opts = opts.withTargets(resources).WithContext(ctx)
	return applyLevelsReporting(ctx, levels, func(r Resource, note func(string, ...any)) (outcome, error) {
		return applyOne(server, r, opts, note)
	}, opts.progress)
}

type applyFunc func(r Resource, note func(string, ...any)) (outcome, error)

// applyLevels is the apply loop without the daemon, so the blocked-propagation
// and exit-status rules can be tested.
func applyLevels(ctx context.Context, levels [][]Resource, do applyFunc) ([]string, error) {
	return applyLevelsReporting(ctx, levels, do, nil)
}

// applyLevelsReporting is applyLevels with every line also handed to progress as it is known (#318): the result of a resource when it has one, and
// not when the whole apply has ended. The lines it returns are the same ones, in the same order. progress may be nil. It is called with a lock held,
// one line at a time, so what it writes to is never written to by two resources at once.
func applyLevelsReporting(ctx context.Context, levels [][]Resource, do applyFunc, progress func(line string)) ([]string, error) {
	var notes []string
	var mu sync.Mutex
	emit := func(line string) {
		mu.Lock()
		notes = append(notes, line)
		if progress != nil {
			progress(line)
		}
		mu.Unlock()
	}
	note := func(format string, args ...any) { emit(fmt.Sprintf(format, args...)) }

	var converged, changed, blocked, deferred int
	var interrupted bool
	summary := func(failed int) string {
		line := fmt.Sprintf("summary: %d converged, %d changed, %d blocked, %d failed", converged, changed, blocked, failed)
		if deferred > 0 {
			line += fmt.Sprintf(", %d deferred", deferred)
		}
		if interrupted {
			line += ", interrupted: the levels after this point were not applied"
		}
		return line
	}
	// Instances left blocked. Resources that live INSIDE one (files, execs) are
	// skipped; a mere depends_on is not, since that only means "must exist first".
	blockedInstances := map[string]bool{}

	for _, level := range levels {
		if err := ctx.Err(); err != nil {
			interrupted = true
			emit(summary(0))
			return notes, fmt.Errorf("apply interrupted: %w", err)
		}
		outs := make([]outcome, len(level))
		errs := make([]error, len(level))
		var wg sync.WaitGroup
		for i, r := range level {
			wg.Add(1)
			go func(i int, r Resource) {
				defer wg.Done()
				if (r.Kind == KindFile || r.Kind == KindExec) && blockedInstances[r.Instance] {
					note("%s/%s: SKIPPED: instance/%s is not converged", r.Kind, r.Name, r.Instance)
					outs[i] = outBlocked
					return
				}
				outs[i], errs[i] = do(r, note)
			}(i, r)
		}
		wg.Wait()

		failed := 0
		for i, r := range level {
			if errs[i] != nil {
				failed++
				continue
			}
			switch outs[i] {
			case outConverged:
				converged++
			case outChanged:
				changed++
			case outBlocked:
				blocked++
				if r.Kind == KindInstance {
					blockedInstances[r.Name] = true
				}
			case outDeferred:
				deferred++
			}
		}
		if failed > 0 {
			// Every failure of the level, one line each in the level's order, so the count in the summary matches what is reported.
			var failures []error
			for i, err := range errs {
				if err != nil {
					failures = append(failures, fmt.Errorf("%s/%s: %w", level[i].Kind, level[i].Name, err))
					// A change given up on at its deadline is not a failure like the others: it may still be done. Say so apart from the error, which is
					// printed after the notes, and say what that means for the rest of the apply.
					var te *incusapi.TimeoutError
					if errors.As(err, &te) {
						emit(fmt.Sprintf("%s/%s: OUTCOME UNKNOWN: the server did not answer within %s and tink stopped waiting, without cancelling; "+
							"it may be done, still running, or about to finish. Nothing that depends on it was started and no later level was applied. "+
							"Run `tink plan` to see what the server reached", level[i].Kind, level[i].Name, te.After))
					}
				}
			}
			emit(summary(failed))
			return notes, errors.Join(failures...)
		}
	}

	emit(summary(0))
	if blocked > 0 {
		return notes, &NotConvergedError{Blocked: blocked}
	}
	return notes, nil
}

func applyOne(server incus.InstanceServer, r Resource, opts PlanOptions, note func(string, ...any)) (outcome, error) {
	plan, err := planOne(server, r, opts)
	if err != nil {
		return outConverged, err
	}
	for _, w := range plan.Warnings() {
		note("%s/%s: warning: %s", r.Kind, r.Name, w.Detail)
	}
	// A file read from, or written into, a volume says so: "no changes" and "updated" are claims about a place, and the place is not the instance's.
	fileNotes := func() {
		if r.Kind == KindFile {
			for _, n := range plan.Notes() {
				note("%s/%s: %s", r.Kind, r.Name, n.Detail)
			}
		}
	}
	// Keeping the stamps current on an object this stack already owns: an unbound one (it has the owner stamp and no resource stamp yet) gets the
	// resource stamp, and one that has no applied record, or an out-of-date one, gets the record (applied.go). With a real change to make they go in
	// the same call (below); otherwise it is a stamp-only write (adopt.go), and a stamp is not a change, so the object is still "no changes" and nothing
	// is restarted for it, whatever its restart: says.
	unbound := plan.Ownership.State == ownership.Unbound
	recordDue := plan.Ownership.Record != RecordNone && plan.Ownership.Record != RecordCurrent
	switch plan.Action {
	case ActionNone:
		note("%s/%s: no changes", r.Kind, r.Name)
		if unbound || recordDue {
			record, _, _ := appliedRecordFor(r, opts.stack)
			limit := opLimit(opts.opTimeout, false)
			if _, err := incusapi.Bounded(limit, "writing the stamps of "+stampLabel(r), func() (adoptOutcome, error) { return stampObject(server, r, opts.stack, upkeepJob(r, record)) }); err != nil {
				return outConverged, fmt.Errorf("writing the stamps: %w", err)
			}
			if unbound {
				note("%s/%s: wrote its resource stamp %s (a stamp is not a change; nothing was restarted)", r.Kind, r.Name, addressOf(r))
			}
			if record != "" && (unbound || recordDue) {
				note("%s/%s: wrote its applied record (a stamp is not a change; nothing was restarted)", r.Kind, r.Name)
			}
		}
		fileNotes()
		return outConverged, nil
	case ActionDeferred:
		note("%s/%s: deferred until the instance is running (see the warning above)", r.Kind, r.Name)
		return outDeferred, nil
	case ActionBlocked:
		note("%s/%s: BLOCKED: %s", r.Kind, r.Name, strings.Join(details(plan.Blocked()), "; "))
		return outBlocked, nil
	case ActionCreate:
		var first firstStartOutcome
		env := volumeEnv{ctx: opts.ctx, targets: opts.targets, stack: opts.stack, firstStart: opts.firstStart, profiles: opts.profiles, opTimeout: opts.opTimeout,
			helperAuthz: opts.helperAuthz, report: func(_ string, o firstStartOutcome) { first = o }}
		create := func() error { return createOne(server, r, env) }
		if r.Kind == KindInstance {
			// the one step of an ordinary apply that can take minutes without a word: the server fetches the image before it answers
			what := fmt.Sprintf("%s/%s: creating", r.Kind, r.Name)
			if r.Image != "" {
				what += " from " + r.Image + " (the server fetches the image first when it does not have it)"
			}
			step := create
			create = func() error { return opts.slowStep(what, fmt.Sprintf("%s/%s: still creating", r.Kind, r.Name), step) }
		}
		if err := create(); err != nil {
			return outConverged, err
		}
		if r.Kind == KindExec {
			note("%s/%s: ran %v", r.Kind, r.Name, r.Command)
			return outChanged, nil
		}
		if r.declaredStopped() {
			note("%s/%s: created and not started (state: stopped)", r.Kind, r.Name)
		} else {
			note("%s/%s: created", r.Kind, r.Name)
		}
		fileNotes()
		for _, line := range first.lines(r.Name) {
			note("%s", line)
		}
		return outChanged, nil
	case ActionUpdate:
		r = ownedConfig(r, plan.Ownership.State, opts.stack)
		if err := updateOne(server, r, volumeEnv{targets: opts.targets, stack: opts.stack, opTimeout: opts.opTimeout, helperAuthz: opts.helperAuthz}); err != nil {
			return outConverged, err
		}
		if r.Kind == KindInstance && r.Restart {
			note("%s/%s: updated and restarted (%s)", r.Kind, r.Name, strings.Join(plan.Changes, "; "))
			return outChanged, nil
		}
		if r.Kind == KindInstance && !r.Restart && changesEnvironment(plan.Changes) {
			note("%s/%s: updated (%s); its environment changed but it was not restarted, so running processes keep the old values until it is (restart: true does that on apply)", r.Kind, r.Name, strings.Join(plan.Changes, "; "))
			return outChanged, nil
		}
		note("%s/%s: updated (%s)", r.Kind, r.Name, strings.Join(plan.Changes, "; "))
		fileNotes()
		return outChanged, nil
	case ActionRebuild:
		r = ownedConfig(r, plan.Ownership.State, opts.stack)
		ctx := opts.context()
		if err := lockRebuild(ctx); err != nil {
			return outConverged, err
		}
		defer unlockRebuild()
		ops := incusRebuildOps{server: scopedServer(server, r), env: opts.env, opTimeout: opts.opTimeout, stack: opts.stack, project: r.Project}
		if err := runRebuild(ctx, ops, r, time.Now, note); err != nil {
			return outConverged, err
		}
		return outChanged, nil
	}
	return outConverged, nil
}

// changesEnvironment reports whether any planned change is to an environment.* config key.
func changesEnvironment(changes []string) bool {
	for _, c := range changes {
		if strings.HasPrefix(c, "config.environment.") {
			return true
		}
	}
	return false
}

// WithProgress has an apply hand each line to say as it is known, and not only in the list it returns at the end (#318). say is called with one
// line at a time, never by two resources at once.
func (o PlanOptions) WithProgress(say func(line string)) PlanOptions {
	o.progress = say
	return o
}

// defaultTick is how often a slow step says it is still going.
const defaultTick = 30 * time.Second

// slowStep runs a step that can take minutes, saying so to whoever listens to the apply's progress: started when it starts, and still (with the time
// so far) every tick while it runs. These lines are only for a person watching: they are not results, and are not in the list an apply returns. With
// no listener it is the step and nothing else.
func (o PlanOptions) slowStep(started, still string, step func() error) error {
	if o.progress == nil {
		return step()
	}
	var mu sync.Mutex
	done := false
	say := func(line string) {
		mu.Lock()
		defer mu.Unlock()
		if !done {
			o.progress(line)
		}
	}
	say(started)
	tick := o.tick
	if tick <= 0 {
		tick = defaultTick
	}
	begun := time.Now()
	stop := make(chan struct{})
	go func() {
		t := time.NewTicker(tick)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				say(fmt.Sprintf("%s (%s so far)", still, time.Since(begun).Round(time.Second)))
			}
		}
	}()
	err := step()
	close(stop)
	mu.Lock()
	done = true
	mu.Unlock()
	return err
}
