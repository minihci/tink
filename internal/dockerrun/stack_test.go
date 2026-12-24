package dockerrun

import (
	"reflect"
	"strings"
	"testing"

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
// examples do exactly that (-v uptime-kuma:/app/data --name uptime-kuma), so it is refused before anything is made, with what to write instead.
func TestAVolumeNamedLikeTheInstanceIsRefusedWhenTheRunMakesAStack(t *testing.T) {
	opts := DefaultOptions()
	opts.Name, opts.Image, opts.Volume, opts.DryRun = "kuma", "louislam/uptime-kuma:2", []string{"kuma:/app/data"}, true
	opts.Stack = "kuma"
	_, err := Run(opts)
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"kuma-data:/app/data", "--no-file", "unique"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q: %v", want, err)
		}
	}

	// with no stack there is no file, and no rule to break
	opts.Stack = ""
	if _, err := Run(opts); err != nil {
		t.Errorf("without a stack the same line is fine: %v", err)
	}
	// a bind mount is not a volume of the stack
	opts.Stack, opts.Volume = "kuma", []string{"/srv/kuma:/app/data"}
	if _, err := Run(opts); err != nil {
		t.Errorf("a host path cannot clash: %v", err)
	}
}
