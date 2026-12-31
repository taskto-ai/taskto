# Knowledge-base working folders for CLI agents

Status: **agreed design**, built in the slices below; all six are in: the worker's side, the server's (the copy service, the events, the cleanup), the web app's and the paired computers'.

A CLI turn receives knowledge-base files from the private and shared spaces its owner
can read, excluding paths marked Private. CLI tools can work on those copies on disk.
[My Files](my-files.md) uploads and chat attachments are outside the working-folder copy.
The conversation's agent can read a personal file through `read_doc` once its owner
attaches it to that conversation.

A working folder made by an older server can still contain copies it sent before this
split. The next CLI turn in that conversation refreshes its folder and removes those
copies, and idle cleanup releases the folder if it is unused.

## Why the CLI gets a working folder

A space's files are not files on a disk: they are objects in the space's git repository
(`internal/knowledge`, which keeps git's database only, with no checkout), and only
`internal/knowledge` writes it (AGENTS.md). The CLI worker runs in its own container and
never sees the server's data directory ([cli-workers.md](cli-workers.md#worker-modes)); that
is what keeps one person's CLI out of everyone else's files and out of the server's keys.

So the server writes the files out as plain files in the person's own home in the
worker before a turn, and reads the changes back after it, saving them through
`internal/knowledge` as the person. The person never sees this folder or manages it: for
them the agent simply has their files, and changes to the copies are saved to the corresponding wiki space after the turn.

A live mount instead of a working folder would need a FUSE filesystem in the worker, which
needs `/dev/fuse` and `CAP_SYS_ADMIN`; the worker drops every capability but the four it
needs to create users ([cli-workers.md](cli-workers.md#worker-modes)), and giving it that one
is giving a way out of the container.

## Private: hidden from every agent

Choose **Hide from agents** from a file’s or folder’s menu to set a private mark. A lock
shows the mark. A marked file or folder, including everything under a marked folder, is
hidden from agents:

- not written to a CLI's working folder;
- not listed or read by the knowledge-base tools (`list_docs`, `read_doc`, `doc_history`,
  `move_doc`, `delete_doc`, `write_doc` to its path), over the sidecar and MCP alike: it is
  answered as not found, so an agent can't tell it is there;
- not in the agent's search results (`search_docs`) and not in a routine's or an app's
  agent;
- not sent to a model as an image or document.

Private marks also prevent attachments and new reads of an earlier attachment. Clear the mark before attaching a file.

Who sets a mark, and whose agents it hides from:

- **in My files**, only the owner, and it hides the file from their own agents (no one else's
  agent reaches a private space anyway);
- **in a shared space**, any member of the space, reader or writer, and it hides the file from
  every member's agents, so a team can keep a folder (salaries, contracts) out of all agents at
  once. Setting or clearing one there is recorded in the audit log, since it changes what
  others' agents reach.

The marks are paths in a space, kept in `agent_private_paths` (a new migration: space, its
generation, path, whether it is a folder, who set it). A move or rename through
`internal/knowledge` moves the mark with it (`Store.OnCommit` sees the change), and a delete
removes it. The check is one function, `knowledge.HiddenFromAgents(space, path)`, called by
the tools and by the working folder's copy, and a test runs every tool against a private
path. A person's own mark in My files records no audit event: it changes nothing but their
own agents.

Marks follow a move and are never left to chance:

- a file or folder moved into a private folder gets its old name marked as well, so what it
  was called, and its older versions, stay hidden; the person sees that mark in their list and
  may clear it;
- a mark is added before a move's commit and removed after it, so a file is never exposed
  between the two; a failed move or a crash can leave a stray mark at the new name, which shows
  in the person's list, where they can clear it;
- a folder's mark stays after the files under it are deleted (deleting a file removes only
  that file's own mark), so a file later made in that folder is hidden at once.

## What the person sees

- The file and folder menus offer **Hide from agents** and, for a marked item, **Show to
  agents again**. Locked items under a marked folder inherit its mark. The shared-space note
  explains that the mark applies to every member’s agents and that people with read access can
  still open the file or folder. My files explains conversation access through attachments.
- A CLI turn: its CLI is told the files are in `files/` in its working directory (`files/My
  files/` and `files/<space name>/` for each shared space) and that changes are saved after
  the turn where the person may write, with the names of the folders that are read-only. It is also
  told the name the private space's folder has in that turn (it may be numbered), that the person
  finds it in Files & Docs, Personal, that a file directly in `files/` or anywhere else is not
  delivered, that it says where it put a file and not that it was saved (saving happens after it
  answers), and that a drawing goes in the reply, in an `svg` code fence, and a chart, numbers or
  a table in a `taskto-view` one, with an example. The built-in agent has the same words in its system
  prompt (`agent/src/reply.ts`; a test compares them).
- A file left directly in `files/`, or in a folder there that is no space's, is refused as
  `outside_space`, with no space, at the end of every turn that still finds it. The next turn's note
  names up to 10 of them, quoted, and tells the agent to move what was meant for the person into the
  private folder and the rest out of `files/`; the start of a turn reports none to the person, unless
  the folder that held them was removed. Such a report is given back when the turn doesn't start or
  its event can't be written, and the next turn says it. A new space's folder never takes a name
  that is in use there. Only the conversation's owner receives their names,
  as with everything the turn says of the files ([api.md](api.md#sharing-a-conversation)).
- A change in a space the person can only read is not saved, and the turn says so.
- After a CLI turn, the conversation shows what was saved: changed, added, moved and deleted
  files, each linked, and anything that wasn't saved, with the reason. The list starts closed, but
  up to three files that weren't saved show under it at once. Every saved change is
  one commit, so the file's history shows it and can restore the version before.
- Permission prompts are unchanged: with `ask`, an edit or a command asks the owner as it does
  today.

The working folder is only made while nobody else can read the conversation, the rule chat
attachments follow ([chat-attachments.md](chat-attachments.md#who-may-attach)): a
conversation shared with a viewer runs its CLI turns without it, and says so.

### Pictures under the reply

SVG, PNG, JPEG, GIF and WebP files a turn saved are drawn under its reply (`web/src/conversations/SavedPictures.tsx`),
above the closed list of files: four, then **Show more**. A picture is the version the turn saved
([api.md](api.md#files-saved-by-a-cli-turn)), never what the file holds now. When the address with the
commit answers `404`, as after a history rewrite, the same version is asked for once without the commit.
Each saved version is read and checked once for the whole chat, however many places show it
(`sharedPictures.ts`), and let go when nobody does.

- The bytes are read with the session of the person looking, up to 1 MB for an SVG and 20 MB for the
  others, and pass the checks of Files & Docs before the browser decodes them
  ([architecture.md](architecture.md)). Nothing is read for a picture far from the screen or behind
  **Show more**. A read is cancelled when its picture leaves, and a picture far away lets its bytes go;
  its frame keeps its size and it is drawn again on the way back.
- SVGs are checked one at a time, with a turn for the page between two (`web/src/svg/drawSvg.ts`), and one no
  longer wanted is dropped before its check.
- A picture that can't be shown, for whatever reason, is left out with no message. Its line in the list
  stays. Its name isn't shown beside the reply before its bytes were read.
- Only the conversation's owner receives the commit and version, so only the owner sees pictures.
- `![A penguin](penguin.svg)` in a reply shows the file of that turn in its place, and not again below. The
  address must be exactly the file's name, its path in the space, or `files/My files/<path>` for the person's own
  space, whose folder always has that name. A shared space's folder may have a number or the space's earlier
  name, which the web app isn't told, so an address through one stays a link. One that fits two files of the turn,
  saved or not, matches none. An image on another site stays a link and nothing is requested from it.
- With reduced motion set on the device, a GIF or WebP shows its first frame, and an SVG loses its animation
  elements, keyframes, and every `animation` and `transition` in its styles.

## The working folder

`work/c<conversation>/files/` in the owner's home in the worker, with `My files/` and a folder
per shared space the owner reads (named after the space; a name that is taken or not allowed
as a file name gets a number), next to the conversation's
working directory (`work/c<conversation>`), which stays the CLI's working directory, so what
the CLI writes for itself there (its notes, a `CLAUDE.md`) is never taken for a file of the
person's.

- **Container mode**: the home is the owner's own Unix user's, mode 700.
- **Local mode**: `<data>/cli/h<home>/work/c<conversation>/files/`; local mode has one user.
- **A paired computer**: `work/c<conversation>/files/` under the node's state directory (inside the
  conversation's own working directory there, `<workdir>/<pairing>/c<conversation>`, which the node
  holds open), written and collected over the tunnel by the node's own worker as the person's OS user,
  through the same helper ops and checks (slice 6, below).

It stays between turns, so a turn only sends what changed. It is removed after its changes
are saved: when the conversation is archived or deleted, after 7 days without a turn (a
scheduled job, `cli.files.cleanup`), and beyond 3 per person (the oldest that no turn is using). The account's
purge removes it with the person's other CLI files. A space's folder whose space is gone (another
generation), or that the owner no longer reads, is removed without saving.

### Before a turn

The server keeps a row per working folder and space, `cli_file_copies` (conversation, owner,
space and its generation, the commit it was made from, last used), and its manifest: for each file
written, the path, version and SHA-256. Nothing the worker says about it is trusted.
The rows of folders to replace are deleted, and those of new folders added, in one transaction once every
space has been read, so a start that fails before that keeps the record of what is on the worker. A folder
sent again for the same space, or for a new space that got the id of a removed one, keeps its name.

The same transaction marks every row of the conversation not ready, and only the transaction that records
the send makes them ready again. A file the manifest lists and the folder lacks is taken for one the agent
deleted, so a row is never ready while the server itself may have removed files: a send that breaks off, an
upload that never finishes and a cleanup that removes half the folder all leave rows that aren't ready, whose
folder is removed and sent again in full and never saved. A release marks them too, right before it asks the
worker to remove the folder, and takes the mark back only when the worker answers that it is busy, which it
says before it touches anything (a purge that asks while a turn runs on a paired computer).

A turn whose folder was released or marked while it ran says `failed` in its last summary: what the agent
changed in it may not have been saved. That is a purge of a space that had to remove the whole folder or,
rarely, room made for another conversation just before a turn given its folder over 10 minutes ago reached the
worker, or just before its `Finish` (then its edits were saved).

The send tells the worker that the conversation already has a folder. If it is gone by then, the worker says
so instead of making an empty one, and the server forgets the rows and sends everything. A computer whose
node program is older than this still makes the empty folder.

The row of a folder to remove (its space was left, denied or is
being purged) stays, not ready, until the worker has done what the turn sent: a send and a cleanup
that both fail leave it for the next turn, a release or a purge to find, no other space is given its name
meanwhile, and nothing in it is saved even if the person joins the space again.

A space being purged is left out of the folder. The purge finds the folders to release by these rows, so the
transaction that adds them asks again whether a space is being purged or the workspace's deletion is pending.
If so nothing is written and the spaces are read once more. The purge is recorded before it looks for rows, so
either it finds the row or the turn sees the purge. A turn that removed the space's folder itself while the
purge waited for it keeps the rest of its folder.

The purge removes only its own space's folder, with a send that has one removal and no file, so the edits in
the other spaces stay where they are and are saved as always, also those of a turn that is running. It waits
for no save. A worker that is offline, unreachable, busy, updating or shutting down is asked again by the
purge's next run, and the other spaces' edits stay. If the send fails for any other reason (also when the
worker says there is no folder, or sets it aside), the purge saves the other spaces for at most 15 seconds, and
never more than three quarters of the time its run has left, and removes the whole folder, saved or not.

1. **Save first.** If the folder exists, its changes are saved (below) before anything else,
   so a turn whose save never happened (a crash, a stop) loses nothing.
2. **Check again.** For each space, the owner can still read it (`access.Checker`), it has the
   generation the row has, the workspace's agent policy doesn't deny the space
   ([agent-policy.md](agent-policy.md#what-is-enforced)), the account
   isn't disabled, and the conversation isn't readable by anyone else. Any refusal: the turn runs
   without files, and says so. A denied space is not a refusal of the turn: it is left out like a space the owner
   doesn't read, and its folder is removed, as is one denied after it was copied.
3. **Send the difference.** The server lists each space at its head (`Store.ListAt`), leaves
   out what is private, compares with the manifest, and sends one tar stream of files to write
   and a list of paths to remove; a file that became private is removed. Contents are read
   with `Store.Stream`, so a large file isn't loaded whole.
4. **Write.** The helper, running as the owner's Unix user, writes under `files/` through an
   `os.Root`: each path is checked again (no `..`, no absolute path, no `.git` element,
   nothing `access.CheckName` refuses), an entry already at it is removed first, and the file
   is created with `O_EXCL|O_NOFOLLOW`, mode 600 (folders 700). The helper is the user, so a
   link the CLI planted could only point the user's writes at the user's own files, and the
   `os.Root` keeps even that inside `files/`.

### After a turn

5. **Collect.** After every turn (done, failed or stopped), the helper, as the user, walks
   `files/` through the `os.Root` without following links and streams back the files that
   differ from the manifest (size and time first, then SHA-256) and the paths that are gone.
   It skips, and names, links, devices, pipes and sockets (opened `O_NONBLOCK|O_NOFOLLOW`,
   checked with `fstat`), files with more than one hard link, and what is over a limit.
6. **Check on the server.** The stream is hostile: every name goes through the knowledge
   base's path rules (`access.CheckName`, length, depth), may come once, must not be private,
   only regular files are taken, and sizes are counted from the bytes read, never from the tar
   header.
7. **Save.** One commit per space for the turn, as the owner, only in a space the owner can
   still write (checked again in the commit), with the CLI named as the agent, through a
   new `Store.Apply`.

### Saving: three versions of each file

For each path: the version the folder was made from, the space's version now, the folder's.
A change the agent didn't see is never overwritten:

| The space since | The folder | Saved |
|---|---|---|
| unchanged | changed | the folder's version |
| unchanged | removed | the file is deleted |
| changed | unchanged | nothing (the newer version stays) |
| changed | changed the same way | nothing |
| changed | changed | the folder's version beside it, numbered as an upload is (`report (2).md`), and the turn says so |
| changed | removed | nothing: the file stays, and the turn says so |
| deleted | changed | the folder's version, at its path again, and the turn says so |
| (not there) | added | the file; a path taken meanwhile gets a number |

A removed file whose SHA-256 matches an added one is saved as a move, so its history follows
it. "Changed meanwhile" includes the person's edits in the web app and the agent's own
knowledge-base tools in the same turn.

`Store.Apply` is the one new method in `internal/knowledge`: puts (streamed), deletes and
moves, each with its base version, made as one commit under the space's write lock, deciding
the table there and not from an earlier read, through the same checks as single writes (the
quota, the whiteboard format, the removal log, large files kept unversioned). What one of
them refuses is left out and named with the API error's code; the rest is saved.

As built: the caller sends puts and deletes, and `Apply` itself pairs a delete with an added
file of the same SHA-256 (and the same kind, versioned or not) into a move, so the helper never
hashes; a move the caller already knows (`OpMove`, with the base of its source) is applied only if
its source is unchanged, and is refused with `doc_changed` or `doc_deleted` otherwise, so a caller
that can't tell sends the delete and the put instead and the table decides. A move that would
make a versioned file unversioned, or the other way round, is two changes (a delete and a put),
or refused as `doc_move_kind` when explicit. A put's SHA-256 is optional and, when given,
checked against the bytes read. Each path gets one outcome: `saved`, `deleted`, `moved`,
`unchanged`, `copied` (beside the file, with its new path), `kept`, `restored` or `refused` (with
its code); a path listed twice is refused (`doc_conflict`) after the first, and an op refused
before it is looked at (no content, no base) doesn't count as listing its path.

**What a refusal keeps.** A rename reaches a save as a deletion and an added file, so refusing the added one
(a full quota, the upload scan) must not cost the old one. A file kept in git stays restorable from the
deleted documents, and its deletion is made as usual. The bytes of a file kept outside git (an archive, media, a
large file) go when it is deleted or replaced, so, in a save where a put was refused:

- a deletion of such a file is refused (`doc_kept`) and the file stays, whatever was refused: a renamed file may have been edited too;
- a put over a file is saved beside it, as a numbered copy (`copied`, with the code `doc_kept`), when a refused put
  holds the exact bytes it would erase: the bytes of a file kept outside git, or the old versions of a git file that
  becomes too large for git. If no numbered name fits, the put is refused with `doc_kept`, and its own bytes count as
  refused too, so a chain of renames (`b` to `c`, `a` to `b`) keeps every file. A numbered copy that has the same content already is
  used again. A copy that is not within the quota or the space's limit for files outside git is refused with that reason: both files count. A put refused for a reason of its own
  keeps that reason, and is tried again like any other;
- a kept file whose path another change of the save took is kept under a numbered name, in its folder or the
  nearest one above it that can have it, and the outcome has the new path.

The caller tells `Store.ApplyKeeping` what was not saved outside that save (`Unsaved`: whether there was anything,
and the SHA-256 of each file whose bytes are known), and the same holds for it. With hashes alone, only the files that
have those bytes are kept: the caller names so what a later save has yet to take.

Nothing is remembered between saves: each one decides from what it was given. So while a refused file sits in the
folder, the deletion of an archive is refused at each turn, and each new version of the file it protects is saved as one more
copy; the person is told, and can delete it in the app.
Not covered:

- a file renamed **and edited**, then refused, while another is written over its old name;
- a file moved to another space **and edited**, when that space refuses it and has as many deletions as the file's own, or more;
- a file written over the old name of one that the worker skipped (too large, over a limit), whose bytes the server never saw;
- a refused file that goes with its folder (its space was left, the folder was released): what it protected is no longer known.

A put is only for a file that differs from the manifest: a put whose content equals its base,
while the space has moved on, is a different change from the space's and is saved beside it as a
numbered copy. A numbered name never takes a path another op of the same save names, and a
conflicted whiteboard lands as `name.whiteboard (2).json`, a plain JSON document, not a
whiteboard. A file is read only up to its kind's limit (a Markdown document the large-file size,
a whiteboard its own maximum, anything else the file size limit), so an oversize file is refused
as `file_too_large` before it is staged whole, and an explicit move is checked for its new name
as a put is (a whiteboard's format, UTF-8 for Markdown). The staged files of a save share one
open directory, so its size is bounded by the limits and not by the open files of the process.
The removal log gets the paths of the changes that are committed, right before the commit, and a
failure to write it fails the whole save; so does an unavailable quota (`quota_unavailable`,
retryable), which is no refusal of one path.

### As built: the copy service

`internal/clifiles` is the server's side, with no HTTP of its own. It takes the worker (`FilesPut`,
`FilesCollect`, `FilesRemove`), the access checker and the knowledge base as small interfaces.
`Prepare` runs before a turn and `Finish` saves a turn's changes. `Release` saves and then removes a
conversation's folder (for an archive, the oldest folder of a person or the cleanup), and the
cleanup job (`cli.files.cleanup`, `job.go`) calls it for a conversation idle for 7 days.

- **Rows.** `cli_file_copies` has a row per conversation and space (generation, folder name, the head
  it was made from, last use) and `cli_file_manifest` the files written (path, the version of the space
  they came from, SHA-256, size, time). A row is made before its files are sent and is `ready` only
  when they are written and the manifest is stored: a crash in between leaves a row whose folder is
  never saved, only sent again, so files a half-finished send left can't be taken for the agent's, and
  files it removed can't be taken for the agent's deletions. A later turn's send marks the rows it finds
  not ready first, in the one transaction that also writes the new rows and reads the copy key.
  `taskto restore` marks every row not ready: the folder on the worker is newer than the restored
  database, and a document the restore brought back would look deleted.
  Migration 0373 did the same once, for the rows an earlier version left ready after a broken send: an
  upgrade to it during a turn costs the edits that turn had not saved yet, and so do edits that were still
  waiting for a computer to come back online or for a disabled account to be enabled.
  A row has no reference to its space, so a removed space leaves it for the next turn to find, and a
  space the owner no longer reads, or of another generation, is never saved.
- **Prepare** saves the leftover changes first (a failed collect there ends the preparation: the turn
  runs without files, and the folder is left as it is so the agent's edits are not overwritten), refuses
  while anyone else can read the conversation or the account is disabled (saving what is there, which
  a disabled account never does, and removing it), drops the rows of spaces the
  owner no longer reads or of another generation (their folders are removed in the same call, never
  saved), makes a row and a folder name for each readable space (`My files`, then the space's name,
  numbered when taken or not allowed as a file name), lists each space at its head with the private
  marks applied (`agentprivate`, through `knowledge.WithHidden`), leaves out what is over a limit or has
  a name the worker would refuse once the folder's name is its first element, and sends only the files
  whose version differs from the manifest, streamed from the space at that same head. A failed send,
  or a manifest that can't be stored after the send, removes the folder and its rows, so a folder is
  never saved against a manifest that isn't its own. If that removal fails too, the rows stay, not ready.
  The agent's edits of the turn before are in the space by then. What isn't: edits whose save was refused
  or failed and files the collect skipped (over a limit, links, unreadable), which were only in the folder
  and which that turn's summary named, and anything an agent
  writes in a leftover folder during a turn that runs without files. The paths to remove travel in the first line of the
  send, which the worker reads up to 8 MiB; when a space's removals would pass 4 MiB with the rest, that
  space's whole folder is removed and the space is sent in full, with its manifest rebuilt.
- **Policy.** `Options.Policy` (`agentpolicy.Admitter`) is asked by `permitted` for each shared space
  of the turn's workspace right after the readable spaces are listed, before the leftover changes are
  saved, and by `states` for each folder a save or a release would collect; a person's private space
  is never asked. A denied space has no plan, so its rows, manifest and folder are removed by the same
  call that removes a lost space's, and its collected changes are ignored (never saved). A policy that
  can't be read, or no policy, fails the preparation closed: the folder is removed without saving and the turn
  runs without files, and `Finish` and `Release` fail until it can be read, keeping the rows.
- **Finish** collects with the manifest of the spaces still readable in their generation and not denied, checks the
  stream (`cliworker.ReadCollected`), refuses a path outside every folder or under a private mark,
  spools each file to a temporary file named by the server, and saves each space with `Store.Apply`,
  as the owner naming the CLI, only where the owner can still write; a space they only read reports
  `space_read_only` for each change and saves nothing. The collect can take minutes, so the save asks
  again: a disabled account saves nothing and keeps the rows (`disabled`), and each space is checked
  again right before its `Store.Apply`: a write lost since the collect is `space_read_only`, and a
  space that is gone or of another generation is left out, as at the start. `truncated` means gone is unknown, so no
  deletion is made; `files_missing` forgets the rows (the folder is sent again) and deletes nothing; any
  other failure keeps the rows and says `collect_failed`, and the save is retried by the next `Prepare`.
  The manifest then takes what the folder holds: the saved version for a save, a move or a restore, and
  the old base version for a numbered copy, so the next turn sends the newer file over the agent's. A
  deletion that was refused (a space only read, a legal hold) leaves the manifest, so the file is sent
  again and the deletion is not made later, when nothing refuses it any more. A
  copy saved beside a kept file is recorded over the file's own path too, by the copy's version, so the next turn sends the
  kept file there and doesn't save the agent's again. What a save is told was not saved: the files under a private mark or outside
  every space, the new or changed ones of a space the turn no longer saves, what the worker skipped (but not links and special
  files), and the files of a space that is only read or whose save was refused. A space that receives a file is saved before the
  one that would lose it, found by the SHA-256 in the manifest, and otherwise the one with fewer deletions first. When files go both
  ways between spaces, what the later ones have yet to take counts as not saved for the earlier one, so a swap between two
  spaces can leave a second copy, and never loses a file. A deletion whose save
  failed stays in it and is tried again, like an edit. The manifest is stored even when the turn was
  cancelled, for the spaces saved by then, so a saved deletion isn't made again after the person brings
  the document back.
- **A space's purge** (`ReleaseSpace`) removes that space's folder at the worker or computer that has it, and waits while that can't be
  reached. With no worker configured (coding agents off, paired computers on) there is nobody to ask for the server's own copies, so the purge
  drops that space's row and leaves the other spaces' rows. Any other release still fails and keeps its rows.
- The summary (`cliworker.FilesSummary`) has what was changed, added, moved, deleted, copied beside,
  kept, restored or refused (with its code), what the worker skipped, what was left out over a limit,
  and, when there is no folder, why (`shared`, `disabled`, `computer`, `failed` or `collect_failed`), or that
  an earlier folder was removed unsaved (`unsaved`). A file that was written has the commit and version
  `Store.Apply` gave it, so the chat can name the bytes of that turn after later edits
  ([api.md](api.md#files-saved-by-a-cli-turn)). It
  holds ids, paths, versions and codes only, never text for people.

- **In a turn** (`internal/cliaccounts/files.go`): `start` calls `Prepare` for a turn on the server's
  worker and adds its note to the prompt (`Knowledge base documents are in files/ in your working directory…`, with
  the files left out over a limit named, or `…are not in files/ in this turn.`); a turn on a paired
  computer prepares through the node's worker, and only a computer that is offline, unpaired meanwhile
  or too old to serve the routes says `unavailable: computer` (the turn runs without files and says so). The summary of the preparation is
  sent as a `files` event when the turn's first pass starts, and `Finish` runs when a pass ends, before the
  `done` is passed on, also in the goroutine that reads on after the client left, so the save never
  depends on the browser. Its summary is a second `files` event. The sidecar keeps them as
  `details.files` ([api.md](api.md#files-saved-by-a-cli-turn)).
- **Cleanup**: every conversation with a folder has a recurring `cli.files.cleanup` job (the dedupe key is
  the conversation), made when its folder is made and removed when it is; each run releases the folder
  when its last use is 7 days old, and a run that finds no rows cancels the job. The scheduler's handler
  limit is a minute, which a collect and a save of a large folder pass, so the run only starts the
  release (idempotent, under the conversation's lock) on a deadline of its own, the collect limit plus
  five minutes, and returns; a release that fails is tried again by the next daily run. A release whose
  collect or save failed (`save_failed`: an I/O error, a timeout, storage that can't be measured) keeps the
  folder, and the daily run tries again: from a day after its last use for an archived conversation, from 7 days
  for any other. The end is 14 days after the last turn that got the folder: the release tries once more, then
  removes it, saved or not. While it is kept, a turn gets no newer version of a file whose save failed, so a
  document someone else changed meanwhile ends beside the agent's, and isn't written over it. A worker or
  computer that can't be reached keeps its folder until it is back, also past the 14 days, and then has that one last try. A save that was refused (`space_read_only`, a quota, a legal hold) doesn't keep the folder.
  A folder that is kept counts for the person's limit: when room is needed the next oldest is saved and removed
  instead, and only if none of them can be saved is the oldest removed with its changes. A conversation others
  can read never keeps its folder for a failed save. What a release did not save is named in the summary of the
  conversation's next turn that has a folder (`not_saved` for what was given up, the refusal's code otherwise,
  `unavailable: unsaved` when the folder could not be read); until then it is in the server's memory only, so a
  restart forgets it and the log is what is left. An archive releases
  at once (`conversations.Service.OnArchive`), unless a turn of the conversation is running: then the
  turn's end releases the folder, saving first, instead of finishing it, and the cleanup job stays armed
  until it does. The release of a disabled account's folder is refused: the folder and its rows stay,
  with their unsaved work, until the account is enabled again. [Trash expiry](cli-workers.md#conversation-expiry)
  records the copy key and location before cascading the folder rows. Only a matching marked copy is
  discarded. Account purge separately removes the person's server-side worker homes.
- **Making room** (`trim`): a turn that is about to get a new folder first brings the person's folders back
  under the limit, oldest first. A folder in use is left alone, and so is one whose worker or computer can't be
  reached; only a folder really removed counts as freed. The worker says whether a turn is running: the collect
  and the removal carry `X-Taskto-Copy-Idle`, and it answers `busy` while a turn of the conversation, or a
  process it left, runs (a paired computer always does). So a turn that never got to `Finish`, because the
  server or the worker stopped, holds its folder only while it really runs. A folder given to a turn less than
  10 minutes ago that hasn't got to `Finish` is in use too, since the turn may not have reached the worker yet.
  With every folder in use the new turn starts all the same, over the limit, and a later one makes the room.
  Edits that can't be saved are never given up to make up for folders in use.

## Limits

Defaults, each a flag of the server (`-cli-files-max-files`, `-cli-files-max-bytes`, `-cli-files-max-file`,
`-cli-files-per-person`, `-cli-files-seconds`):

| Limit | Default | Over it |
|---|---|---|
| Files in a working folder | 5,000 | the rest aren't written, and the CLI is told which |
| Bytes in a working folder | 512 MiB | the same |
| One file | 100 MiB, never over the knowledge base's file limit | not written, or not saved back, and named |
| Working folders per person | 3 | the oldest that no turn is using is saved and removed |
| Collect time | 2 minutes | the save is retried before the next turn |

The working folder isn't counted in the person's quota (it is on the worker's volume, like
their CLI sessions); what is saved back is.

## Security

| Threat | What stops it |
|---|---|
| A CLI reads files the person can't | Only spaces the owner reads now are written, into the owner's home, and checked again before each turn; container mode's Unix users keep homes apart. |
| A CLI changes a space the person can only read | Not saved: write access is checked again in the commit. |
| Someone hides files from others' agents unseen | A mark in a shared space needs membership of it and is in the audit log. |
| An agent reads a private file | `HiddenFromAgents` in every tool, the search, the image and document reads and the working folder; a test per tool. |
| Files reach someone else through a shared conversation | No working folder while anyone else can read the conversation, as for attachments. |
| A CLI writes outside `files/` | The server never reads the worker's disk; it only receives the helper's stream, and checks each name. |
| A link or hard link pulls in a file of the home (the CLI's login) | Links aren't followed, files with more than one link are skipped. |
| `.git`, reserved or over-long names | Refused by `access.CheckName` and the knowledge base's path rules, in the helper and on the server. |
| A huge stream, or a pipe that blocks the collect | Counted bytes, count and time limits on both sides; non-regular files are skipped by `fstat`. |
| A change saved over the person's newer edit | The three-version table, decided in `Store.Apply` under the write lock. |
| Access lost meanwhile | Checked again before every write and every save; a space of another generation is never written. |
| A denied space reaches a coding agent's shell | The workspace's agent policy is asked for every shared space before the plan and before every save; a denied space is never sent, is removed from the folder at the next turn (server worker, local worker or computer) and is never saved back; a policy that can't be read sends nothing. A turn already running keeps what it was given until it ends. |
| Secrets in the worker | None added: the person's own files, in their own home; no key or server file. |

## Slices

Each a pull request, with the tests that fail without its guard:

1. **Private marks**: the migration, the routes to set and clear one (the owner in My files,
   any member in a shared space, with its audit event), moves and
   deletes following them, `HiddenFromAgents` in every knowledge-base tool, the search and the
   image and document reads; the menu item and the lock in My files and in a shared space's
   list (the web app's part, [my-files.md](my-files.md#private-files)). Tests: each tool on a
   private path and under a private folder, a non-member setting a mark in a shared space,
   another person's mark in My files, a move.
2. **`knowledge.Store.Apply`**: the table above, moves by hash, the checks. Tests: every row, a
   base changed between read and commit, `..`, `.git` and reserved names, a quota refusal.
3. **The helper and the worker**: the `filesput` and `filescollect` ops, their routes, the
   `Remote` client, local mode. Tests: a planted link, a hard link to the login, a pipe, bad
   names in the tar, the limits, one user's collect aimed at another's home (container job).
4. **The server**: the migration, the steps around a turn, the saved-changes event, the
   cleanup job, the purge, the CLI's note. Tests: another person's conversation, a shared one,
   a space the owner left, a read-only space, another generation, a disabled account, a crash between the turn and its save.
5. **The web app**: the saved-changes line in the conversation; translations.
   As built (`web/src/conversations/cliFiles.ts`, `TurnFiles.tsx`): the web app reads `details.files` of
   a `cli_turn` result like it reads `details.changes`, checking every field again (an outcome
   or a code that isn't well formed is dropped; there is no Go reply struct for it, since it
   travels as a stream event and a tool result's details), and merges the summaries of a
   turn in order, the later word on a path replacing the earlier. One closed line under the
   turn's last answer (`2 changes saved to your files, 1 change not saved`), shown only
   when the merged summary isn't empty, expands to a list: each saved, moved, copied (the
   numbered copy, which says the file changed meanwhile), restored or kept file links to its
   document, in My files or in the shared space's knowledge page (the space is named from the
   workspace's spaces, fetched only when a turn has files; a space the person no longer sees
   is "A space"), a deletion has no link, and a refusal, a skipped file and a left-out file say
   their reason in words. A code the web app doesn't know, for a reason or for `unavailable`,
   gets a general text, so a newer server never shows a raw code. The first three saved files
   in which the upload scan found a secret are shown outside the closed list, with the line and kind in
   words; the rest are in the list, and the title counts them all.

6. **Paired computers** (built): the working folder on the person's own computer, through the node's
   worker and the tunnel; the same steps, limits and checks.
   - *The node* serves `POST /files/{user}/{conversation}/put`, `POST …/collect` and `DELETE
     /files/{user}/{conversation}` on its worker routes, behind the identity header and the paired user
     (`pinned`), with no query. The bodies are the worker's (`filesBackend`, shared with the container
     worker's routes), the helper ops are the same code (`filesput`, `filescollect`, `filesremove`),
     run with the conversation's directory held open as a file descriptor (`HeldDir`) instead of the
     container's home, so the folder is `files/` there, and links, hard links, pipes and bad names are
     refused as on the worker. A put binds the pinned account like a turn start; a collect or remove on
     an unbound node finds no folder. A conversation with a turn running or its process group still
     held is `409` busy, and the server tries again later.
   - *The server*: `cli_file_copies.node_id` (migration 0139; null is the server's worker) says where a
     conversation's folder is, `cliaccounts.NodeFiles` resolves the person's own node (a node of
     another person, an unconfirmed or removed one is gone; one that is not connected is offline), and
     `Remote` talks to it with the strict client (a 200 only, bounded replies, one JSON value with no
     unknown field, a collect stream read through `ReadCollected` like every other).
   - *Offline and gone*: an offline node keeps its rows, its saves are retried by the next `Prepare`, the
     cleanup job and a release, and the turn runs without files (`unavailable: computer`); nothing is
     dropped. A node that is gone (removed or unpaired) takes its rows with it, since its folder is not
     reachable by anyone. A conversation that moves between the server's worker and a node (or between
     two nodes) is saved from its old place and the old folder removed before the new one is made.

## Decisions

The owner's answers to the design's questions (2026-12-07):

1. Any member of a shared space can mark a file or folder in it private.
2. The limits above stand.
3. A conflict saves the agent's version beside the file, numbered as an upload is.
4. Paired computers get the working folder too (slice 6).
