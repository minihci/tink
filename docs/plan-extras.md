# What `plan` says about things the stack does not declare

`plan` compares what a stack **declares** with what exists. It has always been one-directional on purpose: a live instance carries plenty of keys tink
did not set (Incus's `volatile.*`, the image's own settings), and none of them is drift. The cost is that a device or config key added by hand, or left
behind when it was deleted from the YAML, was never mentioned, and "no changes" quietly meant only "what you declared matches".

For an instance that already exists, `plan` adds one line under it:

```
  instance/ha-restore-b: would update
      device.eth0.ipv4.address: "203.0.113.232" -> (unset)
      not in the stack (left alone): device.config (disk), config.boot.autorestart, config.limits.cpu, config.limits.memory
note: 1 instance carries devices, config keys or profiles that the stack does not declare (the "not in the stack" lines above).
      plan changes nothing because of it and apply never removes them; declare them to manage them, or ignore the line. See docs/plan-extras.md.
```

For a profile, a storage volume, a network and a project that already exists, the same line lists its config keys (and a profile's devices) that the
stack does not declare:

```
  profile/web: no changes
      not in the stack (left alone): config.limits.cpu, device.scratch (disk)
```

## What it means

The line lists what is **on the object and not in the stack**: for an instance its own devices, the names of its config keys, and profiles; for the other kinds the names of its config keys, and a profile's devices. Nothing is changed or
removed because of it: not by `plan`, not by `plan apply`, and the exit status does not change. Config **values are never printed**, only key names.
It is information for someone asking "is this instance exactly what my YAML says?". Declare a thing to manage it, or leave it and ignore the line.

This is about what is **on** an object the stack declares. A whole object that the stack made and no longer declares is another matter: `plan` lists it and `plan apply` deletes it after asking ([ownership.md](ownership.md#removing-what-is-no-longer-declared)).

## What is not counted

The instance is first reduced to what a person set, the same way `tink export` does it, so these are never listed:

- Incus's own keys (`volatile.*`) and the image's (`image.*`).
- `oci.*` and `environment.*` keys whose value is what the image itself says. This needs a look at the image in its registry, as `plan` already does for
  image drift.
- `environment.TERM` and `environment.HOME` when Incus wrote them (the home directory of the user the process runs as).
- Devices a **profile** supplies (only the instance's own devices count).
- Every key tink wrote itself: **intent** under `user.tink.intent.` (the ownership stamps and the applied record, [ownership.md](ownership.md); a key under that prefix that the stack no longer derives is a planned removal, not an extra, see the [glossary](glossary.md#key-classes)) and **outcomes** under `user.tink.outcome.` (the helper's status, the `tink run` command, an exec's trigger hash, a volume's copy stamps). The class of a key is its prefix ([glossary](glossary.md#key-classes)).

The same rule holds for every kind. For a profile, a storage volume, a network and a project the following are not counted either: `volatile.*` and the keys tink wrote itself (intent and outcomes: a volume's backup policy, stack pointer and copy markers). A person's own key that is on the object and not declared (a `user.note` set by hand) **is** listed, on every kind, so that it is noticed; a volume's snapshot keys that its `backup:` block declares; and on a project, a `features.*` key that still has the value Incus gives it (Incus 7.5.1 writes four of them when it creates a project, `features.images`, `features.profiles`, `features.storage.buckets` and `features.storage.volumes`, and none of the networks flags, so a project that declares only some carries the rest; the table of default values covers all six). A `features.*` flag with any other value is listed. Incus can also generate other keys when it creates an object (a network's address and NAT keys, say, when the stack does not set them); those are not recognised and are listed, so expect them on a network that declares only some of its keys (#165). See [Run live](#run-live).

A key or device the stack **does** declare is never listed, even if its value differs; that difference is an ordinary change `plan` already shows. Profiles are
compared only when the stack lists some.

## When it cannot be complete

If the image cannot be read (`--offline`, or its registry is unreachable), tink cannot tell the image's `oci.*`/`environment.*` keys from yours. Rather than
list every variable the image sets, it leaves those two groups out and says so at the end of the line:
`[environment.* and oci.* not compared with the image]`. Everything else on the line is still reliable. An instance that is not built from an OCI image has
no such limit.

## What it cannot see

- A key or device that was **removed from the YAML** and that tink applied before is not listed here: it is a planned removal in the plan itself, because the
  object carries a record of what tink applied ([ownership.md](ownership.md#the-applied-record)). One that tink did not apply, or that sits on an object with no
  record yet (an object made before the record, until an ordinary apply writes it), looks the same as one added by hand, and is listed.
- An instance with no stack file at all.
- Network ACLs and the other kinds (files, execs, images, backup targets) are not compared in this direction. An ACL's rules are converged rule by rule, not left in place.

## Run live

For profiles, storage volumes, networks and projects (Incus 7.5.1, tink 22db2a2, 2026-10-20, a disposable host, #122). Objects were made by a plan apply, then keys and devices were added by hand.

- **Matches.** A profile with a hand-added config key and device, a volume with a hand-added config key, a project with a hand-added config key and a `features.networks.zones` flag set to `true`, each listed exactly those and nothing else; `plan` exited 0 and `plan apply` changed none of them (a dump of each object was identical before and after). A volume's snapshot keys that its `backup:` block declares, and its `user.tink.*` keys, were not listed. A `features.networks` or `features.networks.zones` flag set to its default (`false`) was not listed; `features.images` set to `false` was.
- **No line where there is nothing to compare.** An object the stack declares and that does not exist yet (`would create`), and a network that is blocked (an unmanaged one), got no extras line. A network that `would update` got one.
- **Projects.** A project made with no config of its own showed no extras line: Incus 7.5.1 wrote only the four flags above, whether made by tink or by `incus project create`, so the table of defaults needed no change. Incus refuses to turn `features.networks.zones` off once it is set on a project that is not empty, so that flag cannot be put back by tink either.
- **Networks are noisy (#165).** After tink created a bridge declaring only `ipv4.address`, the next plan listed `config.ipv4.nat`, `config.ipv6.address` and `config.ipv6.nat`, which Incus filled in; a stock bridge that declares only its name lists `config.ipv4.address`, `config.ipv4.nat`, `config.ipv6.address` and `config.ipv6.nat`. They are information and change nothing, as above, but they are not keys anyone set by hand.
- **Not exercised:** the `volatile.*` exclusion on a storage volume, because Incus added no such key to the volume used.

## There is no switch to turn it off

It is one line per object that has something to say, and silent for one that does not. If it is noisy on your stacks, that is worth knowing: please say
so, with the line you would not want. On the evaluation host (17 live instances declared across 33 stack files) it was silent for 13, and every line on the
other 4 was a real difference: a `boot.autorestart` set by hand after the YAML was written, volume devices a stale snapshot never had, and a proxy device
on a test VM. Before tink's own `user.tink.outcome.exec.*` stamps and Incus's `HOME` for a non-root user were excluded it was noisier, which is why they are.
