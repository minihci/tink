package resolve

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"github.com/minihci/tink/internal/ownership"
)

// Removing what a stack no longer declares (the MVP design, section 3). The rule under test: an object is deleted only if both its stamps say it is this
// stack's and this object, and the stack's files no longer declare it; data stays unless asked for; what something that stays still uses stays too.

// removeFake is a server as the removal pass sees it: the lists it reads, and every delete and stop recorded in order. Anything else it is asked
// panics through the nil embedded interface, so a test also says "and nothing else was called".
type removeFake struct {
	incus.InstanceServer
	project string // what UseProject scoped to

	shared *removeState
}

type removeState struct {
	instances []api.Instance
	profiles  []api.Profile
	volumes   map[string][]api.StorageVolume // by pool
	images    []api.Image
	networks  []api.Network
	acls      []api.NetworkACL
	projects  []api.Project
	snapshots map[string][]string // an instance's snapshot names, by "PROJECT/NAME"

	calls  []string // "stop instance/p/n", "delete instance/p/n", ...
	failOn string   // a call that fails
}

func newRemoveFake() *removeFake {
	return &removeFake{shared: &removeState{volumes: map[string][]api.StorageVolume{}}}
}

func (f *removeFake) UseProject(p string) incus.InstanceServer {
	return &removeFake{project: p, shared: f.shared}
}

func (f *removeFake) GetInstancesAllProjects(api.InstanceType) ([]api.Instance, error) {
	return f.shared.instances, nil
}
func (f *removeFake) GetInstanceSnapshotNames(n string) ([]string, error) {
	return f.shared.snapshots[f.project+"/"+n], nil
}
func (f *removeFake) GetProfilesAllProjects() ([]api.Profile, error) { return f.shared.profiles, nil }
func (f *removeFake) GetStoragePoolNames() ([]string, error) {
	return sortedKeys(f.shared.volumes), nil
}
func (f *removeFake) GetStoragePoolVolumesAllProjects(pool string) ([]api.StorageVolume, error) {
	return f.shared.volumes[pool], nil
}
func (f *removeFake) GetImagesAllProjects() ([]api.Image, error) { return f.shared.images, nil }
func (f *removeFake) GetNetworks() ([]api.Network, error)        { return f.shared.networks, nil }
func (f *removeFake) GetNetworkACLs() ([]api.NetworkACL, error)  { return f.shared.acls, nil }
func (f *removeFake) GetProjects() ([]api.Project, error)        { return f.shared.projects, nil }
func (f *removeFake) GetProject(n string) (*api.Project, string, error) {
	for _, p := range f.shared.projects {
		if p.Name == n {
			return &p, "", nil
		}
	}
	return nil, "", notFound
}

func (f *removeFake) call(what string) error {
	f.shared.calls = append(f.shared.calls, what)
	if what == f.shared.failOn {
		return errors.New("the server said no")
	}
	return nil
}

type doneOp struct{ incus.Operation }

func (doneOp) Wait() error                            { return nil }
func (doneOp) WaitContext(context.Context) error      { return nil }
func (doneOp) Get() api.Operation                     { return api.Operation{} }
func (doneOp) Cancel() error                          { return nil }
func (doneOp) Refresh() error                         { return nil }
func (doneOp) RemoveHandler(*incus.EventTarget) error { return nil }

func (f *removeFake) UpdateInstanceState(n string, put api.InstanceStatePut, _ string) (incus.Operation, error) {
	return doneOp{}, f.call(put.Action + " instance/" + f.project + "/" + n)
}
func (f *removeFake) DeleteInstance(n string) (incus.Operation, error) {
	return doneOp{}, f.call("delete instance/" + f.project + "/" + n)
}
func (f *removeFake) DeleteProfile(n string) error {
	return f.call("delete profile/" + f.project + "/" + n)
}
func (f *removeFake) DeleteStoragePoolVolume(pool, _, n string) error {
	return f.call("delete storage-volume/" + f.project + "/" + pool + "/" + n)
}
func (f *removeFake) DeleteImage(fp string) (incus.Operation, error) {
	return doneOp{}, f.call("delete image/" + f.project + "/" + fp)
}
func (f *removeFake) DeleteNetwork(n string) error    { return f.call("delete network/" + n) }
func (f *removeFake) DeleteNetworkACL(n string) error { return f.call("delete network-acl/" + n) }
func (f *removeFake) DeleteProject(n string) error    { return f.call("delete project/" + n) }

