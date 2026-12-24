package drift

import (
	"context"
	"errors"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"github.com/minihci/tink/internal/applied"
	"github.com/minihci/tink/internal/finding"
	"github.com/minihci/tink/internal/observe"
	"github.com/minihci/tink/internal/ownership"
	"github.com/minihci/tink/internal/working"
)

// Mode says what a Corrector does with what it finds.
type Mode int

const (
	// Report compares and reports, and writes nothing.
	Report Mode = iota
	// Correct also puts back what differs and starts a stopped instance that is declared running.
	Correct
)

const (
	// DefaultAfter is how long a difference must have lasted before it is corrected (decided in #313: long enough for a person to see it reported and
	// to pause the daemon, short enough that the daemon does what its owner expects).
	DefaultAfter = 2 * time.Minute
	// MaxStarts is how many times in a row the daemon starts an instance that does not start, or does not stay up, before it gives up.
	MaxStarts = 5
	// Settle is how long an instance the daemon started must have been up for its starts to be forgotten: one that stops again sooner is one that
	// does not stay up, and its next start counts as the next attempt.
	Settle = 10 * time.Minute
)

// startBackoff is the wait after the nth failed start in a row: 30 seconds, then twice as long each time.
func startBackoff(n int) time.Duration {
	if n < 1 {
		n = 1
	}
	return 30 * time.Second << (n - 1)
}

// Corrector does the passes. It is the Reconcile of the daemon's reconciler (internal/daemon): each pass reads the server, compares every object a
// stack owns with its applied record and returns what it found, one result for each object that is not as applied and one for the pass itself.
//
// A pass that finds nothing writes nothing, and what a pass writes is exactly what differed, so the event its own write makes wakes a pass that finds
// nothing: correction does not trigger itself.
//
// What it remembers between passes is kept here and nowhere on the server: when each difference was first seen (the grace period is counted from
// then) and how often an instance was started. A daemon that restarts forgets both, which errs on the side of waiting.
type Corrector struct {
	Server Server
	Mode   Mode
	// After is the grace period (default DefaultAfter).
	After time.Duration
	// Paused returns the instant the daemon's pause ends, the zero time when it is not paused. A pass that cannot read it corrects nothing. Nil is
	// never paused.
	Paused func() (time.Time, error)
	// Now is a test seam; nil is the real clock.
	Now func() time.Time

	mem  map[string]*memory // by address
	next time.Time          // the earliest instant another pass is wanted, zero for none
	live LiveUpdatable      // the server's answer, asked once
}

// memory is what the corrector remembers of one object between passes.
type memory struct {
	record string    // the applied record's text: a new one (a new apply) forgets the rest
	onset  time.Time // when what can be corrected was first seen as it is now; zero when there is nothing to correct
	what   string    // the names of what can be corrected: when they change, the grace period starts again
	// starts in a row, when the last one was, and when the next may be
	attempts   int
	last, next time.Time
}

func (c *Corrector) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Corrector) after() time.Duration {
	if c.After > 0 {
		return c.After
	}
	return DefaultAfter
}

// Again is how soon another pass is wanted because something is waiting for an instant (the end of a grace period, of a pause, of the wait between two
// starts), and 0 when nothing is. The reconciler's own resync and the server's events are the other reasons for a pass.
func (c *Corrector) Again() time.Duration {
	if c.next.IsZero() {
		return 0
	}
	if d := c.next.Sub(c.now()); d > 0 {
		return d
	}
	return time.Second
}

func (c *Corrector) wake(at time.Time) {
	if c.next.IsZero() || at.Before(c.next) {
		c.next = at
	}
}

