# `kind: network`: a managed bridge in the stack

**Status: built, unit-tested against a fake Incus server, and run live once.** On the lab host (Incus 7.5.1, 2026-10-12) it created a bridge together with the three
instances on it, the next `plan` said `no changes` on every resource, the disruption guard blocked a change to that bridge and named its three instances, and
`plan` read the host's own `incusbr0` (21 instances) as `no changes` with `auto` addresses and its LAN bridge `br0` as BLOCKED. Apply of an *update* to a bridge,
and `disruptive: true`, have only the fake-server tests. Claims are marked **[code]**, **[docs]** (upstream Incus documentation), **[verified]** or **[hypothesis]**.

## What it is for

An instance's NIC can say `network: svclab0`, but until now a stack could not say what `svclab0` *is*. The bridge a project's services talk over was hand-made host
state, so rebuilding a host from the YAML and the volume backups lost it, silently, and `plan` could not tell that a NIC named a bridge that was not there.
`kind: network` declares the bridge in the same file as the instances that use it:

```yaml
kind: network
name: svclab0
description: the smarthome services talk to each other on this bridge
config:
  ipv4.address: 203.0.113.1/24
  ipv4.nat: "true"
  ipv6.address: none
---
kind: instance
name: mosquitto
image: docker-oci:eclipse-mosquitto:2@sha256:...
devices:
  eth0: {type: nic, network: svclab0}   # waits for the network above; no address needed, DHCP and the bridge's own DNS give `mosquitto.incus`
```

Incus runs a DNS server per managed bridge and records an instance's name only on the bridge its NIC is on **[docs]**, so a bridge of its own gives the project its
own `<name>.incus` namespace.

## Fields

| Field | Meaning |
|---|---|
| `name` | The network's name, which is also its bridge interface name: at most 15 characters, letters, digits, `_`, `.`, `-` |
| `config` | The Incus network config (`ipv4.address`, `ipv4.nat`, `ipv6.address`, `dns.domain`, `raw.dnsmasq`, ...). Only the keys you list are compared and written |
| `description` | The network's description |
| `disruptive` | `true` lets apply change the config of a bridge that instances are using (see below). Default `false` |

A `project:` is a load error: networks are server-global unless a project has `features.networks`, which needs OVN, and tink does not manage OVN **[docs]**. There is no `type:`; this kind manages bridges.

## What `plan` and `plan apply` do

