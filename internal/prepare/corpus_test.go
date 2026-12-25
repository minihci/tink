package prepare

import (
	"errors"
	"path/filepath"
	"testing"

	incus "github.com/lxc/incus/v7/client"

	"github.com/minihci/tink/internal/resolve"
)

// The stacks under corpus/stacks are the fixtures the live checks apply, and nothing else reads them: without this a change to the file
// format leaves them behind, and the first to notice is whoever applies one. Each is taken through the real passes with no server (so no
// registry either) and must come out as levels in which its bridge follows its ACL and every instance follows the bridge it is on.
func TestEveryCorpusStackLoadsAndBuildsItsLevels(t *testing.T) {
	files, err := filepath.Glob("../../corpus/stacks/*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 10 {
		t.Fatalf("found %d stacks under corpus/stacks, want the ten of the corpus: %v", len(files), files)
	}
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			s := defaultSteps()
			s.connect = func(string) (incus.InstanceServer, error) { return nil, errors.New("no server in a test") }
			got, err := prepare(Request{Files: []string{file}, NoServerOK: true}, s)
			if err != nil {
				t.Fatal(err)
			}
			level := map[string]int{}
			var instances []resolve.Resource
			for i, l := range got.Levels {
				for _, r := range l {
					level[string(r.Kind)+"/"+r.Name] = i
					if r.Kind == resolve.KindInstance {
						instances = append(instances, r)
					}
				}
			}
			if len(instances) == 0 {
				t.Fatal("a corpus stack has at least one instance")
			}
			for _, inst := range instances {
				nic, ok := inst.Devices["eth0"]
				if !ok || nic["network"] == "" {
					t.Errorf("%s: no NIC on a named network: the stack's bridge is written in the stack, not taken from a profile", inst.Name)
					continue
				}
				bridge, declared := level["network/"+nic["network"]]
				if !declared {
					t.Errorf("%s: its network %q is not declared in the stack", inst.Name, nic["network"])
					continue
				}
				if level["instance/"+inst.Name] <= bridge {
					t.Errorf("%s is at level %d and its bridge at %d: the instance must come after the bridge", inst.Name, level["instance/"+inst.Name], bridge)
				}
			}
			for key, at := range level {
				if len(key) > 8 && key[:8] == "network/" {
					acl := "network-acl/" + key[8:len(key)-1] + "-acl" // blog0 -> blog-acl, the naming the corpus uses
					above, ok := level[acl]
					if !ok || above >= at {
						t.Errorf("%s at level %d, %s at %d (declared: %v): the bridge must come after its ACL", key, at, acl, above, ok)
					}
				}
			}
		})
	}
}
