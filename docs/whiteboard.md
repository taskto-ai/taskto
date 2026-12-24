# Whiteboards

People in a space draw together on a whiteboard (sticky notes, rectangles, ellipses, arrows, text,
freehand) and see each other's changes live. A whiteboard is a document of the space, so it has the
space's access, history, export and backups like any other. This page is the server's side; the
web app draws a board (SVG, pan and zoom, kept live) but its tools are not built yet, and search
covers a board's text.

In Files & Docs the web app presents whiteboards as their own kind: the pane of a space has a
"Whiteboards" group after the search box and before the file tree, listing that space's
whiteboards by name (the `.whiteboard.json` suffix is the storage, never the name), and the file
tree lists everything else. Typing in the box narrows the group with the tree, by folder and name
without the suffix, and the group is hidden while none match. A writer creates one from the group's plus button or the New menu, and
moves or deletes one from its row's menu, the same dialogs as the board's own menu; a reader only
opens them. Nothing changes in storage, access or search: the list is the space's document list
filtered by suffix. A folder stays in the tree even when it holds only whiteboards (its count
leaves them out), so its rename, move and delete still act on them; a whiteboard's row has the
same hide-from-agents mark and lock as a file's.

## The document

A file whose name ends `.whiteboard.json` (any case), in any folder of a space:

```json
{"version":1,"shapes":[{"id":"a1","type":"sticky","x":10,"y":20,"w":120,"h":80,"rotation":0,"text":"Ship it","color":"amber"}]}
```

- `type` is `sticky`, `rect`, `ellipse`, `arrow`, `text` or `draw`; `points` (each exactly two
  numbers) only on an `arrow` or a `draw`.
- `color` is one of the label colour roles (`amber`, `blue`, `green`, `pink`, `teal`, `violet`), never
  a literal, so every theme applies.
- Shapes are listed back to front. `id` is 1 to 64 letters, digits, `-` or `_`; coordinates and sizes
  stay within one million in either direction; a size is never negative.
- Limits: 2000 shapes, 64 KiB of text in all, 1 MiB as a file — measured as the file is kept again,
  not as it was written (a number written `1e+06` is kept `1000000`), so a board near the limit cannot
  slip in as fewer bytes and then refuse every edit. A file that breaks them is refused with
  `413 whiteboard_limit`, and one that has a field this version doesn't know, or is not a board, with
  `400 whiteboard_invalid`: `internal/knowledge` refuses to write either, and opening a file that became
  one some other way (a rename) says so.

## Operations

A batch is 1 to 100 operations that are applied in order and either all take effect or none does.

| Operation | Effect |
|---|---|
| `{"op":"add","shape":{…}}` | Appends a shape. An id that exists is left as it is, so a resent `add` does nothing twice; a batch as a whole is not idempotent (resending an `update` or an `order` applies it again, over what others did meanwhile, and takes a `seq` of its own). |
| `{"op":"update","id":"…","set":{…}}` | Sets `x`, `y`, `w`, `h`, `rotation`, `text`, `color` or `points`, each a value of the property's own kind and never `null`; `id` and `type` never change. The properties are checked even when the shape is not there, so a batch that names a missing shape is refused for a bad value just the same, never logged unseen. |
| `{"op":"delete","id":"…"}` | Removes the shape. |
| `{"op":"order","id":"…","to":"front"\|"back"}` | Moves the shape to the end or the start of the list. |

Naming a shape that no longer exists does nothing (someone deleted it first). There is no CRDT:
the server takes batches one at a time in the order they arrive, numbers each with `seq`, and the
last writer wins per property. Two people moving one shape at once is rare on a whiteboard, and
harmless: the later position stays.

## How a board is kept

- **In memory and in `whiteboard_ops`.** The first read or write of a board loads the document,
  validates it, and replays the log of batches not yet saved onto it. Each accepted batch is
  written to the log in one transaction before it is applied in memory and announced, so a crash
  loses nothing that was acknowledged.
- **A snapshot** is committed through `internal/knowledge` (the only code that writes a space's
  repository) two minutes after the first unsaved batch, and on shutdown: one commit, "Whiteboard
  edited", by the last person who edited, with the document's version as its base. The log up to it
  is then deleted and the board leaves memory. The row and the log are only updated if the row
  still has the document version and the `seq` the save started from, in one transaction: if
  someone else replaced the document after the commit, the row now belongs to their version, and
  the batches accepted on it since stay in the log.
- **A save that dies between its commit and its row is finished, not lost.** Before it commits, the
  save notes in the row the version and `seq` of the snapshot it is about to make, and a later save
  that finds the note checks the repository before replacing it: a document that is the note's own
  is adopted, with the batches logged since kept; a document still at the save's base means the
  noted commit never landed, and the note is simply replaced; any other document sends the board to
  the reload below. A crash after the commit is closed at the next load the same way, which
  recognises its own document — the row's noted version — and finishes the save. An external write
  still wins: a document that is not the save's own clears the note and resets the board as below.
