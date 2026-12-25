package resolve

import (
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	yaml "go.yaml.in/yaml/v4"
)

// formatKeys is the stack file's format: every key a document may have at its top level. It is written out here, and not only read from the struct,
// so that a key cannot be renamed by changing a struct tag: this list has to change too, and with it testdata/format/every-field.yaml, the retired
// table (retired.go) and a fix-up page under docs/removals/. depends_on is the one key with an underscore, because Compose spells it that way.
var formatKeys = []string{
	"address", "alias", "architecture", "authz", "backup", "check", "command", "config", "content", "defaults", "depends_on", "description",
	"devices", "disruptive", "egress", "engine", "ephemeral", "expect", "fingerprint", "from", "heal", "image", "ingress", "instance", "kind", "location",
	"name", "network", "ownership", "path", "pool", "profiles", "project", "properties", "remote", "remotes", "restart", "seed", "snapshot",
	"source", "state", "timeout", "timezone", "triggers", "update", "vm", "wait",
}

// nestedKeys are the keys of the blocks under a top-level key, by the path that leads to them.
var nestedKeys = map[string][]string{
	"backup":                         {"copies", "none", "snapshots", "verify"},
	"backup.snapshots":               {"retain", "schedule"},
	"backup.copies":                  {"retain", "schedule", "target"},
	"backup.verify":                  {"check", "every"},
	"backup.verify.check":            {"command", "image", "mount"},
	"expect":                         {"command", "equals"},
	"heal":                           {"none"},
	"defaults":                       {"instance", "storage-volume"},
	"defaults.instance":              {"config", "devices"},
	"defaults.storage-volume":        {"backup"},
	"defaults.storage-volume.backup": {"none"}, // the same block as a volume's backup; one key is enough to show it is read
}

func tagsOf(t reflect.Type) []string {
	var out []string
	for i := 0; i < t.NumField(); i++ {
		if tag := strings.Split(t.Field(i).Tag.Get("yaml"), ",")[0]; tag != "" {
			out = append(out, tag)
		}
	}
	sort.Strings(out)
	return out
}

// The keys the loader reads are exactly the written list: a struct tag that is added, renamed or removed fails here until the list says so.
func TestTheFormatIsTheWrittenListOfKeys(t *testing.T) {
	want := append([]string(nil), formatKeys...)
	sort.Strings(want)
	if got := tagsOf(reflect.TypeOf(yamlResource{})); !reflect.DeepEqual(got, want) {
		t.Errorf("the keys the loader reads:\n  %v\nthe format (formatKeys):\n  %v", got, want)
	}
	for _, key := range want {
		if strings.Contains(key, "_") && key != "depends_on" {
			t.Errorf("%s: a key of the format is one word (depends_on is the exception, because Compose spells it so)", key)
		}
	}
}

// collect records every mapping key of a document under the path that leads to it ("" for the top level).
func collect(n *yaml.Node, path string, into map[string]map[string]bool) {
	switch n.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, c := range n.Content {
			collect(c, path, into)
		}
	case yaml.MappingNode:
		if into[path] == nil {
			into[path] = map[string]bool{}
		}
		for i := 0; i+1 < len(n.Content); i += 2 {
			key := n.Content[i].Value
			into[path][key] = true
			child := key
			if path != "" {
				child = path + "." + key
			}
			collect(n.Content[i+1], child, into)
		}
	}
}

// One file holds an example of every kind and every field. It loads, its levels build, and nothing of the format is missing from it: a later
// rename cannot happen by accident, because this file would stop loading or stop being complete.
func TestOneExampleOfEveryKindAndFieldLoads(t *testing.T) {
	const file = "testdata/format/every-field.yaml"
	resources, err := LoadFiles([]string{file})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Levels(resources); err != nil {
		t.Fatalf("the levels of the example: %v", err)
	}

	kinds := map[Kind]bool{}
	for _, r := range resources {
		kinds[r.Kind] = true
	}
	for kind := range kindPriority {
		if !kinds[kind] {
			t.Errorf("kind: %s has no example in %s", kind, file)
		}
	}

	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	seen := map[string]map[string]bool{}
	dec := yaml.NewDecoder(f)
	for {
		var doc yaml.Node
		if err := dec.Decode(&doc); err != nil {
			break
		}
		collect(&doc, "", seen)
	}
	for _, key := range formatKeys {
		if !seen[""][key] {
			t.Errorf("%s: has no example in %s", key, file)
		}
	}
	for path, keys := range nestedKeys {
		for _, key := range keys {
			if !seen[path][key] {
				t.Errorf("%s.%s: has no example in %s", path, key, file)
			}
		}
	}

	// What was loaded is what was written, for the fields whose names changed in 0.3 (docs/removals/file-format.md).
	by := map[string]Resource{}
	for _, r := range resources {
		by[string(r.Kind)+"/"+r.Name] = r
	}
	if r := by["instance/app"]; r.Update != UpdateRebuild || !r.Snapshot {
		t.Errorf("instance/app: update %q, snapshot %v", r.Update, r.Snapshot)
	}
	if r := by["network/every0"]; !r.Disruptive {
		t.Error("network/every0: disruptive was not read")
	}
	if r := by["file/app-conf"]; r.Content != "listen 8080\n" {
		t.Errorf("file/app-conf: from was not read: %q", r.Content)
	}
	if r := by["exec/reload"]; r.Expect == nil || r.Expect.Equals != "app-conf" || r.Wait.Seconds() != 45 {
		t.Errorf("exec/reload: expect %+v, wait %v", r.Expect, r.Wait)
	}
}

// The six keys that were renamed in 0.3 are not accepted under their old names: the document does not load, and the error names the new key and the
// page that says how to change a stack.
func TestARenamedKeyIsALoadErrorThatNamesTheNewKey(t *testing.T) {
	const page = "docs/removals/file-format.md"
	for old, c := range map[string]struct{ yaml, want string }{
		"source_path":      {"kind: file\nname: f\ninstance: i\npath: /p\nsource_path: files/f\n", "from:"},
		"on_image_change":  {"kind: instance\nname: a\nimage: x\non_image_change: ignore\n", "update:"},
		"snapshot_volumes": {"kind: instance\nname: a\nimage: x\nsnapshot_volumes: true\n", "snapshot:"},
		"allow_disruption": {"kind: network\nname: n\nallow_disruption: true\n", "disruptive:"},
		"check_output":     {"kind: exec\nname: e\ninstance: i\ncommand: [a]\ncheck_output: {command: [b], equals: f}\n", "expect:"},
		"agent_timeout":    {"kind: exec\nname: e\ninstance: i\ncommand: [a]\ncheck: [b]\nagent_timeout: 45s\n", "wait:"},
	} {
		_, err := LoadFile(writeTemp(t, c.yaml))
		if err == nil {
			t.Errorf("%s: loaded, want a load error", old)
			continue
		}
		for _, want := range []string{old + ":", "write " + c.want, page, "line "} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: err = %v, want it to hold %q", old, err, want)
			}
		}
	}
}
