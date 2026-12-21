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
`-search`, `-large`, `-search-catchup`, `-out`, `-bin`, `-commit` (lowercase hexadecimal, 7 to 64 digits; anything else is refused) and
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

**Search ladder and access** (acceptance tests C1 and C2, `-search`, after the documents mix and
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
inputs, and the time to embed. `semantic.rss_measured` is `false`, and the two readings are left
out, when the server's resident memory could not be read (`ps` failed), never reported as 0. With
`-url` the endpoint is on the generator's loopback and the server cannot reach it, so
`semantic.status` is `skipped_external_server`.

Every query is checked, and one in four also follows its `next_offset` for two more pages: each
result's space must be one of the 10 its user reads, a marker word of a space the user does not
read must find nothing, and a marker word of a space the user reads must find something, so a
check that cannot fail fails the run (`inert`, `control_failed`). A run where more than 1% of the
queries fail is `search_errors`, and one where the semantic phase counted no reply of mode
`hybrid` is `semantic_inert`. Mid-run in the last level, an extra user is removed from one of its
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
scenario wrote, counted when no writer runs (information, not a failure).

The scenario runs after the documents mix and leaves its 100 spaces, its probe users and its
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
