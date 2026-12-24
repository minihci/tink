package dockerrun

import (
	"reflect"
	"strings"
	"testing"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"github.com/minihci/tink/internal/instance"
	"github.com/minihci/tink/internal/ownership"
)

// A run that writes a file makes a stack of its own: the instance and each volume it has to create carry the stack's two stamps from their creation
// request on, with the address the file's documents will have, so `tink plan NAME.yaml` finds them its own.
func TestAStackOfItsOwnStampsTheInstanceAndTheVolumesItMakes(t *testing.T) {
	spec := &instance.Spec{Name: "web"}
	ownedBy(spec, "web", "apps")

	wantInst := map[string]string{ownership.Key: "web", ownership.ResourceKey: "instance/apps/web"}
	if !reflect.DeepEqual(spec.CreateConfig, wantInst) {
		t.Errorf("the creation request carries %v, want %v", spec.CreateConfig, wantInst)
	}
	if state, _ := ownership.Classify(spec.CreateConfig, "web", ownership.Address(ownership.KindInstance, "apps", "", "web")); state != ownership.Here {
		t.Errorf("the instance classifies as %v for its own stack, want here", state)
	}
	wantVol := map[string]string{ownership.Key: "web", ownership.ResourceKey: "storage-volume/apps/fast/data"}
	if got := spec.VolumeStamps("fast", "data"); !reflect.DeepEqual(got, wantVol) {
		t.Errorf("a volume it makes carries %v, want %v", got, wantVol)
	}
}

// With no project the address says "default", as a stack document that names no project does.
func TestAStackOfItsOwnInTheDefaultProject(t *testing.T) {
	spec := &instance.Spec{Name: "web"}
	ownedBy(spec, "web", "")
	if got := spec.CreateConfig[ownership.ResourceKey]; got != "instance/default/web" {
		t.Errorf("address = %q", got)
	}
}

// No stack, no stamps: --no-file and --rm make an instance that belongs to no stack, as tink run always did.
func TestNoStackNoStamps(t *testing.T) {
	spec := &instance.Spec{Name: "web"}
	ownedBy(spec, "", "")
	if spec.CreateConfig != nil || spec.VolumeStamps != nil {
		t.Errorf("stamps without a stack: %v", spec.CreateConfig)
	}
}

