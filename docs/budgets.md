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

Three rules keep a reservation from holding more than its turn needs:

- **A CLI turn's hop.** A pass of a CLI turn releases its reservation as soon as its usage has been
  recorded, before the hop to the next account reserves for itself, so near the cap the hop is
  admitted against the real spend and not against a bound the finished pass no longer needs. The
  reservation the hop made is the one that is handed on and released at the end of the chain.
- **A continue admitted on another model.** The model the runtime admitted is reserved for first and
  the reservation of the requested model is released after, so the two are briefly both counted,
  never neither. If the admitted model's reservation is refused (the cap was reached meanwhile) or
  fails, the running turn keeps the reservation it had; it is never left with none.
- **Unknown outcomes.** A submission whose outcome is unknown (a timeout or a reset, where the turn
  may have started) keeps its reservation, and each repeated send would otherwise hold another bound
  for two hours and lock a person near their cap out. A person's reservations of unknown outcomes
  are therefore capped at `MaxUnknownOutcomes` (3): marking one more removes the oldest, so repeated
  failing sends hold at most three bounds. The reservation of a turn that is known to be running is
  never marked and never trimmed. The choice is a cap rather than a shorter expiry because a turn
  that did start keeps its full two-hour bound, while a stream of failures can no longer pile up;
  the turns the trimmed reservations stood for, if they ran, are seen by the next admission as soon
  as their usage is recorded.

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

Setting and removing caps is `budgets.Service.SetCap` and `ClearCap`: an amount from `0` to
`1000000` with at most 6 decimals (`0` refuses every workspace-funded turn), refused with
`409 budget_no_prices` until the workspace has a price table, and audited as
`usage_budget_changed` in the same transaction. `SetUnlimited` gives one person **no cap**: a row
with no amount that overrides the workspace default for them (it can't be given to the default
itself, which is removed instead), audited with `unlimited` set; clearing the person's row puts
the default back. A cap row goes with its person or workspace.
