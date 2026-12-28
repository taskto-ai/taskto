# Attaching files in the chat box

The paperclip in the chat toolbar opens **Attach from My Files**, where you can select an
existing upload without making another copy. Choose **Upload from device**, drop a file on
the chat box, or paste a file or image to save it to My Files and attach it to the message.

A dropped or pasted folder attaches the files in it and in its subfolders, each under its own name, up to the limit of 10; past it the first
10 are attached and the box says so. Hidden files, dependencies and files that look like credentials are left out and named, as in
a folder upload to Files & Docs.

## What the message box says

Attaching adds the chips and nothing else, so the box keeps the height of its chip row. The first
time a person attaches a file in a browser, one line says where it goes (`Saved in My files under
Chat uploads.`); it is remembered per person in that browser and never comes back, and it isn't
cleared at sign-out. Every rule below stays one press away: an info button at the end of the chip
row opens a dialog with where files go, the quota, that they stay if the conversation is deleted,
that attaching stops sharing, who may attach, the limit of 10 and what the agent reads, and the
paperclip's description says where files go, the sharing limit and the limit of 10. The Share
dialog says the other direction (a conversation with files can't be shared; while it is shared,
nothing can be attached).

## Where a file goes

A conversation has no space of its own, and the agent acts for the conversation's owner. So a
file goes into **My Files**, using the owner's private-space storage and quota. Dated chat uploads
appear under **Chat uploads**. The same file won't appear in wiki browse, wiki search, or the
default CLI working-folder copy.

The folder is `attachments/<yyyy-mm-dd>/<file name>`, the day in UTC. A name that is taken that day
gets a number before its extension (`report (2).pdf`): the upload is a create, with no
`base_version`, so it can never replace a file. A pasted image has no name, so it is called
`pasted-image-<hhmmss>.<extension>`. The file name is cleaned on the client (separators, control
characters and names the knowledge base reserves are replaced, a long name is shortened); the
knowledge base's own checks are still the ones that decide.

The upload uses the private space's document storage through `PUT /api/workspaces/{workspace}/spaces/{space}/docs/{path}`
with `Content-Type: application/octet-stream` ([api.md](api.md)). Its size limit (`413
file_too_large`), the private space's quota (`507 quota_user`), the unversioned storage of large
files and its access checks all apply, and the chip shows the server's own refusal.

## Who may attach

