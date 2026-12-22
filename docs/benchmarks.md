# Benchmarks

The Go benchmarks measure the pieces a size or a limit rests on, so a decision about the
database pool, the busy-error policy or a server's size starts from numbers. They are
`Benchmark…` functions in `_test.go` files: nothing is linked into the server.

## Running them

```sh
make bench
```

It prints the hardware block, then runs every benchmark of every package with
`go test -run '^$' -bench . -benchmem`:

```
hardware:
  cpu:    <model>
  cpus:   <count>
  memory: <MiB>
  os:     <system> <kernel> <architecture>
  go:     <Go version>
  commit: <short hash>, with +dirty when the tree has uncommitted changes
```

The block holds those six lines and nothing else: no host name, address, user or path. It
comes from `.github/scripts/bench-env.sh`. The load harness's results carry the same six
fields under the same names in their `hardware` block ([docs/load-testing.md](load-testing.md)),
so a figure from either is quoted with the same block.

`BENCH_ARGS` replaces the flags and `BENCH_PACKAGES` the packages (default `./...`):

```sh
make bench BENCH_PACKAGES=./internal/db BENCH_ARGS='-run ^$$ -bench WriteContention -benchtime=5x -count=3'
```

Write the dollar sign of `^$` doubled and put the value in single quotes: Make turns `$$` into
`$`, and a shell would turn it into its process number inside double quotes. `make -n bench
BENCH_ARGS=…` prints the command it would run, to check the flags.

A benchmark builds its own database under `b.TempDir()`, filled with synthetic rows (a test
runs each of the database's, the scheduler's, the index's, the live hub's and the
conversations' with the temporary directory and the working directory empty, and fails when
anything is left behind or a sub-benchmark did not finish). The open benchmark keeps one
directory and replaces its file outside the timer, so a long run doesn't fill the disk. It
never reads a data directory, and the results hold counts and durations, never content.

## What there is

