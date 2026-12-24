package resolve

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"github.com/minihci/tink/internal/applied"
	"github.com/minihci/tink/internal/ownership"
	"github.com/minihci/tink/internal/working"
)

// `state:` (#145) declares how an instance runs, and `heal:` lets a resource opt out of the daemon's correction with a reason (#313). Both are in the
// applied record, because the daemon that corrects drift reads the object and has no stack file.

func TestStateIsRunningOrStoppedAndOnlyOnAnInstance(t *testing.T) {
	rs := loadStackText(t, "kind: instance\nname: web\nimage: i\nstate: stopped\n---\nkind: instance\nname: api\nimage: i\n---\nkind: instance\nname: db\nimage: i\nstate: running\n")
	if got := find(t, rs, "web").State; got != StateStopped {
		t.Errorf("web: got %q", got)
	}
	if find(t, rs, "api").declaredStopped() || find(t, rs, "db").declaredStopped() {
		t.Error("an instance is declared running unless it says stopped")
	}
	for text, want := range map[string]string{
		"kind: instance\nname: web\nimage: i\nstate: paused\n":                   `state must be "running" or "stopped"`,
		"kind: profile\nname: web\nstate: stopped\n":                             `does not use field "State"`,
		"kind: instance\nname: web\nimage: i\nstate: stopped\nrestart: true\n":   "restart: true",
		"kind: instance\nname: web\nimage: i\nstate: stopped\nephemeral: true\n": "ephemeral",
	} {
		if got := loadErr(t, text); !strings.Contains(got, want) {
			t.Errorf("%q:\n got  %s\n want it to contain %q", text, got, want)
		}
	}
}

func TestHealNoneNeedsAReasonAndAKindThatIsCorrected(t *testing.T) {
	for _, kind := range []string{"instance", "profile", "storage-volume", "network", "network-acl"} {
		text := "kind: " + kind + "\nname: web\nheal:\n  none: tuned by hand while testing\n"
		switch kind {
		case "instance":
			text += "image: i\n"
		case "storage-volume":
			text += "pool: default\nbackup:\n  none: a test\n"
		}
		rs := loadStackText(t, text)
		if got := find(t, rs, "web").HealNone; got != "tuned by hand while testing" {
			t.Errorf("%s: got %q", kind, got)
		}
	}
	for text, want := range map[string]string{
		"kind: instance\nname: web\nimage: i\nheal:\n  none: \"\"\n":                         "heal: none needs a reason",
		"kind: instance\nname: web\nimage: i\nheal: {}\n":                                    "heal: none needs a reason",
		"kind: instance\nname: web\nimage: i\nheal:\n  some: thing\n":                        "some",
		"kind: project\nname: web\nheal:\n  none: because\n":                                 `does not use field "HealNone"`,
		"kind: file\nname: web\ninstance: x\npath: /x\ncontent: x\nheal:\n  none: because\n": `does not use field "HealNone"`,
	} {
		if got := loadErr(t, text); !strings.Contains(got, want) {
			t.Errorf("%q:\n got  %s\n want it to contain %q", text, got, want)
		}
	}
}

