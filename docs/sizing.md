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
