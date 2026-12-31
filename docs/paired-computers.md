# Paired computers: a person's own machine as a worker

> **Status: built on Linux with systemd and on macOS 14 or later on Apple silicon (a launchd daemon); off unless the operator turns on `-paired-computers`.**
> Pairing, the tunnel, the gate and its supervisor (`taskto node install`, `uninstall`, `supervise`,
> `gate`, `doctor`, `pair`, `run`), CLI turns on a computer with the server-enforced approvals,
> the agent browser on a computer and the home connection are on `main`. It runs on Linux and, as
> [paired-computers-macos.md](paired-computers-macos.md) describes, on macOS; on Windows it runs in user mode, and the
> protected install there runs no agent yet ([paired-computers-windows.md](paired-computers-windows.md)). The first install on macOS, Linux and
> Windows is the **user mode** of [paired-computers-user-mode.md](paired-computers-user-mode.md): a
> node that runs as the person under a per-user service, with no administrator rights; the gate and
> supervisor described here become the optional protected install. Sentences below that describe Linux's
> mechanisms (systemd, `/proc`, Yama) have their macOS counterparts in
> [paired-computers-macos.md](paired-computers-macos.md). Parts
> still not built are said so where they come up, and the owner's answers to the open questions are
> recorded in [Open questions for the owner](#open-questions-for-the-owner).

A person can pair their own computer with their account. A small program, the same `taskto`
binary run as `taskto node`, runs on that computer and keeps one outgoing connection to the
server. Over it the server can run the person's CLI turns on their machine (with their files and
their own CLI logins), drive a real Chrome there as the agent's browser, and optionally send the
agent browser's traffic out through their home connection. This note is the design, written
before any code, the way [cli-workers.md](cli-workers.md) and
[account-switching.md](account-switching.md) were for their features. It puts the threat model
first, because a paired computer is a remote-execution endpoint that the server talks to, on a
machine with none of the isolation the CLI worker container gives.

The design in short:

- a **node** is one person's computer. It belongs to one person, serves only that person's
  conversations, only in the workspaces they choose, and is never shared;
- the node **dials out** (HTTPS upgraded to a WebSocket), so nothing is opened at home. Over that
  one connection the **server is the HTTP/2 client** and the node serves a small, closed worker
  API;
- it is **paired** with a one-time code, confirmed in Settings, and gets a random credential that
  the server keeps only as a keyed hash. **The credential is held by a second OS user**: a small
  program, the **gate**, runs as a dedicated account and owns the credential and the connection,
  while the CLI, its commands and Chrome run as the person and cannot read it. The gate has no
  socket: a small root supervisor starts it and the node together over a socketpair, so a command
  the model runs, which has the person's uid, can neither take the credential away nor take the
  node's place. A computer where that can't be set up is not supported yet;
- removing the node, or disabling or deleting the account, ends the tunnel at once; leaving one
  workspace stops that workspace's turns and tokens at once, and ends the tunnel only if it was the
  node's last workspace;
- the server trusts a node **less than the container worker**: every reply is size-limited and
  parsed strictly, the server keeps its own durable record of what a node is running and until when,
  and a node never receives a server secret, a shared account's key, another person's data or the
  files of a space;
- **the server, not the node, enforces the owner's approval** of every taskto tool that changes
  something, from the first slice that relays tools, so a modified node cannot write a document or a
  card without the owner's Allow;
- a node has **no OS boundary between a CLI and the person's own files** (the same as `local`
  mode), so the permission prompts carry more weight, and the node refuses what the container worker
  could afford to allow (`allow_all` unless the person opted in on that computer);
- the browser is the person's own Chrome with a dedicated profile, behind a filter that refuses
  private addresses;
- the home connection is off by default, refuses private addresses too, and keeps no record of what
  it carried beyond bounded counters until the owner answers what may be kept.

## A node that runs as the person (user mode)

A node can run with no root, as the person's own account. What is built of it:

- `taskto node pair --server <url> --code <code>` run as the person (not root) redeems the code and
  keeps the credential in the person's own state directory (`~/.local/state/taskto/node` on Linux,
  `~/Library/Application Support/taskto/node` on macOS, directory 0700, file 0600, one link). It
  records the install kind `user`; the server lists it and audits it (`node_paired`, `install`).
