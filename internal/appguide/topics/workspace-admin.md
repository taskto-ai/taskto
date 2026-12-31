title: Workspace admin and Server admin
summary: What a workspace admin manages, the few workspace settings a tool can change, and what the server's operator manages.
screens: admin/general, admin/members, admin/spaces, admin/audit, admin/agent-policy, admin/starter-packs, admin/integrations, admin/storage, admin/routines, admin/legal-holds, admin/integration-approvals, admin/adoption, admin/search, server/status, server/capacity, server/signin, server/setup
tools: show_settings, update_workspace_settings, list_app_screens, open_in_app, list_members

**Workspace admin** is for the admins of a workspace, and **Server admin** for the server operator in a workspace where they are an admin. `list_app_screens` lists the screens of both that this person has.

## Workspace admin

- **General**: the workspace's name and language, public links, the secret scan of uploads.
- **Members**: inviting people, their role, disabling and removing them.
- **Team spaces**: making a team space, its members and their roles, archiving and deleting it.
- **Audit log**: the security and admin actions of the workspace.
- **AI and voice**: the workspace's model providers, coding agents, skills, agents, dictation, spoken replies, model prices and spending limits.
- **Agent policy** and **Agent activity**: which kinds of tool agents may use or must ask for, the models allowed, and what members' agents did.
- **Outside services** for integrations, **App requests** for approvals of integrations and data sources, and **Service activity** for events.
- **Starter packs**: ready-made spaces, boards, glossaries, skills and apps to preview and apply.
- **Storage**, **Workspace export**, **Legal holds** and **Routines** of the workspace.
- **This workspace’s search** for search by meaning. Each space must also opt in before its text goes to an embeddings provider.
- **Adoption** for workspace usage.

## What a tool can change

`update_workspace_settings` works only for a workspace admin, and changes only:

- `name`: the workspace's name, sent with `current_name`, the name `show_settings` gave. When someone renamed the workspace meanwhile the call is refused with its name now and changes nothing.
- `locale`: the workspace's language, the default for members who chose none.
- `public_links`: `on` or `off`, whether links may be published for people outside the workspace. Signed-in members can still use workspace links when public links are off.
- `upload_secret_scan`: `off`, `warn` or `block`, what happens to an upload that holds a key or a token.

The changes of one call happen together or not at all, and each is recorded in the audit log as the admin's. Everything else is changed by the admin on screen: members, team spaces, providers and keys, the agent policy, integrations, legal holds, retention. No tool changes the agent policy, so an agent can never widen what agents may do. Open the screen for the admin with `open_in_app`.

## Server admin

The server operator can change the branding under **Server admin → Accounts and sign-in → Name and icon**. The name and icon appear on the public sign-in page, in every workspace on the server, in the installed web app, in its push notifications and in the server's emails (the name only). An app that is already installed picks them up by itself where the browser supports it. On an iPhone or iPad, remove it from the Home Screen and add it again. The macOS and Windows desktop app keeps its own name. Enter a name on one line (up to 64 characters), choose a square PNG (up to 1024 pixels per side and 1 MiB), or do both, then select **Save**. **Restore taskto.ai** resets both.

Status and capacity, updates and backups, the workspaces of the server, the organization, and the server's settings (email, sign-in, retention, network, agents, voice). The operator changes most server settings on these pages. One that needs a restart says so after it is saved and offers **Restart now**: the server is away for everyone, usually for less than a minute, nobody is signed out, and the page says when it is back. A setting marked "Set on the host" is changed where the server is started. No tool reads or changes a server setting or restarts the server.

A workspace that is being deleted can wait for coding agent work that started with no one there, when coding agents are off or their CLI worker was removed and nothing can confirm that the work ended. **Server admin → Workspaces** then shows how many runs are left, as counts only, and offers **Declare runs gone**. The operator stops and removes the worker's container on the host first, does this only when the worker was removed for good, not while it restarts, and proves their password again. The server then checks for up to a minute that the worker stays away. The runs are recorded as work that may have run and never start again. The server refuses while the worker still answers or when it can't tell. Runs on paired computers aren't included: the computer's owner removes it. No tool does this.
