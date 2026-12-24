package main

import (
	"strings"
	"testing"
)

// The helper's start command is `tink daemon run ...` with the flags the installing tink wrote. An upgrade that cannot try the new tink in the helper
// (an --image upgrade, a stopped helper) asks this tink's own flag set whether it still accepts them (#192).
func TestAcceptsDaemonStart(t *testing.T) {
	if err := acceptsDaemonStart(strings.Fields("daemon run --remote host --jobs /data/jobs --status-volume helper-status --status-pool default --timezone Etc/UTC")); err != nil {
		t.Errorf("the start command a helper is installed with is refused: %v", err)
	}
	err := acceptsDaemonStart(strings.Fields("daemon run --remote host --jobs /data/jobs --no-ingress"))
	if err == nil || !strings.Contains(err.Error(), "--no-ingress") {
		t.Errorf("a flag that is gone must be named: %v", err)
	}
	if err := acceptsDaemonStart(strings.Fields("serve --port 1")); err == nil {
		t.Error("a start command that is not `daemon run` cannot be vouched for")
	}
}
