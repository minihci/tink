package helper

import (
	"io"
	"strings"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"github.com/minihci/tink/internal/instance"
)

// An upgrade must not leave the server without a helper (#192, #193).

// pickyHost is fakeHost whose helper process can refuse to run: an exec answers by the command, and a start with a binary (or an image) that is in bad
// leaves the instance stopped, with a console log that says why.
type pickyHost struct {
	*fakeHost
	answer  func(command []string) (code int, out string) // nil: every exec succeeds
	bad     map[string]bool                               // binary contents, or image names, that exit at once
	images  map[string]string                             // instance -> the image it was made from
	console string
}

func newPickyHost() *pickyHost {
	h := &pickyHost{fakeHost: newHost(), bad: map[string]bool{}, images: map[string]string{}}
	upgradeFixture(h.fakeHost)
	h.files[binaryPath] = "ELF-old"
	h.images["helper"] = "ghcr:minihci/tink-helper:v1.0.0"
	return h
}

func (h *pickyHost) UseProject(string) incus.InstanceServer { return h }

func (h *pickyHost) ExecInstance(n string, post api.InstanceExecPost, args *incus.InstanceExecArgs) (incus.Operation, error) {
	h.execs = append(h.execs, execCall{command: post.Command})
	code, out := 0, ""
	if h.answer != nil {
		code, out = h.answer(post.Command)
	}
	args.Stdout.Write([]byte(out))
	close(args.DataDone)
	return fakeOp{meta: map[string]any{"return": float64(code)}}, nil
}

func (h *pickyHost) GetInstanceConsoleLog(string, *incus.InstanceConsoleLogArgs) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(h.console)), nil
}

func (h *pickyHost) UpdateInstanceState(n string, put api.InstanceStatePut, etag string) (incus.Operation, error) {
	op, err := h.fakeHost.UpdateInstanceState(n, put, etag)
	if (put.Action == "start" || put.Action == "restart") && (h.bad[h.files[binaryPath]] || h.bad[h.images[n]]) {
		h.instances[n].Status = "Stopped" // the process exited at once
	}
	return op, err
}

func (h *pickyHost) installer() (*Installer, *strings.Builder) {
	in, out := installer(h.fakeHost, new([]*instance.Spec))
	in.Server = h
	clocked(in, func(int, time.Time) {}) // the test's clock: a wait (for the drain, for the report) passes as fast as it is slept
	in.Create = func(_ incus.InstanceServer, s *instance.Spec, project string) error {
		h.instances[s.Name] = &api.Instance{Name: s.Name, Project: project, Status: "Stopped"}
		h.images[s.Name] = s.Image
		h.log = append(h.log, "create "+s.Name+" from "+s.Image)
		return nil
	}
	return in, out
}

func (h *pickyHost) logged(s string) bool { return strings.Contains(strings.Join(h.log, " | "), s) }

// #192: the new binary is tried inside the running helper, with the helper's own start command, before anything is stopped.
func TestABinaryThatDoesNotAcceptTheStartCommandIsRefusedBeforeTheDrain(t *testing.T) {
	h := newPickyHost()
	h.instances["helper"].Config["oci.entrypoint"] = "/usr/local/bin/tink daemon run --remote host --jobs /data/jobs --no-ingress"
	h.answer = func(cmd []string) (int, string) {
		if cmd[len(cmd)-1] == "--help" {
			return 1, "Error: unknown flag: --no-ingress\n"
		}
		return 0, "tink v9\n"
	}
	in, out := h.installer()
	err := in.Upgrade(UpgradeOptions{Binary: "/tmp/new-tink", Wait: time.Minute})
	if err == nil {
		t.Fatalf("no error\n%s", out.String())
	}
	for _, want := range []string{"unknown flag: --no-ingress", "oci.entrypoint", "still running"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q: %v", want, err)
		}
	}
	if h.logged("DRAIN") || h.logged("stop helper") || h.instances["helper"].Status != "Running" {
		t.Errorf("the helper was touched: %v", h.log)
	}
	if h.files[binaryPath] != "ELF-old" {
		t.Errorf("the binary was replaced: %q", h.files[binaryPath])
	}
	if !h.logged("delete file " + binaryPath + ".new") {
		t.Errorf("the trial copy was left behind: %v", h.log)
	}
	// the command it tried is the helper's own, with the trial binary in place of the installed one
	var tried []string
	for _, e := range h.execs {
		if e.command[len(e.command)-1] == "--help" {
			tried = e.command
		}
	}
	want := []string{binaryPath + ".new", "daemon", "run", "--remote", "host", "--jobs", "/data/jobs", "--no-ingress", "--help"}
	if strings.Join(tried, " ") != strings.Join(want, " ") {
		t.Errorf("tried %q, want %q", tried, want)
	}
}

