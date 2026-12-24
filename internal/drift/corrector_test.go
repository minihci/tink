package drift

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"github.com/minihci/tink/internal/applied"
	"github.com/minihci/tink/internal/observe"
	"github.com/minihci/tink/internal/ownership"
	"github.com/minihci/tink/internal/working"
)

// fake is a server in memory. It counts every write and every start, which is what most of these tests are about.
type fake struct {
	instances map[string]*api.Instance // "project/name"
	profiles  map[string]*api.Profile
	volumes   map[string]*Volume // "project/pool/name"
	networks  map[string]*api.Network
	acls      map[string]*api.NetworkACL

	writes []string // "instance default/web", in order
	starts []string
	reads  int // single-object reads

	listErr, updateErr, startErr error
	// crashes makes a start work and the instance stop again at once
	crashes bool
	// beforeWrite runs between the read of one object and its write: what somebody else did meanwhile
	beforeRead func()
}

func newFake() *fake {
	return &fake{instances: map[string]*api.Instance{}, profiles: map[string]*api.Profile{}, volumes: map[string]*Volume{}, networks: map[string]*api.Network{}, acls: map[string]*api.NetworkACL{}}
}

func (f *fake) Instances() ([]api.Instance, error) {
	var out []api.Instance
	for _, i := range f.instances {
		out = append(out, *i)
	}
	return out, f.listErr
}
func (f *fake) Profiles() ([]api.Profile, error) {
	var out []api.Profile
	for _, p := range f.profiles {
		out = append(out, *p)
	}
	return out, f.listErr
}
func (f *fake) Volumes() ([]Volume, error) {
	var out []Volume
	for _, v := range f.volumes {
		out = append(out, *v)
	}
	return out, f.listErr
}
func (f *fake) Networks() ([]api.Network, error) {
	var out []api.Network
	for _, n := range f.networks {
		out = append(out, *n)
	}
	return out, f.listErr
}
func (f *fake) NetworkACLs() ([]api.NetworkACL, error) {
	var out []api.NetworkACL
	for _, a := range f.acls {
		out = append(out, *a)
	}
	return out, f.listErr
}
func (f *fake) LiveUpdatable() (LiveUpdatable, error) { return liveKeys, nil }

func (f *fake) read() {
	f.reads++
	if f.beforeRead != nil {
		f.beforeRead()
	}
}

func (f *fake) Instance(project, name string) (*api.Instance, error) {
	f.read()
	i, ok := f.instances[project+"/"+name]
	if !ok {
		return nil, errors.New("not found")
	}
	c := *i
	return &c, nil
}
func (f *fake) ChangeInstance(project, name string, change func(api.Instance) (api.InstancePut, bool)) error {
	cur, err := f.Instance(project, name)
	if err != nil {
		return err
	}
	put, ok := change(*cur)
	if !ok {
		return nil
	}
	f.writes = append(f.writes, "instance "+project+"/"+name)
	if f.updateErr != nil {
		return f.updateErr
	}
	f.instances[project+"/"+name].InstancePut = put
	return nil
}
func (f *fake) Profile(project, name string) (*api.Profile, error) {
	f.read()
	c := *f.profiles[project+"/"+name]
	return &c, nil
}
func (f *fake) ChangeProfile(project, name string, change func(api.Profile) (api.ProfilePut, bool)) error {
	cur, _ := f.Profile(project, name)
	put, ok := change(*cur)
	if !ok {
		return nil
	}
	f.writes = append(f.writes, "profile "+project+"/"+name)
	f.profiles[project+"/"+name].ProfilePut = put
	return f.updateErr
}
func (f *fake) Volume(project, pool, name string) (*api.StorageVolume, error) {
	f.read()
	c := f.volumes[project+"/"+pool+"/"+name].StorageVolume
	return &c, nil
}
func (f *fake) ChangeVolume(project, pool, name string, change func(api.StorageVolume) (api.StorageVolumePut, bool)) error {
	cur, _ := f.Volume(project, pool, name)
	put, ok := change(*cur)
	if !ok {
		return nil
	}
	f.writes = append(f.writes, "storage-volume "+project+"/"+pool+"/"+name)
	f.volumes[project+"/"+pool+"/"+name].StorageVolumePut = put
	return f.updateErr
}
func (f *fake) Network(name string) (*api.Network, error) {
	f.read()
	c := *f.networks[name]
	return &c, nil
}
func (f *fake) ChangeNetwork(name string, change func(api.Network) (api.NetworkPut, bool)) error {
	cur, _ := f.Network(name)
	put, ok := change(*cur)
	if !ok {
		return nil
	}
	f.writes = append(f.writes, "network "+name)
	f.networks[name].NetworkPut = put
	return f.updateErr
}
func (f *fake) NetworkACL(name string) (*api.NetworkACL, error) {
	f.read()
	c := *f.acls[name]
	return &c, nil
}
func (f *fake) ChangeNetworkACL(name string, change func(api.NetworkACL) (api.NetworkACLPut, bool)) error {
	cur, _ := f.NetworkACL(name)
	put, ok := change(*cur)
	if !ok {
		return nil
	}
	f.writes = append(f.writes, "network-acl "+name)
	f.acls[name].NetworkACLPut = put
	return f.updateErr
}
func (f *fake) StartInstance(project, name string) error {
	f.starts = append(f.starts, project+"/"+name)
	if f.startErr != nil {
		return f.startErr
	}
	if !f.crashes {
		f.instances[project+"/"+name].Status = "Running"
	}
	return nil
}

