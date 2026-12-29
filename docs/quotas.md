# Storage quotas and usage

The operator can cap how much a workspace stores, and how much each member's private space
does. Nothing is capped by default: a server that sets neither behaves as it always did.

## Setting them

Two settings, each in bytes or with `KiB`, `MiB` or `GiB` (the same forms as the knowledge
base's limits), by flag, `TASKTO_*` variable or the config file, in that order of
precedence:

| Flag | Variable | Config key | Caps |
|---|---|---|---|
| `-storage-quota-workspace` | `TASKTO_STORAGE_QUOTA_WORKSPACE` | `storage_quota_workspace` | what all of a workspace's spaces store together, shared and private |
| `-storage-quota-user` | `TASKTO_STORAGE_QUOTA_USER` | `storage_quota_user` | what each member's private space stores |

Leaving one out, or never setting it, is unlimited (zero is not a value to write). Both are
the same for every workspace and every member of the server; they are defaults the operator
sets once, not settings admins change. A member who belongs to several workspaces has a
private space in each, and each has the allowance.

The operator can also change both from Server admin (`PATCH /api/workspaces/{workspace}/server-settings`,
[install.md](install.md#server-settings-screen)), unless the host pins them with a flag, variable or config
file line. A saved quota applies to the next write, with no restart; a request that was measuring a space when
the save committed is checked against the new quota before it is let through. A quota saved from the screen is
at most 1 PiB, and clearing it goes back to unlimited.

A private space is bounded by both: the private quota for itself, and the workspace's for
everything in the workspace, theirs included. A shared space is bounded by the workspace's.

## Organization defaults

The server's [organization](api.md#organization) can carry a default for each of the two quotas, set by the
operator (`PATCH /api/workspaces/{workspace}/organization/defaults`, audited as `organization_defaults_changed`);
org admins can't, since the quotas are the server's resources. A default applies only to the workspaces in
the organization, and the **stricter** of it and the server's own quota is the one in force for each
limit separately:

| Server | Organization | In force |
|---|---|---|
| 1 GiB | 500 MiB | 500 MiB, from the organization |
| 300 MiB | 500 MiB | 300 MiB, from the server |
| none | 500 MiB | 500 MiB, from the organization |
| 500 MiB | none | 500 MiB, from the server |
| equal | equal | the server's |

A default never loosens a limit: with no server quota and no default there is none, and a workspace that
leaves the organization goes back to the server's values. Every check above reads the value in force when
it runs, after it measures what is stored (the knowledge base, the record store, the apps' uploads and the
usage views all ask `quota.Service.Effective`; the record store reads it in the write's own transaction, the
others just before their write, as they already measure), so a changed default applies to the next
write with no restart, and, as with a lowered quota, nothing already stored is removed. The usage views show the
value in force and where it comes from (`quota_sources`).

The operator sets the defaults in Server admin → Organization, in a form that shows the server's own value of each
limit and of the creation mode beside the default and which of the two is in force, worked out as the table above
does, as the draft is edited. Only what changed is sent, and a cleared size is `0`, no default.

## What counts

Per space:

- the knowledge base's **versioned** bytes: git's repository, every version of every
  document, which deleting a document doesn't free (history keeps it; an admin can take a
  file's old versions out, [api.md](api.md#taking-a-files-old-versions-out-of-history));
- its **unversioned** files: large files, audio and video, whose bytes sit beside git
  ([api.md](api.md#unversioned-files)); deleting or replacing one frees them;
- the apps' **photos**, with their thumbnails. An upload counts from the moment it starts,
  at the size it declared, so two uploads in flight can't both take the last bytes;
- the **images of whiteboards**, each counted once as it was kept, for as long as [any version of a board needs it](whiteboard.md#when-an-image-is-removed);
- the record store's **records**: the bytes of every record's `data` and of every row of its
  history, in the collections of the space ([record-store.md](record-store.md#limits)), the
  apps' records among them.
A write admitted while no quota was set is held the same way until it is stored, so a quota saved
from the settings screen while it runs counts it.

What isn't counted: boards,
conversations and everything else in the database.

The knowledge base's figures are an estimate of git's side, a few hundred bytes of
bookkeeping short of what `du` reports.

## What is refused

A write that adds content to a space and would take it, or its workspace, over a quota:

| Where | Checked |
|---|---|
| Knowledge base: creating or replacing a document or an upload (the web app, the REST API, the agent's tools and the effects of apps on documents) | before the change, inside the space's write lock, and reserved at once, so two writers can't both fit, in one space or in different ones of a workspace; an unversioned file is checked at its own size, less the file it replaces, once that is known |
| Record store: creating or updating a record, an app's too (its actions, effects, forms, payment links, payment events, messages, agent replies and scheduled actions) | in the write's own transaction, for twice the record's bytes (the row and its history row), reserved the same way; a delete is never refused, though its history row (the record's fields as deleted) is counted, so a delete at the limit can take usage over it until the tombstone is purged; a restore reserves only that history row, since the tombstone's bytes are still counted |
| App photos | when the upload starts, at its declared size, and when it is finalized, for what is kept (the picture without its metadata, and its thumbnail) beyond what was declared, in the transaction that records it; reserved the same way |
| Images of whiteboards | when the image has arrived and its metadata is removed, for what is kept, in the transaction that records it, before the file is written; reserved the same way |

The answer is `507` with the code `quota_user` (the private space's quota) or
`quota_workspace` and `max_mib`, the quota in MiB; the web app shows it translated, and an
agent's tool is refused with a `507` and the error's English text. Nothing is written, and the upload that
started is the only trace of one refused at finalize, which can be finished once there is
room, or abandoned.

Every check reserves the bytes it lets through, counted with every other write's until that
write's usage is published (or it failed), so writes that run at the same time, in different
spaces or a document and a photo, are held to the quota together. The reservations live in
memory, under a mutex held only to read and change them, never across git or the database,
with one exception: a record write commits under it (`quota.Service.Commit`), so its bytes
become stored and stop being reserved in one step, and no other write counts them twice.
If a space can't be measured, or reading the database's usage fails, the write is refused with `503` and `quota_unavailable`, never
let through on a guess; it can be tried again.

A change that adds no content is never refused for a quota: deleting, moving and restoring
a document. A full space can always make room. (A document delete frees the bytes of an
unversioned file at once, but not a versioned one's, whose history stays.)

A coding agent's rename is the exception that keeps files: when the new name is refused for a quota, the
deletion of an unversioned file made in the same turn is refused too, so the file isn't lost
([what a refusal keeps](cli-files.md#saving-three-versions-of-each-file)).

Lowering a quota or the knowledge base's repository cap below what a space already stores, by the flag or from
the screen, refuses new content there until it is under, and never removes or blocks anything it holds: reading
and deleting always work. A deletion is admitted over the repository cap too (a document or an unversioned
file, inside the space's write lock), while a new document, a replacement, a restore and a move are still refused
there with `507` and `knowledge_full`: a move is not a deletion. A deletion frees an unversioned file's bytes at
once, which the quotas and the unversioned-files cap count; it does not shrink the repository cap's figure, which is
git's bytes only: a deleted document's older versions stay in history and the deletion is a commit. To get a space
under a lowered repository cap, raise it or take old versions out of history: a workspace admin who can write the space does it in the knowledge base, from a document's history ("Remove old versions from history") or, for a deleted document, from the notice that says it was deleted ("Remove its history"). The dialog says how much of the space's counted size the removal frees at most, and the notice after it says what the space counts now.

Before a lower value is saved, the server's operator can ask how many it would put over: the preview
(`POST …/server-settings/impact`, [api.md](api.md#post-apiworkspacesworkspaceserver-settingsimpact))
counts the workspaces over a lower workspace quota, the private spaces over a lower per-person quota and
the spaces over a lower repository or unversioned-files cap, as numbers only, and writes nothing. The Server
screen (Server admin) asks it before it saves a quota or either cap: when the value is lower it shows those
counts in a dialog, says nothing is removed, that a write which adds to what is over is refused and that people can still delete, though a deleted document's older versions stay in history, and saves only
after Lower and save; Cancel sends nothing, and a higher value is saved with no dialog.

## Seeing usage

Workspace admin → Storage: the workspace's total against its quota in force (and a note when the
organization's default is stricter than the server's) and every space,
the biggest first: the shared ones, and each member's private space under its owner's name,
split into documents, files, photos (the apps' and the images of whiteboards) and saved records, with a bar against the private quota. Settings → Storage
shows everyone, admins too, their own private space only. The routes are in [api.md](api.md#storage-usage); a member
never reads another's usage, and an admin reads only their own workspace's.

## How the figures are kept

A request for usage, and each write's check, never walks git:

- The knowledge base's writer, which holds the space's lock, keeps `.git`'s size as it
  already did for its repository limit, and the unversioned files' as a count it drops when
  bytes are adopted, removed or moved. At the end of every write it publishes the two
  figures for the space (`knowledge.Store.Usage`).
- A space nobody has written since the server started has none published: the first reader
  measures its files once, without any lock, and keeps the result unless a write published
  meanwhile.
- Photos are one indexed query per workspace (`app_attachments` and `whiteboard_images` by space).
- Records are one query per workspace over the collections, each of which keeps its bytes in
  `stored_bytes` (migration 0150), which triggers on `records` and `record_history` change in
  the same statement as the row, an erasure's included.

The workspace's quota is checked by adding up its spaces' published figures, so a check
costs a lookup per space and a query, not a scan. It takes no space's lock but the
writer's own.
