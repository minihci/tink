# Design principles: the patterns that shaped tink

**Status: a synthesis, 2026-10-17, cut down on 2026-12-24 to the patterns that are left after app publishing was removed. It describes patterns already in the repository; it is not a decision record.** It was written by reading the code and the design notes, and each pattern below says where it is built and where it is written down. Claims are marked **[code]** (read in this repository), **[docs]**, **[lab]** (seen on a real host) or **[proposed]** (not built). The words it uses are in [the glossary](glossary.md).

It exists so that a new design can be tested against the old ones. For any proposal, ask each pattern's question (the last line of each section) before building.

## 1. Incus is the control plane, and tink holds no state

**The pattern.** tink has no state file, no daemon API of its own and no client/server split; it diffs live Incus state. What it must remember it writes on the object it concerns, under `user.tink.*`, so the state stays with the thing it describes.

**Evidence.** Built: `CLAUDE.md` forbids a state file or a separate daemon binary; the volume's backup policy and verification stamps live on the volume (`internal/backupmeta`); ownership is `user.tink.intent.stack` on every object tink creates, with `user.tink.intent.resource` (its own address) beside it so a copy can be told from the original, and `user.tink.intent.applied` records what was applied to it ([ownership.md](ownership.md)); the helper's status document lives on a volume it points at (`internal/helper`); `cmd/tink/keynamespace_test.go` fails the build if tink writes a `user.` key outside its namespace. Written: [what-tink-is.md](what-tink-is.md#the-loop), the `internal/daemon` package comment.

**The question to ask.** Does this add state tink must keep somewhere else? If something must be remembered, is it written on the object it concerns, under the prefix of its class, and removed when it is stale?

## 2. Plan, then apply; and what is not tink's is left alone

**The pattern.** You declare a stack, `plan` compares it with what Incus reports (pure reads), and `plan apply` converges, level by level with ties broken the same way every run. A plan says what would change, what is blocked and why, and what looks wrong. It never acts on something that could interrupt running work without being told to. What tink changes or takes away is what it can show is its own: an object that carries the stack's two stamps, and on it the settings the applied record says tink put there. Anything else on the server is reported and left.

**Evidence.** Built: `internal/resolve` (`plan.go` reads, `apply_run.go` converges, `graph.go` orders); dependencies come from name matching plus an explicit `depends_on`, deliberately not an expression language (`dependson.go`); a `BLOCKED` result for what tink refuses to touch; the disruption guard on networks (`allow_disruption`, `network.go`); what the server has that the stack does not say (`extras.go`, [plan-extras.md](plan-extras.md)); the stamps and the applied record ([ownership.md](ownership.md)); image drift and `on_image_change: report | ignore | rebuild` (`imagedrift.go`, [image-updates.md](image-updates.md)); idempotent `kind: exec` guarded by a `check`; files placed before an instance's first start ([first-start-files-design.md](first-start-files-design.md)). Designed, not built: removing a whole object the stack no longer declares ([the MVP design](superpowers/specs/2026-12-23-mvp-design.md), section 3).

**The question to ask.** Can `plan` show this before it happens? What does it do when the live state disagrees: report, block, or act, and who chose? If it removes something, how does it know the thing is tink's?

## 3. Incus's own vocabulary is the intermediate form

**The pattern.** "Resolving" was never one problem but two: *translation* of a foreign vocabulary, and *convergence* of a description already in Incus's words. Translators sit at the edge (`tink run` turns a `docker run` line into Incus primitives; a Compose or Kubernetes translator would too); convergence happens once, in Incus's vocabulary. An Incus object or key keeps Incus's exact word, so `config:` and `devices:` blocks paste in unchanged. A concept Incus lacks gets tink's own word, checked first against Incus, Compose and Kubernetes.

**Evidence.** Written: [resolver-architecture.md](resolver-architecture.md#two-problems-not-one), [the glossary's rules for choosing words](glossary.md#choosing-words) and its table of collisions (project, profile, ingress, publish, volume), `internal/dockerrun/DESIGN.md` (the flag mapping and its non-goals), [docker-to-tink.md](docker-to-tink.md). Built: `internal/dockerrun` and `internal/instance`, `tink export` (the reverse direction, [export.md](export.md)).

**The question to ask.** Is this in Incus's words? If it needs a word of its own, was it checked for collisions, and is it a deliberate step away from the rule?

## 4. A capability is a declaration, an actor and checks

**The pattern.** The pieces tink has share one shape: something declared, something that acts on it, and checks that say when it is wrong. The actor is `apply`, or the **helper**: a container Incus keeps running for tink, the only thing of tink's that runs unattended and the only one with a certificate. What the helper may do alone is bounded by what is recorded on the objects: it runs the copies a volume's policy asks for, and it holds no stack files and no secrets key.

**Evidence.** Written: [what-tink-is.md](what-tink-is.md#one-pattern-a-capability) (the capability table), [helper.md](helper.md#what-the-helper-is-for). Built: the helper (`internal/helper`, `internal/daemon`, `internal/jobs`), `kind: helper`, the backup scheduler, the reconcile loop (`internal/daemon/reconciler.go`) and its one result type (`internal/observe`).

**The question to ask.** What is declared, what acts, and what says when it is wrong? If the helper acts, what on the object tells it to, and what stops it?

## 5. Opinion as code

**The pattern.** An opinion has four parts: a **default** stated once with its reason; a **check** that notices departure; a **reasoned opt-out** (a field that holds the reason, not a flag that silences); and **machinery that makes following it cheap**. Opinions warn, they do not block, except where proceeding loses data. Where there is a real alternative it names it and says when to deviate.

**Evidence.** Built, in full for backups: `backup:` on a volume, 3-2-1 and `location`, the policy written on the volume, the scheduler, `verify` (`internal/backupmeta`, `internal/volbackup`, `internal/backuprun`, `internal/resolve/policy.go` and `volumebackup.go`); the opt-out is `backup: none: <reason>`. Written: [volume-backup.md](volume-backup.md).

**The question to ask.** What is the default and why, what notices a departure, and does the opt-out carry its reason?

## 6. Least privilege, and refuse rather than guess

**The pattern.** What always runs should hold the least it can. tink avoids primitives that reach root (a proxy device to the Incus socket, an edit right on the helper's own instance), runs restore checks in a restricted project with no network, encrypts secrets and never prints them, and when it cannot be sure it refuses and says how to fix it.

**Evidence.** Built: `--api-via network` and the status volume (`internal/helper`); `backup verify --check-project` (`internal/volbackup`); the rules for the helper's certificate, generated from what it does (`internal/authz`, `tink daemon authz`); secrets as `${secret:NAME}` only in `environment.*`, age-encrypted, redacted from output (`internal/secrets`, `internal/resolve/secretrefs.go`, `maskconfig_test.go`, `cmd/tink/redact_test.go`); a `tink run` that publishes a port with no network refuses ([oci-network.md](oci-network.md)); a missing project says how to create it. Written: [helper.md](helper.md), [secrets.md](secrets.md), [secrets-design.md](secrets-design.md). Measured **[lab]**: a certificate restricted to a project is not a boundary unless the routing keeps it on Incus's own check, and a project-restricted certificate reads that project's stamps with plain `can_view`, while the server config needs `can_view_sensitive`.

**The question to ask.** What is the most powerful thing this can now do? Is there a narrower way, and what does it do when it is unsure?

## 7. Adoption and reversibility

**The pattern.** tink works on an Incus that has never heard of it, manages only what it is told to, and leaves the rest alone. You can come in from a hand-built host and go back out: `tink export` writes live objects as a stack (and checks the result with `plan`), `tink run` is a quick start you distill, and an existing helper is adopted in place and changed by nothing. A stack is proved read-only first: `plan` against a live server until it says no changes.

**Evidence.** Built: `internal/resolve/export.go` ([export.md](export.md)), `internal/dockerrun`, `internal/instance`, `kind: helper` adoption (`helperkind.go`), `--remote` for planning a server from elsewhere ([remote.md](remote.md)). Written: [docker-to-tink.md](docker-to-tink.md), the exploration notes ([explore-uptime-kuma.md](explore-uptime-kuma.md)).

**The question to ask.** Can this be adopted from what exists, and can it be left again? Does `plan` say "no changes" against a host that already matches?

## 8. Evidence discipline

**The pattern.** Claims are tagged by how they were checked. Alternatives were tried for real before building (Terraform and `incus-apply` are written up as tried). Features are checked live on a disposable host, and the docs say what was and was not run; they are updated in the same change as the code, and a "not yet run" claim is flipped when it stops being true.

**Evidence.** Written: the tags in the headers of [what-tink-is.md](what-tink-is.md) and every design note; [resolver-architecture.md](resolver-architecture.md#terraform-tried-for-real); the per-command "Status" notes in the README; `CLAUDE.md` ("docs travel with code"); the live-validation notes recorded in [helper.md](helper.md) and [volume-backup.md](volume-backup.md).

**The question to ask.** How do we know? Was it seen on a real host, or read, or hoped, and does the doc say which?

## 9. Testability and shape

**The pattern.** Capabilities are plain importable packages under a thin CLI, so a UI or API could reuse them. Logic is pure where it can be and tested with injected fakes (no Incus server needed). The server a command acts on is chosen once per process and there is no ambient default, so a forgotten remote cannot send a stack to the wrong place.

**Evidence.** Built: `cmd/tink` (arguments only) over `internal/*`; `internal/incusapi`; `CLAUDE.md` ("Tests need no Incus server"); `--remote` and `$TINK_REMOTE` applied once in `main.go` and refused by commands that only make sense on the host ([remote.md](remote.md)).

**The question to ask.** Can this be tested without a real server, and what stops it acting on the wrong one?

## How to use this page

For a new design, write one line per pattern: *holds*, *strains* (and where), or *not applicable*. The strains are the design work.
