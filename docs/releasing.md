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
   `taskto-cli-worker`, `taskto-backup` and `taskto-oauth-broker` with the tag (`.github/workflows/images.yml`),
   each labelled with the commit it was built from.

Servers don't take the release before step 5 has finished: a release whose images aren't
there yet doesn't count, and they look again the next night. Everything a server installs is
taken from that one commit, and it refuses images that aren't labelled with it. Git's own
reference creation stops a second tag of the same name, and the Images workflow skips an
image the registry already has, so a rerun doesn't push it again. That second check isn't
atomic: two Images runs for one tag that overlap could both push, so don't start Images by
hand for a tag whose run is still going. A mistake is fixed with the next version, never by
moving a tag.

The first time, set each of the four packages (`taskto`, `taskto-cli-worker`, `taskto-backup` and `taskto-oauth-broker`) to public in its settings
([install.md](install.md#prebuilt-images)): a server pulls them without a login.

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
in it and in English otherwise. The text is displayed as plain text, so keep Markdown legible
without rendering. No requests to GitHub are needed to read these notes.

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
SHA) are published. It ignores releases and `manual-upgrade`: it is for a server you use to
try what is about to be released.
