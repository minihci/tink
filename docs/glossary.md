# Glossary: tink's words, and where they come from

**Status: a draft for discussion.** It records the words tink uses today and the rules for choosing new ones. Rows marked *proposed* are not built.

## The principle

tink fills gaps; it does not replace what it builds on. It gives a home lab or a small self-hosted setup the pieces that are usually assembled by hand (a reviewable plan, backups that are verified, secrets, a workload that is kept the way it was declared) at close to no cost. Incus stays the engine and its documentation stays the reference. A `docker run` line or a Compose file is a reasonable place to start ([docker-to-tink.md](docker-to-tink.md)), and each opinion tink adds is something you turn on: a field you do not declare changes nothing.

## Choosing words

1. **An Incus object or key keeps Incus's exact word and spelling.** The `config:` and `devices:` blocks from `incus ... edit` paste in unchanged, and Incus's reference documents tink's `config:` and `devices:` too.
2. **A concept Incus lacks gets tink's own word, checked first** against Incus's vocabulary and against what Compose and Kubernetes users already mean by it (see [collisions](#collisions)).
3. **Everything tink writes on an Incus object goes under `user.tink.*`**, so it cannot collide with Incus's own keys, and under `user.tink.intent.` or `user.tink.outcome.` ([key classes](#key-classes)).
4. **A field may differ from Incus's shape only where it mirrors the command people type.** `image:` as one string and `vm: true` pass that test; the mapping is documented where it is used.

## Words taken from Incus

| Word | In tink | Incus | Compose |
|---|---|---|---|
| instance | `kind: instance`: a container, an OCI application container or a VM | the same | roughly a *service* |
| project | an Incus project; a stack can name its default once | namespace for instances, profiles, volumes and images | **means the whole application** (a collision, see below) |
| profile | `kind: profile` | reusable config and devices | **means an optional group of services** (a collision) |
| storage-volume | `kind: storage-volume`; `-v name:/path` in `tink run` | a volume in a storage pool | *volume* |
| network | `kind: network`: a managed bridge, server-global, so never in a project | managed network (bridge, OVN, ...) | *network* |
| network-acl | `kind: network-acl`: a named list of firewall rules, with Incus's rule fields, attached by `security.acls` on a network or a NIC. Server-global like a network ([docs](network-acl.md)) | network ACL | none |
| image | `kind: image`, and `image:` on an instance | image or OCI image | *image* |
| remote | `--remote NAME`, and `remote:` on a backup target | a named server in the client config | none |
| trust token | used to enrol the helper | a single-use token that adds a client certificate | none |
| `config`, `devices`, `profiles`, `description` | passed through unchanged | the same | none |
| `depends_on` | an ordering edge, only to a resource in the same stack | none | `depends_on` |

## tink's own words

| Word | Meaning | Built |
|---|---|---|
| stack | the documents applied together; a `kind: stack` document names it and may give a default project and `defaults:` ([docs](stack-defaults.md)). Incus has no word for it; Compose calls the same unit a *project* | yes |
| resource, kind | one document in a stack, and its type | yes |
| plan, apply | `tink plan` shows what would change; `tink plan apply` does it | yes |
| BLOCKED | a plan result for something tink refuses to touch, with the reason | yes |
| disruption guard | a change that could interrupt running instances is blocked unless the resource says `disruptive: true`. Attaching or changing an ACL (`security.acls*` on a network) is not counted | yes (networks) |
| extras | things on the server that the stack does not declare and that are not this stack's own; reported and left alone | yes |
| no longer declared | an object that carries both stamps of a stack and that none of the files given declares. `plan` lists it and `plan apply` deletes it after asking ([docs](ownership.md#removing-what-is-no-longer-declared)) | yes |
| kept | no longer declared, and not deleted: it holds data (a storage volume, a virtual machine; `--delete-data` deletes it) something that stays still uses it, or Incus never deletes it (a project's `default` profile, the project `default`). Listed on every plan, never a change | yes |
| helper | the container Incus keeps running for tink: it runs `tink daemon run` (the backup scheduler, the job executor, and the comparison that keeps what stacks own as applied) under a certificate of its own. Incus starts it at boot, so tink writes no init scripts. There is one, and the word means nothing else ([helper.md](helper.md)) | yes |
| backup target, copy, restore point | where copies go, a copy made there, a verified copy you can restore from | yes |
| secret | `${secret:NAME}` in an instance's `environment.*`, encrypted with an age identity | yes |
| `kind: exec` | run a command in an instance, guarded by a `check` so it is idempotent | yes |
| `kind: file` | a file placed in an instance | yes |
| `kind: incus` | the escape hatch: arguments for the local `incus` command | yes |
| stamp | a `user.tink.*` key tink writes on an object to remember something (which stack made an object, what it was made for, when a copy was made) | yes |
| owner | the stack named in an object's `user.tink.intent.stack` stamp, written when tink creates the object (a stack with no `kind: stack` name has none). A record of who made it, not a lock ([ownership.md](ownership.md)) | yes |
| resource stamp | `user.tink.intent.resource`, written beside the owner stamp: the object's own address (`instance/PROJECT/NAME`, `storage-volume/PROJECT/POOL/NAME`, `project/NAME`, `network/NAME`, ...; an empty project or pool is `default`), which says what the object was made for. "Resource" here is the **Incus object's address**, not a document in a stack. Built by `ownership.Address`; the same string names the object in status, logs and notifications ([ownership.md](ownership.md#the-resource-stamp-and-the-five-states)) | yes |
| the five states | what `ownership.Classify` answers for an object, from its stamps and its real address: *unstamped* (no owner stamp), *elsewhere* (another stack's), *here* (this stack's and its own address), *copy* (this stack's and another object's address: `incus copy` keeps every `user.*` key) and *unbound* (this stack's and no resource stamp yet). A reader acts only on *here* | yes |
| stamp dimension | the part of a plan that says whose an object is and whether its stamps are its own. It is never a change line, an action or an exit status; `plan` prints it as grouped lines ("N objects carry stamps made for another resource (copies?)", "N objects have no resource stamp yet"). An ordinary `plan apply` writes a missing resource stamp on an object this stack owns, restarting nothing | yes |
| adopt | claim a declared object that exists and has no stamp, or is a copy, for this stack and this address, with `tink plan apply --adopt` or `ownership: adopt-on-apply`. It writes the two stamps in one stamp-only update and restarts nothing; an object another stack stamped is left alone. (`kind: helper` also says "adopt", for "accept and leave alone"; this one writes.) | yes |
| `update` | the policy for when a pinned image's digest moves: update, or report | yes |
| state | what the daemon found about one thing it keeps or watches, one of `converged`, `drifted`, `blocked`, `skipped`, `failing`, with a fixed reason and a `since`: a volume it will not copy, a copy that is failing, an object that differs from what was applied. The status document carries them in one list, `states` ([helper.md](helper.md#the-states-list)); `internal/observe` is the one type for them and the one clock for their `since`. | yes |
| `state:` | on an instance: `running` (the default) or `stopped`. How it is declared to run, which `plan apply` makes true and the daemon keeps true for `running` ([drift.md](drift.md#declared-stopped-state)). Not the daemon's word *state* above | yes |
| drift, drifted | an object a stack owns differs from the record of what was applied to it. `drifted` is the state while the daemon is waiting out the two minutes, is paused, or was told to leave the object; what it cannot put back is `blocked`, and what it tried and failed is `failing` ([drift.md](drift.md)). *Image drift* is something else: an instance's image moved ([image-updates.md](image-updates.md)) | yes |
| put back, correct | what the daemon does about drift: it writes what the record says over what differs, and starts a stopped instance that is declared running. It never deletes, stops or creates | yes |
| grace period | the two minutes a difference must have lasted before the daemon puts it back, counted from when it first saw the difference as it is now | yes |
| pause | `tink daemon pause --for 1h`: the daemon puts nothing back until the pause ends, by itself, after at most 24 hours. It still reports and still copies ([drift.md](drift.md#pausing)) | yes |
| `heal:` | `heal: none:` with a reason on a resource: the daemon reports drift on it and does not put it back ([drift.md](drift.md#opting-out-heal)) | yes |
| working mark | `user.tink.outcome.working` on an object tink is working on (a new instance before its first start, an instance being rebuilt): the daemon leaves it alone until the mark is removed or ends, an hour after it was written ([drift.md](drift.md#while-tink-itself-is-working-on-an-instance)) | yes |
| event | one thing the daemon did, from a fixed set of words (`healed`: something was put back the way it was applied; `restarted`: a stopped instance that is declared running was started again), with what it was done to and when (`at`), and no content. The status document keeps the most recent 20 in `events` ([helper.md](helper.md#the-events-list)) | yes |
| health | how well the helper is, judged from outside: `healthy` (exit 0), `degraded` (exit 1: it is running and heard from, but something it keeps is blocked or failing, a volume is skipped, a copy is failing, or the last job failed) or `down` (exit 2: stopped, silent for more than 2.5 heartbeats, or its certificate is not trusted). It is what the findings add up to: a warning degrades, an error is down. The part that needs only the status document is `JudgeStatus` ([helper.md](helper.md#health-what-the-document-says)) | yes |
| alert | one message the daemon posts to the helper's webhook: what is newly wrong (a state that is `failing` or `blocked`, or a volume that is not copied) and what is right again. One message for one look, a standing problem said once ([alerts.md](alerts.md)) | yes |
| heartbeat address | an address the daemon asks for every few minutes while it runs and can write its status, so that a service on the other end notices when it stops. Not the status document's `heartbeat`, which is how often the document is written ([alerts.md](alerts.md#the-heartbeat)) | yes |
| `kind: helper` | the helper declared in a stack: adopted when present (plan reports its health and flags a missing remote, changes nothing), installed when absent ([helper.md](helper.md#declaring-it-in-a-stack)) | yes |

## Time words

One meaning for each word, so a reader of a stamp, a status document or a job file never has to ask which "time" is meant. These are tink's own keys and fields; Incus's and other tools' words (`created_at`, `expires_at`) are mirrored exactly where tink reads or writes them.

| Word | Meaning | Example |
|---|---|---|
| `<past-participle>-at` | An instant: the most recent time that thing happened. The verb is named once, in the key | `created-at`, `started-at`, `finished-at`, `failed-at`, `copied-at`, `verified-at`, `written-at` |
| `at` (alone) | An instant inside an *event* record, where an `event` field beside it names the verb: `{"event": "healed", "at": "..."}` says what `healed-at` says. It is never a key of its own, and never a stamp's last part | the status document's events (`healed`, `restarted`) |
| `<present-participle>-since` | When the current state began, in a flat stamp where the state has to be named | `failing-since` |
| `since` | When the state a record describes began. It appears only on a state (a record with a `state`), never as the time of a last attempt | a state's record (a volume that is skipped); a failing copy's onset |
| `until` | A future end: a pause, an expiry. Reserved; nothing writes it yet | |
| duration | A Go duration string (`10m0s`, `36h0m0s`), written as Go's `Duration.String` gives it and read with `time.ParseDuration`. Never a bare number of seconds | `heartbeat: "10m0s"` |
| calendar cadence | `daily`, `weekly`, `monthly`, and a policy's `every`. These are keywords and not durations, because a month is not a fixed length of time | `verify: weekly` |

A bare `at`, `time` or `tick` is not a key, and not the last part of one, outside an event record; `cmd/tink/timenaming_test.go` fails if one appears in a time-typed JSON field or a stamp key.

**Every stored or exchanged instant is RFC 3339, in UTC, to whole seconds** (`2026-11-01T09:30:00Z`), produced and read by one package (`internal/instant`), whose JSON type `instant.Time` writes the same way and leaves out a zero value. Human output never prints a raw timestamp in prose: it shows local time with the zone's name (`2026-11-01 10:30 CET`) or a relative age (`7m ago`).

## Key classes

Every key tink reads or writes under `user.tink.` is one of two kinds, and the kind is the prefix, so nothing needs a table. `ownership.ClassOf` (`internal/ownership`, which imports nothing of tink's) answers it, and every consumer asks it.

| Class | Prefix | Written by | Examples |
|---|---|---|---|
| intent | `user.tink.intent.` | tink, from the declaration, by `plan apply` | `intent.stack` (the owner), `intent.resource` (the address it was made for), `intent.backup.policy`, `intent.applied` (what was applied to the object: [ownership.md](ownership.md#the-applied-record)) |
| outcome | `user.tink.outcome.` | whatever ran an operation | `outcome.backup.copy.<target>.copied-at`, `outcome.backup.verified-at`, `outcome.exec.<id>.trigger-hash`, `outcome.helper` (the marker), `outcome.helper.status`, `outcome.helper.pause` (when the daemon's pause ends), `outcome.working` (tink is working on this object, until when), `outcome.run.command` |

Any other `user.*` key, under `user.tink.` or not, is a person's: tink reads nothing from it and treats it as it treats every key it does not know.

What each consumer does with the class:

- **Extras** (`plan`'s "not in the stack" line) are the same for every kind: an undeclared key of a person's is reported; intent and outcomes never are.
- **`tink export`** keeps a person's keys and drops intent and outcomes.
- **Validation** refuses an intent or outcome key in `config:` or `properties:` of every kind.
- **tink's own volume copies** (a restore point, a restored volume, a verification's scratch volume) drop the outcomes, the copy policy and the applied record, and keep the owner and resource stamps, so a copy reads as a copy.
- **Removal:** tink owns the whole `user.tink.intent.` prefix on an instance and a network ACL: an intent key the stack no longer derives is a planned removal, which is how the stamps of a removed feature leave an object ([removals/publishing.md](removals/publishing.md#what-happens-to-the-stamps)). The owner, resource and applied keys are never derived into a config and never taken back. Outside the prefix, only what the applied record lists is removed: a config key or a device that this stack applied before and no longer declares, on an object whose resource stamp matches; anything added by hand stays ([the applied record](ownership.md#the-applied-record)).

`cmd/tink/keynamespace_test.go` fails if tink's source writes a `user.tink.*` literal that is neither, so a new key cannot be added without choosing its class. The old names, and how to fix a host that has them, are on [the removal page](removals/stamp-and-key-names.md).

## JSON keys

A key that tink defines in a JSON document it writes or prints (the status document, the `--json` output of `tink helper status`, a job's request and status, a backup run's summary) is lower case, and **a hyphen joins the words of one key**: `written-at`, `last-job`, `exit-code`. It is never an underscore, so one document does not mix two spellings and a reader never has to remember which key uses which. In `jq` a hyphenated key is read with brackets (`.["last-job"]`).

A key that belongs to **another tool's format** is mirrored exactly, as Incus's words are: `access_token` in a container registry's token response (`internal/imageconfig`) keeps its underscore, because tink reads a document it did not write. `cmd/tink/timenaming_test.go` fails if a struct field of tink's own source has a JSON key with an underscore, and lists that one by name with the format it comes from; another has to be added to that list on purpose.

The keys of the stack file (YAML a person writes) have a rule of their own: **a key is one word**, lower case (`from`, `update`, `snapshot`, `disruptive`, `expect`, `wait`). `depends_on` is the one exception, because Compose spells it that way. `internal/resolve/format_test.go` holds the whole list and fails on a key with an underscore, and on a key that is added, renamed or removed without the list changing; six keys were renamed to fit in 0.3 ([removals/file-format.md](removals/file-format.md)).

## Collisions

| Word | The clash | What to do |
|---|---|---|
| helper | ordinary English, and other tools use it for other things (Docker's credential helpers, Helm's helper templates) | in tink it is one thing: the container that runs `tink daemon run` |
| ingress, egress | elsewhere a reverse proxy is often called "the ingress" (the Kubernetes sense). In Incus network ACLs `ingress` and `egress` are directions of traffic, from the NIC's point of view | tink uses Incus's meaning only ([network-acl.md](network-acl.md)); a reverse proxy is "the proxy" |
| publish | Docker's `--publish` (and `tink run -p`) forwards a host port to a container | say "forward a port"; tink has no other publishing |
| project | Compose's project is tink's stack; Incus's project is Incus's | use *stack* for the tink unit (already the case) and never *project* for it |
| profile | Compose profiles are optional service groups; Incus profiles are reusable config | tink follows Incus; mention Compose's meaning where Compose users arrive |
| volume | Compose's *volume* is tink's `storage-volume` | the kind is spelled `storage-volume`, as in Incus |