// A stack's names are unique across kinds (resolve.Levels), so the file of a run whose volume has the instance's name would not load. Docker's own
// examples do exactly that (-v uptime-kuma:/app/data --name uptime-kuma). The run names the volume NAME-data, says so, and goes on.
func TestAVolumeNamedLikeTheInstanceIsNamedNameDataWhenTheRunMakesAStack(t *testing.T) {
	opts := DefaultOptions()
	opts.Name, opts.Image, opts.Volume, opts.DryRun = "kuma", "louislam/uptime-kuma:2", []string{"kuma:/app/data"}, true
	opts.Stack = "kuma"
	res, err := Run(opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := volumeSources(res.Spec); !reflect.DeepEqual(got, []string{"kuma-data"}) {
		t.Errorf("the volumes of the run: %v, want kuma-data", got)
	}
	said := strings.Join(res.Actions, "\n")
	for _, want := range []string{"the volume is named kuma-data, not kuma", "unique", "--no-file", "would ensure managed volume default/kuma-data"} {
		if !strings.Contains(said, want) {
			t.Errorf("the output lacks %q:\n%s", want, said)
		}
	}
	if strings.Contains(said, "managed volume default/kuma ") {
		t.Errorf("the output still names the volume kuma:\n%s", said)
	}

	// with no stack there is no file, and no rule to break: the name stays as given
	opts.Stack = ""
	res, err = Run(opts)
	if err != nil {
		t.Fatalf("without a stack the same line is fine: %v", err)
	}
	if got := volumeSources(res.Spec); !reflect.DeepEqual(got, []string{"kuma"}) {
		t.Errorf("without a stack the volumes are %v, want kuma", got)
	}
	if said := strings.Join(res.Actions, "\n"); strings.Contains(said, "kuma-data") {
		t.Errorf("without a stack the output speaks of kuma-data:\n%s", said)
	}
	// a bind mount is not a volume of the stack
	opts.Stack, opts.Volume = "kuma", []string{"/srv/kuma:/app/data"}
	if res, err := Run(opts); err != nil || strings.Contains(strings.Join(res.Actions, "\n"), "kuma-data") {
		t.Errorf("a host path cannot clash: %v", err)
	}
	// the same volume at two paths is still one volume
	opts.Volume = []string{"kuma:/app/data", "kuma:/app/more"}
	res, err = Run(opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := volumeSources(res.Spec); !reflect.DeepEqual(got, []string{"kuma-data", "kuma-data"}) {
		t.Errorf("one volume at two paths: %v", got)
	}
}

func volumeSources(spec *instance.Spec) []string {
	var out []string
	for _, name := range sortedDeviceNames(spec.Devices) {
		if d := spec.Devices[name]; d["type"] == "disk" && d["pool"] != "" {
			out = append(out, d["source"])
		}
	}
	return out
}

// The new name is refused when it cannot be used safely, before anything is made. Another mount of the same run already uses NAME-data: the two
// would become one volume.
func TestTheNewVolumeNameIsRefusedWhenAnotherMountOfTheRunUsesIt(t *testing.T) {
	opts := DefaultOptions()
	opts.Name, opts.Image, opts.DryRun, opts.Stack = "kuma", "louislam/uptime-kuma:2", true, "kuma"
	opts.Volume = []string{"kuma:/app/data", "kuma-data:/app/other"}
	_, err := Run(opts)
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"kuma-data", "another mount of this run", "Nothing was made", "--no-file"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q: %v", want, err)
		}
	}
}

// volumeFake answers volume reads: the names in it exist ("POOL/NAME"), anything else does not. Any other call panics.
type volumeFake struct {
	incus.InstanceServer
	volumes map[string]bool
	asked   []string
}

func (f *volumeFake) GetStoragePoolVolume(pool, volType, name string) (*api.StorageVolume, string, error) {
	f.asked = append(f.asked, pool+"/"+name)
	if volType != "custom" || !f.volumes[pool+"/"+name] {
		return nil, "", errNotFound
	}
	return &api.StorageVolume{Name: name, Type: "custom"}, "", nil
}

// A volume of either name that exists already: with the old name the person may mean it, and its data would be left behind; with the new name the
// run would mount whatever it holds. Either is refused, and the error says which volume and what to write.
func TestTheNewVolumeNameIsRefusedWhenAVolumeOfEitherNameExists(t *testing.T) {
	renamed := []renamedVolume{{Pool: "default", From: "kuma", To: "kuma-data", Path: "/app/data"}}
	if err := checkRenamedVolumes(&volumeFake{}, renamed); err != nil {
		t.Errorf("neither exists: %v", err)
	}
	for exists, wants := range map[string][]string{
		"default/kuma":      {"default/kuma exists already", "Nothing was made", "--no-file"},
		"default/kuma-data": {"default/kuma-data exists already", "Nothing was made", "-v kuma-data:/app/data"},
	} {
		f := &volumeFake{volumes: map[string]bool{exists: true}}
		err := checkRenamedVolumes(f, renamed)
		if err == nil {
			t.Errorf("%s exists: no error", exists)
			continue
		}
		for _, want := range wants {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s exists: the error lacks %q: %v", exists, want, err)
			}
		}
	}
	// a volume of that name in another pool is another volume
	f := &volumeFake{volumes: map[string]bool{"fast/kuma": true}}
	if err := checkRenamedVolumes(f, renamed); err != nil {
		t.Errorf("another pool: %v", err)
	}
}
