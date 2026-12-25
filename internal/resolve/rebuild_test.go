package resolve

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/minihci/tink/internal/incusapi"
)

type fakeOps struct {
	running bool
	snaps   []string
	fail    map[string]error
	calls   []string
	// hook, when set, runs as each call is recorded (a test ends its context from here).
	hook func(call string)
	// all is calls with the marks among them ("mark", "unmark"): the mark is not a step of the rebuild, so the sequences above do not list it.
	all []string
}

func (f *fakeOps) Mark(string) error {
	f.all = append(f.all, "mark")
	return f.fail["mark"]
}

func (f *fakeOps) Unmark(string) error {
	f.all = append(f.all, "unmark")
	return f.fail["unmark"]
}

func (f *fakeOps) rec(name string) error {
	f.calls = append(f.calls, name)
	f.all = append(f.all, name)
	if f.hook != nil {
		f.hook(name)
	}
	return f.fail[name]
}
func (f *fakeOps) InstanceRunning(string) (bool, error)       { return f.running, f.rec("running") }
func (f *fakeOps) InstanceSnapshots(string) ([]string, error) { return f.snaps, f.rec("snapshots") }
func (f *fakeOps) PullImage(context.Context, string) (string, error) {
	return "abcdef012345", f.rec("pull")
}
func (f *fakeOps) Stop(string) error  { return f.rec("stop") }
func (f *fakeOps) Start(string) error { return f.rec("start") }
func (f *fakeOps) Snapshot(string, string) ([]string, error) {
	return []string{"default/ha-config"}, f.rec("snapshot-volumes")
}
func (f *fakeOps) Rebuild(string, string) error { return f.rec("rebuild") }
func (f *fakeOps) ApplyConfig(Resource) error   { return f.rec("config") }

func (f *fakeOps) seq() string { return strings.Join(f.calls, " > ") }

func rebuildResource(snapshot bool) Resource {
	return Resource{Kind: KindInstance, Name: "ha", Image: "ghcr:x/y@sha256:aa", Update: UpdateRebuild, Snapshot: snapshot}
}

var fixedNow = func() time.Time { return time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC) }