// Pass is one look at the whole server.
func (c *Corrector) Pass(ctx context.Context) []observe.Result {
	now := c.now()
	c.next = time.Time{}
	failed := func(err error) []observe.Result {
		return []observe.Result{{What: observe.WhatDeclared, State: observe.Failing, Reason: ReasonCannotRead, Err: err}}
	}
	var pausedUntil time.Time
	if c.Paused != nil {
		until, err := c.Paused()
		if err != nil {
			return failed(err)
		}
		pausedUntil = until
	}
	objects, err := c.list()
	if err != nil {
		return failed(err)
	}
	if c.live == nil {
		live, err := c.Server.LiveUpdatable()
		if err != nil {
			return failed(err)
		}
		c.live = live
	}
	if c.mem == nil {
		c.mem = map[string]*memory{}
	}

	var results []observe.Result
	seen := map[string]bool{}
	for _, o := range objects {
		if ctx.Err() != nil {
			break
		}
		address := o.Address()
		raw, ok := ownRecord(o.Config, address)
		if !ok {
			continue
		}
		seen[address] = true
		m := c.mem[address]
		if m == nil || m.record != raw {
			m = &memory{record: raw}
			c.mem[address] = m
		}
		if res := c.one(o, raw, m, now, pausedUntil); res != nil {
			res.What, res.Resource = observe.WhatDeclared, address
			results = append(results, *res)
		}
	}
	if ctx.Err() == nil {
		for address := range c.mem {
			if !seen[address] {
				delete(c.mem, address)
			}
		}
	}
	sort.Slice(results, func(i, j int) bool { return results[i].Resource < results[j].Resource })
	// the pass itself: it looked, which is how a reader knows this daemon keeps declared state at all
	return append(results, observe.Result{What: observe.WhatDeclared, State: observe.Converged})
}

// Owned lists the objects a pass compares: the ones a stack owns, by both stamps, that carry an applied record. It is what the daemon needs a right to
// write, and nothing else on the server is.
func Owned(s Server) ([]Object, error) {
	c := &Corrector{Server: s}
	objects, err := c.list()
	if err != nil {
		return nil, err
	}
	var out []Object
	for _, o := range objects {
		if _, ok := ownRecord(o.Config, o.Address()); ok {
			out = append(out, o)
		}
	}
	return out, nil
}

// ownRecord returns the text of the applied record on an object that a stack owns: it carries an owner stamp, a resource stamp that names the object
// itself, and a record. A copy carries the stamps and the record of what it was copied from, an object made before the resource stamp has none, and
// what nobody stamped is not tink's: none of them is compared.
func ownRecord(config map[string]string, address string) (string, bool) {
	if ownership.Owner(config) == "" || ownership.Resource(config) != address {
		return "", false
	}
	raw, ok := config[ownership.AppliedKey]
	return raw, ok
}

// one judges one owned object and acts on it. It returns nil when the object is as applied.
func (c *Corrector) one(o Object, raw string, m *memory, now, pausedUntil time.Time) *observe.Result {
	rec, err := applied.Parse(raw)
	if err != nil {
		return &observe.Result{State: observe.Blocked, Reason: ReasonUnreadable}
	}
	d := Compare(o, rec, c.live)
	if o.Kind == KindInstance && o.Status == "Running" && m.attempts > 0 && now.Sub(m.last) >= Settle {
		m.attempts = 0 // it stayed up
	}
	if d.Empty() {
		m.onset = time.Time{}
		return nil
	}
	detail := d.detail(o.Address())
	if rec.OptsOut() {
		return &observe.Result{State: observe.Drifted, Reason: ReasonOptOut, Detail: detail}
	}
	// the grace period is counted from when the difference was first seen as it is now: one more thing that differs is a person still at work
	if what := strings.Join(d.names(), ","); d.Correctable() && (m.onset.IsZero() || what != m.what) {
		m.onset, m.what = now, what
	}
	if working.Held(o.Config, now) {
		return &observe.Result{State: observe.Skipped, Reason: ReasonWorking}
	}
	if !d.Correctable() {
		m.onset = time.Time{}
		return &observe.Result{State: observe.Blocked, Reason: d.blockedReason(), Detail: detail}
	}
	switch {
	case c.Mode != Correct:
		return &observe.Result{State: observe.Drifted, Reason: ReasonReportOnly, Detail: detail}
	case pausedUntil.After(now):
		c.wake(pausedUntil)
		return &observe.Result{State: observe.Drifted, Reason: ReasonPaused, Detail: detail}
	}
	startOnly := d.Start && !d.Writes()
	if due := m.onset.Add(c.after()); now.Before(due) {
		c.wake(due)
		switch {
		case startOnly && m.attempts > 0:
			return &observe.Result{State: observe.Failing, Reason: ReasonStartFailed, Detail: detail}
		case startOnly:
			return &observe.Result{State: observe.Drifted, Reason: ReasonStoppedWaiting, Detail: detail}
		}
		return &observe.Result{State: observe.Drifted, Reason: ReasonWaiting, Detail: detail}
	}

	res := &observe.Result{Detail: detail}
	if d.Writes() {
		after, wrote, err := c.write(o, raw, now)
		switch {
		case errors.Is(err, errChanged):
			return nil // somebody changed it between the list and the write: the next pass looks again
		case err != nil:
			m.onset = time.Time{} // tried again after another grace period
			res.State, res.Reason, res.Err = observe.Failing, ReasonWriteFailed, err
			return res
		case after.Writes():
			m.onset = time.Time{}
			res.State, res.Reason, res.Wrote = observe.Failing, ReasonStillDiffers, wrote
			return res
		}
		res.Wrote, d = wrote, after
	}
	if d.Start {
		switch {
		case m.attempts >= MaxStarts:
			res.State, res.Reason = observe.Failing, ReasonGaveUp
			return res
		case now.Before(m.next):
			c.wake(m.next)
			res.State, res.Reason = observe.Failing, ReasonStartFailed
			return res
		}
		m.attempts++
		m.last, m.next = now, now.Add(startBackoff(m.attempts))
		if err := c.Server.StartInstance(o.Project, o.Name); err != nil {
			res.State, res.Reason, res.Err = observe.Failing, ReasonStartFailed, err
			if m.attempts >= MaxStarts {
				res.Reason = ReasonGaveUp
			} else {
				c.wake(m.next)
			}
			return res
		}
		res.Restarted = true
	}
	m.onset = time.Time{}
	res.State = observe.Converged
	if len(d.Blocked) > 0 {
		res.State, res.Reason = observe.Blocked, d.blockedReason()
	}
	return res
}