// stamped is config as an apply of stack "lab" left it on the object at address: both stamps and the record of in.
func stamped(address string, in applied.Input, more map[string]string) map[string]string {
	cfg := map[string]string{ownership.Key: "lab", ownership.ResourceKey: address, ownership.AppliedKey: applied.Encode(record(in))}
	for k, v := range in.Config {
		cfg[k] = v
	}
	for k, v := range more {
		cfg[k] = v
	}
	return cfg
}

// web puts an instance default/web into the fake, applied with limits.cpu 2 and declared running, in the given status.
func (f *fake) web(status string, more map[string]string) *api.Instance {
	in := applied.Input{Config: map[string]string{"limits.cpu": "2", "security.privileged": "false"}, Profiles: []string{"default"}, RunState: applied.Running}
	inst := &api.Instance{Name: "web", Project: "default", Type: "container", Status: status,
		InstancePut: api.InstancePut{Config: stamped("instance/default/web", in, more), Profiles: []string{"default"}}}
	f.instances["default/web"] = inst
	return inst
}

var start = time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

type clock struct{ now time.Time }

func (c *clock) Now() time.Time      { return c.now }
func (c *clock) add(d time.Duration) { c.now = c.now.Add(d) }
func corrector(f *fake) (*Corrector, *clock) {
	c := &clock{now: start}
	return &Corrector{Server: f, Mode: Correct, Now: c.Now}, c
}

// one is the result about one object, or nil when the pass reported nothing about it.
func one(results []observe.Result, address string) *observe.Result {
	for i := range results {
		if results[i].Resource == address {
			return &results[i]
		}
	}
	return nil
}

func wantState(t *testing.T, results []observe.Result, address, state, reason string) {
	t.Helper()
	r := one(results, address)
	if r == nil {
		t.Fatalf("%s: no result; want %s (%s)", address, state, reason)
	}
	if r.State != state || r.Reason != reason {
		t.Errorf("%s: got %s (%s), want %s (%s)", address, r.State, r.Reason, state, reason)
	}
}

func TestAPassOverAServerThatMatchesWritesNothingAndReportsThePassOnly(t *testing.T) {
	f := newFake()
	f.web("Running", nil)
	c, _ := corrector(f)
	results := c.Pass(context.Background())
	if len(results) != 1 || results[0].What != observe.WhatDeclared || results[0].Resource != "" || results[0].State != observe.Converged {
		t.Errorf("want the one result that says the pass looked, got %+v", results)
	}
	if len(f.writes)+len(f.starts)+f.reads != 0 {
		t.Errorf("a pass that finds nothing writes nothing and reads no object again: %v %v %d", f.writes, f.starts, f.reads)
	}
	if c.Again() != 0 {
		t.Errorf("nothing is waiting, so no further pass is asked for: %s", c.Again())
	}
}

