# The record store

**Status: accepted design, partly built (third revision, 2026-12-14).** Steps 1 to 3 of the
plan are built: the check (`internal/recordaccess`), the collections with their declarations,
and the records (`internal/recordstore`: `records` and `record_history`, migrations 0148 and
0150) with the five operations and the history, write-only fields kept out of replies, filters
and history, the limits as settings (`-record-max-kib`, `-record-page-size`), the bytes counted
toward the storage quota (through the routes and the agent's tools alike, which share one store),
export and import, a deleted account's rows kept with no creator (see "Export, backup and
deleted accounts"), and a delete that is a tombstone, restored by whoever may change the record,
until the retention sweep removes it (migration 0151). The HTTP routes (step 4) are built: see [the routes](#the-routes); so are the agent's tools and `taskto records` (step 5,
[below](#the-agent-tools)). The apps' move is built too (migrations 0155 to 0157; 0294 drops the frozen copies of the old tables); public links are not. The page
says what a saved-data store would be, who may see which record, and how the apps' records move into it. The access model it copies is the one the server has
today; the checks it names are real code, and so are the four tables below.

> [!NOTE]
> **What changed since the first draft.** A collection can belong to a space without an app
> (the first draft's `records.app NOT NULL` contradicted the reason for the store). Declarations
> get their own table, and history its own table. A declaration may change only in ways that
> keep every existing row valid and its meaning unchanged. Write-only fields are in the first
> release. Two tables set out who reads and writes what. List filters work only on declared fields. Public links
> never return more than their maker could read. The apps' `app_rows` move into the store as
> part of this plan. The review's questions are answered in "Decisions". The code references
> were checked against `main` on 2026-12-14, and the page corrected where the code differs:
> a shared space has no owner (its "managers" are defined below), an app has one collection,
> the role table follows today's role scopes, an app's delete is a tombstone, and the
> `public_links` switch does not govern `team` links.

## Why

Before the move below, the apps kept their own records (`app_rows`, see
[Records: revisions, history and deleting](api.md#records-revisions-history-and-deleting)), and
an app is the only way to change them: a screen of the app, its record actions, or the agent's
app tools (search and a person's export read them too, through the same scopes). A small
project that only needs to save a few lists (an invoice run, a survey's answers, a set of
payments) has to be an app first, with screens, a published release and a role.

The store gives that project one thing: rows of a named collection, saved and read by a key.
It has no screens, no release and no builder. A collection belongs to a **space**, and
optionally to an app in that space. An app can read and write its collections, so a draft's
data survives a publish. The CLI, MCP tools and routines can use a space's collections without
an app at all: a routine that saves each morning's payments, a conversation that keeps a list
of invoices sent this month, or a script that imports a form's answers. None of them needs an
app made only to have a place to save.

Once the store works, the apps' own records move into it, so there is one record system with
one access rule.

## What the server already has

Every check this store needs exists. The store copies it; it does not invent a second model.

| Layer | Where | What it decides |
|---|---|---|
| Login | `internal/auth` (`RequireUser`, `RequireMember`, `RequireAdmin`) | a session or an access token (`RequireUser`), and whether the person is a member (`RequireMember`) or an admin (`RequireAdmin`) of the workspace |
| Space | `internal/access` (`Checker.Check`, `Space.access`) | a private space's owner writes; in a shared space an editor writes (reads once the space is archived) and a viewer reads; anyone else gets `ErrNotFound`, and a disabled account `ErrDisabled`, which wraps it; a turn on a paired computer gets `ErrKeptOffComputers` for a space that keeps its data off computers |
| Space admin | `internal/access` (`Checker.RequireSpaceAdmin`) | a workspace admin who may write the shared space |
| App role | `internal/access/apps.go` (`AppRole`, `Scope`, `roleCaps`) | `builder`, `publisher`, `user`, `data_manager`, `reader`, each with a read and a modify scope of `none`, `own` or `all` (`user` own and own, `data_manager` all and all, `reader` all and none); a role narrows the space's grant and never widens it |
| Default role | `app_roles` with a `NULL` `user_id`, `resolve` in `internal/access/apps.go` | an app with no `app_roles` row is unrestricted (every role for a writer of the space, `reader` for a reader); once it has any, a member holds their own roles, else the default's, else none |
| Record scope | `internal/recordaccess` (`ForApp`, `Decision.Sees`), which the apps ask with their role (`internal/apps/records.go`, `recordReads`) | `own` adds `AND r.created_by = ?` to the list, and checks the creator on get, history, update, delete and restore |
| Public link | `internal/publish` (`PublicRoutes`, `findVisitorTx`, the `publications` table) | a token kept as a `serverkey` MAC, `public`/`password`/`team` access, the space's generation, revocation, the maker's read access checked again, and `no-store`, `noindex`, `no-referrer` |
| History | `app_row_history` | who changed a record, through what, and when (`internal/audit` records security and admin actions, not record changes) |

In what follows, a space's **managers** are the people who hold its owner's powers: the owner of
a private space (its only user), or in a shared space, which has no owner, the workspace admins
who may write it (`RequireSpaceAdmin`).

## Storage: one row of JSON, not one table per collection

A collection's declaration is one row of `record_collections`. A record is one row of
`records`, with its fields as one JSON object in `data`. Every change of a record leaves a row of
`record_history`, and every change of a declaration a row of `record_collection_history`. The existing tables it references were checked against the migrations:
`spaces(id)`, `apps(id)` and `users(id)`, whose foreign keys elsewhere are named `space_id`,
`app_id` and `user_id`, as the new tables' are.

```sql
CREATE TABLE record_collections (
  id               INTEGER PRIMARY KEY,
  space_id         INTEGER NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,
  space_generation INTEGER NOT NULL,                              -- the space's Generation
  app_id           INTEGER REFERENCES apps(id) ON DELETE CASCADE, -- NULL: the space's own
  name             TEXT NOT NULL,                                 -- "invoices", "answers"
  version          INTEGER NOT NULL,
  declaration      TEXT NOT NULL CHECK (json_valid(declaration)), -- the JSON below
  created_by       INTEGER REFERENCES users(id) ON DELETE SET NULL,
  created_at       TEXT NOT NULL,
  updated_at       TEXT NOT NULL
);
CREATE UNIQUE INDEX record_collections_name
  ON record_collections(space_id, ifnull(app_id, 0), name);

CREATE TABLE record_collection_history (
  id            INTEGER PRIMARY KEY,
  collection_id INTEGER NOT NULL REFERENCES record_collections(id) ON DELETE CASCADE,
  version       INTEGER NOT NULL,     -- the version the change made
  op            TEXT NOT NULL CHECK (op IN ('declare', 'change', 'erase')),
  field         TEXT,                 -- the erased field, on an erase only
  declaration   TEXT NOT NULL,        -- the declaration it left
  actor         INTEGER REFERENCES users(id) ON DELETE SET NULL,
  at            TEXT NOT NULL
);

CREATE TABLE records (
  id            INTEGER PRIMARY KEY AUTOINCREMENT, -- never given twice: history keeps the id
  collection_id INTEGER NOT NULL REFERENCES record_collections(id) ON DELETE CASCADE,
  data          TEXT NOT NULL CHECK (json_valid(data) AND json_type(data) = 'object'),
  declared      INTEGER NOT NULL,     -- the declaration version it was last written under
  created_by    INTEGER REFERENCES users(id) ON DELETE SET NULL,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  version       INTEGER NOT NULL DEFAULT 1,
  client_key    TEXT,                 -- optional, from the caller, 1 to 128 bytes: a retried create is one row
  deleted_at    TEXT,                 -- a tombstone: restorable until the retention sweep removes it
  deleted_by    INTEGER REFERENCES users(id) ON DELETE SET NULL
);
CREATE INDEX records_list ON records(collection_id, id);
CREATE INDEX records_by_creator ON records(collection_id, created_by, id);
CREATE UNIQUE INDEX records_client_key
  ON records(collection_id, created_by, client_key) WHERE client_key IS NOT NULL;

CREATE TABLE record_history (
  id            INTEGER PRIMARY KEY,
  record_id     INTEGER NOT NULL,     -- no foreign key: the history outlives a delete
  collection_id INTEGER NOT NULL REFERENCES record_collections(id) ON DELETE CASCADE,
  op            TEXT NOT NULL CHECK (op IN ('create', 'update', 'delete', 'restore')),
  data          TEXT NOT NULL,        -- the row after a create, update or restore; as it was at a delete
  version       INTEGER NOT NULL,
  created_by    INTEGER REFERENCES users(id) ON DELETE SET NULL, -- the record's creator
  actor         INTEGER REFERENCES users(id) ON DELETE SET NULL,
  via           TEXT NOT NULL,        -- app, agent, cli, routine, api
  at            TEXT NOT NULL
);
CREATE INDEX record_history_by_record ON record_history(record_id, id);
```

Why not a table per collection:

- A schema change is a migration of the server, made at boot, by one process. An app's fields
  change when a person changes the app, in a request, at any time. Two writers of one schema is
  the shape of every outage in this kind of tool.
- The fields are already checked where they arrive: the app's data model, or the declaration
  below. A column list would check them a second time, in a second language.
- A list of a collection is a scan of one index range either way, and SQLite reads a row of
  JSON without parsing the fields a filter does not name (`json_extract`, or a generated
  column added for a field a query needs often).

What a column list would give, and what this pays for it: a real type per field, a foreign key
between collections, and a database that refuses bad data. The store gets the first by
checking the declaration on every write, and the third by making the store's package the only
writer of these tables, with the check made before the row is committed. The second it does not
get: a field of type `ref` (a record id) is checked to exist on write, but a later delete of the
target does not cascade. A reader sees a dangling reference as a missing record.

## A collection's declaration

A collection is declared once, in its space or with its app. Its name is unique there. A
collection of the space alone is declared and changed by those who may write the space; an
app's collection by the app's builders (the `builder` role, within the space's write). Whoever
may read the space reads a space's declaration, and whoever may view the app reads the app's.
Triggers keep an app's collection in the app's space, and move it with the app.

```json
{
  "name": "invoices",
  "version": 2,
  "fields": {
    "number": { "type": "string", "required": true, "max": 64 },
    "total": { "type": "number", "min": 0 },
    "paid": { "type": "boolean", "default": false },
    "issued": { "type": "date" },
    "bank_account": { "type": "string", "writeOnly": true }
  },
  "scope": "own"
}
```

Types: `string`, `number`, `integer`, `boolean`, `date`, `datetime`, `time` (`HH:MM`), `ref` (a
record id in the same space), and a list of one of these. A `string` may list its `options` (1 to
200 different texts of 1 to 200 characters), and then takes only one of them; removing an option,
or adding options to a field that had none, narrows it (`narrower_limit` once it has records),
and adding one does not.

### The apps' types

Three types exist for the apps' capture and photo fields, and only in an app's collection
(`app_only` elsewhere): `attachment` (a list of photo ids, `max` of them, all different),
`location` (`{lat, lon, accuracy_m, captured_at, source}`) and `signature` (one picture's id).
Their values are evidence and files the apps own: the apps check who may attach a photo, and lock
a captured location or signature, so these fields are **managed**. A create, update or import
through the store's own operations that names one is `managed_field`; only a trusted writer of the
server (the system writer, and the apps' own writer when they move) writes them. They are never
filtered or sorted on (`bad_filter`, `bad_sort`), take no default and are never write-only.

An app's collection may also name a field `created_at`, `updated_at`, `constructor` or `prototype`,
as an app's data model may today. There a filter on such a field reads the field, and a sort by
`created_at` or `updated_at` stays the record's own time.

`Collection.Declaration()` in `internal/apps/declaration.go` makes an app's declaration from its
data model, with the scope `all`:

| App field | Declared as | Kept by the apps, not the declaration |
|---|---|---|
| `string` | `string`, `max` its `max_length` (1000 by default) | trimming, an empty text as no value |
| `barcode` | `string`, `max` its `max_length` | its `format` and check digit |
| `number` | `number`, its `min` and `max` (a bound beyond ±2^53−1 is left out, so a valid app always maps) | text read as a number, a bound beyond ±2^53−1 |
| a calculated `number` | `number`, never required | its `calculation`: the apps work the value out before every write |
| `boolean`, `date` | the same type | `"true"` and `"false"` read as booleans |
| `time` | `time` | |
| `choice` | `string` with its `options` | `option_labels`, a one-item list read as its item |
| `attachment` | `attachment`, `max` its `max_files` | `max_bytes`, who may attach a photo |
| `location` | `location`: the five keys and no other, `lat` −90 to 90, `lon` −180 to 180, `source` `device` or `manual`, `accuracy_m` a number of at least 0 if given, `captured_at` an RFC 3339 time with its zone | `capture`, `editable` and the lock; `accuracy_m` at most `MaxLocationAccuracy` and required from the device; `captured_at` from 2000 on and not in the future; the stored form (the time in UTC) |
| `signature` | `signature` | `max_bytes`, `editable` and the lock |
| `required` | `required` | `required_when` |

Every value an app stores fits its declaration, and the apps keep checking the rest before they
write, as they do today.

**A change may not make an existing row invalid or quietly change what it means.** The table
applies to a collection that has records. A collection with none takes any change that is a valid
declaration (owner's decision, 2026-12-15): `Change` asks whether it has a record in the
transaction that makes the change, which begins as a write, so no record can be created between
the question and the change. A field such a change retypes, makes required, narrows or makes
readable loses the values its deleted records left in `record_history`, in the same transaction,
so they never meet the new declaration; a field it removes goes to `removed`, as in the table.

| Change | Allowed | Why |
|---|---|---|
| Add a field that is not required | yes | Old rows read it as missing |
| Remove a field | yes | Its values stay in the old rows, unread, until erased (below) |
| Add back a removed field, same type | yes | Its old values come back: an undo |
| Add back a removed field, another type | no, until its old values are erased | An old `12` would read as text |
| Change a field's type | no | Filters and sorts would mismatch old rows, and fixing them is a rewrite of every row in one request |
| Make a field required | no | Every old row lacks it, so the next edit of any old row would fail |
| Change a default, widen a limit | yes | A default applies only on create |
| Narrow a limit | no | Old rows may break it |
| Make a field write-only | yes | It narrows who reads it |
| Make a write-only field readable | no | Values were written on the promise they would not be shown |
| Scope `all` → `own` | yes | It narrows who sees rows |
| Scope `own` → `all` | no | It would show everyone rows people wrote while only they could see them |

A person who needs a refused change makes a new collection and copies the rows, which is a
visible step, not a silent rewrite.

- A write checks the fields against the **current** declaration and stores `declared` with its
  version. An old row is never rewritten by a new declaration. A field that was never written
  reads as missing, not as its default; a default is applied only on create.
- An update is a **merge**: it changes the fields it names and keeps the rest, including fields
  a later declaration removed.
- A removed field is not returned, filtered or sorted on, and is not in a link. Removing a field
  is not a permission and not an erasure. Its spec stays in the stored declaration, under
  `removed`, until its values are erased. Adding it back follows the table against that spec,
  as if it had never left: the same type, not required, no narrower limit, and still write-only
  if it was.
- **Erasing** a removed field's values from every row is a separate operation of the space's
  managers or the app's `data_manager` (a manager may erase in an app's collection without a
  role in the app). It removes the field from `removed`, so it may come back with another type,
  bumps the version and leaves a row of `record_collection_history` with the field's name. In a
  shared space it is also audited as `record_field_erased` (the collection's id and whether it is
  an app's, never the field's name; see [audit.md](audit.md)); a private space's erase, which only
  its owner can make, records none. A manager with no role in the app gets the collection back
  without its declaration, which they could not read before the erase either.
- **An erase also removes the field's values** from every row's `data` and from every row of
  `record_history`, in the same transaction as the declaration's change and its history row, so a
  field that comes back with another type never meets an old value.
- Names follow the apps' field rule (`namePattern` in `internal/apps/app.go`): a lowercase
  letter, then up to 39 lowercase letters, digits or `_`, because a name becomes a JSON path in
  SQL (below). Like the apps' data source slots, the store also refuses `constructor` and
  `prototype` (`__proto__` cannot match the pattern), since an app reads the row as a path of
  the A2UI data model; and like an app's fields, not `id`, `items` or `draft`, which the data model
  already uses. Nor `created_at` and `updated_at`, which a list sorts by as the record's own times,
  so a sort by either name means one thing. A filter never names them (nor `id`): it is
  `unknown_field`, since filters take declared fields only.

### Write-only fields

A field declared `"writeOnly": true` is accepted from anyone who may write the record and
returned only to the space's managers and, in an app's collection, its `data_manager`. Everyone
else, the record's creator included, gets the record without it.

- A caller who cannot read the field cannot filter or sort on it either: a filter is a way to
  ask whether a value matches, so it is refused (`400`, `write_only`), not answered.
- Who reads it is asked in the operation's own transaction (`ManagesSpace`, then the app's
  `ManagesData`), and only when the declaration has a write-only field. A `409`'s current row
  leaves it out too.
- History rows follow the same rule: a reader who cannot see the field gets the history without
  it.
- A public link never lists a write-only field, and the agent's tools never return it to a
  conversation whose person cannot read it.
- Writing a new value replaces it. Nobody gets the old value back through the store; it stays in
  the history for those who may read it.

## The five operations

One Go interface, one place where every caller meets the check:

| Operation | Request | Check before the reply |
|---|---|---|
| List | collection, filter, sort, limit, cursor | read on the space, then the scope in the query |
| Get | id | read on the space, the row's collection, and `sees(created_by)` |
| Create | collection, fields, optional `client_key` | write on the space, the role allows create, `created_by` is the caller, never a field |
| Update | id, fields, `version` | `sees`, the role allows update, then `version` must still match (`409`, the current row) |
| Delete | id, `version` | `sees`, the role allows delete, then `version`, then a row of history |
| Restore | id, `version` | `sees`, the role allows update, then the record must be deleted at that `version` (`409`, the current row), and its fields must fit the current declaration |

- **The scope is in the SQL, not after it.** `own` adds `AND created_by = ?` to the statement,
  as `listRecords` in `internal/apps/records.go` does. A page of 20 records is a page of the 20 the caller may
  read, never 20 read and then filtered, which is how a count leaks a fact about another
  person's rows.
- **A count is a fact.** A "3 of 12 shown" line counts only the rows the caller may read, never
  the collection's total. The apps make the same choice in `countRows` and `rowCounts`
  (`internal/apps/store.go`).
- **Filters and sorts name declared fields only.** A filter is a list of `field op value` with
  `op` one of `=`, `!=`, `<`, `<=`, `>`, `>=`, `in`, `exists`, combined with AND. The field
  name is looked up in the declaration and only then turned into a JSON path; the value is
  always a bound parameter. A name that is not declared is `400`, not an empty result, and so is
  a filter on `id`, `created_at` or `updated_at`: the record's own id and times are sorts only, a
  filter on them is `unknown_field`. The
  first release sorts by `id`, `created_at`, `updated_at` or one declared field, and pages by
  a cursor of (sort value, `id`), never an offset.
- **A write is one transaction.** It begins as a write transaction (`BEGIN IMMEDIATE`), then
  makes the check, the change and its history row, and commits them together. Because the check
  runs inside that transaction, a role removed while a write is in flight stops it.
- **A retried create is one row.** A caller that may retry (the agent, a routine, the CLI)
  sends a `client_key` (at most 128 bytes); a second create with the same key returns the first
  row. The key is unique per collection and creator, so one person's key never finds, or
  refuses, another person's create. A key whose record was deleted is refused (`key_deleted`):
  a retry never brings back a deleted record's fields as if they were new, and never makes a
  second record the person deleted the first of.
- **A list is a page and a count.** `Query` has the filters, a sort (`id`, the default,
  `created_at`, `updated_at` or a declared field that is not a list) with `desc`, a `limit` (at
  most the page size) and the `cursor` of the previous page; the reply (`Page`) has the
  records, the count of the rows the caller may read that the filters select, the scope that
  was applied and `next`, the cursor of the following page. A record with no value for the
  sorted field comes last either way. A cursor keeps whether its key was a real number, so a
  real key is never read back as another integer. An undeclared sort is `unknown_field`, as for a
  filter, and a list field `bad_sort`. A cursor belongs to its sort and direction, and is refused
  (`bad_cursor`) with another. A filter on a list field, a value that is not of the field's type
  and an `in` of more than 100 values are `bad_filter`; at most 20 filters.
- **A record's fields are the declaration's.** A create checks every field it names against the
  current declaration (`unknown_field`, `bad_value`), applies the defaults, refuses a missing
  required field (`missing_field`) and a record over the size limit (`record_too_large`), and
  stores `declared`. A `ref`, or each id of a list of `ref`s, defaults included, must be a record
  of the same space that the caller may get, checked in the write's transaction; a missing record
  and one the caller can't read are the same `bad_ref`, so a ref never tells that a record exists.
  A `datetime` is stored as its instant in UTC with nine fractional digits
  (`2026-06-01T10:00:00.000000000Z`), and a filter's `datetime` is turned into the same form, so
  values written with different offsets or precision compare and sort by time. Its instant in UTC
  must fall in years 0000 to 9999, so the form keeps four digits of year: `9999-12-31T23:30:00-01:00`
  is `bad_value` as a value or a list item, `bad_default` as a default and `bad_filter` as a
  filter's bound. A reply carries only the fields the current declaration has, so a removed
  field's value stays in the row, unread.
- **A `version` is optimistic, not a lock.** Two people editing one record: the second gets
  `409` and the current row, and decides (`ConflictError`, with `Current`, which `errors.Is`
  `ErrConflict`). An update names the fields it changes; a `null` removes a field, and is refused
  for a required one (`missing_field`). Each update and delete leaves a history row, a delete's
  with the row it removed.
- **Deleting a record deletes nothing of another person's.** A delete of a row the caller does
  not see is `404`, the same answer as a row that is not there.
- **A delete is a tombstone, as an app's is.** It sets `deleted_at` and `deleted_by`, bumps the
  `version` and leaves a `delete` history row with the record's fields. A deleted record is not in
  a list, a get, a ref, an export or a public link, and an update of it is `404`; a list with `deleted` lists the
  deleted records the caller reads, in the same order and by the same cursor rules as any list
  (a cursor of one list is `bad_cursor` on the other). Whoever may update the record restores it
  (`Restore`, with its `version`): the fields are checked against the current declaration
  (`bad_value`, `missing_field`), and its refs again, where a ref to a deleted record is kept as
  it is in a live record (so records that refer to each other can be restored one by one), and
  only the restore's history row is reserved against the quota, since the tombstone's own bytes
  are still counted; a `restore` history row is left. A collection whose records are all deleted still has records:
  they can be restored, so the table of changes still applies to it.
- **The retention sweep removes old tombstones with their history**, after the operator's window
  for deleted app records (`app_deleted_retention`, [configuration.md](configuration.md)), in the
  same pass and batches as the apps' sweep (`internal/apps/retention.go`), so a shorter
  retention's first cleanup ends only when both are done, and the count a shorter retention
  shows counts both.
- **History follows the record's scope.** Whoever may get a record may read its history, and a
  deleted record's (a tombstone's) too, as the apps do today. The space's managers and the app's
  `data_manager` also read the history of a record they would not see by the scope once it is
  deleted, or whose row is gone; to anyone else it is `404`. A record's id is never given twice (`AUTOINCREMENT`), so a new record never takes a
  deleted one's history. `History` returns the entries oldest first, with `op`, the fields the
  current declaration has, `version`, `actor`, `via` and `at`.

## The routes

Every operation, the history and the declarations have a route, twice: under the space's routes
(`/api/workspaces/{workspace}/spaces/{space}/collections`, a collection of the space alone) and under
the app's own (`…/spaces/{space}/apps/{app}/collections`, the app's collections). Under either,
`/{collection}` is one collection by name (`GET`, `PUT` to change it, `POST …/erase`), and
`/{collection}/records` its records (`GET` a page, `POST` a create, `GET`, `PATCH` and `DELETE` one
by id, `GET …/history`). A list's filters are one JSON array in the query (`filters=[…]`), since a
`GET` has no body; a delete's `version` is in the query too. The replies are the Go interface's, and
a store's refusal is `400 record_invalid` with its `reason` and `field`, and a create or update
over the storage quota is `507 quota_workspace` or `quota_user` (`503 quota_unavailable` when a
space can't be measured), as for files; the codes are listed in [api.md](api.md#record-store). A change through the space's routes has `via` `api`, through the
app's `app`.

## Who changed a record

The apps say who made each change of a record, and through what; the store keeps the same, so
the move loses none of it (migration 0152).

- **An `Actor`** is the person (`ID`), the channel (`Via`: `app`, `agent`, `cli`, `routine`,
  `api`; the agent acting for a person is `agent`), the access token's name when the change came
  with one (`Token`, at most 512 bytes of text that every reader of the record sees, so with no
  control, line-separator or bidirectional-override character, as a token's name has none) and the app's action that made it (`Action`, a lowercase
  name such as `mark_paid`, at most 64 characters). Anything else is `bad_actor`, and nothing is
  written.
- **A record** keeps its creator's and its last updater's (`updated_by`) attribution, and once
  deleted its deleter's: `created`, `updated` and `deleted` in the reply, each with `via`,
  `token` and `action`. A restore is an update by whoever restored it, and clears the delete's
  attribution.
- **A history row** keeps the same, plus `synthetic` for an entry a migration made for a change
  it could not see (the apps have such entries from before their history existed).
- **An update that changes nothing** changes nothing: no new `version`, no history row, and the
  last updater stays, as an app's update does today.
- **A history keeps a record's newest 500 revisions** (`MaxRevisions`); an older one is removed
  when a change passes the cap, as the apps do, and its bytes leave the quota.
- **A record's id is never given again**, even after the sweep removes it (`AUTOINCREMENT`).
- **The system writer** (`Service.SystemWriter(tx)`) is the one path that writes a record with no
  person, for the server's own work, inside its caller's transaction: an integration's event
  (`integration:<id>`, a create or an update), an agent effect (an update) or a public form's
  publication (a create), each with the action that caused it, and exactly one of them. It has no
  route and no role: its caller (the apps' approved contract, the public form) decides what it
  may write, as `internal/apps/system.go` does today. It still checks the declaration, the record
  size, the quota (its caller releases the reservation after the commit), the refs (a live
  record of the same space), that the space is not archived, that a publication is one of the
  collection's space (`bad_publication`, an unknown one too) and that an update sets at least one
  field (`no_change`). Its rows have no creator, and a
  reader sees the source in `created.system`, `created.publication` or `updated.effect`.

## Who may see what

Four questions, asked in this order, on every operation:

1. **Who is asking?** A session or an access token, belonging to one person. No operation
   takes a user id from its caller's input; the caller comes from the request, as the routes
   get it today: `RequireUser` puts the user in the request's context, and
   `Checker.RequireSpace` checks that user against the space in the path. A routine acts as the person who owns it, and an agent's
   tool as the person in the conversation. The history's `via` says which.
2. **May they be here?** A member of the workspace, not disabled (`access.ErrDisabled`), and
   read or write on the space the collection belongs to. A non-member gets `ErrNotFound`
   (answered `404`), not `403`: the store never says that a space exists to someone outside it.
3. **Which records?** The narrowest of: the space's grant, the app role's scope (when the
   collection has an app), and the collection's scope. The table below is the whole rule.
4. **For how long?** The check is made again in the transaction that writes, and once more
   after a slow read of a public link, as an app's data sources do (`sourceValues` in
   `internal/apps/data_sources.go` reads the approval and the viewer's access again, in a new
   read transaction, after the values were read), so a removal that commits during a read
   releases nothing.

**A collection with an app.** The person's app role decides, inside the space's grant, as
today: an app with no `app_roles` row is unrestricted (every role for a writer of the space,
`reader` for a reader); once it has any, a member with no role of their own gets the app's
default role (the `app_roles` rows with a `NULL` `user_id`), and with no default role they get
nothing. The role's own scope comes from `roleCaps`: `user` reads and changes its own records,
`data_manager` reads and changes every record, `reader` reads every record and changes none.

| App role | Reads, `all` collection | Reads, `own` collection | Creates | Updates and deletes |
|---|---|---|---|---|
| `reader` | every row | none of their own exist, so nothing | no | no |
| `user` | their own (the role's scope) | their own | yes | their own |
| `data_manager` | every row | their own (the collection's scope) | yes | every row it reads |
| `builder`, `publisher` | as the app's release grants, within the space | | | |

**A collection of the space alone (no app).**

| Space grant | Reads, `all` | Reads, `own` | Creates | Updates and deletes |
|---|---|---|---|---|
| owner of a private space (its only user) | every row | every row | yes | every row |
| editor of a shared space | every row | their own | yes | their own in `own`, every row in `all` |
| viewer of a shared space | every row | nothing | no | no |
| archived shared space (an editor reads only, as `Space.access` says) | as above | as above | no | no |

A list reply carries the scope it applied (`"scope": "own"`), so a screen can say "you see the
invoices you created" instead of leaving a person to wonder why they see three of twelve.

Sharing a record with one other person is **not** in the store. Sharing stays per app, as it is
today. A collection that needs "this person sees these rows" uses a field the caller is
compared with (an owner id, an address, a team), checked by a rule the collection declares,
and never by a link. That rule is not in the first release.

## Public links

A public link is the one place where a person who has no login reads data (a public app form,
also in `internal/publish`, only adds a record). This is the list of what it must do, taken from
`internal/publish`:

- The token is random, looked up by a keyed hash (a `serverkey` MAC) and otherwise kept only
  sealed with `serverkey` so its maker can copy it again, never in a log, an audit event or an
  agent's context.
- A link names **one collection, a filter and a list of fields**, never a whole collection with
  no filter, and these are the contract the person approved.
- **A link never returns more than its maker could read.** Each read applies the maker's scope
  as it is at the time of the read, then the link's filter. A link to an `own` collection shows
  the maker's own rows. If the maker can no longer read the space, the link answers as revoked.
- The public read is outside the session, answers `no-store`, `noindex` and `no-referrer`, is
  rate-limited per client address and per token. Unlike today's links, which return one whole
  snapshot, a collection's link returns at most a fixed page size with a cursor.
- It checks, in the read's own transaction, that the link is live, not revoked, that the space
  still has the generation it had and is not archived, and that the maker can still read it.
- A record added later is in the link if the filter selects it. A link is a live filter, not a
  copy: the document links are copies (`publication_snapshots`), and a record link is not.
- What the link may return is the fields the contract lists. A field added later is not in it.
- Making a link needs write on the space and, for an app's collection, `publisher` on the app,
  as a public app form does. A `public` or `password` link needs the workspace's `public_links`
  switch on, at making and at every read, as for a document; a `team` link, which only signed-in
  members of the workspace open, does not.

What is built (`internal/publish/collections.go`, `internal/recordstore/links.go`, migration 0154):
a link is a row of `collection_links`, not of `publications`, since SQLite can't widen that
table's `kind` in place and rebuilding it would cascade into what points at it; it shares the
tokens, their keyed hash and sealed copy, the rate limits, the headers and the `public_links`
switch with the other links. Only `public` links exist so far, and no screen makes them yet: the
place for one is the collection's view in the space, beside the document's Publish dialog, and an
admin's list of the workspace's collection links would go in Settings beside the publications'.
The routes are in [api.md](api.md#public-links-to-a-collection).

## Limits

The limits protect the one SQLite database everyone in the workspace shares, which takes one
write at a time. One request, one reply, and the part of a reply that lands in an agent's context
should stay bounded, and a runaway routine or agent loop should not fill the disk.

| Limit | First value | Why |
|---|---|---|
| Size of one record's `data` | 64 KB | A record is a row, not a file; files stay in the space |
| Page size, list and public link | 100 | Bounds one reply |

Both are settings, not constants: `-record-max-kib` and `-record-page-size`
([configuration.md](configuration.md)), read at start. There is no limit on how many collections or records there
are: the stored bytes of `records` and `record_history` count toward the workspace's existing
storage quota, as files do, and that quota is what stops a runaway writer. Each collection keeps
its bytes in `stored_bytes` (migration 0150), kept by triggers on both tables, and the quota adds
them up per space ([quotas.md](quotas.md)). A create or an update reserves twice the record's
bytes, for the row and its history row, in its own transaction, and is refused over the quota
(`quota.Error`); a delete never is. The commit and the end of the reservation are one step under
the quota's mutex, so a write that measures meanwhile never counts those bytes twice.

## Export, backup and deleted accounts

- The server's backup includes the tables, as it does the whole database. `Service.Export` gives
  a space's collections with the records its caller reads, each with the scope that applies and
  write-only fields only for those who read them, in one read transaction; the personal export
  and the workspace export write it as `collections.json` beside the space's apps
  ([api.md](api.md#export-my-data)). `Service.Import` takes that list into a space, or an app in
  it, as the caller: it declares each collection (write on the space, or `Design` of the app),
  then creates its records with the caller as their creator, never the exported one, each
  checked against the declaration and the limits (a `ref` must point at a record of the target space the caller reads, since the source's ids are not translated) and counted toward the quota, with a history
  row; it is one transaction, so a name already there or one bad record leaves nothing. An import takes at most 10,000 records in all (`MaxImportRecords`; more is `too_many_records`), so one call stays one bounded transaction of the shared database.
- **A deleted account.** `created_by` is `ON DELETE SET NULL`, in `records` and in
  `record_history`. Such a row has no creator, and nobody takes it over: which manager would
  take a deleted account's rows is undecided, so for now (2026-12-15) it is read by those who
  read the collection with the scope `all`, and in an `own` collection by the space's managers
  too, who may also update and delete it, and read its history. Nobody else, an app's
  `data_manager` in an `own` collection included, sees it. A private space is purged with its
  owner.
- **Erasing a person's data** is a manager's update or delete of those rows, followed by an
  erase of the fields that held their personal data.

## What this does not do

- **It hides a field only by write-only.** A role covers a row; the one field-level rule is
  write-only (above). Hiding a field from some readers and not others uses two collections.
- **It does not share a record with another person.** Sharing is per app, as it is now.
- **It does not cross a workspace or a space.** A collection belongs to one space in one
  workspace, a `ref` points inside that space, and a read never joins two.

## Moving the apps' records

The apps' `app_rows` move into the store in this plan, after the store's own operations and
routes work.

- An app has one collection today (`definition.collection` in `internal/apps/app.go`). It
  becomes a `record_collections` row with the app set, its declaration made from the
  collection's fields, and the scope `all`, so the roles decide as they do today (a `user` its
  own records, a `data_manager` and a `reader` every record). The apps' field types are
  `string`, `number`, `boolean`, `date`, `time`, `choice`, `attachment`, `location`,
  `signature` and `barcode`, with `required_when`, options and the capture fields' locks; the
  declaration's types have to cover them before the move.
- `app_rows` become `records` and `app_row_history` becomes `record_history`, keeping ids,
  creators, dates, revisions (the store's `version`) and history, with its `insert`, `update`,
  `delete` and `restore` operations, its actor's agent, access token, action, system and
  publication columns and its `synthetic` entries. One migration of the server's database
  (`internal/db/migrations`, which holds every workspace), in one transaction, with every record
  and history entry compared with its source before it commits.

  The move is migration 0155 (`0155_apps_records_move.sql`), written and tested ahead of the
  switch and run in the release whose apps write through the store (migration 0156), so that
  nothing the apps write after the copy is lost. What it does:

  | Apps | Store |
  |---|---|
  | an app | one collection named `records`, in the app's space and its generation, made by the app's creator at the app's time, with a `declare` entry in `record_collection_history` |
  | the live release's `collection.fields` (the draft's for an app never published) | the declaration, as `Collection.Declaration` in `internal/apps` makes it (the table in "The apps' types"); `TestTheMoveDeclaresEachAppAsItsCollectionDoes` compares the two for every bundled app and every field type |
  | `app_rows.id`, `revision`, `data`, times, `created_by`, `updated_by`, `deleted_by` | the same id, `version`, `data`, times and people; `declared` is 1 |
  | `*_by_agent` | `*_via` `agent`, otherwise `app` |
  | `*_via` (an access token's name), `*_action` | `*_token`, `*_action` (an empty one as none) |
  | `created_system`, `updated_system`, `updated_agent_effect`, `created_publication` | `created_system`, `updated_system`, `updated_effect`, `created_publication` |
  | `app_row_history`, in its order | `record_history`, `insert` as `create`, with the record's creator, the actor, `via`, token, action, system, effect, publication and `synthetic` |

  Before it commits it compares, per app, the number of records and of history entries and the
  collection's stored bytes, and that every app has exactly one collection; and it finds each
  record by its id, and each history entry by its record and version, with the same data, times,
  people and attribution (each column of the table above), one row at a time, so no check ever
  builds a string of an app's whole history, which SQLite would refuse past its length limit; it also refuses to run when an
  app already has a collection or a store record already has an id an app's record has. Each
  check is a named constraint, so a failure names it (`CHECK constraint failed: record_count`),
  and aborts the transaction, which leaves both sides as they were. Then `app_rows` and `app_row_history` refuse every insert, change and delete,
  a change of their id (`rowid`) included, except their foreign keys' own (a deleted user,
  publication or app, whose rows go with it). A person's columns (`created_by`, `updated_by`,
  `deleted_by`, `created_publication`, and the history's `actor`) may still be set to none,
  since a purged account becomes "Deleted user" there as everywhere; the store's copies are
  `ON DELETE SET NULL` too, so the purge's delete of the account clears both.

  The store's ids start at 1000000000 (migration 0153), so that a record the store makes
  before the move never takes an id an app's record has or will have; the move leaves the
  counter above every id the apps gave or reserved (`app_row_ids`). The records the store made
  before 0153, which started at 1 like the apps' rows, are renumbered above that floor in their
  order, with their history and every ref to them (a ref field, a list of refs or a removed one,
  in a record or a history entry, written as a whole number or as `1.0` or `1e0`, and a ref
  field's default in a declaration and in the declaration's history), so the move never finds
  an id taken. From 0153 until the move, each side's counter follows the other's (a trigger on
  each insert), so the store and the apps never give the same id whatever their counters were.
  Ids stay at most 2^53 − 1, which JSON clients read exactly: a database whose renumbering
  would pass it stops at 0153 with `record_ids_room` and changes nothing.
- The apps write their collection through the app writer (`recordstore.OpenApp`, in
  `internal/recordstore/apps.go`), inside the apps' own transaction, after the apps' role checks
  and their own validation, which stay in `internal/apps`: `Create`, `Update`, `Delete` and
  `Restore` take the time, the person or source and the attribution the apps give
  (`AppWrite`), write the record and its history row as the store's writes do (the newest 500
  revisions), and change a record only from the version the caller read
  (`ErrRecordNotFound` otherwise, with nothing written). They reserve storage as the store's
  writes do (twice the data for a create or an update, the history row for a restore, nothing
  for a delete), through the reservation the apps hold until their commit, and only once the
  version and the deleted state are checked, so a refused reservation leaves the record as it
  was. An update to the data the record already has writes nothing. A write given no time is
  stamped with one time, the same in the record and its history. The writer opens an app's
  collection only in its space's generation and never in an archived space (`ErrForbidden`),
  and refuses a write whose source is unclear (`bad_actor`: more than one of an integration,
  an effect and a publication, a negative id, an action or token the store's own writes
  refuse) or a publication of another space (`bad_publication`).
- An app's release may replace its collection's declaration (`recordstore.DeclareApp`), with
  the publisher's acknowledgement, as an app's publish does today: any change is taken, and
  every field the new declaration drops is kept as removed, so values that no longer fit are
  hidden, not deleted. A plain collection keeps the table of changes.
- The store's own routes (a collection's reads, changes and erases, links to it), the agent's
  record tools, the export and import, public links, the system writer and the store's
  retention sweep never see an app's collection named `records`: it is the
  apps', read and written through the apps' roles. Declaring a collection of that name at an
  app is `reserved_name`; a space's own collection may have the name.
- An app's delete is a tombstone (`deleted_at`): the record can be restored by whoever may
  change it, and the retention sweep (`internal/apps/retention.go`) removes it after the
  operator's window. The store's delete keeps that (migration 0151), with the same window and
  the same sweep, which removes an app's tombstones and their history through
  `recordstore.PurgeAppRecords`. The apps' cap of 5000 records and 4 MiB is gone: an app's
  records count toward the storage quota ([quotas.md](quotas.md)), and a write over it is `507`
  (a reply, payment link or event of an integration, a message or a scheduled action ends with
  its own quota or refusal code).
- Since migration 0156 every write of the apps goes through the app writer: their actions, apply
  and restore, the system writer, public forms, payment links, effects and their outbox,
  scheduled actions, offline replays and messages. An app's collection is made with the app (the
  trigger `apps_record_collection`) and declared from its draft until its first release, then
  from each release it publishes or rolls back to. The tables that named an app's record
  (operations, effects and their cards, photos, search, payment references and links, message
  receipts and sends) are rebuilt with their foreign keys on `records`, their rows and counters
  kept, and the search queue is filled by triggers on `records` for the apps' collections only.
  `app_rows` and `app_row_history` are renamed `app_rows_moved` and `app_row_history_moved`, and
  views of the old names over the store, with `INSTEAD OF` triggers for tests' fixtures, keep the
  apps' reads working until they read through the store. Migration 0157 drops the views, their
  triggers and `app_row_ids` once the apps read through the store, and moves the two search
  triggers that queued an app's records on release and archive to `records`; no server code
  reads or writes the old names (a test checks). The store's counter alone gives ids from then
  on.
- An app's records and history keep the rules the old tables had (migration 0156): a history
  entry of an app's collection is never rewritten (only a deleted account or publication clears
  its column, and the history is deleted with its record by the sweep and the cap on
  revisions), an app's record never leaves its collection, and its version never goes back. A
  plain collection's history is still rewritten by an erase, as before.
- The apps' record actions, screens, history, search, export, offline download, agent app tools
  and data sources read and write through the store's interface: the app's collection
  (`recordstore.AppRecordsFrom`, `AppHistoryFrom`), its counts (`recordstore.CountApp`,
  `AppCounts`) and the scope of a person's role (`recordaccess.ForApp`, `Decision.Sees`), the
  same rule the store's own collections follow. The apps keep only what is theirs: the role
  itself, asked of `internal/access` (`recordReads`). `countRows`, `rowCounts` and `sees` are
  gone.
- `app_rows` and `app_row_history` are gone (migration 0294 dropped the last of them, the frozen
  copies `app_rows_moved` and `app_row_history_moved` that 0156 kept read-only for one release).
  They were never a way back: a server of an earlier release refuses to start on a database with
  a migration it doesn't know, and going back is restoring the backup taken before the upgrade
  ([install.md](install.md#upgrade-and-rollback)). No schema object names them (a test checks),
  and the retention sweep removes a deleted record and its history from the store alone.
- A published release and a draft see the same records, as the store promises. Today a draft's
  preview in the builder runs on sample rows the server never stores.

## The agent tools

A conversation saves and reads records without an app through seven tools
(`internal/agenttools/tools.json`): `list_record_collections`, `declare_record_collection`,
`list_records`, `get_record`, `create_record`, `update_record` and `delete_record`.

- **Who.** The sidecar's tools act for the conversation's owner, a CLI conversation's for its owner,
  and MCP for the access token's user ([mcp.md](mcp.md)). The tool asks `access.Checker` for the
  space, in the conversation's or token's workspace, before it calls the store, which asks again in
  its own transaction. Another person's space, or a space of another workspace, is `404`.
- **`via`.** The history says `agent` for a tool call, and `cli` for `taskto records` (below).
- **Approval.** The four tools that change something are `read_only: false`, so a CLI conversation
  asks its owner before each call, as for every other write ([cli-tools.md](cli-tools.md)), and an
  MCP client sees `readOnlyHint: false`.
- **Retries.** `create_record` requires a `client_key`: a create sent again with the same key, by the
  same person, returns the first record.
- **Write-only fields** are left out of what the store returns, so a tool's reply never carries one
  for a person who can't read it. A `409` says the record's current version and asks to read it
  again, without the record.
- **Every reply fits one tool result (64 KiB).** A write that committed always answers with its
  record. A record too large for a reply comes back with the values of the fields named in `cut`
  shown cut short (a string's start, a list's first items, the shortest cut that fits); they are
  stored whole, and the tools never show the rest. A page too long is asked again with half the
  records, and its `next` goes on from its last record. `get_record` with `history` returns the
  history alone, each entry cut to a quarter of a reply and the oldest left out when it doesn't
  fit (`omitted`), and it is read even when the record was deleted, for whoever may read a deleted
  record's history. `list_record_collections` pages by `offset`, and `declare_record_collection`
  answers with the collection's id, name and version only.

### The CLI

`taskto records` runs the same seven tools from a script, as the person whose access token it
holds (`TASKTO_TOKEN`, or `-token-file`): it calls the server's MCP endpoint (`-url` or
`TASKTO_URL`) and sends the header `Taskto-Via: cli`, so the history says `cli`. The header only
labels the history and gives no access the token doesn't have. The token is sent over `https`
only, or over `http` to a loopback address, and only to the endpoint's own scheme and host: a
redirect elsewhere is refused before anything is sent.

```sh
export TASKTO_URL=https://taskto.example.com TASKTO_TOKEN=ttp_…
taskto records declare -space 4 -name payments -declaration '{"fields": {"name": {"type": "string", "required": true}, "amount": {"type": "integer"}}, "scope": "own"}'
taskto records create -space 4 -collection payments -key 2026-12/rent -fields '{"name": "rent", "amount": 900}'
taskto records list -space 4 -collection payments -filters '[{"field": "amount", "op": ">=", "value": 500}]'
taskto records update -space 4 -collection payments -id 12 -version 1 -fields '{"amount": 950}'
taskto records get -space 4 -collection payments -id 12 -history
```

Each command prints the tool's JSON reply; a refusal is its message on standard error and exit
status 1. A JSON flag takes `-` to read standard input. A `create` needs `-key`, the
`client_key` that makes a retry of the same command one record.

## Plan

1. **The check, alone.** One package with `Scope`, `Role` and a check function that implements
   the two tables above, tested against the cases `internal/access/apps_test.go` already has
   for roles, their scopes and the space's cap. No
   tables yet.
2. **Collections and their declarations.** `record_collections`, the declaration check, the
   table of allowed changes, write-only fields, field names and types, erasing a removed field.
3. **The records and their tests.** `records` and `record_history`, the five operations, the
   filter and sort on declared fields, write-only fields kept out of replies, filters and
   history, the `version` refusal, `client_key`, the limits, export and import. Tests for the
   scopes in both tables, for a role removed mid-write, for a count that shows only the caller's
   rows, and for a filter naming an undeclared or unreadable field.
4. **The HTTP routes**, under the space's and the app's own, with the same `apierr` codes.
5. **The agent tools and the CLI**, so a conversation or a script can save and read without an
   app.
6. **Moving the apps' records** into the store, as the section above says.
7. **Public links**, last, and off until the workspace's switch is on.

Postgres is not in this plan. SQLite holds the rows the server has today, and a second engine
is a second set of statements to keep in step. The store's SQL stays plain enough to move.

## Decisions

Made on 2026-12-14, after the review of the second revision.

| # | Question | Decision |
|---|---|---|
| 1 | Is a collection's scope decided by the collection, by the app's role, or by both? | **Both, and the narrower wins.** An app often needs one `own` collection (answers) beside one `all` collection (questions), which a role alone cannot say. The list reply names the scope it applied, so a screen can explain it. |
| 2 | Should a `data_manager` read rows of an `own` collection? | **No.** Today an app has no per-collection scope and a `data_manager` reads every record of its app; the moved apps' collections are `all`, so that stays. A collection a manager must see is declared `all`. |
| 3 | Is a filter on a public link enough, or does a link need to be a snapshot? | **A live filter**, bounded by the maker's scope at read time, with a fixed field list. |
| 4 | Do the rows go in this server, or in the space's git repository beside its documents? | **In this server (SQLite).** A list of a thousand rows with a filter is a query, not a file read, and `record_history` gives the history git would have. |
| 5 | Is there a field-level rule in the first release? | **Yes, write-only fields**, as "Write-only fields" says. No other field rule. |
| 6 | Do the apps move from `app_rows` to the store? | **Yes, in this plan** (step 6), as "Moving the apps' records" says. |
| 7 | Can a collection belong to a space without an app? | **Yes.** It uses the space's grants, as the second table in "Who may see what" says. |
| 8 | How may a declaration change? | **Only in ways that keep every row valid and its meaning**, as the table of changes says. A removed field added back with the same type brings its old values back. |
| 9 | Which limits? | **Per request only**: record size and page size, as settings. Disk use counts toward the existing storage quota. |