// stamps is the config of an object that stack made for address.
func stamps(stack, address string) map[string]string {
	return map[string]string{ownership.Key: stack, ownership.ResourceKey: address}
}

func container(project, name string, config map[string]string, devices map[string]map[string]string) api.Instance {
	return api.Instance{Name: name, Project: project, Type: "container", Status: "Running", InstancePut: api.InstancePut{Config: config, Devices: devices}}
}

func addresses(list []Undeclared) []string {
	var out []string
	for _, u := range list {
		out = append(out, u.Address)
	}
	return out
}

func findUndeclared(t *testing.T, list []Undeclared, address string) Undeclared {
	t.Helper()
	for _, u := range list {
		if u.Address == address {
			return u
		}
	}
	t.Fatalf("%s is not in %v", address, addresses(list))
	return Undeclared{}
}

func stackOf(name string, more ...Resource) []Resource {
	return append([]Resource{{Kind: KindStack, Name: name}}, more...)
}

// The guards on what may be listed at all: only an object that carries both stamps, for this stack and for the object it is, and that no declared
// resource is. An unstamped object, a copy, another stack's object and one with no resource stamp are not this stack's to delete, and are not even
// shown as kept.
func TestOnlyAnObjectWithBothStampsThatTheStackNoLongerDeclaresIsListed(t *testing.T) {
	f := newRemoveFake()
	f.shared.instances = []api.Instance{
		container("p", "gone", stamps("blog", "instance/p/gone"), nil),
		container("p", "declared", stamps("blog", "instance/p/declared"), nil),
		container("p", "unstamped", map[string]string{"user.note": "by hand"}, nil),
		container("p", "a-copy", stamps("blog", "instance/p/gone"), nil), // `incus copy gone a-copy` keeps every user.* key
		container("p", "theirs", stamps("shop", "instance/p/theirs"), nil),
		container("p", "unbound", map[string]string{ownership.Key: "blog"}, nil),
		container("q", "gone", stamps("blog", "instance/p/gone"), nil), // the same name in another project is another object
	}
	got, err := PlanRemoval(f, stackOf("blog", Resource{Kind: KindInstance, Name: "declared", Project: "p"}), false)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"instance/p/gone"}; !reflect.DeepEqual(addresses(got.Delete), want) {
		t.Errorf("to delete: %v, want %v", addresses(got.Delete), want)
	}
	if len(got.Kept) != 0 {
		t.Errorf("kept: %v, want none: what is not this stack's is not listed at all", addresses(got.Kept))
	}
	if got.Stack != "blog" {
		t.Errorf("stack %q", got.Stack)
	}
}

