# Your own agents: MCP and access tokens

Claude Code, Codex and any other MCP client can use taskto.ai's knowledge base, boards and
personal apps: search, read and write documents, list, create, move and comment on cards,
and build apps and read their data. They get
the same tools as the conversation agent ([agent-tools.md](agent-tools.md)), and act as
you, with exactly your access, in one workspace.

Scripts can use the [REST API](api.md#access-tokens) with the same token: the knowledge base,
boards, reading apps and their rows, and running their actions (`POST …/apps/{app}/actions`, what
`run_app_action` does).

## 1. Make an access token

A token belongs to you and to one workspace. Make one per agent or machine, so you can
revoke one alone. In the web app, it's **Settings → Access tokens**: name the token,
choose when it expires (or never), and copy it. The page lists your tokens with when each
was created, last used and expires, revokes one after asking, and shows the setups below
for your server, with the new token filled in until you leave the page.

Without the web app, make one with your browser session, for example from the browser's
console on the taskto.ai page (workspace `1` here):

```js
await (await fetch('/api/workspaces/1/tokens', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json' },
  body: JSON.stringify({ name: 'laptop: Claude Code', expires_at: '2027-06-30T00:00:00Z' }),
})).json()
```

The reply's `token` (`ttp_…`) is shown this once: the server keeps only its hash. Keep it
where you keep other secrets, and put it in an environment variable for the agent, not in
a file you commit:

```sh
export TASKTO_TOKEN='ttp_…'
```

`expires_at` is optional, unless the operator has set a cap on token lifetime
([install.md](install.md#access-token-lifetime)): then it is required, no more than that many days ahead, and the
token stops working at the cap from its creation however it was made. `GET /api/workspaces/1/tokens` lists your tokens with when each
was last used, and `DELETE /api/workspaces/1/tokens/{id}` revokes one at once. Leaving the
workspace ends your tokens there. See [api.md](api.md#tokens).

### Cloud file tools

A token can use the read-only cloud file tools (`list_file_sources`, `search_files` and
`read_file`, for Google Drive and Microsoft files) only through **its own owner's** connected
account, wherever the owner's current workspace access allows it: never another member's or an
admin's connection, even when the owner has none and a colleague has one. `list_file_sources`
lists the owner's own connections, and `search_files` or `read_file` with an integration the owner
hasn't connected is refused with `files_not_connected`.

**Settings → Access tokens → Use my cloud files via MCP** is on by default, for new tokens and for
tokens made before the option existed, so nothing an agent did before stops working. Turn it off,
when you make the token or later, for a client that shouldn't see your cloud files: the three
tools then leave `tools/list`, and a call to one is refused with `token_file_tools_off` without
reaching the provider. The change applies from the client's next request. An `audit:read` token and
an assistant's token never have these tools, whatever the switch says. Revocation blocks new
requests. A request already authenticated can finish.

### Conversation reads

**Settings → Access tokens → Read my conversations via MCP** is off by default,
including for tokens created before this option was available. Use a separate token
for each client. Everyone who has a copy of a token uses the same permissions.

Turning it on adds three read-only tools in that workspace.

- `list_conversations` returns your most recently updated unarchived conversations,
  newest first. The optional `limit` is 1–20 and defaults to 10.
  Chats in which the agent looked at mail or a calendar are left out.
- `search_conversations` finds matches in titles and message text, including archived
  conversations. See [search limits](agent-tools.md#the-tools).
- `read_conversation` takes a `conversation_id` from either tool and returns the user
  and assistant text. Pass `next_offset` back as `offset` to continue a long transcript.
  Tool output and attachment bytes are excluded.

If you shared one of your conversations, the token can also read messages from
other participants in it. Conversations someone else shared with you are excluded. The server checks the
permission on each MCP request and again before returning a read. Turn it off to
withdraw just these three tools. Revoke the token to end all access. A client that
caches the tool list may need to refresh it to show changes.

Conversation access does not enable the REST conversation API or grant approval
rights. Routine proposals and edits still require you to activate the routine.
Only you can answer CLI permission requests in the web app.

### The app itself

Every token can ask how taskto.ai works: `app_guide` is the guide to the app (how it is laid out,
how to do something, where a setting is), `list_app_screens` lists the screens you have, and
`show_settings` reads your language and time zone, your [chat defaults](api.md#chat-preferences) in the
workspace with what is in effect now, and the workspace's name, language, public links and upload scan.

**Settings → Access tokens → Open screens and change settings via MCP** is off by default. Turning
it on adds four tools for that token:

- `open_in_app` opens a screen, a document, a board, a card, an app or one of your conversations
  as a **new tab of the desk** in the taskto.ai windows you have open and visible. It never opens
  a browser tab, and your other tabs stay. A short notice in the window says your agent opened it.
  Where the desk has no room for another tab, or on a phone, the notice has a button that opens
  it, and nothing you are looking at is replaced until you press it. With no window open nothing
  happens, and the tool returns the link instead.
- `run_app_command` runs a command of the command palette there: a new conversation, the app
  builder, the templates, or the light, dark or system theme.
- `update_my_settings` changes your language, your time zone and your chat defaults in the workspace (agent,
  model, effort and how agent activity shows), all of what was asked or none of it, and the windows you
  have open take the change at once. It never sets the default permission: a call that tries is refused
  and changes nothing. Only you choose it, in **Settings → Chat defaults**.
- `update_workspace_settings`, for a workspace admin, changes the workspace's name, language,
  public links or upload scan, and nothing else, all of what was asked or none of it. A rename
  names the workspace's current name too and is refused when someone renamed it meanwhile. Each
  change is in the audit log as yours.

Whatever the tab shows is read with your access when you look at it: opening a tab gives the
agent nothing back but the link. Turn the switch off to withdraw the four tools; the change
applies from the client's next request. An `audit:read` token and an assistant's token never
have them.

## 2. Connect your agent

The endpoint is `https://<your server>/mcp`: MCP over Streamable HTTP, authenticated with
`Authorization: Bearer <token>`. Below, `https://taskto.example.com` stands for your server.

### Claude Code

```sh
claude mcp add --transport http --scope user taskto https://taskto.example.com/mcp \
  --header "Authorization: Bearer $TASKTO_TOKEN"
```

This stores the token's value in your Claude Code settings. To keep only a reference to
the variable, put the server in a project's `.mcp.json` instead (Claude Code expands
`${…}` from the environment):

```json
{
  "mcpServers": {
    "taskto": {
      "type": "http",
      "url": "https://taskto.example.com/mcp",
      "headers": { "Authorization": "Bearer ${TASKTO_TOKEN}" }
    }
  }
}
```

### Codex

```sh
codex mcp add taskto --url https://taskto.example.com/mcp --bearer-token-env-var TASKTO_TOKEN
```

or, in `~/.codex/config.toml`:

```toml
[mcp_servers.taskto]
url = "https://taskto.example.com/mcp"
bearer_token_env_var = "TASKTO_TOKEN"
```

Codex reads the token from the variable each time it starts.

### Any other MCP client

- Transport: Streamable HTTP (not the older HTTP+SSE), URL `https://taskto.example.com/mcp`.
- Header: `Authorization: Bearer ttp_…`.
- Many clients take this shape:

  ```json
  {
    "mcpServers": {
      "taskto": {
        "url": "https://taskto.example.com/mcp",
        "headers": { "Authorization": "Bearer ttp_…" }
      }
    }
  }
  ```

The server is stateless: every request is a `POST` of one JSON-RPC message, answered with
JSON (`Content-Type: application/json`, `Accept: application/json, text/event-stream`).
It has no `GET` stream and no session to end (`405`). It offers tools only: no resources,
prompts or sampling.

## What your agent can do

The tools of [agent-tools.md](agent-tools.md#the-tools): `list_spaces`, `list_members` (who a card can be assigned to), `search_docs`, `search_cards` (the cards on boards), `search_records` (the text of an app's records you may read),
`list_docs`, `read_doc` (also plain-text files, the text of Word, Excel, PowerPoint and PDF files, and a document as of an older commit; a PNG, JPEG, GIF or WebP image of up to 5 MiB comes back as an MCP image content next to a text content of its details, [agent-tools.md](agent-tools.md#images-from-tools)), `write_doc`, `move_doc`, `delete_doc`,
`doc_history` and `restore_doc` (a document's history and what brings it back), the board tools of
[boards-agent-tools.md](boards-agent-tools.md), and the app tools: `app_catalog`,
`list_apps`, `list_integrations` (the outside services a space's apps may use, by name, kind and status, and an app's declared slots with the status of their approval: never an account, a key or another space), `show_app`, `list_app_rows` (an app's data) and `query_app_rows` (filtered, sorted pages of it, with totals), `list_app_actions` (what the live release lets
you do to its records, and what your roles allow), `run_app_action` (add, change or delete a record by running one of those
actions), `create_app` and `update_app`, and the template, copy and diagnostic tools:
`list_app_templates`, `install_app_template`, `list_gallery_apps`, `install_gallery_app`, `duplicate_app`, `list_app_effects`, `list_app_releases` and `show_app_roles`, and the record store's: `list_record_collections`, `declare_record_collection`, `list_records`, `get_record`, `create_record`, `update_record` and `delete_record` ([record-store.md](record-store.md#the-agent-tools)); their history entries say `via: agent`, or `cli` for a request with the header `Taskto-Via: cli`, which `taskto records` sends ([record-store.md](record-store.md#the-cli)). `list_skills` and `read_skill` give your own skills, those of the spaces you can read and the workspace's ([skills.md](skills.md#how-the-agent-uses-skills)); they act for the token's user and never give another person's.
`list_computer_folders`, `list_computer_files` and `read_computer_file` read the folders you shared from your own
computers ([paired-computers.md](paired-computers.md#shared-folders)); writing there is not offered to a token.
`run_app_action` runs the app's own action as you, through the code behind the web app's: your roles in the
app, the records you may modify, the collection's rules, the locks of captured values, the record's history and the
action's effects all apply, and it is refused (`403`) where your role doesn't allow it. It changes data, so the
server lists it with `readOnlyHint: false`; whether your MCP client asks you before calling it is up to the client (the protocol doesn't require it, so set your client to confirm tools that change records), separate from the permission prompt of taskto's CLI conversations ([cli-tools.md](cli-tools.md)), which
the server doesn't control here. It takes the `expected_release` that `list_app_actions` returned and runs only if that
is still the live release. `create_app` and
`update_app` save the app's draft. `publish_app` publishes it when you ask, if you may publish the app and its
approvals are in place ([drafts and releases](api.md#drafts-and-releases)). Rolling back is for a person in the web app: no tool does it. Read-only tools say so
(`readOnlyHint`), so a client can call them without asking you each time. Every tool also names its
class (`read`, `write`, `destructive`, `external`, `browser` or `computer`) in `_meta` as `taskto.ai/class`
([agent-policy.md](agent-policy.md)): the workspace's agent policy can deny a class, which leaves its tools out of the
list and refuses a call, or require approval for one, which `/mcp` can't ask for and so refuses. Results and
refusals are the conversation agent's: a refusal is a tool error (`isError`) saying why
(`not found`, read-only, a stale version), for the model to act on, ending with its code when it
has one (`(code: cli_worker_not_ready)`: try again in a moment). Their bounds are the
same too: results of at most 64 KiB, documents read 32 KiB at a time.

A file or folder marked **private** in the web app is hidden from your agent too: the document tools and `search_docs` answer it as not found ([agent-tools.md](agent-tools.md#private-paths)).

Start with `list_spaces`, for the tools that take a `space_id`. A card is assigned to a person by the `id` `list_members` returns.

## Who did what

Changes are yours, marked with the token:

- a document's commit has you as its author and `<token name> (access token)` as its
  committer, which the history shows as `agent`;
- cards, comments and apps are by you, with `"agent": true` and `"via": "<token name>"`.

## Security

- **Your access, nothing more.** Every request checks the token again: it must exist, not
  have expired, and you must still be a member of its workspace. Every space a tool names
  is checked with your access, now. A space you can't read, or of another workspace, is
  `not found`.
- **One workspace.** A token never reaches your other workspaces, whose data and model
  providers belong to other people.
- **Not your account.** A token can't log in, accept invites, manage members, spaces,
  provider accounts or search settings, use the REST conversation API, or make or revoke tokens:
  those routes answer `403` to a request carrying one ([api.md](api.md#access-tokens)). The only
  settings a token changes are the few of [the app itself](#the-app-itself), and only with its
  switch on: never the agent policy, so an agent can't widen what agents may do, and never a
  server setting.
- **Your own cloud files only.** The cloud file tools use the token owner's own connection and
  nobody else's, and the owner can turn them off for the token ([cloud file tools](#cloud-file-tools)).
- **Not the audit scope.** A token made with the `audit:read` scope ([api.md](api.md#post-apiworkspacesworkspacetokens)) is for the audit export alone: `/mcp` refuses it with `403`, and it holds no tool access.
- **Not from web pages.** `/mcp` refuses requests a browser marks as cross-origin, and
  never reads a cookie.
- **Hashed.** The server keeps the token's SHA-256 and never logs it. Anyone with the
  token is you in that workspace until it expires or you revoke it: treat it like a
  password.

## In taskto's own CLI conversations

A conversation that runs on Claude Code, Codex or Grok Build in taskto gets these tools
without an access token: the server gives each turn's CLI an endpoint of its own and a token
for that turn ([cli-tools.md](cli-tools.md)). This page is for agents you run yourself.

## Connect with OAuth

On a server configured with a public HTTPS origin, point a compatible MCP client at
`/mcp`. Sign in to taskto, check the callback host, select a workspace and choose
permissions. [Writing documents, boards and apps](#what-a-connection-may-change) are three
separate choices there, each off until you turn it on. The client supplies its name. Only continue if you recognize the
destination and started this connection. Changing workspaces clears the choices.
Each approval creates a separate restricted token for 30 days. Review or revoke
it under **Settings → Access tokens → Connected assistants**.

Clients need dynamic registration, authorization code with S256 PKCE, and the exact
MCP resource URL on authorization and exchange. Only public clients are supported.
There are no refresh tokens: a token keeps exactly what its approval chose until it ends, and
reconnecting after expiry is a new approval with every choice off again. The only scope is `mcp`;
any other is refused, and nothing else a client puts in its requests changes what you are asked or
what the token holds. A one-minute code is single use
and ends at restart. If the client never exchanges it, the unused token is still
listed and can be revoked. For clients without this flow, use **Connect assistant**
in Access tokens and paste its restricted token into the client.

### From the desktop app

**This computer → Access → Use taskto.ai from your own agents** in the
[desktop app](desktop-app.md#your-own-agents) does this for the Claude Code and Codex installed on that
computer, with no pairing. By hand it is:

```sh
claude mcp add --transport http --scope user taskto https://taskto.example.com/mcp
claude mcp login taskto

codex mcp add taskto --url https://taskto.example.com/mcp   # signs in by itself
codex mcp login taskto                                      # to sign in again
```

What each needs from the server, tried with Claude Code 2.1.358 and Codex 0.180.0:

| | Claude Code | Codex |
|---|---|---|
| Registration | dynamic, public client, callback on `localhost` | dynamic, public client, callback on `127.0.0.1` |
| Code exchange | S256 PKCE, `resource` on both requests | S256 PKCE, `resource` on both requests |
| No refresh token | accepted; sign in again after 30 days | accepted; sign in again after 30 days |
| Needs a terminal | yes, `mcp login` refuses to run without one | no |
| `mcp add` over an existing entry | refused | replaces it without asking |
| `mcp remove` | clears its stored sign-in | keeps it: run `codex mcp logout taskto` first |

Neither ends the approval on the server: revoke it in **Settings → Access tokens**.

## Restricted assistants

Use a separate [assistant grant](api.md#access-tokens) for each destination. The host is
a reminder of where you intend to paste the bearer token. Anyone holding it can use it.
These tokens work only on MCP. General tokens keep their existing REST and MCP access.

An assistant can list spaces. What it may change is [chosen apart](#what-a-connection-may-change). Files enables knowledge base search, listing, history and
reads within your current space permissions. Skills enables `list_skills` and `read_skill` for
the [skills](skills.md) your own agents can use now, up to 60 calls a minute per token; it adds
no skill to the conversations the assistant starts, unless [Turn files](#reading-on-a-turn) is on too. Questions enables answering the
[questions](#questions) of conversations the assistant opened. Waiting enables
[`list_waiting_prompts`](#waiting-prompts), and Load, for the server's operator only,
[`read_server_load`](#the-servers-load). Routines enables listing, proposing,
editing and pausing your routines. Proposals and edits leave routines paused.
Conversation reads cover only conversations you own. Shared reads separately allow
`list_shared_conversations` and `read_shared_conversation` for conversations another
person currently shares with you. These tools return titles or message text. They
cannot search someone else's history or send messages in shared conversations.

### What a connection may change

Three switches, for an approval in the browser and for a token made with **Connect assistant**. Each is
off unless you turn it on, and gives its own tools and no others:

| Switch | What it gives | Tools |
|---|---|---|
| **Write documents** (`write_docs`) | Create, edit, move, delete and restore documents in the spaces you can edit. It reads nothing: to see what is there, or to change a document that exists, the agent also needs Files | `write_doc`, `move_doc`, `delete_doc`, `restore_doc` |
| **Use boards** (`boards`) | Read and search boards and cards, create and change them, comment, and see the names and email addresses of the people a card can be assigned to | `list_boards`, `list_cards`, `show_card`, `search_cards`, `list_members`, `create_board`, `update_board`, `create_card`, `update_card`, `move_card`, `comment_card`, `set_blocked`, `archive_card`, `restore_card` |
| **Use apps** (`apps`) | Read apps and their data, build, change and publish apps, and run their actions. An action does what the app is set up to do, which can include adding a card or a document | `app_catalog`, `list_apps`, `show_app`, `list_app_rows`, `query_app_rows`, `search_records`, `list_app_actions`, `run_app_action`, `create_app`, `update_app`, `publish_app`, `duplicate_app`, `list_app_templates`, `install_app_template`, `list_gallery_apps`, `install_gallery_app`, `list_app_effects`, `list_app_releases`, `show_app_roles`, `list_integrations` |

- **Checked on every call.** A tool belongs to a switch by its `grant` in
  [`tools.json`](../internal/agenttools/tools.json). A tool of a switch that is off is left out of
  `tools/list` and a call to it is refused. A tool with no `grant` is refused to every assistant unless
  another switch of this page names it, so a tool added later is never given by accident. The record
  store, cloud files, computers and [the app itself](#the-app-itself) stay out.
- **Never more than you.** Your access to each space, board and app is checked at the call, and the
  workspace's [agent policy](agent-policy.md) still applies: a denied class isn't listed and is refused, a
  class that needs approval is refused, since `/mcp` can't ask, and a denied space is refused.
- **Only the connection itself.** The conversations an assistant opens never get these tools.
- **Connections made before the switches existed have all three off.**
- **Shown and changed in Settings.** **Settings → Access tokens** says for each connection what it may
  change. Its owner can change it there with **Edit permissions**, in their own browser session, which
  applies from the client's next request. A client can't change it. The approval and each change are on
  the [audit log](audit.md) with the three switches.

### Waiting prompts

`list_waiting_prompts` tells an assistant with the `waiting` switch what waits, so it can tell you
where to go. It answers nothing. It takes an optional `limit` (1 to 20, default 10) and returns
`prompts`, oldest first, each with its `kind`, `asked_at` and these fields:

| `kind` | What waits, and for whom | Also has |
|---|---|---|
| `cli` | a coding CLI's own permission prompt, for you | `conversation_id` |
| `tool` | a taskto tool the workspace makes the agent ask about, for you | `conversation_id`, `class`, `expires_at` |
| `computer` | a taskto tool called from a turn on your computer, for you | `conversation_id`, `expires_at` |
| `request` | what this assistant asked for in your inbox (a conversation, a coding CLI, another account, a routine), for you | `request_id`, `expires_at` |
| `question` | a [question](#questions) of a conversation this assistant opened, for the assistant, only while its token has the Questions grant | `conversation_id` |

It never says what a prompt, a request or a question asks: not its text, tool, account or permission
id, nor the conversation's title. Requests and questions of another assistant are never listed.

For permission prompts, only your own active conversations in the token's workspace are read, and only those nobody else can
open: one you share with someone is left out, even while its prompt waits for you. `incomplete` is
true when there may be more: the limit cut the list, a conversation couldn't be read, a computer that
runs a turn is offline or doesn't answer, or you have more than the 100 most recently updated
conversations the call reads. Up to 12 calls a minute per token.

### The server's load

`read_server_load` gives an assistant of the server's operator a short summary of how busy the server
is, so it can tell a busy server from a broken one. Only an operator can turn the `load` switch on,
only for a token of the workspace the server was set up with, and only in Settings: the consent page
doesn't offer it and refuses it. Every call checks again that the token's owner is an operator;
anyone else gets `operator_only` and nothing is measured. Up to 6 calls a minute per token.

The reply holds `at`; `cpu_percent`, `memory_percent` and `load1`, from the last sample if it is at
most 45 seconds old; `turns`, every agent turn running on the server, the built-in agent's and the
coding agents' together (`running`, and `max`, the operator's
[limit](sizing.md#per-instance-limits), `null` when there is none); `cli_turns`, the coding agents'
turns on the server's own worker (`running`, `waiting`, `max`), which `turns` counts too;
`browsers` (`running`, `max`); `jobs_overdue`, one total of the scheduler's overdue jobs (a lower
bound when over 10,000 are due); and `backup`, the health word of the
[load route](api.md#get-apiworkspacesworkspacecapacityload). A figure that can't be read, or
whose feature is off, is `null`, never zero. The server measures its CPU only while someone reads the
load, and needs two samples for it, so the first read after a quiet time has no `cpu_percent`: call
again after about 15 seconds. The reply never names a route, a job, a person, a workspace, a path or
a host, and the capacity routes themselves still refuse every access token.

### Starting and following a conversation

`open_conversation` takes a required `prompt` (up to 16 KiB) and optional `title`,
`provider` and `model` together (without them, [the default model](api.md#the-default-model) that is not a coding agent, or the ordinary default when there is none), and `effort` (low, medium, high or default). Blocked
clients have no such tool. In ask mode the response holds a `request_id` and state
`pending`. The owner's inbox and subscribed devices get a notification. Review the
prompt and destination in the inbox. Opening it or marking it read grants nothing.
Use `conversation_request` with that ID to check the decision for up to 24 hours.
Changing permissions cancels outstanding requests. Up to 20 may wait per token.

Acceptance or an admin's automatic grant starts the conversation and returns a
`conversation_id` through the request status or the original call respectively.
These text turns have no owner tool capability, and take [attachments](#attaching-files)
only with a grant of their own. A coding CLI is a [request of its own](#asking-for-a-coding-cli). Their model is
offered no tool, except `ask_question` when the token may answer [questions](#questions) and
a few that read when it has [Turn files](#reading-on-a-turn). The assistant cannot answer a permission prompt. To follow work, call
`wait_conversation` with the ID and optional `seconds` (1–20, default 10). This
reports the state of its latest submission. Transcript reads require their own
grant. Change access allows `send_message` with a new `prompt` and
`stop_conversation`. Follow-up tools require a private, active conversation opened
by this same token. A new token with the same name cannot take over.

### Asking for a coding CLI

A token whose **Run my coding agents** setting is **Ask me each time** may call `open_conversation`
with `provider` `cli-claude`, `cli-codex` or `cli-grok` and a `model` of that CLI (`default` works for
each). The setting is off unless the owner turns it on in Settings, and the page that connects an
assistant doesn't offer it.

- **You accept each one.** The answer is always `pending`, also for a token that starts other
  conversations automatically, and nothing runs before you accept in the inbox. The request names
  the CLI. Accepting covers the messages the assistant sends to that conversation later.
- **You answer its permission questions**, in the conversation. The CLI asks before it acts, though
  it reads its own working directory unasked. The assistant can neither answer a question nor see what it
  asks; with the [Waiting](#waiting-prompts) grant it learns only that one waits,
  and "allow everything" is refused (`409 assistant_asks_only`) until you take the conversation over
  by sending a message in it.
- **It runs only on the server's CLI worker in container mode**, on an account signed in there:
  never on a paired computer, in a local mode, or on Antigravity or OpenCode, which can't ask before
  every action.
- **It gets no files of your spaces, no taskto.ai tools, no skills and no connectors**, whatever else the
  token may do. `attachments` are refused for it, on `open_conversation` before you are asked and on
  `send_message`, since it couldn't open them. It starts in
  an empty working directory of the conversation, with the prompt, in which an `@path` is
  [text and opens no file](cli-workers.md#file-mentions). It can't ask the assistant a
  [question](#questions) either, also when the token may answer them.
- **One CLI turn of a token runs at a time.** While one runs, a message to another of its CLI
  conversations is refused with `assistant_cli_busy`, and so is accepting a new request, which then
  stays pending. Asking still works, and a message to the running conversation waits its turn there.
- **The server picks the account** as it does for you, unless the request
  [proposes one](#proposing-an-account), and stays on it: a usage limit ends the turn, with no move to
  another account and no waiting for the limit.
- **It ends** when the token is revoked, expires or has any permission changed, and when the
  conversation is concluded, shared, archived, moved to the trash or taken over. Undoing one of
  these doesn't bring it back: ask again. A message after that is refused, and the CLI can't start. **Stop** still ends a turn that is running.

If the server can't tell whether the first message arrived, `wait_conversation` says `running` while the
conversation works and `unknown` otherwise, and the request is never offered again.

A batch (`open_conversations`) can't ask for a CLI.

### Proposing an account

With **Propose which of my coding agent accounts to use** on, which needs **Run my coding agents**, the
assistant may say which of your accounts a CLI conversation should use. You decide each time: the
inbox shows the account by the label you gave it.

- `list_cli_accounts` lists your own connected accounts on this server that ask before they act. An
  entry has `account`, an opaque value that changes when you sign in again, `cli`, and `available`:
  whether it is signed in and the workspace allows it with some model. It says nothing about usage limits, and never gives a
  label, an address, a key or a computer's name. Accounts on your computers aren't listed.
- `account` on `open_conversation`, with the CLI's `provider`, proposes one for a new conversation. An
  account that isn't yours, was signed in again or isn't there is refused with the same
  `assistant_cli_unavailable`.
- `switch_cli_account` (`conversation_id`, `provider`, `model`, `account`) asks to move an idle CLI
  conversation this token opened, also to another CLI. The inbox shows what it is on now and what it moves to. It is a request of its own, one at a time for each
  conversation, and nothing changes before you accept. It applies once, and only to the model
  the conversation was on when it was asked: after any other change it ends as `failed`. A
  conversation that works is refused with `conversation_busy`, and a text conversation can't be moved
  to a CLI.

Neither tool changes your account queue, the switching setting, a label or a sign-in. The two share
a limit of 12 calls a minute for each token.

### Batches and lifecycle

`open_conversations` takes `conversations`, one to ten items with a unique `key`
and `title` and `prompt`, and optionally `provider` with `model`, `effort`,
`done_when`, `folder` with `space_id`, and `depends_on` (keys of other items).
It needs the same open grant as `open_conversation`. `done_when` is added to the
prompt and returned when you check. `folder` (a clean relative path in your
private space, or a space you can write) is an instruction in the prompt, not a
limit on what the model's tools can do, and two folders that contain one another
are refused. A batch with more than ten items, an unknown or repeated key, a
self-dependency or a cycle is refused whole and nothing is started. The inbox request lists every item with its key, title, a
shortened prompt and its prerequisites. A declined, expired or invalidated request
keeps nothing, a started item keeps no prompt, and one token may hold at most 100
batches.

In ask mode the whole batch is one request in the inbox that the owner accepts or
refuses, and the request ID is polled with `conversation_request`, which then also
lists each item's `key`, `conversation_id` and state. In automatic mode the
reply lists the items at once. An item with prerequisites stays `queued` until
every prerequisite has finished with `done`, and becomes `failed` if one did not.
The server starts queued items only when the assistant calls `wait_conversations`
or `conversation_request`, so poll to move a dependent chain along.

`wait_conversations` takes `conversation_ids` (up to 32 conversations this token
opened) and optional `first` and `seconds` (0–20, default 0). It reports every
conversation's state and waits for all of them, or for any one with `first`. A batch
conversation that has not started yet counts as unfinished. Needs the Change grant
or conversation reads, as `wait_conversation` does.

With the Change grant, `rename_conversation` (`conversation_id`, `title`) and
`conclude_conversation` (`conversation_id`) act on a private conversation this same
token opened. Conclusion needs the latest submission to have finished and closes
the conversation to this assistant: no more messages, stops, renames or waits.
Opening a batch without ask mode, accepting a batch, renaming and concluding are
audited as the assistant's actions. Answering a permission prompt is not available. [mcp-assistant-tools.md](mcp-assistant-tools.md) is
the design for these limits, with what is built. Permission prompts stay with the owner.

While an assistant controls a conversation, the server holds the owner's tools off.
An owner message while the assistant is busy cannot give that work tools. When the
owner takes over an idle conversation by sending a message, continuing or changing
its model, the server restores normal tool access and permanently ends the assistant's
control of that conversation. Independent read permission is unchanged.

### Questions

With the Questions grant, the model of a conversation this token opened can call
`ask_question` (a text and up to 8 options) and end its turn to wait. `wait_conversation` and
`wait_conversations` then report `needs_answer`, and batch items that depend on the
conversation keep waiting. `conversation_request` only says that the conversation started.

- `read_question` takes `conversation_id` and returns `question_id`, `text`, `options` and
  `asked_at`. A conversation waits on one question at a time.
- `answer_question` takes `conversation_id`, that `question_id` and `text`. It needs the Change
  grant too, since an answer starts a turn, and is limited to 30 calls a minute per token. The
  answer reaches the model as a message that starts with "Answer from the connected assistant
  (never a user approval):", and is audited as the assistant's action, with no text.

A question is answered once: of two answers at once, one starts a turn and the other is
refused. If the server knows that the answer started nothing, the question waits again. If it
can't tell, the question is gone, so that no answer is ever sent twice. A message, a stop and a
conclusion withdraw a waiting question. A conversation whose question ended with no answer known
to have arrived is `unanswered` until its next turn, and the batch items that depend on it become
`failed`, as they do when the owner takes that conversation over. Every refusal, a question of another token's
conversation included, reads the same.

Only the token that opened a conversation reads and answers its questions: not another token of
the same owner, and not after the owner took the conversation over, turned a switch it needs off
or revoked the token. The model's turn has a capability of its own, bound to the conversation, the
token and the revision of its grant, which the server refuses for every tool its grant doesn't give. A
change of the grant ends it, and the next turn gets a new one.
**No tool answers a permission prompt**, neither yes nor no, and no grant for it exists: an
answer is a message to the model and changes no approval.

### Reading on a turn

With the Turn files grant, the model of a conversation this token opened can call `list_spaces`,
`list_docs`, `read_doc`, `doc_history` and `search_docs`. With Skills on too, it also gets your
skills' index, `list_skills` and `read_skill`: the skills `list_skills` gives the token itself.

- Turn files needs the Files grant: a turn never reads more than the token itself may, except the files
  [attached](#attaching-files) to its conversation. A save with
  one and not the other is refused, and a stored grant like that reads nothing.
- Each call asks your access to the space at that moment. A space you can't read, one of another
  workspace and one that doesn't exist are all `not found`, and a path marked private reads as one
  that isn't there. If you lose a space during a turn, the next read is refused.
- The workspace's agent policy applies as to any agent: its denied classes and spaces, and
  `search_docs` is `external`.
- Nothing else is reachable: no write, deletion, card, app, record, browser, cloud file, computer
  or connector.

What a turn reads goes to the conversation's model provider. The assistant sees the text the model
writes, through its conversation reads, and not the tools' output.

### Attaching files

With the Attach files grant, `open_conversation` and `send_message` take `attachments`, up to 10 of
`{space_id, path, version}`, for files you already uploaded to [My files](my-files.md), chat uploads included.
The model gets the message with the files' paths, opens them with `read_doc`, and sees a picture
directly when it accepts images.

- Attach files needs the Turn files grant: without `read_doc` the turn could not open a file.
- Each file must be one of My files, at the version named, not marked private.
  This is checked when the call arrives and again when the message is sent, so also after you accept
  a request in the inbox. One bad file refuses the whole message, and the reply doesn't say which
  file or why.
- In ask mode the inbox lists the files before you accept. If one has changed since, accepting is
  refused and nothing starts.
- A turn opens only the files sent to its own conversation, while the grant is on and the file is
  unchanged. While the workspace's agent policy denies the class `read`, no file is sent.
- An assistant can't upload a file, and `list_docs` and `search_docs` don't show My files, so
  you have to give it the path and version. The version of an ordinary file is its Git blob hash,
  which `git hash-object <file>` prints.
- `open_conversations` takes no attachments, and neither does a [coding CLI](#asking-for-a-coding-cli).

### Routine decisions

With the routines grant, use `list_routines`, `propose_routine`, `update_routine`
and `pause_routine`. Proposals and edits always leave the routine paused.
A proposal may name Claude Code or Codex (`runs_on`); only the owner chooses the account and accepts it, in the web app.
The reply's `confirm_in` says where the owner finds the routine: **Conversations → Routines**.
`activate_routine`, `run_routine` and `delete_routine` each take a `routine_id` and
request a one-time owner decision. Blocked mode removes activation and run requests.
Even automatic mode needs approval here because a routine can use its owner's
tools. The inbox shows the prompt and schedule the decision applies to. A change
invalidates the request. Poll `conversation_request` for the decision. A started
manual run has been scheduled, and its result appears under Routines.
An enabled routine belongs to the owner and can keep running after disconnection.
