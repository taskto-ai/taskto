# Publishing a document to a link

A person who can write a space may publish a file or site to a link on the
server's own public address: a read-only page for anyone with the link, or for signed-in members of the workspace. The link can be updated or withdrawn at any time. This is the first thing taskto.ai
makes readable outside the workspace, so every rule below is checked on each read, not only when
the link is made.

This page describes what the server and the web app do today: publishing a document, through the
API ([docs/api.md](api.md#publishing)) or the web app ([The web app](#the-web-app)). Publishing an app's form is [Forms](#forms): the web app's dialog is in the app's publish panel and the form page is at `/p/<token>`.

## What is public

- **A snapshot, not the live document.** Publishing copies the document's text, as it is then,
  into the publication. The public page shows that copy. By default an edit to the document does not reach
  the page until someone writes to `POST …/publications/{id}/update`, which copies the text again
  under the same link. A draft, or a secret pasted into the document after publishing, is not
  public by itself, and a space admin removing the document's old versions cannot break a link.
- **The link lives while its document does, and never comes back.** Deleting the document, or
  moving it to another path, ends its link: the page answers as if it had never existed. (Owner's
  decision, 2026-11-29.) The link belongs to the document as it was at the path it was published
  from, so a new document written at that same path, or the same document moved back, does not
  bring it back, and an update of the link is refused the same way. To publish the new document,
  withdraw the old link and publish again.
- **Only the stored copy.** The public page is read from the `publications` and
  `publication_snapshots` tables (and the removal rows above) and nothing else: not the space's files or history, not another
  document, not the space's name, not who wrote it. Its reply is the kind, the title, the text, any selected files and
  when the copy was taken.
- Markdown text is limited to 1 MiB. The whole copy may contain up to 8 MiB.
- The title is the one given when publishing, or the document's file name.

## File snapshots

Open **Share → Publish to a link** on Markdown, HTML, PDF, PNG, JPEG, WebP, GIF or AVIF.
For a static site open its folder’s `index.html` and select **Show all supported files in the site folder**.
Select each additional file to share. All start unchecked. Every selected file is visible to the audience, including
files a script never uses. The ordinary list follows local image, script, page, stylesheet
and CSS references. Site mode also lists unlinked supported files, including WOFF2 fonts.
For an entry file at the root, the folder spans the space. A site folder should hold at most 65 files including the index.

The publication records those paths relative to the entry file. It reads only that folder
and its subfolders, excluding private attachments. Updates keep the selection, even if a later
edit adds references. A move or deletion of a selected file ends the link just like removing
the entry file. Withdraw and republish to change the selection.

HTML runs inside a sandboxed frame with an opaque origin, no referrer and a policy limited
to embedded resources. Local HTML links switch pages in the copy. This supports static pages
and classic scripts. The frame's own policy refuses images, styles, fonts and scripts from
elsewhere, `fetch` and form submissions. The page around it is served with
`Content-Security-Policy: frame-src data:`, so the browser refuses to show another site in the
frame, whether a script, a link or a refresh asks for it. The frame may still move to a `data:`
page, which keeps the same limits.

**This does not make a script harmless: it can still reach other servers.** These are the ways
we know of, and there may be more:

- **Prerender links.** In Chrome and Chromium, a script can add a `<link rel="prerender">`. The
  browser then requests that address, with any text the script put in it.
- **A refused move.** Chrome and Chromium may connect to the other site before they refuse to
  show it. No request is sent, but that server can see the visitor's IP address.
- **WebRTC.** A script can open a WebRTC connection, which sends packets to a server it
  chooses. That server sees the visitor's IP address, and the packets can carry data.
- **Name lookups.** A script can make the browser look up a name it chooses, and text can be
  part of that name. Whoever runs the domain can read it.

A script can read the whole copy and what a visitor types into the frame, so either can leave
this way. It can also keep the tab busy. It can't reach into the page around the frame.
Review scripts before publishing them. Module
dependency resolution is unavailable. PDFs render to a canvas and also have a download link.

## Optional updates and audience settings

Each document link starts with manual updates, no indexing and no exception to a password
challenge. Existing links keep those defaults. The publisher or a workspace admin who
can write the space can change the settings under **Share → Publish to a link**.

- **Update automatically** permits later edits by any writer to reach the whole audience.
  A worker checks at startup and every 30 seconds. It skips unchanged repositories and
  checks the publisher’s current write access, the public links switch, removal log and
  publication revision before saving. A failed update leaves the previous copy intact.
  Public requests never consult the repository. An ordinary update or an audience change
  takes precedence over a background refresh that started earlier.
- **Allow search engines to index this public page** removes the default robots restriction
  only for a live public document. Making it private again cannot recall a cached copy.
- **Let signed-in workspace members skip the password** accepts a live member session.
  Guests still need the password. A bearer token never counts as a member session.
  Switching away from that audience clears its exception.

## Who may publish, and what an admin controls

- Publishing, updating and withdrawing need **write access to the space** (`access.Checker`), and
  are checked again inside the transaction that makes the change, so a person demoted a moment
  before is refused.
- **Any writer of the space may withdraw a link; only the person who published it, or a workspace
  admin, may update it** (`403 publication_not_publisher`, checked in the update's own transaction,
  and nothing changes). A link is public text under the space's name, so the space's writers can end
  it, but replacing what the publisher chose to show is the publisher's (or an admin's) to do.
- Each workspace has a switch, **public links**, `off` by default, that an admin sets with
  `PATCH /api/workspaces/{workspace}` (`{"public_links": "on"}`). While it is `off`, public links cannot be published or updated and existing public links answer as if they did not exist; turning it back on brings them back. Workspace links can still be created, updated and read. The server also needs its public address (`-public-url`):
  without it no link can be made.
- Private spaces can publish too (a workspace link grants every signed-in member of the workspace access to its snapshot): the person who owns the space writes it. Workspace admins see
  and withdraw the links of **shared** spaces only; the links of someone's private space are that
  person's to withdraw. An admin can pause public links by turning off the workspace switch.
  A private-space workspace link needs to be withdrawn by its publisher.

## The link

The link is `<public-url>/p/<token>`. The token is 32 random bytes, base64url, made by the server.
It is stored **only as a keyed hash** (an HMAC with the server's own key) so the database alone
cannot give a link back; a copy is also kept sealed with the server's key so that the person who
published it, or an admin, can copy the link again. The token is never in a list, an audit event
or a log. Workspace and password links use a separate hash domain. Changing modes keeps the URL and
updates its stored hash when switching to or from public access.

## Every read checks again

A public read is one database transaction that finds the publication by the token's hash and
answers only when all of these hold:

1. It has not been withdrawn.
2. Its space still exists with the generation it had when published (a space that later gets the
   same id is another space) and is not archived.
3. For a public or password link, the workspace's switch is `on`. For a workspace link, the reader has a current browser session and workspace membership.
4. The person who published it is still an enabled member of the workspace who can read the
   space.
5. The document has not been removed from the path it was published from since the copy was
   taken. Every delete and every move of a file (a rename, a move into a folder, a move of a
   folder that holds it) goes through `internal/knowledge`, which in the same operation, before
   the commit, writes a row `(id, space_id, space_generation, path)` to `document_removals`
   (migration 0080; `id` is `AUTOINCREMENT`, so it only goes up and is never given twice, and the
   rows follow their space, `ON DELETE CASCADE`). A publication keeps `removal_seq` with its copy,
   the highest `id` at the moment before the document was read; a read, in the same database
   snapshot as every other check, refuses the link when a row of its space, generation and path
   has a higher `id`. Nothing reads git history or a commit's date, which a commit made outside
   the server can set to anything, and a read does no work that grows with the history. If the row
   can't be written the delete or move fails and nothing is committed; if the commit then fails,
   the row stays, and the link ends although the document stayed (it fails closed). Removing the
   old versions of a document rewrites history but removes no current path, so it writes no row
   and doesn't end the link. A removal in another space, at another path, or in an older
   generation of the same space id never counts.

In every other case, and for a token that was never made, is malformed or was withdrawn, the
answer is the same `404 publication_not_found`. A valid workspace link instead answers `401 publication_login_required` to a logged-out reader, a nonmember, or a bearer-token caller.

## Withdrawing

Withdrawing a link (`DELETE …/publications/{id}`, or an admin's `DELETE
/api/workspaces/{workspace}/publications/{id}`) sets `revoked_at`, deletes the snapshot and the
sealed link and keeps the row, so the audit log can still point at it. In a shared space under a
[legal hold](data-retention.md#legal-holds) the snapshot is kept, read by nothing, until the last
hold on the space is released, and the release removes it. It takes effect at the
next read. Seeing the link again (`GET …/publications/{id}`) is for the person who published it or a
workspace admin, and is decided in the same read snapshot that opens the sealed copy, so a person
demoted a moment before does not get it. A document can have one live link at a time; withdrawing it and publishing again makes
a new, different token. A space that is archived cannot be written, so its links are withdrawn by
an admin; they answer `404` while it is archived anyway.

## What a response carries

By default the public reply has `Cache-Control: no-store`, `X-Robots-Tag: noindex, nofollow` and
`Referrer-Policy: no-referrer`, and never sets a cookie on a read. Workspace links use the browser session; bearer tokens are not accepted. The page at `/p/<token>` that the web app serves
has the last two headers too, so a link inside a published document cannot carry the token to
another site in a `Referer`. That page, with or without a slash at the end and on a
[custom domain](#custom-domains) too, also has `Content-Security-Policy: frame-src data:`
([File snapshots](#file-snapshots)); the rest of the web app does not. Each client address may read 120 times a minute, unknown tokens
included, and each token (by its keyed hash, whoever asks) 120 times a minute
(`429 publication_rate_limited`, with `Retry-After`). A read also counts a view in a separate
write that may fail without failing the read.

**The view counter is the one write a public `GET` may make.** After a successful read, one
`UPDATE` increments `views` and sets `last_opened_at`. The counter records no visitor identity
or history. A password prompt or a refused read counts nothing. Views from before the upgrade
have no recorded time.

## Audit

`publication_created`, `publication_updated` and `publication_revoked` are recorded in the same
transaction as the change, with the publication as target and `kind`, `access` and `space_id` as
details: never the title, the document's name or the token. Turning the switch on or off is a
`workspace_updated` event whose `fields` include `public_links` and whose `enabled` says which
way; setting the forms' daily cap is one too, with `public_form_daily_cap` in `fields` and the number as `cap`. See [docs/audit.md](audit.md).

## Published

Choose **Files & Docs → More actions → Published** to see the documents, sites and app forms
in spaces you can read. The list shows type, audience, publisher, views and status.
The publisher and workspace admins also see the last successful opening, if recorded.
**Manage** opens the existing publication by ID. A writer can withdraw it. Access changes
and copying the link still require the publisher or an admin with write access and,
for a form, permission to publish the app.

The conversation menu creates a new chat with an unsent question about linking,
access, a domain or withdrawal. The agent can explain the steps. A person with
the right permissions makes the change in **Manage**. The draft includes the
publication and space IDs. You review and send it yourself. It contains no link, source text or password. To start a new site directly
from the library, choose **Publish folder as site** on a folder containing `index.html`.

## The web app

- Writers open **Share → Publish to a link** on a supported file. The publisher and workspace
  admins who can write the space see the link, its audience and the time the copy was taken.
  Changing the audience keeps that time. The dialog checks on opening and after each action
  whether the saved document differs from the copy. A warning means **Update to the current text**
  will share the saved text with the link’s audience. Restoring the original text clears the
  warning on the next check. Unsaved changes stay in the editor.
- Only the authorized detail request compares the current document’s file version with
  `publication_snapshots.source_version`. It reads metadata outside the database transaction,
  then checks permission, publication and removal status again before returning the link and
  comparison. An unavailable comparison leaves the link manageable. Other writers can see who
  published the document and withdraw it. If the document moved or was deleted, the dialog
  offers only **Withdraw**, even if another file now occupies the path.
- **Publish a form** is in an app's publish panel, for someone who may publish the app and write its space, once the app has a live release. It lists the screens the server says can be a form (the others with their reason), and for each one the title, who may fill it in (workspace members is the default; the dialog always sends the choice) and **Publish**, then the link to copy and **Withdraw** (after a question).
- **The form page** at `/p/<token>` shows the title and the form drawn by the app's own renderer from what the public read returned, and nothing else is requested but the read, the password unlock and the submission. One press sends one request; a thank-you shows only after a `201`. A lost reply says the answer may have been sent and keeps the text. A refusal keeps the text and says why; a locked link asks for the password or the workspace login and the text is back after it, never sent by itself. A withdrawn link shows the unavailable page. The hidden trap input is outside the renderer, never focusable and not named like a website or address field.
- **Workspace admin → General → Public links** is the workspace switch, for admins. It shows what the
  server holds and is read again after every change, a refused one included.
- **Workspace admin → Shared spaces → a shared space → Published pages** lists the space’s
  documents and forms with their audience, publisher, view count and last recorded opening.
  It marks links ended by removal and public or password links paused by the workspace switch.
  Admins can withdraw a link here. This list excludes private spaces and leaves the last open
  time off forms whose app the admin cannot view.
- **The public page** is at `/p/<token>`, outside the app's shell and its sign-in: `main.tsx`
  draws it before the app starts, so it uses the browser session and unlock cookie without an account header (`credentials: 'same-origin'`), and it asks the server on every load
  (`cache: 'no-store'`), again when the browser restores it from its back-forward cache. A link
  that was withdrawn, ended or never existed shows one "This page isn't available" screen, as the
  server's `404` says. The text is drawn by the app's one Markdown renderer, which never makes
  HTML; a link to another document is plain text, a link to another site opens with
  `rel="noopener noreferrer"`. It adapts to a phone's width and shows "Published with taskto.ai"
  at the bottom. The page has one title: when the document starts with a heading (`splitLeadingHeading`,
  `web/src/publish/leadingHeading.ts`), that heading is the page's `h1`, drawn once with its formatting, and the
  header adds only the date and the headings after it are drawn from `h2` down, never as a second title; otherwise the publication's title is the `h1` and the whole text follows it. The
  browser tab always carries the publication's title. A locked link's page says only "This page is protected", because
  the `401` before the password carries a code and nothing else, with a field labelled "Password" (the 8–128
  rule is the publisher's, not the visitor's) and the Unlock button under it.

When creating a link, send `access: "team"` for workspace members or `access: "public"` for anyone with the link. Omitting `access` preserves the public default. The web app offers both choices; a reader who needs to sign in can open sign-in and then retry the link.

## Access modes

A publisher may choose public, password, or workspace access. Public and password links require
the workspace's public-links switch. Workspace links require a current member session and continue
to work when the switch is off. Paused public and password links remain listed.

A password is 8–128 characters and is stored as an Argon2id hash. A visitor submits it to the
unlock endpoint and receives a secure, HTTP-only, same-site cookie valid for 12 hours. Changing
the password or access mode invalidates earlier unlocks. Wrong attempts are limited per link and
client address. Requests over the limit receive `429` before password hashing. Publication
passwords have their own hashing concurrency limit, separate from account logins. The publisher or an admin with write access can change the mode and rotate the
password; the audit event records the mode and whether the password changed, never its value.

## Forms

A person who may write a space and publish an app (the app's `publisher` role, or any role set that gives the publish capability) may publish one screen of it as a form: anyone with the link, the password or a workspace login fills it in, and each submission becomes a record of the app. The publisher chooses the access mode as for a document. Visitors never see a record, not even the one they just sent.

- **Live, not a snapshot.** The link points at the app's live release and one named screen (`subject` is `<app id>:<screen>`, fixed when it is published and never taken from a visitor). A republish moves the form with it. When the release no longer has the screen, the screen is no longer a valid form, the app is offline or deleted, or the publisher no longer holds the app's publish capability, the link answers `404`. An app's number is never given to another app (`app_ids`), so a link whose app was deleted, or moved out of the space and then deleted with its owner's space, answers `404` for good and never reaches a later app.
- **What a form may be** (`apps.PublicForm`, the one place the rules are, used when publishing, reading and submitting): a screen that doesn't show a record, made of layout, text and inputs bound to plain fields (text, number, date, choice, yes/no), with exactly one button that runs an `insert` action with no effects and no navigation to another screen, at least one input, every part of the screen reachable from its root (so each can be seen, and none is left over for the renderer to refuse) and no input inside the button (so editing an input never sends the form), no pop-up (`Modal`, which a keyboard can't open to its button) and no binding that reads records, and every field of the app that is required (or required under a rule, whose condition may hold) is one of its inputs, since a form that can't set one could never be accepted. A screen that doesn't fit is refused when publishing (`publication_form_not_eligible`), and the link ends if a release makes it stop fitting.
- **What is public.** The screen's components and the fields they set (name, type, whether required, limits and options), the publisher's title, and nothing else: no record, no other field of the app, no roles, no rule, no space or app name. A calculated field the screen shows comes with its calculation, and is accepted only if everything it reads is an input of the form; one the screen neither shows nor needs for another is never named. A value sent for it is ignored.
- **A submission** is one write transaction that re-checks the link as a read does and the publisher's publish capability on the app, then inserts the record through the attributed system writer: no user is its author, its history shows `actor_publication` and the record's author reads "Submitted through the link" with the publisher's title. Only the form's fields are accepted (another field, or a key that isn't `values`, `revision` or `website`, is refused), and each answer is read as an action's context is (text trimmed, a blank answer is no answer, a number may come as text) before the app's own rules (`Collection.Fits`: types, required, lengths) and limits (rows, size) apply, so a blank answer to a required field is refused and a submission with no answer at all is refused too. The hidden `website` input is a honeypot: a filled one answers `201` and stores nothing, but only after the link's checks (the link, the publisher's access, the visitor's password or login, the form), so it never turns a refusal into a success: a dead link is still `404` and a locked one still `401`. The order is: the link and its audience, then the honeypot, then the form's revision, then the daily count, then the answers. So a filled honeypot on a live link is `201` even when the form has changed or the day's limit is reached. The visitor's browser session is read inside the same transaction as the insert. The reply is `201 {}`.
- **Limits.** 10 submissions per client address per 10 minutes, 120 a minute per link, 64 KiB a body, and a daily cap of records per link per 24 hours: 500 unless a workspace admin sets another whole number from 1 to 10000 (`public_form_daily_cap`, `PATCH /api/workspaces/{workspace}`, Workspace admin → General; a `workspace_updated` event with `fields` including `public_form_daily_cap` and the new number as `cap`). It is read and counted in the submission's own transaction, so a lowered cap applies to the next submission, two submissions for the last place give one record and one `429`, and the workspace of the link is the one whose cap counts. The count is of the records this link made in the last 24 hours (a rolling window, not a calendar day), so another link, even to the same app, has places of its own. A refused submission writes no record, no notification and no audit event.
- **The publisher is told.** A stored submission adds a `publication_form` notification to the publisher's inbox, in the same transaction as the record (no record, no notification, and the other way round). At most one for each link in each UTC hour, so outsiders can't fill the inbox: a publisher who already read the notice, or whose inbox was trimmed, hears nothing more until the next hour (the hours are kept apart from the inbox and for two days, so neither trimming it nor a clock set back by a few hours allows a second notice), and the inbox is the place to look for the records. It holds no answer, field name or count: only the link and the app, and it is read again when shown from what the publisher may see then (their own live link, the space as it was, the app still viewable; otherwise it reads `changed`). The notice is about a submission that was stored, so it needs only that the link is still live and its publisher still may view the app: it doesn't wait for public links to be on or for the form to still be valid. A push carries the notification's number and kind only (a fixed text, so a withdrawn link's push names nothing), is queued in the same transaction as the record, and the notice can't be emailed.
- **Audit.** Publishing and withdrawing a form are `publication_created` and `publication_revoked` events with `kind` `app_form`. Submissions are records with history, not audit events.
- **Who sees which forms.** Someone who can't view an app doesn't see its forms: the space's list leaves them out, the admins' list shows them redacted (no title, screen or token hint) so they can still be withdrawn, creating one for an app the caller can't view answers `404` like an app that isn't there, and reading the link or changing its audience needs the app's `publish` capability now, not only having made the link. Withdrawing needs only write access to the space, so a link can always be shut. `GET .../apps/{app}/public-forms` tells someone who may view the app which screens can be forms and, for the others, a code for why not.
- **A submission belongs to the form it was shown.** The form carries the number of the release it comes from and a submission must send the same one, else `409 publication_form_changed` and nothing is stored (checked after the honeypot and before the daily count); the page reads the form again, keeps the visitor's answers in memory (never sent by itself) and asks for a new press.
- **Updating.** A form has no snapshot to take again; a form link can't be updated, only withdrawn.

## Custom domains

For a public document, open **Custom domain**, enter a subdomain and select **Show DNS
instructions**. Create the CNAME on the subdomain itself, pointing to the server's
public host, and the publication-specific TXT record on `_taskto.<subdomain>`, for example
`_taskto.proposal.example.com`, with the value shown there. The TXT record can't go on the
subdomain itself, since a name with a CNAME can have no other record. Keep both in DNS.
Ask the operator to route the exact host over HTTPS, then use **Verify and connect**. Only a publisher or workspace admin with current space write access can
connect, replace or disconnect the domain. A domain can have one binding. Changing to
a restricted audience or withdrawing the publication disconnects it.

The application checks the TXT record with its DNS resolver, outside the write transaction.
The proof binds this instance, publication ID and hostname. The server rechecks permissions,
revision and the workspace switch after DNS answers. Successful verification lasts 24 hours.
An hourly job renews proofs in their last 12 hours. Expired bindings fail closed and require
manual verification. Disconnect to stop routing immediately. If the publication changes
during verification, review its settings and retry.

Static assets have their own limit of 7,680 requests per client address per minute.
The server checks the domain and publication on each request. Only a GET of the
published content counts as a view.

### HTTPS proxy

The operator manages certificates and DNS. Configure an HTTPS public address for taskto.ai,
trust only the proxy's address with `-trusted-proxies`, and give each verified hostname its
own HTTPS virtual host. For example, with Caddy on the same host as the server:

```caddyfile
proposal.example.com {
    reverse_proxy 127.0.0.1:8080 {
        header_up Host proposal.example.com
        header_up X-Forwarded-Proto https
        header_up X-Taskto-Publication 1
        header_up -Cookie
        header_up -Authorization
    }
}
```

Use the publication marker on **every path** of that virtual host. Strip any client-supplied
marker on the normal application host. Reject unknown hosts at the proxy. Do not proxy a
custom hostname to the ordinary app without the marker. Forward a single HTTPS scheme from
the TLS terminator. The gateway ignores sessions, checks the host binding, and serves only
the public page, its snapshot read and the bundled web assets. The root redirects to
`/p/site`. Neither this address nor its response contains the original sharing token.
The public read shares the token's rate limit and view count.

## Conversation snapshots

A workspace admin can open **Share** on a conversation they own, select **Review
snapshot** and read exactly what a visitor would see. **Publish snapshot** makes
a link for anyone, including people without an account. The workspace's **Allow
public links** switch controls these links too. The owner manages each link in
that conversation. Other admins cannot browse those conversations or get their links.

The page contains the owner's typed requests and the text of completed assistant
replies following them. It renders plain text, so markup, images, links and mentions
stay inert. It omits the title, author metadata, copied history, guest requests,
automated inputs, notes, reasoning, intermediate steps, tool calls and results,
permission prompts and failed or incomplete answers. A guest or automated input
also excludes following replies until the next owner request. Attached files
and private transcripts block publication. **Review the words themselves** before
sharing. A request can contain sensitive information and a reply can quote it. When the
agent read, or may have read, the owner's private space in that conversation, the dialog says so
above the preview. It publishes only what the owner was warned of: if the agent reads more there meanwhile, the
server refuses and the dialog shows the new warning first.

New messages stay out of the snapshot until the owner reviews it again and
chooses **Update snapshot**. A changed preview needs fresh confirmation. The
server checks the current admin role and ownership in the transaction that
saves the text and audit event. It keeps a keyed token hash and a sealed token
so the owner can copy the link again.

Each anonymous read checks the public links switch, the publisher's enabled
admin membership and the original conversation identity. The public page and API
send no-store, no-referrer and noindex headers. The API applies the same per-client
and per-token limits as public documents. **Withdraw** removes the text and token
in one transaction and the next read returns the same 404 as an unknown link.
Re-publishing makes a fresh link. Withdrawal cannot erase copies visitors already saved.
