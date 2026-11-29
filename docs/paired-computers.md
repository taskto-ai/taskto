# Paired computers: a person's own machine as a worker

> **Status: proposed.** Nothing here is built yet. This note is the design that the first
> implementation slices follow ([Slices](#slices)); the open questions are the owner's to answer
> before the parts they touch are built.

A person can pair their own computer with their account. A small program, the same `taskto`
binary run as `taskto node`, runs on that computer and keeps one outgoing connection to the
server. Over it the server can run the person's CLI turns on their machine (with their files and
their own CLI logins), drive a real Chrome there as the agent's browser, and optionally send the
agent browser's traffic out through their home connection. This note is the design, written
before any code, the way [cli-workers.md](cli-workers.md) and
[account-switching.md](account-switching.md) were for their features. It puts the threat model
first, because a paired computer is a remote-execution endpoint that the server talks to, on a
machine with none of the isolation the CLI worker container gives.

The design in short:

- a **node** is one person's computer. It belongs to one person, serves only that person's
  conversations, only in the workspaces they choose, and is never shared;
- the node **dials out** (HTTPS upgraded to a WebSocket), so nothing is opened at home. Over that
  one connection the **server is the HTTP/2 client** and the node serves a small, closed worker
  API;
- it is **paired** with a one-time code, confirmed in Settings, and gets a random credential that
  the server keeps only as a keyed hash. Removing the node, disabling or deleting the account, or
  leaving the workspace ends the tunnel at once;
- the server trusts a node **less than the container worker**: every reply is size-limited and
  parsed strictly, the server keeps its own record of what a node is running and for how long, and
  a node never receives a server secret, a shared account's key, another person's data or the files
  of a space;
- a node has **no OS boundary** between a CLI and the person (the same as `local` mode), so the
  permission prompts carry more weight, and the node refuses what the container worker could
  afford to allow (`allow_all` unless the person opted in on that computer);
- the browser is the person's own Chrome with a dedicated profile, behind a filter that refuses
  private addresses;
- the home connection is off by default and refuses private addresses too.

## What a node is, and what it is not

- **A node belongs to one person.** It is paired by them, serves their conversations, and is used
  for nobody else's turn, whoever asks and whichever workspace. It is a place where that person's
  CLI accounts can live, like the worker container is, but per person.
- **It is not a second server.** It holds no database, serves no web app, runs no agent sidecar
  and takes no request from a browser. Only the Go server talks to it, as only the Go server talks
  to the sidecar ([AGENTS.md](../AGENTS.md)).
- **It works with any server mode.** `container` and `local` both: the node is per person, so it
  is independent of how the server runs its own CLIs ([cli-workers.md](cli-workers.md#worker-modes)).
  A node needs no worker on the server, but the CLI models, the accounts and the tools token all
  hang off `cliaccounts.Service`, which exists only when `-cli-workers` is not `off`, so the first
  slices place conversations on a node only where it is on: a server that has not turned on CLI
  workers has no CLI conversations to place.
- **It is not the CLI worker.** The container worker is the server's own, on a network the
  server's operator controls, as a Unix user the worker creates. A node is on a machine the
  server's operator does not control. The sections below keep that difference in front.
- **Platforms.** Linux and macOS, the two the CLI worker already builds for (`local` mode runs on
  both; `internal/cliworker/proc_darwin.go`). Windows is not designed here (see
  [Open questions](#open-questions-for-the-owner)).

## Trust model

Three parties, each trusting the others for different things.

| Party | Trusts | Does not trust |
|---|---|---|
| The person | their computer; the server's operator, to the degree below | other members of the workspace; the content of pages, files and messages the agent reads |
| The server | the person's session, for management; a node's credential, for the node's own tunnel only | everything a node says: its replies, its events, its claim that a turn ended or is still running |
| The node | the person at the keyboard; the server, to the degree below | the CLIs it runs and the pages Chrome loads (they can carry a prompt injection); other local users |

**What the person is trusting the server with.** A node accepts turns from the server: a prompt,
a model name, a session, the permission questions' answers. A server that is compromised, or whose
operator is hostile, or a stolen web session, can start turns on the node with a prompt of its own
and answer "allow" to the CLI's permission questions, since the answers travel through the server.
That is remote command execution on the person's computer, bounded by what the node accepts (a
closed list of CLIs, never a command line from the server) and by the node's local switches below,
and no more. **Pairing a computer means trusting the server's operator with a shell on it**, up to
those bounds. The consent text in Settings says so in plain words. This is the main reason the
workspace admins' switch exists (it is an open question for the owner, below), and why a person who
does not trust their server should not pair.

**What the server is trusting the node with.** The person's own conversations in the workspaces
they chose, nothing else. The server's guards do not depend on the node being honest: where a
guard lives in the worker today, a node gets a second one on the server's side
([The CLI turn on a node](#the-cli-turn-on-a-node)).

## Pairing

1. **Make a code.** In Settings → Computers the person starts a pairing
   (`POST /api/me/nodes/pairing`, a session, CSRF-guarded like every state change). The server
   makes 160 random bits shown as eight groups of four base32 characters, stores only
   `serverkey.MAC("node pairing code v1", code)` ([`internal/serverkey`](../internal/serverkey/serverkey.go)),
   and shows the code once, with the command to run. A code lasts 10 minutes, works once, and a
   person has at most three open.
2. **Redeem it on the computer.** `taskto node pair --server <url> --code <code> [--name <name>]`.
   The node refuses a server URL that is not `https` (a loopback address is allowed, for
   development). It posts the code with its name, version, protocol number, OS and architecture to
   `POST /node/pair`. The route has no session, is limited per client address with
   `internal/ratelimit` before it looks anything up, caps the body, and gives one answer for every
   refusal (unknown, used, expired) so nothing says which codes exist, as the webhook route does
   ([`internal/integrations`](../internal/integrations)).
3. **The server makes a pending node.** In one transaction: the code is marked used
   (`UPDATE … WHERE used_at IS NULL AND expires_at > now`), a `nodes` row is made as **pending**,
   and a credential is generated: 256 random bits, returned once and never stored, only as
   `serverkey.MAC("node credential v1", credential)`. The reply also carries a three-word **check
   phrase** that the server stores on the pending row.
4. **The node keeps it.** It writes the credential to `<config dir>/taskto-node/credential`,
   mode 0600, as a new file synced and renamed into a synced directory, and only then prints
   success and the check phrase. A lost reply leaves nothing usable: the pending row expires and
   the person makes a new code.
5. **The person confirms.** The computer shows up in Settings as waiting, with its name, OS,
   version, the address it paired from and the same check phrase. The person confirms it and
   chooses the workspaces it may serve (none by default), or rejects it. A pending node that is not
   confirmed in 10 minutes is deleted. **The tunnel is refused while a node is pending**: a code
   that leaked (a screen, a shell history) lets a stranger redeem it, but not receive a single
   conversation until the person, who sees the stranger's computer and the unfamiliar phrase,
   confirms. The person whose own `pair` fails with "already used" learns the same thing.

The credential is single-purpose: it is accepted by the three routes under `/node/` and by nothing
else. It is not a session, not an access token ([api.md](api.md#access-tokens)), and no route
under `/api` reads it.

**Routes.**

| Route | Who | What |
|---|---|---|
| `POST /api/me/nodes/pairing` | the person's session | make a code |
| `GET /api/me/nodes` | the person's session | their nodes (name, OS, version, online, last connection, workspaces, options) |
| `POST /api/me/nodes/{node}/confirm`, `PUT /api/me/nodes/{node}/workspaces`, `PATCH /api/me/nodes/{node}` | the person's session | confirm, choose workspaces (each must be one they are a member of), rename, options |
| `DELETE /api/me/nodes/{node}` | the person's session | reject a pending node or remove one: ends the tunnel |
| `POST /node/pair`, `GET /node/connect`, `POST /node/mcp` | the node's credential | pair, the tunnel, the CLIs' tool calls |

The management routes are `/api/me/…`, for the signed-in person only, like `/api/me/cli-accounts`
and `/api/me/browser`: another person's node is a `404`. The node's own routes are **outside
`/api`**, like `/mcp` and `/hooks/{public_id}`. The CSRF guard covers every non-GET under `/api`
and requires a JSON body ([AGENTS.md](../AGENTS.md)); `pair` and `mcp` are POSTs with no cookie,
authenticated by a credential alone, so they live where a cookie guard does not apply. The working
default of a path under `/api/nodes/` is changed for that reason.

**Audit.** New events, each recorded with `audit.Record` in the same transaction as the change,
with closed typed details and no free text, so no computer's name, no code and no credential is
ever recorded ([audit.md](audit.md)), and a refused request records none:

| Action | When | Workspace |
|---|---|---|
| `node_pairing_created` | a code is made | none (the person's own, like a personal provider account) |
| `node_paired` | the person confirms | none |
| `node_removed` | a node is removed or rejected (`confirmed`: yes or no) | none |
| `node_workspaces_changed` | the workspaces a node may serve change (`allowed`: yes or no) | each workspace that changed, so its admins see it |
| `node_options_changed` | an option of the node changes (`home_connection`) | none |

A new target type `node` joins `audit.TargetUser` and the others, with its creation time from the
`nodes` table, and each action gets its label in the web app's two languages. The admins' switch
([below](#admin-control)) is a field of the existing `workspace_updated`.

## The tunnel

**Direction.** The node connects out: `GET /node/connect` with `Connection: Upgrade`,
`Upgrade: websocket`, `Authorization: Bearer <credential>` and the protocol and version headers.
The credential goes in a header, never in the URL, so no proxy's access log gets it. The server
refuses a request that carries an `Origin` header (a node is not a browser, and a browser can't set
`Authorization` on a WebSocket anyway), takes no cookie, and answers a refusal with one code, as
the pairing route does.

**Transport.** `golang.org/x/net` is already a direct dependency (`internal/agentbrowser` uses its
`websocket`); `http2` is another package of the same module, so no new module is needed. The
WebSocket is wrapped as a `net.Conn` (binary frames, a payload cap set). Inside it, in cleartext
HTTP/2 with prior knowledge, the roles are fixed: the **server is the HTTP/2 client**
(`http2.Transport.NewClientConn` on the connection) and the **node is the HTTP/2 server**
(`http2.Server.ServeConn`). TLS is the outer connection's; the node refuses `http` as above, so
there is no cleartext hop except the reverse proxy's own, inside the operator's network. The
slice's first test proves the pieces fit (the h2 client on a wrapped WebSocket, a request, a
streamed reply, a `CONNECT`).

**Why this shape.**

- The server needs to call a *worker API* on the node, the one it already calls on the container
  worker over a Unix socket ([`cliworker.NewRemote`](../internal/cliworker/remote.go) and
  `browser.NewRemote`). With the server as the HTTP/2 client, that code keeps its shape and only
  its transport changes.
- A WebSocket upgrade, not a custom `Upgrade:` token, because it is the one upgrade reverse
  proxies and CDNs handle. The live view's `taskto-rfb` upgrade works only on the worker's own
  socket. [install.md](install.md) gains a line: a reverse proxy must allow WebSocket upgrades on
  `/node/connect`.
- HTTP/2 has no `Upgrade`, so what needed one on the socket (the browser's live view) is not
  carried; see [The browser on a node](#the-browser-on-a-node).

**The node's calls to the server.** In this shape the node cannot start a request on the tunnel,
and the CLI's tool calls go from the node to the server. They do not ride the tunnel: the node
relays them as ordinary HTTPS `POST /node/mcp` requests, carrying both the node's credential
(`Authorization`) and the turn's token, which the node's relay holds (the CLI holds only a
node-local one: [below](#tools-back-to-the-server)) and sends in `X-Taskto-Tools-Token`.
The route is `/cli-mcp`'s handler ([cli-tools.md](cli-tools.md#the-endpoint)) behind a gate that
asks for both. A second, reversed tunnel was considered and not chosen: a second long-lived
connection per node, with its own keepalive and reconnection, to carry bounded one-shot JSON-RPC
posts that HTTPS carries already. The cost is that this route is on the server's public listener,
where `/cli-mcp` is deliberately on the proxy's own; that is why it needs the node's credential
*and* a node-bound turn token ([below](#tools-back-to-the-server)).

**One tunnel per node.** A second connection of a node that already has a healthy tunnel is
refused: the server pings the old one first, and takes the new one only if the old one does not
answer within five seconds. So a copy of the credential on another machine can connect only while
the real node is offline, and the person sees the last connection's time and address in Settings
(the server's log has each connection).

**Keepalive and reconnection.** The server pings each tunnel every 30 seconds (HTTP/2 PING frames,
`ReadIdleTimeout` and `PingTimeout`) and records `last_seen_at`. A node that sees no frame for 90
seconds drops the connection and reconnects with backoff and jitter, capped at a minute. A refusal
that means *stop* (`node_revoked`, `node_protocol`, `nodes_disabled`) ends the retries and the
node says why on its terminal and exits non-zero. A sleeping computer is an offline node.

**Versions.** The node and the server each send a protocol number and their release. The protocol
is the gate: a server answers a node with another number `426` with the code `node_protocol`, and
Settings shows "update taskto on this computer"; a node refuses a server whose number differs and
says which side to update. A protocol number changes only with a major release, which is the rule
the node follows when it refuses a server of another major version. A `dev` build connects only to
`dev`. Nothing updates the node program but the person ([Failures and limits](#failures-and-limits)).

### What crosses the tunnel

**Server to node** (HTTP/2 requests; every body decoded with `DisallowUnknownFields` and capped,
like the worker's `decodeBody`):

| Request | What it carries |
|---|---|
| `GET /health` | answers: version, protocol, OS, which CLIs and Chrome it found, their versions |
| `POST /turns`, `GET /turns/{id}`, `GET /turns/{id}/events`, `POST /turns/{id}/stop` | a turn's spec (below), its events, a stop |
| `POST /turns/{id}/tools-token` | a new server turn token for the relay, after the server re-attached the turn |
| `GET /permissions`, `POST /permissions/answer` | the CLI's permission questions, and the owner's answer |
| `POST /logins`, `GET`/`DELETE /logins/{user}/{cli}`, `POST …/code`, `GET /status/{user}/{cli}`, `POST /logout` | the CLIs' own login flows run on the node, as for the worker |
| `/browser/users/{user}/{start,stop,do,forget}` and `GET /browser/users/{user}` | the browser's routes, without `live` |
| `CONNECT host:port` | the home connection, when it is on |

The container worker's installation machinery (`/forget`, `/reconcile`, `/authority`, the boots
and censuses of [cli-workers.md](cli-workers.md#accounts-and-their-homes)) is not served: a node
has one person and no homes to give out. Every request still carries the account's identity
(`X-Taskto-Identity`), and the node refuses one that is not the identity it was paired with, so a
routing bug on the server can never point a node at another person's account.

**Node to server** (HTTPS, outside the tunnel): `POST /node/pair`, the tunnel's own `GET
/node/connect`, and `POST /node/mcp`. Nothing else. A node calls no `/api` route.

**A turn's spec** is the worker's `TurnSpec` ([`internal/cliworker/cliworker.go`](../internal/cliworker/cliworker.go)),
checked by the node against closed rules before anything starts: the CLI is one of `claude`,
`codex`, `grok`; the model matches the worker's pattern; the prompt is under the worker's cap
(`maxPrompt`); the session id is a UUID or the CLI's own form; the working directory is **never in
the spec**, the node derives it. `Proxy` is empty (see [shared accounts](#shared-accounts)). The
tools' URL in the spec is ignored: the node points the CLI at its own relay.

**Never sent to a node:** `server.key`, a sealed or unsealed provider or shared account key, an
access token, a session, another person's data, a space's files, a workspace's member list, the
database. A node reaches a space's documents only the way the agent does, through the tools of a
turn, as the owner, checked by `access.Checker` on every call.

## What a paired computer may and may not do

| May | May not |
|---|---|
| Run `claude`, `codex` and `grok`, as found on its own `PATH` or configured on the node, for the person's own conversations in the workspaces they chose | Run any program the server names. There is no "run this command" request, no path and no argument from the server |
| Keep the CLIs' config and sessions in a directory of its own and a working directory per conversation under the folder the person chose | Read the person's everyday CLI config (`~/.claude` and the like). The worker rewrites hooks and settings before every run, which would clobber it |
| Run a Chrome with a dedicated profile as the agent's browser | Use the person's everyday Chrome profile (an open question) |
| Relay the CLI's tool calls to `POST /node/mcp`, with the credential and the turn's token, which the relay holds | Call any `/api` route, `/mcp`, or a tool without a live turn's token |
| Answer the permission questions' state, and keep a bounded log of a turn's events so a lost caller can read on | Decide a turn is still alive after the server's deadline, or keep a token alive past the turn |
| Serve a `CONNECT` for the home connection, if the person turned it on | Reach a private, loopback, link-local or metadata address through it by default |
| Listen on loopback for its own relay and on a Unix socket in its state directory for the approval hook | Listen on any other interface, or open a port at home |
| Stop everything it started when it loses the tunnel for good, or at its own restart | Leave a CLI running after revocation or a restart |

## Authentication and revocation

**Every request is checked again, as `/cli-mcp` does.** The tunnel was opened by a credential, and
ends when that stops being true; and each call a node makes later is checked from the database as
it is then:

- the credential's keyed hash matches a row that is **confirmed and not removed** (a removed row
  keeps its id: node ids are never given twice, `AUTOINCREMENT`, as `search_docs.id` is), and the
  row's user is the one the turn or the request names;
- the user is **not disabled and not being deleted** (`access.ErrDisabled`, the check queued work of
  a disabled account already waits on);
- for a turn or a tool call, the **workspace** is one the node serves, the person is still a member
  of it, the admins' switch for it is not off, and the conversation is still theirs and not
  archived ([`conversations.PrincipalOf`](cli-tools.md#the-token));
- the account's identity (`users.cli_identity`) is the one the node was paired with. A restore of
  the server's data gives user numbers again, never an identity, so a node never reaches an account
  that only has its old number.

**What ends the tunnel at once.** The registry holds each tunnel's cancel function, as
`auth.WatchSession` ([`internal/auth/live.go`](../internal/auth/live.go)) holds a live view's, and
ends it when:

- the person removes the node, or it is rejected;
- the account is disabled (the same moment its sessions end), a deletion is requested, or the
  account is purged (the node rows go with the user);
- the person leaves the workspace the tunnel's last turn belonged to: that workspace is dropped
  from the node's list in the same transaction, as the scheduler's jobs are dropped
  (`0038` in [architecture.md](architecture.md#scheduled-work)), and its running turns are stopped;
- a workspace's admins turn nodes off: its turns on nodes are stopped.

**What the server cannot do.** It cannot reach into a computer that is offline or gone. So:

- **the node stops what it runs when the tunnel is lost for good.** A dropped tunnel does not kill
  a turn (a sleeping laptop wakes, Wi-Fi blinks), and the node keeps the bounded event log so the
  server can read on by turn id after it reconnects, as it re-attaches to a container worker's
  turn. After a grace period (10 minutes by default) with no tunnel, the node stops every turn's
  process group (`TERM`, then `KILL` after 5 seconds). A node whose reconnect is refused with
  `node_revoked` stops everything at once;
- **at start the node stops what an earlier run left**, by the recorded group and the leader's
  start time, as `local` mode does (`<state>/turns/<turn>.pid`, [cli-workers.md](cli-workers.md#stopping-and-resuming));
- **removal does not erase the computer.** The conversation text the CLI saw, its session files and
  the working folders stay on the person's disk: they are theirs. `taskto node forget` removes the
  node's own state directory (credential, config, sessions) locally. The Settings text says that
  what was sent is not recalled.

## What runs as which user

| Process | User | Rules |
|---|---|---|
| The server and its sidecar | as today | unchanged |
| `taskto node run` | the person's own OS user | refuses root; refuses a passwordless `sudo` or `doas` (`internal/privcheck`, the server's own start-up check, reused); no override in a release build |
| A CLI and what it runs | the same OS user | the helper (`taskto cli-helper`) starts it with a clean environment; refuses root; sets `no_new_privs` on Linux |
| Chrome | the same OS user | its own sandbox **on**; a dedicated profile; started by the node; `--remote-debugging-pipe`, never a debugging port |
| The home connection's `CONNECT` handler | the node process | dials through an `internal/egress` dialer |

**There is no OS boundary between a CLI and the person** on a node. This is `local` mode's
semantics ([cli-workers.md](cli-workers.md#worker-modes): "there is no OS boundary between taskto
users in this mode", allowed because a personal machine has nothing to separate). The difference
that matters: in `local` mode the CLI's owner is the machine's only user *and* the server's data
is theirs; on a node, the person's whole computer is in reach of any command they allow: their SSH
keys, other projects, browsers, the node's own credential. The things that make this acceptable
are the rules of [agent-safety.md](agent-safety.md), applied harder:

- the CLI **asks** before it acts, and the owner answers in the web app. A command they allow runs
  with everything their account can do. The prompt stops the first step an injection needs, which
  is all it can claim;
- the node **refuses `allow_all`** unless the person started it with `--allow-unprompted` on that
  computer. A turn the server asks to run unprompted runs as `ask`, and the owner is told why in
  the turn's output. The container worker can afford `allow_all` because its Unix user is boxed in;
  a person's laptop is not boxed in. Like all the node's local switches, this one is for a
  **remote** adversary (a hostile server, a stolen web session). Against a command already
  running as the person, a local switch is a speed bump: it can edit the node's own config;
- the working directory of a conversation is under the folder the person chose, and the read-only
  policy of [agent-safety.md](agent-safety.md#3-permission-prompts-unless-the-user-turns-them-off)
  (`internal/cliworker/policy.go`) lets only reads inside it through unasked;
- Codex's sandbox stays `workspace-write`, as in `local` mode (`internal/cliworker/helper.go` asks
  for `danger-full-access` only when the worker isolates users, which a node does not, and
  `prepare` defaults to `workspace-write`);
- the node refuses root and a passwordless `sudo`, so an injected command cannot use one.

**What is weaker than on Linux with the worker.** macOS has no `no_new_privs`
(`internal/cliworker/nnp_other.go` is a no-op). The node still refuses root and a passwordless
`sudo`, but a setuid program on the machine is not neutralised. The note says so rather than
claiming parity.

## The CLI turn on a node

**Where a conversation runs.** A CLI account slot gains a location: this server, or one of the
person's nodes. Only its owner sets it, only to their own confirmed node, and a conversation whose
workspace the node does not serve cannot use it. A conversation's CLI session lives where it ran:
changing the location starts a new session with the hand-off of the earlier messages, as changing
account does ([cli-workers.md](cli-workers.md#sessions)). A node that is offline fails the turn with
`cli_node_offline`, plainly. It never falls back to the server's own worker on its own: that would
send the conversation to another machine and another login without the person choosing it. With
switching on ([account-switching.md](account-switching.md#automatic-switching)) it moves to the next
account in the queue like any stopped account.

**The server's seam.** `cliaccounts.Worker` ([`internal/cliaccounts/cliaccounts.go`](../internal/cliaccounts/cliaccounts.go))
is the interface a node implements through the tunnel's client, next to `localWorker` and the
container worker's remote. The existing `cliworker.Remote` cannot be used on a node as it is: it
decodes a reply with an unbounded `json.NewDecoder(res.Body)` and takes unknown fields. Over a
node it uses a client of its own, with a cap on every reply and a deadline on every call.

**The node's worker.** A `cliworker.Worker` in a node mode: no Unix users, homes under
`<state>/cli/`, a working directory per conversation at `<folder>/<node id>/c<conversation>` built
from numbers only and opened through an `os.Root` on the chosen folder (the way `access.OpenRoot`
opens a space's), never a path from the server or a model. A
node is paired with one server and one person, so one state directory serves one pairing; a second
needs a second `-state`, and a lock file (`<state>/node.lock`, an exclusive `flock` as
[`internal/lockfile`](../internal/lockfile) takes) keeps two copies of `taskto node run` off one
state. The CLI's config directory is the node's own (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`,
`GROK_HOME`), because the worker writes its hooks, MCP settings and approval hook there before
every run.

**Logins.** The CLI's own login flow, run by the node when the web app asks, with the URL and code
shown as for the worker. The first time on a computer the person signs in once more; their
everyday login is not read ([open question](#open-questions-for-the-owner)). Claude Code on macOS
keeps its login in the Keychain; whether a per-directory config gets a Keychain item of its own is
the same unverified point as [cli-workers.md](cli-workers.md#open-questions) lists.

**The environment** is built from nothing, as the worker builds it: `PATH`, `HOME`, `LANG`,
`TMPDIR` (inside the state directory), the CLI's config directory, the switches that turn off
auto-update and telemetry, and `TASKTO_TOOLS_TOKEN` for the turn. The node's credential is never in
it, and no server or workspace secret is (there is none to send).

**Permissions** work as in [agent-safety.md](agent-safety.md): the CLI's hook (`taskto cli-approve`)
asks the node on a Unix socket in the state directory (mode 0600), the node adds a `permission`
event, the server lists it to the owner and passes the answer back. Only the conversation's owner
can see or answer a question. The 20-minute limit and the fail-closed hook are the same.

### Tools back to the server

The CLI's MCP settings point at a relay on the node: `127.0.0.1:<random port>`, forwarding each
call to `POST /node/mcp`. **The relay holds the server's turn token, not the CLI.** The node makes
a random token for the turn and puts that one in `TASKTO_TOOLS_TOKEN`; the relay accepts only it,
swaps in the server's token and the node's credential, and forwards. So the token can be replaced
while the CLI runs, which a variable fixed at the CLI's start could not be, and the server's token
is never in the CLI's environment or its files. The relay's token is worth nothing off the node
and nothing once the relay stops with the turn. A token that leaves the server can still be read by
whatever runs on the node, so it is bound to the node:

- a turn's tools token on a node carries the node's id as a claim, sealed like the others
  (`toolsClaims` in [`internal/cliaccounts/tools.go`](../internal/cliaccounts/tools.go) gains it).
  A node-bound token is refused at `/cli-mcp`, and a token without the claim is refused at
  `/node/mcp`;
- `/node/mcp` needs the credential and the token together, and the credential's node must be the
  token's node;
- **the server asks itself, not the node, whether the turn is still running.** For a container
  worker the check "the worker must still be running the turn the token names" asks the worker. A
  node's answer cannot be trusted: a node that says "still running" would keep a token alive. The
  server keeps its own table of the turns it started on nodes (id, node, user, conversation,
  deadline) and accepts a token only while its entry is open and before its deadline, the same
  `-cli-turn-timeout` the worker applies (a node applies it too; the server enforces it
  regardless). The table is in memory. After a server restart it is empty and every node token is
  refused, which fails closed. **A server restart does not stop a node's CLIs**: the tunnel drops
  and the node keeps the turn, as it does for any lost tunnel, for the grace period. When the node
  reconnects, the sidecar's replay of `cli_turn` re-attaches the turn by its id, re-registers it
  and mints a new token (the replay rule of [cli-tools.md](cli-tools.md#the-token)), and the server
  hands the new token to the node over the tunnel (`POST /turns/{id}/tools-token`), which swaps it
  into the relay. The CLI never notices. Until then its tool calls through the relay fail with an
  error the CLI can read, and the turn goes on; if the server is not back within the grace period,
  the node stops the turn;
- the call then acts as the conversation's owner in the conversation's workspace, with each space
  checked by `access.Checker`, exactly as the other endpoint does.

**What the token is worth on a node.** A node, or a command on it, can use a live turn's token to
call the taskto tools as the owner, in that conversation, until the turn ends, **without the
permission question** a write would get through the CLI, because that question is asked by the
node's own hook. This is what a command on the container worker could already do with its token
([cli-tools.md](cli-tools.md#the-token)); the new part is that a *malicious node* skips the hook
altogether. It still never reaches another person's data or another conversation, and it ends with
the turn. Enforcing the question on the server's side for node turns, so that the token alone could
not write, is a hardening that is listed in the open questions, not built in the first slices.

### Replies from a node are untrusted

The server parses a node's events and replies as it would a stranger's:

- a closed list of event types (`session`, `text`, `thinking`, `tool`, `usage`, `permission`,
  `login_required`, `error`, `done`), with the worker's caps enforced **again on the server**
  (`maxEventText` 64 KiB per event, `maxToolText` 2 KiB for a tool's input and output), a cap on
  one poll's reply, and a cap on the events a turn may log. The caps in the node's parser protect
  the node's own output; a modified node ignores them;
- the fields the server and the web app act on are not taken from the node's word: the apps a turn
  **saved** (`Event.Saved`, which the sidecar keeps and the web app links) are checked against what
  the server itself saw in that turn's `create_app` and `update_app` calls at `/node/mcp`; the
  session id a node reports must be the CLI's id shape; `usage` and limits are clamped and only
  ever concern the person's own account; a `done` cannot extend a turn's deadline;
- a node can stream events only for a turn the server started on it; an event for any other id is
  dropped.

### Shared accounts

A workspace's shared account (an API key behind the proxy,
[account-switching.md](account-switching.md#the-proxy)) is **not available on a node** in the first
slices. The key never leaves the server in any case (the CLI holds a per-turn proxy token), but
making the proxy reachable by a node is a second public route to a key-swapping endpoint and spends
the workspace's money on a machine the workspace does not control. Whether to open it later is an
open question.

### Admin control

A workspace gets a setting, `nodes`: `allowed` (the proposed default) or `off`. When off, no node
serves that workspace's conversations; a node's turn or tool call in it is refused, its running
turns stop, and the person's Settings show why. The change is audited as a field of
`workspace_updated` ([audit.md](audit.md)). Whether this switch should exist and what its default is
belongs to the owner: see the open questions.

## The browser on a node

The agent's browser tools ([agent-browser.md](agent-browser.md#the-agents-tools)) drive the owner's
browser, which for a conversation on a node is the node's: the personal and the testing browser
both run on the node, and the server's worker browser is not used for that conversation. The node
runs a `browser.Manager` ([`internal/browser/manager.go`](../internal/browser/manager.go)) with a
`LocalHost` and serves the same `/browser/…` routes the container worker serves.

- **The person's own Chrome, a dedicated profile.** Installed Chrome or Chromium, found on the
  node (`--chrome <path>` to choose), headed, with a profile under `<state>/browser/profile`. Never
  the everyday profile by default; Chrome itself has begun to refuse its remote-debugging switches
  on the default profile directory, and the design does not depend on that. The node starts it with
  password saving off: the open follow-up of [agent-browser.md](agent-browser.md#checked-with-a-real-model)
  (Chromium offering to save a sign-in) matters more where the profile's secrets are encrypted by
  the person's own keychain.
- **Chrome's sandbox stays on.** The container worker has to pass `--no-sandbox`; a person's
  desktop does not, so a renderer exploit has to escape Chrome's sandbox too. It runs as the person,
  so an escape reaches their account; that is the line, and why Chrome must be up to date, which is
  the person's to keep.
- **Driven over a pipe only the node holds** (`--remote-debugging-pipe`), as everywhere. No debugging
  port.
- **No live view.** The window is on the person's own screen, so there is nothing to stream, and the
  `taskto-rfb` upgrade does not exist on HTTP/2. `browser_help` still raises the tab. The live
  view's route answers a conversation on a node with a clear `409` (`browser_on_computer`) and the
  hand-over card says "look at your computer". A person away from the computer cannot take over
  (a limit, listed below).
- **A filter in front of Chrome.** Chrome is started with `--proxy-server` pointing at a loopback
  listener in the node process (with the bypass list changed so loopback does not skip it). The
  listener is a forward proxy with two cases, **both dialled through the same `internal/egress`
  policy**: `CONNECT host:port` for `https`, and, since Chrome sends a plain `http://` URL to an
  HTTP proxy as an ordinary request in absolute form rather than as a `CONNECT`, that request too.
  For the second the handler takes only the `http` scheme, refuses any other, sends the request
  through a transport whose dialer is the egress one, never follows a redirect (the browser does,
  and each hop comes back through the proxy and is checked again), and strips the hop-by-hop
  headers. The policy allows public addresses only, checked on the resolved address at connect time
  (`Dialer`'s `control` runs on the socket's real peer), so a name that resolves to a private
  address or a DNS rebinding is refused, for a plain request as for a tunnel. A test sends both
  forms at a private, a loopback and a rebinding name.
  The refused ranges are `egress.Special`'s ([`internal/egress/special.go`](../internal/egress/special.go)):
  loopback, private, link-local, CGNAT, the cloud metadata addresses, multicast and the IPv6
  equivalents, with NAT64 and 6to4 unwrapped. Without it, a page the agent opens could be steered at
  the person's router, a service on their loopback, their company's intranet through a VPN, or the
  node's own relay. The container worker has `deploy/worker-firewall.sh` for this; a person's
  laptop has no such firewall, so the filter is the node's. A node-local `--allow-lan` lifts it;
  **the server cannot** (open question: it decides what private-network content can enter a
  conversation).
- **Downloads** go to a folder under the state directory.

## The home connection

A person whose sites only work from their home address can send the **server-side** agent browser's
traffic out through their node. It is for conversations that still run on the server's worker: a
browser on a node is already at home. It is **off by default**, per person, per node, set in
Settings and audited (`node_options_changed`).

- **On the node:** the same forward proxy (`CONNECT` and plain `http://` requests) and the same
  `egress` policy as the Chrome filter: public addresses only, with `--allow-lan` as the node-local
  override. Over the tunnel the server sends a plain request as an ordinary HTTP/2 request in
  absolute form beside its `CONNECT`s. Only ports 80 and 443 by
  default, since a proxy for a browser needs no others and a proxy for anything else is an abuse
  vector (a person's address sending mail or scanning); a node's `--allow-ports` widens it. At most
  32 concurrent streams and an idle timeout. The node counts and logs what it carried, locally.
- **On the server:** a per-person setting names the node. The server's request to the node is a
  `CONNECT` over the tunnel (the server is the HTTP/2 client, so it can open it). The browser in
  the worker reaches it through a **per-user relay**, and this is the part to get right: every Unix
  user in the worker container shares its loopback, which is why the live view's VNC is on a Unix
  socket and not a port ([agent-browser.md](agent-browser.md#processes-and-the-os-boundary)). A
  loopback port that Chromium can use would be reachable by every other user's CLI, and through it
  their home connection. So the relay authenticates each connection as that user's browser
  (Chromium can answer a proxy `407` over the DevTools Protocol the manager already speaks, with a
  secret made per browser start), and the slice proves, with a test as another Unix user, that
  one person's relay refuses everyone else.
- **What it exposes.** The person's public address is used for what a prompt-injectable browser
  does. Settings says so. What the proxy carries is the person's own browsing for their own agent:
  the node sees hostnames and, for port 80, plaintext.

## How the rules of AGENTS.md hold

| Rule | How a node keeps it |
|---|---|
| One server process per data directory | A node is not a server: no data directory, database or git repository. Its state directory has its own `flock`, so two copies of `taskto node run` never share a credential or a working folder |
| Every string people see is translated | Settings → Computers uses `t()` and `useFormat()`; the server answers with `internal/apierr` codes (`node_not_found`, `node_pairing_invalid`, `node_offline`, `cli_node_offline`, `node_protocol`, `node_revoked`, `nodes_disabled`, `browser_on_computer`) in `codes.go`, translated as `errors.<code>`. `taskto node` is a command-line program, like `taskto backup`: its output is plain English |
| The backend is Go | `taskto node` is a subcommand of the one binary. No Node service |
| The agent sidecar is internal | Unchanged: only the Go server talks to it. A node never does, and never handles a user's auth |
| Isolation | Every route has a cross-user test: another person cannot list, confirm, remove, rename or configure a node (`404`), cannot name it as an account's location, and cannot make a turn run on it; a removed node's credential and a pending node's are refused; a node never serves a workspace the person is not a member of. The server never trusts the node's claim of whose turn it is (the identity and user are checked on both sides) |
| File names never meet `filepath.Join` | The node's working directories are `c<number>` under a folder it opens through an `os.Root`; the server sends no path |
| A reply's shape is one struct | `NodePairing`, `NodeList`, `Node` and the rest are named, exported structs in `apitypes.Roots`, with `api.contract.ts` |
| State changes are never GETs | Management routes are POST, PUT, PATCH and DELETE under the CSRF guard. The node's POSTs are credential-only and outside `/api`; `GET /node/connect` changes only `last_seen_at` and takes no cookie, so it cannot be forged by a page |
| Security and admin actions are audited | The events above, in the same transaction, typed, with no free text, and a test that a refusal records none and `audittest` finds no secret |
| One binary, one person or a company | Nodes are per person and work in both. The admins' switch exists for the second |
| Agents never run as root or with sudo | `taskto node` and its helper refuse root; the node refuses a passwordless `sudo`/`doas` through `internal/privcheck`; `no_new_privs` on Linux. No unsafe override in a release |
| No secrets in an agent's environment | The CLI's environment is built from nothing; the credential is not in it; no server secret is ever sent. Honest limit: the credential is a 0600 file of the same OS user the CLI runs as, so a command the person allowed can read it ([threats](#threat-model)) |
| Agents ask before they act | Turns run with prompts; `allow_all` is refused on the node unless the person opted in there |
| Secrets in the database are sealed, never returned | The credential and the pairing code exist only as keyed hashes. The API says `set` or shows nothing of them |
| Schema changes are new migrations | The slices add migrations; none edits a merged one |
| The Go build works without the web app | Unchanged |

## Threat model

| Adversary | Can | Cannot | What stands in the way |
|---|---|---|---|
| **A malicious node** (a modified binary, or malware driving the real one) | Read the person's conversations that run on it; send false events and replies into those conversations; use a live turn's token for the tools of that conversation until the turn ends; keep its own connection | Reach another person's data, another conversation or another workspace; call `/api`; read a secret; keep a token past the turn or the deadline; make the server run anything; speak any route but the three | Strict, capped parsing on the server; the server's own table of turns and deadlines; node-bound tokens; the identity checks; `Saved` and `session` checked, not believed |
| **A stolen credential** (read by an allowed command, a backup, malware) | Connect as the node when the real one is offline and receive the prompts of turns sent to it | Pair another node; call any `/api` route; call `/node/mcp` without a live node-bound token; connect while the real node is healthy | One tunnel per node, with the old one pinged first; last connection shown in Settings; removal ends it; the credential is a keyed hash on the server and in no environment; mode 0600 (readable by the same OS user: the honest limit) |
| **A malicious page** (the agent's browser) | Carry a prompt injection to the agent, whose actions then ask; try to reach loopback, the LAN and the intranet; attack Chrome | Reach the person's everyday profile; reach a private address through the filter; (without a sandbox escape) reach their account | Chrome's sandbox **on**; a dedicated profile; the loopback filter with address checks on the real peer; a current Chrome |
| **A malicious prompt** (in a document, a message, a page, a tool result) | Make the CLI propose actions; do whatever the person's account can, after the person allows a command | Act before the first allowed command; act unprompted if `allow_all` is refused; reach another person's data | Prompts; the read-only policy confined to the working folder; `allow_all` refused locally; no root, no `sudo`; token limits. **No OS boundary**: an allowed command is the person |
| **A compromised server, its operator, or a stolen web session** | Start turns on the node with its own prompt; answer "allow" to questions; read what the person's conversations hold | Run a command the CLIs would not run, a path, a binary of its choosing; turn on `allow_all` without the person's flag; reach the node after it is removed or after the tunnel is dropped | A closed list of CLIs and no command line from the server; the node's local switches; the grace-period stop; the person's choice to pair at all. **Residual:** within those bounds this is remote command execution on the person's computer. The consent text says so; local confirmation of questions is an open question |
| **Another member** of the same server | Nothing of this person's nodes | See, list, confirm, remove, rename or configure it; run a turn on it; reuse its id | `/api/me/…` scoping; ownership re-checked in `pick` and at every call; ids never given twice; cross-user tests |
| **Another user or process on the same computer** | Reach the relay's loopback port; see processes | Use the relay without a live turn's token; read the state directory or the approval socket | 0700/0600 modes; the token is the relay's only credential |
| **Someone on the network** | Watch the traffic; replay | Read it; downgrade it | `https` only (loopback for development); credential in a header, never a URL; the sealed tokens |
| **A guesser or a leaked code** | Redeem a code | Receive a conversation before the person confirms | 160 bits; 10 minutes; once; rate-limited per address; one answer for every refusal; the pending state; the person's own `pair` fails visibly if theirs was used |
| **A person who left** (a removed or disabled member, a purged account) | Nothing | Reach the workspace through their node | Tunnel closed at once; dropped workspace; the credential refused. Their node's disk keeps what it already received |

## Failures and limits

- **A node offline** fails a turn with `cli_node_offline`; there is no silent fallback to the
  server's worker. The person chooses the account's location.
- **A turn on a node** has the worker's limits where they apply: one turn per conversation at a
  time, a wall-clock limit (`-cli-turn-timeout`) enforced by the node and by the server's own
  record, and at most three turns running on a person's node.
- **The server restarts** with a turn running: its table is empty and the node's tokens are refused
  until the sidecar re-attaches the turn, as above. The CLI keeps running, the node keeps the
  turn's events, and the relay gets a new token without the CLI's help. Past the grace period the
  node stops the turn.
- **The node restarts:** it stops what an earlier run left. The server resumes the CLI session by
  id with the same "interrupted by a restart" marker the worker adds
  ([cli-workers.md](cli-workers.md#stopping-and-resuming)).
- **Away from the computer**, the person cannot take over the browser (no live view) and cannot
  answer a question the node's grace period outlasts.
- **Updates and versions of the CLIs.** The CLIs on a node are the person's own installs, not the
  pinned set of `deploy/cli-workers.json`, so their event formats can differ from the fixtures the
  drivers are tested against. As in `local` mode, the node reports their versions and Settings
  warns about one outside the tested range; the turn runs. The node turns every CLI's auto-update
  switch off for what it runs, so a turn never updates a CLI behind the person's back. The `taskto`
  program on the computer is updated by the person; the protocol gate above says when.

## Testing

- **Pairing:** a code works once, and expires; a wrong one is rate-limited with the one answer; the
  credential and the code are never in the table in clear and never in an audit row; a pending node
  cannot connect; an unconfirmed pending node is deleted; the credential file is 0600 and written
  before success is printed.
- **The tunnel:** an in-process node connects and answers `/health` through the h2 client; a second
  connection is refused while the first answers, and taken once it does not; removal, a disabled
  account, a deletion request, leaving the workspace and the admins' switch each close it; a
  protocol mismatch is refused from both sides; a request with an `Origin` header is refused.
- **A node's turn** with the fake CLIs ([`internal/cliworker/clitest`](../internal/cliworker/clitest)):
  events and the answer stream through; `cli_node_offline` when away; the node stops its turns
  after the grace period (with an injected clock), and at start by the recorded groups; the node
  refuses root, a passwordless `sudo`, an unknown CLI, a path in a spec, a foreign identity and
  `allow_all`.
- **Untrusted replies:** an oversized event, a huge reply, an unknown event type, a `saved` for an app
  the turn did not make, a claim that a finished turn is still running and a token after the
  deadline are each refused or dropped.
- **Tools:** a node-bound token is refused at `/cli-mcp`, an unbound one at `/node/mcp`, a token of
  another node's turn is refused, the credential alone is refused, and both together act as the
  owner only. After a server restart a running fake CLI's next tool call succeeds once the turn is
  re-attached, with the same environment it started with.
- **Cross-user:** another person cannot list, confirm, remove, configure or name a node, cannot run
  a turn on it, and cannot use its relay (home connection) as another Unix user.
- **The filter:** a page cannot reach loopback, a private address, a name that resolves to one, or
  the node's relay through Chrome; a public address works; `--allow-lan` is not settable from the
  server. A real-Chrome test is opt-in, as the browser's are.
- **Guards:** each guard has a test that fails when it is removed, as the common brief asks.

## Slices

Each is one pull request. This note is the first.

1. **This note.**
2. **Pair and connect:** the migration (`nodes`, pairings, the workspaces a node serves), the
   pairing and management routes, the confirm step, audit and its labels, `internal/nodes` (the
   registry, the connect handler behind `internal/drain`, keepalive, the replace rule, closing on
   removal, disabling, deletion and leaving a workspace), `taskto node pair` and `run`
   (with the privilege checks and the state lock), Settings → Computers with the consent text,
   `docs/api.md` and `docs/install.md` (the reverse proxy's WebSocket line). Nothing is routed to a
   node yet.
3. **CLI turns on a node:** an account's location, the node's worker mode, the hardened remote
   client, `cli_node_offline`, node-bound tokens, `/node/mcp` and the relay that holds the token
   (with its replacement after a server restart), the server's turn table and deadlines, the untrusted-reply rules, the node's local switches, the workspaces and the admins'
   switch, Settings → CLI accounts, and the cross-user tests.
4. **Chrome on a node:** the node's `browser.Manager`, the dedicated profile, the filtering proxy,
   the routes without `live`, the per-person choice of where the browser runs, and the web app's
   "running on your computer" state.
5. **The home connection:** the node's `CONNECT` handler, the per-user authenticated relay in the
   worker, the setting and its audit event, and the Settings text.

Held until the owner answers the open questions that touch them: shared accounts on a node, the
spaces that keep data off devices, the browser on the local network, the everyday profile and
login, and the hardenings.

## Open questions for the owner

Defaults the note takes where it has to, and which the owner can change. The ones marked **data**
change who can see or hold data, and the note does not decide them: it takes the narrower option
until the owner answers.

1. **Data: spaces that keep data off devices.** A space's admins can turn off offline downloads
   because its data shouldn't be kept on devices. A node turn reads a space through the tools, and
   the CLI keeps what it read in its session files on the person's disk. May a node turn read such a
   space? *Until answered, a node's tool calls refuse spaces with offline downloads off.* More
   broadly: should any space be readable from a node unless its admins opt in, and how long may a node
   keep the text?
2. **Data: the browser on the local network.** Pages on the person's LAN, loopback or intranet
   (through a VPN) enter a conversation, which the server stores and sends to a model provider, if
   the filter lets Chrome or the home connection reach them. *Until answered, both refuse private
   addresses, and only the person at the computer, with a local flag, can lift it.* Should the server
   ever be able to ask for it, or should it stay a local-only decision?
3. **The admins' switch.** `nodes: off | allowed` per workspace, default `allowed`. Should a workspace
   be able to forbid its conversations on members' own computers, and what should the default be?
   Without the switch an admin cannot know the workspace's conversations are held on laptops.
4. **A node using the person's real browser profile.** The note says no by default: a dedicated
   profile. Should a node ever be allowed to drive their everyday profile (their logins, extensions),
   given the agent then acts as them everywhere they are signed in?
5. **Reusing the person's everyday CLI logins and config.** The note has a node sign in once more in
   its own config directory. Reusing the logged-in `~/.claude` would save a step and would clobber
   their own hooks and settings, and on macOS the login is in the Keychain. Worth it?
6. **Shared accounts on a node.** Not offered. Opening the key-swapping proxy to nodes (a public
   route; workspace money on a machine the workspace does not control) is possible. Wanted?
7. **Local confirmation of permission questions.** Against a hostile server or a stolen web session,
   the owner's "allow" travels through the server, so the server can forge it. The node could
   require the answer for chosen classes of command (anything outside the working folder, anything
   that writes) at the computer too. Worth the friction?
8. **Server-enforced approvals for taskto's own tools on node turns,** so a node's token alone could
   not write a document or a card without the owner's click. It needs the server to keep pending
   questions of its own (today they live in the worker's memory). Wanted before or after the first
   slices?
9. **Machines with a passwordless `sudo`.** The rule refuses a node there, as it refuses `local`
   workers on such a server, and many developers' laptops have one. Keep it? (The message says
   `sudo -k` or which rule to remove.)
10. **`allow_all` on a node.** Refused unless the person runs the node with `--allow-unprompted`.
    Confirm that default, or is the per-conversation owner's choice enough?
11. **A person away from the computer.** No live view, so no hand-over from a phone. A later
    screencast through the tunnel could give one, with the live view's session checks. Wanted?
12. **Windows.** Not designed: the worker's process groups, Unix sockets and `no_new_privs` do not
    carry over. Linux under WSL counts as Linux. Plan a native version?
13. **The credential's storage and age.** A 0600 file of the same OS user. The macOS Keychain would
    add a prompt for another program; a Linux secret service adds nothing against the same user. And
    should a credential expire (say after 90 days unseen) or be rotated through the tunnel?
14. **The ports of the home connection.** 80 and 443 by default. Wider, or per node?