func TestDriftIsPutBackOnceItHasLastedTheGracePeriodAndTheCorrectionDoesNotTriggerItself(t *testing.T) {
	f := newFake()
	inst := f.web("Running", nil)
	c, clk := corrector(f)
	c.Pass(context.Background())

	inst.Config["limits.cpu"] = "4" // by hand
	inst.Config["user.by-hand"] = "x"
	results := c.Pass(context.Background())
	wantState(t, results, "instance/default/web", observe.Drifted, ReasonWaiting)
	if len(f.writes) != 0 {
		t.Fatalf("nothing is written before the grace period is over: %v", f.writes)
	}
	if got := c.Again(); got != DefaultAfter {
		t.Errorf("the next pass is wanted when the grace period ends: got %s", got)
	}

	clk.add(DefaultAfter - time.Second)
	c.Pass(context.Background())
	if len(f.writes) != 0 {
		t.Fatalf("one second early: %v", f.writes)
	}
	clk.add(time.Second)
	results = c.Pass(context.Background())
	r := one(results, "instance/default/web")
	if r == nil || r.State != observe.Converged || !r.Wrote {
		t.Fatalf("at the end of the grace period it is put back, and the result says it wrote: %+v", r)
	}
	if inst.Config["limits.cpu"] != "2" || inst.Config["user.by-hand"] != "x" {
		t.Errorf("the recorded value is back and what was added by hand is untouched: %v", inst.Config)
	}
	if len(f.writes) != 1 {
		t.Fatalf("one write: %v", f.writes)
	}

	// the write makes an event, which wakes a pass: that pass must find nothing and write nothing
	results = c.Pass(context.Background())
	if len(f.writes) != 1 || one(results, "instance/default/web") != nil {
		t.Errorf("the pass after a correction writes nothing and reports nothing about the object: %v %+v", f.writes, results)
	}
}

func TestADaemonThatOnlyReportsNeverWrites(t *testing.T) {
	f := newFake()
	f.web("Stopped", map[string]string{"limits.cpu": "4"})
	c, clk := corrector(f)
	c.Mode = Report
	c.Pass(context.Background())
	clk.add(time.Hour)
	wantState(t, c.Pass(context.Background()), "instance/default/web", observe.Drifted, ReasonReportOnly)
	if len(f.writes)+len(f.starts) != 0 {
		t.Errorf("report only: %v %v", f.writes, f.starts)
	}
}

func TestWhilePausedNothingIsWrittenAndDriftIsStillReported(t *testing.T) {
	f := newFake()
	f.web("Running", map[string]string{"limits.cpu": "4"})
	c, clk := corrector(f)
	until := start.Add(time.Hour)
	c.Paused = func() (time.Time, error) { return until, nil }
	c.Pass(context.Background())
	clk.add(30 * time.Minute)
	wantState(t, c.Pass(context.Background()), "instance/default/web", observe.Drifted, ReasonPaused)
	if len(f.writes) != 0 {
		t.Fatalf("paused: %v", f.writes)
	}
	if got := c.Again(); got != 30*time.Minute {
		t.Errorf("the next pass is wanted when the pause ends: got %s", got)
	}
	clk.add(30 * time.Minute)
	if r := one(c.Pass(context.Background()), "instance/default/web"); r == nil || !r.Wrote {
		t.Errorf("when the pause has ended the drift, which is older than the grace period, is put back: %+v", r)
	}
}

func TestAPauseThatCannotBeReadStopsThePass(t *testing.T) {
	f := newFake()
	f.web("Running", map[string]string{"limits.cpu": "4"})
	c, clk := corrector(f)
	c.Paused = func() (time.Time, error) { return time.Time{}, errors.New("no answer") }
	c.Pass(context.Background())
	clk.add(time.Hour)
	results := c.Pass(context.Background())
	if len(results) != 1 || results[0].State != observe.Failing || results[0].Reason != ReasonCannotRead || len(f.writes) != 0 {
		t.Errorf("a daemon that cannot tell whether it is paused writes nothing: %+v %v", results, f.writes)
	}
}

func TestAResourceThatOptsOutIsReportedAndNeverWritten(t *testing.T) {
	f := newFake()
	in := applied.Input{Config: map[string]string{"limits.cpu": "2"}, RunState: applied.Running, HealNone: "tuned by hand"}
	f.instances["default/web"] = &api.Instance{Name: "web", Project: "default", Type: "container", Status: "Stopped",
		InstancePut: api.InstancePut{Config: stamped("instance/default/web", in, map[string]string{"limits.cpu": "4"})}}
	c, clk := corrector(f)
	c.Pass(context.Background())
	clk.add(time.Hour)
	results := c.Pass(context.Background())
	wantState(t, results, "instance/default/web", observe.Drifted, ReasonOptOut)
	if len(f.writes)+len(f.starts) != 0 {
		t.Errorf("opted out: %v %v", f.writes, f.starts)
	}
	for _, r := range results {
		if strings.Contains(fmt.Sprintf("%+v", r), "tuned by hand") {
			t.Errorf("the reason is a person's text and never leaves the object: %+v", r)
		}
	}
}

