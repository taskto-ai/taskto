# Changing the server's settings

This is the plain guide to **Server admin**, the pages where you turn features on and off for the
whole server. You don't need to edit a file for most of it. The full list of settings, with their
technical names, is in the [configuration reference](configuration.md).

## Who can change them

Only the server's **operator**: an admin of the workspace that was made when the server was first set
up. Nobody else sees these pages. An admin of another workspace doesn't, and neither does an agent.

## Show your own name and icon

In **Server admin → Accounts and sign-in → Name and icon**, enter a name, choose a square
PNG, or do both. Press **Save**. The name and icon are public to anyone who can reach
the sign-in page. They apply to every workspace on this server. Your page updates at
once and other people see the change when they reload.

Use one line of up to 64 characters. The PNG can be up to 1024 pixels on each side and
1 MiB. The server keeps only two resized copies. The smaller one appears in the browser
tab. **Restore taskto.ai** resets both the name and icon immediately.

## Change a setting

1. Open **Server admin** and pick a page: *Address and email*, *Accounts and sign-in*, *Storage and
   retention*, *Network access* or *AI and voice*, which has the tabs *Agents and tools* and *Voice*.
   **Find a setting** searches all of them by name.
2. Press **Edit** beside the setting.
3. Choose the new value and press **Save**.

