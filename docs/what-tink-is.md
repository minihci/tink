# What tink is: the loop, the pieces and the helper

**Status: describes what is built, last updated 2026-12-24.** The target it is being built toward is [the MVP design](superpowers/specs/2026-12-23-mvp-design.md); what of that is built is in [the roadmap](roadmap.md). The one status table is the README's capability table; this page does not keep a second one. Words are explained in [the glossary](glossary.md). Claims are marked **[docs]** (this repository), **[lab]** (seen on a real host) or **[to confirm]**.

## The idea

tink is a convergence tool for Incus. A person declares a workload in a file; tink makes Incus match it, keeps it matching, and removes what the file no longer names. It does not replace Incus or anything that runs in it: an instance tink made is an ordinary Incus instance, and everything tink knows about it is written on it. The one hard requirement is that Incus exists and tink has access to it.

## The loop

1. **Declare** in a stack: YAML documents of different kinds (a project, a profile, a network, a network ACL, a storage volume, an instance, a file, a command to run), applied together.
2. **Plan**: compare the declaration with what Incus reports. Say what would change, what is blocked and why, and what looks wrong. A plan only reads.
3. **Apply**: make the change. Anything that could interrupt running work is blocked unless the declaration allows it.
4. **Keep**: the helper runs the work that must keep happening and says when it cannot: scheduled backup copies, and keeping what was applied as it was applied, so a setting changed by hand is put back after two minutes and a stopped instance is started again ([drift.md](drift.md)). See [the helper](#the-helper).

What tink must remember it writes on the objects themselves, under `user.tink.*`, so the state stays with the thing it describes **[docs]**: which stack an object belongs to and which object it was made for (two stamps, [ownership.md](ownership.md)), and what was last applied to it (the applied record).

**Who changes what.** `apply` makes the server match the files, and removes what a stack no longer declares: the settings, devices and rules on an object it still declares, and, after asking, the objects it stopped declaring ([ownership.md](ownership.md#removing-what-is-no-longer-declared)). The helper only puts back what the last apply made: it has no stack files, never deletes, stops or creates anything, and can be paused. An instance somebody deleted, or a file somebody edited inside one, is fixed by the next apply. What is not built yet is a message when the helper cannot do its work; the roadmap says where that stands.

## How to get a stack

- **`tink run`** takes a `docker run` line and creates the instance: the quick way in ([docker-to-tink.md](docker-to-tink.md)).
- **`tink compose import`** turns a Compose file into a stack ([import.md](import.md)).
- **`tink export`** writes the stack for instances that already exist, and checks it by planning it: `no changes` is the goal ([export.md](export.md)).
- Or write it by hand: `config:` and `devices:` are Incus's own keys, so what `incus config show` prints pastes in.

## One pattern: a capability

The pieces share a shape: a declaration, something that acts on it, and checks that say when it is wrong.

| Capability | Declaration | Acts | Checks |
|---|---|---|---|
| backup | `backup:` on a volume | the helper's scheduler | no helper, a missing remote, a 3-2-1 note, a copy that is overdue |
| secrets | `${secret:NAME}` in an instance's `environment.*` | resolved at apply | the redactor, the load-time refusal anywhere else |
| network | `kind: network`, `kind: network-acl` | apply | a disruption guard, an unnamed-NIC warning, an attached ACL that exists nowhere |
| images | `image:` on an instance, with what to do when it changes | plan (and apply, for a rebuild) | image drift by fingerprint ([image-updates.md](image-updates.md)) |

Whether each is built, and how far it has been run live, is in the README's capability table.

## What tink uses

| Job | Technology | What tink does with it |
|---|---|---|
| the platform | Incus | everything; the one API for containers and VMs |
| backup transport | an Incus remote | copies use Incus's own copy ([volume-backup.md](volume-backup.md)) |
| secrets | age | the store behind `${secret:NAME}` ([secrets.md](secrets.md)) |

## The helper

**The helper** is a container Incus keeps running for tink. It runs `tink daemon run`: the backup scheduler, the job executor, and the comparison that keeps what stacks own as it was applied, under a certificate of its own ([helper.md](helper.md), [drift.md](drift.md)). `kind: helper` in a stack adopts one that is there and installs one when there is none.

**Where the idea came from.** The first job was backups, which need something long-running to schedule them. Writing init scripts for each init system was not something tink wanted to take on. Incus is already started at boot, so a container that runs `tink daemon run` is a supervised long-running process with nothing for tink to install on the host. That is still the whole mechanism.

There is one helper and one meaning of the word. A container that runs a reverse proxy, a DNS server or sign-on is an ordinary instance to tink.

## What tink does not do

- **It does not publish apps.** A name for an app, a proxy route, a sign-on rule and a mesh record are yours to write: the proxy, the DNS server and the sign-on service are instances like any other, and their configuration is a `kind: file`. An earlier version worked these out from declarations; that was removed, and [removals/publishing.md](removals/publishing.md) says how to move a server that used it. The code is kept at the git tag `before-mvp`.
- **It keeps no state of its own.** There is no state file and no server to run beside Incus: tink compares the stack with what Incus reports, every time.
- **It is not an expression language.** A stack names things; it does not compute them. Dependencies come from the names (an instance's project, profiles, volumes and networks) and from `depends_on`.

## Where the rest went

| What | Where |
|---|---|
| What is being built now, and in what order | [the MVP design](superpowers/specs/2026-12-23-mvp-design.md), [the roadmap](roadmap.md) |
| Secrets in files | #137 |
| Notification: how a failure reaches a person | #135 |
| How narrow the helper's certificate is | [helper.md](helper.md#narrowing-the-daemons-certificate): a restricted certificate is a boundary only inside a project that is also `restricted=true` |