// Only an object that carries both stamps, the second naming the object itself, and a record, is compared at all. Everything else is somebody else's.
func TestWhatAStackDoesNotOwnIsNeitherReportedNorWritten(t *testing.T) {
	in := applied.Input{Config: map[string]string{"limits.cpu": "2"}, RunState: applied.Running}
	for name, config := range map[string]map[string]string{
		"no stamp":          {"limits.cpu": "4", ownership.AppliedKey: applied.Encode(record(in))},
		"a copy":            stamped("instance/default/original", in, map[string]string{"limits.cpu": "4"}),
		"no resource stamp": {ownership.Key: "lab", "limits.cpu": "4", ownership.AppliedKey: applied.Encode(record(in))},
		"no record":         {ownership.Key: "lab", ownership.ResourceKey: "instance/default/web", "limits.cpu": "4"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake()
			f.instances["default/web"] = &api.Instance{Name: "web", Project: "default", Type: "container", Status: "Stopped", InstancePut: api.InstancePut{Config: config}}
			c, clk := corrector(f)
			c.Pass(context.Background())
			clk.add(time.Hour)
			results := c.Pass(context.Background())
			if len(results) != 1 || len(f.writes)+len(f.starts) != 0 {
				t.Errorf("got %+v, writes %v, starts %v", results, f.writes, f.starts)
			}
		})
	}
}

func TestARecordThatCannotBeReadIsReported(t *testing.T) {
	f := newFake()
	f.instances["default/web"] = &api.Instance{Name: "web", Project: "default", Type: "container", Status: "Stopped",
		InstancePut: api.InstancePut{Config: map[string]string{ownership.Key: "lab", ownership.ResourceKey: "instance/default/web", ownership.AppliedKey: "{not json"}}}
	c, _ := corrector(f)
	wantState(t, c.Pass(context.Background()), "instance/default/web", observe.Blocked, ReasonUnreadable)
}

func TestASettingThatNeedsARestartIsReportedWhileTheInstanceRunsAndPutBackWhileItIsStopped(t *testing.T) {
	f := newFake()
	in := applied.Input{Config: map[string]string{"security.privileged": "false"}, RunState: applied.Stopped}
	inst := &api.Instance{Name: "web", Project: "default", Type: "container", Status: "Running",
		InstancePut: api.InstancePut{Config: stamped("instance/default/web", in, map[string]string{"security.privileged": "true"})}}
	f.instances["default/web"] = inst
	c, clk := corrector(f)
	c.Pass(context.Background())
	clk.add(time.Hour)
	// it runs and is declared stopped as well: one state has one reason, and the run state comes first
	wantState(t, c.Pass(context.Background()), "instance/default/web", observe.Blocked, ReasonRunning)
	if len(f.writes) != 0 {
		t.Fatalf("running: %v", f.writes)
	}
	inst.Status = "Stopped"
	c.Pass(context.Background())
	clk.add(DefaultAfter)
	if r := one(c.Pass(context.Background()), "instance/default/web"); r == nil || !r.Wrote || inst.Config["security.privileged"] != "false" {
		t.Errorf("stopped: it is put back: %+v %v", r, inst.Config)
	}
	if len(f.starts) != 0 {
		t.Errorf("an instance declared stopped is never started: %v", f.starts)
	}
}

func TestAStoppedInstanceThatIsDeclaredRunningIsStartedAfterTheGracePeriod(t *testing.T) {
	f := newFake()
	inst := f.web("Running", nil)
	c, clk := corrector(f)
	c.Pass(context.Background())
	inst.Status = "Stopped"
	wantState(t, c.Pass(context.Background()), "instance/default/web", observe.Drifted, ReasonStoppedWaiting)
	clk.add(DefaultAfter)
	r := one(c.Pass(context.Background()), "instance/default/web")
	if r == nil || r.State != observe.Converged || !r.Restarted || r.Wrote {
		t.Fatalf("it is started, and the result says so: %+v", r)
	}
	if !reflect.DeepEqual(f.starts, []string{"default/web"}) || len(f.writes) != 0 {
		t.Errorf("one start and no write: %v %v", f.starts, f.writes)
	}
	if results := c.Pass(context.Background()); one(results, "instance/default/web") != nil || len(f.starts) != 1 {
		t.Errorf("a running instance is left alone: %+v", results)
	}
}

