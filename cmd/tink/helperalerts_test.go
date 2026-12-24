package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/minihci/tink/internal/alert"
	"github.com/minihci/tink/internal/drift"
	"github.com/minihci/tink/internal/helper"
	"github.com/minihci/tink/internal/observe"
)

// fakeAlerts is a helper's alerts file.
type fakeAlerts struct {
	cfg     alert.Config
	testOut string
	testErr error
}

var alertsHelper = helper.Found{Project: "tink-helper", Name: "helper"}

func (f *fakeAlerts) Alerts(string, string) (alert.Config, helper.Found, error) {
	return f.cfg, alertsHelper, nil
}

func (f *fakeAlerts) SetAlerts(_, _ string, change func(alert.Config) alert.Config) (alert.Config, helper.Found, error) {
	next := change(f.cfg)
	if !next.Set() {
		f.cfg = alert.Config{}
		return f.cfg, alertsHelper, nil
	}
	if err := next.Validate(); err != nil {
		return alert.Config{}, helper.Found{}, err
	}
	f.cfg = next
	return next, alertsHelper, nil
}

func (f *fakeAlerts) TestAlerts(string, string) (string, error) { return f.testOut, f.testErr }

const (
	testWebhook   = "https://example.org/hook/s3cr3t-token"
	testHeartbeat = "https://example.org/ping/s3cr3t-token"
)

func noAddress(t *testing.T, text string) {
	t.Helper()
	if strings.Contains(text, "s3cr3t") || strings.Contains(text, "example.org") {
		t.Errorf("an address was printed:\n%s", text)
	}
}

