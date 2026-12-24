# The helper

The helper is an Incus instance that runs `tink daemon run` next to the data: the backup scheduler, the job executor, and the comparison that keeps what stacks own as it was applied ([drift.md](drift.md)). It is where tink does work that needs nothing from the host's own filesystem or processes, so it behaves the same under `--remote`.
This page is the design and the reference for what exists: **`tink helper install`, `upgrade` and
`remove`, `remote add|list|remove`, `status`, the status document, the image and its release, and what `plan` and `apply` do with the helper.**

**Run live so far**, on one host (the lab server): a release build of tink installed the `v0.1.0` image with no flags; the scheduler queues and makes the copies
on its own, and the restore point it made verifies; a helper whose process was killed is running again in about six seconds, with a fresh status document and
its job history; and `upgrade` with no flags, from the `v0.1.1` release binary, drained it, moved it from the `v0.1.0` image to the `v0.1.1` one, and kept its
certificate and its job history. An Incus restart under the running daemon was tried on Incus 7.8 (L-2026-12-24, [drift.md](drift.md#run-live)): it subscribed to the event stream again and went on correcting. **Not yet tried:** a host reboot, and the helper copying to a second physical server.
**Run live on a second host** (a fresh VPS, Incus 7.5.1, a development build installed with `--binary`, 2026-10-17): the status document on a volume of its own, which is the default since [the helper stopped needing a right to edit its instance](#the-status-document), and the helper reaching the host's API over the network instead of through a proxy device ([below](#how-the-helper-reaches-the-hosts-api)). With a loopback listener `auto` fell back to a proxy device with the note, and `network` refused before creating anything; with the listener on the bridge's gateway address the helper had no proxy device, its remote was at `https://<gateway>:<port>`, and it was healthy; `upgrade` kept the way, the status pointer and the certificate; `remove --purge` deleted the status volume through the pointer; `--status-on-instance` gave the old shape. That run also found that an install after a `remove` that kept the volumes failed until `--reissue` (fixed in #98).

## What the helper is for

The helper is tink's long-running self: the part that acts when nobody is at a terminal. It handles no user traffic, it is the only thing of tink's that calls the Incus API with a certificate of its own, and what it does is bounded by what is written on the objects it reads.

| What happens | What the helper does | Built? |
|---|---|---|
| a backup copy is overdue (time) | makes the copy. It does not check restores: **the daemon never runs `tink backup verify`**, a person does, and `plan` warns when one is overdue | yes **[live]** |
| a setting, a device, an instance's profile list or an ACL's rules were changed by hand, or an instance that is declared running was stopped | puts back what the last apply recorded on the object (`user.tink.intent.applied`, [ownership.md](ownership.md#the-applied-record)) once that has lasted two minutes, and starts the instance. It never deletes, stops or creates anything, and `tink daemon pause --for 1h` has it leave things alone for a while ([drift.md](drift.md)) | yes **[live]** |
| the helper itself stops, or a copy keeps failing | says so in its status document, which `tink helper status` judges | yes; nothing yet *delivers* the message (the design's section 6) |

**It works from the objects, not from the stack.** The helper has no copy of the stack files and no key to the secrets. It finds its work in what `plan apply` wrote on the objects: the backup policy on a volume, and the applied record on everything tink made.

**Restore checks are not the helper's work, so its certificate never needs the right to create instances for them.** A restore check runs a foreign image with the restored data mounted, which is why it is the one place a wide permission is easy to hand out by accident. `tink backup verify` does it, run by a person; with `--check-project` it runs in a restricted project whose `default` profile has no NIC, so a restored copy has no network and the right to create instances there cannot be used to reach anything.

One container is enough: the scheduler and the rest are the same binary, and splitting them would isolate nothing unless their credentials were scoped separately.

## Declaring it in a stack

The helper can be declared in a stack, so that one apply brings it up with the rest:

```yaml
kind: helper
name: helper                  # the helper's instance name (default: helper)
project: tink-helper          # where it lives (default: tink-helper; the stack's default project is not used, the helper is not an app of the stack)
timezone: America/Denver      # the zone its schedules are evaluated in (UTC when omitted: plan says so)
network: incusbr0             # the network its NIC joins (optional)
pool: default                 # the pool for its root disk and volumes (optional)
image: ghcr:minihci/tink-helper:v0.1.4    # the OCI image it is installed from (optional: the image published for this tink)
remotes: [host, vps]          # the Incus servers it must be able to reach, for plan to check (optional)
authz: narrow                 # narrow the daemon's certificate to what it does (optional; see below)
```

- **A helper that is there is adopted, and nothing about it is changed.** `plan` says how it is (`healthy`, `degraded`, `down`, with a warning for each reason, carrying the reason phrase and the detail), which tink version it runs, and warns when a remote the stack says it needs is not among the remotes it reports (naming `tink helper remote add`). It never upgrades, restarts or re-enrols it: an upgrade drains the helper first, and a declaration is not the place to start one by surprise (`tink helper upgrade`).
- **When there is none, `apply` installs it,** exactly as `tink helper install` does: it mints a single-use trust token with the certificate of whoever runs the apply, and the helper enrols with a certificate of its own. So a stack can bring up its own helper. Remotes other than the host's cannot be added this way (they need a token or fingerprint from the other server, which is for its owner to give), and `plan` warns about each.
- **It is BLOCKED if an instance of that name exists in that project and is not a helper** (it lacks the marker), instead of failing half way through an install.
- **`authz: narrow` narrows the daemon's certificate** ([Narrowing the daemon's certificate](#narrowing-the-daemons-certificate)). It is the one change a declaration makes to a helper that is there, and `plan` says it first.
- **Not here:** a version policy (an `on_version_change: report | upgrade`, like `update`), and removal (`tink helper remove`).

## Installing it

```
tink helper install                                                       # a release build: the image published for its own version
tink helper install --image ghcr:minihci/tink-helper:v0.1.0               # a particular image (tink at /usr/local/bin/tink): how any other build installs the published one
tink helper install --binary ./tink-linux --timezone America/Denver      # the escape hatch: a linux tink binary, in a stock alpine image
tink helper install --status-on-instance                                  # the status document on the helper's own instance, as before the status volume
tink helper install --api-via network                                     # reach the host's API over the network, or say what to change
tink helper install --api-via proxy                                       # reach it through a proxy device on the helper's loopback
```

`--binary` is the escape hatch. It runs a binary you built (a development build, or a branch you are trying) in a stock alpine image, so it also works on a
host that cannot pull the helper image.

With no flag, a **release build** installs `ghcr:minihci/tink-helper:<its own version>`: the same binary, built by the same workflow from the same
tag. A development build has no image that matches it, and says so: give `--image` for the published one, or `--binary` to run the build you have. The instance records the image's fingerprint (an OCI
image's digest) on itself, `user.tink.outcome.helper.image-fingerprint`, because a tag can move and a fingerprint cannot.

It creates, in a project of its own (`tink-helper`): an OCI app container named `helper` that runs `tink daemon run --remote host ...`; two volumes,
`tink-helper-config` (its Incus client configuration, mounted where the client looks for it) and `tink-helper-data` (its jobs); a third volume, `<name>-status`
(`helper-status`), that holds only the helper's status document ([below](#the-status-document); `--status-on-instance` leaves it out); and a NIC. How it
reaches the host's HTTPS API is the next section's subject: **over the network by default** (no other device), or through a **proxy device** on its own
loopback (`127.0.0.1:8443` inside the container). It starts the instance, enrols it, and waits for the first status document.

**The helper's own certificate.** The helper is a client of its own host, with a certificate of its own. `install` does not hand it a credential:
it mints a **single-use trust token** and runs `tink remote add host ... --token-file -` **inside the instance** with the token on standard input
(never on a command line, never on disk). The key pair is generated inside, and the private key stays there (mode 0600 in `tink-helper-config`).
The host verifies nothing secret until the helper has verified the host, by the fingerprint the token carries.

- **Revocable:** `tink helper remove`, or `incus config trust remove` on the `tink-helper` entry, ends its access at once.
- **Auditable:** what the helper does to your data reaches Incus as `tls` with the certificate's fingerprint as the user, not as `unix`/`root`:
  checked on Incus 7.5.1 for a volume update (a copy stamp), a snapshot create and delete, and an instance update. **One exception, for a helper that
  publishes on its own instance** (`--status-on-instance`, or one installed before the status volume): its status write is an instance PATCH, and the
  lifecycle event for a PATCH carries no requestor at all, so those writes (one on change and one per heartbeat) are not attributed. They are
  bookkeeping on the helper's own instance; the operations that move data are attributed. With the status volume the write is a volume update, the
  same call as a copy stamp, and it is attributed the same way: on Incus 7.5.1 a restart of the helper produced one `storage-volume-updated` lifecycle event on the status volume with requestor protocol `tls` and username the helper certificate's fingerprint, from `127.0.0.1` through a proxy device and from the container's own address over the network **[lab, 2026-10-17]**.
- **Not confined** ([Narrowing the daemon's certificate](#narrowing-the-daemons-certificate) limits it, and says how far). By default the certificate is unrestricted: it has the reach of root on the host. Narrowed, it can still edit the instances that stacks own, because the daemon puts their settings back, and an edit right on an instance is a way to the host. A restricted certificate is a boundary against the host only inside a project that is also `restricted=true` (an authorization lab
  measured this); on its own it is not, and nothing here claims one.

**When it is "down", and how fast you hear it.** `tink helper status` also checks the host's trust store (if it may read it): a helper whose
certificate has been revoked is reported **down at once**, not after its last document has aged. Without that check the helper would look healthy for
25 minutes, because it can no longer write.

**It does not claim health it has not earned.** The helper publishes nothing until its scheduler has completed a pass over the volumes; before that a
"nothing skipped, nothing failing" would be about volumes nobody had looked at. A pass that could not look (the way to the host's API, a proxy
device or the network, comes up a moment after the helper's process does) is retried in 5 seconds, not after the full minute.

**What it needs:** the host's API listening (`core.https_address`: for a proxy device any address will do, the loopback address included; to go over
the network it must cover the bridge's address, see [below](#how-the-helper-reaches-the-hosts-api)), and a network for the NIC (`--network`, else the
default profile's, else `incusbr0`). It refuses, before creating
anything, if either is missing, or if another helper exists on the server.

**If it dies,** Incus restarts it (`boot.autorestart` is set on the instance). On the lab host a helper whose process was killed with `SIGKILL` was running
again in about six seconds, published a new status document, and still had its job history, which lives on its data volume. An entrypoint that exits over and
over is restarted a limited number of times and then left stopped (ten quick restarts, measured in the design's spike): a stopped helper is what `tink helper
status` reports as down.

**Running it again** is safe: what exists is left alone, and an enrolled helper is not enrolled twice. `--reissue` enrols it again with a fresh key pair
and removes the old certificate. `--binary` puts the binary in the instance, which is also how a helper runs where an image cannot be pulled. The
status volume is made again if the instance points at one that is gone; a helper installed before the status volume is left publishing on its instance
(install says so, and migrates nothing).

## How the helper reaches the host's API

The helper is a client of its own host, so it needs the host's HTTPS API. There are two ways to give it that, and `--api-via` chooses:

| | **network** | **proxy** |
|---|---|---|
| the instance has | its NIC, and **no proxy device** | its NIC, and a `proxy` device named `api` (bind container, listen `tcp:127.0.0.1:PORT`, connect to the host's listener) |
| its `host` remote is | `https://<the bridge's address>:PORT` | `https://127.0.0.1:PORT` |
| it needs | the NIC on a **managed bridge with an IPv4 address**, and the host's listener to **cover that address**: a wildcard (`:PORT`, `0.0.0.0:PORT`, `[::]:PORT`) or exactly that address | the API listening on any address the host can reach itself |
| a restricted project | nothing beyond a NIC | must allow proxy devices (`restricted.devices.proxy`), and while the instance has one every update to it is invalid there |
| who can reach the API port | every container on the bridge (see below) | only the helper |

- **`auto`, the default:** network when both conditions hold, otherwise a proxy device, with one line saying why (`note: the helper will reach the host's API
  through a proxy device, not over the network, because the host's API listens on 127.0.0.1:8443 (core.https_address), which does not include 192.0.2.1, the
  host's address on tink0`). The reasons it can give: the NIC's network is not managed by Incus or not a bridge, it has no IPv4 address, the default profile's
  NIC names no network, or the listener does not cover the bridge's address (loopback, another interface's address, an IPv6 address).
- **`network`** insists, and fails before anything is created, saying what to change. For a listener that does not cover the bridge, that is
  `incus config set core.https_address :PORT`, with its cost said alongside (a wildcard opens the port on every interface of the host, so a firewall decides who
  reaches it), or `--api-via proxy`.
- **`proxy`** is what `install` did before this choice existed.
- **The remote is registered the same way in both:** `tink remote add host ADDRESS --token-file -`, run inside the instance with the token on standard input. The
  token carries the host's certificate fingerprint and the helper pins the certificate to it, so only the address differs. The Incus client accepted the
  certificate at the bridge's address, as it does at the loopback one **[lab, Incus 7.5.1, 2026-10-17]**; if the first connection cannot reach the
  server, the error adds that the host's firewall may be what stops it, and names `--api-via proxy`.

**Why network is the default.** A restricted project blocks proxy devices unless it is told to allow them, and a helper with one cannot be updated there; and a
proxy device is a host-reach primitive (a proxy to the Incus unix socket is root on the host), which is the very thing a restricted project exists to refuse.
Going over the network asks the project for nothing it was not already giving the helper, a NIC. A container on a managed bridge (`tink0`) reaching the host's
API port at the bridge's gateway address when `core.https_address` is a wildcard was measured on the lab host **[lab]**. On a second host the listener was exactly the bridge's gateway address (`198.51.100.1:8444`, not a wildcard), which is enough: the helper, and an unrelated container on the same bridge, reached it, and the host's public address did not answer on that port **[lab, 2026-10-17]**.

**What it costs.** The API port is then reachable by **every container on the bridge**, not only the helper (a proxy device was private to it). It is the
same TLS API, which needs a certificate in the trust store, as it is on the host's other addresses; what changes is who can try. To limit it to the
helper, put an egress rule on the other instances' NICs that drops tcp to the bridge's address on the API port (an `egress` rule in Incus's sense: traffic
leaving the instance; [network-acl.md](network-acl.md)), and leave the helper's NIC without it. Whether a NIC's ACL rule applies to traffic addressed to the host
itself on the bridge has not been measured here **[hypothesis]**: try it in a lab before relying on it. Separately, the host's firewall has to let the bridge's
containers reach the port.

**Existing helpers keep the way they have.** `install` run again leaves a helper's devices alone, and re-enrols it (`--reissue`) at the address it was
installed with, not at wherever the listener is now. Asking for the other way is refused, with the way to get it: `tink helper remove` (it keeps the volumes),
then `install` again. That install builds a new instance on the kept volumes, and the kept client configuration still has the old `host` remote (at the old address) and
the helper's key; `remote add` will not replace a remote, so `install` forgets it first, exactly as it does for a helper that exists, and enrols the same key again at the
address of the way it now uses (`--reissue` is only for a **new** key). Before this was fixed that second install failed with `remote "host" already exists` and left a
half-installed helper, which `install --reissue` recovered **[lab: found and reproduced on Incus 7.5.1, 2026-10-17]**. `tink helper upgrade` recreates the instance with the devices it had, so a network helper stays without a proxy device and a proxy helper
keeps its own. `tink plan` on a `kind: helper` document adds a note when the helper it adopts has the proxy device (a restricted project must allow proxy devices);
the document has no field for the way, so a helper installed from a stack uses `auto`.

## Copying to another Incus server

A backup target with `remote: nas2` is copied to by connecting to a remote **named `nas2` in the Incus client configuration of whoever runs the
copy**. For the helper that is the helper's own configuration, and `install` puts exactly one remote in it: `host`, its own server. So a copy to any
other server fails, every time, until the helper is given that remote:

```
incus config trust add helper -q | tink helper remote add nas2 --token-file -     # the token is made ON nas2; it carries nas2's address
tink helper remote add nas2 https://10.0.0.7:8443 --fingerprint SHA256HEX        # a server that already trusts the helper's certificate
tink helper remote list                                                         # what the helper says it can reach
tink helper remote remove nas2
```

- **The name is the stack's name.** `nas2` must be exactly what the backup target says in `remote:`. `host` is reserved for the helper's own server and
  cannot be added or removed this way.
- **The helper does the connecting**, from inside, with its own client certificate (the one `host` already trusts, whose key never left the instance). The
  token is read by this command and handed to the helper on standard input, never on a command line. It is single-use. The other server is told to trust the
  helper's certificate, can see it in its own trust store, and can revoke it there (`incus config trust remove`); `tink helper remote remove` only makes the
  helper forget the server.
- **The server must be reachable from the helper's network**, not from yours. A tunnel on your laptop (`ssh -L ...`, as in
  [volume-backup.md](volume-backup.md#remote-targets)) is not there for the helper; a name that only resolves on your machine will fail in the helper.
  Without a token, give `--fingerprint` or `--accept-certificate`: there is no one to ask inside the helper.
- **`--project`** is the project on that server the remote defaults to, as for `incus remote add`; it is where the copies land.
- **It needs the helper running** (the remote is added by running tink inside it), and each of these reads or changes only the helper's own client configuration.

A stack can also say where the server is, as an opt-in ([`address` and `fingerprint` on the target](volume-backup.md#saying-where-the-server-is-optional)). The
bare name stays the default and the helper still goes by the name; what the stack's description adds is the exact command in the warning below, with no token,
for a server that already trusts the helper's certificate: `tink helper remote add nas2 https://10.0.0.7:8443 --fingerprint SHA256HEX`.

**What you see when it is missing.** `tink plan` and `tink plan apply` **warn** for every copy to a remote the helper does not have, naming the command to run. It
is a warning, not a block, because the policy and the remote can be set up in either order. If it is left, the helper's scheduler tries the copy and fails: the
copy shows as `failing` in `tink helper status`, the helper is `degraded`, and the job's log says which remote and what to do. Once the remote is added the
next attempt works: the scheduler retries a failing copy with a growing delay (up to the copy's own interval), and a job queued by hand
(`tink daemon enqueue --jobs /data/jobs`, run inside the helper) does not wait for it.

## Running a backup on the helper

`tink backup run` hands the run to the helper whenever the server has a **healthy** one, from a laptop over `--remote` or on the host itself, and then follows the job
(see [its jobs](#its-jobs)). The copies happen next to the data under the helper's supervision: a laptop that sleeps or loses its network interrupts nothing, and no volume
data passes through it, including copies to another server.

```
tink --remote homelab backup run             # the stack's volumes; hands them to the helper and follows; Ctrl-C stops following, not the run
tink --remote homelab backup run lib --due   # one volume, only if its copy is due
tink backup run --local                      # run it here, whatever (a copy to another server is relayed through this machine)
tink backup run --helper                     # hand it to the helper or fail; never run it here
```

**What it runs.** The helper has no stack: it runs the copy policies the volumes carry. So a hand-off names the stack's volumes, and is **refused** when what the stack
declares for them is not what they carry (no policy, a different one, a policy that cannot be read, or a second volume of the same name that would be picked up too):
`tink plan apply` first, or `--local` to run the stack as it is. It is also refused, before anything is queued, for a copy to a remote the helper does not have
(`tink helper remote add`).

**When it runs here instead**, saying why: the helper is stopped or stale, has not published a status document, is draining for an upgrade, or speaks another job protocol.
A helper that is merely degraded (a copy failing, a volume skipped) takes the run, since that is when a run by hand is most wanted. With no helper at all it runs here
and says nothing. `--helper` turns each of these into an error.

**One at a time.** The helper runs one job at a time, so a hand-off starts when the jobs ahead of it finish, and says how many there are. The same copy is never made twice at
once; one that is already running is skipped and reported.

**Exit status** is the job's: non-zero if a copy failed or the run was cancelled. Detaching (`Ctrl-C`) exits 0. (A helper older than the one that added this records a cancelled run that left copies unmade as `succeeded`; `tink helper upgrade` fixes that.)

## Its jobs

`tink helper jobs`, `tink helper log ID` and `tink helper cancel ID` are `tink daemon jobs|cancel` for the helper: the same jobs directory, reached through the
helper instance's file API, so they work from any machine that can reach the server (`--remote NAME`), not only inside the helper. They need the helper's instance
to be running, and find it the way `status` does (`--instance` and `--project` choose between several).

```
tink --remote homelab helper jobs           # newest first: id, state, kind, origin (schedule or trigger), age, error
tink --remote homelab helper log ID         # the job's status document and its log
tink --remote homelab helper log -f ID      # keep printing the log until the job is over; exits non-zero if it failed or was cancelled
tink --remote homelab helper cancel ID      # takes effect between copies; a copy under way finishes
```

`log -f` reads the job every 2 seconds at first and backs off to every 30 while nothing changes, because **each read is a request to the server that leaves an
event in its log**. It rides out a short gap (the helper restarting, a network blip) and gives up after five minutes of failing reads; the job is not affected
either way. `Ctrl-C` stops following and leaves the job running.

## What `plan` and `apply` do about the helper

- **They tell you when nothing will run the copies.** A stack that declares copies, on a server with **no helper**, ends with a note naming the volumes and
  `tink helper install`. (Something else may be running them, `tink backup run --due` from cron or a `tink daemon run --jobs DIR` unit, which tink cannot see from here;
  the note says so.) With a helper there, that note is not shown, and the next point applies. This replaced a warning that was printed for every volume with copies
  whether or not anything ran them, which is to say a warning nobody read.
- **A `kind: helper` document makes all of this part of the plan** ([above](#declaring-it-in-a-stack)): the helper's health is reported on its own line, not only as a closing note.
- **`plan` tells you what the daemon did and could not do about the stack's objects**: the pause, each object that is drifted, blocked or failing, and what it put back or started again in the last day ([drift.md](drift.md#what-you-see)). Information, never a change.
- **`plan apply` keeps the rules of a narrowed certificate current** ([below](#narrowing-the-daemons-certificate)): it rewrites them at its end when it created or deleted an object the daemon keeps.
- **They tell you when the helper is not well.** `tink plan` and `tink plan apply` end with a note when the server has a helper that is degraded or down
  (skipping a volume, failing a copy, a failed last job, stopped, silent, or without its certificate), the same judgement `tink helper status` makes. A note, never a
  failure, and nothing is said when there is no helper or it is healthy.
- **They will not write a copy policy the helper cannot read.** The status document says the newest policy protocol the helper reads
  (`policy-proto`). If this tink would write a policy of a newer protocol, the volume is **BLOCKED** with the reason, instead of being applied and then
  skipped by the helper without a word: that is how copies would stop and nothing would say so. The way out is `tink helper upgrade`. Nothing is
  checked on a server with no helper, or one that has not said what it reads (an older helper). There is only protocol 1 today, so no helper is older
  than the policies written now; this is the net for the first time that stops being true.
- **They warn about a copy to a remote the helper does not have** (see [above](#copying-to-another-incus-server)): the status document lists the remotes
  the helper can reach, and a copy whose target names another one is warned about, naming `tink helper remote add`. An older helper that does not report
  its remotes is not checked.

## Upgrading it

```
tink helper upgrade                         # a release build: to the image published for its own version
tink helper upgrade --image ghcr:minihci/tink-helper:v0.2.0
tink helper upgrade --binary ./tink-linux   # replace only the binary in the instance
```

Upgrading **drains** the helper first. A file, `/data/jobs/DRAIN`, tells it to stop: the scheduler queues nothing new, the executor starts nothing, a job that
is already running finishes, and queued jobs wait and run after the upgrade. Its status document says `draining` and how many jobs are running
(`tink helper status` shows it as degraded, so a drain that was left behind cannot look healthy). When nothing is running the helper is replaced, the drain
file removed (it lives on the data volume, so it would survive the replacement), and the new helper waited for.

- **No new enrolment.** An image upgrade recreates the instance with the same configuration and devices and **keeps its volumes**, so the certificate and key
  (on the config volume) are still there, and the host still trusts them. A binary upgrade only replaces the file.
- **Either shape.** The recreated instance has the same configuration, so a helper with a status volume keeps its pointer and its `--status-volume`
  entrypoint, and one installed with the document on its instance keeps publishing there. Upgrading does not migrate one to the other. **Do not go back
  to an image older than the one that added `--status-volume`** on a helper that uses it: that tink does not know the flag and the helper will not start.
- **A job that will not finish.** After `--drain-timeout` (15 minutes) the upgrade gives up and **lifts the drain** instead of interrupting the job.
  `--force` goes on anyway: the job is marked `failed (interrupted)` and its schedule retries the work.
- **A helper that says nothing** cannot be seen to be idle; after 30 seconds without a document the upgrade goes on and says so.
- **An upgrade does not leave the server without a helper** (#192, #193).
  - *Before anything is stopped*, the new tink is tried against the helper's own start command (its `oci.entrypoint`). A `--binary` is put beside the
    installed one in the running helper and run there twice: as `version` (it runs at all: the right architecture, no missing library) and as the
    start command with `--help`, which parses the flags and starts nothing. An `--image` cannot be tried without making an instance of it, so its
    start command is checked against the upgrading tink's own `daemon run` flags; so is a `--binary` for a helper that is not running. A tink that
    fails is refused with the reason (`unknown flag: --no-ingress`), and the helper is as it was: running, not draining.
  - *What is replaced is kept*: the previous binary's bytes, or the previous image's name. When the new helper does not stay up (the start fails, or
    the instance is stopped two seconds later, or at any look while its report is waited for), the previous one is put back and started, the drain
    is lifted, and the error gives the last lines of the helper's console log. If that fails too, the error says the helper is stopped and draining,
    and what to run.
  - A helper that runs and has not published a status document within `--wait` is not taken back: that is said, as before.
  - Run live with `--binary` on Incus 7.8 (L-2026-12-24): a file that is not a program was refused before the drain; a binary that passes the trial
    and exits when started was taken out again, with its own error line shown, and the previous helper was running and not draining afterwards. The
    `--image` way back is on fakes only.

## Being told

The helper's daemon posts a message to a webhook when a copy fails or it cannot put a declared object back, and one when that is right again, and
it asks for a heartbeat address every few minutes while it runs, so that a helper that has stopped is noticed. Neither is set after an install:

```
tink helper alerts set --webhook URL --heartbeat URL
tink helper alerts test
```

The addresses are kept in a file on the helper's config volume (an upgrade keeps it) and are never printed, logged or put into the status document.
See [alerts.md](alerts.md).

## Removing it

```
tink helper remove [--purge]
```

Revokes the certificate, stops and deletes the instance. The volumes stay (the job history; the client configuration, which holds the keys for any
remote backup target; the status volume) unless `--purge`, which removes them and the project if that leaves it empty. `--purge` finds the status
volume through the pointer on the instance, and deletes it only if it is the `<name>-status` that install makes: a pointer someone edited to name another
volume is not followed.

## The reconcile loop

`internal/daemon/reconciler.go` is a loop that runs a pass when the server changes: it subscribes to the Incus event stream, waits two seconds so that a burst of changes is one pass, runs a full pass after every subscription (nothing is replayed after a reconnect), subscribes again with a growing wait when the stream drops, and never goes longer than a resync interval between passes whatever the events say. Each thing a pass looks at gives one result (`internal/observe`): a state, a fixed reason, and since when, which is what the [states list](#the-states-list) carries.

**What runs on it is the comparison of [drift.md](drift.md)** (`internal/drift`, started by `tink daemon run` unless `--drift off`). For that it wakes on the events after which an object may differ from what was applied, or may have stopped differing (an instance, a profile, a custom volume, a network or a network ACL created, edited or renamed, and an instance started or stopped), resyncs every minute, and runs again at the instant a pass says it is waiting for: the end of a grace period, of a pause, or of the wait between two starts. A pass that could not read the server reports that and keeps what the last pass found, so a state's `since` is not lost to one failed read. The loop was built to keep generated files in step; the flags that started it then are gone ([removals/publishing.md](removals/publishing.md#a-helper-started-with-the-reconcile-flags)).

## Narrowing the daemon's certificate

**Status: built (#252); unit-tested, and run live on a local Incus 7.5.1 server on 2026-10-26 (L-2026-10-26c). Declaring it in a stack (`authz: narrow`, #284) is unit-tested against fakes and was run live on the same server (L-2026-10-26d). The rights for keeping what stacks own as applied were measured and run live on Incus 7.8 on 2026-12-24 (L-2026-12-24), with a helper installed by `tink helper install` and narrowed by `authz: narrow`.** Nothing narrows a certificate until you run `apply`, or a stack that says `authz: narrow` is applied.

The daemon's certificate is trusted without restriction, and an unrestricted certificate can do anything on the server, including what reaches the host as root (an edit right on an instance covers its devices). `tink daemon authz` narrows it to what the daemon does, without touching anyone else:

```
tink daemon authz plan  [--status-volume POOL/VOLUME --status-project PROJECT] [--rules] [--script]
tink daemon authz apply [same flags]
tink daemon authz remove
```

It generates an authorization scriptlet (`internal/authz`) and routes the class of unrestricted TLS clients to it (`authorization.client.tls: scriptlet`). The script gives the daemon's certificate, found by its name in the trust store (`--identity`, default `tink-helper`, the name `tink helper install` gives it) and identified by its fingerprint, exactly its rules, and judges **every other client as Incus judges it without the script** (an unrestricted TLS client and an OIDC client are allowed, anything else is not). The certificate itself is not enrolled again: it is narrow from the moment the scriptlet and the route are installed, in one write. Give `plan` and `apply` the status volume the daemon publishes on; with what the server holds, it decides the rules.

**The rules** are the pairs the daemon was asked for, recorded with the daemon as a TLS client against a scriptlet that logged every request (on Incus 7.5.1: a scheduler, a copy with its restore point and the status write; on Incus 7.8: a comparison that put back one object of each kind and started a stopped instance), and no others:

| Reads, everywhere | the server, projects, pools, volumes, images, instances, profiles, networks, network ACLs, and the lifecycle events of every project |
|---|---|
| Writes | the config of its status volume; for each volume that carries a copy policy, its config and snapshots, and the restore points it creates on a target pool of this server (`VOLUME-bk-*`); **each object a stack owns that carries an applied record** (an instance, a profile, a custom volume, a network, a network ACL: an edit right on that object by name), and the state of such an instance |
| Never | an edit right on an instance, a profile, a network or an ACL that no stack owns; an instance's files, exec, console, snapshots or backups, even one a stack owns; creating instances, projects, certificates, the server's config, privileged events, and any volume it neither copies nor keeps |

**What the write rights mean.** An edit right on an instance covers its devices, and a device can be a way into the host. Before the daemon corrected anything its certificate held no edit right on any instance, and the narrowing was close to a confinement. A daemon that puts back an instance's settings needs that right on the instances it keeps, so on a server where it corrects, the narrowing limits the certificate to **the objects tink made** and is not a confinement: whoever holds the certificate can change those instances. Incus's edit right also includes delete. What keeps the daemon from deleting is that the code that does this work has no call that deletes, stops or creates (`internal/drift`, and a test that reads the package for one). The rules are the same whether the daemon runs with `--drift correct` or `--drift report`.

The volumes it copies and the objects it keeps are read from the server when the script is generated, and each is named in a rule, so the script is out of date as soon as an apply creates or deletes one. **`plan apply` ends by rewriting it** when the server is narrowed by a scriptlet of tink's, and says so in one line (`daemon: the rules of its narrowed certificate were rewritten ...`); it does not touch a server that is not narrowed. If that write fails (the person applying may not edit the server's config) the apply still succeeds, with a warning that names `tink daemon authz apply`. Until the rules are rewritten the daemon cannot write the new object and reports it as one it could not put back.

**What it will not do.** It replaces a scriptlet only when it starts with tink's marker line, and refuses, saying why, when `authorization.scriptlet` holds anything else or when `authorization.client.tls` is set to something other than the scriptlet. It refuses a restricted certificate: Incus judges those by `authorization.client.tls-restricted`, a different class that this does not route. It never runs for the local Unix socket, which is the way back: **`incus config unset authorization.client.tls` on the host undoes it**, and `tink daemon authz remove` does the same and deletes the script.

**Declaring it in a stack.** `authz: narrow` on the stack's `kind: helper` asks for the same thing, with the daemon's choices read from the helper on the server: the status volume its instance points at. `plan` then says, for every helper it adopts, declared or not, how the certificate stands:

| `plan` says | when | what `plan apply` does |
|---|---|---|
| `the daemon's certificate is unrestricted` | nothing narrows it, and the stack does not ask | nothing |
| `narrow the daemon's certificate: install an authorization scriptlet ... (N rules)` | the stack asks, and it is unrestricted | installs the script and the route |
| `the daemon's certificate is narrowed (N rules)` | the stack asks, and the script is exactly today's | nothing: a second plan says no changes |
| `rewrite the authorization scriptlet ... (N rules)` | the stack asks, and what the daemon touches (a volume) has changed since the script was written | rewrites it |
| `narrowed and the stack does not say so`, with a warning when the rules no longer match what the daemon touches | the stack does not ask | nothing: removing the field does not widen the certificate again, and `tink daemon authz remove` is the way back |
| BLOCKED, with the reason | a scriptlet tink did not generate, a route someone chose, a restricted or missing certificate, or two helpers in the stack asking | nothing |

A helper that is not installed yet plans `then narrow its certificate`, and `apply` does it right after the install; if the install worked and the narrowing did not, the error says both. The authorizer is one scriptlet and one route for the whole server and the daemon's certificate is found by one name in the trust store, so keep the field on one helper per server: two in one stack are BLOCKED, and a second stack that asks for another helper on the same server is not detected (a script that names a different certificate looks the same as the same helper enrolled again with a new one, and is rewritten).

**Declared, measured** (L-2026-10-26d, a local Incus 7.5.1, a helper installed from a development build with `--binary`): `plan` before said the certificate was unrestricted; with `authz: narrow` it said it would narrow it (6 rules), `plan apply` did, and a second plan said no changes. The helper, restarted under the narrowed certificate, published its status again. `tink daemon authz remove` took it back, and `plan` then said unrestricted. **Not run live:** the install-then-narrow of a helper that is not there yet (a development build has no helper image for `plan apply` to install from), and the BLOCKED states, which are tested on fakes.

**What was measured** (a local Incus 7.5.1): with the script installed, the daemon, run as that certificate, scheduled and made two copies with restore points and published its status. It was **refused** editing, executing in or stopping an instance, editing a network, a project or the server's config, creating a certificate, and editing a volume it does not copy. It could still list every project. A second unrestricted client edited an instance, ran a command and edited a network as before, the local socket was unaffected, and after `remove` the daemon's certificate could edit an instance again. (The measurement was taken with rules for a reconciler as well, which have since been removed; the rules that are left were all part of it.)

**Not run:** a production-like host; pruning of old restore points and expiry of snapshots under the narrowed certificate; a copy to a remote target (its rights are the remote server's); a check that repeats these requests on another Incus version (the shape of the scriptlet's `details` has changed between versions with no changelog entry, so a new version is tried with `plan` and a real request before it is trusted); and the helper installed by `tink helper install`, which is the same certificate but has not been narrowed here.

## The status document

A daemon started with `--status-volume NAME` (and `--status-pool`, default `default`, and `--status-project` if the volume is not in the connection's
project) publishes what it is doing on that custom volume's config, under `user.tink.outcome.helper.status`:

```
tink daemon run --jobs /var/lib/tink/jobs --status-volume helper-status --status-pool default --status-project tink-helper
```

This is what `tink helper install` sets up. The helper's **instance**, which `install` creates and the helper never writes, carries two keys:

| Key on the helper's instance | |
|---|---|
| `user.tink.outcome.helper` | the marker: this instance is a helper, and the job protocol it speaks |
| `user.tink.outcome.helper.status-volume` | the pointer: `POOL/VOLUME`, where its status document is. The volume is in the instance's own project |

`tink helper status`, `plan`, `kind: helper` and the rest find the helper by the marker, follow the pointer, and read the document from the volume. They see the
same document wherever it was kept; nothing downstream of that read knows the difference.

**A helper installed before the status volume** (`--status-instance NAME`, which `install --status-on-instance` still makes) publishes on its own instance's
config instead (by a PATCH of just that key, as it always did) and has no pointer. It is read exactly as it was, and nothing migrates it: `tink helper remove` and `install` again gives a new one the new
shape.

The document is one line of JSON, written whole under that one key. On a volume the write is a read of the volume and a write of its config with the ETag that
was read, **keeping every other key as it was**; if the volume changed in between, Incus refuses the write and it is read and written again (up to three times).

| Field | Meaning |
|---|---|
| `version`, `tz`, `started-at` | which tink, which time zone schedules run in, and when it started |
| `job-proto`, `policy-proto` | the job-directory protocol it speaks, and the **newest copy-policy protocol it can read** |
| `written-at`, `heartbeat` | when it was written (an RFC 3339 UTC instant to the whole second), and how often it is written when nothing changes (a Go duration string, `10m0s`) |
| `states` | **one list** of what the daemon found, one record for each thing it keeps or watches ([The states list](#the-states-list)) |
| `paused-until` | when the pause the daemon read ends (`tink daemon pause`, [drift.md](drift.md#pausing)); left out when it is not paused |
| `events` | the last few things the daemon did, at most 20, the oldest first ([The events list](#the-events-list)) |
| `last-job` | the newest finished job: `id`, `state`, `finished-at` |
| `running-jobs`, `queued-jobs`, `draining` | the jobs in the job directory right now (left out when zero), and whether the helper is starting none (an upgrade waits for `running-jobs` to reach zero) |
| `remotes` | the Incus servers the helper can reach by name: `host`, and any added with `tink helper remote add` (name, address, project; no credential). Absent from an older helper, which is why a missing list is not read as "none" |
| `alerts` | whether a webhook and a heartbeat address are set (`webhook`, `heartbeat`), how many messages wait to be delivered (`undelivered`) and a fixed `reason` when alerts are not getting out. It holds **no address**; left out when neither is set ([alerts.md](alerts.md)) |

It holds **no error text**. Errors from Incus and its drivers can echo credentials, so the reasons it gives for something Incus refused are fixed
phrases, and the detail stays in the job's log.

### The states list

**Status: built (#310); unit-tested against fakes, and run live on a disposable Incus 7.5.1 server over `--remote` on 2026-11-09 (L-2026-11-09b), with the reconciler that kept generated files, which has since been removed:** a state kept its `since` while it and its reason stayed the same, got a `since` of its own when it changed, and the states and events were unchanged after two daemon restarts. What fills the list today is the backup scheduler and the comparison of what stacks own with what was applied ([drift.md](drift.md); run live on Incus 7.8, L-2026-12-24).

`states` replaced three lists (`skipped`, `failing`, `reconciles`) that had two shapes, so that health and a notifier iterate one thing (what to do about a helper that still publishes the old document: [the removal page](removals/status-states-list.md)). Each record says what
was found and since when:

| Field | Meaning |
|---|---|
| `what`, `resource`, `target` | what is kept or watched and which one of it. `what` is `backup` (a volume or a copy; `resource` is the volume and `target` the copy's other end) or `declared` (an object a stack owns, compared with what was applied to it; `resource` is its address, `instance/PROJECT/NAME`, and a record with no `resource` is the comparison as a whole) |
| `state` | `converged` (it is as it should be, whether or not this pass had to write it), `drifted` (it differs from what was applied and the daemon is waiting, paused or told to leave it: not a problem), `blocked` (a refusal stopped it, on purpose, and nothing was written), `skipped` (there is nothing to keep, a volume is not copied, or tink is working on the object) or `failing` (something could not be read or written, an instance did not start, or a copy keeps failing) |
| `reason` | a fixed phrase, left out when the state is `converged`. Never error text |
| `since` | when this state began. It is kept while the state **and** the reason stay the same, and starts again when either changes, so a pass that finds the same thing changes nothing in the document. For a failing copy it is the `failing-since` stamp on the volume, the real onset |
| `failed-at`, `failures` | a failing copy only: when its latest attempt failed (it moves with each) and how many in a row |

A volume the helper will **not** copy (a policy of a protocol it does not read, one that does not parse, a pool it cannot list, a volume it cannot read) is a
record with `what` `backup` and the state `skipped`, and it has a `since` like any other. A copy that has failed since its last success is one with the state
`failing`. `tink helper status` and `Evaluate` read these, and health judges all of them ([health](#health-what-the-document-says)): a skipped volume, a failing copy and
anything else that is `blocked` or `failing` each make the helper **degraded**. A `drifted` or `skipped` object does not: the daemon is doing what it should. The same rule decides
what the daemon sends a message about ([alerts.md](alerts.md)): a state degrades the helper exactly when it is a message.

An object that is as applied has no record in the list, so the list stays short: only the comparison as a whole (`declared`, `converged`) says that the daemon is comparing. The states and reasons of `declared` are in [drift.md](drift.md#what-you-see).

**One rule for "since", and it survives a restart.** One clock keeps `since` for every state: the reconciler's and the volumes'. At startup the daemon reads its
own stored document, from the key and the place it publishes to (so it needs no right it does not already hold), and seeds the clock from it. A seeded entry
keeps its `since` if the first fresh pass reports the same state and reason, starts again if the pass reports something else, and is dropped if the pass does not
report it; until a pass confirms it, it is not published. A document that cannot be read (not JSON, no protocol, a newer protocol, a volume that cannot be read)
seeds nothing and the clock starts empty: there is no version handling. The log gets a line when a state changes, and so a restart does not announce every standing
problem again.

### The events list

`events` is what the daemon **did**, as opposed to what it found: `event`, `what`, `resource` and `at` (the time, an RFC 3339 UTC instant). It has a fixed
set of two words and holds **no content**:

| Event | When |
|---|---|
| `healed` | something was put back the way it was applied |
| `restarted` | an instance that was stopped and is declared running was started again |

The comparison of [drift.md](drift.md) writes them, with the object's address as `resource`.

Only the most recent 20 are kept, oldest first. A new event is a change, so the document is written at once. The list is read back at startup with the states, so it
survives a restart. A pass that finds nothing to do adds nothing.

**When it is written.** When something in it changes, and every `--status-heartbeat` (default 10 minutes) when nothing has. Every write is
one lifecycle event in the log of anything listening and about 90 ms of the Incus daemon's CPU, so it is not written on every tick. The daemon
offers it to the publisher every 10 seconds; the publisher compares and usually does nothing. With `--status-instance` it also marks the instance with
`user.tink.outcome.helper` on the first write, so a daemon started by hand is found by the commands below as well. With `--status-volume` it does not: the
marker and the pointer are `install`'s, because the helper holds no right to write its instance. A daemon started by hand with `--status-volume` is found
once its instance carries both (`incus config set INSTANCE user.tink.outcome.helper=2 user.tink.outcome.helper.status-volume=POOL/VOLUME`; the marker's value is the job protocol, which is 2).

**A document that does not say when it was written is not healthy.** The staleness test needs `written-at` and `heartbeat`. A document without either (written by another
version, edited by hand, or damaged) cannot be shown to be fresh, so the helper is judged **degraded**, with the reason `its status document has no write time (written-at)` (or
`no heartbeat`), and never healthy: a helper that had stopped would otherwise read as well for ever. There is no version logic in this: `status` protocol 3 is the document
described above, a reader refuses a newer protocol, and an older document is judged by what it says like any other.

**Why config on a volume.** Reading it costs no event (reading a file out of an instance does), and it is still there when the helper has
stopped, which is the case that matters. That would also be true of the instance's own config; it is on a volume because of what the write needs.

**What the write needs from Incus.** One edit right, on **one volume** (the status volume): a read of it, and an update of its config. It used to be an
edit right on the helper's **own instance**, and an edit right on an instance also covers its devices. A measured lab showed that is a route to root: the
helper could give itself a `proxy` device to the Incus unix socket and drive Incus as root through it **[lab; the authorization lab in the author's platform
repository, `authz-lab/`]**. A volume has no devices, so an edit right on it reaches nothing else. The point of the move is that the credential the helper runs
under need hold **no edit right on its own instance**, or on any instance for the sake of the document. Nothing here restricts the certificate (it is unrestricted unless narrowed, see "Not confined" above), and a daemon that corrects holds an edit right on the instances stacks own for another reason ([above](#narrowing-the-daemons-certificate)): this takes away
the one reason every helper would have had to be given an instance right.

**A status volume that cannot be read** is not "healthy" and not "no status yet". The helper is listed all the same, and judged **degraded** with the reason
`cannot read its status volume POOL/NAME: <why>` (or **down**, with that as an added reason, if its instance is stopped). A document left on the instance
itself is ignored once the instance points at a volume, so a stale one cannot stand in for it.

## `tink helper status`

```
tink helper status [--check] [--json] [--instance NAME] [--project P]
```

Finds the helper (any instance marked `user.tink.outcome.helper`, in any project), reads its document (from the volume the instance points at, or from the
instance for an older helper), and judges it from that and from the state of its instance:

| | |
|---|---|
| **healthy** (exit 0) | running, heard from recently, no volume skipped, no copy failing, nothing blocked or failing, and the last job did not fail |
| **degraded** (exit 1) | running and heard from, but skipping a volume, failing a copy, something it keeps **blocked** or **failing**, the **last job failed**, draining, **alerts not getting out**, or saying nothing useful (no document yet, one it cannot read, one with no write time or heartbeat, or a status volume that cannot be read) |
| **down** (exit 2) | the instance is stopped, there is no helper, it has been silent for more than **2.5 heartbeats**, or its certificate is not in the host's trust store |

A last job that was `cancelled` is not a problem: a cancelled job was stopped on purpose. A last job that `failed` is
degraded **whenever it is the last one**, even when the copy it was about is also listed as failing: one rule, and the next job that finishes (whatever its state)
takes its place in the document and clears it. The duplicate line is harmless, because a notification comes from the states and not from these lines.

`--check` prints one line per helper and sets the exit status, so cron, a monitor or Home Assistant can poll it. Without `--check` it prints the
details and exits 0 whatever it found (unless it could not look). The details list each finding that judged the helper, the pause when the daemon is under one (`paused: until ...`; a pause is not a health problem), then the volumes skipped (with since when) and the copies failing, then `states`: what the daemon keeps,
each with its state, its reason and since when, `events`: what it did lately, oldest first, and `alerts`: whether a webhook and a heartbeat address are set (never what they are). `--json` prints everything.

```
$ tink helper status --check
degraded: tink-helper/helper: tenant/lib is skipped: user.tink.intent.backup.policy was written for protocol 2; this tink speaks 1
$ echo $?
1
```

`--json` prints a list with one object per helper: `project`, `name`, `instance-state` (the instance's own state, `Running`, `Stopped`, ...), `health` (`healthy`, `degraded` or `down`), `exit-code` (0, 1 or 2, the same as `--check` sets), `findings` (what judged the helper: a list of objects with `severity`, `reason`, `subject` and `detail`, [below](#health-what-the-document-says); it replaced the list of strings `reasons`, [the removal page](removals/status-json-findings.md)), `status-volume` (`POOL/VOLUME`, left out for a helper that keeps its document on its instance) and `status` (the [status document](#the-status-document) as it was read, left out when there was none). Every key is spelled with hyphens, like the status document's: **a script that read `instance_state`, `exit_code`, `status_volume`, `last_job`, `job_proto`, `policy_proto`, `running_jobs` or `queued_jobs` must read the hyphenated name** ([the removal page](removals/stamp-and-key-names.md) has the full list). In `jq` a hyphenated key takes brackets:

```
$ tink helper status --json | jq -r '.[0]["instance-state"], .[0]["exit-code"]'
Running
1
$ tink helper status --json | jq -r '.[0].status["last-job"].state'
succeeded
```

### Health: what the document says

**Status: built (#311); unit-tested against fakes, and run live on a disposable Incus 7.5.1 server over `--remote` on 2026-11-09 (L-2026-11-09e):** `tink helper status --check` said healthy (exit 0); with a state `blocked` it said degraded (exit 1) with the reason, its subject and its detail, and `--json` carried the same as a finding; with the cause removed it said healthy again (exit 0). Not run live: a failed last job, a failing copy, the `plan` warning for an adopted helper, and the backup hand-off.

Health is judged in two parts. **`Evaluate`** needs the server: whether the instance is running, whether the status volume could be read, whether the document has
gone quiet for longer than its heartbeat, and (`CheckTrust`) whether the helper's certificate is still trusted. **`JudgeStatus(status, now)`** needs only the
document and the time, so anything that holds the document can run it; `Evaluate` calls it, and nothing about the existing verdicts changed when they were split.

Each reason is a **finding** (the one finding type): a **warning** when it makes the helper degraded and an **error** when it makes it down, a fixed **reason**
phrase that names the kind of problem and carries no name or count (so it can be sent outside the site), a **subject** (the thing it is about, as the document names it:
`backup/lib`, or the helper's instance, `instance/tink-helper/helper`) and a **detail** for a person that may name volumes and files.
The document holds no error text, so the detail adds no exposure that the document does not already have.

| Reason | Severity | When |
|---|---|---|
| `the helper's instance is not running` | error | the instance is stopped |
| `the helper has gone quiet` | error | silent for more than 2.5 heartbeats |
| `the helper's certificate is not trusted` | error | its certificate is not in the host's trust store |
| `the status volume cannot be read` | warning | the volume the instance points at could not be read |
| `the status document cannot be read` | warning | it is there and is not JSON, has no protocol, or is for a newer protocol |
| `the helper has published no status document` | warning | it is running and has published nothing |
| `the status document has no write time` / `has no heartbeat` | warning | it cannot be shown to be fresh |
| `a volume is skipped` | warning | one for each volume the helper will not copy |
| `a copy is failing` | warning | one for each copy that has failed since its last success |
| `a reconcile is blocked` / `is failing` | warning | a state the document carries that is `blocked` or `failing` and is not a copy |
| `a job failed` | warning | the last finished job failed |
| `alerts are not getting out` | warning | a message is waiting to be delivered, the heartbeat address does not answer, or the alerts file cannot be used ([alerts.md](alerts.md#when-a-message-cannot-be-delivered)) |
| `the helper is draining` | warning | an upgrade is in progress, or a drain was left behind |

`tink helper status` prints each detail with its reason after it (`  - the copy of lib to nas is failing, 7 in a row [a copy is failing]`), `--check` joins the
details on one line, and `--json` prints the findings. `plan` raises one warning for each, with the same reason and subject and the detail under "the daemon helper is
degraded" (or "down"). The backup hand-off is unchanged: it refuses a helper that is down, and takes one that is degraded.

**"Down" is the one the helper cannot report for itself**, which is why it is judged from outside, from a document that is still on its volume
after the helper has gone. The daemon sends a message for the states that are a problem and asks for a heartbeat address while it runs
([alerts.md](alerts.md)); a helper that is down is noticed by the heartbeat stopping, or by polling `--check` from another machine.

**Under `--remote`.** It works from anywhere that can reach the server: it reads instance config, and the status volume's. `daemon run` itself accepts a remote (the
helper runs as a client of its own host).

## The image, and releasing it

`build/helper/Containerfile` is the helper image: the static tink binary in a small base (alpine, pinned by digest) that has CA certificates and a shell,
about 27 MB. It builds no Go itself: the workflow compiles the binaries and the image carries exactly those.

`.github/workflows/helper-image.yml` builds it for **amd64 and arm64**, with the version compiled in (`-X main.injectedVersion=<tag>`, which is what `tink
version` reports and what `tink helper install` uses to pick its image; a build in a container has no `.git`, so nothing else could tell two builds apart).
On a pull request that touches the image it only builds, so a broken Containerfile or workflow is found early. **On a tag it also publishes:**

```
git tag v0.1.0 && git push origin v0.1.0        # publishes ghcr.io/minihci/tink-helper:v0.1.0, multi-arch
```

**Check that a host can pull it without a login.** `v0.1.0` was public as soon as it was published: a request for its manifest with no credentials returned both
architectures (the image carries the `org.opencontainers.image.source` label, which links the package to this repository). A package can start out private,
though, so after the first publication of anything new, try `podman pull ghcr.io/minihci/tink-helper:TAG` without logging in, and if it is refused change the
package's visibility in the repository's package settings.
To try the image locally: build the binaries into `dist/tink-linux-<arch>` as the workflow does, then `podman build -f build/helper/Containerfile .`.

**The command-line binaries.** `.github/workflows/release.yml` runs on the same tags. It builds tink for macOS and Linux, `amd64` and `arm64`, with the same version
compiled in, as `tink_<version>_<os>_<arch>.tar.gz` (the binary alone), plus a byte-identical copy of each named `tink_<os>_<arch>.tar.gz`, and attaches them to the
GitHub Release for the tag with a `checksums.txt` that lists all eight. Before it
publishes it checks that the checksums match, that there are eight archives and each holds one file, that each version-less archive is identical to its
versioned one, and that the Linux `amd64` binary reports the tag. A tag with a suffix
(`v0.2.0-rc.1`) is published as a pre-release and any other (`v0.1.1`, even before 1.0) as an ordinary release, so `releases/latest` always points at the newest
ordinary one. On a pull request that touches the workflow it only builds and checks. The binaries are not signed: a macOS binary downloaded with a browser is quarantined until `xattr -d
com.apple.quarantine tink`, and one fetched with `curl` is not. A binary from a release is a "release build", so `tink helper install` with no flag installs the
image published for the same tag.

`v0.1.1` was the first release to carry them, and `v0.1.2` the first to carry each archive under a version-less name as well. Observed: the `linux/amd64` binary
in an archive is byte-for-byte the one inside the image (the two workflows build them separately). For `v0.1.2`, `releases/latest/download/tink_darwin_arm64.tar.gz`
returns the archive (it returned 404 for `v0.1.1`, which has only the versioned names), byte-identical to its versioned twin, and each has its own verifying line in
the eight-line `checksums.txt`; the downloaded binary reports `tink v0.1.2`. The URL points at the newest *ordinary* release: a pre-release (a tag with a suffix) is
never "latest".

```
curl -fsSLO https://github.com/minihci/tink/releases/latest/download/tink_darwin_arm64.tar.gz        # the latest release; also darwin_amd64, linux_amd64, linux_arm64
curl -fsSLO https://github.com/minihci/tink/releases/latest/download/checksums.txt
grep ' ./tink_darwin_arm64.tar.gz$' checksums.txt | shasum -a 256 -c -                                # sha256sum -c - on Linux
gh release download --repo minihci/tink --pattern 'tink_darwin_arm64.tar.gz'                          # the same archive with gh (the exact name: '*darwin_arm64*' also fetches the versioned one)
curl -fsSLO https://github.com/minihci/tink/releases/download/v0.1.2/tink_v0.1.2_darwin_arm64.tar.gz   # a particular version
```