| Benchmark | What it measures | Reported |
|---|---|---|
| `internal/db` `BenchmarkWriteContention` | 1, 8, 32 and 128 goroutines running small immediate transactions (one insert) on a migrated database, 512 transactions per round | `ops/s`, `p50-ms` and `p99-ms` of one transaction from `BEGIN` to commit, `busy/round`: transactions per round that failed with `SQLITE_BUSY` or `SQLITE_LOCKED` after the 5 s timeout, the total over all rounds divided by the number of rounds |
| `internal/db` `BenchmarkOrdinaryWriteContention` | the same with an ordinary write: three small inserts into a table with one foreign key and one index. Most of the time of the benchmark above goes into compiling its insert into `users`, which few writes have, so read this one for the wait | the same |
| `internal/db` `BenchmarkWALWithLongReader` | 4 writers, 500 transactions each, with and without a read transaction held open from before the writes | `wal-KiB` and `wal-frames` when the writes end, `checkpointed-frames` of a passive checkpoint then, `wal-KiB-after` the reader ended and a truncating checkpoint ran, `ops/s` |
| `internal/db` `BenchmarkOpenAndMigrate` | `db.Open` and `db.Migrate`: `fresh` applies every migration to an empty file; `rows=N` opens a migrated file whose `users` table holds N rows | ns/op is the time to open, `db-MiB` the file's size |
| `internal/schedule` `BenchmarkClaim` | 2000 due jobs drained by 1 and 4 workers on one database: `claim` is the lease-fenced claim alone, `run` the whole turn of a job (claim, a handler that returns, the settle) | `jobs/s` |
| `internal/search` `BenchmarkFullText` | the full-text query (ranked, with snippets, filtered to the caller's spaces) over 1k, 10k and 100k synthetic passages (1M with `TASKTO_BENCH_LARGE=1`), with 1, 8 and 32 queries in flight, each level on a new space, and a background writer adding a passage every 5 ms; 256 queries per round | `queries/s`, `p50-ms`, `p95-ms`, `p99-ms` of one query |
| `internal/search` `BenchmarkNearest` | vector search over the same ladder (its names and sizes are new, see below) (768 dimensions, 4 vectors per document): `brute` reads every vector from the database, `cached` is a search with the vectors in memory, `reload` drops them first | ns/op, `cache-MiB` the vector cache holds after `reload` |
| `internal/search` `BenchmarkIndexBuild` | `Sync` of a space of 100 or 1k Markdown files (10k with `TASKTO_BENCH_LARGE=1`) committed to its repository, with the index of the space emptied before each round | `docs/s` |
| `internal/search` `BenchmarkCatchUp` | `Sync` of a space of 1k files already indexed after 10 or 100 more commits of one file each | `commits/s` |
| `internal/live` `BenchmarkFanOut` | 200 events published to one topic with 1, 100 and 1000 subscribers that each read their queue | `events/s` delivered over all subscribers, `published/s`, `p50-ms` and `p99-ms` from the publish to the subscriber's read |
| `internal/live` `BenchmarkSlowSubscriber` | 100 subscribers that read and one that never does, on a queue of 64 events; 256 events are published one at a time and the readers get each before the next. The benchmark fails unless the one that never reads is dropped with a `resync` and its queue closed, and every reader gets all 256 events and no `resync` | `events/s` and `p99-ms` of the readers |
| `internal/live` `BenchmarkSubscriberMemory` | the heap per subscriber of 1000 subscribers with a queue of 64: just subscribed, with the queue full, and after the overflow that drops it (its queue is kept until the reader lets go of it) | `B/idle-subscriber`, `B/full-queue-subscriber`, `B/dropped-subscriber` |
| `internal/conversations` `BenchmarkList` | `list` of an owner's conversations (a tenth of the table) and `reach` of one, on one database of 1k or 10k conversations of 10 owners | ns/op, `rows` listed |
| `internal/conversations` `BenchmarkAppend` | the write that marks a conversation updated when an entry is appended (the agent runtime keeps the entry itself), 1 and 8 appenders, 512 per round, 1k and 10k conversations | `appends/s`, `p50-ms`, `p99-ms` |
| `internal/conversations` `BenchmarkTranscript` | `Transcript`, the text the search index reads, of 100, 1k and 10k messages of 400 bytes from a fake runtime | ns/op, `transcript-KiB` |
| `internal/knowledge` `BenchmarkRewrite` | the history rewrite | ns/op |

## The large steps

A step that takes minutes or gigabytes (1M passages of the full-text and vector ladders, the
index build of 10k files) runs only with `TASKTO_BENCH_LARGE=1`; without it the benchmark
prints `skipped <name>: set TASKTO_BENCH_LARGE=1 to run it` and goes on. The 1M vector step
needs about 3 GiB of free space in the temporary directory and about as much memory for the
vector cache.

```sh
TASKTO_BENCH_LARGE=1 make bench BENCH_PACKAGES=./internal/search BENCH_ARGS='-run ^$$ -bench FullText -benchtime=1x'
```

## Reading a result

- `ns/op` of the contention benchmark is the time of a whole round, not of one transaction;
  read `ops/s` and the percentiles. `p99-ms` against `p50-ms` is the queue in front of the
  database's one writer: with one writer they are close, and they part as writers are added.
- A non-zero `busy/round` means writers waited longer than `busy_timeout`, in the line for their turn
  or at SQLite's lock, and the caller saw an error. It counts `SQLITE_LOCKED` as well as
  `SQLITE_BUSY`, and it is the average over the rounds, not a total of the run. The line is first
  come, first served ([architecture.md](architecture.md#how-writes-wait)), so it means that the work
  in front of a write takes longer than `busy_timeout`; shorter write transactions remove it, a
  limit on the pool doesn't.
- The contention benchmark sets its own pool to as many connections as writers (idle and open
  limits both) and opens them all before the timer starts. `database/sql` keeps only two idle
  connections by default, so with 32 or 128 writers it would close and reopen connections
  inside the timed work and the latencies would include opening a connection; with the pool
  warmed they measure the wait for the database's one writer lock. This is the benchmark's
  setting, not the server's: the server's pool keeps 16 idle connections, because opening one reads
  the whole schema again, and has no limit, because waiting writers would then hold every connection
  and block the reads.
- `wal-KiB` with a reader held is the cost of one long read: the log can't be reset while a
  reader needs an older snapshot, so it grows with the writes and shrinks only after the
  reader ends (`wal-KiB-after` is 0 after a truncating checkpoint).
- Opening a migrated file takes about the same at any size: it reads the migration list, not
  the tables. `fresh` is the cost of a first start.
- The full-text benchmark times the query itself, with the vectors, the sync that precedes a
  search and the access check left out, over passages written straight into the index (the
  tests of the index's access rules are in `isolation_load_test.go`). A query is a common term
  or two, chosen from a skewed vocabulary, so the larger steps rank many matches. `p99-ms`
  against `p50-ms` at 32 queries in flight is the queue for the database's connections and
  the machine's cores, with the writer adding passages beside it.
- The vector search's `cached` figure is a search with the vectors of a space in memory;
  `reload` is the first search after a change to the space, which reads them again.
  `BenchmarkNearest` was renamed and its sizes changed (it ran 20k, 100k and 200k vectors as
  `brute/20k` and so on; it now runs `passages=1k`, `10k` and `100k` as `passages=N/brute`,
  `cached` and `reload`), so numbers from before can't be compared with `benchstat`.
- A subscriber's queue of the live hub is allocated when it subscribes, so `B/idle-subscriber`
  is mostly the queue's slots and stays the same with the queue full: the queued events of a
  topic share one copy of their data.
- The conversation benchmarks measure the server's own database, not the agent runtime's,
  which keeps the entries.
- A number is only comparable with another from the same hardware block, the same Go version
  and the same flags. Repeat with `-count=5` and compare with `benchstat` when two numbers are
  close.

## Recording a result

Paste the hardware block and the benchmark lines together, with the command, in the card or
the document that uses them. Raw results that rest on a decision are committed with the block,
by the person who ran them, naming the hardware.

**Shared CI runners' numbers are not sizing.** CI runs every benchmark once
(`-benchtime=1x`, the step "Benchmarks, once" of the Go jobs, only over the packages that have
a `Benchmark` function, with a 3-minute limit) only so they keep compiling and running; no
number is asserted and none is kept. A GitHub-hosted runner shares its machine,
so a figure from one says nothing about a server. A size comes from a run on named hardware
with nothing else running.

## Adding a benchmark

Put it in a `_test.go` file of the package it measures, build its database under
`b.TempDir()` with `dbtest.Migrate`, use synthetic data, report what it measures with
`b.ReportMetric`, and keep a round short enough that `-benchtime=1x` finishes in seconds.
