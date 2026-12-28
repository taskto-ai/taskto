# Releasing

A release is a GitHub Release named `vMAJOR.MINOR.PATCH` with its images published for
its tag (the three an instance runs, and the managed sign-in broker's). Servers that follow the release channel update themselves to the newest one
([Automatic updates](install.md#automatic-updates)), so cutting a release is how a change
reaches them. This page is for the person who cuts it.

## Cut one

In GitHub, **Actions → Release → Run workflow**, on `main`, with the version, the
**changelog** (the approved text of what's new, for people: required, see
[The changelog](#the-changelog)), the **notes** for server operators if any, and
**manual_upgrade** ticked when the release needs a person (below). The
workflow (`.github/workflows/release.yml`, the workflow's own `GITHUB_TOKEN` only, on a
GitHub-hosted runner, the inputs reaching shell commands only as environment variables):

1. checks the version, the whole input and not just its first line, is `vMAJOR.MINOR.PATCH`
   (the one grammar the updater uses: no leading zeros, no suffix, at most 100 characters)
   and newer than the last release, that its tag doesn't exist, that the changelog isn't
   blank, and that neither the changelog nor the notes has a `manual-upgrade:` line;
2. checks CI passed on `main`'s head, and stops if it didn't, or hasn't finished;
   a run for a commit that is no longer `main`'s head cancels itself (the `superseded` job of
   CI, which compares its commit with `main`'s head, never by the order the runs arrive in), so
   after a burst of merges the newest commit gets a full run and most of the commits in between
   have no successful run. It isn't a guarantee for the others: a run reads `main`'s head once,
   when it starts, so an older run that read its own commit as the head before the next merge
   can still finish and pass, and a release takes the newest commit whose CI passed, which is
   `main`'s head when its run has passed. The run of `main`'s head never cancels itself, so the
   commit a release is cut from always has one; run the release again if `main` moved while it
   waited.
   A green CI run says nothing about images: the Images workflow runs on its own, and for a
   release it is started after the tag exists (step 5), so the release channel's updater waits
   until the version's images are published;
3. tags that very commit through the API's create-a-reference call (`POST
   /repos/{owner}/{repo}/git/refs` with `ref=refs/tags/<version>`, for an annotated tag object
   made first at the checked commit, whose message ends with the digest of the approved
   highlights: see [the changelog](#the-changelog)), which
   GitHub answers with an error when the reference exists, whoever made it and at whatever
   commit, even in the moment between the checks and this call: so a tag is never moved, nor
   taken over (a `git push` of a tag that exists at the same commit would succeed, which is
   why the push isn't used). The job has `contents: write` for this and the release, and
   `actions: write` to start the images, and no other permission;
4. creates the GitHub Release for that tag (`--verify-tag`) with its body
   (`.github/scripts/release-body.sh`), in this order: the line `manual-upgrade: true` when
   **manual_upgrade** is ticked, so the marker is in the release from the moment it is
   published and no server can see it without; the changelog under **What's new**; the notes
   under **For server operators**; and, for an ordinary release, the generated list of pull
   requests, folded under **Pull requests in this release** and grouped by their titles'
   prefixes: `feat:` under **Features**, `fix:` under **Fixes**, everything else under
   **Other** (`.github/scripts/release-notes.sh`, since GitHub's own grouping goes by labels
   only), so a pull request's title is what the list says of it (a **manual_upgrade** release
   has no generated list);
5. starts the Images workflow on the tag, which publishes `ghcr.io/<owner>/taskto`,
   `taskto-cli-worker`, `taskto-backup`, `taskto-oauth-broker` and `taskto-terminal` with the tag (`.github/workflows/images.yml`),
   each labelled with the commit it was built from.

Servers don't take the release before step 5 has finished: a release whose images aren't
there yet doesn't count, and they look again the next night. Everything a server installs is
taken from that one commit, and it refuses images that aren't labelled with it. Git's own
reference creation stops a second tag of the same name, and the Images workflow skips an
image the registry already has, so a rerun doesn't push it again. That second check isn't
atomic: two Images runs for one tag that overlap could both push, so don't start Images by
hand for a tag whose run is still going. A mistake is fixed with the next version, never by
moving a tag.

The first time, set each of the five packages (`taskto`, `taskto-cli-worker`, `taskto-backup`, `taskto-oauth-broker` and `taskto-terminal`) to public in its settings
([install.md](install.md#prebuilt-images)): a server pulls them without a login.

## Review the default prices

The price screen and the cost estimate ship default prices of common models
(`internal/usageprices/defaults.json`, [architecture](architecture.md#estimated-model-cost)). The server
never fetches a price, so they are only as current as the day the file records in `checked`. Before
each release, a person:

1. opens the price page of each provider named under `sources` in the file (the pages of Anthropic,
   OpenAI and xAI today) and compares every model's input, output, cache read and cache write price;
2. corrects what changed, adds the models the CLIs now use by default, and removes the ones the provider
   retired, listing only a price the provider's own page shows (never a guess); `cache_write` is the
   5-minute cache-write price (not the 1-hour one), and every price is the standard tier, not the
   long-context one;
3. sets `checked` to that day, and runs `go test ./internal/usageprices`, which validates the file.

A model a CLI reports under another name than the file lists is simply unpriced until it is added; the
estimate says so and never counts it as free.

## The node's assets

The Release workflow's second job, `node-assets`, runs after the release exists, in the GitHub
environment `node-release`, and uploads to that release what a paired computer needs
([paired-computers-user-mode.md](paired-computers-user-mode.md#updates)):

- `taskto-node_<version>_<os>_<arch>.tar.gz` for `linux` and `darwin`, and `.zip` for `windows`
  (which also holds `taskto-node.exe`), for exactly five targets: `linux/amd64`, `linux/arm64`,
  `darwin/arm64`, `windows/amd64` and `windows/arm64`. There is no `darwin/amd64` build. Each is
  built without cgo and with `-trimpath`, with the version in the program, by
  `.github/scripts/node-release.sh` (its tests set `NODE_RELEASE_PACKAGE` to a stub program, so
  a dry run does not compile the whole server again with the release's flags); the `darwin/arm64` program is built and signed ad hoc with the
  hardened runtime on a macOS runner by the workflow's `node-darwin` job
  (`.github/scripts/node-darwin-build.sh`, also run by CI macOS as a dry run), and `node-release.sh`
  refuses to pack that target from any other program: the signing job outputs the SHA-256 of the
  program it verified, `node-assets` passes it as `NODE_RELEASE_DARWIN_SHA256`, and
  `go run ./.github/scripts/nodepack verify-darwin` (`internal/darwinsign`, which reads the signature
  itself, so the Linux runner needs no `codesign`) refuses a file whose digest differs, that is not a
  Mach-O program for Apple silicon, whose signature is missing or whose page hashes no longer match its
  bytes, that lacks the hardened runtime or the identifier `ai.taskto.node`, that has `get-task-allow`,
  or that carries a mark of CI's build with the faked System Integrity Protection reply. The signing
  job keeps the program as the artifact `node-darwin-arm64` for 30 days, not one, because the
  `node-release` environment waits for a reviewer: an approval given late still finds the exact program
  that was verified, and one given after the 30 days fails the job because the program is gone. Developer ID signing and notarization come later;
- `SHA256SUMS`, with the archives and the two installers;
- `manifest.json` and `manifest.json.sig`: the version, the protocol, the times it was
  published and expires (400 days) and each file's name, size and SHA-256, and a detached Ed25519
  signature over the manifest's raw bytes, made by `.github/scripts/nodepack` with the
  environment's secret `NODE_RELEASE_SIGNING_KEY`;
- `install-node.sh` and `install-node.ps1` (`deploy/`), the installers. They are release assets,
  never served by a taskto server. Each checks the archive against `SHA256SUMS` before it runs
  anything it downloaded, and neither is ever piped into a shell by the pairing dialog, which
  shows the commands that download the script, check it and run it.

The job is separate from the server release: it holds no lock of the `release` group, nothing
depends on it, and a signing approval left waiting (or a failed signing) never holds up or fails
a later server release. Servers do not wait for it.

The job never creates, moves or deletes a tag or a release and never overwrites an asset. A
node that asks between the release and its assets only fails the check and asks again the next
day. Nodes look at the release's `latest` assets, so a pre-release or a draft is never taken.

### One-time setup of the signing key

No key is in the repository, and the program pins none until the operator makes one.

1. On a machine you control, run `go run ./.github/scripts/nodepack keygen`. It prints a private
   and a public key.
2. In GitHub, **Settings → Environments → New environment**, name it `node-release`. Before you
   add the secret, turn on **Required reviewers** and set **Deployment branches** to `main` only:
   naming the environment in the workflow does not turn either on. Add the private key as the
   environment secret `NODE_RELEASE_SIGNING_KEY`, then delete every other copy of it.
3. In a pull request, put the public key in `pinned` in `internal/nodes/update/source.go`.
   Pin **two** keys, the current one and the next, so a key can be replaced without a lost
   release: make the second pair the same way and keep its private key offline. At most two keys
   are pinned.
4. Cut a release. Nodes built from that commit on check signatures; the workflow fails, rather
   than publish an unsigned release, when the program pins keys and the secret is missing or is
   not one of them.

To rotate, sign with the second key (set it as the secret), release, and in a later pull request
replace the first pinned key with a new one. A node pins the keys of the release it runs, so it
needs a release that still trusts the old key to learn the new one.

Until a key is pinned, nodes work as the plan says: `taskto node update` reads `SHA256SUMS`,
says the release is not signed and asks for a confirmation in a terminal, nothing updates by
itself, and Settings → Computers still shows "behind".

## The desktop app's assets

Two more jobs of the Release workflow add the [desktop app](desktop-app.md) to the release. Neither the server's release nor
the node's assets wait for them, and a failure holds nothing up.

1. `desktop-packages` runs the workflow **Desktop packages** with the release's version: it builds the
   packages, installs or opens each on its system, and hands them back as the artifact `taskto-desktop-release`, kept for 30 days. It
   has no secret and only reads.
2. `desktop-assets` runs in the environment `node-release`, so it waits for the same reviewer. It builds nothing: it checks
   every package against the hashes the first job gave it, signs the manifest with `NODE_RELEASE_SIGNING_KEY` and uploads,
   the manifest last. An asset that is there already is never overwritten.

| Asset | What it is |
|---|---|
| the seven packages, `taskto-desktop_<version>_…` | the names of the table [below](#preview-packages-of-the-desktop-app) |
| `desktop-manifest.json`, `desktop-manifest.json.sig` | what the app's [updater](desktop-app.md#updates) reads, valid for 400 days |
| `desktop-SHA256SUMS` | the packages' checksums, for a person |

The names are apart from the node's `manifest.json` and `SHA256SUMS`, which servers' and nodes' updaters go on reading unchanged. The
signature covers the label `taskto-desktop manifest` in front of the manifest, so neither manifest passes for the other.

**What you do for updates to flow:**

1. Cut a release as usual. Merging publishes nothing.
2. Approve the environment `node-release` for both jobs that wait for it, the node's and, later, the desktop app's. There is no new secret or variable.
   Within 30 days: after that the packages are gone. A job that failed before it uploaded anything can be run again; one that
   stopped in the middle of its uploads needs the app's assets of that release removed first, by hand.
3. Install that release's app once, by hand, where a preview from before the updater runs: it can't update itself.

**No package is signed with a certificate yet.** Windows and macOS warn at the first installation, as for a [preview](#installing-one).
An update the app installs by itself rests on the manifest's signature and isn't expected to warn again, though Smart App Control may
refuse it, and macOS asks for the microphone again. Once a certificate is there, the app on macOS takes only an update of the same team, and the
first signed release is taken by the unsigned app before it.

## Preview packages of the desktop app

**Actions → Desktop packages → Run workflow** builds
preview packages of the branch it is started on, and the workflow also runs on a pull request that touches
the packaging. Each package holds the app and the `taskto` node program beside it, both built from the run's
commit with one version, `0.0.0-preview.<run>.g<commit>`. A run started by hand keeps them for 30 days as the artifact
`taskto-desktop-preview`, with `SHA256SUMS`, and only after every package was installed or opened on its system.
A pull request's run keeps no such artifact, only `unreviewed-pull-request-build-…` for a day, which its jobs hand to
each other: it may hold anyone's code, so never install one.

| File | System |
|---|---|
| `taskto-desktop_<version>_linux_x64.deb`, `…_arm64.deb` | Ubuntu 24.04 or later, Debian 13 or later |
| `taskto-desktop_<version>_linux_x64.AppImage`, `…_arm64.AppImage` | a Linux with glibc 2.34 or later and WebKitGTK 4.1 |
| `taskto-desktop_<version>_windows_x64_setup.exe`, `…_arm64_setup.exe` | Windows 10 or later |
| `taskto-desktop_<version>_macos_arm64.dmg` | macOS 13 or later, Apple silicon |

**It makes no release.** The workflow has no secret, its token only reads, and it makes no tag, release or
pre-release. But the repository is public, so anyone signed in to GitHub can download the artifacts of its runs. The version is not `vMAJOR.MINOR.PATCH`, the only form a server's or a node's updater takes, and
a node in the app has its updater off. A preview looks for releases of the app like any other, and moves to the first one that
carries packages of it. Publishing a preview is a decision of the owner, made by hand; it must be a GitHub
*pre-release* with a tag of another form, since both updaters follow the newest release.

To build one yourself, on the system it is for, from the repository's root. The panel needs Node and pnpm:

```sh
make desktop-panel
bash desktop/packaging/linux.sh "$(bash desktop/packaging/version.sh 1)" dist/desktop    # or windows.sh, in Git's bash, or macos.sh
```

The scripts download two tools, the AppImage runtime and the NSIS compiler, each at a pinned version and checksum.
The app embeds the panel that `make desktop-panel` builds, and falls back to a placeholder page without a word when there is
none. So `desktop/packaging/panel.sh` stops the build when the panel is missing or incomplete, and again when the finished program
doesn't hold it. The workflow builds the panel once, in a job of its own, and hands the same files to every system.

The install checks also press a pairing link in the app's window as a person does
([what they prove](desktop-app.md#tests-that-prove-each-rule)). They wait until the installed app's panel has read this computer's state from the app and shown it, which neither
the placeholder nor a page whose script fails does. On Linux they also take a picture of the screen, and a blank one fails. On
Windows and macOS nothing looks at the panel's picture: a panel that is there but isn't painted would pass. On Windows the
check also starts the app with a saved server and looks at the screen: the taskto window must be visible and its page painted, with
This computer hidden. It opens This computer from the control in the window's frame, presses **Open taskto.ai** there and in the tray's
menu, with the mouse, each of which must open the window and, a second time, bring it back in front of the panel, and starts the app again.

### Installing one

Take it only from a run that a maintainer started from `main`: **Actions → Desktop packages**, with the event *manually
run* and the branch `main`. Then check the file: `sha256sum -c --ignore-missing SHA256SUMS` (macOS: `shasum -a 256 -c --ignore-missing SHA256SUMS`;
Windows: `Get-FileHash <file>`). No package is signed with a certificate, so Windows and macOS warn. The warning
is right: the checksum shows that the download is complete, not who made the file. Only the run you took it from says that.

- **Linux, `.deb`:** `sudo apt install ./taskto-desktop_….deb`. It brings WebKitGTK 4.1, `bwrap` and `xdg-dbus-proxy`, and two
  AppArmor profiles. One lets the app, and the helpers it starts for its webview, use the user namespaces that WebKit's
  sandbox needs (Ubuntu 24.04 and later restrict them). The other is the node's and refuses them to it, to the CLIs and to their
  commands, unless a program has a profile of the system's own, as browsers do. **Quit** taskto before an upgrade ([below](#quit-before-upgrading)):
  `apt` doesn't ask, and the old version goes on running until you do. `apt` gives no warning about signatures. Remove it with `sudo apt remove taskto-desktop`.
- **Linux, AppImage:** `chmod +x` the file and start it. The system must have WebKitGTK 4.1, `bwrap` and
  `xdg-dbus-proxy`; it says so when the library is missing. **On Ubuntu 24.04 and later use the `.deb`:** an AppImage can't bring the
  AppArmor profile, so the taskto window refuses to open there rather than open without its sandbox. `--install-launcher` adds the
  menu entry **taskto (AppImage)** and opens `taskto://` links with the file where it is now; `--remove-launcher` takes both away. With
  the `.deb` installed as well, links open the `.deb`'s app. To remove it,
  do that and delete the file.
- **Windows:** start the installer. It installs for your account only, in `%LOCALAPPDATA%\Programs\taskto-desktop`, and asks for no
  administrator rights. SmartScreen says **Windows protected your PC**: choose **More info**, then **Run anyway**. A computer
  with Smart App Control on refuses it, and there is no exception for one program. Without Microsoft's WebView2 Runtime
  (Windows 11 has it) the installer and the app say so and name the download page. The installer and the uninstaller refuse while taskto or
  one of its background jobs runs ([below](#quit-before-upgrading)). Remove it in **Settings → Apps → Installed apps**.
- **macOS:** open the disk image and drag taskto to Applications. The first start is refused, because Apple has not checked
  the app: open **System Settings → Privacy & Security**, and choose **Open Anyway** beside taskto. Each preview is a new program to
  macOS, so it asks this, and for the microphone, again. Remove it by moving it to the Trash.

#### Quit before upgrading

Closing taskto's window only hides it: the app goes on beside the clock, and starting taskto again shows the same, old,
program. Choose **Quit** in the menu of its icon, or at the foot of the window **This computer**. On a Linux desktop with no tray icons
closing that window quits too. While something runs, taskto asks first: **Cancel** leaves everything as it is.

A background job is the node program too, and goes on after the app has quit. Before you quit, let it end or stop it in taskto.

#### Upgrading and removing

A newer preview is installed over the older one, by hand: the app [updates itself](desktop-app.md#updates) to releases only. Upgrading or removing never deletes this computer's
pairing, the settings or the web session. To remove the pairing too, quit the app and, before you remove the package, run:

| Package | Command |
|---|---|
| `.deb` | `/usr/lib/taskto-desktop/taskto node unpair` |
| AppImage | `./taskto-desktop_….AppImage --node unpair` |
| Windows | `& "$env:LOCALAPPDATA\Programs\taskto-desktop\taskto.exe" node unpair` (PowerShell) |
| macOS | `/Applications/taskto.app/Contents/MacOS/taskto node unpair` |

What stays on the computer is in:

| System | Pairing | App's settings and web session |
|---|---|---|
| Linux | `~/.local/state/taskto/node` | `~/.config/taskto-desktop` |
| Windows | `%LOCALAPPDATA%\taskto\node` | `%APPDATA%\taskto-desktop` |
| macOS | `~/Library/Application Support/taskto/node` | `~/Library/Application Support/taskto-desktop`, `~/Library/WebKit/ai.taskto.desktop`, `~/Library/HTTPStorages/ai.taskto.desktop.binarycookies` (the window's sign-in) |

## The changelog

Every release says what changed for the people who use taskto, in their words, not the pull
requests' titles: new things they can do, what works better, what was fixed, what an admin
should know. That text is the **changelog** input, Markdown, and it is the first thing the
release says. The workflow refuses a release without one, so no version goes out with the
technical list alone.

The changelog may carry a Brazilian Portuguese text: everything before a line
`<!-- taskto:lang pt-BR -->` is English, everything after it is Portuguese. The
Release workflow refuses a changelog whose language lines
`.github/scripts/release-highlights.sh` can't read (an empty English or Portuguese text,
the line twice, another language, or any other line with `taskto:` in it), and notes with
a `taskto:` line. It writes the changelog into the release between the marker lines
`<!-- taskto:highlights -->` and `<!-- /taskto:highlights -->`, invisible when the release
is read.

The tag is annotated, and its message ends with `taskto-highlights-sha256: <hex>`, the
SHA-256 of what `.github/scripts/release-highlights.sh` makes of the changelog input
(compact JSON with sorted keys, `.github/scripts/release-digest.sh`). A tag object can't be
edited, so that digest is what Release approved.

Images takes the highlights only from the published GitHub Release of the tag, never from
an input: it has none, and nobody dispatching it can pass other text. On a version tag it
reads the tag's digest, then the release body through the API, takes the text between the
marker lines, splits it by language and compares its digest with the tag's. The markers must
be in the body once, as the first thing under **What's new**: a pair anywhere else, such as
under **For server operators**, is refused. Only when the digest matches does it write the tag
and those texts to `internal/server/release.json` before Docker copies the server source.
Everything else stops the run before any image is built or pushed: a tag that isn't the
annotated tag Release makes, one with no digest, a release that isn't published yet (started
too early, by hand, between the tag and the release: run Images again on the tag once Release
has finished), a body with no readable markers, a changelog the script can't read, an API
failure, and text edited in the release after it was approved. The Go binary embeds the file.
The server records the approved texts on first startup of that tag. Members read them in
Settings → About after dismissing the Home card, in their own language when there is a text
in it and in English otherwise. The web app formats the text's Markdown with its own renderer: HTML
in it is shown as text, and an image only as a link. Write links and images with their full
`https://` address: a relative one has nothing to be relative to, so only its words are shown.
The Home card's preview is its words alone.
No requests to GitHub are needed to read these notes.

A main commit, a development build, or a tag that differs from the packaged version shows no
release card. The checked-in file is empty JSON. To retry a failed Images run for a release,
dispatch it again on the tag: it checks the same digest, so editing the release can't change
what a retry packages. Fixing a typo in the highlights after a release is cut means a new
release.

The text is written and approved before the release is cut, outside this repository: drafts
and their review aren't public, only the approved text is, in the release. A tool that cuts
releases for the maintainers starts the workflow through the API with a token that may run
workflows on this repository (`actions: write`), the same inputs as the form, every value a
string:

```
POST /repos/{owner}/{repo}/actions/workflows/release.yml/dispatches
{"ref": "main", "inputs": {"version": "v0.2.0", "changelog": "…", "notes": "", "manual_upgrade": "false"}}
```

A dispatch that GitHub accepts answers with a `2xx` status (which one, and whether it
names the run, depends on the API version the request asks for): the tool finds the release by its tag
(`GET /repos/{owner}/{repo}/releases/tags/v0.2.0`) once the run has finished, and a run that
fails (CI not passed on `main`'s head, a blank changelog) creates no tag and no release. The
material for a draft is public already: the pull requests merged since the last release
(`POST /repos/{owner}/{repo}/releases/generate-notes` with the new tag's name gives the list
the release will have) and their descriptions. Inputs of a dispatch are limited to 65,535
characters in all.

## Edit the notes

An ordinary release's body ends with the generated list of pull requests, folded, in
Features, Fixes and Other by their titles. Add what a person running a server should know,
in the **notes** input when you cut it, or by editing the release after. Don't publish a draft
or tick **pre-release** for a version you want servers to take: drafts and pre-releases are
never installed automatically (a pre-release is the way to let someone try a candidate with
`taskto-update --to`).

### When a release needs a person: `manual-upgrade: true`

Migrations only go forward, and most releases need nothing from the operator. When one
does (a new required setting in `.env`, a change to the host, a step that mustn't be
automatic), tick **manual_upgrade** when you cut it and say what to do in the **notes**
(required then): the workflow puts this line first on its own line in the release notes:

```
manual-upgrade: true
```

Don't put the line in the notes yourself: the workflow refuses notes that have one, so the
marker is always the input's. (Editing a release later and adding or removing the line works
too; the next run sees it.)

The updater doesn't install that release, nor any later one while this install is older than
it: it records why in its status and the journal, and waits. It reads every page of the
release list down to the installed version, so a marker is never missed, and if a page can't
be read it installs nothing. The operator follows the notes and then runs `taskto-update --to
<version>`, which installs the version they name, past the marker. It goes past every marker
between the installed version and that one, not only the one the skip message names: when
several releases in between are marked, the operator reviews and completes the steps of each
of them (their notes) before running the command.

A change to `deploy/worker-firewall.sh` needs no marker: the updater sees it itself, skips the
release and tells the operator to update the firewall by hand (runbook step 8) first.

A new named volume in `compose.yaml` needs no marker either, if it is a plain local one: the
updater lets the release add it. But servers run the updater they have, and one from before
it could do that refuses such a release until a person makes the volume
([deploy/INSTALL.md](../deploy/INSTALL.md#updates)). So tick **manual_upgrade** for the first
release with the removals log's volume, and put that step in its notes.

## Migrations only go forward

A released database migration is never edited ([AGENTS.md](../AGENTS.md)), and a server
refuses to start on a database a newer version has migrated. So an update can't be undone in
place: the way back is the backup the updater takes first, restored by a person (the
updater itself never restores data), and anything written since is lost. Keep that in mind for a release that changes the schema: it should have run on real
data before it is cut, and a migration that can't be reversed belongs in a version whose
notes say so.

## The main channel

An install can follow `main` instead (`TASKTO_UPDATE_CHANNEL=main`): the newest commit whose
CI passed, that descends from the install's, and whose images (tagged with the commit's full
SHA) are published. Only the newest commit's images are kept ([install.md](install.md#prebuilt-images)). It ignores releases and `manual-upgrade`: it is for a server you use to
try what is about to be released.