// The same guards for every kind that carries the stamps.
func TestEveryKindIsHeldToBothStamps(t *testing.T) {
	f := newRemoveFake()
	f.shared.profiles = []api.Profile{
		{Name: "gone", Project: "p", ProfilePut: api.ProfilePut{Config: stamps("blog", "profile/p/gone")}},
		{Name: "copy", Project: "p", ProfilePut: api.ProfilePut{Config: stamps("blog", "profile/p/gone")}},
		{Name: "default", Project: "p"},
	}
	f.shared.volumes["default"] = []api.StorageVolume{
		{Name: "gone", Project: "p", Type: "custom", StorageVolumePut: api.StorageVolumePut{Config: stamps("blog", "storage-volume/p/default/gone")}},
		{Name: "gone-bk-1", Project: "p", Type: "custom", StorageVolumePut: api.StorageVolumePut{Config: stamps("blog", "storage-volume/p/default/gone")}}, // a restore point carries its source's stamps
		{Name: "root", Project: "p", Type: "container", StorageVolumePut: api.StorageVolumePut{Config: stamps("blog", "storage-volume/p/default/root")}},   // not a custom volume
	}
	f.shared.images = []api.Image{
		{Fingerprint: "aaa", Project: "p", Aliases: []api.ImageAlias{{Name: "os"}}, ImagePut: api.ImagePut{Properties: stamps("blog", "image/p/os")}},
		{Fingerprint: "bbb", Project: "p", Aliases: []api.ImageAlias{{Name: "other"}}, ImagePut: api.ImagePut{Properties: stamps("blog", "image/p/os")}},
		{Fingerprint: "ccc", Project: "p", Cached: true},
	}
	f.shared.networks = []api.Network{
		{Name: "gone0", Managed: true, NetworkPut: api.NetworkPut{Config: stamps("blog", "network/gone0")}},
		{Name: "theirs0", Managed: true, NetworkPut: api.NetworkPut{Config: stamps("shop", "network/theirs0")}},
		{Name: "eth0"},
	}
	f.shared.acls = []api.NetworkACL{
		{NetworkACLPost: api.NetworkACLPost{Name: "gone-acl"}, NetworkACLPut: api.NetworkACLPut{Config: stamps("blog", "network-acl/gone-acl")}},
		{NetworkACLPost: api.NetworkACLPost{Name: "byhand"}},
	}
	got, err := PlanRemoval(f, stackOf("blog"), true)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"profile/p/gone", "storage-volume/p/default/gone", "image/p/os", "network/gone0", "network-acl/gone-acl"}
	if !reflect.DeepEqual(addresses(got.Delete), want) {
		t.Errorf("to delete:\n  %v\nwant\n  %v", addresses(got.Delete), want)
	}
	if len(got.Kept) != 0 {
		t.Errorf("kept: %v", addresses(got.Kept))
	}
}

// Data is kept by default: a storage volume and a virtual machine stay, and say why. A container goes, and the list says what happens to what it
// wrote: with a volume attached the volume is what holds its data and stays; with none, its root disk is all there is and goes with it.
func TestDataIsKeptUnlessAskedFor(t *testing.T) {
	f := newRemoveFake()
	vm := container("p", "vm", stamps("blog", "instance/p/vm"), nil)
	vm.Type = "virtual-machine"
	f.shared.instances = []api.Instance{
		container("p", "bare", stamps("blog", "instance/p/bare"), map[string]map[string]string{"root": {"type": "disk", "path": "/", "pool": "default"}}),
		container("p", "app", stamps("blog", "instance/p/app"), map[string]map[string]string{
			"root": {"type": "disk", "path": "/", "pool": "default"},
			"data": {"type": "disk", "path": "/data", "pool": "default", "source": "data"},
		}),
		vm,
	}
	f.shared.volumes["default"] = []api.StorageVolume{
		{Name: "data", Project: "p", Type: "custom", StorageVolumePut: api.StorageVolumePut{Config: stamps("blog", "storage-volume/p/default/data")},
			UsedBy: []string{"/1.0/instances/app?project=p"}},
	}

	got, err := PlanRemoval(f, stackOf("blog"), false)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"instance/p/app", "instance/p/bare"}; !reflect.DeepEqual(addresses(got.Delete), want) {
		t.Errorf("to delete: %v, want %v", addresses(got.Delete), want)
	}
	if want := []string{"instance/p/vm", "storage-volume/p/default/data"}; !reflect.DeepEqual(addresses(got.Kept), want) {
		t.Errorf("kept: %v, want %v", addresses(got.Kept), want)
	}
	for _, k := range got.Kept {
		if !k.Data || k.KeptBecause != "kept, holds data" {
			t.Errorf("%s: data %v, because %q", k.Address, k.Data, k.KeptBecause)
		}
	}
	if n := findUndeclared(t, got.Delete, "instance/p/bare").Note; !strings.Contains(n, "root disk goes with it") || !strings.Contains(n, "no volume is attached") {
		t.Errorf("a container with no volume: %q", n)
	}
	if n := findUndeclared(t, got.Delete, "instance/p/app").Note; !strings.Contains(n, "data") || strings.Contains(n, "no volume is attached") {
		t.Errorf("a container with a volume: %q", n)
	}

	// --delete-data: the data goes too, the volume after the instance that uses it.
	got, err = PlanRemoval(f, stackOf("blog"), true)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"instance/p/app", "instance/p/bare", "instance/p/vm", "storage-volume/p/default/data"}; !reflect.DeepEqual(addresses(got.Delete), want) {
		t.Errorf("with data, to delete: %v, want %v", addresses(got.Delete), want)
	}
	if len(got.Kept) != 0 {
		t.Errorf("with data, kept: %v", addresses(got.Kept))
	}
}