// blockedReason is the one reason a blocked object is reported with: the first of blockedOrder it has.
func (d Difference) blockedReason() string {
	for _, r := range blockedOrder {
		if d.blocked(r) {
			return r
		}
	}
	return ""
}

// names are what can be corrected, by name and sorted: never a value.
func (d Difference) names() []string {
	var names []string
	for k := range d.Config {
		names = append(names, "config."+k)
	}
	for n := range d.Devices {
		names = append(names, "device."+n)
	}
	if d.Profiles != nil {
		names = append(names, "profiles")
	}
	if d.SetIngress {
		names = append(names, "ingress")
	}
	if d.SetEgress {
		names = append(names, "egress")
	}
	if d.Start {
		names = append(names, "state")
	}
	sort.Strings(names)
	return names
}

// detail is what differs, by name, for the log.
func (d Difference) detail(address string) []finding.Finding {
	var out []finding.Finding
	if names := d.names(); len(names) > 0 {
		out = append(out, finding.Notef(reasonDiffers, address, "differs from what was applied: %s", strings.Join(names, ", ")))
	}
	for _, reason := range blockedOrder {
		if d.blocked(reason) {
			out = append(out, finding.Warnf(reason, address, "not put back: %s", strings.Join(d.Blocked[reason], ", ")))
		}
	}
	return out
}

const reasonDiffers = "it differs from what was applied"

// errChanged says the object is no longer what the pass listed: its record changed, it is no longer the stack's, or tink has marked it.
var errChanged = errors.New("the object changed since it was listed")

