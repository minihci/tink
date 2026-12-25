package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"github.com/minihci/tink/internal/drift"
	"github.com/minihci/tink/internal/helper"
)

// pauseServer lists helper instances and holds the status volume fast/helper-status of the first (publishServer).
type pauseServer struct {
	*publishServer
	all []api.Instance
}

func (s pauseServer) GetInstancesAllProjects(api.InstanceType) ([]api.Instance, error) {
	return s.all, nil
}

func onVolume(project string) api.Instance {
	inst := helperInstance(project, "helper", "Running", nil)
	inst.Config[helper.StatusVolumeKey] = "fast/helper-status"
	return inst
}

func TestPauseWritesItsEndWhereTheDaemonReadsItAndRefusesNoDurationOrTooLong(t *testing.T) {
	srv := pauseServer{publishServer: &publishServer{cfg: map[string]string{"user.mine": "keep"}}, all: []api.Instance{onVolume("tink-helper")}}
	var out bytes.Buffer

	for _, bad := range []time.Duration{0, -time.Minute, helper.MaxPause + time.Second} {
		err := runDaemonPause(&out, srv, "", "", bad, helperNow)
		if err == nil || len(srv.puts) != 0 {
			t.Errorf("--for %s is refused and nothing is written: %v, %d writes", bad, err, len(srv.puts))
		}
	}
	if err := runDaemonPause(&out, srv, "", "", 0, helperNow); err == nil || !strings.Contains(err.Error(), "--for") || !strings.Contains(err.Error(), "24h") {
		t.Errorf("the refusal names the flag and the maximum: %v", err)
	}

	if err := runDaemonPause(&out, srv, "", "", 90*time.Minute, helperNow); err != nil {
		t.Fatal(err)
	}
	want := helper.PauseValue(helperNow.Add(90 * time.Minute))
	if srv.cfg[helper.PauseKey] != want || srv.cfg["user.mine"] != "keep" {
		t.Errorf("the end is written on the status volume, beside what is there: %v", srv.cfg)
	}
	if len(srv.patches) != 0 {
		t.Errorf("the instance is not written: %v", srv.patches)
	}
	if got := out.String(); !strings.Contains(got, "paused until 2026-10-07 13:30 UTC") || !strings.Contains(got, "tink daemon resume") {
		t.Errorf("it says until when, and how to end it:\n%s", got)
	}
}

func TestResumeTakesThePauseOffAndSaysWhenThereWasNone(t *testing.T) {
	srv := pauseServer{publishServer: &publishServer{cfg: map[string]string{helper.PauseKey: helper.PauseValue(helperNow.Add(time.Hour))}}, all: []api.Instance{onVolume("tink-helper")}}
	var out bytes.Buffer
	if err := runDaemonResume(&out, srv, "", "", helperNow); err != nil {
		t.Fatal(err)
	}
	if _, has := srv.cfg[helper.PauseKey]; has {
		t.Errorf("the key is gone: %v", srv.cfg)
	}
	if !strings.Contains(out.String(), "resumed") {
		t.Errorf("%s", out.String())
	}

	out.Reset()
	writes := len(srv.puts)
	if err := runDaemonResume(&out, srv, "", "", helperNow); err != nil {
		t.Fatal(err)
	}
	if len(srv.puts) != writes || !strings.Contains(out.String(), "not paused") {
		t.Errorf("no pause: nothing is written, and it says so: %d writes\n%s", len(srv.puts)-writes, out.String())
	}
}

func TestAHelperThatPublishesOnItsInstanceIsPausedThere(t *testing.T) {
	srv := pauseServer{publishServer: &publishServer{}, all: []api.Instance{helperInstance("tink-helper", "helper", "Running", nil)}}
	var out bytes.Buffer
	if err := runDaemonPause(&out, srv, "", "", time.Hour, helperNow); err != nil {
		t.Fatal(err)
	}
	if len(srv.patches) != 1 || !strings.Contains(srv.patches[0], helper.PauseKey) || !strings.Contains(srv.patches[0], "project=tink-helper") || len(srv.puts) != 0 {
		t.Errorf("one PATCH of the instance: %v, %d volume writes", srv.patches, len(srv.puts))
	}
}

func TestPauseNeedsOneHelper(t *testing.T) {
	var out bytes.Buffer
	none := pauseServer{publishServer: &publishServer{}}
	if err := runDaemonPause(&out, none, "", "", time.Hour, helperNow); err == nil || !strings.Contains(err.Error(), "no helper") {
		t.Errorf("no helper, nothing to pause: %v", err)
	}
	two := pauseServer{publishServer: &publishServer{}, all: []api.Instance{onVolume("a"), onVolume("b")}}
	err := runDaemonPause(&out, two, "", "", time.Hour, helperNow)
	if err == nil || !strings.Contains(err.Error(), "a/helper") || !strings.Contains(err.Error(), "--project") || len(two.puts) != 0 {
		t.Errorf("two helpers and no choice: it names them and writes nothing: %v", err)
	}
	if err := runDaemonPause(&out, two, "", "b", time.Hour, helperNow); err != nil || len(two.puts) != 1 {
		t.Errorf("--project picks one: %v", err)
	}
}

