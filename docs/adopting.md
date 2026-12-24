# Moving a server to 0.3, and adopting what tink does not own yet

**For a person (or an agent) who has a server that tink 0.2 or earlier managed, and stack files written for it.** This page puts the fix-up pages in
the order to do them, says the two things that are new in 0.3 and can surprise a server that is in use, and then says how to bring an app that no
stack owns (one made with `tink run` before 0.3, or by hand) under a stack. There is no migration code: every step is a command you read and run.

**Status: run once on a disposable Incus 7.8 server (lab L-2026-12-24) that was set up with a build of the tag `v0.2.0`:** a helper installed with
it, a stack of a network, a profile, a volume with copies to a second pool, two instances, a file and an exec (with four of the six old field
names and a `kind: publish`), two restore points, an app made with that version's `tink run`, and an instance made with `incus launch`. Every step
below was then done with the 0.3 build, in this order, and what the run showed is in the text. **Not run:** a backup target on another server, a
stack with `network: own` or derived files, self-registered ingress routes (their pages were run on their own), a helper upgraded to a published
image (the lab upgraded with `--binary`), and a server with more than a handful of objects.

Read the whole page first. Ask the owner before acting on a server that is in use.

## What is new, and why the order matters

**The helper now puts things back.** From 0.3 the helper's daemon compares every object a stack owns with what was last applied to it, and after two
minutes puts back a setting, a device, a profile list or a firewall rule that differs, and starts a stopped instance that is declared running
([drift.md](drift.md)). It is on by default. It acts only on what `tink plan apply` of 0.3 has stamped and recorded, so nothing happens when the new
helper starts; it begins with your first apply of each stack. Two things follow.

- **Run `tink plan` before the first apply, and read every line.** On a server that has been changed by hand since the file was written, the plan
  shows each difference as an update, and an instance that is stopped as `state: Stopped -> Running (start)`. What the plan shows is what the apply
  will do and what the helper will then keep. For each line, decide: change the file to say what the server has (`state: stopped` on an instance
  that is meant to be stopped; the value the server has; `heal: none:` with a reason on a resource you tune by hand), or let the apply change the
  server.
