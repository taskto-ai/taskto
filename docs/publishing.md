# Publishing a document to a link

A person who can write a space may publish one of its Markdown documents to a link on the
server's own public address: a read-only page that anyone who has the link can open, with no
account. The link can be updated or withdrawn at any time. This is the first thing taskto.ai
makes readable outside the workspace, so every rule below is checked on each read, not only when
the link is made.

This page describes what the server does today: publishing a document, through the API
([docs/api.md](api.md#publishing)). The web app's dialog and page, password or team access and
the publishing of app forms come after.

## What is public

- **A snapshot, not the live document.** Publishing copies the document's text, as it is then,
  into the publication. The public page shows that copy. An edit to the document does not reach
  the page until someone writes to `POST …/publications/{id}/update`, which copies the text again
  under the same link. A draft, or a secret pasted into the document after publishing, is not
  public by itself, and a space admin removing the document's old versions cannot break a link.
- **The link lives while its document does, and never comes back.** Deleting the document, or
  moving it to another path, ends its link: the page answers as if it had never existed. (Owner's
  decision, 2026-11-29.) The link belongs to the document as it was at the path it was published
  from, so a new document written at that same path, or the same document moved back, does not
  bring it back, and an update of the link is refused the same way. To publish the new document,
  withdraw the old link and publish again.
- **Only that text.** The public page is read from the `publications` and
  `publication_snapshots` tables (and the removal rows above) and nothing else: not the space's files or history, not another
  document, not the space's name, not who wrote it. Its reply is the kind, the title, the text and
  when the copy was taken.
- **Markdown documents only**, up to 1 MiB of text. Pictures and attachments are not part of a
  snapshot.
- The title is the one given when publishing, or the document's file name.

## Who may publish, and what an admin controls

- Publishing, updating and withdrawing need **write access to the space** (`access.Checker`), and
  are checked again inside the transaction that makes the change, so a person demoted a moment
  before is refused.
- Each workspace has a switch, **public links**, `off` by default, that an admin sets with
  `PATCH /api/workspaces/{workspace}` (`{"public_links": "on"}`). While it is `off`, nothing can
  be published or updated and **every existing link answers as if it did not exist**; turning it
  back on brings the links back. The server also needs its public address (`-public-url`):
  without it no link can be made.
- Private spaces can publish too: the person who owns the space writes it. Workspace admins see
  and withdraw the links of **shared** spaces only; the links of someone's private space are that
  person's to withdraw (or an admin turns the switch off).

## The link

The link is `<public-url>/p/<token>`. The token is 32 random bytes, base64url, made by the server.
It is stored **only as a keyed hash** (an HMAC with the server's own key) so the database alone
cannot give a link back; a copy is also kept sealed with the server's key so that the person who
published it, or an admin, can copy the link again. The token is never in a list, an audit event
or a log.

## Every read checks again

A public read is one database transaction that finds the publication by the token's hash and
answers only when all of these hold:

1. It has not been withdrawn.
2. Its space still exists with the generation it had when published (a space that later gets the
   same id is another space) and is not archived.
3. The workspace's switch is `on`.
4. The person who published it is still an enabled member of the workspace who can read the
   space.
5. The document has not been removed from the path it was published from since the copy was
   taken. Every delete and every move of a file (a rename, a move into a folder, a move of a
   folder that holds it) goes through `internal/knowledge`, which in the same operation, before
   the commit, writes a row `(id, space_id, space_generation, path)` to `document_removals`
   (migration 0080; `id` is `AUTOINCREMENT`, so it only goes up and is never given twice, and the
   rows follow their space, `ON DELETE CASCADE`). A publication keeps `removal_seq` with its copy,
   the highest `id` at the moment before the document was read; a read, in the same database
   snapshot as every other check, refuses the link when a row of its space, generation and path
   has a higher `id`. Nothing reads git history or a commit's date, which a commit made outside
   the server can set to anything, and a read does no work that grows with the history. If the row
   can't be written the delete or move fails and nothing is committed; if the commit then fails,
   the row stays, and the link ends although the document stayed (it fails closed). Removing the
   old versions of a document rewrites history but removes no current path, so it writes no row
   and doesn't end the link. A removal in another space, at another path, or in an older
   generation of the same space id never counts.

In every other case, and for a token that was never made, is malformed or was withdrawn, the
answer is the same `404 publication_not_found`. Nothing says which case it was.

## Withdrawing

Withdrawing a link (`DELETE …/publications/{id}`, or an admin's `DELETE
/api/workspaces/{workspace}/publications/{id}`) sets `revoked_at`, deletes the snapshot and the
sealed link and keeps the row, so the audit log can still point at it. It takes effect at the
next read. Seeing the link again (`GET …/publications/{id}`) is for the person who published it or a
workspace admin, and is decided in the same read snapshot that opens the sealed copy, so a person
demoted a moment before does not get it. A document can have one live link at a time; withdrawing it and publishing again makes
a new, different token. A space that is archived cannot be written, so its links are withdrawn by
an admin; they answer `404` while it is archived anyway.

## What a response carries

The public reply has `Cache-Control: no-store`, `X-Robots-Tag: noindex, nofollow` and
`Referrer-Policy: no-referrer`, no cookie and no session of any kind: a request that sends a
session cookie is answered as one that does not. The page at `/p/<token>` that the web app serves
has the last two headers too, so a link inside a published document cannot carry the token to
another site in a `Referer`. Each client address may read 120 times a minute, unknown tokens
included, and each token (by its keyed hash, whoever asks) 120 times a minute
(`429 publication_rate_limited`, with `Retry-After`). A read also counts a view in a separate
write that may fail without failing the read.

**The view counter is the one write a public `GET` may make** (owner's decision, 2026-11-29):
the public page is sessionless, so the count is the only record of whether a link is read. It is
a single `UPDATE` of `views` after the answer is decided, only for a read that succeeded, and
nothing else in that `GET` writes.

## Audit

`publication_created`, `publication_updated` and `publication_revoked` are recorded in the same
transaction as the change, with the publication as target and `kind`, `access` and `space_id` as
details: never the title, the document's name or the token. Turning the switch on or off is a
`workspace_updated` event whose `fields` include `public_links` and whose `enabled` says which
way. See [docs/audit.md](audit.md).
