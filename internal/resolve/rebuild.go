package resolve

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"github.com/minihci/tink/internal/finding"
	"github.com/minihci/tink/internal/incusapi"
	"github.com/minihci/tink/internal/instance"
	"github.com/minihci/tink/internal/working"
)

// update: rebuild -- converge an image change by rebuilding the
// instance root filesystem onto the new image. Opt-in per instance, OCI app
// containers only. See the design note for the reasoning; the facts below were
// each verified against Incus source or a live daemon:
//   - incus rebuild needs a STOPPED instance, and downloads the image inside
//     the operation, so an un-pulled image means downtime for the whole pull.
//   - it deletes the root volume and then creates the new one: not atomic.
//   - up to Incus 7.5 it does not refresh the oci.* / environment.* keys copied
//     from the old image at creation (see runtimeConfigDiff); from 7.6 nothing of
//     the old image stays in the config (rebuildRefreshesImageConfig).
//   - instance snapshots make it fail; custom-volume snapshots do not.

const (
	UpdateReport  = "report"
	UpdateIgnore  = "ignore"
	UpdateRebuild = "rebuild"
)

// rebuildSlot serializes rebuilds across a whole apply, so two instances are
// never down for a rebuild at once. It is a channel rather than a sync.Mutex so that a rebuild waiting its turn can give up when the run is
// interrupted.
var rebuildSlot = make(chan struct{}, 1)

// lockRebuild waits for the rebuild slot, or for ctx to end, in which case the caller has changed nothing and must not unlock.
func lockRebuild(ctx context.Context) error {
	select {
	case rebuildSlot <- struct{}{}:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("interrupted while waiting for another rebuild to finish; nothing was changed: %w", ctx.Err())
	}
}

func unlockRebuild() { <-rebuildSlot }

// preflight is the read-only part: everything that can be checked before
// anything is pulled, stopped or deleted.
type preflight struct {
	Findings []finding.Finding
}

// errors are the findings that stop a rebuild, warnings the ones that do not.
func (p preflight) errors() []finding.Finding {
	var out []finding.Finding
	for _, f := range p.Findings {
		if f.Severity == finding.Error {
			out = append(out, f)
		}
	}
	return out
}

func (p preflight) warnings() []finding.Finding {
	var out []finding.Finding
	for _, f := range p.Findings {
		if f.Severity == finding.Warning {
			out = append(out, f)
		}
	}
	return out
}

func rebuildPreflight(server incus.InstanceServer, current *api.Instance, r Resource, env *imageEnv) preflight {
	var p preflight
	block := func(reason, format string, a ...any) {
		p.Findings = append(p.Findings, finding.Errorf(reason, "", format, a...))
	}
	warn := func(reason, format string, a ...any) {
		p.Findings = append(p.Findings, finding.Warnf(reason, "", format, a...))
	}

	if current.Type != "container" {
		block(reasonRebuildNotContainer, "update: rebuild supports containers only; %s is a %s", r.Name, current.Type)
		return p
	}
	if current.Config["image.type"] != "oci" {
		block(reasonRebuildNotOCI, "update: rebuild is for OCI app containers; %s was not built from an OCI image (image.type=%q)", r.Name, current.Config["image.type"])
	}

	if names, err := server.GetInstanceSnapshotNames(r.Name); err != nil {
		block(reasonSnapshotsUnlisted, "could not list snapshots of %s: %v", r.Name, err)
	} else if len(names) > 0 {
		block(reasonSnapshotsExist, "%s has instance snapshots (%s); Incus refuses to rebuild an instance that has them -- delete them and snapshot the data volumes instead", r.Name, strings.Join(names, ", "))
	}

	if !hasDataVolume(current.ExpandedDevices) {
		warn(reasonRebuildNoDataVolume, "%s has no attached data volume: a rebuild discards everything written to its root filesystem", r.Name)
	}

	remoteName, ref, _ := strings.Cut(r.Image, ":")
	remote, ok := env.remotes()[remoteName]
	if !ok || remote.Protocol != "oci" {
		block(reasonRebuildImageNotOCI, "image %q is not a ref on a configured OCI remote", r.Image)
		return p
	}

	if rebuildRefreshesImageConfig(server) {
		// nothing of the old image stays in the config, so there is nothing to compare the new image with
	} else if rt, err := env.runtimeConfig(server, remote, ref); err != nil {
		block(reasonRebuildConfigUnread, "could not read the new image's runtime config: %v", err)
	} else if diffs, keys := runtimeConfigDiff(current.Config, r.Config, rt); len(diffs) > 0 {
		block(reasonRebuildConfigChanges, "the new image changes runtime config that a rebuild does not refresh; declare these keys under config: so they are written after the rebuild (%s) -- %s",
			strings.Join(keys, ", "), strings.Join(diffs, "; "))
	}

	if img, err := env.registryImage(server, remoteName, ref); err != nil {
		warn(reasonRebuildImageUnsized, "could not size the new image for the free-space check: %v", err)
	} else if pool := current.ExpandedDevices["root"]["pool"]; pool != "" && img.Size > 0 {
		if res, err := server.GetStoragePoolResources(pool); err != nil {
			warn(reasonRebuildPoolUnread, "could not read free space of pool %q: %v", pool, err)
		} else {
			// Compressed layers expand and the image is cached as well as unpacked
			// into the instance: a generous heuristic, not a measurement.
			need := uint64(img.Size)*3 + 256<<20
			if free := res.Space.Total - res.Space.Used; res.Space.Total > 0 && free < need {
				block(reasonRebuildPoolTooSmall, "pool %q has %d MiB free, the rebuild needs roughly %d MiB", pool, free>>20, need>>20)
			}
		}
	}
	return p
}

