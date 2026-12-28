# Local models: a model on the person's own computer

> **Status: the tunnel's window and the computer's side are built** ([as
> built](#the-computers-side-as-built)). The server's side, the sidecar and the web app are a design:
> no server asks a computer for a model yet. The owner [decided](#decided-by-the-owner) the design's
> questions; [one is open](#open-question-for-the-owner).

A person signed in to taskto on a remote server gets the built-in agent's answers from a model that
Ollama or LM Studio serves on their own [paired computer](paired-computers.md). Today that can't
work: the sidecar calls a provider's address itself, and `localhost` there is the server.

## The design in short

- **The computer declares one address**, off by default: the program (Ollama or LM Studio) and one
  loopback address with a port. The server never sends an address, a path or a header.
- **The call goes sidecar → server → tunnel → node → program.** The sidecar uses the tools socket it
  already has, so neither egress policy changes.
- **Each model call is checked on the server** against the conversation it is for: its owner must
  own the computer. Nobody else's conversation, routine or app reaches it.
- **Two calls cross the tunnel:** list models and chat completions. Embeddings wait for a use.
- **A computer that is offline or paused is a plain error.** Nothing falls back to another model.
- **Two things must come first:** a flow-control fix in the tunnel, and a check of the model's
  context length, since taskto's tools alone don't fit in Ollama's smallest default.

## The path of a call

1. The sidecar gets a provider kind, `computer`, with an id, a name and models, and no `baseUrl`,
   key or `egress`. Its `fetch` can only send to the tools socket (`<data>/agent/tools.sock`), to
   one fixed path. pi-ai takes a `fetch` per call, as `agent/src/providers.ts` already uses for the
   egress policy.
2. The server's new route on that socket authorizes the conversation ([below](#one-person-only)),
   takes a place in the limits, and sends `POST /models/users/{user}/chat` through
   `Service.Client(user, node)`.
3. The node checks the paired identity and user, its switch and its pause, rebuilds the request and
   sends it to the declared address.
4. The reply streams back the same way. It is always a stream, also for a compaction's summary.

`internal/nodemodels` holds the node's handler and the shapes of its answers. The server's strict
client goes there too, as in `internal/nodefolders`, with the slice that uses it.

### Can today's tunnel carry it?

Yes, with one fix. The tunnel is HTTP/2 inside a WebSocket: 32 KiB frames, at most 64 requests at
once, 8 KiB of headers, no timer on a request, and a drop after 90 seconds with no frame, which the
server's 30-second ping prevents while a model thinks (`internal/nodes/transport.go`,
`node_link.go`, `tunnel.go`, `gate_tunnel.go`).

**The fault.** Data towards either end waits in a queue of 256 KiB, and a queue that overflows ends
the whole tunnel (`linkInboxLimit` and `inbox.push` in `link_frame.go`). The server's HTTP/2 client
sets no receive window, and Go's defaults are far larger. So a program that answers faster than the
person's uplink cuts the tunnel, and every CLI turn, terminal and browser on it. In a test of the
real gate and node code, with the server's side reading 512 KiB/s:

| Reply | Result |
|---|---|
| 2 MiB at once, today's settings | the tunnel ended |
| 2 MiB in 16 KiB parts, 40 ms apart, today's settings | complete |
| 8 replies of 1 MiB at once, 64 KiB window per request only | the tunnel ended |
| 8 replies of 1 MiB at once, 192 KiB window for the connection | all complete |

**The fix** is on the server's side and built: at most 192 KiB of replies on the way at once for the
whole tunnel, below the queue, given back as the bytes arrive
([paired-computers.md](paired-computers.md#the-link-between-the-gate-and-the-node)). It needs no
change on the node, so it protects older computers too. Its price is throughput: about 1.9 MiB/s at
100 ms, for everything on the tunnel. The other direction has the same queue and no such limit; there
the tunnel ended only in tests that sent at 2.5 Gbit/s or more.

### Streaming, cancel and backpressure

- **Streaming.** Each part is flushed at the node and at the server. The rest is the sidecar's work,
  as for any provider.
- **Cancel.** Stop aborts the sidecar's `fetch`, which closes the socket's connection, ends the
  server's request, resets the HTTP/2 stream and ends the node's request to the program. Measured
  in-process: 6 ms from the abort to the closed socket, and under 1 ms for the tunnel's part.
  Whether the program then stops computing is its own matter: Ollama documents a status for a
  request cancelled before it generates; LM Studio's behaviour is to be tried.
- **Backpressure.** A slow reader fills the HTTP/2 window, the node stops reading, and the program
  waits.
- **The sidecar's timers.** Its HTTP client gives up after 5 minutes without headers or data by
  default. They are switched off for this provider only, and the server's limits decide.

### When the computer goes away

| When | What happens |
|---|---|
| Offline before the call | `409`, `computer_model_offline`, at once |
| Paused, or the account check fails, before the call | `409`, `computer_model_paused` or `computer_model_refused` |
| Paused during a reply | the reply finishes; the turn's next model call is refused |
| Connection lost during a reply | the stream is cut, never ended cleanly |
| Computer removed, workspace taken away, account disabled | the reply is cut and the next call is refused |

The agent can call the model many times in a turn, so a pause can end a turn between two calls. That
follows the pause's rule: what runs goes on, nothing new starts.

A cut stream must not look complete. In a test pi-ai reported a cut connection, and also a clean end
with no `finish_reason`, as an error and kept the partial text. pi-durable retries such an error up
to 3 times on the same model, so a short drop heals by itself. While the computer is still away the
next try gets `computer_model_offline`, whose text must match none of pi-ai's retry patterns (they
include `503`, `timeout` and `connection lost`), so the turn ends there. That is why these errors
are `409`. The tunnel's grace for CLI turns doesn't apply: a model's reply can't be read again from
the middle.

## One person only

**No address, so nothing to loosen.** Both egress policies stay as they are. The new kind never
reaches `egressFetch` or an `internal/egress` client, and the sidecar's parser refuses it with a
`baseUrl`, `apiKey` or `egress`. The node uses a dialer of its own for the one declared address.

**The provider's id** is `u<user>-_computer<node>`. The `u<user>-` prefix makes the checks of today
apply unchanged: `providers.Usable`, the policy's *personal provider* source and the
`personal_provider` funding. The underscore can't start the name of an ordinary account, so ids
never collide.

**The conversation proves itself on every call.** An id in a request isn't proof. The sidecar holds
a capability per conversation (`ToolAccess`), which the server verifies with
`agenttools.Service.Authorize`. The model route asks for the same one. The server then checks, each
time:

1. the conversation is active, its owner is a member and not disabled, and nobody else can post in
   it (`conversations.PrincipalOf`);
2. it was started by the owner or by the owner's routine;
3. the computer is that owner's, serves this workspace, and its switch is on;
4. the workspace's policy still allows the model.

A provider in pi-ai isn't told the conversation, only a `sessionId` that pi-durable keeps per
conversation. The sidecar therefore keeps a map from session to conversation, filled when a message
is accepted and in the `beforeRequest` and `beforeCompact` hooks. A session that isn't in the map is
refused, never guessed. After a restart that can fail one compaction; the next turn makes it again.

| Who asks | Allowed |
|---|---|
| The owner's own chat | yes |
| The owner's own routine | yes; it fails plainly when the computer is offline |
| A conversation with a participant | no, and one on this model can't get participants, as with a CLI (`conversation_shared_cli`) |
| An app's agent turn, also the owner's own use of it | no: the app's author writes the prompt |
| A delegated child, or a conversation of a connected assistant | no, at first |
| A workspace account or search | no: there is no workspace form of it |

It is refused when chosen as well, not only at the call.

**Spaces kept off devices stay off.** The model's input leaves the server, so the tools of such a
conversation run with the mark a computer's CLI turn has, and a space with offline downloads off is
refused (`space_kept_off_computers`, `internal/access/computers.go`). Text already in the
conversation is sent, so moving a conversation to this model says that its whole content goes to the
computer.

## At the computer

```
taskto node model set ollama [--address 127.0.0.1:11434]
taskto node model set lmstudio [--address 127.0.0.1:1234] [--key-stdin]
taskto node model show [--json]
taskto node model off
```

- **One section of `node.json`**, `model`: the program and the address. Absent means off. It is read
  again on each request and every second during a reply, so `off` takes effect at once and ends a
  running reply, as another address does. Like the terminal's switch, it is for one pairing:
  unpairing, uninstalling or pairing again switches it off and removes the key.
- **The address** is `127.0.0.1` or `[::1]` and a port, written as numbers. No name, not even
  `localhost`, no path and no other host. The node's own ports are refused. It dials exactly that,
  with no DNS and no proxy.
- **The key** is optional, for LM Studio. It is a file of its own in the node's state (`0600`), read
  from standard input, never on a command line, in `node.json` or sent to the server. `--key-stdin`
  refuses a terminal, where the key would show as it is typed. The file also holds the address it was
  set for, so a key never goes to another one, and each `set` replaces or removes the last key. Like
  the node's credential in user mode, a program of the person can read it.

### The closed list

Checked on 2026-12-27 against the [Ollama](https://docs.ollama.com/api/openai-compatibility) and [LM
Studio](https://lmstudio.ai/docs/developer/openai-compat) documentation.

| | Ollama | LM Studio |
|---|---|---|
| Default address | `127.0.0.1:11434` | port `1234` |
| Key | none; a value is ignored | optional [API token](https://lmstudio.ai/docs/developer/core/authentication), from 0.4.0 |
| Relayed for the server | `POST /v1/chat/completions` | `POST /v1/chat/completions` |
| Read by the node, to list models | `GET /api/tags`, `GET /api/ps`, `POST /api/show` | `GET /api/v1/models`, or `GET /v1/models` when an older version answers `404` |
| Documented and never reachable | among others pull, push, create, copy, delete, `/v1/responses`, audio | among others load, unload, download, `/api/v1/chat`, `/v1/responses` |

The server names an operation, `chat` or `list`, and the node has the path. The node's own reads
carry nothing of the server's but a model name from the node's own list, and only these facts go
back: which of the two programs it is, and for each model its id, name, context length, and whether it
takes tools and images. A fact the program doesn't give is `null`.

**`/v1/responses` stays out on purpose.** LM Studio documents that it and `/api/v1/chat` can use MCP
servers, and that `/v1/chat/completions` can't.

- **The request is rebuilt** from a closed list of fields: `model`, `messages`, `tools`, `stream`
  (always true), `stream_options`, `max_tokens`, `temperature`, `top_p`, `stop`, `seed` and
  `response_format`. Any other field refuses the call. An image must be a `data:` URL, so no program
  is told to fetch an address. The lists inside messages, tools and formats are closed too: the roles
  are `system`, `user`, `assistant` and `tool`, a tool is a function, and a `$ref` in a schema points
  inside that schema.
- **The model** must be in the node's own list.
- **Headers out:** `Host`, `Content-Type`, `Accept`, a fixed `User-Agent`, and the key when there is
  one. Nothing of the server's request is copied. **Headers back:** none; the server writes its own.
- **A redirect is refused**, to any address, the same one included.
- **Errors** become closed codes. The program's own words stay in the computer's log.

**Ollama's cloud models are refused.** A signed-in Ollama serves `:cloud` models through the same
local address, and [they run in Ollama's cloud](https://docs.ollama.com/cloud/models). "The model
runs on this computer" would then be false. `GET /api/tags` and `POST /api/show` mark them with
`remote_host` and `remote_model`; the node leaves those out, and every name that ends in `cloud` after
a colon or a dash, and refuses a call to one. A call is also refused when `POST /api/show` can't be
read, since for some models it is the only mark. LM Studio has a feature with the same effect and no
documented mark ([open question](#open-question-for-the-owner)).

### Limits

Starting values, enforced by the node, and by the server again when its side is built.

| | Limit |
|---|---|
| Request | 8 MiB |
| Reply | 8 MiB, 256 KiB per event |
| Model list | 1 MiB for each read, 100 models, 10 seconds for each read and 30 in all |
| First byte of a reply | 10 minutes: loading a model and reading a long prompt happen here |
| Between two parts | 2 minutes |
| Whole reply | 30 minutes |
| Calls at once | 2 per computer; up to 4 more wait, each at most a minute, then `computer_model_busy` |

Ollama's documentation says it runs one request per model at a time by default on most systems and
queues the rest, so the second call often waits there.

### The computer's side, as built

`internal/nodemodels` is the handler, `internal/nodes/node_models.go` and `node_model_config.go` keep
the setting and the key, and `cmd/taskto/node_model.go` is the command. It works the same on Linux,
macOS and Windows, in user mode and in a protected install.

| Route on the tunnel | What it does |
|---|---|
| `GET /models/users/{user}` | `{"program":"ollama","models":[{"id","name","context","context_max","tools","images"}]}`. `context` is what is in use now, `null` when the model isn't loaded, and `context_max` what the model can do at most |
| `POST /models/users/{user}/chat` | the rebuilt request, answered as `text/event-stream` |

Both ask for the paired identity and user, and refuse a query. No route takes an address, a host, a
port or a path, and none writes the setting. A node from before this answers `404`.

**Refusals** are `{"error","code"}` with one of these codes, before any byte of a reply:

| Code | Status | When |
|---|---|---|
| `model_off` | 403 | no address is set, or the setting can't be read |
| `model_address` | 403 | the address is one of the node's own ports (the CLI tools' relay, the browser's filter: `internal/ownport`) |
| `model_unknown` | 404 | the model isn't in the node's list, or the program says so |
| `paused`, `unsafe_account` | 409 | as for all new work ([desktop-app.md](desktop-app.md#checks-before-work)) |
| `model_busy`, `closing` | 409 | too many calls; the node stops or updates |
| `invalid`, `too_large` | 400, 413 | the request |
| `program_unreachable`, `program_failed`, `program_key`, `program_redirect`, `program_reply`, `program_too_large` | 502 | what the program did, in a closed word |
| `program_timeout` | 504 | a time limit |

- **A reply starts with the first event**, so until then a failure is a plain refusal. Later the
  stream is reset, never ended. A clean end needs the program's `[DONE]`.
- **Each event is checked and written again** as one `data:` line of a JSON object. Comments and
  `event:` lines are dropped. One with an `error` ends the reply.
- **The program's words** go to the computer's log only, at most 1 KiB, and not at all when the key is
  in them.
- **A pause, or an account that turns unsafe, lets a reply finish.** Off, another address, a removed
  computer and a node that stops end it. An update waits for it.
- **Activity.** A reply is `model`, named `ollama` or `lmstudio`, in the app's list. The server's
  route leaves it out unless the request's `X-Taskto-Activity` header names `model`, which no server
  does yet, so Settings doesn't show it.
- **The doctor's** `model` line reads the setting only. It doesn't ask the program, and isn't sent to
  the server.
- `taskto node service status` and `remove` read what a node keeps on disk, so they don't see a reply,
  and `remove` can cut one off.

**For the server's side.** The sidecar's requests have to use `system` and never `developer`,
`max_tokens` and never `max_completion_tokens`, and leave out `store`, or the computer refuses them.

## Threat model

| Who | What they can try | What holds |
|---|---|---|
| **A hostile server** | another port, path or address; pulling or deleting models; reading the key | the node has the address and paths; the request is rebuilt; the key never leaves. It **can** use the model for anything and read every answer. It could already start turns and jobs on a paired computer, so this adds little |
| **Another user** | using the model through a shared chat, an app or a guessed id | the owner check on every call; participants and apps refused; `Client(user, node)` gives a tunnel to its owner only |
| **A hostile page** | calling the program from a browser | not through taskto: the tunnel isn't reachable from a page. Pages calling Ollama or LM Studio directly are those programs' CORS settings, which taskto never asks to loosen. The agent's own browser still refuses loopback |
| **A hostile program on that port** | it gets the conversation, and the key if one is set; it answers with anything | see below |
| **A prompt injection** | the model is told to call tools | the same as any model: the owner's rights, the policy and its approvals |

**A program that takes the port** while Ollama isn't running receives the prompts, and the key. On a computer
with several users it can be another user's. The node can't tell the programs apart, and a key
wouldn't help. The panel says so. Its answer is untrusted, as any model's is, and the server checks
its shape: only `data:` lines with JSON or `[DONE]`, within the limits. It can lie about usage and
models, which only touches the owner's own figures.

**What the owner of the server sees.** The conversation, answers and tool results included, is kept
on the server like any other; only the computing moves. The operator can read the database.
Workspace admins see turns and tokens as for any personal provider, and never the address, the key
or the program's errors. Settings has to say: *the conversation is kept on the taskto server; the
model runs on this computer.*

## How the rest of taskto treats it

- **Agent policy.** It is a personal provider: `deny_personal_providers` refuses it, an allow-list
  must name its models, and a workspace with `nodes: off` has none. No new field.
- **Budgets.** `personal_provider` is never paid by the workspace, so it is neither counted nor
  refused ([budgets.md](budgets.md#what-counts)).
- **Usage** is recorded with that funding. A count the program doesn't report stays unknown, never
  zero.
- **Model choice.** Its models are listed as on this computer, with *offline* or *paused* as a
  state. It is never the default model, for a chat or a routine. A conversation on it stays on it.
- **Images** follow the model's own capability. **Effort** is off at first.
- **Embeddings.** Search uses a workspace's account only (`WorkspaceEndpoint`), indexes in the
  background and is shared by a space's members. A person's laptop can't serve that. With no caller,
  the route would only be surface, so it is left out.

### Tools and context length

This decides whether the feature is useful. taskto's 97 built-in tool definitions are 43 KB of JSON
(41 KB without the browser's), roughly 11,000 tokens before the first message. Ollama
[defaults](https://docs.ollama.com/context-length) to a context of 4,096 tokens under 24 GiB of
video memory and recommends at least 64,000 for agents. Neither program's documentation lists a way
to set it in a chat completions request.

- The node reports the context in use when the model is loaded (`/api/ps`, LM Studio's
  `loaded_instances`) and otherwise only what the model can do at most, marked as such. The server
  never assumes the 128,000 tokens the sidecar defaults to.
- **Under 32,000 tokens, or with no tool support, the conversation runs without tools** and says so.
  Between the two, a short tool list is a later improvement: the sidecar can already offer a chosen
  list (`writeOfferedTools`).
- How to raise the context is said next to the model, for each program.

## Changes, and older versions

**Database.** One table, `node_models`, shaped like `node_terminals`: the computer, its owner, when
it was turned on, and the last list of models. Triggers remove the row when the computer is removed
or loses its last workspace. `provider_accounts` isn't touched: it requires a `base_url` and allows
one kind, and rebuilding a table of sealed keys buys nothing. The table gets its line in
[data-retention.md](data-retention.md).

**API.** `GET`, `PUT` and `DELETE /api/me/nodes/{node}/model`, a browser session only. Turning it on
asks for the password, as sharing a folder does, and is audited (`node_model_on`, `node_model_off`).
`GET …/models` gains a scope and the states above.

**Two switches,** as with folders: the computer declares, then the person turns it on in Settings.
Neither side can do the other's part.

| | What happens |
|---|---|
| Older node, new server | the list route answers `404`; Settings says to update taskto on that computer |
| New node, older server | the routes are never called |
| An older node program after going back | refuses a `node.json` with `model` and stays offline, as with `paused`; `model off` removes the section first |
| Running work | a reply is a new kind, `model`. Readers of that list are strict, so the server asks for it with the `X-Taskto-Activity` header and an older one isn't sent it. Quit counts it |

The tunnel's protocol number and health answer don't change.

## Tests that prove each rule

| Rule | Test |
|---|---|
| A fast reply never ends the tunnel | the table above, through the real gate and node, with a health call after it |
| Only the declared address is dialled | the next port, another loopback address, a name and a proxy variable; a listener on each sees nothing |
| The server can't change address, path or headers | requests with each are refused, and `node.json` is unchanged |
| No admin path is reachable | every other documented path of both programs, encoded forms included; the fake program records none |
| A redirect is refused | to the same address, the next port and a public host |
| The key stays on the computer | absent from every frame of the tunnel, answer, log and error |
| Off, paused and unpaired refuse | each before a byte reaches the program; `off` ends a running reply |
| Another user is refused | another person's id, capability, conversation and node; a participant; an app; a workspace account |
| Access is checked on every call | the workspace, switch, policy and account taken away between two calls of one turn |
| A space kept off devices stays off | a tool reading one is refused in this conversation and allowed in another |
| Egress is unchanged | a `computer` provider with an address is refused, and both policies' tests pass untouched |
| Stop reaches the program | the fake program sees its connection close |
| A cut reply is never complete | the tunnel, the program and the node each ended mid-reply |
| Nothing falls back | an offline computer beside a working provider, which gets no call |
| Limits hold on both sides | each limit against a node that ignores its own |
| Cloud models are left out | a tag with `remote_host`, and the names |

The rules of the computer's side are tested in `internal/nodemodels`, `internal/nodes`
(`node_models_unix_test.go`, through the real tunnel) and `cmd/taskto`; the others wait for their
slice. A fake Ollama and LM Studio in Go serve all of these. CI downloads no program or model. A chat and a
tool call with the real programs are tried by hand before release.

## Slices

The split in three (the computer, the server, the choice in the app) is right, with these changes:

1. **First, on its own: the tunnel's window.** *Built.*
2. **The computer.** *Built*: the `model` section, the commands, the two operations, limits, activity. No
   embeddings.
3. **The server and the sidecar:** the route, the owner check, the provider kind, the table, the
   API, the spaces rule, and the context rule that turns tools off. A plain switch in Settings is
   included, or the slice can't be used.
4. **The app:** finding the programs, the panel, the model choice, the words about data, the help on
   context.

The third is the largest and holds the security rules. If it must be cut, the route and owner check
go first, with the switch hidden.

## What this changes in earlier rules and decisions

No rule of `AGENTS.md` has to change. The sidecar still talks only to the server, egress stays as
strict, no secret reaches an agent and no route skips the owner check. These do change something:

1. **The plan** was that chat completions, models and embeddings pass. This drops embeddings, and
   lets the node itself read three Ollama paths and one of LM Studio's to learn context, tools and
   cloud models.
2. **What a paired computer may do**
   ([list](paired-computers.md#what-a-paired-computer-may-and-may-not-do)) gains a line: answer
   model calls for its owner's own conversations. Until now the built-in agent used a computer only
   for its browser, shared folders and jobs.
3. **"A node never reads a space kept off devices"** (2026-12-12) was decided for turns on a node.
   This extends it to a turn on the server whose model is on the computer.

## Decided by the owner

1. **Cloud models through a local Ollama** are refused, since the promise is that the model runs on
   this computer.
2. **The person's own routines** may use the model; a run fails plainly when the computer is away.
3. **Apps, delegated children and connected assistants** may not, at first.
4. **Embeddings** are left out until something can use them.
5. **A conversation that already holds text of a space kept off devices** may move to this model, with
   the warning that all its content goes to the computer.

The first and fourth hold on the computer. The others are for the server's side, since the computer
isn't told which conversation asks.

## Open question for the owner

**LM Studio's LM Link.** It lets a person use models on their other devices through the same local
address, as if they were local, and LM Studio's documentation names no mark for them in the model
list. So "the model runs on this computer" may not hold there, and the node can't tell. Recommended:
allow it, because those are devices the person linked themselves, and say it next to the model's
name. The other choice is to refuse such models once the program marks them.
