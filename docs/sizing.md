# Sizing

How much one taskto server holds before it needs more hardware, and the limits an operator can set so
a server is protected before it falls over. Suggested values come only from measured runs on named
hardware ([load-testing.md](load-testing.md)); until a value is measured here it says so, and no
figure on this page is a promise.

## Per-instance limits

Three settings cap what the whole server does at once. Each is **off by default** (no limit, the
behaviour of every earlier release), is changed by the server's operator in Server admin, with the
host's settings or in the config file ([configuration.md](configuration.md)), and takes effect without
a restart. Each counts for the whole server, never per person; the per-person and per-account caps stay
as they are, and a limit only narrows: it grants no access and lifts no quota, budget or policy.

| Setting | What it counts | A request over it | Suggested value |
|---|---|---|---|
| `max_concurrent_turns` | agent turns running at once, the built-in agent's and the coding agents' together | `429 instance_turns_busy`, before anything is sent; a routine run and an app's agent turn wait and start when a slot frees, never failing or counting toward the routine breaker, and a tool that starts a turn is refused with the same code | not yet measured |
| `max_open_streams` | open live streams at once, the conversations' and the live resources' (whiteboards, presence) together | `429 instance_streams_full` | not yet measured |
| `search_max_documents` | documents in the search index | the document is left out of the index and a search says `corpus_full` | not yet measured |

What each one does, exactly:

- **Turns.** A turn takes a slot when it is admitted, in the one place every turn is admitted (the
  spending-cap gate that the conversations and the coding-agent accounts both call), and gives it back
  when its reply is settled or refused. A turn that continues one already running (a switch to another
  account, a continue the runtime already admitted) is counted but never refused. A slot is also given
  back when the turn's spending reservation would have expired (two hours), so a turn lost with its
  process can't keep a slot for ever. Routines, apps and the agent's own tools that start a turn get
  the same refusal as an error; nothing is recorded as sent.
- **Streams.** A stream takes a slot when it opens and gives it back when it closes. The per-person cap
  of 16 is checked first, so a person at their cap still sees `too_many_streams`.
- **Search.** Documents are indexed after they are saved, so the limit can't refuse a save: past it a
  new document is left out of the index, a document already indexed is kept and an edit to it still
  applies, and every search that reaches a space with documents left out says `corpus_full` in its
  notices. Deleting documents or raising the limit brings the left-out documents in at the next sync.

Lowering a limit never stops a running turn, closes an open stream or removes an indexed document: it
only refuses what comes after, so it is safe to lower on a busy server. A change is one audit event,
`server_setting_changed`, with the old and the new value ([audit.md](audit.md)).

How to choose a value: until the measured values are in the table, set none, or set one from your own
numbers: count the turns and streams of your busiest normal hour (the load tool's gauges read the same
figures, [load-testing.md](load-testing.md)) and set the limit a little above them, so it only ever
refuses a burst.

## When the database is busy

SQLite has one writer at a time. A write that can't take the write lock within the five second wait
(`_busy_timeout=5000`, unchanged) used to fail with a generic `500 internal`. It now answers
`503 busy_retry` with `Retry-After: 2`, and the web app says the server is busy and to try again. The
failed request changed nothing: a transaction that had begun is rolled back, and only the wait for the
lock ends in this answer. A request whose own context ended (a closed browser tab) is answered as before,
and a request that never met a busy return keeps `internal`. The mark is per request and is never cleared, so an `internal` failure after a busy return the handler had dealt with also answers `busy_retry`.

The scheduler treats a busy error as transient: the job goes back to pending after five seconds and the
try doesn't count against its limit, so it is never recorded as a failure. The other workers already retry.

