package helper

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"github.com/minihci/tink/internal/incusapi"
	"github.com/minihci/tink/internal/instance"
	"github.com/minihci/tink/internal/jobs"
)

// drainPath is the file that tells the helper to drain, on its data volume.
const drainPath = dataMount + "/jobs/" + jobs.DrainFile

// UpgradeOptions say which helper to upgrade, and to what.
type UpgradeOptions struct {
	Project, Name string // default: the helper that is found
	// Image replaces the instance with one made from this image, keeping its volumes. Binary replaces only the tink binary in it.
	// Exactly one is given.
	Image  string
	Binary string
	// DrainTimeout is how long to wait for the running work to finish (default 15 minutes).
	DrainTimeout time.Duration
	// Force goes on after the drain timeout, interrupting what is running: the job is marked failed (interrupted) and the schedule
	// retries the work.
	Force bool
	// Wait is how long to wait for the upgraded helper to report in (default 90 seconds; negative: do not wait).
	Wait time.Duration
	// AcceptsStart, when set, says whether the caller's own `tink daemon run` accepts these arguments (the helper's start command without the binary).
	// It is asked when the new tink cannot be tried in the helper itself: an --image upgrade, or a helper that is not running.
	AcceptsStart func(args []string) error
}

// reportWait is how long a drain waits for the helper to say anything at all before deciding it is not reporting.
const reportWait = 30 * time.Second

// Upgrade replaces the helper's tink: it drains the helper (the scheduler queues nothing, the executor starts nothing, a running job
// finishes), replaces it, lifts the drain and waits for it to report. The certificate and key are on the config volume, which an
// upgrade never touches, so the helper stays enrolled: there is no token and no trust-store change.
//
// An upgrade must not leave the server without a helper (#192, #193), so:
//
//   - Before anything is stopped, the new tink is tried against the helper's own start command. A --binary is put beside the installed one in the
//     running helper and run there, once as `version` (it runs at all: the right architecture, no missing library) and once as the start command with
//     --help, which parses the flags and starts nothing. An --image cannot be tried without making an instance of it, so its start command is checked
//     by AcceptsStart, the caller's own `daemon run` flags. A refusal here leaves the helper as it was: running, not draining.
//   - What is replaced is kept: the previous binary's bytes, or the previous image's name. When the new helper does not stay up (the start fails, or
//     the instance is stopped a moment later or at any look while waiting for its report), the previous one is put back and started, the drain is
//     lifted, and the error gives the end of the console log. When that fails too, the error says where it left the helper and what to run.
func (in *Installer) Upgrade(opts UpgradeOptions) error {
	if (opts.Image == "") == (opts.Binary == "") {
		return fmt.Errorf("give exactly one of --image (replace the instance with one made from that image, keeping its volumes) and --binary (replace only the tink binary in it)")
	}
	if opts.DrainTimeout <= 0 {
		opts.DrainTimeout = 15 * time.Minute
	}
	if opts.Wait == 0 {
		opts.Wait = 90 * time.Second
	}

	target, err := in.findHelper(opts.Project, opts.Name)
	if err != nil {
		return err
	}
	scoped := in.Server.UseProject(target.Project)
	inst, _, found, err := incusapi.LookupInstance(scoped, target.Name)
	if err != nil {
		return fmt.Errorf("reading the helper: %w", err)
	}
	if !found {
		return fmt.Errorf("the helper %s disappeared", target.Label())
	}
	previous := inst.Config[MarkerKey+".image"]
	wasRunning := inst.Status == "Running"

	var blob []byte
	if opts.Binary != "" {
		read := in.ReadFile
		if read == nil {
			read = osReadFile
		}
		if blob, err = read(opts.Binary); err != nil {
			return fmt.Errorf("reading --binary: %w", err)
		}
	}

	// 0. try the new tink against the helper's start command, before anything is stopped
	if err := in.tryStartCommand(scoped, target, inst, opts, blob); err != nil {
		state := "stopped, as it was"
		if wasRunning {
			state = "still running, and not draining"
		}
		return fmt.Errorf("%w. Nothing was changed: the helper is %s", err, state)
	}
	// ...and keep what is about to be replaced
	var old []byte
	if opts.Binary != "" {
		if old, err = in.readBinary(scoped, target.Name); err != nil {
			in.say("the installed binary could not be read to keep a copy (%v): if the new one does not start, it cannot be put back", err)
		}
	}

	// 1. drain, if there is anything to drain
	drained := false
	if wasRunning {
		if err := in.drain(scoped, target, opts); err != nil {
			return err
		}
		drained = true
	} else {
		in.say("the helper is %s: nothing to drain", strings.ToLower(inst.Status))
	}

	// 2. replace
	if wasRunning {
		in.say("stopping %s", target.Label())
		if err := in.stop(scoped, target.Name); err != nil {
			return err
		}
	}
	if opts.Binary != "" {
		in.say("putting the new tink binary in the instance (%d bytes)", len(blob))
		if err := in.putBinary(scoped, target.Name, blob); err != nil {
			return fmt.Errorf("putting the new binary in the helper (it is stopped; start it with incus start %s --project %s): %w", target.Name, target.Project, err)
		}
	} else {
		in.say("replacing the instance with one made from %s (its volumes stay)", opts.Image)
		if err := in.recreate(scoped, inst, target, opts.Image); err != nil {
			return fmt.Errorf("%w (the previous image was %q: `tink helper upgrade --image %s` goes back to it)", err, previous, previous)
		}
	}
	in.say("starting it")
	replaced := in.now()
	liftDrain := func() error {
		if !drained {
			return nil
		}
		if err := scoped.DeleteInstanceFile(target.Name, drainPath); err != nil && !incusapi.IsNotFound(err) {
			return err
		}
		return nil
	}
	if why := in.startAndStayUp(scoped, target, opts.Wait, replaced, liftDrain); why != nil {
		return in.goBack(scoped, inst, target, opts, old, previous, why, liftDrain)
	}
	return nil
}

