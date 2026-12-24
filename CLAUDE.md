# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Commands

CI (`.github/workflows/ci.yml`) runs exactly these, in order; run them before pushing:

```
gofmt -l .                 # must print nothing
go build ./...
go vet ./...
staticcheck ./...          # go install honnef.co/go/tools/cmd/staticcheck@latest
go test -race ./...
```

```
go build -o tink ./cmd/tink                       # the binary (/tink is gitignored)
go test ./internal/resolve -run TestName -race    # one test; -run takes a regexp
```

Tests need no Incus server: they use injected fakes. Anything that talks to a real daemon is verified by hand against a
disposable host, and the README's per-command "Status" notes record what has actually been run live.

## What tink is

A single Go binary (`cobra`, module `github.com/minihci/tink`): a convergence tool for Incus. A person declares a workload in a stack file;
tink makes Incus match it and keeps it matching. Commands: `run`, `compose import`, `plan` / `plan apply` / `plan explain`, `export`, `daemon`,
`backup`, `secret`, `remote`, `helper`. It talks to Incus through Incus's own Go client (`github.com/lxc/incus/v7`), not by shelling out. The
exception is a `kind: incus` resource, which runs the command its author wrote.

The target is the MVP design (`docs/superpowers/specs/2026-12-23-mvp-design.md`); `docs/roadmap.md` says what of it is built. App publishing
(names, proxy routes, sign-on rules, sites, and the commands and kinds for them) was removed and is kept at the git tag `before-mvp`;
`docs/removals/publishing.md` is its fix-up page. Do not bring any of it back.

## Architecture

`cmd/tink` is a thin cobra layer (argument parsing and guards only). Each capability is a plain importable package under
`internal/`, so a future UI or API server can reuse it. The README's architecture block lists the packages; the parts that take
several files to see are below.

- **One binary, no client/server split.** `tink daemon run` is a subcommand of the same binary. tink holds no state of its own:
  Incus owns everything, and tink diffs live Incus state directly. Don't add a state file or a separate daemon binary (the
  `internal/daemon` package doc says why).
- **The server is chosen once per process.** `--remote NAME` / `$TINK_REMOTE` is applied in `main.go`'s root command and stored
  in process-wide state in `internal/incusapi` (`UseRemote`); every `incusapi.Connect` then goes to that remote.
