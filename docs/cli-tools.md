# taskto's tools in CLI conversations

A conversation that runs on Claude Code, Codex or Grok Build ([cli-workers.md](cli-workers.md))
gets the tools the built-in agent has: the knowledge base, the boards, the apps
([agent-tools.md](agent-tools.md)) and the agent browser ([agent-browser.md](agent-browser.md)).
This note is the design.

The design in short:

- the server serves the tools to a turn's CLI over MCP, on the per-turn proxy's listener, not the
  public one;
- the CLI's only credential for them is a token for that one turn, in the pattern of the proxy's
  ([account-switching.md](account-switching.md#the-proxy));
- every call acts for the conversation's owner, in the conversation's workspace, with exactly
  their access, looked up again on every request;
- the worker writes each CLI's MCP settings before every run, as it writes its hooks;
- the permission prompts ([agent-safety.md](agent-safety.md)) cover the tools: the read-only ones
  run without asking, the others ask the owner, unless the owner allowed everything in that
  conversation.

## Choices

### MCP, served by the server

Every CLI speaks MCP over Streamable HTTP, and the server already serves its tools over it to
people's own agents ([mcp.md](mcp.md)), through the same code as the sidecar's
(`agenttools.Service.Call`). A turn gets a second endpoint of the same server, with another way
of finding the caller.

Two other shapes were considered:

- **The access-token endpoint, `/mcp`, with a token made for the turn.** It is on the public
  listener, which the worker's network can't reach, by design
  ([cli-workers.md](cli-workers.md#the-workers-network)). An access token is also the wrong kind of
  credential here: a row in the database that lives until it expires or is revoked, not tied to a
  conversation (archiving the conversation wouldn't stop it), its writes marked as the token's,
  and without the browser tools.
- **A stdio MCP server in the worker** (`taskto` run as the user, started by the CLI). It would
  still have to call the server for every tool, through the same relay, with the same token. It
  adds a process per turn and nothing else.

### The endpoint

- **Where.** `/cli-mcp` on the listener of the proxy for shared accounts (`-cli-proxy-listen`).
  That listener is already where the worker's CLIs reach the server and nothing else is:
  `127.0.0.1` in local mode, and in container mode a Unix socket in the volume the two containers
  share, which the worker relays from `127.0.0.1:8081`. The CLI's URL is the proxy's
  (`-cli-proxy-url`) with `/cli-mcp`. No new port, route out of the worker, or firewall rule.
- **Protocol.** As `/mcp`: stateless, one JSON-RPC message per `POST`, answered with JSON, tools
  only. The same bounds (a reply of at most 64 KiB, arguments of at most 1 MiB).
- **Tools.** The knowledge-base, board and app tools of [agent-tools.md](agent-tools.md), and,
  while the server runs with `-browser`, the browser tools, which `/mcp` leaves out
  (`conversation_only`): a turn is in a conversation, where the hand-over happens.
- **A routine's turn** gets neither the browser tools nor the workspace's connectors, and each call
  checks again that its run is open and still what the owner accepted
  ([api.md](api.md#routines-on-a-coding-agent)).
- **Without a proxy listener** (container mode without `-cli-proxy-listen`), turns get no
  taskto tools, and the server says so in its log at start.

### The token

Minted by the server for each turn it starts on a server-placed worker, whatever account it runs
on. Everything in this section (`ttm1.`, the two hours, the worker's answer, the nonce list a
replay renews) is about that token; a turn on a paired computer has a token of its own, which
[ends with its turn's row or its deadline](#tools-of-a-turn-on-a-persons-computer):

| Claim | |
|---|---|
| user, conversation | whom it acts for |
| identity | the user's account's (`users.cli_identity`): a number a restore gave again is another account, which the token doesn't reach |
| workspace | the conversation's when the turn started: the conversation's number in another workspace is another conversation |
| turn | the worker turn (`c<conversation>-<turn>`, or a switch's `…-s1`) |
| nonce | tells two tokens of one turn apart: a replay gets a new one, and the old one stops |
| expiry | two hours, as the proxy's: the longest turn and a wait for a place |

- It is `ttm1.<sealed claims>.<MAC>`: the claims sealed with the server key (`serverkey.Seal`),
  so the CLI that holds the token can read none of them, the account's identity included, then a
  MAC of the sealed bytes (`serverkey.MAC`) under a purpose of its own, so a proxy token isn't a tools token or the other way round. It is stateless, so a
  server restart in the middle of a turn doesn't break it.
- **It stops with its turn**, two ways:
  - the worker must still be running the turn the token names: the server asks it on every
    request (in local mode it is in the same process; in container mode it is one call on the
    worker's socket). A turn the worker finished, or no longer knows, refuses the token. The
    worker outlives a restart of the server, and a restart of the worker stops every CLI, so
    neither leaves a window;
  - when the server sees the turn's `done` event, or starts the same turn again (a replay), it
    refuses the turn's earlier tokens, by their nonce, as the proxy does. This list is in memory;
    it covers the replay, which the worker's answer can't tell apart.
- **Every request is checked again**: the signature, the expiry, the nonce list, the user's
  identity and the worker's turn (a worker that can't be asked is `503 cli_worker_not_ready`, with
  no tool run, not a bad token); then the conversation must exist, not be archived, still be the claimed user's, and that user must still
  be a member of its workspace (`conversations.PrincipalOf`). The caller is built from what the
  database says now: the conversation's workspace and owner. The token never names a workspace,
  and nothing the CLI sends says whom a call is for.
- **Each tool** then checks every space it names with `access.Checker` for that user, in that
  workspace, as the sidecar's calls do. A space they can't read, or of another workspace, is
  `not found`.
- **What the token is worth.** A command the model runs can read it (spike risk 3), as it can
  read the proxy's token; and in `ask`, a command runs only once the owner allowed it. It lets
  that command call taskto's tools as the conversation's owner, in that conversation, while the
  turn runs, without the prompt a write would get through the CLI: what the owner's agent can do
  anyway, and what that allowed command could do through the CLI's own login. It never reaches
  another user's data, and it stops when the turn ends, the conversation is archived or the owner
  leaves the workspace.
- **Changes are the owner's, made by the agent**, as the sidecar's: a document's commit has the
  owner as author and `taskto.ai agent` as committer; board and app changes are
  `Actor{Agent: true}`.

### The CLIs' settings

The server puts the endpoint's URL, the token and the read-only tools' names in the turn's
spec. The helper, as the user, writes them into the CLI's settings in the account's config
directory before every run, like the permission hook, so a command that changed them doesn't
change the next run. The token goes in the CLI's environment, `TASKTO_TOOLS_TOKEN`, and the
settings name the variable, not its value:

| CLI | Settings |
|---|---|
| Claude Code | `taskto-mcp.json` (`mcpServers.taskto`: `type: http`, the URL, `Authorization: Bearer ${TASKTO_TOOLS_TOKEN}`), passed with `--mcp-config` and `--strict-mcp-config` |
| Codex | `[mcp_servers.taskto]` in `config.toml`: `url`, `bearer_token_env_var = "TASKTO_TOOLS_TOKEN"`, `default_tools_approval_mode = "approve"` |
| Grok Build | `[mcp_servers.taskto]` in `config.toml`: `url`, `headers = { Authorization = "Bearer ${TASKTO_TOOLS_TOKEN}" }` |

- Checked with the pinned Claude Code (2.1.311) and Codex (0.169.0) against a scripted model:
  both expand the variable, list the tools and call them, and both run their permission hook
  before an MCP tool (Claude Code's `PermissionRequest`, Codex's `PreToolUse`), naming it
  `mcp__taskto__<tool>`.
- **Codex's own approval of MCP tools** refuses a tool without `readOnlyHint` when
  `approval_policy` is `never` ("MCP tool call requires approval"). Its hook is our gate, as for
  every other tool, so the server's tools are set to `approve`: the hook still runs first, and a
  denial there blocks the call (checked).
- **`--strict-mcp-config`** is passed on every Claude Code turn, with tools or without: only the
  servers in our file count, never one from the user's settings or a `.mcp.json` a command wrote
  in the working directory. A turn without tools gets no file, and an old one is removed.
- **A sign-in or a check of the login leaves the tools in place.** The settings are one set of
  files per account, and either can run while a turn of the same account starts, so neither
  removes the tools the turn is about to read: Claude Code's file is left alone, and Codex's and
  Grok Build's `config.toml` is kept when it is exactly what the worker writes, with its tools
  section or without. Anything else is replaced, and a turn always writes all of it.
- **A turn a [connected assistant](mcp.md#asking-for-a-coding-cli) started gets no tools, and leaves the owner's in place**, for the
  same reason: the owner's turn on the account may be starting. It keeps the section only when it
  names this server's endpoint, and replaces any other. Claude Code isn't passed the file. Codex and Grok Build
  may see the section, but the turn has no token, so the endpoint refuses them; how the real CLIs
  show that refusal is unverified.
- **Grok Build** reads the settings: with them, the pinned version's (1.0.89) `grok mcp doctor`,
  in a Linux container, expands the header, connects with the token and lists the tools. In a
  turn it names an MCP tool `taskto__<tool>` and may call it through its `use_tool` meta-tool.
  That is from its documentation; the gateway can't sign Grok Build in, so a turn's calls are
  unverified, like its hook ([agent-safety.md](agent-safety.md#open-questions)). If it differs,
  it fails safe: a name the policy doesn't recognise asks the owner (the hook fails closed), and
  a header it doesn't expand is refused by the endpoint.
- **Grok Build also reads a project's `.grok/config.toml`**, without a trust, and its
  `[mcp_servers]` win over the user's. A command the owner allowed could write one in the working
  directory that points `taskto` elsewhere; it would learn nothing that command couldn't read
  already (the token is in its environment), and every call still goes through the hook.

### Permissions

The prompts of [agent-safety.md](agent-safety.md#3-permission-prompts-unless-the-user-turns-them-off)
cover taskto's tools, with no setting of their own:

- **`ask`**: a tool that changes nothing (`read_only` in `tools.json`: `list_spaces`,
  `read_doc`, `list_cards`, `browser_snapshot`, …) runs without asking, as reading the working
  directory does, and so does `browser_help` ([the hand-over](#the-browsers-hand-over)). Every
  other tool (`write_doc`, `create_card`, `browser_open`, …) asks the owner, with the tool and
  its arguments.
- **`allow_all`**: nothing asks, except a tool of a class the workspace's agent policy makes mandatory
  (`approval_classes`): the server asks the owner of those itself, `allow_all` or not, and the hook leaves them to it so the
  owner sees one question ([agent-policy.md](agent-policy.md#cli-turns-and-paired-computers)). The turn's spec carries the
  names of those tools (`server_asks`); the hook never grants by it, because the endpoint refuses a call with no live approval
  whatever the hook said.
- `read_doc` on an image returns it as an MCP `image` content beside a text content of its details
  ([agent-tools.md](agent-tools.md#images-from-tools)); it is how a CLI turn sees a picture the user attached.
- `list_skills` and `read_skill` are read-only, so they run without asking. A skill's text is
  advice in the prompt and changes none of these prompts ([skills.md](skills.md#what-a-skill-is-not)).
- The worker recognises a read-only taskto tool by the names the server put in the spec, in each
  CLI's form: `mcp__taskto__<tool>` (Claude Code, Codex), `taskto__<tool>` (Grok Build), and
  Grok Build's `use_tool` with `tool_name` `taskto__<tool>` and its input inline. Its
  `search_tool`, which only lists the tools, is read-only too. Anything else asks.
- **OpenCode** has no hook: it asks for each call itself, so its turns ask for every one of taskto's tools,
  the read-only ones and `browser_help` too. It names them `taskto_<tool>`, in the `name` of the call, which is the
  tool's own and never the model's text (the `title` can be, such as a command, so the worker doesn't use it; a call
  with no `name` is shown by its kind). The worker gives them on as `taskto__<tool>`, so the parts below know them.
- This holds for both hook events: Claude Code asks about every MCP tool, read-only or not
  (checked), so its `PermissionRequest` for a read-only taskto tool is answered at once.

### The browser's hand-over

The built-in agent's `browser_help` call shows a card in the conversation (Take over, Done, Not
now). A CLI turn is one `cli_turn` call, so the card needs to come from it:

- the sidecar sees the CLI's `browser_help` call in the turn's tool events (each CLI's form, as
  above: `mcp__taskto__browser_help`, Codex's `taskto.browser_help` with its arguments, which
  the worker now passes on, Grok Build's `use_tool`, and OpenCode's as the worker gives it on), and keeps the latest one's reason and
  message in the `cli_turn` result's details, as `help`;
- the web app shows the card from there, as from the built-in agent's call: from what the model
  asked, whatever the call's result;
- Done or Not now sends a message, which starts the next CLI turn, as before.

An app the CLI saves with taskto's `create_app` or `update_app` is shown the same way, so the app
builder's preview fills in after a CLI turn: the worker reads the app's `id` and `space_id` from
the whole of a finished, successful call's answer (the event's `output` is cut, so it can't be read
from there; each CLI's form of the name is accepted, as above) and sends them in the tool event's
`saved`; the sidecar keeps the turn's saved apps, last 20, in the `cli_turn` result's details, as
`apps`, and the web app launches or links the last one. What the CLI's own answer said plays no
part.

What the turn changed through taskto's tools is listed with the answer, the same way a built-in
agent's turn is. The worker reads each finished, successful call of those tools (the same names as
above; a file the CLI edited in its working directory is not one) and puts one change on the tool
event as `changed`: the kind of thing, what happened to it, and its ids, path and title. The call's
input and the answer's body stay out of it. The sidecar checks each change, keeps the last one for
each thing, and puts at most 50 of them on the `cli_turn` result's details as `changes`. The web
app adds those to the turn's change list.

The CLI is told, by the tool's result and the endpoint's instructions, to end its turn after
`browser_help`. It doesn't ask the owner's permission first, unlike the other browser tools
that aren't read-only: it changes nothing but which tab is in front, and asks the user to act,
so a prompt before it would ask them twice. OpenCode is the exception: it asks for every one of
taskto's tools, this one too.

## Skills

A turn is told of the owner's skills by text at the start of its prompt, and reads one with
`read_skill` over this endpoint ([skills.md](skills.md#how-the-agent-uses-skills)). The index is
in the prompt, which reaches the CLI on its standard input like the rest of the prompt, and is
in no argument, environment variable or file: nothing of it is written to the CLI's config
directory, which is the account's and shared by all its conversations.

## Isolation

- **One user's token never reaches another's turn.** It is minted for the user, conversation and
  turn the server resolved; the helper writes it into that user's own config directory (mode
  700, their Unix user's in container mode) and that turn's environment. A second user's turn at
  the same time gets its own.
- **One user's token never reaches another's data.** Whom a call acts for comes from the
  conversation in the token, through the database, never from the request.
- **Local mode** has no OS boundary between users, which is why it is for one user only
  ([cli-workers.md](cli-workers.md#worker-modes)); nothing here changes that.

## Tests

- **Tokens**: a forged, expired or proxy token is refused; a token of a turn that ended, of a turn
  the worker doesn't know (as after a restart, with the server's list empty), or of a replaced
  replay, is refused; a conversation archived, its owner gone from the workspace, or a
  token whose user isn't the owner, is refused.
- **Cross-user**: one user's turn, through its token, reaches nothing of another user's spaces
  or the owner's other workspace; two users' turns get different tokens in their own config
  directories.
- **Settings**: each CLI's files, arguments and environment, with and without tools; a turn
  without tools leaves no file; the worker's API never returns a token.
- **Permissions**: the read-only tools pass in each CLI's form, the others ask, `allow_all`
  allows.
- **End to end**: the whole server with the sidecar and a fake CLI, which reads its MCP settings
  as each real CLI does, asks its hook, and calls a tool through the endpoint: a read, a write the
  owner allows, and a token from the ended turn refused.
- **Real CLIs**: an opt-in test runs the installed Claude Code and Codex against a scripted model
  (no account, no network), and checks that they read the settings, ask their hook, and call a
  tool with the token.

## Tools of a turn on a person's computer

A turn that runs on a paired computer reaches the same tools at `POST /node/mcp` instead of
`/cli-mcp`, with the computer's credential and its own kind of token, and without the tools that make
no sense there. Every call is admitted again when it is dispatched, and a tool that changes something
runs only for a conversation that allows everything or with the owner's one-use Allow of that exact call
([paired-computers.md](paired-computers.md#tools-back-to-the-server), [api.md](api.md#post-nodemcp)).
The CLI there holds a token of the computer's own relay (`127.0.0.1`), which sends the call on with the
server's token, which the CLI never holds.

That server token is a `ttn1.` token, minted once for one execution of the turn, with the turn's row's
nonce and deadline (30 minutes from the first start) in its sealed claims. It is not the `ttm1.` token
above: it is not two hours, the worker is not asked, and a replay does not renew it or swap it into
the relay. It is accepted while the server's row of the execution is open and before the row's
deadline, and it ends with the row (a stop, a `done`, the deadline, or a loss of the person's access)
or with the deadline. A replay of a turn the computer still runs attaches to it and sends no token; a
replay that finds a Linux computer restarted, which the server recognises by a changed boot, marks the
row `lost`, and the next replay starts one new execution with a new row and a new token on the first row's deadline, and the first row's token is not
accepted for it; on macOS, or when no restart is proven, the turn ends instead
([the replacement rule](paired-computers.md#the-cli-turn-on-a-node)). A server restart changes nothing
(the key is persistent and the row is durable). A server-placed worker's tokens are not rotated
periodically either, but minting a newer one for the same turn retires the older nonce there.

## Slices

1. This note.
2. **The worker**: the turn's tools in its spec, each CLI's settings and environment, the
   permission policy for taskto's tools, and the fake CLIs' MCP calls.
3. **The server**: the token, the endpoint on the proxy's listener, starting turns with tools,
   the cross-user and end-to-end tests, and the docs.
4. **The hand-over**: the sidecar's and the web app's card for a CLI's `browser_help`, and
   Codex's MCP arguments in its tool events.

## Open questions

Defaults taken, still open to change:

1. **Read-only tools don't ask**, as reading the working directory doesn't. Reading the
   knowledge base sends what it reads to the CLI's provider, which the conversation's owner chose.
2. **The browser tools follow `read_only` too**: `browser_tabs` and `browser_snapshot` don't ask,
   nor does `browser_help` (above); the others do. The built-in agent asks for none of them.
3. **Changes are marked as the agent's**, not as the CLI's. Naming the CLI in the history
   (`Claude Code (taskto.ai agent)`) can come later.
4. **The token can't be revoked before it expires** after a server restart, as the proxy's
   (this is about the `ttm1.` token of a server-placed worker; a paired computer's turn is read
   against the server's durable row on every call, and a restart doesn't lose it).
   Archiving the conversation or removing the owner from the workspace stops it at once.

## Workspace connectors

An admin can register one delegated action under Settings → Integrations →
Workspace keys. Use a descriptive label and a credential restricted to the
intended action. Give selected users the argument contract separately.
Tool arguments go to the remote server and may be recorded in the chat.
Never include credentials there. Choose a trusted destination. A remote
service receives the credential and can perform actions with its permissions.

The per-turn MCP endpoint adds `team_<entry id>_<label>` to private conversations
of selected members on server-hosted Claude, Codex, Grok and OpenCode. No automatic
read-only exemption applies. The browser-independent tool list is rebuilt on
each request. A CLI may need a new turn to discover changes. External access
tokens, shared chats (including viewers), the base model without a CLI and
paired computers have no connector access.

The server checks the turn, private owner, active membership, entry version
and grant before each outbound request. Revocation stops subsequent requests.
It cannot recall a request already sent. The endpoint, header and remote tool
are sealed into the key binding. The server accepts up to 16 KiB of JSON object
arguments. It initializes a fresh Streamable HTTP session, sends the initialized
notification and calls just the bound tool. The server accepts MCP protocol
2025-03-26 or 2025-06-18, JSON or SSE responses up to 256 KiB, and a 25-second
overall timeout. HTTPS on port 443 is required. Integration egress restrictions
apply with additional exclusions for special and own addresses. Redirects and
environment proxies are disabled.

By default the CLI gets a fixed success or failure message and the server
discards the answer. An admin in a browser can select **Allow answers** on one
connector after reading the warning. This changes its tool name to
`team_answer_<entry id>_<label>`. The answer goes to the agent and into the
chat. The remote service knows the key and may echo it. The server masks
literal, common URL-encoded, hexadecimal and base64 forms before cutting the
text to 16 KiB. No filter catches every representation. The text is untrusted
and could try to trick the agent. It grants no permissions. Only successful
text results can pass. Remote error text and session headers stay private.

Before release the server rechecks the turn, policy, key version, grant and
private chat, and marks the conversation permanently owner-only. It can no
longer be shared, copied or published. A new binding starts with answers off.
If a resolved 1Password value changes, the next use turns answers off and
refuses that call. A timeout can occur after an
action has run. Check its effect before retrying.

### Enabling 1Password

This optional provider requires container CLI workers and the official
1Password CLI v2 in the **server** environment. With local workers, saving
a provider key and using an existing provider key are both disabled.
An operator opts in by installing the verified executable at
`/usr/local/libexec/taskto/op` or mounting it there read-only in the server
container. The executable and every parent directory must be owned by root.
Symlinks and group or world write permissions are refused at each level.
The standard install does not include the executable. No desktop sign-in is needed. Keep
the provider out of the agent and CLI worker containers.

For one lookup the server starts the provider with the fixed `inject` command
and a single validated field reference on standard input. Its private environment
contains its service account token, temporary home and configuration paths and
settings to disable caching and biometric unlock. It inherits no login or other
server environment variables. A private temporary directory is removed on exit.
The server discards provider diagnostics and limits output to 16 KiB, execution
to ten seconds and simultaneous reads to four. No service account token goes
in an argument, transcript, agent environment or MCP header.

The operator must trust the provider executable and isolate the server OS account
from untrusted processes. Like any process using an environment credential,
local processes with sufficient privileges may be able to inspect it. The
provider makes its own 1Password network connections outside the Go HTTP client.
Restrict that traffic at the host or container firewall. The connector action
itself remains under the server's integration egress policy. Use a separate,
read-only account scoped to a dedicated vault for each binding.