- `taskto node serve` runs the gate half and the node half in one process as the person, joined by
  an in-process pipe. It holds `<state>/serve.lock` for its whole life, before it sweeps leftovers or
  dials, so a second `serve` exits and leaves the first one's turns alone. It never runs as root or
  with passwordless `sudo`/`doas` (the agent safety rule): on a machine that has it, remove it first, or, for
  exact `sudo` rules or membership of the `docker` group only, accept it there with `taskto node sudo-rules`, which puts the computer in
  [restricted mode](desktop-app.md#restricted-mode).
  It refuses to start where the protected install's marker is present, so one computer is one kind.
- The credential reader of this mode checks the owner and the modes only (no group), so an account
  with supplementary groups works; the protected gate's reader is unchanged.
- The consent in Settings says that the key is a file of the account, that removing the computer
  stops it at once, that a task already running on an offline computer may go on for up to its grace
  period, and that in a conversation set to allow everything a program holding that turn's key could
  change things without asking.
- macOS (Apple silicon): the browser is a visible Chrome in the person's Aqua session
  (`launchctl managername`), started with no display variable and with `--use-mock-keychain`, so
  Chrome never blocks on a Keychain prompt. Its profile's cookies are then protected by file
  permissions only. CLI turns on macOS need the macOS process side of the CLI worker, which is a
  separate change; until it lands those tests skip on macOS.
- One kind at a time. The protected node's `run` takes the same `<state>/serve.lock` for its life
  before it sweeps, so whichever of the two starts second exits with an error and cannot end the
  first one's turns; the lock is a `flock`, so two starts at once cannot both win. `serve` also
  refuses to start where a protected install is present.
- Pairing again. The credential is written when the code is redeemed, before the person accepts it,
  so a computer that was rejected, expired or removed in Settings still holds one. `taskto node
  unpair` (refused while a node of the account runs) removes the credential and status files so a
  new code can be redeemed, with the same account or another: the worker's state follows the account
  ([cli-workers.md](cli-workers.md)); the node's own messages and the refusal of a second `pair` say so. The
  protected install's `uninstall` is not for this mode.
- macOS access lists. A mode of 0600 does not show an access list that lets another account in (a
  directory's inherited entries stay on a file after `chmod`). On macOS `serve`, `pair` and `unpair`
  refuse a state directory or credential whose `ls -le` shows an `allow` entry, and the tunnel treats
  such a credential as unusable; remove the list with `chmod -R -N` on the state directory. A `deny`
  entry only is accepted.
- A Chrome in the account's own `~/Applications` is found even when the terminal started in the home
  directory; every other program under the working directory is still refused.
- The pairing dialog in Settings shows both ways to run the node: the commands of this mode first, and
  the protected install's.
- `taskto node install` run as the person (not root, with a terminal) copies the running program to
  `~/.local/share/taskto/node/bin/taskto` (Linux) or `~/Library/Application Support/taskto/node/bin/taskto`
  (macOS) as a new file, checked against the source's SHA-256 and renamed into place (mode 0700; on a Mac
  the copy's quarantine attribute is removed after that check), makes `node.json`, writes the service
  file from a fixed template and starts it. On Linux that is `~/.config/systemd/user/taskto-node.service`
  with `systemctl --user daemon-reload`, `enable` and `restart`, then `loginctl enable-linger` for the
  person's own account; where polkit refuses it, the install prints the one optional `sudo loginctl
  enable-linger <login>` command and carries on (the node then runs only while the person is signed in).
  On macOS it is a LaunchAgent, `~/Library/LaunchAgents/ai.taskto.node.plist`, loaded with `launchctl
  bootstrap gui/<uid>` and restarted with `kickstart -k`; a person who switched it off in System
  Settings is told, and it is not loaded. Neither template sets an environment. Every command is run by
  absolute path from `/usr/bin` or `/bin` with an environment built from nothing, and its output is read
  with a closed parser. On macOS the agent's output goes to `<state>/logs/node.log`, a private file that
  `serve` cuts to its tail at start when it passes 1 MiB. A protected install refuses to go ahead over an
  account that has a user-mode service, program or credential: uninstall the user service first.
  `--no-service` copies the program and makes the state but writes no service.
  Run again, it replaces the copy and the service file and restarts the service, never touches the
  credential, and finishes what an interrupted run left. It refuses root, a protected install and an
  account with passwordless `sudo` or `doas`, which the node would refuse to start on (exact `sudo` rules
  [accepted there](desktop-app.md#restricted-mode) aside).
- `taskto node uninstall` stops and removes the service, waits for no node to run (the instance lock),
  and removes the credential, `status.json` and the program copy. The CLIs' sign-ins, the browser
  profile and the working folders stay unless `--forget` is given, which removes every file of the node's
  state directory, except the folder the person chose with `node.json` `cli.workdir` and the folders
  that lead to it when it is inside the state directory. The pairing lock file is kept and held while it
  works. The uninstall refuses where a protected install exists, since both use the same state directory,
  and calls no service command when the person has no service file (a `--no-service` install).
- `taskto node service remove` removes only the service and its program copy and keeps the pairing, for a
  computer that moves to the desktop app, and `taskto node service status [--json]` says `none`, `user` or
  `protected` ([paired-computers-user-mode.md](paired-computers-user-mode.md#removing-only-the-service)).
- `taskto node doctor [--server <url>] [--json]` as the person is read-only and prints one fixed line
  per check (`ok`, `failed` or `not-checked`) with no path, name or address: the install kind, the
  privilege check, the program (the person's, nobody else can write it), the service (the file equals the
  template and is a regular file of the person's opened without following a link, no drop-in as the user
  manager reports it (`DropInPaths`, including type-wide ones), enabled and running; `no service` and `disabled by you` are not failures, and with neither the program nor the service file both checks are `not-checked`, since the app runs the node), linger
  (`linger off` is a warning line), the state directory and the credential (on macOS also the access-list check `serve` makes; `not paired` is not a failure),
  the last tunnel state (the JSON holds its code and time, never the server's address), CLIs, Chrome, the display, the keep-awake tool, the update check (the signed manifest is reachable and this is the newest release; `not checked` when the build pins no signing key, the release can't be reached or a newer one exists, and a failure only for a manifest whose signature or content is refused), whether terminals are on (a failure only when `node.json` can't be read)
  and the server. It exits with an error when a check fails.
- **Doctor in Settings.** The running node answers `GET /doctor` on its closed worker API with the same checks as
  `taskto node doctor` (the user mode's, or the protected install's checks that need no administrator, which say
  `needs-admin` for the rest), as closed codes only: a `check` from a fixed list of 33 names and a `state` of `ok`,
  `failed`, `not-checked` or `needs-admin`. The tunnel, update and server checks are left out (the server knows
  those itself), and the update check never runs in the node. The server reads it when the computer connects,
  every 15 minutes while it is connected and when the owner presses **Check again**, refuses a reply with a name or
  state outside the lists, a repeated check, an unknown field or more than 4 KiB, and keeps the last accepted report
  per computer with the time it read it (`node_doctor`, migration 0301, removed with the computer). Settings →
  Computers shows it from the computer's **Checks** button, each check and state in words of the person's language,
  with a note when the computer is offline or the result is more than 30 minutes old. Only the computer's owner
  reads it ([api.md](api.md#get-apimenodes)). A computer whose program is older has no `/doctor` and shows
  "has not reported its checks yet".
- The protected commands (`run`, `supervise`, `install`, `uninstall`, `doctor`, root `pair`, `gate`, and on
  macOS `update` run with `sudo`) are the protected install's, on Linux and on macOS. Run as the person, `install`,
  `uninstall`, `update` and `doctor` are the user mode's.

## What a node is, and what it is not

- **A node belongs to one person.** It is paired by them, serves their conversations, and is used
  for nobody else's turn, whoever asks and whichever workspace. It is a place where that person's
  CLI accounts can live, like the worker container is, but per person.
- **It is not a second server.** It holds no database, serves no web app, runs no agent sidecar
  and takes no request from a browser. Only the Go server talks to it, as only the Go server talks
  to the sidecar ([AGENTS.md](../AGENTS.md)).
- **It works with any server mode.** `container` and `local` both: the node is per person, so it
  is independent of how the server runs its own CLIs ([cli-workers.md](cli-workers.md#worker-modes)).
  A node needs no worker on the server, but the CLI models, the accounts and the tools token all
  hang off `cliaccounts.Service`, which exists only when `-cli-workers` is not `off`, so the first
  slices place conversations on a node only where it is on: a server that has not turned on CLI
  workers has no CLI conversations to place.
- **It is not the CLI worker.** The container worker is the server's own, on a network the
  server's operator controls, as a Unix user the worker creates. A node is on a machine the
  server's operator does not control. The sections below keep that difference in front.
- **Platforms.** It runs on Linux with systemd and on macOS 14 or later on Apple silicon; what
  works on Windows is in [paired-computers-windows.md](paired-computers-windows.md). The install, the gate, the supervisor and `taskto node doctor` are Linux code (`*_linux.go`) with
  a macOS counterpart of their own (`*_darwin.go`), described in
  [paired-computers-macos.md](paired-computers-macos.md). It works **only where the person can install
  the gate**: it needs a second OS account and a system service, made once with administrator
  rights ([The credential's boundary](#the-credentials-boundary-the-gate)). Where that can't be done
  (no administrator rights, a managed computer that forbids new accounts, a container or a Linux
  without a service manager) the node is **not supported yet**, and `taskto node run` refuses to
  start without the gate (also where the node can't be made undebuggable by its own uid, see
  [The credential's boundary](#the-credentials-boundary-the-gate)). There is no fallback that keeps the credential in a file the person's own
  account can read in this install; the user mode, a separate choice, does keep it there
  ([paired-computers-user-mode.md](paired-computers-user-mode.md#what-is-weaker-than-the-protected-install)).

## Trust model

Three parties, each trusting the others for different things.

| Party | Trusts | Does not trust |
|---|---|---|
| The person | their computer; the server's operator, to the degree below | other members of the workspace; the content of pages, files and messages the agent reads |
| The server | the person's session, for management; a node's credential, for the node's own tunnel only | everything a node says: its replies, its events, its claim that a turn ended or is still running |
| The node | the person at the keyboard; the server, to the degree below | the CLIs it runs and the pages Chrome loads (they can carry a prompt injection); other local users |

**What the person is trusting the server with.** A node accepts turns from the server: a prompt,
a model name, a session, the permission questions' answers. A server that is compromised, or whose
operator is hostile, or a stolen web session, can start turns on the node with a prompt of its own
and answer "allow" to the CLI's permission questions, since the answers travel through the server.
That is remote command execution on the person's computer. A turn is bounded by what the node accepts
(a closed list of CLIs, never a command line from the server) and by the node's local switches below.
A compromised server is not held to that: it can send a [background
job](paired-computers-user-mode.md#background-jobs-on-the-server), whose command the node runs as the
person without asking on the computer, since the owner's allowance is checked by the server. **Pairing a computer means trusting the server's operator with a shell on it**. The consent text in Settings says so in plain words. This is the main reason the
workspace admins' switch exists (built, [below](#admin-control)), and why a person who
does not trust their server should not pair.

**What the server is trusting the node with.** The person's own conversations in the workspaces
they chose, nothing else. The server's guards do not depend on the node being honest: where a
guard lives in the worker today, a node gets a second one on the server's side
([The CLI turn on a node](#the-cli-turn-on-a-node)), and the owner's approval of a taskto tool that
changes something is asked and checked by the server, not by the node's hook
([Tools back to the server](#tools-back-to-the-server)).

## The credential's boundary: the gate

The node's credential lets a program connect as the node for as long as the node stays paired, and
receive the prompts of every future turn sent to it. A process running as the person's own OS user
can read every file and every environment of that user, and a model's command runs as that user, so
a credential in a file of the person's account, even mode 0600, is readable by the agent: it would
break the rule that no server secret is ever in an agent's files
([agent-safety.md](agent-safety.md#2-no-secrets-in-an-agents-environment)), and it is worse than a
turn's tools token because it outlives the turn. So the credential is never on that side. And a
second account is not enough by itself: if the gate accepted any connection from the person's uid,
a command the model runs, which has that uid, would connect in the legitimate node's place and use
the credential's tunnel without ever reading it. So **nothing of the person's uid can attach to the
gate at all**: the gate has no socket for it to connect to, and the only node it talks to is one
that a supervisor started for it. A node is four kinds of process under **three OS users**:

| Process | OS user | Holds |
|---|---|---|
| **The supervisor**, `taskto node supervise` | root, a system service (systemd, launchd) | nothing: no credential, no network, no conversation. It creates a socketpair, starts the gate and the node each with one end, and restarts either when it exits |
| **The gate**, `taskto node gate` | a dedicated account, `taskto-node` (a hidden role account on macOS), no login shell, no groups | the credential, in the gate's own state directory (0700, owned by that account); the connection to the server |
| **The node**, `taskto node run`: the worker API, the relay, the approval hook's socket, Chrome's manager | the person | the turns' state and logs; the per-turn tools tokens ([below](#tools-back-to-the-server)); never the credential |
| A CLI, its commands, Chrome | the person | the CLI's own login; the relay's local token |

- **The supervisor is the one part that is root, and it is small.** It does only what dropping to
  another uid needs: it makes a Unix socketpair, forks, changes each child's user, group and
  supplementary groups (to the gate's account for the gate, to the person's uid, recorded at
  install, for the node), gives each child its end as an inherited descriptor, builds each child's
  environment from nothing, and executes `taskto` from the root-owned copy. It reads no network and
  no file of the person's, parses no protocol, holds no secret and runs no model's command; its
  only input is the child's exit and one root-only control socket for `sudo taskto node pair`
  ([Pairing](#pairing)). It is not an agent and no agent runs as root. The owner has accepted it,
  with this scope and no wider ([Decided by the owner](#decided-by-the-owner)). A supervisor that
  can't start the node as the person (no such uid, a managed computer that forbids it) means the
  node is not supported there.
- **The gate is small and runs nothing.** It starts no CLI, no Chrome and no command, cannot read
  the person's files, and holds no conversation. It does four things: redeems a pairing code and
  keeps the credential; opens the tunnel and **pipes its bytes to the node over the inherited
  socketpair** (it does not parse the HTTP/2 inside, so the worker API is served by the person's
  process, which is the one that needs the person's files); forwards the relay's tool calls and
  approval polls to the server's `/node/mcp`, adding the credential; and answers `taskto node
  doctor`. It sends nothing else to the server and never returns the credential to anyone. A test
  pins the paths it forwards (`TestTheRelayRequestsAreBuiltFromTypedFieldsOnly`).
- **Who may talk to the gate: one node, the one the supervisor started.** The gate **listens on no
  socket and no port**, and has no path in the filesystem that the person's uid can connect to. It
  has exactly one peer, the other end of the socketpair, which only the supervisor held when it
  forked, so no other process can be handed it, whatever its uid, and a connection can't be
  forged by guessing a path, racing a socket's creation or being the same uid. When the node exits,
  the supervisor closes that socketpair, the gate closes the tunnel and forgets the peer, and the
  supervisor starts the next node with a new socketpair. The node is never "reattached": a new
  one is a new process of the supervisor's own making, with an environment built from nothing.
- **The node can't be driven by a process of its own uid.** The gate trusts what the node sends it
  (the bytes of the tunnel, the relay's tool calls), so the node has to be one that a same-uid
  process can't inject into, signal into misbehaving or read the descriptor out of. It starts as
  its first act by making itself undebuggable:
  - **Linux:** `prctl(PR_SET_DUMPABLE, 0)`, which makes `ptrace` attach, `process_vm_writev`,
    `/proc/<pid>/mem`, `/proc/<pid>/environ` and `/proc/<pid>/fd` refused to the same uid, and
    which does not depend on Yama's `ptrace_scope`. `PR_SET_DUMPABLE` is cleared by an `exec`, so the
    node sets it itself, and a tracer that attached in the instants before it did is caught: the
    node tells the supervisor it is ready only after the call, and the gate takes the node's bytes
    only once `/proc/<pid>/status` shows `TracerPid: 0`. The binary is root-owned, the environment is
    built from nothing (no `LD_PRELOAD`), and the node's directory of libraries is not writable by
    the person. The `TracerPid` check alone does not close the interval: a tracer can attach,
    change the process and detach before it is read. The first slice that ships the gate must close
    it with something the kernel enforces ([Must hold before the gate
    ships](#must-hold-before-the-gate-ships), 1).
  - **macOS:** the release binary is signed with the hardened runtime and **without**
    `com.apple.security.get-task-allow`, so `task_for_pid` and injected libraries (`DYLD_*` is
    ignored) are refused to the same uid, and the node calls `ptrace(PT_DENY_ATTACH)` as its first
    act. The supervisor starts a node only from a binary whose signature has the hardened runtime
    flag, so a build from source with no signature is not a node. The code is in
    `internal/nodes/handoff_darwin.go` and `csops_darwin.go`: `ProtectNodeForHandoff` calls
    `PT_DENY_ATTACH` first, then reads the program's own status with `csops(CS_OPS_STATUS)` and
    refuses a signature that is not valid, has no `CS_RUNTIME`, has `get-task-allow` or shows
    `CS_DEBUGGED`, and refuses a process with `P_TRACED` set in its `kern.proc` entry (a trace in
    progress now; an earlier one leaves nothing to read). `CheckHandoffPolicy` is the same signing
    check plus the requirement that **System Integrity Protection is on**, read from
    `/usr/bin/csrutil status` with a closed parser (one exact reply; anything else, including a
    custom configuration, is a refusal) and there is no setting that turns the requirement off.
    `CheckNodeProcessProtection(pid)` is the supervisor's check from the outside: `csops` and
    `P_TRACED` on another pid of the same user.
  - **A signal still kills it:** a process of the person's uid can send `SIGKILL`. That stops the
    node and the tunnel, and the supervisor starts a fresh node. It is a denial of service and not
    a takeover.
  - **Where this can't hold** (a kernel without `PR_SET_DUMPABLE`, a macOS binary that can't carry
    the hardened runtime, a sandbox that forbids a second uid) the node is **not supported yet**,
    and `taskto node doctor` says which part.
- **Install, once per computer: `sudo taskto node install`.** It needs a terminal and the person's
  password, and refuses to run without a terminal. It creates the account, the state directory and
  the supervisor's service (a systemd unit; a launchd daemon), records the person's uid, and copies
  the `taskto` binary into a root-owned directory that the service runs from, so the person's
  account can't replace the program of the supervisor, the gate or the node. It runs no model's
  command and is the person's own act; the gate itself never runs as root. Running it again updates
  the copy, and the gate and the node refuse each other when their versions differ. The gate, and
  not the node, keeps `NoNewPrivileges=yes` (Linux) and has no access to the person's home: the
  confinement is per child, not one setting on the supervisor's unit, which would hide the home from
  the node too ([Must hold before the gate ships](#must-hold-before-the-gate-ships), 2). `sudo
  taskto node uninstall` removes the account, the service and the credential.
- **Why this is a boundary.** The kernel keeps one account's processes out of another's: the
  person's user cannot open the credential file or the gate's state directory (0700, another
  owner), cannot read the gate's memory or environment (`ptrace` and `/proc/<pid>/mem` need the same
  uid or a privilege that the person's processes never hold; on macOS `task_for_pid` needs root),
  and cannot signal it. The person's user is in no group of the account's. It can't connect to the
  gate, because the gate has no socket, and can't become the node, because only the supervisor
  starts one. This is the idea of container mode's per-user Unix users, applied to the one secret
  that outlives a turn instead of to the CLIs.
- **The node checks it.** At start, `taskto node run` refuses to run
  unless it holds the inherited socketpair (a node started by hand has none and exits), the gate's
  process runs as another account than its own, the credential's path can't be opened by it, it is
  not root, and it holds no group of the gate's. That checks the setup; it is not a defence against
  root, who owns the computer anyway (see the [threat model](#threat-model)).
- **What the gate does not stop.** A command as the person can still reach the node's relay with the
  local token its CLI holds, and ask it to forward a tool call: that is the call the CLI itself
  makes, for that turn, as the owner, and for a call that changes something the server asks the
  owner ([Approval](#approval-of-tasktos-tools-enforced-by-the-server)). It cannot read the
  credential, reach the gate, open a tunnel of its own, or keep working once the turn ends. It can
  also reach the node's worker API, which is the same account, as in `local` mode, and it can kill
  the node (above).
- **Not used as the boundary:** the macOS Keychain and a Linux secret service are per-user stores
  that a command of that user can query the same way, and a mode on a file is no boundary between
  processes of one uid.
- **A different split was rejected:** running the CLI as a separate account and keeping the node
  as the person would box the CLI as the container worker does, but then the CLI could not see the
  person's own files and logins, which is why a person pairs a computer at all.
- **Where it can't be installed**, the node is not supported yet
  ([Platforms](#what-a-node-is-and-what-it-is-not)).

## Pairing

Once per computer, before any of this, the person installs the gate
([above](#the-credentials-boundary-the-gate)).

1. **Make a code.** In Settings → Computers the person starts a pairing
   (`POST /api/me/nodes/pairing`, a session, CSRF-guarded like every state change). It asks for the
   person's **current password again**, and the second-step code where the account has one: a stolen
   web session alone can't make a code, and an account with no password can't pair a computer
   ([api.md](api.md#paired-computers)). The server
   makes 160 random bits shown as eight groups of four base32 characters, stores only
   `serverkey.MAC("node pairing code v1", code)` ([`internal/serverkey`](../internal/serverkey/serverkey.go)),
   and shows the code once, with the command to run. A code lasts 10 minutes, works once, and a
   person has at most three open.
2. **Redeem it on the computer.** `taskto node pair --server <url> [--code <code>] [--name <name>]`.
   Without `--code` the command reads the code from standard input, so it is not in the process
   list that every account can read; the name defaults to the computer's host name.
   The command is run with `sudo`, like the install, and asks the supervisor's root-only socket to
   hand the code to the gate, so the credential never passes through the person's processes, and
   a command of the person's own uid can't point the gate at a server of its own choosing and
   keep a node that the person never paired. The gate refuses to pair when it already holds a
   credential; `sudo taskto node uninstall` clears it. The gate refuses a server URL that is not `https`
   (a loopback address is allowed, for development). It posts the code with its name, version,
   protocol number, OS and architecture to `POST /node/pair`. The route has no session, is limited
   per client address with `internal/ratelimit` before it looks anything up, caps the body, and
   gives one answer for every refusal (unknown, used, expired) so nothing says which codes exist, as
   the webhook route does ([`internal/integrations`](../internal/integrations)).
3. **The server makes a pending node.** In one transaction: the code is marked used
   (`UPDATE … WHERE used_at IS NULL AND expires_at > now`), a `nodes` row is made as **pending**,
   and a credential is generated: 256 random bits, returned once and never stored, only as
   `serverkey.MAC("node credential v1", credential)`. The reply also carries a three-word **check
   phrase** that the server stores on the pending row.
4. **The gate keeps it.** It writes the credential to `credential` in its own state directory
   (0600 in a 0700 directory, owned by the `taskto-node` account), as a new file synced and renamed
   into a synced directory, and only then tells the pairing command, which prints success and the
   check phrase. The reply to the person's side never holds the credential. A lost reply leaves
   nothing usable: the pending row expires and the person makes a new code.
5. **The person confirms.** The computer shows up in Settings as waiting, with its name, OS,
   version, the address it paired from and the same check phrase. The person compares the phrase with the one the computer printed, and confirms it, again with
   their password and second-step code, choosing the workspaces it may serve (none by default), or rejects
   it. Settings → Computers shows only when the server serves these routes, lists the computers (waiting
   or paired, the workspaces each serves), renames, removes and changes the workspaces, and says in plain
   words what pairing trusts the server's operator with. Adding a workspace to a paired computer asks for
   the password and second-step code again, like confirming it, since it widens what the computer
   reaches; removing a workspace asks for nothing. Signing out everywhere and changing the password
   do not end paired computers; removing one does, by hand. A pending node that is not
   confirmed in 10 minutes is deleted, and so is a code that expired, used or not. The deleting is
   a sweep on the general scheduler ([architecture.md](architecture.md#scheduled-work)): one
   reserved server job of kind `node.pairing-sweep` for each person who has such rows (reserved,
   so a full pool of the server's other jobs neither leaves it unqueued nor lets it take the
   last slot of that pool), queued in the
   transaction that makes a code or a pending node (`Redeem`), due when the last of
   that person's rows expires. It deletes only that person's rows that have expired, never a
   confirmed node, and queues itself again if a row is left, so running it twice does nothing
   more. A refusal never waits for it: `Redeem` and the confirmation read the expiry themselves, so a
   row the sweep has not reached is already useless. A person who leaves the workspace that
   owns the job loses it (the scheduler drops a person's jobs with their membership); their
   rows stay inert until their next code or a call of `Reconcile`, which queues a sweep for
   anyone who has rows, no live job and a workspace. The sweep needs the service attached to the
   scheduler (`Attach`, before the worker starts); until `cmd/taskto` does that, nothing is queued
   and no start recovers a sweep. **The tunnel is refused while a node is pending**: a code
   that leaked (a screen, a shell history) lets a stranger redeem it, but not receive a single
   conversation until the person, who sees the stranger's computer and the unfamiliar phrase,
   confirms. The person whose own `pair` fails with "already used" learns the same thing.

The credential is single-purpose: it is accepted by the routes under `/node/` listed below and by
nothing else. It is not a session, not an access token ([api.md](api.md#access-tokens)), and no
route under `/api` reads it.

**Routes.**

| Route | Who | What |
|---|---|---|
| `POST /api/me/nodes/pairing` | the person's session | make a code |
| `GET /api/me/nodes` | the person's session | their nodes (name, OS, version, online, last connection, workspaces, options, the versions of the CLIs found) |
| `POST /api/me/nodes/{node}/confirm`, `PUT /api/me/nodes/{node}/workspaces`, `PATCH /api/me/nodes/{node}` | the person's session | confirm, choose workspaces (each must be one they are a member of; adding one asks for the password again), rename, options |
| `GET /api/me/nodes/{node}/activity` | the person's session | whether the computer is paused or refuses new work, what it runs and whether the desktop app runs it ([api.md](api.md#get-apimenodesnodeactivity)) |
| `DELETE /api/me/nodes/{node}` | the person's session | reject a pending node or remove one: ends the tunnel |
| `POST /node/pair/account` | who holds the code | say whose code it is, without using it ([api.md](api.md#post-nodepairaccount)) |
| `POST /node/pair`, `POST /node/connect`, `GET /node/tunnel`, `POST /node/mcp`, `POST /node/mcp/approvals/{id}` | the node's credential, sent by the gate | pair; register a tunnel and reserve its connection (the one state change); join the connection that registration reserved (the upgrade, a `GET` that changes nothing the server keeps); the CLIs' tool calls; ask the state of an approval |

The management routes are `/api/me/…`, for the signed-in person only, like `/api/me/cli-accounts`
and `/api/me/browser`: another person's node is a `404`. The node's own routes are **outside
`/api`**, like `/mcp` and `/hooks/{public_id}`. The CSRF guard checks every method but `GET` under
`/api` and requires `Content-Type: application/json`, except that it also allows
`application/octet-stream` on the routes named in `knowledge.RawBodyRoutes`,
`apps.RawBodyRoutes` and `whiteboard.RawBodyRoutes` ([AGENTS.md](../AGENTS.md)); none of the node's routes is one of those.
`pair`, `connect` and `mcp` are POSTs with no cookie, authenticated by a credential alone, so they
live where a cookie guard does not apply. The working default of a path under `/api/nodes/` is
changed for that reason.

**Audit.** New events, each recorded with `audit.Record` in the same transaction as the change,
with closed typed details and no free text, so no computer's name, no code and no credential is
ever recorded ([audit.md](audit.md)), and a refused request records none:

| Action | When | Workspace |
|---|---|---|
| `node_pairing_created` | a code is made | none (the person's own, like a personal provider account) |
| `node_paired` | the person confirms (`install`: `user` or `protected`) | none |
| `node_removed` | a node is removed or rejected (`confirmed`: yes or no) | none |
| `node_workspaces_changed` | the workspaces a node may serve change (`allowed`: yes or no) | each workspace that changed, so its admins see it |
| `node_folder_shared` | the person shares a folder of a computer with the agent, asking for the password again (`writable`: yes or no; no label, id or path) | none |
| `node_folder_unshared` | the person stops sharing a folder | none |
| `node_model_on` | the person lets their conversations use the models of a computer, asking for the password again (no model, program or address) | none |
| `node_model_off` | the person turns that off | none |
| `node_terminal_changed` | the person turns the terminal of a computer on, asking for the password again, or off (`on`: yes or no) | none |
| `node_terminal_opened` | a terminal is opened, recorded before the computer is asked (`kind`: `shell` or `sign_in`, and `cli` for a sign-in) | none |
| `node_terminal_ended` | it ended, or didn't start (a closed `reason` and whole `minutes`; never what was typed or shown, a folder or the shell's name) | none |
| `node_options_changed` | an option of the node changes (`home_connection`) | none |
| `browser_route_changed` | the person sends their server-side browser's traffic through a computer's home connection or back to the server's address (`routed`: yes or no; the target is the computer chosen, or the one left) | none |
| `browser_location_changed` | the person moves their agent browser to a computer or back to the server (`on_computer`: yes or no; the target is the computer chosen, or the one left) | none |

A new target type `node` joins `audit.TargetUser` and the others, with its creation time from the
`nodes` table, and each action gets its label in the web app's two languages. The admins' switch
([below](#admin-control)) is a field of the existing `workspace_updated`.

## The tunnel

**Direction.** The node connects out in two steps, and only the first changes anything.

1. `POST /node/connect` (the gate; `Authorization: Bearer <credential>`, a JSON body with the
   protocol and release of the node attached) is the state change, all of it. The server checks the
   credential and the protocol, applies the [one-tunnel rule](#the-tunnel), records the
   connection's time and address, and **reserves the connection**: it puts a reservation in the
   in-memory registry (the node, a **ticket** of 128 random bits kept as a hash, a deadline 30
   seconds away, and the one slot that a connection will fill), and starts the reservation's own
   goroutine, which serves the connection once the slot holds one and removes the reservation when
   that connection ends or the deadline passes. It answers with the ticket. The ticket is spent by
   the deadline or by the reservation's end, never by a request.
2. `GET /node/tunnel` with `Connection: Upgrade`, `Upgrade: websocket`, the credential and
   `X-Taskto-Tunnel-Ticket: <ticket>` only **joins** the connection that the POST reserved. It
   reads the reservation without changing it (the ticket's hash, the node, the deadline),
   upgrades, and hands its connection to the slot. It writes nothing to the database and adds,
   removes or changes no registry entry or ticket. The connection itself is a live subscription
   that lasts as long as it does, which is what the other long-lived `GET`s on `main` are: the
   agent browser's live-view WebSocket and the conversations' events stream
   ([`auth.WatchSession`](../internal/auth/live.go)) hold a subscription and change no stored
   state. A `GET` without a ticket, with an expired one, with another node's, or whose slot is
   already filled, is refused.

   The upgrade is a `GET` because a WebSocket's is (RFC 6455). A non-`GET` upgrade (extended
   `CONNECT` over HTTP/2, RFC 8441) was considered and not used: reverse proxies and CDNs handle the
   HTTP/1.1 upgrade, which is all that `golang.org/x/net/websocket` speaks.

The credential and the ticket go in headers, never in the URL, so no proxy's access log gets them.
The server refuses a request that carries an `Origin` header (a node is not a browser, and a
browser can't set `Authorization` on a WebSocket anyway), takes no cookie, and answers a refusal
with one code, as the pairing route does.

**Transport.** `golang.org/x/net` is already a direct dependency (`internal/agentbrowser` uses its
`websocket`); `http2` is another package of the same module, so no new module is needed. The
WebSocket is wrapped as a `net.Conn` (binary frames, a payload cap set). Inside it, in cleartext
HTTP/2 with prior knowledge, the roles are fixed: the **server is the HTTP/2 client**
(`http2.Transport.NewClientConn` on the connection) and the **node is the HTTP/2 server**
(`http2.Server.ServeConn`). TLS is the outer connection's; the node refuses `http` as above, so
there is no cleartext hop except the reverse proxy's own, inside the operator's network. The
slice's first test proves the pieces fit (the h2 client on a wrapped WebSocket, a request, a
streamed reply, a `CONNECT`).

**Why this shape.**

- The server needs to call a *worker API* on the node, the one it already calls on the container
  worker over a Unix socket ([`cliworker.NewRemote`](../internal/cliworker/remote.go) and
  `browser.NewRemote`). With the server as the HTTP/2 client, that code keeps its shape and only
  its transport changes.
- A WebSocket upgrade, not a custom `Upgrade:` token, because it is the one upgrade reverse
  proxies and CDNs handle. The live view's `taskto-rfb` upgrade works only on the worker's own
  socket. [install.md](install.md) gains a line: a reverse proxy must allow WebSocket upgrades on
  `/node/tunnel`.
- HTTP/2 has no `Upgrade`, so what needed one on the socket (the browser's live view) is not
  carried; see [The browser on a node](#the-browser-on-a-node).

**The node's calls to the server.** In this shape the node cannot start a request on the tunnel,
and the CLI's tool calls go from the node to the server. They do not ride the tunnel: the node's
relay passes them to the gate, which sends them as ordinary HTTPS `POST /node/mcp` requests
carrying the node's credential (`Authorization`, added by the gate, which alone holds it) and the
turn's token, which the relay holds (the CLI holds only a node-local one:
[below](#tools-back-to-the-server)) and sends in `X-Taskto-Tools-Token`. The route is `/cli-mcp`'s
handler ([cli-tools.md](cli-tools.md#the-endpoint)) behind a check that asks for both and, for a
tool that changes something, for the owner's approval
([below](#approval-of-tasktos-tools-enforced-by-the-server)).
A second, reversed tunnel was considered and not chosen: a second long-lived
connection per node, with its own keepalive and reconnection, to carry bounded one-shot JSON-RPC
posts that HTTPS carries already. The cost is that this route is on the server's public listener,
where `/cli-mcp` is deliberately on the proxy's own; that is why it needs the node's credential
*and* a node-bound turn token ([below](#tools-back-to-the-server)).

**One tunnel per node.** A `POST /node/connect` of a node that already has a healthy tunnel is
refused (`409`, `node_tunnel_busy`): the server asks the old one `GET /health` first, and takes the
new one only if the old one does not answer within five seconds. A slot that has not been joined
yet, or that has joined and not answered its first `GET /health` yet, is never replaced (also
`409`): it ends by its own deadline, which is 30 seconds for an unjoined ticket and five seconds
for the first answer. Two connects against one dead tunnel make one replacement, and the other is
`409`. A copy of the credential can't be on another
machine in the normal course (it is the gate's), but a credential that did leak could connect only
while the real node is offline, and the person sees the last connection's time and address in
Settings (the server's log has each connection).

**Keepalive and reconnection.** The server pings each tunnel every 30 seconds (HTTP/2 PING frames,
`ReadIdleTimeout` and `PingTimeout`), and its own keepalive loop, not a request, records
`last_seen_at` on the node's row at most once a minute. A node that sees no frame for 90 seconds
drops the connection and reconnects with backoff and jitter, capped at a minute: a new `POST`, then
a new `GET`. Two refusals end the retries: `node_protocol` and `node_revoked`. The gate says why
once in its log and stays up without dialling, because exiting would only make the supervisor
start it again to be refused again; `taskto node install` (a newer program) or `sudo taskto node
uninstall` and a new pairing (a removed computer) is what the person does next. `nodes_disabled`
(the account is disabled or has a deletion requested) and `node_no_workspaces` (the computer
waits to be accepted, or serves no workspace, which is how a newly confirmed computer starts) do **not** end the retries:
the person fixes both from the web app, and the same gate has to connect by itself afterwards.
The gate keeps its capped, jittered wait, says each of the two once (again only after a tunnel
came up since), and connects within one wait of the change. After a tunnel that was up ends, the
gate redials after the shortest wait, whatever the earlier refusals made it wait, so a removal is
heard within about a second and the node's turns and logins end then. A sleeping
computer is an offline node.

**Versions.** The node and the server each send a protocol number and their release. The protocol
is the gate: a server answers a node with another number `426` with the code `node_protocol`, and
Settings shows "update taskto on this computer"; a node refuses a server whose number differs and
says which side to update. A protocol number changes only with a major release, which is the rule
the node follows when it refuses a server of another major version. A `dev` build connects only to
`dev`. Nothing updates the node program but the person ([Failures and limits](#failures-and-limits)).

### What crosses the tunnel

**Server to node** (HTTP/2 requests; every body decoded with `DisallowUnknownFields` and capped,
like the worker's `decodeBody`):

| Request | What it carries |
|---|---|
| `GET /health` | answers: version, protocol, OS, which CLIs and Chrome it found, their versions |
| `POST /turns`, `GET /turns/{id}`, `GET /turns/{id}/events`, `POST /turns/{id}/stop` | a turn's spec (below), its events, a stop |
| `GET /permissions`, `POST /permissions/answer` | the CLI's permission questions, and the owner's answer |
| `POST /logins`, `GET`/`DELETE /logins/{user}/{cli}`, `POST …/code`, `GET /status/{user}/{cli}`, `POST /logout` | the CLIs' own login flows run on the node, as for the worker; a code, a cancel and (when it names one) a poll carry the sign-in's attempt in the query, so a delayed one cannot reach a newer sign-in of the slot ([cli-workers.md](cli-workers.md#worker-modes)); built, mounted behind the identity check and the operator's `-paired-computers` |
| `GET /logins/{user}/{cli}/reason` | why the sign-in with that attempt failed, one word of a closed list ([below](#signing-in-on-the-computer-itself)); an older computer answers `404` |
| `POST /files/{user}/{conversation}/expire` | [Trash cleanup](cli-workers.md#conversation-expiry) of a marked working copy or a matching CLI transcript, with the paired identity and no server-supplied path |
| `POST /files/{user}/{conversation}/put`, `POST …/collect`, `DELETE /files/{user}/{conversation}` | the person's files in a conversation's working folder: put and remove paths with a tar stream, collect the folder's changes as a tar stream ([cli-files.md](cli-files.md), [below](#the-working-folder-of-files)); the node is the worker's own code run with the conversation's directory held open |
| `POST /files/{user}/{conversation}/uploads`, `PUT …/uploads/{id}`, `POST …/uploads/{id}/finish` | a large file's resumable upload into the working folder, checked by SHA-256 ([below](#resumable-uploads)) |
| `GET /browser/users/{user}`, `POST /browser/users/{user}/{start,stop,do}` | the browser's routes: no `live`, no `forget`, no `available` ([below](#the-browser-on-a-node)) |
| `GET /models/users/{user}`, `POST /models/users/{user}/chat` | the models of the program the person declared on the computer, and one chat completion, streamed ([below](#a-model-on-the-computer)); no server asks yet |
| `CONNECT host:port` | the home connection, when it is on |

The container worker's installation machinery (`/forget`, `/reconcile`, `/authority`, the boots
and censuses of [cli-workers.md](cli-workers.md#accounts-and-their-homes)) is not served: a node
has one person and no homes to give out. Every request still carries the account's identity
(`X-Taskto-Identity`), and the node refuses one that is not the identity it was paired with, so a
routing bug on the server can never point a node at another person's account.

**Where the identity comes from.** From the pairing reply only (`user_id` and `identity`,
[api.md](api.md#post-nodepair)): the gate keeps them as the third and fourth line of its record, the
credential and the server's address being the first two, and after it has dialed the tunnel and before
any tunnel byte it writes one fixed 83-byte frame on the link to the node (`taskto-pin`, a version
byte, the user number as eight bytes, the identity as 32, and 32 bytes that mark the pairing: a
SHA-256 of the credential, by which the node knows a new pairing, [terminal.md](terminal.md#the-computers-side-as-built)). The node reads it after its
acknowledgement, through the same credential-checked reader as the rest of the link, and then
serves HTTP/2 on the same stream: it checks the first byte with no timer (an idle node waits for the
gate's tunnel) and the other 82 within 20 seconds, and a frame with another marker or version, a user
of zero or a malformed identity ends the node. The node answers `404` to every request that does not
carry exactly one `X-Taskto-Identity` value equal to the pin (compared in constant time), before
anything is routed or read. The server sets the header on every request it makes through
`Service.Client` from the row's identity, its health probes included, and the client exposes only
`RoundTrip`. A record of the older two-line shape, or any record that does not parse, is unknown: the
gate dials nothing until `taskto node uninstall`. `OPTIONS *` is behind the same check: the node's
server has Go's general `OPTIONS *` answer switched off (`DisableGeneralOptionsHandler`), so it reaches
the identity check like every request and is a `404` without the identity.

**Node to server** (HTTPS, outside the tunnel, all sent by the gate): `POST /node/pair`,
`POST /node/connect`, `GET /node/tunnel` (the upgrade) and `POST /node/mcp` with the approval polls
under it. Nothing else. A node calls no `/api` route.

**A turn's spec** is the worker's `TurnSpec` ([`internal/cliworker/cliworker.go`](../internal/cliworker/cliworker.go)),
checked by the node against closed rules before anything starts: the CLI is one of `claude`,
`codex`, `grok`; the model matches the worker's pattern; the prompt is under the worker's cap
(`maxPrompt`); the session id is a UUID or the CLI's own form; the working directory is **never in
the spec**, the node derives it. `Proxy` is empty (see [shared accounts](#shared-accounts)). The
tools' URL in the spec is ignored: the node points the CLI at its own relay.

**Never sent to a node:** `server.key`, a sealed or unsealed provider or shared account key, an
access token, a session, another person's data, a space's files, a workspace's member list, the
database. A node reaches a space's documents only the way the agent does, through the tools of a
turn, as the owner, checked by `access.Checker` on every call.

## What a paired computer may and may not do

| May | May not |
|---|---|
| Run `claude`, `codex` and `grok`, as found on its own `PATH` or configured on the node, for the person's own conversations in the workspaces they chose | Run any program the server names for a turn: a turn carries no command, no path and no argument from the server. The one exception is a [background job](paired-computers-user-mode.md#background-jobs-on-the-server), whose command the server sends after the owner allowed it; the computer does not check that itself. A second one, only where the person turned it on at the computer, is [a terminal](#a-terminal-on-the-computer): the server names no program or path, but it carries keystrokes to a shell |
| Keep the CLIs' config and sessions in a directory of its own and a working directory per conversation under the folder the person chose | Read the person's everyday CLI config (`~/.claude` and the like). The worker rewrites hooks and settings before every run, which would clobber it |
| Run a Chrome with a dedicated profile as the agent's browser | Use the person's everyday Chrome profile (an open question) |
| Relay the CLI's tool calls to the gate, which sends them to `POST /node/mcp` with the credential; the relay holds the turn's token | Call any `/api` route, `/mcp`, or a tool without a live turn's token; read, copy or hold the credential (it is the gate's, under another account); run a tool that changes something without the owner's Allow |
| Answer the permission questions' state, and keep a bounded log of a turn's events so a lost caller can read on | Decide a turn is still alive after the server's deadline, or keep a token alive past the turn |
| Answer model calls for its owner's own conversations with the Ollama, LM Studio or other OpenAI-compatible program at the one loopback address the person [declared there](#a-model-on-the-computer) | Take that address, a port or a path from the server; reach any other path of that program, such as pulling or deleting a model; follow its redirects; send its key to the server |
| Serve a `CONNECT` for the home connection, if the person turned it on | Reach a private, loopback, link-local or metadata address through it by default |
| Listen on loopback for its own relay and on a Unix socket in its state directory for the approval hook | Listen on any other interface, or open a port at home |
| Stop everything it started when it loses the tunnel for good, or at its own restart | Leave a CLI running after revocation or a restart |

## Authentication and revocation

**Every request is checked again, as `/cli-mcp` does.** The tunnel was opened by a credential, and
ends when that stops being true; and each call a node makes later is checked from the database as
it is then:

- the credential's keyed hash matches a row that is **confirmed and not removed** (a removed row
  keeps its id: node ids are never given twice, `AUTOINCREMENT`, as `search_docs.id` is), and the
  row's user is the one the turn or the request names;
  A removed row is kept for 30 days (`nodes.RemovedRetention`), so the program is told `node_revoked`,
  and then deleted by an hourly sweep (`Service.SweepRemoved`, `internal/nodes/sweep_removed.go`) with
  its turns, waits, jobs, addresses, file copies and expiry rows, which cascade from it
  (`TestSweepRemovedDeletesOnlyComputersRemovedPastTheWindow`). The sweep leaves a computer that still has an unended
  turn, an open wait, an unfinished or unsent job, or that `browser_locations` or `browser_routes` names (the
  browser never goes back to the server's own address except by the person's choice,
  `TestSweepRemovedKeepsAComputerThatStillHasSomethingLiveOrNamedByAChoice`). Once the row is gone the credential
  matches nothing and is refused as unknown (`node_refused`, not `node_revoked`), and the id is never given to another
  computer (`TestTheCredentialOfASweptComputerIsRefusedAndItsIDIsNeverGivenAgain`).
- the user is **not disabled and not being deleted** (`access.ErrDisabled`, the check queued work of
  a disabled account already waits on);
- for a turn or a tool call, the **workspace** is one the node serves, the person is still a member
  of it, the admins' switch for it is not off, and the conversation is still theirs and not
  archived ([`conversations.PrincipalOf`](cli-tools.md#the-token));
- the account's identity (`users.cli_identity`) is the one the node was paired with. A restore of
  the server's data gives user numbers again, never an identity, so a node never reaches an account
  that only has its old number.

**What ends the tunnel at once.** The registry holds each tunnel's cancel function, as
`auth.WatchSession` ([`internal/auth/live.go`](../internal/auth/live.go)) holds a live view's, and
ends it when:

- the person removes the node, or it is rejected;
- the account is disabled (the same moment its sessions end), a deletion is requested, or the
  account is purged (the node rows go with the user);
- the person leaves, or is removed from, the **last** workspace the node serves (below), or the
  admins turn nodes off in it.

**How the server holds to it (what is built).** Removal closes the node's reservation after its
commit and returns when the connection is closed. The connection itself is ended, not only the
server's descriptor of it: on macOS a program started in the moment a connection is accepted can
inherit a copy, and closing alone would leave the gate waiting for its 90 seconds.
Every other way in is fenced against it by order: a `POST /node/connect` reserves its slot **first** and only then writes the connection's
time and address, in one `UPDATE` that carries the whole *live* predicate (a confirmed, not
removed node whose owner is active with the node's identity, and at least one workspace), so a
removal that commits after the reservation closes the slot, and one that commits before it makes
the write touch no row and the connect `404`, closing the slot it just made. The keepalive's
write is the same conditional `UPDATE`, so a keepalive that was paused across a removal writes
nothing. The other endings are read, not signalled: each reservation's goroutine asks the
database for the *live* predicate every five seconds (an account disabled or being deleted, the
last workspace gone, the row gone) and closes the tunnel when it no longer holds, so those end
**within five seconds**, not at the same instant, and an access lost and given back between two
reads is not seen. Signalling those events from `internal/auth` and the grants, as the live
views' `endLive` does, is left for the slice that mounts the routes. A transport that ends (the
node hangs up, an HTTP/2 error, a missed ping) ends the reservation at once, and `Service.Close`
refuses new connects, closes every reservation and waits for the ones in flight.

**Ending the tunnel when the account is lost.** `internal/auth` tells the nodes service after the
commit, never before and never for a refused change, when an account is disabled or a deletion is
requested (`auth.OnAccountEnded`: every tunnel of that person that began before the loss ends, whatever the
database says by the time the hook runs, so an account that was enabled again at once still loses
them and its computers reconnect; a tunnel that began after the loss is never ended by a late hook,
see the counts below), and when a person leaves or is removed from a workspace (`auth.OnMembershipRemoved`). A
person who takes a workspace off a computer in Settings does the same by `PUT
/api/me/nodes/{node}/workspaces`. The membership events and that route make the service read each of
that person's tunnels again from the database (`Service.Recheck`) and close the ones whose
node no longer serves any workspace, whose owner is disabled or being deleted or whose row is gone;
a read that fails closes the tunnel too, since a failed read gives no evidence of access. A
password change, a sign-in or a refused request calls nothing. These ends are at once; the five-second
read stays as the backstop.

**A connection that started before a loss is never usable after it.** Two counts live in the
database and go up **in the transaction that causes a loss**, so a change that rolls back or is
refused counts nothing: `users.node_loss_epoch` for a person (an account disabled, or a deletion
requested: every computer of theirs) and `nodes.loss_epoch` for a computer (it is removed, or it
loses its **last** workspace: the owner's own change that leaves it nothing, a member's removal and the
admins' switch, computers that are not connected included; leaving one of several workspaces, or an
empty set on a computer that had nothing, counts nothing). `POST /node/connect` reads both counts in the
same statement that authenticates the credential and the reservation keeps them. They are compared
again, against the database, at each step that makes the connection usable: before the reservation is
made (before the tunnel it would replace is touched), in the one `UPDATE` that writes the connection's
time and address (the count is in its `WHERE`, so the check and the write are one statement), when the
ticket is joined, before the health answer publishes the tunnel, and at every five-second read of a
published tunnel. A count that moved refuses there, even when the access came back since (an account
enabled again, a workspace granted again), and the gate retries; a count that cannot be read is
no evidence of access and refuses too, and so does a loss hook that cannot read it (apart from the
five-second read of a published tunnel, which keeps the tunnel). A connect that starts after the loss reads the new counts and is never stale. The
registry orders reservations of one computer by their counts: a reservation whose counts are behind the
one that holds the computer's place is refused (it never asks the occupant for its health or ends
it), and one whose counts are ahead of a stale occupant replaces it without asking whether it still
answers, so a request that passed its check before a loss and resumed after the access came back can
neither end nor outlast a newer tunnel. A connect answered before the commit of a loss is ordered
before it: its ticket cannot be joined after it, and the hooks below end its reservation.

After the commit the hooks mark the entries of the lost scope **lost** (a client taken earlier refuses
to dispatch, and `Client` and the home route see the computer offline) **before** the home
connection's grants are removed, which can wait for a stream to drain, and close them after, by object,
so a slow close never ends a newer reservation. A hook only takes the entries whose own count is behind
the database's, so a hook that runs late, after the access came back and the computer connected again,
ends the older connection and never the new one, and a hook's close of an older entry never refuses a
replacement that began after the loss. A computer's removal counts too (its row is already not live).
A home connection's grant keeps the counts of the row it was issued for, and every step that makes a
stream usable compares them: a stream that was waiting on its grant when the last workspace went and came
back is refused, and so is one whose five-second recheck reads a count that moved, while a grant issued
after the loss serves. A grant issue that spans a loss and its restore reads the row again once the grant
is installed and, when the counts moved, retires it and issues again. A stream also refuses a tunnel whose
counts are not its grant's, so a tunnel published after the restore never serves a stream that passed its
row check before the loss. A membership recheck ends only the grant it read and returns after that grant's
streams have left.

What is **not** covered: the instant between a loss's commit and its hook, in which a tunnel that had
passed its last check before the commit (published, being joined or being published, or a connect
whose answer is on its way) still serves or answers (the five-second read and the hooks end it, and the
ticket of such an answer cannot be joined), and the account events that end the tunnel anyway.

**Leaving one workspace of several.** The tunnel belongs to the node and the person; the
workspaces are what it may serve. When a person whose node serves workspaces A and B leaves A (or an
admin removes them from it), then in the same transaction that ends the membership, as the
scheduler's jobs are dropped (`0038` in [architecture.md](architecture.md#scheduled-work)):

- A is dropped from the node's list;
- A's `node_turns` rows are ended, so their tokens are refused from that moment, the node is told
  to stop those turns' process groups, and the server's pending approvals of those turns are
  deleted;
- A's tool calls, browser routes and relay answers are refused with `node_workspace_removed`;
- **the tunnel stays up**, and B's turns, tokens, approvals and browser go on untouched.

The tunnel closes only when the node's list becomes empty: the node stays confirmed, the server ends
the tunnel and refuses the next `POST /node/connect` with `node_no_workspaces` until the person
chooses a workspace again. The admins' switch of A turning off is the same: A's turns stop, B's go
on. The tests are named under [Testing](#testing).

**The upgrade's write deadline.** The 101 reply of `GET /node/tunnel` is written with a 15 second
deadline on the hijacked connection, which is cleared once the reply is written and before the
connection joins its slot. A client that does not read it, a deadline that cannot be set or cleared, a
reservation that ends and a server that drains each end the attempt with the socket closed, its upgrade
slot released and the ticket left usable until its own deadline. A peer that never reads can still have
the 101 accepted by its TCP buffer.

**What the server cannot do.** It cannot reach into a computer that is offline or gone. So:

- **the node stops what it runs when the tunnel is lost for good.** A dropped tunnel does not kill
  a turn (a sleeping laptop wakes, Wi-Fi blinks), and the node keeps the bounded event log so the
  server can read on by turn id after it reconnects, as it re-attaches to a container worker's
  turn. After a grace period (10 minutes by default) with no tunnel, the node stops every turn's
  process group (`TERM`, then `KILL` after 5 seconds). A node whose reconnect is refused with
  `node_revoked` stops everything at once: the gate tells the node on the link (the `stop`
  frame, below), and the worker's tunnel watcher, `Worker.WatchTunnel`, ends every turn and
  login on it without the grace and admits none afterwards. `taskto node run` builds the worker and
  starts that watcher for the life of each link, so a revoke ends the CLI turns of a removed computer
  at once; a tunnel that is only lost, with no refusal, keeps the grace period;
- **at start the node stops what an earlier run left**, before it waits for the gate to say whom it
  serves, so a server that cannot be reached does not keep it running, by the recorded group and the leader's
  start time, as `local` mode does (`<state>/turns/<turn>.pid`, [cli-workers.md](cli-workers.md#stopping-and-resuming));
- **removal does not erase the computer.** The conversation text the CLI saw, its session files and
  the working folders stay on the person's disk: they are theirs. `taskto node forget` removes the
  node's own state directory (config, sessions) locally, and `sudo taskto node uninstall` removes
  the gate, its account and the credential. The Settings text says that what was sent is not
  recalled.

## What runs as which user

| Process | User | Rules |
|---|---|---|
| The server and its sidecar | as today | unchanged |
| `taskto node install`, `taskto node pair` | root, by the person's `sudo` with a password | need a terminal; install creates the account, directories and service; neither runs a model's command or a CLI |
| `taskto node supervise` | root, the system service | holds no secret; starts the gate and the node over a socketpair, with environments built from nothing; restarts them; reads no network and none of the person's files |
| `taskto node gate` | the dedicated `taskto-node` account, started by the supervisor | never root; `NoNewPrivileges`; holds the credential; starts no process; listens on nothing, and has one peer, the node the supervisor started |
| `taskto node run` | the person's own OS user, started by the supervisor | refuses root; refuses to run without the inherited socketpair; makes itself undebuggable first; refuses a passwordless `sudo` or `doas` (`internal/privcheck`, the server's own start-up check, reused); refuses to run if the credential or the gate's directory is readable by its own account; no override in a release build |
| A CLI and what it runs | the same OS user | the helper (`taskto cli-helper`) starts it with a clean environment; refuses root; sets `no_new_privs` on Linux |
| Chrome | the same OS user | its own sandbox **on**; a dedicated profile; started by the node; `--remote-debugging-pipe`, never a debugging port |
| The home connection's `CONNECT` handler | the node process | dials through an `internal/egress` dialer |

**There is no OS boundary between a CLI and the person's files** on a node, but there is one between
the CLI and the node's credential: the gate's account. The first is `local` mode's semantics
([cli-workers.md](cli-workers.md#worker-modes): "there is no OS boundary between taskto users in
this mode", allowed because a personal machine has nothing to separate). The difference that
matters: in `local` mode the CLI's owner is the machine's only user *and* the server's data is
theirs; on a node, the person's whole computer is in reach of any command they allow: their SSH
keys, other projects, browsers. The things that make this acceptable are the rules of
[agent-safety.md](agent-safety.md), applied harder, and the gate, which keeps the one secret that
outlives a turn out of reach:

- the CLI **asks** before it acts, and the owner answers in the web app. A command they allow runs
  with everything their account can do. The prompt stops the first step an injection needs, which
  is all it can claim;
- the node **refuses `allow_all`** unless the person started it with `--allow-unprompted` on that
  computer. A turn the server asks to run unprompted runs as `ask`, and the owner is told why in
  the turn's output. The container worker can afford `allow_all` because its Unix user is boxed in;
  a person's laptop is not boxed in. Like all the node's local switches, this one is for a
  **remote** adversary (a hostile server, a stolen web session). Against a command already
  running as the person, a local switch is a speed bump: it can edit the node's own config;
- the working directory of a conversation is under the folder the person chose, and the read-only
  policy of [agent-safety.md](agent-safety.md#3-permission-prompts-unless-the-user-turns-them-off)
  (`internal/cliworker/policy.go`) lets only reads inside it through unasked;
- Codex's sandbox stays `workspace-write`, as in `local` mode (`internal/cliworker/helper.go` asks
  for `danger-full-access` only when the worker isolates users, which a node does not, and
  `prepare` defaults to `workspace-write`);
- the node refuses root and a passwordless `sudo`, so an injected command cannot use one.

**What is weaker than on Linux with the worker.** macOS has no `no_new_privs`
(`internal/cliworker/nnp_other.go` is a no-op). The node still refuses root and a passwordless
`sudo`, but a setuid program on the machine is not neutralised. The note says so rather than
claiming parity.

## The CLI turn on a node

**Where a conversation runs.** A CLI account slot gains a location: this server, or one of the
person's nodes. Only its owner sets it, only to their own confirmed node, and a conversation whose
workspace the node does not serve cannot use it. A conversation's CLI session lives where it ran:
changing the location starts a new session with the hand-off of the earlier messages, as changing
account does ([cli-workers.md](cli-workers.md#sessions)). When the selected computer is already offline, Windows
waits up to eleven minutes before a new turn. Other platforms report `cli_node_offline`. It never falls back to the server's own worker on its own: that would
send the conversation to another machine and another login without the person choosing it. With
switching on ([account-switching.md](account-switching.md#automatic-switching)) it moves to the next
account in the queue like any stopped account.

**The schema (migration `0120_node_cli_turns.sql`).** `cli_accounts.node_id`
is NULL for this server and a node's ID for that computer. It is `ON DELETE CASCADE`, never
`SET NULL`, because NULL means "this server": a deleted node row must not turn a computer's account
into a server account (`TestAComputerRowDeletedTakesItsAccountsNeverTurnsThemIntoServerAccounts`).
A trigger keeps the node the account owner's own, confirmed and not removed, and the account a
personal login for a CLI that runs there (`TestAccountOnAComputerIsAPersonalLoginOnTheOwnersPairedComputer`);
it fires only when the owner, CLI, shared account or node changes, so an account on a removed
computer can still be renamed or reconnected (`TestAnAccountOnARemovedComputerCanStillBeRenamedAndReconnected`).
Marking a node removed does not delete its accounts in the schema; deleting them in the revoke's own
transaction is the server's step in a later slice. `cli_accounts.generation` is a number no account
has twice, given at insert and again whenever the node changes, from a counter that is never lowered
and that names the account it last drew for, so a slot deleted and made again, a move from the server
to a computer and back, and a number drawn for an account that is gone are all different placements
and never reused (`TestAccountGenerationIsNeverGivenTwice`, `TestAccountGenerationGuards`,
`TestAGenerationDrawnForAnAccountThatIsGoneIsNeverGivenToAnother`); a turn pins the account's ID,
owner and generation. `cli_sessions.generation` is the account's generation of the session, kept
when a caller writes it and defaulted from the account when it does not
(`TestNodeCLITurnsMigrationKeepsExistingAccountsWorking`, `TestASessionKeepsTheGenerationItWasWrittenWith`).
`node_turns` is the server's record of what a computer runs: a row is the server's to write before
the start request leaves, and the database refuses to change it afterwards except to end it, so a
computer's word can change none of it; the code of the later slices has to write the row first and
decide which of a node's replies may touch it. Its deadline is written once and a row only ever ends
(`TestNodeTurnOnlyEnds`, `TestAnExistingExecutionCanNotBeReplacedByARowWithALaterDeadline`,
`TestAReplacementAttemptIsAllowedOnceForALostOneWithTheOriginalDeadline`). It is admitted only while
the computer, its owner, the granted workspace, the membership and the owner's own unarchived
conversation are all live, and only for the placement the turn was pinned to, account owner
included (`TestNodeTurnIsAdmittedOnlyWhileTheOwnerMayRunItOnTheirComputer`,
`TestNodeTurnRunsOnlyOnThePlacementItWasPinnedTo`), at most three at once per computer
(`TestAComputerRunsAtMostThreeTurnsAtOnce`). Removing a computer, taking a workspace from it, ending
a membership, disabling the owner, requesting their deletion and archiving or deleting the
conversation end its turns in the same transaction, and an ended turn is never reopened, not by
enabling the account or restoring the conversation
(`TestNodeTurnsEndInTheTransactionThatTakesAwayTheRight`, `TestEndedNodeTurnsStayEndedWhenAccessComesBack`,
`TestNodeTurnEndsWhenItsConversationIsArchivedAndStaysEndedWhenRestored`,
`TestWritesThatTakeNothingAwayLeaveTurnsOpen`). Removing or moving an account does not end its open
turns here; that is a step of a later slice. The view `node_turn_live` is that one predicate for the
open turns (`TestNodeTurnLiveIsTheOpenTurnsThatAreStillAdmissible`,
`TestNodeTurnLiveIsNotForAComputerThatChangedOwner`); a caller adds the time, since a trigger cannot
read an injected clock. The columns' kinds and bounds are checked by
`TestNodeTurnColumnsRefuseNullAndTheWrongKind` and `TestNodeTurnTextBoundsAreInclusive`; the
`NOT NULL` of the columns that the admission, pin and deadline triggers compare (attempt, node, user,
workspace, conversation, account, generation, CLI and slot) and the uniqueness of `execution` (its primary key, and
the unique `(turn_id, attempt)`) are also implied by those triggers and by the execution-name check, so
those tests check that a row with such a value is refused, not that each of those clauses refuses it
alone. The primary key's refusal of a NULL `execution` is its own guard and has its own case.

**Turns on a computer, server side (built; reachable once the node directory is set, which
`-paired-computers` with the CLI workers on and a server key does).** A conversation's turn on a computer account runs on that computer and
nowhere else:

- `pick` keeps a computer's account only if the computer is the caller's own live one and serves the
  conversation's workspace, and its own `/health` does not say the CLI is missing; an offline
  computer is still picked. A selected Windows computer gets a bounded wait before
  any files or prompt are sent (`TestWindowsNodeWaitBeforeStart`, `TestWindowsNodeWaitEndsWithRequest`).
  Other offline computers report `your computer is offline` immediately. The turn runs nowhere else (`TestOfflineComputerFailsThePickedTurn`, `TestACLIAbsentOnTheComputerIsNotPicked`,
  `TestAComputerIsScopedToItsWorkspaces`, `TestNoDirectoryNoComputerRuns`). With switching on, an offline
  computer is treated like a limited account and the turn moves to the next one in the queue with a
  notice; with it off nothing moves (`TestSwitchingMovesPastAnOfflineComputer`,
  `TestSwitchingOffDoesNotMoveAndNeverFallsBack`). Only an online computer with the CLI is a candidate
  (`TestOnlyAnOnlineComputerWithTheCLIIsACandidate`).
- The `node_turns` row is written first, with the pin of the choice and a deadline of
  `cliworker.DefaultTurnTimeout` from the server's clock that nothing changes afterwards. Only then
  does the start leave, as a `NodeTurnSpec` that carries the remaining time, the account's identity
  from the computer's own row, and no proxy, no credential of any account, no tools token unless the
  server mints node tools (then the one `ttn1.` token of this execution, below), and no other field the
  contract does not name (`TestTheRowExistsWhenTheNodeSeesTheStart`, `TestTheTTLIsTheRowsRemainingTime`,
  `TestTheComputerGetsOnlyTheContract`, `TestNoToolsTokenGoesToAComputer`). The pin is compared again under
  the account's lock and the row again right before the request, so an account that moved, a
  revoked computer or a stop that arrived in between sends nothing (`TestAPinnedTurnNeverReachesAMovedAccount`,
  `TestTheGoPinCheckHoldsWithoutTheTrigger`, `TestARevokeBetweenTheRowAndTheSendSendsNothing`,
  `TestAStopBeforeTheSendSendsNothing`).
- The server's own gates still apply to every server placement (`Usable` is asked again when a server
  account starts, so a computer's turn followed by a hop to a server account in two-user local mode
  is refused; `TestTheServersGateStillApplies`); a turn on a computer needs neither the server's CLI nor
  its one-user rule (`TestAComputerTurnNeedsNoServerCLI`).
- Reading a turn goes by its row, not the node's word: an ended row replays its recorded end and
  asks no one (`TestReplayOfAnEndedTurnStartsNothing`, `TestAnEndedRowReplaysWithTheDirectoryGone...`);
  an open row whose computer is offline is held for the wait budget below and starts nothing
  (`TestReplayWithTheComputerOfflineWaitsForIt`, `TestAnOpenRowWithNoDirectoryIsFoundAndWaitsForIt`); past its deadline it ends `expired` first
  (`TestAnExpiredRowEndsEvenWithTheComputerOffline`); a computer that does not know the turn, or a page
  the server refuses, ends it terminally with the stop still owed (`TestAnUnknownTurnEndsTheRowTerminally`,
  `TestAForgedPageEndsTheTurn`); a page that arrives after the row ended is dropped
  (`TestAPageHeldAcrossARevokeIsDiscarded`, `TestADoneThatLostToAStopUsesTheStop`); filtered events still
  advance the cursor and an instant empty answer is paced (`TestAFilteredTailStillAdvancesTheCursor`,
  `TestAnInstantEmptyAnswerIsPaced`); a session id the turn was not given is not recorded
  (`TestAForgedSessionIsNotRecorded`). A terminal end never starts a successor
  (`TestATerminalReplayNeverStartsASuccessor`), and a node record that cannot be read blocks a new
  segment (`TestAnUnreadableNodeRecordBlocksANewSegment`, `TestAChainLookupOnAnOfflineComputerEndsTheReply`).
- A stop ends the row first and then tells the computer; `stop_confirmed_at` is written only when the
  computer answers that the turn is over, and an offline computer leaves the stop owed
  (`TestStopEndsTheRowFirst`, `TestStopOfflineEndsEveryRowAndOwesTheStop`, `TestAStopThatIsNotOverStaysOwed`).
  A start whose reply is lost, canceled or suspect ends the row `failed_start` with the start marked
  unknown and its stop owed, and is never sent again (`TestACanceledRequestStillSettlesAStartThatLostItsReply`,
  `TestASuspectAcknowledgementOwesTheStop`).
- The owner's questions are merged: `Questions` adds the questions of every computer that has an open
  turn of the caller's in that conversation (an offline computer adds none and no error), a question
  that shadows a server question's id is hidden, and `Answer` reaches a computer only through the
  caller's own open rows (`TestQuestionsMergeTheComputersQuestionsAndAnswersReachIt`,
  `TestAShadowingNodeQuestionIsHidden`, `TestAServerOutageDoesNotBlockAComputersQuestion`).
- Every method of the strict client accepts only its own status and only a strict client
  (`TestEachNodeMethodAcceptsOnlyItsOwnStatus`, `TestEveryNodeMethodRefusesAContainerRemote`).

**Durability (built; reachable only with the rest).** A computer that goes away or restarts in the
middle of a turn does not lose it silently, and no turn runs twice by accident.

- *The boot id.* Before the row is written the server reads the computer's `/health` and records its
  `boot` in the row (`node_boot`, which the schema never lets change); no health, no row and nothing
  sent (`TestNoHealthNoRowAndNothingSent`, `TestTheBootIsReadFreshAtStart`). After the start reply it
  reads the boot again: a different one means the start may have landed on another worker, so the stop
  is sent at once, the row ends `failed_start` with the start unknown and nothing is replayed
  (`TestARestartDuringTheStartIsNotReplayedAndIsStopped`). A computer that answers 404 for a turn is read
  as having restarted, and the row ends `lost`, only when both boots are non-empty and different and the
  computer reports `linux` or reports `windows` with `previous` equal to `gone`. Other cases end the row
  `revoked` with the stop owed
  (`TestOnlyAChangedBootEndsALostRow`). macOS has no parent-death signal: the helper's kqueue watcher covers a node that dies while a turn runs, not a helper cut off before it
  wrote its record, so a macOS computer's restart is a terminal failure, not a replay.
- *The replacement.* A `lost` first attempt is replaced once, by the next replay of the turn, with a
  second row (`attempt` 2) that keeps the original deadline, on the same computer under the same
  account pin, while the turn is not stopped and the deadline has not passed. The prompt carries a note
  that the previous run was interrupted and may have run some steps already; the note comes first and a
  prompt at the size limit is cut to make room for it (`TestTheInterruptionNoteSurvivesAPromptAtTheLimit`). A second loss is final, and
  so is a `lost` row with no recorded boot (`TestALostTurnIsReplacedOnceAtTheSameDeadline`,
  `TestASecondLossIsFinal`, `TestALostRowWithNoBootIsNeverReplaced`, `TestNoReplacementPastTheDeadline`,
  `TestNoReplacementWhenTheAccountMovedOrWasRepinned`, `TestTwoReplaysStartOneReplacement`). The unique
  `(turn_id, attempt)` orders two replays: the loser follows the winner's row. A stop of a lost,
  unreplaced turn claims the second slot, ended `stopped`, so a stop beats a replacement even after the
  server forgot it (`TestAStoppedLostTurnIsNotReplaced`). Another user's replay finds no row
  (`TestAnotherUsersReplayFindsNoRow`).
- *What the reader sees.* Usage, events and the pin are those of the turn id; the computer's own name for
  an execution is `r2-<turn>` (the row keeps `<turn>~r2`), a valid node turn id that no ordinary
  turn's name can equal, since an ordinary one starts with `c` and a digit
  (`TestAReplacementsWireIdIsNeverAnOrdinaryTurnsId`, `TestAReplacementIsNotMistakenForAnOrdinaryTurnOfTheSameName`). The reader drops events
  at or below the last sequence number it saw, so a replacement's events sit above the first attempt's
  (`attempt - 1` times 20002), in strictly increasing order, and a recorded end's `done` has a fixed number above any real one; the
  server's own `interrupted` event resets the reader once, and a computer's is dropped
  (`TestAReplacementsEventsAndEndSitAboveTheFirstAttempts`, `TestAComputersInterruptedEventIsDropped`).
- *The wait budget.* While the tunnel is down, a turn holds its stream, polling, for 11 minutes from the
  first failure and never past the row's deadline; then it ends `revoked` with the stop owed
  (`TestAnOfflineComputerEndsTheWaitAtTheBudget`, `TestTheDeadlineBeatsTheWaitBudget`). A read of the
  computer started in that time is cut at the earlier of the two, and a page that arrives after the
  budget is discarded even if the computer is back (`TestAStalledReadEndsAtTheDeadline`,
  `TestAPageThatComesAfterTheWaitBudgetIsDiscarded`). A dropped tunnel
  resumes at the same cursor with no second start (`TestADroppedTunnelResumesWithoutAnotherStart`),
  removing the computer ends the wait at once (`TestRemovingTheComputerEndsAWaitAtOnce`), and a page that
  arrives at or after the deadline is discarded (`TestAPageAfterTheDeadlineIsDiscarded`). This replaces
  the `503` that an open row on an offline computer used to answer: the agent runtime reads any non-2xx
  as a final failure, so only a held stream lets it come back. A new turn on an offline computer still
  fails plainly.
- *The stop reaper.* A stop that could not be sent stays owed (a row that ended other than `done`, or
  whose start is unknown, with no confirmation) and `StartStopReaper` sends it again every 15 seconds,
  choosing the computers first and rotating between them, 16 rows per computer, one minute a pass, ten
  seconds a stop, and leaving a computer after its first transport failure of the pass. It selects by the
  row's own computer and user, never through an account's current placement, so the stop of a slot that
  moved goes to the old computer; it asks the link for exactly that user's own computer; and it writes
  nothing but `stop_confirmed_at`, only when the computer says the turn is over
  (`TestTheReaperStopsWhatIsOwedAndNothingElse`, `TestTheReapersStopThatIsNotOverStaysOwed`,
  `TestTheReaperWaitsForAnOfflineComputer`, `TestTheReaperNeverCrossesUsers`,
  `TestAMovedSlotsOldTurnIsStoppedOnTheOldComputer`, `TestAStopOwedAfterTheLastGrantIsRemovedIsStillSent`,
  `TestOneFailingComputerIsTriedOncePerPassAndOthersAreServed`, `TestTheReaperRunsOnItsOwnAndEndsAtClose`).
  When the last grant is gone the link may be too: the reaper skips it and the computer's own revoke and
  grace apply.
- *The session fallback.* For Claude and Grok the start carries a `fallback_session` that is a function of
  the row (its execution and start time), never of anything that rotates; the guard built when the server
  attaches again, even after a restart, accepts the recorded session or that one and drops any other
  (`TestSessionFallbackIsSentForClaudeAndGrokOnly`, `TestTheFallbackSessionIsFixedByTheRowAlone`,
  `TestAnAttachAfterAServiceRestartAcceptsTheFallbackSession`). Codex and OpenCode have none.
- Server accounts are untouched (`TestServerTurnPathsAreUnchanged`).

Limits of this part: a crash between the row's insert and the start request, or a second replay that
polls before the first start left, reads a healthy computer's 404 with the same boot as "does not have
the turn": the turn ends failed with the stop owed and the person sends the message again; no second
execution starts. A verified restart may repeat a prompt that had already finished its work, which is
why the replacement carries the note. Two concurrent starts of one fresh turn id can record the loser's
session before its insert fails. The last page's session, usage and Reconnect are written after the row
commits `done`, so a crash between them loses those side effects; usage is recorded once per turn id, by
the attempt that finishes. The wait holds the conversation's shared gate as a running turn does. A start
a computer receives late counts its time from arrival, so its turn may outlive the server's row by one
transit; the reaper stops it. The reaper runs on its timer, started with the activation below; `/health` and the turn routes are
the same worker, which the boot check assumes. A root turn named `x-s1` shares its worker id with the first
successor of `x`, as it does for the server's worker; the health cache is not tied to a connection; a
computer that answers with a 404 of its own is read as not having the turn; the session a guard checks is
the one in `cli_sessions`. There are no taskto tools on a computer yet.

**The server's seam.** `cliaccounts.Worker` ([`internal/cliaccounts/cliaccounts.go`](../internal/cliaccounts/cliaccounts.go))
is the interface a node implements through the tunnel's client, next to `localWorker` and the
container worker's remote. The existing `cliworker.Remote` cannot be used on a node as it is: it
decodes a reply with an unbounded `json.NewDecoder(res.Body)` and takes unknown fields. Over a
node it uses a client of its own, with a cap on every reply and a deadline on every call.

**The node's worker.** A `cliworker.Worker` in a node mode: no Unix users, homes under
`<state>/cli/`, a working directory per conversation at `<folder>/<node id>/c<conversation>` built
from numbers only and opened through an `os.Root` on the chosen folder (the way `access.OpenRoot`
opens a space's), never a path from the server or a model. A
node is paired with one server and one person, so one state directory serves one pairing; a second
needs a second `-state`, and a lock file (`<state>/node.lock`, an exclusive `flock` as
[`internal/lockfile`](../internal/lockfile) takes) keeps two copies of `taskto node run` off one
state. The CLI's config directory is the node's own (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`,
`GROK_HOME`), because the worker writes its hooks, MCP settings and approval hook there before
every run.

**Logins.** The CLI's own login flow, run by the node when the web app asks, with the URL and code
shown as for the worker. The first time on a computer the person signs in once more; their
everyday login is not read ([open question](#open-questions-for-the-owner)). Claude Code on macOS
keeps its login in the Keychain; whether a per-directory config gets a Keychain item of its own is
the same unverified point as [cli-workers.md](cli-workers.md#open-questions) lists.

### A turn ended on the computer

When the person quits the desktop app, or stops its client, and agrees that running work ends, the app
gives the node the order *end* ([desktop-app.md](desktop-app.md#processes-and-trust)). The node then:

- starts nothing new, and writes the ids of its turns to `ended-turns.json` in its state directory before it stops
  them: running ones, and finished ones whose end the server may not have read. The file holds the person's number, the turn's id
  and a time, at most 256 turns, each for 24 hours, and nothing of the conversation;
- stops them as a stop from the conversation does, and gives a server that is listening up to 2 seconds to read the end.
  Quitting never waits longer for the server.

The next node process answers the events of such a turn with its end, `stopped`, instead of the `404` that means a
restart, so the row ends as stopped and no replacement is made. It is an ordinary page of events, which every server
that pairs computers reads. It starts no turn of that id either. A file that is missing or can't be read ends nothing: the turn is
then treated as after a restart. If the computer stays away longer than the server waits for it, the turn ends as failed and doesn't run again either.

The conversation says "this turn was stopped on the computer it ran on" (`TestATurnThePersonEndedOnTheComputerIsStoppedAndNeverRunsAgain`,
`TestATurnAPersonEndedIsStoppedAlsoForTheNextNode`, `TestEndingWaitsUntilAServerThatListensHasHeard`,
`TestADamagedOrOldListOfEndedTurnsEndsNothing`). A node that ends without the order, by a crash, a signal, a logout or an
update, writes nothing (`TestATurnThatACloseCutOffIsUnknownToTheNextNode`, `TestATurnThatACrashOrALogoutCutOffStillRunsAgain`).

### Choosing a computer's agent in a chat

The account menu of a new chat and the model menu of a conversation list the person's own computers, each with its
Claude Code, Codex and Grok Build ([the route](api.md#get-apiworkspacesworkspacecomputer-agents)). Picking one that is
signed in puts the conversation on that login. Everything else leads to its next step from the same menu:

| What the menu says | What picking it does |
|---|---|
| Not signed in, or signed out | looks for a sign-in on the computer first, then opens the sign-in there; once it is done, the login is selected |
| Not installed | says where to install it, and checks again |
| Offline, paused, refuses new work, not answering | says why and what to do at the computer, and checks again; nothing on the page resumes a computer or accepts its rules |
| Waiting for you, not used in this workspace | the same dialogs as Settings → Your computers, with the password |
| Not allowed by the agent policy | nothing: it can't be picked |

The menu comes back when a step is done. Only the person's own conversations have it, Antigravity is never in it, and
the workspace's switch, account mode and agent policy decide before any computer is asked.

**This computer.** A browser shows a computer by its name. The [desktop app](desktop-app.md)'s window also offers
**Connect this computer**, and says *This computer*, first in the list, for the one it runs on: [the app tells it
which](desktop-app.md#which-computer-the-page-is-on). While the app can't tell, as before the computer is accepted or with an older version, the page
goes by what it remembers for that person in that window: the only computer that appeared after they pressed **Ask the app to connect**, if it runs the same
system. When neither says, the page shows names only.

### Signing in on the computer itself

When a sign-in from the web app fails, the failed screen says why, from a closed list that the web
app translates ([api.md](api.md#post-apimecli-accountsaccountlogin)), never in the CLI's own words.
The node answers the reason on a route of its own, `GET /logins/{user}/{cli}/reason`, with the
attempt it is of, since the other replies are parsed strictly: a computer that doesn't know the
route answers `404` and the screen says only that the sign-in failed.

The screen then shows one command to copy, `taskto node login <claude|codex|grok> [--account <n>]`,
for the computer's own terminal app. The command shown names the program by its full path, where the
install put it for that system, since no install adds `taskto` to `PATH`; a node started by hand from
another folder uses that program instead. It runs that CLI's own login, the same fixed command the web
app starts, with the person's keyboard and screen, in the folder taskto keeps for the account.
Nothing typed or shown crosses the server.

- It runs as the person and refuses root, a CLI outside the list and an account number outside 1
  to 9, before it opens the node's state.
- It runs the program the node itself would run (the same folders, the same check that nobody else
  can change it), with `no_new_privs` on Linux and an environment built from nothing. `TERM` is the
  only thing it takes from the terminal, and only when it looks like a terminal's name.
- It finds the folder from the account the computer is paired with. On a computer that has not
  stored one yet it says to connect the account in the web app first.
- **One sign-in of an account at a time.** The node and the command take the same lock, a file per
  CLI and account number in the node's state (`login-locks/`). The second is told one is in progress
  (`409 cli_login_in_progress` in the web app). The lock is the operating system's, so it ends with
  the process that holds it.
- **The command never says the account is connected.** The person presses **Check again**, the
  server asks the CLI's own status on that computer, and only a yes connects the account. That also
  saves an account that was never connected before, on that computer, and a turn that waited for the
  sign-in goes on. For Grok Build the status only says that its credentials file exists, so a
  revoked sign-in that left the file behind can answer yes; the next turn then asks for the sign-in
  again.
- The screen also names the person's other connected accounts and, where the workspace's mode allows
  it, the shared ones. It moves nothing.

#### Signing in in a terminal

A person away from the computer can open the same command from the browser, in a
[terminal](#a-terminal-on-the-computer) that runs it in place of a shell, on Linux and macOS.

- It is offered where a sign-in on that computer failed, in Settings → CLI accounts and in a
  conversation that waits for a sign-in, under the command to copy. It isn't offered where the server
  allows no terminals or the computer can't open them. The page shows it in place. Hiding it leaves
  it running, and the desk's terminal menu goes back to it, as the same button does while the failed
  sign-in is still shown. An account disconnected while the terminal ran isn't connected again by it.
- It needs every switch a shell needs, the one at the computer included, and the same password. It
  has the same limits, lease and endings. With terminals off, the command above is the way.
- The server sends the CLI's name and the account's number and nothing else. The computer refuses a
  name that isn't `claude`, `codex` or `grok` and a number outside 1 to 9, and puts them into a fixed
  command, `taskto node login <cli> --account <n>`, that its own program runs. There is no shell in
  that terminal: what is typed goes to the CLI, and the terminal ends with the command.
- The lock, the check of the program and the folder are the command's, as above. A sign-in that is
  already in progress is said in the terminal, which then ends.
- When it ends, the server asks the CLI's own status on that computer once. A computer that is away
  at that moment isn't asked again: the person presses **Check again**. The page asks too, once, to show the answer:
  signed in, or still signed out.

The command runs on Linux and macOS. On Windows the reasons and **Check again** work, the command
refuses, and the web app doesn't offer it.

**The environment** is built from nothing, as the worker builds it: `PATH`, `HOME`, `LANG`,
`TMPDIR` (inside the state directory), the CLI's config directory, the switches that turn off
auto-update and telemetry, and `TASKTO_TOOLS_TOKEN` for the turn. The node's credential is never in
it, and no server or workspace secret is (there is none to send).

**Permissions** work as in [agent-safety.md](agent-safety.md): the CLI's hook (`taskto cli-approve`)
asks the node on a Unix socket in the state directory (mode 0600), the node adds a `permission`
event, the server lists it to the owner and passes the answer back. Only the conversation's owner
can see or answer a question. The 20-minute limit and the fail-closed hook are the same. These
questions are for the CLI's own tools and commands. The node's hook is not trusted to enforce
anything for taskto's tools: for those it answers at once, and the **server** asks and checks
([below](#approval-of-tasktos-tools-enforced-by-the-server)), so the owner sees one question for a
call, not two.

### Tools back to the server

The CLI's MCP settings point at a relay on the node: `127.0.0.1:<random port>`, passing each call to
the gate, which sends it to `POST /node/mcp`. **The relay holds the server's turn token, not the
CLI.** The node makes a random token for the turn and puts that one in `TASKTO_TOOLS_TOKEN`; the
relay accepts only it and sends the server's token with the call, and the gate adds the node's
credential. So the server's token is never in the CLI's environment or its files. The server's token
passes through the node process's memory (the relay and the gate), which the node's protections
against reading it are built for; the relay's registration is removed when the turn ends, which
revokes the lookup and cancels what is waiting, and does not erase the memory. The
relay's token is worth nothing off the node and nothing once the relay stops with the turn. The
server's token is the turn-scoped one that [agent-safety.md](agent-safety.md#2-no-secrets-in-an-agents-environment)
lets a CLI hold; the credential, which outlives every turn, is the gate's alone. A token that
leaves the server can still be read by whatever runs as the person, so it is bound to the node:

- a turn's tools token on a node is a kind of its own, `ttn1.`, sealed with the server key under its
  own purpose (`nodeToolsClaims` in
  [`internal/cliaccounts/nodetools.go`](../internal/cliaccounts/nodetools.go)): the computer, the
  execution, the person, the workspace, the conversation, the person's identity, the row's nonce
  and the row's deadline. It is minted once, when the server starts the execution, and it is the one
  token of that execution: nothing rotates it while the turn runs. A node token is refused at
  `/cli-mcp`, and a server turn's `ttm1.` token is refused at `/node/mcp`;
- `/node/mcp` needs the credential and the token together, and the credential's node must be the
  token's node;
- **the server asks itself, not the node, whether the turn is still running, and it keeps the
  deadline itself, durably.** For a container worker the check "the worker must still be running
  the turn the token names" asks the worker. A node's answer cannot be trusted: a node that says
  "still running" would keep a token alive. So the server has a table of its own, `node_turns` (turn
  id, node, user, workspace, conversation, `started_at`, `deadline_at`, `ended_at`, the token's
  nonce). The row is inserted before the start request is sent to the node (a start that fails ends
  it), with `started_at` from the server's clock and **`deadline_at` = `started_at` +
  `cliworker.DefaultTurnTimeout`** (30 minutes; the worker's own timeout setting does not feed it).
  The start carries the time left on the row, which the node anchors to the receipt of the request
  and uses as its own limit; the node's timer cannot extend what the server admits. Triggers refuse
  any later change of a row except ending it once, recording a lost start or a confirmed stop, and the unused one-step change of the nonce with `tools_seq` on an open row, so `deadline_at` is written once and
  never moved: not by a re-attach, not by a node's `done`, not by any code path. A token is accepted
  only while its row is open, the deadline has not passed and the token's nonce and deadline are the
  row's, read from the database on every call.
  **The token ends with its turn's row or its deadline, and nothing else.** The row ends when the
  turn is stopped or done, or when a loss of access ends it (the dispatch check below); at the
  deadline the token is refused at once, and the row is marked `expired` by the next call or new
  turn on the computer that finds it past its deadline, so the row itself may stay open for a while; the node finishing a turn withdraws the node's own registration at once, and the server
  learns of the finish when it reads the turn's end or the deadline passes, so in that interval the
  server's token still matches an open row and the node's own credential check still applies. There
  is no swap and no rotation of a token while a turn runs, and the schema's `tools_seq` column and its
  one-step trigger, which came with the first migration and which nothing uses, are not part of the
  contract (a merged migration is not edited).
  **A server restart does not stop a node's CLIs**: the tunnel drops and the node keeps the turn,
  as it does for any lost tunnel, for the grace period. The table is durable and the token is
  sealed with the server's persistent key and carries no state of the server's, so a restart changes
  nothing: the relay keeps the one token it holds, which still matches the open row. When the node
  reconnects, the sidecar's replay of `cli_turn` re-attaches the turn by its id (the replay rule of
  [cli-tools.md](cli-tools.md#the-token)): the server looks the row up, refuses a turn whose row is
  ended or past its deadline (and tells the node to stop it), and otherwise attaches to the running
  turn, mints and sends no token, and moves no deadline. The request carries no start, deadline or
  timeout from the node, and its body is decoded strictly; if the server is not back within the
  grace period, the node stops the turn. **So a turn with one minute left when the server restarts
  has one minute left after it.** When the **node** restarts, its relay is empty and the old
  registration is gone with it; the server marks the row `lost` only when both boots are known and different and the
  computer is Linux or Windows with `previous` equal to `gone` (a macOS computer's restart ends the row `revoked`, see
  the replacement rule above), and a replay then starts a **new execution**, a new row with a new nonce and a
  new token, whose deadline is the first row's. The old token is not accepted for the new row, and
  a second loss is final. Rows are kept a day after the turn ends and then swept. The tests are named
  under [Testing](#testing);
- the call then acts as the conversation's owner in the conversation's workspace, with each space
  checked by `access.Checker`, exactly as the other endpoint does.
- **a space whose admins turned offline downloads off is refused on a node.** The server marks every
  call that comes in at `/node/mcp` as a computer's (`agenttools.Caller.OnComputer`, set by
  `mcpserver.ForNodes`), and `access.Checker` then answers `403 space_kept_off_computers`
  (`access.ErrKeptOffComputers`) for such a space in every check a tool makes (`Check`,
  `CheckTx`, `CheckWith`, `CheckMemberTx`, `CanRead`, `CanWrite`), and leaves it out of `Readable` and
  `Manageable`, so `list_spaces` and the searches that span spaces don't show it. That covers every tool
  that reads or writes a space's documents, boards, cards, apps and records. It is the same
  `offline_downloads` column that stops an app's download for offline use
  ([offline.md](offline.md)), read again on **every call**, never kept from the start of a turn: an
  admin who turns it off ends the node's access to the space at the next call. The refusal is given
  only to someone who could read the space; a person who can't read it, in the same workspace or
  another, still gets the plain `not found`. A turn on the server, on the CLI worker, an access
  token's calls at `/mcp` and the web app never set the mark and are unchanged. A change to such a
  space is refused the same way **before** the owner is asked: the server checks the space the tool
  names (`space_id`, `destination_space_id`, `board.space_id`) through `access.Checker` again on the
  call, ahead of the approval, so no question is asked or recorded, and an approval the owner gave
  earlier is left unused when an admin turns the downloads off meanwhile. A space the person can't
  read is not checked there and is the plain `not found` at the tool, as before; a turn that runs
  under allow all never asks, so the tool itself refuses it.

### Approval of taskto's tools, enforced by the server

The pieces this and the built-in agent's approvals share (the hash over canonical JSON, the
target generations, the summary and the caps) are in `internal/toolapproval`, which the code
below calls; only the table, the turn's binding and the answer route are the computer path's own.

The server treats the node as untrusted, so the owner's Allow for a taskto tool that changes
something is asked and checked **by the server before the tool runs**, never left to the node's
hook. It is part of the first slice that relays tools (the one that adds `/node/mcp`), not a later
hardening: without it a modified node could post `write_doc` or `create_card` straight to
`/node/mcp` with a valid credential and token, and nobody would be asked.

- `/node/mcp` accepts a closed set of JSON-RPC methods (`initialize`, `ping`, `tools/list` and
  `tools/call`) and refuses a batch, so no call travels beside an approved one.
- A `tools/call` of a tool that is `read_only` in `tools.json` runs, as it does at the other
  endpoint. The server reads that flag from its own `tools.json`, never from the node's word. So
  does any call of a conversation whose `cli_permissions` is `allow_all`: the owner's choice, read
  from the server's database. Neither skips the approval of a tool whose class the workspace's agent policy makes mandatory
  (`approval_classes`, [agent-policy.md](agent-policy.md#cli-turns-and-paired-computers)): that tool is asked even under
  `allow_all` and even when it is `read_only`, with this same table and retry; a class that is not mandatory is unchanged.
- Any other call (`write_doc`, `create_card`, …) needs an **approval** of that exact call. With none,
  the server stores a pending row in `node_tool_approvals` (migration 0125: an id `na_` and 128
  random bits, the execution of the turn, user, conversation and tool, a SHA-256 over the tool's name
  and the call's canonical arguments, the generations of the spaces the arguments name, a summary
  the server makes from the arguments it received, the state, and an `expires_at` that is the
  sooner of 20 minutes and the turn's deadline) and refuses the call with status `409` and a tool
  result whose `structuredContent` is `{"code": "node_tool_approval_required", "approval": "na_…"}`
  (no response header crosses the gate, so that is the one place the relay reads the id). The tool
  does not run. An identical live call (same tool, arguments and target spaces, pending or allowed)
  gets the same row (the spaces an argument names are `space_id`, `destination_space_id` and a
  `board`'s `space_id`, found the way the tool reads its arguments, whatever the capitals of the
  key); at most 8 questions wait per turn and 32 per person, and a turn keeps at most
  128 rows. Until the server's activation serves the poll
  (`cliaccounts.Service.ServeNodeApprovals`), a change is refused with `node_tool_approval_required` and
  no id and no row is written. A `delete_doc` is asked only with a `base_version` that is a string, and
  the targets of a call that names a `path` or `from` include the newest removal of that path in the
  space (`document_removals`), so an approval is for the document as it was and not for one made again
  at the same path, even with the same bytes. A row whose time ran out is marked `expired` before a new question is made, so the old
  id never runs and the 128 count is not reset.
- **What the owner is shown** is the summary: every argument that is not free content first (key
  and value JSON-escaped, with control and bidirectional characters written as escapes, each cut
  at its own share with its cut marked), then the content fields with what is left, then the
  hash's first 8 digits, all within 2 KiB. A value that is not content (a path, an id, a version)
  is shown whole or the call makes no question, and an object or list is shown as one quoted,
  escaped text, so a control character inside it is an escape too. A call with more than 16
  arguments, or arguments that are not one object, makes no question. The summary is the call's arguments of the owner's own turn: it
  is kept until the turn ends or an hour after it expires, shown only to that owner, and never sent
  back to a computer (the poll answers a state word); the worker's own permission events already
  carry the same kind of input to the owner. Nothing is scrubbed for secret-looking text.
- **The owner sees it where they see the others.** The conversation's list of questions
  (`GET …/conversations/{conversation}/cli-permissions`) gives, for a turn on a node, the server's own
  pending rows beside the worker's, and the owner answers with `POST …/cli-permissions/{id}`
  (Allow or Deny), which is the conversation's owner's alone (another person gets `404`) and is
  CSRF-guarded like every answer. **No node route can set an answer.** The whole `na_` prefix is
  the server's: an id that starts with it goes only to this table and never to a worker or a
  computer, and a question a worker or a computer reports with such an id is dropped. A computer
  that doesn't answer within five seconds doesn't hold the list, and the server's rows are read
  after those waits, from the live turn.
- **The relay waits for it.** It holds the CLI's call open and polls the row's state with
  `POST /node/mcp/approvals/{id}` (credential and token as always; the reply is `{"state": …}` with
  `pending`, `allowed`, `denied`, `used` or `expired`, read in one statement with the turn's own
  admission, and the same uniform refusal for an id that is not this turn's). On Allow it sends the
  same call again with `X-Taskto-Approval: <id>`. The server runs it only if one statement succeeds:
  the row is allowed, not expired, and names this execution, user, conversation, tool, arguments'
  hash and spaces as they are now, and the turn is still open; that statement marks the row used,
  and the tool runs **after** it commits, so one answer runs a call at most once (a crash in
  between costs the agent a retry and a new question, never a repeat). A call that carries an id
  needs that claim even when the conversation allows everything now. Anything else is the tool
  result `node_tool_approval_refused`. The relay has no way to withdraw a question (the wire has no
  such operation): one left behind by a closed call stays until it expires or the turn ends, and its
  Allow runs nothing unless a call carrying it arrives. A modified node that skips the relay gets
  the same refusals from the server.
- **No double question.** For a turn on a node the node's hook answers a taskto tool's question at
  once, as it does for a read-only one, since the server asks. A node that asks anyway, or does
  not, changes nothing: the server decides.
- **Rows go with the turn.** A trigger deletes an execution's rows in the statement that ends it
  (every ending sets `ended_at`: a finish, a stop, the person leaving a workspace, the computer
  removed, the person disabled or deleted, the conversation archived or deleted, the account removed
  or moved), the foreign key deletes them with their turn row, and a question made after that hour
  deletes the person's rows that expired more than an hour before (a turn that passed its deadline
  without anything recording its end leaves them until then). A restored grant or membership brings
  nothing back. The audit log has no event for an answer, as the worker's permission answers have
  none: it is the owner's own conversation's question for one call. The tests are named under
  [Testing](#testing).

**What the token is worth on a node.** A node, or a command on it, can use a live turn's token to
call taskto's tools as the owner, in that conversation, until the turn ends. A read-only tool runs;
**a tool that changes something waits for the owner's Allow, checked by the server**, so neither a
command nor a modified node can write on the strength of the token. That is less than a command on
the container worker can do with its token, which skips the question
([cli-tools.md](cli-tools.md#the-token)): on a node the question is the server's. It still never
reaches another person's data or another conversation, and it ends with its turn's row or its
deadline, at most 30 minutes after the turn started.

### The working folder of files

A conversation's folder of the person's files (`files/`, [cli-files.md](cli-files.md)) is made on the
node by the node's own worker, as the person's OS user, inside the conversation's working directory
under the node's state directory (`<workdir>/<pairing>/c<conversation>`), the directory the node already
holds open for the turn. The helper ops are the container worker's (`filesput`, `filescollect`,
`filesremove`), started with that directory as a held file descriptor (`HeldDir`) instead of a home, so
they refuse links, hard links, pipes, escaping and reserved names, and the limits, exactly as there.

- The routes are behind the identity header and the paired user, with no query and a closed path
  (`TestNodeFilesAreOnlyForTheNodesOwnPerson`, `TestNodeFilesOfAnotherPersonNeverBindAnUnboundNode`); a put binds
  the pinned account as a turn start does, a collect or remove on an unbound node finds no folder, and a
  conversation with a turn running or its process group held is refused with a busy answer.
- The server's side is `cliworker.Remote` built with the strict client: a 200 only, every reply
  one JSON value of the route's shape with no unknown field, a put reply checked (`PutResult.check`), a
  collect stream bounded by the limits plus a fixed allowance and then read by `clifiles.ReadCollected`,
  which refuses bad names, private paths, duplicates and anything over the limits again, so a node's
  stream is never trusted. The node of another person is never asked: `cliaccounts.NodeFiles` resolves
  the node by the person's own id, and `clifiles` always asks as the turn's owner.
- A node that is offline keeps its conversations' rows and their unsaved changes; the next `Prepare`,
  the cleanup job and a release try again, and the turn that finds it offline runs without files and
  says `unavailable: computer`. A node that is removed drops the rows with it.

#### Resumable uploads

A file over 32 MiB is not sent in the put's tar stream. The server sends it in chunks, and a cut
connection loses at most one chunk ([paired-computers-user-mode.md](paired-computers-user-mode.md#files)):

- `POST …/uploads` takes `{path, size, sha256}`, checked by the names rules (`checkFilePath`) and
  the per-file cap (`files.max_upload`, 4 GiB), and answers `{id, offset}`. The same path, size and
  hash again answers the same id and the bytes already held, so a retry after a dropped tunnel or a
  restart of the node resumes.
- `PUT …/uploads/{id}` carries one `Content-Range: bytes a-b/total` (at most 8 MiB, the length
  equal to the request's) and appends only at exactly the held offset, which is the partial file's
  size; another offset is a `409 upload_offset` whose body carries the held offset, and a body cut
  short keeps what arrived. Two appends to one upload never run together.
- `POST …/uploads/{id}/finish` hashes the partial file, refuses a size that isn't the declared one
  (`409 upload_offset`), deletes the partial file on a hash that isn't the declared one
  (`422 upload_hash`), and links the hashed file into the copy folder (the put's
  `X-Taskto-Copy-Key` claim) with no replacement (`409 upload_exists`, which the server treats as
  a failure and never answers by deleting anything). After the link it checks that the file
  at the destination is the very file it hashed and that it didn't change, and undoes the link
  otherwise. A finish repeated for an upload that was published answers the same result while that
  file is still the one at the destination, so a lost answer is not a conflict.
- Partial files are `<work>/<pairing>/.partial/c<conversation>/<id>.part` and `<id>.json`,
  outside the conversation's own directory, which is the CLI's working directory, and never under
  `files/`, so neither the CLI nor a collect sees half a file. They go after 24 hours without a
  write (a sweeper runs while the node is up, and a stale upload can't be appended to or finished),
  with the conversation's folder (`DELETE /files/{user}/{conversation}`, which waits for uploads in
  flight and fences new ones), and at node start, which also drops strays and malformed files and
  takes back the valid ones. A reservation is released only after its bytes are unlinked, and a
  failed unlink is retried.
- Staging is bounded: a start reserves the declared size against `files.max_staging` (8 GiB) and
  at most 8 open uploads, under one lock, and a finish, a refused hash, an expiry or a folder's
  removal releases it; a start that doesn't fit is `507 upload_full`.
- The routes are behind the identity header and the paired user, take no query, refuse a
  conversation with a turn running, and run in the node's own process (no helper): the
  conversation's directory is opened as an `os.Root` and every step goes through it. The server's
  strict client checks every reply again (`UploadStart`, `UploadAppend`, `UploadFinish`), and
  `clifiles` verifies the SHA-256 of the bytes it reads against the one it declared. The
  Windows node has no uploads yet (`ErrUnavailable`), and an older node answers `404`: the server
  then remembers it for ten minutes and sends every file in the tar stream.

### Shared folders

A person can give the agent a folder of their own computer to read, and, if they choose, to write.
It is not the whole disk: the server never reaches a path, only a folder the person named on the
computer and then shared on the server, and every request goes through an `os.Root` opened on that
folder alone (`internal/nodefolders`).

**The list lives on the node.** The folders are the `folders` section of `<state>/node.json`, a list
of at most 16 objects with exactly `id`, `label`, `path` and `write`, read strictly like the other
sections (a missing or extra field, a duplicate id, a relative or unclean path, a label with a
control or bidirectional character, or a 17th folder makes the file invalid). There are none by
default, and the section is changed only on the computer:

```
taskto node folder add <path> [--write] [--label <name>]
taskto node folder list [--json]
taskto node folder remove <id>
```

In the desktop app, *Choose a folder…* in **This computer** picks the path in the system's dialog and runs the same `add`
([desktop-app.md](desktop-app.md#files-and-folders-from-this-computer)).

`add` resolves links in the path once, refuses what is not a folder, is read-only unless `--write` is
given, makes the 16-digit hexadecimal `id` itself, and refuses a folder that holds the node's own state
directory or sits inside it (so `~` is refused: the state keeps the node's credential), checked
again every time the list is read, so a hand-edited `node.json` can't serve it
(`TestTheNodesOwnStateCanNeverBeShared`, `TestAHandEditedFolderOverTheStateIsNotServed`).
The check is by what is opened and not by the path's text: every request opens the folder, and
`nodefolders.Guard.Admit` then compares the opened directory's device and inode with the state
directory and with each directory above it, in both directions (the directories above the opened one
are reached from the opened handle itself, by `..` relative to it, and never by resolving the saved path
again, so a path swapped after the open is not what is checked; `TestAdmissionChecksTheHeldDirectoryAndNotTheCurrentPath`;
they are opened for search only, `O_PATH` on Linux and `O_SEARCH` on macOS, so a directory the person can search
but not read does not stop a folder below it, `TestASearchOnlyAncestorDoesNotStopAFolderBelowIt`; walking `..` crosses a mount
point through the mounted location, so a bind mount of a directory below the state could hide where it comes from,
and making one needs root on the computer, which is outside the user mode's threat model: an accepted limit), and with the directory the saved
path names now (`TestADirectoryThatIsNotTheOneNamedIsRefused`), and refuses a saved path that has
a link in any step, so a folder swapped for a link to the state, or to anything else, is
`folder_gone` before a byte is read or written (`TestAFolderReplacedByALinkToTheStateIsRefused`,
`TestAFolderThatHoldsTheStateIsRefused`, `TestAFolderInsideTheStateIsRefused`,
`TestAFolderBehindALinkedParentIsRefused`, `TestAFolderTurnedIntoALinkToTheStateIsNotServed`), and
a name that differs only by case on a filesystem that ignores it is the same directory
(`TestTheStateIsRecognisedByIdentityAndNotOnlyByName`). A folder
added here is only offered: it does nothing for the agent until the person shares it on the server
(see below). On Windows the same three commands work and the identity check is made on NTFS
([paired-computers-windows.md](paired-computers-windows.md#shared-folders-on-ntfs)).

**The node's routes** are `/folders/users/{user}…` on the worker API, behind the identity header and
the paired user, with no query (`TestAnotherPersonsRequestIsRefused`): `GET` lists `{id, label,
write}` and never a path, and `POST …/{folder}/list`, `…/read` and `…/uploads` take JSON, with `PUT …/uploads/{id}` and
`POST …/uploads/{id}/finish` as for the working folder. Each request reads `node.json` again, finds the
folder by its id and opens `os.Root` on its path, so a removed folder is refused at once with
`folder_gone` (`TestARemovedFolderIsRefusedAtOnce`).

- **A path is relative to the folder and checked twice.** The node accepts only a clean, slash
  separated, relative name (no `..`, `.` element, empty element, backslash, NUL, or more than 1024
  bytes; `TestAPathOutsideEveryFolderIsRefused`, `TestRelativePaths`), and `os.Root` then refuses
  any step that leaves the folder, a link included: a link whose target is outside is listed as a
  `link` of no size, and reading, listing or writing through it answers `outside`
  (`TestALinkOutOfAFolderIsNotFollowed`). A write never changes a file outside the folder by way of
  a link, and no link inside the folder is a way into the upload area: a path that passes through a
  directory that is the upload area, by whatever name, is `invalid` (`TestALinkToTheUploadAreaIsNoWayIn`).
- **Read-only is enforced on the node and again by the server.** A write to a folder whose `write`
  is false is `read_only` and creates nothing, not even a staging area
  (`TestAReadOnlyFolderTakesNoWrite`).
- **Downloads are streamed in chunks and checked.** `read` returns at most 8 MiB of a regular file
  with the file's size and the SHA-256 of the bytes it sends, and the server's client hashes what
  arrives and refuses a mismatch (`TestAReadWhoseBytesDoNotMatchTheirHashIsRefusedByTheClient`);
  `Download` reads chunk after chunk and ends with `changed` if the size moves meanwhile
  (`TestADownloadOfAFileThatChangesIsRefused`, `TestADownloadStreamsChunksAndChecksThem`).
- **Writes are the resumable uploads of [the working folder](#resumable-uploads)**, with the same
  chunk (8 MiB), `Content-Range` and offset rules, and the same hash check, into a folder's own
  hidden area (`.taskto-uploads` at its root, never listed, never reachable by a path). A start declares `{path, size, sha256,
  overwrite}`; the upload's id is derived from them, so the same declaration after a lost
  connection or a restart resumes at the bytes already held (`TestALargeFileUploadsInChunksAndResumesAtTheHeldOffset`).
  Finish only verifies: it hashes the part and deletes it when the hash is not the declared one
  (`TestAnUploadWithAWrongHashIsRefusedAtFinish`), and marks it verified. Nothing is published until the
  server's separate `commit`, which refuses a part nobody verified
  (`TestACommitOfAnUploadNobodyVerifiedPublishesNothing`); the server's client lets its caller put a gate
  around that one request, so the share can be checked again right before the file appears
  (`TestAnUploadIsPublishedOnlyByTheCommitAndTheGateCanRefuseIt`).
- **The upload area is the node's own or it is refused.** The node creates the area with an exclusive
  `mkdir` and writes a mark into it (`area`, a random token, created exclusively); every upload's record
  carries that token. A directory of that name that exists without the mark is never adopted, swept or
  written to: the upload is refused with `staging_foreign` and every file in it is left as it was (an
  empty directory is taken over and marked), `TestAnExistingUploadAreaIsNeverAdoptedNorSweptNorUsed`,
  `TestAnEmptyUploadAreaIsTakenOverAndMarked`. Each request opens the area through the folder's `os.Root`
  without following a link, checks that the directory it opened is the one it named, that the mark is the
  upload's token (`TestAnUploadWhoseAreaMarkChangedIsRefused`) and, while the node runs, that it is the very
  directory (device and inode) the start created, so an area swapped for a link or a copy after the start is
  refused (`TestAnUploadAreaSwappedForALinkAfterTheStartIsNeverFollowed`,
  `TestAnUploadAreaReplacedByACopyAfterTheStartIsRefused`). The node removes or counts only the files it
  names itself (a 32-digit hexadecimal name ending `.part`, `.json`, `.done` or `.ready`, regular files,
  never a link) inside its own area, those unused for 24 hours at the next start; at most 8 uploads and 8 GiB are
  open per folder.
- **Commit checks the bytes it publishes.** It opens the part once, checks that the open file is the
  regular file the area names, hashes the bytes through that descriptor and refuses
  (`upload_hash`) a part that is not the declared one, even if its size and time are those of the verified
  part (`TestAStagedFileReplacedAfterTheFinishIsNeverPublished`,
  `TestAStagedFileReplacedByALinkAfterTheFinishIsNeverPublished`); a start repeated after a finish, with the
  part still held, answers with the ready upload and keeps it ready
  (`TestAnIdenticalStartAfterTheFinishKeepsTheUploadReady`).
- **A file appears whole and is never replaced unless declared.** Commit makes the folders above the file and
  links it with no replacement (`exists`) unless `overwrite` was declared, in which case it renames over a
  file but never over a folder (`TestAWriteNeverReplacesWithoutSayingSo`). Where the filesystem has no hard
  links the bytes are copied into a temporary file in the destination folder, synced, and published by a rename
  that refuses to replace (`renameat2` with `RENAME_NOREPLACE` on Linux, `renamex_np` with `RENAME_EXCL` on
  macOS), so the final name is never there half-written and a failed copy leaves nothing behind
  (`TestWithoutLinksTheFinalNameAppearsOnlyWhole`, `TestAFailedPublishLeavesNeitherAPartialNorATemporaryFile`,
  `TestAFileThatAppearsDuringTheCopyIsNotReplaced`). Only where the filesystem has no such rename, the
  copy is made into the final name created exclusively (`O_EXCL`) and removed on a failure
  (`TestWhereNoAtomicRenameExistsTheCopyStillRefusesToReplace`, `TestAFileCreatedWhileLinkingFailsIsNeverReplaced`,
  `TestAWriteWithoutLinksStillPlacesTheFile`). Windows publishes in its own way
  ([paired-computers-windows.md](paired-computers-windows.md#shared-folders-on-ntfs)).
- **A commit can be called off.** Every commit carries an attempt id (`X-Taskto-Commit-Attempt`), and
  `POST …/uploads/{id}/abort` with that id marks the attempt: the node checks the attempt and the request's
  context right before the file is published and publishes nothing for a call that ended or was aborted, whether
  the abort comes before the commit's request arrives or while it runs; a later attempt is not affected
  (`TestACommitAbortedBeforeItPublishesPublishesNothingAndALaterOneDoes`,
  `TestACommitWhoseRequestEndedBeforeItPublishesPublishesNothing`, `TestACommitWithoutAnAttemptIsRefused`,
  `TestAnAbortIsRefusedInAReadOnlyFolder`).
- **A reply cut after its headers is retried.** The client reads a reply whole; a connection that drops
  in the middle of it is `offline`, not an invalid answer, and the upload steps are idempotent by the upload's
  id, so it is retried (`TestAReplyCutAfterItsHeadersIsRetriedAndTheUploadStillSucceeds`). A file of no bytes is placed like any other
  (`TestAnEmptyFileUploads`), and a start repeated after a finish whose answer was lost, while the file
  is still the bytes that were declared, answers at once with the finished upload instead of `exists`
  (`TestALostFinishAnswerDoesNotTurnASuccessIntoAnExistingFile`); a finish repeated gives the same result.

**Sharing is the person's choice on the server, and it is audited.** A folder that the computer lists
is only offered. In Settings → Computers (`GET /api/me/nodes/{node}/folders`) the person shares it with
`POST` and the password again (and a second-step code when the account has one); the server keeps
`node_folders` (migration 0297: the computer, the person, the folder's `id`, the label and mode read
from the computer, the time) and records `node_folder_shared` with only `writable` in the same
transaction (`TestAFolderTheComputerOffersIsSharedOnlyWithThePasswordAndAuditedOnce`). A folder the computer doesn't offer can't be shared
(`TestAFolderTheComputerDoesNotOfferCannotBeShared`), and another person's computer is
`node_not_found` for every route (`TestAnotherPersonCannotListShareOrUnshareMyFolders`). Unsharing needs no
password, is audited as `node_folder_unshared` and takes effect at once. Removing the computer or its
last workspace grant drops the rows, by triggers of the migration, so a restored grant restores no
access and the person never has shares they can no longer list or remove
(`TestARemovedComputerLosesItsSharedFolders`, `TestTakingAwayTheLastWorkspaceGrantDropsTheSharedFolders`). A save that gives a computer other workspaces and takes the old ones away adds the new grants before it removes the old, so the trigger that drops the shares sees a grant left and the shares, which belong to the computer, stay (`TestSwitchingTheWorkspaceAComputerServesInOneSaveKeepsItsSharedFolders`).
The person confirms the mode they were shown: `POST` carries `write`, and a computer that offers the
folder in the other mode now is `node_folder_changed` and shares nothing
(`TestAFolderIsSharedOnlyInTheModeThePersonConfirmed`).

In the web app, a confirmed computer's **Folders** button in Settings → Computers lists what the
computer offers (not shared, shared, or gone from the computer), says how to add one
(`taskto node folder add`), asks for the password again before sharing (`web/src/settings/computerFolders.test.tsx`)
and stops sharing with no password. It sends the mode it showed with the folder, and a computer
that offers the folder in another mode now (`node_folder_changed`) shares nothing and the list
shows the new mode. Its text says exactly what holds: the agent reads a shared folder in any
conversation, and writes only in a conversation that runs on that computer, each write waiting
for the person's approval unless they turned the questions off for that conversation.

**The agent's tools** (`list_computer_folders`, `list_computer_files`, `read_computer_file` and
`write_computer_file`, [agent-tools.md](agent-tools.md#shared-computer-folders)) name a folder by its
computer and id, never a path. Before every request to the node the server's client
(`nodes.Service.FolderAccess`) asks the database again that the row exists, the computer is confirmed
and the same identity, the account isn't disabled, the workspace is still served and, for a write,
that the folder is read-write, and that it is still the same share (each share has an id that is never given twice, so a folder unshared and shared again is a new one and a transfer begun under the old one stops: `TestAFolderSharedAgainDuringAWriteDoesNotTakeTheOldWritePublished`), so a folder unshared during a long download stops the next chunk
(the file of a write appears only when the server sends `commit`, after it has asked again, under a lock that `Unshare` holds around removing the row, so a commit that was already on its way finishes first and none starts until the row is gone: `TestUnsharingBetweenTheFinishAndTheCommitPublishesNothing`; a commit that gets no answer is called off on the node (`POST …/uploads/{id}/abort`, sent while the lock is still held and not stopped by a share that was withdrawn meanwhile) before the lock is let go, and the node also stops when the request that carried it ended, so a stalled computer never publishes after the unshare answered: `TestACommitThatGetsNoAnswerIsCalledOffSoItsDelayedArrivalPublishesNothing`, `TestAWriteTheComputerStallsBeforePublishingIsCalledOffAndNeverLandsAfterTheUnshare`, `TestACommitIsCalledOffEvenWhenItsShareWasWithdrawnMeanwhile`; `TestUnsharingAFolderIsAuditedAndTheAgentIsRefusedAtOnce`, `TestTheAgentReadsAndWritesOnlyWhatTheOwnerSharedAndAllowed`). They
never reach another person's computer or a workspace the computer doesn't serve
(`TestTheAgentNeverReachesAnotherPersonsComputerOrAnotherWorkspace`), a folder the computer removed is
refused and shown as `missing` (`TestAFolderTheComputerRemovedIsRefusedAndShownAsMissing`), and a path outside the folder or through a link is refused as on the node
(`TestAPathOutsideTheSharedFolderIsRefusedByEveryComputerTool`). Writes need the owner's approval, and are offered only where it is asked: `write_computer_file` is `computer_only` in `tools.json`, so
the built-in agent, the access tokens' `/mcp` and the container CLI turns neither list nor run it (`TestTheWriteToAComputerIsOnlyOfferedWhereTheOwnerIsAsked`,
`TestAWriteToAComputerOutsideAComputersTurnIsRefusedAndRunsNothing`), it goes only to the computer the turn runs on, never to another computer of the same person (`TestAWriteGoesOnlyToTheComputerTheConversationRunsOn`), and it is not read-only, so
on `/node/mcp` a call without an allowed question is `409 node_tool_approval_required` and runs nothing, and an Allow is for that one call
(`TestAWriteToAComputersFolderWaitsForTheOwnersAllowAtTheNodeRoute`, `TestADeniedWriteToAComputersFolderRunsNothing`).

### A terminal on the computer

The person can open a shell on their own computer from a browser ([terminal.md](terminal.md) is the
design). It is theirs, never the agent's: no tool, MCP endpoint or socket of the agent's reaches it.

**Three switches, all off by default, and each refuses alone:** the operator's `-computer-terminals`,
read at start; `taskto node terminal on`, typed at the computer, which the server can read and never
set, and which the computer checks itself; and **Terminal** for the computer in Settings, with the
password again (`node_terminals`, which goes with the computer and with its last workspace).

**The server's side** is `internal/nodes/terminals.go` (the switch, the routes and the audit events),
`terminal_client.go` (the strict client of the computer's `/terminals` routes) and `terminal_shell.go`
(one open shell), over `internal/deskterm`, which holds what any desk terminal shares: who owns it,
the caps, the pages and the ending. **The web app's side** is in
[terminal.md](terminal.md#the-web-app-as-built).

- A terminal belongs to a person, a login and a computer. Only that login attaches. The person's
  other logins see that it is open and can end it. For anyone else it doesn't exist.
- The password is asked at the first terminal of each login on each computer. What was proved is in memory only.
- The login and the switch are checked while the shell runs, page open or not, and before what
  a page types is passed on. A switch turned off and on again is another switch: a shell from before it ends.
- At most 4 terminals per computer and 8 per person.
- The computer's answers are untrusted: capped, decoded strictly, with closed words for refusals and
  reasons. Its output is bytes for the page and nothing else. None of it reaches a log, an error, the
  audit log or the database.
- Input is numbered, so a repeat after a lost answer types nothing twice. After 2 minutes with no
  answer from the computer the terminal is `lost`; by then the computer's own lease has ended the
  shell.
- Before each opening the server lists the computer's shells and closes those it doesn't know, such as
  one left by a server that crashed.
- When the server stops, the terminals end first and the pages are told why, for at most half of the
  time that open requests get.
- It never moves: an offline computer is `node_offline`, never a shell somewhere else.

**Residual.** What is typed and shown passes through the server's memory, passwords included. A server
that crashes, or whose database refuses writes for 30 seconds on end, records the opening of a terminal
and not its end.

### A model on the computer

The person can declare the Ollama, LM Studio or [other program](local-models.md#another-program) with an
OpenAI-compatible API that runs on the computer, so that the built-in agent can
answer their own conversations with its models. [local-models.md](local-models.md) is the design, and
says how [the computer's side](local-models.md#the-computers-side-as-built) and [the server's
side](local-models.md#the-servers-side-as-built) and [the screens](local-models.md#the-screens-as-built) are
built.

```
taskto node model set ollama [--address 127.0.0.1:11434]
taskto node model set lmstudio [--address 127.0.0.1:1234] [--key-stdin]
taskto node model set other --address 127.0.0.1:8080 [--key-stdin] [--context 65536] [--tools] [--images]
taskto node model show [--json]
taskto node model check [--json]
taskto node model off
```

- It is off until the person sets an address at the computer: `127.0.0.1` or `[::1]` and a port. The server
  can't set, change or name one. Unpairing, uninstalling or pairing again removes it.
- The server can ask for the list of models and for one chat completion, nothing else. The request is built
  again from a closed list of fields, and a redirect is refused.
- The key of LM Studio or another program is a private file of the node's state, `model-key`. It goes to the program only.
- A paused computer, or one whose account fails its check, refuses new calls. `off` ends a running reply.
- Whatever program answers at that address gets the whole conversation, which also stays on the server. taskto
  can't tell whether another program than Ollama and LM Studio sends it on to a cloud.
- What another program doesn't say of its models, the person states here: `--context`, `--tools`, `--images`.
  Without `--tools` the agent has no tools with them.
- Choosing a model that was never loaded [loads it](local-models.md#the-first-load), with one fixed word.
- It needs a second switch, the person's own in Settings, with their password (`node_models`, which goes with
  the computer and with its last workspace).
- Only the chats the person starts and their own routines use it: never another person, a chat others can post
  in, an app, a delegated child or a connected assistant. The server checks that again on every call and every
  two seconds of a reply.

### Replies from a node are untrusted

The server parses a node's events and replies as it would a stranger's:

- a closed list of event types (`session`, `text`, `thinking`, `tool`, `usage`, `permission`,
  `login_required`, `error`, `done`), with the worker's caps enforced **again on the server**
  (`maxEventText` 64 KiB per event, `maxToolText` 2 KiB for a tool's input and output), a cap on
  one poll's reply, and a cap on the events a turn may log. The caps in the node's parser protect
  the node's own output; a modified node ignores them;
- the fields the server and the web app act on are not taken from the node's word: the apps a turn
  **saved** (`Event.Saved`, which the sidecar keeps and the web app links) are checked against what
  the server itself saw in that turn's `create_app` and `update_app` calls at `/node/mcp`; the
  session id a node reports must be the CLI's id shape; `usage` and limits are clamped and only
  ever concern the person's own account; a `done` cannot extend a turn's deadline;
- a node can stream events only for a turn the server started on it; an event for any other id is
  dropped.

The contract and the strict client are in `internal/cliworker` and are not called by anything yet
(the server's side comes in later slices):

- `nodeapi.go` has every request and reply type of the node's worker API once, for both sides, and
  the caps (`NodeMax…`). `NodeTurnSpec` has no `proxy`, `boot`, `installation`, `tools` or working
  directory field, so the strict decode refuses a body that carries one
  (`TestNodeTurnSpecHasNoFieldForWhatANodeMustNeverGet`), and `Check` refuses every CLI but Claude Code, Codex and
  Grok Build, whatever else is valid (`TestANodeNeverGetsAnOpenCodeTurnWhateverElseIsValid`), a shared
  account's slot, a Codex fallback session and a time to live outside 0 to 2 hours, compared before it
  is multiplied (`TestNodeTurnSpecCheck`, `TestATimeToLiveThatWrapsToAValidDurationIsRefused`). `DefaultTurnTimeout` is the one wall-clock limit both sides use.
- `NewRemoteWith(client)` copies the client it is given, refuses the container worker's `StartTurn` (only
  `StartNodeTurn` sends a start, `TestANodeRemoteNeverSendsAContainerTurnSpec`) and makes it refuse every redirect
  (`TestStrictClientNeverFollowsARedirect`). Every call has a deadline, 30 s and 35 s for an events
  poll (`TestStrictClientGivesEveryCallADeadline`); no request body over its cap is sent
  (`TestStrictClientNeverSendsAnOversizedBody`); a reply, success or error, is read at most to its
  cap, is one JSON value with no unknown field, no field spelled in another case, in an object, a map or an array
  (`TestASingleCaseVariantFieldIsRefused`, `TestAnExactFieldNameIsRequiredInsideAnEventsArray`), no
  field promoted from an embedded struct (the contract's types embed nothing,
  `TestNoTypeOfTheNodeContractEmbeds`, and a decode that names one is refused,
  `TestAFieldPromotedFromAnEmbeddedStructIsNotNamedByTheContract`), no duplicate field (compared as Go's decoder folds
  names, so `os` and `o\u017f` are one) and nothing after it
  (`TestStrictClientRefusesWhatItShouldNotRead`), a start or stop reply must say yes or no
  (`TestStartAndStopRepliesMustAnswerBeforeTheyAreBelieved`), and a reply that should have no body has none
  (`TestASuccessWithABodyWhereNoneIsExpectedIsRefused`); and a node's own error words never reach the
  server's errors, in a recognised error or a malformed reply
  (`TestStrictClientMapsAKnownErrorCodeAndSaysNothingElse`, `TestAMalformedReplyNeverCarriesTheNodesWords`,
  `TestAValueTheDecoderRefusesNeverCarriesTheNodesWords`). A reply about a turn
  must name the turn and the user that were asked for (`TestTurnRepliesMustNameTheTurnAndUserAsked`).
- `NodeEventGuard` (`nodeevents.go`) checks each events page before the server acts on it: the
  sequence numbers must be contiguous from the last one read, a finished page ends with exactly one
  `done` and nothing follows it (`TestAPageThatBreaksTheSequenceIsRefused`,
  `TestNothingIsAcceptedAfterDone`), and a page read again cannot change the finished one
  (`TestAReplayCannotReplaceTheFinishedPage`); an unknown event type is dropped and counted
  (`TestAnUnknownEventTypeIsDroppedAndCounted`); the caps are enforced again
  (`TestOversizedFieldsRefuseThePage`, `TestAFloodPastTheTurnCapEndsTheTurn`,
  `TestTextPastTheTurnCapEndsTheTurn`); `saved` and `changed` of a tool, and a `done`'s `continue`
  and `note`, are never taken (`TestAGoodPagePassesAndANodesWordsAreCut`); a node's question can
  never use the `na_` prefix of the server's own approvals
  (`TestAFakeNodeCannotShadowAServerApprovalID`, `TestNodeQuestionsNeverShadowAServerApprovalAndCollapseDuplicates`);
  a session id must be the one the server named (or the one fallback it named), and Codex names one
  once, pinned only by a page that passes (`TestSessionIDsArePinned`, `TestACodexSessionMustBeWellFormed`,
  `TestARejectedPageCannotPinACodexSession`); usage is clamped (`TestUsageIsClamped`, `TestUsageTextAndWindowAreCutAtTheirLimits`,
  `TestADoneExitOutsideItsRangeIsDropped`); and a page read by two pollers counts once
  (`TestOnePageReadByTwoPollersCountsOnce`, `TestPollersReadingThePageTogetherCountItOnce`); the client runs
  every page through the guard (`TestTheClientRunsEveryEventsPageThroughTheGuardAndTheEventsCap`). The cap of eight stored limits per account, in total,
  belongs to the code that stores them.

### Shared accounts

A workspace's shared account (an API key behind the proxy,
[account-switching.md](account-switching.md#the-proxy)) is **not available on a node** in the first
slices. The key never leaves the server in any case (the CLI holds a per-turn proxy token), but
making the proxy reachable by a node is a second public route to a key-swapping endpoint and spends
the workspace's money on a machine the workspace does not control. Whether to open it later is an
open question.

### Admin control

A workspace has a setting, `nodes`: `allowed` (the default, for existing and new workspaces) or `off`,
changed by an admin with `PATCH /api/workspaces/{workspace}`. It is built, and the default is
`allowed` (the owner's decision: the operator's `-paired-computers` flag is already the opt-in, and
nothing is paired until a person chooses to). When it goes `off`, in the one transaction
that records it (the audit events too), the workspace is dropped from every computer's list of
workspaces: its turns' rows end through the same trigger as any lost grant, a turn, tool call or
browser route for it is refused from then on because the grant is gone, and a computer left with no
workspace has its tunnel closed right after the commit (the five-second read stays as the backstop);
a computer that still serves another workspace keeps its tunnel and that workspace. Turning the
setting back on restores nothing: each person chooses the workspace again, with their password.
While it is `off`, confirming a computer with the workspace and adding it to one are refused with
`nodes_off`, and the schema refuses such a grant from any writer. The person's Settings show the
workspace as unavailable, and the admins' switch is on the workspace's settings page when the
server has computers on. The change is audited as a field of `workspace_updated` and each dropped
grant as `node_workspaces_changed` ([audit.md](audit.md)). A computer left with no workspace is
told `node_no_workspaces` when it connects again (the gate keeps trying and connects once a
workspace is chosen). Stopping a running turn's process on the computer is not built yet.

## The browser on a node

The agent's browser tools ([agent-browser.md](agent-browser.md#the-agents-tools)) drive the owner's
browser, which for a conversation on a node is the node's: the personal and the testing browser
both run on the node, and the server's worker browser is not used for that conversation. The node
runs a `browser.Manager` ([`internal/browser/manager.go`](../internal/browser/manager.go)) with a
`LocalHost` and serves the same `/browser/…` routes the container worker serves.

- **How the server reaches it.** `agentbrowser` asks `nodes.Service.BrowserNode` on every call and
  every route (the choice is never cached): the person's choice, the computer's own checks and the
  conversation's workspace; a tool carries the workspace of the conversation the server authorized, and
  the status, `start` and `stop` use none. Only then does `BrowserRemote` give a client bound to that one
  computer's tunnel (the account's pinned identity, no redirect, 45 s per call, one request per call and
  never a retry). The client checks the choice, the computer's access to the workspace and the tunnel's
  identity again immediately before the request is sent and once more when the reply has been read, and
  drops the reply if any changed (`browser_location_changed`). A tunnel lost mid-call is
  `browser_node_offline`, and for a tool that changes the page the answer says the action may or may not
  have happened, unless the call never reached the computer (it waited for a free slot of the tunnel and
  the tunnel was lost first). A call that waited for a slot has its choice, workspace access and tunnel
  checked again before its body is sent, and the computer does nothing for a call that fails that check. A computer's reply is untrusted: one JSON value of the route's own shape, at most 64
  tabs, text with control characters removed, non-web tabs reduced to their scheme, and its error text is
  never shown (a fixed text per code). Limits: a call already running when access to a workspace is
  revoked on a tunnel that stays up ends only at its reply or its deadline, and its result is dropped; and
  the node's page errors (such as a page that did not load) reach the agent as a fixed "the browser
  failed" text. All of this applies when the operator has turned `-paired-computers` on: the binary then
  gives `agentbrowser.Service` the nodes service (`WithNodes`) before the service is published to the
  routes or the agent's tools; with it off no choice can be saved and the browser stays on the server.
- **The person's own Chrome, a dedicated profile.** Installed Chrome or Chromium, found on the
  node (`--chrome <path>` to choose), headed, with a profile under `<state>/browser/profile`. Never
  the everyday profile by default; Chrome itself has begun to refuse its remote-debugging switches
  on the default profile directory, and the design does not depend on that. The node starts it with
  password saving off: the open follow-up of [agent-browser.md](agent-browser.md#checked-with-a-real-model)
  (Chromium offering to save a sign-in) matters more where the profile's secrets are encrypted by
  the person's own keychain.
- **Chrome's sandbox stays on.** The container worker has to pass `--no-sandbox`; a person's
  desktop does not, so a renderer exploit has to escape Chrome's sandbox too. It runs as the person,
  so an escape reaches their account; that is the line, and why Chrome must be up to date, which is
  the person's to keep.
- **Driven over a pipe only the node holds** (`--remote-debugging-pipe`), as everywhere. No debugging
  port.
- **No live view.** The window is on the person's own screen, so there is nothing to stream, and the
  `taskto-rfb` upgrade does not exist on HTTP/2. `browser_help` still raises the tab. The live
  view's route answers a conversation on a node with a clear `409` (`browser_on_computer`) and the
  hand-over card says "look at your computer". A person away from the computer cannot take over
  (a limit, listed below).
- **A filter in front of Chrome.** Chrome is started with `--proxy-server` pointing at a loopback
  listener in the node process ([`internal/browser/filter.go`](../internal/browser/filter.go)),
  which is listening before Chrome starts. The listener is a forward proxy with two cases, **both
  dialled through the same `internal/egress` policy**: `CONNECT host:port` for `https`, and, since
  Chrome sends a plain `http://` URL to an HTTP proxy as an ordinary request in absolute form rather
  than as a `CONNECT`, that request too. For the second the handler takes only the `http` scheme,
  refuses any other, sends the request through a transport that ignores the environment's proxies
  and whose dialer is the egress one, never follows a redirect (the browser does, and each hop comes
  back through the proxy and is checked again), and strips the hop-by-hop headers and the proxy
  credentials. Only ports 80 and 443; at most 256 connections, a 16 KiB header cap (a request over it
  is refused with `431`) and a 2-minute idle timeout (a tunnel is idle when nothing moves in either
  direction). The policy allows public addresses only, checked on the connected socket's real peer
  (`Dialer`'s `control`), so a name that resolves to a private address or a DNS rebinding is refused,
  for a plain request as for a tunnel. A test sends both forms at a private, a loopback and a
  rebinding name, and checks that the target was never connected to.
  The refused ranges are `egress.Special`'s ([`internal/egress/special.go`](../internal/egress/special.go)):
  loopback, private, link-local, CGNAT, the cloud metadata addresses, multicast and the IPv6
  equivalents, with NAT64 and 6to4 unwrapped. Without it, a page the agent opens could be steered at
  the person's router, a service on their loopback, their company's intranet through a VPN, or the
  node's own relay. The container worker has `deploy/worker-firewall.sh` for this; a person's
  laptop has no such firewall, so the filter is the node's. A node-local `--allow-lan` lifts the
  address rule only (port, scheme and secret still apply); **the server cannot** (open question: it
  decides what private-network content can enter a conversation).
  **Limit:** the filter judges addresses, not routes. A public address that this computer routes
  into a private network (a company that uses public ranges inside, a VPN) is not recognised, and
  no rule can close that.
  **Nothing but the filter.** Chrome's network flags are exactly four
  ([`internal/browser/netflags.go`](../internal/browser/netflags.go)): the proxy; a bypass list that
  changes Chrome's rule that loopback and link-local addresses skip a proxy
  (`--proxy-bypass-list=<-loopback>`); `--webrtc-ip-handling-policy=disable_non_proxied_udp`, which
  stops WebRTC sending UDP (STUN) itself; and a host resolver rule that makes Chrome resolve no name
  of its own. With one explicit proxy Chrome has no direct fallback, so when the filter is down
  requests fail. A real-Chrome test shows that listeners on loopback and on the machine's own address
  receive nothing, TCP or UDP, while the filter is up, and the loopback test repeats its probes
  after the filter is closed. The WebRTC flag is
  `--webrtc-ip-handling-policy`: Chromium also has a `--force-webrtc-ip-handling-policy` switch, and
  with it Chrome still sent STUN packets straight to a listener (the real test failed without the
  other). The host resolver rule has no effect a test can observe without capturing DNS; it stays as
  the second line behind the proxy.
  **The secret.** The filter answers `407` to anything without a per-start secret (random, kept in
  memory, never in an argument, the environment, a file or any text it sends). Chrome sends it after
  the node answers the proxy's challenge over DevTools: `internal/browser/guard.go` sets
  `Target.setAutoAttach` (flatten, `waitForDebuggerOnStart`) on the browser and on every target, so a
  tab the person opens, a window, a pop-up, a frame, a worker and a service worker are all covered,
  and enables `Fetch` with `handleAuthRequests` on each before resuming it. It answers a challenge
  only when its source is the proxy and its origin is exactly the filter's own address, once per
  request (anything else is cancelled); a server's own `401` never gets the secret. Chrome raises an
  authentication event only for requests that `Fetch` intercepts (an empty pattern list is refused,
  and a pattern that matches nothing gets no event), so every request of a guarded target is paused
  for an instant and continued: the guard continues each one, off the DevTools read loop through a
  bounded queue, and a queue that overflows, a step that fails (a continuation included) or a
  warm-up that is not accepted closes the DevTools pipe (Chrome ends with it) and the filter's open
  tunnels; a challenge that does not come from the filter is only cancelled and the guard goes on. A step
  has 20 seconds, except while the browser is still starting: Chrome can be slow to come up, so until the
  warm-up is over a step may take as long as the start has left, and the end of the start closes everything
  in the same way. A step still unanswered when the warm-up is over has 20 seconds more. A target whose
  steps have not all been answered is never resumed. At start the guard
  opens a background tab on the filter's own address, which answers `200` once the secret is given;
  Chrome then keeps the credentials and sends them with every request of every context, which is
  what covers a service worker's own requests, a tab made with a URL and a window handed to the
  running Chrome by a second process, none of which `Fetch` can reach. **Limit:** if Chrome's
  network service restarts, the cached credentials are gone: pages are challenged again and
  answered, but a service worker's requests fail (closed, never open) until the next start.
- **Not the server itself.** The filter also refuses the server's public address, which the server
  sends with each request, and before each action the server asks the node for the hashes of the taskto
  sign-ins in the browser and ends its own
  ([agent-browser.md](agent-browser.md#the-server-itself-is-out-of-reach)). A node that is too old to
  answer runs no agent browser until it is updated (`browser_node_outdated`).
- **Downloads** go to a folder under the state directory.

**The node's side of the routes.** `internal/browser/node_handler.go` is the handler the node mounts
on the tunnel's server only (never on another listener), under `/browser/`, next to `GET /health`:

- Exactly four routes: `GET /browser/users/{user}` and `POST` `start`, `stop` and `do`. `available`,
  `live` and `forget` are not served (`404`): availability is in the status, there is nothing to
  stream, and removal does not erase the computer.
- Each request must carry the paired user's number and the paired account's identity
  (`X-Taskto-Identity`, one value); anything else is `404 invalid account`, answered before the
  body is read and before the manager is called. The manager is always called with the paired
  account, never one built from a request, and the server's boot and installation headers are not
  read. Where the node learns that account is the pairing's, in a later step; until the node is
  given one it serves no browser route.
- Only `GET` and `POST` reach the routes: any other method, `HEAD` included, is `405` and calls
  nothing.
- A body is one JSON value and then its end, at most 1 MiB, with unknown fields refused: a start
  with `allow_lan` is a `400`, so nothing the server sends can lift the filter.
- An error is `{"error","code"}` with a code of the closed list (`unavailable`, `busy`,
  `not_running`, `no_tab`, `stale_ref`, `not_agent_tab`, `closed`, `too_many_live`, `own_server`, `invalid`);
  anything else is `500 failed` with fixed text, so no path or process text leaves the node. A
  status never says `live`; an unavailable browser says why (`reason`: `no_chrome` or `no_display`; a `no_chrome` from the node's own search of its `PATH` also carries `detail`, the search's first refusal as one word of a closed list: `not_found`, `not_absolute`, `not_a_program`, `writable`, `foreign_owner`, `in_working_directory`, `unreadable` or `not_signed` (macOS: the application is not Google's signed Chrome), so the page can tell a Chrome that is missing from one that was found and refused; the server drops any other detail, and one beside another reason, as a failed reply, and the node never sends a path; the node sends `detail` only to a status read that carries `X-Taskto-Accept-Detail: 1`, which this server's client sets on that read alone, so a computer updated before its server still gets a reply the older server accepts).
- **Display discovery** (`internal/nodes/display_linux.go`, run at each personal start; the node's
  environment has no `DISPLAY`): Wayland first, from a socket `wayland-<n>` of the person's in
  `/run/user/<uid>`, which must be a real directory, theirs, mode 0700; then X11, only if
  `/tmp/.X11-unix` is root's with the sticky bit, the socket `X<n>` is the person's or root's, and
  an `Xauthority` file (`$XDG_RUNTIME_DIR/gdm/Xauthority`, `.mutter-Xwaylandauth.*`,
  `~/.Xauthority`) is the person's own regular file, not writable by others, and read without
  following a link at its end or in any directory below the runtime directory or home, and
  checked again on the open file (regular, the person's, not writable by others). The cookie is
  the first record of the file that an X client on this computer would pick for the display (the
  same host name or any host, the display's number or none, `MIT-MAGIC-COOKIE-1`, 1 to 256 bytes).
  The socket and the cookie are taken together only when the X server, whose owner is the person
  or root as the kernel reports it on the connection before anything is sent, answers the
  connection setup with that cookie by a complete success reply, so a stale socket, or a cookie
  left from another login, is not taken. Nothing found is
  `no_display`: there is no headless fallback for the personal browser.
- `taskto node run [--chrome <absolute path>] [--allow-lan] [--workdir <absolute path>] [--allow-unprompted]` are the person's options; the node
  program takes them and nothing the server says; an empty `--chrome=`, or `--chrome` given more than once, is refused. A build without the desktop browser refuses
  them rather than ignoring them. When the link ends, or the node gets `SIGTERM` or `SIGINT`, the
  node closes its browsers (bounded to 10 seconds; the browser's own TERM and KILL grace is 2
  seconds, so forced cleanup fits inside the bound).
- **Where the person's choice is kept.** The supervisor starts `node run` with no options, so the
  node itself, which runs as the person, reads the person's settings from `node.json` in its own
  state directory (sections `browser`: `chrome`, `allow_lan`; `cli`: `workdir`, `allow_unprompted`;
  `home`: `allow_lan`, `allow_ports`), `~/.local/state/taskto/node` (the home is the account database's for the node's
  user, never `$HOME`, which the supervisor's environment does not set; `.local` and `.local/state`
  are real directories of the person that others cannot write, `taskto` and `node` are real
  directories of the person with mode 0700, none a link). The state directory is opened once, by
  descriptor (`nodes.OpenNodeState`): each folder from the home down is opened from the one before
  it and checked on the opened handle (and found to be the one that was looked at, so a folder
  swapped between the look and the open is refused), and that one handle is what `node.json` and the browser host (`browser.DesktopHost.StateRoot`) read
  and write through, so a person's own process that swaps a folder above it after the start changes
  nothing the node reads or writes there (`TestTheOpenedStateStaysTheDirectoryItWasWhenAFolderAboveIsSwapped`,
  `TestAHostWithAHeldStateIgnoresAFolderSwappedAfterItWasOpened`). What still goes by path:
  Chrome is started with its profile, home and temporary folder named by path (it opens them
  itself), and the CLI worker keeps its own folder, `<state>/cli`, opening it by path. So that
  Chrome is never given a path that leads somewhere else than the folder the node prepared, the
  node checks, before it prepares a profile, before it names the downloads folder and again
  just before it lets the started Chrome go (the gate), that the path still names the folder it
  holds, and refuses (restart the node) when it does not
  (`TestAFolderMovedAfterTheNodeOpenedItIsNeverHandedToChrome`,
  `TestAFolderMovedWhileTheTestingProfileIsPreparedNeverGetsChrome`); the instant between that
  last check and Chrome's own open stays. The file is read once at start, strictly:
  a regular file of the person's with mode no wider than 0600, no link (a dangling one included),
  at most 16 KiB (`node.json`), valid UTF-8, a `browser` object with only `chrome` (an absolute, clean path of at most 4096 bytes) and
  `allow_lan` (`true` or `false`), exact key names, no duplicate keys, no `null`, no trailing data.
  A missing file means the defaults; a damaged one stops the node with a message, it is never read as
  absent. A flag on the command line wins for `chrome`; the filter's LAN switch is on when the flag
  or the file says so. The supervisor reads none of it, and nothing the server sends reaches it. With
  no `chrome` anywhere the node looks on its fixed `PATH` (`google-chrome`, `google-chrome-stable`,
  `chromium`, `chromium-browser`) when it starts, and reports `no_chrome` when none is there (with the closed `detail` of the first candidate it refused), so a
  Chrome installed later needs a node restart. The file is writable by the person's own processes,
  so it keeps a remote adversary (the server) from lifting the filter, not a command already running
  as the person.
- **One settings file, `node.json`.** The three files an earlier node kept (`browser.json`,
  `cli.json`, `home-connection.json`) are one file with a section each. It is strict (one object,
  only the sections and keys above, no duplicate or unknown key, 16 KiB at most), a regular file of
  the node's user with mode `0600`, never a link, a path value at most 4096 bytes, and is written whole to a new file in the same
  directory and renamed over it, so a reader never sees half of it; a change that would make it larger than the limit is refused before it replaces anything. Every migration and every `settings set` or `unset` takes an exclusive `flock` on `.node.lock` in the state directory for its whole read, change and write, so two commands never lose each other's update and a first read that waited sees the file the other one wrote. When `node.json` is missing and an old file
  is there, the first read checks every old file, writes `node.json` and only then removes them
  (`TestOldSettingsFilesAreMovedIntoNodeJSONAndRemoved`); a damaged old file moves nothing, and an old file beside
  `node.json` is refused, so there are never two sources. `taskto node settings show` prints each
  key and its value (a path, `true`/`false`, ports, or `not set`; the file holds no secret),
  `taskto node settings set <key> <value>` takes one of the eight keys (`browser.chrome`,
  `browser.allow_lan`, `cli.workdir`, `cli.allow_unprompted`, `cli.tunnel_grace` as whole minutes
  from 1 to 30, `cli.keep_awake` as `on` or `off`, `home.allow_lan`, `home.allow_ports`
  as `8080,8443`) and checks the value as the file does, and `unset <key>` clears one. It takes
  effect when the node next starts. On Windows `node.json` is the same strict file, kept as a
  private file under `winsec.Private`, changed under an exclusive handle on `.node.lock`
  (`internal/nodes/node_config_windows.go`), and the keys are the ones that node reads:
  `browser.chrome`, `browser.allow_lan`, `cli.tunnel_grace`, `cli.keep_awake` and `updates`. The `folders`, `terminal` and `model` sections have commands of their own (`taskto node folder`,
  `taskto node terminal`, [`taskto node model`](#a-model-on-the-computer)) and take effect at once, as does `paused`, which `taskto node pause` and
  `taskto node resume` write and remove: a paused computer finishes what runs and starts nothing new
  ([desktop-app.md](desktop-app.md#pause-and-running-work)). On Windows the `terminal` section can also name the
  [shell](terminal.md#windows-as-built).
- **A killed node leaves no Chrome.** The supervisor stops a node with `SIGKILL`, which runs no hook.
  Chrome ends because the node holds the only write end of its DevTools pipe (nothing else is
  inherited), so Chrome reads end of file and exits with its helpers; on Linux the launched process
  also dies with its parent. The real-Chrome test `TestChromeEndsWhenTheNodeIsKilledWithSIGKILL`
  kills a node running as an unprivileged user with Chrome's sandbox on and requires the recorded
  process group to have no live member within 10 seconds, twice from the same profile. A helper that
  ignores TERM and outlives Chrome's main process while the node is still reaping it ends with the
  node as well: the lifetime watcher ignores TERM from the moment it is forked and kills the group
  when the node's end of the lifetime pipe closes, which `Manager` also does as soon as the leader
  has exited (`TestAHelperThatIgnoresTermEndsWithTheNodeAfterItsLeaderIsGone`,
  `TestTheLifetimeWatcherSurvivesTheGroupsTerm`). At the next
  start the record and the sweep of an earlier run (`StopLeftovers`, and the downloads older than
  7 days) run first; a failed sweep is logged and the start refuses by itself.
- **Every start goes through the filter.** The node's Manager starts the filter before Chrome and
  closes it with the browser, passes the four network flags the filter gives, connects the DevTools
  pipe through the guard and installs it before the first use; the desktop host refuses a launch
  whose flags are not exactly those four. Both kinds, personal and testing, are filtered.

## The home connection

A person whose sites only work from their home address can send the **server-side** agent browser's
traffic out through their node. It is for conversations that still run on the server's worker: a
browser on a node is already at home. It is **off by default**, per person (one
computer at most), set in the browser panel with the password again and audited (`browser_route_changed`).

- **On the node:** the same forward proxy (`CONNECT` and plain `http://` requests) and the same
  `egress` policy as the Chrome filter: public addresses only, with `--allow-lan` as the node-local
  override. Over the tunnel the server sends a plain request as an ordinary HTTP/2 request in
  absolute form beside its `CONNECT`s. Only ports 80 and 443 by
  default, since a proxy for a browser needs no others and a proxy for anything else is an abuse
  vector (a person's address sending mail or scanning); a node's `--allow-ports` widens it. At most
  32 concurrent streams and an idle timeout. The node keeps **bounded counters only**, in memory:
  the streams open, and the streams and bytes since it started, in total and per port (80 or 443).
  There is **no durable log**, and nothing per host, URL or plaintext, until the owner answers
  [what may be kept](#open-questions-for-the-owner).
- **Status of the node side.** The `CONNECT` handler is in `internal/nodes` (`home_connect.go`).
  The node mounts it only when it is given the directory of `node.json`
  (`NodeOptions.HomeState`; `taskto node run` gives it the node's own state directory, the same
  one the node's browser settings are read from, so a paired node offers the home connection with
  no settings file at all): a
  damaged file stops the node from serving, and a node with no such directory serves `GET /health`
  and the rest of the closed API and no `CONNECT`. When it is mounted, `GET /health` carries the header
  `X-Taskto-Home-Connection: 1`, and nothing else about the reply changes, so a server that
  doesn't know the header keeps the tunnel and a node that doesn't send it is one the server
  never routes through: the server reads the header on each tunnel (`fetchHealth`), keeps it with
  that tunnel only, refuses to start a routed browser for a node that doesn't report it
  (`browser_route_unavailable`) and refuses the stream of a tunnel that doesn't. Only `CONNECT` is carried; a plain `http://` request is left out for now.
  The handler checks `X-Taskto-Identity` against the identity the node was paired with and parses
  the target strictly (`host:port`, no userinfo, zone or numeric last label). It dials through an
  `internal/egress` policy with **hard exclusions** that are checked before the allowlist and before
  `public`: loopback, link-local and the metadata addresses (`169.254.0.0/16`,
  `168.63.129.16`, `fd00:ec2::/32`), CGNAT, multicast, reserved ranges and every address of the
  computer's own interfaces, read at dial time. `allow_lan` adds only `10.0.0.0/8`,
  `172.16.0.0/12`, `192.168.0.0/16` and `fc00::/7`, and never lifts an exclusion. The settings are
  in the `home` section of `node.json` in the node's state directory (`allow_lan`, `allow_ports`): a regular
  file of the node's user with mode `0600`, read once at start, and a file that is damaged, too
  large or has an unknown field is refused, never treated as absent. At most 32 `CONNECT`s are open
  at once, new ones are limited to 20 a second with a burst of 40, the dial (name lookup
  included) has 15 seconds, and a stream with no byte for 5 minutes is closed. The node's HTTP/2
  link accepts 64 concurrent streams, leaving room beside the 32. A half-close from the browser
  is passed to the site; when the site closes its side the response ends. Any allowed port can
  carry plaintext, not only port 80.
- **On the server:** a per-person setting names the node. The server's request to the node is a
  `CONNECT` over the tunnel (the server is the HTTP/2 client, so it can open it). The browser in
  the worker reaches it through a **per-user relay**, and this is the part to get right: every Unix
  user in the worker container shares its loopback, which is why the live view's VNC is on a Unix
  socket and not a port ([agent-browser.md](agent-browser.md#processes-and-the-os-boundary)). A
  loopback port that Chromium can use would be reachable by every other user's CLI, and through it
  their home connection. So the relay authenticates each connection as that user's browser,
  and it does so by what the kernel knows, not by a proxy sign-in: after it reads a connection's
  first request it finds the connecting socket in `/proc/net/tcp`, and serves it only if the socket
  is established, belongs to the relay's own Unix user and is held only by processes of the
  browser's own session (Chromium is started as the leader of a session of its own, so no other
  command of the same person can join it). A proxy sign-in answered over the DevTools Protocol
  can't do this, since the manager ignores the protocol's events and a tab opened in the live view
  would show a sign-in box. The slice proves, with a test as another Unix user, that one person's
  relay refuses everyone else, and with a command of the same person that it refuses that too.
- **Status of the server bridge.** The grants and the socket server are in `internal/nodes`
  (`homeroute.go`, `homeroute_serve.go`) and **nothing issues a grant or serves the socket yet**:
  the setting, the worker side of the relay and the listener's creation come in later slices.
  A **grant** names a person, one node and the Unix user of the person's worker account; its secret
  is 256 random bits that the server keeps only as a SHA-256, valid for 24 hours, one grant per
  person. A connection to the socket sends a fixed preface (magic `TTHR`, version 1, the secret, the
  port in network byte order, a host length and the host without brackets) and nothing else is read
  until the server answers with one status byte: `0` open, `1` off (unknown or expired secret, the
  wrong Unix user as the kernel reports it, the node no longer the person's, anything malformed),
  `2` the node is offline, `3` the node refused the target, `4` busy, `5` failed. The status byte
  answers a preface that was admitted: a connection that finds no free preface slot (64 in all, 8 for
  each Unix user) or whose peer credentials cannot be read is closed before anything is read or
  written, so the relay must treat a close with no status as a refusal. Before any work a
  connection takes one of the preface slots and a stream counts against 32 per
  person before the database is read. The node's row (the person's, confirmed, not removed, the
  account not disabled or being deleted, the identity unchanged, at least one workspace) is read on
  every stream and every five seconds while a grant has streams: a row that no longer qualifies ends
  the grant for good, a database error only closes its streams, and a tunnel that drops closes them
  and keeps the grant, so the next stream works on the replacement tunnel. Removing a node, a person's
  `RevokeHome`, a replacement grant, the 24 hours and `Service.Close` each close every stream of the
  grant and wait for them. The bridge writes and logs nothing durable: grants and counters (numbers
  only) are in memory, and no host, address or secret is logged.
- **What it exposes.** The person's public address is used for what a prompt-injectable browser
  does. The browser panel says so beside the control. What the proxy carries is the person's own browsing for their own agent:
  the node process sees hostnames and, for port 80, plaintext, while it relays them, and keeps none
  of it beyond the counters above.
- **In the web app.** The browser panel of a conversation has the control, beside the choice of where
  the browser runs: a person's own computers, the password and second-step code again to turn it on,
  nothing to turn it off, and the state the server reports (`routed`, `offline`, `gone`, and whether
  it is available at all). The text says what the computer sees and that the browser is set to use the
  home connection; it never promises more. It is not drawn without `computers` or without `route` in the
  status ([agent-browser.md](agent-browser.md#in-the-web-app)).

## How the rules of AGENTS.md hold

| Rule | How a node keeps it |
|---|---|
| One server process per data directory | A node is not a server: no data directory, database or git repository. Its state directory has its own `flock`, so two copies of `taskto node run` never share a credential or a working folder |
| Every string people see is translated | Settings → Computers uses `t()` and `useFormat()`; the server answers with `internal/apierr` codes (`node_not_found`, `node_pairing_invalid`, `node_offline`, `cli_node_offline`, `node_protocol`, `node_revoked`, `nodes_disabled`, `node_tunnel_busy`, `node_no_workspaces`, `node_workspace_removed`, `node_tool_denied`, `browser_on_computer`) in `codes.go`, translated as `errors.<code>`. `taskto node` is a command-line program, like `taskto backup`: its output is plain English |
| The backend is Go | `taskto node` is a subcommand of the one binary. No Node service |
| The agent sidecar is internal | Unchanged: only the Go server talks to it. A node never does, and never handles a user's auth |
| Isolation | Every route has a cross-user test: another person cannot list, confirm, remove, rename or configure a node (`404`), cannot name it as an account's location, cannot make a turn run on it, and cannot list or answer the approvals of its turns (`404`); a removed node's credential and a pending node's are refused; a node never serves a workspace the person is not a member of. The server never trusts the node's claim of whose turn it is (the identity and user are checked on both sides) |
| File names never meet `filepath.Join` | The node's working directories are `c<number>` under a folder it opens through an `os.Root`; the server sends no path |
| A reply's shape is one struct | `NodePairing`, `NodeList`, `Node` and the rest are named, exported structs in `apitypes.Roots`, with `api.contract.ts` |
| State changes are never GETs | Management routes are POST, PUT, PATCH and DELETE under the CSRF guard. The node's routes are POSTs, credential-only and outside `/api`, except the tunnel's upgrade, `GET /node/tunnel`, which a WebSocket makes a `GET` and which changes nothing the server keeps, in the database or in memory: like the agent browser's live view and the conversations' events, it holds a live subscription and nothing else. The state change (the registration, the one-tunnel rule, the connection's time and address, the reservation and its ticket) is the `POST /node/connect`, and `last_seen_at` is written by the server's keepalive loop, not by a request. A test compares the database, the registry and the tickets before and after a `GET` |
| Security and admin actions are audited | The events above, in the same transaction, typed, with no free text, and a test that a refusal records none and `audittest` finds no secret |
| One binary, one person or a company | Nodes are per person and work in both. The admins' switch exists for the second |
| Agents never run as root or with sudo | `taskto node` and its helper refuse root; the node refuses a passwordless `sudo`/`doas` through `internal/privcheck`, except, in user mode only, exact `sudo` rules the person accepted at the computer ([restricted mode](desktop-app.md#restricted-mode)); `no_new_privs` on Linux. The install and the pairing run as root, by the person's own `sudo` with a password, and run no model's command; the supervisor is root and only starts the gate and the node, as the owner decided ([Decided by the owner](#decided-by-the-owner)); the gate runs as its own account, never root, and no CLI, Chrome or command ever runs as root. No unsafe override in a release |
| No secrets in an agent's environment | The CLI's environment is built from nothing. The credential, the one secret that outlives a turn, is the gate's, under another OS user: it is in no file, environment, command line or memory of the account the CLI runs as, and the node refuses to run if it could be read ([the gate](#the-credentials-boundary-the-gate)). No server secret is ever sent to a node, except one turn's own tools token, which ends with its turn's row or deadline. The CLI never holds that one: it holds a local token that is worth nothing off the computer, and the relay sends the server's token in its place on each call, as [agent-safety.md](agent-safety.md#2-no-secrets-in-an-agents-environment) allows |
| Agents ask before they act | Turns run with prompts; `allow_all` is refused on the node unless the person opted in there. For taskto's own tools the question is asked and checked by the server, from the first slice that relays tools, since the node is untrusted |
| Secrets in the database are sealed, never returned | The credential and the pairing code exist only as keyed hashes. The API says `set` or shows nothing of them |
| Schema changes are new migrations | The slices add migrations; none edits a merged one |
| The Go build works without the web app | Unchanged |

## Threat model

| Adversary | Can | Cannot | What stands in the way |
|---|---|---|---|
| **A malicious node** (a modified binary, or malware driving the real one, as the person) | Read the person's conversations that run on it; send false events and replies into those conversations; use a live turn's token to read through the tools of that conversation until the turn ends; keep its own connection | Reach another person's data, another conversation or another workspace; call `/api`; read a secret, the credential included; **write through a tool without the owner's Allow**; keep a token past the turn or the deadline; make the server run anything; speak any route but the ones listed | Strict, capped parsing on the server; the server's own durable table of turns and deadlines; node-bound tokens; the server-enforced approvals; the identity checks; `Saved` and `session` checked, not believed; the credential in another OS user's process |
| **A stolen credential** (root on the computer, a backup of the gate's root-only state directory) | Connect as the node when the real one is offline and receive the prompts of turns sent to it | Pair another node; call any `/api` route; call `/node/mcp` without a live node-bound token; connect while the real node is healthy | It is in no file, environment or memory that the person's account or an agent can read; one tunnel per node, with the old one pinged first; last connection shown in Settings; removal ends it; a keyed hash on the server |
| **A malicious page** (the agent's browser) | Carry a prompt injection to the agent, whose actions then ask; try to reach loopback, the LAN and the intranet; attack Chrome | Reach the person's everyday profile; reach a private address through the filter; (without a sandbox escape) reach their account | Chrome's sandbox **on**; a dedicated profile; the loopback filter with address checks on the real peer; a current Chrome |
| **A malicious prompt** (in a document, a message, a page, a tool result) | Make the CLI propose actions; do whatever the person's account can, after the person allows a command | Act before the first allowed command; act unprompted if `allow_all` is refused; reach another person's data; reach the credential; write through a taskto tool without the server's question | Prompts; the read-only policy confined to the working folder; `allow_all` refused locally; no root, no `sudo`; token limits; the gate. **No OS boundary to the person's files**: an allowed command is the person |
| **A compromised server, its operator, or a stolen web session** | Start turns on the node with its own prompt; answer "allow" to questions; read what the person's conversations hold; for a compromised server or its operator, start a background job with a command of its own; where the terminal is on at the computer and in Settings, type into a shell there (a stolen web session needs the password too, unless that login already gave it) | With a stolen web session alone, start a job except through an agent's `start_job` call, or open a terminal on a computer where it isn't on in both places; turn the computer's own terminal switch on; turn on `allow_all` without the person's flag; reach the node after it is removed or after the tunnel is dropped | A closed list of CLIs and no command line in a turn; the node's local switches; the grace-period stop; the person's choice to pair at all. **Residual:** within those bounds this is remote command execution on the person's computer. The consent text says so; local confirmation of questions is an open question |
| **Another member** of the same server | Nothing of this person's nodes | See, list, confirm, remove, rename or configure it; run a turn on it; reuse its id | `/api/me/…` scoping; ownership re-checked in `pick` and at every call; ids never given twice; cross-user tests |
| **Another user or process on the same computer** | Reach the relay's loopback port; see processes | Use the relay without a live turn's token; reach the gate (it has no socket); read the state directory, the approval socket or the gate's state | 0700/0600 modes; the token is the relay's only credential; the gate's one peer is the node the supervisor started |
| **A process of the person's own uid** (a model's command, an injected prompt's, malware as the person) | Everything the person's account can: read their files, signal and kill the node, start any program, reach the relay with a local token | Take the node's place or attach to the gate; ptrace, inject into or read the memory or descriptors of the running node; read the credential; pair the gate to another server; keep a node it started | **The takeover sequence:** start from an allowed command (the person's uid, like the node); stop the legitimate node; connect to the gate in its place and have the gate open the credential's tunnel. It fails at the first step that needs the gate: it has no socket, its one peer is the socketpair end the supervisor gave the node it started, and the supervisor, which only the root-owned service starts, replaces a killed node with a new one of its own making. Attaching to the *running* node fails too: `PR_SET_DUMPABLE=0` and a hardened runtime without `get-task-allow`. The worst it does is kill the node, which restarts |
| **Someone on the network** | Watch the traffic; replay | Read it; downgrade it | `https` only (loopback for development); credential in a header, never a URL; the sealed tokens |
| **A guesser or a leaked code** | Redeem a code | Receive a conversation before the person confirms | 160 bits; 10 minutes; once; rate-limited per address; one answer for every refusal; the pending state; the person's own `pair` fails visibly if theirs was used |
| **A person who left** (a removed or disabled member, a purged account) | Nothing | Reach the workspace through their node | Tunnel closed at once; dropped workspace; the credential refused. Their node's disk keeps what it already received |
| **Root on the person's computer** | Everything the person's account and the gate can, including the credential | Reach another person's data, or more on the server than the node's credential and the person's own account reach | None on that computer: it is out of scope. The server's checks (identity, workspaces, approvals, deadlines) still hold, and removing the node in Settings ends it |

## Failures and limits

- **A node offline** fails a turn with `cli_node_offline`; there is no silent fallback to the
  server's worker. The person chooses the account's location.
- **A turn on a node** has the worker's limits where they apply: one turn per conversation at a
  time, a 30-minute wall-clock limit (`cliworker.DefaultTurnTimeout`) that the server sets as the
  row's deadline and the node applies from the time left in its start request, and at most three
  turns running on a person's node.
- **The server restarts** with a turn running: `node_turns` is durable and holds the original
  deadline, so the node's token keeps working while the row is open and stops at the row's
  deadline, whatever the node says. The re-attach mints no new token. The CLI keeps
  running, the node keeps the turn's events and the relay keeps the token it holds. Past the grace
  period the node stops the turn.
- **The node restarts:** it stops what an earlier run left. The server resumes the CLI session by
  id with the same "interrupted by a restart" marker the worker adds
  ([cli-workers.md](cli-workers.md#stopping-and-resuming)).
- **Away from the computer**, the person cannot take over the browser (no live view) and cannot
  answer a question the node's grace period outlasts.
- **Updates and versions of the CLIs.** The CLIs on a node are the person's own installs, not the
  pinned set of `deploy/cli-workers.json`, so their event formats can differ from the fixtures the
  drivers are tested against. On `main` today nothing reports or warns about a CLI's version: the
  worker has no `/versions` route, `local` mode logs no warning when a CLI differs from the
  manifest, and no screen shows the container worker's CLI versions.
  [cli-workers.md](cli-workers.md#versions-and-updates) describes all three as the worker's design,
  as planned and not built, and this note does not rely on them. **A node's is new**: the node reports its CLIs' versions in `GET /health`, Settings →
  Computers shows them to the person with a warning for one outside the tested range (a new field
  of `GET /api/me/nodes`, in the slice that runs turns on a node), and the turn runs. The node turns
  every CLI's auto-update switch off for what it runs, so a turn never updates a CLI behind the
  person's back. The `taskto` program on the computer is updated by the person, and the gate's copy
  with `sudo taskto node install`; the protocol gate above says when.

## Testing

- **Spaces kept off devices:** a computer's call is refused `space_kept_off_computers` for such a space
  by every tool that reads or writes a space, and allowed on a space with offline downloads on
  (`TestAComputerTurnIsRefusedASpaceWithOfflineDownloadsOff`,
  `TestAComputerTurnReadsAndWritesASpaceWithOfflineDownloadsOn`); the same tools on the server or the
  CLI worker are unchanged (`TestOffTheNodeEveryToolReadsASpaceWithOfflineDownloadsOnOrOff`,
  `TestAServerTurnIsNeverRefusedForOfflineDownloads`, `TestTheNodeEndpointRefusesASpaceKeptOffDevicesAndTheOtherEndpointsDoNot`);
  the setting is read on each call (`TestTheSettingTakesEffectOnTheNextCallOfTheSameTurn`); another
  person's space is still plain `not found` (`TestAnotherUsersSpaceIsStillNotFoundOnAComputer`,
  `TestAComputerTurnNeverLearnsOfASpaceItsUserCannotRead`); and listings and searches leave the space
  out (`TestAComputerTurnNeitherListsNorSearchesASpaceKeptOffDevices`); a change to such a space is
  refused before the owner is asked, with no approval recorded and an earlier one left unused
  (`TestAChangeToASpaceKeptOffComputersIsRefusedBeforeTheOwnerIsAsked`,
  `TestAnApprovalIsNotUsedUpByACallToASpaceKeptOffComputersMidTurn`), one to a space with downloads on
  still waits for the owner (`TestAChangeToASpaceWithOfflineDownloadsOnStillWaitsForTheOwner`), a
  space the owner can't read stays `not found`
  (`TestAChangeToASpaceTheOwnerCannotReadIsStillNotFoundNotKeptOff`), and a read tool or a turn under
  allow all is refused by the tool as before
  (`TestACallNeedingNoApprovalIsRefusedAKeptOffSpaceByTheToolAsBefore`).
- **Pairing:** a code works once, and expires; a wrong one is rate-limited with the one answer; the
  credential and the code are never in the table in clear and never in an audit row; a pending node
  cannot connect; an unconfirmed pending node is deleted; the gate writes the credential 0600 in its
  own directory before it reports success, and the reply to the person's side holds none.
- **The boundary** (`TestGateCredentialUnreadableByThePersonsUser`, Linux, in a container with two
  accounts, as the CLI worker's isolation tests have): as the person's account, a process cannot
  open the credential, list the gate's state directory, read the gate's `/proc/<pid>/mem` or
  `environ`, `ptrace` it or signal it; the gate has no listening socket (the test lists the
  container's sockets and the gate's open descriptors); `taskto node run` refuses to start when the
  credential is made readable to it, as root, and by hand with no inherited socketpair.
- **The same-uid takeover** (`TestSameUIDProcessCannotTakeTheNodesPlace`, same container): as the
  person's uid, a process (1) tries to connect to the gate by every path under the gate's runtime and
  state directories and by scanning for abstract and loopback sockets, and is refused, there being
  none; (2) tries to attach to the running node with `ptrace(PTRACE_ATTACH)`, `PTRACE_SEIZE` and
  `process_vm_writev`, to read its `/proc/<pid>/mem`, `environ` and `fd/`, and is refused by each;
  (3) kills the node, then starts its own `taskto node run`, which exits for want of an inherited
  socketpair, and while the supervisor's new node starts it tries steps (1) and (2) again, and is
  refused; the tunnel is only ever served by the supervisor's node, and the test asserts the server's
  fake saw no connection with another peer. The Linux handoff and the per-child confinement have
  tests of their own, which the gate's first slice must include
  ([Must hold before the gate ships](#must-hold-before-the-gate-ships)). On
  macOS the same checks are `taskto node doctor`'s, run by the install, since CI has no second
  account there. Another test checks that nothing a CLI is given (environment, files, arguments)
  holds the credential, and that the gate forwards only the paths named above.
- **The tunnel:** an in-process node connects and answers `/health` through the h2 client; a second
  `POST /node/connect` is refused while the first tunnel answers, and taken once it does not;
  removal, a disabled account, a deletion request and the admins' switch each close it; a protocol
  mismatch is refused from both sides; a request with an `Origin` header is refused.
- **No state change on a GET** (`TestTunnelUpgradeRefusalsChangeNothingAndTheSuccessChangesOnlyTheConnection`): a snapshot of the database **and
  of the in-memory registry and tickets** (each reservation's node, ticket hash and deadline; the
  slot's connection is the live subscription and is not part of an entry) is taken before and after
  a valid `GET /node/tunnel`, and after each refused one: without a ticket, with an expired one,
  with another node's, and with a slot already filled. Every snapshot is identical. The
  registration, the reservation and `last_seen_at` change only through the POST, the reservation's
  own deadline or end, and the keepalive loop.
- **Leaving a workspace with a node that serves two** (`TestLeavingAWorkspaceKeepsTheTunnelForTheOthers`,
  slice 2, `internal/nodes`): a node serves A and B and the person leaves A; A is dropped from its
  list in the same transaction as the membership, the tunnel still answers `/health`, and it
  closes only when they also leave B, after which `POST /node/connect` is `node_no_workspaces`
  (`TestLeavingTheLastWorkspaceClosesTheTunnel`). In slice 3,
  `TestLeavingAWorkspaceStopsOnlyItsTurns` runs a fake-CLI turn in each: after the person leaves
  A, A's turn is stopped, its `node_turns` row is ended, its token and a tool call in A are refused
  with `node_workspace_removed`, its pending approval is gone, and B's turn runs on with a working
  token.
- **A node's turn** with the fake CLIs ([`internal/cliworker/clitest`](../internal/cliworker/clitest)):
  events and the answer stream through; `cli_node_offline` when away; the node stops its turns
  after the grace period (with an injected clock), and at start by the recorded groups; the node
  refuses root, a passwordless `sudo`, an unknown CLI, a path in a spec, a foreign identity and
  `allow_all` (the entry's refusal of root and of a passwordless `sudo` or `doas` is
  `TestTheNodeEntryRefusesRootBeforeItTouchesADescriptor` and
  `TestTheNodeRefusesAPasswordlessEscalationBeforeItSignalsReadiness`; `doas` is asked as
  `doas -n true`, so a rule for another command is not seen).
- **Untrusted replies:** an oversized event, a huge reply, an unknown event type, a `saved` for an app
  the turn did not make, a claim that a finished turn is still running and a token after the
  deadline are each refused or dropped.
- **The deadline survives a restart** (`TestAFreshServiceAcceptsTheTokenUntilItsDeadlineToTheMillisecond`,
  `internal/cliaccounts`, with an injected clock): a new service is built on the same database and
  key (the restart), and the same token that was minted before is accepted one millisecond before
  the row's deadline and refused at it and after it. A replacement after a node restart is a
  separate case: `TestALostTurnIsReplacedOnceAtTheSameDeadline` checks that the replacement's row has
  the first row's deadline, and `TestEveryClaimOfATokenMustMatchTheRow` that a token whose nonce is not
  its row's is refused (each row draws its own nonce). A migration test
  (`TestNodeTurnOnlyEnds`) shows that an update of `deadline_at` fails.
- **Tools:** a node-bound token is refused at `/cli-mcp`, an unbound one at `/node/mcp`, a token of
  another node's turn is refused, the credential alone is refused, and both together act as the
  owner only. After a server restart a running fake CLI's next tool call through its relay
  succeeds with the environment it started with.
- **Approvals** (`TestNodeMCPNeverRunsAChangeWithoutTheOwnersAllow`): a client with a valid
  credential and token posts `write_doc` and `create_card` straight to `/node/mcp`: nothing is
  written and a pending row is made; a batch is refused; a read-only tool runs; an `allow_all`
  conversation runs; after the owner's Allow the exact call runs once, the same approval a second
  time is refused, a changed argument is refused, and Deny and expiry are refused; another person
  answering gets `404`, and no node route can set an answer.
- **Cross-user:** another person cannot list, confirm, remove, configure or name a node, cannot run
  a turn on it, and cannot use its relay (home connection) as another Unix user.
- **The filter:** a page cannot reach loopback, a private address, a name that resolves to one, or
  the node's relay through Chrome; a public address works; `--allow-lan` is not settable from the
  server. The real-Chrome tests are opt-in, as the browser's are, and the Browser workflow requires
  them to pass (`TestRealChromeAnswersTheProxyChallengeInEveryTab`,
  `TestRealChromeSendsNothingButToTheFilter`, `TestRealChromeSendsNoUDPAndNoLANTrafficDirect`,
  `TestRealChromeNothingRunsBeforeTheChallengeIsAnswered`). The home connection keeps no log:
  after traffic, the node's state directory holds no file with a host, URL or body.
- **Guards:** each guard has a test that fails when it is removed, as the common brief asks.

## Slices

Each is one pull request. This note is the first.

1. **This note.**
2. **Pair and connect:** the migration (`nodes`, pairings, the workspaces a node serves), the
   pairing and management routes, the confirm step, audit and its labels, `internal/nodes` (the
   registry, `POST /node/connect` with its ticket and `GET /node/tunnel`, the connect handler behind
   `internal/drain`, keepalive, the replace rule, closing on removal, disabling, deletion and
   leaving a workspace, and the rule for a node that serves several), **the gate and its supervisor**
   (`taskto node install`, `uninstall`, `supervise`, `gate` and `doctor`, the root-owned copy, the
   socketpair attachment, the node's undebuggability on each platform, the boundary test and the
   same-uid takeover test), `taskto node pair` and `run` (with the privilege checks, the boundary check and the state
   lock), Settings → Computers with the consent text, `docs/api.md` and `docs/install.md` (the
   reverse proxy's WebSocket line, the gate's install). Built on `main`, on Linux: pairing and the
   management routes, the registry and `Service`'s tunnel (`POST /node/connect`, `GET /node/tunnel`, the
   health probe, the replace rule, the five-second re-read, `Service.Close`), mounted in
   `cmd/taskto` behind the operator's switch `-paired-computers` (off by default; `Service.Close` runs at
   shutdown at the same time as the HTTP drain, and a Close that does not return in time keeps the data
   directory locked); the gate, the supervisor, `install`, `uninstall`, `pair`, `run` and `doctor`
   (`cmd/taskto/gate_runtime_linux.go`, `internal/nodes`). The gate ships under the two conditions of [Must hold
   before the gate ships](#must-hold-before-the-gate-ships): the protected handoff and the
   per-child confinement on Linux. On any other system these commands answer that they need Linux.
3. **CLI turns on a node** (built in parts: the contract and strict client, the schema, the node's worker mode (`cliworker.Config.Node`) and its routes (`cliworker.NewNodeHandler`, mounted by `nodes.NodeOptions.Turns`; [cli-workers.md](cli-workers.md#worker-modes)), the node worker's process lifetime (the deadline from admission, one turn per conversation, the record the helper publishes before it execs, the sweep at start, the grace stop on a `TunnelState`) and its `/health` with the CLI versions and the boot id, and the server's turns on a computer (above) are on `main`, behind the operator's `-paired-computers`; the node's login and status routes, with the sign-in's attempt on the wire, are built the same way, and `taskto node run` builds the worker, with `/node/mcp` and the relay): an account's location, the node's worker mode, the hardened remote
   client, `cli_node_offline`, node-bound tokens, **`node_turns` with its durable deadline**,
   `/node/mcp` and the relay that holds the turn's one token,
   **the server-enforced approvals (`node_tool_approvals`, the owner's list and answer, the
   relay's wait), which are part of this slice and not after it**, the untrusted-reply rules, the
   node's local switches, the workspaces and the admins' switch, the CLI versions in Settings,
   Settings → CLI accounts, and the cross-user tests. The person's files in a node turn's working
   folder (slice 6 of [cli-files.md](cli-files.md)) are built on `main` with this slice's routes.

   **`/node/mcp`, the server's half** (`internal/nodes/mcp_route.go`, `internal/mcpserver/nodes.go`,
   `internal/cliaccounts/nodetools.go`, [docs/api.md](api.md#post-nodemcp)): the route behind the
   paired credential, one uniform refusal, a cap of eight calls per computer, read and call windows,
   a closed JSON-RPC method list with strict decoding, and a token kind of its own (`ttn1.`, sealed
   with the server key and bound to the execution, computer, person, workspace, conversation, the
   person's identity, the row's nonce and its deadline in milliseconds). It is on only
   with `-paired-computers`, the CLI workers and a server key (see Activation below); otherwise
   nothing serves it, no turn mints a token and the route answers `404`. Decisions of this part: the token is never rotated or swapped while a turn
   runs, and no route of a node takes a new one (it lives as long as the row it names is open, ends
   with the row or its deadline, and is read against the row at every call, so a server restart
   changes nothing here); a replacement execution after a node restart is a new row with a new nonce
   and a new token; the schema's `tools_seq` and its trigger are unused;
   a call is admitted again when it is dispatched, inside one read-only transaction, and a call already running when the permission, the turn or the conversation changes may finish or be refused by its own later check (the next call is refused), as a turn on the server does; the tools
   offered are those with no `no_token`, `conversation_only` or `no_mcp` flag; a call that
   changes something waits for the owner's approval below. The list of tools comes in pages of six, and a call's context ends with its request's deadline or
   cancellation (checked again between admission and the tool); a write already inside the knowledge base finishes. The tests: the refusal matrix, the cap and the
   windows (`internal/nodes/mcp_route_test.go`), the closed message list and the status of an approval
   refusal (`internal/mcpserver/nodes_test.go`), and the token's claims, kinds, the admission table
   and the permission rule (`internal/cliaccounts/nodetools_test.go`). The approvals are described below.

   **Checked again when work is dispatched** (`dispatchable` and `dispatchFrom` in
   `internal/cliaccounts/nodeturns.go`). Admission is not enough: a grant, a membership, the admins'
   switch or the computer itself can be lost between admitting a turn and sending it. So the server
   reads the turn's own row once more, in one statement, right before each request that carries work
   or a person's decision to a computer: a turn's start, the owner's answer to a question the
   computer asked (and the request that reads that question), the read of a turn's events (asked after
   the computer's link is found, so a loss during the lookup is seen), and every tool call at
   `/node/mcp` (the same statement is the call's admission). The statement holds only
   when the turn is open and before its deadline, the computer is paired and not removed, the person
   is not disabled or being deleted and the computer still has their identity, the computer holds a
   grant for **that turn's workspace** (a grant of another workspace does not count), the person is
   still a member of it, the workspace's computers switch is `allowed`, the conversation is the
   person's own and not archived, and the account is still the pinned placement on this computer. The
   schema's triggers already end a turn's row when most of these are lost; the dispatch asks the
   loss itself as well, so a loss that no trigger turns into an ended row (the person's identity
   changing, a trigger missing) still sends nothing. When the answer is no, nothing is sent, and the
   exact execution is ended (`revoked`, or `expired` past its deadline), a refused tool call included,
   so that it stops counting against the computer's three turns, and no other execution is touched;
   listing a conversation's questions is a `GET` and only refuses, it ends nothing; a turn that ended another way keeps its end, and a database
   error refuses the dispatch without ending anything, except that a turn's start that fails this way closes its new row as `failed_start`. Not gated, on purpose: the node-wide health
   probe and the stop for an execution, which only ends a turn. What stays open (and the check is not a promise that every call in flight finishes: the call's own later checks can still refuse it): a read of the
   database cannot be ordered with the bytes leaving, so a loss that commits between the read and the
   write, and a tool call already running when the loss lands, are finished or refused by the
   tunnel's loss cutoff and by the next dispatch, not by this check. The tests are
   `internal/cliaccounts/node_dispatch_test.go`: one table of losses (the computer revoked, the
   person removed from the workspace, disabled, their deletion requested, the switch off, the grant
   lost with another still held, a grant moved, the identity changed, the account removed or moved
   with its generation kept, the conversation archived or replaced by another person's with the same ID, the computer's
   pairing cleared), each run with the schema's triggers and with
   the end-triggers dropped, through the start, the answer (before the question is read and between
   reading it and sending the answer), the question list, the events read and a tool call, plus a loss
   of another person, workspace or computer that leaves the turn alone, an established end that is
   kept, a refused tool call that ends only its own execution
   (`node_dispatch_refusal_test.go`), a list of questions that writes nothing, and a wait that pauses
   when it cannot end a row. The approvals (`node_tool_approvals`) use
   the same statement for the creation of a question, the claim of an allowed approval and the
   computer's poll of it (`TestAnApprovalsClaimCreationAndPollStandOnTheDispatchStatement`). The poll
   also asks `conversations.PrincipalOf`, as every tool call does, so a conversation that has a
   participant or a hold on its tools answers a poll as it refuses a call
   (`TestThePollRefusesWhereDispatchRefusesTheConversationsPrincipal`).

   **The node's relay and the server's activation** (`internal/nodes/toolrelay.go`,
   `cliworker.NodeMode.Relay`, `cmd/taskto/nodetools.go`). The relay is one listener on
   `127.0.0.1:<port>` that a node process makes once and keeps, and a turn that comes with a tools
   token gets one registration in it, made while the turn is created (after the checks that can
   refuse it, so a refused or attached start registers nothing) and ended before the turn's end is
   visible, when it is stopped or reaches its deadline, and with the worker. A registration is a
   random node-local token that the CLI holds in `TASKTO_TOOLS_TOKEN` and the relay's URL in the CLI's
   settings; the server's token stays in the node process and is never in the CLI's environment,
   arguments, settings or the helper's request. The relay serves only `POST /mcp` on its own
   `127.0.0.1:<port>` host, with no `Origin`, one JSON `Content-Type` and one `Bearer` token it knows;
   a request with no token, a wrong one or one that has ended is refused alike, and a request of the
   wrong shape (path, method, host, `Origin` or type) gets its own status. It sends the CLI's message through the gate with the
   registration's server token, **once**: a call that fails after it was written is answered `502 the
   outcome of this call is unknown` and never sent again, and a gate that is busy is a `503` that says
   nothing was made. It allows four calls at once per execution and eight in all, checks the
   registration again after the body is read, again as the link's writer takes the call (a call still
   waiting for the writer when the registration ends writes no frame) and discards a reply that comes
   after the end. What it cannot do is cancel a call whose frame has begun to be written: the server decides whether to run a call that
   arrives after its row ended (it refuses it), and a call it admitted just before may have finished.
   A `409` that is the server's own approval refusal (a JSON-RPC error result that names
   `node_tool_approval_required`) is given to the CLI as a `200` with that result, which is its final
   answer in this slice (the wait for an Allow is the approvals' slice); any other `409` stays one. A
   turn that carries a token on a worker with no relay is refused and a turn with no token gets no
   tools. The hook answers a taskto tool at once only for a turn that has a registration; on any
   other turn the name asks like any tool.

   The local switch ("this computer asks before it acts", `allow_unprompted`) governs the CLI's own
   tools and commands on the computer. For taskto's tools the owner's setting for the conversation
   decides, at the server, as before. The notice says so.

   **Activation.** With `-paired-computers` on and the CLI workers on, `cmd/taskto` gives the CLI
   accounts the server key for the node's tokens and the nodes service the handler of `/node/mcp`;
   with either off, or no key, neither is set and the route answers as before. The same switch sets the
   node directory (`cliaccounts.Service.SetNodes`, answered by `nodes.Service.Online` and `Remote`: a
   computer is online only with a joined tunnel that is not closing, and a person gets a client only for
   a tunnel that is theirs) and starts the reaper of owed stops, so a person's turn is placed on their
   computer whenever the account's location says so. On the computer, `taskto node run` builds the
   worker in node mode with the relay, serves its turn, login and health routes behind the identity
   check, and gives the link to the relay and to `WatchTunnel` before the first request is read
   (`nodes.NewNodeCLIFactory`, `nodes.NodeOptions.CLI`). Its own settings come only from the person's
   flags and the `cli` section of `<state>/node.json`, never from the server: `--workdir` (the folder the CLIs' working
   folders live under, default `<state>/work`) and `--allow-unprompted` (the local switch above); the
   file is strict (no link, owned by the person, owner-only, 16 KiB) and a flag wins over it,
   `--allow-unprompted=false` included. The program found is checked again each time it is used, and what runs is the file the check
   resolved to (a link is followed once, by the check), never the link a later update could retarget. The check is made again right before a version probe.
   **The helper starts the program from a descriptor it holds.** In node mode (a worker with a trust
   check) every request that starts a CLI, a turn, a sign-in, a status or logout command and the version
   probe, carries `held_bin`; the helper (`internal/cliworker/heldprog_linux.go`) then does not look
   the program up by name again. It opens the program's folder (`O_PATH|O_DIRECTORY|O_NOFOLLOW`) and the
   program inside it (`O_PATH|O_NOFOLLOW`), and checks both on the opened descriptors: the folder is a
   directory, the program a regular file with an execute bit, both owned by root or the person and not
   writable by group or others (a link, a pipe, a path that is not absolute and clean, or a file of
   another owner is refused, and nothing is tried by path instead). A compiled program, and one the
   helper cannot read (execute-only), is then executed from that descriptor (`/proc/self/fd/N`, close-on-exec,
   so nothing is inherited): the kernel opens the very file that was checked, whatever happens to the path
   afterwards. A script (it starts with `#!`) keeps its own path, since the interpreter and a wrapper's
   `$0` need the real name: the helper checks that the path still names the file it checked, in the
   instant before the start, and refuses if it does not. The guarantee is therefore exact for compiled
   programs and a narrow window (between that check and the kernel's own lookup, and the interpreter's own
   lookups, such as Node.js loading its entry by name) for scripts, and it covers the program only:
   the folder's ancestors are not part of the check, so a person's own process or root who can change
   an ancestor can still make the path lead to another file that passes the same check. A program that
   fails the helper's check ends the turn as any helper failure does, with no path in the text; the
   worker's own earlier check is what answers whether a CLI is available. Container workers keep
   starting the program by path. The tests: `TestAProgramReplacedAfterItWasOpenedStillRunsTheFileThatWasChecked`,
   `TestAScriptReplacedBeforeItIsStartedIsRefused`, `TestAProgramThatIsNotTrustedIsNeverOpened`,
   `TestANodeStartsATurnAndAProbeFromTheCheckedFile`, `TestANodeThatChecksProgramsRefusesALinkAsTheTurnsProgram`,
   `TestANodeThatChecksProgramsRefusesALinkAsTheProbesProgram`, `TestAScriptThatFindsItsSiblingsByItsOwnNameRunsInATurnAndAProbe`
   and, with Node.js on the helper's fixed `PATH`, `TestAnNpmStyleLauncherRunsInATurnAndAProbe`. The CLIs are found
   only in the account's `~/.local/bin` (the home taken from the effective uid, never `$HOME`),
   `/usr/local/bin`, `/usr/bin` and `/bin`, and only if the program and the folder it really is in
   belong to root or the person and are closed to group and others. A working folder is
   `<workdir>/<pairing id>/c<conversation>`. A turn's CLI runs as the person, with the relay's
   node-local token and never the server's. A killed node leaves its CLI groups to the next start's
   sweep. The tests: the relay's refusals, caps, windows and mapping
   (`internal/nodes/toolrelay_test.go`), the real link (`toolrelay_link_test.go`), the gate refusing a
   reply that reflects the turn's token (`gate_relay_test.go`), the worker's registration, release and
   leaks, and a fake CLI's calls through the real relay (`internal/cliworker/node_relay_test.go`), and
   the activation (`cmd/taskto/nodetools_test.go`, `cmd/taskto/node_cli_linux_test.go`,
   `internal/nodes/directory_test.go`, `internal/nodes/node_cli_unix_test.go`, and, end to end through
   the real tunnel, gate relay, factory and a fake CLI, `internal/nodes/node_cli_e2e_linux_test.go`:
   a turn's tool call reaches the server once and a revoke ends a running turn at once).

   **The approvals** (`internal/db/migrations/0125_node_tool_approvals.sql`,
   `internal/cliaccounts/nodeapprovals.go`, `POST /node/mcp/approvals/{id}` in
   `internal/nodes/mcp_route.go`, [docs/api.md](api.md#post-nodemcp)): on whenever the tools route is
   (the activation above, `cmd/taskto/nodetools.go`, sets `nodes.Service.SetApprovals` beside `SetTools`); with it off no row
   is written. The tests: the whole sequence through the real SDK
   (`TestNodeMCPNeverRunsAChangeWithoutTheOwnersAllow`), one Allow and many racers
   (`TestAnAllowRunsExactlyOneCallEvenWhenRaced`), each predicate of the claim
   (`TestAnApprovalIsClaimedOnlyForTheCallItWasGivenFor`), `allow_all` and a used approval
   (`TestAnApprovalIsNeededEvenWhenTheConversationNowAllowsEverything`), expiry and a retry
   (`TestAnExpiredQuestionIsReplacedAndNeverClaimed`, `TestConcurrentIdenticalRetriesAfterExpiryMakeOneQuestion`),
   a space made again under its id (`TestAnAllowIsForTheSpacesAsTheyWere`), the live turn
   (`TestEveryLiveChangeRefusesTheClaimTheQuestionAndTheAnswer`), every ending
   (`TestQuestionsGoWithTheirTurnAtEveryEnding`), the caps (`TestACapOfPendingQuestionsHoldsPerTurnAndPerPerson`,
   `TestATurnKeepsAtMostAHundredAndTwentyEightQuestions`), the owner and the namespace
   (`TestTheOwnerSeesAndAnswersOnlyTheirOwnQuestions`, `TestTheServersIDsAreNeverTheWorkersAndTheWorkersNeverTheServers`,
   `TestAHangingComputerDoesNotHideTheServersQuestions`, `TestARacedAllowAndDenyAreOneTransition`), the
   poll (`TestThePollGivesTheStateOfOnlyThisTurnsQuestions`, `internal/nodes/mcp_approvals_test.go`), the
   header and the canonical text (`internal/mcpserver/nodes_approval_test.go`), the schema
   (`TestTheApprovalsTableRefusesWhatTheStatementsNeverWrite`, `TestAQuestionsStateOnlyMovesForwardAndNothingElseChanges`)
   and the summary (`TestTheSummaryShowsTheTargetsBeforeTheContentAndStaysInItsBudget`,
   `TestTheSummaryEscapesWhatCouldMislead`). A call that changes something is checked again at the last
   point before the tool writes (`agenttools.Caller.Last`, called at dispatch and right before the
   knowledge base's four writes): the turn is still open and the conversation still the owner's, not
   shared, and either its approval is still the used one or the conversation still allows everything
   (`TestAnApprovedWriteIsCheckedAgainBeforeTheStoreAndNothingIsWrittenWhenItFails`,
   `TestAChangeUnderAllowAllIsCheckedAgainBeforeTheStoreWhenTheOwnerResetsToAsk`,
   `TestAChangeOfAnotherKindOfToolIsCheckedAgainWhenItIsDispatched`). Limits: ids inside a space
   (boards, cards, apps) are not bound to a generation by this part, and a write that is already
   inside the knowledge base finishes.

   Built so far (`taskto node run` now serves the node's turn, login and health routes, see the
   activation above): the schema (`node_turns`, an account's
   `node_id` and generation), the node worker's contract and strict client, and **an account's
   location**: `PATCH /api/me/cli-accounts/{account}` with `node_id` (one transaction: the
   caller's own live computer, the account's `reconnect` state and cleared login facts, the
   `cli_account_location_changed` audit event, and the end of the account's open `node_turns`),
   a computer's revoke deleting its accounts, and sessions, usage and login state that belong to
   one placement of an account (its generation), so an event of the placement an account left
   changes nothing of the one it has now. An account on a computer is never started on the server's
   worker (`TestAnAccountOnAComputerIsNeverPickedForTheServersWorker`). **Signing in on a computer, server
   side** (`POST …/login` with `node_id`, then the poll, code, cancel and `check` routes): the
   place of a sign-in is the account's `node_id`, or, for a slot with no account yet, the
   computer pinned in memory when it began; it goes through `cliaccounts.NodeLink` (the node
   directory, `nodes.Service`, is one), to the routes of the worker's login
   API with the paired identity in the header, and never to the server's worker, its installed
   CLIs or its one-user rule. The computer's reply is checked against the account asked for, its
   `url_trusted` is replaced by the server's own, and a late result is written only for the
   account and generation the sign-in began on. The node's side of these routes is
   `cliworker.NewNodeHandler`, mounted by `taskto node run`. A CLI's availability for a computer's account is the computer's own `/health`, kept for a
   minute. A computer's row deleted for good (the purge of its person) takes its turn rows
   with it; a computer that is only revoked keeps its turns, ended as `revoked`, with their stop
   still owed.
   **The web app's part** (Settings → CLI accounts, only when `GET /api/me` says `computers`): each
   Claude Code, Codex and Grok Build account has a **Runs on** choice (this server, or one of the
   person's confirmed computers that serves a workspace), a move asks first because the account then
   needs a new sign-in (`PATCH` with `node_id`), a sign-in for an account not yet connected sends
   the chosen place (`POST …/login` with `node_id`, also for another account and for a CLI the
   server doesn't have), an account on a computer shows whether it is online, and while it is not
   (or no longer paired) it offers no check or sign-in, only moving it and disconnecting it. The
   CLI versions are not shown yet: the account reply does not carry them, and Settings → Computers
   lists a computer's system, program version and address only.
4. **Chrome on a node:** the node's `browser.Manager`, the dedicated profile, the filtering proxy,
   the routes without `live`, the per-person choice of where the browser runs, and the web app's
   "running on your computer" state.
5. **The home connection:** the node's `CONNECT` handler, the per-user authenticated relay in the
   worker, the setting and its audit event, and the browser panel's control and text.

The owner has answered the three **data** questions ([below](#open-questions-for-the-owner)): they
are decided and no longer hold anything back. Still held until the owner answers: shared accounts on
a node, the everyday profile and login, and the hardenings.

## Private compatibility prerequisite

The compatibility exchange is the first thing on the inherited stream after the two sides
have authenticated each other (below); it is not the stream's first bytes. The node sends
the 11 ASCII bytes `taskto-node` followed by the four bytes `00 00 00 03` (three zero bytes,
then the version byte 3; 15 bytes in all); the gate checks that exact frame and replies with
the 11 ASCII bytes `taskto-gate` and the same four bytes. The exchange checks protocol
compatibility only and carries nothing else. Both sides require a deadline, refuse any other
frame, a short frame, a closed stream or a byte after the frame, and close the stream on
failure. Every chunk of a frame must arrive with the kernel's credentials of the expected
peer (PID, UID and GID), exactly one credentials record per message and no descriptors, so
a frame is never accepted on the strength of an earlier message. The older helper that
converts the inherited file to a connection and runs the same frames
(`CompatibleHandoff`) is not used by the runtime, because a connection hides each chunk's
credentials.

Runtime integration must retain the trusted supervisor's exclusive descriptor inheritance and
closure contract, verify the child identities, isolation and gate credential boundary, and fail
closed if the exchange fails. In particular, peer credentials on the socketpair created before
child launch do not identify its later holders. The supervisor must first receive local node
readiness, then start the gate; compatibility is a separate post-start check, not a condition
of that readiness.

After node readiness, the supervisor passes the started node's PID to the root gate
bootstrap and reserves descriptor 4 with a duplicate of the gate socket. The
bootstrap checks the reservation and replaces it with a sealed, root-owned
in-memory file containing the verified supervisor metadata and expected node PID.
The fixed reduced-gate entry consumes the descriptor after exec. The reader checks
the file type, ownership, seals, size and PID range, reads from offset zero, and
closes the descriptor on return. The expected PID is an input to future peer
authentication. The entry closes the socket and exits before opening the protocol.

The gate proves its identity back to the node the same way. The node cannot read the
root-only metadata and the gate does not exist when the node starts, so the supervisor makes
a second pipe with the socketpair and gives the node its read end as descriptor 5, which the
node checks (a pipe, read-only), marks close-on-exec and claims once. The supervisor keeps
the only write end and passes it to no child. It also enables credential delivery on the
node's end of the socketpair before the node starts, and the node refuses a socket without it.
Node readiness still comes before gate startup: only after the gate has started does the
supervisor write one fixed frame to the pipe and close it, the frame being the marker
`taskto-gate-id` with a version byte, then the gate's PID, UID and GID as big-endian 32-bit
numbers. The PID is the process the supervisor started, which the bootstrap keeps through
its exec. A frame that cannot be written stops the gate and the node. The node reads exactly
that frame before its deadline and refuses a different length, marker or version, any
trailing byte, a PID, UID or GID of zero or all ones, and a gate whose PID, UID or GID equals
its own. Only then does it send its one byte; the node sends nothing before the frame is
valid. The gate sends its own byte (the value 2) only after it has authenticated the node,
and the node requires it to arrive with kernel credentials equal to the frame's PID, UID and
GID within its deadline. Every wait and both sends share a deadline: a send into a full queue
gives up at the deadline instead of blocking, and no byte is sent after it. Each side has one
deadline of 20 seconds. The node sets its own before it signals readiness, and the gate sets
its own when it starts, which is after the node is ready, so the gate's deadline is never
earlier than the node's. After it has sent its byte the gate uses the rest of its 20 seconds
to wait for the node to close its end, so the supervisor, which ends the pair when either
process ends, cannot cut the node's check of the gate short; a closure that arrives after the
gate's deadline is refused, as is a frame whose end arrives after the node's. The node
refuses a descriptor 5 that is not readable (a path-only descriptor is refused), and when it
refuses its own identity it closes its descriptors before it returns. A refusal on either
side ends that process with an error and the supervisor ends the other.

The compatibility exchange then runs on the authenticated stream, in this order. Before it
reads a byte from the node, the gate checks that every thread of the node it was told of
reports `TracerPid: 0` in `/proc/<pid>/task`, and refuses the node when a status is missing,
unreadable, repeated or malformed, the process has no threads, or any thread is traced; the
gate then reads and checks the node's byte and sends its own, as before. The node, once the
gate's byte has authenticated, sends its compatibility frame; the gate reads it and only then
sends its own; the node reads that. Before replying, the gate refuses a frame followed by
another byte, and its wait for the node to close ends only when the node has shut down both
directions of the connection (by closing its descriptor or by shutting the socket down in both
directions, which the gate cannot tell apart), so a node that has shut down only its writing
side is still checking the gate's frame. The node's refusal of bytes after the gate's frame
covers the bytes already queued when it accepts the frame; it ends at once after that, and the
gate itself sends nothing after its frame. The gate's deadline starts when the gate starts,
before it scans the node's threads, so that one deadline covers the scan and the exchange: the
scan stops at the first thread it would read after the deadline and refuses the node, and the
node's own deadline is unchanged.
The gate compares its own real, effective and saved user and group IDs with the installed
metadata as unsigned 32-bit numbers, since a 64-bit system call wrapper returns an ID above
2^31 as a negative number. Both sides still stop before the protocol: the gate neither opens
nor reads the credential, makes no network connection and has no pairing, and each exits
with an error saying the runtime is not yet available.

### How a pairing code reaches the gate

The supervisor owns one root-only control socket, `/run/taskto-node/control.sock`, in a
directory that must be root's with mode 0700 (a directory that is not is refused, and the
client refuses it too). One lock file in that directory gives the socket one live owner, so a
second supervisor never takes a live socket, and a leftover socket of the owner is replaced only
when nothing answers on it. `sudo taskto node pair` connects, checks that the
listener is root, sends one frame (a four-byte length of at most 2048 and a JSON body with the
server, the code and the name) and closes its writing side. The supervisor checks the peer's
user ID with the kernel, reads exactly that frame and then the end of the stream before it
forwards anything, and answers one fixed status (paired, refused by the server, already paired,
busy, not running, failed) and, only when paired, the check phrase; the command refuses a reply
with anything after it, and when the request was sent and no valid reply came back it says the
outcome is unknown and what to do (see below). It forwards the frame
unread to the gate and never reads the credential.

On Windows the same frame and the same fixed statuses travel over the supervisor's control pipe instead of a socket ([the Windows design](paired-computers-windows.md)): `taskto node pair` from an elevated console connects to the pipe, whose server it has checked, and the supervisor passes the frame to the gate.

The supervisor creates two anonymous pipes with the socketpair: the gate reads requests on
descriptor 5 and writes replies on descriptor 6. Only the supervisor holds the other ends. They
are close-on-exec everywhere except in the gate, they are never given to the node, and the
supervisor closes its copies of the gate's ends once the gate has started, so the gate's exit
is seen as the end of the stream. The bootstrap refuses to start the gate unless descriptors 5
and 6 are anonymous pipes with the right direction, keeps exactly those two across its exec,
and the gate checks them again and marks them close-on-exec when it claims them. Only after
the compatibility exchange does the gate read a request. One request is in flight: while it is
unanswered another is answered busy, and a request whose exchange fails, or ends at its
30-second deadline, retires both pipes, so a late reply is never read as the next one's; so does
a reply that is followed by another, or one that was already waiting before the request. The
gate numbers the requests it reads and each reply carries its request's number, so a reply that
is delayed past the next request is refused too. The
descriptors 5 and 6 must be two different pipes.

The gate takes a request only after checking it again: a code of eight groups of four base32
characters, a printable name of at most 200 bytes, and a server that is `https`, or `http` on a
loopback address, with no user name, query or path. It holds a lock in its state directory for
the whole request. It refuses (without sending the code) when anything is named `credential`
in the state directory, posts the code through `internal/egress` (public addresses and
loopback for `https`, loopback alone for `http`, no redirect, no proxy, 15 seconds), accepts
only a `201` with a body of at most 4 KiB that has exactly the node's number, a 43-character
credential and a phrase of three words of the server's list, and writes the credential and the
server address (two lines) as a new file of mode 0600 that is synced and renamed into the directory without replacing one, and
only then syncs the directory. Only the status and the phrase go back. A reply that is lost
after the server accepted the code leaves a pending node that expires in ten minutes: remove
the waiting computer in Settings and make a new code. If the credential was kept and the
phrase was lost, `sudo taskto node uninstall` clears it before pairing again.

`taskto node supervise` runs the supervisor as root (it refuses any other user and any
argument) and starts the node and the gate again, with a wait that doubles from one second to
thirty and starts over after a run of a minute, whenever either ends; a signal ends it and
kills both. Between two runs no gate is attached, so a request is answered "not running".
The node stays up after the compatibility exchange (see [The link between the gate and the
node](#the-link-between-the-gate-and-the-node)), so a running system keeps the gate until either
ends. The server serves `/node/pair` and the rest only when its operator turns paired computers on
([install.md](install.md#paired-computers)), so pairing a computer end to end needs that switch.

### The link between the gate and the node

After the compatibility exchange the node sends one more authenticated byte, only once it has
validated the gate's frame, and the gate waits for it before it puts anything but the pin on the
socket. From then on every read, on both ends, is one `recvmsg` whose credentials (process,
user and group) must be those recorded for the peer, with exactly one credentials message and no
descriptor: any descriptor that arrives is closed and the link ends, and so does a message whose
control data or data the kernel reports as truncated, as at the handshake. The socket has one owner
on each side, a wrapper that the frame reader of that side uses.

After the pin the link carries frames, and a tunnel is one span of them: the node and the gate
outlive any number of tunnels. A frame is a type byte (`open`, `data`, `close`), a four-byte
number and a four-byte length, then at most 32 KiB. The gate numbers its tunnels 1, 2, 3 and so
on, without a gap or a repeat, opens one at a time and sends `open` only once the server's
tunnel is up. `data` and `close` carry the number of the tunnel they belong to, in both
directions. Each side refuses, and ends the link on, a frame of a type its peer may not send, a
number of zero, an `open` that is not the next number or comes while one is open, a `data` or
`close` for a tunnel that was never opened, an `open` or `close` with a payload, an empty `data`
frame and a length over the limit (read from the header, before the payload is read or
allocated). A `data` or `close` for an earlier tunnel, which every earlier number is, is dropped:
a frame that was in flight when its tunnel ended is not an error and reaches nobody, the next
tunnel least of all. A frame's bytes must all arrive within 20 seconds of its first byte; between
frames nothing times out. Every payload is its own copy, and a frame's bytes are never read as
another frame: what the server sends is `data` and nothing else
(`TestBytesThatLookLikeFramesAreOnlyBytesInBothDirections`). The gate's write of a frame, with
its deadline, is one step under one lock, so no other frame is written inside it, and a write
that does not finish within 90 seconds ends the link.

The link also carries requests from the node to the gate: `request` (node to gate) and `reply`
(gate to node), each with a number other than zero and a payload of one control byte (the
operation, or the status) and a body, so a body is at most 32 KiB less one byte; an empty
payload or a length over the limit ends the link, read from the header. The statuses are `ok`,
`unsupported`, `failed` and `busy`. The gate has a table of operations that its own code builds,
and **it has exactly two entries**, the relay's ([below](#the-relay-operations)): every other
operation byte, 254 of the 256, is answered `unsupported` with that one byte, nothing runs and the
gate makes no call to the server or anyone else
(`TestEveryOperationByteButTheTwoIsUnsupportedAndTheServerSeesOnlyTheTwo`,
`TestTheProductionGateTunnelRunsOnlyTheTwoRelayOperationsAndNothingLeavesItForAnyOtherByte`).
Nothing read from the link, the record or the server can add an entry; a later slice adds the
entries it needs, on purpose, and `TestTheProductionRelayHasExactlyTheTwoOperations` changes with
it. The gate looks the operation up before it
admits the request, so an operation it does not have is `unsupported` even when four are running;
a known one takes one of four slots, held until its reply is written (a fifth is `busy`), an
operation's error crosses as `failed`
with no text, a result over the limit is `failed`, and a request number that is already running
ends the link; the duplicate is refused before any reply, so it never settles the call that is
running. A `request` that arrives before the gate has written the pin ends the link and nothing
is written back, so a reply never precedes the pin: the gate marks the pin as written, under the
writer's lock and only after the write succeeded, and the reader asks under the same lock, so a
request that arrives while the pin is being written waits for it, and a pin that failed admits
nothing. When the reader fails the gate closes the link at once, so a dial that completes
afterwards finds nothing to send the pin on. `reply` at the gate and `request` at the node end the
link. On the node, `NodeLink.Request(ctx, operation, body)` sends one request at a time: a caller
waits for its turn with its context (a caller that gives up while waiting takes no number),
then, if its context has not ended meanwhile, takes the next number under the node's lock,
registers it, and writes the frame, marking the request started inside the writer's lock just
before its first byte: numbers reach the wire in order, and a reply for a request whose frame has
not started (it can only be waiting for the writer) ends the link (numbers
are never reused on a link, and at the last one `Request` fails without a frame). At most four
are pending (the fifth fails and writes nothing), and a body over the limit fails before any
frame is written. The caller finishes the write of its own frame even when its context ends,
bounded by the same write limit as every frame of the link: the context ends the wait and frees
the slot, never a frame half written. A reply is checked in full before it is matched: its status
must be known and, but for `ok`, it carries no body; a reply for a request given up or already
answered is then dropped (no history is kept), and a reply for a number the node never issued,
or an invalid one, ends the link. When a reply, the caller's context and the link's end meet,
the caller sees one of them, and a request still pending at the end of the link is always
`ErrLinkClosed`. Requests and operations belong to the link,
not to a tunnel: a tunnel that ends ends neither, and a reply that arrives between two tunnels is
delivered. When the link ends every pending request fails with `ErrLinkClosed`, a later one fails
at once, and the context of every running operation ends. What a request carries is never a
tunnel's bytes: what the server sends is `data` and nothing else, so a payload that looks like a
`request` runs nothing (`TestBytesThatLookLikeARequestAreOnlyDataBothWays`).

**The stop frame.** When the server answers the gate's registration with `node_revoked`, the gate
tells the node before it reports and waits: it sends the pin first when no tunnel has come up on
this link yet (the node reads the pin before anything else), then one `stop` frame, which only the
gate sends. Its number is the reason, and the only reason is `1`, removed; it has no payload.
Another reason, a number of zero or a payload ends the link on the node, and a `stop` that
reaches the gate ends the link on the gate. A failed write ends the gate, so the supervisor starts
the pair again and the next run sends it again. On a valid `stop` the node does not exit
(exiting would make the supervisor start the pair again, the gate dial again and be refused again,
which is what the gate staying up without dialling avoids): it closes the open tunnel, if any,
settles every pending request with `ErrLinkClosed` and refuses new ones, opens no tunnel (an `open`
afterwards ends the link), runs the browsers' stop hook once and closes the channel
`NodeLink.Stopped()`, which `Worker.WatchTunnel` reads to stop every turn and login at once
and refuse new ones (`ErrRevoked`); a repeated `stop` changes nothing, and a reply that was in
flight is dropped. The node ends when the link does, as before. `nodes_disabled`,
`node_no_workspaces`, `426` and every refusal that is not the exact envelope send nothing.

The node serves the worker API as HTTP/2 without TLS and nothing else (HTTP/1 is off) on each
tunnel: one connection per tunnel, at most 64 streams and 8 KiB of headers, with no read, header
or idle timer: an idle node waiting for a pairing or for the gate's backoff must not end by a
timer, and a tunnel's liveness is the gate's 90-second no-frame drop. The handler and what it
holds (a worker, a browser manager) are built once and shared by every tunnel, and the browsers'
stop hook runs when the link ends, not when a tunnel does. The only route of the bare node is
`GET /health` (version, protocol, operating system and architecture, nothing else); every other
path is `404` and every other method, `HEAD` included, `405`, and no body is read. A tunnel's end
closes its connection, and with it the contexts of its requests; the node does not wait for a
handler that ignores its context, so one cannot hold a later tunnel or the end of the link. The
node ends when the link does, or when a frame breaks a rule.

Data towards either end is queued, 2 MiB at most per tunnel (`linkInboxLimit`; 256 KiB in older
versions), a piece counting until it is delivered
(`TestAnUndeliveredPieceStillCountsAgainstTheQueue`), and delivered by a goroutine of its own, so a
stalled destination never stops the reader that has to see a `close`: a queue that overflows, or a delivery that does not finish, ends that tunnel only and not the link. The gate
bounds a write to the tunnel by the idle limit: a delivery's window starts when the delivery
starts, the refresh that follows the tunnel's traffic never moves the deadline of a write in
progress (the refresh's check and a delivery's start are one step, so they never disagree about
which of them owns it), and once the tunnel begins to close, whoever closes it, no delivery or
refresh sets a deadline again, so a close is never held behind a write that began after it.

**The server keeps the queues from overflowing.** A computer can answer faster than its uplink
carries, and a server can send faster than the computer takes, so the server limits what is on the way
in each direction, for the whole tunnel (`windowConn` in `internal/nodes/tunnel_window.go`). The limit
is three quarters of the computer's queue:

| The computer | Its queue | On the way in each direction |
|---|---|---|
| says nothing, as older versions do | taken as 256 KiB | 192 KiB |
| says its size, as this version does | 2 MiB | 1.5 MiB of replies; 1 MiB of uploads, the node's own window |

The gate says the size in the header `X-Taskto-Tunnel-Queue` of `GET /node/tunnel`, in bytes. It is a
header because both ends decode the JSON of `POST /node/connect` strictly and would refuse a new field:
an older server ignores the header. The number is untrusted. One that is missing, given twice, not a
plain decimal number or under 256 KiB counts as nothing said, and one over 2 MiB counts as 2 MiB, the
server's own limit (`serverQueueLimit`, `TestAComputersWordNeverTakesTheWindowPastTheServersLimit`,
`TestTheServerOffersANodeTheTunnelWindow`, `TestTheRealGateSaysItsQueueAndGetsTheLargerWindow`). A
computer that says more than it has can only end its own tunnel.

The last quarter of a queue is for what HTTP/2 doesn't count: frame headers, the headers of 64 requests
and the window updates of the other direction (`TestTheWindowsLeaveRoomInTheQueues`,
`TestRepliesFasterThanTheUplinkKeepTheTunnel`, `TestUploadsFasterThanTheComputerKeepTheTunnel`).

- **Replies.** The room is given back when the bytes **arrive** at the server, not when a reader takes
  them, which is what Go's own connection window does: there, a few replies that nobody reads, such as
  a stalled download through the home connection, would hold the whole window and stop every turn on
  that computer (`TestRepliesNobodyReadsLeaveTheTunnelToTheOthers`). `windowConn` leaves out the
  client's window updates for the connection and writes its own.
- **Uploads.** The node gives room back when a handler takes the bytes. An older node offers 1 MiB, four
  times its queue, so `windowConn` passes on only as much of the node's updates as keeps the room within
  the limit. It relies on the node's first update coming before any upload, which holds because the
  server sends nothing but its health request until the node has answered.

What one tunnel may hold in memory, in bytes carried:

- **On the computer:** at most 2 MiB in the gate's queue and 2 MiB in the node's, plus the piece of at
  most 32 KiB each reader has in hand, and at most 1 MiB of uploads that no handler has taken yet.
- **On the server:** no queue of its own. The window bounds what is on the way, 1.5 MiB at most in each
  direction. A reply that nobody reads may hold 4 MiB, the client's limit per stream, whatever the
  window is.

At most one window crosses per round trip, so at 100 ms an older computer answers with about 1.9 MiB/s
and a newer one with about 15 MiB/s (`TestANewComputerAnswersFasterOverADistantLink`). Uploads to an
older computer have the same 1.9 MiB/s there until it is updated.

The node's tunnel state is `NodeLink` (`State() (up bool, seq uint64)`, `Changed()`, `Done()`):
up exactly while a tunnel is open on the link, `seq` growing by one at each transition (a late
reader sees how many it missed), `Changed()` a channel closed at the next transition (take it
before `State()` and none is lost), and `Done()` closed when the link ends, with the state down at
that moment, so a reader that is already down learns that no tunnel will come. `NodeOptions.Link`
hands it over once, in a goroutine of its own while the reader is already serving, so a hook
that waits for `Done()` never holds back the end of the link; the node waits for the hook to
return after the link has ended, but only for the write limit.

The gate keeps the server address with the credential, as one file of two lines
(`<credential>`, `<server>`), written by the same temporary file, sync, rename and directory
sync as before. An absent file is "unpaired". A file that is there but does not parse (empty,
one line, three lines, a bad credential or address, another mode, a link) is "unknown": the gate
dials nothing and accepts no pairing (it says so once in its log), and only
`sudo taskto node uninstall` clears it. The gate reads the file only under the pairing lock and
syncs the directory before it trusts what it read, so it never uses a record whose directory
entry may not be on disk, even after a restart that cut the writer short (until the sync
succeeds the gate waits like a held gate). The whole record may be 1,024 bytes, so the server
address is limited to 979 bytes, and a longer one is refused before the pairing code is spent.

The gate then connects as the design above says: `POST /node/connect` and, with the ticket,
`GET /node/tunnel`, through `internal/egress` (public and loopback addresses for `https`,
loopback alone for `http`), no proxy and no redirect, the certificate checked for the saved
host name, the credential and the ticket in headers only, no cookie and an empty `Origin` (the
WebSocket client always writes one, so the server refuses a non-empty one), a deadline through
the upgrade, a fresh registration for every attempt. The gate takes only `201` with exactly a 22-character `ticket` as the registration's answer; any other status is a refusal and is retried, except `426`, which stops it, and a `403` whose body is a JSON envelope of at most 512 bytes (exactly one object of `application/json` with a string `error`, a string `code` and optionally an object `params`, each once, no other field) naming `node_revoked`, which stops it too, `nodes_disabled` or `node_no_workspaces`, which are retried with the same wait and told once. An end-to-end test runs this dial against the server's real routes, so a path, the ticket header or the answer's status that differs on one side keeps the connection from coming up and fails it (a header that does not change whether the connection comes up, such as `Accept`, is not covered). It copies bytes between the tunnel and the
node, cut into frames, without parsing them. It drops a tunnel that carries no frame for 90
seconds; a tunnel that ends for any cause, the node's own close included, is closed at both ends
and the gate dials again, on the same link, after the wait below. The gate ends, and the
supervisor starts the gate and the node again, only when the link fails or breaks a rule, its
context ends, or its record's account, server or credential is no longer the one it pinned (the pin is sent once per
link, and a record read for a later dial that names another user, identity, server or credential ends the gate
before any call to the server). The wait is a refusal's: it doubles from one second to a minute
with jitter, and is measured from the end of the copy, not of the cleanup; it goes back to one
second only after a tunnel that lived a minute, so a server that accepts and drops at once never
makes the gate spin (a pending node therefore connects within a minute of its confirmation), except
`426`, which stops the dialing for that run and is logged once (`taskto node install` restarts
it).

**What survives, and what does not.** A dropped tunnel, a server restart and a sleeping laptop
end a tunnel and nothing else: the node, its handler and anything it started carry on, and the
next tunnel reaches them. A crash of the gate or of the node ends the link and the supervisor
starts both again, which stops what the node ran (the start sweep, below); that is unchanged.
The private exchange's compatibility frame is version 4, so a node and a gate of the earlier
wires (unframed, framed without requests, or without the `stop` frame) refuse each other at the exchange instead of
misreading each other's bytes. The node's request channel to the gate carries the relay's two
operations and nothing else, and the node's relay calls the first for a turn's tool call; nothing calls the second yet, so a
tool call that needs an approval is refused with that as its final answer.

#### The relay operations

Operation `1` posts one MCP message and operation `2` polls one approval; the node asks for them
with `NodeLink.PostMCP(ctx, token, approval, message)` and `NodeLink.PollApproval(ctx, token,
approval)`, which return the server's HTTP status and body (`RelayReply`) or one of `Request`'s
errors. Their bytes are one shape that the node's encoder and the gate's parser share
(`relay_wire.go`, `TestTheEncodersAndTheGatesParsersAgreeOnEveryFixture`): a two-byte token length,
the turn's token (1 to 2048 bytes of letters, digits, `.`, `_` and `-`), then for a post one byte
that is 0 or 35 and the approval (`na_` and 32 lowercase hex digits), then the message, which is
one JSON object with only JSON white space around it and valid UTF-8, passed to the server byte
for byte; for a poll the approval is the rest and is exactly 35 bytes. A body that is anything
else is `failed` and nothing is sent (`TestABodyThatIsNotWellFormedIsFailedAndMakesNoRequest`), and
the node's calls refuse the same bodies before a frame is written, without taking a request number
(`TestACallWithABadArgumentWritesNoFrameAndTakesNoNumber`). A message that makes the frame over
32 KiB fails before any frame, so the relay's messages are under that size.

The gate builds the request from those fields and nothing else: `POST <server>/node/mcp`, or
`POST <server>/node/mcp/approvals/<approval>`, on the origin of the pairing record, with
`Authorization: Bearer <credential>` from the record, `X-Taskto-Tools-Token`, for a post with an
approval `X-Taskto-Approval`, and the JSON content and accept types; no other header, no query
(`TestTheRelayRequestsAreBuiltFromTypedFieldsOnly`). It reads the record again for every call and
acts only when the record is paired and names the account, **the origin and the pairing** that the link
pinned at its first successful dial (`TestTheGateActsOnlyForTheRecordThatMatchesItsPin`); the
tunnel's dial refuses a record of another account or origin too
(`TestARecordOnAnotherOriginEndsTheLinkAtTheNextDialBeforeAnyCall`). A credential rewritten on the
same account and origin is another pairing: the call is refused, and the link ends at its next dial and
starts again with the new one (`TestACredentialRewrittenOnTheSameOriginIsAnotherPairingAndIsNotUsed`).
The clients are the pairing's own (the egress policy of public and loopback addresses, `http` only
for loopback, no redirect followed, `TestARedirectIsNotFollowedAndNothingIsSentToItsTarget`,
`TestTheProductionClientsRefuseADestinationThePolicyDeniesAndReachLoopbackOverHTTP`), the whole
exchange including the body is bounded (60 seconds for a post, 15 for a poll,
`TestTheWholeExchangeIsBoundedAndAFailedCallFreesItsSlot`), and the call lives as long as the link:
the link's end cancels it and the gate returns only after every admitted operation has ended
(`TestTheLinkEndingCancelsACallInFlightAndTheGateJoinsItsWorkers`,
`TestTheGateDoesNotReturnBeforeAnAdmittedOperationHasEnded`), and an operation that ends after the
link wrote no reply (`TestNoReplyIsWrittenForAnOperationThatEndedAfterTheLink`).

What crosses back is the final status, two bytes, and the body, and only for a status from 200 to
299 or 400 to 599 (the relay needs the `409` that names an approval); the node checks the same
predicate on the reply (`TestEveryStatusTheGateMayRelayReachesTheCallerAndAnyOtherIsAReplyError`).
No response header ever crosses, and a response whose body contains the credential is `failed`, so
a server or a proxy that reflects the `Authorization` header cannot hand the credential to the node
(`TestAResponseBodyThatReflectsTheCredentialIsFailedWhateverItsStatus`; a transformed or split
copy is beyond this check and rests on trusting the paired origin). A body over the limit, an
exchange that ends early, an error and any other status are `failed` with no text. The gate
sends one attempt: it does not retry a request whose reply was lost
(`TestADroppedReplyIsNotRetriedByTheGate`); the HTTP client's own retry applies only to a request
it never wrote, or, over HTTP/2, to one whose stream the peer refused before it processed it
(`REFUSED_STREAM`, or a `GOAWAY` whose last stream ID is below the request's), which was never
handled either. Until the server's `/node/mcp` routes exist, a valid call gets the server's `404`,
which crosses as a `404`.

### The link on macOS

macOS has no `SCM_CREDENTIALS`, so the per-message credential of the Linux link does not exist
there. The gate checks its peer once, when it accepts the connection, and the frames after it carry
no credential. The code is `peer_cred_darwin.go`, `gate_listen_darwin.go`, `peer_frame_darwin.go` and
`peer_stream_darwin.go`; none of it is wired to a running gate yet, which the later slices do.

- The gate listens on `gate.sock` in a directory of its own, `/private/var/run/taskto-gate`, that
  the supervisor makes (`0755`, owned by the gate, never a link; `prepareGateLinkDir`) and that the
  gate checks again before it listens (`checkGateLinkDir`). It is not the pairing control directory,
  which is root's and `0700`. The socket is `0666`: the gate decides who may connect, not the
  file's mode. A stale socket of the gate's own is replaced; anything else in its place is refused.
- The gate holds an exclusive `flock` on `gate.lock` in that directory for the listener's whole
  life, so a second gate cannot unlink a live socket and the first cannot remove its successor's.
- For each accepted connection the gate reads `LOCAL_PEERCRED` (the uid must be the node's) and
  `LOCAL_PEERPID` (the pid must be the one the supervisor took from launchd), reads
  `LOCAL_PEERTOKEN` (the audit token's pid, uid and pid version must be the supervisor's, so an
  endpoint a dead process left open cannot pass for a new process with the same pid), compares the
  start time of that pid from `kern.proc` with the one the supervisor gave it, and reads
  `LOCAL_PEERPID` again, which must give the same pid. The supervisor's pid version comes with
  the wiring of slices 5 and 7; an expectation without one is refused. `LOCAL_PEERPID` answers `ENOTCONN` once the peer has closed,
  so a client that connects and closes at once, or a pid that was reused in between, fails closed.
  A connection that fails any step is closed with no byte read, and the gate goes on accepting
  until its deadline; the first that passes is served and the listener is closed.
- The supervisor's socketpair to the gate is `FD_CLOEXEC` on both ends (made under `ForkLock`), and
  the gate checks the end it inherits (`verifyInheritedPair`: a stream socket of the Unix domain
  whose `LOCAL_PEERCRED` is the account that made it, which on a socketpair is the creator, root).
- The frame reader reads exactly the expected bytes with a deadline, closes any descriptor a peer
  sends with them and refuses it (no `SCM_RIGHTS` is accepted), and refuses data after the frame.
  The link's stream reader refuses descriptors the same way.
- The home connection's and the CLI worker's peer checks read `LOCAL_PEERCRED`
  (`home_peer_darwin.go`, `cliworker/peer_darwin.go`).

### Dropping to the gate on macOS

The supervisor starts `taskto internal-gate-bootstrap` as root with the socketpair on descriptor 3
(twice, so descriptor 4 is a reservation), and the two pairing pipes on 5 and 6. The code is
`gate_bootstrap_darwin.go`, `gate_metadata_darwin.go` and `gate_runtime_darwin.go`; the supervisor
that starts it is a later slice, so nothing runs it yet.

- macOS has no `memfd`, seals, mount namespace, `close_range` or `no_new_privs`, so the bootstrap does
  what the platform has. It checks that descriptor 3 is a stream socket of the Unix domain and that 4
  is the same socket, that 5 and 6 are exactly the request pipe and the reply pipe and nothing else,
  and that the person's home is a directory of the person with no link on its path and with root's
  closed ancestors.
- The gate lists its own open descriptors with `proc_info` (`PROC_PIDLISTFDS`, which has no wrapper in
  `golang.org/x/sys`, so the one call that passes a buffer's address is in `gate_descriptors_darwin.go` with
  a scoped lint rule), so no table size is guessed: every one above 3 (the socket) is marked
  close-on-exec, and then the two pairing pipes are kept for the exec. The list is read again after marking and
  after the drop, just before the exec, and the exec is refused if any descriptor but the two pipes would stay
  open across it. The metadata is an anonymous pipe, filled with at most 4096 bytes, closed on the
  writing side and dup'ed onto descriptor 4; the gate reads it once, refuses anything that is not a pipe,
  a pipe whose writer is still open and a pipe with more than 4096 bytes, and closes it.
- The drop is `setgroups([])`, `setgid`, `setuid`, in that order (macOS keeps the effective group as the
  first group, so the list ends as that one group and nothing else), and the ids are read back from
  `kern.proc` (real, effective and saved user, real and saved group) and `getegid`; `seteuid(0)` must
  fail. Anything else, or any group that is not the gate's, refuses to exec.
- The gate runs under `/usr/bin/sandbox-exec` with a profile that denies reads **and writes** under
  `/Users`, `/Volumes` and the person's home. The home is named by its resolved path (a profile that
  names a link denies nothing, which a test shows), and a home with a quote, a backslash or a control
  character is refused so it cannot end the string. The profile is the second wall: the account is
  the boundary.
- Tests: the metadata, descriptor, pairing-pipe, profile and id checks run without privilege in the
  macOS job; the drop itself runs as root in the privileged macOS job, with accounts named
  `_taskto-ci-*` that the tests remove and that `.github/scripts/macos-ci-leftovers.sh` checks for, and removes in an
  `if: always()` step (an unreadable listing fails it, every deletion is tried, and a leftover user, group or
  directory fails the job).

### Install and uninstall (Linux, systemd)

`sudo taskto node install [--user <login>]` needs root, a terminal on standard input and
output, a systemd computer, Linux 5.11 or later (the gate's mount namespace) and a Yama
`ptrace_scope` of 1 or more (the kernel's refusal of a same-user process that attaches to a
process it did not start, which is what closes the interval before the node makes itself
non-dumpable); it refuses before changing anything otherwise. The password is `sudo`'s: the
command checks that it runs as root on a terminal and nothing more. The person is the `--user`
login, or `SUDO_USER`, never root or `taskto-node`, and must be in `/etc/passwd`. One lock
(`/run/taskto-node-install.lock`) lets one install or uninstall run at a time. The steps, in
order, each safe to repeat:

1. stop and disable the service if its unit exists, so that nothing runs while the program, the
   unit and the records are replaced, and an install that stops at a later step leaves the
   service disabled; then refuse to go on while a supervisor started by hand still answers on
   the control socket;
2. the `taskto-node` account, which this install makes and nobody else: before anything is
   changed (before the service is stopped), the install refuses when an account or a group named
   `taskto-node` already exists, whatever its shell or home, and when gate state from an earlier
   installation is on the computer; it never uses or changes an account or a group that was
   there before. It checks again right before it makes the account, so an account or a group
   that appears while the service stops is refused too. Then it makes the account (no home,
   `/bin/false`, a group of its own). Because an existing account is never reused, an install
   that stopped after the account was made, or a second install after a first, is refused
   until the account and its group are removed. After a partial install, run
   `sudo taskto node uninstall`, then the two commands it prints (see uninstall below), then
   `sudo taskto node install` again; a re-run alone is refused once the account exists;
3. the recorded accounts, with the witness of the person's home, and the gate's state directory
   (`internal-node-setup`'s work, which keeps a credential that is already there; it stops
   when the home's filesystem reports no birth time);
4. the root-owned copy of the running program (the executable file the install itself runs, not
   whatever now has its name) at `/usr/local/libexec/taskto/taskto`, written
   from the open file as a temporary file that is synced and renamed (every directory above it
   must be root's and not writable by others, or the install stops; a restrictive umask changes
   no mode, and a directory is made with its mode at once, so an interrupted install leaves no
   closed directory; every directory above is synced again on each run, so a retry after a
   failed sync makes the entry durable);
5. the unit `/etc/systemd/system/taskto-node.service`, written the same way;
6. `daemon-reload`, `enable` and `restart`, last, so that an install that stopped at a step
   leaves no running or enabled supervisor; a failure of one of these three disables and stops
   the service again. A step that stopped before the account was made (the checks, the
   service stop) can be run again once the cause it reported is dealt with: gate state from an
   earlier installation needs `sudo taskto node uninstall` first, and an account or a group
   that is already there needs the removal in step 2. A step that stopped after the account
   was made needs the cleanup in step 2 first.

The unit confines nothing: no `ProtectHome`, `ProtectSystem`, private mounts or inaccessible
paths, because one setting on the supervisor's unit would also hide the person's home from the
node; the gate alone is confined, by its own bootstrap. Its working directory is `/`.

`sudo taskto node uninstall` takes the same lock and stops and disables the service first, then
refuses to go on if a supervisor still answers on the control socket (one started by hand, for
example), then removes the unit, the gate's state directory (which holds the credential), the
recorded accounts, the copy and the control socket. Each removal syncs the directory it
changed, also when the entry was already gone, so a retry after a failed sync syncs again. It
follows no link, not even in a directory above the one it removes, tolerates what is already
gone (also a state directory whose parent was never made), and can be run again after a
failure. A state directory that is still there after its removal is an error, never a success.

It never removes the `taskto-node` account or its group, whoever made them: nothing in it can
tell an account this install made from one an administrator made. When it is done it prints
the two commands to run, each on a line of its own that a shell accepts as it is, and says the
second is only needed if the group is still there after the first (`userdel` leaves the group
when the computer's `/etc/login.defs` sets `USERGROUPS_ENAB no`, even for a group the install
asked for). If writing that text fails, the error says the removals finished and names the two
commands:

```
sudo userdel taskto-node
sudo groupdel taskto-node
```

Until they are run, a new install is refused. Uninstall does not remove the computer from the
server: do that in Settings.

`taskto node supervise` is the service's command and is not for people. A control socket that
stops serving ends the supervisor with an error, so the service manager starts it again.

**Account continuity.** The install records the person's login and a witness of their home
directory (its inode and birth time, from `statx`, and on Btrfs the subvolume, read from the
filesystem id that `fstatfs` reports, which holds the subvolume's number and keeps its value across a
remount, so a snapshot of the home in another subvolume, which keeps the inode and birth time, is not the same
home; the device number is not recorded, because some filesystems give a different one after a remount) in `/etc/taskto/node/accounts.json`,
beside `supervisor.json`, and refuses a computer whose filesystem does not report a birth time. Before
**every** start of the gate and the node, not only the supervisor's first, the supervisor reads the
trusted `/etc/passwd` again and starts neither unless the person's login still has the recorded user
and group numbers and home, the home is the same directory (the witness, read on the descriptor of
the symlink-free path that is checked for ownership) and the gate's login `taskto-node` still has the
recorded numbers. The gate's bootstrap, which runs as root and opens the home again to hide it,
reads the witness file and `/etc/passwd` again and compares both with the launch numbers and with
the descriptor it is about to mount over, and ends before the mount, the change of user and the exec when
the login or the numbers changed or the directory is another one. A refusal says to run `sudo taskto node uninstall`, then install and pair again, which
also removes the credential. What this proves and what it does not: an account that was deleted and made
again with a new home, or at other numbers, is refused. An account made again with the same login,
numbers and home directory kept is **not** told from the original (Linux has no per-account
generation to read), and neither is a changed shell. The credential's file stays owned by the old
numeric gate user: before reassigning that number, stop the service and run `sudo taskto node
uninstall`, and remove the computer in Settings if the number was reassigned with the state in place.
An installation made before this check has no `accounts.json` and is refused until it is reinstalled.

### Answers for a program

The desktop app asks the node with these commands, the same on Linux, macOS and Windows. Each prints one
line of JSON in place of its text, which is unchanged without the flag. The shapes are in
`internal/nodereport`, which writes and reads them: a reader refuses a missing, unknown, repeated or `null`
field, and a word outside its list. No answer holds a credential or a pairing code, and only `pair-account`'s
holds the address of an account. The app asks `pair-account` before the person accepts a link
([what it shows](desktop-app.md#whose-code-it-is)).

| Command | Answer |
|---|---|
| `taskto node pair --server <url> --json` | `{"phrase":"…"}`; the pairing code comes on standard input only, and `--code` is refused beside `--json` |
| `taskto node pair-account --server <url> --json` | `{"state":"valid","account":"ana@example.com"}`: whose pairing code it is. The code comes on standard input only (there is no `--code`), and is not used up. `state` is `valid`, `refused` (the server refuses the code) or `unsupported` (the server can't say: an older one, or one that offers no pairing), and `account` is empty for the last two. No connection, too many questions or an answer outside the shape is an error. It reads and writes nothing on the computer |
| `taskto node doctor --json` as the person | `{"ok":true,"checks":[{"code":"…","result":"ok","what":"…","note":"…","fix":"…"}],"status":{"state":"current","tunnel":"connected","written":"…"}}`; `fix` is empty unless the check failed, the codes differ by system, and a failed check also ends the command with an error |
| `taskto node folder list --json` | `{"folders":[{"id":"…","mode":"read-only","label":"…","path":"…"}]}`, `mode` being `read-only` or `read-write` |
| `taskto node terminal status --json` | `{"on":true,"shell":"pwsh"}`; `shell` is empty except on Windows |
| `taskto node model show --json` | `{"on":true,"program":"lmstudio","address":"127.0.0.1:1234","key":true}`; `program` is `ollama`, `lmstudio` or `other`, `key` says only whether one is set, and all are empty or `false` when off. For `other`, `"context":65536`, `"tools":true` and `"images":true` follow, each only when the person stated it |
| `taskto node model check --json` | `{"state":"answers","models":3}`; `state` is `answers`, `off`, `unreachable`, `key`, `slow` or `failed`, and `models` is `0` in every state but `answers` |
| `taskto node settings show --json` | `{"settings":[{"key":"updates","value":""}]}`, the keys this system's node reads; an empty value is one nobody set |
| `taskto node clis --json` | `{"clis":[{"cli":"claude","installed":true,"state":"signed_in"}]}`, `state` being `signed_in`, `signed_out` or `unknown` |
| `taskto node sudo-rules --json` (Linux and macOS) | `{"state":"new","list":"…","rules":["(root) NOPASSWD: /usr/bin/example"],"defaults":["…"],"docker":false,"reasons":[]}`; `state` is `none`, `new`, `changed`, `accepted`, `refused` or `unchecked`, `list` is the mark that `sudo-rules accept --list` takes, and `reasons` says why the last two can't be accepted |
| `taskto node running --json` | `{"running":[{"kind":"job"}]}`: the turns, sign-ins, terminals, browsers and background jobs of this account's node that are still there, also with no node and no service. The desktop app asks it before it installs an update at a start. It reads only, and work it can't read is an error |
| `taskto node service status --json` | `{"state":"user","active":true,"running":[{"kind":"turn","name":"claude"}]}`; `state` is `none`, `user` or `protected`, and the other two are `false` and empty except for `user` |

`taskto node clis` asks each installed CLI for its own sign-in status, as the node does, or for Grok Build looks
for its credential file, for every account the computer has a folder for. One signed-in account is `signed_in`.
An answer that can't be read in 20 seconds, and a CLI that isn't installed, are `unknown`. It starts no worker,
so it stops no turn, and changes nothing the node keeps.

### `taskto node doctor [--server <url>] [--json]`

A read-only check of this computer, for the person to run when a paired computer does not
behave. It changes nothing, takes no secret's content and prints one fixed line per check:
`ok`, `failed`, `needs-root` or `not-checked`, then the check's name and what it means, and for
a failed check the one next step (for a unit with a drop-in, removing the drop-in directory first; the install, which on a computer installed before is an
uninstall, the two commands it prints and an install, and then pairing again; `sudo systemctl
enable --now taskto-node`; pairing; or a look in the service's log). A line never holds a path of the person's, an account number, the server's address or
anything read from a file; a check that fails says the same words whatever the cause. It exits
with an error when any check failed.

It runs as anyone. The checks that need no privilege are: systemd runs (its runtime directory is
there and the computer's first process is `systemd`, so a container that only sees the host's
directory fails); the kernel is Linux 5.11
or later; the protected handoff policy (Yama `ptrace_scope` of 1 or more) is on; the installed
program is a regular file of root's that nobody else can write, under directories that are root's
and nobody else can write, and has the running program's bytes; the service file is exactly the
one this version writes and has no drop-in directory (`taskto-node.service.d`) in any of
systemd's unit directories, the attached ones included (so a unit that confines the node's home, or starts something else,
is reported; a drop-in that sits under another name, or a unit of the same name earlier on
systemd's path, is not looked for); the `taskto-node` account exists, is not root and is not the account running doctor;
and the service is enabled and running. Run with `sudo`, it also checks what only root can look
at: the recorded accounts are valid and match the accounts now (the gate's numbers, and the
person's numbers and home; an account replaced by another with the same numbers and name is not
told apart); the gate's state directory is the gate account's and
private; the gate holds a credential, in that directory (a computer that is not paired yet
fails here, so the exit status is not zero until it is); and the supervisor answers on its
control socket: doctor connects, sends nothing and says `ok` only when the supervisor accepted
the connection and closed it, which a stalled supervisor does not do. Without
`sudo` those four lines say `needs-root` and are never `ok`. The state directory and the
credential are checked by their owner, mode, link count and size alone: doctor never opens the
credential, so a damaged one is the gate's to refuse, and no part of it is read.

With `--server <url>` doctor asks the address you give for `GET /healthz`, through the same egress
rules and clients the gate uses (HTTPS to a public address, or HTTP to this computer; no
redirect is followed, nothing is sent but the request, no credential), and without it that line
says `not-checked`. The `tunnel` line is `not-checked` always, in the text; the gate's state is
the status file's, below, which `--json` carries, and the gate's last message is in the service's
log (`journalctl -u taskto-node`).

**The status file.** The gate publishes `status.json` in its state directory
(`/var/lib/taskto/node-gate`), the gate account's, mode `0600`, one link. It is one object with
three keys and nothing else: `server` (the configured server address, empty while the computer
is not paired), `tunnel` (one code of a closed list) and `written` (a UTC time, RFC 3339). It holds
no credential, token, path or account number, and no host beyond the configured address
(`TestAConnectedGatePublishesTheServerAndTheStatusFileNeverHoldsTheCredential`). The codes are
`unpaired`, `record_unusable`, `connecting`, `connected`, `retrying`, `revoked`,
`account_disabled`, `no_workspaces` and `protocol`. After `no_workspaces` the gate writes no `connecting` while it tries again,
and a plain `404`, as when a waiting computer's row expired, keeps the code. The gate writes it on every change of state
(never twice in a row for the same state) and again every five minutes while it runs, so a
file older than 15 minutes means a gate that is not running or one whose writes of the file fail
(the gate's log says which). A write is a new exclusive `0600`
file, `fsync`, a rename over the old one and a sync of the directory, as `node.json` is written; a
write that fails is told once in the log, with no path and no error text, and never stops the
tunnel. The reader (`readGateStatusAt`) walks the same owner, mode and link checks as the
credential's (the root-owned ancestors, the gate account's private directory, a regular file
of the gate account with mode `0600` and one link, opened without following a link and
checked again on the descriptor), reads at most 1024 bytes and refuses anything but one object
of exactly those keys, each once, a code of the list, a time that is exactly UTC RFC 3339 and
not more than five minutes ahead, and a server address that `pair` would accept. It reports
four states and never merges them: `current`, `stale` (written more than 15 minutes ago),
`missing` (no file) and `invalid` (anything else refused).

**`--json` of a protected install** on Linux and macOS. `taskto node doctor --json` runs the same checks and prints one line of JSON with
the same exit status: an error when any check failed, and the text output without the flag is
unchanged. The shape is closed:

```json
{"ok":false,"checks":[{"code":"systemd","result":"ok"}, ...],"status":{"state":"current","server":"https://taskto.example","tunnel":"connected","written":"2026-01-02T03:04:05Z"}}
```

`ok` is false when any check is `failed`. `checks` has one entry for each line of the text
output, in its order, with the line's name as `code` (`systemd`, `kernel`, `handoff`, `program`,
`unit`, `account`, `service`, `records`, `state`, `credential`, `supervisor`, `server`, `tunnel`)
and `result` one of `ok`, `failed`, `needs-root` or `not-checked`; no other text, so no path,
number or address. `status` is read only when run as root and the recorded accounts are usable,
since the state directory is the gate account's: its `state` is `current`, `stale`, `missing`,
`invalid`, `needs-root` or `not-checked`, and only `current` and `stale` carry `server`, `tunnel`
and `written`, the `server` key present even when it is empty, as an unpaired gate writes it
(`TestDoctorJSONHasAStableClosedShape`, `TestDoctorJSONKeepsTheEmptyServerOfAnUnpairedGate`,
`TestDoctorJSONSaysEachStateOfTheStatus`).

**Not done yet:** a test that drives the installed supervisor's real gate and node together (the gate
cannot see a canary in the person's home while the node's CLI reads it; the node held before
readiness while another process of its user tries to attach); one image for a whole lifecycle;
a way to upgrade in place (today an upgrade is an uninstall, the two commands above and an
install, which pairs the computer again).

**Accepted limit (the owner's decision):** the credential's removal after a failed directory
sync, followed by a crash before the removal reached the disk. Two faults have to meet: the
directory sync fails, and the computer stops before the removal is written. In that case the
credential can come back, the gate then answers "already paired" and `uninstall` clears it, and
if it does not come back a second pairing asks the server for a second pending computer that
expires in ten minutes.

A credential whose directory sync failed is removed with a checked unlink that is synced in
turn; when either step fails the gate answers that pairing failed, and a credential that could
not be removed is found by the next request, which answers "already paired" instead of
starting over.

## Must hold before the gate ships

Two Linux details were requirements on the card that shipped the gate (slice 2), which was not to
merge until it met both and carried the tests named. The gate is on `main` (`taskto node doctor`
checks the Yama policy of the first), and the text below is what each had to meet.

1. **Protected handoff.** Between the supervisor's drop to the person's uid and the node's own
   `prctl(PR_SET_DUMPABLE, 0)`, a process of the same uid can attach, change the node and detach, so
   that `TracerPid` reads 0 again and the gate takes a node it should not. The slice must close that
   interval with something the kernel enforces, for example requiring Yama `ptrace_scope` of 1 or
   more (and `taskto node doctor` and the install refusing a computer where it is lower), or making
   the node non-dumpable before it can be attached. Reading `TracerPid` is not enough on its own.
   **Test:** one drives attach, modify and detach against a starting node before it reports ready,
   and shows that the gate refuses that node (or that the attach itself is refused) and the supervisor
   replaces it.
2. **Confinement per child.** `ProtectHome=yes` on the supervisor's one unit would apply to every
   child it starts and hide the person's home, CLI configuration and projects from the node. The
   slice must confine the gate alone, with a separate unit for the gate or a mount namespace of the
   gate's own, and keep the node's access to the person's files. **Tests:** as the gate's account,
   the person's home is not visible; as the node, it is, and a CLI it starts reads a file there.

## Decided by the owner

- **A root supervisor, narrowly scoped (2026-11-29).** A small root service on the person's computer
  starts the gate and the node, and is accepted under "agents never run as root" on these terms: it
  holds no secret, only starts the gate and the node, each under its own account, and never runs an
  agent, a CLI, Chrome or a model's command as root. A process that drops to another user needs
  root (or `CAP_SETUID`, which is as strong), and macOS has no lesser form, and the gate's
  attachment can't be forged by the person's uid without one. It is the same kind of
  privilege-dropping launcher as the container worker on `main`, which is root only to make users
  and start the helper under their uid; the difference is that this one is full root on the person's
  host, not root inside a container, so its scope is the whole of this decision and a change that
  widens it needs the owner again.
- **A node never reads a space kept off devices (2026-12-12).** A space whose admins turned off
  offline downloads is refused to a node turn, on every call
  ([Tools back to the server](#tools-back-to-the-server)); any other space the person reads is
  readable from their computer, and no limit on how long the node keeps the text is placed on it.
- **The admins' switch defaults to `allowed` (2026-12-04).** A workspace's `nodes` setting is
  `allowed` unless an admin turns it `off`. The operator's `-paired-computers` flag is already the
  opt-in for the server, and nothing is paired until a person chooses to.

## Open questions for the owner

Defaults the note takes where it has to, and which the owner can change. The ones marked **data**
change who can see or hold data. The owner answered the three of them on 2026-12-12; each is marked
**Answered** below with the decision. Question 10, Windows, was answered on 2026-12-15 in the
Windows note. The rest are still open.

1. **Data: spaces that keep data off devices.** A space's admins can turn off offline downloads
   because its data shouldn't be kept on devices. A node turn reads a space through the tools, and
   the CLI keeps what it read in its session files on the person's disk. May a node turn read such a
   space? **Answered (2026-12-12): no.** A node turn is refused every space whose admins turned
   offline downloads off, on every call ([Tools back to the server](#tools-back-to-the-server);
   [Decided by the owner](#decided-by-the-owner)). The wider questions (should any space be readable
   from a node unless its admins opt in, and how long may a node keep the text) were not asked and
   keep today's behaviour.
2. **Data: the browser on the local network.** Pages on the person's LAN, loopback or intranet
   (through a VPN) enter a conversation, which the server stores and sends to a model provider, if
   the filter lets Chrome or the home connection reach them. **Answered (2026-12-12):** private
   addresses stay refused, and only the person at the computer can lift it, with a local flag
   (`taskto node run --allow-lan`), never the server. It stays a local-only decision.
3. **A node using the person's real browser profile.** The note says no by default: a dedicated
   profile. Should a node ever be allowed to drive their everyday profile (their logins, extensions),
   given the agent then acts as them everywhere they are signed in?
4. **Reusing the person's everyday CLI logins and config.** The note has a node sign in once more in
   its own config directory. Reusing the logged-in `~/.claude` would save a step and would clobber
   their own hooks and settings, and on macOS the login is in the Keychain. Worth it?
5. **Shared accounts on a node.** Not offered. Opening the key-swapping proxy to nodes (a public
   route; workspace money on a machine the workspace does not control) is possible. Wanted?
6. **Local confirmation of permission questions.** Against a hostile server or a stolen web session,
   the owner's "allow" travels through the server, so the server can forge it. The node could
   require the answer for chosen classes of command (anything outside the working folder, anything
   that writes) at the computer too. Worth the friction?
7. **Machines with a passwordless `sudo`, or without administrator rights.** The rule refuses a node
   on the first, as it refuses `local` workers on such a server, and many developers' laptops have
   one. The gate's install needs administrator rights, so a computer where the person has none is not
   supported either. Keep both? (The message says `sudo -k` or which rule to remove.) *Decided for user mode:*
   exact rules can be accepted at the computer ([restricted mode](desktop-app.md#restricted-mode)); the rest stays refused.
8. **`allow_all` on a node.** Refused unless the person runs the node with `--allow-unprompted`.
   Confirm that default, or is the per-conversation owner's choice enough?
9. **A person away from the computer.** No live view, so no hand-over from a phone. A later
    screencast through the tunnel could give one, with the live view's session checks. Wanted?
10. **Windows.** Designed in [paired-computers-windows.md](paired-computers-windows.md), whose
    own questions the owner answered on 2026-12-15 ([Decided by the
    owner](paired-computers-windows.md#decided-by-the-owner)): the worker's process groups,
    Unix sockets and `no_new_privs` do not carry over, and the gate's account and service have their own design. Linux under WSL
    counts as Linux where it has a service manager.
11. **The credential's age.** It lives with the gate. Should it expire (say after 90 days unseen) or
    be rotated through the tunnel?
12. **The ports of the home connection.** 80 and 443 by default. Wider, or per node?
13. **Data: a record of what the home connection carried.** The node sees the hostnames and ports of
    every connection it relays, and the plaintext of port 80, for the person's own browsing by their
    agent. Should the node keep any record of it, which fields (time, host and port, bytes; never
    paths, bodies or headers), who may read it (only the person, on the computer, or also in
    Settings through the server, which would put that browsing metadata on the server), and for how
    long? **Answered (2026-12-12): no durable record.** The node keeps only the in-memory counters of
    streams and bytes, in total and per port, which hold no host.

## The gate's building blocks

The paragraphs below describe the Linux pieces that `taskto node install`, `supervise`, `gate`, `pair`
and `run` are built from. The supervisor, the installer and the gate runtime are connected in
`cmd/taskto/gate_runtime_linux.go` and `internal/nodes`; what is still missing is listed under
[Not done yet](#taskto-node-doctor---server-url---json).

The Linux gate filesystem prerequisite is a child-side exec helper. It creates a private
mount namespace, masks the supplied home directory with an empty tmpfs, and only then executes
its target. It must run in a disposable, privileged gate child before dropping privileges; on any
error that child must terminate. It must never run in the supervisor or node process. The
supervisor selects and verify all home paths that need masking, close inherited descriptors,
perform the remaining isolation and privilege checks, and prove the gate account cannot read the
person's files before enabling the gate; this helper alone does not establish those guarantees.

An additional Linux bootstrap core validates distinct non-root gate and node identities,
a node-owned home directory through root-owned, non-writable ancestors without symlinks, and the
inherited stream socket, marks descriptors above the
socket close-on-exec, creates the private mount and masks the home, and then clears groups, drops
all user and group IDs, sets `no_new_privs`, and verifies IDs and capabilities before the fixed gate
exec. It pins the selected home in the new mount namespace and masks that directory through its
descriptor, refusing a changed path. It requires Linux 5.11 or later and runs only in a disposable
privileged child, which must exit on error. The trusted supervisor selects the correct home,
arranges the fixed bootstrap entry point and verifies the isolation boundary before it starts the
gate.

The Linux supervisor's reserved static launch metadata is `/etc/taskto/node/supervisor.json`.
It contains only `gate_uid`, `gate_gid`, `node_uid`, `node_gid` (unsigned numeric IDs)
and `node_home` (an absolute, clean path). Its reader requires the file and every ancestor
to be root-owned and not writable by group or others, and refuses symbolic links. The
supervisor checks the metadata against its selected identities and home before launch.
It gives the fixed bootstrap command only the connected socket and a clean environment
with a fingerprint of those values. The bootstrap requires real and effective root,
reads the metadata again, and refuses a fingerprint mismatch or an invalid socket on
descriptor 3 before setup. Installation must create the metadata from trusted local
identity choices. Verification of the complete isolation boundary remains necessary
before activation.

The Linux metadata provisioner creates the metadata once and refuses to replace an
existing different or invalid file. It uses the selected local account identities
and the recorded node home.

The Linux installer account resolver is an internal helper for a trusted root
installer that has explicitly chosen a local login name. It reads only `/etc/passwd`
through root-owned, non-writable paths without symlinks, selects the fixed
`taskto-node` gate account, and passes their identities and the login's recorded home
to the existing metadata provisioner. It does not consult environment variables or
NSS, create accounts, install services, or enable pairing. The installer must ensure
that trusted administrators manage these local account records. Public installation
is `taskto node install`; the end-to-end test of the whole boundary is under Not done yet.

The internal Linux entry `taskto internal-node-installer <local-login>` connects that
resolver to the fixed metadata destination. It requires exactly one login, root, and
pre-existing local accounts. On a fresh host, the operating-system installer setup
step calls `nodes.PrepareInstallerMetadataDirectories` to create `/etc/taskto` and
`/etc/taskto/node` before invoking the command. The helper refuses untrusted existing
paths and syncs each containing directory before proceeding. A retry syncs the
same entries again after partial setup.
Both directories must be root-owned and unwritable by group or others. If either
directory is absent, the command exits before writing metadata and can be retried
after setup. Account creation, service installation, and enabling pairing belong to
later installation steps.

The separate root-only `taskto internal-node-setup <local-login>` entry validates the
existing local accounts and home, prepares the metadata parents, provisions metadata,
and prepares the gate state directory. It can be retried after a partial setup; existing
conflicting metadata or state is refused. It creates no accounts or services and does not
enable pairing.

On Linux the reserved gate state directory is `/var/lib/taskto/node-gate`, with the
credential at `/var/lib/taskto/node-gate/credential`. The root-owned ancestors must
not be writable by group or others; the directory is owned by the dedicated gate UID
and GID with mode 0700, and the regular credential file by the same UID and GID with
mode 0600 and one link. No component may be a symbolic link. The internal state opener
checks the real and effective gate identity and absence of supplementary groups before
opening these descriptors. The node has this fixed path for its own inaccessibility
check; it must never open or hold the credential. The root-only internal `nodes.ProvisionInstallerGateState` operation reads the fixed
trusted supervisor metadata after it has been provisioned, creates trusted ancestors
as needed, and prepares the directory for that metadata’s gate identity. It preserves
a matching directory and its contents, refuses conflicting state, and can finish an
empty root-owned private directory left by an interrupted setup. It serializes
provisioning on the trusted parent directory, clears inherited setgid before handing
off ownership, and syncs directory entries along the path. The operating-system
installer must call it after metadata provisioning; it does not create accounts or
credentials. Pairing, the gate and node runtimes are connected to these pieces by the commands above.
