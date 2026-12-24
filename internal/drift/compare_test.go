package drift

import (
	"reflect"
	"testing"

	"github.com/minihci/tink/internal/applied"
)

// liveKeys is a stand-in for the server's configuration metadata: these keys take effect on a running instance, every other one needs a restart.
func liveKeys(key string, container bool) bool {
	switch key {
	case "limits.cpu", "limits.memory", "user.note":
		return true
	case "security.nesting":
		return container
	}
	return false
}

func record(in applied.Input) applied.Record {
	if in.Withhold == nil {
		in.Withhold = func(string) bool { return false }
	}
	rec, _ := applied.Build(in)
	return rec
}

func TestAnObjectThatMatchesItsRecordHasNoDifference(t *testing.T) {
	rec := record(applied.Input{Config: map[string]string{"limits.cpu": "2"}, Devices: map[string]map[string]string{"eth0": {"type": "nic", "network": "br0"}}, Profiles: []string{"default"}, RunState: applied.Running})
	obj := Object{Kind: KindInstance, Status: "Running", Container: true,
		Config:   map[string]string{"limits.cpu": "2", "user.by-hand": "x", "volatile.eth0.hwaddr": "aa"},
		Devices:  map[string]map[string]string{"eth0": {"type": "nic", "network": "br0"}, "by-hand": {"type": "disk"}},
		Profiles: []string{"default", "extra"}}
	if d := Compare(obj, rec, liveKeys); !d.Empty() {
		t.Errorf("what is not in the record is nobody's drift: got %+v", d)
	}
}

func TestAChangedOrRemovedLiveKeyIsPutBack(t *testing.T) {
	rec := record(applied.Input{Config: map[string]string{"limits.cpu": "2", "limits.memory": "1GiB"}, RunState: applied.Running})
	obj := Object{Kind: KindInstance, Status: "Running", Container: true, Config: map[string]string{"limits.cpu": "4"}}
	d := Compare(obj, rec, liveKeys)
	want := map[string]string{"limits.cpu": "2", "limits.memory": "1GiB"}
	if !reflect.DeepEqual(d.Config, want) || len(d.Blocked) != 0 {
		t.Errorf("got %+v", d)
	}
	if !d.Correctable() {
		t.Error("a live key can be put back")
	}
}

func TestAKeyThatNeedsARestartIsPutBackOnlyWhileTheInstanceIsStopped(t *testing.T) {
	rec := record(applied.Input{Config: map[string]string{"security.privileged": "false", "security.nesting": "true"}, RunState: applied.Stopped})
	obj := Object{Kind: KindInstance, Status: "Running", Container: true, Config: map[string]string{"security.privileged": "true", "security.nesting": "false"}}
	d := Compare(obj, rec, liveKeys)
	if !reflect.DeepEqual(d.Config, map[string]string{"security.nesting": "true"}) {
		t.Errorf("the live key is put back: got %v", d.Config)
	}
	if !d.blocked(ReasonNeedsRestart) {
		t.Errorf("the key that needs a restart is reported: got %v", d.Blocked)
	}
	obj.Status = "Stopped"
	d = Compare(obj, rec, liveKeys)
	if !reflect.DeepEqual(d.Config, map[string]string{"security.privileged": "false", "security.nesting": "true"}) || d.blocked(ReasonNeedsRestart) {
		t.Errorf("stopped: both are put back: got %+v", d)
	}
	// a virtual machine: "containers only" does not apply
	obj.Status, obj.Container = "Running", false
	d = Compare(obj, rec, liveKeys)
	if len(d.Config) != 0 {
		t.Errorf("on a running virtual machine neither is live: got %v", d.Config)
	}
}

