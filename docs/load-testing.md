# Load testing

`taskto-load` measures a taskto server from outside. It drives the HTTP API only: the
load code imports no Go package of the server, and the server never links it. The one
exception is the fake CLI of `-scenario cli_caps`, which runs in-process from the tool's own
binary on unix, so `cmd/taskto-load` links `internal/cliworker` and what that needs, kept to an
explicit list by a test in `cmd/taskto-load`. It starts a server of its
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
`-search`, `-large`, `-search-rungs` (the ladder's rungs in passages, rising, the first at least 100: `-search-rungs 1000` is one rung; refused with `-large`), `-search-catchup`, `-out`, `-bin`, `-commit` (lowercase hexadecimal, 7 to 64 digits; anything else is refused),
`-chat` with its `-chat-*` flags (see Chat below), `-agent-entry` (the built agent runtime, one flag for `-chat` and for `-scenario cli_caps`),
`-webhook-events` (0 by default, which leaves the webhook backlog out; see Scenarios),
`-webhook-send-timeout` (how long the sending may take, default twice the paced time plus five
minutes), `-inbound-messages` (0 by default, which leaves the inbound message backlog out; see
Scenarios) and `-server-flag` (an extra flag for the server it starts, repeatable, as `-name` or `-name=value`;
`-addr`, `-data-dir` and `-insecure-cookies` are the tool's and refused). The results record a
server flag by its name only, never its value. `-scenario` picks `documents` (the default) or
`cli_caps`, which takes `-disposable-host` and `-agent-entry` (see the scenario below) and starts a server
of its own. It refuses `-url`, `-webhook-events`, `-inbound-messages`, `-search` (so `-search-rungs` too) and `-chat`.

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

**CLI turn caps** (acceptance test B3, `-scenario cli_caps`): 20 synthetic users connect a fake
Claude Code account each, and every user starts 4 conversations. The first user's 4 turns start at
once on an otherwise idle server, which exercises the cap of 3 turns per CLI account
(`cliworker.Worker.acquire`); then the other 19 users' 76 turns start at once, which exercises the
cap of 8 running turns on the server. The fake CLI is the tool's own binary run under the name
`claude` (`internal/cliworker/clitest`, unix only, never linked into the server), sleeps 2.5 s per
turn and records, in a directory of its own, how many fake turns were running when it started and
how many of them were on the same account. The run passes when no more than 8 ran at once and no
more than 3 on one account, when both caps were actually reached (a run that never queued proves
nothing), and when every accepted turn completed. A turn ends as `completed` when its prompt
comes back in an assistant message; as `failed` as soon as its conversation's `cli_turn` tool
result is marked as an error (the server's own marker, read from the conversation's entries,
never guessed from the text of a message, since a queued turn's "waiting for another turn to
finish" notice is also an assistant message); and as `lost` when neither has happened after 3
minutes. A `failed` turn fails the run with the code `turn_failed`, kept apart from the caps
verdict, and a `lost` turn fails it too. Each failed turn is also counted under a closed reason in
`failed_codes`, which the tool works out from the text of that tool result and never keeps:
`database_busy` (the database's write lock was not free in time), `worker_refused` (any other
refusal of the turn's start), `server_unreachable`, `no_answer`, `internal`, `usage_limit`,
`login_required`, `tools_not_ready`, `cli_failed` (the CLI itself ended with an error) and `other`
for a text none of these match; the codes add up to `failed`, or the run fails. A send the API refuses with a closed 4xx code is
`refused`, with the code in `refused_codes`; any other send that is not accepted (a 5xx, a 4xx
with no code, a network error) is `send_failed`, with its code in `send_failed_codes`, and fails
the run with `send_failed`. After the run the gauge is checked: no gauge file at all, or a
running file left behind by a killed turn (`gauge_stale`), fails it with the cause named.

This scenario needs the agent runtime (Node and `agent/dist/index.js`, built with
`pnpm --filter @taskto/agent build`) and starts the server with `-agent`, `-agent-entry` and
`-cli-workers local-unsafe`. **Warning:** in `local-unsafe` every user's CLI runs as the server's
own operating-system user and can read other users' CLI logins and the server's data, `server.key`
included. The scenario therefore runs only when the tool is given `-disposable-host`, which says the
machine is thrown away after the run; without it the tool prints a line saying the scenario is
skipped and starts nothing. Neither the install nor the Compose files ever set `local-unsafe`. A
host with passwordless `sudo` makes the server refuse to start agents; on a disposable host add
`-server-flag=-unsafe-privileged-agents`, the development switch, only there. The profile needs at
least 20 users (`small` or larger), and `-clients` and `-duration` are refused.

```sh
bin/load/taskto-load -bin bin/load/taskto -scenario cli_caps -disposable-host \
  -agent-entry agent/dist/index.js -profile small
```

On 2 vCPU, with the tool on the same machine, this scenario is close to what the host can do at once.
A turn's start copies the user's readable spaces into the conversation's working folder: one write
transaction records the folders of all the spaces, and another each file (about 200 rows with `small`).
With the CPUs full, a transaction can hold SQLite's one write lock many times longer than on an idle
machine, because the server loses the CPU in the middle of it: in a run diagnosed before writes waited in
a line, recording the files held the lock for about half of the burst. The server's writes now wait for the
lock in a first-come line ([architecture.md](architecture.md#how-writes-wait)), each for up to five seconds.
The write that records the turn's session is tried up to three times and joins the end of the line again
each time, so it fails the turn with `database_busy` only when it gets no turn in any of them. A working
folder that can't be recorded in time doesn't fail the turn, which then runs without the folder; this
scenario doesn't count those. A send can also be refused, which is the expected answer to an overload:
`busy_retry` when its own write waits more than five seconds for the lock, and `agent_not_ready` when the
send's 20 seconds to admit a message run out, whether in the database or in the agent runtime. Both answer
`503` with `Retry-After`, and either fails the run as `send_failed`. An `internal` here is a bug, not
overload.

What the line and the single transaction for the folders change was measured on 2026-12-22, on a laptop
(AMD Ryzen 9 5900HS, NVMe disk, Go 1.27.5) and not on a sizing machine: one new container per run, limited
to 2 CPUs and 4 GiB, with the `small` profile, the three builds taking turns, six runs each. Each run has
80 turns from 20 people:

| Build | Turns completed, run by run | What the others were |
|---|---|---|
| Before the line (`33e074b1`) | 79, 79, 77, 80, 76, 75 | 14 sends not accepted (`busy_retry`), no failed turn |
| With the line (`38094c3b`) | 79, 73, 80, 80, 80, 80 | 1 send not accepted (`busy_retry`), 7 failed turns (`database_busy`), all in the run with 73 |
| With the line and one transaction for the folders | 80, 80, 80, 80, 80, 80 | none |

The caps of 8 and 3 held in every run and no turn was lost. A run started only once the machine's load
average was under 4, but other work ran on it during some runs of every build, the one with 7 failed turns
among them. In an earlier series on the same day, on the busier machine, the first two builds had five runs
each: 384 of 400 turns completed before the line (6 failed, 10 sends not accepted) and 395 with it
(2 failed, 3 not accepted). Six runs are few, and the difference between the last two builds is small and
comes mostly from one run, so they don't show that a turn can no longer fail this way. What is certain is
the work saved: a first turn waits for the write lock once to record its folders, where it waited once for
each space.

**Webhook backlog** (acceptance test D1, events; off unless `-webhook-events N` is given):
the run makes one Stripe integration in the workspace with the fake provider's test key and a
webhook secret of its own (`internal/integrations/testprovider`; CI never calls a real provider,
and the tool, not the server, links it), then sends `N` signed `checkout.session.completed` events
through `POST /hooks/{public_id}`. Each event is a new provider event whose amount is its
number, so it can be told apart in the list. The route allows 600 requests a minute per client
address and per integration, and the tool keeps to it: it posts every 111 ms (540 a minute),
sends every 100th event twice, as a provider that delivers at least once does, and on a `429`
waits the `Retry-After` and sends the same event again. It does not spoof forwarded addresses
and a server it starts is not given `-trusted-proxies`, so the drain is slow and honest:
10,000 events take about 19 minutes and 100,000 about 3 hours. 10,000 is the scenario's size
(`make load LOAD_ARGS="-webhook-events 10000"`); 100,000 is a long manual run, never part of
the default. The events refer to no payment of any app, so the event worker ends each as
`ignored` (`integration_event_ref_unknown`), which measures taking, leasing and ending events,
not an app's records.

The integration's name and webhook secret are new for every run (no two integrations may share a
secret, so a fixed one would make the second run against the same workspace fail with
`integration_name_taken` or `integration_webhook_secret_reused`, which are the scenario's
`failure` codes if they happen anyway), and the tool removes the integration when the scenario
ends, `integration_removed` saying whether it did; one it could not remove stays in the
workspace, with its events, for an admin to remove.

A server the tool starts gets `-public-url=http://127.0.0.1` unless `-server-flag` sets one
(`-public-url` or `-public-url=…`, compared by its exact name), because the hook's address comes
from the integration's `webhook_url`. That holds for every run with `-webhook-events` or `-inbound-messages` above 0,
so the documents levels of such a run also run against a server whose public URL is loopback
(it changes the links the server writes, not what the levels measure). With `-url`, a server
with no public URL ends the scenario with `failure: no_public_url`.

A post whose answer never came (a timeout or a closed connection) is sent again, the same event,
which the server stores once, up to 20 tries, like a `429`. The sending has a deadline
(`-webhook-send-timeout`): a route that keeps rate limiting the address cannot hold the run, which
ends the sending with `failure: send_timed_out`.

When the last event is sent, the tool polls `GET …/integrations/{id}/events?state=pending` and
`running` every second, up to 30 minutes, then lists every event of the integration (100 per
page) and checks it against the provider's own delivery log, the `testprovider` sender's
record of what was answered `2xx`: every event was accepted (`not_accepted`, the requested events
minus the accepted ones; an event refused, rate limited out of its 20 tries or never answered
counts), every accepted event is stored once (`missing`, `repeated`), nothing is stored that was
neither accepted nor left unanswered (`unknown`), nothing is still `pending` or `running`
(`undrained`) and no event ended `failed` (`failed`). An event whose answer never came and that
the server stored anyway is `unanswered`, not `unknown`, and still counts in `not_accepted`.
Any of them fails the run with a non-zero exit code after the results are written.

**Inbound message backlog** (acceptance test D1, messages; off unless `-inbound-messages N` is given):
the run makes a real messages integration, a WhatsApp one (`meta`) that needs no provider and
no network: its access token is a made-up string, its webhook secret and phone number id are new for
every run, and the tool only signs bodies with that secret (`X-Hub-Signature-256`). It creates a
shared space and an app in it that declares a `messages` slot (the sender's address and the text go
into two fields of its collection), asks for the slot's approval, approves it as the admin with the
space allowed, and publishes the app, all through the API an admin uses. Then it sends `N` messages
through `POST /hooks/{public_id}` as WhatsApp deliveries of 50, each message a new provider message
id from a sender whose number is its own index. The pacing is the webhook backlog's: one post every
111 ms (540 a minute, under the route's 600), every 20th delivery sent twice as a provider that
delivers at least once does, a `429` waited out and the same delivery sent again, an unanswered post
sent again up to 20 tries, and the same send deadline. 10,000 messages are 200 deliveries and take
about half a minute to send; the drain is the message worker's. 10,000 is the scenario's size
(`make load LOAD_ARGS="-inbound-messages 10000"`); a larger number is a manual run. The first posts
may meet the last `429`s of a webhook backlog that ran just before it from the same address, which
the pacing waits out like any other.

No HTTP read of the message queue exists, so the app's records are the count. Each is read back
through the app's records query, 200 to a page, and its sender's number gives the message's index;
the query's `total` must equal the number of records read, or the run fails with
`records_total_mismatch`.
The tool polls the load route (`GET …/capacity/load`) every second, up to 30 minutes, until the
`integration_messages` queue has nothing pending or running (a sample that cannot be read is
tried again, never taken for an empty queue, and `undrained` comes from the last sample that was
read; with the route but no queue gauge the count of records stands in), then checks: every message was
accepted (`not_accepted`, the requested messages minus those in a delivery answered `2xx`),
every accepted message is one record (`missing`, `repeated`), no record is of a message that was
neither accepted nor left unanswered (`unknown`), and the queue ended empty (`undrained`). A message
that ended `failed` or `ignored` is a record that is not there, so it is `missing`. The replayed
deliveries prove the queue's own de-duplication on `(integration_id, provider_message_id)`: the
second copy adds no row. They do not test the app writer's idempotency by message id, which
a retry of a half-done message exercises and this scenario does not force. A drain that does not
finish is `drain_timed_out`. Any of them fails the run with a
non-zero exit code after the results are written. The load route's gauges give the queue's
`queue_peak_pending`, `queue_peak_running`, `queue_peak_overdue` and the longest an overdue
message waited (`lease_lag_max_seconds`, the queue's `oldest_due_seconds`), sampled every second
(`gauge_samples`; `queue_truncated` says the gauge's scan limit made a peak a lower bound), and
`busy_returns`, the SQLite busy returns counted between the start and the end of the scenario.
The number of retries of a message is not readable without a queue read, so `retries` is always in
`not_measured`; `lease_lag` and `busy_errors` are added when the route or its queue gauge is
missing, and their figures are then not measurements. The queue gauge is the server's, not the
scenario's: on a server that is kept (`-url`) other messages integrations of any workspace add to
the drain and to the peaks.

The app's records are also queued for the search index (`search_record_queue`). That index is
filled by the same loop as the documents' (`syncLoop` runs a space's document sync and then the
records' sync in one goroutine) and writes through the same lock, so 10,000 fresh records would
make a search ladder that ran next measure its build and catch-up times against a busy index.
The documents count and `pending` of `GET …/search/settings`, and so `index_surplus`, count
documents only and would not show it. So after the drain the scenario polls the space's record
search (`GET …/spaces/{space}/search/records?q=load&limit=1`) every second until its reply is not
`incomplete`, which means the records' queue holds nothing for that space; a poll syncs a bounded
number of records itself, so the wait includes work the poll starts. `index_after_drain_ms` is
how long that took, and not finishing in the drain's 30 minutes is `records_index_timed_out`.

When the scenario ends the tool removes the integration. An integration that an approved app uses
cannot be removed (the approval keeps it), so the tool switches it off instead and says so
(`integration_removed` false, `integration_disabled` true); the app and its space stay in the
workspace, with the messages' records, for an admin to remove. A server the tool starts gets a loopback public URL as for the webhook backlog.

**Chat** (`-chat`, acceptance tests B1, B2 and B4): concurrent conversations through the real agent
runtime with a fake model, so no provider, key or CLI login is involved. The tool starts a fake
OpenAI-compatible model on a loopback port of its own (`fakemodel.go`: a scripted reply of
`-chat-events` events, each after `-chat-delay`, and no secret: the account's key is a fixed fake
string), adds it as the workspace's provider account, and starts the server with `-agent` and
`-agent-entry`. It needs Node.js 22 or newer and the built agent runtime
(`pnpm --filter @taskto/agent build`, then `-agent-entry agent/dist/index.js`); without either the
run stops before it starts a server and says which is missing. The sidecar refuses to start beside a
user who can become root, which a developer machine often is: on a machine that is thrown away or
used only for this, add `-server-flag=-unsafe-privileged-agents`; a server that exits before it is
listening is that refusal, or any other start failure.

`-chat` starts the whole server with the agent runtime, so the documents scenario and the webhook
backlog run beside a sidecar too, and their numbers are not those of a server without one. The
results say so (`server.agent_runtime`, and `-agent` and `-agent-entry` in the settings' flag
names). When one run's scenarios share a server they run in a fixed order: documents, then the
webhook backlog, then the inbound message backlog, then chat, then the search ladder.

```sh
make load LOAD_ARGS="-profile small -chat -agent-entry agent/dist/index.js"
```

- **Ramp (B1).** For each level of `-chat-levels` (default `1,5,10,25,50,100`), that many
  conversations are made, spread over users who own at most 12 each (the stream cap is 16), each
  user opens the conversation's event stream, and when every stream is open all of them send one
  turn at once. The ops are `create`, `stream`, `send`, `first_event` (from the send to the first
  event on the stream) and `completion` (from the send to the answer, polled every 200 ms through
  the submission's reply status, so its resolution is that interval; a turn with no answer is the
  code `no_reply`, one not finished in two minutes `timeout`). Each level also records the peak
  resident memory of the server and, apart, of its children (the agent sidecar), sampled every
  250 ms, and `busy_returns`, the SQLite busy returns the load route counted during the level
  (`null` when the server has no such route, never zero). The first event is the assistant's
  first output on the stream, never the echo of the user's own message. The 200 ms polling of the
  reply status is itself load, one request per conversation five times a second, and is part of
  what the server carries while it is measured. The ramp is cumulative: the levels run in order
  on one server, and each starts with the conversations, data and memory the earlier levels left.
  A failed operation, a timeout included, counts in the percentiles at the time it took, so a
  level with errors is not read from its percentiles alone.
- **Streams (B2).** Ten conversations are shared with `-chat-readers` readers, of whom
  `-chat-viewers` open a stream on each and watch one turn pass (`stream_open`,
  `viewer_first_event`). The first reader of the first conversation then loses access mid-turn:
  `leaked_events` counts what its stream still received more than half a second later (it must be
  `0`), `lost_stream_ended` and `lost_denied` that the stream ended and the conversation answers
  `404`, and `lost_during_turn` that the loss happened at least a second before the turn ended,
  without which the check proves nothing (the run refuses a turn, `-chat-events` × `-chat-delay`,
  of less than three seconds, 30 events of 100 ms by default, while the streams or the restart are on:
  turn them off with `-chat-viewers 0` and an empty `-chat-restart`). The viewers' first event is the
  assistant's first output, as in the ramp, and a viewer that saw none records the time it waited
  with the code `timeout`. A user with 16 streams open then opens a 17th:
  `cap_opened` must be `16`, `cap_code` `too_many_streams`, and `cap_reopened` that closing one
  frees a place (the server frees it when it sees the connection close, so the tool tries again
  every 50 ms for up to 5 seconds while the answer is still `too_many_streams`). A broken guarantee fails the run after the results are written.
- **Restart (B4).** `-chat-restart` (default `term,kill`; empty leaves it out) runs the restart once
  for each signal: 25 conversations send a turn, and when half of the fake model's replies have
  started the server is stopped with `SIGTERM` (the drain) or `SIGKILL` and started again on the
  same data directory and port. `recovery_ms` is the time from the stop to `/healthz/ready`. Every
  turn whose send was not acknowledged is sent again with its request id, and then every
  conversation's submission is polled up to 90 seconds: `replied`, `unanswered` (a terminal state
  with no answer) and `unsettled`. Every request is then sent a third time with the same request id,
  which must answer the same submission (`retry_new_submission` must be `0`), and the fake model's
  counts say what ran: `turns_started` (a turn the stop interrupted may start again, as
  `turns_restarted`), `turns_completed` and `repeated_turns`, the turns it finished more than once,
  which must be `0`. The isolation probe is paused only while the server is down and starts again as
  soon as it is ready. The restart proves what it claims or fails the run, after the results are
  written: `recovered` (the server came back), `replied` equal to the conversations with no
  `unanswered` or `unsettled` one (a conversation lost for good is `unsettled`),
  `in_flight_at_stop` above zero (the turns the fake model had started and not finished when the stop
  was sent) and `wait_expired` false (the half of the replies had started before the 90 second wait
  ended).

The isolation probe also tries a conversation of its own owner throughout: the outsider's read of
it, of its messages and of its event stream must all be refused. The first run's numbers are the
baseline for the pass lines, which are not set here.

**Search ladder and access** (acceptance tests C1 and C2, `-search`, after the documents mix, the webhook backlog, the inbound message backlog and chat, and
with the isolation probe running beside it): the scenario makes its own 100 synthetic spaces, a
probe user for each ten of them (so each probe user reads exactly 10 and none reads another's),
and fills the ladder of 1k, 10k and 100k passages (a passage is one indexed Markdown document of
about a kilobyte; `-large` adds 1M), a rung at a time, spread over the spaces. Per rung it
records the fill time, the index build time (from the first write until the index holds every
document, read from `GET …/search/settings`), the full-text latency at 1, 8 and 32 concurrent
queries with a writer committing in the background (`search`, `search_marker`, `search_denied`
and, with semantic search on, `search_hybrid`), and the catch-up time of `-search-catchup`
commits (default 200). At the top rung the tool starts an offline fake embeddings endpoint on
loopback, adds it as the workspace's embeddings model, and every space but the last consents to
exactly that endpoint (the scenario checks the consent names it); the last space holds a sentinel
word, and the run fails with `embedded_without_consent` if that word ever reaches the endpoint.
`semantic` records the server's resident memory before and after the vectors are loaded, next to
the `-search-vector-cache` it was started with (`vector_cache_cap_bytes`, 0 for the default, -1
for off; pass it as `-server-flag=-search-vector-cache=64MiB`), the embedding requests and
inputs, and the time to embed (`embed_ms`). How far the embeddings job got is
`pending_at_start` (the documents waiting right after the last consent), `pending_at_end` (those
still waiting when the wait ended) and `embedded_documents` (the difference), each left out when
the tool could not read the index's state at that moment, never an older reading; when the wait
reaches its 45 minutes, `status` is `timed_out`, `embed_ms` is the time waited and the run fails
with `index_timed_out`, so the three say how far it got. `semantic.rss_measured` is `false`, and
the two readings are left out, when the server's resident memory could not be read (`ps` failed),
never reported as 0. With `-url` the endpoint is on the generator's loopback and the server cannot
reach it, so `semantic.status` is `skipped_external_server`.

What to expect of the wait was measured apart from the harness, by a probe that ran the embeddings
job alone, inside a test process, against a fake endpoint that answers at once, on a 16-core
workstation shared with other work. With 100,000 one-passage documents waiting it embedded 232 a
second under a load average of 45 to 75 and 304 a second under one of 19 to 40, so all of them in
7 minutes 11 seconds and 5 minutes 29 seconds. About 30% of that was listing the waiting
documents, which reads the whole index each time; a listing serves up to 256 documents. When a
listing served 8, a 4-minute sample at that size, under a load average of about 67, ran at 15 a
second, 96% of it listing. That is the likely reason the measured runs of 2026-12-21 did not
finish in 45 minutes; the ladder has not been run again on those machines, so it is not
confirmed. The 1M rung of `-large` will probably still run out of time: a listing grows with the
index and so does the number of them, which is an estimated 3 to 3.5 hours of listing alone.

Every query is checked, and one in four also follows its `next_offset` for two more pages: each
result's space must be one of the 10 its user reads, a marker word of a space the user does not
read must find nothing, and a marker word of a space the user reads must find something, so a
check that cannot fail fails the run (`inert`, `control_failed`). A run where more than 1% of the
queries fail is `search_errors`, and one where the semantic phase counted no reply of mode
`hybrid` is `semantic_inert`. So that a slow machine is not judged on too few queries, the last
level of the last rung goes on past its duration until 300 queries have run in it, for two minutes
at most; its `duration_ms` says how long it took, and its percentiles are of all of it. Mid-run in the last level, an extra user is removed from one of its
spaces and then searches again. Before the removal the scenario writes a control document into
that space (the marker word, and the common word `term0x` five times), and with semantic search
on, one that the fake endpoint refuses to embed, so the space has a pending document: the removed
user's hybrid search must show a pending count of 1 or more and the `term0x` search must find the
space's results, or the run fails with `removal_control_failed`. After the removal the space's
marker finds nothing, none of the pages that follow holds a result of it, no full-text or hybrid
reply carries a pending count (and some are hybrid), and a search scoped to the space is refused;
a reply that is not `200` is `removal_check_failed`. The failure codes are `leak`, `control_failed`,
`search_errors`, `semantic_inert`, `inert`, `removal_not_run`, `removal_failed`,
`removal_control_failed`, `removal_check_failed`, `removal_leak`, `embedded_without_consent`,
`consent_endpoint_mismatch`, `semantic_setup_failed`, `semantic_teardown_failed`,
`index_timed_out`, `fill_failed` and `setup_failed`; the run writes its results and exits
non-zero. `index_surplus` of each rung is how many documents the index held beyond the ones the
scenario wrote, counted when no writer runs (information, not a failure). The count is of
documents: the inbound message backlog's app records are indexed by the same loop, so that
scenario waits for them to be indexed before it ends and the ladder starts with an idle index.

The scenario runs after the documents mix, the webhook backlog, the inbound message backlog and chat and leaves its 100 spaces, its probe users and its
corpus on the server, so on a server that is kept (`-url`) it is the last thing a run does; the
fake endpoint is gone when it ends, so at its end it turns semantic search off again (every
space's consent, the workspace's embeddings setting and the provider account, through the same
routes), and a later scenario never meets an endpoint that is not there. The in-package
benchmarks of `internal/search` ([docs/benchmarks.md](benchmarks.md)) measure the same ladder
without HTTP; this measures it through the server's routes, sessions and access checks. The
corpus of 100k takes minutes to fill and 1M much longer: run it on named hardware, never on a
shared runner.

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
violation. Any other answer, a timeout or a network error is `unexpected`, and so is a workspace
search answered `2xx` with a body the probe can't read and no result in it: it is never counted as
denied. The kind of each is counted in `unexpected_codes`. The results are written, and then the
run fails with a non-zero exit code on a violation, on any unexpected answer, and when the probe
made no attempt or no denial at all. An attempt cut off by the end of the run is not counted.

## Reading the results

The file is JSON, `format` 1:

- `hardware`: the six fields `make bench` prints, under the same names (`cpu`, `cpus`, `memory`
  as `<MiB> MiB`, `os` as the system, kernel and architecture, `go` as the Go version with its
  system and architecture, and `commit`; the harness records no `+dirty` mark, and a value it
  can't read is `unknown`) ([docs/benchmarks.md](benchmarks.md)), then the kind of disk (on
  Linux, whether any block device is rotational, leaving out loop, RAM, zram and optical drives,
  such as the empty virtual CD-ROM a cloud VM has; `unknown` elsewhere), the median and 99th
  percentile of 64 `fsync` calls in the server's data directory (or the temporary directory
  when targeting a server), the container's cgroup limits, the Node version, the server's
  version and the settings that differ from the defaults (flag names only). `hardware_of` says
  whose machine the block describes: `server_and_generator` when the tool started the server on
  the same machine, `load_generator` with `-url`, where the server's own hardware is not
  measured. A number is quoted with this block, and one that needs named hardware names it and
  who ran it. A test runs the bench script and fails when the results lack one of its fields or
  differ in the value of `cpu`, `cpus`, `memory` or `os`.
- `readiness`: how long the tool waited and the `failed` names.
- `data`: how many users, spaces and documents were made.
- `scenarios[].levels[]`: for each client level, `ops.read` and `ops.write` with `count`,
  `errors`, `error_codes` (the API's closed codes, `http_<status>` for a reply without one,
  and `timeout`, `network` or `canceled` for none), `p50_us`, `p95_us`, `p99_us`, `max_us` in
  microseconds, and `per_second`. Latency counts every request, failed ones included.
- `scenarios[]` named `webhook_events`: `levels[0].ops.webhook_post` is the posts' count, errors
  (`webhook_rate_limited` counts the `429`s) and latency, and `events` holds `requested`,
  `accepted` (events answered `2xx`), `not_accepted`, `unanswered`, `duplicates_sent`,
  `rate_limited`, `stored`, `states` (a count per event state), `missing`, `repeated`, `unknown`,
  `undrained`, `failed`, `exactly_once` (true only with every count above at zero and no
  `failure`), `integration_removed`,
  `send_ms`, `drain_ms` (from the first post until nothing is pending or running),
  `drain_after_send_ms`, the retries from each event's `attempts` (`retried_events`,
  `extra_attempts`, `max_attempts`), `process_p50_us`, `process_p95_us` and `process_max_us`
  (from received to processed; a time that does not parse is counted in `latency_unparsed`, and
  when none parses, `process_latency` is in `not_measured` and the three are not a measurement),
  `posts_per_minute_cap` and `not_measured`: `lease_lag` and `busy_errors` are listed there until
  the operator's load route reports them, and a `failure` code (`no_public_url`,
  `integration_create_failed`, `integration_name_taken`, `integration_webhook_secret_reused`,
  `send_timed_out`, `events_not_accepted`, `events_list_failed`, `drain_timed_out`) when it did
  not run to its end.
- `scenarios[]` named `inbound_messages`: `levels[0].ops.message_post` is the posts' count, errors
  and latency, and `messages` holds `requested`, `batch_size`, `deliveries`, `accepted` and
  `not_accepted` (in messages), `unanswered`, `duplicate_deliveries`, `rate_limited`, `records`,
  `missing`, `repeated`, `unknown`, `undrained`, `exactly_once` (true only with every count above
  at zero and no `failure`), `send_ms`, `drain_ms`, `drain_after_send_ms`, `gauge_samples`,
  `queue_peak_pending`, `queue_peak_running`, `queue_peak_overdue`, `lease_lag_max_seconds`,
  `queue_truncated`, `busy_returns` (null when the route is not readable), `not_measured`,
  `integration_removed`, `integration_disabled`, `posts_per_minute_cap` and a `failure` code
  (`no_public_url`, `integration_create_failed`, `integration_name_taken`,
  `integration_webhook_secret_reused`, `messages_setup_failed`, `send_timed_out`,
  `messages_not_accepted`, `records_list_failed`, `records_total_mismatch`, `drain_timed_out`,
  `records_index_timed_out`) when it did not run to its end; `index_after_drain_ms` is the wait for
  the records' search index.
- `server`: whether the tool started it, `start_failure` (a closed reason, only when it did not
  start), the peak resident memory in KiB it sampled every half
  second (only for a server it started), and the numeric fields of the operator's load route,
  `GET /api/workspaces/{workspace}/capacity/load`, when the server has one.
- `scenarios[].chat` (with `-chat`): `levels` (the ops above, plus `server_rss_peak_kib`,
  `sidecar_rss_peak_kib` and `busy_returns`), `streams` and `restarts`, with counts, durations and
  closed codes only (the fake model's counts are summed, never listed per turn). `setup_failure` is a closed code (`fake_model`, `provider`, `users`,
  `probe_conversation`).
- `scenarios[].cli_caps` (the CLI caps scenario only): `users`, `turns`, `accepted`, `refused` and
  `refused_codes`, `send_failed` and `send_failed_codes`, `completed`, `failed` and `failed_codes`, `lost`, `turn_ms`, `peak_running` and `peak_per_account`
  as the fake CLIs saw them, and the caps they are held to (`max_running`, `max_per_account`). Its
  level has `send` (the request that starts a turn) and `turn` (from the request to its answer) in
  the same latency fields as above.
- `isolation`: the probe's `attempts`, `denied`, `violations` and `unexpected`, and
  `unexpected_codes`, the unexpected answers counted by kind the way `error_codes` counts an op's
  errors: the reply's `code` when its body has one, `http_<status>` for a reply without one,
  `timeout` or `network` when no reply came or its body was cut off, whatever its status, and
  `decode` for a workspace search answered `2xx` with a body that can't be read. A `code` is
  checked for its shape, as in `error_codes`, not against the API's list: one that is not 1 to 64
  lowercase letters, digits and underscores is `other`. No other text, path or content of the
  answer is kept, and the object is `{}` when there was no unexpected answer.

The file has no free text: strings are closed codes, the profile name, the hardware block and
flag names, the commit as hexadecimal digits, and every string is limited to letters, digits and
a few separators. No document, name, address, path or flag value is in it.

## The nightly smoke

`.github/workflows/load-smoke.yml` runs a small load every night (03:17 UTC) and on demand
(`workflow_dispatch`) on a GitHub-hosted `ubuntu-24.04` runner, so a regression in contention,
search or chat shows up the day it merges. It has no `pull_request`, `push` or `merge_group`
trigger, so it is not a required check and never blocks a pull request, the merge queue, a
release or an update; a failure turns that run red and opens nothing. It has `contents: read`
and no secret, it uses no self-hosted runner, and it sends nothing out of the runner but its
artifact.

What it runs, with the server built without the web app and the agent runtime built for chat:

```sh
make load LOAD_ARGS="-profile smoke -clients 1,8 \
  -chat -chat-levels 1,5,10 -chat-restart term,kill -agent-entry agent/dist/index.js \
  -search -search-rungs 1000 -search-catchup 50 \
  -server-flag=-unsafe-privileged-agents"
make load-recovery LOAD_ARGS="-data-gib 0.25 -out bin/load/results-recovery.json"
bin/load/taskto-load check -results bin/load/results-smoke.json \
  -recovery bin/load/results-recovery.json -limits cmd/taskto-load/smoke-limits.json
```

That is the documents mix at 1 and 8 clients, chat with the fake model and the real agent
runtime (the ramp, the streams and the restart with `SIGTERM` and `SIGKILL`), and one rung of
the search ladder with the access checks and a member removed mid-run, a few minutes in all. The
hosted runner's user has passwordless sudo, which the server refuses to start the agent runtime
beside, so the run passes `-unsafe-privileged-agents`, the development switch the web end to end
tests use; the fake model runs nothing as that user. Run it on your own machine only if it is
thrown away: the same command works with `-server-flag=-unsafe-privileged-agents` left out where
the user cannot become root.

Then the restore scenario ([Backup and restore](#backup-and-restore)) runs on a synthetic data set
of 256 MiB (`-data-gib 0.25`) with the real `restic`, a release binary the workflow downloads and
checks against the sha256 sum it pins, the same version and sums as the CI job "Append-only backup
and restore". It writes its own results file, `results-recovery.json`, with the hardware block of
the runner and, for the nightly run, the figures the limits bound: `data` (`spaces`, `documents`,
`large_files`, `cards` and `bytes`), `f1_backup.wall_ms` (the time of the backup of the quiet
server), `f2_restore.restore_ms` (writing the archive into an empty directory) and
`f2_restore.healthy_ms` (the fetch, the restore with verify and the start until `/healthz/ready`,
summed). The scenario is not a sizing profile: a hosted runner's disk and CPU vary, its restic
repository is on the same machine, so its fetch says nothing about a backup host, and the data set is small.
Its figures are a regression signal and nothing else.

The artifact `load-smoke-results` (30 days) holds the results file of the smoke run, `format` 1, as
described under Reading the results, and `results-recovery.json`. Open the run's page on GitHub, download the artifact and read
`scenarios[].levels[].ops.<op>.p99_us`, `scenarios[].chat.restarts[]` and `isolation`, and in the
recovery file `data`, `f1_backup`, `f2_restore`, `f4_rto` and `hardware`. A run that
failed before it wrote a file has no artifact; its log says why.

### The limits

`taskto-load check` reads the results and `cmd/taskto-load/smoke-limits.json` and prints each
broken limit as a closed code, one per line, then exits non-zero. A field that is missing from the
results is a broken limit, never a pass. The rules, and the code each breaks:

| Rule | Code |
|---|---|
| a probe user's cross-user attempt succeeded (documents probe, search access or removal check, a removed reader's stream) | `isolation_probe_succeeded` |
| the probe made no attempt or no denial; the probe saw an unexpected answer (one line per kind of `unexpected_codes`, the kind as its detail; no kind is let through, and a leak beside one still fails with `isolation_probe_succeeded`) | `isolation_not_run`, `isolation_unexpected` |
| a turn lost or answered twice by a restart, a restart that did not recover, a retry that made a second submission, or a restart kind the limits require (`term`, `kill`) that did not run | `turn_lost`, `turn_doubled`, `restart_not_recovered`, `restarts_missing` |
| a webhook event lost or stored twice (when the backlog ran) | `event_lost`, `event_doubled` |
| SQLite busy returns after the busy timeout during a chat level, or no figure for them | `busy_after_timeout`, `busy_not_measured` |
| the share of failed operations over all levels above `max_error_rate`, or no operation at all | `error_rate_exceeded`, `no_operations` |
| the worst 99th percentile of an op over all its levels (chat levels and search rungs included) above its `max_p99_us` bound, or the op never measured | `p99_exceeded`, `p99_not_measured` |
| a required scenario missing, or a scenario that did not run to its end | `scenario_missing`, `scenario_failed` |
| the streams check (cap of 16, the loss of access ending a stream) broken or left out | `stream_check_failed`, `streams_missing` |
| the results are not format 1, or the server did not start | `results_format`, `server_not_started` |
| the limits file is invalid (a rule that could not fail) | `limits_invalid` |
| `-recovery` is not given or its file is not a finished run of the recovery scenario (skipped without `restic`, another format, no backup or restore figures), when the limits file has a `recovery` section | `recovery_not_run` |
| a check the recovery scenario itself failed (`f2_not_verified`, `f3_loss_beyond_last_backup` and the others of `failures`) | `recovery_failed`, with the check as its detail |
| the recovery file has no hardware block, or the data set is under `min_data_bytes` (or has no document or no space) | `recovery_hardware_missing`, `recovery_data_too_small` |
| the backup's `wall_ms` is zero or over `max_backup_ms`, the restore's `restore_ms` zero or over `max_restore_ms`, its `healthy_ms` zero or over `max_healthy_ms` | `recovery_backup_slow`, `recovery_restore_slow`, `recovery_healthy_slow` |

**Every bound comes from three runs on this runner class.** The
isolation, lost and doubled, and busy rules are zeroes and stay that way. The error rate is 1% (the
first three runs on this runner class had no failed operation), and each `max_p99_us` bound is about
five times the worst 99th percentile of that op over the first three runs on this runner class (the
first run dispatched after the smoke merged and two more on the same day): documents read 1 s and
write 1.25 s, chat create 1 s, send 1.25 s, first event 2.5 s and completion 15 s (the fake model's
reply takes about 3 s of it), and search 10 s (worst 1.9 s at 8 clients). The `recovery` bounds are
set the same way from the first three recovery runs (one nightly and two dispatched), each on a
256 MiB data set: a backup of at most 25 s (worst 4.3 s), a restore of at most 3 s (worst 0.57 s)
and a time to healthy of at most 25 s (worst 5.0 s), with a data set of at least 200 MiB. The file
says `"provisional": false`. A red run on a recovery bound is a reason to read the artifact, not
proof of a regression.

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

Every server of the run keeps a [removals log](install.md#the-removals-log) in its own temporary
directory, beside its data directory and never inside it (`-removals-log-dir`), as an install keeps
it on a volume of its own. Each restore is given a copy of the log of the server whose snapshot it
restores, taken at that moment, with `-removals-log-dir`, so it replays what that server removed
after the snapshot, and the restored server keeps that copy as its own log; two servers never
write one log. No scenario restores with `-without-removals-log`: every one has a log.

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
  would then prove nothing; `writer_exit` is why the writer ended: `cancelled` (the tool stopped it),
  `server_killed` (a request in flight when the tool killed the server was cut off; a request the
  server answered with a refusal after the kill is still a failure), or
  `document_write_failed_<code>` and `card_write_failed_<code>`, a write that failed with the reply's
  code from a closed list (`doc_changed`, `doc_exists`, `doc_deleted`, `doc_path_taken`, `card_changed`,
  `network`, `timeout`, `decode`, `request`, `canceled`, `http_<status>` for a reply with no code) or `other`; the recovery test
  accepts only the first two. A document counter that reads back lower than what was acknowledged before
  the backup, or not at all, is the finding `f3_document_counter_behind`.
- **F4, RTO.** The same restore, timed from the kill ("node lost") to the first read of the restored
  data: `fetch_ms`, `restore_ms`, `verify_ms`, `start_ms`, `serve_ms` and `total_ms`. It has no detection time,
  and the temporary repository is local, so the fetch is only meaningful with `-repo` on another host.
  A member who joined before the backup is removed by the admin after it, before the kill;
  `f4_removal.stayed_removed` says the restored server's member list doesn't have them, since the
  restore replayed the removal from the log, and `f4_removal_came_back` fails the run otherwise.

`failures` lists what failed the run (`f1_backup_failed_under_load`, `f2_not_verified`,
`f2_restore_guard`, `f3_writer_stopped`, `f3_loss_beyond_last_backup`, `f4_not_verified`,
`f4_removal_came_back` and `f4_step_failed_<step>` for any failed step of the restored backup's
verification, such as `integrity`, `repositories`, `large_objects` or `removals_log`) and `findings` what was seen without failing it. A
backup taken while the server writes stages each space's git repository and large files before it
archives them, so a snapshot taken under writes verifies like a quiet one, and a document counter
may not read back, while the database, copied with `VACUUM INTO`, stays consistent: the quiet snapshot of
F2 verifies, and the card's counter is the figure the RPO check rests on.

- **F5, failure injection.** Two faults, on a server and a restic repository of their own made in
  the run's temporary directory (never the one named by `-repo`), each with one object in
  `f5_faults` and one closed `result` code (`pass` or the first check that failed).
  - `unreachable_repository`: the nightly schedule's own command (`backup-schedule -now`, six
    retries an hour apart) saves once, then runs on three nights against a repository that does not
    exist, so the repository check fails and nothing is backed up. The run does not wait: before
    each later night it moves every time of `status.json` back by 24 hours, and around the first
    night's `due_by` back by the time left, so the real server reads the clock past it.
    Checked: `due_by` is the night of the last success plus a day, the retries and an hour
    (`due_by_as_documented`); `/healthz/backup` says `failing` after the first failure and still
    before `due_by`, `late` with status `503` just after it and again after the third night; every
    night failed with an error recorded and the last success is never moved. Codes:
    `due_by_not_documented`, `not_failing_after_failure`, `not_failing_before_due_by`,
    `not_late_at_due_by`, `night_not_failed`, `success_lost`, `error_not_recorded`,
    `not_late_after_nights`, and `baseline_failed` or `status_unreadable` when the run could not
    start.
  - `disk_full`: a limit on the size of a file the process may write (`ulimit -f`, on Unix, so the
    disk is never filled) stops a scheduled backup, `taskto backup -` to a file and `taskto backup`
    to a named file part way. Checked: the attempt fails with an error recorded and `failing`
    health, the status keeps the last success and snapshot, the repository gains no snapshot, the
    partial stream is refused by `taskto restore -verify` and leaves no `taskto.db`, and the
    file target leaves nothing behind. Codes: `attempt_succeeded`, `success_replaced`,
    `error_not_recorded`, `snapshot_added`, `health_not_failing`, `partial_accepted`,
    `partial_left_database`, `partial_file_left`, `limit_not_reached` (the limit did not stop the
    write: a failure to inject) and `unsupported` (Windows, or a shell that cannot set the limit;
    not a failure).

  Each failed code is `f5_unreachable_<code>` or `f5_disk_full_<code>` in `failures`.

## Running on named hardware

Sizing figures come from machines rented for the run and deleted after it, never from a person's own
machines, a lab host or CI's runners. The results so far, with what they say and don't say, are in
[sizing/results/](sizing/results/README.md).

**The profiles.** A: 2 vCPU and 4 GiB, with the data directory on network block storage (a cloud
volume attached to the VM). B: 4 dedicated vCPU and 16 GiB, with local NVMe. Ubuntu 24.04 on x86_64
for both, and nothing else running on them.

**Set up each machine.**

1. Create the VM with an SSH key made for these VMs only, and a firewall that lets in SSH from the
   operator's address and nothing else. For A, attach the volume and use it for the run's directory.
2. As root: install `git`, `make`, `build-essential` and `jq`, the Go version of `go.mod`, Node 22.19 or
   later, and restic 0.17 or later. The distribution's restic may be older (Ubuntu 24.04 has 0.16),
   so take the release binary and check its SHA-256 against the sum `.github/workflows/load-smoke.yml`
   pins.
3. Create an unprivileged user for the run, with no `sudo`: the server refuses to start the agent
   runtime beside passwordless `sudo`.
4. A cloud VM may have an empty virtual CD-ROM. The harness leaves optical drives out of the disk
   kind, so nothing needs doing.
5. As that user: clone the repository, check out the commit to measure, run `pnpm install` and
   `pnpm --filter @taskto/agent build`, then build `bin/load/taskto` and `bin/load/taskto-load` as
   `make load` does. Set `TMPDIR` to a directory on the disk being measured (the volume on A), since the
   tool puts the server's data there.

**Run.** At one commit, at least twice on each profile, one after the other and never two at once on a
machine:

```sh
bin/load/taskto-load -bin bin/load/taskto -commit <commit> -profile medium \
  -chat -agent-entry agent/dist/index.js -search -webhook-events 10000 -inbound-messages 10000 \
  -out profile-<P>-run<N>-main.json
bin/load/taskto-load -bin bin/load/taskto -commit <commit> -profile small \
  -scenario cli_caps -disposable-host -agent-entry agent/dist/index.js \
  -out profile-<P>-run<N>-cli-caps.json
bin/load/taskto-load recovery -bin bin/load/taskto -commit <commit> -data-gib 1 \
  -out profile-<P>-run<N>-recovery.json
```

Run them detached from the SSH session (`setsid nohup`), since one pass of the three takes one and a
half to two hours. Each command exits non-zero when its run failed a check, and its last line says
which: read that line, not only the file. Empty the temporary directory between commands.

**Copy off and check.** Copy the results files to the operator's machine and check that none holds an
address, a host name or a path of the VM: the hardware block holds none, and a file that does is not
committed. Commit the files under `docs/sizing/results/<date>/`, with a summary in that directory's
`README.md`: the machines, the commands, the figures and what degraded first.

**Destroy.** Delete the VMs, the volume, the firewall and the key at the provider, and check that the
project holds nothing.

## What a shared runner can and cannot say

A GitHub-hosted runner or any shared machine has neighbours: its CPU, disk and network
vary from run to run, so its numbers are regression signals (did a change make writes twice as
slow?), never a capacity claim. Sizing figures come from runs on named hardware with the
hardware block in the file, repeated, with the seed and commit recorded. The `smoke` profile
checks that the harness and the server still work together, and its numbers mean nothing else:
the nightly smoke's figures are never quoted as sizing, in the docs, a pull request or a
conversation.
