# Agent policy: the class of every tool

Every tool an agent can call has one **class**. A class says what kind of thing a call can do,
so that a workspace's agent policy can allow or deny a whole kind of tool at once instead of
tool by tool. This note lists the classes, says where each tool's class is kept, gives the
tables, and then describes [the policy](#the-workspace-policy) and its one check, `Admit`.
The tool classes, the `allow_all` limit, the model rules (allowed models, personal provider
accounts and personal CLI logins) and the denied spaces are enforced ([below](#what-is-enforced) and
[here](#where-the-model-rules-are-enforced)).
[agent-safety.md](agent-safety.md) says what else limits agents.

## The classes

| Class | What a call can do | Examples |
|---|---|---|
| `read` | Reads the caller's own taskto data (documents, cards, apps, records, conversations) and changes nothing, and sends nothing outside the server. | `read_doc`, `list_cards`, `query_app_rows` |
| `write` | Creates or changes taskto data, or starts, steers or stops work inside taskto, in a way a person or another tool call can undo: history, restore, archive, a draft, a paused routine. | `write_doc`, `create_app`, `move_card` |
| `destructive` | Deletes data. A deleted document's or record's history may stay, but the call removes it from what people see. | `delete_doc`, `delete_record`, `delete_routine` |
| `external` | Can send data outside this server, start billable model work, or queue a delivery to someone (an email, a push, an integration's effect), now or later: a connected cloud-file account, a semantic search that posts the query to an embeddings provider, a workspace connector, a coding agent CLI, a conversation or routine run that sends a prompt to a model provider, a card that tells another member, an app action or schedule whose effects reach a payment provider or send a message. | `search_files`, `search_docs`, `comment_card`, `run_app_action`, `team_<id>_<label>`, `cli_turn` |
| `browser` | Drives the agent browser, whatever the call does on the page. | `browser_open`, `browser_click`, `browser_snapshot` |
| `computer` | Acts on a person's own paired computer: its shared folders and background jobs, whatever the call does there. | `read_computer_file`, `write_computer_file`, `start_job` |

## How a tool gets its class

A tool's class is the most sensitive thing it can cause, counting what it queues for later,
and it is chosen for the tool, never for one call. In order:

1. A tool of the browser or of a computer is `browser` or `computer`, even when it only reads:
   where it runs is what an admin decides on, and the owner's approval of such a call is
   already separate ([paired-computers.md](paired-computers.md)).
2. Otherwise a tool that can send data outside the server, start billable model work or queue
   a delivery to someone is `external`, even when it is read-only (`search_docs` is `read_only`
   and `external`: with semantic search on it posts the query to the embeddings provider). It
   is `external` unless step 1 applies, and `external` outranks `destructive`, `write` and
   `read`.
3. A tool that deletes is `destructive`, a tool that changes anything is `write`, and the rest
   are `read`.

Rules that follow:

- A tool with `read_only: true` is never `write` or `destructive`, and a tool that is not
  read-only is never `read`. The two flags are checked against each other.
- `run_app_action` is `external` although most actions only change a row, since an effect may
  reach a payment provider or send a message; `publish_app` is `external` because a published
  schedule can queue an integration's effect.
- A notice to a member (`comment_card`, a card's assignee in `create_card` and `update_card`,
  `routine_notify`) is queued as a Web Push to each of that person's subscriptions and, when
  they chose instant email for its kind and confirmed the address, an email. That is delivery
  to someone, so these tools are `external`. A notice is not an exception because the
  recipient can switch it off: the tool still queues it.
- Starting a conversation, sending it a prompt, answering a question of its model and running or
  activating a routine are `external`, because the turn goes to a model provider and costs
  money. A tool that only polls (the sidecar's `wait_conversations`) or only reads a person's
  own conversations is `read`; one that stops, renames or concludes a conversation is `write`.
- Deliberate exceptions, kept `write` because nothing is queued until a person acts:
  `propose_routine` and `update_routine` leave the routine paused, and the owner turns it on
  (the owner's own choice of notify mode is stored, not sent); `request_secret`, `propose_memory`
  and `ask_question` only put a question into the conversation, and queue no notice.
- `list_file_sources` is `read`: it lists the connections the caller saved, from local
  metadata. `search_files` and `read_file` call the person's cloud-file account and are
  `external`, and so are `search_mail`, `read_mail` and `list_calendar_events`, which call their
  Google account.

## Where the class is kept

- A tool of [`internal/agenttools/tools.json`](../internal/agenttools/tools.json), the
  knowledge-base, board, app, record, routine, browser, file and computer tools, has a `class`
  next to its `read_only`. The sidecar's copy, `agent/src/taskto-tools.json`, carries it too
  (`go generate ./internal/agenttools`), and the sidecar defines each of its tools through
  `classedTool` (`agent/src/tool-class.ts`), which records the class and which a test
  requires of every tool the production registry installs.
- `list_conversations` and `read_conversation` are offered by the MCP endpoint to any access
  token that may read conversations (an assistant's, too), apart from `tools.json`
  (`agenttools.ConversationReadClasses`).
- The sidecar's `cli_turn` (`agent/src/cli.ts`) is in `agenttools.SidecarToolClasses`.
- A workspace connector, `team_<id>_<label>` ([cli-tools.md](cli-tools.md#workspace-connectors)),
  is created per workspace and is always `external`.
- An assistant's token is offered its own registrations of some names
  (`internal/mcpserver/conversations.go`), which can do more than the sidecar's tool of the
  same name; they are in `agenttools.AssistantToolClasses`. A name alone is not enough, so
  `agenttools.ClassOf(surface, name)` takes the surface, `SurfaceAgent` or `SurfaceAssistant`,
  and answers for the registration that surface is offered.
- Every MCP tool is registered through `addClassed`, which puts its class in the tool's
  `_meta` as `taskto.ai/class`, connectors included, and a test lists every page of every
  server and compares each advertised class with the lookup.

A test fails when a tool of `tools.json`, of an MCP server or of the sidecar has no class or an
unknown one, when the two flags disagree, and when these tables are not the tables of the code.

## The tools

What the sidecar, a CLI turn, an access token and a paired computer are offered. Which of them
gets a tool depends on the flags in `tools.json` (browser tools only with the agent browser on,
`write_computer_file` only on a paired computer, `no_token` tools not for an access token),
not on its class.

| Tool | Class | Defined in |
|---|---|---|
| `app_catalog` | read | `tools.json` |
| `app_guide` | read | `tools.json` |
| `list_app_screens` | read | `tools.json` |
| `show_settings` | read | `tools.json` |
| `doc_history` | read | `tools.json` |
| `get_record` | read | `tools.json` |
| `list_app_actions` | read | `tools.json` |
| `list_app_effects` | read | `tools.json` |
| `list_app_releases` | read | `tools.json` |
| `list_app_rows` | read | `tools.json` |
| `list_app_templates` | read | `tools.json` |
| `list_apps` | read | `tools.json` |
| `list_boards` | read | `tools.json` |
| `list_cards` | read | `tools.json` |
| `list_conversations` | read | conversation-read tokens |
| `list_docs` | read | `tools.json` |
| `list_file_sources` | read | `tools.json` |
| `list_gallery_apps` | read | `tools.json` |
| `list_integrations` | read | `tools.json` |
| `list_members` | read | `tools.json` |
| `list_record_collections` | read | `tools.json` |
| `list_records` | read | `tools.json` |
| `list_routines` | read | `tools.json` |
| `list_skills` | read | `tools.json` |
| `list_spaces` | read | `tools.json` |
| `query_app_rows` | read | `tools.json` |
| `read_child_conversation` | read | `tools.json` |
| `read_conversation` | read | conversation-read tokens |
| `read_doc` | read | `tools.json` |
| `read_skill` | read | `tools.json` |
| `search_cards` | read | `tools.json` |
| `search_conversations` | read | `tools.json` |
| `search_records` | read | `tools.json` |
| `show_app` | read | `tools.json` |
| `show_app_roles` | read | `tools.json` |
| `show_card` | read | `tools.json` |
| `wait_conversations` | read | `tools.json` |
| `adopt_conversation` | write | `tools.json` |
| `archive_card` | write | `tools.json` |
| `open_in_app` | write | `tools.json` |
| `run_app_command` | write | `tools.json` |
| `update_my_settings` | write | `tools.json` |
| `update_workspace_settings` | write | `tools.json` |
| `ask_question` | write | `tools.json` |
| `conclude_conversation` | write | `tools.json` |
| `create_app` | write | `tools.json` |
| `create_board` | write | `tools.json` |
| `create_record` | write | `tools.json` |
| `declare_record_collection` | write | `tools.json` |
| `duplicate_app` | write | `tools.json` |
| `install_app_template` | write | `tools.json` |
| `install_gallery_app` | write | `tools.json` |
| `move_card` | write | `tools.json` |
| `move_doc` | write | `tools.json` |
| `pause_routine` | write | `tools.json` |
| `propose_memory` | write | `tools.json` |
| `propose_routine` | write | `tools.json` |
| `rename_conversation` | write | `tools.json` |
| `remind_me` | write | `tools.json` |
| `request_secret` | write | `tools.json` |
| `restore_card` | write | `tools.json` |
| `restore_doc` | write | `tools.json` |
| `set_blocked` | write | `tools.json` |
| `stop_conversation` | write | `tools.json` |
| `update_app` | write | `tools.json` |
| `update_board` | write | `tools.json` |
| `update_record` | write | `tools.json` |
| `update_routine` | write | `tools.json` |
| `write_doc` | write | `tools.json` |
| `delete_doc` | destructive | `tools.json` |
| `delete_record` | destructive | `tools.json` |
| `answer_question` | external | `tools.json` |
| `cli_turn` | external | sidecar |
| `comment_card` | external | `tools.json` |
| `create_card` | external | `tools.json` |
| `open_conversation` | external | `tools.json` |
| `publish_app` | external | `tools.json` |
| `list_calendar_events` | external | `tools.json` |
| `read_file` | external | `tools.json` |
| `read_mail` | external | `tools.json` |
| `routine_notify` | external | `tools.json` |
| `run_app_action` | external | `tools.json` |
| `search_docs` | external | `tools.json` |
| `search_files` | external | `tools.json` |
| `search_mail` | external | `tools.json` |
| `send_conversation` | external | `tools.json` |
| `update_card` | external | `tools.json` |
| `team_<id>_<label>` | external | workspace connectors |
| `browser_click` | browser | `tools.json` |
| `browser_close` | browser | `tools.json` |
| `browser_help` | browser | `tools.json` |
| `browser_navigate` | browser | `tools.json` |
| `browser_open` | browser | `tools.json` |
| `browser_press` | browser | `tools.json` |
| `browser_snapshot` | browser | `tools.json` |
| `browser_tabs` | browser | `tools.json` |
| `browser_type` | browser | `tools.json` |
| `list_computer_files` | computer | `tools.json` |
| `list_computer_folders` | computer | `tools.json` |
| `list_jobs` | computer | `tools.json` |
| `read_computer_file` | computer | `tools.json` |
| `read_job` | computer | `tools.json` |
| `start_job` | computer | `tools.json` |
| `stop_job` | computer | `tools.json` |
| `wait_for_job` | computer | `tools.json` |
| `write_computer_file` | computer | `tools.json` |

## Assistant tokens

The tools of `tools.json` with a `grant` (`write_docs`, `boards` or `apps`) are offered to an assistant whose
owner turned that switch on ([mcp.md](mcp.md#what-a-connection-may-change)), with the class of the table above.

An assistant's access token ([mcp.md](mcp.md)) is offered these registrations
(`internal/mcpserver/conversations.go`). For a name that `tools.json` also has, this is its
class for an assistant: the table above says what the sidecar's tool of that name is.

| Tool | Class | Why |
|---|---|---|
| `list_shared_conversations` | read | Lists the conversations others shared with the owner; only a token with shared access has it. |
| `read_question` | read | Reads the question the model of a conversation the assistant opened waits on; only a token with question access has it. |
| `read_shared_conversation` | read | Reads one of them; only a token with shared access has it. |
| `list_waiting_prompts` | read | Says which of the owner's own private conversations wait for a permission prompt, and which of the assistant's own requests and questions wait, never what they ask; only a token with the `waiting` switch has it. |
| `read_server_load` | read | Reads a short summary of the server's load; only a token of the server's operator with the `load` switch has it. |
| `wait_conversation` | read | Waits for the latest message of one conversation and starts nothing. |
| `conclude_conversation` | write | Closes a conversation the assistant opened to further changes. |
| `rename_conversation` | write | Sets the title of a conversation the assistant opened. |
| `stop_conversation` | write | Stops work in a conversation the assistant opened. |
| `delete_routine` | destructive | Asks the owner to delete a routine. |
| `activate_routine` | external | Asks the owner to turn a routine on, which then runs model turns on a schedule. |
| `answer_question` | external | Answers that question, which starts a turn; only a token with question and change access has it. |
| `list_cli_accounts` | read | The owner's own coding CLI accounts it may propose, as opaque values; only a token that may propose accounts has it. |
| `switch_cli_account` | external | Asks the owner to move a coding CLI conversation to another account; the owner decides in the inbox. |
| `conversation_request` | external | Checking a request also starts the batch conversations that are ready. |
| `open_conversation` | external | Starts a conversation and sends its prompt to a model provider, or asks the owner to allow it. A coding CLI's is always asked. |
| `open_conversations` | external | Starts up to ten, and queues dependents that start later. |
| `run_routine` | external | Asks the owner to run a routine now, which starts a model turn. |
| `send_message` | external | Sends a prompt to a conversation the assistant opened, which starts a turn. |
| `wait_conversations` | external | Besides checking, it starts the batch conversations whose prerequisites are done. The sidecar's `wait_conversations` only polls and is `read`. |

## The workspace policy

A workspace's admins can write one **agent policy** (`internal/agentpolicy`). It only
narrows: every field is a denial or an allow-list, and none adds a tool, a model, a space or an
account that a person did not already have. A workspace with no policy has no limit, which is
what every workspace has today, and a policy whose lists are empty and whose switches are off
limits nothing either.

| Field | Default | What it limits |
|---|---|---|
| `denied_classes` | none | Tool classes (`read`, `write`, `destructive`, `external`, `browser`, `computer`) no agent of the workspace may call. |
| `approval_classes` | none | Tool classes (`write`, `destructive`, `external`, `browser`, `computer`; never `read`, which changes and sends nothing: deny it with `denied_classes` instead) whose calls need the conversation owner's approval every time, on a surface that can ask, and are refused on one that can't ([approval classes](#approval-classes)). |
| `allowed_models` | empty: every model | The models agents may use. A model that is not listed is refused, and so is a use with no model name while the list is not empty. Names are opaque and follow a provider account's model ids (1 to 256 UTF-16 code units, valid UTF-8, no control characters; at most 200 names). `Admit` and the save use the same check, `providers.ValidModelID`. |
| `deny_personal_providers` | off | Models served by a provider account that a member saved for themselves. |
| `deny_personal_cli_logins` | off | A coding agent CLI that runs on a member's own login, and OpenCode's free models, which need no sign-in but are the member's own use of an outside service: the first message included, before any account exists. |
| `allow_all` | `owner_may` | `never` refuses a conversation's "allow everything" permission, which only its owner may turn on, there or as [their own default](agent-safety.md#a-personal-default) for new chats, and which `owner_may` leaves as it is. |
| `denied_spaces` | none | Shared spaces that agents may not use. Each is kept with the space's generation, so a space that later has a removed space's ID is not denied by mistake, and a save that names a space with an old generation is refused (`space_changed`) instead of denying the space that has the ID now. Private spaces can't be listed: they belong to one person. |

The policy is kept per workspace in `agent_policies` with a `version`, which starts at 1 and
goes up by one with every change. It is read and written through
[`/api/workspaces/{workspace}/agent-policy`](api.md#agent-policy) by a workspace admin's
browser session alone (an access token is refused), and a change is [audited](audit.md) as
`agent_policy_changed` in its own transaction.

### Approval classes

`approval_classes` is saved like `denied_classes`: validated against the closed list of approvable classes (a
`read` or unknown class is `400 agent_policy_invalid` with the reason `approval_class`), sorted, made unique, kept
with the policy's `version` and audited in the same transaction as `agent_policy_changed`. The audit event's
`fields` list names `approval_classes` and the event carries no value of it. The field never adds a power: it
only decides which calls an agent may make after approval, and every other check, `access.Checker` first, still
applies.

`Admit` for a `tool_call` answers one of three things: a denial (`agent_tool_denied`), allow, or allow after
approval (`Decision.NeedsApproval`). A class that is both denied and in `approval_classes` is denied: the denial is
decided first, and an approval never grants what the policy denies.

Three surfaces ask the owner (below): the built-in agent's chat, a CLI turn on the server's own worker (`/cli-mcp`) and a
paired computer's tools. Every other surface refuses a call whose class needs it (`agenttools.AdmitToolClass`, reached by
`CallContent`): `/mcp` with an access token or an assistant's, a delegated child's `write_doc`, and the conversation of a
routine or an app, a CLI turn there included. The refusal is `403 agent_approval_unavailable` with the `class` as its only parameter, never a tool's
arguments. It runs nothing and writes nothing, and no approval row exists. Tools flagged `no_approval` in
`tools.json` ([agent-tools.md](agent-tools.md#the-definitions)) and tools of the `read` class are never refused by
this rule. The `cli_turn` call, which starts a coding agent, is not asked for approval either: its own prompts
([agent-safety.md](agent-safety.md#3-permission-prompts-unless-the-user-turns-them-off)) stay as they are. Where
nobody is present to answer (a routine, a child's `write_doc`, an `/mcp` caller), the call stays refused with the
same code: nothing is parked for later. Each such refusal is counted once as `approval_unavailable` for the person and
the class in the activity view (one count per refused call, in memory until the next flush, never an audit event), whatever the
path: a routine's conversation, a delegated child's `write_doc`, an access token's `/mcp` and an assistant's.

A routine's run keeps what it met. The first refusal of a run records its class on the run (`routine_runs.refused_class`,
migration 0349, only one of the five approvable classes, never the call, its arguments or any text), and the routine's run
history shows it, translated, whether the run went on without the call or not. A run that then fails (`routine_run_failed`)
ends with `agent_approval_unavailable` as its `error_code` instead, so the run history and the `routine_failed` notice
say why: the notice's params then carry `reason` (`agent_approval_unavailable`) and `class`, and no tool argument, document text
or conversation. The breaker in `guard.go` counts that run as the failed run it is and nothing else changes: a run that
finishes after a refusal is `done`, and a run that fails another way keeps its own code. Only the run's owner, in its
workspace, with the conversation of a running run, can record the class (`routines.Service.NoteApprovalRefused`). The
conversations of app agent turns (`cmd/taskto/appturns.go`) have no tools, so nothing there asks. The ones an assistant
opens (`tools_held`) have only the tools their token's grant gives ([mcp.md](mcp.md#reading-on-a-turn)) and never ask for an approval: a
call of a class that needs one is refused with `agent_approval_unavailable`. A coding CLI in an assistant's conversation
gets no taskto tools, and its own permission prompts go to the owner.

One more thing makes a class need approval, whatever `approval_classes` says: a chat in which one of the mail and
calendar tools gave a result, an empty one too. There every tool asks the owner, or is refused where nobody can be asked,
except the tools of the class `read` and those flagged `no_approval`, which only ask the owner something ([agent-safety.md](agent-safety.md#mail-and-calendar)). The three tools that read the account
again are exempt from this rule and keep the policy's own.

#### The built-in agent's chat

`agenttools.Service.CallContent` asks the conversation's owner, after the class rule and the checks below and before the
tool, when the call comes from the sidecar's tools socket of a conversation the server positively knows to be its
owner's interactive chat: the capability checked, the caller the owner, no routine, app or child origin, not an access
token's `/mcp`, not on a computer, not an assistant (a CLI turn is asked the same way, [below](#cli-turns-and-paired-computers)).
Anything else that needs approval is refused as above ("unknown means
refuse"), and so is every call when the server has no approvals store. A child conversation a person adopted keeps its
child origin, so it stays `agent_approval_unavailable` too. The model rules are not part of a tool call's admission: they
apply when a message is sent and a turn starts ([what is enforced](#what-is-enforced)), so a model the policy denies
since the question never gets as far as a tool.

Before the question is made or found, the server runs the checks the tool itself would run later, for every space the
call names (`space_id`, `destination_space_id` and `board.space_id`): the caller can reach the space
(`access.Checker`), the policy doesn't deny it to agents, and an owner-only tool (the personal browser, a file source)
is called in a conversation that is still private. A call that fails one of them is refused with its own code
(`404`, `agent_space_denied`, `conversation_browser_private`) and writes no row, so an Allow never has to be burned on
a call that could not have run. A tool that names a board, a card or an app by id has its space resolved by the tool,
after the question.

The policy is read at every call, so a class denied since the question is `403 agent_tool_denied` and a class lifted since
runs without a row. In order: the policy admits the call; questions that ran out are retired; the one `allowed` row for
exactly this conversation, tool, canonical arguments and target generations is claimed in one statement that also checks
the conversation is still the owner's, active and unshared (a claim that finds none asks); a denied row of the last 5
minutes refuses with `403 agent_tool_approval_refused`, whose `until` parameter is the end of that hold (a Deny that
was a mistake lasts until then; the owner's answer is one decision, so it is counted as `denied` once, the first time
the hold refuses the call, however often the call is repeated); a live question is returned as it is; otherwise a new row is
made and the call is refused with `409 agent_tool_approval` and its id. The tool runs after the claim's commit, with a
`Rechecker` (`Caller.Last`, as a computer's `changeCheck`) that reads the claimed row again before the tool (the target
generations included) and after it (the row still `used`, the conversation still usable), so a conversation that ended
while the tool ran is not reported as done. A crash between the claim and the tool costs a new question, never a repeat.
The conversation's `allow_all` never skips it, and the answer is only the owner's, in `internal/toolapproval`'s `Answer`.

The run's input ids (`X-Taskto-Run-Inputs`) are not used: they are the sidecar's own record of the run, kept in a durable
document the server can't read or check, so a row is bound to the conversation and its 20-minute life only.

The refusal's `params.id` is the question's id, for the owner's side and the log: the sidecar never sends it back and
never claims anything, because the retry of the identical call is claimed by the server by what the call is.

A call that ran but whose after-run `Recheck` failed (the conversation ended while the tool ran) is reported as a
refusal although the tool ran, as a paired computer's call is.

The owner sees the waiting questions in the chat's question list (`GET …/conversations/{conversation}/cli-permissions`,
the `ta_` rows of `internal/toolapproval` beside the CLI's own and a computer's `na_` ones, at most 8, oldest first) and
answers one with `POST …/cli-permissions/{id}` ([api.md](api.md#get-apiworkspacesworkspaceconversationsconversationcli-permissions)).
Nobody else can: the route is the conversation owner's browser session, so another member, an admin of the workspace, an
access token and the sidecar's capability all get a refusal and the row is left as it was. The question is a card in the
chat that says the tool, that the owner's admin set the requirement for its class, the summary of the call (the same
escaped text of at most 2 KiB as a computer's question) and the time left; a row that ran out of time, or whose
conversation was shared, archived or trashed, or whose owner was disabled or left, is no longer listed and answers `404`.
Allow lets the one identical call run once, when the model or the sidecar makes it again; Deny refuses it for 5 minutes.

The turn does not end on the question: the sidecar's tool wrapper waits for the owner's answer and repeats the identical call
([agent-tools.md](agent-tools.md#a-call-that-needs-the-owner)). It polls `GET /approvals/{id}` on the tools socket, which
answers one state word (`pending`, `allowed`, `denied`, `expired`, `gone`) for the conversation's own capability and `404` for
anyone else's, and repeats the call after `allowed` or `denied` so the server claims or refuses it. The server stays the
only authority: the wrapper sends no id, decides nothing and gives up with the first refusal after the approval's life of 20
minutes, on a stop, an expired approval or a server that is gone. A call of a class the policy denies since is still
`agent_tool_denied` when the wrapper repeats it.

#### CLI turns and paired computers

Both ask the same way and, as in the chat, the conversation's `allow_all` never skips a mandatory class.

- **A CLI turn on the server's own worker.** A call on `/cli-mcp` (`mcpserver.ForTurns`) reaches `CallContent` with the
  turn's token's user, workspace and conversation (`cliaccounts.Service.ToolsCaller`, `Caller.CLITurn`), and is asked, claimed
  and rechecked exactly as a chat's: the same table (`agent_tool_approvals`), the same one-shot claim by what the call is, the
  same 5-minute hold after a Deny. The conversation must be the owner's interactive chat (no routine, app or child origin);
  in any other the call is `agent_approval_unavailable` and writes no row. The CLI's retry is the model's own: the refusal says
  to call again with the same arguments once the owner has answered, and a call with other arguments is a new question. It
  does not depend on the worker: a call made with a turn's token from outside the CLI, or by a worker in `local` mode, is
  asked the same, and a token whose turn ended is refused before any of this.
- **No second question.** The worker's own hook asks the owner for every taskto tool that isn't `read_only`
  ([cli-tools.md](cli-tools.md#permissions)). When a turn starts, the server reads the policy and tells the worker, in the turn's
  spec (`server_asks`), the names of the tools of every mandatory class the server will ask about itself
  (`agenttools.ApprovalAsked`, never `ask_question` or `request_secret`); the hook lets those through, so the owner sees the
  server's one question and not the hook's too. The worker decides nothing by this: a call the hook let through is still
  asked by the server, and a turn the server told nothing keeps the hook's question. The classes are in the turn's token too,
  so a policy lifted while the turn runs does not leave a call that the hook skipped with no question at all: the server
  asks it until the turn ends, unless the turn is `allow_all`, which the hook never asked about. A class made mandatory
  while a turn runs is never asked zero times: a tool flagged `read_only` is asked once, by the server, since the hook
  never asked about it, and any other tool may be asked twice (the hook's and the server's).
- **A policy that can't be read** when a turn starts fails the turn (`cliaccounts.Service.toolsFor`), so a turn never
  starts with no record of which classes were mandatory.
- **A workspace connector's action** (class `external`, not in `ApprovalAsked`'s lists, admitted in `internal/mcpserver`
  through `AdmitClass`) is not asked about on a CLI turn: when `external` is mandatory it is refused with
  `agent_approval_unavailable` and nothing runs, and when it is not, it runs as before.
- **A paired computer.** The existing node approval is the question (`node_tool_approvals`, the `X-Taskto-Approval` retry,
  [paired-computers.md](paired-computers.md#approval-of-tasktos-tools-enforced-by-the-server)); only its skip changes:
  `allow_all`, and a tool flagged `read_only`, no longer skip it for a tool of a mandatory class
  (`agenttools.AdmitToolClassAsking`). A call that claimed its approval reaches `CallContent` marked `Caller.Approved`, which
  counts on a computer only, so the server's chat table is not asked a second time. A node approval is not answerable
  while the server does not serve them (`node_tool_approval_required`, "isn't available yet"), which refuses the call.
  The classes outside `approval_classes` behave as before, `allow_all` included.
- A class in `denied_classes` is denied first on both, with no row.

### `Admit`

`Admit` is the one function that answers whether the policy lets something happen. It takes a
`Request` of one of four closed kinds and answers `Allowed`, or a `Reason` from a closed list:

| Kind | What it asks | Reasons |
|---|---|---|
| `tool_call` | may a call to a tool of this `Class` run (the class is what `agenttools.ClassOf(surface, name)` gives) | `tool_class_denied` |
| `model_use` | may this `Model` be used, from a `Source`: `server`, `workspace`, `personal_provider` or `personal_cli`, by this `User` (or by nobody, `0`) | `personal_provider_denied`, `personal_cli_denied`, `model_not_allowed` (in that order) |
| `allow_all` | may a conversation run with "allow everything" | `allow_all_never` |
| `space_access` | may agents use this `Space` | `space_denied` |

A request outside these kinds (an unknown kind, class or source, a model name over 256
characters, no space) is not guessed at: `Admit` answers an error, `ErrInvalidRequest`, and
`Allowed` is false, so a caller that only looks at the error still refuses.

**`Admit` is an extra check after `access.Checker`, never instead of it.** Apart from a
`model_use` request's `User` ([below](#group-model-lists)), a request carries no user, so an
`Allowed` says only that the workspace's policy does not stand in the way. It does
not say that the person may read the space, use the tool or run the model, and a caller that
needs to know asks `access.Checker`, the provider and account rules and the agent's own checks
first, as it does today. The tests hold the contract in three ways: for every policy and
request tried, `Allowed` implies that no policy would have allowed it, tightening a policy
never allows more, and a saved policy leaves a member's refusal of a space they cannot read as
it was. A refusal for a space the person cannot read stays `not found`, not `space_denied`:
the caller checks access first and asks the policy only for what the person may reach.

Wiring it in came in this order: the model sites and the turn-time check, the tool calls and
the `allow_all` ceiling (both done, below), then the spaces, starting with the tools that take
one space.

### Group model lists

An admin can give a directory group (`internal/scimgroups`, [scim.md](scim.md)) a model list of its
own. A group's list can only narrow the workspace's `allowed_models`; it never adds a model, and
the switches, the denied tool classes and `allow_all` stay workspace-wide.

- A group with **no list, or an empty one, says nothing**: saving an empty list removes it (the
  same as clearing), so only groups with a list count.
- A person's **effective list** in a workspace: with none of their groups holding a list, the
  workspace's list alone. Otherwise the workspace's list (every model when it is empty)
  intersected with the **union** of the lists of their groups that hold one. A name in a group's
  list that the workspace list doesn't allow has no effect, and is accepted when saved, since the
  workspace list can change later.
- **A group grants nothing.** A refusal of the provider rules (`providers.Usable`, a model's
  account mode) or of the other policy fields stays whatever the group's list says.
- **Only people a SCIM token manages are in groups.** A person the Google directory pull manages
  is in none, and gets the workspace list alone. A group of another workspace never applies, and
  neither does one to a person who is no longer a member of the workspace.
- A model outside the effective list is refused with the same reason, `model_not_allowed`, so the
  closed list of reasons (and the activity report's rules) doesn't grow.

`Request.User` is the person the model is for. `Service.Admit` reads the policy and the person's
group lists in one read transaction at each call, never cached, so a person who leaves a group
(a SCIM `PATCH` that removes them), a deleted group or a cleared list is limited no longer at the
very next call, with no restart. A policy or group list that can't be read refuses, as a policy
that can't be read does. With no user (`0`) only the workspace list counts: that is a view for
lists, never a decision for a turn.

The user who is asking and the user a refusal is recorded against are separate:
`agentpolicy.AdmitModel` decides for the person and records the denial against them,
`agentpolicy.CheckModel` (and `ProbeUsableModel`) decides for the person and records nothing, for
the sites that only decide what to offer or that record after a transaction ends. The sites that
passed `0` to avoid a record (a catalogue filter, the queueable models, a routine's default model,
a candidate account) pass the real person to `CheckModel`.

An admin sets the lists with [`/api/workspaces/{workspace}/agent-policy/groups`](api.md#agent-policy-groups)
(`RequireAdmin`, a browser session only), and each change is audited as `agent_policy_group_changed`
in the same transaction ([audit.md](audit.md)). The lists are kept in `agent_policy_group_models`
(migration 0332), one row per group, removed with the group.

### Where the model rules are enforced

Every place that picks or uses a model for an agent turn asks `agentpolicy.UsableModel` (the
old `providers.Usable` test of whose account it is, then `Admit` with `model_use`) or, where
the model is already the conversation's own, `agentpolicy.AdmitModel` (the policy alone). A
model is named `<provider>/<model id>`, as in a mention (`agent:provider/model`), so the
allow-list holds `team/fast` for the provider `team`; a CLI model is `cli-claude/opus`. The
source is worked out from the provider: `u<id>-…` is a personal provider account, `ws<id>-…`
the workspace's, anything else the server's. A denial is `403 agent_policy_model_denied` with
the `reason` (`model_not_allowed`, `personal_provider_denied` or `personal_cli_denied`) as a
parameter, translated by the web app (`errors.agent_policy_model_denied`). A policy that
can't be read refuses (`500`), never allows, and so does a service that was never given a
policy (`agentpolicy.ErrNoPolicy`): there is no unrestricted default, so a service built
without one fails on its first model rather than allowing every model. `cmd/taskto` gives the
one policy to the conversations, CLI accounts, routines and apps services, and the server
gives it to the apps service it builds for the HTTP routes.

| Where | What is refused |
|---|---|
| Choosing a model: create, `PUT …/model`, a leading `@[…](agent:provider/model)` mention | The denied model (by the workspace list or the person's group lists), before anything is changed. A chat made with no model gets the first model of the catalogue the policy allows, and is refused (`403`) when it allows none; for a CLI model that asks about the account the turn would run on too, so a coding agent the policy denies is passed over. An AI service or a shared account the workspace connected is refused only by a list of names, the workspace's or the person's groups', so OpenCode's free models take its place only when that list names them (`cli-opencode/default`); otherwise the chat is refused ([the default model](api.md#the-default-model)). Choosing a CLI model is also refused at once when the account the turn would run on is a personal login the policy denies, and choosing a denied account answers the denial, not `model_unavailable`. |
| Every message sent to a conversation (`POST …/messages`) | The conversation's current model, and for a CLI model the account the turn would run on, so a conversation made before the policy, or on a model removed from the list, is refused at its next message with the same code and its model left as it was. |
| Routines | Saving one with a denied model, or changing its model to one (pausing, renaming or editing anything else of a routine whose model is denied still works, and its runs fail with the code until the model changes); a run whose model is denied, which fails with the code and schedules the next time; a model chosen for a routine with none skips the denied ones; a limit wait on a denied model is dropped. |
| Apps | An app's consent to a denied model; an agent turn whose model is denied after the consent, which fails the entry with the code and sends nothing. A turn of an app in a [denied space](#what-is-enforced) fails the entry with `agent_space_denied` and sends nothing. |
| Conversation starts of routines, apps and children with no model | The start gets the same [default model](api.md#the-default-model) as a new chat, from what the policy allows, and a policy that allows none refuses before the conversation is made. (Routines and apps name a model themselves, and a child takes its parent's.) |
| Child conversations, assistants (`open_conversation`, `open_conversations`, `send_message`) | A denied model, named or inherited; an assistant that names none gets the first model the policy allows that is not a coding agent, or the refusal when it allows none; an MCP caller is told `agent_policy_model_denied` and the reason in the refusal. |
| CLI turns | A turn on an account the policy denies: a person's own login, or OpenCode's free models, while `deny_personal_cli_logins` is on, or a model outside the allow-list, answered `403` before the CLI starts. A CLI that [a connected assistant asked for](mcp.md#asking-for-a-coding-cli) is checked for this, the class `external` and the spending cap three times: at the request, when the owner accepts it and at each turn. A workspace's shared account is not a personal login, so `shared` as the member's account mode ([account-switching.md](account-switching.md)) keeps CLIs usable under that switch. |
| Model lists (`GET …/models` and a conversation's `continue-models`) | The models the policy refuses are not listed: the allow-list, the switch for personal provider accounts and the switch for personal CLI logins are asked for each model, for the workspace of the request, as the person's accounts would run it (a CLI model on the account its turn would use, which account switching may change), the `listed` models of an account included, and a choice left with no model is left out. The `default` is worked out from what is left. When something was left out and no model that is left can run, the reply's `policy_leaves_none` is `true`, and the chat says that the policy is why: an admin gets links to AI services and to the policy, a member is told to ask an admin. This is only what is offered: it records no refusal (the check is asked for no person), a policy that can't be read answers `500` and never the full list, and every refusal above stays in force, so a conversation already on a hidden model keeps it, the web app's model menu shows it as not available, and its next message is refused with `agent_policy_model_denied`. The routines' form, the app consent, the first message and the switching panel read the same `GET …/models`; the lists of a model that is not a choice (the routine and app defaults) are not lists a person picks from. |
| Account switching | A queued account or model the policy denies is not a candidate: not for a hop on a usage limit, not for a wait, not for an explicit account selection, and not saved or listed as a queueable model. |

Every row decides for the person the model is for: the conversation's owner, the routine's owner,
the member who consented to an app, the access token's user. The model rules read the policy of the
workspace of the conversation, routine, app or token, and that workspace's groups, never another
workspace's. A turn already past the check is not recalled when the policy
changes, and a policy tightened between a check and the submit that follows it (a window of a
few milliseconds) lets that one turn through: the next message, start or run is refused.

### What is enforced

The policy is read from the database at each call, never kept across one, so a change applies
from the next call. A call that already passed its check is not recalled. When the policy can't
be read, the call is refused (nothing is allowed on a guess).

- **Denied tool classes.** `agenttools.Service.CallContent` asks `Admit` with the tool's class
  before anything runs (`internal/agenttools/policy.go`), for every surface that reaches it: the
  sidecar's tools socket, `/mcp`, `/cli-mcp`, a paired computer's tools and an assistant's token.
  A refusal is `403 agent_tool_denied` with the class, runs nothing and writes nothing. A
  delegated child's `ask_question`, and the one in a conversation a connected assistant opened, which
  don't go through `CallContent`, are checked the same way, and so is a workspace connector's action (class `external`) and the `cli_turn` call, which
  starts a coding agent (class `external`). A paired computer's tools are checked first, in
  the admission itself (`agenttools.AdmitToolClassAsking` in `cliaccounts.NodeTools`), before the owner
  is asked to approve a change, so a denied call writes no approval. A tool with no class is refused, and a test calls every registered tool under a policy that
  denies every class. A tool service, a CLI accounts service or a conversations service that was
  never given a policy refuses (`agentpolicy.ErrNoPolicy`, `500`) every tool call, every `tools/list`
  (which then lists nothing) and every permission check, as the model rules do: there is no
  unrestricted default.
- **Denied spaces.** `agenttools.Service.space`, the one place the tools that take one space
  resolve it, asks `Admit` for the space (`space_access`, `admitSpace` in
  `internal/agenttools/policy.go`) after `access.Checker` has said the person may reach it and
  the conversation's workspace and a child's generation have matched, so a space the person
  cannot read is `404 not found` as before and never `agent_space_denied`. It covers every
  surface that reaches `CallContent`, the tools of docs, boards, apps, records, integrations
  and `list_members` and `search_*` with a `space_id`, and `open_conversation` with a
  `space_id` the person may reach. A refusal is `403 agent_space_denied` with no space id or
  name, runs nothing, writes nothing and is counted as `space_denied` in the activity view. A
  person's private space is never listed in a policy, so it can't be denied, and the web app's
  own routes are not asked: the policy limits agents only. A denied space's generation is
  compared in the same read, so a space that later has a removed space's id is not denied, and
  one workspace's policy never reaches another's. The pre-check of a computer's turn
  (`KeptOffComputers`) asks access only, so it neither refuses nor counts a policy denial.
- **Denied spaces in lists and searches.** The tools that look across spaces (`list_spaces`
  and `search_docs`, `search_cards` and `search_records` without a `space_id`) take the spaces
  the person reads from `agenttools.Service.readableSpaces` (`internal/agenttools/policy.go`),
  which leaves out every shared space the policy denies. The denied ids come from one read for
  the workspace, `agentpolicy.Gate.DeniedSpaces`, with each space's generation compared as
  `Admit` does, so a list does not ask once per space. A denied space is never ranked, counted,
  paged to or reported as pending work, and the reply says nothing of it. A call that left out
  at least one space the person reads is counted as one `space_denied`, never one per space;
  a call that left nothing out counts nothing. A person's private space ("Personal") is never
  left out. A policy that can't be read, or a service built with none, refuses the call (`500`)
  and lists nothing. The web app's own search and space lists don't ask the policy: it limits
  agents only. `search_conversations` (the owner's own conversations), `list_members` without a
  `space_id` (the workspace's roster) and the cloud-file tools take no space and are not
  affected.
- **Skills.** `skills.Store.ForAgent`, the agent's own read of the skills (the index of a
  built-in agent turn and of a CLI turn, `list_skills` and `read_skill`; a turn an assistant starts carries no index), asks
  `Admit` for each space whose skills it holds, a space's skills and a folder's chosen from that
  space, and leaves out those of a denied space. This is done before a name is chosen, so a denied
  space's skill never shadows another of the same name. It is a list, so it counts no refusal and
  `read_skill` of a left-out skill is `skill_not_found`. A person's own skills and the
  workspace's are never filtered by a space ceiling, and the Skills screen and the slash menu of
  the web app (`ForUser`, `ForConversation`) still list a denied space's skills for those who read the
  space: the policy limits agents only. The skills come back with the space, in the next turn. A
  store with no policy, or a policy that can't be read, gives the agent no skills at all (the turn
  carries no index and `list_skills` fails), as the model rules refuse.
- **App agent turns.** The `run_agent` effect asks `Admit` for the app's space
  (`admitAgentSpace` in `internal/apps/agentturn.go`) twice: when the entry is admitted, after
  the person's access to the app has been checked and before the consent, the limits or the
  model, and again in the transaction that writes the reply into the record. A denied space fails
  the entry with `agent_space_denied`: nothing is sent to a model, no `app_agent_turns` row or
  conversation is made and no record is written, and the refusal is counted once as
  `space_denied` for the person who acted (a turn already running when the space is denied keeps
  its row, and its reply is not written: the retry after the policy is relaxed writes it without
  starting another turn). The schedule goes on and an app of another space, of a private
  space or of another workspace is not affected. With no policy, or a policy that can't be
  read, nothing is sent and the entry is not done.
- **The CLI's working folder.** `clifiles.Service.Prepare` (`internal/clifiles`) asks `Admit` for
  each shared space the owner reads before it builds the plan (`permitted`, `policy.go`), with the
  turn's workspace, and leaves a denied one out: its files are not sent, and the summary the model is
  told neither names nor counts it (nothing of it is in `left_out`). A space denied after its files
  were copied is dropped as a space the person lost is: its folder, large files and manifest rows are
  removed in the same `FilesPut`, on the container worker, the local worker and a paired computer
  alike, and nothing the agent changed there is saved (`Finish` and `Release` skip it too, so an edit
  made in the turn that ended after the denial is not written to the space); allowing the space again
  copies it back at the next turn. A person's private space is never asked and still arrives, with
  its `attachments/`. A policy that can't be read (or a service built with none, `ErrNoPolicy`)
  prepares no space files at all, private ones included: the folder that was there is removed
  without saving and the turn runs without files (`unavailable: failed`), and `Finish` saves
  nothing until the policy can be read. The check is a filter, not a refusal: it records nothing in
  the activity view. Files a running turn already holds are not recalled: the CLI's process can
  still read what was copied before the denial until its turn ends and the next turn removes them.
- **Offered lists.** `tools/list` of every MCP server (`/mcp`, `/cli-mcp`, a computer's, an
  assistant's) leaves out the tools of a denied class, so a client does not see what it can't
  call, and a workspace whose policy can't be read lists nothing.
- **The built-in agent's tool list.** Each message the server sends to the sidecar carries,
  beside the conversation's capability, `deniedClasses`: the workspace's denied class names and
  nothing else (a closed list of the six class names, never the policy record, a model name or a
  space; the sidecar answers `400` to anything else). It is read from the database for that
  message (`conversations.Service.deniedToolClasses`), so a workspace whose policy can't be read
  has the message refused. It is sent with the capability, with every turn the server starts itself (an
  app's turn too, which has no capability), and when a failed reply is answered again, for the model that
  answers then; a conversation whose tools are held sends neither. Beside it goes `hiddenTools`, the tools
  this turn can't use, today only `propose_memory` ([agent-memory.md](agent-memory.md#the-rules)). The sidecar stores the tools of those classes in the
  conversation's `modelTools` filter (`agent/src/tool-policy.ts`, pi-durable's `pi.agent`), so the
  model is not offered them and cannot plan around them; the filter is a document of the
  conversation, read again at every request, so a restart replays it, and the next message
  replaces it, which is how a policy that changed, in either direction, reaches a conversation. A
  message that arrives while a reply is running leaves the running reply's tools as they were and
  is applied when that reply ends, before the next one starts. Only the server tools of
  `tools.json` are filtered: the `cli_turn` call that starts a coding agent is never hidden,
  because the sidecar's own provider makes that call, and it is refused at the call when the
  class `external` is denied. The call-time refusal above stays the enforcement: a model that
  calls a hidden tool by name anyway gets `tool_unavailable` from the runtime, and a tool it
  could still reach is refused by `CallContent` with `agent_tool_denied`. One workspace's classes
  are never sent for another's conversation (the workspace is the conversation's own), and the
  assistants' tokens, which don't go through a message, are not filtered, only refused.
- **The tools of a conversation a connected assistant opened.** Each message of that assistant
  carries `offeredTools` in place of `deniedClasses`: the closed list of the tools the model is
  offered for that turn: `ask_question`, the tools that read documents and skills, or nothing. It leaves out a tool of a denied class, and a message that
  attaches files is refused while `read_doc` is left out. The
  sidecar takes one of the two fields, never both, and refuses a name that `tools.json` doesn't
  have. As above, the list only decides what the model sees: the turn's own capability is refused
  for every other tool at the call ([mcp.md](mcp.md#questions)).
- **Mandatory approvals.** A class in `approval_classes` is decided in `agenttools.Service.CallContent` after the denial of
  its class and of its spaces and before the tool runs, and `Decision.NeedsApproval` is the only thing `Admit` says of it
  ([approval classes](#approval-classes)). Each surface either asks or refuses, and no surface runs a call of such a class
  with no live approval:

  | Surface | What happens | Skipped by `allow_all` |
  |---|---|---|
  | The built-in agent's chat (the sidecar's tools socket, the conversation's owner) | The server makes one question (`409 agent_tool_approval`), the owner answers in the chat, the sidecar waits and repeats the identical call, and Allow lets it run once | Never |
  | A CLI turn on the server's own worker (`/cli-mcp`) | The same question and claim, and the worker's own prompt is left out so there is one question | Never |
  | A paired computer's tools | The node approval is the question, its retry carries the approval | Never |
  | A routine, an app's turn and a conversation a person adopted from a child | Refused: `403 agent_approval_unavailable` with the class, shown in the run and counted as `approval_unavailable` | Not applicable |
  | A delegated child's `write_doc` | Refused: `agent_approval_unavailable` | Not applicable |
  | `/mcp` with an access token and an assistant's token | Refused: `agent_approval_unavailable` | Not applicable |
  | A workspace connector's action on a CLI turn | Refused: `agent_approval_unavailable` | Not applicable |

  The owner is the only person who can answer a question: another member, an admin, an access token and the sidecar's
  capability are refused and the question is left as it was. Tests call every registered tool of an approval class
  through each surface (`TestNoToolOfAnApprovalClassRunsWithoutALiveApproval`,
  `TestNoToolOfAnApprovalClassRunsWithoutALiveApprovalOnACLITurn` and
  `TestEveryToolOfAnApprovalClassIsRefusedOnEverySurfaceThatCannotAsk` in `internal/agenttools`) and fail when one runs
  with no live approval, and the browser scenario of the admin's switch
  (`web/e2e/app/agent-approvals.e2e.mjs`) asks, allows once, denies, turns on `allow_all` and sees the question again,
  shows a second member and another admin that they can neither see nor answer it, and sees a routine refused.
- **`allow_all`.** The effective permission of a conversation is the stricter of the owner's
  choice and the policy. Under `never` the owner's `PATCH` to `allow_all` is refused with
  `403 agent_allow_all_denied` and nothing is stored; a conversation that already had
  `allow_all` keeps the stored value and is asked as `ask` at its next CLI turn
  (`cliaccounts.conversationPermissions`, which every turn and every account switch reads), at a
  paired computer's tool admission (`admitNodeCall`) and so in the worker, which takes its
  permission from the turn. A turn already running is not recalled. Antigravity, which can only
  run with `allow_all`, is refused under `never` with its own notice code,
  `agent_antigravity_denied`, which the sidecar translates.
  Each real change of the switch, on or off, is [audited](audit.md) as
  `conversation_permissions_changed` in the transaction of the update, with the owner as target and
  `allow_all` or `ask` as its only detail; which conversation it was stays out of what admins read.
  A person's [default permission](agent-safety.md#a-personal-default) for new chats is under the same
  ceiling, asked twice: `PUT …/chat-preferences` with `allow_all` is refused under `never` with
  `403 agent_allow_all_denied` and saves nothing, and the transaction that creates a chat asks again, so
  a default saved before the policy starts a chat with `ask` and the note `permission_denied`. When the
  policy can't be read the save fails and the chat asks (`permission_unreadable`). The mandatory
  [approval classes](#approval-classes) ask in such a chat as in any other.

## Activity

Admins can read what the agents of their workspace did, per day, through `POST
/api/workspaces/{workspace}/agent-activity/view` ([api.md](api.md#agent-activity)); each open
is [audited](audit.md) as `agent_activity_viewed` with the number of days of the range and nothing else, in the
transaction that reads the figures, so a read that failed leaves no event and an event is never left without its read.
The event follows the workspace's [audit retention](audit.md#retention) like any other, so a shorter window also
removes it. The request's body is optional: an empty one is the last 30 days.

The view shows members by name only while the workspace's by-name switch is on (`workspaces.agent_activity_by_name`,
migration 0369). It is off for every workspace, those that existed before it and new ones, until an admin turns it on
through `PUT …/agent-activity/settings` ([api.md](api.md#put-apiworkspacesworkspaceagent-activitysettings)), confirming
in the same request that the members were told; turning it on and off is audited as `agent_activity_by_name_changed` in
the change's transaction. While it is off the reply's `members` is empty and only the workspace's totals are given: the
turns, tokens, engines, tool calls, refusals and approvals of everyone together per day, and the routines and questions
waiting as counts. Approval counts are therefore always given as totals, and per person only while the switch is on.
The switch is checked in the transaction that reads the figures, and a test lists every field of a reply made while
it is off. The switch covers this view only. Billing figures per person stay visible to admins whatever it says,
because spending caps are per person: the [cost estimate](api.md#get-apiworkspacesworkspaceusage-pricesestimate)
gives each person's estimated cost and priced and unpriced turns, and the
[budgets](api.md#get-apiworkspacesworkspacebudgets) list gives each person's cap and month's spend. Whether a workspace tells its members, and how, is its operator's decision; the switch records that an
admin said they did.

It is built
from four things the server keeps and nothing else:

- `agent_usage_daily` (`internal/usage`): turns, tokens and engine per person and day.
  Rows with no person (the embeddings job's spend) are the workspace's own bucket, never a person's.
- `agent_activity_daily` (migration 0318, `internal/agentactivity`): one row per person, workspace, day, kind and
  name, with a count. `tool` rows are counted where a registered tool runs (`agenttools.Service`), by the tool's name,
  and `denial` rows by a policy rule's reason (`agentpolicy.Reasons`); the name is checked (a tool's name is at most
  128 characters, a rule is one of the closed list), and no argument, result, conversation or text is a column. The
  rows are kept 400 days, like the usage rows: a sweep (`Service.Retain`, hourly, in batches) removes older ones for
  everyone, whether or not they still make calls, a call writes its one count and prunes nothing, and the report refuses a
  range that starts before the last 400 days. The rows go with the person's account or the workspace. They are not
  part of a person's export, like the usage rows.
- `routines`: only the number of a member's routines that are on and paused, and why, never a title, prompt, check
  command or log.

- the approvals of the built-in agent's tools ([agent-tools.md](agent-tools.md)), as six more kinds of
  `agent_activity_daily` row (migrations 0339 and 0340, which rebuild the table's `kind` check and keep every row):
  `approval_asked`, `approval_allowed`, `approval_denied`, `approval_expired`, `approval_unavailable` (the call
  needed an approval and nobody was there to answer: a routine, a helper agent or an agent a person connected, so it was
  refused with `agent_approval_unavailable` and nothing waits) and `approval_busy` (the ask was refused with
  `agent_approval_busy` because a cap was hit). The name of such a row is one of the five classes
  an admin can make mandatory (`write`, `destructive`, `external`, `browser`, `computer`; the table checks it),
  never a tool's name, an argument, a summary, a conversation or an approval's id. `agentactivity.Service` has one
  method for each (`ApprovalAsked`, `ApprovalAllowed`, `ApprovalDenied`, `ApprovalExpired`, `ApprovalUnavailable`, `ApprovalBusy`, each
  with the workspace, the person and the class), coalesced and swept like the others, and counted, never audited: an
  approval's counters write no [audit](audit.md) event, so a refused ask that is repeated is one more count in memory
  and no write of its own. The built-in agent's chat calls them (`approval_unavailable` also counts a call whose arguments can't be shown whole). The report also says, per member, how many of
  their questions are waiting for an answer now (`pending_approvals`): a count of the person's own `pending` rows in
  `agent_tool_approvals` in this workspace that haven't expired, never a list.

- the use of cloud file sources ([integrations.md](integrations.md#what-admins-see-of-cloud-file-use)), as four more
  kinds of `agent_activity_daily` row (migration 0365, which rebuilds the table's checks and keeps every row):
  `file_list`, `file_search`, `file_read` and `file_send`, each named by the source's provider, `google_drive` or
  `microsoft_files` (the table checks both lists), never an integration's name, a file, a folder, a reference or a
  query. `agentactivity.Service.CloudFile` takes the workspace, the person, the use and the provider and refuses any
  other value; `internal/integrations` calls it once a browser route, an agent tool or an MCP call has the
  provider's answer and the person's connection and access are checked again, so the Files pane, the agent's tools and
  MCP are counted alike and a refused or failed call is not. They are counters, not audit events: a member's daily
  activity is numbers by name, and an audit row per file read would make the audit log a reading history.

A test lists every field of the reply and fails when one is added, so a new field is a decision about whether it
holds content. A refusal is counted by `agentactivity.Service.Denial`, which `agentpolicy.Service` calls through
`agentpolicy.Refused` at the place that returns the refusal: `agentpolicy.AdmitModel` and `UsableModel` for a model
(with the person who was refused; `CheckModel` decides for the person too but records nothing, as does
`ProbeUsableModel` inside a transaction, where the app's code records after it ends), `agenttools.AdmitToolClass` for a tool class,
the connector handler, a CLI turn's external tools and a computer's tool call, and the refusal of `allow_all` in a
conversation's change and of Antigravity's turn. Putting `allow_all` back to `ask` when a policy caps it is not a
refusal and counts nothing. A failure to count is logged and never changes the refusal. The reply says
`denials_recorded: true`; an older server said `false`, so a screen shows "not measured" and not "none" for that. The engines are a
closed list of kinds with `personal` or `workspace`, taken from the usage row's source and funding, never the name a
member gave an account.

A count is never written while a write transaction of the same database is open: recording opens a transaction of
its own, which would wait for the open one until the database is busy and then record nothing. Code that admits a
model inside a transaction uses `CheckModel` or `ProbeUsableModel`, which decide for the person and record nothing (a
routine's change of model, an app's consent and agent turn), keeps the reason and records it after the transaction ends. A test of each such place checks the count.

A refused call doesn't cost a write transaction of its own, so a client that repeats a refused call can't turn it
into a stream of writes. The running server's `agentactivity.Service` is made with `Coalescing`: a refusal adds one
to an in-memory counter for its person, workspace, day, kind and rule, and `FlushEvery` writes all the counters in one
transaction every 5 seconds, and once more when the server stops. `cmd/taskto/main.go` stops it after everything that
can refuse and before the database closes. Memory holds one counter per person, day and rule, however many calls are
refused. The day is fixed when the call is refused, so a flush after midnight still counts it on the day it happened,
and a flush that fails keeps its counts for the next one. The cost of the choice is that the report can be up to 5
seconds behind a refusal, and that a crash (not a normal stop) loses the counts of its last 5 seconds. A service made
without `Coalescing`, which is what the tests and `server.New` without an `Activity` option use, writes each count at
once. The per-user rate limit of `internal/ratelimit` was not chosen, since it would drop counts, and an activity
view that undercounts exactly when a client is hammering is the one that matters.

**A member's own figures.** Each member reads their own row at any time, the switch on or off, through
[`GET …/agent-activity/me`](api.md#get-apiworkspacesworkspaceagent-activityme): the same days, tools, refusals, approvals,
cloud file uses, routines and waiting questions an admin sees for them by name, and nothing of anyone else. Both replies are built by one
function (`Service.figures`) with the same readers, restricted to one person in the SQL for the member, and a test compares a member's own
figures with the admins' row for them. It is the person's own data, so reading it records no event, unlike the admins' view.

**The members' notice.** A workspace has a notice number (`workspaces.agent_activity_notice`, migration 0372), which goes up by one in
the transaction of each real change of the by-name switch, on or off. A membership keeps the number its person last confirmed
(`memberships.agent_activity_notice_seen`, 0 for none), so the notice is due when the two differ: at the member's first use of the agent, again
after each change, and also when the switch went on and off again while they were away. Everyone, admins too, is due once after the
upgrade. Only the current number can be confirmed, so a change made while the notice is open is shown before it can be dismissed. The
confirmed number goes with the membership: someone who leaves and comes back is told again. Confirming is the person's own choice about
a notice, changes no access and is not audited. A person who only uses the agent through an access token never opens the
web app's chat and so isn't shown it there.

A member who leaves keeps their counters for the normal 400 days; nothing is deleted early.

What to tell members about this view, and whether anything more is needed where you operate, is the operator's to
decide ([what the operator is responsible for](install.md#what-the-operator-is-responsible-for)).

## In the web app

Workspace admin → Agent policy has two pages, both for the workspace's admins only (a member's address for the
first goes to their first settings page and for the second to their own counts, and the routes above refuse them).

- **Policy** edits the tool classes to block, the list of models (one `service/model` per line, empty for every
  model), the kinds of tool that need the owner's approval every time, the two switches for people's own AI services
  and Coding agents sign-ins, the `allow_all` choice and the shared spaces agents may not use. The spaces are a list of checkboxes, one per shared
  space of the workspace, read
  from [`GET …/agent-policy/spaces`](api.md#get-apiworkspacesworkspaceagent-policyspaces) when the form opens and again
  after each save; a ticked space is saved in `denied_spaces` with the generation it has in that list, and a space that is
  already denied keeps the generation it was saved with. A space that was removed or recreated since the page was opened
  therefore has an old generation, and the save is refused with `space_changed`, which the page shows in words with
  everything still ticked: reload the page and choose again. A denied space the list no longer shows is sent back as it
  was, never dropped. A save sends the version it was opened at; if someone saved first, the page says so and shows
  their policy, spaces included, instead of overwriting it.
  **Tools that need an approval every time** has one toggle for each of `write`, `destructive`, `external`, `browser` and
  `computer` (never `read`, which can be blocked above instead), each labelled "Ask the person every time for … tools" for a
  screen reader, saved in `approval_classes` with everything else and the page's `version`, so a change by someone else
  is shown in words with their policy instead of being overwritten. The page says that the person whose conversation it
  is answers in their own chat, that letting the agent act without asking does not skip the question, that a routine,
  a helper agent or a client connected with an access token has nobody to ask and is refused (the run and the Activity page
  show it), and that a kind that is also blocked stays blocked.
- **A shared space's own settings** (Workspace admin → Shared spaces → Manage) say "Agents may not use this space",
  with a link to the policy, when the space is denied. The line is read from the policy, which only an admin may read,
  so a member never sees it (and has no such page: their address for it goes to their first settings page); a policy
  that can't be read shows no line and no error there.
- **Groups**, under the policy on the same page (`web/src/settings/AgentPolicyGroups.tsx`), gives each directory group its
  own model list, one `service/model` per line, saved or removed on its own through the
  [group routes](api.md#agent-policy-groups) with no use of the policy's version. A name the workspace list does not allow
  is saved and marked **No effect** (with no workspace list, every name counts); the page says that a group can only narrow
  the workspace list, that the lists of several groups add up, and that an empty list says nothing. It works out no person's
  list. A workspace with no groups says they come from the directory and links to the Members page. A group deleted while its
  list is open reloads the list.
- **Activity** has the by-name switch at its top: off, it says the page shows the workspace's totals only, and
  turning it on opens a dialog whose confirm button stays disabled until the admin ticks that the members were told;
  on, a button turns it off. With the switch off, the page shows the totals and the approvals by kind of tool with no
  member's name. With it on, it shows the report above for the last 7, 30 or 90 days: each member's replies, tokens, tool calls,
  refusals and routines, the refusals by rule, the approvals by member and kind of tool (asked, allowed, denied,
  not answered in time and "Refused: nobody to ask", with a line that says what the last one means) and the tools by number of calls. A number the server did not measure
  reads "Not measured", never zero.

Every member is told of the report, admins too, in two places. The notice says whether the view by name is on in this workspace, that
the counts are kept 400 days, that each opening of the view by an admin is recorded in the audit log, that spending is shown by name
whatever the switch says, and that admins never see conversations, prompts or replies.

- **Where they use the agent**: above the message box of a new chat (Home, Conversations) and in a conversation of their own that has no
  message yet, never beside messages. It is one quiet summary: whether admins see their counts by name or only everyone's together, that
  their spending is shown by name, and that admins never see conversations, prompts or replies. **Details**, beside **Got it**, opens the
  rest of the text above and the link to their own counts. The summary follows the by-name switch, so what was confirmed was on
  screen with Details closed too. It stays due until they choose **Got it** and never blocks a message. Its place is kept from the page's first
  drawing (`agent_activity_notice_due` in `GET /api/me`), and it is read again when the page is shown again, so a change of the switch
  reaches an open tab.
- **In their own Settings → AI and voice**, always: at the top of the AI services page and of **Activity**, with the full list of what is
  counted. When the switch can't be read the notice says so, never that it is off.

**Settings → AI and voice → Activity** ("Your agent activity") is the member's own page: their own counts for the last 7, 30 or 90 days,
in the same tables as the admins' page. The Activity page's own note says where members are told.

## Not covered yet

- An approval that nobody answers in 20 minutes ends the wait with the call's first refusal, and the model decides what to do next. Nothing is parked for a person who is away: a call of such a class by a routine is refused, not deferred.
- The files of a denied space already in a running turn's working folder are not recalled; the next turn removes them.
- The sidecar's tool list is filtered for the conversation's messages, not for an assistant's
  token: a denied assistant tool is refused at the call, not hidden from the model.
- The class says nothing of a CLI's own tools (its shell, file edits and web fetches). They
  ask the owner by `cli_permissions` ([agent-safety.md](agent-safety.md#3-permission-prompts-unless-the-user-turns-them-off)),
  and a turn on a CLI is the one `cli_turn` call.
