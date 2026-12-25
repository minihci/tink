# tink MVP: design

**Status: approved by the owner, 2026-12-23.** Nothing here is built yet. Items marked **(decided)** were decided by the owner in so many words; the rest was proposed and approved with the document. This replaces "What 1.0 means" in `docs/roadmap.md` as the next target. 1.0 comes later, built on top of this.

## Intent

tink is a convergence tool for Incus. A person declares a workload in a file; tink makes Incus match it, keeps it matching, and removes what the file no longer names. The MVP is for its owner's own servers first.

It is finished when the owner's everyday apps are declared in tink files, adopted, and correct their own drift.

## Goals

1. `tink run` is a solid on-ramp that ends in a tink file. **(decided)**
2. The file format is stable for everything the MVP covers. Later work may add to it. **(decided)**
3. A declared workload has its drift corrected automatically. **(decided)**
4. tink deletes what a stack no longer declares, and keeps data by default. **(decided)**

## Not in the MVP

- **App publishing (decided).** No names, proxy routes, sign-on rules or mesh records. The code is removed from `main` and kept at a git tag.
- **1.0 work:** secrets as files, graceful stop, readiness and dependent restarts, a rebuild-from-empty-host lab, a restic engine, the mesh, `tink init`, more Compose coverage.

## Anti-goals

- tink destroys data because a line was removed from a file.
- The daemon fights a person who is working by hand.
- The old "tink never deletes" rule survives in a doc, comment or issue and is followed again.

## Approaches considered

**Drift correction**

| Way | Gains | Costs |
|---|---|---|
| **A. The daemon restores what the last apply recorded on each object (picked)** | builds on the applied record that exists; the daemon holds no files and no secrets key | cannot recreate a deleted instance or restore a changed file |
| B. The daemon keeps a copy of the stack and re-runs apply | covers everything | needs the secrets key, create and delete rights, and stored state |
| C. The daemon pulls from git | the repo is the truth | all of B, plus git access; a bad push reaches the server unattended |

A is picked because most of its groundwork is merged. B or C can come after the MVP.

**Deletion**

| Way | Gains | Costs |
|---|---|---|
| **A. An ordinary apply deletes, after showing the list (picked)** | the file is the truth; one command | a wrong file list could delete too much, so it needs guards |
| B. A separate prune step with a token | harder to do by accident | leftovers pile up, and it carries on the old rule |

**Publishing:** freeze it, move it to its own tool, or remove it. The owner chose removal from the MVP.

## 1. Remove what is out of scope

- Remove `tink join`, `tink identity`, `tink deploy`, and `internal/{join,identity,mesh,bootstrap}`.
- Remove `kind: publish`, `site:`, `derive:`, `derive_ingress`, `adopt_existing`, `allow_empty`, their stamps, and the daemon's DNS and derived-file reconcilers. Keep the reconcile loop itself: drift correction uses it.
- Remove `network: own` with `network_pool`, `network_prefix` and `egress`. It exists to admit only the proxy and to give addresses to published apps. `kind: network` and `kind: network-acl` stay and do the same job written out.
- Remove `configs/`, except anything the helper image build uses.
- Tag the last commit that has all of this `before-mvp`.
- Write one fix-up page in `docs/removals/`. Containers that ran a proxy, DNS or sign-on stay as ordinary instances, and their files become plain `kind: file`.
- Remove every statement of the "never deletes" rule from docs, comments, output text and CLAUDE.md.

## 2. Settle the file format

After the removals, seven underscore keys are left:

| Today | MVP | Why |
|---|---|---|
| `depends_on` | keep | Compose spells it this way |
| `source_path` | `from` | one word, reads naturally on a file |
| `on_image_change` | `update` | its values stay `report`, `ignore`, `rebuild` |
| `snapshot_volumes` | `snapshot` | one word |
| `allow_disruption` | `disruptive` | one word |
| `check_output` | `expect` | says what it does |
| `agent_timeout` | `wait` | how long to wait for a VM's agent |