// write puts back what Compare finds on the object as it is at the moment of the write. The object is read again by the write itself, which the
// server refuses if it changes once more, and the judgement is made on what was read then: a record that changed (a new apply), a stamp that went, or
// a mark that tink is working on it, ends the write before it starts. After the write the object is read once more, and what still differs is
// returned.
func (c *Corrector) write(o Object, raw string, now time.Time) (after Difference, wrote bool, err error) {
	judge := func(cur Object) (Difference, error) {
		cur.InUse = o.InUse // what uses it was worked out from the lists, a moment ago
		text, ok := ownRecord(cur.Config, cur.Address())
		if !ok || text != raw || working.Held(cur.Config, now) {
			return Difference{}, errChanged
		}
		rec, err := applied.Parse(text)
		if err != nil {
			return Difference{}, errChanged
		}
		return Compare(cur, rec, c.live), nil
	}
	// decide is asked each time the write is tried, with the object as it was read for that try
	var changed, writing bool
	decide := func(cur Object) (Difference, bool) {
		changed, writing = false, false
		d, err := judge(cur)
		if err != nil {
			changed = true
			return d, false
		}
		after, writing = d, d.Writes()
		return d, writing
	}

	switch o.Kind {
	case KindInstance:
		err = c.Server.ChangeInstance(o.Project, o.Name, func(inst api.Instance) (api.InstancePut, bool) {
			d, ok := decide(instanceObject(inst))
			put := inst.Writable()
			put.Config = withConfig(put.Config, d.Config)
			put.Devices = withDevices(put.Devices, d.Devices)
			if d.Profiles != nil {
				put.Profiles = d.Profiles
			}
			return put, ok
		})
	case KindProfile:
		err = c.Server.ChangeProfile(o.Project, o.Name, func(p api.Profile) (api.ProfilePut, bool) {
			cur := profileObject(p)
			cur.Project = o.Project
			d, ok := decide(cur)
			put := p.Writable()
			put.Config = withConfig(put.Config, d.Config)
			put.Devices = withDevices(put.Devices, d.Devices)
			return put, ok
		})
	case KindStorageVolume:
		err = c.Server.ChangeVolume(o.Project, o.Pool, o.Name, func(v api.StorageVolume) (api.StorageVolumePut, bool) {
			d, ok := decide(volumeObject(o, v))
			put := v.Writable()
			put.Config = withConfig(put.Config, d.Config)
			return put, ok
		})
	case KindNetwork:
		err = c.Server.ChangeNetwork(o.Name, func(n api.Network) (api.NetworkPut, bool) {
			d, ok := decide(networkObject(n))
			put := n.Writable()
			put.Config = withConfig(put.Config, d.Config)
			return put, ok
		})
	case KindNetworkACL:
		err = c.Server.ChangeNetworkACL(o.Name, func(a api.NetworkACL) (api.NetworkACLPut, bool) {
			d, ok := decide(aclObject(a))
			put := a.Writable()
			put.Config = withConfig(put.Config, d.Config)
			if d.SetIngress {
				put.Ingress = apiRules(d.Ingress)
			}
			if d.SetEgress {
				put.Egress = apiRules(d.Egress)
			}
			return put, ok
		})
	default:
		err = errors.New("not a kind that carries an applied record: " + o.Kind)
	}
	switch {
	case err != nil:
		return Difference{}, false, err
	case changed:
		return Difference{}, false, errChanged
	case !writing:
		return after, false, nil
	}

	cur, err := c.read(o)
	if err != nil {
		return Difference{}, true, err
	}
	after, err = judge(cur)
	if errors.Is(err, errChanged) {
		return Difference{}, true, nil // written, and somebody changed it again at once: the next pass looks
	}
	return after, true, err
}

// read reads one object again.
func (c *Corrector) read(o Object) (Object, error) {
	switch o.Kind {
	case KindInstance:
		inst, err := c.Server.Instance(o.Project, o.Name)
		if err != nil {
			return Object{}, err
		}
		return instanceObject(*inst), nil
	case KindProfile:
		p, err := c.Server.Profile(o.Project, o.Name)
		if err != nil {
			return Object{}, err
		}
		cur := profileObject(*p)
		cur.Project = o.Project
		return cur, nil
	case KindStorageVolume:
		v, err := c.Server.Volume(o.Project, o.Pool, o.Name)
		if err != nil {
			return Object{}, err
		}
		return volumeObject(o, *v), nil
	case KindNetwork:
		n, err := c.Server.Network(o.Name)
		if err != nil {
			return Object{}, err
		}
		return networkObject(*n), nil
	case KindNetworkACL:
		a, err := c.Server.NetworkACL(o.Name)
		if err != nil {
			return Object{}, err
		}
		return aclObject(*a), nil
	}
	return Object{}, errors.New("not a kind that carries an applied record: " + o.Kind)
}

// volumeObject is a volume read on its own, which is told its project and pool by the one that asked.
func volumeObject(o Object, v api.StorageVolume) Object {
	return Object{Kind: KindStorageVolume, Project: o.Project, Pool: o.Pool, Name: o.Name, Config: v.Config}
}

