package resolve

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"github.com/minihci/tink/internal/incusapi"
	"github.com/minihci/tink/internal/ownership"
)

// Removing what a stack no longer declares (the MVP design, section 3; docs/ownership.md, "Removing what is no longer declared").
//
// A stack is the set of files tink was given. What it owns on the server is every object that carries both stamps: the stack's name in
// user.tink.intent.stack, and in user.tink.intent.resource the address of the very object the stamp is on (ownership.Classify answers Here). An
// object that is owned and that no document of the files declares is "no longer declared", and that is the only thing this file ever lists. An
// object with no stamp, one that another stack stamped, a copy (it carries the stamps of what it was copied from) and one that has the owner stamp
// and no resource stamp are not the stack's to delete, and are not listed at all, not even as kept.
//
// Of what is listed, some stays:
//
//   - Data stays unless asked for. A custom storage volume and a virtual machine hold what cannot be made again from the stack file, so they are
//     kept and say "kept, holds data"; `tink plan apply --delete-data` deletes them too. A container is not data: its root disk and its
//     snapshots go with it, and the list says so (with the number of snapshots), more loudly when no volume is attached to it.
//   - What Incus itself never deletes stays: a project's profile "default" and the project "default".
//   - What something that stays still uses stays too: a profile an instance outside the list uses, a bridge with such an instance on it, an ACL
//     on such a bridge, a volume attached to one, a project that still holds anything. It says what uses it.
//
// The order is the one the server accepts: instances, profiles, volumes, images, networks, ACLs, and a project last, when nothing but its default
// profile and cached images would be left in it (the cached images are the server's copies of pulled images, nobody's data, and go with it).
//
// PlanRemoval only reads. Remove deletes, one object at a time in that order, and stops at the first failure: the next apply lists again from the
// server, so it finishes what was left. Nothing here decides whether to delete: the command asks a person (or is told --yes), and deletes nothing
// when the apply before it left anything blocked or failed. The daemon never calls this.

// Undeclared is one object on the server that this stack owns and that its files do not declare.
type Undeclared struct {
	Kind    Kind
	Project string // empty for a project, a network and a network ACL, which have none
	Pool    string // a storage volume's
	Name    string // an image's is its alias
	// Address is the object's address (ownership.Address): what its resource stamp holds, and how it is named in every list.
	Address string
	// Data says the object holds what the stack file cannot make again: a custom storage volume or a virtual machine.
	Data bool
	// Note is what a person should know before it is deleted: for a container, what happens to what it wrote.
	Note string
	// KeptBecause is why an object stays, for one in Removal.Kept: "kept, holds data", or what still uses it.
	KeptBecause string

	running      bool     // an instance that has to be stopped first
	fingerprint  string   // an image's
	cachedImages []string // a project's: the fingerprints of the cached images that go with it
}

// Removal is what a stack no longer declares, sorted into what would go and what stays.
type Removal struct {
	Stack string
	// Delete is what would be deleted, in the order it would be.
	Delete []Undeclared
	// Kept is what stays, each with KeptBecause.
	Kept []Undeclared
}

// Empty reports that the stack declares everything it owns.
func (r Removal) Empty() bool { return len(r.Delete) == 0 && len(r.Kept) == 0 }

const keptHoldsData = "kept, holds data"

// What Incus itself never deletes: every project's profile "default", and the project "default". A stack can own one (claimed with --adopt) and stop
// declaring it; asking the server to delete it is refused, and would be refused again at every apply, so it is kept and says why.
const (
	keptDefaultProfile = "Incus never deletes a project's default profile"
	keptDefaultProject = "Incus never deletes the project default"
)

// usedByKey turns one entry of an object's used_by list into the address of what it names, in the form the resource stamp uses, so that it can be
// compared with what is going and shown to a person. An image is named by its fingerprint ("image/PROJECT/FINGERPRINT": a cached image has no alias),
// and an entry tink has no address for is returned as its path.
func usedByKey(entry string) string {
	u, err := url.Parse(entry)
	if err != nil {
		return entry
	}
	project := u.Query().Get("project")
	if project == "" {
		project = api.ProjectDefaultName
	}
	parts := strings.Split(strings.TrimPrefix(u.Path, "/1.0/"), "/")
	switch {
	case len(parts) >= 2 && parts[0] == "instances":
		return ownership.Address(ownership.KindInstance, project, "", parts[1])
	case len(parts) == 2 && parts[0] == "profiles":
		return ownership.Address(ownership.KindProfile, project, "", parts[1])
	case len(parts) == 2 && parts[0] == "networks":
		return ownership.Address(ownership.KindNetwork, "", "", parts[1])
	case len(parts) == 2 && parts[0] == "network-acls":
		return ownership.Address(ownership.KindNetworkACL, "", "", parts[1])
	case len(parts) == 2 && parts[0] == "images":
		return "image/" + project + "/" + parts[1]
	case len(parts) >= 5 && parts[0] == "storage-pools" && parts[2] == "volumes":
		switch parts[3] {
		case "custom":
			return ownership.Address(ownership.KindStorageVolume, project, parts[1], parts[4])
		case "container", "virtual-machine": // an instance's own root volume: the instance
			return ownership.Address(ownership.KindInstance, project, "", parts[4])
		}
	}
	return u.Path
}

