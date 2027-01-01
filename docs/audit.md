# The audit log

The server keeps a log of security and admin actions: who did what to which thing, when, and
from which address. It answers "who removed this member?", "who changed the model provider?"
and "did someone try to guess a password?" after the fact. Before it, such events only went to
the server's log, which nobody could search by workspace and which rotates away.

This page is about what is recorded and how, and who may read it. Admins read their workspace's
log in Settings, under Audit log, or through `GET /api/workspaces/{workspace}/audit`
([api.md](api.md#audit-log)); see [Reading the log](#reading-the-log).

## What an event holds

Each event is one row of `audit_events` (`internal/db/migrations/0036_audit_events.sql`):

| Column | What |
|---|---|
| `at` | when, UTC, to the millisecond |
| `workspace_id` | the workspace the event belongs to; empty for one that belongs to none (a login, a password change, a personal provider account) |
| `actor_id` | the user who did it; empty for an anonymous attempt (a login to an account that doesn't exist, a refused single sign-on) or once that user is deleted (`actor_deleted` then says which) |
| `actor_kind` | `user` for an event a person (or an anonymous attempt) caused, `provisioning` for one a directory sync caused ([SCIM](scim.md#audit-actions)): the provisioning client is no person, so such an event has no `actor_id`, and the web app shows it as made by the identity provider's provisioning |
| `actor_deleted`, `target_deleted` | 1 when the actor's account, or the account the event is about, was [deleted](#deleted-accounts) |
| `action` | a stable snake_case code, from the table below |
| `target_type`, `target_id`, `target_created_at` | what it was done to: a `user`, `invite`, `space`, `conversation`, `access_token`, `provider_account`, `shared_cli_account`, `agent_profile`, `integration`, `skill`, `organization` or `workspace`, and when that object was created (see below) |
| `details` | a small JSON of facts the action declares: a role before and after, the names of the fields that changed, a provider's host. For shared skills and team or company agent profiles, the log includes the short name. It omits titles, descriptions and instructions. |
| `client_addr` | the address the request came from, found as the login limits find it (the direct peer, or the client behind a [trusted proxy](install.md)); empty for an event with no request |
| `session` | the internal id of the login the event was made with, or of the login that made the access token it was made with; empty for an event from before migration 0407, one with no login (a background job, a login itself), and `access_token_used`. No route or export returns it. It only finds what a sign-in that was [ended in the agent's browser](agent-browser.md#what-the-person-is-told) had done, for the person themselves; it is cleared with the account |
| `conversation_id` | the chat a `conversation_permissions_changed` event is about; empty for every other action and for an event from before migration 0410. No admin view, export or log line has it: a workspace's admins read who changed the permission, not in which chat. Only the person's own report of a sign-in that was [ended in the agent's browser](agent-browser.md#what-the-person-is-told) uses it, to open the chat while they still can. An id is never given to another chat, and it is cleared with the account |

A workspace's events are deleted with it. An index serves the log of one workspace, newest
first.

### Which object an event is about

SQLite hands the id of a deleted row to the next one inserted when the row had the highest id,
and several of these tables work that way (a provider account, a shared CLI account, an access
token, an invite, a space…). So a retained event's `target_id` alone can later point at another
object. Each event carries the target's own `created_at` as `target_created_at`: the object an
event is about is the one with the same type, id **and** creation time. It is read from the
target when the event is recorded, or, when the action deletes the target, from the delete itself
(`RETURNING created_at`), so it is the same value in both cases. The creation time is a
timestamp to the millisecond and is not secret; it needs no change to the tables of the objects.
It is empty only when the target had no row to read. Two objects with one id made in the same
millisecond could not be told apart, which needs a delete and a create within a millisecond.

## What is recorded

| Action | When | Workspace | Target | Details |
|---|---|---|---|---|
| `setup_completed` | first-run setup | the new one | workspace | |
| `login_succeeded` | a password login: with two-factor login on, once its code is given (the password alone makes a challenge, which is not a login) | | user | `method` |
| `login_failed` | a wrong password, or an account with no password or that doesn't exist, or a right password for a disabled account, or a wrong code at the second step of a login | | user, if it exists | `method`, `reason` (`wrong_code` for the second step, `account_disabled` for a disabled account; the account is the target; no actor, since whoever typed isn't known to be its owner) |
| `session_revoked` | a user signs out one of their other sessions from Settings | | user | |
| `other_sessions_revoked` | a user signs out all their other sessions (none ended records nothing) | | user | `logins_ended` |
| `agent_browser_login_ended` | the agent browser was about to act while signed in to this server, so that login was ended ([agent-browser.md](agent-browser.md#the-server-itself-is-out-of-reach)); one event per login, the actor being the person the agent works for | | the login's user | `desktop_logins_ended` and `access_ended`: how many desktop app logins and access tokens (assistants' included) made with it ended too; each token is also an `access_token_revoked` in its workspace, with the same actor, who may not be a member there when the login was another person's |
| `logout` | logging out of a live session: one that has expired is no logout, and records nothing | | user | |
| `password_changed` | a user changes their own password | | user | |
| `password_change_failed` | the current password was wrong | | user | |
| `password_reset_created` | an admin or the host operator makes a reset link | the admin's, or none for the host command | the account | The host command records no client address. |
| `password_reset_used` | a reset link sets a password | | user | |
| `two_factor_enabled` | a user confirms their [two-factor login](api.md#two-factor-login) with a code | | user | |
| `two_factor_disabled` | a user turns it off, with their password and a code | | user | |
| `two_factor_recovery_codes_replaced` | a user makes new recovery codes | | user | |
| `two_factor_cleared` | an admin clears a member's, who lost both their app and their recovery codes | the admin's | the member | |
| `two_factor_requirement_changed` | an admin turns a workspace's [two-factor requirement](api.md#put-apiworkspacesworkspacetwo-factor-requirement) on or off (a request that changes nothing records nothing) | the workspace | workspace | `required` |
| `password_reset_requested` | someone asked for a reset link by email from the login page, and an account with a password has the address (an address no account has records nothing, so the log can't be filled from outside) | | user | `emailed`: whether the SMTP server took the message (no actor, since whoever asked isn't known to be the account's owner) |
| `local_terminal_opened` | the person of a server in local mode opens a [local terminal](cli-workers.md#terminals-in-local-mode); written before the shell starts | | | none: no folder, and nothing typed or shown |
| `local_terminal_ended` | that terminal ends, or didn't start; a server that is killed records none | | | `reason` (`exited`, `closed`, `idle`, `expired`, `lost`, `signed_out`, `another_account`, `server_stopped`, `not_started`), `minutes` |
| `desktop_sign_in_approved` | a person approves, in their browser, that the [desktop app](desktop-app.md#signing-in) signs in as them; a refusal records nothing | | user | none |
| `desktop_sign_in_used` | the app's window exchanges that code for its session, in the same transaction; a refused code records nothing | | user | `method` (`password` or `sso`: how the person signed in in the browser) |
| `sso_login_succeeded` | a single sign-on login | | user | `provider` |
| `sso_login_failed` | a refused single sign-on login | | | `provider`, `reason` |
| `sso_identity_linked` | an identity is linked to an account | | user | `provider`, `created_account` |
| `sso_provider_saved` | the server's operator saves a single sign-on provider (`PUT …/server-settings/sso-providers/{id}`, [sso.md](sso.md#providers-saved-by-the-operator)), after a fresh password check; none for a request refused | the setup workspace | workspace | `provider` (its id), `created`, `secret_replaced`; never the issuer, client or secret |
| `sso_provider_removed` | the operator removes one (`DELETE …/sso-providers/{id}`) | the setup workspace | workspace | `provider` |
| `workspace_created` | a person creates a workspace (`POST /api/workspaces`) | the new one (in its own log, not the first workspace's) | workspace | `allowed_by` (`admins` or `anyone`: the setting that let them) |
| `workspace_updated` | an admin changes the workspace | the workspace | workspace | `fields` (`locale`, `public_links`, `nodes`, `public_form_daily_cap`), `locale`; `enabled` (public links on or off); `allowed` (paired computers allowed or off); `cap` (the forms' daily limit) |
| `invite_created`, `invite_revoked` | an admin invites someone, or withdraws it | the invite's | invite | `email` (the full address), `role`; `org_admin` (true when an [org admin](api.md#org-admin-routes) did it); `cascade` on a pending invitation of an org admin that went with their role or their workspace's place in the organization |
| `invite_emailed` | an admin had an invite's link emailed to its address, and the SMTP server took the message (the invite itself is `invite_created`) | the invite's | invite | |
| `invite_accepted` | an invite is used, by a new account or an existing one | the invite's | invite | `role`, `already_member` |
| `member_role_changed` | an admin changes a member's role | the workspace | user | `from`, `to`; `org_admin` (true when an org admin did it) |
| `account_deletion_requested` | a person deletes their own account ([Deleting an account](api.md#deleting-an-account)); one event in each workspace the account belongs to | each of them | user | `purge_days` (the grace period), `logins_ended` |
| `account_deletion_cancelled` | an operator cancels it before the purge | each of the account's workspaces | user | |
| `account_purged` | the grace period ended and the account was deleted for good | each of the account's workspaces | user (the account, deleted) | how many of each the purge deleted: `private_spaces`, `conversations`, `access_grants` (access tokens), `cli_accounts`, `push_subscriptions`, `documents_anonymized` (commits whose author was replaced), `mentions_anonymized` (comments changed), `uploads_removed` (unfinished uploads), `held_spaces_rewritten` (shared spaces of this workspace whose history was rewritten while a [legal hold](data-retention.md#legal-holds) was in force on them, which a hold doesn't stop; asked as each space's rewrite is planned and kept until the account goes, even if the space is purged meanwhile; left out, as not measured, for a purge that had rewritten history before the server counted it; a workspace the person had left gets the event too when one of its held spaces was rewritten, with this count as its only detail); a purge that took several tries counts what each did, once: the rewriting and the uploads are done before the account's transaction, and their counts are kept with the work (an upload's in the transaction that deletes it, a space's before its rewrite is journaled), and `cleanups_pending` (steps still to do when the account went: the providers file's rewriting, and those that wait for the agent runtime or the CLI workers to be on). No name and no address |
| `member_disabled`, `member_enabled` | an admin switches a member's account off or on (one already in that state records nothing) | the workspace the admin asked in | user | `logins_ended` on a disable: the sessions it signed out |
| `member_removed` | an admin removes a member | the workspace | user | `role`; `org_admin` (true when an org admin did it); the tokens and shared-space seats that go with it are events of their own (see below) |
| `access_token_created`, `access_token_revoked` | a member makes or revokes their own token | the token's | access token | `expires`, `read_conversations`, `file_tools`, `app_control` and `audit_read` (a flag, only when the token has the `audit:read` scope) on creation, an assistant's token also its open mode (`open`) and its switches (`files`, `routines`, `change`, `shared`, `skills`, `questions`, `turn_files`, `attach`, `waiting`, `load`, `write_docs`, `boards`, `apps`, and `propose_accounts` for `cli_accounts`), flags, and `cli` (`off` or `ask`); `cascade` on one revoked by a member's removal, or with the login that made it when that is ended in the agent's browser |
| `access_token_scope_changed` | the owner changes conversation access, the cloud file tools or opening screens and changing settings over MCP (a request that changes nothing records nothing) | the token's | access token | `read_conversations`, `file_tools` and `app_control`, as they are after the change, and an assistant's token also its open mode (`open`) and its switches (`files`, `routines`, `change`, `shared`, `skills`, `questions`, `turn_files`, `attach`, `waiting`, `load`, `write_docs`, `boards`, `apps`, and `propose_accounts` for `cli_accounts`), flags, and `cli` (`off` or `ask`) |
| `assistant_request_decided` | the owner accepts or declines what a connected assistant asked for in the inbox; recorded in the decision's transaction, for an accepted conversation once its first turn was sent | the token's | access token | `accepted` (a flag), `request_id`; `attachments` (how many files the conversation's first message carried, only when there were any), `conversations` for a batch (how many), `action` and `routine_id` for a routine; `cli` (`claude`, `codex` or `grok`) and `account_chosen` (whether the assistant proposed an account, never which) for a coding CLI's conversation, with `action` `switch_cli_account` for a switch of its account; never a prompt, a title or a file name |
| `assistant_conversation_managed` | a connected assistant opens a batch, renames or concludes a conversation it opened, or answers the question its model asked ([questions](mcp.md#questions)); recorded in the change's transaction, never for a call refused before that; an answer whose turn the agent runtime then refuses keeps its event, and the question waits again | the token's | access token | `action` (`open_conversations`, `rename_conversation`, `conclude_conversation` or `answer_question`), `conversations` (how many); never the question, the answer or a title |
| `access_token_used` | a token authenticates a request, at most once a minute (the cadence of the token's `last_used_at`), through the REST API or MCP | the token's | access token | |
| `audit_exported` | an admin, or a token with the `audit:read` scope, exports the workspace's log ([API](api.md#get-apiworkspacesworkspaceauditexport)); recorded before the first line is sent, never for a request that was refused or rate-limited | the workspace | workspace | `events` (how many lines the response holds), `first_at` and `last_at` (the times of the earliest and latest of them, absent when there are none), `more` (a flag: the cap left events for the next request) and `via` (`session` or `token`); never the filters, an address, a name or the events themselves |
| `space_created` | an admin makes a shared space | the space's | space | |
| `space_updated` | rename, archive, offline downloads | the space's | space | `fields`, and the new `archived` and `offline_downloads` |
| `space_member_added`, `space_member_role_changed`, `space_member_removed` | a shared space's members | the space's | space | `user_id`, `role`, or `from` and `to`; `cascade` on one removed with the member |
| `document_versions_removed` | a workspace admin removes a file's old versions from a space's history (`DELETE …/history/{path}`); one event per request that removed at least one version, none for one that found nothing to remove or was refused | the space's | space | `versions` (how many were taken out) and `freed_bytes` (how much the space's counted repository size went down), never the path |
| `record_field_erased` | one of a shared space's managers, or an app's `data_manager`, erases the saved values of a field removed from a record collection's declaration (`internal/recordstore`); none in a private space, where only its owner reads them | the space's | space | `collection_id`, `app` (whether the collection is an app's); the field's name is not recorded, since it is a name a person typed |
| `agent_private_set`, `agent_private_cleared` | a member marks a file or folder of a **shared** space private, hidden from every member's agents, or clears the mark ([api.md](api.md#private-paths)): it changes what others' agents reach. A mark in a private space changes nothing for anyone else and records nothing; marking a path that is already marked, or clearing one that isn't, records nothing | the space's | space | `space_id`, `folder` (whether the person marked it as a folder); the path is not recorded, since it is a name a person typed and admins who read the log may not be members of the space |
| `conversation_published`, `conversation_republished`, `conversation_withdrawn` | an admin publishes, updates or withdraws a snapshot of their own conversation | the workspace | conversation | none |
| `child_account_chosen`, `child_account_withdrawn` | the owner of a conversation chooses one of their own coding agent accounts for the child conversations of one message, or takes it back ([API](api.md#a-coding-agent-account-for-child-conversations)); a refused or repeated request records nothing, and neither does a choice that ends for another reason (a new sign-in, sharing, leaving) | the workspace | conversation (shown by number: its title is private) | `delegation` (the number of the delegation); never the account |
| `conversation_shared`, `conversation_share_changed`, `conversation_unshared` | the owner of a conversation lets a member of the workspace read it, changes their role, or stops (or the member removes themself, or leaves the workspace, which records one for each share it ends); sharing again with the same role records nothing | the workspace | conversation (shown by number: its title is private) | `user_id` (the person it is shared with), `role` (`viewer` or `participant`; not on `conversation_unshared`) |
| `conversation_held_parts_shown` | the owner of a shared conversation that was held for its readers (classified, before the cloud-file rule, as holding file-source or personal-browser content) chooses to show them the replies that were withheld; a refused request (not the owner, nothing waiting, already chosen) records nothing, and stopping the sharing instead records only `conversation_unshared` | the workspace | conversation (shown by number: its title is private) | none |
| `conversation_permissions_changed` | the owner of a conversation turns "allow everything" (`cli_permissions`) on or off in `PATCH` of the conversation ([API](api.md)), or starts a chat that allows everything by their own [default](agent-safety.md#a-personal-default); a request that leaves the value as it is, one the workspace policy refuses (`agent_allow_all_denied`) and one by anyone but the owner record nothing | the workspace | user (the owner, who is also the actor; the conversation is not named: its title and model aren't recorded, and its id only in the column `conversation_id`, which admins never read) | `permissions` (`allow_all` or `ask`, the new value) |
| `conversation_account_tools_changed` | the owner of a conversation turns the agent's mail and calendar tools on or off in it ([API](api.md#put-apiworkspacesworkspaceconversationsconversationaccount-tools)); a request that changes nothing and a refused one record nothing, and sharing the conversation, which turns them off, records only the share | the workspace | user (the owner, who is also the actor; the conversation is not named) | `enabled` (`true` or `false`) |
| `chat_default_permission_changed` | a person turns "allow everything" on or off as the default of the chats they start in the workspace (`PUT …/chat-preferences`, [API](api.md#chat-preferences)); saving the value it has, a refused request (an access token, the workspace policy) record nothing, and the other preferences are the row below | the workspace | user (the person, who is also the actor) | `permissions` (`allow_all` or `ask`, the new value) |
| `chat_defaults_changed` | a person changes the agent, model or effort their new chats in the workspace start with, on the settings page or through the agent's `update_my_settings`; saving the values it has, or only how a chat shows the agent's work, records nothing | the workspace | user (the person, who is also the actor) | `fields` (which of `agent`, `model` and `effort`, never their values) |
| `memory_switched` | a person turns the agent's [memory](agent-memory.md) on or off for themselves in the workspace (`PUT …/memory`); saving the value it has and a refused request record nothing; the notes are the row below | the workspace | user (the person, who is also the actor) | `on` |
| `memory_note_saved`, `memory_note_changed`, `memory_notes_removed` | a person approves a note the agent proposed, changes one, or deletes one or all of theirs; a proposal, a refused proposal and a request that changes nothing record nothing | the workspace | user (the person, who is also the actor) | `notes` on a removal (how many). Never a note, its number or its chat |
| `conversation_trashed`, `conversation_restored` | the owner moves a conversation to Trash (which ends its readers' and its tools' access) or restores it within 30 days; a refused request (busy, shared, not the owner) records nothing, and the cleanup after 30 days is the server's and records none | the workspace | conversation (shown by number: its title is private) | none |
| `provider_account_created`, `_updated`, `_removed` | a model provider account, a workspace's or a person's own | the account's, none for a personal one | account | `kind`, `scope`, `base_host`, `fields`, `api_key_set` or `api_key_changed` |
| `all_data_export_started` | a person starts an all-workspaces personal export; one event in each workspace in the starting membership list | the workspace | user (the exporter) | |
| `data_export_started` | a member starts the export of their own data (`GET …/export`); one event per export that began, none for one turned away by its limits | the workspace | user (the exporter) | |
| `workspace_export_started` | an admin starts the export of the workspace's shared spaces they are a member of and its member list; one event per export that began, none for one turned away by its limits | the workspace | workspace | `spaces`: how many shared spaces it holds (never their names) |
| `server_update_requested` | an operator presses "Update now" in Server admin → Updates and backups; one event per request that was written, none for one refused (a pending request, a running update, a channel that is off, a host that can't take one) | the workspace they asked in | workspace | `channel`: the updater's channel, `release` or `main` |
| `server_restart_requested` | the server's operator presses "Restart now" in Server admin, after the server's checks passed; none for a restart that was refused | the setup workspace | workspace | |
| `gallery_skill_submitted` | a member sends a personal skill's generated package for the operators' review ([skills](skills.md#submit-a-community-skill)): the package becomes readable to operators who administer the workspace | the submission's workspace | workspace | `submission` (review ID), with no skill text, package, preview revision or feedback |
| `gallery_reviewed` | an operator approves or refuses another member’s submission for offline signing | the submission’s workspace | workspace | `submission` (review ID) and `decision` (`approved` or `refused`), with no package or feedback |
| `app_gallery_refreshed` | an operator presses Refresh on the app gallery and the server stores the result (a new catalog, or the same one again, which notes only the time of the fetch); one event per refresh that succeeded, none for one refused (not the operator, no gallery, one already running) or one that failed (a bad signature, an older or expired catalog, an app that fails its checks, an unreachable gallery) | the workspace they asked in | workspace | `sequence`: the stored catalog's sequence number |
| `server_setting_changed` | the server's operator saves or clears a setting of the server on the settings screen (`PATCH /api/workspaces/{workspace}/server-settings`, which calls `Apply` in `internal/serversettings`, or `ApplyProven` inside the operator's re-authentication for a guarded setting); also `PATCH` and `DELETE` at the same path with `/branding` appended, for `brand_name` and `brand_icon` (only the setting name and `sealed: false`, never the text, image or URL). One event per setting that changed, none for a value saved again unchanged or for a request refused (not the operator or a disabled one, a setting the screen can't change or the host pins, a value that would stop the server at startup) | the setup workspace, whatever workspace the request named | workspace | `setting` (its name), `sealed` (true for a secret), and for a guarded network setting `widened` (true when it needed a typed confirmation because it reached or trusted more than before). For a setting whose values are numbers, sizes or words of a fixed list (a port, a retention, a mode), also `from` and `to`, the value a start would use before and after, which the schema limits to letters, digits, dots, dashes and underscores. A setting that holds text a person types (an address, a URL, a host) and a secret record only that they changed |
| `session_policy_changed` | the server's operator saves or clears `session_lifetime` or `session_idle_timeout` on the settings screen (the same route as `server_setting_changed`, which these two settings never record); one event per setting that changed, in the same transaction that ends the sessions the new value cuts off, none for a value saved again unchanged or for a request refused (not the operator, a lowering without the receipt of its preview, a value out of range, a setting the host pins) | the setup workspace, whatever workspace the request named | workspace | `setting` (its name), `from` and `to`, the value a start would use before and after, in minutes or `off`; never a session, a person or a count |
| `managed_oauth_credential_set`, `managed_oauth_credential_cleared` | the server's operator sets, replaces or removes the credential this server sends to the managed Google sign-in broker ([the broker](oauth-broker.md)); one event per request that changed it, none for one refused (not the operator, an access token, a bad value) | the setup workspace, whatever workspace the request named | workspace | none: the value is never recorded |
| `shared_cli_account_created`, `_updated`, `_removed` | a workspace's shared CLI account | the workspace | account | `cli`, `base_host`, `fields`, `api_key_set` or `api_key_changed`; `members_signed_out` on removal |
| `cli_account_sign_in_started` | a person asks to sign in one of their own coding agent accounts, recorded before the sign-in starts, which it doesn't when the event can't be written; whether it started and finished isn't recorded here | | | `cli` (`claude`, `codex`, `grok` or `antigravity`), `slot`, `node` (on a computer of theirs) |
| `cli_account_connected`, `cli_account_disconnected` | a person imports an OpenCode key into one of their own accounts and it is confirmed (or a check finds a credential the server had no record of), or signs an Antigravity account in (its login code accepted and the CLI signed in, or a check that finds it signed in again after it needed a new login), or disconnects either account (OpenCode also with no record of it, which removes what an unconfirmed import left; a disconnect of an Antigravity account that was not connected records nothing); personal events | | user (the person) | `cli` (`opencode` or `antigravity`), `slot` (the account number, 1 to 9). Never the key; an import that was refused or unconfirmed records nothing |
| `cli_account_location_changed` | a person moves one of their own CLI accounts to one of their paired computers or back to this server (a request that names the place the account already has records nothing) | | user (the person) | `cli`, `slot`, `node` (true when it runs on a computer now, false for this server). Never the computer's name or ID |
| `cli_account_order_changed` | a person changes which of their accounts and models the agent goes on with at a limit, turns that switching on or off, or whether a chat waits for the limit ([account switching](account-switching.md)); a request that changes nothing records nothing | | user (the person) | `fields` (which of `accounts`, `enabled` and `wait_for_limit`) |
| `cli_account_modes_changed` | the default or members' modes for shared CLI accounts changed (a request that changes nothing records nothing) | the workspace | workspace | `default_mode` if it changed, `members_changed` |
| `search_embeddings_changed` | the workspace's embeddings model is set or turned off, or its account is removed | the workspace | workspace | `enabled`, `account`; `cascade` when the account's removal turned it off |
| `search_consent_changed` | a space is consented to, or withdrawn from, the embeddings endpoint, or its consent goes with the account | the space's | space | `enabled`; `cascade` |
| `dictation_settings_changed` | an admin saves the workspace's dictation settings | the workspace | workspace | `engine`, `language`, `base_host`, `api_key_changed`, `api_key_set`, `notice_confirmed` |
| `speech_settings_changed` | an admin saves the workspace's spoken-reply settings | the workspace | workspace | `engine`, `base_host`, `api_key_changed`, `api_key_set` |
| `integration_created` | an admin connects an integration | the integration's | integration | `provider`, `kind`, `mode`; `api_key_set` for a provider with an API key, `webhook_secret_set` for one with a webhook secret (payments and messages), `client_secret_set` for an OAuth client |
| `integration_connection_removed` | a member disconnects their own account | the integration’s workspace | integration | `provider` and `integration_id` only |
| `integration_connection_created` | a person completes OAuth consent and their connection is saved | the integration's, visible to workspace admins | integration | `provider` identifies the OAuth provider, and `integration_id` identifies its workspace integration |
| `integration_updated` | an admin changes an integration's display name, settings, ceiling, currencies or secrets (a request that changes nothing records nothing; a secret that is sent counts as changed, even if it is the one already stored) | the integration's | integration | `provider`, `mode`, `fields`; `api_key_changed` for a provider with an API key, `webhook_secret_changed` for one with a webhook secret (payments and messages), `client_secret_changed` and `connections_removed` (how many people's connections the change ended) for an OAuth client |
| `integration_disabled`, `integration_enabled` | an admin switches an integration off or on | the integration's | integration | `provider` |
| `integration_spaces_changed` | an admin changes which spaces may use an integration | the integration's | integration | `provider`, `added`, `removed` (counts, never the spaces) |
| `integration_spaces_kept` | an admin keeps a space an app's approval allowed, so it stays allowed after the approval ends (saving the list never does; one event per request that kept any) | the integration's | integration | `provider`, `kept` (a count, never the spaces) |
| `integration_new_link_allowed` | an admin checked the provider, confirmed that no payment link exists for a payment whose outcome never became known, and allowed exactly one new try ([Payment links](integrations.md#payment-links)) | the integration's | integration | `provider`, `app_id`, `effect_id` (the entry's number; never the amount or the record) |
| `integration_event_retried` | an admin put a failed event of an integration back to wait for the worker ([the API](api.md#post-apiworkspacesworkspaceintegrationsintegrationeventseventretry); a refused retry records nothing) | the integration's | integration | `provider`, `event_id` (the event's number; never its body, kind or amount) |
| `integration_removed` | an admin deletes an integration | the integration's | integration | `provider`, `kind` |
| `app_integration_requested` | someone who may publish an app asks for its contract to be approved (asking again for one that waits or is approved records nothing) | the workspace | app integration approval | `kind`, `app_id` (never the slot's name) |
| `app_integration_approved` | an admin approves a contract and binds an integration | the workspace | app integration approval | `kind`, `app_id`, `integration_id`, `provider`, `space_allowed` (whether approving also allowed the space) |
| `app_integration_rejected` | an admin turns a request down | the workspace | app integration approval | `kind`, `app_id` |
| `app_integration_revoked` | an admin withdraws an approval | the workspace | app integration approval | `kind`, `app_id`, `integration_id` |
| `app_data_source_requested` | someone who may publish an app asks for a data source's contract to be approved (asking again for one that waits or is approved records nothing) | the workspace | app data source approval | `kind`, `app_id` (never the slot's name or what it reads) |
| `app_data_source_approved` | an admin approves a contract | the workspace | app data source approval | `kind`, `app_id` |
| `app_data_source_rejected` | an admin turns a request down | the workspace | app data source approval | `kind`, `app_id` |
| `app_data_source_revoked` | an admin withdraws an approval | the workspace | app data source approval | `kind`, `app_id` |
| `app_agent_consent_granted` | a person lets an app start agent turns for them, or changes the model (the consent is the caller's own) | the workspace | the person | `app_id` (never the model's name) |
| `app_agent_consent_revoked` | a person withdraws that consent (revoking one that doesn't exist records nothing) | the workspace | the person | `app_id` |
| `agent_profile_created`, `agent_profile_updated`, `agent_profile_removed` | An agent is saved, changed or removed: a team's, the company's or a person's own, which changes what the agent does in their later chats. An update that changes nothing records nothing. | the profile's | agent_profile | `scope` (`user`, `space` or `workspace`), `name` (never for a person's own) and the names of changed `fields` on update. No guidance or skill IDs. |
| `skill_created`, `skill_updated`, `skill_removed` | a skill of a shared space, of the workspace or of a person's own is made, changed or removed ([skills](skills.md)): they change what the agent is told later. An update that changes nothing records nothing | the skill's | skill | `scope` (`user`, `space` or `workspace`), `space_id` (a space's), `name` (never for a person's own); `fields` on an update (`name`, `title`, `description`, `body`, `enabled`: which changed, never the text) |
| `folder_skill_allowed`, `folder_skill_withdrawn` | a person lets the agent use a [skill kept in a folder](skills.md#folder-skills) for themselves, or stops it; withdrawing one that wasn't allowed records nothing | the workspace | user (the person, who is also the actor) | none: never the skill, its folder or its space |
| `publication_created`, `publication_updated`, `publication_revoked` | a document or an app's form is published to a link, a document's snapshot taken again, or the link withdrawn, by a writer of the space or an admin ([publishing](publishing.md)): they make text readable or a form usable outside the workspace, or stop that | the publication's | publication | `kind` (`document` or `app_form`), `access` (`public`, `password` or `team`), `space_id`; never the title, the document's name, the form's app or screen, or the link |
| `collection_link_created`, `collection_link_revoked` | a writer of the space makes a public link to a record collection, or its maker or an admin revokes it ([record store](record-store.md#public-links)): it makes records readable outside the workspace, or stops that | the space's | collection_link | `space_id`, `app` (whether the collection is an app's); never the collection's name, the filter, the fields, the title or the link |
| `scim_token_created`, `scim_token_rotated`, `scim_token_revoked` | a workspace admin makes, replaces or removes the workspace's SCIM token ([SCIM](scim.md#the-token)); one event per request that changed it, none for one refused (not an admin, an access token, a stale token id) or for a revoke when there was no token; `taskto restore` also records `scim_token_revoked`, with no actor, for each token it deletes from the restored database | the workspace | workspace | none: the token is never recorded |
| `scim_user_created`, `scim_user_enabled` | the directory made an account and its membership, or added a person it had removed back (and enabled the account it had disabled); a request that changes nothing records nothing | the workspace | user | none; the actor is the provisioning client |
| `scim_user_updated` | the directory changed a person's name or email | the workspace | user | `fields` (`name`, `email`) |
| `scim_user_removed` | the directory ended a person's membership of the workspace (`active: false` or a delete); the cascade (`access_token_revoked`, `space_member_removed`, `conversation_unshared`) is recorded beside it with the same actor | the workspace | user | `account_disabled` (it was their last workspace), `logins_ended`, `manual_spaces_removed` (shared-space memberships added by hand that were removed with it) |
| `scim_user_adopted` | a workspace admin handed a member to the directory ([design](scim.md#people-the-directory-manages)) | the workspace | user | none; the actor is the admin |
| `scim_group_created`, `scim_group_removed` | the directory made or deleted a group ([SCIM](scim.md#audit-actions)); a group grants nothing until an admin maps it | the workspace | scim_group | `members` (how many); never the group's name |
| `scim_group_changed` | the directory renamed a group or changed its members; nothing is recorded when the request changes nothing | the workspace | scim_group | `fields` (`name`, `externalId`, `members`), `members_added`, `members_removed`; never a name |
| `scim_group_mapped` | a workspace admin set or cleared what a group means for the workspace role or for a shared space ([API](api.md#group-mappings)) | the workspace | scim_group | `kind` (`role`, `space`), `mapping` (`set`, `removed`); the actor is the admin |
| `scim_group_applied` | a change of members or of a mapping moved roles or shared-space memberships; the moves themselves are `space_member_added`, `space_member_role_changed`, `space_member_removed` and `member_role_changed`, recorded beside it with the same actor | the workspace | scim_group | `added`, `changed`, `removed`, `role_granted`, `role_withdrawn`, `skipped_manual` (how many) |
| `directory_connected`, `directory_disconnected` | a workspace admin connects the workspace to a directory it pulls people from, replacing a connection or not, or disconnects it ([directory sync](directory-sync.md)); one event per request that changed it, none for one refused (not an admin, a stale connection id, invalid credentials) or for a disconnect when there was no connection; `taskto restore` also records `directory_disconnected`, with no actor, for each connection it deletes from the restored database | the workspace | workspace | `provider` (`google`), `replaced` (a connection, on connect); never the client, its secret or the refresh token |
| `removals_replayed` | `taskto restore`, or a server's start on a database older than its [removals log](install.md#the-removals-log), made again the removals made after the backup (members removed, shared-space memberships removed, accounts disabled, deletions asked for; a disable or deletion request undone later is not made again and not counted), and `taskto restore` put off the pending deletions due before the restore time plus the grace period ([install](install.md#the-removals-log)); one event per workspace the log's records or a delayed account's memberships touch, none when there was neither; no actor, since no one is signed in | the workspace | workspace | `members_removed`, `space_members_removed`, `accounts_disabled`, `deletions_requested`, `deletions_delayed` (counts of the workspace's members); never an id, a name or an address |
| `restore_without_removals_log` | `taskto restore -without-removals-log` restored a backup without replaying the [removals log](install.md#the-removals-log), or with a log that no longer reached the backup; one event in each workspace of the restored database; no actor | the workspace | workspace | `reason` (`removals_log_missing`, `removals_log_invalid`, `removals_log_too_short`, `removals_log_other_installation`), and `deletions_delayed` (the workspace's members whose pending deletion the restore put off to the restore time plus the grace period, a count) |
| `admin_granted_by_host` | `taskto grant-admin` on the server's host made an existing account an admin of the workspace, adding it as a member when it wasn't one; run with the server stopped, for a workspace left with no admin ([removals log](install.md#the-removals-log)); no actor, since no one is signed in | the workspace | user | `new_member` (whether the account was added to the workspace) |
| `routine_created`, `routine_removed` | a person makes or deletes a routine of theirs | the workspace | routine | nothing: never its title or prompt |
| `routine_updated` | a person changes one of theirs (a request that changes nothing records nothing) | the workspace | routine | `fields` (which of `title`, `prompt`, `precheck`, `schedule`, `model`, `notify` and `paused`, never their values), `paused` (as it is after) |
| `routines_paused_by_restore` | `taskto restore` paused the workspace's active routines ([install](install.md#restore)); one event per workspace that had one, none for a backup from a version without this pause; no actor | the workspace | workspace | `routines` (how many); never a title or an owner |
| `routine_coding_accepted` | the owner accepts the [coding agent routine](api.md#routines-on-a-coding-agent) and its selected login in their browser | the workspace | routine | `version` (the saved version reviewed), with no prompt or account details |
| `routine_run_continued` | the owner [continues a run](api.md#continuing-a-run-that-ended) of their coding agent routine that had expired or whose effects were unknown, in their browser | the workspace | routine | `run`, `sending` (how many times the run was sent on, so a retry after a refused one has its own number), with nothing of what was asked |
| `routine_admin_set` | a workspace admin turns a member's routine on or off ([API](api.md#routines)); nothing is recorded when it was already in that state, and nothing for the owner's own pausing | the workspace | routine | `user_id` (the routine's owner), `enabled` (whether it is now on) |
| `usage_budget_changed` | a workspace admin sets or removes a person's monthly spending cap, or the workspace's default cap ([budgets](budgets.md)) | the workspace | the person, or the workspace for the default | `workspace_default` (a flag), `currency`, `cleared` (a flag), `unlimited` (a flag: the person was exempted from the default); never an amount |
| `usage_group_budget_changed` | a workspace admin sets or removes the monthly spending cap of a SCIM directory group ([budgets](budgets.md#group-caps)) | the workspace | the SCIM group | `currency`, `cleared` (a flag); never an amount or the group's name |
| `adoption_settings_changed` | a workspace admin changes the adoption report's smallest group size ([API](api.md#adoption-settings), [adoption](adoption.md#the-settings)); one event per change, none for a request that changes nothing or one that is refused | the workspace | workspace | `min_group_size` (the new value); events recorded before the time-saved estimate was removed may also hold `minutes_per_turn_set` (a flag), never the minutes |
| `adoption_report_viewed` | a workspace admin opens the adoption report ([API](api.md#adoption-report), [adoption](adoption.md#who-sees-it)); recorded in its own write transaction before the reply is sent, once per view; a refused request (not an admin, an access token, another workspace, a bad range) records none | the workspace | workspace | `days` (the length of the range); never a date, a figure or a group |
| `adoption_report_exported` | a workspace admin downloads the adoption report as JSON or CSV ([API](api.md#post-apiworkspacesworkspaceadoptionreportexport), [adoption](adoption.md#the-download)); recorded in the same transaction that reads the figures, once per download; a refused request (not an admin, an access token, another workspace, an unknown format, a bad range) records none | the workspace | workspace | `format` (`json` or `csv`) and `days` (the length of the range); never a date, a figure or a group |
| `usage_invoice_changed` | a workspace admin records, changes or removes what a provider invoiced for a month and engine ([API](api.md#provider-invoices)): a figure to compare with the estimate, never read by a spending cap | the workspace | workspace | `month`, `currency`, `cleared` (a flag); never an amount or an engine |
| `legal_hold_placed`, `legal_hold_released` | a workspace admin places a legal hold on a shared space or on a range of the workspace's audit log, or releases one, each after proving their password again ([API](api.md#legal-holds)); a refused request (not an admin, an access token, a wrong password, a space that isn't a shared space of the workspace or whose generation changed, a hold already released, a release without the receipt of its preview when it would let something be removed) records nothing | the workspace | legal hold | `kind` (`space` or `audit_range`), and for a release the counts of what it let the next sweeps remove, `audit_events`, `deleted_records` and `history_rows`, and of what the release itself deleted in its transaction, `publication_copies` ([API](api.md#post-apiworkspacesworkspacelegal-holdsholdrelease)); never the label, the space, its name or the range |
| `audit_retention_changed` | a workspace admin sets, changes or clears how many days the workspace keeps its audit events, after proving their password again and, for a shorter window, confirming the preview ([API](api.md#audit-retention)); a refused request (not an admin, an access token, a wrong password, a stale version, a window of fewer than 30 days, a window not shorter than the server's, a missing or outdated receipt) and a change to the value the workspace already has record nothing | the workspace | workspace | `keep_days` (the new window) or `cleared` (a flag), and `server_shortened` (a flag) when the operator's shorter server value made the window unused and cleared it, the operator being the actor ([API](api.md#audit-retention)); never a count or a receipt. It follows the server's retention only, never a workspace's window |
| `space_retention_changed` | a workspace admin sets, changes or clears how many days a shared space keeps its deleted records, after proving their password again and, for a shorter window, confirming the preview ([API](api.md#space-retention)); a refused request (not an admin, an access token, a wrong password, a private space or one of another workspace, a changed generation, a stale version, a window not shorter than the server's, a missing or outdated receipt) and a change to the value the space already has record nothing | the workspace | space | `keep_days` (the new window) or `cleared` (a flag), and `server_shortened` (a flag) when the operator's shorter server value made the window unused and cleared it, the operator being the actor ([API](api.md#space-retention)); never a count, a receipt or the space's name |
| `space_deletion_requested` | a workspace admin asks to delete a shared space, after proving their password again ([API](api.md#deleting-a-shared-space)); the space is archived in the same transaction. A refused request (not an admin, an access token, a wrong password, a wrong typed name or generation, a private space, a request already pending, a legal hold in force) records nothing | the workspace | space | `purge_days` (the grace period); never the space's name |
| `space_deleted` | the purge of a shared space finished ([API](api.md#the-purge-of-a-deleted-shared-space)): written by the server in the transaction that removes the space, after the grace period, a newer successful backup and with no legal hold in force. Nothing is recorded for a pass that waits | the workspace | space (its name is not kept) | `boards`, `apps`, `collections`, `skills`, `pins`, `publications`, `whiteboards`, `members` (counts of what the space still had at the end; the batched rows are not counted); never a name, a path or content |
| `workspace_deletion_requested` | the server's operator asks to delete a whole workspace, after proving their password again ([API](api.md#deleting-a-workspace)); the workspace is suspended in the same transaction. Recorded in the **setup workspace's** log, because the deleted workspace's own log goes with it. A refused request (not the operator, an admin of the workspace who isn't the operator, an access token, a wrong password, a wrong typed name or creation time, the setup workspace, a request already pending, a legal hold in force) records nothing | the setup workspace | workspace | the target is the workspace's id and creation time; no details, never its name |
| `workspace_deletion_cancelled` | the operator cancels a pending request, after proving their password again; the workspace is restored in the same transaction. A refused cancel records nothing | the setup workspace | workspace | the target is the workspace's id and creation time; no details |
| `workspace_purged` | the purge of a workspace finished ([API](api.md#the-purge-of-a-deleted-workspace)): written by the server in the transaction that deletes the workspace, after the grace period, a newer successful backup and with no legal hold in force. Recorded in the **setup workspace's** log. Nothing is recorded for a pass that waits | the setup workspace | workspace | the target is the workspace's id and creation time; `members`, `invites`, `conversations`, `integrations` and `audit_events` (the totals over every pass: what the earlier batches removed, kept as `purge_removed` on the ledger row, and what the last transaction removed); never a name, a path or content |
| `cli_worker_turns_gone` | the server's operator declares the coding agent turns of a removed CLI worker gone, after proving their password again ([API](api.md#post-apiworkspacesworkspacecli-workerturnsgone)); recorded in the **setup workspace's** log in the transaction that settles them. A refused request (not the operator, an access token, a wrong password, a worker that answers or can't be asked, only paired computers' turns, more turns than were shown, none left) records nothing | the setup workspace | workspace (the setup workspace) | `turns` and `workspaces` (counts); never whose they were, a name or an id |
| `space_deletion_cancelled` | a workspace admin cancels a pending request, after proving their password again; a space that was not archived before is restored in the same transaction. A refused cancel records nothing | the workspace | space | nothing |
| `upload_scan_changed` | a workspace admin changes what the workspace does with a secret found in an upload: `off`, `warn` or `block` ([API](api.md#upload-secret-scanning)); saving the mode it already has records nothing | the workspace | workspace | `from` and `to` (`off`, `warn` or `block`); never a finding, a kind of secret, a path or a value |
| `usage_prices_changed` | a workspace admin saves a new version of the model price table ([API](api.md#model-price-table-and-estimated-cost)): it changes the estimated cost shown for the usage from that day on, never what is recorded | the workspace | workspace | `version`, `currency`, `models` (how many), `effective_from` (a day); never an engine, a model or a price |
| `organization_created` | the server's operator makes the server's organization ([API](api.md#organization)); a second one is refused and records nothing | the setup workspace | organization | nothing |
| `organization_workspace_added`, `organization_workspace_removed` | the operator puts a workspace into the organization or takes it out; doing it when it already is (or isn't) records nothing, and it changes no member's access | the workspace added or removed | organization | nothing |
| `organization_defaults_changed` | the operator changes the organization's defaults for the storage quotas or the workspace creation mode ([API](api.md#organization)); saving what is already there records nothing | the setup workspace | organization | `fields` (which of `storage_quota_workspace`, `storage_quota_user`, `workspace_creation` changed) and the new value of each, quotas as whole bytes and the mode as `anyone`, `admins` or `off` |
| `organization_admin_granted`, `organization_admin_removed` | the operator gives a person the org admin role or takes it away, themselves included; nothing is recorded when the person already had (or hadn't) it | the setup workspace | the person | nothing |
| `personal_key_saved`, `personal_key_deleted` | a member saves a personal key in a workspace or removes one ([API](api.md#personal-keys)): it changes what is held for them, never what anyone else reaches. Deleting a key that doesn't exist records nothing | the workspace | personal_key | nothing: never the key's name or value, only its id and when it was made |
| `agent_policy_changed` | a workspace admin changes the workspace's agent policy ([policy](agent-policy.md#the-workspace-policy), [API](api.md#agent-policy)); saving what is already there records nothing | the workspace | workspace | `version` (the new one), `fields` (which of `denied_classes`, `approval_classes`, `allowed_models`, `deny_personal_providers`, `deny_personal_cli_logins`, `allow_all`, `denied_spaces` changed), and the new value of each: the denied classes, the allow-everything limit and the two switches as they are, and for the models and the spaces only how many there are, and for the approval classes only that the field changed, never their names or ids |
| `agent_activity_viewed` | a workspace admin opens the agent activity view, by name only while its switch is on ([API](api.md#agent-activity), [policy](agent-policy.md#activity)); recorded in the transaction that reads the figures, so each accepted request is one event, and a refused one (not an admin, an access token, a stranger, a bad range or body) records nothing | the workspace | workspace | `days` (the length of the range); never the dates, a member or a figure |
| `agent_activity_by_name_changed` | a workspace admin turns the by-name agent activity view on or off ([API](api.md#put-apiworkspacesworkspaceagent-activitysettings)); recorded in the change's transaction, none for a request that changes nothing or is refused (turning it on without confirming that the members were told) | the workspace | workspace | `by_name`, and `members_told` when turned on; never a figure or a member |
| `agent_policy_group_changed` | a workspace admin sets, changes or clears a directory group's own model list in the agent policy ([policy](agent-policy.md#group-model-lists), [API](api.md#agent-policy-groups)); saving what is already there, or clearing a group with no list, records nothing | the workspace | scim_group | `models` (how many names the list now has), `cleared` (whether the list was removed); never a model name or the group's name |
| `offboarding_report_viewed` | a workspace admin opens the report of what of a member's stops when they are removed or disabled ([API](api.md#what-stops-when-a-member-leaves-or-is-disabled)); recorded in the transaction that reads the figures, so each accepted request is one event, and a refused one (not an admin, an access token, a user who isn't a member of the workspace, a bad body) records nothing | the member | user | none; never a figure, a name or a title from the report |
| `starter_pack_applied` | a workspace admin applied a bundled [starter pack](starter-packs.md) to the workspace, which made at least one object; the new spaces' own `space_created` events are recorded beside it with the same actor. A refused apply (not an admin, a plan that changed since the preview, an unknown pack, language or item) and an apply that makes nothing record nothing. An apply that crashed after making spaces and boards leaves its application `running`; the next apply of the same workspace, whatever pack, language or items it selects and even one that makes nothing, ends it and records its event with the counts of what it made, as the admin who applied it, or with no actor when that account has been purged. A refused apply ends nothing | the workspace | workspace | `pack` (the pack's id), `pack_version`, `locale` (`en` or `pt-BR`), and the counts `created`, `applied_before`, `skipped` (which includes the items the admin did not select) and `refused`; never a name, a glossary term or any text of the pack |
| `agent_tool_approval_answered` | the owner of a conversation answers the question about a call of the built-in agent's tool whose class the workspace policy made mandatory to approve ([API](api.md#post-apiworkspacesworkspaceconversationsconversationcli-permissionsid), [policy](agent-policy.md#the-built-in-agents-chat)); the answer and the event are one transaction, and an answer that is refused (not the owner, not waiting, expired, the conversation ended) records nothing | the workspace | conversation | `class` (`write`, `destructive`, `external`, `browser` or `computer`), `tool` (the tool's name) and `decision` (`allow` or `deny`); never the call's arguments or its summary |

The log omits free-form labels such as the names of spaces, tokens and models.
It records the stored short name (`name`) of a shared skill or a team or company agent
profile. For a person's own skills and profiles, notes, defaults and folder skills it records
that they changed, never a name. Titles, descriptions and instructions stay out of the log.

Never put secrets in these short names. Each identifier starts with a lowercase letter
and contains 2 to 40 lowercase letters, digits or hyphens. A secret that fits this pattern
can still appear in the log. The target ID identifies the object and `fields` lists
what changed.

Notes:

- **A change and its event commit together.** The event is written in the same database
  transaction as the change, so a change that fails leaves no event, and one that commits
  always has one. A refused request (not an admin, not found, invalid) changes nothing and
  records nothing.
- **Failures are the exception.** A failed login, a wrong current password and a refused
  single sign-on have no change to commit with: they are recorded on their own, and if that
  write fails the server logs it and still answers the request. Logins the rate limiter turns
  away are not recorded, so an attacker can't fill the log faster than the limit allows.
- **Invitees' addresses are recorded** with an invite, since the invite itself is deleted when
  it is withdrawn. The address typed into a failed login is **not**: it is often a password in
  the wrong box.
- **What a change takes with it is recorded.** Removing a member deletes their access tokens in
  the workspace and their seats in its shared spaces, by the schema's triggers; each is an event
  in the same transaction (`access_token_revoked` and `space_member_removed`, with
  `cascade: true` and the admin as the actor). Removing the model provider account that is the
  workspace's embeddings model deletes the search setting and the spaces' consents that name
  it; those are a `search_embeddings_changed` and a `search_consent_changed` with `enabled:
  false` and `cascade: true`. Removing a shared CLI account signs its users out of it, which its
  event counts (`members_signed_out`). Notifications and push subscriptions that go with a
  membership are not security state and are not recorded.
- **Concurrent changes record what happened.** A shared CLI account is read again inside the
  transaction that updates or deletes it, and the write is scoped to its workspace and checked
  for a row affected: an update or delete of an account that is already gone (or whose id now
  belongs to another workspace's) is a 404 with no event, so two deletes make one removal and an
  event never names the wrong workspace.
- Personal provider accounts (a member's own) have no workspace, so they are in no workspace's
  log. The person did them; they aren't the admins' to review.

## Reading the log

An admin of a workspace reads that workspace's events: the settings tab and the API route behind
the same check as the other admin routes (a member is refused, anyone outside the workspace
gets not-found, and an access token is refused). They can filter by action, by who did it, by
what kind of object it was done to and by time, and page back through the events with a cursor.

- **Only the workspace's own events.** The route asks for the events of the workspace the
  caller administers, taken from their membership, never from the request's parameters.
  `audit.ListWorkspace` refuses to run without a workspace, so a missing one is an error and
  not "every workspace"; the unrestricted `audit.List` is for tests and nothing that answers a
  request uses it.
- **Events of no workspace are not shown.** A login, a password change or reset use, a refused
  single sign-on and a person's own provider account belong to a person, not to a workspace.
  An admin does not see when members sign in, from where, or when they fail to: that would let
  an admin watch people across everything else they belong to. If the workspace's admins should
  see members' sign-ins, it is a decision to make on its own (it joins events to members by
  current membership, so it would show a person's sign-ins to every workspace they are in,
  which is more than their own workspace's).
- **Names are read now, and only for the workspace.** The log keeps ids, not names. The reply
  names an actor or a user an event is about while they are a member of the workspace; once they
  have left, only their id is shown. A space, a provider account or a shared CLI account is named
  only if it belongs to the workspace and is the object the event was about (its id and creation
  time match); an access token's or an invite's name is not shown (an invite's address is in the
  event's details). A name changed since the event shows as it is now.
- **Pages.** Newest first, 50 events to a page (at most 200), by a cursor that holds the time and
  id of the last event, so events recorded while someone pages don't shift the pages.
- **Reading is not recorded.** Looking at the log makes no event. Exporting it is (below).

## Exporting the log

For a log collector (a SIEM) or an archive, an admin pulls the workspace's events as NDJSON, one
event per line, instead of paging the JSON view: `GET /api/workspaces/{workspace}/audit/export`
([API](api.md#get-apiworkspacesworkspaceauditexport)). Each line is the object the settings tab
reads, with the same fields and the same filters (`from`, `to`, `action`, `actor`,
`target_type`), oldest first.

- **Who may.** An admin of the workspace in a browser session, or an access token with the
  `audit:read` scope. An admin makes that token in **Settings → Access tokens** ("Export the audit
  log"); a member can't make one, it holds no other scope (it is refused on every other route,
  MCP included, and a token that can do those things can't hold it), and it stops working when its
  owner is no longer an admin of the workspace or is disabled. A token without the scope gets
  `403 audit_scope_required`; a member, `403 admin_only`; someone outside the workspace, or a
  token of another workspace, `404 workspace_not_found`.
- **Only the workspace's events.** It reads through `audit.ListWorkspace`'s rules (the workspace
  the caller administers, from their membership) and has nothing a workspace admin can't read in
  the app. The names in a line are the ones the in-app log gives, read when the export runs.
- **Resuming.** Every line has the event's `id`; ids only go up, so a collector keeps the last one
  it stored and asks for `after=<id>`. Events recorded while it runs get higher ids and are in the
  next pull, never in the middle of one, so nothing repeats and nothing is skipped. The sweep of
  old events can remove events a collector hasn't pulled yet: pull more often than the retention.
- **Size and rate.** One response holds at most 100 000 events. When there are more the trailer
  `X-Audit-More` is `true` and `X-Audit-Last-Id` is the id to continue after. A response without
  the trailers was cut off: resume after the last line it delivered. A workspace may export 60 times
  an hour (`429 audit_export_rate_limited`, with `Retry-After`).
- **Recorded.** Each export is an `audit_exported` event with counts only, written before the
  first line is sent; it is in the next pull. A refused request records nothing.
- **Forwarding to a SIEM.** Run a small job on a timer that calls the route with the token, keeps
  the last id it received, and posts the lines to the collector (for example
  `curl -sS -H "Authorization: Bearer $TOKEN" "$URL/api/workspaces/1/audit/export?after=$LAST"`
  and the `X-Audit-Last-Id` trailer, or the `id` of the last line). Keep the token in the job's
  secret store; revoke it in the settings tab when the job is retired. taskto.ai pushes nothing to
  a third party itself. See also [Forwarding to a SIEM](#forwarding-to-a-siem).

## Forwarding to a SIEM

taskto.ai pushes nothing to a third party and has no connector for any collector. Two ways
get the events to one, and both give the fields of the [export](#exporting-the-log) and nothing
more:

- **Pull.** A job on a timer calls the export route with an `audit:read` token and keeps the last
  `id` it stored (above). It reads one workspace's events, within the rate limit above.
- **Standard output.** With `-audit-log-stdout` (`TASKTO_AUDIT_LOG_STDOUT=true`, or the switch in
  Server admin → Storage and retention; off by default; [configuration.md](configuration.md)) the server also writes every event, a moment after it is
  recorded, as one JSON line on its standard output, for a log shipper that already reads the
  container's output. It covers every workspace, and the events of no workspace (logins, password
  changes) that no workspace's export has. The setting is read when the server starts.

A line is the export's line with one key added in front, `"msg":"audit"`, which tells it from
any other line on the output. No time or level key is added: `at` is the event's time.

```json
{"msg":"audit","id":412,"at":"2026-12-20T14:03:11.482Z","workspace_id":1,"actor_id":3,"actor_deleted":false,"actor_kind":"user","action":"invite_created","target_type":"invite","target_id":9,"target_deleted":false,"target_created_at":"2026-12-20T14:03:11.480Z","details":{"email":"new@example.com","role":"member"},"client_addr":"203.0.113.7","actor":{"name":"Ada","email":"ada@example.com"},"target_user":null,"target_name":null}
```

- **After the commit.** A line is written only for an event whose transaction committed. The
  server reads the log table in order of `id`, from the newest event at its start, twice a second,
  and moves on from a row only after its line is written. A row that is rolled back, to the end or
  to a savepoint, is never seen by that read, so it never produces a line, and a savepoint's
  rollback, which hands its `id` to the next insert, can't give two lines the same `id`. Lines are
  in the order of their `id`.
- **Why the order of ids is safe to read by.** The database runs one writer at a time, with its
  write lock taken when a write begins (`_txlock=immediate` for transactions, and the statement
  itself for a single write) and held until the commit, and `id` is `AUTOINCREMENT`. A writer
  gets its `id` while it holds that lock, so every `id` a later writer gets is higher, and an `id`
  that is visible to a reader has no lower `id` that is still to commit: a lower one either
  committed before it or was rolled back and is gone. A read that has passed an `id` therefore
  never needs to look back. Only a row inserted with an `id` of its own choosing could break this,
  and nothing in the server does that.
- **Every process on the data file.** The read is of the table, not of the server's own writes,
  so an event that another process writes to the same database while the server runs gets its
  line too. Events written while the server is not running, such as the one `taskto
  password-reset` records (it needs the server stopped), are not written when it starts: the
  mirror begins after the newest event it finds. The export has them.
- **A mirror, not the record.** The log in the database is the record. While the server is down
  or the shipper is not running, lines can be missing, and the export has the events. A row that
  the retention sweep or an account's deletion removes before its line is written gets none. When
  the server can't read a row or can't write its line (the output is closed or full), it says so
  once in its error log, with the id of the last event written and no content, and tries the same
  row again at the next read, so no line is skipped; a write that failed half way can leave a
  partial line before the retry. On shutdown it writes what is left and waits at most five
  seconds, so a blocked output can't keep the server from stopping.
- **Limits of a line.**
  - An event of no workspace has its `actor_id` and `"actor": null`: the name and email come only
    from the event's workspace members.
  - A line already written can't be taken back. An account's deletion removes the person's name and
    address from the log and the export ([Deleted accounts](#deleted-accounts)), not from lines
    the shipper has already collected: set the collector's retention for that.
  - An invitation's event has `details.email`, the address of someone who is not a member.
  - A line longer than 4 KiB can be interleaved, byte for byte, with what another writer sends to
    the same standard output at the same moment; a shipper that can't parse such a line drops it.
- **What a line holds.** What the log holds, which never includes a secret ([What is never
  recorded](#what-is-never-recorded)), and, as the export does, the actor's name and email while
  they are members of the event's workspace. Treat the collector as you treat the log: restrict
  who reads it and set its retention under the data protection rules that apply to you.
- **A log shipper, for example.** Any shipper that reads a container's output and parses JSON
  works; this is one configuration, not an endorsement of a product, and not tested against a
  particular version. With Vector, keeping only the audit lines from the container's standard
  output and sending them to a collector over HTTP:

  ```toml
  [sources.taskto]
  type = "docker_logs"
  include_containers = ["taskto"]

  [transforms.audit]
  type = "remap"
  inputs = ["taskto"]
  drop_on_error = true
  drop_on_abort = true
  source = '''
  if .stream != "stdout" { abort }
  . = object!(parse_json!(string!(.message)))
  if .msg != "audit" { abort }
  del(.msg)
  '''

  [sinks.collector]
  type = "http"
  inputs = ["audit"]
  uri = "https://collector.example.com/ingest"
  encoding.codec = "json"
  ```

  Keep the collector's credential in the shipper's own secret store.

## Deleted accounts

When an account is purged ([Deleting an account](api.md#deleting-an-account)) its events stay, without
the person, in the same transaction that deletes the account:

- the events it did lose their `actor_id` (the schema sets it to null with the account), which would
  read like an anonymous attempt; they are marked `actor_deleted`, and the log shows "Deleted user";
- the events about the account (`target_type` `user`, matched by its id *and* its creation time,
  since an id is never given again, the creation time makes it certain) are marked `target_deleted`;
- the network address each of their events was made from (`client_addr`), its login's id (`session`) and its chat's id (`conversation_id`) are cleared;
- the invitations to the account's address, which hold the address in their details, lose it
  (`invite_created`, `invite_revoked`);
- nothing else in an event is about a person: details are typed and name no one but by the number
  of an account or a space. The purge's own event, `account_purged`, holds counts only.

So after a purge no event holds the person's name or address. Backups made before it still do
(see [install.md](install.md#privacy-and-account-deletion)).

## What is never recorded

No password (current, new or wrong), session cookie, setup token, invite token, reset link or
its token, access token, API key, provider key, or the body of any request or email. A reset link
event says that an admin made one, and for whom; it never holds the link. A key change says
that the key changed (`api_key_changed`), not what it is. A URL is kept as its host
(`base_host`), never its path, query or credentials.

The code makes the details narrow, so a future change can't leak by accident:

- Each action has a fixed set of details, each of a fixed type (`internal/audit/schema.go`):
  a boolean, a number, a value from a fixed list (a role, a mode, a CLI), the names of fields
  from a fixed list, or a short value checked against a pattern (a host, an invite's address, a
  tag such as an SSO provider's id or a reason code). `audit.Record` refuses an action without a
  schema, a detail the action doesn't declare, or a value of another type or that doesn't match.
  It fails, and its change is rolled back, so the mistake shows in the tests.
- Details exclude free text. The schema validates the short names of shared skills and
  shared agent profiles against the identifier pattern. This check limits syntax and
  cannot detect secrets.
- A detail named like a secret (`password`, `token`, `key`, `secret`, `hash`, `link`, `cookie`,
  `session`…) must be a boolean, and a test checks every schema for it.
- Tests run each family's flow with known secret values and check that none of them is in any
  column of any row, as stored and as decoded from the details' JSON (`audittest.NoSecrets`).
  Add the new action's secrets to such a test when you add an action.

An admin's open of the members' daily agent activity ([api.md](api.md#agent-activity)) is an
`agent_activity_viewed` event with the number of days of the range and nothing else, so the log shows who looked and
for how long a period, never at whom or at what. The view is a `POST` for that reason: a `GET` writes nothing. Like
other events these follow the workspace's audit retention ([Retention](#retention)), so a shorter window or server
retention also removes them: the log shows who looked only for as long as it keeps its events.

An admin's open of a member's offboarding report ([api.md](api.md#what-stops-when-a-member-leaves-or-is-disabled))
is an `offboarding_report_viewed` event with that member as its target and nothing else, a `POST` for the same reason.

An admin's open of the [adoption report](adoption.md) is an `adoption_report_viewed` event, by the same rule: the
number of days of the range, never a date, a figure or a group, recorded in a write transaction of its own before the
reply is sent, and none for a refused request. The two views are recorded for the same reason, so the log shows that an
admin looked at what the workspace's agents did, and for how long a period. They differ in what they read: the activity
view names each member, and the adoption report names no one. An event cannot say at whom an admin looked, because the
adoption report has no such person and the activity event leaves the member out on purpose.

What stays unrecorded is the reading of the audit log itself (see [Reading the log](#reading-the-log)) and the reading of
the adoption settings, which are recorded when they change (`adoption_settings_changed`) and not when they are read.
Only the two views of agent use above are recorded on a read, because they are the ones that report on what members did.

## Retention

Events older than the retention are deleted by a sweep that runs when the server starts and
then every hour, in small batches. The default is **365 days**. The operator sets it:

| Flag | Environment | Config file | Default |
|---|---|---|---|
| `-audit-retention` | `TASKTO_AUDIT_RETENTION` | `audit_retention` | `365` |

A number of days from 1 to 36500, or `off` to stop deleting events by age. (`off` doesn't keep
the events of a workspace that is deleted: they go with it, by the schema's cascade; no code deletes a
workspace today.) Backups contain the log like the rest of the database. What the server keeps in its
other tables, and how each is deleted, is in [data-retention.md](data-retention.md).

The server's operator can also change it on the Server screen or through the server settings API, unless the host pins it, and it applies without
a restart. A change that makes it **shorter** (`off` is the longest) removes events at the next sweep, so
it is refused unless it carries the receipt of a
[preview](api.md#post-apiworkspacesworkspaceserver-settingsimpact) of that exact change, which shows how
many events it would remove, never which; the server counts again when it saves, and a count that has
grown since is refused. The first sweep under the shorter value removes only the events older than it at
the moment of the save (the moment is kept until that sweep has run to its end, so a restart resumes it),
and later sweeps use the time they run. Every batch of a sweep reads the retention in its own
transaction, so turning it off while a sweep runs stops the next batch, and raising it to another finite value moves the next batch's cutoff back (events older than the new value are still removed). The change itself
is an event, `server_setting_changed`, with the old and the new number.

**A workspace's own window.** A workspace admin can give the workspace a window for its audit events that is shorter
than the server's, never longer ([API](api.md#audit-retention)), after proving their password again and confirming a
preview that counts what it would remove. The sweep applies, for each workspace, the shorter of the server's retention
and the workspace's, and events with no workspace follow the server's. The first sweep after a shorter window is saved
removes only the events older than it at the moment it was confirmed, a restart resumes with the same bound, and a
legal hold wins over a window as over the server's value. The change is an event, `audit_retention_changed`.

Admins set the window in Settings → Audit log → Retention (`web/src/settings/AuditRetention.tsx`): the screen shows
the server's value, the workspace's own, the one that applies and who set it; the days field runs from 30 to one day
under the server's value (to 36500 when the server's is `off`); the preview, with its count, comes before a shorter
window can be confirmed with the password (and the code, with two-factor); a count that grew or a window changed
elsewhere is shown or read again before anything is saved; and a note says that holds win while a hold on a range of
the log is in force.

A window is never shorter than 30 days (`400` `audit_retention_floor` below it), and two kinds of event never follow it:
`audit_retention_changed` and every `legal_hold_*` event (`legal_hold_placed`, `legal_hold_released`) are removed by the
server's retention only, so a workspace admin can't erase the record of a window change or of a hold by shortening the
window; with the server's retention `off` they are never removed by age. A hold's own events (those whose target is
the hold) are not removed at all while the hold is in force ([data retention](data-retention.md#legal-holds)). The counts of the previews and of the
operator's receipts leave them out of a window's removals in the same way, so a count is what the next sweep removes.

The setup workspace's log, where the operator's events live, is subject to its own window like any other workspace's:
its admins are the operators, who can already lower the server's value, so a window there gives them nothing more.

The sweep skips the events a legal hold covers: an in-force hold on a range of a workspace's log keeps that
workspace's events from its start up to, but not including, its end (an open end keeps everything after the start),
and events with no workspace are never held. The sweep reads the holds in each batch's own transaction, so a hold
placed while it runs stops its next batch, and a released hold lets the next sweep remove what is past the
retention. The count in a retention receipt leaves held events out. See
[data-retention.md](data-retention.md#legal-holds).

What a hold on the log does and doesn't do:

- It keeps events from being removed by age, nothing else. Reading the log is as before: an admin sees the workspace's
  events whether or not they are held.
- It covers one workspace's events by their time, and no event with no workspace. A hold on a shared space keeps
  none of the log but its own events.
- A hold's own events (those whose target is the hold: its placement while it is in force) are kept past every
  retention until it is released. After that, they and the release's event age out with the server's retention,
  never with a workspace's own window, unless a held range covers them. The record of a hold is its `legal_holds` row, which no sweep deletes, with who placed and released it
  (cleared when that account is purged).
- A person's account purge still clears the actor and address on their events, held or not, and the purge deletes no
  event.
- Backups hold the log as it was when they were made. A restore brings back the holds as that backup had them: a hold
  placed after it is gone, and the sweep at the server's start removes the events past the retention that it covered
  ([install.md](install.md#legal-holds-and-retention-windows)).

## For code that adds an action

- Record the event inside the change's transaction with `audit.Record(ctx, tx, audit.Event{…})`.
  The actor and client address come from the request's context: the auth middleware puts the
  user there, and the server puts the address there for every request. Pass `Actor` when the
  actor isn't the request's user (accepting an invite as a new account).
- For an event with no transaction, use `audit.Log`, which logs a failure and returns nothing.
- Add the code to `internal/audit/actions.go`, its fixed, typed details to
  `internal/audit/schema.go` and a test that does the action, checks the
  row (actor, workspace, target, details), checks that a refused request records nothing, and,
  if the action handles a secret, runs `audittest.NoSecrets`. Add it to the table above.
- An action that deletes its target passes `TargetCreated` from the delete's `RETURNING
  created_at`; one that doesn't gets it from the target's row. An action whose change deletes
  other rows (a trigger, `ON DELETE CASCADE`) reads them first and records each one, in the same
  transaction.
- A code is stable once released: a different meaning gets a new code.

`audit.ListWorkspace` reads one workspace's events for the admin view, with names, filters and a
cursor; `audit.List` reads them (by workspace and action) for tests, and a zero workspace in it
means every workspace's. Neither checks access: whoever calls them decides who may see which
workspace's events, and a route must use `ListWorkspace` with the workspace its access check
found. A new action needs its label in the web app (`settings.audit.actions.<code>` in each
language, and the list in `web/src/settings/AuditTab.tsx`); a test checks it against
`actions.go`, and the same for a new detail name or target type.

Workspace vault changes record `shared_key_added`, `shared_key_changed` or
`shared_key_removed` in the same transaction. The target is the workspace.
Details contain the numeric entry ID and member count only. The list of
names, endpoints, headers and credentials stays out of the log.

`connector_answers_changed` records the workspace key entry ID and the new
`enabled` value. A change detected in the resolved credential turns answers
off and records the same event. Neither the key nor the answer enters the log.
