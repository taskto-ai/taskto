# App and skill gallery

Beyond the bundled [templates](templates.md), a server can show a gallery of ready-made apps that
someone else maintains: a CRM, a booking sheet, a stock list. The operator names the gallery's
address and the public key it is signed with. The server fetches the catalog, accepts it only if
the signature holds and it is not older than what it already has, and keeps it.

What this page describes is the catalog and what the server does with it, and the routes that
show it. Members can install gallery skills as editable copies.

## The official gallery

TaskTo's own apps and skills, in English and Brazilian Portuguese, are in
[taskto-ai/gallery](https://github.com/taskto-ai/gallery). Its address is
`https://gallery.taskto.ai/`.

No server uses it unless its operator turns it on. To do that, in **Server admin →
Network access**, edit the app gallery and fill in:

- the address, `https://gallery.taskto.ai/`;
- its two public keys, separated by a comma. Take them from below and compare them with the
  gallery repository's
  [`public-keys.txt`](https://github.com/taskto-ai/gallery/blob/main/public-keys.txt);
- the egress policy `public`, or leave it empty, which means the same.

**The public keys**, the one that signs now first:

```text
uRkLQ1lirZTOOzBmVHZ95Vq8BFZwGlwzmxogE5USu7c=
5ytCloDchoIX5/mcGkosNICc9LQ/ogfEHqlvNOy+JYo=
```

They are in two repositories on purpose, so that someone who can change
only the gallery's can't hand you a key of their own. If the two places differ, or one has no keys,
don't turn the gallery on. A server that already has it on trusts only the keys its operator typed in,
whatever either place says later. The two keys are meant to stay as they are: the gallery's own checks
refuse any change of its list, and either may sign. They are replaced only if a private
key was exposed or both were lost. This page then says so, and every operator has to put in the new ones.

The private keys are not kept offline. They are encrypted in the project's secret store, never on GitHub,
and the project's agents sign and renew the catalog on one machine. The gallery's README says
[what that protects against and what it doesn't](https://github.com/taskto-ai/gallery#what-protects-the-keys-and-what-doesnt).

Your password is asked again, and the server checks the catalog before it saves. Restart the server to
apply it. On the host, set `TASKTO_APP_GALLERY_URL` and `TASKTO_APP_GALLERY_KEY` instead
([install](install.md)).

To turn it off, choose **Turn the gallery off** in the same place and restart the server, or remove the
variables from the host. The server then makes no more requests to the gallery and lists none of its
entries. Apps and skills already installed stay and keep working, with no more updates.

Use the address and keys exactly as given. An installed app or skill is tied to the address and to the
one key that signed the catalog it came from. If the gallery starts signing with its second key, a
server that lists both keys goes on listing and installing entries, but the copies installed before
get no more updates. They keep working, and have to be installed again to get updates.

## Voting in a workspace

Under **Templates → App gallery**, select **Vote** to recommend an app in this workspace.
Select **Remove vote** to undo it, even after the catalog expires. The count includes your own vote and the most popular
apps appear first. Votes stay on this server, separate from other workspaces and galleries.
A different signing key starts a separate tally. Voting never installs an app.

On **Apps**, a visible gallery copy that you can edit checks for a verified update
on this server. An update link opens the builder, where **Preview gallery update**
shows the proposals. A missing or outdated comparison leaves the link hidden.

## What the operator configures

| Setting | Meaning |
|---|---|
| `app_gallery_url` | The `https` address of the directory that holds `catalog.json`, at most 2048 characters. Two spellings of the same address (a trailing slash, a `.` or `..` segment, capital letters in the host) are one gallery, and keep one rollback floor. Empty (the default) means no gallery. |
| `app_gallery_key` | One or two base64 Ed25519 public keys. Required with the URL. |
| `app_gallery_egress` | Where the fetch may go; `public` by default. |

The operator's startup settings (flag, environment or file) name a gallery, and so can the operator's
guarded change of these three settings ([below](#changing-the-gallery-from-the-screen)). No other route,
no member and no agent sets them, and the server has no built-in gallery. A URL without a key, a key
without a URL, an `http` URL and a key that is not 32 bytes of base64 stop the server at startup
([install](install.md)).

### Changing the gallery from the screen

The three settings are guarded server settings: the operator's own password (and second-step code)
is asked again, a host that sets one by flag, variable or file keeps it, and a policy that reaches
the host's private network needs the typed phrase (`app_gallery_egress`,
[install](install.md#server-settings-screen)). Before anything is saved, the server fetches the catalog
of the gallery being saved through the egress policy being saved, outside the write's transaction, and
checks it as in the next section, apps and skills included; nothing is stored. A catalog that
doesn't verify refuses the change (`server_setting_gallery_unverified`, with the reason: `fetch`,
`signature`, `expired`, `parse`, `app` or `rollback`) and the stored catalog and the gallery in use stay.
In the write the server checks again that the settings are those it checked, that the catalog hasn't
expired and that it isn't below the floor of the same gallery.

**The floor belongs to a gallery.** The stored catalog records the address it came from. A key rotation,
a new egress policy, and turning the gallery off and on again keep that floor (the catalog is never older
than the one stored, and never another at the same sequence), because they are the same gallery. Only a
change of the address may start lower, since it is a different gallery, and then the checked catalog's
sequence is its floor from the next start. A catalog stored before the server recorded addresses keeps
the floor for any address until the next refresh claims it.

**Nothing changes until a restart.** The gallery in use is built at start. The checked catalog's
sequence, hash and expiry are kept in a staging row with the settings; the stored catalog, apps and
skills are untouched, so the old gallery's apps keep being listed and installed. At the start, the
staged row counts only if its three settings are exactly those the server starts with (a host pin added in
between, or a later change, drops it) and it hasn't expired; then the first refresh fetches the new
gallery's catalog, which must not be older than the checked one, and replaces the stored state, apps and
skills together and removes the staging row. If it fails, the old catalog stays, with the old gallery's
floor. To turn the gallery off, clear the address, the keys and the policy in one change.

## Building an unsigned catalog

Keep the source in a separate, reviewed repository, as the official gallery does in
[taskto-ai/gallery](https://github.com/taskto-ai/gallery). Its README has the steps for making
the keys, signing and renewing, and its scripts can serve another gallery as an example.
Publish just the versioned files, catalog and signature on a static HTTPS host.
Change them together by switching the published directory atomically. Keep the URL
stable across renewals. No server points there by default.

Start from the [example repository](../internal/gallery/testdata/repository/manifest.json).
Use short release windows in production and renew before expiry. Give each language
a distinct stable id such as `checklist-en` and `checklist-pt-br`, with translated
metadata and content. Versions and updates follow that id. List every release file
in the manifest. App labels come from the templates. The manifest supplies the
skill labels. Keep the order and timestamps fixed for a byte-identical rebuild.

From this checkout, with the gallery's source in `../gallery` and the last published catalog saved
outside it, run the following commands. For the initial publication only, replace
`-previous last.json` with `-first`.

```sh
go build -o bin/taskto-gallery ./cmd/taskto-gallery
bin/taskto-gallery -dir ../gallery -previous last.json >../gallery/catalog.new &&
  mv ../gallery/catalog.new ../gallery/catalog.json
bin/taskto-gallery -dir ../gallery -previous last.json -check
```

In the catalog repository's CI, run the check against a trusted copy of the previous
release. It requires a larger sequence, checks the server formats and compares the
whole generated file, including every size and SHA-256. The server repository's Go
tests also rebuild the example, install both entries and rehearse renewal and key
rotation with temporary keys. With `TASKTO_GALLERY_SOURCE` naming a checkout of the official
gallery's repository, as in CI, they also install and use each of its entries and load the
[demo company](demo-company.md). Without it those tests are skipped. CI never needs the signing key. Recheck the release
offline, then sign the exact bytes using the instructions below. For a renewal,
advance the sequence and dates even when all entry versions stay the same.

## The catalog

```
<base>/catalog.json                 the index
<base>/catalog.json.sig             base64 Ed25519 signature over the exact bytes of catalog.json
<base>/apps/<id>-<version>.json     one template per app (the format of the bundled templates)
```

```json
{
  "format": 2,
  "sequence": 12,
  "published_at": "2026-12-01T00:00:00Z",
  "expires_at": "2027-03-01T00:00:00Z",
  "apps": [
    {
      "id": "crm", "version": 1, "name": "CRM", "description": "…",
      "recommended_space": "shared", "categories": ["sales"],
      "min_template_version": 1,
      "path": "apps/crm-1.json", "sha256": "<64 lowercase hex digits>", "size": 4096
    }
  ],
  "skills": [
    { "id": "sales-email", "version": 1, "title": "Sales email",
      "description": "Write a sales email", "categories": ["sales"],
      "path": "skills/sales-email-1.md", "sha256": "<64 lowercase hex digits>", "size": 128 }
  ]
}
```

Format 1 catalogs remain supported and contain apps only. Format 2 also requires a `skills`
array, with at most 200 entries. Each skill ID is a valid skill name (2–40 lowercase letters,
digits and hyphens, starting with a letter); the path is exactly `skills/<id>-<version>.md`.
Its file is Markdown without front matter, at most 32 KiB, and is checked against the signed
size and hash before the entire catalog is replaced. Titles, descriptions and instructions must
meet the same limits as a manually created skill.

Every field is required and an unknown field is refused. At most 200 apps; `catalog.json` is at
most 1 MiB, the signature 1 KiB and each app file 1 MiB. `path` is exactly `apps/<id>-<version>.json`.
Each app is listed once. `min_template_version` is the app file's `template_version`. It is `1`, or `2` for an
app with a [calculated field](api.md#calculated-fields) or one that states `definition_version` 6; a file that says
`1` and has either is refused. A server that doesn't know calculated fields reads `1` only, so it leaves such
an app out of its catalog and keeps every other app. If it has an earlier version of the app installed, that copy keeps
working and is offered no update until the server is upgraded, when the same catalog is looked at again.
`categories` are at most eight words of lowercase letters, digits and `-`.

### Updating a signed skill

Skill installs check the current catalog, expiry, configured URL, pinned signing key
and body digest. The server keeps a fingerprint of the URL and signing public key with
new installations. It never exposes the URL through the skill origin. See
[skill installation and updates](skills.md#installing-from-the-gallery).

## What the server checks, in order

1. It downloads the catalog and its signature through the egress policy. Redirects are not
   followed, and every request has a time limit.
2. It checks the signature over the raw bytes of `catalog.json` against each pinned key **before
   it parses anything**. No trusted key, or a signature that is not 64 bytes of base64: refused
   (`gallery_signature_invalid`).
3. It decodes the catalog strictly (`gallery_catalog_invalid`) and refuses one whose
   `expires_at` has passed (`gallery_expired`).
4. It refuses a catalog whose `sequence` is lower than the stored one, or equal to it with other
   content (`gallery_rollback`). The same catalog again only notes the time of the fetch,
   unless this server reads newer templates than when the catalog was stored (after an upgrade):
   then the apps it left out are looked at again.
5. It downloads each app, skipping apps whose `min_template_version` is above what this server
   reads. The file must be exactly `size` bytes with the pinned `sha256`, must pass the same strict
   check as a bundled template (including the definition check, which refuses URLs and code), and its
   `id`, `version`, `name`, `description` and `recommended_space` must equal the index's
   (`gallery_app_invalid`).
6. Only when every app verified does it replace the stored catalog, in one transaction that
   compares the sequence again. Any refusal leaves the previous catalog as it was.

A signed index pins every app file by hash, so an app file cannot change without a new signed
catalog, and a replayed older catalog or a catalog kept past its expiry is refused.

The server refreshes at start and every 24 hours. An operator can also refresh now, with one
request. Only one refresh runs at a time in the server process: a request made while another runs
is refused (`gallery_refresh_running`) and fetches nothing. A failed refresh is logged with its code,
changes nothing, and its code is kept until the next refresh that works.

## What members and operators see

`GET /api/workspaces/{workspace}/app-gallery` lists the stored apps to every member
([API](api.md#get-apiworkspacesworkspaceapp-gallery)). The catalog belongs to the server, not to a
workspace: every workspace lists the same apps, and a request reads what is stored and never
contacts the gallery. Each app comes as a summary like a bundled template's (name, description,
recommended space, whether it needs a board, the capture kinds and widgets it has) with its
categories and the kinds of outside service it will ask an admin to approve. The template itself,
its hash and its path are not part of the reply.

The status says how far to trust the list:

| Status | Meaning |
|---|---|
| `off` | The server has no gallery. |
| `ok` | A catalog is stored, has not expired, and the last refresh worked. |
| `stale` | Nothing is stored yet, or the stored catalog has expired, or the last refresh failed over a stored catalog. The stored apps are still listed. |
| `error` | The last refresh failed and nothing is stored. |

Only the operator also receives the code of the last failed refresh (`last_error`), which is one
of `gallery_unreachable`, `gallery_signature_invalid`, `gallery_catalog_invalid`,
`gallery_rollback`, `gallery_expired` and `gallery_app_invalid`. `POST
/api/workspaces/{workspace}/app-gallery/refresh` is the operator's alone and is recorded in the
[audit log](audit.md) as `app_gallery_refreshed` with the catalog's sequence, once for each refresh
that worked. If a stored app can no longer be read (a server upgrade changed the template format),
it is left out of the list and the others are shown.

## What a gallery can never do

It adds definitions only. It cannot carry code or URLs (the definition check refuses them), approvals,
records, secrets, or roles beyond what a bundled template can declare. Nothing from a catalog runs or
installs when it is fetched. Names and descriptions come from the catalog's maintainers and are shown
as plain text, never as Markdown.

## Signing, for maintainers

The signature is raw Ed25519 over the bytes of `catalog.json`, base64 encoded. With OpenSSL 3:

```sh
openssl genpkey -algorithm ed25519 -out gallery.key
openssl pkey -in gallery.key -pubout -outform DER | tail -c 32 | base64
openssl pkeyutl -sign -rawin -inkey gallery.key -in catalog.json | base64 -w0 > catalog.json.sig
```

The second command prints the public key the operators put in `app_gallery_key`. Keep `gallery.key`
offline. To change the key, have operators list the old and the new key, sign with the new one, then
have them drop the old one. The catalog keeps working through the change, but apps and skills
installed under the old key get no more updates, even while both keys are listed: each is tied to the
key that signed it. They have to be installed again.

## Local app review

A designer can open **Preview gallery submission** on an app and inspect a generic
entry form, including the catalog entry, template, installation guide and generated
images. The images are static diagrams of the sanitized form. TaskTo never captures
the working app or the desktop. It rebuilds basic controls from their types and required
flags and replaces the screens and behavior with one form and a save action. It never
imports an archive, original text, records, branding, addresses, binaries, files or credentials.

Choose **Confirm and submit for local review** to share that copy with server operators who
administer this workspace. The source stays private. Authors can see their own submissions
in **Templates → Gallery reviews**. Leaving the workspace removes their submissions.
One version per author and app can be pending at a time. After a decision, preview again
to submit a higher version under the same gallery ID.

Another operator checks the description, template, guide, empty data and absence of
connections and private details, then approves or refuses with a message. The author
receives an inbox notice. A sole operator needs a second operator to review their own work.

For approved copies, **Download for offline signing** gives an operator a ZIP. Inspect it
independently. Copy the exact file under `apps/` to the gallery, insert or replace its
`entry.json` object in the catalog’s apps list, advance the sequence and dates and follow
the signing procedure above. Keep the guide and previews as accompanying materials.
Approval alone cannot install an app. Only a successful refresh of the externally signed
catalog makes it available. The server never sends a submission off-site or holds the signing key.

Members can browse `GET /api/workspaces/{workspace}/skill-gallery` and install a copy with `POST /api/workspaces/{workspace}/skill-gallery/{id}/install`, selecting `user`, `space` (with `space_id`) or `workspace`. The usual skill permissions apply.

### Installing through the API

A writer can install a listed app with `POST /api/workspaces/{workspace}/spaces/{space}/app-gallery/{app}/install`.
It accepts the same name and board choices as a bundled template and creates an independent draft
with no records or integration approvals. The stored template is checked again before installation.
Apps stay visible when their catalog expires, and new installations require an unexpired catalog.
See [the template install API](api.md#post-apiworkspacesworkspacespacesspaceapp-templatestemplateinstall)
for board and role rules.

### Installing and adapting an app

Choose an app in the gallery on the templates page and select a writable space and, when needed, a writable board. Installation makes an independent draft with no records or approvals. Its origin appears in the app details. The builder offers to start a guided conversation to adapt the draft; it starts only when the person selects the action. The person reviews and publishes the result. The agent can use the knowledge base through its usual permissions.

Agents can also use `list_gallery_apps` and `install_gallery_app`. Both the web and agent installations check the catalog again, including its expiry.

## Previewing app changes

In the builder or app details, a designer can choose **Preview gallery update**. TaskTo
keeps the original verified template, its signed hash, catalog sequence and a digest of
the gallery address and signing key when it creates a gallery app. A new signer, even
at the same URL, requires a separate installation. Copies that recorded only an address
cannot prove continuity either. Install a new draft alongside the old app to compare
them manually. Keep the original app for its records and history. The base follows the app when it
moves. Duplicating the app starts an independent draft without this link. An older install
without a verified base cannot be compared safely, even if a gallery lists the same ID.

The preview compares the draft with the original template and the newer verified file.
For example, if you rename a heading and the author changes a field label, only the label
appears as a proposal. If you both change the heading differently, it appears as a conflict.
Changes already in the draft are skipped. The preview groups actions, integrations,
data sources, reminders and schedules by section for separate review. The dialog shows
the signed proposal without disclosing local connection details.
A changed integration contract needs its own approval before publishing. Changes to the
catalog description, default roles or suggested name stay outside the comparison.

Choose which version to keep for each conflict and protected change. Other proposals
start selected and can be skipped. **Confirm and update draft** saves the choices and
records the new gallery version, even when you keep every local change. Later updates
compare against that new signed version. If someone edits the draft or the catalog
changes, reopen the preview. If the choices leave a broken reference, adjust them and
try again. Review and publish separately. The live version, records and attachments
are unchanged by a draft update.

**Preview gallery submission** builds a separate generic form in memory. It keeps text,
number, date, time, boolean and choice field types and unconditional required flags.
The form has new field names, sample choices and a single save action. The preview shows
the template file and a short installation guide. Original screens, text, records, photos,
connections, approvals and roles stay out. If all fields are unsupported, there is no file.
Neither preview changes the app. [Local review](#local-app-review) requires separate confirmation.