func TestAValueKeptByNameOnlyIsReportedWhenItIsGoneAndNeverPutBack(t *testing.T) {
	rec := record(applied.Input{Config: map[string]string{"environment.TOKEN": "s3cret", "limits.cpu": "2"}, Devices: map[string]map[string]string{"secretdev": {"type": "disk", "password": "x"}},
		Withhold: func(k string) bool { return k == "environment.TOKEN" || k == "password" }})
	obj := Object{Kind: KindInstance, Status: "Running", Container: true, Config: map[string]string{"limits.cpu": "2", "environment.TOKEN": "something else"},
		Devices: map[string]map[string]string{"secretdev": {"type": "disk"}}}
	if d := Compare(obj, rec, liveKeys); !d.Empty() {
		t.Errorf("a value the record does not hold cannot be compared, so a present key is no drift: %+v", d)
	}
	obj.Config, obj.Devices = map[string]string{"limits.cpu": "2"}, nil
	d := Compare(obj, rec, liveKeys)
	if !d.blocked(ReasonNameOnly) || d.Correctable() {
		t.Errorf("a key and a device that are gone and recorded by name only are reported and not put back: %+v", d)
	}
}

func TestADeviceIsPutBackAsAWholeBlock(t *testing.T) {
	rec := record(applied.Input{Devices: map[string]map[string]string{"web": {"type": "proxy", "listen": "tcp:0.0.0.0:80", "connect": "tcp:127.0.0.1:80"}, "data": {"type": "disk", "pool": "default", "source": "data", "path": "/data"}}})
	obj := Object{Kind: KindProfile, Devices: map[string]map[string]string{"web": {"type": "proxy", "listen": "tcp:0.0.0.0:8080", "connect": "tcp:127.0.0.1:80"}}}
	d := Compare(obj, rec, liveKeys)
	if !reflect.DeepEqual(d.Devices, rec.Devices) {
		t.Errorf("the changed device and the removed one are put back whole: got %v", d.Devices)
	}
}

func TestAProfileThatWasTakenOffAnInstanceIsPutBackAndOnesAddedByHandStay(t *testing.T) {
	rec := record(applied.Input{Profiles: []string{"default", "web"}, RunState: applied.Running})
	obj := Object{Kind: KindInstance, Status: "Running", Container: true, Profiles: []string{"byhand", "default"}}
	d := Compare(obj, rec, liveKeys)
	if !reflect.DeepEqual(d.Profiles, []string{"default", "web", "byhand"}) {
		t.Errorf("the recorded profiles in their order, then what was added by hand: got %v", d.Profiles)
	}
	obj.Profiles = []string{"web", "default", "byhand"}
	if d := Compare(obj, rec, liveKeys); d.Profiles != nil {
		t.Errorf("the order is not compared (plan does not compare it either): got %v", d.Profiles)
	}
}

func TestRunState(t *testing.T) {
	running := record(applied.Input{RunState: applied.Running})
	stopped := record(applied.Input{RunState: applied.Stopped})
	old := record(applied.Input{})
	inst := func(status string) Object { return Object{Kind: KindInstance, Status: status, Container: true} }

	if d := Compare(inst("Stopped"), running, liveKeys); !d.Start {
		t.Error("stopped and declared running: it is to be started")
	}
	if d := Compare(inst("Running"), running, liveKeys); !d.Empty() {
		t.Errorf("running and declared running: %+v", d)
	}
	if d := Compare(inst("Stopped"), stopped, liveKeys); !d.Empty() {
		t.Errorf("stopped and declared stopped stays stopped: %+v", d)
	}
	if d := Compare(inst("Running"), stopped, liveKeys); d.Start || !d.blocked(ReasonRunning) || d.Correctable() {
		t.Errorf("running and declared stopped is reported, and the daemon stops nothing: %+v", d)
	}
	if d := Compare(inst("Stopped"), old, liveKeys); !d.Empty() {
		t.Errorf("a record that does not say how the instance runs (written before it could) starts nothing: %+v", d)
	}
	for _, status := range []string{"Frozen", "Error", "Starting", "Stopping"} {
		if d := Compare(inst(status), running, liveKeys); d.Start {
			t.Errorf("%s is not something a start fixes", status)
		}
	}
}