// rebuildRefreshesImageConfig says this server's rebuild leaves nothing of the old image in the instance's config. Up to Incus 7.5 the image's
// environment.* and oci.* values were copied into the config when the instance was created and a rebuild left them as they were (seen live on 7.5.1:
// environment.VERSION stayed at the old image's). From 7.6 the environment is read from the image each time the instance starts and is not in the
// config at all, and a rebuild sets the oci.* keys again when they still hold the old image's values (the Incus source of 7.6.0, 7.7.0 and 7.8.0,
// cmd/incusd/instance.go, instanceApplyOCIConfig; no API extension marks it, so the version is what there is to ask). A server whose version cannot
// be read is taken for the older kind: there a rebuild is blocked with a message that says what to declare, which is better than a stale key nobody is
// told about.
func rebuildRefreshesImageConfig(server incus.InstanceServer) bool {
	srv, _, err := server.GetServer()
	if err != nil {
		return false
	}
	major, minor, ok := serverVersion(srv.Environment.ServerVersion)
	return ok && (major > 7 || major == 7 && minor >= 6)
}

// serverVersion reads the first two numbers of an Incus version ("7.8", "7.5.1").
func serverVersion(v string) (major, minor int, ok bool) {
	parts := strings.SplitN(v, ".", 3)
	if len(parts) < 2 {
		return 0, 0, false
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	return major, minor, err1 == nil && err2 == nil
}

// hasDataVolume reports whether any disk device is a custom storage volume
// (a pool and a named source, not a host path). The root disk has no source.
func hasDataVolume(devices map[string]map[string]string) bool {
	for _, dev := range devices {
		if dev["type"] == "disk" && dev["pool"] != "" && dev["source"] != "" && !strings.HasPrefix(dev["source"], "/") {
			return true
		}
	}
	return false
}

// rebuildOps is everything runRebuild does to the outside world, so the
// sequencing and the failure handling can be tested with a fake.
type rebuildOps interface {
	InstanceRunning(name string) (bool, error)
	InstanceSnapshots(name string) ([]string, error)
	PullImage(ctx context.Context, image string) (fingerprint string, err error)
	Stop(name string) error
	Start(name string) error
	Snapshot(name, snapshot string) ([]string, error)
	Rebuild(name, fingerprint string) error
	ApplyConfig(r Resource) error
	// Mark tells the daemon that tink is working on the instance (internal/working), and Unmark that it is done.
	Mark(name string) error
	Unmark(name string) error
}

// runRebuild: pull -> stop -> [snapshot volumes] -> rebuild -> config -> start.
// Config goes on after the rebuild so the new config is always paired with the
// new image. Every failure is recoverable by re-running apply, because drift
// persists until the rebuild succeeds.
//
// A step that is abandoned at its deadline (incusapi.TimeoutError) is not a failed step: it may still be running on the server. So none of the
// recoveries below is done for it (restarting the instance under a snapshot or a rebuild that has not finished is the opposite of recovering), and the
// error says the outcome is unknown, what state the instance may be in, and that `tink plan` shows what the server reached.
//
// The daemon starts a stopped instance that is declared running once that has lasted two minutes, and a rebuild can take longer. So the instance is
// marked (internal/working) before it is stopped, and the mark is cleared when the instance is back in a state the daemon may act on: rebuilt and
// started, or put back as it was. Where the rebuild leaves it stopped on purpose, or does not know what state it is in, the mark stays and ends by
// itself, an hour after it was written.
//
// ctx (Ctrl-C) is honoured only until the instance is stopped: before that nothing has been changed, so the pull (the long step) is
// abandoned and the rebuild stops with "nothing was changed". From the stop on, ctx is not consulted again. A rebuild stopped between its stop and
// its restart would leave the instance down on a root filesystem that is deleted and not yet recreated, which is worse than the wait.
func runRebuild(ctx context.Context, ops rebuildOps, r Resource, now func() time.Time, note func(string, ...any)) error {
	interrupted := func() error {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("rebuild of %s interrupted (nothing was changed): %w", r.Name, err)
		}
		return nil
	}
	if err := interrupted(); err != nil {
		return err
	}
	was, err := ops.InstanceRunning(r.Name)
	if err != nil {
		return fmt.Errorf("checking %s: %w", r.Name, err)
	}
	if snaps, err := ops.InstanceSnapshots(r.Name); err != nil {
		return fmt.Errorf("listing snapshots of %s: %w", r.Name, err)
	} else if len(snaps) > 0 {
		return fmt.Errorf("%s gained instance snapshots (%s) since planning; nothing was changed", r.Name, strings.Join(snaps, ", "))
	}

	if err := interrupted(); err != nil {
		return err
	}
	// Before stopping anything: downtime must not include the download.
	fp, err := ops.PullImage(ctx, r.Image)
	if err != nil {
		return fmt.Errorf("pulling the new image: %w (nothing was changed)", err)
	}
	note("%s/%s: new image %.12s is in the local store", r.Kind, r.Name, fp)
	if err := interrupted(); err != nil {
		return err
	}

	if err := ops.Mark(r.Name); err != nil {
		return fmt.Errorf("marking %s as being worked on, so that the daemon leaves it alone: %w (nothing was changed)", r.Name, err)
	}
	// unmark clears the mark once the instance is back in a state the daemon may act on. A mark that cannot be cleared does no harm but delay: it is said.
	unmark := func() {
		if err := ops.Unmark(r.Name); err != nil {
			note("%s/%s: could not clear the mark that says tink is working on it (%v): the daemon leaves it alone for up to %s", r.Kind, r.Name, err, working.For)
		}
	}
	if was {
		if err := ops.Stop(r.Name); err != nil {
			if abandoned(err) {
				return fmt.Errorf("stopping %s: %w; %s may be stopped, stopping, or still running, and the rebuild went no further", r.Name, err, r.Name)
			}
			unmark()
			return fmt.Errorf("stopping %s: %w (nothing was changed)", r.Name, err)
		}
	}
	restore := func() error {
		if was {
			if err := ops.Start(r.Name); err != nil {
				return err
			}
		}
		unmark()
		return nil
	}

	// After the stop, so the copy is consistent (a live SQLite WAL is not).
	if r.Snapshot {
		snap := "tink-pre-rebuild-" + now().UTC().Format("20060102T150405Z")
		vols, err := ops.Snapshot(r.Name, snap)
		if abandoned(err) {
			return fmt.Errorf("snapshotting volumes: %w; %s is left stopped, not restarted, because the snapshot may still be running; the rebuild went no further", err, r.Name)
		}
		if err != nil {
			if rerr := restore(); rerr != nil {
				return fmt.Errorf("snapshotting volumes: %w; and restarting %s failed too: %v", err, r.Name, rerr)
			}
			return fmt.Errorf("snapshotting volumes: %w (instance restored to its previous state, still on the old image)", err)
		}
		note("%s/%s: snapshotted volumes %v as %s", r.Kind, r.Name, vols, snap)
	}

	if err := ops.Rebuild(r.Name, fp); err != nil {
		if abandoned(err) {
			return fmt.Errorf("rebuild: %w; %s is left stopped, not restarted, because the rebuild may still be running: its root filesystem may be deleted, recreated, or part way between (volumes are intact). "+
				"Re-run apply once tink plan shows the instance has settled", err, r.Name)
		}
		if rerr := restore(); rerr != nil {
			return fmt.Errorf("rebuild failed: %w; %s did not restart (%v) -- its root filesystem may have been destroyed (volumes are intact), re-run apply to retry the rebuild", err, r.Name, rerr)
		}
		return fmt.Errorf("rebuild failed: %w (instance restored to its previous state)", err)
	}

	if err := ops.ApplyConfig(r); err != nil {
		if abandoned(err) {
			return fmt.Errorf("rebuilt onto the new image, but applying config was abandoned: %w; %s is left stopped, not started, because its config may still be being written", err, r.Name)
		}
		return fmt.Errorf("rebuilt onto the new image, but applying config failed: %w; %s was left stopped -- fix and re-run apply", err, r.Name)
	}
	if was {
		if err := ops.Start(r.Name); err != nil {
			return fmt.Errorf("rebuilt and configured, but starting %s failed: %w", r.Name, err)
		}
		note("%s/%s: rebuilt onto %.12s and started", r.Kind, r.Name, fp)
	} else {
		note("%s/%s: rebuilt onto %.12s (left stopped, as it was)", r.Kind, r.Name, fp)
	}
	unmark()
	return nil
}