// A binary that does not run in the helper at all (another architecture, or one that needs a library the image lacks) is refused the same way.
func TestABinaryThatDoesNotRunInTheHelperIsRefusedBeforeTheDrain(t *testing.T) {
	h := newPickyHost()
	h.answer = func(cmd []string) (int, string) { return 126, "exec format error\n" }
	in, _ := h.installer()
	err := in.Upgrade(UpgradeOptions{Binary: "/tmp/new-tink", Wait: time.Minute})
	if err == nil || !strings.Contains(err.Error(), "exec format error") || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("err = %v", err)
	}
	if h.logged("DRAIN") || h.logged("stop helper") || h.files[binaryPath] != "ELF-old" {
		t.Errorf("the helper was touched: %v", h.log)
	}
}

// #193: a binary that passes the trial and still does not stay up is taken out again: the previous one is put back, started, and the drain lifted.
func TestAnUpgradeWhoseBinaryDoesNotStayUpPutsThePreviousOneBack(t *testing.T) {
	h := newPickyHost()
	h.bad["ELF-/tmp/new-tink"] = true
	h.console = "panic: something only the daemon does\n"
	in, out := h.installer()
	err := in.Upgrade(UpgradeOptions{Binary: "/tmp/new-tink", Wait: time.Minute})
	if err == nil {
		t.Fatalf("no error\n%s", out.String())
	}
	for _, want := range []string{"panic: something only the daemon does", "previous binary", "running again"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q: %v", want, err)
		}
	}
	if h.files[binaryPath] != "ELF-old" {
		t.Errorf("the previous binary was not put back: %q", h.files[binaryPath])
	}
	if h.instances["helper"].Status != "Running" {
		t.Errorf("the helper is %s", h.instances["helper"].Status)
	}
	if !h.logged("delete file " + drainPath) {
		t.Errorf("the drain was left on: %v", h.log)
	}
}

// When the previous binary cannot be put back either, the error says where that leaves the helper and what to run.
func TestAFailedRollbackSaysWhatStateTheHelperIsIn(t *testing.T) {
	h := newPickyHost()
	h.bad["ELF-/tmp/new-tink"], h.bad["ELF-old"] = true, true
	in, _ := h.installer()
	err := in.Upgrade(UpgradeOptions{Binary: "/tmp/new-tink", Wait: time.Minute})
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"is stopped", drainPath, "incus start helper --project tink-helper"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q: %v", want, err)
		}
	}
}

// --image: the start command is checked by the caller's function before the drain (the new image cannot be tried without making an instance of it)...
func TestAnImageUpgradeIsRefusedBeforeTheDrainWhenTheStartCommandIsNotAccepted(t *testing.T) {
	h := newPickyHost()
	in, _ := h.installer()
	var asked []string
	err := in.Upgrade(UpgradeOptions{Image: "ghcr:minihci/tink-helper:v2.0.0", Wait: time.Minute, AcceptsStart: func(args []string) error {
		asked = args
		return io.ErrUnexpectedEOF
	}})
	if err == nil || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("err = %v", err)
	}
	if strings.Join(asked, " ") != "daemon run --remote host --jobs /data/jobs" {
		t.Errorf("asked about %q", asked)
	}
	if h.logged("DRAIN") || h.logged("delete helper") {
		t.Errorf("the helper was touched: %v", h.log)
	}
}

// ...and an image whose helper does not stay up is replaced by the previous image again.
func TestAnImageUpgradeThatDoesNotStayUpGoesBackToThePreviousImage(t *testing.T) {
	h := newPickyHost()
	h.bad["ghcr:minihci/tink-helper:v2.0.0"] = true
	in, out := h.installer()
	err := in.Upgrade(UpgradeOptions{Image: "ghcr:minihci/tink-helper:v2.0.0", Wait: time.Minute})
	if err == nil {
		t.Fatalf("no error\n%s", out.String())
	}
	if h.images["helper"] != "ghcr:minihci/tink-helper:v1.0.0" || h.instances["helper"].Status != "Running" {
		t.Errorf("the helper is made from %q and is %s", h.images["helper"], h.instances["helper"].Status)
	}
	if !strings.Contains(err.Error(), "previous image") || !h.logged("delete file "+drainPath) {
		t.Errorf("err = %v\nlog = %v", err, h.log)
	}
}

// A good upgrade still ends as it did: the trial copy is gone and the new binary is in place.
func TestAGoodBinaryUpgradeLeavesNoTrialCopy(t *testing.T) {
	h := newPickyHost()
	in, out := h.installer()
	clocked(in, func(n int, now time.Time) {
		publish(h.fakeHost, now, func(s *Status) { s.Draining = !h.logged("start helper") })
	})
	if err := in.Upgrade(UpgradeOptions{Binary: "/tmp/new-tink", Wait: time.Minute}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if h.files[binaryPath] != "ELF-/tmp/new-tink" || !h.logged("delete file "+binaryPath+".new") {
		t.Errorf("binary %q, log %v", h.files[binaryPath], h.log)
	}
}
