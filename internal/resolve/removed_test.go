package resolve

import (
	"strings"
	"testing"
)

// The kinds and fields that app publishing was made of are gone (docs/removals/publishing.md). A stack that still has one does not load, and the error
// names what was removed and the page that says what to write instead, so that nobody has to work out why a field tink used to read is now "unknown".
func TestARemovedKindOrFieldIsALoadErrorThatNamesThePage(t *testing.T) {
	const page = "docs/removals/publishing.md"
	for name, c := range map[string]struct{ yaml, want string }{
		"kind: publish":         {"kind: publish\nname: blog\ninstance: wordpress\noffer: web\nallow: [family]\n", "kind: publish"},
		"site on a stack":       {"kind: stack\nname: a\nsite: herd\n", "site:"},
		"network: own":          {"kind: stack\nname: a\nnetwork: own\n", "network: own"},
		"network_pool":          {"kind: stack\nname: a\nnetwork_pool: 10.0.0.0/8\n", "network_pool:"},
		"network_prefix":        {"kind: stack\nname: a\nnetwork_prefix: 24\n", "network_prefix:"},
		"egress on a stack":     {"kind: stack\nname: a\negress: open\n", "egress:"},
		"derive on a file":      {"kind: file\nname: f\ninstance: i\npath: /p\ncontent: x\nderive: caddy\n", "derive:"},
		"adopt_existing":        {"kind: file\nname: f\ninstance: i\npath: /p\ncontent: x\nadopt_existing: true\n", "adopt_existing:"},
		"allow_empty":           {"kind: file\nname: f\ninstance: i\npath: /p\ncontent: x\nallow_empty: true\n", "allow_empty:"},
		"derive_ingress":        {"kind: network-acl\nname: a\nderive_ingress: true\n", "derive_ingress:"},
		"offer outside publish": {"kind: instance\nname: a\nimage: x\noffer: web\n", "offer:"},
	} {
		_, err := LoadFile(writeTemp(t, c.yaml))
		if err == nil {
			t.Errorf("%s: loaded, want a load error", name)
			continue
		}
		if !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), page) {
			t.Errorf("%s: err = %v, want it to name %q and %s", name, err, c.want, page)
		}
	}
}

// A field that is still read on another kind is not caught by the removal message: a helper's network is a name, and loads.
func TestAHelpersNetworkStillLoads(t *testing.T) {
	if _, err := LoadFile(writeTemp(t, "kind: helper\nname: helper\nnetwork: incusbr0\n")); err != nil {
		t.Errorf("a helper's network: %v", err)
	}
}
