# Load testing

`taskto-load` measures a taskto server from outside. It drives the HTTP API only (no Go
package of the server is imported, and the server never links it), starts a server of its
own or targets one it is given, fills it with synthetic data, runs scenarios and writes a
results file that anyone can repeat with `make load`.

It uses synthetic users, spaces and content only. It never signs in to a provider, sends
nothing off loopback unless `-url` names another address, and stops only the process it
started, by the pid it got.

## Running it

```sh
make load                                           # smoke profile, a server it starts
make load LOAD_ARGS="-profile small -clients 1,8"   # LOAD_ARGS passes the tool's flags
```

`make load` builds the server without the web app (`bin/load/taskto`) and the tool
(`bin/load/taskto-load`), then runs the tool, which:

1. starts the server on a temporary data directory, `127.0.0.1` with a free port and
   `-insecure-cookies`, with an environment of nothing but `PATH` and a `HOME` that is its
   temporary directory (no `TASKTO_*` or other variable of the host reaches it), and sets it up
   with the setup token its log prints; a start that fails is recorded in the results as a
   closed reason (`binary_missing`, `start_failed`, `exited_before_listening` or
   `not_listening_in_time`), never as the server's output;
2. waits for `GET /healthz/ready` to answer `200` before it measures anything. A start task
   that failed three times no longer holds readiness back, so `200` with a non-empty
   `failed` means the figures may be incomplete: the tool prints the names and keeps them in
   the results;
3. fills the server with the profile's data (invites and accepts users, creates shared
   spaces and their members, boards with cards and Markdown documents); an invitation is made
   with `send_email: false`, so no mail is sent even when the server has SMTP;
4. waits, up to two minutes, until the probe's controls hold (see the isolation probe), and
   fails the run when they never do;
5. runs the scenarios, with the isolation probe running beside them;
6. writes `bin/load/results-<profile>.json` and stops the server it started.

