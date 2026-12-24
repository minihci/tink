# A host port into an instance: proxy devices, with and without NAT

**Status: describes what is built, 2026-10-17; the parts about app publishing were removed on 2026-12-24.** The two plan-time checks are built; a network-forward kind is not, and is proposed in #139. Claims are marked **[lab]** (measured on a real host, Incus 7.5.1, 2026-10-17), **[code]** (read in this repository), **[docs]** or **[proposed]**.

## The question

An instance is on a private bridge. Something has to carry a port from one of the host's addresses into it: a web port on the loopback address for a test, or ports 80 and 443 on a server's one public address for a reverse proxy. In Incus that is a `proxy` device on the instance, and it has two modes that behave differently.

## What Incus gives, as measured [lab]

An instance device `{type: proxy, nat: "true", listen: "tcp:<host-ip>:443", connect: "tcp:<instance-ip>:443"}` on a NIC with a static address:

| Behaviour | Seen |
|---|---|
| The rule Incus writes | `ip daddr <host-ip> tcp dport 443 dnat to <instance-ip>:443`, in `prerouting` and in `output`, one chain per device. Scoped by destination address, and the `output` chain also serves the host talking to its own address. |
| The client address the instance sees | The real one. The default userspace proxy (no `nat`) shows `127.0.0.1`. A reverse proxy that decides by client address needs the real one, so it needs `nat`. |
| A wildcard `listen` (`0.0.0.0`) with `nat` | Accepted; the rule matches `fib daddr type local`, so only traffic addressed to the host's own addresses, not forwarded traffic. |
| A port range in `listen`, one `connect` port | Accepted. |
| `connect` that is not an IP address (a name, with `nat`) | Refused by Incus when the device is added: `Not an IP address "localhost"`. |
| `nat` on an instance whose NIC has no static address | The instance is created, then **cannot start**: `Connect IP "…" must be one of the instance's static IPv4 addresses`. |
| Two instances with the same `listen` address and port | **Accepted without a word.** Both run, both rules exist, and the one that matches first answers; the other never sees traffic. |

Without `nat`, the device is a small userspace forwarder: it needs no static address, `connect` is usually `tcp:127.0.0.1:PORT` inside the instance, and it is not traffic on the bridge, so a network ACL on the bridge does not apply to it. This is what `tink run -p` and the importer write.

## What tink does

A stack's devices are passed through, so `type: proxy` and `nat: "true"` are ordinary keys. A stack with an OCI container, a static address and two NAT proxies planned, applied and re-planned as `no changes`; changing a `listen` port on the running instance showed as `device.http.listen: "…" -> "…"` and applied live, with no restart **[lab]**.

What Incus does not say, `plan` does, as two warnings (`internal/resolve/proxydev.go`), in the manner of the OCI NIC warning ([oci-network.md](oci-network.md)). They speak about the stack whether or not the instance exists yet.

- **A NAT proxy must connect to a static address of the instance.** For each proxy device with `nat` on and bound on the host, the `connect` host must be an IP address (Incus refuses anything else) and must be one of the `ipv4.address` / `ipv6.address` values (a CIDR counts, with its prefix ignored) of the NIC devices the instance gets from its own devices and from the profiles the stack declares. Profiles the stack does not declare cannot be seen; the warning says which were not consulted.
- **Two host-side listeners must not overlap, within a stack.** Compared across all instances of the stack, whatever their project, because a listener is host-global: same protocol, addresses equal or one a wildcard of the same family, and port sets (single ports, comma lists and ranges) that intersect. Each instance involved is told which other instance and device it clashes with. It cannot see other stacks, and says so. Devices bound inside the instance (`bind: container`) listen in the instance and are left out.

Run against a real server on 2026-10-17 **[lab]**, as a read-only `plan`: a correct stack (a static address, a NAT proxy that connects to it) was silent; the same stack with the NIC's address removed got the static-address warning; two instances listening on `tcp:203.0.113.10:443` and `tcp:0.0.0.0:443` each got a note naming the other. Nothing was applied.

**Not built:** `kind: network-forward`, as a declarative alternative to a proxy device with `nat`. Parked (#139) until a workload needs it.

## Cautions

- **A device-edit right is host reach.** A NAT proxy lets whoever can edit the instance expose host ports. Only an identity that is trusted with that should hold an edit right on an instance ([helper.md](helper.md)).
- **Rules outside Incus are invisible to tink.** A redirect in the host's own firewall that sits in front of Incus's rules can take the traffic first; scoping it is a host change tink cannot see or make.
- **A restricted project** refuses proxy devices unless it allows them.
