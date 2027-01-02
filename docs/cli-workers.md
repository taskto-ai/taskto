# CLI workers: Claude Code, Codex and Grok on the user's own login

A conversation can run on a **CLI worker**: the official Claude Code, Codex or Grok Build CLI,
signed in with the user's own subscription, instead of a model API. (OpenCode runs in the same
worker without a sign-in, on its free models or an imported key: [OpenCode accounts](#opencode-accounts).)
This note is the design.
It builds on the spike ([spikes/cli-workers.md](spikes/cli-workers.md)), which
showed the CLIs stream headless, record into Pi Durable, resume after `kill -9` and hand a
conversation over, and set the conditions this design meets:

| Spike condition | Where it is met |
|---|---|
| An OS boundary per user | [Process and OS model](#process-and-os-model): a Unix user per taskto user, in a worker container that can't see the server's data |
| Something per turn a restart can reliably stop | [Stopping and resuming](#stopping-and-resuming): a process group per turn, a sweep of every CLI user's processes when the worker starts, no bare PIDs |
| A clean environment | [The turn](#the-turn): the child's environment is built from nothing |
| The session id saved before the CLI starts | [Sessions](#sessions) |
| Only that user's own credentials in a worker | [Logins](#logins): the worker only ever holds the user's own CLI login, never a server or workspace key |

Account modes (own, organisation, own-if-connected) and switching accounts are not here:
this design connects one personal login per CLI per user. Their design is
[account-switching.md](account-switching.md). taskto's own tools in these conversations (the
knowledge base, boards, apps and the agent browser) are [cli-tools.md](cli-tools.md).

**Antigravity** (`agy`) is a fifth CLI, on Google's personal sign-in, and runs only in the worker container, where each person is a Unix user of their own: [antigravity.md](antigravity.md).

## When the worker starts later

The server can start before the worker socket exists. In container mode it checks
which CLIs are available again after one second, then every ten seconds after a
successful check. A connection failure keeps the last known list and retries after
one second. When the list changes, the server rewrites the provider file and asks
the running agent to reload it. Account and permission checks still apply at use.

If a chat's selected model disappears before the agent can answer, the run ends
as `unanswered` with reason `no_model`. The chat shows the failure even when the
model produced no assistant message. Choose another model or retry after recovery.

## Choices

### Headless modes, not ACP adapters

Each CLI is driven through its own documented headless mode, one process per turn:

| CLI | Turn | Events | New session with our id | Resume |
|---|---|---|---|---|
| Claude Code | `claude -p` | `--output-format stream-json --verbose` | `--session-id <uuid>` | `--resume <id>` |
| Codex | `codex exec --json` (stdin closed) | `thread.started`, `item.*`, `turn.*` | no: the thread id is the first event | `codex exec resume <id>` |
| Grok Build | `grok -p` | `--output-format streaming-messages-json` (Claude Code's stream-json shape) | `-s <uuid>` | `-r <id>` |
| Antigravity | `agy` with one JSON message on stdin | `--input-format stream-json --output-format stream-json` | no: the CLI names it in its first event | `--conversation <id>` |

Grok Build's `streaming-messages-json` is Claude Code's stream-json shape, so one parser reads
both. Its `streaming-json` is the xAI-native alternative if that shape drifts.

### Effort

A conversation's effort setting (`low`, `medium` or `high`, [api.md](api.md#conversations)) is
read from the conversation when each turn starts and goes to the CLI as an argument, never in
its environment and never as something it may do:

| CLI | Argument | Pinned version's control |
|---|---|---|
| Claude Code | `--effort <level>` | `--effort` takes `low`, `medium`, `high`, `xhigh` and `max`; the three are the ones every model that has an effort accepts |
| Codex | `-c model_reasoning_effort="<level>"`, before `resume` | the config key `model_reasoning_effort` |
| Grok Build | `--effort <level>` | `--effort` (also spelled `--reasoning-effort`) is in the pinned 1.0.89 binary's own help text and flag table, works headless, and names `none`, `minimal`, `low`, `medium`, `high`, `xhigh` and `max`, of which a model accepts the levels its own menu lists; a level the model does not list is refused by the CLI (`unknown effort level`), so the chip offers only the three levels the CLI's documentation names for every reasoning model, and a model whose menu lacks one fails that turn with the CLI's own error |
| OpenCode | none | its ACP turn has no such argument |

A turn on a paired computer carries the same value in its start request, and the computer runs
the same arguments. A conversation with no effort sets no argument, and the CLI uses its own
default.

ACP (Agent Client Protocol), which some agent platforms use, was considered. It was not
chosen, for now:

- **Terms.** Anthropic's legal and compliance page allows a user to sign in to the
  *unmodified Claude Code binary* with their own subscription, also where a platform hosts
  it. It says products built on the Agent SDK should use API keys. `claude-agent-acp` is
  such a product. Driving `claude` itself is the reading that holds up.
- **Not the official binaries, and two more moving parts.**
  - `codex-acp` was a separate build of Codex's crates (Zed's, archived). It is now a
    TypeScript adapter over `codex app-server` that expects a newer Codex than the one
    pinned.
  - `claude-agent-acp` pins an Agent SDK version that has to match the CLI's.
  - The adapters are Apache-2.0, which is compatible with MIT. Still, every CLI bump would
    become a two-package upgrade.
  - Grok's `grok agent stdio` is native ACP, but `grok -p` is just as official.
- **Crash recovery.** One process per turn, resumed by session id, is what makes a crash
  recoverable: stop whatever is left, then resume the session. A long-lived process per
  loaded conversation (several hundred MB each) has to be supervised, capped and
  restarted anyway.
- **What ACP adds isn't needed here.** ACP's addition is answering the CLI's permission
  requests from the UI. Each CLI's documented hooks do that in headless mode too (see
  [Permissions inside the turn](#permissions-inside-the-turn)).
- **No command lines with secrets.** With `CLAUDE_CODE_EXECUTABLE`, the Claude adapter puts
  MCP servers' env and headers on the CLI's command line, where other local users can read
  them.

The worker's events follow ACP's `session/update` vocabulary where they overlap:

| Worker event | ACP `session/update` |
|---|---|
| `text` | `agent_message_chunk` |
| `thinking` | `agent_thought_chunk` |
| `tool` | `tool_call` / `tool_call_update`, with statuses `in_progress`, `completed`, `failed` |

So an ACP driver (OpenCode's `opencode acp`, or Grok's) can be added later behind the same
interface without changing the sidecar or the web app.

Tool approvals in the UI go through the CLIs' hooks, not through a bidirectional protocol
(see [Permissions inside the turn](#permissions-inside-the-turn)). Grok's `grok agent stdio`
(ACP), Codex's `codex app-server` and Claude Code's `--input-format stream-json` control
messages remain the alternatives, if a hook stops being enough.

**One process per turn, not one per conversation.** Keeping a CLI process per loaded
conversation and letting it sleep after an hour idle is the other common design. Here a
turn's process exits when the turn ends, which is that policy with no idle time:

- Only Claude Code has a multi-turn stdin mode. Codex's (`app-server`) and Grok's (ACP) are
  the bidirectional protocols above, so a resident process would need them.
- Resuming by session id costs a CLI start, a second or two. The provider's prompt cache is
  on its side, so a resumed session keeps it.
- No memory is held between turns.

A resident Claude Code process for busy conversations can come later, behind the same
interface.

### OpenCode ACP groundwork

OpenCode ships a native `opencode acp` command. The Go transport implements its
version 1 JSON-RPC stream over stdin and stdout, opens or resumes one session per
turn, and accepts only session updates for that turn. OpenCode assigns the session
ID. The transport passes HTTP MCP configuration over stdin, including the
per-turn authorization header.

Each permission request is bound to the active prompt's session. Approval selects
the offered one-time option. Denial selects a one-time rejection or cancels the
request. Before exposing OpenCode as a worker, verify that worker-managed
configuration makes tool operations request permission, including when project
configuration tries to override it. The worker must also own child cancellation,
account storage and login, and the turn's event mapping. A reported session ID
identifies the conversation and says nothing about whether the prompt finished.
The worker must close the streams and reap the process on every outcome before
letting another turn use that session. An exchange error after prompt submission
can leave the outcome unknown. Resuming on a later turn must never replay that
prompt automatically.

The worker runs the ACP exchange on the same tracked child process groups as
other engines and closes stdin on cancellation or when the exchange ends. A second OpenCode
turn for the same owner and conversation waits until the first child is reaped.
The worker routes permission requests through the conversation's existing
approval flow and uses separate XDG roots for each OpenCode account slot.
The database allows OpenCode as a personal account with a numbered slot.
It preserves existing CLI sessions and switching queues and keeps the
workspace-shared account types limited to Claude Code, Codex, and Grok Build.
OpenCode is available through the worker when the `opencode` binary is there
([Installing OpenCode](#installing-opencode)): a person with a connected OpenCode account
can run a conversation on it, on the model OpenCode itself is set to use ("default"). Every
tool call asks the owner, as for the other engines, and only the owner turns that off for one
conversation.

#### How OpenCode's approvals are enforced

OpenCode's own defaults allow every tool for every agent, and a rule of an agent beats the
top-level rules, from any source: with 2.4.1 and 2.4.3, a project `opencode.json`, a project
agent chosen as the default, or an agent rule in the person's own global settings runs a shell
command with no request at all (measured with a local synthetic model; a top-level `ask` in
the inline settings alone doesn't hold). So the worker doesn't rely on what the CLI's settings
say. It enforces in two layers: **prevention** (the first, below) and a **watch** that
detects what prevention missed ([The approval watch](#the-approval-watch)).

Prevention:

- Every OpenCode process the helper starts gets, in an environment the CLI can't change,
  `OPENCODE_CONFIG_CONTENT` with the rule `ask *` at the top level and for each default agent
  (`allow *` for a conversation the owner set to `allow_all`), the switches that turn off
  project settings (`OPENCODE_DISABLE_PROJECT_CONFIG`, `OPENCODE_CONFIG_PROJECT_DISABLE`) and
  the Claude Code compatibility files (`OPENCODE_DISABLE_CLAUDE_CODE`), and
  `OPENCODE_DISABLE_AUTOUPDATE`. The set is closed: an operator override of `HOME`, `TMPDIR`,
  `XDG_*` or any `OPENCODE_*` variable (such as `OPENCODE_CONFIG`, `OPENCODE_CONFIG_DIR` or
  `OPENCODE_TEST_HOME`) is ignored for OpenCode.
- The rules also deny OpenCode's `execute` tool (Code Mode, which runs JavaScript and asks nothing
  for the code itself) on every turn: it fails without running, and what it would call (`fetch`, an
  MCP tool) is never reached. On an `allow_all` turn that takes no action away, since the CLI calls
  the same tools itself. With `execute`, the CLI reports a call of taskto's tools only inside
  the script's own result, so the hand-over card, a saved app and the list of changes would be missing.
- Before each turn the helper deletes every saved approval of the slot: the rows of the
  `permission` table in `data/opencode/opencode.db`, in one transaction, under the slot's lock
  and before the CLI starts, so an "allow always" saved earlier can't make a later turn,
  resumed or new, run a command with no question. Nothing else in the database is touched
  (sessions, the credential). The delete must commit and a second read must find the table
  empty; a database that can't be opened, a link or a non-regular file on the way to it or
  among its `-wal`, `-shm` and `-journal` files, a delete that fails or leaves rows, or a
  lock that isn't released within a few seconds means the turn doesn't start. A database or
  a `permission` table that isn't there counts as nothing saved. Right before the CLI
  starts, the helper checks again that the database is the same file and still holds no
  approval.
- Before each turn the helper empties what the CLI user can write and OpenCode reads settings
  from, the slot's `config/` directory and `$HOME/.opencode`. It does so holding an exclusive
  lock on the slot's directory itself (a turn that can't get the lock within a few seconds
  doesn't start), so two turns of one slot never clear and recreate `config/` at once. The
  helper makes `config/` itself, as a directory it keeps a handle on and takes its identity
  from, and refuses anything already at that path (a directory, empty or not, or a link another
  command of the account put there meanwhile). It holds the lock until it replaces itself
  with the CLI (the descriptors close on that exec), checking right before that the slot and
  home are still the directories the paths name and that `config/` is still the empty
  directory it made, and that `$HOME/.opencode` is still absent. A link on the way, a
  directory it can't clear or one that changed means the turn doesn't start. The slot's `data/` (the credential), the conversation's own
  directory and every other CLI's directories are left alone.

#### The approval watch

The second layer reads the ACP stream of every `ask` turn (not `allow_all`, which is the
owner's choice for that conversation) and stops the turn when a tool of a mutating kind
completes without the owner's recorded approval. It detects; it can't prevent: OpenCode
reports a tool as running before it asks, and only `completed` proves it ran, so the first
such action can't be undone. One goroutine owns all of the watch's state, and a stdout line,
an owner's answer and a written reply reach it one at a time:

- **A request is a sequence number**, given when its line is read. Answers come back tagged
  with it. The JSON-RPC id only addresses the reply: it is a string or an integer of at most
  64 bytes, it is reserved from the moment a request is read until its reply is written, and
  any request that uses a reserved id (a question, a cancellation or an unsupported call)
  ends the turn.
- **A call's kind is fixed once**, by the first message that names one (OpenCode names it in
  the call, again in the request, and not in the completion). Only `execute`, `edit`,
  `delete`, `move` and `fetch` are watched; any other name is `other` and two such names don't
  conflict. A later message naming a different kind ends the turn. A request for a call that
  has no kind is cancelled and never put to the owner.
- **An approval counts after its reply was written.** The loop writes every reply itself and
  records the answer only when the write returned, so the next line it handles can't have
  been handled earlier. A watched completion passes only if none of the call's questions is
  still open, none was denied or cancelled, at least one was allowed, and the completion's
  last byte was read from the stream after the last allowed reply's write returned. The
  boundary is the number of bytes the worker has read from the CLI's stdout, counted as each
  read returns and taken right after the write: a completion that is already in the worker's
  buffer, or in a line the reader holds while the loop writes, is not covered by that reply.
- **One approval allows at most one completion.** A completion or a failure ends the attempt:
  a later completion needs a new question, and the owner's answer to a question from before
  the end of the attempt is answered `cancelled` to the CLI and counts for nothing.
- **Unanswered questions** never delay detection: the owner is asked on a goroutine of its
  own (at most 16 at once), a watched completion with a question open stops the turn at once,
  and when the turn ends (or a stop begins) the questions are withdrawn, no request is answered
  any more and nothing is written afterwards, while the watch keeps reading. A question whose
  options can't be read is cancelled and counts as denied for its call; one that arrives
  once the turn is ending can't be answered and counts as denied for its call too. An `allow_all` turn still reserves
  request ids and allows at most 16 open questions; it checks no completion.
- **A stop is terminal and immediate.** The turn is marked over (taskto's tools stop
  admitting it), the process group is killed directly (not through a stop that may be waiting
  out its grace period), and the result is `failed` with one fixed text, whatever a stop or
  timeout says. The watch keeps reading until the process ends, also during that grace
  period. The completion is never shown. The same ending follows a changed kind, a repeated
  id, a completion that names no call, and more than 4096 tools, 256-byte ids or 16 open
  questions.

What the watch does not promise:

- The first unapproved action has already happened when it is seen.
- The kind is what the CLI says it is: a call that never names one, and kind `other` (such as
  MCP tools), are not watched, and a `failed` update isn't either. Measured with 2.4.1 on
  Linux (a container with no network, a non-root user and no capabilities): every file
  (`write`, `edit`, `read`, `glob`, `grep`), fetch (`webfetch`, `websearch`), MCP and
  subagent call asked before it acted, and a refusal meant no effect.
- A completion the CLI wrote before it read the reply, but that the worker reads after the
  reply's write returned, can't be told from one written after it. Conversely a completion
  read before the worker took the boundary is refused, even from a CLI that finished a tool
  within the time the write call and that bookkeeping take. The count is made in the
  instruction after each read returns, so a read that has returned but is not yet counted when
  the boundary is taken counts as after it. A CLI that waits for the reply can hit this too:
  if it reads the approval and completes the tool within the time the write call and the count
  take, the worker has already counted the completion's bytes and refuses it as unapproved.
  The result is a stopped turn: the check fails safe, and nothing is accepted that was not
  approved.
- The loop writes the replies, so a CLI that stops reading its stdin delays detection until
  the stop or the timeout closes it.

What this does not promise:

- A command the owner approves runs with the CLI user's authority. It can write the
  directories above at any time, also after the CLI started (the next turn empties them first),
  the slot's `data/` (OpenCode keeps its sessions and saved approvals there; taskto only ever
  selects the one-time option and deletes the saved approvals before each turn, but a command
  can write a row during a turn, and a later command that runs from it with no question has
  already run when the approval watch stops the turn), and the files another conversation of
  the same account uses.
- **A command of the same account can change the folder the helper is making.** Between the
  helper making the staging folder and opening it, a command that account already runs can
  rename it and put another empty folder at its name, and the helper then publishes that
  empty folder, which it did not make, as `config`. Between the helper's check that nothing
  is at `config` and its rename of the staging folder onto that name, it can also create an
  empty `config`, and the rename then replaces it with the helper's own staging folder. This is a known
  limit of the check by name and handle, accepted for this step: what the CLI is started with
  is still checked right before it starts, and that check still requires `config/` to be an
  empty directory (and `$HOME/.opencode` to be absent), so the folder it ends up with is
  empty. A command that is already running as the account can write the same folders after
  the CLI starts anyway (the note above).
- Settings the machine's administrator installs for OpenCode (its system and managed
  directories) apply after the worker's, and are the operator's to trust.
- Settings and databases of other versions of OpenCode: the rules and the table name above
  were measured with 2.4.1 (the pin) and 2.4.3; a version that keeps saved approvals
  elsewhere isn't covered until it is measured.
- The binary is root-owned only in the container image; in local mode it is whatever is on
  the `PATH`, and the claims above hold for the versions checked.

`TestRealOpenCodeAsksWhateverTheCLIsOwnSettingsSay` runs the real binary, with the watch on, (set
`TASKTO_OPENCODE_BIN` to its path; it is skipped otherwise, and CI has no OpenCode) against a
local synthetic model with allow-all agents in an `OPENCODE_CONFIG` file, in the project, in
the slot and in the home, including a custom default agent, and checks that the request
arrives and that the action happens only when the owner approves. It passed with 2.4.1 (the
pin) and 2.4.3. `TestRealOpenCodeThatRunsAToolWithoutAskingIsStoppedByTheWatch` runs it
with allow rules of its own and without the worker's environment, so it runs the shell with no
question, and checks that the watch ends that turn (and that without the watch it completes),
with 2.4.3. `TestRealOpenCodeRefusesExecuteOnEveryTurn` and
`TestRealOpenCodeAsksAgainAfterASavedApproval` (same variable) run the real binary with the
worker's settings: code in `execute` is refused on a turn that asks and on an `allow_all`
turn, and a saved "allow always" row is deleted before the
next turn, which then asks again, in a new session and in a resumed one.

See [OpenCode's ACP reference](https://opencode.ai/docs/cli/acp/) for the wire
format and supported session methods.

### Go owns the processes; the sidecar records

The CLI processes are managed by Go (`internal/cliworker`). The sidecar records the turn in
the conversation:

```
browser ─▶ Go server ─▶ agent sidecar (Pi Durable)
               ▲            │ cli_turn tool (replay-safe)
               │            ▼
               └── tools socket: POST /cli/turn  (capability = the conversation)
               │
               ▼
          CLI worker (Go: in the server, or `taskto cli-worker` in its own container)
               │  one process group per turn, as the user's Unix user
               ▼
          claude / codex / grok
```

- The Go server already knows who owns a conversation, which account the owner has
  connected, and holds every secret. The sidecar knows none of that and stays that way.
- The drivers could live in the sidecar, in `agent/`. They are in Go because the parts
  around them have to be in Go anyway:
  - in `container` mode the worker is a separate privileged process that creates Unix users,
    and it must not be a Node service (AGENTS.md);
  - logins, status checks and usage limits don't involve a conversation, so they don't go
    through the sidecar.
  One implementation serves both modes.
- The sidecar's part is small. A conversation whose model is a CLI (`cli-claude`,
  `cli-codex`, `cli-grok`) gets a **driver model** that makes no model call. It turns the
  user's new input into one `cli_turn` tool call, and the tool's result into the final
  answer. The tool calls the server on the existing tools socket with the conversation's
  capability (as the knowledge-base tools do). It passes the server's NDJSON events to
  `api.output()`, so the conversation shows the CLI's work live.
- The server never trusts the tool's arguments for *whose* login to use: the account is
  always the conversation owner's, looked up from the capability.

## Process and OS model

### Worker modes

`-cli-workers` selects one of three modes:

**`off`**: no CLI models are offered.

Without `-cli-workers`, the server runs `local` when its user can't act as root (the same check as
the agent sidecar's, [agent-safety.md](agent-safety.md)), and `off` otherwise, with a warning in its
log. The Compose install passes `TASKTO_CLI_WORKERS` from `.env`, empty unless the host sets it: the choice is then the
operator's, in Server admin ([server-settings.md](server-settings.md#coding-agents-and-terminals)), and `off` until they make it.

**`container`**: the production mode, used by the Compose install.

- The worker is a second service, `taskto cli-worker`, running the same binary in its own
  image: Debian slim with bash, git, coreutils, ripgrep and the pinned CLIs. The CLIs'
  tools need a shell, so the distroless server image can't host them anyway.
- It mounts only its own volume (`cli-homes`) and a socket volume. It never sees the
  server's data directory, `server.key`, the database or the sidecar's socket.
- It runs as root with every capability dropped except `SETUID`, `SETGID`, `CHOWN` and `KILL`. It needs those to create users, create their homes and run each turn as the
  user.
- **Each taskto account gets a Unix user** in the worker container, by its home number
  ([below](#accounts-and-their-homes)), never its user number:
  - uid `-uid-base` (100000 by default) plus the home number, a group of its own, no
    supplementary groups;
  - an `/etc/passwd` entry (`th<home>`), since Node's `os.userInfo()` needs one;
  - home `/homes/h<home>`, mode 700, owned by that uid. It holds the CLIs' config directories
    (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`, `GROK_HOME`), which hold the login, and a working
    directory per conversation.
- Every login, status check and turn runs as that uid, through a small helper
  (`taskto cli-helper`, the same binary): the worker starts it with the user's credentials,
  and it prepares the user's directories and the CLI's settings and execs the CLI. The worker
  never opens a path inside a home, where the user could have put a symlink. The exec drops
  every capability (the user isn't root and the binaries have none), and the image has no
  setuid program. So:
  - a user's CLI can't read another user's home (the spike's `cat` of another user's file
    fails with `EACCES`);
  - it can't signal or trace another user's processes;
  - it can't reach the worker's socket, which is in a root-only directory and handed to the
    server's uid alone.
- The worker kills a turn's leftovers while the CLI is still unreaped (`waitid` with
  `WNOWAIT`), so the process group's ID can't have been reused. Its PID 1 is `tini`, which
  reaps what outlives a turn.
- The worker also runs each user's agent browser, as the same Unix user, through the same
  helper ([agent-browser.md](agent-browser.md)); its routes are under `/browser/` on the same
  socket.
- The server reaches the worker over HTTP on that Unix socket. It is the worker's only
  client, and the worker does no auth of its own, like the sidecar. The server never reads a
  user's home: login status, login flows and usage limits are worker calls, answered by the
  helper running as the user (the rule: the server never reads the person's home).
- Its network is its own, and reaches the internet only ([below](#the-workers-network)).

**`local`**: development, macOS, and a personal install without the worker container.

- The worker runs inside the server process. The CLIs run as the server's own OS user, with
  a home per taskto account under `<data>/cli/h<home>/` (mode 700) and the same clean
  environment.
- **There is no OS boundary between taskto users in this mode.** Any user's CLI, or a command
  it runs, can read every other user's CLI login, the server's data directory with
  `server.key` and the database, and signal the server. Separate directories only keep
  sessions and settings apart, not secrets.
- So the server allows local mode only on an instance with **exactly one user**. A
  personal install is the CLI owner's own machine and data, so there is nothing to
  separate. When a second user exists, CLI turns and logins are refused with a message that
  names `container` mode.
  `-cli-workers=local-unsafe` lifts that check, for development and tests only, and the server
  logs a warning at start.
- A person's own computer can also run their CLIs for the server, as a **paired computer**: it
  dials out to the server, runs the CLIs as its own OS user (so with `local` mode's lack of an OS
  boundary, and the permission prompts carrying more weight), and is trusted less than the
  container worker ([paired-computers.md](paired-computers.md)).
- macOS has no per-user Unix users for us to create, so local mode is what runs there. Claude
  Code keeps its login in the macOS Keychain rather than in `CLAUDE_CONFIG_DIR`, so on macOS
  the login is the Keychain item of the server's user (see [Open questions](#open-questions)).

A paired computer's worker is a fourth way to build the same worker, `cliworker.Config.Node`
(`taskto node run` builds it with `nodes.NewNodeCLIFactory`: the tool relay, the routes of
`cliworker.NewNodeHandler`, below, behind the identity check, and `WatchTunnel` for each link, so a
revoked computer's turns and logins end at once; the person's `--workdir` and `--allow-unprompted`, or
the `cli` section of `<state>/node.json`, are its only settings, [paired-computers.md](paired-computers.md#tools-back-to-the-server)).

- It runs as the computer's own OS user, never as root and never with `UnsafePrivileged`, with no
  Unix user per account. Its homes and the CLIs' logins are under `<state>/cli/`, and the state
  folder owns the worker's one lock, so a second worker on the same state is refused.
- It serves one account at a time, the one the computer is paired with (`NodeMode.Paired`, from the
  server's pairing): opening the state stores its user number and identity in `<state>/identity`,
  synced to disk (every state file is written whole to a temporary file and put into place, so a
  crash leaves it complete or as it was), then marked by `<state>/paired`. When the computer is
  unpaired and paired with another account, on this server or another, opening the state replaces
  that file in one step: the new account gets a pairing id of its own, kept in the file, so it never
  sees the earlier one's working folders, and homes are per identity, so it never sees its logins.
  The file also remembers the earlier accounts' pairing ids, so an account that comes back finds its
  folders and logins again; the turns a person ended there are forgotten with the change. A worker
  built without the account stores the first one whose turn is admitted. Every later start, read, stop and answer
  for another user number or identity is `unknown_account`, and the account is checked before the
  CLI. A damaged file refuses everything, and so does a state that has lost its identity file (the
  marker is still there) or its pairing id (an identity is still there); a new pairing doesn't replace a damaged file.
- A turn starts only through `StartNode`, from a `NodeTurnSpec` (the container worker's start is
  refused). The working folder is never in the spec: it is `<chosen folder>/<pairing id>/c<conversation>`,
  where the pairing id is 16 random hex characters, in `<state>/pairing-id` for the first account and
  in `<state>/identity` for a later one, that never leave the
  computer, so two pairings of one folder don't share files. The folder is made and opened through an
  `os.Root`, checked to be a plain directory of this pairing, and handed to the helper as an open
  descriptor that it `fchdir`s into and closes before the CLI starts, so a link put in its place
  afterwards moves nothing. The read-only auto-approval of a turn checks symlinks (a path with a `..`
  is never approved, since the kernel steps back from a link's target), the shell's
  working directory and the CLIs' link-following flags (`tree -l` and `diff -r` among them), and gives up (it asks) once the folder is no
  longer the held one.
- **The routes** (`nodehandler.go`) are a closed table, not a `ServeMux` (which redirects `//`, answers
  plain text and lets `HEAD` into a `GET` route): `POST` and `GET /turns`, `GET /turns/{id}`,
  `GET /turns/{id}/events`, `POST /turns/{id}/stop`, `GET /permissions` and `POST /permissions/answer`.
  Any other path, an empty segment or a trailing `/` is `404 not_found`; a served path with another
  method, `HEAD` included, is `405 method_not_allowed` with `Allow`, and no body is read for either.
  `/health` stays the node mux's (below), and no route takes a new tools token: a turn has the one token it was started with; the sign-in routes are the next bullet. Every
  request names its account as exactly one `X-Taskto-Identity` value plus a canonical user number
  (`user` in the query, or in the body of a start and an answer; a repeated, signed or padded number or
  a query key a route does not name is refused), and a start's header must equal its body's identity.
  Bodies are strict (`DecodeStrict`; an answer's `allow` is required, so an omitted value is never read
  as a denial). A page of events ends at 256 events or `NodePageBytes` (768 KiB, under the client's
  1 MiB) of encoded reply, and says `done` only when its last event is the done event; a quiet poll
  answers an empty unfinished page after 25 s, under the client's 35 s; a malformed or non-canonical
  `after`, or one past 20 000, is `400 invalid` and never replays from the start. The list of
  questions is cut at 64 and 48 KiB, oldest first, so the rest show once those are answered. Every
  refusal is `{"error", "code"}`: the worker's own refusals keep their codes and fixed words, a bad
  request says only `invalid request`, and anything else is `500 failed` with fixed words and its
  cause in the node's log, so a pairing id or a path is never sent. The node's mux answers an unclean
  path such as `//turns` with a coded `404 not_found` before it routes, never a redirect; the server's
  client also refuses every redirect.
- **Sign-ins and status** (`nodeloginhandler.go`, the same closed table and the same account pair as the routes above):
  `POST /logins` (body `{user, cli, slot}`, all three present; `""` is the default slot, `null`, a number
  or a missing key is refused) answers `200` with the sign-in; `GET /logins/{user}/{cli}` answers `200` with it;
  `DELETE /logins/{user}/{cli}` and `POST /logins/{user}/{cli}/code` (body `{code}`) answer `204`;
  `GET /status/{user}/{cli}` answers `200` with `{logged_in, method}` (an account the node does not know
  yet is signed out, and so is a slot that has no folder yet: nothing is created, and a status of a slot that exists writes none of its settings); `POST /logout` (the start's body) answers `204`. The CLI is
  claude, codex or grok and the slot a personal one; `slot` is a query key that is absent for the default
  slot. **The attempt:** a sign-in's number is its start time in nanoseconds, never given twice by one worker
  (a later start is at least one nanosecond after the last one, and after the Unix epoch, whatever the clock does; on a node, a clock past the largest nanosecond a number can hold is refused, never wrapped). A code or a
  cancel names it (`attempt=` in the query, required, a canonical positive number), so one that was
  delayed on the way cannot reach a newer sign-in of the same slot: it finds no sign-in (`404 no_login`)
  and touches nothing. A poll may leave it out (it reads the slot's current sign-in, so a finished
  result stays readable after the server's own bookkeeping is gone) and, when it names one, gets
  `404 no_login` for any other. The strict client sends the attempt it pinned at the start, sends no code
  or cancel without one, and refuses a poll reply that describes another attempt. **What 204 means:**
  for a code, the whole line was written to that attempt's pipe; for a cancel, the stop is committed and
  no more input is admitted. The slot stays that sign-in's until its process group is gone and its record
  is removed (the post-login status run's record too), and a record that cannot be removed keeps the slot until it can (a start meanwhile gets the
  same sign-in back, so no second helper runs for the slot, except that a start after a failed or
  cancelled sign-in waits for its group to go, up to the stop grace and a second more, and then makes
  a new one; when that time ends with the group still there, the start gets the held sign-in back); a start whose request ended while it waited for the node starts nothing and answers nothing,
  even when the slot already had a sign-in. A code is checked on the
  node (1 to 512 printable characters) before it is written, and the write holds no lock a poll, a
  stop or `StopAll` needs. **Processes:** the helper publishes `login-<cli>-<slot>-<n>.pid` before it
  execs the login CLI, and the same for the status run after a sign-in, `GET /status` and a logout CLI,
  each launch under its own name; the record is removed once the group is gone, and a record that cannot
  be published means no CLI. The post-login status run ends with a cancel or the grace stop. **What is
  shown:** every reply is made showable (a link of at most 2048 bytes, `https`, with a host and no
  space; a code of at most 256; a message of at most 4096; a method of at most 64, all valid text),
  a waiting sign-in that cannot show its link or code is `failed` with no words (the web app has its own), decided when its output is read and not by a poll (a
  poll or a start changes nothing), and the helper is stopped, its later output changes nothing, so a new start makes a new sign-in, and the helper's
  own message (which can hold a path) never reaches the server. A logout also drops the slot's finished sign-in, so a poll after it finds `404 no_login`. A sign-in before any turn works for the
  paired account and binds nothing. Limits: a CLI that prints `{}` for its status reads as signed out (the same on
  `main`); a link or code cut at a read boundary is kept as it was read (the same on `main`);
  a status or logout helper is not stopped by `StopAll`, and `Close` does not wait for it.
- `allow_all` runs as `ask` with a notice unless the person turned "never ask" on at that computer.
  taskto's own tools (`mcp__taskto__*`, `taskto__*` and Grok's `use_tool` of one) are answered by the
  hook at once, since the server asks the owner for them; every other tool and command is asked as
  usual.
- At most three turns run at once. A start for a turn id that was stopped while the node did not
  know it is refused `stopped` for 15 minutes (held in memory, at most 1024). A stop answers
  `over: true` only after the turn's own process group is gone, or `false` after ten seconds.
- **How long a node's processes live** (`nodelifetime.go`). The wall-clock limit is the start's
  `ttl_ms`, counted from the moment the request reaches the node (before its body is read), and
  covers waiting for a place, the missing-session retry and the run: it is one context deadline, so
  the container worker's per-launch timer is not used, and an attach of the same id never moves it.
  A turn still waiting at its deadline ends `failed` without launching the CLI, and a start whose
  time has already passed is refused. A turn that was stopped, by its owner, its deadline or the
  grace below, never ends `ok`, even when the CLI prints a result while it handles `TERM`, and from
  then on every hook of it is denied, a pending question included. One conversation has one open
  turn: a start under another id for a conversation with an open turn is `turn_clash`, and the
  conversation is free again only once the turn's process group is confirmed gone (up to 5 s after
  the kill; a group that is still there then keeps the conversation reserved, and a missing-session
  retry is not started beside it, for as long as the group exists), so the folder is never shared by two. When two running turns of one CLI have the hook's
  session string, the hook waits for one of them to end and is then denied, instead of choosing one.
- **What an earlier run left.** The helper itself publishes `<state>/cli/.worker/turn-<id>-<n>.pid`
  (`login-…` for a sign-in) as the last step before it execs the CLI: written whole to a temporary
  file, synced and linked into place, holding the boot id, its pid and its start time, so there is
  no moment between launch and record, and a CLI is not launched if the record cannot be published.
  The worker removes its own record once the group is gone, or leaves it for the next start. At
  start, before the worker serves anything, every record is read (only a regular file) and a group
  whose leader is gone or has the recorded start time is killed with all its members, and the start
  waits until the group no longer exists; a group that survives makes the start fail. A record of
  another boot, or whose pid belongs to a process that started at another time, kills nothing. Limit: on macOS
  a helper killed before its parent watch is running (below) is not ended with its worker, and
  the signal of the sweep goes by the recorded group number.
- **The parent watch on macOS.** macOS has no parent-death signal. Just before it publishes its
  record and execs the CLI, the helper (`internal/cliworker/parentwatch_darwin.go`) starts a small
  watcher, `taskto cli-helper watch-parent <parent pid> <parent start time> <group>`: a new session
  of its own, an empty environment, no descriptor but a pipe. The watcher registers a kqueue
  `EVFILT_PROC` `NOTE_EXIT` for the helper's group leader and for the parent, then reads the
  parent's start time again: a parent that was already gone, or whose pid now belongs to another
  process, ends the group at once and writes nothing; otherwise it writes the byte the helper waits
  for (5 s, or the start fails and the watcher is killed), so no CLI is started that nothing watches. When the parent exits the watcher kills the helper's whole process group. When the leader
  exits first the watcher keeps watching the parent for as long as any member of the group exists
  (it looks every 100 ms), so a CLI's children are ended too if the node then dies, and it ends,
  signalling nothing, when the group is empty. The watcher is given the group leader's start
  time, and before it kills it reads the start time of the process that now has the leader's pid: a
  different one means the group's number has been given to a new group (a number is free for reuse
  only when every member has left, and then the new group's founder has that pid), so it kills
  nothing (`TestAGroupNumberGivenToAnotherGroupIsNeverKilled`,
  `TestAGroupNumberGivenToAnotherGroupIsNeverKilledWhenTheParentWasAlreadyGone`). What that cannot
  see is a successor group whose founder has already exited while its members live on; that needs
  the whole original group gone, the pid counter to wrap and the node to still be alive, and the
  watcher then ends it only when the node dies. The helper reads its parent's start time and then
  reads its parent again, and refuses the watch if they differ, so a parent that died and whose pid
  was given to another process is never watched. The `version` probe starts the same watch before its
  `--version` runs. It cannot cover a helper killed before the byte was written, a CLI that leaves
  the process group with `setsid` (the sweep of the next start finds it only through the recorded
  group), a watcher killed by the person's own process, and the delay between the exit and the
  kill, which is one scheduling round of the watcher. A restart of the node therefore ends a turn `revoked`, never
  replayed. Tests: `TestAGroupIsEndedWhenItsWatchedParentDies`,
  `TestAParentThatDiedBeforeTheWatchBeganEndsTheGroupAtOnce`,
  `TestAParentWhosePidWasGivenToAnotherProcessEndsTheGroup`,
  `TestALeaderThatEndsFirstStopsTheWatchAndKillsNothing`,
  `TestTheWatcherProcessEndsTheGroupWhenTheParentDies`,
  `TestAHelperWhoseParentIsAlreadyGoneStartsNoWatchAndFails`,
  `TestAGroupWhoseLeaderEndedIsStillEndedWhenTheParentDies`, `TestAHelperWhoseParentChangedBeforeTheIdentityWasReadIsRefused`,
  `TestAVersionProbeIsEndedWhenItsParentDies`.
- **A CLI inherits no descriptor but the ones it is given.** Whatever the node or the helper
  itself inherited, such as a socket a runner or a supervisor left open with no close-on-exec,
  must not reach the CLI. Right before the helper replaces itself with the CLI it marks every
  descriptor above stderr close-on-exec (`closeInheritedOnExec`, `fds_unix.go`): it lists
  `/proc/self/fd`, or `/dev/fd` where there is no `/proc` (macOS), and when neither can be listed it
  refuses to start the CLI: a sweep by number can miss a descriptor above a lowered soft limit. The same sweep runs on Linux and macOS,
  and the held program's own descriptor is already close-on-exec and is used by path before the
  exec closes it. Test: `TestNodeCLIInheritsNoDescriptorTheNodeItselfInherited` (opens a socket pair with no
  close-on-exec in the test process and expects the CLI's `sockfds` probe to be clean for every CLI).
- **The held program on macOS.** `exec` from a descriptor is impossible there (`execve("/dev/fd/N")`
  gives `EACCES` and there is no `fexecve`), so `heldprog_darwin.go` checks the program on
  descriptors and starts it by path. The path's folder is resolved first (only `/var`, `/tmp` and
  `/etc` may be links, into `/private`), and the check covers the file, its folder and **every ancestor
  up to `/`**: a directory or a regular file with an execute bit, owned by root or the effective user,
  closed to group and others, and with no ACL entry that permits writing, deleting, adding files or
  changing attributes, security or owner (read with `getattrlist` and `ATTR_CMN_EXTENDED_SECURITY`; an
  ACL that cannot be read refuses). It records the device and inode of each folder, the device, inode, size and
  modification time of the file (not its change time, which another hard link changes), and a SHA-256
  of the file's code signature blob, or of the whole content when it has none (a script). For a signed
  Mach-O that is enough against an edit that keeps the size and restores the time: the blob holds the
  CodeDirectory, which has a hash of every page of the program, and the kernel checks each page against
  it when the page is read in, so an edited page is killed with `SIGKILL` the moment it is used and
  never runs (`TestAnEditOfASignedProgramThatRestoresItsTimeIsKilledByTheKernelNotRun`, measured on
  Apple silicon with the linker's ad-hoc signature; the check does not see such an edit, the kernel does).
  The limit: a page the program never reads in is never checked, and an edit of the blob itself is
  caught by our hash. In the instant before `execve` it reads the file again, hashes it, and
  only then runs the name checks (the ancestors, the folder and the file by name, still the same
  inodes and still unwritable by others) and starts the resolved path. A file renamed over, a script
  or a signature blob changed in place, a file whose size or time changed, a folder moved away, an
  ancestor opened to others or given a writing ACL is refused; an edit of a signed program's pages
  that keeps its size and time is left to the kernel, as above, and is not seen at all in a page the
  program never reads in. What
  is left is the few system calls between the last name check and the kernel's lookup. It is closed
  against everyone but the effective user and root, since nobody else can write any folder on the path.
  When the node runs as the person (the user-level node), the person's own processes are the one
  party that can still win it, in a folder the person owns (Homebrew, `~/.local/bin`); a program
  in a root-owned path, as the installer's, has no such interval. Tests:
  `TestAProgramReplacedAfterItWasOpenedIsRefusedBeforeItIsStarted`, `TestAProgramChangedInPlaceIsRefused`,
  `TestAScriptChangedInPlaceIsRefused`, `TestAProgramsFolderMovedAwayAfterTheCheckIsRefused`,
  `TestACodeSignatureIsPartOfWhatIsChecked`, `TestAnAncestorOthersCanWriteIsNeverOpened`,
  `TestAnAncestorThatBecomesWritableAfterTheCheckIsRefusedBeforeTheStart`,
  `TestAnAncestorOfAnotherOwnerIsNeverTrusted`, `TestAProgramWithAnACLThatGrantsWriteIsNeverOpened`,
  `TestAFolderWithAnACLThatGrantsWriteIsNeverOpened`, `TestAnAncestorWithAnACLThatGrantsWriteIsNeverOpened`,
  `TestAnACLThatGrantsWriteAfterTheCheckIsRefusedBeforeTheStart`.
- **When the connection is gone.** `WatchTunnel(ctx, TunnelState)` stops every open turn and sign-in (`TERM`, then
  `KILL` after the stop grace) once the tunnel has been down for the grace (10 minutes, `NodeMode.Grace`)
  without a break. The state carries a number that grows with every change, and the grace is
  spent only on the outage it was armed for, so an outage that ended unseen does not stop the
  next one's work; a tunnel that returns first stops nothing, and the next outage gets a full
  grace. `StopAll` is the same stop for the later `node_revoked`. The tunnel state is the
  interface's, which the connection layer implements: the worker and its watcher must outlive an
  upstream reconnect for the grace to mean anything.
- **Taskto's tools.** `NodeMode.Relay` is the `ToolRelay` of the node process (`internal/nodes.ToolRelay`). A start
  whose spec carries a `tools_token` is registered with it while the turn is created, which gives the
  CLI the relay's URL and a node-local token (and nothing of the server's token); the registration ends
  when the turn is stopped, passes its deadline or finishes, before its end is visible. A start with a
  token and no relay is refused, a start without one gets no tools, and the hook answers a taskto tool
  at once only for a turn that has a registration ([paired-computers.md](paired-computers.md#tools-back-to-the-server)).
- `/health` is `cliworker.NodeHealth`: `version`, `protocol`, `os`, `arch`, `boot`, `clis`
  (for each of claude, codex and grok: `found`, and the first line of `<cli> --version`, at most 64 plain
  characters) and `allow_unprompted`. `boot` is drawn at each worker start after the sweep
  above, so a different value means everything the earlier run left is gone. The versions come
  from the helper's `version` op (clean environment, a scratch home, refused as root, `no_new_privs`), 2 s each,
  in parallel, one refresh at a time and kept for 60 s; a slow or failing probe is `found: true` with no version. The
  server's tunnel check and the node's client both decode it strictly: all seven keys, no null, no
  unknown key anywhere, `found` present for each CLI. A version is reported only from a probe that
  exited successfully. A node of an earlier build, which sends the four-key reply, is refused at the
  health check until it is updated: node and server ship from one build and are updated together.
- A node turn retries a missing session only with the server's `fallback_session` (Claude and Grok)
  or, for Codex, only if it hadn't yet reported a session. Its `done` text is cut to 64 KiB and
  its events to 20 000, so the server's strict client accepts what the worker made.

### Terminals in local mode

With `-local-terminals` and `-cli-workers local`, the desk's terminal button opens a shell of the
server's **own** account on the server's **own** machine. It is not a fallback of the
[isolated terminal](#isolated-terminal-worker), and it confines nothing. The design and the reasons
are in [terminal.md](terminal.md#local-mode).

- **What it reaches.** Everything the account can, `server.key`, the database and the CLIs' logins
  included. The folder is only where the shell starts. The desk says so before it opens one and
  while one is open. The server's secrets are kept out of the shell's environment and command line,
  not out of its reach as files.
- **Only at the machine itself.** The server refuses to start with it on unless it listens on a
  loopback address and has no public URL, a saved one included. Each request must also come from a loopback address, name a
  loopback `Host`, carry no header of a proxy (`Forwarded`, `X-Forwarded-*`, `X-Real-IP`, `Via`) and,
  to open or attach, come from the page's own `http` origin. A tunnel that a person makes to the port
  themselves, such as `ssh -L`, looks like a local browser and can't be told apart.
- **Only one account.** Every request counts the server's accounts. A second one ends the shells
  within about a second, and nothing more opens.
- **The password** is asked at the first terminal after each sign-in, with the two-factor code where
  that is on. The server remembers it in memory only, so a restart asks again.
- **The folders** are the home folder and those of `-local-terminal-folders`. The browser sends an id
  from that list, never a path. A folder that is gone, or that a link replaced, is refused.
- **Limits.** Four terminals, 30 minutes without typing, 8 hours in all. A shell ends with its
  sign-in and with the server. Closing the page only detaches, and the same sign-in can attach again.
- **Records.** `local_terminal_opened` is written before the shell starts, and
  `local_terminal_ended` after it ([api.md](api.md#local-terminals)). What is typed and shown is
  neither stored nor logged. A server that is killed writes no ending.
- **Linux and macOS.** What can outlive a terminal is listed in
  [terminal.md](terminal.md#transport).

### Signing in from the command line in local mode

`taskto cli-login <claude|codex|grok> [-account n] [-config file] [-data-dir dir]` finishes a sign-in
that fails from the web app, in the server computer's own terminal app. The failed screen shows it
with `-cli-workers local`. It is the counterpart of
[`taskto node login`](paired-computers.md#signing-in-on-the-computer-itself) and runs the same code: that
CLI's own login, with the person's keyboard and screen, `no_new_privs` on Linux and an environment
built from nothing, in the folder taskto keeps for the account.

- It finds the data directory as the server does. A terminal doesn't have the server's own variables,
  so a server started with another folder needs `-data-dir` or `-config` here too. A folder with no
  server in it is refused.
- It refuses every other mode, root, and an account that can act as root without a password, as the
  server does.
- It works beside the running server, for an account that has been tried from the web app at least
  once, since that makes the account's folder.
- **One sign-in of an account at a time.** The command and the server take the same lock
  (`<data>/login-locks/`), and the second is told one is in progress.
- **It never says the account is connected.** The person presses **Check again**, and only the CLI's own
  status connects the account.
- Linux and macOS.

### Isolated terminal worker

The terminal-only CLI worker is a separate Linux binary and image
(`ghcr.io/taskto-ai/taskto-terminal`, the Dockerfile's `terminal` target). It has Bash, its base system tools and the
terminal helper. It has no turn dispatcher, CLI accounts, proxy, model tools or
agent browser. The server and the ordinary worker have no terminal helper
entry point. The private channel alone creates no public route.

An open belongs to a CLI account, the current server boot and an opaque login
identifier. A caller supplies the lifetime of the login separately from each
read's context. Ending a read detaches that reader. The shell continues until
close, shell exit, idle expiry, lifetime cancellation, account removal, a new
server boot or worker shutdown. A restart discards all handles. Only successful
input refreshes the idle timer. Each account can have eight terminals, including
starts in progress. A read requests an absolute byte offset and returns up to
32 KiB with its actual starting offset. A higher offset means the 256 KiB ring
has overwritten earlier output. Nothing persists the replay buffer.

A CLI turn can execute arbitrary programs as the account's CLI Unix user.
Sharing that UID with the terminal would let a turn reach the shell, PTY and
credentials. The test worker issues a fresh UID and GID above the whole CLI
range for every terminal, including a second login of the same person. It
refuses overflow, image account or group collisions, live processes with that
UID, legacy owners and adoption. The worker checks its own account record
before launch. To end a terminal's jobs, the supervisor runs a short-lived
helper as that UID (`taskto cli-helper kill-all`), which sends SIGKILL to every
process it may signal with `kill(-1)`. The kernel serializes that against forks,
so a job that forks while it runs is stopped, and one that exits first leaves
nothing. The helper refuses to run as root or with differing real, effective and
saved UIDs, and sets no_new_privs. The supervisor repeats the sweep until a scan
of `/proc` finds no live process of the UID, and removes the temporary home, by
descriptor and never by joining names the shell made, only after that. A failure
to start the helper is a failure to clean up. At startup it sweeps the CLI range
and the terminal range, but in the terminal range it spares every UID that the
image's user or group file names, the same rule that refuses to launch with one,
and stops stale jobs before removing abandoned terminal directories.

The PTY is mode 0600. The helper verifies real and effective IDs, drops
supplementary groups, sets no_new_privs, limits the UID to 128 processes and
threads (RLIMIT_NPROC, which each terminal's own UID makes a per-terminal limit
that the shell cannot raise) and starts a new session with Bash's profile and rc
loading disabled. A locked thread applies Landlock before exec, with read and
execute access to system programs and libraries, selected device files and a
private temporary home as the only writable directory. Failure to apply the
policy prevents launch. A shell cannot open process command lines or shared
temporary files. Readers can drain the final bytes on normal exit, but every read
checks the login's lifetime and the account's admission again, so a revocation
(a cancelled login, a forgotten or removed account, a new boot of the server or a
closed worker) cuts a reader off at once, before or after the shell exits.

Terminals do not have a PID namespace of their own: creating one needs
CAP_SYS_ADMIN or an unprivileged user namespace, and the worker container drops
the first and the default seccomp profile refuses the second. What a shell can
learn about another terminal's or turn's processes is therefore only that a
process id exists: `kill(2)` on a live process of another UID fails with EPERM
and on a missing one with ESRCH. It cannot signal them, read their command lines,
environment or descriptors, or list `/proc`, which Landlock keeps closed. Process
id allocation also shows how fast others fork. The test checks that the signal
is refused with EPERM and that the same probe says ESRCH after the process is
gone, and does not claim more.

A CLI turn outside this policy could see command lines through its own procfs.
The terminal service has its own PID namespace, init, read-only root, no
network, no persistent homes and no mounts from the CLI worker. The service
checks its parent, interfaces, root mount, image privileges and empty tmpfs at
startup. Init reaps orphans. If job cleanup fails the service stops, taking its
PID namespace with it. Linux must support Landlock ABI 3 or later and pidfds.

Only the API container shares the terminal socket volume, read-only on its
side. The socket is mode 0600. Each end checks the peer with SO_PEERCRED.
One connection represents one shell. Losing it closes that shell, including
after a server crash. The API can keep its connection while a browser is
detached. Framed output carries absolute positions so a slow connection cannot
silently splice two ranges together. Idle expiry is 30 minutes.

The container is part of the install: it starts with the [CLI workers](install.md#cli-workers)' container,
which terminals need, and with the `cli` profile. Until someone turns terminals on it does nothing, and it
has no network and none of the server's data. The updater installs and updates its image with the others,
and `deploy/safety-check.sh` holds it to these limits.

Turn on **Desktop terminals** in Server admin → AI and voice → Agents and tools, with the operator's
password, and restart from the page. The page finds the worker by its socket and refuses the switch
while it doesn't answer. The feature defaults to off, and the same switch turns it off.

If the page says **Not installed**, the worker's socket doesn't answer. Either the container isn't running,
or it runs without a socket because this machine can't isolate a terminal: then an update changes nothing,
and `docker compose --profile cli logs terminal-worker` says what to fix before you restart the container.
If it isn't running, an update of a server that updates itself starts it. On another one, start it in the folder with `compose.yaml` (add `--build` if you build taskto.ai
from its source):

```sh
docker compose --profile cli up -d
```

To choose it on the host instead, add `-f deploy/terminal.compose.yaml` to the Compose files: it sets
`TASKTO_TERMINALS=true` and the `TASKTO_CLI_WORKERS=container` it needs, which the page can't change.

Docker Desktop is not supported. Even with `network_mode: none`, its kernel can give
a container tunnel interfaces such as `tunl0` and `sit0` beside loopback, and the
worker accepts loopback alone. A Linux host with those tunnel modules loaded does the same.

When a startup check fails, the worker offers no terminals. Its container stays up with no socket, so that
it neither restarts for ever nor fails an update, the page says **Not installed**, and its log names the
check: `init`, `user`, `root filesystem`, `homes`, `network` or `image`. After a fix, restart the container. For example:
`worker terminals are disabled: network check failed: found 9 interfaces, want only
loopback`. The message has a fixed reason and at most a count, never an interface's
name, a file found in the image or a system error. Read it with
`docker compose --profile cli logs terminal-worker`.

No local, unsafe or paired worker fallback is available. A personal CLI
account policy is required. This is a temporary offline shell. It cannot log
in to providers, reach CLI credentials or use an agent's working directory.
Closing the shell removes its files.
A terminal on a person's own computer is separate, with switches of its own
([paired-computers.md](paired-computers.md#a-terminal-on-the-computer)); nothing falls back to it.

In the desk, use the terminal icon above a pane. Choose **New terminal** or
resume one of this login's shells. The short name in the panel identifies the
shell in the menu. The PTY takes the pane's size when the
terminal is opened, reattached or resized. A shell that draws its prompt at that
moment can write the old size back, so for the next five seconds the worker
restores the pane's size whenever the shell prints something. A size set by hand
in that time, such as with `stty cols`, is undone too. Ctrl+C interrupts a
foreground job. Paste with Ctrl+V or, on a Mac, Command+V. The terminal
follows the desk theme and uses WebGL where available.

Hide the panel or close the browser to detach. Reopen it from the menu to
replay the retained output. **Reconnect** after a network interruption resumes
from the last byte in the current view. The panel reports a gap if output
has already been overwritten. **End terminal** stops the jobs and removes
their files after confirmation. The desk never saves terminal output.

Run `sh deploy/test-terminal.sh` from a checkout with Docker and Go to build
the image and exercise the private channel in disposable containers.

### The worker's network

A CLI, a command it runs and the agent browser can be steered by text someone else wrote, so
the worker reaches the internet (the providers, and whatever a turn or the browser opens) and
the server's per-turn proxy, and nothing else. Not the server, Ollama, a database or another
Compose service, not the host, its LAN or a cloud's metadata service.

- **Its own network.** In `compose.yaml` the worker is alone on `worker`, a bridge named
  `taskto-worker` with no IPv6. No other service is on it, and Docker keeps its networks
  apart, so the other services' addresses don't answer and their names don't resolve.
- **A firewall on the host**, `deploy/worker-firewall.sh`: what comes in from that bridge for
  an address that isn't public (the same ranges as the egress policies, `internal/egress`) is
  dropped in the `raw` table, before Docker's NAT; what comes in from it for the host itself
  is dropped in `INPUT`; IPv6 from it is dropped entirely. A port published on the host's
  public address is reached as anyone on the internet would. The rules are in tables Docker
  doesn't manage, so the install's unit puts them in before Docker starts and they hold
  across restarts ([deploy/INSTALL.md](../deploy/INSTALL.md), step 8). Without them the worker
  still can't reach the other services, but it can reach the host and its LAN.
- **The proxy over the socket volume.** The server listens for the proxy on a Unix socket,
  `/run/taskto-cli/proxy/proxy.sock` (`-cli-proxy-listen unix:…`), in the volume the two
  containers share. The worker makes its directory, the server's (mode 711), and relays the
  CLIs' connections from `127.0.0.1:8081` to it (`taskto cli-worker -proxy-socket …
  -proxy-listen …`), byte for byte. So the worker's network needs no route to the server,
  and the firewall no exception. The socket is mode 666, since the worker's root has no
  `CAP_DAC_OVERRIDE`; a CLI user who opens it directly gets what the relay gives them, and
  the per-turn token is the proxy's only credential, as before.
- **The home connection's socket.** The same directory is where the server serves
  `home.sock`, for a person's browser routed through their paired computer
  ([agent-browser.md](agent-browser.md#the-relay-in-the-worker)), when it runs `-paired-computers`
  and `-browser` with this socket. The worker never makes it: it finds it as `home.sock` beside the
  `-proxy-socket` path, and refuses to route unless the directory and the socket are the server's
  and the directory isn't writable by group or others. The server waits for the worker to make the
  directory, refuses a directory or an ancestor that another user could change, never replaces a
  socket that still answers, and makes the socket mode 666 like `proxy.sock`. `-cli-worker-socket`
  can't be `home.sock` in that directory, and the worker's `-socket` is refused there however
  the path is spelled (a relative path, a link, a `..` after a link), since the worker doesn't
  know whether the server has the switches on. With both switches on, `-cli-proxy-listen` can't
  name its own socket `home.sock` either; a server without both switches never makes the socket
  and keeps accepting that name. Shutting down closes a connection that hasn't finished its first
  bytes at once, without waiting for the requests in their grace.
- **DNS.** The worker asks public resolvers (`dns:` in `compose.yaml`): the host's may be on
  its LAN, which the firewall closes. Behind a network that allows only its own resolver, set
  it in `compose.override.yaml`; a resolver on a private address also needs an exception in
  the firewall, which it doesn't have.
  Docker asks the servers in their order and gives each 4 seconds, so while the first is down
  names still resolve, from the second, but every lookup takes about 4 seconds longer. If that
  lasts, put a server that answers first.
- **Network isolation.** The `worker-network` CI job runs `deploy/worker-network-test.sh`
  in a throwaway privileged Docker-in-Docker host. With the real `compose.yaml`, server
  and worker binaries and the install's firewall, a CLI's user reaches the internet and the proxy,
  and doesn't reach the server, Ollama, the host (through its gateway or its own address) or
  a machine on the host's LAN. Each refusal has a control: the same listener answers from
  another container, and from the worker once the firewall is taken out. Step 13 of the
  install checks it again on the live VM.
- **Startup.** The same job runs `deploy/install-start-test.sh` in a separate throwaway
  privileged Docker-in-Docker host. With the real `compose.yaml` on clean volumes under a
  per-run project name, `docker compose up -d` starts the server, which answers `/healthz`,
  and makes no worker container. With `TASKTO_CLI_WORKERS=container` and `--profile cli` the
  server answers `/healthz` and the worker runs. The proxy's `unix:` socket in the Compose
  file is accepted with the workers off, where it is not used.

### The turn

1. The server resolves the conversation's owner and their connected account for the CLI. A
   missing or expired login answers "connect" / "reconnect" without starting anything.
2. The server records the session (below), then asks the worker to start the turn: the user,
   CLI, model, session id (new or resume), working directory (`work/c<conversation>`, fixed
   per conversation, since Claude Code finds sessions by working directory) and prompt.
3. The worker starts the CLI:
   - in its own process group, stdin closed;
   - with a clean environment built from nothing: `PATH`, `HOME`, `LANG`, `TMPDIR` (inside
     the home), the CLI's config directory, and the switches that turn off auto-update,
     telemetry and non-essential traffic (`DISABLE_AUTOUPDATER`,
     `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC`, `GROK_DISABLE_AUTOUPDATER`; Codex's
     `check_for_update_on_startup = false` in its `config.toml`).
   - Nothing of the server's or the worker's environment reaches it, and never a key: the
     only credential is the login in the user's own config directory (or, on a workspace's
     account, the proxy's token for the turn).
   - taskto's own tools, over MCP: the helper writes each CLI's MCP settings for the server's
     endpoint for turns, and the turn's token for it is in `TASKTO_TOOLS_TOKEN`
     ([cli-tools.md](cli-tools.md)).
4. The worker turns the CLI's events into one small event stream:
   - `session`: the id;
   - `text` and `thinking`: deltas;
   - `tool`: name, short input, status;
   - `usage`: tokens (input, output, cache read and cache write, as the CLI reports them: `cache_read` and `cache_write` are left out when the CLI did not report them, and a reported `0` is sent as `0`) and rate limits;
   - `permission`: the CLI asks to use a tool, and the answer;
   - `login_required`;
   - `error`;
   - `done`: the final answer and exit code. On the server's `/cli/turn` stream it also carries
     `tokens`, the sum of every pass of the turn (an account switch runs several), which the sidecar
     keeps, added up over the rounds of one `cli_turn` call, as `details.usage` of its result
     (`input`, `output`, `cacheRead`, `cacheWrite`); the conversation's `…/entries` reports it per turn.
     The `done` event also carries `last`, the context of the turn's last model call (`input`,
     `cache_read`, `cache_write`), and the sidecar keeps it as `details.usage.last` (the last
     round's that had one). It is the last call, never a sum, and only where the CLI reports one:
     Claude Code's usage on its last main-thread assistant message, and Codex's `last_token_usage`
     from its session file (the helper's `lastcall` op, run after a turn that reported usage, as
     the user, like `limits`). OpenCode and Grok Build send none, and an older helper that does not
     know `lastcall` makes the figure absent, never wrong.
   It keeps a bounded log of them per turn, so a caller that lost the stream can re-attach
   by turn id and read on from where it was.
5. When the turn ends, whatever is left in its process group is stopped (risk 6 of the spike:
   a CLI's background work doesn't outlive the turn).

Limits: one turn per conversation at a time (Pi Durable runs one), at most 3 running turns per
user and a worker-wide cap (`-cli-max-turns`, default 8); a turn over the cap waits. Each turn
has a wall-clock limit on the CLI process (`-cli-turn-timeout`, default 30 minutes). Waiting
for a Reconnect (below) happens between CLI runs, with no process running, so that limit
doesn't apply to it.

CPU and memory:

- The worker container has Compose limits (`cpus`, `mem_limit`), so busy CLIs can't starve
  the server, which runs in another container.
- A cgroup per turn, for per-turn limits, needs a cgroup v2 subtree delegated to the
  container. Docker doesn't delegate one to an unprivileged container by default. The worker
  uses one when it is writable (`/sys/fs/cgroup` delegated, or a systemd install) and
  otherwise relies on the container's limits.
- Stopping a turn never depends on a cgroup: it uses the process group and the uid sweep
  below.

### Turns that wait for the server's word

A turn that starts without its owner present is sent to `POST /awaiting-turns` instead of `POST /turns`. The worker
takes its queue slot for it, adds the event `ready` with the number of the launch (`launch`, 1 for the first) and starts
nothing until the server authorizes that launch (`internal/cliworker/awaitstart.go`). A CLI that has to be launched again, because its
session was gone, says `ready` for launch 2 and waits again. A turn that gets no word within a minute ends and never ran.

| Route | What it does |
|---|---|
| `POST /turns/{id}/begin` `{launch, mark}` | Authorizes one launch and answers when it is decided: `204` when the process started, otherwise `not_awaiting`. Sent again for the same launch, it answers with that launch's outcome and launches nothing. |
| `POST /turns/{id}/allow` `{question, mark}` | Allows one question of this turn. The ordinary answer route refuses an Allow for such a turn. |
| `POST /turns/{id}/end` | Stops the turn, waits up to two seconds for it and answers `{known, over, launched, status}`. The id is remembered for an hour, also when the worker doesn't have the turn: from then on nothing is launched or allowed for it. |
| `GET /mark` | The worker's mark: a random name for this start of the worker and the time on its monotonic clock since then. `web_off` says that it runs these turns [without web tools](agent-safety.md#what-runs-without-a-question). |
| `GET /known-turns` | The turns the worker has and whether they are over, for a server that restarted. Ids only. |

The server asks for the `mark` first, then checks the work, and sends the mark with the authorization. The worker refuses a mark
older than two seconds, or one that another start of the worker gave. It checks that, and the stop, under the lock that starts
the process or claims the question, after every wait, so time spent on the way counts too.

Update the server and worker together. If the worker has no mark route or its mark lacks `web_off`, the server
refuses to start an unattended turn (`worker_outdated`). It also checks the mark when the owner answers a
question. Choosing **Allow** on a turn still running on an older worker stops that turn.
What the server does around these calls is in
[architecture.md](architecture.md#turns-that-start-without-their-owner).

Such a turn whose work has no files runs in `work/c<conversation>-apart`, not in `work/c<conversation>`, where an
earlier turn's `files/` can still hold copies of spaces the person no longer reads.

### The person's files in a turn

Before it starts a turn on a worker of the server, the server asks `internal/clifiles` to prepare the
conversation's working folder ([cli-files.md](cli-files.md)), puts a short note in the turn's prompt that says
where the files are (or that they are not there), and, when the turn is done, collects the folder and
saves the agent's changes into the person's files, as the owner naming the CLI. The summary reaches
the conversation as a `files` event before the turn's `done` ([api.md](api.md#files-saved-by-a-cli-turn)).

- A turn on a paired computer gets its folder from the node's own worker over the tunnel, and says so when the computer is offline or too old to serve it ([cli-files.md](cli-files.md)).
- A shared space the workspace's [agent policy](agent-policy.md#what-is-enforced) denies is left out of the folder, and removed from it at the next turn if it was copied before, on the server's worker and on a paired computer; what the agent changed in it is not saved, and a turn already running isn't recalled. A policy that can't be read prepares no files and removes the folder.
- The save runs even when the browser left, since the turn's end is seen by the server and not by the page.
- The folder is saved and removed when its conversation is archived, when the person has more than
  `-cli-files-per-person` folders (the oldest goes), and by a daily job (`cli.files.cleanup`, on the general
  scheduler, one per conversation with a folder) once it has been idle for 7 days. Account deletion
  removes the account's server-side worker homes. [Conversation expiry](#conversation-expiry) only
  removes the marked copy and individually identified transcripts.
- The limits are flags of the server: `-cli-files-max-files` (1 to 7000, default 5000),
  `-cli-files-max-bytes` (512MiB), `-cli-files-max-file` (100MiB, never over the knowledge base's
  file limit), `-cli-files-per-person` (1 to 50, default 3) and `-cli-files-seconds` (1 to 900, default 120),
  each also a `TASKTO_CLI_FILES_…` variable and a line of the config file.

### Permissions inside the turn

Turns run with the CLIs' permission prompts on, answered by the conversation's owner in the
web app, unless the owner turns them off for that conversation (the design is
[agent-safety.md](agent-safety.md#3-permission-prompts-unless-the-user-turns-them-off)).
The first version ran every turn with the checks bypassed; that is now only the
per-conversation `allow_all` setting.

- **Asking headless.** Each CLI runs our hook program, `taskto cli-approve`, before a tool
  runs. It asks the worker on the worker's approval socket, and the worker adds a
  `permission` event to the turn and waits for the owner's answer (20 minutes at most, then
  it denies):
  - Claude Code: `--permission-mode default`, with a `PermissionRequest` hook. It fires
    only for what Claude Code itself would ask about.
  - Codex: `approval_policy = "never"`, with a `PreToolUse` hook (`--dangerously-bypass-hook-trust`
    for the hooks file the worker writes).
  - Grok Build: `--permission-mode bypassPermissions`, with a `PreToolUse` hook that fails
    closed.
  For Codex and Grok, a small read-only policy in the worker lets reads in the working
  directory through without asking.
- **Whose question it is.** The worker knows the turn that asks by the CLI's session. Two running
  turns can have the same session: a turn that started without its owner and is still being
  stopped, and the owner's next one, which resumes it. The worker then never picks one, since the
  answer's check depends on the turn: it waits up to 10 seconds for one of them to end, and denies
  the call when both go on.
- **`allow_all`** (one conversation, the owner's choice, or that person's own
  [default for new chats](agent-safety.md#a-personal-default)): Claude Code runs with
  `bypassPermissions`, and the worker answers Codex's and Grok's hooks with "allow" at once.
- **Codex's sandbox** stays `workspace-write` where it works. In `container` mode it gets
  `danger-full-access`: the OS boundary is ours there, and Codex's own sandbox can't start
  inside a container. The hook still asks.
- **The OS boundary** is what limits a command the user allowed, so the worker never gives
  a CLI user anything to escalate with:
  - no sudo, and no setuid or setgid program in the image (the worker refuses to start if
    there is one);
  - no capabilities;
  - no supplementary groups;
  - `no_new_privs`, which the helper sets before it execs the CLI.

### Routines that wait for an answer

Only this mode, `container`, runs routines on a coding agent. In the others the routine's form says that the server
has no worker for it ([states](api.md#get-apiworkspacesworkspaceroutinescoding-agents)).

A [routine's turn](api.md#routines-on-a-coding-agent) runs while its owner may be away, so the server
marks it `unattended` and the worker treats its questions in another way:

- A question waits twice the usual time, 40 minutes, and all the time a turn waits is 60 minutes at most.
  At a deadline every open question is refused, the CLI is stopped and the turn ends as failed with
  `approval_expired`, instead of going on with the denial. An answer and the deadline are decided under
  one lock, so exactly one of them counts, and an answer after the deadline or a stop is refused.
- The time a turn waits doesn't count toward its time limit. `GET /turns/{id}` says since when it waits,
  the first deadline and how long it had waited before.
- What was asked is kept with the turn: `GET /turns/{id}` lists the open questions (at most 8, with the tool and its input), and after the deadline the ones that
  expired. The server shows them to the owner before they [continue the run](api.md#continuing-a-run-that-ended).
- A waiting turn keeps its slot, since its CLI is alive. So that it never keeps its owner's chats
  from running, unattended turns may hold all but one of a person's slots (two of three) and three quarters of
  the worker's (six of eight); one more waits for a slot like any turn. A worker set to one slot, for the person
  or in all, has none to spare: there a question waits the usual 20 minutes in all.

### Stopping and resuming

The spike's failure was a CLI outliving the sidecar and writing into a session the resumed
run also wrote to. The rules:

- **The worker's own restart stops every CLI.**
  - In `container` mode, the worker's first act is to kill every process owned by a CLI uid
    (walk `/proc`, match the uid range, `SIGKILL`), before it accepts a request. Nothing can
    be legitimately running then. Matching by uid can't hit an unrelated process the way a
    reused PID can. The range (`-uid-base` and up) is used only for CLI users, and the worker
    container runs nothing else: the worker itself is uid 0, outside it.
  - In `local` mode, the worker records each turn's process group with the leader's start
    time (`<home>/turns/<turn>.pid`). At start it kills only groups whose leader still has
    that start time.
- **A sidecar restart doesn't stop the CLI; it re-attaches.** The `cli_turn` tool is
  replay-safe and memoises a turn id (`api.memo`) before it calls the server. After a
  sidecar crash Pi Durable runs it again with the same id. The worker still has that turn,
  running or finished, and the tool reads its events on from the start. The CLI was never
  interrupted, so nothing runs twice.
- **A turn the worker no longer knows** (the worker or the whole server restarted) is
  resumed: the CLI session is resumed by id with "Your previous turn was interrupted by a
  restart. Continue the task: …", after the sweep above has stopped the old process. This
  can repeat a side effect of the interrupted turn (spike risk 4). The prompt says so, so
  the model checks before redoing work. The conversation shows it too: the turn's output
  starts with an "interrupted by a restart, resumed" marker, so the user sees why work may
  have run twice.
- **A routine's turn is never resumed.** That it may start is recorded before it does, so a turn the worker no longer
  knows ends the run with its effects unknown and nothing starts again
  ([api.md](api.md#routines-on-a-coding-agent)). When its owner continues that run, it is a new turn with an id of its own in the same CLI session.
- **Stop** (the conversation's stop button) aborts the tool, and the server asks the worker
  to stop that turn's process group (`TERM`, then `KILL` after 5 s).
- **Quit or Stop in the desktop app is a stop, not a restart**, once the person agreed that
  running work ends: the turn is settled as `stopped` and never resumed, also when the server
  hears of it only later ([paired-computers.md](paired-computers.md#a-turn-ended-on-the-computer)).
- **On a paired computer a restart resumes the turn only with proof** that nothing of it still
  runs: on Linux, and on Windows where the node can say that the earlier one is gone. On
  macOS, and with the desktop app on Windows, the turn ends as failed instead and the
  conversation says that the computer may have restarted.

### Sessions

The server records a session in `cli_sessions` with its conversation, account and
account generation. A session can resume only after the worker reports it and the
server saves its guidance receipt, including whether the turn was shared. OpenCode
reports the session only after writing the prompt. An interrupted write leaves a new
session unconfirmed. A change between private and shared chat, or an unconfirmed
session from an upgrade or interrupted turn, starts a fresh session with the visible
conversation history. This does not erase earlier sessions at the provider.

Migration 0335 prevents an older server from opening a database with these session
rules. To roll back, restore the matching pre-upgrade backup as described in the
[upgrade guide](install.md#upgrade-and-rollback).

- Claude Code and Grok take our id (`--session-id` / `-s`). The server generates a UUID and
  commits the row **before** it asks the worker to start the CLI.
- Codex names its thread itself, in `thread.started`, its first event, which comes before
  the model is called or a tool runs. The server commits the row when that event arrives,
  before it passes on any other event. A crash before it leaves nothing to resume and
  nothing done, so the next attempt starts a new thread.
- A session belongs to one account's config directory. A conversation whose CLI or account
  changes starts a new session with a **hand-off**: the earlier messages of the
  conversation (role and text, the newest that fit in 32 KB) go before the prompt, as in
  the spike. The sidecar passes them with the turn, and the server uses them only when it
  starts a new session.

### File mentions

A CLI may read a file that its prompt names as `@path`. Only the message being sent now keeps a
working `@`. In everything else that goes to
a CLI, whoever wrote it, an `@` that could name a file is written as `\@`: the hand-off, copied
messages, summaries, an attached conversation, the results of finished tool calls, the output of a CLI
that stopped, [a suggestion](api.md#suggesting-a-message), a message sent as `plain`, the end of a
background job with its output, and what [a connected assistant](mcp.md#asking-for-a-coding-cli) sends. The prompt
says that `\@` stands for a plain at sign, so addresses and code read correctly. An `@` after a letter,
a digit or a backslash stays as it is, as in an email address. Only the CLI's copy is written this way:
the conversation keeps its text, and other models get it as it is.

### Conversation expiry

When the server deletes a claimed conversation from Trash after the runtime purge, a
database trigger saves cleanup work before the folder and session rows disappear. Moving
to Trash and restoring create no cleanup jobs. Each job names the user and their permanent
CLI identity, workspace, conversation, worker or pairing, and either the copy key or the
session and account generation. No file paths, prompts, login details or transcripts go
into the queue. A completed paired turn and its approvals go too. If the node still owes
a stop confirmation, its turn row survives until that confirmation arrives.

The server checks the queue at startup and every five minutes, independently of the
runtime. A pass takes up to 32 jobs or two minutes, with 30 seconds per request and
20 seconds for the unprivileged helper. Each claim moves its retry time an hour ahead
before contacting the worker, so an outage or restart doesn't lose the job. Missing
files count as finished. The worker checks the server installation and boot, or the
paired account on a node, and refuses cleanup during a turn or file operation for that
conversation. A disabled owner, lost membership, pending account deletion or unavailable
worker delays cleanup; the membership and a paired computer's workspace grant are checked
again right before the request is sent. Account deletion drops these jobs with the user and has its own
server-side home removal. An offline or older paired computer needs to reconnect with
a compatible worker and a valid workspace grant. Unpairing ends remote cleanup.

The helper only removes the following data.

- The managed `files/` tree whose reserved `.taskto` marker matches the random key
  for this conversation. The marker is only written on a folder that preparation found
  empty or created, or on an unmarked folder the server names as this conversation's
  own because it holds copy rows for it; it is excluded from collection. A folder with
  files and no marker, or with another conversation's marker, is never taken over: when
  the server has no rows for the conversation the worker sets the folder aside as
  `files.unowned-<random>` beside it and prepares a fresh one, and when the server does
  have rows the preparation is refused (`files_foreign`) and the folder is left as it
  is. Expiry discards any remaining unsaved changes in this copy. It never saves
  back to Files & Docs. The surrounding working directory and its other files stay in place.
- A regular, singly linked Claude Code `projects/<project>/<uuid>.jsonl` or Codex
  `sessions/YYYY/MM/DD/rollout-<timestamp>-<uuid>.jsonl` file in the recorded slot.
  The session UUID and working directory must also match the Claude message or Codex
  session metadata. Session IDs replaced during a hand-off are tracked from this
  upgrade onward. A changed account generation or a conflicting session assignment
  prevents cleanup. A Claude Code lookup opens the exact `<uuid>.jsonl` name in each
  project folder without listing it. A Codex lookup inspects up to 100,000 entries in a
  directory and 1,000,000 in all, and reads at most the first 2 MiB of a candidate, with
  a 1 MiB line limit. An unsafe candidate (a link, a hard link or another file kind), an
  unreadable or over-limit directory and an exhausted budget are skipped, never
  unlinked, counted in a warning in the worker's log and then the walk goes on to the
  next candidate; a finished walk is the final answer, so a job doesn't retry forever.

This leaves unmarked legacy folders, moved or unrecognized files, older sessions whose
IDs were already lost, Grok and OpenCode stores, CLI indexes, caches, settings and
credentials alone. Backups and copies outside TaskTo's managed storage keep their own
retention. A remote acknowledgement cannot prove that an independently controlled
computer erased its data.

### The working folder's ops

A conversation's CLI can work on plain copies of the person's files. The worker only keeps and moves
them: what goes in and what is saved is the server's decision. They live in
`work/c<conversation>/files/` of the owner's home, next to the conversation's working directory, which
stays the CLI's own. Three helper ops, each run as the owner's Unix user like every other op, and the
same three methods on the worker (`FilesPut`, `FilesCollect` and `FilesRemove`; local mode runs them in
the process, over `<data>/cli/h<home>/`), with routes on the worker's socket (`POST
/files/{user}/{conversation}/put`, `POST …/collect` and `DELETE /files/{user}/{conversation}`) and the
same methods in `Remote`. A paired computer's node serves the same three routes on its own worker (the folder is
`files/` of the conversation's directory there, held open by the node while the helper runs, `HeldDir`), and `Remote` for a node is the strict client of them ([cli-files.md](cli-files.md)).

- **`filesput`**: its input is a line with the paths to remove, then a tar stream of regular files
  (each named `f/<path>`). It creates `files/` (mode 700) if it is missing, removes each listed path, and
  writes each file at its path, replacing whatever is there. It answers with the path, size, SHA-256 and
  modification time of every file it wrote, which the caller keeps as the manifest. Each file's time
  is set two seconds in the past, so an edit that follows at once still changes it, and the time filter
  of `filescollect` can't take a same-size edit for no change.
- **`filescollect`**: its input is the manifest (path, size, SHA-256, optionally the time). It walks
  `files/` and streams back a tar of the files that differ from the manifest (the size and time first,
  when the manifest has the time, then the SHA-256) or are new, and ends with one entry, `r`, a JSON
  report: the manifest's paths that are gone, and the entries it skipped with a reason: `link`,
  `not_regular` (a device, pipe or socket), `hard_linked`, `too_large`, `over_count`, `over_total`,
  `unreadable` or `bad_name` (a name the knowledge base refuses). A stream with no report entry didn't
  finish. A `files/` that can't be read at all (its mode changed after it was opened) is
  `files_missing` and no stream, never a report that every path is gone. The size and time test is a
  fast path only: an agent can set a file's size and time to the manifest's so that its own edit isn't
  found, and then that edit isn't saved, but it can never change the person's version, which only the
  server writes. `ReadCollected` reads such a stream and checks it again (names, a path once, regular files
  only, counts and bytes as read; the report's paths and reasons against the closed lists, no path
  both sent and reported, and nothing after the report).
- **`filesremove`**: removes `files/` and nothing else of the conversation's directory (a link in place
  of it is removed, never its target). With nothing to remove it answers `files_missing`, which
  `FilesRemove` returns as `false`.

The caller passes the limits, which the helper and the worker check (`FileLimits`: files 5,000, bytes
512 MiB, one file 100 MiB, 2 minutes; `DefaultFileLimits`). The time is the worker's: it kills the
helper when it runs out and answers `files_timeout`. Bytes are counted as they are read, never taken
from a size. The most files a call may allow is 7,000, so that the reply of `filesput` (a path, size,
SHA-256 and time for each, at most 1,024 bytes of path) always fits in the 16 MiB it is read from. The
worker answers with codes the server translates: `files_missing`, `files_invalid`, `files_limit` and
`files_timeout`.

What keeps them inside the folder:

- The helper runs as the owner's Unix user, so another user's home isn't reachable. It opens the
  home, then `work`, `c<conversation>` and `files` one level at a time, each checked as a real directory
  and the same one that was opened (so a link planted by the CLI in place of any of them is refused, not
  followed), and reaches everything below through that `os.Root`. A `files` that is missing or isn't a
  directory is `files_missing`, never "everything is gone".
- Every path is checked again with the knowledge base's rules (`access.CheckName`, its length, depth and
  name limits, valid UTF-8): no `..`, absolute path, `.git` or managed folder.
- `filesput` takes regular-file entries only, removes whatever is at a path first (a link, a file or a
  folder), and creates the file with `O_EXCL|O_NOFOLLOW`, mode 600, in folders of mode 700. A removal
  never goes through a link.
- `filescollect` never follows a link and never reads one's target; it doesn't open a device, pipe or
  socket (the type is read first, and opening is `O_NONBLOCK|O_NOFOLLOW` followed by an `fstat` that must
  agree), skips a file with more than one hard link (it could be a file outside `files/`, such as the
  login), and keeps the manifest's paths under a skipped entry out of `gone`. Past the file limit it stops
  and reports `truncated` with no `gone` at all, so no file is taken as removed because it wasn't reached.

### The pre-check op

A [routine's check command](api.md#routine-guardrails) is the one place a person's own shell command runs
on the worker, so it goes through the same door as a CLI turn and never through the server's process.
`Worker.Precheck` (and `Remote.Precheck`, over `POST /precheck/{user}` on the worker's socket) resolves
the owner's account, is admitted like any helper run (so removing the account stops it), and starts
`taskto cli-helper` with the `precheck` op as the owner's Unix user. A worker that has no Unix user per
person (`local`, `local-unsafe`: the helper would be the server's own user) refuses the op with
`ErrPrecheckUnsupported` before it starts anything, and so does the server's adapter outside
`container` mode. The helper refuses root, sets `no_new_privs`, makes the owner's home, and runs
`/bin/sh -c <command>` there with stdin closed and an environment of exactly `PATH`, `HOME`, `LANG` and
`TMPDIR`. The command stays in the helper's own process group, which the worker kills when the
command ends (so a process it left in the background goes too), on cancellation, on the backstop and
when the account is removed, like any other helper run; after 30 seconds the helper writes its
result (`timed_out`) and ends the group itself (the helper watches its parent like any other). It keeps the first 8 KiB of the output and writes one JSON line: `exit`, `output`,
`truncated`, `timed_out`. Exit status and output are the command's own; a helper that fails is an error,
never an exit status, so a command's `exit 2` can't be mistaken for one. The command is 1 to 1000
characters, valid UTF-8, with no control character but a line break or a tab. A strict `Remote` (the
client of a paired computer's node) answers `ErrPrecheckUnsupported`: the node serves no such route, so a
check never runs on a person's computer and the routine runs without it.

### The occupancy op

`GET /occupancy` on the worker's socket answers the operator's load view
([docs/api.md](api.md#get-apiworkspacesworkspacecapacityload)) in container mode: `running` and `waiting`
turns, `max_turns`, `max_per_user` and `busiest_person`, the most turns one person has running. They are
counts and nothing else, never an id, name or path. The route has no authentication of its own: like every
route of the worker it is served only on the owner-only socket, so reaching it takes the server's identity.
The browsers' side is `GET /browser/occupancy` (`running` and `max`). The server's clients
(`Remote.Occupancy`, `browser.Remote.Occupancy`) wait one second, read at most 1 KiB, refuse a reply with a field missing, null or added, a count that isn't a
whole non-negative number, or anything after the object, and report any failure as unavailable (`null` on the load route),
never as zero.

## Logins

Each CLI's own login command, run by the worker as the user, in the user's config directory.
The UI shows what the command prints.

| CLI | Command | The UI shows | The user | Stored by the CLI in |
|---|---|---|---|---|
| Claude Code | `claude auth login --claudeai` | the sign-in URL it prints | opens it, signs in, pastes the code back; the server writes it to the command's stdin | `CLAUDE_CONFIG_DIR/.credentials.json` (Linux); the Keychain on macOS |
| Codex | `codex login --device-auth` | the URL and one-time code | opens the URL elsewhere, enters the code; the command polls until done | `CODEX_HOME/auth.json` |
| Grok Build | `grok login --device-auth` | the URL and one-time code | the same | `GROK_HOME/auth.json` |
| Antigravity | `agy acp --login` | Google's sign-in URL | opens it, signs in, pastes the code back (letters and digits only) | the CLI's own store, with `HOME` set to the account's folder under the user's worker directory |

- A login is a short-lived job in the worker:
  - it is `starting`, then `waiting` (with the URL, the code, and whether a code must be
    pasted), then `connected`, `failed` or `expired`;
  - it is cancelled after 15 minutes or by the user;
  - there is one at a time per user and CLI.
  A login that ends `failed` or `expired` says why with a word of a closed list
  ([api.md](api.md#post-apimecli-accountsaccountlogin)); the web app never shows the CLI's words. On a paired computer the person can also
  finish it there with `taskto node login`
  ([paired-computers.md](paired-computers.md#signing-in-on-the-computer-itself)), and in local mode
  with `taskto cli-login` ([below](#signing-in-from-the-command-line-in-local-mode)).
  The server keeps no copy of the credentials. They stay in the user's home, readable by
  that user's processes only, which is risk 3 of the spike accepted: the login is the
  user's own.
- Only the CLI's own interactive login is used, never a command that prints a token for us
  to read off the screen (`claude setup-token`). The credentials are written by the CLI,
  into the user's home, and refreshed by the CLI.
- The URL and code are parsed from the command's output. The URL is the first `https://` URL
  on the CLI's known sign-in host (`claude.ai` / `claude.com` / `anthropic.com`,
  `auth.openai.com`, `auth.x.ai` / `accounts.x.ai`), so a docs or changelog link the CLI
  prints doesn't win. The code is shaped like `XXXX-XXXX`. If no URL is on a known host,
  the first `https://` URL is shown as text with a warning, not as a button.
- **Status** comes from the CLI: `claude auth status --json` (`loggedIn`, `authMethod`),
  `codex login status` (its exit code and text), and for Grok whether `GROK_HOME/auth.json`
  exists, checked by the helper as the user. The server keeps the result in `cli_accounts`
  (below) and never the token.
- **Logout** runs `claude auth logout`, `codex logout` or `grok logout`, then deletes the
  account's sessions. Their files go with the config directory when the user disconnects. Before
  anything goes, the account is closed to new turns, sign-ins and checks (`ErrRemoving`, `409`,
  `cli_account_removing` in the server's API), and what runs on it is stopped and waited for:
  its turns (a CLI that kept running would hold the login it started with and write its session
  back into the directory), its sign-ins, its helper requests (cancelled, not waited out) and the
  process groups they started. Only this account: the user's other accounts, their other CLIs and
  other users go on, and nothing is marked, so the account works again once it is over. If
  something is still running after the wait, nothing is removed (`ErrBusy`, `409`,
  `cli_account_busy`) and the disconnect can be tried again. Removals that cover an account in
  common run one after the other (a disconnect, a second one, a `Forget` of the user): the helper
  requests of one, the sign-out and the removal of the files, never overlap another's. A caller
  that has already given up (its context ended) starts none.
- <a id="accounts-and-their-homes"></a>**Accounts and their homes.** A user number names an account only within one history of the
  server's database: a restore of the server's data goes back in it and gives the numbers after
  the backup again, while the worker's directory (the `cli-homes` volume in container mode) is not
  part of the backup. So the worker keys nothing by a user number. Each account has an identity
  that never changes and is never given to another (`users.cli_identity`, 128 random bits, set
  when the account is made), and every user-scoped request to the worker carries it, with the
  server's boot (a random value taken at each start), in `X-Taskto-Identity` and `X-Taskto-Boot`.
  - The first time the worker sees an identity, it gives it a **home number** from a counter that
    only goes up (`.worker/next-home`), and records the two together
    (`.worker/accounts/<identity>.json`, with the user number for logs and the boot). The counter
    is moved on, and the record written, each as a new file synced and renamed into a synced
    directory, before anything of the account's is made: a crash in between skips a number,
    never gives one twice. A record whose directory sync failed may already be visible, and the
    worker doesn't use it until a sync of that directory succeeds: every use of the account
    retries the sync first and fails with its error while it still fails. A restart forgets
    what was in memory, so the first record a new process reads from disk waits for a successful
    sync of the accounts directory too (a directory that doesn't exist has no records to wait
    for); the worker doesn't start, and a request fails, while that sync fails.
  - What a start sweeps up (the directories a removal detached, the homes an earlier worker was
    making, the records of CLIs it left running) it finds by reading the worker's own
    directories by their literal paths, never by a pattern made from the configured root: a root
    with `[`, `*` or `?` in its name is swept like any other. A directory that can't be read
    stops the start with its error; one that doesn't exist is empty.
  - The home is `h<home>` under the layout's root; with isolation its Unix user is `-uid-base`
    plus the home number. So everything an account leaves behind (files, temporary files,
    sockets, processes) belongs to a home and a uid no other account is ever given, and a request
    of an account that is gone, however late, can only reach that account's own home.
  - The identity is never in a path, and never reaches a CLI: not its environment, its arguments,
    its working directory or a file in its home. The helper is told the home number only.
  - What the worker holds in memory (sign-ins, turns, permission questions, the agent browsers and
    their refusals) is keyed by identity too, and a turn is found, read and stopped only for the
    account that started it: the worker's API answers none of another account's, the number's
    earlier owner's included.
  - Home numbers start at 2^30: a worker from before homes accepted user numbers below 2^30 only,
    so under the same `-uid-base` no home's uid is one an older worker used. There are 2^30 of
    them (about a billion accounts per worker volume). When they run out the worker refuses new
    accounts (`ErrFull`, `503` with the code `full` over the worker's API, an internal error in the
    server's) and every existing one goes on. An operator near that point (the counter in
    `.worker/next-home` near 2147483648) starts a fresh worker volume: everyone then signs in to
    their CLIs once more. `-uid-base` must leave room for every home below the 32-bit `nobody`:
    the worker refuses to start with one below 65536 or above 2147483646.
- **The volume.** A home number, and so a uid, is never given twice on a volume:
  - one worker per volume: the worker takes an exclusive lock on it (`.worker/lock`, a `flock`
    held while it runs) once it has made its own directories, before it reads the counter or a
    record, sweeps processes, writes anything else or opens a socket. A second worker on the same
    volume doesn't start, and leaves the first's sockets alone;
  - at every start the counter is checked against everything on the volume that names a home:
    the records, the homes' directories and the trash. A counter that is missing, damaged, out of
    its range (below 2^30 or above 2^31) or behind (a partial restore of the volume, say) is moved past the highest home, with a warning;
    two records with the same home stop the worker, which says to start it on a new volume. The
    worker then keeps the highest number it has given in memory, with every home the volume has
    (a record, retired or not, or a directory): a counter file lost or put back while it runs
    never sends it lower, and none of those homes is given again, whatever the file says;
  - with isolation, the UID base is the volume's: pinned the first time (`.worker/uid-base`), and
    each record keeps its uid (every home is given in one place, so each record that has a home
    has it, one a census brings back included). A worker started with another `-uid-base` doesn't
    start (it would give a home's uid to another home), nor does one on a volume with homes whose
    base nothing can rebuild (no pin, no record with a uid); changing the base means a new volume;
  - with isolation, a directory from before homes (`u<n>`, which stays, its old Unix user's,
    until the first census removes it) must not belong to a uid the base gives a home: at every
    start the worker compares the owners of those directories with its homes' uids and doesn't
    start if one would be a new account's, which would reach the old one's files. Under the same
    `-uid-base` they never are (old uids are below base + 2^30). Upgrading with another
    `-uid-base` needs a new, empty worker volume;
  - with isolation, a new home is made whole under a temporary name (`.new-h<home>-…`), owned by
    its Unix user, and renamed into place: a stop or a failed `chown` in between leaves a
    temporary directory the next start removes, never a home of the wrong owner;
  - the worker's own directories are made with each new one's parent synced, before anything is
    recorded in them.
- **Server boots.** The worker orders the servers' boots by itself, never by a clock: a boot's
  census takes the next number of a counter that only goes up as it arrives, before it waits for
  the lock censuses and deletions share, and the boot is registered with it when that census is
  applied (`.worker/boot-seq`, moved on durably after the history has it). A boot with a higher number is a later
  server: of two censuses, the one that arrived first is the earlier, whichever runs first. A
  census whose registration failed keeps its number, so its retry, after a later boot registered,
  is still the earlier one (`ErrStaleBoot`).
  The order is on the worker's volume, so a restore of the server's data can't take it back, and a
  clock stepped back changes nothing. Only a census registers a boot: no other request does, so a
  delayed request of an earlier server can't make its boot the latest. Every account record keeps
  the number of the latest boot when it was made and, once retired, when that was. Then:
  - a census from a boot registered before the latest is ignored (`ErrStaleBoot`, `409`,
    `stale_boot`); a boot the worker hasn't registered is the latest from its census on (so the
    first census of a server registers it, whatever its clock says);
  - a census retires only accounts made before it was registered, apart from those its own
    server made: an account made since (by a later server, before its census reached the worker)
    is kept, so an earlier server's census, a retry or a delayed one, never retires it;
  - a census takes back only retirements made before it was registered: a deletion since (a purge
    running now) stays;
  - a deletion (`Forget`, and the agent browsers' purge in the worker, `FenceDeletion`) is taken
    only from the latest registered boot, and retires the account before it stops or removes
    anything. The server sends its boot with every deletion, the purge's too. Before the volume's
    first census a deletion waits for it (`ErrCensusNeeded`, `409`, `census_needed`) and writes
    nothing: the purge keeps its step and tries again after the server's census, which the server
    sends at its start and tries again until it is taken. So a deletion never leaves a record on a
    volume no installation has pinned yet, and a census can't take back a retirement made before
    any boot was registered;
  - the whole history of boots is kept, never cut (`.worker/boots.json`, the latest last, written
    whole by a rename; a boot is a few dozen bytes), with a copy of the latest
    (`.worker/latest-boot`, written after it). So a boot the worker can't place is a server it
    never heard from, a later one, and an earlier server's census or deletion is always refused as
    stale. A copy of the latest that is gone or behind the history (a stop between the two
    writes) is written again from the history. A registration that wrote the history and then
    failed on the counter or the copy is finished by the same boot's next census, and by a
    deletion from it, before either goes on: each reads both files, writes what is behind and
    fails, to be tried again, if it can't. So a boot whose counter is still the earlier one's never
    counts as registered, and a later rollback of the history and the copy to the earlier boot
    finds the counter ahead of them (authority lost);
  - a census that reached the worker before a later boot's registration committed, and was not
    registered itself (its write failed, or it still waited for the census lock), can never
    become the latest boot, also after the worker restarts: the history entry that registers the
    later boot, in the same whole write, names those boots as `barred`, the worker refuses them
    as stale and the deletion fence never admits them. The list is covered by the history's sum
    (a history that never barred a boot is written as before), each name must be a boot, once,
    and not a registered one, it never forgets a bar: it holds 64 at most, and a registration
    that would bar more is refused (`ErrTooManyBarredBoots`, answered `409` with the code
    `too_many_barred_boots` on the worker's API, so that no barred boot can ever become the
    latest) until an operator hands the worker over to the current server, which
    takes no new bar, and an operator's handover to a barred boot lifts its bar. A failed census with no later boot registered since is not barred and
    can be retried, also after a restart, since what would record it is the write that failed;
  - the history carries its count and the sha256 of its entries, and each entry must be a boot,
    once, with numbers in increasing order; the counter must be a number in range. If the history
    is lost, damaged or not whole, the counter is damaged, the counter is ahead of the
    history (a restore of the history to an earlier time), the history doesn't reach as far as its
    accounts' records, or its copy of the latest isn't one of it, the worker can't tell the current
    server from an earlier one still trying: it enters the **authority-lost** state below;
  - one server runs on a data directory (its lock), and a restore takes that lock too, so an
    earlier server's census can come after a later one's only if it was in flight when its server
    stopped. A census, a deletion or a browser purge whose caller has gone (its connection closed)
    does nothing and registers nothing: that is checked once it has the lock, and again before
    each retirement, so a dead server's queued census never retires anything;
  - once a census has recorded an account's retirement, it stops what runs for the account even if
    its caller goes meanwhile: retired and stopped are one step, so a retry never finds an account
    retired with its work still running;
  - censuses and deletions run one at a time, so no boot is registered between a decision and
    what it decides. The server stops trying a census the worker calls stale (a later server has
    spoken to the worker), and logs it.
- <a id="one-installation"></a>**One installation per worker volume.** A boot order can't tell
  apart two servers that run at the same time, and the data directory's lock only keeps two servers
  off one data directory: two servers of separate data directories (a move to a new host while the
  old one still runs, a second install) could both reach one worker. So the worker's volume belongs
  to one taskto **installation**: a random id made once with the server's database
  (`cli_installation`, migration 0062), which a restore of the same data keeps and another data
  directory doesn't share, sent with every census and every account (`X-Taskto-Installation`).
  The first census, or the first account given a home if one comes before it, pins the volume to
  it, durably (`.worker/installation`), and each account's record keeps its installation. In the
  authority-lost state nothing but the operator's handover writes the binding: a new account is
  refused then (`authority_lost`), and the accounts the worker has go on. From
  then on a census, a deletion, a browser purge or a new account of another installation is
  refused (`other_installation`, `409`) and registers nothing, and no census ever retires another
  installation's account; other work for the accounts the worker has goes on. A volume that has
  boots, accounts or homes and lost its binding is some installation's, and the worker can't tell
  whose: that is the authority-lost state below, and the handover must name the installation. The boot order then only tells apart the boots of one installation, which one server
  holds at a time (a dying server's request in flight is a caller that has gone, and does nothing).
  Never run two copies of one data directory against one worker: they are one installation to it.
  Moving the volume to another installation (a cutover to a new data directory) is the operator's
  handover below, with `-installation`: Server admin → Updates and backups shows it, with the command, when the
  worker's volume is another installation's.
- <a id="authority-lost"></a>**Authority lost.** A worker in this state (in container mode; the
  reason is in its log, at every start, and in `.worker/authority-lost`) refuses every census and
  every deletion, the agent browsers' purge too (`authority_lost`, `409`): nothing is retired or
  removed, so neither an earlier server nor a later one can retire what the other keeps. Account
  deletions and the tidying of what a restore left wait; everything else goes on (sign-ins, turns,
  browsers of accounts the worker has). The state outlives a start of the worker, and no server
  can end it, the first that sends a census included. An operator ends it by handing the worker
  over to the current server:
  1. Stop every other server that may still talk to this worker (a server a restore replaced, an
     older install during a move): from then on the worker takes censuses and deletions from the
     server it is handed to only, and a boot it can't place is taken for a later server.
  2. Find the current server's boot and installation: Server admin → Updates and backups shows them, with the
     command, to the server's operators while the worker needs handing over, and the server logs
     them at every start (`this server's boot and installation, for the CLI worker`).
  3. Stop the worker, hand it over on its volume, and start it again:

     ```sh
     docker compose stop cli-worker
     docker compose --profile cli run --rm --no-deps cli-worker trust-server -homes /homes -boot <boot> -installation <installation>
     docker compose start cli-worker
     ```

     Always name the current server's installation: the handover pins the volume to it, which
     moves the volume when it was another installation's (a cutover to a new data directory),
     sets it again when the volume lost its binding (the handover refuses to run without it then),
     and changes nothing when it is already the volume's. While the authority is lost the worker
     takes no new account either, so nothing but the handover pins the volume.

     The handover makes the counter again from the history and the records, and reports success
     only once it has read back what it wrote as a starting worker would, and that worker would
     trust it. The worker's deletions
     and censuses from that server go through again; the server's next
     census (at its next start, or the one it tries again by itself) tidies what waited. The boot
     is the server's process's: if the server starts again before the handover, use its new one.

  In local mode the worker runs in the server's process, on the server's data directory, which
  one server holds at a time: there is no earlier server to tell apart, so a lost history is set
  again by the server's next census, and the state never applies.
- **Retired accounts.** An account that is gone (`Forget`, `Reconcile`) is **retired**: its record
  says so, durably, and keeps its home number, so the number is never given again. Every request
  for a retired identity is refused (`ErrForgotten`, `410 Gone` with the code `forgotten` over the
  worker's API, `cli_account_forgotten` in the server's): turns, sign-ins, status checks, helper
  requests and every agent-browser operation, an open browser's state and tabs too. What the worker
  still holds of it (a removal that failed before it dropped it) is refused too: its turns' state
  and events, its sign-ins, its permission questions. None makes its home again. A retirement is taken back only by a census that names the identity as live (a
  restore brought the account back) and was read after it; the account then finds its home as it
  was left, which a removal has usually emptied.
- **Before the first census.** A request that comes before this server's first census reaches the
  worker is served for its own identity only: the worker's record of it, or a new home it is
  given now. It can never be handed another account's home, whatever its number, so nothing waits
  for the census.
- **Removing an account's home** (`Forget`, `Reconcile`) closes everything of the account's to new
  starts, then, in order:
  - stops its agent browsers and waits for them (the profile is in the home);
  - stops what runs for it and waits for it: its turns (the ones waiting for a place too), its
    sign-ins, its helper requests and the process groups those started. In container mode it then
    kills every process of its Unix user and waits until none is left (five seconds at most: a
    removal that doesn't finish is tried again), one a CLI detached into a group or session of
    its own too. The browser processes are included;
  - takes the home away from its path at once, into the worker's own `.worker/trash/`, where no
    user can reach it. In container mode it first makes the directory the worker's (`CAP_CHOWN`),
    since moving a directory writes its `..`;
  - deletes it there as the worker: each directory is taken over before it is read, so a
    read-only part is no obstacle, and a link is removed, never followed;
  - drops what the worker remembers of the account: its sign-ins, and its finished turns with the
    permission questions those held.

  If something doesn't end in time, nothing more is removed (`ErrBusy`), and the removal can be
  tried again; the account stays retired meanwhile. A process a CLI detached is not tracked in
  local mode, which has no Unix user per person.

  The processes of a Unix user are ended through a pidfd: the uid is read while the reference is
  held, and the signal goes through it, so a pid given again to another process is never
  signalled. There is no fallback to a signal by pid: a worker that isolates accounts checks at
  start that pidfds work (Linux 5.3) and doesn't start without them. A thread group's leader that
  exited while other threads of its run still counts as running. The start-up sweep of every CLI
  user's processes works the same way, and a worker whose sweep couldn't look at every process
  doesn't start. Only a full look at the processes counts as "none left": one that can't be made,
  or a process whose state can't be read, fails the removal.

  While a removal runs, no helper is made for the account, and a live view's connection is a
  request of the account's from its first step to its close: a removal cancels it and waits for
  it, like a status check, and a cancel that comes as the connection is handed out still closes
  it. The testing profile's cleanup is such a request too. A browser start that raced the removal
  finds the account retired (or its gate closed) and starts nothing; one that got through before
  is stopped with the others, and its processes are its home's uid, which the removal kills. A
  deleted account's purge names the account its steps are for (its identity, kept with the steps
  when the purge began, `purge_cleanups.cli_identity`), so its steps act on that account's home
  only, never on the home of an account a restore gave the number to meanwhile. A caller that has
  given up does nothing.
- **Forget** (`POST /forget` on the worker's API, `Worker.Forget`) is for a deleted account. It
  first retires the identity, then removes its home as above. If that fails, the purge tries again
  (it gives each attempt two minutes), and the account stays retired. A purge's own browser step
  (`browser-purge`) runs under the account's gate. It is done when the home is already gone.
- **Reconcile** (`POST /reconcile` on the worker's API, `Worker.Reconcile`) is tidying up, not what
  keeps accounts apart. At every start the server sends the worker a census: each live account's
  number and identity, its boot, and when it read them (`Service.StartReconcile`, retried in the
  background until it succeeds, with a warning at the first failure and every tenth). The worker
  then:
  - takes back the retirement of a live account made before the census was read;
  - keeps an account the census doesn't name if this server made it since it read its database
    (the record's boot is the census's);
  - retires every other account it has a record of and removes its home as above;
  - removes the directories a worker from before homes made (`u<number>`), in container mode: nothing
    can tell an upgrade from a restore made by any version, so they are never handed to anyone
    ([install.md](install.md#upgrading-to-account-homes)). In local mode the first account of a
    number to make a request adopts its old directory instead (below);
  - deletes what an earlier removal left in its trash, and takes back the agent browsers' refusals
    of the live accounts.

  An account a census retires may have work the worker admitted before (a first turn, a sign-in,
  a browser) whose helper hasn't made its home yet: the census closes its gate and stops that work
  whether or not the home is there, so nothing makes the home afterwards. Only an account whose
  removal completed once since its retirement (`cleaned` in its record, written after the stop and
  the removal) and whose home is gone is left alone. A retirement alone never counts: a browsers'
  purge records one without stopping the CLIs' work.

  A home that can't be removed yet (a process of it doesn't end in time) is kept, its account
  retired, and the answer is `ErrIncomplete` (`409`, `incomplete`): the server tries again later.
- **Local mode's directories from before homes.** A local install's directories are in its data
  directory, so a backup brings back the ones that go with its database. The first request of an
  account whose number has a `u<number>` directory moves it to the account's new home, once: the
  record says a move is due before the rename and stops saying so after it, so a stop in between
  is finished by the next request, and a later account of the number finds nothing to adopt. A
  local install keeps its CLI sign-ins, working files and browser profiles. A conversation's
  working directory moves too, and Claude Code finds a session by it: the next turn may start a
  new session with the conversation so far rather than resume the one from before.
- **Outages.** While the worker can't be reached, at a start or later, the server's API answers
  `cli_worker_not_ready` (`503`) first: before it says whether a CLI is installed, in the settings'
  list, a sign-in and its check, a turn (before its stream starts, and before a resumed turn says
  it resumes) and a turn's stop. The agent browser's routes, the live view's handshake and the
  agent's browser tools give the same answer, with its code, and a CLI turn's tool calls through
  `/cli-mcp` say it in the error they return (`(code: cli_worker_not_ready)`).

Table `cli_accounts`, one row per user, CLI and account (a user may connect several per CLI,
[account-switching.md](account-switching.md)):

- the state: `connected`, `reconnect` or `disconnected`;
- the auth method and plan the CLI reports;
- the last usage limits, as JSON, and when they were read;
- created and updated.

API, all under `/api/me/cli-accounts`, for the signed-in user only, like `/api/me/providers`:

- `GET`;
- `POST /{cli}/login`, `POST /{cli}/login/code`, `GET /{cli}/login`, `DELETE /{cli}/login`;
- `DELETE /{cli}`.

Every route has a test that another user can't see, start, answer or cancel it.

When a usage limit, or a switch at the start of a turn, moves a conversation to another CLI, the
server writes the conversation's model (`cli-<name>`). The write is guarded by the model revision
([api.md](api.md#conversations)) that the `cli_turn` tool read at the start of the turn, before any
other step, and sends as `model_revision` (a request without it is `400`; a tool that runs again
keeps the value it first read, and the turn that goes on after a sign-in reads it again). Before
the replacement CLI starts, the server compares that revision with the runtime's, and a mention
that changed the model meanwhile (the same model or another) makes the switch refuse: no
replacement starts, the model is left as the mention set it, and the turn ends with the limit as
it did. The write itself carries the revision too, so a mention that lands between the check and
the write refuses it, the replacement turn is stopped, and the model stays unchanged. The model is
written after the replacement started, never before, so a replacement that fails to start leaves
the model alone. The comparison before the start is made for a switch to another account of the same
CLI too, although that switch writes no model. Each accepted write returns the next revision, which
the chain uses for its next switch, and the server keeps it (`cli_model_writes`, one row for each
write that completed, never for one that failed or was refused, removed with the conversation). A
turn reattached after a restart takes up the revision from those rows, never from the existence of a
replacement turn: a replacement on another CLI whose model write did not complete (the server
stopped between its start and the write, or the write failed) has no row, so when it is found the
server compares the revision again before it releases its result, and if a mention changed the model
meanwhile the replacement is stopped and the turn fails, and a chain is never refused by its own
completed writes.

A call the previous sidecar had already started when the agent runtime was updated has no revision
remembered, and the current one is not the one the turn began on, so the tool sends `-1`, which no
model has: every switch of that call is refused until the person sends the message again. The tool
remembers a round's revision before the round's turn, so a restart between the two is never taken
for such a call.

## OpenCode accounts

A person with no OpenCode account runs on OpenCode's free models, with no key: the first OpenCode
turn makes a `free` account in slot 1, an empty slot with no credential, where OpenCode uses the
free models its service offers to anyone ([api.md](api.md#opencode-accounts)). The worker treats it
as any other slot. The free models are where a new chat starts only while nothing is connected: an
operator's provider, a coding agent with an account, and an AI service of the workspace or the person all come
before them ([the default model](api.md#the-default-model)). With a key of the person's own, OpenCode is a connected coding
agent like the others. A workspace whose agent policy denies personal
sign-ins refuses the free models too, from the first message on
([agent-policy.md](agent-policy.md#where-the-model-rules-are-enforced)). On a server with nothing else, its people
then have no agent until an admin connects an AI service, and the chat says so.

OpenCode is connected by importing an API key, not by a sign-in. One account is one slot: its
own directory under the user's home (`config/opencode`, `config/opencode-2` and so on), set as
OpenCode's XDG roots, so the credential and everything else it keeps stay in that slot
([account-switching.md](account-switching.md)). The routes are `POST …/{account}/key`,
`POST …/{account}/check` and `DELETE …/{account}` ([api.md](api.md#opencode-accounts)), for the
signed-in user only.

- **The key** goes through the helper to `opencode auth import --standalone`, once, on stdin.
  It is never in an argument, environment, event, log, audit row, response or error.
- **No replay.** When the worker can't say whether the import happened (the CLI failed, or the
  answer was lost on the socket, which the server's remote client detects and sends once), the
  worker or its client answers `import_unconfirmed` and the server
  `502`s with `cli_opencode_import_unconfirmed`. Nothing resends it. The person can check the
  account, which asks OpenCode for the slot's credentials (`opencode auth list`; it can't say
  which key it holds), or disconnect it and import again. A check that finds a credential makes
  the account connected even when the import was `502`.
- **Status and an invalid import** never make an account in the worker or a row in the
  server's database.
- **Disconnect** is `Worker.RemoveOpenCodeSlot` (`DELETE /opencode/{user}?slot=` on the
  worker's socket): the removal's gate of one slot (new work is refused with `ErrRemoving`),
  what runs on it stopped and waited for, then the helper's `reset` of the slot's directory, which says whether it existed
  (`DELETE /opencode/{user}?slot=` answers `{"removed": true|false}`, what the server records), which recreates nothing of
  another CLI's directories (so a broken one of theirs can't leave a half-done disconnect).
  The generic `POST /logout` still refuses OpenCode. The server holds the account's lock from
  the worker call to its own change, so an import's row can't land after a disconnect that ran
  in between.
- **A known limit of a rare double fault.** The worker removes the slot first, then the server
  deletes the row and records `cli_account_disconnected` in one transaction. If the audit write
  fails, the server restarts, or the worker's reply is lost after the removal, the person's retry
  finishes the removal and answers `204`, but when the slot had no row it may record no event:
  the retry finds nothing left to remove. The server keeps the evidence only in memory and writes
  no durable pending record, so a failure of that kind can lose the event, never the removal.
- **A runnable engine, for its owner only.** `Worker.Available(opencode)` is true with the
  binary, and a conversation runs a turn on a connected account of its owner (model
  "default"; the server's turn route and `/cli/wait` accept `opencode`). The account is
  never a workspace's shared account (`opencode` is refused when one is created and a shared
  slot is refused by the worker and the helper), it is left out of the switching queue, and a
  turn on it never switches to another engine, also after a stop or a sign-in request. OpenCode
  names its session itself (as Codex does): a new turn has none, a later one resumes the
  one the first reported. A turn the worker lost (a restart) is never sent again on its own:
  the server refuses a `replay` of an OpenCode turn the worker no longer has, because the
  prompt may already have been received; one the worker still has is reattached. The worker
  looks for the `opencode` binary like the others' (`GET /opencode/installed`, and `opencode`
  in `GET /available`), and the routes answer `503` without it.

## Usage limits

Shown per account in Settings and in the conversation header, "as of" the time they were read:

- **Claude Code** reports them in its event stream, as `rate_limit_event` (`rate_limit_info`:
  `status` `allowed` / `allowed_warning` / `rejected`, `rateLimitType` `five_hour` /
  `seven_day` / …, `resetsAt`, `utilization`). The worker passes the newest of each type
  on.
  - Checked in the 2.1.311 binary: the stream-json path emits these events, with the plan
    windows `five_hour` and `seven_day`.
  - They arrive only from Anthropic's API on a subscription, so they are unverified until
    a test with a real login. A gateway sends none.
  - Fallback: a message Claude Code marks `rate_limit` or `billing_error`, or a turn that fails with
    its words for a spent limit or credit, marks the account's limit as `rejected`, with the text the
    message gives.
  - If the events turn out to be missing on a real subscription, that is the main reason to
    look at the SDK or ACP path again. The terms above still apply to any change.
- **Codex** writes them to its session file (`token_count` events carry `rate_limits`:
  `primary` and `secondary`, each with `used_percent`, `window_minutes`, `resets_at`). After
  each turn the helper, as the user, reads the last one from that session's rollout file.
  An on-demand refresh without a turn can use `codex app-server`'s `account/rateLimits/read`
  later. A turn that fails with Codex's words for a usage limit, empty credits, a spend cap or a
  spent quota marks the account's limit as `rejected`.
- **Grok Build** reports tokens and cost per turn but no subscription limits; the UI says
  "not reported by Grok Build". A turn that fails with its limit message ("You’ve reached your free
  Grok Build usage limit …", with a typographic apostrophe), or for spent credits, marks the account's
  limit as `rejected`.
- **Antigravity** is read before each turn with `agy usage --json`, by [the reader in antigravity.md](antigravity.md#quota). What can't be read is unknown, never zero.

Whether a reported limit also ended the turn is decided [by what came after it](account-switching.md#when-a-limit-ended-the-turn).
The messages of the pinned versions, and what stays uncertain, are [listed there](account-switching.md#what-the-pinned-clis-say).

A turn that ends on a limit (Claude's `rejected`, Codex's usage-limit error) fails with the
reset time, and the account shows it.

## Expired login and Reconnect

- **Detection.** The worker looks for a failed login in the events and stderr:
  - Claude Code: an assistant message with `error: "authentication_failed"`, or a `result`
    with `is_error` and status 401 or "/login";
  - Codex: `turn.failed` or `error` with 401, "refresh token" or "log in";
  - Grok: `error` with 401 or "sign in", or exit 1 with the same on stderr;
  - all three: the status check failing at the start of a turn.
  It emits `login_required` and stops the turn.
- **The account** goes to `reconnect`. The conversation shows a **Reconnect** banner, as
  Settings does. The web app knows to show it from the conversation's model (a `cli-…`
  provider), the account's state (`/api/me/cli-accounts`), and the turn's `⚠` line, on
  which it reads the accounts again. The button runs the same login flow, in place.
- **The turn waits rather than fails.** The `cli_turn` tool doesn't return. It long-polls
  the server (`POST /cli/wait`, 60 s at a time) until the account is `connected` again, then
  resumes the CLI session with the same prompt. The conversation carries on by itself after
  the Reconnect, with no message to resend.
  - Stop ends the wait.
  - After 24 hours the tool gives up, with "sign in again and resend".
  - A sidecar restart in the meantime replays the tool, which waits again.

## Versions and updates

- The CLIs are pinned in `deploy/cli-workers.json`: each CLI's version, and per platform
  (`linux/amd64`, `linux/arm64`) the download URL and its sha256. The worker image's build
  downloads each one and checks the sha256 before it installs it. A test checks the
  manifest is complete and the Dockerfile reads it. Where each checksum comes from:
  - **Claude Code:** Anthropic's release manifest
    (`…/claude-code-releases/<version>/manifest.json`, `platforms[<platform>].checksum`),
    the same check its installer makes. It comes from the same origin as the binary, so it
    catches corruption, not a compromised origin.
  - **Codex:** the exact npm version, `@openai/codex`, whose tarball has an integrity hash
    in the registry. We record the sha256 of the platform tarball we install. Its default
    model runs every tool through a second program, `codex-code-mode-host`, which Codex starts
    from its own directory and which the release ships as an archive of its own. Without it
    every tool call fails. The manifest pins it under `helpers`, per platform and from the
    same release, `bump` moves both together, and the image installs it beside `codex`. Each
    call inside Code Mode still goes through the `PreToolUse` hook, so the owner is asked.
  - **Grok Build:** xAI publishes no checksum, so the sha256 is ours, taken when the
    version is bumped. That is trust on first use.
  - **Antigravity:** Google publishes a sha512 per platform in the release manifest its installer reads; `bump` downloads the archive, checks that sha512 and records the sha256 we install. The archive's one member is installed as `antigravity`.
  - **OpenCode:** GitHub's digest of the release asset, which must equal the release's
    `SHA256SUMS` entry (`bump` refuses a release where they differ). Like Claude Code's, it
    comes from the origin that serves the binary, so it catches corruption, not a
    compromised release.
- The CLIs can't update themselves:
  - every auto-update switch is off (above; the worker sets `OPENCODE_DISABLE_AUTOUPDATE`
    for OpenCode too);
  - they are installed root-owned, so no CLI user can write over them.
- **They are updated with the product.** A release bumps the manifest; `deploy/cli-workers.sh
  bump` fills in the new versions and checksums. Since the CLIs' event formats aren't a
  promised API (spike risk 5), the drivers have fixture tests recorded from each pinned
  version, and a bump re-records them against the gateway and fails on a changed event.
- The worker reports the installed versions (`GET /versions`). Admins see them in the
  workspace settings.
- In `local` mode the CLIs on the `PATH` are used, whatever their version. The server
  logs a warning when one differs from the manifest.

### Installing OpenCode

OpenCode is pinned like the others (2.4.1, `deploy/cli-workers.json`), and what it is for
is account setup ([account setup](#opencode-accounts)) and conversations: with the binary
installed, a person with a connected OpenCode account can choose OpenCode in a conversation.
The worker makes OpenCode ask for every tool call, independently of the CLI's own settings,
denies its `execute` tool, deletes its saved approvals before each turn and
watches the stream ([above](#how-opencodes-approvals-are-enforced)).

- **Container mode:** nothing to do. The worker image installs the pinned OpenCode from
  the manifest, like the other CLIs: its sha256 is checked at build, the binary is
  root-owned and not setuid, and the worker's start-up check still refuses an image that
  has a setuid program. The worker finds it on its `PATH`, and the Settings card for
  OpenCode shows up once the server's worker reports it. After updating taskto.ai, get a
  newer pin the way [the upgrade](install.md#upgrade-and-rollback) gets any new image: with a checkout
  (a build from source), `docker compose --profile cli up -d --build`; with
  [prebuilt images](install.md#prebuilt-images), `docker compose --profile cli pull` and
  `docker compose --profile cli up -d --no-build`.
- **Local mode:** the server finds `opencode` on its own `PATH` when it starts, so install
  it for the OS user that runs the server and restart the server. Use the pinned version,
  the one the account setup was tested with. On Linux, as that user:

  ```sh
  arch=amd64   # or arm64
  url=$(jq -r --arg a "$arch" '.clis.opencode.platforms[$a].url' deploy/cli-workers.json)
  sum=$(jq -r --arg a "$arch" '.clis.opencode.platforms[$a].sha256' deploy/cli-workers.json)
  curl -fsSL -o opencode.tar.gz "$url" &&
  echo "$sum  opencode.tar.gz" | sha256sum -c - &&
  tar -xzf opencode.tar.gz opencode &&
  install -d -m 0755 ~/.local/bin &&
  install -m 0755 opencode ~/.local/bin/opencode
  ```

  `~/.local/bin` must be on the `PATH` the server starts with (a shell profile or, for a
  service manager, the service's environment), or install into another directory that is.

  The manifest pins Linux builds only. On macOS, download the matching
  `opencode-darwin-*.zip` asset of the same release (`v2.4.1` of
  [anomalyco/opencode](https://github.com/anomalyco/opencode/releases)) and compare its
  sha256 with the release's `SHA256SUMS` before you unzip it onto the `PATH`. The server
  reads the `PATH` it was started with, so a service manager needs the directory in the
  service's environment. Check with `opencode --version`. Without the binary the OpenCode
  card is absent from Settings and its routes answer `cli_not_installed`.
- Local mode keeps its one-user rule: each person's OpenCode credentials sit in a
  directory of their own under `<data>/cli/`, with no OS boundary between users.
- **Before removing OpenCode** from the worker (an older worker image, or `opencode` off the
  `PATH`), have people disconnect their OpenCode accounts in Settings. Without the binary the
  routes answer `503 cli_not_installed`, so the keys already imported stay on the
  `cli-homes` volume (or in `<data>/cli/`) with no way to remove them from Settings until the
  binary is back.

## Testing without real subscriptions

- **Fake CLIs** (small Go programs built by the tests) print what the real ones print:
  - the login output, with URL and code;
  - status;
  - the event streams of a turn, a resume, an expired login and a rate-limit event.
  The login flows, Reconnect and the isolation tests run against them.
- **Real CLIs on a gateway.** Integration tests run the real CLIs against an
  OpenAI-compatible gateway, as the spike did, with no subscription involved. They need
  `TASKTO_CLI_IT_BASE_URL`, `TASKTO_CLI_IT_KEY_FILE` and `TASKTO_CLI_IT_MODEL`, and are
  skipped without them. The key reaches the CLI only through its environment, from the
  file.
- **Real CLIs on a scripted model.** With `TASKTO_CLI_REAL_TOOLS=1`, the installed Claude Code
  and Codex run against a stand-in for Anthropic's and OpenAI's APIs on this machine, which makes
  them call taskto's tools ([cli-tools.md](cli-tools.md)) on a stand-in endpoint: no account, key
  or network. It checks the settings the worker writes, the names their permission hook asks
  under, and the token they send.
- **The image's Codex on its default model.** `deploy/cli-worker-tools-test.sh <image>` runs the
  worker in the built CLI worker image, with no network and a stand-in for OpenAI's API that
  asks for one harmless command: it must run when the owner allows it, and not when they refuse.
  The Images workflow runs it before it pushes an image.
- **Isolation in `container` mode** is tested as root on Linux. They run in CI when its job
  is root, and locally through `docker run`. One user's turn tries to read, signal
  and connect to another user's files, processes and the worker socket, and must fail.
- **What needs real logins to check**:
  - each login flow end to end;
  - where each CLI keeps its token in the container;
  - that an expired or revoked login gives the events the detector looks for;
  - that Claude's and Codex's rate-limit fields appear on a subscription.

## Slices

Each is one pull request with its tests:

1. **This note.**
2. **The worker core** (`internal/cliworker`):
   - the three drivers (argv, environment, event parsing into the common stream, login
     and limit detection);
   - running a turn in `local` mode, with process groups, the turn log and re-attach, and
     the start-up sweep;
   - the fake CLIs, and the gateway integration test.
3. **Accounts and logins**:
   - migration (`cli_accounts`, `cli_sessions`) and store;
   - the login jobs, status and logout in the worker;
   - `/api/me/cli-accounts`;
   - `-cli-workers` with the one-user rule for `local`;
   - cross-user tests.
4. **Conversations on a CLI worker**:
   - the sidecar's driver model and `cli_turn` tool;
   - the server's `/cli/turn` and `/cli/wait` on the tools socket, sessions, hand-off,
     usage and Reconnect;
   - CLI models in the model list;
   - integration tests with the real sidecar and the fake CLIs.
5. **The OS boundary**:
   - `taskto cli-worker` (`container` mode): Unix users, homes, the exec helper, the uid
     sweep, the socket and the server's client;
   - the worker image with the pinned CLIs (`deploy/cli-workers.json`) and the Compose
     service;
   - the isolation tests as root.
6. **The web app**:
   - Settings → CLI accounts: connect with URL and code, Reconnect, usage limits;
   - CLI models in the model picker;
   - the Reconnect banner in a conversation.

## Open questions

Defaults taken, still open to change:

1. **Terms of use** (spike risk 1). The case built here is the one Anthropic's terms allow:
   a user signs in to the unmodified `claude` binary, hosted by a platform, with their own
   subscription, and the sign-in completes in Anthropic's own flow.
   - We never store the credential: it stays in the CLI's config directory in the user's home.
   - One step is a judgment call. For Claude Code, the one-time authorization code
     Anthropic's page shows passes through our UI to the CLI's stdin. That code is not a
     credential or a session token, but it does pass through us. Codex and Grok use device
     codes, which the user enters on the provider's own page.
   - OpenAI's terms forbid sharing an account. Nothing here shares one: every login is one
     user's, used only by that user's turns.
   - The UI links each CLI's terms next to Connect, as it does for model providers.
2. **A login per user, not per workspace.** A CLI account belongs to the user across all their
   workspaces (`/api/me/…`). Workspace accounts are separate. They must never be one subscription
   login shared by several people: that is against the terms, and Codex's refresh-token
   rotation logs out everyone sharing one. Nothing in this design needs a shared login file.
   Workspace accounts are API keys the server adds through a proxy
   ([account-switching.md](account-switching.md)).
3. **Permissions.** Settled in [agent-safety.md](agent-safety.md): turns ask, through each
   CLI's hooks, and the conversation's owner can allow everything, for one conversation or as [their own default](agent-safety.md#a-personal-default) for new chats ([Permissions inside the turn](#permissions-inside-the-turn)).
   Its own open questions are in [agent-safety.md](agent-safety.md#open-questions).
4. **Claude Code on macOS** keeps its login in the Keychain. With `CLAUDE_CONFIG_DIR` set per
   user, separate users should get separate Keychain items. Not verified without a real
   login.
5. **`local` on Linux with several users** is refused rather than degraded. An operator who
   wants CLI workers for a team runs the worker container.
6. **Backups.** In `container` mode the CLI homes (logins and sessions) live on the worker's own
   volume, which `taskto backup` doesn't cover. Losing it means users sign in again and
   conversations start new CLI sessions with a hand-off. Nothing in the server's data is lost.