Each setting shows its name, its value now and what needs your attention. A **restart** icon means a change
needs a restart; without it, a change applies at once. A **lock** means the value is
[fixed where the server is started](#fixed-where-the-server-is-started). The **info button** beside the name
says what the setting is for, its default, and its variable name, flag and config-file key, for whoever runs
the machine. Rest the mouse on it, or click or tap it. The info button beside the page's title explains the icons.

Settings that affect safety also ask for your password. If a change would remove something or lock
people out, the page says so first and waits for your answer. A value the server can't use is refused
and nothing changes.

**Use the default** in the same place undoes your choice.

After you save, the page tells you one of two things:

- **"Saved. It is in use now."** You are done.
- **"Restart the server to finish."** The change is saved, but the server only starts using it after a
  restart. Press **Restart now**, or **Later** to finish at a quieter time. You can change several
  settings first and restart once.

## Restart from the page

**Restart now** lists the changes that will be put to use and asks you to confirm. Then:

- **taskto.ai is unavailable to everyone**, usually for less than a minute. It can take longer when a
  lot is running, because the server finishes what it can before it stops.
- **Nobody is signed out**, and saved work is kept.
- **Agents that are writing a reply pause**, and normally continue after the restart. The page says how many
  there are. Now and then a coding agent can't pick up where it was; the conversation then says so and
  you send the message again.

Keep the page open. It says "The server is back" only once the restarted server answers, and it names
any change that still waits.

Before it stops, the server checks that it can start again. If it can't, it **keeps running** and the
page gives the reason:

| The page says | What to do |
|---|---|
| The settings on the host have a mistake | Someone edited the server's own files. The server's log names the line to fix. Fix it, then try again. |
| The host's settings now name another address or data folder | The page couldn't follow the server there. Restart it [where it runs](install.md#restarting-the-server). |
| The program file can't be found or started | Restart it [where it runs](install.md#restarting-the-server). |
| The server already restarted, or is restarting now | Nothing. Another operator was faster. |

If the page says it is taking longer than usual, it keeps checking. After a few more minutes, look at
the server's log. With Docker Compose, run this in the folder with `compose.yaml`:

```sh
docker compose ps
docker compose logs --tail 50 taskto
```

## "Fixed where the server is started"

Some values are chosen where the server is started, usually in a file named `.env`. The page marks
those with a lock, **Fixed where the server is started**, and has no Edit button for them, because the host always
wins. The setting's info button names the exact line.

Most of them can be managed from the page instead. If they only say to change the setting where the
server is started, it [stays on the host](#what-stays-on-the-host) and these steps don't apply to it.

Before you start: if someone saved a value for this setting on the page earlier, that value takes effect
as soon as the server starts in step 3. For example, Paired computers may turn on. If nobody did, the
setting goes back to its default.

With Docker Compose:

1. On the machine that runs taskto.ai, open the folder with `compose.yaml`.
2. Open `.env` in a text editor and delete the line with that name, for example
   `TASKTO_PAIRED_COMPUTERS=true`.
3. Run `docker compose up -d taskto`.
4. Reload the page. The setting now has an **Edit** button. Check that its value is what you want.

## Turn on common features

| You want | Where |
|---|---|
| Emails for invitations and forgotten passwords | *Address and email*: the public address, then the SMTP server and its password from your email provider. **Send a test email** checks it. |
| Sign in with Google or another provider | *Accounts and sign-in*: **Sign-in providers** ([what to enter](sso.md)). |
| Sign-ins only at the server's own address | *Accounts and sign-in*: **Sign-ins at any other address**, after adding the names you want to keep to **Other addresses people may sign in at** ([how to](install.md#the-addresses-people-sign-in-at)). |
| Members connect their own computers | *AI and voice → Agents and tools*: **Paired computers**. |
| Members open a terminal on their own computer | *AI and voice → Agents and tools*: **Terminals on computers**. Turn on Paired computers first. |
| Speak instead of type | *AI and voice → Voice*: pick a speech model. The page shows how large the download is. |
| Limit how much people can store | *Storage and retention*: the storage quotas. |
| Coding agents such as Claude Code or Codex on the server | *AI and voice → Agents and tools*: **CLI workers**, after [one step on the host](#coding-agents-and-terminals). |
| Members open a shell in their workspace | *AI and voice → Agents and tools*: **Desktop terminals**. Turn on CLI workers first. |
| Send audit events to a log collector | *Storage and retention*: **Audit events on standard output**. |
| A browser for the agent | *AI and voice → Agents and tools*: **Agent browser**. It needs the CLI workers below. |

### Coding agents and terminals

These run in two containers of their own. A server installed with the
[step-by-step install](../deploy/INSTALL.md) already has both, and they are plain switches there.

Otherwise the page says **Not installed**, and starting them takes one visit to the host. The page can't
do it, because taskto.ai has no control over Docker on your machine, and that keeps your machine safe.

**CLI workers** (coding agents), in the folder with `compose.yaml`:

1. Add the firewall rules that keep the worker away from your home or office network:

   ```sh
   sudo deploy/worker-firewall.sh add
   ```

2. Start the containers, the terminals' one included:

   ```sh
   docker compose --profile cli up -d
   ```

   If you built taskto.ai from its source code, add `--build` at the end.

3. On the page, press **Check again**, then **Edit**, choose the worker container and save. Restart when
   the page asks.

**Desktop terminals** need the CLI workers to be on, and a Linux machine. Their container came with the
CLI workers' one, so press **Edit** and turn them on. If the page still says **Not installed**:

- a server that updates itself starts the container at its next update: *Updates and backups*;
- on another one, run the command in step 2 again;
- if the container runs and the page still says so, this machine can't isolate a terminal well enough.
  `docker compose --profile cli logs terminal-worker` [says why](cli-workers.md#isolated-terminal-worker).

After that, both are switches like any other. Turning one off leaves its container running and unused. If
a container stops while its switch is on, the page says **Not running**.

If the page still has no Edit button, the value is fixed in `.env`: see
["Fixed where the server is started"](#fixed-where-the-server-is-started).

The firewall rules are needed again after each reboot of the machine; the
[install guide](install.md#cli-workers) shows how to make that automatic, and how much memory the
worker needs.

## What stays on the host

A few settings can't be changed from the page:

- the address the server listens on and the folder with its data: a mistake would leave you with no page
  to fix it on;
- terminals that run as the server itself (**Local terminals**): such a shell can read the server's keys
  and database, so the decision belongs to whoever controls the machine;
- switches that weaken safety for development;
- files the server reads from the machine, such as a sign-in providers file.

They are on the page **Installation**, to read. Each one's info button says what to change and where.