// abandoned reports whether err is a step given up on at its deadline, whose outcome is therefore not known (as opposed to one that failed).
func abandoned(err error) bool {
	var te *incusapi.TimeoutError
	return errors.As(err, &te)
}

// incusRebuildOps is the real thing. server must already be scoped to the
// instance's project.
type incusRebuildOps struct {
	server incus.InstanceServer
	env    *imageEnv
	// opTimeout, when set, replaces the deadlines (opbounds.go); a field so a test can use a short one.
	opTimeout time.Duration
	// stack is the stack's name, for the applied record the rebuild's config write carries (applied.go).
	stack string
	// project is the instance's project, for the mark: it is a raw request, which the scoped connection does not add the project to.
	project string
}

func (o incusRebuildOps) limit(slow bool) time.Duration { return opLimit(o.opTimeout, slow) }

func (o incusRebuildOps) InstanceRunning(name string) (bool, error) {
	inst, _, err := o.server.GetInstance(name)
	if err != nil {
		return false, err
	}
	return inst.Status == "Running", nil
}

func (o incusRebuildOps) InstanceSnapshots(name string) ([]string, error) {
	return o.server.GetInstanceSnapshotNames(name)
}

// PullImage puts the image into the server's local store (no instance involved) and returns its fingerprint; the rebuild then needs no
// download. The registry is asked for the image's fingerprints first, for the server's architecture, to see whether it is already there;
// if not, the SERVER is told to pull it by reference, with its own tools, so no image data and no tool of ours is involved, from a laptop
// as on the server. (Naming the image by fingerprint instead does not work: the server would try to resolve the hash as a registry name.)
func (o incusRebuildOps) PullImage(ctx context.Context, image string) (string, error) {
	remoteName, ref, _ := strings.Cut(image, ":")
	if o.env == nil {
		return "", errors.New("no registry access")
	}
	remote, ok := o.env.remotes()[remoteName]
	if !ok || len(remote.Addrs) == 0 {
		return "", fmt.Errorf("%q is not a configured OCI remote", remoteName)
	}
	reg, err := o.env.registryImage(o.server, remoteName, ref)
	if err != nil {
		return "", err
	}
	// The store may hold it under either derivation of the fingerprint: an image pulled before the server was upgraded to 7.7 kept the one
	// it had (ociFingerprint). The one it is found under is the one the rebuild must name.
	for _, fp := range reg.fingerprints() {
		_, _, local, err := incusapi.LookupImage(o.server, fp)
		if err != nil {
			// Not "not local": pulling on a lookup that merely failed would hide the real problem behind a second one.
			return "", fmt.Errorf("checking whether the image is already local: %w", err)
		}
		if local {
			return fp, nil
		}
	}
	// The server pulls from the address it is given, and the API has no other place for a credential: as `incus launch` does, send the
	// address with the credentials the remote's helper supplies written into it.
	authed, err := o.env.authedRemote(remote)
	if err != nil {
		return "", fmt.Errorf("remote %q: %w", remoteName, err)
	}
	addr := authed.Addrs[0]
	// The one call in a rebuild that is cancelled, not just abandoned, at its deadline: the pull changes no instance, so there is nothing to leave half done.
	limit := o.limit(true)
	pullCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	// The deadline cannot be taken from pullCtx for the request: a client call that is not an operation has no context to end.
	op, err := incusapi.Bounded(limit, "pulling "+image, func() (incus.Operation, error) {
		return o.server.CreateImage(api.ImagesPost{Source: &api.ImagesPostSource{
			ImageSource: api.ImageSource{Protocol: "oci", Server: addr, Alias: ref},
			Mode:        "pull",
			Type:        "image",
		}}, nil)
	})
	if err != nil {
		if abandoned(err) {
			return "", pullTimeout(image, limit)
		}
		return "", scrubCredentials(err, addr)
	}
	// Ending pullCtx makes the client cancel the server's download as well. That is safe here: the pull changes no instance.
	if err := op.WaitContext(pullCtx); err != nil {
		if errors.Is(pullCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			return "", pullTimeout(image, limit)
		}
		return "", scrubCredentials(err, addr)
	}
	fp, _ := op.Get().Metadata["fingerprint"].(string)
	if fp == "" {
		return "", errors.New("the server pulled the image but did not say its fingerprint")
	}
	return fp, nil
}

