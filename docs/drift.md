# Keeping the server as it was applied

**Status: built (the MVP design, section 4); unit-tested against fakes, and run live on the lab server (Incus 7.8, L-2026-12-24) under a narrowed certificate (`authz: narrow`).** What was run live and what was not is at [the end](#run-live).

`plan apply` makes the server match a stack once. After that somebody changes a CPU limit by hand to try something, or stops an instance and forgets it. The daemon (`tink daemon run`, which the [helper](helper.md) runs) notices and puts it back. This page says exactly what it compares, what it does about a difference, what it never does, and how to tell it to leave something alone.

## What it compares

Every instance, profile, custom storage volume, network and network ACL on the server that **a stack owns** and that carries a **record of what was applied**. That is three keys on the object ([ownership.md](ownership.md)):

- `user.tink.intent.stack`, the stack that owns it;
- `user.tink.intent.resource`, which must name the object itself. A copy made with `incus copy` carries the original's stamps and record, and its resource stamp names the original, so **a copy is never compared and never touched**;
- `user.tink.intent.applied`, the record: the config keys the stack set with their values, each device as a block, an instance's profile list, an ACL's rules, and, for an instance, whether it is declared running or stopped.

The daemon holds no stack files and no secrets. It compares the object with the record on it, so it knows what the **last apply** made, not what the files say today: a file you edited and did not apply changes nothing for it.

What the record does not list is not compared. A key or a device somebody added by hand that the stack never declared is theirs and stays ([plan-extras.md](plan-extras.md) reports those). A value the record holds by name only (a secret, or one over 2 KiB) cannot be put back because the daemon does not have it; if such a key is gone, that is reported and the next apply sets it.

## What it does about a difference

| What differs | What the daemon does |
|---|---|
| a config key of the record that takes effect on a running instance (a CPU or memory limit), a device, an instance's profile list, a firewall rule of an ACL, a profile's or a volume's config | puts it back once the difference has lasted **two minutes** |
| a config key that needs a restart to take effect (`security.privileged`, `boot.autostart`, ...) on a running instance | reports it and waits. It is put back **while the instance is stopped**, never by restarting it. Which keys are live is asked of the server (its configuration metadata), not kept in a list of tink's |
| an instance that is stopped and declared running (the default, or `state: running`) | starts it once that has lasted two minutes |
| an instance that will not start, or does not stay up | tries again, 30 seconds after the first failure and twice as long each time, **five times**, then gives up and says so (in the status document, and in one more message to the webhook, [alerts.md](alerts.md)). It starts counting again once the instance has run for ten minutes, after an apply that changes the instance's record, or when the daemon restarts |
| an instance that is running and declared `state: stopped` | **reports it and does not stop it.** The next `plan apply` stops it |
| a network that instances are on | reports it and writes nothing: changing a bridge under running instances is `plan apply`'s decision ([network.md](network.md), `disruptive: true`). A network nothing uses is put back |
| an instance's profile list | puts the recorded profiles back in their recorded order and keeps any profile added by hand after them. The order of the same profiles is not compared |
| a network's address recorded as `auto` | any address the server chose satisfies it |

A pass that finds nothing writes nothing. What it writes is exactly what differed, read again and judged again at the moment of the write, so the event its own write makes wakes a pass that finds nothing: correction does not trigger itself.

**The two minutes** are counted from when the daemon first saw the difference as it is now. One more thing that differs on the same object starts them again (a person is still at work on it). They are kept in the daemon's memory, so a daemon that restarts counts again from its first look. The daemon looks when the server says something changed (within a few seconds) and every minute regardless.

## What it never does

- **It never deletes, stops or creates anything.** The part of the code that talks to the server for this (`internal/drift`) has no call that does, and a test reads the package for one. An instance somebody deleted comes back with the next `plan apply`, not from the daemon.
- **It does not look inside an instance.** A file that `kind: file` placed and somebody edited is put back by the next apply.
- **It does not follow images.** An image that moved is `plan`'s to report and `update: rebuild`'s to act on ([image-updates.md](image-updates.md)).
- **It does not apply the stack.** A change you made to the files reaches the server when you run `plan apply`.

## While tink itself is working on an instance

Some of tink's own work leaves an instance stopped for longer than two minutes: a new instance exists, configured and stopped, while its files are placed before its first start, and a [rebuild](image-updates.md#rebuilding-update-rebuild) stops an instance, replaces its root filesystem and starts it again. A daemon that started the instance in the middle would break what was being done.

So tink marks the object first: one key, `user.tink.outcome.working`, holding an instant one hour ahead, written in the request that creates an instance and before a rebuild stops one, and removed when the work is done. The daemon reads it on the object, at the moment it would write, and leaves a marked object alone (state `skipped`, "tink is working on it"). The mark ends by itself after the hour, so a tink that crashed does not keep the daemon away for good; a mark further ahead than an hour is not a mark. When a rebuild fails and leaves the instance stopped, the mark stays for its hour so that the daemon does not start an instance whose state nobody is sure of.

Work that tink does not do for you is yours to announce. `tink backup restore` makes a **new** volume and stops nothing; if you then stop an instance to swap the restored volume in, pause the daemon first.

## Pausing

```
tink daemon pause --for 1h
tink daemon resume
```

While it is paused the daemon puts nothing back and starts nothing. It still compares and reports, and the backup copies still run. `--for` is required and is at most `24h`: a pause ends by itself, on purpose, because one that was forgotten would switch off what the daemon is for. `resume` ends it now; what has already differed for two minutes by then is put back at once.

The pause is one key, `user.tink.outcome.helper.pause`, holding the instant it ends, in the place the daemon keeps its status document (its status volume, or its instance for a helper that publishes there), so the daemon needs no new right to read it. A stored end that is more than 24 hours ahead is not a pause, and the daemon says so in its log. `plan apply` is your own act and does not honour a pause.

## Opting out: `heal`

```yaml
kind: profile
name: base
heal:
  none: tuned by hand while it is being sized
config:
  limits.memory: 1GiB
```

`heal: none:` with a reason, on an instance, a profile, a storage volume, a network or a network ACL, has the daemon report what differs on that object and put nothing back, for as long as the stack says so. The reason is required, as it is for `backup: none:`. `plan` shows it as a note. `plan apply` still converges the object: the opt-out is about the daemon.

## Declared stopped: `state`

```yaml
kind: instance
name: parked
image: docker.io/library/nginx:alpine
state: stopped
```

An instance is declared `running` unless it says `state: stopped`. `plan apply` creates a stopped instance without starting it and stops one that runs; the daemon leaves a stopped one alone, and only reports one that runs. `state: stopped` cannot be combined with `restart: true` or `ephemeral: true`. `tink export` writes `state: stopped` for a stopped instance.

**An app that is meant to run once and end** (a migration, a job that exits when it is done) is, to the daemon, an instance that stopped and is declared running: it is **started again**. One that runs for ten minutes or more is started two minutes after it ends, every time. One that ends sooner is started five times, with a longer wait each time, and then the daemon gives up, reports it `failing` and sends a message. There is no field that says "this one is meant to end". Declare such an instance `state: stopped` and start it by hand when it should run (the daemon reports it `blocked` while it runs and never stops it), or give it `heal: {none: "runs once and ends"}`, with which the daemon reports that it is stopped and starts nothing. `plan apply` has its own check on a start it makes: an instance that is not running two seconds later fails the apply ([docker-to-tink.md](docker-to-tink.md)).

## What you see

The daemon reports each object that is not as applied in its status document ([helper.md](helper.md#the-states-list)), with one of these states and a fixed reason. An object that is as applied is not listed; one line, `declared: converged`, says the daemon is comparing at all.

| State | Means | Is the helper still healthy? |
|---|---|---|
| `drifted` | it differs, and the daemon is waiting out the two minutes, is paused, was told `heal: none`, or runs with `--drift report` | yes |
| `skipped` | tink is working on it | yes |
| `blocked` | it differs and the daemon cannot put it back: a key that needs a restart, a network in use, a value recorded by name only, an instance that runs and is declared stopped, a record that cannot be read | degraded |
| `failing` | it tried: the write was refused or did not hold, the instance did not start, it gave up, or the server could not be read | degraded |

`tink helper status` prints them, with what the daemon did (`healed`, `restarted`) in its last 20 events and the pause. `tink plan` ends with the same for the objects of the stack it is given, so a plan that says "no changes" a minute after a limit was put back does not hide that somebody changed it:

```
daemon: paused until 2026-12-24 07:17 UTC (9m left): it reports what differs and puts nothing back (tink daemon resume ends it)
daemon: instance/default/web is drifted: it differs from what was applied; correction is paused, since 2026-12-24 07:07 UTC (3m ago)
daemon: put back profile/default/base, 2026-12-24 07:06 UTC (4m ago)
daemon: started instance/default/web again, 2026-12-24 07:06 UTC (4m ago)
```

These lines are information: they are not changes and do not change `plan`'s exit status. `plan` repeats what the daemon did in the last day; `tink helper status` has the whole list. The daemon's own log names what differed, by key and device name, never by value.

When the daemon cannot put something back (`blocked` or `failing`), it sends one message to the helper's webhook, and one when it is right again; a `drifted` object is not a message ([alerts.md](alerts.md)).

## The daemon's mode

`tink daemon run --drift correct` is the default: compare, report and correct. `--drift report` compares and reports and writes nothing; `--drift off` does not compare. A helper installed or upgraded with this version corrects, so **the first thing it does on a server that was applied with an earlier version is put back, after two minutes, what was changed by hand since the last apply** on the objects that carry a record. Run `tink plan` first to see what differs, and apply or pause.

## The rights it needs

An unrestricted certificate can do all of this. A narrowed one (`authz: narrow`, [helper.md](helper.md#narrowing-the-daemons-certificate)) is given exactly this: it may read every instance, profile, network and network ACL and the lifecycle events, and it holds an edit right on each object that a stack owns and that carries a record, with the right to change the state of such an instance. The rules name each object, so `plan apply` rewrites them at its end when it created or deleted one.

Two things to know about that. An edit right on an instance covers its devices, which on any Incus server is a way to the host; so on a server where the daemon corrects, narrowing limits its certificate to the objects tink made and is **not** a confinement. And Incus's edit right includes delete: what keeps the daemon from deleting is its code, as said above, not its certificate.

## Run live

On the lab server (Incus 7.8, a helper installed with `--binary` from a development build, L-2026-12-24), with the daemon's certificate narrowed by `authz: narrow`:

| Check | Result |
|---|---|
| a CPU limit changed by hand on a running instance | reported within 13 seconds, put back 2 minutes after it was first seen |
| the same while paused (`tink daemon pause --for 10m`) | still changed after 3.5 minutes, state `drifted`, "correction is paused"; put back 5 seconds after `tink daemon resume` |
| an instance stopped by hand | started again after 2 minutes, with a `restarted` event |
| an instance declared `state: stopped` | stayed stopped throughout; started by hand, it was reported `blocked` and not stopped, and `plan apply` stopped it |
| a profile's config, a volume's config, an ACL rule added by hand, a config key of a network nothing uses | each put back after 2 minutes |
| a key that needs a restart (`boot.autostart`) changed on a running instance | reported `blocked` and left; after the instance was stopped, the key was put back and the instance started |
| a profile with `heal: none:` changed by hand | reported `drifted`, "the resource opts out of correction", and left |
| a copy of an owned instance (`incus copy`) | not listed and not started in 5 minutes |
| a rebuild made slow (tink frozen for 200 seconds with the instance stopped and marked) | the instance stayed stopped; state `skipped`, "tink is working on it" |
| a rebuild run to its end | the mark was written before the stop and removed after the start; `plan` then said no changes |
| an instance that cannot start (stopped, and another program holding the host port of its proxy device) | reported `failing`, "the daemon tries again", two minutes after the stop; the fifth attempt about eight minutes after the first, then "the daemon gave up" and no further start. Started by hand once the port was free, it was no longer listed |
| Incus restarted (`systemctl restart incus`) with the daemon connected, then a CPU limit changed by hand | the daemon's log said the event stream had ended and that it subscribed again; the limit was put back 126 seconds after it was changed |

**Not run live:** a write that is refused; a network in use (fakes); a virtual machine (the lab has no KVM); a host reboot; a server with thousands of objects (a pass lists every instance, profile, volume, network and ACL each minute).
