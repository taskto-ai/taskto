# Adoption report: what it counts and what it never shows

The adoption report tells a workspace how many of its people use the agent, in numbers that name
no one. It is read inside the server from the daily usage table that already exists, it adds no
table that holds a person, and nothing it computes leaves the server: `internal/adoption`
imports no `internal/egress`, `internal/mail`, `internal/notifications`, `net/http` or
`net/smtp`, directly or through another taskto package, and a test fails when it does.

This page describes the settings, the readers, `adoption.Service.Usage` and `adoption.Service.Created`, the
admin route that joins them, `adoption.Service.View`, and [the page that shows the report](#the-page).

The report is a count of activity, not a measure of productivity, quality, effort or working time. It says
nothing about any one person, and nothing in the product ranks or scores a person, a group or a team by it.
Whether such reporting is allowed, and what an employer must tell its people, depends on the country and the
workplace; this page states what the software does and makes no claim that using it satisfies any law or agreement
([audit, notice and privacy guidance](install.md#privacy-and-account-deletion)). That decision is the operator's
([what the operator is responsible for](install.md#what-the-operator-is-responsible-for)).

## Who sees it

Only the admins of the workspace, with a browser session: `POST /api/workspaces/{workspace}/adoption/report`
([API](api.md#adoption-report)). A member, a person outside the workspace, the admin of another workspace and an
access token are refused, and nothing is recorded for a refusal. The role is read again inside the transaction that
reads the figures and once more inside the one that records the view, so an admin who lost the role in between gets no
report.

Every view is recorded in the workspace's [audit log](audit.md) as `adoption_report_viewed`, with the number of days of
the range and nothing else: never a date, a figure or a group, and never a person, because the report names none. The
route is a `POST` because that record is a write and a `GET` never writes. Opening the report is recorded and the
by-name [agent activity](api.md#agent-activity) is recorded too, as `agent_activity_viewed`, so the two reads follow one rule.

Every member is told what admins see, in their own Settings → AI and voice
([install guide](install.md#privacy-and-account-deletion)): the report's totals for the workspace and for each
directory group of at least the smallest size, never for one person there. A test lists each figure of the reply and
fails when one has no sentence in that notice, in both languages.

An honest limit: a workspace admin can already read each group's members (Settings → Members) and each member's agent
activity by name. A smallest group size therefore does not stop an admin who combines those views. It keeps a report
that is shown or shared beyond the admin from naming anyone. Two overlapping ranges can also be subtracted to read the
figures of a day that a request for that one day would suppress, and two reports made at different smallest sizes
can be compared the same way; the rule bounds who a figure in one report can name, not how finely an admin can slice
time or change the size.

## The settings

One setting belongs to a workspace and is changed by its admins ([API](api.md#adoption-settings)). It names no
person, and a change is audited as `adoption_settings_changed` ([audit log](audit.md)).

| Setting | Meaning | Default | Range |
|---|---|---|---|
| Smallest group size | The number of people a group, and each figure about it, needs before the report shows a number. Below it the report shows "fewer than N" and no count. | 5 | 5 to 1000 |

The floor of 5 is fixed in the code (`adoption.MinGroupFloor`) and in the table's check, so no setting, request or
database edit can lower it; an admin can only raise it. A workspace that had saved 3 or 4 before the floor was raised
reads 5: the migration that raised the floor raised those rows too (and their `version`), and the reader also never
uses less than the floor.

The report has no estimate of time saved: nothing measures how long anything took, so the report, its download and
its settings offer no such figure, and no minutes per turn are stored (the migration that raised the floor dropped
them).

A workspace that never saved the setting has the default and `version` `0`; reading it writes nothing. A save is checked
against the `version` that was read, so two admins editing at once never overwrite each other silently.

## What is counted

For one workspace and a range of UTC days, `Usage(ctx, workspace, from, to, minGroup)` returns the
figures of the whole workspace and of each directory group.

| Figure | Definition |
|---|---|
| Members | People with a current, enabled membership of the workspace. A person who left, or whose account is disabled, is not counted, though their old usage rows stay until the 400-day sweep. A deleted account's rows are gone (they cascade). |
| Agent users | Members with at least one counted turn (`turns > 0`) of source `cli` or `agent` on at least one UTC day of the range, from `agent_usage_daily`. Dictation, speech and embeddings do not make anyone an agent user, and rows with no person belong to no member. Sessions are never read: a session is deleted at sign-out and expiry, so it is not history. |
| Turns, input tokens, output tokens | Sums over the agent users' `cli` and `agent` rows. A count the engine did not report is unknown, never zero: a token figure no row reported has the status `unreported` and no value. Sums saturate at the largest 64-bit number. |

A day is the UTC day in the usage row: a turn at 23:59:59 UTC is on that day, one at 00:00:00 on
the next.

"Active" here means agent user. A sign-in based "active" would need a per-person, per-day record
the server does not keep, so it is not offered.

## Groups

A group is a SCIM directory group of the workspace (`scim_groups`, [scim.md](scim.md)), with its
current, enabled members that are also members of the workspace. A person in two groups counts in
both; in the workspace figures they count once. A workspace with no groups gets its own figures
and an empty list: nothing falls back to spaces, and a person's private space or conversations is
never a group or a row.

## The small-group rule

The minimum group size defaults to 5 (`adoption.DefaultMinGroup`) and is never below 5
(`adoption.MinGroupFloor`): a smaller value asked for is raised to 5 inside the reader, so no
caller can weaken it. The report says the value it used (`min_group`). Let N be that minimum.

- A workspace with fewer than N members gets a report with `suppressed: true`, no figures and no
  groups, so not even its member count is shown.
- A group with fewer than N members is returned as `status: "suppressed"` with its position (its
  place in the current report's list, ordered by the group's creation) and no name and no figures.
  A shown group's name is its directory name. A position is only an index into the list of the
  report it came in: deleting a group moves every later one up, so a position is not an identity
  and means nothing in another report.
- A figure is a number only if it and its complement are both at least N. For the agent users of a
  workspace or a group: the agent users and the members who are not agent users. The group's
  turns and tokens follow the agent users' figure, because a sum over one or two people is theirs.
  A figure that fails shows `status: "suppressed"` and no value, never zero. So "nobody used it" and
  "everybody used it" are suppressed too.
- A group's agent figures also need the people outside the group to pass the same test, so the
  workspace's figures minus the group's never leave fewer than N agent users or non-users. A group
  that is entirely the workspace skips this.
- When one shown group is a strict subset of another, the subset's agent figures are suppressed if
  the difference (the larger group's people who are not in the subset) fails the same test.
- A group's member count is a figure too. It is suppressed when the people outside the group are
  few but not none: the workspace's member count minus the group's, or the member count of a group
  that strictly contains it minus the group's, is between 1 and N−1. So a workspace of 7 with a
  group of 5 at N=5 shows no group member count (it would give away the 2 people outside), and
  neither does a group of 18 inside one of 20. A group that is the whole workspace, or the whole
  of its parent, leaves no one outside and keeps its count.
- There is no "ungrouped" row and no remainder.
- The shown groups are also guarded as a whole, by atoms. Within one figure family, group the
  workspace's people by which shown groups they belong to; people in none of them are an atom
  too. Every shown figure is a sum of atoms, whether the groups are disjoint, one contains
  another, or two overlap and a third is their intersection, so no sum or difference of shown
  figures can tell apart the people of a single atom. An atom is therefore held to the group
  rule itself: it offends when it has anyone at all but fewer than N people, or, for an agent
  figure, when it has fewer than N agent users or fewer than N who are not. So 30 members in a
  parent of 17 with two disjoint children of 8 would give away the one person in the parent
  alone (17 − 8 − 8), and 26 members in two groups of 16 that share 8 would give away the two
  in neither (26 − 16 − 16 + 8), at N = 5. While any atom offends, the guard hides one shown
  group's figure and works the atoms out again, since hiding a group merges atoms. It picks the
  smallest offending atom, then the largest shown group that touches it (for the people in no
  group, a group that stands alone), and the lowest position on a tie, so the result does not
  depend on the order the groups are read in. The group stays listed by name. The members figure
  and the agent figures are checked separately, each over the groups whose figure of that kind is
  shown, and the cost is a few passes over the people, not a search: 200 groups over 3000 people
  take milliseconds. `suppress.go`'s `GuardAtoms` is the one helper, called with the family
  (`Counted`, or `Split` with the people who have the property). The usage report calls it with
  the agent users as the property, and `Created` with the members who made at least one such
  item (see below). The pair and parent rules above stay: they
  decide which of two figures goes first (the subgroup's, not the parent's), and they apply even
  when the other figure is not shown.

This rule is stricter than needed in some overlaps and fails closed. Two groups that share only a
few people hide a figure even where no sum of the shown figures could isolate them, because the
check asks that every atom be large, not that a particular sum be. It can hide more, never less,
than a sum that isolates someone.

An honest limit: this guards against any sum or difference of the shown figures, with or without the
workspace total, that would isolate fewer than N people. Workspace admins can already read each group's members (Settings, Members) and each member's activity by
name ([agent-policy.md](agent-policy.md#activity)). The rule keeps a report that is shared,
exported or shown to a sponsor from naming anyone; it does not stop an admin who combines it with
what they already see.

## What people made

`Created(ctx, workspace, from, to, minGroup)` counts what members made in the same range, from
columns that already exist, in the same kind of read-only transaction, with the same range rule
and the same minimum. It adds no table, no index and no migration: it reads one workspace's
apps, cards and conversations, so a read of 92 days scans those rows, which an admin's occasional
read can afford.

| Figure | Definition |
|---|---|
| Apps | Apps of **shared** spaces whose `created_at` falls on a day of the range, split into made by the agent (`created_by_agent`) and made by a person. A private space's apps are never counted. An app moved to a shared space counts there, on its original creation day. An app in an archived space and an archived app are still counted; a deleted app is gone, so the figure is "created and still there, plus archived". |
| Cards | Cards on **team boards of shared spaces**, by `created_at`, split the same way. A personal board lives in a private space and is never counted. A card in an archived space and an archived card are counted; a deleted card is gone. |
| Conversations started | Conversations of the workspace by `created_at`, by origin: `manual` (no origin), `app` and `routine`, and a total. A `child` conversation is the agent's own work inside a chat and is not counted. Only the `conversations` row is read (its owner, origin and time), never an entry, a title or a transcript. A trashed conversation is still counted until it is purged. Workspace level only: a conversation is private to its owner, so there is no group figure. |

Documents are not counted in this version: no counter exists, and the knowledge store's commit
hook gives a path and a version, not whether the file is new.

A day is the UTC day of `created_at`. Another workspace's rows change no number.

### Groups and the small-group rule for what people made

Apps and cards are also counted by group: a group's figure is what its current members created
(`created_by`), an item counted once for each group its creator belongs to and once in the
workspace. The workspace figure counts the items of current, enabled members only, as the usage
report's does. An item whose creator left the workspace, is disabled, or whose account is gone
(`created_by` is `NULL`) is counted nowhere, so it can't be told apart from the rest: if it were in
the workspace figure alone, a group that is the whole membership would give its difference away.
A person who is re-enabled or who rejoins brings their items back. The same holds for the
conversations' figures, by owner.

The rule is the one above, with the people who made something in place of the agent users: a
figure is a number only if the members who made at least one such item and the members who made
none are both at least N, in the workspace and, for a group, also in the people outside the group
and in a group's parent minus it. A count of items follows its makers, because a sum over one
or two people is theirs. So a workspace where nobody made an app shows no number, not zero.

The groups of apps and cards are guarded as a whole by the same atoms. For each kind, `Created`
applies `GuardAtoms(Split, …)` once to each of the total, by agent and by person figures, with
the members who made at least one item counted in that figure as the people who have the
property, and only when that family's workspace figure is shown. The guard runs after the pair
and parent rules, on the groups they left shown, so it only hides more figures and never shows
one they hid. So a parent of 25 with two disjoint children of 12 shows no figure of its own, since
subtracting the children would give the one person in the parent alone (25 − 12 − 12), and of two
groups of 20 that share 10, with a group of those 10, one big group's figure is hidden, since the
two people in none of them would be left (32 − 20 − 20 + 10). A group is still listed by name when a figure is hidden. The conversations' figures are
workspace-level only, so they have no group to guard.

Each family of figures (an item's total with its by-agent and by-person parts, and a
conversation total with its three origins) is also guarded against subtraction: the parts are
shown only when every part passes, and otherwise only the total is, so one hidden part is never
the total minus the others, and parts are never shown without their total.

## What is not counted

- **Documents.** No counter of documents created exists, and the knowledge store's commit hook gives a path and a
  version, not whether the file is new. The report does not show documents, their paths, names or sizes, and not which
  file anyone read.
- **Tool use.** The report holds no tool-call count, refusal count, approval count or routine state. Those are
  in the by-name [agent activity](api.md#agent-activity) view, which is a different thing. The turns and tokens the
  report does hold are the usage table's, and a coding agent's own built-in tools are not counted anywhere (a turn
  is counted, the tools the CLI ran inside it are not).
- **Private spaces.** A person's private space is never a group or a row, and its apps and cards are never counted.
  Two things reach the report from a person's private work, as counts that name no one: their turns and tokens,
  which the usage table keeps for the person whatever the chat, and the existence of their conversations in the
  workspace-level count of conversations started. No conversation's title, text or id, and no document, is read.
- **Sign-ins.** "Active" means agent user. Who signed in, and when, is not read.
- **People or groups.** No per-person figure, ranking, sort or filter by person, and no "ungrouped" row. A group
  that is too small, or a figure that would give a small group away by subtraction, is `suppressed`, not zero.
- **Dictation, speech and the search index's embeddings.** Their usage rows are not turns of an agent.
- **Another workspace, or the organization.** One workspace per read; an organization admin has no read of it.
- **Time actually saved, quality or cost.** Nothing measures how long anything took; there is no cost in currency.

## Retention

The report writes no figure. It reads what the server already keeps, so it adds no retention of its own:

- The turns and tokens are the rows of `agent_usage_daily`, removed after **400 days** by an hourly sweep and with the
  account ([data retention](data-retention.md)). That is also why a range may not start before the last 400 days. The
  retention is fixed, not an operator setting, and a legal hold does not keep these rows longer.
- Apps, cards and conversations are read from their own tables and last as long as they do: a deleted app or card is
  gone, and a deleted account's conversations are purged with it.
- The setting (`adoption_settings`: one number, no person) goes with the workspace.
- Each view of the report is an audit event and follows the audit log's retention ([audit log](audit.md#retention)).

Nothing leaves the server: the report is not sent to the project, to a provider, by email or by a notification. An
admin can [download it](#the-download) and a person who copies the figures from the screen, the API reply or the
downloaded file is outside the product.

## Reading the figures

- **Agent users** is the members with a counted turn, not everyone who tried the agent: someone who only dictates,
  or whose turns the server did not account for, is not counted.
- **Turns** is answers, not tasks. One long job may be one turn; a few quick questions may be many.
- **Suppressed** means the report will not say, because a number would name or isolate a few people. It does not mean
  zero or "nobody". A report of a workspace under the smallest size says only that it is under it.
- **A day is a UTC day.** A person's evening in another time zone may be on the next day.
- A figure that fails by one person (a group of 4 at a minimum of 5, a workspace where 4 used the agent) shows
  nothing. Raising the minimum hides every figure under the new one, but it does not only hide: the guards that look
  at the groups together consider the shown groups only, so a count that was hidden to protect a group that is now
  itself hidden can be shown. Each report keeps the rule on its own; two reports made at different minimums, like two
  overlapping ranges, are not protected from being compared ([an honest limit](#who-sees-it)). The upgrade that
  raised the floor to 5 is such a change for a workspace that had chosen 3 or 4.

## Telling your members

Every member sees, in their own Settings → AI and voice, what admins see. The sentence about this report reads,
in English:

> Admins also see totals for the workspace and for each directory group of at least the minimum size, never for one
> person here: how many people there are and how many used the agent, how many replies and tokens that took, and
> how many conversations, apps and cards were created, whether the agent or a person made them and how each
> conversation started.

It follows the sentences about the by-name activity view, and the Portuguese text says the same. This sentence is fixed
text that reads nothing from the server (the notice's lines about the by-name switch do), and a test fails when a figure of the report has no sentence in it. The operator, who
is the employer in most installs, writes their own privacy notice ([install guide](install.md#privacy-and-account-deletion)):
say that the report exists, who reads it (the workspace's admins), what it holds (counts by workspace and by directory
group, no names), the smallest group size, that the retention is 400 days, and that each opening is logged. The product
does not say whether a notice, a consultation or an agreement is required where you are.

## Reply

The reply holds counts, closed labels and a shown group's name, never a person: a test lists
every field and fails on any other, and a seeded run's JSON is checked for the seeded names,
emails and the name of a suppressed group.

| Field | Meaning |
|---|---|
| `from`, `to` | the UTC days asked for |
| `min_group` | the minimum used, never below 5 |
| `suppressed` | `true` when the workspace has fewer than N members |
| `workspace` | the figures, or `null` when suppressed |
| `groups[]` | `position` (an index into this report's list), `status` (`shown` or `suppressed`), `name` and `figures` (`null` when suppressed) |

`Created` answers a `MadeReport` with `from`, `to`, `min_group` and `suppressed` as above, and:

| Field | Meaning |
|---|---|
| `workspace`, `groups[].figures` | `apps` and `cards`, each with `total`, `by_agent` and `by_person` figures; `null` when suppressed |
| `conversations` | `total`, `manual`, `app` and `routine` figures; `null` when suppressed |

`View` answers one `Overview`: `from`, `to`, `min_group` and `suppressed` as above, `workspace` (`usage` as `workspace`
above, `created` and `conversations` as `Created`'s) and `groups[]` with `position`, `status`, `name`, `usage` and `created`
(`null` when suppressed). The groups of the two readers are read in one snapshot, so a position means the same group in
both. It reads the smallest group size from the workspace's settings in that snapshot, and
defaults the range to the last 30 days.

A figure is `{status, value}` with `status` one of `shown` (a number in `value`), `suppressed` or
`unreported` (token figures only), and `value` `null` otherwise.

## The download

An admin can take the report off the page as a file: `POST /api/workspaces/{workspace}/adoption/report/export`
([API](api.md#post-apiworkspacesworkspaceadoptionreportexport)), for the same period the page shows, as JSON or CSV. It is for the same people
as the report (the workspace's admins, with a browser session) and shows exactly what the page shows, because it is
the same reader: `Service.Export` reads the admin role, the settings, `Usage` and `Created` through the same
`overviewIn` that `View` uses, in the one write transaction that then records the event, so the file and the audit row
are both made or neither. There is no second copy of the small-group rule and no figure the page does not show.

- **JSON** is the report's own reply (the `Overview`), indented. A figure that is not shown keeps `status` `suppressed`
  or `unreported` and `value` `null`.
- **CSV** is one row per figure, with a header row of closed names: `from`, `to`, `scope` (`report`, `workspace` or
  `group`), `position` (a group's index in the report, empty otherwise), `group` (the name of a shown group, empty
  otherwise), `metric` (a closed list: `min_group`, `members`, `agent_users`, `turns`, `input_tokens`, `output_tokens`,
  `apps_total`, `apps_by_agent`, `apps_by_person`, `cards_total`,
  `cards_by_agent`, `cards_by_person`, `conversations_total`, `conversations_manual`, `conversations_app`,
  `conversations_routine`; `workspace` and `group` for a whole workspace or group that is suppressed), `status` and
  `value`. A figure that is not shown has the text `suppressed` (or `unreported`, for a token
  count an engine did not say) in `value`, never an empty cell and never `0`; a suppressed group is one row with no
  name.
  A group's name is written as text: a name that starts with `=`, `+`, `-`, `@`, a tab or a carriage return (after any
  spaces) gets a leading `'`, so a spreadsheet never reads it as a formula.
- The file's name is `adoption-report-<from>_<to>.<format>`: two days and the format, never a group's or the
  workspace's name.

Each download is recorded as `adoption_report_exported` with the `format` and the number of `days`, never a date, a
figure or a group ([audit log](audit.md)); a refused request records nothing. A download is a copy outside the
product, so it is an admin's decision to take and to keep.

## Scope and range

The reader takes a workspace id and never a user id, and reads that workspace's rows only: another
workspace's rows for the same people change no number. It reads in one read-only transaction. The
range starts no earlier than 400 days back (the retention of the usage table) and covers at most
92 days, as the activity view's does; anything else is `adoption.ErrRange`. `Usage` and `Created` leave who may ask
to their caller; `View` checks the admin role itself.

## The page

Settings → Workspace admin → Adoption (`web/src/settings/AdoptionTab.tsx`) shows the report to the workspace's admins.
A member sees no link to it, and opening its address sends them to their own Settings with nothing requested.

- The page asks the route once when it opens, once for each choice of period (the last 30 or 90 days) and once for each
  press of Refresh. It never asks again on focus, on a timer or on a render, because each request is one audited view. A
  development build runs effects twice, so it records two views on open; a production build records one. The 30-day
  choice sends no body, so the server's own clock picks the days.
- Each workspace figure is a name, its number and its definition under it, in the words of this page. A figure that is
  `suppressed` reads "fewer than N" with the report's own `min_group`, a token figure that was `unreported` reads "not
  reported", and neither is ever a blank or a zero. A workspace under the minimum shows one statement saying so and no
  figure.
- The groups are a table: a group's name, members, agent users, replies, apps and cards made. A group below the minimum is a row with no name and "fewer than N" in each cell. A workspace
  with no groups says groups come from the directory and links to the Members page, with nothing to create here.
- The page prints only the typed fields of the reply and says it never shows names, conversations, prompts or replies.
  It has no per-person column, sort or filter.
- Below the report, an admin's form for the [setting](#the-settings) (`web/src/settings/AdoptionSettingsPanel.tsx`),
  read and saved through `GET` and `PUT …/adoption/settings`. The smallest group size says that a lower number would
  reveal what a team of two did. A value outside the allowed range is refused in the form and sends
  nothing, a save that changes nothing sends nothing, and a refusal from the server is shown in words. The save carries
  the `version` the form read: when someone else saved first, the form shows their value and says so instead of
  overwriting them. After a save the page asks for the report once more, so the figures follow the new number in one
  audited view.