// pullTimeout is the error of a pull that did not finish in time and was cancelled.
func pullTimeout(image string, after time.Duration) error {
	return fmt.Errorf("%w: pulling %s did not finish within %s, so it was cancelled (a pull changes no instance, so nothing is left running)", incusapi.ErrTimeout, image, after)
}

func (o incusRebuildOps) Stop(name string) error {
	return incusapi.BoundedDo(o.limit(false), "stopping "+name, func() error {
		op, err := o.server.UpdateInstanceState(name, api.InstanceStatePut{Action: "stop", Timeout: 60}, "")
		if err != nil {
			return err
		}
		return op.Wait()
	})
}

func (o incusRebuildOps) Start(name string) error {
	return instance.EnsureRunningWithin(o.server, name, o.limit(false))
}

// Snapshot snapshots every custom volume attached to the instance.
func (o incusRebuildOps) Snapshot(name, snapshot string) ([]string, error) {
	inst, err := incusapi.Bounded(o.limit(false), "reading "+name, func() (*api.Instance, error) {
		inst, _, err := o.server.GetInstance(name)
		return inst, err
	})
	if err != nil {
		return nil, err
	}
	var done []string
	for _, dev := range inst.ExpandedDevices {
		pool, src := dev["pool"], dev["source"]
		if dev["type"] != "disk" || pool == "" || src == "" || strings.HasPrefix(src, "/") {
			continue
		}
		err := incusapi.BoundedDo(o.limit(true), "snapshotting volume "+pool+"/"+src, func() error {
			op, err := o.server.CreateStoragePoolVolumeSnapshot(pool, "custom", src, api.StorageVolumeSnapshotsPost{Name: snapshot})
			if err != nil {
				return err
			}
			return op.Wait()
		})
		if err != nil {
			return done, fmt.Errorf("volume %s/%s: %w", pool, src, err)
		}
		done = append(done, pool+"/"+src)
	}
	return done, nil
}

