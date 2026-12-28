# Local models: a model on the person's own computer

> **Status: the computer's side ([as built](#the-computers-side-as-built)) and the server's, with the
> sidecar ([as built](#the-servers-side-as-built)), are built, and so are
> [the screens](#the-screens-as-built).** The owner [decided](#decided-by-the-owner) the
> design's questions.

A person signed in to taskto on a remote server gets the built-in agent's answers from a model that
a program on their own [paired computer](paired-computers.md) serves: Ollama, LM Studio, or
[another one](#another-program) that speaks OpenAI's API, such as llama.cpp, vLLM or Jan. Today that can't
work: the sidecar calls a provider's address itself, and `localhost` there is the server.

## The design in short

- **The computer declares one address**, off by default: the program (Ollama, LM Studio or `other`) and one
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

`internal/nodemodels` holds the node's handler, the shapes of its answers and the server's strict client, as
in `internal/nodefolders`.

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
| Paused, or the account check fails, before the call | `409`, `computer_model_paused` or `computer_model_unsafe` |
| Paused during a reply | the reply finishes; the turn's next model call is refused |
| Connection lost during a reply | the stream is cut, never ended cleanly |
| Computer removed, workspace taken away, account disabled | the reply is cut and the next call is refused |

The agent can call the model many times in a turn, so a pause can end a turn between two calls. That
follows the pause's rule: what runs goes on, nothing new starts.

A cut stream must not look complete. In a test pi-ai reported a cut connection, and also a clean end
with no `finish_reason`, as an error and kept the partial text. pi-durable retries such an error up
to 3 times on the same model, so a short drop heals by itself: only the text of `computer_model_cut` says
`connection lost`. While the computer is still away the next try gets `computer_model_offline`, whose text
matches none of pi-ai's retry patterns (they include `503`, `timeout` and `connection lost`), so the turn
ends there. That is why these errors are `409`. The tunnel's grace for CLI turns doesn't apply: a model's reply can't be read again from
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
computer ([when it says so](#the-servers-side-as-built)).

## At the computer

```
taskto node model set ollama [--address 127.0.0.1:11434]
taskto node model set lmstudio [--address 127.0.0.1:1234] [--key-stdin]
taskto node model set other --address 127.0.0.1:8080 [--key-stdin] [--context 65536] [--tools] [--images]
taskto node model show [--json]
taskto node model check [--json]
taskto node model off
```

- **One section of `node.json`**, `model`: the program, the address and, for `other`, what the person
  [states](#another-program). Absent means off. It is read
  again on each request and every second during a reply, so `off` takes effect at once and ends a
  running reply, as any other change of the setting does. Like the terminal's switch, it is for one pairing:
  unpairing, uninstalling or pairing again switches it off and removes the key.
- **The address** is `127.0.0.1` or `[::1]` and a port, written as numbers. No name, not even
  `localhost`, no path and no other host. The node's own ports are refused. It dials exactly that,
  with no DNS and no proxy.
- **The key** is optional, for LM Studio and `other`. It is a file of its own in the node's state (`0600`), read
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
back: which of the three it is, and for each model its id, name, context length, and whether it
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
read, since for some models it is the only mark. LM Studio's LM Link has
no documented mark and is [allowed](#decided-by-the-owner), with a note.

### Another program

`other` is any program that answers `GET /v1/models` and `POST /v1/chat/completions` at a loopback address.
Those two paths are all the node asks of it. Everything else is as for the first two: the address, which has no
default here, the key, the closed request and reply, the limits and the codes. A program that serves them under
another prefix (Jan can) must be set back to `/v1`.

**What the programs say.** Read on 2026-12-28 in their documentation and source; none was run.

| | [llama.cpp](https://github.com/ggml-org/llama.cpp/blob/master/tools/server/README.md) | [vLLM](https://docs.vllm.ai/en/latest/serving/online_serving/) | [Jan](https://github.com/janhq/jan/blob/main/docs/src/pages/docs/desktop/api-server.mdx) |
|---|---|---|---|
| Usual port | see `--port` | see `--port` | `1337` |
| Key | optional, `--api-key` | optional, `--api-key` | optional |
| Context in use | `meta.n_ctx`; with several models, `context_length` of one whose `status` is `loaded` or `sleeping` | `max_model_len` | not said |
| Context at most | `meta.n_ctx_train`, or `context_length` of a model that isn't loaded, documented as an upper bound | | not said |
| Images | `architecture.input_modalities` | not said | not said |
| Tools | not said | not said | not said |
| Runs elsewhere | | | `owned_by` is `remote` |

`meta.n_ctx`, `max_model_len` and Jan's `remote` are in the source, not in the documentation. A field that is
missing or has another shape is unknown, and only that field. A bare `context_length`, with no `status`, counts
as the most the model can do, never as what is in use.

**What the person states.** `--context`, `--tools` and `--images` hold for all models of that program and fill
only what it doesn't say: its own word wins, and a stated context is never above the most it reports. None of
the three says whether a model can use tools, so **without `--tools` the agent has none**, and the command says
so. A wrong statement costs failed or cut replies, on the person's own chats only. vLLM also has to be started
with `--enable-auto-tool-choice` and a `--tool-call-parser`, or it refuses a call with tools.

**taskto can't tell where such a program runs its models.** It may pass the text on to a cloud or another
computer, and nothing in its answers has to say so. The node leaves out and refuses what is marked: `owned_by`
`remote`, a `remote_host` or `remote_model`, Ollama's cloud names, and every entry of an id that has one of
these marks. The rest is said when the address is set, and belongs on screen beside the program. Two more
things to know:

- Jan can [run its own tools](https://github.com/janhq/jan/blob/main/docs/src/pages/docs/desktop/api-server.mdx)
  inside a chat completion (*Execute Tools on Server*, off by default). taskto can't see that.
- llama.cpp's default id of a model is the path of its file, which then is the model's name on the server.
  `--alias` gives it another. With several models, one set up to come from the internet and not there yet may
  be downloaded by llama.cpp when it is first asked; the node leaves out those marked as `downloading` or
  `incomplete`.

### Limits

Starting values, enforced by the node, and by the server again with a little room added.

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
- **Activity.** A reply is `model`, named `ollama`, `lmstudio` or `other`, in the app's list. The server's
  route leaves it out unless the request's `X-Taskto-Activity` header names `model`, as this server's
  does and an older one's doesn't.
- **The doctor's** `model` line reads the setting only. It doesn't ask the program, and isn't sent to
  the server.
- `taskto node service status` and `remove` read what a node keeps on disk, so they don't see a reply,
  and `remove` can cut one off.

The sidecar's requests use `system` and never `developer`, `max_tokens` and never
`max_completion_tokens`, and leave out `store`, or the computer refuses them.

## The server's side, as built

`internal/computermodels` is the route `POST /model/chat` on the tools socket, `internal/nodes/models.go` the
switch, the kept list and the [API](api.md#get-apimenodesnodemodel), `internal/providers/computers.go` the
provider, `internal/conversations/computer_model.go` who may choose it, and `agent/src/computer-model.ts` the
sidecar's part.

- **The provider** is not a stored account. It is made from the computer and its switch each time the list or
  the sidecar's file is written: `{"id":"u1-_computer9","kind":"computer","name":"Own computer","models":[…]}`,
  with no address, key or computer's name.
- **Each call** is checked before a byte leaves: the conversation's capability, the four points
  [above](#one-person-only) and the limit of 6 calls at once per computer. The same is asked **again every two
  seconds** of a reply, with the switch's own id, so one turned off and on again is another. An access that
  ended ends the call at the computer too.
- **The request** is parsed by the node's own closed list, so a field with an address is refused on the server
  already. **The reply** is rebuilt from a closed list of fields; a chunk with another shape, an unknown
  `finish_reason`, an end with none or a limit passed ends it as a failure. The program's words are dropped.
- **Failures** reach the chat as a closed code that the web app translates, `computer_model_` and one of
  `offline`, `paused`, `unsafe`, `off`, `busy`, `refused`, `missing`, `unsupported`, `program`, `key`, `slow`,
  `too_large`, `cut` or `failed`. A failure in the middle of a reply is an event with `error` and no `[DONE]`.
- **Usage** without both counts is unknown. Cache counts are always unknown.
- **Choosing it.** It is refused when chosen for an app, a child, an assistant or a conversation with
  participants, and never becomes a default, a fallback, a copy's first model or an account switch's target.
- **The warning about kept text.** The server doesn't record which spaces a conversation read. So moving a
  conversation that has messages asks for a yes (`computer_model_kept_text`, then `accept_computer`) whenever
  its workspace has a space with offline downloads off. It can ask when no such text is there, and never stays
  silent when the conversation itself read some of a space that still keeps it off. The text of another conversation, linked in a message, is
  sent without that check.
- **A chosen model that was never loaded** is [loaded](#the-first-load) in the background.
- **Tools** are turned off for a model with a small or unknown context or no tool support, and the model is
  told so. They come back when the conversation moves on. The list is read again after each reply. A
  context seen once is kept while the model isn't loaded, for Ollama and LM Studio and as long as the program
  stays the same. For `other` it isn't, so that a context the person no longer states is forgotten.
- **Unpairing** ends a reply and removes the switch with the computer. The sidecar's file may name the computer
  until it is next written; the server refuses the call. Deleting the account removes the row. It is a
  setting, so no export has it, and the offboarding report counts the computer itself.

### The first load

A program often doesn't say a model's context until it has loaded it, and without a context there are no tools.
So when a person starts a chat on a model whose context is unknown, or moves a chat to one, the server loads it
in the background (`internal/computermodels/load.go`, `nodes.Service.LoadModel`):

1. It reads the list again. A context that is known by now ends it there.
2. It asks for a chat completion of one token, with the one word `hi`. Nothing of the conversation is sent.
3. It reads the list again and tells the sidecar.

- **The checks are those of a call:** the conversation is the person's own and nobody else posts in it, they or
  their routine started it, the computer and its switch, the workspace, the policy, and a place among the
  computer's 6 calls. They are asked again every two seconds, and the load ends when one fails, when the
  computer goes away or when the server stops.
- **It can't pile up.** One load at a time per computer, 4 a minute, 10 minutes each at most. A newer choice
  ends the one before, and moving the chat to another model does too. A model is asked once in 10 minutes, so
  one whose program never says its context isn't asked at every choice. Only a load that never reached the
  program, or was given up, may be tried sooner.
- **A failure changes nothing.** The choice holds, and the log gets a closed code.
- **A first message waits up to 15 seconds** for the load of its own chat, then goes on without tools. The
  program can't answer before the model is loaded, so the wait costs little and gives the message its tools. A
  large model can take minutes, and a request held for so long would look broken. The next message has them.
- **A message that chooses the model itself** (a mention, *continue*, a routine's run) starts no load: the
  message loads it, and has no tools if the context was unknown.
- It costs the computer's memory before anything was written, and isn't in the usage figures. A program that
  never says its context, such as Jan or an older LM Studio, stays unknown until the person states it, which
  only `other` allows.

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

**Another program can pass the text on.** With `other`, "the model runs on this computer" is the person's word,
not something taskto checked ([what is refused](#another-program)). What it says of a context, tools and images
is untrusted too, and touches only its owner's chats.

**A choice alone reaches the computer.** Setting a chat's model can make the computer load it. Only the owner
can choose it, with every check of a call, and what is sent is one fixed word.

**What the owner of the server sees.** The conversation, answers and tool results included, is kept
on the server like any other; only the computing moves. The operator can read the database.
Workspace admins see turns and tokens as for any personal provider, and never the address, the key
or the program's errors. Settings has to say: *the conversation is kept on the taskto server; the
model runs on this computer.* For LM Studio it adds that a model may run on another device the person linked, and
for `other` that taskto can't tell whether the program sends the text on.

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
to set it in a chat completions request. [What other programs say](#another-program) is a section of its own.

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

**API.** `GET`, `PUT` and `DELETE /api/me/nodes/{node}/model` and `POST …/model/refresh`, a browser session only. Turning it on
asks for the password, as sharing a folder does, and is audited (`node_model_on`, `node_model_off`).
`GET …/models` gains a scope and the states above.

**Two switches,** as with folders: the computer declares, then the person turns it on in Settings.
Neither side can do the other's part.

| | What happens |
|---|---|
| Older node, new server | the list route answers `404`; Settings says to update taskto on that computer |
| New node, older server | a server from before models never calls the routes. One that knows only Ollama and LM Studio works with those as before. With `other` it refuses the list as a whole: Settings says that the computer's models couldn't be read, they can't be turned on, and what it kept from an earlier program stays listed |
| Older node, server that knows `other` | nothing changes: it has the two programs, and the first load is an ordinary call |
| An older node program after going back | refuses a `node.json` with `model`, or with a `program` it doesn't know, and stays offline, as with `paused`; `model off` removes the section first |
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
| Cloud models are left out | a tag with `remote_host`, and the names; for `other`, `owned_by` `remote` too |
| Another program's facts are never guessed | `internal/nodemodels/other_test.go`: missing, odd and unclear fields, and no tools unless stated |
| Statements are for `other` only | the setting, the command and `node.json` with each of the others |
| An older server isn't misled | its reader accepts the two known programs' lists and refuses the third |
| The first load sends nothing of a chat, once | `internal/computermodels/load_test.go`, and the exact request in `internal/nodes/models_test.go` |
| A first message has tools | `TestRealAgentHasToolsFromTheFirstMessageOnAModelThatWasNeverLoaded` |

The rules of the computer's side are tested in `internal/nodemodels`, `internal/nodes`
(`node_models_unix_test.go`, through the real tunnel) and `cmd/taskto`. The server's are in
`internal/computermodels`, `internal/nodes/models_test.go`, `internal/nodemodels/client_test.go`,
`internal/providers`, `internal/conversations` and `agent/src/computer-model.test.ts`, and
`TestRealAgentAnswersWithAModelOfAPairedComputer` and
`TestRealAgentHasToolsFromTheFirstMessageOnAModelThatWasNeverLoaded` (`make agent-it`) run the whole path: the real server and
sidecar, a paired test computer and a fake program. A fake Ollama and LM Studio in Go serve all of these. CI downloads no program or model. A chat and a
tool call with the real programs are tried by hand before release.

## The screens, as built

taskto never installs, downloads, starts or updates Ollama, LM Studio, another program or a model, and no
screen has a button or a link that does. The screens only fill in the settings of a program the person
already runs.

- **The desktop app's panel**, Access → **Local models** (`web/src/desktopPanel/LocalModels.tsx`,
  `desktop/local_models.go`): one row per program, Ollama's and LM Studio's with the usual address, LM
  Studio's and another program's with an optional key. Another program has no usual address, and the
  person may say its context size and whether its models use tools and read images, each left empty when
  they don't know. An address may be pasted as programs show it, such as `http://localhost:8080/v1`, and
  only this computer's host and port are taken from it (`typedAddress.ts`). As each `set` replaces everything, the form sends all of it again and says that the
  key has to be typed again. It runs `taskto node model set`, `show`, `check` and `off`. The key goes to
  the command by standard input and never comes back to the page. No program is asked anything before the
  person sets it or presses **Check**. An install that isn't the app's own is only shown, and a computer
  that isn't paired is told to pair first, since pairing removes the setting.
- **`taskto node model check [--json]`** reads the list of models of the program that is set, under the
  limits of the list above, and says `answers` with their number, `off`, `unreachable`, `key`, `slow` or
  `failed`. It takes no address and changes nothing.
- **Settings → Your computers → Models** (`web/src/settings/ComputerModels.tsx`): the person's switch,
  with their password to turn it on; the computer's state in words; each model with its context and
  whether it has tools; how to raise the context in that program; and refresh. It has no field for an
  address or a key: it points to the app on that computer and gives the commands for one without the app.
- **The model menu** (`web/src/conversations/ModelPicker.tsx`) lists them under the computer's name,
  marked as the person's own, with a note when the computer is away or the model has no tools, and says
  that LM Studio may run a model on a linked device and that taskto can't tell whether another program
  uses a cloud. While the chosen model's context isn't known the list is read again every 5 seconds, 24
  times at most, so the note goes away once the model is [loaded](#the-first-load). They are left out
  where the server refuses them: a chat with other participants or one an app, an agent or an assistant
  started, the defaults for new chats, the queue of a limit and an app's agent.
- **Text kept off devices**: on `409 computer_model_kept_text` the person is asked, and only a yes sends
  the same request with `accept_computer: true` (`useKeptTextQuestion.ts`).

A test pairs a real node with a fake LM Studio and goes from the switch to a reply
(`web/e2e/app/local-models.e2e.mjs`).

## Slices

The split in three (the computer, the server, the choice in the app) is right, with these changes:

1. **First, on its own: the tunnel's window.** *Built.*
2. **The computer.** *Built*: the `model` section, the commands, the two operations, limits, activity. No
   embeddings.
3. **The server and the sidecar.** *Built*: the route, the owner check, the provider kind, the table, the
   API, the spaces rule, and the context rule that turns tools off.
4. **The app.** *Built*: the panel's shortcuts and its check, the switch, the model choice, the warning,
   the words about data, the help on context.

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
6. **Other programs** (2026-12-28): any program that speaks OpenAI's API may be declared, at the computer, with
   what it doesn't say stated there.
7. **LM Studio's LM Link** (2026-12-28) is allowed. It serves models of the person's other devices through the
   same local address, and LM Studio's documentation names no mark for them, so the node can't tell. Those are
   devices the person linked themselves; a note beside LM Studio's models says so on screen.
8. **A model that was never loaded** (2026-12-28) is loaded when it is chosen ([as built](#the-first-load)).
   taskto still never installs, downloads or starts a program or a model.

The first, fourth and sixth hold on the computer. The second, third, fifth and eighth hold on the server, since the computer isn't told
which conversation asks.
