# My files and the Library

**Library** in the sidebar holds the wiki for your personal space and the shared spaces you
can read. Its documents and supporting files are available to agents under the existing
space permissions and [Private marks](api.md#private-paths).

Your personal space is labelled **Mine** wherever it is listed beside other spaces: the
Library's space selector and breadcrumbs, a personal board's place, the Apps page's group,
and the settings, storage and approval views. In a sentence it is "your personal space".
It is never called My files.

**My files** in the sidebar holds your own uploads, and only those: the documents of your
personal space are in the Library. An empty My files says so ("Files you upload appear
here. Your documents are in the Library."). Upload or drop files into a folder,
open them in the file viewer, or download, rename or delete them. The same screen links
to connected file sources, when available. A file you want the team to use can be copied
to a shared space after you choose the destination.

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

The Library accepts dropped files too. A drop on the Library uploads each file to the folder
of the document in view (the top of the space when none is open), through the same
requests as My files, so the quota and the space's write access are checked by the server
exactly as for the upload form. It uses the same drop cue as My files. A space you can only
read, and an archived one, show no cue and refuse the drop with a short notice, sending
nothing.