func (o incusRebuildOps) Rebuild(name, fingerprint string) error {
	return incusapi.BoundedDo(o.limit(true), "rebuilding "+name, func() error {
		op, err := o.server.RebuildInstance(name, api.InstanceRebuildPost{Source: api.InstanceSource{Type: "image", Fingerprint: fingerprint}})
		if err != nil {
			return err
		}
		return op.Wait()
	})
}

// Mark and Unmark write and clear the mark with a merge of the one key: nothing else on the instance is read or written, and its state is not touched.
func (o incusRebuildOps) Mark(name string) error {
	return incusapi.BoundedDo(o.limit(false), "marking "+name, func() error {
		return incusapi.PatchInstanceConfig(o.server, o.project, name, working.Mark(nil, time.Now()))
	})
}

func (o incusRebuildOps) Unmark(name string) error {
	return incusapi.BoundedDo(o.limit(false), "clearing the mark on "+name, func() error {
		return incusapi.PatchInstanceConfig(o.server, o.project, name, working.Clear())
	})
}

func (o incusRebuildOps) ApplyConfig(r Resource) error {
	return instance.ApplyConfig(o.server, &instance.Spec{Name: r.Name, Config: r.Config, Devices: r.Devices, OwnedConfigPrefixes: ownedConfigPrefixes, OpTimeout: o.limit(false), StaleApplied: staleAppliedOf(r, o.stack)})
}