// A network, a profile, an ACL or a project that something staying still uses stays as well, and says what uses it. "Staying" is anything that is not
// in the list to delete: an object kept for its data, one that is still declared, and one that is not this stack's.
func TestWhatIsStillUsedBySomethingThatStaysIsKept(t *testing.T) {
	f := newRemoveFake()
	vm := container("p", "vm", stamps("blog", "instance/p/vm"), nil)
	vm.Type = "virtual-machine"
	f.shared.instances = []api.Instance{vm, container("p", "web", stamps("blog", "instance/p/web"), nil)}
	f.shared.profiles = []api.Profile{
		{Name: "base", Project: "p", ProfilePut: api.ProfilePut{Config: stamps("blog", "profile/p/base")}, UsedBy: []string{"/1.0/instances/web?project=p", "/1.0/instances/byhand?project=p"}},
		{Name: "webonly", Project: "p", ProfilePut: api.ProfilePut{Config: stamps("blog", "profile/p/webonly")}, UsedBy: []string{"/1.0/instances/web?project=p"}},
	}
	f.shared.networks = []api.Network{
		{Name: "blog0", Managed: true, NetworkPut: api.NetworkPut{Config: stamps("blog", "network/blog0")}, UsedBy: []string{"/1.0/instances/vm?project=p", "/1.0/instances/web?project=p"}},
		{Name: "web0", Managed: true, NetworkPut: api.NetworkPut{Config: stamps("blog", "network/web0")}, UsedBy: []string{"/1.0/instances/web?project=p"}},
	}
	f.shared.acls = []api.NetworkACL{
		{NetworkACLPost: api.NetworkACLPost{Name: "blog-acl"}, NetworkACLPut: api.NetworkACLPut{Config: stamps("blog", "network-acl/blog-acl")}, UsedBy: []string{"/1.0/networks/blog0"}},
		{NetworkACLPost: api.NetworkACLPost{Name: "web-acl"}, NetworkACLPut: api.NetworkACLPut{Config: stamps("blog", "network-acl/web-acl")}, UsedBy: []string{"/1.0/networks/web0"}},
	}
	f.shared.projects = []api.Project{
		{Name: "p", ProjectPut: api.ProjectPut{Config: stamps("blog", "project/p")}, UsedBy: []string{"/1.0/instances/vm?project=p", "/1.0/instances/web?project=p", "/1.0/profiles/default?project=p"}},
	}
	got, err := PlanRemoval(f, stackOf("blog"), false)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"instance/p/web", "profile/p/webonly", "network/web0", "network-acl/web-acl"}; !reflect.DeepEqual(addresses(got.Delete), want) {
		t.Errorf("to delete:\n  %v\nwant\n  %v", addresses(got.Delete), want)
	}
	for address, uses := range map[string]string{
		"profile/p/base":       "still used by instance/p/byhand",
		"network/blog0":        "still used by instance/p/vm",
		"network-acl/blog-acl": "still used by network/blog0",
		"project/p":            "still holds instance/p/vm",
	} {
		if k := findUndeclared(t, got.Kept, address); k.KeptBecause != uses || k.Data {
			t.Errorf("%s: kept because %q (data %v), want %q", address, k.KeptBecause, k.Data, uses)
		}
	}
}

