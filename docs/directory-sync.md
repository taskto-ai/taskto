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
- A **restore never brings a connection back**. Disconnecting deletes the row, so a backup made
  before it still holds the credentials; `taskto restore` therefore deletes every workspace's
  connection from the restored database and records `directory_disconnected` in each workspace that
  had one, with no actor. The restored server doesn't pull (a pull whose connection is gone ends
  for good), the status says `"not set"`, and an admin connects again. The restore calls no
  provider, so the grant at Google stays until the admin removes the client's access in their Google
  account. The people already provisioned stay as the backup had them ([install.md](install.md#restore)).
- Disconnecting stops the pulls. The people already provisioned stay as they are, managed by the
  directory (their memberships are `scim`), until an admin removes them or a SCIM token takes
  them over.
- The refresh token is **revoked at Google** (`https://oauth2.googleapis.com/revoke`, the third host
  the client is pinned to, the token sent in the form body) when the connection is disconnected.
  Google's revoke ends the whole grant of that Google user to that OAuth client, not one token, so
  a token is revoked anywhere else only when no other token of the same client lives on that grant:
  - **Replacing** a connection revokes the old token only when the old connection's client ID
    differs from the new one's. With the same client ID the new token is on the grant that a revoke
    would end, so nothing is revoked and the old token simply stops being used.
  - A **connect that fails** after Google already gave a token (a stale `current`, an admin who left)
    revokes that fresh token only when the workspace has no stored connection with the same client
    ID; otherwise the grant is the stored connection's and is left alone.

  It is best effort, after the change is committed: a failed revoke is logged as a closed code
  and never fails the operation, so the admin should also remove the client's access in their
  Google account if Google was unreachable.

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
  only (ten minutes, one per workspace and per session, at most 3 per person and 256 in all, bound to
  the workspace, the admin and the session that began it), so a restart ends it; a person may also
  start at most 10 attempts in 10 minutes (`internal/ratelimit`), and a start over any of these
  limits is `429 directory_busy`; the client secret is not stored until Google has
  answered with a refresh token, and then `Connect` seals it in the transaction that audits it.
- The callback is `GET /directory/google/callback`, outside `/api`: it only shows a page, whose
  button `POST`s to the same path to finish (a cross-origin `POST` is refused), so a link followed by
  chance changes nothing. It works only for the same login that began the attempt, once. A failure
  is a page too, never JSON, in English or Brazilian Portuguese by the person's language, with the
  status and the API code of the failure; the `taskto_directory` cookie is cleared when the attempt
  finishes and when it fails.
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
   pages, each reply capped at 8 MiB; when someone known is missing from the listing, once more
   with `showDeleted=true`, see [the safeguards](#safeguards)) through an `internal/egress` client: the integration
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
| No longer listed **and listed as deleted** | like SCIM `DELETE`: the membership ends and the directory resource with it; the account is never deleted |
| No longer listed and not listed as deleted | left as it is and counted as skipped: the admin who connected may simply not see them (a delegated admin sees only some organizational units) |

A suspended person the directory never provisioned is not created.

Nothing else is touched. Manual members are never adopted, changed or removed, even when their
email is a Google user's (the person is skipped and counted); an identity that another workspace's
directory holds, or an email that belongs to an account the directory doesn't manage, is skipped
and never attached; the last admin is never deactivated or removed (the refusal is audited as
`scim_sync_refused`). A person whose membership was deactivated stays provisioned by the directory.

### The source rule

A directory row (`scim_users`) has a `source`: `scim` for a person a SCIM token manages and
`directory` for one this pull manages (migration 0325). Both bind the account to the same issuer
when Google is also the sign-in provider (`https://accounts.google.com`), so the issuer can't tell
them apart, and sign-in links by the identity, not by the source, so nothing about signing in
changes. The pull lists, updates and removes only the rows of its own source
(`auth.Service.ProvisionedFeed`), and the SCIM routes only theirs: a person SCIM provisioned is
never seen, changed or removed by the pull even when Google lists them (they are skipped and
counted), and a SCIM token can't change a person the pull manages. An identity held by a row of
the other source is `ErrProvisionedExists`, so neither side takes the other's people over.

### Safeguards

- A listing that comes back **empty** while people are synced from it changes nobody
  (`empty_directory`), so an outage that answers `200` with nothing can't remove everyone.
- Someone who is **merely missing** from the listing is not removed. A person is removed only when
  Google lists them as deleted (`showDeleted=true`, read only when someone known is missing); the
  others are skipped. A delegated admin who sees only some organizational units therefore
  can't remove everyone else.
- Google keeps a deleted user for about 20 days and lists them as deleted only while it does. A
  sync that was held, failing or disconnected for longer than that never sees those deletions: the
  person is then "no longer listed and not deleted", skipped, and an admin removes them by hand
  from the members list.
- A pull that would remove **more than 20% of the active people the pull manages, and more than 3**
  (people it already deactivated don't count in the 20%), removes
  nobody and records `removals_held` (the rest of the listing is still applied). The next hourly
  pull decides again from the same listing, so a bulk offboarding is held until it is within
  the share (for example once part of it is removed by hand from the members list).
- Every write of the pull is made only while the job still holds its claim **and** the
  connection it read is still the workspace's: this is checked before the first write, every 25
  writes (skipped ones count) and again right after the deleted-user listing and before the first
  removal, which may be minutes after the check that preceded it, and a pull that finds either
  gone stops without writing. So a
  disconnect, or a replacement by another connection (another tenant), ends a running pull
  at its next check.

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
  `empty_directory`, `removals_held`, `incomplete`, `timed_out` and `unexpected`; never text from
  Google.
- A listing is applied one person at a time, each in its own transaction, at most 1000 writes a
  try. Only a write that changed something (a person created, updated, deactivated or removed)
  uses that budget; a person that is skipped (a manual member with the same email, a SCIM-managed
  person, the last admin) does not, so any number of them ahead of a new person can't keep it from
  being created. The skips are bounded only by the listing and the scheduler's time limit. A first sync that is larger records `incomplete` and the scheduler tries again with backoff
  (what the try wrote is kept, so the next one continues from there), and a pull that runs past
  the scheduler's time limit records `timed_out` and is tried again. The counts in the status are
  those of the last try.

### Who the job belongs to, and who may run it

A connection belongs to the **workspace**, not to the admin who made it, and the pull does not
check that admin's access when it runs: it is a server job (`schedule.RegisterServer`), so the
scheduler never asks its owner's access, and an admin who left, was demoted or was disabled
does not stop it. Only an admin of the workspace can connect, replace or disconnect, and that is
checked in the transaction of each change. To keep the schedule alive:

- The job is named for the admin it was armed for (the scheduler needs an owner) but the
  trigger that drops a person's jobs when they leave a workspace keeps it (`directory.sync`
  is exempt, migration 0325), so the pull continues when that admin leaves.
- A reconciliation (`Reconcile`) runs at start and every 10 minutes and arms a pull for every
  connection that has no pending or running job (the owner's account is gone, or the job failed
  for good), for an enabled admin of the workspace, preferring the one who connected. A pull
  ended by a revoked consent is not armed again: only the admin's new connection does that.

## Tests

CI never calls Google: `internal/directory/testgoogle` is an in-process fake of the token endpoint
and the Directory API (paging, suspended, archived and deleted users, a revoked consent, granted
scopes, failures on demand), a normal package that no production code imports (a test in
`cmd/taskto` proves the binary doesn't link it).
