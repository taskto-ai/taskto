# Data sources

An app can show data that is not its own records: the viewer's storage use and quota, their own
recent conversations with the agent, later other usage and monitors. Like the [integrations](integrations.md), the app only **declares** a
slot of a **kind** and which of the kind's values it reads; a workspace admin approves exactly that,
by hash, before the app can be published.

## Who sees what

- A slot holds no query, no URL, no user and no id: a kind and a list of values. The server works
  out the **contract** (version, kind, scope, the sorted list of values) and its SHA-256.
- Every kind has a scope. `storage_usage` is `viewer`: the reader is given only the person who opened
  the app, so a value is always that person's own, never another's, whoever built or approved the
  app. A kind is added to the closed registry in `internal/datasource` and a new kind that reads
  anything but the viewer's own data needs its own decision about who may approve it.
- A request for approval is made by someone who may publish the app and names the hash of the draft's
  contract. A workspace admin approves, turns down or revokes it, and only an admin of the app's own
  workspace can: a request of another workspace is not found. Every request and decision is an audit
  event with the kind and the app, in the transaction of the change.
- Publishing, and rolling back, need an approved contract for every slot of the release that would
  become live. A changed list of values is a new hash and a new approval.
- The values are read when the surface or the values route is asked for, by someone who may view the
  app, and only while the contract of the shown release is approved. The approval and the viewer's
  access to the space and the app are read again in a new read transaction after the values were
  read, and the values are released only if that read still shows both: a revocation, or the
  removal of the viewer, that commits while a read is in flight stops it. A slot that is not
  approved or cannot be read is `{"_unavailable": true}` while the rest of the app draws as usual.
  The offline copy has no values.
- The approval queue and an app's draft status check the caller's role (a workspace admin; a
  designer or publisher of the app, in a space the caller can still read) in the read transaction
  that selects the reply, so a demotion or a removal that commits before it is seen.
- A record action of an app with a single screen answers with the whole data model, so the answer
  carries the values again, read in the same way. An app with screens leaves `/_sources` alone.
- A slot's name is one the data model can address: the name pattern, and none of `unbindableNames` in
  `internal/apps/data_sources.go` (`__proto__`, `constructor`, `prototype`), the ones the
  A2UI data model refuses as path segments. A web test checks the list against the installed
  renderer.