// The order is the one the server accepts: instances, profiles, volumes (only with the data), images, networks, ACLs, and last a project that is
// then empty. A project's cached images are not anyone's data and go with it.
func TestTheOrderOfDeletionAndAnEmptyProject(t *testing.T) {
	f := newRemoveFake()
	f.shared.instances = []api.Instance{container("p", "web", stamps("blog", "instance/p/web"), nil)}
	f.shared.profiles = []api.Profile{{Name: "base", Project: "p", ProfilePut: api.ProfilePut{Config: stamps("blog", "profile/p/base")}, UsedBy: []string{"/1.0/instances/web?project=p"}}}
	f.shared.volumes["default"] = []api.StorageVolume{{Name: "data", Project: "p", Type: "custom", StorageVolumePut: api.StorageVolumePut{Config: stamps("blog", "storage-volume/p/default/data")}}}
	f.shared.images = []api.Image{
		{Fingerprint: "aaa", Project: "p", Aliases: []api.ImageAlias{{Name: "os"}}, ImagePut: api.ImagePut{Properties: stamps("blog", "image/p/os")}},
		{Fingerprint: "ccc", Project: "p", Cached: true},
	}
	f.shared.networks = []api.Network{{Name: "blog0", Managed: true, NetworkPut: api.NetworkPut{Config: stamps("blog", "network/blog0")}, UsedBy: []string{"/1.0/instances/web?project=p", "/1.0/profiles/base?project=p"}}}
	f.shared.acls = []api.NetworkACL{{NetworkACLPost: api.NetworkACLPost{Name: "blog-acl"}, NetworkACLPut: api.NetworkACLPut{Config: stamps("blog", "network-acl/blog-acl")}, UsedBy: []string{"/1.0/networks/blog0"}}}
	f.shared.projects = []api.Project{{Name: "p", ProjectPut: api.ProjectPut{Config: stamps("blog", "project/p")}, UsedBy: []string{
		"/1.0/instances/web?project=p", "/1.0/profiles/default?project=p", "/1.0/profiles/base?project=p", "/1.0/images/aaa?project=p", "/1.0/images/ccc?project=p",
		"/1.0/storage-pools/default/volumes/custom/data?project=p",
	}}}

	// Without the data the volume stays, and so does the project that holds it.
	got, err := PlanRemoval(f, stackOf("blog"), false)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"instance/p/web", "profile/p/base", "image/p/os", "network/blog0", "network-acl/blog-acl"}; !reflect.DeepEqual(addresses(got.Delete), want) {
		t.Errorf("to delete:\n  %v\nwant\n  %v", addresses(got.Delete), want)
	}
	if k := findUndeclared(t, got.Kept, "project/p"); k.KeptBecause != "still holds storage-volume/p/default/data" {
		t.Errorf("the project: %q", k.KeptBecause)
	}

	// With it, everything goes, the project last, after its cached image.
	got, err = PlanRemoval(f, stackOf("blog"), true)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Remove(context.Background(), f, got.Delete, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"stop instance/p/web", "delete instance/p/web", "delete profile/p/base", "delete storage-volume/p/default/data", "delete image/p/aaa",
		"delete network/blog0", "delete network-acl/blog-acl", "delete image/p/ccc", "delete project/p",
	}
	if !reflect.DeepEqual(f.shared.calls, want) {
		t.Errorf("calls:\n  %v\nwant\n  %v", f.shared.calls, want)
	}
	if len(res.Deleted) != 7 || len(res.Left) != 0 {
		t.Errorf("deleted %v, left %v", addresses(res.Deleted), addresses(res.Left))
	}
}

// A stack file that holds only the stack's name declares nothing, so everything the stack owned is no longer declared: this is how a whole stack is
// removed. A set of files with no kind: stack has no name, owns nothing, and lists nothing.
func TestAStackOfOnlyItsNameListsEverythingItOwnedAndAStackWithNoNameListsNothing(t *testing.T) {
	f := newRemoveFake()
	f.shared.instances = []api.Instance{container("p", "web", stamps("blog", "instance/p/web"), nil), container("p", "db", stamps("blog", "instance/p/db"), nil)}
	got, err := PlanRemoval(f, stackOf("blog"), false)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"instance/p/db", "instance/p/web"}; !reflect.DeepEqual(addresses(got.Delete), want) {
		t.Errorf("to delete: %v, want %v", addresses(got.Delete), want)
	}
	got, err = PlanRemoval(newRemoveFake(), []Resource{{Kind: KindInstance, Name: "x"}}, true)
	if err != nil || !got.Empty() {
		t.Errorf("no stack name: %+v, %v", got, err)
	}
	if calls := f.shared.calls; len(calls) != 0 {
		t.Errorf("planning made calls that change the server: %v", calls)
	}
}

