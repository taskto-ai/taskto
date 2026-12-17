# Antigravity CLI compatibility

Antigravity is unavailable in taskto. The worker can prepare and check protocol examples
offline. It has no Antigravity executable, process launcher, sign-in route, account type in
storage, picker entry, paired-computer support or scheduled execution. No setting enables it.

## Personal login

Google documents [personal terminal login](https://antigravity.google/docs/ide/extensions/acp/)
with `agy acp --login` and a pasted code. The worker plan accepts just that sign-in path,
a single alphanumeric code, a personal slot and a valid taskto identity. The
[CLI reference](https://antigravity.google/docs/cli/reference/) gives exit codes 0 and 1 for
`agy login --status` and describes `agy logout`. A positive status alone cannot establish
whose account is signed in.

Each slot has its own proposed home under the user's worker directory.
[Installation and authentication](https://antigravity.google/docs/install/) and
[keyring troubleshooting](https://antigravity.google/docs/cli/troubleshooting/) describe
silent credential reuse through the OS keyring. A different home cannot guarantee that
signing in or out affects only one account. Before enabling sign-in, verify isolated
credential storage, expiry, disconnect and deletion across two users and two slots of
one user. Verify a trusted sign-in URL, a terminal prompt, and cancellation against a
pinned distribution without recording credentials or authentication output.

## One prompt per process

The model list and both stream fixtures under `internal/cliworker/testdata/antigravity-*`
come from Google's [headless examples](https://antigravity.google/docs/cli/headless/).
The model list stops before the example's ellipsis. The chunked example ends after the
first result. A new process takes one JSON user message over stdin with slash expansion
disabled. Only an explicit session ID can resume a conversation. The reader checks the
working directory, model, permission mode and session across the complete stream and
requires a successful exit. It refuses a stream with two different user-input steps, since one process takes one prompt. It drops diagnostics and tool payloads. It reads token totals
once on a fresh turn and withholds totals on resume because session usage can be cumulative.

Headless mode cannot ask the owner for approval. Some actions run automatically, and
the CLI can deny others while still returning success. The plan requires the owner's
per-conversation `allow_all` choice and keeps the CLI in request-review mode. It never
uses a permission bypass flag. Before dispatch, disclose this behavior to the owner,
verify consent again for each start, switch, retry and routine, and verify cancellation,
workspace isolation, denied tools, disabled credits, and session recovery in the worker.

## Quota evidence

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
