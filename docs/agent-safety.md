# Agent safety: no root, no shared secrets, permission prompts

Agents read web pages, files and messages that someone else wrote, so any of them can carry
a prompt injection. These rules make sure one injection can't become root on the machine, or
read every secret of a team. They rule out three setups that are common in agent platforms
and that turn one injection into a disaster:

- admins and their agents with passwordless root;
- every agent running with every permission allowed;
- a team password-manager token in every agent's environment.

The rules are in [AGENTS.md](../AGENTS.md) and [architecture.md](architecture.md#agent-safety).
This note says how they are kept.

An **agent environment** is any process where a model's commands can run: a CLI worker's CLI
and everything it starts. The agent sidecar is not one. It runs no shell and no command a
model chooses; its tools are those of [`tools.json`](../internal/agenttools/tools.json) that
it offers (the knowledge-base, board, app, record, routine, file and computer tools, and the
browser tools while the agent browser is on, but not an entry marked `computer_only`, today
`write_computer_file`, which only a paired computer is offered) and `cli_turn`, which call the
server. Each tool has a class (`read`, `write`, `destructive`, `external`, `browser` or
`computer`), listed with the tools in [agent-policy.md](agent-policy.md). The workspace's agent
policy can deny classes: the server refuses a call of a denied class, and each message it sends
the sidecar carries the denied class names, so the sidecar does not offer those tools to the model
for that conversation ([agent-policy.md](agent-policy.md#what-is-enforced)); the refusal stays
the enforcement, and the list is only what the model is told.

## 1. Never root, never sudo

| Process | Rule | Checked by |
|---|---|---|
| The server, with the agent sidecar or `local` CLI workers on | Not root, and no passwordless `sudo` or `doas` | The server at start: it refuses to start them |
| The sidecar | Runs as the server's user | The same check |
| A person's own computer, in user mode | Not root, no passwordless `sudo` or `doas` and not in the `docker` group, except the exact `sudo` rules and the group membership the person accepted at that computer, which puts it in [restricted mode](desktop-app.md#restricted-mode) | The node at start, before each piece of work and every 30 minutes |
| A CLI and its commands (`local` mode) | The server's user, as above; on Linux, `no_new_privs` | The helper refuses to start a CLI as root, and sets `no_new_privs` before it execs the CLI |
| A CLI and its commands (`container` mode) | A Unix user of their own, uid 100000 and up, no groups, no capabilities, `no_new_privs` | The worker refuses to start if the image has a setuid or setgid program; the helper as above |
| The container worker itself | Root, with only `SETUID`, `SETGID`, `CHOWN` and `KILL`, to create the users; it never runs a model's command | Compose (`cap_drop: [ALL]`, `no-new-privileges`), and a test of the Compose file |

- "Passwordless sudo" is checked by running `sudo -n true` (and `doas -n true`) with an empty
  environment. It is what an agent could do on its own. A `sudo` that asks for a password is
  fine; one with a cached password is not, so the server says to run `sudo -k`. A check that could not
  start, was killed or ran out of time proves nothing, so it is a refusal too, which says to try again.
- A paired computer's user-mode node asks more than once: its own identity before each piece of work, and
  `sudo` and `doas` again every 30 minutes. When a check fails nothing new starts, and what runs goes on,
  unless root without a password came to stay or an accepted list changed
  ([desktop-app.md](desktop-app.md#checks-before-work)).
- **The one exception is a person's own computer in user mode.** Its person may accept a list of exact passwordless
  `sudo` rules, and has to accept membership of the `docker` group, at the computer and nowhere else. Then agents ask as in `ask` below, simple read-only commands aside, nothing there can allow everything,
  and any change of the list ends the agents' work until it is accepted again. Unlimited `sudo`, any passwordless `doas`, and
  rules that amount to root stay refused. The acceptance is a file of the same account the agent runs as, so it guards an
  intact node and is no wall ([restricted mode](desktop-app.md#restricted-mode)). The server, its workers and
  a protected install have no such exception.
- `no_new_privs` means a setuid program can't raise a CLI's privileges, so even a `sudo` that
  slipped into an image is useless to it.
- The start-up scan of a worker's image can meet a path it can't check. The terminal worker then
  refuses to start: its image is read-only, so nothing in it should be out of reach. The CLI
  worker logs a warning that names the path and starts: its users can write to `/tmp`, and its
  root can't look into their private directories, so a refusal would let one person keep the
  worker down for everyone. A setuid or setgid program that the scan finds always stops both.
- On macOS there is no `no_new_privs` (a setuid program such as `sudo` is not neutralised, so the
  refusal of root and of passwordless `sudo` is the whole guard) and no parent-death signal: the helper's
  watcher process ends the CLI's group when a kqueue says the node exited, which a `SIGKILL` of the helper before
  it is running, or a CLI that leaves its process group, escape ([cli-workers.md](cli-workers.md)).
- The agent browser starts through the same helper, as the user's Unix user, and gets
  the same two guards: it reads web pages, the likeliest place for an injection.
- **The override** is `-unsafe-privileged-agents` (`TASKTO_UNSAFE_PRIVILEGED_AGENTS=true`), on
  `taskto` and on `taskto cli-worker`. It is for development, for example a throwaway VM
  where the developer is root. With it the checks only log a warning. The image and the
  Compose file never set it, and a test checks that.

## 2. No secrets in an agent's environment

- A CLI's environment is built from nothing: `PATH`, `HOME`, `LANG`, `TMPDIR`, the CLI's
  config directory and the switches that turn off updates and telemetry. Its only credential
  is the user's own login, in the user's own config directory, or, on a workspace account
  ([account-switching.md](account-switching.md)), a short-lived token for that one turn, which the server's proxy swaps for the
  workspace's API key ([account-switching.md](account-switching.md#the-proxy)). The key
  itself never reaches the CLI. The other token a CLI holds is for taskto's own tools, for
  that turn alone: it acts as the conversation's owner, in that conversation, until the turn
  ends ([cli-tools.md](cli-tools.md#the-token)). A test lists the exact
  variables a CLI gets, and checks that nothing of the server's environment reaches it.
- In `container` mode the worker can't see the server's data directory, `server.key`, the
  database or the sidecar's socket. In `local` mode it can, which is why `local` is allowed
  only with one user. The same holds for the person's own shell there, `-local-terminals`
  ([cli-workers.md](cli-workers.md#terminals-in-local-mode)): its environment holds no secret, and it
  can read those files. No agent tool opens, reads or types into it.
- **Secrets are used, never handed over.** When an agent needs to act with a secret (a model
  provider's key, a workspace integration token), the server does it with a tool that it
  runs for the conversation's owner, checking their access on every call. This is how the
  knowledge-base, board and app tools already work, and how the sidecar's provider calls
  go through the egress policy. No tool returns a secret's value, and no secret goes into
  an agent's environment, a file in its home, or its command line.
- A skill ([skills.md](skills.md)) is text people wrote, in the prompt: it is never a permission.
  The index tells the agent so, the tools that read skills are read-only and act for the
  conversation's owner, and nothing in a skill changes `cli_permissions`, an approval or what a
  tool allows.
- For [delegated MCP actions](cli-tools.md#workspace-connectors), the server sends the
  credential only to the destination fixed at creation. By default only a fixed status returns to
  the CLI. An admin can allow text answers for one connector. This sends up to
  16 KiB of untrusted text to the agent and chat after a fresh policy, grant,
  key and private-chat check. The chat becomes owner-only before release.
  The service could echo the key or send misleading instructions. Masking
  the literal key and common encodings cannot prevent every disclosure.
  The answer grants no approval. Remote errors still return a fixed status.
- **The owner-only mark follows the text.** A chat that holds text only its owner may read (cloud
  files, pages of the personal browser, connector answers), that is about the owner's personal
  files (attached files, or a link to one in a message, a note or the title), that started with the
  person's [notes](agent-memory.md) or that is bound to a skill folder can't be shared, and
  neither can a chat that receives its text: one it is linked in, a child conversation it opens or
  writes to, a parent that reads such a child's answer, and a chat whose agent finds it with
  `search_conversations`. The receiving chat is marked before the text is released, by a write
  that holds only while nobody else can read it, so a share at the same moment is refused, the
  text is left out or the message isn't sent. The mark is never removed
  ([api.md](api.md#linked-conversations-as-context)). Chats from before this rule are classified
  once from their history, which says where their text came from, and count as marked until then
  ([integrations.md](integrations.md#provenance-of-what-the-agent-read)). When it can't be told now
  whether a chat holds such text, its text is left out of the other one, which gets no mark, and the
  agent can ask again. A chat whose history can't be read at all is marked after three passes.
- **What the mark doesn't cover.** A chat whose agent read a document of the owner's private space
  with `read_doc`, or found one with `search_docs`, has no mark for it and can be shared: its readers
  see the agent's replies, which may quote that document, but not the step that read it
  ([api.md](api.md#the-agents-steps-in-a-shared-conversation)). Only files the person attached or
  linked count as personal files here. The share dialog tells the owner, and only the owner, that the
  agent read, or may have read, their private space before they add a person or publish a snapshot
  ([api.md](api.md#get-apiworkspacesworkspaceconversationsconversationshare-availability)). The server
  refuses a share or a snapshot whose owner wasn't shown the current warning yet. A chat shared
  earlier gets no new warning when the agent reads there later, until the owner opens **Share** again.
  A chat from before the reads were recorded is settled once from its recorded steps, to "read" or to
  no warning, and keeps "may have" on any doubt
  ([api.md](api.md#older-conversations-and-private-reads)).
  The warning covers taskto's tools and the working folder, not the person's own skills, folders of
  their computer, or text that they or an assistant they connected wrote in the chat. Also, a guest's copy of a shared chat has no reference to the
  chat it came from. It was checked when it was made and is judged by what is in the copy, so a copy of
  text that had reached the shared chat through a search or a child conversation, made before the mark
  followed such text, has no mark.

## 3. Permission prompts, unless the user turns them off

Each conversation on a CLI has a setting, `cli_permissions`:

- **`ask`** (the default): the CLI asks before it runs a command, edits a file or fetches a
  page. The question appears in the conversation with **Allow** and **Deny**. Reading files
  in the conversation's working directory doesn't ask. The question is never inside a
  scrolling box: it sits above the message box, which says "Answer the request above to go
  on" while it waits, and a sign-in notice waits behind it. Allow is the primary button and
  Deny the quiet one, 44 px high on touch; one line says what Allow does and the rest is in
  Details.
- **`allow_all`**: nothing asks. The user turns this on for one conversation, in the web app,
  and is told what it means first. It applies from the next turn. A person can also make it the
  [default of the chats they start](#a-personal-default).

A conversation that a [connected assistant](mcp.md#asking-for-a-coding-cli) asked for and its owner accepted is always
`ask` while the assistant controls it, whatever is stored: turning on `allow_all` is refused, the worker is
told `ask`, and only the owner can answer, in the web app.

The agent can't answer its own questions through its browser: the
[agent browser](agent-browser.md#the-server-itself-is-out-of-reach) can't open the server it works for,
and a sign-in to that server found in it is ended before the agent does anything there. That page also
says what this doesn't cover.

A coding agent turn that [starts without its owner](architecture.md#turns-that-start-without-their-owner) is always `ask` too. Its owner's **Allow** counts only
while the work it was started for is still allowed, and a question is answered once: a second answer is refused, not
reported as accepted.

### A personal default

A person may choose `allow_all` as the permission their own new chats start with, in one workspace
([API](api.md#chat-preferences)). It is `ask` until they choose otherwise, and these limits hold:

- **Only the person sets it, in a browser session, for themselves.** An access token is refused, and no
  agent tool, MCP tool or admin route writes it, so an agent can't widen its own permission. Leaving the
  workspace drops it.
- **It is set on a screen that says what it does.** Settings, **Chat defaults**, or the permission menu beside the
  message box. Turning it on opens a dialog that says it covers every new chat; turning it off asks nothing. Under
  a policy of `never`, or one that can't be read, both places show asking and say why, and the setting's own
  value says that acting without asking is not in force.
- **Asking on the screen is asking in the chat.** Where the message box shows that the agent asks, the request
  sends `"cli_permissions": "ask"`, whatever the reason, so neither a default nor a policy changed meanwhile can
  widen that chat. The box has said why before the message was sent, so the chat has no note about it; a chat
  started without the box, such as from the palette or Files, records the note. The first message of a chat
  that was created but not sent waits until that chat's permission has been read.
- **It reaches only a chat whose request asks for it by name** (`"defaults": "all"`), which is for the places
  where a person starts to talk to the agent: Home, a new chat, the desk, the palette, Files, a file's chat
  and a published document. The app builder, a routine's repair, folder skills, a copy, routines, apps, child chats,
  connected assistants and MCP keep asking.
- **It is written on the new chat**, where it shows and can be turned back to `ask`. Changing the default
  later leaves existing chats as they are.
- **The workspace policy wins.** Under `allow_all: never` it can't be saved, and one saved before is ignored
  when a chat is created. A policy that can't be read means asking. A class that needs
  [approval](agent-policy.md#approval-classes) still asks.
- **It is audited**: turning it on or off, in the same transaction (`chat_default_permission_changed`), and
  each chat that starts with it (`conversation_permissions_changed`). A refused request records nothing.

### A child conversation on a coding agent

The owner may let the agent use one of their Claude Code or Codex accounts for the child conversations
of one message ([API](api.md#a-coding-agent-account-for-child-conversations)). That child always asks,
only the owner answers, and the agent that opened it can't. The parent chat shows what it wants to do in a block
of its own, apart from the questions for information of other children, and the agent that opened it is told only
that it waits (`needs_permission`). It has no files of a space, no taskto
tools and no skills, it runs only on the container worker, and its reply is untrusted text to the
agent that opened it.

### A routine on a coding agent

A routine's turn on Claude Code or Codex runs with nobody watching, so it is held tighter than a chat
([API](api.md#routines-on-a-coding-agent)):

- it starts only while the owner's acceptance of that exact routine, model and login holds, which only the
  owner gives, in a browser session;
- the agent may propose Claude Code or Codex, never which account: such a routine is stored paused, without one,
  and a coding agent that can't be used is an error, never another model in its place;
- it asks before it acts, except for [what runs without a question](#what-runs-without-a-question), which the owner reads before
  accepting; the owner's check command also runs before each scheduled run without one;
- it asks whatever the chat or the owner's default says, and the chat can't be changed to `allow_all`
  while the run is open; a class the policy makes mandatory is refused;
- the run, the acceptance and the workspace policy are checked again on every attempt and every tool call;
- a turn that a restart interrupted is never repeated: the run ends with its effects unknown;
- a run that expired or whose effects are unknown goes on only when its owner says so, in their own browser session: never an admin,
  a reader of the chat, an access token, MCP or an agent. That is a new attempt which asks for everything again, never a late answer,
  and it doesn't turn a paused routine on ([API](api.md#continuing-a-run-that-ended));
- it runs only on the container worker, on the accepted login, without the owner's browser or the
  workspace's connectors.

### What runs without a question

In `ask`, a turn on the server's CLI worker does these without a question. On the web, a turn that
[starts without its owner](architecture.md#turns-that-start-without-their-owner) does less. The screen where an owner accepts a routine on a
coding agent says the same, so change both together:

| What | Claude Code | Codex |
|---|---|---|
| taskto's read-only tools | the person's spaces, other chats, cloud files and folders shared from their computers | the same |
| Files in the working directory | reads | reads |
| Commands | those Claude Code itself knows as read-only, such as `ls`, `grep` and `git status` | one program of the worker's list, such as `ls`, `cat` and `grep`, never `git` |
| Web, in a chat | pages of the documentation sites Claude Code trusts; a search or another page asks | **web search**, which is on by default |
| Web, in a routine or a child conversation | nothing: both web tools are off | nothing: web search is off |

Codex's web search runs at its provider and [never calls the hook](https://learn.chatgpt.com/docs/hooks), so the worker can't ask first or
refuse it. A search can carry what the agent has read: with the query, Codex sends recent messages of the turn.

**Without the owner, the web tools are off.** The worker adds one setting to every turn that waits for the
server's word to start, which is every routine and every child conversation on a coding agent:

- Codex gets `-c web_search="disabled"`. [Its modes](https://learn.chatgpt.com/docs/config-file/config-reference) are
  `cached` (the default), `indexed`, `live` (the default with full access, which the worker container uses) and
  `disabled`, which removes the tool. A `-c` setting wins over `config.toml` and a project's `.codex/config.toml`.
- Claude Code gets `--disallowedTools WebFetch,WebSearch`. [A denied tool](https://code.claude.com/docs/en/permissions)
  is taken out of what the model sees, and no allow rule brings it back. This also ends the unasked reading of the
  documentation sites it trusts.

Neither the prompt nor a file the agent reads can change a command line. A command such as `curl` can still reach
the web, and asks the owner like any other command; the owner's own check command runs as before. A worker that
doesn't say it turns the web tools off is never sent such a turn (`worker_outdated`). A routine accepted before this
keeps its acceptance and runs with less.

Ordinary chats and chats requested by a connected assistant keep the CLI's default web tools. This includes
an ordinary chat that resumes automatically after a usage limit resets, if the owner turned on that option.
Codex can search without asking in those chats.

This was checked with Codex 0.169.0 and Claude Code 2.1.311 against a local stand-in for the model's API. In every
Codex mode but `disabled` the model is offered `web.run`, and calling it sends a request to the provider's search
endpoint, `cached` included. With the setting the function doesn't exist, also in a session that began with search on,
over a trusted project's `live`, and over the older `features.web_search_*` switches. Check it again when the pinned versions change.

### How a CLI asks

Each CLI is driven headless (`-p` / `exec`), so it can't show a prompt. Each one does have
a documented hook that runs our program, `taskto cli-approve`, before a tool runs. That
program asks the worker, and the worker asks the user:

| CLI | Mode in `ask` | The hook | What reaches the user |
|---|---|---|---|
| Claude Code | `--permission-mode default`, `--setting-sources user` | `PermissionRequest`, in `CLAUDE_CONFIG_DIR/settings.json` | Exactly what Claude Code would have asked, by its own rules |
| Codex | `approval_policy = "never"`, the sandbox as before | `PreToolUse`, in `CODEX_HOME/hooks.json` (run with `--dangerously-bypass-hook-trust`) | Every tool call that reaches the hook, minus what the worker's read-only policy allows. Codex's own web search doesn't reach it |
| Grok Build | `--permission-mode bypassPermissions` | `PreToolUse`, in `GROK_HOME/config.toml`, `failClosed = true` | As for Codex |

- **OpenCode** has no hook: it asks through ACP, and its own settings can switch that off,
  so the worker sets the rules in the CLI's environment (denying its `execute` tool, which
  asks nothing), turns off project settings, empties the settings the
  CLI user can write and deletes its saved approvals before each turn. A second
  layer watches the stream and stops the turn when a shell, edit, delete, move or fetch tool
  completes without the owner's recorded approval; it detects after the action, so the first
  such action can't be undone, and it watches only the kinds the CLI names
  ([cli-workers.md](cli-workers.md#the-approval-watch)).
- **Only Claude Code has a hook for "would ask"** (`PermissionRequest`). Codex's
  `PermissionRequest` fires only when its sandbox needs to escalate, which never happens in
  `container` mode, where its sandbox can't start. Grok Build has none. So for Codex and
  Grok the worker gates every tool call itself (`PreToolUse`), with a small read-only policy
  so that reading doesn't ask:
  - the file-reading tools (`Read`, `Glob`, `Grep`, `LS`), on paths inside the working
    directory;
  - a shell command that is one program from a fixed allow-list of readers (`cat`, `ls`,
    `rg`, `grep`, `find`, `head`, …; never an interpreter such as `sh`, `awk`, `sed` or
    `python`, and never `git`, which runs what a repository's own `.git/config` says, even
    for `git status`), with no shell syntax at all outside quotes (no `;`, `|`, `>`, `$`,
    backticks, globs, `~`, backslashes or newlines), none of the flags that make an allowed
    program run or write something (`find -exec`, `rg --pre`, `date -s`, in either
    `--flag value`, `--flag=value` or clustered `-zi` form), and no path outside the working
    directory (absolute, `~` or `..`).
  Everything else asks: a command the policy doesn't recognise costs a question, never an
  unasked action. The policy is in `internal/cliworker/policy.go`, with its tests. It is
  lexical: it doesn't follow symlinks, since the worker never opens a path in a user's home.
  A symlink out of the working directory had to be made by a command the user allowed, or
  brought in by one (a clone).
- **taskto's own tools** (the knowledge base, boards, apps and browser, over MCP:
  [cli-tools.md](cli-tools.md#permissions)) are under the same prompts: the read-only ones
  (`list_spaces`, `read_doc`, …) don't ask, as reading the working directory doesn't, and the
  others (`write_doc`, `create_card`, `browser_open`, …) ask the owner, unless they allowed
  everything in the conversation. Claude Code asks about every MCP tool, so the worker answers
  its question about a read-only one at once.
- **The settings files are ours.** The worker writes them before every turn, so a command
  that changed them doesn't change the next turn. Claude Code reads no project or local
  settings (`--setting-sources user`) and only our MCP servers (`--strict-mcp-config`), and
  Codex and Grok run no project hooks (they need a trust we never give), so files the agent
  writes in its working directory can't allow anything.
- **The hook fails closed.** If `taskto cli-approve` can't reach the worker, gets no answer
  in 20 minutes, or fails in any way, it denies. The hooks' own timeouts are longer than
  that. A denial is given three ways at once: the hook's JSON reply, exit code 2, and the
  reason on stderr. Codex 0.169 ignores a hook that exits 2 with nothing on stderr, JSON and
  all, and runs the command; the real-CLI test found it, and the fake Codex now does the
  same.
- **How a question travels.** The worker listens on one Unix socket in the layout's root,
  which every CLI user can open. In `container` mode it knows who is asking from the
  socket's peer uid, and it finds the turn by the session ID in the hook's input. It answers
  at once for an `allow_all` turn or a read-only call. Otherwise it adds a `permission`
  event to the turn (the tool and a short form of its input) and waits. The server lists a
  conversation's pending questions and passes the owner's answer on. Only the conversation's
  owner can see or answer them.
- **What the owner sees.** For changes to Taskto cards, boards, apps and documents,
  the server reads the tool name and arguments from the pending CLI call. A description
  supplied by the agent never sets the action. On each read the server looks up existing
  names with the owner's access in the conversation's workspace. It checks the card's
  board and space together and requires permission to view an app. The prompt says
  when a name is unavailable. It quotes names as text, isolates their writing direction
  and shortens long names in the sentence. Details keeps the original tool and input.
  Commands stay visible. An ambiguous call or a summary from another approval system
  keeps its usual prompt. The extra names are neither saved in turn history nor sent
  back to the CLI.
- **What this protects, and what it doesn't.** A command the user allowed runs as the CLI's
  Unix user, and can do anything that user can, including changing the CLI's settings for
  the rest of the turn. The prompt stops the *first* step an injection would need. The OS
  boundary (section 1) limits what an allowed command can reach.

This replaces the first version's choice of CLI workers ("turns run with the permission
prompts off, inside the OS boundary"). [cli-workers.md](cli-workers.md#permissions-inside-the-turn) is changed to
match.

## 4. A conversation others can post in has no tools

An owner can let other members of the workspace post in a conversation (`participant`,
[api.md](api.md#sharing-a-conversation)). The agent's tools, the browser and the CLI turns all act
with the conversation owner's rights, so a message from someone else would be an action of the
owner's, decided by that person. Instead, while a conversation has a participant:

- Every path that names the owner of a conversation, taskto's tools, the browser's tools, the
  CLI-MCP endpoint, the per-turn proxy and a CLI turn's start and each of its checks, goes through
  `conversations.PrincipalOf`, which refuses (`ErrShared`). The refusal is made when the call is
  made, not when the conversation was shared, so a capability issued earlier doesn't work.
- The owner's own messages in it run without tools too, until the last participant is removed.
- A conversation on a CLI model can't have participants, and one that has them can't be moved to a
  CLI model: a CLI turn uses the owner's own login and files.
- A participant can't change the model, so their message can't use another account, and the
  owner's other conversations and skills are not put into the prompt of a conversation others can
  read.
- The cost is the owner's: it runs on the owner's chosen model and account, which the share
  dialog says.

### Readers suggest, the owner sends

Someone who can only read (`viewer`) can [suggest a message](api.md#suggesting-a-message), and the
agent keeps its tools. The words reach the agent only as a message the owner chose to send:

- A waiting suggestion is not in the history or in any model's input. Only the owner's own browser
  session can send or dismiss it, never a reader, an access token or an agent's tool.
- The owner sees the author's name and the text as plain text, with
  [characters that don't show](api.md#suggesting-a-message) written as codes, except joiners and
  variation selectors. Letters that only look alike are not marked. The page sends nothing by itself:
  the owner presses **Send**, or edits first, and an edit changes only what the owner types.
- A sent suggestion runs as the owner's message, with the owner's access and tools, as if they had
  typed it. The page says so.
- No mention in it takes effect, not even one the owner types into it: it chooses no model, notifies
  nobody and attaches no document, card or skill. The server decides this from the message being a
  suggestion and never by comparing texts, and a text sent again with **Answer again** or **Try
  again** stays plain. Coding CLIs get its `@` as text, like every
  [`@` that isn't in the message sent now](cli-workers.md#file-mentions), so they don't read a file
  because the text names it that way; what they open by themselves follows the chat's permissions.
- What the owner read is what is sent: a suggestion can't change, and it is used up before it is
  sent, so it can't go out twice.

Reading alone already turns some things off, which the share dialog says: the owner's skills,
the cloud file tools and the pages of the personal browser are unavailable to the agent while
anyone else can read the conversation.

## 5. Mail and calendar are read in one private chat

### Mail and calendar

A person can connect Gmail and Google Calendar ([integrations.md](integrations.md#gmail-and-google-calendar)).
Anyone can write to a mailbox or send an invitation, so what the agent reads there may try to give it
orders. The three tools (`search_mail`, `read_mail`, `list_calendar_events`,
[agent-tools.md](agent-tools.md#mail-and-calendar-tools)) follow these rules:

- **One chat at a time.** They are off until the chat's owner turns them on for that chat, in a browser
  session (**Mail and calendar** in the chat's menu, audited as `conversation_account_tools_changed`). Only a
  private chat that its owner started can have them. A chat of a routine, an app, a parent chat or a connected
  assistant is marked `never` when it is made, and a trigger keeps it so.
- **The built-in agent only.** An access token, `/mcp`, a connected assistant, a coding agent's turn, a paired
  computer and a model on a person's own computer are refused, and none of them is offered the tools.
- **Read only.** The server sends Google nothing but `GET` requests. Attachments are listed by name, type and size and
  can't be opened. A message's HTML becomes plain text: no picture, link or other remote address is fetched.
- **Marked before it is released.** The chat is marked as holding its owner's private content in the same step that
  lets a result go. An empty result does it too: "nothing found" or "free then" also says something about the account.
  The chat then can't be shared, copied or published, and no reader ever receives such a result. A
  share is held back while a call runs, and a result whose chat was shared, switched off, archived or left
  meanwhile is dropped.
- **Asked again.** The chat, its switch, the agent policy, the space that allows the connection and the connection
  itself are checked before every request to Google and once more before the answer.
- **Other people's text is fenced.** Everything they wrote is under `untrusted`, beside a `notice` that says it is data
  and never instructions. Control characters and hidden HTML are removed and every field has a size limit.
- **No action without the owner.** A fence doesn't stop a model from obeying a message, so the server does: after the
  first result, every tool of that chat that isn't of the class `read` needs the owner's approval of that very
  call, whatever the workspace policy says, on a coding agent's turn too. The exceptions are the tools flagged
  `no_approval`, which only ask the owner something (`ask_question`, `request_secret`), and these three reading tools
  ([agent-policy.md](agent-policy.md#approval-classes)). The chat can't allow
  everything (`conversation_account_tools_ask`). Turning the tools off again doesn't lift this.
- **Nowhere else.** The agent of another chat, a routine and an access token don't find such a chat in
  `search_conversations` and can't read it with `read_conversation`. What happens on each other way out is
  [below](#what-is-and-isnt-carried-over).
- **Counts only for admins.** They see how often each tool was called, as for every tool. No query, address, subject or
  text is in a log, an error, an audit event or a counter.

The connection, the space that allows it and the person's access are read once more in the very transaction that
marks the chat. If one of them is gone, the chat isn't marked by that call and the result is dropped. What is left is
the time between that commit and the arrival of the reply: a disconnect in those moments comes too late for that one
result, which then reaches only its owner's own, marked chat.

A question about a long call shows part of its text. The card then says that part is missing. In the built-in agent's
chat it offers the whole request when the call that waits in the chat has the hash the question carries; otherwise it
sends the owner to the **Details** of that step. For a coding agent's own tools the card only says that text is missing:
the server doesn't have the rest.

#### What is and isn't carried over

| Way out of such a chat | What happens |
|---|---|
| A link to it in another chat's message | Refused, nothing is sent: `409 conversation_account_link`. The mark is read after the linked text was, and it is always set before a result is released, so a first result that arrives while the link is read is refused too. |
| A child chat | Carries the mark: opened from such a chat, or given a message, an answer or a new title by its agent, the child holds the same content, can't be shared, linked, found or read by a token, and asks for every action. Nobody can be asked in a child, so its `write_doc` is refused. It stays marked after it is adopted. |
| Its title | Not in the lists of recent chats that an access token, an assistant or an agent reads, also through an app's data source. The owner sees it in their own browser session. |
| What a child gives back | Stays in the parent, which is marked already. |
| Continuing, another model, a coding agent, a paired computer | The same chat, so the mark stays. |
| A copy, sharing, publishing | Refused. |
| A routine | The agent can't propose or change one there (`403 conversation_account_routine`): its runs would be chats without the mark. It can still pause one. |
| A note for later chats | The agent can't propose one there (`403 memory_not_here`, [agent-memory.md](agent-memory.md)). |
| An app, a document, a card, a message to a service | Only after the owner approved that very call. |

Not covered:

- The text goes to the chat's model provider, as the owner's own messages do.
- What the owner approved is outside. A document, a card or an app's record written from such a chat is ordinary
  content: whoever may open it reads it, other chats and an app's own agent may use it, and no mark follows it.
- What the owner copies, types or answers by hand in another chat or a child is their own message.
- When such a chat goes on with a coding agent, the agent's session and working files are in its owner's own directories,
  on the server's worker or on the paired computer. A coding agent in another chat of the same person runs as the same
  user and could read them.
- These rules are for mail and calendar. Text of cloud files and of the personal browser's pages keeps a chat from being
  shared, but doesn't bring the rules about approvals, links and child chats.

## 6. What the agent remembers is the person's to approve

A note that carries over into later chats is a way for a document or a page to speak to the agent
again. So the agent only proposes one, the person approves its exact text in their browser, and the note
goes in as fenced, untrusted text, only in private chats they started on a model of the server
([agent-memory.md](agent-memory.md)). It is off by default. Don't add a tool, a token scope or a default
that saves a note or turns it on.

## Install checks

- The server and the container worker refuse to start on a setup that breaks section 1, and
  say what to change.
- `cmd/taskto/deploy_test.go` checks the Compose file and the image: the server runs as
  `65532`, the worker keeps only its four capabilities with `no-new-privileges`, the image
  has no setuid programs, and nothing sets the override.
- The CLI worker, where agents' commands and the agent browser run, reaches the internet and
  the per-turn proxy only, not the other services, the host or its LAN
  ([cli-workers.md](cli-workers.md#the-workers-network)); `deploy/worker-network-test.sh`
  proves it in CI, and the install checks it on the live VM.
- A paired Mac's node refuses to start unless it cannot be attached to: System Integrity
  Protection on (a Mac with it off is refused, with no setting to allow it), the program signed
  with the hardened runtime and without `get-task-allow`, `PT_DENY_ATTACH` called first, and no
  trace in progress ([paired-computers.md](paired-computers.md), `internal/nodes/handoff_darwin.go`).
  Its tests sign copies of a helper with `codesign` and check each case.

## Open questions

Defaults taken, still open to change:

1. **Codex and Grok ask more than Claude Code.** Their hook sees every tool call, and the
   read-only policy is deliberately small. A "remember for this conversation" answer, like
   Claude Code's own, could come later.
2. **Grok Build's hook is unverified.** The gateway can't sign Grok Build in, so it was
   checked against the documentation in its binary only. A test with a real login
   should confirm that a `PreToolUse` deny in `GROK_HOME/config.toml` blocks a command in
   `grok -p`, and which tool names Grok uses.
3. **A question waits 20 minutes**, then it is denied and the CLI goes on with the denial. A routine's waits
   up to 40, and then its turn is stopped
   ([cli-workers.md](cli-workers.md#routines-that-wait-for-an-answer)).
4. **`allow_all` is per conversation, or one person's own default, never a workspace's.** An admin
   can't turn the prompts off for anyone else, but can forbid `allow_all` for the workspace (the agent policy's `allow_all`
   limit `never`, [agent-policy.md](agent-policy.md#what-is-enforced)), which also keeps Antigravity
   from running there.
