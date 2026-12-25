# Renamed: six keys of the stack file, and `tink import`

**For an agent (or a person) who has stack files written for tink 0.2 or earlier.** In 0.3 six keys of the stack file have new names and the importer moved under `tink compose`. Nothing on a server changes and nothing on a server needs fixing: the keys are words in a file, and none of them is stored on an object. This page says how to find the files that use an old name, how to change them, and how to check the result. There is no migration code, on purpose: the old names are not accepted.

**Status: run once on a disposable server (lab L-2026-12-24, Incus 7.8).** A stack that used five of the six old keys was applied with the build before the rename. With the build that has it, the old file gave the load error below, the `grep` found the five lines, the `sed` changed those and nothing else (a comment that held one of the words was left alone), and `tink plan` of the changed file said no changes, as the old build said of the old file. `snapshot_volumes` was changed the same way in a second stack, which loaded and planned.

## What was renamed

| Before | Now | On | The value |
|---|---|---|---|
| `source_path` | `from` | `kind: file` | the same path, relative to the stack file |
| `on_image_change` | `update` | `kind: instance` | the same: `report`, `ignore` or `rebuild` |
| `snapshot_volumes` | `snapshot` | `kind: instance` | the same: `true` or `false` |
| `allow_disruption` | `disruptive` | `kind: network` | the same: `true` or `false` |
| `check_output` | `expect` | `kind: exec` | the same block: `command` and `equals` |
| `agent_timeout` | `wait` | `kind: exec` | the same duration |
| `tink import` | `tink compose import` | the command line | the same arguments and flags |

`depends_on` keeps its name, because Compose spells it that way. `kind: helper` keeps its name. Every other key is unchanged. From here on a key of the stack file is one word; `internal/resolve/format_test.go` holds the list, and `internal/resolve/testdata/format/every-field.yaml` is one example of each.

**A file with an old key does not load.** The error names the line, the new key and this page, so nothing is planned or applied from the file until it is changed:

```
resource "wordpress" (line 9): on_image_change: is no longer read: write update: instead, with the same value (report, ignore or rebuild) (see docs/removals/file-format.md)
```

`tink import FILE` stops the same way and writes nothing:

```
`tink import` is now `tink compose import`, with the same arguments (see docs/removals/file-format.md)
```

## Find what is affected

In the stack files, and in whatever runs tink for you (scripts, unit files, cron entries, CI jobs):

```sh
grep -rnE '^\s*(source_path|on_image_change|snapshot_volumes|allow_disruption|check_output|agent_timeout):' --include='*.yaml' --include='*.yml' .
grep -rnE 'tink +import' .
```

If both print nothing, nothing here applies.

## Change the files

Each rename is the key and nothing else, so it can be done in place. Run this in the directory that holds the stack files, with the files under version control or copied first:

```sh
sed -i -E \
  -e 's/^(\s*)source_path:/\1from:/' \
  -e 's/^(\s*)on_image_change:/\1update:/' \
  -e 's/^(\s*)snapshot_volumes:/\1snapshot:/' \
  -e 's/^(\s*)allow_disruption:/\1disruptive:/' \
  -e 's/^(\s*)check_output:/\1expect:/' \
  -e 's/^(\s*)agent_timeout:/\1wait:/' \
  *.yaml
```

The patterns match a key at the start of a line only, so a value or a comment that holds one of the words is left alone; read the diff before keeping it. In scripts, write `tink compose import` where `tink import` was.

A `kind: stack` document's `defaults:` block holds none of the six (it takes an instance's `config` and `devices` and a volume's `backup`), so there is nothing to change there.

## Check

```sh
tink plan STACK.yaml
```

It must say what it said with the old build and the old file: **no changes** for a stack that was converged. A rename changes no object, no stamp and no record of what was applied, so a plan that shows a change after this is showing something else.

If you still have the old build, the strict check is to save `tink plan` from it before the change and compare with the new build's after it; the two differ only in the words of this page (a message that said `on_image_change: report` says `update: report`).