- **`internal/prepare` is the one place the passes run in order.** `plan` and `plan apply` call `prepare.Prepare` (load, defaults, secrets, connect, qualify images, `resolve.Levels`), and apply reuses its connection and levels (`resolve.ApplyPrepared`). `plan explain` shows what each pass made by giving `prepare` a `Trace` (`internal/explain`): it compares the resources before and after each pass, so a pass needs nothing added to be explained. A new pass goes into `prepare`, not into either command; the flags both share (`--socket`, `--offline`, `--secrets`, `--identity`) are persistent flags of `plan` (`cmd/tink/stackflags.go`).
- **The resolver (`internal/resolve`) is the core.** A stack is YAML documents of kinds project, profile, network, network-acl, storage-volume,
  backup-target, image, instance, file, exec, incus and helper, and one that is not a resource to converge: `stack` (a name, a default project and
  defaults), which is kept out of the graph. The whole `user.tink.intent.` prefix is what tink OWNS (the class of a key is its prefix, `ownership.ClassOf`): a live key under it that the stack no longer derives is a planned removal (`instance.StaleOwnedKeys`, `resolve/ownedkeys.go`; the owner stamp, the resource stamp and the applied record are never derived, so never taken back). Nothing derives a key into a config today, so this is what takes the stamps of a removed feature off an object. `helper` (`helperkind.go`)
  declares the helper: adopted and only reported on when present, installed (through `internal/helper`) when absent, never upgraded or removed. `graph.go` computes dependency levels (resources within a level
  apply concurrently; ties are broken by kind then name so a plan reads the same on every run). Dependencies come from
  name-matching (an instance's project, profiles, networks and volume-backed devices) plus explicit `DependsOn`; deliberately not a
  Terraform-style expression language. `Plan` is pure reads; `apply*.go` converges. Design and rationale are in
  `docs/resolver-architecture.md`.
- **The stack file's keys are a written list.** `resolve/format_test.go` holds every key a document may have (one word each; `depends_on` is the exception) and fails when a struct tag is added, renamed or removed without it, or when `resolve/testdata/format/every-field.yaml` has no example of a kind or a key.
- **A removed or renamed kind or field is a load error that names its fix-up page.** `resolve/retired.go` holds the table (`retiredKeys`, `retiredKinds`); each YAML
  document is checked against it before it is decoded, so the message names the line and says what to write instead. A removal or rename adds a row there,
  and nothing reads the old name.
- **One finding type.** `internal/finding` is the shape for "something was noticed": severity (error, warning, note), a required reason (a fixed phrase written as a literal where the finding is raised, never built from what was found; `finding.New` refuses an empty one), a subject and a detail. Error means the finding blocks the thing it is about. The backup checks (`backupext`), the helper's health and every plan use it: `PlannedResource.Findings` is the one list, and `Blocked()`, `Warnings()`, `Notes()` and `Drift()` select from it (confirmed image drift is a warning with the reason `resolve.ReasonImageDrift`). `plan` prints them grouped by severity and reason, each group in the order it was raised, so what it prints does not depend on who raised a finding first. `PlannedResource.Changes` stay strings: a change is not a finding. The package imports nothing of tink's.
- **One result, one state record, one clock.** `internal/observe` (imports only `instant` and `finding`) is what the daemon found and since when: an `observe.Result` (what, resource, a state in `converged`, `drifted`, `blocked`, `skipped` or `failing`, a fixed reason, and `Wrote`, `Restarted`, `Detail` findings and `Err`, which are for the log and never stored). The status document (protocol 3) carries one list, `states`, of `observe.Record`, and a bounded `events` list (`healed`, `restarted`, the most recent 20, no content). One `observe.Clock` keeps `since` while a state and its reason are unchanged, tells a reconciler whether a result was a transition (so a log line is written then), forgets what a pass did not report, and is seeded at startup from the daemon's own stored document (`Publisher.Load`, the same key it publishes), so a restart keeps the `since` a pass confirms; a document that cannot be read seeds nothing. Failing copies are states whose `since` is the `failing-since` stamp, not the clock's. `internal/daemon/reconciler.go` is the event-woken loop that produces results (it also wakes itself when an action says when, `Again`); the drift pass below runs on it. A pass that could not read keeps the states it had. See `docs/helper.md#the-states-list`.
- **The daemon keeps what stacks own as it was applied (`internal/drift`).** It compares each object whose two stamps classify as `here` with its applied record, never with a stack file (the daemon has none), and nothing else: a copy, an unbound or unstamped object and one with no record are not compared. `drift.Compare` is pure; `drift.Corrector` holds the grace period (two minutes in the daemon's memory, counted from when the difference was first seen as it is now) and the start attempts (five, with a doubling wait). It writes only through the narrow `drift.Server` interface, whose `Change*` methods are a read, a decision and a write inside `incusapi.RetryOnConflict` (`drift.Incus`), and it decides again on the fresh read: a record or stamp that changed, or a working mark, means no write. It starts a stopped instance that the record says runs; it never stops, deletes, creates or rebuilds anything, never writes a key that needs a restart on a running instance (reported `blocked`), and never writes a network in use. `state: stopped` and `heal: none` on a resource reach it through the record. `internal/working` is the mark (`user.tink.outcome.working`, an instant an hour ahead) that `plan apply` puts on an instance while it creates or rebuilds it; the daemon skips a marked object. `tink daemon pause --for D` / `resume` write and remove `user.tink.outcome.helper.pause` on the status volume (at most 24 hours); `tink daemon run --drift correct|report|off` is the mode, `correct` by default. A narrowed certificate's rules name each owned object (`authz.Scope.Kept`), so `plan apply` ends by rewriting them (`keepNarrowingCurrent`, a warning when it fails), and `plan` ends with what the daemon says about the stack's objects (`noteDaemon`). The states are `What: "declared"` with the object's address; `drifted` (waiting, paused, report-only, opted out) is not a health problem, `blocked` and `failing` are. See `docs/drift.md`.
- **The daemon tells somebody (`internal/alert`), and the addresses never reach a place that prints them.** After each publication of the status document that worked, `alert.Notifier.Observe` is given the document's states: a state is a problem when `observe.Record.Problem` says so (failing, blocked, or a backup that is skipped), which is also exactly what degrades the helper's health because of a state (a test holds the two together). It posts one message per look to the webhook for what is newly a problem, what recovered and what the daemon gave up on (`Notifier.Final`, which the daemon sets to `drift.GaveUp`: the one change of reason that is a message), keeps what it could not deliver (20, retried every minute) and asks for the heartbeat address at most every `every`. What stood in the stored document at startup is taken as said (`Seed`), unless that document says a message was waiting. The webhook and heartbeat addresses carry tokens: they live only in `tink-alerts.json` on the helper's config volume (mode 0600, written by `tink helper alerts set` through the instance file API, read by the daemon at every look), `alert.Config` is never printed, a failed request is reported by a fixed phrase (`send.go`; the HTTP client's error quotes the address, so it is never wrapped), and the status document's `alerts` object holds only two booleans, a count and a fixed reason. When adding a log line, a status field or an error near them, check the tests that search for the token (`internal/alert`, `internal/daemon/alerts_test.go`, `cmd/tink/helperalerts_test.go`). See `docs/alerts.md`.
- **A helper upgrade tries the new tink before it stops the old one, and puts the old one back** (`internal/helper/upgrade.go`): the start command is run with `--help` in the running helper (or checked against this tink's own flags, `acceptsDaemonStart`), the previous binary or image name is kept, and a helper that does not stay up is replaced by the previous one with the drain lifted. See `docs/helper.md#upgrading-it`.
- **`tink run` ends in a file, and a start is checked.** A run that succeeds writes `NAME.yaml` in the current directory, the stack of that one app (`cmd/tink/runfile.go`): the file must not exist (checked before anything is made; a run never overwrites one), the instance and the volumes the run creates are stamped as stack NAME's in their creation requests (`dockerrun.Options.Stack`, `ownedBy`), the file is written by the code behind `tink export` (`resolve.Export` with `Stack`, `NoProject` and `Header`; there is one way to turn an instance into a file), and it is then applied by the code behind `plan apply` (`prepare.Request.Given` hands it the secret values the run holds, which no store has yet), which changes nothing and writes the applied records. `--no-file` and `--rm` write none and stamp nothing. A volume with the instance's name is made as `NAME-data` and the output says so, because a stack's names are unique across kinds (`resolve.Levels`); it is refused up front only when a volume of either name exists or another mount of the run uses the new one (`nameVolumesForStack`, `checkRenamedVolumes`), and `--no-file` keeps the name. Every start made for a person, by `tink run` or by a stack's apply (`resolve/started.go`), is followed by `instance.StillRunning`: an instance that is not running two seconds later fails with the end of its console log, redacted of secret-looking environment values. See `docs/docker-to-tink.md`.
- **Plan also judges drift and policy**, not just existence: image drift by fingerprint (`volatile.base_image`, not `image.id`,
  see `imagedrift.go`) driven by an instance's `update` (the rebuild's runtime-config check is made only on servers older than Incus 7.6, `rebuildRefreshesImageConfig`), and each storage volume's declared backup policy
  (`policy.go`, `volumebackup.go`).
- **Volume backup is split across six packages.** `backupmeta` (what is recorded on a volume, the policy and schedule
  arithmetic; depends on nothing else here but `backupext` and `finding`) is used by `volbackup` (copy/restore/verify), `backuprun` (which copies
  are due) and `daemon` (schedules from the volumes themselves). `resolve` does not import it: it asks `backupext.Get()`, the
  interface `backupmeta` registers in its `init` (the declaration types live in `backupext` too), to write the policy onto the
  volume at `plan apply`. `resolve/imports_test.go` fails if the converger imports a package that is not on its list; do not add a
  capability to it. See `docs/volume-backup.md`.
- **Ownership is two stamps, and they are not part of a diff.** `user.tink.intent.stack` (whose it is) and `user.tink.intent.resource` (the address of the object it was made for, `ownership.Address`; an `incus copy` keeps every `user.*` key, so the pair is what tells a copy from the original) are written in the creation request of every kind tink
  creates for a named stack (project, profile, storage volume, instance, network, network ACL, image properties), by `ownership.With(config, stack, address)`. `ownership.Classify(config, stack, address)` answers unstamped, elsewhere, here, copy or unbound (owner stamp, no resource stamp yet), and a consumer acts only on `here`: `backuprun.Discover` skips a copy or an unbound volume with the two fixed reasons. The stamp dimension is `PlannedResource.Ownership`, read from the live object by `observed` and classified in `planKind`, so it is never a change line, an action or an exit status; `plan` ends with up to three grouped lines
  (`OwnershipReport.Lines`). An ordinary `plan apply` writes a missing resource stamp on an object the stack already owns, in the same write as a real change or alone through the narrow write (`stampObject`, `resolve/adopt.go`), and never claims an unstamped object or a copy. `plan apply --adopt` (or `ownership: adopt-on-apply` on `kind: stack`) is a pass of its own with that same stamp-only write for both stamps: it claims unstamped objects and copies, must not read `Restart` or change an instance's state (a test fails if it does), and leaves another stack's object alone (`--adopt-from` is not built). The keys are refused in `config:` of every kind and never exported. A third intent key, `user.tink.intent.applied` (`internal/applied`, a leaf package the daemon can import too), records what tink applied (config keys with values, devices as blocks, an instance's profile list, an ACL's rules; secret-valued, secret-named and oversized values by name only; empty values never) and is written in the same call as the config of an instance, profile, volume, network and ACL, or alone through the narrow write; `applied.StaleApplied` is the one function `plan` and `apply` both ask for what was applied and is no longer declared (`resolve/applied.go`, `staleFor`), used only on an object whose resource stamp matches, and `apply` removes exactly that by default. See
  `docs/ownership.md`.
- **A whole object the stack no longer declares is deleted only by `plan apply`, after a question.** The files given are the stack. `resolve.PlanRemoval` (`resolve/remove.go`, pure reads) lists every object on the server whose two stamps classify as `here` and that no document declares, and nothing else: an unstamped object, another stack's, a copy and an unbound one are never listed. Data (a custom volume, a virtual machine), what something that stays still uses and what Incus never deletes (a project's `default` profile, the project `default`) are listed as kept; `--delete-data` deletes data, with a list and a question of its own. `resolve.Remove` deletes in the order the server accepts and stops at the first failure. `cmd/tink/remove.go` asks (`--yes` answers; no terminal and no `--yes` deletes nothing) and deletes nothing when the apply left anything blocked or failed. The daemon never calls either function; do not give it a reason to.
- **Exit statuses are part of the interface (#296).** `plan`: 0 no changes, 2 changes (a deletion counts), 3 something BLOCKED. `plan apply`: 0 converged, 3 left BLOCKED or SKIPPED, 4 converged and what is no longer declared was not deleted. 1 is a failure. Both end with a `summary:` line; the constants are in `cmd/tink/remove.go`.
- **The helper is an Incus instance, not a service.** `tink helper install` creates an instance running `tink daemon run`.
  `internal/jobs` is its work queue, a directory where `READY` is written last so a half-pushed job is never read. The helper
  publishes a status document as a config key (`user.tink.outcome.helper.status`) on a custom volume that its instance points at
  (`user.tink.outcome.helper.status-volume`, `POOL/VOLUME`; a volume has no devices, so the helper needs no edit right on any instance), read back by
  `internal/helper` (helpers installed before that keep it on their instance). See
  `docs/helper.md` and `docs/daemon-jobs.md`.
- **Secrets never reach a place that prints them.** `${secret:NAME}` is accepted only in an instance's `environment.*` values
  (`resolve/secretrefs.go`); anywhere else it is a load-time error. Values are age-encrypted in a committable `secrets.yaml`
  (`internal/secrets`), and output goes through a redactor. When adding a place that renders config, check it can't leak an
  expanded secret (`maskconfig_test.go`, `cmd/tink/redact_test.go`). See `docs/secrets.md`.

## Conventions

- **Metadata keys.** Everything tink reads or writes on an object's config lives under `user.tink.*`, and every such key is intent (tink wrote it from
  the declaration, under `user.tink.intent.`) or an outcome (whatever ran wrote it, under `user.tink.outcome.`); see the glossary's "Key classes". A new key
  picks its class by its name. `cmd/tink/keynamespace_test.go` scans non-test Go source for string literals starting `"user.` outside the namespace, and for
  `"user.tink.` literals that have no class.
