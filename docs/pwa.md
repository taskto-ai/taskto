# The installable app (PWA)

taskto.ai's web app can be added to a phone's Home Screen or a computer's apps, opens in a
window of its own, and starts offline. It stays a normal website: everything below is an
addition the browser may ignore, and the app works the same in a tab. How to set up a server
for it (HTTPS) and what people do is in [install.md](install.md#the-app-on-phones-and-computers).

## What is installed

- **The manifest** (`web/public/manifest.webmanifest`): a stable identity (`id`, `start_url`
  and `scope` all `/`), `display: standalone`, the theme and background colours, and icons:
  the mark in 192 and 512 pixels, a **maskable** 512 (a full-bleed background with the mark
  inside the safe circle, 80% of the width in diameter) and an SVG. `web/index.html`
  links it, the iOS touch icon, and `theme-color`. The colours and the icons' tile are the
  product's brand ([design.md](design.md#installed-app)). The icons are drawn from one tile by
  `web/scripts/make-icons.mjs` (the PNGs are committed, so a build needs no browser). The
  name is the same in every language. A server with [its own name or icon](#the-servers-own-name-and-icon) serves both in the manifest. The manifest also advertises two shortcuts and
  a share target on platforms that support them.
- **The service worker** (`web/pwa/sw.template.js`, built to `/sw.js`).
- **The page's side** (`web/src/pwa/`): registration and updates (`update.ts`, `UpdateBanner`),
  the install guidance (`install.ts`, `InstallPanel`), and the keyboard (`viewport.ts`).

## The service worker

The build (`web/pwa/plugin.ts`, a Vite plugin that runs last) lists the static files of the
build: the page, the manifest, the icons, and **every** script and stylesheet under `assets/`,
the lazy-loaded ones too (the apps renderer, the language files, and the Settings, workspace admin and server pages, which are one chunk opened on first use and so absent from the first page load). It writes the template to
`dist/sw.js` with that list and a version, a hash of the files' content. The noVNC files of the
agent browser's live view, a whiteboard's canvas and its fonts, source maps and the worker itself are left out. The fonts' `.woff2`
files (about 370 kB, [design.md](design.md#fonts)) are in the list, so the app is set in them offline.

- **Install:** puts every file of the list into one cache, `taskto-shell-<version>`. The files
  under `/assets/` may come from the browser's HTTP cache: their names carry a hash of their
  content, so an update downloads only the ones that changed. The page, the manifest and the icons
  keep their names between versions and are always downloaded past it, the page and the manifest as the build made them (`?built`, without
  [the server's own name](#the-servers-own-name-and-icon)). A page that names a script or stylesheet
  this version doesn't have, or a manifest of another app, such as a proxy's sign-in page answered
  with `200`, counts as a failure. These public files are the only ones asked for with the browser's cookies, which a
  proxy with a sign-in of its own in front of the server needs. If any fails, the install fails and nothing is kept: a worker
  that is installed has a *complete* app, so the app counts as ready for offline use only once
  the lazy-loaded renderer is there too.
- **Files:** a request for a file of the list, or any other under `/assets/`, is answered from
  the cache (this version's, then the previous one's), and goes to the network when it isn't
  there.
- **Page navigations:** *network first*. Online, the server answers, so a link to an app route
  (`/w/3/boards`, `/invite#…`) is always the server's page and the router keeps the route. Only
  when the network fails does the worker answer with the cached page, which the app's router
  then draws for that route. The manifest is network first too. The server's own routes (`/api`, `/mcp`, `/cli-mcp`, `/healthz`)
  are never answered by the worker, offline included, and neither is a published page (`/p/…`), since the
  cached page lacks the policy that keeps its frame in place ([publishing.md](publishing.md#file-snapshots)). The one exception is the server's public
  icon, under `/api/branding/icon/`, which is answered from the worker's copy when it has one.
- **Offline use of apps** ([offline.md](offline.md)) rests on this: the offline view and the apps
  renderer are lazy chunks, which the install fetches with the rest, so a downloaded app can be
  drawn with no network. The downloaded records are not in the worker's cache but in IndexedDB,
  one database per signed-in user, which the page writes and the worker never touches.
- **Private data.** The worker never serves or caches API responses, except the server's public
  name and icon, which it asks for without the login. The share target makes
  a separate, uncached GET to `/api/me` to identify the receiving login. Other origins and
  all other non-`GET` requests pass through untouched.
- **Activate:** keeps this version's cache and the one before it. A page of the previous
  version may still be open in another tab and load lazy chunks by their old names, which the
  server no longer has; they stay in the previous cache until the next update.

The server serves `sw.js` and the manifest with `Cache-Control: no-cache` and an ETag, like the
page, and the manifest as `application/manifest+json` (`internal/webui`); hashed assets stay
cached for a year. `sw.js` is registered with `updateViaCache: 'none'`.

## The server's own name and icon

The [name and icon an operator sets](api.md#get-apibranding) are also those of the installed app,
its notifications and the [emails](install.md#email). The app's identity never changes: `id`,
`start_url` and `scope` stay `/`, and so does the manifest's address, so nobody gets a second app.
Everything here is public and holds the name and the icon only. The macOS and Windows
[desktop app](desktop-app.md) keeps its own name.

- **The page and the manifest.** The server writes the name and the icon's addresses into the built
  `index.html` (the title, `application-name`, the favicon and the two tags Apple devices read,
  `apple-mobile-web-app-title` and `apple-touch-icon`) and into `manifest.webmanifest`
  (`internal/webui/brand.go`), escaped for HTML and JSON, with an ETag of the result. With the
  built-in name and icon, both are the build's own bytes. If the name can't be read, the page is the
  build's and the manifest answers `503`, so a passing fault never renames an installed app. With `?built`, both are
  always the build's own.
- **The icons.** The server draws 180, 192 and 512 pixels from the uploaded picture. The 180 one,
  for Apple devices, has white where the picture is transparent. A custom icon has no maskable
  version, so an Android launcher sets it inside its own shape. An icon saved before
  these sizes existed is drawn from its 128 pixels at the next start and gets a new address, since
  browsers keep the old one's pictures for a year. Upload it again for a sharp one.
- **The offline copy.** Each version's cache holds the build's own page and manifest, and all
  versions share one name and one set of icons, in a cache of their own (`taskto-brand`). The worker
  writes them into the page and the manifest when it answers offline, as the server does online. An
  update that was waiting while the name changed therefore starts with the current one. The page
  tells the worker each time it has read the name (`BRAND`). The worker then asks
  `GET /api/branding` itself, without the login, downloads all five sizes of a new icon, and only
  then switches to the new name and icon in one write. Until then the last complete set stays, and
  what an interrupted download left is removed.
- **A push.** Its title is the name and its picture the icon, asked for when the push arrives (at
  most 3 seconds, then the last ones the browser was told). The worker remembers that answer at once,
  so a later push never goes back to an older name. A push therefore follows a change or a reset even
  if the app wasn't opened since, and it renews the offline copy as well.

What an app that is already installed does after a change or a reset:

| What | When it changes |
|---|---|
| The page, its title and the sign-in screen | at the next load with a connection |
| The offline copy | after that load, or after a push |
| The title and picture of a push | at the next push |
| The name and icon on the Home Screen or in the app list, in Chrome and Edge | when the browser next checks the manifest. The browser decides when, and it may ask the person first or keep the old ones until then |
| The name and icon on an iPhone's or iPad's Home Screen, and in Safari's Dock apps | not by themselves: remove the app and add it again |

A browser that still has the service worker from before this feature shows the new name with a
connection, since that worker lets the page through. It answers the manifest from its own cache, so
the installed app's name, the offline copy and the pushes stay `taskto.ai` until the new
worker takes over: at the next page load, or when the person chooses **Reload**.

## Sharing to the installed app

On Android, sign in to the installed app and choose taskto.ai from the system share sheet.
Share a link or up to ten files (PNG, JPEG, GIF, WebP, AVIF or PDF, 15 MiB combined).
The new conversation opens with an empty message box. Review the attachments, remove any
you don't want and optionally add a message. **Send** saves the files in My files and starts
a new conversation, even when the last conversation was shared. The usual
[private attachment rules](chat-attachments.md) apply. If a send fails after uploading,
those files stay in My files. Leaving the page discards the draft.

The installed app handles the multipart navigation to `/share-target` locally. The worker
bounds the body before parsing, checks the current login and redirects to `/share` without
putting any shared data in the address. The worker rejects cross-site forms. Only the resulting standalone app window with that account
and session can take the files, once, over a message channel. The worker holds at most
three pending deliveries in memory for up to one minute. A restart of the worker can lose
them sooner. Sign in and share again if the handoff fails. Neither the worker nor the draft
stores incoming data in the browser's persistent storage.

The worker also checks each file's first bytes against its declared type (JPEG, PNG, GIF,
WebP, AVIF or PDF) and refuses the whole share on a mismatch, so a file's metadata alone
never admits it. If a retried Send finds its own earlier upload already saved (a lost
response), it takes the stored file as saved only when its size and bytes equal the draft's,
and otherwise stops with the error.

An installed app keeps its old worker until [the new one takes over](#updates), while the browser may have read
the new manifest already. Until then a share is posted to the server, not to the worker. The
server answers `POST /share-target` (`internal/webui`) without reading, parsing, logging or
storing the body, closes the connection, and redirects with `303` to `/share?unreceived=1`,
which tells the person the share was not received and to reload to update and share again.
The route is outside `/api`, so the CSRF guard of the API is unchanged, and every other
method of the path keeps the web app's usual answers. The files are still sent by the browser
over the connection, so a server behind a proxy should not log request bodies.

A link may come from the URL field or the end of Android's shared text. The worker accepts
HTTP and HTTPS links without embedded credentials and turns the link into a plain text
attachment. It never opens the link. When files are present, accompanying text is ignored.
Uploads use generated names so the original names and links stay out of request paths.

The **New conversation** and **Files & Docs** shortcuts open in the most recently used workspace
the account can still access, falling back to its first workspace. Where the browser supports
app badges, the active workspace's inbox count updates the icon. Reading the last item or
signing out clears it. Badging requests no permission and works independently of push.

## The first paint

The first launch of a new Home Screen install has nothing cached, and on a slow connection the
page used to stay white until every stylesheet had arrived: a build's `index.html` links about
eighteen of them, and a stylesheet link blocks painting. The page now paints by itself: it has
the ground colour (the `--color-bg` role's two values, kept equal by `src/theme.test.ts`) and a
spinner in `#root` in an inline `<style>`, and React replaces the spinner when it renders. The
build (`web/pwa/plugin.ts`, `deferStylesheets`) marks the stylesheet links `media="print"`, so they
no longer block, and marks each one as settled (`data-settled`, from its own `onload` and
`onerror`) as soon as it loads or fails, even before the script runs. `src/pwa/styles.ts` switches
them to `all` together, once every one is settled (or after 8 seconds), before the app's first
render. A stylesheet still downloading at the 8-second limit applies when it arrives, so the app
can paint unstyled until then; the limit stays, since waiting for every stylesheet would bring the
white screen back. The spinner stands still under `prefers-reduced-motion`. Neither the shell nor
the spinner has text to translate.

## Updates

A new version of the app installs in the background, then **waits**: the worker doesn't call
`skipWaiting()` by itself, and the page doesn't reload by itself. `UpdateBanner` says *taskto.ai
was updated. Reloading discards unsaved changes.* with **Reload** and **×** (Update later), in a small
toast at the top centre that stays until it is answered (`PinnedToast`). On a phone it is
just under the app bar, so the menu and the search stay free. It lies over the page and takes no
space from it, leaves the message box free, works over an open dialog, and hides while a
phone's keyboard is open. **Reload** sends the worker a `SKIP_WAITING` message. The button shows a small plane while the worker
takes over (`controllerchange`). Only the page that asked reloads. If the worker hasn't taken
over after 15 seconds, the buttons become available again. A late response won't reload the
page while someone is editing. **×** hides the prompt until the page is opened again. An open
installed app checks for a new version when it comes back to the foreground (at most every
half hour); the browser checks at each navigation too. Another open tab is never reloaded for
a tab that updated.

### A page that is already the new build

Navigations go to the network first, so a page opened or reloaded after an upgrade is the new build
already, while the browser still installs the worker that came with it. Asking that page to reload
would change nothing. So when a worker is waiting, the page first sends it `IS_BUILD` with the
scripts and stylesheets under `/assets/` that its own `index.html` named (read when the app starts,
before a lazy chunk adds its own), and the worker answers whether its precache has all of them:

- **All of them:** the page is that build. It sends `TAKE_OVER`, and the worker takes over with no
  prompt and no reload.
- **Not all, or no answer in 3 seconds** (a worker from before this check): the page prompts.

`TAKE_OVER` does nothing while any window of the app is at `/share`: the files of a share are in the
memory of the worker in charge ([Sharing](#sharing-to-the-installed-app)) and would be lost with it.
The new worker then waits for the next page load, which asks again. `/share?unreceived=1` has
nothing to collect and holds nothing back.

An older tab beside that page isn't reloaded, and its chunks stay in the previous cache. When the
worker in charge changes without the tab having asked, it sends the new one `IS_BUILD` too, and
prompts, or keeps its prompt, when the answer is no. **Reload** then only reloads. As
before, only one previous build is kept: a tab left open across two takeovers may no longer find a
chunk it hasn't loaded yet.

Registration happens after the page has loaded, in production builds, in a secure context
only. `vite dev` serves no worker.

### A tab left open across a server upgrade

A tab that stays open while the server is upgraded runs the old web app against the new server. The
server puts its version in an `X-Taskto-Version` header on every reply of the API's HTTP handlers
under `/api/` (`internal/server`, `versionHeader`; the same version `/healthz` reports), and the
page reads it from the replies it already makes (`send` in `web/src/api.ts` calls
`noteServerVersion`): there is no polling of its own. The WebSocket upgrade of the agent browser's
live view and the answer of a server that is shutting down carry none, and the page reads no
version from them.

The page compares the header with the version it was built for. The release images build the web
app with the same `VERSION` as the server (`ARG VERSION` in the Dockerfile's JavaScript stage,
read as `VITE_TASKTO_VERSION`), so a page from the precache that meets an already upgraded server
prompts at its first reply, and a rollback to the page's own release prompts nothing. A build with
no version (a development server, a plain `make build`) takes the first version it sees as its own.

A reply whose version differs shows the same **taskto.ai was updated** prompt as a
waiting worker. **Reload** asks a waiting worker to take over, as above, and otherwise
reloads the page, which the server answers with the new app. The new worker that arrives after that
reload finds [a page of its own build](#a-page-that-is-already-the-new-build) and doesn't prompt
a second time. **×** hides the prompt for that
release, whether the waiting worker or a reply raised it and whichever comes second, until a still
newer version is seen; a server that is back at the page's own version withdraws the prompt.

A reply with no version, or an empty one, changes nothing: a proxy's error page, say. Development
servers (`make dev-server`) all send `dev`, so a rebuilt local server is not told apart by the
header; in a production build with the worker on, a changed asset still raises the worker's prompt.

## Updates and the offline database

The page's IndexedDB schema is versioned, and an update that waits for the person means a page and
its database move together. A database that is newer than the page (another tab already updated)
is not opened for writing: the page says the app must be updated, and the queue of records made
offline is never rewritten by code that doesn't know its shape ([offline.md](offline.md#updates-and-the-schema)).

## Phones: layout and keyboard

- **Safe areas:** `viewport-fit=cover`, and the phone's bar, the sidebar, the page, the drawer, the composer and
  the setup and login screens pad by `env(safe-area-inset-*)`, so nothing is under the notch,
  the status bar or the home bar. On iOS the installed app's status bar is translucent over the
  phone's bar.
- **Touch targets:** where the pointer is coarse, every control is at least 44 × 44 CSS pixels
  (`--tt-touch`). The app is laid out down to a 360-pixel viewport.
- **Keyboard:** inputs are 16 px on phones (iOS zooms in on smaller ones). Chrome on Android
  resizes the page for the on-screen keyboard (`interactive-widget=resizes-content`). iOS Safari
  doesn't, so while its visual viewport is much shorter than the window (and not zoomed) the app
  is sized to it (`viewport.ts`, `html[data-keyboard]`), which keeps the composer above the
  keyboard and the phone's bar in view.
- **Focus:** a skip link to the page; the drawer takes focus when it opens, makes the page behind
  it inert, closes on Escape and gives focus back to its button; a page picked in it takes focus.
- **Pull to refresh** is off in the installed app (`overscroll-behavior`), so a stray pull can't
  reload a page with something typed.

## Notifications

Two parts, the second optional:

- **The inbox** (`web/src/notifications/`, the inbox in the sidebar and `/w/{workspace}/notifications`)
  lists what happened that a person may want to see: a card assigned to them, an action of an app
  that failed for good and waits for their retry. It works in every browser, push or not, and is
  what is true. The inbox's count is asked for when the app opens, when it comes back to the
  foreground, when something was read here, when a push reached the worker, and once a minute while
  it is shown.
- **Web Push** tells a device about a new notification when the app isn't open. It is
  feature-detected (`PushManager`, `Notification`, a worker and a secure context are all asked for,
  never the user agent), explicitly opted into, and never required. **Nothing is subscribed, asked
  or pushed until the person clicks "Turn on push on this device" in Settings → Notifications**;
  the browser's permission prompt comes from that click and from nowhere else. A browser that can't
  push, or whose person said no, is told so (with how to allow it, if it was blocked) and keeps the
  inbox. **On iOS push works only in the app installed on the Home Screen** (16.4 or later): in a
  tab the page says so and offers no switch.

A push is a prompt to look at the inbox. It is **not a delivery guarantee and not a way to sync**:
the push service carries it with a lifetime of an hour, and it can arrive late, twice or never; the
app learns what is new from the server, as always, and never from a push. A push that waited past
its lifetime, or for a notification that was read meanwhile, is not sent.

**What a push says.** The worker shows the [server's name](#the-servers-own-name-and-icon) (`taskto.ai` by default) with one line for the kind of notification, in
the person's language, and nothing else. The server sends only `{"id", "kind"}` (the
notification's own ID, and its kind: `card_assigned`, `card_comment`, `card_mention`, `card_due`, `card_overdue`, `app_effect_failed`, `app_reminder`, `integration_event`, `conversation_shared`, `conversation_held_parts`, `conversation_note`, `conversation_permission`, `conversation_question`, `conversation_browser`, `sign_in_found`, `conversation_finished` (sent as `conversation_failed` or `conversation_stopped` when that is how the turn ended), or `changed`), encrypted
to the browser (RFC 8291) and signed with the server's VAPID key (RFC 8292), both done with the
standard library (`internal/notifications/webpush.go`). No title, no name, no ID of a card or app.
The worker can't load the app's translations, so the page gives it the lines for each kind when push is
turned on and when the language changes; they are kept in a cache of their own
(`taskto-push-strings`), which an update of the app leaves alone and which holds no one's data.

**Access is checked when it is told, not when it was made.** A notification holds a kind and IDs.
What an inbox item says (a card's title, an app's name) is worked out when it is read, and the
payload's kind when it is pushed, from what the recipient may read **then**. A person who lost
access to the space, the card or the app is told only that "something changed", in the inbox and in
the push, with no names, no IDs and a link to the workspace's home.

**The click.** A click on a push opens `/notification/{id}` (the open app's window is focused and
sent there, without a reload, by a message the app checks; else a new window). A window that shows
the login is sent there too, and the address stays through signing in, so the click isn't lost (the
screens that hold a one-time token in their address, an invite, a password reset and the first
setup, ignore the message). The app reads that
notification as the signed-in person, marks it read and goes where it leads, an ordinary route
(`/w/1/boards/3:4:9`) whose page checks access again. Someone else's notification, or one that is
gone, is "not available". Signed out, the address is kept through the login. The server answers
`/notification/{id}` with the app, like any route (a page navigation, network first).

**When subscriptions end.**

- The person turns push off on that device (the server forgets it, the browser unsubscribes). If
  either fails, push stays on, as it was, Settings says why and the button tries again: it never
  says "off" while the server still knows this device. From before the server is asked, the flag
  says push is being turned off, so a tab closed in the middle leaves push shown off in the other
  tabs and never registered again at a start once the server has forgotten the device.
- They **sign out** of that browser: the web app removes the device first, and the server removes a
  subscription with the session it is bound to, so expiry, being signed out elsewhere and a
  password change end it as well. The next sign-in turns push on again only for the same person,
  and only if they had turned it on; a browser never hands its subscription to whoever signs in
  next (the app keeps a small flag of whose it is, and registers it again at start only for them).
  A session that expires ends its subscription even if nobody signs in: no push is sent to one
  after its session's expiry, and the server removes them every hour.
- The push service answers a push with `404` or `410`.
- They leave their last workspace. Leaving one of several ends that workspace's notifications
  (and the pushes queued for them) and no more. A person in no workspace can't register a device,
  and the app doesn't try when it opens.

### Email

Email is the third way to be told, after the inbox and push, and is **off for everyone** until a
person chooses, in Settings → Notifications, for each kind of notification and each workspace:
*email me soon after*, *include in a daily summary*, or neither. It needs a server that can send mail
and knows its own address ([install.md](install.md#email): `smtp_host` and `public_url`); without
them the choices can't be turned on, and every choice can still be turned off.

**A confirmed address.** The first time a person turns an email choice on (and again if their address
changes), a link is mailed to the address on their account. Nothing else is mailed to it until they
have opened the link while signed in: a typo in an address can't be sent notifications. The link
works once, expires after 24 hours, is limited to one every 5 minutes, and holds a random token that
the server stores only hashed and never logs. The settings show whether the address is confirmed,
waiting for the link, or not, and can send another link.

A mail says what a push says and no more: that a card was assigned to you, has a new comment, mentions
you, is due or is overdue, or that an app action needs you (the six kinds a person may choose email
for, each off until chosen), in the person's language, and a link back to the notification (`/notification/{id}`), which
the app opens only for the signed-in person and checks again. It never holds a title, a name, a
comment or the ID of a card or an app. The summary says only how many notifications are unread and
links to the inbox; it counts none the person may no longer read, and so does an instant mail:
access is checked when the mail is made, not when the notification was. A summary counts what came
after the kind was turned to it, and one notification in one summary only. At most 20 instant mails
go to a person in an hour (the rest are in the inbox); a notification that was read, or is older than
a day, is not mailed. The summary is sent at the hour (and in the time zone) the person chose, once a
day, by the [general scheduler](api.md#notification-email); each run schedules the next from the
person's own date, so daylight saving time doesn't move it (an hour the clocks skip is the first moment after the gap). Saving another choice leaves a waiting summary as it is. Leaving the workspace ends it.

**At most once.** A mail that arrives twice is worse than one that doesn't (the inbox has it either
way), so before a message is handed to the SMTP server the attempt is written to a ledger, under a
key for what it is (the notification, or the summary's occurrence). A key with a row is not sent
again, except when the server definitely refused it (a reply code, a refused connection or sign-in):
that is tried again, a few times, with growing waits. When the outcome is unknown (the server stopped
with the attempt written, or the connection was lost after the message was sent) it is counted as
sent and never repeated, so in that rare case a mail may be lost. The hourly limit counts the same
ledger, so concurrent sends can't pass it and deleting notifications doesn't reset it. Right before
the submission, the choice, the address, the person's membership and access to what it is about (and
for a summary, that it is still the person's current one) are checked again, so opting out or
losing access cancels a mail that is already on its way. Instant mails are sent by a worker of
their own, so a slow SMTP server never delays a push.

The server side is `internal/notifications` ([api.md](api.md#notifications)); what a self-hosted
server must reach is in [install.md](install.md#web-push-notifications).

## What the tests don't cover

The tests run in jsdom and in a desktop Chromium that emulates a phone's viewport and touch.
Only a real device shows: that iOS offers Add to Home Screen and opens the installed app
under a translucent status bar with the right insets; that Android's install prompt and
maskable icon look right, that the installed app appears in the system share sheet and
the launcher displays shortcuts and badges; that the keyboard handling (`viewport.ts`) keeps the composer and
the phone's bar in place on iOS; that the safe areas clear a notch in landscape; what a browser keeps of
IndexedDB after a restart or under storage pressure (the rest is in [offline.md](offline.md#what-the-tests-dont-cover)); that an update
installed while the app is in the background prompts when it returns; and that the app opens
offline after a phone's own restart.

The [server's own name and icon](#the-servers-own-name-and-icon) are tested in Chromium up to what
the page, the manifest, the worker and a delivered push say (`web/e2e/app/installed-branding.e2e.mjs`).
Only a real device shows when the operating system redraws the name and icon of an app that is
already installed, and what an iPhone, an iPad or a Mac puts on the Home Screen or in the Dock.

Push is tested without a push service of a browser's maker: the Go tests run a test push service
and decrypt what it receives as a browser would (including RFC 8291's own example), the web tests
fake the browser's push objects, and the worker's tests drive its `push` and `notificationclick`
handlers. Only a real device shows: that Chrome, Firefox and Safari accept the server's VAPID
identity and deliver, that an iPhone shows the notification of the installed app (and in what
language), that a click opens the right window, and what each push service does with a late or
repeated message.

## Device capabilities in apps

Personal apps can ask the phone for a few things (field types and their rules are in
[api.md](api.md#location-signature-and-barcode-fields)). Each is asked for **on a person's action, in the
foreground, once**, is feature-detected, and has a way round that is always on screen when the feature
isn't. Nothing runs in the background, and nothing here is needed to use an app.

| What | Feature used | When it can't be used | Offline |
|---|---|---|---|
| Location | `navigator.geolocation.getCurrentPosition`, once, on *Capture location* or when a form whose field says `capture: "submit"` is submitted. Never `watchPosition` (a test searches the source for it), never a background or periodic read. The accuracy and the device's time of the reading are kept. | Denied, unsupported, an insecure page, no fix, a timeout: each has its own message and the person **types the coordinates**, stored as entered by hand. A form that needs a location and can't get one isn't sent. | Works where the device has a fix (GPS needs no connection); the record is saved when the app can reach the server. |
| Signature | A canvas with pointer events and `touch-action: none` **on the pad only**, so the page scrolls everywhere else. Strokes are kept as fractions of the pad's size, so turning the device redraws them. | A **typed name** confirmed with a checkbox, for the keyboard, switch devices and screen readers. | Saving uploads a PNG to the server; offline, the picture is kept on the device with the record, like a photo, and sent with it ([offline.md](offline.md)). |
| Barcode and QR | The camera (`getUserMedia`) with the browser's own `BarcodeDetector` when it has one (it isn't in every browser), else zxing-wasm (which also takes over the same scan, on the same camera stream, when the browser's detector throws, or reads nothing for 4 seconds of frames) (MIT; it is ZXing-C++, Apache-2.0, compiled to WebAssembly) through the `barcode-detector` package (MIT), loaded the first time and served from the app's own assets, never from a CDN. Their licence notices are built into `/assets/THIRD_PARTY_NOTICES.txt`, beside the `.wasm` (see below). | **Typed entry**, always shown: a blocked, missing or insecure camera, or a decoder that can't load or can't run (it says it isn't supported, or fails every frame from the start, including a bundled decoder that fails three frames in a row after taking over): the camera is turned off and the field says why. | Scanning works offline: the decoder's `.wasm` (about 950 kB) is one of the precached files. |
| Dictation | The chat box's recorder (`getUserMedia`, 16 kHz WAV) and the workspace's transcription route ([dictation.md](dictation.md)), beside free-text fields. | Off, with the reason, where the workspace has dictation off or the microphone is blocked; **the keyboard's own dictation key** still works and is named in the note. | **Needs a connection**: the speech goes to the server. Offline, the button is disabled and says so. |

Browsers show their own prompt for the location, the camera and the microphone, and remember the answer
per site; what the app adds is the words for each refusal. The server's side checks every value again
(`internal/apps/capture.go`), whatever a client sent.

**Licences of what is shipped.** The decoder is the one third-party code the build adds for these fields:
`barcode-detector` (MIT), `zxing-wasm` (MIT) and ZXing-C++ (Apache-2.0), which the `.wasm` file is. Each licence
asks for its notice to go with copies of the code, so the build writes `assets/THIRD_PARTY_NOTICES.txt`
(`web/pwa/notices.ts`) from the installed packages' own `LICENSE` files and their versions, and the Apache-2.0 text kept
in `web/licenses/`, and the server serves it next to the decoder's `.wasm`. The service worker does not precache it.
The same package's QR writer draws the secret of [two-factor login](api.md#two-factor-login) in Settings (it is loaded
on that page, from the app's own files); its `.wasm` (about 670 kB) is covered by the same notice and, since turning
two-factor login on needs the server anyway, the service worker does not precache it.
The Word preview of the knowledge base ships `docx-preview` (Apache-2.0) and `jszip` (MIT, chosen from its MIT OR
GPL-3.0-or-later) in one chunk, `docx-preview-*.js`, fetched the first time a Word file is opened and not precached;
their notices (JSZip's MIT text with its copyright line, and docx-preview's copyright line under the Apache-2.0 text
above) are in the same file.
A test checks that every notice is in it in full.