Values are at `/_sources/<slot>/<value>` of the data model. The routes are in
[api.md](api.md#data-sources-of-an-app).

## Who sees what, by scope

- `viewer`: the values are the viewer's own and any workspace admin decides.
- `operator`: the values are the server's own, not one person's. The **operator** is an admin of the
  setup workspace (`auth.Service.IsOperator`). Only the operator can **approve** such a slot: an admin
  of another workspace who tries gets `403 operator_only`, and nothing is recorded. Turning a request
  down and revoking an approval stay with any admin of the app's workspace, since they only take
  access away. The values are released only to the operator, whoever built the app or approved it and
  whatever role anyone has in its space: a member, or an admin who is not the operator, sees
  `{"_unavailable": true}`. The check is made when the values are read, before anything is read from
  the host, and again in the snapshot that also checks the viewer's access to the app and the slot's
  approval, right before the values are released, so an operator demoted while a read is in flight
  gets nothing.

A kind can also be **session only** (`Spec.SessionOnly`, `host_metrics` is): its values are read only
for a person's browser session. A request with an access token, whoever owns the token, gets
`{"_unavailable": true}` on the surface, the values route and a record action's reply, and nothing
is read from the source. The check is in `datasource.Sources.Read`, the one place every route reads
through, and a viewer counts as a session only when the caller says so (`Viewer.Session`).

## Storage usage

`storage_usage` reads the viewer's private space, as the usage view does: `used_bytes`,
`quota_bytes` (`0` for no quota), `used_mb` and `quota_mb` (rounded to a tenth, for a screen to show
with its number format) and `used_percent` (not present without a quota). A person with no private
space in the workspace has no values.

## Conversations

`conversations` reads the viewer's own conversations with the agent in the workspace, by the same
rules as the conversations list: the viewer must own them, still be a member of the workspace and not
be disabled. A conversation shared with the viewer by someone else is never in it, and there is no
value that holds a message, a model, who it is shared with or its CLI permissions.

- `recent`: a list of the 20 most recently updated conversations that are not archived, newest
  first, each `{"id", "title", "updated_at", "created_at"}` (`id` a number, the others text; the
  times are UTC timestamps as the conversations API gives them). A title is text the person wrote:
  it is only ever shown as text.
- `count_open` and `count_archived`: how many conversations the viewer has, not archived and
  archived.
- `by_day`: a series, in the shape of the declared chart series (`x` and `series`), of the
  conversations created per UTC day over the last 30 days up to today (archived ones included), one
  line with no label.

A Table binds the list with `"items": {"path": "/_sources/<slot>/recent"}`. Its `columns` and `sort`
name fields of that list, not of the app's collection, a column is not typed by a field of the app's
records that has the same name, and the slot must declare that it reads `recent`. The rows are not
records, so the Table takes no `open`. A Chart binds `/_sources/<slot>/by_day`.

Only the values a slot reads are asked of the conversations, and they are read again each time they
are released: nothing is kept between two requests.

## AI usage

`ai_usage` (scope `viewer`) is the viewer's own use of the agent and of their CLI accounts in the workspace the app is in. Its values:

- `tokens_by_day`, a series (`x` has one point per day, `series` the two lines `input` and `output`,
  each line a number per day, `0` for a day with no turns): the last 30 **UTC** days ending today, from
  the daily token counts the server keeps for each person and workspace. The lines' labels are their keys, for the screen to translate.
- `tokens_today` and `tokens_30_days`, the input and output tokens added up for the same days.
- `limit_5h_percent` and `limit_week_percent`, the highest share used, in tenths of a percent, of the
  5-hour windows and of the weekly windows (every `seven_day…` window, or one of 10080 minutes) among
  the viewer's own connected CLI accounts. A percent is clamped to 0 to 100 before it is rounded, and
  one that is not a number is not counted. A window whose reset time has
  passed is not counted, since its percent is no longer true, and a window with no percent counts as
  full only when the CLI said it was rejected. A value is absent when there is no such window.
  The workspace's shared accounts are **not** in these values: their rate limits are API quotas, not
  plan windows, and are left out. A viewer's own CLI accounts are not tied to one workspace, so
  these three values are given only to a browser session: a request made with an access token gets
  the token counts and none of them, from every route that releases the values.
- `limit_resets_at`, an RFC 3339 time (UTC): the earliest reset among the windows counted at 80 % or
  more; absent when there is none.

It never shows another person's numbers, an account's label, its name, or any text a provider sent
with a limit (`detail`): the reader is given numbers only. Money is out of scope. Days are cut at
midnight UTC, not in the viewer's time zone.

## Host metrics

`host_metrics` is the server's CPU, memory, disk and network over the last hour, for a server
monitor app. Its scope is `operator`. It needs nothing configured and no privilege: it reads text
files of `/proc` and the data directory's filesystem as the server's own user, so no mount,
capability or Docker access is added.

What each figure is depends on where the server runs:

| Figure | On Linux in a container | On a plain Linux host | Elsewhere (macOS, development) |
|---|---|---|---|
| `cpu_percent`, `load_1m` | the **host's** CPU: `/proc/stat` and `/proc/loadavg` are not namespaced | the host's | absent |
| `memory_*` | the **host's** memory (`MemTotal` and `MemAvailable`; used is the difference) | the host's | absent |
| `disk_*` | the filesystem that holds the data directory (the data volume) | the same | the same |
| `network_last_hour` | the **server container's own** interfaces (its network namespace), not the host's: every interface but the loopback, summed | the host's interfaces | absent |

A true view of the host's network, or of other containers, would need a host-side writer that
puts a status file into a read-only mount, as the updater does; this kind does not do that.

Values: `cpu_percent`, `memory_percent`, `disk_percent` (one decimal), `load_1m`, the used and total
of memory and disk in bytes and in GiB (`memory_used_gb`, `disk_total_gb`…, one decimal), and the
series `cpu_last_hour`, `memory_last_hour` (percent) and `network_last_hour` (`rx` and `tx`, bytes per
second): the shape of the app chart's data, one point per minute keyed `HH:MM` in UTC, the mean of
that minute's samples, a gap where there is no rate. A value that cannot be read is not present.
Nothing else about the host leaves: no interface, path, host name or process.

The server samples `/proc` every 15 seconds into a ring of 240 samples (one hour), in memory only.
It starts at the first read after the server starts, stops after 15 minutes without one and forgets
its samples then, so an install that never uses it does nothing. CPU and network rates come from the
difference between two samples; a counter that went backwards is skipped. The first read after a
rest has no CPU or network yet. A reading is given as the current one only when the latest read succeeded and is
strictly less than three intervals old (a sample exactly three old is not current), and the series hold nothing older than an hour, checked against the clock at the moment a sample is stored (however long its read took) and again after the disk read that a request waits for. A loop that rests while a request arrives is replaced by that request's own wake-up, so one request is enough to keep sampling. A non-positive interval, idle time or capacity means the default. Each read belongs to a generation
that a rest or a wake-up starts anew: a read that began in an earlier generation is dropped, so it
can't put a pre-rest sample into the new history or give the next tick a baseline across the gap. The reads
of `/proc` and of the disk run outside the sampler's lock, one at a time, and a request waits for
them only as long as its own context lives, so a stalled filesystem holds neither a cancelled request
nor the sampler's stop. Memory is the whole host's, so inside a container it may be more than
the container's own limit.

## In the web app

- **Publish panel.** An app that declares data sources has a "Data this app reads" part beside "Outside
  services" (`web/src/apps/AppDataSources.tsx`). Each slot says in words what it reads (the labels are
  under `apps.dataSources.kinds.<kind>` in both languages, and a test checks that every kind and value
  the server lists, in `internal/datasource/testdata/kinds.json`, has one), that it is only each
  person's own data, and where its approval stands. A publisher who may publish asks for approval,
  naming the hash of the contract they read; a changed draft is a `409`, and the slots are read again.
  Publishing is not offered while a slot has no approved request, and a failed or refused read of the
  slots keeps it closed.