func TestRunRebuild(t *testing.T) {
	boom := errors.New("boom")
	tests := []struct {
		name     string
		ops      fakeOps
		snapshot bool
		wantSeq  string
		wantErr  string // substring; empty means success
	}{
		{"running instance: pull before stop, config after rebuild, restart", fakeOps{running: true}, false,
			"running > snapshots > pull > stop > rebuild > config > start", ""},
		{"stopped instance stays stopped", fakeOps{running: false}, false,
			"running > snapshots > pull > rebuild > config", ""},
		{"volume snapshot happens after the stop, before the rebuild", fakeOps{running: true}, true,
			"running > snapshots > pull > stop > snapshot-volumes > rebuild > config > start", ""},

		// failure table
		{"instance gained snapshots since planning: nothing touched", fakeOps{running: true, snaps: []string{"s0"}}, false,
			"running > snapshots", "gained instance snapshots"},
		{"pull fails: nothing changed, never stopped", fakeOps{running: true, fail: map[string]error{"pull": boom}}, false,
			"running > snapshots > pull", "nothing was changed"},
		{"stop fails: nothing changed", fakeOps{running: true, fail: map[string]error{"stop": boom}}, false,
			"running > snapshots > pull > stop", "nothing was changed"},
		{"volume snapshot fails: restarted on the old image", fakeOps{running: true, fail: map[string]error{"snapshot-volumes": boom}}, true,
			"running > snapshots > pull > stop > snapshot-volumes > start", "restored to its previous state"},
		{"volume snapshot fails and restart fails too", fakeOps{running: true, fail: map[string]error{"snapshot-volumes": boom, "start": errors.New("nostart")}}, true,
			"running > snapshots > pull > stop > snapshot-volumes > start", "restarting ha failed too"},
		{"rebuild fails, previous state restored", fakeOps{running: true, fail: map[string]error{"rebuild": boom}}, false,
			"running > snapshots > pull > stop > rebuild > start", "restored to its previous state"},
		{"rebuild fails and the instance will not start: root may be destroyed", fakeOps{running: true, fail: map[string]error{"rebuild": boom, "start": errors.New("no rootfs")}}, false,
			"running > snapshots > pull > stop > rebuild > start", "may have been destroyed"},
		{"rebuild fails on a stopped instance: nothing to restore", fakeOps{running: false, fail: map[string]error{"rebuild": boom}}, false,
			"running > snapshots > pull > rebuild", "restored to its previous state"},
		{"config fails after rebuild: left stopped, not started", fakeOps{running: true, fail: map[string]error{"config": boom}}, false,
			"running > snapshots > pull > stop > rebuild > config", "left stopped"},
		{"start fails at the end", fakeOps{running: true, fail: map[string]error{"start": boom}}, false,
			"running > snapshots > pull > stop > rebuild > config > start", "starting ha failed"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ops := tc.ops
			var notes []string
			err := runRebuild(context.Background(), &ops, rebuildResource(tc.snapshot), fixedNow, func(f string, a ...any) { notes = append(notes, f) })
			if ops.seq() != tc.wantSeq {
				t.Errorf("calls:\n got  %s\n want %s", ops.seq(), tc.wantSeq)
			}
			switch {
			case tc.wantErr == "" && err != nil:
				t.Errorf("unexpected error: %v", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Errorf("error = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}

func TestHasDataVolume(t *testing.T) {
	root := map[string]string{"type": "disk", "pool": "default", "path": "/"}
	vol := map[string]string{"type": "disk", "pool": "default", "source": "ha-config", "path": "/config"}
	host := map[string]string{"type": "disk", "source": "/srv/media", "path": "/media"}
	nic := map[string]string{"type": "nic", "network": "incusbr0"}
	if hasDataVolume(map[string]map[string]string{"root": root, "eth0": nic}) {
		t.Error("root disk and a NIC are not a data volume (the live mosquitto looks like this)")
	}
	if hasDataVolume(map[string]map[string]string{"root": root, "media": host}) {
		t.Error("a host-path bind mount is not a managed data volume")
	}
	if !hasDataVolume(map[string]map[string]string{"root": root, "config": vol}) {
		t.Error("a custom volume must be detected (the live ha looks like this)")
	}
}

func TestSnapshotName(t *testing.T) {
	var got string
	ops := &namingOps{fakeOps: fakeOps{running: true}, name: &got}
	if err := runRebuild(context.Background(), ops, rebuildResource(true), fixedNow, func(string, ...any) {}); err != nil {
		t.Fatal(err)
	}
	if got != "tink-pre-rebuild-20261004T120000Z" {
		t.Errorf("snapshot name = %q", got)
	}
}

type namingOps struct {
	fakeOps
	name *string
}

func (n *namingOps) Snapshot(_, snapshot string) ([]string, error) {
	*n.name = snapshot
	return []string{"default/ha-config"}, nil
}

// A Ctrl-C reaches a rebuild only where nothing has been changed yet; once the instance is stopped the rebuild is finished, because stopping
// half-way would leave it down on a root filesystem that may already be gone.
func TestRunRebuildInterrupted(t *testing.T) {
	tests := []struct {
		name     string
		running  bool
		endAfter string // the call after which the context ends
		fail     map[string]error
		wantSeq  string
		wantErr  string
	}{
		{"before the pull", true, "snapshots", nil, "running > snapshots", "nothing was changed"},
		{"the pull ends with the context", true, "pull", map[string]error{"pull": context.Canceled}, "running > snapshots > pull", "nothing was changed"},
		{"after the pull, before the stop", false, "pull", nil, "running > snapshots > pull", "nothing was changed"},
		{"after the stop: the rebuild still runs to the end", true, "stop", nil, "running > snapshots > pull > stop > rebuild > config > start", ""},
		{"during the rebuild: config and restart still follow", true, "rebuild", nil, "running > snapshots > pull > stop > rebuild > config > start", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ops := &fakeOps{running: tc.running, fail: tc.fail, hook: func(call string) {
				if call == tc.endAfter {
					cancel()
				}
			}}
			err := runRebuild(ctx, ops, rebuildResource(false), fixedNow, func(string, ...any) {})
			if ops.seq() != tc.wantSeq {
				t.Errorf("calls:\n got  %s\n want %s", ops.seq(), tc.wantSeq)
			}
			switch {
			case tc.wantErr == "" && err != nil:
				t.Errorf("unexpected error: %v", err)
			case tc.wantErr != "":
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("error = %v, want it to contain %q", err, tc.wantErr)
				} else if !errors.Is(err, context.Canceled) {
					t.Errorf("error = %v, want it to wrap context.Canceled", err)
				}
			}
		})
	}
}

// A rebuild keeps the instance stopped for as long as it takes, and the daemon starts a stopped instance that is declared running after two minutes. So
// the rebuild marks the instance before it stops it (internal/working), and clears the mark only when the instance is back in a state the daemon may
// act on: rebuilt and started, or put back as it was. Where the rebuild leaves the instance stopped on purpose, or does not know what state it is in,
// the mark stays and ends by itself.
func TestARebuildMarksTheInstanceBeforeItStopsItAndClearsTheMarkWhenItIsBack(t *testing.T) {
	boom := errors.New("boom")
	unknown := &incusapi.TimeoutError{What: "x", After: time.Second}
	tests := []struct {
		name string
		ops  fakeOps
		snap bool
		want string
	}{
		{"a rebuild that works", fakeOps{running: true}, false, "running > snapshots > pull > mark > stop > rebuild > config > start > unmark"},
		{"a stopped instance is marked too: the daemon would start it", fakeOps{running: false}, false, "running > snapshots > pull > mark > rebuild > config > unmark"},
		{"the pull fails: nothing was stopped, nothing is marked", fakeOps{running: true, fail: map[string]error{"pull": boom}}, false, "running > snapshots > pull"},
		{"the mark cannot be written: nothing is stopped", fakeOps{running: true, fail: map[string]error{"mark": boom}}, false, "running > snapshots > pull > mark"},
		{"the stop fails: nothing was changed, the mark goes", fakeOps{running: true, fail: map[string]error{"stop": boom}}, false, "running > snapshots > pull > mark > stop > unmark"},
		{"the snapshot fails and the instance is started again: the mark goes", fakeOps{running: true, fail: map[string]error{"snapshot-volumes": boom}}, true, "running > snapshots > pull > mark > stop > snapshot-volumes > start > unmark"},
		{"the rebuild fails and the instance is started again: the mark goes", fakeOps{running: true, fail: map[string]error{"rebuild": boom}}, false, "running > snapshots > pull > mark > stop > rebuild > start > unmark"},
		{"the rebuild fails and the instance does not start: the mark stays", fakeOps{running: true, fail: map[string]error{"rebuild": boom, "start": boom}}, false, "running > snapshots > pull > mark > stop > rebuild > start"},
		{"the config fails and the instance is left stopped: the mark stays", fakeOps{running: true, fail: map[string]error{"config": boom}}, false, "running > snapshots > pull > mark > stop > rebuild > config"},
		{"the rebuild is abandoned at its deadline: the mark stays", fakeOps{running: true, fail: map[string]error{"rebuild": unknown}}, false, "running > snapshots > pull > mark > stop > rebuild"},
		{"the last start fails: the mark stays", fakeOps{running: true, fail: map[string]error{"start": boom}}, false, "running > snapshots > pull > mark > stop > rebuild > config > start"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ops := tc.ops
			_ = runRebuild(context.Background(), &ops, rebuildResource(tc.snap), fixedNow, func(string, ...any) {})
			if got := strings.Join(ops.all, " > "); got != tc.want {
				t.Errorf("calls:\n got  %s\n want %s", got, tc.want)
			}
		})
	}
	t.Run("a mark that cannot be written stops the rebuild before anything changed", func(t *testing.T) {
		ops := fakeOps{running: true, fail: map[string]error{"mark": boom}}
		err := runRebuild(context.Background(), &ops, rebuildResource(false), fixedNow, func(string, ...any) {})
		if err == nil || !strings.Contains(err.Error(), "nothing was changed") {
			t.Errorf("got %v", err)
		}
	})
	t.Run("a mark that cannot be cleared is said, and the rebuild is still done", func(t *testing.T) {
		ops := fakeOps{running: true, fail: map[string]error{"unmark": boom}}
		var notes []string
		err := runRebuild(context.Background(), &ops, rebuildResource(false), fixedNow, func(f string, a ...any) { notes = append(notes, fmt.Sprintf(f, a...)) })
		if err != nil {
			t.Fatalf("the rebuild worked: %v", err)
		}
		if !hasLine(notes, "the daemon leaves", "for up to") {
			t.Errorf("want a note that the daemon stays away until the mark ends, got %v", notes)
		}
	})
}
