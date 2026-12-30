# Starter packs

A starter pack is a ready-made set of things for a new team's workspace: a shared space with a
board and a starter glossary, workspace skills and a few of the [bundled app templates](templates.md).
Packs come with the server, in the program itself. This page is about the pack's **format** and
its loader (`internal/starterpacks`), and the [ledger and the preview](#the-ledger-and-the-preview).
Spaces, boards, glossaries, workspace skills and apps are applied by `Service.Apply`, and the preview writes nothing. A workspace admin lists, previews and applies a pack
through [three routes](#the-admin-routes) and [a screen](#the-screen).

## What a pack contains

One JSON file in [`internal/starterpacks/bundled/`](../internal/starterpacks/bundled/), named after
its `id`:

| Field | Meaning |
|---|---|
| `format_version` | The version of this format, `1`; a server reads only the version it knows. |
| `id`, `version` | The pack's id (lowercase letters, digits and `-`, from a letter, at most 40 characters) and its own version, from 1. |
| `name`, `description` | The pack's text. |
| `spaces` | At most 10 shared spaces: `key`, `name`, `boards` (`key`, `name`; at most 10), an optional `glossary` (Markdown of the space's `glossary.md`) and `apps` (`key`, `template`, `template_version`, optional `board`; at most 10). |
| `skills` | At most 20 workspace skills: `key`, `name` (the skill's own name, the same in every language), `title`, `description`, `body`. |

Every visible text (`name`, `description`, `title`, `body`, `glossary`) is an object with exactly
two members, `en` and `pt-BR`, both required: the admin chooses the language when a pack is previewed. A
third language, a missing one or an empty one is refused.

Each item has a `key`: lowercase letters, digits and `-`, unique in the whole pack across spaces,
boards, apps and skills. A key is what a later record of an applied pack keys on, so it is the same in
every language and never changes when a visible name does; renaming a board never makes a second one.
An app's `board` names a board of **its own space** in the same pack.

## What `Parse` refuses

A pack is read like an app template (`apps.ParseTemplate`): unknown fields, a second JSON value after
the first, a file over 512 KiB, an unknown `format_version`, a missing language, a duplicate or badly
formed key, a board that is not in the app's space, more items than the limits above, and any text that
is not valid text, with a control character (a line break and a tab are allowed in a glossary and a skill's body) or over its length. The checks the rest of the server
already has are reused, not copied:

- A skill passes `skills.ValidateInput` in each language, so its name, title, description and body
  have the limits and the text-only rules of every other skill. The bundled skills are equal to the
  [recommended personal skills](skills.md) (a test checks it).
- A glossary is read by `dictation.ParseGlossary`: its list items are the terms dictation uses, so
  every list item must be a term the glossary accepts and the explanation around them must not
  be list items; code fences and front matter are refused.
- An app names a bundled template and the version that is bundled. A template that declares an
  integration slot or a data source is refused in a bundled pack.

## What a pack never contains

Written for a security questionnaire; it is a description of this feature, not a certification, and it
makes no claim that a third party has audited it.

A pack file holds, and applying one creates, **only** these kinds of thing: shared spaces (a name), boards
(a name, in a pack's space), a starter `glossary.md` (Markdown text), workspace skills (name, title,
description and text, created disabled) and draft apps from bundled templates. It never holds, and an
apply never makes:

| Never | What holds that line |
|---|---|
| a secret, token, password, provider key or API key | the format has no field for one; every string is scanned by `internal/secretscan` |
| an integration binding or approval, a webhook, a data source approval | a template that declares an integration slot or a data source is refused at load and at apply; the installed app has no live release and no approval |
| a record, a photo, an attachment | an app is installed as a draft with no records; the format has no field for data |
| an email address, a link, a host name, a user id | every string is refused when it holds a link or an email address; no id of a person is in the format |
| a member, a role, an invitation, a group | a space has only the applying admin; an app gets only its template's own roles, exactly as installing it by hand does |
| a conversation, a routine, a budget, a policy | the format has no field for one |

Besides the closed list:

- A file with any field outside the format is refused as a whole.
- Packs are in the binary: nothing is fetched, no file path is read, and there is no catalog. Previewing
  or applying a pack sends nothing outside the server.
- Nothing that exists is overwritten or deleted: an existing glossary, skill, space, board or app of the
  same name is left alone and reported.
- Skill names are unique in a pack, since a workspace's skills are unique by name.
- The ledger (`starter_pack_applications`, `starter_pack_items`) holds ids, keys and counts only, and the audit
  event of an apply holds the pack's id and version, the language and counts, never a name or text.

### How it was checked

Each line is a test that fails when its guard is removed.

| Claim | Tests |
|---|---|
| the format holds nothing else, and a bundled pack has no secret-like field | `TestPackFileRejectsUnknownFields`, `TestPackContainsNoSecretLikeFields`, `TestTheBundledPackAddsNoPeopleRolesOrRecords`, `TestStarterPackRepliesHaveOnlyTheClosedFields` |
| no integration, data source or role beyond the template's | `TestPackRefusesATemplateWithAnIntegrationOrDataSlot`, `TestPackAppsAreDraftsWithNoApprovalOrBinding`, `TestAnAppWithAnIntegrationOrADataSourceIsRefusedAtApply`, `TestAppRolesAreOnlyTheTemplates`, `TestATemplateWithNoRolesIsRefusedNotWidened` |
| a space has only the applying admin | `TestASpaceMadeByAPackHasOnlyTheAdmin` |
| a preview writes nothing | `TestPreviewWritesNothing`, `TestPreviewRouteWritesNothingAndAuditsNothing` |
| applying twice makes nothing twice, and nothing is overwritten | `TestApplyIsIdempotent`, `TestApplyRouteIsIdempotent`, `TestApplyNeverOverwritesAGlossary`, `TestApplyNeverOverwritesASkill`, `TestAppNameInUseIsReportedAndNotBlocked` |
| only a workspace admin, only in their own workspace | `TestStarterPackRoutesAreAdminOnly`, `TestApplyIsAdminOnly`, `TestApplyNeverCrossesWorkspaces`, `TestPreviewNeverCrossesWorkspaces`, `TestStarterPackListNeverShowsAnotherWorkspacesLedger` |
| audited once, with counts only, and a refused apply audits nothing | `TestApplyAuditsOnceAndARefusedApplyAuditsNone`, `TestApplyRouteAuditsOnceAndARefusedApplyAuditsNone`, `TestAuditEventHoldsOnlyCounts` |
| nothing is sent outside the server | `TestThePackageMakesNoOutboundCall` |
| the ledger holds only what it may and keeps a removed item removed | `TestTheLedgerRefusesWhatItMustNotHold`, `TestLedgerSurvivesAGlossaryBeingEditedOrDeleted` |
| the checklist step comes from the ledger of the workspace asking | `TestChecklistPackStepIsDerivedFromTheLedger`, `TestChecklistPackStepIgnoresAnotherWorkspacesLedger`, `TestChecklistPackStepIsOptionalAndNeverBlocksComplete`, `TestChecklistPackStepSkipAndDismissAreAdminOnly` |

## Adding a bundled pack

1. Write `internal/starterpacks/bundled/<id>.json` in the format above, with both languages.
2. Use only templates that are bundled (`internal/apps/templates/`) and name their current `version`.
3. Add the id to the list in `TestBundledPacksAreValid`, so a pack can't appear or go missing
   unnoticed. `go test ./internal/starterpacks/...` then checks the pack against every rule here.

## The `team-basics` pack

A generic default for a small team, not tied to a business: a shared space (Team) with a Team tasks
board and a starter glossary of a few common words, the three workspace skills (meeting notes, weekly
update and plain language) and the Team tasks, Daily report and Equipment checkout templates.

## The ledger and the preview

Two tables record what a pack made, by ids and keys only (no name, text or glossary term; a
[retention](data-retention.md) row each): `starter_pack_applications` (one row per apply: the pack, its version,
the language, who applied, when, whether it is running or finished, and counts) and `starter_pack_items`
(one row per workspace, pack and item key: the kind and the id of the object, with the generation of the space
it is in). Nothing names an object by a foreign key, so an object that is archived or deleted afterwards
leaves its row and the item is never made again. A glossary's item key is `<space key>:glossary`, since a
glossary has no key of its own.

`Service.Preview` is what an apply will be built on. It reads the database in one read transaction, checks again in
it that the caller is an enabled admin of the workspace, and returns a plan of every item of the pack with its text in the chosen
language, so the admin sees what would be made. It writes no row, no file and no audit event, and sends
nothing outside the server (the package imports no outbound client, and a test checks it). Nothing is selected unless the
admin names it. Whether a space already has a `glossary.md` is not in the database: it is read from the knowledge
base's store just before the preview's transaction, outside its snapshot, so a glossary written or removed while the preview runs can
show as it was a moment before or after the rest. An apply decides again under the space's write lock. Each item's state:

| State | Meaning |
|---|---|
| `create` | selected, and an apply would make it |
| `applied` | the ledger has it and the object still exists |
| `removed` | the ledger has it and the object is archived or gone; it is not offered again |
| `not_selected` | not chosen |
| `name_in_use` | a shared space, a board or an app of the same name exists; an apply never makes the item, selected or not |
| `skipped_exists` | a workspace skill of the same name or a `glossary.md` exists; never overwritten (the one exception is a glossary a crashed apply wrote, which shows as `create` and is adopted, [below](#applying-the-glossary)) |
| `refused` | selected, and an apply could not make it, with a `reason` |

An apply's result adds two states: `created` (the apply made it) and `adopted` (a glossary a crashed apply wrote, found again and
recorded without writing, [below](#applying-the-glossary)). An item of a result may also carry `code` (the error code behind a refusal)
and, for a glossary written while the workspace's upload secret scan is on `warn`, `secret_findings` (the kind and line of each finding, never the matched text).

A refusal's reason is `not_writable` (the admin cannot write the space the item goes in, or it is archived),
`limit` (the workspace's skills are at their cap), `quota` (the glossary would go over the storage quota), `write_refused` (the knowledge base refused the glossary when it was written: the upload secret scan or a size limit, with the error `code`),
`write_failed` (the write failed for a reason the server did not expect, such as a disk error or a storage figure it could not measure; the `code` says which when there is one, the apply still finishes and the admin can apply again),
`workspace_closing` (the workspace has a deletion pending, so every item is refused),
`template_missing`, `template_not_allowed`, `template_without_roles`, `needs_board` or `needs_item`. A board needs its space and an app its space and the pack's board for
it, each selected or applied; the item lists them in `missing`. The reply is `starterpacks.Plan`
(`internal/apitypes`), with a `digest` of the whole plan.

## Applying spaces and boards

`Service.Apply(caller, workspace, pack, locale, selected, digest)` runs in one write transaction. It checks again that the
caller is an enabled admin, runs the preview again inside the transaction and compares its `digest` with the one the admin saw:
a plan that differs is `409 starter_pack_changed` and nothing is written. The one exception is a plan in which every
item the admin selected is by now `applied` or `removed` (another admin applied it first, or this is a repeat): the apply
reports those items as applied and writes nothing. Otherwise each `create` item is made in the pack's order, never over
anything that exists and never deleting:

- A space is made by `access.Checker.CreateSharedTx`, the code of the create-space route, with its `space_created` event. It has
  one member, the applying admin, as editor; no member, role or app role is added.
- A board is made by `boards.Service.CreateBoardTx` in a space the admin can write, with the board's own checks.
- Each object's `starter_pack_items` row is inserted in the same transaction, so there is no moment with an object and no
  row, or a row and no object: a crash or a refusal in the middle rolls the whole apply back and a retry makes each item once.
  This holds for spaces and boards only, because both are rows of the SQLite database and nothing else: a shared space's
  directory is made lazily by `access.OpenRoot` when a file is first written, not by the apply. So these two kinds need no
  claim or adoption step.
- Two admins applying at once are serialized by SQLite's `BEGIN IMMEDIATE` (`_txlock=immediate` on the connection), with the
  plan read inside that transaction: the second apply starts after the first has committed, runs its preview again, finds the
  first's ledger rows and reports `applied`. The ledger's unique key (workspace, pack and item key) is defense in depth
  and is not what makes the apply safe.
- The apply holds the database's write lock for its whole run, including the plan's read of the knowledge store's git
  metadata (whether a space has a `glossary.md`), so another write waits for it.
- An app item is refused `not_supported_yet` when the service has no apps service, and a skill item when it has no skills store (see [the apps](#applying-the-apps) and [the skills](#applying-skills)). The glossary and the skills do not
  fit this shape (it is written to git, which cannot share the database transaction) and has [its own protocol](#applying-the-glossary).
  Spaces and boards do not use the application row's `running` state: it is `running` only inside the open transaction, so no other
  reader ever sees it.
- `CreateSharedTx` applies the create-space route's name rule itself (trimmed, 1 to 100 characters, `space_name_length`), so
  every caller stores the same trimmed name and `name_in_use` compares trimmed text; the loader trims the pack's names
  for the same reason. It does not check the caller's role: the caller must have checked the admin role again in the
  same transaction, as `Apply` does.

The `starter_pack_applications` row is `running` while the transaction works and `finished`, with the counts of spaces and
boards, when it commits (the glossaries, skills and apps are counted when they are written). One `starter_pack_applied` audit event is written in that transaction: the pack's id and version,
the language and the counts `created`, `applied_before`, `skipped` and `refused`, never a name or text. `skipped` includes the items that were not selected. An apply that makes
nothing, or is refused, writes no event (and no application row, except that an apply that only meant to write a glossary leaves a finished row with zero counts). The reply is `starterpacks.Result`: the counts and
each item's `state` (`created`, or the preview's states) and `reason`.

## Applying the glossary

A space's `glossary.md` is a document in the space's git repository, so it cannot be written in the apply's database transaction.
The apply therefore uses claim, write and adopt, and only the knowledge base ever writes the repository:

1. **Claim.** The first transaction creates the spaces and boards and their ledger rows as above, but leaves the
   `starter_pack_applications` row `running` and commits it. That committed row is the claim; the glossary's own ledger row does not exist yet.
2. **Write.** After the commit, for each selected glossary, the server checks again, in a short read-only transaction, that the caller is
   still an enabled admin of the workspace and that the workspace is not closing (otherwise the item is refused `not_writable` or
   `workspace_closing`), and that the admin may write that shared space
   (not archived, the space's generation unchanged, never a private space), and calls `knowledge.Store.Put` with an empty base,
   as the applying admin, with the fixed commit message `Add the starter glossary` (no free text). `Put` decides under the space's
   write lock and refuses a path that exists, so the pack never overwrites a glossary and never leaves a `glossary (2).md`; it also runs
   the workspace's upload secret scan and the storage quota. A refusal is reported as `refused` with the reason (`quota`,
   `not_writable`, `write_refused` or `write_failed`) and the error `code` where there is one, and an error the server did not expect is reported
   the same way and never fails the request, so the next step always runs; an existing file is `skipped_exists`.
3. **Settle.** A second transaction inserts the glossary's ledger row (the space's id and generation), ends the claim by finishing
   the application row, and records the one `starter_pack_applied` event.

A crash between the commit of the write and the second transaction leaves the file and a `running` application with no ledger row. The next
apply of the same pack and language, by any admin, **adopts** the file (the item is `adopted`, nothing is written, and the same
second transaction records it) only when all three hold: such an unfinished application exists, no apply of this server process is still
holding it (one server process uses a data directory, so a `running` row nobody holds is a crashed one), and the file is byte for byte the pack's text
in that language. The preview shows that case as `create`. In every other case, a glossary that exists is left alone
and reported `skipped_exists`, including a file that equals the pack's text with no unfinished application.

Every apply of a workspace that is not refused starts by ending the workspace's unfinished applications that no apply of this process holds,
of any pack and language, in the transaction that claims or finishes it, and records each one's `starter_pack_applied` event with the
counts of what it made (as the admin who applied it, or with no actor when that account has been purged). This holds when the retry selects
other items, no glossary or nothing to create. Only an unfinished application of the same pack and language lets a glossary be adopted, so
a glossary whose crashed application a different pack's apply ended first is reported `skipped_exists` and left alone. A crash before the write is
healed the same way: the retry finds no file and writes it once.

The glossary applies only to a shared space that the pack made or one already in the ledger, and that the admin may write. The preview
lists a glossary's `terms`, which are what dictation will use. Once the ledger row exists the item is `applied`, or `removed` when the file or
the space is gone later, and an apply never writes it again; to start over the admin edits the file as any document.

## Applying the apps

An app item installs one [bundled template](templates.md) into the pack's space as a **draft**, with the code of the
template install itself (`apps.Service.InstallBundled`, the path of the install route and the agent's tool), never a copy of it. Like the glossary it
cannot share the claim's transaction, because the apps' service writes in its own, so it follows the same claim and write, after the
claim commits; unlike the glossary it needs no adoption step, because the app and its ledger row are written in **one transaction**: the ledger row
is inserted by a hook the install runs inside its own write (`apps.CreatedHook`), after the app row and its roles, so a crash or a refusal
leaves both or neither, and a retry installs the app once.

- **What the apply checks again, inside that transaction.** That the caller is still an enabled admin of the workspace, that the workspace
  is not closing, that the space is still the shared space of the same generation and not archived, that the board a template uses is still the
  pack's live board, and that the item has no ledger row yet (another apply made it first: the item is `applied`). The install itself checks the admin's write access to the space.
- **What the app gets.** Only what the install gives a template by hand: the roles of the template (`roles.installer` for the applying admin,
  `roles.members` as the space's default), nothing for anyone else. A template with no `roles` would leave a shared space's app open to
  every writer of the space, so it is refused at preview and apply with `template_without_roles` and never widened; `InstallBundled` itself
  refuses a template with no roles, an integration slot or a data source, so no caller can get around the plan. The app has no live release,
  records, attachments, approvals or schedules; publishing it stays the person's own step.
- **Templates a bundled pack can install.** A template that declares an integration slot or a data source is refused with
  `template_not_allowed` even when a pack names it (the loader refuses it too), so an apply never needs an admin's approval and binds no integration.
- **Without an apps service** an app item is refused `not_supported_yet` and no claim is made for it.
- **The board.** A template that makes cards on a board (`needs_board` in the app's [template list](templates.md)) takes the pack's board its item
  names, as the board the install chooses: the board's id from the ledger and the pack's space. The board item must be selected or applied
  (`needs_item` otherwise), and a template that needs one while the pack names none is refused `needs_board`.
- **Name in use.** An app of the same name (any case, not archived) in the space that the pack did not make is `name_in_use`: the apply
  never makes the pack's app next to it, whether or not the admin selected it, and the rest of the apply goes on. The admin who does want a second
  app of that name installs the template by hand, as the [install dialog](templates.md) always allowed. The name is the template's own, in the pack's language.
- **Idempotence.** An app with a ledger row is `applied`, even when it was renamed, and `removed` (not made again) when it was archived or deleted.
- **Language.** The app is installed in the language of the apply, as the pack's own text is: its name, screens, choices and widgets
  ([templates.md](templates.md#languages)), and the preview's name, description and widgets are in it too.
- **What the preview shows.** The item's `app` is the template's summary (`apps.TemplateInfo`: name, description, captures, widgets and
  `needs_board`) and, for a shared space, the `roles` the template gives, so the admin sees who would get access before applying.
- A failure is a per-item refusal that does not fail the apply: `not_writable`, `workspace_closing`, `limit` (the space has the most apps it
  may), `write_refused` (the install refused the definition or the board) or `write_failed` (anything else), and the apply still finishes.
  The audit event counts the apps in `created`, and the application row's `apps` column holds the count.

## Applying skills

A workspace skill is a row of the SQLite database, but it is made by the skills store (`skills.Store.CreateAnd`) and not in
the apply's own transaction, so that the store's own checks and its `skill_created` audit event are the ones every other
workspace skill has. The apply therefore claims first, as for the glossary, and writes each skill after the claim commits:

1. **Check.** In a short read-only transaction the server checks again that the caller is still an enabled admin of the
   workspace and that the workspace is not closing (otherwise the item is refused `not_writable` or `workspace_closing`).
2. **Create.** `CreateAnd` runs in one transaction: the store checks the admin role again, the name's length and text rules,
   the cap of 200 skills for the workspace scope and the name's uniqueness, inserts the skill, records `skill_created` (scope and
   name only, never the title or the text), and calls the apply's `after` function with the new skill's id. That function first reads the workspace's suspension again in the same transaction (a workspace with a deletion pending refuses with `workspace_closing`, and the skill, its event and its row roll back together), then inserts the
   skill's `starter_pack_items` row in the same transaction, so there is no moment with a skill and no row, or a row and no skill.
3. **Result.** A name taken in between is `skipped_exists` and the existing skill is never changed; a full scope is `refused` with the
   reason `limit` and the code `too_many_skills`; a text the store refuses is `refused` with `write_refused` and its code; another
   failure is `write_failed`. The other items still run. A ledger row found afterwards (another admin applied the same item first)
   is reported `applied`.

A skill the pack made is created **disabled**, and the preview says so (`starts_disabled`), because an enabled workspace skill changes
what the agent does for every member: the admin reads each skill in the preview, applies, and turns the ones they want on in
Settings. Its origin is `pack:<id>@<version>`. It is an ordinary skill after that: the admin can edit, disable or delete it, and the
next preview shows it as `applied`, or `removed` once deleted, and never makes it again. The agent policy applies to it as to any
workspace skill. A person's own skills and the skills of a space are never touched, and a skill of the same name in one of those
scopes is not a clash. A crash between the claim and the write leaves a `running` application, which the next apply ends as for the
glossary; a skill already made then has its ledger row and shows as `applied`.

## The admin routes

Three routes under `/api/workspaces/{workspace}/starter-packs` ([the API](api.md#starter-packs)) are for a workspace admin with a browser session
only: a member gets `admin_only`, an access token `token_refused` and a person outside the workspace `workspace_not_found`. They are mounted
with the real skills store and apps service, so every kind of item applies on a running server.

- **List** (`GET`): the bundled packs in the admin's language, each with its counts and, for every item, only its key, kind and whether the
  workspace's ledger has it, so a screen can say "applied" without a preview. It holds no text of an item, no name or id of anything the
  workspace made, and nothing of another workspace's ledger.
- **Preview** (`POST …/{pack}/preview`): the plan of [the preview](#the-ledger-and-the-preview) for the language and the keys the admin
  selected. It is a POST because it carries a body; it writes nothing and is not audited.
- **Apply** (`POST …/{pack}/apply`): the same selection with the `digest` of the plan the admin saw. A plan that changed is `starter_pack_changed`
  and nothing is written. One apply runs in a workspace at a time: a second one that arrives meanwhile, such as a double click, is
  `starter_pack_busy` and writes nothing, and the next request finds the first one's items applied. Applying twice makes nothing twice.
- **Limits.** Each POST takes at most 16 KiB of JSON, and an admin may send 60 previews and 20 applies a minute (`starter_pack_rate_limited`,
  with `Retry-After`).
- **Codes.** Every refusal reason of an item (`not_writable`, `limit`, `quota`, `workspace_closing`, `template_missing`, `needs_item`,
  `not_supported_yet`, `write_refused`, `write_failed`, `template_not_allowed`, `template_without_roles`, `needs_board`) has a code
  `starter_pack_<reason>` that the web app translates in English and Brazilian Portuguese, next to `starter_pack_busy` and
  `starter_pack_rate_limited`.

The replies are fixed structs and a test lists their fields, so a field that could carry a person's text or the id of another workspace
cannot be added without changing it.

## The setup checklist step

The first-run [setup checklist](api.md#setup-checklist) on an admin's Home has an optional step, `starter_pack`
("Start from a starter pack"), that links to Settings → Starter packs. It is never ticked by hand: it is done when
the workspace's ledger has at least one finished application (`starter_pack_applications.state = 'finished'`), read
as a yes or no for that workspace only, so another workspace's ledger, an apply still running and a preview never
count. It is optional: it never holds the checklist open, in a team or a solo workspace, and an admin may skip it or
dismiss the whole list like any other step (the skip is stored per workspace, and a step that is done shows as done
even if it was skipped). The checklist reads no name, id or text of anything a pack made.

## The screen

Settings → Workspace and people → Starter packs (`web/src/settings/StarterPacksTab.tsx`, admins only: the entry is not in the
member's Settings and the routes refuse a member) lists each bundled pack with what it holds and how many of its items are applied.
Choosing a pack opens a dialog (`StarterPackDialog.tsx`):

- It starts in the admin's language and offers English and Brazilian Portuguese. The text on screen is the text that is created, so
  changing the language previews the pack again with the same choices.
- Every item is a checkbox with its own label (kind and name) in a list, in the pack's order, with its state in plain words, the space
  it goes in, and its full text: a skill's title, description and whole body, a glossary's terms, an app's description and the access
  its template gives. Nothing is selected at first.
- Choosing an item chooses the items it needs (a board or glossary its space, an app its space and its board), each with the line
  "Selected together because … needs it", and clearing a space clears what needs it. An item that is applied, removed, already exists or has a name
  in use cannot be chosen, and a refused one says why.
- Apply sends the chosen keys with the `digest` of the plan on screen and stays unavailable while the plan loads or when no item would be
  created. A `starter_pack_changed` or `starter_pack_busy` answer shows its translated message and previews again.
- The result replaces the list: a status line with the counts (announced to a screen reader), a link to each space, board, glossary and app it made
  (the space is found by name among the admin's spaces), a link to Skills when skills were made, a link to add people to the new space,
  and what was skipped with the reason. Focus moves to the result's heading.

`web/e2e/app/starter-packs.e2e.mjs` runs it in a real browser, by keyboard, and checks what the server holds before and after.
