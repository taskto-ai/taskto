# Agent policy: the class of every tool

Every tool an agent can call has one **class**. A class says what kind of thing a call can do,
so that a workspace's agent policy can allow or deny a whole kind of tool at once instead of
tool by tool. This note lists the classes, says where each tool's class is kept, and gives the
tables. Nothing enforces a class yet: the classes are the vocabulary the policy will use, and
[agent-safety.md](agent-safety.md) says what already limits agents today.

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
- Starting a conversation, sending it a prompt, answering a child's question and running or
  activating a routine are `external`, because the turn goes to a model provider and costs
  money. A tool that only polls (the sidecar's `wait_conversations`) or only reads a person's
  own conversations is `read`; one that stops, renames or concludes a conversation is `write`.
- Deliberate exceptions, kept `write` because nothing is queued until a person acts:
  `propose_routine` and `update_routine` leave the routine paused, and the owner turns it on
  (the owner's own choice of notify mode is stored, not sent); `request_secret` and
  `ask_question` only put a question into the conversation, and queue no notice.
- `list_file_sources` is `read`: it lists the connections the caller saved, from local
  metadata. `search_files` and `read_file` call the person's cloud-file account and are
  `external`.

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
| `propose_routine` | write | `tools.json` |
| `rename_conversation` | write | `tools.json` |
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
| `read_file` | external | `tools.json` |
| `routine_notify` | external | `tools.json` |
| `run_app_action` | external | `tools.json` |
| `search_docs` | external | `tools.json` |
| `search_files` | external | `tools.json` |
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

An assistant's access token ([mcp.md](mcp.md)) is offered these registrations
(`internal/mcpserver/conversations.go`). For a name that `tools.json` also has, this is its
class for an assistant: the table above says what the sidecar's tool of that name is.

| Tool | Class | Why |
|---|---|---|
| `list_shared_conversations` | read | Lists the conversations others shared with the owner; only a token with shared access has it. |
| `read_shared_conversation` | read | Reads one of them; only a token with shared access has it. |
| `wait_conversation` | read | Waits for the latest message of one conversation and starts nothing. |
| `conclude_conversation` | write | Closes a conversation the assistant opened to further changes. |
| `rename_conversation` | write | Sets the title of a conversation the assistant opened. |
| `stop_conversation` | write | Stops work in a conversation the assistant opened. |
| `delete_routine` | destructive | Asks the owner to delete a routine. |
| `activate_routine` | external | Asks the owner to turn a routine on, which then runs model turns on a schedule. |
| `conversation_request` | external | Checking a request also starts the batch conversations that are ready. |
| `open_conversation` | external | Starts a conversation and sends its prompt to a model provider, or asks the owner to allow it. |
| `open_conversations` | external | Starts up to ten, and queues dependents that start later. |
| `run_routine` | external | Asks the owner to run a routine now, which starts a model turn. |
| `send_message` | external | Sends a prompt to a conversation the assistant opened, which starts a turn. |
| `wait_conversations` | external | Besides checking, it starts the batch conversations whose prerequisites are done. The sidecar's `wait_conversations` only polls and is `read`. |

## Not covered yet

- No policy reads these classes, so a class changes nothing a tool does today.
- The class says nothing of a CLI's own tools (its shell, file edits and web fetches). They
  ask the owner by `cli_permissions` ([agent-safety.md](agent-safety.md#3-permission-prompts-unless-the-user-turns-them-off)),
  and a turn on a CLI is the one `cli_turn` call.