// withConfig is config with set merged in, as a new map: what was read is not changed.
func withConfig(config, set map[string]string) map[string]string {
	out := make(map[string]string, len(config)+len(set))
	for k, v := range config {
		out[k] = v
	}
	for k, v := range set {
		out[k] = v
	}
	return out
}

// withDevices is devices with the blocks of set in place of the ones of the same name, as a new map.
func withDevices(devices api.DevicesMap, set map[string]map[string]string) api.DevicesMap {
	out := make(api.DevicesMap, len(devices)+len(set))
	for name, dev := range devices {
		out[name] = dev
	}
	for name, dev := range set {
		block := make(map[string]string, len(dev))
		for k, v := range dev {
			block[k] = v
		}
		out[name] = block
	}
	return out
}

func apiRules(rules []applied.Rule) []api.NetworkACLRule {
	out := make([]api.NetworkACLRule, len(rules))
	for i, r := range rules {
		out[i] = api.NetworkACLRule(r)
	}
	return out
}

func recordRules(rules []api.NetworkACLRule) []applied.Rule {
	out := make([]applied.Rule, len(rules))
	for i, r := range rules {
		out[i] = applied.Rule(r)
	}
	return out
}

func instanceObject(i api.Instance) Object {
	project := i.Project
	if project == "" {
		project = api.ProjectDefaultName
	}
	return Object{Kind: KindInstance, Project: project, Name: i.Name, Config: i.Config, Devices: i.Devices, Profiles: i.Profiles, Status: i.Status,
		Container: i.Type != string(api.InstanceTypeVM)}
}

func profileObject(p api.Profile) Object {
	project := p.Project
	if project == "" {
		project = api.ProjectDefaultName
	}
	return Object{Kind: KindProfile, Project: project, Name: p.Name, Config: p.Config, Devices: p.Devices}
}

func networkObject(n api.Network) Object {
	o := Object{Kind: KindNetwork, Name: n.Name, Config: n.Config}
	for _, u := range n.UsedBy {
		if _, ok := instanceRef(u); ok {
			o.InUse = true
		}
	}
	return o
}

func aclObject(a api.NetworkACL) Object {
	return Object{Kind: KindNetworkACL, Name: a.Name, Config: a.Config, Ingress: recordRules(a.Ingress), Egress: recordRules(a.Egress)}
}

// instanceRef reads an entry of a used_by list: the "project/name" of the instance it names, and whether it names one.
func instanceRef(entry string) (string, bool) {
	u, err := url.Parse(entry)
	if err != nil {
		return "", false
	}
	parts := strings.Split(strings.TrimPrefix(u.Path, "/1.0/"), "/")
	if len(parts) < 2 || parts[0] != "instances" {
		return "", false
	}
	project := u.Query().Get("project")
	if project == "" {
		project = api.ProjectDefaultName
	}
	return project + "/" + parts[1], true
}

// list reads every object of the kinds that carry a record, across the projects.
func (c *Corrector) list() ([]Object, error) {
	var out []Object
	instances, err := c.Server.Instances()
	if err != nil {
		return nil, err
	}
	running := map[string]bool{}
	for _, i := range instances {
		o := instanceObject(i)
		if o.Status != "Stopped" {
			running[o.Project+"/"+o.Name] = true
		}
		out = append(out, o)
	}
	profiles, err := c.Server.Profiles()
	if err != nil {
		return nil, err
	}
	for _, p := range profiles {
		o := profileObject(p)
		for _, u := range p.UsedBy {
			if ref, ok := instanceRef(u); ok && running[ref] {
				o.InUse = true
			}
		}
		out = append(out, o)
	}
	volumes, err := c.Server.Volumes()
	if err != nil {
		return nil, err
	}
	for _, v := range volumes {
		project := v.Project
		if project == "" {
			project = api.ProjectDefaultName
		}
		out = append(out, Object{Kind: KindStorageVolume, Project: project, Pool: v.Pool, Name: v.Name, Config: v.Config})
	}
	networks, err := c.Server.Networks()
	if err != nil {
		return nil, err
	}
	for _, n := range networks {
		out = append(out, networkObject(n))
	}
	acls, err := c.Server.NetworkACLs()
	if err != nil {
		return nil, err
	}
	for _, a := range acls {
		out = append(out, aclObject(a))
	}
	return out, nil
}