- **Missing:** `would create`; apply creates a managed bridge with the declared config. If you declare `ipv4.address: auto` (or `ipv6.address: auto`) Incus picks the subnet.
- **Named by a NIC and nowhere:** an instance or a profile with a NIC on a network that the stack does not declare and the server does not have is `BLOCKED` in the plan, with the device and the network named. Declare the network (`kind: network`) or create it first. If the server cannot be asked, it is a warning and the apply finds out.
- **Present and equal:** `no changes`. Keys Incus added itself (`volatile.*`, the concrete subnet it picked) are never drift; the comparison is one-directional, as for profiles.
- **`auto` addresses:** Incus stores the address it picked, not the word `auto`. So a declared `auto` is satisfied by any real address and is never written over one, because writing it would ask Incus to pick a new subnet and move every instance on the bridge. If the network has no address (or `none`) a declared `auto` is a change.
- **Present and different, nothing on it:** `would update`; apply merges the declared keys into the live config.
- **Present and different, instances on it:** `BLOCKED`, naming the instances, and nothing is written. Changing a bridge's address, NAT or DNS can interrupt every instance on it **[hypothesis: which keys; the guard treats every config change alike to stay safe]**. `disruptive: true` on the resource turns the block into an update with an `affects N instance(s): ...` warning. A description-only change is harmless and is never blocked. The ACL keys (`security.acls` and `security.acls.default.*`) are the exception: attaching or changing an ACL is a live firewall change and is not counted, see [`network-acl.md`](network-acl.md). This is the network version of `update: report`: the default is to say, not to do.
- **A key you stop declaring:** one that tink applied before is removed from the bridge, under the same guard as any other change ([the applied record](ownership.md#the-applied-record)); a key that was set by hand stays, and is listed as not in the stack.

## What it refuses to touch

| Found | Result |
|---|---|
| a network Incus does not manage (the host's own LAN bridge, a physical NIC) | `BLOCKED`. tink never creates over or changes it. Name a different network |
| a managed network that is not a bridge (OVN, macvlan, ...) | `BLOCKED` |
| a network whose status is not `Created` | `BLOCKED` |
| the server answering 403, a 5xx or dropping the connection | an error, never read as "the network is absent" |

## Ordering

A NIC's `network:` (on an instance or on a profile) is an ordering edge **when the network is in the stack**: the bridge is created before the profile or instance that names it. A NIC naming a network the stack does not declare (`incusbr0`) stays lenient, because it may exist on the server already, the same as a profile or a volume source. The same holds for an ACL named in a bridge's `security.acls`: the ACL is created first ([`network-acl.md`](network-acl.md)).

## A bridge of the stack's own

A stack that wants its apps on a bridge of their own, with nothing else on the server reaching them, writes three things: the bridge, an ACL attached to it, and each instance's NIC on it.

```yaml
kind: network-acl
name: blog-acl
ingress: []                   # no rule: nothing outside the bridge opens a connection to the apps
egress: []
---
kind: network
name: blog0
config:
  ipv4.address: auto          # Incus picks the subnet
  ipv4.nat: "true"
  ipv6.address: none
  security.acls: blog-acl
  security.acls.default.ingress.action: reject
  security.acls.default.egress.action: reject      # allow, for apps that call out
---
kind: instance
name: wordpress
image: docker.io/library/wordpress
devices:
  eth0: {type: nic, name: eth0, network: blog0}    # takes the place of the default profile's eth0
  web: {type: proxy, listen: "tcp:127.0.0.1:8080", connect: "tcp:127.0.0.1:80"}
```

- **The apps of the stack reach each other by name** (`db`, or `db.incus`): Incus answers DNS and DHCP on the bridge whatever the ACL says.
- **The host port is not traffic on the bridge.** A `proxy` device without `nat` forwards from the host into the instance directly, so the ACL does not stop it ([public-exposure.md](public-exposure.md)).
- **`security.acls.default.egress.action: allow` is Incus's own meaning of allow**, not a promise of internet access: traffic goes where the host routes it and the destinations accept it. It depends on NAT on the bridge, the host's forwarding and firewall, and the upstream network, none of which tink guarantees. With `reject`, a name still resolves and the connection is then refused, which looks like a broken app.
- **A host that passes bridged traffic through netfilter** (`br_netfilter` loaded with `net.bridge.bridge-nf-call-iptables=1`, which Docker sets) applies the ACL to traffic between two apps on the bridge as well (#196, measured on Incus 7.5.1). There, give the bridge a subnet you choose and allow it in an ingress rule and an egress rule.
- **A host firewall that does not trust unknown interfaces** needs a rule for the bridge, or its instances get no DHCP or DNS. tink does not change the host's firewall.

**Run live** (L-2026-12-24, Incus 7.8): [corpus/stacks/blog.yaml](../corpus/stacks/blog.yaml) is this shape with a database beside it. Applied from nothing, WordPress reached `db` by name and answered on its host port, an outbound connection from it was refused, and a second plan said no changes. The other stacks in that directory are the same shape.

An earlier version could make the bridge, the ACL and the addresses itself. That was removed: [removals/publishing.md](removals/publishing.md#a-stack-with-network-own) says how to write out what it made.

## Adopting a bridge you already have

Declare it with the keys you care about and run `plan`: it should say `no changes`, and if it does not it shows exactly which declared key differs, before anything is written. Declare few keys at first, and leave `raw.dnsmasq` and the like out until you want tink to own them. A bridge with instances on it is protected by the disruption guard even if a later edit changes a key.

## Not in this kind

Forwards, zones and peers (proposed in #139), `tink export` of networks, and OVN. ACLs are their own kind: [`kind: network-acl`](network-acl.md) declares the rules, and a bridge attaches them with `security.acls` in the `config:` above. Two things the design note raises are left open on purpose: whether `export` should learn networks by default or only by name, and whether a typo in an `ipv4.address` should be caught at load. Today a malformed value is rejected by Incus at apply.
