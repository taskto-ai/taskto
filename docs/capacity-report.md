# The host capacity report

A Compose install can measure a few things of the host that the server's container cannot see: the
update archives the updater keeps, the filesystem they are on, and the size of Docker's images. A
small collector on the host writes them, as numbers only, to a file the server reads. This page is
the format of that file, and the rules both sides keep; the server's reader is strict about all of
it. How an operator installs it is in [the install guide](install.md#capacity-report).

The report is optional. A host without the collector, or one whose report is old or damaged, shows
those figures as unavailable and nothing else changes.

## The two sides

| | |
|---|---|
| Producer | `deploy/taskto-capacity.sh`, installed as `/usr/local/sbin/taskto-capacity` and started by `taskto-capacity.timer` every 15 minutes (and a minute after boot), as root, on the host. Runbook: `deploy/INSTALL.md` step 16, "The capacity report". |
| File | `report.json` in the report directory, `/var/lib/taskto-capacity/report` by default (`TASKTO_CAPACITY_REPORT` in `/etc/taskto/install.env` moves it, with `TASKTO_CAPACITY_REPORT_SOURCE` in `.env` set to the same path). |
| Consumer | The server, which `compose.yaml` gives the directory **read-only** at `/capacity-report`. It never runs the collector, Docker or the updater, and never writes there. |

The directory is the collector's alone and is not the updater's `public` or `request` directory.
`deploy/safety-check.sh` fails an install whose server mounts it any other way than as exactly that
directory, read-only (not writable, not a directory above it or inside it, by whatever path, link or
volume), or in which any other service (the CLI worker above all) mounts it, or a directory that
holds it or is inside it, or in which it is, holds or is inside the updater's state, `public` or
`request` directory. The same check covers the mount itself: whatever the server has at
`/capacity-report`, or beneath it, must be one bind mount, read-only, of exactly that directory
(compared after the host path is resolved, in the Compose settings and in the running container),
so a mount of any other directory at that place, a config, a secret, a tmpfs or a volume there, or
anything beneath it, fails the install. A host path with a newline or any other control character,
or that a link leads to, is refused, never read with the character dropped. The collector writes only if the directory, and
every directory above it, is owned by root and not writable by its group or others. It follows
every link on the way itself, one at a time: each link must be root's, and every directory it
leads through is checked the same way, and it writes through the real path that results, never the
spelling it was given. A path, or the target of a link, with a newline or any other control
character is refused, and a target is read whole. The backup directory is resolved the same way
(a link to it is followed, once it passes the same checks); one that doesn't pass, or can't be
resolved, leaves out its archives and its filesystem, never a count of zero. It makes nothing and changes no permission until all of that has passed
for what exists; then it makes only the directories that are missing (`755`, root's). A directory
that exists is never given other permissions. A path it refuses is left exactly as it was, it
writes nothing, and its unit fails.

## The file

One JSON object, written by `jq -c` with a final newline, under 512 bytes. Every number is an
integer; there is no text but the version of the format and a time.

```json
{"version":1,"collected":"2026-12-10T12:00:00Z","archives":{"count":3,"bytes":1234567890,"partial_count":0,"partial_bytes":0},"archive_filesystem":{"total_bytes":107374182400,"available_bytes":53687091200},"docker_images_bytes":4186000000}
```

A report with nothing measured is only the first two fields, which is still a report: the collector
ran.

```json
{"version":1,"collected":"2026-12-10T12:00:00Z"}
```

| Field | Type | Meaning |
|---|---|---|
| `version` | integer, exactly `1` | The format. A reader that does not know the version treats the file as invalid. A new field or a changed meaning is a new version. |
| `collected` | string, `YYYY-MM-DDTHH:MM:SSZ` | When the collector measured, UTC, by the host's clock. Always present. |
| `archives` | object, optional | The updater's own backup archives in its backup directory (`/var/backups/taskto`, `TASKTO_UPDATE_BACKUPS`): regular files, never links or directories, named `before-update-from-<version>-to-<version>-<YYYYMMDD>-<HHMMSS>.tar.gz`, and nothing else the directory holds. Left out when the directory is missing or **cannot be listed** (a directory that cannot be read is unknown, never an empty one: a count of zero means the listing worked and found none). Its four fields are all there or the object is. |
| `archives.count` | integer | How many such archives. |
| `archives.bytes` | integer | Their **logical** size added up (what `stat` says), not the disk they take (sparse files, compression of the filesystem, deduplication) and not what removing them would free. |
| `archives.partial_count` | integer | How many files of the same name with `.part` after it: the archive of a backup that was started and not finished (one being made now, or one an interruption left). |
| `archives.partial_bytes` | integer | Their logical size added up. |
| `archive_filesystem` | object, optional | The filesystem the backup directory is on, which need not be the data filesystem or the one the Docker images are on. Left out when it cannot be read, and when it says it has no data blocks (a total of zero is not a report of the format). |
| `archive_filesystem.total_bytes` | integer, at least 1 | Its size. |
| `archive_filesystem.available_bytes` | integer, at most `total_bytes` | What a user who is not root can still use (not the free blocks root may use). |
| `docker_images_bytes` | integer, optional | The size `docker system df` gives for **all** the images of the host: layers shared by images counted once, images of other services included, rounded as Docker prints it (three or four digits). It is neither taskto's own images nor what a prune would free, and is not a reason to remove any. Left out when Docker does not answer, answers late, or says something the collector does not recognise. |

An absent part is **unknown**, never zero: the reader shows it as unavailable. The collector never
writes `null`, a negative number, a fraction, an exponent or a string where a number goes.

## What the reader checks

The reader opens `report.json` in the directory it was given and trusts nothing in it:

- It must be a regular file, opened without following a link, of at most 4096 bytes (the collector
  writes under 512). A missing file, a link, a directory or a larger file is not read. The reader
  gets there in this order, because the directory is the server's to read and nothing in it is
  trusted:
  1. **Open without blocking.** Open `report.json` relative to the directory (for example with
     `openat` on a handle of the directory, or an `os.Root`), read-only, with `O_NOFOLLOW` and
     `O_NONBLOCK` (and `O_CLOEXEC`). A named pipe (FIFO), a device or a socket planted under that
     name must never make the open or a read wait: with `O_NONBLOCK` a read-only open of a FIFO
     returns at once and is refused by the next step, and the reader never uses a path-based check
     (`stat`, then open) in its place, which a swap between the two defeats.
  2. **Check what was opened.** Call `fstat` on the descriptor that was opened, not on the name:
     it must be a regular file, with no more than 4096 bytes, and (where the host's collector is
     the only writer) owned by the owner the install expects, root's. Anything else is not read.
  3. **Enforce the byte cap while reading.** Read through a limit of 4097 bytes at most (for
     example an `io.LimitReader`), never from the size `fstat` gave, because the file can grow
     after it. More than 4096 bytes read means the file is too large and invalid, and nothing of it
     is used.
- The content must be one UTF-8 JSON object and nothing after it. A key that is not in the table
  above, at any level, is invalid, and so is a key that appears twice.
- `version` is `1`. `collected` has exactly the form above and is a real date and time.
- Every number is a JSON integer from 0 to 9007199254740991 (2<sup>53</sup> − 1), written without a
  fraction, an exponent or a leading zero. `archive_filesystem.total_bytes` is at least 1 and
  `available_bytes` is not more than it. `archives` has all its four fields, or is absent.
- Nothing from the file becomes a path, a command, a log line or text in the interface: the reader
  returns the typed values above and nothing else, and fails closed (the whole report is invalid)
  on any other content.

### Missing, invalid and stale are three states

| State | When | The reader shows |
|---|---|---|
| missing | there is no `report.json` (no collector, or it has not run yet) | the figures are not measured on this host |
| invalid | the file is there and breaks a rule above, or `collected` is more than 5 minutes after the server's own time (a clock that cannot be trusted) | the report is not usable; it never uses part of one |
| stale | the file is valid and `collected` is more than **1 hour** before the server's time | the figures are old, said so with their time, never presented as current |

A fourth case is not about the file: the reader could not read it for a reason of the host or the
mount (a permission, the directory is not a directory or cannot be reached because of a link loop,
the request ended). The server calls it
**unavailable**, shows no figure, and does not say it is missing, because the collector may well have
run. Anything at the name `report.json` that is not a regular file (a link, a named pipe, a directory, a
device or a socket), a file larger than the cap, or a file that is not root's is **invalid**: it is
there, and it is refused. This is the same on every system: when the open itself fails, the reader
asks what the name is (`fstatat` on the directory's handle, without following a link) and refuses a
name that exists and is not a regular file, whatever error the system gave for it.

The collector runs every 15 minutes, so a report is normally under 15 minutes old, and three missed
runs make it stale. A run that cannot write leaves the old report, which becomes stale: an old value
is never current, and a failed run is never a zero.

## How the collector keeps its side

- **Whole or not at all.** The report is made in a new temporary file in the directory (`mktemp`, a
  name that is created exclusively), synced, and moved into place with one rename (`mv -T`, so a
  directory that stands where `report.json` goes is an error and never something the file is moved
  into), and then **the directory is synced**, so the new name survives a crash too. The server
  sees the old report or the new one. If that last sync fails the report is already in place and
  whole, but the run says it is not safe from a crash and fails, rather than reporting success. A
  run that was killed leaves only a `.report.*` file, which the next run removes (and which the
  reader never looks at: it opens `report.json` by name).
- **One run at a time**, by a lock; a second run does nothing.
- **Changes nothing else.** It does not prune, remove or move an archive, and it runs one Docker
  command, `docker system df`, with a time limit. It is not given the server's data, and the server
  has no way to start it.
- **No names.** A file name, a path, an image name, a volume or a host name never reaches the
  report: its fields are the ones in the table, and each value is produced by the collector from a
  number it checked.
