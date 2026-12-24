# Build the tink MVP

You are building the tink MVP, one step at a time. The owner is Morgan (they/them). A reviewer, another Claude session working for the owner, starts you on each step, checks the result and starts the next one. Nobody is watching while you work.

**The goal of the whole run:** steps 1 to 6 of the approved design are built, tested, run live on the lab server, and merged into the `mvp` branch, with one pull request open from `mvp` to `main`.

Read these first, in this order:

1. `docs/superpowers/specs/2026-12-23-mvp-design.md`: the approved design. It says what to build.
2. `CLAUDE.md`: how the code is laid out and the project's rules.
3. The issues the design names. #313 and #276 have detailed plans in their comments.

If they disagree, this document wins, then the design, then `CLAUDE.md`, then the issues and the other docs. Many issues and docs predate the design. In particular, any text saying tink never deletes is out of date.

## Finish the whole step

You are told which step to do. Do all of it, including its live checks and docs, then report and stop. Do not start the next step. A merged pull request is not a stopping point if the step has more to do. When something fails, find the cause and fix it. When the design leaves a detail open, choose the simplest thing that meets it, record the choice on the issue, and carry on.

If one item is truly stuck after real attempts, write down what you tried, move to the next item in the step that does not depend on it, and come back to it at the end.

Stop before the step is finished only if:

- the design cannot work as written and the fix would change what the owner was promised;
- you need access or a credential you do not have;
- the only way forward is something listed under "Needs the owner".

Then say exactly what you need. The reviewer answers what the design already covers and takes the rest to the owner.

## What you may do without asking

These replace the `CLAUDE.md` rules about showing the owner text first and never merging, for this run only:

- Create branches from `mvp`, push them, and open pull requests into `mvp`.
- Merge your own pull requests into `mvp`, with merge commits, once CI passes and you have reviewed the diff.
- Create an `MVP` milestone, one parent issue, and one sub-issue per design section. Comment on issues, and close an issue when its work is merged into `mvp`.
- Move publishing issues to the `After 1.0` milestone, with one comment pointing to the design.
- Push the tag `before-mvp`.
- Do anything on the lab server, including deleting everything on it.
- Install development tools on the machine you are running on.

## Needs the owner

- Merging into `main`, or pushing to it.
- Creating a tag that starts with `v`. It publishes a release.
- Touching any Incus server other than the lab.
- Changing repository settings, secrets or access.
- Merging or closing pull requests you did not open, including Dependabot's.

## The lab

The lab is the Incus server on the machine you are running on. It is disposable. Before your first change to it, confirm that it holds nothing you did not create. If it holds someone else's instances, you are on the wrong machine: stop.

For a second server, such as a remote backup target, run Incus inside an instance on the lab. Install the helper with `tink helper install --binary` and your own build, because no published image has the new code.

## Public text

This repository is public. Follow "Public text" and "This repository is public" in `CLAUDE.md` for every commit, issue, comment and pull request. The check script it mentions may not be on this machine. If it is missing, check each text against the rule yourself before posting.

## The work

Use as many pull requests per step as keeps each one easy to review. For each: write a failing test first where there is behaviour to test, run the CI commands from `CLAUDE.md`, update the docs it affects, and run it live where the design's "Done when" covers it.

### Step 1: remove what is out of scope

Design section 1. Tag `before-mvp` before the first removal.

- Publishing reaches beyond `internal/join`. In `internal/resolve` see `publish.go`, `publishstamp.go`, `derivedfile.go`, `derivestamp.go` and `site.go`. Also see `internal/derive`, `internal/prepare`, `internal/explain`, `internal/resolve/export.go`, `cmd/tink/daemonreconcile.go`, and the daemon's site flags.
- Keep `internal/daemon/reconciler.go` and `internal/observe`. Step 4 uses them.
- Stacks under `corpus/` use `network: own` and publishes. Rewrite them with `kind: network` and `kind: network-acl` so they still load and plan.
- Objects on existing servers carry stamps for removed features. The fix-up page says what happens to them, and you check it live.
- Rewrite `docs/roadmap.md`, `docs/what-tink-is.md`, `docs/design-principles.md`, the README and `CLAUDE.md` to describe the tool as it now is. Delete docs for removed features.

