# The restore drill report

A backup is known good only once it has been restored. The host can run a restore drill: take the
latest snapshot into a scratch copy with no network, check it with `taskto restore -verify`, start a
server on it, and remove everything it made. The drill leaves one small file of numbers, and Server
admin → Capacity shows its last result in the Recovery panel, next to the backup's own figures. This
page is the format of that file and the rules both sides keep. The runbook is
[deploy/INSTALL.md](../deploy/INSTALL.md) step 17; the capacity report that sits beside it is
[capacity-report.md](capacity-report.md).

The report is optional. A host without a drill, or one whose file is old or damaged, shows "no drill
recorded" or the state of the file, and nothing else changes. The producer is the host's drill script,
`deploy/taskto-restore-drill.sh` (installed as `/usr/local/sbin/taskto-restore-drill`, with
`taskto-restore-drill.service` and an optional monthly `taskto-restore-drill.timer`).

## The two sides

| | |
|---|---|
| Producer | The host's restore drill, as root, on the host, writing `drill.json` into the drill directory, `/var/lib/taskto-restore-drill/report` by default (`TASKTO_RESTORE_DRILL_REPORT` in `/etc/taskto/install.env` moves it, with `TASKTO_RESTORE_DRILL_SOURCE` in `.env` set to the same path). |
| File | `drill.json` in that directory. |
| Consumer | The server, which `compose.yaml` gives the directory **read-only** at `/restore-drill` (`-restore-drill-dir`, `TASKTO_RESTORE_DRILL_DIR`). It never runs the drill, Docker or restic, and never writes there. |

The directory is the drill's alone: not the updater's `public` or `request` directory and not the
capacity report's. `deploy/safety-check.sh` fails an install whose server mounts it any other way
than as exactly that directory, read-only (not writable, not a directory above it or inside it, by
whatever path, link or volume), in which what the server has at `/restore-drill` is anything but one
read-only bind mount of exactly that directory, in which any other service mounts it or a directory
that holds it or is inside it, or in which it is, holds or is inside the updater's state, `public` or
`request` directory or the capacity report's directory. It is checked in the Compose settings and in
the running container, like the capacity report's.

## The file

One JSON object, under 512 bytes. Every number is an integer; there is no text but the format's
version, a time and one result code from a closed list.

```json
{"version":1,"collected":"2026-12-10T03:00:00Z","result":"passed","snapshot_age_seconds":3600,"fetch_ms":1200,"restore_ms":30000,"verify_ms":4000,"healthy_ms":9000,"bytes":123456789}
```

| Field | Type | Meaning |
|---|---|---|
| `version` | integer, exactly `1` | The format. A reader that does not know the version treats the file as invalid. |
| `collected` | string, `YYYY-MM-DDTHH:MM:SSZ` | When the drill ended, UTC, by the host's clock. Always present. |
| `result` | string | One of `passed`, `no_snapshot` (the repository has none), `restore_failed`, `verify_failed` (`taskto restore -verify` refused the data), `not_healthy` (the restored server didn't become healthy), `no_owner` (it started with no owner account: an empty snapshot), `cleanup_failed` (the scratch copy couldn't be removed) or `interrupted`. Always present. |
| `snapshot_age_seconds` | integer, optional | How old the snapshot was when the drill took it. |
| `fetch_ms` | integer, optional | Time to read the snapshot out of the repository. |
| `restore_ms` | integer, optional | Time to restore it into the scratch copy. |
| `verify_ms` | integer, optional | Time `taskto restore -verify` took. |
| `healthy_ms` | integer, optional | Time until the restored server was healthy. |
| `bytes` | integer, optional | The restored data's size. |

A step the drill did not reach is left out, never zero. The script fetches the snapshot into a file of
its own first, so `fetch_ms` is the repository read alone, `restore_ms` the restore without its
verification, and `verify_ms` the verification's own total; `healthy_ms` runs from starting the restored
server to its answer about the owner, and `bytes` is the size of the regular files restored. A
repository whose snapshots can't be listed, or a snapshot that can't be fetched, is `restore_failed`;
only a repository that answers with no snapshot is `no_snapshot`. A `passed` drill has every optional field:
a pass without one is invalid. The total duration the server shows is the sum of the four
durations that are there.

## What the reader checks

The reader is the capacity report's (`internal/hostreport`), on another name: it opens `drill.json` in
the directory without following a link or blocking (`O_NOFOLLOW`, `O_NONBLOCK`), checks with `fstat`
on the descriptor that it is a regular file of root's with at most 4096 bytes, and enforces the cap
again while reading. The content must be one UTF-8 JSON object and nothing after it, with only the
fields above, none twice; `version` is `1`; `collected` has exactly the form above and is a real date
and time; every number is a JSON integer from 0 to 9007199254740991 written without a fraction, an
exponent or a leading zero; `result` is one of the codes above. Anything else is invalid as a whole,
and nothing of it is used. Nothing from the file becomes a path, a command, a log line or text in the
interface: the server returns the typed values and nothing else.

| State | When | The panel shows |
|---|---|---|
| `missing` | no directory set, or no `drill.json` | "No drill recorded" |
| `invalid` | the file breaks a rule above, is not a regular file or not root's, or `collected` is more than 5 minutes after the server's own time | that the report can't be used, never part of it |
| `stale` | valid, and `collected` is more than **45 days** before the server's time | the last result and its time, marked old |
| `current` | valid and newer | the last result, its time and its total duration |
| `unavailable` | the server could not read it (a permission, a directory that can't be reached) | not available, not "missing" |

A drill that ran monthly is normally under 35 days old; 45 leaves a missed run's room. A failed drill
is still shown as its result, with its time: an old failure is never turned into a pass.

## How the producer keeps its side

The drill writes `drill.json` the way the capacity collector writes `report.json` (a new temporary
file in the directory, synced, moved into place with one rename, the directory synced, only in a
directory that is root's with every directory above it and that nobody else can write), so the server
sees the old file or the new one, never part of one. It receives no production secret by copy and has
no network to any provider: the drill restores an archive and starts the server on it with
`--network none`. The restore container alone also gets the install's
[removals log](install.md#the-removals-log), the volume `taskto_removals-log`, read-only, so the
restore replays it as a real one would; a host with no such volume is restored with
`-without-removals-log`, and the drill's output says so.