A connected assistant can attach the owner's My files uploads to a conversation it opened, by its own
grant and under the same checks ([mcp.md](mcp.md#attaching-files)). Otherwise:

Only the conversation's **owner**, and only while **nobody else can read** the conversation. The
agent runs as the owner, so a file in a participant's private space could not be read by it, and a
file in the owner's private space must not reach people the conversation is shared with. The
server checks both when the message is sent (`403 conversation_read_only`, `409
conversation_files_shared`), and refuses to share a conversation that has attached files (`409
conversation_private_attachments`), as it does for one with an attached transcript. The paperclip
says why it is off in each case. A Private mark on the file or its folder prevents attachment.
When an existing file changes between selection and send, remove the chip and select the new
version.

## What the agent receives

The message is sent with `attachments: [{space, path}]` next to its text. The picker includes
`version` for existing uploads. The server checks that each file belongs to My Files in this
workspace and matches the selected version, when supplied. The entry stores each verified
version with its file path. The agent's copy of the message includes these instructions.

```
Attached files (use read_doc with the path and space_id):
- attachments/2026-12-06/report.pdf (space_id 7)
```

The conversation's agent can use `read_doc` with the attached path and space ID while the
attached version is current. A later change requires a new attachment. A Private mark also
blocks new agent reads of an earlier attachment. Files in messages saved before versioned
references were introduced still open for the owner. Attach one again to grant an agent access.

`read_doc` reads Markdown and UTF-8 text of up to 1 MiB, the text of Word (`.docx`), Excel
(`.xlsx`) and PowerPoint (`.pptx`) files and PDFs ([agent-tools.md](agent-tools.md#reading-office-files)),
and a PNG, JPEG, GIF or WebP image of up to 5 MiB ([agent-tools.md](agent-tools.md#images-from-tools)).
Unsupported binaries, audio, video and archives still upload to My Files. A scanned PDF
opens, but has no text to read.

## Images the agent sees

A picture is not only listed. When the conversation's model accepts images, the send reads the attached
PNG, JPEG, GIF and WebP files (by their names, then by their first bytes) and the agent gets them as image
parts of the user message, after its text, so it sees them without opening anything. This is decided
and done on the server, never by the client:

- **Access is asked again at the moment of the send.** The image reader (`conversations.ImageReader`,
  `knowledge.Store.OwnPrivateImage`) checks that the space is the caller's own private space in this
  conversation's workspace and that the version is the authorized one. A file that fails a check
  is left out as an image and stays in the text listing. A message that can't carry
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
typed in the same form stays text. A chip opens the file in My Files, including from older attachment links. A PNG, JPEG,
GIF, WebP or AVIF image is shown as a thumbnail instead, both in the chat box while it is attached
(from the file in memory, or from private-space storage for a restored draft) and on the sent message,
read with `?raw=true`, which names an image's type for that. An SVG stays a chip.

## Citing a file from Files & Docs or My Files

**Cite in a conversation** and **Start a conversation about this file** on a file's menu never put
the file's text in the message.

- A file in My Files is added to the conversation's draft as an attached file with the version that
  was listed, so the rules above apply: the owner only, nobody else reading, the version checked
  when the message is sent, and the agent's `read_doc` works while that version is current.
- Any other file is a link in the draft, `[name](/w/<workspace>/knowledge/<space>%3A<path>)`. The
  link names the document and nothing about its content: a version (the Git blob hash) would be
  readable by everyone who reads the conversation, so none is written. Links an older build wrote
  with `?v=…` open the current document and ignore the version.
- A link to the author's private space (`/knowledge/<space>` of their own private space, or anything
  under `/files/`) is a private citation. The server recognises the document route in any form the
  web app's router would open, so it fails closed: an absolute URL with any host (also with no public
  URL set), a relative path with or without the leading slash, `./` and `../` prefixes, dot segments
  (also as `%2e`), backslashes and a link split by a line break (the text is read as written and
  with its line breaks removed, and a match in either counts). Every distinct space a text names is
  asked about, once per scan, with no cap besides the size of the request (64 KiB). When that
  lookup fails, the send, note, start, title change or share is refused with a server error and nothing
  is written; a failed lookup is never taken for "not private" and never remembered. A message the owner sends records
  `cited` on its entry; the send is refused with `409 conversation_files_shared` while other people can
  read the conversation, and a note is refused the same way. Sharing or copying later is refused with
  `409 conversation_private_attachments`, and the share check reads every entry of the transcript
  instead of trusting the mark: the owner's prompts however they were written (a routine, an app
  effect or a child conversation starts with no mark), notes, checked against their author, and the
  conversation's title. A title that cites a private document is refused with
  `409 conversation_files_shared` while other people can read the conversation. The scan stops when
  its request ends. A note or a start holds the conversation's sharing gate until the agent runtime
  has answered or the time to admit it has passed, so a share can't scan before a note or a prompt
  the caller left behind has landed.
  A start whose prompt cites a private document is refused for a conversation others already read
  (`ErrCitesPrivateFile`). A link to a shared space is plain text, and so is anything a participant
  writes in a message.

## What is kept, and what can be left behind

- Files that finished uploading stay in the message draft across a reload (per account and
  conversation, forgotten at sign-out); uploads that were running or had failed are not kept.
- A file whose chip is removed, or whose message is never sent, stays in My Files and can be deleted there. A crash between the upload and the message leaves the same.
- When an upload's reply is lost, Retry first reads the path it tried last: a file there of the
  same size is the one the first try stored and is attached as it is, so one attempt makes one
  file; when that look-up fails too, the chip stays failed and Retry tries the look-up again. Retry is off while the conversation is shared, as the paperclip is.
- At most 10 files go with one message; the 11th is refused before it is uploaded.
- Sending waits until every upload has finished, and a failed one has to be retried or removed.