// A deletion that fails stops the pass there: what went is reported, what is left is reported, and nothing after the failure is tried, so the next
// apply (which lists again from the server) finishes it.
func TestAFailedDeletionStopsAndSaysWhatWentAndWhatIsLeft(t *testing.T) {
	f := newRemoveFake()
	f.shared.instances = []api.Instance{container("p", "web", stamps("blog", "instance/p/web"), nil)}
	f.shared.networks = []api.Network{
		{Name: "a0", Managed: true, NetworkPut: api.NetworkPut{Config: stamps("blog", "network/a0")}},
		{Name: "b0", Managed: true, NetworkPut: api.NetworkPut{Config: stamps("blog", "network/b0")}},
	}
	got, err := PlanRemoval(f, stackOf("blog"), false)
	if err != nil {
		t.Fatal(err)
	}
	f.shared.failOn = "delete network/a0"
	var lines []string
	res, err := Remove(context.Background(), f, got.Delete, func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) })
	if err == nil || !strings.Contains(err.Error(), "network/a0") || !strings.Contains(err.Error(), "the server said no") {
		t.Fatalf("err = %v", err)
	}
	if want := []string{"instance/p/web"}; !reflect.DeepEqual(addresses(res.Deleted), want) {
		t.Errorf("deleted %v, want %v", addresses(res.Deleted), want)
	}
	if want := []string{"network/a0", "network/b0"}; !reflect.DeepEqual(addresses(res.Left), want) {
		t.Errorf("left %v, want %v", addresses(res.Left), want)
	}
	if strings.Contains(strings.Join(f.shared.calls, " "), "network/b0") {
		t.Errorf("went on after the failure: %v", f.shared.calls)
	}
	if len(lines) != 1 || lines[0] != "instance/p/web: deleted" {
		t.Errorf("progress lines: %q", lines)
	}
}

// An interrupted pass stops before the next object.
func TestAnInterruptedRemovalDeletesNothingMore(t *testing.T) {
	f := newRemoveFake()
	f.shared.instances = []api.Instance{container("p", "web", stamps("blog", "instance/p/web"), nil)}
	got, _ := PlanRemoval(f, stackOf("blog"), false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := Remove(ctx, f, got.Delete, nil)
	if err == nil || len(res.Deleted) != 0 || len(f.shared.calls) != 0 {
		t.Errorf("err %v, deleted %v, calls %v", err, addresses(res.Deleted), f.shared.calls)
	}
}

// Incus never deletes a project's default profile, nor the project "default": asked to, it refuses, and a removal that tried would fail at that object
// on every apply. A stack can own either (claimed with --adopt) and stop declaring it. It is then listed as kept, with that reason, and is never in the
// list to delete, with or without --delete-data.
func TestWhatIncusNeverDeletesIsKeptAndSaysSo(t *testing.T) {
	f := newRemoveFake()
	f.shared.profiles = []api.Profile{
		{Name: "default", Project: "default", ProfilePut: api.ProfilePut{Config: stamps("blog", "profile/default/default")}},
		{Name: "default", Project: "p", ProfilePut: api.ProfilePut{Config: stamps("blog", "profile/p/default")}},
		{Name: "extra", Project: "p", ProfilePut: api.ProfilePut{Config: stamps("blog", "profile/p/extra")}},
	}
	f.shared.projects = []api.Project{
		{Name: "default", ProjectPut: api.ProjectPut{Config: stamps("blog", "project/default")}, UsedBy: []string{"/1.0/profiles/default"}},
		{Name: "p", ProjectPut: api.ProjectPut{Config: map[string]string{}}, UsedBy: []string{"/1.0/profiles/default?project=p", "/1.0/profiles/extra?project=p"}},
	}
	for _, deleteData := range []bool{false, true} {
		got, err := PlanRemoval(f, stackOf("blog"), deleteData)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"profile/p/extra"}; !reflect.DeepEqual(addresses(got.Delete), want) {
			t.Errorf("delete-data %v, to delete: %v, want %v", deleteData, addresses(got.Delete), want)
		}
		if want := []string{"profile/default/default", "profile/p/default", "project/default"}; !reflect.DeepEqual(addresses(got.Kept), want) {
			t.Fatalf("delete-data %v, kept: %v, want %v", deleteData, addresses(got.Kept), want)
		}
		for _, address := range []string{"profile/default/default", "profile/p/default"} {
			if b := findUndeclared(t, got.Kept, address).KeptBecause; b != "Incus never deletes a project's default profile" {
				t.Errorf("%s: because %q", address, b)
			}
		}
		if b := findUndeclared(t, got.Kept, "project/default").KeptBecause; b != "Incus never deletes the project default" {
			t.Errorf("project/default: because %q", b)
		}
		res, err := Remove(context.Background(), f, got.Delete, nil)
		if err != nil || len(res.Left) != 0 {
			t.Fatalf("removing: %v, left %v", err, addresses(res.Left))
		}
	}
	for _, c := range f.shared.calls {
		if c == "delete profile/default/default" || c == "delete profile/p/default" || c == "delete project/default" {
			t.Errorf("the server was asked to %s", c)
		}
	}
}

