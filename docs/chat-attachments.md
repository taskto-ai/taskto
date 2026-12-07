# Attaching files in the chat box

A paperclip in the chat box's toolbar, dropping files on the box and pasting a file or an image
put files into the knowledge base and attach them to the message being written. This page says
where they go, who may attach, and what the agent and the other readers get.

## Where a file goes

A conversation has no space of its own, and the agent acts for the conversation's owner. So a
file goes into the **owner's private space**, which every member has, which nobody else writes and
which is as private as the conversation. Its size counts against the owner's storage quota for
private spaces. A shared space would publish a chat attachment to everyone in it, and only some
conversations have an origin space, so neither is a default.

The folder is `attachments/<yyyy-mm-dd>/<file name>`, the day in UTC. A name that is taken that day
gets a number before its extension (`report (2).pdf`): the upload is a create, with no
`base_version`, so it can never replace a file. A pasted image has no name, so it is called
`pasted-image-<hhmmss>.<extension>`. The file name is cleaned on the client (separators, control
characters and names the knowledge base reserves are replaced, a long name is shortened); the
knowledge base's own checks are still the ones that decide.

The upload is the knowledge base's own: `PUT /api/workspaces/{workspace}/spaces/{space}/docs/{path}`
with `Content-Type: application/octet-stream` ([api.md](api.md)). Its size limit (`413
file_too_large`), the private space's quota (`507 quota_user`), the unversioned storage of large
files and its access checks all apply, and the chip shows the server's own refusal. Nothing is
stored apart from the document.

## Who may attach

Only the conversation's **owner**, and only while **nobody else can read** the conversation. The
agent runs as the owner, so a file in a participant's private space could not be read by it, and a
file in the owner's private space must not reach people the conversation is shared with. The
server checks both when the message is sent (`403 conversation_read_only`, `409
conversation_files_shared`), and refuses to share a conversation that has attached files (`409
conversation_private_attachments`), as it does for one with an attached transcript. The paperclip
says why it is off in each case.

## What the agent receives

The message is sent with `attachments: [{space, path}]` next to its text. The server checks each
file again at that moment (it exists, under `attachments/`, in the caller's own private space), keeps
the list in the entry's data and adds to the end of the agent's copy of the message:

```
Attached files (in the user's knowledge base):
- attachments/2026-12-06/report.pdf (space_id 7)
```

The agent opens a file with its knowledge-base tools. `read_doc` reads Markdown and UTF-8 text of
up to 1 MiB, the text of Word (`.docx`), Excel (`.xlsx`) and PowerPoint (`.pptx`) files and PDFs ([agent-tools.md](agent-tools.md#reading-office-files)), and a PNG,
JPEG, GIF or WebP image of up to 5 MiB, which it returns as the image itself
([agent-tools.md](agent-tools.md#images-from-tools)); it refuses other binaries, large files, audio, video and
archives. So an older `.doc`, `.xls` or `.ppt`, or an archive is stored and listed
(`list_docs`) and the agent can name it, but not open it: the paperclip's tooltip says so. A scanned PDF
opens, but has no text to read.

## Images the agent sees

A picture is not only listed. When the conversation's model accepts images, the send reads the attached
PNG, JPEG, GIF and WebP files (by their names, then by their first bytes) and the agent gets them as image
parts of the user message, after its text, so it sees them without opening anything. This is decided
and done on the server, never by the client:

- **Access is asked again at the moment of the send.** The image reader (`conversations.ImageReader`,
  `knowledge.Store.OwnPrivateImage`) checks that the space is the caller's own private space in this
  conversation's workspace and reads the file through `internal/knowledge` as the owner; a file that
  fails any check is left out as an image and stays in the text listing. A message that can't carry
  files at all (another reader, a shared conversation) is refused before this, as above.
- **Bounds.** At most 5 images per message (`conversations.MaxImages`), each at most 5 MiB, 15 MiB
  together (`MaxImageTotal`), taken in the order attached; one that doesn't fit is only listed. The sidecar
  checks the same bounds again, and that the bytes are the named image type.
- **Which models.** A model's `images` flag (an account's model, the operator's providers file or an
  endpoint's `architecture.input_modalities`, [api.md](api.md#model-providers)) says it takes
  images; the sidecar gives such a model image input. For a model without it the text listing is all
  there is, and no bytes are read. The built-in providers with no signal are text-only, so an admin
  sets `images: true` on a model that sees.
- **CLI turns** (Claude Code, Codex, Grok Build, OpenCode) get the text listing and no bytes in the prompt:
  they open the picture with taskto's `read_doc` through MCP (`/cli-mcp`), which returns it as an MCP
  image content, and a CLI shows that to its model as it does any tool's image. Whether a given CLI version
  passes a tool's image to its model is the CLI's: where it doesn't, the model has the file's name only.
- The bytes are part of the message in the agent runtime (they are what the model is shown on every
  later turn), but the conversation's events and its entries pages the server relays carry an image
  part with empty `data`, so the web app never downloads them; the chip's thumbnail is the document.

A person's chip on the sent message is drawn from the entry's `files`, never from the text, so text
typed in the same form stays text. A chip links to the document in the knowledge base. A PNG, JPEG,
GIF, WebP or AVIF image is shown as a thumbnail instead, both in the chat box while it is attached
(from the file in memory, or from the knowledge base for a restored draft) and on the sent message,
read with `?raw=true`, which names an image's type for that. An SVG stays a chip.

## What is kept, and what can be left behind

- Files that finished uploading stay in the message draft across a reload (per account and
  conversation, forgotten at sign-out); uploads that were running or had failed are not kept.
- A file whose chip is removed, or whose message is never sent, stays in `attachments/` and can be
  deleted there. A crash between the upload and the message leaves the same.
- When an upload's reply is lost, Retry first reads the path it tried last: a file there of the
  same size is the one the first try stored and is attached as it is, so one attempt makes one
  file; when that look-up fails too, the chip stays failed and Retry tries the look-up again. Retry is off while the conversation is shared, as the paperclip is.
- At most 10 files go with one message; the 11th is refused before it is uploaded.
- Sending waits until every upload has finished, and a failed one has to be retried or removed.
