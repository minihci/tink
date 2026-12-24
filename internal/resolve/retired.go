package resolve

import (
	"fmt"

	yaml "go.yaml.in/yaml/v4"
)

// A retired key is one a stack file used to have and tink no longer reads. It is never accepted: the document does not load, and the error says what
// took its place and which page says how to change a stack that has it (docs/removals/). Without this a removed field would be reported as a field
// tink "does not know", which sends a person to check their spelling.
type retiredKey struct {
	// key is the top-level key of the document; kind, when set, limits it to documents of that kind (the same word may still be read on another).
	key  string
	kind Kind
	// advice finishes the sentence "KEY: is no longer read: ...".
	advice string
	page   string
}

const (
	publishingPage = "docs/removals/publishing.md"
	formatPage     = "docs/removals/file-format.md"
)

// retiredKeys is the whole list. App publishing was removed in 0.3, and six keys were renamed in it.
var retiredKeys = []retiredKey{
	{key: "site", advice: "sites went with app publishing, and a stack belongs to no site: remove the line", page: publishingPage},
	{key: "network", kind: KindStack, advice: "`network: own` went with app publishing: declare the bridge as a kind: network, its rules as a kind: network-acl, and give each instance a NIC on it", page: publishingPage},
	{key: "network_pool", advice: "it was a setting of `network: own`, which went with app publishing: declare the bridge as a kind: network with the subnet you want", page: publishingPage},
	{key: "network_prefix", advice: "it was a setting of `network: own`, which went with app publishing: declare the bridge as a kind: network with the subnet you want", page: publishingPage},
	{key: "egress", kind: KindStack, advice: "it was a setting of `network: own`, which went with app publishing: write the egress rules on a kind: network-acl, or set security.acls.default.egress.action on the kind: network", page: publishingPage},
	{key: "derive", advice: "tink no longer writes a region of a file from the publishes: the file is a plain kind: file, and what it holds is what you write", page: publishingPage},
	{key: "adopt_existing", advice: "it was a guard of `derive:`, which went with app publishing: remove the line", page: publishingPage},
	{key: "allow_empty", advice: "it was a guard of `derive:`, which went with app publishing: remove the line", page: publishingPage},
	{key: "derive_ingress", advice: "tink no longer works an ACL's rules out from the publishes: write them under ingress:", page: publishingPage},
	{key: "offer", advice: "it was a field of kind: publish, which was removed", page: publishingPage},
	{key: "allow", advice: "it was a field of kind: publish, which was removed", page: publishingPage},

	// The six keys renamed in 0.3. Each has the same value under its new name.
	{key: "source_path", advice: "write from: instead, with the same value", page: formatPage},
	{key: "on_image_change", advice: "write update: instead, with the same value (report, ignore or rebuild)", page: formatPage},
	{key: "snapshot_volumes", advice: "write snapshot: instead, with the same value", page: formatPage},
	{key: "allow_disruption", advice: "write disruptive: instead, with the same value", page: formatPage},
	{key: "check_output", advice: "write expect: instead, with the same block (command and equals)", page: formatPage},
	{key: "agent_timeout", advice: "write wait: instead, with the same value", page: formatPage},
}

// retiredKinds are the kinds that were removed, with what to do about a document of one.
var retiredKinds = map[string]retiredKey{
	"publish": {advice: "tink no longer publishes apps (names, proxy routes, sign-on rules): remove the document, and write the proxy's route by hand in the file that holds it", page: publishingPage},
}

// checkRetired reports the first retired kind or key of one document, which is a YAML mapping node; any other node is left for the decoder to judge.
func checkRetired(doc *yaml.Node) error {
	if doc.Kind == yaml.DocumentNode && len(doc.Content) == 1 {
		doc = doc.Content[0]
	}
	if doc.Kind != yaml.MappingNode {
		return nil
	}
	kind, name := "", ""
	for i := 0; i+1 < len(doc.Content); i += 2 {
		switch doc.Content[i].Value {
		case "kind":
			kind = doc.Content[i+1].Value
		case "name":
			name = doc.Content[i+1].Value
		}
	}
	if r, ok := retiredKinds[kind]; ok {
		return fmt.Errorf("resource %q: kind: %s is no longer read: %s (see %s)", name, kind, r.advice, r.page)
	}
	for i := 0; i+1 < len(doc.Content); i += 2 {
		key := doc.Content[i]
		for _, r := range retiredKeys {
			if r.key != key.Value || (r.kind != "" && string(r.kind) != kind) {
				continue
			}
			shown := r.key + ":"
			if v := doc.Content[i+1]; r.key == "network" && v.Kind == yaml.ScalarNode {
				shown = r.key + ": " + v.Value
			}
			return fmt.Errorf("resource %q (line %d): %s is no longer read: %s (see %s)", name, key.Line, shown, r.advice, r.page)
		}
	}
	return nil
}