- **Docs travel with code.** Update the docs a change touches in the same PR, and flip "not yet run / not yet built" claims in
  the README and `docs/` when they stop being true. Package doc comments carry much of the design rationale; read them before
  changing a package.
- **This repository is public.** Never put a real hostname, domain, address, account, or a description of where something
  runs or what is weak about a particular site in code, tests, fixtures, golden files, docs, commit messages, or PR and issue
  text. Use documentation values (`example.org`; `192.0.2.0/24`, `198.51.100.0/24`, `203.0.113.0/24`) and generic words ("a
  homelab host", "a public VPS"). A measurement taken on a real host cites a lab ID (for example "L-2026-10-17") and states
  the software version; the host's name and the raw output stay in the author's private notes. Read PR and issue text before
  posting it, because it is public too.
- **No deprecation period for undeployed features.** If nothing has been deployed with a feature, remove it outright.
- **Before 1.0, fix hosts with a page, not code.** When a rename or removal touches something deployed (config keys, CLI
  names, an image name), write an agent-followable page that says how to find the affected instances, fix them and test the
  result, in the style of `docs/removals/publishing.md`, add the old name to `resolve/retired.go` so that a stack that still uses it gets a load error
  naming the page, and make the plain change in code. Do not write
  migration or compatibility code; fixing the few places that need it costs less than carrying lines that run once.
- **Releases.** A `v*` tag builds the binaries (`release.yml`) and the helper image (`helper-image.yml`). The version is
  compiled in from the tag, and `tink helper install` with no flag picks the image published for the version it reports.

## Working in GitHub

**During the MVP run**, `docs/mvp-run.md` says who does what. The agent building a step commits locally and does nothing on GitHub. The reviewing agent posts,
opens pull requests into `mvp` and merges them there without showing the owner each one first. `main` is still merged by the owner.

**Parent and sub-issues** (#254 with #255 to #258 is the model).
- The parent's body is the stable part: what was looked at, what is already right, the gaps, a "Not gaps (decided)" list so they are not found
  again, and "Done when". Change it only when the scope changes, and say why in a comment. It closes when its sub-issues do.
- A sub-issue says what, the evidence, and a "Done when" that a test or a command can answer. Link it with
  `gh api -X POST repos/minihci/tink/issues/PARENT/sub_issues -F sub_issue_id=ID` (ID is the issue's numeric `id`, not its number); order with
  "blocked by".
- A side thought goes into a `[parked]` proposal issue, not into the change in hand.
- Show the owner the titles and bodies before filing: filing is public.

**Check the premise first.** An issue claims something about the code or a dependency. Read the code (a dependency's source too) before changing
anything, and record what was found with file and line. If the premise is wrong, say so and close or reshape the issue (#256: the Incus client
already names a missing extension).

**Comments are the log.** A later reader, or another machine, learns what happened from the issue. Post as it happens, one comment per event,
dated and starting with its kind:
- *Plan*: the approach, the files, the live check, what is out of scope. Before work; shown to the owner first.
- *Finding*: what was expected, what was found, tagged [code], [docs], [lab] (with the software version) or [proposed], and what it changes.
- *Measurement*: method, software version, a table, what was not measured. Raw output stays in the private notes; the comment cites a lab ID.
- *Decision*: what was chosen, what was dropped and why, who decided.
- *Correction*: an earlier comment or the issue was wrong. A new short comment, not an edit; shown to the owner first.
- *Closing*: what changed (the PR), what was left on purpose, when to reopen. Close "completed" when the work was done, measuring included, and
  "not planned" when it was decided not to be a gap.
A PR description says what the change is and links the comments. It is not the only place a finding is written.

**Pull requests.**
- One branch from `main` per sub-issue; stack only when one needs the other, and then merge bottom-up with merge commits.
- The title ends with the issue number. The body says `Closes #SUB` and `Part of #PARENT`, what changes, the tests, what was checked (the CI
  commands), and, plainly, what was run live, what only on fakes, and what was not run.
- The milestone and the `area:` label are the issue's. Docs go in the same PR.
- Show the owner the description before opening. Never merge: merging waits for the owner, per PR.
- After a merge: sync `main`, delete the branch, update #218.

**Labels and milestones.** A milestone is an arc toward 1.0; each issue has one `area:` label (`area:core`, `area:daemon`, `area:service`), and
`proposal`, `parked`, `removal` or `bug` where they apply. Move an issue out of a milestone before closing it. An issue found mid-work starts with
"Found while: #N" and is listed on #218 under Open detours.

**#218 (where we are)** is the status page: read it first, update it last, without asking.

**Public text.** Every issue, comment, PR body and commit message is public: the rule under Conventions applies, and the check script in the
private notes (`hooks/check-text.sh`, installed by `hooks/install.sh`) runs on each before it is posted.

**Git identity.** If none is configured, set `GIT_AUTHOR_NAME`, `GIT_AUTHOR_EMAIL`, `GIT_COMMITTER_NAME` and `GIT_COMMITTER_EMAIL` for the commit to
`Morgan` and `33681253+m16d@users.noreply.github.com`. Never `git config`, and never the account email (it would sit in public history).