func TestAfterFiveFailedStartsTheDaemonGivesUpAndSaysSo(t *testing.T) {
	for name, set := range map[string]func(*fake){
		"the start is refused":              func(f *fake) { f.startErr = errors.New("no such image") },
		"it starts and stops again at once": func(f *fake) { f.crashes = true },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake()
			inst := f.web("Stopped", nil)
			set(f)
			c, clk := corrector(f)
			c.Pass(context.Background())
			clk.add(DefaultAfter)
			for i := 0; i < 40; i++ { // far more passes than attempts
				c.Pass(context.Background())
				clk.add(time.Minute)
			}
			if len(f.starts) != MaxStarts {
				t.Fatalf("want %d attempts and no more, got %d", MaxStarts, len(f.starts))
			}
			wantState(t, c.Pass(context.Background()), "instance/default/web", observe.Failing, ReasonGaveUp)

			// a new apply writes a new record: the daemon tries again
			in := applied.Input{Config: map[string]string{"limits.cpu": "3", "security.privileged": "false"}, RunState: applied.Running}
			inst.Config = stamped("instance/default/web", in, nil)
			f.startErr, f.crashes = nil, false
			c.Pass(context.Background())
			clk.add(DefaultAfter)
			c.Pass(context.Background())
			if len(f.starts) != MaxStarts+1 || inst.Status != "Running" {
				t.Errorf("after a new apply the instance is started again: %d starts, %s", len(f.starts), inst.Status)
			}
		})
	}
}

func TestBetweenFailedStartsTheDaemonWaitsLongerEachTime(t *testing.T) {
	f := newFake()
	f.web("Stopped", nil)
	f.startErr = errors.New("no")
	c, clk := corrector(f)
	c.Pass(context.Background())
	clk.add(DefaultAfter)
	results := c.Pass(context.Background())
	wantState(t, results, "instance/default/web", observe.Failing, ReasonStartFailed)
	if got := c.Again(); got != startBackoff(1) {
		t.Errorf("the next attempt is after %s, got %s", startBackoff(1), got)
	}
	clk.add(startBackoff(1) - time.Second)
	c.Pass(context.Background())
	if len(f.starts) != 1 {
		t.Fatalf("no attempt before the wait is over: %d", len(f.starts))
	}
	clk.add(time.Second)
	c.Pass(context.Background())
	if len(f.starts) != 2 || startBackoff(2) <= startBackoff(1) {
		t.Errorf("got %d starts", len(f.starts))
	}
}

// A rebuild, or a new instance whose files are being placed, keeps an instance stopped for longer than the grace period. tink marks the instance while
// it works on it, and the daemon leaves a marked object alone, whatever it finds on it.
func TestAnObjectTinkIsWorkingOnIsLeftAlone(t *testing.T) {
	f := newFake()
	inst := f.web("Stopped", map[string]string{"limits.cpu": "4"})
	c, clk := corrector(f)
	for k, v := range working.Mark(nil, clk.now) {
		inst.Config[k] = v
	}
	c.Pass(context.Background())
	clk.add(10 * time.Minute) // a slow rebuild
	wantState(t, c.Pass(context.Background()), "instance/default/web", observe.Skipped, ReasonWorking)
	if len(f.writes)+len(f.starts) != 0 {
		t.Fatalf("a marked instance is neither written nor started: %v %v", f.writes, f.starts)
	}
	delete(inst.Config, working.Key) // tink is done
	r := one(c.Pass(context.Background()), "instance/default/web")
	if r == nil || !r.Wrote || !r.Restarted {
		t.Errorf("once the mark is gone the daemon acts, without a second grace period: %+v", r)
	}

	// a mark tink never cleared ends by itself
	inst.Status = "Stopped"
	for k, v := range working.Mark(nil, clk.now) {
		inst.Config[k] = v
	}
	c.Pass(context.Background())
	clk.add(working.For)
	c.Pass(context.Background())
	if inst.Status != "Running" {
		t.Error("a mark that has ended holds nothing back")
	}
}

func TestAMarkWrittenBetweenTheListAndTheWriteStopsTheWrite(t *testing.T) {
	f := newFake()
	inst := f.web("Running", map[string]string{"limits.cpu": "4"})
	c, clk := corrector(f)
	c.Pass(context.Background())
	clk.add(DefaultAfter)
	f.beforeRead = func() {
		for k, v := range working.Mark(nil, clk.now) {
			inst.Config[k] = v
		}
	}
	c.Pass(context.Background())
	if len(f.writes) != 0 {
		t.Errorf("the object is read again before it is written, and a mark found then stops the write: %v", f.writes)
	}
}

