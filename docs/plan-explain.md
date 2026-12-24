# `tink plan explain`: what the passes made of a stack

**Status: built (#129); unit-tested, and run on a local Incus 7.8 server on 2026-12-24 (L-2026-12-24)** against the stack below and a corpus stack: it listed what the stack's defaults filled in and how each image name was qualified.

A stack is what you wrote, and a few passes fill in the rest before anything is planned: the stack's defaults, the secrets, the form of each image name that Incus resolves. So some of what `plan` is about to do is not in the files. `explain` is where to read it, and which pass made each part.

```
tink plan explain [FILE...]           # the same files and flags as tink plan: --socket, --offline, --secrets, --identity
```

It runs the passes `plan` runs before it plans anything, and plans nothing. It writes nothing, anywhere.

```
stack demo, as the passes expanded it. Each pass lists the lines it reported and what it made (+) or changed (~).

defaults
  ~ instance/web (project demo)
      config.boot.autostart: true
      config.limits.memory: 256MiB
      devices.eth0.name: eth0

images
  warning: instance/web: "caddy:2-alpine" names no registry: assuming Docker Hub. Say so with docker.io/library/caddy:2-alpine (or docker-oci:caddy:2-alpine) to silence this
  ~ instance/web (project demo)
      image: caddy:2-alpine -> docker-oci:caddy:2-alpine
```

For each pass that did something, in the order the passes run (`internal/prepare`: defaults, secrets, images):

- the lines the pass reported, which say what a comparison cannot;
- each resource it **made** (`+`, with its fields) or **changed** (`~`, with only the fields the pass made or altered, and the old value when there was one).

A stack that no pass changed says so: `no pass changed anything; it plans as it is written`.

## No server

The images pass asks the server which image remotes it has. With none to reach, `explain` still runs: what does not need one is shown, a line on stderr says there is no server, and images are left as written.

## Nothing secret is printed

The secrets pass is a count (`N secret reference(s) expanded; the values are not shown`). A value whose key looks like a secret, or was expanded from one, is `(value hidden)`. A file's content is never printed, only its size. The output goes through the same redactor as `plan`.

## How provenance is kept

Not by the passes. `prepare` tells a recorder what each pass was handed and what it left (`prepare.Tracer`), and the recorder compares the two: a field that differs was made by that pass. So there is no second copy of any resource in normal use (only a command that traces takes the snapshots), no provenance in the resources, and a new pass is explained without being changed. The cost is that provenance is per pass and per field, not per reason; the reasons are the lines each pass reports.

## Limits

- It shows what the passes made, not the whole expanded stack as a file you could apply. `tink export` is that for live objects.
