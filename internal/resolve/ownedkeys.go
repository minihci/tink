package resolve

import (
	"fmt"

	"github.com/minihci/tink/internal/instance"
	"github.com/minihci/tink/internal/ownership"
	"github.com/minihci/tink/internal/secrets"
)

// inGraph says whether a kind is a resource to converge, and so a node in the dependency graph. The stack's name is metadata: it is not created, nothing
// waits for it, and it takes no part in the flat namespace of resource names (a stack may be named after an instance it contains).
func inGraph(k Kind) bool { return k != KindStack }

// ownedConfigPrefixes are what tink owns in the config of an instance and of a network ACL: everything under the intent prefix (internal/ownership). An
// intent key that the stack no longer derives is a planned removal, which is how a key written by a feature that has since been removed (the publish,
// derive and site stamps of versions before 0.3; docs/removals/publishing.md) leaves an object at the next apply. The keys of that class that are not
// derived into a desired config at all (the owner stamp, the resource stamp and the applied record) are never returned (instance.StaleOwnedKeys).
var ownedConfigPrefixes = []string{ownership.IntentPrefix}

// staleOwnedChanges are the plan lines for the owned keys that are live on an object and that the stack no longer derives: one removal per key, sorted.
func staleOwnedChanges(live, desired map[string]string) []string {
	var changes []string
	for _, k := range instance.StaleOwnedKeys(live, desired, ownedConfigPrefixes) {
		if secrets.SensitiveKey(k) { // a key under the prefix is whatever is on the object: print no value tink would not print elsewhere
			changes = append(changes, fmt.Sprintf("config.%s: %s -> (unset)", k, secrets.HiddenValue))
			continue
		}
		changes = append(changes, fmt.Sprintf("config.%s: %q -> (unset)", k, live[k]))
	}
	return changes
}
