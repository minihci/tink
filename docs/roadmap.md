# Roadmap and architecture

**Status: rewritten 2026-12-24 for the MVP.** The target is [the MVP design](superpowers/specs/2026-12-23-mvp-design.md), approved by the owner on 2026-12-23; this page says what of it is built, what comes after it, and the rules the code is kept by. Claims are marked **[code]** (read in this repository) or **[proposed]**.

## What tink is

tink is a convergence tool for Incus. A person declares a workload in a file; tink makes Incus match it, keeps it matching, and removes what the file no longer names. `tink run` and `tink compose import` are on-ramps that end in such a file, and a file can equally be written by hand. See [what-tink-is.md](what-tink-is.md).

## The MVP (v0.3.0)

It is finished when the owner's everyday apps are declared in tink files, adopted, and correct their own drift. Four goals, decided by the owner:

1. `tink run` is a solid on-ramp that ends in a tink file.
2. The file format is stable for everything the MVP covers.
3. A declared workload has its drift corrected automatically.
4. tink deletes what a stack no longer declares, and keeps data by default.

The work, in order. A step is done when its checks in the design pass on a disposable Incus server.

| Step | What | State |
|---|---|---|
| 1 | Remove what is out of scope: app publishing, sites, and the commands, kinds and fields that came with them ([removals/publishing.md](removals/publishing.md)) | built |
| 2 | Settle the file format: one-word field names, `tink compose import` ([removals/file-format.md](removals/file-format.md)) | built |
| 3 | Delete what a stack no longer declares, after showing the list; data kept by default; a plan honest enough to script ([ownership.md](ownership.md#removing-what-is-no-longer-declared)) | built |
| 4 | Correct drift: the helper puts back what the last apply recorded, starts a stopped instance again, and can be paused ([drift.md](drift.md)) | built; run live on Incus 7.8 with `authz: narrow` (L-2026-12-24) |
| 5 | `tink run` writes the stack file for what it made ([docker-to-tink.md](docker-to-tink.md#the-file-it-leaves)); `plan apply` fails an instance that exits at once | built; run live on Incus 7.8 (L-2026-12-24) |
| 6 | A message when a copy fails or drift cannot be corrected, a heartbeat ([alerts.md](alerts.md)), and a helper upgrade that cannot leave the server without a helper ([helper.md](helper.md#upgrading-it)) | built; run live on Incus 7.8 (L-2026-12-24) |
| 7 | The owner's own apps adopted, with the owner present. The page for it, [adopting.md](adopting.md), is written and was run on a server set up with `v0.2.0` (L-2026-12-24) | not done: it is the owner's |

### Not in the MVP

- **App publishing.** No names, proxy routes, sign-on rules or mesh records. The code was removed and is kept at the git tag `before-mvp`. A reverse proxy, a DNS server and a sign-on service are ordinary instances, written and configured by the person.
- **1.0 work:** secrets as files, graceful stop, readiness and dependent restarts, a rebuild-from-empty-host lab, a restic engine, the mesh, `tink init`, more Compose coverage.

### What the MVP must never do

- Destroy data because a line was removed from a file.
- Have the helper fight a person who is working by hand.

## After the MVP: what 1.0 means

The goal is to run a homelab and its self-hosted apps from one git repo of stacks and secrets. 1.0 is reached when, on a fresh Incus host:

1. **The repo is the truth.** Every kind tink creates plans honestly, a second plan says no changes, failures and drift are named, and removing a declaration removes the object it made (the MVP).
2. **Two on-ramps.** A published `docker run` line or compose file becomes a stack that applies, or is refused with a reason.
3. **Backup you can restore.** A copy to a second place exists for every volume that matters, a restore has been checked, and a failed copy or an overdue check reaches a person.
4. **Secrets live in the repo,** encrypted, and never reach output, including in files.
5. **Lifecycle.** An update, a graceful stop, a readiness wait and a dependent's restart are declared, not scripted by hand; an instance can be declared not running.
6. **A stable surface, and a rebuild.** The names and keys a person writes are settled, each change after that comes with a fix-up page, and an empty host plus the repo and one identity gives back the workloads.

Whether publishing comes back, as part of tink or as a tool of its own, is not decided.

## The architecture of the core

tink is one binary. Its size is in breadth, not in any one place, so what keeps it maintainable is boundaries and a rule for adding things.

### Three rings, with dependencies pointing inward only

```
  ring 2  capabilities        backup, the helper. Each: declaration, actor, checks
  ring 1  the converger       load, defaults, graph, plan, apply, export, run.   the product
  ring 0  adapters            incusapi, incusconf, remote, secrets.              no internal imports
```

**The rule that makes the rings real:** the converger knows about *kinds*, never about capabilities. Backup sits behind a seam (`backupext`), and `resolve/imports_test.go` fails if the converger imports a package that is not on its list **[code]**. `resolve` still imports `helper` for `kind: helper`; moving it out needs a kind extension point and waits for a second such kind.

### Three extension points, and no more

A person can hold three things in their head. Every capability must fit them, and a feature that needs a fourth is a sign it belongs somewhere else.

1. **A kind** (`project`, `instance`, `storage-volume`, ...): decode, validate, plan, apply, dependencies. The per-kind field table in `validate.go` is what a new kind has to keep in step **[code]**.
2. **A pass**: a function over the loaded resources that fills something into them (the stack's defaults, the stack's project, secrets, image names). Passes run in one fixed order, in one place (`internal/prepare`).
3. **A check**: a function that returns findings, with a severity, beside the resource they concern (`internal/finding`). A blocked finding stops that resource and its dependents; the rest proceed.

The capability pattern maps onto them: the **declaration** is a kind or a block on one; the **actor** is apply or the helper (on a timer); the **checks** are checks.

### The one pipeline

```
 stack files
        |  load, validate (strict)
        v
   defaults, secrets, image names     <- one function (prepare), used by plan AND apply
        |  graph into levels
        v
   plan (reads only)  ->  apply (level by level)  ->  read back
```

`tink plan explain` shows what each pass changed ([plan-explain.md](plan-explain.md)).

### Patterns that earn their place, and ones to limit

Keep and use more:
- **Incus is the database.** No state file, no second source of truth. What tink must remember lives under `user.tink.*` on the object it describes.
- **Two stamps and a record on every object tink makes** ([ownership.md](ownership.md)): they are what makes "is this tink's to change, or to remove" answerable.
- **Pure functions** for anything that computes (the backup policy arithmetic, the applied record, the dependency levels), tested without a server.
- **Fail closed, and say why.** A refused action names its reason; a finding has a fixed reason phrase.
- **Injected seams** so the risky parts can be tested without a server.
- **One owned prefix** (`user.tink.intent.`) for what tink wrote from the declaration, and one (`user.tink.outcome.`) for what ran.

Limit or retire:
- A process-global for the chosen remote (`incusapi`), which blocks two servers in one process.
- Plan changes as free text (`[]string`).
- A flat namespace for resource names while other places key by project and name.

### What "maintainable by one person" means, concretely

- **One page of architecture** (this one) that is true, plus one user page per built feature. A design note for an unbuilt feature lives in an issue; the one in the tree is the MVP design, because it is what is being built.
- **A demand gate.** A capability is built when a workload someone runs finds a gap in tink, and the workload's rerun is the exit test. [The corpus](../corpus/README.md) is where that is measured.
- **A freeze list** until the MVP is done: nothing that is under "Not in the MVP" above.
- **Few dependencies.** Adding one is a decision with a reason written down.
- **Removals are carried out.** No deprecation period and no migration code: a removal is a fix-up page in `docs/removals/` that says how to find what is affected, fix it and test the result, and a load error that names the page. Code written only to carry old shapes forward is the compounding cost this project cannot afford.

## Decided

2026-10-19:
- Design notes live in issues until the feature is built.
- Where a removal needs a stack changed, the repair is a page written for an agent, not code.

2026-10-25:
- Milestones are arcs toward 1.0, and issues carry one of the area labels `area:core`, `area:daemon` and `area:service`.

2026-12-23 (the MVP design):
- App publishing is removed from the MVP, and kept at a tag.
- An ordinary apply deletes what the stack no longer declares, after showing the list. Data is kept by default.
- The helper corrects drift from what the last apply recorded on each object; it holds no stack files and no secrets key.
- `kind: helper` keeps its name.
