# A terminal on a paired computer and in local mode

> **Status: decided, being built** in the order of the [build steps](#build-steps). Built so far:
> the sign-in help (step 1), the shell engine (step 2), for a paired computer its own side
> ([below](#the-computers-side-as-built), step 3), the server's side (step 4), the web app
> ([below](#the-web-app-as-built), step 5) and the [sign-in terminal](#when-a-sign-in-fails) (step 6),
> [local mode](#local-mode) (step 7) and [Windows in user mode](#windows-as-built) (step 8). The owner's choices are at the end
> ([Decided by the owner](#decided-by-the-owner)). What existed before is the
> [isolated terminal worker](cli-workers.md#isolated-terminal-worker): an offline shell in a
> container, which this note leaves as it is.

A person wants a shell on their own computer from the desk, in a folder they choose, and wants to
sign in to a coding CLI from it when the normal sign-in fails. This note says who may open one, what
limits it and what does not, where sign-ins live, and what to do when one fails.

## The design in short

- **It is the person's terminal, never the agent's.** No tool opens, reads or types into it.
- **A new kind of access, off in three places:** the server's operator, the computer's own
  settings, and the person in Settings with their password. All three must be on.
- **The folder is where the shell starts. It is not a wall.** The shell can go anywhere the person's
  account can. The screen says so.
- **Sign-ins stay where they are:** in the node's own folder for that CLI account, written by the
  CLI. taskto keeps no copy.
- **A failed sign-in has a way forward that needs no shell:** `taskto node login`, typed on the
  computer itself. It changes no rule, so it is built first.
- **It never moves.** A terminal is opened on one named computer. If that computer is away, the
  answer is "offline", never a shell somewhere else.

## Why today's terminal is a container only

`OpenTerminal` (`internal/cliworker/terminal.go`) refuses unless the worker isolates accounts, and
refuses a node and the unsafe override by name. `config.Validate` refuses `-terminals` without
`-cli-workers container`. The reason is in [cli-workers.md](cli-workers.md#isolated-terminal-worker):
a CLI turn runs programs as the account's Unix user, so a shell under that user could be reached by
a turn, with its PTY and what is typed in it. The container answers with a new Unix user per shell,
Landlock, a temporary home and no network.

None of that exists on a person's own computer. There is one OS user, and the shell is useful only
because it has that user's files and network. So this design does not claim the container's
isolation. It limits **who can open the shell, for how long, and how it ends**.

## Who may open one, and every switch

| Switch | Who sets it | Default | Reuses |
|---|---|---|---|
| `-paired-computers` | the operator | off | exists |
| `-computer-terminals` (new) | the operator, in Server admin or on the host; used from the next start | off | a setting in `internal/config`, like `-terminals` |
| The workspace's `nodes` setting | an admin | `allowed` | exists. `off` drops the workspace from every computer; a computer with no workspace left has no tunnel, so no terminal |
| `terminal` in `node.json` (new), by `taskto node terminal on` or `off` | the person, **on the computer** | off | the strict sections of `internal/nodes/node_config.go`. The server can read it and never set it |
| **Terminal** on the computer in Settings (new) | the person, with their password and second step | off | `auth.Service.Reauthenticate`, as for a shared folder (`internal/nodes/folders.go`) |

Only the computer's owner can open one, with a browser session. Access tokens are refused, as the
current routes do (`internal/cliaccounts/terminals.go`). An admin or the operator can't open a
terminal on someone else's computer: it is `404`, as for every `/api/me/nodes` route.

There is no separate workspace switch. The shell carries no workspace data of its own, and an admin
who doesn't want computers already has `nodes: off`.

| Where | Offered |
|---|---|
| Paired computer, user mode, Linux and macOS | yes |
| Paired computer, user mode, Windows | yes ([as built](#windows-as-built)) |
| Paired computer, protected install, Linux and macOS | yes. The shell runs in the node's half, as the person, never in the gate or the supervisor |
| Paired computer, protected install, Windows | no. That install runs no agent or CLI yet ([paired-computers-windows.md](paired-computers-windows.md#before-the-protected-install-runs-a-cli)) |
| Server in `local` mode | only as [below](#local-mode) |
| Server in `local-unsafe` mode | never |
| Server in `container` mode | the existing offline terminal, unchanged |

### Why the switch on the computer matters

Pairing already means "trusting the server's operator with a shell on it"
([Trust model](paired-computers.md#trust-model)): a hostile server can send a background job, and the
computer runs its command without asking there. A stolen web session can do less today: it can only
work through an agent, a turn and its questions. A terminal would let that session type straight into
a shell. A setting that only the server holds is no defence against the server, so the one that
counts for terminals is on the computer. It does not limit background jobs. Like `--allow-unprompted`, it protects against a
**remote** adversary. A program already running as the person can change it.

## What a chosen folder limits, honestly

The server never sends a path. The person picks from:

- the folders the computer lists (`taskto node folder add`), named by id. The node opens the folder
  and checks it with `nodefolders.Guard.Admit` on every open. Listing a folder doesn't share it with
  the agent, and opening a terminal in it doesn't either;
- `home`, a fixed word for the account's home folder. `Guard` refuses home as a **shared** folder
  because it holds the node's state. As a starting place it gives nothing the shell doesn't have.

The node hands the opened directory to the helper, which enters it by descriptor, as a turn's
working folder is entered today. A folder that is gone or swapped is refused with `folder_gone`. It
never starts somewhere else instead.

**After that, `cd ..` works.** `os.Root` and `Guard` check requests that go through taskto's code. A
shell opens files itself, so they don't apply to it.

| | What really confines | What does not |
|---|---|---|
| Linux, user mode | The account's own file permissions. `no_new_privs`, set before the shell starts, so `sudo` and other setuid programs gain nothing | The folder. The node's program and credential file, which are the person's |
| Linux, protected | The same, and the gate's separate account keeps the node's credential out of reach | The folder |
| macOS, user mode | The account's permissions. macOS may ask before Documents, Desktop or Downloads are read, for the node program as a whole | The folder. There is no `no_new_privs`: `sudo` works if the person types their password |
| macOS, protected | The same, and the gate's account protects the credential | The folder, and `sudo` as above |
| Windows, user mode | The account's access lists; the restricted token of `internal/winproc`, with Administrators disabled and every privilege but one removed; a job object that ends every process | The folder. The job limits processes, not files. A program can ask for Windows' own elevation prompt, as anywhere in the session |
| Server container (today) | Its own Unix user, Landlock, a temporary home, no network | Nothing is claimed beyond [its note](cli-workers.md#isolated-terminal-worker) |

**Why not confine it to the folder anyway.** Landlock could do much of it on Linux, but the shell
would still be the person's own OS user: unless every Unix socket is closed off too, it can ask the
person's service manager to start a program outside the sandbox. It would also break what people open
a terminal for (`git` with their settings, language tools, a CLI's sign-in). macOS has only
`sandbox-exec`, which Apple marks as deprecated, and Windows would need an app container that most
developer tools don't run in. A wall on one system of three, with a known way round, would be a
promise the screen can't keep. What truly confines is another OS user or a machine of its own, which
is the container terminal.

The text on the screen: *"This terminal starts in {folder}. It can reach everything your account can
on {computer}."*

## Secrets and sign-ins

**The environment is built from nothing** by the node, from its own values: `HOME`, `USER`,
`LOGNAME`, `SHELL`, `PATH`, `LANG`, `TERM` and `TMPDIR`. The shell is the account's own from the
system's user database, started as a login shell, so the person's own profile runs. The server sends
a size, a folder id and nothing else that reaches the process: no program, argument, variable or
path. Descriptors are closed with the helper's sweep (`closeInheritedOnExec`). On Windows the environment is
the one Windows makes for the account, and the shell is [one of three](#windows-as-built).

| Data | Where it is | Can the shell read it? |
|---|---|---|
| `server.key`, provider keys, shared accounts' keys, sessions | the server only; never sent to a node | No |
| A turn's tools token | the node process's memory, for that turn | Not in its environment, files or command line. In user mode a process of the same account may be able to read the node's memory, as [already said](paired-computers-user-mode.md#what-is-weaker-than-the-protected-install) |
| The computer's own credential | user mode: a file of the person's; protected: the gate's account | **User mode: yes**, like every program of theirs today. Protected: no |
| The CLIs' sign-ins for taskto | `<state>/cli/…`, one config folder per account; Claude Code on macOS uses the Keychain | Yes. They are the person's own |
| The person's everyday `~/.claude`, `~/.codex`, `~/.grok` | their home | Yes. taskto still never reads or copies them |

**What passes through the server.** Every key typed and every byte shown crosses the server's
memory, a password typed at a prompt included. It is never logged, stored or audited. The consent
text says so, and advises not to type passwords for other services there.

**The ordinary shell and the sign-ins are apart.** In the ordinary shell, `claude` uses the person's
everyday sign-in, since no CLI variable is set. Only the [sign-in terminal](#when-a-sign-in-fails)
points a CLI at taskto's own config folder. This keeps the present answer to the open question about
[reusing everyday logins](paired-computers.md#open-questions-for-the-owner).

## When a sign-in fails

A sign-in (`internal/cliworker/login.go`) can end `failed` or `expired`, and trying again can fail the
same way. All of these are built, on Linux and macOS
([Signing in on the computer itself](paired-computers.md#signing-in-on-the-computer-itself)); on
Windows points 3 and 4 are not. The ways forward, in order:

1. **Say why.** A closed `reason`, translated by the web app: `not_started`, `link_not_recognised`,
   `cli_refused`, `expired`, `not_signed_in` (the CLI finished but its status says no),
   `status_unreadable`. Never the CLI's own output. A computer that is offline answers with the
   error `cli_node_offline` instead, which has its own text.
2. **Try again**, as now: a new attempt, with late answers to the old one refused.
3. **Sign in on the computer.** Settings shows one command to copy:
   `taskto node login <claude|codex|grok> [--account <n>]`. Run in the computer's own terminal app,
   it starts that CLI's own login in taskto's config folder for the account. Nothing crosses the
   server, no taskto terminal has to be on, and a new link address or an extra question doesn't
   matter, because the person sees the CLI itself.
4. **Sign in in a terminal**, for a person away from the keyboard, when terminals are on for that
   computer. The failed screen opens a terminal that runs the same fixed command in place of a shell and
   ends with it. The server sends the CLI's name and the account number, both from closed lists. It
   needs the same switches as the shell.
5. **taskto checks.** After 3 or 4 the server asks the CLI's own status (`GET /status/{user}/{cli}`)
   when the person presses **Check again** or the terminal ends. Only that answer marks the account
   connected, never the exit of the command. A turn that was waiting (`POST /cli/wait`) goes on.
   A first sign-in finished this way is saved by that check, on the computer the person chose.
6. **Or use another account.** The screen lists the person's other connected accounts and, where the
   workspace allows it, a shared one. The person chooses. Nothing moves by itself unless they turned
   [automatic switching](account-switching.md#automatic-switching) on.

Two sign-ins of one account can't overlap: the worker and the command take the same per-account lock
in the node's state, and the second says one is in progress. The command finds the config folder
from the account the computer is paired with, and on a computer that has not stored one yet it says
to connect it first.

taskto never suggests `claude setup-token`, pasting a token into a chat or a form, or copying a
credentials file between folders. The rule in [cli-workers.md](cli-workers.md#logins) stays: "Only
the CLI's own interactive login is used, never a command that prints a token for us to read off the
screen".

For an account that runs **on the server** in container mode, only steps 1, 2 and 6 apply. The
container's terminal is offline and stays so. In [local mode](#local-mode) the command of step 3 is
`taskto cli-login`, and there is no step 4: the failed screen offers a terminal only for an account
on a paired computer.

## Only the person, not the agent

The default is **only the person**, and no setting changes it.

- No entry in `tools.json`, no MCP tool, no route on the sidecar's or the CLIs' socket. The routes
  take a browser session and nothing else.
- Terminal output is never put into a conversation. A person can copy text themselves.
- An agent that needs a long command on a computer has [background
  jobs](agent-tools.md#background-jobs-on-a-computer), where the owner allows the exact command.

**What this does not stop.** On a paired computer the agent's CLI and the shell are the same OS user.
A command the person allowed could look for the shell's process or terminal device and interfere with
it. That is the reason the container uses separate users, and it can't be closed here. It gives such
a command nothing it lacked, since it already runs as the person, except what is typed while it runs.
The agent's browser is a second path: if the person signed in to taskto in it, the agent could open
the page. The password at the first terminal of a login is what stands in that way.

## Transport

**Browser to server.** `POST /api/me/nodes/{node}/terminals` opens (CSRF guard, the audit event, and
the password when this login hasn't given it for this computer), and
a same-origin WebSocket, `GET …/terminals/{id}/live`, only attaches. The frames are today's:
`ready`, `output` with an absolute byte offset, `ended` with a closed reason, `gone`; `attach`, `input`,
`resize`, `close`. A limit or an unavailable computer is a coded refusal of the `POST`, since attaching opens nothing. The web side reuses `web/src/desk/TerminalScreen.tsx`.

**Server to computer.** New routes on the node's closed worker API, behind the paired user and
identity like the others:

| Route | |
|---|---|
| `GET /terminals` | whether the computer's switch is on, and the open terminals (id, kind, age) |
| `POST /terminals` | `{user, kind, folder, cli, slot, cols, rows}`; `kind` is `shell` or `sign_in` |
| `GET /terminals/{id}/output?after=` | up to 32 KiB from an absolute offset; waits up to 25 seconds |
| `POST /terminals/{id}/input` | up to 32 KiB with a sequence number, so a repeat after a lost reply types nothing twice |
| `POST /terminals/{id}/resize`, `POST /terminals/{id}/close` | |
| `GET /terminals` | whether terminals are on at the computer, and the open ones (id, kind, age), so the server can close one it doesn't know |
| `POST /terminals/{id}/renew` | keeps the lease while no page reads the output |

They are short requests, like a turn's events, not one long stream. So the server can check access
before each one, as `checkedTransport` does for the browser. The server is still the only side that
starts a request on the tunnel.

- **Back-pressure.** The server asks for output only when the browser took the last piece, so a
  runaway `yes` can't crowd out turns on the shared tunnel. The node keeps the last 256 KiB
  (the ring in `terminal.go`) and a slow reader sees a marked gap. One input request is in flight
  per terminal, which keeps input far from the link's queue, 256 KiB in older nodes.
- **Resize.** 1 to 1000 columns and rows, and the five-second hold of `holdSize`.
- **Reconnect.** Closing the page detaches. The same login can attach again and replays from its last
  byte. Another login of the same person can't, as today.
- **A lease.** The node ends a shell that the server hasn't asked about for **2 minutes**. The
  server asks even while no page is open. One rule thus covers a lost tunnel, a restarted server and
  a server that hangs. It is shorter than a turn's grace because a logout can't be heard while the
  tunnel is down, and it counts wall time, so a longer sleep ends the shell.
- **Limits.** Idle 30 minutes since the last input (today's), 8 hours in all, 4 terminals per
  computer and 8 per person.

**What ends a shell:**

| Event | How, and how fast |
|---|---|
| Logout, session expired or revoked | `auth.WatchSession` cancels, the server sends `close`: about a second. With the tunnel down, the lease: 2 minutes at most |
| Computer removed in Settings | the `stop` frame, at once. An offline computer: the lease |
| Account disabled or deletion requested | the session ends as above, and the tunnel closes (`OnAccountEnded`) |
| Last workspace taken from the computer | the no-grant frame, at once |
| Terminal turned off in Settings | the server closes the shells before it answers; if the computer doesn't confirm, the lease |
| Terminal turned off on the computer | the node ends them itself: `node.json` is read again on every request and at least every few seconds while a shell runs |
| The node stops or restarts | its shells end; the start sweep removes what is left |

**Ending means everything it started**, by the means of [background
jobs](paired-computers-user-mode.md#background-jobs-on-the-node), and a little more. A helper process
stays the shell's parent. It sends a hangup, waits up to a second, then kills the shell's session and
every descendant. Each program gets the hangup before the ones it started, whatever order the system
lists them in (macOS lists the newest first): a script that saves its work at a hangup would otherwise
see the program it waits for end first, and could finish before it was told. On Linux the helper also adopts programs that left their session and lost their
parent, and the control group is killed too where there is a user service manager; without one the
terminal still opens. On Windows it is a [kill-on-close job](#windows-as-built), with no helper. If the node dies, the helper sees its
socket close and does the same; on Windows, the job closes with the node. The container's `kill(-1)` can't be used: it would end everything the
person is running.

**The last output is kept.** On macOS, whoever closes a terminal's device last waits about 0.6 seconds
for its output to be read, and then the system throws the rest away. A program that printed and exited
while its terminal was still opening left that close to the node itself, before it had begun to read:
the opening stalled and the output was lost. A sign-in that fails at once is such a program. The helper
therefore holds the device open until the program and everything it started have ended, and lets go of
it first when the terminal is ended from outside, where nobody reads the rest. Linux keeps the
output without this, so there the helper closes the device as soon as the shell has it.

What can survive:

| System | Survives |
|---|---|
| Linux | a program started through another service: `systemd-run --user`, cron, Docker |
| Linux without a user service manager | also a program that detached itself, if the helper is killed before the terminal ends |
| macOS | a program that left its session and whose parent has gone, and a program running as root through `sudo` |
| Windows | a program another part of Windows started when asked: Task Scheduler, WMI (`Win32_Process.Create`), a service, or one the person let through the elevation prompt |

**Never root.** The node refuses root and a passwordless `sudo` or `doas` at start
(`internal/privcheck`), but for exact `sudo` rules the person
[accepted at the computer](desktop-app.md#restricted-mode), which a terminal doesn't need to ask about: the person types there. The helper checks the user again before it starts the shell and sets
`no_new_privs` on Linux. There is no override. On macOS, a person who types their password at `sudo`
gets root in that shell. taskto can't prevent that, and the consent text there says so. A person in a
group that amounts to root, such as Docker's, has that power in the shell too. On Windows a node that
runs elevated doesn't start, and the engine checks its own token and the elevation policy again before
every shell: it answers `403 root` and opens nothing.

### The computer's side, as built

`internal/nodeterminals` has the routes and the lease, and `internal/nodes/node_terminals.go`
connects them to the node: in both installs on Linux and macOS, and in user mode on Windows.

**The switch.** `taskto node terminal on`, `off` or `status`, typed on the computer. The node reads
`node.json` again on every request and every 2 seconds while a shell runs. With the switch off, or
a file it can't read, it ends every open shell and then answers `403 terminals_off` on every route
except the list, which says `"on": false`. No route sets the switch.

**One pairing.** The person allows a shell to one server, so a new pairing always starts with
terminals off, even with the same server and account. `taskto node unpair` and
`taskto node uninstall` in user mode switch them off, and so does `taskto node pair`. A computer
removed in Settings has to be unpaired before it can pair again. The protected install's root
commands don't write the person's files, so there the node does it: the gate sends it a mark of the
pairing (a SHA-256 of the credential, never the credential) with the paired account. When the mark is
not the one in the state directory's `pairing` file, the node switches terminals off, then saves the
mark, and only then serves the routes. If it can't, it runs without terminals. In the protected
install, turn terminals on after the paired computer has connected once: before that, the first
connection switches them off again.

**Answers.** Every refusal has a closed `code`:

| Status | Codes |
|---|---|
| 400 | `invalid`: another person, an unknown field, a path as folder, an unknown kind, a bad size or number, a sign-in of an unknown CLI or account number or with a folder other than `home` |
| 403 | `terminals_off`, `root` |
| 404 | `not_found`, `folder_gone` |
| 409 | `sequence` (with the last number taken), `cursor`, `limit`, `closed`, `busy` (an update is being installed) |
| 410 | `ended`, with the reason: `closed`, `exited`, `idle`, `expired` (8 hours), `lost` (its helper died), `lease`, `off`, `no_grant`, `removed` |
| 500 | `not_started`, `failed` |
| 501 | `unsupported`; `kind_unsupported`: a sign-in on Windows, or with a program from before the sign-in terminal |

A shell that exited by itself still gives its last output before the `410`. One that was ended does
not. An ended terminal is kept for a minute at most; then its id is `404`. A node from before this
step, a protected install on Windows, and one whose terminals could not start answer `404` on the list
too.

**A sign-in** (`"kind": "sign_in"`, with `cli` and `slot`, a number from 1 to 9) runs the node's own
program as `taskto node login <cli> --account <slot>` where a shell would run. `shellterm.SignIn` is the
only way to make that command, from its own closed list, and the engine writes its arguments. The
environment, limits, record and ending are a shell's. Not [on Windows](#windows-as-built).

**The lease** is renewed by every request that names the terminal, never by the list. **Input**
numbers start at 1. The same number with the same bytes is answered as the first time and types
nothing; other bytes, or a skipped number, are refused with `sequence`. `taken` says how many bytes the
shell took: when a program doesn't read, it is fewer than were sent, and the server sends the rest
under the next number. A lease that ran out is never revived by a late request.

**The start sweep.** While a shell runs, `<state>/terminals/` holds a small record: process numbers
with their start times, the control group and the boot. It has no folder, name or content. When the
node starts it ends what such a record still names, and never a process that only got the same number. On
Windows the record holds nothing: its name is the job's.

**Updates and sleep.** The node counts an open shell like a running turn, so it does not replace
itself under one. A shell does not keep the computer awake.

**Going back to an older program.** A program from before this step refuses a `node.json` with a
`terminal` section, and the node then stays offline. The section is there only while the switch is on:
`off` removes it and leaves the file as an older program reads it. So run `taskto node terminal off`
before going back. After the fact, run it with the newer program (`taskto.previous` or a download), or
delete the `terminal` section by hand. The updater never goes back to an older version by itself.

**How typing feels.** Measured on the link between the server and the computer, with a delay added in
each direction and 60 keys, one every 200 ms. The way from the browser to the server comes on top.

| Round trip | One key, echoed | Steady typing: median, 95% | Output of a flood |
|---|---|---|---|
| 2 ms | 3 ms | 3 ms, 3 ms | 6 MiB/s |
| 100 ms | 102 ms | 102 ms, 103 ms | 290 KiB/s |
| 1 s | 1.0 s | 1.6 s, 2.0 s | 31 KiB/s |

A lone key costs one round trip, because a request for output is already waiting on the computer.
With one input request in flight, keys typed meanwhile go together in the next one, so on a slow link
steady typing waits up to one round trip more: at 1 s, 60 keys took 13 requests. That is usable for a
command, and tiring for an editor.

### Windows, as built

Only in user mode, for `taskto node install` or `taskto node serve` run as the person. Windows 10 22H2,
Windows 11 or Windows Server 2022. The routes, switch, pairing rule, lease and limits are the ones
above. What differs:

**The shell** is one of three, chosen on the computer: `taskto node terminal on` opens Windows
PowerShell, `on pwsh` PowerShell 7 and `on cmd` the command prompt. `status` says which. The choice is
`shell` in the `terminal` section of `node.json`, read at every open, and `off` or a new pairing
forgets it. The server can't name, see or change it. The program's path comes from Windows itself: the
system folder, or `Program Files\PowerShell\7`. A program that anybody but Windows or an administrator
can write, or that is behind a link, is refused, so a PowerShell 7 from the Microsoft Store or in the
person's own folder doesn't count.

**The environment** is what Windows makes for the account from its own settings. Nothing of the
node's environment is in it.

**The token** is a restricted copy of the person's: Administrators is there only to deny, and no privilege
is left but the one to pass through folders.

**The job.** The shell is in a job from its creation, so nothing it starts is outside, not even for a
moment. Leaving the job is refused, and it ends every process when its last handle closes. The node holds
that handle, so a node that is killed ends its shells with it. The job has a name with the terminal's id,
and only the person may open it, to look or to end it, never to loosen it. A name that is already taken
is refused. If the shell can't be put in its job, no terminal opens.

**The start sweep** opens a job by that name and ends it. That matters only when another program kept
the job open. There are no process numbers in the record, so a reused number can't be hit.

**The folder** is checked as on the other systems, and held for five seconds while the shell starts, so
it can't be moved or swapped meanwhile. It must be on a drive of the computer: a network path is
`folder_gone`.

**The console** is a ConPTY over two pipes with random names that only the person may open. Ctrl+C reaches
the program in the shell.

**A sign-in** can't be opened: `taskto node login` doesn't exist on Windows. The engine itself refuses the
command before it opens anything, the route answers `kind_unsupported`, and the web app doesn't offer it.

**The command the web app shows** for the computer's own switch is the full path of the installed program, written
for PowerShell, which it says.

**What the tests ran on.** The engine and node tests ran on Windows 11, as an ordinary user over SSH and
in a signed-in desktop session. The engine's also ran from an administrator's console: there the shell is
refused, and the tests go on with a token that has no administrator's rights. PowerShell 7 was a
stand-in: the command prompt's program under PowerShell's name and folder.

## What is recorded

With `audit.Record`, in the change's own transaction, with closed details:

| Event | Details |
|---|---|
| `node_terminal_changed` | `on` |
| `node_terminal_opened` | `kind`, and `cli` for a sign-in |
| `node_terminal_ended` | a closed reason, and whole minutes |

Never what was typed or shown, a folder's name or path, a link, a code or the shell's name. The event
of an opening is written before the request leaves for the computer, so a shell can't exist without
one. Settings → Computers lists the open terminals with **End**. Today's container terminal records
no event; that is noted here and not changed by this design.

Nothing of a terminal's content is in the database. One table is new, `node_terminals`: which
computers have it on, and since when. It is dropped by triggers with the computer and with its last
workspace, as `node_folders` is, so access that comes back restores no switch. It gets its row in
[data-retention.md](data-retention.md).

## Local mode

In `local` mode the server and its one user share an OS account on one machine. A shell there can
read `server.key` and the database. That can't be avoided without a second OS user. The rule that
accepts it for CLIs is in [agent-safety.md](agent-safety.md#2-no-secrets-in-an-agents-environment):
"In `local` mode it can, which is why `local` is allowed only with one user."

A terminal adds a new way in: whoever has a web session gets that shell from anywhere the server can
be reached. So the recommended form is only for the person sitting at that machine:

- `-local-terminals`, off by default, and refused at start unless `-cli-workers` is `local`, the
  server listens on a loopback address, no public URL is set and the unsafe override is off;
- the request's `Host` must be a loopback name or address, besides the same-origin check, so a proxy
  or a rebound name is refused;
- exactly one user, checked on every request, as for local turns. A second account ends the shells;
- the password, limits, environment, ending and audit of this note. The folders come from a list in
  the server's own configuration, plus `home`;
- the secrets are kept out of the environment and the command line. They are **not** kept out of
  reach as files, and the screen says so.

Built as described in [cli-workers.md](cli-workers.md#terminals-in-local-mode). `-cli-workers local`
has to be set by name: the default that works out to `local` isn't enough.

Plan B in local mode is `taskto cli-login <cli>`, the counterpart of `taskto node login`, built as
described in [cli-workers.md](cli-workers.md#signing-in-from-the-command-line-in-local-mode).

## Which rules and decisions this changes

| Today, quoted | With this design |
|---|---|
| "No local, unsafe or paired worker fallback is available." ([cli-workers.md](cli-workers.md#isolated-terminal-worker)) | Still true as a **fallback**: nothing falls back. Paired and local terminals become separate choices. "Unsafe" stays refused |
| A computer may not "Run any program the server names for a turn", with background jobs as "The one exception" ([paired-computers.md](paired-computers.md#what-a-paired-computer-may-and-may-not-do)) | **A second exception.** The server still names no program or path, but it carries keystrokes to a shell |
| Kept out: "a command of the server's own choosing", with `POST /jobs` as "The one route that takes a command" ([user mode, kept out](paired-computers-user-mode.md#what-is-kept-out)) | **Changed where the switch is on:** the terminal's input is a second such route |
| A stolen web session alone cannot "start a job except through an agent's `start_job` call" ([Threat model](paired-computers.md#threat-model)) | **No longer true for a computer with the switch on.** There the session, with the password, can type commands itself. It stays true for every other |
| `config.Validate`, `TestTerminalNeverStartsOnLocalWorker`, `TestTerminalDisabledWithoutContainerOptIn` | Kept for `-terminals`. The new switches have their own checks and tests |

The rules of AGENTS.md are kept: agents get no new power, their permission questions are untouched,
nothing runs as root by taskto's doing, and state changes are POSTs.

**The alternative that changes none of these:** build only steps 1 and 2 of the plan B, and
`taskto node login`. The person signs in on the computer itself, and no shell crosses the server.

## Tests that prove each rule

Each fails when its guard is removed.

| Rule | Test |
|---|---|
| Another person can't list, open, attach to, type into or end a terminal | two users on one server, every route: `404`, and the node saw no request |
| Another login of the same person can't attach | attach with a second session: `gone` |
| No access token, no other origin | a bearer token and a foreign `Origin` are refused, and nothing is dialled |
| Each switch counts by itself | each of the five off in turn: refused. The computer's own is also refused **by the node** when the server asks anyway |
| Never another machine | the computer offline, removed or without the feature: a coded refusal, and neither the server nor a second computer gets a request |
| The server sends no path, program or variable | an unknown field, a path as folder, an unknown `cli`: refused by the node |
| The environment is closed | the exact list, with secrets planted in the node's own environment |
| Never root | started as root: refused. On Linux `NoNewPrivs` is 1 in the shell |
| It ends | one test per row of the table of endings, with a fake clock for the lease, idle and total limits; a child that called `setsid` is gone too, on Linux with a scope and on Windows |
| Nothing typed or shown is kept | a marker typed and printed is in no log, table, audit row or file of the node's state |
| No agent path | no tool or socket names a terminal, by a scan of `tools.json` and the routes |
| The folder text is true | `cd ..` leaves the folder: a test that documents the limit |

## Build steps

Each is one pull request, in order, with its documentation. Step 1 stands alone. The others
build on step 2.

1. **Plan B without a terminal (built, the command on Linux and macOS only).** The closed sign-in reasons, `taskto node login`, the per-account
   lock, **Check again** and the other accounts on the failed screen.
   *Accepted when* a sign-in that fails in the web app is finished on the computer and a waiting turn
   goes on.
   *Tests:* each reason; a first sign-in finished on the computer appears as connected; two
   overlapping sign-ins; a finished command with a status of "no" stays
   disconnected; the command refuses root and an unknown CLI; an older computer that knows no reasons
   still works (a separate route, since the replies are parsed strictly, as `/grace` was).
2. **The shell engine, no routes.** *Built.* A package with the PTY, ring, limits, closed environment, folder
   by descriptor and the ending of the process tree, on Linux and macOS, sharing the ring and resize
   code with `internal/cliworker/terminal.go`.
   *Accepted when* the container terminal's tests pass unchanged and nothing can reach the new code.
   *Tests:* environment, root, descendants, idle, total, folder swapped.
3. **The computer's side.** *Built*, as [described above](#the-computers-side-as-built). `taskto node terminal on|off|status`, the `terminal` section, the
   `/terminals` routes, the lease, a doctor line.
   *Accepted when* a test server drives a shell through a real tunnel, and `off` ends it.
   *Tests:* the node's refusals, the lease, the stop and no-grant frames, a repeated input, a `yes`
   running beside a turn. A program from before this step refuses a `node.json` with the new
   section; the step says how a rollback is handled.
4. **The server's side** (built). `-computer-terminals`, the migration, the switch with the password, open,
   attach and end, the audit events.
   *Accepted when* the cross-user, switch and ending tests above pass against a fake computer.
5. **The web app** (built, [below](#the-web-app-as-built)). The switch and its consent in Settings →
   Your computers, the computer and folder
   choice in the desk's terminal menu, the line that says what the shell reaches, the open terminals.
   *Accepted when* the flow passes in `make web-e2e` against a real node, in both languages.
6. **The sign-in terminal** (built, [above](#when-a-sign-in-fails)). `kind: sign_in`, offered on the failed screen, with the status check at
   its end.
   *Accepted when* a fake CLI that asks an unexpected question is signed in from the desk.
   *Tests:* only the fixed command runs; it ends with the command; no shell is left.
7. **Local mode**, as [above](#local-mode). *Built*, with `taskto cli-login`.
   *Tests:* each start-up refusal, a non-loopback `Host`, a second user ending the shells.
8. **Windows, user mode** (built, as [described above](#windows-as-built)): ConPTY through `golang.org/x/sys/windows`, in the job and with the
   restricted token of `internal/winproc`.
   *Accepted when* the engine's tests pass on the Windows runner.

**Left out:** the agent using a terminal; confining a shell to a folder; the protected install on
Windows; a terminal for another person or shared to watch; recording or searching output; file
transfer (shared folders do that); shells that outlive the server or the login; network access or
sign-in in the container terminal; Antigravity and OpenCode, which don't run on computers.

## The web app, as built

**Settings → Your computers → Terminal** (`web/src/settings/ComputerTerminal.tsx`) shows both
switches. The computer's own is shown with the command that changes it there, and has no control. The command
names the program by its full path (`web/src/nodeCommand.ts`, shared with the sign-in help), and where
the system or the install isn't known it says that `taskto` stands for that computer's program. The
one in taskto.ai needs the password to turn on, under a notice that says what it means, and nothing to
turn off. The open terminals are listed with **End**, those of other logins too.

**On the desk**, the terminal menu offers a computer when the server allows terminals on computers. It
offers this login's own open ones to go back to. The dialog (`web/src/desk/ComputerTerminalDialog.tsx`)
takes a computer and a folder, says that the folder is only where the shell starts, and asks for the
password when the server says this login owes it. When a switch is off or the computer is away it names
that one thing and where to change it, opens nothing, and never picks another computer, not even when the chosen one leaves the list.

**The screen** is `web/src/desk/TerminalScreen.tsx`, the one the container's terminal uses. A caller
that gives it a `shell` (`DeskShell`: the id, the path to attach to, the name and the texts) gets a
terminal that is already open, and the screen only attaches. It knows nothing of computers, and
local mode gives it one too.

- The output is untrusted. It is drawn by xterm.js, never as HTML. A link in it opens nothing, and a
  request to write the clipboard or change the page's title does nothing.
- Nothing typed or shown is stored in the browser. The one thing remembered is whether the terminal is
  read aloud, a preference.
- A lost connection says that the terminal may still be running and offers **Reconnect** and **End terminal**, which resumes
  after the last byte. A gap is said, and so is each reason a terminal ended, in the person's language.
- **Ctrl+Shift+Enter** leaves the terminal for its buttons, since Tab belongs to the shell. On a touch
  screen a row of keys types Esc, Tab, Ctrl+C and the arrows.
- **End terminal** asks the server to end it, and the screen closes only when that worked.
- A change of login closes the screen, also when the same person signs in again in another tab.

## Decided by the owner

The owner answered on 2026-12-22.

1. **A full shell on a paired computer: yes, only where it was turned on at the computer itself.**
   Not from Settings alone: a hostile server could turn that on by itself. Not only a sign-in
   terminal, or none: a general terminal is what was asked for.
2. **Local mode: only from a browser on that same machine.** Not from anywhere the person can sign
   in: a stolen session would reach the master key. Leaving it out was not needed, since at that
   keyboard the shell gives nothing the person doesn't have.
3. **The password: at the first terminal after each sign-in to taskto, for each computer.** At every
   terminal is tiring for little more. Only when the feature is turned on would let any open session
   start a shell.
4. **The folder: where the shell starts, and the screen says it can go anywhere.** Trying to lock it
   on Linux only breaks many tools and stops no determined program. A shell only where it is truly
   locked in is today's container terminal.

## Not verified

- Whether each pinned CLI's sign-in works typed by a person in its config folder on each system, and
  whether Claude Code gives a separate Keychain item per config folder on macOS (already open in
  [cli-workers.md](cli-workers.md#open-questions)).
- On Windows: a real PowerShell 7, a program the person elevated from the shell, and Windows 10.
- How macOS words and remembers its folder questions for a shell started by the node.
- How the way from the browser to the server adds to the [measured delays](#the-computers-side-as-built).
