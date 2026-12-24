# Volume backup

Every `kind: storage-volume` should answer one question in its YAML: **how is
this backed up?** The point is to ask the question while writing the stack, not
at restore time.

**Status: a volume that doesn't answer gets a warning, not an error.** That keeps
stacks written before this field applying unchanged. The intent is to promote it
to BLOCKED (the way image drift is) once the feature has matured.

The snapshot policy below is **tier 1**: local, Incus-native snapshots, a rollback aid. Copies to other pools and servers
([Copies and 3-2-1](#copies-and-3-2-1)) are what protect against losing the disk. See [Not covered](#not-covered)
for what each does and doesn't protect against.

## Declaring it

Scheduled snapshots:

```yaml
kind: storage-volume
name: immich-library
backup:
  snapshots:
    schedule: "0 3 * * *"   # cron (5 fields) or @hourly/@daily/@midnight/@weekly/@monthly/@annually/@yearly
    retain: 14d             # Incus expiry syntax: "14d", "1w 3d", "6m"; units S M H d w m y
```

Or an explicit opt-out, with the reason (required, so a skipped backup is a
visible decision rather than an omission):

```yaml
kind: storage-volume
name: immich-model-cache
backup:
  none: regenerable -- models re-download on first use
```

`snapshots` and `none` are mutually exclusive, and one of them is required
*inside* a `backup:` block. Both `schedule` and `retain` are required:
a schedule with no expiry fills the pool forever, and Incus reads a zero expiry
as "never expires", so `0d` is rejected too. Malformed blocks fail at load time.

## Copies and 3-2-1

Snapshots on the live pool are a rollback aid, not a backup: they die with the disk. A real backup
is **3-2-1**: three copies of the data (the live volume plus two), in at least two distinct failure
domains, at least one of them off-site. You declare where copies go as `kind: backup-target`
resources, and each volume says which targets it copies to:

```yaml
kind: backup-target
name: macpro
location: other-host        # same-host | other-host | offsite -- your claim; tink cannot verify it
engine: incus               # the only engine so far: replicate with Incus itself
remote: macpro              # an Incus remote (another server)...
---
kind: backup-target
name: nas
location: other-host
engine: incus
pool: nas                   # ...or another storage pool on this server (e.g. the truenas driver)
---
kind: storage-volume
name: immich-library
backup:
  snapshots: {schedule: "0 3 * * *", retain: 14d}    # rollback aid, does not count as a copy
  copies:
    - {target: macpro, schedule: "0 4 * * *", retain: 30d}
    - {target: nas,    schedule: "0 5 * * *", retain: 30d}
  verify: weekly            # daily | weekly | monthly: how stale a verification may get before `plan` warns; run it with `tink backup verify`
```

`copies` can be used with or without `snapshots`; `none` excludes all of them. A target needs `remote`
(another Incus server) or `pool` (another pool on this server), and may name both.

**What `plan` says.** For each volume that is not `none`, `plan` counts the copies and warns when 3-2-1
is not met, naming the missing leg:

```
warning: 3-2-1 not met (2 of 3 copies; snapshots on the live volume's pool do not count). Missing: 1 more copy in another failure domain; an off-site copy (no copy's target is declared location: offsite)
```

A *failure domain* is the live volume's pool, or a target's remote server and pool, or its other local
pool. A copy on the live volume's own pool is flagged and not counted. Two copies on the same remote and
pool count as one domain. A reference to a `target` that does not exist is a **hard error** at load time,
because a typo would otherwise silently drop a backup leg.

The 3-2-1 check judges the *declaration*. Whether copies are actually happening is a separate signal: see
[Running the copies](#running-the-copies) below, and the "has never run" / "is overdue" warnings.

Like the missing-`backup:` warning, the 3-2-1 warning is meant to become an error later.

## Running the copies

```
tink backup run [VOLUME...] [--due] [--dry-run] [-f FILE]
```

For each volume that declares `copies` (or only the named ones), and each of its targets, `run`:

1. takes a **snapshot** of the volume: a consistent point in time (`tink-copy-<UTC time>`, with a 24h expiry as a safety
   net, and removed again when the copy is done);
2. copies **that snapshot** into a **new volume** on the target pool, `VOLUME-bk-<UTC time>`: a *restore point*;
3. stamps the source volume (`user.tink.outcome.backup.copy.<target>.copied-at` and `.volume`; `copied-at` is when the copy succeeded, as an RFC 3339 UTC instant to the whole second);
4. **prunes** that volume's restore points older than the copy's `retain`, always keeping the newest.

A target is either another **storage pool on this server** (another disk, or the Incus `truenas` driver) or an **Incus remote**
(another server). If a copy fails, the others still run and the exit status is non-zero.

### Remote targets

`remote:` is the name `incus remote add` gave the other server. Tink does **not** store credentials, and by default no addresses either (a
stack may [say where the server is](#saying-where-the-server-is-optional), as an opt-in): it opens that
remote the way the `incus` command does, from the Incus client configuration of the user running tink (`~/.config/incus`, or
`$INCUS_CONF`; under `sudo` that is *root's*, so add the remote as root). The remote's **project** is the one configured for the
remote (`incus remote add NAME URL --project tink-backup`), and its pool is `pool:` on the target, default `default`.

**Run by the helper**, the remote has to be in the *helper's* client configuration, not yours: see
[Copying to another Incus server](helper.md#copying-to-another-incus-server) for `tink helper remote add`.

```
incus remote add homelabvps https://127.0.0.1:18444 --project tink-backup   # as the user that runs tink
```

- **The data is relayed through tink.** Neither server has to reach the other, only the machine running tink has to reach the
  remote, so an SSH tunnel is enough (`ssh -N -L 18444:<remote's Incus address>:9443 host`, with the remote added at `127.0.0.1:18444`).
  Pull mode needs the far server to dial back to this one and push mode needs this one to reach the far one's own advertised
  address; both break behind NAT or through a tunnel, and a restricted project refuses pull anyway.
- **A cut-off copy is never a backup.** The restore point carries its markers only once the copy has *completed*. A copy that dies
  part way (the tunnel drops, the disk fills) is deleted; if even that fails, the error names the volume to delete by hand, and
  because it has no markers tink will never list, prune, restore or verify from it.
- **Several source servers can share a target.** Each restore point records the server it was made on (`user.tink.outcome.backup.copy-server`, the
  server's name: its host name unless configured otherwise), and **pruning only ever removes points the pruning server made** (points from
  before this marker existed count as that server's own). Two servers copying a volume of the same name into one remote pool therefore cannot
  delete each other's backups, and `backup run` says when it sees another server's points and leaves them alone. Restore still sees **all**
  of them, so a rebuilt host, under whatever name, finds its predecessor's backups; it says when the point it used was made by another server.
  Separate projects are still tidier, but no longer needed for safety.
- **Restore and verify `--from` a remote** pull the restore point back through tink the same way, and need nothing but the remote.
- **Trust scoped to a project may not be enforced.** An Incus *restricted* client certificate is limited to its projects only if the
  server's authorization lets Incus's own check run. A server that routes `authorization.client.tls-restricted` through a custom
  scriptlet that returns `True` gives that certificate full access. Keep `tls-restricted` on Incus's built-in `tls` check.
  Check what the remote lets the certificate see (`incus project list REMOTE:`) before relying on it.

#### Saying where the server is (optional)

The bare name is the default, and a stack that says nothing about the server can live in a public repository: nothing in it names a machine.
A stack that would rather describe the server itself can add the public half of it, **both together**: the server's address and the SHA-256
fingerprint of its certificate (`certificate_fingerprint` in `incus info` on that server). An address on its own is refused when the stack is
read, because it would mean trusting whatever answers there the first time.

```yaml
kind: backup-target
name: offsite
location: offsite
engine: incus
remote: homelabvps
pool: backups
address: https://203.0.113.7:8443     # optional, and only with fingerprint ("host" or "host:port" also work; the port defaults to 8443)
fingerprint: 0f3a9c2d7b6e4180...      # optional, and only with address (upper case and colons are fine)
```

- **What it changes:** the commands tink prints. `tink plan` and `tink plan apply` already warn about a copy to a remote the helper does not have; with
  this they also give the exact `tink helper remote add NAME ADDRESS --fingerprint FP` for a server that already trusts the helper's certificate. A
  local `tink backup run`, `restore` or `verify` that finds no remote of that name in your Incus client configuration says to add it with
  `tink remote add NAME ADDRESS --fingerprint FP`.
- **What it does not change:** copies still go by the remote's *name*. Neither field is written to the volume with the copy policy (the helper does
  not read them, and the policy stays protocol 1), and nothing is added to any client configuration for you.
- **Trust is still one step you take.** The other server has to trust the certificate of whoever connects. A server that does not yet trust it needs
  a token made on that server (`incus config trust add NAME`), which carries its own address and fingerprint, so a stack gains little there; the opt-in
  earns its keep for a server that already trusts the machine, and for saying in one place which server a name means.
- **Anything in the stack is as public as the stack.** An address is not a credential, but if the repository is public, so is where your server is.
  Leave both out and nothing about the server is published.

### How copies are kept and retried

**Why a new volume each time, and not one target volume refreshed with `incus storage volume copy --refresh`?** Because a refresh
makes the target *mirror* the source's snapshots. Tested on two TrueNAS-backed pools: when the source pruned a snapshot, the next
refresh deleted it from the target as well (even with `--refresh-exclude-older`), and refreshing from a snapshot deleted the target's
own snapshots. A mirror cannot keep a longer history than its source, and, worse, it **propagates a deletion or damage on the source into
the backup**. With one independent volume per run, nothing that happens to the source can reach an existing restore point. The price
is a **full copy per run** (space and time proportional to the volume); incremental transfer is future work.

**What tink will and won't delete.** Restore points carry markers (`user.tink.outcome.backup.copy-of`, `-at`, `-target`, `-server`) naming
exactly the volume (project, pool and name) they back up and the server it lived on. Pruning and restoring consider **only** volumes with
the marker for the volume in question: a volume tink did not make, a lookalike name, another volume's restore point, or one whose marker it
cannot read is never touched. **Pruning goes further: only points made by the server doing the pruning**, and "never the newest" means the
newest of that server's own.

**A copy that never finished.** A copy is marked **in progress** (`user.tink.outcome.backup.copy-partial-of` and `copy-partial-started-at`, a *different* key from a restore
point's) from the moment its volume is created on the target, and the mark is swapped for the restore point's markers only when the copy has completed. So
a copy that is cut off, or whose tink was killed, or whose host lost power, is **never** listed, restored from, verified or counted as the newest backup. It
is not deleted at once either, because tink cannot tell a dead copy from one still running: on a later run, `backup run` removes volumes that carry this tink's
in-progress mark **for this volume**, started by this server, **more than 7 days ago**, and says so (`removed 1 abandoned partial cop(ies)`). It never removes
a volume that also carries a restore point's mark, one without the mark (a look-alike name included), another server's, or a younger one. The grace is long
because a large volume over a slow link takes long, and removing a copy still going would be worse than keeping a dead one a few days. (A copy made *inside*
one Incus server keeps running even if tink is killed, so what is left is often a complete but unmarked copy; it is removed anyway, since a newer one exists by
then and an unverified one is not a backup.)

**One copy at a time.** Within a process, the same copy (the same volume to the same target) never runs twice at once: the second is
refused as "already running" and is not counted as a failed copy. This guard is per process: a `tink backup run` on a laptop and a scheduled
run on the server are different processes, and nothing yet stops both copying the same volume at the same moment (it is wasteful, not unsafe:
each makes its own restore point).

**When a copy fails.** The source volume is marked with when the last attempt failed (`failed-at`, which moves with every attempt), when the
run of failures began (`failing-since`, set by the first failure and kept through the retries) and how many attempts in a row have failed
(`failures`), all under `user.tink.outcome.backup.copy.<target>.`; a success removes all three. **No reason is stored**: errors from Incus and its
drivers can echo credentials, and a volume's config is the wrong place for that, so the reason is only in the output of the run that
failed. `plan` says the copy is failing (or "has never succeeded"). With `--due`, a failing copy is **not retried every time the command
is called**: it waits `5 minutes x 2^(failures-1)`, but never longer than the copy's own schedule interval (an hourly copy retries at
least hourly), and says so:

```
lib -> dead: backing off after 2 failed attempt(s), next try after 2026-10-07 00:56 MDT
lib -> nas: not yet due, next at 2026-10-07 01:00 MDT
```

A run you ask for by name (`tink backup run lib`) ignores the backoff: you asking is not a scheduler retrying. A copy that succeeded but
could not prune older restore points is **not** a failed copy (the restore point exists and the source is stamped); its error says so and
the copy is not put into backoff.

**`--due`** runs only the copies whose `schedule` has come round since their last success (by the stamp), so cron or a timer can call
`tink backup run --due` every few minutes, or `tink daemon run --jobs DIR` does it for you ([daemon-jobs.md](daemon-jobs.md)).
Until something calls it, `plan` warns
that a copy "has never run" or "is overdue" (the schedule's next time after the last success plus a grace of a quarter of the
interval, between 10 minutes and 6 hours). **`--dry-run`** says what would happen and changes nothing.

## Where the policy lives

The YAML is where you write the intent. `tink plan apply` also writes what it means onto the volume, so the volume says what is to happen to it, and
whatever runs the copies (the daemon's scheduler) needs no copy of your stack:

| What | Where it lives | Written by |
|---|---|---|
| Snapshot `schedule` and `retain` | Incus's own keys `snapshots.schedule` and `snapshots.expiry` (Incus enforces them) | `apply` |
| The copy policy: `copies` (each target resolved inline), `verify` | one key, `user.tink.intent.backup.policy`, a one-line JSON document | `apply` |
| Which stack applied the volume | `user.tink.intent.stack`, the name from the stack's `kind: stack` document (below); the same ownership stamp every kind tink creates carries ([ownership.md](ownership.md)) | `apply`, when it creates the volume; `apply --adopt` for one that exists |
| What has happened: copies, failures, verifications | `user.tink.outcome.backup.copy.<target>.*`, `.verified-*` stamps on the volume | `backup run`, `backup verify` |
| What a restore point is | `user.tink.outcome.backup.copy-*` markers on the restore point | `backup run` |

```
$ incus storage volume get immich-library user.tink.intent.backup.policy
{"proto":1,"copies":[{"target":{"name":"nas","location":"other-host","engine":"incus","pool":"nas"},"schedule":"0 5 * * *","retain":"30d"}],"verify":{"every":"weekly"}}
```

- **Drift shows in `plan`.** The key is converged like any other config: a changed `retain`, a new copy, or a hand edit of the key is an `update` until applied. A change to
  the YAML takes effect when it is **applied**. `plan` describes the policy in words, one line per difference, and not as the escaped JSON the key holds:

  ```
  storage-volume/immich-library: would update
      backup policy: ~ copy to nas: schedule "0 5 * * *" -> "0 6 * * *", keep 30d -> 60d
      backup policy: + copy to offsite (remote vps, pool backups): schedule "@daily", keep 7d
      backup policy: - verify weekly
  ```

  `+` is added, `-` removed, `~` changed (only what differs). A policy the volume carries that cannot be read (another protocol, a hand edit) is "replaced", and
  everything wanted is listed as added. Removing it says what stops: `removed (...): the volume stops being copied and verified`.
- **Tink owns the key outright, and removes it.** Take the `backup:` block off, switch it to `none:`, or drop its last copy and `verify`, and `apply` deletes the key, so
  the volume stops being copied. (It does not clear the snapshot keys.) A volume taken out of the YAML but still on the server
  keeps its key, and so keeps being copied.
- **It is resolved, and contains no secrets.** A copy carries its target's `location`, `engine`, `remote` and `pool`, so the scheduler does not need your `kind: backup-target`
  resources. It is plain volume config, visible to anyone with Incus access; a target that needs a credential would have to name it, not hold it. A remote is a name from the
  Incus client configuration of whoever runs the copy, as ever.
- **A copy of a volume does not inherit it.** Restore points, volumes made by `backup restore` and verify's scratch volumes are cleared of the key, of every outcome under
  `user.tink.outcome.` (a copy carries its source's config, and what happened to the source did not happen to the copy) and of the applied record; the owner and resource stamps stay, so a copy
  reads as a copy ([glossary](glossary.md#key-classes)). The scheduler never schedules a volume that carries a restore point's or an in-progress copy's marker, so a backup is not scheduled for backup.
- **A copy of a managed volume is not scheduled either.** `incus storage volume copy` keeps the volume's policy and its stamps, so the copy looks managed. The scheduler schedules a volume that carries an owner stamp only when its resource stamp is the volume's own address; a copy (another address) and a volume of a stack that has no resource stamp yet are left alone, each a `skipped` state with a fixed reason in the helper's status document ([the states list](helper.md#the-states-list)): "its stamps were made for another object (a copy?)" and "it has no resource stamp yet (plan apply writes it)". `tink plan apply` writes the missing stamp and `plan apply --adopt` claims a copy that is meant to be managed (see [ownership.md](ownership.md#the-resource-stamp-and-the-five-states)). A volume no stack stamped is scheduled as before.
- **A policy the scheduler cannot read is skipped, not guessed at.** Another `proto`, an unknown field or a schedule that does not parse is reported (once) and that volume is
  left alone; the others carry on.
- **A volume points back at its stack.** Give a stack a name with a document of its own, and `apply` stamps every storage volume it creates with it (and, with `plan apply --adopt`, the ones that exist and have no stamp; see [ownership.md](ownership.md)):

  ```yaml
  kind: stack
  name: immich
  ```

  So `incus storage volume show` says whose YAML to edit, and the stack can find its own volumes exactly. The declaration is a name, plus an optional default `project:` (see resolver-architecture.md); the name is lower case letters, digits, `.`, `_`,
  `-`; the declaration is not a resource, so it may share a name with an instance or volume in the stack, and a stack names itself once. It is optional. An unnamed stack writes no
  pointer and never removes one. A volume that exists is not stamped by an ordinary apply, and a stamp-only difference is not a change `plan` reports (it says in one line how many declared objects have no stamp); a named stack that declares a volume stamped by another stack leaves the stamp as it is, and `plan` warns that two stacks now converge it.
- **A volume taken out of the YAML keeps being copied.** A volume holds data, so dropping it from a stack does not remove it or its policy. A volume that carries the stack's stamps is listed by `plan` and `plan apply` as no longer declared and `kept, holds data`, and only `tink plan apply --delete-data` deletes it ([ownership.md](ownership.md#removing-what-is-no-longer-declared)); the copies of it on a target are other volumes and are not on that list. `plan` and `plan apply` end with a **note** (never a failure) listing the volumes that carry a policy this stack does not declare. A volume stamped with
  this stack's name is certain: the stack applied it and dropped it, wherever it is. A volume with no stamp can only be guessed at (it sits in a project and pool this stack
  declares volumes in), and the note says it may be another stack's. A volume stamped by another stack is never listed. To let one go:

  ```
  tink backup forget [PROJECT/]VOLUME... [--pool POOL]
  ```

  It clears the policy and nothing else: the volume, its restore points and the record of past copies stay. It tells you which stack applied the volume, because if that stack
  still declares copies for it the next `apply` writes the policy back.
- **Not the whole stack.** `tink backup run` still reads the stack you give it (`-f`, or `./tink.yaml`), which is what you want when you are working on one; the
  daemon works from the volumes. `restore` and `verify` still take their targets from the stack, because restoring is for the case where the volume, and its key, is gone.

## Restoring from a target

```
tink backup restore VOLUME --from TARGET [--snapshot STAMP]
tink backup verify  VOLUME --from TARGET [--snapshot STAMP]
```

`--from` names a `kind: backup-target` in the stack; `--snapshot` picks a restore point (its volume name, or the timestamp in it),
default the newest. Restore makes a new local volume (scrubbed of the copy markers and every other outcome, so it can never be mistaken for a restore point);
verify restores to a scratch volume and runs the declared check as before, and stamps `verified-from` with the target's name.

**Swapping a restored volume in is yours to do, and the daemon should be paused for it.** `restore` makes a new volume and stops nothing. To put it in the place of the old one you stop the instance, change its device and start it; the daemon starts a stopped instance that is declared running after two minutes, and puts a changed device back. So run `tink daemon pause --for 1h` first, change the stack to name the restored volume, `plan apply`, and `tink daemon resume` ([drift.md](drift.md#pausing)).

**Who owns the restored files.** A volume that a container has used holds its files under the container's shifted ids, and Incus records that on the
volume (`volatile.idmap.last` and `.next`); a volume with no such record is shifted when a container first uses it. A restore point carries the record
of the volume it was copied from, and a volume restored from it carries it on, so the files belong to the same users in the container as before. Run
live on Incus 7.8 with an Incus 6.0 target (L-2026-12-24): the restored files were root's in a new container, which could write beside them.
**A restore point made by tink v0.2.0 or older has no record** (the files are shifted and nothing says so), and a volume restored from one has its
files shifted a second time by the first container that uses it: they then belong to nobody the container knows. Before attaching such a volume, copy
the record from the volume it replaces (or from any volume the same container uses):
`incus storage volume set POOL RESTORED volatile.idmap.last="$(incus storage volume get POOL ORIGINAL volatile.idmap.last)"`, and the same for
`volatile.idmap.next`. Restore points made from then on need nothing.

**The source volume does not have to exist.** Restoring from a target is for the case where it is gone, so neither command looks for
it. If it is gone, `verify` still runs the check but cannot record the result, and says "NOT recorded".

## Restore and verify

A backup you have never restored is a hope. Two commands; without `--from` they use the volume's local snapshots (with it, a restore point on a
target, as above):

```
tink backup restore VOLUME [--snapshot S] [--as NAME]
tink backup verify  VOLUME [--snapshot S]
```

Both read the volume's pool, project and verify settings from the stack file (`-f FILE`, default
`./tink.yaml` if it exists); `--pool` and `--project` override or stand in for it. `--snapshot` defaults
to the most recent.

**Restore** copies a snapshot to a **new** volume, `VOLUME-restore-<UTC time>` unless `--as` is given. On
btrfs and ZFS that is a copy-on-write clone: fast, and it takes almost no space. It **never** restores in
place and refuses to overwrite any existing volume: replacing live data is the one destructive step in the
whole feature, so swapping the restored volume in (attaching it, or repointing the instance's disk device)
is left to you.

**Verify** proves a backup is usable:

1. restore the snapshot to a scratch volume,
2. run the declared check against it in a throwaway instance, with the volume mounted **read-only**,
3. delete the instance and the scratch volume (on every path, including failure; if cleanup itself fails the
   error names what to delete by hand),
4. if it all passed, stamp the source volume.

All of that happens in the volume's own project unless you say otherwise: `--check-project NAME` makes the scratch volume and the throwaway instance in another one
([below](#running-the-check-in-a-project-of-its-own)).

```yaml
backup:
  snapshots: {schedule: "0 3 * * *", retain: 14d}
  verify:
    every: weekly                        # daily | weekly | monthly; omit to verify only on demand
    check:
      image: docker-oci:library/alpine:3 # an OCI image that has `sleep`
      command: [sh, -c, "test -s /data/important.db"]   # argv; exit 0 means the data is good
      mount: /data                       # where the restored volume appears (default /data)
```

`verify: weekly` on its own is still accepted. The throwaway instance gets only the `default` profile of the project it runs in, so it has a network exactly when that
profile carries a NIC (`--check-project`, below, is how to be sure it does not). Its entrypoint is replaced by a `sleep` so it can be exec'd into, which is why the image
must be an OCI image with `sleep`.

**Verify does not need a root disk in the project's `default` profile.** The throwaway instance is created with only the `default` profile of the project it runs in (the
volume's, or the check project's), and Incus needs a root disk the moment it writes the instance record. A project made with `features.profiles=true` starts with an **empty**
`default` profile, and the first `verify` of `identity-data` in such a project failed with `No root device could be found` (2026-10-13) **[lab]**.
Verify now reads that profile, and only if it has no root disk (a disk at `path: /`, under any device name) puts one in the creation request, on the
pool of the volume being checked; a profile that has one is left to supply it, and nothing is added. The progress line says when the instance got its
own. Incus takes a root disk from the creation request, as `incus init --storage` does **[code]** (`createFromImage` and the instance driver read the
request's devices together with the profiles'). Covered by tests against a fake server that refuses an instance with no root disk as Incus does, and **run against a real
Incus 7.5.1 server on 2026-10-17**: a verify in a project whose `default` profile had no root disk printed that the instance got its own on the volume's pool, and the check passed **[lab]**. `tink helper install` makes its instance with the `default` profile too and now sends its root disk the same way.

**The stamp.** A passing verify records `user.tink.outcome.backup.verified-at` (an RFC 3339 UTC instant), `verified-snapshot` and
`verified-with` (`check` or `restore`) on the source volume, as ordinary Incus volume config. There is no
state file of tink's own; `plan` reads these. A failed check leaves the stamp untouched, so a failed
verification never looks fresh.

**What `plan` says.** Only when a `verify` cadence is declared and the volume exists:

```
warning: verify: weekly is declared but this volume has never been verified -- run `tink backup verify lib`
warning: last verified 12d ago, older than the declared verify: weekly -- run `tink backup verify lib`
warning: a verify check is declared, but the last verification only proved the snapshot restores -- ...
```

The last one closes a hole: running `verify` somewhere the stack file is not found would otherwise
restore-only and make the volume look freshly verified while the check that matters never ran.

**What it does and does not prove.** With a check, it proves the snapshot restores *and* that your check
passes against the restored data, which is only as good as the check. Without one it proves only that the
snapshot can be restored to a volume, and says so in its output. Neither proves the application would
start on it; a check that does the real thing (e.g. `pg_controldata`, or opening the database) is the way
to get closer. Verification reads a crash-consistent snapshot, like everything here.

### Running the check in a project of its own

```
tink backup verify VOLUME --check-project tink-verify
```

By default the scratch volume and the throwaway instance are made in the volume's own project, and the instance gets that project's `default` profile.
`--check-project NAME` makes them in project NAME instead, and removes them from there. Everything else stays where it was: the snapshot is read from the volume's own
project (and a `--from` restore point is found where it always was), and the result is stamped on the volume **in its own project**, because that is where `plan` looks
for it. Naming the volume's own project changes nothing. The project has to exist, and `verify` says so before it restores anything:
`project tink-verify does not exist: create it, see docs/volume-backup.md`. The progress lines say which project the scratch volume and the instance are in, and if a
cleanup cannot finish, the error names the project to look in:

```
restoring snap0 (local) to scratch volume identity-data-verify-20261014-120000 in project tink-verify
running the check in throwaway instance tink-verify-identity-data-20261014-120000 in project tink-verify (docker-oci:library/alpine:3), volume mounted read-only at /data
```

**It is a flag, not part of a volume's policy**, and `restore` has no such flag (it makes its volume in the volume's own project, as before). The policy is what the daemon
reads, and **the daemon does not run restore checks**: only `tink backup verify` does, so the setting has no reader but the person running the command.

**Why a project of its own.** A restore check runs an image the stack did not build, with the restored data mounted in it. Two things follow from that:

- *No network.* In the volume's project the instance gets that project's `default` profile, which may carry a NIC, so the image, and anything in a restored copy of an
  app's data that starts on its own, can reach the network. A check project's `default` profile with a root disk and **no NIC** gives the instance only `lo`: a restored
  copy cannot phone home.
- *No way up.* The right to create instances in a project is a wide one: any image, any device the project allows. In a project with `restricted=true` Incus refuses by
  default what would reach past the project (host paths and other unmanaged devices, privileged containers, raw low-level config, nesting), so a certificate that may only
  work in the check project cannot turn "may create instances" into more.

The recipe, in a stack file of its own (or in a stack you already have):

```yaml
kind: project
name: tink-verify
config:
  features.profiles: "true"   # its own profiles: Incus refuses restricted=true on a project without them
  restricted: "true"
---
kind: profile
name: default
project: tink-verify
devices:
  root:
    type: disk
    path: /
    pool: default             # one root disk, and deliberately no nic
```

`features.profiles` is not decoration: Incus refuses `restricted: "true"` on a project that does not have profiles of its own. `tink plan apply -f FILE` creates the
project, whose `default` profile starts empty, and puts the root disk in it. Leave `features.storage.volumes` at its default (true): with it off the project shares the
default project's volumes and the scratch volume would be made there, which is the thing this avoids. Each project with `features.images` (the default) has its own image
cache, so the first check in the new project fetches the check image again.

**What it was checked with, and what it was not.** With the plain `incus` client, copying a volume's snapshot from an unrestricted project into a restricted project with
this `default` profile (`incus storage volume copy POOL/VOL/SNAP POOL/SCRATCH --project SRC --target-project tink-verify`) works, and an instance there mounts the scratch
volume read-only and has only `lo` **[lab]**. The tink command itself is covered by tests against a fake server (the scratch volume, the instance and every
cleanup in the check project, the stamp in the source project, `--from` restoring into the check project) and **was run against a real Incus 7.5.1 server on 2026-10-17 [lab]**, with a restricted `tink-verify` project made as above: `verify --check-project` restored the snapshot into it, the check passed (and it also asserted that the instance had only `lo`), the scratch volume and instance were removed from the check project, and the stamp (`verified-at`, `-snapshot`, `-with: check`) landed on the source volume in its own project; a failing check left the stamp unchanged and nothing behind; a check project that does not exist was refused before anything was restored; `plan` afterwards had no verify warning. **Not run:** `--from` (a restore point on a backup target), and a restricted client certificate running the command.

**Permissions.** The certificate that runs `verify --check-project` needs the volume's project (read the volume and its snapshots, write the stamp) and the check project
(create and delete volumes and instances, read its `default` profile). An unrestricted client certificate has both; a restricted one has to list both projects.

## What tink does with it

`schedule` and `retain` map one-to-one onto Incus's own volume keys
`snapshots.schedule` and `snapshots.expiry`. Tink only converges that config;
Incus takes and prunes the snapshots, with no tink process in the loop. The copy policy is on the volume too ([above](#where-the-policy-lives)), and tink keeps no
state of its own, consistent with the rest of `plan`.

| Situation | `plan` says |
|---|---|
| No `backup:` block | converged exactly as before, plus a warning -- for existing volumes too, since the one that predates the field most needs the question asked |
| Snapshot policy, volume absent | create, with the config |
| Snapshot policy, config differs live | update |
| `none`, volume absent or present | nothing to do |
| `none`, but the live volume still has `snapshots.schedule` | nothing to do, plus a warning: tink never removes the snapshot keys it no longer sets |
| Copies or `verify` declared | create or update, with `user.tink.intent.backup.policy` |
| The volume carries `user.tink.intent.backup.policy` but the declaration has no copies or `verify` | update: the key is removed |

Storage volumes used to be create-only; they are now updatable, but only for
these two keys. Other live config on the volume is left alone.

### When the warning becomes an error

Promoting it means returning BLOCKED from `decideVolume` instead of a warning, and
bringing back one piece of apply logic that was deliberately left out while nothing
can block: `apply` must also skip any instance that mounts a BLOCKED volume (and
whatever is inside it). Otherwise the instance's disk device auto-creates the
missing volume via `run.ApplyConfig` and routes around the check.

## Interaction with other features

- **`update: rebuild` / `snapshot`**: unaffected. Rebuild's
  `tink-pre-rebuild-*` snapshots are taken in addition. Whether the volume's
  `snapshots.expiry` also reaps those has not been checked.
- **Instance-level `snapshots.*` config** is still rejected with `rebuild`
  (unchanged); volume snapshots never block a rebuild. This feature is
  volume-level for exactly that reason.

## Not covered

The direction for everything below is in [`volume-backup-design.md`](volume-backup-design.md).

- **Snapshots are one disk.** They live in the same pool as the volume, so they
  guard against a bad upgrade or a deleted file, not a failed disk or a lost
  host. That is what copies to other targets are for.
- **Crash-consistent only.** Snapshots are atomic per volume but know nothing
  about the application. A database volume snapshotted live restores as if
  power was cut -- fine for Postgres (it replays WAL), not a substitute for a
  logical dump. Nothing coordinates *two* volumes: a volume pair snapshotted on
  the same schedule is not captured at the same instant.
- **A volume that lives on a TrueNAS pool cannot restore its own snapshots on TrueNAS 25.10.x, and upstream will not fix it.** The
  same-pool clone Incus uses fails on an upstream middleware bug ([why](volume-backup-design.md)). The fix is on TrueNAS's 27 branch
  (truenas/middleware#19964, merged 2026-10-07; not tried with tink) but in no release yet: 27-RC.1 was tagged the day before. The patches
  proposed for 25.10 (#19962: that branch takes no more commits) and master (#19963: master already had the fix) were closed. Copies to and
  from TrueNAS pools are not affected.
- **Each run is a full copy**, over the network for a remote target; there is no incremental transfer yet.
- **Copies do not schedule themselves.** Install the helper ([helper.md](helper.md)), run `tink daemon run --jobs DIR` ([daemon-jobs.md](daemon-jobs.md)), or call
  `tink backup run --due` from cron or a timer. **Nothing runs `verify` on a schedule yet**: `plan` warns when one is overdue, and you run `tink backup verify` (the daemon never does).
- **A restore point is crash-consistent**, like the snapshot it is copied from.
- **Verify is only as strong as its check**, and an unchecked verify only proves the snapshot restores.