// trialSuffix names the copy of a new binary that is tried inside the helper before it replaces the installed one.
const trialSuffix = ".new"

// tryStartCommand checks that the new tink accepts the helper's start command, without starting it. It changes nothing a helper notices: the trial
// copy of a binary is removed again whatever the answer.
func (in *Installer) tryStartCommand(scoped incus.InstanceServer, target Found, inst *api.Instance, opts UpgradeOptions, blob []byte) error {
	entry := strings.Fields(inst.Config["oci.entrypoint"])
	if len(entry) < 2 {
		return nil // not a start command this code wrote: nothing to compare
	}
	args := entry[1:]
	refused := func(what string, detail any) error {
		return fmt.Errorf("the new tink %s:\n  %v\nThe helper's start command is its oci.entrypoint (%s): if it names a flag this tink no longer has, take the flag out (`incus config set %s oci.entrypoint=... --project %s`) and upgrade again", what, detail, inst.Config["oci.entrypoint"], target.Name, target.Project)
	}
	if opts.Image != "" || inst.Status != "Running" {
		// nothing to run the new tink in: ask the caller's own flag set, which is the same code in the usual case
		if opts.AcceptsStart == nil {
			return nil
		}
		if err := opts.AcceptsStart(args); err != nil {
			return refused("does not accept the helper's start command (checked against this tink's own flags, which is the new helper's code when both are one build)", err)
		}
		return nil
	}

	trial := binaryPath + trialSuffix
	in.say("trying the new binary in the running helper, with its start command, before anything is stopped")
	if err := in.putFile(scoped, target.Name, trial, blob); err != nil {
		return fmt.Errorf("the new binary could not be put beside the installed one to try it: %w", err)
	}
	defer func() { _ = scoped.DeleteInstanceFile(target.Name, trial) }()
	run := func(command ...string) (string, error) {
		code, out, err := incusapi.ExecInGuest(scoped, target.Name, command)
		out = lastLines(out, 5)
		switch {
		case err != nil:
			return out, err
		case code != 0:
			return out, fmt.Errorf("exit status %d", code)
		}
		return out, nil
	}
	if out, err := run(trial, "version"); err != nil {
		return fmt.Errorf("the new binary does not run in the helper (%v):\n  %s\nIt must be a Linux build for the server's architecture that needs no library the helper's image lacks (CGO_ENABLED=0 go build)", err, out)
	}
	if out, err := run(append(append([]string{trial}, args...), "--help")...); err != nil {
		return refused("does not accept the helper's start command", out)
	}
	return nil
}

