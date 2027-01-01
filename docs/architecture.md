# Architecture

taskto.ai combines three things that feed each other:

1. **Knowledge base:** the docs, decisions, processes and notes of a person or a team.
2. **Agent:** a chat agent that reads and writes the knowledge base, works the boards and
   builds apps. It cites its sources.
3. **Boards:** a personal board for every user and boards for teams. Cards link to docs and
   conversations, and agents can be assigned cards, like people.

On top of these, users build **personal apps** by asking the agent.

Conversation entries keep the model's messages and TaskTo input metadata together; person-sent
inputs identify their author, while server-started turns omit one.

## Principles

- **The same binary works for one person or a company.** The data model has workspaces and
  members from day one. Going from solo to a team means adding members, not migrating.
- **Real separation between people.** Every user has a private space, a personal board and
  personal apps. Permissions are enforced on files, conversations, boards and apps, and an
  agent only sees what its user may see.
- **Users choose how they reach their models.** Providers, accounts and account switching
  are the user's choice. Each provider's terms are linked in the UI.
- **Agent-first.** Nearly everything can be done by asking the agent. Screens are there for
  speed and overview.

## Components

Every drawing uses the same marks: a dashed box is optional and off until somebody turns it
on. An arrow points from the side that opens the connection or writes the file. A plain line
joins a program to what it mounts or reads, and a line that ends in crosses is a path that
doesn't exist.

### The whole system

Notice that everyone comes in through the Go server. It is the only part with a public
listener, and the only one that decides who may do what. The agent sidecar and the CLI worker
never talk to each other, and a paired computer calls the server, never the other way round.

```mermaid
%%{init: {"flowchart": {"nodeSpacing": 28}}}%%
flowchart TB
  subgraph people["People"]
    browser["<b>Browser</b><br/>or installed app,<br/>computer, phone"]
    mcp["<b>Own agents</b><br/>MCP clients"]
    subgraph computer["A person's computer"]
      desktop["<b>Desktop app</b>"]
      node["<b>taskto node</b><br/>CLIs, Chrome,<br/>folders"]
    end
  end
  subgraph host["Server machine"]
    server["<b>Go server</b><br/>web app, API, permissions,<br/>docs, boards, apps"]
    sidecar["<b>Agent sidecar</b><br/>Node.js, no<br/>public listener"]
    worker["<b>CLI worker</b><br/>coding CLIs,<br/>agent browser"]
    log[("<b>Removals<br/>log</b>")]
    data[("<b>Data</b><br/>SQLite, git")]
    backup["<b>Backup job</b>"]
  end
  subgraph outside["Outside"]
    models["<b>Model APIs</b><br/>or a local<br/>model"]
    web["<b>Internet</b><br/>CLI providers,<br/>web pages"]
    services["<b>Integrations</b><br/>payments, files,<br/>mail, sign-in"]
    broker["<b>OAuth broker</b><br/>Google sign-in"]
    vault[("<b>Backup host</b><br/>append-only")]
  end

  browser -->|HTTPS| server
  mcp -->|/mcp| server
  desktop -->|HTTPS| server
  desktop -->|starts| node
  node -->|tunnel| server
  server <-->|sockets| sidecar
  server <-->|sockets| worker
  server --> data
  server --> log
  server <--> services
  server --> broker
  sidecar --> models
  worker --> web
  data --- backup
  log --- backup
  backup --> vault

  classDef optional stroke-dasharray: 6 4
  class desktop,node,mcp,worker,backup,vault,services,broker optional
```

- **Integrations** stands for every service the server itself calls: payment and messaging
  providers (which also call back, on `/hooks/`), file sources, sign-in providers, the mail
  server, browsers' push services and the app gallery. It also calls model APIs for embeddings,
  dictation and speech.
- **The OAuth broker** is a separate deployment on another machine. It holds the shared Google
  client secret for the managed Google sign-in ([oauth-broker.md](oauth-broker.md)).
- **The removals log** records access taken away, outside the data, so that restoring an older
  backup can't give it back ([install.md](install.md#the-removals-log)).

### Inside the Go server

Notice the three doors. People and computers come in through the public listener. The sidecar
and the CLIs have a door each, where the only credential is one the server made for that
conversation or turn. All three lead to the same access check, so an agent never reaches more
than the person it works for.

```mermaid
flowchart TB
  public["<b>Public listener</b><br/>web app, /api, /mcp,<br/>/node, port 8080<br/><i>session, token or<br/>computer credential</i>"]
  tools["<b>tools.sock</b><br/>the sidecar's calls<br/><i>conversation's<br/>capability</i>"]
  proxy["<b>Per-turn proxy</b><br/>the CLIs' calls<br/><i>turn's token</i>"]
  access{{"<b>Access</b><br/>who is calling,<br/>what they may reach,<br/>what the policy denies"}}
  chat["<b>Conversations</b><br/>messages, live streams,<br/>approvals, routines"]
  work["<b>Work</b><br/>knowledge base,<br/>whiteboards, boards,<br/>apps, search"]
  jobs["<b>Background work</b><br/>scheduler, effects,<br/>notifications"]
  runtime["<b>Agent sidecar</b><br/>over agent.sock"]
  places["<b>CLI worker</b> or<br/><b>paired computer</b>"]
  db[("<b>taskto.db</b><br/>SQLite")]
  git[("<b>Spaces</b><br/>a git repository each")]
  log[("<b>Removals log</b><br/>outside the data")]

  public --> access
  tools --> access
  proxy --> access
  access --> chat
  access --> work
  jobs -->|"checks again<br/>when it runs"| access
  chat --> runtime
  chat --> places
  chat --> db
  work --> db
  work --> git
  access -->|"access taken away,<br/>before it counts"| log

  classDef optional stroke-dasharray: 6 4
  class proxy,places optional
```

- `agent.sock` and `tools.sock` are owner-only files in `<data>/agent/run/`, so nothing outside
  the server's own user reaches the sidecar or its door.
- Webhooks come in on the public listener too, under `/hooks/`. The provider's signature is
  their only proof, and they are queued for the background workers.
- Without the worker container, on a one-user install, the CLIs run as processes of the server
  itself (`-cli-workers local`) and the proxy listens on loopback.

### The containers and their networks

Notice the two walls. The CLI worker, where programs steered by a model run, is alone on a
network of its own, and the terminal worker has no network at all. Only Caddy is published to
the outside; the server's port is published on the machine's loopback.

```mermaid
flowchart TB
  internet(("Internet"))
  loop["This machine,<br/>127.0.0.1:8080"]
  subgraph shared["Network: default"]
    caddy["<b>caddy</b><br/>profile https"]
    taskto["<b>taskto</b><br/>server and sidecar<br/>always on"]
    ollama["<b>ollama</b><br/>profile ollama"]
    backup["<b>backup</b> and<br/><b>backup-schedule</b><br/>profiles of the<br/>same names"]
  end
  subgraph workernet["Network: worker"]
    cli["<b>cli-worker</b><br/>profile cli"]
  end
  subgraph none["No network"]
    terminal["<b>terminal-worker</b><br/>profiles cli, terminals"]
  end
  lan["The machine itself,<br/>its LAN, cloud metadata"]
  out(("Internet"))
  repo[("restic repository")]

  internet -->|"80, 443"| caddy
  caddy -->|8080| taskto
  loop --> taskto
  taskto -->|"models, 11434"| ollama
  taskto -->|"providers, mail,<br/>integrations"| out
  backup --> repo
  cli -->|"providers,<br/>web pages"| out
  taskto x-. "no route" .-x cli
  cli x-. "firewall" .-x lan

  classDef optional stroke-dasharray: 6 4
  class caddy,ollama,backup,cli,terminal optional
```

