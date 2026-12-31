# The agent's tools: knowledge base, boards, apps and routines

In a conversation, the agent searches, reads and writes the knowledge base, works the
boards and builds personal apps with tools. The tools run in the agent sidecar (`agent/src/taskto-tools.ts`), but
the work is the Go server's (`internal/agenttools`): each tool call is a request back into
the server, which does it for the conversation's owner, with exactly their access. The
board tools' contract is in [boards-agent-tools.md](boards-agent-tools.md).

People's own agents get the same tools over MCP ([mcp.md](mcp.md)), for an access token's
user in its workspace, through the same code (`agenttools.Service.Call`): only how the
caller is found, and who a change is marked as made by, differ. Conversations that run on
Claude Code, Codex or Grok Build get them over MCP too, for the conversation's owner, with a
token for each turn, the browser's among them ([cli-tools.md](cli-tools.md)).

## The definitions

Each tool's name, description and argument schema (JSON Schema) is defined once, in
`internal/agenttools/tools.json`, with `read_only` for the tools that change nothing and a
`class` ([agent-policy.md](agent-policy.md)). The
MCP server lists them from there (`agenttools.Definitions`), read-only ones with
`readOnlyHint`. The sidecar imports a copy, `agent/src/taskto-tools.json`, which
`go generate ./internal/agenttools` writes and a test keeps identical; it runs read-only
tools again after a crash (`replay: 'safe'`), and never a write. Change a tool in
`tools.json`, then run `go generate`.

