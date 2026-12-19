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
- A model with no price (no entry, no input or output price, or counts the engine didn't
  report) is never refused and never costed at zero: its turns are counted as unpriced in the
  estimate, which admins read.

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

`Reserve` runs in one write transaction (SQLite takes the write lock when it begins, and there
is one server per data directory), so concurrent admissions are serialized. It refuses with
`403 budget_exceeded` when `month-to-date spend + unexpired reservations >= cap`. Otherwise it
inserts a reservation of the **turn bound**: `ReservedInputTokens` (200,000) at the model's input
price plus `ReservedOutputTokens` (32,000) at its output price. The reservation is released when
the turn's usage has been recorded (after it, so the two are briefly both counted, never
neither) or when the turn fails to start. A reservation that nobody released expires after two
hours.

A spend is attributed to the user whose usage is recorded: a conversation's owner, a routine's
owner, an app turn's caller, a child's parent owner, an assistant token's user.

## The overrun bound

A turn is admitted only while `spend + reserved < cap`, and each admitted turn adds its bound to
`reserved` in the same transaction. So however many requests arrive at once, the sum of the
admitted turns' bounds stays below `cap + bound`. A turn that uses no more than its bound
therefore keeps the person's spend under `cap + bound` (at most one turn's bound over). A turn
that uses more than its bound (a long agent run with many tool calls) overruns by its excess,
which the next admission sees as soon as its usage is recorded; running turns are never
interrupted. A CLI turn that hops to another account inside one request is one reservation.

## Who can change a cap

Admins, with a browser session, through [the routes](api.md#monthly-spending-caps): an amount from `0` to
`1000000` with at most 6 decimals (`0` refuses every workspace-funded turn), refused with
`409 budget_no_prices` until the workspace has a price table, and audited as
`usage_budget_changed` in the same transaction, without the amount. A cap row goes with its person or
workspace. A member reads only their own cap and spend (`GET .../budgets/me`).

## Alerts

The first time a month a person's estimated spend reaches 80% and 100% of their cap, the person and the
workspace's admins get an inbox notification (`budget_reached`, `budget_member_reached`); `usage_budget_alerts`
keeps each one sent, for as long as usage is kept. A cap of `0` sends none.
