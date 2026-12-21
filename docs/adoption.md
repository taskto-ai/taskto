# Adoption report: what it counts and what it never shows

The adoption report tells a workspace how many of its people use the agent, in numbers that name
no one. It is read inside the server from the daily usage table that already exists, it adds no
table that holds a person, and nothing it computes leaves the server: `internal/adoption`
imports no `internal/egress`, `internal/mail`, `internal/notifications`, `net/http` or
`net/smtp`, directly or through another taskto package, and a test fails when it does.

This page describes the reader, `adoption.Service.Usage`, which has no route yet. The
admin route, the page and the settings come after it and will be described here.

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

The minimum group size defaults to 5 (`adoption.DefaultMinGroup`) and is never below 3
(`adoption.MinGroupFloor`): a smaller value asked for is raised to 3 inside the reader, so no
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
- The shown groups are also guarded as a sum. Take any set of shown groups that share no member:
  the workspace's figure minus theirs is the figure of everyone outside them. When that is
  anyone at all but fewer than N people, or, for an agent figure, when the people outside have
  fewer than N agent users or fewer than N who are not, the figure is held back. So 30 members in
  a group of 14 and one of 15 would give away the one person in neither (30 − 14 − 15), and the
  larger group's figure is suppressed (the group is still listed by name; the tie goes to the
  earlier group). This is checked separately for the members figure and for the agent figures,
  each over the groups whose figure of that kind is shown, and again after each group it holds
  back until nothing is left to find. A search that would take too long gives up and holds back
  the largest group's figure, never lets one through. `suppress.go`'s `GuardUnion` is the one
  helper, so a reader that counts something else by group calls it with its own people (the
  members who made at least one item in place of the agent users).

An honest limit: this guards each figure against subtraction from the workspace total, between a
group and a group it contains, and across any set of groups that share no member. It does not
guard combinations that need an overlap added back (a person in two of the groups is counted in
both), and workspace
admins can already read each group's members (Settings, Members) and each member's activity by
name ([agent-policy.md](agent-policy.md#activity)). The rule keeps a report that is shared,
exported or shown to a sponsor from naming anyone; it does not stop an admin who combines it with
what they already see.

## Reply

The reply holds counts, closed labels and a shown group's name, never a person: a test lists
every field and fails on any other, and a seeded run's JSON is checked for the seeded names,
emails and the name of a suppressed group.

| Field | Meaning |
|---|---|
| `from`, `to` | the UTC days asked for |
| `min_group` | the minimum used, never below 3 |
| `suppressed` | `true` when the workspace has fewer than N members |
| `workspace` | the figures, or `null` when suppressed |
| `groups[]` | `position` (an index into this report's list), `status` (`shown` or `suppressed`), `name` and `figures` (`null` when suppressed) |

A figure is `{status, value}` with `status` one of `shown` (a number in `value`), `suppressed` or
`unreported` (token figures only), and `value` `null` otherwise.

## Scope and range

The reader takes a workspace id and never a user id, and reads that workspace's rows only: another
workspace's rows for the same people change no number. It reads in one read-only transaction. The
range starts no earlier than 400 days back (the retention of the usage table) and covers at most
92 days, as the activity view's does; anything else is `adoption.ErrRange`. Who may ask, and the
admin role, belong to the route.
