package daemon

import (
	"context"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"github.com/minihci/tink/internal/applied"
	"github.com/minihci/tink/internal/drift"
	"github.com/minihci/tink/internal/helper"
	"github.com/minihci/tink/internal/observe"
	"github.com/minihci/tink/internal/ownership"
)

func TestAPassThatNamesAnInstantIsFollowedByOneThen(t *testing.T) {
	h := &harness{s: newStream(), log: &logs{}, done: make(chan struct{})}
	var asked atomic.Int32
	h.r = &Reconciler{
		Watch:     h.s.watch,
		Reconcile: func(context.Context) []observe.Result { h.passes.Add(1); return nil },
		// the first pass asks to be run again soon, the later ones do not
		Again: func() time.Duration {
			if asked.Add(1) == 1 {
				return 30 * time.Millisecond
			}
			return 0
		},
		Debounce: 10 * time.Millisecond, Resync: time.Hour, Backoff: 5 * time.Millisecond,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = h.r.Run(ctx) }()
	eventually(t, "a second pass with no event and no resync", func() bool { return h.passes.Load() == 2 })
	time.Sleep(100 * time.Millisecond)
	if got := h.passes.Load(); got != 2 {
		t.Errorf("passes = %d: a pass that names no instant is not followed by another", got)
	}
}

func TestAReconcilerMayNameItsOwnWakeSet(t *testing.T) {
	h := &harness{s: newStream(), log: &logs{}, done: make(chan struct{})}
	h.r = &Reconciler{
		Watch:     h.s.watch,
		Reconcile: func(context.Context) []observe.Result { h.passes.Add(1); return nil },
		Wakes:     func(action string) bool { return action == "instance-started" },
		Debounce:  10 * time.Millisecond, Resync: time.Hour, Backoff: 5 * time.Millisecond,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = h.r.Run(ctx) }()
	eventually(t, "the first pass", func() bool { return h.passes.Load() == 1 })
	h.s.emit("instance-updated")
	time.Sleep(60 * time.Millisecond)
	if got := h.passes.Load(); got != 1 {
		t.Errorf("passes = %d: an event outside the reconciler's own set starts no pass", got)
	}
	h.s.emit("instance-started")
	eventually(t, "a pass for an event in its set", func() bool { return h.passes.Load() == 2 })
}

func TestWhatCanMakeAnObjectDifferWakesTheDriftPass(t *testing.T) {
	for _, a := range []string{"instance-created", "instance-updated", "instance-started", "instance-stopped", "instance-shutdown", "instance-restored",
		"profile-updated", "storage-volume-updated", "network-updated", "network-acl-updated"} {
		if !WakesDrift(a) {
			t.Errorf("%s can make an object differ from what was applied, or end a difference", a)
		}
	}
	for _, a := range []string{"instance-file-retrieved", "instance-file-pushed", "instance-exec", "instance-console", "image-created", "storage-volume-snapshot-created", "operation-created"} {
		if WakesDrift(a) {
			t.Errorf("%s changes nothing a record holds", a)
		}
	}
}

func TestAPassThatCouldNotLookKeepsWhatTheLastOneFound(t *testing.T) {
	object := observe.Result{What: observe.WhatDeclared, Resource: "instance/default/web", State: observe.Drifted, Reason: drift.ReasonPaused}
	h := startWith(t, &Live{}, object, observe.Result{What: observe.WhatDeclared, State: observe.Converged})
	eventually(t, "the first pass recorded", func() bool { return len(h.states()) == 2 })
	since := h.states()[1].Since

	h.result.Store([]observe.Result{{What: observe.WhatDeclared, State: observe.Failing, Reason: drift.ReasonCannotRead}})
	h.s.emit("instance-updated")
	eventually(t, "the failed pass recorded", func() bool { return h.states()[0].State == observe.Failing })
	got := h.states()
	if len(got) != 2 || got[1].Resource != "instance/default/web" || got[1].State != observe.Drifted || !got[1].Since.Equal(since.Time) {
		t.Errorf("a pass that could not read the server says so and forgets nothing: %+v", got)
	}

	h.result.Store([]observe.Result{{What: observe.WhatDeclared, State: observe.Converged}})
	h.s.emit("instance-updated")
	eventually(t, "a pass that looked and found nothing", func() bool { return len(h.states()) == 1 })
}

func TestARestartIsInTheLog(t *testing.T) {
	h := startWith(t, &Live{}, observe.Result{What: observe.WhatDeclared, Resource: "instance/default/web", State: observe.Converged, Restarted: true})
	eventually(t, "the line", func() bool { return strings.Contains(h.log.text(), "started it again") })
	if ev := h.events(); len(ev) != 1 || ev[0].Event != observe.Restarted {
		t.Errorf("and in the events: %+v", ev)
	}
}

// driftServer is one instance that a stack owns, with a limit somebody changed by hand. It embeds the interface, so a call the test does not expect panics.
type driftServer struct {
	drift.Server
	mu     sync.Mutex
	inst   api.Instance
	writes int
}

func newDriftServer() *driftServer {
	built, _ := applied.Build(applied.Input{Config: map[string]string{"limits.cpu": "2"}, RunState: applied.Running, Withhold: func(string) bool { return false }})
	rec := applied.Encode(built)
	return &driftServer{inst: api.Instance{Name: "web", Project: "default", Type: "container", Status: "Running", InstancePut: api.InstancePut{Config: map[string]string{
		ownership.Key: "lab", ownership.ResourceKey: "instance/default/web", ownership.AppliedKey: rec, "limits.cpu": "4"}}}}
}