- **Approve and publish.** An admin who may publish the app approves and publishes in one step: for each
  slot the request (unless one waits), then the approval, then the publish, in that order. A request
  that answers another contract's hash is never approved. The same dialog also approves the app's
  outside services, if it has any.
- **The queue.** **Workspace admin → App requests** has a switch between outside services and data
  sources. It opens on **Data sources** when only that queue has waiting requests. Each request shows
  the app, the space (shown as **My files** for a personal space), who asked and when, and the contract
  in words. Expand **Details of the exact contract** to see what the approval covers. An admin can
  approve a request, confirm turning it down, or revoke an existing approval. If a request no longer
  has the required state, the tab explains what happened and reloads the list.
- **Values.** An open app asks the values route again every minute while its page is visible, and at
  once when it becomes visible again. Each answer replaces `/_sources` whole, so a slot that stopped
  being approved draws as unavailable at the next refresh, and an answer the server refuses marks every
  slot unavailable. Nothing is kept from an earlier answer, a poll never overlaps itself, and it stops
  when the app is closed or the session changes. A network failure keeps what is shown and says
  nothing. A `Stat` bound to a value the server did not send, such as a slot that is
  `{"_unavailable": true}`, shows "—", never zero. Widgets, draft previews and the offline copy have no
  values and are not refreshed.