- **A board that comes back with batches still in its log** schedules their save at once, without
  waiting for a new edit.
- **At start**, every board that still has a log is found and saved without waiting to be opened:
  a crash could have left them, and the log's batches were acknowledged. A board of an archived
  space is left alone, its log waiting.
- **Access.** Every read checks read access to the space; a batch checks write access in the
  transaction that logs it, so a downgrade that commits first refuses it and one that commits
  after it doesn't undo it. A stream's access check is the space check plus the board still
  existing with a document.
- **Not yet:** a snapshot when the last person leaves (only the timer, a recovered board's own save
  and shutdown); the web app's canvas draws a board, keeps it live and edits it (six tools, select,
  move, resize, order, text, and a hidden list of the shapes that selects one without the pointer),
  but a shape's rotation has no handle of its own.

## When someone else changes the document

Others' edits win. Any commit the whiteboard didn't make to the document's path (an upload, a
restore of an older version, a rename, a deletion, a new file of the same name, even with the same
bytes) resets the board in the same call that commits it, before anyone else can write: the log of
unsaved batches is dropped, never laid over the other document, and the board is the document as
it now is. Batches that had been acknowledged and were not yet saved are lost by this rule, and
the server says so rather than closing a stream and leaving the editor to guess:

- the stream gets a `replaced` event with the new `seq` and `discarded`, the number of batches
  that were dropped, and carries on from there;
- the board's `seq` moves on and a snapshot read afterwards says `discarded` (until the next
  accepted batch), so a client that was offline when it happened can tell too;
- a deleted document ends its streams and reads as not found; the count waits in the board and
  is reported if a document of that name is created again, which starts empty, never with the
  old board's edits.

A document that is replaced while a board is loading is detected by reading it again once the
board is in memory. A crash between the other commit and the reset is closed at the next load,
which finds the log made on another version and drops it the same way.

## Who is here, and their pointers

Presence and pointers are kept in the server's memory and nowhere else: no table, no log, no file,
no commit, and nothing survives a restart. They travel on the board's live stream, so they reach
exactly the people who can read the space at the moment each event is written (the stream checks
access again before it writes any event that carries data, and ends when access ends).

- **Presence.** A stream is announced to the others only after its access check on connect has
  passed. The newcomer first gets a `presence` event with everyone here,
  `{"members":[{"user":1,"name":"Ana","color":"blue"}]}`, and the others get `join` with that
  person. A person with several streams (two tabs) is one person: `join` comes with their first
  stream, and `leave` (`{"user":1}`) when their last one ends, whatever ended it: the person closing
  the board, the session ending, access being lost, a connection that closed, or a stream that
  fell too far behind and was cut. `color` is one of the label colour roles, the same for a
  person on every board (a stable hash of their id); `name` is their display name, up to 60
  characters (all of them: the list's per-person limit, 512 bytes, fits 60 characters of any kind),
  and is the only free text presence or pointers carry. The list names everyone on the board, however
  many, so a person missing from it has left. A long list comes as several `presence` events, in order,
  each within the live stream's 64 KiB event limit and each with `"last":false` but the final one
  (`"last":true`); the web app collects the parts and shows no one, nor draws a pointer, until the last
  part has arrived, and a stream that fell behind before the list was in is cut with a `resync` and
  asks again.
- **Pointers.** `POST …/whiteboards/{path}/cursor` with `{"x":…,"y":…}` in board coordinates
  (within the same one million as shapes) is a `cursor` event `{"user":1,"x":…,"y":…}` for everyone
  here except the sender, on all of the sender's streams. It is not stored, not numbered (its stream
  `seq` is 0, as a `join`'s is, so no one sees a gap), and not saved in a snapshot. A reader may send them (a viewer is on the board
  too). A pointer from a person with no open, announced stream is answered `204` and sent to no
  one, so a pointer that was in flight when someone left does not bring them back.
- **Limit.** 20 pointer positions per person per second (`429 whiteboard_cursor_rate_limited`
  beyond it); one person's flood limits nobody else. The web app sends at most 10 a second, only
  while the pointer moves, and an idle pointer fades after 5 seconds.
- **Cost.** With five people moving at once, the server takes at most 50 requests a second for a
  board and checks each receiver's access once for each of the 4 events it writes, 200 cheap
  indexed reads a second at the very most. That is measured against the limit, not on a busy
  server; if it is ever too much for a board, this one path can move to a WebSocket like the
  agent browser's, with the same access rules.
