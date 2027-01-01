# Files & Docs and My files

**Files & Docs** in the sidebar holds the documents, whiteboards and files of your personal space
and the team spaces you can read. Its documents and supporting files are available to agents under the existing
space permissions and [Private marks](api.md#private-paths).

Your personal space is labelled **Personal** wherever it is listed beside other spaces: the
Files & Docs space selector and breadcrumbs, a personal board's place, the Apps page's group,
and the settings, storage and approval views. In a sentence it is "your personal space".
It is never called My files.

**My files** opens from Personal in Files & Docs, above its documents, with a link to each
connected file source below it. It has no entry of its own in the sidebar; its address
(`/w/<workspace>/files`) is unchanged. It holds your own uploads, and only those. Upload or drop files into a folder,
open them in the file viewer, or download, rename or delete them. The same screen links
to connected file sources, when available. A file you want the team to use can be copied
to a team space after you choose the destination.

My files and the connected sources open beside the list of documents, which stays in place. On a
phone they take the whole screen, and the link above the title goes back to the list.

On a wide screen, Personal shows **Recent files** while no document is open: up to ten documents and
whiteboards, by when each was last edited or viewed. Edits come from the space's history. Views are
kept in this browser only, per person, and are never sent to the server. Files in My files are not
in this list. Home's Recent files card shows three files the same way, across every space you can read.

Use **Attach from My files** in an unshared conversation to select an existing file.
The choice adds a draft chip without making another copy. Sending the message gives
that conversation's agent read access to the selected version while it remains at
that path. A later change requires sending the new version. A Private mark on the file
or its folder prevents attachment and blocks new reads by the agent, even for earlier
attachments. See [Attaching files](chat-attachments.md).

## Files on existing installations

The two collections share personal-space storage, version history, quota, export and
account deletion. New My files uploads go under `attachments/.personal/`. Chat uploads
keep their original `attachments/YYYY-MM-DD/` paths and appear under **Chat uploads**.
Existing document URLs for these files open the My files viewer. The search migration
removes the corresponding index entries and leaves the files, versions and references
in place. Team spaces can use the same folder names for wiki materials.

Uploads made before the split outside those folders have no metadata that identifies
them as personal. They stay in the wiki, where an owner can open a file and use
**Move to My files** to classify it deliberately. This is a rename, so a link to the
former path follows the usual rename behavior. Wiki assets elsewhere, including assets
in non-dated subfolders of `attachments/`, remain under their existing space permissions.

## Finding files and dropping folders

In Files & Docs one box, above the lists, finds by name and searches inside. As you type, the
whiteboards, folders and files below narrow to those whose path has every word, in any order
and without accents, and the groups and folders that match expand. Nothing is sent to the server
while you type. Clear the box to return to your previous view. The link to My files stays, since
its files are not in this list.

Press Enter, or choose **Search inside files for “…”** under the box, to search the text of
documents, cards and app records. The results open in the main area and the full list comes back.
**Search all spaces** widens that search to every space you can read and to your own
conversations; the names below are always those of the space you are in.

Right-click a row or open its actions menu to copy a document path or
link, download a file, or create a document or upload a file in a specific folder.

Drop files or folders onto a folder row in Files & Docs or My files to put them there.
Elsewhere in Files & Docs a drop goes to the open document’s folder, or to the top of the
space when no document is open. My files uses the open folder. The Chat uploads group
itself has no upload destination, so a drop there uses the top of My files.

In a desktop app recent enough to know the link, on a server that lets people connect computers,
My files also has **Share a folder from this computer**, which opens the app's own window at its shared folders
([the desktop app](desktop-app.md#a-pressed-link-for-the-app)).

Browsers that provide directory entries or relative paths preserve the folder structure.
Each drop can contain up to 1,000 entries including folders. A larger drop stops before
any files are sent. The destination path counts toward the limits of 16 levels, 1,024
bytes in total and 255 bytes per name. Empty directories have no stored representation.
The app skips hidden names starting with a dot (including `.env` and `.git`), common
dependency folders such as `node_modules`, `vendor` and `venv`, and unsafe names.

The server checks write access, quota and file size for each upload. Read-only and
archived spaces refuse a drop before scanning it. A name already in use gets a numbered
copy. The app lists skipped and failed entries and continues with other files. **Cancel**
stops pending uploads and leaves completed files in place.
