# The corpus as stacks

Ten stacks made from the corpus pages. Each started as what `tink compose import` writes for the page's compose file; the lines marked
`# server:` were written by hand, because a compose file does not say them. They are fixtures: a test loads every one
(`internal/prepare/corpus_test.go`), and the live checks apply them to a disposable server.

```
tink plan corpus/stacks/blog.yaml          # what it would create
tink plan apply corpus/stacks/blog.yaml    # create it
curl -I http://127.0.0.1:8080/             # the app answers on its host port
tink plan corpus/stacks/blog.yaml          # no changes
```

## What is in it

| File | Apps | Host port (loopback only) | Notes |
|---|---|---|---|
| `blog.yaml` | WordPress, MySQL | 8080 | the model: its comments say what each hand-written line is for |
| `shop.yaml` | WordPress, MySQL | 8081 | the same compose file as `blog`: two instances called `db` on one server |
| `media.yaml` | Sonarr, qBittorrent | 8989, 8082 (and 6881 tcp and udp) | two compose files, one volume shared between them |
| `metrics.yaml` | Grafana | 3000 | a volume owned by the app's user (`initial.uid`) |
| `status.yaml` | Uptime Kuma | 3001 | |
| `vault.yaml` | Vaultwarden | 8000 | the one stack with a backup policy: snapshots, a copy, a verification |
| `home.yaml` | Home Assistant, Mosquitto, MariaDB, Node-RED, the Matter server, Piper, Whisper, openWakeWord | 8123, 1880 | eight apps on one bridge; a `kind: file` places the broker's configuration (`files/mosquitto.conf`) |
| `esphome.yaml` | ESPHome | 6052 | |
| `music.yaml` | Music Assistant | 8095 | |
| `radios.yaml` | Zigbee2MQTT, Z-Wave JS UI, the OpenThread border router | (8084, 8091) | needs a radio on the host: planned, never applied |

## What every stack says that a compose file does not

- **A project of its own** (`corpus-NAME`, with `features.profiles: "false"` so it uses the default project's profiles). Two stacks
  can then each have an instance called `db`.
- **A bridge of its own** (`kind: network`, `NAME0`) and each instance's NIC on it (`eth0` in `devices:`, which takes the place of
  the default profile's). The apps of a stack reach each other by name on it (`db`), and apps of different stacks do not reach
  each other.
- **An ACL on the bridge** (`kind: network-acl`, `NAME-acl`, no rules) with the bridge's default actions: `reject` for traffic
  into the stack's apps, and `reject` or `allow` for traffic out of them. `home`, `esphome` and `music` allow it, because their
  apps download things; the rest reject it. Incus lets DHCP and DNS to the bridge itself through whatever the ACL says, so
  names still resolve.
- **A host port on the loopback address**, as a `proxy` device. A proxy device is not traffic on the bridge, so the ACL does
  not stop it. Where two compose files ask for the same host port, the second stack has another (`shop`, `media`).
- **A backup answer** for every volume: `none` with a reason, except in `vault.yaml`.

**A host that passes bridged traffic through netfilter** (`br_netfilter` loaded with `net.bridge.bridge-nf-call-iptables=1`,
which Docker sets) applies the bridge's ACL to traffic between two apps on that bridge too, and the default `reject` then stops
WordPress from reaching its database (#196, measured on Incus 7.5.1; not measured again here, the lab's kernel has no
`br_netfilter`). The stacks let Incus pick the subnet, so they cannot name it in a rule. On such a host, give the bridge a subnet
(`ipv4.address: 198.51.100.1/24`) and add an ingress rule and an egress rule to the ACL that allow it (`source:` and
`destination: 198.51.100.0/24`).

`vault.yaml` copies to a second storage pool called `vm` on the same server; on a server without one, create it first
(`incus storage create vm dir`).

## What is not measured

- **Discovery by multicast** (mDNS, SSDP, Thread): Home Assistant, ESPHome, the Matter server and Music Assistant ask for host
  networking, which `tink compose import` refuses (`docs/docker-to-tink.md`) and which has no equivalent here. They run on their
  stack's bridge. Music Assistant's stream port (8097) has no host port, so players on a LAN cannot reach it.
- **`radios.yaml`**: Zigbee2MQTT and Z-Wave JS UI need a USB adapter and the border router a Thread radio. The stack is declared
  and `tink plan` accepts it; nothing about those apps running is claimed. Zigbee2MQTT's broker is in the `home` stack, on
  another bridge, which it could not reach: an app that talks to a broker goes in the broker's stack.
- **A name, TLS and sign-on in front of an app.** This version of tink does not set them up; each app answers on its host port.
