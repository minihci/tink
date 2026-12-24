package authz

import "fmt"

// Volume names a custom storage volume.
type Volume struct{ Project, Pool, Name string }

func (v Volume) object() string {
	return fmt.Sprintf("storage_volume:%s/%s/custom/%s", v.Project, v.Pool, v.Name)
}

// Instance names an instance.
type Instance struct{ Project, Name string }

// Copy is a volume the daemon copies and where its restore points land. A restore point is a volume named SOURCE-bk-TIME in the source's project on each target
// pool (docs/volume-backup.md).
type Copy struct {
	Source      Volume
	TargetPools []string
}

// The kinds of object the daemon keeps as applied.
const (
	KindInstance      = "instance"
	KindProfile       = "profile"
	KindStorageVolume = "storage-volume"
	KindNetwork       = "network"
	KindNetworkACL    = "network-acl"
)

// Object names an object the daemon keeps as it was applied: one that a stack owns and that carries an applied record. Pool is a volume's.
type Object struct{ Kind, Project, Pool, Name string }

// object is the object as Incus names it, and "" for a kind it does not keep.
func (o Object) object() string {
	switch o.Kind {
	case KindInstance:
		return fmt.Sprintf("instance:%s/%s", o.Project, o.Name)
	case KindProfile:
		return fmt.Sprintf("profile:%s/%s", o.Project, o.Name)
	case KindStorageVolume:
		return Volume{Project: o.Project, Pool: o.Pool, Name: o.Name}.object()
	case KindNetwork:
		return fmt.Sprintf("network:%s/%s", o.Project, o.Name)
	case KindNetworkACL:
		return fmt.Sprintf("network_acl:%s/%s", o.Project, o.Name)
	}
	return ""
}

// Scope is what the daemon touches on one server. It is read from the server when the scriptlet is generated, so the rules name what is there and not what
// someone remembered to write.
type Scope struct {
	// Status is the volume the status document is written on (its config), or nil when the daemon publishes none.
	Status *Volume
	// Copies are the volumes that carry a copy policy.
	Copies []Copy
	// Kept are the objects a stack owns that carry an applied record: the daemon puts back what differs from it, and starts such an instance.
	Kept []Object
}

// DaemonRules are the rules for the daemon's certificate: the pairs it was asked for on Incus 7.5.1 (a daemon, a scheduler, a copy and the status write,
// run as a TLS client against a scriptlet that recorded every request: L-2026-10-26c), and no others.
//
// To keep what stacks own as it was applied it reads every instance, profile, network and network ACL (the comparison has to find the ones a stack
// owns) and the lifecycle events, and it holds an edit right on each object in Scope.Kept and the right to change the state of each instance there: the
// pairs it was asked for on Incus 7.8 when it put back one object of each kind and started a stopped instance (L-2026-12-24).
//
// There is no right to create or run anything in an instance, to reach its files or its console, to change a project, or to touch certificates or the
// server's config, and no right to edit an instance, a profile or a network that no stack owns. An edit right on an instance covers its devices, and a
// device can be a way into the host, which is why the status document is on a volume; the instances a stack owns are the exception this daemon is for,
// so on a server where it corrects, the narrowing limits the certificate to tink's own objects and is not a confinement. Incus's edit right also covers
// delete: what keeps the daemon from deleting is that its code has no such call (internal/drift). What else it can write is: the config of one status
// volume, the volumes it copies (their config and their snapshots) and the restore points it creates.
func DaemonRules(s Scope) []Rule {
	var rules []Rule
	view := func(prefix string) {
		rules = append(rules, Rule{Object: prefix, Entitlement: "can_view", Prefix: true})
	}

	// What it reads, everywhere: the scheduler lists the volumes and the pools to find the policies, and every list the server answers asks for each
	// object it would list.
	rules = append(rules, Rule{Object: "server:incus", Entitlement: "can_view"})
	view("project:")
	view("storage_pool:")
	view("storage_volume:")
	view("image:")

	// The comparison lists what a record can be on, and is woken by the lifecycle events of every project.
	view("instance:")
	view("profile:")
	view("network:")
	view("network_acl:")
	rules = append(rules, Rule{Object: "project:", Entitlement: "can_view_events", Prefix: true})

	if s.Status != nil {
		rules = append(rules, Rule{Object: s.Status.object(), Entitlement: "can_edit"})
	}

	waits := map[string]bool{}
	for _, o := range s.Kept {
		object := o.object()
		if object == "" {
			continue
		}
		rules = append(rules, Rule{Object: object, Entitlement: "can_edit"})
		if o.Kind == KindInstance {
			// the start, and the wait for the write and for the start
			rules = append(rules, Rule{Object: object, Entitlement: "can_update_state"})
			if !waits[o.Project] {
				waits[o.Project] = true
				rules = append(rules, Rule{Object: fmt.Sprintf("project:%s", o.Project), Entitlement: "can_view_operations"})
			}
		}
	}

	created := map[string]bool{}
	for _, c := range s.Copies {
		src := c.Source.object()
		rules = append(rules,
			Rule{Object: src, Entitlement: "can_edit"},
			Rule{Object: src, Entitlement: "can_manage_snapshots"},
			Rule{Object: fmt.Sprintf("project:%s", c.Source.Project), Entitlement: "can_view_operations"},
		)
		if !created[c.Source.Project] {
			created[c.Source.Project] = true
			rules = append(rules, Rule{Object: fmt.Sprintf("project:%s", c.Source.Project), Entitlement: "can_create_storage_volumes"})
		}
		for _, pool := range c.TargetPools {
			rules = append(rules, Rule{
				Object:      Volume{Project: c.Source.Project, Pool: pool, Name: c.Source.Name + "-bk-"}.object(),
				Entitlement: "can_edit",
				Prefix:      true,
			})
		}
	}

	return rules
}
