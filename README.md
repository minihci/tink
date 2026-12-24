# tink

tink is a convergence tool for [Incus](https://linuxcontainers.org/incus/). You declare a workload in a file; tink makes Incus match it, keeps it matching, and removes what the file no longer names.

It is one binary and it keeps no state of its own: everything it knows is written on the Incus objects it made. An instance tink made is an ordinary Incus instance, and you can stop using tink at any time.

**Where it stands.** The first complete version, the MVP ([the design](docs/superpowers/specs/2026-12-23-mvp-design.md), [the roadmap](docs/roadmap.md)), is built and has been run live on a disposable Incus 7.8 server; it will be `v0.3.0`. The table below says how far each command has been run. What comes after it is on the roadmap.

**What you need.** An Incus server, and `tink` run where it can reach it: on the server itself as a user who can use Incus, or from another machine with `--remote` ([docs/remote.md](docs/remote.md)). Nothing else is installed on the server: the part of tink that keeps things as you declared them runs in an Incus instance, the helper. [Building and installing](#building-and-installing) is below. **Coming from tink 0.2:** [docs/adopting.md](docs/adopting.md) is the order to move a server and its stack files, and how to bring apps that no stack owns under one.

## A first stack

A stack is a YAML file of documents, one per thing:

```yaml
kind: stack
name: status                  # the stack's name: what tink stamps on everything it makes for it
---
kind: storage-volume
name: uptime-kuma-data
pool: default
backup:
  none: "a first try"         # every volume says how it is backed up, or why it is not
---
kind: instance
name: uptime-kuma
image: docker.io/louislam/uptime-kuma:2
config:
  boot.autostart: "true"
devices:
  web: {type: proxy, listen: "tcp:127.0.0.1:3001", connect: "tcp:127.0.0.1:3001"}
  data: {type: disk, pool: default, source: uptime-kuma-data, path: /app/data}
```

```
tink plan status.yaml          # what would change; reads only
tink plan apply status.yaml    # make it so
tink plan status.yaml          # no changes
```

To have it **kept** that way, install the helper once on the server, and tell it where to send a message:

```
tink helper install                                            # an Incus instance that runs tink's daemon; a build of your own needs --binary FILE
tink helper alerts set --webhook URL --heartbeat URL           # optional: who is told when something fails
```

From then on a setting changed by hand is put back after two minutes, an instance that stops is started again, scheduled copies of volumes are made, and `tink plan` ends with what the helper did. To take the app away again, remove it from the file and apply: the instance is deleted after a question, and its volume is kept.

`config:` and `devices:` are Incus's own keys, so what `incus config show` prints pastes in. There are three other ways to get a stack:

- `tink run` takes a `docker run` line, creates the instance and writes `NAME.yaml`, the stack of that app, which then plans as no changes ([docs/docker-to-tink.md](docs/docker-to-tink.md#the-file-it-leaves));
- `tink compose import` turns a Compose file into a stack ([docs/import.md](docs/import.md));
- `tink export` writes the stack for instances that already exist, and checks it by planning it ([docs/export.md](docs/export.md)).

[corpus/stacks/](corpus/stacks/README.md) has ten stacks made from popular projects' own install pages.

## Commands

| Command | What it does | How far it has been run |
|---|---|---|
| `tink plan` / `tink plan apply` | compares a stack with the server and says what would change; `apply` makes the change, level by level ([docs](docs/resolver-architecture.md)) | live against real stacks on several servers (Incus 7.4 to 7.8); the corpus stacks were applied from nothing on Incus 7.8 on 2026-12-24 and a second plan said no changes. Not run live: the 5 and 30 minute deadlines on Incus calls and their `OUTCOME UNKNOWN` report |
| `tink plan explain` | shows what the passes that run before a plan filled in: the stack's defaults, the image names ([docs](docs/plan-explain.md)) | live on Incus 7.8 (L-2026-12-24) |
| `tink run` | a `docker run` line, translated onto Incus ([flag table](internal/dockerrun/DESIGN.md)); writes `NAME.yaml`, a stack of its own that the helper keeps ([docs](docs/docker-to-tink.md#the-file-it-leaves)) | live on a disposable host; the file on Incus 7.8 with six apps (L-2026-12-24) |
| `tink export` | live instances back into a stack that plans as no changes ([docs](docs/export.md)) | live: an instance made with `tink run`, and a real Mosquitto |
| `tink compose import` | a Compose file in, a stack out, or a refusal that names the key ([docs](docs/import.md)) | unit-tested against the compose files of 17 popular projects (14 of 18 import, 4 are refused with a reason); imported stacks were applied on local servers and answered |
| `tink secret` | secrets encrypted with age in a file you can commit ([docs](docs/secrets.md)) | live on a real stack |
| `tink backup run` / `restore` / `verify` / `forget` | copies of storage volumes to another pool or another Incus server, and restores that prove a copy is usable ([docs](docs/volume-backup.md)) | live: pool targets and an Incus remote over a tunnel |
| `tink helper install` / `upgrade` / `remove` / `remote` / `status` | the helper: an Incus instance that runs `tink daemon run`, so scheduled work needs nothing installed on the host ([docs](docs/helper.md)) | live: installed from the published image, made the scheduled copies on its own, restarted after being killed, upgraded between releases; an upgrade to a binary that does not start put the old one back (Incus 7.8, L-2026-12-24). A host reboot has not been tried |
| `tink daemon run` | what the helper runs: the backup scheduler, the job executor ([docs](docs/daemon-jobs.md)), and the comparison that puts back what was changed by hand ([docs](docs/drift.md)) | live, in the helper; drift correction live on Incus 7.8 under a narrowed certificate (L-2026-12-24), including an instance that will not start (five attempts, then it gives up and says so) and an Incus restart under the daemon. Not run live: a virtual machine, a host reboot |
| `tink helper alerts set` / `show` / `clear` / `test` | a webhook that gets one message when a copy fails or something cannot be put back, and one when it is right again; a heartbeat address that is asked for while the helper runs ([docs](docs/alerts.md)) | live on Incus 7.8 (L-2026-12-24), with a local receiver |
| `tink daemon pause --for 1h` / `resume` | the daemon puts nothing back for a while (at most 24 hours); it still reports and still copies ([docs](docs/drift.md#pausing)) | live on Incus 7.8 (L-2026-12-24) |
| `tink daemon authz` | narrows the helper's certificate to what it does; a stack asks for it with `authz: narrow` on its `kind: helper` ([docs](docs/helper.md#narrowing-the-daemons-certificate)) | live on a local Incus 7.5.1 (L-2026-10-26c, L-2026-10-26d) and, with the rights for drift correction, on Incus 7.8 (L-2026-12-24); not on a production-like host |
| `tink remote` / `--remote NAME` | run any command against a remote Incus server from the client configuration ([docs](docs/remote.md)) | live from a laptop |

## What a stack can say

| Kind | What it is |
|---|---|
| `stack` | the stack's name, a default project, and `defaults:` for what every resource repeats ([docs](docs/stack-defaults.md)) |
| `project`, `profile` | Incus's own |
| `network` | a managed bridge. A change to a bridge that instances are using is blocked unless the resource says `disruptive: true` ([docs](docs/network.md)) |
| `network-acl` | a list of firewall rules, attached to a bridge or a NIC with `security.acls`. The rules of a declared ACL are converged: a rule dropped from the stack is removed ([docs](docs/network-acl.md)) |
| `storage-volume` | a custom volume, with a `backup:` block: snapshots, copies, a verification, or `none:` with a reason ([docs](docs/volume-backup.md)) |
| `backup-target` | where copies go: a pool, or another Incus server |
| `instance` | a container, an OCI application container or a VM. `update` says what happens when its image moves: report, ignore, or rebuild ([docs](docs/image-updates.md)). `state: stopped` declares it stopped ([docs](docs/drift.md#declared-stopped-state)) |
| `file` | a file in an instance, placed before its first start when it is new ([docs](docs/first-start-files-design.md)) |
| `exec` | a command in an instance, guarded so that it runs only when needed ([docs](docs/exec-output-check-design.md)) |
| `image` | an image the server should hold |
| `helper` | the helper: adopted and reported on when it is there, installed when it is not ([docs](docs/helper.md#declaring-it-in-a-stack)) |
| `incus` | the escape hatch: arguments for the local `incus` command |

**Whose is it.** Every object `plan apply` creates for a named stack carries two stamps from the creation request on: the stack's name (`user.tink.intent.stack`) and the address of the object itself (`user.tink.intent.resource`), so that a copy (`incus copy` keeps every `user.*` key) can be told from the original. Beside them is a record of what was applied (`user.tink.intent.applied`). An object that already exists is not claimed by an ordinary apply; `tink plan apply --adopt` claims what the stack declares, in one pass that restarts nothing. See [docs/ownership.md](docs/ownership.md).

**What `plan` tells you besides changes:** what is blocked and why; image drift, by fingerprint; a volume with no backup answer; and, for each object that exists, what it carries that the stack does not declare ([docs/plan-extras.md](docs/plan-extras.md)). A NIC on a network that does not exist is blocked in the plan, not found out by the apply. `plan apply` prints each resource as it finishes, and says when it starts creating an instance and every 30 seconds while the server is still fetching its image.

**What stays as you applied it.** The helper compares every object a stack owns with the record of what was applied to it. A setting, a device, an instance's profile list or a firewall rule that was changed by hand is put back after two minutes, and a stopped instance that is declared running is started again. A setting that needs a restart is put back only while the instance is stopped. The helper never deletes, stops or creates anything; `tink daemon pause --for 1h` has it leave everything alone for a while, and `heal: none:` with a reason on a resource has it only report that one. `plan` ends with what it did and what it could not do ([docs/drift.md](docs/drift.md)).

**Who is told.** `tink helper alerts set --webhook URL --heartbeat URL` gives the helper a webhook and a heartbeat address. It posts one message when a copy fails or it cannot put something back, and one when that is right again; it asks for the heartbeat address every few minutes while it runs, so a service on the other end notices when it stops. The addresses are kept in the helper and never printed or logged ([docs/alerts.md](docs/alerts.md)).

**What tink removes.** On an object the stack declares: a setting, a device or a firewall rule that the stack applied before and no longer declares. Anything set by hand stays. And whole objects: what carries the stack's stamps and is in none of the files given is listed by `plan` and deleted by `plan apply` after it asks (`--yes` answers for a script). Storage volumes and virtual machines hold data, so they are kept and listed until `--delete-data`; what something else still uses is kept too. Nothing is deleted when a file failed to load or the apply left anything blocked or failed ([docs/ownership.md](docs/ownership.md#removing-what-is-no-longer-declared)).

**Exit statuses, for scripts.** `plan`: 0 no changes, 2 there are changes (deletions count), 3 something is BLOCKED, 1 a failure. `plan apply`: 0 converged, 3 something was left BLOCKED or SKIPPED, 4 converged but what is no longer declared was not deleted (nobody said yes), 1 a failure. Both end with a `summary:` line.

## Secrets

A stack can refer to a secret as `${secret:NAME}` in an instance's `environment.*` values instead of containing it. Secrets are encrypted with [age](https://github.com/FiloSottile/age) in a `secrets.yaml` that is safe to commit, managed with `tink secret`, and never printed by `plan` or `apply`. See [docs/secrets.md](docs/secrets.md) for how it works and what it does not protect against.

## What tink does not do

- **It does not publish apps.** A name for an app, TLS, a proxy route and sign-on are yours to set up: a reverse proxy is an instance like any other, and its configuration is a `kind: file`. An earlier version worked these out from declarations; that was removed, and [docs/removals/publishing.md](docs/removals/publishing.md) says how to move a server that used it.
- **It is not a cluster manager.** One apply is one Incus server.

## Which Incus

tink talks to Incus through its own Go client (`github.com/lxc/incus/v7`, pinned in `go.mod`). It has been run against Incus 7.4, 7.5.1 and 7.8 and against nothing older, so no minimum version is known to work.

tink does not check API extensions itself. The client does, call by call: a server without the extension a call needs answers with `The server is missing the required "X" API extension` (a plan puts the resource's kind and name in front of it). `tink plan` reads every resource, so it finds a missing extension of any read before anything is applied; an extension that only a later step of an apply needs is found when that step is reached.

## Building and installing

```
go build -o tink ./cmd/tink
```

A tag (`v*`) builds binaries for macOS, Linux and Windows (`amd64` and `arm64`) and attaches them to its GitHub Release, next to the helper image ([docs/helper.md](docs/helper.md#the-image-and-releasing-it)).

```
curl -fsSLO https://github.com/minihci/tink/releases/latest/download/tink_linux_amd64.tar.gz       # also linux_arm64, darwin_amd64, darwin_arm64
curl -fsSLO https://github.com/minihci/tink/releases/latest/download/checksums.txt
grep ' ./tink_linux_amd64.tar.gz$' checksums.txt | sha256sum -c -                                   # shasum -a 256 -c - on macOS
tar -xzf tink_linux_amd64.tar.gz                                                                     # a directory holding the one binary, tink
```

They are not signed: a binary downloaded with a browser is quarantined by macOS until `xattr -d com.apple.quarantine tink`, and one fetched with `curl` is not.

On Windows the archive holds `tink.exe` and is also a `.tar.gz`, which the `tar.exe` that ships with Windows 10 and later extracts. `tink.exe` is a **client**: use it with `--remote` ([docs/remote.md](docs/remote.md#running-tink-from-windows)). The commands that run on a Linux host itself (`daemon`, the local `helper`) are not for it.

## Architecture

```
cmd/tink/            thin CLI entrypoint (cobra) - argument parsing only
internal/incusapi/   shared Incus API client, used by every capability
internal/incusconf/  the Incus client configuration (and built-in image remotes), for --remote
internal/dockerrun/  tink run, and the docker-run translation tink compose import shares - see internal/dockerrun/DESIGN.md
internal/instance/   the instance engine: create, apply config, start, qualify. What applying an instance IS; tink run, plan apply and the helper all use it
internal/imageconfig/ an OCI image's own ENTRYPOINT and CMD, read from its registry (Incus keeps them merged), for tink run
internal/compose/    tink compose import - a compose file in, a stack out (docs/import.md)
internal/prepare/    the one preparation `plan` and `plan apply` share: load, defaults, secrets, connect, qualify images, build the levels, in that order
internal/explain/    tink plan explain: what each pass of prepare made
internal/resolve/    tink plan / tink plan apply - see docs/resolver-architecture.md
internal/applied/    the record of what tink applied to an object (user.tink.intent.applied): its document, what plan and apply remove because of it; imports only ownership - see docs/ownership.md
internal/ownership/  the ownership stamps (user.tink.intent.stack and .resource): their keys, an object's address, and what an object's config says about whose it is; imports nothing here - see docs/ownership.md
internal/observe/    the one record of what the daemon found (a Result, the stored state record, the events) and the one clock for how long it has been true, seeded from the stored status document; imports only instant and finding
internal/instant/    the one way an instant is written and read (RFC 3339, UTC, whole seconds)
internal/finding/    the one shape for "something was noticed" (severity, reason, subject, detail), used by the backup checks and plan; imports nothing here
internal/secrets/    tink secret, ${secret:NAME} references, the output redactor - see docs/secrets.md
internal/backupext/  the seam between the resolver and backup: the backup block's declaration types and the interface the resolver asks; imports nothing here but internal/finding
internal/backupmeta/ what tink records on a volume (policy key, stamps, markers), the backup block's rules, the copy policy a volume carries and the schedule arithmetic; implements backupext
internal/volbackup/  copy, restore and verify a storage volume - see docs/volume-backup.md
internal/backuprun/  tink backup run: decide which copies are due, make them
internal/authz/      the rules for the helper's certificate, as an Incus authorization scriptlet
internal/drift/      what the daemon compares and puts back: an owned object against its applied record; it has no call that deletes, stops or creates - see docs/drift.md
internal/alert/      the daemon's messages to a webhook and its heartbeat requests: the alerts file, what is a problem, what was already said; imports only observe - see docs/alerts.md
internal/working/    the mark tink leaves on an object it is working on (user.tink.outcome.working), so the daemon leaves it alone
internal/daemon/     tink daemon ... (workers, the backup scheduler, the status document, the event-woken loop the comparison runs on)
internal/jobs/       the daemon's job queue, a directory - see docs/daemon-jobs.md
internal/helper/     tink helper ... - see docs/helper.md
internal/remote/     tink remote ..., the client configuration --remote uses - see docs/remote.md
```

One binary, not two: `tink daemon run` is a subcommand of the same `tink` binary, not a separate daemon binary or a client/server split. A thin client talking to a daemon's API only earns its complexity when the daemon owns state a one-shot invocation cannot otherwise see, and Incus's own daemon already owns everything tink cares about (`internal/daemon`'s package doc has the reasoning).

Each capability is a plain importable package, not logic embedded in the CLI layer, so another interface could reuse the code the CLI calls.

The CI commands, and how the code is kept, are in [CLAUDE.md](CLAUDE.md).
