# Ownership stamps

**The applied record (#312, the third intent key below) is built, unit-tested against fakes, and run live on a disposable Incus 7.5.1 server on 2026-11-09 (L-2026-11-09f; see [Run live](#the-applied-record)).** **Status: phase 1 ("Write") is built and was run live on a disposable Incus 7.5.1 server (2026-10-20); phases 2 and 3 are not built. The resource stamp (#309, the second stamp below) is built, unit-tested against fakes, and run live on a disposable Incus 7.5.1 server (2026-11-09, L-2026-11-09b): see [Run live](#run-live).** **Removing an object the stack no longer declares is built and was run live on Incus 7.8 on 2026-12-24 (L-2026-12-24): see [Removing what is no longer declared](#removing-what-is-no-longer-declared).** The design was issue #133, and for the removal it is the [MVP design](superpowers/specs/2026-12-23-mvp-design.md), section 3; this page records what exists. Phase 1 is #127.

An ownership stamp is one config key, `user.tink.intent.stack`, whose value is the name the stack gives itself with a `kind: stack` document. It answers "which stack made this object?" from the object, without a state file, the way a volume's backup policy already lives on the volume. It is a record, not a lock. It is one of tink's *intent* keys (written from the declaration, under `user.tink.intent.`); what an intent key is, and the outcomes beside it, is defined once, in the [glossary](glossary.md#key-classes) and `internal/ownership`.

## The resource stamp, and the five states

A stamp that says only "stack lab" is true of a **copy** too: `incus copy` keeps every `user.*` key of the original, and so do a volume copy, a profile or a project made with `show | create`. So beside the owner stamp, tink writes a second intent key, `user.tink.intent.resource`: **the object's own address**, which says what the object was made for. ("Resource" here is the Incus object's address in tink's form, not a document in a stack.) One function, `ownership.Address` in `internal/ownership`, builds it, and the same string is the subject key used in status, logs and notifications:

| Kind | Address |
|---|---|
| instance, profile | `instance/PROJECT/NAME`, `profile/PROJECT/NAME` |
| storage volume | `storage-volume/PROJECT/POOL/NAME` |
| image | `image/PROJECT/ALIAS`: the project the stack declares and the alias tink looks the image up by |
| project | `project/NAME` |
| network, network ACL | `network/NAME`, `network-acl/NAME` (server-global: no project) |

An empty project or pool is written `default`, so a declaration that leaves it out and a listing that spells it out meet.

A reader compares the stamp with the object's real address (`ownership.Classify(config, stack, address)`) and gets one of five states, and **acts only on `here`**:

| State | The object carries | Means |
|---|---|---|
| unstamped | no owner stamp | made before stamps, by hand, or by another tool |
| elsewhere | another stack's owner stamp | that stack's |
| here | this stack's owner stamp and a resource stamp equal to its address | this stack's, and the stamps are meant for it |
| copy | this stack's owner stamp and a resource stamp that is another address | made from another object, and carrying what that one was made for |
| unbound | this stack's owner stamp and no resource stamp | made before the resource stamp existed: not yet told from a copy |

Who acts on it: the backup scheduler schedules a volume only when it is not a copy or unbound, and says so with one of two fixed phrases as `skipped` states in the helper's status document ([the states list](helper.md#the-states-list)) ("its stamps were made for another object (a copy?)", "it has no resource stamp yet (plan apply writes it)"); a volume that no stack stamped is scheduled as before. The join built from the server, and the derived files the daemon keeps, read an instance that is a copy or unbound *without its stamps* (its publish, site and derive stamps) and report one finding for it, so a copy of a published instance is not a second publisher and does not block the site's derived files; its facts (`role`, `leg.*`, `offer.*`) are a person's and are still read, so a copy of a helper still counts as a helper until it is renamed or deleted. tink's own copies of a volume (a restore point, a restored volume) keep both stamps, so they read as copies; restore points are left out of the copy count in `plan` by their markers. The planned prune and healing of #133 are not built; they will act only on `here`.

## What is stamped

Every object tink **creates** for a named stack carries both stamps in the creation request itself, so there is no moment (and no crash between two calls) in which it exists without them:

| Kind | Where the stamp is |
|---|---|
| project, profile, network, network ACL | the object's `config` |
| storage volume | the volume's `config` (volumes carried it before the other kinds did) |
| instance | the instance's own `config` (its local config, never the expanded one), in the creation request |
| image | the image's `properties`, written into the `metadata.yaml` of the import (an image has no `config`) |

Not stamped: a project that is only **named** by `project:` (it is a reference, never made by the stack); the helper and its project (`kind: helper` is installed by the helper's own installer, which makes the project); and the declarations that are no object (`file`, `exec`, `backup-target`, `stack`). A stack with **no** `kind: stack` name stamps and adopts nothing, as before, and `plan` says so in one line.

## Objects that exist already

The stamps are a **dimension** of a plan, outside the diff of every kind:

- a difference in a stamp is never "would update", never changes the exit status, and never appears as a change line;
- `plan` ends with up to three **grouped lines** about declared objects that exist, one for each way their stamps are not right:

  ```
  ownership: 5 declared objects have no stamp (made before stamps, or by hand): instance/ct@app, network/br, network-acl/in, profile/base@app, project/app; nothing changes because of it; `tink plan apply --adopt` stamps them in one pass and restarts none
  ownership: 2 declared objects carry stamps made for another resource (copies?): instance/web-copy, storage-volume/data-copy; nothing acts on them and nothing changes because of it; `tink plan apply --adopt` takes them over for this declaration in one pass and restarts none
  ownership: 3 declared objects have no resource stamp yet: instance/ct@app, profile/base@app, project/app; `tink plan apply` writes it and restarts none
  ```

  A stack whose existing objects are all stamped for themselves, or that has none yet, prints no line; a stack with no name prints one line saying so instead. The create of a storage volume does not list the stamps, because they are not part of what a declaration converges to. A restore point of a declared volume is not counted as a copy: it carries its source's stamps on purpose, and is known by its markers.
- an ordinary `plan apply` **keeps the stamps current on objects this stack already owns**, and only those: an *unbound* object (this stack's owner stamp, no resource stamp) gets its resource stamp written. When the object has a real change to apply, the stamp goes in the same write; otherwise it is a stamp-only write, the narrow one `--adopt` uses, and the object still reads "no changes". (From #312 it also writes the [applied record](#the-applied-record) that way, when the object has none or an out-of-date one.) It restarts nothing, whatever the instance's `restart:` says, and a test with a recording server fails if it does. It never claims an object that is *unstamped*, a *copy* or *elsewhere*;
- an object stamped by **another** stack is, in phase 1, treated as it was before: nothing is blocked and nothing is taken over. A volume says so in a warning. Blocking this, and `--adopt-from`, are phase 2 and are not built.

## The applied record

The owner and resource stamps say whose an object is. A third intent key, `user.tink.intent.applied`, says **what tink applied to it**: the config keys it set (with their values), the devices it gave (as whole blocks), the profile list of an instance, the rules of a network ACL, whether an instance is declared running or stopped (`state`), and whether the object opts out of the daemon's correction (`heal`), as the stack declared them the last time tink wrote the object. It is one line of JSON with a `proto`; the code is `internal/applied`, a leaf package (it imports only `internal/ownership`) so the resolver and a daemon can both read it and neither imports the other.

**Why.** A declaration only says what an object should have. A key or a device that the stack used to declare and has dropped is, without a record, the same as one a person added by hand: tink cannot tell them apart, so it could not take it back. With the record it can, exactly, and the repository is the truth for what it declared. It is also what the daemon compares the live object with: the daemon holds no stack files, and puts back what differs from the record ([drift.md](drift.md)).

**What is written, and when.** It is written **in the same call as the config it describes**, so after an ordinary apply the record and the config cannot disagree, and a disagreement means a hand edit:

| Kind | Where the record goes |
|---|---|
| profile, storage volume, network, network ACL | the creation request, and the update's own write |
| instance | the one PUT that `ApplyConfig` makes (creation first makes the instance with the two stamps, then sets config, devices and the record in that PUT), and every later update |
| project, image | nothing: they are create-only, so there is nothing `apply` could change. They get a record when `apply` can change them |

An ordinary `plan apply` on an object this stack owns (`here`, or `unbound`, whose resource stamp is written at the same time) that has no record, or an out-of-date one, writes it: in the same write as a real change, or alone through the narrow stamp-only write otherwise, which restarts nothing, whatever `restart:` says (a test with a recording server fails if it does). It never writes a record on an object that is unstamped, a copy or another stack's. `--adopt` writes the two stamps only; there is no adopt-time special case, the next ordinary apply writes the record. A stack with no name owns nothing and records nothing.

**What is in it, and what is not.** The keys a person declares in `config:` with their values; each device as the block that was applied; the declared `profiles:` of an instance; both rule lists of an ACL (a direction declared with no rules is recorded as an empty list, which is not the same as a direction that is not declared); an instance's declared run state (`"state":"running"` or `"stopped"`, [drift.md](drift.md#declared-stopped-state)); and `"heal":{"none":"REASON"}` when the resource opts out of correction. Left out, because another pass owns them: the other intent stamps (owner, resource, backup policy), outcomes, the snapshot keys a volume's `backup:` block writes (the backup capability owns them, and `backup: none` deliberately leaves a schedule alone), and a volume's creation-only `initial.*` keys, which Incus reads once. A recorded profile list is the daemon's to put back; nothing takes a profile off an instance, because neither `apply` nor the daemon removes one that was added by hand.

**Secrets and size.** The record never holds a value that must not be copied, and it is never a snapshot. A key whose value held a `${secret:}` reference, a key whose name looks like a secret (`secrets.SensitiveKey`), a device with such a field, and any value over **2 KiB** (cloud-init user data and long environment values are the realistic ones) are listed **by name only**: they are still tink's, so removing one works, but their values are never stored and never put back. `plan` says in a note which values were too large. A record over **32 KiB** is cut to names (no values, profiles or rules), with a warning; one that is too long even then is not written, with a warning, and nothing is removed because of it. The limits are tink's: Incus has no limit of its own below the whole request body (1 MiB, shared by everything in one write) [lab, Incus 7.5.1, 2026-11-09, L-2026-11-09d: the request body of a whole update is limited to 1 MiB, there is no smaller limit on one value, and values are stored as sent apart from this].

**An empty value is not recorded.** Incus does not store an empty config value: a key declared `""` is absent from the object after the write [lab, Incus 7.5.1, 2026-11-09, L-2026-11-09d: the request body of a whole update is limited to 1 MiB, there is no smaller limit on one value, and values are stored as sent apart from this]. So the record never lists one, and its absence is neither drift (`plan` already read it so) nor a hand removal, nor a stale key.

**Removal.** Keys and devices that the record lists, the object still has and the declaration no longer gives are a planned removal, shown by `plan` as change lines and made by `plan apply`, **by default**:

```
instance/app: would update
    config.limits.cpu: "2" -> (unset) (applied by this stack before, no longer declared)
    device.scratch: removed (type=disk path=/scratch source=tmp; applied by this stack before, no longer declared)
```

One function, `applied.StaleApplied`, decides them, and `plan` and `apply` both ask it (through `staleFor`), the way they both ask `instance.StaleOwnedKeys` for the intent keys, so the two cannot disagree. Everything else about it is conservative:

- **Only what the record lists.** A key or device added by hand is not in the record and is never removed; `plan --extras` still reports it, and a key that is a planned removal is not also reported as left alone. A first apply on an object with no record removes nothing: it writes the record, and the next one can use it.
- **Only where it is true.** The record is trusted only on an object whose resource stamp matches (`here`). On a copy, an unbound object, an unstamped one and another stack's it is ignored, in `plan` and in `apply`, so a copy of an object cannot cause a removal on the original or the other way round.
- **Never tink's or Incus's own keys.** `StaleApplied` never returns a key under `user.tink.intent.`, `user.tink.outcome.` or `volatile.`, even from a record that lists one.
- **A secret-named key that is removed is reported without its value** (`(value hidden) -> (unset)`).
- **A network ACL** replaces a direction it declares as a whole, as before. A direction it no longer declares at all loses the rules the record lists there, and a rule added by hand stays.
- **A bridge that instances use** counts a removed key as a change to it: it needs `disruptive: true` like any other, except an ACL attachment (`security.acls`), for the reason given for the same exception on a set.
- **A record that cannot be read** (not JSON, or another protocol) is treated as absent, said in one fixed phrase in `plan`'s grouped line, and replaced by the next apply; nothing is removed because of it.

**Display.** The record is a derived stamp, so it is never a change line and never an exit status, and `plan` never prints its value. Where a declared object that is `here` has no record, or one that this declaration changes, `plan` ends with one more grouped line each, which says only that:

```
applied record: 2 declared objects have no record of what was applied yet: instance/app, profile/base; `tink plan apply` writes it, in the same write as any change and otherwise alone, and restarts none
applied record: 1 declared object whose record of what was applied is changed by this declaration (a derived stamp: its value is not shown): instance/web; `tink plan apply` writes the new one and restarts none for it
applied record: the applied record cannot be read on 1 declared object: profile/base; it is treated as absent, so nothing is removed because of it, and `tink plan apply` writes a new one and restarts none for it
```

**By class.** It is under `user.tink.intent.`, so by its prefix it is refused in `config:` and `properties:`, dropped by `tink export`, never listed as an extra, never taken back by the owned-prefix removal, and dropped from tink's own volume copies (the owner and resource stamps stay; the record of the volume it was copied from is not true of the copy).

**Run live** (L-2026-11-09f), on a disposable Incus 7.5.1 server over `--remote`, with the tink of this change and, for the object without a record, the tink of `main` before it: applying a stack wrote the record in the same call (config keys with their values, devices as whole blocks); a key whose name looks like a secret was listed by name only and its value appeared nowhere in the record; an empty-valued key was neither on the object nor in the record; a second plan said no changes; a key and a device added by hand were reported as extras and left alone. Dropping a config key, a device and a profile key from the YAML was shown by `plan` as removals "applied by this stack before, no longer declared", and `apply` removed exactly those: the hand-added key and device stayed, the instance's process id was unchanged, and the record was rewritten. An instance made by `main` (no record) was planned with the line that says `plan apply` writes it and restarts none, and an ordinary apply wrote it with the process id unchanged; dropping a key from its declaration afterwards removed that key. A copy of an instance that carried a record listing a key and a device was declared with less: `plan` showed no removals for it (they were reported as extras, with the ownership line for a copy), and `apply` changed none of them.

**Not run live:** the size rule (a value over 2 KiB, a record over 32 KiB), and a stack applied through `--adopt`. The record on a network, a network ACL and a storage volume was written by `plan apply` and read back by the daemon, which put back what differed from it, on Incus 7.8 (L-2026-12-24, [drift.md](drift.md#run-live)); an instance that was rebuilt kept its record there too.

## Adopting

`tink plan apply --adopt` (or `ownership: adopt-on-apply` on the `kind: stack` document, which makes it standing) **claims**, before anything is converged, every declared object that exists and either has no owner stamp or is a copy, by writing both stamps in one stamp-only update (a copy's old resource stamp is replaced by the object's own address). It changes ownership and nothing else:

```
adopt: stamped user.tink.intent.stack and user.tink.intent.resource on 14 objects (9 instance, 3 profile, 2 storage-volume); restarted 0
adopt: 2 of them carried stamps made for another resource (copies); they now say they were made for the object the stack declares
```

An object owned by *another* stack is left alone, and so is an unbound one, which the apply that follows writes (an object this stack owns already is not "adopted"). `--adopt-from` is not built, so there is no way yet to take an object another stack stamped other than the by-hand one below.

It is a pass of its own and not a part of converging, because converging would make three mistakes the design lists:

- **No restart.** An instance is stamped with a PATCH of those two config keys; it never reads `restart:` and calls nothing that stops, starts, restarts or freezes. A test with a recording server fails if it does. `restarted 0` counts what *adopting* restarts, which is nothing by construction; an ordinary apply that follows it may still restart an instance whose own `restart: true` update it carries out.
- **No noise.** The stamps are outside the diff, so adopting is never an "update", and the plan after it reads "no changes".
- **No guess.** It claims only what is declared, exists, and has no stamp or is a copy: an object stamped by another stack is left (phase 2), an object that is not there is created stamped by the apply, and a network Incus does not manage (a LAN bridge) or that is not a finished bridge is left alone and listed as skipped.

**A volume stamped by another stack.** Before this change a storage volume stamped by another stack was planned as an update and the next apply took it over by rewriting the stamp. It now only warns, because a stamp is not a difference and taking it over would be a stamp write on every apply; "stamped elsewhere" becomes BLOCKED in phase 2 of #133. Until `--adopt-from` exists, a volume that really moved to this stack (a renamed stack, for instance) is moved by hand: `incus storage volume unset POOL VOLUME user.tink.intent.stack`, then `tink plan apply --adopt`. A volume renamed by hand with `incus storage volume rename` is a copy by this page's definition (its resource stamp names the old name), and `--adopt` makes it managed again.

A project and an image are create-only for everything else, so each gets a narrow update that changes those two keys: a project's write echoes its own config, and an image's write echoes its `profiles` (Incus resets them to `["default"]` when a write leaves them out). A profile, volume, network and ACL are a read and a write of the object with the keys added, under the etag read, so a concurrent edit is never overwritten: Incus refuses the write, and it is read again and redone (up to three times, `incusapi.RetryOnConflict`), which asks again whether the object is still one that is claimed.

A running **virtual machine** can be stamped live, but Incus marks it as needing a reset (`volatile.vm.needs_reset`), so its next reboot is a full restart and not a warm one. Adopt prints a line for it; it cannot be avoided.

## Removing what is no longer declared

A stack is the files `tink plan` or `tink plan apply` was given. An object on the server that carries **both** stamps of that stack (its name, and the object's own address) and that no document in those files declares is **no longer declared**. `plan` lists it, and `plan apply` deletes it after asking. This is the MVP design's section 3; the code is `internal/resolve/remove.go` and `cmd/tink/remove.go`.

```
$ tink plan a.yaml
level 0:
  storage-volume/shop-data: no changes
level 1:
  instance/web: no changes
no longer declared, would delete after asking (1). Stack shop is what these files declare: a.yaml
  instance/default/cache (a container: its root disk goes with it, and no volume is attached, so everything it wrote is deleted)
summary: 1 to delete
```

**What is never listed.** An object with no stamp, an object another stack stamped, a copy (an `incus copy` keeps the stamps of what it was copied from, so its resource stamp names another object) and an object with the owner stamp and no resource stamp yet. They are not the stack's to delete, so they are not on the list, not even as kept. A stack with no name (no `kind: stack` document) owns nothing and lists nothing.

**What is listed and kept.**

- **Data.** A custom storage volume and a virtual machine hold what the stack file cannot make again. They are listed as `kept, holds data` on every plan and every apply, and they stay until `tink plan apply --delete-data`. A container is not data: its root disk goes with it, and so do its snapshots. The line says so, with the number of snapshots when it has any (`its root disk and its 3 snapshots go with it`), and says which volumes are objects of their own.
- **What Incus itself never deletes.** Every project's profile `default`, and the project `default`. A stack can own one (it was claimed with `--adopt`) and stop declaring it. Incus refuses to delete it, so tink never asks: the line says `kept, Incus never deletes a project's default profile` (or `the project default`). What the stack set on it stays as it is. To stop the line, declare it again or take its stamps off by hand as below. A default profile whose project is itself on the list is not listed: it goes with the project.
- **What something that stays still uses.** A profile used by an instance that is not on the list, a bridge with such an instance on it, an ACL on such a bridge, a volume attached to one, and a project that would still hold anything. The line names what uses it (`kept, still used by instance/default/other`).

A kept object is not a change: it does not change `plan`'s exit status and it is not asked about. It stops being listed when it is declared again, when it is deleted, or when its stamps are taken off by hand (`incus storage volume unset POOL NAME user.tink.intent.stack`, and the same for `user.tink.intent.resource`). A kept volume that carries a copy policy keeps being copied by the helper until then ([volume-backup.md](volume-backup.md)).

**The question.** `plan apply` first converges what the files declare. Then it prints the list, with the stack's name and the files it was read from, and asks `Delete these N object(s)? [y/N]`. Only `y` or `yes` deletes.

```
$ tink plan apply a2.yaml
summary: 0 converged, 0 changed, 0 blocked, 0 failed
no longer declared by stack shop, and kept (1):
  storage-volume/default/default/shop-data: kept, holds data (`tink plan apply --delete-data` deletes it)
no longer declared, to delete (2). Stack shop is what these files declare: a2.yaml
  instance/default/cache (a container: its root disk goes with it, and no volume is attached, so everything it wrote is deleted)
  instance/default/web (a container: its root disk goes with it; its volumes (shop-data) are objects of their own)
Delete these 2 object(s)? [y/N] y
instance/default/cache: deleted
instance/default/web: deleted
deleted 2 object(s) that stack shop no longer declares
```

Nothing is deleted when:

- the answer is anything but yes (exit status 4);
- there is no terminal to ask on and `--yes` was not given (exit status 4). `--yes` is the answer for a script;
- a file failed to load: the command ends before it reads the server;
- the apply left anything BLOCKED or SKIPPED, a resource failed, or it was interrupted (exit status 3 or 1). `--yes` does not change this. The server is then not what the files say, and a deletion is the one change that cannot be taken back.

**The files are the stack.** Leaving a file off the command line makes everything it declares "no longer declared". That is why the heading names the files that were read, and why the list is shown before anything is asked. A stack of nothing but its `kind: stack` document lists everything the stack owns, which is how a whole stack is taken down.

**`--delete-data`** deletes the first list as above, then reads the server again and prints a second list under `--delete-data: data, and what can only go with it, to delete`: the volumes, the virtual machines, and what could not go before them (a bridge a virtual machine was on, a project that held a volume). It has a question of its own, `Delete these N object(s)? Data that is deleted cannot be brought back.` `--yes` answers both.

**The order** is the one the server accepts: instances (a running one is stopped first), profiles, volumes, images, networks, ACLs, and a project last. A project goes only when nothing would be left in it but its default profile and the server's cached copies of pulled images, which go with it. Deleting stops at the first failure and says what was deleted and what is left; the next apply reads the server again and goes on from there.

**Images.** An image a `kind: image` document imported carries the stamps, so it is listed and deleted like a profile when the document goes. It is not treated as data: the file it was imported from is the stack's.

**Who deletes.** Only `tink plan apply`, after the question. The helper's daemon never calls this code.

**What the server must allow.** The list is read with the calls that span all projects. What a client certificate restricted to some projects gets from them has not been tried.

**Run live** (L-2026-12-24, Incus 7.8, the tink of this change, containers only):

- A stack of two files with three containers and two volumes. `plan` with one of the files listed two containers to delete and one volume kept, and exited 2. `plan apply` with that file and no terminal deleted nothing and exited 4; on a terminal, answering `n` printed `nothing was deleted` and exited 4. All three containers and both volumes were still there.
- With a container and its volume taken out of a file, `plan apply` answered with `y` deleted the container; the volume stayed with its contents and was listed as kept; the next plan said `summary: no changes` and exited 0.
- A resource that was BLOCKED, with `--yes`: `nothing was deleted: the apply did not converge`, exit status 3, every object still there.
- A stack of only its name: `plan` listed two containers, a bridge and an ACL to delete, and two volumes and the project as kept. `plan apply --yes` deleted the four; `plan apply --yes --delete-data` then deleted both volumes and the project, with the one cached image in it.
- A deletion that fails partway: three containers to delete, the second with `security.protection.delete` set by hand. `plan apply --yes` deleted the first, stopped with `deleting stopped: 1 deleted, 2 left`, named both and Incus's reason, and exited 1. The next `plan` listed the two. With the protection taken off, the next `plan apply --yes` deleted them and exited 0.
- A project's `default` profile that the stack owned (claimed with `--adopt`) and stopped declaring: listed as `kept, Incus never deletes a project's default profile`; `plan apply --yes` exited 0 three times in a row (the last with `--delete-data`), and `plan` then said no changes. With the project itself no longer declared, the project was deleted and the profile was not listed. The project `default`, adopted and no longer declared: `kept, Incus never deletes the project default`.
- A container with three snapshots and one with a volume and one snapshot: the list said `its root disk and its 3 snapshots go with it` and `its root disk and its 1 snapshot go with it`; one with none said nothing about snapshots.

**Not run live:** a virtual machine (the lab has no KVM), an image from `kind: image`, an interrupt during a deletion (fakes only), and a certificate restricted to some projects.

## The stamps cannot be declared or exported

- `validate` (the load of any stack file) refuses `user.tink.intent.stack` and `user.tink.intent.resource` (every key under `user.tink.intent.` is refused, by its prefix) in `config:` of every kind that has one, and in an image's `properties:`; for the owner stamp it names `--adopt` as the way to take an object that was made earlier.
- `tink export` never writes either (nor the applied record), for the project, the volumes or the instance it exports, so an exported stack can be applied under any name; its self-check still reads "no changes".
- `plan --extras` does not list either among what a stack leaves undeclared.
- The network disruption guard does not count the owner stamp, as it does not count ACL keys: a stamp alone never blocks a bridge that instances use.

## Where the code is

`internal/applied` is the applied record (the document, `Build`, `Encode`, `Parse`, `Trusted` and `StaleApplied`); the resolver's part is `internal/resolve/applied.go` (what each kind records, `stampedConfig` on a creation, `staleFor` and the plan lines, `upkeepJob`), `instance.Spec.StaleApplied` for the instance's one PUT, and the display in `ownership.go`. `internal/ownership` is the keys, `Address`, the classification (`Classify`: unknown, unstamped, here, elsewhere, copy, unbound) and `With` (a copy of a config carrying both stamps); it imports nothing of tink's, so the daemon can import it without `resolve`. The resolver's part is `internal/resolve/ownership.go` (the plan dimension, the lines, validation) and `adopt.go` (the stamp-only write, used by `--adopt` and by an ordinary apply). The readers that act only on `here` are `backuprun.Discover` and `join` (`stamps.go`). `backupmeta.StackKey` is the same constant.

## Run live

On 2026-10-20 on a local test host (a disposable Incus 7.5.1 server, tink built from this change, throwaway projects deleted afterwards):

- A stack applied to a server without any of its objects created a project, a bridge, a network ACL, a profile, a volume and a running container, and each carried `user.tink.intent.stack` straight away; the next plan and apply read "no changes". An image imported from a qcow2 by a `kind: image` carried it in its properties.
- Objects made by the previous build (a running container with `restart: true`, its project, profile, bridge in use by that container, ACL) planned identically with the old and the new build apart from the one ownership line, exit status 0 both. `plan apply --adopt` stamped the five of them; the container's PID and start time were unchanged and the uptime inside it kept counting (no restart), a profile under that running container and the bridge it uses were stamped without blocking, and the next plan read "no changes".
- A running virtual machine made by the previous build was stamped live: its QEMU process was unchanged, and `volatile.vm.needs_reset` was `true` afterwards (it was unset before).
- An image whose profiles were edited to two names kept both through the stamp.
- `ownership: adopt-on-apply` stamped a hand-made profile on the next ordinary apply; without it, an ordinary apply left a hand-made profile unstamped and `plan` listed it.
- Not run: stamping an object on a server that restricts the client to some projects; a bridge with an OVN or physical parent; `--remote`.

## Run live

The resource stamp (#309) was run on a disposable Incus 7.5.1 server over `--remote` on 2026-11-09 (L-2026-11-09b), with the tink of this change and, as the control, the tink of `main` before it:

- **Stamps.** An instance, a profile, a network, a network ACL, a project and a storage volume each carried `user.tink.intent.resource` with their own address (for example `instance/default/whoami`, `network/tink0`, `storage-volume/default/default/keep`). A second plan said no changes for them: the stamp is not a change line.
- **The scheduler.** With `tink daemon run`, a copy made by `incus storage volume copy` of a managed volume was skipped with "its stamps were made for another object (a copy?)", a volume created by the tink of `main` (owner stamp, no resource stamp) with "it has no resource stamp yet (plan apply writes it)", and the original was scheduled (a copy job was queued). The reasons were read from the daemon's published status document.
- **An unbound instance.** An instance created by the tink of `main` was planned with the line "has no resource stamp yet: `tink plan apply` writes it and restarts none", and an ordinary `plan apply` wrote `instance/default/legacy`; its process id and uptime were unchanged, so nothing was restarted.
- **`--adopt`.** A hand-made volume copy that a stack then declared was planned with one grouped line naming it ("carries stamps made for another resource (copies?)"); `plan apply --adopt` rewrote its resource stamp to its own address, and the next plan had no such line.

Not run live: `tink helper status` reading those reasons (the status document was read directly); an image (`kind: image`) carrying the stamp; and a daemon running as a helper instance under a narrowed certificate. The mutation checks of the tests (a broken consumer makes its test fail) were run on fakes.

## Not built

"Stamped elsewhere" as BLOCKED and `--adopt-from OLD` are not built. The `kind: helper` instance is not stamped when the stack installs it, so removing its document from a stack never lists it: `tink helper remove` removes a helper.
