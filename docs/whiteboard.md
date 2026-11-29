# Whiteboards

People in a space draw together on a whiteboard (sticky notes, rectangles, ellipses, arrows, text,
freehand) and see each other's changes live. A whiteboard is a document of the space, so it has the
space's access, history, export and backups like any other. This page is the server's side; the
canvas in the web app, search over a board's text and cursors come after it.

## The document

A file whose name ends `.whiteboard.json` (any case), in any folder of a space:

```json
{"version":1,"shapes":[{"id":"a1","type":"sticky","x":10,"y":20,"w":120,"h":80,"rotation":0,"text":"Ship it","color":"amber"}]}
```

- `type` is `sticky`, `rect`, `ellipse`, `arrow`, `text` or `draw`; `points` (pairs of numbers) only
  on an `arrow` or a `draw`.
- `color` is one of the label colour roles (`amber`, `blue`, `green`, `pink`, `teal`, `violet`), never
  a literal, so every theme applies.
- Shapes are listed back to front. `id` is 1 to 64 letters, digits, `-` or `_`; coordinates and sizes
  stay within one million in either direction; a size is never negative.
- Limits: 2000 shapes, 64 KiB of text in all, 1 MiB as a file. A file that breaks them is refused with
  `413 whiteboard_limit`, and one that has a field this version doesn't know, or is not a board, with
  `400 whiteboard_invalid`: `internal/knowledge` refuses to write either, and opening a file that became
  one some other way (a rename) says so.

## Operations

A batch is 1 to 100 operations that are applied in order and either all take effect or none does.

| Operation | Effect |
|---|---|
| `{"op":"add","shape":{…}}` | Appends a shape. An id that exists is left as it is, so a resent `add` does nothing twice; a batch as a whole is not idempotent (resending an `update` or an `order` applies it again, over what others did meanwhile, and takes a `seq` of its own). |
| `{"op":"update","id":"…","set":{…}}` | Sets `x`, `y`, `w`, `h`, `rotation`, `text`, `color` or `points`; `id` and `type` never change. |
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
- **Access.** Every read checks read access to the space; a batch checks write access in the
  transaction that logs it, so a downgrade that commits first refuses it and one that commits
  after it doesn't undo it. A stream's access check is the space check plus the board still
  existing with a document.
- **Not yet:** a snapshot when the last person leaves (only the timer and shutdown), a canvas,
  search text, cursors and presence.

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
