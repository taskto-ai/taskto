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
`-out`, `-bin`, `-commit` (lowercase hexadecimal, 7 to 64 digits; anything else is refused) and
`-server-flag` (an extra flag for the server it starts, repeatable, as `-name` or `-name=value`;
`-addr`, `-data-dir` and `-insecure-cookies` are the tool's and refused). The results record a
server flag by its name only, never its value. `-scenario` picks `documents` (the default) or
`cli_caps`, which takes `-disposable-host` and `-agent-entry` (see the scenario below).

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
verdict, and a `lost` turn fails it too. A send the API refuses with a closed 4xx code is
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
- `scenarios[].cli_caps` (the CLI caps scenario only): `users`, `turns`, `accepted`, `refused` and
  `refused_codes`, `send_failed` and `send_failed_codes`, `completed`, `failed`, `lost`, `turn_ms`, `peak_running` and `peak_per_account`
  as the fake CLIs saw them, and the caps they are held to (`max_running`, `max_per_account`). Its
  level has `send` (the request that starts a turn) and `turn` (from the request to its answer) in
  the same latency fields as above.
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
