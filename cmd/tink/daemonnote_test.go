package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"github.com/minihci/tink/internal/drift"
	"github.com/minihci/tink/internal/helper"
	"github.com/minihci/tink/internal/instant"
	"github.com/minihci/tink/internal/observe"
	"github.com/minihci/tink/internal/resolve"
)

func TestPlanSaysWhatTheDaemonPutBackAndWhatItCouldNotForThisStacksObjects(t *testing.T) {
	stack := []resolve.Resource{
		{Kind: resolve.KindInstance, Name: "web", Project: "default"},
		{Kind: resolve.KindInstance, Name: "db", Project: "default"},
		{Kind: resolve.KindNetwork, Name: "shop0"},
		{Kind: resolve.KindStorageVolume, Name: "data", Project: "default", Pool: "fast"},
	}
	note := func(st *helper.Status, state string) string {
		var out bytes.Buffer
		noteDaemon(&out, instancesServer{all: []api.Instance{helperInstance("tink-helper", "helper", state, st)}}, helperNow, stack)
		return out.String()
	}
	at := func(ago time.Duration) instant.Time { return instant.At(helperNow.Add(-ago)) }

	if got := note(goodStatus(func(s *helper.Status) {
		s.States = []observe.Record{{What: observe.WhatDeclared, State: observe.Converged, Since: at(time.Hour)}}
	}), "Running"); got != "" {
		t.Errorf("a daemon that found nothing and did nothing: nothing to say: %q", got)
	}

	busy := goodStatus(func(s *helper.Status) {
		s.PausedUntil = instant.At(helperNow.Add(30 * time.Minute))
		s.States = []observe.Record{
			{What: observe.WhatDeclared, State: observe.Converged, Since: at(time.Hour)},
			{What: observe.WhatDeclared, Resource: "instance/default/web", State: observe.Drifted, Reason: drift.ReasonPaused, Since: at(5 * time.Minute)},
			{What: observe.WhatDeclared, Resource: "network/shop0", State: observe.Blocked, Reason: drift.ReasonInUse, Since: at(2 * time.Hour)},
			{What: observe.WhatDeclared, Resource: "storage-volume/default/fast/data", State: observe.Failing, Reason: drift.ReasonWriteFailed, Since: at(10 * time.Minute)},
			// another stack's object, and a copy that is failing: not this plan's to say
			{What: observe.WhatDeclared, Resource: "instance/default/other", State: observe.Blocked, Reason: drift.ReasonNeedsRestart, Since: at(time.Hour)},
			{What: observe.WhatBackup, Resource: "data", Target: "nas", State: observe.Failing, Reason: "the copy has failed since its last success"},
		}
		s.Events = []observe.Event{
			{Event: observe.Healed, What: observe.WhatDeclared, Resource: "instance/default/db", At: at(30 * time.Hour)},
			{Event: observe.Restarted, What: observe.WhatDeclared, Resource: "instance/default/web", At: at(25 * time.Hour)},
			{Event: observe.Healed, What: observe.WhatDeclared, Resource: "instance/default/db", At: at(3 * time.Hour)},
			{Event: observe.Healed, What: observe.WhatDeclared, Resource: "instance/default/other", At: at(time.Hour)},
			{Event: observe.Healed, What: observe.WhatDeclared, Resource: "instance/default/db", At: at(20 * time.Minute)},
			{Event: observe.Restarted, What: observe.WhatDeclared, Resource: "instance/default/db", At: at(20 * time.Minute)},
		}
	})
	got := note(busy, "Running")
	for _, want := range []string{
		"daemon: paused until 2026-10-07 12:30 UTC (30m left): it reports what differs and puts nothing back (tink daemon resume ends it)",
		"daemon: instance/default/web is drifted: " + drift.ReasonPaused + ", since 2026-10-07 11:55 UTC (5m ago)",
		"daemon: network/shop0 is blocked: " + drift.ReasonInUse + ", since 2026-10-07 10:00 UTC (2h ago)",
		"daemon: storage-volume/default/fast/data is failing: " + drift.ReasonWriteFailed + ", since 2026-10-07 11:50 UTC (10m ago)",
		"daemon: put back instance/default/db, 2026-10-07 11:40 UTC (20m ago; 2 times in the last day)",
		"daemon: started instance/default/db again, 2026-10-07 11:40 UTC (20m ago)",
	} {
		if !strings.Contains(got, want+"\n") {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "started instance/default/web again") || strings.Contains(got, "3 times") {
		t.Errorf("what it did more than a day ago is not repeated by every plan:\n%s", got)
	}
	if strings.Contains(got, "other") || strings.Contains(got, "nas") {
		t.Errorf("only this stack's objects, and only what the comparison found:\n%s", got)
	}
	if strings.Index(got, "paused until") > strings.Index(got, "is drifted") || strings.Index(got, "is failing") > strings.Index(got, "put back") {
		t.Errorf("the pause first, then what stands, then what was done:\n%s", got)
	}

	if got := note(busy, "Stopped"); got != "" {
		t.Errorf("a helper that is down is said by the note about the helper; what it last saw is not repeated as if it were now: %q", got)
	}
	var out bytes.Buffer
	noteDaemon(&out, instancesServer{err: errors.New("denied")}, helperNow, stack)
	noteDaemon(&out, instancesServer{}, helperNow, stack)
	if out.Len() != 0 {
		t.Errorf("no helper, or one that cannot be looked for: nothing to say: %q", out.String())
	}
}
