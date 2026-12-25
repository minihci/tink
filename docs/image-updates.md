# Image updates: drift, blocking, and `rebuild`

`tink plan` and `tink plan apply` used to treat an instance's `image:` as
create-only. Change the tag in the YAML and `plan` said "no changes",
`apply` exited 0, and the old image kept running. Worse, if the same edit
also changed `config:`, `apply` wrote the new config onto the old image
and, with `restart: true`, restarted it into that mismatch.

Now `plan` compares the image each instance was built from with the image
its YAML asks for, and each instance says what `apply` may do about a
difference. This document is the user-facing description. For the
reasoning behind the shape of it, see [Why these rules](#why-these-rules).

## What `plan` reports

An instance whose image matches its YAML plans exactly as before. One whose
image does not match is reported as drift, and its disposition depends on
its `update` policy (below):

```
instance/ha: BLOCKED []
    drift: image: "ghcr.io/home-assistant/home-assistant:2026.9.4" resolves to abc1634ab347, but the instance was built from 7d7a19271ad2 (ghcr.io/home-assistant/home-assistant:2026.9.1)
    blocked: image drift with update: report -- nothing on this instance is changed (set update: ignore to accept it, or update: rebuild to converge it)
```

The four dispositions an instance can have are `no changes`, `would update`
(config or devices only), `would REBUILD`, and `BLOCKED`.

**How drift is decided.** The comparison is between *fingerprints*, not
between the text of two image references. For an OCI image Incus derives
the fingerprint from the image's layer digests (and, from Incus 7.7 on, from
the digest the reference names as well), so it identifies content,
and it is recorded on the instance as `volatile.base_image`. `plan` asks the
registry what the YAML's reference resolves to now (tink asks the registry
itself, for the architecture the *server* runs, so a laptop gets the server's answer:
[remote.md](remote.md#image-remotes-need-no-setup)) and compares the result. Two references for
the same bytes (`:2` and `:2.1.2-alpine`, or `library/x` and `x`, or a tag
and a digest) are therefore not drift, and a floating tag such as `:stable`
whose content has moved *is*.

Incus changed the derivation in 7.7, and a server that is upgraded keeps the
fingerprints it gave before. So tink works out both for what the registry
serves, and an instance is current if its `volatile.base_image` is either.
Two things follow on a server from 7.7 on. A tag that was published again is
a new image to Incus even when the layers for the server's architecture are
the same (the digest the tag names changed), so `plan` reports it as drift.
And a tag and the digest of one architecture's image are two images to
Incus; a tag and the digest that tag names (what a registry shows for it)
are still one. Measured on Incus 7.8 (L-2026-12-24).

One shortcut avoids the lookup: a digest-pinned reference whose digest the
instance already records is a conclusive match.

`--offline` (on both `plan` and `plan apply`) skips every registry lookup.
An image that cannot then be verified is handled by policy: a warning under
`report` and `ignore`, a block under `rebuild`. The same applies when a
lookup fails for any other reason. Local aliases (images imported with
`kind: image`) are compared by alias fingerprint and never need the
registry. Images from simplestreams or other non-OCI remotes are not
compared at all.

## `update`

An instance-only field. It says what `apply` may do when the instance's
image no longer matches the YAML.

| Value | Confirmed drift | Cannot verify the image |
|---|---|---|
| `report` (default) | The instance is **BLOCKED**. Nothing on it is changed, including config, devices and restarts. | Warning only. The instance is otherwise applied as usual. |
| `ignore` | Shown as a warning. Config and devices still apply. | Warning only. |
| `rebuild` | Converged by rebuilding the root filesystem (next section). | **BLOCKED.** `apply` will not rebuild an image it cannot verify. |

The default is `report` because a half-applied edit is the worst outcome:
with `report`, a YAML change either takes effect on an instance entirely or
not at all. Set `ignore` on an instance whose image you deliberately manage
some other way.

A second field, `snapshot`, applies only with `rebuild`; see below.

## Pinning an image by digest

`rebuild` requires a digest-pinned image: `remote:repo:tag@sha256:...`. The
tag is cosmetic (Incus drops it when a digest is present); the digest is what
is pulled. Get one with any tool that shows an image's digest. tink does not need any of them (it asks the registry itself), but one is the
easiest way to read the digest to paste in, for example `skopeo`, which ships in the Incus package:

```
/opt/incus/bin/skopeo inspect --format '{{.Digest}}' docker://ghcr.io/home-assistant/home-assistant:2026.9.4
sha256:3e6710a7ab2a61311d9d899b719f6c3657791c63e8f4942cec4ebc42401d6b76
```

or `crane digest ghcr.io/home-assistant/home-assistant:2026.9.4`.

For a multi-arch image this is the digest of the index, which is what you
want. A pin cannot move, so the target of a rebuild is exactly what you
reviewed.

## Rebuilding: `update: rebuild`

```yaml
kind: storage-volume
name: ha-config
pool: default
---
kind: instance
name: ha
image: ghcr:home-assistant/home-assistant:2026.9.4@sha256:3e6710a7ab2a61311d9d899b719f6c3657791c63e8f4942cec4ebc42401d6b76
update: rebuild
snapshot: true
profiles:
  - default
devices:
  config:
    type: disk
    pool: default
    source: ha-config
    path: /config
```

`rebuild` replaces the instance's root filesystem with the new image and
keeps everything else: its config, its devices (so its static address), and
every custom volume attached to it. It is only for instances whose state
lives in volumes.

**What it is limited to.** Containers built from OCI images. A VM is refused
at load time, because for a VM the root disk is the whole operating system and
its data. The image must be digest-pinned, and the instance must not set any
`snapshots.*` key in `config:` (see below).

**The sequence.** Everything that can be checked read-only is checked first,
before anything is pulled, stopped or deleted:

1. **Preflight.** The instance is a container built from an OCI image; it has
   no instance snapshots; on a server older than Incus 7.6, the new image's
   runtime config does not change in a way a rebuild would leave stale (see
   next section); the pool has room
   (a heuristic of three times the compressed image plus 256 MiB). Any failure
   here is a block, and `plan` shows it.
2. **Pre-pull.** The pinned image is copied into the local image store while
   the instance is still running, so downtime does not include the download.
3. **Mark and stop.** The instance is marked as being worked on
   (`user.tink.outcome.working`, [drift.md](drift.md#while-tink-itself-is-working-on-an-instance)),
   so that the daemon, which starts a stopped instance that is declared running
   after two minutes, leaves this one alone. Then it is stopped, if it was running.
4. **Snapshot volumes**, if `snapshot: true`: every custom volume
   attached to the instance is snapshotted as `tink-pre-rebuild-<UTC time>`.
   This is after the stop, so the copy is consistent.
5. **Rebuild** from the local image.
6. **Apply config and devices** from the YAML, so new config is always paired
   with the new image.
7. **Start**, only if it was running before, and remove the mark. A rebuild
   that fails and puts the instance back as it was removes the mark too; one
   that leaves the instance stopped, or in a state nobody is sure of, leaves the
   mark, which ends by itself an hour after it was written.

Rebuilds run one at a time across a whole apply, so two instances are never
down for a rebuild at once. A rebuild does not restart or touch other
instances, including ones that depend on it.

**Ctrl-C during a rebuild.** Before step 3 nothing has been changed, so the first
Ctrl-C ends the wait for the pull (the server's download is cancelled with it),
or the wait for another rebuild's turn, and the rebuild stops with `nothing was
changed`. From step 3 on it is not interrupted: a rebuild stopped between the
stop and the start would leave the instance down on a root filesystem that is
deleted and not yet recreated, so the rebuild runs to its end (a second Ctrl-C
still kills the process). Re-run `plan apply` after either: the drift is still
there until a rebuild succeeds.

Run live (Incus 7.8, L-2026-12-24, the lab server, a digest-pinned nginx moved
to a newer digest and back, with the helper correcting drift under a narrowed
certificate): the rebuild ran to its end in about four seconds from the mark to
the start, the mark was written before the stop and removed after the start, and
the next plan said `no changes`. With tink frozen for 200 seconds in the middle,
the instance stopped and marked, the daemon reported it as skipped ("tink is
working on it") and did not start it.

Run live (Incus 7.5.1, tink 22db2a2, 2026-10-20, a disposable host, a digest-pinned
OCI instance moved to a newer digest): Ctrl-C during the pull printed `nothing was
changed`, exited non-zero and left the instance running; Ctrl-C during the stop, and
again during the rebuild itself, let the rebuild run to its restart, and the next
plan said `no changes`. Two Ctrl-Cs killed the process; in that run the instance was
already on the new image and running. See the 2026-10-20 updates in
[`resolver-architecture.md`](resolver-architecture.md).

**A server that stops answering during a rebuild.** Every call of a rebuild has a
deadline (five minutes for the stop, config and start; thirty for the volume
snapshot and the rebuild itself; thirty for the pull, which is cancelled).
For the pull, the rebuild stops with `nothing was changed`. For any later step the
deadline only stops waiting: the server may still be stopping, snapshotting or
rebuilding, so tink does **not** restart the instance (that would run it under an
unfinished rebuild), says the outcome is unknown, and leaves the instance as it is.
Run `tink plan` to see what the server reached before applying again. These
deadlines have not been reached in a live run (that needs a server that has stopped
answering). See [`resolver-architecture.md`](resolver-architecture.md).

**What a rebuild discards.** Everything written to the instance's root
filesystem. When a rebuild is planned for an instance with no attached data
volume, `plan` warns, since the rebuild would then lose all of its state. Files placed by `kind: file`
resources are put back in the same `apply`: the file resource is planned after
the instance, finds the file missing or reverted, and pushes it again.

**Measured** on a Mac Pro 6,1, rebuilding Home Assistant 2026.9.1 to 2026.9.4
and back with the image already pulled: about 13 seconds of unavailability
end to end, including Home Assistant's own start.

### The runtime-config check

**This check is for servers older than Incus 7.6.** Up to Incus 7.5, when Incus
creates an instance from an OCI image it copies the image's entrypoint, working
directory, user and environment into the instance's config (`oci.entrypoint`,
`oci.cwd`, `oci.uid`, `oci.gid`, `environment.*`), and `incus rebuild` does
**not** refresh them: after a rebuild they would still describe the old image
(seen live on 7.5.1). From Incus 7.6 the environment is read from the image each
time the instance starts and is not in the config at all, and a rebuild sets the
`oci.*` keys again where they still hold the old image's values (read in the
Incus source of 7.6.0, 7.7.0 and 7.8.0; seen live on 7.8, where an instance has
no `environment.*` key of the image's and a rebuild went through with a changed
`NGINX_VERSION`). There is nothing left to go stale, so tink asks the server for
its version and does not make the check from 7.6 on. A server that does not say
its version is treated as an older one.

On an older server, before a rebuild, tink reads the new image's runtime config
and compares it with the instance. For any difference in a key the YAML does not declare, the
instance is **BLOCKED**:

```
instance/mqtt: BLOCKED: the new image changes runtime config that a rebuild does not
refresh; declare these keys under config: so they are written after the rebuild
(environment.VERSION, environment.DOWNLOAD_SHA256) -- environment.VERSION: instance has
"2.1.1", new image wants "2.1.2"; ...
```

To proceed, declare those keys under `config:`. tink applies config after the
rebuild, so they take effect:

```yaml
config:
  environment.VERSION: "2.1.2"
  environment.DOWNLOAD_SHA256: "fd905380691ac65ea5a93779e8214941829e3d6e038d5edff9eac5fd74cbed02"
```

Images that stamp a version into the environment (the official Mosquitto image
does) will need this on every upgrade. Home Assistant 2026.9.1 and 2026.9.4
have identical runtime config, so nothing is needed there. An image that runs
as a named, non-numeric user cannot be checked without its filesystem; declare
`oci.uid` and `oci.gid` to proceed.

### When it goes wrong

A rebuild is not atomic: Incus deletes the old root volume before creating the
new one. Because `apply` is stateless and `image.*` is only updated after a
successful rebuild, every failure below is recovered by fixing the cause and
running `apply` again.

| Fails at | What is left | What tink does |
|---|---|---|
| Preflight, or pre-pull | Nothing changed | Error; the instance keeps running |
| Stop | Nothing changed | Error |
| Volume snapshot | Instance intact, on the old image | Restarts it; error |
| Rebuild | Usually intact (Incus refused before deleting anything). If it failed after the old root was deleted, the **root filesystem is gone**; volumes are intact | Tries to restore the instance's previous run state. If it cannot restart, the error says the root may have been destroyed. Either way, re-run `apply` to retry the rebuild |
| Config update | New image, config incomplete | Left stopped; error. Fix and re-run `apply` |
| Start | New image and config | Error |

### Rolling back

Rollback is a procedure, not a command. With `snapshot: true` the volumes
were snapshotted immediately before the rebuild:

```
incus stop <instance>
incus storage volume snapshot restore <pool> <volume> tink-pre-rebuild-<time>
```

then put the previous digest back in the YAML and run `tink plan apply`. That is
another rebuild, and the runtime-config check applies in the reverse direction
too. Restoring discards whatever the volume received since the snapshot.

Snapshots are the reason `rebuild` rejects `snapshots.*` config. Incus refuses to
rebuild an instance that has *instance* snapshots, and a scheduled instance
snapshot would put one there again. Snapshot the data volumes instead;
volume snapshots do not block a rebuild.

## Exit status

`tink plan apply` ends with one summary line and exits with status 3 if it left
anything unconverged:

```
summary: 3 converged, 0 changed, 1 blocked, 0 failed
Error: 1 resource(s) not converged (BLOCKED or SKIPPED, see above)
```

An exit status of 0 therefore means converged. Specifically:

- A **blocked** instance is not changed at all, and `apply` carries on with
  everything else.
- A `file` or `exec` resource that targets a blocked instance is **SKIPPED**
  and counted as blocked: it lives inside something that is not converged.
- A resource that merely `depends_on` a blocked instance still runs; that
  dependency means "must exist first", not "must be current".
- A resource that **fails** stops the apply after its level, as before, and the exit status is 1. If several resources in that level fail, every error is printed, one per line, in the level's order.
- `tink plan` is read-only, ends with a `summary:` line of its own, and says with its exit status what it found: 0 for no changes, 2 when `apply` would change something, 3 when anything is BLOCKED (also when there are changes besides).

The statuses of both commands:

| | `tink plan` | `tink plan apply` |
|---|---|---|
| 0 | the server matches the stack | converged |
| 1 | a failure (a file that does not load, a server that does not answer) | a failure |
| 2 | `apply` would create, update, rebuild or delete something | |
| 3 | something is BLOCKED | something was left BLOCKED or SKIPPED |
| 4 | | converged, and what the stack no longer declares was not deleted: nobody said yes ([ownership.md](ownership.md#removing-what-is-no-longer-declared)) |

## Limits

- Containers from OCI images only; no VMs.
- Profiles are not covered. A changed `kind: profile` still alters the
  effective config of every instance that uses it, blocked ones included.
- tink does not restart dependents of a rebuilt instance, and does not expire
  or prune `tink-pre-rebuild-*` snapshots.
- The runtime-config read reaches the registry as the lookup does (the login
  in the remote's URL or from its credentials helper, else the Docker login,
  else anonymously; see [remote.md](remote.md)). A registry that refuses it
  produces an error, which blocks a rebuild.
- Mutable tags: for `report` and `ignore`, `plan` sees content that moved under
  a floating tag; `rebuild` deliberately requires a digest instead.

## Why these rules

Each of these was checked against the Incus source or a live daemon.

- **`image.id` is not an identity.** It is a property of the cached image
  *record*, set by whichever pull first created that content, as typed then.
  Three instances created from the same bytes by a tag, a digest, and a tag plus
  digest all report the same `image.id`, and it can keep or drop Docker Hub's
  `library/` prefix. Comparing it as text gives false positives and false
  negatives. The fingerprint (`volatile.base_image`) is what identifies content.
- **`incus rebuild` needs a stopped instance and downloads inside the
  operation.** Without a pre-pull, downtime includes the whole download.
- **It deletes before it creates** (`rebuildCommon`), hence the failure table.
- **Up to Incus 7.5 it does not refresh the `oci.*` and `environment.*` keys**
  copied at creation, hence the runtime-config check there. From 7.6 it does
  (`instanceApplyOCIConfig` in the Incus source), and the environment is not
  copied at all.
- **Instance snapshots make it fail; custom-volume snapshots do not.**
- **Files pushed to the root filesystem do not survive it.**
