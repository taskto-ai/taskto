# Provisioning with SCIM (design)

This is how a company's identity provider creates, changes and removes the people of a workspace,
and how its groups map to roles and shared spaces. **[The token](#the-token), its authentication,
`ServiceProviderConfig`, the `Users` resource ([api.md](api.md#the-scim-users)) and the flat
`Groups` resource with its admin mapping ([api.md](api.md#the-scim-groups)) are served.** The
`source` column of workspace memberships and shared-space members ([below](#the-source-marker)) is
`manual` for every row a person made and `scim` for a person or a grant the directory made.

The provisioning is one Go service, `auth.Service`'s `ProvisionUser`, `ProvisionedUser(s)`,
`UpdateProvisionedUser`, `RemoveProvisionedUser` and `AdoptMember` (`internal/auth/provision.go`),
which knows nothing of HTTP or SCIM and takes the identity's issuer and subject as arguments; the
SCIM routes (`internal/scim/users.go`) are one adapter of it, so another source of people, such as
a directory that is read rather than pushed ([Google Workspace](directory-sync.md)), calls the same methods and gets the same rules (each feed sees only the rows of its own `source`, [the source rule](directory-sync.md#the-source-rule)),
cascade, last-admin guard and audit events.

Today people get an account by an invite, and single sign-on only logs in people who have one
([sso.md](sso.md)). Roles are the two workspace roles (`admin`, `member`) and, in a shared
space, `editor` and `viewer`. Disabling, removing and the last-admin rules already exist for
admins, behind a session ([api.md](api.md#disabling-a-member)); provisioning reuses them and adds
no way to do more than an admin can.

## What it is not

- Not SAML, and not a replacement for single sign-on: SCIM creates and removes accounts, the
  provider's OpenID Connect login signs them in.
- Not nested groups: a group is flat. An identity provider that nests groups flattens them
  before it sends them.
- Not bulk, sort or ETag operations, and not writing anything back to the provider.
- Not a way to delete an account or its data: the grace period and purge of an account
  deletion stay with the person and the operator ([install.md](install.md#privacy-and-account-deletion)).
- Not across workspaces: a token belongs to one workspace.

## The token

A workspace admin makes the workspace's SCIM token in settings; the server's operator can't
read it and no other workspace's admin can use it.

- One token per workspace, at most. Making another **rotates** it: the old one stops working at
  once.
- It is random, 256 bits, shown to the admin **once**, when it is made. The server keeps it
  sealed with `serverkey` and bound to its workspace, like a provider's API key
  ([architecture.md](architecture.md)); every reply says only `"set"` or `"not set"`, never the
  value. It is never logged, audited or put in an error message.
- It authenticates the SCIM routes below and nothing else. A SCIM token on any other route is
  refused, and a session or an access token on a SCIM route is refused (`scim_token_required`).
  A token is compared in constant time, as a keyed hash (the `serverkey` MAC of the stored and of the
  presented token), after the request's rate limit per client address and its size limit; a token
  that matches counts against a second limit, per workspace, so a wrong one can't use up a
  workspace's allowance. No lookup of the token happens before the first two limits, and the size
  limit holds for a body of unknown length too, which is read up to the cap before anything else
  ([api.md](api.md#the-scim-routes)).
- Every refusal to authenticate is the same `401 scim_token_required`, whether the workspace has a
  token, had one, has none, was deleted or never existed, so the surface doesn't say which
  workspaces use SCIM. The base path (`/scim/v2/workspaces/{workspace}` with no trailing slash) is
  served by the same check and never redirected, so a query string is never echoed in a
  `Location`.
- A SCIM request names the workspace in the path; the token belongs to exactly one, and a
  request for another workspace's user or group is a `404` that says nothing of whether it exists.
- Making, rotating and revoking the token are audited, and they are admin routes (session only,
  `RequireAdmin`, never an access token), under
  `/api/workspaces/{workspace}/scim/token` ([api.md](api.md#the-scim-token)). The admin role is
  checked again in the transaction of the change.
- A change names the token the admin saw, so two admins can't undo each other unseen. Each token has
  a random `id` that is not secret and is not derived from it; the status shows it, and a create,
  replace or revoke sends it as `current` (`""` when there was no token). The transaction compares
  it with the stored one and refuses a difference with `409 scim_token_changed`, which also covers a
  token revoked and made again since. A revoke of a token that is already gone succeeds.
- It is `scim_` and 43 base64url characters. A row copied to another workspace doesn't open, and
  a row that doesn't open (a changed server key) is the same as no token.
- A **restore never brings a token back**. Revoking deletes the row, so a backup made before it
  still holds the token; `taskto restore` therefore deletes every workspace's token from the
  restored database and records `scim_token_revoked` in each workspace that had one, with no actor.
  The old token is refused (`401 scim_token_required`), the status says `"not set"`, and an admin
  makes a new token. Nothing else the provisioning keeps (the people it made, their markers, the
  groups and their mappings) changes ([install.md](install.md#restore)).

## Endpoints

All under `/scim/v2/workspaces/{workspace}/`, JSON as `application/scim+json`, with the SCIM
2.0 error shape (`urn:ietf:params:scim:api:messages:2.0:Error`) and the same stable `code` as
the rest of the API in its `detail` (`"detail": "scim_token_required"`, and no other free text).
The surface is rate-limited and capped in body size (1 MiB) before any lookup, as the webhook
route is.

| Route | What |
|---|---|
| `GET ServiceProviderConfig`, `ResourceTypes`, `Schemas` | What is supported: `patch`, `filter` with `userName eq` (at most 200 results), no bulk, no sort, no ETag, no password change; and the one resource type, `User`. Each feature is reported when the route that serves it is. |
| `GET Users`, `GET Users/{id}` | The people this workspace's directory manages: members whose workspace membership is `scim`, and those it deactivated, with `active: false`. A `manual` member isn't listed until an admin hands them to the directory ([below](#people-the-directory-manages)). `filter=userName eq "…"` and `startIndex`/`count` paging. |
| `POST Users` | Creates the account, with no password and no invite, bound to the person's sign-in identity: the provider's issuer and the `externalId` as the subject (so the provider must send as `externalId` the `sub` its ID token carries). The issuer is the server's one single sign-on provider; with none or several the request is `409 scim_provider_required`. `userName` is the email address. Role `member`. It joins the workspace and gets its private space. An email that belongs to an account linked to another identity is a conflict ([below](#conflicts)). |
| `PUT Users/{id}`, `PATCH Users/{id}` | Display name, email and `active` of a person the directory manages. Other attributes are accepted and ignored. A `PUT` changes only what it sends. Name and email belong to the account, so they change only for a person who belongs to no other workspace; for someone who does, the request is accepted and they stay as they are, so one workspace's token never edits a person's profile in another's. |
| `DELETE Users/{id}` | Removes the person from **this** workspace, as an admin's remove does, and drops the directory's user resource; a later `POST Users` with the same identity adds them back. It never deletes the account. |
| `GET Groups`, `GET Groups/{id}` | The workspace's groups and their members, with `displayName eq` and `externalId eq` filters and `excludedAttributes=members`. |
| `POST Groups`, `PUT Groups/{id}`, `PATCH Groups/{id}`, `DELETE Groups/{id}` | A group's name and member list; a `PATCH` adds, removes or replaces members (`members`, `members[value eq "…"]`) and renames. Members are people this workspace's directory manages. A group that has no mapping grants nothing. |

An admin's side, behind a session, is the mapping: which group means which workspace role and
which shared spaces with which role, under `/api/workspaces/{workspace}/scim/mappings`
([api.md](api.md#group-mappings)), and the Settings screen for it (Members → Directory groups, below the token): each group the provider
has sent, its number of people, a workspace role and the shared spaces it gives, each with a role. Choosing the admin role asks first.
Group names and display names from the provider are data to compare with the mapping, never
text the server logs or audits.

A group is named by its id, so renaming it at the provider changes nothing it grants; a deleted
group takes its mapping with it.

### What a group can mean for models

Besides its mapping, an admin can give a group a model list in the workspace's agent policy
([agent-policy.md](agent-policy.md#group-model-lists), [api.md](api.md#agent-policy-groups)). It only narrows:
a person's models are the workspace's allow-list clipped by the union of the lists of the groups they are in that
have one, and a group with no list says nothing. Only people this workspace's SCIM token manages are in groups, so
a person the Google directory pull manages gets the workspace list alone. A group still grants nothing by itself.

### What a mapping grants

- **Workspace role.** A group mapped to `admin` makes its people admins; `member` is the role
  every person of the directory has already and grants nothing more. A person who is in no
  admin group is left as they are, except that an admin the sync made is made a member again when
  the last group saying `admin` lets go of them.
- **Shared space.** A group mapped to a shared space with `editor` or `viewer` puts its people in
  it with `source = scim`. A person in several groups that map the same space has the widest role
  of them; leaving one keeps the rest, and leaving the last removes the row.
- **Only people SCIM manages.** A group sees and changes only the people a SCIM token provisioned
  (`scim_users.source = 'scim'`). A person the Google directory pull manages (`source =
  'directory'`, [the source rule](directory-sync.md#the-source-rule)) is treated like an id nobody
  had: adding them to a group, in a `POST`, `PUT` or `PATCH`, is `400`, removing them is ignored
  since they are in no group, and no mapping gives them a role or a shared space.
- **A monthly spending cap.** An admin can give a group a cap that applies to each of its people
  ([budgets.md](budgets.md#the-effective-cap)): the narrowest of a person's groups' caps and the workspace default binds them, unless
  they have a cap of their own or **No limit**, which a group never overrides. It is read at each admission, so leaving a group, a
  deleted group or a deactivated person changes the next turn and nothing else. It grants no access, role or model.
- A group's people are reconciled in the same transaction as the change that moved them: a member
  added to or removed from a group, a group deleted, a mapping set or cleared. Nothing runs on a
  timer.
- A person the directory deactivates leaves the workspace, so a group's grants end with their
  membership, but they stay in their groups: the groups are the directory's own list. While
  deactivated they have no membership, so a mapping or a group change reconciles nothing for them.
  When the directory activates them again, their groups' roles and spaces are granted in the same
  transaction, with the membership events as the record (`scim_group_applied` is one event per
  group request and isn't written for it). A deleted person leaves their groups.
- Only the directory's own requests record `scim_sync_refused`: an admin's mapping change that the
  last-admin rule refuses is answered `409 scim_last_admin` and records nothing.
- In a group's `PUT` or `PATCH`, the id of a person who has since left the server for good, or
  whom the directory deleted, is ignored; an id nobody ever had is a `400`.
- Only people the directory manages are reconciled, and a mapping grants nothing in a space of
  another workspace, a private space, an archived one, or one removed since (the mapping keeps the
  space's generation, so another space that gets its id isn't granted).

## The source marker

`memberships.source` and `space_members.source` say where the row came from. The values are a
closed list the table checks:

| `source` | Meaning |
|---|---|
| `manual` | A person made it in the app: an invite accepted, a shared space's member added, a role changed. Every row is this today, and the default of every new row. |
| `scim` | A directory sync made it. |

Rules, each with a test when it is built. Rules 1 to 4 are about group sync; the life of a
person the directory manages (deactivating and removing them) is the exception, below
[Disabling and removing](#disabling-and-removing):

1. Group sync only ever changes or removes rows whose `source` is `scim`. A `manual` row is never
   changed, demoted or removed by a sync, and the sync reports it instead.
2. A group grants nothing the mapping doesn't say, and an unmapped or deleted group removes only
   the `scim` rows it made.
3. When a sync would add a row that exists as `manual`, it leaves it as it is (`manual` wins;
   the groups are additive, not authoritative).
4. When an admin changes a `scim` shared-space row's role by hand, the row becomes `manual` and
   keeps the admin's choice, so the next sync doesn't undo it. Removing it is final for that
   sync: the row is gone and the next sync may make it again only if a group still says so. A
   workspace role the sync granted is a separate mark (`scim_role_grants`); a hand change of the
   person's role deletes it and records a hold (`scim_role_holds`), so what the admin set stays
   when the group lets go and is never promoted or demoted by a group again, whichever way the
   admin changed it. The membership stays `scim` (a `manual` one would leave the directory, which
   could then no longer deactivate the person), and the hold ends with the membership.
5. The last admin of a workspace is never removed, demoted or disabled by a sync, whatever the
   source ([below](#the-last-admin)).
6. Access is always the same check, `access.Checker`; a group never opens a separate path.

## Conflicts

- **Email already used.** `POST Users` for an email whose account is linked to another identity
  of the same provider is refused, as `sso_account_linked_elsewhere` is at login: a recreated
  account at the provider can't take another over. An email with an account that isn't linked
  is also refused (`scim_user_exists`), so provisioning never links a person by email alone.
- **Same person again.** A person who comes back with the same issuer and subject keeps their
  account and identity, but only for the directory that already holds them: `POST Users` for an
  identity that has an account is accepted only when this workspace has the directory's user
  resource for it (made by its own `POST Users`, or by a hand-over, and kept when it deactivates
  the person or `DELETE`s the resource). An identity whose account belongs to another workspace's
  directory, or to no directory, is `409 scim_user_exists`, and nothing is written: no membership,
  no resource, and nothing of the person (email, name) in the reply. A token never takes over,
  joins to its workspace or re-enables a person another workspace holds.
- **Pending invites.** `POST Users` (and a change of email) for an address with a pending, unexpired
  invite to another workspace is `409 scim_user_exists`, so a directory can't make the account an
  invited person needs. An invite to this same workspace doesn't block it.
- **Trust in the directory's emails.** The email in a `POST Users` is the identity provider's word:
  the server doesn't verify it, and the account has no password. A workspace's directory can
  therefore make an account for any address nobody has an account for yet, and the person who owns
  that address will find it taken (and can't sign up or accept an invite for it). The operator
  should give a SCIM token only to a workspace whose identity provider they trust to say who owns
  an address.
- **What a `409` tells.** `scim_user_exists` tells a workspace's token whether an address has an
  account on the server. This is accepted: the directory is the workspace company's own, and the
  alternative (silently linking by email) is the vulnerability the refusal exists to prevent.
- **Manual and sync disagree.** The marker's rules above: the manual choice stays.

## People the directory manages

The `Users` routes act only on people whose membership of this workspace is `scim`. A person who
joined by invite before provisioning was turned on is `manual`: the directory can't see, change
or remove them, and `POST Users` for their email is refused (`scim_user_exists`). An admin hands
such a member to the directory explicitly (`POST /api/workspaces/{workspace}/scim/members/{user}`,
session only, audited as `scim_user_adopted`), which binds the account to the provider's identity
and turns the membership into `scim`. The last admin can be handed over like anyone else; the
last-admin rule still protects them.

Binding an identity lets whoever controls it sign in as that person through single sign-on, with
no second step. So the hand-over follows the rule of reset links and of disabling a member: the
admin must be an admin of **every** workspace the person belongs to (`403 scim_adopt_elsewhere`
otherwise), and an account that already has an identity, of any issuer, can only be handed over
with that same identity (`409 scim_user_exists` for another).

The directory's user resource for a person (`scim_users`, one row per workspace and person, with the
issuer and the `externalId`) is kept when it deactivates them, so the provider can read and
reactivate them by the same id; `DELETE Users/{id}` ends it for the provider (it is a `404` from
then on) and keeps only the proof that this workspace's directory held the person, which a later
`POST Users` with the same identity needs. If an admin makes the person a `manual` member again
while the resource is kept, the directory stops seeing them until they are handed over again.
- **Replays.** Creating or patching to the state already there changes nothing and audits
  nothing.

## Disabling and removing

Disabling an account (`active: false`) is account-wide in taskto: it ends every login of the
person, in every workspace ([api.md](api.md#disabling-a-member)). A SCIM token belongs to one
workspace, so it must not be able to lock a person out of another company's workspace. So:

- `active: false` with a workspace token **removes the person's membership of this workspace**
  (the same cascade as an admin's remove: their access tokens, shared-space memberships and
  conversation shares of this workspace), and **disables the account only when this was the last
  workspace the person belongs to**. An account with another workspace stays active, signed in
  there.
- **Deactivating ends all of the person's access to this workspace, `manual` grants included.**
  The cascade removes every shared-space membership of theirs in this workspace, whatever its
  source: a person the directory deprovisions keeps nothing an admin added by hand. This is the
  one exception to rule 1, and the audit event counts the `manual` rows it removed. The provider
  is the authority on whether a person it manages still works here; group sync is not.
- `active: true` (`PATCH Users/{id}` on the kept resource), or `POST Users` with the same issuer
  and subject, adds the person back as `member` with `source = scim`, and enables the account
  when this workspace's directory disabled it (the sessions that ended stay ended). The directory
  records that it disabled an account (`users.disabled_by_directory`, the workspace) and enables
  only such an account, and only for the same workspace: an account an admin disabled stays
  disabled, even when that admin has since been deleted, and so does one another workspace's
  directory disabled. The shared-space memberships the removal ended are not restored: the
  groups' mappings give back theirs at the next sync, and a `manual` grant needs an admin again.
- `DELETE Users/{id}` is the remove half alone, with the same cascade; it never disables.
- The person's data stays: their private space stays closed, their conversations unshared and
  what they own is kept. Nothing is deleted without the grace and purge of an account deletion.

Queued work of a disabled account waits and isn't failed, as with a disable by an admin.

### The last admin

If a removal, a demotion (a group no longer saying `admin`) or a disable would leave the
workspace with no admin who can still sign in, the request is refused (`scim_last_admin`, a
`409`), nothing changes, and the audit log records that it was refused. The rule that wins is
the existing last-admin rule: the identity provider doesn't outrank it.

## Audit actions

Every provisioning change records its event in the same transaction as the change, with an
actor that says "the provisioning client" (never a person's name): the event's `actor_kind` is
`provisioning` and it has no `actor_id` (an admin's own action, such as handing a member over, keeps
the admin as the actor). The cascade's events (access tokens revoked, shared-space memberships
removed, conversations unshared) are recorded with the same actor, and a refused request
records none of the change's events; a refusal to protect the last admin records `scim_sync_refused`
alone. Details come from a closed schema, with no email, name or
group name in free text, as for every audit event ([audit.md](audit.md)).

| Action | When | Details |
|---|---|---|
| `scim_token_created` | The workspace's SCIM token was made. | none |
| `scim_token_rotated` | It was replaced. | none |
| `scim_token_revoked` | It was removed. | none |
| `scim_user_created` | `POST Users` made an account. | none |
| `scim_user_updated` | A user's name or email changed (`active` is recorded as the two events below). | `fields` |
| `scim_user_removed` | A user left the workspace by `active: false` or `DELETE`. | `account_disabled` (boolean), `logins_ended`, `manual_spaces_removed` (number) |
| `scim_user_adopted` | An admin handed a `manual` member to the directory. | none |
| `scim_user_enabled` | A user was added back or an account enabled. | none |
| `scim_group_created`, `scim_group_removed` | `POST Groups` or `DELETE Groups/{id}`. | `members` (number) |
| `scim_group_changed` | A group's name or members changed. | `fields` (`name`, `externalId`, `members`), `members_added`, `members_removed` |
| `scim_group_mapped` | An admin set or cleared a group's role or a space. | `kind` (`role`, `space`), `mapping` (`set`, `removed`) |
| `scim_group_applied` | A change moved memberships or roles (one event per request, none when nothing moved). The memberships themselves are `space_member_added`, `space_member_role_changed`, `space_member_removed` and `member_role_changed`, with the same actor. | `added`, `changed`, `removed`, `role_granted`, `role_withdrawn`, `skipped_manual` (numbers) |
| `scim_sync_refused` | A change was refused to protect an admin. | `reason` (`last_admin`) |

## Codes

Each answers in the API's `{"error", "code", "params"}` shape and has a message in the web app
([api.md](api.md#error-codes)).

| Code | Status | When |
|---|---|---|
| `scim_token_required` | 401 | A SCIM route without the workspace's token, or with a session or access token, and also for a workspace with no token or that doesn't exist: one answer for all of them. |
| `scim_token_changed` | 409 | An admin's create, replace or revoke of the SCIM token named a token that is no longer the current one. |
| `scim_user_not_found` | 404 | No person this workspace's directory manages has that id (a `manual` member, or a person of another workspace: the same answer). |
| `scim_user_exists` | 409 | The email or `userName` already belongs to an account that isn't this identity's. |
| `scim_adopt_elsewhere` | 403 | The hand-over of a member who also belongs to a workspace the admin doesn't administer. |
| `scim_group_not_found` | 404 | No such group of this workspace (a group of another workspace gets the same answer). |
| `scim_group_exists` | 409 | A group of this workspace already has that name. |
| `scim_last_admin` | 409 | The change would leave no admin. |
| `scim_invalid` | 400 | The body isn't valid SCIM, or a value is out of range. |
| `scim_rate_limited` | 429 | Too many requests, from one client address or for one workspace. |
| `scim_too_large` | 413 | The body is over 1 MiB. |

`scim_provider_required` is a `409` when the server has no single sign-on provider or several, so
there is no one issuer to bind an identity to.

## Testing against a provider

The conformance tests replay recorded request shapes of Microsoft Entra ID's and Okta's SCIM
clients (`internal/server/testdata/scim/`, no real identity in them): the lookup by `userName`, the
create, a `PATCH` of `active` as a boolean or as the string `"True"`/`"False"`, with `op` in any case,
with a `path` and with a value map and no `path`, a `PUT`, a deactivation, a reactivation and a
delete, and for groups the lookup by `displayName` with `excludedAttributes=members`, the create with and
without members, adding members with a `path` and a list, removing them by `members[value eq "…"]` or by a
list, a rename with a value map, a `PUT` and a delete, each with the status and the attributes the
client reads back. A separate run against a
throwaway tenant or a local provider is still to be done. The identity provider's own sign-in is
OpenID Connect; SAML is not planned. A test never changes an operator's real identity provider.

## Order of work

1. This note and the `source` column: no behaviour change.
2. The sealed workspace token, its admin routes and the SCIM authentication with limits (done).
3. Users: create, read, list, patch `active`, delete, through one provisioning service that calls
   the same code as an admin's invite accept, disable and remove, with the two-workspace rule
   (done).
4. Group mappings, their admin screen and SCIM Groups, applied by `source` with the last-admin
   guard (done).
5. A login-time check that refuses a person the sync deactivated.
6. Operator docs, `api.md` and a conformance fixture suite.

Later: handing a leaving person's routines, apps and tokens to someone else, and a group claim
at login as a way without SCIM, with the same marker.