func (s *driftServer) Instances() ([]api.Instance, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return []api.Instance{s.inst}, nil
}
func (s *driftServer) Profiles() ([]api.Profile, error)       { return nil, nil }
func (s *driftServer) Volumes() ([]drift.Volume, error)       { return nil, nil }
func (s *driftServer) Networks() ([]api.Network, error)       { return nil, nil }
func (s *driftServer) NetworkACLs() ([]api.NetworkACL, error) { return nil, nil }
func (s *driftServer) LiveUpdatable() (drift.LiveUpdatable, error) {
	return func(string, bool) bool { return true }, nil
}
func (s *driftServer) Instance(string, string) (*api.Instance, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.inst
	return &c, nil
}
func (s *driftServer) ChangeInstance(_, _ string, change func(api.Instance) (api.InstancePut, bool)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if put, ok := change(s.inst); ok {
		s.inst.InstancePut = put
		s.writes++
	}
	return nil
}
func (s *driftServer) cpu() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inst.Config["limits.cpu"]
}

// documents collects what a publisher writes.
type documents struct {
	mu      sync.Mutex
	written []string
}

func (d *documents) publisher() *helper.Publisher {
	return &helper.Publisher{NoMarker: true, Heartbeat: time.Hour, Patch: func(c map[string]string) error {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.written = append(d.written, c[helper.StatusKey])
		return nil
	}}
}

func (d *documents) last(t *testing.T) helper.Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.written) == 0 {
		return helper.Status{}
	}
	st, err := helper.Parse(d.written[len(d.written)-1])
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func runDrift(t *testing.T, o *DriftOptions, docs *documents) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, io.Discard, RunOptions{Drift: o, RestartBackoff: time.Millisecond, Status: &StatusOptions{Publisher: docs.publisher(), Interval: 5 * time.Millisecond}})
	}()
	t.Cleanup(func() { cancel(); <-done })
}

func TestTheDaemonPutsBackWhatDiffersAndSaysSo(t *testing.T) {
	srv, docs := newDriftServer(), &documents{}
	// no grace period worth waiting for in a test: the corrector's own tests cover it
	runDrift(t, &DriftOptions{Server: srv, Mode: drift.Correct, After: time.Millisecond, Watch: newStream().watch, Resync: 20 * time.Millisecond, Debounce: 5 * time.Millisecond}, docs)
	eventually(t, "the limit put back", func() bool { return srv.cpu() == "2" })
	eventually(t, "a healed event in the document", func() bool {
		st := docs.last(t)
		return len(st.Events) == 1 && st.Events[0].Event == observe.Healed && st.Events[0].Resource == "instance/default/web"
	})
	eventually(t, "only the pass itself in the states", func() bool {
		st := docs.last(t)
		return len(st.States) == 1 && st.States[0].What == observe.WhatDeclared && st.States[0].Resource == "" && st.States[0].State == observe.Converged
	})
	if srv.writes != 1 {
		t.Errorf("one write, and the passes after it write nothing: %d", srv.writes)
	}
}

func TestAPausedDaemonWritesNothingAndItsDocumentSaysUntilWhen(t *testing.T) {
	srv, docs := newDriftServer(), &documents{}
	until := time.Now().Add(time.Hour)
	var paused atomic.Bool
	paused.Store(true)
	runDrift(t, &DriftOptions{Server: srv, Mode: drift.Correct, After: time.Millisecond, Watch: newStream().watch, Resync: 20 * time.Millisecond, Debounce: 5 * time.Millisecond,
		Pause: func() (string, error) {
			if paused.Load() {
				return helper.PauseValue(until), nil
			}
			return "", nil
		}}, docs)
	eventually(t, "the drifted state and the pause in the document", func() bool {
		st := docs.last(t)
		for _, r := range st.States {
			if r.Resource == "instance/default/web" && r.State == observe.Drifted && r.Reason == drift.ReasonPaused {
				return st.PausedUntil.Equal(until.Truncate(time.Second))
			}
		}
		return false
	})
	if srv.cpu() != "4" {
		t.Fatal("a paused daemon puts nothing back")
	}
	paused.Store(false)
	eventually(t, "the limit put back once the pause is gone", func() bool { return srv.cpu() == "2" })
	eventually(t, "a document that no longer says paused", func() bool { return docs.last(t).PausedUntil.IsZero() })
}

func TestAReportOnlyDaemonWritesNothing(t *testing.T) {
	srv, docs := newDriftServer(), &documents{}
	runDrift(t, &DriftOptions{Server: srv, Mode: drift.Report, After: time.Millisecond, Watch: newStream().watch, Resync: 20 * time.Millisecond, Debounce: 5 * time.Millisecond}, docs)
	eventually(t, "the drifted state in the document", func() bool {
		for _, r := range docs.last(t).States {
			if r.Resource == "instance/default/web" && r.State == observe.Drifted && r.Reason == drift.ReasonReportOnly {
				return true
			}
		}
		return false
	})
	time.Sleep(60 * time.Millisecond)
	if srv.cpu() != "4" || srv.writes != 0 {
		t.Errorf("report only: nothing is written (%d writes)", srv.writes)
	}
}