Flags (`taskto-load -h` lists them): `-profile`, `-seed`, `-clients` (default `1,8,32,128`),
`-duration` (per level, default by profile), `-write-ratio` (default `0.2`), `-ready-timeout`,
`-out`, `-bin`, `-commit` (lowercase hexadecimal, 7 to 64 digits; anything else is refused) and
`-server-flag` (an extra flag for the server it starts, repeatable, as `-name` or `-name=value`;
`-addr`, `-data-dir` and `-insecure-cookies` are the tool's and refused). The results record a
server flag by its name only, never its value.

### Targeting a server that is already running

`-url` targets a server the tool did not start, and the run writes synthetic data into it, so it
takes four things, each required:

- `-credentials-file`: an admin's email on the first line and the password on the second. It is
  never an argument or an environment variable, and a file readable by group or others is refused.
- `-workspace <id>`: the workspace to fill. The tool never takes "the first workspace the admin
  has", and refuses a credential that is not an admin of that one.
- `-allow-synthetic-writes`: the run creates users, spaces, boards and documents there.
- For an address that is not loopback, `-confirm-target <host:port>`, equal to the URL's host and
  port, typed again.

`-server-flag` is only for a server the tool starts. Use a server that exists for the test. Every
synthetic email address ends in `@load.invalid` and every synthetic name (users, spaces, boards)
starts with `Load`: that is the handle for finding and removing it afterwards. Invitations are
created with `send_email: false`, so the tool asks for no invitation mail. A server with SMTP
that sends mail for other events (a reset link, a notice) would still try these addresses, so
point the tool at a server whose SMTP is off.

CI never runs it against anything but a server it starts on the runner itself.

## Profiles

| Profile | Users | Shared spaces | Members per space | Documents per space | Boards per space |
|---|---|---|---|---|---|
| `smoke` | 4 | 3 | 3 | 10 | 1 |
| `small` | 20 | 10 | 8 | 50 | 1 |
| `medium` | 50 | 100 | 10 | 500 | 2 |
| `large` | 200 | 300 | 20 | 500 | 2 |

The same `-seed` gives the same plan: names, memberships, document paths, sizes and text.
Document sizes follow a distribution (60% under 2 KiB, 30% up to 8 KiB, 9% up to 64 KiB, 1%
up to 512 KiB). Every user edits at least one space. Email addresses and passwords are random
per run and never written to the results.

## Scenarios

**Documents mix** (acceptance test E1 over HTTP): at each client level, that many clients run
for the level's duration, each a member of the plan's users. A client either writes a new
Markdown document to a space it edits or reads one of the documents it can read, chosen at
random, with `-write-ratio` writes. A document write takes the space's lock and makes a git
commit, so this level measures how writes to the knowledge base and its database contend.

## Isolation probe

A refusal proves something only if the data exists, so before the scenarios start the probe's
owner, who is a member of the probe space and owns the private one, must read the probe document
in both spaces, open the live stream of the probe whiteboard (`200`) and find the sentinel word
in a workspace search. The tool waits up to two minutes for the search index, and the run fails
when any of the four never works.

While the scenarios run, a probe user who is not a member of the probe space and not the owner of
the private space repeats cross-user attempts: reading their documents, listing them, searching
the sentinel word in the space and in the workspace, writing into the space, reading a generated
space, and opening the whiteboard's live stream. Only `403` and `404` count as denied, and a
workspace search that finds nothing. A `2xx` reply, or a search that finds the sentinel, is a
violation. Any other answer, a timeout or a network error is `unexpected`. The results are
written, and then the run fails with a non-zero exit code on a violation, on any unexpected
answer, and when the probe made no attempt or no denial at all. An attempt cut off by the end of
the run is not counted.

## Reading the results

The file is JSON, `format` 1:

- `hardware`: CPU model and count, memory, the kind of disk (on Linux, whether any block device
  is rotational; `unknown` elsewhere), the median and 99th percentile of 64 `fsync` calls in
  the server's data directory (or the temporary directory when targeting a server), OS and
  kernel, the container's cgroup limits, Go and Node versions, the server's version, the
  commit and the settings that differ from the defaults (flag names only). `hardware_of` says whose
  machine the block describes: `server_and_generator` when the tool started the server on the same
  machine, `load_generator` with `-url`, where the server's own hardware is not measured. A number
  is quoted with this block, and one that needs named hardware names it and who ran it.
- `readiness`: how long the tool waited and the `failed` names.
- `data`: how many users, spaces and documents were made.
- `scenarios[].levels[]`: for each client level, `ops.read` and `ops.write` with `count`,
  `errors`, `error_codes` (the API's closed codes, `http_<status>` for a reply without one,
  and `timeout`, `network` or `canceled` for none), `p50_us`, `p95_us`, `p99_us`, `max_us` in
  microseconds, and `per_second`. Latency counts every request, failed ones included.
- `server`: whether the tool started it, `start_failure` (a closed reason, only when it did not
  start), the peak resident memory in KiB it sampled every half
  second (only for a server it started), and the numeric fields of the operator's load route,
  `GET /api/workspaces/{workspace}/capacity/load`, when the server has one.
- `isolation`: the probe's `attempts`, `denied`, `violations` and `unexpected`.

The file has no free text: strings are closed codes, the profile name, the hardware block and
flag names, the commit as hexadecimal digits, and every string is limited to letters, digits and
a few separators. No document, name, address, path or flag value is in it.

## Backup and restore

`taskto-load recovery` (or `make load-recovery`) measures backup and restore with the real `restic`,
the nightly schedule's own command (`taskto backup-schedule -now`) and `taskto restore -verify`.
It skips with one line, and exits `0`, when `restic` is not installed. It uses a server it starts
on a temporary directory and a restic repository of its own in another temporary directory, and
removes both. `-repo` and `-repo-password-file` name a repository you made for the run instead:
it must already exist and hold no snapshot (never the one a server backs up to). The tool sends
it `version` and `snapshots` to look, the backups themselves (`taskto backup-schedule -now` adds
snapshots, and first reads the repository's `cat config`), and `dump` of a
snapshot by the snapshot's own id; it never initialises, forgets, prunes or removes anything in it. The restored servers run with an
environment of nothing but `PATH` and a `HOME`, so no provider, no repository password and no
`server.key` of the host reaches them: what they hold is what the archive held.

Flags: `-data-gib` (default `1`; the 10 and 50 GiB runs are started by a person, on named
hardware), `-clients` (default `8`) and `-duration` (default `5s`) for the documents mix that runs
beside the backup, `-rpo-tail` (default `2s`), `-seed`, `-bin`, `-out`
(`bin/load/results-recovery.json`), `-commit`, `-restic`.

Size and disk: the run writes `-data-gib` through the API with a few clients, so it is slow, and the
10 and 50 GiB runs take hours; start them on purpose. A run needs about four times `-data-gib` free
in the temporary directory (`TMPDIR`): the server's data, the repository, the fetched archive
and the restored copy; the repository is about the size of the data, since the random `.zip` files
do not compress. The archive of each restore is deleted as
soon as the restore has used it (the quiet snapshot's once, after both restore guards),
and each restored directory when its server stops.

The data is written through the API: about 70% large files (4 MiB of random bytes, `.zip`, so
they are unversioned and live in Git LFS), 25% Markdown documents of 64 to 512 KiB (git) and 5%
board cards of 8 KiB (the database), spread over the smoke profile's spaces.

- **F1, backup.** A backup of the quiet server: the wall time, restic's own seconds, bytes processed
  and bytes added, the size of the data directory and of the repository. Then the documents mix runs
  once alone (`baseline`) and once while a second backup runs (`during`): the chat scenarios of the
  harness are not there yet, so the documents mix stands for chat. A backup that fails with
  "changed while it was backed up: try again" is tried again after 2 seconds, up to `backupTries`
  (5) attempts in all; any other failure is not retried. `under_load_wall_ms` is the whole time
  from the first attempt's start to the last attempt's end, pauses included, `under_load_attempts`
  the number of attempts and `under_load_last_attempt_ms` the time of the last one alone. A backup
  that still changed after every attempt is the finding `f1_backup_changed_under_load`; one that
  failed in any other way is the failure `f1_backup_failed_under_load`.
- **F2, restore.** The quiet snapshot is fetched with `restic dump` into a file and restored into an
  empty directory with `taskto restore -verify -require-sealed`, then a server starts on it:
  `fetch_ms`, `restore_ms` (the extraction), `verify_ms`, `start_ms` (until `/healthz/ready`),
  `serve_ms` (the owner's first login), the running sums `verified_ms` and `healthy_ms`, and `total_ms`.
  `verify_steps` is the verification's result per step. Also checked, and a failure of the run:
  a restore of a truncated archive is refused (the program exits with a status and its report does
  not say `ok`, or the report's `extract` step failed: a missing program or a directory that could
  not be made is not a refusal) and leaves no `taskto.db` behind, and a restore into a directory that
  is not empty is refused in the same way and leaves it as it was.
- **F3, RPO.** One writer changes a counter in a document (git) and in a card (the database) in a
  loop, about every 15 milliseconds, and notes the time of each acknowledged write. A backup runs while it writes, the tool waits
  `-rpo-tail`, `kill -9`s the server and restores. `restored` is the card's counter, `git_restored`
  the document's (`-1` when it can't be read), `loss_ms` how long before the kill the restored
  counter was written, and `backup_start_to_kill_ms` the bound. `loss_ms` is truncated to whole
  milliseconds and is `0` when nothing was restored or the restored counter is newer than the last
  acknowledged write. The run fails when anything acknowledged before the backup started is missing
  (`f3_loss_beyond_last_backup`), and with `f3_writer_stopped` when nothing was acknowledged before the
  backup or no write was acknowledged between the backup's start and the kill, since the bound
  would then prove nothing; `writer_exit` is why the writer ended (`cancelled`, `document_write_failed`
  or `card_write_failed`). A document counter that reads back lower than what was acknowledged before
  the backup, or not at all, is the finding `f3_document_counter_behind`.
- **F4, RTO.** The same restore, timed from the kill ("node lost") to the first read of the restored
  data: `fetch_ms`, `restore_ms`, `verify_ms`, `start_ms`, `serve_ms` and `total_ms`. It has no detection time,
  and the temporary repository is local, so the fetch is only meaningful with `-repo` on another host.

`failures` lists what failed the run (`f1_backup_failed_under_load`, `f2_not_verified`,
`f2_restore_guard`, `f3_writer_stopped`, `f3_loss_beyond_last_backup`, `f4_not_verified` and
`f4_step_failed_<step>` for any failed step of the restored backup's verification other than the two
below, such as `integrity` or `row_counts`) and `findings` what was seen without failing it. A backup taken while
the server writes copies the knowledge base's git repositories and large files as they are, one
file after another, so a snapshot taken under writes can fail the verification's `repositories` and
`large_objects` steps, the only two steps the run tolerates (`f4_backup_under_writes_failed_repositories`;
they are named in one place, `stepsFailingUnderWrites`, which goes away when the backup copies each
space's references before its objects) and a document counter may not read back, while the database, copied with `VACUUM INTO`, stays consistent: the quiet snapshot of
F2 verifies, and the card's counter is the figure the RPO check rests on. Failure injection
(the repository unreachable for three nights, a full disk) is not part of this run.

## What a shared runner can and cannot say

A GitHub-hosted runner or any shared machine has neighbours: its CPU, disk and network
vary from run to run, so its numbers are regression signals (did a change make writes twice as
slow?), never a capacity claim. Sizing figures come from runs on named hardware with the
hardware block in the file, repeated, with the seed and commit recorded. The `smoke` profile
checks that the harness and the server still work together, and its numbers mean nothing else.
