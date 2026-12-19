# Directory sync from Google Workspace

Google can't push SCIM to a self-hosted app, so a workspace that uses Google Workspace gets its
people the other way round: an admin connects the workspace once, and the server **pulls** the
Google directory (the Admin SDK's Directory API) on a schedule and feeds what it finds through
the same provisioning service the [SCIM Users routes](scim.md) use. The people, the cascade,
the last-admin guard and the audit events are therefore the ones SCIM has; only the source
differs.

What is built: the consent flow and the Settings → Members panel that start it
([below](#connecting-from-settings)), the pull, the schedule, the sealed connection and its audit
([below](#the-connection)). Groups are not synced: SCIM Groups and the group mappings are not
built yet ([scim.md](scim.md#order-of-work)), so a follow-up adds them on the same pull with the
group scope.

## Which consent: the admin's own Google Cloud client

The pull needs a Google credential that may read the directory. Three ways were considered:

| | Secrets | Self-hosted install | Verdict |
|---|---|---|---|
| The managed sign-in broker ([oauth-broker.md](oauth-broker.md)) | the project's shared client secret, in the broker | needs the project's broker for every install | no: it would make the broker a hard dependency of a feature that is about the company's own directory, put every company's directory tokens through a third party, and need Google to verify a shared client for the directory scope |
| A service account with domain-wide delegation | a service-account key, which Google organizations created since 2024 refuse to issue by default | works | no: the key is the long-lived, powerful kind of secret, and the default policy blocks it |
| **The admin's own OAuth client** (a Google Cloud project of the company, consent screen of type *Internal*) | the client's secret and the refresh token it gives, held only by the instance, sealed | works with no outside party | **yes** |

An *Internal* consent screen needs no Google verification and its refresh tokens don't expire
after a week, since only people of that Google Workspace can consent. The client ID, the client
secret and the refresh token are the company's own; nothing of them is in the repository, in
the broker or in any request the project's servers see.

## The connection

A workspace has at most one connection. Making one is for a workspace **admin**, in a session
(`directory.Service.Connect`); the admin's own client ID, client secret and the refresh token
the consent gave are checked for shape, sealed with `serverkey` and bound to the workspace and
the connection (a row copied to another workspace doesn't open), and never returned: the status
says `"set"` or `"not set"`, the client ID (which is not a secret), when and how the last pull
went and how many people it created, updated, deactivated, removed and skipped.

- Read-only scopes only: `admin.directory.user.readonly`. A token that carries any scope outside
  a short list of read-only and identity scopes, or that lacks the directory scope, is refused
  before anything is read (`directory_refused`). The client only ever sends `POST` to the token
  endpoint and `GET` to `users`.
- Replacing and removing a connection name the one the admin saw (`current`, its random id), so
  two admins can't undo each other unseen (`ErrChanged`); removing one that isn't there succeeds.
- Both are audited in the transaction of the change as `directory_connected` (with `replaced`)
  and `directory_disconnected`, with no client, secret or token in the event; a refused one
  (not an admin of that workspace, a stale id, credentials that aren't valid) records nothing and
  changes nothing.
- Disconnecting stops the pulls. The people already provisioned stay as they are, managed by the
  directory (their memberships are `scim`), until an admin removes them or a SCIM token takes
  them over.

## Connecting from Settings

Settings → Members has a **Directory sync** panel for admins (`web/src/settings/DirectoryPanel.tsx`).
The admin creates an OAuth client of type *Web application* in their own Google Cloud project, with the
Admin SDK API enabled and the redirect address the panel shows, `<public URL>/directory/google/callback`,
and pastes the client ID and secret into the panel. The routes, all in `internal/directory/http.go`
([api.md](api.md#directory-sync)):

- `GET /api/workspaces/{workspace}/directory` is the status; `POST …/directory/google/start` takes
  the credentials and answers the Google address to send the admin to; `DELETE …/directory`
  disconnects. All three are `RequireAdmin` and a browser session only: an access token is
  `token_refused`.
- The consent is the authorization-code flow with PKCE and a `state`. The attempt is kept in memory
  only (ten minutes, one per workspace, at most 256, bound to the workspace, the admin and the
  session that began it), so a restart ends it; the client secret is not stored until Google has
  answered with a refresh token, and then `Connect` seals it in the transaction that audits it.
- The callback is `GET /directory/google/callback`, outside `/api`: it only shows a page, whose
  button `POST`s to the same path to finish (a cross-origin `POST` is refused), so a link followed by
  chance changes nothing. It works only for the same login that began the attempt, once.
- It needs an `https` public address (`-public-url`): without one the start answers
  `directory_needs_public_url`, since Google accepts no other redirect address.
- The scopes asked for are the read-only directory scope and identity scopes, and a grant that carries
  any other is refused before anything is stored (`directory_consent_refused`).

## The pull

The scheduler kind `directory.sync` ([architecture.md](architecture.md#scheduled-work)) runs one
job per connection, hourly, as a server job. It is one occurrence per run:

1. It refreshes an access token with the sealed refresh token (the token endpoint is the only
   call that carries a credential) and checks the scopes the token was granted.
2. It reads every user (`customer=my_customer`, `showDeleted=false`, pages of 500, at most 2000
   pages, each reply capped at 8 MiB) through an `internal/egress` client: the integration
   egress policy, no redirect followed, and a transport pinned to the two Google hosts (the
   requests that don't match are refused before they leave).
3. It applies the listing through the provisioning service, only after the whole listing has
   been read:

| Google says | The workspace |
|---|---|
| A user it doesn't know, active | provisioned by the immutable Google `id` as the external id, with `https://accounts.google.com` as the issuer, so the person's sign-in with Google (whose `sub` is that same id) lands on the account; role `member`, no password |
| A known user whose email or name changed | the account's email or name, under SCIM's rules (a person of another workspace keeps theirs) |
| `suspended` or `archived` | like SCIM `active: false`: the membership of this workspace ends with its cascade, and the account is disabled only if it was their last workspace |
| A suspended user who is active again | added back as `member` |
| No longer listed (deleted) | like SCIM `DELETE`: the membership ends and the directory resource with it; the account is never deleted |

A suspended person the directory never provisioned is not created.

Nothing else is touched. Manual members are never adopted, changed or removed, even when their
email is a Google user's (the person is skipped and counted); an identity that another workspace's
directory holds, or an email that belongs to an account the directory doesn't manage, is skipped
and never attached; the last admin is never deactivated or removed (the refusal is audited as
`scim_sync_refused`). A person whose membership was deactivated stays provisioned by the directory.

Safeguards: a listing that comes back **empty** while people are synced from it changes nobody
(`empty_directory`), so an outage that answers `200` with nothing can't remove everyone.

### Tries, failures and idempotency

- A transient failure (network, `429`, `5xx`) is a failed try of the occurrence: the scheduler
  retries it with backoff and a bounded number of tries, and then leaves the next occurrence to
  the hour. Every other outcome ends the occurrence, so the next one is an hour later.
- Each occurrence's outcome is recorded once, only while the job still holds its lease and only
  for the connection it ran against. An occurrence that already finished is not run again
  (`last_occurrence`), and applying a listing twice changes nothing and audits nothing twice.
- A revoked consent (`invalid_grant`) ends the job for good (`consent_revoked`): nothing is
  removed and the admin connects again, which schedules a new job.
- The failure codes the status can show: `consent_revoked`, `directory_refused` (the API isn't
  enabled for the project, the user isn't an admin, a scope is wrong), `unreachable`,
  `empty_directory` and `unexpected`; never text from Google.
- The job belongs to the admin who connected. When that admin leaves the workspace the schema drops
  their jobs, and the next start gives the pull to a remaining admin (`Reconcile`).
- A listing is applied one person at a time, each in its own transaction, so a pull that runs past
  the scheduler's time limit resumes from where it left on the next try.

## Tests

CI never calls Google: `internal/directory/testgoogle` is an in-process fake of the token endpoint
and the Directory API (paging, suspended, archived and deleted users, a revoked consent, granted
scopes, failures on demand), a normal package that no production code imports (a test in
`cmd/taskto` proves the binary doesn't link it).
