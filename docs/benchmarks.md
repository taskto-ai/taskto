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
runs each of the database's and the scheduler's with the temporary directory and the working
directory empty and fails when anything is left behind). The open benchmark keeps one
directory and replaces its file outside the timer, so a long run doesn't fill the disk. It never reads a data directory, and
the results hold counts and durations, never content.

## What there is

| Benchmark | What it measures | Reported |
|---|---|---|
| `internal/db` `BenchmarkWriteContention` | 1, 8, 32 and 128 goroutines running small immediate transactions (one insert) on a migrated database, 512 transactions per round | `ops/s`, `p50-ms` and `p99-ms` of one transaction from `BEGIN` to commit, `busy/round`: transactions per round that failed with `SQLITE_BUSY` or `SQLITE_LOCKED` after the 5 s timeout, the total over all rounds divided by the number of rounds |
| `internal/db` `BenchmarkWALWithLongReader` | 4 writers, 500 transactions each, with and without a read transaction held open from before the writes | `wal-KiB` and `wal-frames` when the writes end, `checkpointed-frames` of a passive checkpoint then, `wal-KiB-after` the reader ended and a truncating checkpoint ran, `ops/s` |
| `internal/db` `BenchmarkOpenAndMigrate` | `db.Open` and `db.Migrate`: `fresh` applies every migration to an empty file; `rows=N` opens a migrated file whose `users` table holds N rows | ns/op is the time to open, `db-MiB` the file's size |
| `internal/schedule` `BenchmarkClaim` | 2000 due jobs drained by 1 and 4 workers on one database: `claim` is the lease-fenced claim alone, `run` the whole turn of a job (claim, a handler that returns, the settle) | `jobs/s` |
| `internal/search` `BenchmarkNearest`, `internal/knowledge` `BenchmarkRewrite` | vector search and the history rewrite | ns/op |

## Reading a result

- `ns/op` of the contention benchmark is the time of a whole round, not of one transaction;
  read `ops/s` and the percentiles. `p99-ms` against `p50-ms` is the queue in front of the
  database's one writer: with one writer they are close, and they part as writers are added.
- A non-zero `busy/round` means writers waited longer than `busy_timeout` and the caller saw
  an error. It counts `SQLITE_LOCKED` as well as `SQLITE_BUSY`, and it is the average over the
  rounds, not a total of the run. It is what a pool bound or a retry policy has to remove.
- The contention benchmark sets its own pool to as many connections as writers (idle and open
  limits both) and opens them all before the timer starts. `database/sql` keeps only two idle
  connections by default, so with 32 or 128 writers it would close and reopen connections
  inside the timed work and the latencies would include opening a connection; with the pool
  warmed they measure the wait for the database's one writer lock. This is the benchmark's
  setting, not the server's: the server's pool has no limit and keeps two idle connections.
- `wal-KiB` with a reader held is the cost of one long read: the log can't be reset while a
  reader needs an older snapshot, so it grows with the writes and shrinks only after the
  reader ends (`wal-KiB-after` is 0 after a truncating checkpoint).
- Opening a migrated file takes about the same at any size: it reads the migration list, not
  the tables. `fresh` is the cost of a first start.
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