func TestEveryKindIsPutBack(t *testing.T) {
	allow := applied.Rule{Action: "allow", Source: "192.0.2.0/24", State: "enabled"}
	byHand := api.NetworkACLRule{Action: "allow", Source: "198.51.100.0/24", State: "enabled"}
	f := newFake()
	f.profiles["default/base"] = &api.Profile{Name: "base", Project: "default", ProfilePut: api.ProfilePut{
		Config:  stamped("profile/default/base", applied.Input{Config: map[string]string{"limits.memory": "1GiB"}, Devices: map[string]map[string]string{"eth0": {"type": "nic", "network": "br0"}}}, map[string]string{"limits.memory": "2GiB"}),
		Devices: api.DevicesMap{}}}
	f.volumes["default/default/data"] = &Volume{Pool: "default", StorageVolume: api.StorageVolume{Name: "data", Project: "default", Type: "custom", StorageVolumePut: api.StorageVolumePut{
		Config: stamped("storage-volume/default/default/data", applied.Input{Config: map[string]string{"size": "10GiB"}}, map[string]string{"size": "20GiB"})}}}
	f.networks["br0"] = &api.Network{Name: "br0", Managed: true, Type: "bridge", NetworkPut: api.NetworkPut{
		Config: stamped("network/br0", applied.Input{Config: map[string]string{"ipv4.nat": "true"}}, map[string]string{"ipv4.nat": "false"})}}
	f.acls["web"] = &api.NetworkACL{NetworkACLPost: api.NetworkACLPost{Name: "web"}, NetworkACLPut: api.NetworkACLPut{
		Config:  stamped("network-acl/web", applied.Input{Ingress: []applied.Rule{allow}, Egress: []applied.Rule{}}, nil),
		Ingress: []api.NetworkACLRule{api.NetworkACLRule(allow), byHand}, Egress: []api.NetworkACLRule{byHand}}}
	c, clk := corrector(f)
	c.Pass(context.Background())
	clk.add(DefaultAfter)
	results := c.Pass(context.Background())
	for _, address := range []string{"profile/default/base", "storage-volume/default/default/data", "network/br0", "network-acl/web"} {
		if r := one(results, address); r == nil || !r.Wrote || r.State != observe.Converged {
			t.Errorf("%s: want it put back, got %+v", address, r)
		}
	}
	if got := f.profiles["default/base"]; got.Config["limits.memory"] != "1GiB" || got.Devices["eth0"]["network"] != "br0" {
		t.Errorf("profile: %+v", got.ProfilePut)
	}
	if got := f.volumes["default/default/data"].Config["size"]; got != "10GiB" {
		t.Errorf("volume: %s", got)
	}
	if got := f.networks["br0"].Config["ipv4.nat"]; got != "true" {
		t.Errorf("network: %s", got)
	}
	if got := f.acls["web"]; len(got.Ingress) != 1 || len(got.Egress) != 0 {
		t.Errorf("acl: %+v", got.NetworkACLPut)
	}
	if n := len(f.writes); n != 4 {
		t.Errorf("four objects, four writes: %v", f.writes)
	}
	c.Pass(context.Background())
	if n := len(f.writes); n != 4 {
		t.Errorf("the next pass writes nothing: %v", f.writes)
	}
}

func TestABridgeThatInstancesAreOnIsReportedAndNotWritten(t *testing.T) {
	f := newFake()
	f.networks["br0"] = &api.Network{Name: "br0", Managed: true, Type: "bridge", UsedBy: []string{"/1.0/instances/web?project=lab"}, NetworkPut: api.NetworkPut{
		Config: stamped("network/br0", applied.Input{Config: map[string]string{"ipv4.nat": "true"}}, map[string]string{"ipv4.nat": "false"})}}
	c, clk := corrector(f)
	c.Pass(context.Background())
	clk.add(time.Hour)
	wantState(t, c.Pass(context.Background()), "network/br0", observe.Blocked, ReasonInUse)
	if len(f.writes) != 0 {
		t.Errorf("got %v", f.writes)
	}
}

func TestAProfileThatARunningInstanceUsesKeepsASettingThatNeedsARestartUntilItIsStopped(t *testing.T) {
	f := newFake()
	f.profiles["default/base"] = &api.Profile{Name: "base", Project: "default", UsedBy: []string{"/1.0/instances/web"}, ProfilePut: api.ProfilePut{
		Config: stamped("profile/default/base", applied.Input{Config: map[string]string{"security.privileged": "false"}}, map[string]string{"security.privileged": "true"})}}
	f.instances["default/web"] = &api.Instance{Name: "web", Project: "default", Type: "container", Status: "Running"}
	c, clk := corrector(f)
	c.Pass(context.Background())
	clk.add(time.Hour)
	wantState(t, c.Pass(context.Background()), "profile/default/base", observe.Blocked, ReasonNeedsRestart)
	f.instances["default/web"].Status = "Stopped"
	c.Pass(context.Background())
	clk.add(DefaultAfter)
	if r := one(c.Pass(context.Background()), "profile/default/base"); r == nil || !r.Wrote {
		t.Errorf("no running instance uses it now: %+v", r)
	}
}

