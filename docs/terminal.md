# A terminal on a paired computer and in local mode

> **Status: design, nothing here is built.** Four choices are the owner's
> ([Questions for the owner](#questions-for-the-owner)). The note is written with the recommended
> answer to each, and says what changes with another one. What exists today is the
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
| `-computer-terminals` (new) | the operator, at start only | off | a setting in `internal/config`, like `-terminals` |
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
| Paired computer, user mode, Windows | yes, in a later step (ConPTY) |
| Paired computer, protected install, Linux and macOS | yes. The shell runs in the node's half, as the person, never in the gate or the supervisor |
| Paired computer, protected install, Windows | no. That install runs no agent or CLI yet ([paired-computers-windows.md](paired-computers-windows.md#before-the-protected-install-runs-a-cli)) |
| Server in `local` mode | only as [below](#local-mode) (question 2) |
| Server in `local-unsafe` mode | never |
| Server in `container` mode | the existing offline terminal, unchanged |

### Why the switch on the computer matters

Pairing already means "trusting the server's operator with a shell on it, up to those bounds"
([Trust model](paired-computers.md#trust-model)). The bounds are a closed list of CLIs and their
permission questions. A terminal removes those bounds: a hostile server or a stolen web session
would type straight into a shell. A setting that only the server holds is no defence against the
server, so the one that counts is on the computer. Like `--allow-unprompted`, it protects against a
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
| Windows, user mode | The account's access lists; the restricted token of `internal/winproc`, with Administrators disabled; a job object that ends every process | The folder. The job limits processes, not files |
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
path. Descriptors are closed with the helper's sweep (`closeInheritedOnExec`).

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

Today a sign-in (`internal/cliworker/login.go`) ends `failed` or `expired`, and Settings offers
**Try again**. On a computer the message is only "the CLI's sign-in failed", and a link or code the
server won't show ends the attempt with no reason. If trying again fails the same way, the person is
stuck. The plan, in order:

1. **Say why.** A closed `reason`, translated by the web app: `not_started`, `link_not_recognised`,
   `cli_refused`, `expired`, `not_signed_in` (the CLI finished but its status says no),
   `status_unreadable`, `computer_offline`. Never the CLI's own output.
2. **Try again**, as now: a new attempt, with late answers to the old one refused.
3. **Sign in on the computer.** Settings shows one command to copy:
   `taskto node login <claude|codex|grok> [--account <n>]`. Run in the computer's own terminal app,
   it starts that CLI's own login in taskto's config folder for the account. Nothing crosses the
   server, no taskto terminal has to be on, and a new link address or an extra question doesn't
   matter, because the person sees the CLI itself.
4. **Sign in in a terminal**, for a person away from the keyboard, when terminals are on for that
   computer. The desk opens a terminal that runs the same fixed command in place of a shell and
   ends with it. The server sends the CLI's name and the account number, both from closed lists. It
   needs the same switches as the shell.
5. **taskto checks.** After 3 or 4 the server asks the CLI's own status (`GET /status/{user}/{cli}`)
   when the person presses **Check again** or the terminal ends. Only that answer marks the account
   connected, never the exit of the command. A turn that was waiting (`POST /cli/wait`) goes on.
   Today's check (`handleCheck`, `internal/cliaccounts/http.go`) updates only an account that is
   already saved, so a first sign-in finished this way needs it to save the account, on the computer
   the person chose.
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
container's terminal is offline and stays so.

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
the page. The password asked for in question 3 is what stands in that way.

## Transport

**Browser to server.** `POST /api/me/nodes/{node}/terminals` opens (CSRF guard, the audit event, and
the password when this login hasn't given it for this computer: question 3), and
a same-origin WebSocket, `GET …/terminals/{id}/live`, only attaches. The frames are today's:
`ready`, `output` with an absolute byte offset, `ended`, `gone`, `limit`, `unavailable`; `input`,
`resize`, `close`. The web side reuses `web/src/desk/TerminalScreen.tsx`.

**Server to computer.** New routes on the node's closed worker API, behind the paired user and
identity like the others:

| Route | |
|---|---|
| `POST /terminals` | `{user, kind, folder, cli, slot, cols, rows}`; `kind` is `shell` or `sign_in` |
| `GET /terminals/{id}/output?after=` | up to 32 KiB from an absolute offset; waits up to 25 seconds |
| `POST /terminals/{id}/input` | up to 32 KiB with a sequence number, so a repeat after a lost reply types nothing twice |
| `POST /terminals/{id}/resize`, `POST /terminals/{id}/close` | |

They are short requests, like a turn's events, not one long stream. So the server can check access
before each one, as `checkedTransport` does for the browser. The server is still the only side that
starts a request on the tunnel.

- **Back-pressure.** The server asks for output only when the browser took the last piece, so a
  runaway `yes` can't crowd out turns on the shared tunnel. The node keeps the last 256 KiB
  (the ring in `terminal.go`) and a slow reader sees a marked gap. One input request is in flight
  per terminal, which keeps input far from the link's 256 KiB queue.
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
jobs](paired-computers-user-mode.md#background-jobs-on-the-node): the process group, the descendants,
and the control group where Linux has a user service manager; a kill-on-close job on Windows. On
macOS, and on Linux without that manager, a program that detached itself on purpose can survive. The
container's `kill(-1)` can't be used: it would end everything the person is running.

**Never root.** The node refuses root and a passwordless `sudo` or `doas` at start
(`internal/privcheck`). The helper checks the user again before it starts the shell and sets
`no_new_privs` on Linux. There is no override. On macOS, a person who types their password at `sudo`
gets root in that shell. taskto can't prevent that, and the consent text there says so. A person in a
group that amounts to root, such as Docker's, has that power in the shell too.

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

Plan B in local mode is `taskto cli-login <cli>`, the counterpart of `taskto node login`.

## Which rules and decisions this changes

| Today, quoted | With this design |
|---|---|
| "No local, unsafe or paired worker fallback is available." ([cli-workers.md](cli-workers.md#isolated-terminal-worker)) | Still true as a **fallback**: nothing falls back. Paired and local terminals become separate choices. "Unsafe" stays refused |
| "Run any program the server names. There is no "run this command" request, no path and no argument from the server" (what a computer may not do, [paired-computers.md](paired-computers.md#what-a-paired-computer-may-and-may-not-do)) | **Changed in effect.** The server still names no program or path, but it carries keystrokes to a shell |
| "arbitrary commands. The node's API has no "run this" route, and the server sends no command line" ([user mode, kept out](paired-computers-user-mode.md#what-is-kept-out)) | **Changed.** It is already out of date: `POST /jobs` carries a command the owner allowed |
| A compromised server cannot "Run a command the CLIs would not run, a path, a binary of its choosing" ([Threat model](paired-computers.md#threat-model)) | **No longer true for a computer with the switch on.** It stays true for every other |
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

Each is one pull request, in order, with its documentation. Step 1 needs no answer. Steps 2 to 6 and
8 wait for question 1: with its answer B the computer's own switch goes from step 3, with C the
`shell` kind goes from every step, and with D only step 1 is built. Step 7 waits for question 2, and
uses step 2.

1. **Plan B without a terminal.** The closed sign-in reasons, `taskto node login`, the per-account
   lock, **Check again** and the other accounts on the failed screen.
   *Accepted when* a sign-in that fails in the web app is finished on the computer and a waiting turn
   goes on.
   *Tests:* each reason; a first sign-in finished on the computer appears as connected; two
   overlapping sign-ins; a finished command with a status of "no" stays
   disconnected; the command refuses root and an unknown CLI; an older computer that knows no reasons
   still works (a separate route, since the replies are parsed strictly, as `/grace` was).
2. **The shell engine, no routes.** A package with the PTY, ring, limits, closed environment, folder
   by descriptor and the ending of the process tree, on Linux and macOS, sharing the ring and resize
   code with `internal/cliworker/terminal.go`.
   *Accepted when* the container terminal's tests pass unchanged and nothing can reach the new code.
   *Tests:* environment, root, descendants, idle, total, folder swapped.
3. **The computer's side.** `taskto node terminal on|off|status`, the `terminal` section, the
   `/terminals` routes, the lease, a doctor line.
   *Accepted when* a test server drives a shell through a real tunnel, and `off` ends it.
   *Tests:* the node's refusals, the lease, the stop and no-grant frames, a repeated input, a `yes`
   running beside a turn. A program from before this step refuses a `node.json` with the new
   section; the step says how a rollback is handled.
4. **The server's side.** `-computer-terminals`, the migration, the switch with the password, open,
   attach and end, the audit events.
   *Accepted when* the cross-user, switch and ending tests above pass against a fake computer.
5. **The web app.** The switch and its consent in Settings → Computers, the computer and folder
   choice in the desk's terminal menu, the line that says what the shell reaches, the open terminals.
   *Accepted when* the flow passes in `make web-e2e` against a real node, in both languages.
6. **The sign-in terminal.** `kind: sign_in`, offered on the failed screen, with the status check at
   its end.
   *Accepted when* a fake CLI that asks an unexpected question is signed in from the desk.
   *Tests:* only the fixed command runs; it ends with the command; no shell is left.
7. **Local mode**, as decided in question 2.
   *Tests:* each start-up refusal, a non-loopback `Host`, a second user ending the shells.
8. **Windows, user mode**: ConPTY through `golang.org/x/sys/windows`, in the job and with the
   restricted token of `internal/winproc`.
   *Accepted when* the engine's tests pass on the Windows runner.

**Left out:** the agent using a terminal; confining a shell to a folder; the protected install on
Windows; a terminal for another person or shared to watch; recording or searching output; file
transfer (shared folders do that); shells that outlive the server or the login; network access or
sign-in in the container terminal; Antigravity and OpenCode, which don't run on computers.

## Questions for the owner

**1. May the web app open a full shell on a paired computer?** Someone who steals your web session,
or controls the server, could then type commands on that computer. Today they could only start an
agent there and answer its questions.

- **A. Yes, if it was turned on at the computer itself (recommended).** Off until you run one command
  on that computer. A stolen session alone can't turn it on. You need to be at the computer once.
- **B. Yes, turned on in Settings with your password.** Easier from afar. A hostile server could turn
  it on by itself.
- **C. Only a sign-in terminal, no shell.** It runs a CLI's sign-in and nothing else. The risk is
  much smaller, and you don't get a general terminal.
- **D. No.** Only the command typed on the computer. No written rule changes.

**2. What about a terminal when taskto runs directly on your own machine (local mode)?** That shell
can read taskto's own database and master key, because both belong to the same account.

- **A. Yes, but only from a browser on that same machine (recommended).** You get nothing you don't
  already have at that keyboard. It doesn't work from your phone or another computer.
- **B. Yes, from anywhere you can sign in.** Handy, but a stolen session would reach the master key.
- **C. No.** Use the machine's own terminal app; sign-in help is a command. Nothing changes.

**3. How often should it ask for your password?**

- **A. At the first terminal after each sign-in to taskto, for each computer (recommended).** One
  extra step a day or so. A session stolen before you opened a terminal can't open one.
- **B. At every new terminal.** The safest. Tiring if you open many.
- **C. Only when you turn the feature on.** The smoothest. Any open session can then start a shell.

**4. What should "a folder you choose" mean?** On your own computer a shell can leave the folder it
starts in.

- **A. The shell starts there, and the screen says it can go anywhere (recommended).** Works the same
  on Linux, macOS and Windows. It is no protection.
- **B. Also try to lock it to the folder, on Linux only.** Stops accidents, not a determined program,
  and breaks many tools. macOS and Windows stay open.
- **C. Offer a shell only where it is truly locked in.** That is the offline container terminal of
  today, so nothing new on your computer.

## Not verified

- Whether each pinned CLI's sign-in works typed by a person in its config folder on each system, and
  whether Claude Code gives a separate Keychain item per config folder on macOS (already open in
  [cli-workers.md](cli-workers.md#open-questions)).
- ConPTY together with the job, its limits and the restricted token of `internal/winproc`.
- How macOS words and remembers its folder questions for a shell started by the node.
- That a second-long round trip still feels usable with separate input and output requests. Step 3
  measures it before step 5 is built.