func TestTheRecordOfAnInstanceSaysHowItIsDeclaredToRunAndWhetherItOptsOut(t *testing.T) {
	read := func(r Resource) applied.Record {
		t.Helper()
		text, _, ok := appliedRecordFor(r, "lab")
		if !ok {
			t.Fatal("no record")
		}
		rec, err := applied.Parse(text)
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	r := stampedResource(KindInstance)
	if got := read(r).State; got != applied.Running {
		t.Errorf("an instance that says nothing is declared running, and its record says so: got %q", got)
	}
	r.State = StateStopped
	if got := read(r).State; got != applied.Stopped {
		t.Errorf("declared stopped: got %q", got)
	}
	r.HealNone = "because"
	if rec := read(r); !rec.OptsOut() || rec.Heal.None != "because" {
		t.Errorf("the opt-out and its reason are in the record: %+v", rec.Heal)
	}
	for _, kind := range []Kind{KindProfile, KindStorageVolume, KindNetwork, KindNetworkACL} {
		if got := read(stampedResource(kind)).State; got != "" {
			t.Errorf("%s: only an instance runs, got state %q", kind, got)
		}
	}
}

func TestAnInstanceDeclaredStoppedIsPlannedAStopAndNeverAStart(t *testing.T) {
	plan := func(declared, live string) PlannedResource {
		t.Helper()
		f := newOwnFake()
		r := f.seed(KindInstance, stampedHere)
		r.State = declared
		f.instances["p"].Status = live
		if rec, _, ok := appliedRecordFor(r, "lab"); ok {
			f.instances["p"].Config[ownership.AppliedKey] = rec
		}
		p, err := planOne(f, r, PlanOptions{Offline: true, stack: "lab"})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := plan(StateStopped, "Running"); p.Action != ActionUpdate || !hasLine(p.Changes, "state: Running -> Stopped (stop)") {
		t.Errorf("declared stopped and running: got %v %v", p.Action, p.Changes)
	}
	if p := plan(StateStopped, "Stopped"); p.Action != ActionNone {
		t.Errorf("declared stopped and stopped is no change: got %v %v", p.Action, p.Changes)
	}
	if p := plan("", "Stopped"); p.Action != ActionUpdate || !hasLine(p.Changes, "state: Stopped -> Running (start)") {
		t.Errorf("declared running and stopped: got %v %v", p.Action, p.Changes)
	}
	if p := plan("", "Running"); p.Action != ActionNone {
		t.Errorf("declared running and running is no change: got %v %v", p.Action, p.Changes)
	}
}

func TestApplyStopsAnInstanceDeclaredStoppedAndCreatesOneWithoutStartingIt(t *testing.T) {
	t.Setenv("INCUS_CONF", t.TempDir())
	t.Run("update", func(t *testing.T) {
		f := newOwnFake()
		r := f.seed(KindInstance, stampedHere)
		r.State = StateStopped
		if _, err := applyOne(f, r, PlanOptions{Offline: true, stack: "lab"}, quiet); err != nil {
			t.Fatal(err)
		}
		if len(f.stateChanges) != 1 || f.stateChanges[0] != "stop p" {
			t.Errorf("want one stop, got %v", f.stateChanges)
		}
		rec, err := applied.Parse(f.instances["p"].Config[ownership.AppliedKey])
		if err != nil || rec.State != applied.Stopped {
			t.Errorf("the record written with the change says stopped: %+v %v", rec, err)
		}
	})
	t.Run("create", func(t *testing.T) {
		f := newOwnFake()
		f.aliases["local-image"] = "fp0"
		f.images["fp0"] = &api.Image{Fingerprint: "fp0"}
		r := stampedResource(KindInstance)
		r.Image, r.State = "local-image", StateStopped
		if err := createOne(f, r, volumeEnv{targets: map[string]Resource{}, stack: "lab"}); err != nil {
			t.Fatal(err)
		}
		if len(f.stateChanges) != 0 {
			t.Errorf("an instance declared stopped is created and not started, got %v", f.stateChanges)
		}
	})
}

// A stopped instance is exported as declared stopped, so that the stack it gives plans as no changes and does not start it.
func TestAStoppedInstanceIsExportedAsDeclaredStopped(t *testing.T) {
	inst := kumaInstance()
	inst.Status, inst.StatusCode = "Stopped", api.Stopped
	res, err := Export(&exportServer{inst: inst, volCfg: map[string]string{}}, ExportOptions{Project: "tink-play", Instances: []string{"kuma-play"}, Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.YAML, "\nstate: stopped\n") {
		t.Errorf("a stopped instance must be exported with state: stopped:\n%s", res.YAML)
	}
	if !res.Verified {
		t.Errorf("must plan as no changes: %+v", res.Plans)
	}
	running, _ := Export(&exportServer{inst: kumaInstance(), volCfg: map[string]string{}}, ExportOptions{Project: "tink-play", Instances: []string{"kuma-play"}, Offline: true})
	if strings.Contains(running.YAML, "state:") {
		t.Errorf("a running instance says nothing about it:\n%s", running.YAML)
	}
}

func TestPlanSaysThatAResourceOptsOutAndWhy(t *testing.T) {
	f := newOwnFake()
	r := f.seed(KindProfile, stampedHere)
	r.HealNone = "tuned by hand while testing"
	p, err := planKind(f, r, PlanOptions{Offline: true, stack: "lab"})
	if err != nil {
		t.Fatal(err)
	}
	if notes := details(p.Notes()); !hasLine(notes, "does not correct it", "tuned by hand while testing") {
		t.Errorf("want a note with the reason, got %v", notes)
	}
	if p.Action != ActionNone {
		t.Errorf("opting out is not a change: %v", p.Action)
	}
}

// A new instance exists, configured and stopped, while its files are placed before its first start, and the daemon would start a stopped instance that is
// declared running. So the creation request carries the mark that says tink is working on it, and the mark goes once the instance has been started (or,
// for one declared stopped, once it is as declared).
func TestANewInstanceIsMarkedFromItsCreationRequestUntilItHasBeenStarted(t *testing.T) {
	t.Setenv("INCUS_CONF", t.TempDir())
	create := func(t *testing.T, state string, startFails bool) *creationFake {
		t.Helper()
		f := &creationFake{ownFake: newOwnFake()}
		f.aliases["local-image"] = "fp0"
		f.images["fp0"] = &api.Image{Fingerprint: "fp0"}
		if startFails {
			f.stateErr = errors.New("it does not start")
		}
		r := stampedResource(KindInstance)
		r.Image, r.State = "local-image", state
		err := createOne(f, r, volumeEnv{targets: map[string]Resource{}, stack: "lab", opTimeout: time.Second})
		if (err != nil) != startFails {
			t.Fatalf("err = %v", err)
		}
		return f
	}
	t.Run("started", func(t *testing.T) {
		f := create(t, "", false)
		if !working.Held(f.requested, time.Now()) {
			t.Errorf("the creation request must carry the mark: %v", f.requested)
		}
		if _, still := f.instances["p"].Config[working.Key]; still {
			t.Error("the mark must be cleared once the instance has been started")
		}
	})
	t.Run("declared stopped", func(t *testing.T) {
		f := create(t, StateStopped, false)
		if _, still := f.instances["p"].Config[working.Key]; still {
			t.Error("an instance declared stopped is as declared once it is configured: the mark must be cleared")
		}
	})
	t.Run("the start fails", func(t *testing.T) {
		f := create(t, "", true)
		if !working.Held(f.instances["p"].Config, time.Now()) {
			t.Error("an instance whose creation did not finish keeps the mark, which ends by itself")
		}
	})
	t.Run("a stack with no name", func(t *testing.T) {
		f := &creationFake{ownFake: newOwnFake()}
		f.aliases["local-image"] = "fp0"
		f.images["fp0"] = &api.Image{Fingerprint: "fp0"}
		r := stampedResource(KindInstance)
		r.Image = "local-image"
		if err := createOne(f, r, volumeEnv{targets: map[string]Resource{}}); err != nil {
			t.Fatal(err)
		}
		if _, has := f.requested[working.Key]; has || len(f.patches) != 0 {
			t.Errorf("nothing of a stack with no name carries a record, so the daemon never acts on it and there is nothing to mark: %v %v", f.requested, f.patches)
		}
	})
}