func TestAWriteThatIsRefusedIsReportedAndTriedAgainLater(t *testing.T) {
	f := newFake()
	inst := f.web("Running", map[string]string{"limits.cpu": "4"})
	f.updateErr = errors.New("refused: token=abc")
	c, clk := corrector(f)
	c.Pass(context.Background())
	clk.add(DefaultAfter)
	results := c.Pass(context.Background())
	wantState(t, results, "instance/default/web", observe.Failing, ReasonWriteFailed)
	if r := one(results, "instance/default/web"); r.Err == nil || strings.Contains(r.Reason, "token") {
		t.Errorf("the error is for the log, and the reason is the fixed phrase: %+v", r)
	}
	c.Pass(context.Background())
	if len(f.writes) != 1 {
		t.Fatalf("it is not tried again at once: %v", f.writes)
	}
	f.updateErr = nil
	clk.add(DefaultAfter)
	c.Pass(context.Background())
	if len(f.writes) != 2 || inst.Config["limits.cpu"] != "2" {
		t.Errorf("it is tried again after another grace period: %v %v", f.writes, inst.Config)
	}
}

func TestAServerThatCannotBeListedIsOneFailingResultAndNothingIsForgotten(t *testing.T) {
	f := newFake()
	f.web("Running", map[string]string{"limits.cpu": "4"})
	c, clk := corrector(f)
	c.Pass(context.Background())
	clk.add(DefaultAfter - time.Second)
	f.listErr = errors.New("connection refused")
	results := c.Pass(context.Background())
	if len(results) != 1 || results[0].State != observe.Failing || results[0].Reason != ReasonCannotRead || results[0].Err == nil {
		t.Fatalf("got %+v", results)
	}
	f.listErr = nil
	clk.add(time.Second)
	c.Pass(context.Background())
	if len(f.writes) != 1 {
		t.Errorf("the grace period went on counting through the pass that could not look: %v", f.writes)
	}
}

func TestWhatDifferedAndIsAsAppliedAgainStartsANewGracePeriodNextTime(t *testing.T) {
	f := newFake()
	inst := f.web("Running", map[string]string{"limits.cpu": "4"})
	c, clk := corrector(f)
	c.Pass(context.Background())
	clk.add(time.Minute)
	inst.Config["limits.cpu"] = "2" // put back by hand
	c.Pass(context.Background())
	clk.add(time.Hour)
	inst.Config["limits.cpu"] = "4"
	c.Pass(context.Background())
	if len(f.writes) != 0 {
		t.Errorf("a new drift has a grace period of its own: %v", f.writes)
	}
}

// The daemon's certificate holds an edit right on what a stack owns, and in Incus that right includes delete. The daemon never deletes a workload: this
// package cannot, because the interface it reaches the server through has no such call, and none of its code calls one on anything.
func TestThePackageCannotDelete(t *testing.T) {
	forbidden := func(name string) bool {
		n := strings.ToLower(name)
		return strings.HasPrefix(n, "delete") || strings.HasPrefix(n, "remove") || strings.HasPrefix(n, "stop") || strings.HasPrefix(n, "create")
	}
	typ := reflect.TypeOf((*Server)(nil)).Elem()
	for i := 0; i < typ.NumMethod(); i++ {
		if name := typ.Method(i).Name; forbidden(name) {
			t.Errorf("Server.%s: a pass must not be able to delete, stop or create anything", name)
		}
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && forbidden(sel.Sel.Name) {
				t.Errorf("%s: calls %s", fset.Position(call.Pos()), sel.Sel.Name)
			}
			return true
		})
	}
}