- `tink import` becomes `tink compose import`.
- `kind: helper` keeps its name. With the role helpers gone, "helper" means one thing, so the planned rename is not needed.
- All of this lands as one change with one fix-up page.
- A test loads one example of every kind and field, so a later rename cannot happen by accident.

## 3. Delete

- An object is deleted only if both its stamps match this stack and this object, and the stack no longer declares it. Unstamped objects, copies and other stacks' objects are never deleted.
- `plan` lists deletions in their own group. `apply` shows that list and asks yes or no. `--yes` answers for scripts; without a terminal and without `--yes`, nothing is deleted and the exit status says so.
- **Data is kept by default (decided).** Storage volumes and VMs are left alone and listed as "kept, holds data". `--delete-data` deletes them too, after its own list.
- A container's root disk goes with the container. The list says so when the container has no volume attached.
- Nothing is deleted if any file failed to load, anything is blocked, or any create or update failed.
- **Split stacks:** a stack is the set of files given. The confirmation names the files that were read, so a missing one shows.
- Order: instances, profiles, networks, ACLs, then a project if it is empty.
- The daemon never deletes a workload.

`plan` must also be honest enough to script: a distinct exit status when something is blocked (#296), a missing network blocks (#146), and apply prints progress as it goes (#318).

## 4. Correct drift

As decided in #313, with one addition.

- The daemon compares each owned object with its applied record. It restores live-updatable settings, devices, profile lists and firewall rules, after the drift has lasted 2 minutes.
- Settings that need a restart are restored only while the instance is stopped. Otherwise they are reported.
- A resource opts out with `heal: {none: <reason>}`.
- `tink daemon pause --for 1h` stops all correction for a while and ends by itself (#276).
- **Addition: a stopped instance that is declared running is started again.** After five failed starts the daemon gives up and reports it.
- For that, an instance can be declared stopped: `state: stopped` (#145). The default is `running`.
- `plan` shows what the daemon last corrected and what it could not.
- **Limits, stated in the docs:** a deleted instance and a changed file are fixed by the next `apply`, not by the daemon.
- The daemon's certificate gains edit on owned objects. In Incus that right includes delete. A test checks that the correction code makes no delete call.

## 5. `tink run`

- `tink run` creates the instance and writes `NAME.yaml` in the current directory, stamped and recorded as a stack of its own. `tink plan NAME.yaml` then says no changes, and the daemon corrects it like any other.
- It refuses to overwrite an existing file. `--no-file` and `--rm` skip the file.
- The file never contains a value whose name looks secret. It gets `${secret:NAME}`, and the output gives the command that stores the value.
- An image that starts and exits at once is reported as failed, with the last lines of its log (#247).
- `tink export` works out the image when the registry remote is a mirror (#267).

## 6. Backups and alerts

- Backups stay as they are. No new engines.
- The daemon sends one message to a webhook when a copy fails, when it cannot correct drift, and when either recovers. It also pings a heartbeat address, so silence is noticed (#135).
- A helper upgrade that cannot start leaves the old one running (#192, #193).

## Order of work

1. Scope removals and the old rule (1)
2. File format (2)
3. Deletion and an honest plan (3)
4. Drift correction: pause, report, then correct (4)
5. `tink run` (5)
6. Alerts and helper upgrades (6)
7. Adopt the owner's apps, with the owner present

## Done when

Each is run live on a disposable Incus server:

1. `tink run` an image, then `plan` its file: no changes.
2. Change a CPU limit by hand: it is back within 3 minutes. Do it while paused: it stays.
3. Stop the instance: it starts again. Declare it stopped: it stays stopped.
4. Remove an app with a volume from its file and apply: the container goes, and the volume stays and is listed.
5. Apply with one of a stack's two files: the list shows what would go, and answering no deletes nothing.
6. Break a backup target: a message arrives.
7. Restore a volume from a copy and check its contents.

The last test is on the owner's own servers, by the owner: every everyday app is in a tink file, adopted, `plan` says no changes, and test 2 passes on one of them.

Version: `v0.3.0`.

## Left to the builder

Package layout, function names, how the shared write path is factored, message wording, test structure, and the order of pull requests within a step.
