# Monthly spending caps

An admin can give each person a monthly spending cap, in the currency of the workspace's
[price table](api.md#model-price-table-and-estimated-cost), and a default cap for members with
none of their own. A turn the workspace pays for is refused at admission when the person has
reached their cap. Everything here is an estimate from token counts and the admin's prices,
never the provider's bill.

## What counts

- Only spend the workspace pays for: a turn on a workspace key or on a workspace shared CLI
  account, which is the `funding` of its usage rows (`workspace_key`, `workspace_cli_account`).
  A person's own provider, their own CLI login and a paired computer never count and are never
  refused.
- The month is the UTC calendar month. The spend is the estimated cost of the person's usage
  rows of the month with that funding, priced with the price version valid on each row's day.
- A model whose own price is missing (no entry, no input or output price, or counts the engine
  didn't report) is never refused and never costed at zero: the turn passes unchecked and its usage
  is counted as unpriced in the estimate, which admins read. That holds only for a *concrete* model.
  A turn on `default` (or no model at all), which a CLI turn on a workspace shared account often is,
  is not unpriced: it takes the shared account's pinned model when it has one, and otherwise the
  highest-priced entry of its engine in the effective table (the admin's version in force, or the
  [default prices](api.md#model-price-table-and-estimated-cost) before the first one). Only an
  engine with no priced entry at all passes unchecked.
- The check against the cap is of the person's whole month of workspace-funded spend, whatever
  models it was on, so it never depends on the model a turn was asked for matching the model the
  provider or the CLI reported in the usage rows.

## Admission and reservations

Every entry point that spends tokens asks `budgets.Gate.Reserve` right before it submits:

| Entry point | Where |
|---|---|
| Chat send, including delegated sends and wake messages for an owner | `conversations` `handleSend` |
| Start of a conversation: routines, app turns, delegated children, assistants' `open_conversation` | `conversations` `start` |
| Assistants' `send_message` | `conversations` `assistantTurn` |
| Continue and switch model | `conversations` `handleContinue` |
| A routine's or a conversation's limit wait | `conversations` `admitLimitWait` |
| CLI turns, on a workspace shared account | `cliaccounts` `handleTurn` |
| A CLI turn's hop to the next account | `cliaccounts` `switchAfter` |

A start reserves before it writes its conversation, so one refused for the cap leaves no conversation
in the person's list, and the same origin key can start later. The conversation the agent runtime made
for it, which names the model to reserve for, is removed. A start that finds its conversation already
there leaves it as it is.

A limit wait that is refused for the cap ends where it stands: the person is notified that the wait
ended, and a routine's run ends failed with `routine_budget_exceeded`; nothing resumes.

`Reserve` runs in one write transaction (SQLite takes the write lock when it begins, and there
is one server per data directory), so concurrent admissions are serialized. It refuses with
`403 budget_exceeded` when `month-to-date spend + unexpired reservations >= cap`. Otherwise it
inserts a reservation of the **turn bound**: `ReservedInputTokens` (200,000) at the model's input
price plus `ReservedOutputTokens` (32,000) at its output price. The reservation is released when
the turn's usage has been recorded (after it, so the two are briefly both counted, never
neither) or when the turn was refused for certain. A reservation whose turn may still be running is
never released early: when the wait for the turn fails, on shutdown, when the outcome of a submission
is unknown or when the usage can't be recorded, the row is left to expire two hours after its
admission. Every admission of a workspace-funded turn first removes the expired rows of everyone,
capped or not.

Five rules keep a reservation from holding more than its turn needs, and a sixth keeps a stale
handle from touching another admission's row:

- **A CLI turn's hop.** A pass of a CLI turn releases its reservation as soon as its usage has been
  recorded, before the hop to the next account reserves for itself, so near the cap the hop is
  admitted against the real spend and not against a bound the finished pass no longer needs. A pass
  that recorded no usage releases nothing: it may have spent without reporting, so its bound is kept
  until the next account's reservation is made, and then released. The next pass is reserved for
  whether the chain starts it (`switchAfter`) or finds it already started, as a reattached request
  does; a refusal of the cap in either case ends the chain with the budget notice (and stops a turn
  that was already started), and the reservation made is the one handed on and released at the end
  of the chain.
- **A CLI turn's hold lasts as long as the worker's turn.** The reservation and the instance slot belong to one
  turn of the worker (one segment of a chain), not to the request that started it, and every request
  that follows the turn shares them (`internal/cliaccounts/turn_holds.go`). They end once: when a
  follower has read the turn's end and its usage is recorded, or when a watcher finds the turn over or
  twice in a row unknown to the worker. The watcher takes over when nobody follows: the sidecar went
  away and the background reader gave up, or the answer to a start was lost or cut short. While the worker can't be
  reached they stay, for two hours at most.
- **A restart.** A reservation names its turn (`turn`, migration 0404), so a turn that is followed again after
  the server restarted takes over the row it has. It isn't admitted a second time, and its own row
  never counts against it. At its start the server asks the worker which turns it has (`RebuildHolds`): a turn that still
  runs is held again with no request, and one that finished meanwhile has its usage recorded and its reservation
  released.
- **One request at a time admits a turn.** A second request for the same turn waits until the first has started it and then
  follows it. A hold is given back only by its own, never by a request that lost.
- **A computer's turn** that was ended only on the server keeps its hold until the computer confirms the stop, for two
  hours at most.
- **A continue admitted on another model.** The model the runtime admitted is reserved for first and
  the reservation of the requested model is released after, so the two are briefly both counted,
  never neither. If the admitted model needs no reservation (a coding agent's provider, a person's
  own provider, no cap, or a concrete model with no price) the requested model's bound is released
  and the turn holds nothing. Only if the admitted model's reservation is refused (the cap was
  reached meanwhile) or fails does the running turn keep the reservation it had; it is never left
  with none then.
- **Unknown outcomes.** A submission whose outcome is unknown (a timeout or a reset, where the turn
  may have started) keeps its reservation, and each repeated send would otherwise hold another bound
  for two hours and lock a person near their cap out. A person's reservations of unknown outcomes
  beyond the newest `MaxUnknownOutcomes` (3) are therefore evicted, but only those admitted more
  than `UnknownGrace` (10 minutes) ago, when another is marked: a turn whose submission timed out
  may well be running, and evicting its bound would let concurrent turns overrun the cap. Inside
  the grace period every unknown outcome is kept, however many there are, so a burst of failing
  sends can hold more than three bounds for ten minutes; after it the oldest are evicted, so
  repeated failing sends settle at three bounds. Ten minutes is long enough for a turn that did
  start to report its first usage and short enough that a stream of failures doesn't lock someone
  out for two hours. The reservation of a turn that is known to be running is never marked and
  never trimmed. The turns the evicted reservations stood for, if they ran, are seen by the next
  admission as soon as their usage is recorded.
- **Handles.** A reservation's id can be reused by SQLite once its row is gone, so each row carries
  a random token that the handle holds, and releasing or marking compares the id, the workspace, the
  person and the token: a stale handle never touches a newer row.

A spend is attributed to the user whose usage is recorded: a conversation's owner, a routine's
owner, an app turn's caller, a child's parent owner, an assistant token's user.

## The overrun bound

A turn is admitted only while `spend + reserved < cap`, and each admitted turn adds its bound to
`reserved` in the same transaction. So however many requests arrive at once, the sum of the
admitted turns' bounds stays below `cap + bound`. The bound is a bound **per admission, not per
turn**: it is what one admission reserves (200,000 input and 32,000 output tokens at the model's
prices), and an agentic turn, with many tool calls and a long context read again at each step, can
use more input than that, and so cost more. Its excess is seen by the next admission as soon as the
usage is recorded; running turns are never interrupted. So a person can end a month over their cap by
the excess of the turns admitted before it was reached, and the cap is an estimate's limit, not a
guarantee against the bill.

## Who can change a cap

Admins, with a browser session, through [the routes](api.md#monthly-spending-caps): an amount from `0` to
`1000000` with at most 6 decimals (`0` refuses every workspace-funded turn), refused with
`409 budget_no_prices` until the workspace has a price table, and audited as
`usage_budget_changed` in the same transaction, without the amount. `SetUnlimited` gives one person
**no cap**: a row with no amount that overrides the workspace default for them (it can't be given to
the default itself, which is removed instead), audited with `unlimited` set; clearing the person's row
puts the default back. A cap row goes with its person or workspace. A member reads only their own cap and spend (`GET .../budgets/me`). A group's cap is changed through the
[group routes](#group-caps) by the same admins, and never by the person it binds.

## Group caps

An admin can also give a SCIM directory group ([scim.md](scim.md)) a monthly cap meant to apply to each of its
people (`usage_group_budgets`, one row per group, in the price table's currency, the same amounts as a person's cap).
Admins change it with a browser session through [the group routes](api.md#get-apiworkspacesworkspacebudgetsgroups)
(`409 budget_no_prices` until the workspace has a price table; no "unlimited": the exemption stays per person), audited as
`usage_group_budget_changed` with the currency and whether it was cleared, never the amount or the group's name. The row
can't name a group of another workspace, and goes with the group (also when the directory deletes it) and with the workspace.

### The effective cap

One query decides a person's cap in a workspace (`internal/budgets/effective.go`), and `Reserve`, the alerts,
`GET .../budgets` and `GET .../budgets/me` all use it, so they cannot disagree. Nothing is cached: each call reads the
person's own row, the groups they are in and the default again, and `Reserve` reads them in the same write transaction that
holds the reservation, so a concurrent change of a group, a membership or a cap can't let two admissions pass when only one fits.

1. The person's own row with an amount: that cap, even when it is wider than their group's or the default's (`cap_source`
   `person`).
2. The person's own row with no amount (**No limit**): no cap at all. A group cap never overrides an exemption (`unlimited` in
   the admin's view, `none` in the member's).
3. Otherwise the narrowest of the caps of the groups of this workspace the person belongs to that have one, and the workspace
   default if there is one (`group` or `default`; when a group's cap equals the default's, `group`). A group with no cap says
   nothing, and with several groups the smallest cap wins whatever the order.
4. Otherwise no cap (`none`).

Only live members of the workspace count: a person the directory deactivated has no membership, so no group applies to them,
and it applies again from the next call when the directory activates them. A group of another workspace never applies, even
to a person who is in both. Leaving a group, deleting it or clearing its cap changes the very next admission and nothing else:
spend and unexpired reservations stay as they are, and a reservation already held is neither released nor changed.

The refusal is the same `403 budget_exceeded` with the effective cap, and says nothing of a group. The admin's overview shows
each person's `cap_source` and, for `group`, the id and name of the group that binds; a member's `GET .../budgets/me` shows
their `cap_source` only, never a group's id or name, and no reply shows another person's cap or groups. Saving or clearing a
group's cap writes only the audit row of [the group routes](api.md#get-apiworkspacesworkspacebudgetsgroups); working out a cap writes none.
The [overrun bound](#the-overrun-bound) is unchanged: it is per admission, whatever cap binds.

## Alerts

The first time a month a person's estimated spend reaches 80% and 100% of their cap, the person and the
workspace's admins get an inbox notification (`budget_reached`, `budget_member_reached`); `usage_budget_alerts`
keeps each one sent, for as long as usage is kept. A cap of `0` sends none. The percentages are of the person's
[effective cap](#the-effective-cap), so a group's cap alerts like a personal one: a person who joins a lower-capped
group mid-month is told only of the thresholds not yet sent, and none are sent again after they leave it.

## Reconciliation

An admin can record what a provider invoiced for a UTC month and engine and read it beside the estimate of the
same usage ([API](api.md#provider-invoices)). It is manual: nothing is imported and no billing service is called.

- **The estimate is only what the workspace pays for.** The same rule as the caps: usage with the funding
  `workspace_key` or `workspace_cli_account`, including usage with no person, priced with the version valid on each
  row's day. A person's own provider or login and a paired computer are never in it, because no invoice to the
  workspace covers them. A row recorded before the funding was kept is counted apart (`unknown_funding_turns`) and
  never in the estimate.
- **An estimate is not a bill.** Turns the table can't price are counted as unpriced and make the figure a lower
  bound, never a cost of zero. The difference is exact (the invoice minus the estimate), so a drift is visible and
  not rounded away.
- **The month is UTC.** A provider's own billing period may start on another day or in another time zone, so a
  difference can be a period's edge and not a price. The invoice's month is the month the admin chooses to compare.
- **Usage leaves the estimate with its account.** Deleting an account removes its usage rows, so the estimate of a
  past month can shrink afterwards while the invoice stays; usage is kept for 400 days and only months still inside
  that can be compared or entered.
- **An invoice leaves with its month's usage.** An invoice is kept only while its month can still be compared or
  entered, which is the same cutoff as the usage's 400 days (the first month that starts on or after it). The server
  removes older ones in batches when it starts and every hour, so they stop counting toward the 1000 a workspace
  keeps. It is retention, not an admin's action, and records no audit event.
- **An invoice is in the price table's currency**, and is refused until the workspace has a table. If its currency
  ever differs from the table's, the row says `currency_mismatch` and shows no difference.
- **Nothing here is enforced.** An invoice never changes a cap, a reservation or an alert. Entering, changing or
  removing one is audited as `usage_invoice_changed` without the amount, and no member's reply carries it.

## In the web app

Workspace admin → AI and voice → Spending limits (`web/src/settings/BudgetsTab.tsx`) lists every member with their limit,
what they have spent this UTC month, how much of the limit that is, and their unpriced turns, which are allowed and only
flagged. An admin sets the workspace default, gives a person their own limit, exempts them with **No limit**, or puts the
default back. Amounts are shown exactly as the API gives them, in the currency of the reply; without a price table the screen
says so and links to Model prices, and a save the server refuses with `budget_no_prices` shows the same way. A list the API
cut at 5000 members says so. Every member sees only their own limit, spend and remaining amount, and the day the month
resets, in Settings → AI and voice → Spending limits (`GET .../budgets/me`).

The people table has a **Where it comes from** column, read from each person's `cap_source`: their own limit, a group (named, from
`cap_group`), the workspace default, none or **No limit**. Below the default is **Groups**
(`web/src/settings/BudgetGroups.tsx`), the workspace's SCIM groups with their number of people and their limit (`GET
.../budgets/groups`), where an admin sets a group's limit for each of its people or removes it; a group has no **No limit**,
which stays a person's own choice, and a refusal with `budget_no_prices` or `budget_cap_invalid` shows the same messages as
a person's. A workspace with no groups says they come from the directory and links to the groups on the Members page, with no
way to create one here. A group deleted while the form is open reloads the list. A member's page says whether the limit is
their own, a group's or the workspace's, and never which group; the page only shows what the routes answer and works out no
cap.

Workspace admin → AI and voice → Model prices ends with **Provider invoices** (`web/src/settings/ProviderInvoices.tsx`), the
screen of [Reconciliation](#reconciliation). It lists the last six UTC months, ending at the month an admin picks (the
last twelve can be picked), one row per month and engine with the invoice, the estimate and the difference, exactly as the
API gives them and in the price table's currency. A row without an invoice offers **Add**, a recorded one **Edit** and
**Remove**, and **Add an invoice** takes any month and engine. An estimate with unpriced turns is shown as "at least" with
how many turns, turns of unknown funding are shown as not counted, an invoice in another currency shows no difference, and
without a price table the section says so and links to the table. The columns say which figure is the admin's own entry
and which is the estimate from token counts and prices.
