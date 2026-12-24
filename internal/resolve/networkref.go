package resolve

import (
	"sort"

	incus "github.com/lxc/incus/v7/client"

	"github.com/minihci/tink/internal/finding"
	"github.com/minihci/tink/internal/incusapi"
)

// A NIC names the network it is on (`network:` on the device, of an instance or of a profile). One the stack declares is an ordering edge and is
// created first. One it does not declare has to be on the server already: if it is not, Incus refuses the instance at apply, and plan used to say
// "would create" all the same (#146). That is now a block, by name, so a plan can be trusted before anything is written. A server that cannot be
// asked (403, a dropped connection) is a warning that says so and never "missing", the same rule as every other lookup.

// declaredNetworks is the set of network names the WHOLE stack declares: a network and what is on it land in different levels.
func declaredNetworks(resources []Resource) map[string]bool {
	out := map[string]bool{}
	for _, r := range resources {
		if r.Kind == KindNetwork {
			out[r.Name] = true
		}
	}
	return out
}

// withNetworkReferences adds, to the plan of an instance or a profile, what is wrong with the networks its NICs name, and blocks the resource when
// one exists nowhere. A plan that is blocked already stays blocked for its own reason, with this one added.
func withNetworkReferences(server incus.InstanceServer, r Resource, declared map[string]bool, p PlannedResource) PlannedResource {
	names := make([]string, 0, len(r.Devices))
	for name := range r.Devices {
		names = append(names, name)
	}
	sort.Strings(names)
	checked := map[string]bool{}
	for _, name := range names {
		dev := r.Devices[name]
		network := dev["network"]
		if dev["type"] != "nic" || network == "" || declared[network] || checked[network] {
			continue
		}
		checked[network] = true
		_, _, found, err := incusapi.LookupNetwork(server, network)
		switch {
		case err != nil:
			p.Findings = append(p.Findings, finding.Warnf(reasonNetworkUnchecked, "", "device %q is on the network %q, which this stack does not declare, and the server could not be asked whether it exists: %v", name, network, err))
		case !found:
			p.Findings = append(p.Findings, finding.Errorf(reasonNetworkMissing, "", "device %q is on the network %q, which this stack does not declare and the server does not have: declare it (kind: network) or create it first", name, network))
			p.Action = ActionBlocked
		}
	}
	return p
}
