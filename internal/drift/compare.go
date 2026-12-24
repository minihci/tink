// Package drift is how the daemon keeps what tink applied: it compares each object a stack owns with the record of what was applied to it, puts back
// what differs when it safely can, starts a stopped instance that is declared running, and reports the rest (the MVP design, section 4; issue #313).
//
// It has no stack file. Everything it knows of the declaration is on the object: the two stamps say the object is a stack's and is the very object
// the stamps were written for, and the applied record (internal/applied) says what config, devices, profiles and rules tink wrote, how an instance is
// declared to run, and whether the resource opts out. What the record does not list was put there by someone else and is never touched.
//
// The package is in three parts. Compare (this file) is the judgement, a function of an object and its record with no server in it. Corrector
// (corrector.go) is one pass over the server: read, compare, wait for the grace period, write, read back. Server (server.go) is everything a pass
// may ask of Incus, and it has no call that deletes anything: an edit right on an instance includes delete in Incus, so the promise that the daemon
// never deletes is kept here, by not having the call, and a test holds the package to it.
package drift

import (
	"sort"

	"github.com/minihci/tink/internal/applied"
	"github.com/minihci/tink/internal/ownership"
)

// The kinds that carry an applied record, in the words of an address.
const (
	KindInstance      = ownership.KindInstance
	KindProfile       = ownership.KindProfile
	KindStorageVolume = ownership.KindStorageVolume
	KindNetwork       = ownership.KindNetwork
	KindNetworkACL    = ownership.KindNetworkACL
)

// Object is one object of the server as a pass read it, in the plain shape it is compared in.
type Object struct {
	Kind, Project, Pool, Name string
	// Config is the object's own config (an instance's local config, never the expanded one), and Devices its own devices.
	Config  map[string]string
	Devices map[string]map[string]string
	// Profiles is an instance's profile list.
	Profiles []string
	// Ingress and Egress are the rules of a network ACL, as the server holds them.
	Ingress, Egress []applied.Rule
	// Status is an instance's status ("Running", "Stopped", ...), and Container says it is a container and not a virtual machine.
	Status    string
	Container bool
	// InUse says, for a network, that instances are on it, and for a profile, that a running instance uses it.
	InUse bool
}

// Address is the object's address, the string its resource stamp holds when the stamp is its own.
func (o Object) Address() string { return ownership.Address(o.Kind, o.Project, o.Pool, o.Name) }

// LiveUpdatable says whether a config key of an instance takes effect while the instance runs. The server answers it (its configuration metadata).
type LiveUpdatable func(key string, container bool) bool

// Difference is what Compare found between an object and its record: what can be put back, and what cannot and why.
type Difference struct {
	// Config are the keys to set, with the recorded values, and Devices the device blocks to put back whole.
	Config  map[string]string
	Devices map[string]map[string]string
	// Profiles is the profile list to write, or nil when no recorded profile is missing.
	Profiles []string
	// Ingress and Egress are the rule lists to write for the directions SetIngress and SetEgress name.
	Ingress, Egress       []applied.Rule
	SetIngress, SetEgress bool
	// Start says the instance is stopped and declared running.
	Start bool
	// Blocked is what differs and is not put back, by the fixed reason, with the names it is about (sorted).
	Blocked map[string][]string
}

// Empty says the object is as its record says.
func (d Difference) Empty() bool { return !d.Correctable() && len(d.Blocked) == 0 }

// Writes says there is something to write back onto the object (as opposed to starting it).
func (d Difference) Writes() bool {
	return len(d.Config) > 0 || len(d.Devices) > 0 || d.Profiles != nil || d.SetIngress || d.SetEgress
}

// Correctable says there is something the daemon can do: write something back, or start the instance.
func (d Difference) Correctable() bool { return d.Writes() || d.Start }

func (d Difference) blocked(reason string) bool { return len(d.Blocked[reason]) > 0 }

func (d *Difference) block(reason, name string) {
	if d.Blocked == nil {
		d.Blocked = map[string][]string{}
	}
	d.Blocked[reason] = append(d.Blocked[reason], name)
}

