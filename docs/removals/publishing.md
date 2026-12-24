# Removed: app publishing, sites, the derive stage, `network: own`, `tink join`, `tink identity` and `tink deploy`

**For an agent (or a person) who has a server or stack files that used any of them.** tink no longer gives an app a name, a proxy route or a sign-on rule, and no longer works anything out from "publishes". This page says what was removed, how to recognise stack files and a server that used it, what happens to what is already on the server, and how to write the same thing out by hand. There is no migration code, on purpose: do the steps below, check each one, and do not write code to carry the old shape forward.

**Status: run once on a disposable server (lab L-2026-12-24, Incus 7.8).** The server was built with the `before-mvp` build: a proxy, a DNS helper and a sign-on helper in one stack with three derived files, six app stacks with `network: own` and seven publishes between them, and a helper started with `--reconcile-derived`. Every step below was then done with the build that has the removal. The first plan of each rewritten stack showed the stamp removals and nothing else, the apply restarted no instance (the process id of all thirteen was the same before and after), the second plan showed no changes, and the 32 checks of the old fixture (each name answers, a visitor with no session is sent to sign-on, a signed-in one gets the app, an app is not reachable except through the proxy) passed afterwards as before. What the run corrected is in the text.

Read the whole page before changing anything. Ask the owner before acting on a server that is in use. The last commit that has all of this is tagged `before-mvp`; its `docs/join.md`, `docs/network.md` and `docs/helper.md` describe the removed behaviour in full.

## What was removed