// lastLines is the last n non-empty lines of text, joined for a message.
func lastLines(text string, n int) string {
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, strings.TrimSpace(l))
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n  ")
}

func (in *Installer) putFile(scoped incus.InstanceServer, name, path string, blob []byte) error {
	return scoped.CreateInstanceFile(name, path, incus.InstanceFileArgs{Content: strings.NewReader(string(blob)), Type: "file", WriteMode: "overwrite", Mode: 0o755})
}

func (in *Installer) putBinary(scoped incus.InstanceServer, name string, blob []byte) error {
	return in.putFile(scoped, name, binaryPath, blob)
}

// readBinary is the tink binary the helper has now.
func (in *Installer) readBinary(scoped incus.InstanceServer, name string) ([]byte, error) {
	rc, _, err := scoped.GetInstanceFile(name, binaryPath)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

// startAndStayUp starts the helper, lifts the drain and waits for its report. It returns why the helper is not up when it is not: the start failed, or
// the instance is stopped a moment after it, or at any look while its report is waited for. A helper that runs and has not reported within wait is not
// that: it is said, as before, and is no reason to go back.
func (in *Installer) startAndStayUp(scoped incus.InstanceServer, target Found, wait time.Duration, since time.Time, liftDrain func() error) error {
	if err := instance.EnsureRunning(scoped, target.Name); err != nil {
		return in.withConsole(scoped, target.Name, err)
	}
	in.sleep(instance.DefaultSettle)
	if err := instance.StillRunning(scoped, target.Name, false, 0, nil); err != nil {
		return detailOf(err)
	}
	// the drain file is on the volume, so it survived the replacement: lift it now that the new helper runs
	if err := liftDrain(); err != nil {
		in.say("the helper is upgraded but still draining, because its drain file could not be removed (remove %s in it): %v", drainPath, err)
	}
	if wait < 0 {
		return nil
	}
	deadline := in.now().Add(wait)
	for {
		if found, err := Find(in.Server); err == nil {
			for _, f := range found {
				if f.Project == target.Project && f.Name == target.Name {
					if r := Evaluate(f, in.now()); r.Status != nil && !r.Status.WrittenAt.Before(since) {
						in.say("%s", r.Summary())
						return nil
					}
				}
			}
		}
		// boot.autorestart starts a helper that exits again, so one look can find it running: every look while waiting asks
		if err := instance.StillRunning(scoped, target.Name, false, 0, nil); err != nil {
			return detailOf(err)
		}
		if !in.now().Before(deadline) {
			in.say("the helper is running but has not published a status document since, within %s. It publishes when something changes and at least every %s, so it may simply not have had a reason yet: look with `tink helper status`, and at its log with `incus console %s --project %s --show-log`", wait, DefaultHeartbeat, target.Name, target.Project)
			return nil
		}
		in.sleep(2 * time.Second)
	}
}

// detailOf is an error with the console lines an *instance.Exited carries, when it is one.
func detailOf(err error) error {
	var exited *instance.Exited
	if errors.As(err, &exited) {
		return errors.New(exited.Detail())
	}
	return err
}

// withConsole adds the end of the helper's console log to a start that failed: the start error names a device (the proxy found no process), and the
// console says why the process was gone.
func (in *Installer) withConsole(scoped incus.InstanceServer, name string, err error) error {
	lines, cerr := instance.ConsoleTail(scoped, name, nil)
	if cerr != nil || len(lines) == 0 {
		return err
	}
	return fmt.Errorf("%w; the last lines of its console log:\n  %s", err, strings.Join(lines, "\n  "))
}

// goBack undoes a replacement whose helper did not stay up: the previous binary (or the previous image) is put back and started, and the drain lifted.
// It always returns an error: why the new one did not stay up, and where the helper is now.
func (in *Installer) goBack(scoped incus.InstanceServer, inst *api.Instance, target Found, opts UpgradeOptions, old []byte, previous string, why error, liftDrain func() error) error {
	what, canGoBack := "previous binary", old != nil
	if opts.Image != "" {
		what, canGoBack = "previous image ("+previous+")", previous != ""
	}
	stranded := func(reason string) error {
		return fmt.Errorf("the upgraded helper did not stay up:\n%w\n%s, so the helper %s is stopped and its drain is on. Put a tink that starts in it (`tink helper upgrade`), or by hand: remove %s in it, then `incus start %s --project %s`",
			why, reason, target.Label(), drainPath, target.Name, target.Project)
	}
	if !canGoBack {
		return stranded("There is no " + what + " to go back to")
	}
	in.say("the upgraded helper did not stay up: putting the %s back", what)
	_ = in.stop(scoped, target.Name) // it may be stopped already, or between two restarts
	// boot.autorestart starts a helper that exits again and again, and each start empties the console log, so a look while that goes on can find
	// nothing. Now that it is stopped the log of its last run is there to read.
	if !strings.Contains(why.Error(), "console log") {
		why = in.withConsole(scoped, target.Name, why)
	}
	var err error
	if opts.Image != "" {
		err = in.recreate(scoped, inst, target, previous)
	} else {
		err = in.putBinary(scoped, target.Name, old)
	}
	if err == nil {
		if err = instance.EnsureRunning(scoped, target.Name); err == nil {
			in.sleep(instance.DefaultSettle)
			err = detailOf(instance.StillRunning(scoped, target.Name, false, 0, nil))
		}
	}
	if err != nil {
		return stranded(fmt.Sprintf("Putting the %s back failed too (%v)", what, err))
	}
	if err := liftDrain(); err != nil {
		return fmt.Errorf("the upgraded helper did not stay up:\n%w\nThe %s was put back and the helper is running again, but its drain file could not be removed (%v): remove %s in it", why, what, err, drainPath)
	}
	return fmt.Errorf("the upgraded helper did not stay up:\n%w\nThe %s was put back and the helper %s is running again, not draining. Nothing else was changed", why, what, target.Label())
}

// drain asks the helper to stop starting work and waits until nothing is running. It leaves the drain in place when it succeeds (the
// caller lifts it after the replacement) and removes it when it gives up.
func (in *Installer) drain(scoped incus.InstanceServer, target Found, opts UpgradeOptions) error {
	in.say("draining %s: it queues and starts nothing new while a running job finishes", target.Label())
	begun := in.now()
	if err := scoped.CreateInstanceFile(target.Name, drainPath, incus.InstanceFileArgs{
		Content: strings.NewReader(""), Type: "file", WriteMode: "overwrite", Mode: 0o600,
	}); err != nil {
		return fmt.Errorf("asking the helper to drain: %w", err)
	}
	giveUp := func(format string, args ...any) error {
		_ = scoped.DeleteInstanceFile(target.Name, drainPath)
		return fmt.Errorf(format, args...)
	}

	reportDeadline := begun.Add(reportWait)
	deadline := begun.Add(opts.DrainTimeout)
	announced := false
	for {
		st, err := in.statusOf(target)
		switch {
		case err == nil && st != nil && st.Draining && !st.WrittenAt.Before(begun):
			if st.Running == 0 {
				in.say("drained: nothing is running (%d queued job(s) wait for after the upgrade)", st.Queued)
				return nil
			}
			if !announced {
				in.say("waiting for %d running job(s) to finish (up to %s)", st.Running, opts.DrainTimeout)
				announced = true
			}
		case !in.now().Before(reportDeadline) && !announced:
			// it has said nothing since: it is not reporting, so there is nothing we can see to wait on
			in.say("the helper has not reported since the drain began, so it cannot be seen to be idle: going on")
			return nil
		}
		if !in.now().Before(deadline) {
			if opts.Force {
				in.say("the drain timed out after %s: going on anyway (--force), which interrupts the running job; its schedule retries the work", opts.DrainTimeout)
				return nil
			}
			return giveUp("the helper is still running a job after %s: wait and try again, or --force to interrupt it (the job is marked failed and its schedule retries the work). The drain has been lifted", opts.DrainTimeout)
		}
		in.sleep(2 * time.Second)
	}
}

// statusOf reads the helper's current status document, or nil if it has none.
func (in *Installer) statusOf(target Found) (*Status, error) {
	all, err := Find(in.Server)
	if err != nil {
		return nil, err
	}
	for _, f := range all {
		if f.Project == target.Project && f.Name == target.Name {
			r := Evaluate(f, in.now())
			return r.Status, nil
		}
	}
	return nil, nil
}

func (in *Installer) findHelper(project, name string) (Found, error) {
	all, err := Find(in.Server)
	if err != nil {
		return Found{}, err
	}
	var match []Found
	for _, f := range all {
		if (name == "" || f.Name == name) && (project == "" || f.Project == project) {
			match = append(match, f)
		}
	}
	switch len(match) {
	case 0:
		return Found{}, fmt.Errorf("no helper found")
	case 1:
		return match[0], nil
	}
	return Found{}, fmt.Errorf("more than one helper found; say which with --project and --name")
}

func (in *Installer) stop(scoped incus.InstanceServer, name string) error {
	op, err := scoped.UpdateInstanceState(name, api.InstanceStatePut{Action: "stop", Force: true, Timeout: 30}, "")
	if err != nil {
		return fmt.Errorf("stopping the helper: %w", err)
	}
	if err := op.Wait(); err != nil {
		return fmt.Errorf("stopping the helper: %w", err)
	}
	return nil
}

// recreate deletes the (stopped) instance and makes it again from image with the same configuration and devices, which is what keeps
// its volumes, its certificate and its entrypoint. Only the image, and what Incus itself records about the old one (volatile.*), differ.
func (in *Installer) recreate(scoped incus.InstanceServer, old *api.Instance, target Found, image string) error {
	cfg := map[string]string{}
	for k, v := range old.Config {
		if !strings.HasPrefix(k, "volatile.") && k != MarkerKey+".image-fingerprint" {
			cfg[k] = v
		}
	}
	cfg[MarkerKey+".image"] = image
	dev := map[string]map[string]string{}
	for k, v := range old.Devices {
		dev[k] = v
	}
	spec := &instance.Spec{Name: target.Name, Image: image, Config: cfg, Devices: dev}

	op, err := scoped.DeleteInstance(target.Name)
	if err != nil {
		return fmt.Errorf("deleting the old helper instance: %w", err)
	}
	if err := op.Wait(); err != nil {
		return fmt.Errorf("deleting the old helper instance: %w", err)
	}
	if err := in.create()(in.Server, spec, target.Project); err != nil {
		return fmt.Errorf("creating the new helper instance: %w", err)
	}
	if inst, _, ok, err := incusapi.LookupInstance(scoped, target.Name); err == nil && ok {
		if fp := inst.Config["volatile.base_image"]; fp != "" {
			spec.Config[MarkerKey+".image-fingerprint"] = fp
		}
	}
	if err := instance.ApplyConfig(scoped, spec); err != nil {
		return fmt.Errorf("configuring the new helper instance: %w", err)
	}
	return nil
}