// Compare is the judgement: what of rec the object no longer has. Only what the record lists is looked at.
//
//   - A config key whose recorded value differs from the live one, or that is gone, is put back if it takes effect live. On an instance that is
//     running a key that needs a restart is reported instead (ReasonNeedsRestart) and put back once the instance is stopped; on a profile the same
//     holds while a running instance uses it. A network that instances are on is never written (ReasonInUse): changing a bridge under running
//     instances is what apply's own guard asks `disruptive: true` for, and the daemon cannot ask.
//   - A key or device the record keeps by name only (a secret, an oversized value, a record cut to names) cannot be compared and cannot be put back.
//     It is reported when it is gone (ReasonNameOnly).
//   - A device is compared and put back as a whole block, the way Incus replaces one.
//   - A profile of the record that the instance no longer has is put back: the recorded list in its order, then the profiles added by hand. The order
//     is not compared, as plan does not compare it.
//   - An ACL's rules are put back for a direction the record holds, as a whole list, the way apply replaces a direction it declares.
//   - An instance that is stopped and declared running is to be started. One that runs and is declared stopped is reported (ReasonRunning): the
//     daemon stops nothing.
func Compare(o Object, rec applied.Record, live LiveUpdatable) Difference {
	var d Difference
	// restart says the object cannot take a key that needs a restart right now
	restart := (o.Kind == KindInstance && o.Status != "Stopped") || (o.Kind == KindProfile && o.InUse)
	guarded := o.Kind == KindNetwork && o.InUse

	for _, k := range sortedKeys(rec.Config) {
		want := rec.Config[k]
		got, has := o.Config[k]
		if has && got == want || o.Kind == KindNetwork && autoSatisfied(k, want, got) {
			continue
		}
		switch {
		case guarded:
			d.block(ReasonInUse, "config."+k)
		case (o.Kind == KindInstance || o.Kind == KindProfile) && restart && !live(k, o.Kind == KindProfile || o.Container):
			d.block(ReasonNeedsRestart, "config."+k)
		default:
			if d.Config == nil {
				d.Config = map[string]string{}
			}
			d.Config[k] = want
		}
	}
	for _, k := range rec.ConfigNames {
		if _, has := o.Config[k]; !has {
			d.block(ReasonNameOnly, "config."+k)
		}
	}
	for _, name := range sortedKeys(rec.Devices) {
		if sameDevice(o.Devices[name], rec.Devices[name]) {
			continue
		}
		if d.Devices == nil {
			d.Devices = map[string]map[string]string{}
		}
		d.Devices[name] = rec.Devices[name]
	}
	for _, name := range rec.DeviceNames {
		if _, has := o.Devices[name]; !has {
			d.block(ReasonNameOnly, "device."+name)
		}
	}
	if o.Kind == KindInstance {
		d.Profiles = profilesToWrite(o.Profiles, rec.Profiles)
		switch {
		case rec.State == applied.Running && o.Status == "Stopped":
			d.Start = true
		case rec.State == applied.Stopped && o.Status == "Running":
			d.block(ReasonRunning, "state")
		}
	}
	if o.Kind == KindNetworkACL {
		if rec.Ingress != nil && !sameRules(o.Ingress, rec.Ingress) {
			d.Ingress, d.SetIngress = rec.Ingress, true
		}
		if rec.Egress != nil && !sameRules(o.Egress, rec.Egress) {
			d.Egress, d.SetEgress = rec.Egress, true
		}
	}
	for _, names := range d.Blocked {
		sort.Strings(names)
	}
	return d
}

// autoSatisfied is the rule apply has for a bridge's addresses: `auto` asks Incus to pick a subnet, and what it stores afterwards is the address it
// picked, so a recorded `auto` is satisfied by any real address and is never written over one.
func autoSatisfied(key, want, got string) bool {
	return (key == "ipv4.address" || key == "ipv6.address") && want == "auto" && got != "" && got != "none"
}

func sameDevice(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func sameRules(a, b []applied.Rule) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// profilesToWrite is the profile list that puts back the recorded profiles an instance lacks: the recorded ones in their order, then what the instance
// has beyond them, in its order. Nil when none is missing.
func profilesToWrite(live, recorded []string) []string {
	has := map[string]bool{}
	for _, p := range live {
		has[p] = true
	}
	missing := false
	listed := map[string]bool{}
	for _, p := range recorded {
		listed[p] = true
		if !has[p] {
			missing = true
		}
	}
	if !missing {
		return nil
	}
	out := append([]string(nil), recorded...)
	for _, p := range live {
		if !listed[p] {
			out = append(out, p)
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
