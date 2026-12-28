# Missing assistant tools: a design

A person's own assistant, connected over MCP with a restricted grant
([mcp.md](mcp.md#restricted-assistants)), can open conversations, follow them, read what it was
granted and ask for routine decisions. It can't answer a question or a permission prompt, read the
machine's load, or give the turns it starts any tools, files or skills. This note designs those abilities and says which will not exist.

> **Status:** decided. All the [build steps](#build-steps) are built. [What was decided](#what-was-decided) lists the choices.

## Decided or forgotten

Each gap, whether it is missing on purpose, and where that is recorded.

| Gap | Missing by | The record |
|---|---|---|
| Answering permission prompts | Decision, a safety rule | [AGENTS.md](../AGENTS.md): "CLI turns run with permission prompts, answered by the conversation's owner in the web app." [mcp.md](mcp.md#conversation-reads): "Only you can answer CLI permission requests in the web app." [agent-policy.md](agent-policy.md#what-is-enforced): "another member, an admin, an access token and the sidecar's capability are refused". |
| Answering a conversation's questions | A recorded limit with no reason given, and nothing to answer today | [mcp.md](mcp.md#batches-and-lifecycle): "Answering a conversation's questions or permission prompts, choosing a CLI account and switching CLI are not available." `ask_question` exists only in a delegated child, and an assistant's conversation has no tools, so it can neither ask nor delegate. |
| Machine load | Decision | [api.md](api.md#get-apiworkspacesworkspacecapacityload): "an access token, an operator's too, is `403` `token_refused`". `host_metrics` is session only too ([data-sources.md](data-sources.md)). |
| Owner tools, attachments, skills and CLIs on assistant turns | Decision | [mcp.md](mcp.md#starting-and-following-a-conversation): "These text turns have no owner tool capability, attachments, skills or CLI access." That page gives no reason; the nearest is in [agent-safety.md](agent-safety.md#4-a-conversation-others-can-post-in-has-no-tools): about people who can post: a message from someone else "would be an action of the owner's, decided by that person". |
| `list_skills` and `read_skill` for the assistant itself | Omission, closed by step 1 | A general token had both, `Assistant.Allows` had no case for them, and no page said why. |
| Choosing and switching the CLI account | A recorded limit; switching is a decision | The sentence quoted above, and [account-switching.md](account-switching.md#the-terms-and-what-they-decide): "Switching between subscription logins is the user's choice, with a warning." |

Routine activation, manual runs and deletion need the owner on purpose. They are out of scope and
stay as they are.

## What the code gives, and three traps

- **The grant.** `auth.AssistantGrant` is JSON in `access_tokens.assistant`. `AssistantClient.Check`
  asks, at every call and again inside a write's transaction, that the token is live, its owner is an
  enabled member, and its `scope_revision` and grant are the ones the request came with.
- **The conversation.** An assistant's conversation has `tools_held = 1` and a row in
  `assistant_starts` that binds it to the token. `assistantScope` is the one check that a
  conversation is this token's, private, active and not concluded. `conversations.PrincipalOf`
  refuses it, which is what keeps every owner tool, CLI turn and approval away.
- **The precedent for limited tools.** A delegated child gets a capability of its own
  (`internal/agenttools/child_scope.go`), accepted for named tools only and rechecked on each call.

The traps:

1. **A new grant field can lock out every connected assistant.** `Check` compares the stored JSON
   with the grant encoded again (`t.assistant IS ?`). A field that is always encoded makes every
   stored grant differ, so every existing assistant token would be refused. New fields are encoded
   only when they are on (`omitempty`), so an old grant encodes to the same bytes.
2. **An inbox request holds text values only.** `internal/notifications/render.go` reads a request
   as a map of strings. A list or a number in it makes the inbox item fail, so a new request
   encodes each value as a string. `attachments` is the one list, which `requestParams` turns into
   the text of its paths.
3. **Tools must not make the conversation look like the owner's chat.** `interactiveChat` accepts any
   conversation with no origin when the caller is marked `Chat`. An assistant's conversation has
   none, so its calls never carry that mark. A class in `approval_classes` is then refused with
   `agent_approval_unavailable`, as [agent-policy.md](agent-policy.md#approval-classes) already says.

## Rules for every tool here

- **Assistant tokens only.** General and `audit:read` tokens gain nothing.
- **No silent gain.** Each ability is a new switch that is off when absent. Nothing is implied by
  `change`, `files` or `open`, and no migration turns one on. The owner turns it on in **Settings →
  Access tokens**, which changes the revision and so ends pending requests.
- **`cli`, `cli_accounts` and `load` are not offered on the OAuth consent page**, and that route refuses them
  (`400 bad_request`). They need a deliberate change in Settings afterwards.
- **Access** is the token owner's, asked now: `assistantScope` for a conversation,
  `access.Checker` for a space, `Check` before and after the tool.
- **A cross-user attempt** (another person's conversation, another token's, another workspace's, or
  an id that never existed) always gets the same refusal, "conversation request unavailable or
  refused", or `not found` for a space. The reply never tells the cases apart.
- **The agent policy** applies through `CallContent`: a denied class is `agent_tool_denied` and left
  out of `tools/list`, a class needing approval is `agent_approval_unavailable`, a denied space is
  `agent_space_denied`. A model or CLI is checked with `UsableModel` and `AdmitTurn`.
- **Audit.** A grant change records `access_token_scope_changed` with the new switches as booleans.
  Use is `access_token_used`, at most once a minute. A tool's own event is named below. No event
  holds a prompt, question, answer, file name, skill or account label.
- **Limits.** `/mcp` has no request limit of its own that this review found, so each tool below has
  one per token, from `internal/ratelimit`, answering `429` with the seconds to wait.

The new switches: `skills`, `waiting`, `questions`, `turn_files`, `attach`, `load`, `cli` and
`cli_accounts`.

## The tools

### `list_skills` and `read_skill`

| | |
|---|---|
| Class, inputs | `read`. None; `name`. The definitions in `tools.json`, unchanged. |
| Grant | `skills`. |
| Access | `skills.Store.ForAgent` for the token's owner. A skill they can't use is `skill_not_found`. |
| Policy | Denied spaces' skills are left out, as for any agent. |
| Audit, limits | No event of its own. 60 calls a minute. Read-only, so a repeat is harmless. |
| Reply | As today. Never another person's skill, and never whether one exists. |

With `skills` and `turn_files` both on, the turns the assistant starts also get the index and these
two tools, through the [turn capability](#the-turn-capability). `skills` alone never adds them, so a
token given it earlier doesn't gain them when turns learn to read.

Tests that fail without the guard: an assistant with every other switch is not offered them and a
call is refused; a skill of a space the owner left is `skill_not_found`; another member's personal
skill is `skill_not_found`; a denied space's skill is not listed.

### `list_waiting_prompts`

Tells the assistant that a permission prompt waits, so it can tell its owner where to go. It
answers nothing.

| | |
|---|---|
| Class, inputs | `read`. `limit` (1 to 20, default 10). |
| Grant | `waiting`. |
| Access | The owner's own active conversations in the token's workspace, through the check behind `GET …/cli-permissions` (role owner). Shared conversations are never included, one the owner shares neither. |
| Policy | Class `read`; nothing else applies. |
| Audit, limits | No event of its own. 12 calls a minute. Read-only. |
| Reply | For each: `kind` (`cli`, `tool`, `computer`, `request` or `question`), `asked_at`, `conversation_id` (`request_id` for a request), and `class` and `expires_at` when the server set them. A request or a question is listed only to the token that made or was asked it. `incomplete` says there may be more. |
| Never | The prompt's id, tool, input or summary, or the conversation's title. The command may hold private text, and text written by an injected agent must not reach a second agent as if it were a request. |

Tests: a prompt of another member, of another workspace and of a conversation shared with the owner
is not listed; the reply's fields are a closed list; a prompt whose input holds a marker never shows
it; calling the tool leaves the prompt pending.

### The turn capability

`questions`, `turn_files` and `attach` need turns that can call a few tools. They get a
capability of their own, never the owner's:

- `ttassist1.<conversation>.<MAC>`, over the conversation, its runtime identity, the token's id and
  its `scope_revision`, under a purpose of its own. It is sent as the message's `capability`.
- `internal/agenttools` accepts it for a fixed list of names, worked out at each call from the grant
  as it is now. Any other name is `not found`, whatever the sidecar offered.
- Each call asks `assistantScope` and `Check` before and after the tool. Revoking the token,
  changing a switch, concluding, archiving, sharing or the owner taking over ends it at once.
- `tools_held` stays 1 and `PrincipalOf` is unchanged, so the owner's tools, the browser, cloud
  files, paired computers, delegation and `request_secret` stay out of reach.
- The sidecar offers the model only the names the server sends with the message. The refusal at the
  call is the enforcement.

Tests: every tool of `tools.json` outside the list is refused with this capability; a capability of
one conversation, token or revision is refused for another; each way of ending it above refuses the
next call; an owner's or child's capability is refused here, and this one there.

### `ask_question` on the turn, `read_question` and `answer_question`

The model in the assistant's conversation asks for missing information and ends its turn. The
assistant that opened it reads the question and answers, as a parent agent does for a child.

| | |
|---|---|
| Class, inputs | `ask_question` (`write`): `text`, `options`, as today, 4 KiB in all. `read_question` (`read`): `conversation_id`. `answer_question` (`external`, since it starts a turn): `conversation_id`, `question_id`, `text` up to 16 KiB. |
| Grant | `questions`. Answering also needs `change`, as `send_message` does. |
| Access | `assistantScope`: only a conversation this token opened and still controls. |
| Policy | The class of each, and the model rules and spending cap that `send_message` meets. |
| Audit | `assistant_conversation_managed` with `action: answer_question`, in the transaction that takes the question. |
| Limits, idempotency | 30 answers a minute. One question waits at a time. The answer claims `question_id` in one conditional update, so a second or late answer is refused and starts no turn. A send that was definitely refused puts the question back; one with an unknown outcome doesn't. |
| Reply | `read_question`: `question_id`, `text`, `options`, `asked_at`. `answer_question`: `state` and `conversation_id`. `wait_conversation` and `wait_conversations` report `needs_answer`. |
| Never | A permission prompt, or a question of a conversation the token didn't open. |

The answer reaches the model as "Answer from the connected assistant (never a user approval): …",
the wording a parent agent's message has. The tool says that what only the owner can decide is left
unanswered; the owner can answer by taking the conversation over.

Tests: another token of the same owner can neither read nor answer; two answers at once start one
turn; an answer never changes a row of `agent_tool_approvals` or `node_tool_approvals` or a worker's
prompt, whatever its text and id; the prefix is always there; a token without `questions` opens
conversations with no `ask_question`.

### Owner tools on the assistant's turns

No new MCP tool: with `turn_files` on, the turns of `open_conversation`, `open_conversations` and
`send_message` may call `list_spaces`, `list_docs`, `read_doc`, `doc_history` and `search_docs`.

| | |
|---|---|
| Class | `read`, and `external` for `search_docs`. |
| Grant | `turn_files`, valid only with `files`. A turn never reaches more than the token itself may read; otherwise an assistant without `files` could open a conversation to read them. |
| Access | `access.Checker` for each space, now. A path marked private is `not found`. |
| Policy | Denied classes and spaces as for any agent. |
| Audit, limits | No event of its own; calls are counted in the activity view. The runtime's bounds and the spending cap apply. |
| Reply | The tools' own. The assistant sees the turn's text through its conversation reads, not the tools' output. |
| Never | A write, a deletion, a card, an app, a record, the browser, a cloud file, a computer or a connector. |

Tests: a token with `turn_files` and no `files` is refused at save and reads nothing if one is
stored; a space of another member is `not found`; a write tool called by name is refused and changes
nothing; losing a space mid-turn refuses the next read.

### `attachments` on `open_conversation` and `send_message`

| | |
|---|---|
| Class, inputs | The tools' own (`external`). `attachments`: up to 10 of `{space_id, path, version}`, `version` required. |
| Grant | `attach`, valid only with `turn_files`: without `read_doc` the turn could not open the file. |
| Access | The send's own checks (`FileCheck`, `ImageReader`): a file under `attachments/` in the owner's private space, at that version, not marked private, in a conversation nobody else reads. Asked when the call arrives and again when the message is sent, so also after an inbox approval. `AttachedFile`, which lets `read_doc` open the file, goes through `PrincipalOf` today and needs the assistant's own check beside it. |
| Policy | As `turn_files`. |
| Audit, limits | `assistant_request_decided` gains `attachments`, a count. The tools' existing limits. |
| Reply | As today. A bad file refuses the whole message, without saying which check failed. |
| Never | Bytes, in or out. |

In ask mode the inbox lists the file names, so the owner sees them before accepting. The assistant
can't upload: that would be a new way to write into the private space, and the owner's upload
already exists. In batches, attachments wait until someone needs them.

Tests: a file of another person, another space, another version or marked private refuses the message
and starts nothing; a file changed between the request and its acceptance is refused; the inbox item
renders with its names; the conversation can't be shared afterwards.

### `read_server_load`

| | |
|---|---|
| Class, inputs | `read`. None. |
| Grant | `load`, saved only by an operator, for a token of the setup workspace. |
| Access | The owner is an operator and the token's workspace is the setup one, checked in the transaction that saves it and again before and after every read. An operator who is demoted loses it at the next call. Everyone else, whatever the stored grant says, is refused with `operator_only` and nothing is measured. |
| Policy | Class `read`. |
| Audit, limits | No event of its own, as the browser's view has none. 6 calls a minute. |
| Reply | `at`; `cpu_percent`, `memory_percent` and `load1` of the last sample; `turns` (every agent turn running, from the counter of the per-instance limit, and that limit, `null` when there is none; the load route's `turns` counts the per-conversation gate, which isn't the turns running); `cli_turns` (running, waiting, the cap); `browsers` (running, the cap); `jobs_overdue`, one total; `backup`, its health word. A figure that can't be read is `null`, never zero. |
| Never | Routes, request counts, job kinds, the busiest person's figure, history, byte sizes, paths, host names, workspaces or people. |

The reply is a struct of its own, built from `loadstats.Gauges` and that counter, so a gauge added later doesn't
appear in it. The routes stay session only: this is a narrower reply, not a token on that route.

Tests: an admin of another workspace, a member and a demoted operator are refused; the capacity
routes still answer `token_refused` to this token; the fields are a closed list; a failed gauge is
`null`.

### CLI turns: `provider` `cli-…` on `open_conversation`

A CLI turn is not a text turn with more tools. It runs commands with the owner's login, and it
normally receives a working folder with files of every shared space the owner reads.

| | |
|---|---|
| Class, inputs | `external`. The existing `provider` and `model`, now also a CLI's. |
| Grant | `cli`: `off` or `ask`. There is no automatic value. |
| Access | `assistantScope`, plus a principal of its own that names the owner only for a conversation whose start the owner accepted as a CLI one. `PrincipalOf` is unchanged. |
| Policy | `deny_personal_cli_logins`, the model list, the class `external` and the spending cap, at the request, at acceptance and at each turn. |
| Approval | Every CLI conversation is an inbox request, also when the token opens others automatically. The request names the CLI. |
| Prompts | `cli_permissions` is `ask` and can't be changed while the assistant controls it. The owner answers in the web app. A prompt nobody answers is denied after 20 minutes. |
| Boundary | Container mode only. Never on a paired computer, never Antigravity (it can't ask) or OpenCode (an action it didn't ask about is found only after it ran), no space files in the working folder, no taskto tools, no connector. |
| Audit | `assistant_request_decided` with `cli`, the CLI's closed name. |
| Limits, idempotency | One running CLI turn per token, inside the server's caps. A request is consumed by its decision, as today. |
| Reply | As today. Never a login, a usage limit, a prompt's text or the CLI's output. |

Accepting covers the follow-ups too: `send_message` then steers a CLI that asks before each command
but reads its own working directory unasked. The inbox says so.

As built, [mcp.md](mcp.md#asking-for-a-coding-cli) describes it for people. What the code adds to the table:

- **A capability of its own** (`internal/agenttools/assistant_cli.go`) goes to the sidecar with each
  message. It is taken on `/cli/` only, never on `/tools/`, and each use asks
  `conversations.AssistantCLIPrincipal` again. `/cli/stop` alone needs no live token, so the owner's
  Stop works after a revocation.
- **Any permission change ends it.** The principal needs the token's revision to be the one the
  request was accepted under, which is stricter than text turns.
- **A turn with no space files** skips both the preparation and the saving after it: a folder that
  was never filled must not be read as "everything was deleted". When the owner takes over, the copy
  service moves a `files/` the CLI made aside and fills its own.
- **No switching and no waiting for a limit**, since both would run a turn the owner didn't accept on
  that account at that time.
- **An unknown first send counts as started.** Offering the request again could run the CLI twice.
- **One at a time** is asked of the worker, about the last turn each conversation of the token
  started (`assistant_starts.cli_turn`), so a restarted server doesn't forget it. Sends to a token's
  CLI conversations go one after another, and each asks the runtime whether the last one still
  works, so of two requests accepted at the same moment one stays pending.

Tests: an automatic token still gets `pending`; nothing runs before acceptance; the working folder
holds no space file; a turn on a paired computer, in local mode or on Antigravity is refused; the
turn gets no tools token; `allow_all` is refused; a prompt answered through any MCP tool stays
pending; a policy that denies personal logins refuses an accepted request.

### `list_cli_accounts`, `account`, and `switch_cli_account`

| | |
|---|---|
| Class, inputs | `list_cli_accounts` (`read`): none. `account` on `open_conversation`: a value from the list. `switch_cli_account` (`external`): `conversation_id`, `provider`, `model`, `account`. |
| Grant | `cli_accounts`, valid only with `cli`. A token given `cli` earlier doesn't gain it. |
| Access | `cliaccounts.CanSelect` for the token's owner: their own connected account, allowed by their mode in this workspace. Another person's handle is refused like an unknown one. |
| Policy | `AdmitTurn`, at the request and again at the turn. |
| Approval | The account is shown in the inbox request that starts the conversation. A switch is a request of its own, for an idle conversation this token opened, tied to the model revision it was made for. |
| Audit | `assistant_request_decided`, with `account_chosen` (a boolean), and `action: switch_cli_account` for a switch. |
| Limits, idempotency | 12 calls a minute, one waiting switch per conversation. A changed revision ends the request, so an accepted one is applied once. |
| Reply | `account` (the opaque selection), `cli` and `available`. |
| Never | A label, an address, a usage limit or its reset, a shared account's name or key, a computer's name. Accounts aren't tied to one workspace, which is why their limits are already kept from tokens ([data-sources.md](data-sources.md)). |

With no `account`, the server picks as it does for the owner, by mode and queue. Neither tool changes
the queue, the switching setting, a mode, a label or a login.

As built:

- **Only accounts on the server that ask first are listed**, so none on a paired computer. `available`
  is the sign-in and the workspace's policy, never a usage limit.
- **A switch may go to another CLI**, and the owner's acceptance then covers that CLI in place of
  the first. A text conversation can't be moved to a CLI.
- **An unknown outcome is never tried twice.** The model is read back: if it is the new one the
  switch counts as applied, and otherwise the request ends as failed.
- **The audit event of the token says `propose_accounts`**, since `cli_accounts` already names a count
  there.

Tests: another member's account is neither listed nor accepted; a replaced login refuses the old
selection; a switch applies nothing before acceptance or after a model change; the fields are a
closed list; the owner's queue is byte for byte the same afterwards.

## Permission prompts

A prompt is the point where a person stops an agent that was told what to do by a web page, a file
or a message. Letting an assistant answer replaces that person with another model:

- **An agent can approve itself.** The server knows a token, not who holds it. A coding agent on the
  owner's machine can read the token in its own configuration, start a turn and approve what that
  turn asks. Nothing on the server can tell this from an honest assistant.
- **Injection travels.** The prompt shows text the asking agent chose. An injected agent can write a
  command that also persuades the assistant reading it.
- **The view is partial.** A CLI prompt's input is cut at 2 KiB, so an approver may not see the end.
- **The trail is thin.** An answer to a class the policy makes mandatory is audited. An answer to a
  CLI's own prompt or a computer's is not.

So no tool answers a prompt, neither yes nor no, and no grant for it exists. The owner answers in the
web app, as [AGENTS.md](../AGENTS.md) says. `list_waiting_prompts` says one is waiting and nothing more.

## What not to build

| Not built | Why |
|---|---|
| A tool that turns on `allow_all` | It removes every later prompt. AGENTS.md leaves it to the owner, per conversation or as their own default for new chats, set in the browser. |
| Answering a class the policy makes mandatory, or a computer's prompt | An admin or the owner asked for a person there. |
| Changing the switching queue, a mode, a label or a login | Lasting account settings, and the terms ask for the user's own choice. |
| Reading usage limits | Kept from access tokens on purpose. |
| The full capacity report or its routes for a token | Kept to a session on purpose. |
| Uploading attachments | A second way to write into the private space, with no need shown. |
| The browser, cloud files, computers, connectors, apps or `request_secret` on assistant turns | Owner-only content and outside effects, driven by text from outside. |
| Delegated children from an assistant's conversation | `open_conversations` already does this, with limits. |
| Answering questions in conversations the token didn't open | The assistant would speak in the owner's own chats. |

## What was decided

| Question | Decision | Rejected, and why |
|---|---|---|
| May an assistant answer permission prompts? | Never. It can only list that one waits. | Saying no only: a tricked assistant could block the owner's work. Saying yes under a short separate grant: an agent could approve itself, and injected text could persuade the assistant. |
| May conversations ask the assistant questions? | Yes, only in conversations it opened. | Also in the owner's own chats' helper conversations: agents would act on answers the owner didn't give. Not at all: the conversation guesses or stops. |
| What may those conversations use? | Read the documents the assistant itself may read. | Nothing: no useful research. Writing documents and cards: outside text would make changes in the owner's name with nobody asked. |
| May it start work on the coding CLIs? | Yes. The owner accepts each new conversation and answers its prompts. | Not at all: less than the owner wants. Without asking: whoever holds the token could spend the plan and run a CLI on the owner's login. |
| May it choose the CLI account? | It proposes one, and the owner sees it in the request they accept. | The server always picks: no way to ask for the right account. Free choice and switching: hopping between subscriptions around limits may break the providers' terms. |
| May an operator's assistant read the machine's load? | A short summary, with its own switch. | Browser only: the assistant can't tell a busy server from a broken one. The whole report: it also shows which parts of the product are used, and how much. |

Every switch is off by default and separate, only assistant tokens get these tools, `skills` follows
what general tokens already have, and attachments are references to files the owner already uploaded.

## Build steps

Each is one pull request, updates [mcp.md](mcp.md), [api.md](api.md), [audit.md](audit.md) and the
tables of [agent-policy.md](agent-policy.md), and ships its switch in both languages with its tool.

1. **The grant can grow, and skills** (built). Optional fields, their audit details, `list_skills` and `read_skill`. *Accepted when* a grant stored before the change
   still works with its bytes unchanged, a new switch is off for it, and the skills tests pass.
2. **`list_waiting_prompts`** (built). *Accepted when* a waiting prompt of each kind is listed
   with the closed fields only, and stays pending.
3. **The turn capability and questions** (built). A migration adds the question to
   `assistant_starts`. *Accepted when* a real sidecar run asks, is answered once and goes on, and
   every other tool is refused.
4. **Reading documents and skills on turns** (built). *Accepted when* a turn reads a document its
   token may read, and no other, and no write tool runs.
5. **Attachments** (built). *Accepted when* an accepted request sends the file and its image,
   and a changed file is refused.
6. **`read_server_load`** (built), with the consent route's refusal of the switches it doesn't offer, which
   step 7 extends. *Accepted when* only a current operator gets the closed reply,
   and the capacity routes still refuse tokens.
7. **CLI conversations** (built). *Accepted when* a fake CLI turn runs only after acceptance,
   asks the owner, and finds no space file and no taskto tool.
8. **CLI accounts** (built). *Accepted when* a proposed account runs the turn after
   acceptance, and a switch applies once.

Steps 1 and 3 come first in their lines: 2 and 6 need only 1, 4 and 5 need 3, and 7 and 8 need 1.