func TestHelperStatusSaysThePause(t *testing.T) {
	inst := helperInstance("tink-helper", "helper", "Running", goodStatus(nil))
	inst.Config[helper.PauseKey] = helper.PauseValue(helperNow.Add(45 * time.Minute))
	out, err := statusRun(t, instancesServer{all: []api.Instance{inst}}, "", "", false, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "paused:      until 2026-10-07 12:45 UTC (45m left)") {
		t.Errorf("status says until when:\n%s", out)
	}
	inst.Config[helper.PauseKey] = helper.PauseValue(helperNow.Add(-time.Minute))
	out, _ = statusRun(t, instancesServer{all: []api.Instance{inst}}, "", "", false, false)
	if strings.Contains(out, "paused") {
		t.Errorf("a pause that ended is not said:\n%s", out)
	}
	if code := exitCode(t, func() error {
		_, err := statusRun(t, instancesServer{all: []api.Instance{inst}}, "", "", true, false)
		return err
	}()); code != 0 {
		t.Errorf("a pause is not a health problem: %d", code)
	}
}

func TestTheDaemonCommandsIncludePauseAndResume(t *testing.T) {
	names := map[string]bool{}
	for _, c := range newDaemonCmd().Commands() {
		names[c.Name()] = true
	}
	if !names["pause"] || !names["resume"] {
		t.Errorf("tink daemon has pause and resume: %v", names)
	}
	cmd := newDaemonPauseCmd()
	cmd.SetArgs(nil)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "for") {
		t.Errorf("--for is required: %v", err)
	}
}

// The daemon reads the pause from where it keeps its status document, with the right it already holds there.
func TestTheDaemonReadsThePauseFromWhereItPublishes(t *testing.T) {
	connect := func(srv *publishServer) func() (incus.InstanceServer, error) {
		return func() (incus.InstanceServer, error) { return srv, nil }
	}
	value := helper.PauseValue(helperNow.Add(time.Hour))

	vol := &publishServer{cfg: map[string]string{helper.PauseKey: value}}
	read := statusTarget{Volume: "helper-status", Pool: "fast", Project: "tink-helper"}.pauseReader(connect(vol))
	if got, err := read(); err != nil || got != value || vol.project != "tink-helper" || len(vol.puts) != 0 {
		t.Errorf("the volume form: %q %v", got, err)
	}
	inst := &publishServer{cfg: map[string]string{helper.PauseKey: value}}
	read = statusTarget{Instance: "helper", Project: "tink-helper"}.pauseReader(connect(inst))
	if got, err := read(); err != nil || got != value || len(inst.patches) != 0 {
		t.Errorf("the instance form: %q %v", got, err)
	}
	if got, err := (statusTarget{Volume: "helper-status", Pool: "fast"}).pauseReader(connect(&publishServer{}))(); err != nil || got != "" {
		t.Errorf("no pause stored: %q %v", got, err)
	}
	if _, err := (statusTarget{Volume: "no-such-volume", Pool: "fast"}).pauseReader(connect(&publishServer{}))(); err == nil {
		t.Error("a place that cannot be read is an error, so the daemon corrects nothing on a guess")
	}
	if (statusTarget{}).pauseReader(connect(&publishServer{})) != nil {
		t.Error("a daemon that publishes nowhere has nowhere to be paused")
	}
}

func TestDaemonRunTakesADriftModeAndRefusesOneItDoesNotKnow(t *testing.T) {
	for in, want := range map[string]struct {
		mode drift.Mode
		on   bool
	}{"correct": {drift.Correct, true}, "report": {drift.Report, true}, "off": {0, false}} {
		mode, on, err := driftMode(in)
		if err != nil || on != want.on || (on && mode != want.mode) {
			t.Errorf("--drift %s: %v %v %v", in, mode, on, err)
		}
	}
	if _, _, err := driftMode("heal"); err == nil || !strings.Contains(err.Error(), "correct, report or off") {
		t.Errorf("an unknown mode names the three: %v", err)
	}
	if f := newDaemonRunCmd().Flags().Lookup("drift"); f == nil || f.DefValue != "correct" {
		t.Errorf("--drift defaults to correct: %+v", f)
	}
	c := newDaemonRunCmd()
	c.SetArgs([]string{"--socket", "/nonexistent/tink-test.sock", "--jobs", t.TempDir(), "--drift", "heal"})
	c.SilenceUsage, c.SilenceErrors = true, true
	c.SetOut(&bytes.Buffer{})
	c.SetErr(&bytes.Buffer{})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.ExecuteContext(ctx); err == nil || !strings.Contains(err.Error(), "--drift") {
		t.Errorf("refused before the daemon starts: %v", err)
	}
}
