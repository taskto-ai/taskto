# HTTP API

The API is JSON under `/api`. This page covers accounts, workspaces, members, spaces,
access tokens, boards, personal apps, model providers, dictation, the backups' status, outgoing email, the knowledge base and its search;
later features add their routes here. People's own agents use the knowledge base, boards
and apps over MCP, at `/mcp`, with an access token: see [mcp.md](mcp.md).

## Conventions

- **Bodies** are JSON objects. Unknown fields, trailing data and bodies over 64 KiB are
  rejected with `400`.
- **Errors** are `{"error": "what went wrong", "code": "name_length", "params": {"max": 100}}`
  with a 4xx or 5xx status. `error` is English, for people reading the API; `code` is
  stable, for clients to branch on and for the web app to show the error in the user's
  language; `params`, when present, are the values the message names. A 5xx never carries
  details; they go to the server log. See [Error codes](#error-codes). Routes not moved to
  codes yet send `error` alone.
- **Times** are UTC strings like `2026-01-02T03:04:05.000Z`.
- **IDs** are integers.
- Replies are `Cache-Control: no-store`.
- Every reply of the API's HTTP handlers carries `X-Taskto-Version`, the server's version, which the web app compares with the one it was built for to tell a tab left open across an upgrade to reload ([pwa.md](pwa.md#a-tab-left-open-across-a-server-upgrade)). The WebSocket upgrade of the agent browser's live view and the answer of a server that is shutting down are not such replies, and the web app reads no version from them.

### API types

The web app's types for the replies (`web/src/api.ts`) are checked against the Go structs that
make them, so a field renamed or retyped in Go breaks the build instead of the page. This holds
for each registered reply type (below); a type with no line in the contract is not checked:

1. `internal/apitypes` lists the reply structs (`Roots`) and writes their shapes, read by
   reflection as `encoding/json` writes them, to `web/src/api.gen.ts`
   (`go generate ./internal/apitypes`). The file is committed, and `go test` fails when it is
   not what the structs say.
2. `web/src/api.contract.ts` checks each type `api.ts` declares against its generated shape
   (`Check<Gen.Card, Api.Card>`): every field the web app reads must exist in the reply, be
   present and non-null there unless the web app's type allows it, and have a type the
   reply's is assignable to. `pnpm typecheck` (part of `pnpm build`) fails, naming the field,
   when one does not. The web app's types may be wider than the generated ones and may leave
   out fields it does not read. They may be narrower in one way: a union of string literals
   for a Go string (`'admin' | 'member'`). `any` is refused on either side, and a field of
   free-form JSON (`unknown`) is read as `unknown` or not at all. A Go map is a
   `Record<string, T>`: the web app can't read a fixed key from it unless the key is optional.

What the generator tells, as `encoding/json` writes it:

- A key that may be **left out** (`?`: `omitempty` on a value that can be empty, `omitzero`, or
  a field of an embedded pointer that may be nil) is told apart from a value that may be
  **null** (`| null`: a nil pointer, slice or map, a nil `[]byte`). A nil value that is left
  out is not null, but a pointer that is not nil can hold one: an `omitempty` `*[]string` is
  `p?: string[] | null`, since a pointer to a nil slice is written as `null`.
- A type with a `MarshalJSON` or `MarshalText` of its own writes what its struct doesn't say, so
  the generator refuses it (a root, or any field, slice or map element of one) unless its wire
  shape is registered (`wireShapes` in `internal/apitypes/generate.go`: `time.Time` is a
  string; `apierr.Params` is a map of texts and numbers). A `MarshalText` alone is a string.
- An `any`, `interface{}` or `json.RawMessage` is refused unless its field is tagged
  `apitypes:"json"`, which tells it as `unknown`.
- A nil slice or map is told `T[] | null`. A field the web app reads as a plain list is tagged
  `apitypes:"nonnull"` and then told `T[]`: a promise that the server sends `[]` or `{}`, so
  initialize it in Go. `TestNonNullFieldsAreKept` fails for a tagged field whose package has no
  test calling `nonnull.Require` (`internal/apitypes/nonnull`) on what its routes reply.
- A map's key is a string, an integer (`uintptr` too) or itself an `encoding.TextMarshaler`.

To cover another reply, add its struct to `Roots`, run `go generate ./internal/apitypes`, and
add a line to `api.contract.ts`. A reply struct that is not exported, or that a handler builds
as a `map` or an anonymous struct, needs a named, exported struct first (the card route's
reply is `boards.Thread`, a card with its comments). What this does not check: that a call's
type argument (`api<Card[]>(…)`) is the reply of its path, or the values of a Go string
type's constants.

### Error codes

Every code is listed here and in `internal/apierr/codes.go`, the one list; a code keeps its
meaning once released. The web app has a message for each (`errors.<code>` in
`web/src/i18n/locales/en/errors.json`), which CI checks.

| Code | Status | When |
|---|---|---|
| `internal` | 500 | Something failed on the server; the log has the details. |
| `busy_retry` | 503 | A write could not take the database's write lock within its five second wait (its turn in the server's line of writers didn't come, or SQLite answered `SQLITE_BUSY` or `SQLITE_LOCKED`), so the request failed instead of waiting longer. The reply has `Retry-After: 2`. A transaction that had begun was rolled back, so nothing of the request was kept and it is safe to send again. It replaces `internal` for such a failure, decided once for every route by a wrapper around the response (`internal/server/busy.go`): a request whose own context ended answers as before, and a request that never met a busy return keeps `internal`. The mark is per request and is never cleared, so an `internal` failure after a busy return the handler had dealt with also answers `busy_retry`. An image for a whiteboard gets it too, without that header, when [its turn to be read](whiteboard.md#adding-one) didn't come within 20 seconds. |
| `bad_request` | 400 | A request the web app never sends (a wrong enum, a missing field); `error` says what. |
| `invalid_json` | 400 | The body isn't one JSON object of the route's fields (`null`, an array or a scalar is refused), or is over its size. |
| `not_found` | 404 | What the path names doesn't exist, or isn't the caller's to see. |
| `cross_origin` | 403 | The CSRF guard refused a cross-origin request. |
| `content_type` | 415 | The body's `Content-Type` isn't `application/json` (or `application/octet-stream` where a route takes bytes). |
| `not_logged_in` | 401 | No valid session. |
| `admin_only` | 403 | Only a workspace admin may do this. |
| `token_refused` | 403 | The route needs a login in the browser, not an access token. |
| `token_invalid` | 401 | The access token is unknown, revoked or expired. |
| `workspace_not_found` | 404 | No such workspace, or the caller isn't a member. |
| `setup_done` | 409 | The server is already set up. |
| `setup_token` | 403 | The setup token is missing or wrong. |
| `email_invalid` | 400 | Not a valid email address. |
| `picture_invalid` | 400 | The profile picture must be a 256 × 256 PNG up to 512 KiB. |
| `name_length` | 400 | A name must have 1 to `max` characters. |
| `workspace_creation_refused` | 403 | This server doesn't let the caller create a workspace (`-workspace-creation`). |
| `workspace_limit` | 403 | The caller has already created `max` workspaces, the most one account may. |
| `too_many_workspaces` | 429 | The caller created 5 workspaces within the last hour; `Retry-After` says when to try again. |
| `operator_only` | 403 | Only the server's operator (an admin of the workspace setup made) may do this. |
| `update_request_unsupported` | 409 | "Update now" can't be taken: the server has no request directory, or the host's updater, its request directory or its path unit isn't in place (deploy/INSTALL.md step 16). |
| `update_channel_off` | 409 | The updater's channel is off (`TASKTO_UPDATE_CHANNEL=off`): nothing runs by itself, and "Update now" is refused. |
| `update_request_pending` | 409 | An update was requested and the host hasn't taken the request yet. |
| `update_running` | 409 | The updater is changing the install now. |
| `update_status_stale` | 409 | "Update now" can't be taken: the updater hasn't reported for days, so nothing says the host would take the request. |
| `gallery_off` | 409 | The server has no app gallery configured (`app_gallery_url`), so there is nothing to refresh. |
| `gallery_refresh_running` | 409 | A refresh of the gallery is already running, the scheduled one or an operator's. |
| `skill_preview_stale` | 409 | A community skill's source or generated copy changed after the preview the author confirmed, the confirmation was missing or a copy already waits for review, so nothing was queued; read the preview again and confirm the new copy. |
| `gallery_listing_changing` | 503 | The gallery's catalog was replaced during each of four reads of the listing, so no consistent list could be answered; `Retry-After: 1`. Try again. |
| `gallery_unreachable` | 502 | The gallery's catalog, signature or one of its apps could not be read. The stored catalog stays. |
| `gallery_signature_invalid` | 422 | No key this server trusts signed the catalog. Nothing is stored. |
| `gallery_catalog_invalid` | 422 | The catalog is not valid: its format, sequence, times, entries or size. Nothing is stored. |
| `gallery_rollback` | 422 | The catalog's sequence is lower than the stored one, or equal to it with other content. Nothing is stored. |
| `gallery_expired` | 422 | The catalog's `expires_at` has passed. Nothing is stored. |
| `gallery_app_invalid` | 422 | An app file is not the one the signed catalog pins, or fails the template check. Nothing is stored. |
| `workspace_name_length` | 400 | A workspace's name must have 1 to `max` characters. |
| `workspace_name_changed` | 409 | Someone renamed the workspace since the form loaded; `current` holds the name now, and nothing was saved. |
| `password_too_short` | 400 | The password has fewer than `min` characters. |
| `password_too_long` | 400 | The password has more than `max` bytes. |
| `credentials_required` | 400 | Email and password are required. |
| `wrong_credentials` | 401 | Wrong email or password. |
| `too_many_logins` | 429 | Too many login attempts; `Retry-After` says when to try again. |
| `last_admin` | 409 | A workspace needs at least one admin. |
| `already_member` | 409 | Already a member of this workspace. |
| `member_not_found` | 404 | No such member of the workspace. |
| `invite_not_found` | 404 | No such pending invite. |
| `invite_invalid` | 404 | The invite is unknown, used or expired. |
| `invite_other_email` | 403 | The invite is for another email address than the logged-in user's. |
| `invite_account_exists` | 409 | An account with the invite's email exists: log in, then accept it. |
| `locale_invalid` | 400 | Not a BCP 47 tag such as `pt-BR`, or `""`. |
| `time_zone_invalid` | 400 | Not an IANA time zone name such as `Europe/Lisbon`, or `""`. |
| `token_not_found` | 404 | No such access token of the caller's. |
| `token_expiry_invalid` | 400 | `expires_at` isn't a future time in RFC 3339. |
| `token_expiry_over_limit` | 400 | The server's access token cap is set (`access_token_max_days`) and `expires_at` is missing or later than that many days from now; `params.max_days` is the cap. Nothing is created ([below](#post-apiworkspacesworkspacetokens)). |
| `too_many_tokens` | 409 | The caller has `max` access tokens in the workspace: revoke one first. |
| `current_password_required` | 400 | Changing a password needs the current one. |
| `wrong_password` | 403 | The current password is wrong. |
| `too_many_passwords` | 429 | Too many wrong current passwords; `Retry-After` says when to try again. |
| `password_changed` | 409 | The password changed meanwhile: try again. |
| `reset_invalid` | 404 | The reset link is unknown, used or expired. |
| `reset_own` | 400 | An admin changes their own password in Settings, not with a reset link. |
| `reset_elsewhere` | 403 | The member also belongs to a workspace the caller doesn't administer. |
| `account_disabled` | 403 | The account is disabled ([Disabling a member](#disabling-a-member)): a login with the right password, a single sign-on (as `?sso_error=`), a password reset link and an admin whose own account was disabled meanwhile answer this. A disabled account's access token is `token_invalid`. |
| `disable_own` | 400 | An admin can't disable or enable their own account. |
| `disable_elsewhere` | 403 | The member also belongs to a workspace the caller doesn't administer. |
| `deletion_reauth_required` | 403 | Deleting an account that has no password needs a sign-in made in the last 5 minutes ([Deleting an account](#deleting-an-account)). |
| `deletion_last_admin` | 409 | The account is the only admin in use of a workspace; `params.workspace` names it. |
| `deletion_last_operator` | 409 | The account is the only admin in use of the workspace the server's setup made, whose admins are its operators; `params.workspace` names it. |
| `deletion_pending` | 409 | The account is waiting to be deleted already; disabling or enabling it is refused too. |
| `deletion_not_pending` | 404 | The account isn't waiting to be deleted. |
| `deletion_purging` | 409 | The purge has begun: the deletion can't be cancelled any more. |
| `session_not_found` | 404 | No such session of the caller's (another user's sessions are never found). |
| `session_current` | 400 | The session asked to be signed out is the one making the request: log out instead. |
| `wrong_two_factor_code` | 401 / 403 | The code from the authenticator app (or the recovery code) is wrong, was used already, or is for another time. `401` at the second step of a login, `403` for a logged-in user's own settings. |
| `too_many_two_factor_codes` | 429 | Too many wrong codes; `Retry-After` says when to try again. |
| `two_factor_challenge_invalid` | 401 | The half-done login is unknown, used, expired (5 minutes) or had too many wrong codes: log in with the password again. |
| `two_factor_already_on` | 409 | Two-factor login is on already. |
| `two_factor_not_on` | 409 | Two-factor login isn't on, for this user. |
| `two_factor_not_started` | 409 | No secret waits to be confirmed: start with `enrol`. |
| `two_factor_no_password` | 403 | The account has no password (it signs in with a provider), so there is no password login to protect. |
| `reauth_unavailable` | 403 | The action asks for the current password again (pairing a computer, or adding a workspace to one) and the account has none. |
| `reauth_sign_in_required` | 403 | The server settings routes, for an account with no password: the session didn't sign in with a provider, or did so more than five minutes ago. Sign in with the provider again and repeat the change. |
| `node_name_invalid` | 400 | A computer's new name is blank, over 200 bytes, not valid text, holds a control character or holds a pairing code. |
| `node_pairing_limit` | 409 | Three pairing codes are already open for this person. |
| `nodes_off` | 409 | The workspace's admins turned paired computers off, so a computer can't be confirmed with it or given it. |
| `node_protocol` | 426 | A paired computer's `POST /node/connect` names a protocol number this server does not speak; the computer stops connecting until it is updated. |
| `node_tunnel_busy` | 409 | The computer already has a live tunnel, or one that is being set up. |
| `node_revoked` | 403 | `POST /node/connect` with the credential of a computer that was removed (or a pending one that was rejected): the computer stops connecting for good. |
| `nodes_disabled` | 403 | `POST /node/connect` with the credential of a confirmed computer whose account is disabled or has a deletion requested: the computer keeps trying and connects again once the account is back. |
| `node_no_workspaces` | 403 | `POST /node/connect` with the credential of a computer that waits to be accepted, or of a confirmed one that serves no workspace: the computer keeps trying and connects once the person accepts it and chooses one. |
| `node_not_found` | 404 | The computer chosen for the agent browser isn't the caller's own confirmed, paired computer with a workspace, or doesn't exist: the same answer for each. |
| `node_workspace_removed` | 409 | The caller's computer no longer serves the workspace of the conversation that used it. |
| `node_offline` | 409 | A shared folder can't be read or changed now: its computer is not connected, or didn't answer in time. |
| `node_doctor_unavailable` | 502 | The computer connected but gave no report the server accepts: an older program, or a reply outside the closed lists. |
| `node_folder_not_found` | 404 | The folder isn't one the caller's own confirmed computer offers or shares, or doesn't exist: the same answer for each. |
| `node_folder_changed` | 409 | The computer offers the folder in another mode than the one the person confirmed. |
| `node_paused` | 409 | The person paused this computer (`taskto node pause`, or the desktop app), so it starts no turn, job, sign-in, terminal, browser or folder work until they resume it there. What runs goes on. |
| `node_account_unsafe` | 409 | The account this computer runs taskto with can act as an administrator, or that could not be checked, so it starts no turn, job, sign-in, terminal, browser or folder work until the check passes there again ([desktop-app.md](desktop-app.md#checks-before-work)). What runs goes on. |
| `node_terminal_server_off` | 403 | The server runs without `-computer-terminals`. |
| `node_terminal_off` | 409 | The person hasn't turned the terminal on for this computer in Settings, or turned it off meanwhile. |
| `node_terminal_computer_off` | 409 | Terminals aren't turned on at the computer itself (`taskto node terminal on`). |
| `node_terminal_unsupported` | 409 | The computer's program has no terminals, or not of this kind. |
| `node_terminal_folder_gone` | 409 | The folder isn't on the computer's list any more, or can't be opened. |
| `node_terminal_limit` | 409 | Four terminals are open on the computer, or eight of the person's in all. |
| `node_terminal_busy` | 409 | The computer is about to update or stop, the server is stopping, or it couldn't check the login just now. |
| `node_terminal_failed` | 502 | The shell didn't start, or the computer's answer wasn't one the server accepts. |
| `node_terminal_not_found` | 404 | No open terminal with that id on this computer of the caller's: the same answer for an ended and an unknown one. |
| `two_factor_clear_own` | 400 | An admin turns off their own two-factor login in Settings, not by clearing it. |
| `two_factor_clear_elsewhere` | 403 | The member also belongs to a workspace the caller doesn't administer. |
| `two_factor_enrolment_required` | 403 | The workspace [requires two-factor login](#put-apiworkspacesworkspacetwo-factor-requirement) and the caller, or the access token's owner, signed in with a password and has none on. The enrolment routes and sign-out still work. |
| `two_factor_requirement_self` | 409 | An admin who signs in with a password and has no two-factor login on asked to turn the requirement on: they would lock themselves out. |
| `too_many_resets` | 429 | Too many reset emails asked for from this address or for this email, or the server is busy taking in requests for them; `Retry-After` says when to try again. |
| `too_many_invite_emails` | 429 | Too many invitations emailed by the admin, or to the address, lately; `Retry-After` says when to try again. |
| `password_login_disabled` | 403 | Passwords are turned off on this server ([sso.md](sso.md#turning-passwords-off)): logging in, a new account with a password, making a reset link and using one answer this. |
| `sso_unknown_provider` | 404 | No such single sign-on provider. |
| `sso_failed` | 502 | The provider didn't answer. As `?sso_error=`: the provider or the exchange failed, or the person declined (details are in the server's log). |
| `sso_expired` | | Only as `?sso_error=`: the sign-in's state is missing, doesn't match the browser's cookie, expired or was used already. Start again. |
| `sso_email_unverified` | | Only as `?sso_error=`: the provider gave no email, or didn't verify it. |
| `sso_google_email_untrusted` | | Only as `?sso_error=`: with Google, the email can't link an account or make one from an invite unless it ends in `@gmail.com` or the ID token has an `hd` claim (a Google Workspace account). |
| `sso_no_account` | | Only as `?sso_error=`: no account has the email, and no invite is pending for it. |
| `sso_account_linked_elsewhere` | | Only as `?sso_error=`: the email's account is linked to another identity of this provider. |
| `space_not_found` | 404 | No such space, or the caller can't read it. |
| `space_read_only` | 403 | The caller may only read this space. |
| `space_archived` | 403 | The space is archived, so read-only. |
| `space_name_length` | 400 | A space's name must have 1 to `max` characters. |
| `space_not_workspace_member` | 404 | The user isn't a member of the space's workspace. |
| `space_already_member` | 409 | The user is already a member of the space. |
| `space_member_not_found` | 404 | The user isn't a member of the space. |
| `board_archived` | 403 | The board is archived, so it and its cards are read-only. |
| `board_changed` | 409 | The board changed since the client read it; `current` is the board as it is now. |
| `card_changed` | 409 | The card changed since the client read it; `current` is the card as it is now. |
| `board_name_length` | 400 | A board's name must have 1 to `max` characters. |
| `card_title_invalid` | 400 | A card's title must be one line of 1 to `max` characters. |
| `card_body_too_long` | 400 | A card's body is over `max` KiB. |
| `comment_length` | 400 | A comment is blank, or over `max` KiB. |
| `blocked_reason_length` | 400 | A blocked reason must have 1 to `max` characters. |
| `too_many_links` | 400 | A card links to more than `max` documents, conversations or cards it waits for. |
| `doc_path_invalid` | 400 | `path` isn't a document path within the space, like `notes/plan.md`. |
| `assignee_no_access` | 400 | The assignee isn't a member of the workspace who can read the space. |
| `card_blocker_not_found` | 400 | Card `id`, which the card would wait for, isn't on the board (any more). |
| `card_due_invalid` | 400 | A due date (or `due_before`, `due_after`, `today`) isn't a calendar date like `2026-03-31`. |
| `card_label_invalid` | 400 | A label must be 1 to `max` characters, on one line. |
| `too_many_labels` | 400 | A card has more than `max` labels, or a list filters by more than `max`. |
| `app_offline` | 409 | The app is offline: restore it to launch it or run its actions. |
| `app_changed` | 409 | The app changed since the client read it; `current` is the app as it is now. |
| `app_name_length` | 400 | An app's name must have 1 to `max` characters. |
| `app_icon_invalid` | 400 | An app's icon must be one emoji, or empty to show the initials of its name. |
| `too_many_apps` | 409 | The space has `max` apps. |
| `gallery_reviews_full` | 409 | The caller already has `max` gallery submissions waiting for review in this workspace. |
| `app_preview_full` | 409 | A [preview](#post-appsapppreview) holds `max_rows` sample rows already. |
| `app_preview_too_large` | 413 | A preview's request, with all its sample rows, is over `max_mib` MiB. |
| `app_forbidden` | 403 | The space allows it, but the caller's roles in the app don't: `capability` is `design`, `publish`, `submit`, `modify_records` or `manage_roles`. |
| `app_definition_version` | 400 | The definition's `definition_version` is `version`, which this server doesn't read (it reads up to `supported`). |
| `app_icon_path` | 400 | The icon `component`'s `svgPath` isn't SVG path data: it must start with `M` or `m` and hold only path commands, numbers, signs, decimal points, exponents, commas and spaces, at most `max` characters ([The definition](#the-definition), Icons). |
| `app_icon_label` | 400 | The icon `component` is in a `Button` or a `Modal`'s trigger that shows only icons, none with an `accessibility.label` ([The definition](#the-definition), Icons). |
| `app_not_published` | 409 | The app has no release yet: it is a draft, so it can't be launched or have its actions run. |
| `app_release_not_found` | 404 | The app has no such release. |
| `app_schedule_not_found` | 404 | The live release of the app doesn't declare a schedule with that name ([Schedules of an app](#schedules-of-an-app)). |
| `app_release_outdated` | 409 | An action from release `release` that the live release `live` can't take; reload the app. |
| `app_release_incompatible` | 409 | A rollback to a release the app's data doesn't fit; `fields` names the fields that don't. |
| `app_release_already_live` | 409 | The release to roll back to is the live one. |
| `app_nothing_to_publish` | 409 | The draft is the live release's definition. |
| `home_widget_not_found` | 404 | The app's live release offers no widget with that id. |
| `home_limit` | 409 | A person has at most `max` widgets (or pins) in a workspace, and a space at most `max` default widgets (or pins). |
| `home_order_invalid` | 400 | The ids to put in order aren't all the caller's own placements of that kind, or one is listed twice. |
| `home_defaults_shared` | 409 | Defaults are only for the apps of shared spaces. |
| `desk_changed` | 409 | The desk's `version` is not the stored one; `current` holds the stored desk. |
| `desk_invalid` | 400 | The layout breaks a rule of the format; `reason` is a closed word such as `too_many_tabs`. |
| `desk_name_invalid` | 400 | A desk's name is empty after trimming, longer than `max` (60) characters or has a control character. |
| `desk_name_taken` | 409 | The person already has a named desk with that name in the workspace, compared without regard to case. |
| `desk_limit` | 409 | A person has at most `max` (20) named desks in a workspace. |
| `agent_private_limit` | 409 | A space has at most `max` (500) files and folders hidden from agents. |
| `desk_main` | 400 | The main desk has no name to change and can't be deleted. |
| `desk_order_invalid` | 400 | An order of desks must list each of the person's named desks exactly once. |
| `audit_time_invalid` | 400 | The audit log's `from` or `to` is outside the years 1000 to 9999. |
| `audit_scope_required` | 403 | The audit export was called with an access token that lacks the `audit:read` scope. |
| `audit_export_rate_limited` | 429 | The workspace exported its audit log 60 times in the last hour; `Retry-After` says when to try again. |
| `app_migration_required` | 409 | The publish changes the collection in ways stored rows are affected by; `changes` lists them, to acknowledge. |
| `app_migration_unneeded` | 409 | The publish acknowledges changes it doesn't make; `changes` lists them. |
| `app_migration_invalid` | 400 | An acknowledgement that is malformed: an unknown `change`, a field that is no name, or one twice. |
| `app_effect_target` | 400 | An effect of the definition targets space `space_id` (or a board of it) that the person saving, publishing or rolling back the app can't use (write, for an effect that makes or moves something; read, for a route), or that is in another workspace than the app's, whatever they may do there. |
| `app_effect_target_unset` | 400 | The draft has an effect with no board chosen yet (a template's, or a copy's whose boards its copier can't write): choose one (`POST …/effect-board`) before publishing; `action` names the first. |
| `app_gallery_not_found` | 404 | No app with that id is available to install from the gallery. |
| `app_template_not_found` | 404 | No app template has that id. |
| `app_template_board` | 400 | The template needs a board and none was given, or takes none and one was. |
| `app_operation_invalid` | 422 | An action's `operation` isn't 8 to 64 letters, digits, `-` or `_`. |
| `app_operation_reused` | 409 | The `operation` was used before for a different request. |
| `app_token_rate_limited` | 429 | The caller's access tokens ran their budget of actions in this workspace (60 a minute); `Retry-After` says when to try again (params: `max`, `seconds`). |
| `app_effects_backlog` | 409 | The app has `max` effects waiting: the action changed nothing. |
| `app_effect_not_failed` | 409 | Only a failed effect is retried. |
| `app_effect_not_retryable` | 409 | A `send_message` entry whose send ended (the ledger says failed or unknown), or that an agent queued and so never reached the sender, is not retried: a retry could only repeat the outcome. Its `can_retry` is `false`. If its outcome is unknown, the customer may have the reply: the web app's text says so and tells the person to check with the customer before replying again (a mailbox's Sent folder may not show a reply that was delivered); it gives no instruction to retry or to run the action again. |
| `app_integration_unapproved` | 409 | The release has no approved contract for the slot `slot`, or the integration it was approved with is switched off or no longer allowed in the app's space. It also refuses an action run whose `send_message` effect would be queued under such a slot: nothing is queued. |
| `app_integration_slot_unknown` | 404 | The draft declares no slot `slot`. |
| `app_integration_contract_changed` | 409 | The draft's contract is no longer the one the request named: read it again. |
| `app_reply_channel_unavailable` | 409 | Publishing or rolling back a release with a `send_message` effect is refused: the integration its messages slot was approved with can't reply right now: it isn't a Meta integration with an access token, the pinned Graph version and either the WhatsApp phone number ID or, without one, the Instagram account ID, or a mailbox (`email_imap`) with `smtp_host`, `smtp_port` (465 or 587), `from_address` and an app password that opens, or the effect's `channel_field` is a choice that lacks the channel the integration replies on (params: `slot`). An approval whose integration is switched off or not allowed in the app's space is `app_integration_unapproved` instead. |
| `app_integration_not_pending` | 409 | The request was already decided. |
| `app_integration_not_approved` | 409 | Only an approval can be revoked. |
| `app_integration_approval_not_found` | 404 | No such request in the workspace. |
| `app_integration_kind_mismatch` | 422 | The integration's provider doesn't do the kind `kind`. |
| `app_integration_disabled` | 409 | The integration is switched off. |
| `app_integration_space_not_allowed` | 409 | The integration isn't allowed in the app's space (approve with `allow_space`, or allow it first). |
| `app_data_source_unapproved` | 409 | The release has no approved contract for the data source `slot`. |
| `app_data_source_slot_unknown` | 404 | The draft declares no data source `slot`. |
| `app_data_source_contract_changed` | 409 | The draft's data source contract is no longer the one the request named: read it again. |
| `integration_unavailable` | — | A failed `create_payment_link` entry: the live release's approved contract no longer covers it, the integration is switched off or not allowed in the app's space, or its key can't be read. The same code ends a `send_message` entry whose approved contract, integration or space no longer allows the reply, or that has no sender registered; nothing was sent, except when it is raised while a reply the provider accepted is completed (the ledger says `sent`: the provider returned a message id): such an entry can be retried (`can_retry`), and the retry only finishes it and never sends the reply twice. The web app's text for this code is the same whether or not the entry can be retried and whoever looks at it (it does not choose by `can_retry`): it says what happened, that the customer may have the reply if the provider had already accepted it, and to check with the customer before replying again, with no instruction to retry or to send again. An email reply also ends with it, with nothing sent and the ledger `failed` (the entry can't be retried), when the mailbox's settings (its IMAP, outgoing or sending address settings) or its app password changed between the start of the send and the mail server's go-ahead for the text. |
| `integration_message_send_unavailable` | — | A failed `send_message` entry whose mailbox integration has no outgoing mail settings (`smtp_host`, `smtp_port` and `from_address` are all or none), so it only receives; nothing is sent. |
| `integration_amount_refused` | — | A failed `create_payment_link` entry: the amount is zero or less, not a number, or has more decimals than the currency. |
| `integration_amount_above_max` | — | A failed `create_payment_link` entry: the amount is above the admin's ceiling (params: `max`, `currency`). |
| `integration_currency_refused` | — | A failed `create_payment_link` entry: the currency isn't one the integration allows (params: `currency`). |
| `integration_unreachable` | — | The IMAP server could not be reached or verified (an address the egress policy refuses is `egress_refused` instead, in the check's answer). A `send_message` entry on email ends with it when the outgoing mail server could not be reached or its TLS failed before the text was sent; nothing was sent. |
| `integration_folder_missing` | — | The IMAP folder does not exist. |
| `integration_credentials_refused` | — | A failed `create_payment_link` entry: the provider didn't accept the integration's key. A `send_message` entry ends with it when WhatsApp or Instagram did not accept the integration's access token (code 190) or, on email, when the outgoing mail server refused the mailbox's login and app password; nothing was sent. |
| `integration_provider_refused` | — | A failed `create_payment_link` entry: the provider refused the request, for good. |
| `integration_provider_unreachable` | — | A `create_payment_link` entry the provider didn't answer: tried again, then failed. |
| `integration_account_changed` | — | A failed `create_payment_link` entry whose unfinished payment link was asked in another provider account, or in the other mode (test or live: one Stripe account has both, with one id) than the integration's key belongs to now (including a key saved after the call's credentials were read and before it was written ahead): nothing is looked up or made in the new account or mode. The old link is neither cancelled nor known to be unpaid: an admin first reconciles the original payment in the original account (if it was paid, nothing is recreated; if not, the old link is made unable to take payment), and only then runs the action again, which is a new entry with a new reference. |
| `integration_changed` | — | A failed `create_payment_link` entry whose reference was made under another integration than the slot is bound to now, whether or not it has its link: nothing is asked of the provider and the link is never written to the record. The link made is neither cancelled nor known to be unpaid: an admin first reconciles it as above, and only then runs the action again. |
| `integration_outcome_unknown` | — | A failed `create_payment_link` entry whose call's outcome at the provider never became known: the provider may or may not have made the link, nothing under another key is made (a second link could be paid twice), and for 6 hours the entry looked for the call's object by its own token and asked again under the same key without learning it. An admin checks the provider's account and has the entry retried (if the link is there) or confirms that no link exists ([below](#confirm-that-no-payment-link-exists)). A `send_message` entry ends with it when the request left and no answer proved the outcome: the message may or may not have reached the customer, it is never sent again by the entry or its retry. The web app's text says taskto couldn't confirm whether the reply was sent, and, for an email reply, that the mailbox's Sent folder may not show it even when the customer has it; it ends with the line to check with the customer before replying again, as the texts for `integration_unavailable`, `app_effect_space_changed`, `integration_message_send_unavailable`, `integration_unreachable`, `integration_credentials_refused` and `app_effect_not_retryable` do. The texts for `integration_message_refused` and `integration_condition_changed` report that nothing was sent and carry no such line. No text gives an instruction to retry or to send again, and none says a reply that may have gone out was not sent. |
| `integration_link_lookup_pending` | — | A waiting `create_payment_link` entry (not a failure): a call may have run at the provider and nothing said what it made, so only the call's object is looked for and the call asked again under the same key, for at most 6 hours, and nothing under another key is made meanwhile. Failed reads and calls in that time don't end it early or use up the entry's tries. |
| `integration_condition_changed` | — | A failed `create_payment_link` entry: the record was changed so that it no longer meets the `when` condition of the action's link, before the link was asked for. Nothing was created and nobody needs to approve anything; make the change again when the record qualifies. A `send_message` entry ends with it when the record no longer meets the effect's `when` before the first attempt; nothing was sent. |
| `integration_condition_changed_link_kept` | — | A failed `create_payment_link` entry: the record was changed while the provider was making the link, so that it no longer meets the `when` condition of the action's link. The link exists at the provider and stays with the entry (a payment on it is still recorded, and the admins are told when the app's rule leaves the record unchanged), but it isn't written to the record. Retry the entry (or run the action again) once the record meets the condition again to write that same link: no second link is made for the record while this one may still be paid. |
| `app_effect_space_changed` | — | A failed `create_payment_link` entry: the app moved to another space after the payment was queued (a move clears the app's approvals, so what was queued was never approved there). Start the payment again. A failed `send_message` entry ends with it too when the app moved after the reply was queued: either before the send (nothing was sent) or after the provider accepted the reply and before the entry was completed (the ledger says `sent`), so the web app never says nothing was sent: its text says the reply may already have gone out and tells the person to check with the customer before replying again, with no instruction to retry or to send again. The entry can never finish in the new space (retrying it fails the same way) and a new Send reply there needs the integration approved again. |
| `integration_nothing_to_confirm` | 409 | The payment link entry isn't one whose unknown outcome ended in `integration_outcome_unknown` (or it was confirmed already). |
| `integration_mode_change_refused` | 409 | A change of an integration's key or settings refused because it would switch the integration to the other mode (test or live) while `count` payment links made in its current mode may still be paid. Wait until they are paid or expire (or, for one whose outcome is unknown, confirm that none exists), then change the key. A new key of the same mode is always accepted. |
| `integration_link_attempt_changed` | 409 | An admin's confirmation that no payment link exists, refused because it names another attempt than the one that waits now, or another call went out under that attempt since the list showed it (the entry was retried): what the admin checked at the provider may not be all there is. They read the list again and check the provider again. |
| `integration_link_not_confirmable` | 409 | An admin's confirmation that no payment link exists, refused because the server itself saw something of the reference at the provider (a call's answer named an object, or a lookup found one carrying the reference's token, whose state could not be read) or one of the reference's keys was already resolved (an earlier key's object was seen expired, or an earlier confirmation): a new key could make a second payable link. A person reconciles the payment in the provider's account. |
| `integration_link_already_paid` | — | A failed `create_payment_link` entry whose earlier try's payment link was found paid (a completed Checkout Session), or no longer able to take payment for a reason that doesn't say it wasn't paid (a Payment Link deactivated or at its limit): nothing is made. An admin reconciles that payment in the provider's account before running the action again. |
| `integration_link_still_open` | — | A failed `create_payment_link` entry: the record's earlier payment link may still take payment (it is open, still being made, or its outcome is unknown) and isn't one this entry can give again: it asks another amount or currency, it reads the same money from other fields of the record than this entry, the record has more than one such link (left by an older server), or another object under the token of one of the earlier link's keys (left by a call whose answer was lost) may still be paid although the saved link has expired. No second link is made: a record has one payable link at a time, whatever field it is written to. Once that link has expired at the provider, run the action again. |
| `integration_amount_changed` | — | A failed `create_payment_link` entry: the record's amount or currency is no longer what the entry was queued with (it failed before it made anything, and was retried after the record changed). Nothing was made; run the action again to ask for the record's money as it is now. |
| `integration_event_unavailable` | — | A failed payment event: the app's approval was withdrawn, the integration is switched off or not allowed in the space, or the live release has no such slot. |
| `integration_event_integration_changed` | — | A failed payment event: the app's slot is bound to another integration than the one whose payment this is. |
| `integration_event_app_offline` | — | A failed payment event: the app is offline or not published, or its space is archived. |
| `integration_event_record_gone` | — | A failed payment event: the record or its app is gone, or is in another workspace. |
| `integration_event_record_refused` | — | A failed payment event: the record, as the payment would change it, doesn't fit the app, or a storage quota has no room for the change. |
| `integration_amount_mismatch` | — | A failed payment event: the amount or currency isn't what the payment link asked (a refund: another currency, or more than was paid). Not applied. |
| `integration_event_payment_unknown` | — | A full refund of a payment no ref has been paid by yet, which a ref of the integration may still be paid by: it waits for that payment (pending) for up to 72 hours, then fails. The payment's arrival tries it again, even after it failed. |
| `integration_event_ref_unknown` | — | An ignored event: no payment link of this integration has its token or payment. |
| `integration_event_mode_mismatch` | — | An ignored event: live money for a link made in test mode, or the other way round. |
| `integration_event_duplicate` | — | An ignored event: the payment or end the ref already has. |
| `integration_event_late` | — | An ignored event: the ref has moved past what it says. |
| `integration_event_no_handler` | — | An ignored event: the app declares nothing for it; the ref moved, the record didn't. |
| `integration_event_condition_unmet` | — | An ignored event: the record didn't meet the handler's `only_if` rule; the ref moved, the record didn't. |
| `integration_event_partial_refund` | — | An ignored refund of part of the payment. |
| `integration_event_second_payment` | — | An ignored payment on a ref that was paid already, kept for the admins to reconcile. |
| `integration_event_not_found` | 404 | The retry names an event that isn't this integration's. |
| `integration_event_not_retriable` | 409 | The retry names an event that didn't fail. |
| `app_roles_invalid` | 400 | The role assignments name an unknown role, give a user no roles or twice, or are too many. |
| `app_roles_not_member` | 400 | A role is for someone who can't read the space. |
| `app_roles_lockout` | 400 | The assignments would take the caller's own right to manage the app's roles. |
| `app_agent_model_cli` | 400 | The model chosen for an app's agent turns is one of a CLI subscription login (a provider whose id starts with `cli-`): choose a model of a provider account ([Agent consent of an app](#agent-consent-of-an-app)). |
| `app_agent_timed_out` | — | The agent turn exceeded 30 minutes and was stopped. |
| `app_agent_no_reply` | — | The agent turn ended unsuccessfully or without a reply. |
| `app_agent_no_consent` | — | A failed `run_agent` entry: the person who ran the action has no consent for this app, or the model it names isn't one they may use now (the provider was removed or isn't theirs any more). Nothing was sent to a model; they grant the consent again, then retry ([Agent turns](#agent-turns)). |
| `agent_space_denied` | — | A failed `run_agent` entry: the workspace's agent policy denies the app's space, when the entry is admitted or when its reply is to be written. Nothing was sent or written, and the refusal is counted as `space_denied` in [agent activity](#agent-activity); retry once the policy allows the space ([Agent turns](#agent-turns)). |
| `app_agent_daily_limit` | — | A waiting `run_agent` entry (not a failure): the person has started 50 agent turns in the last 24 hours, or has 3 running; it runs when a place frees up (params: `per_day`, `at_once`). |
| `app_agent_unavailable` | — | A waiting `run_agent` entry (not a failure): the server's agent runtime is off or not answering; it runs when it is back. |
| `app_row_not_found` | 422 | The action names a row the app doesn't have (any more), or one the caller may not change. |
| `app_record_conflict` | 409 | The record changed since the client read it (or isn't deleted, for a restore); `params.id` is its ID, and `current` is the record as an item as it is now, only when the caller may read it. |
| `app_query_cursor` | 400 | The `cursor` of a records query isn't one this query gave (it is another query's, another person's or damaged): start again from the first page. |
| `app_query_field` | 400 | A records query names a `field` the live release doesn't declare, or can't use that way (a sum of text, a deletion time of live records). |
| `app_query_condition` | 400 | A filter's operator or value doesn't fit its `field` (`op` says which operator), or the field holds photos, a signature or a location, which can't be filtered by. |
| `app_field_required` | 422 | The action leaves out `field`, which the app requires. |
| `app_field_too_long` | 422 | The value of `field` has more than `max` characters. |
| `app_field_not_number` | 422 | The value of `field` isn't a number. |
| `app_field_too_small` | 422 | The value of `field` is under `min`. |
| `app_field_too_large` | 422 | The value of `field` is over `max`. |
| `app_field_not_date` | 422 | The value of `field` isn't a date, `YYYY-MM-DD`. |
| `app_field_not_time` | 422 | The value of `field` isn't a time, `HH:MM` on a 24-hour clock. |
| `app_field_not_option` | 422 | The value of `field`, a choice, isn't one of its options (or is several of them). |
| `app_field_required_when` | 422 | `field` is required when the row meets the condition its `required_when` rule sets, and the action leaves it out. |
| `app_field_files` | 400 / 422 | The value of `field`, an attachment field, isn't a list of at most `max` different attachment ids. |
| `app_attachment_bad` | 422 | An attachment named in a record can't be used there: it isn't the caller's own upload for that `field` of this app, isn't finished, or is in a record already. The reason is never told, so someone else's id isn't told from one that doesn't exist, and the whole change is refused. |
| `app_attachment_type` | 400 | The file isn't a JPEG, PNG or GIF picture the server can read, or has more pixels than it takes (`max_megapixels`); the upload is removed. |
| `app_upload_size` | 400 | The declared size of an upload is 0 or over the `max` bytes `field` takes. |
| `app_upload_offset` | 409 | A chunk wasn't at the offset the server is at, or the upload isn't complete: `params.offset` is the bytes the server has, where to continue from. |
| `app_upload_state` | 409 | The upload can't take that now: it is finalized already (a chunk), or a record holds it (abandoning it). |
| `app_upload_chunk` | 413 | A chunk is over 2 MiB, or runs past the declared size; `params.max` is what it may be. |
| `app_uploads_pending` | 409 | The caller has `max` photos in this app that are in no record yet. |
| `app_files_full` | 409 | The app's attachments would take it over `max_mib` MiB in all. |
| `app_files_unavailable` | 503 | This server keeps no files for apps. |
| `app_field_not_location` | 422 | The value of `field`, a location field, isn't `{lat, lon, accuracy_m, captured_at, source}` within bounds ([Location, signature and barcode fields](#location-signature-and-barcode-fields)). |
| `app_field_location_future` | 422 | A location's `captured_at` is more than five minutes ahead of the server's clock. |
| `app_field_not_signature` | 422 | The value of `field`, a signature field, isn't the id of one attachment. |
| `app_field_not_barcode` | 422 | The value of `field`, a barcode field, isn't the text of a code (no control characters, within `max_length`), or isn't valid for the `format` the field reads. |
| `app_field_locked` | 422 | `field` holds a captured location or a signature, which no later change may alter or clear unless the field says `editable`. |
| `app_payment_link_open` | 422 | `field` is the amount or the currency a `create_payment_link` effect of the app reads, and the record's payment link may still be paid: an entry of the effect waits to run, or the link is open, still being made or of unknown outcome. Refused for every write of the record (a person's, an action's, the agent's `run_app_action`, which answers 422 with this code too, and an integration event's handler), and for a publish or a rollback whose release would read that field's money otherwise (another type, other currencies). The change is refused whole; it can be made once the link has expired ([integrations.md](integrations.md#payment-links)). |
| `app_action_needs_person` | 422 | An agent (the agent's tools, MCP, a CLI turn or an access token) ran an action whose live release, or the release it names, has a `send_message` effect, or a waiting entry of such an action was queued by an agent and has no recorded send: only a person sends a message. The action is refused whole (nothing is written, queued or kept as an operation) and a waiting entry fails with this code before the sender is called; a matching, already saved operation key still answers with its stored receipt. An entry an agent queued whose send the ledger recorded keeps that outcome (`integration_outcome_unknown`, `integration_message_refused`, or completes when the provider had accepted it) and is never sent again. The agent's `run_app_action` answers 400 with it. `list_app_actions` shows such an action as not allowed to the agent. |
| `app_action_field_outside_scope` | 422 | The action declares `"writes"` and its context names a field outside that list (`field` says which). Refused before anything is written, queued or kept as an operation, for everyone who runs the action (a person, offline sync, an agent's tool, MCP, an access token). The agent's `run_app_action` answers 400 with it. |
| `app_signature_type` | 400 | The picture uploaded for a signature field isn't a PNG; the upload is removed. |
| `offline_downloads_disabled` | 403 | An admin turned off downloading this space's apps for offline use. |
| `session_account_changed` | 409 | The request names (`X-Taskto-Expected-User`) another account than the session's: a queue made by one account is being sent with another's session. Nothing was done. |
| `session_replaced` | 409 | The request names (`X-Taskto-Expected-Session`) a login other than the one that sends it: the same account signed in again in another tab, so a page that was opened under the older login would otherwise act under the newer one. Nothing was done, and nothing else was looked at (a wrong password is not counted). |
| `request_too_large` | 413 | The request's body is over `max` bytes. |
| `doc_not_found` | 404 | No such document, folder or version in the space. |
| `doc_name_invalid` | 400 | `name` can't be a path in a space: empty parts, `..`, `.git`, `.taskto` (the server's own storage), a leading `/`, backslashes or control characters. |
| `doc_path_too_long` | 400 | A path has at most `max` bytes. |
| `doc_path_too_deep` | 400 | A path has at most `max` levels of folders. |
| `doc_name_too_long` | 400 | A file or folder name has at most `max` bytes. |
| `doc_message_invalid` | 400 | A change's message is one line of at most `max` characters. |
| `doc_not_utf8` | 400 | The Markdown document `path` isn't UTF-8 text. |
| `upload_secret_found` | 422 | The workspace blocks uploads that hold a secret, and line `line` of `path` looks like one of kind `kind`. Nothing was written. |
| `upload_scan_invalid` | 400 | The mode of the upload scan isn't `off`, `warn` or `block`. |
| `doc_conflict` | 409 | The change conflicts with the space's documents as they are now. |
| `doc_changed` | 409 | `path` has changed since the version the change was based on. |
| `doc_deleted` | 409 | `path` was deleted since the version the change was based on. |
| `doc_exists` | 409 | `path` already exists: to replace it, send the version you edited as `base_version`. |
| `doc_case_conflict` | 409 | `name` differs only by case, or by how an accent is written, from `other`, which exists. |
| `doc_path_taken` | 409 | A folder is at `path`, or a file is where one of its folders would be. |
| `doc_move_into_itself` | 400 | A folder can't be moved into itself (`path`). |
| `doc_move_kind` | 400 | The unversioned file `path` can't become a Markdown document, or the other way round. |
| `doc_delete_folder` | 400 | `path` is a folder: delete its documents. |
| `file_too_large` | 413 | `path` is over the limit of `max` bytes. |
| `knowledge_full` | 507 | The space's knowledge base is full. |
| `quota_workspace` | 507 | The write would take the workspace over its storage quota of `max_mib` MiB. |
| `quota_user` | 507 | The write would take the private space over its storage quota of `max_mib` MiB. |
| `quota_unavailable` | 503 | The storage in use couldn't be measured; the write was refused, and trying again may work. |
| `doc_not_kept` | 410 | Only the current version of an unversioned file is kept. |
| `search_query_required` | 400 | A search needs something to search for. |
| `search_query_too_long` | 400 | A search is at most `max` bytes of text. |
| `search_query_no_words` | 400 | The search has no words to search for. |
| `conversation_not_found` | 404 | No such conversation of the caller's, or shared with them, in the workspace. |
| `conversation_archived` | 409 | The conversation is archived: unarchive it first. |
| `conversation_note_invalid` | 400 | A note must have 1 to `max` characters. |
| `conversation_title_invalid` | 400 | A title must have at most `max` printable characters. |
| `conversation_lost` | 410 | The agent runtime no longer has the conversation's content. |
| `conversation_no_model` | 409 | The conversation has no model: choose one. |
| `conversation_preview_changed` | 409 | The reviewed text or public link version changed. Reload the link and preview again. |
| `conversation_preview_empty` | 409 | The conversation has no publishable owner request. |
| `conversation_preview_large` | 413 | The history exceeds the snapshot limits. |
| `conversation_copy_guest` | 403 | Only a viewer or participant can copy a shared conversation. |
| `conversation_copy_empty` | 409 | There is no message or reply text to copy. |
| `conversation_copy_large` | 413 | The copy would exceed 4,096 messages or 1 MiB of text. |
| `conversation_read_only` | 403 | The conversation is shared with the caller to read: only its owner and the people it lets post (participants) can send to it or stop it. Only the owner can add a note, continue it or list its continue models, rename or archive it, change its model (a message that names a model included), answer its permission questions or share it, and a reader or participant can only remove themself. |
| `conversation_rate_limited` | 429 | A participant sent more than 30 messages to the conversation in 10 minutes; `Retry-After` says how many seconds to wait. The owner is not limited. |
| `conversation_private_attachments` | 409 | The conversation is bound to a skill folder, or contains an attached private transcript, attached files, or a link to a personal file (in a message, a note, the title or the prompt of a routine, app or child start), or a successful result of the agent's `read_file` or `search_files` (text from a cloud file source) or of any of its personal-browser tools that returns a page's title, URL or text (`browser_tabs`, `browser_open`, `browser_navigate`, `browser_snapshot`, `browser_click`, `browser_type`, `browser_press`, `browser_help`; a refused call is not one), and cannot be shared, copied or published. The server records the read in the conversation itself (`owner_only_content`), in one conditional write made after the reply is built and size-checked and right before it is released (a reply refused for its size, or one that finds a reader, leaves no mark), over the agent runtime's tools and over MCP alike, so a CLI turn's read is covered too. |
| `conversation_no_held_parts` | 409 | A [choice about hidden parts](#post-apiworkspacesworkspaceconversationsconversationheld-parts) of a conversation that has none waiting: it was chosen already, nobody reads it, it is trashed, or it is still being classified. Nothing changed. |
| `conversation_files_shared` | 409 | A message with `attachments`, or a message, note or title that links to a personal file, was sent to a conversation that other people can read (shared with anyone). Nothing was sent. |
| `assistant_request_files` | 409 | The owner accepted a connected assistant's request whose attached file has changed or is no longer available, or whose attachments the agent policy no longer allows. Nothing was started. |
| `conversation_file_invalid` | 400 | An entry of `attachments` is unavailable in My Files, has changed since it was selected, is repeated, is longer than 1024 bytes or contains a control character; or there are more than `max` (10) entries, or their names are too long for one message. Nothing was sent. |
| `conversation_shared_cli` | 409 | The conversation is on a CLI model (`cli-…`) and the request would let others post in it: sharing with the role `participant`, or, while it has participants, `PUT …/model`, `POST …/continue` or a message that names a CLI model. Nothing changed. |
| `conversation_shared_tools` | 403 | The agent's tool call for a conversation that has participants: taskto's tools, the browser's and the CLI turns are off in it (the tool's error says so). |
| `conversation_file_sources_private` | 403 | The agent's `list_file_sources`, `search_files` or `read_file` call for a conversation that anyone else can read (a viewer included): a person's cloud files are read only in a conversation nobody else can read. Nothing was read. |
| `conversation_browser_private` | 403 | The agent's call of a personal-browser tool that returns a page (`browser_tabs`, `browser_open`, `browser_navigate`, `browser_snapshot`, `browser_click`, `browser_type`, `browser_press` or `browser_help`) on the personal browser (the signed-in one) for a conversation that anyone else can read: its pages are private to the person signed in. The testing browser is not refused. Nothing was read. |
| `conversation_members_limit` | 409 | A conversation is shared with at most `max` people. |
| `conversation_member_not_found` | 404 | That person doesn't have the conversation shared with them. |
| `conversation_member_exists` | 409 | A share request with `"if_new": true` named a person who already has the conversation shared with them. Nothing changed. |
| `conversation_busy` | 409 | The conversation is working: a continue is only for an idle one. Also, a message that names an agent is still changing the conversation's model, so `PUT …/model` or `POST …/continue` gave up waiting for it (a few seconds), and nothing changed. Also, the conversation was on another model than the one the request had read, because another request changed it meanwhile: the runtime made no change for that stale operation (a mention that had already switched the model keeps its switch), read the model and try again. |
| `conversation_moved` | 409 | The conversation has entries after the one the continue was for: it was already continued, or changed meanwhile. |
| `conversation_queued` | 409 | A message was sent while the failed reply was still being worked on, and it is waiting behind it: a continue would answer that message instead of retrying the failed one, so nothing is started and the message keeps its place. The next message placed in the conversation starts the queued messages' own turns first, each answered separately, and then gets its own reply. A conversation that is working answers `conversation_busy` instead, with or without a message queued. |
| `model_unavailable` | 409 | The caller can't run that model now: a CLI whose account isn't connected, or that the member's account mode leaves no account for. |
| `agent_off` | 503 | The agent runtime is off: the server runs without `-agent`. |
| `agent_not_ready` | 503 | The agent runtime is starting or restarting, or the 20 seconds to admit a message ran out on an overloaded server; `Retry-After` says when to try again. The message may already have reached the runtime when the time ran out, so retry a send with the `request_id` it had: the message is then never sent twice. |
| `model_unknown` | 400 | The caller may not use that model, or it isn't configured. |
| `too_many_streams` | 429 | The caller has `max` event streams open (conversations and live resources count separately): close one first. |
| `instance_streams_full` | 429 | The server's `max_open_streams` limit is reached: that many live streams (conversations and live resources together, every person's) are open, so a new one is refused until one closes; open streams are never closed by the limit. The per-person `too_many_streams` is checked first and stays. |
| `instance_turns_busy` | 429 | The server's `max_concurrent_turns` limit is reached: that many agent turns (the built-in agent's and the coding agents', every person's) are running, so a new turn is refused before anything is sent and nothing is recorded; running turns are never stopped. Try again in a moment. |
| `whiteboard_invalid` | 400 | The content or an operation isn't a valid whiteboard (a wrong version, an unknown element type, an unknown property in an operation, a value of the wrong kind, an unsafe link). |
| `whiteboard_files` | 400 | A document carries images' bytes in `files`. A whiteboard names its images, which are uploaded to it; open the file in an Excalidraw and copy its shapes into a board instead. |
| `whiteboard_image_missing` | 404, 409 | The whiteboard has no such image: reading one (404), or an element or a document that names one that was not uploaded to this very board (409). |
| `whiteboard_image_too_large` | 413 | An image is over 10 MiB (`max_mib`). |
| `whiteboard_image_type` | 415 | The bytes aren't a whole PNG, JPEG, WebP or GIF. |
| `whiteboard_image_pixels` | 413 | An image has too many pixels for its kind, or a side over 16,384 (`max_megapixels`, `max_side`). |
| `whiteboard_image_conflict` | 409 | The id of an upload is already another image's in this space. |
| `whiteboard_images_limit` | 413 | The board would go over 100 images, 100 MiB of images or 200 megapixels (`max`, `max_mib`, `max_megapixels`). |
| `whiteboard_images_too_quick` | 429 | One person has more than 4 image uploads at once, or sent more than 120 in a minute. |
| `whiteboard_outdated` | 400 | The request doesn't say `format` 2, the whiteboard format this server speaks: the page is older or newer than the server. Reload it. |
| `whiteboard_limit` | 413 | A whiteboard would go over its limits: 5000 elements, 256 KiB of text in all, 20,000 points in one line, 1 MiB for one element, 8 MiB as a file, or [patterns](whiteboard.md#patterns) too costly to draw. |
| `whiteboard_rate_limited` | 429 | One person sent more than 120 batches of operations in 10 seconds. |
| `whiteboard_cursor_rate_limited` | 429 | One person sent more than 20 pointer positions in one second. |
| `live_closed` | 503 | A live stream was asked for while the server is shutting down. |
| `cli_permission_not_found` | 404 | The CLI's question isn't waiting: answered already, timed out, or its turn is over. |
| `browser_off` | 409 | The agent browser is off: the server runs without `-browser`. |
| `browser_cli_workers_off` | 409 | The CLI workers the browser runs with are off. |
| `browser_single_user` | 409 | The CLI workers run in local mode, allowed only while the server has a single user. |
| `browser_unusable` | 409 | The browser can't be used now for another reason; `error` says why. |
| `browser_not_installed` | 503 | The browser isn't installed on the CLI worker. |
| `browser_not_running` | 409 | The browser isn't running: start it first. |
| `browser_too_many_live` | 429 | Too many live views of the browser are open: close one first. |
| `browser_busy` | 503 | Too many browsers are running on the server: try again in a few minutes. |
| `browser_shutting_down` | 503 | The browser service is shutting down. |
| `browser_account_closing` | 409 | The caller's account is being deleted: its browsers are being stopped and removed, and none starts. |
| `browser_on_computer` | 409 | The caller's agent browser runs on their own computer: this route (start, stop, the live view, a tool) doesn't act on it, and nothing falls back to the server's browser. |
| `browser_node_gone` | 409 | The computer the agent browser was set to run on was removed. The choice is kept, and nothing falls back to the server's browser, until the person chooses again. |
| `browser_route_unavailable` | 503 | The agent browser can't be sent through the person's computer here (local mode, a worker that can't route, or no route to it); nothing was changed, and a person who chose a computer never gets a browser that connects directly. |
| `browser_route_node_gone` | 409 | The computer the agent browser is set to browse through was removed or no longer qualifies. The choice is kept and the browser doesn't start until the person chooses this server or another computer. |
| `browser_route_node_offline` | 503 | The computer the agent browser browses through isn't connected, so the browser doesn't start. |
| `browser_node_offline` | 503 | The computer the agent browser runs on isn't connected, or didn't answer in time. Nothing falls back to the server's browser and nothing is retried; for a tool that changes the page the answer says the action may or may not have happened, unless the call never reached the computer (its tunnel was lost while it waited for a free slot), which says nothing of the kind. |
| `browser_no_display` | 409 | The personal browser can't open on the computer because nobody is signed in to its desktop (the testing browser still works). |
| `browser_location_changed` | 409 | The choice of where the browser runs changed while a call was in flight: its result is dropped. If the computer's access to the workspace was removed instead, the call ends with `node_workspace_removed`, and if its tunnel was replaced or closed, with `browser_node_offline`. |
| `local_terminal_elsewhere` | 403 | A local terminal was asked for from somewhere other than a browser on the server's own machine. |
| `local_terminal_folder` | 409 | The folder a local terminal should start in isn't in the server's list, is gone or was replaced. |
| `local_terminal_limit` | 409 | Four local terminals are open. |
| `local_terminal_password` | 403 | The first local terminal after a sign-in needs the password. |
| `local_terminal_shared` | 409 | The server has more than one account, so it opens no local terminal. |
| `local_terminal_start` | 500, 503 | The local terminal's shell didn't start; `503` when the server is stopping. |
| `provider_not_found` | 404 | No such provider account of the workspace's, or of the caller's own. |
| `provider_name_invalid` | 400 | A provider account's name must be 1 to `max` characters of `a-z`, `0-9`, `.`, `_` or `-`. |
| `provider_name_taken` | 409 | An account with this name exists. |
| `provider_display_name_invalid` | 400 | A provider account's display name may have up to `max` printable characters. |
| `provider_models_count` | 400 | A provider account lists 1 to `max` models. |
| `provider_model_invalid` | 400 | A model's ID must be 1 to `max` printable characters. |
| `too_many_providers` | 409 | The workspace, or the user, has `max` provider accounts. |
| `integration_not_found` | 404 | No such integration in the workspace. |
| `integration_oauth_needs_public_url` | 409 | Connecting requires a configured HTTPS public URL. |
| `integration_oauth_state` | 400 or 429 | The connection attempt is invalid or expired, or too many are pending. |
| `integration_oauth_refused` | 502 | The provider could not connect this account. |
| `integration_managed_unavailable` | 409 | The integration limits accounts to a domain (`hosted_domain`), which a managed sign-in cannot check. |
| `integration_managed_credential` | 409 | This server has no credential set for the managed sign-in broker, or the broker refused it ([the credential](#managed-sign-in-credential)). |
| `managed_credential_invalid` | 400 | The managed sign-in credential isn't `<instance id>.<secret>` in the form the broker's operator issues. |
| `server_setting_unknown` | 404 | The change names a setting the server doesn't have ([server settings](#patch-apiworkspacesworkspaceserver-settings)). |
| `server_setting_not_editable` | 409 | The setting can't be changed from the screen (a bootstrap setting, or one no release has switched on yet). |
| `server_setting_pinned` | 409 | The host's flag, environment variable or config file sets the setting, so the screen can't. |
| `server_restart_refused` | 409 | The server can't [restart from the screen](#post-apiworkspacesworkspaceserver-settingsrestart) and keeps running: `params.reason` is `program`, `host_config`, `address`, `already` or `unavailable`. |
| `server_setting_changed` | 409 | The setting, or the sign-in provider, is no longer what the request said it expected to replace: someone changed it since the screen read it. `params.setting` names it, and for a setting `params.current` is its value now, as the list shows it. Nothing was saved ([expected values](#patch-apiworkspacesworkspaceserver-settings)). |
| `server_setting_confirmation` | 400 | A guarded change lacks the confirmation the server checks: `params.reason` is `phrase` (the fixed phrase for widening egress or trust), `address` (the address the server reads for this request under the new trusted proxies) or `chain` (a trusted proxy that sent no usable forwarded address). Nothing was saved. |
| `server_setting_gallery_unverified` | 400 | The catalog of the app gallery a change names did not verify, so nothing was saved: `params.reason` is `fetch` (the gallery could not be read through the candidate egress policy), `signature`, `expired`, `parse` (not a valid catalog), `app` (an app or skill file is not the one the catalog pinned, or fails the checks of a bundled one), `rollback` (older than the catalog this server already trusts from the same gallery, or another one at the same sequence) or `changed` (a setting the check depended on changed while it ran; try again). |
| `server_setting_invalid` | 400 | The value, or the combination with the saved ones, would stop the server at a start; nothing was saved. `params.reason` says why: `duplicate`, `nul`, `control`, `too_long`, `secret_unusable`, `rejected`, `combination`, `too_big`, `would_shorten_history`, `secret_required`, `public_url`, `last_provider`, `provider_sign_in` (these four are for [the sign-in providers](#get-apiworkspacesworkspaceserver-settingssso-providers)), `needs_computers`, `terminals_on`, `needs_cli_workers`, `needs_container`, `desk_terminals_on`, `browser_on`, `not_installed`, `proxy_blocked` or `agent_unavailable` (a [switch](#patch-apiworkspacesworkspaceserver-settings) that depends on another, or on something that isn't installed). `provider_sign_in` is not a configuration a start would refuse: the session making the change, a `PATCH` of `disable_password_login` or `public_url` as well as a provider edit, didn't prove a way back in ([sso.md](sso.md#turning-passwords-off-from-the-screen)). |
| `files_not_connected` | 404 | The person has no active connection to the file integration. |
| `files_item_not_found` | 404 | The file does not exist in the person's Drive. |
| `files_too_large` | 413 | The file exceeds the preview limit. |
| `integration_connection_not_found` | 404 | The person has no connection to this integration in this workspace (also: it is disabled, or the person is no longer a member). |
| `integration_connection_expired` | 409 | The provider no longer accepts the person's connection: they connect the account again. |
| `integration_name_invalid` | 400 | An integration's name must be 1 to `max` characters of `a-z`, `0-9`, `.`, `_` or `-`, starting with a letter or digit. |
| `integration_name_taken` | 409 | An integration with this name exists in the workspace. |
| `integration_display_name_invalid` | 400 | An integration's display name may have up to `max` printable characters. |
| `integration_provider_unknown` | 400 | The provider isn't one the server knows ([integrations.md](integrations.md#providers)). |
| `integration_secret_required` | 400 | A secret the provider needs (`secret`) isn't given, or the access token of a Meta integration isn't given, or is the one already stored, in the request that adds its first WhatsApp phone number ID. In a check's answer: it isn't set. |
| `integration_secret_invalid` | 400 | The value given for a secret (`secret`) isn't one the provider's credentials look like. It never quotes the value. |
| `integration_secret_unreadable` | 200, 409 | In a check's answer (`code`, `200`): a sealed secret (`secret`) doesn't open, usually because the server key changed since it was saved: set it again. Also `409` from a `PATCH` of a `meta` integration's tokens ([below](#patch-apiworkspacesworkspaceintegrationsintegration)) when the stored token of the other channel can't be opened and the request doesn't replace it (`params.secret` names it); nothing changes, and sending both tokens repairs it. |
| `integration_webhook_secret_shared` | 200 | In a check's answer (`code`): another integration, in this workspace or another, has the same webhook secret (`secret` says which of this one's), so deliveries signed with it open neither and are refused. It says nothing of which. Set a different one at the provider and here: a secret found shared stays refused for every integration, the other holder's too, even after one of them has changed it. |
| `integration_webhook_secret_reused` | 409 | The webhook secret is already used by another integration (of any workspace): each integration needs its own, so a delivery's signature opens one only. It says nothing of which. |
| `integration_setting_invalid` | 400 | A setting (`setting`) is unknown, missing, or not a value the provider accepts. |
| `integration_limit_invalid` | 400 | The amount ceiling must be a whole number from 1 to `max`. |
| `integration_currency_invalid` | 400 | The currencies must be 1 to `max` distinct codes from the list the server knows. |
| `too_many_integrations` | 409 | The workspace has `max` integrations. |
| `integration_in_use` | 409 | Something still names the integration (an approval of an app): disable it instead. |
| `integration_event_gave_up` | none | The last reason kept on a stored provider event whose tries ran out, or that failed in a way that may pass; it is never in a response. |
| `integration_message_no_app` | none | The reason kept on a stored inbound message that no app was connected to receive, so it ended ignored; it is never in a response. |
| `integration_message_refused` | none | The reason kept on a stored inbound message that every app connected to the integration refused, so it ended ignored; it is never in a response. A failed `send_message` entry also ends with it when the reply text is empty or longer than the field allows, the receipt of the record is missing or the record's address or channel no longer equals it, or the provider refused the message for good (a recipient or text it will not take; on Instagram, a `4xx` answer with a closed-window, unknown-user or messages-disabled code and subcode, or a text longer than 1000 bytes), or the app's approval doesn't allow the record's channel on the integration as it is when the reply goes out (an app whose channel field accepts any text replies on WhatsApp only once an integration reports two channels; unsent, and the same entry can be retried). A reply outside WhatsApp's 24-hour service window has its own code, `integration_message_window_closed`. Nothing reached the customer. |
| `integration_message_app_full` | none | The reason kept on a stored inbound message that could not be added because the storage quota has no room for it, so it ended failed; it is never in a response. The workspace's admins are told, with the same notification as a payment that needs an admin. |
| `integration_instagram_reply_unsupported` | — | A failed `send_message` entry: the record was received on Instagram through an integration that can't reply there: an integration with a WhatsApp phone number ID needs its own `instagram_access_token`, and this one has none that can be opened. Nothing was sent, and the same entry can be tried again once the token is set. |
| `integration_business_scoped_reply_unsupported` | — | A failed `send_message` entry: the WhatsApp contact is identified by a business-scoped user ID and not a phone number, and WhatsApp answered 4xx with error 131062 (it does not accept that ID for this message). Nothing was sent. |
| `integration_message_window_closed` | — | A failed `send_message` entry: WhatsApp answered 4xx with error 131047, more than 24 hours have passed since the customer's last message, and a free-form reply is not allowed then. Taskto does not send approved templates. Nothing was sent, and the entry is not offered a retry. |
| `webhook_rate_limited` | 429 | `POST /hooks/{public_id}`: too many requests from this client address lately, or for this id (counting verified deliveries only). `Retry-After` says when to try again. |
| `webhook_too_large` | 413 | `POST /hooks/{public_id}`: the body is over 256 KiB. |
| `scim_token_required` | 401 | A SCIM route without the workspace's token, or with a session, an access token or another workspace's token, and also for a workspace that has no token or doesn't exist: the answer is the same for all ([SCIM](#scim-provisioning)). |
| `scim_token_changed` | 409 | `POST` or `DELETE …/scim/token` named a token that is no longer the current one ([the SCIM token](#the-scim-token)). |
| `scim_user_not_found` | 404 | A SCIM user route: no person this workspace's directory manages has that id (a `manual` member and a person of another workspace get the same answer) ([SCIM Users](#the-scim-users)). |
| `scim_user_exists` | 409 | The email, or the identity, already belongs to an account the directory doesn't manage; also for the hand-over of a member whose identity is another account's. |
| `scim_last_admin` | 409 | A SCIM change would leave the workspace with no admin: nothing changed. |
| `scim_invalid` | 400 | The body of a SCIM request isn't valid SCIM, or a value is out of range, or its filter isn't served. |
| `scim_provider_required` | 409 | Creating or handing over a person needs exactly one single sign-on provider on the server, and it has none or several. |
| `scim_group_not_found` | 404 | A SCIM group route or a mapping route: no such group in this workspace (a group of another workspace gets the same answer) ([SCIM Groups](#the-scim-groups)). |
| `scim_group_exists` | 409 | `POST` or `PUT` of a SCIM group named like another group of the workspace. |
| `scim_adopt_elsewhere` | 403 | The hand-over of a member who also belongs to a workspace the admin doesn't administer ([handing a member to the directory](#handing-a-member-to-the-directory)). |
| `directory_invalid` | 400 | The Google client ID or secret of a directory connection isn't valid ([directory sync](#directory-sync)). |
| `directory_changed` | 409 | A directory connection or disconnection named a connection that is no longer the current one. |
| `directory_needs_public_url` | 409 | Connecting a directory needs the server's public `https` address, and it has none. |
| `directory_consent_state` | 400 | The consent attempt expired, isn't this login's, or was already used. |
| `directory_busy` | 429 | Too many consent attempts: the person has 3 in progress or has started 10 in the last 10 minutes, or the server has 256 in progress. |
| `directory_consent_refused` | 502 | Google didn't connect the workspace: the code, the client or the scopes were refused. |
| `scim_rate_limited` | 429 | A SCIM route: too many requests from this client address, or for this workspace. `Retry-After` says when to try again. |
| `scim_too_large` | 413 | A SCIM route: the body is over 1 MiB. |
| `base_url_invalid` | 400 | Not an http or https URL of up to `max` characters, without a query or fragment (provider accounts, shared CLI accounts, dictation). |
| `base_url_credentials` | 400 | The base URL has credentials in it: the key goes in `api_key`. |
| `base_url_insecure` | 400 | A key would be sent over plain http to another machine: use https. |
| `api_key_invalid` | 400 | An API key must be `min` to `max` printable ASCII characters, without spaces. |
| `endpoint_unreachable` | 200 | In a test's answer (`code`): the endpoint didn't answer (502 when listing an endpoint's models). |
| `endpoint_key_refused` | 200 | In a test's answer: the endpoint answered `status` (401 or 403) to the key (502 when listing models). |
| `endpoint_status` | 200 | In a test's answer: the endpoint answered `status` (502 when listing models). |
| `endpoint_no_models` | 200 | In a test's answer: the endpoint's `GET /models` isn't a list of models (502 when listing models). |
| `provider_models_rate_limited` | 429 | The caller listed an endpoint's models more than 20 times in a minute; try again in `seconds`. |
| `egress_refused` | 400 | The server's egress policy doesn't allow the endpoint's `host` (also in a test's answer, including a mailbox integration's remote check of its IMAP or outgoing mail server, and 502 for a dictation or a test email). The web app shows an operator a link to Server admin → Network access and everyone else a line to ask the server operator. |
| `mail_not_configured` | 409 | The server's operator hasn't set an SMTP server ([install.md](install.md#email)). |
| `mail_connect_failed` | 502 | The SMTP server at `host` couldn't be reached. |
| `mail_tls_failed` | 502 | The connection to the SMTP server couldn't be made secure: its certificate isn't trusted, or it doesn't offer STARTTLS. |
| `mail_auth_failed` | 502 | The SMTP server refused the sign-in. |
| `mail_rejected` | 502 | The SMTP server refused the message, with its reply code `smtp_code`. |
| `mail_failed` | 502 | The message couldn't be sent. |
| `mail_test_rate_limited` | 429 | A test email was sent a moment ago by the caller, or the server's test sends are all busy; `Retry-After` says how long. |
| `export_running` | 409 | The caller has an export of their data running; `Retry-After` says when to look again. |
| `export_rate_limited` | 429 | The caller started their share of exports this hour, or the server's exports are all busy; `Retry-After` says how long. |
| `cli_workers_off` | 409 | CLI workers are off on this server (also a list's `reason_code`). |
| `cli_workers_no_boundary` | 409 | CLI workers run in local mode, which allows a single user only (also a list's `reason_code`). |
| `cli_container_only` | 409 | The CLI, `cli`, runs only in the CLI worker container, where each person is a Unix user of their own (Antigravity), and this server runs its workers in local mode. Every account route of that CLI answers it. |
| `assistant_cli_busy` | 409 | Another coding CLI conversation the same connected assistant started is still working ([asking for a coding CLI](mcp.md#asking-for-a-coding-cli)): wait for it to finish, then try again. A request stays pending. |
| `assistant_cli_unavailable` | 409 | The coding CLI a connected assistant asked for can't run for it: the server isn't in container mode, the CLI isn't installed or isn't signed in on the server, or it can't ask before every action. A request stays pending. |
| `assistant_asks_only` | 409 | A connected assistant still controls this coding CLI conversation, so it always asks for permission: take it over by sending a message first. |
| `assistant_switch_ended` | 409 | The switch of account a connected assistant asked for wasn't made, since the conversation's model changed after it was asked or the change couldn't be confirmed ([proposing an account](mcp.md#proposing-an-account)): the request has ended and the assistant can ask again. |
| `cli_server_only` | 409 | The CLI, `cli`, runs only on this server (Antigravity), so an account of it can't be moved to a paired computer. |
| `cli_one_account` | 409 | The CLI, `cli`, allows one account per person (Antigravity): a handle with a slot number (`antigravity-2`) is refused on every account route. |
| `cli_not_installed` | 503 | The CLI, `cli`, isn't installed on this server. |
| `cli_worker_closing` | 503 | The CLI worker is shutting down. |
| `cli_worker_not_ready` | 503 | The CLI worker can't be reached (it is starting, or restarting). This comes before any other answer about the CLIs or the agent browser: the settings' list, a sign-in, a turn and its stop, the browser's routes and its live view. Try again in a moment. |
| `cli_account_removing` | 409 | The account's CLI files are being removed (it is being disconnected): a sign-in or a check can't start on it meanwhile. |
| `cli_account_busy` | 409 | A process of the account's CLI is still running after it was stopped: nothing was removed, try again. |
| `cli_opencode_key_invalid` | 400 | The OpenCode key must be one line of up to 4096 bytes with no spaces. |
| `cli_opencode_import_unconfirmed` | 502 | OpenCode's answer to the key's import could not be confirmed. The key was not sent again: check the account, or disconnect it and import again. |
| `cli_account_forgotten` | 410 | The CLI worker removed this account's files (a purge) and refuses it; after a restore of the server's data it says so until the server has told the worker who is here again, a moment after it starts. |
| `cli_no_login` | 404 | No sign-in is in progress for this account. |
| `cli_login_in_progress` | 409 | A sign-in of this account is already running on the computer, started with `taskto node login`, `taskto cli-login` or from the web app; nothing was started. |
| `cli_login_code_invalid` | 400 | A sign-in's code must be 1 to `max` printable characters. |
| `cli_login_no_code` | 409 | This sign-in doesn't take a code. |
| `cli_label_invalid` | 400 | A CLI account's name may have up to `max` characters, on one line. |
| `cli_account_not_connected` | 404 | The CLI account isn't connected: connect it first. |
| `cli_account_elsewhere` | 409 | A sign-in named a computer that is not where the account runs: move the account first. |
| `cli_not_on_computer` | 503 | The person's computer does not have this CLI installed (`cli` is its name). |
| `cli_node_offline` | 503 | The person's computer, where this account runs, is not connected now. |
| `node_wait_limit` | 409 | A person already has 20 open waits for a computer to connect: cancel one first. |
| `node_wait_unavailable` | 409 | A wait can't be made now: the computer is connected, isn't the one where this conversation's account runs, or no longer serves the workspace. |
| `node_wait_not_found` | 404 | The wait, the computer or the conversation isn't the caller's own, or doesn't exist: the same answer for each. |
| `node_job_limit` | 409 | A background job can't start: four are already unfinished on that computer, or eight for the person. |
| `node_job_unavailable` | 409 | A background job can't start now: the computer isn't connected, isn't where this conversation's account runs, or no longer serves the workspace. |
| `node_job_not_found` | 404 | The job isn't the caller's own, or doesn't exist: the same answer for each. |
| `node_tool_approval_required` | 409 | A tool call of a CLI turn on a person's computer would change something, and the conversation isn't set to allow everything: the call did not run, and a question for the owner was made (its id is `structuredContent.approval` of the tool result, which has the status `409` on the transport). Until the server serves approvals, no question is made and the result has no `approval`. |
| `node_tool_approval_refused` | 200 | A call of a CLI turn on a person's computer carried an approval that is no longer valid (denied, not answered, used, expired, for another call, or its turn ended), or too many questions are waiting, or its arguments are not one object that can be shown: the call did not run. A tool result with `isError`, with the code in `structuredContent`. |
| `space_kept_off_computers` | 403 | A tool call of a CLI turn on a person's computer named a space whose admins turned off offline downloads: the call did not run. A tool result with `isError` and the code in its text; the same call on the server or the CLI worker is allowed. |
| `shared_accounts_off` | 409 | Shared CLI accounts are off on this server (also a list's `reason_code`). |
| `shared_accounts_no_proxy` | 200 | A list's `reason_code`: the server has no proxy for the CLIs, which shared accounts need. |
| `shared_account_not_found` | 404 | No such shared CLI account in the workspace. |
| `shared_label_invalid` | 400 | A shared account's name must have 1 to `max` characters, on one line. |
| `shared_model_invalid` | 400 | A shared account's model is up to `max` of `A-Z a-z 0-9 . _ : / [ ] -`. |
| `shared_key_unreadable` | 200 | In a test's answer: the account's key can't be read (was the server key replaced?). |
| `too_many_shared_accounts` | 409 | The workspace has `max` shared CLI accounts. |
| `queue_too_long` | 400 | The switching queue may have up to `max` accounts. |
| `queue_account_not_found` | 404 | An account in the queue isn't the caller's, or one of their workspaces'. |
| `dictation_language_invalid` | 400 | The language must be an ISO 639-1 code such as `pt`, or empty to detect it. |
| `dictation_model_invalid` | 400 | The hosted API's model must be 1 to `max` printable characters. |
| `dictation_key_required` | 400 | The API key must be sent again to change the base URL's host. |
| `dictation_notice_required` | 400 | An add-on's notice must be confirmed before choosing it. |
| `dictation_engine_unavailable` | 400, 503 | The workspace's engine isn't available on this server (also a status's `reason_code`). |
| `dictation_addon_missing` | 503 | The add-on `name` by `vendor` isn't installed any more (also a status's `reason_code`). |
| `dictation_local_off` | 400, 503 | The server's local speech model is off (also a status's `reason_code`). |
| `dictation_local_not_downloaded` | 503 | The local model isn't downloaded yet: it downloads on first use (also a `reason_code`). |
| `dictation_local_downloading` | 503 | The local model is downloading, `percent` done (also a `reason_code`). |
| `dictation_local_no_build` | 503 | The local model `model` has no build for `platform` (also a `reason_code`, and the local state's `error_code`). |
| `dictation_local_failed` | 503 | Downloading the local model failed; the next dictation tries again (also a `reason_code` and `error_code`). |
| `dictation_local_unavailable` | 503 | The local model can't run on this server (also a `reason_code`). |
| `speech_language_unsupported` | 422 | The local voice has none for `language`. |
| `speech_local_not_downloaded` | 503 | The local voice isn't downloaded yet: it downloads on first play (also a `reason_code`). |
| `speech_local_downloading` | 503 | The local voice is downloading, `percent` done (also a `reason_code`). |
| `speech_local_no_build` | 503 | The local voice has no build for `platform` (also a `reason_code` and the local state's `error_code`). |
| `speech_local_failed` | 503 | Downloading the local voice failed; the next play tries again (also a `reason_code` and `error_code`). |
| `dictation_busy` | 429 | The caller is already dictating. |
| `dictation_server_busy` | 429 | The server is transcribing too many dictations at once. |
| `dictation_failed` | 502 | The speech-to-text engine failed; the log has the details. |
| `dictation_destination_changed` | 409 | The engine or API destination differs from the one supplied with the recording. |
| `dictation_timeout` | 504 | The transcription took too long. |
| `audio_invalid` | 400 | The recording isn't a 16-bit PCM, mono, 16 kHz WAV file. |
| `audio_too_long` | 400 | The recording is longer than `minutes` minutes. |
| `audio_empty` | 400 | The recording is empty. |
| `embeddings_model_invalid` | 400 | The embeddings model must be 1 to `max` printable characters. |
| `embeddings_account_invalid` | 400 | The embeddings account must be one of the workspace's provider accounts. |
| `embeddings_failed` | 400 | The account's endpoint didn't return embeddings for the model. |
| `consent_forbidden` | 403 | Only the space's owner or one of its editors can change its consent. |
| `consent_no_model` | 409 | The workspace has no embeddings model to consent to. |
| `consent_endpoint_changed` | 409 | The workspace's embeddings endpoint changed: review it, then consent again. |
| `notification_not_found` | 404 | The notification isn't the caller's, or is gone. |
| `push_endpoint_invalid` | 400 | A push subscription's `endpoint` isn't an `https` address of at most 2048 characters without credentials or a fragment. |
| `push_keys_invalid` | 400 | A push subscription's `keys` aren't a P-256 public key (`p256dh`) and a 16-byte `auth` secret, base64url. |
| `push_too_many_subscriptions` | 409 | The caller already has push turned on for `max` devices (a device that changes hands counts for its new person). |
| `push_no_workspace` | 403 | The caller is in no workspace: push is for people who are in one. |
| `notification_email_invalid` | 400 | An email choice that isn't one: another kind or mode, an hour outside 0 to 23, or a time zone that isn't an IANA name. |
| `notification_email_verification_invalid` | 400 | The link that confirms the caller's email address is unknown, used, expired, replaced by a newer one, or for an address the caller no longer has. |
| `notification_email_verification_too_soon` | 429 | A confirmation link was sent to the caller a moment ago (`Retry-After`; `seconds` says how long to wait). |
| `notification_email_verification_unavailable` | 502 | The confirmation email couldn't be sent; another may be asked for at once. |
| `vault_provider_unavailable` | 503 | The read-only 1Password lookup failed. No key was saved. |
| `shared_key_changed` | 409 | Refresh the list and check the name, members, version and workspace limit. |
| `vault_limit` | 409 | You already have 100 personal keys in this workspace. |
| `vault_name_taken` | 409 | You already have a personal key with this name in this workspace. |
| `credential_in_message` | 400 | A message or note holds what looks certainly like a credential (a provider's key, a private key's header, a signed token, a bearer or basic header, or a long labeled secret). Nothing was sent: save the value as a personal key and refer to its name. |
| `credential_in_query` | 400 | A search query holds what looks certainly like a credential: it is neither run nor sent to an embeddings model. |
| `agent_profile_name_invalid` | 400 | Start with a lowercase letter. Use 2 to 40 lowercase letters, digits or hyphens. |
| `agent_profile_name_taken` | 409 | An agent here already uses this short name. |
| `agent_profile_title_length` | 400 | Enter an agent title of 1 to 100 characters on one line. |
| `agent_profile_description_length` | 400 | Describe the agent in 1 to 300 characters on one line. |
| `agent_profile_icon_invalid` | 400 | Choose an icon from the list. |
| `agent_profile_instructions_invalid` | 400 | Use up to 16 KiB of text without control characters other than tabs and line breaks. |
| `agent_profile_skills_invalid` | 400 | Choose available skills that this agent can use. Select each skill only once. |
| `too_many_agent_profiles` | 409 | You can save up to 100 agents here. Remove one first. |
| `agent_profile_not_found` | 404 | The agent is missing, hidden or unavailable for selection. |
| `skill_not_found` | 404 | No such skill of this owner (a person's own, a space's or the workspace's): another owner's skill, or one of another workspace, is the same `404`. |
| `skill_name_invalid` | 400 | A skill's `name` isn't a lowercase letter followed by 1 to 39 lowercase letters, digits or hyphens. |
| `skill_name_taken` | 409 | The owner has a skill of that name already. |
| `skill_title_length` | 400 | A skill's `title` isn't 1 to `max` characters on one line. |
| `skill_description_length` | 400 | A skill's `description` isn't 1 to `max` characters on one line. |
| `skill_body_length` | 400 | A skill's `body` is empty, isn't text, or is over `max_kib` KiB. |
| `too_many_skills` | 409 | The owner has `max` skills: remove one first. |
| `publication_changed` | 409 | The publication changed during the domain check. Review the current settings and retry. |
| `publication_domain` | 400 | The custom domain is invalid, taken or missing its DNS proof. |
| `publication_password_required` | 401 | The published page requires a password, or the submitted password was wrong. |
| `publication_login_required` | 401 | The published page requires a workspace member session. |
| `publication_not_found` | 404 | No such live publication in this space or workspace, or a link that doesn't work: one answer for every reason. |
| `publication_invalid` | 400 | A publication's `kind` isn't `document` or `app_form`, its `subject` is empty or over 1024 bytes, isn't a Markdown document (`document`) or `<app id>:<screen>` (`app_form`), or its `title` isn't 1 to `max` characters on one line. |
| `publication_public_off` | 403 | An admin has not turned public links on for the workspace. |
| `publication_no_public_url` | 409 | The server has no public address (`-public-url`), so no link can be made. |
| `publication_too_large` | 413 | The document is over `max` bytes. |
| `publication_exists` | 409 | The document, or the app's screen, has a live publication already. |
| `publication_not_publisher` | 403 | Updating a link is for the person who published it or a workspace admin; any other writer of the space may only withdraw it. |
| `publication_rate_limited` | 429 | A client address read public links more than 120 times in a minute, or sent more than 10 form submissions in 10 minutes, or a link took more than 120 submissions in a minute (`Retry-After`). |
| `publication_form_invalid` | 400 / 413 | A form submission set a field the form doesn't have, set no field, or is over 64 KiB (`413`). A value that doesn't fit its field answers with that field's code (`app_field_required` and the others). |
| `publication_form_changed` | 409 | The app was released again since the form was shown to the visitor; read the form again and send once more. |
| `publication_form_full` | 409 | The app behind a form can't take more records. |
| `publication_form_limit` | 429 | A form took as many submissions in the last 24 hours as the workspace's daily limit allows (500 unless an admin set another). |
| `public_form_cap_invalid` | 400 | The daily limit of a form is not a whole number from `min` to `max` (1 to 10000). Nothing changed. |
| `publication_form_not_eligible` | 400 | The screen named by an `app_form` publication isn't a form that can be published (the app has no live release, is offline, or the screen isn't a valid form). |
| `routine_not_found` | 404 | The routine doesn't exist, isn't yours, or you are no longer a member of its workspace. |
| `routine_limit` | 409 | You already have 20 routines in this workspace. |
| `routine_model_cli` | 400 | A routine can't use a CLI model: nobody is there to answer its permission prompts. |
| `routine_model_unknown` | 400 | The model's provider isn't one you can use here, or only one of `provider` and `model_id` was given. |
| `routine_calendar` | 400 | The `calendar` isn't a valid wall-clock calendar (the same rules as other scheduled work). |
| `routine_title_length` | 400 | A routine's `title` is empty or over 200 characters. |
| `routine_prompt_length` | 400 | A routine's `prompt` is empty or over 8000 characters. |
| `routine_notify_mode` | 400 | `notify` is not `always`, `on_error` or `agent`. |
| `routine_changed` | 409 | A `PATCH` named, in `if_version`, a version of the routine that isn't the current one: it changed since the person saw it. Nothing was changed. |
| `routine_busy` | 429 | The routine has already been run manually within the past minute. |
| `routine_precheck_invalid` | 400 | A routine's `precheck` is blank, over 1000 characters, or has a control character other than a line break or a tab. |
| `routine_no_precheck` | 400 | `POST …/check` on a routine that has no `precheck`. |
| `routine_check_busy` | 429 | The check was tested by hand within the past ten seconds. |
| `routine_admin_paused` | 409 | The owner tried to turn on, or to run now, a routine that a workspace admin turned off. |
| `routine_running` | 409 | Run now was asked while the routine's previous run is still going. |
| `routine_call_limit` | 409 | Run now was asked after the routine used its agent calls of the last 24 hours. |
| `routine_precheck_failed` | none | The check command exited with a status other than 0 and 10, or could not be run: the run is `failed` and the agent was not woken. |
| `routine_precheck_timed_out` | none | The check command ran longer than 30 seconds and was stopped. |
| `routine_precheck_unavailable` | none | There is no CLI worker to run the check command (or the person's runs are placed on a paired computer): the routine ran without it. |
| `record_collection_not_found` | 404 | The [record store](#record-store) has no collection of that name in that space (or app), or the caller can't read it. |
| `record_collection_exists` | 409 | The space (or app) already has a collection of that name. |
| `record_collection_changed` | 409 | The collection's `version` is not the stored one; `current` holds the stored collection when the caller may read it. |
| `record_collection_forbidden` | 403 | The caller may not declare, change or erase in this collection (writers of the space declare a space's; an app's `builder` an app's; the space's managers or the app's `data_manager` erase). |
| `legal_hold_release_confirmation_required` | 409 | Releasing a legal hold would let the next sweeps remove records and the request carried no valid receipt of its [preview](#post-apiworkspacesworkspacelegal-holdsholdrelease-preview), or what would be removed has grown since. `params` has the current counts. Nothing was released. |
| `legal_hold_release_unavailable` | 503 | The server has no server key, so a release can't be previewed (a release that needs a receipt is refused with `legal_hold_release_confirmation_required`). |
| `legal_hold_in_force` | 409 | The shared space is under a legal hold in force, so what would destroy what it holds (its old versions, an unversioned file's bytes, a record collection's field values) is refused until the hold is released. |
| `record_not_found` | 404 | The collection has no record of that id that the caller may see: missing, deleted or another person's in an `own` scope give the same answer. |
| `record_conflict` | 409 | The record's `version` is not the stored one; `current` holds the record as the caller may see it. |
| `record_forbidden` | 403 | The caller's space grant or app role doesn't allow this operation on the collection's records. |
| `record_invalid` | 400 | The store refused a declaration, a record, a filter, a sort or a cursor; `reason` is a closed word (such as `unknown_field`, `bad_value`, `write_only` or `retyped`) and `field` the field it is about, or empty. |
| `usage_prices_changed` | 409 | The price table's `version` isn't the latest one: someone saved a newer version. Read it again and repeat the change. |
| `usage_prices_currency` | 400 | The currency isn't on the closed list ([payments](integrations.md)). |
| `usage_prices_currency_fixed` | 400 | A workspace keeps the currency of its first price version; a later version in another one is refused. |
| `usage_prices_price` | 400 | A price isn't plain decimal text from `0` to `1000000` with at most 6 decimals. |
| `usage_prices_model` | 400 | An engine or a model is empty, longer than the usage records allow, has a line break or has spaces around it. |
| `usage_prices_duplicate` | 400 | An engine and model pair is listed twice in one version. |
| `usage_prices_limit` | 400 | A version lists more than 500 models. |
| `usage_prices_effective` | 400 | `effective_from` isn't a date from 2000 to a year ahead, or a later version would take effect before today or before the previous version. |
| `usage_prices_not_found` | 404 | The workspace has no such price version. |
| `budget_exceeded` | 403 | A turn funded by the workspace is refused because its person's estimated spend this UTC month, plus what turns in flight hold, is at or over their monthly cap; the parameters are `cap` and `currency` (the price table's) and `resets`, the first day of the next UTC month. Never for a model with no price, a personal login or provider, or a paired computer ([budgets](budgets.md)). |
| `routine_budget_exceeded` | none | A routine's run `error_code` when its owner's monthly cap refused the run; no parameters. |
| `budget_no_prices` | 409 | A cap is set before the workspace has a price table: a cap is in the table's currency. |
| `budget_cap_invalid` | 400 | A cap isn't plain decimal text from `0` to `1000000` with at most 6 decimals. |
| `budget_member_unknown` | 404 | A cap names a person who isn't a member of the workspace. |
| `usage_range_invalid` | 400 | `from` and `to` of an estimate aren't months (`YYYY-MM`), `from` is after `to`, or they are more than 13 months apart. |
| `adoption_settings_invalid` | 400 | The smallest group size isn't a whole number from 5 to 1000, or a field of the body is missing. |
| `adoption_settings_changed` | 409 | The `version` sent isn't the settings' current one; the reply carries `current`. |
| `adoption_range` | 400 | `from` and `to` of the adoption report aren't UTC days (`YYYY-MM-DD`), `from` is after `to`, they cover more than 92 days, or `from` is before the last 400 days; the parameters are `max` (92) and `retention` (400). |
| `adoption_export_format` | 400 | the adoption report's export was asked for with no `format`, or one that is not `json` or `csv`. |
| `usage_invoice_range` | 400 | `from` and `to` of the invoice report aren't months (`YYYY-MM`), `from` is after `to`, they are more than 12 months apart, or one is in the future or older than the usage that is kept (400 days). |
| `usage_invoice_month` | 400 | The month of an invoice isn't `YYYY-MM`, is in the future or is older than the usage that is kept. |
| `usage_invoice_engine` | 400 | The engine of an invoice is empty, longer than 64 characters, has a line break or has spaces around it. |
| `usage_invoice_amount` | 400 | An invoice isn't plain decimal text from `0` to `1000000` with at most 6 decimals. |
| `usage_invoice_no_prices` | 409 | An invoice is entered before the workspace has a price table: an invoice is in the table's currency. |
| `usage_invoice_limit` | 409 | The workspace already keeps 1000 invoices. |
| `usage_invoice_not_found` | 404 | No invoice is recorded for that month and engine. |

A run's `error_code` is one of these codes, shown to the owner like an error: `agent_approval_unavailable` (with the `class` in the run's `refused_class`), `routine_model_cli`,
`routine_model_unknown`, `routine_no_model`, `routine_agent_unavailable`, `routine_start_failed`, `routine_run_failed` and
`routine_timed_out`, `routine_precheck_failed` and `routine_precheck_timed_out`; none of them is a reply of the routes.
A routine's `last_check.error_code` is `routine_precheck_failed`, `routine_precheck_timed_out` or
`routine_precheck_unavailable` in the same way.

### Sessions

Logging in (setup, login, [signing in with a provider](#single-sign-on), accepting an invite as a
new person, or setting a password, by changing it or with a reset link) sets the session cookie: `__Host-taskto_session`, `Secure`, `HttpOnly`, `SameSite=Lax`, `Path=/`, lasting
30 days. The token is 256 random bits; the database only keeps its SHA-256. Logging out
deletes the session at once. With `insecure_cookies` (local plain-http development only)
the cookie is called `taskto_session` and isn't `Secure`, since browsers refuse a
`__Host-` cookie without it.

A route that needs a login answers `401` without a valid session. That answer leaves the cookie
as it is, whether the session is unknown, expired or revoked: a stale session's cookie is inert, and
expiring it could wipe the cookie of a newer sign-in made in the same browser while the request was
on its way (two tabs submitting an account's deletion, the second answered after another account
signed in). Only logging out clears the cookie, its own. A request made for an account (the
`X-Taskto-Expected-User` header) that is answered `401` ends the web app's session for that account
only: a window signed in as another account stays signed in.

Each session keeps what [your sessions](#your-sessions) list: when it was made, when it was last
used (written at most once a minute) and the names of the browser and system its login was made
with, read from the `User-Agent` header (for example `Firefox`, `macOS`). The header itself and
the client's address are not stored.

### Access tokens

Agents and scripts authenticate with a personal access token instead of a session:
`Authorization: Bearer ttp_…` ([make one](#tokens)). A token is one user's in one
workspace, and acts with exactly that user's access there, checked again on every request:

- it must exist, not have expired, and its user must still be a member of its workspace;
  otherwise `401`. Revoking it, its expiry and its user leaving take effect at once. While the
  operator's [access token cap](install.md#access-token-lifetime) is set it must also be younger than the cap,
  counted from its creation: an older one is `401 token_invalid` on every route and on `/mcp`, whatever its own expiry;
- it reaches its own workspace only: any other is `404`, as for an outsider;
- only these routes take one, and all of them do the same checks as with a session:

  | Routes | |
  |---|---|
  | `GET /api/workspaces/{workspace}/members` | who can be assigned a card |
  | `GET …/spaces`, `GET …/spaces/{space}`, `GET …/spaces/{space}/members` | reading spaces |
  | `…/spaces/{space}/docs…`, `GET …/history…`, `GET …/deleted-documents`, `…/restore/…` | the [knowledge base](#knowledge-base), all of it but removing old versions from history |
  | `GET …/search`, `GET …/spaces/{space}/search`, `POST …/search`, `POST …/spaces/{space}/search` | [searching](#search) |
  | `…/spaces/{space}/boards…` | the [boards](#boards), all of it |
  | `GET …/apps`, `GET …/apps/{app}`, `GET …/apps/{app}/surface`, `GET …/apps/{app}/releases[/{release}]`, `GET …/apps/{app}/records…` (the list, `deleted`, `query` and a record's `history` and `effects`), `GET …/apps/{app}/effects`, `POST …/apps/{app}/actions` | [personal apps](#personal-apps): reading an app and its rows, and running its actions, as the token's user: the space's access and the app's roles are checked as for a session, and rows a token adds or changes are marked with its name |

  The rest of the apps' routes take a session only (`403` with a token): creating, changing,
  moving, copying, previewing, publishing and rolling back an app, its roles, installing a
  template, restoring a record, retrying an effect, a device's [offline
  download](#get-appsappoffline) and the photo uploads and attachments. They are the web
  app's own (the builder, a device's queue, bytes that aren't JSON), and a token builds and
  changes apps through the [MCP tools](mcp.md) (`create_app`, `update_app`), which check the
  same rules. A request to an apps route that names an account (`X-Taskto-Expected-User`, the
  offline outbox's) is a session's: with a token it is `403` too.

  Every other route answers `403` to a request carrying a token, whatever else it carries
  (a session cookie too): logging in and out, setup, `GET /api/me`, invites, managing
  members and spaces, removing a file's old versions from history, provider accounts,
  search settings and consent, conversations, and the tokens API itself. So a token never changes the account and never makes a token.

A request carrying a token is authenticated by the token alone: its session cookie, if it
has one, is ignored. Only `Bearer` values starting with `ttp_` are tokens; other
`Authorization` headers (a reverse proxy's Basic auth, say) are left alone. Changes made
with a token are marked with its name: a document's commit has the token as committer
(`agent` in the history is `<name> (access token)`), and a card or comment's author has
`"agent": true, "via": "<name>"`.

### CSRF

Every `/api` request with a method other than `GET`, `HEAD` or `OPTIONS` must:

- not be cross-origin: a browser's `Sec-Fetch-Site` must be `same-origin` or `none`, or,
  without that header, an `Origin` must match the `Host`. Otherwise `403`.
- have `Content-Type: application/json` when they carry a body. Otherwise `415`. A
  request without a body (`DELETE`, `POST /api/logout`) needs no content type; the
  cross-origin rule above still applies to it. The routes that take bytes,
  [`PUT /api/me/picture`](#profile-pictures), [`PUT …/docs/{path}`](#put-apiworkspacesworkspacespacesspacedocspath),
  [`PUT …/apps/{app}/uploads/{upload}`](#photo-attachments) and
  [`PUT …/whiteboards/{path}/images/{id}`](#put-apiworkspacesworkspacespacesspacewhiteboardspathimagesid), accept `application/octet-stream`.

A cross-site form can't meet the second rule (it can't send either type), and a script on another site can't meet
either without a CORS preflight, which the server never grants. Clients that aren't
browsers send neither header and pass the first rule. This is middleware around the whole
server, so new routes get it without doing anything. `GET` routes must never change
state.

Requests with an [access token](#access-tokens) go through the same checks: an agent or
script sends no `Sec-Fetch-Site` or `Origin` and a JSON body, so they pass, and a web page
can't attach a token it doesn't have. `/mcp`, outside `/api`, refuses cross-origin
requests the same way.

### Workspaces and access

A user belongs to one or more workspaces, each with a role: `admin` or `member`. Admins
manage members and invites. A solo install is a workspace with one admin; a team is the
same workspace with more members. "Switching workspace" is using another workspace ID
from `GET /api/me`. The first workspace is made by [setup](#post-apisetup); later ones by
[`POST /api/workspaces`](#post-apiworkspaces), if the operator's `-workspace-creation`
setting lets the caller ([install.md](install.md#who-may-create-a-workspace)). Workspaces
share nothing: members, spaces, boards, apps, documents, tokens and settings belong to one.

Workspace routes are `/api/workspaces/{workspace}/…`. A caller who isn't a member gets
`404`, the same as for a workspace that doesn't exist, so outsiders can't tell which IDs
exist. A member calling an admin-only route gets `403`.

In Go, a route opts in with `auth.Service.RequireMember` or `RequireAdmin`, and reads the
caller with `auth.UserFrom` and `auth.MembershipFrom`.

### Spaces and access

Everything people store (files, conversations, boards, apps) lives in a **space** of a
workspace. Every member has a **private space**, and admins create **shared spaces** with
a member list. Who may do what:

| Space | Reads | Writes |
|---|---|---|
| Private | its owner | its owner |
| Shared | its editors and viewers | its editors, until the space is archived |

- Only members of the space's workspace have any access. Removing someone from the
  workspace removes them from all its shared spaces at once.
- **Admins get no access to other people's private spaces**, and don't read shared spaces
  they aren't members of. They can list every shared space (`?all=true`), see its details
  and member list, and manage its members, themselves included: an admin who wants to read
  a shared space adds themselves, and every member sees that in the member list.
- A space the caller can't read answers `404`, the same as one that doesn't exist, also
  when it belongs to another workspace. `403` means the caller can read the space but not
  do this: write as a viewer, write to an archived space, or call an admin-only route.

Routes on a space's content are `/api/workspaces/{workspace}/spaces/{space}/…` and wrap
their handler in `access.Checker.RequireSpace(access.Read or access.Write, …)`, which puts
the space, with the caller's role and access, on the context (`access.SpaceFrom`). Code
without a request, like the agent acting for a user, asks `Check`, `CanRead`, `CanWrite`
or `Readable` with that user's ID. A space's files are under
`<data>/workspaces/<workspace>/spaces/<space>/`; open them with `access.OpenRoot`, or
build paths with `access.SafeJoin`, never `filepath.Join` on names from people or models.

**Leaving a workspace.** The member's private space and its content are kept, and nobody
can open them: not admins, not the former member. If they rejoin, they get the same
private space back; their shared-space memberships are not restored. An account with
private spaces can't be deleted yet: what becomes of them is still open.

## First-run setup

### `GET /api/setup`

`200 {"needed": true}` while no user exists, `{"needed": false}` after.

### `POST /api/setup`

Creates the owner, as admin of the first workspace, and logs them in. Only works while no
user exists; otherwise `409`. Two setups at the same time can't both succeed.

```json
{"email": "owner@example.com", "name": "Owner", "password": "…", "workspace_name": "Home", "setup_token": "…"}
```

`setup_token` is the token the server prints to its log when it starts with no user
(`setup_token=…`), so only someone who can read the log can set it up. It is 256 random
bits, compared in constant time, made anew at each start, and refused once setup is done.
Missing or wrong: `403`.

`201` with the same body as `GET /api/me`, and the session cookie. `400` for an invalid
email, an empty name or workspace name (1–100 characters), or a password of fewer than 12
characters or more than 1024 bytes.

## Logging in and out

### `POST /api/login`

```json
{"email": "owner@example.com", "password": "…"}
```

`200` with the `GET /api/me` body and the session cookie; an existing session cookie on
the request is revoked. `401 wrong email or password` for an unknown address or a wrong
password, which take the same time. Email addresses are matched without regard to case.

Failed logins are limited in memory, in 15-minute windows: 30 per client address (an IPv6
client counts per /64), 10 per email from one address, and 100 per email from all
addresses. Over any of them, `429` with `Retry-After` in seconds, even with the right
password. A successful login doesn't count. The limits treat an email the same whether it
has an account or not, so the answers never reveal which addresses exist, and someone
failing from their own address can't lock the account's owner out. Behind a reverse proxy,
the client address is taken from `X-Forwarded-For` only when the direct peer is one of the
`trusted_proxies`: the right-most address in it that isn't a trusted proxy. Otherwise the
header is ignored ([install.md](install.md#the-clients-address-behind-a-proxy)).

Passwords are hashed with argon2id (64 MiB, 3 passes, 4 lanes; RFC 9106's second
recommended setting), at most two at a time to bound memory.

`403 password_login_disabled` when the operator turned passwords off. An account made by
signing in with a provider has no password: it gets the same `401` as a wrong one, in the
same time.

A user with [two-factor login](#two-factor-login) on gets no session from the right
password: `200` with a challenge instead, no cookie, and the existing session cookie left
alone. The login finishes at [`POST /api/login/two-factor`](#post-apilogintwo-factor).

```json
{"two_factor_required": true, "challenge": "…", "expires_at": "…"}
```

### `GET /api/login/methods`

No login needed. How people can sign in here, for the login screen:

```json
{"password": true, "sso": [{"id": "google", "name": "Google"}, {"id": "authentik", "name": "Authentik"}], "reset_by_email": false}
```

`password` is `false` when the operator turned passwords off; `sso` is `[]` without providers;
`reset_by_email` is `true` when a person can ask for a reset link by email
([below](#post-apipassword-resetrequest)).

## Single sign-on

Signing in with an OpenID Connect provider the operator configured ([sso.md](sso.md)). Both
routes refuse access tokens.

### `POST /api/sso/{provider}/start`

No login needed. `{"next": "/path#fragment"}`, where `next` is optional: the page to come back
to. It must be a path on this server (one leading `/`, not `//` or `/\`, no backslash or
control character, at most 2048 bytes); otherwise `/` is used.

```json
{"url": "https://accounts.example.com/o/oauth2/v2/auth?…"}
```

`200` with the provider's authorization URL, which the web app opens, and a cookie that holds
the attempt's state: `__Host-taskto_sso_<id>` (`<id>` is derived from the state, so every start
has a cookie of its own), `Secure`, `HttpOnly`, `SameSite=Lax`, `Path=/`, for 10 minutes
(`taskto_sso_<id>` and not `Secure` with `insecure_cookies`). A browser keeps at most 8 attempts:
a start past that drops the oldest and clears it, and clears the cookies of attempts the server
no longer holds. The state, a nonce and a PKCE verifier are kept in the server's memory only. `404 sso_unknown_provider`; `502 sso_failed`
if the provider can't be reached; `429` over 30 starts per client address in 15 minutes, or
when too many logins wait (`Retry-After`). It is a `POST`, so the CSRF guard applies.

### `GET /api/sso/{provider}/callback`

The provider redirects the browser here with `code` and `state`. It is the one `GET` that
changes state, since a redirect can't be a `POST`. It acts only when `state` equals the
attempt's own `__Host-taskto_sso_<id>` cookie and a pending login of this provider that it uses up: a link
forged for another browser, and a replay, find none, and a callback to another provider than
the login was started for finds none and leaves the login for the right one. The code is
exchanged with the PKCE verifier, without following a redirect. Every call to the provider is
`https`; `http` is accepted only for a provider whose issuer is itself `http` on a loopback
host (development), and only to loopback hosts. Discovery, keys and user info follow a redirect
only within the origin they started from: the same scheme, port and host name, compared in
ASCII letters only (a host name that isn't ASCII never matches, so Unicode look-alikes can't
pass as the same origin). So nothing is downgraded to `http` or sent to another origin, user
info's bearer token included. The ID token's signature, issuer, expiry and nonce
are checked, its `aud` must be this client alone (a token that names another audience too is
refused), and its `azp`, when present at all, must be the string of this client's ID (an empty,
`null` or non-string `azp` is refused).

It always answers `303`. It clears the attempt's own cookie once it has used up the attempt's
state, and no other: another attempt's cookie, started in another tab, is left, so a slow or
stale callback can't take away a newer sign-in's. A callback that finds no state, or one of
another provider, clears nothing:

- on success, to `next`, with a new session cookie (a session the browser already had is
  revoked). An identity already linked logs in its user; otherwise a verified email (or a
  `trust_email` provider's) that belongs to a user links the identity to them; otherwise a
  pending invite for the email creates an account with no password and accepts every pending
  invite for that email; otherwise it is refused. All of it in one transaction. With Google,
  linking and creating need an address Google vouches for: a domain that is `gmail.com` in
  ASCII letters, in either case, as the `email` claim has it, or an `hd` claim that isn't blank.
  A `next` that is the invite screen (`/invite…`) goes to `/w/<id>/conversations` instead when
  the sign-in made the account, since its invites are used up: the workspace is the one of the
  invite whose token is in `next`'s fragment (`/invite#<token>`) if this sign-in accepted that
  very invite, else of the first invite accepted (the oldest); another invite's token (someone
  else's, or an expired one) never picks it. For an existing account the invite stays pending and `next` is kept;
- on failure, to `/?sso_error=<code>`, one of the `sso_*` [error codes](#error-codes) above.
  An error from the provider, such as `access_denied`, is `sso_failed`.

### `POST /api/logout`

Revokes the session the request carries. `204`, also without a session, unless the request names
its account (`X-Taskto-Expected-User`, as the web app's does): that header's rules, the same on
every `/api` route, come first, so without a session it is `401`, and with another account's
session `409 session_account_changed`. It never expires the browser's session cookie: by the time the answer arrives, another tab may have signed in and
replaced it, and an expiring cookie can't be limited to the session it was for. The revoked token
is refused like any unknown one (`401`, which doesn't touch the cookie either), and the next login
replaces it.

An optional body names the login the sign-out is for, as `GET /api/me` names it:

```json
{"session": "c1d2e3"}
```

The session is then revoked only if it is the one the request carries. If the request carries
another login that is still going on, nothing is revoked and the answer is
`409 session_account_changed`: a sign-out tried again after its first answer was
lost, from a page whose browser has signed in again since (the same account in another tab), never
ends that newer login. A request whose login is over already (revoked, expired) has nothing to end:
without the header it is answered `204` whatever it names; with it, `401`. The web app always names
both the login and the account, and takes either answer as a sign-out done.

### `GET /api/me`

```json
{
  "user": {"id": 1, "email": "owner@example.com", "name": "Owner", "locale": "pt-BR", "time_zone": "Europe/Lisbon"},
  "workspaces": [{"id": 1, "name": "Home", "role": "admin", "locale": "", "suspended": false, "agent_activity_notice_due": true}],
  "can_create_workspace": true,
  "is_operator": true,
  "is_org_admin": false,
  "computers": false,
  "has_password": true,
  "password_login": true,
  "session": "4f1c…"
}
```

`session` is the public id of the login the reply is for, as `GET /api/me/sessions` names it: the
one a login just made (in the replies of the calls that sign in), or the one the request came
with; empty for an access token. The web app compares it to know a login is still the same one,
not only the same account.

Workspaces are listed oldest first. `suspended` is whether the workspace is [suspended](#deleting-a-workspace)
because its deletion is requested, which the web app uses to show it as suspended in the workspace switcher
and in place of its pages instead of failing on every call. Requires a login. `can_create_workspace` is whether
[`POST /api/workspaces`](#post-apiworkspaces) would let this user in now, which the web
app uses to offer "New workspace". `is_operator` is whether the user is an
[operator](#operators), which the web app uses to show Settings' server-wide panels (the backups'
status, outgoing email). `is_org_admin` is whether the user is an [org admin](#org-admin-routes), which the
web app uses to show Settings → Organization. `computers` is whether this server serves the
[paired computers](#paired-computers) routes, which the web app uses to show Settings → Computers; it is
`false` on a server that does not, and is in every reply that carries this object (setup, login, the
second login step, password recovery, profile changes).

`has_password` and `password_login` are independent. `has_password` is whether this account has a
password at all (an account made by signing in with a provider has none); it decides whether
[`POST /api/me/password`](#post-apimepassword) can succeed, since that route needs the current
password, and the web app shows the change form only then. `password_login` is whether the server
lets passwords be used to sign in (it is `false` when the operator turned passwords off,
[sso.md](sso.md#turning-passwords-off)); changing one's own password still works with it off, but
turning on two-factor login (`POST /api/me/two-factor/enrol`) and password resets are refused
with `password_login_disabled`, so the web app offers two-factor setup only when both are `true`.
An account with no password cannot be sent a reset link by email, which skips it, but an admin who
administers all of its workspaces can make one. Both fields are in every reply that carries this
object.

#### Operators

Some routes show or use what belongs to the whole server, not to one workspace: the backups'
status (which can name the backup host) and the outgoing email (the SMTP server, and test
messages sent through the operator's relay). Their callers must be admins of the workspace in the
URL **and operators**: admins of the workspace the server's [setup](#post-apisetup) made. That
workspace carries a stored marker (`workspaces.is_setup`, set by setup, or by the migration on a
server that already ran it, for its oldest workspace); it is not "the lowest id", and no route
can set it on another. Admins of workspaces created later with
[`POST /api/workspaces`](#post-apiworkspaces) are not operators, so they get `403`
`operator_only` there, and `is_operator` is `false` for them. The [setup checklist](#setup-checklist)
lists its two server-wide steps (`email`, `backups`) to operators only. Other admin routes act only on
their own workspace (its members, providers, search settings, dictation settings, shared CLI
accounts), so any of its admins may use them.

`user.locale` is the language the user picked, a BCP 47 tag, or `""` for none (the web app
then follows the browser). A workspace's `locale` is its default language, or `""` for
English. Only `/api/me` shows a user's own locale; member lists show nobody's. See
[i18n.md](i18n.md).

`user.time_zone` is the user's own time zone, an IANA name such as `Europe/Lisbon`, or `""` for none
yet (the server then uses UTC). It is theirs in every workspace, and `/api/me` is the only place it is
shown. What the server times for a person is timed by it: [due-date reminders](#due-date-reminders), and
the [daily email summary](#get-apiworkspacesworkspacenotification-email), except for a previously chosen summary zone until the person explicitly saves their profile zone. The web app sends the browser's once, when the account has none.

### `PATCH /api/me`

`{"locale": "pt-BR"}` → the new `GET /api/me`. Changes the caller's own settings; a field
left out stays as it is. `locale` is a BCP 47 tag of a language, optionally with a script
and a region, in canonical case (`pt-BR`, `zh-Hant-TW`, `sr-Latn`, `es-419`), or `""` for
none; anything else, variants and extensions included (`de-CH-1901`), is a `400`. Such a
tag is stored also when the web app has no translation for it. Requires a login (a session, not an access token).

`{"name": "Maria Silva"}` sets the caller's own display name, the one they chose at setup or when
accepting an invitation. It is trimmed and follows setup's and invitations' rule: 1 to 100 characters, with no
control character (NUL, a newline), line or paragraph separator, or bidirectional override or isolate; anything
else is a `400` `name_length` (with `params.max`), and nothing in the same request is changed. A person changes
only their own name: the route takes no user, an access token is refused (`403` `token_refused`), and a disabled
account has no session left, so a new request is `401` `not_logged_in`; a request already in flight when the account
was disabled is refused `403` `account_disabled` (checked again in the write's transaction). Every read takes the name
from the account when it is read (members, boards, comments, conversations, notifications), so the new name shows
as soon as other people's views next load; the author of a commit already made in a space's history keeps the name
it was made with. A name change is not in the [audit log](audit.md): it changes nobody's access, and the log
records no free text.

`{"time_zone": "Europe/Lisbon"}` sets the caller's time zone: an IANA name that the server's time zone
database knows (`America/Sao_Paulo`, `Asia/Kolkata`, `UTC`), or `""` to clear it (UTC again). Anything
else, `Local` and names longer than 64 bytes included, is a `400` `time_zone_invalid`, and nothing in
the same request is changed. A change moves, in the same transaction, what was timed by the old zone:
the caller's reminders for the cards assigned to them, and their daily email summaries that follow it.
Setting the zone it already is changes nothing.

`{"browser_time_zone": "Europe/Lisbon"}` is the web app's first guess: it sets the zone only if the
caller has none, and is ignored otherwise (so a browser on a trip never replaces a zone a person
picked). A name the server doesn't know is ignored too, with a `200`, not an error. If both fields are
sent, `time_zone` is applied first.

### Profile pictures

Only the signed-in person can read or change their picture. These routes require a browser
session. The picture appears in Profile and the account menu across that person's workspaces.
Member lists and other accounts do not receive it.

- `PUT /api/me/picture` takes a 256 × 256 PNG of at most 512 KiB as `application/octet-stream`.
  The web app accepts JPEG, PNG and WebP files up to 10 MB, previews a centered square crop
  and sends just that crop on Save. The server checks the dimensions before decoding and
  re-encodes the pixels without metadata. Invalid input returns `400 picture_invalid` and keeps
  the previous picture.
- `DELETE /api/me/picture` removes the picture. Both writes return the updated `GET /api/me`
  response. Its optional `user.picture` is the current version, absent when there is no picture.
- `GET /api/me/picture/{version}` returns the caller’s current PNG with `Cache-Control: no-store`.
  A replaced, missing or other person's version returns `404`. Deleting the account also deletes
  its picture.

### `POST /api/workspaces`

`{"name": "Side project"}` → `201` with `GET /api/me`'s reply for the caller, now with the
new workspace in it, and the new one's membership as `workspace`:
`{"workspace": {"id", "name", "role": "admin", "locale": ""}, "user", "workspaces", "can_create_workspace"}`.

Creates a workspace with the caller as its first admin, and nothing else in it but their
own private space (with its personal board), as setup does for the first one, in one
transaction. Who may is the operator's `-workspace-creation` setting: `admins` (the
default: someone who is an admin of at least one workspace), `anyone` (every logged-in
person) or `off` (nobody, so the server keeps the workspace setup made). Otherwise `403`
`workspace_creation_refused`, which `can_create_workspace` told in advance. The name is 1
to 100 characters (`400` `workspace_name_length`), after trimming, with no control
character (NUL, a newline), line or paragraph separator, or bidirectional override or isolate
(setup's names follow the same rule); names needn't be unique. Whatever the setting, one account
can create at most 10 workspaces, ever (`403` `workspace_limit`), and 5 within an hour (`429`
`too_many_workspaces`, with `Retry-After`; the check is in the database, so it holds across
restarts and concurrent requests). Requires a login (a session, not an access token: `403` `token_refused`).
Recorded as `workspace_created` in the [audit log](audit.md), on the new workspace (so
it is in that workspace's log, which the person who made it admins, and not in the first's).

### `PATCH /api/workspaces/{workspace}`

Admins. `{"locale": "pt-BR"}` → the workspace as in `GET /api/me`
(`{"id", "name", "role", "locale"}`). Sets the workspace's default language, which members
get when their browser asks for none the web app has; `""` is English. Same tags as
`PATCH /api/me`.

`{"name": "Studio", "current_name": "Home"}` renames the workspace. Names are trimmed and
follow the same rules as setup. The current name must match what the admin last read; otherwise
`409 workspace_name_changed` returns `{"error", "code", "current"}` and changes nothing. The
name and the audit event are saved together. The workspace ID and routes stay the same.

`{"public_links": "on"}` (or `"off"`, the default of a workspace) lets members who can write a
space publish its documents to a link anyone can open, and turns every existing link off at once
when set to `off` ([Publishing](#publishing)); anything else is `400 bad_request`.

`{"public_form_daily_cap": 500}` sets how many submissions one public form link takes in 24 hours
(a whole number from 1 to 10000, 500 by default); anything else is `400 public_form_cap_invalid`
(`min`, `max`; a fraction, text or a number out of range alike; `null` leaves it as it is) and changes nothing, whatever else the request holds. The fields may be
sent together. The change is a `workspace_updated` audit event with `public_form_daily_cap` among
its `fields` and the number as `cap`.

`{"nodes": "allowed" | "off"}` is the admins' switch for [paired computers](#paired-computers) in this
workspace (`"allowed"` by default; anything else is `400 bad_request`). Turning it `off`, in the one
transaction that records it, drops the workspace from every computer that serves it (each is audited as
`node_workspaces_changed`, `allowed: false`, with the admin as actor), which ends those computers' turns
there, and, after the commit, ends the tunnel of every computer left with no workspace at all; a computer
that still serves another workspace keeps its tunnel. Turning it back to `allowed` gives nothing back:
people choose the workspace again, with their password. While it is `off`, confirming a computer with
the workspace and adding it to one are `409 nodes_off` for a member of it (`404` for a person who is not
a member, as before). The setting is kept whether or not the server's operator has computers on. The
change is a `workspace_updated` event with `nodes` among its `fields` and `allowed` as its value.

## Passwords

A user changes their own password with the current one. An admin can make a reset link for
a member who lost theirs. Either way, every session of the account ends, and so do its
reset links; the browser that set the new password gets a new session (with a reset link, only for an
account without two-factor login: the others get a code to give first). Access tokens keep
working: they are listed, and revoked, under [Tokens](#tokens). These routes take a
session, never an access token (`403`). New passwords are 12 to 1024 characters, as at
setup.

### `POST /api/me/password`

The caller's own password; the route names no user, and the body takes no other field.

```json
{"current_password": "…", "new_password": "…"}
```

`204` with a new session cookie. `400` without a current password, or with a new one that
is too short or too long. `403 the current password is wrong`: `403` rather than `401`,
since the session is fine, which is also the answer for an account that has no password (made by
signing in with a provider). Wrong current passwords count against the
[login limits](#post-apilogin), for the caller's email and address: past them, `429` with
`Retry-After`, even with the right one. `409` if the password changed meanwhile.

### `POST /api/workspaces/{workspace}/members/{user}/password-reset`

Admin only, with no body. Makes a reset link's token for a member, in place of any earlier
one. It works once, for 24 hours, and is shown only now; the database keeps its SHA-256.
The admin sends the link (`/reset-password#<token>`, the token in the fragment, like an
invite's); a person can also ask for one by email themselves, [below](#post-apipassword-resetrequest).

```json
{"token": "…", "expires_at": "…"}
```

`201`. `404` if the user isn't a member of the workspace. `400` for the admin's own
account: they change it with their current password. `403` if the member also belongs to a
workspace the admin doesn't administer: whoever has the link can take over the account, so
only someone who administers every one of its workspaces can make one. `403 password_login_disabled`
when the operator turned passwords off: a link nobody could use isn't made.

### `POST /api/password-reset`

No login needed. `{"token": "…", "password": "…"}` sets the password of the account the
link is for, ends its sessions, half-done logins and reset links, and logs it in here: `200` with the
`GET /api/me` body and the session cookie (a session the browser already had, anyone's,
is revoked). **For an account with [two-factor login](#two-factor-login) on, the link is no
second factor**: the password is set and everything ends as above, but the answer is the login's
challenge (`200`, `{"two_factor_required": true, "challenge": "…", "expires_at": "…"}`), no
cookie and no session, and the browser finishes at [`POST /api/login/two-factor`](#post-apilogintwo-factor)
with a code. A reset also drops a two-factor enrolment that wasn't confirmed. `400` for a password that is too short or too long, which leaves the link
usable. `404` if the token is unknown, used, replaced or expired. `403 password_login_disabled`
when the operator turned passwords off.

## Your sessions

The browsers and devices logged in as you, to see and to sign out. These routes act on the
caller's own sessions only, take a session and never an access token (`403`), and never return a
session's token. A session is named by its `id`, a random 128-bit value in hex that is never reused (so a page that listed a session
since signed out can't end a later login by it) and is no way into the session; another user's
id, and anything that isn't an `id`, is `session_not_found`. A request whose own session has
ended since it was authenticated is `401` `not_logged_in` and ends nothing. Connections that
stay open with a session (an event stream of a conversation, the agent browser's live view) end
with it, at once or at the latest within seconds.

A session also ends when the server's session policy says so ([install.md](install.md#session-lifetime-and-idle-timeout)):
once it is older than `session_lifetime` from its creation, or has not been used for `session_idle_timeout`
(its last use is recorded at most once a minute). It is then `401` like any other unknown session, it is not
listed, and the connections that stay open with it end. Access tokens are not sessions and ignore the policy.

### `GET /api/me/sessions`

`200` `{"sessions": [...]}` of the sessions that haven't expired, the current one first, then the
most recently used:

```json
{"sessions": [{"id": "9f2c4e6a8b0d1f3a5c7e9b1d3f5a7c9e", "browser": "Firefox", "os": "macOS", "created_at": "2026-11-20T10:00:00.000Z",
  "last_seen_at": "2026-11-24T09:30:00.000Z", "expires_at": "2026-12-20T10:00:00.000Z", "current": true}]}
```

`browser` and `os` are `""` when the `User-Agent` didn't say. `last_seen_at` is `created_at` for a
session not used since its login.

### `DELETE /api/me/sessions/{session}`

Signs that session out at once, with its push subscriptions. `204`; `404` `session_not_found`; `400`
`session_current` for the session making the request, which `POST /api/logout` ends.

### `DELETE /api/me/sessions`

Signs out every other session of the caller, keeping the one making the request. `200`
`{"revoked": n}`, the number ended.

## Two-factor login

A user can ask for a code from an authenticator app (TOTP, RFC 6238: HMAC-SHA1, six digits,
30-second steps) after the right password, on top of it. The routes under `/api/me/two-factor`
take the caller's session, never an access token (`403`), and act on the caller only: none names a
user, and none takes one in the body. `POST /api/login/two-factor` is the exception that needs
no session (the password step gave a challenge, not a session), and an admin's clearing a member's
is the other, both below.

- **Where it applies.** The password login (`POST /api/login`). **Signing in with a provider
  has no second step**: the identity provider's own sign-in, and its own two-factor login if
  the operator asked it for one, is what vouches for the person
  ([sso.md](sso.md#two-factor-login)). Access tokens and the CLI turns never had one and are
  unaffected, and so is an invite's acceptance by a new person (they have none yet). A
  password reset link's use is **not**: for an account with it on, the link sets the password and then
  asks for a code, as a login does. An existing account that takes an invite logs in first, and
  so is asked for its code too.
- **The secret** is 160 random bits, kept sealed with the server's key
  (`<data>/server.key`, AES-GCM, bound to the user) in `user_totp`, never in clear and never
  returned again after the enrolment; losing the key makes it unreadable, as for the other
  sealed secrets, and an admin then clears it. **Recovery codes** are ten of 60 random bits
  (`xxxx-xxxx-xxxx`), shown once and kept as a keyed hash (HMAC under a key derived from the
  server's); each works once.
- **Codes.** A TOTP code is accepted for the current 30-second step and the one either side,
  but only for a step later than the last one accepted for the user, so a code can't be
  replayed (not in its own step, and not an earlier step's). A code is six digits; a recovery
  code is twelve characters, with case, spaces and dashes not mattering.
- **Limits.** The second step has limits of its own, in 15-minute windows, of wrong codes:
  30 per client address, 10 per user from one address, and 30 per user from all addresses.
  Over any of them, `429 too_many_two_factor_codes` with `Retry-After`, even with the right
  code. One challenge also takes at most 5 wrong codes: they are counted, and the code
  checked, in the transaction that uses the challenge up, so requests sent at once can't try
  more. A wrong password in the routes below
  counts against the [login limits](#post-apilogin), as at `POST /api/me/password`.

### `POST /api/login/two-factor`

The second step of a login that answered with a challenge. No session needed.

```json
{"challenge": "…", "code": "123456"}
```

`code` is the app's code or a recovery code. `200` with the `GET /api/me` body and the
session cookie, as `POST /api/login` answers, and an existing session cookie on the request is
revoked. The challenge is used up. `401 wrong_two_factor_code` for a wrong code, which leaves
the challenge for another try (up to 5); `401 two_factor_challenge_invalid` for a challenge
that is unknown, used, expired or used up. `400` without a code. Until this succeeds there is
no session: the password step (a login, a reset link) makes the challenge in the transaction
that checks the password hash is still the user's and reads whether two-factor login is on, so
neither a concurrent enrolment nor a concurrent change of the password gets a session or a challenge it
shouldn't; a change of the password ends every challenge. The challenge is a token only this route reads, stored as its SHA-256, and no
other route accepts it, as a cookie or as an access token.

### `GET /api/me/two-factor`

```json
{"enabled": true, "recovery_codes_left": 8}
```

### `POST /api/me/two-factor/enrol`

`{"password": "…"}`: starts turning it on. `200`:

```json
{"enrolment": "…", "secret": "GEZDGNBVGY3TQOJQ…", "otpauth_uri": "otpauth://totp/taskto:me@example.com?secret=…&issuer=taskto&…"}
```

The web app draws `otpauth_uri` as a QR code in the browser (the secret goes nowhere else)
and shows `secret` as text for typing in. Nothing is on yet: login asks for no code until
[`confirm`](#post-apimetwo-factorconfirm), which needs `enrolment`, a random id for this
enrolment that expires after 15 minutes. Asking again before that makes a new secret and a new
id, and the earlier one can no longer be confirmed (another tab's code can't turn on a secret it
didn't show). A change of the password, or a reset, drops an enrolment that wasn't confirmed.
`403 wrong_password` (counted against the login limits); `409 two_factor_already_on`;
`403 two_factor_no_password`; `403 password_login_disabled` when passwords are off, since
two-factor login protects nothing then.

### `POST /api/me/two-factor/confirm`

`{"enrolment": "…", "code": "123456"}`: a code from the app for the secret `enrol` made,
with the `enrolment` it answered, turns two-factor login on, and answers `200` with the recovery codes, this once:

```json
{"recovery_codes": ["k3m9-p0qz-7xaf", "…"]}
```

`403 wrong_two_factor_code`; `409 two_factor_not_started` without an `enrol` first, or with
an `enrolment` that is missing, unknown, replaced by a later one or expired; `409 two_factor_already_on`.

### `POST /api/me/two-factor/disable`

`{"password": "…", "code": "…"}`: the password and a code (the app's, or a recovery code
for someone who lost the phone). `204`; the secret, the recovery codes and any half-done
logins are deleted. `403 wrong_password`, `403 wrong_two_factor_code`, `409 two_factor_not_on`.

### `POST /api/me/two-factor/recovery-codes`

Same body and errors as `disable`: makes ten new recovery codes, in place of all the old ones,
and answers `200` with `{"recovery_codes": […]}` this once.

### `DELETE /api/workspaces/{workspace}/members/{user}/two-factor`

Admin only, no body. Clears a member's two-factor login: their secret, recovery codes and
half-done logins are deleted and **their sessions end**, so a login of someone else's that
got through is out too, and they log in with the password alone, to turn it on again.
The rule is the password reset link's: the admin must administer every workspace the member
belongs to (`403 two_factor_clear_elsewhere`), and can't use it on their own account
(`400 two_factor_clear_own`). `404` if the user isn't a member of the workspace;
`409 two_factor_not_on` if the member has none. `204`.

### `PUT /api/workspaces/{workspace}/two-factor-requirement`

Admin only, a browser session only (an access token is `403 token_refused`). `{"required": true}`
or `{"required": false}` and nothing else; it answers `200` with the workspace as `GET /api/me`
lists it, with `require_two_factor` set. It is off by default, so a workspace that never turns it on is
unchanged. A request that changes nothing is `200` and records nothing.

While it is on, a member **whose session is a password session** (every session is, except one a
provider's sign-in made; one of unknown origin counts as a password session) **and who has no
two-factor login on** is refused on every route under `/api/workspaces/{workspace}/`, by the check that
finds the caller's membership, with `403 two_factor_enrolment_required`. What stays open to them is
what isn't under that path: [`/api/me/two-factor`](#two-factor-login) to turn it on, `POST /api/logout`,
`GET /api/me` (whose `workspaces[]` carry `require_two_factor` and, for the caller,
`two_factor_enrolment_required`, which the web app turns into a page leading to the enrolment) and
the routes that act on the caller's own account. The next request after the enrolment is let through.
A person is gated only in the workspaces that require it. **Single sign-on sessions are never gated**:
the identity provider owns their second factor ([sso.md](sso.md#two-factor-login)). An account with
no password isn't gated, and nothing is gated while the operator has turned password logins off, since
there would be no way to enrol.

**Access tokens** of a gated member are refused the same way (the API, and `/mcp`, where it is `403`
with a message) until they enrol: a token has no session, so it counts as a password login whenever
the account has a password.

An admin who signs in with a password and has no two-factor login of their own can't turn it on
(`409 two_factor_requirement_self`), so the requirement can't lock them out. An admin's
[clearing of a member's two-factor login](#delete-apiworkspacesworkspacemembersusertwo-factor)
still works and is audited; the member is then gated again until they enrol. Turning it on or off
is audited as [`two_factor_requirement_changed`](audit.md); a refused request records nothing.

### `POST /api/password-reset/request`

No login needed; refuses access tokens. `{"email": "…"}` emails a reset link to that address,
for someone who forgot their password and has no admin to ask. It is on only where the server
can send email and knows its public address, which the link is built on
([install.md](install.md#email)); `GET /api/login/methods` says so (`reset_by_email`), and the
login page offers it only then.

`202` with `{}`, **the same whether or not an account has the address, and in the same time**:
the lookup and the send happen after the answer. A message goes only to an account that has a
password (not one made by signing in with a provider), to its own address, in the language the
person picked, else their workspace's default, else English. It holds `/reset-password#<token>`,
which works as an admin's link does: once, for 24 hours, and a new request replaces the earlier
link once the mail server has accepted the new email (a failed send leaves the earlier link as it was). The link is in the message and nowhere else: not in the answer, not in the log. A failed
send is logged by its step and the SMTP reply's number, and the person is not told.

`400 email_invalid` for something that isn't an email address. `409 mail_not_configured` where
the server can't email links, and `403 password_login_disabled` with passwords off, for every
address alike. `429 too_many_resets` with `Retry-After`: at most 5 requests per hour for one
address (whether or not an account has it, so it never says which do) and 20 per hour from one
client address (as for the [login limits](#post-apilogin), behind a trusted proxy the forwarded
address), or the server is busy: it takes in at most 30 reset requests at once and then one a second,
for everyone together, whatever addresses they ask for, never depending on how long sending takes. Emails
are made 8 at a time after the answer, and on shutdown the server ends the ones still being made. Using the link logs the person in, as for an
admin's link.

## Members

### `GET /api/workspaces/{workspace}/members`

Any member. Members can see each other (boards need it to assign cards).

```json
{"members": [{"id": 2, "email": "member@example.com", "name": "Member", "role": "member", "joined_at": "…", "disabled": false}]}
```

`disabled` is true for an account an admin switched off ([below](#disabling-a-member)).
`deletion_at` is when the account is purged, for one that was [deleted](#deleting-an-account) and
waits out its grace period (it is `disabled` too); `null` for the rest.

An admin's list also has `"two_factor": true` or `false` for each member, which says whether
they have [two-factor login](#two-factor-login) on, for the clear above; nobody else sees it.

### `PATCH /api/workspaces/{workspace}/members/{user}`

Admin only. `{"role": "admin"}` or `{"role": "member"}`. `204`; `404` if the user isn't a
member; `409` if it would leave the workspace without an admin.

### `DELETE /api/workspaces/{workspace}/members/{user}`

Admin only. Removes the member; their access to the workspace, and to all its shared
spaces, ends with their next request. Their private space is kept, closed (see
[Spaces and access](#spaces-and-access)). `204`; `404` if the user isn't a member; `409`
for the last admin. A disabled admin doesn't count as one: the workspace needs another whose
account is in use.

### Disabling a member

An admin can switch an account off without removing it, for someone who is away, has lost a
device or has left the company, and switch it on again later.

While an account is disabled:

- it is signed out everywhere at once, and its reset links end;
- it can't log in: a password login with the right password is `403 account_disabled` (a wrong
  one is the usual `401`, so nobody who doesn't know the password learns the account is off), a
  single sign-on is refused with `?sso_error=account_disabled`, and a reset link sets nothing;
- its access tokens, for the REST API and MCP, are refused (`401 token_invalid`);
- its conversations' agents and CLI turns are refused at their next call: no new turn starts, a
  turn running loses taskto's tools and its workspace account's proxy, and what a person's
  agent or a scheduled job would do for it is refused as for someone with no space;
- what is open when it is disabled is cut: an open [agent browser live
  view](agent-browser.md) ends at once (it also ends, within seconds, whenever its login does:
  signed out, revoked, or replaced by a password change or reset), and an open conversation's event
  stream ends at its next heartbeat;
- what was queued for it waits instead of failing: an app's effects and a scheduled
  job of its person (reminders, recurring jobs) are neither done nor failed while it is off, with
  no failure notification and no try used up, and are looked at again every minute; enabling the
  account lets them run as it was, with the access it has then;
- and what it owns stays: its memberships, spaces and their files, boards, apps, conversations,
  access tokens and CLI logins. Enabling it restores its access as it was, except for the
  sessions, which stay signed out: the person logs in again.

An account belongs to every workspace its person is in, so the switch is the account's, not one
workspace's, and the rule for who may flip it is the one for [password reset
links](#post-apiworkspacesworkspacemembersuserpassword-reset): an admin of **every** workspace the
account belongs to. Both routes take a session, never an access token (`403`), and no body.

#### `POST /api/workspaces/{workspace}/members/{user}/disable`

Admin only; the user must be a member of the workspace. `204`, also for an account that is
disabled already (nothing changes and nothing is recorded). `400 disable_own` for the caller's own
account; `403 disable_elsewhere` if the member belongs to a workspace the caller doesn't
administer; `404 member_not_found`. The caller can't leave a workspace without an admin this way:
the caller is an admin of each of the account's workspaces and in use themselves (`403
account_disabled` for an admin disabled by another at the same moment).

#### `POST /api/workspaces/{workspace}/members/{user}/enable`

The same rules and answers; enabling an account that isn't disabled changes nothing. Recorded in
the [audit log](audit.md) as `member_disabled` (with how many logins it ended) and
`member_enabled`.

A request an admin sent just before being disabled changes nothing either: the writes of an admin
(inviting, changing a role, removing a member, the workspace's settings, shared CLI accounts, the
integrations, the decisions on apps' integration requests)
read the admin's account again in their transaction and answer `403 account_disabled`.

### What stops when a member leaves or is disabled

What a person set going runs as that person, so it ends or waits with them. Nothing is handed
over to someone else: a routine, a connection or a login is never moved to another account.

| What of theirs | Removed from the workspace | Disabled |
|---|---|---|
| Routines | Deleted with their runs (a trigger on `memberships`). | Wait; an occurrence that was due runs once when the account is enabled again. |
| App schedules they run (they published the app, or rolled it back, last) | Their jobs are dropped and the schedules stop. Whoever publishes the app next runs them. | Wait; they run again when the account is enabled. |
| Access tokens, assistants' tokens among them | Deleted, each recorded as `access_token_revoked` with `cascade`. | Refused (`401 token_invalid`) and kept. |
| Connections to the workspace's integrations | Deleted with their sealed tokens. | Kept, unused while the account is off. |
| Conversations they own and shared | Kept, and nobody can open them: a conversation is read only while its owner is a member. | Nobody can open them while the account is off. |
| Conversations shared with them | They are taken off each, recorded as `conversation_unshared`. | They can't open them. |
| Paired computers they let this workspace use | The grant ends; a computer granted to no other workspace is disconnected. | Every computer of the account is disconnected. |
| Card and app record reminders | Cancelled. | Wait. |
| Personal skills and agents | Deleted. | Kept. |
| Coding agent accounts (CLI logins) and personal AI services | Kept with the account, which may belong to other workspaces, and no longer used here. | Refused in every workspace, and kept. |
| Their private space | Kept, closed: nobody can open it until they join again. | Kept. |

#### `POST /api/workspaces/{workspace}/members/{user}/offboarding/view`

An admin's report of what of a member's would stop or wait, to read before removing or disabling
them (the members screen shows it in both questions). A `POST` because opening it is
[audited](audit.md): the admin role is read again in the transaction that reads the figures, which
records `offboarding_report_viewed` with the member as its target and no details. Admin only, a
browser session only (an access token is `403 token_refused`). The body is empty or `{}`
(`400 invalid_json` otherwise). `404 member_not_found` when the user isn't a member of this
workspace, whatever other workspace they are in. A refused request records nothing.
`Cache-Control: no-store`.

```json
{
  "member": {"id": 2, "name": "Member", "role": "member", "disabled": false},
  "routines": [{"id": 4, "title": "Weekly digest", "paused": false}],
  "app_schedules": [
    {"space_id": 3, "space_name": "Team", "app_id": 7, "app_name": "Stand-up", "schedule": "daily", "paused": false},
    {"space_id": 9, "space_name": null, "app_id": null, "app_name": null, "schedule": null, "paused": false}
  ],
  "access_tokens": {"count": 2, "assistants": 1},
  "cli_accounts": [{"cli": "claude", "count": 1}],
  "provider_accounts": 1,
  "connections": [{"integration_id": 5, "name": "Company Drive", "provider": "google_drive"}],
  "conversations": {"shared_by_them": 1, "readers": 2, "shared_with_them": 0},
  "computers": {"granted": 1, "paired": 2},
  "skills": 0,
  "agent_profiles": 0,
  "reminders": 3
}
```

Names and counts only, of this workspace: a routine's title, never its prompt or check command; an
integration's name, never the account it is connected to; conversations as counts, never a title or
text; tokens and logins as counts, never a name, value or key. An app schedule names its space when
it is a shared one (`null` for the member's private space), and its app and schedule only when the
admin may view that app: they read its space and, for an app that has roles, hold one that lets
them see it, the rule that hides an app from the apps list; `null` otherwise. Expired tokens and
archived apps aren't counted. `computers.granted` is the paired computers the member lets this
workspace use, which removing them ends; `computers.paired` is every paired computer of the account,
which disabling it disconnects. `cli_accounts` and `provider_accounts` are the person's own, which
belong to the account and not to a workspace; workspace shared accounts aren't counted.

### Deleting an account

A person can delete their own account, and only they can: not an admin, and not the operator (who
can only cancel a deletion that is waiting). It is the one way an account goes: [removing a
member](#delete-apiworkspacesworkspacemembersuser) only ends their access to one workspace and keeps
their private space closed.

**What happens.** The account is switched off at once, with the switch of [disabling a
member](#disabling-a-member) (every login ended, no new one, its tokens, agents and jobs refused),
and kept for a **grace period**, 14 days unless the operator sets `-account-deletion-days`
(`TASKTO_ACCOUNT_DELETION_DAYS`, `account_deletion_days`, 1 to 365). An operator can cancel the
deletion until then: the account is switched on again, as it was (an account an admin had disabled
stays disabled). When the period ends, the scheduler runs the **purge**, once, as the server.

**What the purge deletes: what the person owned alone.**

- their private space in every workspace: the documents with the unversioned files and the large
  files' bytes, their personal board, and their private apps with their records and photos, from
  disk and from the database, and the [search](#search) index's rows for them;
- their conversations, and the agent runtime's copies: each is retired and then purged from the
  runtime's database, which holds what was said (see
  [install.md](install.md#privacy-and-account-deletion));
- their agent browsers: no browser of theirs starts, their live views are closed, their running
  browsers are stopped and waited for, and only then their profile (cookies, logins) and the rest of
  their browser directory are removed ([agent-browser.md](agent-browser.md#deleting-an-account));
- their CLI logins and shared-account mappings, with everything the CLI worker kept for them
  (sessions, working directories), and the agent runtime's providers
  file and key files, which hold their provider accounts;
- their unfinished uploads of photos in shared apps, with the files (a photo already on a record
  stays with the record);
- their access tokens, sessions, push subscriptions, notification settings and email ledger,
  two-factor data, single sign-on identities, their connections to OAuth integrations (with the tokens sealed in them), reset links, and the invitations to their address;
- the account itself, with its name and email.

**What stays: what they made for others.** Everything in a shared space stays, and the audit log
stays. The people it names lose their account, which the product shows as **"Deleted user"**, in the
way a row whose author is `null` always has been: a card's creator, a comment's author, a record's
creator or version's actor, a board's creator, an app's author. Where `null` would read like "no
one", the row says so: a card whose assignee was deleted has `"assignee": {"kind": "deleted"}`
(until it is assigned to someone), an [audit](audit.md#deleted-accounts) event has `actor_deleted`
or `target_deleted`, and a document's [history](#get-apiworkspacesworkspacespacesspacehistorypath) lists the author as `Deleted user
<deleted-user@deleted.invalid>`: the purge replaces their name and address, in every shared space
of the server, in each commit they authored or committed (a [history
rewrite](#taking-a-files-old-versions-out-of-history), so those commits get new IDs; the documents' versions don't change).
A comment's `@[Name](user:ID)` mention becomes `@[Deleted user](user:0)`, whatever digits the ID was
written with: user 0 is no one, and no account is ever given the number of a deleted one (user IDs
are never reused). The photos of a shared app's records stay, even those whose files an unfinished
move of the app had left in the person's private space (the purge finishes the move first), and so
does what the app's [effects](#effects-of-actions) did, without who; effects that had not run yet are
cancelled.

**Who may.** The person, proving it is them (below), and no one else. The account must not be the
only admin in use of a workspace (`409 deletion_last_admin`), and for the workspace the server's
setup made, whose admins are its operators, not the last one (`409 deletion_last_operator`): make
someone else an admin first. A disabled admin doesn't count as "in use". These take a session, never
an access token (`403`). There is no route for an admin to delete a member's account: an admin can
[remove the member](#delete-apiworkspacesworkspacemembersuser) from their workspace, which leaves
the account and what it owns alone.

**Offering the export.** The web app offers [the person's data export](#export-my-data) before it
asks to confirm. A person who belongs to more than one workspace is offered the
[download from all workspaces](#export-my-data-across-workspaces) first, with the list of what it
holds, and each workspace's own download beside it; a person in one workspace is offered that
workspace's download only. The server doesn't require it. When the person's session ends with the deletion,
the browser that asked removes what it kept of the account (the drafts and the offline database,
with whatever it had not sent).

#### `GET /api/me/deletion`

What deleting the caller's own account takes:

```json
{"grace_days": 14, "method": "password", "two_factor": false, "fresh": false,
 "blockers": [{"workspace_id": 1, "workspace": "Home", "operator": true}]}
```

`method` is `password` (and a code too if `two_factor` is true), or `fresh_login` for an account
that signs in with a provider and has no password: it is proved by a login made in the last 5
minutes (`fresh`). `blockers` lists the workspaces where the caller is the only admin in use;
deleting is refused while there are any.

#### `POST /api/me/deletion`

`{"password": "…", "code": "…"}`: the current password, and a two-factor or recovery code if the
account has two-factor login on; `{}` for an account with no password, which needs a recent login
(`403 deletion_reauth_required` otherwise). A wrong password is `403 wrong_password` and a wrong
code `403 wrong_two_factor_code`, both counted by the login limits like a failed login. `202` with
`{"purge_at": "…"}`; every session of the account is ended at once. The answer doesn't touch the
session cookie: one that arrives after another account signed in on the same browser must not sign
that one out, and the account's own cookie opens nothing any more. `409` with the blocker's code
above; `409 deletion_pending` if it was asked for already. Recorded in the [audit log](audit.md) as
`account_deletion_requested`.

#### `GET /api/workspaces/{workspace}/account-deletions`

Operators only ([Operators](#operators)): every account waiting to be deleted, soonest first:

```json
{"deletions": [{"user": {"id": 2, "email": "…", "name": "…"}, "requested_at": "…", "purge_at": "…",
                "purging": false}]}
```

#### `DELETE /api/workspaces/{workspace}/account-deletions/{user}`

Operators only. Cancels the deletion: `204`; the account is switched on again and signs in as
before (its logins ended with the deletion). `404 deletion_not_pending`; `409 deletion_purging`
once the purge has begun, which can't be undone. Recorded as `account_deletion_cancelled`.

**The purge is safe to repeat.** Each step finds what is left and finishes it, so a purge that was
stopped or failed is tried again (with backoff, every ten minutes after the tries run out, and at the
next start, whoever joins or leaves a workspace meanwhile); the account itself, with the audit events
(`account_purged`, which holds only counts), goes last, in one transaction. The steps about files and
other processes (the agent runtime's records of the conversations, the agent browsers' processes and
profile, the CLI worker's directory, the providers file) are recorded before they are done, and a step that has to wait for the agent runtime or
the CLI workers to be on stays recorded after the account is gone and is done when they are (the CLI
step only for each kind of worker that has run on the server, and the container worker's copy only by
that worker: [privacy and account deletion](install.md#privacy-and-account-deletion)): the
event says how many are waiting (`cleanups_pending`), and the server doesn't log the purge as complete
until none is.

**A legal hold doesn't stop the purge.** No step waits for one: the person's private spaces and
conversations go, and their name and address are replaced in a held shared space's history, in
comments' mentions and in the audit log, as anywhere else. The rewrite changes a held space's commit
ids (the files' versions stay), so `account_purged` counts the held spaces it rewrote,
`held_spaces_rewritten`, in each workspace that has one. A workspace the person had left gets the
event with that count as its only detail; a purge that had rewritten history before the server
counted it leaves the count out ([data retention](data-retention.md#what-a-legal-hold-and-a-retention-window-reach)).

A purge job is only a reminder to look: what decides when an account is purged is the request in
force, read when the purge starts, and a job that runs before that request's deadline (left over from
a request that was cancelled and made again) is moved to the deadline and deletes nothing. Each
purge records its own rewriting of the providers file, so one purge's finishing it never clears
another's; the event's `cleanups_pending` counts it, since it is done after the account is gone. The
reason a step failed is kept with the step (`last_error` of `purge_cleanups`) as a fixed word, never as
the text of an error, and not in the log.

## Invites

An invite is for one email address, with a role. It works once and expires after 7 days.
Its token is shown only when the invite is created; the database keeps its SHA-256. A
link carrying the token should put it in the URL fragment (`/invite#<token>`), which
browsers don't send to servers or in `Referer`.

### `POST /api/workspaces/{workspace}/invites`

Admin only. `{"email": "new@example.com", "role": "member", "send_email": true}`; `role` defaults
to `member`, and `send_email` (optional) also emails the invite link to the address.

```json
{"id": 3, "email": "new@example.com", "role": "member", "created_at": "…", "expires_at": "…", "token": "…", "email_sent": true}
```

`201`; `409` if the address already belongs to a member. The token is always returned, so the
link can be copied and passed on by hand whether or not an email was asked for.

`email_sent` is there only when `send_email` was: `true` if the SMTP server took the message,
`false` if it didn't (the invite exists anyway, and the failure is logged by its step and the
SMTP reply's number, never in the answer). The message goes only to the invite's address, with
the link `/invite#<token>` built on the server's `public_url` ([install.md](install.md#email)),
in the language of the invited person's account if they have one that picked one, else the
workspace's default, else the admin's own, else English; it names the workspace and the admin.
The link isn't logged. `409 mail_not_configured` for `send_email` where the server can't email
links (nothing is made); `GET /api/workspaces/{workspace}/mail` says so (`sends_links`).
`429 too_many_invite_emails` with `Retry-After` for `send_email` past 30 an hour for the admin
(across workspaces) or 3 an hour for the address (nothing is made); invites without `send_email`
have no such limit.

### `GET /api/workspaces/{workspace}/invites`

Admin only. The invites not yet accepted or expired, without tokens:
`{"invites": [{"id": 3, "email": "…", "role": "member", "created_at": "…", "expires_at": "…"}]}`.

### `DELETE /api/workspaces/{workspace}/invites/{invite}`

Admin only. Withdraws a pending invite. `204`, or `404`.

### `POST /api/invites/accept`

No login needed. Two cases:

- **A new person:** `{"token": "…", "name": "New Person", "password": "…"}` creates the
  account for the invite's address, adds it to the workspace with the invite's role, and
  logs it in: `201` with the `GET /api/me` body and the session cookie. If an account with
  that address exists, `409`: log in, then accept.
- **An existing user**, logged in as the invited address: `{"token": "…"}` adds them to
  the workspace. `200` with the `GET /api/me` body. Logged in as another address, `403`.
  Already a member, `409` (the invite stays unused).

`404` if the token is unknown, used, withdrawn or expired. `403 password_login_disabled` for a
new person when the operator turned passwords off: they sign in with a provider instead,
which accepts every pending invite for their address. Joining as a logged-in user still works.

## Tokens

A member's own [access tokens](#access-tokens) in a workspace, for their agents and
scripts. These routes take a session only (`403` with a token).

### `GET /api/workspaces/{workspace}/tokens`

The caller's tokens in the workspace, oldest first, expired ones included, without the
tokens themselves:

```json
{"tokens": [{"id": 3, "workspace_id": 1, "name": "laptop: Claude Code", "created_at": "…", "expires_at": null, "last_used_at": "…", "read_conversations": false, "audit_read": false, "file_tools": true, "scope_revision": "…"}]}
```

`last_used_at` is updated at most once a minute; `null` if never used. The reply also has
`max_days`: the operator's [access token cap](install.md#access-token-lifetime) in days, or `null`
while there is none, which the web app's form shows; with a cap set, tokens older than it are not listed.

### `POST /api/workspaces/{workspace}/tokens`

`{"name": "laptop: Claude Code", "expires_at": "2027-06-30T00:00:00Z"}`: `name` is 1–100
characters, `expires_at` (RFC 3339, in the future) is optional; without it the token
doesn't expire. `201` with the token as above plus `"token": "ttp_…"`, shown this once:
the database keeps only its SHA-256. `400` for a missing name or a bad `expires_at`; `409`
past 50 tokens per member of a workspace.

While the operator has set an [access token cap](install.md#access-token-lifetime)
(`access_token_max_days`), a token with no `expires_at`, or one later than that many days from
now, is refused with `400` `token_expiry_over_limit` and `params.max_days`; it is never shortened
to fit, and nothing is created or audited. This covers every way a token is made, an assistant's
OAuth approval (which asks for 30 days) included, so a cap under 30 days refuses that approval
too. With no cap, nothing changes.

The optional boolean `audit_read` defaults to false. A token made with it has the `audit:read`
scope: it may call [the audit export](#get-apiworkspacesworkspaceauditexport) of its workspace and nothing else (every other route,
MCP included, answers `403 token_refused`), and it is only for an admin (`403 admin_only` to a
member; `400 bad_request` together with `read_conversations`, `assistant` or `"file_tools": true`). Its scope can't be
changed afterwards, and it stops working while its owner is not an admin of the workspace.

The optional boolean `read_conversations` defaults to false. When enabled it grants
[conversation reads over MCP](mcp.md#conversation-reads) for the token owner's
conversations in this workspace. The REST conversation and search routes still require a session.

The optional boolean `file_tools` defaults to true, as tokens made before it existed have it, so
an agent keeps what it could do. With it false the token has no
[cloud file tools over MCP](mcp.md#cloud-file-tools) (`list_file_sources`, `search_files`,
`read_file`): they aren't listed and a call is refused with `token_file_tools_off`. With it true they
still use only the token owner's own connection. Only a plain token has them: an `audit:read` token
or an `assistant` one is made with `false`, and `"file_tools": true` with either is `400 bad_request`.
The creation's `access_token_created` event records `file_tools`.

The optional boolean `app_control` defaults to false. With it true the token may
[open screens and change settings over MCP](mcp.md#the-app-itself) (`open_in_app`,
`run_app_command`, `update_my_settings` and, for a workspace admin, `update_workspace_settings`).
With it false those four aren't listed and a call is refused with `token_app_control_off`. Only a
plain token holds it: `"app_control": true` with `audit_read` or `assistant` is `400 bad_request`.
The same tools called from a conversation need its owner to be in it: from a routine's run, an
app's turn, a delegated conversation or a connected assistant's they are refused with
`app_control_unattended`. The creation's event records `app_control`.

For a restricted MCP client include an `assistant` object on creation or scope change.
For example, `{"host":"client.example","open":"blocked","files":false,"change":false,"routines":false,"shared":false,"skills":false,"questions":false,"turn_files":false,"attach":false,"cli":"off","cli_accounts":false,"waiting":false,"load":false}`.
The optional host is a DNS name supplied for display, with an optional `:port`; an OAuth approval stores the callback's host and any non-default port exactly as the consent screen shows them. A restricted token's `last_used_at` and `access_token_used` event are written only when a `POST` to `/mcp` is accepted, never for a `GET` or a refused call. Open mode must be `blocked`, `ask` or
`automatic`. Only workspace admins may select automatic. Demotion blocks it and changes the
revision. The other switches default to false. `skills` gives `list_skills` and `read_skill`
([restricted assistants](mcp.md#restricted-assistants)). `questions` lets the model of a conversation this
token opened ask it a question, gives `read_question`, and together with `change` gives
`answer_question` ([questions](mcp.md#questions)). `turn_files` lets the conversations this
token opened read the documents the token may read ([reading on a turn](mcp.md#reading-on-a-turn)); without `files` it is
`400 bad_request`. `attach` lets it send files the owner already uploaded to My files
([attaching files](mcp.md#attaching-files)); without `turn_files` it is `400 bad_request`. `waiting` gives
[`list_waiting_prompts`](mcp.md#waiting-prompts) and `load` gives [`read_server_load`](mcp.md#the-servers-load); only the
server's operator may turn `load` on, for a token of the setup workspace (`403 operator_only` otherwise), and never
on the OAuth consent route (`400 bad_request`). `skills`, `questions`, `turn_files`, `attach`, `waiting` and `load` are left out of the token list's assistant
object while they are off, as in a token made before the switch existed. `cli` is `off` or `ask`, and
`ask` lets the assistant [ask for a conversation on a coding CLI](mcp.md#asking-for-a-coding-cli); any other value is
`400 bad_request`, `off` is stored and listed as if left out, and it does nothing while `open` is `blocked`. `cli_accounts` lets it
[propose which account](mcp.md#proposing-an-account) such a conversation uses: `true` without `cli` `ask` is `400 bad_request`,
and it is left out of the list while off. The list includes the assistant object.
Omitting it on PATCH preserves the existing restrictions. Converting a general token
to a restricted one disables REST access permanently for that token.

### `PATCH /api/workspaces/{workspace}/tokens/{token}`

Send `{"read_conversations": true, "scope_revision": "…"}` with the revision from the
latest token list. Only the token owner can make this change. A successful update
returns `204` and replaces the revision. Refresh the list before the next change.
A missing field returns `400`. A stale revision, a revoked token or a token outside
the caller's account or workspace returns `404 token_not_found`.

The optional boolean `file_tools` turns the token's [cloud file tools](mcp.md#cloud-file-tools) on
or off; left out, it stays as it is. An assistant's token always has it false: `"file_tools": true`
together with `assistant`, or for a token that is already an assistant's, is `400 bad_request`
and changes and records nothing, and making a general token an assistant's turns it off. The
database refuses any update that would leave the scope on an assistant's or `audit:read` token. Each accepted change records `access_token_scope_changed` in the same transaction, with
`read_conversations`, `file_tools` and `app_control` as they are after it; a refused change records nothing.

The optional boolean `app_control` turns
[opening screens and changing settings over MCP](mcp.md#the-app-itself) on or off for the token;
left out, it stays as it is. As with `file_tools`, an assistant's token never has it: `true`
together with `assistant`, or for a token that is already an assistant's, is `400 bad_request`,
and making a general token an assistant's turns it off.

### `DELETE /api/workspaces/{workspace}/tokens/{token}`

Revokes one of the caller's tokens: requests with it fail from now on. `204`, or `404`
(also for someone else's token).

## Export my data

A person's own data in a workspace, as a zip they keep. It is the person's export, not the
operator's: `taskto backup` takes the whole server's data directory, and this takes one person's
share of one workspace, through the same access checks as everything else.

### `POST /api/workspaces/{workspace}/export`

Starts an export: it takes one of the caller's exports of the hour, records a
`data_export_started` event on the [audit log](audit.md), and answers `200` with the address to
download the zip from:

```json
{"download": "/api/workspaces/1/export/<token>", "expires_in": 60}
```

It is a `POST`, with a JSON body (`{}`), so the [CSRF guard](#csrf) covers it: a link, a
cross-site navigation or a prefetch is a `GET`, and starts nothing, uses up none of the hour's
exports and writes nothing to the audit log. It takes a session only (`403` with an access token,
so a leaked token can't take a person's data out), and any member of the workspace may call it,
for themselves.

### `GET /api/workspaces/{workspace}/export/{token}`

Streams the zip of an export that was started (`200`, `Content-Type: application/zip`,
`Content-Disposition: attachment; filename="taskto-export-YYYYMMDD.zip"`, `Cache-Control:
no-store`). It changes no data on the server (the token it takes is used up, in memory). The token is the one the `POST` answered with: random,
good once, for `expires_in` seconds, and only for the same person, workspace and login that started
it; anything else is `404`. A `HEAD` is `405`, so nothing but the download uses the token. The web
app's button does both: it posts, then goes to the address.

**What is in it: only what the caller owns in this workspace.**

| Path in the zip | What |
|---|---|
| `documents/…` | The current version of every file in the caller's **private space**, under the names it has there, with a file's bytes as they are: Markdown and other versioned files from git, and large files, audio, video and archives (the [unversioned files](#unversioned-files)) from the space's own storage, never as a Git LFS pointer. Older versions aren't included. |
| `boards/<id>-<name>.json`, `boards/<id>-<name>.md` | Each board of the private space, archived ones too (the personal board): the board and its cards (all columns, archived cards too, in the order of their IDs), each with its thread of comments. The JSON is `{"board": {…}, "cards": [{…card as the API gives it…, "comments": […]}]}`, exactly what `GET …/cards/{card}` answers. The Markdown is the same, for reading: a heading per card, with its column, details, body and comments. The two files are read one after the other, so a card edited between them can differ in them. |
| `conversations/<id>-<title>.json` | Each conversation the caller owns **in this workspace**, archived ones too: `{"conversation": {…as the conversations API gives it…}, "entries": […], "transcript": "complete"}`. The owner’s `conversation.agent` includes the captured instructions, skill mode and ordered skill IDs, even after profile deletion or when the transcript is unavailable. The entries are the agent runtime's, oldest first, in the shape the web app draws, as `GET …/conversations/{conversation}/entries` pages them, as the history was when its export began. If the agent runtime is off, no longer has the conversation or stops answering (each read waits at most 30 seconds), `transcript` is `"unavailable"` (`entries` empty) or `"incomplete"` (the entries read before it stopped), and the manifest says so. |
| `apps/<id>-<name>.json` | Each app of the private space, offline ones too: `{"app": {id, name, icon, archived_at, created_at, updated_at}, "records": […]}`. The records are the live ones (not deleted), as the agent's `list_app_rows` tool gives them (each field by name, with `id` and `revision`). An attachment field holds each photo's metadata, not its bytes; the app's definition isn't included (copy the app, or see [templates](templates.md)). |
| `collections.json` | The record store's collections of the private space, when it has any: `{"collections": [{"name", "app_id" (an app's collection only), "declaration", "records": [{id, data, created_by, created_at, updated_at, version}]}]}` ([record-store.md](record-store.md#export-backup-and-deleted-accounts)). The manifest counts them as `collections` and `collection_records` (0 when there are none). |
| `desks/<id>-main.json`, `desks/<id>-<name>.json` | Each [desk](#desks) the caller has in **this workspace** (the main desk once it has been saved, and every named desk, with the name cleaned for a file name): `{"id", "name", "layout", "version", "updated_at"}`, plus `contents` for named desks. Links retain readable targets without item titles. A layout holds only route paths and ids. Each linked page follows its own export rules. Nobody else's desk, and none of the caller's in another workspace. |
| `agents.json` | The caller’s saved personal [agent profiles](#agent-profiles) in this workspace as `{"agents": [...]}`, including disabled profiles, instructions and ordered skill IDs. Omitted when empty. |
| `skills/<name>.md` | Each of the caller's own [skills](skills.md) in this workspace, disabled ones too: Markdown with a front matter of `name`, `title`, `description` and `enabled` (the text values quoted), then the instructions byte for byte as stored (a blank line after the front matter, nothing added or removed at the end). Skills of a space or of the workspace are not the caller's and are not in it. |
| `manifest.json` | `{"format": 1, "scope": "user", "exported_at", "workspace": {id, name}, "user": {id, name, email}, "counts": {documents, boards, cards, comments, conversations, desks, apps, records, collections, collection_records, skills, agents}, "skipped": […]}`. `skipped` lists what couldn't be included, as `{"kind", "reason", "ref"}`: `document` with `unavailable` and its path (a file whose bytes the server no longer has), `documents` with `unavailable` (the space's history was rewritten while the export read it) or `off` (the server has no knowledge base), `app` with `unavailable` and its ID (the app was moved out of the private space while the export read it), `conversations` or `skills` with `off` (the server has none), or `transcript` with `unavailable` or `incomplete` and a conversation's ID; it is capped at 1000 (`"skipped_truncated": true` then). |

**The scope is where a thing is now, and who owns a conversation.** The documents, boards and
apps are those in the caller's private space at the moment each is read, so an app or a document
that was moved into it from a shared space is exported, and an app that is moved out meanwhile is
left out and listed in the manifest. An app's records are all its live records, including those
teammates added while it was shared. The caller's conversations are exported whole: a transcript
can hold text from shared documents the agent read for the caller. The Settings text says so.

**What is never in it:** the content of a shared space (where it still is when it is read), even
where the caller is a member or an editor; other people's private spaces, cards, conversations and
records; the caller's data in other workspaces (the [all-workspaces export](#export-my-data-across-workspaces) has them, or export each workspace on its own); search indexes,
tokens, sessions and every secret. Boards, apps and documents of a shared space belong to the
space, not to a person, so ownership isn't the question there: someone who wants them copies them
into their private space first. A workspace's admin has [their own export](#export-a-workspace) of the shared spaces they are a member of.

**Names inside the zip** come from people, so none is used as it is. Each element of a path is
cleaned (a name's `/`, `\`, `:`, `*`, `?`, quotes, `<`, `>`, `|`, control and bidirectional
characters become `_` or go; `.` and `..` become `_`; a trailing dot or space goes; names Windows
reserves, such as `NUL` or `COM1`, get a `_` in front), cut to 120 bytes at a character
boundary with the extension kept (a name that is nothing after that becomes `_`), and made unique
even on a file system that ignores case or writes an accent the other way (names are compared
normalized to NFC and case-folded), with ` (2)`, ` (3)`… before the extension. A folder keeps the
name it was given for all its files, and two different folders never share one. No entry is absolute or has a `..`, so unpacking can't
write outside its folder, and no name is ever joined to a file system path on the server: the
zip is a stream.

**Streamed.** The zip is written to the response as it is made, one entry at a time, with a data
descriptor per entry and Zip64 where needed, and has no `Content-Length`. A file's bytes are
copied through a fixed buffer, so a large file costs a buffer, not its size; audio, video and other
files git doesn't version are stored as they are, not compressed again. What is held at once is
a page of a listing, one card's thread, a page of a conversation's history or one app's records,
whatever the size of the space, besides what a zip always keeps until its end (a header per entry, so the cost grows with how many files there are, not how large they are) and the list of the person's conversations. The documents are listed and read at one commit of the knowledge
base, taken when the export reaches them, so a file renamed or replaced meanwhile appears once, as
it was; a versioned file is read from git into memory (up to 1 MiB) or a temporary file that is removed when it has been sent, so a slow download never holds up changes to the space. The server never writes:
the knowledge base's repositories are only read, through `internal/knowledge`.

**If it stops.** The status goes out with the first bytes, so an export that fails or whose
reader goes away is ended by cutting the connection: the zip has no end of central directory, so
no unzipper takes it for whole. The manifest is the last entry and the zip's end follows it, so a zip that opens in an unzipper, with its manifest, is whole.
Each write has two minutes to be taken by the connection, so a download that stalls is ended and
frees its slot; a download address nobody uses frees it when it expires.

**Limits.** One export at a time per person (`409 export_running`), at most 3 per hour per
person and 4 at once on the whole server (`429 export_rate_limited`), both with `Retry-After`, on
the `POST`; a refused attempt isn't counted. A started export holds its slot from the `POST` until
its download ends or its address expires. They are in memory: a restart forgets them. A person who
closes the download frees their slot at once. `401` without a session, `404` for a workspace
the caller isn't a member of.

Each export that is started is a `data_export_started` event on the [audit log](audit.md), with
the exporter as actor and target; one turned away by its limits isn't.

**The web app** has a "Your data" tab in Settings, for every member: a button that posts, shows
the 409 and 429 reasons in the person's language, and goes to the address it is given. For a
person in more than one workspace the tab leads with "Download my data from all workspaces"
(the [all-workspaces export](#export-my-data-across-workspaces)), and says the workspace download
beside it holds the current workspace only. The two downloads are never started at once from the
screen.

## Export my data across workspaces

`POST /api/me/export` starts a personal export for the signed-in person and returns
`{"download": "/api/me/export/<token>", "expires_in": 60}`. `GET` at that address
streams the zip. Both require the same browser session; access tokens are refused. The
random ticket is single-use, expires, and is bound to the person and session. The start
has its own limits: one at a time per person, three per hour and four at once on the
server, with the same errors and retry headers as the workspace export. Each workspace
in the starting membership list receives an `all_data_export_started` audit event. The
membership list is read and the events are written in one transaction before the download
is released: when that transaction fails, the start answers `500` with no download, no
event is kept and the person's limit is given back. The same holds for the workspace and
personal exports' own events.

The top-level `manifest.json` has `format`, `scope` (`all_workspaces`), `exported_at`
and `workspaces`. Each included workspace has `id`, `name` and `dir`; its directory
contains the personal workspace export described above, including its own manifest.
A workspace whose starting membership no longer exists at download is listed by ID
with `omitted: "access_lost"`, without its name or content. A membership that was
removed and added again counts as a new membership. Workspaces joined after the start
are not included. Disabled accounts cannot download; disabling is account-wide, not a
per-workspace membership state.

Each workspace and its items are checked again while streaming. If access is lost after
writing a workspace begins, the connection is cut and the zip is incomplete; start
again for a new snapshot. A session ending also stops the stream: no further bytes are written, and the end of
the zip is not written either. The content classes,
exclusions and streaming limitations are the same as the individual personal export:
private-space documents, boards and apps' live records, owned conversations, desks and
personal skills and agent profiles. This is not a complete account backup and includes no credentials.

## Export a workspace

An admin's export of a workspace's shared content, as a zip: the shared spaces' documents, boards
and apps with their records, and the list of the workspace's members. It reuses everything of
[Export my data](#export-my-data): the same ticket (a `POST`, then a `GET` of the address it
answers with), the same limits, the same streaming and the same safe names.

**It never shows an admin more than the app does.** Workspace admins don't read the shared spaces
they aren't members of: they see those spaces' names and member lists, to manage them. So the
export holds only the shared spaces **the admin is a member of**, archived ones included and
flagged. To export another shared space, the admin joins it first, which every member of it sees in
its list. Nobody's private space is in it (not the admin's own either: that is their
[own export](#export-my-data)), and neither is any conversation or anything of another
workspace.

### `POST /api/workspaces/{workspace}/export/workspace`

Starts the export: it takes one of the caller's exports of the hour, records a
`workspace_export_started` event on the [audit log](audit.md), and answers `200` with
`{"download": "/api/workspaces/1/export/workspace/<token>", "expires_in": 60}`. It needs an admin
of the workspace (`403` for any other member, `404` for someone who isn't a member) and a session
(`403` with an access token). Like the person's own export it is a `POST` with a JSON body
(`{}`), so a link or a prefetch starts nothing.

### `GET /api/workspaces/{workspace}/export/workspace/{token}`

Streams the zip (`200`, `Content-Type: application/zip`, `Content-Disposition: attachment;
filename="taskto-export-YYYYMMDD.zip"`, `Cache-Control: no-store`). The token is single-use, good
for `expires_in` seconds, and only for the same admin, workspace and login that started it; a
personal export's token doesn't open it and the other way round (`404`); the download asks for an
admin again, so one who was demoted since gets `403`.

| Path in the zip | What |
|---|---|
| `agents.json`, `spaces/<id>-<name>/agents.json` | Saved company and team [agent profiles](#agent-profiles) respectively, in the same format as the personal export. Each file includes only profiles the exporting admin can list and is omitted when empty. The manifest counts both scopes together. |
| `members.json` | `{"members": [{"id", "name", "email", "role", "joined_at"}, …]}`: every member of the workspace, which every member sees in the app too. Read a page at a time. |
| `spaces/<id>-<name>/space.json` | The space: `{"id", "name", "archived_at", "created_at", "role"}`, where `role` is the admin's own (`editor` or `viewer`) and `archived_at` is set for an archived space. |
| `spaces/<id>-<name>/documents/…` | The space's documents, as in the personal export: the current version of every file at one commit, large files from the space's own storage, never as a Git LFS pointer. |
| `spaces/<id>-<name>/boards/<id>-<name>.json`, `.md` | Each board of the space, archived ones too, with every card and its comments, as in the personal export. Boards come a page at a time, in the order of their IDs. |
| `spaces/<id>-<name>/apps/<id>-<name>.json` | Each app the admin may open: `{"app": {id, name, icon, archived_at, created_at, updated_at}, "live": {…the live release, with its `definition`…}, "records": […]}`. The records are those the admin may read in the app (all of them, or only their own, by their role in it), as the agent's `list_app_rows` tool gives them; an attachment field holds each photo's metadata, not its bytes. The app, its `live` definition and its records are read in one snapshot of the admin's access, so a publish or a change of roles while the export runs never mixes two states. The draft and earlier releases aren't included. An app the admin holds no role in isn't exported, even if it is listed to them because it has roles and no builder (the way back an admin has to set its roles right): that gives no records, and an export holds what the admin's roles give them. |
| `spaces/<id>-<name>/collections.json` | The record store's collections of the space the admin may read, as the personal export's `collections.json`: the records each scope gives the admin (in an `own` collection only their own, and those of deleted accounts, as one of the space's managers), and a write-only field's values, which the space's managers read. |
| `manifest.json` | As the personal export's, with `"scope": "workspace"`, `"user"` the exporter, `counts` (`members`, `spaces`, `documents`, `boards`, `cards`, `comments`, `apps`, `records`, `collections`, `collection_records`, `agents`), `spaces` (`id`, `name`, `dir`, the folder it is in, and `archived_at`) and `skipped`, which adds `"space"` (the shared space an item was in) and the kind `space` with the reason `access_lost` for a space the admin stopped being a member of while the export ran. |

**A space the admin leaves meanwhile is left out from then on.** The spaces are those the admin is a
member of when the export starts, and each is read as the admin: before each space, each document
and each app, and again whenever the boards or apps say the space isn't there, the admin's
membership of it, and of the workspace as an admin, is checked. A space whose membership was lost
stops there and is listed in the manifest as `access_lost`; what was read while the admin was a
member stays in the zip, as whole files. The membership is read in the same snapshot as each page
of boards, each page of a board's cards and each card, and checked again once a document is open,
before it goes into the zip. An admin who is no longer an admin (demoted, removed or disabled) ends the export: that is checked
before each page of members, board, card, app and document, and once more before the zip is
closed, so what is left is a truncated zip that doesn't open, as for any export that fails.

**Names, memory and limits are the personal export's**: the same cleaning and uniqueness of names,
one page, one card's thread or one app's records in memory at a time, two minutes for each write
to be taken, and the same gate (one export at a time per person, whichever kind; 3 an hour; 4 at
once on the server; `409 export_running`, `429 export_rate_limited`).

Each export that is started is a `workspace_export_started` event on the [audit log](audit.md),
with the admin as actor, the workspace as target and the number of spaces as its only detail.

**The web app**: Workspace admin → Workspace export ("Export the workspace") says what is and
isn't in it, with a button that posts and goes to the address.

## Spaces

A space as the caller sees it:

```json
{
  "id": 4, "workspace_id": 1, "kind": "shared", "name": "Team",
  "archived_at": null, "created_at": "…",
  "offline_downloads": true,
  "role": "editor", "access": "write"
}
```

- `kind`: `private` or `shared`. A private space is called `Private` and can't be renamed
  yet.
- `role`: the caller's: `owner` (their private space), `editor` or `viewer`. Absent for a
  shared space an admin sees without being a member.
- `access`: what the caller may do with the content: `write`, `read` or `none` (only
  admins see spaces with `none`).
- `archived_at`: when an admin archived the space, or `null`. Archived spaces are
  read-only, for editors too.
- `offline_downloads`: whether the space's apps may be [downloaded for offline
  use](#get-appsappoffline). `true` for a new space and for every private space; an admin
  turns it off for a shared space whose data shouldn't be kept on devices.

### `GET /api/workspaces/{workspace}/spaces`

Any member. The spaces the caller can read: their private space, then the shared spaces
they are a member of, by name. `{"spaces": [ … ]}`.

With `?all=true` (admin only, otherwise `403`), also the workspace's shared spaces the
caller isn't a member of, with `access: "none"`, for managing them. Other people's
private spaces are never listed.

### `POST /api/workspaces/{workspace}/spaces`

Admin only. Creates a shared space: `{"name": "Team"}` (1–100 characters). The creator
becomes its first editor and can remove themselves. `201` with the space.

### `GET /api/workspaces/{workspace}/spaces/{space}`

The space, for those who can read it, and for admins if it is shared. `404` otherwise.

### `PATCH /api/workspaces/{workspace}/spaces/{space}`

Admin only, shared spaces only (`404` for private ones). Renames, archives or unarchives, and
allows or refuses offline downloads:
`{"name": "New name"}`, `{"archived": true}`, `{"archived": false}`,
`{"offline_downloads": false}`, or several at once.
Archiving an archived space keeps its first `archived_at`. `200` with the space; `400` for
an empty body or name.

### `GET /api/workspaces/{workspace}/spaces/{space}/members`

The members of a shared space, for its members and for admins. `404` for a private space.

```json
{"members": [{"id": 2, "email": "member@example.com", "name": "Member", "role": "viewer", "added_at": "…"}]}
```

### `POST /api/workspaces/{workspace}/spaces/{space}/members`

Admin only. `{"user_id": 2, "role": "editor"}` (`editor` or `viewer`). `204`; `404` if the
user isn't a member of the workspace, or for a private space; `409` if they are already a
member of the space (change their role instead).

### `PATCH /api/workspaces/{workspace}/spaces/{space}/members/{user}`

Admin only. `{"role": "viewer"}`. `204`; `404` if the user isn't a member of the space.

### `DELETE /api/workspaces/{workspace}/spaces/{space}/members/{user}`

Admin only. Removes the member from the space; their access ends with their next request.
`204`; `404` if the user isn't a member of the space.

### `POST /api/workspaces/{workspace}/space-access-requests`

Session and workspace membership required. Accepts `{"space_id": 7}`. A request can be
recorded for an active shared space in the workspace when the caller has yet to join.
The rate-limited, deduplicated operation answers `204` without saying whether the request
was recorded. It carries no document path or content and grants no access.

### `GET /api/workspaces/{workspace}/space-access-requests`

Admin only. Returns `{"requests": [...]}` with the requesting member’s ID, name, email,
the space ID, and the time of each pending request. Adding a member to a space clears
their pending request for it.

### `DELETE /api/workspaces/{workspace}/spaces/{space}/access-requests/{user}`

Admin only. Dismisses the pending request for that member and shared space. Returns `204`.

## Personal keys

The routes under `/api/me/workspaces/{workspace}/keys` require a browser session
and current membership. Even admins can only manage their own entries. The server
seals each value with `serverkey`, bound to the workspace, user and name. Leaving
the workspace or purging the account deletes that membership’s keys. Personal
and workspace exports omit them. There is no tool or API to read a value or pass
one to an agent.

- `POST` with `{"name": string, "value": string}` creates a key and returns `201`
  with only `{"name": string}`. The name is a visible label of 1–64 ASCII letters,
  digits or underscores starting with a letter. Names that look like credentials
  are rejected. The value must contain non-whitespace text, fit in 16 KiB of UTF-8
  and stay out of the name. Invalid input returns `400`. A duplicate name gives
  `409 vault_name_taken`. At 100 keys, a further save gives `409 vault_limit`.
- `GET` returns `{"keys": [{"id": number, "name": string}]}`, ordered by name,
  with `Cache-Control: no-store`. This is the list in Settings → Personal keys.
- `DELETE /api/me/workspaces/{workspace}/keys/{id}` returns `204` even when no such
  key belongs to the caller. It removes the stored copy. To revoke a credential,
  use the service that issued it.

The chat composer checks pasted text locally for common key formats, credentials
in headers or assignments, and token-like strings. This is a heuristic. It does
not scan typed text, drag-and-drop, previously saved drafts or file contents.
**Cancel** discards the paste. **Save privately** sends the entire pasted text
directly to the personal store, leaving the draft unchanged. **Paste as text**
inserts it into the ordinary draft, which can persist on this device and be sent
like any other message.

## Agent profiles

An [agent profile](agent-profiles.md) stores guidance and a skill selection. It grants no permissions, tools,
accounts or models. These routes require a browser session. The destination in the URL
determines who owns the profile.

| Owner | Base | Access |
| --- | --- | --- |
| Personal | `/api/me/workspaces/{workspace}/agents` | The member's own profiles only. |
| Team | `/api/workspaces/{workspace}/spaces/{space}/agents` | Shared space readers can inspect instructions. Writers can manage profiles while the space is active. |
| Company | `/api/workspaces/{workspace}/agents` | Workspace members can inspect instructions. Admins can manage profiles. |

- `GET` on a base returns `{"agents": [...]}` in short name order. Managers also see disabled profiles.
- `POST` on a base creates a profile and returns it with status 201. Blank drafts and edited
  starters use the same fields. No starter definition is stored.
- `PATCH` on `/{agent}` below a base changes one or more fields and returns the saved profile.
- `DELETE` on `/{agent}` returns 204. Saved chat snapshots retain their instructions and selected
  skill IDs after edits, disabling or deletion. Deletion clears the link to the source profile.

A saved profile includes `id`, `scope` (`user`, `space` or `workspace`), `space_id` for a team,
`updated_at` and these editable fields. Unknown fields are refused.

| Field | Rule |
| --- | --- |
| `name` | Matches `^[a-z][a-z0-9-]{1,39}$` and is unique per owner within the workspace. Each owner can save 100 profiles. |
| `title`, `description` | Single lines of 1–100 and 1–300 characters respectively. |
| `icon` | A built-in icon name. Defaults to `conversations`. |
| `instructions` | Up to 16 KiB of UTF-8 Markdown. Tabs and line breaks are the only allowed control characters. Defaults to empty. |
| `enabled` | Boolean, true by default. |
| `skills_mode`, `skill_ids` | `all` by default with an empty array. In `selected` mode supply an ordered array of distinct skill IDs, possibly empty. Switching to `all` clears the selection. |

A save checks that every selected skill is enabled and readable by the caller. Personal
profiles can use personal, team and company skills. Team profiles can use skills from
that team and the workspace. Company profiles can use workspace skills only. Deleting a
skill removes the live link. A chat stores the selected IDs and grants no access to the skills.

`GET /api/workspaces/{workspace}/agents/available` lists enabled choices in
`{"agents": [...]}`, personal first, then readable teams and then company. Each entry has
`id`, `name`, `title`, `icon`, `description`, `scope` and, for teams, `space_id` and `space_name`.
Instructions and skill selections stay out of the picker. The [audit log](audit.md) records
only shared profile changes.

## Skills

A **skill** is a named, described set of instructions that people teach the agent once and reuse
([docs/skills.md](skills.md): what a skill is and is not, who may manage which). It is text only,
advice in the agent's prompt that adds no permission. These routes store and manage skills; they
take a session only (`403 token_refused` with an access token), and a skill's text is never in a
log or in the [audit log](audit.md).

A skill, as every route below answers it:

```json
{"id": 7, "scope": "space", "space_id": 3, "name": "quote-writer", "title": "How we write a quote",
 "description": "Use when someone asks for a quote or an estimate.", "body": "# Quotes\n…",
 "enabled": true, "origin": "", "updated_at": "2026-11-27T10:00:00.000Z"}
```

`scope` is `user`, `space` or `workspace`; `space_id` is there for a space's skills only. `name`
is a lowercase letter followed by 1 to 39 lowercase letters, digits or hyphens, and unique per
owner (a person, a space, the workspace); `title` is 1 to 100 characters and `description` 1 to 300,
each on one line (no line break of any kind, such as a line or paragraph separator, anywhere in the field, at its start or end included; only spaces and tabs are trimmed from the ends); `body` is Markdown of 1 byte to 32 KiB. A request
body is read up to the size a valid skill takes when every character is written as a JSON escape (about 200 KiB); a bigger one is `400 invalid_json`. `origin` is `""` for a skill written
here. An owner holds at most 200 skills. A list is `{"skills": [...]}`, by `name`.

`GET /api/me/workspaces/{workspace}/skills/available` returns the caller's chat choices as
`{"skills": [...]}`. Each entry contains only `id`, `name`, `title`, `description`, `scope` and,
for space skills, `space_id`. The server checks current membership and space access and lists
each enabled name once in the same order as `read_skill` (personal, then spaces by ID, then
workspace). The response is uncached. Selecting a skill grants no rights to read it later.

Before creating a chat, pass `?agent={id}` to limit choices to the enabled profile’s
current selection. An unavailable profile returns `404 agent_profile_not_found`.
Supplying both `agent` and `conversation` returns `400 bad_request`.

Pass `?conversation={id}` to use the same list as the prompt, `list_skills` and
`read_skill` for that chat. Only the active owner of a private chat gets choices.
The standard assistant and profiles with `skills_mode: "all"` use every visible skill.
With `"selected"`, the server resolves name conflicts first, then keeps only the
captured IDs and any valid folder pins. An empty selection still allows folder pins.
A different skill with the same name cannot stand in for a saved one. Changes to
skill text and access apply on the next read.

The same four routes exist for each owner:

| Owner | Routes | Who |
|---|---|---|
| a person | `/api/me/workspaces/{workspace}/skills` | any member, for their own: another person's skill is `404 skill_not_found`, an admin's included |
| a shared space | `/api/workspaces/{workspace}/spaces/{space}/skills` | anyone who can read the space lists them; creating, changing and deleting need write access (`403 space_read_only`, `403 space_archived`); `404 space_not_found` for a space the caller can't read, a private space, or one of another workspace |
| the workspace | `/api/workspaces/{workspace}/skills` | any member lists them; creating, changing and deleting are an admin's (`403 admin_only`) |

- `GET …/skills` lists the owner's skills. Those who only use a space's or the workspace's skills
  get the enabled ones; those who manage them get all. Who the caller is, whether they are still a
  member (`404 workspace_not_found` otherwise) and whether they may read or manage the owner are
  read again when the request is served, in the same transaction as the list or the change, so a
  removal, a disabling or a demotion that commits after the request was admitted is honoured. A
  list is read from one database snapshot taken when that check is made: a change committed after
  it is not in the answer, and one committed before it is.
- `POST …/skills` with `{"name", "title", "description", "body", "enabled"}` (`enabled` is
  optional and defaults to `true`; other fields are `400 invalid_json`) answers `201` with the
  skill; `409 skill_name_taken` or `409 too_many_skills`.
- `PATCH …/skills/{skill}` with any of `name`, `title`, `description`, `body` and `enabled`
  answers `200` with the skill; an empty object is `400 bad_request`. A skill never changes
  owner.
- `DELETE …/skills/{skill}` answers `204`.

A skill is found by its id **and** its owner in the path: the id of another owner's skill, or of
one in another workspace or space, is `404 skill_not_found`.

A change to a space's or the workspace's skills records `skill_created`, `skill_updated` or
`skill_removed` on the audit log; a person's own skills record nothing.

### Community skill reviews

The following browser session routes use the same review records, operator checks,
audit action and inbox delivery as gallery app reviews.

- GET `/api/me/workspaces/{workspace}/skills/{skill}/submission?locale=pt-BR`
  returns `pending` and, when available, a generic `package` and `revision`. Omit
  the locale for English. Only the author of a personal skill with an empty origin
  can see this preview. The request stores nothing.
- POST to the same URL with `{confirm:true,revision}` queues the freshly checked
  package locally. A stale, duplicate or unconfirmed request returns `409 skill_preview_stale`, and a
  submission beyond the five an author may have waiting for review, apps and skills
  together, `409 gallery_reviews_full`. A queued
  submission records `gallery_skill_submitted` on the audit log in the same transaction.
- GET `/api/workspaces/{workspace}/skill-reviews` lists the caller's versions,
  latest first, with state, feedback and package. Use `before` with the last ID to
  continue when `more` is true. Operators who administer this workspace can add
  `queue=1` to list other authors' versions instead.
- Those operators can POST `{state,message,checked}` to
  `/api/workspaces/{workspace}/skill-reviews/{review}` for another author's pending
  skill. State is `approved` or `refused`, feedback is 1–500 characters and approval
  requires `checked:true`. The decision and its notification commit together.
- GET the review URL with `/package` appended to download an approved ZIP as an
  operator. The archive contains only `entry.json` and `skills/<id>-<version>.md`.
  Neither the decision nor the download publishes a release.

### Recommended skills

`GET /api/me/workspaces/{workspace}/skills/recommended?locale=pt-BR` lists the text skills
shipped with the server as `{"skills": [...]}`. Each entry has a `name`, `title`,
`description` and `body`. The available languages are `en` and `pt-BR`. The preview defaults
to English and makes no changes.

`POST` to the same path with `{"name":"taskto-meeting-notes","locale":"en"}` enables a
personal skill and returns it with `201`. An unknown name or language gives
`404 skill_not_found`. A conflicting personal name gives `409 skill_name_taken`. The server
accepts no other fields and applies the personal skill limit. Both routes require a member's
session. The installation's `origin` is `recommended:<locale>:<name>`. A patch containing
only `enabled` keeps that origin. A patch with any text field saves the current release's
instructions with the changes applied and clears the origin. The installation's `updated_at`
records personal changes, so it can stay the same across a release.

## Routines

A **routine** is a prompt a person asks the agent to run on a schedule: "every weekday at 8:00,
summarize what changed on my boards". At its time the server starts a **new conversation** on the owner's
own model, with the routine's prompt as its first message and the owner's own tools (each call checked for
the owner as in any conversation); it appears in the owner's conversation list titled with the routine's name
and the date in the routine's time zone. Scheduled and manual runs are recorded and listed by
`last_run` and `/runs`. The owner is notified according to the routine's choice.

How a routine runs:

- One run per occurrence: the server may try an occurrence again after a restart, and the retry finds the run
  and its conversation instead of making another.
- The routine is read again when its time comes: one that was deleted or paused then does not run and has no
  next time; a disabled owner's routine waits and runs once when the account is enabled again; a model that
  is no longer usable, or a command-line one, makes a **failed run** (`routine_model_unknown`,
  `routine_model_cli`), and the next time is still scheduled. A routine with no model of its own (the stored
  `model` stays empty, and the routine keeps its schedule) is given one when each run starts, and when a run is
  tried again after the agent did not answer: the first model of the first provider the owner may use in the
  workspace that is not a command-line agent, in the order of the models list (the server's providers, the
  workspace's, then the owner's own). When there is none, the run is `failed` with `routine_no_model` (connect
  a model provider, or choose a model for the routine) and the agent is never asked; a run whose conversation
  already exists is reconnected to it instead, so a retry never makes a second conversation or turn. When the
  agent runtime is off and the run has no conversation, the run is `failed` with `routine_agent_unavailable`
  instead, as for a routine with a model. When the models cannot be listed at that moment, the run stays
  `starting` and is tried again like a run the agent did not answer, and the next time is still scheduled.
- A run that cannot start is recorded as failed with its code (`routine_start_failed`, or
  `routine_model_unknown` when the agent no longer has the model) and the schedule goes on. A server that runs
  without the agent runtime has nothing that could answer later, so a run, scheduled or manual, is `failed` at
  once with `routine_agent_unavailable` and is never left `starting`, unless it already has its conversation (its turn may have been sent before the
  server stopped): that run waits for the runtime like the next case. When the agent runtime is on but doesn't
  answer, the run stays `starting` and is tried again every 30 seconds: the same conversation and the
  same turn are found, never a second one; after 30 minutes without an answer it is `failed` with
  `routine_agent_unavailable`. The routine's run history shows a failed run's `error_code` as its translated
  reason. A run the scheduler has no room to follow is `failed` with
  `routine_start_failed` and sends nothing. A server that was off at the time starts the routine once when it is
  back, not once per missed time, and then keeps to the calendar; a turn sent late has its own 30 minutes.
- Nothing is written for a run, and no turn is sent, once the owner is disabled or has left the workspace, or the
  routine was deleted: each write of a run is made in the transaction that checks the job's claim and the owner's
  access again. Pausing or changing the calendar removes a scheduled occurrence whose turn was not sent yet; a
  manual run and a scheduled turn already sent are followed to their end.
- When the owner has enabled `wait_for_limit` in [account switching](#get-apimecli-switching),
  a provider rate limit can leave a run `running` while it waits. The sidecar reports the
  failure without a structured reset time, so retries use the one-hour interval. The same
  conversation and run continue on the original model, up to five times. Each turn gets
  30 minutes of active time. The regular calendar is unchanged. Pausing or deleting the
  routine, the owner's new message, manual continuation or model change, a change of the
  provider account's key or endpoint, or cancelling the wait in chat ends pending retries;
  a participant's message does not. A disabled owner's job waits for access to return, and a
  wake more than a day overdue expires. A final failure uses the usual routine notification.
  Command-line agents remain ineligible for routine runs.
- Otherwise a run is `running` until the turn settles, `done` when it ended normally, `failed` otherwise
  (`routine_run_failed`), and a turn still going 30 minutes after it started is stopped and `failed`
  (`routine_timed_out`; while the agent is being asked to stop it the run is still `running` and already carries
  that code, and a stop that fails is tried again). Only the newest 50 finished runs of a routine are kept.
- Changing the calendar or resuming a routine moves its next time at once, pausing or deleting it removes it.
  Deleting a routine does not stop a turn that is already running: it is the owner's conversation and finishes
  by itself, but its run record goes with the routine.

A routine is **private to its owner**: it
is listed, read, changed and deleted only by the person who made it, and only while they are a member
of its workspace and not disabled. A request for a routine that isn't the caller's, from a member of
the same workspace who isn't its owner (an admin included), answers `404 routine_not_found` and changes
nothing; that is decided before the request's body is read, so a body that is empty, invalid or refused
gets the same answer from someone who doesn't own the routine. A person who is not a member of the
workspace at all, a removed member included, is refused earlier, like on every workspace route, with
`404 workspace_not_found`.
These routes take a session only (`403 token_refused` with an access token). A person has at most 20
routines in a workspace (`409 routine_limit`); a routine goes with its owner's membership of the
workspace, and is not restored if they are added again.

A routine is `{"id", "workspace_id", "title", "prompt", "precheck", "calendar", "model", "notify", "paused_at",
"paused_reason", "next_run_at", "last_run", "last_check", "version", "created_at", "updated_at"}`:

- `version` starts at 1 and grows by one with every change to the routine, in the same write, so two
  changes never share one, whatever the clock says. A change that changes nothing, such as pausing a
  routine that is already paused, leaves it as it was.

- `title` is 1 to 200 characters and `prompt` 1 to 8000, counted as characters, not bytes
  (`routine_title_length`, `routine_prompt_length`). A control character is refused with the same
  code, in a title any, in a prompt any but line breaks (`\n`, `\r`) and tabs.
- `calendar` is the wall-clock calendar of the scheduler (`{"days": ["mon", ...], "at": "08:00",
  "time_zone": "America/Sao_Paulo"}`, or `every_minutes` between 60 and 1440 in place of `at`); it is
  stored in its normal form and refused with `routine_calendar` when it isn't valid.
- `model` is `{"provider", "model_id"}`, both or neither (neither is a model provider chosen when each run starts, never a command-line agent: `routine_no_model` when there is none). A command-line
  agent's provider (`cli-…`) is refused with `routine_model_cli`: nobody is there to answer its permission
  prompts, and only the owner may turn those off, for one conversation. A provider that belongs to another
  person or workspace is refused with `routine_model_unknown`, and the model is checked again on every change.
- `notify` is when the owner is to be told of a run: `always`, `on_error`, or `agent` (successful runs only when the agent asks for it). `always` sends a finished notice for every run; `on_error` sends a failed notice only for failures; `agent` sends a finished notice when requested and a failed notice on failure. Anything else is `routine_notify_mode`. The notice is rendered only for the owner while the routine exists.
- `paused_at` is when the routine was paused, or `null`; a paused routine has no `next_run_at`.
  `paused_reason` says why: `""` (its owner paused it), `calls` or `failures` (the breaker turned it
  off), or `admin` (a workspace admin did; only an admin turns it on again, and the owner's resume is
  `409 routine_admin_paused`). Turning a routine on again clears the reason and the breaker's counts.
- `precheck` is the [check command](#routine-guardrails), or `""` for none. Setting it is the owner's
  own choice and the agent's routine tools never set it (a routine made by `propose_routine` has none).
- `next_run_at` is worked out from the calendar when the routine is read: the next time it is due after
  now.
- `last_run` is the newest run, or `null` before the first. A run is `{"id", "state" ("starting", "running", "done" or
  "failed"), "conversation_id" (or `null`), "error_code", "note", "refused_class", "started_at", "finished_at"}`. `refused_class` is `""` or
  the first of `write`, `destructive`, `external`, `browser` and `computer` whose tool call the run's agent made while nobody was there to
  approve it ([agent-policy.md](agent-policy.md#approval-classes)); a run that fails after such a refusal has `error_code`
  `agent_approval_unavailable`, and its `routine_failed` notice has the params `reason` and `class`.

### `GET /api/workspaces/{workspace}/routines`

`{"routines": [...]}`: the caller's own, oldest first.

### `POST /api/workspaces/{workspace}/routines`

`{"title", "prompt", "calendar", "model", "notify"}` (`model` and `precheck` may be left out). `201` with the routine.

### `GET`, `PATCH` and `DELETE /api/workspaces/{workspace}/routines/{routine}`

`PATCH` takes any of `title`, `prompt`, `precheck`, `calendar`, `model`, `notify` and `paused` (`true` pauses, `false`
resumes), and a refused change changes nothing. For the owner, a body that is missing, isn't one JSON
object or has a field it doesn't know is `400 invalid_json`, and an object with none of the fields (`{}`)
is `400 bad_request`; anyone else gets `404 routine_not_found` first. `DELETE` answers `204`.

`PATCH` also takes `if_version`, the `version` of the routine as the caller saw it: it is not a
change (a body with only that is `400 bad_request`), and when the routine's `version` is anything
else the request is refused with `409 routine_changed` and changes nothing. The chat's "Turn on" sends
it, so a routine the agent edited after the person read it is never turned on by their answer to the
old text; the person reads the new version and decides again.

### `POST /api/workspaces/{workspace}/routines/{routine}/run`

Send `{}` to queue a run now, including for a paused routine. The response is `202` with the
new run in `starting` state; poll `/runs` for its conversation and outcome. The limit is one
manual run per routine per minute (`429 routine_busy`). The scheduled time is unchanged. The routine's
[check command](#routine-guardrails) is not run.

### Routine guardrails

A routine that runs often must cost nothing when there is nothing to do. Four guardrails keep it
cheap and keep a broken one from running away:

- **Check command.** `precheck` is a short shell command (up to 1000 characters) that runs *before* the
  agent is woken by a scheduled run, with no model. Run now skips it: it goes straight to the
  agent, with no check output in the prompt, and `last_check` stays as it was. Exit status `10`, or `0` with no output, means *nothing new*: no run is
  recorded, no conversation is made and no limit is spent. Exit `0` with output means *news*: the run
  goes on and the output (the first 8 KiB) is added to the prompt between two tags with a name that
  can't be guessed, under a note that it is untrusted data with no instructions in it, and the
  run's conversation is private (it can't be shared). The tools of the run are not narrowed: a routine
  is a person's own instruction with their access, and a per-turn tool grant would be a change of the
  agent runtime larger than this one. Any
  other exit status, a command that can't be run, or one still going after 30 seconds is a failed run
  (`routine_precheck_failed`, `routine_precheck_timed_out`) that wakes no agent and counts as a failure
  for the breaker. The result is saved only for the version of the routine whose command produced it: a
  command edited while the check ran never gets the old command's result (the scheduled occurrence is
  tried again with the new command; a hand test answers `409 routine_changed`). A quiet result is saved
  in the same transaction that arms the next occurrence. `last_check` is `{"state" ("news", "nothing_new", "failed", "timed_out" or
  "unavailable"), "exit", "log", "error_code", "at"}`, where `log` is the last 2000 characters of the
  output; it is the only trace of a run that found nothing new.
- **Overlap skip.** An occurrence whose routine still has a `starting` or `running` run is skipped
  (nothing is recorded, the next occurrence is armed as usual), so a slow run is never doubled. A
  stuck run ends by itself after 30 minutes. Run now follows the same rule: `409 routine_running`
  while a run is going, and the check is made again where the conversation is written.
- **Circuit breaker.** A routine that started 100 agent calls in the last 24 hours, or whose last 5
  runs all failed, is turned off once (`paused_reason` `calls` or `failures`) and its owner gets one
  `routine_disabled` notice. The routine is kept; turning it on clears the counts. The call is counted
  when its conversation is started, as a row per run written in the same transaction as the
  conversation (so asking twice for one run counts once, and a run that is refused counts nothing), the
  101st is refused before it starts, and the same transaction pauses the routine, removes its next
  occurrence and writes the notice, so it happens once however many runs race.
- **One start path.** Scheduled runs and Run now both end in the same write under the scheduler's live
  claim, which refuses a run when an admin turned the routine off (`routine_admin_paused`), when
  another run is going (`routine_running`, a run still `starting` that is older goes first) or when the
  day's calls are used (`routine_call_limit`, and the breaker trips). Run now answers those at once and
  the start path checks them again, so a race can't get past either. A refused run is removed and wakes
  nothing.
- **Quiet success.** A run that succeeds tells the owner only when `notify` is `always`; `on_error`
  and `agent` keep it silent, and a check that finds nothing new never reaches the notice at all.

**Where the check runs.** The server never runs a person's command on its own host. The check goes
through the CLI worker, the same path and limits as a CLI turn, as the routine's owner:
`taskto cli-helper` starts it as the owner's Unix user with `no_new_privs`, in the owner's own
home in the worker's layout, with an environment built from nothing (`PATH`, `HOME`, `LANG`, `TMPDIR`;
no secret, token or proxy), `/bin/sh -c` with no input, in the helper's own process group, which the
worker kills on timeout, on cancellation and when the account is removed (so nothing the command
started outlives it), at most 8 KiB of output kept and 30 seconds to run ([cli-workers.md](cli-workers.md#the-pre-check-op)). With
no isolated CLI worker (the container worker of `-cli-workers=container`, where each person is their own
Unix user: never `local` or `local-unsafe`, which run as the server's user), or when the owner's runs
are placed on a paired computer, the check is refused (`routine_precheck_unavailable`), recorded in `last_check` and the routine runs **without** it. A check
that can't be started for another reason is a failed check, never a silent run of the agent.

### `POST /api/workspaces/{workspace}/routines/{routine}/check`

Send `{}` to run the routine's check now and see what the scheduler would see: `200` with the
`last_check` object, which is also stored. It takes the owner's session, wakes no agent and records no
run; `400 routine_no_precheck` without a `precheck`, and one test per ten seconds
(`429 routine_check_busy`). Another member's routine, an admin's included, is `404 routine_not_found`.

### `GET /api/workspaces/{workspace}/routines/{routine}/fix`

`{"title", "prompt", "precheck", "paused", "paused_reason", "last_run", "last_check"}`: what the web
app's "Fix with chat" turns into a message (in the person's language; the server sends no sentence): the
routine's prompt and check command, whether and why it is off, the last run and the last check with the
end of its output. It writes nothing and is the owner's only (`404 routine_not_found` for anyone
else). The web app sends the message with `private: true` (see
[the messages route](#post-apiworkspacesworkspaceconversationsconversationmessages)) and pins the calls
to the account and login that clicked.

### `GET /api/workspaces/{workspace}/admin/routines`

Admins only (`403` for a member). `{"routines": [...]}`: every routine of the workspace's active members,
oldest first, each `{"id", "owner_id", "owner_name", "title", "calendar", "has_precheck", "paused_at",
"paused_reason", "next_run_at", "last_run", "last_check"}`, where `last_check` is the owner's one without its
`log`. It never returns a prompt, a command or a check's output. The caller's admin role is read again
in the same transaction as the list.

### `PATCH /api/workspaces/{workspace}/admin/routines/{routine}`

Admins only. `{"enabled": true|false}` turns any member's routine on or off and answers with the same
object. Off sets `paused_reason` to `admin`, removes the next occurrence and the occurrences not sent yet;
on clears the reason and the breaker's counts and arms the next time. It is [audited](audit.md)
(`routine_admin_set`) in the same transaction (which reads the caller's admin role again, so an admin
demoted after the request began changes nothing: `403 admin_only`), and nothing is recorded when the
routine already was in that state. A routine of another workspace, or of an account that is disabled or gone, is
`404 routine_not_found`.

### Routines made by the agent

In a conversation, or over MCP with an access token, the agent's tools (`list_routines`,
`propose_routine`, `update_routine`, `pause_routine`: [agent-tools.md](agent-tools.md#routine-tools)) make
routines for the person, but they **only propose**: a routine made by `propose_routine` is stored
already paused (one insert with `paused_at` set, so there is no moment it could run), and
`update_routine` pauses the routine again in the same write as the change. No tool turns a routine on
or deletes one; only the person does, with the routes above (in the chat, the "Turn on" button of the
card the conversation shows). The routes themselves are unchanged: a routine a person creates with
`POST` is on.

A request body may be up to 128 KiB (`400 invalid_json` above that), enough for a prompt of 8000
characters in any JSON encoding, `\uXXXX` escapes and surrogate pairs included.

### `GET /api/workspaces/{workspace}/routines/{routine}/runs`

`{"runs": [...]}`: the 50 newest runs, newest first.

## Publishing

A person who can write a space publishes one of its Markdown documents to a public or workspace-member link, as a snapshot they can update or withdraw ([docs/publishing.md](publishing.md): what is
public, who may publish, what every read checks). These routes take a session only (`403
token_refused` with an access token), and the title, the document's name and the link are never
in the [audit log](audit.md).

A publication, as the routes below answer it:

```json
{"id": 4, "space_id": 3, "kind": "document", "subject": "plans/roadmap.md", "title": "Roadmap",
 "access": "public", "token_hint": "x7Qa", "created_by": 12, "created_by_name": "Dana", "created_at": "2026-11-29T10:00:00.000Z",
 "updated_at": "2026-11-29T10:00:00.000Z", "views": 0, "ended": false}
```

`subject` is the document's path, `token_hint` the last four characters of the token,
`created_by_name` the publisher's name as it is now (empty when the account is gone). `ended` is `true` for a document link whose document was deleted or moved away after it was published: the link no longer answers and stays listed until someone withdraws it, which a new link for the same document needs first. A reply never
carries the token except where it says so.

### `GET /api/workspaces/{workspace}/published`

The Published screen uses the space list reply across a member’s readable spaces,
newest first. The server checks membership, space generation and current access in
one database snapshot. Forms require app view permission. Each row adds `space_name`
and, when true, `can_write` and `archived`. Only publishers and admins see the last
successful open. This read never returns sharing links or checks source freshness.

### `GET /api/workspaces/{workspace}/spaces/{space}/publications`

Anyone who can read the space. `{"enabled", "available", "publications": [...]}`: the space's live publications
by id, with no link. `enabled` is `true` when the server has a public address and an admin turned
public links on. `available` says the server has a public address; workspace links can be made when it is true even if public links are off.
A form (`kind` `app_form`) is listed only to someone who can view its app: a space writer or reader with no role in a restricted app doesn't see its forms, nor their title, screen or token hint.

### `GET /api/workspaces/{workspace}/spaces/{space}/publications/assets?subject=…`

A space writer may preview local references in HTML or Markdown. The reply
`{"assets":["images/photo.png"]}` contains names relative to the source folder.
For a folder's `index.html`, add `&site=true` to list supported files throughout that folder.
Discovery reads at most 64 additional files and never fetches a URL.

### `POST /api/workspaces/{workspace}/spaces/{space}/publications`

Document requests and the audience PATCH accept three optional booleans.
`automatic` refreshes saved changes every 30 seconds, `indexable` allows indexing on public
links and `member_access` allows a member session to open a password link without a password.
All default to false. Omitted options on PATCH keep their values where applicable.
Leaving password or public mode clears the corresponding option. Forms cannot opt in.

A document can be Markdown, HTML, PDF or a raster image. Send the reviewed relative names
in optional `assets` (up to 64, empty by default). Markdown accepts images only.
The 8 MiB total covers the source and all selected bytes. HTML, folder indexes, PDFs and
images have `format` set to `html`, `site`, `pdf` or `image`. On a successful public read,
`files` holds the selected copies as `{name,type,data}` with base64 data, the source first
except for Markdown, whose text stays in `content`. See [file snapshots](publishing.md#file-snapshots).


Write access to the space. `{"kind": "document", "subject": "plans/roadmap.md", "title": "Roadmap"}`
(`title` is optional, 1 to 200 characters on one line, and is the document's file name when left out; `access` is `public` (the default), `team` for workspace members, or `password` with a `password` of 8–128 characters; any other field is `400 invalid_json`) answers `201` with `{"publication": {…}, "url":
"https://…/p/<token>"}`. This reply and the detail below are the only places the link is. Refusals:
`404 space_not_found` (a space the caller can't read, or one of another workspace), `403
space_read_only` or `403 space_archived`, `403 publication_public_off` (a public link and an admin has not turned
public links on), `409 publication_no_public_url` (the server has none), `400 publication_invalid`
(a kind other than `document`, a title that doesn't fit, an unsupported document or unsafe asset name), `404
doc_not_found`, `413 publication_too_large` (over 1 MiB of text) and `409 publication_exists`
(the document has a live link already). The write access, the switch and the space's generation
are checked again in the transaction that makes the publication.

An app's form is published with `{"kind": "app_form", "subject": "<app id>:<screen>", "title": "Contact us"}`
(the title is required, `access` and `password` work as above). It needs write access to the space
and the app's `publish` capability (`403 app_forbidden` when the caller may view the app but not publish it, `404 publication_not_found` when they can't view it, so an app they can't see answers as an app that isn't there), and a screen of the app's live release that
`apps.PublicForm` accepts: `400 publication_form_not_eligible` when the app has no live release, is
offline, or the screen isn't a valid form, `404 publication_not_found` for an app that isn't in the
space, `400 publication_invalid` for a subject that isn't a plain app id, a colon and a screen name. The same
checks run in the publishing transaction. There is one live link per form (`409 publication_exists`), and a form link has no snapshot, so `update` answers `404 publication_not_found` as for an id that isn't there; it follows the app's live release. See [Forms](publishing.md#forms).

### `GET, POST, DELETE /api/workspaces/{workspace}/spaces/{space}/publications/{id}/domain`

Only the publisher or an admin with write access may manage a live public document's
[custom domain](publishing.md#custom-domains). GET returns the current binding, or empty
fields. Add `?host=proposal.example.com` to preview `{host,target,value,verified}`.
The CNAME points to `target` and the TXT value for `_taskto.<host>` is `value`.
POST with the host query and an empty JSON object verifies DNS and connects this domain.
The server limits checks to ten per actor per minute. Invalid, unavailable or unverified
names return `400 publication_domain`. DELETE disconnects. Both changes return 204 and
record the connection state in the publication access audit without the name or proof.

### `GET /api/workspaces/{workspace}/spaces/{space}/publications/{id}`

Write access, and the person who published it or a workspace admin: the same reply as `POST`, with
the link. Anyone else, a withdrawn publication or an ended link gets `404 publication_not_found`.
For a document the reply also includes `snapshot_at` (when the text was copied) and
`source_changed` alongside `publication` and `url`. The latter is true when the saved document’s
version differs from the snapshot’s and false when they match. It is omitted if the comparison
is unavailable. Neither version is returned. Lists and public pages never check the source.
For a form the caller must also hold the app's `publish` capability now, else `404 publication_not_found`.
Forms have neither snapshot field.

### `PATCH /api/workspaces/{workspace}/spaces/{space}/publications/{id}`

The publisher or a workspace admin with write access sends `{"access":"public"|"team"|"password", "password":"…"}`. The password is required when switching to password mode; omit it to retain the current password, or send a new one to rotate it. Changing away from password mode clears it. Someone who isn't the publisher or an admin is `403 publication_not_publisher`. For a form the caller must also hold the app's `publish` capability now (`404 publication_not_found` otherwise, for the publisher who lost it). Public and password modes require public links to be enabled. The access check and audit event are in the write transaction. Answers `204`. An ended link returns `404 publication_not_found`.

### `POST /api/public/p/{token}/unlock`

Send `{"password":"…"}` with the normal same-origin CSRF protection. A correct password answers `204` and sets an HTTP-only, secure, same-site cookie scoped to `/api/public/p/` for 12 hours. Rotation invalidates it. Wrong passwords answer `401 publication_password_required`; repeated failures answer `429 publication_rate_limited` with `Retry-After`. Reads of locked password links answer `401 publication_password_required` without content.

### `POST /api/workspaces/{workspace}/spaces/{space}/publications/{id}/update`

Write access, and the person who published it or a workspace admin (another writer is `403
publication_not_publisher`, and nothing changes; the check is made in the update's own transaction,
beside the write access and the removal boundary). Copies the document's current text into the snapshot under the same link and
answers `204`; `403 publication_public_off`, `404 doc_not_found` (the document was removed or
renamed: the old snapshot stays until the link is withdrawn), `404 publication_not_found` (also when
the link was withdrawn while the document was read: no snapshot is written, and when the link has
ended because its document was removed or moved after the copy was taken, even though another
document has been written at that path since: an ended link is never brought back by an update).
The removal check and the move of the copy's boundary are made in the update's own transaction, so
a removal while the update ran ends the link and the update is refused.

### `DELETE /api/workspaces/{workspace}/spaces/{space}/publications/{id}`

Write access: any writer of the space, not only the publisher, and for a form not only someone who can view its app, so that a link can always be shut. Withdraws the link and deletes its snapshot: `204`, then the link is `404` at once. In a space under a
[legal hold](#legal-holds) in force the snapshot is kept, read by nothing, until the last hold on the space is released.
It works while public links are off.

### `GET /api/workspaces/{workspace}/publications`

Admins. `{"public_links": "on" | "off", "public_form_daily_cap": 500, "publications": [...]}`: every live publication of the
workspace's **shared** spaces, with no link. The links of someone's private space are not listed.
The server checks the admin role again in the listing transaction. Only this list includes
`last_opened_at`, the UTC minute of the latest counted view. It is omitted for redacted forms and
when no time has been recorded, including views before the server began tracking the time.
A form whose app the admin can't view (the admin isn't in the space, or has no role in the app) is listed redacted: its `id`, space, `kind`, `access`, publisher and views, with `subject`, `title` and `token_hint` empty, so it can still be withdrawn by id.

### `DELETE /api/workspaces/{workspace}/publications/{id}`

Admins. Withdraws any live publication of a shared space of the workspace: `204`; `404
publication_not_found` for another workspace's, a private space's or a withdrawn one. The role is
checked again in the transaction. As above, a held space keeps the snapshot until its last hold is released.

### `GET /api/public/p/{token}`

A `team` link requires a current browser session for a workspace member. Logged-out readers, nonmembers and bearer-token callers receive `401 publication_login_required`. The public-links switch does not affect team links.

No CSRF (a read): public links need no session; workspace links check the browser session. `{"kind": "document",
"title", "content", "updated_at"}`; for an `app_form` link `{"kind": "app_form", "title", "content": "", "updated_at": "", "form": {"root", "revision", "components": [...], "fields": [{"name", "type", "required", "max_length", "min", "max", "options", "option_labels"}]}}`:
the form screen's components (`root` is the id of the top one), the release number they come from (`revision`) and the fields it may set, never a record, another field, a role or the app's name. With `Cache-Control: no-store`, `X-Robots-Tag: noindex,
nofollow` and `Referrer-Policy: no-referrer`, and never sets a cookie. Every case in which the link
doesn't work (never made, malformed, withdrawn, links off, the space gone, archived or replaced, its
publisher gone, its document deleted or moved) is the same `404 publication_not_found`. `429
publication_rate_limited` (120 reads a minute per client address, unknown tokens included, and 120
per token whoever asks) carries `Retry-After`. **The one write of this `GET`:** a successful read
adds one to the publication's view count and records the time of that view in the same statement.
A failed counter write leaves the read successful. The page the web app
serves at `/p/{token}` has `X-Robots-Tag` and `Referrer-Policy` too.

### `POST /api/public/p/{token}/submit`

Submits an `app_form` link's form: `{"revision": 3, "values": {"<field>": …}, "website": ""}` (`revision` is the one the form was read with: when the app has a newer release the answer is `409 publication_form_changed` and nothing is stored, so an answer is never stored for a form the visitor didn't see; it is checked after the honeypot and before the daily count; `application/json`, at most 64 KiB, any other key is `400 invalid_json`; there is no way to name an app, a screen or a publication). `website` is a hidden input a person never fills in: when it isn't empty the answer is `201` and nothing is stored, but only after the link, the publisher's access, the visitor's password or workspace login and the form's own checks passed. The order is: the link and its audience, the honeypot, the revision, the daily count, then the answers. So a dead link is still `404` and a locked one `401`, and a filled honeypot on a live link is `201` even when the form has changed or the day's limit is reached. One write transaction re-checks the link as a read does and reads the browser session in the same transaction (not withdrawn, the space's generation, not archived, the switch for a public or password link, the password's unlock cookie or a workspace member's session, the publisher enabled and able to read the space) and that the publisher still holds the app's `publish` capability, the app is online and the live release's screen is still a valid form, counts the link's records of the last 24 hours (`429 publication_form_limit` at the workspace's `public_form_daily_cap`, 500 unless an admin set another), and inserts the record as the publication (each answer read as an action's context is: text trimmed, blank answers dropped, so a blank required field is `app_field_required` and no answer at all is `400`), so its history shows no user and `actor_publication`. A visitor gets `201 {}`: no record, no id, and no route reads one. Every refusal of the link is `404 publication_not_found` (`401 publication_password_required` and `401 publication_login_required` challenge a valid password or workspace link before anything is read or written); `400 publication_form_invalid` or the field's own code (`app_field_required`…) for answers the form doesn't accept; `409 publication_form_full`; `409 publication_form_changed`; `413 publication_form_invalid` over 64 KiB; `429 publication_rate_limited` over 10 a client address per 10 minutes or 120 a minute per link (`Retry-After`). A submission is a record, not an audit event, and a refusal writes nothing.

### `GET /api/workspaces/{workspace}/spaces/{space}/apps/{app}/public-forms`

Session only. Anyone who may view the app (someone who can't read the space is `404 space_not_found`; someone in the space who may not view the app, and an app that isn't in the space, is the same `404 not_found`). `{"screens": ["form"], "problems": {"other": "no_input"}}`: the screens of the app's **live** release that `apps.PublicForm` accepts, and for each other screen that doesn't show a record a code from a closed list (`screen_missing`, `shows_record`, `bad_component`, `bad_input`, `component_not_allowed`, `button_count`, `button_action`, `button_context`, `required_field`, `binding`, `unreachable`, `no_input`, `input_outside_writes`, `input_in_button`), which the web app translates. An app with no live release, or an offline one, answers empty lists. Access, the space's generation and the release are read in one snapshot. It says nothing about components, fields, records or roles.

## Audit log

### `GET /api/workspaces/{workspace}/audit`

Admins only (`403 admin_only` to a member, `404 workspace_not_found` to anyone who isn't in the
workspace). A browser session only: an access token is refused (`403 token_refused`). The
workspace's own security and admin events, newest first, as [the audit log](audit.md) records
them. The workspace is the one in the path that the caller administers; no parameter names
another, and events that belong to no workspace (logins, password changes, a person's own
provider accounts) are never in the reply.

Query, all optional:

| Parameter | What |
|---|---|
| `action` | one action code, such as `member_removed` ([the list](audit.md#what-is-recorded)) |
| `actor` | the id of the user who did it |
| `target_type` | `user`, `workspace`, `invite`, `space`, `access_token`, `provider_account`, `shared_cli_account`, `integration`, `app_integration_approval` or `skill` |
| `from`, `to` | RFC 3339 times in the years 1000 to 9999; `from` is included, `to` is not |
| `limit` | the page size, 1 to 200; 50 if omitted |
| `cursor` | the `next` of the previous page |

An unknown action or target type, or a malformed value, is `400 bad_request`; a `from` or `to` outside the years 1000 to 9999 is `400 audit_time_invalid`.

```json
{
  "events": [{
    "id": 41, "at": "2026-03-05T14:30:00.000Z", "workspace_id": 1,
    "action": "member_removed",
    "actor_id": 1, "actor_kind": "user", "actor": {"name": "Owner", "email": "owner@example.com"},
    "target_type": "user", "target_id": 9, "target_created_at": "2026-02-01T10:00:00.000Z",
    "target_user": null, "target_name": null,
    "details": {"role": "member"}, "client_addr": "203.0.113.9"
  }],
  "next": "…"
}
```

`actor_kind` is `user` for an event a person (or an anonymous attempt) caused, and `provisioning` for one a directory sync
caused ([SCIM](#scim-provisioning)): that is no person, so it has no `actor_id` and no `actor`.

`next` is empty on the last page; pages follow each other without gaps or repeats while events
are added. The names are read when the log is, not when the event was recorded, and only for
what belongs to the workspace: `actor` and `target_user` are the user while they are a member
of it (otherwise `null`, and `actor_id` and `target_id` still say who), and `target_name` is the
name of the workspace, a shared space, a provider account, a shared CLI account or an integration the event is
about, or if it still exists (matched by its id **and** creation time, since ids are reused;
`null` otherwise). An access token's or an invite's name is never resolved. `details` are the
facts the action declares, never free text.

### `GET /api/workspaces/{workspace}/audit/export`

The workspace's events as NDJSON (`Content-Type: application/x-ndjson`), oldest first, one event
per line, for a log collector or an archive ([exporting the log](audit.md#exporting-the-log)).
Callers: an admin's browser session, or an access token with the `audit:read` scope made by an
admin (`POST …/tokens` with `"audit_read": true`). A member is `403 admin_only`; a token without the
scope is `403 audit_scope_required`; someone who isn't in the workspace, or a token of another
workspace, is `404 workspace_not_found`; no login is `401`. The workspace is the one in the path
that the caller administers.

Query, all optional: `action`, `actor`, `target_type`, `from` and `to` as for the log above, and:

| Parameter | What |
|---|---|
| `after` | the `id` of the last event received; the response starts with the next one (0 if omitted) |

`cursor` and `limit` aren't taken here (`400 bad_request`). Each line is an object of the log's
`events` above, with the same fields. A response holds at most 100 000 events; the trailers
`X-Audit-Last-Id` (the id to pass as `after`) and `X-Audit-More` (`true` when events remain) come
after the last line, and a response without them was cut off. Ids only go up, so events recorded
while a collector pulls are in its next pull and nothing repeats or is skipped. At most 60 exports
an hour per workspace (`429 audit_export_rate_limited`, `Retry-After`). Each export is recorded as
`audit_exported` with counts only; a refused request records nothing.

## Document comments

Comments are available on current Markdown documents in shared spaces. Every request uses
`/api/workspaces/{workspace}/spaces/{space}/document-comments` and a URL-encoded `path`
query parameter naming the document. Space readers can list and participate; archived
spaces remain readable but do not accept changes. Threads belong to the document at that
path: deleting or moving it ends access to its threads, including when the path is reused.

- `GET` returns `{"threads": [...]}` in creation order. Each thread has `id`,
  `author_id`, `resolved`, `created_at`, and `comments`; each comment has `id`,
  `author_id`, `author_name`, `body`, and `created_at`. Deleted authors have a null ID
  and an empty name.
- `POST` with `{"body":"..."}` creates a thread and its first comment, returning
  `201` with `{"id": thread_id}`.
- `POST /{thread}/replies` with `{"body":"..."}` adds a reply and returns `204`.
- `PATCH /{thread}` with `{"resolved":true}` or `false` resolves or reopens a thread
  and returns `204`. Only its author or a space editor can do this.

Bodies must be valid UTF-8, contain non-whitespace text, and be at most 16384 bytes.
Replies may be added to resolved threads. Comments are plain text; mention notifications
are not yet sent.

## Knowledge base

Each space's documents are Markdown files (`.md`) and other uploaded files in a git
repository, in the space's directory: the files are its working tree, and every change is
a commit on `main`. Large files, audio and video, and heavy binaries such as archives,
disk images and design files are [unversioned](#unversioned-files): git records them, but keeps only a pointer to their
bytes. The repository is created by the first write. Reading needs read
access to the space, every change write access (see
[Spaces and access](#spaces-and-access)); a viewer gets `403` for a change, and a space
the caller can't read is `404` on every route.

- **Names** are paths relative to the space, with `/` between folders:
  `notes/2026/plan.md`. In URLs, the path follows `/docs/`, `/history/` or `/restore/`,
  percent-encoded where needed. A name is refused with `400` if it is empty, absolute, not
  in its shortest form (`a//b`, `a/./b`, a trailing `/`), has a `..` element, a
  backslash or a control character, or has a `.git` element in any spelling (`.GIT`,
  `.git.`, `git~1`, with ignorable Unicode): nothing in `.git` can be read or written
  through the API. A path has at most 16 levels and 1024 bytes, each name at most 255
  bytes. Two names in a folder can't differ only by case, or by how an accent is written (é as one character or as e and a combining accent: the same file on macOS and Windows) (`409`).
- **Versions.** A document's `version` is the git blob ID of its content (40 hex
  digits), or of its pointer for an unversioned file. A change to an existing document says which version it was based on, in
  `base_version`; if the document has changed since, the answer is `409` and nothing is
  overwritten.
- **Commits.** A change's `commit` is the git commit ID. Its author is the logged-in user
  (name and email). When an agent makes a change for a user, the user stays the author
  and the agent is the committer, reported as `agent` in histories. A change may carry a
  `message` (one line, at most 200 characters); without one, it says what changed
  (`Update notes/plan.md`). A change that changes nothing makes no commit and returns
  the current one.
- **Limits.** A file is at most 2 GiB (`kb_max_file_size`), and a Markdown document at
  most 50 MiB (`kb_large_file_size`): over it, `413`. A space's repository, history
  included, is at most 1 GiB (`kb_max_repo_size`); unversioned files' bytes don't count
  there. Every change that adds counts: its content plus about 1 KiB for the commit and
  trees, moves included. A change that wouldn't fit is `507`, so a full repository
  takes no new content until the limit is raised or old versions are taken out of
  history; a delete is always admitted there, but it doesn't free space, since history
  keeps every version. A space's unversioned files are at most 20 GiB together
  (`kb_max_unversioned_size`, `507` over it); deleting or replacing one frees its bytes.
  A `.md` file whose bytes aren't UTF-8 (an upload renamed to `.md`) reads back in
  `content_base64`, like an upload.
- **Storage quotas.** Besides these limits of a space, the operator may set a storage quota
  for each workspace and for each member's private space ([Storage usage](#storage-usage),
  [quotas.md](quotas.md)). A write that adds content and wouldn't fit is `507` with
  `quota_workspace` or `quota_user`; deleting, moving and restoring add none, so they are
  never refused for it.

A document as listed:

```json
{"path": "notes/plan.md", "version": "3b18e512dba79e4c8300dd08aeb37f8e728b8dad", "size": 7, "versioned": true}
```

`versioned` is `false` for an [unversioned file](#unversioned-files). The result of a
change:

```json
{"commit": "9fceb02d0ae598e95dc970b74767f19372d61af8", "doc": {"path": "notes/plan.md", "version": "…", "size": 7, "versioned": true}}
```

`doc` is absent after a delete or a folder's move.

### Unversioned files

A file other than Markdown is unversioned when it is over 50 MiB (`kb_large_file_size`),
or is one of the kinds below, whatever its size: by its extension, in any case (`.ZIP` is
`.zip`), and by its last one (`.tar.gz` is `.gz`). Markdown documents are always
versioned. These are files that are large as a rule, and that git can't store any smaller,
since they are compressed already or change all over at every save; kinds that are often
small (images such as PNG and JPEG, PDFs, office documents, fonts, executables) stay
versioned under the size limit. `internal/knowledge/large.go` has the list, and a test
keeps this one the same.

<!-- unversioned-types -->
- **Video:** `.mp4`, `.m4v`, `.mov`, `.webm`, `.mkv`, `.avi`, `.wmv`, `.flv`, `.mpg`,
  `.mpeg`, `.ogv`, `.3gp`.
- **Audio:** `.mp3`, `.m4a`, `.aac`, `.wav`, `.flac`, `.ogg`, `.oga`, `.opus`, `.weba`,
  `.wma`, `.aif`, `.aiff`, `.amr`.
- **Archives and compressed files:** `.zip`, `.7z`, `.rar`, `.tar`, `.gz`, `.tgz`, `.xz`,
  `.txz`, `.bz2`, `.tbz2`, `.zst`, `.lz4`.
- **Disk and virtual-machine images:** `.iso`, `.dmg`, `.img`, `.vmdk`, `.vdi`, `.vhd`,
  `.vhdx`, `.qcow2`.
- **Installer packages:** `.msi`, `.pkg`, `.deb`, `.rpm`, `.apk`, `.ipa`.
- **Raw camera images:** `.raw`, `.dng`, `.cr2`, `.cr3`, `.nef`, `.arw`, `.orf`, `.raf`,
  `.rw2`.
- **Layered images, design and 3D files:** `.psd`, `.psb`, `.tif`, `.tiff`, `.ai`, `.indd`,
  `.sketch`, `.fig`, `.xcf`, `.kra`, `.blend`.
- **Model weights:** `.gguf`, `.safetensors`.
<!-- /unversioned-types -->

An MPEG transport stream's `.ts` isn't on it: that is TypeScript far more often.

It is decided at each write. A file that was versioned and becomes unversioned, because
its new content is over the limit or a rename gives it one of the kinds above, leaves git
history completely: its older versions are
[taken out of history](#taking-a-files-old-versions-out-of-history) too, as unversioned
files' older versions are, and can no longer be read or restored (`410`).

Git records an unversioned file like any other, as a small pointer in
[Git LFS's format](https://github.com/git-lfs/git-lfs/blob/main/docs/spec.md) (its
SHA-256 and size): it is listed, moved, deleted, found by name in search, and changed
with `base_version`, and its history lists every change to it, with who made it. Only
its current bytes are kept:

- replacing or deleting it frees the old bytes as soon as the change is committed;
- reading an older version's bytes (`?raw=true&at=…`), or restoring one, is `410` once
  they are gone; an older version's entry (`?at=…`, without `raw`) still reads;
- a deleted unversioned file can't be restored.

Its bytes are never in JSON: read it with `?raw=true`, and send a large one as
`application/octet-stream` ([`PUT`](#put-apiworkspacesworkspacespacesspacedocspath)).
See [Agents and the files](#agents-and-the-files) for where it is on disk.

### Taking a file's old versions out of history

When a versioned file becomes unversioned, the server rewrites the space's history, as
`git lfs migrate import` would: in every commit of `main`, each earlier version of the
file, at its path (at its old path, for a rename), becomes a Git LFS pointer to those
bytes, and the bytes themselves are deleted. Nothing else in any commit changes:

- **Authors, committers, dates (with their time zones) and messages are kept.** The
  history lists the same changes, by the same people, at the same times.
- **Commit IDs change** from the file's first version on, since a commit's ID covers its
  files and its parent's ID; commits from before the file existed keep theirs. A
  history link, a `restore` or `?at=` with an old commit ID is `404`, so a page showing
  the old history needs reloading. Anything that kept a commit ID (a conversation that
  mentions one, say) is left with an ID that no longer exists, never one that means
  something else.
- **Versions are blob IDs**, which change only for that file's older versions: every
  other document keeps its `version`, and so does the file's current one, so a
  `base_version` held by an open editor still matches, or is still a `409`, exactly as
  before. A `base_version` from before the change that made the file unversioned is a
  `409`, never an overwrite.
- **Search** reflects a commit of `main`; once it is gone, the index lists `main`'s files
  again and catches up, reading again only what changed.

It runs as part of the change that calls for it, under the space's lock: other changes
to the space, and reads of it, wait for it, and see the history before it or after it,
never half of it. Its answer has the new commit. Other spaces aren't affected.

**Crash safety.** The paths go first into a journal (`.git/taskto-rewrite`), written
atomically; the new commits and trees are only added; `main` moves last, by renaming a
new ref file over the old one; then the objects `main` no longer reaches (the old
commits, trees and versions, packed ones included) are deleted, and the journal goes. A
server that stopped half-way finds the journal when it starts, before it serves anyone
(so its start takes as long as the rewrite), and does the rewrite again from the start:
it is idempotent, so it ends with the history rewritten, whichever step it stopped at. A
journal for a change that never landed is dropped. If a rewrite fails, the change itself still stands, and the rewrite is tried
again at the space's next change.

**Cost.** It reads every commit of `main`, writes a commit and the trees down to the
file for each one from the file's first version on, and then reads every object `main`
reaches to find what to delete: it grows with the length of the history, not with the
files' sizes. About a second for 1,000 commits on an SSD, during which the space waits.

An admin can do the same to any file, to remove what shouldn't have been saved
([`DELETE …/history/{path}`](#delete-apiworkspacesworkspacespacesspacehistorypath)).

**Limits.** A copy of the same bytes at another path keeps its own history: only the
path that changed is rewritten. Only `main` is rewritten: a branch or tag made with git
outside the server (which the server never does) keeps what it reaches, and is logged. [Backups](install.md#backups) taken before the rewrite
still hold the old versions until they expire.

### `GET /api/workspaces/{workspace}/spaces/{space}/docs`

Lists documents, by path, recursively: `{"docs": [ … ], "next": "…"}`. Query:

- `prefix`: only the documents in this folder (`404` if it isn't one).
- `limit`: 1 to 1000, default 200.
- `after`: start after this path. `next`, present when there are more, is the `after` of
  the next page.

A space nothing was ever written to lists no documents.

### `GET /api/workspaces/{workspace}/spaces/{space}/recent-documents`

Requires read access to the space. Returns up to ten current documents from its most recent
retained Git changes, newest change first. Each entry has the same document metadata as the
list, plus `time`, the timestamp of its latest retained change. The scan covers up to 200
commits. Deleted documents and folders are omitted.

### Shared document pins

`GET /api/workspaces/{workspace}/spaces/{space}/document-pins` lists pinned current files
as `{"docs": [...]}` in path order, for readers of a shared space. Writers add or remove
one with `PUT` or `DELETE` to the same route with `path` and the `identity` returned by
the current document read. Both return `204`. A missing file returns `404`, and an
identity from a previous file at that path returns `409`. Pins survive edits. A delete
or move ends the pin even if a file is later created at the same path. Private spaces
do not have team pins.

### `GET /api/workspaces/{workspace}/spaces/{space}/docs/{path}`

A document with its content: `content` (text) for Markdown, `content_base64` for other
files, neither for an unversioned file. A current document in a shared space also
includes an opaque `identity` for pin operations. It stays the same through edits and
changes when the file is replaced after a delete or move.

```json
{"path": "notes/plan.md", "version": "…", "size": 7, "versioned": true, "content": "# Plan\n"}
```

- `?at=<commit>`: the document as it was at that commit (`404` if it didn't exist then, or if the commit isn't in the space's history: one a failed change left behind is never read).
- `?metadata=true`: the same JSON reply with the content fields omitted, including for
  versioned files. The workspace and space read checks apply to every request.
- `?raw=true`: the bytes themselves, as a download: `application/octet-stream` (audio
  and video: their media type, such as `video/mp4`, so the web app can play them; PNG,
  JPEG, GIF, WebP and AVIF images: theirs, such as `image/png`, so the chat shows them as
  thumbnails; never SVG),
  `Content-Disposition: attachment`, `X-Content-Type-Options: nosniff` and
  `Content-Security-Policy: sandbox`, so an uploaded file never runs as a page of this
  site. `Range` requests are served (`206`), so players can seek.
- `?raw=true&version=<version>`: serve bytes only if they match the version from the
  JSON reply. A different version at the selected path returns `409 doc_changed`
  before any bytes are sent. A preview can use this on each range request so a
  replacement cannot mix bytes from two versions. Version-pinned responses set
  `Cross-Origin-Resource-Policy: same-origin`.
- `preview_user` and `preview_session`: expected account ID and login identifier for native
  media previews. With `raw=true` and `version`, send both values once. Use these parameters
  only when the player cannot set the expected-account and expected-session headers. The
  route returns `400 bad_request` for incomplete parameters or when expectation headers are
  also supplied. It applies the same session and space authorization checks on every range
  request, returning `409 account_changed` or `409 session_replaced` on a mismatch.

`404` for a document or commit that doesn't exist, or a folder; `410` for the bytes of an
unversioned file's older version.

### `PUT /api/workspaces/{workspace}/spaces/{space}/docs/{path}`

Creates or replaces a document. Markdown takes its text in `content` (UTF-8), any other
file its bytes in `content_base64`:

```json
{"content": "# Plan\n", "base_version": "…", "message": "Add the plan"}
```

- Without `base_version`, it creates the document: `201`, or `409` if it exists.
- With `base_version`, it replaces that version: `200`, or `409` if the document has
  changed or been deleted since.

`400` for content in the wrong field for the file, invalid base64 or UTF-8, or Markdown
that is exactly a Git LFS pointer (it would read as a version taken out of history); `409` also if
a folder has the name, or a file is in the way of its folders; `413` over the size limit
(a JSON body may be up to twice `kb_large_file_size` plus 64 KiB, for base64 and JSON
escapes); `507` over a space's limits.

**A file's bytes.** With `Content-Type: application/octet-stream`, the body is the file
itself, of any size up to `kb_max_file_size`, streamed to disk rather than held in
memory: how the web app uploads every file other than Markdown, and the way to send a
large one. `base_version`
and `message` go in the query (`?base_version=…&message=…`), and any other parameter is
`400`. Markdown sent this way must be UTF-8, as in JSON. The answers are the same.

**Secrets.** When the workspace's [upload scan](#upload-secret-scanning) is `warn`, the
reply of a document write that found something carries `secret_findings`, a list of
`{"kind", "line"}` and nothing else: the file is saved, and the web app tells the person. With
`block`, the write is `422 upload_secret_found` (`params`: `path`, `kind`, `line` of the first
finding) and nothing is written. The same applies to the copy route, to the agent's document
writes and to a CLI working folder's save (which reports the refusal's code for that path).

### `POST /api/workspaces/{workspace}/spaces/{space}/copy`

Copies a current file from the caller's own private space into this shared space. The
caller needs write access to the destination, and both spaces must belong to the same
workspace. This route requires a session.

```json
{"source_space": 12, "source_path": "notes/plan.md", "destination_path": "plans/plan.md"}
```

Returns `201` with the commit and destination document, as for a document write. The
source remains unchanged. The copy uses the snapshot captured during the request; a
later source rename or deletion does not cancel it. The destination must not already
exist (`409`); normal file validation, size and storage quotas apply. Folders and
whiteboards cannot be copied. Access is checked again before the destination commit.

### `PATCH /api/workspaces/{workspace}/spaces/{space}/docs/{path}`

Moves or renames a document or a folder, with everything in it:

```json
{"to": "archive/plan.md", "base_version": "…", "message": "…"}
```

`base_version` is optional, for documents only: if given, the document must still be at
it (`409`). `409` if `to` exists; `400` for a move into itself. A versioned file renamed
to a kind that is always [unversioned](#unversioned-files) (`photo.dat` to `photo.psd`)
becomes unversioned, and its older versions, at its old path, are
[taken out of history](#taking-a-files-old-versions-out-of-history); an unversioned file
renamed stays unversioned.

### `DELETE /api/workspaces/{workspace}/spaces/{space}/docs/{path}`

Deletes a document; its history stays, and a folder disappears with its last document.
The body is optional: `{"base_version": "…", "message": "…"}`, with `base_version` checked
as above. `200` with `{"commit": "…"}`; `404` if there is no such document, `400` for a
folder.

### Folder deletion

`GET /api/workspaces/{workspace}/spaces/{space}/folder-deletion/{path}` returns
`{"version":"…","count":3,"unversioned":1}` for a folder and all its descendants.
`POST` to the same URL with `{"version":"…"}` deletes those files in one commit.
The version is required and any intervening space commit returns `409`; fetch a new
preview and confirm it before retrying. The GET requires read access and the POST requires write
access. A folder deletion cannot cross between documents in Files & Docs and My files.
A successful deletion ends published links and pins for every removed path.
Versioned files remain in history; unversioned bytes can be collected and cannot be
recovered from history. History continues to count toward storage limits. Removal
records are committed together before the Git commit; if that later commit fails,
links and pins remain ended, as for a single-document deletion.

### `GET /api/workspaces/{workspace}/spaces/{space}/history/{path}`

The commits that changed a document, newest first. It doesn't follow moves: a move is a
`delete` in the old path's history and a `create` in the new one's.

```json
{
  "commits": [
    {
      "commit": "…", "author": {"name": "Alice", "email": "alice@example.com"},
      "agent": "taskto.ai agent", "time": "2026-01-02T03:04:05.000Z",
      "message": "Update notes/plan.md", "change": "update", "version": "…", "versioned": true
    }
  ],
  "next": "…"
}
```

`change` is `create`, `update` or `delete`; `version` is the document's version after the
commit, absent after a delete; `versioned`, with `version`, is `false` for a version whose
bytes git doesn't keep: an unversioned file's (only the current one's bytes can still be
read), or one [taken out of history](#taking-a-files-old-versions-out-of-history), which
can't be viewed or restored; `agent` is absent when the user made the change, and
`<name> (access token)` for a change made with an [access token](#access-tokens). `limit`
is 1 to 200, default 50; `next`, when there are more, is the `before` of the next page
(`?before=<commit>`: `404` if the commit isn't in the space's history, as for `?at=`).

The web app's history view draws a Markdown document's changes from two ordinary reads of
`GET …/docs/{path}?at=<commit>` (a commit and the one before it that this list shows, or a
commit and the current version), comparing them in the browser, so a diff needs no route of
its own and shows nothing the caller can't read already; a version that was taken out of history
has no diff.

### `GET /api/workspaces/{workspace}/spaces/{space}/history`

Every commit of the space, newest first, paged the same way, without `change` and
`version`.

### `GET /api/workspaces/{workspace}/spaces/{space}/deleted-documents`

Lists deletion events from the space's Git history, newest commit first. Each `documents`
entry has `path`, the `commit` to pass to restore, `deleted_at`, `author` (name and email,
as in history), and `restorable`. This flag means the path is free and the old content is
still kept; restore also requires write access and can fail if the space changes or another
write constraint applies. Use `if_absent` when restoring from this list so a path taken after
the listing cannot be overwritten. A move can appear as a deletion, and a path deleted more than
once can appear more than once. Removed history and unversioned content whose bytes are
gone are not restorable. The web app shows this list as **Deleted documents**, from the space's
menu and from the delete confirmation, and its Restore sends `commit` with `if_absent: true`.

`limit` is 1–200 (default 50). The scan examines at most 50 commits per request, so a page
can be empty even when `next` is present. Pass `next` as the `cursor` query parameter to
continue. Cursors are opaque and expire on a server restart, space replacement, or any
change to the space's history; restart the listing when a cursor is refused. A cursor does
not grant access to the space. The caller's access is checked again before the reply.

### `POST /api/workspaces/{workspace}/spaces/{space}/restore/{path}`

Makes a document what it was at a past commit, as a new commit; it also brings back a
deleted document.

```json
{"commit": "…", "base_version": "…", "message": "…"}
```

`base_version` is optional and checked as above (`409`). Set `if_absent: true` without a
`base_version` to refuse an occupied path atomically (`409`). Set `deleted_at` to the commit
that deleted the document, without a `base_version`, to restore it only if that deletion is still the
last change to the path (`409` `doc_changed` if the path was recreated, or recreated and deleted again),
checked in the same write as the restore; `deleted_at` also refuses an occupied path. `200` with the change's result;
`404` if the document didn't exist at that commit, or if `commit` isn't in the space's history
(a commit a failed change left behind is never a source); `410` for an unversioned file whose
bytes at that commit are gone.

### `DELETE /api/workspaces/{workspace}/spaces/{space}/history/{path}`

Removes a file's older versions from the space's history, for good: for personal data
saved by mistake, say. Its current version stays as it is; every other version is
[taken out of history](#taking-a-files-old-versions-out-of-history), as when a file
becomes unversioned: each becomes a Git LFS pointer whose bytes are deleted, so it can't
be read or restored again (`410`). A file that was deleted loses every version. It works
on any file, Markdown included, and on an unversioned one whose versions from before it
became unversioned are still in git.

Workspace admins only, with a session, in a space they may write: `403` (`admin_only`) for
the space's other editors, and `403` for an access token. The body is optional:
`{"base_version": "…"}`, the current version the admin saw (`409` if it has changed).

```json
{"commit": "…", "doc": {"path": "contacts.md", "version": "…", "size": 41, "versioned": true}, "removed": 2, "size_before": 90112, "size_after": 61440}
```

`removed` is how many versions were taken out; `size_before` and `size_after` are the space's
counted repository size, the figure `kb_max_repo_size` limits (git's bytes, not the unversioned
files'), measured around the rewrite; `doc` is absent for a deleted file. The
history records it as a commit by the admin that changes no file ("Remove the old versions
of contacts.md from history"); with nothing to remove, nothing happens and `commit` is the
current one. The server logs who did it. `404` if the path never had a version, `400` for a
folder. It works on a full space, since it frees space.

One removal is audited as `document_versions_removed` (`versions` and `freed_bytes`, never the
path), recorded once the rewrite has landed; a request that removed nothing or was refused
records none.

### `GET /api/workspaces/{workspace}/spaces/{space}/history-removal/{path}`

What `DELETE …/history/{path}` would remove, without changing anything: for the same admins
(`403` for the space's other editors and for an access token), with the same `404` and `400`.

```json
{"version": "…", "versions": 2, "bytes": 31744, "size": 90112}
```

`version` is the current version, absent for a deleted file (send it as the removal's
`base_version`); `versions` is how many versions would be taken out; `bytes` is the size of
those versions' content before compression, so an upper bound of what the counted size
would drop by (a version's bytes that are also kept elsewhere stay); `size` is the space's
counted repository size now. The removal's own reply has the figures that were measured. The web app's dialog reads this before it asks to confirm, and shows the figures of the reply after.

The rewrite gives commits from the file's first version new IDs, so pages showing the
space's history need reloading. A copy of the same content at another path keeps its own
versions. Backups made before still hold the removed versions until they expire
([install.md](install.md#backups)).

### Agents and the files

The repository is an ordinary git repository with a clean working tree, so agents and
tools can read the files directly (`git log` works too). An unversioned file's entry in
the working tree is its Git LFS pointer; its bytes are in the space's directory, in Git
LFS's local layout, at `.git/lfs/objects/<first 2 hex digits>/<next 2>/<sha256>`
(uploads are written to `.git/lfs/tmp/` first and moved there by the commit). They are
inside the data directory, so `taskto backup` includes them. Changes go through the API, or,
for the agent, through `knowledge.Store` with the user it acts for (after
`access.Checker` allows it) and the agent's name in `knowledge.Author.Agent`, as the
agent's tools do ([agent-tools.md](agent-tools.md)). Files
written into the directory any other way aren't committed and aren't seen by the API.

### Personal files

`GET /api/workspaces/{workspace}/spaces/{space}/docs?collection=personal` lists
My Files through the same `prefix`, `after` and `limit` options as the wiki listing.
It requires the private space owner's session. In a private space the default docs
listing, recent documents and wiki search exclude the `attachments/.personal/`
namespace and the dated chat-upload folders. Access tokens cannot address these
personal paths directly. The owner's session can still read existing raw and document
links, including older versions where those bytes are kept.

### Private paths

A file or folder can be marked **private**: hidden from every agent (the knowledge-base tools over the
agent runtime and MCP, the agent's search, the images and documents it reads), never from people
([cli-files.md](cli-files.md#private-hidden-from-every-agent), [my-files.md](my-files.md#private-files)).
A mark on a path hides the path and everything under it. These routes take a session only (an access
token is `403 token_refused`).

- `GET /api/workspaces/{workspace}/spaces/{space}/agent-private` lists the space's marks, by path:
  `{"paths": [{"path": "Contracts", "folder": true, "created_at": "2026-12-07T10:00:00.000Z"}]}`.
- `POST …/agent-private` with `{"path", "folder"}` (other fields are `400 invalid_json`; the path follows the
  knowledge base's rules, `400 doc_name_invalid` and the like; it need not exist yet) marks the path and answers
  `201` with the mark, or `200` with the one that exists. A space holds at most 500 marks (`409 agent_private_limit`).
- `DELETE …/agent-private/{path}` clears the mark of exactly that path and answers `204`, also when there is
  none (a file under a private folder has no mark of its own: clear the folder's).

Who may: in a **private space** only its owner (everyone else `404 space_not_found`); in a **shared
space** any member who can read it, readers included, since a mark changes what every member's agents
reach (a non-member, and an admin who isn't a member, is `404 space_not_found`). The caller's access is
read again in the transaction that changes a mark. A mark in a shared space records `agent_private_set` or
`agent_private_cleared` on the [audit log](audit.md) in the same transaction (a repeated mark or a clear
of nothing records nothing); a mark in a private space records nothing.

A move or rename of a file or folder through the knowledge base carries the marks at and under it to the
new path, and deleting a file removes its mark. The agent tools answer a private path as not found, the same
as a path that isn't there ([agent-tools.md](agent-tools.md#private-paths)).

## The app's windows

### `GET /api/workspaces/{workspace}/app-windows/live`

The stream a window of the web app keeps open while it is visible, on the
[live hub](architecture.md#live-updates), so that the person's own agent can open a tab in it
or run a command there ([mcp.md](mcp.md#the-app-itself)). Server-Sent Events, for a member of the
workspace with a browser session only (an access token is `403 token_refused`); it counts as one
of the person's open event streams (`429 too_many_streams`) and ends with the login or the
membership. A window receives only what was sent for its own person and workspace:

- `open` with `{"path": "/w/<workspace>/…"}`: a route of the app in that workspace, which the
  server checked with the rule of the [desks](#desks) before sending. The window opens it as a new
  tab of its desk. Where the desk has no room for another tab, or has no tabs as on a phone, the
  window shows a notice with a button that opens it, and replaces nothing until it is pressed.
- `command` with `{"id": "…"}`: one of the command palette's actions (`newConversation`,
  `buildApp`, `browseTemplates`, `themeLight`, `themeDark`, `themeSystem`), never anything else.
- `settings` with no data: the person's own settings or the workspace's were changed by a tool.
  The window reads `GET /api/me` again and takes the language from it.

Nothing is kept for a window that opens later: an event reaches the windows open at that moment,
and the tool that sent it is told how many of them it was queued for, counted in the step that
sends it (a window that has fallen too far behind is told to connect again and isn't counted).
That number is not a confirmation: a window may still decline a tab, and a command may fail
there. No route sends an event; only the tools `open_in_app`, `run_app_command`,
`update_my_settings` and `update_workspace_settings` do, for the person whose agent called them.

## Whiteboards

A whiteboard is a document of the space: a file whose name ends `.whiteboard.json`, with the
space's access, history, export and backups ([whiteboard.md](whiteboard.md) has the format, the
operations and how the live state is saved). It is created and replaced through the documents
routes, as a file other than Markdown (`content_base64`); a write of anything that isn't a valid
whiteboard to such a name is refused with `400 whiteboard_invalid`. The routes below take the
path after `/whiteboards/`, are session only, and a space the caller can't read is `404`.

### `GET /api/workspaces/{workspace}/spaces/{space}/whiteboards/{path}`

Read access. The query must be `?format=2`, the format the client can draw (`400 whiteboard_outdated`
otherwise). `{"version":2,"elements":[…],"appState":{…},"seq":N,"discarded":M}`: the board as it is now (a
document of the first format is converted), including
changes not yet saved to the document, and the number of the last batch of operations in it.
`discarded` is the number of acknowledged batches that were not kept when someone else changed or
removed the document (the rule is in [whiteboard.md](whiteboard.md#when-someone-else-changes-the-document));
it is `0` until that happens and again after the next accepted batch. `seq` moves on at such a
replacement, so a client that was at a lower `seq` and reads `discarded` above `0` knows its
unsaved changes are gone.

### `POST /api/workspaces/{workspace}/spaces/{space}/whiteboards/{path}/ops`

Write access (`403` for a viewer). `{"format":2,"ops":[…]}`, 1 to 500 operations in at most 1 MiB and 32 KiB, and
nothing after the object (`400 invalid_json` for trailing data or no `format`, `400 whiteboard_outdated` for another one, `413 request_too_large` for a body
over the cap); replies
`{"seq":N}`. The batch is all or nothing: if any operation is refused (`400 whiteboard_invalid`,
`413 whiteboard_limit`) nothing is applied, kept or announced. Every 16 KiB of a batch count as one
more batch towards the rate limit. Write access is checked inside the transaction that logs the
batch, so a person downgraded or removed while their request waited writes nothing.

### `GET /api/workspaces/{workspace}/spaces/{space}/whiteboards/{path}/live`

Read access. A [live stream](architecture.md#live-updates) of the board: an `ops` event
`{"seq":N,"ops":[…]}` for each accepted batch, in `seq` order. Open it first, and when `ready`
arrives read the snapshot; apply the events whose `seq` is above the snapshot's. A batch over the
stream's 64 KiB for one event is announced as `reload` `{"seq":N}`: read the snapshot again. A `replaced`
event `{"seq":N,"discarded":M}` says that someone else changed the document: the board is
now the document as they left it, read the snapshot again, and the `M` batches that had not been
saved are not in it. The stream carries on from `seq` `N`. When the document is removed, or access
is lost, or the server shuts down, the stream ends: open it again and read the snapshot again
(a removed document is then `404`).

The same stream says who is here: after `ready`, `presence` events `{"members":[…],"last":false}` (each
member `{"user","name","color"}`; as many events as the list needs to stay within the event limit, the
final one with `"last":true`, and no one is here until it has come), then `join` with one such member and `leave` with `{"user"}` as people
come and go, and `cursor` events `{"user","x","y"}` with the pointers of the others, never your own.
None of it is stored; [whiteboard.md](whiteboard.md#who-is-here-and-their-pointers) has the rules.
These events carry no `seq` of the board and are not part of its order; on the stream, a `join` and a
`cursor` have `seq` 0 (they are not numbered, so nobody sees a gap in the numbers they are sent).

### `POST /api/workspaces/{workspace}/spaces/{space}/whiteboards/{path}/cursor`

Read access (a viewer may send it). `{"x":N,"y":N}`, both numbers within one million either way and
nothing else (`400 invalid_json` for any other field, a missing one or anything after the object, `400 whiteboard_invalid` for
a position outside the board), in at most 128 bytes. Replies `204`. The position goes as a `cursor`
event to the other people on the board's live stream and is stored nowhere. If the sender has no
open live stream on the board, nothing is sent and the reply is still `204`. More than 20 a second
from one person is `429 whiteboard_cursor_rate_limited`.

### `PUT /api/workspaces/{workspace}/spaces/{space}/whiteboards/{path}/images/{id}`

Write access, and an existing board. The body is the image's bytes, at most 10 MiB, as
`application/octet-stream`; the `id` is 32 lowercase hexadecimal digits the client makes at random. The server reads the type from the
bytes, checks the size, the pixels, the board's limits and the quota (`507 quota_user` or `quota_workspace`),
removes the metadata and keeps the file ([whiteboard.md](whiteboard.md#images)). Replies
`{"id":"…","content_type":"image/png","size":N,"width":N,"height":N}`, as it was kept, with the
orientation applied to the width and height. The same image with the same id again gets the same reply, so an upload can be
retried, and puts the file back if it was lost. `503 busy_retry` after 20 seconds without a turn to be read: nothing was kept, send it again. Uploading doesn't put it on the board: an `add` of an `image` element with this `fileId` does.

### `GET /api/workspaces/{workspace}/spaces/{space}/whiteboards/{path}/images/{id}`

Read access, checked again on every request, and an image of this very board (`404 whiteboard_image_missing` for any
other id, whosever it is). The bytes, with the image's own `Content-Type`, `X-Content-Type-Options: nosniff`,
`Content-Security-Policy: default-src 'none'; sandbox`, an inline disposition with a fixed name, and an
`ETag` with `Cache-Control: private, no-cache`, so a browser asks each time and gets `304` when it still may read it.

### `GET /api/workspaces/{workspace}/spaces/{space}/whiteboards/{path}/file`

Read access. The board's document as it was last saved, as a download, with the bytes of its images in `files`, so it opens
in any Excalidraw. The [export](#export-my-data) has the same file.

## Search

Search finds documents in the knowledge base by their words and, in a workspace with an
**embeddings model**, by their meaning. It searches one space, or every space of the
workspace the caller can read, and never another one: not another member's private space,
and not a shared space the caller isn't a member of, admins included.

**Full text** covers each Markdown document's path, title and text, and each upload's
path only (an upload's content isn't searched). The title is the document's front-matter
`title:`, else its first `# ` heading, else its file name. Every word of the query must
match, as a prefix (`plan` finds `planning`); words in double quotes must match as a
phrase. Case and accents don't matter. Other characters are separators: there are no
operators, so no query is a syntax error. A title match counts most, then the path, then
the text; uploads, matched by name only, count half. Words are found by the spaces and
punctuation between them, except in scripts written without spaces (Chinese, Japanese,
Thai, Lao, Khmer, Burmese): there every character counts as a word, with its vowel and
tone marks, and a query's run of such characters must match as a phrase, so `京都` finds
`東京都庁` and `กินข้าว` finds it in the middle of a Thai sentence. A query of one or two
such characters finds every document they appear in, next to each other. Korean is written
with spaces, and searched by its words. Of a long query, the first 32 words and phrases,
and 64 words in all (each character of those scripts counting as one), are searched.

**Two routes per scope.** `POST` searches by full text and, with an embeddings model, by
meaning: it may send the query to the model's endpoint, which costs tokens that are
[recorded as usage](architecture.md) for the person who searched, so it is a state change and
takes the same checks as every other (a same-origin browser request, or a token, with
`Content-Type: application/json`). `GET` searches by full text only: it never calls an
embeddings endpoint and writes nothing, and says `"mode": "fulltext"` with no notice about
the model. Use `GET` where a result needs no meaning, such as a list that filters as you type,
and `POST` for a search someone asked for.

**Semantic search** compares the query's embedding with those of the documents' passages
(a document is split at its headings into passages of up to about 1500 characters; past
128 passages, the rest of a long document is found by full text only). With an embeddings
model, every search is **hybrid**: the full-text and semantic rankings are combined by
reciprocal rank fusion (each document scores `1/(60 + rank)` in each ranking that finds
it), so a document both find comes first. Without one, search is full text only, and
says so. The server keeps the vectors it compares in memory, up to `-search-vector-cache`
(see the [configuration reference](configuration.md#settings)); what it finds is the same either way. A space is embedded only with **consent**, given by its owner (a private space)
or one of its editors (a shared one) to the workspace's endpoint as it is
([below](#put-apiworkspacesworkspacespacesspacesearchembedding)); until then it is
searched by full text only, which never leaves the server.

**Git is the truth.** The index records which commit of `main` it reflects in each space.
It catches up after every change, in the background, and before every search, so a search
always reflects `main`, also after a crash or a change made outside the server. The one
exception: if a long catch-up of a space is already running (after a large change made
outside the server, say), a search waits for it at most 2 seconds, then answers from what
is indexed and says so in `notice`. An upgrade that changes how text is indexed indexes
every space again this way, from `main`, in the background (embeddings are kept); until a
space is done, its searches say so in `notice` too. Embeddings
are made in the background, and a change never waits for them: a new or changed document
is found by full text at once and by meaning once its passages are embedded (failures are
retried, waiting from 30 seconds up to an hour).

### `POST /api/workspaces/{workspace}/spaces/{space}/search`
### `GET /api/workspaces/{workspace}/spaces/{space}/search`

Searches one space: read access (`404` for a space the caller can't read). `POST` takes a
JSON body, `GET` the same fields as query parameters:

- `q`: what to search for, required, at most 500 bytes; `400` without a word in it.
- `limit`: results per page, 1–100, default 20.
- `offset`: results to skip, 0–1000, for the next page. Pages of one search follow one
  order: as long as nothing changes in between, they neither repeat nor skip a result.

```json
{"q": "orchard plan", "limit": 20, "offset": 0}
```

A `POST` with a field not listed, a negative `limit` or `offset`, or more than one JSON value
is `400`; one that isn't `application/json` is `415`; one from another origin is `403`
(`cross_origin`). Only a `POST` can answer in `hybrid` mode; the same query by `GET` is
`fulltext` and never leaves the server. The reply is the same for both.

```json
{
  "results": [
    {
      "space_id": 3,
      "space_name": "Team",
      "path": "notes/plan.md",
      "title": "Quarterly plan",
      "snippet": [{"text": "…we grow the "}, {"text": "orchard", "match": true}, {"text": " next year…"}],
      "score": 0.0325,
      "match": "both",
      "version": "3b18e512dba79e4c8300dd08aeb37f8e728b8dad",
      "commit": "9fceb02d0ae598e95dc970b74767f19372d61af8"
    }
  ],
  "mode": "hybrid",
  "notice": "2 documents are still being embedded; until they are, only their text is searched.",
  "notices": [{"code": "pending", "count": 2}],
  "next_offset": 20
}
```

- `snippet`: the passage that matched, as plain text in pieces, those that matched marked
  `"match": true`. It is never markup: show it as text. For an upload, it is from its
  path or title, whichever matched. For a document found by meaning only, it is the start
  of its passage most like the query.
- `score`: higher first; it compares the results of one search only (bm25 in full-text
  mode, the fused score in hybrid mode).
- `match`: `"text"`, `"semantic"` or `"both"`.
- `version` and `commit`: the document's version and the commit of `main` the index had;
  read the document `?at=` that commit to see exactly what was found.
- `mode`: `"hybrid"` or `"fulltext"`. `notice` says why a search is full text only (no
  embeddings model, it didn't answer, the server's egress policy doesn't allow its
  endpoint, or no space searched has consent for it: then the query isn't sent to the
  endpoint either), what it can't find by meaning yet, or that the index is still
  catching up.
- `notices`: what `notice` says, as codes, for a client to say in its own language:
  `embeddings_off`, `embeddings_failed`, `egress_refused`, `no_consent`, `pending` (with
  `count`, the documents still being embedded), `behind` (the index is catching up) and
  `corpus_full` (the server's `search_max_documents` limit is reached, so some documents are
  left out of the index and can't be found; a search never fails for it),
  in the order `notice` says them; present when `notice` is.
- `next_offset`: present when there are more results.

### `POST /api/workspaces/{workspace}/search`
### `GET /api/workspaces/{workspace}/search`

Any member. The same, across every space of the workspace the caller can read (their
private space, and the shared spaces they are a member of, archived ones included).

### Searching cards

The cards of boards are searched apart from the documents, by full text only: a card's
title, Markdown body and comments (a card's newest comments, up to 256 KiB of them), with
the same words, phrases, scripts and limits as a document search. They are never sent to an
embeddings endpoint, whatever a space has consented to. Only the cards of boards in
spaces the caller can read are found: a personal board only by its owner, a team board by
the members of its space, archived cards and boards, and boards of an archived space, too,
since those stay readable; never another member's personal board or the board of a shared
space the caller isn't in, admins included. Results come best first: a card with every word
in its title, then one with every word in its title and body, then the rest, and the card
changed last first within each. The order depends only on the cards the caller can read,
never on others', and no score is returned.

The index follows the boards: every change to a card's title or body, and every comment
added, edited or deleted, queues the card in the same transaction, and a search indexes the
queued cards of the spaces it looks in before it answers, so it never quotes text older than
the card. A card that changes while the search runs is looked for once more; if the index
still can't catch up, the reply has `"incomplete": true` and leaves those cards out, and a
later search finds them. An incomplete reply has no `next_offset`: an offset counts the cards
indexed at that moment, so it could repeat or skip a card once the others are indexed; search again
instead. A card goes with its board or space when that is deleted, and every
card is indexed when the server starts. Who may read a space is checked again after the
indexing, so a member removed meanwhile gets none of its cards.

### `GET /api/workspaces/{workspace}/spaces/{space}/search/cards`

Read access to the space (`404` for one the caller can't read). Query: `q`, `limit` and
`offset`, as for a document search, with the same errors.

```json
{
  "results": [
    {
      "space_id": 3,
      "space_name": "Team",
      "board_id": 7,
      "board_name": "Roadmap",
      "card_id": 42,
      "title": "Orchard rollout",
      "column": "doing",
      "snippet": [{"text": "ship the "}, {"text": "orchard", "match": true}, {"text": " release"}]
    }
  ],
  "next_offset": 20
}
```

- `column`: where the card is on its board, `archived` if it is off it. Open the card
  with `GET .../boards/{board_id}/cards/{card_id}`; the web app links to
  `/w/{workspace}/boards/{space_id}:{board_id}:{card_id}`.
- `snippet`: the passage of the title, body or comments that matched, as plain text in
  pieces, as for a document: never markup.
- `incomplete`: `true` when cards that changed during the search were left out; then there is no `next_offset`.
- `next_offset`: present when there are more results, and the reply is not incomplete.

### `GET /api/workspaces/{workspace}/search/cards`

Any member. The same, across the boards of every space of the workspace the caller can read.
Both routes also take an access token.

### Searching app records

The records of personal apps are searched apart from documents and cards, by full text only,
with the same words, phrases, scripts and limits. What is searched is the **values** of a
record's text fields (strings, choices, with their labels as people read them, and barcodes)
as the app's **live release** declares them: never a field's name, never a field the live
release doesn't declare or a value of another type than its field's (no read of the record
shows those), and nothing of a draft, so an app that was never published has no searched
records, and one that is published has them from that moment. Deleted records, and the records of an archived app, are not
searched. Records are never sent to an embeddings endpoint.

Only the records the caller may read, in the apps they may open, are found, by the same rule
every list of records goes by: the roles of the app decide whether they read every record or
only the ones they made (a `user` role reads only its own; no role that reads records, none),
inside the spaces they can read. Another member's private space, a shared space the caller isn't
in, another workspace and an app whose roles leave the caller out are never searched, admins
included. Results are newest change first, with no score: the order depends on the records the
caller can read only, never on others'.

The index follows the apps' rows: a record added, changed, deleted or restored, and every record
of an app whose live release changes (a publish, a rollback), is queued in the same transaction, and
a search indexes the queued records of the apps it looks in before it answers, so it never
quotes text older than the record. As for cards, a search that still finds some behind says
`"incomplete": true`, leaves them out, and has no `next_offset`; only the records the caller
may read can make it so; so can a search that is over its allowance (2,000 records and 20 seconds in
all, however often it looks again), and a change of the caller's own access while it runs makes it look
again with the new access, so it never says anything of records the caller no longer reads (a later
page, whose `offset` counted records under the old access, is then `"incomplete": true` with no results and no
`next_offset`: start again from the first page). An app that moves to another space is searched under the access to
the space it is in then, and who may read what is checked again, through the same checks, after the
records are found.

### `GET /api/workspaces/{workspace}/spaces/{space}/search/records`

Read access to the space (`404` for one the caller can't read). Query: `q`, `limit` and
`offset`, as for a document search, with the same errors.

```json
{
  "results": [
    {
      "space_id": 3,
      "space_name": "Team",
      "app_id": 9,
      "app_name": "Expenses",
      "record_id": 118,
      "snippet": [{"text": "lunch at the "}, {"text": "orchard", "match": true}]
    }
  ],
  "next_offset": 20
}
```

- `snippet`: the passage of the record's values that matched, as plain text in pieces: never
  markup.
- `incomplete`, `next_offset`: as for cards.
- The web app links a result to its app, `/w/{workspace}/apps/{space_id}-{app_id}`.

### `GET /api/workspaces/{workspace}/search/records`

Any member. The same, across the apps of every space of the workspace the caller can read.
Both routes also take an access token.

### `GET /api/workspaces/{workspace}/search/palette`

Any workspace member with a session. Access tokens are not accepted. Query: required `q`
(up to 500 bytes) and optional `limit` (5 when it is left out; when it is given it must be a whole number
from 1 to 10, and an empty, malformed or out-of-range one is refused with `400 bad_request`
and the message `limit must be a number from 1 to 10`). Returns matching spaces,
apps, boards, documents, cards, records and the caller's own conversations in one reply.
Name matches ignore case and accents, rank names that start with the query first, then
shorter names. Private space labels are supplied by the web app and are not searched here.
Document search is full text only, so typing in the palette never sends a query to an
embeddings endpoint. `incomplete` is true when card, record or conversation indexing is
still catching up.

```json
{
  "places": {
    "spaces": [{"id": 3, "name": "Operations", "kind": "shared"}],
    "apps": [{"space_id": 3, "space_name": "Operations", "app_id": 9, "name": "Expenses"}],
    "boards": [{"space_id": 3, "space_name": "Operations", "board_id": 4, "name": "Roadmap", "kind": "team"}]
  },
  "docs": [],
  "cards": [],
  "records": [],
  "conversations": [],
  "incomplete": false
}
```

Each kind is limited independently by `limit`. A place is counted only if the caller still
reads it when its places are read again: the palette runs its other searches (documents, cards,
records and conversations) first, then reads the spaces and app roles again in one snapshot right
before it writes the reply, and only then cuts each kind to `limit`, so a place whose access was
lost while those searches ran is not in the reply and a page is full whenever enough readable
places match. The other kinds make their own checks while their search runs. Document, card, record and conversation
results use the same access checks as their individual search routes.

### Searching conversations

Personal search matches titles and the newest 256 KiB of user and assistant text from
the runtime transcript. It skips system instructions and tool results. A match that occurs
only before the cutoff will be absent even when indexing is complete. The personal index
only returns the caller's own conversations in this workspace, including archived ones,
while the caller is an active member. This applies to administrators too. The browser has a
separate [shared search](#post-apiworkspacesworkspaceconversationssearch-shared).

Conversation search never sends text to an embeddings endpoint. Personal search puts
conversations whose title contains every query word first. Within each group, the most
recently updated conversation comes first. The response omits scores.

The index follows the transcript, which the server doesn't see change as the agent writes. A
conversation is marked updated, and so queued, when it is created, renamed or archived, when a
message is sent to it, and when the agent runtime has dealt with that message (the end of the
agent's reply); a search first reads again the transcripts of the caller's queued conversations,
newest first, up to 60 transcripts and for at most 20 seconds in all (however often it looks again), and never quotes a conversation that is
queued. One that can't be read (the agent runtime is off or still starting, or the search ran out of
time) is left out and the reply says `"incomplete": true`, with no `next_offset`; a later search finds
it. A conversation the agent runtime has lost leaves the index, and one that is removed takes its
index with it. The server also indexes them in the background, and at start the ones marked in the
last day. What the agent said while a turn runs is found once the turn ends.

### `GET /api/workspaces/{workspace}/search/conversations`

Any member, with a session (an access token is not accepted: conversations are the person's, in
their own browser). Query: `q`, `limit` and `offset`, as for a document search.

```json
{
  "results": [
    {
      "conversation_id": 12,
      "title": "Planning the trip",
      "archived": false,
      "completed": false,
      "updated_at": "2026-11-24T18:00:00.000Z",
      "snippet": [{"text": "…a flight to "}, {"text": "Zanzibar", "match": true}]
    }
  ]
}
```

- `snippet`: the passage of what was said that matched; empty if only the title matched.
- `archived`, `completed` and `title` are the conversation's now, not as it was indexed.
  `completed` is left out unless it is true, and is the owner's mark (search finds only the
  person's own conversations).
- `incomplete`, `next_offset`: as for cards.
- The web app links a result to `/w/{workspace}/conversations/{conversation_id}`.

### `POST /api/workspaces/{workspace}/conversations/search-shared`

The **Shared with me** list uses this route on explicit submission in a browser session.
It accepts `{"q":"bay","before":0}`. The trimmed query must contain text and fit in 500
UTF-8 bytes. The server looks for a literal phrase, ignoring case, in the title or in a
single user or assistant message of the conversation's full history, newest first. It
reads the entries a viewer can open, so a message from before a compaction is found too, and
the personal index's 256 KiB cutoff does not apply. It skips system messages, tools, notes, permission prompts and file contents.
It writes no search index. Access tokens cannot use this route. Agent tools, MCP,
mentions, the command palette and personal search keep their existing owner-only scope.

Each request checks up to 20 conversations shared with the caller as viewer or participant
in this workspace, including archived ones, highest conversation ID first. Omit `before`
or use zero to start. The reply has `results` in the personal search format above, an opaque
`version` for this batch and, when more conversations remain, `next_before`. Pass that value
as `before` to search the next older batch even if this batch found nothing. A snippet
contains the newest matching passage with up to 64 characters on each side in that message.
A title alone can match with an empty snippet.

The runtime reads share an eight-second budget. A conversation whose read fails or runs out of
time sets `incomplete`, and title matches can still appear. When the budget is spent before the
batch is done, the search stops there and `next_before` is the last conversation it read, so
the next request continues with the conversations it did not reach. After the reads, the server verifies the session
and checks the whole batch again, including both people's current access, the share, the
conversation's identity and its revision. A changed batch returns no matches or continuation
and sets `incomplete`. Submit the search again to start over.

With `{"check_only":true,"before":0}` (use the current batch's cursor), the server returns
the current batch version and an empty list without reading messages. The browser checks
every three seconds while it shows shared matches. It discards the matches on a different
version, a failed check or a check taking over five seconds, and when the tab is hidden
or the login ends. Each response uses `Cache-Control: no-store`.

### `GET /api/workspaces/{workspace}/search/settings`

Any member. The workspace's embeddings model, or `null`, and how far the index is:

```json
{"embeddings": {"account": 4, "provider": "ws1-ollama", "model": "nomic-embed-text"}, "documents": 120, "pending": 3}
```

`documents` counts the workspace's indexed files; `pending`, the Markdown documents still
waiting to be embedded (in spaces with consent).

### `PUT /api/workspaces/{workspace}/search/settings`

Admin only. Sets the embeddings model: one of the **workspace's** provider accounts
([Model providers](#model-providers)) and a model its endpoint serves at
`{base_url}/embeddings`, OpenAI's embeddings API (Ollama, vLLM, LiteLLM and hosted APIs
serve it). The model needn't be in the account's `models`, which lists chat models.
`null` turns semantic search off.

```json
{"embeddings": {"account": 4, "model": "nomic-embed-text"}}
```

The server asks the endpoint for one embedding first, and refuses the setting (`400`) if
it doesn't get one, if the egress policy of workspaces' accounts doesn't allow the
endpoint (the message says so), or if the account isn't the workspace's: a personal
account never serves a workspace. `200` with the settings. A different model drops every vector of the
workspace and embeds its documents again; deleting the account turns semantic search off.

It is set per workspace, not by the operator, because the index serves the workspace:
its admins already choose its provider accounts, the same model must embed every space
for a workspace-wide search to compare them, and a workspace on a laptop and one on a GPU
server want different models.

**Privacy.** Admins choose the endpoint, but they don't decide what goes to it: a space's
Markdown documents, and the searches of it, are sent there (from the server) only with
the consent of the space's owner or one of its editors, and only to the very endpoint
they consented to: the account, the model and the account's base URL at the time. An
admin who changes any of them, by mistake or to read spaces they aren't a member of,
stops embedding until a member of each space consents again; nothing is sent to the new
endpoint meanwhile. Choose an endpoint the workspace trusts, such as a local Ollama.

### `GET /api/workspaces/{workspace}/spaces/{space}/search/embedding`

Whoever can read the space (`404` otherwise). Its consent:

```json
{
  "enabled": true,
  "endpoint": {"account": 4, "provider": "ws1-ollama", "model": "nomic-embed-text", "base_url": "http://ollama:11434/v1"},
  "given_by": 7,
  "given_at": "2026-11-18T14:03:11.204Z"
}
```

- `enabled`: the space is embedded: consent was given for `endpoint`, the workspace's
  embeddings endpoint now.
- `endpoint`: what consent is, or would be, for; `null` without an embeddings model.
- `given_by` and `given_at`: who consented, and when, `null` if nobody has. With
  `enabled: false`, consent was for an earlier endpoint.

### `PUT /api/workspaces/{workspace}/spaces/{space}/search/embedding`

The space's owner or one of its editors, archived or not (`403` for a viewer; `404` for
anyone who can't read it, admins included). `{"enabled": true}` consents to the
workspace's endpoint as it is now (`409` without one); consent to another endpoint than
before drops the space's vectors, which are made again by the new one. A client that
showed the endpoint sends it back, `{"enabled": true, "endpoint": {…}}` as `GET` answered
it: consent is then given only if the account, model and base URL are still those, else
`409`, so a change an admin makes in between is never consented to unseen. `{"enabled":
false}` withdraws consent and deletes the space's vectors at once, including any being
made then. `200` with the consent.

## Boards

Every private space has one **personal board**, created with the space; a shared space
has any number of **team boards**. A board's access is its space's (see
[Spaces and access](#spaces-and-access)): whoever may read the space reads its boards and
cards, and its **writers** (the owner of a private space, the editors of a shared one)
change them. Every route below is under
`/api/workspaces/{workspace}/spaces/{space}/boards` and answers `404` for a space, board
or card the caller can't read, or that isn't where the path says (a board of another
space, a card of another board), and `403` for a write the caller may only read: a
viewer, an archived space, or an archived board.

**Versions.** Boards and cards carry a `version`, bumped by every change. Every update
(`PATCH`, move, archive, restore) sends the `version` the client last read; if someone
changed the board or card since, the update changes nothing and answers `409`, with the
current state to redo it from:

```json
{"error": "it changed since you read it: reload and try again", "code": "card_changed", "current": { … }}
```

The code is `board_changed` for a board, `card_changed` for a card.

A missing `version` is a `400`. Comments don't change a card's version.

A board:

```json
{
  "id": 3, "space_id": 4, "kind": "team", "name": "Launch",
  "archived_at": null, "version": 1,
  "created_at": "…", "created_by": {"id": 2, "name": "Member", "agent": false},
  "updated_at": "…", "updated_by": {"id": 2, "name": "Member", "agent": false}
}
```

`kind` is `personal` or `team`. An author is `null` if their account no longer exists;
`agent` is `true` when the agent made the change for that user.

### `GET …/boards`

The space's boards, its personal board or its team boards by name:
`{"boards": [ … ]}`. Archived boards are left out unless `?archived=true`.

### `POST …/boards`

Writers of a shared space. `{"name": "Launch"}` (1–100 characters). `201` with the
board. `400` in a private space, which has only its personal board.

### `GET …/boards/{board}`

The board.

### `PATCH …/boards/{board}`

Writers. Renames, archives or unarchives: `{"version": 1, "name": "New name"}`,
`{"version": 1, "archived": true}`, or both. An archived board stays readable and
listed with `?archived=true`, and refuses changes to its cards (`403`) until unarchived.
A personal board can be renamed, not archived (`400`). `200` with the board.

### Cards

A card:

```json
{
  "id": 12, "board_id": 3,
  "title": "Write the launch post", "body": "Markdown…",
  "column": "todo", "rank": "V", "archived_from": null,
  "assignee": {"kind": "user", "id": 5, "name": "Member"},
  "blocked": true, "blocked_reason": "waiting for legal", "blocked_by": [9],
  "docs": ["launch/post.md"], "conversations": ["7"],
  "due": "2026-03-31", "labels": ["launch", "writing"],
  "version": 4,
  "created_at": "…", "created_by": {"id": 2, "name": "Member", "agent": false},
  "updated_at": "…", "updated_by": {"id": 2, "name": "Member", "agent": true, "via": "laptop"}
}
```

- `created_by`, `updated_by`, and a comment's `author`: the user, `agent` when the agent
  made the change for them, and `via`, the [access token](#access-tokens)'s name, when it
  was made with one (an agent of their own); `via` is absent otherwise.

- `column`: `backlog`, `todo`, `doing`, `review`, `done`, or `archived`. An archived card
  is off the board; `archived_from` is the column it left, where restoring puts it back.
- `rank` orders the cards of a column (compare as byte strings). It is opaque: clients
  place cards by position (below), and the server gives the card a rank between its new
  neighbours', so a move changes only that card.
- `assignee`: `null`, `{"kind": "agent"}`, or `{"kind": "user", "id": …}`, a member of
  the workspace who can read the space (a viewer is fine), checked when assigned. In
  requests `name` is ignored. Someone who later loses access stays assigned until the
  card is changed. A card whose assignee's account was [deleted](#deleting-an-account) has
  `{"kind": "deleted"}`, which the server sends and never takes: it counts as unassigned for
  the `assignee=none` filter, and assigning the card to anyone (or no one) replaces it.
- `blocked` is true when the card has a `blocked_reason` or cards in `blocked_by`, which
  are other cards of the same board.
- `docs` are knowledge-base paths within the board's space, like `notes/plan.md`
  (relative, no `..`, no `.git`), not checked to exist. `conversations` are
  [conversation](#conversations) IDs, the API's `id` in decimal (`"7"`). Conversations are
  private, so a conversation can only be added to a card by its owner (or the agent
  working for them), and only one of the board's workspace: anything else is `400`, the
  same for someone else's conversation as for one that doesn't exist. Whoever may edit the
  card may keep or remove a link, and everyone who can read the card sees it, but only the
  owner can open the conversation (`404` for anyone else). Up to 50 of each, and of
  `blocked_by`; repeats are dropped.
- `title`: one line, 1–200 characters. `body`: Markdown, up to 32 KiB.
- `due`: a calendar date, `YYYY-MM-DD`, or `null`. It has no time and no time zone: a card
  due on the 31st is due on the 31st wherever it is read, and clients decide what "today"
  is for their person. A card is *overdue* when its `due` is before today and it isn't in
  `done` or `archived`; the card doesn't say so, since that changes with the day. Its assignee
  is reminded as described under [due-date reminders](#due-date-reminders).
- `labels`: up to 10 free-text labels per card, each 1–30 characters on one line. The server
  normalizes them (Unicode NFC, inner whitespace collapsed, case folded), drops repeats and
  returns them sorted, so `"Bug "` and `"bug"` are one label, as are a composed and a
  decomposed `é`, and `ΟΣ` and `ος`. Clients send what people typed and show what comes back. Labels belong to the card, not to a board:
  there is no list of labels to manage, and a label is in use as long as a card has it.

### `GET …/boards/{board}/cards`

The board's cards in board order: by column, then rank. `{"cards": [ … ]}`, without
threads. Archived cards are left out unless asked for with `column=archived`. Filters,
combined with AND:

| Parameter | Keeps |
|---|---|
| `column` | the cards of one column |
| `assignee` | `me`, `agent`, `none` (unassigned), or a user ID |
| `blocked` | `true` or `false` |
| `q` | cards whose title or body contains the text, ignoring ASCII case (up to 200 characters) |
| `label` | cards that have this label (normalized like a card's labels); repeat it, up to 10 times, to require several (`too_many_labels` past that, for the agent's `list_cards` too) |
| `due_before` | cards due on or before this date (`YYYY-MM-DD`); cards without a due date are never kept |
| `due_after` | cards due on or after this date |
| `overdue` | `true`: cards due before today that aren't `done` or `archived` |
| `today` | the date `overdue` counts from, `YYYY-MM-DD`; default today in UTC. Send your own, since the server doesn't know the reader's time zone |
| `sort` | `board` (default: by column, then rank) or `due` (soonest due date first, cards without one last, each group in board order) |

### `POST …/boards/{board}/cards`

Writers. `title` is required; everything else is optional:

```json
{
  "title": "Write the launch post", "body": "…", "column": "todo", "position": 0,
  "assignee": {"kind": "user", "id": 5}, "blocked_reason": "…", "blocked_by": [9],
  "docs": ["launch/post.md"], "conversations": ["7"],
  "due": "2026-03-31", "labels": ["launch", "writing"]
}
```

`column` defaults to `backlog` and can't be `archived`. `position` is the card's 0-based
place in its column; left out or past the end, the card goes last. `201` with the card.

### `GET …/boards/{board}/cards/{card}`

The card with its thread, oldest first:

```json
{"id": 12, …, "comments": [{"id": 1, "card_id": 12, "author": {"id": 2, "name": "Member", "agent": false}, "body": "…", "created_at": "…", "mentions": []}]}
```

### `PATCH …/boards/{board}/cards/{card}`

Writers. Edits the fields it names, with the `version`: `title`, `body`, `assignee`,
`blocked_reason`, `blocked_by`, `docs`, `conversations`, `due`, `labels`. `null` clears
`assignee`, `blocked_reason` and `due`; the lists, `labels` included, replace the whole list
(`[]` clears it). Setting the blocked
state is this route: `{"version": 4, "blocked_reason": "…", "blocked_by": [9]}`, and
`{"version": 5, "blocked_reason": null, "blocked_by": []}` to unblock. `200` with the
card; `400` with nothing to change.

### `POST …/boards/{board}/cards/{card}/move`

Writers. `{"version": 4, "column": "doing", "position": 0}`: puts the card at `position`
in `column`, counting the column's cards without this one; left out or past the end,
last. Any column but `archived` (use archive). Moving an archived card brings it back.
`200` with the card.

### `POST …/boards/{board}/cards/{card}/archive`

Writers. `{"version": 4}`. Moves the card to `archived`, remembering its column. `200`
with the card; `400` if it is already archived.

### `POST …/boards/{board}/cards/{card}/restore`

Writers. `{"version": 5}`, or with `"column": "todo"` to restore elsewhere. Puts the card
last in the column it was archived from. `200` with the card; `400` if it isn't archived.

### `POST …/boards/{board}/cards/{card}/comments`

Writers. `{"body": "Markdown…"}` (up to 32 KiB, not blank). Adds to the thread as the
caller. `201` with the comment. A comment tells people in their notifications
([below](#notifications)): the card's assignee, and each person it mentions.

#### Mentions

A comment mentions a person with the token `@[Name](user:ID)`, where `ID` is their user ID (the
`id` of the space's members, the agent's `list_members`). The web app's comment box writes it when
you pick someone. The ID is what counts: a different or stale `Name` tells the person of that ID
all the same, and `@name` typed as plain text is only text. A token counts only where Markdown
shows it as a link in the text of a paragraph, heading or table cell: not in a fenced code block
(also in a quote or a list item), not in a code span, not after a backslash (`\@[…](user:…)`), not
in a link's address or an image's label, and its `Name` has no `[`, `]` or `\`. A comment mentions
at most 20 people: the first 20 different IDs its tokens name, whether or not they exist or may
read the space; each is told once.

Every comment in an answer has `mentions`: the people its body mentions, as `[{"id": 5, "name":
"Bo"}]`, with the name the server has for that ID, for those the reader may see in the space (its
members). A token for anyone else, or an ID that doesn't exist, has no entry, so a comment can't be
used to look up names. The web app shows a mention by this name, never by the `Name` in the text,
and as a neutral placeholder when it has no entry.

Who is told is decided in the transaction that writes the comment, with the card's assignee and
everyone's access as they are then.

A comment tells nobody who may not read the space at that moment, whether they are mentioned or
assigned, and answers the same whether or not a mentioned ID exists, so it can't be used to find
who is in a workspace. It never tells its author.

### The agent

The agent works boards through tools that call the same code, for the user it works for
and with exactly that user's access. See [boards-agent-tools.md](boards-agent-tools.md)
and [agent-tools.md](agent-tools.md).

## Notifications

The notification inbox and, for people who opt in, Web Push ([pwa.md](pwa.md#notifications),
[install.md](install.md#web-push-notifications)). A notification is about one person in one
workspace: its kind and the IDs of what it is about, never a copy of what the record says. What an
item says is worked out each time it is read, or pushed, from what the recipient **may read at that
moment**: once they can't read what it was about (the space's membership ended, the card or app is
gone, the app's roles changed), the item is `{"kind": "changed"}` with no `params`, no IDs and the
workspace's home as its target, and a push for it says the same. Notifications are made for:

- `card_assigned`: a card was assigned to you by someone else (`params.title`; target: the card);
- `card_due`: a card assigned to you is due today (`params.title`, `params.due`; target: the
  card), and `card_overdue`: it was due yesterday and isn't done
  ([due-date reminders](#due-date-reminders));
- `card_comment`: someone else commented on a card assigned to you (`params.title`; target: the
  card). One per comment;
- `card_mention`: someone else mentioned you in a comment on a card ([mentions](#mentions);
  `params.title`; target: the card). One per comment: a person who is both the assignee and
  mentioned in a comment is told of the mention only. No notification holds the comment's text;
- `document_mention`: someone else mentioned you in a document thread or reply. One per comment
  and current space member, stored with the comment; `params.title` is the document path and the
  target is the document. A removed member or a removed or replaced document sees `changed`.
  The notification stores references only, never the comment text. It can't be mailed;
- `conversation_shared`: someone shared a conversation with you to read ([sharing](#sharing-a-conversation);
  `params.title`, `params.owner`; target: the conversation). Shown as `changed` once you can't
  read it any more. It can't be mailed;
- `conversation_held_parts`: a conversation you shared holds parts its readers can't see until you choose
  ([hidden parts](#post-apiworkspacesworkspaceconversationsconversationheld-parts); `params.title`; target: the
  conversation). One per conversation, made when its classification holds it (or at the first start
  after an upgrade, for one held already), and shown only to its owner while the choice waits: once
  chosen, unshared, trashed or no longer held it shows as `changed`. It carries no content and can't be mailed;
- `conversation_note` tells existing viewers and participants that the owner added a note.
  Only references are stored. The inbox resolves `params.title` and `params.owner` and links
  to the conversation while the recipient can still read that same conversation. After
  access ends or the conversation is replaced, both inbox and push show `changed`. The
  notice contains no note text and has no email option.
- `app_effect_failed`: an effect of an app you acted in failed for good and waits for you to retry
  it (`params.app`; target: the app). One per failure, so a retry that fails again is a new one. When the caller may still read the record, the single notification and the list also carry `params.record_id`, `params.effect_kind` and `params.record` with `params.record_type` (`string`, `date` or `number`, the typed value as text, as `record_label` above), and none of them otherwise;
- `app_reminder`: a record you created has a [reminder](#reminders-of-records) that is due
  (`params.app`, `params.title`: the reminder's title filled from the record when the notification
  is read, and the app's name when that comes out empty; target: the app). One per reminder, record
  and time. It is shown only while you may still read the record and the reminder still applies to
  it; otherwise it is `changed`. A push for it says only that an app has a reminder;
- `publication_form`: someone submitted one of your [public forms](publishing.md#forms) (`params.title`, the link's
  title, and `params.app`; target: the app). At most one for each link in each UTC hour, made in the
  same transaction as the record, and no notification holds an answer. It is shown only to the
  link's publisher while the link is live, its space is the one it was and they may still view the
  app; otherwise it is `changed`. A push says only that one of your forms has a submission. It can't
  be mailed;
- `integration_event`: for the admins of a workspace only: a payment event of an integration wasn't
  applied to a record (it failed, was a second payment, or left a record the app's rule refused;
  `params.integration` is its name; target: Settings). No notification holds the payment or the
  record; one is shown as `changed` to someone who is no longer an admin. It can't be mailed;
- `mailbox_stalled`: for the admins of a workspace only: the same message of a mailbox couldn't be
  read in three polls in a row, so the mail after it waits
  ([Refusals and limits](integrations.md#refusals-and-limits); `params.integration` is its name;
  target: Outside services). It holds nothing of the message, and it can't be mailed.

Leaving a workspace deletes the person's notifications of it. Old ones are removed after 90 days
(read) or 180 days, and past 500 per person and workspace. These routes take a session only (`403`
with an access token) and the CSRF guard checks the ones that change something (send `{}` for a
body that has no fields).

An item:

```json
{"id": 12, "workspace_id": 1, "kind": "card_assigned", "params": {"title": "Fix the gate"},
 "target": {"section": "boards", "item": "3:4:9"}, "read": false, "created_at": "…"}
```

`target` is an address of the web app under `/w/{workspace_id}/`: its section and item, as the
app's router reads them. The page it opens checks access again.

### Due-date reminders

A card with a `due` date that is assigned to a person (not the agent, not nobody) is reminded to
that person by two notifications: `card_due` on the morning of the due day and `card_overdue` on
the morning after. They are made by jobs on the general scheduler ([architecture.md](architecture.md)),
kept in step with the card by the change that touches it:

- **When.** The morning is 08:00 in the assignee's [time zone](#get-apime) (UTC for someone who has
  none): the reminder at 08:00 on the due date, the overdue notice at 08:00 on the date after it. A
  due date is a calendar date, so the time is worked out from the date and the zone, not as hours
  from midnight UTC: it is 08:00 on the wall clock on both sides of a change to or from daylight
  saving time (the two times can be 23 or 25 hours apart), and an 08:00 that a change of clocks skips
  is the first moment after the gap. For someone east of UTC the reminder can come the evening before
  in UTC. A job whose time has already passed when the date, the assignee or the zone is set is not
  made: setting a card due today after 08:00 (in the assignee's zone) gets no reminder but still the
  overdue notice, and a date in the past gets none. A reminder that is delivered after its day in
  the assignee's zone (a server that was off) is dropped, since the overdue notice says what is true
  then.
- **Zone.** The assignee's, so giving the card to someone else times it by their zone. When a person
  changes their time zone (`PATCH /api/me`), the jobs of every open card assigned to them are timed
  again, in that request's transaction: a time that has passed by the new zone is not made up for, and
  a notification that was already made for the card and its date is not made again.
- **Who.** Only the assignee. A card assigned to the agent, or to nobody, has none. Changing the
  assignee cancels the previous person's and makes the new person's; changing or clearing `due`
  moves or cancels them; moving the card to `done` or archiving it cancels them, and moving it
  back (or restoring it) makes them again if their time is still ahead.
- **Once.** A person is told once per card, kind and due date, however many times a job runs (a
  retry, a clock that stepped back, a card given to someone else and back). Edits that change
  neither `due`, the assignee nor the card's column leave the jobs alone, a reminder that is ready
  but hasn't run yet included. A new date is a new reminder. An old notice whose card is no longer
  what it was made for (a different date now or none, done or archived, given to someone else or
  to the agent, or in an archived board or space) is shown as a plain "something changed" mention
  of the card, and is not mailed or counted in a summary, as the job itself would have made none.
- **Where.** Every way of changing a card keeps the jobs: the web app's routes, the agent's tools,
  the MCP tools and the apps' effects. Archiving a board or a shared space cancels its cards' jobs
  and restoring it makes them again; a person who leaves a space or the workspace loses theirs, and
  gets them back, for the cards still assigned to them and dated, when they are added to the space
  again (a workspace's invite gives back those of their private space; a shared space's come with
  adding them to it); a server that starts with dated cards that have none (made before reminders existed) schedules them.
  A time the scheduler can't hold (it runs until the end of the year 8999 UTC, so for a card due on
  `8999-12-31` the overdue notice is out of range in most zones) is not made, and the card is saved all
  the same.
- **Access.** When a job runs, in the transaction that makes the notification, it checks that it is
  still the job that was claimed, that the assignee may read the card's space (a person who left it,
  or the workspace, gets nothing), that the space and board aren't archived and that the card still
  has the date, assignee and an open column the job was made for.

### `GET /api/workspaces/{workspace}/notifications`

The caller's notifications in the workspace, newest first: `{"notifications": […], "more": true,
"unread": 3}`. `limit` (1–50, default 30), `before` (a notification's ID: the page of older ones),
`unread=true` (unread ones only). `unread` counts all the caller's unread ones, not the page's.
`400` for a bad `limit` or `before`.

### `GET /api/workspaces/{workspace}/notifications/count`

`{"unread": 3}`: what the badge shows.

### `POST /api/workspaces/{workspace}/notifications/{notification}/read`

Marks one of the caller's notifications read. `204`; `404` for one that is someone else's, in
another workspace, or gone.

### `POST /api/workspaces/{workspace}/notifications/read`

Marks all the caller's notifications of the workspace read. `204`.

### `GET /api/me/notifications/{notification}`

One notification of the caller's, whatever its workspace, as above: the address a push opens,
`/notification/{id}`, which holds nothing but this ID. `404` (`notification_not_found`) for
someone else's.

### Notification email

Email is optional, per person and workspace, and off until chosen ([pwa.md](pwa.md#email)). A mail
carries no record data, only the kind of thing that happened and a link back; the daily summary only
a count. For a card assigned, a comment, a mention in a comment and a mention in a conversation the
mail's title (its heading, never its subject) names the person who acted, as the inbox does, only
while they are still in the workspace and otherwise "Someone" (a name is not record data; it is made
one short line); every notification mail also says why it was sent and where to change that
(Settings → Notification settings). Nothing is mailed to an address until its owner has confirmed it (below). These routes are
for the workspace's members, about the caller only.

#### `GET /api/workspaces/{workspace}/notification-email`

`{"available": true, "address": {"email": "ana@example.com", "state": "verified"}, "kinds":
{"card_assigned": "off", "card_comment": "instant", "card_mention": "instant", "card_due": "off",
"card_overdue": "off", "app_effect_failed": "digest", "app_reminder": "off"}, "digest": {"hour": 8, "timezone": "UTC"}}`.
There is a choice for each of the seven kinds a notification can have that can be mailed
(`card_assigned`, `card_comment`, `card_mention`, `card_due`, `card_overdue`, `app_effect_failed`,
`app_reminder`), every one `off` until chosen.
`available` is false when the server has no SMTP server or no public URL (nothing can be turned on
then, and everything can still be turned off). `address.state` is `unverified` (no link waits),
`pending` (a link was sent and may still be opened) or `verified`; nothing is sent unless it is
`verified`. Each kind is `off`, `instant` (a mail soon after, one for each notification) or `digest`
(counted in the daily summary, sent at `hour` o'clock, 0 to 23, of the IANA `timezone`; the default
is 8 o'clock in the person's own [time zone](#get-apime), UTC if they have none; `chosen` is true
only for an explicit summary-zone override (a `digest` with a zone); changing only the hour
(`digest_hour`) leaves it false, and while it is false `timezone` is the profile's and follows a change
of it. A client never needs to send a zone for the first summary, and one it sends is the
person's choice until an explicit profile time-zone save resets it in every workspace).

#### `PUT /api/workspaces/{workspace}/notification-email`

`{"kinds": {"card_assigned": "instant"}, "digest": {"hour": 18, "timezone": "Europe/Lisbon"}}`; both
fields are optional and what is left out stays. Alternatively, `{"digest_hour": 18}` changes only the hour, preserving the current summary zone and whether it follows the profile; it cannot be combined with `digest`. An explicit `time_zone` save in Profile makes all summaries follow that zone, including previously chosen zones, and reschedules them in the same transaction. A browser-reported zone does not replace a chosen summary zone. Answers with the new choices, as the GET does. `400
notification_email_invalid` for another kind or mode, an hour outside 0 to 23 or a time zone that
isn't an IANA name; `409 mail_not_configured` for turning anything on where `available` is false
(turning things off always works). Turning something on for an address whose state is `unverified`
mails it a confirmation link (the choice is kept even if the mail can't be sent: the state says so).
Choosing `digest` for a kind schedules the person's summary on the
[general scheduler](../internal/schedule/schedule.go) (job kind `notifications.digest`, one per
person and workspace). It has no fixed interval: each run schedules the next at the same hour of the
person's own date, so it keeps its hour through daylight saving time. The summary counts the kind's
notifications that come after the kind was turned to `digest`, are still unread, are less than 48
hours old, weren't counted in an earlier summary and that the person may still read: so its number
can be lower than the inbox's. Having no kind on `digest` ends it,
and so does leaving the workspace.

#### `POST /api/workspaces/{workspace}/notification-email/verification`

No body. Mails the caller's own address a link to confirm it (`204`), unless it is confirmed
already (`204`, nothing sent). The link holds a random single-use token that the server keeps only
as a SHA-256 hash and never logs; it expires after 24 hours, and a newer link replaces it. At most
one link is sent every 5 minutes (`429 notification_email_verification_too_soon`, with
`Retry-After`); `409 mail_not_configured` where the server can't send mail; `502
notification_email_verification_unavailable` when the mail couldn't be sent (the wait isn't used).

#### `POST /api/me/notification-email/confirm`

`{"token": "..."}`, the part of the link after `#`. Confirms the signed-in caller's address, once
(`204`); a token of someone else's, unknown, used, expired or for an address the caller no longer
has is `400 notification_email_verification_invalid`. It takes a browser session, not an access
token. The link opens `/confirm-notification-email` in the web app, which sends it.

### Web Push

Push is optional, per device, and never needed: everything above works without it. A push is
a prompt to look at the inbox, not a message and not a way to sync: the browser's push service
carries it with a lifetime of an hour and may deliver it late, twice or not at all. What is sent is
`{"id": 12, "kind": "card_assigned"}` (the kind is `changed` if the recipient may no longer read what
it was about), encrypted to the browser (RFC 8291, `aes128gcm`), signed with the server's VAPID key
(RFC 8292). These routes take a session only.

### `GET /api/me/push/key`

`{"public_key": "B…"}`: the server's VAPID public key, base64url, which a browser subscribes with
(`applicationServerKey`). It is made once, when the server first starts, and its private half is
sealed with the server key and never returned or logged.

### `PUT /api/me/push/subscription`

Registers the calling browser: `{"endpoint": "https://…", "keys": {"p256dh": "…", "auth": "…"}}`,
what a browser's `PushSubscription` says (no other fields). `204`. The endpoint, the device's
identity, is an `https` address of at most 2048 characters (`400 push_endpoint_invalid`), the keys
a P-256 point and a 16-byte secret (`400 push_keys_invalid`), at most 20 devices per person
(`409 push_too_many_subscriptions`; registering a device again is not another, but a browser that
takes over another person's endpoint is one more of its new person's). The endpoint must be an
address the server may connect to under its [egress policy](install.md#web-push-notifications): a
loopback, private, link-local or metadata address is `400 egress_refused` here, as it is when a
push is sent. A person who is in no workspace can't register one (`403 push_no_workspace`). It is
bound to the session that made it: signing out, a session that expires or ends elsewhere, signing
out everywhere and a password change remove it, and no push is sent to a subscription whose session
has expired, even before it is removed (the server sweeps them hourly and checks at each push). A
browser that is signed in as someone else takes the endpoint over, and what was queued for the
first person is dropped. Only notifications made after this are pushed to the device.

### `DELETE /api/me/push/subscription`

`{"endpoint": "https://…"}`: removes the caller's subscription for that endpoint. `204`, also for one
that isn't there or isn't theirs.

Subscriptions also end when the push service answers a push with `404` or `410`, and when the person
leaves the last workspace they were in. A push that fails with `429` or a server error is tried again
(at most five tries in all, which holds across a restart, over less than an hour); one refused with another status (`400`, `401`, `403`,
`413`), or to an address the [egress policy](install.md#web-push-notifications) refuses, is dropped.

## Record store

The [record store](record-store.md)'s collections and records. Every route exists twice, under the
space (a collection of the space alone) and under an app (the app's own collections):

- `/api/workspaces/{workspace}/spaces/{space}/collections`
- `/api/workspaces/{workspace}/spaces/{space}/apps/{app}/collections`

`…` below is either. Reads need read on the space (`RequireSpace`), writes write on it; then the
store asks the space grant, the app role and the collection's scope again inside its own
transaction, as [the page](record-store.md#who-may-see-what) says. A space, app, collection or
record the caller can't see is `404` (`space_not_found`, `not_found`, `record_collection_not_found`,
`record_not_found`), never `403`. Session only: an access token is not accepted. The replies are
exactly the Go interface's (`recordstore.Service`, `recordstore.Records`), with a list wrapped in an
object. A change through the space's routes is kept in the history with `via: "api"`, one through an
app's routes with `via: "app"`.

A collection is `{"id", "space_id", "app_id"?, "name", "version", "declaration": {"fields", "scope"},
"removed"?, "created_at", "updated_at"}`; a manager with no role in the app, who may erase, gets it
with an empty `declaration`. A record is `{"id", "data", "created_by", "created_at", "updated_at",
"version"}`, `data` holding only the fields of the current declaration, without write-only fields for
anyone but the space's managers and the app's `data_manager`.

| Route | Does |
|---|---|
| `GET …/collections` | `{"collections": [ … ]}`, by name. |
| `POST …/collections` | `{"name", "declaration"}`: declares a collection. `201` with it. |
| `GET …/collections/{collection}` | The collection. |
| `PUT …/collections/{collection}` | `{"version", "declaration"}`: changes the declaration within the [table of changes](record-store.md#a-collections-declaration). `409 record_collection_changed` with `current` on a stale `version`. |
| `POST …/collections/{collection}/erase` | `{"version", "field"}`: erases a removed field's values from every record and its history. |
| `GET …/collections/{collection}/records` | A page: `{"records", "count", "scope", "next"?}`. `count` is the rows the caller may read that the filters select; `scope` is the scope applied (`own` or `all`). Query: `filters` (a JSON array of `{"field", "op", "value"}`), `sort`, `desc` (`true`/`false`), `limit` and `cursor` (the previous page's `next`). |
| `POST …/collections/{collection}/records` | `{"fields", "client_key"?}`: creates a record. `201` with it; a create retried with the same `client_key` by the same person answers the first record. A create or update over the [storage quota](quotas.md) is `507 quota_workspace` or `quota_user`, or `503 quota_unavailable` when a space can't be measured. |
| `GET …/collections/{collection}/records/{record}` | The record. |
| `PATCH …/collections/{collection}/records/{record}` | `{"version", "fields"}`: merges the fields it names (`null` removes one). `409 record_conflict` with `current` on a stale `version`. |
| `DELETE …/collections/{collection}/records/{record}?version=N` | Deletes the record. `204`; `409 record_conflict` with `current` on a stale `version`. |
| `GET …/collections/{collection}/records/{record}/history` | `{"entries": [{"op", "data", "version", "actor", "via", "at"}]}`, oldest first. A deleted record's history is for the space's managers and the app's `data_manager` only. |

### Public links to a collection

A live link to one collection, a filter and a list of fields, as the [record
store's page](record-store.md#public-links) says. The links of a space are under
`/api/workspaces/{workspace}/spaces/{space}/collection-links`, every route with write on the space
(`RequireSpace`, session only); the public read is `GET /api/public/c/{token}`.

A link is `{"id", "space_id", "app_id"?, "collection", "title", "filters", "fields", "desc",
"token_hint", "created_by", "created_by_name", "created_at", "views"}`, never its token.

| Route | Does |
|---|---|
| `GET …/collection-links` | `{"enabled", "available", "links": [ … ]}`: the space's live links, without those of an app the caller can't view. `available` is whether the server has a public address, `enabled` whether the workspace's `public_links` switch is on too. |
| `POST …/collection-links` | `{"app_id"?, "collection", "title"?, "filters", "fields", "desc"?}`: makes a link. `201` with `{"link", "url"}`. Needs the switch on (`403 publication_public_off`), a public address (`409 publication_no_public_url`), and, for an app's collection (`app_id`), the app's `publish` capability (`403 app_forbidden`). The maker must be able to list the collection's records. `filters` are the records list's (one to 20; none is `400 record_invalid` with `reason` `no_link_filter`), `fields` one to 200 declared fields, each once (`bad_link_fields`); a write-only field in either, even for a manager, is `write_only`, and an undeclared one `unknown_field`. `title` defaults to the collection's name. Audited as `collection_link_created`. |
| `GET …/collection-links/{id}` | `{"link", "url"}`: the link again, opened from its sealed copy, for its maker or a workspace admin; anyone else is `404 publication_not_found`. |
| `DELETE …/collection-links/{id}` | Revokes the link: `204`, then the link is `404` at once. Its maker or a workspace admin; another writer is `403 publication_not_publisher`. Works while public links are off. Audited as `collection_link_revoked`. |

`GET /api/public/c/{token}?cursor=…` is outside the session, with the headers, limits and view count
of [`GET /api/public/p/{token}`](#get-apipublicptoken) (120 reads a minute per client address,
shared with the other public reads, and 120 per token: `429 publication_rate_limited` with
`Retry-After`). It answers `{"title", "fields", "rows": [{"<field>": …}], "next"?}`: at most 50 rows
(fewer when the record page size is set lower), oldest first (`desc` newest first), each with only
the link's fields that are still declared and not write-only, and no id, creator or time; `next` is
the cursor of the next page (`400 record_invalid` `bad_cursor` for a cursor that isn't one, on a live link only: the cursor is read after every check below, so a dead link is `404` whatever its cursor). `fields` is the link's fields that are still declared and not write-only. Each
read, in one transaction, finds the link live and not revoked, the switch on, the space with the
generation it had and not archived, the maker enabled and able to read the space, for an app's
collection still holding `publish`, and then applies the maker's scope as it is now and the link's
filter. Every case in which that fails, including a filter that no longer fits the declaration, is
the same `404 publication_not_found`.

## Personal apps

A personal app is a screen built from a fixed catalog of [A2UI](https://a2ui.org/) v0.9
components, a **collection** of rows with a schema, and **actions** the screen's buttons
run on the server: a fixed set, add, change or delete a row. Nothing an app defines runs
as code on the server. Apps are built by asking the agent (its app tools, see
[agent-tools.md](agent-tools.md)); these routes launch them, run their actions and manage
them.

An app lives in a space, and its access, and its rows', is the space's (see
[Spaces and access](#spaces-and-access)): a private space's apps are its owner's, a
shared space's are its members'. Whoever may read the space launches its apps and sees
their rows; its **writers** create and change apps and run their actions (which change
rows). A viewer's action is `403`. **Sharing** an app is moving it to a shared space,
with its rows (`…/move`); a whole workspace shares an app through a shared space everyone
is a member of. Every route below is under
`/api/workspaces/{workspace}/spaces/{space}/apps`, needs a session (`401`), or an
[access token](#access-tokens) on the routes that read an app and run its actions (the others
answer a token `403`), goes through the [CSRF guard](#csrf) unless it is a `GET`, and answers `404` for a space or app the
caller can't read, or that isn't where the path says (an app of another space), and `403`
for a write the caller may only read: a viewer, or an archived space. Besides, `403` with
the code `app_forbidden` is for something the space allows but the caller's **roles in the
app** don't.

### App roles

The space is the outer boundary; roles in an app only **narrow** what the caller's role in
the space allows, never widen it (a viewer of the space holds no right to write, whatever
roles an app gives them; nobody writes in an archived space). Roles are a set of
capabilities, and a user may hold several:

| Role | Design | Publish | Submit | Read records | Modify records |
|---|---|---|---|---|---|
| `builder` | yes | | | | |
| `publisher` | | yes | | | |
| `user` | | | yes | own | own |
| `data_manager` | | | yes | all | all |
| `reader` | | | | all | |

Every role may view the app (launch it and read its live definition); a `builder` also manages
the app's roles. Roles are removed with the member who held them when they leave the space, so
the last builder leaving would strand an app whose roles are assigned. **Only while no assignment
gives anyone the `builder` role, a workspace admin who may write the shared space (the space's
creator is one, as its editor) can view the app and manage its roles**, to give someone the
builder or data manager role again; once someone is a builder, the admin has only the roles
assigned to them, like anyone. It is a way back, not standing access: it adds nothing else, and
while the app has a builder an admin can't use it to give themselves its data. **Design** is changing the app's draft, renaming it and moving it;
**publish** is publishing the draft, rolling back to an earlier release (see
[Drafts and releases](#drafts-and-releases)), and taking it offline and restoring it;
**submit** is adding a record (an `insert` action). **Own** records are those the caller
created, which includes the ones the agent created for them; records whose creator's
account was deleted are in nobody's own, and only readers of all see them. Every way of
reading records answers to the read scope: the screen's rows, its summaries (`count`,
`sum`), `rows` in an app's list, the records query (pages, totals and aggregates) and the
agent's `list_app_rows` and `query_app_rows`. A change to a record the
caller may not change is answered as `app_row_not_found`.

### Records: revisions, history and deleting

A record is a row of the app's collection. Each has a **revision**, 1 when it is created
and up by one with every change (an update that changes nothing is not a change). Besides
its data it keeps who made it, who last changed it and, once deleted, who deleted it,
each with the time, whether it was the agent and which access token it used if it was, and
the app's action that did it. Every revision is also kept whole, as a **version** in the
record's history: its operation (`insert`, `update`, `delete` or `restore`), its data, who,
when and by which action. A record that existed before revisions were kept has revision 1
and one `synthetic` version holding its data as it was then, dated at its creation:
earlier states were never kept.

An update or delete says which revision it was made against (`expectedRevision` on the
action, see below), and if the record has moved on it is refused with `409` and the code
`app_record_conflict`, changing nothing. The answer carries `current`, the record as an
item as it is now, if the caller may read it, and nothing else about it. **Omitting the
revision is allowed:** the change then applies to the record as it is (last writer wins),
which is what the agent's and scripts' callers do. The web app always sends it, from the
`_revision` of the item the person acted on.

**Deleting is a tombstone**: the record leaves every ordinary read, the screen, its
summaries, the counts in lists, the agent's reads and the limits, but is kept (with its
history) and can be restored. Tombstones stay, so a client that syncs later can be told
what was deleted. They go only with the app.

Reading a record's history, or the deleted ones, takes reading the record: the same read
scope as for the record itself (every record, or only those the caller created; a role
that reads no record, such as a builder alone, is `403 app_forbidden` with `read_records`).
Restoring takes the right to change the record, as deleting did (`modify_records`, of all
records or only the caller's own). A record the caller may not read or change is answered
as one that doesn't exist (`404`).

An app **without role assignments is unrestricted**, as every app was before roles: for a
user who may write the space it is every role, for one who may only read it, `reader`. So
nothing changes for an app until someone sets roles. An assignment is for one user, or with
`"user_id": null` the default, for every member of the space who has no assignment of their
own. Once an app has **any** assignment it is restricted for everyone: a member holds their
own roles, else the default's, else **none**, and then the app answers them `404` and is left
out of their list, like an app of a space they can't open. So restricting an app never leaves
someone it doesn't name (a member who joins the space later included) with every role. The agent acts as the user who started it, with
exactly their roles; it has no tool to set roles, and a definition grants none. Roles
belong to the space they were set in: someone who leaves the space (or the workspace) loses
their roles in its apps, so rejoining gives back nothing.

An app as one caller sees it has `access`, what they may do:

```json
"access": {"roles": ["user"], "restricted": true, "view": true, "design": false,
  "publish": false, "submit": true, "manage_roles": false,
  "read_records": "own", "modify_records": "own"}
```

### `GET …/apps/{app}/records`

The live records the caller may read, most recently changed first, at most 1,000
(`truncated`): `{"records": [ … ], "truncated": false}`. Each is
`{"id", "revision", "data", "created_at", "created_by", "created_action", "updated_at",
"updated_by", "updated_action", "deleted_at", "deleted_by", "deleted_action"}`, data
holding the fields the **live release's** collection declares (the draft's don't count until
published); `created_by` and the others are
`{"id", "name", "agent", "via"}`, or `null` (the user's account is gone), or, for a change the
server made on its own, `{"id": 0, "name": "", "agent": false, "system": {…}}` (see
[a change made by the server](#a-change-made-by-the-server)). Read scope and `403`/`404` as for the history.

### `GET …/apps/{app}/records/query`

The data explorer's route: **a page** of the records the caller may read, filtered, searched and
sorted by the server, with **totals over every record that matches**, never over the page.
`{"records": [ … ], "next_cursor": "…" | null, "total": 412, "aggregates": [ … ]}`; each record is
as in `GET …/records`. Parameters, all optional:

| Parameter | Meaning |
|---|---|
| `state` | `live` (default) or `deleted`. |
| `filter` | `field:op:value`, repeated, at most 8, **all** of which must hold (the value is what follows the second colon, so a time `12:30` is fine). `op` is `eq` or `ne` for every field, `lt`, `lte`, `gt`, `gte` for number, date, time and string fields, and `contains` for a string field (a case-insensitive substring, by Unicode case folding). The value is of the field's type; a number or a boolean may be text. A record with no value of the field equals nothing: `ne` matches it, the other operators don't (as in [rules](#personal-apps)). |
| `q` | Words (at most 5, each at most 100 characters) that each have to be part of some string or choice field of the record, in any case. |
| `sort` | A declared field, `_updated` (default), `_created`, `_deleted` (deleted records only) or `id`. |
| `dir` | `asc` or `desc`: `desc` by default for the three times, `asc` for the rest. |
| `limit` | Records in the page: 50 by default, at most 200. |
| `cursor` | The `next_cursor` of the previous page **of the same query**. |
| `aggregate` | `kind` or `kind:field`, repeated, at most 8: `count` (of the matching records, or with a field those that have a value of it), `sum` and `avg` of a number field, `min` and `max` of a number, date or time field. |

**What a query reads.** The fields it names are the **live release's**, and a value counts only
if it is of its field's type, as JSON holds it: a field the live release removed is in no filter,
sort, search or total (it is a `400 app_query_field`), nor is a value stored before the field was
retyped (a number kept as text, `"12"`, is shown as it is stored but is in no comparison, sort or
sum, as in no summary). Deleted records are in none of the live ones, and the read scope of the
caller's role (all records, or only the ones they created) applies to the page, to `total` and to
every aggregate: they are computed by SQL over exactly the records the caller reads. A role that
reads no record is `403 app_forbidden` (`read_records`), an app the caller can't see `404`.

**The order is total.** Records are ordered by the sort key, those with no value of it last
whichever the direction, and then by `id` in the same direction as the key. A page is read **by
keyset**: it asks for the records after the position the cursor names in that order, so paging
neither skips nor repeats a record that does not change meanwhile, whatever is inserted or deleted
between the pages. A record whose own sort key changes meanwhile (one edited while paging by
`_updated`) is read where it is when each page is asked: again if it moved into the pages still to
come, not at all if it moved into the ones already read; sort by `_id` or `_created` for a walk
that edits can't disturb. A text field orders by its first 200 characters, then by `id`, so a
cursor stays short. `total` and `aggregates` are asked
again with every page, so they are the whole matching set as of that request.

**Cursors** are opaque. A cursor is only a position and a fingerprint of the query it ends a
page of (the app, the caller, their read scope, the state, the filters, the search and the order,
not the page size or the aggregates); a cursor of another query, or of another person, or damaged
or too long, is `400 app_query_cursor`. The scope, the filters and everything else are decided
again at every request, so a cursor, even one forged with a valid fingerprint, can put a caller
anywhere in the order of the records they read and nowhere else.

**Aggregates** come back in the order asked: `{"kind", "field", "value", "count"}`, `count` being
the records the value was computed from (those with a value of the field). A `sum` or `count` over
none is 0; `avg`, `min` and `max` over none are `null`, as is a result too large to be a number.
Dates and times are given as the text they are. Numbers are summed as floating point in SQL, in
no particular order, so a sum of many fractions may differ from one added in another order in its
last digits.

### `GET …/apps/{app}/records/{record}/history`

A record's versions, newest first, at most 200 (`truncated` says if older ones were left
out; a record's history holds its newest 500 versions, and drops the oldest as new ones are made): `{"record": {…}, "history": [{"revision": 3, "operation": "update", "data": {…},
"at": "…", "by": {"id", "name", "agent", "via"}, "action": "edit_expense"}, …],
"truncated": false, "restorable": false}`. `restorable` is true only for a deleted record that the caller may restore now,
by the same check as [the restore action](#post-appsapprecordsrecordrestore) (the caller's write access to the space, the
app's modify scope in their roles, the record being one of theirs when that scope is their own, the app published):
it says who may restore, never that a restore would succeed (a full app or a record that no longer fits refuses it).
`record` is the record as it is now, with its `revision`, `data`,
who created, changed and deleted it, and `deleted_at` if it is deleted (its history can
still be read). Data holds the fields the live release's collection declares. Needs reading the record:
`404` for one the caller may not read or that doesn't exist, `403` with `read_records`
for a role that reads no record. `by` may be [a change made by the server](#a-change-made-by-the-server).

#### A change made by the server

Some changes to a record have no user: the server makes them itself, through the system writer,
a Go API with no route, no tool and no way for an app's definition or a model to reach it (the
integrations that write a payment link back to a record, or apply what a provider reported,
use it). Its authority is only the fields an approved contract declares, checked when it writes
against the live release; it has no roles, the record must still fit the collection, and it
queues no effects. It is a change like any other: the revision goes up by one, a person's
stale edit or an offline device's gets the usual `409 app_record_conflict` showing the
server's value, and a write that sets what is already there changes nothing. In `by`,
`updated_by` and the other authors of a record, such a change has no user:

```json
{"id": 0, "name": "", "agent": false,
 "system": {"kind": "integration", "id": 7, "provider": "Stripe", "name": "payments"}}
```

`kind` is what acted (`integration` or `agent`); for an agent, `id` is the effect that caused the write. For an integration, `id` is its id; `provider` and `name` are the integration's
labels once the server can name it (absent until then), and `removed: true` stands in their place
for an integration that no longer exists. The version's `action` is the normalized event that
caused it (such as `payment.succeeded`). A `null` author still means only that an account was
deleted, and `created_by` is never a system's: who may read their own records doesn't change.

### `GET …/apps/{app}/records/deleted`

The app's deleted records the caller may read, most recently deleted first, at most 1,000
(`truncated`), in the same shape as `GET …/records`. A deleted record is kept for **90 days** by
default (the operator's `-app-deleted-retention`, or for ever with `off`); after that it is
removed with its history and its photos, and is no longer listed or restorable.

### `POST …/apps/{app}/records/{record}/restore`

Writers who may change the record (`modify_records`). `{"expected_revision": 3}`, the
revision of the deleted record the caller saw; it may be left out (`null`). Brings the
record back, with its history, as a new revision, and answers with it. `409` with
`app_record_conflict` if it isn't deleted, or has another revision; `507` with `quota_workspace`
or `quota_user` if the storage quota has no room for its history entry; `400` if it no longer fits the live release's collection, which
changed since (the field's code, such as `app_field_required`; a draft that isn't published
doesn't count); `409` with `app_offline` while the app is offline, `409 app_not_published`
before the first release. A record deleted longer ago than the retention window (see
[the deleted ones](#get-appsapprecordsdeleted)) has been removed, and restoring it is `404`, as for
a record that never was; restoring inside the window works as ever. The history and deleted routes
work for an offline app, whose data is kept.

### `GET …/apps/{app}/roles`

Those who manage the app's roles (`403 app_forbidden`, `manage_roles`, otherwise):
`{"grants": [{"user_id": 3, "roles": ["user"]}, {"user_id": null, "roles": ["reader"]}], "roles": [every role]}`.

### `POST …/apps/{app}/roles/preview`

A role manager with write access may submit `{"grants": […]}` to compare the proposed
assignments with current effective access. The reply contains `changes`, with the names and
before and after access of affected current space members visible in the space roster, and a
`confirmation` for this proposal. Disabled accounts are omitted; space limits and admin rescue
access are included. Publication and record rules can further limit use.

### `PUT …/apps/{app}/roles`

Those who manage the app's roles, in a space they may write. `{"grants": […]}` replaces all
the assignments; an empty list makes the app unrestricted again. Every `user_id` must be able
to read the space (`400 app_roles_not_member`), and the caller must keep the right to manage
the roles (`400 app_roles_lockout`). A client may send the preview's `confirmation` with the
same grants; if the relevant access or grants changed, the save makes no change and returns
`409 app_changed`. Existing clients may omit it. `200` with the same reply as `GET`.

**Offline.** Taking an app offline archives it: it can't be launched (`409` from
`…/surface`) and its actions don't run (`409`), and its rows are kept, until it is
restored.

**Versions.** An app carries a `version`, bumped by every change to it (not by its rows
changing). Every update sends the `version` the client last read; if the app changed
since, it changes nothing and answers `409` with the code `app_changed` and the current
app, as for [boards](#boards).

An app:

```json
{
  "id": 9, "space_id": 4, "name": "Expense tracker", "icon": "🧾",
  "archived_at": null, "version": 1, "rows": 12,
  "created_at": "…", "created_by": {"id": 2, "name": "Member", "agent": true},
  "updated_at": "…", "updated_by": {"id": 2, "name": "Member", "agent": true},
  "access": { … },
  "live": {"number": 2, "definition_version": 1, "requires": ["component.Stat", …],
    "published_at": "…", "published_by": {"id": 2, "name": "Member", "agent": false},
    "live": true, "live_since": "…", "definition": { … }},
  "unpublished_changes": true,
  "draft": { … },
  "effect_targets": [{"space_id": 7, "space": "Maintenance", "space_kind": "shared", "board_id": 12, "board": "Repairs"}]
}
```

`rows` counts the collection's rows the caller may read (see [App roles](#app-roles)).
`access` is what the caller may do in the app. `agent` is `true` when the agent made the change
for that user. `live` is the release the app serves (`null` until its first publish) and
`unpublished_changes` says the draft differs from it (always so before the first publish); the
**definitions** (`live.definition`, and `draft`) are only in a single app's reply. `draft` and
`unpublished_changes` are only for callers who may design or publish the app: anyone else
sees the live release alone. See [Drafts and releases](#drafts-and-releases).

`effect_targets` comes with `draft`, for the same callers, when the draft's [effects](#effects-of-actions)
name a space: one entry for each space (and board) they act on or open, so a page can say where
they go. `space`, `space_kind` and `board` are told only when the caller may read the space (in the
app's own workspace) and the board is one of its (not archived or gone); otherwise the entry has
the IDs alone, which the draft holds anyway, and nothing is told of what they are, the space's name
and kind included.

### The definition

```json
{
  "definition_version": 2,
  "requires": ["component.Button", "component.Column", …],
  "components": [{"id": "root", "component": "Column", "children": ["title", "items", "form"]}, …],
  "collection": {"fields": [
    {"name": "description", "type": "string", "required": true, "max_length": 200},
    {"name": "amount", "type": "number", "required": true, "min": 0},
    {"name": "spent_on", "type": "date"}
  ]},
  "actions": {"add_expense": {"kind": "insert"}, "delete_expense": {"kind": "delete"}},
  "summaries": {"total": {"kind": "sum", "field": "amount"}},
  "series": {"by_month": {"kind": "sum", "field": "amount", "group_by": "spent_on", "bucket": "month", "last": 12}}
}
```

The server checks every definition when it is saved, strictly, and refuses it (`400`,
saying what is wrong) unless:

- **definition_version** is the version of the definition's own format, taskto.ai's,
  independent of the A2UI protocol's version: `4` today (left out, it is the server's
  current). A higher one is refused (`app_definition_version`), and a client that finds a
  release in a version it doesn't read asks to be updated instead of drawing it. **Version 1**
  (one screen; `string`, `number`, `boolean` and `date` fields; `insert`, `update` and
  `delete`) is still read, checked and drawn exactly as it was; a definition that says `1` can't
  use anything of version 2 (`400`), which is everything in [Screens](#screens-and-navigation),
  [time and choice fields](#fields-and-rules), [rules](#fields-and-rules), series, and
  contributions. **Version 3** adds
  [integrations](#integrations-of-an-app) and [reminders](#reminders-of-records): a definition that
  says `1` or `2` can't declare them or use the `create_payment_link` effect (`400`). **Version 4** adds
  [schedules](#schedules-of-an-app): a definition that says `1`, `2` or `3` can't declare them (`400`).
  **Version 5** adds the [`run_agent` effect](#agent-turns): a definition that says `1` to `4` can't use it (`400`).
- **series** declares up to 10 count, sum or average aggregates grouped by a choice, boolean, text or
  date field. A date group needs a `day`, `week` or `month` bucket; it keeps the latest 12 buckets by
  default, or 1–90 when `last` is set. A series can filter rows with `where` and split into one line
  per choice option or boolean value. The model at `/<name>` is `{"x":[{"key":"2026-11","label":"2026-11"}],"series":[{"key":"","label":"","values":[3]}]}`.
  Choice groups follow their declared option order and labels; boolean groups are false then true;
  text groups keep the 20 most frequent values and combine the rest as `other`. Buckets are days, weeks
  and months of the viewer's calendar ([time zone](#the-viewers-time-zone)) and weeks start Monday. Empty averages are `null`. The server computes series over all records the
  viewer may read, independently of the bounded `/items` list, and reports the `data.series`
  capability in `requires`.
- **requires** lists the catalog **capabilities** the screen needs: `component.<Name>` for
  each component it draws and `function.<name>` for each function it calls. The server works
  it out from the screen and replaces whatever was sent, so a definition can't claim less than
  it uses; the list is in each release, and a client whose catalog lacks one shows that it
  must update. A new component or function is a new capability, and a collection with an
  [attachment field](#photo-attachments) always requires `field.attachment`, and one with a
  [location, signature or barcode field](#location-signature-and-barcode-fields) `field.location`,
  `field.signature` or `field.barcode`, whatever its screens draw.

- **components** is the screen of an app with one, 1–300 A2UI components, one with the ID `root`
  (an app with several has `screens` instead, never both), each
  `{"id", "component", …props}` with only the catalog's components and props
  (`internal/apps/catalog.go`): A2UI's basic catalog without `Image`, `Video`,
  `AudioPlayer` and the `openUrl` function (an app is shared, and a picture from
  elsewhere would tell that server who opens it, and could carry the app's data in its
  address), plus `Stat` (a labelled value), `Chart` (a line, bar or area chart of a declared series, below), `Table` (a sortable table of the records, below), `Calendar` (a month of the records, below), `Kanban` (records as cards in one column per option of a choice field, below), `Markdown` (formatted text from a literal or a
  binding, drawn by the web app's own renderer, which never makes HTML: links show as text
  and are never followed, and images show as links, so an app opens nothing outside),
  `MarkdownInput` (long text written as Markdown into a string field: `{"field": a string field of the collection,
  "label"?, "value": {"path": "/draft/<field>"} (or `/record/<field>` on a screen that shows a record, and refused on any other; any other value,
  a literal, another field's path or a function call, is refused, because the editor writes where it is bound and counts
  against the declared field's limit), "checks"?}`, with a toolbar for bold, italic, a heading, a list, a
  checklist and a link, shortcuts for bold and italic, and a Preview tab drawn like `Markdown`; the field's `max_length`,
  up to 10000, is the limit the server enforces with `app_field_too_long`, and the surface's data model tells the web
  app the limit of such a field as `/_fields/<field>/max_length` so it can count; the text box's own value has every
  line break a plain `\n` (the browser's), and what is saved is that value with its breaks as the stored value had them:
  a value stored with `\r\n` for every one of its line breaks (by another client or the API) is saved with `\r\n` for
  every line break of the edited text, the ones a person typed or pasted too, and any other value (plain breaks, a mix,
  a lone `\r`, none) is saved with `\n`; the style is read from the stored value at each edit, nothing outlives it, so
  a field emptied of its breaks starts again with `\n`; the counter counts what is saved, a `\r\n` as the two
  characters the server counts and a four-byte character as one, and when `\r\n` would take the text over the limit
  while `\n` would not, the edit is saved with `\n`, so no edit that fits is refused; pasting the same visible text over
  a `\r\n` value changes nothing in the text box and so saves nothing, and the stored breaks stay until the next edit; a
  field that is not a string field is refused), `Show` (draws its child while a rule holds,
  [below](#fields-and-rules)), and `PhotoInput` and `Photos` (a photo input and the thumbnails of
  attachments, which upload to and draw from this server's own authenticated routes, never an
  outside address: [Photo attachments](#photo-attachments)), and `LocationInput`, `SignatureInput` and
  `BarcodeInput` ([below](#location-signature-and-barcode-fields)). `Screens`, the host of an app's screens, is the server's own and
  is refused in a definition. Props must have the catalog's types and enum
  values; dynamic values are a literal, a data binding `{"path": …}`, or a call of a
  catalog function returning the right type. Every component referred to must exist, no
  component may contain itself, and every button's event must be one of the app's
  actions. The web app's renderer runs with A2UI's strict validation too, against the
  same catalog.
- **Table** lists the records as a table: `{"id", "component": "Table", "items": {"path": "/items"}, "columns": [{"field", "label"}], "label", "open"?, "sort"?, "dir"?}`.
  `items` is the data binding `/items` (the records the viewer may read, so a table shows no
  one else's) or the list of a data source the app reads, `/_sources/<slot>/<value>` (only a list
  value the slot declares, [data-sources.md](data-sources.md#conversations)): its `columns` and
  `sort` are then fields of that list, not of the collection, it carries no `type`, and it takes no
  `open`, since its rows are not records. `columns` are 1–12 entries, each a `field` (a string, number, boolean, date, time,
  choice or barcode field of the collection, never a photo, signature or location) and its
  `label`, a dynamic string. `label` is the table's caption, which screen readers read. `open`
  names a `navigate` action to a screen with `"record": true`: the first column then holds a button
  that runs the action with the row's `id`, as a `Button`'s event does (the same path: an update's
  `expectedRevision` is added, a conflict is reloaded, an error is shown), so the app needs no
  event of its own for it. `sort` is a field of the same types and `dir` is `asc` (the default) or
  `desc`: how the table starts; people click a column's header to sort by it. Choice fields show
  their labels, dates the viewer's format, numbers their locale's, booleans a translated yes or no,
  and a row with no value comes last whichever way it sorts. The table draws the first 200 rows
  (after sorting) and says how many there are; a filter or paging is not part of it. Each column
  that the server sends to a client carries its field's `type`, added to the surface only, never
  stored in the definition. `app_catalog` describes `Table` and the two kinds of prop it
  introduces: a field's name of given types and an action's name of given kinds.
- **Calendar** places the records on a month by one date field: `{"id", "component": "Calendar", "items": {"path": "/items"}, "date", "time"?, "title", "open"?, "label"}`.
  `items` is the data binding `/items` (the records the viewer may read). `date` is a date field
  (`YYYY-MM-DD`). `time`, when given, is a time field (`HH:MM`): it is shown with the title and
  orders that day's records (a record with no time comes first). `title` is a string, barcode,
  choice or number field; a choice shows the row's label for it and a number the viewer's format. `label` is
  the caption, which screen readers read. `open` names a `navigate` action to a screen with
  `"record": true`: choosing a record runs it with the record's `id`, as a `Button`'s event does.
  The month starts as the viewer's current month. Previous, Next and Today move it, and that
  choice stays in the component, not in the data. Weeks start on the viewer's first day of the
  week, or Monday when the language does not say. A record with no date is not drawn, and the
  calendar says how many. A day shows three records and how many more, which expands that day.
  When the calendar itself is at most 40rem wide it lists the days of the month that have
  records instead of the grid. Month and weekday names follow the viewer's language. A date is
  read from its `YYYY-MM-DD` text, so the time zone never moves it to another day.
  `app_catalog` describes `Calendar`.
- **Kanban** shows the records as cards in columns, one column per option of a choice field:
  `{"id", "component": "Kanban", "items": {"path": "/items"}, "field", "title", "label", "details"?, "move"?, "open"?}`.
  `items` is exactly `/items` (the records the viewer may read). `field` is a choice field: the columns
  follow its options, in that order, with each option's label. A record with no value sits in a column
  shown only while it has records. `title` is a string, number, date, choice or barcode field, drawn
  like a table cell (a choice's label, a date or number in the viewer's format). `details` is 1–3
  more of those lines, the same fields a table column may name, and each one the server sends carries
  its field's `type`, on the surface only. `label` is the board's name, which screen readers read.
  `open` names a `navigate` action to a screen with `"record": true`, and the card is then the way
  in: clicking it, or pressing its title (a button for the keyboard), runs that action with the row's
  `id`, and the move menu on the card does not. `move` names an `update` action. Dragging a card onto a column, or
  choosing one from its **Move to** menu, runs that update with the row's `id` and the choice field set
  to the option (`null` clears it, and the menu leaves that out when the field is required). It is an
  ordinary update: the app's roles, rules, effects and history apply, a conflict is reloaded, and an
  error is shown with the card left where it was. Without `move` the board is read-only. A `move`
  whose action has a `create_payment_link` effect is refused, so dragging never requests a payment.
  Nothing here orders the cards inside a column. Use `app_catalog` with the `kanban` topic for its rules.
- **Chart** draws one value of the data model as a line, bar or area chart: `{"id", "component": "Chart", "data": {"path": "/<series name>"}, "label", "variant"?, "stacked"?, "unit"?}`.
  `data` is the binding of a declared series (`series`, above; or any value of its shape: `{"x": [{"key", "label"}], "series": [{"key", "label", "values"}]}`); `label` is the chart's name, shown as its
  caption and read by screen readers; `variant` is `line` (the default), `bar` or `area`; `stacked`
  puts each series of a bar or area chart on top of the one before it (a running total, a missing
  value adding nothing); `unit` is text that follows the numbers. The chart is plain SVG drawn by the
  web app and has no prop for a colour, a link or a picture: it loads and runs nothing, and what it
  shows from the data (labels, keys, the unit) is text only. Only the first six series are
  drawn, in the label colours of the theme, with a legend; a missing, malformed or empty value draws
  "No data yet". Every number is also in a table that only screen readers reach, with every series
  (up to 24) and up to 120 points; a value that is not a number, or is beyond 10^15, is a gap in the
  drawing and a dash in the table. The server's own keys are translated or formatted for the
  viewer: `true` and `false` as yes and no, `other` as "Other", and day, week and month keys as
  dates. The value axis of a chart whose numbers are all whole (a count, say) has whole-number ticks
  only, though not every whole number is a tick (the ticks of a largest value of 7 are 0, 2, 4, 6
  and 8); an axis from 0 to 1, as for all zeros or a largest value of 1, has the ticks 0 and 1. A
  chart with any fractional number keeps the scale's ordinary ticks, which can be whole or
  fractional. The plot reads left to right in every language. `app_catalog` describes `Chart` and how
  to feed it.
- **Icons**: an `Icon`'s `name` is `{"svgPath": "<path data>"}`, A2UI's own form, and a path is
  the way to give an icon: one SVG path, drawn on a fixed 24 by 24 view box (`0 0 24 24`) and
  filled in the text's colour (nonzero fill). It is written by a model or by whoever edits the app
  and drawn in other people's browsers, so only path data is accepted: it starts with `M` or `m`,
  then holds only the commands `MmLlHhVvCcSsQqTtAaZz`, digits, `+`, `-`, `.`, `e`, `E`, commas
  and spaces, and is 1–2000 characters (a detailed glyph is well under 1,500; the 48 KiB limit on
  the whole definition is what caps how many an app holds). Anything else (a quote, a bracket,
  markup, a URL, a newline, another letter, an empty path, a `svgPath` that isn't text, another key
  beside it) is refused with `app_icon_path`. The web app makes the `<svg>` and `<path>` itself
  and puts the string only in the path's `d` attribute, after checking the same grammar again; it
  never makes markup, a URL, a style or a class from it.

  A `Button`, or a `Modal`'s trigger, is a **control**; its content is followed through the
  `Row`, `Column` and `Card` that lay it out, up to 4 deep. Content **names** the control when it
  holds a `Text` that isn't blank, a path icon with an `accessibility.label`, an icon given by
  name (below), any other component except a `Divider`, a list template, a bound `Text`, or
  anything deeper than 4. A control whose content names nothing and holds path icons is refused
  with `app_icon_label`: give one of its icons an `accessibility.label`, which the web app gives
  the drawn icon and so the control. Beside content that names the control, an icon is
  decoration, hidden from assistive technology unless it has a label.

  An icon given by **name** (`"add"`, `"delete"`, …, A2UI's names) is still accepted, so apps
  saved with one stay valid, but the web app has no drawing for it: no icon font and no icon set.
  Where nothing else names a control, a name in it shows as text, the word, as it always has, so
  the control keeps its size and its name; anywhere else a name draws nothing. A data binding is
  accepted too, and draws only when it holds `{"svgPath"}` with valid path data. A definition
  with a path icon, or an icon bound to data, requires the capability `icon.svg_path`, so a client
  whose renderer doesn't check paths says it must be updated instead of drawing one.

  **What saved before is refused now.** Two kinds of definition that were accepted before icons
  were checked are refused when they are saved again (`PATCH …/apps/{app}`, `update_app`) or published:
  one with a `svgPath` that isn't path data (`app_icon_path`), and one with a control that shows
  only unlabelled path icons (`app_icon_label`). Their live releases keep working as they are (the
  first draws no icon there). A copy (`POST …/apps/{app}/duplicate`) isn't held to the label rule,
  since the copier didn't write it and may not be able to change the source: the copy is made, and
  the rule holds again when someone who edits the copy saves or publishes it. A copy of a
  definition with a `svgPath` that isn't path data is refused (`app_icon_path`), so nothing
  unchecked is stored again; only someone who edits the source can fix it.
- **collection.fields**, at most 50: `name` (a lowercase letter, then up to 39 lowercase
  letters, digits or `_`; not `id`, `items` or `draft`), `type` (`string`, `number`,
  `boolean`, `date`: `YYYY-MM-DD`, `time`: `HH:MM` on a 24-hour clock, `choice`, `attachment`: a
  list of photos, or `location`, `signature` and `barcode`, [below](#location-signature-and-barcode-fields)), `required`,
  `required_when` (a rule), `max_length` (strings: 1–10000, 1000 when left out), `min` and `max`
  (numbers), `options` (a choice's, 1–50 different texts of at most 100 characters), `option_labels` (a choice's:
  `{"<option>": "<label>"}`, each key one of the options and each label 1–100 characters, how a stored
  value reads to people; the data model below says how a screen shows it), `max_files`
  (an attachment field's: 1–10, 1 when left out) and `max_bytes` (each file's size: at most 16 MiB,
  8 MiB when left out; a signature field's: 1 MiB when left out), and `capture`, `format` and `editable`
  (a location's, a barcode's, and a location's or signature's). An attachment field is version 2, and no
  rule can read it; neither can a rule read a location or a signature.
- **actions**, 1–50, map an event name to its `kind`: `insert` adds a row from the
  event's context; `update` changes the fields the context gives of the row whose `id` it
  gives (blank text clears a field); `delete` removes the row whose `id` it gives; `navigate`
  opens a screen (`"screen"`). An insert, update or delete may say `"then"`, a screen to open
  once it has run. An insert or an update may say `"writes"`, the fields it may change (each a
  field of the collection, once, at least one, and never the `sent_at_field` of a `send_message`
  effect, which only that send's completion writes, and which no integration handler's `set` may name either): its context may name no other field
  (`app_action_field_outside_scope`), for every actor, and a public form's inputs must be among them.
  An action without `"writes"` may change any field, as before. A definition promises that a send's
  timestamp is written only by the send when each of its insert and update actions declares `"writes"`.
- An insert or an update may have **effects**, at most 5 (see [Effects](#effects-of-actions)).
- **summaries**, at most 20: `{"kind": "count"}` or `{"kind": "sum", "field": …}` of a
  number field, shown as text; `"where"`, a rule, narrows either to the rows it holds of, and
  `"month_of"`, the name of a date field, to the rows dated in the current calendar month (the viewer's,
  by the server's clock and the [time zone](#the-viewers-time-zone) the client sends; the device's own clock and zone offline). Only a value that is a real date of the
  field counts (`2026-11-31`, or text stored before the field was retyped, is in no month). A
  `"day_of"` instead selects the current day of the viewer's calendar; it cannot be combined with `month_of`. A
  definition that uses `day_of` requires `summary.day_of`. A definition that uses `month_of` requires the capability `summary.month_of`, so a client that
  predates it says it must be updated, instead of showing every month's total as this month's.
- **items_day_of** (optional, version 2) names a date field. A list bound to `/_items_today`
  shows only readable rows dated on the viewer's current day. `/items`, summaries and chart series
  keep their own behavior. Offline, the device supplies the day in its own time zone. This requires
  `data.items_day_of`.
- **contributions** (optional, version 2): what the app offers the platform's [Home page and
  navigation](#home-widgets-and-pins), in versioned slots:
  `{"version": 1, "widgets": […], "pin": {…}}`. `version` is `1` (left out, it is). A widget is
  `{"id", "title", "kind", "size"?, "summaries"?, "screen"?}`: an `id` (like a field's name,
  unique among the app's widgets), a `title` of plain text (1–60 characters, one line, no space
  at either end), a `kind` of `summaries` (1–4 `{"summary": a summary's name, "label": plain
  text of 1–40 characters}`, each summary once), `screen` (`"screen"` names one of the app's
  screens that doesn't show a record, so the app needs `screens`) or `shortcut` (only a title
  that opens the app), and a `size` of `small` (the default), `medium` or `large`. At most 6
  widgets. The `pin` is `{"label": plain text of 1–30 characters, "screen"?: a screen that shows
  no record}`; the app is pinned under its name if it has none. Anything else is refused: an
  unknown slot or key (`400 invalid_json`), a version this server doesn't read, text with control
  characters or a line break, a reference to a summary or screen the app doesn't have, nothing at
  all (`contributions` that offers neither widgets nor a pin). `requires` gains the capability of
  each slot the definition fills, `slot.home_widgets.v1` and `slot.nav_pin.v1` (and, for a
  summaries widget, `component.Column` and `component.Stat`, which draw it), so a client that
  doesn't know a slot asks to be updated instead of drawing it wrongly. A contribution is only
  an offer, plain data: it names no page, address or component of its own, and grants no access.
- The whole definition is at most 48 KiB of JSON.

The data model an app's screen binds to: `/items` is the live rows, each with its `id`, its
revision as `_revision` and the collection's fields; `/draft` is an empty form; each summary is at `/<name>`.
Each item (and `/record`) also has `_labels`, `{"<field>": "<label>"}` for each choice field the row has a value
for: the field's `option_labels` entry for the stored option, or the stored text where it has none. A screen
that shows a choice binds to `_labels/<field>` (`/record/_labels/<field>` on a detail screen), because the field
itself holds the stored option (`"food"`, not `"Food"`); the label changes nothing that is stored, filtered,
sorted or compared by a rule. A definition whose screens bind to a label requires the capability `data.labels`, so
a client that predates labels says it must be updated; a release that only changes labels is not a change of the
collection (rolling back across it is not judged by the rows). The records explorer and a record's history show
labels the same way.
An app with attachment fields also has `/_files/<field>`, `{"max_files", "max_bytes"}`: the limits its
photo input and the signature pad show (a signature field has `max_files` 1).
An app with location, signature or barcode fields also has `/_fields/<field>`: `{"capture"}` (a location's: `"button"`
or `"submit"`), `{"format"}` (a barcode's, `""` for any), and for each `{"required", "editable"}`, which the inputs
follow. A choice field is there too: `{"options": [{"value", "label"}]}` in the field's option order (`label` is the
option's label, or the stored text where none is set), with the same `required` and `editable`.
An app with a `delete` action also has `/_confirm`, the sorted names of its delete actions. The web app asks
"Delete this record?" before it sends one of them, online and offline (the offline copy is also asked from the
downloaded definition's kinds, so a copy made before this key still asks), and sends nothing on Cancel or Escape. The
question is the web app's: the route itself runs a delete it is sent, as before, and a deleted record can be restored
from the Deleted tab.
An app with screens also has `/screen`, the name of the screen shown, and `/record`, the record a
detail screen shows.

#### Screens and navigation

An app has one screen (`components`) or several (`screens` and `entry`):

```json
"screens": [
  {"name": "tasks", "root": "tasks-root", "components": [ … ]},
  {"name": "detail", "root": "detail-root", "record": true, "components": [ … ]}
],
"entry": "tasks",
"actions": {"open_task": {"kind": "navigate", "screen": "detail"},
            "add_task": {"kind": "insert", "then": "tasks"}}
```

At most 12 screens, named like fields, and at most 300 components in all. Each screen has the ID of
its root component (`root` is the server's, for the host that draws the screen `/screen` names).
Every component's ID is unique across the screens, and a component refers only to those of its
own screen. `entry` is the screen the app opens on and can't be a `record` screen: one that shows a
record at `/record`, and is opened with the record's ID. A Button navigates by sending an event
that names a `navigate` action: the event's `context` is `{"id": …}` for a `record` screen and is
left out for any other (the server checks both when the definition is saved, and again on every
action). The answer to the action is two `updateDataModel` messages, `/screen` and `/record`
(the record as an item, read as the caller may read it; `422 app_row_not_found` for one they may
not, or that isn't there): **nothing else in the data model is touched**, so what was typed
into `/draft` is still there when the person comes back. Navigating changes no row, so it is
open to everyone who may open the app, a viewer included; a screen drawn from an older release
is navigated as that release defines it (a release the app doesn't have is answered as for any
action: `404 app_release_not_found` to those who may run actions, a refusal to the others).
Anything else an action answers, in an app with screens, replaces `/items` and the summaries
only (and `/draft`, for an insert); an update also sends `/record` again, a delete empties it,
and `then` opens its screen.

#### Fields and rules

A `time` is `HH:MM` (draw it with a `DateTimeInput` with `enableTime` and not `enableDate`); a
`choice` holds one of its `options` (draw it with a `ChoicePicker`, whose value is a list: one
choice is taken as the choice, none as no value, several are refused). A value outside the options
is `422 app_field_not_option`; a bad time `422 app_field_not_time`.

A **rule** is small, declarative data, never code:

```json
{"field": "category", "op": "eq", "value": "other"}
{"all": [rule, …]}      {"any": [rule, …]}
```

`op` is `eq`, `ne`, `lt`, `lte`, `gt` or `gte`, the last four for number, date and time fields;
the literal is of the field's type (a choice's is one of its options). A field with no value
equals nothing: only `ne` holds for it. Rules nest `all` and `any` at most 3 deep, hold at most
8 rules in a list and 16 parts in all, and are refused (`400`) if they name a field the collection
doesn't declare or a literal that doesn't fit. A field's `required_when` makes it required when
its rule holds of the row, and **the server enforces it on every insert and update**, whichever
release's screen sent it and whether it came from a person or the agent: a missing field is `422
app_field_required_when`. The `Show` component, `{"when": rule, "source": "draft" | "record" | "item",
"child": id}`, draws its child while the rule holds of the form (`/draft`, the default) of
the record a screen shows, or of the current row in a List template. This changes presentation only.

An app's records have no count or size of their own: they are kept in the record store and
count toward the space's and the workspace's [storage quota](quotas.md) (`507` with
`quota_workspace` or `quota_user` beyond; restoring a record needs room for its history entry);
a space holds at most 500 apps.

What is capped, as it stays: a launched app's **screen** is drawn from all of its live rows at
once (its items and summaries are computed in memory), `GET …/records` and `…/records/deleted` answer the 1,000 most
recent, and `list_app_rows` reads every row a page at a time. The data explorer
(`GET …/records/query`) and `query_app_rows` are not bound by those: pages and totals are
computed in the database.

### `GET …/apps`

The space's apps, by name, without definitions: `{"apps": [ … ]}`. Offline apps are left
out unless `?archived=true`, after the others.

### `POST …/apps`

Writers. `{"name": "Expense tracker", "icon"?: "🧾", "definition": { … }}` (a name of 1–100
characters; an icon is [one emoji](#app-icons)). `201` with the app.

### `GET …/apps/{app}`

The app, with its definition.

### `PATCH …/apps/{app}`

Writers. With the `version`: `name` renames it, `icon` sets its [icon](#app-icons) (`""` goes
back to the initials) and `definition` replaces the app's **draft**:
its screen, collection, actions and summaries (these take the design capability, as do the
name and the icon), `archived`
takes it offline (`true`) or restores it (`false`; the publish capability). A new definition is
checked against the catalog, not against the rows, and changes nothing people use: the app
keeps serving its live release until the draft is published. Fields no longer declared stay in
the rows, unseen, and come back if declared again. `200` with the app.

#### App icons

An app's `icon` is one emoji, or `""` to show the initials of its name (the colour still comes
from the name). The server keeps it exactly as sent, never trimmed, at most 32 bytes and 8
characters, and it is one emoji sequence and nothing else: a pictograph (Unicode's
`Extended_Pictographic`) with an optional emoji variation selector or skin tone, such pictographs
joined by U+200D (a family, a person with a profession), a pair of regional indicators (a flag), a
keycap (`1️⃣`, `#️⃣`, `*️⃣`) or a flag in tag characters (England, Scotland, Wales). A space,
a control or invisible character anywhere (U+200B, U+202E, a byte order mark, a lone U+200D),
several emoji, or a letter is `400 app_icon_invalid`, as is anything else. The web app's picker
holds the same rule, with the same table of pictographs (`web/src/apps/pictographs.ts`, never the
browser's own Unicode data, which differs between versions), and `internal/apps/testdata/app_icons.json`
is the table and the list of values that both test. An icon of joined pictographs the system has no
single glyph for is wider than its avatar, so the avatar clips it. Changing it needs the design capability, bumps the app's
`version` and records no audit event. The agent's `create_app` and `update_app` take it too, a
copy of an app keeps it, and Home's items (`app_icon`, left out when empty) and its available
apps (`icon`) carry it.

### `POST …/apps/{app}/move`

Writers of both spaces, with the design capability in the app. Its role assignments stay
behind: they were set for the old space's members, so the moved app is unrestricted until
roles are set in the new space. `{"version": 1, "space_id": 7}`: moves the app, with its rows,
to another space of the workspace the caller may write (`404` for one they can't read or
of another workspace, `403` for one they may only read). `200` with the app. The app's
[attachments](#photo-attachments) go with it: their files are copied to the new space's directory
after the move, and are read from wherever they are meanwhile.

### Templates and copies

Starting an app from a template, and copying an app, make a **new, independent app** in a space
the caller may write, whose **draft** is a copy of a definition. Nothing else is copied: not a
record, an attachment, a record's history, an effect's queued or finished work, a release, a Home
placement or default, a role assignment of the source, a membership or a secret (a definition
holds none). The new app is a draft until someone with the publish capability publishes it, the
ordinary way (so the audience panel is shown first), and installing the same template twice makes
two apps that share nothing. [docs/templates.md](templates.md) describes the three that come
with the server.

An effect whose board is not chosen yet (`space_id` and `board_id` both absent on a `create_card`,
a `create_document` or a board or document `open_route`) is allowed in a draft, shown by the
app's `needs_board: true` (told to callers who may design or publish), and refused when
publishing (`400 app_effect_target_unset`). Half a target (a space with no board) is refused as
always.

#### `GET /api/workspaces/{workspace}/app-templates`

Members. `{"templates": [{"id", "version", "name", "icon"?, "description", "recommended_space":
"private"|"shared", "needs_board", "captures": ["attachment"|"location"|"signature"|"barcode"],
"roles"?: {"installer": […], "members"?: […]}, "widgets": ["…"]}]}`. The templates are the
server's own and the same for everyone. The optional `icon` is the default artwork for a new
draft. The `captures` are the kinds of field that use the phone's
camera, position, a signature pad or a scanner.

#### `GET /api/workspaces/{workspace}/app-gallery`

Members. The apps of the signed gallery catalog this server stores ([docs/gallery.md](gallery.md)),
as summaries: `{"apps": [{"id", "version", "name", "description", "recommended_space", "categories":
["…"], "needs_board", "captures": […], "roles"?: {…}, "widgets": […], "integrations": ["payments"]}],
"status": "off"|"ok"|"stale"|"error", "sequence", "fetched_at": …|null, "expires_at": …|null,
"last_error"?: "gallery_…"}`. The fields of an app are those of an app template, plus
`categories` (the catalog's) and `integrations` (the kinds of outside service the app will ask an
admin to approve). The catalog belongs to the server, so every workspace lists the same apps.
Each app also has the workspace’s `votes` count, the caller’s `voted` boolean and, when
the caller can vote or withdraw a vote, an opaque `vote_revision`. Apps with more votes come first,
with ties in ID order. No voter list is returned.
The request reads what is stored and never contacts the gallery, and nothing is installed. A reply
is always one catalog's state with that catalog's apps: when the catalog is replaced during each
of four reads, the answer is `503 gallery_listing_changing` with `Retry-After: 1`, never a mix.

`status` is `off` when the server has no gallery (`apps` is empty), `ok` when a catalog is stored,
has not expired and the last refresh worked, `error` when the last refresh failed and nothing is
stored, and `stale` otherwise: nothing stored yet, the stored catalog has expired, or the last
refresh failed over a stored one (its apps are still listed). `last_error` is one of the gallery's
codes (`gallery_unreachable`, `gallery_signature_invalid`, `gallery_catalog_invalid`,
`gallery_rollback`, `gallery_expired`, `gallery_app_invalid`) and only the operator receives it; it
goes away with the next refresh that works.

#### `PUT /api/workspaces/{workspace}/app-gallery/{app}/vote`

Browser session members only. Send `{"voted":true,"revision":"…"}` using the app’s
`vote_revision` from the current listing, or send false to remove the vote. Repeating
the request leaves the same result (204). Casting a vote with an expired or replaced
catalog, unrecognized publisher, missing app or stale revision returns
`404 app_gallery_not_found`. A member can withdraw their own vote with a previous
revision for the same source and app. An expired listing from a trusted source
offers this option only to members who voted.
Votes belong to one workspace, member, gallery address, signing key and app ID. A vote
survives a new version from that source. Leaving the workspace removes it.

#### `POST /api/workspaces/{workspace}/app-gallery/refresh`

The server's operator only (`403 operator_only` for anyone else), a session, no body. Fetches the
catalog now, with every check of [docs/gallery.md](gallery.md), and answers `200` with the same
reply as the listing. One refresh runs at a time, the scheduled one included: another asked while
it runs is `409 gallery_refresh_running` and fetches nothing. `409 gallery_off` without a gallery.
A refusal is `502 gallery_unreachable` or `422` with `gallery_signature_invalid`,
`gallery_catalog_invalid`, `gallery_rollback`, `gallery_expired` or `gallery_app_invalid`, and the
stored catalog stays. Each refresh that works is one [audit event](audit.md), `app_gallery_refreshed`
with the catalog's `sequence`, written in the transaction that stores the result; a refused or
failed one records none.

#### `POST /api/workspaces/{workspace}/spaces/{space}/app-templates/{template}/install`

Writers of the space. `{"name"?, "board"?: {"space_id", "board_id"}}`: installs the template as a
new app in the space (`201` with the app, a draft). `board` is required when the template
`needs_board` and refused (`400 app_template_board`) when it doesn't: it must be a board the
caller may write, in a space of the same workspace (`400 app_effect_target` otherwise, and
nothing is made). `404` for an unknown template, for a space the caller can't read or of another
workspace; `403` for one they may only read.

If the template has `roles` and the space is shared, the app is made with its first role
assignments in the same transaction: the installer holds `roles.installer`, and every other member
without roles of their own `roles.members`, so the app is restricted from its first moment (for
the equipment checkout: members read and change their own records, the installer reads all). In a
private space there is nothing to restrict and no roles are made.

#### `POST /api/workspaces/{workspace}/spaces/{space}/app-gallery/{app}/install`

Installs a gallery app as a draft with the same request, access, board and role rules as a
bundled template. A missing app or an expired catalog returns `404 app_gallery_not_found`. The stored
template is validated again on installation; records and integration approvals are never copied.

#### `GET …/apps/{app}/gallery-update`

A browser session with space write access and app design permission. Only gallery installs
have this comparison. Other apps return `404`. The reply has `draft_version`, `status`,
`installed` when known, `available` for a verified upgrade, and `changes` (possibly empty).

- `unknown_base` means the original file, its identity or its integrity could not be verified.
- `unavailable` covers a missing, expired or changed gallery, a failed file check, a downgrade,
  or a replacement at the same version.
- `current` means the catalog still lists the exact file that was installed.
- `available` compares a higher app version from a newer signed catalog with the installation
  and the current draft. Each change gives a `path`, `operation` (`add`, `change` or `remove`),
  `conflict` for a different local edit, `review` for a protected section, and optionally
  `proposed`, a short JSON value from the new template. Paths identify screens and fields
  by name and components by ID, with JSON Pointer escaping. They are for display.
  Use `?details=1` to include complete proposed JSON from the signed template, including
  protected sections. This never includes local values. The opaque `revision` binds the
  preview to this app, draft version, installed base and verified catalog file.

#### `POST …/apps/{app}/gallery-update`

The same session and permissions. Send `{"revision":"…","confirm":true,"choices":["gallery","local"]}`
with one choice per preview change, in order. Use `gallery` to apply that change or `local`
to keep the current value. Only the server builds the merged definition. A missing confirmation,
obsolete revision, archived app or unavailable update returns `409 app_changed`. Invalid combinations
fail normal draft validation. Success returns the updated app and advances its origin and
comparison base in the same transaction. No release, role or approval is created.

#### `GET …/apps/{app}/gallery-submission-preview`

The same session and permissions, for any app. Returns `draft_version`, the number of
unsupported fields in `omitted`, and a `template` JSON string when the draft has at least
one supported field. The template is a new generic entry form, built only from supported
field types and required flags. Both previews run locally. Neither saves, publishes,
contacts a gallery nor sends anything to an agent. See [gallery previews](gallery.md#previewing-app-changes).

A submittable preview includes a `revision` and `package` with the gallery ID, version,
catalog entry, installation guide and base64 SVG images. While an earlier submission
is pending, `pending` is true and no revision is offered.

#### `POST …/apps/{app}/gallery-submissions`

Same browser session and design permission. Send only `{"revision":"…","confirm":true}`.
The server rebuilds the copy and checks the preview in the write transaction. A stale
draft, missing confirmation, archived app or existing pending copy returns `409 app_changed`.
A member may have at most five submissions waiting in a workspace, across all their apps:
another returns `409 gallery_reviews_full` with `max`.
Success returns 204. No files or user-supplied manifest are accepted.

#### `GET /api/workspaces/{workspace}/gallery-reviews`

Session members see their own submitted app copies. Server operators who administer this
workspace see all submissions here. The reply has `reviews` (up to ten newest first,
each with `id`, `mine`, `state`, `message` and the sanitized `submission`) and `more`.
Use `?before=<last id>` for older submissions.

#### `POST /api/workspaces/{workspace}/gallery-reviews/{review}`

An operator administering this workspace decides another member’s pending submission.
Send `state` (`approved` or `refused`), a nonblank `message` up to 500 characters and, for
approval, `checked: true` after reviewing the checklist. The decision, audit event and
author’s inbox notice commit together (204). Own, missing and decided submissions return 404.

#### `GET /api/workspaces/{workspace}/gallery-reviews/{review}/package`

Same operator permission. Download an approved ZIP for [offline signing](gallery.md#local-app-review).
A missing or unapproved submission returns 404. No review route writes to the signed catalog.

#### `POST …/apps/{app}/duplicate`

Anyone who may view the app (a space reader included), copying into a space they write.
`{"name"?, "space_id"?, "source"?: "live"|"draft"}`: `space_id` is the copy's space (the app's own
if left out; `404` for one they can't read or of another workspace, `403` for one they may only
read); `source` is the definition copied: the live release (`409 app_not_published` if there is
none) or the draft, which only callers who may design or publish can read (`403 app_forbidden` for
the others). Left out, it is the draft for those and the live release for everyone else. `201` with
the new app, with no records and unrestricted: the copy can't carry the source's data or its grants
(the space's own rules decide), and its creator gets the roles the creator of any new app gets. An
effect aimed at a space of another workspace is always cleared, whatever the copier may write. An effect whose target the copier can't
write (or read, for a route) has its target cleared and must be chosen again before publishing
(`needs_board`); the ones they can use are kept. An app the caller holds no role in is `404`, as
everywhere.

#### `POST …/apps/{app}/effect-board`

Callers who may design the app. `{"version", "space_id", "board_id"}`: gives every effect of the
draft that has no board chosen the board, which the caller must be able to write (`400
app_effect_target`; `400` if no effect waits for one). `200` with the app, as a change of the
draft is (`409 app_changed` with the current app if it moved).

### Reminders of records

An app may remind **the person who created a record** at a date, and optionally a time, the record
holds: a "Pay rent" record dated the 5th at 09:00 arrives in their inbox, as a push and, if they
chose, by email ([notifications](#notifications)). A definition of version 3 declares at most 3 in
the top-level `reminders` list, strictly checked when saved (an unknown key, a field that isn't of
the right type or a hole that isn't a field refuses the definition, `400`), and its release
requires the capability `app.reminders`:

```json
"reminders": [{"name": "due", "date": "due_on", "time": "due_at", "at": "09:00",
               "title": "Pay {{title}}", "where": {"field": "status", "op": "ne", "value": "done"}}]
```

- `name` is unique in the app. `date` names a date field and `time`, optionally, a time field; `at`
  is the time of day, `HH:MM`, used when there is no `time` field or a record leaves it empty
  (`09:00` when left out). The time is on the wall clock of the creator's own time zone
  ([time zone](#get-apime)).
- `title` is a template, like an effect's: `{{field}}` is a field of the collection and `{{id}}`
  the record's number, and nothing more. It is filled when the notification is read, never when it
  is made, so an edit of the record is what the person sees.
- `where` is a rule over the record: it is reminded only while it holds.

The server schedules one job for each record and reminder on the live release, in the transaction
of every change that matters: an insert, an update, a delete, a restore, an integration's write, a
new release or rollback, an app archived or restored or moved to another space, a member added back
to a space, and a change of the creator's time zone. A new time that is already past, a record
that was deleted, a `where` that no longer holds, a creator who may no longer read the record or an
archived app has no job. A job already waiting for a time that hasn't changed is kept, even once
that time has passed, so a reminder that runs a little late (the worker was busy, or the app moved
to a space the creator reads) is still delivered. The job holds only IDs (the app, the record and the reminder's name), and the handler checks
everything again when it runs: the creator's access to the space and the app (a creator who may no
longer read records is not told, and the job ends), the live release (a reminder it no longer has
does nothing), the record and its `where`, and the time (a job that is early for a changed time
moves itself). A reminder is made once for each time, however often the job is tried.

A person has at most 1,000 jobs waiting or running. A sync of a whole app first cancels the jobs of
records that stopped qualifying and places new ones as it goes, and it tries again at the end the
records it had no slot for, so a reminder that stops qualifying never holds the slot of one that
starts to. A reminder that still finds the person at the limit is not left alone: the sync records
that the person's app waits (in a foreground sync as well as in each batch of the job that works off
a grant change's or an account enable's re-sync). One job of the server sweeps those waits every 15
minutes and syncs each waiting app again, with every check a sync makes (their access to each
record, a disabled account, the live release), so a reminder is placed once a slot is free, with no
change to its record, and never twice. The sweep is not a job of the person who is waiting: it is
not counted in the pool of their server jobs, and it is not removed when they leave a workspace, so
a wait in a workspace they still belong to is still read on the next pass. A reminder whose time
has passed by the time a slot is free is not sent late. What waits is kept for each person,
workspace and app, apart from the job, and that is all the sweep knows of what is owed: every
pass reads it again inside the transaction of each app, syncs that app and removes its wait in the
same transaction only if nothing of it still waits, so a try that fails or runs out of time
starts again where the waits are, and a wait recorded while a pass runs is never removed by it. A
pass whose claim was taken over writes nothing. A failure of one app is logged and never ends the
pass or uses up its tries, and the next interval reads what still waits, including a wait that was
recorded while the pass ran. A wait of a disabled account is left as it is, however
late the account was disabled (the sweep checks again in every transaction, so it never cancels or
places a reminder of a disabled account), and the next pass after the account is enabled places it
if it still waits. When a person reads a
reminder, its text is read from the app's current space, wherever the app has moved to, and is shown
only if the record still has a valid date and the creator may still read the app there.

Only the creator is reminded, never someone else the record is about, and a push, an email and the
inbox never carry the record's text beyond what the inbox shows its own recipient when they read
it. A reminder doesn't repeat.

### Schedules of an app

An app may run one of its `insert` actions on a calendar, with the values it declares, while
nobody has the app open. A release declares up to 5 schedules in the top-level `schedules` block
of its definition (version 4, strictly checked when saved; the release then `requires`
`app.schedules`):

```json
"schedules": {"daily_checkin": {"action": "add_checkin",
  "calendar": {"days": ["mon", "tue", "wed", "thu", "fri"], "at": "09:00", "time_zone": "Europe/Lisbon"},
  "values": {"status": "open"}, "today_fields": ["date"]}}
```

- The `action` is an `insert` action. `values` name fields of the collection with a value of the
  field's type, `today_fields` name `date` fields that get the day of the run in the calendar's
  zone (`YYYY-MM-DD`); an attachment, a signature or a location can't be set, because only a
  person can capture one. The record the schedule would insert must pass the collection's checks
  (required fields and rules) when the definition is saved, with the day of its next run in the
  calendar's zone in the `today_fields`, so a rule that depends on the date is checked as the run
  will meet it. A `today_fields` entry is named once and is not also in `values`. Publishing and
  rolling back check the record for the run the job will actually do, and only that run, not
  the day after today: the day of a missed run that is kept, or of the next one on the calendar,
  and a release whose rules that record breaks is refused with `400`. The `calendar` is the scheduler's
  ([architecture.md](architecture.md#scheduled-work)), a time or an interval of at least an hour,
  with a time zone that is always named.
- **It runs as one person, with their rights at the time of every run.** The runner is the person
  who published the release that declares the schedule, or who rolled back to it. A run is the
  runner's own `insert` action: the record is theirs in the history, and nobody else, the agent
  and the server included, becomes the actor. Each run checks again that the runner can still
  read the space, is not disabled (a disabled person's runs wait until they are enabled, at any
  moment, even after the scheduler checked them), and can submit to the app, which needs write
  access to the space, in the same transaction that inserts, and before the run's receipt is
  honoured: a person who can no longer submit never has an occurrence counted as done. The same
  transaction also checks that the run still holds its claim: a run
  whose claim was cancelled (the schedule was dropped, the app archived or moved, the person
  left) writes nothing. A person who lost the space, the workspace, write access or the right to
  submit stops the schedule: the run inserts nothing, the job ends, the schedule's `last_error` is
  `access` and, if they are still in the workspace, they get an `app_schedule_failed`
  notification. Publishing again, or a rollback, plans it again for whoever does it. A job whose
  app was archived, unpublished or moved since it was planned, or whose schedule is gone or
  belongs to someone else, is stale, not a loss of access: it ends normally, writes nothing and
  tells no one. A run that can't insert because the collection is full or the record no longer
  fits notes `full` or `invalid` the same way, and the next occurrence still runs.
- **Once per occurrence.** A run's operation key comes from the job's occurrence, so a retry, a
  restart or a lease taken again inserts one record, even if the release was published again
  in between. Only a receipt the scheduler wrote for that occurrence counts: an ordinary action
  that used the same operation key is a different request, and the run is noted as `invalid`
  with the next occurrence still planned; the record and the next occurrence are written in one transaction, which checks the
  job's lease still holds. A server that was off runs the missed
  occurrence once and then the next one on the calendar.
- **The jobs follow the app.** Publishing and rolling back plan the jobs of the release now live
  and cancel those it no longer declares; archiving cancels them and restoring plans them again for
  the same runner, whether or not they are disabled just then (a disabled runner's job waits); moving the app plans them in its new space, or cancels them when the runner
  isn't a member of it, a disabled runner included. Removing the app removes its jobs. A person added back to a space doesn't revive
  a schedule that ended: publishing again does. The job's payload holds the app's ID and the
  schedule's name only; the values stay in the release.
- Schedules use only their runner's rights, so they record no audit event of their own.
- **Pausing.** A person who may publish the app can pause a schedule and resume it without a new
  release. A paused schedule keeps its row (its name, its runner and how its last run ended) and
  has no job. Nothing but resuming plans it again: publishing again, rolling back, archiving and
  restoring, and moving the app all leave it paused (a release that no longer declares it removes
  it, pause and all). A run that was already claimed when the pause came inserts nothing, because
  the pause cancels its job in the same transaction that records it.

`GET /api/workspaces/{workspace}/spaces/{space}/apps/{app}/schedules` lists the schedules of the
**live** release, for anyone who may open the app, in name order: `{"schedules": [{"name", "action",
"calendar", "runner"?, "next_run_at"?, "last_run_at"?, "paused_at"?, "last_error"?}]}`. The
`calendar` is the release's, as in the definition. `next_run_at` is when the job is due, and is
absent while the schedule is paused, archived or has no runner. `last_error` is `access`,
`invalid`, `full` or `limit` (a short code, never text) and stays until the next run
settles or the schedule is resumed. The release's `values` are never in the reply, and `runner`,
the person it runs as, is given only to those who may design or publish the app. A session is
needed: an access token gets `403 token_refused`.

`POST …/apps/{app}/schedules/{name}/pause` and `…/resume`, both with `{}`, need the right to
publish the app (`403 app_forbidden` otherwise, `404` to anyone who can't open the app), and
answer `200` with the schedule as the list shows it, or `404 app_schedule_not_found` when the live
release doesn't declare that name. Pausing a paused schedule, or resuming one that isn't paused,
changes nothing. **Resuming makes the caller the runner**: the job is planned as them, with the
checks a publish makes (they must be able to submit to the app, `403 app_forbidden`, and the
record it would insert must pass the collection's checks, `400`), and the last error is cleared.
Pausing and resuming record no audit event, like publishing.

### Integrations of an app

An app may use an outside service, starting with payments, without ever naming one. It declares a
**slot** of a **kind** in the top-level `integrations` block of its definition (version 3, strictly
checked when saved), and an effect and the slot's handlers refer to it by name. A definition holds
no provider, no URL, no redirect, no header, no secret, no integration id and no limit: a key that
isn't one of the format's refuses the definition (`400`). Which account stands behind the slot is a
workspace admin's choice, made when they approve the app's contract. See
[integrations.md](integrations.md).

```json
"integrations": {"payments": {"kind": "payments", "on": {
  "payment.succeeded": {"only_if": {"field": "status", "op": "eq", "value": "sent"},
                        "set": {"status": {"value": "paid"}, "paid_at": {"from": "occurred_at"}}},
  "payment.expired":   {"set": {"status": {"value": "sent"}}}}}},
"actions": {"send": {"kind": "update", "effects": [{"kind": "create_payment_link", "integration": "payments",
  "amount_field": "total", "currency": "EUR", "description": "Invoice {{number}}",
  "url_field": "pay_url", "id_field": "payment_id"}]}}
```

- A slot's name is a lowercase letter, then up to 39 lowercase letters, digits or `_`; at most 4
  slots. `kind` is `payments` or `messages`. Every slot is used: by an effect, or by a handler.
  An effect can name a slot of kind `payments` only.
- `on` maps an event of the kind to a handler. For `payments` the events are `payment.succeeded`,
  `payment.expired`, `payment.failed` and `payment.refunded`. For `messages` the only event is
  `message.received`, and it has no `only_if`: a message creates the record, so there is nothing
  to test yet. A handler's `set` names 1 to 10 fields. A field is set to `{"value": …}`, a literal of its type (a choice's is
  one of its options), or `{"from": …}`; a set has exactly
  one of the two keys (never both, never a `null` value or `from`, never an empty `from`), and a literal is never
  blank. A payments source is one of `occurred_at`, `paid_at`, `amount`, `currency`,
  `receipt_url` and `payment_id`, which the server takes from the verified event; a source must be one the event has (`paid_at` and `receipt_url` only for `payment.succeeded`
  and `payment.refunded`) and the field must be able to hold it (a date, a number, a string long
  enough: 2048 characters for a link, 255 for an id; a choice for `currency` must offer every
  currency the slot's payment links ask in). A messages source is one of `channel` (a string of at
  least 16 characters, or a choice whose options are among `email`, `whatsapp` and `instagram`),
  `from_address` (a string of at least 320), `from_name` (a string of at least 200), `subject` (a
  string of at least 998), `body` (a string; text longer than the field's `max_length` is cut on a
  character boundary, and the contract lists that length), `thread_key` (a string of at least 255),
  `received_at` and `occurred_at` (a date, or a string of at least 40) and `attachment_count` (a
  number). Only plain fields are written: never an attachment, location, signature or barcode field.

```json
"integrations": {"inbox": {"kind": "messages", "on": {
  "message.received": {"set": {
    "sender": {"from": "from_address"},
    "body": {"from": "body"},
    "status": {"value": "new"}}}}}}
```

- `create_payment_link` takes `integration` (a slot of kind `payments`), `amount_field` (a number
  field), `currency` (a code from the server's closed list) or `currency_field` (a choice field whose
  options are all codes), `description` (a template, at most 400 characters), and two different string
  fields, `url_field` and `id_field`, that the link and its id are written to. The release needs the
  capability `effect.create_payment_link`. When an action runs the effect makes a payment link
  through the approved integration ([Payment links](#payment-links)).

**The contract.** From the draft the server works out, for each slot, a **contract**: the kind, the
operations the app asks for (`receive` for a messages slot, and no fields sent out), the record fields it sends out (names only), the currencies, the events
it handles, for each field the integration may write the literals and the sources it may write, the
`only_if` rules, `links` (each `create_payment_link` effect: its action, amount field, the fields its description names,
currency or currency field and its options, the fields written, and its `when`), `handlers`, each event's
writes field by field, which bind a write to its event (moving a value from one event to another is
another contract), and `truncates` for a messages slot (each text field that may be cut, with the
length that is kept). It holds no wording: changing the text of a `description` without changing the
fields it names needs no new approval. It is
never sent by a client. Its **hash** (SHA-256, hex, of the contract's JSON, whose lists are sorted)
names it. Changing what is sent out, what may be written, a written field's length, or when, changes the hash.

#### `GET …/apps/{app}/integrations`

Callers who may design or publish the app (`403 app_forbidden` otherwise; `404` for a space or app
they can't read). The draft's slots:

```json
{"slots": [{"slot": "payments", "kind": "payments", "contract": {…}, "contract_hash": "…",
  "status": "none", "approval_id": null, "integration": null,
  "live": {"contract_hash": "…", "status": "approved", "usable": true}}]}
```

`status` is that of the approval of the draft's contract: `none`, `requested`, `approved`,
`rejected` or `revoked`. `integration` (`id`, `name`, `display_name`, `usable`) is what an approved slot
is bound to. `live` is how the live release's contract stands (it is `null` if the live release
doesn't declare the slot) and `usable` is whether it may use the integration now: approved, the
integration switched on, the space allowed.

#### `POST …/apps/{app}/integrations/{slot}/request`

Callers who may publish the app. `{"contract_hash"}`: asks for the approval of the draft's contract
for the slot, naming the hash they read. `404 app_integration_slot_unknown` if the draft doesn't
declare the slot; `409 app_integration_contract_changed` if the draft's contract is no longer that
hash. Asking again for a contract that is waiting or approved returns that request; a waiting request also tells any current admin who has not yet been notified. For one that was
turned down or revoked, it asks anew: a new request, with a new `id` and its own place in the queue
(the old one keeps its decision, and a decision on its id never reaches the new one). `200` with the
approval (below). A request response includes `admins_notified: true` when at least one enabled admin has an inbox notification; it is omitted otherwise. Notifications contain a reference and are rendered again against current admin access. Push and email carry no app records; email follows each recipient’s notification choices.

#### `GET /api/workspaces/{workspace}/approval-count`

Admin only, session only. Returns `{"count": 2}`, the number of requested integration and data-source approvals in this workspace. Decisions and deletion of an app remove its requests from the count.

#### `GET /api/workspaces/{workspace}/integration-approvals`

Admin only, session only (an access token is refused). A page of the workspace's queue, newest first,
at most 200: `{"approvals": [approval, …], "next_cursor": null}`. `?status=` is `requested` (the
default), `approved`, `rejected`, `revoked` or `all`. When there are older requests, `next_cursor` is
a string and `?cursor=` with it asks for the next page (a `cursor` that isn't one is `400`). An
approval is

```json
{"id": 4, "app_id": 9, "app_name": "Invoices", "space_id": 3, "space_name": "Team", "space_kind": "shared",
 "slot": "payments", "kind": "payments", "contract": {…}, "contract_hash": "…", "status": "requested",
 "live": false, "integration": null, "space_grant": "none", "requested_by": {…}, "requested_at": "…", "decided_by": null, "decided_at": null}
```

It holds what the requester submitted and the names of the app and its space: the contract, which
includes the handlers' literals and rules the definition gives it (an admin sees that the app sets
`status` to `"paid"`), but **not the rest of the definition and none of its records**, so an app in
a private space, which an admin can't open, is approved the same way. `live` says the contract is the live release's.
`space_grant` says, for the approval's own space and the integration it is bound to now, whether the
space has a grant and who made it: `"approval"` (the approval allowed the space, so it ends with the last
approval that needs it), `"settings"` (an admin allowed it in the integration's settings, which an
approval never takes away) or `"none"` (no integration is bound, or its space isn't allowed). It is the
one fact the queue holds about a space an admin can't open, and it says nothing of any other space, which
is how the admin's screen warns that revoking ends a grant it can't list.

#### `POST /api/workspaces/{workspace}/integration-approvals/{approval}/approve`

Admin only. `{"integration_id", "allow_space"?}`: binds the slot to an integration of the workspace
for this contract. The integration must not be another workspace's or unknown (`404
integration_not_found`), its provider must do the slot's kind (`422 app_integration_kind_mismatch`),
be switched on (`409 app_integration_disabled`) and be allowed in the app's space
(`409 app_integration_space_not_allowed`), unless `allow_space` is `true`, which also allows it there:
an admin can't open another person's private space to allow it, and approving that app's request is
how they consent to its use there (the space is the one the request is in, never another). The
space stays allowed only while an approval needs it: when the last approval of an integration in that
space is revoked (or its app moves or is deleted), the space it allowed goes with it, which an admin
who can't see the space couldn't do themselves. A space an admin allowed in the integration's settings
is never taken away by an approval. `409
app_integration_not_pending` unless the request is waiting. `200` with the approval.

#### `POST /api/workspaces/{workspace}/integration-approvals/{approval}/reject`

Admin only, body `{}`. Turns a waiting request down (`409 app_integration_not_pending` otherwise). The
publisher can ask again. `200` with the approval.

#### `POST /api/workspaces/{workspace}/integration-approvals/{approval}/revoke`

Admin only, body `{}`. Withdraws an approval (`409 app_integration_not_approved` unless it is one):
the app stops using the integration at once, and can't be published or rolled back to with that
contract until it is approved again. `200` with the approval. An approval of another workspace is
`404 app_integration_approval_not_found` whoever asks.

An approval is asked for only for the **draft's** contract. To get a revoked contract of an earlier
release approved again, so that the app can roll back to it, the publisher reads and keeps the
current draft, replaces the draft (`PATCH` with `definition`) with that release's definition from
`GET …/apps/{app}/releases/{release}`, asks for the approval and has an admin approve it, rolls back
to the release, and writes the kept draft back with `PATCH`. A rollback leaves the draft as it
is, so without the first step the draft is lost. Every `PATCH` names the `version` the last reply
gave, so the write-back names the one the replacement's reply gave: if it is refused with `409
app_changed`, another builder saved an edit to the draft meanwhile, and the publisher reads the draft
again and merges that edit into the kept one before writing it back, never over it.

**The gate.** Publishing and rolling back are refused (`409 app_integration_unapproved`, `slot`) unless
every slot of the release that would become live has an approval of its contract's hash whose
integration is switched on and allowed in the app's space. A rollback is checked for the contract of
the release it returns to, which may never have been approved or may have been revoked since. The
code that uses an integration for the app asks again each time it acts, so revoking, switching the
integration off and taking the space away stop the app's use of the integration at once; the app stays online.

**Copies, templates and moves.** Approvals belong to an app, not to a definition: a duplicate and an
installed template carry the slots and no approval, so they can't be published until their own
contract is approved. Moving an app to another space deletes its approvals. All changes are in
the [audit log](audit.md): `app_integration_requested`, `_approved`, `_rejected` and `_revoked`, which
name the app and the integration, never the slot's name or any record.

### Agent consent of an app

A live action can send `"require_agent_consent": true` to ask for consent before
committing a record change that queues an applicable agent effect. If the person has
no grant, the server returns `422 app_agent_no_consent` and rolls back the action.
An action whose agent effect condition is false can still save the record.

An app's agent turns (the `run_agent` effect of a later release) run with nobody to answer a
prompt, so they start only for a person who said yes, for that app, and chose the model. The
consent is one row per app and person: nobody reads or changes another person's, and a copy of an
app, a deleted app or a deleted account carries none over.

`GET /api/workspaces/{workspace}/spaces/{space}/apps/{app}/agent-consent` answers `200` with the
caller's own: `{"granted", "provider", "model_id", "granted_at"}` (`granted` false, empty strings
and `null` when there is none). `PUT` with `{"provider", "model_id"}` records or replaces it and
answers the same; `DELETE` removes it (`204`, also when there was none). All three need a session (an
access token gets `403 token_refused`, so an agent can't grant itself) and the same `404` on all three
methods to anyone who can't open the app, whatever their role in the space. `PUT` also needs write
access to the space (`403 space_read_only`, or `space_archived`, for a person who may open the app but
not write), and that person may still `DELETE`.

The model must be one the caller may use: `400 bad_request` for a malformed name (a `provider` or
`model_id` that is empty, has whitespace or control characters, or is over 100 and 200 characters
long), `400 model_unknown` for a provider of another person or another workspace, and
`400 app_agent_model_cli` for a CLI login's provider (`cli-claude`,
`cli-codex`, `cli-grok`), since a subscription login is for one person's own use and a CLI turn
needs someone to answer its permission prompts. A grant and a revoke that removed a row record
`app_agent_consent_granted` and `app_agent_consent_revoked` ([audit](audit.md)); a refused request
records nothing.

### Data sources of an app

An app may show data that is not its own records, starting with the viewer's own storage use. It
declares a **slot** of a **kind** in the top-level `data_sources` block of its definition (version 3,
strictly checked when saved, at most 4 slots) and which of the kind's values it reads:

```json
"data_sources": {"usage": {"kind": "storage_usage", "read": ["used_mb", "quota_mb", "used_percent"]}}
```

`kind` is `storage_usage`, whose values are `used_bytes`, `quota_bytes` (`0` is unlimited),
`used_mb` and `quota_mb` (one decimal) and `used_percent` (absent when unlimited); `conversations`, the viewer's own conversations with the agent: `recent` (a list of the 20 latest not
archived, each `{"id", "title", "updated_at", "created_at"}`), `count_open`, `count_archived` and
`by_day` (a series of those created over the last 30 UTC days; [data-sources.md](data-sources.md#conversations)), or
`ai_usage`, the viewer's own AI use: `tokens_by_day` (a series of the last 30 UTC days with the lines `input` and
`output`), `tokens_today`, `tokens_30_days`, `limit_5h_percent`, `limit_week_percent` and `limit_resets_at`
([data-sources.md](data-sources.md#ai-usage); the three limit values are the viewer's own CLI accounts' and a request with an access token never gets them), or
`host_metrics`, whose values are listed in [data-sources.md](data-sources.md#host-metrics);
`read` is 1 to 16 of them, each once. A definition with a slot requires the capability `data.sources`. Data sources
are read-only. A kind's scope says whose data it is: `storage_usage`, `conversations` and `ai_usage` are the
**viewer's own**; `host_metrics` (the server's CPU, memory, disk and network over the last hour, numbers and
series only: [data-sources.md](data-sources.md#host-metrics)) is `operator`: only the server's operator, an
admin of the setup workspace, can approve it (`403 operator_only` for any other admin, whose reject and
revoke still work) and only the operator is given its values, the rest, and any request with an access token,
see `{"_unavailable": true}`. See [data-sources.md](data-sources.md).

- `GET …/apps/{app}/data-sources` (designers and publishers) lists the draft's slots with their
  contract (`kind`, `scope`, the sorted `read` list), its `contract_hash`, and the `status` of that
  hash: `none`, `requested`, `approved`, `rejected` or `revoked`, with the `approval_id`.
- `POST …/apps/{app}/data-sources/{slot}/request` with `{"contract_hash"}` asks for the draft's
  contract to be approved (publishers only; `409 app_data_source_contract_changed` if the draft
  changed, `404 app_data_source_slot_unknown`). Asking again for a contract that waits or is
  approved returns the same request. As with integration requests, the response includes `admins_notified: true` when an enabled admin was notified, and a repeat tells any current admin who has not yet been notified.
- `GET /api/workspaces/{workspace}/data-source-approvals?status=` (workspace admins; `requested` by
  default, or `approved`, `rejected`, `revoked`, `all`; the latest 200) is the admins' queue, and
  `POST …/data-source-approvals/{approval}/approve`, `reject` and `revoke` with `{}` decide: `403`
  for anyone but a workspace admin (and `403 operator_only` for `approve` of an operator-scoped kind, by anyone but the operator), `404` for a request of another workspace, `409
  app_integration_not_pending` or `app_integration_not_approved` when it isn't in the state the
  decision needs.
- `GET …/apps/{app}/data-sources/values` (readers of the app; `?release=` as for the surface) gives
  one `updateDataModel` message for `/_sources`: `{"<slot>": {"<value>": …}}`. A slot whose contract
  isn't approved, or that can't be read, is `{"_unavailable": true}`. The app's surface carries the
  same `_sources` in its data model, so a component binds `/_sources/<slot>/<value>`.

**The gate.** Publishing and rolling back are refused (`409 app_data_source_unapproved`, `slot`)
unless every slot of the release that would become live has an approved request for its contract's
hash. A changed `read` list is another hash and needs a new approval. Values are given only while the
contract of the release being shown is approved, checked on every read: a revocation stops them at
once, and the draft of an unapproved contract shows none. A duplicate carries the slots and no
approval, and moving an app deletes its approvals. The [audit log](audit.md) records
`app_data_source_requested`, `_approved`, `_rejected` and `_revoked`, with the kind and the app,
never the slot's name or what it reads. The offline copy has no `/_sources`.

### The viewer's time zone

What an app shows as *today* is the viewer's day, not the server's: a summary's `day_of` and
`month_of`, the `items_day_of` list (`/_items_today`) and the day, week and month buckets of a
`series` (which end at the current one). The web app sends the browser's IANA zone name in the
`X-Time-Zone` header on `GET …/apps/{app}/surface` (including `?widget=`), `POST …/apps/{app}/actions`,
`POST …/apps/{app}/actions/preview`, `POST …/apps/{app}/preview` and `GET …/apps/{app}/offline`, and every
data message those answer is worked out in that zone. A header that is missing, empty, longer
than 64 characters, `Local` or not a zone this server knows is not an error: the day is the UTC
day. A client that sends none (an access token's reader, the agent's tools) gets UTC. The offline
copy on a device works out the same days from the device's own clock and zone.

### `GET …/apps/{app}/surface`

Launches the app: the A2UI messages that draw it with its rows, `createSurface`,
`updateComponents` and `updateDataModel`, for the surface `app-<id>` and the catalog
`https://taskto.ai/catalogs/apps/v1.json`. `409` while it is offline, and `409
app_not_published` before its first release. It draws the **live release**; `?release=draft`
draws the draft, and `?release=<number>` that release (`404 app_release_not_found`), both
only for those who may design or publish the app (`403 app_forbidden`, `design`) unless the
number is the live one. The draft is drawn with the app's real rows, to look at: it is for
previews, and its actions are not run (to try a draft use [`…/preview`](#post-appsapppreview), which runs on sample rows instead). The data model has the rows the caller may read, and the
summaries over those rows alone. A client names the release it drew in its actions: it knows
it from `live.number` of the app it read, which it passes as `?release=`.

`?screen=<name>` opens an app with screens on that screen instead of its entry (`400` unless it
is one of its screens that doesn't show a record): what a pin that names a screen does.
`?widget=<id>` draws one of the **live release's** [Home widgets](#home-widgets-and-pins)
instead: a summaries widget is a column of `Stat` components over its summaries (the data model
has only those, counted over the rows the caller reads); a screen widget is the app's own screens
opened on the widget's, with at most 25 rows (the latest) in `/items`, its summaries counting
every row the caller reads; a shortcut draws nothing. It is the app's surface, so it is refused
as it is (`404` for a caller who may not view the app, `409` while it is offline or unpublished),
and `404 home_widget_not_found` for a widget the release doesn't offer. `widget` can't be
combined with `release` or `screen` (`400`).

### `GET …/apps/{app}/offline`

Readers of the app. The app's **live release and the records the caller may read**, for the web
app to keep on the device for [offline use](offline.md). Nothing is stored by the server: it is a
snapshot, and the writes made against it come back as ordinary
[actions](#post-appsappactions) under their `operation` keys.

The app's `icon` (`""` for none) comes with it, so the offline list and the app's header on the device draw it; a copy downloaded before icons existed has none and shows the initials.

```json
{
  "app_id": 9, "space_id": 4, "name": "Expenses", "icon": "🧾", "release": 3,
  "definition": {
    "definition_version": 2, "requires": ["component.Column", …],
    "collection": {"fields": [ … ]}, "entry": "…", "screens": [{"name": "…", "record": true}],
    "actions": {"add_expense": {"kind": "insert", "then": "…"}},
    "summaries": {"total": {"kind": "sum", "field": "amount"}}
  },
  "messages": [ … ],
  "scope": "all", "records": 120, "total": 120, "truncated": false,
  "can_insert": true, "captured_at": "…",
  "operations": {"off-6b0c…": 118},
  "modifiable": [101, 118]
}
```

- `messages` are the A2UI messages [`…/surface`](#get-appsappsurface) sends for the live release:
  they draw the app with the downloaded records, and its summaries count **those records only**.
- `definition` is what a client needs to use the app without the server: what it requires of a
  client (a client that lacks a capability shows an update-required state instead of the app),
  the collection, and each action's kind, screens and `then`. It holds none of an action's
  `effects` (their targets and templates are the server's), and no component.
- `scope`: `all` records, or only the caller's `own` (from their roles in the app). The records
  are those of every screen's own filter: none deleted, and each as the screen shows it, with no
  field the collection doesn't declare and none of another type.
- At most 2000 records, the latest: `records` is how many were sent, `total` how many the caller
  reads, `truncated` whether they differ.
- `can_insert`: the caller may add records now (the submit capability, in a writable space).
- `modifiable`: which of the downloaded records the caller may **change or delete** now: every
  one when their role's modify scope is all, the ones they created when it is their own, none
  (`[]`) when it is none or the space can't be written. A client offers an offline edit or
  deletion only for these; it decides nothing, since the send is checked again (below).
- `operations`: which of the downloaded records **the caller's own operations** made: the
  operation key (see [Replaying an offline insert](#get-appsappoffline)) to the record's id. It
  names only the caller's operations and only records the download holds. A device that sent a
  record and downloads again knows by it that its entry for the record and the downloaded record
  are one.

`403 offline_downloads_disabled` while an admin has [turned downloads
off](#patch-apiworkspacesworkspacespacesspace) for the space; `404` for a caller who may not view
the app; `409 app_offline` while it is offline and `409 app_not_published` before its first
release. A client that holds a download and is refused with `403 offline_downloads_disabled` or
`404` removes its copy, and one whose copy holds more records than the caller's `read_records`
now says (`GET …/apps/{app}`) downloads it again.

**Replaying an offline insert.** The client sends the action it queued to
[`…/actions`](#post-appsappactions) with `release` set to the release its screen was drawn from
and a stable `operation`. The server records the operation's receipt in the same transaction as
the record, so sending it again (the answer was lost, the page was reopened) changes nothing and
is answered `200` with the rows the caller reads **as they are now**, not with the first answer's
body (the receipt remembers the request and the record it made, not what was answered; a record
deleted since is simply not among the rows); another request under the same key is `409
app_operation_reused`. A request that **committed** is answered with its receipt even when the
caller's access has changed since (a role narrowed or removed, a space archived or made read-only),
or the app has been archived since: where the access checks would now refuse it (`403`, `404`), or
the app is offline (`409 app_offline`), a request that names the `release` and
repeats the same `operation`, action and context gets `200` with an empty list of messages, never the
rows, so a device that lost the answer learns that the change is in. The operation is the caller's own
(it is looked up by user, app and the space of the route: a receipt answers only on the route of the
space and app it was made in, never through another space the caller can still reach that names the
same app id), and a request that was not made is refused as it ever was (an archived app still
refuses a new operation with `409 app_offline`).

**Replaying an offline edit or deletion.** The client sends the `update` or `delete` action it
queued to [`…/actions`](#post-appsappactions) like an insert (the `release` its screen was drawn
from, a stable `operation`), and with `expectedRevision` always set: **the revision of the record
in the download** (the item's `_revision`), which is what makes a change made on a stale copy a
conflict rather than an overwrite. What the answers mean to the client:

| Answer | Meaning |
|---|---|
| `200` | made, or made before under the same `operation` (then the rows as they are now; the revision check is not repeated for a request already made) |
| `409 app_record_conflict` | the record has another revision. Nothing changed, no receipt was kept for the `operation`, and the body carries `current`: the record as it is now **only if the caller may read it** (as the screen's item, with its `_revision`) |
| `422 app_row_not_found` | the record isn't there to change: it was deleted (a change never brings a record back), or it isn't the caller's to change. The answer shows nothing of it |
| `422` for a field (`app_field_required`, `app_field_not_option`, `app_field_not_number`, `app_field_files`, …) or `400 bad_request` for a field the app no longer declares | the change doesn't fit the live release |
| `409 app_release_outdated` | the release it was drawn from can't be taken by the live one (see [actions](#post-appsappactions)) |
| `403` / `404` | the right to change records, or the app, is gone |

A record deleted meanwhile is brought back, if the person chooses, by
[`POST …/records/{record}/restore`](#records-revisions-history-and-deleting) with the deletion's
`expected_revision` (listed by `GET …/records/deleted`): the change is then sent on the revision
the restore returns. A restore sent again after it was made is a `409 app_record_conflict` whose
`current` is the live record, which the client takes to be its own restore when the revision is
the very next one.

**For one account.** A request that is sent later than it was made, from a browser whose session
may have changed hands, says whose it is: the header `X-Taskto-Expected-User` holds the id of the
account. On any route (an app's replay, uploads and checks, the space's metadata), if the session is
another account's the answer is `409 session_account_changed` before anything else is looked at (a
space the session can't open is not a `404` then): nothing is read or written as the wrong
account, and the client pauses the queue rather than count a failure. The check is made for
**every `/api` route** that carries the header, not only an app's (the offline client names the
account on its downloads, on the space and app checks that revalidate them, and on the queue): the
answer is the same `409` before the route's own checks. The web app also names the signed-in
account on every request that changes something while its session lasts (`web/src/api.ts`), so a
page whose browser session became someone else's, in another tab, can't change that person's
data. A request without the header
is as it always was; a value that is no account's id is `400`.

**For one login.** `X-Taskto-Expected-Session` holds the `session` that `GET /api/me` reported to the
page (the login's public id, never the cookie). It is checked on every `/api` route that carries it, by the
same step as `X-Taskto-Expected-User` and after it: when the session that sends the request is another
login of the same account, the answer is `409 session_replaced` before the route's own checks, so
nothing is read, spent or written under the newer login. A request that carries an access token is
refused with `403 token_refused`, since a login is what the header names. The web app
sends it with the confirmed change of Server admin's password switch, which is sent a moment after
the person confirmed it, and the page that holds an older login learns it must reload. A request without the
header is as it always was.

An insert that names a photo (an attachment id) is accepted only when the
photo's upload has been finalized (`422 app_attachment_bad` otherwise), which is why the client
uploads a queued insert's photos, with the resumable [upload routes](#photo-attachments), before
it sends the insert.

### `POST …/apps/{app}/actions`

Writers, and by the action's kind, the submit capability (`insert`) or the right to modify
the row (`update` and `delete`, of all records or only the caller's own; else
`403 app_forbidden`); a `navigate` action is for anyone who may open the app. The A2UI client action a button sent:
`{"name": "add_expense", "surfaceId": "app-9", "sourceComponentId": "add", "timestamp": "…", "context": {…}}`,
with, for an update or a delete, the optional `"expectedRevision"` (see
[Records](#records-revisions-history-and-deleting); `422` if it isn't a revision, or the
action inserts, `409` `app_record_conflict` if the record has another one). A delete marks
the record deleted: it can be restored.

With an [access token](#access-tokens) the action runs as the token's user, the changes are marked
with the token's name, and the user's tokens together (with `run_app_action` over MCP) have a
**budget of 60 actions a minute** in a workspace, with a burst of 60: over it the answer is
`429 app_token_rate_limited` with `Retry-After`, in seconds, and nothing is done, except that a
request that already committed (the same `operation` and `release`) is answered with its receipt, for
a client that lost the answer. A session is never limited. Deleted rows and their history are kept until a retention rule removes them, and none purges them yet, so a token's insert and delete cycles keep growing storage within its action budget. A token's `operation` keys are in the same scope as the browser's: **the key belongs to the
user and the app, not to the credential**, so a token and a session (or two tokens) of one user who
send the same key meet. A client should make a random key for each change (8 to 64 letters, digits,
`-`, `_`) and never reuse one for another: the same key with the same request replays it, and the
same key with a different request is `409 app_operation_reused`. The effects such an action sets going
(a card, a document) are done by the server's worker, as the user and not through the token: a
document's commit says it was made by "TaskTo app" for the user, whichever credential asked (the
commit is found again by that name after a crash, so it doesn't carry the token's name), while a
card made by an effect is marked with the token's name, like the record.

The server checks it against the app (`422` for an event the app doesn't declare,
another surface, a context field the collection doesn't have, a value that doesn't fit
its field, or a row the app doesn't have), applies it, and answers with the
`updateDataModel` message to apply: the rows the caller may read, an empty `/draft`, and the
summaries over them (for an app with screens, see [Screens and navigation](#screens-and-navigation):
the data model isn't replaced, and a navigate action is open to readers).
Form inputs arrive as text, so number and boolean fields accept their text too. `409`
while the app is offline, and `409 app_not_published` before its first release.

**The release an action comes from.** The action may carry `"release": <number>`, the release
its screen was drawn from (`…/surface?release=`); left out, it is the live one. From the live
release the action runs as the live definition says. From another release (the app was
published or rolled back since the screen was drawn) it runs as *that release* defines it,
and is **applied only if the live release can take it as it is**: the live release declares
the same action (same name, kind and screens it opens; what it sets going besides the change, its
`effects`, is the live release's whatever the older one said, so a release that only changed those
refuses nothing), every field the action sets is a field the live collection
declares with the same type, and an insert gives every field the live collection requires. Then
the live collection checks **the row the action would store** as always, an insert's and an
update's alike, whichever release's screen it came from: a required field missing, or a value
outside the live limits, is the usual error of that field (`app_field_required`,
`app_field_too_long`, `app_field_too_small`, `app_field_too_large`, `app_field_required_when`,
`app_field_not_option`…) and nothing is stored.
Otherwise nothing changes and the answer is `409 app_release_outdated` (`release`, `live`), which
tells the client to reload the app. A release the app doesn't have is `404 app_release_not_found`,
but only for a caller who may run actions at all (the right to add or to change records); the
others get `403 app_forbidden` whether the release exists or not, so naming one tells them
nothing. The data model that answers is drawn by the release the action came from, **limited to
the fields the live release declares** (as it declares them), and its summaries to the ones that
read such fields: nothing the live app leaves unseen, such as a field it removed, is returned. A
value stored with another type than its field's current one is left out of the data model (and
stays stored).

An action may be sent with `?widget=<id>` (a widget's actions): it is the same action with the
same checks, answered with at most 25 rows in `/items`.

### Effects of actions

An insert or an update may declare **effects**: what the change sets going on boards and documents.
The kinds are a fixed registry, strictly checked when the definition is saved; a key that isn't one
of a kind's (a URL, a tool name, a command), an unknown `kind` or a hole in a template that isn't a
field refuses the definition (`400`). A definition with effects needs `definition_version` 2 or
later (`create_payment_link` needs 3, which also reads the other effects), and its release needs the capability `effect.<kind>` of each kind it uses (`requires`).

```json
"actions": {
  "submit_inspection": {"kind": "insert", "effects": [
    {"kind": "create_card", "name": "maintenance", "space_id": 7, "board_id": 12, "column": "todo",
     "when": {"field": "result", "op": "eq", "value": "fail"},
     "title": "Fix {{site}} (inspection {{id}})", "body": "Notes: {{notes}}"},
    {"kind": "create_document", "space_id": 7, "path": "inspections/{{id}}.md", "content": "Site: {{site}}\n"},
    {"kind": "open_route", "route": "card", "card": "maintenance"}]},
  "resolve": {"kind": "update", "effects": [{"kind": "update_card", "card": "maintenance", "column": "done"}]}
}
```

| `kind` | Takes | Does |
|---|---|---|
| `create_card` | `space_id`, `board_id`, `title`, `column`?, `body`?, `docs`?, `name`? | a card on the board; `name` lets other effects refer to the card made for the record |
| `update_card` | `card`, `column` | moves the card the `create_card` effect called `card` made for the record |
| `create_document` | `space_id`, `path`, `content`? | a Markdown document, never over another |
| `open_route` | `route`: `board` (`space_id`, `board_id`), `card` (`card`) or `document` (`space_id`, `path`) | a place to open in the web app, as a kind and IDs; never an address |
| `create_payment_link` | `integration`, `amount_field`, `currency` or `currency_field`, `url_field`, `id_field`, `description`? | asks the slot `integration` ([integrations](#integrations-of-an-app)) for a link to pay the amount of the record, and writes the link to `url_field` and its id to `id_field` (see [Payment links](#payment-links)); a version 3 effect that holds no provider, address or key. It is checked, put in the contract and gates publishing, and it needs the capability `effect.create_payment_link`. An action has at most one |
| `run_agent` | `prompt`, `result_field`, `when`? | starts an agent turn for the person who ran the action, with `prompt` (a template) as its message, on the model they chose when they allowed the app to ([Agent turns](#agent-turns)); a version 5 effect that needs the capability `effect.run_agent`. An action has at most one. `result_field` names a `string` field with a `max_length` of at least 200, where the final reply is written |

Every kind may have `when`, a rule ([Fields and rules](#fields-and-rules)) over the record as the change leaves it: the
effect applies only then. `title`, `body`, `content`, `path` and `docs` are **templates**: text
with `{{field}}` holes (a field of the collection, or `id`, the record's number) and nothing else:
no expressions, no functions, and what fills a hole is never read as a template again. A title is
put on one line (200 characters), and what fills a hole in a path is made a safe file name, so a
value can't climb out of the folder.

**What a definition may not do.** It gives no authority. Saving, publishing or rolling back to an app
whose effects target a space or board the caller can't use is refused (`400 app_effect_target`; the
same answer for a space they can't read). Each target is checked for each permission an effect needs
of it (a route that only reads a board doesn't stand in for a card made on it, which writes), as of
the moment of the write, with the write lock held. Every effect runs as the user who acted, with
their access **when it runs**.

**The outbox.** When the action changes a record, the change and one entry per effect that applies
are committed **in the same transaction**. The request answers then; the server's worker does the
entries afterwards, so they go on when nobody has the app open, and a crash loses none. An action
may carry an `operation`, its **idempotency key** (8 to 64 letters, digits, `-`, `_`), which a
client makes once for a press of a button and sends again with every retry of it (the web app keeps
one key for each submission whose outcome it doesn't know, whatever time the renderer stamped on each
press, across a refresh or a reopened screen, and makes a new one only after a definite answer: a
success, or a refusal with a code of its own (`4xx`); a dropped connection, a timeout, a `5xx` or a
gateway's reply leaves the key to be sent again): a request made again under the same operation (by the
same user, for the same app) changes nothing, queues nothing and is answered as the first was; one
made for a different request is `409 app_operation_reused`. A request already made is answered as it
was even if the live release has changed since (a release that no longer takes the older screen's
action doesn't turn the retry of a committed request into `409 app_release_outdated`: that is asked
only of a request not yet made). What makes a request "the same" is the
release it runs from (the `release` it names, or the live one), the action, its context and its
`expectedRevision`: the same key and body run by another release is a different request. An action with effects and no `operation` is given one by the server
(an update made against an `expectedRevision` can't be applied twice anyway). Entries are queued once and
done at most once to effect: a card carries its entry's key, and an entry's number is never given
again (even after the cleanup below), so doing the entry again after a crash between making the card
and noting it finds the card, and no later entry can find an earlier one's; a document's commit names its entry in its message, so an entry found again after a crash between the
commit and the note that it was done is done at once, **whatever became of the document since** (edited,
moved, deleted: nothing is written again); a document that is at the path with the very content the
entry writes is the entry's own too, a different one is never overwritten (`app_effect_doc_exists`); moving a card to the column it is in is nothing to do. An update that left
the record as it was queues nothing. An action from an older release runs the **live** release's effects.

**The record's card.** The card a `create_card` effect (by its `name`) made for a record is kept in a
link of its own, made in the same transaction as the card, which the cleanup of entries never
removes: `update_card` and a route to the card find it there, for as long as the record is. A card
made later for the same name replaces the link; an entry done again late never takes it back.

**Order.** The `update_card` entries of a card are ordered by their number (the order they were
queued in). A move is made in one transaction with a note on the link of which entry made it, and
only if no later entry's move was noted before: an entry that is done again late (its worker died
before noting it done, and its lease ran out) never undoes what a newer one did; it ends as done and
moves nothing.

**What happens meanwhile.** Queued entries keep what they were queued with: publishing a new release
or rolling back neither cancels nor changes them (what they make was filled in from the record when the
action ran), but what people are shown of them follows the live release (see the listing). Deleting a
record doesn't remove its entries: the ones that haven't run **fail** with `app_effect_record_gone`
(nothing is made for a deleted record), and the ones that already ran stay as they are. Restoring a
record queues nothing and retries nothing; whoever acted retries the failed entries on purpose, as for
any failure. Entries are cleaned up by their own last activity (queued, tried or retried): finished
ones 30 days after it, any 90 days after it, so a retry made today is not erased because its request
is old; an operation goes when none of its entries is left and 30 days passed since the request.

Before an entry runs the worker checks, as the user who acted and as of now, that the app is there and
online and they may still open it, that they hold the right the action needed (submit for an insert;
for an update, to change **and** to read the record the entry came from, in the scope their roles give
them now: their own records or all), that the record is still there, and that they may write the
target; if not, the entry fails at once with `app_effect_app_access`, `app_effect_app_offline`,
`app_effect_record_gone` or `app_effect_target_access` and does nothing. The checks are repeated as
close to the write as the data allows: inside the transaction that makes or moves a card (which holds
the write lock), and for a document **while the space's write lock is held**, right before the commit,
so a right withdrawn while the entry waited for the lock stops it. Other
failures with a code of their own (`app_effect_target_gone`, `app_effect_board_offline`,
`app_effect_invalid`, `app_effect_quota`, `app_effect_doc_exists`, `app_effect_no_card`, `app_effect_card_archived`,
`app_effect_app_offline`) fail at once too; a failure that may pass (the database was busy, a card
being changed) is tried again after 5 s, 10 s, 20 s…, at most 5 tries in all (a worker that died on
the last try doesn't give an entry another: its lease running out fails it), and then is failed
as `app_effect_gave_up`. A failed entry stays until its user retries it, and is removed 90 days after its last activity.

An **effect** as the routes list it:

```json
{"id": 31, "operation": "k3j9x0vq2m", "position": 0, "kind": "create_card", "name": "maintenance",
 "action": "submit_inspection", "record": 14, "record_label": {"type": "string", "value": "East gate"}, "record_revision": 1,
 "status": "done", "attempts": 1, "next_attempt_at": null, "error": null,
 "detail": {"title": "Fix East gate (inspection 14)", "column": "todo"},
 "result": {"workspace_id": 1, "space_id": 7, "board_id": 12, "card_id": 88, "title": "Fix East gate (inspection 14)"},
 "created_at": "…", "updated_at": "…", "done_at": "…", "can_retry": false}
```

`action` is the name of the action as it was when the entry was queued. `record_label` is the first field of the live release's collection read from the record, as `{"type", "value"}` with the type `string`, `date` or `number` and the value as text (a date as `YYYY-MM-DD`, a number in plain decimal, a choice as its label), for the web app to format in the reader's language; it is left out when the record is deleted, has no value there or the app has no live release. `status` is `pending`, `running`, `done`, `failed` or, only in a preview, `simulated`. `error` is
`{"code", "params"}` for a failed entry (and for a pending one that failed before and waits for
its next try; `next_attempt_at` is then when). `result` is what a done entry made: a card's IDs, a
document's `space_id` and `path`, a route as `{"kind", "workspace_id", "space_id", "board_id"?, "card_id"?, "path"?}`
for the web app to turn into its own address, in the workspace the space is in (which may not be the
app's); it is present only if the caller may read the space it points into.

What an entry says of its target is for those who may read the target **now**, exactly as `result` is:
for a caller who can't read the space an effect targets, `detail` keeps only the kind of route and
`error.params` is left out (the status and `error.code` stay). And what the templates made of the
record's fields (`detail.title`, `detail.path`, a result's `title` and `path`, and the `path` of an
error's `params`) is shown only while the live release still declares every field the entry was filled
from, with the type it had: after a release removes or retypes one, those are left out.

#### Agent turns

A `run_agent` effect starts a conversation with the agent for the person who ran the action, with
the template `prompt` (at most 4000 characters, holes as above, none of a photo, signature or
location field, which are not text) filled from the record and cut at
16 KiB. It runs only for a person who allowed it: their [consent](#agent-consent-of-an-app) names the
provider and the model, and the entry reads it **again when it runs**, in the same transaction that
writes the turn's row, together with the entry's lease and the person's access to the app. Without a
consent, or with a model they may not use now (a removed provider, another person's), nothing is sent
and the entry fails with `app_agent_no_consent`; a CLI login's provider is never used. The turn runs
with the taskto tools **off**, in a conversation the person owns and nobody else is given, with the
origin `app` (the app's badge) and the title `<app name> · #<record>`. The entry checks the submission's status without waiting for the turn in the outbox worker.
While the entry is pending or running, its `conversation` ID is included in effects lists only for the person who ran the action, once the conversation exists. It writes that submission's final reply to the declared field as Agent, after checking access again.
A temporary failure to read the reply is retried. The reply is cut to the field’s maximum length. A newer completed turn for the same field supersedes an older one. The entry is done only after the write and its `result` is `{"workspace_id", "space_id", "conversation_id", "field"}`, shown only to the person who ran the action. A turn still running after 30 minutes is stopped and fails with `app_agent_timed_out`; an unsuccessful or empty reply fails with `app_agent_no_reply`. Retrying a terminal turn preserves its outcome and never starts another conversation.

One turn is started for an entry whatever happens: the entry's row in `app_agent_turns` is written
before anything is sent and the conversation is keyed by the entry, so an entry done again after a
crash finds both. A retry whose consent names another model than the one the turn was admitted with
starts nothing (`app_agent_no_consent`). A refusal by the runtime that sent nothing (a model the
person may not use, a person who left the workspace) gives the entry's place back.

Each person has at most 50 turns in any 24 hours (over all apps) and 3 running at once (a turn counts
as running for up to 10 minutes after it started, and an entry that waited for the runtime is held to
the limits again when it resumes); an entry over a limit stays pending and tries
again when a place is free (`app_agent_daily_limit`), and when the agent runtime is off or down it
stays pending too (`app_agent_unavailable`), without using its tries. A person who lost the app or
the space gets `app_effect_app_access` and nothing is sent; a disabled account is held, as for every
kind. An app whose space the workspace's [agent policy](agent-policy.md#what-is-enforced) denies
fails its entry with `agent_space_denied` and sends nothing, before the consent and the limits are
read, and a reply whose space is denied by the time it is to be written is not written; a retry after
the policy allows the space runs the turn, or writes the reply of the turn already started. A policy
that can't be read, or none, sends nothing.

#### Payment links

A `create_payment_link` effect is an entry of the outbox like the others, run as the user who acted
(`app_effect_app_access`, `app_effect_app_offline` and `app_effect_record_gone` are as above). Its
`detail` has the `title` (the description filled in), the `amount` and the `currency`; a done entry's
`result` is `{"workspace_id", "space_id", "amount", "currency"}`, never the link, which is in the
record. When the entry runs the worker also checks, as of now, that the app's **live** release still
asks for exactly this link (the same action, amount field, currency and fields to write to) and has an
approved contract for the slot, that the integration the approval named is switched on and allowed in
the app's space, and the admin's limits. Anything less fails the entry with
`integration_unavailable`, and nothing is sent: revoking the approval, switching the integration off
or taking the space away stops entries that are waiting. Those reads, and the user's access, are of
one snapshot. An entry runs only in the space it was queued in: an app that was moved since (which
clears its approvals) fails the entry with `app_effect_space_changed`, and the payment is started
again. A record edited so that it no longer meets the `when` of the action's link fails it with
`integration_condition_changed`: nothing was created. One edited so while the provider was making the
link fails it with `integration_condition_changed_link_kept`: the link exists, stays with the entry
(a payment on it is still recorded) and is written once the entry is retried with the record meeting
the condition again. A key replaced by one of the other mode while the link was made fails it with
`integration_account_changed`, and the link is not written.

**Money is exact.** The amount is the number field's value written as the shortest decimal text that
reads back as the same number, read digit by digit into the currency's smallest unit (2 decimals for
euros, none for yen: a closed table, [`internal/currency`](../internal/currency)). It is **never
rounded**: an amount with more decimals than the currency has (`0.1 + 0.2` is
`0.30000000000000004`), zero or less, or not a number fails with `integration_amount_refused`; one
above the integration's ceiling fails with `integration_amount_above_max` (`params`: `max`,
`currency`); a currency the integration doesn't list (or one that isn't on the closed list) fails with
`integration_currency_refused` (`params`: `currency`). Nothing is asked of the provider, and no
reference made, for a refused amount.

**The link is made once.** Each entry has one **reference** (`integration_refs`, unique by the
entry's number), which keeps the provider's answer, and the reference has **keys**
(`integration_ref_attempts`): each an idempotency key with a random 128-bit token of its own, which the
call puts in the object and the payment echoes back (the first key's token is the reference's). Every
call is **written ahead** on its key before it leaves, and that record is never taken back. A key is
resolved only by an answer whose object was then read at the provider, by a lookup that finds an object
carrying that key's own token, or by an answer the provider documents as given before the call ran
(a `429` `rate_limit` or `lock_timeout`, a `409` `idempotency_key_in_use`), after which the same key is
asked again, never a new one. Anything else, any other `4xx` or `5xx`, a timeout, a dropped connection,
a crash, leaves the key's **outcome unknown**, and the reference then never gets a new key by itself:
each try looks for the key's object by its token and asks again under the same key while the provider
keeps it (the provider answers with what the first call made), with a growing wait
(`integration_link_lookup_pending`) that no failed read ends early or counts against the entry's tries,
whatever the failure (the provider down, the key refused, an answer that can't be read; the read of the
key's account, each page of the lookup and the read of an object's state alike); if nothing resolves it within **6
hours** the entry fails with `integration_outcome_unknown`, and an admin checks the provider's account
and either has the entry retried once the link is visible (which adopts it) or confirms that none exists
([below](#confirm-that-no-payment-link-exists)), the only way to a new key. Nothing is saved as the link
before its state is read from the provider and a payer can use it: a key whose object expired unpaid is
accounted for, and the reference moves on to the next key by itself. A reference keeps the provider
account and the pages of its first try: after the integration's key is replaced by another account's,
an unfinished reference's entry fails with `integration_account_changed` (so does a key of the same
account's other mode, test or live), and a reference made under another integration than the slot's,
finished or not, is not used (`integration_changed`). An object of a key that was paid fails the entry
with `integration_link_already_paid`. A newer entry for the same record and fields
supersedes an older one (the newest entry of each field is kept apart from the entries, which are cleaned up, and sharing either of the two fields is enough), which ends done with `result.superseded` and writes nothing. A record has one payable link at a time, whatever field, slot or integration it was made for: an entry with no reference of its own first reads every earlier reference of the record that may still be paid, gives the open one again if the provider says it can still be paid (and fails with `integration_link_still_open` if it asks other money, reads it from other fields, or there is more than one), takes over a reference still being made or of unknown outcome, and makes a new link only once each earlier one expired or was paid ([integrations.md](integrations.md#payment-links)). The link and its
id are written to the record's `url_field` and `id_field` by the integration, not by a person: the
record's history says so (`actor_system`), the revision goes up once, and writing the same link
again changes nothing. A Checkout Session expires by itself within the provider's default of 24
hours (a Payment Link doesn't, see below); an admin's key is never in a reply, a record, an entry or a
log.

**The pages the payer returns to** depend on whether the server has a [public URL](install.md)
(`-public-url`). With one they are the server's own, never a definition's: the web app's
`/payment/done` and `/payment/cancelled`, which show a short message, call nothing and show nothing of
the payment; the link is a Stripe Checkout Session (the entry's `id_field` gets its `cs_…` id) that
expires within 24 hours. Without one the link is made all the same, and the payer stays on a
confirmation page Stripe hosts after paying: the link is a Stripe Payment Link (`plink_…` id) that
takes one payment and doesn't expire by itself, and the server's own pages are not used. Webhooks
can't reach a server with no public URL, so there the paid status comes from the server asking
Stripe ([reconciliation polling](integrations.md#reconciliation-polling), always on).

**Other failures**: `integration_credentials_refused` (the provider didn't accept the key),
`integration_provider_refused` (it refused the request, for good) and
`integration_provider_unreachable` (no answer, or one that may pass: tried again after 5 s, 10 s, 20 s…,
at most 5 tries in all, then failed). A failed entry is retried by the person who acted.

#### `GET …/apps/{app}/effects`

Readers of the app: the effects of the records the caller may read (all, or only their own: the
same filter as the records), newest first, `?status=` (`pending`, `running`, `done`, `failed`, or
`active` for the two that wait), `?limit=` (1–200, 100), `?before=` (an effect's ID: only older ones,
to read on past a page): `{"effects": […], "more": false, "active": 2, "failed": 1}`, where `more`
says older effects match too, and `active` and `failed` count everything the caller may see that waits
or failed, whatever the page. A record the caller may not read has no effects for them.

#### `GET …/apps/{app}/records/{record}/effects`

The same for one record.

#### `POST …/apps/{app}/effects/{effect}/retry`

Writers; body `{}`. Puts a failed effect back to be done, with its tries counted afresh, and answers
it. Each time the worker takes an entry it is given a new claim, which only the worker holding it can
complete or fail, so one slow after its lease ran out can't end a retry made since. Only the **user who acted** may retry it, and only while they hold the right the action needed
(`403 app_forbidden`, `capability` `retry_effect`, `submit` or `modify_records`; an update needs the
right to change that record, in the scope their roles give now); `409 app_effect_not_failed` for one
that didn't fail and `409 app_effect_not_retryable` for a `send_message` entry whose send ended; `409 app_effects_backlog` when the app already has 500 effects waiting (a retry is
waiting work like any other); `404` for an effect of a record the caller can't read. The worker checks access again when it runs, so a retry never widens what anyone may do.
A session only: an effect read with an [access token](#access-tokens) says `"can_retry": false`,
since the route is not one a token reaches.

#### `POST …/apps/{app}/actions/preview`

Those who may design or publish the app (`403 app_forbidden` otherwise). The same body as an action;
it is worked out against the **draft** and **does nothing**: no record changes, no operation is
kept, no entry is queued, no card or document is made. It answers `{"effects": […]}`, the effects
that would apply, with `status: "simulated"`, what they would make in `detail` (a new record's `id`
is `new`), and an `error` with the code an effect would fail with if the caller couldn't write its
target. A `create_payment_link` is simulated without any integration: its `detail` has the `title` (the
description filled in), the `amount` (decimal text with the currency's decimals, such as `"120.10"`) and
the `currency`, and its `error` is `integration_amount_refused` or `integration_currency_refused` when
the record's amount can't be asked in that currency. The admin's ceiling and list of currencies are
checked when the entry runs, since a draft has no integration yet. Nothing is called, no key is opened
and no reference is made.

Like the preview below, it never reads the app's records: the action is tried on the `rows` of the
body (the preview's own, as below) or, without them, on sample rows made from the draft's
collection. A field that holds a photo or a signature is never required there.

### `POST …/apps/{app}/preview`

Tries the draft on **sample rows, not the app's data**. For those who may design or publish the app
(`403 app_forbidden`, `design`, for anyone else; `404` for an app the caller can't read, or of another
space or workspace), in a space the caller may read; `409` while the app is offline. The draft is
drawn or used with rows that the caller keeps and sends back, and the server **reads and writes none
of the app's rows**: no row is stored, changed or deleted, no revision or history is made, and
nothing an action could do outside the rows happens, whatever the action is. It changes no state at
all, which is why it is a `POST`: the sample rows travel in the body.

`{}` starts a preview: the answer's `rows` are a few sample rows made from the draft's collection
(plausible values of every field, the same each time). `{"rows": [{"id": 1, "revision": 1, "data": {…}}, …],
"action": {…}}` goes on from those rows: `action` is the A2UI client action a button sent, in the
form of [`…/actions`](#post-appsappactions), and runs as the **draft** defines it, on the rows
sent. A `delete` action runs only when `confirm`, the `_confirm` list of the screen the client drew, names it: a preview whose screen was drawn before the draft made that action a delete is `409 app_changed`, and the client draws the screen again. Without `action` the rows are only drawn. A preview holds at most 100 rows (`409
app_preview_full`, which names the preview's limit, not a live app's), and its request at most 8 MiB, since it carries every row
(`413 app_preview_too_large`, unlike the 64 KiB of a definition's body); rows must each have an `id` and a `revision` from 1, an `id` of their own, and fit the
draft's collection (`422`; a client starts the preview again when the draft changed). A preview holds no photos: the values
of an `attachment` field, in the rows sent or in an action, are dropped, so a preview never reads or
returns an attachment of the app, and sample rows have none. An action the
draft doesn't declare, a value that doesn't fit its field, or a row the sample rows don't have is
`422`, as in a live app; a stale `expectedRevision` is `409 app_record_conflict`.

`200` with `{"messages": […], "rows": […], "effects"?: […]}`: the A2UI messages that draw the screen (`createSurface`,
`updateComponents`, `updateDataModel` for a start, as `…/surface` answers) or update it (as `…/actions`
does), and the rows as the action left them, to send with the next step. For an insert or an update
with effects, `effects` are the ones that would apply to the record, simulated on those rows (a
`create_payment_link` is only simulated, as
[`…/actions/preview`](#post-appsappactionspreview) answers: nothing is made, and no provider is called). In a preview a
**signature** or a **photo** is never required, since none is held, so an action whose record would
carry one is not refused for the lack of it. The answer is the same
for the draft of an app that was never published, which is how it is tried first. The web
app's builder and its Apps page use this route for every draft they show, and label it a **Preview**
with sample data, apart from the **Live** release.

### Photo attachments

A record never holds a file: an `attachment` field holds a **list of attachment ids** (32 hexadecimal
characters, from the system's random source), and the files are separate resources the server keeps
in the managed storage of the space that holds the app, under its data directory
(`.taskto/app-files/<app>/<id>`, with `<id>.thumb` beside it; the `.taskto` directory is the server's own, which no document name can lead into), never in the database, which keeps only their
metadata. A photo is never an address: the catalog still has no `Image`, and nothing in a record can
make a browser or the server fetch from outside. The `PhotoInput` component uploads and the `Photos`
component draws thumbnails, both through the routes below with the viewer's own session. A browser
that takes a photo with its camera sends it to the app; it may not also keep it in the device's
camera roll, and nothing here promises that.

An attachment field takes at most `max_files` pictures of at most `max_bytes` each. The accepted types
are **JPEG, PNG and GIF**, found in the bytes themselves (never from the client's `Content-Type` or the
file's name, and `svg`, `html` and the rest are refused), with a bound on the pixels (50 megapixels for a
JPEG, 24 for the others), so a file can't take more memory to read than that. A photo is served to every
reader of the record that holds it, so **the metadata inside it is removed when it is finalized**: a phone's
location, the camera, the time and the rest (Exif and XMP, text and time chunks, comments), losslessly, without
decoding or re-encoding, so the pixels are exactly the ones sent. Only the parts known to be needed are kept. A JPEG
keeps its picture data, its JFIF header without the thumbnail, its colour
profile and Adobe's colour transform, and, if the photo isn't upright, a minimal Exif segment holding its
orientation alone, so a browser still shows it right. Every other segment goes, such as thumbnails and the previews some cameras add. A PNG keeps
its picture, palette, transparency, animation, colour and resolution chunks, and its orientation; a GIF its frames, their timing and
its loop control. What follows the picture's end goes too. A JPEG with more than 32 scans is refused, since each costs the time
of the whole picture and common encoders write about 10.
A file whose structure can't be walked with certainty is refused (`400 app_attachment_type`), not guessed at.
What is kept is therefore a little smaller than what was sent, and its `size` is the stored one.

An attachment is made in steps, by a writer of the space whose roles in the app let them submit records
or change some (otherwise `403 app_forbidden`; a viewer of the space is `403` as for any write). All the routes are under `…/apps/{app}`, need a session, and go through the
[CSRF guard](#csrf). Every one of an upload's routes belongs to its **uploader**: anyone else, in the
space or not, gets `404`, as for an upload that doesn't exist.

A simulated `run_agent` detail includes `result_field` and the first 200 Unicode characters of the rendered `prompt`. Ordinary effect lists do not expose this prompt.

#### `POST …/apps/{app}/uploads`

`{"field": "photos", "size": 2345678}`: starts an upload for an attachment field of the live release
(`409 app_not_published` before one), declaring the file's size in bytes (`400 app_upload_size` if it is 0
or over the field's `max_bytes`). `201` with `{"id", "field", "status": "uploading", "size", "received": 0,
"attached": false, "created_at", "chunk_size": 1048576, "max_chunk": 2097152}`. A person may have 20
photos waiting to be saved in a record per app, and an app's attachments take at most 1 GiB in all
(`409 app_uploads_pending`, `app_files_full`).

#### `GET …/apps/{app}/uploads/{upload}`

Where the server is: the same object, with `received`, the offset to continue from. For the uploader only.

#### `PUT …/apps/{app}/uploads/{upload}?offset=N`

One chunk: the body is the bytes, up to 2 MiB, as `application/octet-stream`. `offset` must be the
server's `received`: the chunk is written at that offset and the answer is the object with the new
`received`. At any other offset it is refused, `409 app_upload_offset` with `params.offset` the bytes the
server has, and nothing is written. So a chunk that was applied but whose answer was lost, sent again, is
never applied twice: the client asks where the server is (or reads it from the `409`) and continues from
there. An upload interrupted by anything, the server's restart included, resumes the same way, and the
finished file is exactly the bytes sent, once. The body is read whole before anything is written, so a
connection that drops half way changes nothing; `413 app_upload_chunk` for a chunk that is too large or runs
past the declared size; `409 app_upload_state` once the upload is finalized.

#### `POST …/apps/{app}/uploads/{upload}/finalize`

`{}`. Checks that all the bytes are there (`409 app_upload_offset` with where the server is, if not), that
they are a picture of an accepted type within the pixel bound, and makes a thumbnail (a JPEG of at most
320 pixels on a side, turned the way the picture's orientation says) with the standard library's image
packages, and keeps the picture without its metadata (see above). A file that isn't an accepted picture is
removed and answers `400 app_attachment_type`. `200` with the attachment: `"status": "ready"`,
`content_type`, `width` and `height` as shown, and `size` and `received` now the **stored** size, the length the
picture is served with (while it is uploading they are the declared size and what the server has). The
received bytes are removed only after the attachment is saved as ready, so a finalize that was interrupted
starts again from them, and the timer removes any that were left. Finalizing a ready attachment answers it
again, so a retry is safe.

#### `DELETE …/apps/{app}/uploads/{upload}`

Removes an upload, or a ready photo, that no record holds yet. `204`; `409 app_upload_state` if a record holds it.

#### Putting photos in records

An insert or update names attachments in the field's value, a list of their ids (`{"photos": ["…", "…"]}` in
the action's context, as a `PhotoInput` bound to `/draft/photos` sends). The server attaches them in the same
transaction that writes the record, and **the whole change is refused, writing nothing, with `422
app_attachment_bad`** unless each id that isn't already in that record's field is an attachment of this app
and this field, uploaded by the caller, finalized, and in no record yet. More than `max_files`, a repeat, or
anything that isn't an id is `app_field_files`. Every way that writes records goes through these checks,
actions of an older release (whose screens may send anything) and the live release alike. An attachment is
attached to one record, for good: replacing a photo in a record's list, deleting the record, and restoring it
all keep the files, since the record's history refers to them.

#### `GET …/apps/{app}/attachments/{attachment}` and `…/thumbnail`

The picture, or its thumbnail, for whoever may **read the record it is in**: with the read scope of their
role in the app, all records or only the ones they created ([App roles](#app-roles)). For a
**deleted record** it is for exactly the people who may restore that record now, by the same check as
[the restore action](#post-appsapprecordsrecordrestore) (the history's `restorable`), and for no one else, including
people who could read the record before it was deleted. The check is made again after the file is opened, before
it is returned, and once the record is removed for good (see the retention window) its attachments go with it and
nobody reads them. Before it is in a record only its
uploader reads it, to see what they are about to submit. Whatever else, and for an attachment that doesn't
exist, is the same `404`, with the same body. The answer has the type found in the bytes (`image/jpeg`,
`image/png`, `image/gif`; the thumbnail is `image/jpeg`), `X-Content-Type-Options: nosniff`,
`Content-Disposition: inline` with a file name made from the id (never a name from a person),
`Content-Security-Policy: default-src 'none'; sandbox`, `Cross-Origin-Resource-Policy: same-origin`, and
`Cache-Control: private, no-cache` with an `ETag`, so a shared cache keeps nothing and a browser asks the
server (which checks access again) each time. `Range` and `If-None-Match` work.

#### What lasts, and what is cleaned up

- An attachment in no record **a day after its last change** (an abandoned upload, a photo taken and never
  submitted) is removed with its files. This happens as an app's uploads start and on a timer
  (`apps.Service.Maintain`, every ten minutes), which also removes a file no attachment of its space
  knows (what a failed removal left) and the files of an app that no longer exists. A record's attachments
  are never touched.
- **Moving an app** to another space moves its files: each attachment names the space whose directory
  holds its bytes, reads follow it, and after the move the server copies the files over and updates it,
  which the timer retries if it was interrupted. The photos stay readable at every step, to the readers of
  the app in its new space.
- No route deletes an app or a space. When one does, the rows go with it (`ON DELETE CASCADE`) and the
  sweep removes the files of an app whose row is gone, and a space's directory takes the rest with it.
- The agent sees an attachment field's ids and metadata (`content_type`, `size`, `width`, `height`) in
  `list_app_rows`, never the bytes; it has no tool to upload or attach a photo.

### Location, signature and barcode fields

Three field types, definition version 2, for what a phone is good for in the field: where it is, a
signature, a scanned code. Each needs a client that holds it (`field.location`, `field.signature`,
`field.barcode`, always in the release's `requires`), and each has an input component that takes a
`field` (the collection field it is for, which must be of its type), an optional `label` and a `value`
(a data binding, such as `/draft/<field>`): `LocationInput`, `SignatureInput` and `BarcodeInput`.
`LocationInput` and `SignatureInput` also take `readOnly`, which only shows what is stored (for a
detail screen, or a list's template, where `Photos` draws a signature too).

**Location** (`"type": "location"`). The value is an object, kept as
`{"lat", "lon", "accuracy_m", "captured_at", "source"}`:

- `lat` −90 to 90 and `lon` −180 to 180 (numbers, never text); `accuracy_m` 0 to 1,000,000 metres, which a
  position from the device (`source` `"device"`) must give and one typed by hand (`"manual"`) may leave out;
- `captured_at`, RFC 3339 from the year 2000 on, kept in UTC to the millisecond, and **not more than five
  minutes ahead of the server's clock** (`422 app_field_location_future`; the phone's clock isn't the server's,
  hence the margin). Reading a stored row never holds it to the clock again;
- no other key. Anything else is `422 app_field_not_location`. An empty object is no value.

The field's `capture` is `"button"` (the default) or `"submit"`. The web app reads the position **once, in the
foreground**: when the person presses *Capture location*, or, for `"submit"`, when they press the form's button,
which is why the button's event context must pass such a field under its **own name**
(`{"place": {"path": "/draft/place"}}`; the server refuses a screen that names it otherwise). It uses the
browser's one-shot position and never a subscription to changes, so nothing follows the device and nothing
runs in the background (a test searches the web app and the agent's source for it). Where the browser can't give
a position (denied, no support, an insecure page, a timeout) the person is told why and types the coordinates,
which are stored as `"manual"`. A form whose field is `required` and can't get a position isn't sent.

**Signature** (`"type": "signature"`, `max_bytes` 1 MiB when left out). The value is **one attachment id**
(a list of one is read as that id when a screen sends it; a record holds the id alone). The input draws on a canvas pad with pointer events (`touch-action: none` on the
pad only, so the page scrolls around it; undo and clear; the strokes are kept as fractions of the pad's size, so
turning the device redraws them) or takes a typed name confirmed with a checkbox, for the keyboard, a switch
device or a screen reader. The picture, always a PNG, is uploaded through the
[photo upload](#photo-attachments) (the same three steps and limits, `POST …/uploads` with the signature
field's name) and attached to the record the same way. A signature upload is checked to be a PNG by its bytes
(`400 app_signature_type`, the upload removed), and a record can only claim a PNG that was uploaded **for a
signature field** (each attachment says which kind of field it was uploaded for, so a photo is never a signature,
even a PNG one that was still waiting when a photo field was made a signature field), **within the field's
`max_bytes` as it is when the record is saved**, not as it was when the upload started (`422 app_attachment_bad`;
the same for a photo field's `max_bytes`). A list of photos that a field held before it became a signature field
is no signature: it is hidden like any value of another type, and never locked. It is read like any attachment, by
whoever reads the record; `Photos` draws it. Offline, the web app keeps the signature's picture on the device with
the record, like a photo, and sends it when it is back online ([offline.md](offline.md)).

**Barcode** (`"type": "barcode"`). The value is text, within `max_length` (1000 when left out), with no control
characters; blank is no value. `format` (one of `aztec`, `codabar`, `code_39`, `code_93`, `code_128`,
`data_matrix`, `ean_8`, `ean_13`, `itf`, `pdf417`, `qr_code`, `upc_a`, `upc_e`; any when left out) narrows what the
camera reads, and for `ean_8`, `ean_13` and `upc_a` the server checks digits, length and the check digit
(`upc_e`, digits only), however the code came in. A rule can compare a barcode with `eq` and `ne`; a filter takes
`eq`, `ne` and `contains`. The web app scans with the browser's own `BarcodeDetector` when it has one, and where it
hasn't (it isn't in every browser), with a bundled decoder (zxing-wasm through the `barcode-detector` package, both MIT, which wraps ZXing-C++, Apache-2.0; their notices are served with the app, [docs/pwa.md](pwa.md#device-capabilities-in-apps)),
a separate file that loads the first time it is needed and is served with the app, never from an outside
address. **The code can always be typed**; a blocked, missing or insecure camera, or a decoder that couldn't
load or that can't run (the browser says it isn't supported, or it fails every frame from the start), turns the
camera off, says so, and leaves the typed field as it was.

**Captured values are evidence.** Once a record holds a location or a signature, **no later change can alter or
clear it**: an insert or update (a screen's, an older release's, the records explorer's, which sends the app's
own update action) that would is refused whole with `422 app_field_locked`, and changes nothing, not even a new
revision. That is told before anything else about the change: clearing a captured location the field requires is
`app_field_locked`, not `app_field_required`. Giving it again unchanged is fine, a record that has none takes one once (that is the capture), and
a field that says `"editable": true` is not locked. The records explorer shows such values read-only. A location
or a signature can't be filtered or sorted by (`400 app_query_field` / `app_query_condition`); a barcode is a
text for both. A photo field can't be filtered or sorted by either (the server refuses both). The records
explorer offers to filter or sort by none of those three, and offers a filter only the operators its field's
type takes.

A barcode's text is taken as it was read: a line break, a tab or any other control character in it, even around
it, is `422 app_field_not_barcode` (only the spaces that are not control characters, such as the space and the no-break space, are trimmed from its ends; a text of nothing but spaces and line breaks, such as a lone tab, is left out like an empty one and is not refused). A `captured_at` must have a real zone: `Z` or an
offset of at most `23:59` (`+24:60` is no time).

The agent sees these values in `list_app_rows` (a signature as the picture's metadata, never its bytes) and has no
tool to capture one.

**Dictation.** Free-text fields on an app's screen get a microphone beside them in the web app, which is the chat
box's recorder and the workspace's [dictation route](dictation.md) (`POST /api/workspaces/{workspace}/dictation/transcriptions`,
for a member of the workspace). It needs a connection, because the speech is sent to the server: offline, or where
the workspace has dictation off, the button is off and says so, and the keyboard's own dictation still works.

### Drafts and releases

An app has a **draft**, the definition builders (and the agent) edit, and **releases**:
numbered, immutable copies of drafts that someone with the publish capability published. The
app serves its **live release**; editing the draft (`PATCH`, `create_app`, the agent's
`update_app`) never changes what people use. A new app is a draft with no release: nobody
launches it until it is published. Publishing and rolling back take the **publish
capability** (`403 app_forbidden`, `publish`: a builder without it, a user, a reader, a viewer
of the space, and the agent, which has no tool for either) in a space the caller may write (`403`
otherwise; `404` for anything of another space or workspace), and neither changes a single row.
Releases are never edited or deleted; the history lasts as long as the app.

Every route here is under `…/apps/{app}`. Each change names the app's `version` and, like every
change of the app, answers `409 app_changed` with the app as it is now if it changed since: two
people editing the draft never overwrite each other, and a publish is of the draft its
publisher read.

#### `POST …/apps/{app}/publish`

`{"version": 4, "acknowledge": [{"change": "field_removed", "field": "notes"}]}`. Makes the
draft the next release (its number is one more than any before) and the live one, and answers
`200` with the app. An optional `note` is plain text of at most 500 characters, stored on the release and visible to those who may read its history. First the server checks the draft against the catalog again (`400`), then
against **the app's rows**. Changes of the collection against the live release that stored rows
are affected by are **schema changes that must be acknowledged**, by naming each one in
`acknowledge` and nothing else:

| `change` | When |
|---|---|
| `field_removed` | a field is gone, and some row has a value for it (the value stays in the row, unseen) |
| `field_type_changed` | a field's type changed, and some row has a value for it; **a field that becomes a location or a signature field** is always one, whatever the rows hold, since what it takes from then on is locked once stored |
| `field_required` | a field became required (or was added as required), and some row has no value for it |
| `field_narrowed` | a field's `max_length`, `min` or `max`, or a choice's `options`, now refuses a value some row has |
| `field_required_when` | a field gained a `required_when` rule, or its rule changed, and some row lacks the field where the new rule requires it |

A change no stored row is affected by (a new optional field, a looser limit, a field nobody
filled in) needs no acknowledgement. Without the exact acknowledgement the answer is `409
app_migration_required` with `params.changes`, the list of `{change, field}` the publish makes
(never rows or values), and nothing is published; acknowledging a change the publish doesn't
make is `409 app_migration_unneeded`, and a malformed list `400 app_migration_invalid`. The
acknowledgement is the whole migration: **rows are never rewritten**. Rows that don't fit the
new collection stay as they are: a value of another type than its field's is left out of what
the app shows, and an update of such a row must give the fields that don't fit. A draft equal
to the live release is `409 app_nothing_to_publish`.

The rows are looked at only for a publisher who reads every record (read scope `all`). For
anyone else the publish is judged by the two collections alone, as if every row were affected:
every removed or retyped field, every field that became (or was added as) required, and every
tighter `max_length`, `min` or `max` is to be acknowledged, whether or not a row is affected
(the table above says when a change is one for a publisher who reads the rows). So the
answer is the same for a bound that some row breaks and one that none does, and repeated
publishes read nothing out of the data.

#### `POST …/apps/{app}/rollback`

`{"version": 4, "release": 2}`. Makes an earlier release the live one: the app serves it as
published, with the rows as they are now, and **no data is rolled back**. The draft is left
as it is (it then differs from the live release, and publishing it makes a new release, not a
return to the one before). A release whose collection **is the live one's** (a release that
changed only the screen, actions or summaries) is never judged by the rows, for anyone: nothing
about how the rows are read or written changes, and the answer is the same whatever they hold
(rows may not fit the live collection after a publish that acknowledged it, and a refusal would
tell which). A release with another collection is refused (`409 app_release_incompatible`,
`params.fields` the fields that don't fit, never rows) unless every row fits it: its required
fields present, every value of its field's type and within its limits; fields it doesn't
declare are ignored, and kept. Whether the rows fit is told only to a publisher who reads every
record: for anyone else a rollback to a release whose collection isn't the live one's is `403
app_forbidden` (`read_records`). `409 app_release_already_live` for the live release,
`404 app_release_not_found` for one the app doesn't have. `200` with the app.

#### `GET …/apps/{app}/releases`

For those who may design or publish the app (`403 app_forbidden`, `design`, otherwise): the
history, newest first, without definitions:
`{"releases": [{"number": 2, "definition_version": 1, "requires": […], "published_at": "…",
"published_by": {…}, "live": true, "live_since": "…"}, …]}`. `live_since` is when it became
live: its publish, or a rollback to it.

#### `GET …/apps/{app}/releases/{release}`

The release with its `definition`, for the same callers; `404 app_release_not_found`.

**Capabilities.** A release records `definition_version` and `requires`
([The definition](#the-definition)). The web app's catalog knows a set of capabilities and a
definition version (`web/src/apps/catalog.tsx`, held to the server's by
`internal/apps/testdata/catalog.json`); a release that needs one it doesn't know is not
drawn: the app shows that it must be updated, and the page reloaded, instead of a broken
screen. Every existing app became release 1, live, with its current definition also as its
draft, when this arrived; nothing about who can use it changed.

## Release highlights

A signed-in workspace member can read the approved, packaged changelog.
`GET /api/workspaces/{workspace}/releases` returns
`{"notes":[{"version":"v1.2.3","highlights":{"en":"…","pt-BR":"…"}}]}` for Home,
or `{"notes":[]}` when dismissed or no matching changelog is installed.
`highlights` maps a language tag to the text in it; `en` is always there and the
web app shows the person's language, falling back to `en`. Responses are uncached.
`POST /api/workspaces/{workspace}/releases/{version}/dismiss` with `{}` hides
the running release for this person in this workspace only (204, idempotent); another
workspace of theirs still offers it, and leaving a workspace forgets what was
dismissed there. An older tab cannot dismiss a newer release (404 for a different or
absent tag, and for someone who isn't a member of the workspace, or stopped being one while
the request ran: nothing is stored then).

Settings → About uses `GET /api/workspaces/{workspace}/releases?history` for
the server’s installed changelogs, including dismissed releases. The newest
installations come first, ten per page. When the reply includes `before`,
append `&before={before}` to read the next page. Only approved highlights
are shown, formatted from their Markdown: HTML in them stays text, and an image is
only a link, so reading them asks no other host for anything. No operator notes,
update state or generated PR list is part of this API. Both routes require a browser session.

In admin workspaces, server operators also see a yellow dot by Server admin
and a Home link to Updates and backups when the updater reports a different
available version in a fresh report. This uses the existing operator-only
updates API and works for both release tags and main commits.

## Home widgets and pins

Each person has a **Home** page in a workspace. It has a chat composer, optional built-in
items, widgets from their apps, and **pins**, apps listed in the navigation after the platform's
pages. An app *offers* widgets and pins
in its definition ([`contributions`](#the-definition)); the person chooses which to use. A widget
is a bounded view, never markup of its own, and a contribution can't replace the platform's login,
settings, permission prompts or publishing controls: pins are one more link to launch an app, their
labels are plain text, and what a widget shows or does is the app's own surface and actions
(`GET …/apps/{app}/surface?widget=` and `POST …/apps/{app}/actions`), with the caller's access to
the app, so a read scope of `own` shows only their own records' summaries and an action needs
the capability it always does.

The app items on a person's Home are **placements**, each naming an app and, for a widget, one
of its widgets; they are stored per user and read back through the one place that answers app
access, so nothing about a placement is trusted. Reading Home gives each item as the caller
sees it **now**:

- an app the caller can no longer view (a lost role, a space they left, an app moved where they
  can't read it) or that was deleted is **left out** as if it were never placed, and comes back
  if they get access again;
- an app that is offline, was never published, or whose live release no longer has the widget is
  **unavailable**: `state` is `unavailable` with a `reason` (`offline`, `unpublished`, `removed`),
  and it has the app's name (the caller may view the app) and no widget, label or release;
- otherwise `state` is `ready`, with the `widget` (or, for a pin, its `label` and `screen`, else the
  app's name) and the live `release` (`number`, `definition_version`, `requires`) a client checks
  before drawing it.

Every route needs a session (`401`) and checks the workspace (`404` for another). Workspace routes
are under `/api/workspaces/{workspace}/home`; a person's placements are theirs alone (another's
id is `404`, never `403`).

### `GET /api/workspaces/{workspace}/home`

The caller's Home: `{"built_ins": […], "widgets": […], "pins": […], "hidden": […], "limits": {"widgets": 24,
"pins": 20}}`. An item is `{"id"?, "default_id"?, "source": "personal"|"default", "kind":
"widget"|"pin", "space_id", "app_id", "app_name", "app_icon"?, "widget_id"?, "widget"?, "label"?, "screen"?,
"state", "reason"?, "release"?, "can_manage"?}`. The defaults of the caller's shared spaces
come first, then their own in the order they chose; an item the caller placed themselves
replaces the same default. `hidden` are the defaults they hid.

### `PUT` and `DELETE /api/workspaces/{workspace}/home/built-ins/{kind}`

Add or remove one of the caller's own built-in items. Available kinds are `conversations`
(recent conversations), `knowledge` (a shortcut to the knowledge base), `boards` (a shortcut
to task boards), and `resume` (active conversations and the last builder session on this browser).
Both operations return `204`, including repeats, and an unknown kind returns
`404`. The selected kinds appear in `built_ins` and are kept per workspace membership separately
from app placements. The usual access rules apply to every destination they open.

### `GET /api/workspaces/{workspace}/home/available`

The apps the caller may put on Home or pin: those they may view, online and published, in the
spaces they read, `{"apps": [{"space_id", "space_name", "space_kind", "app_id", "name", "icon",
"widgets", "pin", "can_set_defaults", "defaults"}]}`. `can_set_defaults` and the `defaults` set
are only for those who may [set defaults](#shared-defaults) for the app.

### `POST /api/workspaces/{workspace}/home/items`

Places a widget or pins an app: `{"kind": "widget"|"pin", "space_id", "app_id", "widget"}`, with
`widget` for a widget only. `201` with the item, going last; placing what is already placed
returns it. `404` for a space of another workspace or an app the caller may not view,
`409 app_offline` or `app_not_published`, `404 home_widget_not_found`, `409 home_limit` (24
widgets, 20 pins per workspace), `400` for a request that isn't one of those shapes.

### `DELETE /api/workspaces/{workspace}/home/items/{item}`

Takes one of the caller's placements away. `204`; `404` for one that isn't theirs.

### `PUT /api/workspaces/{workspace}/home/order`

`{"kind": "widget"|"pin", "ids": […]}`: puts the caller's placements of that kind in the order
of `ids`, the ones not listed after them. All or nothing: an id that isn't theirs, of that kind,
or is listed twice is `400 home_order_invalid`. `200` with Home.

### `PUT` and `DELETE /api/workspaces/{workspace}/home/hidden/{default}`

Hides a default of a shared space the caller reads, from them alone, or shows it again. `204`,
idempotent; `404` for a default of an app the caller may not view.

### Shared defaults

The people who may **publish** an app of a shared space (the app's `publish` capability, which
every writer of the space has in an app without roles, and is the publisher role's in one with
them) may set its widgets and pin as defaults for the space's members, who see them unless they
hide them: a default changes what every member sees when they open taskto.ai, as publishing
changes what every member uses. Defaults are for the apps of **shared** spaces only, are bounded
(12 widgets and 8 pins per space), and go when the app moves to another space. Everyone who
reads the space may list them; they are seen only for the apps they may view.

- `GET …/spaces/{space}/home/defaults`: `{"defaults": […]}`, each item with `can_manage`, whether
  the caller may remove it.
- `POST …/spaces/{space}/home/defaults`: `{"kind", "app_id", "widget"}` as above. `201` with the
  item (`default_id`). A reader of the space `403`, someone who may write the space but not publish
  the app `403 app_forbidden` (`publish`), a private space `409 home_defaults_shared`.
- `DELETE …/spaces/{space}/home/defaults/{default}`: `204`, with the same rights; `404` for a
  default of another space.

## Desk terminals

`GET /api/workspaces/{workspace}/terminals` returns `enabled` and `ids` for
this login in this workspace. It never opens a shell. The session cookie is
required and bearer tokens are refused. The [isolated terminal worker](cli-workers.md#isolated-terminal-worker)
must be enabled, the person must be a current member and the workspace's CLI
account mode must allow their own accounts. No shared credentials are provided.

`GET /api/workspaces/{workspace}/terminals/live` upgrades to WebSocket from the
same origin only. Keep the original Host through the reverse proxy. The scheme
is HTTPS with secure cookies and HTTP in plain-HTTP development. JSON messages
on this connection control one shell. The initial message has `op` of `open`
or `attach`, with `cols` and `rows` from 1 to 1000. Attach also sends the
opaque `id` and `after`, the number of bytes already received. Only the session
that opened the shell can attach. Attaching replaces the previous connection.

The server sends `type` of `ready` with `id`, or `gone`, `limit` or
`unavailable`. Each `output` carries base64 `data` and absolute byte offset
`start` (zero if absent). A gap means older bytes have expired. `ended`
finishes the stream. Send `input` with text `data` up to 32 KiB, `resize`
with `cols` and `rows`, or `close` to terminate. Closing the socket detaches.
Logout, disablement, session expiry, loss of membership or personal CLI access,
worker disconnect and shutdown also terminate detached shells. The server
keeps no terminal data in a desk layout.

## Local terminals

A shell of the server's own account, for the one person of a server in `local` mode, from a browser on
the same machine ([cli-workers.md](cli-workers.md#terminals-in-local-mode)). Needs
`-local-terminals`. The routes take a browser session only: an access token is `403 token_refused`.

### `GET /api/me/local-terminals`

```json
{
  "enabled": true,
  "password_needed": true,
  "folders": [{"id": "home", "path": "/home/ana"}, {"id": "5f1c…", "path": "/srv/code"}],
  "terminals": [{"id": "9b2e…", "folder": "home", "opened": "2026-12-22T21:04:05Z"}]
}
```

`enabled` is `false`, with empty lists, when the setting is off, when the request isn't from this
machine and when the server has more than one account. `terminals` holds only those this sign-in
opened. `password_needed` is `true` until this sign-in has opened its first terminal.

### `POST /api/me/local-terminals`

`{"folder", "cols", "rows"}`, and `"password"` (and `"code"` with two-factor login) while
`password_needed` is `true`. `folder` is an `id` of the list, `cols` and `rows` are 1 to 1000. Any other
field is refused, so a request can name no path, program or variable. `201 {"id"}`.

| Answer | When |
|---|---|
| `404 not_found` | the setting is off |
| `403 local_terminal_elsewhere` | the request didn't come from a browser on this machine |
| `403 cross_origin` | another origin |
| `409 local_terminal_shared` | the server has more than one account |
| `403 local_terminal_password` | the password is needed and wasn't sent |
| `409 local_terminal_folder` | the folder isn't in the list, is gone or was replaced |
| `409 local_terminal_limit` | four are open |
| `500 local_terminal_start` | the shell didn't start |
| `503 local_terminal_start` | the server is stopping |

`local_terminal_opened` (no details) is recorded before the shell starts, in the transaction that
checks the password. `local_terminal_ended` has `reason` (`exited`, `closed`, `idle`, `expired`,
`lost`, `signed_out`, `another_account`, `server_stopped` or `not_started`) and `minutes`. Neither
names the folder.

### `DELETE /api/me/local-terminals/{id}`

Ends a terminal that this sign-in opened, attached or not. `204` once it has ended, and
`404 not_found` for one that already ended or that another sign-in opened. The other refusals are
those of the opening.

### `GET /api/me/local-terminals/{id}/live`

A WebSocket from the same origin, with the same refusals. The first message is
`{"op": "attach", "after", "cols", "rows"}`, `after` being the bytes already received. Then `input`
with `data`, `resize` with `cols` and `rows`, or `close`, which ends the shell. The server sends
`ready`, `output` with `start` and base64 `data`, `ended` with `reason`, or `gone` for a terminal that
has ended or that another sign-in opened. Attaching replaces the previous connection.

## Desks

Each member has a main desk in each workspace. The layout stores only the window arrangement and route paths.
The pages named by those paths load their own data and apply their usual access checks. Layouts are
per person and workspace, so they follow the person across devices. The main desk is created on its
first save. Reading it never writes to the database. A desk id belonging to another person or
workspace is `404 not_found`.

These routes need a browser session and workspace membership. Access tokens are refused.

### `GET /api/workspaces/{workspace}/desks`

Lists the main desk first, then the named desks in the person's own order (`position`, then
creation). Before the main desk has been saved, it is returned
as `{"id":0,"name":"","updated_at":""}`; after its first save it is listed with its own id, which
stays. A read does not create a row.

### `GET` and `POST /api/workspaces/{workspace}/desks/{desk}/items`

Named desks also have a color and private links. GET returns `color` and an `items` array,
newest first. Each item has an id for removal, a target and, when available, a title.
A personal space sets `personal`. A link that can no longer be read returns just its id.
Every read and addition checks the current space, app view or conversation access in
the same transaction. A link grants no access. Deleting a desk removes only its links.
The personal export includes the color and links as `contents` on each named desk. It omits all item titles.

POST accepts one operation and returns 204. Send `{"color":"green"}` (blue, green,
orange, red or the empty string to clear), `{"remove":9}`, or `{"add":{"conversation":7}}`.
Other targets are `{"space":3,"app":5}` and `{"space":3,"folder":"plans/June"}`.
A folder is a path within the space and can be empty or missing. The Files & Docs route item
is `folder:3:plans/June`, encoded as one segment. The web app adds conversations and
apps when opened on a named desk. Folders are added explicitly. A folder whose route, as the web app builds it, would be longer than a tab's 512 bytes
or not a valid route is refused with `400` `desk_invalid` and reason `invalid_folder`. Repeating an addition
is harmless. Each desk holds up to 200 links (409 `desk_full`). The desk list includes
each chosen color. These edits leave the layout version alone.

### `GET /api/workspaces/{workspace}/desks/{desk}`

`{desk}` is `main` or a desk id. Before its first save, `main` returns
`{"id":0,"name":"","layout":{"v":1,"focus":"","root":null},"version":0,"updated_at":""}`.

### `PUT /api/workspaces/{workspace}/desks/{desk}/layout`

Saves a layout using optimistic concurrency. The request is `{"version":0,"layout":{...}}` for a
new main desk, and each successful save increments the version. If another save has changed the
version, the server returns `409` with code `desk_changed` and the current desk in `current`.

A version 1 layout has `v: 1`, a `focus` group id and a `root` node. A node is either a group with
`group`, `tabs` and `active`, or a split with `split` (`row` or `column`), `sizes` and `children`.
Groups contain 1 to 20 tabs; there are at most 6 groups and 60 tabs, and at most 3 levels of nodes.
Splits have 2 to 4 children and each size is from 0.1 to 0.9, with the sizes adding to 1 within
0.01. A tab may carry `side`, `{"collapsed":true|false,"width":N}`, the state of the list beside a page
such as Conversations: `width` is a whole number of pixels from 200 to 600 (`invalid_side`
otherwise; a width that isn't a whole number, an unknown field or another type is `invalid_json`),
`"side": null` is dropped, and a tab without it is stored as before. It stays with the tab when it
moves or is copied. Group and tab ids are distinct lowercase letters and digits, 1 to 16 characters. Paths are
at most 512 bytes and must stay under the request's workspace, with one of `home`, `conversations`,
`knowledge`, `boards`, `apps`, `notifications`, `settings`, `admin` or `server` as the first route, optionally followed
by one segment that has no slash, backslash, `?`, `#` or control character as written, and is
neither `.` nor `..`; after percent-decoding it still has no backslash or control character and is
still neither `.` nor `..`, and (except under `knowledge`) no slash. A percent-encoded `?`, `#` or
other character stays inside its segment, so it is allowed. Under `knowledge` the segment is what
the web app builds for a document, `<space>:<path>` percent-encoded as a whole, so a document in a
folder (`3%3Afolder%2Fnotes.md`) is allowed: after the `<space>:` prefix every folder or file name
in the decoded path must be non-empty and neither `.` nor `..`, so a leading, trailing or doubled
slash and `..` are refused. Unknown fields, other workspace paths, malformed layouts, and layouts
larger than 32 KiB, as sent or as stored, are refused; invalid layouts return `400` with code
`desk_invalid` and a closed `reason` code: `active`, `focus`, `invalid_group`, `invalid_id`,
`invalid_folder`, `invalid_json`, `invalid_node`, `invalid_path`, `invalid_side`, `invalid_sizes`, `invalid_split`,
`too_deep`,
`too_large`, `too_many_groups`, `too_many_tabs` or `version`. The web app shows each in the
person's language.

The 32 KiB is the layout's own size: a layout of exactly 32 KiB is accepted, one byte more is
`desk_invalid` with `too_large`. The request's body, which wraps the layout in `version` and
`layout`, may be up to 1 KiB larger; a body beyond that is `413 request_too_large`, except where the
first problem the server reads in it comes before the limit (a complete trailing token such as `"x"`
followed by whitespace past the limit is `400 invalid_json`; see the order of checks under
[Named desks](#named-desks), which every desk route follows). A save by id
answers with the desk its own write stored.

### Named desks

A person can keep up to 20 named desks in each workspace next to the main desk, for example one per
client. A named desk is the same kind of desk: a layout of route paths, saved with
`PUT …/desks/{desk}/layout` by its id. Names are the person's own: two people (or two workspaces)
can use the same name. Within one person and workspace a name is trimmed, 1 to 60 characters with no
control character, and unique **ignoring case** (`Acme` and `acme` are the same name; boards and
apps are not held to this, and the stored spelling is the one given). Which desk is open is a
choice of each device; the server keeps no "current desk". The main desk's id (once it has been
saved) and `main` are both refused by rename and delete with `400 desk_main`; for those two, every
other id that is not the caller's desk in this workspace is `404 not_found`. The order route takes
ids in its body and answers only `desk_order_invalid` for any that are not the caller's own named
desks. The body is read once, in order, up to its limit, and the first problem decides the answer.
The server reads the one JSON value, then asks for one more token, which must be the end of the
body. A fault the reader meets before the limit is `400 invalid_json`, even when the whole body is
also over its limit: a syntax error, a field the route does not know, or a trailing token that the
reader has read in full and that is not whitespace (for example `{"ids":[]} "x"` or
`{"ids":[]} {}`, with any amount of whitespace after it). A size error met while the reader is
still reading is `413 request_too_large`, and it wins over everything that comes later in the body:
a value that is unfinished when the limit is reached, a trailing string or number that runs past the
limit before it ends (for example `{"ids":[]}` followed by a quoted string of 4,096 characters,
which is `413`, not `400`), and whitespace alone after a valid value. Creating, renaming, deleting and
ordering desks are not audited, and a person's desks go with their membership.

- `POST /api/workspaces/{workspace}/desks`: `{"name": "Acme", "layout": {...}}`. `layout` is
  optional: without it (or `null`) the desk is empty, and with it the layout is checked as a save
  is (`400 desk_invalid`), so the web app can send a copy of the open desk. `201` with the desk
  (`version` 1, last in the order). `400 desk_name_invalid`, `409 desk_name_taken`, `409 desk_limit`.
- `PATCH /api/workspaces/{workspace}/desks/{desk}`: `{"version": 1, "name": "Acme Inc"}`. It needs
  the stored `version`, and a stale one is `409 desk_changed` with the stored desk in `current`
  (the web app then asks again with that version). A rename does not raise the version, which
  counts layout saves, so it never makes another device's layout save conflict. `200` with the
  desk; its layout is untouched. The same name errors as creating, and a desk may change the case of its own name.
- `DELETE /api/workspaces/{workspace}/desks/{desk}`: `204`. The desk's id is never given to
  another desk.
- `PUT /api/workspaces/{workspace}/desks/order`: `{"ids": [3, 1, 2]}`, the person's named desks
  (never the main desk) each exactly once; anything else is `400 desk_order_invalid` and changes
  nothing. `ids` is required and must be an array: `{}`, `null` and `{"ids": null}` are
  `desk_order_invalid` too, and `{"ids": []}` is accepted only when the person has no named desks. `200` with the list, as `GET …/desks` answers it.

## Integrations

An integration is a workspace admin's connection to an account at an outside service. The
first kind is `payments`, with Stripe and Square as providers. The providers are a closed list
in the server's code; see [integrations.md](integrations.md). Every route below is **session
only**: an access token, and with it MCP, is refused (`403`), and nothing here is offered to
the agent. Every query is scoped to the workspace in the path, so another workspace's
integration is a `404`.

An integration looks like this:

```json
{
  "id": 3,
  "provider": "stripe",
  "kind": "payments",
  "name": "shop",
  "display_name": "Shop",
  "mode": "test",
  "settings": {},
  "max_amount_minor": 500000,
  "currencies": ["EUR", "USD"],
  "secrets": {"api_key": "set", "webhook_secret": "not set"},
  "webhook_url": "https://taskto.example.com/hooks/0123456789abcdef0123456789abcdef",
  "webhook_url_changed": false,
  "disabled": false,
  "disabled_at": null,
  "spaces": [12],
  "approval_spaces": [],
  "other_spaces": 0,
  "email_replies": false,
  "created_at": "…",
  "updated_at": "…",
  "last_event_at": null
}
```

- **`provider`**: a registry id (`stripe` or `square` today). It can't change.
- **`name`**: 1–40 characters of `a-z 0-9 . _ -`, starting with a letter or digit, unique per
  workspace. It can't change. **`display_name`**: up to 100 printable characters; defaults to
  `name`.
- **`mode`**: `test` or `live`, never sent: it is read from the API key's prefix (Stripe's
  `sk_test_` or `sk_live_`, and the restricted `rk_` keys) or from the `environment` setting
  (Square), so it can't disagree with the credentials.
- **`settings`**: what the provider needs that isn't secret, a flat object of short
  identifiers or choices (Stripe has none; Square has `environment`, `sandbox` or
  `production`, and `location_id`). Never a URL: a setting can't point a call anywhere.
- **`max_amount_minor`**: the admin's ceiling for one payment, a whole number from 1 to
  1 000 000 000 000, in the smallest unit of the currency. **`currencies`**: 1 to 20 distinct
  ISO 4217 codes from the server's closed list ([`integration-providers`](#get-apiworkspacesworkspaceintegration-providers)).
  An app's definition never sets either. Both are only for a provider whose kinds include
  `payments`: an integration of any other provider (`files`) has neither in its reply, and a
  request that sends either is refused with `integration_limit_invalid`.
- **`secrets`**: **write-only**. Each secret the provider declares (`api_key` and
  `webhook_secret` for a payments provider, `client_secret` for an OAuth client) is `"set"` or
  `"not set"`, never the value. A secret is sent in `secrets` on create or `PATCH`, of the shape
  the provider's own have and at most 258 characters (1,024 for a `meta` access token; a Stripe publishable key `pk_…` is
  refused as an API key, with `integration_secret_invalid`); a value that doesn't fit is
  refused without quoting it. A secret is replaced by sending a new one and can't be removed; to stop using
  an account, disable the integration or delete it. A replaced webhook secret keeps verifying
  events for a day (for the provider's own rotation overlap). The `meta` provider has one more, optional
  secret, `instagram_access_token`, used only for Instagram replies and only on an integration that has both
  a WhatsApp phone number ID and an Instagram account ID (anywhere else it is refused with
  `integration_secret_invalid`, as it is when it equals the access token, or when a request would put
  the stored token of one channel in the other's field). Each token goes in its own field, and the server can't
  tell by their shape which is which. If a stored counterpart can't be opened and the request doesn't replace it,
  the update is refused with `integration_secret_unreadable`: send both tokens to replace them.
- **`webhook_url`**: the address to register at the provider for its events
  ([`POST /hooks/{public_id}`](#post-hookspublic_id)), `null` when the server has no
  `-public-url`: webhooks are then unavailable, and always `null` for a provider with no
  `webhook_secret` (an OAuth client receives nothing there). It holds a random 128-bit id and no secret, and
  is made from the current `-public-url` each time, so it follows a change of it. The
  integration's `webhook_secret` is what verifies what arrives there. `last_event_at` is when the
  last verified event came.
- **`webhook_url_changed`**: `true` when the address the `webhook_secret` was last saved for (the
  `webhook_url` of that moment) isn't `webhook_url` any more: the public URL changed, or is gone.
  The provider still sends to the old address, and Square signs each delivery over it, so its
  deliveries are verified against that address until the admin registers the new one at the
  provider and saves the `webhook_secret` again (the same value is fine), which records the new
  address and makes this `false`. `false` when no address was recorded.
- **`spaces`**: ids of the spaces whose apps may use the integration **that the caller may
  manage**: their own private space and the workspace's shared spaces (archived ones too, so
  they can be taken out). Another person's private space is never in it: **`other_spaces`**
  counts the integration's allowed spaces the caller can't see, which they can't change
  either. A new integration has none.
- **`approval_spaces`**: the ones of `spaces` that an app's approval allowed (`allow_space`)
  rather than an admin: they go with the approval, when it is revoked or its app moves or is
  deleted, unless an admin keeps them (`keep`, below).
- **`email_replies`**: `true` for a mailbox (`email_imap`) that is switched on and whose outgoing
  settings are complete (`smtp_host`, `smtp_port` 465 or 587, `from_address`, the login and a
  saved app password), by the same test the send and the reply channel use; `false` for a mailbox
  that only receives, one that is switched off, and every other provider. It says the mailbox
  can send, not that an app may: an app still needs an admin's approval and the mailbox must be
  allowed in its space. It opens the saved password: a mailbox whose password the server cannot
  open (a restore with another server key, for example) is `false`, as the reply channel reports none for it.

### `GET /api/workspaces/{workspace}/integration-providers`

Admin only. What a form needs to connect one: `{"providers": [{"id", "kinds", "secrets":
[{"name", "required"}], "settings": [{"name", "options", "required"}]}], "currencies": […],
"exponents": {"EUR": 2, "JPY": 0, …}, "max_amount_minor": …, "webhooks_available": bool,
"managed_sign_in": bool}`. `managed_sign_in` is true only when the operator set a managed sign-in broker;
then a Google Drive integration may be created without a client ID and secret (below).
`exponents` is the server's number of decimals for each of `currencies`, the unit
`max_amount_minor` is in; show an amount with it, not with the browser's own table (which
differs for a few currencies). It is the provider's unit: COP, HUF and IDR have two decimals, and
ISK too, its decimals always `00`.

### `GET /api/workspaces/{workspace}/integrations`

Admin only. `{"integrations": [integration, …]}`, oldest first.

### `POST /api/workspaces/{workspace}/integrations`

Admin only. `provider`, `name`, `secrets` (with the provider's required ones), `settings`
(the provider's required ones) are required (a Google Drive integration may leave `secrets` and `settings` out or empty, below), and so are `max_amount_minor` and `currencies` for a
payments provider (and refused for any other); `display_name` is optional. A Google Drive integration is
the one case that may have no `client_id` and no `client_secret`: only when `managed_sign_in` is true, with neither
given and no `hosted_domain`; one without the other, or a domain restriction without them, is
`integration_secret_required` or `integration_setting_invalid` as before. Unknown fields are refused. `201` with the integration; `400` for
an invalid field (`integration_provider_unknown`, `integration_name_invalid`,
`integration_secret_required`, `integration_secret_invalid`, `integration_setting_invalid`,
`integration_limit_invalid`, `integration_currency_invalid`); `409` if the name is taken, the
workspace has 20 integrations or the webhook secret is one another integration uses
(`integration_webhook_secret_reused`).

### `GET /api/workspaces/{workspace}/integrations/{integration}`

Admin only. The integration, or `404`.

### `PATCH /api/workspaces/{workspace}/integrations/{integration}`

Admin only. Any of `display_name`, `settings` and `currencies` (each replaces the whole
value), `secrets` (replaces the ones named), `max_amount_minor` and `disabled`; the rest stay. For a provider
with a client secret the result must hold both a client ID and a client secret or neither (neither only for a
Google Drive integration while `managed_sign_in` is true): a client ID without a secret is
`integration_secret_required`, a secret without a client ID `integration_setting_invalid`. A request that
sends neither `settings` nor `secrets` (a rename, `disabled`) leaves the client as it is, so an integration
that has no client can still be renamed or switched off after the operator removed the broker; sending
`settings` or `secrets` that would leave it without a client needs the broker (with the broker off,
`settings: {}` on such an integration is `integration_setting_invalid`). An empty `secrets: {}` names
no secret, so it replaces none: it is a `200` no-op, with the broker on or off, and changes nothing and
records no audit event. An empty `settings: {}` replaces the whole value: on a Google Drive integration
with no client it is refused with `integration_setting_invalid` unless the broker is set. Once a request
passes that check, a `settings: {}` sent when the stored settings are already empty writes nothing
(`updated_at` is unchanged and no audit event is recorded).
`disabled: true` switches the integration off (nothing sends or receives through it, and its
approvals and events are kept) and `false` back on. `200` with the integration; `400` for an
invalid field or an attempt to change the name or provider; `404`; `409
integration_mode_change_refused` (`params.count`) when the new key or settings would switch the
integration to the other mode (test or live) while payment links made in its current mode may still be
paid: their payments could no longer be checked or recorded. Nothing changes; the admin waits until those
links are paid or expire (or, for one whose outcome is unknown, confirms that none exists), then sets
the key. A new key of the same mode can be set at any time. A `409 integration_secret_unreadable`
(`params.secret`) is a `meta` integration whose other token can't be opened while the request replaces only one
of them: nothing changes, and a request that sends both tokens repairs it.

### `PUT /api/workspaces/{workspace}/integrations/{integration}/spaces`

Admin only. `{"spaces": [id, …]}` replaces the allowed spaces **among the ones the caller
manages**. An admin may allow their own private space and the workspace's shared spaces,
whether or not they are a member; any other space, another person's private space or another
workspace's, is `404 space_not_found` and nothing changes. The integration's allowed spaces
the caller can't manage (another admin's private space) stay as they are, whatever the list.
`200` with the integration, as the caller sees it.

Saving the list never changes who a grant belongs to: a space in `approval_spaces` that the
list names stays the approval's. To keep one after its approval ends, the request names it in
**`keep`**: `{"spaces": [id, …], "keep": [id, …]}`. Each id in `keep` must be in `spaces`
(`400 bad_request` otherwise and nothing changes); one that is not an approval's grant is
left as it is. Each request that keeps a space records an `integration_spaces_kept` event
([audit.md](audit.md)).

### `POST /api/workspaces/{workspace}/integrations/{integration}/check`

Admin only, no body. Looks at what the server holds: the provider's required secrets are set,
open with the server's key and the settings are the provider's. It doesn't call the
provider in this version (`remote` is `false`). `200`, always, with
`{"ok": true, "remote": false}` or `{"ok": false, "remote": false, "code": "…", "params": {…}}`
(`integration_secret_required`, `integration_secret_unreadable`, `integration_webhook_secret_shared`,
`integration_setting_invalid`). The `shared` one says another integration has this one's webhook
secret (an old install can: it is refused now), so deliveries signed with it open neither; it names
neither the integration nor its workspace.
It never carries a provider's reply or a secret. `404` for another workspace's integration.

### `GET /api/workspaces/{workspace}/integrations/{integration}/events`

Admin only. The integration's stored events, newest first
([applying events](integrations.md#applying-events)): `{"events": [{"id", "kind", "source", "state",
"code", "amount_minor", "currency", "livemode", "attempts", "occurred_at", "received_at",
"processed_at", "retriable"}], "next_before": 0}`. `state` is `pending`, `running`, `applied`,
`ignored` or `failed`; `code` (absent for an applied event) is why it was not applied, one of the
`integration_event_*` codes and `integration_amount_mismatch`; `retriable` is true for a failed
event. `?state=` narrows to one state, `?limit=` (1 to 100, 50 without it) bounds the page and
`?before=` continues after a page with `next_before`, which is `0` on the last. An event holds no
record, app, space, token or provider id, and no body. `400` for a bad parameter; `404` for another
workspace's integration; `403` for a member.

### `POST /api/workspaces/{workspace}/integrations/{integration}/events/{event}/retry`

Admin only, no body. Puts a **failed** event of this integration back to wait for the worker, with
its tries counted anew, for once what was wrong is fixed (an approval, a switched-off integration, an
app that was offline). Applying it again is safe whatever happened before. Recorded in the audit
log (`integration_event_retried`), in the same transaction as the reset. `200` with the event;
`404 integration_event_not_found` for an event that isn't this integration's (and
`integration_not_found` for another workspace's integration); `409 integration_event_not_retriable`
for one that didn't fail.

### `GET /api/workspaces/{workspace}/integrations/{integration}/payment-links/unresolved`

Admin only. The payment links of this integration whose outcome at the provider is unknown and that
have no object, in the spaces the admin manages (another person's private space is not listed):
`{"payment_links": [{"effect_id", "app_id", "app_name", "space_id", "record_id", "amount", "currency", "since",
"waiting", "can_confirm", "object_id", "code"?, "params"?, "attempts"}]}`. `effect_id` is the entry's number, as in the app's effects; `amount` is
decimal text with the currency's decimals; `since` is when the outcome became unknown. `waiting` is
true while the server still looks (nothing is asked of the admin); `can_confirm` is true once the
entry failed with `integration_outcome_unknown`, and only if nothing of the reference was ever seen at the
provider and none of its keys was resolved (otherwise a confirmation is refused, see below).
`object_id` is the provider's id of an object of the waiting key that the server saw and couldn't
resolve (an answer named it, or a lookup found it carrying the key's token but couldn't read its amount,
or found it asking another amount or currency), `""` when none: `can_confirm` is then false, and an
admin checks that object at the provider; a retry of the entry adopts it once a lookup can check it.
`attempt_seq` is the number of the attempt that waits (the reference's current key, from 0) and
`attempt_sends` how many calls went out under it so far: a confirmation names both.
When `waiting` and `can_confirm` are both false the lookup stopped, and `code` is the code the entry
failed with (for example `integration_account_changed`), which clients say in words; it is left out
otherwise. `params` are the values that code's message names, as the entry failed with them (for
`integration_amount_above_max`, `{"max", "currency"}`), left out when there are none. `attempts` is every try at the payment, oldest first (every idempotency key of the
reference, not only the current one), for an admin to look for at the provider: `{"reference", "kind",
"object_id", "object_verified", "account_id", "mode", "first_sent_at"}`. `reference` is the attempt's
random token, which the call carried as `client_reference_id` (`kind` `checkout_session`) or as
`metadata[taskto_ref]` (`kind` `payment_link`); `object_id` is an object seen for the attempt (`""`
when none) and `object_verified` whether TaskTo accepted it for this attempt (`true`: a create response's object, or a lookup that matched the payment's amount and currency) or only saw it (`false`: for example a lookup whose amount or currency did not match). A seen but not accepted object blocks a new payment link until a person checks it at the provider;
`account_id` and `mode` (`"test"` or `"live"`) are the provider's account and the key's mode the
reference was made under, `""` when not recorded; `first_sent_at` is when the first call under the
reference went out, `""` when none did. Nothing sealed is in it, and never a key of the provider's
account. `403` for a member, `404` for another workspace's integration.

### Confirm that no payment link exists

`POST /api/workspaces/{workspace}/integrations/{integration}/payment-links/{effect}/confirm-no-link`

Admin only, body `{"attempt_seq": 0, "attempt_sends": 3}`: the attempt the admin checked, as the
list above showed it (both required). For a payment link whose entry failed with `integration_outcome_unknown`: the
admin checked the provider's account for an object of the reference (a Payment Link's
`metadata.taskto_ref`, a Checkout Session's `client_reference_id`, holding any of the reference's
tokens) and found none. The key whose outcome was unknown is recorded as abandoned (its record stays),
**exactly one** new key is allowed for the reference, and the entry is queued again as it was, run as
the user who acted with their access then. Recorded in the audit log
(`integration_new_link_allowed`). `204`. `403` for a member; `404` for an entry that isn't of this
integration, or is in a space the admin doesn't manage; `409 integration_nothing_to_confirm` when the
entry isn't waiting for this decision (not failed with that code, the link was found, or it was
confirmed already: a second request never allows a second key); `409 integration_link_attempt_changed`
when the attempt named is not the one that waits now, or another call went out under it since it was
listed (the entry was retried): what the admin checked at the provider is not all that may be there,
so they read the list again and check again; `409 integration_link_not_confirmable`
when the server saw something of the reference that contradicts "none exists" (any of its keys has an
object on record: a call's answer named one, or a lookup found one by the key's token, and its state
could not be read) or any of its keys was already resolved (an earlier key whose object was seen
expired, or that an earlier confirmation abandoned). Both are checked in the transaction that allows the
new key. So a confirmation is possible only once per reference, for its first key: if the new key's call
too has an unknown outcome, the entry fails with `integration_outcome_unknown` again and a person
reconciles it in the provider's account. The flow is in
[integrations.md](integrations.md#payment-links).

### `DELETE /api/workspaces/{workspace}/integrations/{integration}`

Admin only. `204`, with its secrets and allowed spaces; `404`; `409 integration_in_use` while
something names it (an app's approval): disable it instead.

### `GET /api/workspaces/{workspace}/integrations/{integration}/connection`

A browser session member may read their own file connection state (Google Drive or Microsoft Files) for an
enabled integration allowed in a space they can read. The response is `{"state", "account",
"managed_available", "custom_available"}`. `state` is `connected`, `disconnected`, or `reconnect` after a failed
renewal, or when a token that has ended cannot be renewed (a managed connection when no broker, or another
broker, is configured). `account` is the label of the caller's own connection (the Google account's email, or the Microsoft
account's mail address or sign-in name), or `""` when there is no connection or the provider did not give one.
Only a managed Google sign-in saves a connection without a label, when Google's answer is missing or not an
address; a Microsoft Files sign-in and a custom Google one refuse the sign-in when no address comes back, so
they never have a connection with no label. It is never another member's, and no admin route returns it.
For a connected Drive account, `drive_source` identifies the actual sign-in method (`managed` or
`custom`) and `drive_scopes` lists the known grants saved for the caller's connection
(`drive.readonly`, `openid`, `email`). The list is omitted when empty. Neither field appears for
disconnected or expired accounts or for Microsoft Files.
The web app names the provider in its text: "Google account" or "Microsoft account".
`managed_available` is true only when a broker is set, the integration is Google Drive with no client ID, no
client secret and no `hosted_domain`; `custom_available` is true only when it has both a client ID and a client
secret. It contains no credentials and is not cached. An inaccessible integration is `404`; access tokens are
refused.

### `POST /api/workspaces/{workspace}/integrations/{integration}/connect`

A browser session for a workspace member who can read at least one space allowed by the
enabled OAuth integration. Responds with `200 {"url":"…"}` and a short-lived callback cookie.
Open the returned URL in the same browser to authorize the connection. A new attempt
replaces any unconfirmed attempt for that member and integration. While an exchange is
in progress, another start for the same connection returns `429 integration_oauth_state`.

### `POST /api/workspaces/{workspace}/integrations/{integration}/managed-connect`

Only when the operator set a managed sign-in broker (`managed_oauth_url`); otherwise the route does not exist
(`404`). A browser session member of a workspace with an enabled Google Drive integration allowed in a space
they can read. No body. `200 {"handoff", "url"}`: open `url` (Google's consent address) in the same
browser, then confirm with the finish route below. A handoff lives ten minutes. A new start replaces the
member's earlier handoff for the integration, but only once it is admitted: a start that is refused leaves the
earlier handoff as it was. A person may make six starts in ten minutes (a fixed window per person, whatever the
login); a start the broker could not make gives its slot back. `429 integration_oauth_state` for a start while
another start or confirmation of the same connection is in progress or a seventh start in the window;
`400 integration_oauth_state` when the server already holds the most open handoffs it keeps (1,024, for all
members together) and the start would add one; a start that replaces the member's own handoff for the same
integration is still admitted at that limit, subject to the other checks.
`403 token_refused` for an access token, `404 integration_not_found` for an integration the member cannot
use, `409 integration_managed_unavailable` when the integration limits accounts to a domain,
`502 integration_provider_unreachable` when the broker cannot make the start,
`409 integration_managed_credential` when this server has no credential set for the broker or the broker
refused it ([the credential](#managed-sign-in-credential)): nothing was started, and a start after the operator
fixes it works. Not cached.

### `POST /api/workspaces/{workspace}/integrations/{integration}/managed-connect/{handoff}/finish`

The same conditions. The member's confirmation after consenting. `202 {"state":"pending"}` when Google has not
finished (the handoff stays; confirm again), `200 {"state":"connected"}` when the connection is saved (an
`integration_connection_created` audit event is written with it). `400 integration_oauth_state` for a
handoff that is unknown, older than ten minutes, already used, replaced, another person's or login's, being
confirmed by another request at that moment, or whose integration (its settings, allowed spaces or the member's
login) changed since the start while the member can still use it; `404 integration_not_found` or
`409 integration_managed_unavailable` when the member lost access or the integration began to limit accounts to a
domain; `502 integration_oauth_refused` when authorization failed; `502 integration_provider_unreachable` when the
broker cannot be reached or answers badly; `409 integration_managed_credential` when this server has no
credential for the broker or the broker refused it, which leaves the handoff as it was (unless it expired), so
the member confirms again once the operator has fixed it. A request refused because another confirmation is in progress, or
because the handoff is not the caller's, changes nothing: the handoff stays for the confirmation that is running.
Any other outcome except `202` ends the handoff, and a new start makes another. Never carries a token.

### Managed sign-in credential

Only when the operator set a managed sign-in broker (`managed_oauth_url`); otherwise the routes do not exist
(`404`). One credential for the whole server, `<instance id>.<secret>` as the broker's operator issued it
([instance credentials](oauth-broker.md#instance-credentials)); it is sent to that broker on every call and kept
sealed. Write-only: no reply holds it, and every reply is `{"credential": "set"|"not set"}`, not cached.

- `GET /api/workspaces/{workspace}/managed-oauth/credential`: whether it is set. It reads `not set` when the
  stored value was set for another broker address than the one configured now, or can't be opened.
- `PUT …/managed-oauth/credential` with `{"credential": "…"}` (at most 1 KiB, no other field, and none twice): sets or replaces it.
  `400 managed_credential_invalid` when it isn't `<id>.<secret>` (the id 1 to 40 of `a-z0-9-` and not starting with `-`, the secret 32 to
  128 of `A-Za-z0-9_-`), `400 invalid_json` for any other body; the old value is kept.
- `DELETE …/managed-oauth/credential`: removes it (the server then makes no broker call).

Operator only (an admin of the workspace the server's setup made, checked again in the same transaction as the
write): an admin of the URL's workspace who isn't the operator, including the admin of a workspace made later, gets `403 operator_only`, a member of it `403 admin_only`, and someone who isn't a member of it `404 workspace_not_found`; and a browser session
(`403 token_refused` for an access token, even with a session cookie). Each change that happened records
`managed_oauth_credential_set` or `managed_oauth_credential_cleared` in the setup workspace's audit log, whatever
workspace the URL names, with no details; a refused request records nothing. A call to the broker that began before
a change may finish with the old value; every call that begins after it uses the new one or sends nothing.

### `GET /oauth/callback`

The provider redirects the browser here. The request validates the callback cookie, live
browser session and unexpired attempt, then shows a confirmation form. The GET leaves
the attempt unused. HEAD returns `405`.

### `POST /oauth/callback`

The same-origin confirmation form submits the provider code and state. The server consumes
the attempt, exchanges the code using PKCE, verifies the grant, and rechecks the session,
integration credentials and space access when saving the person's sealed tokens. Success
shows a confirmation with a link to the workspace. The response never includes provider tokens.

### `GET /api/workspaces/{workspace}/spaces/{space}/integrations`

Anyone who can read the space. What may be used in the space:
`{"integrations": [{"id", "name", "display_name", "kind", "status"}]}`, with `status` `active`
or `disabled`. Nothing about the account: no secret, no webhook address, no limit, no
provider.

### `GET /hooks/{public_id}`

Meta subscription verification: supply `hub.mode=subscribe`, the integration's generated `hub.verify_token`, and a numeric `hub.challenge` of at most 64 digits. An enabled Meta integration returns the challenge as plain text; refusals return the same `404`. This endpoint is rate-limited by client address and integration. The verify token is shown only in the admin integration view.

### `POST /hooks/{public_id}`

The route a provider sends its events to, **outside `/api`**: there is no session, no cookie and
no CSRF check (the guard wraps only `/api`), and no `Content-Type` is required. The provider's
**signature over the exact body is the authentication**. Without a valid one, a request
changes nothing and tells nothing. The route is for providers, not for the web app, and
the Meta subscription handshake also uses `GET /hooks/{public_id}`. The reverse proxy has to forward `GET /hooks/*` and `POST /hooks/*`
([install](install.md#webhooks-from-payment-providers)).

In order:

1. The client address is counted against a limit, per minute, before anything is looked up or
   verified: 600 requests per client address (an IPv6 client counts as its /64). Over it:
   `429 webhook_rate_limited` with `Retry-After`.
2. The body is read up to 256 KiB (`413 webhook_too_large` over it, for every id alike, before
   anything is looked up).
3. The integration is found by `public_id`. The signature is verified **over the raw bytes,
   before the body is parsed**, in constant time, against the integration's webhook secret and,
   for a day after an admin replaces it, the one it replaced. Square's signature also covers the
   notification URL: each secret's own, the one it was saved for (`webhook_url_changed`; the
   replaced secret keeps the address it was saved for), made from the public URL, never from the
   request's `Host`. The provider's tolerance applies to the signed
   time (Stripe: its `t`, five minutes either way; Square: the event's `created_at`, inside the
   signed body, up to a day and five minutes back, since Square retries for a day, and five minutes
   ahead). The same work is done
   for an id that can't be delivered to (one that doesn't exist, is disabled or has no secret,
   or isn't of the shape of an id), against a secret of the server's own.
   Only a delivery that verifies counts against the second limit, 600 per minute per id (over
   it: `429 webhook_rate_limited`), so unsigned requests can't use up an integration's quota.
4. Every way of not getting this far is **one answer**, byte for byte: `404 not_found`, with
   the same headers. An id that doesn't exist, one that is disabled or has no webhook secret,
   a secret that doesn't open, a delivery signed over another address (Square), a missing,
   malformed, wrong, tampered or too old signature, and a valid signature of *another*
   integration. The response never says which, and nothing about the workspaces or
   integrations that exist.
5. The body is normalized ([integrations.md](integrations.md#webhooks-and-the-public-url)).
   An event the server doesn't act on, one of another mode than the integration's, or one that
   isn't of the shape it relies on is answered `200` and **not stored** (providers disable
   endpoints that answer errors). Otherwise it is stored once, by `(integration, provider event
   id)` with `ON CONFLICT DO NOTHING`, and answered `200` whether it was new or a replay: the
   provider can't tell which. **The body is never stored**, only its SHA-256 and closed, typed
   fields. The write re-checks, in its own transaction, that the integration is still enabled
   and has the same mode and webhook secrets as when the signature was verified; if not,
   nothing is stored and the answer is the one `404`.
6. A failure of the server's own (the database) is a `500` with no detail, so the provider
   retries.

The answer to an accepted delivery is `200` with no body. A stored event is applied later by
the integrations' worker, with leases and a bounded number of tries.

## Model providers

A provider account is a model endpoint the agent can use: a base URL, the models it serves
and, if it needs one, an API key. It belongs to a **workspace** (its admins manage it, its
members use it) or to a **user** (personal: usable only in that user's own conversations,
in any of their workspaces). How someone reaches their models is their choice: any server
that speaks OpenAI's Chat Completions API works, such as Ollama, vLLM, LiteLLM or a hosted
API.

An account looks like this:

```json
{
  "id": 4,
  "scope": "workspace",
  "provider": "ws1-gateway",
  "name": "gateway",
  "display_name": "Team gateway",
  "kind": "openai-compatible",
  "base_url": "https://llm-gateway.example.com/v1",
  "api_key": "set",
  "compat": {"supportsStore": false},
  "models": [{"id": "some-model", "name": "Some model", "context_window": 131072, "max_tokens": 8192, "reasoning": true}],
  "created_at": "…",
  "updated_at": "…"
}
```

- **`name`**: 1–40 characters of `a-z 0-9 . _ -`, starting with a letter or digit, unique
  per workspace or user. It can't change, since it is part of `provider`.
- **`provider`**: the agent runtime's provider ID, `ws<workspace>-<name>` or
  `u<user>-<name>`. A conversation may only use a `ws<N>-` provider in workspace N, and a
  `u<N>-` provider only if it is user N's conversation; see
  [agent-providers.md](agent-providers.md#provider-accounts).
- **`display_name`**: up to 100 characters; defaults to `name`.
- **`kind`**: `openai-compatible`, the default and only kind so far.
- **`base_url`**: `http` or `https`, up to the version path (`…/v1`), without credentials,
  query or fragment. A trailing `/` is dropped. It must be one the server's egress policy
  for the account's scope allows (workspaces' and personal accounts each have one, `any`
  by default; see [install.md](install.md#where-provider-accounts-may-connect)): the
  server resolves the host when the account is saved, and refuses an address the policy
  forbids with `400` and `base_url: the server's egress policy doesn't allow this
  endpoint: <host> resolves to <address>, a private address` (or `is a loopback address`,
  `not on the allowlist`, …). A host that doesn't resolve then is accepted: every
  connection is checked anyway.
- **`api_key`**: **write-only**. Send the key to set it; it is answered as `"set"` or
  `"not set"`, never the key. 8–4096 printable ASCII characters without spaces. A key
  needs an `https` base URL, unless the host is this machine (`localhost`, `127.x.x.x`,
  `[::1]`), so it never crosses the network in cleartext.
- **`compat`**: optional pi-ai compatibility settings for a server's quirks, all flat:
  `supportsStore`, `supportsDeveloperRole`, `supportsReasoningEffort`,
  `supportsUsageInStreaming`, `supportsFinishReason`, `maxTokensField`,
  `requiresToolResultName`, `requiresAssistantAfterToolResult`,
  `requiresNonNullAssistantContent`, `requiresToolsWithToolHistory`,
  `requiresThinkingAsText`, `requiresReasoningContentOnAssistantMessages`,
  `thinkingFormat`, `zaiToolStream`, `thinkingTokenBudgetField`,
  `supportsThinkingTokenBudget`, `supportsOpenAIGrammarTools`,
  `supportsMidConvoSystemMessages`, `supportsMidConvoToolAdditions`, `supportsStrictMode`,
  `cacheControlFormat`, `sendSessionAffinityHeaders`, `sessionAffinityFormat`,
  `promptCacheKeyMode`, `supportsLongCacheRetention` and `vllmPriority` (see pi-ai's
  README for what each does). The nested routing and chat-template settings are only
  available in the operator's providers file.
- **`models`**: 1–100 models, the ones offered by default. `id` is what the server calls
  the model (1–256 characters); `name` defaults to `id`; `context_window` and `max_tokens`,
  if given, are positive integers (defaults 128000 and 8192); `reasoning` defaults to
  `false`; `images` (default `false`) says the model accepts images, so that pictures attached
  to a chat message reach it as images ([chat-attachments.md](chat-attachments.md#what-the-agent-receives)).
  The cap stays at 100 for a large catalogue (OpenRouter lists hundreds): the
  rest of what the endpoint lists is kept apart, as the account's [listed
  models](#listed-models), and a conversation can still pick any of them.

Each workspace and each user can have up to 50 accounts. Errors name the field that's
wrong, never its value. Changes reach the running agent runtime at once, without
interrupting conversations (see [agent-providers.md](agent-providers.md#provider-accounts)).

**Keys at rest.** The database keeps each key encrypted with AES-256-GCM under the server
key, `server.key` in the data directory: 32 random bytes made on first start, mode 0600.
Back it up with the database but keep it apart from it: without it the stored keys can't
be read, and with it and the database anyone can read them. The server refuses to start
if the file is readable by others. Keys are never logged. To rotate a key, set a new one.

### `GET /api/workspaces/{workspace}/providers`

Any member. `{"providers": [account, …]}`, oldest first.

### `POST /api/workspaces/{workspace}/providers`

Admin only. The account's fields: `name`, `base_url` and `models` are required;
`display_name`, `kind`, `api_key` and `compat` are optional. `201` with the account;
`400` for an invalid field, or a `base_url` the egress policy forbids; `409` if the name is
taken or the workspace has 50 accounts.

### `PATCH /api/workspaces/{workspace}/providers/{account}`

Admin only. Any of `display_name`, `base_url`, `api_key`, `compat` and `models`; the rest
stay as they are. `api_key: null` removes the key and `compat: null` the settings. The
account is checked whole, so a base URL change that would send the stored key over plain
http to another host is refused, and so is a new `base_url` the egress policy forbids (an
account it came to forbid can still be changed otherwise). `200` with the account; `400`
for an invalid field or an attempt to change `name` or `kind`; `404` if the account isn't
the workspace's.

### `DELETE /api/workspaces/{workspace}/providers/{account}`

Admin only. `204`, or `404`. The key is deleted with the account, including the agent
runtime's copy.

### `POST /api/workspaces/{workspace}/providers/{account}/test`

Admin only, no body. Asks the account's endpoint for its models, `GET {base_url}/models`
with the account's key, as OpenAI's API serves them, within 10 seconds and without
following a redirect. `200` with the outcome, `404` if the account isn't the workspace's:

```json
{"ok": true, "missing": ["some-model"]}
```

- `ok`: the endpoint answered `200` with a list of models.
- `missing`: the account's models the endpoint didn't list, if any (a chat may still work:
  some servers list fewer models than they serve).
- `error`: with `ok: false`, why: no answer, the status it answered (`401` and `403` say to
  check the key), a reply that isn't a list of models, or that the egress policy refuses
  the endpoint (`the server's egress policy doesn't allow this endpoint: …`; nothing was
  sent). It never quotes the endpoint's reply, which could echo the key. `code` and
  `params` are its [error code](#error-codes), for a translation: `endpoint_unreachable`,
  `endpoint_key_refused`, `endpoint_status`, `endpoint_no_models` or `egress_refused`.

### Listed models

The server keeps, for each account, the models its endpoint lists at `GET {base_url}/models`
with the time it fetched them, so people can pick from them instead of typing IDs. It asks
when the account is saved with a new base URL or key, when someone presses Refresh, and on
its own at most once a day (an endpoint that didn't answer is tried again a day later, even
across a restart: the last attempt is kept with the list). A list fetched for a base URL is
dropped when the base URL changes, and one fetched with a key the account no longer has is
not kept. The account's change reaches the agent runtime before the list is fetched; a list
that arrives then is published after it, and a providers file the server couldn't write is
written again at the next hourly sweep. The Test button checks the account's models against
everything the endpoint listed, past the 2000 kept. The call is made as the
test's: the account's egress policy, its stored key, 10 seconds, no redirect. Up to 2000
models are kept, by ID; an entry whose `id` isn't 1–256 printable characters is skipped.

The listed models that aren't among the account's `models` are in its choice's `listed` in
[`GET …/models`](#get-apiworkspacesworkspacemodels), and in the agent runtime's providers
file with the account's own models, so a conversation may run on any of them.

```json
{"models": [{"id": "openai/gpt-oss-120b", "name": "OpenAI: gpt-oss-120b", "context_window": 131072, "max_tokens": 32768}],
 "fetched_at": "2026-12-06T12:00:00.000Z"}
```

`name` is the endpoint's, or the `id`; `context_window` is its `context_length` (as
OpenRouter's) or `context_window`, and `max_tokens` its `top_provider.max_completion_tokens`,
each only when it is a positive integer, and `images` (true) when its `architecture.input_modalities`
(as OpenRouter's) names `image`. The endpoint's reply is never quoted otherwise.

- **`GET /api/workspaces/{workspace}/providers/{account}/listed-models`**: admin only. The
  stored list, `{"models": []}` without `fetched_at` if none was fetched yet; `404` if the
  account isn't the workspace's. It never calls the endpoint.
- **`POST /api/workspaces/{workspace}/providers/{account}/listed-models`**: admin only, no
  body. Fetches the list again with the stored key, keeps it and answers it. `502` with
  `endpoint_unreachable`, `endpoint_key_refused`, `endpoint_status` or
  `endpoint_no_models`, `400 egress_refused` (nothing sent), `404`, or `429
  provider_models_rate_limited`; a failure keeps the previous list.
- **`POST /api/workspaces/{workspace}/providers/listed-models`**: admin only, the preview
  for an account that isn't saved yet: `{"base_url": "…", "api_key": "…"}` (`api_key`
  optional), checked as an account's are. Answers the list without `fetched_at`, stores
  nothing, and never echoes the key. The same errors, and `400` for an invalid base URL or
  key.

Listing is limited to 20 calls a minute per person, previews and refreshes together.

### Personal accounts: `/api/me/providers`

`GET /api/me/providers`, `POST /api/me/providers`, `PATCH /api/me/providers/{account}`,
`DELETE /api/me/providers/{account}`, `POST /api/me/providers/{account}/test`,
`GET` and `POST /api/me/providers/{account}/listed-models` and `POST
/api/me/providers/listed-models` work as the workspace routes, for the signed-in user's own accounts. Nobody else sees them, admins included; another user's account ID
is a `404`.

### `GET /api/workspaces/{workspace}/models`

Any member. What the caller's conversations in this workspace may use: the operator's
providers (scope `instance`, from `-agent-providers`, and only while the agent runtime is on), the CLI workers installed on the server (scope
`cli`, while `-cli-workers` is on, [cli-workers.md](cli-workers.md)), then the workspace's
accounts, then the caller's own. An account's `listed` holds the models its endpoint
lists beyond its own `models` ([listed models](#listed-models)), left out when there are
none: a conversation may use them too. A model of an account carries its `context_window`
(tokens) and `reasoning` (true) when the account states them, and neither key otherwise, and a
listed one its `context_window` when the endpoint gives one; the conversation's model menu shows
them. The menu lists the ticked models, and only a search also lists the `listed` ones, marked as
coming from the endpoint (at most 50 per account at a time, with a count of the rest); the search
field appears only when the ticked and listed models together number more than eight, and the web
app reads this list again each time the menu opens. A person
gets the `listed` models of the accounts they may use only: the workspace's accounts and their own.
A model carries `images` (true) when its account, the operator's providers file or the endpoint's
list says it accepts images; the conversation's send checks it, and never sends image bytes to a model
without it or to a CLI worker's engine. A model carries `effort` (true) when the conversation's effort setting means something for it,
and no key otherwise: a model of an account or of the operator's providers that states
`reasoning` while its provider's `compat` sets `supportsReasoningEffort` to `true`, and the models
of the Claude Code, Codex and Grok Build CLI workers. The OpenCode
CLI worker has no effort control at its pinned version, so its models never carry it.
The conversation's chat box shows its effort chip only for such a model.

**Readiness.** Every choice and every model in it carries what this caller can do with it now, read
by the server on each request and never kept: `state` is `ready` (the caller can start a turn on
it), `needs_setup` (the caller can make it ready: an account to connect or to sign in to again, a
shared account an admin has to add) or `unavailable` (not on this server: the CLI workers are off or
have no such CLI, the account is on a paired computer that is offline, or the model isn't the one a shared account is pinned to), and `reason` is a code
from a closed list that the web app translates (`no_models`, `cli_off`, `cli_no_boundary`,
`cli_not_installed`, `cli_not_connected`, `cli_reconnect`, `cli_shared_none`, `cli_shared_unusable`,
`cli_model_pinned`, `cli_elsewhere`, `cli_computer_offline`; none on a ready one). A choice is `ready` when any of its models
is, and otherwise has the state and reason of its first model that needs setup, or of its first
model. A CLI worker is judged by the rule a turn follows (the member's mode, their own accounts, the
workspace's shared accounts, a computer's CLI, OpenCode's free models before any sign-in), so the
models `ready` here are the ones the interactive default and the continue list offer. Choices that
are not ready stay listed, and reading the list writes nothing. `default` is the model a
conversation created with no model of its own starts on: the first model of the first `ready`
operator or CLI choice, else of the first `ready` choice, or `null` when none can run (the
`listed` models of an account are never the default). Choosing a model that is not `ready` is still
allowed: a CLI turn tells the person to sign in. A routine's model is resolved apart
([routines](#routines)).

**The agent policy.** A model the workspace's [agent policy](agent-policy.md#where-the-model-rules-are-enforced)
refuses is not in the list: not by its allow-list, not as a personal provider account when
those are denied, and not as a CLI model on an account the policy denies (a personal login
while personal CLI logins are denied), the `listed` models included, and a choice left with
no model is left out, so `default` is the first model of what remains. The policy read is the
one of the request's workspace, and a member sees only the models of their own accounts either
way. A policy that can't be read is a `500`, never the full list, and nothing is recorded as a
refusal for a list. Choosing a hidden model, or sending to a conversation that already has one,
is still `403 agent_policy_model_denied`.

```json
{"providers": [
  {"provider": "cli-claude", "name": "Claude Code", "scope": "cli", "state": "needs_setup", "reason": "cli_not_connected", "models": [{"id": "default", "name": "Claude Code (its default model)", "state": "needs_setup", "reason": "cli_not_connected"}, {"id": "opus", "name": "opus", "state": "needs_setup", "reason": "cli_not_connected"}]},
  {"provider": "ws1-gateway", "name": "Team gateway", "scope": "workspace", "account": 4, "state": "ready", "models": [{"id": "some-model", "name": "Some model", "context_window": 200000, "reasoning": true, "state": "ready"}], "listed": [{"id": "other-model", "name": "Other model", "context_window": 128000, "state": "ready"}]},
  {"provider": "u2-home", "name": "My Ollama", "scope": "user", "account": 9, "state": "ready", "models": [{"id": "llama3.1:8b", "name": "llama3.1:8b", "state": "ready"}]}
], "default": {"provider": "ws1-gateway", "model_id": "some-model"}}
```

## Dictation

Speech to text for the chat box ([dictation.md](dictation.md)). The web app records up to
10 minutes, and the server transcribes them with the workspace's **engine**:

- **`local`**, the default: the operator's local model, run by the server itself, so the
  audio never leaves it ([install.md](install.md#dictation)). It is downloaded on first use.
- **`api`**: a hosted API that speaks OpenAI's `POST {base_url}/audio/transcriptions`
  (OpenAI, Groq, a LiteLLM proxy, a self-hosted server), with the workspace's key. Used only
  when an admin picks it: setting a key doesn't switch to it.
- An add-on's ID (such as `desertant-voz`), when the operator installed it and an admin
  confirmed its notice.

**The glossary.** A space's `glossary.md`, at its root, lists terms the transcription
should get right, one per list item: the item's leading words, up to the first `:`, ` — `
or ` - ` (`- **taskto**: the product`). A dictation uses the glossaries of the spaces its
caller can read, up to 500 terms. Engines that run on the server can favour them; then,
for every engine, words that match a term ignoring case, accents and the spaces between
them, or nearly match a long term, are replaced by its spelling ("task to" becomes
"taskto"). Glossary terms are never sent to a hosted API.

### `GET /api/workspaces/{workspace}/dictation`

Any member. The engine a dictation uses now, the settings, and the local engine's state:

```json
{
  "engine": "local",
  "reason": "the local speech model is downloading (40%)",
  "settings": {
    "engine": "local",
    "language": "",
    "api": {"base_url": "https://api.openai.com/v1", "model": "whisper-1", "api_key": "not set"},
    "accepted_notice": "",
    "updated_at": "…"
  },
  "local": {"model": "parakeet-v3", "state": "downloading", "progress": 0.4},
  "credits": [{"name": "Parakeet TDT 0.6B v3", "by": "NVIDIA", "url": "…", "licence": "CC-BY-4.0", "licence_url": "…"}],
  "max_seconds": 600
}
```

- **`engine`**: `api`, `local`, an add-on's ID, or `""` when there is none (such as the
  default, `local`, on a server whose operator turned the local model off); **`reason`**
  then says why, or why the engine can't run yet, with its [code](#error-codes) in
  `reason_code` (and `reason_params`).
- **`local`**: `null` when the operator turned the local engine off. Its `state` is
  `unavailable` (not on this platform), `not_downloaded`, `downloading` (with `progress`
  from 0 to 1), `ready` or `failed` (with `error`, and its code in `error_code`; the next
  `warm` tries again).
- **`credits`**: the attributions the engine in use needs; the About page shows them.

### `PATCH /api/workspaces/{workspace}/dictation`

Admin only. Any of these; an absent field stays as it is:

```json
{"engine": "api", "language": "pt", "api": {"base_url": "https://api.groq.com/openai/v1", "model": "whisper-large-v3", "api_key": "…"}}
```

- **`engine`**: `local`, `api`, or an installed add-on's ID (with `accept_notice` naming it,
  in this request or an earlier one). `local` is refused as a change while the operator has
  the local engine off; sent back unchanged, it is accepted. Setting `api.api_key` never
  changes the engine.
- **`language`**: an ISO 639-1 code, or `""` for the engine to detect it.
- **`api.base_url`** and **`api.api_key`**: the rules of
  [provider accounts](#model-providers): an `http`/`https` base URL without credentials,
  one the egress policy of workspaces' accounts allows (checked now and on every
  connection), and `https` unless the host is this machine when there is a key. The key
  is **write-only**: answered as `"set"` or `"not set"`, sealed with the server key, never
  logged; `null` removes it. A stored key never moves to another host on its own: changing
  `base_url`'s host needs the key sent again.
- **`api.model`**: 1–100 printable characters.

`200` with the same reply as `GET`; `400` for an invalid field, naming it but never its value.

### `POST /api/workspaces/{workspace}/dictation/warm`

Any member, when the microphone is pressed. If the workspace's engine is `local` and its
model isn't here yet, starts downloading it, and answers at once with the same reply as
`GET`.

### `POST /api/workspaces/{workspace}/dictation/transcriptions`

Any member. The recording, as a WAV file of 16-bit PCM, mono, 16 kHz, base64-encoded; the
body may be up to 28 MiB (ten minutes is about 26 MiB). `language` is optional and wins
over the workspace's; `""` leaves it to the engine to detect. Without either, the engine
listens for the user's language ([i18n.md](i18n.md#the-agent-and-dictation)), from `browser_locale`
(optional, the browser's language, as in `PATCH /api/me`) when they picked none:

```json
{"audio_base64": "UklGR…", "language": "pt", "browser_locale": "pt-BR"}
```

A client that showed the destination can also send
`expected_destination: {"engine": "local", "base_url": ""}`. For the API engine,
`base_url` must match the displayed settings. A changed destination returns
`409 dictation_destination_changed` before audio reaches an engine.

`200` with `{"text": "…", "engine": "local"}`. `400` for audio that isn't such a WAV, is
empty or is over 10 minutes; `413` for a bigger body; `429` while the caller already has
a dictation in progress, or the server already transcribes 4 (try again shortly); `503`
with the reason when the
workspace has no engine or the local model isn't downloaded yet (call `warm`); `502` when
the engine fails (the server log has the details, never the reply); `504` when it takes
over 5 minutes.

## Spoken replies

Text to speech for the agent's replies ([speech.md](speech.md)). The workspace's **engine** is
`local` (the default engine, the server's own voice, made by the `speech_local` setting, which the operator turns on: it is off by default and the answer is `speech_local_off`),
`api` (a hosted OpenAI-compatible `POST {base_url}/audio/speech`, used only when an admin picks
it) or `off`.

### `GET /api/workspaces/{workspace}/speech`

Any member. The engine in use now (`""` when there is none, with `reason`, `reason_code` and
`reason_params`), and the settings. With the `local` engine, `local` is the voice's state
(`not_downloaded`, `downloading` with `progress`, `ready`, `failed` or `unavailable`, with
`error`, `error_code` and `error_params`), `reason` says why it can't speak yet, and `credits`
lists the voice's and runtime's licences:

```json
{
  "engine": "api",
  "settings": {
    "engine": "api",
    "api": {"base_url": "https://api.openai.com/v1", "model": "tts-1", "voice": "alloy", "api_key": "set"},
    "updated_at": "…"
  }
}
```

The key is `"set"` or `"not set"`, never the key.

### `PATCH /api/workspaces/{workspace}/speech`

Admins only; audited as `speech_settings_changed`. Every field is optional: `engine` (`local`,
`api`, `off`; `local` is refused while the server has no local voice, unless it is already the
engine), and `api` with `base_url`, `model`, `voice` and `api_key` (`null` removes it). The base
URL is checked like a provider account's and against the egress policy; changing its host
needs `api_key` sent again (`400` `speech_key_required`). A model or voice that is empty or over
100 printable characters is `400` `speech_name_invalid`. Answers like
the `GET`.

### `POST /api/workspaces/{workspace}/speech/synthesis`

Any member who can read the conversation. The body names a reply and never carries text:

```json
{"conversation": 12, "entry": 34, "index": 0, "language": "pt-BR"}
```

A conversation owner may instead name a still-pending CLI permission question with
`{"conversation": 12, "permission": "question-id", "language": "pt-BR"}`. The server
reads the pending question itself. Local synthesis uses the question's tool and input.
Hosted synthesis uses a fixed notice directing the owner to the conversation. The question
and owner access are checked again before and after synthesis. An answered, replaced, or
foreign question is refused. A permission locator cannot be combined with an entry or
index. The same size and multipart limits apply.

For ordered playback, add the request header `X-Speech-Parts: 1` to the first request.
An older server ignores this header and returns its regular single-part response.
Clients may also start multipart playback with `offset: 0` and an empty `digest` in the body.
The response headers `X-Speech-Next` (a Unicode character offset, or 0 when finished)
and `X-Speech-Digest` identify the next part and the reply. Send both as `offset` and
`digest` on the next request. Each part is at most 4000 characters, and access and
reply identity are checked again for every part. A request without the header or `offset`
uses the 4000-character single-part limit. Multipart playback accepts up to 32,000 characters
of plain text. Both modes limit the source Markdown to 256 KiB.

`entry` is the conversation entry's ID and `index` the message's place in it (the two halves
of a message's key in the web app, `34.0`); `language` is optional and defaults to the person's
own. The answer is `200 audio/wav`. Errors: `404` `conversation_not_found` (not
yours to read, or in another workspace), `404` `speech_reply_not_found` (not an agent reply
with text), `413` `speech_reply_too_long` (over the applicable size limit), `400` for a bad field, `409` `speech_reply_changed` (the
reply changed while the voice was made) or `speech_settings_changed` (an admin changed the
settings after the engine was chosen: nothing was sent to the old endpoint), `429` `speech_busy` (one per person) or
`speech_server_busy` (4 at once), `422` `speech_language_unsupported` (the local voice has none for that language, `language`), `503` `speech_off`, `speech_local_off`, `speech_local_not_downloaded`, `speech_local_downloading` (`percent`), `speech_local_no_build` (`platform`), `speech_local_failed` or `agent_off`,
`502` `speech_failed` or `egress_refused`, `504` `speech_timeout`.

## Outgoing email

The server's outgoing email ([install.md](install.md#email)) is one SMTP server for the whole
server, set by its operator, so only [operators](#operators) see it, as they see the backups: not
the admins of a workspace someone created later. Both routes are for operators who are admins of
the workspace in the URL, with a browser session (not an access token); other admins get `403`
`operator_only`.

### `GET /api/workspaces/{workspace}/mail`

Whether the server can send email, and where:

```json
{"configured": true, "sends_links": true, "host": "smtp.example.com", "port": 587,
 "security": "starttls", "from": "\"taskto\" <taskto@example.com>", "password": "set"}
```

`security` is `starttls`, `tls` or `none`. `password` is `"set"` or `"not set"`: whether the server
signs in to the SMTP server. The user name and the password are never returned. Without an SMTP
server the answer is `{"configured": false, "sends_links": false}`. `sends_links` is whether the
server emails reset and invite links, which needs `configured` and the server's `public_url`
([install.md](install.md#email)).

### `POST /api/workspaces/{workspace}/mail/test`

Sends a test message to **the caller's own address** (there is no way to name another recipient),
in the caller's language: the one they picked, else the workspace's default, else English. The
body is `{}`; anything else in it is ignored.

`200` with `{"sent_to": "ana@example.com"}` once the SMTP server accepted the message. That
means it took it, not that it was delivered. Errors: `409 mail_not_configured`; `502` with
`egress_refused` (the egress policy refuses the SMTP server's address), `mail_connect_failed`,
`mail_tls_failed`, `mail_auth_failed`, `mail_rejected` or `mail_failed`, which say at which step
it failed. The SMTP server's own reply isn't in the answer, since it can name internal hosts and
addresses, or repeat what was sent; the server's log has the step and the reply's number
(`smtp_code`), and never the server's words.

The route is limited, since each call sends a real message through the operator's relay: one
test per person every 30 seconds, whichever workspace it is in (a failed one counts too), and
three at once on the whole server. Past it, `429 mail_test_rate_limited` with a `Retry-After`
header in seconds, and nothing is sent.

## Backups

The server's scheduled backups (`taskto backup-schedule`, [install.md](install.md#backups))
write how they went to `<data>/backup-schedule/status.json`; these routes read it. The
backups are the whole server's, not a workspace's. `health` sums it up:

| `health` | When |
|---|---|
| `none` | No schedule has run on this server: backups aren't set up |
| `pending` | The schedule runs, and no backup has finished yet |
| `ok` | The last backup succeeded, and the next isn't late |
| `incomplete` | The last backup saved the data, but not a good copy of the [removals log](install.md#the-removals-log): `removals_log_problem` says why |
| `failing` | The last backup failed, and there is still time before `due_by` |
| `late` | No backup succeeded by `due_by`: a night, or an interval, was missed |

### `GET /api/workspaces/{workspace}/diagnostics`

Account → Report a problem → Download ZIP creates a local `diagnostics.json`
archive after confirmation. It records a UTC time, the app version (a tag,
eight characters of a main commit, `dev` or `unknown`), a section name, browser
family, viewport size category, online and secure context flags and whether
a service worker controls the page. No screenshot, page text, URL, account,
user agent string, log, raw error or credential is collected. Review the ZIP
before sharing it. There is no report submission endpoint.

Only an operator in an admin workspace can optionally include server health.
That checkbox starts clear. The browser makes this request only on confirmation
with the box checked. It requires an operator session and returns, with
`Cache-Control: no-store`, only `database_reachable` (boolean), `agent`
(`off`, `starting`, `ready`, `stopped`) and `backup` (`none`, `pending`,
`ok`, `incomplete`, `failing`, `late`). Unknown states return `unknown`.

### `GET /api/workspaces/{workspace}/backup`

[Operators](#operators) who are admins of the workspace in the URL, with a browser session (not
an access token); other admins get `403` `operator_only`. The status, error included:

```json
{
  "health": "failing",
  "at": "03:15",
  "retries": 6,
  "retry_every_seconds": 3600,
  "last_success": "2026-03-09T03:16:40Z",
  "last_snapshot": "0123abcd…",
  "last_duration_seconds": 312.4,
  "last_bytes": 5368709120,
  "last_added_bytes": 1048576,
  "last_attempt": "2026-03-10T04:15:00Z",
  "last_error": "the repository didn't answer, so nothing was backed up: …",
  "last_error_at": "2026-03-10T04:17:00Z",
  "night": "2026-03-10T03:15:00Z",
  "failures": 2,
  "next_attempt": "2026-03-10T05:17:00Z",
  "due_by": "2026-03-10T10:15:00Z"
}
```

`at` is the nightly time in UTC. On a schedule [with an interval](install.md#every-hour-instead),
`every_seconds` is the interval, counted from `at`, and `last_success_started` is when the last successful
backup began; a nightly schedule has neither. `failures` counts the failed backups for `night`, the
scheduled time they were for (of the hour, with an hourly interval). A success doesn't clear `last_error`: it is current only if
`last_error_at` is after `last_success`. With `health` `none`, the other fields are absent.
`last_duration_seconds` (how long restic took), `last_bytes` (what it read) and `last_added_bytes` (the new data it
stored) are those of the last success only, read from restic's `summary` line, and a failed attempt leaves them as
they were. A figure restic didn't report exactly (missing, negative, fractional bytes, over 2^53−1) and every figure of a
success from before they were kept are absent: unknown, never `0`. They are counts and seconds only, with no name or
path. [`GET /healthz/backup`](#get-healthzbackup) doesn't carry them.
`damaged_repositories`, when present, lists the space repositories (`workspaces/<id>/spaces/<id>/.git`) that the last
successful backup found already damaged and saved as they were ([install.md](install.md#backups)); it is absent when it
found none.
`removals_log_problem`, when present, is the code of what was wrong with the copy of the removals log in the last
successful backup: `removals_log_not_configured`, `removals_log_missing`, `removals_log_invalid`,
`removals_log_other_installation`, `removals_log_behind` or `removals_log_too_short`
([install.md](install.md#every-night-retried-and-watched)), or `removals_log_unknown` for one this version doesn't know.
A user or a URL's password in an error is replaced by `***`.

### `GET /api/workspaces/{workspace}/cli-worker`

[Operators](#operators) only (an admin of a workspace someone made later gets `403`
`operator_only`, a member `403`), with a browser session. Whether the CLI worker needs an
operator ([cli-workers.md](cli-workers.md#authority-lost)):

```json
{
  "mode": "container",
  "reachable": true,
  "authority_lost": false,
  "other_installation": true,
  "boot": "4f…",
  "installation": "9c…"
}
```

`mode` is `off`, `local`, `local-unsafe` (development only) or `container`. `reachable` is false when the worker couldn't be asked;
the other fields are then false or absent. `authority_lost`: the worker lost its history of
server boots, and refuses every census and deletion until an operator hands it over.
`other_installation`: the worker's volume belongs to another taskto installation (another data
directory). `boot` and `installation` are this server's, present only when the worker needs
handing over: what `taskto cli-worker trust-server -boot … -installation …` takes (Settings →
About shows the command with both).

### `GET /api/workspaces/{workspace}/server-settings`

The server's settings and where each one's value comes from: [operators](#operators) only (an admin of
a workspace someone made later gets `403` `operator_only`, a member `403` `admin_only`, an outsider
`404`), with a browser session (an access token is `403` `token_refused`), and `Cache-Control:
no-store`. It only reads. The reply is `{"settings": [...], "restart": {...}}`, `settings` with one entry for every row of the
[configuration reference](configuration.md#settings)'s settings table, in the order of the server's flags, and the SMTP password, which has no flag:

The web app's list of setting names and their groups (what its search and its tabs use) is not written by hand:
`go generate ./internal/serversettings` writes it from the layout in `internal/serversettings/registry.go` to
`web/src/settings/serverSettings.gen.ts`, and `go test` fails when the committed file is not what the registry says, or
when a setting is in no group, in two, or named in the layout without being a setting. The labels and help stay in the
web app's translations, and the web app never fetches the registry to search.

| Field | |
|---|---|
| `name` | the setting's config-file key (`smtp_host`); the name an [audit event](audit.md) uses |
| `flag`, `env` | the flag and the environment variable, absent for the SMTP password; for `disable_password_login` while the host's `sso_providers` pins it (and the switch's own flag and variable are not set), the providers' flag and variable, so the screen names what really pins it |
| `group` | `email`, `signin`, `retention`, `network`, `agents`, `speech` or `setup`, the tabs of the screen |
| `value` | what the next start uses, as the config file would write it (`587` for an unset SMTP port, `365` for an unset audit retention, `2GiB` for an unset knowledge file size: the value the server falls back on). A value that is blank with the source `default` means the setting has no fixed value: it is off or unset (no SMTP host, no sign-in providers file), unlimited (the two storage quotas), or found when the server starts (the agent entry point next to the binary, Chromium on `PATH`, the CLI proxy's free loopback port and the URL built from it). A secret is `set` or `not set` and never its value, here or anywhere else |
| `default` | the value with nothing set on the host or saved on the screen, written like `value`. It comes from the program, so it is right for the running version. Absent for a secret, and for `cli_workers` where the host sets the mode and names no worker socket: that default depends on a check of the machine that is then not made |
| `source` | `host` (a flag, environment variable or config-file line sets it: the host wins and the screen can't change it), `screen` (a value saved on the screen applies), or `default` |
| `host_source` | with `host`, which one: `flag`, `env` or `file` |
| `secret` | the value is sealed in the database and write-only |
| `editable` | the route can change it now: the setting is one the server settings may change, and the host doesn't pin it. Every `bootstrap` setting (`addr`, `data_dir`, `insecure_cookies`, `agent_node`, `agent_entry`, `agent_providers`, `cli_worker_socket`, the CLI proxy's settings, `local_terminals`, `local_terminal_folders`, `browser_chromium`, `unsafe_privileged_agents`, the updater's directories, the caches, `addons_dir`, `config`) is never editable: the screen can't change how the process starts |
| `restart_required` | a change takes effect when the server starts again. `false` for the settings handed to the running server when a save commits (who may create a workspace, the push contact, the knowledge base's size limits, the two storage quotas, the two local speech models, the three retentions, and the email settings and the SMTP password): their `pending_restart` is never `true` |
| `pending_restart` | the value above differs from the one the running process uses: a change was saved, or a saved one cleared, since the start. For a secret with `restart_required`, one saved, replaced or cleared since the start; the process keeps using the secret it started with until then, and saving the same secret again changes nothing. A live secret (the SMTP password) is used at once and is never pending |
| `saved_ignored` | a saved value exists and isn't used: it no longer passes the setting's own check, or the saved values together fail a start's checks (then only the saved network restrictions and the three retentions that pass on their own are used), or a secret's sealed value can't be opened |
| `install` | only on `agent`, `cli_workers` and `terminals`: whether what the switch turns on is there. `ready`: it can be turned on. `missing`: this install can run it, but its container doesn't answer now, so a person starts it on the host first. `unsupported`: this install can't run it (no worker socket or no terminal volume; for the agent, no Node.js or program, a data path too long, or too much privilege). `proxy_blocked`: only on `cli_workers`, whose container answers while the server can't listen on the TCP address the host set for their proxy. It is looked up on each read |
| `models` | only on `dictation_local` and `speech_local`: each model the setting can choose, as `{model, size_bytes, state, progress?, error_code?, error_params?}`. `size_bytes` is the pinned download for this platform (0 when there is no build), `state` is `not_downloaded`, `downloading` (with `progress` from 0 to 1), `ready`, `failed` or `unavailable` (no build for this platform: `error_code` `dictation_local_no_build` or `speech_local_no_build`, with the `platform` in `error_params`, and for a dictation model its `model` too). Reading it downloads nothing; saving a model that isn't downloaded starts its download once |
| `guarded` | a change needs the operator's own password and, for a widening, a typed phrase ([guarded settings](#patch-apiworkspacesworkspaceserver-settings)): the screen asks for them before it saves |

`restart` is absent when this server can't restart itself. Otherwise:

| Field | |
|---|---|
| `instance` | a random name of the running process, another one after every start: send it with a [restart](#post-apiworkspacesworkspaceserver-settingsrestart), and know the server is back when it changes |
| `pending` | the names of the settings whose `pending_restart` is `true` |
| `providers_pending` | whether a sign-in provider that was saved or removed waits for a restart |
| `running_turns` | how many agent replies are being written now |

The web app's Server admin draws this list for operators, one page per group, one row per
setting: its name (a waiting, ignored or not installed one with a badge), the value, what it is for, then
on one muted line its default and whether a change needs a restart or was fixed on the host, and an Edit
button that opens the editor in the row. The key, the flag, the variable and where the value comes from
are under Technical details. The `setup` group is the read-only Installation page. A blank value is a translated word (*Unlimited*, *Detected automatically*, *Off*,
*None*, *None (the server trusts no proxy)*, *Not set*, chosen by setting in the web app), a size
is written in one binary unit (*2 GiB*, *50 MiB*), a network policy in words (`any` is *Anywhere,
including your private network*, `public` is *Public internet only*, a list is *Public internet
and: …* or *Only these hosts and addresses: …*), and what is saved, as the API gives it, is in the
row's Technical details under *Saved as*. A `403` is a plain notice.

A value saved on the screen is applied at the start only for a setting that is editable and that
nothing pins; a row for any other setting does nothing. [`PATCH`](#patch-apiworkspacesworkspaceserver-settings)
below saves one.

### `POST /api/workspaces/{workspace}/server-settings/model-retry`

An operator with a browser session can retry the currently configured failed local speech model.
Send `{"setting":"dictation_local","model":"parakeet-v3"}` (or `speech_local` and its current
model). The route checks the setting and failed state again while serializing against settings saves,
then starts the existing downloader and returns the settings list. A different selection or state is
`409 server_setting_changed`; it never changes the setting. It uses the same operator access and
same-origin guard as the server settings routes.

### `POST /api/workspaces/{workspace}/server-settings/restart`

Restarts the server, so that saved settings that wait are used. Operators only, with a browser session
(an access token is `token_refused`), and the operator role is read again in the write. The body is
`{"instance": "…"}`, the `restart.instance` the `GET` gave, so a request sent twice, or from a page read
before another restart, restarts nothing.

The server first repeats a start's checks. Then it records `server_restart_requested` in the
[audit log](audit.md), replies `202` with `{"instance": "…"}` (the process that is about to stop), ends its
requests and work [as any stop does](install.md#stopping-the-server) and starts again in the same process with
the flags and environment it had. Ask the `GET` until `restart.instance` is another one; until then it may
answer as before, refuse connections or fail.

| Status | `code` | |
|---|---|---|
| `400` | `invalid_json` | the body isn't `{"instance": "…"}` |
| `403` | `operator_only` | not the operator, or not any more |
| `409` | `server_restart_refused` | nothing was stopped or recorded. `params.reason` is `program` (its program can't be found or run), `host_config` (the host's settings would stop a start; the log says which), `address` (they name another address or data directory, or a port the system picks, so the page couldn't follow), `already` (`instance` is not the running one, or a restart is under way) or `unavailable` (this server can't restart itself) |

### `PATCH /api/workspaces/{workspace}/server-settings`

Saves or clears values of the server's settings. The same access as the `GET`: the server's
[operator](#operators) only, with a browser session (an access token is `403` `token_refused`), a
same-origin JSON body like every other change, and `Cache-Control: no-store`. The operator is the
server's, so the workspace in the path is any one they are an admin of; who may write is decided again
inside the write, against the setup workspace's admins and a disabled account, so a request that was
waiting when the person lost the role changes nothing and answers `403` `operator_only`.

```json
{"changes": [
  {"name": "smtp_host", "value": "mail.example.org"},
  {"name": "smtp_from", "value": "taskto@example.org"},
  {"name": "smtp_password", "value": "…"},
  {"name": "audit_retention", "value": null}
]}
```

`name` is a setting's `name` in the list. `value` is a string, which sets it (a secret too, which the
server seals and never returns), or `null`, which clears the saved value so the setting goes back to
its default. `value` must be present: leaving it out is an error, not a clear. One to 64 changes, in a body of
at most 512 KiB.

A change may also carry `expected`, the value the screen showed for the setting when it opened the
editor, exactly as the list's `value` writes it (`set` or `not set` for a secret; `""` for a setting
with no fixed value):

```json
{"changes": [{"name": "storage_quota_user", "value": "20GiB", "expected": "10GiB"}]}
```

The server compares it, inside the write's own transaction, with what the list would show now, and
when they differ refuses the whole batch with `409` `server_setting_changed`, `params.setting` and
`params.current` (the value now), saving nothing and recording no audit event, even when the change
would leave the value as it is. So of two saves made from the same view, only the first is written,
and the second is told what the setting is now and can be sent again on it. `expected` is a string;
`null` or any other type is `400 invalid_json`. A change without it is not compared. The web app sends
it with every change it saves. The [preview](#post-apiworkspacesworkspaceserver-settingsimpact) takes
it too and refuses the same way. The changes are all-or-nothing and the whole combination is checked as a start checks it
(a host without a sender is refused), so a batch is how to save settings that need each other. A change that
leaves a setting as it is (the same value, clearing what isn't saved, the same secret again) is not an
error and records nothing.

**Guarded settings.** `trusted_proxies`, `provider_egress_workspace`, `provider_egress_personal`,
`integration_egress`, `app_gallery_url`, `app_gallery_key`, `app_gallery_egress`, `disable_password_login`,
`paired_computers`, `computer_terminals`, `browser`, `agent`, `cli_workers`, `terminals`, `audit_log_stdout`
and `managed_oauth_url` (`editable: true` in the list unless the host pins them; the switch is also the host's whenever the host names
the providers) are security boundaries, so
a batch that holds one of them also carries, at the top level of the body:

```json
{"changes": [{"name": "provider_egress_personal", "value": "public,10.0.0.0/8"}],
 "password": "…", "code": "123456", "confirm": "allow private network", "confirm_address": "198.51.100.7"}
```

- `password` (and `code`, the second-step code or a recovery code, when the account has two-factor
  login) is the operator's own, checked in the same transaction as the write with the limits every
  re-authentication has. Without it the answer is `400` `current_password_required`, a wrong one `403`
  `wrong_password`, and an operator whose account has no password and no provider sign-in of this session in the last five minutes `403` `reauth_sign_in_required` (a sign-in the session made with a provider, to the minute the change is written; nothing else counts). A batch with one guarded setting is guarded as
  a whole and rolls back as a whole. A change to other settings needs none of these members, and they
  are ignored for it, except `public_url`: once any sign-in provider is configured (a providers file, or one saved on the screen) it
  takes the password (and `code`) too, checked against the providers in the write's transaction.
- `confirm` is a fixed phrase the server compares, never the screen's word for it: `allow private network`
  when an egress policy would reach more than before (a move to `any`, a listed host name, or
  a private, loopback, link-local, metadata or other special address or range that the old policy
  did not allow, including the same address written as NAT64 or 6to4), `trust these addresses` when `trusted_proxies`
  trusts an address the old list did not cover. Moving to a narrower policy or list, and clearing to a narrower default, needs neither. A batch
  that needs both phrases is two requests. The old value is read in the write's own transaction.
- `confirm_address` is the address the server would read for this very request under the new `trusted_proxies`
  ([the preview](#post-apiworkspacesworkspaceserver-settingspreviewtrusted-proxies)); a different one is
  refused, and so is a list that trusts the request's peer but finds no forwarded address behind it.
  Clearing the list carries it too: with no proxy trusted the address is the peer's own. The phrase is
  needed only when the new list trusts an address the old list, taken as a whole, did not cover: a list
  whose every address the old one already covered (two adjoining halves saved as the whole, or a part of
  the old list) needs none, and a wider one does.
- A provider egress policy (`provider_egress_workspace`, `provider_egress_personal`) holds at most 256
  entries, the most the agent runtime reads; a longer one is `server_setting_invalid` `rejected`.

**The app gallery.** `app_gallery_egress` takes the same `confirm` phrase as the other egress policies
(an empty value means `public`). A change that leaves the gallery's address, keys or policy as they were
is saved or ignored like any other and fetches nothing. A change to any of the three, with an address,
first goes through the whole of the guarded check above (the operator, the password and code, the host's
pins, the combination and the phrase), and only then does the server fetch the candidate gallery's
catalog, through the candidate's own egress policy and outside any write transaction, and check it
exactly as a refresh does: the signature over the raw bytes against the candidate keys, the expiry, the
strict format, and every app and skill file it lists. Nothing is stored by that check. A catalog that does
not verify is `400` `server_setting_gallery_unverified` and nothing is saved, so the catalog and the settings in
use stay as they were. The write then checks again, inside its transaction, the operator, the pins, the
phrase, that the three settings are the ones that were checked, that the catalog has not expired and
that it is not older than the catalog the server already trusts from **the same gallery**
(the same address, with other keys or another policy included; a trailing slash, a `.` or `..` segment and
capitals in the host name are the same address, while an IPv6 zone name keeps its case, and an address is
at most 2048 characters as the server stores it, with its escapes, or it is `server_setting_invalid`
`rejected` before anything is fetched): a different address may start from a lower
sequence, and the lower number applies from then on. The password and a second-step code are used for both
steps; a code that runs out while the catalog is fetched is refused as any wrong one, and the same request
can be sent again. The checked catalog (its sequence, hash and expiry, not its files) is staged with the
settings, and the gallery in use, with its stored apps and skills, is left alone until the next start;
the first refresh then, which fetches again, replaces them together, and it must not be older than the
checked one. A gallery is turned off by clearing the address, the keys and the policy in one batch (any
one of them left behind is `server_setting_invalid` `combination`, and one the host pins is
`server_setting_pinned`); the stored catalog stays as the floor of that gallery.

Nothing of this applies before the next start: the server builds its client addresses, provider
connections, integration traffic and gallery once.

**Instance limits.** `max_concurrent_turns`, `max_open_streams` and `search_max_documents` (a whole number from 1 to
100000000, or `off`, the default: no limit, today's behaviour) are live settings, the first two in the agents group and
the third in the storage group, changed by the operator's browser session only (an access token is `token_refused`)
and by no one when the host pins them. Each counts for the whole server, never per person, and only narrows: none grants
access or lifts a quota, a budget or a policy, and the per-person caps stay. A change needs no preview or receipt, since
none of them ends or removes anything: lowering one never stops a running turn, closes an open stream or removes an
indexed document, it only refuses what comes after. A save records one `server_setting_changed` event (`setting`,
`from`, `to`; none for a refused request, and a value outside 1 to 100000000 or `off` is `400`
`server_setting_invalid` `rejected`). The refusals are `429 instance_turns_busy` and `429 instance_streams_full`
([errors](#error-codes)), and the search notice `corpus_full` ([search](#post-apiworkspacesworkspacesearch)).

**Access token cap.** `access_token_max_days` (1 to 365, or `off`, the default) is a live setting of the sign-in group,
changed by the operator only. Making it shorter (a lower number, or a number from `off`; a clear counts by its
default) needs the `receipts` of the preview, with `removals` of unit `access_tokens`: the tokens it would end (not yet
expired and created longer ago than the new cap). Every save of this setting deletes, in the same transaction, the tokens not yet expired and created longer ago than the shortest of the old and the new cap, so tokens an earlier cap refused never come back when it is raised or turned off (that needs no receipt: they were already refused), records one
`server_setting_changed` event (`setting`, `from`, `to`; none for a refused request), and applies the cap to the
running server at once. A value outside the range is `400` `server_setting_invalid` `rejected`. What the cap does to a
token's creation and use is under [Tokens](#tokens).

<a id="shorter-retentions-and-sessions"></a>
**Sessions.** `session_lifetime` (minutes, 60 to 43200, default 43200) and `session_idle_timeout` (minutes, 15 to
43200, or `off`, the default) are live settings of the sign-in group, changed by the operator only, as the
retentions are. A batch that makes either shorter (a lifetime lower, an idle timeout lower or turned on from
`off`; a clear counts by its default) needs the `receipts` of the preview like a shorter retention, with
`removals` of unit `sessions`: the sessions the change would end (not yet expired, older than the new lifetime
from their creation, or unused for longer than the new idle timeout; a session may be counted under both).
Saving ends those sessions in the same transaction, records one `session_policy_changed` audit event per
setting that changed (`setting`, `from`, `to`; none for a refused request) in place of `server_setting_changed`,
and applies the new values to the running server at once. A value outside its range is `400`
`server_setting_invalid` `rejected`.

**Shorter retentions.** A batch whose effective `audit_retention`, `app_deleted_retention` or
`account_deletion_days` becomes shorter than it is now (`off` counts as the longest, a clear counts by
its default, and every one of the three is compared, not only the ones named: a saved value that a
combination had left unused and another change makes effective counts too) removes data at the next
cleanup, so it also carries, at the top level of the body, the `receipts` the
[preview](#post-apiworkspacesworkspaceserver-settingsimpact) of that same change returned:

```json
{"changes": [{"name": "audit_retention", "value": "30"}],
 "receipts": [{"setting": "audit_retention", "count": 1234, "receipt": "…"}]}
```

`receipts` is an array of up to 64 entries with exactly these three members, one per setting and with a
count that isn't negative (`400` `invalid_json` otherwise; an entry for a retention the change doesn't
shorten is ignored). The server counts again inside the write and refuses with `409`
`server_setting_confirmation_required` (`params.setting` and `params.count`, the number it counts now)
unless every shortened retention has a receipt whose MAC it can compute again for this operator, this
setting and these before and after values, with a count at least the one it counts now. A count of zero
needs a receipt too. So a receipt is refused for another value, another setting, another operator, a
value that has changed since (the before value is read in the write), or when more has become eligible
since the preview; nothing is saved and no audit event is recorded. A raised retention needs none. The
check is the save's own, so the service's `Update` without receipts is refused too.

The cleanup after a shorter `audit_retention` or `app_deleted_retention` is bounded by what was shown:
the write records the moment it was saved, and the first cleanup removes only what was older than the new
value at that moment, so what ages past it afterwards is not in it, and a restart before it ends resumes
with the same bound; a pass whose own time is earlier than the save leaves the bound for the next one. A host that pins a finite retention is swept at its own value, never at a bound saved before. Later cleanups use the time they run. Every batch of a cleanup reads the retention
in its own transaction, so `off` saved meanwhile stops the next batch and a raise to another finite value moves its cutoff back (what is older than the new value is still removed). A receipt member that is `null` is `400 invalid_json`, as a missing one is. A deletion asked for reads `account_deletion_days` in the write that stores its date.

The reply is `200` and the same `{"settings": [...]}` as the `GET`, as it stands in the write's own
transaction, so a secret is `set` or `not set`, a saved value has the source `screen` and a setting that
needs a restart has `pending_restart`. Nothing is read after the commit.

| Status | `code` | |
|---|---|---|
| `400` | `invalid_json` | the body isn't `{"changes": [...]}` as above: not JSON, a member given twice or one that isn't known, no `name` or `value`, none or more than 64 changes, more than 512 KiB or anything after the JSON |
| `400` | `server_setting_invalid` | a value, or the combination, that a start would refuse; nothing is saved. `params.reason` is `rejected` (the setting's own check), `combination` (the saved values together, no `params.setting`), `duplicate` (a setting given twice), `nul`, `control` or `too_long` (a value of text), or `secret_unusable` (an empty or too long secret, or one with a line break), `too_big` (a size over 1 PiB), `would_shorten_history` (`params.setting` is `kb_large_file_size`: the change would make the knowledge base's large-file size smaller than it is now, which only the host can do), `provider_sign_in` (a change to `disable_password_login` or `public_url` that the operator's own session, by its provider sign-in, can't show will still open after a restart; see [passwords off](sso.md#turning-passwords-off-from-the-screen)), `needs_computers` (`computer_terminals` without `paired_computers`), `terminals_on` (turning `paired_computers` off while `computer_terminals` is on), `needs_cli_workers` (`browser` without CLI workers), `needs_container` (`terminals` while `cli_workers` isn't `container`), `desk_terminals_on` or `browser_on` (turning `cli_workers` off while `terminals` or `browser` is on), `not_installed` (`cli_workers` or `terminals` turned on while its container doesn't answer), `proxy_blocked` (`cli_workers` turned on while the server can't listen on the TCP address the host set for their proxy) or `agent_unavailable` (`agent` turned on where it can't run). `cli_workers` takes only `off` and `container` here: `local` and `local-unsafe` are `rejected` |
| `400` | `server_setting_confirmation` | a guarded change without the confirmation the server checks: `params.reason` is `phrase`, `address` or `chain` (see above) |
| `400` | `server_setting_gallery_unverified` | a change of the app gallery whose catalog did not verify: `params.reason` is `fetch`, `signature`, `expired`, `parse`, `app`, `rollback` or `changed` (see above) |
| `400` | `current_password_required` | a guarded change with no `password` |
| `403` | `wrong_password`, `wrong_two_factor_code`, `reauth_sign_in_required` | the operator's own check of a guarded change failed |
| `401` | `not_logged_in` | the session ended while the change was checked |
| `409` | `password_changed` | the operator's password changed between the check and the write |
| `429` | `too_many_passwords`, `too_many_two_factor_codes` | the re-authentication's limits are used up; `Retry-After` says when to try again |
| `403` | `operator_only` | not the operator, or not any more when the write ran |
| `404` | `server_setting_unknown` | no such setting; the reply never repeats the name |
| `409` | `server_setting_confirmation_required` | a shorter retention without the receipt of its preview, or with one that no longer holds (see above); `params.setting`, `params.count` |
| `409` | `server_setting_changed` | a change's `expected` is not what the setting is now; `params.setting`, `params.current` |
| `409` | `server_setting_not_editable` | a `bootstrap` setting, or one no release has switched on for the screen yet (`editable` is `false` in the list) |
| `409` | `server_setting_pinned` | the host's flag, environment variable or config file sets it |

The settings the [configuration reference](configuration.md#settings) marks `yes`, and the write-only `smtp_password` (the reference lists its host-side `smtp_password_file`), are the ones a release has switched on; every other one
answers `server_setting_not_editable`. The email ones (`smtp_host`, `smtp_port`, `smtp_security`, `smtp_from`,
`smtp_username`, `smtp_egress` and the `smtp_password` secret) are **live**: the write also prepares the mailer from the
transaction's own values, so a mailer that can't be made refuses the write, and installs it right after
the commit, in the order writes commit, with `restart_required` `false`; a request that changes nothing
installs it again, which repairs a stale one. `smtp_password` goes with `smtp_username` and with a
host: a user name with no password, a password with no user name, or either with `smtp_security` `none`
is `server_setting_invalid` with `reason` `combination`. With the host's `smtp_password_file`, the
password is `server_setting_pinned`. `public_url` must be an `https` origin with a host name and, if it has one, a port from 1 to 65535
(`http` is accepted only for `localhost` or a loopback address on a server started with `-insecure-cookies`;
`reason` `rejected` otherwise) and waits for a restart (`pending_restart`).

### `POST /api/workspaces/{workspace}/server-settings/preview/trusted-proxies`

The same access as the `GET`. Saves no setting and records no audit event (the session's last use is
renewed, as for every request it makes). The body is `{"value": "192.0.2.0/24"}`, at most 8 KiB, a candidate list
of `trusted_proxies` (empty means none), which must pass the same checks as a saved value; the reply says what the server would read for this request
under it:

```json
{"peer": "192.0.2.10", "address": "198.51.100.7", "limit_key": "198.51.100.7", "forwarded": "read",
 "current_address": "192.0.2.10", "widens": true, "phrase": "trust these addresses"}
```

`peer` is the connection's address, `address` the client address the server would read, `limit_key` what the
login limits would count (an IPv6 address is counted by its `/64`), `current_address` the one it reads now,
`forwarded` is `ignored` (the peer isn't trusted, so `X-Forwarded-For` is not read), `read`, or `unusable`
(the peer is trusted and the header is missing, malformed or holds only trusted hops: saving is refused,
since every client would look like the proxy), and `widens` whether the list trusts an address the saved one
did not, which needs `phrase`. A list that isn't one, or that a save would refuse for its text (a line break, a control
character, more than 4 KiB), is `400` `server_setting_invalid`, and a body that isn't `{"value": "…"}` is `400` `invalid_json`.

Every change that changed something is one `server_setting_changed` [audit event](audit.md) in the
setup workspace, in the same transaction as the write; a refused request records none. The agent's tools
and the MCP endpoint have no tool for the server's settings.

### `POST /api/workspaces/{workspace}/server-settings/impact`

What a [`PATCH`](#patch-apiworkspacesworkspaceserver-settings) of the same body would do, without doing
it: the same access (the server's [operator](#operators) only, a browser session, a same-origin JSON
body, `Cache-Control: no-store`) and the same body, `{"changes": [...]}`, where a `null` value is a
clear and a batch whose settings need each other is resolved together. It saves no setting, records no
[audit event](audit.md) and tells nothing in the running server (the session's last use is renewed, as
for every request it makes, and nothing else is written); it is what the screen asks before a save, to
say what the save would put over a limit. A request the save would refuse is refused the same way
(the planning is one function that the save runs too), with the same codes as the `PATCH`. The body is
only `changes`: a `password`, `code` or confirmation member, even an empty or `null` one, is `400`
`invalid_json`, and a setting that needs the fresh-password step is `400` `current_password_required`
as an unproven save is, so a preview never carries a credential.

```json
{"settings": [{"name": "storage_quota_user", "value": "1GiB"}],
 "over": [{"setting": "storage_quota_user", "unit": "private_spaces", "count": 4, "of": 20}],
 "receipts": [], "removals": []}
```

`settings` has one entry for each change in the body, in its order, with the value the setting would
have after the save, as the list's `value` writes it (a secret is `set` or `not set`). `over` has one
entry for each change that **lowers** a limit that is counted, with the effective value after the save
lower than before (a quota that was unlimited counts; clearing to a lower default counts; a raise, the
same value, a clear to a higher default and a setting that isn't counted add nothing): `unit` is
`workspaces` for `storage_quota_workspace` (a workspace's whole storage above the new value),
`private_spaces` for `storage_quota_user` (a person's private space above it) and `spaces` for
`kb_max_repo_size` (a space's repository above it) and `kb_max_unversioned_size` (a space's unversioned
files above it); `count` is how many are over and `of` how many there are on the whole server. Counts
only, never a name, a path or a size. Lowering removes nothing: what is over stays, a write that
adds to it is refused as before and a deletion is still admitted, though it does not shrink git's bytes ([quotas](quotas.md#what-is-refused)). `kb_max_file_size` and
`kb_large_file_size` are not counted, since a file's size isn't kept per space. `removals` and
`receipts` have one entry for every retention (`audit_retention`, `app_deleted_retention`,
`account_deletion_days`) whose effective value the change makes shorter, named in the body or not (`off`
is the longest; a clear counts by its default; a retention a host pins is refused, as for a save): a
`removal` is `{"setting", "unit", "count"}` (`unit` is also `sessions` for the session policy above and `access_tokens` for the access token cap), what the next cleanup would remove, by counts only and never
a name: `audit_events` older than the new value, `app_records` deleted for longer than it (a record whose
effect is still waiting is counted, since it may be done by then) and `accounts`, which is always `0`:
an account already waiting for its deletion keeps its date, and only a deletion asked for after the save
uses the new value. A `receipt` is `{"setting", "count", "receipt"}`, the server's proof that this exact
change was previewed: a keyed MAC over the operator, the setting, its effective value before and after and
the count, which a save of the change returns in its `receipts` member. Raising a retention, or turning
it off, has neither.

| Status | `code` | |
|---|---|---|
| `400` | `invalid_json`, `server_setting_invalid` | as for the `PATCH`; `invalid_json` also for a `password`, `code`, `confirm`, `confirm_address` or `receipts` member, whatever its value |
| `400` | `current_password_required` | a change to a setting that needs the fresh-password step |
| `403` | `operator_only` | not the operator |
| `404` | `server_setting_unknown` | as for the `PATCH` |
| `409` | `server_setting_not_editable`, `server_setting_pinned`, `server_setting_changed` | as for the `PATCH` |
| `503` | `quota_unavailable` | a space couldn't be measured: it can be tried again |

The measuring reads each space's usage, which the knowledge base keeps as it commits; on a server
that was just started it measures the spaces it hasn't yet. The agent's tools and the MCP endpoint
have no tool for it.

### `GET /api/workspaces/{workspace}/server-settings/sso-providers`

The server's operator only, with a browser session, as the other server-settings routes. The single sign-on providers the
operator saved ([sso.md](sso.md#providers-saved-by-the-operator)); a provider in the host's providers file is not here.

```json
{"providers": [{"id": "authentik", "name": "Authentik", "issuer": "https://auth.example.com/application/o/taskto/",
  "client_id": "taskto", "scopes": ["openid", "email", "profile"], "trust_email": false,
  "client_secret": "set", "callback_url": "https://taskto.example.com/api/sso/authentik/callback", "active": false,
  "revision": "…"}],
 "pinned_by": "", "public_url_set": true, "public_url": "https://taskto.example.com", "pending_restart": true,
 "password_only_members": 2}
```

`public_url` is the effective public address, an origin with no path: the one a saved change to the setting would use at the next start (a change that waits for a restart is already in it), the host's value when it sets one, or `""` when there is none; `public_url_set` is whether it is not empty. The screen builds the redirect address it shows for a new provider from it (`<public_url>/api/sso/<id>/callback`).

`password_only_members` is how many enabled people have a password and no identity at any provider that would start next (each counted once, whatever the workspaces; `0` when no provider would start). When the host names a providers file, it counts against the providers the server started with: a file the host replaced since is read only at the next start.

`client_secret` is `set` or `unusable` (it can't be opened: the row was changed outside the screen, or the server's key changed),
never the value. `revision` is the provider's row version, a new random value at every save, which a `PUT` or `DELETE` sends
back to say what it means to replace. `active` is whether the running server offers the provider; a saved change waits for a restart, and
`pending_restart` says so (it also covers a removed provider, a replaced secret and a change of the public URL the callbacks are built from). `pinned_by` is `flag`, `env`, `file`
or `host` when the host names a providers file, or sets the flag or the config line to an empty value (an empty variable is no setting): the host's file is used, the rows do nothing and
`PUT` and `DELETE` answer `409 server_setting_pinned`.

### `PUT /api/workspaces/{workspace}/server-settings/sso-providers/{id}`

Saves one provider, as a guarded change: the body also carries the operator's `password` (and `code`, with two-factor login), checked in
the write like [the network settings'](#patch-apiworkspacesworkspaceserver-settings); an access token is `token_refused`, an operator with no
password `reauth_sign_in_required` unless the session signed in with a provider in the last five minutes.

```json
{"name": "Authentik", "issuer": "https://auth.example.com/application/o/taskto/", "client_id": "taskto",
 "client_secret": "…", "scopes": ["openid", "email"], "trust_email": false, "password": "…",
 "revision": "…"}
```

`revision` is the provider's `revision` from the list the form opened on, or `""` for a provider the form
adds. The server compares it, in the write's transaction, with the provider's revision now (`""` when
there is none) and, when they differ, refuses with `409 server_setting_changed` (`params.setting` is
`sso_providers`) and saves nothing: a provider another tab changed, removed or added under the same `id`
is not saved over. A `null` revision is `400 invalid_json`; a request without one is not compared. The
web app sends it with every save and removal.

Only these members are accepted, in a body of at most 64 KiB (`400 invalid_json` otherwise): there is no way to name a file or a variable for the secret, nor the providers file's path.
`client_secret` is the literal secret, 1 to 1024 bytes without a line break or NUL (`400 server_setting_invalid` `secret_unusable`); it may be left out only when the provider exists, its secret opens,
and its `issuer` and `client_id` are unchanged: otherwise `400 server_setting_invalid` `secret_required`. The rest follows the providers file's checks
(`rejected`; the issuer must be `https` here), and here the `id` starts with a letter or a digit, and the `issuer` and `client_id` are at most 512 characters each (`rejected`).
At most 16 providers (`too_big`), and the effective `public_url` must be set (`public_url`).
A removal or change that would leave passwords off with no provider that opens is `last_provider` or `combination`. While passwords are off, or for an operator with no password, a change that alters a provider that would start (its secret, client, issuer, scopes, `trust_email`, its removal, or an addition) is `provider_sign_in` unless the session signed in with a provider whose configuration survives it ([sso.md](sso.md#turning-passwords-off-from-the-screen)). Replies with the list above, built in the write's transaction.

### `DELETE /api/workspaces/{workspace}/server-settings/sso-providers/{id}`

The same access, with the body `{"password": "…", "code": "…", "revision": "…"}` (at most 64 KiB, `400 invalid_json` beyond it; `revision` as for the `PUT`, so a provider changed since the list was read is `409 server_setting_changed` and stays). `404 server_setting_unknown` when there is no such provider. Replies with the list.
Each saved or removed provider is one [audit event](audit.md) (`sso_provider_saved`, `sso_provider_removed`) in the write's transaction.

### Host setup checklist

Server admin → Updates and backups shows a personal checklist for the host.
Only an operator in an admin workspace can read or mark it, using a browser session.
`GET /api/workspaces/{workspace}/host-checklist` returns `{"done":["console","ssh"]}`
with the operator’s completed steps, shared across their admin workspaces.
`PUT` or `DELETE` at the same path with `/{step}` appended and an empty JSON object
marks or clears one step idempotently (204). The steps are `twoFactor`, `console`,
`ssh`, `watch` and `backup`. Unknown steps return 404. Marks are reminders only.
They never verify or change host settings, trigger jobs or affect workspace setup.
Deleting the account removes its marks.

### `GET /api/workspaces/{workspace}/updates`

[Operators](#operators) only (admins of the workspace the server's setup made; an admin of a
workspace someone made later gets `403` `operator_only`, a member `403`, an outsider `404`), with a
browser session (not an access token). The server's version, and what the host's updater last
said about the automatic updates ([docs/install.md](install.md#automatic-updates)). The updater
runs on the host, outside the server, and writes a copy of its status into a directory the
server mounts read-only; this only reads that copy, and never runs or changes the updater.

```json
{
  "configured": true,
  "running_version": "v0.3.0",
  "stale": false,
  "status": {
    "version": 1,
    "checked": "2026-03-10T03:10:05Z",
    "channel": "release",
    "hold": false,
    "recorded_version": "v0.3.0",
    "last_run": {"at": "2026-03-10T03:10:00Z", "finished": "2026-03-10T03:10:05Z", "result": "skipped",
                 "from": "v0.3.0", "code": "manual-upgrade"},
    "last_change": {"at": "2026-03-01T03:12:00Z", "finished": "2026-03-01T03:15:30Z", "result": "updated",
                    "from": "v0.2.0", "to": "v0.3.0", "backed_up": true},
    "needs_person": {"kind": "manual-upgrade", "code": "manual-upgrade"},
    "looked": "2026-03-10T06:20:00Z",
    "available": {"version": "v0.4.0", "sha": "0123456789abcdef0123456789abcdef01234567",
                  "published": "2026-03-09T15:00:00Z", "manual_upgrade": true, "repo": "taskto-ai/taskto"}
  },
  "notes_url": "https://github.com/taskto-ai/taskto/releases/tag/v0.4.0"
}
```

`configured` is whether the server was told where the status is (`TASKTO_UPDATE_STATUS_DIR`;
the Compose install sets it); `status` is `null` while the updater hasn't written one, and
`expects_status` is then `true` when this server is a release (or a build of one commit) and
is configured: such a server's host should have an updater that writes a status, so one that
hasn't is older than the status, and the page says to reinstall it
([deploy/INSTALL.md](../deploy/INSTALL.md#step-16-automatic-updates)). `stale` is true when the
status wasn't written for three days (the updater writes it on every run, so its timer isn't
running). `running_version` is the server's own version, and `recorded_version` the one the
install's `.env` says: they differ when someone changed the install outside the updater.

The status is structured, and nothing in it is free text: the updater publishes only words
from closed lists and versions, and the server checks them again (a word it doesn't know
becomes `unknown` or `other`, a version that isn't one is dropped). Where a backup is, a
registry's host, a volume's name and the updater's record stay on the host, in its journal.
`result` is the updater's: `updated`, `up-to-date`, `skipped`, `failed`, `rolled-back`,
`rollback-failed`, `stopped`, `stop-failed`, `blocked`, `interrupted`, `cleared` or `refused`.
`code` says why, when there is a reason: `off`, `hold`, `manual-upgrade`, `github`,
`not-published`, `not-newer`, `version-mismatch`, `server-down`, `unsafe-settings`, `disk`,
`registry`, `backup`, `bad-setting`, `firewall`, `settings`, `blocked`, `stopped`, `stop-failed`,
`rollback-failed`, `interrupted`, `rolled-back`, `unrecorded-failure` or `other`, which the web
app translates (`settings.about.updates.reasons.<code>`). `backed_up` is whether the run made
a backup. `last_change` is the last run that changed the install (an update, or a failure of
one), which a quiet night doesn't replace. `needs_person` is `null` unless the install waits for
someone: `blocked` (an update stopped or was interrupted, or the server isn't the version on
record; a person looks, puts it right and runs `taskto-update --clear-block` on the host) or
`manual-upgrade` (a release's notes say so, or it changes the worker's firewall; follow them,
then `taskto-update --to VERSION`). A file that can't be read is a `500`.

`request` says whether "Update now" can be pressed (below): `available`, and when it can't,
`reason`, one of `not_configured` (the server has no request directory), `unsupported` (the
host's updater predates the button, its request directory or path unit isn't in place, or it has
written no status yet), `stale` (the status is older than three days: the updater is quiet, not
missing), `off` (the channel is off), `pending` (a request
waits, since `pending_since`) or `running` (a run is changing the install). `status.running`
is set while a run is in progress (`since`, `to` once chosen, `requested`: it was asked for in the
app); a note older than three hours is not believed. `status.requests` is the updater's side of
the button: `supported`, and `last`, the outcome of the last requested run (`at`, `finished`,
`result`, `code`), which also covers a request the updater turned away before it ran (`result`
`ignored`, `code` `rate-limited` or `bad-request`). A run the operator asked for has
`requested: true` in `last_run` and `last_change`.

`status.available` is the version the updater would install next, which it found the last time it
looked (`status.looked`: `taskto-update --check`, every few hours, or a run), or `null` when nothing
is newer; both are absent from an updater that predates the check. It has the `version` (a
release, or on the `main` channel a commit's full SHA), its commit `sha`, when it was `published`
(when the updater could tell: a release's publication, or on `main` the moment the commit became main's, the creation time (`created_at`) of the CI run the push that landed it triggered, never the commit's own timestamp), `manual_upgrade` (it, or a release it passes, needs a person), and
the `repo` the updater reads. The server checks each field again and drops an `available` that is
the version on record. `notes_url` is the server's own link to what it brings, built from `repo`
and the versions only: the release's page on the release channel, the comparison of the version
on record with the commit on `main`.

### `POST /api/workspaces/{workspace}/updates/request`

"Update now". [Operators](#operators) only, with a browser session, and no body. It asks the
host's updater to do what its nightly run would: install the newest version on its configured
channel, with its usual checks, its backup and its way back. **The request carries no version,
repository or argument, and the server runs nothing:** it writes one small file into a directory
of its own (`TASKTO_UPDATE_REQUEST_DIR`), which a systemd path unit on the host watches and
`taskto-update --requested` takes, removes and acts on. Every gate of the nightly run holds: an
update hold, a release that needs steps by hand (`manual-upgrade: true`), a worker firewall that
changed, an interrupted or stopped update, and a channel that is off. The outcome is in the
status (`last_run`, `status.requests.last`), with the reason as a code; a person does what the
gate asks, then `taskto-update --to` on the host.

```json
{"requested_at": "2026-03-10T03:10:00Z"}
```

`202` with `requested_at`. `409`: `update_request_unsupported`, `update_status_stale`, `update_channel_off`,
`update_request_pending` (one request waits at a time; one nobody took for three hours doesn't
count) or `update_running`; `403` `operator_only` and the usual `404`, `401` and `403` for a
non-member, no login and an access token. The request is an event on the
[audit log](audit.md), `server_update_requested` (with the channel), committed before the file
is made visible to the host: a refused request records none, and no update happens without one. The server also doesn't know whether the host
accepts it: the host ignores a second request within ten minutes of the last (`rate-limited`) and
anything in the directory that isn't a small regular file holding the one fixed line the server
writes (`bad-request`).

### `GET /api/workspaces/{workspace}/capacity`

[Operators](#operators) only (an admin of a workspace someone made later gets `403` `operator_only`, a
member `403`, an outsider `404`, no login `401`), with a browser session: an access token, an
operator's too, is `403` `token_refused`. The reply is never cached (`Cache-Control: no-store`).
It is the server's capacity view in Server admin → Capacity. It reads the data filesystem's `statfs`
and the counters the server already keeps; it never walks a space's files, so a request does a bounded
amount of work and ends when the caller goes away.

```json
{
  "warning_percent": 10,
  "filesystem": {
    "total": {"state": "measured", "bytes": 100000000000, "count": null, "measured_at": "2026-12-10T08:30:00Z"},
    "used": {"state": "measured", "bytes": 60000000000, "count": null, "measured_at": "2026-12-10T08:30:00Z"},
    "free": {"state": "measured", "bytes": 40000000000, "count": null, "measured_at": "2026-12-10T08:30:00Z"},
    "available": {"state": "unavailable", "bytes": null, "count": null, "measured_at": null},
    "low_space": false
  },
  "library": {
    "scope": "workspace",
    "versioned": {"state": "measured", "bytes": 2000000, "count": null, "measured_at": "2026-12-10T08:30:00Z"},
    "unversioned": {"state": "unavailable", "bytes": null, "count": null, "measured_at": null},
    "photos": {"state": "measured", "bytes": 1000000, "count": null, "measured_at": "2026-12-10T08:30:00Z"},
    "total": {"state": "unavailable", "bytes": null, "count": null, "measured_at": null}
  },
  "host": {
    "report": {"state": "current", "collected_at": "2026-12-10T08:20:00Z"},
    "update_archives": {"state": "measured", "bytes": 1234567890, "count": 3, "measured_at": "2026-12-10T08:20:00Z"},
    "unfinished_archives": {"state": "measured", "bytes": 0, "count": 0, "measured_at": "2026-12-10T08:20:00Z"},
    "archive_filesystem": {
      "total": {"state": "measured", "bytes": 107374182400, "count": null, "measured_at": "2026-12-10T08:20:00Z"},
      "available": {"state": "measured", "bytes": 53687091200, "count": null, "measured_at": "2026-12-10T08:20:00Z"},
      "low_space": false
    },
    "images": {"state": "measured", "bytes": 4186000000, "count": null, "measured_at": "2026-12-10T08:20:00Z"},
    "backup_host": {"state": "not_measured", "bytes": null, "count": null, "measured_at": null},
    "restore_drill": {"state": "missing", "collected_at": null, "result": null, "duration_ms": null, "snapshot_age_seconds": null, "bytes": null}
  }
}
```

Every number is a `figure` with all four fields: `state` is `measured`, `stale`, `unavailable` or
`not_measured`; `bytes`, `count` (for a figure that counts files: the update archives) and
`measured_at` (UTC) are set only when it is `measured` or `stale`, and a figure with no count has
`count` `null`. A figure that could not be read is `unavailable` with `null` numbers, never `0`; a
figure the server doesn't look at is `not_measured`; a `stale` figure is a real value that is old, with
the time it was measured, and is never to be shown as current.

- `filesystem` is the filesystem that holds the server's data folder, read with `statfs` and counted in
  its fragment size on Linux (`f_frsize`, or the block size when it is zero) and its block size on
  macOS: `total`, `used`, `free` (`Bfree`, which includes blocks the system reserves) and `available`
  (`Bavail`, what the server can use). `available` is never worked out from `free`. When it can't be read, or is more than
  `free`, only `available` is `unavailable`; when the filesystem can't be read or its figures disagree
  (no total, more used or free than the total), every figure is.
  `low_space` is true exactly when `available` is measured and is at most `warning_percent` (10) percent
  of `total`, decided on the server in whole bytes. It is a warning that a person has to visit to see,
  not monitoring, and says nothing when `available` is unavailable.
- `library` is the workspace of the request's path only (`scope` is `workspace`), all its spaces,
  archived ones included, counted by `internal/quota`: files with history (`versioned`: Git storage,
  history included), files without history (`unversioned`: the stored large files) and app photos
  (`photos`, by the size of the file and its thumbnail, not the disk space it takes); `total` is their
  sum, measured only when the three are. Each category fails on its own. It names no space, owner or
  document and is not a breakdown of the filesystem's `used`.
  A space's two files figures are kept as it changes, so after a restart they are `unavailable` until
  the server has counted the space: a warm-up at start counts every space (archived ones too), one at a
  time and in the background, so it never delays the start or a request. It takes a space's
  lock only to keep a count, never while it counts, so a space is read and written as usual meanwhile;
  it keeps a count only if the space has not changed since the count began, skips a space that is busy
  (retrying a few times; a change counts it anyway), counts nothing for a space removed or replaced
  since it was listed, and ends at shutdown before the database closes.
- `host` is for what only the host sees, read from the report that the host's collector writes
  (`TASKTO_CAPACITY_REPORT_DIR`; the format and every rule of the reader are in
  [capacity-report.md](capacity-report.md)). The server runs nothing and reads one file, `report.json`,
  opened without following a link or blocking, which must be a regular file owned by root of at most
  4096 bytes, one UTF-8 JSON object with only the documented fields, whole numbers and a real time;
  anything else is `invalid` as a whole, and no part of it is used. No path, file, host or image name
  and no error text is in the reply.
  - `report.state` is one of five, apart from each other: `current`; `stale` (valid, but `collected` is
    more than an hour before the server's own time); `missing` (no directory set, or no file: the
    collector isn't installed or hasn't run); `invalid` (the file breaks a rule, or `collected` is more
    than five minutes ahead of the server's clock); `unavailable` (the server could not read it, for
    example for a permission, or because the directory itself can't be reached: a link loop, a path
    that isn't a directory). `collected_at` is the collector's time, `null` unless `current` or
    `stale`.
  - `update_archives` is the number of the updater's archives (`count`) and their **logical** size
    (`bytes`, what `stat` says: not the disk they take and not what removing them would free);
    `unfinished_archives` the same for the `.part` files of a backup that was not finished.
  - `archive_filesystem` is the filesystem of the backup directory, from its own `total` and what a
    user who is not root can still use (`available`); `low_space` is true exactly when the report is
    `current` and `available` is at most `warning_percent` (10) percent of its own `total`, decided
    on the server in whole bytes. It is not compared with the data filesystem, and a `stale` report
    raises no warning.
  - `images` is the size Docker gives for all the host's images, as one aggregate, shared layers
    counted once, other services' images included.
  - With `missing` every figure is `not_measured`; with `invalid` or `unavailable` they are
    `unavailable`; with `stale` they are `stale`; a part the report left out is `unavailable`, never
    `0`. `backup_host` is always `not_measured`: the server reads nothing about the backup host.
  - `restore_drill` is the last restore drill the host recorded, read from `drill.json` in
    `TASKTO_RESTORE_DRILL_DIR` (the format and the reader's rules are in
    [restore-drill-report.md](restore-drill-report.md)); it is read on its own, so it is `missing`
    while the report is `current` and the other way round. `state` is `current`, `stale` (valid, more
    than 45 days old), `missing` (no directory set, or no file), `invalid` (the file breaks a rule, is
    not root's or not a regular file, or is dated more than five minutes ahead of the server's clock)
    or `unavailable` (the server could not read it). With `current` or `stale` it has `collected_at`,
    `result` (one of `passed`, `no_snapshot`, `restore_failed`, `verify_failed`, `not_healthy`,
    `no_owner`, `cleanup_failed`, `interrupted`), `duration_ms` (the sum of the steps the drill
    recorded, `null` when it recorded none), `snapshot_age_seconds` and `bytes` (`null` when not
    recorded, never `0`); otherwise they are all `null`. No path, file or error text is in it.
  - The answer is a measurement of one moment. The web app keeps what it was given while the page is
    open, so it works out the hour itself from `collected_at` and its own clock: when a `current` report
    passes an hour, the page shows it as `stale` (every figure marked old, no archive-disk warning)
    without asking again, and a refresh gives the server's own answer.

### `GET /api/workspaces/{workspace}/capacity/load`

[Operators](#operators) only (an admin of a workspace someone made later gets `403` `operator_only`, a
member `403` `admin_only`, an outsider `404`, no login `401`), with a browser session: an access token, an
operator's too, is `403` `token_refused`. The reply is never cached (`Cache-Control: no-store`). It is the
server's own load since it started, kept in memory by `internal/loadstats`: nothing is stored, nothing is
sent anywhere, there is no listener of its own, and a restart resets every counter.

```json
{
  "since": "2026-12-20T09:00:00Z",
  "now": "2026-12-20T09:30:00Z",
  "in_flight": 3,
  "requests": 1204,
  "classes": {"informational": 2, "success": 1180, "redirect": 0, "client_error": 21, "server_error": 1},
  "routes": [
    {
      "route": "GET /api/workspaces/{workspace}/tokens",
      "requests": 40,
      "classes": {"informational": 0, "success": 40, "redirect": 0, "client_error": 0, "server_error": 0},
      "total_millis": 212,
      "latency_millis": [
        {"up_to_millis": 5, "count": 31},
        {"up_to_millis": 10, "count": 6},
        {"up_to_millis": null, "count": 0}
      ]
    }
  ],
  "sqlite": {"busy_returns": 0},
  "gauges": {
    "queues": {
      "jobs": [{"kind": "card.due-reminder", "pending": 12, "running": 0, "overdue": 0, "oldest_due_seconds": 0}],
      "jobs_truncated": false,
      "app_effects": {"pending": 0, "running": 0, "overdue": 0, "oldest_due_seconds": 0, "truncated": false},
      "integration_events": {"pending": 0, "running": 0, "overdue": 0, "oldest_due_seconds": 0, "truncated": false},
      "integration_messages": {"pending": 0, "running": 0, "overdue": 0, "oldest_due_seconds": 0, "truncated": false}
    },
    "turns": {"running": 2, "queued": 0},
    "cli_turns": {"running": 1, "waiting": 0, "max_turns": 8, "max_turns_per_person": 3, "busiest_person": 1},
    "streams": {"open": 9, "topics": 4, "refused": 0, "max_per_person": 16},
    "conversation_streams": {"open": 3, "busiest_person": 2, "max_per_person": 16},
    "browsers": {"running": 1, "max": 4},
    "backup": {"health": "ok", "interval_seconds": 86400, "retry_window_seconds": 7200,
      "last_success_age_seconds": 21600, "due_in_seconds": 68400, "last_duration_seconds": 90.5,
      "last_bytes": 5242880, "last_added_bytes": 1048576, "worst_case_loss_seconds": 90090},
    "host": {"samples": [{"at": "2026-12-20T09:29:45Z", "cpu_percent": 12.5, "mem_used_bytes": 4294967296,
      "mem_total_bytes": 8589934592, "load1": 0.5}]}
  }
}
```

- `routes` has one entry per route pattern of the server's router (`r.Pattern`, as registered, with
  its `{workspace}` placeholders unfilled), sorted by pattern; a request no route claimed is counted
  under the catch-all pattern that answered it. No path, query, header, user, workspace, address,
  prompt or token is ever in a label or a line: a test sends a request carrying each and checks that
  none is in the reply, and another lists the reply's fields and fails on any that is not a count, a
  duration, a time or a route pattern.
- `classes` count the final status by class (`informational` includes a `101` upgrade); `requests` is
  their sum. A handler that panics is counted as a `server_error` whatever it had written, and the
  panic then goes on to the server's own recovery. A request is counted when it ends, so a stream (the
  live events, the browser's view) counts when it closes, and while it runs it is in `in_flight` only;
  the counts add up (`requests` is the sum of the classes, and of each route's buckets) when no request
  is in the middle of being counted.
- Every request that reaches the server's handler is counted, once, because the counting is the outermost handler (a request the connection drain refuses with `503` before it, and a connection that fails before a request is read, are not). A
  request the router never reached has no pattern, so it is counted under the fixed label of the layer
  that answered it: `csrf` (the CSRF guard's `403` and `415`), `account` (the refusal of a request whose
  session is not the account the page expects, or has no login to compare), `gateway` (the traffic the
  published pages' gateway answers itself) or `unmatched` (nothing claimed it). A request such a layer
  lets through is counted under its route pattern and never under the layer's label. The labels are
  constants of the server's code, never a path, host, query, user or token.
- `latency_millis` is a histogram with fixed upper bounds of 5, 10, 25, 50, 100, 250, 500, 1000, 2500,
  5000 and 10000 ms and a last bucket with `up_to_millis` `null` for anything slower; each bucket
  counts the requests that took at most its bound and more than the one before (not cumulative), so
  the counts add up to `requests`. `total_millis` is the whole time spent on the route.
- `sqlite.busy_returns` counts the times a write's turn didn't come within its five seconds, or the database
  returned `SQLITE_BUSY` or `SQLITE_LOCKED` to the server after them (`internal/db.OpenCounted`, a connector around the driver that
  looks at the error of a statement, a prepared statement, a begin and a commit and keeps no query
  text; each `busy_retry` answer follows a busy return counted here). A busy error that comes from stepping through rows (`rows.Next`) or from opening a connection
  (`Connect`) is not counted, so the figure is a lower bound. The wrapper's cost is inside the noise of
  a write transaction: `BenchmarkTransactionPlain` and `BenchmarkTransactionCounted` in `internal/db`
  measure it, and `BenchmarkHandlerPlain` and `BenchmarkHandlerWrapped` in `internal/loadstats` measure
  the HTTP counting.
- `gauges` is what the server holds at the moment of the read, each part read on its own and only from
  what the server already keeps: nothing is sampled, stored or started for it, except that the first
  read starts the host sampler (`internal/hostmetrics`), which the Capacity view and the apps' host
  data source use too. A part that can't be read is `null` (`unavailable`) and never `0`; a figure that
  is measured and zero is `0`. Every part is a count, a duration, a size or a time: no name, id, path,
  kind of a person's work or content is in it, and the only labels are the scheduler's registered job
  kinds. The route does the reads with a three second limit and answers the rest of the report whatever
  a part does.
  - `queues.jobs` has one entry per kind the server registered with the scheduler, sorted by kind
    (a row of a kind this server doesn't know is not shown): `pending` and `running` jobs, `overdue`
    (pending jobs whose time or next try has passed, and running jobs whose lease has ended) and
    `oldest_due_seconds`, how long the oldest overdue one has waited, the scheduler's lease lag
    (`0` with nothing overdue). The pending jobs are read, soonest due first, up to 10,000 through
    the partial index `scheduled_jobs_pending_due`, so the read never walks the table; with more than
    that `jobs_truncated` is `true` and the pending counts are the soonest 10,001 (a lower bound), the
    overdue ones included first. `app_effects` (the apps' outbox), `integration_events` and
    `integration_messages` have the same four figures for their one queue, from their `*_due` indexes
    (`app_effects_due`, `integration_events_due`, `integration_messages_due`); a running row is
    overdue when its lease ended. Each of the three is read with the same bound: its rows, soonest
    next try first, up to 10,000 per state, so a longer queue is `truncated: true` and its counts are
    a lower bound (10,001 at most per state). A timestamp that can't be read makes the whole `queues`
    part `null`.
  - `turns` is the conversations' per-conversation gate: `running` turns (and the changes that hold a
    conversation alone) and `queued`, the ones waiting behind them.
  - `cli_turns` is the CLI worker's occupancy against its caps, `max_turns` in all and
    `max_turns_per_person` (8 and 3 on the server's own worker): `running` and `waiting` turns and
    `busiest_person`, the most turns one person has running. With `-cli-workers local` the server reads
    its own worker; with `-cli-workers container` it asks the worker process for the same five counts,
    `GET /occupancy` on the worker's socket (the owner-only socket is the route's authentication, as for
    the worker's other routes; the reply is those five counts and nothing else, and the server refuses a reply with a field missing, null or
    added, a count that is negative, fractional or not a bare number, anything after the object, or a body over 1 KiB), with a one second limit. It
    is `null` when CLI workers are off, and in container mode when the worker doesn't answer in time,
    answers with an error or sends a reply that isn't five counts: a worker that can't be asked is
    unknown, never `0`. `browsers` (`running` agent browsers against `max`, the `-browser-max` cap) is
    read the same way (`GET /browser/occupancy` on the worker, two counts, the same limit and checks) and
    is `null` when the agent browser is off or the worker can't be asked.
  - `streams` is the live hub only (whiteboards, cursors, presence): `open` streams across `topics`,
    `refused` since start (the `too_many_streams` answers, which a restart resets) and the cap per person.
    The conversations' own event streams have their own cap and are `conversation_streams`.
  - `conversation_streams` is the conversations' own event streams (`GET …/conversations/{conversation}/events`,
    including a shared conversation's viewers): `open` streams, `busiest_person`, the most one person has
    open, and `max_per_person`, the cap that answers `too_many_streams` (16). No person or conversation
    is named.
  - `backup` is read from the backup schedule's `status.json`, as the Updates and backups screen is:
    `health` (`none` when no schedule has reported, `pending`, `ok`, `incomplete`, `failing` or `late`),
    `interval_seconds` (one day for the nightly schedule, or the schedule's own interval) and `retry_window_seconds`
    (retries times the retry interval), both `null` when no schedule has reported, `last_success_age_seconds`, `due_in_seconds` (negative once the
    backup is late), and the last run's `last_duration_seconds`, `last_bytes` and `last_added_bytes`,
    each `null` until the schedule has recorded it. **`worst_case_loss_seconds`** is the most work a
    restore could lose if the server were lost right now, worked out on the server as
    `max(now, due_by) - last_success + last_duration`: what is written just after a backup starts is
    safe only once the next one has succeeded, which the schedule promises by `due_by` (the next scheduled time
    plus the retry window plus one hour), and the snapshot is of the moment the run began, so the last
    run's duration is added (left out, a lower bound, when it is `null`). Once the backup is late
    (`now` is past `due_by`) the window is measured to `now` and grows with every read, since what was
    written since the last success is unprotected until a backup succeeds. It is `null` before a first
    success or when the schedule has no `due_by`.
  - `host` is the host sampler's last hour, at most 240 samples 15 seconds apart: `cpu_percent`
    (`null` for a sample with no earlier one to compare), memory used and total in bytes and the
    one-minute load. `samples` is empty where the sampler can't read the host's memory, load and CPU
    (not Linux) and `host` is `null` when it can read nothing at all, not even the data disk.
- Server admin → Capacity shows this reply in four panels beside the disk figures, with its own request and a
  Refresh button that reads both again (`web/src/settings/CapacityLoad.tsx`). **Load** has the requests, the
  rate over the time counted, in-flight requests, server errors and busy returns, and the routes grouped by the
  part of the API after `/api/workspaces/{workspace}/` (or after `/api/`), busiest first (the eight busiest
  are shown), with the bucket the 95th percentile falls in and the average. The labels of requests that were
  refused before the router (`csrf`, `account`, `gateway` and `unmatched`) are not areas: they are listed apart
  under "Refused before the API" with a name and a line of explanation each, outside the cut of eight, and any
  other label with no `/` in it is listed there as it is. **Queues** has the four queues and each scheduler kind
  that has anything waiting, running or overdue; for a `truncated` queue the waiting and overdue counts are
  shown as `at least` (the running count and the oldest wait are not capped), and a queue with nothing overdue
  says so instead of a wait of zero. **Chats** has the turns, the CLI worker's and the browsers' use of their
  caps and the live streams with the refused count (none of the caps can be zero: the server replaces a zero
  with its default). **Recovery** has the backup's status, last success, duration, size, worst-case loss
  window (`at least` when the last run's duration is not known) and next attempt. A `null` part is shown as not
  available and never as `0`, and an answer is marked old, on every figure, five minutes after the page
  received it, by the page's own clock and never by the server's `now`, until it is refreshed. The host
  sampler's samples are not shown yet. What gave first in the measured runs, and what of it these panels show, is on
  [sizing](sizing.md#how-the-capacity-view-shows-it).

### `GET /api/workspaces/{workspace}/workspace-directory`

[Operators](#operators) only (an admin of a workspace someone made later gets `403` `operator_only`, a
member `403` `admin_only`, an outsider `404`, no login `401`), with a browser session: an access token, an
operator's too, is `403` `token_refused`. The reply is never cached (`Cache-Control: no-store`). It is
the server's read-only list of its workspaces, in Server admin → Workspaces, and it adds no access to
anything: it is one read of the `workspaces`, `memberships` and `spaces` tables, in one statement.

```json
{
  "workspaces": [
    {"id": 1, "name": "One", "created_at": "2026-12-01T09:00:00.000Z", "is_setup": true, "members": 12,
     "shared_spaces": 4, "deletion": null},
    {"id": 2, "name": "Finance", "created_at": "2026-12-10T14:30:00.000Z", "is_setup": false, "members": 3,
     "shared_spaces": 1, "deletion": {"state": "purging", "purge_after": "2027-01-19T09:00:00.000Z",
     "purge_blocked": "backup_pending", "purge_checked_at": "2027-01-19T09:15:00.000Z"}}
  ]
}
```

The workspaces come oldest first and each has exactly seven fields: `id` (the number the operator names it by in
[the deletion routes](#deleting-a-workspace), the only thing here that names a workspace beyond its name), `name`,
`created_at` (UTC; the deletion routes ask for it back, so a workspace that later gets the number is never the one
meant), `is_setup` (the workspace the server was set up with, which can't be deleted), `members` (its memberships,
admins and disabled accounts included), `shared_spaces` (its shared spaces, archived ones included; private spaces
are never counted) and `deletion`, which is `null` unless a deletion of this very workspace is `requested` or
`purging` (the same definition of suspended as everywhere), and then holds only its `state`, `purge_after` and what the
purge job found at its last pass, `purge_blocked` (one of [the closed list](#the-purge-of-a-deleted-workspace), or `null`
while nothing holds the purge back) and `purge_checked_at` (`null` before the first pass), the same two values `GET …/deletion`
has. Who asked and when is `GET …/deletion`. There is no member name or address, no space name, no content and no way to open a
workspace from the list: an operator who is not a member of a workspace still reads nothing of it, and every
`/api/workspaces/{workspace}/…` route of that workspace stays `404` for them. A workspace created or emptied while a
request runs shows as that statement saw it. `workspaces` is `[]`, never `null`, when there are none.

### Organization

A server may have one organization, which groups some of its workspaces. It changes nobody's access: a
workspace joining or leaving it changes no member, role, space or token, and the organization and its
org admins read no space, document, board, app or conversation. An org admin is a person the
[operator](#operators) names, who manages the membership of the organization's workspaces ([org admin's routes](#org-admin-routes)); the operator is not one unless the operator grants themselves the
role. These routes are for [operators](#operators) only (a member gets `403` `admin_only`, an admin of a
workspace someone made later `403` `operator_only`, an outsider `404`, no login `401`), with a browser
session: an access token is `403` `token_refused`. The workspace in the URL is only the one the operator is
an admin of. Every reply is `no-store`.

#### `GET /api/workspaces/{workspace}/organization`

```json
{
  "organization": {"id": 1, "name": "Acme", "created_at": "2026-12-18T09:00:00.000Z"},
  "workspaces": [
    {"id": 1, "name": "One", "in_organization": true},
    {"id": 2, "name": "Finance", "in_organization": false}
  ],
  "defaults": {"storage_quota_workspace": 0, "storage_quota_user": 0, "workspace_creation": "anyone"},
  "admins": [{"user_id": 3, "name": "Dana", "email": "dana@example.com", "granted_at": "2026-12-18T09:05:00.000Z"}]
}
```

`organization` and `defaults` are `null` (with `workspaces` and `admins` `[]`) while the server has no organization. `defaults` are the organization's [defaults](#patch-apiworkspacesworkspaceorganizationdefaults). `workspaces` lists
every workspace of the server with its id, name and whether it is in the organization, the same names the
[workspace directory](#get-apiworkspacesworkspaceworkspace-directory) shows, so the operator can choose
which to add.

#### `POST /api/workspaces/{workspace}/organization`

Body `{"name": "Acme"}` (1 to 100 characters, trimmed). `201` with the reply of the `GET`. A server has one
organization: a second is `409` `organization_exists`. A bad name is `400` `organization_name_length`.
Audited as `organization_created`, in the setup workspace's log.

#### `PATCH /api/workspaces/{workspace}/organization/defaults`

The organization's defaults for the workspaces in it, set by the operator only (an org admin is `403`
`operator_only` like any other non-operator, an access token `403` `token_refused`): they are the server's own
resources, so the role that manages membership has no say in them. Body, every field optional and at least one
required: `storage_quota_workspace` and `storage_quota_user` (whole bytes, `0` to `9007199254740991`, `0` for
no default) and `workspace_creation` (`anyone`, `admins` or `off`; `anyone` adds no restriction). Fields left
out keep their value. `200` with the reply of the `GET`; an empty body, an unknown field, a negative or
fractional quota or an unknown mode is `400` (`organization_defaults_invalid` with the `field` in its params, or
`invalid_json`); `404` `organization_not_found` while the server has no organization.

A default never widens anything: the value in force for a workspace of the organization is the **stricter** of
the default and the server's own setting, and a workspace outside the organization keeps the server's.
For a quota, the smaller non-zero value wins and `0` (none) is the least strict; equal values are the server's.
For the creation mode, `off` is stricter than `admins`, which is stricter than `anyone`: the mode applies to a
person who is a member of at least one workspace of the organization, whichever workspace they create from, and a
person with no membership in one is held to the server's mode alone. Both are read at the moment of the write,
so a save applies to the next write or creation with no restart. See [quotas.md](quotas.md#organization-defaults).

Audited as `organization_defaults_changed` in the setup workspace's log, in the transaction of the change, with
the `fields` that changed and the new value of each; saving what is already there records nothing.

#### `PUT` and `DELETE /api/workspaces/{workspace}/organization/workspaces/{target}`

Adds the workspace `target` to the organization, or takes it out. `204`. Doing it again is `204` and
records nothing. `404` `organization_not_found` when the server has no organization yet, `404`
`workspace_not_found` for a workspace that doesn't exist. A workspace is in at most one organization.
Audited as `organization_workspace_added` and `organization_workspace_removed`, in the target
workspace's own log.

#### `POST /api/workspaces/{workspace}/organization/admins`

Body `{"email": "dana@example.com"}`. Grants the org admin role to the account with that address, which
must be enabled and a member of at least one of the organization's workspaces: any other address, and an
address of no account, is `404` `member_not_found`, so the answer says nothing more than that. `201` with
the admin (`user_id`, `name`, `email`, `granted_at`), or `200` when the person already was one (nothing is
recorded). The operator may name their own address. Audited as `organization_admin_granted`, in the setup
workspace's log.

#### `DELETE /api/workspaces/{workspace}/organization/admins/{user}`

Takes the role from `user`: `204`, or `404` `member_not_found` for someone who isn't an org admin. Audited
as `organization_admin_removed`, in the setup workspace's log. Removing the last org admin is allowed:
the organization and the operator's other powers stay.

#### Org admin routes

For a person the [operator](#organization) named an org admin, with a browser session (an access token is `403`
`token_refused`, no login `401`). Anyone else, the operator included unless they hold the role, gets `404`
`organization_not_found`, as does an org admin whose role was taken away, so the answer never says whether an
organization exists. They are not under `/api/workspaces/{workspace}/…`: an org admin need not be a member of
the workspace, and these routes are the only door the role opens.

- `GET /api/organization`: `{"organization": {"id", "name", "created_at"}, "workspaces": [{"id", "name", "members"}]}`,
  the organization's workspaces and how many members each has, nothing else. The setup workspace is never listed.
- `GET /api/organization/workspaces/{target}/members`: the same reply as
  [`GET …/members`](#get-apiworkspacesworkspacemembers), without the two-factor marks.

Each read checks the caller's role and the workspace's place in the organization and reads in one database
snapshot, so a role taken away while the request runs never leaves a half-answered read: the request either began
with the role and answers from that snapshot, or is `404` (`organization_not_found`, `workspace_not_found`).
- `PATCH` and `DELETE /api/organization/workspaces/{target}/members/{user}`, and `GET`, `POST` and `DELETE`
  `/api/organization/workspaces/{target}/invites[/{invite}]`: the same bodies, replies, limits, emails and errors as
  the workspace admin's routes of the same names (role change, removal, invitations), through the same code, so
  `409` `last_admin` stops removing or demoting a workspace's last admin.

`{target}` is checked twice, before the request and again inside the write's transaction: a workspace that isn't
in the caller's organization (or never existed) is `404` `workspace_not_found` and changes nothing, and so is one
taken out of the organization while the request ran. The **setup workspace** can't be managed through these routes
at all: it is `404` `workspace_not_found` for every one of them, even when the operator put it in the organization,
because an admin seat there is the operator role, which an org admin must never be able to give, change or take. An
org admin also grants themselves nothing: an invitation addressed to their own email and a role change of their own
membership are `403` `org_admin_self_grant`, and the invitations they make carry a mark so that nobody can accept
one as its creator (`404` `invite_invalid`). Those invitations end with the role or the workspace's place: when the
operator removes the org admin role or takes the workspace out of the organization, the pending invitations an
org admin made (of that person, or of that workspace) are deleted in the same transaction, each recorded as
`invite_revoked` with `org_admin` and `cascade`, and an invitation whose creator no longer holds the role (or is
disabled, or whose workspace is no longer in the organization) is refused at acceptance with `404`
`invite_invalid` all the same. Every change records the workspace admin's event
(`member_role_changed`, `member_removed`, `invite_created`, `invite_revoked`) in the target workspace's log with
`org_admin` set, in the same transaction; a refused request records none. These routes add no access to
anything else: an org admin reads no space, document, board, app or conversation of a workspace without a
membership of the space, every `/api/workspaces/{workspace}/…` route of a workspace they aren't in stays `404`, and
being an org admin changes what they read in their own workspaces by nothing.

### `GET /healthz`

No login, for the container's healthcheck, the updater and a proxy that only needs to know the process is alive:
`200` while the database answers, `503` when it doesn't. The agent runtime doesn't change the status. Besides the
version, the database and the agent runtime's state (`off`, `starting`, `ready` or `stopped`; `agent_after_restart` is `off`, and otherwise left out, while an
operator's saved choice to turn a running agent off waits for a restart), it says whether the
server has finished its start-up work (`ready`, `warming`, `failed`; see [`GET /healthz/ready`](#get-healthzready)),
which never changes the status code:

```json
{"status": "ok", "version": "v1.2.3", "database": "ok", "agent": "ready", "ready": false, "warming": ["knowledge_counters"], "failed": []}
```

### `GET /healthz/ready`

No login, `no-store`, read-only, for a proxy or a script that must not send people to a server that is still
starting. `503` until every start-up task has finished, then `200` for as long as the process runs. A task that fails
is tried again a few times (three attempts, one second apart and then two) before it counts as finished.
The body is the same closed words everywhere, never a space, path, count or error text:

```json
{"ready": false, "warming": ["search_sync", "whiteboard_recovery"], "failed": []}
```

`warming` and `failed` list tasks from a closed set: `knowledge_counters` (the storage counters of every space,
`Store.WarmAll`), `search_sync` (the search index catching up with the knowledge base, boards, app records and
conversations) and `whiteboard_recovery` (boards that still had an operations log). A task that still fails
after its attempts moves from `warming` to `failed`: it is finished, so it no longer holds `ready` back and the reply is
`200` with the task named in `failed` for as long as the process runs (the reason is in the server's log). A space
removed while the search index catches up counts as done. A task that is stopped by shutdown stays in `warming`. The server answers requests the whole time: `ready` is about whether the start-up work has had its turn, not about whether it can serve; a non-empty `failed`
means a figure or a search result may be incomplete until that work is done another way.

### `GET /healthz/backup`

No login, for outside monitoring: `200` while backups are on time (`ok`, `pending`, `incomplete`,
`failing`), `503` when a night or an interval was missed (`late`), no schedule has run (`none`) or the
status can't be read (`unknown`). It never says why a backup failed, which can name the
backup host:

```json
{"status": "ok", "last_success": "2026-03-10T03:16:40Z", "due_by": "2026-03-11T10:15:00Z"}
```

## Storage usage

What each space stores, and the operator's storage quotas ([quotas.md](quotas.md)). Sizes
are in bytes; a quota of `0` is none, which is what a server has until its operator sets
one (`-storage-quota-workspace`, `-storage-quota-user`). Both routes take a browser session,
not an access token. The figures are the ones the server keeps as it writes: reading them
walks nothing in git.

### `GET /api/workspaces/{workspace}/usage`

Admins. Every space of the workspace, and only that workspace's: the shared spaces and each
member's private space, with its owner.

```json
{
  "quota": {"workspace": 107374182400, "user": 10737418240},
  "quota_sources": {"workspace": "server", "user": "organization"},
  "total": 123456789,
  "spaces": [
    {
      "id": 4, "kind": "private", "name": "Private",
      "owner": {"id": 7, "name": "Bob", "email": "bob@example.com"},
      "knowledge_versioned": 1048576,
      "knowledge_unversioned": 52428800,
      "attachments": 3145728,
      "total": 56623104,
      "limit": 10737418240
    },
    {"id": 2, "kind": "shared", "name": "Team", "knowledge_versioned": 2097152,
     "knowledge_unversioned": 0, "attachments": 0, "total": 2097152, "limit": 0}
  ]
}
```

`knowledge_versioned` is what git keeps of the space's knowledge base, every version
included; `knowledge_unversioned` the bytes of its [unversioned files](#unversioned-files);
`attachments` the apps' photos, thumbnails included, with the uploads on their way at the
size they declared. `quota` is the limit in force for the workspace, the stricter of the server's and, for a
workspace of the [organization](#organization), the organization's default, and `quota_sources` says where each
one comes from, `server` or `organization`. `limit` is the quota of the space itself: the private space's, and `0`
for a shared one, which only the workspace's quota bounds. `total` is the sum over all the
spaces, the figure the workspace's quota is checked against. A member gets `403 admin_only`;
someone who isn't in the workspace, `404 workspace_not_found`.

### `GET /api/workspaces/{workspace}/usage/me`

Any member. Their own private space in the workspace, in the same shape (`space` is `null`
if they have none), and the quotas. It says nothing of any other member's.

```json
{"quota": {"workspace": 0, "user": 10737418240}, "quota_sources": {"workspace": "server", "user": "server"}, "space": {"id": 4, "kind": "private", "…": "…"}}
```

## Model price table and estimated cost

An admin's own prices for the models the workspace uses, and what the recorded usage would cost at
those prices (`internal/usageprices`). Nothing here is the provider's bill: the server fetches no
price at run time, and every cost is an **estimate** worked out from the token counts it recorded and
either the table the admins entered or, where they entered none for that day, the **default prices**
bundled with the server (list prices of common models, with the day they were checked: see
[Default prices](#default-prices)). Every route is for the workspace's admins, with a browser session
(not an access token): `403 admin_only` for a member, `403 token_refused` for an access token, `404
workspace_not_found` for someone outside the workspace.

A price table is versioned. A change saves the whole table as a new version with the day it takes
effect, and an old version is never edited (the database refuses an `UPDATE` of one), so the estimate
of a past day always uses the version that was valid on that day. The workspace has one currency, the
one of its first version. A price is a decimal text in the currency's major unit **per million
tokens**, with up to 6 decimals (`"0.075"`, `"15"`), or `null` for a kind of token the model has no
price for. A model is told apart by the `engine` and `model` the usage rows carry, matched exactly.

### `GET /api/workspaces/{workspace}/usage-prices`

The latest version, or `?version=N` for an older one (`404 usage_prices_not_found` when there is none).
A workspace with no prices yet answers `version` `0` and an empty table. Every answer carries
`defaults`, the bundled default prices (`currency`, `checked`, the day they were last compared with the
providers' price pages, and `prices` in the shape of the table's; an empty list when the server has none).

```json
{
  "version": 2, "currency": "USD", "effective_from": "2026-12-18", "created_at": "2026-12-18T09:00:00.000Z",
  "prices": [
    {"engine": "openai", "model": "gpt-x", "input": "0.075", "output": "0.3", "cache_read": null, "cache_write": null}
  ],
  "history": [
    {"version": 2, "currency": "USD", "effective_from": "2026-12-18", "created_at": "2026-12-18T09:00:00.000Z", "models": 1},
    {"version": 1, "currency": "USD", "effective_from": "2026-11-01", "created_at": "2026-11-01T08:00:00.000Z", "models": 1}
  ],
  "defaults": {
    "currency": "USD", "checked": "2026-12-18",
    "prices": [
      {"engine": "claude", "model": "claude-opus-5-5", "input": "4", "output": "20", "cache_read": "0.2", "cache_write": "5"}
    ]
  }
}
```

### `PUT /api/workspaces/{workspace}/usage-prices`

Saves a new version. The body is `{"version", "currency", "effective_from", "prices"}`: `version` is the
latest version the caller read (`0` for the first), `effective_from` a `YYYY-MM-DD` day in UTC (empty
means today) and `prices` the whole table, at most 500 models. `prices` is always an explicit list:
leaving it out or sending `null` is `400 bad_request` and saves nothing, and `[]` is the deliberate way
to clear the table. A `version` that isn't the latest is
`409 usage_prices_changed`. The first version may take effect on any day from 2000, which prices usage
already recorded; a later one takes effect today or later, and not before the previous version
(`usage_prices_effective`), so saving a change never alters the estimate of a day that has passed:
the server reads the UTC clock only after it holds the write lock, so a save that waited past midnight
takes effect on the new day and never on the one that just ended. A version that takes effect today
prices the **whole** current day, usage already recorded earlier that day included, and when several
versions take effect on the same day the latest one prices it. Answers `200` with the new version in the shape of the `GET`. Audited as `usage_prices_changed` in
the same transaction ([audit log](audit.md)); a refused request records nothing.

### `GET /api/workspaces/{workspace}/usage-prices/estimate`

The estimated cost of the workspace's recorded usage per person and month, from the usage rows
(`agent_usage_daily`) and the version valid on each row's UTC day. `?from=YYYY-MM&to=YYYY-MM` choose the
months, at most 13; the default is the current month and the two before it (`usage_range_invalid`
otherwise).

```json
{
  "currency": "USD", "from": "2026-10", "to": "2026-12",
  "estimated_cost": "75.000000525", "priced_rows": 4, "priced_turns": 12, "default_rows": 0, "unpriced_rows": 2, "unpriced_turns": 5,
  "people": [
    {"user_id": 7, "name": "Bob", "member": true, "month": "2026-12", "estimated_cost": "75.000000525",
     "priced_rows": 4, "priced_turns": 12, "unpriced_rows": 2, "unpriced_turns": 5}
  ],
  "priced": [
    {"engine": "openai", "model": "gpt-x", "price_source": "workspace", "rows": 4, "turns": 12, "estimated_cost": "75.000000525"}
  ],
  "unpriced": [
    {"engine": "openai", "model": "gpt-y", "reason": "unpriced_model", "rows": 2, "turns": 5}
  ]
}
```

`priced` lists what the cost came from, by engine, model and `price_source`: `workspace` for a price an
admin saved, `default` for a bundled default (largest first, at most 200); `default_rows` counts the usage
rows priced with a default, so a client can say that part of the figure rests on prices nobody here has
reviewed.

A cost is exact decimal text (a count times a price in whole millionths, summed as integers, never a
float) of up to 12 decimals, in `currency`; it counts only the rows the table can price. A row it can't
price is **never counted as free**: it is counted in `unpriced_rows` and `unpriced_turns`, and listed in
`unpriced` by engine, model and `reason`, so the admin sees which price to add:

| `reason` | The row |
|---|---|
| `unknown_model` | has no model recorded (`model` is `null`) |
| `unpriced_model` | has no entry for its engine and model in the version valid that day (or no version was valid yet), the entry has no price at all, or it holds tokens of a kind the entry has no price for |
| `unreported_count` | doesn't report the count of a kind the entry has a price for (such as cache reads), or only some of the turns added into the row reported it, or its input can't be told apart from its cache reads, so its cost can't be computed |

A CLI turn's usage row carries the model the CLI itself reported for the turn (Claude Code's and Grok
Build's stream name it, in the start event and on each assistant message, the main thread's last one
winning), as a model id only: a name that isn't one, such as `unknown`, counts as none. When the CLI
reports none, the row carries the model the turn asked for, which is only a model's own id when the
person chose one: `default`, `opus` and the other aliases price nothing. Codex's stream names no model, so
its rows carry the requested model, or none for `default`, and are unpriced (`unknown_model`).

A kind with no price and no reported count is left out of the cost. `priced_rows` is how many usage
rows the table could price, in all and for each person and month; a cost of `"0"` with `priced_rows`
`0` means nothing could be priced, not that the usage was free, and a client shows it as not available.
`name` is the member's name, or empty with `member` `false` for a person who has left the workspace but
whose usage is still kept. A row of usage that belongs to no person (a workspace's own spend) comes as
its own entry with `user_id` `null`, an empty `name` and `member` `false`, after the people of its month.
The reply holds counts and money only: no conversation, title, prompt or document.

**Input and cache reads are counted apart.** The cost charges input, output, cache reads and cache
writes each once, so the counts must not overlap. Codex and Antigravity report an input count that
already includes the cache reads (Codex's `cached_input_tokens`, Antigravity's `cache_read_tokens`, which
its output never lets exceed the input); the estimate prices their input as the input less the cache
reads. Claude Code, OpenCode, Grok and the agent runtime's providers report them apart and are priced as
they are. An engine is told apart by the row's source and engine (`usage.CacheReadInInput`), so a
sidecar provider that happens to be called `codex` is not treated as the Codex CLI, and a test fails for
a CLI nobody classified. Cache reads above the input, or an input that some turns reported without their
cache reads, can't be split and make the row `unreported_count`.

The daily rows keep which counts only some of their turns reported (`input_partial`, `output_partial`,
`cache_read_partial`, `cache_write_partial`, migration 0317), so a day where one turn reported a count and
another left it out is a partly reported day and, when its price needs that count, `unreported_count`,
never a lower figure shown as the whole.


### Default prices

The server ships a file of default prices (`internal/usageprices/defaults.json`, embedded in the binary):
for each model its `engine` and `model` as the usage rows carry them (the CLIs' names, `claude`, `codex`
and `grok`), input, output, cache read and cache write per million tokens (`null` where the provider lists
none), one currency (`USD`), the day the prices were last checked against the providers' own price pages
and the page of each engine. The file is checked by a test (decimals within the table's limits, an engine
with defaults, no model twice, a checked day, a source page per engine) and reviewed before each release
([releasing](releasing.md#review-the-default-prices)). A price is the provider's list price of the
standard tier below its long-context threshold, so a request above it costs more than the estimate says
(the providers charge two to five times more above it). `cache_write` is the 5-minute cache-write price.
Defaults are never fetched, never stored in a workspace until an admin saves them, and are not an
agreement with any plan the workspace has.

The estimate uses them only for a day with **no admin version in force**, and only in a workspace that has
no version or whose currency is the file's. An admin's version wins for every day it is in force,
including an empty one: saving `[]` is the way to clear the defaults, and a model the version leaves out
is unpriced, never taken from the defaults. So the defaults price the days before an admin's first version
takes effect, and the estimate's notice about rows priced with them says only that. The price screen
shows the defaults, marked with the day they
were checked, for a workspace with no version, and saving them is an ordinary `PUT` (audited as any other).

## Monthly spending caps

An admin's monthly cap per person, in the currency of the workspace's price table, and a default for
members with none of their own ([how it is enforced](budgets.md)). An amount is plain decimal text from `0` to
`1000000` with at most 6 decimals. Spend is the estimated cost of the UTC month of the turns the workspace
pays for (a workspace key or a shared CLI account), never a personal login or provider or a paired
computer, and never the provider's bill; turns on a model with no price are counted as `unpriced_turns` and
never refused. A turn on `default` or no model, which a CLI turn often is, is priced at its engine's
highest-priced model (or the shared account's pinned one) for the check. All of these answer for the workspace in the path only, with a browser session (an access
token is `token_refused`).

### `GET /api/workspaces/{workspace}/budgets`

Admins. The month, the day it resets and every member (at most 5000: `truncated` is `true` when the list was
cut, so a workspace with more members is never shown as complete) with their own cap (`cap`, null when none),
`unlimited` (`true` for a person an admin exempted from the workspace default), the cap that applies
(`effective_cap`: [the rule of the effective cap](budgets.md#the-effective-cap), null for an exempted person or with none),
`cap_source` (`person`, `group`, `default`, `none` or `unlimited`), `cap_group` (`{id, name}` of the SCIM group whose cap binds, null
unless `cap_source` is `group`) and their spend so far.

```json
{
  "currency": "USD", "month": "2026-12", "resets": "2027-01-01", "default": "50",
  "people": [
    {"user_id": 7, "name": "Bob", "cap": "20", "unlimited": false, "effective_cap": "20", "spent": "12.3456", "priced_turns": 41, "unpriced_turns": 2, "cap_source": "person", "cap_group": null}
  ],
  "truncated": false
}
```

Until the workspace has a price table, `currency` is the [default prices'](#default-prices) and `spent` is priced
with them; a cap can be set only once the workspace has a table of its own.

### `PUT /api/workspaces/{workspace}/budgets/default` and `PUT /api/workspaces/{workspace}/budgets/people/{user}`

Admins. Body `{"amount": "50"}`: sets the workspace default or a member's own cap (`0` refuses every
workspace-funded turn) and answers `200` with the new overview. `409 budget_no_prices` when the workspace has
no price table, `400 budget_cap_invalid` for another amount, `404 budget_member_unknown` when the person
isn't a member of this workspace. A member's body may instead be `{"unlimited": true}` (with no amount): **no
cap** for that person, who is then never refused whatever the workspace default says; `400 budget_cap_invalid`
for it on the default or with an amount, and removing the person's cap (below) puts the default back. Audited as `usage_budget_changed` in the same transaction, without the
amount ([audit log](audit.md)); a refused request records nothing.

### `DELETE /api/workspaces/{workspace}/budgets/default` and `DELETE /api/workspaces/{workspace}/budgets/people/{user}`

Admins. Removes a cap (a person with none falls back to the default) and answers `200` with the new overview,
audited the same way. Removing a cap that isn't there changes and records nothing.

### `GET /api/workspaces/{workspace}/budgets/groups`

Admins. The workspace's SCIM directory groups ([scim.md](scim.md)), at most `scimgroups.MaxGroups` of them,
by name: `id`, `name`, `members` (the count) and `cap` (the group's monthly cap, null when it has none), and the
`currency` of the workspace's price table (empty until it has one). `no-store`. A group's cap binds its people at admission, in the alerts and in every person's `effective_cap`
([budgets.md](budgets.md#the-effective-cap)).

```json
{"currency": "USD", "groups": [{"id": 3, "name": "Sales", "members": 12, "cap": "20"}]}
```

### `PUT /api/workspaces/{workspace}/budgets/groups/{group}` and `DELETE /api/workspaces/{workspace}/budgets/groups/{group}`

Admins. `PUT` body `{"amount": "20"}` sets the group's cap, which is meant to apply to each of its people (`0` to
`1000000`, at most 6 decimals, the same parser and `400 budget_cap_invalid` as a person's cap; there is no `unlimited` for a
group, and the exemption stays per person); `DELETE` removes it. Both answer `200` with the list above.
`404 scim_group_not_found` for a group that doesn't exist or belongs to another workspace (the same answer for both),
`409 budget_no_prices` until the workspace has a price table, `403 admin_only` for a member (the role is read again in the
write's transaction), `token_refused` for an access token. Audited as `usage_group_budget_changed` in the same transaction
(target: the SCIM group; details `currency` and `cleared` only, never the amount or the group's name); a refused request, and
removing a cap that isn't there, record nothing. Deleting the group through SCIM, or the workspace, removes its cap.

### `GET /api/workspaces/{workspace}/budgets/me`

Any member, only their own numbers: the cap that applies (`cap`, null when none), where it comes from (`cap_source`: `person`,
`group`, `default` or `none`, which is also what an exempted person reads; never a group's id or name), `spent`, `remaining`
(never below `0`, null with no cap), the month, the day it resets and their priced and unpriced turns.

### Alerts

When a person's spend reaches 80% and then 100% of their cap, they and the workspace's admins get an inbox
notification (`budget_reached`, and `budget_member_reached` for the admins), once per person, month and
threshold, of their [effective cap](budgets.md#the-effective-cap) whether it is theirs, a group's or the default's (`usage_budget_alerts`); it carries the percentage and, for an admin, the person's name, never an
amount or any content. It is worked out when a turn's reservation is released and when a turn is refused, and
writes only when a threshold not yet sent has been reached.

## Provider invoices

What a provider invoiced for a month, entered by an admin, beside the estimate of the same usage, so the
estimate's drift from the bill is visible ([how to read it](budgets.md#reconciliation)). Nothing is imported
and no provider is called: the invoice is the admin's own figure, the estimate stays an estimate, and nothing
here feeds a [spending cap](budgets.md). Every route is for the workspace's admins, with a browser session (not
an access token): `403 admin_only` for a member, `403 token_refused` for an access token, `404
workspace_not_found` for someone outside the workspace. Replies are never cached.

### `GET /api/workspaces/{workspace}/usage-invoices`

`?from=YYYY-MM&to=YYYY-MM` choose the UTC months, at most 12; the default is the current month and the two
before it. A month in the future, or older than the usage the server keeps (400 days), is
`400 usage_invoice_range`. One row per month and engine that has an invoice or workspace-funded usage, the
latest month first:

```json
{
  "currency": "USD", "from": "2026-11", "to": "2026-12",
  "rows": [
    {"month": "2026-12", "engine": "claude", "invoice": {"amount": "412.5", "currency": "USD", "updated_at": "2026-12-19T09:00:00.000Z"},
     "estimated_cost": "398.123456", "lower_bound": false, "difference": "14.376544", "currency_mismatch": false,
     "priced_turns": 310, "unpriced_turns": 0, "default_priced_turns": 0, "unknown_funding_turns": 4}
  ]
}
```

`estimated_cost` counts only the usage the workspace pays for (`funding` `workspace_key` or
`workspace_cli_account`, including usage with no person, such as embeddings) priced as the
[estimate](#get-apiworkspacesworkspaceusage-pricesestimate) prices it, with the exact decimal text of
that route. Usage on a person's own provider or login or on a paired computer is never in it.
`unknown_funding_turns` counts the turns of rows recorded before the funding was kept: they are never
counted in the estimate and are shown as such. `unpriced_turns` are turns the table can't price; when it is
above `0`, `lower_bound` is `true` and `estimated_cost` is a lower bound, never a cost with those turns at
zero. `default_priced_turns` are turns priced with the bundled defaults. `difference` is the invoice minus
the estimate as exact decimal text (a positive number means the bill is higher), `null` when there is no
invoice or when the invoice's currency isn't the price table's (`currency_mismatch` is then `true`).

### `PUT /api/workspaces/{workspace}/usage-invoices/{month}/{engine}`

Body `{"amount": "412.5"}`: decimal text from `0` to `1000000` with at most 6 decimals, never a number
(`400 usage_invoice_amount`). `{month}` is `YYYY-MM`, not in the future and not older than the usage that is
kept (`400 usage_invoice_month`); `{engine}` is the engine as the usage rows and the price table name it
(`400 usage_invoice_engine`). It saves or replaces the invoice in the price table's currency and answers `200` with
the month's row of the report above. `409 usage_invoice_no_prices` until the workspace has a price table,
`409 usage_invoice_limit` for a 1001st invoice. Audited as `usage_invoice_changed` in the same transaction,
without the amount or the engine ([audit log](audit.md)); a refused request records nothing.

### `DELETE /api/workspaces/{workspace}/usage-invoices/{month}/{engine}`

Removes the invoice and answers `204`; `404 usage_invoice_not_found` when there is none (nothing is
recorded then). Audited the same way, with `cleared` set.

## Adoption settings

A workspace has one setting for the [adoption report](adoption.md): the smallest group the report shows as a
number. Both routes are for the workspace's admins, with a browser
session (not an access token): `403 admin_only` for a member, `403 token_refused` for an access token, `404
workspace_not_found` for someone outside the workspace. Replies are never cached. The [report](#post-apiworkspacesworkspaceadoptionreport) reads them.

### `GET /api/workspaces/{workspace}/adoption/settings`

```json
{"min_group_size": 5, "version": 0}
```

A workspace that never saved it has the default, `5`, at `version` `0`; a read writes nothing. A value saved below `5`
before the floor was raised reads `5`.

### `PUT /api/workspaces/{workspace}/adoption/settings`

Body `{"min_group_size": 8, "version": 0}`, both required: `version` is the one read. `min_group_size` is a whole
number from `5` to `1000` (never below `5`, which no setting can lower); anything else is `400
adoption_settings_invalid` and nothing is saved. A `minutes_per_turn` field, `null` or a whole number, is accepted
and ignored, so a form opened before the time-saved estimate was removed still saves its group size: it changes,
returns and records nothing of its own. Any other unknown field, or a `minutes_per_turn` that is not `null` or a whole
number, is `400 invalid_json`. A `version` that is not the
current one is `409 adoption_settings_changed` with `{"error", "code", "current"}`, the settings as they are now.
It answers `200` with the saved settings and the next `version`. A request that changes nothing answers `200` with
the current settings, keeps the version and records nothing. A change is audited as `adoption_settings_changed` in
the same transaction, with the new group size only ([audit log](audit.md)); a
refused request records nothing.

## Adoption report

### `POST /api/workspaces/{workspace}/adoption/report`

How many of the workspace's people use the agent, and what they made, for the workspace and for each of its SCIM
directory groups, in counts that name no one ([what is counted and what is never shown](adoption.md)). It is a `POST`
and not a `GET` because every view is [audited](audit.md) and a `GET` writes nothing. For the workspace's admins,
with a browser session (not an access token): `403 admin_only` for a member, `403 token_refused` for an access token,
`404 workspace_not_found` for someone outside the workspace. The reply is never cached.

Body `{"from": "2026-11-23", "to": "2026-12-21"}`: UTC days, both optional. `to` defaults to today and `from` to 29 days
before `to`, so `{}` is the last 30 days. The range covers at most 92 days and starts no earlier than 400 days back;
anything else is `400 adoption_range` with the parameters `max` and `retention`, and records nothing.

The workspace's setting (the [smallest group](#adoption-settings)) and every figure are read
in one snapshot, after the admin role is read again in that same transaction; the event is then recorded in a write
transaction of its own, before the reply is sent, which checks the role once more. Nothing is returned to an admin who
lost the role in between.

```json
{
  "from": "2026-11-23",
  "to": "2026-12-21",
  "min_group": 5,
  "suppressed": false,
  "workspace": {
    "usage": {
      "members": {"status": "shown", "value": 42},
      "agent_users": {"status": "shown", "value": 17},
      "turns": {"status": "shown", "value": 604},
      "input_tokens": {"status": "shown", "value": 1830000},
      "output_tokens": {"status": "unreported", "value": null}
    },
    "created": {
      "apps": {"total": {"status": "shown", "value": 9}, "by_agent": {"status": "shown", "value": 6}, "by_person": {"status": "shown", "value": 3}},
      "cards": {"total": {"status": "shown", "value": 120}, "by_agent": {"status": "suppressed", "value": null}, "by_person": {"status": "suppressed", "value": null}}
    },
    "conversations": {
      "total": {"status": "shown", "value": 211},
      "manual": {"status": "shown", "value": 190},
      "app": {"status": "shown", "value": 12},
      "routine": {"status": "shown", "value": 9}
    }
  },
  "groups": [
    {"position": 1, "status": "shown", "name": "Support", "usage": {"members": {"status": "shown", "value": 12}, "...": "..."}, "created": {"apps": {"...": "..."}, "cards": {"...": "..."}}},
    {"position": 2, "status": "suppressed", "name": null, "usage": null, "created": null}
  ]
}
```

`workspace` is `null` and `suppressed` is `true` when the workspace has fewer people than the smallest group, and
`groups` is then an empty list. A group under the smallest size is listed with `status` `suppressed`, no name and no
figures; a figure whose own count, or whose complement in its group, is under it is `{"status": "suppressed",
"value": null}` and never a number or zero. There is no estimate of time saved. A figure's `status` is `shown`, `suppressed` or, for token
counts an engine did not report, `unreported`. `conversations` is a workspace figure only: there is no breakdown of
conversations by group. The reply holds no user id, name, email, conversation id, title or document path.

The view is audited as `adoption_report_viewed` with the number of days of the range and nothing else (never a date, a
figure or a group); a refused request, including a bad range, records none.

### `POST /api/workspaces/{workspace}/adoption/report/export`

The same report as a file, [exactly what the page shows](adoption.md#the-download). Body
`{"format": "json", "from": "2026-11-23", "to": "2026-12-21"}`: `format` is `json` or `csv` and required (anything else
is `400 adoption_export_format`), `from` and `to` are as for the report, with the same range rules (`400 adoption_range`).
For the workspace's admins, with a browser session (not an access token): `403 admin_only` for a member, `403
token_refused` for an access token, `404 workspace_not_found` for someone outside the workspace.

It answers `200` with the file: `Content-Type` `application/json` or `text/csv; charset=utf-8`, `Content-Disposition:
attachment; filename=adoption-report-<from>_<to>.<format>` (two days and the format, no group or workspace name),
`Cache-Control: no-store` and `X-Content-Type-Options: nosniff`. The JSON is the report's reply above. The CSV has the
header `from,to,scope,position,group,metric,status,value` and one row per figure; a figure that is not
shown has the text `suppressed` (or `unreported`) in `value`, never an empty cell or `0`, and a group name that could be
read as a spreadsheet formula starts with `'`.

The admin role is read again in the one write transaction that reads the figures and records `adoption_report_exported`
with the `format` and the number of `days`, never a date, a figure or a group; the event is recorded only when the file
was made, and a refused request records none.

## Legal holds

A legal hold is a deny-only record that the server's own deletion must skip what it covers: a shared space, named by its
id and its generation (the number no space has twice, so a later space that gets the id back inherits nothing), or a range
of the workspace's audit log. It grants no access and shows nothing to anyone who couldn't see it before. The server's
sweeps skip what an in-force hold covers ([data retention](data-retention.md#legal-holds)): the audit log's sweep, the
deleted-record sweeps of apps and the record store with their counts, the record history cap and the orphan sweep of
apps' photo files. While a hold is in force, the audit sweep also keeps the hold's own events (those whose target is the
hold), and withdrawing a publication of a held space ends the link at once but keeps its stored copy until the release
(see [`DELETE …/publications/{id}`](#delete-apiworkspacesworkspacespacesspacepublicationsid)). The server notifies
nobody whose content a hold covers; that is the operator's call. Erasing a record collection's field in a held space is refused with `409 legal_hold_in_force`, and
the knowledge base refuses what would destroy a held space's history or an unversioned file's bytes (see [Legal holds
and the knowledge base](#legal-holds-and-the-knowledge-base)), and so does [a request to delete a shared space](#deleting-a-shared-space). Every route is for the workspace's admins, with a
browser session (not an access token): `403 admin_only` for a member, `403 token_refused` for an access token, `404
workspace_not_found` for someone outside the workspace. Replies are never cached. Any admin of the workspace may place and
release, and an admin who loses the role can't. Private spaces and conversations can't be held.

A hold is a row, and a target is held while any row that covers it is in force: a second hold on the same space is a second
row, and releasing one leaves the other. A workspace keeps at most 200 in force (`409` `legal_hold_limit`). A released hold
stays as a ledger row with who released it and when, and nothing deletes it. When an account is purged, the admin of
the rows it placed or released becomes `null` (shown as a deleted user) and the rows stay.

### Legal holds and the knowledge base

In a shared space with a hold in force (its id and its generation, read again inside the write's own lock, so a hold
placed on an earlier space with the same id covers nothing), the server answers `409` `legal_hold_in_force` (with the
`path` in `params`), changing nothing, for:

- removing a file's old versions (`DELETE …/history/{path}`);
- a save, move or batch save that makes a versioned file unversioned, which rewrites history
  ([taking a file's old versions out of history](#taking-a-files-old-versions-out-of-history));
- deleting an unversioned file (`DELETE …/docs/{path}`, the agent's `delete_doc`, a delete in a batch save), and
  deleting a folder that holds one (`POST …/folder-deletion/{path}`).

Ordinary versioned edits, moves and deletes stay allowed (git keeps their history), and so do replacing an unversioned
file with another and restoring one: while the hold is in force the old bytes of a replaced or dropped unversioned file
are kept and are collected by the first write after the release. A rewrite already journaled before the hold was
placed finishes. If the holds can't be read, the refusal is a `500`, never a deletion. The account purge's replacement
of a person's name and address in a held space's commits is not refused by this check.

### `GET /api/workspaces/{workspace}/legal-holds`

The workspace's holds, newest first (by id), at most 1000 (the oldest are left out of a longer list). `?state=in_force` leaves out the released ones (any other value is
`400 bad_request`):

```json
{
  "holds": [
    {"id": 7, "kind": "space", "space_id": 12, "space_generation": 31, "from": null, "to": null,
     "label": "Case 12", "placed_at": "2026-12-20T09:00:00.000Z", "placed_by": {"id": 1, "name": "Ann"},
     "released_at": null, "released_by": null}
  ]
}
```

`kind` is `space` (`space_id` and `space_generation` set) or `audit_range` (`from`, and `to` when it has an end, set).
`placed_by` and `released_by` are `null` for a deleted account. The label is shown here only.

### `POST /api/workspaces/{workspace}/legal-holds`

Body: `{"kind": "space", "space_id": 12, "space_generation": 31, "label": "Case 12", "password": "…", "code": "…"}` or
`{"kind": "audit_range", "from": "2026-01-01T00:00:00.000Z", "to": "2026-07-01T00:00:00.000Z", "label": "…", "password": "…"}`.
The admin proves their password again (and the two-factor code when it is on), as for the other sensitive actions:
`400 current_password_required`, `403 wrong_password`; an account with no password gets `403 reauth_unavailable`.
`label` is optional, at most 80 characters on one line, with no control, line-separator or invisible formatting characters
(`400` `legal_hold_label`), and is kept in the row only. A range
starts, and optionally ends, at times in exactly this form, the end after the start (`400` `legal_hold_range`). The range is
half open: it covers events from `from` (included) up to `to` (excluded), and from `from` on when there is no `to`; an
event with no workspace is never held. `kind` or its fields wrong is `400` `legal_hold_kind`. A space that isn't a shared space of this
workspace is `404` `legal_hold_space_not_found`; one whose generation isn't the space's is `409` `legal_hold_space_changed`.
Answers `201` with the hold. Audited as `legal_hold_placed` in the same transaction, with the kind only
([audit log](audit.md)); a refused request records nothing.

### `POST /api/workspaces/{workspace}/legal-holds/{hold}/release-preview`

Body `{}`. What releasing the hold would let the next sweeps remove, counted now, and the receipt that a release with
those counts needs; nothing is written. Admins only, a browser session only (the password is asked on the release, not
here). Answers `200`:

```json
{"hold_id": 7, "receipt": {"counts": {"audit_events": 120, "deleted_records": 0, "history_rows": 0, "publication_copies": 0}, "receipt": "9f2c…"}}
```

The counts are what the hold keeps now and no other hold in force keeps, as the sweeps would take it under the retention
in force (a space's own shorter window counts for a space). Another hold's pending bound from an earlier release is not
subtracted, since it ends with the first sweep after it, so a release is never undercounted. A server with no
server key answers `503` `legal_hold_release_unavailable`:

- `audit_events`: for a hold on a range, events in the range older than the audit retention; for any hold, its own
  events (whose target is the hold) older than the server's audit retention, which the hold kept; each counted once,
  not covered by another hold in force.
- `deleted_records`, for a hold on a space: records of the space deleted before the deleted-record retention, apps' and
  the record store's, not covered by another hold in force.
- `history_rows`, for a hold on a space: record history rows beyond the cap (500 versions) that the next write of their
  record would remove. The orphan sweep of photo files reads the disk, not the database, and is not counted.
- `publication_copies`, for a hold on a space: the stored copies of the space's withdrawn publications that the hold
  kept and no other hold in force keeps. Unlike the others, they are removed by the release itself.

`404` `legal_hold_not_found` for a hold that isn't this workspace's, `409` `legal_hold_released` for one released
already. The receipt is a keyed MAC of a purpose of its own (no other receipt works here, and this one works nowhere
else) over the admin, the workspace, the hold with its placement time and generation, and the counts, so it is the
caller's, for this hold, as it was counted. The counts come back with it because the release sends them again.

### `POST /api/workspaces/{workspace}/legal-holds/{hold}/release`

Body: `{"receipt": {"counts": {…}, "receipt": "…"}, "shown": {…}, "password": "…", "code": "…"}`, as above; `receipt` is
the `receipt` of the preview, and is needed only when the release would let something be removed. `shown` is the counts
the caller showed the admin, every one of the four: a client sends it only when it displayed them, so a client that
couldn't show a count (such as `publication_copies`, which a dialog loaded before that count existed doesn't show)
can't confirm what it would remove. Marks the hold released by the
caller and answers `200` with the hold; `404` `legal_hold_not_found` for a hold that isn't this workspace's, `409`
`legal_hold_released` for one released already. When any count is above zero, the server counts again in the
release's own transaction and refuses with `409` `legal_hold_release_confirmation_required` (the current counts in
`params`, nothing changed) unless the receipt holds for this admin and hold, `shown` is equal to its counts, and no
count is above the one it carries; a count that has shrunk is accepted.

The first sweep after a release is bounded like the first sweep after a shorter retention: the release writes a row
(`legal_hold_releases`) with the moment of the release and the time before which what the hold covered may go, the
release's moment minus the window that applied then. Until a sweep of its kind (the audit log's, or the deleted-record
sweep) has run to its end, what the hold covered and is newer than that stays held, so the first sweep removes at most
what the receipt counted. The next sweep takes the rest by the window alone. A sweep that stops before its end, as at a
restart, resumes with the same bound. When the retention is off, no sweep removes anything by age and no bound is
written. Apart from the sweeps, and whatever the retention, the release of the last hold in force on a space deletes, in
its own transaction, the copies of the space's withdrawn publications that the holds kept, which are what
`publication_copies` counted.

Audited as `legal_hold_released` in the same transaction, with the kind and the four counts and never the label
([audit log](audit.md)); a refused release records nothing.

## Space retention

A shared space may keep its deleted records for fewer days than the server does, and never for more: the server's
`app_deleted_retention` is the ceiling, and keeping longer is what a [legal hold](#legal-holds) is for. The deleted-record
cleanup of apps and the record store applies the shorter of the two for each space. Every route is for the workspace's admins, with a
browser session (not an access token): `403 admin_only` for a member, `403 token_refused` for an access token, `404
workspace_not_found` for someone outside the workspace, and `404 space_not_found` for a space that isn't a shared space of
this workspace (a private space has no window). Replies are never cached. The window is named by the space and its
generation, so a later space that gets the id back has none.

### `GET /api/workspaces/{workspace}/spaces/{space}/retention`

```json
{"space_id": 12, "space_generation": 31, "keep_days": 30, "server_keep_days": 90, "effective_keep_days": 30,
 "version": 1, "updated_at": "2026-12-20T09:00:00.000Z", "updated_by": {"id": 1, "name": "Ann"}}
```

`keep_days` is the space's own window, `null` when it follows the server. `server_keep_days` is the server's value now,
`null` when it keeps for ever (`off`). `effective_keep_days` is the shorter of the two, `null` when neither is finite;
a window longer than a server value that was lowered later is left in place and not used. `version` is `0` while
the space has never had a window; `updated_at` and `updated_by` are `null` then, and `updated_by` is `null` for a deleted
account and for a window the server's shortening cleared (a change of the system, which names no person: the operator
may belong to another workspace).

### `POST /api/workspaces/{workspace}/spaces/{space}/retention/preview`

Body `{"space_generation": 31, "keep_days": 30}`. Writes nothing. Answers
`{"keep_days": 30, "receipt": {"count": 12, "receipt": "…"}}`: `count` is how many deleted records of the space, of its
apps and of its record collections, are older than that window now, which the next cleanup would remove. The count
includes every deleted record of the space, also those of collections scoped `own` and of apps whose records the admin
can't read, and when the admin isn't a member of the space: it is a number only, never a record, a name or a person. The
`receipt` is bound to the admin, the space and its generation, the window's version, the space's effective value before,
the days and the count, with a purpose of its own, so no server setting's receipt is accepted here, and a receipt can't
be used again after the window was changed, cleared and set again.

### `PUT /api/workspaces/{workspace}/spaces/{space}/retention`

Body `{"space_generation": 31, "keep_days": 30, "version": 0, "receipt": {"count": 12, "receipt": "…"}, "password": "…", "code": "…"}`.
`keep_days` is required: a whole number of days, or `null` to clear the window so the space follows the server; a body
without the key is `400 invalid_json`, so a request that forgot it can't clear a window. The admin proves their password again (and the
two-factor code when it is on): `400 current_password_required`, `403 wrong_password`; an account with no password gets
`403 reauth_unavailable`. `version` is the one read last (`0` for a space with no window): another one is `409`
`space_retention_changed` with `params.version`, and a clear keeps counting, so a page that was open before a clear can't
match a later change. `keep_days` is a whole number from 1 to 36500 (`400` `space_retention_keep`) and shorter than the
server's value, unless the server keeps for ever (`400` `space_retention_not_shorter`; equal is refused too).
A generation that isn't the space's is `409` `space_retention_space_changed`.

A change that makes the space's effective value shorter needs the `receipt` of a preview for exactly these days:
without one, with one for other days, another admin or another space, or when the count has grown since the preview, it
is `409` `space_retention_confirmation_required` with `params.count` and nothing is saved. A longer window (still shorter
than the server's) and a clear need none. Setting the days the space already has, or clearing a clear, changes nothing
and records nothing. Answers `200` with the reply of the `GET`. A change is audited as `space_retention_changed` in the
same transaction, with the days or `cleared` ([audit log](audit.md)); a refused request records nothing.

What the window does: the cleanup of deleted records (the apps' and the record store's, in one pass) removes a record of
the space once it was deleted longer than the shorter of the space's window and the server's, and the operator's
receipt for a shorter server value counts each space's own effective value. Only a window shorter than the server's
applies: one that is not (the server was lowered to it or below) is ignored. The first cleanup after a window is set or
changed cuts off at the moment the change was saved, minus the days, so records that age past the cutoff afterwards
are not part of what the admin confirmed; that cleanup is over when a pass ran to its end (`space_retention_passes`),
a restart before then resumes with the same bound, and a space under a [legal hold](#legal-holds) removes nothing and
keeps its first cleanup for after the release, which counts and bounds what the space's own cutoff lets go, not the server's. A window belongs to the space at its generation, so a space that later
gets the same id inherits nothing. When the operator saves a shorter server value that a space's window equals or
exceeds, that window is cleared in the same transaction (version up by one, an audit event `space_retention_changed`
in the space's workspace with `cleared` and `server_shortened`, the operator as actor, and `updated_by` empty), so a later raise of the server's
value does not bring it back without a new preview. Raising the server's value, or a refused change, clears nothing.

The web app's screen for these routes is Settings → Shared spaces → Manage → Deleted records (`web/src/settings/SpaceRetention.tsx`): it reads the window, previews a shorter one and sends the receipt with the version and the admin's password, and after a `409` it reads the window or the count again before anything is saved.

## Audit retention

A workspace may keep its audit events for fewer days than the server does, and never for more: the server's
`audit_retention` is the ceiling (with the server's `off` any finite value is shorter), and keeping longer is what a
[legal hold](#legal-holds) on an audit range is for. The audit sweep applies the shorter of the two for each workspace.
Every route is for the workspace's admins, with a browser session (not an access token): `403 admin_only` for a member,
`403 token_refused` for an access token, `404 workspace_not_found` for someone outside the workspace. Replies are never
cached. Events with no workspace follow the server's value. The setup workspace's log, where the operator's events live,
has its window like any other workspace: its admins are the operators, who can already lower the server's value.

### `GET /api/workspaces/{workspace}/audit-retention`

```json
{"keep_days": 30, "server_keep_days": 365, "effective_keep_days": 30,
 "version": 1, "updated_at": "2026-12-20T09:00:00.000Z", "updated_by": {"id": 1, "name": "Ann"}}
```

`keep_days` is the workspace's own window, `null` when it follows the server. `server_keep_days` is the server's value
now, `null` when it keeps for ever (`off`). `effective_keep_days` is the shorter of the two, `null` when neither is
finite; a window longer than a server value that was lowered later is left in place and not used. `version` is `0` while
the workspace has never had a window; `updated_at` and `updated_by` are `null` then, and `updated_by` is `null` for a
deleted account and for a window the server's shortening cleared (a change of the system, which names no person).

### `POST /api/workspaces/{workspace}/audit-retention/preview`

Body `{"keep_days": 30}`. Writes nothing. Answers `{"keep_days": 30, "receipt": {"count": 1200, "receipt": "…"}}`:
`count` is how many of the workspace's audit events (leaving out the events that follow the server's value only, below)
are older than that window now and not covered by an in-force [legal hold](#legal-holds), which the next sweep would
remove. A hold released in a pass that hasn't ended counts as no longer in force, since the end of that pass frees what
it still bounds. It is a number only, never an event. The `receipt` is
bound to the admin, the workspace, the window's version, the workspace's effective value before, the days and the
count, with a purpose of its own, so no server setting's receipt and no space window's receipt is accepted here, and a
receipt can't be used again after the window was changed, cleared and set again.

### `PUT /api/workspaces/{workspace}/audit-retention`

Body `{"keep_days": 30, "version": 0, "receipt": {"count": 1200, "receipt": "…"}, "password": "…", "code": "…"}`.
`keep_days` is required: a whole number of days, or `null` to clear the window so the workspace follows the server; a
body without the key is `400 invalid_json`. The admin proves their password again (and the two-factor code when it is
on): `400 current_password_required`, `403 wrong_password`; an account with no password gets `403 reauth_unavailable`.
`version` is the one read last (`0` for a workspace with no window): another one is `409` `audit_retention_changed` with
`params.version`. `keep_days` is a whole number from 30 to 36500 (`400` `audit_retention_keep`; fewer than 30 days is `400` `audit_retention_floor`, so the change of a window and the legal holds stay on record long enough to be noticed) and shorter than the
server's value, unless the server keeps for ever (`400` `audit_retention_not_shorter`; equal is refused too).

A change that makes the workspace's effective value shorter needs the `receipt` of a preview for exactly these days:
without one, with one for other days, another admin or another version, or when the count, taken again in the saving
transaction, has grown since the preview, it is `409` `audit_retention_confirmation_required` with `params.count` and
nothing is saved. A longer window (still shorter than the server's) and a clear need none. Setting the days the
workspace already has, or clearing a clear, changes nothing and records nothing. Answers `200` with the reply of the
`GET`. A change is audited as `audit_retention_changed` in the same transaction, with the days or `cleared`
([audit log](audit.md)); a refused request records nothing.

What the window does: the audit sweep removes an event of the workspace once it is older than the shorter of the
workspace's window and the server's, except `audit_retention_changed` and every `legal_hold_*` event, which follow the
server's value only (and are never removed by age while it is `off`), unless an in-force audit-range hold covers it or a released hold still bounds it.
The operator's receipt for a shorter server value counts each workspace's own effective value. The first sweep after a
window is set or changed cuts off at the moment the change was saved, minus the days, so events that age past the cutoff
afterwards are not part of what the admin confirmed; that sweep is over when a pass ran to its end
(`workspace_audit_retention_passes`), and a restart before then resumes with the same bound. A released audit-range
hold's first sweep is bounded by the workspace's effective cutoff, not only the server's. When the operator saves a
shorter server value that a workspace's window equals or exceeds, that window is cleared in the same transaction
(version up by one, an audit event `audit_retention_changed` in the workspace with `cleared` and `server_shortened`, the
operator as actor, and `updated_by` empty), so a later raise of the server's value does not bring it back without a new
preview. Raising the server's value, or a refused change, clears nothing.

## Deleting a shared space

A workspace admin can ask to delete a shared space. A request archives the space and records the date from which a purge
may start; after that date, and only once every condition under [the purge](#the-purge-of-a-deleted-shared-space) holds,
a scheduled job removes the space and everything of it. The space is archived the moment the request is accepted, with the effect of an admin's
archive (`PATCH …/spaces/{space}` with `archived: true`) but not its `space_updated` audit event, which the request's and
the cancel's own events replace: the space turns read-only for everyone, including agents, its members
and files stay readable, and its reminders and schedules stop. Who may ask is who may archive a shared space: a
workspace admin, not a space's own manager. All routes are for the workspace's admins with a browser session (not an
access token): `403 admin_only` for a member, `403 token_refused` for an access token, `404 workspace_not_found` for
someone outside the workspace, and `404 space_not_found` for a space that isn't a shared space of the workspace (a private
space can never be deleted this way). Replies are never cached.

While a deletion is requested or its purge is running, `PATCH …/spaces/{space}` with `archived: false` is refused with
`409 space_deletion_locked`: the space is restored only by cancelling the request.

A reply is the request:

```json
{"id": 4, "space_id": 12, "space_generation": 31, "state": "requested", "was_archived": false,
 "requested_at": "2026-12-20T09:00:00.000Z", "requested_by": {"id": 1, "name": "Ann"},
 "purge_after": "2027-01-19T09:00:00.000Z", "cancelled_at": null, "cancelled_by": null,
 "purge_blocked": null, "purge_checked_at": null}
```

`state` is `requested`, `cancelled`, `purging` (the purge has claimed the request, which can no longer be cancelled) or,
after the purge, `purged`. A request goes from `requested` to `cancelled`, or from `requested` to `purging` and then
`purged`, and the schema refuses the move to `purging` before `purge_after`. `was_archived` says whether the space was already
archived when the request came. `purge_after` is the request time plus the grace period, 30 days unless the operator sets
`-space-deletion-days` (`TASKTO_SPACE_DELETION_DAYS`, `space_deletion_days`, 1 to 365; [install.md](install.md#deleting-a-shared-space));
the date is kept in the row, so changing the setting later moves no pending request. `requested_by` and `cancelled_by` are
`null` for a deleted account. `purge_blocked` and `purge_checked_at` are what the purge job found at its last pass; see
[the purge](#the-purge-of-a-deleted-shared-space).

### `GET /api/workspaces/{workspace}/spaces/{space}/deletion`

The latest request for this space at its current generation, whatever its state; `404 space_deletion_not_found` when there
is none.

### `POST /api/workspaces/{workspace}/spaces/{space}/deletion`

Body: `{"name": "Team", "generation": 31, "password": "…", "code": "…"}`. The admin proves their password again (and the
two-factor code when it is on), as for a legal hold: `400 current_password_required`, `403 wrong_password`, `403
reauth_unavailable` for an account with no password. `name` is the space's current name, typed exactly (`400
space_deletion_name`), and `generation` is the space's generation, the number no space has twice, so that a later space that
gets the id back is never the one that was meant (`409 space_deletion_generation`). A request is refused with `409
space_deletion_pending` while one is pending for the space, and with `409 space_deletion_held` while a [legal
hold](#legal-holds) in force covers the space. Answers `201` with the request. The space is archived and the request,
the archive and the audit event `space_deletion_requested` are one transaction; a refused request changes nothing and
records nothing.

### `DELETE /api/workspaces/{workspace}/spaces/{space}/deletion`

Body: `{"password": "…", "code": "…"}`, as above. Cancels the pending request and answers `200` with it, `state`
`cancelled`. A space that was not archived before the request is unarchived (its reminders and schedules resume); one
that was archived stays archived. `404 space_deletion_not_found` when no request is pending, and `409
space_deletion_purging` once the purge has started. Any admin of the workspace may cancel, not only the one who asked,
and the cancel records who did (`cancelled_by`, and the actor of the audit event `space_deletion_cancelled`). A legal hold
placed during the grace period doesn't cancel the request, and a legal hold doesn't stop a cancel.

The errors of these routes: `space_deletion_not_found` (`404`, no request is pending, or none exists for a read),
`space_deletion_pending` (`409`), `space_deletion_name` (`400`), `space_deletion_generation` (`409`),
`space_deletion_held` (`409`), `space_deletion_locked` (`409`, an unarchive of a space with a pending request) and
`space_deletion_purging` (`409`, a cancel after the purge started).

### The purge of a deleted shared space

The scheduler kind `space.purge` (a server job, one per request, armed for the requester or, when they are gone, another
admin of the workspace, and kept when its owner leaves the workspace) first runs at `purge_after` and then every 15 minutes
until the request ends. It starts the purge only when all of these hold at that moment, and `purge_blocked` says which one
doesn't, as one of a closed list, with `purge_checked_at` the time of the pass (both `null` before the first pass and once
the space is purged):

| `purge_blocked` | Meaning |
|---|---|
| `legal_hold` | a [legal hold](#legal-holds) in force covers the space (this id and generation) |
| `no_backup_schedule` | the server has no [backup schedule](install.md#backups) status, so no backup is known |
| `backup_pending` | no scheduled backup has both started after the request and succeeded: the last success began before the request, or none has succeeded yet. On a nightly schedule also while a newer attempt is running or has failed; a schedule with an interval says when its last success began, so a newer attempt doesn't matter |
| `backup_unreadable` | the backup schedule's status file can't be read |
| `files_not_removed` | the purge has started and the space's files, or the working folders that conversations hold of them, could not be removed; the purge is tried again |

The hold is read in the transaction that moves the request to `purging`, and again in the transaction of every batch, before
the files are set aside and in the transaction that deletes the space. A hold placed during the grace period keeps the purge
from starting; a hold placed while it runs stops it before the next batch and leaves the request in `purging`, which
resumes by itself once the hold is released (a purging request can't be cancelled). The purge removes, in batches, the space's
uploads of apps, search index rows, record collections' records and history, cards, whiteboard edits, document comments,
publication snapshots, the images of whiteboards, and the apps' operation keys and message receipts, then the working folders that conversations hold
of the space's files (on the worker or the paired computer, through the same release a conversation's cleanup uses, retried
until it succeeds; a computer that is gone is already released), then the space's directory (git, LFS and uploads), and
last, in one transaction, the space itself, which removes every other row of it by cascade (members, boards, apps,
collections, skills, pins, publications, whiteboards, the space's Home defaults, its integration allowances and the rest),
with the copies of those working folders and the agents that conversations captured from the space's agents, writes the
audit event `space_deleted` and sets the request to `purged`.

The directory is not deleted in one step. Right after the hold check the purge renames it aside, under the space's write
lock, so nothing reads or writes it; the transaction that deletes the space reads the hold once more, and a hold found there
renames the directory back and leaves the request in `purging`. Only after that transaction commits is the renamed
directory removed, and only then is the request set to `purged`: a failure leaves it `purging` with `files_not_removed`, and
the next pass, also after a crash, removes the renamed directory first and finishes. Each pass is idempotent, so a crash
resumes where it stopped. The request itself stays as a ledger row.

## Deleting a workspace

The server's operator can ask to delete a whole workspace. A request **suspends** the workspace and records the date from
which a purge may start; [the purge](#the-purge-of-a-deleted-workspace) deletes it after that. All routes are for the server's operator (an admin of the
setup workspace, as for the other server admin routes) with a browser session, not an access token, and the operator needs
no membership in the workspace named in the path: they may request, read and cancel the deletion of any workspace on the
server except the setup workspace. `403 operator_only` for anyone else, including an admin of that workspace and an
organization admin (the role grants nothing here), `403 token_refused` for an access token, `404 workspace_not_found` for a
workspace that doesn't exist. The workspace the server was set up with is refused with `409 workspace_deletion_setup`.
Replies are never cached. These routes keep working while the workspace is suspended, since cancelling is how it comes back.

While a request is `requested` or `purging` the workspace is suspended, whatever the route or the credential:

- every route of the workspace answers `403 workspace_suspended` to its members and admins (except the routes of this
  section, which the operator uses, and of [legal holds](#legal-holds), so an admin can still place a hold, which stops
  the purge), and a notification of the workspace, read by its link (`GET /api/me/notifications/{notification}`), answers
  the same;
- nobody joins it: accepting an invite answers `403 workspace_suspended` (the invite stays pending) and a person signing in
  with single sign-on is not added to it by an invite;
- the workspace's access tokens, including assistant and audit tokens and the MCP endpoint, are invalid (`401
  token_invalid`) and work again after a cancel;
- its spaces are unreadable (`404 space_not_found`) and its live streams end at once;
- its agents are refused (conversations can't start, a turn already running finds its tools refused, its conversations
  can't be read and an open conversation stream ends at once, and tools find no space), and its routines, reminders,
  scheduled app actions, the apps' effects and other scheduled jobs of people are held: they wait, with no failure and no
  lost run, and run again when the request is cancelled;
- its notifications are not rendered, pushed or mailed: a push or an instant mail of the workspace is dropped (both are
  only a nudge that expires after an hour or a day, and the inbox keeps the notification), and a summary mail waits;
- members' accounts, their sessions and their other workspaces are untouched, and `GET /api/me` still lists the workspace.

A reply is the request:

```json
{"id": 2, "workspace_id": 7, "workspace_created_at": "2026-11-02T08:15:30.123Z", "state": "requested",
 "requested_at": "2026-12-20T09:00:00.000Z", "requested_by": {"id": 1, "name": "Ann"},
 "purge_after": "2027-01-19T09:00:00.000Z", "cancelled_at": null, "cancelled_by": null,
 "purge_blocked": null, "purge_checked_at": null}
```

`purge_blocked` and `purge_checked_at` say what the purge waits for ([below](#the-purge-of-a-deleted-workspace)).

`state` is `requested`, `cancelled`, `purging` or `purged`, with the same moves as [a shared space's](#deleting-a-shared-space),
and the schema refuses the move to `purging` before `purge_after`. `purge_after` is the request time plus the grace period,
the same operator setting as a shared space's (`-space-deletion-days`; [install.md](install.md#deleting-a-workspace)); the date
is kept in the row. The ledger names the workspace by its id and creation time, the number and time no workspace has twice, and
is not a foreign key: it outlives the workspace.

### `GET /api/workspaces/{workspace}/deletion`

The latest request for this workspace, whatever its state; `404 workspace_deletion_not_found` when there is none.

### `POST /api/workspaces/{workspace}/deletion`

Body: `{"name": "Team", "created_at": "2026-11-02T08:15:30.123Z", "password": "…", "code": "…"}`. The operator proves their
password again (and the two-factor code when it is on): `400 current_password_required`, `403 wrong_password`, `403
reauth_unavailable`. `name` is the workspace's current name, typed exactly (`400 workspace_deletion_name`) and `created_at` is
the workspace's creation time, so that a later workspace that gets the id back is never the one that was meant (`409
workspace_deletion_identity`). A request is refused with `409 workspace_deletion_pending` while one is pending, and with `409
workspace_deletion_held` while any [legal hold](#legal-holds) is in force in the workspace. Answers `201` with the request.
The request, the suspension and the audit event `workspace_deletion_requested`, recorded in the setup workspace's log, are one
transaction; a refused request changes nothing and records nothing.

### `DELETE /api/workspaces/{workspace}/deletion`

Body: `{"password": "…", "code": "…"}`, as above. Cancels the pending request, ends the suspension and answers `200` with it,
`state` `cancelled`. `404 workspace_deletion_not_found` when no request is pending and `409 workspace_deletion_purging` once the
purge has started. Any operator may cancel, not only the one who asked and even after they have left the workspace, and
the cancel records who did. A legal hold doesn't stop a cancel.

The errors of these routes: `workspace_suspended` (`403`), `workspace_deletion_not_found` (`404`), `workspace_deletion_pending`
(`409`), `workspace_deletion_name` (`400`), `workspace_deletion_identity` (`409`), `workspace_deletion_held` (`409`),
`workspace_deletion_setup` (`409`) and `workspace_deletion_purging` (`409`).

### The purge of a deleted workspace

After the grace period a scheduled server job (`workspace.purge`, armed for an operator of the setup workspace and kept when
that operator leaves any workspace; a job with no operator to arm it for waits and logs it once) deletes the workspace. It
checks the same gates as [a shared space's purge](#the-purge-of-a-deleted-shared-space), for the whole workspace:

- **Not before `purge_after`.** An earlier pass changes nothing (the schema refuses the move to `purging` too).
- **Only after a backup.** The request moves to `purging` only when the [backup schedule](install.md#backups)'s status says a
  backup **started after `requested_at` and finished successfully**. With no schedule, an unreadable status, or no such backup,
  `purge_blocked` is `no_backup_schedule`, `backup_unreadable` or `backup_pending`. This claim is the point of no return: from
  then on a cancel answers `409 workspace_deletion_purging`.
- **Never under a legal hold.** Any hold in force in the workspace (a space's or an audit range) keeps the purge from starting
  and, checked again in every batch's own transaction, stops a running purge before its next batch (`purge_blocked`:
  `legal_hold`). The request stays `purging` until the hold is released, then the purge resumes by itself. Holds of other
  workspaces are ignored.
- **Never the setup workspace.** A ledger row that names it, however it got there, is refused at the claim and in every batch
  (`purge_blocked`: `setup_workspace`) and removes nothing.

`purge_blocked` is one of `legal_hold`, `no_backup_schedule`, `backup_pending`, `backup_unreadable`, `files_not_removed`,
`cleanups_pending`, `setup_workspace`, `purge_failed`, or `null` while nothing holds the purge back, and `purge_checked_at` is
the time of the last pass. Both are only read: they are set by the job, never by a route. `purge_failed` means a pass failed
for a reason none of the others names (the server's log has it); the job keeps trying, and the value goes when a pass goes on.
Server admin → Workspaces shows the reason in plain words, translated, with the time of the last pass, beside the workspace's
status (and the same two values are in the [workspace directory](#get-apiworkspacesworkspaceworkspace-directory)).

The purge removes every shared and private space of the workspace through the shared-space purge (batches of rows, the
conversations' working folders on a CLI worker, the space's git, LFS and upload files, set aside before the rows go and
dropped after). It then removes the workspace's own large tables in batches, each batch checking the request, the
workspace's identity, the setup workspace and the legal holds again in its own transaction: the conversations, the
notifications and their email and push deliveries, the usage counters, the agent activity counters, the routines' runs and
agent calls, the SCIM users, the access tokens, the usage budgets and their reservations and alerts, the integrations' events
and messages and the audit events. What is left to the final delete's cascade is only what is the size of a configuration
(memberships, invitations, policies, integrations and their secrets, the SCIM groups, prices and the like). Each
conversation's agent runtime copy is recorded for removal in the batch that deletes the conversation, and removed after the
batches by the same retried steps as [an account's purge](#deleting-an-account); an agent runtime that is down delays that
step and not the purge. The CLI's own session files in the members' CLI homes are not removed, as when a conversation is
deleted. Two things outside the database keep the workspace (`purge_blocked`: `cleanups_pending`) until they are done: a
turn of the workspace on a member's paired computer that has not been confirmed stopped, and a child turn that was running
when its conversation was deleted and whose abort has not been sent. A computer that never comes back therefore holds the
purge, and there is no operator action that releases it: its owner removes it (`DELETE /api/me/nodes/{node}`, Settings → Computers: [unpairing](paired-computers.md)), which stops the
purge waiting for that computer's turns (the CLI process on the computer, if it is still running, is not stopped by the
server; the computer's credential is revoked). The workspace's directory goes next, and then, in
one transaction, the purge records the audit event `workspace_purged`, queues the agent's providers file to be written
again without the workspace's provider accounts, moves the request to `purged` (with `purged_at`) and deletes the workspace
row (only if no space of the workspace is left: one made by a request that was in flight when the deletion was requested is
purged by the next pass first), whose cascade removes the rest of what the workspace owned: members' memberships (not their accounts), invitations,
policies, integrations and their sealed secrets, budgets, prices, usage, SCIM and directory settings, the legal holds'
ledger, the workspace's own audit retention window and what is left of the workspace's own audit events. The ledger row stays, `purged`. A crash or a failure in any
step resumes: each batch is idempotent and the job tries again. Members' accounts, their sessions, other workspaces and
the setup workspace's audit log (which holds the event) are untouched.

While the workspace is suspended (requested or purging) the writers that act without a person in a request stop or are
refused, so nothing new starts to grow in it: SCIM answers `403 workspace_suspended` in the SCIM error shape (after the
token is checked), a directory pull stops at its next check, the organization's admins' membership writes and every other
way of adding a member are refused, and an app's scheduled actions are neither planned nor cancelled. A payment provider's
webhook or poll for an integration of the workspace is still applied, because the cascade removes what it writes and a
payment that arrives during a request that is then cancelled belongs in the records.

## Upload secret scanning

What a workspace does with a secret found in what is saved to its spaces ([secret-scanning.md](secret-scanning.md)
lists the kinds and what is not scanned). Both routes are for the workspace's admins, with a browser session (not
an access token): `403 admin_only` for a member, `403 token_refused` for an access token,
`404 workspace_not_found` for someone outside the workspace. Replies are never cached.

### `GET /api/workspaces/{workspace}/upload-scan`

`{"mode": "off", "kinds": ["private_key", "aws_access_key", …]}`: `mode` is `off` (the default), `warn` or
`block`; `kinds` is the closed list of kinds the scan looks for.

### `PUT /api/workspaces/{workspace}/upload-scan`

Body `{"mode": "warn"}`; `400 upload_scan_invalid` for anything but `off`, `warn` or `block`. Answers `200` with the
reply of the `GET`. A change is audited as `upload_scan_changed` in the same transaction, with the old and the new
mode ([audit log](audit.md)); saving the mode already set, or a refused request, records nothing.

## Agent policy

A workspace's agent policy: what its admins deny its agents ([agent-policy.md](agent-policy.md#the-workspace-policy)
says what each field limits and how `Admit` reads it). It only narrows, and a workspace with no policy has no limit.
Both routes are for the workspace's admins, with a browser session (not an access token): `403 admin_only` for a
member, `403 token_refused` for an access token, `404 workspace_not_found` for someone outside the workspace.
Replies are never cached. Its tool classes, its `allow_all` limit and its model rules are
enforced ([agent-policy.md](agent-policy.md#what-is-enforced)): a tool of a denied class is
answered `403` `agent_tool_denied`, a conversation's `allow_all` under a `never` ceiling
`403` `agent_allow_all_denied`, and a model the policy refuses `403` `agent_policy_model_denied`
with the `reason` (`model_not_allowed`, `personal_provider_denied` or `personal_cli_denied`) as a
parameter, on choosing a model, on every message sent to a conversation, and wherever a routine,
an app, a child conversation or an assistant starts a turn
([agent-policy.md](agent-policy.md#where-the-model-rules-are-enforced)). A policy that can't be
read refuses. The denied spaces are enforced in the tools that take one space
(`403` `agent_space_denied`, see below), in an app's `run_agent` turns, in the skills the agent is given, in a CLI turn's working folder and in the lists and searches across spaces, which leave a denied space out with no error, and not yet elsewhere.
A [directory group](#agent-policy-groups) can hold a model list of its own, which only narrows the
workspace's.

### `GET /api/workspaces/{workspace}/agent-policy`

```json
{
  "version": 3,
  "denied_classes": ["destructive", "computer"],
  "approval_classes": ["write"],
  "allowed_models": ["team/fast"],
  "deny_personal_providers": true,
  "deny_personal_cli_logins": false,
  "allow_all": "never",
  "denied_spaces": [{"id": 12, "generation": 40}],
  "updated_at": "2026-12-18T10:00:00.000Z"
}
```

`approval_classes` are the tool classes whose calls need the conversation owner's approval (`write`, `destructive`,
`external`, `browser` or `computer`, never `read`); a class that is also in `denied_classes` is denied. The built-in
agent's chat and a CLI turn on the server's own worker ask the conversation's owner (`agent_tool_approval`, below), and a
paired computer's tools ask through the node approvals (`node_tool_approval_required`), neither skipped by the
conversation's `allow_all`; every other surface refuses such a call with `agent_approval_unavailable`.

The web app edits it in Workspace admin → Agent policy ([agent-policy.md](agent-policy.md#in-the-web-app)): one toggle for each
approvable class, saved with the policy's `version` like the rest, and a save someone else got to first is
`409 agent_policy_changed` with the current policy.

A workspace with no policy answers `version` 0, empty lists, both switches off, `allow_all` `owner_may` and a null
`updated_at`. `denied_spaces` lists the spaces that still exist with the generation they had when they were denied.
The whole policy is read in one statement, so the `version` and every list are always of the same saved policy,
never a mix of two.

### `GET /api/workspaces/{workspace}/agent-policy/spaces`

```json
{"spaces": [{"id": 12, "name": "Team", "generation": 40}]}
```

The shared spaces of the workspace an admin may deny, each with the `generation` that a `denied_spaces` entry of the
`PUT` carries. Private spaces are never listed.

### `PUT /api/workspaces/{workspace}/agent-policy`

Replaces the whole policy. Every field of the reply above except `updated_at` is required (a missing one is
`400 agent_policy_invalid`, so a client that forgot a field never widens the policy), and so is the `version` the
client read: `0` when there was no policy. The lists are sorted and made unique. The answer is the saved policy.

- A `version` that is not the current one is `409` `agent_policy_changed` with the current policy as `current`, and
  nothing is changed.
- A body that is the policy already there changes nothing: no new version, no event, and the same policy comes back
  (also for the default policy of a workspace that has none, which creates no row).
- Otherwise the version goes up by one and the change is [audited](audit.md) (`agent_policy_changed`) in the same
  transaction, which reads the caller's admin role again, so an admin demoted after the request began changes
  nothing: `403 admin_only`.
- `400` `agent_policy_invalid` has the `reason` as a parameter: `missing_field`, `version`, `unknown_class`, `approval_class` (a class
  in `approval_classes` that isn't `write`, `destructive`, `external`, `browser` or `computer`), `model`
  (empty, not UTF-8, over 256 UTF-16 code units or with control characters: the rule of a provider account's model
  ids, `providers.ValidModelID`, which `Admit` applies too), `too_many_models` (over 200), `allow_all` (not
  `owner_may` or `never`), `too_many_spaces` (over 200), `space` (not a shared space of this workspace, which also
  covers private spaces, spaces of other workspaces, a generation that isn't positive and one ID listed with two
  generations) or `space_changed` (the space has that ID but not that generation: it was removed and another got the
  ID, so a page opened before can't deny the new space). Unknown fields are `400 invalid_json`. A body may be up to
  512 KiB, which holds the longest valid policy even when every character of every model is written as a `\uXXXX`
  escape; the longest valid list of models is stored as 307801 characters, which migration 0311's check allows, so a
  valid request never fails with a server error.

A `denied_spaces` entry is `{"id", "generation"}`, as the `GET` and the spaces list above give it. The generation is
checked again in the write's transaction.

### Agent policy groups

A directory group's own model list ([agent-policy.md](agent-policy.md#group-model-lists)). It can only narrow the
workspace's `allowed_models`: a group with no list says nothing. The routes are for the workspace's admins in a browser
session (`403 admin_only`, `403 token_refused`, `404 workspace_not_found`), and replies are never cached.

- `GET /api/workspaces/{workspace}/agent-policy/groups`:
  `{"groups": [{"id", "name", "members", "models", "updated_at"}]}`, the workspace's groups by name, each with its
  number of people, its list (`[]` when it has none) and when the list was saved (`null` when it has none).
- `PUT …/agent-policy/groups/{group}` with `{"models": ["provider/model", …]}` (required): saves the list, sorted and
  made unique, and answers the group as above. An empty list is the same as `DELETE`. A name that the workspace list
  doesn't allow is accepted, and has no effect while it isn't allowed.
- `DELETE …/agent-policy/groups/{group}` removes the list and answers the group.

A group of another workspace, or none, is `404 scim_group_not_found`. `400 agent_policy_invalid` has the `reason`
`missing_field`, `model` or `too_many_models`, the rules of the workspace list. A change that leaves the list as it was
records nothing; any other is audited as `agent_policy_group_changed` in the same transaction, which reads the caller's
admin role again, with the group as the target and only the number of names and whether the list was cleared.

### Refusals by the policy

What the policy refuses when an agent acts is answered with these codes, each translated by the web app
([agent-policy.md](agent-policy.md#what-is-enforced) says where each is checked):

- `403` `agent_tool_denied`, with the `class` as a parameter: a tool call whose class the policy denies, through the agent's
  tools, an access token's `/mcp`, a CLI turn's tools, a paired computer's tools or an assistant's token. The call runs
  nothing. A policy that can't be read is `500` and runs nothing.
- `403` `agent_approval_unavailable`, with the `class` as a parameter: a tool call whose class is in the policy's
  `approval_classes`, made through a surface that can't ask the owner for approval: `/mcp` with an access token or an
  assistant's, a delegated child's `write_doc`, a routine's or an app's conversation (a CLI turn in one included), a child conversation a person adopted, and any call the server can't tell is its owner's own interactive chat. The call runs nothing and writes
  nothing, and nothing waits. `ask_question`, `request_secret` and the `read` class are never refused with it. The built-in
  agent's chat refuses with it too a call whose arguments can't be shown whole to the owner (more than 16 keys, or a
  path or id cut), since such a call can't be asked about.
- `409` `agent_tool_approval`, with the `class` and the question's `id` as parameters: the call is of a class in the
  policy's `approval_classes`, made by the built-in agent in its owner's own chat or by a CLI turn on the server's own worker
  (`/cli-mcp`, the call's result is an error naming this code), and the owner has not approved it. The
  server made (or found) the one question for exactly this call (the arguments are compared as JSON, so key order and
  spacing don't matter, with the generation of every space they name) and ran nothing. The owner's Allow lets the next
  identical call run exactly once: the retry carries no id, and the server finds and claims the row. An answer lives 20
  minutes. `agent_activity` counts the question as `asked`, an Allow that runs as `allowed`, and a question that ran out
  as `expired`. The conversation's `allow_all` does not skip it, and an approval never grants what the policy denies: the
  class and the space rules are checked first, at every call (the model rules apply when a message is sent and a turn
  starts, not at a tool call). The question's `id` is in `params` for the owner's side and for the sidecar's wait, which reads
  the question's state on the tools socket (`GET /approvals/{id}`, [agent-tools.md](agent-tools.md#a-call-that-needs-the-owner)) and
  repeats the identical call; it never sends the id back on the call.
  A call that the access, space or private-conversation checks would refuse is refused with its own code and makes no
  question.
- `403` `agent_tool_approval_refused`, with the `class` and `until` (the end of the hold, RFC 3339 in UTC): the owner
  denied this exact call a moment ago. It is refused, without a new question, until `until`, 5 minutes after the answer,
  even when the answer was a mistake. The owner's decision is counted as `denied` once, however often the call is repeated.
- `429` `agent_approval_busy`, with the `class`: too many questions wait for the owner (8 pending in a conversation, 32 for a
  person) or the conversation has had 128 questions in the last hour. Nothing was asked or run; the refusal is counted as
  `busy`.
- `403` `agent_space_denied`: a tool call that names a shared space the policy denies, after the caller's access to it has been
  checked (a space the caller can't read is `404`), through the same surfaces. The reply carries no space id or name. The call runs
  and writes nothing, and the refusal is counted as `space_denied` in [agent activity](#agent-activity). A person's own space and
  the web app's own routes are never refused by it. `list_spaces` and `search_docs`, `search_cards` and `search_records` without a
  `space_id` don't refuse: they leave a denied space out of the list or the search (no item, total, next page or pending work of it),
  counting one `space_denied` for the call when they left one out, and `500` when the policy can't be read.
  The same refusal fails an app's `run_agent` entry ([Agent turns](#agent-turns)).
  The skills of a denied space are left out of the agent's index, `list_skills` and `read_skill` (a list, so no refusal is counted
  and `read_skill` answers `404` `skill_not_found`), while the Skills routes for people still list them.
- `403` `agent_allow_all_denied`: `PATCH …/conversations/{conversation}` with `"cli_permissions": "allow_all"` in a workspace
  whose `allow_all` is `never`.
- `agent_antigravity_denied` (no HTTP status): not an HTTP status but the `code` of a notice event of a CLI turn, since Antigravity can run
  only with `allow_all`; the turn fails with it under `never`.

An MCP client's `tools/list` leaves out the tools of a denied class.


## Agent activity

What each member's agents did in a workspace, per day, for its admins: counts and names only, never a conversation's
title, prompt or reply, a tool's arguments, a conversation's id or a secret. Members are listed by id and display
name only while the workspace's by-name switch is on ([below](#get-apiworkspacesworkspaceagent-activitysettings)),
which is off for every workspace until an admin turns it on; while it is off the reply names nobody and holds the
workspace's totals only. The switch covers this view only. Billing figures per person stay visible to admins whatever it says, since
spending caps are per person: the [cost estimate](#get-apiworkspacesworkspaceusage-pricesestimate) gives each
person's estimated cost and priced and unpriced turns, and the [budgets](#get-apiworkspacesworkspacebudgets) list
gives each person's cap and month's spend. The routes are for the workspace's admins with a browser session (not an access token): `403 admin_only`
for a member, `403 token_refused` for an access token, `404 workspace_not_found` for someone outside the workspace.
Replies are never cached. Opening the view is recorded in the [audit](audit.md) log, so it is a `POST`: a `GET` writes
nothing.

### `POST /api/workspaces/{workspace}/agent-activity/view`

Body: `{"from": "YYYY-MM-DD", "to": "YYYY-MM-DD"}` (UTC days, both inclusive), either or both left out, `{}`, or no body
at all (an empty one is no range given). Without them the range is the last 30 days ending today; with only `to`, the 30 days ending then; with only `from`, from then
until today. A field other than these two, a body that is not one JSON object and a body over 1 KiB are `400 invalid_json`. Each accepted request reads the figures and records
one `agent_activity_viewed` event in the same transaction, with the number of days of the range as its only detail
(never the dates, a member or a figure); a refused request (not an admin, an access token, a stranger, a bad range or
body) records nothing. The web app asks once for each period it shows and again when the admin refreshes. The range is at most
92 days long (both ends counted) and starts no earlier than 400 days ago, the time the counters are kept: a day that
isn't a date, a `from` after `to`, a longer range or an earlier `from` is `400` `agent_activity_range` (parameters
`max` and `retention`). A refused call is counted in memory and saved within 5 seconds
([agent-policy.md](agent-policy.md#activity)), so the newest refusals may not be in a reply yet.

```json
{
  "from": "2026-12-01",
  "to": "2026-12-18",
  "denials_recorded": true,
  "by_name": true,
  "members": [
    {
      "id": 7,
      "name": "Ana",
      "routines": {"active": 2, "paused": 1, "paused_by_calls": 0, "paused_by_failures": 1, "paused_by_admin": 0},
      "days": [
        {
          "day": "2026-12-17",
          "turns": 3,
          "input_tokens": 1200,
          "output_tokens": 340,
          "cache_read_tokens": null,
          "cache_write_tokens": null,
          "engines": ["claude:personal", "openai-compatible:workspace"],
          "tools": [{"tool": "read_doc", "calls": 12}, {"tool": "write_doc", "calls": 2}],
          "denials": [{"rule": "tool_class_denied", "count": 1}],
          "approvals": [{"class": "write", "asked": 3, "allowed": 2, "denied": 0, "expired": 0, "unavailable": 1, "busy": 0}],
          "cloud_files": [{"source": "google_drive", "listed": 2, "searched": 1, "read": 4, "sent": 1}]
        }
      ],
      "pending_approvals": 1
    }
  ],
  "workspace": {"days": [{"day": "2026-12-17", "turns": 0, "input_tokens": 500, "output_tokens": 0, "cache_read_tokens": null, "cache_write_tokens": null, "engines": ["openai-compatible:workspace"], "tools": [], "denials": [], "approvals": [], "cloud_files": []}]},
  "totals": {"routines": {"active": 2, "paused": 1, "paused_by_calls": 0, "paused_by_failures": 1, "paused_by_admin": 0}, "pending_approvals": 1, "days": [{"day": "2026-12-17", "turns": 3, "input_tokens": 1700, "output_tokens": 340, "cache_read_tokens": null, "cache_write_tokens": null, "engines": ["claude:personal", "openai-compatible:workspace"], "tools": [{"tool": "read_doc", "calls": 12}, {"tool": "write_doc", "calls": 2}], "denials": [{"rule": "tool_class_denied", "count": 1}], "approvals": [{"class": "write", "asked": 3, "allowed": 2, "denied": 0, "expired": 0, "unavailable": 1, "busy": 0}], "cloud_files": [{"source": "google_drive", "listed": 2, "searched": 1, "read": 4, "sent": 1}]}]}
}
```

- **`by_name`** is the workspace's switch when the figures were read. While it is `false`, **`members` is always
  empty**: no member's id, name, days, routines, approvals, cloud file counts or questions waiting are in the reply, and `totals` and
  `workspace` are the only figures.
- **`totals`** is always there: per day, the sums of every row of this workspace in the range (current members,
  people who left and the `workspace` bucket), with the same fields as a member's day, the approvals summed per kind
  of tool; `routines` and `pending_approvals` are the workspace's whole counts now. In a workspace with one person
  the totals are that person's figures: the switch decides whether the reply names people, not whether a figure can
  be traced to one.
- **Every current member is listed** while `by_name` is `true`, ordered by name, with `days` empty when nothing was recorded in the range. A
  member who left the workspace is not listed. A day appears only when something was recorded on it, oldest first.
- **Tokens are `null` when no figure was reported**, never `0`; a day sums the figures that were reported (a `null`
  one adds nothing), so `null` means none of that day's rows had it. `turns` counts the turns of every kind of
  use the server accounts for that person (agent and coding-agent turns, and dictation and spoken replies).
- **`engines`** are the kinds of engine that day's usage came from, from a closed list: a coding agent's own name
  (`claude`, `codex`, `grok`, `opencode`, `antigravity`), `openai-compatible` for a model provider (the agent's turns
  and the search index's embeddings), `api` for hosted dictation and spoken replies, `cli` or `other` for anything
  else; each with `:personal` or `:workspace` after it when the usage was on the member's own account or login or on
  a workspace's account or key (`claude:personal`). A name a member gave their own account or provider is never in
  the reply. **`tools`** counts each call that reached a
  registered tool, by the tool's name, for the conversation's owner or the access token's user; a call refused
  before it ran, or for a tool that doesn't exist, is not counted. **`denials`** counts the calls a rule of the
  workspace's [agent policy](agent-policy.md#the-workspace-policy) refused, by the rule's closed reason
  (`tool_class_denied`, `model_not_allowed`, `personal_provider_denied`, `personal_cli_denied`, `allow_all_never`,
  `space_denied`). **`denials_recorded`** is `true`: every place that returns a refusal of a policy rule records it for the
  person who was refused, in the same call, and a check that only decides what to offer (a list of models, a
  routine's wait, an account the switch skips) records none. An older server said `false`, and
  then `denials` was empty because it was not measured, not because nothing was refused; a client shows "not
  measured", not "none", when it reads `false`. A refusal of the space rule is not counted yet, because nothing enforces it.
- **`approvals`** counts, per kind of tool, the questions the built-in agent asked its owner before a call whose
  class an admin made mandatory to approve: `asked`, `allowed`, `denied`, `expired` (not answered in time) and
  `unavailable` (the call needed an approval and nobody was there to answer, so it was refused with
  `agent_approval_unavailable` and nothing waits). `class` is one of `write`, `destructive`, `external`, `browser` and
  `computer`, never a tool's name, an argument, a summary or a conversation; a class with no count that day is left out,
  and a count the server hasn't recorded is `0`, as for `tools`. These are counters like `denials`, with no audit event.
  **`pending_approvals`** is the number of the member's own questions in this workspace that wait for an
  answer now, never a list or a summary, and `0` when none.
- **`cloud_files`** counts, per source, how many times the member listed a folder (`listed`), searched (`searched`),
  read a file (`read`) or sent one to a chat (`sent`) in a connected cloud file source, through the Files pane, the
  agent's tools or MCP alike ([integrations.md](integrations.md#what-admins-see-of-cloud-file-use)). `source` is
  `google_drive` or `microsoft_files`, never an integration's name, a file, a folder, a reference or a query; only a
  call that succeeded is counted, a source with no count that day is left out, and these are counters with no audit
  event. Per person only while the view by name is on; summed per source into `totals` always.
- **`routines`** is the member's routines as they are now, not by day: `paused` is every paused one and the
  `paused_by_…` counts say why (a routine the owner paused is in `paused` only).
- **`workspace`** holds usage that belongs to no person, such as the search index's embeddings job: the workspace's
  own spend, never added to a member.
- Only this workspace's rows are read. A member's usage in another workspace is not in it.

### `GET /api/workspaces/{workspace}/agent-activity/settings`

The workspace's by-name switch: `{"by_name": false}`. It is off for every workspace, those that existed before the
switch (migration 0369) and new ones, until an admin turns it on. A workspace admin's browser session only, like the
view; the read writes nothing.

### `PUT /api/workspaces/{workspace}/agent-activity/settings`

Body: `{"by_name": true, "members_told": true}` or `{"by_name": false}`. Turning it on needs `members_told: true`,
the admin's confirmation that the workspace's members were told their admins see their agent activity by name;
without it the request is `400` `agent_activity_members_not_told` and nothing changes. `by_name` must be `true` or
`false`: a body without it, or with `null`, is `400` `agent_activity_by_name_missing` and changes nothing. Any other field is
`400 invalid_json`. The admin role is read again in the change's transaction, and a change records one
`agent_activity_by_name_changed` event in it, with `by_name` and, when turned on, `members_told` as its only details
(never a figure or a member); a request that changes nothing, or is refused, records none. Each workspace has its
own switch. Reply: the switch as it is now, `{"by_name": true}`. Each change also makes the members'
[notice](#get-apiworkspacesworkspaceagent-activitynotice) due again.

### `GET /api/workspaces/{workspace}/agent-activity/me`

The caller's own figures in this workspace: what admins see for them while the view by name is on, whether it is on or not. Any
member's browser session (`403 token_refused` for an access token, `404 workspace_not_found` for someone outside the
workspace); there is no parameter for another person. `?from=YYYY-MM-DD&to=YYYY-MM-DD` are optional, with the view's defaults, limits
and `400 agent_activity_range`. The read writes nothing and records no event. Reply: `from`, `to`, `denials_recorded` and
`by_name` as in the view, and `member`, the caller's own entry with the fields of one of the view's `members`.

### `GET /api/workspaces/{workspace}/agent-activity/notice`

What the caller has to be told about the view: `{"by_name": false, "retention_days": 400, "version": 1, "due": true}`. `version` goes up
by one at each change of the by-name switch, and `due` is `true` until the caller has confirmed that version in this workspace. Any
member's browser session, like `me`; the read writes nothing. `GET /api/me` has the same answer for each workspace as
`agent_activity_notice_due`, so a page can keep the notice's place before it reads it.

### `POST /api/workspaces/{workspace}/agent-activity/notice`

Body: `{"version": 1}`, the version that was shown; any other field is `400 invalid_json`. It records that the caller has seen it, for
themselves and this workspace only. A version that isn't the current one (the switch changed meanwhile) changes nothing. Reply: the
notice as it is now, so `due` is still `true` in that case and the client shows it again. Not audited: it changes no access.

## Setup checklist

The first-run checklist on an admin's Home (`internal/checklist`): the steps that make a new
workspace useful to a team. Whether a step is done is never stored. It is worked out from what
exists when the checklist is asked for, so a step done anywhere (the settings pages, the agent) is
done here, and a step undone is open again. What is stored, per workspace and shared by its admins,
is whether the checklist was dismissed and which steps were skipped as not applying.

| `id` | Done when |
|---|---|
| `invite` | the workspace has a member besides one, an invite that hasn't expired and wasn't used yet, or an accepted invite (an expired, unused invite doesn't count) |
| `provider` | the admin who asks can run a model now: the same decision as `ready` in [`GET /models`](#get-apiworkspacesworkspacemodels) (an operator's provider with models, a shared or own account with models, a free or signed-in CLI the person can use); a provider account that is configured but offers nothing runnable, a CLI that needs a sign-in and a failed check don't count |
| `space` | the workspace has a shared space that isn't archived |
| `app` | an app that isn't archived is in a shared space of the workspace that the caller is a member of, or in the caller's own private space (apps in spaces the caller can't read, and other people's private apps, are never counted) |
| `starter_pack` | the workspace's [starter packs](starter-packs.md) ledger has a finished application (an apply still running doesn't count, and another workspace's ledger never does); optional |
| `email` | the server can send email ([Outgoing email](#outgoing-email)); optional |
| `backups` | the server's scheduled backups have a status ([Backups](#backups)); optional |

`starter_pack` is always `optional`: it is listed and can be skipped, and it never holds the checklist open. In a workspace with a single member, `invite`, `space` and `app` are `optional`: they are still listed,
still actionable and can still be skipped, but they don't hold the checklist open, so a solo admin with a
runnable model is `complete`. As soon as the workspace has a second member they are required again, as
they are in every team workspace; skips and a dismissal are kept either way.

The answer says whether things exist, never what they are. Every route is for the workspace's
admins, with a browser session (not an access token): `403 admin_only` for a member, `404
workspace_not_found` for someone outside the workspace.

### `GET /api/workspaces/{workspace}/checklist`

```json
{
  "dismissed": false,
  "complete": false,
  "items": [
    {"id": "invite", "state": "todo", "optional": false},
    {"id": "provider", "state": "done", "optional": false},
    {"id": "space", "state": "skipped", "optional": false},
    {"id": "app", "state": "todo", "optional": false},
    {"id": "starter_pack", "state": "todo", "optional": true},
    {"id": "email", "state": "todo", "optional": true},
    {"id": "backups", "state": "done", "optional": true}
  ]
}
```

`state` is `done`, `todo` or `skipped`; a step that is done is `done` even if it was skipped.
`complete` is true when every step that isn't `optional` is `done` or `skipped`. The web app shows
the checklist, and offers to bring it back after it was dismissed, while it isn't `complete` or an
operator's `email` or `backups` step is still `todo`; once `complete` is true and those are `done` or
`skipped`, it is gone (a solo workspace's optional team steps don't keep it).

`email` and `backups` belong to the whole server, so only [operators](#operators) get them in `items`:
for the admin of a workspace someone else created, the list is the first five.

### `PUT /api/workspaces/{workspace}/checklist/dismissed`, `DELETE …`

Puts the checklist away for the whole workspace, or brings it back. `204`, and the same again is
`204`.

### `PUT /api/workspaces/{workspace}/checklist/skipped/{item}`, `DELETE …`

Marks a step (an `id` above) as not applying, or takes the mark off. `204`; `404 not_found` for a
step that doesn't exist.

## CLI accounts

Each user's logins to the official coding-agent CLIs, Claude Code, Codex and Grok Build
([cli-workers.md](cli-workers.md)), signed in with the CLI's own login flow. Every route is
the signed-in user's own (a session, not an access token), acts on their logins only, and
answers `401` without a session. The CLI keeps its credentials in the user's own directory
on the worker; the server never stores or returns them.

Whether the CLIs can be used depends on the server's `-cli-workers` mode:

- `off` (the default): the list says so and every other route answers `409`.
- `local`: the CLIs run as the server's own OS user, with no OS boundary between users, so
  they work only while the server has a single user; with more, the list says why and the
  other routes answer `409`.
- `local-unsafe`: the same without that check, for development.

A user may connect up to nine accounts per CLI, each a login of their own in a config
directory of its own ([account-switching.md](account-switching.md)). `{account}` names one: the
CLI (`claude`, `codex`, `grok` or, in container mode, `antigravity`) for the first, and the CLI
followed by `-2` to `-9` for the others (`claude-2`); Antigravity allows one account per person,
so `antigravity-2` is `409 cli_one_account`, and moving it to a paired computer (`node_id`, or
starting its login with one) is `409 cli_server_only`. Adding an account is starting a login on a handle that isn't connected
yet. Another name is a `404`. A CLI that isn't installed on the server answers `503`.

A conversation's turn on a CLI runs on the owner's first account for it, by number, that is
connected; with none connected, on the first, which asks for a new sign-in. A turn on another
account than the conversation's last starts a new CLI session there, with the conversation so
far before the prompt.

### `GET /api/me/cli-accounts`

```json
{"enabled": true, "mode": "local", "accounts": [
  {"id": "claude", "cli": "claude", "slot": 1, "label": "Personal", "name": "Claude Code", "available": true,
   "state": "connected", "auth_method": "claude.ai",
   "limits": [{"window": "five_hour", "used_percent": 42, "resets_at": "2026-11-19T18:00:00Z", "status": "allowed"}],
   "limits_at": "2026-11-19T15:02:11.120Z", "login": null},
  {"id": "claude-2", "cli": "claude", "slot": 2, "label": "Work", "name": "Claude Code", "available": true,
   "state": "connected", "auth_method": "claude.ai", "limits": [], "limits_at": null, "login": null},
  {"id": "codex", "cli": "codex", "slot": 1, "label": "", "name": "Codex", "available": true, "state": "disconnected",
   "auth_method": "", "limits": [], "limits_at": null,
   "login": {"cli": "codex", "state": "waiting", "url": "https://auth.openai.com/codex/device", "url_trusted": true,
             "code": "ABCD-EFGHI", "needs_code": false, "started_at": "2026-11-19T15:10:00Z"}},
  {"id": "grok", "cli": "grok", "slot": 1, "label": "", "name": "Grok Build", "available": false, "state": "disconnected",
   "auth_method": "", "limits": [], "limits_at": null, "login": null}
]}
```

The list has each CLI's first account, connected or not, then every other account that is
connected or needs a new sign-in, and one whose login started in the last 20 minutes, by CLI
and number. `enabled` is false with a `reason` when the CLIs can't be used now, and its
[code](#error-codes) in `reason_code`. `state` is `connected`,
`reconnect` (a turn or a check found the login expired or revoked: sign in again) or
`disconnected`. `limits` are the newest usage limits the CLI reported, merged by window, as
of `limits_at` ([cli-workers.md](cli-workers.md#usage-limits)).

### `POST /api/me/cli-accounts/{account}/login`

Starts the CLI's own login (`claude auth login`, `codex login --device-auth`, `grok login
--device-auth`), or returns the one in progress: `200` with the login. Show `url` as a link
only when `url_trusted` (it is on the CLI's known sign-in host); show `code` for the user to
enter there. With `needs_code` (Claude Code), the sign-in page shows a code the user pastes
back with the next route. `state` goes `starting` → `waiting` → `connected`, `failed`
(with a `message`), `expired` (after 15 minutes) or `cancelled`. A login that connects makes
the account `connected`.

A `failed` or `expired` login has a `reason` from a closed list, which the web app translates;
it never shows `message`:

| `reason` | When |
|---|---|
| `not_started` | the CLI's login couldn't be started |
| `link_not_recognised` | the CLI gave no link or code that taskto recognises |
| `cli_refused` | the CLI's login ended with an error |
| `expired` | it wasn't finished in time |
| `not_signed_in` | the CLI's login ended well, but its status says it isn't signed in |
| `status_unreadable` | the CLI's login ended well, but its status couldn't be read |

`reason` is left out when a computer runs a version that doesn't give one (an `expired` login
always has it). A computer that is offline is not a reason but the error `cli_node_offline`.

#### Waiting for a computer to connect

`GET /api/me/nodes/waits` lists the caller's open waits (conversation, entry, expiry; never the
message's text). `POST /api/me/nodes/{node}/waits` with `{"conversation", "entry", "content",
"hours"}` (1 to 72 hours, 24 by default, session and CSRF guard, owner only) makes one for a
message that failed with `cli_node_offline`: the server reads the conversation's last entry itself and
refuses (`400`) a wait whose `entry` is not that failed reply or whose `content` is not the exact message before it;
repeating it for the same entry returns the same wait,
the 21st open wait is `409 node_wait_limit`, a computer that is connected or not where the
conversation's account runs is `409 node_wait_unavailable`, and another person's computer,
conversation or wait is `404 node_wait_not_found`. `DELETE /api/me/nodes/{node}/waits/{wait}`
cancels one that is still open: once the server has reserved the send (the wait is `sending`), a cancel is
`404 node_wait_not_found` and the message runs once. Removing the computer, or leaving the workspace, ends its
waits and empties their text. A message's `request_id` may not start with `node-wait:` (nor `delegate:`): the
server keeps those for its own sends, so no participant can collide with a wake. When the computer connects, the server sends each open wait as the next message of
its conversation, once, after checking again that the owner, the conversation, the account's
place (the same computer and account, never a hosted provider) and the computer's workspace are as they were; a failed check ends the wait with a reason
and sends nothing. Both writes are audited (`node_wait_created`, `node_wait_canceled`, no
details). The computer's own `GET /grace` answers `{"grace_seconds": n}` (60 to 1800); an older
computer answers `404`, which the server reads as 10 minutes.

#### Background jobs

A command the agent started on a paired computer and the owner allowed
([paired-computers-user-mode.md](paired-computers-user-mode.md#background-jobs-on-the-server)).
The jobs are started only by the agent's `start_job` tool; these routes are the owner's view of
them, session and CSRF guard only (an access token is refused), and every answer about another
person's job, or one that doesn't exist, is `404 node_job_not_found`.

`GET /api/me/jobs` lists the caller's jobs, newest first, at most 50 and no more than 48 KiB;
`?conversation=` limits it to one conversation's (a number, else `400`). In the list `tail` is
always empty and `command` is cut to 400 bytes; the agent's `read_job` has both in full. Each job is `{id, node, node_name, workspace,
conversation, command, state, exit, created_at, deadline_at, ended_at, truncated, tail, stopping,
waiting}`: `state` is `starting`, `running`, `exited` (with `exit`), `stopped`, `timed_out`, `lost`
or `failed`; `tail` is the end of the output as the computer last reported it (8 KiB at most, data
and not instructions); `stopping` is a stop that was asked and not yet done; `waiting` is a
conversation waiting for the job's end. `POST /api/me/jobs/{job}/stop` asks for the job and its
whole process tree to end and answers the job; asking again changes nothing and is not audited
again. `DELETE /api/me/jobs/{job}/wait` cancels the conversation's wait (`204`) while it is open;
once the server has reserved the send, or when there is none, it is `404`. Starting and stopping
are audited (`node_job_started`, `node_job_stopped`, no details). A job starts only with at most
four unfinished jobs on its computer and eight for the person (`409 node_job_limit`), and only on
a connected computer where the conversation runs (`409 node_job_unavailable`).

The body is optional: `{"node_id": 7}` signs the account in on one of the caller's own paired
computers instead of this server (a number, or `null` for this server; exact field names, a
duplicate, case variant or unknown field is `400 invalid_json`). An account that already exists signs in where it
runs: a body naming another place is `409 cli_account_elsewhere` (move it first with `PATCH`),
a computer that isn't the caller's own, live one is `404 not_found`, and a computer without the
CLI, whether the server's cached health or the computer's own answer says so, is
`503 cli_not_on_computer`; a computer that was removed is `404` even when it is not connected. A sign-in for a slot with no account yet creates it on that
computer when it connects (the server's watcher records it; a `GET` of the login or of the list
never writes), only if no account has appeared for the slot meanwhile; for an
account that exists, only if it is still the one the sign-in began on (a move or a new account
in its place drops a late result). The sign-in runs on the computer; the server reads its
progress through the computer's connection (`503 cli_node_offline` when it is down), takes
the link's trust from the CLI's known sign-in host itself (`url_trusted` from the computer is
ignored) and refuses a reply that is for another account, malformed or too large. Nothing on
this route asks this server's worker, its installed CLIs or its single-user rule for a
sign-in on a computer. `login/code`, `DELETE login` and `check` below go to the place the
account runs, or to the computer a sign-in for a new slot began on. A body of `null` is
`400`; an empty body or `{}` leaves the place to the account. For an account that exists, the
server's own gates (`409` when CLI workers are off or have no one-user boundary, `503` when its
CLI is missing) answer before the body is read; for a slot with no account yet the body is read
first, since it may name a computer.

A sign-in is settled only for the attempt it was read for, and only a reply whose start time is that of the start the computer answered: a later start, a move, a
disconnect or the account's removal makes a late result change nothing, and the write
requires the computer to still be its owner's, confirmed, not removed, serving a workspace, with an active owner;
the same holds for what `check` writes. A follow-up (`login/code`, cancel, `check`) acts on the place the account has when
it arrives, not on the screen it came from. A sign-in started on a computer is not tracked
if the computer's reply to the start is lost; starting again returns the one in progress.
The computer's CLI list is read from its `/health` and kept for a minute, so a computer that
reconnects without a CLI can still be shown as having it until then.

### `GET /api/me/cli-accounts/{account}/login`

The login in progress or just finished, for polling; `404` if there is none.

### `POST /api/me/cli-accounts/{account}/login/code`

`{"code": "…"}`: the code Claude Code's sign-in page showed, passed to the login. `202` with
the login; `400` for a code that isn't 1–512 printable characters without spaces, `404`
without a login in progress, `409` for a CLI whose login takes no code.

### `DELETE /api/me/cli-accounts/{account}/login`

Cancels the login in progress. `204`.

### `POST /api/me/cli-accounts/{account}/check`

Asks the CLI whether its login works (`claude auth status`, `codex login status`, Grok's
credentials file) and records the answer: `200` with the account, `connected` or, for an
account that was connected, `reconnect`.

An account that isn't connected yet can be checked on a computer: `{"node_id": 7}`, one of the
caller's own paired computers, or without it the computer its last login ran on. This is how a
first sign-in finished with `taskto node login` ([paired-computers.md](paired-computers.md#signing-in-on-the-computer-itself))
is picked up: only when the CLI there says it is signed in is the account saved, `connected`, on
that computer. Otherwise nothing is written and the reply is the account, `disconnected`. The
body is read only for an account that isn't saved. An account that is saved is always checked
where it runs. The errors are those of starting a login there: `cli_node_offline`,
`cli_not_on_computer`, `404` for a computer that isn't the caller's.

With `-cli-workers local` a check of an account that isn't connected yet works on the server too,
with `{"node_id": null}`. It saves the account, `connected`, only when the CLI there says it is
signed in. This is how a first sign-in finished with `taskto cli-login` is picked up
([cli-workers.md](cli-workers.md#signing-in-from-the-command-line-in-local-mode)). In the other modes
such a check saves nothing.

### OpenCode accounts

OpenCode is connected by importing an API key, never by a login: `opencode`, `opencode-2` to
`opencode-9` name its accounts, each in a config directory of its own
([cli-workers.md](cli-workers.md#opencode-accounts)). The list has an `opencode` entry (`name`
"OpenCode", `login` always `null`, `auth_method` `api_key` once connected) only when the worker
has the OpenCode binary, then every other OpenCode account that is connected, needs a new
import, or had an import in the last 20 minutes (so one that couldn't be confirmed can be checked or disconnected). Without the binary, these routes answer `503` with `cli_not_installed`. `login`,
`login/code`, `PATCH` and the other CLIs' handles refuse an OpenCode handle with `404`. The
`key` route refuses every other CLI's handle; `check` and `DELETE` are the generic routes'
for those, and the OpenCode behaviour described below is for an OpenCode handle. A connected account lets its owner's
conversations run on OpenCode (model `default`, every tool call asks the owner); its accounts
are never offered by [automatic switching](#automatic-switching), and a turn on OpenCode never
switches to another engine.

A member with no OpenCode account at all runs on OpenCode's **free models**, with no key: the
model list offers OpenCode to them, and their first OpenCode turn makes the account `opencode`
(`auth_method` `free`, `connected`, recorded as `cli_account_connected`). Listing models writes
nothing; only the turn does. Importing a key into it makes it an `api_key` account, and
disconnecting it removes it until the next OpenCode turn makes it again. A member whose
workspace runs CLIs on shared accounts only gets none.

#### `POST /api/me/cli-accounts/{account}/key`

`{"key": "…"}`: the API key to import, one line of up to 4096 bytes with no spaces (it is
trimmed first; anything else is `400` with `cli_opencode_key_invalid`, before the CLI runs). The
key is sent to OpenCode once, on stdin, and never returned, logged, audited or put in an error.
`200` with the account, `connected`, once the import succeeded and OpenCode then reported a
credential. `502` with `cli_opencode_import_unconfirmed` when that couldn't be confirmed (the
CLI refused the key, the answer was lost, or it reported nothing after): no account is made, the
key is **not** sent again, whatever the client does, and the person is told to check the
account or disconnect it and import again. Of one account, imports, checks and disconnects run
one at a time, and an import goes on when the client has gone. Recorded as
`cli_account_connected`.

#### `POST /api/me/cli-accounts/{account}/check`

For an OpenCode account, asks OpenCode for the credentials of this account's directory (it
doesn't say whose key it is). A credential found makes the account `connected`, also one the
server had no record of (this is how an import that was `502` but did install the key is
recovered; recorded as `cli_account_connected` when it changed anything). None found makes a
connected account `reconnect` and creates nothing, except that a `free` account, which never
holds a credential, stays `connected`. `200` with the account.

#### `DELETE /api/me/cli-accounts/{account}`

For an OpenCode account: closes the account to new work, stops what runs on it and waits for it,
removes its directory (the imported credential with it) and the account's record, nothing of any
other account or user. It also runs when there is no record, to remove a key an unconfirmed
import left. It is recorded only when the worker found and removed the account's directory or a
record was deleted, so repeating it records nothing more (if the record couldn't be deleted
after the worker removed the directory, the event is kept in memory for the retry). Disconnect
does not probe OpenCode first and touches no other CLI's directory. A request whose client left while it waited for the account's lock
does nothing. If a step after the worker's removal fails, the record stays and a second
`DELETE` finishes. `204`; `409` with `cli_account_busy` when something still runs, with nothing
removed, to try again. Recorded as `cli_account_disconnected` when something was removed.

Disconnecting an account on a computer, or a sign-in that began on a computer for a slot with
no account yet, removes the server's record and the attempt only, under the account's lock so
a sign-in being recorded at that moment is removed too or never recorded; it needs neither the
server's CLI nor its one-user rule, and answers `204`.

### `PATCH /api/me/cli-accounts/{account}`

`{"label": "Work"}` and/or `{"node_id": 7}`: the user's name for the account, up to 40
characters on one line (empty for none), and where the account runs: `node_id` is the ID of one
of the caller's own paired computers (Settings → Computers) that is confirmed, not removed, and
serves at least one workspace, or `null` for this server. Field names are exact (a repeated or
differently cased name, or an unknown one, is `400 invalid_json`); `node_id` absent leaves the
place as it is. `200` with the account; `404` for an account that isn't connected
(`cli_account_not_connected`) and `404 not_found` for a computer that isn't the caller's own or
isn't live, with nothing written and nothing recorded.

Naming the place the account already has changes nothing. A real move is one transaction: the
account becomes `reconnect` (its login is on the other machine), the login's `auth_method` and
`limits` are cleared, the conversations' sessions of the old place are no longer resumed (the
account takes a new generation), the account's open turns on a computer end as `revoked`, and
`cli_account_location_changed` is recorded (`cli`, `slot`, `node`: whether it runs on a computer now). Until the
node worker runs turns, an account on a computer is never started on this server's worker; its
`login`, `login/code`, `login` (cancel) and `check` go to the computer. Moving an account to a
computer needs neither the CLI nor the one-user rule of this server; leaving the account on
this server, or moving it back, still does.

The account has `node_id`, `node_name` and `node_online` (`null`, empty and `false` for this
server): only the caller's own, live computer is named, and `node_online` is whether its
connection is up now.

### `DELETE /api/me/cli-accounts/{account}`

Signs the CLI out of the account with its own logout command and removes everything it kept
there (sessions, settings), and the account with its conversations' sessions. The user's
other accounts aren't touched. `204`. For an account on the person's own computer it removes only
the account's record here (nothing is sent to the server's worker or the computer, whatever their
state; the CLI's login on the computer stays there; it needs neither the server's CLI nor its one-user
rule). It deletes the account it found: one that was moved meanwhile is not removed. A sign-in that
began on a computer for a slot with no account yet is ended the same way (`204`), under the
account's lock, so a sign-in being recorded at that moment is removed or never recorded. The account's open turns on a computer end as `revoked`. (OpenCode's accounts: [above](#opencode-accounts).)

## Automatic switching

The signed-in user's queue of CLI accounts ([account-switching.md](account-switching.md)): their
own and the shared accounts of their workspaces, in order. It is **off until the user turns it
on**. While it is on:

- a turn doesn't start on an account at a usage limit: it takes the next one in the queue for
  the same CLI, else for another;
- when the account a turn runs on stops (it reports a limit reached, or its login needs
  renewing), the turn goes on with the next account in the queue that isn't at a limit. That
  account starts a new session with the conversation so far and a note of what happened. The
  conversation shows a notice, and its model becomes the new CLI's.

A queue entry is used only where it is allowed: a shared account only in its own workspace,
and only where the member's mode allows it. The queue also orders the user's accounts while
switching is off: a turn runs on the first connected one in it.

### `GET /api/me/cli-switching`

`wait_for_limit` enables [automatic continuation after a limit](account-switching.md#waiting-for-a-limit).
It defaults to false independently of account switching. Turning it off cancels pending waits.

```json
{"enabled": false, "wait_for_limit": false,
 "queue": [{"kind": "own", "id": "claude", "cli": "claude", "title": "Claude Code (Personal)", "label": "Personal",
            "number": 1, "limited": false},
           {"kind": "shared", "id": "4", "cli": "codex", "title": "Codex (Company key, Home)", "label": "Company key",
            "workspace": 1, "workspace_name": "Home", "limited": true, "limited_until": "2026-11-19T18:00:00Z"},
           {"kind": "model", "id": "u3-api", "model_id": "big", "cli": "", "title": "big", "limited": false}],
 "available": [ … every account that can go in the queue, in the same shape … ]}
```

Connected personal accounts have `connected: true`. Their optional `limits` list contains
current windows from the worker, without the CLI's free-text detail. Each window can include
`observed_at` (when the server received this window) and `plan` (a recognized Codex plan).
The same fields appear on the account's own limits. A window expires at its reset or,
without one, an hour after its observation. Older records use the account's `limits_at`.
The picker and Settings refresh these reports every 30 seconds while visible. This reads
TaskTo's stored reports. It does not query the provider or estimate missing usage.

A queue entry with `"kind": "model"` is a model: `id` is its provider and `model_id` its model.
`available` lists accounts only; the models a person can queue are the ones of
[`GET /api/workspaces/{workspace}/models`](#model-providers) that aren't a CLI's.

`title` names the account in English; `label` (if any), `number` (an own account's, for its
CLI) and `workspace_name` are there for a client to name it in its user's language.

For an account, `limited` and `limited_until` describe limits on the whole account.
A shared account pinned to a model also counts limits on that model. When choosing an
account for a turn, the server checks Claude Code's `seven_day_opus` and
`seven_day_sonnet` windows only for `opus` and `sonnet`, respectively.

### `PUT /api/me/cli-switching`

`{"enabled"?: true, "wait_for_limit"?: true, "queue"?: [{"account": "claude-2"}, {"shared": 4}, {"provider": "u3-api", "model_id": "big"}]}`.
A queue replaces the one before. `200` with the state. An account that isn't the caller's, or a
shared account of a workspace they aren't a member of, is a `404`; so is a model of another
person's provider, of a workspace they aren't a member of, of a CLI's provider (`cli-…`), or one
the provider doesn't list. `GET` leaves out a model entry that is no longer one of those, so what
it shows can be saved back. An
entry that is more than one of the three, or a model with only one of `provider` and `model_id`,
is a `400`, and so is an account or a model twice. When every account of the queue is at its
limit, a turn goes on with the first model of it that the conversation's workspace allows
([account-switching.md](account-switching.md)). An account that is
disconnected or removed leaves the queue.

## Shared CLI accounts

A workspace's shared accounts for the CLIs ([account-switching.md](account-switching.md)): an
API key per CLI, which members' turns use through the server's proxy. The key never reaches the
CLIs or comes back from the API (`"api_key": "set"`). It is never a subscription login, which
the providers' terms forbid sharing. Members read them; admins change them and the members'
modes. Another workspace's account is a `404`, like one that doesn't exist.

A member's **mode** in the workspace says which accounts their turns there use:

- `own_else_shared` (the default): their own account for the CLI if one is connected, else the
  workspace's first shared account for it;
- `own`: their own accounts only;
- `shared`: the workspace's shared accounts only. With none for the CLI, the turn is refused.

A turn on a shared account fails, rather than asking the member to sign in, when the provider
refuses the key. A `429` from the provider is kept as the account's limit (window `api`), with
when it resets.

### `GET /api/workspaces/{workspace}/cli-accounts`

Members.

```json
{"enabled": true, "mode": "own_else_shared", "default_mode": "own_else_shared", "accounts": [
  {"id": 4, "cli": "claude", "name": "Claude Code", "label": "Company key", "base_url": "https://api.anthropic.com",
   "model": "", "api_key": "set", "limits": [], "limits_at": null, "created_at": "2026-11-19T10:00:00.000Z"}
]}
```

`mode` is the caller's. `enabled` is false with a `reason` when turns can't use the accounts now:
CLI workers are off, or the server has no proxy (`-cli-proxy-listen`, [install.md](install.md#shared-accounts-and-their-proxy)),
with its [code](#error-codes) in `reason_code`.

### `POST /api/workspaces/{workspace}/cli-accounts`

Admins. `{"cli": "codex", "label": "Company key", "api_key": "…", "base_url"?: "…", "model"?: "…"}`.

- `base_url` is the provider's API by default (`https://api.anthropic.com`, `https://api.openai.com`,
  `https://api.x.ai`). Otherwise it is a gateway's: https, unless it is on this machine. A trailing
  `/v1` is dropped, since the CLIs add it. The workspace accounts' egress policy must allow it.
- `model`, if set, is the model every turn asks for, for a gateway that names its models
  differently.
- `label` is 1–60 characters. `api_key` is 8–4096 printable characters without spaces.

`201` with the account; `400` for an invalid field; `409` past 20 accounts.

### `PATCH /api/workspaces/{workspace}/cli-accounts/{account}`

Admins. Any of `label`, `base_url`, `model`, `api_key` (a new key replaces the stored one). The
CLI doesn't change. `200` with the account.

### `DELETE /api/workspaces/{workspace}/cli-accounts/{account}`

Admins. Removes the account, its key, and members' CLI sessions on it. `204`.

### `POST /api/workspaces/{workspace}/cli-accounts/{account}/test`

Admins. Asks the provider for its models with the key, through the egress policy:
`{"ok": true, "message": "the provider accepted the key"}`, or `ok` false with why, and its
[code](#error-codes) and `params` (`endpoint_unreachable`, `endpoint_key_refused`,
`endpoint_status`, `egress_refused`, `shared_key_unreadable`). The provider's answer is never
passed on, only its status.

### `GET` and `PATCH /api/workspaces/{workspace}/cli-accounts/modes`

Admins. `GET` → `{"default_mode": "own_else_shared", "members": [{"user_id": 2, "name": "Bea",
"email": "bea@example.com", "mode": null}]}`, where `null` is the default. `PATCH`
`{"default_mode"?: "own", "members"?: {"2": "shared", "3": null}}` sets the default and members'
own (`null` gives a member the default again), and answers like `GET`. A user who isn't a member
is a `404`.

### The proxy

Not part of this API: it has a listener of its own. It serves `/cli-proxy/v1/…` only, each request
with a turn's token (`Authorization: Bearer` or `x-api-key`), and forwards it to the account's
`base_url` with the key. A token works for its turn alone, until the turn ends. It stops at once
when its conversation is archived, its owner leaves the workspace, the account is removed, or the
owner's mode rules shared accounts out.

## Paired computers

A person's own computers, paired with their account ([paired-computers.md](paired-computers.md)).
**A running server serves these routes only when its operator turns paired computers on**
(`-paired-computers`, `TASKTO_PAIRED_COMPUTERS`, `paired_computers` in the config file; off by
default, [install.md](install.md#paired-computers)). With it off none of them exists: the `/api/me/nodes` routes
answer `404`, `POST /node/pair` and `POST /node/connect` answer `405` and `GET /node/tunnel` answers
`200` with the web app's page, all of them from the server's catch-all for what it does not serve
(no pairing, connection or tunnel happens), and `GET /api/me` says `"computers": false`. With it on, any signed-in member may pair their own computer, if their account
has a password (an account that signs in only through a provider is refused with `reauth_unavailable`).

The management routes are the signed-in person's own (a session, not an access token: a request that
carries a `Bearer` access token (a value with the access token prefix), with or without a cookie, and
with or without an `X-Taskto-Expected-User` header, is `403 token_refused`, and the token is not used).
This holds for the server's own handler; a front that accepts access tokens before it is not covered.
The routes are CSRF-guarded like every state change, and act on that person's nodes only: another
person's node, a removed node and a node that does not exist are all `404 not_found`. Confirming,
renaming and changing the workspaces say so before the body is read or a password is checked; the
other routes check inside their write, after the body is read.

**Asking again.** Making a code, confirming a computer and **adding a workspace** to a paired computer
are the steps that decide whose computer may reach the person's agent and where, so each asks for the account's **current password again**, and for a
**second-step code** (an authenticator code or a recovery code) when the account has two-factor login,
in the body as `password` and `code`. The check, the use of the code and the change are one transaction:
a wrong, missing or already used credential, a password changed or a session ended meanwhile, or any
later refusal (a full quota, a refused workspace) changes nothing and records no audit event, and does
not use up the second-step code. The password is limited like login and the other re-asks (the same
limits: `429 too_many_passwords`), the code like the two-factor routes (`429 too_many_two_factor_codes`,
with `Retry-After`). An empty password is `400 current_password_required`, a wrong one
`403 wrong_password`, a wrong or missing code `403 wrong_two_factor_code`, a password changed meanwhile
`409 password_changed`, and an account with no password (single sign-on only) `403 reauth_unavailable`
before anything else. Signing out everywhere and changing the password do **not** remove paired
computers: only removing one does. Removing a workspace from a computer, or saving the same set again,
asks for nothing: it only narrows what the computer reaches.

### `POST /api/me/nodes/pairing`

`{"password": "…", "code": "…"}` (`code` only with two-factor login on; at most 16 KiB). Makes a
one-time code: 160 random bits as eight groups of four base32 characters. It lasts 10 minutes,
works once, and a person has at most three open (a fourth is `409 node_pairing_limit`). The server keeps
only a keyed hash of it, so this reply is the one time it is shown, and it is `no-store`.

```json
{ "code": "ABCD-EFGH-IJKL-MNOP-QRST-UVWX-YZ23-4567", "expires_at": "2026-01-01T00:10:00Z" }
```

### `GET /api/me/nodes`

The caller's nodes, read in one statement, so a node is never shown half confirmed: `confirmed`
and `workspaces` always belong to the same state. A pending node that was not confirmed in 10
minutes is not listed. Never another person's, and never a credential.

```json
{ "nodes": [{ "id": 3, "name": "laptop", "os": "linux", "version": "1.2.0", "address": "203.0.113.7",
  "phrase": "amber river stone", "created_at": "2026-01-01T00:00:00Z", "confirmed": true,
  "install": "protected", "workspaces": [1, 4], "behind": false, "online": true, "last_seen_at": "2026-01-01T00:05:00Z", "last_address": "203.0.113.7",
  "doctor": { "read_at": "2026-01-01T00:05:00Z", "stale": false,
    "checks": [{ "check": "program", "state": "ok" }, { "check": "chrome", "state": "not-checked" }] } }],
  "workspaces_off": [2] }
```

`behind` is true when the version the computer reported at its last connection is a release older than this server's own (both `vMAJOR.MINOR.PATCH`; a development build on either side is never behind), which the web app shows as "update taskto on this computer". The server tells the computer nothing of it: no version, address, file or command ever goes to a node for an update ([paired-computers-user-mode.md](paired-computers-user-mode.md#updates)). `install` is `protected` (the root-owned install, [paired-computers.md](paired-computers.md)) or `user` (a node that runs as the person's own account, with its key in a file of that account); the web app shows the consent for `user` when the computer is accepted. `online` is true while the computer's tunnel is joined and answered its health check on this server, and
is false for a pending computer; `last_seen_at` and `last_address` are the time and address of its last
connection (the server records the time at most once a minute while it is connected), `null` until it
has connected. `workspaces_off` lists, apart from the computers (so a person with none still gets it),
the workspaces the caller is a member of where the admins turned computers off; it is read in the same
transaction as the list.

`doctor` is the last result of the computer's own `taskto node doctor`, `null` until the server has read
one. It is a closed report: each line is a `check` from a fixed list (`install-kind`, `privileges`,
`platform`, `service-manager`, `uac`, `install`, `program`, `service`, `unit`, `linger`, `state`,
`credential`, `clis`, `chrome`, `display`, `awake`, `git`, `handoff`, `account`, `accounts`, `records`,
`supervisor`, `gate-state`, `gate-hidden`, `gate-rights`, `gate-process`, `session`, `log`, `sandbox`,
`sip`, `background-items`, `node-token`, `process-protection`) with a `state` that is `ok`, `failed`,
`not-checked` or `needs-admin`, in the order the computer ran them. A line holds no path, name, address,
version or text, and the tunnel, update and server checks are not in it (the server knows those itself).
The server reads it from the computer over the tunnel (`GET /doctor`, one more route of the computer's closed
API, answering at most 4 KiB) when the computer connects, every 15 minutes while it stays connected and
when the person asks below, and keeps the latest per computer with the time it was read (`read_at`);
`stale` is true when that time is more than 30 minutes old. A reply with a check or state outside the lists, a
repeated check, an unknown field or more than 4 KiB is refused whole and the last report stays. The
report is the owner's alone, in the same list as the computer; the row ends when the computer is removed.

### `POST /api/me/nodes/{node}/doctor`

Reads the computer's doctor now and answers the stored report, `{"read_at", "stale", "checks"}` as above.
The owner's own computer only: another person's, an unknown one and a removed one are the same `404
node_not_found`. A computer that is not connected is `409 node_offline`, one that answers with
something outside the closed lists or no report (an older program) is `502 node_doctor_unavailable`, and
more than six calls a minute per computer are `429`. Nothing is written but the report.

### `POST /api/me/nodes/{node}/confirm`

`{"password": "…", "code": "…", "workspaces": [1]}` confirms a pending node and grants it exactly those
workspaces (none is allowed), each one the caller is a member of, all or nothing, after asking again
as [above](#paired-computers). The body is a JSON object of at most 16 KiB: anything else,
`null` included, is `400 invalid_json` and confirms nothing. `204`. A second confirm, an expired
pending node or a duplicate id is `404`. A workspace where the admins turned computers off is
`409 nodes_off` to a member of it and changes nothing.

### `PUT /api/me/nodes/{node}/workspaces`

`{"workspaces": [1, 4], "password": "…", "code": "…"}` replaces the set of workspaces a **confirmed** node
may serve. The list must be present: a missing or `null` `workspaces`, an unknown field, a body over
16 KiB and a body that is not an object are `400 invalid_json` and change nothing, while `[]`
deliberately clears the set.

A request that **adds** a workspace the node does not serve yet asks again as
[above](#paired-computers): `password`, and `code` when the account has two-factor login. The check,
the use of the code and the whole change (the removals of the same request too) are one transaction, so
a refusal of any kind changes nothing and records no audit event. A request that only removes
workspaces, or sets the same set, needs neither field; if it carries them they are ignored, not
checked and not counted against the limits, and no second-step code is used. Whether a request adds is
decided on the node's grants as they are inside the write: if they changed since the request was read
and it now adds without having asked, it is `400 current_password_required` and nothing is written.

A workspace where the admins turned computers off is `409 nodes_off` to a member of it, also for a set
that the request read as only removing or keeping when the switch went off before it was written; nothing
changes and no second-step code is used.

A duplicate id is `404` before any password is checked. A workspace the caller is not a member of (an id
that is zero or negative included) is `404` too, and then nothing changed (for an addition, after the
password was checked). A removed or foreign node is `404` before the body is read, and a pending one right after it, before any
password is checked. A request
that was read as an addition and is, by the time it is written, not one (another tab granted the
workspace meanwhile) was still asked for its credentials, and a correct second-step code it carried is
used. An account that is disabled or being deleted has no session, so it gets `401`
before it reaches this route. Each workspace that was added or removed records
`node_workspaces_changed` in the same transaction; setting the same set again records nothing. `204`.

### `GET /api/me/nodes/{node}/activity`

What one of the caller's confirmed computers is doing now, asked of the computer for this request and
stored nowhere. Settings → Computers reads it every 10 seconds while its tab is visible.

```json
{ "state": "reported", "report": {
  "paused": false, "refuses": false, "app": true, "version": "1.4.0", "running": [
    { "kind": "turn", "name": "claude", "since": "2026-12-09T00:18:00Z" } ] } }
```

| `state` | Meaning |
|---|---|
| `reported` | the computer answered, and `report` is what it said |
| `not_reported` | its version of taskto has no such route (it answered `404`) |
| `offline` | it isn't connected; this is not an error |
| `unanswered` | it is connected, but gave no valid answer within 5 seconds |

`report` is `null` in every state but `reported`, so a computer that said nothing never reads as idle.
`paused` can be changed only at the computer ([desktop-app.md](desktop-app.md#pause-and-running-work)). It is
`false` on a computer that refuses new work with `node_account_unsafe` and isn't paused too: `refuses` is
`true` there, and `false` also for an older computer, which doesn't say.
`app` says whether the desktop app runs the node, and `version` is the node's. `running` has at most 32
items and is never `null`: `kind` is `turn`, `job`, `sign_in`, `terminal` or `browser`, `name` is the CLI,
the kind of terminal or the browser (empty for a job), and `since` is `null` when the start isn't known.
No prompt, title, command or path is in it. Another person's computer is `404 not_found`; the caller's
own that is pending or serves no workspace is `404 node_not_found`.

### `GET /api/me/nodes/{node}/folders`

The folders of one of the caller's confirmed computers, for the person's own Settings. The list is
the shared ones the server keeps (`node_folders`) merged with what the computer reports now, so a
folder the person added on the computer with `taskto node folder add` shows as `offered` until they
share it here, and a shared one the computer no longer has shows as `missing`.

```json
{ "online": true, "folders": [
  { "id": "0123456789abcdef", "label": "Notes", "write": false, "state": "shared" } ] }
```

`id` is the one the computer made; the server never knows or sends a path. `write` is the mode the
person chose on the computer (an `offered` folder shows the computer's own mode), and `state` is
`shared`, `offered` or `missing`. While the computer is not connected (`online` false), only the
shared ones are listed, as `missing` is not decided without an answer. The list is never `null`.
Never another person's computer: a pending, removed or foreign one is `404 node_not_found`.

### `POST /api/me/nodes/{node}/folders`

`{"folder": "0123456789abcdef", "write": false, "password": "…", "code": "…"}` shares one folder the
computer offers with the person's agents, asking again as [above](#paired-computers). `write` is
required and is the mode the person was shown and confirmed: when the computer offers the folder
in the other mode now, nothing is shared and the answer is `409 node_folder_changed`. The folder
must be in the computer's own list at this moment, else `404 node_folder_not_found` (a computer
that isn't connected is `409 node_offline`). Sharing the same folder again changes nothing but the
label and mode, which are read from the computer. The check, the use of a code and the change are one
transaction with the audit event `node_folder_shared` (only `writable`, never the label, id or
path); a refusal records none. `204`.

### `DELETE /api/me/nodes/{node}/folders/{folder}`

Stops sharing a folder; it needs no password. The agent's next call is refused, also one already
started on a connection that was open (the server checks the row before every request to the
computer), and a file that was being written is not published after the answer: the request
returns once a write that was already being published has finished. A folder shared again later is
a new share, which a transfer begun under the old one never continues under. Audited as `node_folder_unshared` in the same transaction. `204`; a folder that isn't
shared is `404 node_folder_not_found`. Removing the computer, or its workspace grant, drops its
shared folders too.

### `GET /api/me/nodes/{node}/terminals`

The state of [terminals on this computer](paired-computers.md#a-terminal-on-the-computer), and the
open ones. This route and the four below take a browser session only, are `no-store`, and answer
`404 not_found` for a computer that isn't the caller's own.

```json
{ "enabled": true, "on": true, "computer": "on", "password_needed": false, "terminals": [
  { "id": "…", "kind": "shell", "folder": "home", "account": "", "opened_at": "2026-12-22T10:00:00Z", "attachable": true } ] }
```

`enabled` is the operator's `-computer-terminals`, `on` is the person's switch in Settings, and
`computer` is what the computer itself says now: `on`, `off`, `offline`, `unsupported` (a program
with no terminals) or `unknown` (no answer the server accepts, or the operator's switch is off, when
it isn't asked). `password_needed` says that the next `POST` must carry the password. `folder` is
`home` or the id of a folder of [the computer's list](#get-apimenodesnodefolders). For a `kind` of
`sign_in` it is empty and `account` is the coding agent account it signs in to. `attachable` is
false for a terminal that another login of the same person opened: it can be ended, not attached to.

### `PUT /api/me/nodes/{node}/terminal`

`{"on": true, "password": "…", "code": "…"}` turns the terminal on for this computer, asking again as
[above](#paired-computers). `{"on": false}` needs no password: the switch is off first, then every
open terminal of the computer is asked to end before the answer, waiting at most 15 seconds. Each change is audited as
`node_terminal_changed` (`on`) in its transaction; setting what is already set records nothing.
Turning it on is `403 node_terminal_server_off` while the operator's switch is off; turning it off
always works. `204`.

### `POST /api/me/nodes/{node}/terminals`

`{"kind": "shell", "folder": "home", "cols": 120, "rows": 40, "password": "…", "code": "…"}` opens one.
`folder` is `home` or a folder id, never a path; `cols` and `rows` are 1 to 1000; anything else is
`400 bad_request`. The password, and the code with two-factor login, are needed for the first
terminal of this login on this computer, and refused as [above](#paired-computers) when missing or
wrong. That a login gave it is kept in memory only, so a restarted server asks once more.
`201 {"id": "…"}`. The refusals are the `node_terminal_*` codes and `409 node_offline`. The event
`node_terminal_opened` is committed before the request leaves for the computer, so a refusal by the
computer after that also records a `node_terminal_ended`.

`{"kind": "sign_in", "account": "codex-2", "cols": 120, "rows": 40, "password": "…"}` opens the
[sign-in](paired-computers.md#signing-in-in-a-terminal) of a coding agent account in place of a shell.
`account` is a handle of [your CLI accounts](#get-apimecli-accounts), of Claude Code, Codex or Grok
Build only, and there is no `folder`; anything else is `400 bad_request`. It needs everything a shell
needs, and counts as one. An account that is saved on another computer or on the server is
`409 cli_account_elsewhere`, and with coding agents off on the server it is `409 cli_workers_off`.
When it ends, however it ends, the server asks the CLI's own status on that computer, as
[Check again](#post-apimecli-accountsaccountcheck) does. Only a yes connects the account, or saves one that
was never connected.

### `DELETE /api/me/nodes/{node}/terminals/{terminal}`

Ends a terminal of the caller's on this computer, from any of their logins, with everything it
started. `204`, or `404 node_terminal_not_found`.

### `GET /api/me/nodes/{node}/terminals/{terminal}/live`

A WebSocket that attaches to an open terminal. It opens none. The `Origin` must be the server's own,
else `403 cross_origin`. Every message is a JSON object. The page's first one, within 15 seconds, is
`{"op": "attach", "after": 0, "cols": 120, "rows": 40}`, where `after` is the last byte it has; then
`{"op": "input", "data": "…"}` (at most 32 KiB), `{"op": "resize", "cols": 1, "rows": 1}` and
`{"op": "close"}`. The server sends:

| `type` | |
|---|---|
| `ready` | attached, with the `id` |
| `output` | `data` in base64, and `start`, its absolute byte offset. A `start` past the last byte the page has means output was dropped |
| `ended` | with a closed `reason`, the last message |
| `gone` | no such terminal for this login, another login's included |

Closing the page detaches and the shell goes on. Attaching again detaches the page before. `reason` is one of `exited`, `closed`,
`idle`, `expired`, `lost`, `off`, `lease`, `no_grant`, `removed`, `signed_out`, `turned_off`,
`access_lost`, `another_account`, `server_stopped`, `not_started`, `unconfirmed` and `failed`.

### `PATCH /api/me/nodes/{node}`

`{"name": "desk"}` renames a pending (not expired) or confirmed node, one that is not removed. The name is
trimmed, 1 to 200 bytes, valid text with no control character, no U+FFFD replacement character (what
JSON decoding makes of bytes that are not valid UTF-8) and no pairing code in it in any case; else
`400 node_name_invalid`. Only the name changes, and nothing is audited, since a name changes no
access. `204`. A body over 4 KiB is `400 invalid_json`.

### `DELETE /api/me/nodes/{node}`

Rejects a pending node or removes a confirmed one: its credential is refused from then on, and
its workspaces are dropped. `204`. The node's id is never given again.

### `POST /node/pair`

Outside `/api`, with no session and no cookie. The computer sends the code with its name, OS and
version (`{"code", "name", "os", "version", "protocol", "arch"}` and optionally `"install"`, `"user"` or `"protected"`, which is `protected` when absent; any other value is refused, a JSON object of at most 4 KiB: anything
else is `400 invalid_json`; the name is 1 to 200 bytes, the OS and the version at most 100 bytes each)
and gets, once, its
node id, a 256-bit credential and a three-word check phrase:

```json
{ "node_id": 3, "user_id": 7, "identity": "0123456789abcdef0123456789abcdef", "credential": "...", "phrase": "amber river stone" }
```

`user_id` and `identity` are the account the code was made for (its user number and its CLI
identity, 32 lowercase hexadecimal characters). The gate keeps them with the credential, and the
computer's node serves a request only when it carries that identity (`X-Taskto-Identity`). Neither
is secret, and neither is ever sent again by `POST /node/connect` or `GET /node/tunnel`.

The server keeps only keyed hashes of the code and of the credential. The reply is `no-store`. The
node is **pending** until its owner confirms it in the web app: a pending node's credential is
refused. A request that carries an `Origin` header (a browser, not a computer) is refused
before it is counted, even when the header is empty. Every other request is counted per client address
(per `/64` for IPv6), 10 every 10 minutes; past that, `429`, whatever the body. Every refusal (unknown,
used or expired code, a disabled or being-deleted owner, a name, OS or version that holds a pairing code (any, in its eight-group shape), a
name, OS or version past its limit) is the same `404 not_found`.

### `POST /node/connect`

Outside `/api`, from the gate, with `Authorization: Bearer <credential>` (exactly one header; a
session cookie or an access token can't stand in) and a JSON body `{"protocol": 1, "version": "…"}`
(`Content-Type: application/json`, at most 4 KiB, no other field: a body that is another media
type, larger, not a JSON object or with another field is `400 invalid_json`; a field left out is its
zero value, so a missing `protocol` is `426 node_protocol`). It reserves the computer's one
tunnel and answers `201` with `{"ticket": "…"}`, which only the `GET /node/tunnel` below can use, within
30 seconds. A request with an `Origin` header is refused before it is counted. The two tunnel routes
share one count per client address (per `/64` for IPv6), 120 a minute, apart from `/node/pair`'s own;
past that, `429 bad_request` (a body that is not sent within 10 seconds ends the request). A connect that read the database before a loss of its person or of that computer, even one given back since, is the plain `404`, said before any `409` for a tunnel that answers (see [the loss counts](paired-computers.md#authentication-and-revocation)). Every refusal of the credential
that does not come from a node row the credential names is the same `404 not_found` (a credential
that matches no row, a malformed or repeated `Authorization`, a pending computer of an account that is disabled or being deleted, a computer whose
account identity is not its owner's, a request with an `Origin`), **before** the protocol or a busy
tunnel is said. A credential that does name a row, of a computer that is not live, is told apart
by a `403` with the usual error envelope, in this order: a removed computer (or a pending one that
was rejected) is `node_revoked`, a confirmed one whose owner is disabled or has asked to be deleted
is `nodes_disabled`, and one that is pending or serves no workspace is `node_no_workspaces`. Only this route says
so (`GET /node/tunnel` and the rest keep the one `404`), the answer is read once from the row as it is
at that moment (a computer that became live in between gets the `404` and connects on its next
try), and it ends with the row (a purged account's or a pruned pending row is the `404`). Nothing
is written. The gate stops dialling on `node_revoked`, tells its node to stop what it runs (the answer must be the exact envelope: one JSON object of `error`, `code` and optionally `params`, with no field twice and none in another case) and keeps trying on the other two; an older
gate retries all three, and a newer gate retries an older server's `404`. A loss of access after the credential was
accepted stays the answer it was: the `404` when it comes between the reservation and the answer,
and, when the computer is removed while the probe of its old tunnel is still answering, the
`409 node_tunnel_busy` that probe gives (the removal closes that tunnel right after). Then `426 node_protocol` for another protocol number, `409 node_tunnel_busy` when the computer already
has a live or half-made tunnel (see [paired-computers.md](paired-computers.md#the-tunnel)), and also
for a computer with no tunnel while the server already holds 1024 reservations (a tunnel that does
not answer can still be replaced), `503` while the server shuts down. It records the connection's time and address.

### `GET /node/tunnel`

Outside `/api`, with the same bearer credential, `X-Taskto-Tunnel-Ticket: <ticket>` and an
HTTP/1.1 WebSocket upgrade. The `Origin` header may be absent or empty, never a value. It joins
the connection the `POST` reserved and writes nothing to the database or the registry apart from
filling that slot; a missing, wrong, expired, spent or another computer's ticket is `404`, and a
request that is no WebSocket upgrade is `400` (a plain-text answer to an HTTP/1.1 request, and `400 bad_request` for a connection that cannot be upgraded, such as HTTP/2) and leaves the ticket usable. The route shares the
count of the `POST` above (`429 bad_request` past it) and refuses a request with an `Origin` value
before it is counted; at most 64 upgrades are handed over at a time, and one more is
`429 bad_request`, before its ticket is looked at and leaving it usable; `503` while the server
shuts down. The WebSocket carries binary
frames of at most 32 KiB holding one HTTP/2 connection with the server as its client; the server
asks `GET /health` of the computer, with the computer's own `X-Taskto-Identity` on every request it makes (the node answers `404` to a request without exactly that one value), which answers exactly seven keys, all present and none null:
`protocol` (1), `version`, `os` and `arch` (text of at most 64 bytes, `version` not empty), `boot` (the
node process's boot id, 1 to 64 letters, digits, `_` or `-`), `clis` (an object keyed by `claude`, `codex` and
`grok`, each `{"found": bool, "version": "…"}` with `version` at most 64 bytes and only for a CLI that
answered `--version`) and `allow_unprompted` (bool); nothing else, at most 4 KiB, within five seconds, and
the tunnel is dropped otherwise (an older node build that answers four keys is dropped until it is
updated).

### `POST /node/mcp`

Outside `/api`, for the tools of a CLI turn that runs on a person's computer. It needs the computer's
bearer credential and `X-Taskto-Tools-Token: <token>`, exactly one of each; the token is the one the
server sealed for the turn when it started it (a kind of its own, never accepted at `/cli-mcp`, and a
server turn's token is never accepted here). The route exists only where the operator's
`-paired-computers` is on (without it a `POST` is the server's `405`; a `GET` is always the web app's
page, which answers `200` for any path it does not know), and until the server gives it tools to
serve, every request that passes the client's limit is the `404` below.

- A request is `404` with one JSON reply, `{"error":"not found","code":"not_found"}`, the same body and
  headers every time, so nothing says why, when the `Origin` header is present, the credential is
  missing, unknown or of a computer that was removed, the token header is missing, repeated, empty, too
  long or not made of token characters, the token is not the server's, is another computer's, is past
  the turn's deadline, or its turn is not open any more, or there are no tools to serve yet. The
  `Origin` check comes first; then a client address that sends more than 600 requests in a minute gets
  `429 bad_request`, before the credential is looked at, and a computer with eight calls in flight gets
  `429 bad_request` for the ninth. A body over the limit or a message the route does not know is
  `400 bad_request`. The request is read within 30 seconds. A call's context ends after two minutes
  or when the client goes away, whichever is first: a tool that waits on its context stops then, and a
  write that is already inside the knowledge base finishes and keeps its slot until it does.
  `tools/list` comes in pages of six, with `nextCursor`, so that each reply is smaller than the
  relay's limit of 32 KiB.
- The body is one JSON-RPC message (no batch, no duplicate key at any depth, a closed list of methods:
  `initialize`, `notifications/initialized`, `ping`, `tools/list` and `tools/call`). The tools are the
  ones that make sense on a computer: those a turn on the server has, without `search_conversations`,
  `routine_notify` and the browser's.
- Every call is admitted again when it is dispatched, from the database: the turn's row is open and
  before its deadline, its nonce is the token's, the account is still the one the turn started on, the
  person is still who it names, and the conversation is still theirs, active and not shared. A call of
  a read-only tool runs as the conversation's owner. A call of any other tool runs only when the
  conversation's `cli_permissions` is `allow_all`; otherwise it does not run: the server stores a
  question for the conversation's owner (`node_tool_approvals`), and the call answers `409` with the
  tool result `node_tool_approval_required` whose `structuredContent` is
  `{"code": "node_tool_approval_required", "approval": "na_<32 hex>"}` (until the server serves
  approvals, which a later part switches on, no question is stored and `approval` is absent). The owner sees the question in
  `GET …/conversations/{conversation}/cli-permissions` beside the others and answers it with
  `POST …/cli-permissions/{id}` (the conversation's owner only; ids that start `na_` are the
  server's and never reach a worker or a computer).
  The decision is made when the call is dispatched and again at the last point before the tool
  changes anything (for a document, right before the knowledge base is written, after the lookups),
  where the spaces the call names must also still be the ones that were approved:
  a change that the owner has stopped allowing since, by taking the turn back, ending it, sharing the
  conversation, or setting it to ask when no approval was given for the call, is refused with
  `node_tool_approval_refused` and nothing is written. A write that is already inside the knowledge
  base when that happens finishes, as for a turn on the server, and the next call is refused.
- The same call sent again with exactly one `X-Taskto-Approval: na_<32 hex>` header runs only when
  that question was allowed, has not expired or been used, is for this turn, tool and arguments
  (and the spaces they name, as they were), and the turn is still open: one statement marks it used
  before the tool runs, so an Allow runs a call at most once. A header with a call of a read-only tool
  changes nothing. A call that carries an approval needs it even when the conversation allows
  everything now. A header that is repeated, malformed, or on another method is `400`. Anything not
  valid is the tool result `node_tool_approval_refused`, and nothing runs.
- The server reads the arguments as one canonical JSON text (keys sorted, numbers as written) and hands
  that same text to the tool, so what was approved is what runs.
- A call at this endpoint is a computer's: a space whose admins turned off offline downloads is refused
  with the tool result `space_kept_off_computers` (`403` as an API error) by every tool that reads or
  writes a space, and is left out of `list_spaces`, `list_skills` and the searches that span spaces. The
  setting is read on every call, so turning it off or on takes effect at the next one. A person who can't
  read the space still gets `not found`. `/mcp` and the server's and CLI worker's tools are not affected.

### `POST /node/mcp/approvals/{id}`

The state of one question, for the relay: the same credential and `X-Taskto-Tools-Token` as `POST
/node/mcp`, the same refusals (`404` for all of them, which include an id that is not `na_` and 32
lowercase hex, an id of another turn or person, and one the server doesn't have), the same limits
(per address, and eight calls in flight per computer, shared with `/node/mcp`). The body is empty.
The reply is `{"state": "pending" | "allowed" | "denied" | "used" | "expired"}`, read in one statement
with the turn's own admission, and changes nothing. A question lasts 20 minutes or until the turn's
deadline; it is deleted when its turn ends, and the next question of that person deletes the rows that expired more than an hour before.

## Agent browser

Each user's own browsers, which the agent uses for them ([agent-browser.md](agent-browser.md)):

- `personal`, with their logins kept, and a live view;
- `testing`, clean and headless.

Every route is the signed-in user's own (a session, not an access token) and acts on their
browsers only: no path names a user. Without a session, a route answers `401`.

The browser is off unless the server runs with `-browser`. It runs where the CLI workers do,
so it follows their rule ([CLI accounts](#cli-accounts)): with it off, or in local mode on a
server with more than one user, the status says why, and the other routes answer `409`. So do they
(`browser_account_closing`) for an account whose deletion is being purged.

### `GET /api/me/browser`

```json
{"enabled": true, "browsers": {
  "personal": {"available": true, "running": true, "live": false, "stops_at": "2026-11-19T15:15:00Z",
               "tabs": [{"id": "6F2B…", "title": "Inbox", "url": "https://mail.example.com/", "agent": true}]},
  "testing": {"available": true, "running": false, "live": false}
}}
```

- `enabled` is false, with a `reason`, when the browser can't be used now, and its code in
  `reason_code` (one of the `browser_…` [error codes](#error-codes)), for the web app to show it
  translated.
- `available` says whether the browser's programs are installed.
- `live` says a live view is open.
- `stops_at` is when an unused browser stops; it is absent while a live view is open.
- `agent` marks the tabs the agent opened, which are the only ones it may close.
- `location` says where the browser runs, when the server has paired computers on: `{"kind": "server", "online": false}`,
  or `{"kind": "computer", "node_id": 3, "name": "desk", "online": false}` for a computer the person
  chose. `gone` (sent only when true) is true once that computer was removed or no longer belongs to the person's
  account; the choice is kept, the status is `enabled: false` with `reason_code` `browser_node_gone`, and
  nothing moves to the server. While a computer is chosen, `start`, `stop`, the status and the agent's
  browser tools go to that computer through its tunnel and to nothing else: the server's browsers are
  never asked, and a computer that is offline (`browser_node_offline`), removed (`browser_node_gone`), no
  longer serving the conversation's workspace (`node_workspace_removed`) or no longer the person's choice
  never falls back to them (this holds once the server is given the paired-computer service; without it a saved choice reads as the server). The status contacts a computer only when it is online, once, and gives each
  browser's `reason` (`no_chrome` or `no_display`, only for an unavailable browser; a `no_chrome` may carry a `detail`, one word of a closed list that says why the node's search for a Chrome failed: `not_found`, `not_absolute`, `not_a_program`, `writable`, `foreign_owner`, `in_working_directory`, `unreadable` or `not_signed` (macOS: the application is not Google's signed Chrome), never a path or text from the computer, and the web app translates each; the status is
  `enabled: false` with `reason_code` `browser_no_display` or `browser_not_installed` when neither works).
  The live view answers `409 browser_on_computer` before anything else is done. When the server's own
  `-browser` is off the operator's switch comes first and they answer `browser_off`. The choice is read
  from the database on every call, and again before the call is sent and when its reply arrives: a reply
  that arrives after the choice changed is dropped (`browser_location_changed`), after the computer's access
  to the workspace was removed (`node_workspace_removed`), or after its tunnel was replaced or closed
  (`browser_node_offline`). A call that waits for a free slot of the tunnel is checked again just before its body is sent, and when the
  selection changed meanwhile it is not acted on and ends with the code of the change (the status, which has no body, is
  only read, and its reply is dropped the same way). A computer's replies are checked (one JSON value, known fields, at most 64
  tabs, text cleaned, a non-web tab shown by its scheme only) and its error text is never passed on.

### `PUT /api/me/browser/location`

`{"node_id": 3, "password": "…", "code": "…"}` runs the person's agent browser on their own paired
computer, and `{"node_id": null}` runs it on the server again. The body is at most 16 KiB and is one
JSON object with exactly one `node_id` key, a positive whole number or `null`; an unknown, duplicate or
missing key, a fraction, a string, trailing data, or a `password` or `code` with `null` is
`400 invalid_json`. It takes a session (an access token is `403 token_refused`) and is CSRF-guarded.

- Choosing a computer asks for the current password again, and the second-step code when the account
  has one, like [adding a workspace to a computer](#put-apimenodesnodeworkspaces)
  (`400 current_password_required`, `403 wrong_password`, `403 wrong_two_factor_code`). The computer
  must be the caller's own, confirmed, not removed and serving at least one workspace: another person's
  computer, a pending or removed one and one that doesn't exist are all `404 node_not_found`, before
  the password is looked at, and the check is made again inside the transaction that writes the choice.
- Choosing the server asks nothing and never contacts the computer it leaves, which may be offline or
  removed.
- The reply is the status, as `GET` gives it, except that it never contacts the computer (`browsers` is
  empty). Choosing the computer that is already chosen changes and records nothing and asks nothing.
- The change is audited as `browser_location_changed` in the same transaction, with the computer it
  concerns (the new one, or the one left) as the `node` target and `on_computer` yes or no.
- Removing a computer never moves the choice back to the server: it stays, and the status says `gone`.

### `PUT /api/me/browser/route`

`{"node_id": 3, "password": "…", "code": "…"}` sends the person's **server-side personal browser's**
traffic out through the home connection of their own paired computer, and `{"node_id": null}` goes back
to the server's address. It exists only when the server has paired computers on and the agent browser
runs in the CLI worker's container mode. The body is the one of `PUT …/location` (16 KiB, exactly one
`node_id` key, a positive whole number or `null`, `password` and `code` text or absent and never
`null`, otherwise `400 invalid_json`), a session is needed
(an access token is `403 token_refused`) and it is CSRF-guarded. The testing browser is never routed.
The endpoint is served only when the operator runs `-paired-computers` and `-browser` together; without
them it answers like any unknown route, and a person's saved choice is still enforced (with `-browser` on and
`-paired-computers` off their browser refuses to start with `503 browser_route_unavailable`; with `-browser`
off the operator's switch comes first and a start is `409 browser_off`). With the container worker and a `unix:`
`-cli-proxy-listen` the server also serves `home.sock` beside the proxy's socket; without them
enabling is `503 browser_route_unavailable` and nothing changes. A computer that does not report the
home connection (an older `taskto node`, or one with no home connection file's directory) makes a
start of the routed browser `503 browser_route_unavailable`; a browser never starts direct for it.

- Turning it on asks for the current password again, and the second-step code when the account has
  one (`400 current_password_required`, `403 wrong_password`, `403 wrong_two_factor_code`). The
  computer must be the caller's own, confirmed, not removed and serving at least one workspace: another
  person's, a pending or removed one and one that doesn't exist are all `404 node_not_found`, before
  the password is looked at. Before anything changes the server checks that the worker can route
  (`503 browser_route_unavailable` otherwise, nothing changed). The same answer, with nothing changed, when
  the server isn't serving the home connection's socket or the computer is online and doesn't report the
  home connection; a computer that is offline can be chosen, and starts say it is offline until it is back.
- When it is on, the personal browser is stopped and started again with the route on its next use, and
  a person who chose a computer never gets a browser that connects from the server's address: a computer
  that was removed is `409 browser_route_node_gone` and one that is offline is
  `503 browser_route_node_offline`, on `start`, a tool and the live view's start of a browser, until the
  person chooses this server or another computer. If the stop after the change fails, the choice is
  put back as it was (no computer, or the one chosen before) and the answer is
  `503 browser_route_unavailable`. When the computer chosen before can no longer be chosen (it was
  removed or left its last workspace), the new choice stands and the answer is the status: the
  browser that would not stop is replaced at the next start, and the person is never sent direct.
- Turning it off asks nothing and needs only the database: it works with the worker and the computer
  down; the grant is revoked and the browser stopped after the change. It is made only while the
  request's own session is still signed in, checked in the same transaction (`401 not_logged_in`
  otherwise, nothing changed).
- The reply is the status, with `route`. Choosing the computer already chosen changes and records
  nothing and asks nothing.
- The change is audited as `browser_route_changed` in the same transaction, with the computer it
  concerns as the `node` target and `routed` yes or no. One person has one routed computer: choosing
  another replaces it.

`GET /api/me/browser` gains `route` when the route is wired: `{"state": "direct" | "routed" | "offline" | "gone",
"node_id": 3, "name": "desk", "available": true}`. `available` says a routed browser can be started now:
the CLI worker can route, the server serves the home connection's socket and, when the chosen computer
is online, it reports the home connection (an older `taskto node`, or one with no home connection
directory, doesn't). It is about this server and the worker, and about the computer's report only while
it is online: a computer that is offline or gone leaves `available` as it is and shows in `state` (`offline`,
`gone`), where starts say `browser_route_node_offline` or `browser_route_node_gone`. No secret, grant, address or
host is in it, and reading it writes nothing and makes no account on the worker. `POST …/start` answers
with the same `route`.

### `POST /api/me/browser/start`

`{"browser": "personal"}` (the default) or `"testing"`. Starts the browser if it isn't running,
and answers like `GET`. It answers `503` when the browser isn't installed, or when too many
browsers are running on the server.

Both start and stop take an optional `"where"`, the place the person was looking at when they
asked: `{"kind": "server"}` or `{"kind": "computer", "node_id": 3}`. When the browser's current
place isn't that one (it was moved in another tab, say), nothing is started or stopped and the
answer is `409 browser_location_changed`. Without `"where"`, the current place is acted on.

### `POST /api/me/browser/stop`

`{"browser": "personal"}` or `"testing"`, and the optional `"where"` above. Stops it, and answers
`204`. The personal profile is kept; the testing one is deleted.

### `GET /api/me/browser/live`

The personal browser's live view: a WebSocket (subprotocol `binary`, if asked) that carries
its display over RFB (VNC) both ways, for noVNC in the page.

- The upgrade is a `GET`, which the CSRF guard doesn't cover, and a browser sends cookies with
  a WebSocket to another site. So the request must come from this server's own pages:
  `Sec-Fetch-Site: same-origin`, or, without it, an `Origin` whose host is this server's.
  Anything else is refused with `403`.
- The browser must be running (start it first); if it isn't, the route answers `409`.
- At most 4 live views of one browser are open at once; another answers `429`.
- While the view is open, the browser doesn't stop for being idle.

## Conversations

A conversation with the agent belongs to one user in one workspace and is **private to
them** until they share it: nobody else sees it, admins included. Every route below answers
`404` unless the caller owns the conversation, or its owner has [shared it](#sharing-a-conversation)
with them, and the caller is a member of its workspace now, the same as for one that doesn't
exist; a member who leaves the workspace loses access to their conversations there, and gets
them back on rejoining. (Conversations aren't in spaces.) The same goes for a conversation
shared with the caller while its owner has left the workspace or is disabled.

The agent runtime (`-agent`) keeps the conversations' content; the server keeps who owns
which. Routes that reach the agent runtime answer `503` while it is off (`the agent runtime
is off: start the server with -agent`) and, with `Retry-After`, when it isn't ready within a
few seconds (starting, or restarting after a crash). Listing, reading, renaming and archiving
need only the database.

A conversation whose content the agent runtime no longer has (its data was wiped, or
restored apart from the server's) answers `410` (`the agent runtime no longer has this
conversation's content`) on those routes. The server logs it, and an operator can remove it
([install.md](install.md#conversations-out-of-step-with-the-agent-runtime)).

A conversation as the API shows it:

```json
{"id": 7, "workspace_id": 1, "title": "Plans", "archived_at": null, "created_at": "…", "updated_at": "…", "cli_permissions": "ask", "origin": null,
 "role": "owner", "owner": {"id": 3, "name": "Ana"}}
```

- `role`: the caller's: `owner`, or `viewer` for one shared with them to read. `owner` is the
  person whose conversation it is.

- `title`: up to 200 printable characters, trimmed; may be empty.
- `archived_at`: when the owner archived it, or `null`. An archived conversation can be read
  and streamed, but not sent to or switched to another model (`409`) until it is unarchived.
- `updated_at`: the last rename, archive or message.
- `origin`: `null` for a conversation someone started themselves; for one the server
  started, its kind is `app`, `routine` or `child` (opened by another conversation), with the
  relevant space, app or routine IDs. The parent and deduplication key stay private.
- `cli_permissions`: on a CLI worker, `ask` (the default: the CLI asks the owner before it
  runs a command, edits a file or fetches a page) or `allow_all` (nothing asks). See
  [Permission questions](#permission-questions) and [agent-safety.md](agent-safety.md).
- `effort`: how hard a model that reasons thinks in this conversation, `"low"`, `"medium"` or
  `"high"`, or `null` (the default: the engine's own). The owner sets it, like the model, and it
  applies from the next turn; it is read when a message is admitted, so a change made after that
  affects only the turn after. One limit of that: a CLI worker reads it again when its CLI is
  started, which is also when an account switch carries a reply on to another account, so a
  change made in between reaches the rest of that reply. In the agent runtime a reply keeps the
  level it started with: a message sent while it runs carries the new level, which the runtime
  holds and applies when that reply has answered, before the next one starts (a reply that failed or was stopped leaves it for the next message sent while idle). It is a model
  setting, not a permission: it changes nothing a CLI may run, writes no audit event, and is
  never put in a CLI's environment. For the agent
  runtime it is the reasoning effort sent to a provider that accepts one; for Claude Code it is
  the CLI's `--effort`, for Grok Build its `--effort` too and for Codex `-c model_reasoning_effort`, on a local, a container and a
  paired computer's turn alike. A CLI with no such control (OpenCode) ignores it.
- `id` is the server's, not the agent runtime's (which the API never shows): a board card
  links a conversation by this `id`, as a string, and only its owner can add the link
  ([Cards](#cards)).

A **model** is `{"provider": "ws1-gateway", "model_id": "some-model"}`, one of those
`GET /api/workspaces/{workspace}/models` lists. A choice passes the rule in
[agent-providers.md](agent-providers.md#provider-ids-and-who-may-use-them): someone else's
personal provider, or another workspace's, is refused with `400 unknown model`, exactly like
a model that doesn't exist, so the answer doesn't reveal whose accounts exist.

On creation, a model change or a continuation, a CLI model may also have an `account`.
Pass the connected personal account's opaque `selection` from `GET /api/me/cli-accounts`.
Explicit selection keeps the turn on that account even if automatic switching is enabled.
Omitting it uses the normal account rules. A selection belongs to one owner, CLI and slot
generation. A moved or replaced account, an unavailable login or a workspace that requires
shared accounts refuses the selection with `409 model_unavailable`. Dispatch checks again.
A message that starts with a mention of a model of the same CLI keeps the saved account; a mention
of another CLI clears it. A continuation that fails stays a failed reply, so it can be continued again.
Only the owner gets `account` and, when available, `last_account` on the conversation's
`GET …/model`. The latter identifies the last personal session on this CLI.
A manual continuation still needs the last reply's `after_entry`. It keeps the conversation
history and starts a fresh CLI session when the account changes. An exhausted CLI reports
a failed reply so the owner can make this choice.

A conversation on a **CLI worker** (`cli-claude`, `cli-codex`, `cli-grok`) runs each turn on that
CLI with the conversation owner's own login (`/api/me/cli-accounts`), never anyone else's: the
CLI's work streams in as the output of a `cli_turn` tool call, and its answer is the
assistant's message. The CLI session carries on from turn to turn; a conversation that moves
to a CLI from another model or CLI hands it the conversation so far. Without a connected
account the answer says so. When the login has expired, the tool's output says so (`⚠ … needs
you to sign in again`), the account turns `reconnect`, and the turn waits: once the owner signs
in again, it goes on by itself. A turn that a restart interrupted resumes with a `⟲` line.
When the CLI asks permission, the output shows `? Claude Code asks to use Bash: …`, then
`✓ allowed` or `✗ not allowed (…)` once the owner answers ([Permission
questions](#permission-questions)).

### `GET /api/workspaces/{workspace}/conversations`

The caller's conversations in the workspace, most recently updated first:
`{"conversations": [ … ]}`. Archived ones are left out; `?archived=true` lists only those.
A conversation of the caller's with no message yet is left out too, until it has a message, a
title or someone it is shared with: pressing the microphone or attaching a file in a new
conversation creates one, and the ones a reload leaves behind do not pile up in the list. The
server removes none of them, and a conversation left out still opens from its link. A message
makes it appear as soon as the server accepts it, before the agent has answered. The archived
list and `?shared=true` are not filtered this way.
`?shared=true` lists instead the conversations other people have [shared](#sharing-a-conversation)
with the caller (their `role` is `viewer` or `participant`, with archived ones left out the same way), leaving out
those whose owner has left the workspace or is disabled.

Each row is the conversation as the other routes give it, with three fields of what the agent
runtime says now: `running` (a turn is in progress or waiting), `pending_questions` (how many CLI
permission questions of its turn wait for an answer: always `0` for a row the caller does not own,
so a person a conversation is shared with never learns of the owner's questions) and `model`
(`{"provider", "model_id"}`, or `null` when the conversation has none or it could not be read).
The server reads these for the newest 100 rows of the list, at most 8 at a time and for at most
3 seconds in all, and the list is still `200` when the agent runtime fails or is slow. Each field
falls back on its own: a row's `model` is `null` when its read failed, and `running` and
`pending_questions` stay `false` and `0` when theirs did (a question read that failed after the
runtime said the turn runs leaves `running: true` and `pending_questions: 0`). A row whose
`running` or `pending_questions` could not be read, because the runtime failed or ran out of time,
has `state_unknown: true`, so a client can ask again; rows past the first 100, the archived list
and a server with the agent runtime off are not read for live state and have `state_unknown: false`
with `running: false`, `pending_questions: 0` and `model: null`. With the runtime enabled,
unarchived rows outside the live window carry `state_unchecked: true`, as do new or replaced
rows at the final access check. They have no confirmed live status and do not trigger polling.

A row the caller owns whose `title` is empty also has `excerpt`: the first 80 characters of the
conversation's first message, with its white space collapsed, read from the agent runtime in
batches of up to 100 rows, for every row of the list (the archived list too), under a budget of
2 seconds of its own that runs beside the live-state reads and takes nothing from their 3 seconds.
`excerpt` is private to the owner: it is left out of a row the caller doesn't own (a conversation
shared with them), of a row with a title (and when a rename lands while the list is read), of a
conversation whose first message could not be read in time, and when the agent runtime is off,
and it is never searched or stored.

A row whose owner, agent conversation
or the caller's role changed while its state was read is given with none of these fields, and one the caller
can no longer reach is left out; if the list can't be read again for that check, the answer is a
`500` and no rows.

### `GET /api/workspaces/{workspace}/conversations/recent`

Up to three of the caller's own unarchived conversations in the workspace that have a message, a
title or someone they are shared with (the same rule as the list), most recently updated first, as `{"conversations": […]}`. Home uses this list. It reads the conversations from storage
without querying the agent runtime for live state.

### `POST /api/workspaces/{workspace}/conversations`

Creates one with optional `title`, `model` and `agent_id`. Omit `agent_id` for the standard
assistant. A missing, disabled or inaccessible profile returns `404 agent_profile_not_found`.
The server saves a snapshot of the chosen profile in the same transaction as the conversation.
Subsequent messages and conversation edits cannot change it. A private child inherits that
snapshot. A guest's copy of a shared chat starts with the standard assistant.

The model is independent of the profile. Without a model it runs on the first model
the caller can run, as `GET …/models` lists it for them: an operator's provider or a CLI worker
first, then a workspace's or their own account; with none, on the agent runtime's default (the
first model of the operator's providers or of a CLI worker), or with no model, until one is chosen. A `500` when the caller's models can't be read, with nothing created. `201` with the
conversation; `400` for a bad title or model.

### `GET /api/workspaces/{workspace}/conversations/{conversation}`

When the owner chose a profile, the conversation and its list entry include an `agent`
object with `name`, `title`, `icon`, `scope`, the original `space_id` for a team profile and
`id` while the saved profile exists. The owner’s detail response and personal export add
`instructions`, `skills_mode` and `skill_ids` to that object. Editing, disabling or deleting the profile leaves the
captured guidance intact. Viewers and participants never receive the object.

For its owner, when its `title` is empty, the conversation also has the `excerpt` described
under [the list](#get-apiworkspacesworkspaceconversations), read in the same way under a budget of
2 seconds and left out when the read fails or is slow, and for everyone else, and for a conversation
with a title, it has none.

### `PUT /api/workspaces/{workspace}/conversations/{conversation}/completion`

Only the owner can mark an unarchived conversation complete or reopen it. Send
`{"completed":true,"completion_version":0,"created_at":"…","updated_at":"…"}` with the
values from the conversation list, or `false` to reopen. Every change of the mark raises
`completion_version`, so a delayed request that saw an older mark cannot overwrite a newer
one. Success returns `204`. An outdated row or version gets `409 conversation_moved`. A shared viewer or participant gets `403 conversation_read_only`
and a stranger gets `404 conversation_not_found`. Completion checks live state again and
refuses an active turn or an unanswered permission question with `409 conversation_busy`.
An unavailable runtime returns `503`. An archived conversation gets `409 conversation_archived`.

The owner's conversation has `completed: true` while complete, and its `completion_version`
(left out while 0). Both are omitted for other people. Changing it leaves the activity time and archive status alone. A completed
conversation still accepts messages. An accepted message from the owner or a participant,
a note or a new continuation reopens it. A rename leaves it complete. Bulk changes send
one request per conversation in order and stop on the first refusal.

### `PATCH /api/workspaces/{workspace}/conversations/{conversation}`

Renames, archives or unarchives: `{"title": "New title"}`, `{"archived": true}`,
`{"archived": false}`, or several at once. `{"cli_permissions": "allow_all"}` lets a CLI act
without asking in this conversation, from its next turn, and `"ask"` turns the questions
back on. `{"effort": "high"}` (`"low"`, `"medium"` or `"high"`) sets the conversation's effort and
`{"effort": "default"}` clears it back to the engine's own. Only the owner may change any of
these: a viewer or participant gets `403 conversation_read_only`. Archiving an archived
conversation keeps its first `archived_at`. `200` with the conversation; `400` for an empty body,
a bad title, a bad `cli_permissions` or a bad `effort`; `409` `assistant_asks_only` for
`"cli_permissions": "allow_all"` in a coding CLI's conversation that a connected assistant still controls; `403` `agent_allow_all_denied` for
`"cli_permissions": "allow_all"` in a workspace whose [agent policy](#agent-policy) has `allow_all` `never` (nothing
is stored; `"ask"` is always accepted), and `500` when the policy can't be read; `409 conversation_files_shared` for a title
that cites a document of the owner's private space while other people can read the conversation. A conversation that
had `allow_all` before such a policy keeps the stored value, and its CLI asks as under `ask` from its next turn.

### Conversation trash

Only an active owner in the workspace can move an unshared conversation to Trash.
`POST /api/workspaces/{workspace}/conversations/{conversation}/trash` with `{}` returns
`204`. A running or waiting turn, an unsettled continuation, a routine run, a child conversation
or an app's agent turn whose reply the server has yet to process, or any share blocks the move
(`409 conversation_busy`). A guest can still leave a share. The server checks the runtime
under the same lock used for sharing and turn admission. If it cannot confirm the conversation
is idle, the move fails with `503`. The write checks the owner, membership, runtime identity,
and absence of shares and outstanding work again.

`GET /api/workspaces/{workspace}/conversations/trash` returns the caller's recoverable
`conversations`, newest deletion first. Each has only `id`, `title`, `trashed_at` and
`restore_before`. Both times are UTC. Recovery lasts 30 days. The clock pauses while
the owner is disabled or outside the workspace, including overlapping absences. A purge
already claimed cannot be cancelled.
`POST /api/workspaces/{workspace}/conversations/{conversation}/restore` with `{}` returns
`204` before that deadline and `404` once it has passed or if the row is unavailable.
Restore keeps the prior archive state, grants nobody access and starts no turn. It also
works with the agent runtime off.

Trash closes live streams and excludes the conversation from ordinary reads, tools, search
and personal exports. The search index drops the text and queues a fresh read on restore.
Moving to Trash and restoring are in the [audit log](audit.md) as `conversation_trashed` and
`conversation_restored`, recorded in the same transaction as the change and with no details;
a refused request records none. A routine's run history and its completion notice leave out the
link to a conversation while it is in Trash. Existing sharing audit events keep their normal
retention. Account deletion still covers conversations in Trash.

With the runtime enabled, a worker checks at startup and every five minutes. It claims up to
32 expired conversations per pass. A claim prevents restore even after a clock change.
It retires and purges that runtime conversation, then deletes the matching server row.
A failure leaves the claim for retry after an hour, including across restarts. With the
runtime off, expiry still closes recovery and cleanup waits for the runtime. Account deletion
takes precedence for accounts marked for deletion. Private files in Files & Docs, including attachments,
remain subject to their own lifecycle.

Deleting the server row also queues [worker cleanup](cli-workers.md#conversation-expiry).
It covers marked working copies and identifiable Claude Code and Codex transcripts on
the server's CLI worker or a still-authorized paired computer. Offline computers can
retain their copies until they reconnect. Unpaired computers, unmarked folders, unrelated
files and other CLI stores can retain data. Expiry does not guarantee erasure of every copy.

### Sharing a conversation

An owner can let chosen members of the workspace **read** a conversation, live: a viewer sees its
messages and the agent's work as they stream, on the same routes as the owner (`GET` the
conversation, `…/entries`, `…/events`, `…/messages` and `…/model`). Viewers can leave or make
a private copy. For a viewer `PATCH`, `POST …/messages`, `POST …/notes`, `PUT …/model`,
`POST …/stop`, `GET` and `POST …/cli-permissions…` and changes to other members answer `403 conversation_read_only`
(a person who can't read the conversation at all gets `404 conversation_not_found` from all of
them, so the answer never says whether it exists). The agent's tools still act for the owner only,
and the owner's export holds only the owner's own conversations. What a CLI turn showed the owner
alone never reaches a viewer: the transcript of a `cli_turn` (its permission questions and the
owner's answers, and the notices of an account switch with the accounts' labels) is left out of the
viewer's `…/entries`, of the snapshot and of every change the stream carries; the turn's answer and
the apps it saved stay. The text a model provider gave for a failed reply is kept as the provider said it, and the
server decides who reads it and how, on every read: the `errorMessage` of an assistant message,
and in the live document (`docs["pi.live"]`) a run failure's fields, the `error` of a generation's
or a compaction's `retry`, and a compaction failure's `error`. The server works out why a reply
failed from that original text before it changes it, and says so as `failureReason` on the message
(`too_long`, `limit`, `sign_in` or `unavailable`, absent when none fits): from the status the
text leads with or labels (`401: …`, `status:429`, `HTTP_STATUS:429`, `status code 503`) and then
from its words, never from a bare number inside a URL, a host name, a port, an address or a path
(a label that follows `dial`, `to`, `from` or the like, or ends in `: `, is an address),
and never from a measure (`429 bytes received`). Any `failureReason` already in the stored
message is replaced, and one with no provider text beside it is dropped. The owner gets the text
with every URL (also one that starts with `//`), IP address (with its zone and port), `host:port`
pair, host name and the name a lookup failed on replaced by `[redacted]` (in history, in the snapshot and in every change the stream
carries; a change that sets an `errorMessage` alone is followed by a change that sets its
`failureReason`, and a change that appends to provider text is dropped, since a part of a text
can't be redacted). A viewer or
participant gets `errorMessage` replaced by the neutral phrase of the reason (`context length`,
`rate limit`, `unauthorized`, `unavailable`), or dropped when none fits; in the live document the
server keeps only an allow-list of each failure's fields (a run failure's `taskId`, `inputs`,
`reason` as a short lower-case code, and `first`; a compaction failure's `taskId` and `trigger`; a
retry's `at`), in history, in the snapshot, and in every change the stream carries (a change that
can only carry the text, such as an appended retry error, is dropped). The change is made on the
server, so it holds for any client. The agent runtime stores and retries on the provider's text
exactly as it was given, so the redaction never changes whether a failed reply is tried again.

The owner can also let a person **post**: the role `participant` reads like a viewer and may
also `POST …/messages` and `POST …/stop`. The remaining controls stay with the owner (`403
conversation_read_only` for a participant too). Each message's `taskto.input` entry has the
poster's ID as `data.author`, so everyone who reads the conversation sees who wrote it, live. The
turn runs on the conversation's model, the owner's choice, on whatever account that model uses:
the owner hosts it, and a participant can't change the model (a message that starts with a model's
mention is `403 conversation_read_only` for a participant) and brings no account of their own. The
turns' tokens are counted for the owner. A participant may send 30 messages per conversation in 10
minutes (`429 conversation_rate_limited`, with `Retry-After`; a message that failed isn't counted).

**While a conversation has a participant it runs without the owner's rights.** The agent's tools,
the browser's tools, the CLI-MCP endpoint and the per-turn proxy resolve the conversation's owner
through one check, and it refuses (the tool's error says that tools are off in a shared
conversation, `conversation_shared_tools`); a CLI turn can't start and a running one can't
call a tool or use a workspace account. This holds for the owner's own messages in it as well, and
returns once the last participant has left and the server has verified that their work is idle.
A viewer alone leaves ordinary tools available. In every chat, including the standard assistant,
a viewer hides the owner’s skills from the picker, prompt and tools. `list_skills` returns an
empty list and `read_skill` returns `404 skill_not_found`. The cloud file tools (`list_file_sources`, `search_files`, `read_file`) are refused once anyone else can read the conversation (`403 conversation_file_sources_private`); the personal browser's page tools (every `browser_*` tool but `browser_close`, which returns only the tab's id) are refused the same way (`403 conversation_browser_private`; the testing browser has no one's logins and is not); the results of `read_file`, `search_files` and every personal-browser page tool (the testing browser's too, which a reader's entries can't tell apart), and every compaction summary, are withheld from a reader's entries, live stream, messages, search and transcript reads, and a conversation that holds a successful one can't be shared, copied or published (`409 conversation_private_attachments`). A conversation on
a CLI model can't have participants (`409 conversation_shared_cli`, [agent-safety.md](agent-safety.md#4-a-conversation-others-can-post-in-has-no-tools)).
So that nothing of the owner's other data reaches people who can read this conversation, a message
in a conversation that anyone else can read attaches no linked conversation (every link is
skipped as `unavailable`, checked again after the linked text was read), the owner's skills aren't listed in its
prompt, and a participant's link to their own conversation is never read.

A share counts only while the viewer is a member of the workspace and not disabled **and** the
owner still is: a viewer who leaves the workspace loses every share there for good (rejoining
doesn't bring them back). A viewer's stream asks again before each event it carries and ends with
`interrupted` instead of writing one once the caller can no longer read the conversation (the owner's
stream, at its next heartbeat), and a read that was waiting for the agent runtime when the access
ended answers `404 conversation_not_found` instead of its page. Sharing and unsharing ask again,
inside their transaction, that the person acting still reaches the conversation (the owner enabled
and in the workspace, or the viewer removing themself), and record nothing when they don't. A viewer's streams count against their own limit
(`too_many_streams`). Sharing, changing and ending a share are in the [audit log](audit.md) as
`conversation_shared`, `conversation_share_changed` and `conversation_unshared`.

A conversation is shared with at most 50 people.

Typing a name after `@` in a message also searches active workspace members for the
owner. Selecting one inserts a mention. After sending, the owner can review the names
of people who lack access and confirm a read-only invitation. Only confirmation sends
a viewer share with `if_new`, so concurrent participant grants survive. Participants
see only the conversation roster. A mention alone never grants access.

The members reply can include `viewing`, the IDs of the owner and current enabled
readers with an open event stream, counted once across tabs. The app refreshes it
on connection, on focus and every 30 seconds. It indicates an open conversation,
including background tabs. No last-seen history is stored.

For new messages sent while shared, the server supplies the signed-in sender's
display name. The runtime keeps it with that input and labels the user message for
the model on each request, including queued messages. The label confers no rights.
The typed text stays separate for display, search, copies and public snapshots.

#### Public conversation snapshots

Under `/api/workspaces/{workspace}/conversations/{conversation}/publication`, only
the conversation owner signed in as a workspace admin can manage a public link.
An access token is refused. The workspace's public links setting and the server's
public address must be in place for a preview or publication.

| Request | Body | Result |
| --- | --- | --- |
| `GET` | none | `enabled`, `version`, and for a publication `updated_at` and, when enabled, `url` |
| `POST …/preview` | `{version}` | `messages` (each has `role` and `text`) and a `proof` for that snapshot |
| `PUT` | `{version, proof}` | `204` after publishing or updating exactly the reviewed snapshot |
| `DELETE` | `{version}` | `204` after withdrawal, even with public links off or the agent unavailable |

The server reads the entries again on confirmation. The proof covers the workspace,
owner, conversation, runtime, link version and filtered text. Version starts at zero
and advances on publication, update and withdrawal. A stale version or proof yields
`409 conversation_preview_changed`. A private transcript or file blocks the entire
publication with `409 conversation_private_attachments`. The history scan allows
4,096 messages and 1 MiB of text, including boundaries marking excluded turns.

`GET /api/public/p/{token}` returns `kind: "conversation"`, `updated_at` and
`messages` for a live snapshot. The document title and content fields are empty.
See [what can be published](publishing.md#conversation-snapshots).

#### `POST /api/workspaces/{workspace}/conversations/{conversation}/copy`

A viewer or participant sends `{}` to create a private conversation in the same workspace.
The response is `201` with the new conversation. The caller owns it and starts with their
default model, permission prompts on and no other members. The original stays unchanged.
Leaving or losing access later does not remove an existing copy.

The server reads the saved history, checks access again after each page and verifies the same
owner, runtime and guest access in the transaction that saves the copy. It keeps text from
authored `taskto.input` messages, final assistant replies and previously copied messages.
It refuses a source with file or conversation attachments (`409 conversation_private_attachments`).
Notes, automated prompts, tool steps and results, reasoning, failures, author IDs, credentials,
account settings and live state stay out. The text itself is copied as written. Copied messages and replies have distinct labels.
Mentions in copied messages appear as plain text using the original spelling, without
looking up or notifying a member of the new conversation.

The new runtime stores the text as `taskto.copy` history. It starts no turn and charges no
usage. The history provides context when the guest sends their first message. An empty result
returns `409 conversation_copy_empty`. More than 4,096 messages or 1 MiB of UTF-8 text returns
`413 conversation_copy_large` without creating a partial copy. An owner gets
`403 conversation_copy_guest` and anyone without access gets `404 conversation_not_found`.

#### `GET /api/workspaces/{workspace}/conversations/{conversation}/share-availability`

The owner gets `{"private_attachments": true}` when the conversation is bound to a skill
folder or has a private transcript or file attachment. Otherwise the value is `false`.
The binding keeps the conversation private even if the skill is disabled later.
The server checks again when the owner tries to share the conversation.
Other conversation members cannot use this route.

#### `GET /api/workspaces/{workspace}/conversations/{conversation}/file-reads`

Owner only (a reader or a participant is `403 conversation_read_only`, someone it isn't shared with
`404 conversation_not_found`), `no-store`. The cloud files the conversation's agent read with `read_file`,
newest first:

```json
{"reads": [{"ref": "drive:7:1AbC", "source": "Team Drive", "modified_at": "2026-03-04T05:06:07.000Z", "retrieved_at": "2026-03-05T06:07:08.000Z"}]}
```

`modified_at` is `null` when the provider reported no modified time. A row holds the reference, the
source's display name at the time of the read and the two times only, never the file's name, text or
link. The server writes it when a read that returned the file's text is delivered, after the
conversation's owner-only mark and any approval check; nothing, the agent included, writes it otherwise ([integrations.md](integrations.md#provenance-of-what-the-agent-read)).

#### `POST /api/workspaces/{workspace}/conversations/{conversation}/held-parts`

Owner only (a reader or a participant is `403 conversation_read_only`, someone it isn't shared with
`404 conversation_not_found`). A conversation from before the cloud-file rule that was already shared and
holds file-source or personal-browser content, or replies written from it, is held for its readers (see
[integrations.md](integrations.md#reading-google-drive-files)): its owner's `GET` of the conversation
says `"held_parts_pending": true` while the choice waits (a field that is absent otherwise and for anyone but the owner). The body is
`{"choice": "show"}` or `{"choice": "stop_sharing"}` (anything else is `400`), and the reply is the conversation.

- `show`: the readers it has now see the replies the hold withheld, in entries, the live stream, messages, search,
  the transcript and spoken replies. Their open streams end, so they reconnect with the new view. The
  results of file sources and personal-browser pages, and the compaction summaries, stay withheld from readers as they
  are in every conversation. The choice is stored, recorded as `conversation_held_parts_shown`
  in the [audit log](audit.md) in the same transaction, and ends when the last reader is removed, so
  it holds for the readers present when it was made and nobody else. It does not restore a public link,
  which stays stopped (publishing again is a separate act), and does not allow new readers: a held
  conversation can't be shared again. A conversation copied before the upgrade has no source to compare
  with and is held from its first entry; its owner has this same choice.
- `stop_sharing`: removes every reader, each through the same removal as `DELETE …/members/{user}` and its
  `conversation_unshared` event.

`409 conversation_no_held_parts` when nothing waits for a choice.

#### `GET /api/workspaces/{workspace}/conversations/{conversation}/members`

For the owner and any person it is shared with: `{"members": [{"user": {"id": 5, "name": "Bo"}, "role": "viewer", "added_at": "…"}]}`,
oldest first. The owner isn't listed (it is the conversation's `owner`).

#### `PUT /api/workspaces/{workspace}/conversations/{conversation}/members/{user}`

The owner shares the conversation with a member of the workspace: `{"role": "viewer"}` or `{"role": "participant"}`. `200` with
the member; sharing again with the same role changes and records nothing. With `"if_new": true` the request only adds: a
person who already has the conversation shared is left exactly as they are, with `409 conversation_member_exists`,
nothing changed and no event recorded, whatever the role asked for, so this check comes before the CLI model's
`conversation_shared_cli`, which applies to a person who would be added; a person who is added is recorded and told as usual. A `user` who isn't a
member of the workspace (or isn't a number) is `404 member_not_found`; the owner can't be added
(`400`); any role but `viewer` and `participant` is `400`; a 51st person is `409 conversation_members_limit`;
`participant` on a conversation whose model is a CLI is `409 conversation_shared_cli`, and needs the agent
runtime to be ready to read the model (`503` otherwise). Changing a person's role records
`conversation_share_changed`.
The person is told by a `conversation_shared` [notification](#notifications) (`params.title`,
`params.owner`; target: the conversation), shown only while they can still read it.

#### `DELETE /api/workspaces/{workspace}/conversations/{conversation}/members/{user}`

The owner stops sharing with `user`, or a person it is shared with removes themself (`user` is their own ID): `204`.
A person it isn't shared with is `404 conversation_member_not_found`.

### Permission questions

A CLI turn in an `ask` conversation waits while the CLI asks whether it may use a tool
([agent-safety.md](agent-safety.md#3-permission-prompts-unless-the-user-turns-them-off)).
Only the conversation's owner sees and answers its questions: the same `404` as for any
other route for anyone else. A question nobody answers is denied after 20 minutes, or when
the turn ends.

#### `GET /api/workspaces/{workspace}/conversations/{conversation}/cli-permissions`

The questions waiting, oldest first within each source (the CLI's own questions, then the server's `na_` ones of a turn on a computer, then the `ta_` ones of the built-in agent's chat):

```json
{"requests": [{"id": "9f2c…", "turn": "c7-…", "cli": "claude", "tool": "Bash", "input": "npm test", "asked_at": "…"}]}
```

`input` is what the tool would do, cut to 2 KB: a command, or the tool's input as JSON. Show
it as text.

A `ta_` question is a call of the built-in agent's tool whose class the workspace's [agent policy](agent-policy.md#approval-classes) makes
mandatory to approve. It has `class` (`write`, `destructive`, `external`, `browser` or `computer`) and
`expires_at` (20 minutes after `asked_at`), `tool` is the tool's name, `input` is the call's summary (escaped,
at most 2 KiB, every space or board it names shown whole or no question is made), and `turn` and `cli` are empty.
At most 8 are listed, and only while the conversation is its owner's, active and not shared. The list is never
`null`.

#### `POST /api/workspaces/{workspace}/conversations/{conversation}/cli-permissions/{id}`

Answers one: `{"allow": true}` or `{"allow": false}`. `204`; `404` for a question that isn't
waiting (answered already, timed out, its turn over) or isn't this conversation's; `400`
without `allow`. A `ta_` question is answered only by the conversation's owner in their own browser session:
another member, an admin of the workspace, an access token and the sidecar's capability get a refusal and the
question is left as it was. An answer is one decision, made once: Allow lets the next identical call run once,
Deny refuses it for 5 minutes ([agent-policy.md](agent-policy.md#the-built-in-agents-chat)).

### Files saved by a CLI turn

A CLI conversation's turn works on a folder of the owner's files ([cli-files.md](cli-files.md)). Its
result is one `files` event in the conversation's live stream, sent before the turn's `done`, and
the sidecar keeps it as `details.files` of the turn's tool result, a list of at most the last ten
summaries (one for each pass of the turn, so a switch of account can add more). Each is:

```json
{"unavailable": "shared", "changes": [{"space": 4, "path": "Plans/q3.md", "outcome": "saved"}],
 "skipped": [{"path": "Plans/big.bin", "reason": "too_large"}], "left_out": [{"space": 4, "path": "Plans/old.zip", "reason": "over_total"}], "more": 0}
```

- `unavailable`: no folder was made, and why: `shared` (someone else can read the conversation),
  `disabled`, `computer` (the conversation runs on a paired computer that is offline, no longer paired or too old to hold the folder), `failed` (the folder could not be
  made), `collect_failed` (the changes of an earlier turn could not be saved yet and are tried again
  before the next one) or `unsaved` (the changes of an earlier turn could not be saved and their folder was
  removed; this turn may have a folder).
- `changes`: what was done with each file the agent changed, at most 200: `outcome` is `saved`,
  `deleted`, `moved` (with `to`), `copied` (the person changed the file meanwhile, so the agent's is
  saved beside it, `to` being its name), `kept`, `restored` or `refused`, with a `code` for `refused`:
  `space_read_only`, `outside_space`, `agent_private`, `save_failed`, `not_saved` (given up, and the folder
  removed) or one of the knowledge base's own.
- `skipped`: files the worker did not collect (`reason` as in
  [cli-workers.md](cli-workers.md#the-working-folders-ops)); `left_out`: files not copied into the
  folder over a limit.

It holds ids, paths and codes only, never text meant to be shown as it is: the web app translates the
codes. A turn with nothing to say sends no event. The `files` event is saved with the conversation like
the other events.

### `POST /api/workspaces/{workspace}/conversations/{conversation}/messages`

Sends a message: `{"content": "…", "when_busy": "steer", "request_id": "…", "browser_locale": "pt-BR"}`.

- `content` must have text unless `attachments` is given. A leading `//`, including after
  whitespace or a leading agent mention, is reserved for notes. This route refuses it with
  `400 bad_request` before starting a turn or switching models.
- `attachments`: optional, `[{"space": 7, "path": "attachments/2026-12-06/report.pdf"}]`, up to 10
  [My Files uploads](my-files.md). The conversation's owner can send them while nobody else
  can read the conversation (`403 conversation_read_only` or `409 conversation_files_shared`).
  The server checks each file's workspace, ownership, availability and Private marks, and
  rejects a stale `version` when included (`400 conversation_file_invalid`). The server
  records the verified versions in the entry's `files` and gives the agent the paths and
  space IDs for a scoped `read_doc` call. A conversation carrying files cannot be shared
  (`409 conversation_private_attachments`). [Attaching files](chat-attachments.md)
- `private`: optional, `true` when the text holds data the sender must not share, such as the output
  of a command. Like `attachments`, it is recorded in the entry, the conversation can then no longer be
  shared, copied or published (`409 conversation_private_attachments`), and the message is refused
  while others can read the conversation (`409 conversation_files_shared`). A routine run whose prompt
  carries a check's output is started the same way.
- `when_busy`: what to do while the agent is working: `follow_up` (the default) waits for the
  current work to finish; `steer` joins the running work at its next step.
- `request_id`: optional, up to 128 printable ASCII characters. A retry with the same ID in the
  same conversation doesn't send the message again, and answers the first submission. A retry is a
  send like any other: it needs the agent runtime, is checked again as the caller's access and the
  conversation's archive state are, and its `skipped` list (below) is worked out as it is answered,
  from the message and what the caller can read then. If a linked conversation became unreadable
  between the send and its retry, the retry reports it as `unavailable` although the first answer
  didn't; what the agent got is what the first send had, and a retry never sends it again.
- `browser_locale`: optional, the browser's language, a tag of the same form as
  `PATCH /api/me`'s `locale`. The agent replies by default in the user's own pick of
  language, else this one, else the workspace's default ([i18n.md](i18n.md#the-agent-and-dictation));
  the message carries that language to the agent runtime.

`202 {"submission_id": 12}`; the answer arrives through the events stream. `409` for an
archived conversation.

A message with a `request_id` can mention conversation readers with `@[Name](user:ID)`.
The response may include `not_notified` with the IDs of mentioned people who could not
read the conversation during notification dispatch. An accepted message and its
notifications are stored separately. If dispatch fails or is interrupted, a retry with
the same request ID, sender and mention recipients can complete dispatch without sending
the message again or duplicating existing notifications. The web app offers the owner and current
members in its mention menu and displays their current names. A person who has left or been deleted
is shown as a former member; the token remains in the agent runtime history. The skipped-recipient
notice does not reveal names unavailable to the sender: the owner's notice names the people from the workspace's
member list and offers to share the conversation with them (the share dialog, which asks the server's
share availability and refuses a conversation with attached files); a participant's notice names only
people the conversation already lists, counts the others without names, and says that only the owner can share. A mention never shares; the share dialog's shortcut reads the conversation's members again when confirmed and adds only people who are not on that list, never changing a member's role, and offers nobody who is disabled.

The chat box has one `@` menu for people, agents, documents and the person's other conversations
(an `@` at the start of the text or after whitespace, up to the caret; never in a note). Each
choice writes a token that exists for it: a person, `@[Name](user:ID)`; an agent (only offered for
an `@` at the very start), the agent token below; a conversation, a Markdown link to its page,
`[Title](/w/{workspace}/conversations/{id})`, which the message's conversation links read (the
conversation being written in is never offered); a document, a Markdown link to its page,
`[Title](/w/{workspace}/knowledge/{space}%3A{path})`, which the server does not parse: it is text
the agent reads, carrying the space and path its `read_doc` takes, and reading the document still
asks that agent's own access check. The menu lists documents and conversations only from `GET
…/search` and `GET …/search/conversations` of the workspace, so it never offers what the person
can't read.

A message that starts with an agent token, `@[Codex](agent:<provider>/<model id>)` (the label
is up to 100 characters with no brackets, backslash or line break; the token is followed by
whitespace or ends the message), moves the conversation to that model before the message is
sent, with the hand-off that `PUT …/model` does: the web app's `@` menu inserts one. Only a
token at the very start counts; one anywhere else is text. The token stays in the message, so
the agent sees who was addressed. The model is checked as `PUT …/model` checks it: `400
model_unknown` for one the caller may not use or that isn't configured, and then nothing is
switched or sent. The reply then also names the model:
`202 {"submission_id": 12, "model": {"provider": "cli-codex", "model_id": "default"}}`
(`model` is absent when the message had no token). Conversations belong to their owner, so
nobody else can send to one and so nobody else can switch its model this way.

While such a message is being sent it holds the conversation's model. `PUT …/model` waits for
that hold for a few seconds only, then answers `409 conversation_busy` and changes nothing; the
owner may try again. A continue takes the same hold: while a
message that names an agent is between its switch and its submission, `POST …/continue` waits for
the hold a few seconds, then answers `409 conversation_busy` and starts nothing, and a message
that names an agent waits for a continue that is being admitted. The two never interleave, so a
message is never submitted under the model of a continue that came between its switch and its send.

Holding the model orders the requests of one server, but correctness does not depend on it. The
agent runtime keeps a revision for each conversation's model, which every write of the model
raises, in the transaction of the write, even when the model written is the one already in use.
It answers the revision with the model. Every change of the model that a request makes (`PUT
…/model`, a mention's switch and its putting back, a continue) and every submission or continue
the server sends carries the revision the server read just before (a model change and a continue
must: the runtime refuses one without it), and the runtime compares it in the transaction that
applies the change or admits the turn. When the revision moved, the runtime refuses and the
request answers `409 conversation_busy` and the stale operation changes nothing (a mention that already switched the model keeps its switch): read the model and try again. A
mention is submitted on the revision its own switch made, so it is never submitted on a model
another request changed (one that fails after its switch puts the model back only if no one has
written it since, and the model is put back only when the submission failed and the putting back
succeeded: after another failure following the switch, the model can stay changed). A conversation
that has no model accepts a model choice, on revision 0.

The CLI account switch, which writes the model when a usage limit moves a turn to another account,
is not covered by the revision of the turn: it reads the conversation's revision just before it
writes, so it never refuses the writes of its own chain, but a mention that changed the model
between the turn's start and the switch is overwritten by it.

Every submission and continue also carries the time it must be admitted by, twenty seconds after
the server began to send it (after its own preparation and the model hold, which waits a few
seconds at most). The runtime checks that time as the last step of the transaction in
which it admits the request, after it has read the revision and, for a continue, the reply, using
the clock of the host both run on: a request that passes the check is committed by that
transaction, and one that doesn't is refused and changes nothing. The server answers `503` for a
request whose outcome it doesn't know (the runtime did not answer) only after that time and a
short margin have passed, and holds the conversation's admission lock and model hold until then;
when the server is shutting down it answers `503` at once instead, so a graceful shutdown never
waits out the admission time.

A continue is also an attempt with an identity of its own. Before the server sends it, it writes a
row in `continue_attempts` (migration `0073`) with a random id, the conversation, the entry it
continues, the model revision it expects, the admit-by time and the state `pending`, in the same
transaction that schedules the job below. The id goes to the runtime with the request, and the
runtime stores it with the submission in the transaction that admits the turn, kept for a day.
`GET /conversations/{id}/attempts/{attempt}` on the runtime answers the submission and entry, or
`404` with the reason `unknown_attempt`. Because the admit-by time is checked as the last step of
the admitting transaction, an unknown attempt once the admit-by time and margin have passed was
never admitted, and that answer is final. A retry is a new attempt with a new id, so it is never
taken for an earlier one, and nothing compares the conversation's current model.

A refusal the runtime made on purpose is final and is answered at once without reading the attempt:
a typed `4xx`, and `503` with the reason `too_late` (the admit-by time passed inside the admitting
transaction, which then changed nothing); a connection that could not even be opened counts too.
Every other outcome is not known: any other `5xx`, including a `500` the runtime may have sent after
it committed the turn, a transport error and a timeout. Then the server waits for the admit-by time
and margin, reads the attempt by its id and answers from that: the `202` of an admitted request, or
`503` when it was not admitted (the attempt is then `refused`), whatever status the runtime had
answered. When the read fails, or the server is shutting down, it answers `503` and leaves the
attempt `pending`. One step records an admitted attempt, keyed by the attempt and run by the answer,
by the uncertain path and by the job alike: the attempt moves from `pending` to `admitted` in the
transaction that marks the conversation updated, and from `admitted` to `settled` when the reply
ends, in the transaction that marks it updated again, so the search record is made once however many
callers run it. The reply's usage is recorded just before, by the usage mark's own conditional claim,
so it is once too; when recording it fails, the failure is logged and the final reply is still
marked updated (the mark stays where it was, so the usage is recorded with the next recording for
the conversation). A refused attempt records nothing.

A job of the general scheduler (`conversation.continue`, one per attempt, owned by the person who
continued, repeating every minute) settles attempts that are still live after their admit-by time
and margin: after a restart as well as while the server runs, whatever happened to the
conversation meanwhile (an archive or a model change does not undo an admitted turn). It reads
the attempt by its id, then records it or marks it refused; a read that fails, a runtime that
isn't ready and a server running with the agent off are asked again at the next run and use no try,
and an attempt older than two hours is marked `lost`. Every write the job makes (the state change
with its search record, and the usage) is made in a transaction that first asks the scheduler
whether the job still holds its claim and its owner still has access, so a job whose owner left,
or whose lease ended, while it read the reply writes nothing, and one whose owner was disabled
then writes nothing either and waits until the account is enabled, after which its bookkeeping
completes once. When an attempt ends its job is cancelled, which frees its place in the person's
bound, and a job of the server's own kind (`conversation.expire`, which needs no access of its
owner) removes the row an hour later, so ended attempts are removed an hour after they end without
another continue, also when their owner is disabled; a member who leaves the workspace has their
ended attempts removed at once; a new continue also removes
ended attempts older than that, and live attempts older than two hours and an hour that have no
pending or running job, but never a live attempt whose job still waits (a disabled owner's). A
conversation's removal removes its attempts. Nothing else is retried in the background: a request
whose answer was `503` is not sent again.

Each person-sent message is stored as a `taskto.input` entry. Its `data` is `{"v": 1, "author":
<user ID>}` and, when the send's provider is known, `"provider"` (the provider the message was sent
on, which credits the usage of a send that got no reply). The author is always the caller who sent
the message, never the conversation's owner as such. `text` and `attached` are written only when the
message attached the text of linked conversations (see below), and then keep what was typed and a
chip for each attachment apart from the content the model got; a message with no attachment has
neither. No other field is written. The entry's `data` is at most 4096 bytes of JSON, counted in
bytes and not characters (a multi-byte character counts all of its bytes, and a character JSON
escapes counts the escape): the agent runtime refuses a larger entry, and the server attaches
nothing that would make it larger, keeping 512 bytes of that room for the provider, so the entry
with `text` and `attached` is at most 3584 bytes before the provider is added. A retry of a send
with the same `request_id` returns the first send's `submission_id` and stores one entry and one
message. Exported conversations keep these entries and their data unchanged. Older `pi.user`
entries remain readable.

#### Linked conversations as context

A link to another of the caller's conversations in the message, `/w/<workspace>/conversations/<id>`
(relative, or absolute on the server's public URL: another host, scheme, port or a login in front
of the host doesn't count, and neither does a link that is only in another site's address, such as
its query; an absolute link is the whole word, after at most an opening bracket, quote or
Markdown link's `](`, so one inside another scheme's address does not count either; with no public
URL only relative links do), gives the agent that
conversation's text with the message, so it can continue from there.

- Only links to the same workspace count, at most three different conversations (the first three
  in the text), never the conversation being sent to.
- Only a conversation the caller owns, as a member who is not disabled, is attached. Anything else
  (someone else's, missing, in another workspace the link doesn't name) is skipped with the same
  reason, `unavailable`, so a link can't tell whether a conversation exists. The check is made
  when the message is sent, after the agent runtime was waited for, and again after the linked
  text was read, so a conversation that stopped being the caller's during the read is left out.
  After all the text was read, and before anything reaches the agent runtime, the receiving
  conversation is checked again as for any message: archived is `409 conversation_archived`, and a
  sender who is no longer a member or was disabled gets `404`, with nothing sent.
  Nothing is attached to a conversation that anyone but its owner can read (a viewer or a
  participant): every link in the message is skipped as `unavailable`, whoever sends it, both before
  the text is read and again after, so a person who is given the conversation while it is read
  doesn't get the text. The text of a conversation can't reach people who couldn't read it.
- What the agent gets is the typed text, then for each conversation a separator, `Context from the
  conversation "<title>" (<id>), as the person attached it:` and the last whole lines of its user
  and assistant text: at most 24 KiB of each and 48 KiB in all. When even the last line alone
  doesn't fit, its start is cut at a character and ends with `… [line cut]`, so a part of a line is
  never given as a whole one. A conversation with no text, or one
  the agent runtime can't read within ten seconds, is skipped as `unavailable` and the message is
  still sent. One that no longer fits in the total (less than 1 KiB left) is skipped as `too_large`.
- The entry's `data` keeps `text` (what was typed) and `attached` (`[{"conversation": 12,
  "title": "…"}]`), never the transcript, so the web app shows the typed text and a chip for each
  attachment. If `data` with them would pass 4096 bytes, nothing is attached (`too_large`) and the
  message goes as typed.
- The reply lists what was left out: `202 {"submission_id": 12, "skipped": [{"conversation": 13,
  "reason": "unavailable"}]}` (`skipped` is absent when nothing was).

`GET …/messages` of the receiving conversation returns the attached text, as the model saw it, to
whoever may read that conversation, and the search index holds it as part of that conversation's
text. Both are the owner's own text, because it is only attached while the owner is the only
person who reads the receiving conversation. No agent tool or MCP tool sends a message or reads
a conversation's text by ID, so this route is the only way a link is followed.

Sending and switching the model check access and the archive again just before passing the
request to the agent runtime, after any wait for it to be ready. An archive, or a removal from
the workspace, that commits while that call is in flight doesn't stop it. That is accepted:
the message ends up as if it had been sent a moment earlier. Archiving doesn't stop a running
turn either, and someone removed can't read the conversation any more. Closing the window
would mean holding the database's write lock across the call, which would stall every write
on the server whenever the agent runtime is slow.

### `POST /api/workspaces/{workspace}/conversations/{conversation}/notes`

Adds a note: `{"content": "…", "request_id": "…"}`. A note stays in the conversation's history, in
order, and is shown to whoever reads the conversation, but the agent never sees it: it isn't a
message, so it is not part of the model's context, a CLI turn is not handed it, and
`GET …/messages` and the conversation search don't contain it. It is an entry of kind
`taskto.note` in `…/entries` and the events stream, with no `model`, and its `data` is
`{"v": 1, "author": <user ID>, "text": "…"}`; the author is always the caller. The conversation's
export carries notes for its owner like any other entry. A note can't be edited or removed.

- `content`: 1 to 8000 characters, not only whitespace; otherwise `400 conversation_note_invalid`
  (with `max`).
- `request_id`: optional, up to 128 printable ASCII characters. A retry with the same ID in the
  same conversation doesn't write the note again.
- A note that links to a personal file of its author (a [private citation](chat-attachments.md#citing-a-file-from-the-library-or-my-files))
  is refused with `409 conversation_files_shared` while other people can read the conversation.
  In a conversation nobody else reads it is kept, and the conversation can then not be shared
  (`409 conversation_private_attachments`).

`202 {"submission_id": 12}`; the note is stored at once, also while the agent is working, and
doesn't interrupt the run. Only the owner can add notes. Viewers and participants get
`403 conversation_read_only`, outsiders get `404` and an archived conversation returns `409`.
Adding a note marks the conversation updated, so the list shows the activity.

In the web app, start a message with `//` to use this route. The composer removes the prefix,
keeps attachments for the next message and keeps the draft if adding a note fails or is
unavailable. Mentions in a note do not invite people, switch models or send mention alerts.

A new note triggers a best-effort `conversation_note` notification to existing readers who
still have access after the write. The runtime checks the request ID in the transaction
that writes the note. A replay sends no notifications, even to readers added in the meantime.
If delivery to the inbox fails, the note stays saved.

### `GET /api/workspaces/{workspace}/conversations/{conversation}/submissions/{submission}/reply`

For a submission in a conversation the caller can read, returns `{"status":"pending"}`
while it is queued or running, `{"status":"no_reply"}` when it ends without assistant
text, or `{"status":"ready","entry":123,"index":0}` for the last assistant message
in that submission's answer entry when it has text. Pass `entry` and `index` with the conversation
to speech synthesis. The response contains no reply text. An unknown submission, a
submission from another conversation, or a conversation the caller cannot read returns
`404`.

### `GET /api/workspaces/{workspace}/conversations/{conversation}/messages`

What the model sees next, simplified to role and text:
`{"messages": [{"role": "user", "text": "…"}, {"role": "assistant", "text": "…"}]}`.

### `GET` and `PUT /api/workspaces/{workspace}/conversations/{conversation}/model`

`GET` answers the conversation's model. `PUT` with a model switches to it from the
conversation's next model request on, also in the middle of a run: `200` with the model;
`400 unknown model` for one the caller may not use or that isn't configured; `409` for an
archived conversation; `409 conversation_busy` when a message that names an agent is still
changing the model (the `PUT` waits a few seconds for it, then changes nothing).

### `GET /api/workspaces/{workspace}/conversations/{conversation}/continue-models`

The models a continue may name, for the owner of the conversation, now: `{"providers": [...]}`
in the shape of `GET …/models`, with the CLI models only where the caller has an account that can
run them (a connected account of their own, or one of the workspace's shared accounts, as the
member's account mode allows). It is worked out for this conversation with the account choice its next turn will make, the same code: a conversation that keeps its last account (account switching on) is offered what that account runs, and a shared account an admin pinned to one model offers only that model. The agent policy hides the models it refuses here as in `GET …/models` (a policy that can't be read is a `500`); the list is the one `continue` checks, so a model that is not in it is refused there, and a model the policy refuses is `403 agent_policy_model_denied`. `404` for a conversation the caller doesn't own, `409
conversation_archived` for an archived one.

### `GET` and `DELETE /api/workspaces/{workspace}/conversations/{conversation}/limit-wait`

The owner can see the due time of a pending automatic continuation as
`{"at":"2026-11-19T18:00:00.000Z"}`, or `{"at":""}` when none is pending.
`DELETE` cancels a pending wait and returns `204` even when there is none.
An admitted reply can be stopped with the usual stop action. Other members get
`404`, and an archived conversation returns `409 conversation_archived`.

### `POST /api/workspaces/{workspace}/conversations/{conversation}/continue`

Runs the conversation again on what it holds, with no new message: for a reply that failed (the
model's provider refused it, for a limit or an overload), on the model the body names, which may
be the one it already has. The body names a model from `continue-models` and the last entry, for example `{"model": {"provider": "cli-claude", "model_id": "default"}, "after_entry": 42}`:
the model is the one the run answers on, written together with the run's admission, so no other
model write can come between them, and `after_entry` is the id of the conversation's last entry
that is not a private note, as the caller saw it: the failed reply the caller is continuing (notes written after it neither hide it nor move it, and a note's own entry is never accepted). `202 {"submission_id": 12, "model": {"provider": "script", "model_id": "script-1"}}`, where `model` is the one the run was admitted on, which the web app shows; the
answer arrives through the events stream. The run keeps that model until it ends: a `PUT …/model` meanwhile is refused with `409 conversation_busy`, a CLI turn of the run is refused when its account choice no longer runs that model, and it is not moved to another account by a usage limit. Only the conversation's owner, and only while the
conversation is idle: `409 conversation_busy` while it works (a continue never queues, and a
refused one leaves the running work's model alone), `409 conversation_moved` when the conversation
has entries other than notes after `after_entry`, or an earlier continue already took that entry, even one that added nothing, such as one that was stopped (nothing is started), `409 conversation_queued` while the conversation is idle and a message sent during the failed reply is still queued behind it (a continue would answer that message and not retry the failed one; it stays queued and nothing is started, and the next message placed answers the queued ones first, each in its own turn, then gets its own reply; a working conversation is `conversation_busy` first), `409 model_unavailable` for a model that `continue-models` doesn't
offer now, `400` for a missing or malformed body or a model the caller may not use, `409
conversation_archived` for an archived one, `404` for one the caller doesn't own or that doesn't
exist. The archive is checked again, under a lock an archiving request takes too (a request that is cancelled stops waiting for it), immediately before the request goes to the agent runtime, so no archive finishes between the check and the run's start. Once the request holds the lock, its call to the agent runtime no longer depends on the browser: the browser leaving does not cancel it, and the lock is kept until the runtime has answered or the request's admission time has passed (a server shutdown still ends it), so an archive never finishes while the runtime can still admit the run. The web app offers it, with the models of `continue-models`, on a failed last
reply, and keeps its buttons disabled once the request is accepted, until the stream shows the
new run.

### `POST /api/workspaces/{workspace}/conversations/{conversation}/stop`

Stops the agent: messages still waiting are withdrawn and the running work is aborted; the
conversation goes on with the next message. `204` once the agent is idle. An archived
conversation can be stopped too, since archiving doesn't stop a running turn. A stop carries
on if the client goes away before the answer, for up to 30 seconds.

An owner's stop also records a stop for the conversation's queued and running children.
The scheduler aborts their outstanding turns and retries a failed abort. The parent's
`204` does not wait for those separate aborts. A participant cannot stop another
conversation through this route.

### `GET /api/workspaces/{workspace}/conversations/{conversation}/entries`

The conversation's history before the events stream's window, a page at a time:
`?before=<entry ID>` (the oldest entry the client has; without it, the newest entries) and
`?limit=` (1–100, default 50). `{"entries": […], "before": 41}`: the entries just before
`before`, oldest first, in the same shape as the view's `entries`, and `before`, the ID of the
entry just before the page, absent when the page starts the conversation. For the page before
that, ask with the page's first entry's ID as `before`. `400` for a bad `before` or `limit`.

The reply also has `turns`, one object per **finished** turn whose last entry is on the page
(never `null`; the shape is `ConversationEntriesPage`, with `TurnMetrics` for each turn). A turn
runs from a user message to the next one. Each has `first_entry` and `last_entry` (entry IDs),
`started_at`, `ended_at` and `duration_ms` (each absent when the runtime didn't record the time,
when the turn's last message has no recorded duration, or when the end isn't after the start), and the four counts `input_tokens`, `output_tokens`,
`cache_read_tokens` and `cache_write_tokens`. The time runs from the user's message to the last
message of the turn ending. A Pi turn's counts add up its assistant messages' usage. A turn
that ran on a CLI (a `cli_turn` call with its result) uses the counts the server saw from the
CLI, which the sidecar keeps in the result's `details.usage`, and never the estimate of the
placeholder model message beside it; a result with no usable counts adds nothing. The counts
are the CLI's own: Codex's `input_tokens` includes its cached reads, Claude Code's doesn't.
The counts are sums over every model call of the turn, so they say how much was spent, never how
full the context is. `last_call` (`input_tokens`, `cache_read_tokens` and `cache_write_tokens`;
absent when the engine gave none) is the context of the turn's **last** model call, which is the
figure for how full it is. A Pi turn's is the last assistant message with usable counts (a message
with no counts, or all zero, is skipped). A CLI turn's is the last `cli_turn` call's
`details.usage.last`, which the sidecar keeps from the server's `done` event, never the totals and
never an estimate: Claude Code's is the usage of its last assistant message on the main thread
(a subagent's messages are left out), Codex's the last `last_token_usage` of its session file after
a turn that reported usage, and OpenCode and Grok Build give none. A figure that is not a plain
count, or that is all zero, is left out. The same readers get it as the counts: anyone who may read
the conversation, a shared viewer too, and nobody else.
Daily totals (`/usage`) are unchanged: input and output only. A turn still running (no
message that ends it yet) is not listed, and one that began before the page is added up from the
older entries (at most three pages back; a turn longer than that is left out rather than
reported in part). A page that ends inside a turn lists nothing of that turn: the page with its
last entry does, with all of it; a page that ends right before a user message lists the turn
that came before, and one that ends right before a note lists it too if its last message ends it. Anyone who may read the conversation, a shared viewer too, gets the numbers
with the page, and nobody else does (`404 conversation_not_found` as for the entries).
The events stream carries no `turns`: a client that wants them asks for the newest page.

### `GET /api/workspaces/{workspace}/conversations/{conversation}/events`

The conversation as it changes, as [Server-Sent
Events](https://html.spec.whatwg.org/multipage/server-sent-events.html)
(`text/event-stream`, for `EventSource`). Each event's `data` is one JSON object, passed on
from the agent runtime unchanged:

1. `{"type": "value", "value": {…}}`: the conversation's view (its newest entries).
2. `{"type": "ops", "ops": […]}`: the changes of one or more commits, as Chord operations.
   Apply them with `applyImmutable(view, ops)` from `@earendil-works/chord/delta`; the
   server doesn't read them.
3. `{"type": "end", "kind": "…"}`: the stream is over. `stopped`, `aborted`, `ended`,
   `listener_error` and `failed` come from the agent runtime; `interrupted` is the server's,
   when the agent runtime restarted or broke the stream, the caller lost access, the login that
   opened the stream was signed out or revoked (a reconnect is then `401`), or the server is
   shutting down.

After an end, or any dropped connection, connect again: a new stream starts from the current
view, so nothing is missed. The stream starts with `retry: 2000`, so `EventSource`
reconnects after 2 seconds; it doesn't reconnect after a `404` or `503`, so a client retries
those itself. A comment line (`: heartbeat`) comes every 15 seconds, which keeps proxies from
closing a quiet stream; access is checked again each time (losing access ends the stream; a
database error only does after three checks in a row). A user holds at most 16 streams at
once, across their conversations: one more is `429`. A stream has no time limit, but a
client that leaves one event unread for a minute is disconnected. Events are passed on one at
a time, so a slow client slows the agent runtime's stream, which merges the changes it
holds back rather than queueing them.

## List, search and preview cloud files

A browser session lists, searches and previews a connected file source's items with
`POST /api/workspaces/{workspace}/files/{integration}/items` (body `{"folder": "…", "page": "…"}`,
folder default `root`), `POST …/items/search` (body `{"q": "…", "scope": "…", "page": "…"}`, a
query of 1–200 characters) and `POST …/items/{id}/content` (body `{}`; the reply is the file's
bytes). They are POSTs because each use is counted for the workspace's admins
([integrations.md](integrations.md#what-admins-see-of-cloud-file-use)), and a GET writes nothing;
the CSRF guard refuses one without `Content-Type: application/json`, and a GET on these paths is
`405`. A list or search returns `next` when there is more, sent back as `page`; only the request
with no `page` is counted.

## Send a Google Drive file to chat

`POST /api/workspaces/{workspace}/files/{integration}/items/{id}/send` accepts
`{"conversation_id": 123, "request_id": "drive-send-1"}` from a browser session. The
conversation must belong to the caller in the same workspace, and the caller must have a
connected Drive account and access to a space where the integration is allowed.
On success it returns `202` with the conversation submission response. An optional
`request_id` follows the normal message rules. Reuse it when retrying the same send.

The message contains the validated file reference. The agent reads the file through
the caller's connection. In a shared conversation, viewers and participants can read the
reference and the agent's reply under the conversation's existing access rules. The
reference grants no Drive access. The same CSRF and admission rules apply as for a normal
message.

### Delegated conversations

A session owner can send `delegate: true` and a `request_id` of 1 to 119 printable
ASCII characters (the runtime's 128-character limit less the prefix; a longer or empty
one is `400`) with a message to a private conversation using a server model. The
runtime sees the request as `delegate:<request_id>`, a namespace ordinary messages and
notes can't use (a `request_id` that starts with `delegate:` is `400`). The send is
admitted only if the conversation is idle at that moment: it asks the runtime to
refuse it while a turn runs (`409` with code `conversation_busy`), so no other message
can start a turn between the check and the submit. Each delegated send carries a fresh
proof that only the runtime's creation of the submission can return, so the server
knows whether this call created it. An exact retry of the same delegated send returns
the same submission and still succeeds while its turn runs. A request id that the
runtime already holds for a submission the server didn't record as a delegation, such
as an ordinary message sent before this namespace existed, or a delegation whose
record was already removed, is `409` and opens nothing. Only calls that carry that
live submission may open or act on children. The server records the request before it
dispatches the turn, so the turn's first call finds it. The agent runtime names the
submissions of the run that made each call (the `X-Taskto-Run-Inputs` header, set by
the sidecar and never by the model) and the server binds the call to the one that is
placed, in this conversation and under a recorded request; a delayed call from an
earlier turn is refused and never lands in a later one. Stop, sharing or archiving closes the request. An
ordinary message, even one containing instructions to delegate, grants nothing. A
parent keeps its 32 most recent delegations as the target for settled history (older
finished ones are removed with their jobs); a delegation that still has pending jobs
stays beyond that number until they settle. One delegation holds at most 128 jobs.

`GET /api/workspaces/{workspace}/conversations/{conversation}/children` returns
the private parent link and up to 128 recent child jobs. Each has an `id`, a
`round` and (after dispatch) a `conversation`. Group by `delegation` for a single
result at the parent’s `answer_entry`. The scheduler marks that result `joined`
once the opening submission and all jobs have settled. The result is stored
separately from the transcript so each read can check current access. A child's
`reply` is at most 8,192 characters, and it is cleared when the job is resumed, so a
joined result never shows an earlier round's reply. A job waiting on a question
retains its folder reservation and releases its execution slot.

Send `{ "id": 4, "round": 1, "text": "Blue" }` to `POST …/children/answer`
as the owner to continue a waiting job. A stale or repeated answer returns 409.
To stop only that waiting job, the owner can send `{"id":4,"round":1}` to
`POST …/children/stop`. A question that is no longer waiting returns 409.
An owner's answer becomes a user message. Replies from the parent agent carry
their source explicitly. Neither route answers a CLI permission request.

In the web app choose **Allow child conversations for this message** beside the
message box, then describe the conversations to open and the work for each.
The choice resets after sending. A link on each child returns to its parent.
Use **Later** to fold a question and **Answer** to bring it back. **Stop all**
stops the parent and its outstanding children. Delegated turns use server
models. If a linked conversation subsequently uses a CLI, a pending permission
shown in the strip still requires the owner's separate Allow or Deny action
on that conversation.

### Folder skill discovery and private chat binding

A browser session with read access can use
`/api/workspaces/{workspace}/spaces/{space}/folder-skills`.

- GET with optional `prefix` (a relative folder path) returns an array of skills with
  scope `folder`, the file path in `origin`, `folder`, and `digest` (SHA-256).
  An enabled choice has a negative ID distinct from ordinary skill IDs.
- POST `{path,digest,enabled}` enables the reviewed file for the caller or removes
  their choice. POST `{path,digest,conversation}` instead binds the caller's unshared,
  active conversation to the folder of an enabled file. Both return 204. The binding
  is permanent. The server derives the folder and never executes the file.
  Removing a choice reads nothing from the source: it works while the file is hidden
  from agents, changed or deleted.
- GET `/api/me/workspaces/{workspace}/folder-skills` (any member) lists the caller's own
  choices as `{"approvals": [{id, space_id, folder, path, name}]}`, whatever the source's
  state. DELETE `/api/me/workspaces/{workspace}/folder-skills/{id}` revokes one and
  returns 204. A choice of someone else, or one already revoked, is
  `404 skill_not_found`. A revoked choice no longer counts toward the 200.
- GET `/api/me/workspaces/{workspace}/skills/available?conversation={id}` includes
  matching folder choices only for the owner of the bound chat.

### `POST /api/workspaces/{workspace}/assistant-requests/{request}`

The token owner's browser session accepts or declines a pending conversation
request with `{"accept":true}` or `{"accept":false}`. The inbox item of kind
`assistant_request` supplies the client, host label, title, prompt, model choices,
request ID and, when the request has attachments, `files` (their paths, one per line). Push carries only the notification ID and kind. A decision returns
204, a missing, expired, stale or already answered request returns 404, and a
failed start returns 503. A request for a coding CLI (`provider` `cli-…`) is checked again when it is
accepted, and a refusal leaves it pending: `409 assistant_cli_busy` while another CLI turn of the
token runs, `409 assistant_cli_unavailable` when the CLI can't run for an assistant (not container
mode, not installed, not signed in on the server), and `403` `agent_policy_model_denied`,
`agent_tool_denied` or `budget_exceeded` as for the owner's own turns. If the start's outcome is
unknown the request counts as accepted and is never offered again. A request whose attached file has changed or is no longer available
returns `409 assistant_request_files`, starts nothing and stays pending, so it can still be
declined. Each decision consumes the original request and records
the token, request ID, outcome and number of attachments in the audit log. It cannot alter the prompt.
A request that proposes an account also has `account`, with `account_label` and `account_number` while it is
still one of the owner's connected accounts. One with `action` `switch_cli_account` moves the
conversation named in `conversation` to that account. `from_provider` and `from_model` say what it is on now. It is applied once: `404` when the assistant no longer controls
the conversation, `409 assistant_switch_ended` when the conversation's model changed since or the change could not
be confirmed (the request ends as failed), `409 conversation_busy` while it works, and the refusals of a coding CLI above,
which leave it pending.
A batch from `open_conversations` is one request: the inbox item carries `batch`
(the number of conversations), their titles and a short summary of the prompts.
Accepting starts every conversation that has no unfinished prerequisite and
records the count in the audit log, declining starts none, and there is no
per-conversation choice. Start failures after acceptance do not change the 204;
the rest start when the assistant next polls.

An answer to a model's question has no route here: only the token that opened the
conversation answers it, over MCP ([questions](mcp.md#questions)).

### `POST /api/workspaces/{workspace}/assistant-routines/{request}`

Only the routine and token owner's browser session may send `{"accept":true}` or
`{"accept":false}` for a routine request from the inbox. The item carries the
requested action, routine, version, prompt and schedule. Acceptance applies to that
version only (409 if changed). The decision, audit entry and any scheduling or
deletion commit together. Returns 204 on success, 404 on a missing, stale or
already answered request. Manual runs keep the usual once-per-minute limit.

### MCP OAuth

With a public HTTPS origin, `/.well-known/oauth-protected-resource/mcp` and
`/.well-known/oauth-authorization-server` advertise the resource and issuer.
`POST /oauth/register` accepts a public client's name and one to four exact
callback addresses (HTTPS or HTTP on localhost or 127.0.0.1, without credentials,
query or fragment). The server signs the registration and never contacts the host.

Open `/oauth/authorize` with the client ID, exact redirect URI, response type
`code`, resource equal to the public MCP URL, S256 code challenge, optional scope
`mcp` and optional state. The browser sends the query string as `query` to
`POST /api/me/assistant-consent` to see the name and destination. Only a browser
session can then send the same query with `allow`, `assistant` and
`read_conversations` to `POST /api/workspaces/{workspace}/assistant-consent`.
An `assistant` with `cli` `ask` is `400 bad_request` there: only Settings turns it on.
The callback host comes from the registration. A refusal returns a redirect
with `access_denied` and issues nothing. Approval creates an audited restricted
token and returns a redirect containing a one-time code. Both include the issuer
and any state. The client sends an authorization code form to `POST /oauth/token`
with client ID, exact redirect URI, resource and code verifier within one minute.
The exchange checks the grant again and returns a 30-day bearer token.

### Private key requests

In a private chat the agent or a server-hosted CLI can call
`request_secret(name, purpose, where_to_get)`. Use a label and plain text instructions.
Never put a credential into those arguments. Treat the displayed instructions as
untrusted. A save creates a personal key. The agent gets only `{"name":"SERVICE"}`
and no right to use it. Workspace tokens and paired computers cannot request keys.

While the turn is running the owner's web session checks
`GET /api/workspaces/{workspace}/conversations/{conversation}/key-request`.
A pending card has an opaque `id` and the three arguments. An absent card returns
204. The card lives in memory for up to 50 seconds or until the tool disconnects.
POST to that same path with the card id and either `value` or `cancel: true`.
Success is 204. The server rechecks the session and private ownership in the save
transaction. Sharing even with a viewer prevents a save. A stale reply returns
404. Saving never replaces an existing key. The password field is separate from
chat, drafts and pending sends. Neither the field nor its submission is a message.

## SCIM provisioning

A workspace admin makes the workspace's SCIM token, which an identity provider then uses on the
SCIM routes ([design](scim.md)). The token, the check of it, the Users resource and the flat Groups resource
with its admin mapping are served.

### The SCIM token

At most one per workspace, 256 random bits, `scim_` and 43 characters of base64url. The server keeps it sealed with
the server key and bound to its workspace. It is shown **once**, in the reply that makes it, and never again: every
other reply says only `{"token": "set"|"not set"}`. Not cached.

- `GET /api/workspaces/{workspace}/scim/token`: `{"token": "set"|"not set", "id": "…"}`. The `id` is 16 hex characters, made
  at random with each token, not secret and not derived from it; it is `""` when there is no token.
- `POST /api/workspaces/{workspace}/scim/token` with `{"current": "<id>"}`: makes the token, or replaces it, which ends the
  old one at once. `current` is the `id` the caller last read, `""` for a workspace with no token; the body is required.
  `201` with `{"token": "set", "value": "scim_…"}`. When the stored `id` is another one (the token was made, replaced or
  revoked since, even if it was made again), nothing changes and the answer is `409 scim_token_changed`; the check is in
  the transaction of the change.
- `DELETE /api/workspaces/{workspace}/scim/token` with `{"current": "<id>"}`: removes it. `200` with
  `{"token": "not set", "id": ""}`, also when there was none; `409 scim_token_changed` when another token is there.

Workspace admins only, in a browser session: a member gets `403 admin_only`, someone who isn't a member
`404 workspace_not_found`, an access token `403 token_refused` (even beside a session cookie), and the SCIM token itself
opens none of these. The admin role is checked again in the transaction of the change. Each change records
`scim_token_created`, `scim_token_rotated` or `scim_token_revoked` in the workspace's audit log in the same transaction,
with no details; a refused request, and a revoke of a token that wasn't there, record nothing.

### The SCIM routes

Under `/scim/v2/workspaces/{workspace}/`, outside `/api`. Every route is authenticated by the workspace's token as
`Authorization: Bearer scim_…` and by nothing else: no session, no access token, and no other workspace's token. The
checks run in this order, and each stops the request:

1. At most 600 requests a minute per client address (an IPv6 client counts as its /64): `429 scim_rate_limited` with
   `Retry-After`.
2. A body over 1 MiB: `413 scim_too_large`. A body of unknown length (chunked) is read up to the cap, and refused at once
   when it goes over, before the token is looked up.
3. No token, or one that isn't the workspace's, or a header that isn't a single `Bearer scim_…`, or a workspace that has no
   token, had one revoked, was deleted, never existed or isn't a number: the same `401 scim_token_required` with
   `WWW-Authenticate: Bearer`, so the answer doesn't say which workspaces use SCIM. The token is compared in constant
   time, as a keyed hash.
4. At most 1200 requests a minute per workspace, counting only requests that carried its token:
   `429 scim_rate_limited`.

Replies are `application/scim+json`, not cached, and errors have the SCIM 2.0 error shape,
`{"schemas": ["urn:ietf:params:scim:api:messages:2.0:Error"], "status": "401", "detail": "scim_token_required"}`: the
`detail` is the API's stable code. A path the SCIM surface doesn't serve answers `404 not_found` in the same shape, after the checks above. The base path with
no trailing slash (`/scim/v2/workspaces/{workspace}`, `/scim/v2`) goes through the same checks and is never redirected.

- `GET /scim/v2/workspaces/{workspace}/ServiceProviderConfig`: what is supported: `patch` and `filter` (with
  `maxResults` 200); no bulk, sort, ETag or password change. `GET …/ResourceTypes` and `GET …/Schemas` describe the one
  resource, `User`.

### The SCIM Users

A person is a `User` of this workspace's directory when their workspace membership has `source = scim`, or when the
directory deactivated them (their resource is kept, with `active: false`). The `id` is the account's id, as text. A member
who joined by invite is `manual` and is not a `User` until an admin [hands them over](#handing-a-member-to-the-directory):
every route below answers `404 scim_user_not_found` for them and for a person of another workspace, the same answer for both.
All of them are after the checks of [the routes](#the-scim-routes) and have the SCIM error shape, with a `scimType` where
the standard names one.

A user resource: `id`, `externalId`, `userName` (the email address, in lower case), `displayName` and `name.formatted` (the
same), `emails` (one, `work`, primary), `active`, `meta` (`resourceType`, `created`, `location`). `active` is true while the
person is a member of this workspace and their account is not disabled.

- `POST Users` with `userName` (an email address) and `externalId` (required; the identity provider's identifier of the
  person, which must be the `sub` of their OpenID Connect ID token), and optionally `displayName` or `name`, and `active`
  (a boolean, or `"True"`/`"False"` as a string as Microsoft Entra ID sends it; default true). The identity is the
  provider's issuer, which is the server's one single sign-on provider, and `externalId`. It makes the account with no
  password, binds the identity, adds the person as `member` with `source = scim` (with their private space) and answers
  `201` with `Location`. `409 scim_provider_required` when the server has no single sign-on provider or more than one;
  `409 scim_user_exists` (`scimType` `uniqueness`) when the email belongs to another account, linked or not, or has a
  pending invite to another workspace, or the identity belongs to a person who is a `manual` member or whom this workspace's
  directory doesn't hold (an account another workspace's directory made, or one no directory made): nothing is written and
  the reply says nothing of the person. The error also tells the token that an address has an account on the server; that is
  accepted. A person with this identity who is already a user of the directory is
  answered with their resource and `200`, and nothing changes. One whose membership the directory ended is added back as
  `member`, with their account enabled when this workspace's directory had disabled it, and `200`; `409 deletion_pending`
  when their account is being deleted.
- `GET Users/{id}`.
- `GET Users`, with `startIndex` (from 1) and `count` (0 to 200, 100 if omitted) and the one filter `userName eq "…"`
  (the attribute and `eq` in any case, the value an email address in any case). Any other filter is
  `400 scim_invalid` with `scimType` `invalidFilter`. The reply is a `ListResponse`: `totalResults` counts every match, a
  `count` of 0 returns none.
- `PUT Users/{id}` and `PATCH Users/{id}` change `userName` (the email address), `displayName` or `name`, and `active`;
  anything else is accepted and ignored. A `PUT` is applied as the same change, so an attribute it doesn't send is left as
  it is; an `externalId` that differs from the stored one is `400 scim_invalid` (`mutability`). A `PATCH` has `Operations`:
  `op` in any case, `add` or `replace` (a `remove` is ignored; another `op` is `400`, `invalidSyntax`); with a `path`
  (`active`, `userName`, `displayName`, `name.formatted`, `name`, also with the User schema's URN in front) or with no
  `path` and a value that is a map of those attributes; `active` as a boolean or the string `"True"`/`"False"`. The reply is the
  resource, `200`. The email address and the name belong to the account, so they are changed only when the person belongs to
  no other workspace; for someone who does, the request is accepted and they are left as they are. An email that another
  account has, or that has a pending invite to another workspace, is `409 scim_user_exists`.
- `active: false` ends the person's membership of this workspace as an admin's remove does (their access tokens, their
  shared-space memberships **whatever their source**, and their conversation shares in this workspace), and disables the
  account, ending its sign-ins, only when it was their last workspace. `active: true` adds them back as `member` with
  `source = scim`, and enables an account this workspace's directory disabled (an account an admin disabled by hand stays
  disabled, even when that admin has been deleted, and so does one another workspace's directory disabled). Neither
  deletes the account.
- `DELETE Users/{id}` ends the membership the same way, never disables the account, and drops the directory's resource:
  `204`, and a later `POST` with the same identity adds the person back, with the same account (the server keeps only that
  this workspace's directory held the person). It never deletes the account.
- When the removal would leave the workspace with no admin who can sign in: `409 scim_last_admin`, nothing changes, and
  `scim_sync_refused` is recorded.

Every change records its audit event in the same transaction, as the provisioning client (`actor_kind` `provisioning`,
no `actor_id`) ([audit.md](audit.md)); a request that changes nothing, such as a repeated `POST` or a `PATCH` to the state
that is already there, records nothing.

#### Handing a member to the directory

`POST /api/workspaces/{workspace}/scim/members/{user}` with `{"external_id": "…"}`: a workspace admin, in a browser
session (an access token is `403 token_refused`), binds the member's account to the server's single sign-on provider and
this `external_id`, and turns their membership into `source = scim`, so the directory sees them. `204`; repeating it for
a person already handed over changes nothing. `404 member_not_found` for someone who isn't a member,
`403 scim_adopt_elsewhere` when the member also belongs to a workspace the admin doesn't administer (an identity bound
lets whoever controls it sign in as that person, so the admin must administer every workspace of theirs, as for a reset
link or a disable), `409 scim_provider_required` as above, `409 scim_user_exists` when the identity is another account's or the
account already has any other identity. The admin role is checked again in the transaction, and `scim_user_adopted`
is recorded in it (the admin is the actor).

### The SCIM Groups

A group is flat (no nesting) and belongs to one workspace; `id` is the group's id as text. Every route answers
`404 scim_group_not_found` for a group of another workspace, the same as for one that doesn't exist. A group grants
nothing until an admin [maps it](#group-mappings).

A group resource: `id`, `externalId` (when the client sent one), `displayName`, `members` (each `value`, the user's
`id`, with `display`, `type` `User` and `$ref`; omitted when the request has `excludedAttributes=members`) and `meta`
(`resourceType`, `created`, `location`).

- `POST Groups` with `displayName` (required, at most 255 characters, unique in the workspace: `409 scim_group_exists`,
  `scimType` `uniqueness`) and optionally `externalId` and `members`. `201` with `Location`. At most 2000 groups of
  5000 members each.
- `GET Groups/{id}`; `GET Groups` with `startIndex`, `count` (0 to 200, 100 if omitted) and one filter, `displayName eq "…"`
  or `externalId eq "…"`; any other is `400 scim_invalid` (`invalidFilter`).
- `PUT Groups/{id}` replaces the name and the members (the client's list is the whole list). `PATCH Groups/{id}` has
  `Operations`, applied in order, with `op` in any case: `add` or `replace` with `path` `members` and a list of
  `{"value": "<user id>"}`, `remove` with `path` `members` and a list (or none, which empties the group) or with
  `path` `members[value eq "<user id>"]`, and `add` or `replace` of `displayName` and `externalId` by `path` or by a map
  with no `path`. Anything else is ignored; another `op` is `400`. `DELETE Groups/{id}` is `204`.
- A member is the `id` of a person this workspace's directory manages. Anyone else (a `manual` member, a person of
  another workspace, an id that doesn't exist) is `400 scim_invalid` (`invalidValue`) and nothing changes. Removing a
  person who isn't in the group is not an error.
- The change and what it grants or withdraws are one transaction. A change that would leave the workspace with no admin
  is `409 scim_last_admin`, nothing changes (the group keeps its members) and `scim_sync_refused` is recorded. Repeating a
  request that changes nothing changes nothing and records nothing.

Every change records its events in the same transaction as the provisioning client ([audit.md](audit.md)); a refused
request records none of them.

#### Group mappings

Admin routes in a browser session (`RequireAdmin`; an access token or the SCIM token is refused), not cached:

- `GET /api/workspaces/{workspace}/scim/mappings`: `{"groups": [{"id", "name", "members", "role", "spaces": [{"space_id",
  "name", "role", "archived"}]}]}`, `role` being `"admin"`, `"member"` or `null`.
- `PUT …/scim/mappings/{group}/role` with `{"role": "admin"|"member"}` and `DELETE …/scim/mappings/{group}/role`.
- `PUT …/scim/mappings/{group}/spaces/{space}` with `{"role": "editor"|"viewer"}` and `DELETE …/spaces/{space}`.

`204` on success, also when nothing changes (then nothing is recorded). `404 scim_group_not_found` for a group of
another workspace, `404 space_not_found` for a space that isn't a live shared space of this workspace, `400 bad_request`
for another role, `403 admin_only`, and `409 scim_last_admin` when clearing or changing a mapping would leave the workspace
with no admin. The Settings → Members screen is a client of these routes. A mapping change reconciles the group's people at once and records `scim_group_mapped` (the admin is the
actor) with `scim_group_applied`.

What a mapping grants: a role `admin` makes its people admins, and a person made admin by a group is made a member again
when no group says `admin` any more (a role an admin set by hand stays); a shared-space mapping puts its people in the
space with `source = scim`, the widest role of the groups that map it, and removes only those rows when the groups let go.
A row an admin made or changed by hand is `manual` and a group never changes or removes it ([the marker](scim.md#the-source-marker)).

## Directory sync

A workspace admin connects the workspace to the Google Workspace directory it pulls people from
([design](directory-sync.md)). The credentials are the admin's own Google Cloud OAuth client (its ID and secret) and the
refresh token its consent gave; they are sealed with the server key and bound to the workspace, and no reply ever
returns them.

- `GET /api/workspaces/{workspace}/directory`: `{"connection": "set"|"not set", "id": "…", "provider": "google",
  "client_id": "…", "redirect_uri": "…", "last_run_at", "last_outcome" (`ok` or `failed`), "last_error", "created",
  "updated", "deactivated", "removed", "skipped"}`. `id` is a random 16 hex characters, not secret, `""` with no
  connection. `redirect_uri` is the address to register at Google as the client's authorized redirect URI
  (`<public URL>/directory/google/callback`), `""` while the server has no public `https` address. `last_error` is one of
  `consent_revoked`, `directory_refused`, `unreachable`, `empty_directory`, `removals_held`, `incomplete`, `timed_out`, `unexpected`, never text from Google.
- `POST /api/workspaces/{workspace}/directory/google/start` with `{"client_id", "client_secret", "current": "<id>"}`:
  begins the consent. `current` is the `id` the caller last read, `""` for no connection. `200` with `{"url": "…"}`, the
  Google consent address (read-only directory scope, offline access, PKCE) for the browser to go to; it also sets the
  `taskto_directory` cookie that binds the attempt to this browser. The attempt lives in memory for 10 minutes, one per
  workspace and session, at most 3 for a person and 10 starts per person in 10 minutes, and is used once. `400 directory_invalid` for a client ID or secret that isn't valid,
  `409 directory_needs_public_url` when the server has no public `https` address, `409 directory_changed` for a stale `current`,
  `429 directory_busy` over the person's or the server's limit.
- `GET` and `POST /directory/google/callback`, outside `/api`: Google sends the browser back here. The `GET` shows a page with
  one button (the request is only read), and the `POST` of that button finishes: it checks the cookie against the `state`,
  that the same login in the same browser began it, exchanges the code with the client's secret and the PKCE verifier,
  refuses a token with a scope that isn't read-only or without the directory scope, seals the refresh token and connects.
  A failure is a page, not JSON, in English or Brazilian Portuguese by the person's language, with the same status
  and code (`data-code` on the page's `main`): `400 directory_consent_state` for an attempt that expired, isn't this login's
  or was used, `502 directory_consent_refused` when Google doesn't connect, `403 admin_only`, `409 directory_changed`,
  `409 directory_needs_public_url`, `429 directory_busy`. The `taskto_directory` cookie is cleared when the attempt
  finishes and when it fails, except for a cross-origin refusal (`403 cross_origin`), which leaves it, so another site can't
  end an admin's attempt.
- `DELETE /api/workspaces/{workspace}/directory` with `{"current": "<id>"}`: disconnects. `200` with the status, also when
  there was no connection; `409 directory_changed` when another connection is there. The people already provisioned stay.
  The refresh token is revoked at Google (`oauth2.googleapis.com/revoke`) after the change, best-effort: a failed revoke
  doesn't fail the request. Google's revoke ends the whole grant of the user to the OAuth client, so on a new connection
  the replaced token is revoked only when the new connection has another client ID, and the new token of a change that
  fails after Google gave it only when the workspace holds no connection with the same client ID.

Workspace admins only, in a browser session: a member gets `403 admin_only`, someone who isn't a member
`404 workspace_not_found`, an access token `403 token_refused`. The admin role is checked again in the transaction of the
change. A connection or a disconnection records `directory_connected` (`provider`, `replaced`) or `directory_disconnected`
(`provider`) in the workspace's audit log in the same transaction; a refused request, and a disconnect when there was no
connection, record nothing.

## Workspace keys

Workspace admin sessions manage keys in Settings → Integrations → Workspace keys.
A person can also add a private key directly from Settings → Personal keys.
Workspace keys and personal keys are independent. Neither vault enters personal
or workspace exports. Back up the database and server key securely.

- `GET /api/workspaces/{workspace}/shared-keys` lists `keys` with `id`, `name`,
  `version`, `source`, `connector` and `users` (member IDs). Values and connection
  settings are write-only. Clients must discard cached lists when accounts change.
- POST to the same URL with a short `name` (personal key rules, up to 40 characters),
  `source` set to `local`, `value` and `users`. The maximum is 100 keys and 100
  active members per key. To bind one MCP action at creation include `endpoint`
  (public HTTPS, default port, no credentials, query or fragment), `tool` and
  `header` (`bearer` or `x-api-key`). Keep credentials exclusively in `value`.
  Without a connector the entry grants no tool access. Registration stores a
  binding without contacting the destination.
- PATCH `…/shared-keys/{id}` with the latest `version` and replacement `users`.
  An empty list revokes every grant. Leaving a workspace removes the grant.
  Rejoining does not restore it. The version changes when grants are removed.
- DELETE `…/shared-keys/{id}` removes the entry and grants. Recreate to change
  the destination or rotate a key. Revoke the old credential with its issuer too.

Writes return 204. A conflicting name, stale version, invalid member or limit
returns 409. Admin access is checked again in the transaction.

### Optional 1Password service account

An administrator can choose 1Password as the source of a workspace connector
key. Send `source` set to `onepassword`, the service account token in `value`,
and the field reference in `reference` to the same shared key POST route.
Use `op://vault/item/field` or `op://vault/item/section/field`. Each part is an
ID or a simple name containing only letters, digits, underscores and hyphens.
Create a **read-only** service account in 1Password with access to a dedicated
vault containing just the intended credential. TaskTo performs only reads.
It cannot verify whether the account also has write privileges.

The server checks a read before it commits the binding, then seals the service
account token and reference together. It resolves the field anew for each
authorized tool invocation. The resolved value goes only into the approved
connector header. Only the location and grant metadata appear in Settings.
A missing provider, failed check or invalid field returns
`503 vault_provider_unavailable` at registration. A subsequent lookup failure
prevents the MCP request. There is no fallback to a local value, and local keys
continue working independently. Revoke service accounts in 1Password when
removing or rotating keys.

See [the server setup](cli-tools.md#enabling-1password) before enabling this source.

### Signed skill releases

`GET /api/workspaces/{workspace}/skill-gallery` lists current signed skills including
the full `body` and the catalog hash `revision`. With `scope` (`user`, `workspace` or
`space` with `space_id`) each skill's `updates` lists the IDs of the caller's copies in
that scope that **Update** can replace now: installed from this gallery's current URL and
signing key, unedited and older than the listing. It is empty for a scope the caller
cannot manage, and never carries the address or the fingerprint. Send that revision to
`POST /api/workspaces/{workspace}/skill-gallery/{id}/install` with `scope` set to
`user`, `workspace` (admin) or `space` (writer, include `space_id`). Add `replace`
with the installed skill ID to update an unedited copy from that publisher. Updates
require a newer version. An ordinary installation without `replace` creates a new
copy and accepts older clients that omit the revision. The reply is 201 with the skill.

For `scope: "folder"`, send `space_id`, `revision` and `folder` (relative path or
an empty string for the root). This creates a document in a writable space and no
activation. Existing documents, hidden paths and attachment paths are refused.

## Starter packs

Three routes list, preview and apply a [starter pack](starter-packs.md), all for a workspace admin with a browser session
(`403 admin_only` for a member, `403 token_refused` for an access token, `404 workspace_not_found` for a workspace the caller is not in), and
every reply is `no-store`:

| Route | What it does |
|---|---|
| `GET /api/workspaces/{workspace}/starter-packs?locale=en` | The bundled packs in that language (`en`, the default, or `pt-BR`; `400 starter_pack_locale` for any other): the reply is `StarterPackList`, `locale` and `packs`, each with `id`, `version`, `name`, `description`, `counts` (`spaces`, `boards`, `glossaries`, `skills`, `apps`) and `items`, each only a `key`, a `kind` and `applied`, true when the workspace's ledger has a row for that item. It holds no text of an item and writes nothing. |
| `POST /api/workspaces/{workspace}/starter-packs/{pack}/preview` | Body `{"locale", "selected"}`, `selected` being the item keys the admin chose (none by default). Answers `StarterPackPlan` below. It is a POST only because it carries a body: it writes no row, no file and no audit event. |
| `POST /api/workspaces/{workspace}/starter-packs/{pack}/apply` | Body `{"locale", "selected", "digest"}`, the `digest` being the one of the plan the admin saw. Answers `StarterPackResult` below. Audited once, in the apply's transaction, and not at all when it makes nothing or is refused. |

An unknown pack is `404 starter_pack_not_found`. The two POSTs take a JSON body of at most 16 KiB (`400 invalid_json`, unknown
fields refused) and are limited per admin: 60 previews and 20 applies a minute, then `429` with `starter_pack_rate_limited` and a `Retry-After`.
Only one apply runs in a workspace at a time: a second one that arrives meanwhile (a double click, or two admins) is `409` with `starter_pack_busy` and
nothing written, and a retry finds the first one's items `applied`, since an apply is idempotent through the ledger.

A refused item says why in its `reason`, and each reason has an error code of the same name that the web app translates as
`errors.starter_pack_<reason>`: `starter_pack_not_writable`, `starter_pack_limit`, `starter_pack_quota`, `starter_pack_workspace_closing`,
`starter_pack_template_missing`, `starter_pack_needs_item`, `starter_pack_not_supported_yet`, `starter_pack_write_refused`,
`starter_pack_write_failed`, `starter_pack_template_not_allowed`, `starter_pack_template_without_roles` and `starter_pack_needs_board`.
None is sent as an HTTP error: they are the `reason` of an item of a `200` reply.

The plan is `StarterPackPlan`: the pack's `pack_id`,
`pack_version`, `locale`, `name` and `description` in that language, and `items`, one per space, board, glossary
(`<space key>:glossary`), app and skill of the pack, in the pack's order. An item has its `key`, `kind`
(`space`, `board`, `glossary`, `skill`, `app`), `parent` (the key of its space), its text in the chosen language
(`name`, `title`, `description`, `body`, and `template` with `template_version` for an app), its `state`
(`create`, `applied`, `removed`, `not_selected`, `name_in_use`, `skipped_exists`, `refused`), a `reason` when it is refused
(`not_writable`, `limit`, `quota`, `workspace_closing`, `template_missing`, `template_not_allowed`, `template_without_roles`, `needs_board`, `needs_item`, `write_refused`), `app` (for an app, the template's summary and its `roles`), `starts_disabled` (for a skill, always true: it is made disabled), `terms` (for a glossary, the terms dictation will use), `selected`, `needs` (the keys it
depends on) and `missing` (the ones of them that are neither selected nor applied).

A preview is for a workspace admin only (`403 admin_only` for anyone else, checked again in the preview's read transaction) and writes
nothing: no row, no file and no audit event. Every database fact of the plan comes from that one transaction; whether a space
has a `glossary.md` (`skipped_exists`, and a glossary's `applied` or `removed`) is read from the knowledge base's store at that
moment and is not part of its snapshot. Its errors are `starter_pack_not_found` (`404`) for an id the server doesn't bundle,
`starter_pack_locale` (`400`) for a language other than `en` and `pt-BR`, and `starter_pack_item` (`400`) for a selected key that is not an
item of the pack.

The reply also carries `digest`, a SHA-256 of the plan. Applying takes
the digest the admin saw and refuses a plan that changed since with `starter_pack_changed` (`409`, nothing written), except when every item the
admin selected is by now applied. It makes the `create` spaces and boards and answers `StarterPackResult`: `pack_id`, `pack_version`, `locale`,
the counts `created`, `applied_before`, `skipped` and `refused`, and `items` (`key`, `kind`, `state`: `created` or the plan's states, and `reason`).
An app is installed as a draft from its bundled template after the claim, with its ledger row in the install's own transaction (see [starter packs](starter-packs.md#applying-the-apps)): no records, approval, integration binding or live release, and only the template's roles; its item is `created`, `applied`, `name_in_use` or `refused` with a `reason` (`not_writable`, `workspace_closing`, `limit`, `write_refused`, `write_failed`). A workspace skill is created after that transaction through the skills store (its admin check and `skill_created` event), disabled and with the origin `pack:<id>@<version>`, which the plan's item says with `starts_disabled`; its item is `created`, `skipped_exists` (a skill of that name exists in the workspace; never changed), or `refused` with `limit` and the code `too_many_skills` when the workspace is at its cap, `write_refused` or `write_failed`. An app or a skill item is refused with the reason `not_supported_yet` when the service has no apps service or no skills store. A glossary is written to the space's `glossary.md` through the knowledge base
after the transaction that made the spaces and boards, never over an existing file (the item is then `skipped_exists`) and subject to the upload
secret scan and the storage quota; its item is `created` (with `secret_findings`, each a `kind` and a `line`, when the scan is on `warn` and found something), `adopted` (a crashed apply's own write, found again and recorded without writing; see
[starter packs](starter-packs.md#applying-the-glossary)), `skipped_exists`, or `refused` with a `reason` (`not_writable`, `quota`, `workspace_closing`, `write_refused` or, for a failure the server did not expect, `write_failed`) and the error `code` where there is one. The admin role and the workspace's state are read again right before the write. One
`starter_pack_applied` event is audited with the counts only, and an apply that made nothing audits none; an unfinished application of a crashed apply is ended, and its event recorded, by the next apply of the workspace.