`sqlite.busy_returns` in the Capacity view's load report counts every busy return, so it also counts the
requests that answered `busy_retry` ([api.md](api.md#get-apiworkspacesworkspacecapacityload)).

A bound on the database's connection pool and a shorter wait budget are not set yet: both wait for the
measured runs of the load tool ([load-testing.md](load-testing.md)) and are not part of this answer.

## Recovery: how much can be lost, and how long a restore takes

Two questions an operator asks before trusting a server with real work: how much recent work is gone
if the machine is lost (the recovery point, RPO), and how long until a restored server answers (the
recovery time, RTO). This section answers the first from the code of the nightly backup schedule and
the second from what a restore consists of, and says plainly which figures have not been measured. It
describes what the software does with its default settings. It is not a commitment of any loss window
or recovery time to anyone, and it says nothing about uptime, support or certification.

### How much can be lost (RPO)

A restore brings back the data directory as one backup saw it ([install.md](install.md#backups)): the
copy of a space is the space as of a moment during the backup, and each database is as of its own
moment during it. So the safe reading is that a snapshot holds what was saved before the backup
started, and may hold more. The recovery test of the load harness checks the first half on every run:
one writer changes a counter in a document and in a card, a backup runs while it writes, the server is
killed with `kill -9` and restored, and the run fails when anything acknowledged before the backup
started is missing ([load-testing.md](load-testing.md#backup-and-restore), F3). The CI job "Append-only
backup and restore" runs that test on a GitHub-hosted runner with a small data set; it asserts the
result and records no figure.

What the nightly schedule adds to that comes from `internal/backup/schedule.go` and the defaults in
`cmd/taskto/backup_schedule.go`. The schedule starts a backup at `TASKTO_BACKUP_AT`, `03:15` UTC by
default; stops one that runs past `TASKTO_BACKUP_TIMEOUT`, `4h`; tries a failed night again every
`TASKTO_BACKUP_RETRY_EVERY`, `1h`, up to `TASKTO_BACKUP_RETRIES`, `6` times; and then waits for the next
night ([install.md](install.md#every-night-retried-and-watched)). The schedule says it is late
(`/healthz/backup` answers `503`) once the time it calls `due_by` has passed, which is the night of the
last success plus a day plus the retries' span plus an hour (`Schedule.dueBy` and `Schedule.grace`).

| Situation, with the default settings | The most that can be lost, counted from when the newest snapshot began | Source |
|---|---|---|
| Every night succeeds the first time | 24 hours plus the length of the backup that was running when the loss happened, which the timeout bounds at 4 hours: 28 hours at the extreme | `Schedule.At`, `Timeout` |
| A night's first tries fail and a retry succeeds | the same, plus one hour for each failed try that night (the defaults allow 6) | `Schedule.Retries`, `RetryEvery`, `next` |
| A night fails every try | `/healthz/backup` first says `503` 31 hours after that night's start time: 24 hours, plus the 6 retries an hour apart, plus 1 hour (`due_by`). Each further failed night adds 24 hours, and the schedule puts no bound on it | `Schedule.dueBy`, `grace` |

The retry span is validated: retries times their spacing may not exceed 20 hours (`maxRetryWindow`),
so a changed setting moves these figures by that arithmetic and never past it. A night the schedule
did not get to, because the machine was off or the container stopped, is backed up as soon as the
schedule runs again (`Schedule.next`). The length of your own backups is a number you can read:
`last_duration_seconds` in `backup-schedule/status.json`, and in Server admin → Updates and backups.

What the schedule does not cover:

- **Anything the repository did not receive.** A backup that failed leaves the last success as the
  newest snapshot. Point monitoring at `/healthz/backup`, which is how a failed night becomes a page
  ([install.md](install.md#every-night-retried-and-watched)).
- **Data outside the data volume.** Only the data volume is backed up; the proxy's certificates, local
  models and the CLI worker's `cli-homes` are not ([install.md](install.md#backups)).
- **Backups more often than nightly.** The nightly schedule is the only one this page counts. An
  operator who cannot lose a day's work can run `backup-schedule -now` from cron more often
  ([install.md](install.md#for-a-company)); this page makes no figure for that.

**The pre-upgrade backup is one more restore point, not a second schedule.** Before the updater changes
a version, it writes `taskto backup -` into the host's `/var/backups/taskto` as
`before-update-from-<old>-to-<new>-<time>.tar.gz`, and keeps the newest three of its own
(`TASKTO_UPDATE_KEEP`; `deploy/taskto-update.sh`, `make_backup`). If the new version fails before it
started, the updater puts the old one back; if it fails after, the updater stops the stack and a person
restores the backup it names ([install.md](install.md#automatic-updates)). Restoring it loses what was
written after that backup was taken. It lives on the same host as the server, so it does not protect
against losing the host, and it exists only on a host that runs the updater and only for a day it
updated. The append-only repository is the copy that survives the host.

### How long a restore takes (RTO)

A recovery is more than the restore command. In order, and with who owns each part:

| Part | What it is | Measured |
|---|---|---|
| Noticing | someone sees that the server is lost. `/healthz/backup` watches backups, not the server | not measurable by software: yours |
| A machine to restore onto | a host with the images and the repository's credentials | not measurable by software: yours |
| Fetch | reading the snapshot out of the backup repository (`fetch_ms`) | depends on size and the link to the backup host |
| Restore | writing the archive's files into an empty data directory (`restore_ms`, step `extract`) | depends on size and disk |
| Verify | `taskto restore -verify`: integrity, row counts, sampled repositories and large files, search, key (`verify_ms`) | depends on size and disk |
| Start | the server on the restored directory until it is ready (`start_ms`, or `healthy_ms` in the drill) | 2–5 s for 1 GiB of data on the two measured profiles ([results](sizing/results/README.md)) |
| First read | the owner signs in and reads (`serve_ms`) | about 0.15 s on the two measured profiles ([results](sizing/results/README.md)) |
| After the restore | the steps below | a person's time |

The load harness times the restore parts together as F2 and, from the kill to the first read of the
restored data, as F4 (`fetch_ms`, `restore_ms`, `verify_ms`, `start_ms`, `serve_ms`, `total_ms`;
[load-testing.md](load-testing.md#backup-and-restore)). Its F4 has no detection time, and its temporary
repository is on the same machine, so its fetch says nothing about a backup host.

**Measured figures: a GitHub-hosted runner only, not a sizing profile.** The nightly load smoke runs
the recovery scenario after its load ([load-testing.md](load-testing.md#the-nightly-smoke)) on a 256 MiB
synthetic data set (3 spaces, 228 documents) on a hosted runner with 4 CPUs, and keeps the figures in its
`results-recovery.json`. Its first run measured a backup of 4.0 s, a restore of 0.6 s and a healthy server
4.6 s after the restore started. The backup repository is on the same machine, the disk is a hosted
runner's and the data set is small, so these figures say a regression happened and nothing about your
server's RTO; a hosted runner is not a sizing profile
([load-testing.md](load-testing.md#what-a-shared-runner-can-and-cannot-say)).

**What a restore brings back and changes.** After the restore the operator, not the restore, finishes
the recovery:

- **Everyone signs in again.** Sessions, access tokens, password reset links and half-done two-factor
  logins are emptied; people make new access tokens for their agents and scripts
  ([install.md](install.md#restore)).
- **Provisioning is cut.** Every workspace's SCIM token and Google directory connection are deleted, and
  admins make or connect them again.
- **Accounts purged after the backup are live again.** A restore brings back the accounts the backup
  had, so the deletions made after it have to be run again, or a purged account is a live one
  ([install.md](install.md#privacy-and-account-deletion), [data-retention.md](data-retention.md#what-deletion-does-not-reach)).
- **Legal holds are as the backup had them.** A hold placed after the backup is gone and a hold released
  after it is in force again, and the sweeps run when the server starts, so list the holds before you
  restore and place or release them as soon as the server is up
  ([install.md](install.md#legal-holds-and-retention-windows), [data-retention.md](data-retention.md#legal-holds)).
- **On another machine, rotate what the archive held.** The payment providers' keys and the other keys
  sealed with `server.key` are in the archive ([install.md](install.md#backups)).
- **The CLI worker's homes are not in the backup.** In container mode people sign in to their CLIs
  again ([install.md](install.md#restore)).

**How to measure your own RTO.** The host's restore drill does the fetch, restore, verify and start on a
scratch copy of your latest snapshot, with no network, and records the four durations and the size
(`deploy/taskto-restore-drill.sh`, its service and optional monthly timer; the file and its fields are
in [restore-drill-report.md](restore-drill-report.md)). Server admin → Capacity shows the last result in
the Recovery panel, and the total there is the sum of those four durations. Add your own time to notice,
to get a host and to do the steps above, and you have your RTO for your data on your hardware. Run
`sudo taskto-restore-drill` once by hand after setting up backups, so the first figure is yours and not a
guess, and read it again after the data has grown. The drill gives up on a fetch or a restore that takes
more than an hour each, and on a restored server that is not healthy within three minutes
(`TASKTO_RESTORE_DRILL_FETCH_TIMEOUT`, `…_RESTORE_TIMEOUT`, `…_HEALTH_TIMEOUT` in the script), and its
service stops after three hours: a larger server than that needs those limits raised before the drill
can pass. Without the host's drill, `taskto restore -verify` into a scratch directory prints the step
times ([install.md](install.md#restore)).

### Measured on named hardware

Two rented VMs have been measured at one commit, each twice: profile A with 2 vCPU, 4 GiB and network
block storage, and profile B with 4 dedicated vCPU, 16 GiB and local NVMe. The raw files and a
summary are in [sizing/results/](sizing/results/README.md). For 1 GiB of synthetic data, with the
repository on the same machine, a backup took 17–21 s on A and 8 s on B, and from the kill to the first
read of the restored data 68–79 s on A and 16 s on B. Those are the figures of that data size on that
hardware, with no backup host across a network and no time to notice or to get a machine.

Not yet measured: the 10 GiB and 50 GiB runs, which the load tool names for a person to start on a
described machine ([load-testing.md](load-testing.md#backup-and-restore)). Until they are, a larger
server's RTO and backup duration are the ones its own drill gives.
