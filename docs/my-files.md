# My files

Every member has a Files section in the sidebar. Its first tab, **My files**, is the
person's own private space in the knowledge base shown as a file manager; the outside file
sources an admin set up (Google Drive, OneDrive) follow it as more tabs
([integrations.md](integrations.md)).

## Where the files are

My files is the private space, not storage of its own. So everything that holds for a
private space holds here: only its owner reads and writes it, admins don't get in, its size
counts against the owner's private-space quota ([quotas.md](quotas.md)), Markdown and small
files keep their history and large files are kept unversioned, and the person's export and
the purge of a deleted account cover it. Chat attachments land in its `attachments/`
folder ([chat-attachments.md](chat-attachments.md)), so they show up here too.

The page only uses the knowledge base's own routes ([api.md](api.md)): the list of
documents, a create with the raw `PUT` for an upload, `PATCH` to rename or move, `DELETE`
with the version that was listed, and `?raw=true` for a download or an image's thumbnail.
It adds no route and no access check of its own.

## What a person can do

- Browse folders, with breadcrumbs; images show a thumbnail.
- Upload with the button or by dropping files on the page, into the folder that is open. An
  upload is a create, so a name that is taken gets a number (`report (2).pdf`) and never
  replaces a file; a refused file (size, quota) is named in the error with the server's
  reason.
- Make a new document (Markdown) in the open folder, or a new folder. A folder exists in
  git only through its files, so a new folder is opened at once and is kept once a file is
  in it.
- Open a file in the knowledge base (to read, edit Markdown, see its history), download it,
  rename or move it, or delete it.

## Private files

A file or folder in My files, or in a shared space, can be marked **private** ([api.md](api.md#private-paths)): it is
hidden from every agent. Anything under a private folder is hidden with it, a move or rename takes the mark along,
and deleting the file removes it. In My files only the owner sets a mark, and it changes nothing for anyone else; in a
shared space any member can, and it is recorded in the audit log
([cli-files.md](cli-files.md#private-hidden-from-every-agent)).

In the web app, each file's and folder's menu, in My files and in a shared space's document list, has a **Private**
item (**Not private** when the path has a mark), and a lock marks what is private. A file or folder under a private
folder shows the lock too, as one that comes from its folder: its menu item is disabled, since the mark to clear is the
folder's. A line on the page says "Agents can use these files. Private ones are hidden from them." A shared space's
readers see the item as well, because any member may mark.

The marks of a space are read once when it is shown, and again each time its list of files is read again (after a
change, a move or a delete, so a mark that followed a move or went with a delete shows at once). A refused request,
such as a space at its limit of marks, is shown with its translated error under the line.

## Agents

The agent acts for the conversation's owner, so it reaches the same files through its
knowledge-base tools (`list_docs`, `read_doc`, `write_doc`, `move_doc`, `delete_doc`) on the
owner's private space. What it can read is still limited to text and Markdown; reading
images and documents, and giving CLI agents the files on disk, are separate changes.
