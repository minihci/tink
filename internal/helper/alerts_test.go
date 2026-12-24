package helper

import (
	"strings"
	"testing"
	"time"

	"github.com/minihci/tink/internal/alert"
	"github.com/minihci/tink/internal/observe"
)

const hookURL = "https://example.org/hook/s3cr3t-token"

func TestSetAlertsWritesAPrivateFileBesideTheClientConfiguration(t *testing.T) {
	h := newHost()
	runningHelper(h, nil)
	in, _ := installer(h, nil)

	cfg, target, err := in.SetAlerts("", "", func(now alert.Config) alert.Config {
		if now.Set() {
			t.Errorf("there was no file, got %+v", now)
		}
		now.Webhook, now.Name = hookURL, "lab"
		return now
	})
	if err != nil || cfg.Webhook != hookURL || target.Label() != "tink-helper/helper" {
		t.Fatalf("%+v %v %v", cfg, target, err)
	}
	const path = "/root/.config/incus/tink-alerts.json"
	if !strings.Contains(h.files[path], hookURL) {
		t.Errorf("files = %v", h.files)
	}
	if got := h.log[len(h.log)-1]; got != "push "+path+" mode 600" {
		t.Errorf("the file is for root only: %s", got)
	}

	// a second change starts from what the file holds
	cfg, _, err = in.SetAlerts("", "", func(now alert.Config) alert.Config {
		now.Heartbeat = "https://example.org/ping/abc"
		return now
	})
	if err != nil || cfg.Webhook != hookURL || cfg.Heartbeat == "" || cfg.Name != "lab" {
		t.Fatalf("%+v %v", cfg, err)
	}
	if got, _, err := in.Alerts("", ""); err != nil || got != cfg {
		t.Errorf("read back %+v, %v", got, err)
	}

	// naming no address removes the file
	if _, _, err = in.SetAlerts("", "", func(alert.Config) alert.Config { return alert.Config{Name: "lab"} }); err != nil {
		t.Fatal(err)
	}
	if _, there := h.files[path]; there {
		t.Error("the file is still there")
	}
	if got, _, err := in.Alerts("", ""); err != nil || got.Set() {
		t.Errorf("read back %+v, %v", got, err)
	}
}

func TestSetAlertsRefusesAnAddressThatIsNotOneAndNeverQuotesIt(t *testing.T) {
	h := newHost()
	runningHelper(h, nil)
	in, _ := installer(h, nil)
	_, _, err := in.SetAlerts("", "", func(now alert.Config) alert.Config {
		now.Webhook = "example.org/hook/s3cr3t-token"
		return now
	})
	if err == nil || strings.Contains(err.Error(), "s3cr3t") || len(h.files) != 0 {
		t.Errorf("err = %v, files = %v", err, h.files)
	}
}

func TestAlertsNeedARunningHelper(t *testing.T) {
	h := newHost()
	runningHelper(h, nil)
	h.instances["helper"].Status = "Stopped"
	in, _ := installer(h, nil)
	if _, _, err := in.SetAlerts("", "", func(c alert.Config) alert.Config { return c }); err == nil || !strings.Contains(err.Error(), "start it first") {
		t.Errorf("err = %v", err)
	}
}

func TestTestAlertsRunsInsideTheHelper(t *testing.T) {
	h := newHost()
	runningHelper(h, nil)
	in, _ := installer(h, nil)
	h.execOut = "the webhook took the test message\n"
	out, err := in.TestAlerts("", "")
	if err != nil || out != "the webhook took the test message" {
		t.Fatalf("%q %v", out, err)
	}
	if got := strings.Join(h.execs[0].command, " "); got != "/usr/local/bin/tink daemon test-alerts" {
		t.Errorf("command = %s", got)
	}
	h.execCode, h.execOut = 1, "the webhook: it answered HTTP 404\n"
	if _, err := in.TestAlerts("", ""); err == nil || err.Error() != "the webhook: it answered HTTP 404" {
		t.Errorf("err = %v", err)
	}
	h.execOut = `Error: unknown command "test-alerts" for "tink daemon"`
	if _, err := in.TestAlerts("", ""); err == nil || !strings.Contains(err.Error(), "tink helper upgrade") {
		t.Errorf("err = %v", err)
	}
}

// Alerts that are not getting out make the helper degraded: whoever relies on being told would not be.
func TestAlertsThatAreNotGettingOutDegradeTheHelper(t *testing.T) {
	now := time.Date(2026, 10, 7, 12, 1, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		alerts *alert.Status
		want   Health
		detail string
	}{
		"none set":            {nil, Healthy, ""},
		"set and working":     {&alert.Status{Webhook: true, Heartbeat: true}, Healthy, ""},
		"a message waiting":   {&alert.Status{Webhook: true, Undelivered: 2, Reason: alert.ReasonUndelivered}, Degraded, "2 waiting"},
		"a silent heartbeat":  {&alert.Status{Heartbeat: true, Reason: alert.ReasonNoHeartbeat}, Degraded, alert.ReasonNoHeartbeat},
		"a file of no use":    {&alert.Status{Reason: alert.ReasonBadFile}, Degraded, alert.ReasonBadFile},
		"waiting is the word": {&alert.Status{Webhook: true, Undelivered: 1, Reason: alert.ReasonUndelivered}, Degraded, alert.ReasonUndelivered},
	} {
		st, err := Parse(statusText(t, func(s *Status) { s.Alerts = c.alerts }))
		if err != nil {
			t.Fatal(err)
		}
		health, fs := JudgeStatus(st, now)
		if health != c.want {
			t.Errorf("%s: health = %s, findings %+v", name, health, fs)
			continue
		}
		if c.want == Healthy {
			continue
		}
		if len(fs) != 1 || fs[0].Reason != ReasonAlertsNotGettingOut || !strings.Contains(fs[0].Detail, c.detail) {
			t.Errorf("%s: findings = %+v", name, fs)
		}
	}
}

// What the daemon sends a message about is what the document's states make the helper degraded for: one rule (observe.Record.Problem), two readers.
func TestAStateIsAMessageExactlyWhenItDegradesTheHelper(t *testing.T) {
	now := time.Date(2026, 10, 7, 12, 1, 0, 0, time.UTC)
	for _, what := range []string{observe.WhatBackup, observe.WhatDeclared, "file"} {
		for _, state := range []string{observe.Converged, observe.Drifted, observe.Skipped, observe.Blocked, observe.Failing} {
			rec := observe.Record{What: what, Resource: "x", State: state, Reason: "r"}
			st, err := Parse(statusText(t, func(s *Status) { s.States = []observe.Record{rec} }))
			if err != nil {
				t.Fatal(err)
			}
			health, _ := JudgeStatus(st, now)
			if degraded := health != Healthy; degraded != rec.Problem() {
				t.Errorf("%s %s: degraded %v, a message %v", what, state, degraded, rec.Problem())
			}
		}
	}
}