| Removed | What it was | What to write instead |
|---|---|---|
| `kind: publish` (with `offer:`, `allow:`) | gave an app's offer a name in the site's zone, for some groups | nothing; the proxy's route, the sign-on rule and the DNS record are yours to write, in plain `kind: file` documents |
| `site:` on `kind: stack` | which platform a stack belonged to | remove the line |
| `network: own`, `network_pool:`, `network_prefix:`, `egress:` on `kind: stack` | a bridge, its ACL, a NIC for each instance and static addresses, worked out by tink | a `kind: network`, a `kind: network-acl` and a NIC in each instance's `devices:`, written out ([below](#a-stack-with-network-own)) |
| `derive:`, `adopt_existing:`, `allow_empty:` on `kind: file` | a region of a file (routes, sign-on rules, DNS records, the mesh view) that tink filled in | a plain `kind: file` with the content written out ([below](#a-file-with-derive)) |
| `derive_ingress:` on `kind: network-acl` | ingress rules worked out from the publishes | the rules under `ingress:` ([below](#an-acl-with-derive_ingress)) |
| `tink join`, `tink join apply dns` | printed, and for DNS wrote, what the publishes implied | nothing |
| `tink identity` | projected people and groups onto the sign-on helper and the mesh | manage them in those tools |
| `tink deploy`, `configs/` | built a platform (proxy, DNS, sign-on) from templates | the instances it built stay; declare them in a stack like any other instance |
| `tink daemon run --reconcile-dns`, `--reconcile-derived`, `--reconcile-site`, `--reconcile-resync`; the same two flags of `tink daemon authz` | the daemon kept the derived files in step | remove the flags ([below](#a-helper-started-with-the-reconcile-flags)) |
| the config keys `user.tink.role`, `user.tink.leg.*`, `user.tink.offer.*`, `user.tink.dns.zone` | what a helper or an app said about itself, read by the join | nothing reads them; keep them as labels or remove them |

**Nothing on the server stops when tink is upgraded.** Every instance, bridge, ACL and file stays as it is and keeps working: the proxy keeps its routes, the sign-on helper its rules, the DNS helper its records. They stop being *updated*: a new app gets no route, and a removed app keeps its route until you delete the line. The containers that ran a proxy, DNS or sign-on are ordinary instances now, and their files are ordinary files.

**What does stop is tink reading the old stack files.** A file with any removed kind or field is a load error that names the line and this page, so nothing is planned or applied from it until it is rewritten:

```
resource "blog" (line 4): network: own is no longer read: `network: own` went with app publishing: declare the bridge as a kind: network, its rules as a kind: network-acl, and give each instance a NIC on it (see docs/removals/publishing.md)
```

## Find what is affected

In the stack files:

```sh
grep -nE '^(kind: publish|site:|network: own|network_pool:|network_prefix:|egress: (none|open)|derive:|derive_ingress:|adopt_existing:|allow_empty:)' *.yaml
grep -nE 'user\.tink\.(role|leg\.|offer\.|dns\.zone)' *.yaml
```

On the server:

```sh
# instances that carry a stamp of a removed feature (a publish, a derived file, a site), in any project
incus list --all-projects -f json | jq -r '
  .[] | . as $i | [.config | keys[] | select(test("^user\\.tink\\.intent\\.(publish\\.|derive\\.|site$)"))]
      | select(length > 0) | "\($i.project)/\($i.name)\t\(join(" "))"'

# network ACLs that derived their ingress rules (per project that has its own networks; usually only default)
incus network acl list -f json | jq -r '.[] | select(.config["user.tink.intent.derive.ingress"]) | .name'

# bridges and ACLs that `network: own` made: named tink-STACK and tink-STACK-in, stamped with their stack
incus network list -f json | jq -r '.[] | select(.name | startswith("tink-")) | "\(.name)\t\(.config["user.tink.intent.stack"])\t\(.config["ipv4.address"])"'

# the keys nothing reads any more
incus list --all-projects -f json | jq -r '
  .[] | . as $i | [.config | keys[] | select(test("^user\\.tink\\.(role$|leg\\.|offer\\.|dns\\.zone$)"))]
      | select(length > 0) | "\($i.project)/\($i.name)\t\(join(" "))"'

# a helper started with flags that no longer exist
incus config get HELPER oci.entrypoint --project HELPER_PROJECT   # look for --reconcile-dns, --reconcile-derived, --reconcile-site, --reconcile-resync
```

If the stack files have none of the fields and the server commands print nothing, nothing here applies.

## What happens to the stamps

The removed features recorded themselves on the objects, under the prefix tink owns:

| Key | On | Was |
|---|---|---|
| `user.tink.intent.publish.NAME` | an instance | a publish of that instance |
| `user.tink.intent.derive.FILE` | an instance | a derived file on that instance |
| `user.tink.intent.site` | an instance | the site of its stack |
| `user.tink.intent.derive.ingress` | a network ACL | that its ingress rules were derived |

Nothing reads them, and they do no harm where they are. **The next `tink plan apply` of the stack that declares the object removes them**, because a key under `user.tink.intent.` that the stack no longer derives is a planned removal. `plan` shows each one first, and it is the only change the rewrite should cause:

```
instance/wordpress: would update
      config.user.tink.intent.publish.blog: "{\"allow\":[\"family\"],\"offer\":\"web\"}" -> (unset)
      config.user.tink.intent.site: "herd" -> (unset)
```

Removing them does not restart the instance. An object that no stack declares keeps its stamps; remove them by hand if you want it clean (`incus config unset INSTANCE user.tink.intent.publish.NAME --project PROJECT`).

The owner stamp and the resource stamp (`user.tink.intent.stack`, `user.tink.intent.resource`) and the applied record (`user.tink.intent.applied`) are not part of this: they stay, and they are what makes the bridge and the ACL below the stack's own.

## Rewrite the stack files

Work on one stack at a time. The goal for each is that **`tink plan` of the rewritten file shows the stamp removals above and nothing else**: no `would create` for something that exists, no change to a bridge, an ACL, an address or a file. If it shows more, the file does not yet say what the server has; fix the file, not the server.

### A stack with `network: own`

tink made, and stamped as the stack's:

- a bridge called `tink-` and up to ten characters of the stack's name (a longer name was cut to five characters and a short hash);
- an ACL called after the bridge with `-in`, attached to it;
- a NIC `eth0` on that bridge for each instance that named no network, with a static `ipv4.address` for each instance that had an offer.

They all still exist. Write them into the stack as they are, reading the values from the server. Copy the `description:` of the bridge and of the ACL too, and each rule with every field it has (its `description:` included): a field left out is a change in the plan.

```sh
incus network show tink-blog           # config: for the kind: network
incus network acl show tink-blog-in    # ingress: and egress: for the kind: network-acl
incus config device show wordpress --project PROJECT    # the NIC, with its address
```

```yaml
kind: stack
name: blog
project: herd-blog              # network:, egress: and site: removed
---
kind: network-acl
name: tink-blog-in
description: only the ingress helper may reach the blog stack's apps
ingress:                        # the rules as `incus network acl show` prints them
  - {action: allow, state: enabled, source: 198.51.100.3/32, protocol: tcp, destination_port: "80", description: ingress helper publishes blog}
egress: []
---
kind: network
name: tink-blog
description: the blog stack's bridge
config:                         # every key `incus network show` prints that does not start user.tink. or volatile., and no other
  ipv4.address: 198.51.100.129/27
  ipv4.dhcp.ranges: 198.51.100.138-198.51.100.158
  ipv4.nat: "true"
  ipv6.address: none
  security.acls: tink-blog-in
  security.acls.default.egress.action: reject      # what `egress: none` wrote; `egress: open` wrote allow
---
kind: instance
name: wordpress
# ...as before, without the user.tink.offer.* keys if you do not want them...
devices:
  eth0: {type: nic, name: eth0, network: tink-blog, ipv4.address: 198.51.100.130}    # as `incus config device show` prints it
```

Keep the names. A bridge or an ACL under a new name is a new object, and the old one stays on the server beside it.

**Do not leave them out.** They carry the stack's stamps, and tink deletes what a stack no longer declares after asking ([ownership.md](../ownership.md#removing-what-is-no-longer-declared)), so `plan` lists a bridge and an ACL that the stack stopped declaring. Something still in use is kept and the plan says what uses it, but the list should be empty after this rewrite, and an ACL that is still attached is the only thing between the stack's apps and the rest of the server.

### A file with `derive:`

The file in the instance holds what tink last wrote between the `# BEGIN tink derive` and `# END tink derive` lines (the mesh view is the whole file), and the rest is what the stack's `content:` said. Read it from the server and make it the file's content (where the document says `source_path:`, pull it over the file that names):

```sh
incus file pull INSTANCE/etc/caddy/apps.caddy - --project PROJECT    # the path is the file document's path:
```

```yaml
kind: file
name: ingress-routes
instance: ingress
path: /etc/caddy/apps.caddy
restart: true
content: |
  # the proxy's routes, written by hand from here on
  blog.home.example.org {
  	reverse_proxy http://198.51.100.130:80
  }
```

Remove `derive:`, `adopt_existing:` and `allow_empty:`. The two marker lines are comments to the program that reads the file and can stay or go; if you change anything, including them, `plan` shows the file as `would update` and `restart: true` restarts the instance on apply. To have `plan` say no changes, keep the content byte for byte, markers included.

From here on, a new app is one more block in that file, one more rule in the sign-on helper's file and one more record in the DNS helper's file, each written by you.

### An ACL with `derive_ingress:`

Remove the line and write the rules the ACL has now under `ingress:`, as `incus network acl show NAME` prints them. From here on, admitting a new source is a rule you add.

### `kind: publish`, `site:` and the fact keys

Remove every `kind: publish` document and the `site:` line. The keys `user.tink.role`, `user.tink.leg.*`, `user.tink.offer.*` and `user.tink.dns.zone` in an instance's `config:` are ordinary `user.*` keys now: leave them as labels, or remove them from the file, in which case `plan` shows their removal from the instance (they are in the record of what tink applied).

### Check, then apply

```sh
tink plan STACK.yaml          # only the stamp removals; no create, no other change
tink plan apply STACK.yaml
tink plan STACK.yaml          # no changes
```

Then check that what the stack serves still answers the way it did before (the app through the proxy, a name through the DNS helper).

## A helper started with the reconcile flags

`tink daemon run` no longer has `--reconcile-dns`, `--reconcile-derived`, `--reconcile-site` or `--reconcile-resync`. A helper whose entrypoint names one keeps running the build it has; after an upgrade to a build without them the daemon exits at once with `unknown flag`, the instance stops, and nothing runs the copies. Before upgrading such a helper, remove the flags from its entrypoint:

```sh
incus config get HELPER oci.entrypoint --project HELPER_PROJECT
incus config set HELPER oci.entrypoint="tink daemon run --jobs /var/lib/tink/jobs" --project HELPER_PROJECT    # what it was, without the flags
incus restart HELPER --project HELPER_PROJECT
tink helper upgrade           # to this build (--binary FILE for a build of your own, which must be static: CGO_ENABLED=0)
tink helper status            # healthy, and its states list no dns or derived entries
```

If the helper was upgraded first, it is stopped: `tink helper upgrade` said the helper had not published a status document, and `incus console HELPER --project HELPER_PROJECT --show-log` ends with `unknown flag: --reconcile-derived`. Set the entrypoint as above, then run `tink helper upgrade` again rather than starting the instance by hand: the upgrade that did not finish left the helper draining (it would start, and take no work), and a second upgrade clears that.

A daemon certificate that was narrowed with `tink daemon authz apply --reconcile-dns` or `--reconcile-derived` holds rights it no longer needs (reading instances, writing files on the helpers, restarting them). Apply the rules again without the flags, or with `authz: narrow` on the stack's `kind: helper`, and `plan` shows the rules that go.

## A host built with `tink deploy`

It keeps what deploy built: the instances, their volumes and the files in them. tink has no template for them any more (`configs/` is in the `before-mvp` tag if you want the originals). To manage one with tink, write a stack for it as for any instance (`tink export INSTANCE` writes a first version), with its configuration files as plain `kind: file` documents. `deploy.env` and the host-owned files under `configs/` are not read by anything.

## What is not carried over

- The join's checks (an app on DHCP behind the proxy, a name published twice, a route to an app whose ACL does not admit the proxy) are gone with it: nothing tells you a hand-written route points at nothing.
- `tink export` no longer writes `kind: publish` documents or notes about derived files.
- The helper's status document no longer has a `site` on its entries, and no `dns` or `derived-file` entries.
