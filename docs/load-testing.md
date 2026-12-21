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
`-chat` with its `-chat-*` flags and `-agent-entry` (see Chat below), and `-server-flag` (an extra flag for the server it starts, repeatable, as `-name` or `-name=value`;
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
  (`null` when the server has no such route, never zero).
- **Streams (B2).** Ten conversations are shared with `-chat-readers` readers, of whom
  `-chat-viewers` open a stream on each and watch one turn pass (`stream_open`,
  `viewer_first_event`). The first reader of the first conversation then loses access mid-turn:
  `leaked_events` counts what its stream still received more than half a second later (it must be
  `0`), `lost_stream_ended` and `lost_denied` that the stream ended and the conversation answers
  `404`, and `lost_during_turn` that the loss happened at least a second before the turn ended,
  without which the check proves nothing (use a turn of at least two seconds,
  `-chat-events` × `-chat-delay`). A user with 16 streams open then opens a 17th:
  `cap_opened` must be `16`, `cap_code` `too_many_streams`, and `cap_reopened` that closing one
  frees a place. A broken guarantee fails the run after the results are written.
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
  which must be `0`. The isolation probe is paused while the server is down.

The isolation probe also tries a conversation of its own owner throughout: the outsider's read of
it, of its messages and of its event stream must all be refused. The first run's numbers are the
baseline for the pass lines, which are not set here.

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

- `hardware`: the six fields `make bench` prints, under the same names (`cpu`, `cpus`, `memory`
  as `<MiB> MiB`, `os` as the system, kernel and architecture, `go` as the Go version with its
  system and architecture, and `commit`; the harness records no `+dirty` mark, and a value it
  can't read is `unknown`) ([docs/benchmarks.md](benchmarks.md)), then the kind of disk (on
  Linux, whether any block device is rotational; `unknown` elsewhere), the median and 99th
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
- `server`: whether the tool started it, `start_failure` (a closed reason, only when it did not
  start), the peak resident memory in KiB it sampled every half
  second (only for a server it started), and the numeric fields of the operator's load route,
  `GET /api/workspaces/{workspace}/capacity/load`, when the server has one.
- `scenarios[].chat` (with `-chat`): `levels` (the ops above, plus `server_rss_peak_kib`,
  `sidecar_rss_peak_kib` and `busy_returns`), `streams` and `restarts`, with counts, durations and
  closed codes only (the fake model's counts are summed, never listed per turn). `setup_failure` is a closed code (`fake_model`, `provider`, `users`,
  `probe_conversation`).
- `isolation`: the probe's `attempts`, `denied`, `violations` and `unexpected`.

The file has no free text: strings are closed codes, the profile name, the hardware block and
flag names, the commit as hexadecimal digits, and every string is limited to letters, digits and
a few separators. No document, name, address, path or flag value is in it.

## What a shared runner can and cannot say

A GitHub-hosted runner or any shared machine has neighbours: its CPU, disk and network
vary from run to run, so its numbers are regression signals (did a change make writes twice as
slow?), never a capacity claim. Sizing figures come from runs on named hardware with the
hardware block in the file, repeated, with the seed and commit recorded. The `smoke` profile
checks that the harness and the server still work together, and its numbers mean nothing else.