// A project's default profile goes with its project. When the stack owns both and declares neither, the project is deleted and the profile is not
// listed as kept: it does not stay.
func TestADefaultProfileGoesWithItsProject(t *testing.T) {
	f := newRemoveFake()
	f.shared.profiles = []api.Profile{{Name: "default", Project: "p", ProfilePut: api.ProfilePut{Config: stamps("blog", "profile/p/default")}}}
	f.shared.projects = []api.Project{{Name: "p", ProjectPut: api.ProjectPut{Config: stamps("blog", "project/p")}, UsedBy: []string{"/1.0/profiles/default?project=p"}}}
	got, err := PlanRemoval(f, stackOf("blog"), false)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"project/p"}; !reflect.DeepEqual(addresses(got.Delete), want) {
		t.Errorf("to delete: %v, want %v", addresses(got.Delete), want)
	}
	if len(got.Kept) != 0 {
		t.Errorf("kept: %v, want nothing", addresses(got.Kept))
	}
}

// A container's snapshots go with it. The note on a container that would be deleted says how many it has, with and without a volume attached, and
// says nothing about snapshots when it has none.
func TestTheNoteOnAContainerCountsItsSnapshots(t *testing.T) {
	f := newRemoveFake()
	f.shared.instances = []api.Instance{
		container("p", "bare", stamps("blog", "instance/p/bare"), nil),
		container("p", "one", stamps("blog", "instance/p/one"), nil),
		container("p", "app", stamps("blog", "instance/p/app"), map[string]map[string]string{
			"data": {"type": "disk", "path": "/data", "pool": "default", "source": "data"},
		}),
		container("p", "kept", stamps("other", "instance/p/kept"), nil),
	}
	f.shared.snapshots = map[string][]string{"p/one": {"snap0"}, "p/app": {"a", "b", "c"}, "p/kept": {"x"}}
	got, err := PlanRemoval(f, stackOf("blog"), false)
	if err != nil {
		t.Fatal(err)
	}
	for address, want := range map[string]string{
		"instance/p/one":  "a container: its root disk and its 1 snapshot go with it, and no volume is attached, so everything it wrote is deleted",
		"instance/p/app":  "a container: its root disk and its 3 snapshots go with it; its volumes (data) are objects of their own",
		"instance/p/bare": "a container: its root disk goes with it, and no volume is attached, so everything it wrote is deleted",
	} {
		if n := findUndeclared(t, got.Delete, address).Note; n != want {
			t.Errorf("%s:\n got %q\nwant %q", address, n, want)
		}
	}
}