func TestAlertsSetKeepsWhatIsNotGivenAndNeverPrintsAnAddress(t *testing.T) {
	f := &fakeAlerts{}
	var out bytes.Buffer
	name := func() string { return "lab" }
	if err := runAlertsSet(&out, f, alertsSetOptions{Webhook: testWebhook, WebhookGiven: true}, name); err != nil {
		t.Fatal(err)
	}
	if f.cfg.Webhook != testWebhook || f.cfg.Name != "lab" || f.cfg.Heartbeat != "" {
		t.Errorf("%+v", f.cfg)
	}
	if err := runAlertsSet(&out, f, alertsSetOptions{Heartbeat: testHeartbeat, HeartbeatGiven: true, Every: "10m", Format: "json", Name: "the lab"}, name); err != nil {
		t.Fatal(err)
	}
	want := alert.Config{Name: "the lab", Webhook: testWebhook, Format: "json", Heartbeat: testHeartbeat, Every: "10m"}
	if f.cfg != want {
		t.Errorf("%+v, want %+v", f.cfg, want)
	}
	noAddress(t, out.String())
	for _, want := range []string{"tink-helper/helper", "webhook:", "set", "JSON", "every 10m", `"the lab"`, "tink helper alerts test"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestAlertsSetNeedsSomethingToSetAndRefusesABadAddressWithoutQuotingIt(t *testing.T) {
	f := &fakeAlerts{}
	var out bytes.Buffer
	if err := runAlertsSet(&out, f, alertsSetOptions{}, nil); err == nil || !strings.Contains(err.Error(), "--webhook") {
		t.Errorf("err = %v", err)
	}
	err := runAlertsSet(&out, f, alertsSetOptions{Webhook: "example.org/hook/s3cr3t-token", WebhookGiven: true}, func() string { return "" })
	if err == nil {
		t.Fatal("a bad address was accepted")
	}
	noAddress(t, err.Error())
}

func TestAlertsShowSaysWhatIsSetAndNotWhere(t *testing.T) {
	f := &fakeAlerts{}
	var out bytes.Buffer
	if err := runAlertsShow(&out, f, "", ""); err != nil || !strings.Contains(out.String(), "no webhook and no heartbeat address") {
		t.Fatalf("%v\n%s", err, out.String())
	}
	out.Reset()
	f.cfg = alert.Config{Name: "lab", Webhook: testWebhook, Heartbeat: testHeartbeat}
	if err := runAlertsShow(&out, f, "", ""); err != nil {
		t.Fatal(err)
	}
	noAddress(t, out.String())
	for _, want := range []string{"webhook:    set, plain text", "heartbeat:  set, pinged every 5m", `name:       "lab"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestAlertsClearRemovesOneOrBoth(t *testing.T) {
	f := &fakeAlerts{cfg: alert.Config{Name: "lab", Webhook: testWebhook, Heartbeat: testHeartbeat}}
	var out bytes.Buffer
	if err := runAlertsClear(&out, f, "", "", false, true); err != nil || f.cfg.Heartbeat != "" || f.cfg.Webhook != testWebhook {
		t.Fatalf("%v %+v", err, f.cfg)
	}
	if err := runAlertsClear(&out, f, "", "", false, false); err != nil || f.cfg.Set() {
		t.Fatalf("%v %+v", err, f.cfg)
	}
	noAddress(t, out.String())
}

// The daemon's own test sends one message and one ping, says so, and names no address when one fails.
func TestDaemonTestAlertsSendsAMessageAndAPing(t *testing.T) {
	var posts, pings int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/hook/s3cr3t-token" && r.Method == http.MethodPost:
			posts++
		case r.URL.Path == "/ping/s3cr3t-token":
			pings++
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), alert.FileName)
	if err := alert.Save(path, alert.Config{Name: "lab", Webhook: srv.URL + "/hook/s3cr3t-token", Heartbeat: srv.URL + "/ping/s3cr3t-token"}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runDaemonTestAlerts(&out, path); err != nil || posts != 1 || pings != 1 {
		t.Fatalf("%v, %d posts, %d pings\n%s", err, posts, pings, out.String())
	}
	if !strings.Contains(out.String(), "webhook") || !strings.Contains(out.String(), "heartbeat") || strings.Contains(out.String(), "s3cr3t") {
		t.Errorf("output:\n%s", out.String())
	}

	if err := alert.Save(path, alert.Config{Name: "lab", Webhook: srv.URL + "/wrong/s3cr3t-token"}); err != nil {
		t.Fatal(err)
	}
	err := runDaemonTestAlerts(&out, path)
	if err == nil || !strings.Contains(err.Error(), "the webhook: it answered HTTP 404") || strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), srv.URL) {
		t.Errorf("err = %v", err)
	}
	if err := runDaemonTestAlerts(&out, filepath.Join(t.TempDir(), "none.json")); err == nil || !strings.Contains(err.Error(), "no webhook and no heartbeat") {
		t.Errorf("err = %v", err)
	}
}

func TestShortDuration(t *testing.T) {
	for in, want := range map[time.Duration]string{5 * time.Minute: "5m", time.Hour: "1h", 90 * time.Second: "1m30s", 2*time.Hour + 5*time.Minute: "2h5m"} {
		if got := shortDuration(in); got != want {
			t.Errorf("%v = %q, want %q", in, got, want)
		}
	}
}

func TestTheAlertsCommandsAreThere(t *testing.T) {
	root := newRootCmd()
	for _, path := range [][]string{{"helper", "alerts", "set"}, {"helper", "alerts", "show"}, {"helper", "alerts", "clear"}, {"helper", "alerts", "test"}, {"daemon", "test-alerts"}} {
		if cmd, _, err := root.Find(path); err != nil || cmd.Name() != path[len(path)-1] {
			t.Errorf("%v: %v", path, err)
		}
	}
	run, _, _ := root.Find([]string{"daemon", "run"})
	if run.Flags().Lookup("alerts") == nil {
		t.Error("tink daemon run has no --alerts")
	}
}

// helper status says whether alerts are set, and what is wrong with them, without an address (the document has none to print).
func TestStatusPrintsTheAlertsLine(t *testing.T) {
	now := time.Date(2026, 10, 7, 12, 1, 0, 0, time.UTC)
	for want, alerts := range map[string]*alert.Status{
		"alerts:      none set (tink helper alerts set)":                          nil,
		"alerts:      a webhook and a heartbeat address are set":                  {Webhook: true, Heartbeat: true},
		"alerts:      a webhook is set, no heartbeat address":                     {Webhook: true},
		"alerts:      a heartbeat address is set, no webhook; 2 messages waiting": {Heartbeat: true, Undelivered: 2, Reason: alert.ReasonUndelivered},
	} {
		var out bytes.Buffer
		st := helper.Status{Proto: helper.StatusProto, Alerts: alerts, States: []observe.Record{}}
		printHelperDetails(&out, helper.Report{Found: alertsHelper, Status: &st}, now)
		if !strings.Contains(out.String(), want) {
			t.Errorf("want %q in:\n%s", want, out.String())
		}
	}
}

// The daemon's notifier takes "the daemon gave up" as a last word, so a person is told when an instance is no longer being started, and takes no
// other reason as one.
func TestTheDaemonsNotifierSaysWhenStartingIsGivenUp(t *testing.T) {
	n := daemonNotifier("alerts.json")
	if n.Path != "alerts.json" || n.Final == nil {
		t.Fatalf("notifier = %+v", n)
	}
	rec := func(reason string) observe.Record {
		return observe.Record{What: "declared", Resource: "instance/default/web", State: observe.Failing, Reason: reason}
	}
	if !n.Final(rec(drift.ReasonGaveUp)) {
		t.Errorf("%q is not final", drift.ReasonGaveUp)
	}
	for _, reason := range []string{drift.ReasonStartFailed, drift.ReasonWriteFailed, drift.ReasonStillDiffers, drift.ReasonRunning, ""} {
		if n.Final(rec(reason)) {
			t.Errorf("%q is final", reason)
		}
	}
}
