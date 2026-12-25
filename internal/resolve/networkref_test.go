package resolve

import (
	"net/http"
	"strings"
	"testing"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
)

// #146: plan accepted a NIC on a network that existed nowhere, and only apply found out. A NIC's network that the stack does not declare and the
// server does not have now blocks the instance (or the profile) in the plan, by name. One the stack declares is created first; one the server has
// is used as it is; and a server that cannot be asked is a warning that says so, never "missing".

// netFake is ownFake with a network lookup that can be refused.
type netFake struct {
	*ownFake
	refuse error
}

func (f *netFake) UseProject(string) incus.InstanceServer { return f }

func (f *netFake) GetNetwork(n string) (*api.Network, string, error) {
	if f.refuse != nil {
		return nil, "", f.refuse
	}
	return f.ownFake.GetNetwork(n)
}

func nicOn(network string) map[string]map[string]string {
	return map[string]map[string]string{
		"eth0": {"type": "nic", "name": "eth0", "network": network},
		"root": {"type": "disk", "path": "/", "pool": "default"},
	}
}

func TestANICOnANetworkThatExistsNowhereBlocksThePlan(t *testing.T) {
	inst := Resource{Kind: KindInstance, Name: "web", Image: "images:alpine/3.20", Devices: nicOn("nowhere0")}
	plan := func(f *netFake, resources ...Resource) PlannedResource {
		t.Helper()
		opts := NewPlanOptions(true).ForResources(resources)
		plans, err := PlanWithOptions(f, resources[:1], opts)
		if err != nil {
			t.Fatal(err)
		}
		return plans[0]
	}

	// neither declared nor on the server
	p := plan(&netFake{ownFake: newOwnFake()}, inst)
	if p.Action != ActionBlocked {
		t.Fatalf("action %v, want blocked; findings %v", p.Action, details(p.Findings))
	}
	if d := strings.Join(details(p.Blocked()), "\n"); !strings.Contains(d, `"nowhere0"`) || !strings.Contains(d, `device "eth0"`) {
		t.Errorf("the block names the network and the device: %q", d)
	}

	// declared by the stack: it is created first
	p = plan(&netFake{ownFake: newOwnFake()}, inst, Resource{Kind: KindNetwork, Name: "nowhere0"})
	if p.Action != ActionCreate || len(p.Blocked()) != 0 {
		t.Errorf("declared in the stack: action %v, blocked %v", p.Action, details(p.Blocked()))
	}

	// on the server already
	f := &netFake{ownFake: newOwnFake()}
	f.networks["nowhere0"] = &api.Network{Name: "nowhere0", Managed: true}
	if p = plan(f, inst); p.Action != ActionCreate || len(p.Blocked()) != 0 {
		t.Errorf("on the server: action %v, blocked %v", p.Action, details(p.Blocked()))
	}

	// the server cannot be asked: unverified, not missing
	p = plan(&netFake{ownFake: newOwnFake(), refuse: api.StatusErrorf(http.StatusForbidden, "not authorized")}, inst)
	if p.Action != ActionCreate || len(p.Blocked()) != 0 {
		t.Errorf("a refused lookup: action %v, blocked %v", p.Action, details(p.Blocked()))
	}
	if w := strings.Join(details(p.Warnings()), "\n"); !strings.Contains(w, `"nowhere0"`) || !strings.Contains(w, "could not be asked") {
		t.Errorf("a refused lookup is a warning that says so: %q", w)
	}

	// a profile's NIC is held to the same rule
	prof := Resource{Kind: KindProfile, Name: "base", Devices: nicOn("nowhere0")}
	if p = plan(&netFake{ownFake: newOwnFake()}, prof); p.Action != ActionBlocked || !strings.Contains(strings.Join(details(p.Blocked()), "\n"), `"nowhere0"`) {
		t.Errorf("a profile: action %v, blocked %v", p.Action, details(p.Blocked()))
	}
}
