# My files on disk for CLI agents

Status: **design, for review**. Nothing here is built yet.

A conversation on a CLI worker (Claude Code, Codex, Grok Build) can work on the owner's
own files with the CLI's own tools (`ls`, `grep`, an editor, a script) instead of only
through taskto's knowledge-base tools. The files are the owner's private space, which the
web app shows as My files ([my-files.md](my-files.md)).

The CLI worker never sees the server's data directory ([cli-workers.md](cli-workers.md#worker-modes)),
and only `internal/knowledge` writes a space's git repository (AGENTS.md). So the CLI never
gets the space itself. It gets a **copy**, made by the server before a turn, and the server
reads the changes back after the turn and saves them through `internal/knowledge` as the
owner.

## What the person sees

- In a conversation's settings, next to the permission setting, the owner turns on **Work on
  my files**: all of My files, or folders they pick. It is off by default, and it is the
  owner's setting alone, like `cli_permissions`.
- It is only on while nobody else can read the conversation, the rule chat attachments
  follow ([chat-attachments.md](chat-attachments.md#who-may-attach)): turning it on in a
  shared conversation is refused, and so is sharing a conversation that has it on.
- Each turn's CLI is told where the files are (`files/` in its working directory) and that
  they are a copy saved back after the turn.
- After the turn, the conversation shows what was saved: changed, added, moved and deleted
  files, each linked, and anything that wasn't saved, with the reason. Every saved change is
  one commit in the private space, so the file's history in the knowledge base shows it and
  can restore the earlier version.
- Permission prompts are unchanged: with `ask`, an edit or a command in the copy asks the
  owner as it does today; Codex's and Grok's read-only policy already lets reads in the
  working directory through.

## Where the copy lives

`work/c<conversation>/files/` in the owner's home in the worker, next to the working
directory the conversation already has (`work/c<conversation>`). The CLI's working directory
stays `work/c<conversation>`, so what the CLI writes for itself there (its notes, a
`CLAUDE.md`) is not mistaken for a file of the person's.

- **Container mode**: the home is the owner's own Unix user's, mode 700, so another
  person's CLI can't read the copy, as it can't read their login.
- **Local mode**: `<data>/cli/h<home>/work/c<conversation>/files/`. Local mode has one user
  only, so there is no one else to keep out.
- **A paired computer**: not in the first version (see [Open questions](#open-questions)).

The copy stays between turns, so the next turn only sends what changed. It is removed:

- when the owner turns the setting off, or the conversation is archived or deleted (after its
  changes are collected, below);
- after 7 days without a turn, by a scheduled job (`schedule` kind `cli.files.cleanup`),
  after its changes are collected;
- with the account, by the purge, which already removes the person's CLI worker files;
- without collecting, when the private space it was made from is gone (another generation).

At most 3 copies per person exist at once; starting a turn in a fourth conversation collects
and removes the copy whose last turn is oldest.

## The copy, step by step

The server keeps one row per copy, `cli_file_copies` (a new migration): conversation, owner,
space and its generation, the folders, the commit the copy was made from, the state
(`ready`, `collecting`) and when it was last used. Beside it, the manifest: for every file
placed, its path, version (the blob id the knowledge base gives) and SHA-256. The manifest
is the server's record of what the worker should have. Nothing the worker says about it is
trusted.

### Before a turn

1. **Collect first.** If the row exists, the server collects the copy's changes and saves
   them (below) before anything else. A turn whose save never happened (a crash between the
   end of a turn and its save, a stop) is saved here, so no change is lost and none is
   applied over a newer copy.
2. **Check again.** The owner can still write the space (`access.Checker`), the space has
   the generation the row has, the account isn't disabled, and the conversation isn't shared
   (`conversations.PrincipalOf`). Any refusal: the turn runs without files, and says so.
3. **Send the difference.** The server lists the space at its head (`Store.ListAt`) in the
   chosen folders and compares it with the manifest. It sends the worker one tar stream of
   files to place and a list of paths to remove, then writes the new manifest and commit.
   File contents are read with `Store.Stream`, so a large, unversioned file isn't loaded
   whole.
4. **Place.** The worker hands the stream to the helper, running as the owner's Unix user,
   which writes under `files/` through an `os.Root`:
   - a path is checked again (no `..`, no absolute path, no `.git` element, nothing that
     `access.CheckName` refuses), and an existing entry at it, whatever it is, is removed
     first, then the file is created with `O_EXCL|O_NOFOLLOW`, mode 600 (folders 700);
   - the helper is the user, so a link the CLI planted can only point the user's own writes
     at the user's own files: there is nothing to gain, and the `os.Root` keeps even that
     inside `files/`.

### After a turn

5. **Collect.** At the end of every turn (done, failed or stopped), the server sends the
   helper the manifest, and the helper, as the user, walks `files/` through the `os.Root`,
   without following links, and answers one tar stream of the files that differ from the
   manifest (size and time first, then SHA-256) and the list of manifest paths that are
   gone. It leaves out, and names: a link, a folder or file it can't open, a device, a pipe
   or socket (opened with `O_NONBLOCK|O_NOFOLLOW` and checked with `fstat`), a file with more
   than one hard link, a file over the size limit, and anything past the count or total
   limit.
6. **Check on the server.** The server treats the stream as hostile: every name is checked
   with the knowledge base's own path rules (`checkPath`: `access.CheckName`, length, depth)
   and must be inside the chosen folders, a name may come once, only regular files are taken,
   and sizes are counted from the bytes read, never from the tar header, within the same
   limits.
7. **Save.** The changes go to `internal/knowledge` in **one commit** for the turn, as the
   owner, with the CLI named as the agent, through a new `Store.Apply` (below).

### Saving: three versions of each file

For each path, the server has the version the copy was made from (the manifest), the
version in the space now, and the copy's. It never overwrites a change it didn't see:

| The space since the copy | The copy | Saved |
|---|---|---|
| unchanged | changed | the copy's version |
| unchanged | removed | the file is deleted |
| changed | unchanged | nothing (the space's newer version stays) |
| changed | changed the same way | nothing |
| changed | changed | the copy's version as a new file beside it, numbered as an upload is (`report (2).md`), and the turn says which |
| changed | removed | nothing: the file stays, and the turn says so |
| deleted | changed | the copy's version, at its path again, and the turn says so |
| (not there) | added | the copy's file; a path taken meanwhile gets a number |

A removed file whose SHA-256 is that of an added one is saved as a move, so the file's
history follows it. The space changing meanwhile includes the person's own edits in the web
app and the agent's knowledge-base tools in the same turn (`write_doc` changes the space, and
the copy then has the old version, unchanged, so the table keeps the tool's write).

`Store.Apply` is the one new method in `internal/knowledge`: a list of puts (streamed),
deletes and moves, each with its base version, made as one commit under the space's write
lock. It checks each base against the tree it commits on, so the table above is decided
there and not from an earlier read, and it goes through the same checks as single writes:
the quota (`SetQuota`, for the bytes it adds), the whiteboard format (`*.whiteboard.json`),
the removal log (`SetRemovalLog`, for published documents), large files kept unversioned. A
file one of them refuses is left out of the commit and named in the turn's result with the
API error's code; the others are saved.

## Limits

Defaults, each a flag of the server:

| Limit | Default | Over it |
|---|---|---|
| Files in a copy | 5,000 | the rest aren't copied, and a note lists them to the CLI |
| Bytes in a copy | 512 MiB | the same |
| One file | 100 MiB, and never more than the knowledge base's file limit | not copied, or not saved back, and named |
| Copies per person | 3 | the oldest is collected and removed |
| Collect time | 2 minutes | the turn's save fails and is retried before the next turn |

The copy is not counted in the person's quota (it is on the worker's volume, like their CLI
sessions); what is saved back is.

## Security

| Threat | What stops it |
|---|---|
| A CLI reads another person's files | Only the owner's private space is copied, only into the owner's home; container mode's Unix users keep homes apart. Shared spaces are never copied. |
| Files reach someone else through a shared conversation | The setting is refused while the conversation is shared, and sharing is refused while it is on, as for attachments. |
| A CLI writes outside `files/` through the copy | The server never reads the worker's disk: it only receives the helper's stream, whose names it checks with the knowledge base's own rules. |
| A link or hard link pulls in a file of the home (the CLI's login) | The helper doesn't follow links and skips files with more than one link. (A CLI can still copy its own login's text into a file with a command the owner allowed; it can already write it with `write_doc` today. Neither leaves the owner's private space.) |
| `.git`, reserved and over-long names | Refused by `access.CheckName` and `checkPath`, in the helper and again on the server. |
| A huge or endless stream, a pipe that blocks the collect | Counted bytes, count and time limits on both sides; non-regular files are skipped by `fstat` before reading. |
| A change saved over the person's newer edit | The three-version table, decided inside `Store.Apply` under the write lock. |
| Access lost meanwhile (account disabled, space gone) | Checked again before every copy and every save; a space of another generation is never written. |
| Secrets in the worker | None added: the copy is the person's own files, sent to their own Unix user; no key, token or server file goes with it. |

No audit event: the setting gives no one new access; it moves the owner's own files to the
owner's own agent, as `read_doc` already does.

## Slices

Each a pull request under the size limit, with the tests that fail without its guard:

1. **`knowledge.Store.Apply`**: one commit of many changes with their bases; the table above;
   moves by hash; quota, whiteboard and removal-log checks. Tests: every row of the table, a
   base that changed between read and commit, names with `..`, `.git` and reserved names,
   a quota refusal that leaves the rest saved.
2. **The helper and the worker**: the `filesput` and `filescollect` helper ops, their worker
   routes and the `Remote` client, and local mode's in-process version. Tests: a planted
   link, a hard link to the login, a pipe, `..` and absolute names in the tar, the limits,
   and (in the container job) one user's collect asked for another's home.
3. **The server**: the migration, the conversation setting in the API (`cli_files`), the
   steps around a turn, the turn's result event, the cleanup job, the purge, `docs/api.md`.
   Tests: another person's conversation, a shared conversation, a space of another
   generation, a disabled account, a crash between the turn and its save.
4. **The web app**: the setting with its folder picker, the turn's saved-changes line, and
   the CLI's note about `files/`; translations.

## Open questions

These need the owner's answer before slice 3:

1. **Save after every turn, or ask first?** This design saves at once, with history to undo.
   The other choice is a review step ("Save these 4 changes?") after each turn.
2. **The limits** above (5,000 files, 512 MiB, 100 MiB a file, 3 copies, 7 days idle).
3. **Conflict copies** numbered like uploads (`report (2).md`), never a translated name,
   because a file's name doesn't change with the reader's language.
4. **Paired computers**: copying the files to the person's own computer is possible the same
   way (the files are theirs, and the node runs as them), but it sends them over the tunnel
   and leaves them on a machine the server doesn't manage. Later, or never?
