# Agent policy: the class of every tool

Every tool an agent can call has one **class**. A class says what kind of thing a call can do,
so that a workspace's agent policy can allow or deny a whole kind of tool at once instead of
tool by tool. This note lists the classes, says where each tool's class is kept, and gives the
table. Nothing enforces a class yet: the classes are the vocabulary the policy will use, and
[agent-safety.md](agent-safety.md) says what already limits agents today.

## The classes

| Class | What a call can do | Examples |
|---|---|---|
| `read` | Reads the caller's own taskto data (documents, cards, apps, records, conversations) and changes nothing. | `read_doc`, `list_cards`, `query_app_rows` |
| `write` | Creates or changes taskto data, or starts, steers or stops work inside taskto, in a way a person or another tool call can undo: history, restore, archive, a draft, a paused routine. | `write_doc`, `create_card`, `create_app`, `open_conversation` |
| `destructive` | Deletes data. A deleted document's or record's history may stay, but the call removes it from what people see. | `delete_doc`, `delete_record`, `delete_routine` |
| `external` | Reaches a service outside this server, or hands the turn to a program that can: a connected cloud-file account, an app action whose effects can leave the server, a workspace connector, a coding agent CLI. | `search_files`, `run_app_action`, `team_<id>_<label>`, `cli_turn` |
| `browser` | Drives the agent browser, whatever the call does on the page. | `browser_open`, `browser_click`, `browser_snapshot` |
| `computer` | Acts on a person's own paired computer: its shared folders and background jobs, whatever the call does there. | `read_computer_file`, `write_computer_file`, `start_job` |

How a tool gets its class:

- A tool of the browser or of a computer is `browser` or `computer`, even when it only reads:
  where it runs is what an admin decides on, and the owner's approval of such a call is
  already separate ([paired-computers.md](paired-computers.md)).
- Otherwise a tool that makes a call to an outside service is `external`, a tool that deletes
  is `destructive`, a tool that changes anything is `write`, and the rest are `read`.
- A tool with `read_only: true` is never `write` or `destructive`, and a tool that is not
  read-only is never `read`. The two flags are checked against each other.
- A class is chosen for the tool, never for one call: `run_app_action` is `external` although
  most actions only change a row, since an effect may reach a payment provider or send a
  message.

## Where the class is kept

- A tool of [`internal/agenttools/tools.json`](../internal/agenttools/tools.json), the
  knowledge-base, board, app, record, routine, browser, file and computer tools, has a `class`
  next to its `read_only`. The sidecar's copy, `agent/src/taskto-tools.json`, carries it too
  (`go generate ./internal/agenttools`).
- The tools that only an assistant's access token is offered, defined in
  `internal/mcpserver/conversations.go` (the conversation reads, `open_conversations`,
  `send_message`, the routine requests), are in `agenttools.MCPToolClasses`.
- `cli_turn`, which the sidecar defines (`agent/src/cli.ts`), is in
  `agenttools.SidecarToolClasses`.
- A workspace connector, `team_<id>_<label>` ([cli-tools.md](cli-tools.md#workspace-connectors)),
  is created per workspace and is always `external`.
- `agenttools.ClassOf(name)` answers for all of them.

A test fails when a tool of `tools.json`, of an assistant's server or of the sidecar has no
class or an unknown one, when the two flags disagree, and when this table is not the table of
the code.

## The tools

| Tool | Class | Defined in |
|---|---|---|
| `app_catalog` | read | `tools.json` |
| `conversation_request` | read | assistant tokens |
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
| `list_conversations` | read | assistant tokens |
| `list_docs` | read | `tools.json` |
| `list_gallery_apps` | read | `tools.json` |
| `list_integrations` | read | `tools.json` |
| `list_members` | read | `tools.json` |
| `list_record_collections` | read | `tools.json` |
| `list_records` | read | `tools.json` |
| `list_routines` | read | `tools.json` |
| `list_shared_conversations` | read | assistant tokens |
| `list_skills` | read | `tools.json` |
| `list_spaces` | read | `tools.json` |
| `query_app_rows` | read | `tools.json` |
| `read_child_conversation` | read | `tools.json` |
| `read_conversation` | read | assistant tokens |
| `read_doc` | read | `tools.json` |
| `read_shared_conversation` | read | assistant tokens |
| `read_skill` | read | `tools.json` |
| `search_cards` | read | `tools.json` |
| `search_conversations` | read | `tools.json` |
| `search_docs` | read | `tools.json` |
| `search_records` | read | `tools.json` |
| `show_app` | read | `tools.json` |
| `show_app_roles` | read | `tools.json` |
| `show_card` | read | `tools.json` |
| `wait_conversation` | read | assistant tokens |
| `wait_conversations` | read | `tools.json` |
| `activate_routine` | write | assistant tokens |
| `adopt_conversation` | write | `tools.json` |
| `answer_question` | write | `tools.json` |
| `archive_card` | write | `tools.json` |
| `ask_question` | write | `tools.json` |
| `comment_card` | write | `tools.json` |
| `conclude_conversation` | write | `tools.json` |
| `create_app` | write | `tools.json` |
| `create_board` | write | `tools.json` |
| `create_card` | write | `tools.json` |
| `create_record` | write | `tools.json` |
| `declare_record_collection` | write | `tools.json` |
| `duplicate_app` | write | `tools.json` |
| `install_app_template` | write | `tools.json` |
| `install_gallery_app` | write | `tools.json` |
| `move_card` | write | `tools.json` |
| `move_doc` | write | `tools.json` |
| `open_conversation` | write | `tools.json` |
| `open_conversations` | write | assistant tokens |
| `pause_routine` | write | `tools.json` |
| `propose_routine` | write | `tools.json` |
| `publish_app` | write | `tools.json` |
| `rename_conversation` | write | `tools.json` |
| `request_secret` | write | `tools.json` |
| `restore_card` | write | `tools.json` |
| `restore_doc` | write | `tools.json` |
| `routine_notify` | write | `tools.json` |
| `run_routine` | write | assistant tokens |
| `send_conversation` | write | `tools.json` |
| `send_message` | write | assistant tokens |
| `set_blocked` | write | `tools.json` |
| `stop_conversation` | write | `tools.json` |
| `update_app` | write | `tools.json` |
| `update_board` | write | `tools.json` |
| `update_card` | write | `tools.json` |
| `update_record` | write | `tools.json` |
| `update_routine` | write | `tools.json` |
| `write_doc` | write | `tools.json` |
| `delete_doc` | destructive | `tools.json` |
| `delete_record` | destructive | `tools.json` |
| `delete_routine` | destructive | assistant tokens |
| `cli_turn` | external | sidecar |
| `list_file_sources` | external | `tools.json` |
| `read_file` | external | `tools.json` |
| `run_app_action` | external | `tools.json` |
| `search_files` | external | `tools.json` |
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
| `team_<id>_<label>` | external | workspace connectors |

## Not covered yet

- No policy reads these classes, so a class changes nothing a tool does today.
- The class says nothing of a CLI's own tools (its shell, file edits and web fetches). They
  ask the owner by `cli_permissions` ([agent-safety.md](agent-safety.md#3-permission-prompts-unless-the-user-turns-them-off)),
  and a turn on a CLI is the one `cli_turn` call.
