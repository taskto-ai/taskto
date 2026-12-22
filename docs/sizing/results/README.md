# Measured runs on named hardware

Raw results of `taskto-load` on rented machines, each file with its hardware block inside. How the
runs are made is in [load-testing.md](../../load-testing.md#running-on-named-hardware); what the
fields mean is in [load-testing.md](../../load-testing.md#reading-the-results). These are
measurements of one commit on two machines, not a promise of what any server will do.

## 2026-12-21, commit `1f0fe6edfe0e`

Run by an agent of the maintainers over SSH, on two cloud VMs rented for the run and deleted after
it. Synthetic users and content only; seed 1. Nothing else ran on either machine.

| Profile | Machine | CPU | Memory | Data directory | fsync p50 / p99 |
|---|---|---|---|---|---|
| A | shared-vCPU cloud VM | 2 vCPU, AMD EPYC-Rome | 4 GiB | network block storage (a separate volume) | 6.3–11.3 ms / 14–133 ms |
| B | dedicated-vCPU cloud VM | 4 vCPU, AMD EPYC-Milan | 16 GiB | local NVMe | 0.7–1.0 ms / 1.5–4.9 ms |

Both: Ubuntu 24.04 (Linux 6.8), Go 1.27.4, Node 22.24.0, restic 0.19.1, no container limits, the
server and the load generator on the same machine (`hardware_of: server_and_generator`). The fsync
figures are the range over the twelve files: each run measures 64 calls in its own data directory.

Each profile ran three commands twice (`run1`, `run2`):

| File | Command | Covers |
|---|---|---|
| `profile-<P>-run<N>-main.json` | `-profile medium -chat -search -webhook-events 10000 -inbound-messages 10000` | E1 documents mix, D1 webhook events and the inbound message backlog, B1, B2 and B4 chat, C1 and C2 search |
| `profile-<P>-run<N>-cli-caps.json` | `-profile small -scenario cli_caps -disposable-host` | B3 CLI turn caps |
| `profile-<P>-run<N>-recovery.json` | `recovery -data-gib 1` | F1 to F5 backup, restore, RPO, RTO, faults |

The `medium` profile is 50 users, 100 shared spaces and 50,000 documents. The first `run1` recovery
on each machine did not start, because the distribution's restic (0.16) is older than the 0.17 the
backup needs; restic 0.19.1 was installed and that run was made again at the same commit after the
others, which is the file here.

### What degraded first

On both machines the first thing to give is latency under many clients at once, and on profile A
also refusals with `busy_retry`. At 100 concurrent chat conversations profile A refused 11 and 14
sends with `busy_retry` (the two runs) and its 95th percentile time to the first event was 12–17 s;
profile B refused none and was at about 6 s. In the documents mix, where about one
request in five is a write, the 99th percentile write took 1.5–1.9 s on A and 0.75–0.8 s on B at 32
clients, and 8–10 s on A and about 5 s on B at 128, with no errors. Up to 25 conversations both stayed under 3 s to the first event. Profile A also failed CLI
turns under the turn caps (9 and 10 of 80, plus 4 sends refused with `agent_not_ready` or `internal`),
where B completed all 80 both times. The search ladder's semantic phase did not finish embedding
100,000 passages within the harness's 45 minutes on either machine (`index_timed_out`); the full-text
rungs before it completed.

### The figures

Documents mix, 99th percentile write latency and writes per second (run1 / run2). Each client both
reads and writes, and 18.6–20.8% of the requests are writes:

| Clients | A p99 | A writes/s | B p99 | B writes/s |
|---|---|---|---|---|
| 1 | 37 / 39 ms | 41 / 51 | 19 / 19 ms | 84 / 83 |
| 8 | 398 / 451 ms | 42 / 44 | 169 / 175 ms | 103 / 106 |
| 32 | 1.88 / 1.50 s | 41 / 49 | 781 / 749 ms | 87 / 91 |
| 128 | 8.16 / 9.72 s | 24 / 24 | 4.89 / 5.30 s | 42 / 38 |

No request failed at any level.

Chat with the fake model, 95th percentile time to the first event and to completion, and sends
refused with `busy_retry` (run1 / run2):

| Conversations | A first event | A completion | A busy | B first event | B completion | B busy |
|---|---|---|---|---|---|---|
| 1 | 0.65 / 0.50 s | 3.5 / 3.4 s | 0 / 0 | 0.33 / 0.32 s | 3.2 / 3.2 s | 0 / 0 |
| 10 | 0.67 / 1.00 s | 3.6 / 4.0 s | 0 / 0 | 0.48 / 0.52 s | 3.5 / 3.5 s | 0 / 0 |
| 25 | 2.2 / 2.9 s | 5.1 / 5.8 s | 0 / 0 | 1.1 / 1.0 s | 4.0 / 4.0 s | 0 / 0 |
| 50 | 5.0 / 8.3 s | 8.1 / 11.2 s | 0 / 0 | 3.4 / 3.0 s | 6.3 / 6.0 s | 0 / 0 |
| 100 | 12.1 / 17.0 s | 15.0 / 19.8 s | 11 / 14 | 6.3 / 5.9 s | 9.2 / 8.8 s | 0 / 0 |

A turn of the fake model streams for about 3 s, so completion is that plus the wait. Both restarts
(SIGTERM and SIGKILL) recovered every conversation: some turns started again, none finished twice, on both machines and
both runs. The stream cap refused the 17th stream with `too_many_streams`, and no viewer saw an event of a
conversation it lost.

Search, full text with a writer in the background: the time to write and index the documents each rung
adds (`index_build_ms`, which includes `fill_ms`) and the 99th percentile query at 32 concurrent queries
(run1 / run2). Each user reads 10 of the ladder's 100 spaces, about a tenth of its passages:

| Passages | A written and indexed | A query p99 | B written and indexed | B query p99 |
|---|---|---|---|---|
| 1,000 | 7 / 7 s | 3.1 / 2.9 s | 4 / 4 s | 1.7 / 1.9 s |
| 10,000 | 52 / 58 s | 2.7 / 2.2 s | 27 / 26 s | 1.9 / 2.1 s |
| 100,000 | 981 / 1187 s | 3.7 / 4.0 s | 421 / 410 s | 3.0 / 2.0 s |

The 100,000 row was measured after the wait for the embeddings had timed out, with embedding still
pending. No query returned a result from a space its user could not read.

Connectors: 10,000 webhook events were each stored and ended exactly once, all as `ignored` since they
name no payment of an app, and 10,000 inbound messages were each written to an app's record exactly
once, on both machines and both runs. The webhook events were no backlog: the load tool sent them one
after another at 9 a second (`posts_per_minute_cap` 540, under the route's limit of 600 a minute), and
the last ended 35–52 ms after the last delivery. The messages were: the last was written 58 / 85 s after
the last delivery on A and 10 / 11 s on B.

CLI turn caps (80 turns from 20 users, each fake turn 2.5 s): at most 8 ran at once and at most 3 on
one account in every run. Profile A completed 71 and 66; profile B completed 80 and 80.

Backup and restore of 1 GiB of synthetic data (a data directory of 1.4–1.8 GiB), with the repository on
the same machine (run1 / run2). The fetch, restore, verify, start and first login rows are F2's, the
restore of the quiet snapshot, which signs the owner in and reads nothing; F4 is the restore of the RPO
check's snapshot, taken while a writer ran, timed from the kill to the first read:

| | A | B |
|---|---|---|
| Backup, quiet | 16.6 / 20.5 s | 8.3 / 8.3 s |
| Backup, under the documents mix | 27.0 / 32.1 s | 11.5 / 11.7 s |
| Fetch | 4.9 / 6.2 s | 2.3 / 2.3 s |
| Restore (extract) | 12.1 / 12.9 s | 2.7 / 2.7 s |
| Verify | 45.8 / 54.1 s | 8.5 / 8.6 s |
| Start until ready | 4.9 / 5.2 s | 2.5 / 2.4 s |
| First login | 0.15 / 0.15 s | 0.14 / 0.14 s |
| Fetch to first login, the quiet snapshot (F2 `total_ms`) | 67.8 / 78.6 s | 16.0 / 16.0 s |
| Start until ready, in F4 | 7.0 / 6.0 s | 2.4 / 2.3 s |
| First login and read, in F4 | 0.26 / 0.16 s | 0.14 / 0.10 s |
| Kill to first read of restored data (F4 `total_ms`) | 83.6 / 76.1 s | 18.7 / 18.1 s |
| RPO check: loss vs. backup start to kill | 23.4 of 25.1 s / 25.3 of 27.1 s | 8.8 of 10.6 s / 8.8 of 10.5 s |

Every restore guard and fault check passed; the verification's `sealed_values` step was `skipped`,
since the synthetic data has no sealed value. The fetch reads a repository on the same disk, so it says
nothing about a backup host across a network.

The server's resident memory peaked at about 600 MiB on both machines.

### What these runs do not say

- Nothing about 10 GiB or 50 GiB of data: only 1 GiB was backed up and restored.
- Nothing about semantic search at 100,000 passages: the phase timed out on both machines. The
  embeddings job has been changed since, and the ladder has not been run again on them.
- Why profile A's CLI turns failed: the results count the failed turns but do not keep their cause.
- One answer of the isolation probe on profile A's second run was neither a refusal nor a leak (1 of
  599,187); the results do not keep what it was, which the load tool does since. No probe saw a leak in
  any run, but the tool of these runs counted a successful search reply it couldn't read as a refusal.
