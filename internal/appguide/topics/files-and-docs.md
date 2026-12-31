title: Files & Docs, the knowledge base
summary: Documents, uploads and whiteboards in spaces, their history, private marks, publishing files and sites to a link, and My files.
screens: knowledge, files
tools: list_spaces, list_docs, read_doc, write_doc, move_doc, delete_doc, doc_history, restore_doc, search_docs, open_in_app

**Files & Docs** holds the documents, whiteboards and files of the Personal space and of the team spaces the person can read.

## Documents

A document is a Markdown file in a space. Choose the space, then open a document to read or edit it, or make a new one. Folders are part of a document's path. Every save is a version: the history lists who changed a document and when, and an older version can be brought back.

Tools: `list_docs`, `read_doc`, `write_doc` (pass the version read when replacing), `move_doc`, `delete_doc`, `doc_history`, `restore_doc`.

## Uploads

Files can be uploaded into a space beside its documents. The agent reads plain-text files, Word (`.docx`), Excel (`.xlsx`), PowerPoint (`.pptx`) and PDF files as text, and PNG, JPEG, GIF and WebP pictures as pictures. The older `.doc`, `.xls` and `.ppt` formats are not read, and a scanned PDF has no text to read.

## Whiteboards

A whiteboard is a document of a space that several people draw on at once. It is opened from Files & Docs like a document.

## Private marks

A file or folder marked **private** is hidden from agents: the tools answer it as not found.

## Publishing

Anyone who can write to the space can open **Share → Publish to a link** on a Markdown document, HTML page, PDF or image (PNG, JPEG, WebP, GIF or AVIF).

For a static site, open the site folder's `index.html`. To include files the HTML or CSS doesn't reference, choose **Show all supported files in the site folder**. Select each file to include. Everyone with access to the link can see every selected file.

The server needs a public address for all publishing. A workspace link lets any signed-in member of the workspace see the copy, even when public links are off. To share outside the workspace, an admin must enable public links (see `workspace-admin`). Choose anyone with the link or require a password.

By default the link shows a snapshot. Only the publisher or a workspace admin can update it manually or turn on **Update automatically**. Both need write access to the space. Any writer can withdraw the link.

Automatic updates share later edits by any writer while the publisher still has write access. If the publisher loses write access but can still read the space, the link can keep showing the last snapshot without further updates.

## My files

**My files** opens from Personal in Files & Docs. It holds the person's own uploads, and the links to their connected file sources. A file the team should use can be copied to a team space.

## Opening one for the person

`open_in_app` with `document` opens a document in a new tab of their desk.
