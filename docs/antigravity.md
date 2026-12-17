# Antigravity

Antigravity (Google's `agy`) is a fifth CLI worker, on a person's own Google account. It is
offered only where each person is a Unix user of their own: `-cli-workers container`. Its
sign-in lives in the CLI's own store (the OS keyring on Linux), so it is only as separate
as the Unix users are. In `local` and `local-unsafe` modes, where everyone shares one Unix
user, no account of it can be listed, started, checked, changed or disconnected: every
route answers `cli_container_only`, the model picker doesn't offer it, a turn that asks
for it fails, and the accounts view doesn't show it.

What it is not:

- It is never a workspace's shared account (Google's terms forbid sharing an account
  between people), and it is never on a person's paired computer. The table of accounts
  refuses both.
- It gets none of taskto's tools (the knowledge base, boards, apps and browser) and no proxy:
  its turn plan refuses them.
- It has no effort setting.

The pin is in `deploy/cli-workers.json`: version 1.5.32, which is past 1.5.22, the first
release with `agy usage --json` and the personal sign-in. A test refuses an older pin. The
archive is installed as `antigravity` in the worker image.

## What a turn does

Before each turn the worker runs, as the person, `agy models` and `agy usage --json`, each
with `HOME` set to the account's own folder, then one process with the plan below. The
turn's events arrive when the process has ended and its whole stream is checked, not as it
goes. A stream that doesn't match what is checked below fails the turn with a closed code
in the log (`antigravity_stream_unrecognized`) and a fixed text, never the raw output.

The model `default` is the first model of that account's own list that has a quota group, so
a switch, a retry and a saved model that name `default` always run on a model the account
offers. A probe of `agy usage --json` that finishes but can't be read stores the weekly window
as unknown, which ends an earlier exhausted reading; a probe that was stopped or timed out
stores nothing.

The turn needs the owner's per-conversation **allow everything**. Headless mode can't ask,
runs some actions on its own and quietly denies others while still exiting 0, so the
conversation chip says so, and a turn without the choice fails before the CLI starts. A
switch to Antigravity, a retry and a routine are held to the same rule: an account is
not a candidate for another conversation's turn unless that conversation allows everything,
and a routine's conversation does not unless its owner changed that. The CLI is always kept
in request-review mode, and no permission bypass flag is ever passed.

## Personal login

Google documents [personal terminal login](https://antigravity.google/docs/ide/extensions/acp/)
with `agy acp --login` and a pasted code. The worker plan accepts just that sign-in path,
a single alphanumeric code, a personal slot and a valid taskto identity. The
[CLI reference](https://antigravity.google/docs/cli/reference/) gives exit codes 0 and 1 for
`agy login --status` and describes `agy logout`. A positive status alone cannot establish
whose account is signed in.

Each slot has its own home under the user's worker directory (`HOME` for that CLI only).
[Installation and authentication](https://antigravity.google/docs/install/) and
[keyring troubleshooting](https://antigravity.google/docs/cli/troubleshooting/) describe
silent credential reuse through the OS keyring. A different home cannot guarantee that
signing in or out affects only one account of one Unix user, which is why the container
worker, with a Unix user per person, is the only place it runs. Because the keyring may
also share credentials across the slots of one Unix user, and separate identities per slot
are not verified, a person has one Antigravity account: the handle `antigravity-2` and
above is refused on every account route with `409 cli_one_account`. The same goes for
moving the account to a paired computer: the request is refused with `409 cli_server_only`
and the account page doesn't offer it. After the code is sent the
worker also asks `agy login --status` every few seconds for two minutes, so a login process
that stays up as an ACP server after signing in still ends as connected. The sign-in URL is
shown only when its host is `accounts.google.com` or `antigravity.google`.

## One prompt per process

The model list and both stream fixtures under `internal/cliworker/testdata/antigravity-*`
come from Google's [headless examples](https://antigravity.google/docs/cli/headless/).
The model list stops before the example's ellipsis. The chunked example ends after the
first result. A new process takes one JSON user message over stdin with slash expansion
disabled. A reported model that is missing is not a mismatch (Google's `init` example has none); one that differs is. Only an explicit session ID can resume a conversation. The reader checks the
working directory, model, permission mode and session across the complete stream and
requires a successful exit. It refuses a stream with two different user-input steps, since one process takes one prompt. It drops diagnostics and tool payloads. It reads token totals
once on a fresh turn and withholds totals on resume because session usage can be cumulative.

Headless mode cannot ask the owner for approval. Some actions run automatically, and
the CLI can deny others while still returning success. The plan requires the owner's
per-conversation `allow_all` choice and keeps the CLI in request-review mode. It never
uses a permission bypass flag. Before dispatch, disclose this behavior to the owner,
verify consent again for each start, switch, retry and routine, and verify cancellation,
workspace isolation, denied tools, disabled credits, and session recovery in the worker.

## Quota

Google documents [usage reports](https://antigravity.google/docs/cli/commands/usage/)
from `agy usage --json` since 1.5.22. Its example gives no JSON envelope. The
[changelog](https://antigravity.google/docs/changelog/) records a fix in 1.5.28 for
missing counts reported as zero, and introduces the login and logout commands in that
release. A fixture from a compatible version is still needed.

The reader accepts only the **quota member** of the separate
[status line example](https://antigravity.google/docs/cli/statusline/). It does not
install a status line command or read the surrounding profile. The documented
`gemini-weekly` bucket and the [shared Gemini quota](https://antigravity.google/docs/plans/)
cover the listed Neon, Carbon and Hydrogen slugs in the fixture. The model must also
appear in the account's own catalog. Orchestrator can span families. An unknown or
default model gets no family meter and cannot authorize a turn. A count stays a count.
The reader refuses missing balances, unknown buckets, disabled meters and invalid resets.
When a bucket gives both a reset time and the seconds until it, they must name the same
moment within two minutes of rounding and collection delay, or the whole report is refused.

The model list is read for one account and slot, and a turn accepts only the list of
the account it starts on, so another slot's list never authorizes a model. A report
also authorizes a turn for only ten minutes after it was observed, whatever balance it
shows, because remaining credit can be spent right after the snapshot. The ten minutes
are chosen here, not documented by Google. An older report must be collected again.

A report belongs to one account. Its summary shows all windows and only a global
limit can mark the entire account limited. A selected model sees its group and global
windows, with the latest applicable reset. Tests exercise two independent groups at the
decision layer without assigning undocumented IDs to provider buckets. Before connecting
account switching or meters, verify the complete usage envelope, group membership and
reset rules for each supported plan, including five-hour, partner and global windows.
Verify the same decisions in stored and live reports, handoff, retry and queue display.