- **Apply, or pause, before you upgrade the helper.** Either the stacks are applied with 0.3 first, so that what the server has is what is recorded
  and the new helper finds nothing to put back; or `tink daemon pause --for 24h` is run first, and the helper reports and puts nothing back until
  you `tink daemon resume` ([drift.md](drift.md#pausing)). The steps below apply first and also show the pause.

**`plan apply` now deletes, after asking.** An object that carries a stack's stamps and that none of the files given declares is listed by `plan`
and deleted by `plan apply` after a question; volumes and virtual machines are kept unless `--delete-data` is given
([ownership.md](ownership.md#removing-what-is-no-longer-declared)). The files you give are the stack: always give all of a stack's files, and read
the list before answering yes. Nothing made by 0.2 is listed until it has been stamped by an apply of 0.3.

## The order

| Step | What | Page |
|---|---|---|
| 1 | Save what the old tink says; stop whatever runs tink on a timer; install the new tink | this page |
| 2 | Change the stack files: the six renamed keys | [removals/file-format.md](removals/file-format.md) |
| 3 | Change the stack files: what went with app publishing | [removals/publishing.md](removals/publishing.md) |
| 4 | Stop the old helper; re-mark the volumes and the restore points | [removals/stamp-and-key-names.md](removals/stamp-and-key-names.md), its steps 1 and 2 |
| 5 | `tink plan` each stack and read it; then `plan apply --adopt` and `plan apply` | the same page's step 4, and above |
| 6 | Rename the helper's keys, fix its start command, upgrade it | the same page's step 3, and below |
| 7 | Remove the old keys that are left | the same page's step 5 |
| 8 | Check | the same page's step 6, and below |
| 9 | Adopt the apps no stack owns | this page |

The key-names page does its step 3 (the helper) before its step 4 (the apply). Here the apply comes first, for the reason above; both orders work,
and with the helper first you pause before upgrading it.

### 1. Before anything changes

With the old tink still installed:

```sh
tink plan STACK.yaml > before-STACK.txt 2>&1          # for every stack
incus config get HELPER oci.entrypoint --project HELPER_PROJECT > before-entrypoint.txt
```

and count the restore points of every volume that has copies (the key-names page's step 2 prints them). Stop any host cron entry or unit that runs
`tink`, and put it back after step 8. Then install the new tink where you run it from, and **run none of `tink plan apply`, `tink backup run` or a
`tink helper` command from it until the step that says to**. `tink plan` reads only and is safe at any point.

### 2 and 3. The stack files

Nothing on the server changes in these two steps. A file with an old name does not load, and the error names the line and the page:

```
home.yaml: resource "homebr" (line 12): allow_disruption: is no longer read: write disruptive: instead, with the same value (see docs/removals/file-format.md)
home.yaml: resource "web": kind: publish is no longer read: tink no longer publishes apps (names, proxy routes, sign-on rules): remove the document, and write the proxy's route by hand in the file that holds it (see docs/removals/publishing.md)
```

Do [file-format.md](removals/file-format.md) first (a `grep` and a `sed`), then [publishing.md](removals/publishing.md) for a stack that used
`kind: publish`, `site:`, `network: own`, `derive:` or the removed commands. A server that registered routes with `user.tink.ingress.*` keys also
needs [removals/ingress-self-registration.md](removals/ingress-self-registration.md). A script that reads `tink helper status --json` needs the
key-names page's section on the underscore keys, [removals/status-json-findings.md](removals/status-json-findings.md) and
[removals/status-states-list.md](removals/status-states-list.md).

One difference from what the publishing page says, for a server that comes straight from 0.2: the publish stamps are still under their **old** names
(`user.tink.publish.NAME`), which nothing reads, so the plan does not show them as removals. It lists them as "not in the stack (left alone)" and
you remove them by hand in step 7.

When the files load, `tink plan STACK.yaml` shows the policy of each volume with copies as new and its copies as never run, an exec with `triggers:`
as `would run`, and ends with a line that the declared objects have no stamp. That is the server before step 4, not something to apply.

### 4. Stop the old helper, re-mark the volumes

Do steps 0, 1 and 2 of [stamp-and-key-names.md](removals/stamp-and-key-names.md) as written: save `rename.jq`, stop the helper's instance, write
`rename-volumes.sh`, read it, run it, and count the restore points again. On the lab the file had 13 lines, two of them restore points, and both
were listed afterwards under the new marker. Then, for each instance that an exec with `triggers:` ran on, rename the hash (the first bullet of
that page's step 4), or the exec runs once more at the apply.

### 5. Plan, read, apply

```sh
tink plan STACK.yaml
```

Now the plan is about your server. On the lab, with nothing changed by hand, it said no changes and listed five declared objects without a stamp.
After an instance had been stopped by hand and a CPU limit changed by hand, it said:

```
  instance/db: would update
      state: Stopped -> Running (start)
  instance/web: would update
      config.limits.cpu: "1" -> "2"
```

Decide each line as said above (the lab added `state: stopped` to `db` and let the limit go back to the file's value). When the plan shows only what
you accept:

```sh
tink plan apply --adopt STACK.yaml    # stamps the declared objects that exist; restarts nothing; makes the changes the plan showed
tink plan apply STACK.yaml            # writes what was applied onto each object
tink plan STACK.yaml                  # no changes; the old keys are still listed as "not in the stack" until step 7
```

On the lab the instance's process id was the same before and after. Do this for every stack. While the helper is stopped, `plan` ends with a note
that nothing on the server will run the copies; that is true until step 6.

### 6. The helper

Rename the marker and its siblings on the helper's instance (the loop in the key-names page's step 3). Then look at its start command:

```sh
incus config get HELPER oci.entrypoint --project HELPER_PROJECT
```

A helper installed by 0.2 has `--no-ingress` in it (or `--ingress-via-api`, `--routes-dir`, `--ingress-instance`), and one from a later build may
have `--reconcile-dns`, `--reconcile-derived`, `--reconcile-site` or `--reconcile-resync`. None of them exists any more. The upgrade refuses such a
helper before it changes anything, and says which flag:

```
the new tink does not accept the helper's start command (checked against this tink's own flags, which is the new helper's code when both are one build):
  unknown flag: --no-ingress
... Nothing was changed: the helper is stopped, as it was
```

Set the command again without those flags, keeping every other word as it is:

```sh
incus config set HELPER oci.entrypoint="/usr/local/bin/tink daemon run --remote host --jobs /data/jobs --status-volume helper-status --status-pool default --status-project tink-helper" --project HELPER_PROJECT
```

If you have not applied every stack in step 5, pause now; it works while the helper is stopped, once its marker has the new name:

```sh
tink daemon pause --for 24h
```

Then upgrade (`tink helper upgrade --help` first; a build of your own needs `--binary` and a static binary, `CGO_ENABLED=0`):

```sh
tink helper upgrade
tink helper status      # healthy; "paused: until ..." if you paused; states: "declared: converged"
```

An upgrade that cannot start the new helper puts the old one back ([helper.md](helper.md#upgrading-it)). On the lab the upgrade took the stopped
helper, put the binary in, started it, and the status was healthy with the pause shown. A finished job from the old helper shows as
`last job: ID succeeded, finish time not recorded` until the next job.

### 7. Remove the old keys that are left

The key-names page's step 5. On a server that comes from 0.2 the finder lists the publish stamps and the exec hashes under their old names, the
owner stamp `user.tink.stack` on volumes, `user.tink.run.command` on instances made with `tink run` (rename that one, to keep the record), and the
helper's old status key. On the lab, after they were removed, the finder printed nothing and `tink plan` listed no `user.tink.` key as "not in the
stack".

### 8. Check

Everything in the key-names page's step 6 except the `tink join` comparison (the command is gone), and:

- **Restore points.** `tink backup restore VOLUME --from TARGET -f STACK.yaml --snapshot none --as check-listing` names the restore points; they
  must be the ones you counted. Restore the newest and look at a file you know. **A restore point made before 0.3 does not record the ids its files
  are stored under**; before you attach a volume restored from one to a container, set the record by hand as
  [volume-backup.md](volume-backup.md#restoring-from-a-target) says ("Who owns the restored files"). Copies made from now on carry it.
- **The helper keeps things.** If you paused, `tink daemon resume`. Change a CPU limit of one instance by hand
  (`incus config set NAME limits.cpu=1`): `tink plan` shows the difference, and within three minutes it is back and `plan` ends with
  `daemon: put back instance/PROJECT/NAME`. Stop an instance that is declared running: it is started again. On the lab both happened within two
  and a half minutes, and an instance declared `state: stopped` stayed stopped.
- **Somebody is told.** Nothing is set after an upgrade: `tink helper alerts set --webhook URL --heartbeat URL`, then `tink helper alerts test`
  ([alerts.md](alerts.md)).
- Put back the cron entry or unit you stopped in step 1.

## Adopting an app that no stack owns

An instance made with `tink run` before 0.3, with `incus launch`, or by anything else, belongs to no stack: `plan` of another stack never touches
it, the helper does not keep it, and nothing deletes it. To bring it under a stack, write the stack from what is there, and stamp it. Nothing is
restarted.

```sh
tink export NAME > NAME.yaml          # add --project P for an instance in another project
```

`export` writes the instance and the volumes it uses, checks the file against the server with the code `plan` runs, and prints the result to
standard error: "no changes" for each resource is the goal. Then edit the file:

1. **Give the stack a name**, as the first document. A file with no `kind: stack` is not a named stack, and nothing is stamped for it.

   ```yaml
   kind: stack
   name: NAME
   ---
   ```

2. **Fill in what the export could not know.** An instance that was not made from an OCI image has no `image:` line (a comment says what it was
   built from): write the alias, for example `image: images:debian/13`. Each volume needs a `backup:` answer, `snapshots:` with a schedule and
   `retain`, or `none:` with the reason ([volume-backup.md](volume-backup.md#declaring-it)). A value that looked like a secret was written as
   `${secret:NAME}`: add it with `tink secret set` ([secrets.md](secrets.md)).
3. **Plan.** `tink plan NAME.yaml` should show only what you added (a volume's snapshot schedule), and end with
   `ownership: N declared objects have no stamp ...`.
4. **Adopt and apply.**

   ```sh
   tink plan apply --adopt NAME.yaml
   tink plan NAME.yaml                # no changes
   ```

   ```
   adopt: stamped user.tink.intent.stack and user.tink.intent.resource on 2 objects (1 instance, 1 storage-volume); restarted 0
   instance/kuma: wrote its applied record (a stamp is not a change; nothing was restarted)
   ```

   Instead of the flag, the file can say it: `ownership: adopt-on-apply` in the `kind: stack` document, and an ordinary `tink plan apply` adopts.

From here the app is the stack's: the helper keeps it as applied and starts it again when it stops, `plan` shows what differs, and removing it from
the file and applying deletes the instance after a question and keeps its volumes. On the lab an app made by 0.2's `tink run` (with a volume and a
published port) and an instance made with `incus launch` (with a volume) were both adopted this way; their process ids were the same before and
after, the app still answered on its port, and when the adopted app was stopped by hand the helper started it again about two minutes later.

What adopting does not do:

- It never takes an object that carries **another stack's** stamp: the stamp stays as it is, and `adopt` says there was nothing to stamp. (`plan` warns
  on a volume that another stack has stamped and this one declares too.)
- It does not adopt what the file does not declare. A volume the export did not write (one the instance does not mount) stays unowned.
- It does not make the file complete. An exported file records what is there, not why: `depends_on`, `kind: exec` steps, copy targets and the
  like are yours to add ([export.md](export.md)).

An app made with 0.3's `tink run` needs none of this: the run writes `NAME.yaml`, stamped and applied
([docker-to-tink.md](docker-to-tink.md#the-file-it-leaves)).

## Do not

- Do not run `tink plan apply` of a stack before you have read its `tink plan`.
- Do not upgrade the helper of a server whose stacks are already stamped by 0.3 without applying them or pausing first.
- Do not give `plan apply` only some of a stack's files and answer yes to the list.
- Do not write code to read an old key or an old field name. The owner chose spending an agent's time over lines of code.
- Do not put a real host name, domain or address in a commit message, an issue or this page.
