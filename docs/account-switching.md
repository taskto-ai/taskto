# Account switching and workspace-shared accounts

The design of account switching. It builds on CLI workers ([cli-workers.md](cli-workers.md)): there, each
user connects one login per CLI, and a conversation's turns run on it. This design adds:

1. **Several accounts per CLI** for a user: a personal plan and an employer's seat, say.
2. **Workspace-shared accounts**: an account a workspace offers its members, with a mode per
   person: always shared, own only, or own if connected, else shared.
3. **An ordered queue for automatic switching** across accounts and CLIs when one stops (a
   usage limit, an expired login). It is off until the user turns it on.
4. **Each provider's terms linked next to these settings.**

## The terms, and what they decide

Checked on 2026-11-19, against the pages below.

- **Anthropic** ([Claude Code legal and compliance](https://code.claude.com/docs/en/legal-and-compliance)):
  - An end user may sign in to the unmodified Claude Code binary with their own subscription,
    also where a platform hosts it.
  - Developers may not "route requests through Free, Pro, Max, or Ultra plan credentials on
    behalf of their users", nor "collect, store, or intermediate Claude.ai credentials or
    session tokens".
  - It "does not restrict how customers provision and manage their own API keys … for use by
    the customer's own authorized users", billed to the key's owner and not resold.
  - Plan limits "assume ordinary, individual usage".
- **OpenAI** ([terms of use](https://openai.com/policies/row-terms-of-use/), for ChatGPT plans;
  the [services agreement](https://openai.com/policies/services-agreement/), for API keys;
  [Codex authentication](https://developers.openai.com/codex/auth)):
  - The terms forbid sharing account credentials or making an account available to others.
  - Codex's guide treats `auth.json` "like a password" and recommends API keys for automation.
  - Codex rotates its refresh token, so one login shared by several people logs them out of
    each other.
- **xAI** ([terms of service](https://x.ai/legal/terms-of-service), for Grok plans; the
  [enterprise terms](https://x.ai/legal/terms-of-service-enterprise), for API keys): the same
  shape. Its pages refuse automated fetches, so its wording still needs a check by hand.

What this decides:

- **A workspace-shared account is an API key, never a subscription login.** "Shared account"
  could be read as one person's Claude, ChatGPT or Grok login used by everyone (a shared,
  writable `auth.json`, or captured `setup-token`s). That is what the terms forbid, and this
  design doesn't offer it. The workspace's key is
  billed to the workspace, for its own members: the case Anthropic's page allows.
- **The worker never sees a shared key** (spike risk 3: whatever a CLI can read, the commands it
  runs can read). The server keeps the key sealed and adds it to the CLI's requests itself,
  through a proxy (below). The CLI holds only a short-lived token that works for its own turn.
- **Several accounts per user are each the user's own login**, connected through the CLI's own
  sign-in. Nothing is copied between users.
- **Switching between subscription logins is the user's choice, with a warning.** Plan limits
  assume individual use, and automatic switching between subscriptions may break Anthropic's
  and OpenAI's rules. Switching is off by default. The setting says, next to the
  terms' links, that each account must be the user's own and that using extra accounts to get
  around a plan's limits may break its terms. Whether to forbid it outright between two
  subscriptions of the same provider is an open question (below).

## Several accounts per CLI

An account is a CLI config directory (a finding of the [CLI spike](spikes/cli-workers.md)): `config/<cli>` for the first, as today,
and `config/<cli>-<n>` for the others (n is 2 to 9). The account's handle in the API is the
same: `claude`, `claude-2`, `codex-3`. The existing routes keep working on the first account.

- `cli_accounts` gets `slot` (1 for the first) and `label` ("Work", "Personal"), unique per
  user, CLI and slot.
- The worker's calls (login, code, cancel, status, logout, turn) take the slot. The helper maps
  it to the config directory. The worker never chooses one itself.
- Adding an account is starting a login on the next free slot. The account exists once its
  login connects, as today. Disconnecting one removes its directory and sessions only.
- Every account shows its own state and usage limits.

### Which account a conversation uses

A session lives in one account's directory, so changing account starts a new session with a
**hand-off** (the conversation so far before the prompt, as for a change of CLI). The first version of CLI workers started
one only when the conversation had no session on the account. That misses a conversation that
went from A to B and back to A, whose session on A doesn't know B's part. So `cli_sessions`
records when each session was last used, and a turn on an account that wasn't the
conversation's last starts a new session with a hand-off, even when it has an old one there.

## Workspace-shared accounts

An admin adds a shared account for a CLI in the workspace's settings:

| Field | |
|---|---|
| CLI | `claude`, `codex` or `grok` |
| Label | "Company Anthropic key" |
| Base URL | the provider's API by default (`https://api.anthropic.com`, `https://api.openai.com`, `https://api.x.ai`); a gateway's otherwise, under the workspace's egress policy |
| API key | sealed with the server key, write-only: the API says `set` or `not set` |

Table `cli_shared_accounts`, one row per account. A workspace may have several per CLI. Members
see the accounts (never the key), admins change them. A **Test** button calls the provider's
model list with the key, through the egress client.

### Per-person modes

Each member has a mode per workspace, which applies to every CLI:

| Mode | A turn in this workspace runs on |
|---|---|
| `own_else_shared` (the default) | the member's own connected account for the CLI; if there is none, the workspace's first shared account for the CLI |
| `own` | the member's own accounts only |
| `shared` | the workspace's shared accounts only |

- The workspace has a default mode, and an admin can set a member's own. Admins decide, since the
  workspace pays for the key and may want company work on company accounts.
- "First" is by the member's queue (below), then the oldest: a member who queued one of the
  workspace's shared accounts gets that one first.
- "Connected" means the account's state is `connected`. An own account that needs a new sign-in
  falls back to the shared one in `own_else_shared`; in `own` the turn asks for the sign-in, as
  today.
- In `shared` with no shared account for the CLI, the turn is refused with a message that says
  so, rather than falling back to a personal login the workspace chose not to use.
- Tables `cli_member_modes` (workspace, user, mode) and `cli_workspace_modes` (the workspace's default).

### The proxy

A turn on a shared account runs the official CLI in the user's own directories, in a config
directory of its own (`config/<cli>-s<id>`), with no login in it. The CLI is pointed at the
server instead of the provider:

| CLI | Settings for the turn |
|---|---|
| Claude Code | `ANTHROPIC_BASE_URL=<proxy>/cli-proxy`, `ANTHROPIC_AUTH_TOKEN=<token>` |
| Codex | a `taskto` model provider in its `config.toml`: `base_url = "<proxy>/cli-proxy/v1"`, `env_key`, `wire_api = "responses"` |
| Grok Build | `GROK_XAI_API_BASE_URL=<proxy>/cli-proxy/v1`, `GROK_CLI_CHAT_PROXY_BASE_URL=<proxy>/cli-proxy/v1`, `XAI_API_KEY=<token>` |

These are the same settings the CLI workers' gateway tests use, with the server in the gateway's place.

Grok Build needs both addresses. With an API key, the pinned version (1.0.89) sends its model calls to
the xAI API address and ignores the chat proxy's, so without `GROK_XAI_API_BASE_URL` it calls
`api.x.ai` itself, with a token that means nothing there. `GROK_MODELS_BASE_URL` moves the model calls
too, but the CLI then still looks up `api.x.ai`. `TestRealGrokOnASharedAccount` runs a shared account's
turn with the real CLI against a made-up provider on loopback; run it when the pinned version changes,
in a network namespace with loopback only:

```sh
go test -c -o /tmp/cliaccounts.test ./internal/cliaccounts
cd internal/cliaccounts && TASKTO_GROK_IT_BIN=/path/to/grok bwrap --dev-bind / / --unshare-net \
  /tmp/cliaccounts.test -test.run TestRealGrokOnASharedAccount -test.v
```

- **The token** is minted for one turn: the shared account, the user and their account's identity
  (`users.cli_identity`), the conversation and its workspace, and an expiry, sealed with the server key
  (`serverkey.Seal`, so the CLI reads none of it) and signed with the server key (`serverkey.MAC`). The expiry is a fixed two hours: the
  worker's longest turn (30 minutes) and a wait for a free place, with room to spare. It is
  stateless, so a server restart in the middle of a turn doesn't break it.
- **Each request** is checked again, so a change takes effect at once: the signature and expiry,
  the user's number is still the account with the token's identity (a restore of the server's data
  gives numbers again, never an identity, so a token from before it reaches no one given the number
  since), the shared account still exists, the user is still a member of its workspace, the conversation is
  still theirs and not archived, and their mode still allows shared accounts.
- **A token stops with its turn.** The server remembers the turns that ended (in memory) and
  refuses their tokens from then on. A restart forgets that list; the expiry then bounds what
  is left.
- **The server** replaces the token with the real key (`x-api-key` for Anthropic,
  `Authorization: Bearer` for OpenAI and xAI) and forwards the request to the account's base URL
  through the workspace's egress client. Only paths under `/v1/` pass. Responses stream back
  unbuffered. The key never leaves the server process.
- **What the token is worth.** A command the model runs can read it (risk 3). It can make model
  calls on the shared account, as that user, while the turn runs: what the user can do anyway by
  sending a message. It can't reveal the key, and it stops working when the turn ends, the user
  leaves the workspace or the account is removed.
- **Where the proxy is.** It has a listener of its own, not the server's public one, so no
  reverse proxy in front of the server can expose it by mistake:
  - `-cli-proxy-listen` (`TASKTO_CLI_PROXY_LISTEN`): where it listens. In `local` mode the
    default is `127.0.0.1` on a free port, this machine only. In `container` mode the Compose
    file sets `unix:/run/taskto-cli/proxy/proxy.sock`, a socket in the volume the server and
    the worker share: the worker's network reaches the internet only, not the server
    ([cli-workers.md](cli-workers.md#the-workers-network)). The worker relays the CLIs'
    connections from `127.0.0.1:8081` to the socket.
  - `-cli-proxy-url` (`TASKTO_CLI_PROXY_URL`): its address as the CLIs reach it. It defaults to
    the listen address in `local` mode; Compose sets it to the worker's relay,
    `http://127.0.0.1:8081`.
  - It serves only `/cli-proxy/v1/…`, and taskto's tools for CLI turns at `/cli-mcp`
    ([cli-tools.md](cli-tools.md)), with no session and no CSRF: a turn's token is the only
    credential of each.
  - Without a proxy, shared accounts are listed, but turns on them are refused and the reason
    is given.
- **Usage limits.** API keys have no plan windows. The proxy records a model request's `429` on the account,
  with its reset time from `retry-after` or the provider's rate-limit headers, as a limit with
  window `api`. That is what the switching queue reads.

## Automatic switching

The user's queue (Settings → CLI accounts): an ordered list of accounts, their own and the
shared accounts of their workspaces, with a switch that is **off by default**.

- A workspace's [agent policy](agent-policy.md#where-the-model-rules-are-enforced) narrows this: a
  queued account or model it denies (a personal login under `deny_personal_cli_logins`, a model
  outside the allow-list) is never a candidate for a hop, a wait or a selection, and a turn
  that would run on one is refused with `agent_policy_model_denied` instead of being moved
  silently.
- Table `cli_switching` (user, enabled) and `cli_switch_queue` (user, position, and exactly one
  of an own account, a shared account, or a model: a provider and a model id).
- The queue can only hold the user's own accounts, shared accounts of workspaces they are a
  member of, and models that a provider the user may use lists now: the instance's, their own,
  and those of a workspace they are in. Entries that stopped being so (the person left the
  workspace, the provider or the model was removed) are not shown and drop out at the next save. A CLI's own provider (`cli-…`) is refused: those are accounts. At a turn, entries the conversation's workspace doesn't allow are skipped: a shared
  account of another workspace, or what the member's mode rules out.

**When switching is off**, a turn runs on the account the mode picks, as above: the first own
account (by queue order, then slot) that is connected, or the shared one. A known limit doesn't
move it: choosing another account because one is at its limit is switching, which the user
turns on. The turn ends with the limit's message, as before.

**When switching is on:**

- **At the start of a turn**, the conversation stays on the account it last ran on, if that is
  allowed, connected and not limited. Otherwise it takes the first queue entry for the
  conversation's CLI that is, and otherwise the first entry that is, of any CLI.
- **A computer that is offline** counts like an account at its limit: if the account the turn would
  start on runs on the person's computer and that computer has no connection, the turn moves to the
  next entry that can run, with the notice "<account> is offline: this turn runs on <next>", and a
  computer that is offline or lacks the CLI is never a candidate for a later hop
  (`TestSwitchingMovesPastAnOfflineComputer`, `TestOnlyAnOnlineComputerWithTheCLIIsACandidate`). With
  switching off nothing moves and the turn fails with the computer's own text; it never runs on the
  server instead ([paired-computers.md](paired-computers.md#the-cli-turn-on-a-node)).
- **When the account stops** in the middle of a turn, the turn goes on with the next entry that
  can run. An account stops when:
  - the CLI reports a limit as `rejected` (Claude Code's `rate_limit_event`, its limit message;
    Codex's usage-limit error or a window at 100%), or the proxy recorded a `429`, and that limit
    [ended the turn](#when-a-limit-ended-the-turn);
  - the login needs renewing (`login_required`; the account still goes to `reconnect`).
  A stop by the user, a time-out or another failure doesn't switch.
- **Limited** means a rejected limit whose reset time is still ahead, or, without a reset time, one
  recorded in the last hour; or a Codex window at 100% until it resets.
- **Claude Code's weekly model limits** follow the model the account will run. For example,
  if `seven_day_opus` is full, the queue can still pick the account for Sonnet or Haiku.
  `seven_day_sonnet` likewise applies only to Sonnet. The worker keeps both reports, even
  when one arrives during a turn on a different model. Only a matching window or a limit on
  the whole account can cause a switch on failure. The CLI chooses its own default, so
  TaskTo does not guess which model that is. A shared account's model pin takes precedence.
  All other windows, including `five_hour`, `seven_day`, a plain limit message and the
  proxy's `api` window, still apply to every model on the account.
- **The switch is a hand-off, not a resume** (see the [CLI spike](spikes/cli-workers.md)): the next account starts a new session with
  the conversation so far, the prompt, and a note that the previous agent stopped part-way, so
  some steps may have run and its files are in the working directory (shared by every account
  of the user, per conversation). The note includes what the stopped turn had answered so far.
- **The conversation shows it**: a notice "Claude Code (Work) hit its usage limit (resets 3 pm):
  continuing on Codex (Personal)". When the next account is another CLI, the server also sets
  the conversation's model to that CLI, so the picker shows what runs it, and the next turn
  starts there.
- **One worker turn per account.** Each run is a worker turn of its own (`c<conversation>-<turn>`,
  then `…-s1`, `…-s2`). The server numbers their events in one sequence, so a sidecar that
  re-attaches reads the whole chain once.
- **A model at the end**: when no account can run (also after the last switch the cap allows),
  the first model of the queue (in queue order, so accounts always come before models) that the
  conversation's workspace allows takes over. Every attempt, one model after another, asks again,
  right before its own write to the agent runtime: whether the conversation is still its owner's
  (not archived, owner still a member and not disabled), whether switching is still on, and the
  provider and its model list in the database, which is the truth before the agent runtime has
  reloaded. A model of another workspace's provider, of a provider that was removed, or one the
  provider no longer lists is skipped, and so is one the agent runtime refuses; the owner losing
  access, or switching going off, ends the hop with no further write.
- **One decision per turn.** The hop is a claim of the stopped worker turn, not a lock of the
  service: of two requests that both start the same new turn, the first to reach the end of the
  chain makes the decision (a model was set, or none could be), and the other waits for it (it
  leaves when its own caller does) and answers with the same notice and final event, so the model
  is not set twice. Requests for other turns, of the same or another person, never wait for it.
- **A re-attach never sets or announces a model.** A request for a turn that already exists (the
  sidecar reconnecting) ends with the turn's recorded outcome, as it would without a model in the
  queue: no notice, no `continue`, and no write to the agent runtime, whatever the queue or the
  setting is by then. A reconnect after the hop therefore ends with the limit's message. A re-attach
  may still move a turn to the next account, as before, but it changes the conversation's model
  only when its chain already wrote it (a `cli_model_writes` row, see
  [cli-workers.md](cli-workers.md)): otherwise the model stays what the conversation had. Every
  write, the hop's too, carries the model revision the turn found, so one never lands over a
  mention's model.
- **The write is bounded by its caller.** The server's request to the agent runtime ends when the
  caller of the turn is gone and after 15 seconds. That bounds how long the server waits; it does
  not take the write back, because the agent runtime commits a write it has already admitted
  whether or not the server still waits for the answer. So a write whose answer is lost (the
  deadline, a dropped connection, a `5xx`) is uncertain, and the server never treats it as
  refused: it reads the conversation's model back (`GET /model`, 5 seconds, not tied to the
  caller). If the model read is the entry's, the write landed and is the hop. If it is another
  model, or the read fails, the hop ends with no more tries, so a second model is never written
  beside a first that may still land, and the turn ends as it would without a model in the queue.
  Only an answer that says no (an unknown model, a retired conversation) skips the entry for the
  next one.
- **A continued reply keeps the model the person chose.** When the agent runtime answers that the
  conversation is busy with a reply continued on a model the person chose (`409`, reason `busy`),
  the hop ends with no more tries. The runtime also refuses (the same `409`) a model write it
  admitted before a continuation committed, whenever that write reaches its commit, also once the
  continued reply has ended, so a held write cannot undo the person's choice later. A continued
  turn (`pinned`) never takes a hop, nor an account switch.
- **A stop wins.** A stop that lands while the model is looked up or written leaves the model as
  it is (the write is not taken back) and the turn ends as the failure the person stopped, with no
  continuation.
- **What the person sees.** The server sets the conversation's model, then
  ends the CLI turn with a notice ("Claude Code reached its usage limit: continuing on Big
  model") and a final event with `continue: true` and the same hand-off note the next account
  would get. The sidecar (`agent/src/cli.ts`) hands that note to the agent as the turn's result
  instead of the failure. The agent runtime reads the conversation's model for each request, so
  the next request of the same run goes to the model, with the whole conversation so far (the
  CLI's answers are already in its context) and the note, and the model's tools are the
  conversation's usual ones. A submission to continue is not used: the runtime refuses one while
  the conversation is running, which it is during the CLI's turn. The chat shows the notice; the
  model picker of an open conversation is not refreshed at that moment and shows the new model on
  its next normal read (the next turn, or a reload).
- **Nothing left**: if no other entry can run, the turn ends as it would without switching (the
  limit's message, or the Reconnect wait).
- `/cli/wait` answers once the account the conversation would use is connected, so the
  Reconnect wait also ends when the user connects another account.

## API

Under [api.md](api.md#cli-accounts):

- `/api/me/cli-accounts`: the list gains every account per CLI (`id` like `claude-2`, `slot`,
  `label`); `{account}` replaces `{cli}` in the routes; `PATCH /api/me/cli-accounts/{account}`
  sets the label.
- `/api/workspaces/{workspace}/cli-accounts`: shared accounts (`GET` for members; `POST`,
  `PATCH`, `DELETE`, `POST …/test` for admins); `GET`/`PATCH …/cli-accounts/modes` for the
  default and members' modes (admins change them; a member reads their own).
- `/api/me/cli-switching`: `GET` (the switch, the queue, and the accounts that can go in it),
  `PUT` (the switch and the queue).

Each has tests for a cross-user and a cross-workspace attempt: another user's account in a
queue, a shared account of a workspace the user isn't in, a member changing a shared account or
a mode, a token for one account used for another, a token after the user left.

## Testing without real subscriptions

- No sign-in to any real account. The CLI workers' fake CLIs (`internal/cliworker/clitest`) print a
  rate-limit event, a limit message and an expired login; they gain an echo of the base URL and
  token they were given, so tests check the proxy settings reach them.
- The proxy is tested with a fake provider (`httptest`): the key replaces the token, other
  headers pass, `429`s are recorded, a forged, expired or foreign token is refused, and the key
  never shows in a response, a log line or the CLI's environment.
- With `TASKTO_CLI_IT_BASE_URL` and `TASKTO_CLI_IT_KEY_FILE` (as for the CLI workers), an integration test
  runs the real Claude Code and Codex through the proxy to an OpenAI-compatible gateway: a
  shared account whose base URL is the gateway.
- **What needs real logins to check**: two subscription logins of one CLI side by
  side (separate config directories, and separate Keychain items on macOS); that a real plan
  limit triggers the switch; a real Anthropic, OpenAI or xAI API key through the proxy.

## Slices

1. This note.
2. **Several accounts per CLI**: migration, slots in the worker and its remote API, the API by
   account handle with labels, sessions' last use and the hand-off on an account change, the
   web app's list of accounts.
3. **Workspace-shared accounts**: migration, the admin API and modes, the proxy and its tokens,
   choosing the account by mode, the workspace settings with the terms' links.
4. **The switching queue**: migration, `/api/me/cli-switching`, switching at the start and in the
   middle of a turn, the model change, the web app's queue with the warning and the terms' links.

## Open questions

Defaults taken, still open to change:

1. **Switching between two subscriptions of one provider** is allowed, off by default, with the
   warning above. The stricter option is to switch only to another provider or to an API key.
2. **Modes apply to every CLI**, set by admins, defaulting to `own_else_shared`. Modes per CLI,
   or chosen by members, are possible later.
3. **A shared account is shared with every member** of the workspace. Choosing which members can
   use one (a list per account) can come later.
4. **A model can end the queue**, after the accounts. Each model the user queues is one they
   chose to continue on, with the conversation's history, and it bills the provider account it
   belongs to. A model that is not at the end of the queue is still tried only when no account
   can run.
5. **The conversation stays on the account it switched to** until that one stops, rather than
   going back once the first one's limit resets, to save hand-offs.
6. **The proxy's token can't be revoked before it expires**, by design (stateless). Removing the
   account or the member stops it at once anyway.

## When a limit ended the turn

A CLI can report a full window and still go on, for example on paid extra usage, and then fail for
another reason. Waiting or switching would then repeat work. So a reported limit counts for an
ordinary chat's wait and switch only when one of these holds (`cliworker.LimitTrail`):

- **nothing was done since the last refusal**: no new text, thinking or tool after it. The words of
  the failure don't matter then, so a message TaskTo doesn't know still waits or switches. A tool that
  had already started, and the refusal's own text repeated as the failure, are not new work;
- **the failure starts with the CLI's own words for a limit** (`internal/cliworker/limitwords.go`, a
  list per CLI): "You've hit your … limit", "out of extra usage", "Credit balance is too low", "Your
  workspace is out of credits", "You hit your spend cap", "Quota exceeded. Check your plan", Grok
  Build's "You’ve reached your free Grok Build usage limit", or a request the provider refused with
  `402` or `429`. The same words later in a message, such as a tool's "status 429" or "disk usage
  limit reached", don't count;
- **the provider returned a `429` for a model request** on a workspace's shared account. Any other
  response to a model request started after that refusal supersedes it, including a server error.
  Requests already in flight and calls that only count tokens or list models do not count.

A window at 100%, which Codex gives after the turn, and a limit recorded before the turn are not
refusals: after any work in the turn, only the failure's own words or the `429` count. An Antigravity
turn counts only when it was refused before it started. A limit that was reported but didn't end the
turn is logged, with the turn's id and CLI only. The limit itself is still recorded on the account.

An unrelated failure right after a refusal, with no work between them, can't be told from a limit in
unknown words, and still counts as one.

### What the pinned CLIs say

The messages were recorded from Claude Code 2.1.311, Codex 0.169.0 and Grok Build 1.0.89, run headless
with no network against a stand-in for their provider that refused the first request, or the one after
a tool had run. The recordings are `internal/cliworker/clitest/recorded/*.jsonl`, each with whether it
is a limit; the parser's tests read all of them, and the chat's wait and switch tests replay a part.

- **Running out of credits or reaching a spending cap is a limit by itself**, with no full window
  reported. Claude Code marks it `billing_error`, Codex names it in `turn.failed`, and Grok Build puts
  the provider's `402` or `403` in a JSON text after "Internal error:". It has no reset time, so a wait
  tries again in an hour.
- **A refusal Claude Code marks `rate_limit` or `billing_error` counts in any words.** The exception is
  "Server is temporarily limiting requests (not your usage limit)", unless the provider also reported a
  rejected window.
- **A bare `429` from Codex or Grok Build** ("exceeded retry limit, last status: 429", "Request failed
  (HTTP 429)") may be a short throttle. It counts only beside a limit that was reported or stored, and
  marks nothing on the account. On a shared account the proxy's own `429` decides.
- Codex can prefix a failure with "Error running remote compact task: ". An ordinary chat checks
  the message after that exact prefix. For Claude Code and Grok Build, the result and each separate
  entry in the CLI's error list are checked for a spent limit. A new line within an entry does
  not start a new check. Grok Build's team credit message must come with a provider `403`.
- **Codex's "To use Codex with your ChatGPT plan, upgrade to Plus"** isn't a limit: waiting doesn't help.

What stays uncertain:

- the stand-in's replies follow the codes and headers the programs look for, not replies recorded from
  the providers. The words Codex and Claude Code make themselves are certain; Grok Build passes the
  provider's own text on, so a new text with a `403` or a bare `429` isn't recognised;
- Codex and Grok Build mark no refusal in their output, so new words of theirs count only beside a
  reported limit with no work since;
- Grok Build kept retrying a `500` for longer than the recording ran, so its final words aren't recorded;
- a paired computer with an older node still reports a limit by that version's wider words.

A turn that starts without its owner is stricter: it counts as limited only when its failure also
starts with one of the few plan limit messages of `endlimit.go`, so credits and caps end it as a failure.

## Waiting for a limit

In Settings, turn on **Wait for the usage limit to reset and continue automatically**
to let a failed CLI reply continue while you are away. This is off by default.
A full window or a rejection can stop the turn before the worker starts. A failure
during a turn must carry a limit from that turn, and the limit must have
[ended it](#when-a-limit-ended-the-turn). A login failure or unrelated error
doesn’t start a wait.

A selected personal account stays selected. With switching enabled and no explicit
choice, the server checks eligible accounts in queue order and waits until the
earliest reset among them and the current account. Each account needs every
applicable window to reset. Unknown resets expire one hour after observation.
A wakeup checks the original account identity, current queue, workspace rules,
model revision and usage again. A removed account or replacement login cannot
stand in for the selected account. The sidecar admits only the same failed turn.
A workspace's shared account is bound to its key and address as they were when the
reply was checked: the server's proxy refuses a turn whose shared key was replaced
after that, and the worker is not started if the owner was disabled, left the
workspace or shared the conversation in between. A wait exists only in a
conversation nobody else can read, so sharing it cancels the wait.

The failed reply shows the next attempt in local time. **Cancel wait**, sending
another message, continuing manually, changing models, archiving the conversation
or turning off the setting cancels pending work. The wait is removed only once the
reply was accepted: while the failed reply is still being saved, the wakeup tries again
after 30 seconds, and each try counts as one of the five waits. A wakeup more than 24 hours late
expires. After five waits the server stops and notifies the owner. Opening a
notification checks the conversation’s access again.

The same setting covers [routine runs](api.md#routines) on model providers.
Their limit reports have no structured reset time, so the retry is due in one hour.
A routine always keeps its original model and never switches into the CLI queue. A routine on a
[coding agent](api.md#routines-on-a-coding-agent) waits on the account its owner accepted, until that account's
windows reset or for one hour when no reset is known, and never uses another account. It goes on only in the
same CLI session; if that is gone, the run ends as `routine_effects_unknown`. It waits only while nobody else can read its conversation. For a routine on a model provider, the wait
is bound to the provider account's credential (its endpoint and sealed key) as it was when
the run failed: if an admin changes the key or endpoint, or removes and recreates the
account, the wait ends and the run fails.