func TestLiveUpdatabilityIsReadFromTheServersMetadata(t *testing.T) {
	key := func(live string) api.MetadataConfigKey { return api.MetadataConfigKey{LiveUpdate: live} }
	meta := &api.MetadataConfiguration{Config: api.MetadataConfig{"instance": {
		"resource-limits": api.MetadataConfigGroup{Keys: []map[string]api.MetadataConfigKey{{"limits.cpu": key("yes")}, {"limits.cpu.nodes": key("yes (containers only)")}}},
		"security":        api.MetadataConfigGroup{Keys: []map[string]api.MetadataConfigKey{{"security.privileged": key("no")}}},
		"miscellaneous":   api.MetadataConfigGroup{Keys: []map[string]api.MetadataConfigKey{{"environment.*": key("yes")}, {"linux.sysctl.*": key("no")}, {"user.*": key("yes")}}},
	}}}
	live := liveFromMetadata(meta)
	for _, c := range []struct {
		key       string
		container bool
		want      bool
	}{
		{"limits.cpu", true, true}, {"limits.cpu", false, true},
		{"limits.cpu.nodes", true, true}, {"limits.cpu.nodes", false, false},
		{"security.privileged", true, false},
		{"environment.TZ", true, true}, {"linux.sysctl.net.core.somaxconn", true, false}, {"user.note", false, true},
		{"limits.kernel.nofile", true, false}, // not in the metadata: not live, so it is put back only while the instance is stopped
	} {
		if got := live(c.key, c.container); got != c.want {
			t.Errorf("%s (container %v): got %v, want %v", c.key, c.container, got, c.want)
		}
	}
}

func TestADaemonThatGaveUpStillPutsBackWhatDiffersAndDoesNotStartAgain(t *testing.T) {
	f := newFake()
	inst := f.web("Stopped", nil)
	f.startErr = errors.New("no")
	c, clk := corrector(f)
	c.Pass(context.Background())
	clk.add(DefaultAfter)
	for i := 0; i < 20; i++ {
		c.Pass(context.Background())
		clk.add(time.Minute)
	}
	inst.Config["limits.cpu"] = "4"
	c.Pass(context.Background())
	clk.add(DefaultAfter)
	results := c.Pass(context.Background())
	wantState(t, results, "instance/default/web", observe.Failing, ReasonGaveUp)
	if r := one(results, "instance/default/web"); !r.Wrote || inst.Config["limits.cpu"] != "2" {
		t.Errorf("the setting is put back all the same: %+v", r)
	}
	if len(f.starts) != MaxStarts {
		t.Errorf("and the instance is not started a sixth time: %d", len(f.starts))
	}
}

func TestOneMoreThingThatDiffersStartsTheGracePeriodAgain(t *testing.T) {
	f := newFake()
	inst := f.web("Running", map[string]string{"limits.cpu": "4"})
	c, clk := corrector(f)
	c.Pass(context.Background())
	clk.add(DefaultAfter - time.Second)
	inst.Profiles = nil // a person is still at work on it
	c.Pass(context.Background())
	clk.add(time.Second)
	c.Pass(context.Background())
	if len(f.writes) != 0 {
		t.Fatalf("the grace period is counted from the last new difference: %v", f.writes)
	}
	clk.add(DefaultAfter)
	c.Pass(context.Background())
	if len(f.writes) != 1 || inst.Config["limits.cpu"] != "2" || len(inst.Profiles) != 1 {
		t.Errorf("then both are put back in one write: %v %+v", f.writes, inst.InstancePut)
	}
}

func TestOwnedIsWhatAPassWouldCompareAndNothingElse(t *testing.T) {
	f := newFake()
	f.web("Running", nil)
	// a copy made with incus copy: the stamps and the record of the original
	cp := *f.instances["default/web"]
	cp.Name = "web-copy"
	f.instances["default/web-copy"] = &cp
	f.instances["default/by-hand"] = &api.Instance{Name: "by-hand", Project: "default", InstancePut: api.InstancePut{Config: map[string]string{"limits.cpu": "1"}}}
	// owned, and made before there was a record
	f.instances["default/old"] = &api.Instance{Name: "old", Project: "default", InstancePut: api.InstancePut{Config: map[string]string{
		ownership.Key: "lab", ownership.ResourceKey: "instance/default/old"}}}
	f.volumes["default/fast/data"] = &Volume{Pool: "fast", StorageVolume: api.StorageVolume{Name: "data", Project: "default", StorageVolumePut: api.StorageVolumePut{
		Config: stamped("storage-volume/default/fast/data", applied.Input{}, nil)}}}
	f.networks["br0"] = &api.Network{Name: "br0", NetworkPut: api.NetworkPut{Config: stamped("network/br0", applied.Input{}, nil)}}

	got, err := Owned(f)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, o := range got {
		names = append(names, o.Address())
	}
	sort.Strings(names)
	want := []string{"instance/default/web", "network/br0", "storage-volume/default/fast/data"}
	if strings.Join(names, " ") != strings.Join(want, " ") {
		t.Errorf("owned = %v, want %v", names, want)
	}
	if len(f.writes) != 0 {
		t.Errorf("listing wrote: %v", f.writes)
	}
}
