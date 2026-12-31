title: Settings: your own preferences
summary: Where each personal setting is, which ones an agent can change with a tool, and which ones only the person changes on screen.
screens: settings/profile, settings/password, settings/sessions, settings/tokens, settings/notifications, settings/chat-defaults, settings/memory, settings/providers, settings/cli-accounts, settings/skills, settings/search, settings/dictation, settings/storage, settings/data, settings/about, settings/computers, settings/keys, settings/connections, settings/agent-profiles, settings/budgets, settings/agent-activity, settings/install
tools: show_settings, update_my_settings, run_app_command, list_app_screens, open_in_app

**Settings** is the person's own. `list_app_screens` with `area: "settings"` lists every screen of it this person has, and `open_in_app` opens one.

## What a tool can change

`show_settings` reads the person's language and time zone, their chat defaults in this workspace, and the workspace's settings. `update_my_settings` changes:

- `locale`: the language of the app and of the agent's replies, a tag such as `en` or `pt-BR`, or an empty text to follow the browser and the workspace.
- `time_zone`: an IANA name such as `America/Sao_Paulo`, or an empty text to follow the browser.
- `chat_defaults`: what the person's new chats in this workspace start with. `agent_id`, `model` (`provider` and `model_id`) and `effort` (`low`, `medium`, `high`), and `agent_activity`, how every chat shows the agent's steps (`collapsed`, `while_working`, `hidden`). `null` clears one.

A call changes everything it names or nothing. `show_settings` gives the chat defaults as saved, and under `effective` what a new chat gets now, with notes on a default that can't be used. No tool lists the agents and models to choose from: when the person names one whose id isn't known, open `settings/chat-defaults` for them.

`run_app_command` with `theme_light`, `theme_dark` or `theme_system` changes the theme in the windows of the app the person has open. The theme is kept by each browser.

## What only the person changes, on screen

Open the screen for them with `open_in_app` and say what to do there. An info button beside a title or a setting explains it: click it, tap it or rest the mouse on it.

- **Profile**: name and picture.
- **Password**, two-factor sign-in and **Sessions**: signing other devices out.
- **Access tokens**: tokens for their own agents and connected assistants, and what each may do. Giving one more access than it has asks for the password again.
- **Notification settings**: email and push.
- **Chat defaults**: the permission their new chats start with, ask or act without asking. `show_settings` reads it, and a tool call that tries to set it is refused and changes nothing. The other defaults on this screen can be changed there or by `update_my_settings`.
- **Memory**: whether new chats start with the short notes the person approved, and each note, to edit or delete. No tool turns it on, saves a note or changes one.
- **Your AI services** and **Your coding agents**: their own model provider accounts and CLI sign-ins. A key is typed by the person and never shown again.
- **Your computers** where pairing is enabled, **Personal keys**, and **Cloud files** for your connected accounts.
- **Agents** for your saved profiles, **Your skills**, **Your search**, **Your dictation** and **Your storage**.
- **Your spending limit** and **Your agent activity** to check usage. **Install the app** for this device.
- **Your data and account** for exporting your data and deleting your account.

An agent never asks for a password or a key in the chat, and no tool reads one back.