`grant` names the switch that gives the tool to a connected assistant (`write_docs`, `boards` or `apps`,
[mcp.md](mcp.md#what-a-connection-may-change)). A tool without one is refused to an assistant, unless
`Assistant.Allows` names it for another of its switches.

`no_approval` marks a tool that a workspace's [approval classes](agent-policy.md#approval-classes)
never apply to: `ask_question`, `propose_memory` and `request_secret`, which only put a question to the
conversation's owner, so requiring the owner's approval of them would wait for an answer to
the question that asks for it. A test lists the flagged tools, so a new one can't be added by
accident. Every other tool of an approvable class is asked about when the built-in agent calls it in
its owner's own chat (`409 agent_tool_approval`; [agent-policy.md](agent-policy.md#the-built-in-agents-chat)): the owner
answers in the chat's question list, and it runs only on the retry of the identical call after the owner's Allow, exactly once. Through every other surface it is refused
with `agent_approval_unavailable` while its class needs approval, and counts that refusal in the activity view; a routine's
run also records the class ([agent-policy.md](agent-policy.md#approval-classes)).

What the framework does with a server tool that a crash interrupted is tested against the
real sidecar (`TestAnInterruptedServerToolIsRunAgainOnlyWhenItIsReadOnly`, `make agent-it`):
the sidecar is killed while the call is in flight on the tools socket and started again.
A read-only tool (`list_spaces`) is called again, so the server sees it twice. A tool that
changes something (`write_doc`, `replay: 'unsafe'`) is not called again and not dropped:
the model is handed the error `Tool write_doc was interrupted and may have partially run`
as the tool's result, and the server saw the call once. The next identical call the model
makes reaches the server as a new call. So an interrupted call that changes something is never repeated by
the framework; whether it ran is decided by the server's own state. The store the built-in
agent's mandatory approvals will use (`internal/toolapproval`) relies on this: an approval is
marked used before the tool runs, so the model's retry after an interruption is asked again
instead of running twice.

### A call that needs the owner

When the server refuses a call with `409 agent_tool_approval` ([agent-policy.md](agent-policy.md#the-built-in-agents-chat)),
the sidecar's tool wrapper (`serverTool`, `agent/src/taskto-tools.ts`) does not hand that refusal to the model at once: it waits
for the owner, so the turn goes on instead of ending with "waiting for your approval" and needing a second message. The wrapper
is a waiting mechanism and never an authority. It keeps no approval, decides nothing, and sends no id on the repeated call: the
server finds and claims the `allowed` row by what the call is, so a wrapper that repeats a call can't make the server run
anything it would not run for the model's own repeat.

- **The poll.** `GET /approvals/{id}` on the tools socket (the id is the refusal's `params.id`), with the conversation's
  capability like a tool call, answers `{"state": …}` and nothing else, never the tool, its arguments, the summary or the
  class: `pending`, `allowed`, `denied`, `expired` or `gone` (the call was claimed already). It reads and writes nothing
  and counts nothing. A capability of another conversation, another person's or another workspace's, an id nobody made and a
  row that no longer exists all get the same `404`, so a poll learns nothing of an approval that is not its own; a
  conversation that is archived, shared or whose owner left is refused as a tool call is. Each poll takes the conversation's
  `Gate` (weight 1) for its own duration only, so a sharing change or a shutdown never waits for a wait, and a poll that
  meets a change in progress answers after it.
- **The wait.** The wrapper polls every 3 seconds, each poll a short request of its own (the 60 second limit of a call is not
  touched), with the turn's abort signal: a Stop ends the wait at once, the next poll is never sent and the turn ends as it
  does for any stopped tool. The conversation is "running" meanwhile, and the owner sees the question. At most 20 minutes, the
  life of an approval; after that the first refusal goes to the model as it would have without a wait, and the model may
  call again (a new question).
- **`allowed`** repeats the identical call once, with the same arguments and run inputs. The server's answer is the result
  as it is: the tool's, or a refusal (a class denied since is `agent_tool_denied`, an approval claimed by another call or ended
  by a sharing change is a new question that the wrapper does not wait for again).
- **`denied`** repeats the call once too, so what ends the wait is the server's own `agent_tool_approval_refused` with its
  `until`, which runs nothing (the refused call is held for 5 minutes).
- **`expired`, `gone`, an id the server does not know (`404`), a state the wrapper does not know, the life ending, or a server
  that can't be reached** (after the connection's 5 second retry) end the wait with the first refusal, and the call is not
  repeated: no new question is made by waiting. A poll the server refuses itself (`401`, `403`) ends it with that refusal.
- **A sidecar that crashes while waiting loses the wait, never the approval.** The wrapper is gone, but the row is in the
  database; the call is `replay: 'unsafe'`, so the framework hands the model the interruption instead of running it again
  (the test above), and the model's next identical call claims the `allowed` row, or finds the question still live.
  The server that restarts is polled like any other: state is the table's, not memory's.
- **Two wrappers or a wrapper and a model's retry** of one call race for one `allowed` row: the server's claim lets one run
  and asks again for the other, which is not waited for again (`TestAnAllowRunsExactlyOneCallEvenWhenRaced`).

Every other refusal, `409` with another code included, reaches the model untouched. A test against the real sidecar
(`TestTheSidecarWrapperNeverRunsACallTheServerRefused`, `make agent-it`) checks that allowed runs the call exactly once and
that denied, expired, a stop and a server that goes away each end the wait with the server's refusal and run nothing.

## The channel

- **An owner-only socket, for the sidecar only.** The supervisor (`agentrt`,
  `SupervisorConfig.Tools`) serves the tools on `<data>/agent/run/tools.sock`, next to the
  sidecar's own socket, in the same mode-700 directory, the socket itself mode 600. It is
  opened after the agent runtime's database lock is taken (so a socket left there is a
  crashed server's, and is replaced) and closed after the last sidecar has exited. The
  sidecar learns its path from `TASKTO_AGENT_TOOLS_SOCKET`; without it, it has no
  knowledge-base or board tools. Nothing of this listens on the network, and it has no
  sessions or cookies.
- **A capability per conversation.** The server issues each conversation a capability,
  `ttc1.<conversation ID>.<MAC>`, an HMAC-SHA256 under a key derived from the server key
  (`serverkey.Key.MAC`) over the conversation API's ID and the agent runtime's, so it
  never fits another conversation that came to have the same ID. Every message sent to the
  conversation carries it to the sidecar (`capability` on `POST /conversations/:id/submit`),
  which keeps the newest in a conversation document of its own (`taskto.tool-access`):
  not part of the conversation's view, so it never reaches a browser; durable, so a run
  resumed after a restart still has it; and empty in a fork, a conversation the server
  never issued one for. A conversation from before this, or after the server key changed,
  gets it with its next message. The message that carries the capability also carries
  `deniedClasses`, the workspace's denied tool classes, from which the sidecar stops offering
  those tools to the model ([agent-policy.md](agent-policy.md#what-is-enforced)). A turn of a
  conversation a connected assistant opened has another capability and a list of its own
  ([architecture.md](architecture.md#turns-of-a-connected-assistant)).
- **Every call is checked again.** A call is `POST /tools/<name>` with the tool's
  arguments as a JSON object and `Authorization: Bearer <capability>`. The server looks
  the conversation up: it must exist, not be archived, and its owner must still be a
  member of its workspace (`403` otherwise); then it checks the MAC (`401` otherwise). Each
  space a call names is checked with `access.Checker` for the owner, now, and must be in
  the conversation's workspace: a space they can't read, of another workspace, or that
  doesn't exist is `404 not found` alike. So losing a space's membership, the space being
  archived, the conversation being archived or the owner leaving the workspace takes
  effect from the next call. The capability only says which conversation a call is for;
  the sidecar never says whom it is for.
- **A call that needs the owner waits in the sidecar** ([below](#a-call-that-needs-the-owner)).
- **Changes are the owner's, made by the agent.** A document written is committed with
  the owner as author and the agent (`taskto.ai agent`) as committer
  (`knowledge.Author.Agent`), so the history shows both. Board changes are
  `boards.Actor{UserID: owner, Agent: true}`: cards, edits and comments say the owner made
  them through the agent. Apps the agent creates or changes say so the same way
  (`apps.Actor`). Over MCP, the committer is the access token instead
  (`<name> (access token)`), and board and app changes carry its name too (`via`). The
  agent builds and changes apps, and runs their actions (`run_app_action`: adding, changing and
  deleting records) for its user. It has exactly its user's roles in an app ([App roles](api.md#app-roles)): a
  user who may only submit records can't have it change the app (`403`), and one who reads
  only their own records gets only those from `list_app_rows` and `query_app_rows`, and totals of those alone. It has no tool to set roles,
  and nothing in a definition grants any.
- **Actions run with a token are limited.** The actions a user's access tokens run in a workspace,
  over MCP (`run_app_action`) and over REST (`POST …/apps/{app}/actions`) together, are a budget of
  60 a minute (a token bucket, in memory, with a burst of 60: `apps.TokenActionsPerMinute`): over it
  is `429 app_token_rate_limited` with `Retry-After`, a tool error for the model that says how many
  seconds to wait (an operation that already committed is answered as a replay). A person's session
  and a conversation's own agent are not limited. Deleted records and their history are kept until a
  retention rule removes them, so the budget is what bounds how fast they grow.
- **An app's action runs as the web app's does.** `run_app_action` calls the code behind
  `POST …/apps/{app}/actions` (`apps.Service.RunAction`, which shares `runChange` with the route), not a
  copy of it: the live release's action is planned from its context, the user's right to submit (an insert)
  or to modify records (an update or a delete, all of them or only their own) is checked inside the
  transaction, the collection's rules and the locks of captured values apply, the record's history keeps the change (the
  user's, marked as the agent's or the token's) and the action's effects go to the outbox, to be done afterwards
  as the user. A navigation changes nothing and is refused. An action with a `send_message` effect (a reply to someone outside) is refused too, with `app_action_needs_person`, before anything is written: `list_app_actions` shows it as not allowed, and an entry of such an action that an agent queued before the rule fails without calling the sender. Only a person pressing the button sends, so the agent asks them to; an action that declares `writes` (the Inbox's `suggest_reply` writes only the suggested reply) can't change any other field, for an agent or a person (`app_action_field_outside_scope`), so a suggestion can't pose as a reply or as a sent one. A waiting entry an agent queued whose message the provider had already accepted still completes, and is never sent again. The agent can't capture a photo, a signature or a
  location, so an action of its own that sets one is refused (`400`); an update that leaves them out keeps them. The
  tool is not read-only, so a CLI conversation asks the owner first ([cli-tools.md](cli-tools.md)) and the
  sidecar never repeats it after a crash; an `operation` (the route's idempotency key, 8 to 64 characters, never empty) makes a retry safe: the same request, `expected_release` included, is answered as the first was even if the app was published since, and another request under the key is `409`.

Refusals are `4xx {"error": "…"}` with a message for the model: `400` invalid arguments,
`403` read-only (a viewer, an archived space or board), `404` not found, `409` a stale
version, a changed document or a full app, `410` an older version of an unversioned file, whose bytes are gone, `413` too large. The sidecar turns them into error
results, `error: <message>`.

## The tools

| Tool | Arguments | Does |
|---|---|---|
| `list_spaces` | | The spaces the user can read in the conversation's workspace: `id`, `name`, `kind`, `access` (`read`/`write`), `archived`. |
| `list_skills` | | The skills available in this context ([skills.md](skills.md)), empty in a chat with a viewer: each one's `name`, `title`, `description` (when to use it) and `scope` (`user`, `space` with its `space_id`, or `workspace`), most specific first, a skill of the same name shadowed by the more specific one, at most 100 with `omitted` counting the rest. No body. |
| `read_skill` | `name` | A skill's `body`, with its `name`, `title`, `description` and `scope`, if the user has it now; `404` (`skill_not_found`) when they don't, whether it doesn't exist, is another person's own, is of a space they can't read or is disabled. A viewer or exclusion by the chat’s saved selection also gives `skill_not_found`. The access is read again at each call. It is advice: it never widens what the agent may do ([skills.md](skills.md#what-a-skill-is-not)). |
| `list_members` | `space_id`?, `cursor`? | The people who can be assigned a card, with the `id` that `create_card` and `update_card` take as `assignee.id`: `id`, `name`, `email` and `role`. Without `space_id`, the workspace's members (`admin`/`member`), whom every member sees; with it, one space the user can read: a shared space's members (`editor`/`viewer`) or a private space's owner alone. A space the user can't read, of another workspace or that doesn't exist is `404 not found` alike, so a workspace admin who isn't in a shared space doesn't see its members either. Assign in a card's space with that space's `space_id`: the assignee must be able to see it. `space_id` must be a whole number of 1 or more when given (`null` is refused, not read as the whole workspace). People come by `id`, at most 500 and 64 KiB a page; when there are more, `next_cursor` is the `cursor` of the next page. The check of who may ask and the list are of one database snapshot. |
| `search_docs` | `query`, `space_id`?, `limit`? (1–20, default 10), `offset`? | Search one space, or every space the user can read ([api.md](api.md#search)); semantic search only where its space consented. |
| `search_cards` | `query` (at most 500 bytes of UTF-8), `space_id`?, `limit`? (1–20, default 10), `offset`? | Search the cards on boards, in their title, body and comments, in one space or every space the user can read ([api.md](api.md#searching-cards)); full text only. Each result has its `space_id`, `board_id` and `card_id` for `show_card`, its `title`, `column` and the passage that matched. Best first; `incomplete: true` if cards that changed a moment ago were left out (and then no `next_offset`: search again). Only a card's newest comments, up to 256 KiB, are searched, so a word only in an older comment is not found and no result is not proof of absence. Never a card of a board the user can't read. A `space_id` or `limit` that is `null` or 0 is refused (leave it out), for `search_docs` too. |
| `search_records` | `query` (at most 500 bytes of UTF-8), `space_id`?, `limit`? (1–20, default 10), `offset`? | Search the records (rows) of the user's apps by the words in their text fields (strings, choices, barcodes the app's live release declares; never a field's name), in one space or every space the user can read ([api.md](api.md#searching-app-records)); full text only. Only the records the user may read by their roles in each app are found (all of an app's, or only those they made); never a draft's, an archived app's or a deleted record. Each result has its `space_id`, `app_id`, `app_name` and `record_id`, and the passage that matched, newest change first; read the record with `query_app_rows` or `list_app_rows`. `incomplete: true` if records that changed a moment ago were left out (and then no `next_offset`: search again). Number, date and other non-text fields are not searched. |
| `search_conversations` | `query` (at most 500 bytes of UTF-8), `limit`? (1–20, default 10), `offset`? | Search the user's own earlier conversations with the agent, by their title and what the user and the agent said ([api.md](api.md#searching-conversations)); full text only. Only this user's conversations in this workspace, never anyone else's, and the current one may be among them; no `space_id`. Each result has its `conversation_id`, `title`, `archived`, `updated_at` and the passage that matched. `incomplete: true` if conversations that changed a moment ago, or that the agent runtime couldn't be asked about, were left out. Only the newest 256 KiB of a conversation are searched, and what tools returned is not. Available in a private conversation (even a viewer disables this search) and to external MCP clients whose owner explicitly [allows conversation reads](mcp.md#conversation-reads). The default token and computer catalogs keep the `no_token` restriction. When a result comes from a conversation only its owner may read, the calling conversation gets the same owner-only mark before the reply is released, and `notice` tells the agent to say that it can't be shared any more. |
| `list_docs` | `space_id`, `folder`?, `after`?, `limit`? (1–200, default 100) | A space's documents and files, by path; `next` is the `after` of the next page. |
| `read_doc` | `space_id`, `path`, `offset`?, `at`? | A Markdown document or a plain-text file (up to 1 MiB: code, data, notes), 32 KiB at a time from `offset` (bytes); `next_offset` while there is more. `at` is a commit from `doc_history`: the file as it was then (`at` is echoed back); a commit that isn't in the space's history (one a failed change left behind) is `404`. A PNG, JPEG, GIF or WebP image (`.png`, `.jpg`, `.jpeg`, `.gif`, `.webp`, by its name and checked again by its first bytes) of up to 5 MiB comes back as the image itself, for the model to look at, with a text part of `path`, `version`, `size`, `mime` (and `at`): `offset` doesn't apply, a larger or mislabelled one is `400`, and the same checks as for text decide who may read it (see [images](#images-from-tools)). Any other binary (a NUL byte or invalid UTF-8, whatever the file's name, `.md` included), a text file over 1 MiB and an unversioned file (a `.docx`, `.xlsx`, `.pptx` or `.pdf` is the exception: it is read whether or not its bytes are in git) are `400`, decided from the file's size and kind before its content is loaded. An `offset` past the end, or inside a multibyte character, is `400`: use `0` or a `next_offset`. `version` is what `write_doc` needs. A `.docx`, `.xlsx`, `.pptx` or `.pdf` file is read as its extracted text, in the same pieces ([below](#reading-office-files)); its reply also has `format` and, when the text was cut, `truncated` and `reached`. |
| `write_doc` | `space_id`, `path`, `content`, `base_version`?, `message`? | Creates (no `base_version`) or replaces (the version read) a Markdown document. |
| `move_doc` | `space_id`, `from`, `to`, `base_version`?, `message`? | Renames or moves a document, a file or a whole folder (`base_version` only for a document); `to` must not exist (`409`: nor a name that differs from an existing one only in case or in how an accent is written, which on macOS and Windows is the same file), and a document doesn't move into itself. A move that would change a file between versioned and unversioned storage (`draft.md` to `draft.zip`, which takes its older versions out of history) is `400`, checked under the space's write lock: a person renames it in the web app. In CLI turns it asks the owner first, like `write_doc` ([cli-tools.md](cli-tools.md#permissions)); the built-in agent asks for none of its tools. |
| `delete_doc` | `space_id`, `path`, `base_version`?, `message`? | Deletes a document or file, not a folder. A document's history stays, so `restore_doc` brings it back; an unversioned file (large, audio, video, an archive) is refused with `400`, checked under the space's write lock, since its bytes would be gone for good and the built-in agent asks no one: a person deletes it in the web app (the web app's own route is unchanged); the permanent removal of old versions is an admin's, in the web app ([api.md](api.md#taking-a-files-old-versions-out-of-history)), and no tool does it. In CLI turns it asks the owner first (not read-only); the built-in agent asks for none of its tools. |
| `doc_history` | `space_id`, `path`?, `before`?, `limit`? (1–50, default 20) | The commits that changed a document, newest first (the whole space's without `path`): `commit`, `author` (the user) and `agent` (when one made the change), `time`, `message`, and for a document `change` (`create`, `update`, `delete`), its `version` after and whether git keeps its `versioned` bytes. `next` is the `before` of the next page. It doesn't follow renames. A `before` that isn't in the space's history is `404`. Read-only. |
| `restore_doc` | `space_id`, `path`, `commit`, `base_version`?, `message`? | Makes a document what it was at `commit` (from `doc_history`), as a new commit; it also brings back a deleted one. An unversioned file's older version whose bytes are gone is `410`; a `commit` that isn't in the space's history is `404`. Since the built-in agent asks no one, it is refused with `400`, under the space's write lock, when it would replace an unversioned file with different content (the current bytes would be removed for good) or put a pointer where the file would be versioned; a person restores those in the web app (the web app's own route is unchanged). In CLI turns it asks the owner first. |
| `list_boards` … `restore_card` | | The board tools of [boards-agent-tools.md](boards-agent-tools.md). |
| `app_catalog` | `topic`? | What an app may be made of: the components and their props, the functions, the field types (time and choice included), screens and navigation, the rules, and the bundled example apps. The rules of features not every app uses are kept out of that reply, so it stays well under the result bound: `topic` is one of `series` (series, Chart and date filters for lists and summaries), `effects` (effects and reminders), `contributions`, `icons` and `capture` (photo, location, signature and barcode fields), and returns only that feature's rules; the reply lists the topics. |
| `list_apps` | `space_id`, `archived`? | A space's apps, without definitions; `archived: true` includes the offline ones. |
| `list_integrations` | `space_id`, `app_id`? | The integrations (outside services, [integrations.md](integrations.md)) an admin has allowed in the space, so an app is built against what exists: each one's `name`, `display_name`, `kind` (`payments`) and `status` (`active`, or `disabled` while an admin has switched it off), and nothing of the account behind it (no id, provider, key, limit, webhook address or other space). `slots` is always there: an empty list without `app_id`. With `app_id`, for an app the user may design or publish (`403` otherwise), it lists each slot the draft declares, its `kind`, the `status` of the approval of its contract (`none`, `requested`, `approved`, `rejected`, `revoked`) and, if the live release declares it, `live_status` and `live_usable`. An app declares a slot of a kind and never names an integration: a person asks for the approval from the app builder and an admin gives it ([api.md](api.md#integrations-of-an-app)); the agent can do neither, and the tool only reads. |
| `show_app` | `space_id`, `app_id` | An app with its draft definition, its `version`, and the live release (number and needs, not its definition) with `unpublished_changes`. |
| `list_app_rows` | `space_id`, `app_id` | An app's data: the rows the user may read (all, or only their own: [App roles](api.md#app-roles)), oldest first, each with its `id`, its `_revision` and the fields its live release's collection declares (deleted rows are not listed); an offline app's too. An attachment field (photos) holds a list of `{id, content_type, size, width, height}`: the agent sees what photos a row has, never their bytes, and can't upload or attach one ([Photo attachments](api.md#photo-attachments)). A signature field holds one such object; a location field `{lat, lon, accuracy_m, captured_at, source}` and a barcode field its text: the agent reads them and can't capture one ([Location, signature and barcode fields](api.md#location-signature-and-barcode-fields)). |
| `query_app_rows` | `space_id`, `app_id`, `state`?, `filters`?, `search`?, `sort`?, `dir`?, `limit`? (1–200, default 50), `cursor`?, `aggregates`? | A page of an app's rows with filters, search and an order, and `total` and `aggregates` over **all** the rows that match ([api.md](api.md#get-appsapprecordsquery) has the filters, the order and the paging): the rows the user may read, each as `list_app_rows` has them. `next_cursor` goes back as `cursor` with the same query for the next page; a page too long for one reply is made shorter, and the cursor continues after the last row sent. |
| `list_app_actions` | `space_id`, `app_id` | What an app's live release lets you do to its records: its actions that insert, update or delete (`name`, `kind`, `allowed` by the user's roles, and the `effects` kinds), the collection's fields and the user's `access`. An app that isn't published, or is offline, is `409`. |
| `run_app_action` | `space_id`, `app_id`, `action`, `expected_release`, `id`?, `context`?, `expected_revision`?, `operation`? | Runs one of those actions as the user: an insert with `context` (the fields; the row's id is never in it), an update with `id` and the fields to change, a delete with `id`. `expected_release` (the `release` `list_app_actions` returned) is required: the action runs only if it is still the live release inside the write transaction, and otherwise nothing is done (`409`), so an app published since is never run, and its effects never set going, without the agent having been told. `expected_revision` (the `_revision` read) refuses a row that has changed meanwhile (`409`). A role that doesn't allow it is `403`, a value the collection doesn't accept `400` with the field's message. The reply is `{action, kind, id, revision, changed, effects_queued}`; `effects_queued` counts the effects actually queued (one whose condition the record doesn't meet is not). A retry of a request already made under its `operation` is answered `{action, kind, changed, effects_queued, replayed: true}`: it has no `id` or `revision` (nothing was done again), so the caller finds the row with `query_app_rows` (the same receipt answers a retry after the user's role changed or the app went offline, if the request did commit): never the record's data, which the read tools give if the user may read it. |
| `create_app` | `space_id`, `name`, `definition` | Saves a new app, as a draft, in a space the user may write, checked strictly against the catalog ([api.md](api.md#personal-apps)), including up to 5 `schedules` that run an insert action on a calendar ([api.md](api.md#schedules-of-an-app)): they run as whoever publishes the app, and the agent can't pause or resume one; it is launched once published. |
| `publish_app` | `space_id`, `app_id`, `version`, `note`?, `acknowledge`? | Publishes the draft on request using the publisher’s access, approval and compatibility checks. An optional plain-text note (up to 500 characters) appears in release history. |
| `update_app` | `space_id`, `app_id`, `version`, `name`?, `definition`?, `archived`? | Renames an app, replaces its **draft** definition (schedules included; the user must hold the design right; the live release, which people use, is untouched until the draft is published, [api.md](api.md#drafts-and-releases)), or takes it offline and back (the publish right). The agent can publish when asked; rollback is for a person. |
| `list_gallery_apps` | | Lists verified gallery apps and catalog status, with the same summaries as the gallery page. |
| `install_gallery_app` | `space_id`, `gallery_id`, optional `name` and `board` | Installs a gallery app as an independent draft in a writable space. The catalog must still be unexpired; board and role rules match bundled templates. Nothing is published or approved. |
| `list_app_templates` | | Lists the bundled starter templates with `id`, `version`, `name`, optional `icon`, `description`, `recommended_space`, `needs_board` (installing it needs a board its effects make cards on), `captures`, the `roles` an install makes and the Home `widgets` it offers ([templates.md](templates.md)). The same for everyone in a workspace. |
| `install_app_template` | `space_id`, `template_id`, `name`?, `board`? (`{space_id, board_id}`), `locale`? (`en`, `pt-BR`) | Makes a new app in a space the user may write from a template, as the API's install route does ([templates.md](templates.md)): a **draft** with the template's definition, never published, with no records. A template with `needs_board` takes a board the user may write (and refuses one otherwise). A template with roles gives them as it defines, to the user and, if it says so, the space's other members: the agent chooses no roles. `locale` is the [language of the app's text](templates.md#languages), English if left out: the agent gives the user's. |
| `duplicate_app` | `space_id`, `app_id`, `name`?, `destination_space_id`?, `source`? (`live`/`draft`) | Copies an app's definition into a new **draft** app, in the same space or another of the workspace the user may write, as the API's duplicate route does: no rows, attachments, releases, role assignments, effect state or secrets come with it; an effect aimed at a board the user can't write is cleared, and the copy can't be published until a person chooses one. The user must be able to see the source: `source` `draft` needs the right to design or publish it, and by default is that draft for them and the live release for everyone else. |
| `list_app_effects` | `space_id`, `app_id`, `status`? (`pending`, `running`, `done`, `failed`, `active`), `record`?, `before`?, `limit`? (1–200, default 100) | An app's recent effects (the cards and documents its actions make), newest first, to diagnose them: `status`, `attempts`, `error` (a code, with its parameters where the user may read the target), what each made, and `active` and `failed` counts. Only the effects of records the user may read are shown ([api.md](api.md#effects-of-actions)); a page too long for a reply is cut shorter, `more` says there are older ones and the last `id` shown goes back as `before`. Retrying is for the person who acted, in the web app. |
| `list_app_releases` | `space_id`, `app_id`, `before`? | An app's releases, newest first and without their definitions: `number`, `published_at`, `published_by`, optional `note`, `live`, `definition_version`, `requires`; a reply that is cut short says `truncated` and its `next` is the `before` of the next page. For people who may design or publish the app; rolling back is for a person. |
| `show_app_roles` | `space_id`, `app_id` | Who holds which role in an app: `grants` (each for one `user_id` from `list_members`, or `null` for everyone else) and every role there is. Read-only, for people who manage the app's roles, as over HTTP ([api.md](api.md#app-roles)); the agent has no tool to change roles. |
| `list_record_collections` | `space_id`, `app_id`?, `offset`? | The record collections of a space, or of one app in it ([record-store.md](record-store.md#the-agent-tools)): `name`, `version` and `declaration`; a list too long for a reply says `truncated` and `next_offset`. Read-only. |
| `declare_record_collection` | `space_id`, `app_id`?, `name`, `declaration`, `version`? | Declares a collection, or with the `version` last read changes it, under the table of allowed changes, and answers its `id`, `name` and `version`. For people who may write the space (an app's builders for an app's). |
| `list_records` | `space_id`, `app_id`?, `collection`, `filters`?, `sort`?, `desc`?, `limit`?, `cursor`? | A page of the records the user may read, the `count` of those the filters select, the `scope` applied and `next`. Filters and sorts name declared fields only; a page too long for a reply is made shorter, and its `next` goes on from its last record. Read-only. |
| `get_record` | `space_id`, `app_id`?, `collection`, `id`, `history`? | One record; with `history`, its history instead (also of a deleted record, for those who may read it), each entry with its `via`, the oldest left out when it doesn't fit a reply (`omitted`). A record too large for a reply has the values of the fields in `cut` shown cut short; they are stored whole. Read-only. |
| `create_record` | `space_id`, `app_id`?, `collection`, `fields`, `client_key` | Saves a record as the user. `client_key` is required: a create sent again with the same key returns the first record. |
| `update_record` | `space_id`, `app_id`?, `collection`, `id`, `version`, `fields` | Merges the named fields (`null` removes one); a stale `version` is `409 record_conflict`, naming the current version. |
| `delete_record` | `space_id`, `app_id`?, `collection`, `id`, `version` | Deletes a record the user may delete; its history stays, read with `get_record` and `history` by those who may read it. |
| `routine_notify` | `message` | During the owner’s routine run, request a completion notice with a message of at most 500 characters. Available only inside that conversation, never through MCP. |
| `list_routines` | | The user's routines in the conversation's workspace ([api.md](api.md#routines)): `id`, `title`, `calendar`, any `once_on`, `end_date` or `ended`, `notify`, `paused` and `next_run_at`; never the prompt. Read-only. |
| `propose_routine` | `title`, `prompt`, `calendar` (`days`?, `at` or `every_minutes`, `time_zone`?), `once_on`?, `end_date`?, `notify`, `runs_on`? | Proposes a routine, such as "every weekday at 8:00, give me a summary of my overdue cards": it is stored **paused** and does nothing until the user turns it on with the button of the card the chat shows. `time_zone` is the user's own when left out. `runs_on` is `claude` or `codex` for one of the user's own coding agents, whose account only the user chooses, or `automatic` for a model provider the server picks when each run starts. Left out, the routine runs on the conversation's own model or coding agent, and with none (an access token has no conversation) it is `automatic`. A choice that can't be used is `409 routine_coding_unavailable` or `routine_chat_model` (`503` when the chat's model can't be read): nothing is saved and no other model takes its place. Returns `{routine, needs_confirmation: true}`, with `confirm_in` where the chat shows no card. At most 20 routines a person has (`409 routine_limit`). Refused in a chat in which mail or calendar tools gave a result ([agent-safety.md](agent-safety.md#what-is-and-isnt-carried-over)). |
| `update_routine` | `routine_id`, `title`?, `prompt`?, `calendar`?, `once_on`?, `end_date`?, `notify`? | Changes one of the user's routines and **pauses it again**, in the same write, so the user confirms the new version; nothing to change is `400`, and the model can't be changed. Returns `{routine, needs_confirmation: true}`, where `routine` is its `id`, `title`, `paused` and `version`, and only the fields this call set (never the stored prompt of a call that didn't set it: the reply is part of the conversation, which may be shared). Refused in a chat in which mail or calendar tools gave a result ([agent-safety.md](agent-safety.md#what-is-and-isnt-carried-over)). |
| `pause_routine` | `routine_id` | Pauses one of the user's routines, and repeating it changes nothing, its version included. A pause alone always works, also when the routine's saved model can't be used any more; any other change to such a routine is refused (`routine_model_unknown`, `routine_model_cli`) until the person fixes the model. Returns `{routine}` with `id`, `title`, `paused` and `version`. |

### The app itself

Seven tools are about taskto.ai itself, so that an agent can explain the app, take the person to a
screen and change a setting they ask for ([mcp.md](mcp.md#the-app-itself)).

| Tool | Arguments | Does |
|---|---|---|
| `app_guide` | `topic`?, `query`? | The guide to the app, embedded in the server (`internal/appguide/topics/`, English, which the model answers from in the person's language). With no argument the topics (`id`, `title`, `summary`); `query` keeps the topics that have every word; `topic` returns one, with its `body`, the `screens` it is about and the `tools` that do its work. |
| `list_app_screens` | `area`? (`main`, `settings`, `admin`, `server`) | The screens this person has, each with `id`, `area`, `title`, `group` and `path`, and the `commands` of `run_app_command`. A member has no `admin` screen, only the server's operator the `server` ones, and a screen that needs paired computers or the org admin role is listed only then. The list is the web app's own (`internal/appguide/screens.json`, which a test compares with `web/src/settings/areas.ts` and the English words). |
| `open_in_app` | exactly one of `screen`, `document` (`space_id`, `path`), `board` (`space_id`, `board_id`, `card_id`?), `app` (`space_id`, `app_id`), `conversation_id` | Sends it to the person's visible windows of the web app, each of which opens it as a new tab of its desk; a window whose desk has no room for another tab, or has no tabs as on a phone, shows the person a button that opens it and replaces nothing until they press it. The target is read first with the person's access, as the reading tools do (a space they can't read, a private path, another person's conversation: not found). Returns `path`, `url` when the server has a public address, and `windows`, how many windows the event was queued for, counted as it is sent: it says nothing of whether a tab opened, and with 0 nothing was sent. |
| `run_app_command` | `command` (`new_conversation`, `build_app`, `browse_templates`, `theme_light`, `theme_dark`, `theme_system`) | Sends that action of the command palette to those windows, which run it. Returns `windows`, the windows it was sent to and not the commands that finished, so a caller doesn't repeat `new_conversation` to make sure. |
| `show_settings` | | `mine` (`locale`, `time_zone`), `chat_defaults` (the person's [chat preferences](api.md#chat-preferences) in this workspace as the route's `GET` answers them: what they saved, the default permission included, and `effective` with its `notes`), `workspace` (`name`, `locale`, `public_links`, `upload_secret_scan`) and `may_change_workspace`. |
| `update_my_settings` | `locale`?, `time_zone`?, `chat_defaults`? (`agent_id`?, `model`? with `provider` and `model_id`, `effort`?, `agent_activity`?) | Changes the person's own language or time zone, with the checks of `PATCH /api/me`, and their chat defaults in this workspace, with those of [`PUT …/chat-preferences`](api.md#chat-preferences). Only the fields given change, `null` clears one of `chat_defaults`, and one transaction makes the whole call's change or none of it. The reply has `mine` and, when they changed, `chat_defaults` as saved; `show_settings` says what is in effect. **The default permission is read-only here**: a call that names `cli_permissions`, whatever its value, is `403` and changes nothing, its other fields included. The person's visible windows are then told to read their settings again (the `settings` event), so the change shows there without a reload. |
| `update_workspace_settings` | `name`? with `current_name`, `locale`?, `public_links`?, `upload_secret_scan`? | For a workspace admin only (`403 admin_only`, the role read again in the change's transaction). One transaction makes every change asked for, with the checks and the audit events of `PATCH /api/workspaces/{workspace}` and of the upload scan's `PUT` (`workspace_updated`, `upload_scan_changed`, as the admin's), and reads the reply in it, so either all of it happened and is in the reply or none of it did. A `name` needs `current_name`, the name `show_settings` gave: when the workspace has another name by then the call is `409 workspace_name_changed` with `current` and changes nothing, as the route does. The admin's visible windows get the `settings` event. |

`open_in_app`, `run_app_command`, `update_my_settings` and `update_workspace_settings` change
what the person sees or how the workspace behaves, so they run only where
the person is there to have asked: in a conversation its owner started (never a routine's run, an
app's turn, a delegated conversation or a connected assistant's: `403 app_control_unattended`),
or with an access token whose owner turned on **Open screens and change settings via MCP**
(`403 token_app_control_off` otherwise, and the four aren't listed). They are not offered on a
paired computer's turn (`no_computer` in `tools.json`). No tool changes the agent policy, members,
spaces, provider accounts or a server setting, and a test fails if one names the server settings.

Only Markdown documents (`.md`) are written; `read_doc` also reads plain-text files and images. Other files
are uploads, which only `list_docs` shows (a `.docx`, `.xlsx` or `.pptx` is also read by `read_doc`), with `versioned: false` for the unversioned ones (large files, audio
and video, archives and other heavy binaries: [api.md](api.md#unversioned-files)). The four document tools
check the space as `write_doc` does (the user's access, the conversation's workspace, a read-only or archived space is
`403`), and change the knowledge base only through `internal/knowledge`. Unknown arguments are refused, by the sidecar's schemas and again by
the server.

### A workspace's denied spaces

A tool that takes one space (`space_id`, or an app or card of that space) is refused with `403 agent_space_denied` when the
workspace's agent policy denies that shared space, after the person's own access to it has been checked: a space they can't
read is still `404`. The refusal runs and writes nothing and names no space ([agent-policy.md](agent-policy.md#what-is-enforced)).
`list_spaces` and the searches across every space (`search_docs`, `search_cards`, `search_records`
without a `space_id`) leave a denied space out and say nothing of it.
`list_skills` and `read_skill` leave out the skills of a denied space instead of refusing.

### Building a public form

When a person asks for "a public form" (a contact form, a quote request, a sign-up), the agent saves an app
whose screen fits what a form may be ([publishing.md](publishing.md#forms); `apps.PublicForm` is the one place the rules are):

- one screen that doesn't show a record (`record` left off), made only of layout (`Row`, `Column`, `Card`,
  `Tabs`, `Modal`, `Divider`), `Text`, `Markdown`, `Icon`, inputs and one button; an input
  (`TextField`, `MarkdownInput`, `CheckBox`, `ChoicePicker`, `Slider`, `DateTimeInput`) binds to a field
  of the collection with a plain type (text, number, date, choice, yes/no; never a photo, signature,
  location or barcode) through the draft state, `{"path": "/draft/<field>"}`, and nothing reads records: no
  list, query, summary or other data binding;
- every field of the collection that is required, or required under a rule, has an input, since a form
  that can't set it could never be accepted;
- exactly one `Button`, whose event runs an action of kind `insert` that is declared in the app, has no
  effects (nothing runs as any user) and no `then` to another screen.

It says what the form leaves out and that a person publishes the link from the app's publish panel,
choosing who may open it: the agent has no tool to publish, unpublish or change a link, and the
visitors' answers are records that `list_app_rows` and `query_app_rows` read as for any record. The person who publishes it is
told in their inbox about new submissions, at most once an hour for each link; the daily limit of
submissions is an admin's setting ([publishing.md](publishing.md#forms)), not something an app can set.

### Routine tools

For a [one-time routine](api.md#one-time-routines-and-end-dates), give `once_on` as a local
date alongside a calendar with `at` and an optional `time_zone`. For a repeating routine,
`end_date` includes the whole last day. Both use `YYYY-MM-DD`. An update keeps omitted dates.
Pass an empty string to remove a date, including when switching between these modes.

The routine management tools are the agent's side of [routines](api.md#routines) and have no other
surface: through MCP (access tokens, and CLI turns) they work the same way and for the same person, and
a routine of another person, or of another workspace than the conversation's or token's, is `404
routine_not_found`, as are the routes' answers. The agent can make a routine and take one off the
schedule, never turn one on or delete one: the schemas have no `paused`, no account and no such tool, so
a person's confirmation is the only way a routine the agent wrote starts to run. The chat shows each
`propose_routine` and `update_routine` result as a card (title, when, the provider and model, how it notifies, the
prompt behind a disclosure, all read by the card itself from the owner's own route) with **Turn on**, which sends `PATCH {paused: false, if_version}`
with the version shown; a routine changed since is refused (`routine_changed`) and the card shows the
new version instead. A routine on a coding agent shows **Review and accept** in its place, which opens the
routine's own screen: its owner reads the instructions, the schedule and what a run may use, chooses the
account and accepts. **Only the built-in agent's own calls get the card.** The chat keeps the apps, changes and files of a
Claude Code or Codex turn, not its routines, and an assistant connected through MCP has no such chat: there the reply has
`confirm_in`, which tells the agent to send the person to **Conversations → Routines**, where the routine waits for them.
The refusal of a `runs_on` ends with a mark such as
`[routine_coding_unavailable:codex:not_connected]`, from which the chat
tells the owner why in their language. In a coding agent's turn, or through MCP, the agent says it from the refusal's text.

### The browser tools

These drive the conversation owner's own browser ([agent-browser.md](agent-browser.md)).

- **When they are offered.** The sidecar offers them only while the server runs with
  `-browser` (`TASKTO_AGENT_BROWSER=true` in its environment). They are `conversation_only` in
  `tools.json`, so the access tokens' MCP endpoint doesn't list or run them: the hand-over to
  the user happens in a conversation. The endpoint for CLI turns, which is in a conversation,
  offers them while `-browser` is on ([cli-tools.md](cli-tools.md)).
- **Which browser.** Each takes `browser`: `personal` (the default) or `testing`. The
  exception is `browser_help`, which is always the personal browser.

| Tool | Arguments | Does |
|---|---|---|
| `browser_tabs` | `browser`? | The open tabs: `id`, `title`, `url`, `agent` (whether the agent opened it). Doesn't start the browser. |
| `browser_open` | `url`, `browser`? | Opens an http(s) URL or `about:blank` in a new tab, starting the browser if needed. |
| `browser_navigate` | `tab`, `url`, `browser`? | Loads a URL in a tab. |
| `browser_snapshot` | `tab`, `browser`? | The page as text, with a ref (`e12`) for each link, button and field. Password values are never shown, and frames are named, not read. In the personal browser, a page with a password field comes with a `note` telling the model to call `browser_help` rather than ask for the password in the chat or submit the form. |
| `browser_click` | `tab`, `ref`, `browser`? | A real mouse click on the element. |
| `browser_type` | `tab`, `ref`, `text`, `submit`?, `browser`? | Replaces the field's text; `submit` presses Enter. |
| `browser_press` | `tab`, `key`, `browser`? | One of Enter, Tab, Escape, Backspace, Delete, Space, the arrows, PageUp, PageDown, Home, End. |
| `browser_close` | `tab`, `browser`? | Closes a tab the agent opened; the user's own are refused. |
| `browser_help` | `tab`, `reason` (`login`, `captcha`, `two_factor`, `other`), `message` | Brings the tab to the front, and answers `waiting_for_user`, telling the model to end its turn. |

The hand-over works like this:

1. The web app shows a card for a `browser_help` call, with the message and the live view,
   and the buttons Take over, Done and Not now.
2. Done or Not now sends a message to the conversation.
3. The agent goes on from that message, taking a new snapshot first.

While the person has taken over, the tools that act on their browser are held, in every chat of theirs
([agent-browser.md](agent-browser.md#who-has-the-browser)).

A tool call is bounded at 60 s, so the tool doesn't wait for the user itself.

### Private paths

A file or folder marked **private** ([api.md](api.md#private-paths)) is hidden from every agent: the tools
below answer it as not found, the same words as for a path that isn't there, so the agent can't tell it
exists. A mark on a folder hides everything under it, and the check is `internal/agentprivate`, read from
the database on each call, never remembered by the sidecar. `read_doc` (images and Office files too),
`write_doc`, `move_doc` (its `from` and its `to`), `delete_doc` and `restore_doc` answer `404 not found`;
`doc_history` of such a path answers an empty history, as for a path with none; `list_docs` leaves the
entries out (pages are filled while the listing is walked, so a page is full and its `next` is only ever a
listed file, and a `folder` that is private is `404`); `search_docs` finds none of them, by text or by
meaning, and its pending count leaves them out too.

A private path answers exactly as a missing one for every argument: the commit given as `at`, `before` or
`commit` is resolved first, so a bad one is the same `not found: commit …` for both, and a `base_version` is
checked the same way (`write_doc` with a `base_version` on a private path is the conflict a deleted file
gives). Two calls can't be made to look alike, since a missing path would succeed: a `write_doc` with no
`base_version`, and a `move_doc` whose `to` is private, answer `404 not found` and change nothing.

`doc_history` leaves out every commit that changed a private path (diffed against its parent), with or
without a `path`, so the default messages that name a file (`Move a to b`, `Delete x`, `Create x`) never
show one, and a page of it is full and its `next` is a commit that is shown. A message a person typed
themselves can still name a file, but only in a commit that touched none. When a file is moved into a private
folder, its old name is marked private too (the move commit is left out of the history, the old name reads as
missing at every commit, and `restore_doc` of it is `404`), so its old versions can't be reached. A file the
person attaches to a chat message is handed over by them and is read as an
attachment whether or not it is private. The same holds over MCP: it is the same tools.

### Background jobs on a computer

Five tools run a command on the person's own paired computer that outlives the turn
([paired-computers-user-mode.md](paired-computers-user-mode.md#background-jobs-on-the-server)).
They are offered where the computer's tools are, and refuse everywhere else (the server's own
turns, access tokens, a call with no conversation): a job belongs to one conversation and its
owner, and `list_jobs`, `read_job`, `stop_job` and `wait_for_job` only see that conversation's.

| Tool | Arguments | Does |
|---|---|---|
| `start_job` | `command`, `hours`? (1 to 72, 12 by default), `wait`? | Starts the command detached on the computer, in the conversation's working folder. Needs the owner's allowance of the exact command, like any change on a computer: keep it under 200 characters (a longer one can't be shown in full, so no question is made), and put anything longer in a script on the computer. With `wait`, the conversation is continued with the exit code and the end of the output when the job ends. Refused with `node_job_limit` past four unfinished jobs on the computer or eight for the person, and with `node_job_unavailable` when the computer is not connected or the conversation no longer runs on it. |
| `list_jobs` | none | The conversation's jobs, newest first: `id`, `state`, `exit`, `command` (the first 400 bytes), `deadline_at`, and no `tail`, as many as fit 48 KiB: `read_job` gives a job's full command and tail. Read only. |
| `read_job` | `job` | One job as the computer last reported it, refreshed when the computer is connected. Read only. |
| `stop_job` | `job` | Asks for the job and everything it started to end. Needs the owner's allowance. |
| `wait_for_job` | `job` | Continues the conversation when a running job ends. Needs the owner's allowance. A job that already ended is refused (`400`): read it instead. |

The calls are checked twice: the computer's tools endpoint makes the owner's question for a
write, and the tool itself refuses a write that has no `Last` check (an allowance that was
claimed, or a conversation that allows everything), so a start never runs without one. An
allowance is kept in the job (`node_jobs.approval`, unique), so one allowance starts at most
one job even if the call is retried.

## Bounds

### Reading Office files

`read_doc` on a `.docx`, `.xlsx`, `.pptx` or `.pdf` file (any case of the extension, in a private or shared space, at a commit with `at`, and also an unversioned one) returns plain text that `internal/doctext` extracts, in Go, from the file's XML (a PDF from its content streams); nothing is run, no macro, link, external reference or embedded object is followed, and images and charts are skipped:

- a Word document is its paragraphs in order, a table as one line per row with tab-separated cells (a nested table's text stays in its cell); deleted tracked changes (text, and rows marked as deleted), the source of a tracked move, headers, footers, footnotes, endnotes and comments are not included;
- a workbook is each sheet under `## Sheet: <name>`, as tab-separated rows of the cells' stored values (shared and inline strings, `TRUE` and `FALSE`, numbers as written in the file: a date is its serial number, a formula its last stored result); empty rows are left out;
- a presentation is each slide, in the deck's order, under `## Slide <n>`, its text and tables; speaker notes are not included;
- a PDF is its text page by page under `## Page <n>`, in the order the file draws it (no layout analysis: the columns of a page and the cells of a table may follow one another), a line break where the text moves down and a space where it moves along or is kerned apart; the characters come from each font's own text mapping (`ToUnicode`, then its encoding and glyph names), so a font with neither gives missing or wrong characters; text that is a picture (a scan) is not read, and a PDF with no text says so; an encrypted (password protected) PDF is `400`.

The text is at most 1 MiB (the line that says where it stopped is added after that, a few hundred bytes at most). In the reply `size` is the length of that text (the bound for `offset`) and `file_size` the file's own. `offset` and `next_offset` count bytes of that text, which is read again on each call (it is deterministic), so a piece's reply stays at 32 KiB like any other file's. When the text stops short, its last line says why and where (`[Truncated: the output limit of 1048576 bytes. Reached sheet "Data" row 8200.]`) and the reply has `truncated: true` and `reached` (a paragraph, a sheet and row, or a slide).

A PDF is read from memory, so one over 64 MiB is `400`, at most 2000 pages are read, each stream is decompressed through the same counters (its raw bytes count too, and a PDF has twice the total), a damaged or missing cross-reference table is rebuilt by scanning the file for objects (at most 262,144, with a bounded scan), the page tree is walked once per object (a cycle or a false page count costs nothing), and the PDF lexer refuses values nested over 32 deep. A hostile or huge file is cut or refused, never trusted for its declared sizes: the file's size is at most the knowledge base's file limit (at most 256 MiB), the zip may hold at most 4096 entries and a list of them of at most 2 MiB that ends where the zip says (more, or Zip64, is `400`, decided before any of the list is parsed), every part is read through a counter of what it really decompresses (32 MiB for one part, 64 MiB for all, a part that goes over ends the text as truncated), XML nested more than 256 deep is `400`, one text piece over 32 KiB is cut and says so, a sheet is read up to its row 10,000 and column 256 by their numbers in the file (the rest is named in a note), and 200,000 shared strings (16 MiB of them), a list of a part's relationships keeps its first 8,192, a slide or sheet the file lists but doesn't have is named in a note, and the whole read has 20 seconds (a slower one is `400`) and stops with the request. A file that isn't a zip, an encrypted one and one without its main part are `400` with a reason. Older `.doc`, `.xls` and `.ppt` files are not read and stay refused.

Every result is at most 64 KiB of JSON (`agenttools.MaxResult`), written without HTML escaping
(`&`, `<` and `>` are one byte, not six), and the sidecar reads at most 128 KiB of a reply:

- `list_skills` stops before its encoded list passes the limit, in the same order, and `omitted`
  counts the skills it left out;
- `read_doc` returns 32 KiB pieces, cut at a character boundary (an image is the exception, below);
- `list_cards` cuts each card's body to 500 bytes, `show_card` the body to 16 KiB and each
  comment to 2 KiB (a cut text ends in ` […cut]`); a list that still doesn't fit is
  shortened with `"truncated": true` and a `next` card id, which `after` continues from;
  a page always has a card: one that alone doesn't fit loses its last docs, then the end
  of its body, and says so (`docs_truncated`, `body_truncated`); a thread to its newest comments with
  `older_comments_omitted`; a page of `list_docs` to fewer paths, its `next` where it
  stopped;
- `search_docs`, `search_cards`, `search_records` and `search_conversations` return at most 20 results, each passage at most 1000 bytes; `search_records` and `search_conversations` leave out the last hits of a page that would not fit a reply once JSON-encoded, and their `next_offset` is then the first one left out;
- an app's definition is at most 48 KiB, so `show_app` returns one whole; `list_apps`
  and `list_app_rows` shorten a list that doesn't fit, with `"truncated": true`, and
  `query_app_rows` a page, whose `next_cursor` then continues after the last row sent;
- anything still larger is refused (`413`), so no reply is ever over the bound.

## Conversations on cards

A card links conversations by the conversation API's `id` (`"7"`), never the agent
runtime's. Since conversations are private, a link is checked when it is added: it must
be a conversation of the user adding it, or of the user the agent works for, in the
board's workspace (`internal/boards`, `conversations.Owns`). Whoever may edit the card may
keep or remove it. Following a link is the conversation API, which opens a conversation
only for its owner. Migration 0008 enforces the ID's form and corrects 0005's comment,
which said otherwise.

## Tests

`internal/agenttools/agenttools_test.go` checks capabilities (another conversation's MAC,
another key, none), that a conversation reaches nothing of another user's spaces or of its
owner's other workspace, that access is checked on every call (a viewer, an archived space,
a removed member, an archived conversation, the owner leaving the workspace), that writes
are the owner's made by the agent, and the bounds; `apps_test.go` does the same for the
app tools. `internal/agentrt/tools_it_test.go` runs the real sidecar against a stand-in
for the server's socket (what it sends, the capability kept across a restart), and `cmd/taskto/agenttools_it_test.go` the whole server
with the sidecar and its scripted model (`make agent-it`).
`internal/agenttools/definitions_test.go` checks every tool is defined once and the
sidecar's copy is current, `internal/mcpserver`'s tests the endpoint's tool lists and hints and
its refusals, and `internal/server/tokens_test.go` the tools over MCP with access tokens, through
the whole server.

An app action may declare `run_agent` with a `prompt` template of up to 4000 characters using `{{field}}` holes and a `result_field` naming a string field with `max_length` at least 200. Keep that result field out of screen inputs. The person who acts must consent to the model used, and the agent has no tools for the turn.

The read-only file tools use the caller's own connection and current space access. `list_file_sources` lists connected sources, `search_files` searches one source (with an optional `page` from the previous result), and each search item includes a `ref` that can be passed to `read_file`. Text files up to 200 KiB are returned in pieces; pass `next_offset` as `offset` to read the next piece. PDF files and presentations need a text export before the agent can read them.

### Mail and calendar tools

Three read-only tools read the Google account a person connected
([integrations.md](integrations.md#gmail-and-google-calendar)), only in a private chat whose owner turned them on.
[agent-safety.md](agent-safety.md#mail-and-calendar) has the rules, among them that any result, an empty one too, keeps
the chat private for good, and that every later tool that does more than read asks the owner. Only the built-in agent has them: they are `no_mcp`, `no_token` and `no_computer`, with no `grant`.

| Tool | Arguments | Result |
|---|---|---|
| `search_mail` | `query` (Gmail's own search words, at most 500 characters), `integration`?, `page`? | Ten messages, newest first, each with its `ref`, `received_at`, `unread` and, under `untrusted`, `from`, `to`, `subject` and `snippet`; `next` is the `page` of the next ten. |
| `read_mail` | `ref`, `offset`? | One message: under `untrusted` its `from`, `to`, `cc`, `subject`, plain `text` (8 KiB at a time, `next_offset` while there is more, at most 200 KiB, `incomplete` when some was left out or couldn't be decoded) and up to 50 `attachments` by `name` (empty when it has none), `type` and `size`, which can't be opened. |
| `list_calendar_events` | `from`, `to` (days, the last one included, or local times; at most 62 days), `time_zone`?, `integration`? | The primary calendar's events in time order: `start` and `end`, or `first_day` and `last_day` with `all_day`, `weekday`, `busy`, `my_response`, and under `untrusted` the `title`, `description`, `place`, `organizer` and up to 20 `guests`. `truncated` says there were more. |

Times are in `time_zone`, else the person's saved zone, else the calendar's own, with the offset of that day, so daylight
saving is counted. A local time that a clock change repeats covers both occurrences, and one that it skips is widened to the
clock change, so `from` and `to` in the result, which carry their offsets, never cover less than was asked. A repeating event comes as its single occurrences: a cancelled one is left out, and a moved one says where
it was in `moved_from`. An event marked private or confidential comes with its time and `private: true`, and none of its text.
With more than one account connected, a call without `integration` is refused with their numbers.

## Shared computer folders

Four tools reach the folders a person shared from their own paired computer ([paired-computers.md](paired-computers.md#shared-folders)),
for the conversation's owner only and only through a folder's `id`, which the computer made (never a path):

| Tool | Arguments | Result |
|---|---|---|
| `list_computer_folders` | | The shared folders of the owner's confirmed computers that serve the conversation's workspace: `computer`, `computer_name`, `folder`, `label`, `write` and whether the computer is `online`. |
| `list_computer_files` | `computer`, `folder`, `path`? | The entries of a folder or a directory in it (`name`, `kind` `file`, `dir` or `link`, `size`); a link is shown and never followed. |
| `read_computer_file` | `computer`, `folder`, `path`, `offset`? | A text file, 32 KiB at a time from `offset` (bytes), cut at a character boundary, with `next_offset` while there is more and its `size`; a file with a NUL byte or invalid UTF-8 is `400`. The bytes are fetched in chunks whose SHA-256 the server checks. |
| `write_computer_file` | `computer`, `folder`, `path`, `content` (at most 512 KiB), `overwrite`? | Writes a file into a folder shared as read-write, by the resumable, hash-checked upload, on the computer this conversation runs on only; an existing file is kept (`409`) unless `overwrite` is true. |

`write_computer_file` is the one tool that is `computer_only` in `tools.json`: it is offered, and
runs, only on a turn that runs on a person's own computer (`/node/mcp`), where the server makes
the owner's question and refuses the call until it is allowed, one time, for that exact call
(or the owner turned the questions off for that conversation, `allow_all`; see
[cli-tools.md](cli-tools.md#permissions)). The built-in agent, the access tokens' `/mcp` and the
container CLI turns don't list it, and the server refuses it for any caller that isn't such a
turn (`Refusal` 403), because none of them has a question the server enforces: the others read the
same folders, with the three read tools, in any conversation. A write goes only to the computer the turn runs on (`Caller.Computer`, set from the turn's tools token at `/node/mcp`): a turn on one computer can read another computer's shared folder but a write to it is `403`, because the question the owner answers is shown on the computer that runs the turn (`TestAWriteGoesOnlyToTheComputerTheConversationRunsOn`). Whatever the turn, the server checks
before every request to the computer that the folder is still shared, that it is still the same
share, that the person's computer still serves the workspace and, for a write, that the folder is
read-write.

## Images from tools

`read_doc` is the one tool whose result may be an image. The server's result is then the image and
its details (`agenttools.Service.CallContent` returns an `agenttools.Content`; `Call` still returns only
the JSON, which for an image is the details):

- **The built-in agent** gets the tools route's reply with the content type
  `application/vnd.taskto.image+json`, `{"meta": {…}, "image": {"mime": "image/png", "data": "<base64>"}}`,
  which the sidecar turns into a text part (the details) and an image part of the tool's result. It
  reads up to 8 MiB of such a reply, where a text reply is still at most 128 KiB. A model that doesn't
  take images gets pi-ai's placeholder text in place of the image.
- **MCP** (`/mcp` with an access token, `/cli-mcp` for CLI turns, a paired computer's tools) gets a
  text content (the details) and an MCP `image` content (`data`, `mimeType`).
- Only PNG, JPEG, GIF and WebP, at most 5 MiB (`knowledge.MaxImageBytes`), read through
  `knowledge.Store.ReadImage` after the same space check as every document tool. The size is taken from
  the file's entry before its bytes are read, whether it is versioned or kept in storage.
