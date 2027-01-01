# Data retention and deletion

Where each piece of data goes when it is deleted, for the operator who writes a privacy notice and for
the person who adds a table. It lists every table of the database, what it holds, and the rule that
deletes it. It describes what the code does today; it adds no rule and changes no behaviour. The
[account deletion](install.md#privacy-and-account-deletion), the [audit log's retention](audit.md#retention),
the [deleted records of apps](install.md#deleted-records-of-apps) and the [backups](install.md#backups)
are described where they are made; this page is the one list of all of them.

This page states what the code does and says "unverified" where a claim could not be checked in code.
It is not a statement of compliance with any law, and the windows are the defaults of this version. What to tell
people, and the rest of the legal side of running an install, is the operator's
([what the operator is responsible for](install.md#what-the-operator-is-responsible-for)).

## How to read the inventory

Every table has exactly one row below, under the class that says how its rows go:

- `account`: removed when the account is purged, by the schema's cascade from `users`.
- `conversation`: removed with the conversation they belong to.
- `space`: removed with the space they belong to. A private space goes with its owner's purge.
- `workspace`: removed with the workspace, by the schema's cascade when the purge of a deleted workspace deletes its row.
- `sweep`: removed by a retention sweep or an expiry, with a window.
- `manual`: removed only by an operator or admin's own action.
- `derived`: an index or queue that follows the content it was made from.
- `kept`: kept for ever, because it holds no personal data or must never go back.

A row cites the file of its deletion path: the Go file that deletes it, and for a cascade the migration
that declares the foreign key. "Author cleared" means the foreign key to the person is set to null by
the purge: the content stays, shown as "Deleted user".

A test, `TestEveryTableHasADeletionRule` in `internal/db/retention_inventory_test.go`, reads this page and
the schema of a migrated database. It fails when a table has no row, when a row names a table that no
longer exists, when a class is not one of the above, when a cited file is missing, and when a table
classed `account`, `conversation`, `space` or `workspace` has no `ON DELETE CASCADE` path to that parent.
A migration that adds a table therefore has to add its row here, and choose its rule, in the same
change.

## What deletion does not reach

- **Backups.** A backup made before a deletion still holds the data until your backup retention removes
  it ([install.md](install.md#privacy-and-account-deletion)). A restore with the
  [removals log](install.md#the-removals-log) purges the accounts purged after the backup again, at the
  server's next start; only one without it (`-without-removals-log`) brings them back live.
  The server cannot delete backups ([install.md](install.md#backups-the-server-cant-delete)), and no retention
  setting shortens them. A [legal hold](#legal-holds) does not reach them either: it does not keep a backup
  longer, and a restore brings back the holds as the backup had them, not as they are now
  ([install.md](install.md#legal-holds-and-retention-windows)).
- **Git history of shared spaces.** The purge replaces a person's name and address in the commits of
  every shared space (`internal/knowledge/rewrite.go`, `AnonymizeAuthorsNoting`); what they wrote stays.
  A document deleted from a shared space stays in its history until an admin removes old versions
  (`internal/knowledge/http.go`, recorded as `document_versions_removed`). Large files kept outside git
  (Git LFS objects in a space's `.git/lfs/objects/`) are kept only for the files the current tree still
  points to: every change that commits collects the others (`internal/knowledge/large.go` `gc`), so a
  replaced, deleted or rewritten file leaves no bytes there, after a removal of old versions and after the
  purge's rewrite too (`TestLargeFilesKeepOnlyTheCurrentBytesThroughHistoryRewrites`). In a shared space with
  a legal hold in force (`internal/knowledge/legalhold.go`) the admin's removal of old versions, a change that
  makes a versioned file unversioned, the deletion of an unversioned file or of a folder that holds one are
  refused (`legal_hold_in_force`), and that `gc` leaves the old bytes until the first write after the release
  ([api.md](api.md#legal-holds-and-the-knowledge-base)). The purge's author replacement still runs in a held space.
- **The agent runtime's database.** A conversation's transcript is in `<data>/agent/agent.db`, not in
  the tables below. The purge and the trash expiry retire the conversation and have the runtime purge
  it (`internal/conversations/purge.go`, `internal/conversations/expiry.go`); deleted data there is
  overwritten (`secure_delete`) and the log emptied ([install.md](install.md#privacy-and-account-deletion)).
- **The search index.** The index tables below follow their sources in the same transaction or by the
  sync of their file. The index is built from the current text of each document (`internal/search/sync.go`
  reads the file at the head, never its history), so a rewrite of history, which changes no current text,
  has nothing to remove from it, and a removed document's rows, snippets and chunks go with it when its
  file syncs.
- **Files outside the database.** A private space's directory is removed by the purge. The files of an
  app's removed records and the photos no row knows are removed by a later sweep, within a day
  ([install.md](install.md#deleted-records-of-apps)). A paired computer's folders and the CLI worker's
  directories of a person are removed by the purge's recorded steps (`purge_cleanups`), which wait for the
  worker that owns them.
- **Model providers, CLI vendors and the host.** What a conversation sent to a provider is theirs;
  the server's log (standard output) and the file system's freed blocks are the operator's. What the
  server logs may hold a person's id; whether any log line holds more: unverified.
- **The server's key.** `server.key` and everything sealed with it are never deleted by any rule below;
  deleting a row deletes its sealed value.
- **The removals log.** Outside the data directory, `removals.log` in `-removals-log-dir`
  ([install.md](install.md#the-removals-log)) holds, for each member removed and each account disabled,
  whose deletion was requested or that was purged, and each shared-space member removed: the ids (user,
  workspace, space, the membership's or space's generation), a kind and a UTC time; never a name, an
  address or a token. A restore replays it so those people stay out. It keeps a record for 400 days
  (`removals.Keep`, `internal/removals/log.go` `Compact`, run at the server's start and daily), longer than
  the backups' default retention of 90 days (`TASKTO_BACKUP_KEEP`); the dropped records' highest sequence
  number stays in the log's header, so a restore of a snapshot older than what the log still holds
  refuses (`removals_log_too_short`) instead of replaying part of it. An account's purge doesn't remove
  its records, which are ids only and are what keeps the purged account from coming back. Each backup
  carries a copy of the log as it was then (`taskto-removals.log` in the archive,
  [install.md](install.md#restore-on-a-new-machine)), which goes with its snapshot when the backup host
  removes it.

## Found while taking the inventory

These are facts of the code today, kept here so a privacy notice does not promise more.

1. **A workspace is deleted only by the operator's request and the purge that follows it.** The server's operator asks
   ([API](api.md#deleting-a-workspace)), which suspends the workspace; after the grace period, a newer successful backup and
   with no legal hold in force, the purge ([API](api.md#the-purge-of-a-deleted-workspace)) removes its spaces through the
   shared-space purge, its directory, and then the workspace row, whose cascade removes the `workspace` rows below. The
   setup workspace is never purged. The audit log's note that events go with a deleted workspace
   ([audit.md](audit.md#retention)) holds: the workspace's own events go with it, and the purge records one event in the
   setup workspace's log. A shared space is deleted by the admin's request and the [purge](#space--removed-with-their-space)
   that follows it.
2. **Agent usage is pruned on a schedule and when the next usage is recorded.** `agent_usage_daily` and
   `agent_usage_turns` rows older than 400 days are removed hourly in batches (`internal/usage/retain.go`,
   started by `cmd/taskto`), whether or not their person records anything more; recording still prunes that
   person's own old rows (`recordTxAt` in `internal/usage/usage.go`).
3. **A removed paired computer's rows go 30 days after its removal, unless the person's browser still names it.** Removing a
   computer sets `removed_at` (`internal/nodes/service.go`) and triggers end its turns, waits and jobs and delete its
   folders and health check; `SweepRemoved` (`internal/nodes/sweep_removed.go`, hourly) then deletes the `nodes` row of a
   computer removed more than 30 days ago in batches, and `node_turns`, `node_waits`, `node_jobs`, `node_addresses`,
   `cli_file_copies` and `cli_expiry` go by cascade. It keeps a computer that still has an unended turn, an open wait or
   an unfinished or unsent job, and one that `browser_locations` or `browser_routes` still names, because deleting
   those rows would silently turn the person's browser back into the server's own and its address; the person's next choice or
   the account purge ends that. A swept computer's credential is refused as unknown, so a program that was offline for the
   whole window is no longer told `node_revoked` and keeps its capped retries until it is uninstalled. Node ids are never
   given twice (`AUTOINCREMENT`), so the old credential can never reach another computer.
4. **Ended invitations and reset links are swept.** An accepted or expired invitation (`invites`) and an expired
   reset link (`password_resets`) are removed hourly in batches, 30 days after they ended
   (`internal/auth/ended.go`, started by `cmd/taskto`); a revoked invitation and a used reset link are
   deleted when that happens.
5. **A revoked collection link keeps its row.** Revoking sets `revoked_at` and `revoked_by` and clears the
   sealed token (`internal/publish/collections.go`); the row, with its title, filter and view count, stays
   until its collection or space is removed. `integration_shared_secrets` is never deleted by any code: its
   rows are keyed fingerprints that must never be forgotten, so it is kept for ever.

## What a legal hold and a retention window reach

This is the statement to build a privacy notice or a matter's instructions on. The sections below it say how.

**A retention window** says how long the server keeps something before its own sweep removes it. It deletes; it
never keeps. The server has these windows: the audit log (`audit_retention`, 365 days by default), deleted records
of apps and of the record store (`app_deleted_retention`, 90 days by default), and the account's grace period
(`account_deletion_days`, 14 days by default, at most 365). The first two can be `off`, which keeps for ever.

- **Per-space windows.** An admin can give a shared space a window for its deleted records that is shorter than the
  server's, never longer ([API](api.md#space-retention)). The deleted-record cleanup
  applies the shorter of the server's window and the space's, and the first cleanup after a shorter window is saved
  removes at most what its receipt counted. A workspace admin sets it in Settings → Shared spaces → Manage, under
  Deleted records: the screen shows the server's value, the space's own and what applies now, previews how many
  deleted records the change would remove, and saves with the receipt and the admin's password.
- **Per-workspace audit windows.** An admin can give the workspace a window for its audit events that is shorter than
  the server's, never longer ([API](api.md#audit-retention)). The audit sweep applies the shorter of the two for each
  workspace (never fewer than 30 days; the events of a window's change and of legal holds follow the server's value
  only), a legal hold on an audit range still wins, and the first sweep after a shorter window is saved removes at most
  what its receipt counted.
- **Documents have no window.** Nothing removes a document, a folder or a file's versions on a schedule. History
  leaves only by an admin's removal of old versions, and an unversioned file's bytes leave with its deletion.
- **Backups are not reached.** No window shortens a backup.

**A legal hold** stops the server's own deletion of what it covers and does nothing else: it grants no access, shows
nothing to anyone who couldn't see it, and doesn't stop anyone from changing or soft-deleting. A workspace admin
places it on a shared space (by id and generation) or on a range of the workspace's audit log, and releases it.

- **A held shared space keeps:** its deleted records of apps and of the record store, with their history, past the
  window, and a record's history past the cap of 500 versions; the photo files of its records; the old versions of
  its files and the bytes of its unversioned files, because an admin's removal of old versions, a change that makes a
  versioned file unversioned, and the deletion of an unversioned file or of a folder holding one are refused
  (`legal_hold_in_force`, `409`), as is erasing a record collection's field; and the space itself, because a request
  to delete it is refused and a purge that is under way stops before its next batch. It also keeps the copy of what a
  withdrawn publication of the space showed: withdrawing still ends the page at once, but the stored copy (the
  `publication_snapshots` row: the text, files and assets as published) stays until the last hold on the space is
  released, and that release removes it in its own transaction, counted by its receipt. Each withdrawal while the hold
  lasts keeps its own copy (at most 1 MiB of text and 12 MiB of files), in the database and outside the storage quota
  ([quotas.md](quotas.md)), which doesn't count publication copies; nothing caps their number, since a cap would remove what the hold
  keeps, and every publish and withdraw is in the audit log.
- **A held audit range keeps:** the workspace's events inside the range, past the audit retention. Events with no
  workspace are never held.
- **What it refuses is deletion that can't be undone.** Edits, soft deletes, moves, restores, archiving a space, and
  removing a member still work. A change replaces what was there: a card's earlier text, for one, is not kept.
- **What it doesn't reach:**
  - **Backups.** It doesn't keep a backup longer or shorter, and a restore brings back the holds as of the backup
    ([install.md](install.md#legal-holds-and-retention-windows)).
  - **Private spaces and conversations.** They can't be held: a hold is a tool over the workspace's content, and what
    a person keeps for themselves stays theirs. A conversation's trash expiry and a private space's purge run as
    they always do.
  - **A person's account deletion.** The purge still removes the person's private data and still replaces their name
    and address in the commits of a held space, in comments' mentions and in the audit log, which a hold doesn't stop;
    no step of the purge waits for a hold. Rewriting a held space's history changes its commit ids (the files' versions
    stay), so the purge's `account_purged` event counts the held spaces it rewrote, `held_spaces_rewritten`, in the
    workspace of each, a workspace the person had left getting only that count ([audit.md](audit.md)).
  - **What's listed as not held below:** the outbox's effects and operations, unfinished uploads, notifications,
    integration events and messages, skills, the copy of a live publication that its publisher updates (an update
    still replaces it), the search index, and the usage counters.
  - **The operator.** A hold guards against the product's own deletion. Whoever controls the host, the database or
    the data directory can still change them.
- **A hold's own record** is the `legal_holds` row, which nothing deletes, and its own audit events: every event whose
  target is the hold (today `legal_hold_placed`; a preview records none) is kept past the audit retention while the hold
  is in force. Once it is released, its events, `legal_hold_released` included, follow the server's audit retention like
  any other `legal_hold_*` event, unless a held range covers them.
- **Nobody is told.** TaskTo does not notify the people whose content a hold covers. Whether and how to tell them is
  the operator's call, made outside the product
  ([what the operator is responsible for](install.md#what-the-operator-is-responsible-for)).

## Legal holds

A legal hold (`legal_holds`, [audit.md](audit.md)) stops the server's own sweeps from removing what it covers. It
is deny-only: it grants no access and changes nothing a person may do by hand. The guard is one set of SQL
fragments in `internal/retention/held.go`, which every sweep below uses, never a copy:

- `retention.SpaceHeld` is true for a collection whose space id and `Generation` match a hold in force, so a
  space that later gets the same id back inherits nothing. The apps' and the record store's deleted-record sweep
  (and the counts a receipt uses), the record history cap, the photo files of a held space's records and the images of its whiteboards skip it.
- `retention.AuditEventHeld` is true for an event inside the half-open range `[from, to)` (the start included,
  the end excluded, an open end meaning to the present) of a hold of the event's workspace, and for an event whose
  target is a hold in force of its own workspace (the hold's own record). The audit sweep and its counts skip it; an
  event with no workspace is never held.
- `retention.PublicationCopyHeld` is true for a publication of a space held by its id and `Generation`: a withdraw
  (`internal/publish/store.go`) keeps its `publication_snapshots` row then, and the release of the last hold on the
  space deletes the kept copies in the release's own transaction, after the receipt check, so what it removes is
  exactly what the receipt counted (`publication_copies`); a hold still in force on the space keeps them.
- `retention.SpaceIsHeld` asks the same for one space: the orphan sweep of app files and the erasure of a record
  collection's field (`legal_hold_in_force`, `409`) ask it.

Every check runs in the sweep's own batch transaction, so a hold placed between two batches stops the next one, and
a released hold lets the next sweep take what is past its window, but bounded. Releasing a hold that would let
anything go needs the receipt of a preview ([api.md](api.md#post-apiworkspacesworkspacelegal-holdsholdrelease-preview)),
and writes a `legal_hold_releases` row with the time before which what the hold covered may go: the release's moment
minus the window then in force, which for a space is its effective cutoff, the very one the deleted-record sweep cuts at (`retention.Cutoffs.ForSpace`: the shorter of the server's and the space's window, a window's pending first pass cut at the moment it was confirmed), so what the receipt counts, the bound and the first sweep agree. `retention.SpaceRecordHeld` and
`retention.AuditEventHeld` also hold what such a row still bounds, until the audit sweep or the deleted-record
sweep (`retention.EndReleases`, which the space-window pass ends as the server's does) has run to its end and sets `ended_at`; the first sweep thus removes at most what the
receipt counted, a sweep that stopped before its end resumes with the same bound, and the next one takes the rest. A
released hold's own events are not bounded by its row: the preview counts the ones older than the retention, and the
next audit sweep takes them by the window. The
orphan sweep of photo files and the cap on a record's history are not bounded by it: the first reads the disk, the
second runs only when a record is written. A preview counts against the holds still in force only, never against
another hold's pending bound: that bound ends with the first sweep after it, so counting what it shields could undercount what the next
release lets go. Counting too much is safe, so overlapping holds released in turn are bounded by the last release's count.
Private spaces and conversations are never held.
A workspace's admins place, list and release holds in Settings → Workspace admin → Audit log → Legal holds
(`web/src/settings/LegalHoldsTab.tsx`): a release shows the preview's counts before it asks for the password, and a held
shared space says so in its settings (`web/src/settings/SpaceHoldNote.tsx`).
Not held, and said so: the outbox's effects and operations, unfinished uploads, notifications, integration events
and messages, skills, and the search index (see the rows above).

## The inventory

### `account` — removed with the account

The purge removes the account (`DELETE FROM users` in `internal/accountdeletion/accountdeletion.go`) and the schema cascades to these rows. A row that only *refers* to the person is in another section (its author is cleared).

| Table | Holds | Deletion path |
|---|---|---|
| `access_tokens` | personal access tokens (hash, name, scope, and the login that made it, until that login ends) | the person revokes one in `internal/auth/tokens.go`; leaving a workspace drops that workspace's tokens (trigger `memberships_drop_access_tokens`); one made with a login that is ended in the agent's browser goes with it (`internal/auth/agent_browser_logins.go`). Schema: `internal/db/migrations/0009_access_tokens.sql`. |
| `account_deletions` | the deletion request and its purge progress | the purge's last statement, `DELETE FROM users`, in `internal/accountdeletion/accountdeletion.go`; an operator's cancel deletes it in `internal/auth/deletion.go`. Schema: `internal/db/migrations/0050_account_deletion.sql`. |
| `agent_profile_skills` | the skills a saved agent is given | cascade from the saved agent and the skill. Schema: `internal/db/migrations/0328_agent_profiles.sql`. |
| `agent_profiles` | saved agents (name, description, instructions, chosen skills) of a person, a space or the workspace (creator cleared with the account) | `internal/agentprofiles/write.go` on delete; a person's own are dropped when they leave the workspace (trigger `agent_profiles_membership_ended`); cascade from the account, the space and the workspace. Schema: `internal/db/migrations/0328_agent_profiles.sql`. |
| `app_agent_consents` | a person's consent to an app using a model | `internal/apps/agentconsent.go` when withdrawn; cascade from the account. Schema: `internal/db/migrations/0093_app_agent_consents.sql`. |
| `app_agent_turns` | the agent turns an app started for a person (record and conversation ids) | `internal/apps/agentturn.go`; cascade from the account and the app. Schema: `internal/db/migrations/0097_app_agent_effect.sql`. |
| `app_reminder_catch_ups` | a person's pending reminder catch-up | `internal/apps/reminders_catchup.go`; cascade from the account. Schema: `internal/db/migrations/0086_app_reminder_catch_ups.sql`. |
| `app_reminder_resyncs` | a person's pending reminder resync | `internal/apps/reminders_resync.go`; cascade from the account. Schema: `internal/db/migrations/0085_app_reminder_resyncs.sql`. |
| `app_roles` | a person's role in an app | `internal/access/apps.go` `SetAppGrantsConfirmed` when an admin replaces the app's grants; cascade from the account and the app. Schema: `internal/db/migrations/0021_app_roles.sql`. |
| `assistant_batch_items` | items of an assistant's batch of conversations | cascade from the batch, which cascades from the token and so the account. Schema: `internal/db/migrations/0300_assistant_batches.sql`. |
| `assistant_batches` | an access token's batch of started conversations | `internal/conversations/assistant_approval.go`; cascade from the token. Schema: `internal/db/migrations/0300_assistant_batches.sql`. |
| `assistant_starts` | an access token's pending conversation start (the request, the submission, the coding CLI the owner accepted and its last turn), and the question its model waits on | `internal/conversations/assistant_approval.go`, `internal/conversations/assistant_batch.go` and `internal/notifications/push.go` (expired starts with no conversation); cascade from the token. The question is cleared when it is answered, by a message, a stop or a conclusion, and goes with the row. Schema: `internal/db/migrations/0240_assistant_starts.sql`, `internal/db/migrations/0374_assistant_questions.sql`, `internal/db/migrations/0375_assistant_cli_starts.sql`. |
| `browser_locations` | where a person's agent browser runs | `internal/nodes/browser_location.go`; cascade from the account and the node, and `SweepRemoved` never deletes a computer it names, so the choice is never turned back into the server by a sweep. Schema: `internal/db/migrations/0121_browser_locations.sql`. |
| `browser_routes` | a person's browser route to a computer | `internal/nodes/browser_route.go`; cascade from the account and the node, and `SweepRemoved` never deletes a computer it names, so the route is never dropped by a sweep. Schema: `internal/db/migrations/0123_browser_routes.sql`. |
| `chat_preferences` | a person's defaults for their new chats in a workspace (agent, model, effort, how agent activity shows, default permission); a deleted saved agent clears its reference | `internal/chatprefs/chatprefs.go` clears a value on request; cascade from the membership. Schema: `internal/db/migrations/0384_chat_preferences.sql`. |
| `memory_notes` | the short notes a person approved for the agent, in a workspace | `internal/memory/memory.go` on request; its own batches in the workspace purge (`internal/workspacedeletion/purge.go`); cascade from the membership, and from the saved agent for a note kept for it alone. Schema: `internal/db/migrations/0397_agent_memory.sql`. |
| `memory_settings` | whether a person has the agent's memory on in a workspace | cascade from the membership. Schema: `internal/db/migrations/0397_agent_memory.sql`. |
| `cli_accounts` | a person's CLI logins (state and usage limits, never the credential) | `internal/cliaccounts/http.go`, `internal/cliaccounts/opencode.go` and `internal/nodes/service.go` on sign-out; cascade from the account, the node and the shared account. Schema: `internal/db/migrations/0299_antigravity_cli_accounts.sql`. |
| `cli_expired_stops` | CLI turns whose stop is owed after expiry | cascade from the node turn. Schema: `internal/db/migrations/0178_cli_copy_expiry.sql`. |
| `cli_expiry` | CLI copies of a conversation waiting to expire | `internal/cliaccounts/expiry.go`; cascade from the account. Schema: `internal/db/migrations/0178_cli_copy_expiry.sql`. |
| `cli_member_modes` | how a member may use the workspace's shared CLI accounts | `internal/cliaccounts/shared.go`; cascade from the membership. Schema: `internal/db/migrations/0015_cli_shared_accounts.sql`. |
| `cli_switch_queue` | a person's queue of CLI accounts to switch to | `internal/cliaccounts/switching.go`; cascade from the account. Schema: `internal/db/migrations/0070_switch_queue_models.sql`. |
| `cli_switching` | a person's account-switching setting | cascade from the account. Schema: `internal/db/migrations/0016_cli_switching.sql`. |
| `conversation_child_aborts` | a person's child conversations whose abort is still owed | `internal/conversations/child_cleanup.go`; cascade from the owner account. Schema: `internal/db/migrations/0174_child_cleanup.sql`. |
| `desk_items` | the tabs of a person's desk | `internal/desk/items.go`; cascade from the desk. Schema: `internal/db/migrations/0199_desk_items.sql`. |
| `desks` | a person's desk layouts (route paths only) | `internal/desk/named.go`; cascade from the account; leaving the workspace drops them (trigger `memberships_drop_desks`). Schema: `internal/db/migrations/0067_desks.sql`. |
| `dismissed_releases` | which release notices a person dismissed | cascade from the membership. Schema: `internal/db/migrations/0181_release_notes.sql`. |
| `folder_skills` | skills read from a space's folder for a person | `internal/skills/folders.go`; cascade from the account, the space and the workspace. Schema: `internal/db/migrations/0202_folder_skills.sql`. |
| `found_sign_ins` | a sign-in the server ended in the agent's browser: when it was made and ended, its browser and system, and how much ended with it; what it did is read from `audit_events` | `internal/auth/ended.go` sweeps those older than 180 days hourly; cascade from the account. Schema: `internal/db/migrations/0407_found_sign_ins.sql`. |
| `found_sign_in_sessions` | the internal ids of the logins of such a report | cascade from `found_sign_ins`. Schema: `internal/db/migrations/0407_found_sign_ins.sql`. |
| `gallery_reviews` | a person's submission of an app or skill to the gallery review | cascade from the author and the workspace; reviewer cleared with the account. Schema: `internal/db/migrations/0197_gallery_reviews.sql`. |
| `gallery_votes` | a person's vote on a gallery app | `internal/gallery/votes.go`; cascade from the membership. Schema: `internal/db/migrations/0293_gallery_votes.sql`. |
| `home_built_ins` | a person's Home built-in cards | `internal/apps/home_built_ins.go`; cascade from the membership. Schema: `internal/db/migrations/0418_home_files.sql`. |
| `home_hidden` | which defaults a person hid | `internal/apps/home.go`; cascade from the account. Schema: `internal/db/migrations/0027_home_widgets_pins.sql`. |
| `home_items` | a person's Home placements | `internal/apps/home.go`; cascade from the account and the app. Schema: `internal/db/migrations/0027_home_widgets_pins.sql`. |
| `host_checklist` | a person's host-checklist progress | `internal/server/host_checklist.go`; cascade from the account. Schema: `internal/db/migrations/0198_host_checklist.sql`. |
| `integration_connection_tokens` | the OAuth tokens of a person's connection, sealed | cascade from the connection. Schema: `internal/db/migrations/0089_integration_connections.sql`. |
| `integration_connections` | a person's connections to OAuth integrations (subject, label) | `internal/integrations/connections.go`; cascade from the account and the integration. Schema: `internal/db/migrations/0089_integration_connections.sql`. |
| `memberships` | who belongs to which workspace, with the role and the number of the agent activity notice the person last confirmed | `internal/auth/store.go` when an admin removes a member or the person leaves; cascade from the account and the workspace. Schema: `internal/db/migrations/0002_accounts.sql`. |
| `node_addresses` | the network addresses a paired computer connected from | `internal/nodes/address.go`; cascade from the node. Schema: `internal/db/migrations/0292_node_waits.sql`. |
| `node_doctor` | a paired computer's health check result | the trigger `node_doctor_node_removed` deletes it when the computer is removed; cascade from the node. Schema: `internal/db/migrations/0301_node_doctor.sql`. |
| `node_folders` | the folders a person shared from a paired computer | `internal/nodes/folders.go`; removing the computer deletes them (trigger `node_folders_node_removed`); cascade from the account and the node. Schema: `internal/db/migrations/0297_node_folders.sql`. |
| `node_models` | the paired computers whose own models their owner turned on in Settings, since when, and the last list of names and context sizes; never an address, a key or text of a conversation | `internal/nodes/models.go`, when the person turns it off; the triggers `node_models_node_removed` and `node_models_last_grant_removed` delete it with the computer and with its last workspace; cascade from the account and the node. Schema: `internal/db/migrations/0385_node_models.sql`. |
| `node_terminals` | the paired computers whose terminal their owner turned on in Settings, and since when; never anything typed or shown | `internal/nodes/terminals.go`, when the person turns it off; the triggers `node_terminals_node_removed` and `node_terminals_last_grant_removed` delete it with the computer and with its last workspace; cascade from the account and the node. Schema: `internal/db/migrations/0376_node_terminals.sql`. |
| `node_tool_approvals` | approvals asked for a tool on a paired computer | `internal/cliaccounts/nodeapprovals.go`; cascade from the turn. Schema: `internal/db/migrations/0125_node_tool_approvals.sql`. |
| `node_turns` | the CLI turns run on a paired computer (final text, status and approval expiry) | cascade from the node, which `internal/nodes/sweep_removed.go` `SweepRemoved` deletes 30 days after the computer was removed; cascade from the account. Schema: `internal/db/migrations/0120_node_cli_turns.sql`. |
| `node_waits` | turns waiting for a paired computer to return | cascade from the node, which `internal/nodes/sweep_removed.go` `SweepRemoved` deletes 30 days after the computer was removed; cascade from the account and the conversation. Schema: `internal/db/migrations/0292_node_waits.sql`. |
| `node_workspaces` | which workspaces a paired computer serves | `internal/nodes/service.go`; cascade from the node and the membership. Schema: `internal/db/migrations/0100_nodes.sql`. |
| `nodes` | a person's paired computers (name, system, addresses) | an unconfirmed one is deleted when expired in `internal/nodes/sweep.go`; removing sets `removed_at` (`internal/nodes/service.go`) and `internal/nodes/sweep_removed.go` `SweepRemoved` deletes the row 30 days later, unless a turn, wait or job is still live or `browser_locations` or `browser_routes` names it; cascade from the account. Schema: `internal/db/migrations/0100_nodes.sql`. |
| `notification_email_prefs` | a person's email notification choices | `internal/notifications/email.go`; cascade from the account and the workspace. Schema: `internal/db/migrations/0040_notification_email.sql`. |
| `notification_email_settings` | a person's digest hour and time zone | cascade from the account and the workspace. Schema: `internal/db/migrations/0040_notification_email.sql`. |
| `notification_email_verification` | the address a person confirmed for notification mail and its link hash | cascade from the account. Schema: `internal/db/migrations/0040_notification_email.sql`. |
| `organization_admins` | who administers the server's organization (granter cleared) | `internal/auth/organization.go`; cascade from the account and the organization. Schema: `internal/db/migrations/0312_organizations.sql`. |
| `password_resets` | reset links (hashed) and who made them | `internal/auth/passwords.go` when used or when sign-ins end, `internal/auth/mailer.go` when replaced; an expired one is swept 30 days after it ended by `internal/auth/ended.go`; cascade from the account. Schema: `internal/db/migrations/0019_password_resets.sql`. |
| `personal_keys` | a person's own provider keys for a workspace, sealed | `internal/vault/vault.go`; cascade from the membership. Schema: `internal/db/migrations/0211_personal_keys.sql`. |
| `profile_pictures` | a person's profile picture | `internal/auth/picture.go`; cascade from the account. Schema: `internal/db/migrations/0149_profile_pictures.sql`. |
| `provider_accounts` | model provider accounts, a person's or a workspace's (the API key is sealed) | `internal/providers/store.go` on delete; cascade from the account and the workspace; the agent runtime's providers file is rewritten by the purge (see below). Schema: `internal/db/migrations/0004_provider_accounts.sql`. |
| `provider_listed_models` | the models a provider account lists | `internal/providers/store.go` replaces the list when the account's models are refreshed; cascade from the provider account. Schema: `internal/db/migrations/0128_provider_listed_models.sql`. |
| `purge_anonymized` | how many commits the purge rewrote per space | cascade from the deletion request. Schema: `internal/db/migrations/0056_purge_totals.sql`. |
| `purge_held_rewrites` | the shared spaces under a legal hold whose history an account's purge rewrote, by the space's id and generation and the workspace's id and creation time (no name or content) | cascade from the deletion request, so it goes when the purge deletes the account; the purge of a shared space or of a workspace leaves it, and a space or workspace that later has the same id never matches it. Schema: `internal/db/migrations/0368_purge_held_rewrites.sql`. |
| `push_subscriptions` | a browser's push endpoint and keys, bound to a session | `internal/notifications/push.go` when the session ends or the endpoint is gone; cascade from the account and the session. Schema: `internal/db/migrations/0032_notifications.sql`. |
| `routine_runs` | each run of a person's routine (error code, note, for a coding agent the fingerprint of what its owner accepted, whether its turn may have run, the reason of a policy refusal, why and until when it waits for its owner or a usage limit, the attempt number, when its owner continued it, and what it had asked when it expired, which only the newest run keeps) | what was asked is cleared when a new run starts, within an hour after the offer to continue ended (`internal/routines/asked.go`), and in the transaction that deletes its conversation, by a trigger, whether a person, the trash or the purge of an account or a workspace deletes it; the rows by `internal/routines/guard.go` and `internal/routines/jobs.go`; cascade from the routine. Schema: `internal/db/migrations/0094_routines.sql`, and `0394_routine_coding_runs.sql` and `0402_routine_answers.sql`, `0412_routine_limit_waits.sql` and `0414_routine_continue.sql` for a coding agent's columns. |
| `routines` | a person's scheduled prompts, selected coding account, accepting owner, login counter, acceptance time and since when it waits for one | `internal/routines/routines.go` on delete; cascade from the owner and the workspace. Acceptance ends on a relevant edit or a change of login. Schema in `internal/db/migrations/0094_routines.sql`, `internal/db/migrations/0388_routine_coding_acceptance.sql` and, for the reason of a pause by a restore, `internal/db/migrations/0408_routine_restore_pause.sql`; since when it waits is `internal/db/migrations/0419_waiting_since.sql`. |
| `scim_group_members` | who is in a directory group | `internal/scimgroups/groups.go`; cascade from the account and the group. Schema: `internal/db/migrations/0326_scim_groups.sql`. |
| `scim_role_grants` | admin roles a directory sync gave | `internal/auth/directoryrole.go`; cascade from the membership. Schema: `internal/db/migrations/0326_scim_groups.sql`. |
| `scim_role_holds` | admin roles held back from a directory sync | cascade from the membership. Schema: `internal/db/migrations/0326_scim_groups.sql`. |
| `scim_users` | which accounts a directory manages | cascade from the account and the workspace. Schema: `internal/db/migrations/0320_scim_users.sql`. |
| `skills` | agent skills (text) of a person, a space or the workspace (creator cleared) | `internal/skills/store.go` on delete; cascade from the account, the space and the workspace. Schema: `internal/db/migrations/0069_skills.sql`. |
| `space_access_requests` | a person's request to join a shared space | `internal/access/requests.go` when an admin dismisses a request; cascade from the membership and the space. Schema: `internal/db/migrations/0136_space_access_requests.sql`. |
| `space_members` | who is in which space, with the role | `internal/access/store.go` on removal; cascade from the account and the space. Schema: `internal/db/migrations/0003_spaces.sql`. |
| `usage_budgets` | a person's spending cap | `internal/budgets/budgets.go`; cascade from the account and the workspace. Schema: `internal/db/migrations/0322_usage_budgets.sql`. |
| `user_identities` | a person's single sign-on identities (issuer and subject) | cascade from the account. Schema: `internal/db/migrations/0034_user_identities.sql`. |
| `user_recovery_codes` | a person's two-factor recovery codes (hashed) | `internal/auth/twofactor.go` when the codes are replaced or two-factor is turned off; cascade from the account. Schema: `internal/db/migrations/0041_two_factor.sql`. |
| `user_totp` | a person's two-factor secret, sealed | `internal/auth/twofactor.go` on disable; cascade from the account. Schema: `internal/db/migrations/0041_two_factor.sql`. |
| `users` | the account: email address, name, password hash, locale | `internal/accountdeletion/accountdeletion.go` `finish`, after the grace period. Schema: `internal/db/migrations/0002_accounts.sql`. |
| `workspace_key_users` | which members may use a workspace key | `internal/vault/shared.go`; cascade from the key and the membership. Schema: `internal/db/migrations/0210_workspace_keys.sql`. |

### `conversation` — removed with their conversation

A conversation is deleted by the purge of its owner (`DeleteOwned`), by the trash expiry, or by the cascade from its workspace; these rows go with it.

| Table | Holds | Deletion path |
|---|---|---|
| `cli_copy_keys` | keys of a conversation's CLI file copies | cascade from the conversation. Schema: `internal/db/migrations/0178_cli_copy_expiry.sql`. |
| `cli_file_copies` | the working copy of a conversation's files for a CLI | `internal/clifiles/store.go`; cascade from the conversation and the node. Schema: `internal/db/migrations/0138_cli_file_copies.sql`. |
| `cli_file_manifest` | file names, hashes and sizes of that working copy | `internal/clifiles/store.go`; cascade from the copy. Schema: `internal/db/migrations/0138_cli_file_copies.sql`. |
| `cli_model_writes` | which turn last wrote a conversation's model | cascade from the conversation. Schema: `internal/db/migrations/0079_cli_model_writes.sql`. |
| `cli_session_history` | CLI session ids a conversation used | cascade from the conversation and the CLI account. Schema: `internal/db/migrations/0192_cli_session_expiry.sql`. |
| `cli_sessions` | the CLI session of a conversation | cascade from the conversation and the CLI account. Schema: `internal/db/migrations/0014_cli_account_slots.sql`. |
| `continue_attempts` | attempts to continue a conversation after a limit | `internal/conversations/attempts.go`; cascade from the conversation. Schema: `internal/db/migrations/0073_continue_attempts.sql`. |
| `conversation_agents` | the snapshot of the saved agent a conversation was started with (name, instructions, skills); its link to the saved agent is cleared when that is deleted | cascade from the conversation. Schema: `internal/db/migrations/0328_agent_profiles.sql`. |
| `conversation_child_files` | files handed to a child conversation | cascade from the child conversation. Schema: `internal/db/migrations/0230_conversation_delegations.sql`. |
| `conversation_children` | the child conversations an agent started (title, prompt, reply, and for a coding agent why it failed or was stopped) | cascade from the parent conversation. Schema: `internal/db/migrations/0159_conversation_children.sql`, `internal/db/migrations/0411_child_coding_turns.sql`, `internal/db/migrations/0419_waiting_since.sql` (when it asked its question). |
| `conversation_file_reads` | the cloud files a conversation's agent read with `read_file`: the reference, the source's name, the modified time the provider reported and when it was retrieved, never a file's name, text or link; at most 1,000 per conversation, the oldest dropped | `internal/conversations/file_reads.go` (the cap); its own batches in the workspace purge (`internal/workspacedeletion/purge.go`); cascade from the conversation. Schema: `internal/db/migrations/0367_conversation_file_reads.sql`. |
| `conversation_delegations` | the agent's delegations to other conversations, with the coding agent account the owner chose for one, its login counter, the start of that message, when it was chosen and why the choice ended | `internal/conversations/delegation.go`; cascade from the conversation. Schema: `internal/db/migrations/0230_conversation_delegations.sql` and `internal/db/migrations/0396_child_coding_accounts.sql`. |
| `conversation_dependencies` | which child conversation waits for which | cascade from the children. Schema: `internal/db/migrations/0159_conversation_children.sql`. |
| `conversation_run_notices` | one record per run of the agent that has ended in a chat its owner wrote in: the runtime's run id, when it ended and was handled, how long it ran, whether it was started by the owner or goes on after a limit, after which message it handed over the browser (the runtime's id), and since when it waits for the owner and when that was closed; no text | `internal/conversations/turn_notices.go`, hourly, 30 days after the run was handled; cascade from the conversation. Schema: `internal/db/migrations/0395_conversation_run_notices.sql`. |
| `conversation_run_state` | per chat, whether a run may still have to be looked at and since when, the last run that was handled, when the chat was last put away or taken back, and when its owner last had the chat in front; no text | kept with the conversation, since the last handled run is what keeps an old one from being told again; cascade from the conversation. Written by `internal/conversations/turn_notices.go` and `internal/notifications/presence.go`. Schema: `internal/db/migrations/0395_conversation_run_notices.sql`. |
| `conversation_suggestions` | pending viewer text and when it was suggested | Consumed on send or dismissal. Removed on loss of access, role change, trash or deletion. See `internal/conversations/suggestions.go` and `internal/db/migrations/0389_conversation_suggestions.sql`, `internal/db/migrations/0419_waiting_since.sql`. |
| `conversation_members` | who a conversation is shared with | `internal/conversations/share.go` when unshared; cascade from the conversation and the account. Schema: `internal/db/migrations/0068_conversation_members.sql`. |
| `conversation_memory_notes` | the notes of the person's [memory](agent-memory.md) a chat started with; a deleted note's text is emptied by a trigger | `internal/memory/memory.go` (the note's delete); cascade from the conversation. Schema: `internal/db/migrations/0397_agent_memory.sql`. |
| `conversation_private_reads` | per chat, whether its agent got text or a copy of files of the owner's private space, or whether that isn't known; no document, name or time | cascade from the conversation. Schema: `internal/db/migrations/0416_conversation_private_reads.sql`. |
| `private_reads_to_settle` | the older chats whose history hasn't been looked at yet for reads of the owner's private space; only their ids | `internal/conversations/settle_private_reads.go`, once the chat was looked at; cascade from the conversation. Schema: `internal/db/migrations/0417_settle_private_reads.sql`. |
| `memory_proposals` | a note the agent proposed; its text goes from this table when the person answers, and stays in the chat's own history, as what the agent wrote there | `internal/memory/memory.go`; cascade from the conversation and the membership, and the pending ones go when the chat is shared or the saved agent they were proposed with is deleted. Schema: `internal/db/migrations/0397_agent_memory.sql`. |
| `conversation_mention_bindings` | which agent a mention was bound to (sender cleared with the account) | cascade from the conversation. Schema: `internal/db/migrations/0104_conversation_mention_bindings.sql`. |
| `conversation_publications` | a published conversation's link (hashed, sealed) and its message snapshot | cascade from the conversation, the owner account and the workspace. Schema: `internal/db/migrations/0220_conversation_publications.sql`. |
| `conversations` | a person's conversations with the agent (the transcript itself is in the agent runtime's database, see below) | `conversations.DeleteOwned` in `internal/conversations/purge.go` at the account purge; `internal/conversations/expiry.go` after the 30 days in the trash; cascade from the workspace. Schema: `internal/db/migrations/0006_conversations.sql`. |
| `skill_folders` | which skills folder a conversation uses | `internal/skills/folders.go`; cascade from the conversation. Schema: `internal/db/migrations/0202_folder_skills.sql`. |

### `space` — removed with their space

A private space is deleted by its owner's purge. A shared space is deleted only after an admin asks ([API](api.md#deleting-a-shared-space)): the scheduled job `space.purge` (`internal/spacedeletion/purge.go`), after the grace period, a backup that started and finished after the request and with no legal hold in force, removes the space's rows in batches, releases the working folders that conversations hold of its files, sets its directory aside and, once the transaction that deletes the space row has committed, removes it; every table below that cascades from the space goes with the space row, and the final transaction also deletes the copies of those working folders (`cli_file_copies`, with their manifests) and the agents that conversations captured from the space's agents (`conversation_agents` with `scope = 'space'`). Until then these rows of a shared space stay for as long as it exists. What a person authored there stays, with the author cleared.

What stays after the purge, on purpose, and why (a test walks every table with a `space_id` and every other column that names a space, and fails on one that is neither removed nor listed):

- The ledgers `space_deletions`, `workspace_deletions` and `legal_holds`: they record that the deletion and the holds happened, by id and generation, and nothing of the space's content.
- `conversation_children`: a child of a conversation is that conversation's content, tied to its generation, and is retired with the conversation; the purge doesn't read or rewrite conversations.
- `conversations.origin_space_id`: the space a conversation was started in, kept as a number with the conversation; nothing resolves it once the space is gone.
- `agent_policies.denied_spaces`: a deny-only list; the entry of a purged space denies nothing and goes with the policy's next save.
- `notifications.ref`: a notification is a reference, rendered when read from what the reader may read then, so a purged space renders nothing.
- `gallery_apps.recommended_space`: a name in the gallery's catalog, not a reference to a space of this server.
- The audit events of the space: the log's own retention applies, and the purge adds `space_deleted` with counts only.
- Backups taken before the purge hold the space until they expire; that is why the purge waits for a backup that started after the request.
- A conversation that already used the space's files may hold text from them in its own messages; that is the conversation's content, kept or deleted with the conversation.

| Table | Holds | Deletion path |
|---|---|---|
| `agent_private_paths` | paths of a space the agent must not read; `set_by` is cleared with the account | `internal/agentprivate/private.go` when a person unmarks one; cascade from the space. Schema: `internal/db/migrations/0134_agent_private_paths.sql`. |
| `app_attachments` | photo attachments of app records (size, type, owner cleared with the account) | `internal/apps/attachments.go` for rows and the sweep of files no row knows (the sweep leaves a space under a [legal hold](#legal-holds) alone); `PurgeUploadsNoting` removes a purged person's unfinished uploads; cascade from the app, the record and the space. Schema: `internal/db/migrations/0156_apps_write_records.sql`. |
| `app_data_source_approvals` | an admin's approval of the data an app reads (requester and decider cleared with the account) | cascade from the app. Schema: `internal/db/migrations/0072_app_data_source_approvals.sql`. |
| `app_effect_cards` | which board card an app effect made | cascade from the app and the record. Schema: `internal/db/migrations/0156_apps_write_records.sql`. |
| `app_gallery_bases` | the gallery template an app was made from | cascade from the app. Schema: `internal/db/migrations/0161_app_gallery_bases.sql`. |
| `app_integration_approvals` | an admin's approval of an app's outside-service contract | cascade from the app (trigger `apps_delete_releases_integration_grants` first releases the grants). Schema: `internal/db/migrations/0052_app_integration_approvals.sql`. |
| `app_message_receipts` | which inbound message made which record | cascade from the app, the record and the integration. Schema: `internal/db/migrations/0156_apps_write_records.sql`. |
| `app_payment_link_latest` | the newest payment link of a record field | cascade from the app and the record. Schema: `internal/db/migrations/0156_apps_write_records.sql`. |
| `app_releases` | published versions of an app's definition (publisher cleared with the account) | cascade from the app; the trigger `app_releases_immutable` only forbids editing a release, and no code deletes one by itself. Schema: `internal/db/migrations/0024_app_releases.sql`. |
| `app_schedules` | an app's timed actions (runner cleared with the account) | `internal/apps/schedules.go`; cascade from the app. Schema: `internal/db/migrations/0075_app_schedules.sql`. |
| `apps` | app definitions (author cleared with the account); a private app goes with its private space | cascade from the space. Schema: `internal/db/migrations/0010_apps.sql`. |
| `boards` | boards, personal ones in a private space (author cleared with the account) | cascade from the space. Schema: `internal/db/migrations/0005_boards.sql`. |
| `card_blockers` | which card blocks which | `internal/boards/store.go`; cascade from the cards. Schema: `internal/db/migrations/0005_boards.sql`. |
| `card_comments` | comments on cards (author cleared with the account) | cascade from the card. Schema: `internal/db/migrations/0005_boards.sql`. |
| `card_labels` | labels on cards | `internal/boards/store.go`; cascade from the card. Schema: `internal/db/migrations/0037_card_due_labels.sql`. |
| `card_links` | links from a card to a conversation or document | `internal/boards/store.go`; cascade from the card. Schema: `internal/db/migrations/0005_boards.sql`. |
| `cards` | cards: title, body, assignee (assignee cleared with the account, author cleared) | cascade from the board. Schema: `internal/db/migrations/0005_boards.sql`. |
| `collection_links` | public links to a record collection (token stored hashed and sealed; creator cleared) | revoking keeps the row, with `revoked_at` set and the sealed token cleared (`internal/publish/collections.go`); cascade from the collection and the space. Schema: `internal/db/migrations/0154_collection_links.sql`. |
| `document_comments` | comments on documents (author cleared with the account) | cascade from the thread. Schema: `internal/db/migrations/0135_document_comments.sql`. |
| `document_pins` | pinned documents of a space | `internal/docpins/pins.go`; cascade from the space. Schema: `internal/db/migrations/0137_document_pins.sql`. |
| `document_removals` | a log of removed document paths, which ends published links | cascade from the space. Schema: `internal/db/migrations/0080_publications.sql`. |
| `document_threads` | comment threads on documents (author cleared with the account) | cascade from the space. Schema: `internal/db/migrations/0135_document_comments.sql`. |
| `home_defaults` | a shared space's default Home placements (setter cleared with the account) | `internal/apps/home.go`; cascade from the space and the app. Schema: `internal/db/migrations/0027_home_widgets_pins.sql`. |
| `integration_ref_attempts` | the idempotency keys of a payment link | cascade from the ref. Schema: `internal/db/migrations/0054_payment_links.sql`. |
| `integration_ref_duplicates` | duplicate payments recorded against a ref | cascade from the ref. Schema: `internal/db/migrations/0055_payment_events.sql`. |
| `integration_refs` | the reference of a payment link made for an app record | `internal/integrations/paymentlink.go`; cascade from the app and the record. Schema: `internal/db/migrations/0156_apps_write_records.sql`. |
| `integration_sends` | the ledger of messages an app sent | `internal/sendledger/ledger.go`; cascade from the app and the record. Schema: `internal/db/migrations/0156_apps_write_records.sql`. |
| `integration_spaces` | which spaces an integration may be used in (allower cleared with the account) | `internal/integrations/store.go`; cascade from the space and the integration. Schema: `internal/db/migrations/0047_integrations.sql`. |
| `publication_domains` | custom domains of a published page | `internal/publish/domain.go`; cascade from the publication. Schema: `internal/db/migrations/0261_publication_options.sql`. |
| `publication_form_notices` | rate marks of a published form's notices | `internal/publish/form.go`; cascade from the publication. Schema: `internal/db/migrations/0118_public_form_daily_cap.sql`. |
| `publication_snapshots` | the text, files and assets of a published page | `internal/publish/store.go` when withdrawn, except in a space under a [legal hold](#legal-holds), where the release of the last hold deletes it (`internal/legalholds/release.go`); cascade from the publication. Schema: `internal/db/migrations/0080_publications.sql`. |
| `publications` | published links (token hashed and sealed, publisher cleared with the account) | cascade from the space; a withdrawn one keeps its row with `revoked_at` and loses its snapshot (`internal/publish/store.go`), kept until the release in a held space. Schema: `internal/db/migrations/0080_publications.sql`. |
| `record_collection_history` | history of a collection's declaration (actor cleared) | cascade from the collection. Schema: `internal/db/migrations/0146_record_collections.sql`. |
| `record_collections` | record-store collections (creator cleared) | cascade from the space and the app. Schema: `internal/db/migrations/0146_record_collections.sql`. |
| `search_embedding_consent` | a space's consent to send text to an embeddings endpoint (giver cleared) | `internal/search/embed.go`; cascade from the space and the provider account. Schema: `internal/db/migrations/0007_search.sql`. |
| `space_retention` | a shared space's own window for deleted records, shorter than the server's (days, version, who and when) | `internal/spaceretention/retention.go` sets and clears it, never deletes it; cascade from the space and the workspace; the admin who changed it is cleared by the account purge. Schema: `internal/db/migrations/0355_space_retention.sql`. |
| `space_retention_passes` | up to which version of a shared space's retention window a cleanup ran to its end, to bound the first cleanup under a new window; no personal data | `internal/retention/spaces.go` raises it once a cleanup of deleted records ran to its end, never deletes it (triggers refuse a replace, a delete and a step back); cascade from the space. Schema: `internal/db/migrations/0357_space_retention_passes.sql`. |
| `spaces` | spaces: a person's private one and the shared ones | `DELETE FROM spaces WHERE owner_id` at the account purge in `internal/accountdeletion/accountdeletion.go`; `internal/spacedeletion/purge.go` deletes a shared space after an admin's request and its grace period (`space_deletions`); cascade from the workspace. Schema: `internal/db/migrations/0003_spaces.sql`. |
| `whiteboard_image_links` | which whiteboards an image belongs to, by the document's path, and whether a version in the history has it; no personal data | cascade from the image. Schema: `internal/db/migrations/0377_whiteboard_images.sql`. |
| `whiteboard_images` | the images of whiteboards: type, size, dimensions, hash and time, with the bytes in the space's directory | `internal/whiteboard/images.go`, hourly: an image no version in the history, no unsaved edit and no open board needs, a week after its upload, and an upload that broke off after a day (`internal/whiteboard/folders.go`: a file without a row gets one again and leaves the same way; a half-written file, or one that isn't an image and that nothing names, after a day), never in an archived space or one under a [legal hold](#legal-holds); cascade from the space. Schema: `internal/db/migrations/0377_whiteboard_images.sql`. |
| `whiteboard_ops` | the unsaved edits of a live whiteboard | `internal/whiteboard/whiteboard.go` after each committed snapshot; cascade from the board. Schema: `internal/db/migrations/0077_whiteboards.sql`. |
| `whiteboards` | the state of each whiteboard of a space (editor cleared) | cascade from the space. Schema: `internal/db/migrations/0077_whiteboards.sql`. |

### `workspace` — removed with their workspace

Settings and records of a workspace. They go by an admin's own change, or by the schema's cascade when the purge of a deleted workspace ([API](api.md#the-purge-of-a-deleted-workspace)) deletes the workspace row.

| Table | Holds | Deletion path |
|---|---|---|
| `agent_policies` | the workspace's agent policy (denied tool classes, model list); `updated_by` is cleared with the account | cascade from the workspace; an admin replaces it in `internal/agentpolicy/http.go`. Schema: `internal/db/migrations/0311_agent_policy.sql`. |
| `agent_policy_group_models` | a directory group's model allow-list | `internal/agentpolicy/groups.go` on an admin's change; cascade from the group. Schema: `internal/db/migrations/0332_agent_policy_group_models.sql`. |
| `cli_shared_accounts` | a workspace's shared CLI accounts (the API key is sealed; creator cleared with the account) | `internal/cliaccounts/shared.go` on an admin's delete; cascade from the workspace. Schema: `internal/db/migrations/0015_cli_shared_accounts.sql`. |
| `cli_workspace_modes` | a workspace's default mode for shared CLI accounts | cascade from the workspace. Schema: `internal/db/migrations/0015_cli_shared_accounts.sql`. |
| `dictation_settings` | a workspace's speech-to-text settings and sealed API key | cascade from the workspace. Schema: `internal/db/migrations/0018_dictation_local_default.sql`. |
| `directory_connections` | the Google directory connection (client secret and refresh token sealed) | `internal/directory/service.go` on disconnect; cascade from the workspace. Schema: `internal/db/migrations/0324_directory_connections.sql`. |
| `integration_cursors` | where the mailbox poller stopped | cascade from the integration. Schema: `internal/db/migrations/0105_imap_cursors.sql`. |
| `integration_mailbox_refusals` | a mailbox poll refusal marker | `internal/integrations/mailbox_notice.go` and `internal/integrations/messages_poll.go`; cascade from the integration. Schema: `internal/db/migrations/0107_mailbox_refusals.sql`. |
| `integration_mailbox_stalls` | the UID of the message a mailbox's polls can't get past, and how many polls in a row | `internal/integrations/messages_poll.go`, at the next poll that saves its position; cascade from the integration. Schema: `internal/db/migrations/0379_mailbox_stalls.sql`. |
| `integration_secrets` | an integration's sealed credentials | `internal/integrations/store.go`; cascade from the integration. Schema: `internal/db/migrations/0081_integration_secret_names.sql`. |
| `integrations` | a workspace's connections to outside providers | `internal/integrations/store.go` on an admin's delete; cascade from the workspace. Schema: `internal/db/migrations/0047_integrations.sql`. |
| `invites` | invitations (the invitee's email address, role) | `internal/auth/store.go` on revoke, `internal/auth/organization_admin.go`, and the purge removes those to the deleted address in `internal/accountdeletion/accountdeletion.go`; an accepted or expired one is swept 30 days after it ended by `internal/auth/ended.go`; cascade from the workspace. Schema: `internal/db/migrations/0002_accounts.sql`. |
| `legal_hold_releases` | one row per released hold: the moment of the release, the time before which what it covered may go in the first sweep, and when a sweep ran to its end | `internal/legalholds/release.go` writes it in the release's transaction; `retention.EndReleases` (the audit sweep and the apps' deleted-record purge) only sets `ended_at`; never deleted, kept with the hold's ledger row, cascade from the workspace. Schema: `internal/db/migrations/0356_legal_hold_releases.sql`. |
| `legal_holds` | legal holds on a shared space or an audit-log range, with a short label; never deleted by a sweep, a released hold stays as a ledger row | `internal/legalholds/holds.go` places and releases, never deletes; cascade from the workspace; the admins who placed or released it are cleared by the account purge. Schema: `internal/db/migrations/0350_legal_holds.sql`. |
| `organization_workspaces` | which workspaces belong to the organization | `internal/auth/organization.go` when a workspace leaves; cascade from the workspace. Schema: `internal/db/migrations/0312_organizations.sql`. |
| `scim_group_roles` | a directory group's workspace role | `internal/scimgroups/mappings.go`; cascade from the group. Schema: `internal/db/migrations/0326_scim_groups.sql`. |
| `scim_group_spaces` | a directory group's shared spaces and roles | `internal/scimgroups/mappings.go`; cascade from the group and the space. Schema: `internal/db/migrations/0326_scim_groups.sql`. |
| `scim_groups` | directory groups (display names) | `internal/scimgroups/groups.go`; cascade from the workspace. Schema: `internal/db/migrations/0326_scim_groups.sql`. |
| `scim_tokens` | the workspace's SCIM token, sealed | `internal/scim/token.go` on revoke; cascade from the workspace. Schema: `internal/db/migrations/0310_scim_tokens.sql`. |
| `search_settings` | which embeddings account a workspace searches with (setter cleared) | `internal/search/embed.go`; cascade from the workspace and the provider account. Schema: `internal/db/migrations/0007_search.sql`. |
| `setup_checklist_dismissed` | that an admin dismissed the first-run checklist (who cleared) | `internal/checklist/checklist.go`; cascade from the workspace. Schema: `internal/db/migrations/0039_setup_checklist.sql`. |
| `setup_checklist_skipped` | steps an admin skipped, the optional starter pack step included (who cleared) | `internal/checklist/checklist.go`; cascade from the workspace. Schema: `internal/db/migrations/0039_setup_checklist.sql`, rebuilt for the starter pack step by `0364_checklist_starter_pack.sql`. |
| `space_deletions` | admins' requests to delete a shared space (the space by id and generation, who asked, when, the date a purge may start, whether it was archived before, and its state: requested, then cancelled, or purging and purged); a ledger row stays after a cancel or the purge, and the admins who asked or cancelled are cleared by the account purge | `internal/spacedeletion/spacedeletion.go` requests and cancels, `internal/spacedeletion/purge.go` moves it to purging and purged and records what the purge waits for (`purge_blocked`, migration 0354); never deleted; cascade from the workspace. Schema: `internal/db/migrations/0353_space_deletions.sql`, `0354_space_purge.sql`. |
| `speech_settings` | a workspace's text-to-speech settings and sealed API key | cascade from the workspace. Schema: `internal/db/migrations/0083_speech.sql`. |
| `starter_pack_applications` | the starter packs an admin applied to a workspace: the bundled pack's id and version, the language, who applied (cleared by the account purge), when, whether the apply is running or finished, and closed counts of what it made; ids and counts only, no name or text | `internal/starterpacks` reads it for the preview and the apply writes it, and `internal/checklist` asks only whether the workspace has a finished one; a trigger refuses a change to a finished row except clearing who applied, an insert that names an existing id (so `INSERT OR REPLACE` can't rewrite one) and a delete while the workspace exists; cascade from the workspace. Schema: `internal/db/migrations/0363_starter_packs.sql`. |
| `starter_pack_items` | the objects a starter pack made in a workspace, by the pack's item key, kind and object id with the generation of the space it is in; ids and keys only, no name, text or glossary term; it names no object by a foreign key, so an archived or deleted object leaves its row, which is how the preview says "removed" and never makes the item again | `internal/starterpacks` reads it for the preview and the apply writes it; a trigger refuses any update, an insert of an existing workspace, pack and item key (so `INSERT OR REPLACE` can't rewrite one) and a delete while the workspace exists; cascade from the application and the workspace. Schema: `internal/db/migrations/0363_starter_packs.sql`. |
| `usage_group_budgets` | a directory group's spending cap | `internal/budgets/groups.go`; cascade from the group and the workspace. Schema: `internal/db/migrations/0331_usage_group_budgets.sql`. |
| `usage_price_versions` | a workspace's price table versions (never edited) | cascade from the workspace; a trigger only forbids editing a version, and no code deletes one by itself. Schema: `internal/db/migrations/0313_usage_prices.sql`. |
| `usage_prices` | the prices of one version | cascade from the version and the workspace; a trigger only forbids editing a price, and no code deletes one by itself. Schema: `internal/db/migrations/0313_usage_prices.sql`. |
| `adoption_settings` | a workspace's smallest group size for the adoption report: one number, no person | `internal/adoption/settings.go` changes it in place and never deletes it; cascade from the workspace. Schema: `internal/db/migrations/0362_adoption_settings.sql`, rebuilt by `0370_adoption_floor_five.sql` (floor 5, the minutes per turn dropped). |
| `workspace_audit_retention` | a workspace's own window for its audit events, shorter than the server's (days, version, who and when) | `internal/auditretention/retention.go` sets and clears it, never deletes it (triggers refuse a replace and a delete); cascade from the workspace; the admin who changed it is cleared by the account purge. Schema: `internal/db/migrations/0359_workspace_audit_retention.sql`. |
| `workspace_audit_retention_passes` | up to which version of a workspace's audit window a sweep ran to its end, to bound the first sweep under a new window; no personal data | `internal/retention/workspaces.go` raises it once an audit sweep ran to its end, never deletes it (triggers refuse a replace, a delete and a step back); cascade from the workspace. Schema: `internal/db/migrations/0359_workspace_audit_retention.sql`. |
| `workspace_keys` | a workspace's shared tool keys, sealed | `internal/vault/shared.go` on an admin's delete; cascade from the workspace. Schema: `internal/db/migrations/0210_workspace_keys.sql`. |
| `workspaces` | the workspace itself | `internal/workspacedeletion/purge.go` deletes it in the transaction that records the purge, after the operator's request, the grace period, a newer successful backup and with no legal hold in force; never the setup workspace. Schema: `internal/db/migrations/0002_accounts.sql`. |

### `sweep` — removed by a sweep or an expiry

Rows with a window. The window and the file that applies it are in each row.

| Table | Holds | Deletion path |
|---|---|---|
| `agent_activity_daily` | per-person daily counters of tool calls, policy refusals, approvals and cloud file uses (by provider only) | `internal/agentactivity/record.go` `Sweep`, 400 days; also cascades with the account and the workspace. |
| `agent_tool_approvals` | a person's tool-call approval requests (tool name, argument hash, short summary) | `internal/toolapproval/store.go` `pruneQuery` by expiry; also cascades with the account, the conversation and the workspace. |
| `agent_usage_daily` | daily token counts by person, workspace, engine and model | `internal/usage/retain.go` `Sweep` hourly, in batches, for rows older than 400 days; `recordTxAt` in `internal/usage/usage.go` also prunes the recording person's own; cascades with the account. |
| `agent_usage_turns` | ids of turns already counted, so a turn counts once | `internal/usage/retain.go` `Sweep`, same schedule and window as `agent_usage_daily`; cascades with the account. |
| `app_effects` | the outbox of an app's effects (payload, result) | `internal/apps/outbox.go` `purge`: done effects after 30 days, any after 90; a purged person's pending and running effects in `internal/accountdeletion/accountdeletion.go`. |
| `app_operations` | the receipts of record operations, which make a retried write safe | `internal/apps/outbox.go` `purge`, 30 days and no effect still hangs on it. |
| `audit_events` | the audit log: who did what to what, with the client address | `internal/audit/audit.go` `Sweep` by the retention (365 days by default, `off` allowed, or the shorter window of its workspace, `workspace_audit_retention`; events inside an in-force audit-range [legal hold](#legal-holds) of their workspace, and a hold's own events while it is in force, are skipped); `internal/audit/erase.go` clears the actor, the address, the login's id and the chat's id of a purged account; cascade from the workspace. |
| `desktop_sign_ins` | the one-time code that signs the desktop app in (a keyed hash, the app's challenge, an expiry) | `internal/auth/desktop.go` removes it when used, and expired ones at each approval; `internal/auth/ended.go` sweeps expired ones hourly; cascade from the browser's session. Schema: `internal/db/migrations/0383_desktop_sign_ins.sql`. |
| `email_deliveries` | the send state of each notification email | `internal/notifications/push.go` `purge`, 7 days; cascade from the notification. |
| `integration_event_notices` | a notice owed to admins about a failed event | `internal/integrations/events.go` `sendEventNotices` removes a notice once it is sent; cascade from the event. |
| `integration_events` | webhook events from payment providers (no raw body kept) | `internal/integrations/events.go` `purgeEvents`: applied or ignored after 30 days, failed after 90; cascade from the integration. |
| `integration_messages` | inbound messages (sender address and name, subject, body, attachments) | `internal/integrations/messages.go` `purgeMessages`: applied or ignored after 30 days, others after 90; cascade from the integration. |
| `login_challenges` | a half-done two-factor login | `internal/auth/twofactor.go` removes expired ones whenever a new challenge is made, and a used or failed one; cascade from the account. |
| `node_jobs` | commands the agent ran on a paired computer (command text, output tail) | `internal/nodes/jobs_check.go` `reconcileJobs`, 30 days after the job ended, and with its node when `internal/nodes/sweep_removed.go` `SweepRemoved` deletes it 30 days after the computer was removed; cascade from the account, the node and the conversation. |
| `node_pairings` | one-time pairing codes (hashed) | `internal/nodes/sweep.go` and `internal/nodes/service.go` `Prune` when expired; cascade from the account. |
| `notification_email_ledger` | which notification mails were submitted to the relay | `internal/notifications/push.go` `purge`, 7 days; cascade from the account. |
| `notifications` | a person's inbox: references to what happened | `internal/notifications/push.go` `purge`: read ones after 90 days, any after 180, and only the newest 500 per person and workspace; cascade from the account and the workspace. |
| `purge_cleanups` | steps of an account purge still owed (agent runtime, CLI worker, browser) | `internal/accountdeletion/cleanup.go` removes a step when it is done; it has no foreign key, so a stuck step stays visible. |
| `push_deliveries` | the send state of each web push | `internal/notifications/push.go` `purge`, 7 days; cascade from the notification and the subscription. |
| `record_history` | one row per write of a record, with the data as it was (actor cleared) | `internal/recordstore/retention.go` with its record's deletion window, and the cap of 500 versions in `internal/recordstore/attribution.go` (neither removes anything of a space under a [legal hold](#legal-holds)); cascade from the collection. |
| `records` | the rows of apps and the record store (creator and editors cleared) | `internal/recordstore/retention.go` and `internal/apps/retention.go` remove a deleted record after the window (90 days by default, `off` allowed, or the shorter window of its shared space, `space_retention`; a record of a space under a [legal hold](#legal-holds) is skipped); cascade from the collection. |
| `retention_transitions` | the moment a shorter retention was saved, to bound its first sweep; no personal data | `internal/retention/retention.go` deletes it once a sweep ran to its end. A shared space's own window has its bound in `space_retention_passes`. |
| `routine_agent_calls` | agent calls counted for a routine's breaker | `internal/routines/guard.go` drops those older than 24 hours; cascade from the routine. |
| `scheduled_jobs` | timed work with its payload of ids, including personal chat reminders | `internal/schedule/schedule.go` `purge`: done or failed jobs after 7 days and cascade from the account, the space and the workspace. Chat reminders also end on unsharing, trash, conversation deletion, account disablement or membership loss (migration 0391). |
| `sessions` | login sessions (token hashed, browser, system, last use, and the login that made it) | `internal/auth/store.go` removes every expired one at each new login, and one on sign-out; `internal/auth/sessions.go` revoke; `internal/auth/agent_browser_logins.go` one found in the agent's browser, with the logins and tokens made with it; cascade from the account. |
| `unattended_early_stops` | a stop that came before its coding agent turn was recorded: the turn's id and the time | `internal/unattended/ledger.go` `TakeEarlyStop`, in the transaction that claims the turn, `internal/cliaccounts/unattended_stops.go` `dropEarlyStop`, when the turn turns out to be an ordinary one, and with the conversation (cascade): a turn can be sent again after any time the server was away, so no age makes it safe to remove. Schema: `internal/db/migrations/0404_unattended_turns.sql`. |
| `unattended_gone_stops` | the stop owed to a CLI worker that comes back after its coding agent turns were declared gone: the turn's id, the owner's id and the worker's name for them, and two times | `internal/cliaccounts/gone.go` `StopGone`, once the worker confirms that the turn is over. It stays while no worker does, also after the account or the workspace is gone, since a process may still have to be stopped, and it holds back no purge. Schema: `internal/db/migrations/0409_gone_worker_turns.sql`. |
| `unattended_turns` | the coding agent turns that started without their owner present, and the waits for a usage limit between them: ids, the CLI, model and account chosen, state, a hash of the submission and a closed stop reason, never a prompt or reply | `internal/unattended/ledger.go` `Sweep`, once the turn ended and its conversation is gone, and with the conversation, account or workspace once it ended: the row is what keeps the same work from running again, so it stays as long as the conversation it can be submitted from; a row whose turn the worker hasn't confirmed as ended is a stop that is still owed and stays, and it keeps a workspace's purge waiting, until the operator [declares the turns of a removed worker gone](install.md#when-the-cli-worker-is-gone-for-good). Schema: `internal/db/migrations/0404_unattended_turns.sql` and `0412_routine_limit_waits.sql`. |
| `usage_budget_alerts` | which budget notices a person got in a month | `internal/budgets/alerts.go`, 400 days; cascade from the account and the workspace. |
| `usage_budget_reservations` | a turn's held share of a person's budget | `internal/budgets/budgets.go` `sweepExpired`; cascade from the account and the workspace. |
| `usage_invoices` | an admin's entered provider invoice totals by month and engine | `internal/usageinvoices/retention.go` removes months before the usage retention; cascade from the workspace. |

### `manual` — removed only by an operator or admin's own action

No automatic rule; the operator or an admin deletes the row.

| Table | Holds | Deletion path |
|---|---|---|
| `managed_oauth_credential` | the server's credential for the managed sign-in broker, sealed | `internal/managedcred/store.go` on the operator's delete. |
| `server_settings` | the operator's server settings, some sealed | `internal/serversettings/update.go` when the operator resets one. |
| `server_branding` | the public name and the five PNG sizes | One row for the server. `internal/serversettings/branding.go` overwrites every size on replacement. Resetting restores the default name and clears the images. |
| `sso_providers` | the operator's sign-in providers (client secret sealed) | `internal/auth/ssostore.go` when the operator removes one. |

### `derived` — derived from content, and follows it

An index or queue rebuilt from its source. It is removed when its source row is, in the same cascade or by the sync in the row's file.

| Table | Holds | Deletion path |
|---|---|---|
| `removals_outbox` | the removals waiting to be written to the removals log (ids, a kind and a time: a member removed, an account disabled, an account's deletion requested or purged, a shared-space member removed), filled by triggers | the server's commit hook (`internal/removals/outbox.go`, `Recorder.BeforeCommit`) writes the rows to the log and deletes them in the transaction that made them; a row a writer outside the server left is written and deleted at the next start and within 30 seconds after (`internal/removals/start.go`); a restore deletes what its replay made (`internal/removals/replay.go`). Schema: `internal/db/migrations/0371_removals_outbox.sql`. |
| `search_card_fts` | the words of cards and their comments, for search | `internal/search/cards.go` and the trigger `search_cards_fts_delete`. Schema: `internal/db/migrations/0042_search_cards.sql`. |
| `search_card_queue` | cards waiting to be indexed | `internal/search/cards.go`; cascade from the card. Schema: `internal/db/migrations/0042_search_cards.sql`. |
| `search_cards` | which cards are indexed | `internal/search/cards.go`; cascade from the card. Schema: `internal/db/migrations/0042_search_cards.sql`. |
| `search_chunks` | document chunks and their embedding vectors | `internal/search/embed.go` and `internal/search/sync.go`; cascade from the indexed document. Schema: `internal/db/migrations/0007_search.sql`. |
| `search_conversation_fts` | the words of a person's conversations, for search | `internal/search/conversations.go` and the trigger `search_conversations_fts_delete`. Schema: `internal/db/migrations/0046_search_records_conversations.sql`. |
| `search_conversation_queue` | conversations waiting to be indexed | `internal/search/conversations.go`; cascade from the conversation. Schema: `internal/db/migrations/0046_search_records_conversations.sql`. |
| `search_conversation_revisions` | which revision of a conversation was indexed | cascade from the conversation. Schema: `internal/db/migrations/0046_search_records_conversations.sql`. |
| `search_conversations` | which conversations are indexed | `internal/search/conversations.go`; cascade from the conversation. Schema: `internal/db/migrations/0046_search_records_conversations.sql`. |
| `search_docs` | the text and title of every document, a copy of the git content | `internal/search/sync.go` when the document changes or goes; cascade from the space. Schema: `internal/db/migrations/0061_space_generation.sql`. |
| `search_fts` | the words of documents, for search | `internal/search/sync.go` and the trigger `search_docs_fts_delete`. Schema: `internal/db/migrations/0011_search_unspaced_scripts.sql`. |
| `search_record_fts` | the text values of app records, for search | `internal/search/records.go` and the trigger `search_records_fts_delete`. Schema: `internal/db/migrations/0046_search_records_conversations.sql`. |
| `search_record_queue` | records waiting to be indexed | `internal/search/records.go`; cascade from the record. Schema: `internal/db/migrations/0156_apps_write_records.sql`. |
| `search_records` | which records are indexed | `internal/search/records.go`; cascade from the record. Schema: `internal/db/migrations/0156_apps_write_records.sql`. |
| `search_spaces` | how far a space is indexed | `internal/search/sync.go`; cascade from the space. Schema: `internal/db/migrations/0007_search.sql`. |

### `kept` — kept for ever

No personal data, or a counter that must never go back; the reason is in each row.

| Table | Holds | Deletion path |
|---|---|---|
| `app_ids` | the highest app id ever issued, so an id is never given twice; no personal data | nothing deletes it. Schema: `internal/db/migrations/0115_app_ids.sql`. |
| `cli_account_generations` | the counter that gives each CLI account a generation; no personal data | nothing deletes it (triggers forbid lowering it). Schema: `internal/db/migrations/0120_node_cli_turns.sql`. |
| `cli_installation` | this server's random installation id; no personal data | nothing deletes it (the trigger `cli_installation_kept` forbids changing it). Schema: `internal/db/migrations/0062_cli_identity.sql`. |
| `cli_worker_history` | which kinds of CLI worker ever ran here; the purge's container step relies on it; no personal data | nothing deletes it. Schema: `internal/db/migrations/0059_cli_worker_history.sql`. |
| `conversation_purge_floor` | the highest id of a deleted conversation, whichever way it was deleted, so an id is never given twice; no personal data | nothing deletes it. Schema: `internal/db/migrations/0163_conversation_ids.sql`; the trigger `conversations_keep_purged_id` raises it (`0386_conversation_ids_retired.sql`). |
| `gallery_apps` | the operator's app catalog (public templates) | replaced as a whole by the next verified refresh in `internal/gallery/gallery.go`; no personal data. Schema: `internal/db/migrations/0082_app_gallery.sql`. |
| `gallery_pending` | the operator's staged catalog settings | `internal/gallery/switch.go` clears it when the staging is consumed; no personal data. Schema: `internal/db/migrations/0132_gallery_switch.sql`. |
| `gallery_refresh` | the last catalog refresh's error code | overwritten by each refresh in `internal/gallery/gallery.go`; no personal data. Schema: `internal/db/migrations/0087_app_gallery_refresh.sql`. |
| `gallery_skills` | the operator's skill catalog (public text) | replaced by the next verified refresh in `internal/gallery/gallery.go`; no personal data. Schema: `internal/db/migrations/0092_gallery_skills.sql`. |
| `gallery_state` | the catalog's signature state | overwritten by each refresh in `internal/gallery/gallery.go`; no personal data. Schema: `internal/db/migrations/0082_app_gallery.sql`. |
| `installed_release_texts` | the release notes text of installed versions (public) | cascade from the release; no personal data. Schema: `internal/db/migrations/0181_release_notes.sql`. |
| `installed_releases` | the versions this server ran (public) | nothing deletes it; no personal data. Schema: `internal/db/migrations/0181_release_notes.sql`. |
| `instance` | the server's creation time | nothing deletes it; no personal data. Schema: `internal/db/migrations/0001_instance.sql`. |
| `integration_shared_secrets` | keyed fingerprints that stop one webhook secret serving two integrations; no secret and no person | nothing deletes it, on purpose: a forgotten fingerprint would let a shared secret serve again. Schema: `internal/db/migrations/0053_integration_events.sql`. |
| `membership_generation_counter` | the counter that gives each membership a generation; no personal data | nothing deletes it. Schema: `internal/db/migrations/0143_membership_generation.sql`. |
| `organization_defaults` | the organization's defaults for new workspaces; no personal data | cascade from the organization; the organization is never deleted by code. Schema: `internal/db/migrations/0321_organization_defaults.sql`. |
| `organizations` | the server's one organization (its name) | nothing deletes it. Schema: `internal/db/migrations/0312_organizations.sql`. |
| `push_vapid` | the server's push key pair, the private half sealed; no personal data | nothing deletes it. Schema: `internal/db/migrations/0032_notifications.sql`. |
| `schema_migrations` | the migrations applied, with checksums; no personal data | nothing deletes it. Schema: `internal/db/migrations/0001_instance.sql`. |
| `space_generations` | the counter that gives each space a generation; no personal data | nothing deletes it (triggers forbid lowering it). Schema: `internal/db/migrations/0061_space_generation.sql`. |
| `user_ids` | every user id ever issued, so an id is never given twice; no personal data | nothing deletes it. Schema: `internal/db/migrations/0050_account_deletion.sql`. |
| `workspace_deletions` | the operator's requests to delete a whole workspace (the workspace by id and creation time, who asked, when, the date a purge may start, and its state: requested, then cancelled, or purging and purged, and what the purge waits for, and the counts of what its batches removed, `purge_removed`); while one is requested or purging the workspace is suspended. It names the workspace without a foreign key, so the row outlives it; the operator who asked or cancelled is cleared by the account purge and nothing else of a person is in it | `internal/workspacedeletion/workspacedeletion.go` requests and cancels and `internal/workspacedeletion/purge.go` moves it to purging and purged and records what the purge waits for (`purge_blocked`, migration 0360) and what its batches removed (`purge_removed`, migration 0361); nothing deletes it, and a trigger refuses a delete while the workspace exists. Schema: `internal/db/migrations/0358_workspace_deletions.sql`, `0360_workspace_purge.sql`, `0361_workspace_purge_counts.sql`. |

## Adding a table

Add the migration, then a row in the section that says how its rows go, and run
`go test ./internal/db -run TestEveryTableHasADeletionRule`. Pick the rule first: if a table holds a
person's content, say what the account purge does to it; if it has a window, put the sweep in the file the
row cites; if it is kept for ever, say why no rule is needed. A table that holds user content with no
rule is a gap in the privacy notice, not a detail.

