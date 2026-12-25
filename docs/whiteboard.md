# Whiteboards

People in a space draw together on a whiteboard and see each other's changes live. A whiteboard is a
document of the space, so it has the space's access, history, export and backups like any other. The
canvas is [Excalidraw](https://github.com/excalidraw/excalidraw) (MIT), built into the web app and
loaded only when a whiteboard is opened. Everything it draws is kept by this server, and nothing it
does contacts another one ([below](#nothing-leaves-the-server)).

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

A file whose name ends `.whiteboard.json` (any case), in any folder of a space. It is Excalidraw's own
scene, version 2, with one element on each line:

```json
{"type":"excalidraw","version":2,"source":"taskto","elements":[
{"id":"a1","type":"rectangle","x":10,"y":20,"width":120,"height":80,"strokeColor":"#1c4f9c","index":"a0"}
],"appState":{"viewBackgroundColor":"#ffffff"},"files":{}}
```

So a downloaded whiteboard opens in any Excalidraw, a scene saved by one can be uploaded as a
whiteboard, and a version in the history differs from the next only in the lines of the elements that
changed.

- `type` of an element is `rectangle`, `diamond`, `ellipse`, `line`, `arrow`, `freedraw`, `text` or
  `frame`. Each type has a closed list of properties, each with its own check: numbers in a range,
  a colour that is only a colour, an id of 1 to 64 letters, digits, `-` or `_`, points of exactly
  two numbers. Keys are matched exactly, and a `null` is no number.
- **What isn't on the list is never kept.** Another version of Excalidraw may write a property, an
  `appState` key or a top-level key this server doesn't know. In a file it is ignored: the board opens
  without it, and no reply, stream or later save has it. In an operation an unknown property is refused, since
  only this web app sends them. `customData` is dropped in both. An uploaded file itself stays in the
  repository as it was uploaded until the board's next save.
- A `link` starts with `http://`, `https://` or `mailto:` and something after it, has no whitespace or
  control character and is at most 2048 bytes, so never `javascript:` or `data:`. A stray `%` is fine. The
  web app has the same rule (`internal/whiteboard/scene/testdata/links.json` is checked by both), and
  takes only the link off a pasted shape that breaks it.
- **No images and no embedded pages.** An `image`, `embeddable`, `iframe` or `magicframe` element
  and any entry in `files` are refused ([images](#images)).
- `index` is the element's place from back to front: a text that sorts between its neighbours', so
  moving one element to the front changes that element alone. Elements without good ones get them in
  the order of the file. Two people can add an element at one place at the same moment, so a live board
  may have an index twice, with the ids deciding the order; they are made different when the board is next opened, unless it is so
  close to its limits that longer ones don't fit, and then it stays as it is.
- `appState` keeps only `viewBackgroundColor`, `gridSize`, `gridStep` and `gridModeEnabled`. A
  selection, a zoom or a tool is each person's own and is never sent.
- `version`, `versionNonce` and `updated` are kept because they belong to the format. The server
  doesn't decide anything by them.
- Limits: 5000 elements, 256 KiB of text in all, 20,000 points in one line or stroke, 1 MiB for one
  element, 8 MiB as a file, measured as the file is kept again and not as it was written. They are
  this wide so that every board of the first format fits: its 64 KiB of text can take six bytes a
  character in JSON, and a text is stored twice. There is also a limit on [patterns](#patterns). A file that breaks them is refused with
  `413 whiteboard_limit`, and one that is not a board with `400 whiteboard_invalid`:
  `internal/knowledge` refuses to write either, and opening a file that became one some other way
  (a rename) says so.

### Patterns

A hachure, cross-hatch or zigzag fill is drawn line by line, on the main thread of everyone who opens
the board, so one very large shape with thin lines could freeze it for all. The server estimates the
work of each fill from the shape's size, its stroke width and, for a line or a stroke, the length and
number of its points (`internal/whiteboard/scene/fill.go`), and refuses more than 25,000 for an
element or 100,000 for a board with `413 whiteboard_limit`. A solid rectangle, diamond or ellipse costs nothing. Dashes, dots
and roughness are cheap at any size and have no limit. The web app works it out the same way
(`limits.ts`; both check `testdata/fills.json`) and, when a shape is over, gives it a plain fill, or none if
that is still too much, with a notice. The first format has solid fills only.

### The first format

`{"version":1,"shapes":[…]}`, with sticky notes, rectangles, ellipses, arrows, texts and drawings, is
still accepted (up to its own limits: 2000 shapes, 64 KiB of text, 1 MiB). The server converts it
when the board is opened, always to the same elements: a note is a filled rectangle with its text
bound to it, a drawing is a line through the very points it had, and a label colour becomes that
hue's light theme colour, which Excalidraw darkens for the dark theme. Opening a board writes
nothing. The document becomes version 2 with the first change's snapshot, and the version before it
stays in the history. New boards are version 2 from the start.

## Operations

A batch is 1 to 500 operations that are applied in order and either all take effect or none does.

| Operation | Effect |
|---|---|
| `{"op":"add","element":{…}}` | Adds an element, which must have an `index`. An id that exists is left as it is, so a resent `add` does nothing twice; a batch as a whole is not idempotent. |
| `{"op":"update","id":"…","set":{…},"bind":{"add":[…],"remove":[…]}}` | Sets the properties in `set`; `id` and `type` never change. `bind` adds and removes entries of `boundElements` (the arrows and the text attached to an element), so two arrows attached at once both stay. The values are checked even when the element is not there. |
| `{"op":"delete","id":"…"}` | Removes the element. |
| `{"op":"view","set":{…}}` | Sets properties of `appState`. |

Naming an element that no longer exists does nothing (someone deleted it first). There is no CRDT:
the server takes batches one at a time in the order they arrive, numbers each with `seq`, and the
last writer wins **per property**. One person moving an element while another recolours it keeps both.

Excalidraw's own way (`reconcileElements`) keeps the whole element with the higher `version`, and of
those two changes it would silently drop one, so it isn't used. The web app compares three states for each
property: what the server last said, what it says now, and what is on the canvas. It sends only what
the person changed, one batch at a time, and lays the others' changes under what isn't sent yet.
A property someone else changed while it was being changed here is remembered as it was before both:
if the change here is undone before it is saved, or the server refuses it, the other person's value
shows, and the old one is never sent over it.
Changes made while the connection is down are sent when it returns. If the server refuses a batch, for
what is in it or for a limit, the web app sends it again in halves until it has found the
operation, and only that one is undone, with a notice.

A batch counts as part of the board from the moment it is sent, not from when its echo arrives on the
stream. So what a person undoes or redoes while a save is being answered is a new change on top of it,
sent once that save is settled, and the late echo doesn't bring back or take away anything.

That holds when the board has to be read again while the save is still unanswered, after the stream was
lost or reconnected by itself. From the first such reading the page waits ten seconds at most for the answer or
the echo; more readings don't make it longer. Then, or as soon as the request fails, it reads the board
again, takes as saved what it finds there, and sends the rest again. If the first save arrives later still,
it is an ordinary change: something undone meanwhile can come back.

A line drawn by hand has its points rounded to a thousandth, and one of more than 20,000 points
becomes several strokes in one group, each starting where the one before ended. It is one step of undo, and if it was selected, all its pieces are.

### Closing a board before everything is saved

The canvas goes, and what wasn't sent yet is still sent (`sync.ts`, `closing.ts`): the page waits for the
batch on its way, tries again after a lost connection, a `429` or a `5xx`, and keeps the board's
stream open until the server has everything, for at most ten minutes.

- After three seconds a message says the board is still being saved, then that it was, or, if it
  can't be, that the last changes are lost and why.
- The browser asks before the page is closed or reloaded meanwhile. If it is closed anyway, what is left
  goes in one last request when it is small enough for the browser to send.
- A line or a stroke still being drawn is saved as it is on the canvas.
- Two panes of one board are each saved, and opening the board again waits for both, so it never shows an
  older board.
- Signing out ends it without a message and sends nothing more, so no change is ever sent by the
  next person to sign in. Unsaved changes are then lost.
- A resend is safe: an element that was added keeps its id, so it is added once, and an update sets
  values. When a request's answer was lost and someone else changed the same property in
  between, the resend is the last writer.

What can still be lost, by the rule above: when two people type in one text at the same moment, the
later text stays, whole; and an element someone deletes is gone even if another person was changing
it.

### Leaving the page

When the page itself is left while the board is connected, it sends what isn't saved in one last request that outlives it. A save
may still be on its way then, and nobody will hear whether it arrived, so the request holds what the person sees
at the end, as compared with the board both with that save and without it. An operation that turns out
to be a repeat does nothing: adding an element that is there, and changing or deleting one that isn't,
have no effect. Three cases remain:

- The two requests travel apart. If the save arrives after the last request, what was undone or changed
  since it was sent goes back to what the save says.
- If the save had arrived and another person has changed the same property since, and this page hadn't
  heard of it, the last request puts this person's value back over theirs.
- A browser takes about 60 kB in such a request. If the whole is larger, the page leaves out the undo of
  what the save on its way holds; if that is still too large, it sends only what changed since that save.
  If nothing fits, or the connection is down, nothing is sent.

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
  and shutdown).

## Nothing leaves the server

Excalidraw by itself loads its fonts from a public CDN and offers features that open other sites. Here:

- **Fonts** come from `/assets/excalidraw-<version>/fonts/`, inside the server's binary. The build
  (`web/pwa/excalidraw.ts`) copies them there, takes the CDN's address out of the bundle, and fails if the bundle names
  a font the copy doesn't have or a CDN. The development server (`make dev-web`) gets the same
  changes and the same fonts.
- **Off:** the library and its site, embedded pages, diagrams from text (Mermaid) and AI, collaboration,
  shareable links, and the links to Excalidraw's own pages. Pasted content loses its images and embeds
  before Excalidraw sees them, since a pasted scene can name an image by an outside address.
- A link a person puts on an element opens only when someone follows it.

`web/e2e/app/whiteboard.e2e.mjs` types in every font, in Chinese too, pastes images, embeds and crafted scenes, opens the menus,
exports, and
fails if the page asks anything of another host.

- **Chinese, Japanese and Korean** text is drawn in the device's own font. Excalidraw's font for it (Xiaolai,
  over 200 files) is not shipped, and neither is Liberation Sans, which a document can name but no
  menu offers and whose version there is under the GPL. The build takes both out of the code that
  registers fonts, so nothing asks for them, here or at the CDN. They are the only two it lets be missing,
  by name.
- The addresses of Excalidraw's services are replaced in the bundle by one that can't exist
  (`off.invalid`), and the build fails if one is left.

The licences of the fonts that are shipped are in `web/licenses/excalidraw-fonts.txt` and in the
app's own list of notices.

## The list of shapes

The canvas is a picture, which a screen reader can't read. The **Shapes** button in the row above it
opens a list of everything on the board, from back to front, as buttons that say the kind, the text
and, for an arrow, what it connects. Two people who label one shape at the same moment make two texts,
and each is listed (`web/src/whiteboard/ShapesPanel.tsx`). Choosing one selects it
on the canvas and scrolls to it. With one chosen:

- the arrow keys move it, further with Shift, and Delete removes it; Ctrl+Z and Ctrl+Shift+Z undo
  and redo. The same actions are buttons: edit the text, move, bring to the front, send to the back,
  delete;
- a locked shape can only be unlocked;
- **Add a shape** makes one of the chosen kind, with a text, in the middle of the view.

Each action changes the canvas's own scene, so it is a step of undo and reaches the server as the
same checked operations as a change made with the pointer. A reader has the list without the
actions.

## Images

Images are off. The tool is hidden and the server refuses image elements and files. A pasted image, a
pasted SVG, an image in a pasted scene and the tool's shortcut are refused with a message. A picture dropped on the
board is uploaded to the space's own files, and a message says so. Excalidraw keeps an image's
bytes inside the scene, which would put megabytes in every version of the document and in the live
stream. To support them, each image would be a file of the space of its own, named by its hash and
written by `internal/knowledge` within the file limits and the quota, with only its name in the
element.

## Upgrading and going back

The web app says which format it speaks: `?format=2` on a read and `"format":2` with a batch. There is no
migration and nothing for a person to do, so the release that brings version 2 updates by itself (it needs no
`manual-upgrade: true`).

- **A tab left open from before the upgrade** is refused, for reading and for writing, before anything
  is applied. It says the server couldn't read its request and to reload the page. The change it was
  sending is lost, and nothing on the board is changed. A tab of this version that meets
  another format stops sending, keeps what is on the canvas and offers a button to reload.
- **A board that can't be opened** says why: it isn't a whiteboard this server can read, or it is over a limit.
  The web app of a server from before this version says that the connection was lost instead, which
  can't be changed any more.
- **Changes the older server had accepted and not yet saved** are in `whiteboard_ops` in the first format.
  At its start the new server replays them, converts the board and saves it as version 2.
- **Going back to an older server** loses nothing, but a version 2 board can't be opened there: it
  answers `400 whiteboard_invalid` and leaves the document and its log as they are. Boards nobody changed since the
  upgrade are still version 1 and open. To use a changed board there, restore its last version 1 from
  the history; the later changes stay in the history too. A board that still has unsaved version 2
  changes waits, untouched, for the newer server; stopping the newer server normally saves every
  board first. Restoring a version while such changes wait drops them, as for
  [any other change to the document](#when-someone-else-changes-the-document).

## Known limits

- An attached arrow follows a shape moved by the person who moves it; an arrow another person attached a
  moment ago may follow only from the next move.
- Excalidraw doesn't record a move with the arrow keys as a step of undo. The web app makes one when
  the key is released, so holding a key down is one step. Another key, a click or leaving the window
  ends the move too, so undo with the key still down takes back the move and nothing before it.
- If a person deletes an element and undoes that after the deletion was saved, the element comes back
  as that person last had it. A change someone else made to it that the person had not received is lost, and
  if two people bring the same element back at once, it is as one of them last had it.
- On a touch screen the opacity slider's track is thinner than 44 px.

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
  (within one million either way) is a `cursor` event `{"user":1,"x":…,"y":…}` for everyone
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
