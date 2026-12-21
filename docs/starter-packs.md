# Starter packs

A starter pack is a ready-made set of things for a new team's workspace: a shared space with a
board and a starter glossary, workspace skills and a few of the [bundled app templates](templates.md).
Packs come with the server, in the program itself. This page is about the pack's **format** and
its loader (`internal/starterpacks`), and the [ledger and the preview](#the-ledger-and-the-preview).
Nothing applies a pack yet: there is no route and no screen, and the preview writes nothing. Applying
one is built on this package later, and reads packs only through it.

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

Written for a security questionnaire; it is a description of this feature, not a certification.

- The format has no field that can hold a secret, token, key, password, link, host name, email
  address, user id, role, member, webhook, integration binding, approval, record, photo or
  conversation, and a test lists the fields so a new one has to be reviewed. A file with any other
  field is refused as a whole.
- Every string of a pack is scanned by `internal/secretscan` and refused when it holds a link or an email
  address.
- Packs are in the binary: nothing is fetched, no file path is read, and there is no catalog. Reading
  a pack sends nothing outside the server.
- A pack file holds no member, role or person, and its apps are only the templates' definitions. Installing a bundled template in a shared space grants the template's usual app roles, exactly as installing it by hand does; the pack adds no others.
- Skill names are unique in a pack, since a workspace's skills are unique by name.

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
base's store at that moment, outside the transaction's snapshot, so a glossary written or removed while the preview runs can
show as it was a moment before or after the rest. An apply decides again under the space's write lock. Each item's state:

| State | Meaning |
|---|---|
| `create` | selected, and an apply would make it |
| `applied` | the ledger has it and the object still exists |
| `removed` | the ledger has it and the object is archived or gone; it is not offered again |
| `not_selected` | not chosen |
| `name_in_use` | a shared space or a board of the same name exists; never selected for the admin |
| `skipped_exists` | a workspace skill of the same name or a `glossary.md` exists; never overwritten |
| `refused` | selected, and an apply could not make it, with a `reason` |

A refusal's reason is `not_writable` (the admin cannot write the space the item goes in, or it is archived),
`limit` (the workspace's skills are at their cap), `quota` (the glossary would go over the storage quota),
`workspace_closing` (the workspace has a deletion pending, so every item is refused),
`template_missing` or `needs_item`. A board needs its space and an app its space and the pack's board for
it, each selected or applied; the item lists them in `missing`. The reply is `starterpacks.Plan`
(`internal/apitypes`).