func TestANetworkInUseIsReportedAndOneThatIsNotIsPutBack(t *testing.T) {
	rec := record(applied.Input{Config: map[string]string{"ipv4.nat": "true", "ipv4.address": "auto", "ipv6.address": "none"}})
	obj := Object{Kind: KindNetwork, Config: map[string]string{"ipv4.nat": "false", "ipv4.address": "192.0.2.1/24", "ipv6.address": "none"}}
	d := Compare(obj, rec, liveKeys)
	if !reflect.DeepEqual(d.Config, map[string]string{"ipv4.nat": "true"}) {
		t.Errorf("an address the server picked for `auto` is not drift, and the changed key is put back: got %+v", d)
	}
	obj.InUse = true
	d = Compare(obj, rec, liveKeys)
	if d.Correctable() || !d.blocked(ReasonInUse) {
		t.Errorf("a bridge that instances use is not written by the daemon (apply's disruption guard): got %+v", d)
	}
	obj.InUse, obj.Config = false, map[string]string{"ipv4.nat": "true", "ipv6.address": "none"}
	if d := Compare(obj, rec, liveKeys); !reflect.DeepEqual(d.Config, map[string]string{"ipv4.address": "auto"}) {
		t.Errorf("a bridge with no address at all does not satisfy auto: got %+v", d)
	}
}

func TestTheRulesOfAnACLArePutBackForADirectionTheRecordHolds(t *testing.T) {
	allow := applied.Rule{Action: "allow", Source: "192.0.2.0/24", State: "enabled"}
	byHand := applied.Rule{Action: "allow", Source: "198.51.100.0/24", State: "enabled"}
	rec := record(applied.Input{Ingress: []applied.Rule{allow}, Egress: []applied.Rule{}})
	same := Object{Kind: KindNetworkACL, Ingress: []applied.Rule{allow}}
	if d := Compare(same, rec, liveKeys); !d.Empty() {
		t.Errorf("got %+v", d)
	}
	changed := Object{Kind: KindNetworkACL, Ingress: []applied.Rule{allow, byHand}, Egress: []applied.Rule{byHand}}
	d := Compare(changed, rec, liveKeys)
	if !d.SetIngress || !reflect.DeepEqual(d.Ingress, []applied.Rule{allow}) {
		t.Errorf("ingress is put back to the recorded list: %+v", d)
	}
	if !d.SetEgress || len(d.Egress) != 0 {
		t.Errorf("egress was declared empty, so a rule added there is taken out: %+v", d)
	}
	undeclared := record(applied.Input{Ingress: []applied.Rule{allow}})
	if d := Compare(changed, undeclared, liveKeys); d.SetEgress {
		t.Error("a direction the record does not hold is not the stack's, and is left alone")
	}
}

func TestAProfileKeyThatNeedsARestartWaitsUntilNoRunningInstanceUsesIt(t *testing.T) {
	rec := record(applied.Input{Config: map[string]string{"security.privileged": "false"}})
	obj := Object{Kind: KindProfile, Config: map[string]string{"security.privileged": "true"}, InUse: true}
	if d := Compare(obj, rec, liveKeys); d.Correctable() || !d.blocked(ReasonNeedsRestart) {
		t.Errorf("got %+v", d)
	}
	obj.InUse = false
	if d := Compare(obj, rec, liveKeys); !d.Correctable() {
		t.Errorf("got %+v", d)
	}
}

func TestAVolumeKeyIsPutBack(t *testing.T) {
	rec := record(applied.Input{Config: map[string]string{"size": "10GiB"}})
	obj := Object{Kind: KindStorageVolume, Config: map[string]string{"size": "20GiB", "snapshots.schedule": "@daily"}}
	if d := Compare(obj, rec, liveKeys); !reflect.DeepEqual(d.Config, map[string]string{"size": "10GiB"}) {
		t.Errorf("got %+v", d)
	}
}

func TestARecordCutToNamesComparesNamesOnly(t *testing.T) {
	rec := applied.Record{Proto: applied.Proto, Cut: true, ConfigNames: []string{"limits.cpu"}, State: applied.Running}
	obj := Object{Kind: KindInstance, Status: "Stopped", Container: true, Config: map[string]string{}}
	d := Compare(obj, rec, liveKeys)
	if !d.blocked(ReasonNameOnly) || !d.Start {
		t.Errorf("a cut record still says how the instance runs, and which keys should be there: %+v", d)
	}
}
