# Sizing

How much one taskto server holds before it needs more hardware, and the limits an operator can set so
a server is protected before it falls over. Suggested values come only from measured runs on named
hardware ([load-testing.md](load-testing.md)); until a value is measured here it says so, and no
figure on this page is a promise.

## Tested profiles

What one server did on two machines, measured with the load tool at one commit (`1f0fe6edfe0e`) on
synthetic users and content, each run twice. These are the sizes the runs reached and what happened
at them. They are not limits the server enforces, not a promise that another machine does the same,
and not a certification of anything. How the runs were made and repeated is in
[load-testing.md](load-testing.md#running-on-named-hardware).

### The machines

The CPU model and count, the memory and the fsync times are from the `hardware` block of the result
files (the fsync figures are the range over each profile's six files). That the vCPUs are shared or
dedicated, what kind of storage it is and the distribution are not in the files: they are from the
[description of the runs](sizing/results/README.md).

| Profile | CPU | Memory | Data directory | fsync p50 |
|---|---|---|---|---|
| A | 2 shared vCPU, AMD EPYC-Rome | 3819 MiB | network block storage, a volume of its own | 6.3–11.3 ms |
| B | 4 dedicated vCPU, AMD EPYC-Milan | 15610 MiB | local NVMe | 0.7–1.0 ms |

Both were cloud VMs with Ubuntu 24.04 and no container limits. The server ran as its binary, not as
the Compose install, with the load tool on the same machine. In the `main` runs the agent runtime was
on throughout, and the scenarios ran one after another on one server, each on top of the data the
earlier ones left: documents, webhook events, inbound messages, chat, then search.

### The table

Each figure is `run1 / run2`. The files are in
[sizing/results/2026-12-21/](sizing/results/README.md), named `profile-<A|B>-run<1|2>-<kind>.json`;
the last column gives the kind and the field the figure is read from. The kinds are `main` (the
`medium` profile with chat, search, webhook events and inbound messages), `cli-caps` (the `small`
profile with the CLI turn caps) and `recovery` (1 GiB of data backed up and restored).

| | Tested at | Profile A | Profile B | From |
|---|---|---|---|---|
| Users | 50 people in one workspace, whom the documents mix signs in as | the mix ran with no failed request | the same | `main`: `data.users`, `documents_mix` |
| Spaces | 100 shared spaces with 10 members each, which hold the documents below | the same mix | the same | `main`: `data.spaces` |
| Documents | 50,000, 500 a space, under 1 to 128 clients at once; each client reads and writes, about one request in five a write | 99th percentile write 0.40 / 0.45 s at 8 clients, 1.88 / 1.50 s at 32, 8.16 / 9.72 s at 128; no request failed | 0.17 / 0.18 s at 8, 0.78 / 0.75 s at 32, 4.89 / 5.30 s at 128; no request failed | `main`: `data.documents`, `documents_mix` |
| Repository size | 1 GiB of content in 3 spaces (180 large files, 914 documents, 6,554 cards), on a server of its own without the 50,000 documents above | data directory 1.68 / 1.80 GiB; backup 16.6 / 20.5 s; restore of that backup, from its fetch to the owner's first login, 67.8 / 78.6 s; from a kill to the first read of the restored data 83.6 / 76.1 s | data directory 1.40 / 1.41 GiB; backup 8.3 / 8.3 s; restore to first login 16.0 / 16.0 s; kill to first read 18.7 / 18.1 s | `recovery`: `data`, `f1_backup` `data_bytes` and `wall_ms`, `f2_restore.total_ms`, `f4_rto.total_ms` |
| Concurrent turns, built-in agent | 100 conversations sending one turn at once, with a fake model that answers for about 3 s | 89 / 86 turns ran and **11 / 14 sends were refused with `busy_retry`**; 95th percentile to the first event, of the turns that ran, 12.1 / 17.0 s | all 100 ran; 6.3 / 5.9 s | `main`: `chat` level 100 |
| Concurrent turns, CLI | 80 turns of 2.5 s from 20 people with fake CLIs, under the server's caps of 8 at once and 3 an account | the caps held; **71 / 66 of the 80 turns completed** | the caps held; 80 / 80 completed | `cli-caps`: `cli_caps` |
| Streams | 100 conversation streams open at once, at most 12 a person; and one person opening a 17th | all 100 opened; the 17th was refused with `too_many_streams`; a reader who lost access mid-turn got no further event | the same | `main`: `chat` level 100, `chat.streams` |
| Search corpus | 100,000 passages, each a document of about 1 kB, in 100 more spaces beside the 50,000 documents; full text, by people who each read 10 of those spaces, with a writer in the background | about the last 90,000 written and indexed in 981 / 1187 s; 99th percentile query at 32 queries at once 3.7 / 4.0 s, with an unfinished embedding still pending. **Semantic search did not finish embedding** | written and indexed in 421 / 410 s; 3.0 / 2.0 s, the same. **Semantic search did not finish embedding** | `main`: `search_ladder` rung 100000 `index_build_ms` and `levels`, `failure` |
| Connector backlog, inbound messages | 10,000 messages in 200 deliveries, sent in about 30 s | each written to an app's record once; the last 58 / 85 s after the last delivery; most seen waiting 6,943 / 7,878 | each written once; the last 10 / 11 s after the last delivery; most seen waiting 2,566 / 2,937 | `main`: `inbound_messages.messages` |
| Connector, webhook events | 10,000 signed events, sent one after another at 9 a second, a pace the load tool sets below the route's limit of 600 a minute; **not a backlog** | each stored once and ended once as `ignored` (it named no payment of an app, so no record changed); the last ended within 0.1 s of the last delivery | the same | `main`: `webhook_events.events` |

The server's resident memory, sampled through the `main` run, peaked at 600 / 601 MiB on A and
582 / 585 MiB on B (`server.rss_peak_kib`). The agent runtime's, a process of its own, peaked at
238 / 230 MiB on A and 273 / 279 MiB on B at 100 conversations (`sidecar_rss_peak_kib` of the chat's
100 level). The files hold no figure of the machine's memory as a whole.

### Tested

Each of these ran on both machines, twice, and passed unless the next list says otherwise:

- Reads and writes of documents by 1, 8, 32 and 128 clients on 50,000 documents (`main`,
  `documents_mix`).
- Chat at 1, 5, 10, 25, 50 and 100 conversations at once, the per-person stream cap, a reader losing
  access mid-turn, and the server stopped with `SIGTERM` and with `SIGKILL` while 25 conversations had
  a turn in flight or waiting: every conversation got its answer, some turns started again, and none
  finished twice (`main`, `chat`).
- The CLI turn caps of 8 at once and 3 an account under 80 turns from 20 people: they held in every run
  (`cli-caps`).
- Full-text search at 1,000, 10,000 and 100,000 passages with a background writer, the index's
  catch-up, a removal of access mid-run, and a check of every result's space: none came from a space
  its reader could not read (`main`, `search_ladder`).
- Taking in 10,000 webhook events, each stored and ended once, and writing 10,000 inbound messages to an
  app's records, each once, with replayed deliveries among both (`main`, `webhook_events`,
  `inbound_messages`).
- A backup quiet and under the documents mix, a restore with `-verify`, the guards against a truncated
  archive and a non-empty directory, the recovery point check after `kill -9`, three nights of an
  unreachable repository and a full disk (`recovery`, `f1_backup` to `f5_faults`). Every check that ran
  passed; the verification's `sealed_values` step was `skipped` in all four files, since the synthetic
  data has no sealed value to open.
- An outsider trying to read, list, search, write to and stream what is not theirs, while the scenarios
  of the `main` and `cli-caps` runs ran. No attempt was seen to get through; the `main` runs made
  609,895 / 599,187 on A and 658,248 / 657,609 on B (`isolation`). In these runs the tool counted a
  successful workspace search whose reply it couldn't read as a refusal, and didn't say how many there
  were.

### Failed or not finished in these runs

- **CLI turns on profile A.** 9 / 10 of the 80 turns failed (`turn_failed`), and in run2 4 sends were
  not accepted (3 `agent_not_ready`, 1 `internal`). The caps held. The results count the failures but
  don't keep their cause (`profile-A-run1-cli-caps.json`, `profile-A-run2-cli-caps.json`). In later
  runs on 2 CPUs of another machine every failure was a busy database. The server has been changed since:
  a turn's start tries its session write up to three times, writes wait in a line, and a first turn records
  its folders in one transaction. With all three, six runs in a container with 2 CPUs and 4 GiB on a laptop
  completed all 80 turns each ([load-testing.md](load-testing.md#scenarios)). Profile A has not been run
  again, so its figures here are those of the older commit. Profile B completed every turn.
- **Semantic search at 100,000 passages.** The embedding of the corpus did not finish within the load
  tool's 45 minutes on either machine (`failure: index_timed_out`, `semantic.status` empty), so no
  semantic search was measured at any size (`main`, `search_ladder.semantic`). The full-text figures at
  100,000 passages were taken after that wait gave up, with embedding still pending, so they may be
  slower than full text alone; the runs don't separate the two. The embeddings job has been changed
  since: it lists up to 256 waiting documents at a time where it listed 8
  ([load-testing.md](load-testing.md#scenarios)). The ladder has not been run again on these machines,
  so whether it now finishes on them is not known.
- **One unexplained probe answer.** On profile A's run2 one of the 599,187 attempts got an answer that
  was neither the expected refusal nor a leak (`isolation.unexpected: 1`); the file doesn't keep what
  it was (`profile-A-run2-main.json`). The load tool has since been changed to keep the kind of each such
  answer ([load-testing.md](load-testing.md#isolation-probe)), so a later run would say.
- **Busy refusals on profile A** at 100 conversations ([below](#what-gave-first)). They are the
  server's designed answer, but 11 / 14 of the 100 messages would have had to be sent again.

### Not tested

- The documents mix, chat or the backlogs on more than 50 people, 100 shared spaces and 50,000
  documents, or on more than one workspace: the `large` profile was not run. Only the search ran with
  more documents than that.
- A search by a person who can read more than 10 of the filled spaces, or a space with many more than
  the search's 1,000 documents.
- More than 1 GiB of data, and many documents together with large repositories: the 10 GiB and 50 GiB
  recovery runs were not made, and the documents and the 1 GiB data set were separate runs.
- Semantic search at any size (above), and the changed embeddings job on either machine.
- Scenarios at the same time: chat, search, documents and connectors never ran together.
- A real model or a real CLI: every turn used the load tool's fake model or fake CLI, so a provider's
  latency and limits are in no figure. The CLI turns ran with `-cli-workers local-unsafe`, never in the
  container worker.
- The Compose install, a reverse proxy, TLS and a network between people and the server: the server
  ran as a binary with the load tool beside it.
- A backup host across a network: the repository was on the same machine, so the fetch figure says
  nothing about one.
- Steady load for hours or days: a level of the documents mix or of search ran for about 20 seconds,
  and a chat level sent one turn per conversation.
- A backlog of webhook events, or webhook events that change a record.
- App records beyond the 10,000 that the inbound messages wrote, and people using apps.
- Whiteboards and the other live streams, the agent browser, dictation, spoken replies, paired
  computers, email and push, provisioning and exports under load.
- Any other hardware: ARM, macOS, spinning disks, less than 4 GiB of memory, container limits.

### What gave first

In these runs, on these machines:

- **Latency, on both machines, before any error.** In the documents mix the server took 40–51 writes a
  second on A and 83–106 on B from 1 to 32 clients, about four times as many reads beside them, and
  fell to 24 on A and 38–42 on B at 128, while the 99th percentile write grew to 8–10 s on A and about
  5 s on B; the reads slowed with them, to 7 s on A and about 4 s on B (`documents_mix`). In chat the
  95th percentile to a turn's first event stayed within 3 s on both machines up to 25 conversations; at
  50 it was 5.0 / 8.3 s on A and 3.4 / 3.0 s on B (`chat` levels). SQLite takes one writer at a time
  ([below](#when-the-database-is-busy)), which may be part of the cause; the runs don't show what the
  time was spent on.
- **Busy refusals, on profile A.** At 100 conversations at once 11 / 14 sends were answered
  `503 busy_retry`, the answer to a write that couldn't take the database's write lock in time; at 50
  none were, and B had none at 100. The machines differ in CPU and in disk (A's median fsync was 7.7 /
  6.6 times B's in the `main` runs), and these runs don't separate the two.
- **The inbound messages' queue**, which took 58 / 85 s to empty after the last delivery on A and
  10 / 11 s on B.
- **CLI turns, on profile A**, which failed under the caps for a cause these results don't keep
  (above).

### How the Capacity view shows it

Server admin → Capacity reads the server's own load since it started
([api.md](api.md#get-apiworkspacesworkspacecapacityload)). The load tool measures from outside, so its
latencies are not the view's figures. For each of the above:

- **Latency.** The Load panel shows, for each area of the API, the time bucket that 95% of its requests
  finished in and their average. Documents are in the area `spaces`, reads and writes together with
  everything else of a space, so slow writes, a small share of the requests, can hide behind fast reads.
  How long a turn's first event took is not shown. The counts are since the server started, so a busy
  hour is mixed with the quiet ones before it.
- **Busy refusals.** The Load panel's **Database busy errors** (`sqlite.busy_returns`) counts the times
  the database stayed busy after the five second wait. Some aren't counted, so it is a lower bound. In
  profile A's 100-conversation level it rose by 19 / 26 while 11 / 14 sends were refused (`chat` level
  100, `busy_returns`), and it stayed at zero in every other chat level of both machines.
- **Turns.** The Chats panel shows the replies running and queued, and the coding agents' replies running
  and waiting against the caps of 8 and 3. It doesn't count failed CLI turns.
- **Chat streams are not on the screen.** The panel's live streams are whiteboards, cursors and presence
  only. The conversation streams measured here are in the API's reply (`conversation_streams`) and not
  in the view yet.
- **Backlogs.** The Queues panel shows the integration events and messages waiting, those overdue and
  how long the oldest has waited.
- **What it doesn't show.** The server's memory (the host's samples are not shown yet), the search
  index's progress, and semantic search.

## Per-instance limits

Three settings cap what the whole server does at once. Each is **off by default** (no limit, the
behaviour of every earlier release), is changed by the server's operator in Server admin, with the
host's settings or in the config file ([configuration.md](configuration.md)), and takes effect without
a restart. Each counts for the whole server, never per person; the per-person and per-account caps stay
as they are, and a limit only narrows: it grants no access and lifts no quota, budget or policy.

| Setting | What it counts | A request over it | Suggested value |
|---|---|---|---|
| `max_concurrent_turns` | agent turns running at once, the built-in agent's and the coding agents' together | `429 instance_turns_busy`, before anything is sent; a routine run and an app's agent turn wait and start when a slot frees, never failing or counting toward the routine breaker, and a tool that starts a turn is refused with the same code; after a server start a new turn waits up to 10 seconds for the coding agents' turns that still run to be counted; a routine that waits for its owner's answer keeps its slot, for an hour in all at most | not yet measured |
| `max_open_streams` | open live streams at once, the conversations' and the live resources' (whiteboards, presence) together | `429 instance_streams_full` | not yet measured |
| `search_max_documents` | documents in the search index | the document is left out of the index and a search says `corpus_full` | not yet measured |

What each one does, exactly:

- **Turns.** A turn takes a slot when it is admitted, in the one place every turn is admitted (the
  spending-cap gate that the conversations and the coding-agent accounts both call), and gives it back
  when its reply is settled or refused. A coding agent's turn keeps its slot as long as the worker runs it,
  also while nothing follows it ([budgets.md](budgets.md)). A turn that continues one already running (a switch to another
  account, a continue the runtime already admitted) is counted but never refused. A slot is also given
  back when the turn's spending reservation would have expired (two hours), so a turn lost with its
  process can't keep a slot for ever. Routines, apps and the agent's own tools that start a turn get
  the same refusal as an error; nothing is recorded as sent.
- **Turns after a restart.** With a limit set, a new turn waits after a server start until every coding agent turn
  the database has open is counted and the CLI worker was asked once, for 3 seconds at most, what it still runs. It
  waits 10 seconds at most, whatever fails. So the limit **can be passed for a short time after a restart** when the
  worker or the database doesn't answer: the turns that run are counted as soon as they are found, none is stopped,
  and the next new turn is refused as usual. Without a limit nothing waits.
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
(`_busy_timeout=5000`) used to fail with a generic `500 internal`. It now answers
`503 busy_retry` with `Retry-After: 2`, and the web app says the server is busy and to try again. The
failed request changed nothing: a transaction that had begun is rolled back, and only the wait for the
lock ends in this answer. A request whose own context ended (a closed browser tab) is answered as before,
and a request that never met a busy return keeps `internal`. The mark is per request and is never cleared, so an `internal` failure after a busy return the handler had dealt with also answers `busy_retry`.

The scheduler treats a busy error as transient: the job goes back to pending after five seconds and the
try doesn't count against its limit, so it is never recorded as a failure. The other workers already retry.

A CLI turn's start tries its session write up to three times before the turn fails, and a conversation's
first turn records the folders of all its spaces in one transaction, so it waits for the lock once for them
and not once for each space. On 2 CPUs, 80 turns started by 20 people completed in all of six runs with both
and the line below; with the line but a transaction for each space, two of six runs lost turns, 8 in all.
The runs are few and were made on a laptop, so a burst on a small or busy machine can still make sends
answer `busy_retry` or `agent_not_ready`, or a turn fail
([load-testing.md](load-testing.md#scenarios)).

`sqlite.busy_returns` in the Capacity view's load report counts busy returns, those behind
the `busy_retry` answers included; some aren't counted, so it is a lower bound ([api.md](api.md#get-apiworkspacesworkspacecapacityload)).

The server's own writes wait in a line, first come, first served, and the five seconds count from the moment
a write joins it ([architecture.md](architecture.md#how-writes-wait)). Reads don't wait in it.
What the line changes, for transactions of three small inserts with four readers beside them, as medians of
three runs of four seconds (the slowest write as the range of the three), with no busy refusal in any run:

| Writers | CPUs | 99th percentile before / with the line | Slowest write before / with the line | Transactions a second before / with the line |
|---|---|---|---|---|
| 1 | 16 | 0.13 / 0.13 ms | 8–23 / 8–23 ms | 12,543 / 12,363 |
| 8 | 16 | 18 / 5 ms | 629–829 / 78–80 ms | 7,474 / 9,369 |
| 32 | 16 | 104 / 8 ms | 1,430–1,630 / 246–251 ms | 7,300 / 8,885 |
| 128 | 16 | 629 / 27 ms | 2,721–2,907 / 920–944 ms | 6,586 / 7,101 |
| 1 | 2 | 0.17 / 0.17 ms | 8–10 / 6–7 ms | 10,325 / 10,152 |
| 8 | 2 | 33 / 6 ms | 431–1,031 / 85–98 ms | 5,422 / 7,970 |
| 32 | 2 | 130 / 9 ms | 1,432–1,534 / 256–273 ms | 5,785 / 7,576 |
| 128 | 2 | 1,035 / 111 ms | 3,080–4,204 / 948–964 ms | 4,489 / 6,007 |

The wait is shared instead of falling on a few, so the median write is slower with the line: 3 ms against
0.09 ms with 32 writers and 13 ms against 0.09 ms with 128, on 16 CPUs. The slowest write of a run includes the
opening of its connections. A maintainer ran it on 2026-12-22 on a laptop (AMD Ryzen 9 5900HS, NVMe disk,
btrfs, Go 1.27.5; the 2 CPU rows with the process held to two of its 16 threads). It compares two builds on one
machine and is no size for a server; `BenchmarkOrdinaryWriteContention` ([benchmarks.md](benchmarks.md))
runs the same write.

The database's connection pool has no limit, on purpose: every waiting writer holds a connection, so with a
limit enough of them would hold all of it, and reads and `/healthz` would wait behind them. The number of
writers waiting is bounded by the five seconds instead.

The runs under [Tested profiles](#tested-profiles) were made before writes waited in a line, so their write
latencies and busy refusals are those of SQLite's own wait.

## Recovery: how much can be lost, and how long a restore takes

Two questions an operator asks before trusting a server with real work: how much recent work is gone
if the machine is lost (the recovery point, RPO), and how long until a restored server answers (the
recovery time, RTO). This section answers the first from the code of the backup schedule and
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

With [hourly backups](install.md#every-hour-instead) (`TASKTO_BACKUP_EVERY=1h`) the same code gives these,
with that setting's defaults of 3 retries 5 minutes apart and a timeout of 2 hours (`ScheduleEvery`):

| Situation, with `TASKTO_BACKUP_EVERY=1h` | The most that can be lost, counted from when the newest snapshot began | Source |
|---|---|---|
| Every hour succeeds the first time | 1 hour plus the length of the backup that was running when the loss happened: a few seconds to half a minute for the 1 GiB measured below | `Schedule.Every` |
| An hour's first tries fail and a retry succeeds | the same, plus 5 minutes and the length of the failed try for each one (the defaults allow 3) | `Schedule.Retries`, `RetryEvery`, `next` |
| An hour fails every try | the next hour tries again, so an hour more for each hour that fails. `/healthz/backup` first says `503` 2 hours and 15 minutes after the scheduled time of the last backup that succeeded: 1 hour, plus the 3 retries 5 minutes apart, plus 1 hour (`due_by`). If that backup ended after the next scheduled time, it counts from that later time, so the `503` comes an hour later | `Schedule.dueBy`, `grace` |
| Backups take longer than an hour | each starts when the one before it ends, so up to the length of two backups, which the timeout bounds at 4 hours | `next`, `Timeout` |

These are worked out from the code and its tests with a clock of their own. A day of hourly backups on a
busy server has not been measured.

The retry span is validated: retries times their spacing may not exceed 20 hours (`maxRetryWindow`), or
five sixths of the interval when there is one, so a changed setting moves these figures by that arithmetic
and never past it. A night or an hour the schedule
did not get to, because the machine was off or the container stopped, is backed up as soon as the
schedule runs again (`Schedule.next`). The length of your own backups is a number you can read:
`last_duration_seconds` in `backup-schedule/status.json`, and in Server admin → Updates and backups.

What the schedule does not cover:

- **Anything the repository did not receive.** A backup that failed leaves the last success as the
  newest snapshot. Point monitoring at `/healthz/backup`, which is how a failed night becomes a page
  ([install.md](install.md#every-night-retried-and-watched)).
- **Data outside the data volume.** Only the data volume is backed up; the proxy's certificates, local
  models and the CLI worker's `cli-homes` are not ([install.md](install.md#backups)).
- **Less than an hour.** An hour is the shortest interval the schedule takes. Losing less than that needs
  another way of copying the data, which taskto.ai doesn't have.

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
| Start | the server on the restored directory until it is ready (`start_ms`, or `healthy_ms` in the drill) | 2–7 s for 1 GiB of data on the two measured profiles, F2 and F4 ([results](sizing/results/README.md)) |
| First read | the owner signs in and reads (`serve_ms`) | 0.10–0.26 s on the two measured profiles, F4 ([results](sizing/results/README.md)) |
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
- **Removals made after the backup are made again from the removals log.** With the log, the members
  removed, accounts disabled and accounts purged after the backup lose their access again. Without it
  (`-without-removals-log`), a purged account is a live one, and those removals have to be made again by
  hand. A new machine takes the copy the newest backup carries, so what is left to do by hand is what was
  removed after the last backup, at most the data-loss window above
  ([install.md](install.md#the-removals-log), [data-retention.md](data-retention.md#what-deletion-does-not-reach)).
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
read of the restored data 76–84 s on A and 18–19 s on B (`f4_rto.total_ms`). Those are the figures of that data size on that
hardware, with no backup host across a network and no time to notice or to get a machine. They were measured
before a restore read the [removals log](install.md#the-removals-log), so that step is in none of them.

**A whole recovery on a new machine**, by the [recovery runbook](recovery.md), was practised once, on
2026-12-22: a rented VM with 4 dedicated vCPU and 16 GB, 2.1 GiB of synthetic data (1 GiB of files and
2,000 documents), and a backup archive of 2.07 GiB. An agent ran the steps back to back.

| Runbook step | Time |
|---|---|
| 1 and 2. Decide, and stop the old server with proof | a few seconds: the old machine had been deleted |
| 3. Prepare the new machine | 1 min 42 s |
| 4. Fetch the backup | 2 min 33 s, 144 s of it the transfer, at about 124 Mbit/s |
| 5. Restore, with `-verify` | 22 s |
| 6. Start, and check in private | 34 s |
| 7. Move the address | 53 s |
| **Until people can work** | **6 min 48 s**, the pauses between steps included |
| 8. Finish: the first backup, updates and the drill | 4 min 20 s, 143 s of it the drill's own fetch |

The fetch depends on the link to the backup host: with the repository on the same machine it took 47 s.
Not in these times: noticing, getting a machine (about 30 s there), the time a person needs to decide,
look around and tell people, and a DNS change. The practice used a stand-in for the reverse proxy, with
no real domain or certificate.

Not yet measured: the 10 GiB and 50 GiB runs, which the load tool names for a person to start on a
described machine ([load-testing.md](load-testing.md#backup-and-restore)). Until they are, a larger
server's RTO and backup duration are the ones its own drill gives.