- Docker keeps the worker's network apart from the default one. Closing the machine, its LAN
  and every other private address to it takes `deploy/worker-firewall.sh` on the host, which
  the [step-by-step install](../deploy/INSTALL.md) sets up and Compose alone does not ([cli-workers.md](cli-workers.md#the-workers-network)).
- The worker can still open the server's public address, as anyone on the internet can.
- The images are the Dockerfile's targets: the server (the last stage), `cli-worker`,
  `terminal`, `backup` and, for the broker's own deployment, `oauth-broker`.

### The containers' volumes and sockets

Notice how the walls are crossed: by a socket in a shared volume, never by the network. The CLI
worker shares only `cli-run` with the server, so it never sees `data`, the server's key or
another service.

```mermaid
flowchart LR
  cli["<b>cli-worker</b>"]
  terminal["<b>terminal-worker</b>"]
  backup["<b>backup</b>,<br/><b>backup-schedule</b>"]
  taskto["<b>taskto</b><br/>server and<br/>sidecar"]
  homes[("<b>cli-homes</b><br/>people's CLI logins")]
  clirun[("<b>cli-run</b><br/>worker.sock, proxy.sock,<br/>home.sock")]
  termrun[("<b>terminal-run</b><br/>worker.sock")]
  data[("<b>data</b><br/>databases, spaces,<br/>server.key")]
  removals[("<b>removals-log</b>")]

  cli --- homes
  cli --- clirun
  terminal --- termrun
  backup --- data
  backup ---|read-only| removals
  clirun --- taskto
  termrun ---|read-only| taskto
  data --- taskto
  removals --- taskto

  classDef optional stroke-dasharray: 6 4
  class cli,terminal,backup optional
```

| Socket | Listens | Connects | Carries |
|---|---|---|---|
| `cli-run`: `worker.sock` | CLI worker | server | turns, sign-ins, permission questions, the agent browser |
| `cli-run`: `proxy/proxy.sock` | server | CLI worker, for its CLIs | taskto's tools, and model calls on a workspace's shared account |
| `cli-run`: `proxy/home.sock` | server | CLI worker, for a person's browser | the [home connection](paired-computers.md#the-home-connection) through a paired computer |
| `terminal-run`: `worker.sock` | terminal worker | server | desktop terminals |
| `data`: `agent/run/agent.sock` | sidecar | server | conversations |
| `data`: `agent/run/tools.sock` | server | sidecar | tool calls, CLI turns, waiting for approvals |

`caddy` keeps its certificates in `caddy-data` and `caddy-config`, and `ollama` its models in
`ollama`. The backup services read the repository's address and password from `./backup`.

### The host's own programs

Notice that the server can't run anything on its machine. It has no Docker socket: it reads
small status files that the host's timers write, and leaves one request file that asks for an
update.

```mermaid
flowchart LR
  subgraph timers["Host, as root: systemd timers, optional"]
    updater["<b>taskto-update</b><br/>every night"]
    capacity["<b>taskto-capacity</b><br/>every 15 minutes"]
    drill["<b>taskto-restore-drill</b><br/>every month"]
  end
  taskto["<b>taskto</b><br/>container"]
  subgraph far["Another machine"]
    rest["<b>rest-server</b><br/>append-only"]
    prune["<b>prune</b><br/>weekly timer"]
    repo[("restic<br/>repository")]
  end
  job["<b>backup-schedule</b><br/>container"]

  updater -->|"status, read-only"| taskto
  capacity -->|"report, read-only"| taskto
  drill -->|"result, read-only"| taskto
  taskto -->|"update request"| updater
  job -->|"adds snapshots"| rest
  drill -->|"reads the latest"| rest
  rest --> repo
  prune -->|"deletes old ones"| repo

  classDef optional stroke-dasharray: 6 4
  class updater,capacity,drill,job,rest,prune optional
```

The updater takes releases from GitHub and their images from the registry, and starts the new
containers itself ([install.md](install.md#automatic-updates)). The server's side can add
backups and never delete one; only the backup host prunes
([install.md](install.md#backups-the-server-cant-delete)).

### One chat turn, on a model API

Notice that the model's tool calls come back to the server, which does the work with the
owner's access. When the workspace's policy asks for approval of that class of tool, the call
is refused with a question, and runs only when it is repeated after the owner's yes.

```mermaid
sequenceDiagram
  actor B as Browser
  participant S as Go server
  participant A as Agent sidecar
  participant M as Model API
  B->>S: Send a message
  S->>S: Check access, policy, spending cap
  S->>A: Submit, with a capability<br/>for this conversation
  B->>S: Open the event stream
  S->>A: Watch the conversation
  A->>M: Prompt and tools
  M-->>A: Call a tool
  A->>S: Tool call on tools.sock
  S->>S: Check the owner's access
  opt The policy asks for approval
    S-->>A: Not yet: question id
    par The sidecar waits
      loop Until answered
        A->>S: Answered?
      end
    and The owner answers
      B->>S: Fetch questions, answer yes
    end
    A->>S: The same tool call again
  end
  S-->>A: Result
  A->>M: Result
  M-->>A: Reply
  A->>A: Save to agent.db
  A-->>S: Entries, as they are written
  S-->>B: Server-sent events
```

### One chat turn, on a coding CLI

Notice that the sidecar still records the conversation, but the server starts the CLI: the
sidecar asks for the turn on the same socket as its tools. The CLI talks to its own provider
with the person's own login, and to the server only through the per-turn proxy.

```mermaid
sequenceDiagram
  actor B as Browser
  participant S as Go server
  participant A as Agent sidecar
  participant W as CLI worker
  B->>S: Send a message
  S->>S: Check access and policy
  S->>A: Submit, with a capability
  B->>S: Open the event stream
  S->>A: Watch the conversation
  A->>S: Run a CLI turn, on tools.sock
  S->>S: Check policy, account,<br/>spending cap
  S->>W: Start the turn, on worker.sock,<br/>with a token for this turn
  W->>W: Run the CLI as the<br/>person's own Unix user
  Note over W: The CLI calls its provider<br/>over the worker's network
  opt The CLI uses a taskto tool
    W->>S: MCP call, on proxy.sock
    S-->>W: Result, with the owner's access
  end
  opt The CLI asks to run a command
    W->>W: Hook holds the command
    B->>S: Fetch questions, answer
    S->>W: Allow or deny
  end
  W-->>S: Events, then the answer
  S-->>A: Events, then the answer
  A->>A: Save to agent.db
  A-->>S: Entries, as they are written
  S-->>B: Server-sent events
```

- On a workspace's shared account the CLI's model calls go through the per-turn proxy too, which
  swaps the turn's token for the workspace's key ([account-switching.md](account-switching.md#the-proxy)).
- On a paired computer the server starts the same turn through the tunnel, and the computer
  sends the CLI's tool calls to `/node/mcp` over HTTPS ([paired-computers.md](paired-computers.md#tools-back-to-the-server)).
- OpenCode asks over its own protocol instead of a hook. Antigravity can't ask, so it runs only in
  a conversation whose owner allowed everything, and it gets none of taskto's tools.

The sidecar keeps the CLI result with each submission in the conversation's
`taskto.cli-turns` document. Waiting and polling both return that submission's
outcome. Only `ok` with a completed answer succeeds. A turn can also end as
`failed`, `login_required`, `limit`, `stopped`, `approval_expired` or
`effects_unknown`. The last means that the worker may have acted before contact
was lost. The routine and child job watchers never infer success from the reply.
Interactive chats still wait for a new sign-in. A routine or child submission
reports the missing sign-in immediately.

### The parts

- **Go server:** one binary with the frontend embedded. SQLite (no cgo); there is no other database.
- **Agent runtime:** [Pi Durable](https://earendil.com/posts/pi-durable/) in a Node sidecar
  that only the Go server talks to, over a Unix socket. The server starts it, restarts it
  when it exits and stops it; it never outlives the server. Each request opens its own
  connection to the socket: a kept idle one could be closed by Node just as the server writes
  to it, and that request would fail with nothing to say whether it ran, so it could not be
  sent again. An idle limit on the server's side is not enough, because a busy Node closes
  the connection late, before it reads what has arrived. Conversations survive crashes
  and restarts, can fork, and can move between accounts and agents. The agent's
  knowledge-base and board tools call back into the server on a second owner-only socket,
  naming their conversation with a capability the server issued for it; the server acts
  for the conversation's owner, checking their access on every call
  ([agent-tools.md](agent-tools.md)).
  The server can also start a person's conversation without a browser request. Those turns
  carry a private origin key so retries from at-least-once callers reuse the same turn.
  Starts of one key take a per-key lock (in this process, which is the only one using the data
  directory) around the lookup, the runtime conversation's creation and the claim of the row,
  so concurrent starts make one runtime conversation; a start that waits for the lock leaves
  with its context. A crash between the creation and the claim leaves one unclaimed runtime
  conversation, as creating a conversation from a browser request does. The turn goes in only
  if, just before the submit, the row is still the claimed one, its owner is still a member
  and not disabled, and it is not archived: a disabled owner's start is refused with
  `access.ErrDisabled` and runs when it is retried after the account is enabled, and an
  archived conversation never receives the turn. The runtime answers a repeated request ID
  with the first submission (checked against the real sidecar by `make agent-it`).
  If a profile becomes unavailable during runtime creation, the server rolls back the
  claim and attempts to retire and purge the unclaimed runtime before releasing the
  origin lock. A retry rechecks availability. Before the claim commits, the runtime
  creation key for a profiled start includes the owner, workspace, profile and model
  choice so failed cleanup cannot bind a changed request to the earlier model. After
  commit, the original origin key always recovers the saved conversation and snapshot.
- **Child conversations.** The internal Go entry point `conversations.Service.QueueChild`
  takes the private parent's principal and a request key. Repeating the same request returns
  the job ID. A changed request needs a new key. Each dependency must be an earlier job of
  that parent. Only a successful submission outcome releases its dependents. Children cannot
  open more children. The queue admits 32 outstanding jobs per person across workspaces,
  including at most three starting, running or awaiting an abort at a time.
  An explicit folder reserves that subtree of the writable space while the job is open.
  The empty folder means isolated work and reserves nothing. The reservation coordinates
  children without granting access to files.
  One scheduler job per owner and workspace checks progress every five seconds. It survives
  membership removal so it can finish aborts. Creating and submitting a turn each require
  a live scheduler claim, the same private parent, and write access to the same space
  generation. Queued jobs wait while their owner is disabled. The server stops active work
  on access loss. After a restart it polls the recorded submission with `Outcome` or retries
  an incomplete start using the same private child origin.
  An abort names the child's recorded submission, or its first turn's request ID when none
  was recorded, and the sidecar stops it only if that submission is still queued or running
  (`POST /conversations/{id}/abort-submission`); it never aborts the conversation, so a
  follow-up the owner sent after the first turn settled is left alone. A failure that the
  runtime answered for one submission counts toward the same five-failure limit as any other;
  only an unreachable runtime, or a `502`, `503` or `504`, leaves the job waiting.
  The initial turn receives only its own prompt, the selected or inherited non-CLI model and
  the parent's effort. It receives no tool capability, permissions, search results or transcript
  from the parent. The queue has no HTTP or MCP entry point.
- **Agent usage:** `internal/usage` records each person's daily input and output token totals by
  workspace, source and engine. CLI turns are recorded by the Go turn handler; sidecar turns are
  read from the assistant message usage stored in Pi Durable. Each turn and each durable entry is
  counted once: a CLI turn's ID is claimed in the same transaction as its totals, so a replayed or
  overlapping request adds nothing, and a conversation keeps the last entry counted
  (`usage_mark`), advanced in the transaction that records the entries after it. A sidecar send's
  tokens and its turn are credited to the provider of that send's own reply, so sends of different
  providers recorded together are split between them; a send with no reply yet is credited to the
  provider it was sent on, which its `taskto.input` entry records (the engine of the recording for
  an entry that has none). Days are UTC days: a turn is filed under the UTC date it was
  recorded, whatever the person's time zone. The server records a sidecar turn when it settles, so
  a restart in the middle of one skips that recording: the entries stay after the mark and are
  counted, once, by the conversation's next recording; a conversation that is never used again
  leaves that last turn uncounted. A CLI turn's claim is kept as long as its day's rows (400
  days), so a replay of an old turn is never counted again. Rows contain no conversation text or
  cost and are kept for 400 days. Each row is also filed under the model and the funding source
  (`workspace_key`, `workspace_cli_account`, `personal_provider`, `personal_cli_login`,
  `paired_computer`), with cache read and write tokens. A sidecar turn's funding comes from its
  provider's name: `u<id>-` is a personal provider, `ws<id>-` is a workspace key only when that
  provider account holds a key (a keyless workspace provider, a server-wide provider and a CLI
  provider have no funding). A CLI turn's funding is decided from the account selected when it
  starts, and kept for the turn: a paired computer, a workspace shared account or the person's
  own login; OpenCode's free models, which run on no account of the person's, have none. A
  turn that is reattached after a restart takes it from its pinned account again. A model,
  funding or count the runtime did not report is unknown (`NULL`, or empty for the model and
  funding that are part of the row's key), never zero, and input, output, cache read and cache
  write are each unknown on their own: a sidecar message whose usage leaves out a count, and a
  send that was never answered, add nothing to it. A model is up to 256 UTF-16 code units, the
  limit of a provider's model ID, and a longer one is unknown. A CLI's cache counts are what
  its own output says: Claude Code's `cache_read_input_tokens` and
  `cache_creation_input_tokens`, Codex's `cached_input_tokens` (it has no cache write count),
  OpenCode's `cachedReadTokens` and `cachedWriteTokens`, Antigravity's `cache_read_tokens` (it
  has no cache write count); Codex's and Antigravity's input counts include their cache reads, and the other engines' and the sidecar providers' report them apart (`usage.CacheReadInInput`, where the cost estimate reads it). A row also keeps, for each of the four counts, whether any turn added into it left that count out (`input_partial`, `output_partial`, `cache_read_partial`, `cache_write_partial`, migration 0317), so a partly reported day isn't mistaken for a whole one. A count the CLI prints as `0` is recorded as `0`, and one it
  leaves out, or prints negative, is unknown. A CLI turn's model is the one it was dispatched
  with (empty when the CLI ran its own default); for a turn on a paired computer it is kept in
  `node_turns.model` (migration 0309), so a reattached turn records the model of the dispatch.
  The person's daily view and the `ai_usage` data source add the rows of a day, source and
  engine back together, so they are unchanged; `usage.Detail` reads the rows with their model
  and funding. The sources of a row are `cli`, `agent`, `embeddings`, `dictation` and `speech`.
  The hosted engines record to the person the call is for, with the workspace's, through the
  same `usage.Record`, one turn per provider call that succeeded, and nothing for a call that
  failed, was refused by the egress policy or never left the server. A call that succeeded is
  recorded even when the caller has left by then (the write doesn't take the caller's
  cancellation). Funding is `workspace_key` when the workspace's sealed key was sent, and
  unknown for an endpoint that takes no key. The engine of a row is the provider's name for
  embeddings and `api` for dictation and speech.
  A provider's usage block is read apart from its result, so a malformed one never fails the
  call. Each count is an integer from 0 to `usage.MaxReportedCount` (2^40) or it is unknown,
  stored as `NULL`, on its own: a valid sibling count is kept. A count that is present but
  invalid (fractional, negative, past the range, not a number) is unknown and is never
  replaced by another field, which only an absent count is. The daily row adds up with
  saturation at the top of SQLite's integer range, so no sum can make the write fail.
  *Embeddings* record a search's query embedding to the person who searched (a search that
  ends in full text only, because the model is off, the space has no consent or the endpoint
  failed, records nothing) and an admin's check of a new embeddings model to that admin. Only
  `POST …/search` may call the embeddings endpoint; `GET …/search` is full text only, so a
  `GET` neither spends nor writes. The input count is the reply's `usage.prompt_tokens`, or
  its `usage.total_tokens` when `prompt_tokens` is absent (both being the input of an
  embeddings call, and `prompt_tokens` winning when they differ); the output count is `0`
  when the input is known, and both are unknown otherwise. The job that embeds the documents
  of a space after a change records each successful provider call as the workspace's own
  spend: a row with no person (`user_id` is `NULL`, allowed only for source `embeddings`,
  `Entry.NoPerson`; migration 0316 keeps the row's key unique with `ifnull(user_id, 0)`), in
  the space's workspace, with the engine, model and funding of the endpoint. The person's
  daily view, `usage.Detail` and the `ai_usage` data source read by `user_id` and never show
  such a row, a person's deletion leaves it and the workspace's deletion removes it, and it
  is pruned after the same 400 days. *Dictation* records the `usage.input_tokens` and
  `usage.output_tokens` of the transcription reply when its `usage.type` is `tokens` (or
  absent), each unknown on its own when missing or invalid, and both unknown for a reply
  billed by duration, or of any other type, even when it also carries token fields. *Speech*
  records one turn with unknown counts: the audio endpoint answers with audio and no usage.
  The operator's local engines (the local speech model, the local voice and the dictation
  add-ons) spend nothing billable and record nothing.
- **Spaces and access:** a workspace contains spaces: a private one per member, and shared
  ones with editors and viewers. Everything people store lives in a space, and one
  package, `internal/access`, decides who may read and write each, for the API and for
  the agent acting for a user. Admins don't get into private spaces. Each space has its
  own directory, `<data>/workspaces/<id>/spaces/<id>/`, reached only through paths that
  can't lead out of it. See [api.md](api.md#spaces-and-access).
- **Audit log:** security and admin actions (logins, password resets, members, invites, spaces,
  provider accounts, tokens, single sign-on, search and dictation settings) are recorded in
  `audit_events` by the code that makes the change, in its transaction, with the actor, the
  workspace, the target and the client's address, and never a secret
  ([audit.md](audit.md)).
- **Model providers:** workspaces and users add their own provider accounts (any
  OpenAI-compatible endpoint, local or hosted). The server stores them with their API keys
  encrypted under its own key, writes them into the sidecar's providers file and has it
  reload, so changes apply without interrupting conversations
  ([agent-providers.md](agent-providers.md#provider-accounts)). An egress policy per scope
  (workspaces' accounts, personal ones) limits which addresses the server and the sidecar
  may connect to for them, checked on every connection
  ([install.md](install.md#where-provider-accounts-may-connect)).
- **Knowledge base:** Markdown files in git, one repository per space, in the space's
  directory: the files are its working tree, so agents can read them directly, and every
  change is a commit with its author, person or agent. `internal/knowledge` runs git in
  pure Go (go-git, no git binary, so no hook or repository config ever runs), over the
  space's `os.Root`, and never on a caller's raw path. Large files (over 50 MiB by
  default), audio and video, and heavy binaries (archives, disk images, design files) are
  unversioned: git records a Git LFS pointer to them,
  and their bytes stay beside it in the space's `.git/lfs/objects/`, only the current
  version of each, so they don't bloat the history; a versioned file that becomes
  unversioned has its older versions taken out of history too, by a rewrite of the
  space's commits ([api.md](api.md#unversioned-files)). See [api.md](api.md#knowledge-base).
  `Store.Apply` (a Go API, no route; [cli-files.md](cli-files.md#saving-three-versions-of-each-file))
  saves one turn's changes to a space as one commit: puts (streamed, with the version of the
  file the copy was made from, or none for a new file), deletes and moves, each decided under the
  space's write lock against the tree it commits on, by what the space did since that base: a
  change the copy didn't see is never overwritten (a different change is saved beside the file,
  numbered as an upload is, `report (2).md`; a removal of a changed file is kept; a file the
  space deleted is written again). A deleted file whose SHA-256 equals an added file's is saved as
  a move, so its version follows it (a move between a versioned and an unversioned name is two
  changes, not one); a move already detected by the caller (`OpMove`) must find its source
  unchanged. Every change goes through the checks of a single write (name rules, quota, the
  whiteboard format, the removal log, large files kept unversioned, the space's generation and
  write access); one that is refused is left out and reported with its error code, and the rest
  is saved. The result lists each path's outcome (`saved`, `deleted`, `moved`, `unchanged`,
  `copied`, `kept`, `restored`, `refused`); no change means no commit.
- **Search:** `internal/search` indexes every space's documents in SQLite: FTS5 full-text
  search (scripts written without spaces, such as Chinese and Thai, indexed a character at
  a time), and, where a workspace has chosen an embeddings model (from one of its provider
  accounts), vectors of their passages, compared in Go since the pure-Go driver can't load
  `sqlite-vec`, from an in-memory cache of them (bounded by `-search-vector-cache`, sound
  since one server owns the data directory) that every write to them updates; the two
  rankings are fused. Git stays the truth: the index records the
  commit of `main` it reflects per space and catches up from the diff, after every change
  and before every search. Embeddings are made in the background, and only of spaces whose
  owner or editors consented to that very endpoint, so an admin can't route a space's text
  elsewhere. The job lists up to 256 waiting documents at a time, since finding them reads the
  whole index, and then embeds them one after another: a request carries passages of one
  document only (at most 32), and the consent is checked when the document's text is read,
  again before each further request and once more in the transaction that stores the
  vectors, so a consent withdrawn mid-list stops the rest of that space's documents in it.
  It lists again, leaving the rest of the list as it was, once the list is 10 seconds old or 8
  of its documents have failed: documents that never failed come first in a listing, so an
  endpoint that is down or slow doesn't hold them behind a long list of retries.
  A search only ever looks in spaces the caller can read. A whiteboard's text is
  its shapes' words, indexed as the document's text (and embedded under the same consent); a
  whiteboard with no words is indexed by its name alone, like any other file. See
  [api.md](api.md#search). Board cards (title, body, comments) have a full-text index of
  their own, searched apart from documents and never embedded; it follows the boards by
  a queue that database triggers fill with every card whose text or thread changed, so
  whatever wrote them, a search is right ([api.md](api.md#searching-cards)). So do the text
  values of app records, only those the caller may read by their roles in each app
  ([api.md](api.md#searching-app-records)), and a person's own conversations, from the
  agent runtime's transcript ([api.md](api.md#searching-conversations)).
- **Boards:** backlog → todo → doing → review → done. Cards have an assignee (person or
  agent), links to docs and conversations, and a blocked reason.
- **Personal apps:** saved [A2UI](https://a2ui.org/) screens built from a fixed component
  catalog, a data collection with a schema, and actions served by Go (add, change or
  delete a row; a delete is recoverable, and each row keeps a revision and its history, so a stale edit is refused instead of overwriting a newer one). No generated code runs. `internal/apps` checks every saved screen
  strictly against the catalog, and every row against the schema; the browser's renderer
  checks again. An icon is SVG path data the agent writes, accepted only as path commands and
  numbers and drawn by the web app into an `<svg>` it makes itself, never as markup or an
  address ([api.md](api.md#the-definition)). An app lives in a space, so its access and its rows' are the space's, and
  sharing an app is moving it to a shared space. Inside that boundary, app roles (builder,
  publisher, user, data manager, reader, resolved by `access.Checker`) only narrow what the
  space allows: a user can submit records without being able to redesign the app, and
  reads all records or only their own, in every way records are read (screens, summaries,
  counts, the agent's tools). An app without roles behaves as before. An app may also offer the platform a few **contributions** in named, versioned slots (widgets for people's Home page, a pin for the navigation): plain data, checked strictly, that grants no access of its own. Each person places the ones they want, a shared space's publishers may set defaults for its members, and a widget draws through the app's own surface and actions with the viewer's access; one that fails, or whose app goes away, is isolated or disappears and can't break the shell ([api.md](api.md#home-widgets-and-pins)). The agent builds and changes apps with
  its app tools, and the conversation shows each app it saved there, launched from the
  server like on the Apps page (never from the tool call's arguments), with a link to it.
  An insert or update may declare **effects** from a fixed registry (a card, a document, a route),
  which a transactional outbox carries out: the record's change and its entries commit
  together, a worker in the server does them as the user who acted with that user's access at that
  time, once however often a request is repeated, with a failed one shown and retried on purpose
  ([api.md](api.md#effects-of-actions)).
  See [api.md](api.md#personal-apps). Sandboxed code apps may come later,
  enabled by an admin.
- **Integrations:** people's own agents (Claude Code, Codex, any MCP client) use the
  knowledge base, boards and apps through the MCP endpoint, `/mcp`, with the conversation
  agent's tools, or the knowledge base and boards through the REST API. They authenticate
  with a personal access token: one user's in one workspace, with exactly their access,
  checked on every request, and never good for the account itself ([mcp.md](mcp.md),
  [api.md](api.md#access-tokens)). The routes that read an app and its rows, and `POST …/actions`, take a token too,
  with a budget of actions; building, publishing, roles, the offline download and uploads stay
  behind a session.
- **Conversation notes:** a person can add a note to a conversation that stays in its history
  for the people who read it but is never part of the model's context. A note is a passive
  `taskto.note` entry the sidecar writes (`kind` and `data` only, no `model`), so Pi Durable
  appends it at once, even in the middle of a run; the messages view, the CLI hand-off and the
  conversation search, which read the model's context, never contain it
  ([api.md](api.md#post-apiworkspacesworkspaceconversationsconversationnotes)).
- **CLI workers:** a conversation can run on an official coding CLI (Claude Code, Codex, Grok Build,
  OpenCode or Antigravity), on the user's own login or, for the first three, a workspace's shared
  account. Go runs the CLIs: in a worker container where each user is a Unix user of their own, on
  a one-user install in the server itself, or on the user's paired computer. Antigravity runs only
  in the container. The sidecar records each turn in the conversation through a replay-safe tool
  ([cli-workers.md](cli-workers.md)).
- **Agent browser:** a Chromium per user, with a profile kept between runs. It runs in the CLI worker
  as the user's own Unix user, in the server itself when there is no worker container, or on the
  user's paired computer when they choose that. The agent drives it over a DevTools pipe that only
  the program that started it holds. The user watches
  it, or takes over for a login, in a live view in the page (VNC through the Go server), or in the
  browser's own window on a paired computer. A clean, profile-less headless browser is for
  testing apps ([agent-browser.md](agent-browser.md)).
- **Paired computers** (off unless the operator turns on `-paired-computers`): a person can pair their own computer, which runs `taskto node` and keeps
  one tunnel open to the server, so their CLI turns, a real Chrome and optionally their
  home connection serve their own conversations. The server is the HTTP/2 client over that
  tunnel; a node is less trusted than the CLI worker and gets no secret and no other person's
  data ([paired-computers.md](paired-computers.md)).
- **Terminal on a person's own computer:** a shell for the person, never the agent, and the way
  forward when a CLI's sign-in fails ([terminal.md](terminal.md)). On a paired computer it is off
  unless the operator, the computer and the person each turn it on. In local mode the
  operator's `-local-terminals` turns it on ([cli-workers.md](cli-workers.md#terminals-in-local-mode)).
- **Install:** `docker compose up` starts one container, the Go server with the agent sidecar;
  everything else is an optional profile ([above](#the-containers-and-their-networks)). See [install.md](install.md).

## Previews of uploaded files

Opening a file in the knowledge base shows an explicit Download link. The browser previews
static PNGs, single-scan baseline JPEGs, GIFs and WebPs up to 20 MB, with at most 8192 pixels on
either side and 16 million pixels per image. The app checks the stored image structure and
dimensions before handing it to the browser decoder, and goes by the bytes, never by the name.
Images outside those limits, cut or malformed ones and other raster formats are available to
download.

An animated GIF or WebP (`gif.ts`, `webp.ts`, `animation.ts` in `web/src/knowledge/preview/`) may
have 1000 frames and 100 million pixels in all, where every frame counts as the whole canvas: a
browser composes the whole canvas for a frame that paints one pixel, so a file of 2 KB could
otherwise ask for gigabytes. For a person whose device is set to reduce motion, the first frame is
shown still, with a line that says so. If the setting changes while the picture is open, the picture
on screen goes at once and the other one is made from the bytes already checked. An animated PNG is
refused.

The checks read the structure, not the compressed pixels: a file whose blocks are whole but whose
pixel data is damaged is left to the browser. They differ from the server's checks of uploaded
photos and whiteboard images (`internal/picture`) where a preview needs more or less:

| | Preview | `internal/picture` |
|---|---|---|
| Pixels of a GIF, of a WebP | 16 million, 8192 on a side | 24 million, 50 million |
| Frames | 1000, and 100 million pixels in all | No limit of its own |
| Bytes after the picture's end | Refused | Left out of the stored copy |
| A WebP's chunks | Canvas, profile, `ANIM`, frames or transparency and picture, each in that order, once where only one makes sense, and no `ALPH` beside a lossless picture; metadata and unknown chunks anywhere | Repeats refused, any order, a second canvas and a missing `ANIM` let through |
| A lossy WebP's frame tag | Must be a shown key frame whose first partition is inside the file | Must be a key frame |

An AVIF stays a download. Its size is written in an `ispe` box and again in the AV1 data, and the two
need not agree: a 2048 × 2048 picture relabelled as 16 × 16 is decoded and drawn by Chromium as
16 × 16, so the box bounds nothing. A check worth having would have to follow the item, grid and
track boxes to every piece of AV1 data and read its sequence and frame headers.

A picture embedded in an SVG goes through `raster.ts` alone, so it can still be a PNG or JPEG only.

An SVG is a document that can hold scripts, so its source never enters the app's DOM. The viewer
(`web/src/svg/`, which takes text or bytes and has no session or knowledge base state) reads it in
a separate document that runs and loads nothing, checks it, and draws it only as the `data:`
address of an `<img>`. It never makes a `blob:` address of an SVG: opened in a tab, one would run
the file's scripts as the app, while a `data:` address has an origin of its own.

What is drawn is also cleaned (`inertSvg.ts`), since a browser can open an image in a tab of its
own: scripts, event handlers, frames, links, comments, animations of anything but plain shapes and
colours, and every `href`, `src`, `url()` and `@import` that isn't a `#fragment` are left out. A
checked PNG or JPEG inside the file stays, fonts inside it don't. CSS with a backslash, `image()`,
`image-set()`, `src()`, `cross-fade()`, `element()` or `path()` is refused. An end to end test
opens a hostile picture both ways in Chromium and hears no request. Text in a `foreignObject`
stays. A missing `xmlns` is added, and a picture with a `viewBox` and no size of its own is drawn
640 pixels on its longer side, on white in both themes.

The checks run on the page's main thread, so an SVG is read up to 1 MB, or less if the caller says
so, and is refused before it is parsed when its bytes, tags, attributes and CSS rules together are
too much work: about 3,000 shapes of three attributes each. The pixel limits above apply. Its
drawing cost (`drawingCost.ts`) is at most 10,000: one for each element, 50 for a filter's step
and 250 for an embedded picture, counted again each time a `use`, pattern, mask, clip or marker
repeats it. A pattern counts for each element it may paint, a marker on every point for each
point, and one at a line's start or end once a line, also when the shape comes through a `use`.
Where the cost can't be told simply the file is refused: a pattern, marker or mask placed where it
would inherit another, and declared XML entities. A stylesheet rule counts for every element its
last part may match. The cost is an estimate that stops small files that expand into huge
drawings; it does not measure the time a browser takes to paint. Animations of shapes and colours
play. A file that is broken or past a limit shows the notice and keeps Download.

An agent's reply in the chat draws an SVG through the same checks, up to 200 KB and 8,000 tags and attributes
each. The second limit is what bounds the time of a check, which grows with the tags and attributes and hardly with
the bytes. Finding a drawing that isn't in a fence is a step of its own (`rawSvg.ts`, `svgText.ts`) that only
`ReplyMarkdown` gives to the Markdown parser, so documents, boards, a person's messages and public pages parse as
before. The step goes on from where it stopped while text is only added, and an unchanged text isn't parsed again.
Text it has refused isn't read again for another `<svg`, and after eight drawings that never close the rest of the
reply is plain Markdown. It reads quotes before `<`. A drawing that never closes ends at the first empty line after
what was read of it, never at one between its prolog and its `<svg`, and one that words follow on its own last line
is no drawing, so every character of a reply is in a block or in the text around it. An empty line inside a quoted
value cuts only a drawing that isn't complete.
A drawing right under a line of words is taken only when no Markdown mark above it could still be open
(`openSpan.ts`): marks closed word by word on their line are fine, anything else leaves the text as it was. The
characters scanned grow with the text over a whole stream; each update still parses the rest of the Markdown and
looks once at each drawing found before. The server's speech follows
the same rules (`internal/speech/drawing.go`, and `blocks.go` for fences in lists and quotes), with the same limits
in UTF-16 units; `internal/speech/testdata/drawings.json` has what both must find and what is spoken.

What is a block of Markdown is decided in three places that must agree: the web app (`web/src/markdown.tsx`), the
reader of mentions (`internal/mention`) and speech (`internal/speech/blocks.go`). Two blank lines end a list item,
but not a code fence open in it: the fence asks its item for the lines after the gap, and gets them while they are
indented (spaces and tabs only) past the item's mark. `internal/mention/testdata/blocks.json` has the texts whose
visible mentions all three are tested with.

Drawings are checked one at a time with a turn for the page between two (`drawSvg.ts`), only within a screen of
what is shown, and released when they are further away; the frame keeps its size. With reduced motion set on the
device they stand still. Download saves the checked picture that is shown, so no script leaves in the file; Copy
gives the source as the agent wrote it. The file is made as `application/octet-stream`, so its address never opens
as a page of the app.

An agent's reply shows an HTML page as it looks, without anything it could do. The page is a closed `html` fence, or
a whole document that is a block of its own at the top level: an empty line (or the start) before it, `<html>` with or
without `<!doctype html>` first, markup right after that tag, and the first `</html>` with nothing behind it on its
line. A second `<html` or a code fence before that end leaves the text as Markdown shows it (`web/src/page/rawPage.ts`,
and `internal/speech/page.go` for speech; `internal/speech/testdata/pages.json` has what both must find).

The page is written again from what is known to be safe (`web/src/page/buildPage.ts`), never cleaned in place. The
browser parses the source into a document that loads and runs nothing; elements, attributes, CSS properties, CSS
functions, selectors and at-rules on closed lists are written out as text, and nothing else is. So there is no script,
handler, form, field, embed, media, `href`, `srcset`, `@import`, `@font-face` or `url()`, except `url(#id)` as the fill
or stroke of a shape. Links are words. A picture stays only as a checked PNG or JPEG in a `data:` address, six at most.
An inline SVG keeps its shapes and gradients. Nested rules are written out one by one. `@media`, `@supports`,
`@container` and `@layer` stay.

CSS is never changed as text. It is read once into tokens, in one pass forward (`cssTokens.ts`), and into rules and
declarations (`cssItems.ts`); values (`cssValue.ts`), selectors (`cssSelector.ts`) and at-rules are decided on tokens,
and `cleanCss.ts` writes the accepted ones with its own separators and escapes. What stood on the two
sides of a comment never joins, and what is left out is a whole token, declaration or rule. The result is then read again by
the same reader and must come out letter for letter the same (`readsTheSame`); if it doesn't, the code is shown.

What is written must not say something else than the source did:

- MathML keeps its structure. A formula with a part that isn't on the list, a list or a level with a number that isn't
  read, or a cell over more than 99 rows shows the page's code instead. Any other unknown element becomes a `span`
  with its class.
- A field is drawn, not written (`fields.ts`): its value, its hint, the chosen option or a tick, in an element with no
  behaviour (`x-input`, `x-select`, `x-textarea`; a form is an `x-form`). The page's styles for `input` and `:checked` are
  written for these names. A password is dots.
- A closed dialog or popover isn't written.

A page must not end blank either. A remote picture in a background leaves the other layers and the colour, or gray
where it covered the box and nothing else did, so white words on it can be read. When the page has a script, what
waits for one with `opacity: 0` and has a rule for a class nothing has yet (`.reveal.visible`) is shown as that rule
says. With nothing left to see (no words, picture or painted box, or all of it hidden outside a condition, `visible.ts`)
the code is shown. The card says in one line when parts were left out: a script, a style sheet, media, an embed, a
remote picture, a part of a drawing, or a field that can't be drawn. A page sets its own background; the frame is white
behind it.

The result goes into an iframe of its own with `sandbox=""` (no scripts, an opaque origin, no forms, popups or
navigation of the window) and a `default-src 'none'` policy that allows inline styles and `data:` pictures. A sandboxed
frame may still navigate itself through a link, and no policy stops that, which is why no address is written. The
sandboxes of the document previews are other components and stay as they are.

A page is at most 200 KB, 12,000 tags and attributes, 64 levels, 100 KB and 6,000 rules and declarations of CSS. Sizes
are checked before anything is read, and a class, title or other words of an attribute past 500 letters are taken out
first. Numbers that make a browser work without end (columns of a grid, variables that grow past 4,000 characters,
words made by a style past 700, columns of text inside each other), dashes shorter than 1 or not in pixels, shapes cut
by more than 24 points, backgrounds, shadows and animations taken with `inherit`, selectors that search inside other
values than names and words (`[href^=…]`), `:has`, `:nth-child(… of …)`, filters and blend modes are left out.

The browser's parser can make thousands of elements of one tag: a formatting tag such as `<b>` that is still open when
its paragraph ends is built again, attributes included, in each one after it. So before a page is parsed, one pass over
its source (`growth.ts`) adds up, at every later tag and text, the length of the formatting tags still open. It reads
tags as the browser does and counts too much rather than too little: an end tag closes only what is properly nested.
Where the source could be read in two ways (tags inside a `<title>` in a drawing or in a template, for instance), every
tag counts as open at every mark. Past 1,000,000 the code is shown, and so it is when one element has more than 256
attributes.

Everything that costs time draws from one budget for the whole page (`budget.ts`): each element, shadow, gradient,
effect, animated element, line with dashes, point of a cut shape and spanned cell, the widest table row times the rows,
and the steps to match a selector, which are the elements it may match times the steps for each (siblings, for `~` and
`:*-of-type`, and levels multiply). What an element passes on, such as dashes or a shadow of words, counts for all that
is inside it. Shadows of words also count their layers times the letters of the page, and dashes the length of all
lines over their own. Finding which parts scroll or are hidden draws from the same budget. A page over it shows its
code, and so does one that has taken 300 ms to parse and clean, checked at each element, style and step that spends. A
transition that would take more than half of what is left is left out. With nothing else in it a page can have some
3,000 elements. Whole pages of the kind an agent writes use less than a tenth of the budget. It bounds the work, not
the time on every device: a page inside it can still be slow to draw, and that the app stays usable then relies on the
browser drawing the frame in a process of its own, which browsers don't all do.

A page is built once its block has ended, near the screen only. With reduced motion set on the device its animations
end at once.

Nothing in the page has a tab stop but the frame and the first 20 parts that open (`details`) or scroll, in the order
of the page, so Tab always goes on to the app. `details` past them open with a click or a tap. The enlarged page and
the frame are named "Page: …" with at most 60 letters of the page's title, set apart from the text direction around it,
so a title can't pass for one of the app's own. With the keyboard inside the enlarged page, after a click in it or Tab
to it, Escape stays in the frame; Close, or a press outside, ends the view.
 What a script would have drawn isn't there; Code has the whole source.

The document viewer can switch between rendered Markdown and its source. HTML files
(`.htm` and `.html`, UTF-8 up to 512 KiB) use the sandboxed preview frame. An inert
template inside that frame holds the input. The viewer creates fresh elements for
text, headings, lists, tables and other allowed structure, copying no attributes.
Only relative links that resolve within the space get a click handler. Scripts, forms,
embedded content and external resources are omitted. The viewer stops at 20,000 nodes
or 64 levels of nesting and keeps the download available.

The app reads up to 512 KiB of UTF-8 text as literal text and renders PDFs up to 20 MB with
PDF.js, one canvas page at a time. The PDF worker loads on demand. The canvas preview offers
no document actions or links. Supported audio and video can seek with byte-range requests.
Each preview reads current or historical bytes through the authorized raw file route, with
the version from the file's metadata and the `at` commit for history. Native media requests
also carry the preview's expected account and login because the player cannot set request headers.

A Word file (`.docx`) is formatted and read-only. The library that reads it (`docx-preview`, with
`jszip`) is a separate chunk loaded when the first such file is opened. The service worker does
not precache it. An Office file is previewed only if it is within 20 MB, expands to no more than 100 MB over
at most 2000 parts (the archive is read through once, stopping at the budget, before the renderer
sees it), and the renderer does not draw HTML embedded in the archive. The preview of a version
is drawn again when the file's version changes, and a download that outlives the person who
asked for it is dropped. The alternative, converting
with an office suite on the server, would put a very large program that parses untrusted files
into the image, with its own sandbox, CPU per view and a cache with access rules; the browser has
none of that to keep, and nothing leaves it.

The rendered document never enters the app's DOM. It is written into an `<iframe>` whose `sandbox`
is `allow-same-origin` alone (no scripts, forms, popups or navigation), whose own policy
(`default-src 'none'`, inline styles, `data:` and `blob:` images, `data:` fonts) lets it fetch
nothing, and in which a click on a link opens only an `http` or `https` address, in a new tab with
no opener. `allow-same-origin` without `allow-scripts` is what lets the app write into the frame
while nothing inside can run. Files over 20 MB, and files the library can't read, show a notice
and keep the Download link. The code is `web/src/knowledge/preview/`. A PowerPoint file
(`.pptx`) uses that same frame and those same limits, and shows
the file's cover picture when it has one plus a read-only outline of each slide's title, bullets and
speaker notes. The preview shows file details for `.ppt` and `.odp`.
An Excel workbook (`.xlsx`) uses them too, with a tab per sheet: each sheet is drawn as a read-only
table of the values Excel saved — number, date and percentage formats in the person's language,
merged cells (clipped to those same limits, so a workbook cannot make the preview enumerate more
than the window shows) and column widths — and no formula is ever evaluated, so a cell shows what
it held when the file was last saved (the page says so). Cell styles are kept where they change
what the table looks like — bold, italic, underline, font size and colour, solid fills, borders
and alignment, each from the file's own fonts, fills, borders and cell formats, with colours by
ARGB value, by the legacy indexed palette, or by the workbook's theme part with its tint — and
every colour is rebuilt into CSS from closed lists, so nothing from the file reaches the frame as
a URL or a script; row heights are kept too. At most 50 sheets, and 5000 rows by 200
columns, are drawn. The download has the complete workbook. The preview shows file details
for `.xls` and `.ods`.

### Charts, numbers and tables in a reply

An agent shows data in its reply as one JSON object in a closed `taskto-view` code fence. Nothing else is
taken: not raw JSON, nor another fence. The values are literal. There are no bindings, functions, actions,
records, markup or addresses, and an unknown field refuses the whole view.

| `type` | Fields |
|---|---|
| `chart` | `title`, `variant` (`line`, `bar` or `area`), `x` (1 to 120 texts), `series` (1 to 6 of `name` and `values`, a number or `null` for each `x`, not all `null`); `unit` and `stacked` may be left out |
| `stats` | `title`, `items` (1 to 8 of `label`, `value`, a text or a number, and `unit`, which may be left out) |
| `table` | `title`, `columns` (1 to 12 texts), `rows` (1 to 200, each with a text, a number or `null` for each column) |

The source is at most 50,000 bytes, a title 120 characters, a label, name, `x` or text `value` 80, a unit 16 and a
cell 300. Text is one line, and only a cell or a unit may be blank. The marks that turn the direction of text
(U+061C, U+200E, U+200F, U+202A to U+202E and U+2066 to U+2069) are refused, since they can make an amount read as
another; Arabic and Hebrew need none, as each text is shown apart from its neighbours. A number is zero or from
0.000001 to 10^15 in size, and one too small for the reader to tell from zero, such as `1e-400`, is refused.
A key written twice is refused. Text like `2026-09-01`, `2026-09` or `2026-W36` is shown as a date.

`readReplyView.ts` is the check in the chat and `internal/speech/view.go` the same one for speech;
`internal/speech/testdata/views.json` has what both must take or refuse and what is spoken, and `viewValues.json`
beside it how a number (at most 10 decimals, half rounded away from zero) and a date are shown and spoken. What is refused, cut or
never closed shows as its code, whole. Documents, boards and public pages show the fence as code.

## Integrations with outside services

An app can't call an outside service, hold a secret or receive a webhook by itself, and the
server never lets it: a workspace's admin connects an account at a provider, and an app asks for
a **slot** of a kind (today `payments`) that the admin binds to that account. Everything that
touches the provider is Go code in `internal/integrations`, a closed registry (Stripe and Square)
with fixed hosts and a fixed set of operations. A definition has no place for a URL, a header or a key. The guide for admins and app builders is
[integrations.md](integrations.md); this is the shape of it.

- **The account** is a row of the workspace with its secrets sealed by `server.key`, write-only
  through the API. Its limits (the largest payment, the currencies) and the spaces that may use
  it are the admin's. Calls leave through an egress policy of their own (`-integration-egress`,
  `public` by default) and the adapter's host pinning.
- **The approval** ties an app to an account. The server works out a **contract** from the app's
  draft (what it sends out, which fields a payment may write, and with what), an admin approves
  its hash through a queue that shows nothing of the app's records, and publish, rollback and
  every run check it again. A copy of an app, or an installed template, has no approval.
- **Out:** the `create_payment_link` effect runs in the app's outbox as the user who acted and
  keeps a reference per payment link, written ahead of the call, so a crash or a timeout can
  never lead to a second payable link; an unknown outcome waits for an admin.
- **In:** `POST /hooks/<public id>` verifies the provider's signature over the raw bytes, stores
  the normalized event once and answers; a worker applies it later through the **system writer**
  (`internal/apps/system.go`), the one path that changes a record without a user, bounded by the
  approved contract and checked at the moment of the write. Its history entry names the
  integration, not a person.
- **Not here:** card data (hosted checkout only), raw webhook bodies, refunds made from TaskTo,
  and any call a model composes.

## Live updates

`internal/live` is the building block for anything several people see change together (a whiteboard, cursors, presence). It has no routes of its own: a feature mounts them.

- **SSE down, JSON POST up.** A feature's `GET …/spaces/{space}/<resource>/{id}/live` is wrapped in `access.Checker.RequireSpace(access.Read, …)` and calls `Hub.Serve`; its writes are ordinary `POST`s wrapped in `RequireSpace(access.Write, …)`, so the CSRF guard and the access checks apply to them as to every other state change, and call `Hub.Publish`. The GET only reads. A WebSocket is reconsidered only if cursor traffic proves too heavy over POST.
- **One process.** The hub is in memory: exactly one server process uses a data directory, so there is no fan-out across processes.
- **Topics by space generation.** A `Topic` is a kind, a space, the space's `Generation` and a resource. A space that is removed and later takes the same ID has another generation, so it never receives the old topic's events, and a stream opened for the old one fails its next check.
- **Order and gaps.** Each topic numbers its events (`seq`, from 1 while someone is subscribed). A stream starts with a `ready` event carrying the topic's current number, so a client knows where it joined and sees a gap as a missing number.
- **A slow reader is dropped, not waited for.** Each subscriber has a bounded buffer (at least two events). When it overflows, the hub discards what is queued, keeps the `ready` event if the client has not read it yet, queues a `resync` after it and ends that stream; the client reloads its state and reconnects. Nobody else waits. The stream keeps its slot of the per-person cap until its handler has returned, however it ended (an overflow, a revocation or a cancelled session included), because `Serve` releases it only when it returns.
- **Access is checked on connect, at every write and while idle.** `Serve` runs the feature's `recheck` after the subscription is registered, every 30 seconds, and inside the one function every write goes through (`eventWriter.deliver`): under the stream's write lock it refuses a stream whose context ended or that was revoked, runs `recheck` for an event that carries data, arms the write deadline after the check (a slow check does not use up the write's budget), checks the context and the revocation once more, writes, and clears the deadline once the flush completed (so a slow check or an idle gap never meets an expired one, which on HTTP/2 would reset a healthy stream). An access check that runs after a removal committed therefore denies, whatever ended the access (a removal from the workspace, a role the feature's resource check denies, a replaced space); a feature whose resource needs more than space access passes a stricter `recheck`, and checks the same right in its POSTs. A removal with a hook revokes at once: a removed space member's streams end through `access.Checker.OnMemberRemoved` (called after the removal commits) and `Hub.EndUserIn`, and a revocation detaches every matching stream and closes its revoked signal before any hook runs, so each of them refuses a write already taken even while the hook waits on another's write lock; a hook that returns has ended the stream's context, which also ends a `recheck` in progress, cut a write in flight short with a past deadline, and waited for the write lock, so no write starts after the hook returned; the hub also discards the queue. Signing out, disabling the account or an expired session ends the stream's context through `auth.Service.WatchSession`, and the writer refuses writes once it ends. A stream's slot is released last, after its writer's cleanup. A change of access with no hook is seen by the next write's check or the periodic one; a write that passed its check before the change committed was authorized when it began.
- **Presence is the hub's memory and nothing else.** A feature that serves with `ServePresent` gives the hub an opaque description of the person (at most 512 bytes of JSON with their id in it). The hub announces the stream only after the connect-time `recheck` passed: the newcomer gets a `presence` event with everyone announced, the others a `join` for the person's first stream and a `leave` when their last stream is detached, however that happened (the client left, the session or access ended, a revocation, an overflow). The `presence` list names everyone announced on the topic, however many, and no event is over `MaxEventBytes`: the list is sent as one or more `presence` events (`{"members":[…],"last":false}`, the final one `"last":true`), in order, in one step and to the newcomer only, each as many people as fit in the limit, so nobody is left out and no event is too large; a stream whose buffer cannot hold all the parts is ended with a `resync` instead of being given half a list, and a client takes no one as present until the part with `"last":true` has arrived. `PublishExcept` sends an event to everyone but one person, for events about oneself such as a pointer; an event that someone is left out of is not numbered: it carries `seq` 0 and does not advance the topic's number (so is the `join` the others get for a newcomer), because a number the excluded person was never sent would look to them like a missed event, and the numbers every stream sees stay consecutive; `Present` says whether a person has an announced stream on a topic. Nothing of it is written anywhere.
- **Caps and shutdown.** A person has at most 16 live streams across topics (`too_many_streams`, counted apart from the conversations' own). Beside the per-person caps the operator may set per-instance ones (`internal/instancelimits`, off by default, [sizing.md](sizing.md#per-instance-limits)): open streams (`instance_streams_full`, one counter shared by this hub and the conversations' streams), agent turns (`instance_turns_busy`, taken in `budgets.LimitTurns`, the gate every turn is admitted through, never cutting a running turn) and the search index's documents. On shutdown `Hub.EndStreams` ends every stream and refuses new ones (`live_closed`), so the drain finishes.
- **An event** is a type, no more than 64 characters and never `ready` or `resync`, and JSON data of at most 64 KiB. Anything else is refused by `Publish`, which copies the data it validated, so a caller may reuse its bytes.

A whiteboard ([whiteboard.md](whiteboard.md)) is the first feature to use it: its stream's `recheck` is `live.RecheckSpace` plus a check that the board's row still exists and its document isn't deleted, so a board whose document was removed ends its streams.

## One database connection at a time

A goroutine that holds a database connection (a transaction, a `sql.Conn` or rows it hasn't closed)
never takes another from the pool. The pool has no limit, but a goroutine that holds a write
transaction and writes on a second connection waits for its own turn to end, until its five seconds
are up ([below](#how-writes-wait)). It is also what makes a check worth its
place in a transaction: a check on another connection reads another moment of the database.

- **Pass the transaction down.** `access.Checker.On(tx)` and `agentpolicy.On(policy, tx)` give the same
  checks reading through the transaction, and what else is needed inside one takes the transaction or a
  small query interface (`boards.Service.ListBoardsTx`, `conversations.Service.ReadableIn`,
  `msgsend.ChannelLister`).
- **Close rows before asking more.** A list that needs a query per row reads its rows into a slice,
  closes them, and then asks.
- **Read first what can't share the transaction.** Admitting a paired computer's change reads the
  policy and the spaces kept off computers before its write transaction begins, and that transaction
  checks the call's admission again. The knowledge base is never called inside a transaction: it looks
  up the space's row in the pool and reads git. A starter pack's plan and a whiteboard's save end their
  transaction, read the document and begin another that checks what the first one saw.

The build tag `dbguard` enforces it. `internal/db` then notes which goroutine holds each connection, and
a goroutine that takes a second one ends the test run with exit code 3 and the stacks of both. `make check`
and CI's two Go test jobs run the tests with the tag, and so do the agent integration tests, for the
servers they build as well (tests in `cmd/taskto` check that they do). No release or image is built with
it. The race jobs run without it: the Go test jobs already run the same tests with it, and the race
detector makes them slow enough as it is.

Code that takes a connection only when the server wires it, or only in one mode, says so with
`dbguard.WillConnect()` (`internal/db/dbguard`, a package with no dependencies). It does nothing in the
server's build, and under the tag it ends the run when the goroutine already holds a connection. The
knowledge base's space check and `cliaccounts.Service.Usable` call it, so a test sees a nested use there
even when its own setup leaves the check out. A test that acts as somebody else in the middle of a
transaction does it in `dbtest.Apart`, on a goroutine of its own, as the hooks of `db.OpenHooked` do.

What the guard can't see:

- a nested use that no test reaches;
- a goroutine that waits for another one which needs a connection;
- a goroutine that uses a transaction another one began: the connection counts for the one that took it;
- a `sql.Conn` that the pool opened for a waiting request, until its first use;
- a database that isn't opened through `internal/db`: some test fixtures of `internal/nodes`,
  `internal/conversations` and `internal/schedule` open their own.

## How writes wait

SQLite runs one write transaction at a time. Its own wait for the lock is a poll with growing pauses, up
to 100 ms, so whoever asks at the right moment gets it: under many writers some wait for seconds while
later ones go through. `internal/db` therefore puts a first-come line in front of it (`writequeue.go`).

- **What waits.** A write transaction takes its turn before `BEGIN IMMEDIATE` and gives it back at its
  commit or rollback. A write outside a transaction takes one for the statement, and a write that returns
  rows (`RETURNING`) keeps it until the last of its rows is closed. Inside a transaction nothing waits again.
- **What doesn't.** Reads, read-only transactions, `PRAGMA` and pings never wait in the line, so they
  answer while writers wait. `verbOf` (`verb.go`) tells a read from a write by the statement's own verb, and
  a verb it doesn't know counts as a write. A write it took for a read would only miss the line: SQLite's
  lock and its wait are still there.
- **How long.** Five seconds in all (`_busy_timeout`). A write that waited 100 ms or more in the line leaves
  SQLite only the rest of its five seconds. A wait that runs out is a busy error like SQLite's own
  (`db.IsBusy`), so it is counted once and answered with `503 busy_retry`, and a caller whose context ends
  leaves the line at once with the context's error.
- **Other processes.** The line belongs to one opened database. `taskto backup`, `taskto conversations` and
  any other process on the file still meet the server's writes at SQLite's lock, whose wait is unchanged.
  While another process holds the lock, only the first write of the line polls for it and the rest wait
  behind that one, so a process that writes without pause slows all of the server's writes.
- **The turn always ends** with the transaction, statement or rows that took it, on every error and on a
  panic. The next use of the connection, or its close, is the safety net.

Two uses are refused with an error, because the line couldn't follow them: a write in a transaction begun
with `sql.TxOptions{ReadOnly: true}`, which SQLite itself would let through, and a transaction begun with
the text `BEGIN` or `SAVEPOINT` instead of `BeginTx`. A savepoint inside a transaction is fine.

The connection pool has no limit, and 16 idle connections are kept. A limit would let waiting writers hold
every connection, and reads and `/healthz` would then wait behind them.

## Load testing

`cmd/taskto-load` (with `internal/loadtest`) measures a running server from outside, over its HTTP API only. It is a separate program that the server never links, it uses synthetic users, spaces and content, and its results hold counts, durations and the hardware block, never content. How to run it and read its results is in [load-testing.md](load-testing.md); what it measured on two machines, what it did not test and what gave first are on [sizing.md](sizing.md#tested-profiles).

What the backup schedule can lose (RPO) and what a restore consists of (RTO) are on [sizing.md](sizing.md#recovery-how-much-can-be-lost-and-how-long-a-restore-takes), from the schedule in `internal/backup/schedule.go` and the load tool's recovery scenarios.

## Estimated model cost

`internal/usageprices` turns the token counts of `internal/usage` into an estimated cost, from prices an admin entered, or, until the admin has one in force for a day, from the defaults bundled with the server (`defaults.json`, embedded and never fetched at run time: list prices of the CLIs' common models with the day they were checked and a source page per engine, parsed and validated strictly at start, and an invalid file is logged and ignored, never partly used); the figure is never the provider's bill. A workspace has one price table in one currency, saved as a whole new version on every change with the UTC day it takes effect (`usage_price_versions`, `usage_prices`; an update trigger refuses an edit in place), so the estimate of a day uses the version valid on that day and a change can't rewrite the past: after the first version, a new one takes effect today or later (the UTC day is read after the write lock is held, so a save that waited past midnight can't reprice the day that ended; the latest version of a day prices the whole day, usage recorded earlier that day included), and nothing in the table points at the account that saved it, which the audit log records, so deleting an account never touches a version. The defaults apply to a day only when no admin version is in force for it (an admin's version, even an empty one that clears the table, wins entirely for its days, so clearing never brings a default back) and only to a workspace that has no version or whose currency is the file's, so a euro workspace is never priced with dollar defaults. Each priced group of an estimate says whether its price was the admin's or a default (`price_source`), and the price screen marks defaults with the day they were checked until an admin saves them as a first version, which is an ordinary audited save. Prices are whole millionths of the currency's major unit per million tokens (`currency.ParsePrice`), and a cost is `tokens × price` summed as `math/big` integers and written as exact decimal text, never a float. A usage row the table can't price (no model, no entry or no price for it, or a count it needs that the engine didn't report, or that only some of the turns in the row reported: `agent_usage_daily` keeps a `*_partial` flag per count) is counted and listed as unpriced with its reason, never as a zero cost. The four counts are priced as disjoint kinds: Codex and Antigravity count their cache reads inside their input, so the estimate subtracts them first (`usage.CacheReadInInput`). A row with no user (a workspace's own spend) is its own entry, never an error. The estimate reads currency, schedule, usage and names in one read transaction. Enforcement of a budget is a later step: this package only reads and writes prices and reports estimates, for admins, with a browser session ([API](api.md#model-price-table-and-estimated-cost)).

## Organizations

A server has at most one organization (`organizations`, migration 0312, a unique index on a constant), made by the operator. It groups workspaces (`organization_workspaces`, a workspace in at most one organization) and names its org admins (`organization_admins`, a person the operator grants or removes, themselves included; the operator is not one by being the operator). The grouping and the role are not access: no query joins spaces, documents, records, conversations or cards across workspaces, a workspace joining or leaving changes no member, role, space or token, and an org admin reads a space only through a membership of the space, as a workspace admin does. There is no federation: nothing is shared or searched across the organization's workspaces. The operator's routes (`internal/auth/organization_http.go`, `RequireOperator`, session only) check the operator and the account again in the write's own transaction and record their audit event there, each in the log of the workspace it concerns ([API](api.md#organization), [audit](audit.md)). An org admin's routes (`/api/organization/…`, `internal/auth/organization_admin.go`) are the only door the role opens: they act on a workspace of the organization through the workspace admin's own membership code (role change, removal, invitations, the last-admin guard included), with the actor's role and the workspace's place in the organization checked again in each write's transaction (the setup workspace never qualifies, because an admin seat there is the operator role), and mark the audit event `org_admin`. The organization also carries defaults for the storage quotas and the workspace creation mode (`organization_defaults`, migration 0321, no row meaning none), changed only by the operator (`PATCH …/organization/defaults`, audited as `organization_defaults_changed` in the same transaction); they are ceilings and never grants: the value in force for a workspace of the organization is the stricter of the default and the server's own setting (`quota.Service.Effective`, read inside each quota check, and `Service.effectiveCreationMode` in `internal/auth`, which holds a person who is a member of any workspace of the organization to the stricter creation mode), and a workspace outside the organization keeps the server's ([quotas](quotas.md#organization-defaults)). An org admin grants themselves nothing (no invitation to their own email, no change of their own role, no acceptance of an invitation they made), their invitations are marked `by_org_admin` and end with the role or the workspace's place in the organization, and their reads authorize and read in one snapshot.

## Benchmarks

The Go benchmarks (`make bench`) and how to read, record and not over-read them are in [benchmarks](benchmarks.md).

## Starter packs

A starter pack is a closed, versioned JSON file in the binary that lists a shared space with boards and a
glossary, workspace skills and references to bundled app templates, in English and Brazilian Portuguese. The
parser (`internal/starterpacks`) refuses unknown fields and anything outside the limits, and checks skills, the
glossary and template references with the validators the rest of the server uses. It holds no secret, link,
address, person or record, and nothing in the server applies a pack yet: the ledger of applied packs and the read-only preview of what an apply would do are in place ([starter packs](starter-packs.md#the-ledger-and-the-preview)).

## Scheduled work

Timed work for people (a card's due-date reminder, an app's scheduled
action; an integration's polling has a worker of its own, [integrations](integrations.md#reconciliation-polling)) runs on one general scheduler, `internal/schedule`, not on tickers of its own. It is a
library and a worker in the server process (the data directory has one server, so one worker, and
no extra process); it has no feature of its own.

- **Jobs are rows.** A job in `scheduled_jobs` has a kind, the user it runs for, its workspace (and
  space), a small JSON payload of IDs and settings (no secret, no copy of what people wrote), when
  it is due, and optionally a fixed interval for one that repeats. The kinds are a closed list: the
  Go code of each feature registers a handler for its kind at startup, before the worker starts,
  and nothing else can name one. A **dedupe key**, unique per owner and kind, names what the job is
  for, so the same reminder can't be scheduled twice; `Schedule` leaves an existing one alone,
  `Reschedule` replaces it (and re-arms one that already ran), `Cancel` removes it, `CancelMatching`
  removes those of a kind whose key matches a pattern, and `Relocate` moves a pending or running
  job to another space of its workspace without a new revision. All take the caller's transaction,
  so a job is made, moved or removed in the same commit as the change that needs it, and a
  rolled-back change leaves no job.
- **At least once, safe across restarts.** The worker takes a due job with a lease and runs its
  handler with a time limit. A server that dies leaves the job running until the lease ends, and
  the next server (or the same one, restarted) takes it again, so a handler runs more than once
  for an occurrence in that case and must be idempotent. `Job.Occurrence()` is the same on every
  try of an occurrence, and is the key of whatever a handler makes (a notification's dedupe key, a
  card's origin); it includes the job's revision, which a reschedule raises, so work scheduled
  again for the same time is a new occurrence. Each claim raises the job's lease token, and so does
  a reschedule: a worker that was too slow, or whose job was changed or cancelled under it, can't
  finish it for anyone else. The outcome of a try is also dropped if its lease had ended, checked
  with the token and the state under the write lock; the expired lease is recovered like a crashed
  worker's. A handler must honour its context: a try that returns after its time limit has failed,
  even with `nil`, and stopping the server waits a bounded time for a handler that ignores it.
  Failures are tried again with growing waits up to a bound that counts crashed tries too; a job
  that used them all has failed and stays listed with its last error. A recurring job runs once
  when due however many occurrences passed while the server was off, and keeps to its grid.
- **Access is checked when the job runs, as its owner.** What a person could do when they
  scheduled something says nothing about what they may do later. Before a handler is called the
  worker checks, through `access.Checker`, that the owner can still read the job's space (or, with
  none, belongs to its workspace); otherwise the job fails and the handler is never called. That
  is a floor: each handler checks the rights its work needs, as close to the write as it can, and
  stops the job by returning `schedule.ErrAccessLost`. Nothing runs with the authority of whoever
  scheduled it or of the server, which is the rule the apps' effect outbox follows too.
- **Bounded.** A person has at most 1000 jobs waiting or running, counted at every change into
  those states (a finished job scheduled again too) by the statement that writes, so concurrent
  callers can't pass it; a payload is at most 16 KiB; a recurring job repeats at most once a minute;
  a job is due between the years 2000 and 8999 (its stored time sorts as text, and the database
  refuses any other); and finished jobs are purged after a week.
- **Cheap to poll.** Partial indexes order the pending jobs by when they are due and the running
  ones by when their lease ends, so a poll reads the first row of each and a queue of finished jobs
  costs nothing (`EXPLAIN QUERY PLAN` is checked in a test). The worker runs bounded batches, so
  cleanup gets a turn however long the queue is, and fails a row whose time can't be read instead
  of stopping on it.
- **Wall-clock calendars.** `schedule.Calendar` describes a local time or an interval of at least
  an hour, an optional set of weekdays, and an IANA time zone. `Next` returns the next UTC
  occurrence: a time in a spring-forward gap runs at the first instant after the gap, and a time
  in a fall-back overlap runs once at its first instant. A feature stores the calendar with its own
  settings, schedules a one-off job at `Calendar.Next`, and reschedules the following occurrence
  in the handler's transaction after confirming the job is still current, as
  `notifications.digestNext` does. The database job remains a single due time, so retries retain
  the same occurrence and idempotency key.
- **Second user: continued replies.** A continue's attempt (`continue_attempts`) has one job of kind
  `conversation.continue`, keyed by the attempt's random id, made in the transaction that writes
  the attempt and due once the attempt's admit-by time and margin have passed; it repeats every
  minute until the attempt ends. The handler is idempotent: it reads the agent runtime's record of
  the attempt by its id, then records an admitted attempt's search and usage through the same step
  the request's own answer runs (each state change is a conditional update in the transaction that
  does its effect, so it happens once, and a failing usage insert is logged without keeping the
  final reply from being indexed), marks one the runtime never admitted refused, and gives up on one
  it can't settle after two hours (`lost`). Each write it makes first asks `schedule.Claim` in its
  own transaction (`Holds` and the owner's access, read in that transaction), so a job that lost its
  claim (its owner left or was disabled, its lease ended) writes nothing.
  It runs as the conversation's owner, so a disabled owner's attempts wait, and it checks that the
  job's owner is the attempt's owner. It returns `nil` to be asked again at the next run, so a
  runtime that is down, or an agent that is off, costs no failed tries. A turn that outlives one run
  is waited for in slices shorter than the handler's time limit. When the attempt ends, the same
  transaction cancels the job, which frees its place of the person's bound, and makes one job of
  the server's kind `conversation.expire` (keyed by the attempt, due an hour later, counted in the
  server's own bound, with no owner check, so a disabled owner's ended attempts expire too); that
  job deletes the ended row and itself, so retention does not wait for another continue. When the
  server's bound is full the expiry job is not made and the next continue removes the row. A member
  who leaves the workspace takes their jobs with them, so a trigger removes their ended attempts
  in the same transaction.
- **Third user: an app's schedules.** A live release that declares `schedules` has one
  `app.scheduled-action` job per schedule, for the person who published it, keyed by app and
  name, with only those two in its payload. The jobs are made, moved and cancelled in the
  transactions of publish, rollback, archive and move, and removed by a trigger when a schedule or its
  app goes. The handler re-reads the schedule row and the live release, runs the `insert` action
  through `apps.Service.RunAction` as the runner (so the app's access check runs again at the write),
  with an operation key made from `Job.Occurrence()`, and plans the next occurrence only in a
  transaction where `Holds` is true ([api.md](api.md#schedules-of-an-app)).
- **Routines.** A person's routine (`internal/routines`, [api.md](api.md#routines)) has one
  `routine.run` job, keyed by the routine and holding only its id, made, moved and cancelled in the
  transaction of the create, calendar change, resume, pause and delete that needs it (a rename
  leaves a live job alone and makes a missing one), and made again at start for every unpaused
  routine whose job is missing or finished (`Reconcile`, which also re-arms the `routine.finish`
  job of every open run). The routine applies its own optional `once_on` or inclusive `end_date`
  around the scheduler's wall-clock calculations. When no next occurrence remains, the claimed
  handler removes the run job and records the open occurrence's `final_run_id`. Its finish job
  pauses the routine when that run settles, so provider retries still work. A schedule change
  clears the link so a late finish cannot pause the replacement. A final occurrence with no
  open run pauses immediately. Both kinds are registered with `Register`, so the scheduler checks the
  owner's access before each handler. Every write of a run goes through `Claim` in its own transaction
  (the run row and its `routine.finish` job, the move to `running`, the end, the timeout mark, the next
  occurrence), so a job replaced, cancelled or whose owner lost access writes nothing. The run handler
  reads the routine again and, in one claimed transaction, records the run (`routine_runs.occurrence`,
  unique, made from the job's occurrence) with its `routine.finish` job, which also recovers a run
  left `starting`; a scheduler with no room fails the run there, before any turn is sent. It asks
  `conversations.Service.Start` once for the origin key `routine-run:<run id>` with a guard that
  `Start` runs in the transaction that writes the conversation and again in the one right before the
  turn is submitted: the claim, and the run still being `starting`. The runtime's conversation is made
  with the same key, so a retry finds it (`agent/src/index.ts`, `requestId`), and a retry's submission
  carries the origin's request id. States of a run: `starting` (opened) → `running` (turn sent,
  clock restarted) → `done` or `failed`; `starting` → `failed` for a start that cannot work or after 30
  minutes without an answer; a pause or calendar change deletes a `starting` run whose turn was not
  sent. The finish job drives `starting` and `running` runs: it asks for the outcome every 30 seconds,
  ends the run in one claimed conditional update, and for a turn still going 30 minutes after it was sent
  it first writes the timeout code, then asks the agent to stop, and only then ends the run. The same transaction that ends a run adds the owner’s notice according to the selected mode; `routine_notify` binds an agent request to the open run by its conversation origin. `routines.Starter` (`Start`, `Outcome`, `Stop`) is the
  whole of what the package needs from conversations, so other work that starts a turn with nobody
  present can use the same shape. `taskto restore` pauses every active routine and removes their jobs
  (`routines.PauseRestored`) in the transaction in which it ends unfinished work, under the data directory's
  lock. So no server sees them active, and nothing is left to repeat at a start
  ([install.md](install.md#restore)). There a `starting` run of the built-in agent becomes `running` when its
  conversation has the submission, so it is only followed, and is deleted otherwise. These steps run
  without foreign keys, so they clear every reference to a row they delete themselves.
- **First user: due-date reminders.** A card with a due date and a person as its assignee has two
  jobs for that person, `card.due-reminder` and `card.overdue`, keyed by the card. They are made,
  moved and cancelled in the transaction of the card change that needs them, and their handlers
  make a `card_due` and a `card_overdue` notification once per person, card, kind and date
  ([api.md](api.md#due-date-reminders)). Every path that changes a card shares the one scheduler
  (the command gives it to the HTTP server too), archiving a board or space follows through a hook
  (`access.Checker.OnArchiveChange`), the schema drops a person's jobs when they lose access to
  the space or workspace (`0038`) and hooks in the transaction that adds them back make them again
  (`access.Checker.OnMemberAdded` for a shared space, `auth.Service.OnMemberAdded` for a workspace;
  neither package knows the boards), and the server schedules the jobs of cards dated before
  reminders existed when it starts (`boards.Service.ReconcileReminders`). Their time is 08:00 on the
  wall clock of the assignee's time zone (`users.time_zone`, `0047`), worked out from the card's date
  with `schedule.LocalHour`; a change of a person's zone reaches the jobs through a hook in the
  transaction that stores it (`auth.Service.OnTimeZoneChanged`: `boards.Service.SyncTimeZone` and
  `notifications.Service.SyncTimeZone`), so auth knows no feature that is timed by it.
- **Second user: reminders of app records.** A record of an app whose live release declares
  [reminders](api.md#reminders-of-records) has one `app.record-reminder` job for each reminder, for
  the person who created it, keyed by app, record and reminder name and holding only those IDs. The
  jobs are made, moved and cancelled in the transaction of every write of a record
  (`apps.Service.syncRecordReminders`: an action, a system write, a restore) and of what changes
  who is reminded or when (`syncAppReminders`: a release, a rollback, an app archived or moved; the
  same hooks as the boards' for a space archived, a member added and a time zone changed). An app's
  roles changed (`access.Checker.OnAppGrantsChanged`) and an account enabled again
  (`auth.Service.OnMemberEnabled`) can mean thousands of records, so their hooks do no such work in
  the transaction of the change: they write a request (`app_reminder_resyncs`, one row for the app
  or for the person in a workspace) and queue the one
  `app.reminder-resync` job of the server, owned by the account with the lowest id, whoever asked,
  so a burst of changes in any number of workspaces shares one job and none is refused for want of
  room. Because the request is written with the change, a change that is rolled back leaves none and
  one that commits always has it. The job does the same sync in batches of 200 records, each in a
  transaction of its own that first asks `Holds` (a claim that was replaced writes nothing), asks for
  access as it is then and moves the request's cursor with it, so a restart goes on where the last
  batch stopped and a new change of the same app or person starts the walk again; the request goes
  with the last batch. The batch syncs with the time it runs, as every sync does, so a
  reminder that is already due when it runs is not sent by it: one that fell due between the
  commit of a grant or an enable and the batch, a few seconds, is accepted as missed, and a
  request carries no time of its own to place it later. The job stays when the
  person who queued it leaves the workspace (the membership trigger spares it, as it does the purge
  of an account), passes to the next account in the transaction that removes its owner (a trigger on
  `users`), and is queued again at every start for any request left, whatever state a crash left the
  job in (`apps.Service.ReconcileReminderResyncs`). A request that fails is kept, with the time before which it is
  not tried again (`retry_ms`, a minute on the scheduler's clock, so it has one try per minute
  however much other work keeps the job running), and after five tries is set aside, and the others
  go on; a run that ends with work left queues itself again, for the earliest time a request is
  due. A reminder that finds the person already at the limit of waiting jobs is recorded
  (`app_reminder_catch_ups`, one row for the person, the workspace and the app) and placed later by
  one periodic `app.reminder-catch-up` job of the server, every 15 minutes, owned by the account
  with the lowest id and kept in the workspace with the lowest id. It is reserved, so a full pool of
  the person's other server jobs cannot keep it from running, and the membership trigger spares it,
  as it does the re-sync. Removing its owner hands it to the next account, and removing its
  workspace hands it to the next workspace, both in that transaction; a start queues it again if the
  row is missing or is not waiting to run (`apps.Service.ReconcileReminderCatchUps`). Each pass reads the
  waits again, syncs one app per transaction and removes that wait only when nothing of the app
  still needs a slot, and a failure of one app is logged without ending the pass. The reminders of a person whose access was
  just given or taken are placed or cancelled when the job runs, a few seconds after the commit;
  until then the handler's own checks decide, as they do for every reminder. A sync first cancels the jobs of reminders the live release no
  longer declares (`Service.CancelMatching`), so they never hold the slot of their replacements, and
  an app that moves has the space of its unchanged jobs changed in place (`Service.Relocate`, which
  keeps the occurrence: a job that was claimed or awaits a retry is told once). The wall-clock time
  is resolved with `schedule.LocalTime`, hour and minute together. The handler
  (`apps.Service.remindRecord`) trusts none of it: it asks `Holds`, the creator's access to the
  space the job is in now and the app, the live release, the record and its condition and the time
  again, and makes an `app_reminder` notification keyed by `Job.Occurrence()`; the scheduler
  authorizes a claimed job in the space the job is in when the check runs, so a job that `Relocate`
  moved after its claim is not ended as access lost by its old space. The notification's text is read
  from the record when the inbox is (`notifications.ReminderSource`, which `apps.Service`
  implements, because `internal/notifications` can't import `internal/apps`).

## Agent safety

Agents read text other people wrote, so any of them can carry a prompt injection. One
injection must not become root, or read every secret of a team
([agent-safety.md](agent-safety.md)):

- **No root, no sudo.** The sidecar, the CLI workers' CLIs and every command they run are
  never root and can't escalate: the server and the worker check this at start and refuse,
  and the CLIs run with `no_new_privs`, as a Unix user of their own in `container` mode.
- **No secrets in agents' environments.** A CLI gets a clean environment and only its user's
  own login. Secrets stay with the server, which uses them in tools it runs for the
  conversation's owner.
- **Permission prompts.** A CLI asks before it runs a command or edits a file, and the question
  reaches the conversation's owner in the web app. Only the owner turns this off, for one
  conversation or as [their own default](agent-safety.md#a-personal-default) for the chats they start. Antigravity can't ask, so it runs only where the owner did.

### Approvals of tool calls

What two kinds of approval of a taskto tool's call share is `internal/toolapproval`: the hash of
a call over canonical JSON (key order and whitespace never change it), the generation of every
space its arguments name, the summary shown to the owner (at most 2 KiB, every target whole or
no question), the life of a question (20 minutes, and for a computer turn no later than the turn's deadline) and its
caps. The computer turns' approvals (`internal/cliaccounts/nodeapprovals.go`, bound to a turn on
a paired computer, [paired-computers.md](paired-computers.md#approval-of-tasktos-tools-enforced-by-the-server))
use it. Its store, `agent_tool_approvals`, is for the built-in agent's calls of a class an admin
makes mandatory to approve, bound to a conversation: `Ask` (an identical live call gets the same
row), `Answer` (only the conversation's owner, in their workspace), `Claim` (one statement that
marks the single `allowed` row for the exact call `used`, with its expiry in the `WHERE`), `Holds` (the claimed row
read again around the call), `Retire` and `Expire`, and an `Ask` of a call the owner denied in the last 5 minutes
(`answered_at`, migration 0340, which the database insists on for every answer and keeps within the question's life; `held_at`
marks the first refusal, so the decision is counted once) is refused instead of being a new question, and a trigger deletes a conversation's rows when it is archived, trashed, held, shared
with a participant or deleted, or its owner is disabled or leaves the workspace. The built-in
agent's chat (`internal/agenttools/approval.go`) asks, claims and rechecks through it; the sidecar waits for the answer
(`internal/agenttools/approval_state.go`, [agent-tools.md](agent-tools.md#a-call-that-needs-the-owner)); the owner's
`GET` and `POST …/cli-permissions` list and answer the questions (`Waiting` and `Reply`, through
`internal/cliaccounts/placement.go`), beside the CLI's own and a computer's.

### Cleanup of child conversations

A removed parent leaves the runtime identity, submission and reservation of each
outstanding turn in `conversation_child_aborts`. The same server job drains those
rows after a restart. It checks the submission before aborting so a later turn
is left alone. A demotion, archive or share marks work for cancellation even if
the change is reversed before the next poll. A failing child yields to siblings
on the next pass. Five consecutive dispatch or polling errors request a stop.
Runtime outages and timeouts do not count toward that limit. Aborts retry until
the runtime confirms them.

### Owner delegation tools

Server models use `open_conversation`, `wait_conversations` (up to 45 seconds),
`read_child_conversation`, `send_conversation`, `stop_conversation`,
`answer_question`, `rename_conversation`, `adopt_conversation` and
`conclude_conversation`. These operate on the parent's job IDs. Each call is bound to the turn that made it:
the sidecar sends the submissions of the run in progress, and the server accepts only
one that is placed in this conversation under a delegation it recorded before the
turn was dispatched, so a late call from an aborted turn changes nothing under the
next one. The token-only
`read_conversation` grant is separate. Adoption detaches a finished child for
the owner. Conclusion closes parent control of it. A follow-up is possible
before the opening turn ends if no dependent has used the result.

Children receive a fresh, round-specific capability. The callback socket accepts
it only for `ask_question` and for `read_doc` and `write_doc` inside the explicitly
reserved folder. A child without a folder can only ask questions. Each callback
checks both private identities and the authorized space generation. Only successful
writes appear in the child’s file list. The CLI, MCP, paired computers, browser,
skills, permission answers and parent transcript are outside this grant.

A child on a coding agent needs a second decision from the owner, an account chosen for that
delegation ([api.md](api.md#a-coding-agent-account-for-child-conversations)). The choice is
columns of `conversation_delegations`, not a setting, so it can't outlive the message. Triggers
end it when the login, the sharing or the owner's access changes, and one more trigger stops the
children that use it, so every way of ending it stops them.

Its turn starts without its owner, so it is a `Kind` of the shared base below, `child`, registered with
`cliAccounts.SetUnattended(convs.ChildTurns())` in `cmd/taskto` (`internal/conversations/child_cli.go`).
`cliAccounts.StartUnattended()` comes after every kind is ready, and a kind that is asked earlier answers with a plain
error, which means ask again, never with a refusal, which ends the turn for good. The
work item is the child and its round, so a round has one turn. `Find` knows a submission by the child's own
conversation, `Allowed` asks for the child, its parent, the space, the choice of account and the agent policy
again, and `Ended` keeps why the turn failed in `conversation_children.result`. The turn asks for no files
and no tools. What the base does is not repeated for a child: the
claim, the authorization of a start and of an answer, the owed stop, the restart and the restore.

- **Its capability**, `ttchildcli1`, names the conversation, the agent runtime's conversation and the round, and
  opens only the `/cli/` routes, never a tool. It says who asks. Whether the turn may run is asked each time.
- **A stop** is owed by a trigger (`child_turn_stops`, migration 0411) in the transaction that moves the child to
  `stopping`, with the reason the owner sees. The child leaves `stopping` only when the ledger says the turn is over,
  which it does when the worker confirmed it, and its reply is not kept. Deleting the parent owes the stop too
  (`child_turn_parent_deleted`), since the parent's rows go with it. The owner's stop moves the parent's children, and the
  child it is pressed in, to `stopping`; the trash does it with a trigger (`children_trash`), as the archive does.
- **An end is written against the row as it is**: the state and the round the end was read under must still be there,
  or the next pass decides again. `effects_unknown` wins over every other reason, and `End.Confirmed` says whether the
  worker answered for the turn, without which a turn that may have run never reads as stopped.
- **After a restore** `conversations.EndRestoredChildren` ends every coding child that wasn't over, one that had not
  started included, as `effects_unknown`, and ends the choices of account that were still open.

### Turns that start without their owner

A coding agent turn that starts with nobody there shares one base, `internal/unattended` with
`internal/cliaccounts/unattended_*.go` and `turn_order.go`. It holds no feature. A feature registers a
`Kind` (`Service.SetUnattended`): `Find` says which work item a submission is, `Allowed` whether it may
still run and why not, and `Ended` records the end in the transaction that ends it. The base checks
the rest itself: the conversation and its owner (`conversations.PrincipalOf`, so a suspended workspace or a
disabled account too), the agent policy, and the account and login the owner chose. Such a turn runs
only on the CLI worker container, always asks, and never switches account. A feature may let its work wait for a usage limit (below).

**The guarantee.** Once a stop is confirmed, nothing starts and nothing is allowed for that turn. Before that, at
most one authorization that is already on its way can still take effect, within its short validity. Nothing more
is promised: a change of access is saved at once and doesn't wait for a delivery.

- **One record per work item.** `unattended_turns` (migration 0404) has one row for each item, whatever
  turn id it arrives under, and moves only from `claimed` to `started` to `ended`. A second turn for an item is
  refused, also after the first ended, and no statement replaces a row. The row is written before anything else, so a stop
  has a place while the turn still waits for an instance slot. An ended row is kept as long as its
  conversation, since that is how long its work can be submitted again. The row also keeps a hash of the inputs, the
  prompt and the history it was claimed with, as the agent runtime sent them and before the server adds anything. The same submission may arrive again after a crash and goes on; anything else under that
  turn or that item never starts. A row that is claimed and was never let go has no deadline of its own, however long it waits for a slot or for its
  submission to come again. It ends when a stop is owed or when `Allowed` says no, which the server asks every five seconds. So a feature whose work
  has a deadline says so in `Allowed`, and one whose work ends calls `unattended.Stop`,
  or `unattended.StopUnlaunched` where a turn that did run still has to be confirmed with its own result, as for a child conversation.
- **Going on is a new item.** A run that goes on, after a usage limit or because its owner
  [continues it](api.md#continuing-a-run-that-ended), gets a row of its own (`<run>:2`, `<run>:3`), and both go through
  `conversations.Service.GoOn`, whose guard checks the work and opens the run again in the transaction that records the sending. In between, a row that is only a
  wait holds the place, so a stop has somewhere to be owed. The agent runtime marks the turn before as one that was gone on
  from (`reopened` in its details for the owner's act), leaves its failure out of the context and refuses when the conversation has moved on.
- **An unattended submission says so.** The agent runtime keeps a flag with the submission and sends it with the
  turn (`unattended`). The server looks for the turn's own row first and asks the features second. When neither knows the
  work, a flagged turn is refused and never runs as an ordinary one.
- **The worker orders everything.** It is the one place that sees a stop, a start and an answer in one order, under
  the lock that launches the process or claims the question ([cli-workers.md](cli-workers.md#turns-that-wait-for-the-servers-word)).
  A stop for a turn is remembered there, also when the worker doesn't have the turn yet.
- **A start.** The worker takes its queue slot, says it is ready for launch 1 and waits. The server saves on the disk that
  launch 1 is authorized (`launches`, with `db.Durable`), checks the work again in a read of its own and then
  tells the worker, outside every transaction. Before the check, the server asks the worker for a mark
  (`GET /mark`: the worker's start and its own clock) and sends it back with the authorization. The worker refuses a mark that is older than two seconds
  or from another start of it, at the moment it launches. So the check is never older than that, however long the
  delivery took. A worker too old to give a mark, or to say in it that it turns the [web tools](agent-safety.md#what-runs-without-a-question) off, is never sent the turn, which ends as `worker_outdated` and never ran. Each launch, also the second one after a lost CLI
  session, has the next number and is authorized on its own. A number is authorized once, so neither a
  crash nor a worker that restarted makes it usable again. A start whose reply was lost is sent again with the same number, and the
  worker answers with what that launch really did. When the outcome stays unknown, the turn is stopped and ends as `effects_unknown`.
- **An answer.** Allowing a question of such a turn is checked and delivered in the same way, for the exact turn and
  question. A turn has one authorization on its way at a time, starts and answers together, so a second one is
  checked only when the outcome of the first is known. A question that two running turns could have asked is refused for good. A denial always goes through. An Allow whose outcome is unknown stops the turn.
- **A stop** is owed from the moment `stop_reason` is set on an open row, and is never taken back, so access that is
  removed and given back before anything looked doesn't bring the turn back. Triggers set it in the transaction that archives, trashes, holds,
  shares or deletes the conversation, disables or removes the owner, suspends the workspace, or replaces or removes the
  login. For a turn with files they also do so when its owner is removed from any shared space of the workspace or loses the
  right to write in one, and when such a space is archived, removed or about to be deleted. This stop has a reason of its own, `space_lost`, since accepting the work again doesn't help. The last check before a launch also reads
  the spaces that were really copied. Saving the agent policy does it for the turns the new policy refuses (`agentpolicy.Service.OnSaved`), and, for each
  space it newly denies, for every open turn with files of the people who have that space, whether it was started or
  copied the space or not. A feature that ends its work calls
  `unattended.Stop` in that same transaction. A loop tries every five seconds, the least recently tried first, and a row ends only when
  the worker confirms that the turn is over (`POST /turns/{id}/end`). The row keeps the worker's name for the owner, so
  this also works after the account is gone. With coding agents off or the worker away nothing is proven, so the
  row stays, and so does a workspace whose purge waits for it (`cli_worker_away`). A stop that comes before its turn has a row is kept in
  `unattended_early_stops`, and the claim takes it in its own transaction. None is kept for a turn that is known as an
  ordinary one, from its request, its slot or its worker. One that nothing claims stays as long as its conversation: the agent
  runtime may send a turn again after the server was away for days, so no age makes a claim impossible.
- **A worker that is gone for good** confirms nothing, so the server's operator can
  [declare its turns gone](install.md#when-the-cli-worker-is-gone-for-good) (`unattended.DeclareGone`, migration 0409). It never happens by itself. Only a worker that
  stays away for 45 seconds qualifies: `cliworker.PresenceAt` asks at its socket every second, since a stopping worker closes the socket before its turns end, and what it can't decide counts as present. Turns on a computer that is
  still paired are left out. The row ends with `gone` set and at least one launch, so it is work that may have run and is never claimed
  again. The stop moves to `unattended_gone_stops`, which holds back no purge and outlives the workspace: `StopGone` sends it
  when the worker is back, until the worker confirms the end. No request shows a turn that is gone (`shownAsLost`), not even one that already followed it, and `finishFiles` saves nothing of it, so a
  returned process is stopped and not adopted. The worker is asked before the transaction, and one that comes back in between is covered by
  the same stops.
- **After a server restart** the running turns are counted again from the database and from the worker. With an instance
  limit set, a new turn waits until every open row has a slot and the worker was asked once, 3 seconds at most. A row that a request is
  busy with, or whose reservation can't be taken over yet, gets a slot at once and is settled later. New turns wait 10 seconds
  at most, whatever fails: the limit protects against load, so it may be passed for a short time rather than keep people
  waiting ([sizing.md](sizing.md#per-instance-limits)). The worker's list has that deadline each time, so a worker that doesn't answer it
  never holds back an owed stop. The count is repeated until every known turn holds its slot and its reservation or is confirmed
  over.
- **A wait for a usage limit** (migration 0412) is a row too, with `waits` set, which can never launch. So whatever
  would owe a running turn a stop ends the wait in the same transaction, for good, and there is no worker to ask. Its triggers add what
  ends a wait but not a running turn: the routine paused, the owner acting in the chat, the chat shared with anyone, the setting turned off. Each attempt is a work
  item of its own (`<run>`, `<run>:2`, and so on, with `<run>:w<n>` for the wait between), so an ended row never starts again. The claim of an
  attempt names the wait it follows (`after_wait`) and ends it in its own transaction, and is refused when that wait is over; a unique index, with a trigger against replacing inserts, allows a run one open row, wait or turn.
  `continues` marks an attempt after work had begun: it has one launch, in the session it had, and ends as `session_lost` when the CLI has lost it, which a routine's run shows as `routine_effects_unknown`.
  A turn of this ledger counts as ended by the limit only when the CLI's own last message says so (`cliworker.Event.EndedAtLimit`), not when a limit was only reported on the way.
  A routine keeps the reason and moment of the wait beside those of the wait for an answer (`internal/routines/limit.go`), and `conversations.Service.GoOn`
  records the sending under the feature's own check before the agent runtime is asked.
- **After a restore** nobody knows what ran since the backup. `taskto restore` therefore marks every open row as work that
  may have run, in the transaction that marks the workers' history unknown, so none of it starts again and each feature is told of the end
  (`effects_unknown`). A feature must also end its own unfinished items there, those with no row yet
  included: it adds its step to `unfinishedWork` in `cmd/taskto/restore_unfinished.go`, which runs in that same transaction. `Ended`
  comes later for the items that had a row, so it has to accept an item that is already over.
- **The end.** `Ended` gets `MayHaveRun`: whether the CLI was launched, or may have been when the worker no longer knows.
- **Tools and files** are off unless the work asks for them, and a tool call checks the work again. A turn without
  files runs in a directory of its own, away from the folder that earlier turns of the conversation filled.

### Turns of a connected assistant

A conversation that a connected assistant opened holds the owner's tools off
(`tools_held`), and its turns get a capability of their own, `ttassist1`, over the
conversation, the agent runtime's conversation, the token and the revision of its grant.
The callback socket accepts it only for the tools worked out from the token's grant at that
call: `ask_question`, and with `turn_files` those that read documents and skills, which
run through `CallContent` like any agent's. With `attach` a message carries files as the
owner's own do (`internal/conversations/assistant_files.go`), and `read_doc` opens those. It checks before and after the call that the token still
controls the conversation. The capability of a child or of an owner's conversation is refused
in its place, and it in theirs. The same message names the tools the sidecar may offer the
model (`offeredTools`), which only decides what the model sees. The question is kept in
`assistant_starts`, and one conditional update in the transaction that audits the answer
claims it, so an answer starts at most one turn ([mcp.md](mcp.md#questions)).
