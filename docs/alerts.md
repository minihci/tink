# Alerts and the heartbeat

**Status: built; unit-tested against fakes, and run live on Incus 7.8 with a narrowed helper certificate and a second Incus server as the backup
target (L-2026-12-24).** What was run live is in [Run live](#run-live), and what was not is under it.

The helper's daemon tells somebody in two ways.

- **A message to a webhook** when something it keeps goes wrong, and one when that is right again.
- **A request to a heartbeat address** every few minutes, for as long as it runs and can write its status. A service that expects the request and
  tells you when it stops coming is how a helper that is down gets noticed. The webhook cannot say that: a daemon that has stopped sends nothing.

Set both. Neither is set by default, and `tink helper status` says so (`alerts: none set`).

```
tink helper alerts set --webhook https://ntfy.example.org/my-topic --heartbeat https://hc.example.org/ping/0123
tink helper alerts test
```

## What a message is about

One rule decides, and it is the rule that makes `tink helper status` say **degraded** because of a state ([helper.md](helper.md#the-states-list)):

| A message is sent when | |
|---|---|
| a copy has failed since its last success | `failing: backup/VOLUME -> TARGET` |
| a volume with a copy policy is not copied (a policy the helper cannot read, a pool it cannot list) | `skipped: backup/VOLUME` |
| a declared object differs and the daemon cannot put it back, or an instance does not start ([drift.md](drift.md)) | `blocked:` or `failing: declared/KIND/...` |
| the daemon gives up starting an instance it had said it was trying to start (after five attempts) | `1 given up`, and `failing: declared/instance/...` with the reason that says so |
| any of those is right again | `recovered: ...` |

An object that only **differs** (`drifted`: the daemon is waiting out its two minutes, is paused, was told to report only, or the resource says
`heal: none`) is not a message. Neither is a failed job by itself, a helper that is draining, or a helper that is down: the first two show in
`tink helper status`, and the last is what the heartbeat is for.

A message is a few lines of text:

```
tink on homelab: 1 new problem, 1 recovered
blocked: declared/instance/default/parked: it runs and is declared stopped; the next apply stops it
recovered: backup/notes-data -> nas
```

- It holds the name you gave the server, each thing's address, its state and the reason the status document gives. It never holds a setting's
  value, an error text from Incus or the content of anything.
- Everything that changed in one look (ten seconds) is **one** message.
- A problem that stands is said once. A reason that changes, or `blocked` that becomes `failing`, is not a new problem.
- One change of reason is said, once: the daemon's last word. When an instance does not start, the first message says `the daemon tries again`.
  After five attempts it stops trying, and a second message says so, so that nobody waits for a start that will not come:

  ```
  tink on homelab: 1 given up
  failing: declared/instance/default/web: it did not start or did not stay up in five attempts; the daemon gave up
  ```

  An instance that is first seen when the daemon has already given up is one message, the new problem.
- With `--format text` (the default) the message is the body of a `POST`, as `text/plain`, which is what ntfy and similar services take. With
  `--format json` the body is `{"text": "..."}`, which the incoming webhooks of chat services take.

## The heartbeat

The daemon asks for the heartbeat address (`GET`) every `--every` (5 minutes by default, 1 minute at least), right after it has written its
status document. So a request means two things: the daemon runs, and it could reach the server's API. It stops when the helper is stopped, the
host is off, the helper's network is cut, or its certificate no longer lets it write its status. Tell the service on the other end to expect a
request at that interval, with some grace.

## Setting it

```
tink helper alerts set   [--webhook URL] [--heartbeat URL] [--format text|json] [--every 5m] [--name NAME]
tink helper alerts show
tink helper alerts clear [--webhook] [--heartbeat]
tink helper alerts test
```

- **`set`** writes what is given and keeps what is not. `--name` is what a message calls the server (default: the server's own name). The helper
  must be able to reach both addresses **from its own network**.
- **`show`** says which addresses are set, the format and the interval. It does not print the addresses.
- **`clear`** removes both, or the one named. Messages that were waiting for a webhook that is removed are dropped.
- **`test`** runs inside the helper, because that is where the daemon sends from. It posts one message that says it is a test, asks for the
  heartbeat address once, and fails with the reason when either did not work.

Nothing is restarted: the daemon reads the file at every look.

### The addresses are secrets

A webhook or heartbeat address usually contains a token, and whoever holds it can post as your server or keep a dead helper looking alive. So:

- They are kept in **one file in the helper**, `tink-alerts.json` beside its Incus client configuration, on the helper's config volume, readable by
  root only. An upgrade keeps it. Nothing else holds them: not the stack file, not a config key, not the status document.
- They are **never printed or logged**. `show` says "set". The daemon's log says a message was sent, or why one could not be (`it answered HTTP
  404`, `its name does not resolve`, `the connection was refused`, `it did not answer in time`, `its certificate was not accepted`, `it could not
  be reached`): one of a few fixed phrases, because the HTTP client's own error quotes the whole address. `plan` prints nothing about them.
- An address given with `--webhook` or `--heartbeat` is in your shell's history and, for a moment, in the process list. `$TINK_ALERT_WEBHOOK` and
  `$TINK_ALERT_HEARTBEAT` are read when the flag is not given.
- Anyone who can read files in the helper's instance (an Incus administrator of the host) can read the file.

## When a message cannot be delivered

The daemon keeps a message it could not deliver (the 20 most recent) and tries again every minute, the oldest first. Its log says so once when
delivery starts failing and once when it works again. While a message waits, or the heartbeat address does not answer, or the file cannot be
used, the helper is **degraded** with the reason `alerts are not getting out`, so `tink helper status --check` and `plan` show it:

```
degraded: tink-helper/helper: an alert could not be delivered (1 waiting; the daemon tries again every minute): see `tink helper alerts show` and `tink helper alerts test`
```

The status document says only this much about alerts (`alerts`: `webhook` and `heartbeat` as true or left out, `undelivered`, `reason`).

**A restart.** The daemon keeps what it has said in memory, and starts from its own stored status document: what was a problem there is taken as
said, so a restart or an upgrade does not send every standing problem again, and its recovery is still sent. Messages that were waiting when the
daemon stopped are lost with it; the document says one was waiting, so the daemon that starts takes nothing as said and sends what still stands
(twice is better than never). A recovery that was waiting is not sent. A daemon that starts counts an instance's start attempts from the
beginning ([drift.md](drift.md)), so when it gives up again, that is said again.

## What it does not do

- It does not say that the helper is **down**. Use the heartbeat, or poll `tink helper status --check` from another machine.
- It does not send a message for every failed attempt, or repeat a standing problem every day.
- It has one webhook, with no retry policy, routing or templates. Point it at a service that has those.
- A daemon run without a status document (`tink daemon run` with no `--status-volume`) sends nothing: the states it would read are the document's.

## Run live

On Incus 7.8, with the helper installed from a local build (`tink helper install --binary`, `authz: narrow`), a second Incus server in an instance as
the backup target (`location: other-host`), and a small HTTP receiver for both addresses (L-2026-12-24):

| What was done | What happened |
|---|---|
| `tink helper alerts set` (addresses from the environment), `show`, `test` | the file was written for root only; `show` printed no address; the receiver got the test message and one request |
| the backup target was stopped | the next scheduled copy failed, and `1 new problem / failing: backup/notes-data -> nas` arrived 91 seconds after the stop |
| the target was started again | the next copy succeeded and `1 recovered` arrived |
| the receiver answered HTTP 500 while the recovery was due | the message was kept, the helper was `degraded` (`alerts are not getting out`, `1 waiting`), and the message arrived within a minute of the receiver answering again |
| the helper was restarted while the copy was failing | no second message; the recovery arrived later |
| an instance declared `state: stopped` was started by hand | `blocked: declared/instance/default/parked` arrived 11 seconds later, in the same message as a copy's recovery; `recovered` arrived after it was stopped |
| an instance could not start (another program held the host port of its proxy device) | `1 new problem / failing: declared/instance/default/NAME: it did not start or did not stay up; the daemon tries again` when the first start failed, and seven and a half minutes later, once, `1 given up / failing: ... in five attempts; the daemon gave up`. Started by hand with the port free: `1 recovered` |
| the helper's instance was stopped for over three minutes | no request reached the heartbeat address until it was started again |
| the daemon's log, the status document and `tink plan` were searched for the two addresses and their tokens | none found |

**Not run live:** `--format json` against a real chat service, an address that does not resolve or times out (unit-tested), more than one message
waiting, and a real notification or heartbeat service (the receiver was a local one).
