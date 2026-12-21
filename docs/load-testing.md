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
   `-insecure-cookies`, with the environment cleaned of `TASKTO_*` variables, and sets it up
   with the setup token its log prints;
2. waits for `GET /healthz/ready` to answer `200` before it measures anything. A start task
   that failed three times no longer holds readiness back, so `200` with a non-empty
   `failed` means the figures may be incomplete: the tool prints the names and keeps them in
   the results;
3. fills the server with the profile's data (invites and accepts users, creates shared
   spaces and their members, boards with cards and Markdown documents);
4. runs the scenarios, with the isolation probe running beside them;
5. writes `bin/load/results-<profile>.json` and stops the server it started.

Flags (`taskto-load -h` lists them): `-profile`, `-seed`, `-clients` (default `1,8,32,128`),
`-duration` (per level, default by profile), `-write-ratio` (default `0.2`), `-ready-timeout`,
`-out`, `-bin`, `-commit` and `-server-flag` (an extra flag for the server it starts, repeatable,
recorded in the results). `-url` with `-credentials-file` targets a server that is already
running: the file holds an admin's email on the first line and the password on the second, and
is never an argument or an environment variable. The synthetic data it makes stays in that
server's workspace, so use a server that exists for the test.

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

While the scenarios run, a probe user who is not a member of a probe space and of a probe
user's private space repeats cross-user attempts: reading their documents, listing them,
searching a sentinel word in the space and in the workspace, writing into the space, reading a
generated space, and opening a live stream of a whiteboard. A refusal (`403`, `404`) is
expected. A reply that is not one, or a search that finds the sentinel, is a violation; the
run is written to the results and then fails with a non-zero exit code.

## Reading the results

The file is JSON, `format` 1:

- `hardware`: CPU model and count, memory, the kind of disk (on Linux, whether any block device
  is rotational; `unknown` elsewhere), the median and 99th percentile of 64 `fsync` calls in
  the server's data directory (or the temporary directory when targeting a server), OS and
  kernel, the container's cgroup limits, Go and Node versions, the server's version, the
  commit and the settings that differ from the defaults. A number is quoted with this block, and
  one that needs named hardware names it and who ran it.
- `readiness`: how long the tool waited and the `failed` names.
- `data`: how many users, spaces and documents were made.
- `scenarios[].levels[]`: for each client level, `ops.read` and `ops.write` with `count`,
  `errors`, `error_codes` (the API's closed codes, `http_<status>` for a reply without one,
  and `timeout`, `network` or `canceled` for none), `p50_us`, `p95_us`, `p99_us`, `max_us` in
  microseconds, and `per_second`. Latency counts every request, failed ones included.
- `server`: whether the tool started it, the peak resident memory in KiB it sampled every half
  second (only for a server it started), and the numeric fields of the operator's load route,
  `GET /api/workspaces/{workspace}/capacity/load`, when the server has one.
- `isolation`: the probe's attempts and violations.

The file has no free text: strings are closed codes, the profile name, the hardware block and
settings names, and every string is limited to letters, digits and a few separators. No
document, name or address is in it.

## What a shared runner can and cannot say

A GitHub-hosted runner or any shared machine has neighbours: its CPU, disk and network
vary from run to run, so its numbers are regression signals (did a change make writes twice as
slow?), never a capacity claim. Sizing figures come from runs on named hardware with the
hardware block in the file, repeated, with the seed and commit recorded. The `smoke` profile
checks that the harness and the server still work together, and its numbers mean nothing else.
