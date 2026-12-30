title: Your own agents: MCP and access tokens
summary: Connecting Claude Code, Codex or another MCP client to taskto.ai with an access token, and what a token may do.
screens: settings/tokens
tools: app_guide, list_app_screens, open_in_app, run_app_command, show_settings, update_my_settings, update_workspace_settings

taskto.ai has an MCP endpoint at `/mcp` of the server: Streamable HTTP, with `Authorization: Bearer <token>`. A general token acts for its owner in one workspace. Its switches and the workspace's agent policy can limit which tools it can use. A call that needs the owner's approval is refused because a token cannot ask for it.

## Making a token

**Settings**, **Access tokens**: name the token, choose when it expires, and copy it. It is shown once. A server-wide lifetime limit can require an expiry date. Leaving the workspace ends the token. The page shows the setup for Claude Code, Codex and other clients with the server's address filled in. Make one token per agent or machine, so that one can be revoked alone.

## What a token may do

By default: the knowledge base, boards, apps and records with the owner's access, this guide (`app_guide`), the list of screens (`list_app_screens`) and reading settings (`show_settings`).

General tokens have three switches under **Access tokens**.

- **Use my cloud files via MCP** (on by default).
- **Read my conversations via MCP** (off by default) lets the client list, search and read chats you own, including other people's messages in those chats. It excludes chats shared with you.
- **Open screens and change settings via MCP** (off by default): `open_in_app`, `run_app_command`, `update_my_settings` and, for a workspace admin, `update_workspace_settings`.

A token can never sign in, manage members, team spaces, provider accounts or tokens, change the agent policy, or reach a server setting.

## Connected assistants

A restricted token for one assistant, with only the permissions the person picks, works only over MCP. Create it under **Connected assistants** on the same page or approve the assistant's OAuth connection in the browser. A separate shared-read permission lets a restricted assistant list and read chats shared with you. It cannot post in them. **Write documents**, **Use boards** and **Use apps** are separate switches, each off until the person turns it on, and reading documents is another. The page says for each connection what it may do, and **Edit permissions** changes it.
