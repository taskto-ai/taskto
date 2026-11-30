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
- **The queue.** Settings, Integration approvals, has a switch between outside services and data
  sources. The data sources queue lists requests by state with the app, the space (a private space only
  as "private"), who asked and when, and the contract in words with its exact hash. An admin approves,
  turns down or revokes there; a request that is no longer in the state the decision needs is said and
  the list read again. Members have no such tab.
- **Values.** An open app asks the values route again every minute while its page is visible, and at
  once when it becomes visible again. Each answer replaces `/_sources` whole, so a slot that stopped
  being approved draws as unavailable at the next refresh, and an answer the server refuses marks every
  slot unavailable. Nothing is kept from an earlier answer, a poll never overlaps itself, and it stops
  when the app is closed or the session changes. A network failure keeps what is shown and says
  nothing. A `Stat` bound to a value the server did not send, such as a slot that is
  `{"_unavailable": true}`, shows "—", never zero. Widgets, draft previews and the offline copy have no
  values and are not refreshed.