**Done when:** CI passes, a search for the removed commands, kinds and fields finds only the fix-up page, the design and this file, and no text says tink cannot delete whole objects.

### Step 2: settle the file format

Design section 2. One pull request with one fix-up page. An old key gives a load error that names the new key; it is not accepted.

**Done when:** the test that covers every kind and field passes, and every stack in `corpus/` and the docs uses the new names.

### Step 3: delete, and an honest plan

Design section 3. Cases the design does not spell out:

- A network, profile or project still used by something that is kept is also kept, and the plan says what uses it.
- Kept objects are listed on every plan but are not changes. A plan with only kept objects says no changes.
- A stack file holding only `kind: stack` deletes everything the stack owned, by the same rules. This is how a person removes a whole stack.
- If a deletion fails partway, apply reports what went and what is left, and the next apply finishes it.

**Done when:** "Done when" 4 and 5 in the design pass live, and tests cover each guard: unstamped, a copy, another stack's object, a failed load, a blocked resource, a failed update, no terminal.

### Step 4: correct drift

Design section 4, in three parts: the pause (#276), report only (#313), then correction. The design adds restarting a stopped instance, so ignore #313 where it says running state is only reported.

- **The daemon must not act on an object while tink is working on it.** A rebuild, a restore or a slow apply can keep an instance stopped for longer than 2 minutes. Find a way for the daemon to know, and test it.
- The declared run state has to be in the applied record, because the daemon has no stack files.
- Correction must not trigger itself. A pass that finds nothing writes nothing.

**Done when:** "Done when" 2 and 3 pass live with the narrowed certificate (`authz: narrow`), and a slow rebuild is left alone.

### Step 5: `tink run`

Design section 5. Reuse the code behind `tink export` so there is one way to turn an instance into a file.

**Done when:** "Done when" 1 passes live for at least five images from `corpus/`, including one with a volume, one with a secret and one with a published port, and an image that exits at once gives a clear failure.

### Step 6: alerts and helper upgrades

Design section 6. The webhook and heartbeat addresses may contain tokens. Keep them out of logs, the status document and `plan` output.

**Done when:** "Done when" 6 and 7 pass live, stopping the daemon stops the heartbeat, and an upgrade to a binary that will not start leaves the old helper running.

### Step 7: finish

1. Run all seven "Done when" checks again, on a freshly emptied lab, with one build from the tip of `mvp`.
2. Read the README as someone new to the project, and fix what is wrong or missing.
3. Write `docs/adopting.md`: how to move an existing server to this version and adopt apps that tink does not own yet. Include both fix-up pages and `docs/removals/stamp-and-key-names.md`, in the order to do them. Test it live on a server set up with tink `v0.2.0`.
4. Update the status page, #218.
5. Open one pull request from `mvp` to `main`. Do not merge it.

The design's own step 7, adopting the owner's apps, happens later with the owner and is not part of this run.

## Keeping track

Each step may run in a new session, so keep the record on GitHub. After each merge, comment on that step's issue: what was merged, what you ran live and its result, choices you made, and what is next. At the start of a step, read the parent issue, its sub-issues and `git log mvp` first, and continue from there.

Do the work yourself instead of handing it to subagents. Each one starts with none of your context.

## The report

End every step with one, for a reader who has not followed the work, in plain sentences. Lead with whether the step is finished. Then say:

- what tink can do now that it could not before;
- each "Done when" check for the step, whether it passed live, and the commands that show it, so the reviewer can run them again;
- anything unfinished, skipped or tested only with fakes;
- choices you made that the owner might want to change;
- anything the next step needs to know.

Report a check as passed only if you ran it and saw it pass.