// stillUsedBy is the entries of a used_by list that are not going, as addresses, sorted. skip names entries that never count.
func stillUsedBy(usedBy []string, going map[string]bool, skip func(key string) bool) []string {
	seen := map[string]bool{}
	var out []string
	for _, entry := range usedBy {
		key := usedByKey(entry)
		if going[key] || seen[key] || (skip != nil && skip(key)) {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// named is "A", or "A and 2 more".
func named(what []string) string {
	if len(what) == 1 {
		return what[0]
	}
	return fmt.Sprintf("%s and %d more", what[0], len(what)-1)
}

// attachedVolumes is the names of the custom volumes among an instance's devices (its own and its profiles'), sorted.
func attachedVolumes(inst api.Instance) []string {
	devices := inst.ExpandedDevices
	if len(devices) == 0 {
		devices = inst.Devices
	}
	var out []string
	for _, d := range devices {
		if d["type"] == "disk" && d["pool"] != "" && d["source"] != "" && !strings.HasPrefix(d["source"], "/") {
			out = append(out, d["source"])
		}
	}
	sort.Strings(out)
	return out
}

// PlanRemoval lists what the stack these resources are no longer declares, and what of it would go. It only reads. deleteData is whether the data
// (storage volumes and virtual machines) would go too. A set of resources with no kind: stack has no name, owns nothing, and gets an empty answer
// without the server being asked.
func PlanRemoval(server incus.InstanceServer, resources []Resource, deleteData bool) (Removal, error) {
	stack, err := StackName(resources)
	if err != nil || stack == "" {
		return Removal{}, err
	}
	out := Removal{Stack: stack}
	declared := map[string]bool{}
	for _, r := range resources {
		if stampedKind(r.Kind) {
			declared[addressOf(r)] = true
		}
	}
	// owned says whether an object with this config at this address is the stack's and no longer declared.
	owned := func(config map[string]string, address string) bool {
		state, _ := ownership.Classify(config, stack, address)
		return state == ownership.Here && !declared[address]
	}
	going := map[string]bool{}
	del := func(u Undeclared) {
		going[u.Address] = true
		out.Delete = append(out.Delete, u)
	}
	keep := func(u Undeclared, because string) {
		u.KeptBecause = because
		out.Kept = append(out.Kept, u)
	}
	fail := func(what string, err error) (Removal, error) {
		return Removal{}, fmt.Errorf("listing what stack %s owns on the server (%s): %w", stack, what, err)
	}

	instances, err := server.GetInstancesAllProjects(api.InstanceTypeAny)
	if err != nil {
		return fail("instances", err)
	}
	sort.Slice(instances, func(i, j int) bool {
		return instances[i].Project+"/"+instances[i].Name < instances[j].Project+"/"+instances[j].Name
	})
	for _, inst := range instances {
		address := ownership.Address(ownership.KindInstance, inst.Project, "", inst.Name)
		if !owned(inst.Config, address) {
			continue
		}
		u := Undeclared{Kind: KindInstance, Project: inst.Project, Name: inst.Name, Address: address, running: inst.StatusCode != api.Stopped && inst.Status != "Stopped"}
		if inst.Type == string(api.InstanceTypeVM) {
			u.Data = true
			u.Note = "a virtual machine: its disk and everything on it is deleted"
			if !deleteData {
				keep(u, keptHoldsData)
				continue
			}
		} else {
			// Its snapshots go with it too, and nothing else in the list says they exist. Asked only for a container that is on the list.
			snapshots, err := server.UseProject(inst.Project).GetInstanceSnapshotNames(inst.Name)
			if err != nil {
				return fail("the snapshots of "+address, err)
			}
			goes := "its root disk goes with it"
			if n := len(snapshots); n == 1 {
				goes = "its root disk and its 1 snapshot go with it"
			} else if n > 1 {
				goes = fmt.Sprintf("its root disk and its %d snapshots go with it", n)
			}
			if vols := attachedVolumes(inst); len(vols) > 0 {
				u.Note = "a container: " + goes + "; its volumes (" + strings.Join(vols, ", ") + ") are objects of their own"
			} else {
				u.Note = "a container: " + goes + ", and no volume is attached, so everything it wrote is deleted"
			}
		}
		del(u)
	}

	profiles, err := server.GetProfilesAllProjects()
	if err != nil {
		return fail("profiles", err)
	}
	sort.Slice(profiles, func(i, j int) bool {
		return profiles[i].Project+"/"+profiles[i].Name < profiles[j].Project+"/"+profiles[j].Name
	})
	for _, p := range profiles {
		address := ownership.Address(ownership.KindProfile, p.Project, "", p.Name)
		if !owned(p.Config, address) {
			continue
		}
		u := Undeclared{Kind: KindProfile, Project: p.Project, Name: p.Name, Address: address}
		if p.Name == api.ProjectDefaultName {
			keep(u, keptDefaultProfile)
			continue
		}
		if users := stillUsedBy(p.UsedBy, going, nil); len(users) > 0 {
			keep(u, "still used by "+named(users))
			continue
		}
		del(u)
	}

	pools, err := server.GetStoragePoolNames()
	if err != nil {
		return fail("storage pools", err)
	}
	sort.Strings(pools)
	var volumes []Undeclared
	for _, pool := range pools {
		vols, err := server.GetStoragePoolVolumesAllProjects(pool)
		if err != nil {
			return fail("the volumes of pool "+pool, err)
		}
		for _, v := range vols {
			address := ownership.Address(ownership.KindStorageVolume, v.Project, pool, v.Name)
			if v.Type != "custom" || !owned(v.Config, address) {
				continue
			}
			u := Undeclared{Kind: KindStorageVolume, Project: v.Project, Pool: pool, Name: v.Name, Address: address, Data: true,
				Note: "a storage volume: its contents and its snapshots are deleted"}
			switch users := stillUsedBy(v.UsedBy, going, nil); {
			case !deleteData:
				u.KeptBecause = keptHoldsData
			case len(users) > 0:
				u.KeptBecause = "still used by " + named(users)
			}
			volumes = append(volumes, u)
		}
	}
	sort.Slice(volumes, func(i, j int) bool { return volumes[i].Address < volumes[j].Address })
	for _, u := range volumes {
		if u.KeptBecause != "" {
			out.Kept = append(out.Kept, u)
			continue
		}
		del(u)
	}

	images, err := server.GetImagesAllProjects()
	if err != nil {
		return fail("images", err)
	}
	cached := map[string]bool{} // "image/PROJECT/FINGERPRINT" of the cached images
	var ownedImages []Undeclared
	for _, img := range images {
		if img.Cached {
			cached["image/"+img.Project+"/"+img.Fingerprint] = true
		}
		for _, alias := range img.Aliases {
			address := ownership.Address(ownership.KindImage, img.Project, "", alias.Name)
			if owned(img.Properties, address) {
				ownedImages = append(ownedImages, Undeclared{Kind: KindImage, Project: img.Project, Name: alias.Name, Address: address, fingerprint: img.Fingerprint})
				break
			}
		}
	}
	sort.Slice(ownedImages, func(i, j int) bool { return ownedImages[i].Address < ownedImages[j].Address })
	for _, u := range ownedImages {
		going["image/"+u.Project+"/"+u.fingerprint] = true // a used_by list names an image by its fingerprint
		del(u)
	}

	networks, err := server.GetNetworks()
	if err != nil {
		return fail("networks", err)
	}
	sort.Slice(networks, func(i, j int) bool { return networks[i].Name < networks[j].Name })
	for _, n := range networks {
		address := ownership.Address(ownership.KindNetwork, "", "", n.Name)
		if !n.Managed || !owned(n.Config, address) {
			continue
		}
		u := Undeclared{Kind: KindNetwork, Name: n.Name, Address: address}
		if users := stillUsedBy(n.UsedBy, going, nil); len(users) > 0 {
			keep(u, "still used by "+named(users))
			continue
		}
		del(u)
	}

	acls, err := server.GetNetworkACLs()
	if err != nil {
		return fail("network ACLs", err)
	}
	sort.Slice(acls, func(i, j int) bool { return acls[i].Name < acls[j].Name })
	for _, a := range acls {
		address := ownership.Address(ownership.KindNetworkACL, "", "", a.Name)
		if !owned(a.Config, address) {
			continue
		}
		u := Undeclared{Kind: KindNetworkACL, Name: a.Name, Address: address}
		if users := stillUsedBy(a.UsedBy, going, nil); len(users) > 0 {
			keep(u, "still used by "+named(users))
			continue
		}
		del(u)
	}

	projects, err := server.GetProjects()
	if err != nil {
		return fail("projects", err)
	}
	sort.Slice(projects, func(i, j int) bool { return projects[i].Name < projects[j].Name })
	for _, p := range projects {
		address := ownership.Address(ownership.KindProject, "", "", p.Name)
		if !owned(p.Config, address) {
			continue
		}
		u := Undeclared{Kind: KindProject, Name: p.Name, Address: address}
		if p.Name == api.ProjectDefaultName {
			keep(u, keptDefaultProject)
			continue
		}
		defaultProfile := ownership.Address(ownership.KindProfile, p.Name, "", api.ProjectDefaultName)
		holds := stillUsedBy(p.UsedBy, going, func(key string) bool {
			if cached[key] {
				u.cachedImages = append(u.cachedImages, strings.TrimPrefix(key, "image/"+p.Name+"/"))
				return true
			}
			return key == defaultProfile // every project has one, and it goes with the project
		})
		if len(holds) > 0 {
			u.cachedImages = nil
			keep(u, "still holds "+named(holds))
			continue
		}
		sort.Strings(u.cachedImages)
		if n := len(u.cachedImages); n > 0 {
			u.Note = fmt.Sprintf("a project that is then empty: %d cached image(s) in it go with it", n)
		} else {
			u.Note = "a project that is then empty"
		}
		del(u)
	}
	// A default profile goes with its project: one whose project is going does not stay, so it is not said to.
	kept := out.Kept[:0]
	for _, u := range out.Kept {
		if u.Kind == KindProfile && u.Name == api.ProjectDefaultName && going[ownership.Address(ownership.KindProject, "", "", u.Project)] {
			continue
		}
		kept = append(kept, u)
	}
	out.Kept = kept
	return out, nil
}

// RemovalResult is how a Remove ended.
type RemovalResult struct {
	// Deleted is what went, in order.
	Deleted []Undeclared
	// Left is what was to go and is still there: the object whose deletion failed, and every one after it.
	Left []Undeclared
}

// Remove deletes objects, in the order given (PlanRemoval's), and reports each on progress as it goes. It stops at the first failure and at an
// interrupt, with what went and what is left in the result: nothing is undone, and the next apply lists again from the server. An object that is
// already gone counts as deleted.
func Remove(ctx context.Context, server incus.InstanceServer, objects []Undeclared, progress func(format string, args ...any)) (RemovalResult, error) {
	var res RemovalResult
	for i, u := range objects {
		if err := ctx.Err(); err != nil {
			res.Left = objects[i:]
			return res, fmt.Errorf("deleting interrupted before %s: %w", u.Address, err)
		}
		err := incusapi.BoundedDo(defaultOpTimeout, "deleting "+u.Address, func() error { return removeOne(server, u) })
		if err != nil && !incusapi.IsNotFound(err) {
			res.Left = objects[i:]
			return res, fmt.Errorf("%s: %w", u.Address, err)
		}
		res.Deleted = append(res.Deleted, u)
		if progress != nil {
			progress("%s: deleted", u.Address)
		}
	}
	return res, nil
}

// removeOne deletes one object. An instance is stopped first (Incus refuses to delete a running one), without waiting for it to shut down by
// itself: it is about to be deleted.
func removeOne(server incus.InstanceServer, u Undeclared) error {
	switch u.Kind {
	case KindInstance:
		scoped := server.UseProject(u.Project)
		if u.running {
			op, err := scoped.UpdateInstanceState(u.Name, api.InstanceStatePut{Action: "stop", Force: true, Timeout: -1}, "")
			if err != nil {
				return fmt.Errorf("stopping it: %w", err)
			}
			if err := op.Wait(); err != nil && !strings.Contains(err.Error(), "already stopped") {
				return fmt.Errorf("stopping it: %w", err)
			}
		}
		op, err := scoped.DeleteInstance(u.Name)
		if err != nil {
			return err
		}
		return op.Wait()
	case KindProfile:
		return server.UseProject(u.Project).DeleteProfile(u.Name)
	case KindStorageVolume:
		return server.UseProject(u.Project).DeleteStoragePoolVolume(u.Pool, "custom", u.Name)
	case KindImage:
		return deleteImage(server.UseProject(u.Project), u.fingerprint)
	case KindNetwork:
		return server.DeleteNetwork(u.Name)
	case KindNetworkACL:
		return server.DeleteNetworkACL(u.Name)
	case KindProject:
		scoped := server.UseProject(u.Name)
		for _, fp := range u.cachedImages {
			if err := deleteImage(scoped, fp); err != nil && !incusapi.IsNotFound(err) {
				return fmt.Errorf("deleting its cached image %s: %w", shortFingerprint(fp), err)
			}
		}
		return server.DeleteProject(u.Name)
	}
	return fmt.Errorf("tink does not delete a %s", u.Kind)
}

func deleteImage(server incus.InstanceServer, fingerprint string) error {
	op, err := server.DeleteImage(fingerprint)
	if err != nil {
		return err
	}
	return op.Wait()
}

func shortFingerprint(fp string) string {
	if len(fp) > 12 {
		return fp[:12]
	}
	return fp
}
