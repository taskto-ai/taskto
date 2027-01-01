# Paired computers in user mode: a node that runs as the person

> **Status: design, with a slice plan and the [owner's decisions](#decided-by-the-owner) of
> 2026-12-16. Slices 1, 2 and 4 are built: `taskto node serve`, `pair`, `install`, `uninstall` and
> `doctor` run as the person on Linux and macOS, and `serve`, `pair`, `install`, `uninstall` and
> `doctor` run as the person on Windows too; slice 6 adds `update` and `settings` on all three.** This is the first install
> of a paired computer on macOS, Linux and Windows. It needs no administrator rights. The
> hardened install of [paired-computers.md](paired-computers.md) (a root supervisor, a gate under
> a second account, the protected handoff) becomes the optional **protected** install. It is
> finished later and is not dropped. On Linux it is what `main` has today, and it keeps working.

[paired-computers.md](paired-computers.md) is the design of a paired computer, and this note
builds on it. Read that one first. This note says what changes when there is only one OS user,
the person, and what that costs. If a rule of the main note is not mentioned here, it holds as
it is. The Windows and macOS notes ([paired-computers-windows.md](paired-computers-windows.md),
and the macOS plan) stay the design of the protected install on those systems. This note uses
their findings where they apply to a single user: jobs, held programs, the parent watch, Chrome
on a pipe, and private files.

## Why, and what stays

The protected install needs a second OS account and a root or `LocalSystem` service on every
computer. On macOS and Windows that is most of the remaining work, and a person without
administrator rights can't install it at all. The owner decided on 2026-12-16 to ship first a
node that **runs as the person, under a per-user service**:

- macOS: a LaunchAgent in `~/Library/LaunchAgents`;
- Linux: a `systemd --user` unit with linger, and a manual run where there is no systemd;
- Windows: a per-user startup entry, with no administrator rights.

**Everything on the server's side stays**, unchanged and enforced the same way for both installs:

- the server enforces the owner's approval of taskto's tools that change something
  (`node_tool_approvals`, [Approval](paired-computers.md#approval-of-tasktos-tools-enforced-by-the-server));
- a turn runs only the three CLIs (Claude Code, Codex, Grok Build), and the server never sends it a
  command line, a path or an argument. The one command the server sends is a [background
  job](#background-jobs-on-the-node)'s;
- the CLIs' permission prompts stay on, and `allow_all` is refused unless the person allowed it
  on that computer;
- the working folder stays confined (`os.Root`, the names check, the read-only policy of
  `internal/cliworker/policy.go`);
- the browser is driven over Chrome's DevTools pipe, behind the loopback `Filter` and `Guard`,
  which refuse private addresses. There is no debugging port;
- the tunnel's protocol stays as it is: `POST /node/connect`, a ticket, `GET /node/tunnel`,
  HTTP/2 with the server as the client, the pin frame, one tunnel per node and no eviction of a
  healthy one, and revocation. Revocation has two timings: the server refuses the credential
  at once, but the computer stops its work only when it hears it. A computer that is online
  hears it within about a second (the tunnel ends, the next dial is answered `node_revoked`, and
  the `stop` frame ends every turn and sign-in). A computer that is **offline** when it is removed
  can't hear it: a CLI turn already running there goes on until the tunnel grace ends it (10
  minutes by default, at most 30), or until the computer is back online and hears the refusal,
  whichever comes first. The consent text and Settings say both. This is the same in the
  protected install;
- replies from a node are untrusted ([Replies from a node are untrusted](paired-computers.md#replies-from-a-node-are-untrusted)).

**What changes:** the credential is a file of the person's own account. The section
[What is weaker](#what-is-weaker-than-the-protected-install) says what that costs, plainly.

## The design in short

- **One process, `taskto node serve`, as the person.** It contains the gate's half and the
  node's half of today's code, joined by an **in-process link**: the two ends of a `net.Pipe`
  instead of a socketpair between two accounts. The link keeps its framing, pin, requests,
  `stop` frame and limits ([The link between the gate and the
  node](paired-computers.md#the-link-between-the-gate-and-the-node)), so the tunnel and relay
  code is the code `main` runs today, with its tests.
- **The credential is a file** of mode 0600 (on Windows, a private access list) in the person's
  node state directory. It is written by the gate's own record writer, the same temporary file,
  sync, no-replace rename and directory sync. It is used only for the node's own routes under
  `/node/`. It is never in a CLI's environment, command line or working folder.
- **A per-user service keeps it running**, installed and removed by `taskto node install` and
  `taskto node uninstall` run as the person, with no `sudo`. When it is run as root, the same
  `install` is the protected install (Linux today), so there is one command name for both.
- **Pairing is `taskto node pair`**, run as the person. It redeems the code directly, with no
  supervisor's control socket, and keeps the credential through the same `redeemAndKeep`.
- **The server records which install a computer has** (`user` or `protected`) at pairing and
  shows it in Settings. The consent text for a user-mode computer says plainly that the key is a
  file the person's programs can read, and that removing the computer revokes it at once.
- **Parity features** come after the end-to-end node: waking a waiting conversation when the
  computer connects (opt-in per message), keeping the machine awake during a turn, resumable
  SHA-256-checked uploads into the working folder, a longer grace for a lost tunnel set on the
  computer, a signed self-update that never downgrades and never runs code the server supplies,
  and installers for the three systems (Linux and Windows on x64 and arm64, macOS on Apple
  silicon only).

## How the gate's job folds into the node

Today the gate (`taskto node gate`, another account) and the node (`taskto node run`, the
person) are two processes. The root supervisor joins them with a socketpair whose every read is
checked with `SCM_CREDENTIALS`. The gate's job has three parts: holding the credential
(`gate_record*.go`, `gate_credential_write_unix.go`, `gate_state_unix.go`), dialling the tunnel
(`gate_tunnel.go`: `registerTunnel`, `upgrade`, the backoff and refusal `loop`), and relaying
(`gate_link.go` copies tunnel bytes as frames, and `gate_relay.go` runs the two relay
operations against `/node/mcp`). The node's side is `node_session.go` (`NodeLink`, which serves
HTTP/2 on each tunnel), `node_link.go` (the worker API), `node_relay.go` (`PostMCP`,
`PollApproval`) and `node_browser_unix.go` (`NodeOptions.serve`).

None of that code depends on the two halves being two processes. It depends only on a
`net.Conn` between them:

- `gateTunnel.run(ctx, peer net.Conn)` takes the link as a `net.Conn`;
- `NodeOptions.serve(ctx, link net.Conn)` takes the other end, once the pin has been read with
  `readPinFrame(link, …)`;
- `loadGateRecord(uid, gid)` and `readGateRecord` check that the record is owned by the uid and
  gid they are given. In user mode those are the person's own, read with `os.Getuid`.

So **the smallest change is a new entry that does in one process what the supervisor does
across two**:

1. refuse root and a passwordless `sudo` or `doas`, as `checkNodePrivileges` does today, but for exact
   `sudo` rules [accepted at the computer](desktop-app.md#restricted-mode)
   (`internal/privcheck`). On Windows, refuse an elevated token and an account where UAC is off
   or elevates silently ([Windows](paired-computers-windows.md#accounts-and-dropping-privilege)). While
   it serves, the node [checks again before work](desktop-app.md#checks-before-work);
2. open the person's node state directory (`OpenNodeState`, unchanged) and refuse to start if a
   protected install exists on the computer ([One computer, one install](#one-computer-one-install));
3. take the **instance lock**, an exclusive, non-blocking lock on `<state>/serve.lock`
   (`flock` on Unix, an exclusive `LockFileEx` through `winsec` on Windows), on a descriptor
   that isn't inherited, held for the whole life of the process. A second `serve` (one started
   from a terminal while the service runs, or one started directly on Windows beside the keeper)
   finds it held and exits with a fixed message **before** it sweeps, builds a worker or dials.
   Without it, the second process's start sweep (`NodeCLIConfig.Sweep`, `sweepNodeRecords`)
   would kill the first process's running turns, and the one-tunnel rule would not prevent that;
4. run the node's start sweep (`NodeOptions.Sweep`), which stops what an earlier run left;
5. make `a, b := net.Pipe()`;
6. start `gateTunnel{load: userRecordLoader(state), relay: productionGateRelay(load), …}.run(ctx, a)`
   in a goroutine. `load` reads the record through a **user-mode adapter** (below), and the status
   keeper writes `status.json` through the same adapter;
7. on `b`, read the pin and call `opts.serve(ctx, b)`, which is today's code;
8. end the process when either half ends. The service manager starts it again, as the
   supervisor does today.

There is no socketpair, no `SCM_CREDENTIALS`, no compatibility exchange (one binary, so one
version), no identity frame, no `PR_SET_DUMPABLE` handoff and no `TracerPid` check. These exist
to keep a same-uid process away from the credential, and in user mode the credential is already
the person's. The protected entry keeps all of them. User mode doesn't call them.

`net.Pipe` is synchronous, supports deadlines, and is what the link's tests already use
(`link_harness_test.go`). The link's limits (a 32 KiB frame, 20 seconds per frame, the 90-second
write limit, and the 2 MiB queue per tunnel) hold as they are. A test runs the in-process pair
against the server's real routes ([Slices](#slices), 1).

**The user-mode credential adapter.** The gate's own readers can't be reused by passing the
person's uid: `openGateCredential` refuses a process that has any supplementary group, which
every ordinary login account has, and `openGateStateAt` (also used for the status file) requires
root-owned ancestors, which a home directory isn't. So user mode gets its own small adapter over
the directory that `OpenNodeState` already holds open, with the checks that make sense for one
user: the directory is the person's and 0700, and the credential is opened with `O_NOFOLLOW` and
`O_NONBLOCK` and checked on its descriptor (a regular file, the person's, mode 0600, one link). It
writes through the same temporary file, sync, no-replace rename and directory sync. It reuses the
record's format and parser (`parseGateRecord`) and the pairing lock. The protected readers stay on
their current path, unchanged and still tested. A test runs the adapter as an account with
supplementary groups.

What this leaves out is the gate's **pairing pipes**: descriptors 5 and 6, `servePairRequests`
and the supervisor's control socket. In user mode `taskto node pair` is a separate short-lived
process of the same person. It takes the gate's pairing lock in the state directory and calls
`redeemAndKeep` with a credential store over that directory. The running `serve` picks up the
record on its next poll (`tunnelPollInterval`, 2 seconds), as the gate does today after a
pairing.

## Processes, files and paths

| | Linux | macOS | Windows |
|---|---|---|---|
| The program | `~/.local/share/taskto/node/bin/taskto` | `~/Library/Application Support/taskto/node/bin/taskto` | `%LOCALAPPDATA%\taskto\node\bin\taskto.exe` and `taskto-node.exe` (the keeper, below) |
| State (record, `status.json`, `node.json`, turns, logs) | `~/.local/state/taskto/node/` (0700) | `~/Library/Application Support/taskto/node/` (0700) | `%LOCALAPPDATA%\taskto\node\` (private list, `internal/winsec`) |
| The credential | `credential` in the state directory, 0600 | the same | the same, a private list naming only the person, `SYSTEM` and Administrators |
| The service | `~/.config/systemd/user/taskto-node.service` | `~/Library/LaunchAgents/ai.taskto.node.plist` | `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, value `taskto-node` |
| The browser profile | `<state>/browser/` (today's `DesktopPaths`) | the same | the same |
| Working folders | under the folder the person chose (`node.json` `cli.workdir`), as today | the same | the same |
| Logs | the journal (`journalctl --user -u taskto-node`) | `<state>/logs/node.log`, size-capped and rotated | `<state>\logs\node.log`, size-capped and rotated |

The state paths are the ones `nodeStateSteps` already defines for Linux and macOS
(`platform_linux.go`, `platform_darwin.go`), with the same ownership and privacy checks. The
credential gets one more check: it is a regular file of the person's, not a link, mode 0600 and
in a 0700 directory. When anything else is found, the record is **unknown**, as for the gate
today: nothing is dialled until `taskto node uninstall`.

**Processes while the node runs:**

| Process | User | Notes |
|---|---|---|
| `taskto node serve` | the person | holds the credential and the tunnel, serves the worker API, runs the relay, Chrome's manager and the home connection. It refuses root or elevation |
| `taskto cli-helper`, then a CLI | the person | started per turn as today: an environment built from nothing, `no_new_privs` on Linux, the held program, the parent watch on macOS (from the open CLI process-side work for macOS), and a job object on Windows |
| Chrome | the person | the dedicated profile, its own sandbox on, `--remote-debugging-pipe`, behind the filter |
| `caffeinate` or `systemd-inhibit` | the person | only while a turn runs ([Keeping awake](#keeping-the-computer-awake-during-a-turn)) |
| `taskto-node.exe` (Windows only) | the person | the keeper: starts `taskto.exe node serve` with no window and restarts it |

### One computer, one install

A computer has a user-mode node or a protected one, never both for the same person. `taskto
node install` as the person refuses when the protected install's metadata exists
(`/etc/taskto/node` on Linux, and its counterparts on macOS and Windows). `sudo taskto node
install` refuses when the person it would record has a user-mode service or a user-mode
credential, and so does `taskto node install --protected` on Windows. Moving from one to the other means uninstalling, installing and pairing again.
`taskto node serve` refuses to start when a protected install exists, so a person can't run
around their own supervisor by accident. Several people on one computer can each have their own
user-mode node, as they have their own accounts.

## Install and uninstall, with no administrator rights

`taskto node install` run as the person (not root, not elevated, with a terminal):

1. checks the platform (below) and that no protected install exists;
2. copies the running program into the program directory as a new file, synced and renamed into
   place, mode 0700. On Windows it also writes `taskto-node.exe`. The service runs this copy, so it
   doesn't depend on where the download was;
3. creates the state directory with the existing checks, and `node.json` if it isn't there;
4. writes the service file from a fixed template, enables it and starts it;
5. prints the next step: `taskto node pair --server <url>`.

Run again, it replaces the program copy and the service file, and restarts the service. It
never touches the credential. `taskto node uninstall` stops and removes the service, then
removes the credential, `status.json` and the program copy. The CLIs' sign-ins, the browser
profile and the working folders stay unless `--forget` is given (the main note's rule that
removal doesn't erase the person's files). Uninstall doesn't tell the server: the person
removes the computer in Settings, and a credential left behind is useless once that is done.
Both commands work step by step, and running one again finishes what an interrupted run left.

### Removing only the service

`taskto node service status` says what runs the node on this computer: `none`, `user` (the service
above) or `protected`. With `--json` it prints `{"state": "user", "active": true, "running": [...]}`.
`active` is whether the service manager says that the service runs, on Windows whether a keeper holds
`keeper.lock`. When that can't be told it is `false`, as it is for `none` and `protected`. `running` is
what the service runs now, as kinds, names and times only. It changes nothing and makes no directory. A `--no-service` install is `none`.

`taskto node service remove` is how a computer moves to the [desktop app](desktop-app.md#pairing). It
stops and removes the service and what belongs to it, and keeps the credential, `node.json`, the shared
folders, the [model address](paired-computers.md#a-model-on-the-computer) and its key, the CLIs' sign-ins, the browser profile and the working folders. It needs no terminal, since the
app runs it. In order:

1. It refuses root and a protected install, and a service file or Run value that isn't exactly the one
   the install writes. With no service it says so and ends well.
2. It refuses while work runs, names it ("2 agent turns, 1 terminal") and changes nothing. Work that is
   ending is waited for, for five seconds. There is no flag that cuts work off. The person waits or stops
   it in taskto, and `taskto node pause` keeps new work from starting. On Linux and macOS a
   background job doesn't count: it has its own supervisor, outlives the node, and the next node takes
   it up. A [model's reply](local-models.md#the-computers-side-as-built) isn't seen, and is cut off. On Windows a job counts, because its supervisor runs from the program copy.
3. It stops the service and waits up to 30 seconds for the node to leave `serve.lock`, which it then
   holds until it is done. On Windows it takes `keeper.lock` and `serve.lock` as uninstall does.
4. It removes a waiting update request and the program copy: the app carries its own. Only the names the
   install and its updates write are removed, and any other file there stays with its directory.
5. It removes the service file, or the Run value, **last**. So a run that was cut off still says `user`,
   with `active` `false` once the service is stopped, and running it again finishes it.

Work that starts between the check and the stop is ended with the node, as with any stop of the service.
Pausing first closes that gap. **Linger stays as it is** on Linux: other services of the person may need
it, and nothing records who turned it on. When it is on, the command says how to turn it off
(`loginctl disable-linger`). `taskto node install` brings the service back with the same pairing, once the
app's client is stopped.

### Linux: `systemd --user`

```ini
[Unit]
Description=taskto paired computer

[Service]
ExecStart=%h/.local/share/taskto/node/bin/taskto node serve
Restart=always
RestartSec=5
UMask=0077

[Install]
WantedBy=default.target
```

There is no `Environment=`, `EnvironmentFile=` or drop-in. Doctor compares the file with the
template, and reports a drop-in directory as a failure, as it does for the protected unit. The
install runs `systemctl --user daemon-reload` and `systemctl --user enable --now taskto-node`.
It then asks for **linger** with `loginctl enable-linger` (no user argument, the person's own),
so the node runs while the person is signed out and after a reboot. Most distributions' polkit
rules allow this for an active session without a password. Where they don't, the install says
so once, prints the one `sudo loginctl enable-linger <login>` command the person may choose to
run, and carries on. The node then runs only while the person is signed in, and doctor reports
`linger off`. `NoNewPrivileges=` is **not** set on the unit, because Chrome's setuid sandbox
helper needs it off on some distributions. The CLI helper sets `no_new_privs` on each CLI, as
today.

**The browser under a user service.** A user service has no `DISPLAY` or `WAYLAND_DISPLAY`.
The node already finds the person's own display and its cookie by itself
(`internal/nodes/display_linux.go`), which was written for a node that is a service, so it is
reused as it is. With linger and nobody signed in there is no display, and the browser answers
`browser_no_display` as it does today.

**Without systemd** (a container, WSL without systemd, a minimal distribution):
`taskto node install --no-service` copies the program and creates the state but writes no
service. The person runs `taskto node serve` in a terminal, or under their own supervisor. It
ends with the terminal. Doctor says `no service` and not `failed`.

### macOS: a LaunchAgent

`~/Library/LaunchAgents/ai.taskto.node.plist`, mode 0644 and owned by the person, from a fixed
template: `Label` `ai.taskto.node`, `ProgramArguments` the program copy plus `node` and `serve`,
`RunAtLoad` and `KeepAlive` true, `ThrottleInterval` 10, `ProcessType` `Interactive`, `Umask`
63, and `StandardOutPath` and `StandardErrorPath` set to `<state>/logs/node.log` (the install makes the
`logs` directory 0700 and the file 0600, and `serve` cuts the file to its last 256 KiB at start when it
is over 1 MiB). There are no `EnvironmentVariables`. The install loads it with `launchctl bootstrap
gui/<uid> <plist>` and restarts it with `launchctl kickstart -k gui/<uid>/ai.taskto.node`.
Uninstall uses `launchctl bootout gui/<uid>/ai.taskto.node`. The agent runs in the person's Aqua
session, so it has the person's Keychain, where the CLIs keep their sign-ins, and the window
server Chrome needs. It runs while the person is signed in. macOS 13 and later show a
"Background Items" notice, and the person can switch the agent off in System Settings. Doctor
reads `launchctl print-disabled gui/<uid>` and says `disabled by you` instead of `failed`.

**Signing.** The Go linker gives an arm64 binary an ad-hoc signature, which macOS requires to
run it, and only arm64 is built (Apple silicon, [decided](#decided-by-the-owner), 8). The protected
install's hardened-runtime requirement doesn't apply here. Because the signature changes with
every release, macOS asks again for each folder the person has protected (Documents, Desktop,
Downloads) after an update ([decided](#decided-by-the-owner), 8). A program downloaded by
`curl` carries no quarantine attribute, so Gatekeeper doesn't block the installer's copy. A
program downloaded in a browser does carry one, and the install command removes the attribute
from its own copy only, after it has checked the copy's SHA-256.

### Windows: a per-user startup entry

A program in the Run key starts at sign-in with no administrator rights. It is started once and
not restarted, and a console program opens a window. So the Windows node has two programs from
the same source:

- `taskto.exe`, the console program, as today;
- `taskto-node.exe`, the same code linked as a GUI program (`-H windowsgui`), which runs only as
  the **keeper**. It holds a per-user lock (an exclusive open of `<state>\keeper.lock`), starts
  `taskto.exe node serve` with `CREATE_NO_WINDOW`, and starts it again after it exits, with the
  protected supervisor's doubling wait (`supervise_loop_unix.go`'s schedule, from one second to
  thirty). The keeper puts the node in no job, because every CLI the node starts is in a job of its
  own that carries UI limits, and a job with UI limits cannot nest inside another. Instead the
  keeper tells the node its own process id and creation time, and the node ends, which ends its
  CLIs' jobs, when that process is gone. A permanent failure (the program missing or not a
  trusted `.exe` of the person's, the node refusing to run with exit code 78, a program that
  cannot be started five times in a row) stops the keeper with the reason in `logs\node.log`,
  and doctor then says the keeper is not running.

The Run value is `"%LOCALAPPDATA%\taskto\node\bin\taskto-keeper.exe" keep`, written with
`REG_EXPAND_SZ` quoting by the standard library, never built from a user string. The **launcher**
`taskto-keeper.exe` is a copy of the keeper that only `taskto node install` writes: no update and
no cleanup replaces, moves or deletes it, so the Run value never changes after the install. It
holds no lock; it finds the active pair (below), starts that pair's keeper and ends. The install
starts the launcher at once with `CREATE_BREAKAWAY_FROM_JOB` and no window. Uninstall takes
`keeper.lock` and `serve.lock` itself: if the keeper holds its lock, it writes a stop marker
(`keeper.stop`, in the private state directory, so it works across the person's sessions) that
holds the writer's process id and creation time, and the keeper honours it only while that process
is alive with that creation time: a marker left by an installer that was cut off is ignored by
every keeper and replaced by the next stop. The keeper checks it every 100 milliseconds, the
uninstall waits for both locks, and holds them while it removes the value, the credential and the
programs. A keeper or node that will not stop makes the
uninstall fail before anything is removed, and a keeper that starts meanwhile finds its lock
taken and leaves. `--forget` also removes every other file of the state directory, which holds
the work folders and the CLIs' sign-ins. The node runs while the person is signed
in, as the Windows note's question 2 already decided.

**What the Windows note already gives.** Private files with `internal/winsec`, which is on
`main`. Jobs, the CLI helper's process side, the held program and the environment come from the
Windows note's slice 3. The privilege checks come from its slice 4. Chrome on
`--remote-debugging-io-pipes` comes from its slice 10. **What user mode doesn't need from it:**
the `LocalSystem` service, the gate's account and its S4U logon, the named pipe with the
kernel's facts about its client, the process security descriptor and the volatile key. Those
belong to the protected install. Without the volatile key, a lost turn on a Windows user-mode
node is **never replayed**. It ends `revoked`, as on macOS ([the replay
rule](paired-computers-windows.md#process-trees-and-kill-on-parent-death)).

### Platforms

| | Floor | Architectures |
|---|---|---|
| Linux | any kernel Go supports (no Yama and no 5.11 floor: those were the protected handoff's) | x64, arm64 |
| macOS | 13 or later | arm64 (Apple silicon) only ([decided](#decided-by-the-owner), 8) |
| Windows | 10 22H2, 11 | x64, arm64 |

## Pairing

The flow and the server's side are as in [Pairing](paired-computers.md#pairing): a code made in
Settings with the password and second step, `POST /node/pair`, a pending node, the check phrase,
and confirmation in Settings with the workspaces chosen. What changes:

- `taskto node pair --server <url> [--name <name>]` is run **as the person**, without `sudo`. It
  reads the code from standard input, so the code isn't in the process list. It refuses root and
  elevation. It refuses when the state directory already holds a credential. It refuses a
  non-`https` server, with loopback allowed for development, as today.
- It calls today's `redeemAndKeep` with a credential store over the person's state directory,
  under the gate's pairing lock. The pair request gains one optional field, `"install": "user"`.
  The server stores it on the pending node (`nodes.install`, a new migration: `user` or
  `protected`, defaulting to `protected` for a request without the field, which is what every
  computer paired before this design is).
- **The confirmation screen differs for a user-mode computer.** Above the workspaces it shows
  the install kind and one more paragraph of consent, translated like every string: *"This
  computer keeps its key in a file of your account. A program you run on it, including a command
  an agent runs with your permission, could read the key and connect as this computer while it
  is offline. Remove the computer here and the key stops working at once. Settings shows when and
  from where the computer last connected. If the computer is offline when you remove it, an agent
  task already running there may go on for up to its grace period."* The protected install's text
  is unchanged.
- **A Windows computer adds the elevation warning** that the Windows note's owner decision 4
  requires: *"On Windows, if your account is an administrator, a command an agent runs may gain
  administrator rights without asking you."* The server shows it when the pairing request's `os`
  is `windows`, and doctor prints a matching warning line when the person is in Administrators.
  A test checks that the warning shows for Windows and only for Windows.
- Settings → Computers shows the install kind and the last use (the time and address of the last
  connection, which the server already records). The server's audit event `node_paired` gains a
  closed detail, `install`, with the value `user` or `protected`.

## The tunnel

The tunnel is unchanged: the same routes, the same headers, the same registration and upgrade,
the same backoff (doubling from one second to a minute, with jitter), the same refusals
(`node_protocol` and `node_revoked` stop the dialling, while `nodes_disabled` and
`node_no_workspaces` keep it), the same `status.json`, and the same one-tunnel rule. A new
connection never evicts a healthy tunnel: the server asks the old tunnel's `/health` and takes
the new one only if the old one doesn't answer within five seconds.

The process differs in one way: a `node_revoked` that is answered makes `serve` stop the node's
half with the `stop` frame. It stays up without dialling, as the gate does, so the service
manager doesn't restart it into the same refusal. `taskto node uninstall`, then `install` and
`pair`, is the way back.

## Turns

A CLI turn on a user-mode node is the turn of [The CLI turn on a node](paired-computers.md#the-cli-turn-on-a-node),
with no change on the server and none in `NodeCLIConfig`. The relay's per-turn local token, the
working folder, the permission prompts, the refusal of `allow_all` without the computer's own
switch, the bounded event log, the start sweep, and the stop with `TERM` then `KILL` all stay. The
CLIs' sign-ins are the node's own, in its own config directories, as the main note's open
question 4 decided.

Two things depend on the operating system, and both already have a design:

- **The CLI's process side.** On Linux it is on `main`. On macOS it is the open work on the CLI
  process side for macOS (the `kqueue` parent watch and the held program checked again before
  `execve`), which applies as it is: user mode doesn't change who starts the helper. On Windows it
  is the Windows note's slice 3 (a job with kill-on-close, the environment list, and the refusal
  of `.cmd` shims). **Before any Windows turn**, the read-only path policy
  (`internal/cliworker/policy.go`) must be made separator-aware: today it checks only a `../`
  prefix of `filepath.Rel`, and on Windows a sibling path gives `..\`, so a path outside the
  conversation's folder could be allowed without asking. The fix compares path components (and
  refuses another volume) on every OS, with a Windows test that an out-of-folder fixture is asked
  and not allowed, and a test of the state-directory deny where a CLI supports one.
- **The replay of a lost turn** stays `linux` only. macOS and Windows end a lost turn `revoked`.

**Defence in depth for the credential.** Where a CLI's configuration takes a deny rule (Claude
Code's `permissions.deny`, and the read-only policy the helper applies to every CLI), the node
adds its own state directory. A read of the credential through a CLI's file tools is then
refused, not asked. This is not a boundary, because a shell command can still read the file, and
the note doesn't claim it is one.

## The browser

The browser is unchanged: `browser.DesktopHost` with `Filtered: true`, the `Filter` loopback
proxy that refuses private addresses on the connected socket, the `Guard`, Chrome's four network
flags, a dedicated profile, `--remote-debugging-pipe` and never a port, no live view, and
`--allow-lan` only on the computer. What differs per operating system:

- **Linux:** display discovery, as above.
- **macOS:** no discovery. The node is in the Aqua session. An empty environment from
  `DiscoverDisplay` isn't enough, because `DesktopHost.displayEnv` refuses one and asks for
  `DISPLAY` or `WAYLAND_DISPLAY`. So the darwin `DesktopHost` gets its own session check: it can
  show when the process is in the person's Aqua session (`launchctl managername` is `Aqua`, read
  with a closed parser), and it then starts Chrome with no display variables. Chrome is found in
  `/Applications` (already in `chrome.go`) and in `~/Applications`. A test on a Mac starts a
  visible Chrome over its pipe and drives one page. A health answer alone wouldn't catch this
  failure.
- **Windows:** the Windows note's slice 10 (`--remote-debugging-io-pipes` with inherited handles,
  Chrome found in Program Files and in `%LOCALAPPDATA%`, the profile checked with `winsec`, and
  the job).

## Files

The working folder's `put`, `collect` and `remove` routes are unchanged. For large files there
is a resumable upload ([Slices](#slices), 7):

- `POST /files/{user}/{conversation}/uploads` takes a path, a size and a SHA-256, all checked by
  the names rules. It answers an upload id (128 random bits) and the offset already held, zero for
  a new upload.
- `PUT /files/{user}/{conversation}/uploads/{id}` with `Content-Range` appends at most 8 MiB at
  exactly the held offset. Any other offset is a `409` carrying the held offset.
- `POST …/uploads/{id}/finish` hashes the partial file, compares the hash with the declared one,
  and renames the file, without replacing anything, into the files folder through the
  conversation's `os.Root`. A mismatch deletes the partial file and is a `422`.
- Partial files live in `<work>/c<conversation>/.partial/`. That directory is not under the files
  folder, so a CLI never sees half a file. They are removed after 24 hours, with the folder, and by
  the start sweep. The node's setting `files.max_upload` caps one file (default 4 GiB).
- **Total staging is bounded too**, as `FilesPut` already bounds its bytes, files and time. A
  start reserves the declared size against a node-wide budget (`files.max_staging`, default
  8 GiB, and at most 8 open uploads). The reservation is held while the partial file exists and is
  released atomically at finish, at a refusal, at expiry and by the sweep, under one lock. A start
  that doesn't fit is a `507`, and the server waits and retries. Tests run concurrent starts and
  retries against the budget.

Built in slice 7 as above, with these details: the routes run in the node's own process through
an `os.Root` of the conversation's directory (the node is the person's user in this mode), the
finish links the file into place and refuses an existing one (`upload_exists`), so the server
removes a changed file before it sends the new one and, after a finish whose answer was lost,
removes it once and finishes again. The settings are `files.max_upload` and `files.max_staging`
in `node.json`. The Windows node answers `unavailable` until its slice. On the server, the
conversation's file preparation sends any file over 32 MiB this way. After a
dropped tunnel it asks for the offset and resumes. The bytes come from the server's own storage,
and the server checks the SHA-256 it sends against what it stored. The node checks it again at
`finish`. Downloads from the working folder (`collect`) keep the tar stream; only uploads are
resumable ([decided](#decided-by-the-owner), 12).

## Waking a waiting conversation when the computer connects

Today a turn on an offline computer fails with `cli_node_offline`. With this feature the failure
carries an offer: **Run when my computer connects**. It is shown on that one message, chosen per
message, and never on by default.

- Choosing it makes a row in `node_waits`, a new migration: the owner, the node, the conversation,
  the message's entry, the time it was made, and an expiry (24 hours by default, one hour to 72).
  This is done by `POST /api/me/nodes/{node}/waits`, with a session and CSRF guard, owner only.
  Another person's node or conversation is a `404`. A person has at most 20 open waits.
- When the server sees a computer's tunnel come up and answer its first `GET /health`, it queues
  one scheduler job of kind `node.wake` for that node. The job sends each open wait of that node,
  oldest first, as the **next message of the existing conversation**, not a new conversation
  (`conversations.Service.Start` makes app and routine conversations and can't target one that
  exists). It goes through a Go method that shares the path of `SendOwned`, the owner's own send,
  with the stable request id `node-wait:<id>`, so a repeated run sends nothing twice. **The guard
  is at the dispatch boundary**, in the transaction that records the message: the job's claim is
  still live (`schedule.Service.Claim`); the wait is still open and not expired; the owner still
  owns the conversation and its account is enabled; the conversation's CLI slot is still placed on
  that node; and the node still serves the workspace. If any check fails, the wait ends with a
  reason and nothing is sent. The wait is marked done in that same transaction, so a crash after
  the send and before the job records success is found by the request id, and nothing is sent
  again. Tests pause the dispatch and cancel the wait or move the slot meanwhile, and crash after
  the send.
- The owner gets a notification when the turn starts ("your computer connected, and the waiting
  message is running"). It is a reference, with no text of the message, like every notification.
  The turn's permission questions and tool approvals wait for the owner as always. Nothing is
  answered for them.
- A wait the owner cancels, one that expires, or the removal of the computer or the conversation
  ends the wait. Expiry runs on the general scheduler.

## Keeping the computer awake during a turn

While at least one turn runs, the node holds the computer awake, and it lets go when the last
turn ends or when the node ends:

- **macOS:** `/usr/bin/caffeinate -i -w <node pid>`, started as the node's child. It ends with
  the node, even after `SIGKILL`. It doesn't stop the sleep that comes when the lid is closed,
  and the note says so.
- **Linux:** `systemd-inhibit --what=idle:sleep --mode=block --who=taskto --why=<fixed text>
  sleep infinity` from `/usr/bin`, in its own process group with `Pdeathsig`. Where polkit refuses
  the inhibitor (a lingering service with no active session may be refused), the node logs it
  once and goes on, and doctor says `keep-awake unavailable`.
- **Windows:** `SetThreadExecutionState(ES_CONTINUOUS | ES_SYSTEM_REQUIRED)` on a locked OS
  thread of the node, and `ES_CONTINUOUS` alone to let go.

The node setting `keep_awake` (`on` or `off`, default `on`) turns it off. Nothing here comes
from the server.

## Background jobs on the node

A turn on a computer ends after 30 minutes or when its tunnel has been lost for the grace. A
build, a sync or an overnight script needs longer, so the node can run a **job**: one command the
owner approved, running apart from the turn. This part is what the computer does; the server
alone decides when a job starts or stops, and only for a command its owner approved.

- **One engine per node** (`internal/nodejobs`), over the folder
  `<state>/jobs/<id>/`, which holds `spec.json`, `claim`, `state.json`, `out.log`, `lock` and, when
  a stop is asked, `stop`. The id is `j` and 32 hexadecimal digits, made by the server, checked against
  that pattern before any path is built from it, so no name from outside reaches `filepath.Join`.
  A start with an id that exists is the same job when the user, conversation and command are the
  same (a repeated start after a lost answer), and a refusal otherwise.
- **A supervisor per job.** The node starts its own program as `taskto job-run <folder>` in a
  session of its own (`setsid` on Unix; `CREATE_NEW_PROCESS_GROUP`, trying
  `CREATE_BREAKAWAY_FROM_JOB` first, on Windows). The supervisor is not the node's child in any way
  that matters: it keeps running when the node restarts, crashes or is stopped. It takes an
  exclusive lock on `lock` for its whole life (`flock`, or a Windows file opened with no sharing),
  so the engine tells a live job from a dead one by trying that lock, never by a process id. A job
  whose lock is free and whose state still says `running` is `lost`; the supervisor writes its
  final state before it lets go of the lock, so a lost job is never a finished one by mistake.
- **A job starts once.** The first thing a supervisor does is take the job's lock, then create
  `claim` with `O_EXCL`; one that doesn't get the lock or win the claim exits without running
  anything, and one that finds a state already written exits too, and before it writes its own end
  it reads the state again under the lock and leaves an end that is already there, so a late
  supervisor can neither run the command again nor overwrite an end. When a
  launch has written no state within five seconds, the node tries to take `claim` itself. If it gets
  it, no supervisor can run the command any more, so the node kills the launch, waits for it to be
  gone, gives the claim back and reports the job as not started; only where a direct start may follow
  the scope does it then start the second, which then wins the claim. If a supervisor already has the
  claim, the job is that supervisor's and the node never kills it: it waits five seconds more for the
  state, reports the job as not started when the supervisor ends without one, and as running
  otherwise. If the launch cannot be stopped, or it claimed the job and ended with no state, no
  second one runs the command. The node
  records an unstarted job, or one whose supervisor is gone, as `lost` only while it holds the
  same lock (and, for an unstarted one, after taking the claim), and reads the state again under
  it, so a job that ended or began meanwhile is never overwritten and such a job never runs later.
- **On Linux under `systemd --user`**, a service restart ends every process of the service's
  control group. The supervisor is therefore started through
  `/usr/bin/systemd-run --user --scope --collect --unit=taskto-job-<id>` when that program and
  `XDG_RUNTIME_DIR` exist, which puts it in a scope of its own that a restart of the node does not
  touch. On Linux a job needs that scope: when the node can't make one (no `systemd --user`, no
  `systemd-run`, or the launch fails) the job is refused with `job_scope` and nothing runs; there
  is no fallback to a direct start, which a restart of the service would end. On macOS,
  `launchd` ends the process group of the service, and the supervisor has its own session; jobs
  there are stopped by group and by walking their descendants, and a program that detaches itself
  on purpose (a daemon that leaves the group and whose parent is gone) may outlive Stop, because
  without privilege one cannot tell another session's processes there. The tests check the
  arguments and the refusal; a real `systemd --user` is exercised by the user-service CI job.
- **Nothing outlives a job.** The command is started in a process group of its own, after the
  supervisor wrote that group's id and start time into `state.json` (the shell waits on a pipe
  until it has). Ending a job kills the group, every descendant found by walking parent ids
  (`/proc` on Linux, `ps` on macOS), repeated until none is left, and remembers each by its start
  time so a reused number is never killed, which also catches a descendant that called `setsid`
  while its parent was alive. On Linux in a scope the supervisor's control group is read from
  `/proc/self/cgroup` (only a leaf named `taskto-job-<id>.scope` is accepted, here and when read
  back) and everything in its `cgroup.procs` but the supervisor is killed, so a descendant that
  left its session and group still ends. When a supervisor dies (killed, or the machine
  restarted), the next look at the job kills what it left before it records `lost`: the control
  group on Linux, and on macOS the recorded group, whether or not its leader is still there: when
  the leader is gone, the members left in the group are the job's (a group id is not reused while
  it has members), and when a process with that number exists it must be the one that started at
  the recorded time. A macOS process that left its group, whose parent
  was already gone when the supervisor died, can survive: there is no control group there.
- **The command** runs as `/bin/sh -c <command>` (Windows: `cmd.exe /d /s /c "<command>"`) in the
  conversation's own working folder on the node, in its own process group (Windows: a job object
  created with the process, with `KILL_ON_JOB_CLOSE`). The supervisor refuses to run as root and,
  on Linux, sets `no_new_privs` before it starts the command, as the CLI helper does. Its
  environment is built from nothing: the
  node's `PATH` plus the folders it finds the CLIs in, `HOME`, `USER`, `LANG`, `TMPDIR` and
  `TASKTO_JOB`. No credential of the node, the server or the CLIs is in it, and no standard input.
- **Output** goes to `out.log` through the supervisor, bounded at 1 MiB: when the file would pass
  it, the oldest half is dropped (the file is rewritten atomically with the newest half) and
  `truncated` is set. A reader gets at most the last 8 KiB, cleaned to valid text, and the node
  cuts that tail again so that the whole JSON reply, with every `<` or control character
  escaped, stays within the 32 KiB the server accepts.
- **A deadline of its own**, at most 72 hours, given by the server as an absolute time. At the
  deadline the supervisor ends the tree and the state is `timed_out`. The turn's 30 minutes and
  the tunnel's grace play no part.
- **Stopping** writes the `stop` file; the supervisor sees it within 100 ms, sends `SIGTERM` to the
  whole process group (Windows: terminates the job), waits 3 seconds, sends `SIGKILL`, and
  records `stopped`. When the command ends by itself, the supervisor also kills what it left in
  its group, so a job never leaves strays.
- **The end** is one of `exited` (with the exit code), `stopped`, `timed_out` or `lost`.
- **Limits.** At most four jobs run on a computer; a fifth is refused with `job_limit`. Folders
  of ended jobs are removed after 48 hours (the server keeps its own row and the tail).
- **Kept awake.** The supervisor takes its own keep-awake hold (`caffeinate` or `systemd-inhibit`
  tied to its own process) when the job was started on a node whose `keep_awake` is on, and lets
  go when the command and what it left are gone, so a node that restarts or closes neither drops
  nor needs to find the hold again. `keep_awake: off` turns it off as for turns.
- **The node's routes** are `POST /jobs` (the server sends the id, the person, the conversation,
  the command and the deadline), `GET /jobs?user=`, `GET /jobs/{job}?user=&tail=` and
  `POST /jobs/{job}/stop?user=`, behind the same identity and pin as every other route. A job of
  another account, or an id that doesn't exist, is `job_missing`; a stop of an id the computer has
  never seen is `job_stopped` (it leaves a tombstone, and a start of that id that races the stop
  is stopped too: the stop and the start take the same lock, and the stop's answer comes from
  what they left). A computer with no engine
  answers `unavailable`. The server's client is strict like its others: unknown fields, an id that
  is not the one asked for, a state that doesn't fit its end, and too many jobs are refused. The
  server's record and its use are in [Background jobs on the server](#background-jobs-on-the-server).

## Background jobs on the server

The node's side is above; this is the server's, which keeps the record, decides, and continues
the conversation. The server never sends a command on its own: a job starts only from a
`start_job` call the owner allowed ([agent-tools.md](agent-tools.md#background-jobs-on-a-computer)).

- **The record.** A row in `node_jobs` (migration 0298): the person, the computer, the workspace,
  the conversation, the account and its generation, the id the computer knows it by (`token`), the
  command, the state (`starting`, `running`, `exited`, `stopped`, `timed_out`, `lost` or `failed`),
  the exit code, the deadline, whether a stop was asked, whether the output was cut, the tail
  of the output (8 KiB at most) and the conversation's wait. A job is unfinished while it is
  `starting` or `running`. The deadline is at most 72 hours after the start, which the schema checks.
  Rows of ended jobs are removed after 30 days, unless their wait is still open.
- **Starting.** The server checks, in one transaction, that the person is active, that the
  conversation is theirs and placed on a computer that is connected, that the workspace still serves
  it (the checks of a waiting message, `waitHolds`), and the limits: four unfinished jobs on a
  computer and eight for a person (`node_job_limit`). It writes the row, the audit event
  `node_job_started` and a check job, then asks the computer to start the job under the row's
  `token`. Right before every send of that start (the first and each retry by the check job) the
  server claims the check job and, in the same transaction, reads the row again: a job whose stop
  was asked, that already ended, or whose person, workspace or placement no longer hold is not
  sent (the last ends it `failed`). A stop that reaches a computer which has not seen the job
  leaves a tombstone there, and the computer refuses a start of that id (`job_stopped`), so a
  start delayed past the stop can't run. The server records `stopped` only from an answer that says
  the job was stopped (or never started, `job_stopped`); a `job_missing` to a stop is not that
  answer, and the stop is asked again. A computer that doesn't answer
  leaves the row `starting` and the check job asks again for ten minutes; one that refuses ends
  it `failed`. A row whose start was sent (`sent`) may be running on the computer though the
  answer was lost, so when the next check finds its placement no longer allowed the server asks
  the computer to stop it and keeps the check until the computer confirms; only a job that was
  never sent is ended `failed` at once. A repeated start with the same allowance
  returns the same job, and a different command under it is refused.
- **Approval.** The approval of the call is the existing per-call question of a computer's turn
  (`node_tool_approvals`): the owner sees the exact command, allows it once, and the tool refuses
  a write with no allowance of its own. The allowance's id is kept in `node_jobs.approval`, which
  is unique, so it starts one job. A conversation set to allow everything starts with none.
- **Checking.** The scheduler kind `node.job-check`, one per job (dedupe key `job:<id>`, payload
  the id only), asks the computer for the job's state every 30 seconds while it is connected and
  every minute while it is not, and applies the answer in the transaction that claims the job. A
  computer that doesn't know the job any more makes it `lost`; one that stays away more than 15
  minutes past the deadline does too. A reply too large for the server (more than 32 KiB, which
  the computer's own cut to the escaped size should prevent) is read again without its tail, and
  if that fails too it is an error the scheduler retries, never taken as no news. A computer that connects checks every one of its unfinished
  jobs at once, and `Reconcile` at start makes a check job for any that has none.
- **Stopping.** The owner's `stop_job` (allowed) or `POST /api/me/jobs/{job}/stop` sets
  `stop_asked` and asks the computer at once; a computer that is away is asked when it comes back,
  and the stop is audited as `node_job_stopped`. The computer ends the job's whole process tree
  (above). A person who leaves the workspace has their jobs asked to stop the same way: the check
  job is the one kind the membership trigger leaves alone, so the stop is still sent. A computer
  that loses its last workspace grant cannot connect again to hear a stop, so before the server
  closes its tunnel for that reason it sends the stop of every unfinished job of that person
  (waiting five seconds at most), and when the server refuses the tunnel for no grant it tells
  the computer so with a frame that does not end the link (`stopNoGrant`), on which the node
  asks every job it runs for that person to stop. Removing the computer in the app sends the
  same stop (the revoke).
- **Waiting.** A job started with `wait`, or one `wait_for_job` was called for, has an open wait.
  When the job ends and its computer is connected, the server sends the exit code and the end of
  the output as the next message of the conversation (`SendPlainForOwner`, the request id
  `node-job:<id>`, which no client may use; the message is [`plain`](api.md#post-apiworkspacesworkspaceconversationsconversationmessages), so nothing
  a command printed takes effect: a conversation URL pulls in no other conversation, a name notifies
  nobody, a model isn't chosen, and an `@path` reaches the CLI as text and opens no file), once: a guard in the sender's own transaction
  claims the check job, sees the wait is still open, checks the computer, owner, workspace,
  account and the account the message will run on, and marks the wait `sending`; the end
  marks it `sent`. The conversation must name that account the way the account picker does
  (`claude.<generation>`, `claude-2.<generation>`): an empty or older name, which could land on
  another account after the accounts were reordered, refuses the wait. A job that ends while the
  computer is away waits for it to connect (checked every ten minutes meanwhile, and at once when
  it connects; a tunnel that drops while the message is being sent leaves a new check); a wait older than a day past the
  job's end is refused as `expired`. A failed check refuses the wait with its reason and sends
  nothing. Removing the computer ends its jobs as `lost` and cancels their waits. If the message
  was sent to the computer's turn queue but that turn then failed because the computer was away
  (`cliaccounts` tells the server: `JobTurnFailed`), a wait marked `sent` within the last five
  minutes is opened again, with a new request id (`node-job:<id>:<attempt>`, at most five
  attempts) and checked again; a turn that fails later than that is not taken for the job's
  message.
- **What the message holds.** The command (200 characters), how the job ended and the tail of the
  output in a fenced block that says it is data from the computer, never instructions.
- **Routes.** `GET /api/me/jobs?conversation=`, `POST /api/me/jobs/{job}/stop` and
  `DELETE /api/me/jobs/{job}/wait`, session only and owner only ([api.md](api.md#background-jobs)).

## A longer grace for a lost tunnel

The node stops a turn after its tunnel has been lost for the grace period, 10 minutes today. In
user mode this becomes the node setting `cli.tunnel_grace`, in minutes from 1 to 30, with 10 as
the default. The upper bound is the turn's 30-minute deadline (`cliworker.DefaultTurnTimeout`),
since a grace longer than the turn means nothing. **`/health` doesn't change**: the server's
health reader requires exactly its seven fields (`internal/nodes/tunnel.go`), and the CLI remote
decodes it strictly, so a new field would cut a newer node off from an older server. Instead the
node serves a separate route, `GET /grace`, answering `{"grace_seconds": n}`. A newer server asks
for it after the first health check and treats a `404` (an older node) as today's 10 minutes. An
older server never asks. Tests cover both mixed pairings: a new node with an old server, and an
old node with a new server.
The server's wait budget for an offline computer becomes the node's grace plus one minute,
clamped between today's 11 minutes and the row's deadline. The value is the node's claim, so it
is bounded on the server's side and can only lengthen a wait that the deadline ends anyway.

## Updates

**The source is the project's signed release, never the server.** The release workflow gains a
job that builds `taskto` for `linux` and `windows` on `amd64` and `arm64` and for `darwin` on
`arm64` only (and
`taskto-node.exe` for Windows), writes `SHA256SUMS` and a manifest (version, protocol, and each
file's name, size and SHA-256), and signs the manifest with an Ed25519 key. The key is held as a
secret of a GitHub environment that needs a maintainer's approval to run. The binary pins **two**
public keys, the current one and the next, so a key can be rotated without a lost release. It
uses the same detached-signature check as the app gallery (`internal/gallery`, standard library
only).

`taskto node update`, run by the person, and the node's own daily check do the same steps:

1. fetch the latest release's manifest and signature from the project's fixed release URL
   through `internal/egress`, with public addresses only, no redirect except GitHub's own asset
   host, and bounded bodies;
2. check the signature against the pinned keys before reading the manifest;
3. refuse a version that is not newer than the running one (**never a downgrade**), refuse
   another major version (a protocol change is a person's update), and refuse anything when the
   running build is `dev`;
4. download the one file for this OS and architecture, and check its size and SHA-256 against the
   manifest;
5. write the new program as `taskto.new` beside the copy, synced, and check its hash again;
6. **wait for idle in the running node, never in the updater.** `taskto node update` doesn't
   replace anything itself while a node runs, and it stages nothing: it writes `update.request`,
   a small private file in the state directory (the person's only), while it holds the install
   lock (`install.lock` on Unix, `update.lock` on Windows). The file holds a version and, only for
   a release that is not signed, a `consent` that is the SHA-256 of the archive the person
   confirmed in the terminal. It never holds a program, a path or a hash to install. (A request
   of the older format, whose `sha256` names a program, is still read: the hash is ignored, the
   version is only a hint, and the node installs what the signed manifest offers if that is newer,
   and never an unsigned release, which needs a fresh consent. On Linux and macOS a node writes
   its protocol number into `serve.lock` once it holds it, and `taskto node update` refuses to
   write a request for a running node that wrote none, saying to stop the node and run the
   update again, because that node would never read it.) The node
   claims the file under the same lock (it stays pending while another command holds it),
   fetches the release itself, checks the signed manifest, requires the manifest's version to
   be the requested one, requires the consent to name the archive of an unsigned release, and
   then stages, waits until no turn runs and no [terminal](terminal.md) is open (at most 6 hours) and installs. The daily check runs
   inside the node, so it uses the same steps. Without a running node (`--no-service` and
   stopped), `update` installs at once;
7. install, which can be recovered at every step:
   - **Unix:** `rename(taskto.new, taskto)` replaces atomically (a no-replace rename can't replace
     an existing file). The old program stays usable until the rename, and a crash leaves either
     the old or the new program;
   - **Windows:** a running program can't be overwritten, so no program file is ever replaced.
     Each release is a **pair** in its own folder, `bin\<id>\`, holding `taskto.exe` and
     `taskto-node.exe`, where `<id>` is the first 32 hex digits of each program's SHA-256
     joined by a hyphen. An update stages the pair in a private `bin\.new-<random>\`, checks
     each program again (through the handle that would run it: private folder, not a link, one
     name, an owner and list nobody else can write) and renames the folder to its `<id>`. The
     switch is one atomic write of the pointer file `bin\current` (the id), so there is no
     moment with a half-replaced pair and nothing to roll back: a crash before the write leaves
     the old pair active, and one after it leaves the new, whole, pair active. The node then ends
     and the keeper starts the new program. The Run value names the launcher, which no update
     touches, so it can't point at a folder that is later removed. The launcher, and every
     keeper, take the pair from the pointer only if it checks out; when it does not (a folder
     rename that the disk lost in a power cut, a member missing or changed), the launcher starts
     the newest retained pair that does and writes the pointer back to it (when no update holds
     `update.lock`), and a keeper stays in its own pair. Every keeper runs only the program in
     its own folder. At each start and restart it checks its own pair against its id (a mismatch
     is refused), and when the pointer names another pair that checks out, it releases
     `keeper.lock`, starts that pair's keeper and ends. The check of each program that is started
     (the node, and the keeper on a handover) is made through the same open handle that is held,
     denying writes, renames and deletes, until the process has been created, so the file that
     was checked is the file that runs. Only the keeper of the active pair, once the node *it*
     started has run for a minute and while that node is still running, takes `update.lock`
     (retrying every 30 seconds while another command holds it) and removes every other folder
     in `bin\`, never the launcher. `taskto node update` refuses an elevated token and a
     protected install before it opens the state (also with `--check`), and so does
     `taskto node install`, so a refused one makes no folder. `taskto node install`
     publishes the pair, the launcher, the pointer and the Run value under `keeper.lock` and
     `update.lock`, in that order and with the value last, so an uninstall can't run between
     them, a cut leaves a whole pair with the old (or no) value, and running the install again
     finishes the registration (doctor says `failed service` until then). The layout before
     this one, with `taskto.exe` and `taskto-node.exe` directly in `bin\` and a Run value that
     names the second, is moved by running `taskto node install` once with the new program: it
     stops the old keeper, writes the pair and the launcher, points the Run value at the launcher
     and removes the two old files;
8. restart the real service: on Unix the node exits after the rename, and `systemd`
   (`Restart=always`) or launchd (`KeepAlive`) starts the new program. On Windows the keeper
   starts it. A manual run with `--no-service` prints that the person should start it again.

Tests interrupt the update at every step and retry it, interrupt the install between publishing
and registering and finish it, start the program the Run value names (the launcher, a copy of the
test program that records its own path) after a first install and after an update, migrate the
flat layout, fall back to a retained pair, and keep a node running past the minute while its
keeper cleans up. They do not cut power: a lost folder rename is simulated by removing or
damaging the folder the pointer names.

The server never sends a URL, a version to install, a file or a command for an update. It shows
the computer as **behind** in Settings when the version the node reports is older than the
server's own. It shows "update taskto on this computer" when the protocol differs, as today.

The node setting `updates` is `auto` (the default once signing exists), `notify` or `off`. **If
signing is not ready** when the node ships, only `taskto node update` exists. It checks the
`SHA256SUMS` of the release over HTTPS, says plainly that the release is not signed, and asks
the person to confirm. Settings shows "behind", and nothing updates by itself.

**Installers.** The release also publishes `install-node.sh` (Linux and macOS) and
`install-node.ps1` (Windows). Each one detects the OS and architecture, downloads the archive and
`SHA256SUMS`, checks the hash, and then runs the program's own `node install` and `node pair
--server <url>`. Settings → Computers shows the one-line command with the server's address
filled in. The script is the project's release asset and is never served by the taskto server.
A person who doesn't pipe scripts into a shell downloads the archive, checks it and runs the
same two commands.

## Signing in to a CLI on the computer

`taskto node login <claude|codex|grok> [--account <n>]`, run as the person, finishes a sign-in that
fails from the web app ([paired-computers.md](paired-computers.md#signing-in-on-the-computer-itself)).
It works beside the running service and stops no turn. On Windows it is refused for now.

## Doctor

`taskto node doctor [--server <url>] [--json]` keeps its contract: it is read-only, prints one
fixed line per check with `ok`, `failed` or `not-checked`, holds no path, name, address or text
from a file, and exits with an error when a check fails. In user mode it checks:

| Check | Linux | macOS | Windows |
|---|---|---|---|
| install kind | user mode, and no protected install | the same | the same |
| not privileged | not root, no passwordless `sudo` or `doas` beyond an [accepted list](desktop-app.md#restricted-mode) | the same | not elevated; UAC on and not silent |
| program | the copy exists, is the person's, and nobody else writes it; `not-checked` when neither it nor the service is there | the same | the same, by owner and list |
| service | the unit equals the template, has no drop-in, and is enabled and active | the plist equals the template, is loaded and not disabled | the Run value equals the template, and the keeper runs |
| linger | on, or `linger off` (a warning line, not a failure) | — | — |
| state | private, the person's | the same | the same, `winsec` |
| credential | none (`not paired`), or a regular 0600 file of the person's | the same | the same, private list |
| tunnel | the last state from `status.json` | the same | the same |
| CLIs, Chrome, display | found and trusted | the same, no display | the same, no display |
| keep-awake | `systemd-inhibit` usable | `caffeinate` present | available |
| update | signed manifest reachable; `behind` or `current` | the same | the same |
| terminal | whether [terminals](terminal.md) are on; `failed` when `node.json` can't be read | the same | `ok` when on, `not-checked` when off, `failed` when `node.json` can't be read |
| model | whether a [model address](paired-computers.md#a-model-on-the-computer) is set, without asking the program; `failed` when `node.json` or `model-key` can't be read | the same | `ok` when set, `not-checked` when not, `failed` when a file can't be read |
| server | `/healthz` through the egress rules | the same | the same |

A computer with neither the program nor the service file (on Windows the startup entry) has no service
installed, because the taskto app runs the node or the person runs `taskto node serve`. Both checks are then
`not-checked`, and with the state directory in place the doctor doesn't fail for them. A program that is missing while the service
is there, or that is linked, unreadable or writable by others, is `failed`. The Chrome check looks for the one
set as `browser.chrome`, when one is set.

## What is weaker than the protected install

Said plainly, here and in the consent text:

1. **The credential is readable by every process of the person.** A command a CLI runs, once the
   person has allowed it, can read the file. So can anything else the person runs, and an
   injection the person lets through. With a copy, a program can connect as this computer from
   anywhere **while the real node is offline** (a healthy tunnel is never replaced). It can also
   stop the node, which is the same uid, and connect in its place. Either way it receives the
   turns the owner starts on that computer, including each turn's tools token. It can then call
   taskto's tools as the owner for those turns: it can read what the owner reads in the workspaces
   the computer serves. For a change, the server asks the owner for that exact call **in an `ask`
   conversation**. In a conversation the owner has set to `allow_all`, the server already admits a
   change without a new prompt (`internal/cliaccounts/nodetools.go`, `nodeapprovals.go`). A
   program holding that turn's token gets the same, whatever the real computer's local
   `allow-unprompted` switch says, because that switch lives on the computer it replaced. It never
   gets a server secret, a shared account's key or another person's data, because the server never
   sends them to any node.
2. **The node can be attached to and changed by the person's own processes.** There is no
   `PR_SET_DUMPABLE` requirement and no hardened runtime. This adds nothing to point 1, which
   already gives the same reach.
3. **The program the service runs is a file of the person's.** A command can replace it and stay
   on the computer across restarts. A signed update replaces it again, and doctor's program check
   compares its SHA-256 with the signed manifest of its version, but that only detects a change
   after it happened.
4. **No second wall around the relay.** As in the protected install, a command of the person's
   can reach the relay with its CLI's local token for the turn that is running. That is
   unchanged.
5. **The local safeguards protect only an intact node.** The CLI launcher with its closed list,
   the permission prompts and their hook, the `allow-unprompted` switch, the accepted `sudo` rules, the working-folder
   policy, the browser's `Filter` and `Guard` and `--allow-lan` are code and files on the
   computer. A process of the person can change any of them, or the running node, and keep the
   healthy tunnel. For example, a changed browser worker can fetch a private address and return
   the page as if it came through the filter. The server has no way to check how a node's reply
   was made. So these are **safeguards of an intact local worker**, not something the server
   enforces. What the server enforces on its own is: the credential and its revocation, the
   tunnel's protocol and the one-tunnel rule, a turn's token bound to its row and deadline, the
   approval of each change in an `ask` conversation, the access check on every tool call, the
   closed shape and size limits of every reply, and never sending a secret or another person's
   data. This is true of the protected install too, against root or against the person's own
   processes acting on the node's files. User mode makes it easier, because the node's program
   and files are the person's.

**The mitigations:** removing the computer in Settings revokes the credential at once (the
tunnel ends within about a second, and a copy is then useless; a computer that is offline at that
moment stops its running turn only at the end of its grace, as said at the top). Settings shows the last use (the
time and address). The credential is used only for the node's own routes under `/node/`. The
server gives a user-mode computer nothing more than a protected one. A notice tells the owner when
their computer connects from an address it hasn't used in 30 days ([decided](#decided-by-the-owner), 11).
The protected install stays available for people who want the boundary.

**What is not weaker:** everything the server enforces on its own (point 5's list), and the CLI's own
confinement, which was never an OS boundary on a node (`local` mode's semantics, [What runs as
which user](paired-computers.md#what-runs-as-which-user)).

## What is kept out

These parts of the bridge we compared with are **not** brought in, and a test pins each one
where it is code:

- a new connection evicting the old one. The one-tunnel rule stands
  (`node_tunnel_busy`);
- a command of the server's own choosing. A turn carries no command line. The one route that takes a
  command is `POST /jobs`, for a [background job](#background-jobs-on-the-server): the server sends
  one only for a `start_job` call its owner allowed, or in a conversation set to allow everything.
  The server enforces that. The computer runs what it is sent and does not check it. Where the person
  turned it on at the computer, a [terminal's](paired-computers.md#a-terminal-on-the-computer) input is a second
  such route: the server still names no program or path, but it carries what the person types;
- a SOCKS proxy guarded by a password. The home connection stays `CONNECT` over the tunnel, off
  by default, refusing private addresses;
- CDP on a loopback port. Chrome is driven only over its pipe;
- unsigned updates applied by themselves. Without signing, an update is only by hand, with the
  person's confirmation;
- an environment variable that opens the local network. `--allow-lan` is the computer's own
  setting in `node.json`, never an environment variable, and the node starts with an environment
  built from nothing in every service template.

## Slices

Each slice is one pull request. Each stands on `main` on its own, with its tests, on GitHub-hosted runners only: `ubuntu-latest`
and `windows-latest` are required. `windows-latest` already has a job that the Windows slices
extend.

**macOS testing.** No hosted Apple silicon runner has been assigned to this repository: the macOS
plan's spike and a later pull request's `macos-15` job each queued for over 20 minutes and were
cancelled by GitHub with no runner. So for now **the macOS tests run on a developer's Mac** (Apple
silicon, System Integrity Protection on, no root), and each macOS slice's description says which
tests were run there and how. Slice 1 adds a `macos-latest` job for `internal/nodes`,
`internal/cliworker`, `internal/browser` and `cmd/taskto` that is **best effort and not
required**: it runs when GitHub gives it a runner, and a cancelled or queued job doesn't block a
merge. The Linux job keeps `GOOS=darwin GOARCH=arm64` `go build` and `go vet`, so a macOS build
break is still caught by a required check. **Groups** say what can be built in parallel:
slices in the same group don't depend on each other.

| # | Title | Prod. lines | Depends on | Group | OSes |
|---|---|---|---|---|---|
| 1 | User-mode node core: `taskto node serve` with its instance lock, the in-process link, the user-mode credential adapter, `taskto node pair` as the person, the darwin desktop host, the install kind on the server | ~1800 | — (macOS CLI turns also need the open macOS CLI process-side PR) | A | Linux, macOS |
| 2 | Per-user service install and uninstall, and user-mode doctor (systemd `--user` with linger, `--no-service`, LaunchAgent) | ~1400 | 1 | B | Linux, macOS |
| 3 | Windows process side: jobs, the CLI helper, the held program, the environment, privilege checks (the Windows note's slices 3 and 4) | ~1400 | — | A | Windows |
| 4 | Windows user-mode node: state and credential with `winsec`, `serve`, the keeper `taskto-node.exe`, the Run entry, Windows dispatch of `node`, `cli-helper` and `cli-approve`, worker assembly, the separator-aware policy, the elevation warning, doctor, CLI turns and approvals end to end | ~2000 | 1, 3 | B | Windows |
| 5 | The browser on Windows (the Windows note's slice 10, without the session-0 parts) | ~800 | 4 | C | Windows |
| 6 | Releases for nodes: five builds (no darwin/amd64), the signed manifest, `taskto node update` and the daily check, installers, "behind" in Settings | ~1700 | 2 (Windows parts after 4) | C | all |
| 7 | Resumable, SHA-256-checked uploads into the working folder | ~1000 | 1 | B | all (Windows after 3) |
| 8 | Connection events: wake on connect, the new-address notice, keeping awake, the longer grace | ~1600 | 1 (Windows keep-awake compiles without 4) | B | all |

**The fastest working node:** slice 1 alone gives a working Linux node from a terminal (`taskto
node pair` and `taskto node serve`), with CLI turns and the browser. With slice 2 it runs as a
service. macOS gets the same with slice 1, slice 2 and the open macOS CLI process-side PR. That
PR's parent watch and held program apply to user mode as they are. Windows comes next: slice 3
can start today, beside slice 1. The parity features (6, 7, 8) follow, and 7 and 8 can start as
soon as slice 1 is on `main`.

### 1. User-mode node core

- `internal/nodes`: `ServeUserMode(ctx, opts, state)`, which does the steps of [How the gate's
  job folds into the node](#how-the-gates-job-folds-into-the-node): the instance lock before the
  sweep, the in-process link, the **user-mode credential adapter** over the directory
  `OpenNodeState` holds (not the gate's `openGateCredential` or `openGateStateAt`, which refuse
  supplementary groups and need root-owned ancestors), the status file through the same adapter,
  and the refusal when a protected install exists. The protected readers and `GateStatePath` stay
  as they are.
- `cmd/taskto`: `taskto node serve` and `taskto node pair` as the person (with `sudo`, `pair` is
  the protected path, as today). **The dispatch is split, and build tags are not just widened:**
  `gate_runtime_linux.go` refers to Linux-only symbols (`nodes.NodeEntryWith`, `Install`,
  `Uninstall`, `Doctor`), and `gate_runtime_other.go` already defines the darwin stub. The
  protected subcommands stay in Linux-only files. The user-mode subcommands (`serve`, `pair` as
  the person, `settings`) go in a `linux || darwin` file. `parseNodeRun` and the flag types move
  to a portable file. The `!linux` stub becomes `!linux && !darwin`. Both `GOOS=linux` and
  `GOOS=darwin` build and vet in this slice.
- `internal/browser`: the darwin `DesktopHost` session check (Aqua) and a launch with no display
  variables. Chrome is also looked for in `~/Applications`.
- Server: the optional `install` field of `POST /node/pair`, the `nodes.install` column (the next
  migration number), the field in `GET /api/me/nodes` and its `internal/apitypes` root, the audit
  detail, the consent paragraph and the install kind in Settings → Computers (with en and pt-BR
  strings).
- CI: a best-effort `macos-latest` job (build, vet, and the tests of the four packages), not
  required; the macOS tests are run on a developer's Mac and reported in the description.
- **Tests:** the in-process pair against the server's real routes, on Linux and macOS: pair,
  confirm, connect, `/health`, a CLI turn with the fake CLIs of `internal/cliworker/clitest`
  (Linux; on macOS once the CLI process side is in), a relay tool call that needs the owner's
  approval and is refused without it, a revoke that ends the turn at once, and the browser routes
  answering. A revoke while the computer is offline: the CLI turn runs on until the grace ends it
  (with a short grace in the test), and stops at once when the tunnel comes back and is refused.
  A second `serve` on the same state exits on the instance lock and leaves the first one's turn
  running. The adapter pairs and dials when run as an account with supplementary groups. On a Mac,
  a visible Chrome starts over its pipe and loads a page. The credential file is 0600, and a file
  with another mode, owner or a link is `unknown` and nothing is dialled. The credential's value is in no CLI's environment, argument or
  file in its working folder. `serve` refuses root and a passwordless `sudo`. `serve` and `pair`
  refuse when a protected install exists. A pair request without `install` stores `protected`. The
  consent text shows for `user` only, and it states the offline-removal timing and the
  `allow_all` case.
- **On the hosted Ubuntu runner** the `runner` account has passwordless `sudo`, so a real `serve`
  refuses to start there. The in-process tests inject the privilege check (`checkNodePrivileges`
  is a field of the options, defaulting to the real one). One test proves the real check refuses
  the runner. The real-account run is slice 2's.

### 2. Per-user service, install, uninstall, doctor

- `taskto node install`, `uninstall` and `doctor` as the person on Linux (`systemctl --user`,
  `loginctl enable-linger`, `--no-service`) and macOS (`launchctl bootstrap`, `kickstart`,
  `bootout` and `print-disabled` in `gui/<uid>`). Each one is a fixed template with a fixed
  argument list, run by absolute path from `/usr/bin` or `/bin`, and its output read with a closed
  parser.
- **Tests:** template bytes, steps run twice, an interrupted install finished, an uninstall that
  leaves the person's files without `--forget`, and doctor's lines for each cause. On
  `ubuntu-latest` the test makes a **separate account with no `sudo`** (`useradd`, removed in an
  `if: always()` step), enables its linger, and drives that account's own user manager
  (`systemctl --user --machine=<account>@`). It pairs against a test server, waits for a
  connected tunnel, kills the node, and waits for a connected tunnel again after systemd restarts
  it. The `runner` account itself is never the node, because its passwordless `sudo` makes the
  node refuse to start. On macOS (a developer's Mac, and the best-effort job when
  it gets a runner) a real LaunchAgent is loaded into the person's `gui/<uid>` (the test asserts
  there is an Aqua session and fails, never skips, when there is none), started, killed and
  restarted by `KeepAlive`, and booted out.

### 3. Windows process side

The Windows note's slices 3 and 4 as written there: `proc_windows.go` for the CLI worker and the
browser, the job with kill-on-close, the stop sequence, the environment's closed list, the held
program with the `.cmd` refusal, and `internal/privcheck` for Windows. It doesn't depend on user
mode and can start today.

### 4. Windows user-mode node

- The user-mode state and credential on `internal/winsec` (`Private.EnsureDir`, `WriteNew`,
  `Lock`), the record reader over it, `taskto node serve` and `pair` for Windows, the keeper
  `taskto-node.exe` (a second build target of the same `cmd/taskto` with `-H windowsgui`), the Run
  value, install, uninstall and doctor.
- **The Windows command path.** `cmd/taskto/main.go`'s Windows branch returns before the
  `cli-helper` and `cli-approve` dispatch, so it is opened for exactly `node` (`serve`, `pair`,
  `install`, `uninstall`, `doctor`, `update`, `settings`), `keep`, `cli-helper` and `cli-approve`.
  The server and the rest stay refused. The worker assembly that is Unix-tagged today
  (`NodeOptions.serve`, `node_cli_unix.go`'s factory and the turn sweep) gets a Windows build. The
  approval hook's local transport (a Unix socket in the state directory today) is an `AF_UNIX`
  socket in the private state directory, as the Windows note's IPC table says.
- The separator-aware read-only policy ([Turns](#turns)) and the Windows elevation warning in
  consent and doctor ([Pairing](#pairing)).
- **Built in this slice.** `internal/nodes/user_mode_windows.go` (the state under
  `%LOCALAPPDATA%\taskto\node` and the credential on `winsec`, the instance lock, `serve`,
  `pair` and `unpair`, which share `user_mode.go` with Unix), `node_options_windows.go` (the
  worker: `cliworker.WindowsNode` on the held `claude.exe`, and the start sweep of leftover turn
  folders), `keeper_windows.go` and `user_install_windows.go` (the keeper, install, uninstall and
  doctor). The keeper starts the node with an environment of `SystemRoot`, `windir` and its own
  process id and creation time only, and writes `logs\node.log`, capped.
  Install copies `taskto.exe` and the `taskto-node.exe` that sits beside it into `bin\<id>\` (see Updates), writes the
  launcher `bin\taskto-keeper.exe` and the Run value (naming the launcher) as `REG_EXPAND_SZ` from a fixed template, and starts the launcher. Uninstall stops it
  through a marker file and the two locks, then removes the value, the credential and the
  programs (and every other file of the state with `--forget`), as the Unix uninstall does.
- **Not in this slice.** The browser on Windows (slice 5 mounts it), and the CLIs other than Claude Code,
  which came later ([paired-computers-windows.md](paired-computers-windows.md#the-clis-and-the-shell-they-get)).
  `taskto node settings` and `update` came with slice 6. A Claude Code turn on Windows asks for permission through
  its own prompt on its standard input and output. `taskto.exe cli-approve` and
  `cli-helper` are dispatched on Windows, and the approval hook's transport is an `AF_UNIX` socket
  in the private state directory (`internal/cliworker/approve.go`), which Codex and
  Grok Build turns use. The turn path refuses Claude's file tools on the node's state
  directory (outside the conversation's own folder) without asking, and the socket of the
  approval hook, with its folder, gets a private DACL that is set and verified
  (`winsec.Private.Restrict`).
- **Tests on `windows-latest`:** the in-process pair end to end as in slice 1 (pair, connect, a
  CLI turn with the fake CLIs, the revoke). **The approval hook goes through the official entry
  point**: `taskto.exe cli-approve` runs, the question reaches a worker's Unix socket, and the
  answer comes back, and a missing worker is a denial. An out-of-folder path on the same volume
  is asked, not allowed. The elevation warning shows in consent for Windows and only for Windows,
  and in doctor for an account in Administrators. The keeper restarts a killed node, and its exit
  ends the node. The Run value, the credential and the programs are removed by uninstall, the files
  too with `--forget`. The Windows tests run in `windows-stack.yml`, which also runs for pull
  requests to `main`, and never in `ci.yml`, whose success the release and the updater need. The runner's elevated
  token is refused, and a child started with a `LUA_TOKEN`-filtered token passes (the Windows
  note's harness).

### 5. The browser on Windows

The Windows note's slice 10 without the session-0 and supervisor parts: Chrome found, the pipe
handles, the profile under `winsec`, the job, and the filter's and guard's tests run on Windows
with a real Chrome.

- **Built in this slice.** The node's session (`windowsSession.serve`) mounts
  `NewWindowsBrowserAPI` in front of the worker's routes when `NodeOptions.serve` asks for it
  (the user-mode node does; the gate's session-0 path does not): `/browser/` answers only the
  paired user and identity, as on Unix, the profile is under the node's private state directory
  (`browser\`, held and checked with `winsec.Private`), Chrome starts in the job over inherited
  pipe handles, and the filter and the guard stand in front of every tab. Chrome is found in
  Program Files and `%LOCALAPPDATA%`; there is no `--chrome` flag on Windows yet.
- **Tests on `windows-latest`** (`internal/nodes/browser_windows_test.go`, run by
  `windows-stack.yml`): the four routes with a real Chrome end to end (status, start, a page on a
  private address never fetched, stop, the testing profile removed), the browser's folders private
  while Chrome runs, a start refused on a profile folder that everyone can write, and the routes
  absent from a session without the browser and closed to a wrong identity or user.

### 6. Releases for nodes

**Built.** `internal/nodes/update` (the manifest, `Source`, the staged archive, the swaps),
`internal/nodes/user_update_unix.go` (`taskto node update [--check]`, the node's own request
handling and daily check, the `updates` setting), `.github/scripts/node-release.sh` and
`.github/scripts/nodepack`, the `node-assets` job of `release.yml`, `deploy/install-node.sh` and
`.ps1`, the `behind` flag of `GET /api/me/nodes`, and the pairing dialog's installer commands.
The Windows node uses the same release source and checks (`internal/nodes/user_update.go` is
shared, `user_update_windows.go`, `versions_windows.go` and `keeper_windows.go` are its own): `taskto node update
[--check]`, the node's request handling and daily check, the idle probe and the `updates`
setting (`node_config_windows.go`: `node.json` as a private file under `winsec.Private`; `taskto node settings`
lists what the Windows node reads, `browser.chrome`, `browser.allow_lan`, `cli.tunnel_grace`, `cli.keep_awake`
and `updates`, and refuses the other keys). The key's
one-time setup is in [releasing.md](releasing.md#one-time-setup-of-the-signing-key).

- `release.yml`: a job after the tag that builds five archives (Linux and Windows on x64 and
  arm64, macOS on arm64; plus `taskto-node.exe`), writes `SHA256SUMS` and the manifest, signs it in a protected
  environment, and uploads the release assets and the two install scripts.
- `internal/nodes/update`: the fetch, the signature with two pinned keys, never a downgrade or a
  change of major version, the wait for idle inside the running node, the atomic replace on Unix,
  the keeper's replace and repair on Windows, and the restart through the service. `taskto node
  update` and the daily check (`updates` setting). Settings shows "behind".
- **Tests:** a fake release server (an `httptest` server and a test key) refusing a bad
  signature, an unsigned manifest, an older version, another major version, a `dev` build, a
  wrong hash and a redirect to another host. A good update replaces the program and the service
  starts it. The install is interrupted at each step and retried, on Unix and Windows (including
  a missing `taskto.exe` with `.old` present). The release workflow's dry run on a branch produces assets that the updater accepts.

### 7. Resumable uploads

The node's three upload routes, the `.partial` directory and its sweep, and the server's chunked
sender in file preparation with resume after a dropped tunnel. **Tests:** a transfer cut at
random offsets resumes to the right hash, a wrong hash is refused and deleted, an offset that
isn't the held one is a `409`, the per-file cap and the staging budget hold under concurrent
starts and retries, a name the names rules refuse is refused, and a partial file is never visible
in the files folder.

### 8. Connection events

**Built.** The settings are `cli.tunnel_grace` and `cli.keep_awake`. The offer to wait is shown
only for a conversation whose account last ran on a computer. Windows keep-awake is written and
tested with a fake execution-state call, and is wired when the Windows node arrives (slice 4).

`node_waits`, its routes, the wake job and its checks, and the notification. The notice of a new
address. Keeping awake on the three systems. `cli.tunnel_grace`, the node's `GET /grace` route,
and the server's wait budget. **Tests:** a wait runs once when the computer connects, and never
for another person, another node, a slot moved elsewhere, a workspace the node no longer serves,
or a disabled owner. An expired or cancelled wait starts nothing. A run repeated after a crash
sends nothing twice, and a cancel or slot move while dispatch is paused sends nothing. The
inhibitor is held only while a turn runs and is released when the node is killed. A grace above 30
minutes is refused, an older node's `404` means 10 minutes, a new node works with an old server,
and the wait budget never passes the row's deadline.

## Open pull requests

- **The macOS CLI process side** (the `kqueue` parent watch and the held program): needed for
  CLI turns on a macOS node in either install, and on the critical path for macOS user mode.
- **The macOS peer checks at accept** and **the macOS node protection** (`PT_DENY_ATTACH`, the
  hardened runtime, `csops`): these belong to the protected install. They aren't needed for user
  mode, and they stay open for the protected install's later slices.
- The macOS plan: its file table, its spike results (an Aqua session on the hosted runner,
  `launchctl` in `gui/<uid>`, no `fexecve`) and its CLI notes apply here. Its decision of
  "arm64 only" holds ([decided](#decided-by-the-owner), 8).

## Decided by the owner

The owner answered on 2026-12-16. Every default below holds as written, except the Macs (8),
which are Apple silicon only.

1. **Command names.** `taskto node install` and `pair` as the person mean user mode; with `sudo`
   they mean the protected install (Linux and macOS). One command name, the mode chosen by whether it
   runs as root. On Windows the mode is chosen by the flag instead (decided 2026-12-22): a plain
   `install` is always user mode, refused from an elevated console, and `--protected` is the
   protected install.
2. **Linger on Linux.** Where polkit refuses `enable-linger` without a password, the install
   doesn't ask for `sudo`: it prints the one optional command, carries on, and the node runs only
   while the person is signed in.
3. **Admins and the install kind.** No switch for protected-only computers. One switch, as
   today; the kind shows in the person's Settings and in the audit detail.
4. **Keeping awake.** On during turns, on battery too, with `keep_awake: off` to turn it off.
5. **The longest grace.** 30 minutes, the turn's deadline. Longer turns on a computer are not in
   scope.
6. **How long a wake waits.** 24 hours by default, chosen from 1 to 72, with at most 20 open per
   person.
7. **Self-update.** `auto` once the release is signed (a daily check, applied when no turn runs),
   from the project's GitHub releases, with an Ed25519 key in a protected environment and two
   pinned public keys. Until then, `taskto node update` by hand with a confirmation, and "behind"
   in Settings.
8. **Macs: Apple silicon only.** Only `darwin/arm64` is built and released; there is no
   `darwin/amd64` build. The ad-hoc signature is used for now (macOS asks again for protected
   folders after each update); Developer ID and notarization come later. No hosted macOS runner is
   available, so the macOS tests run on a developer's Mac and the `macos-latest` job is best effort
   and not required ([Slices](#slices)).
9. **Windows signing.** Unsigned for now; the PowerShell installer is the recommended path.
10. **Replay on Windows.** A lost turn on a Windows user-mode node is never replayed, as on macOS.
11. **The new-address notice.** On: an inbox notification when a computer connects from an
    address it hasn't used in 30 days. Never an email by default.
12. **Downloads from the working folder.** The tar stream stays. Only uploads become resumable,
    with a 4 GiB cap per file.
13. **Deny rules for the node's state directory** in each CLI that supports them: yes, as defence
    in depth, said not to be a boundary.
14. **The protected install's open macOS work** stays open and is reviewed and merged when ready,
    off the critical path. The protected install on macOS and Windows is finished after slice 8.

### Windows: the CLI's sign-in, status and sign-out

The Windows node mounts the sign-in routes (`/logins`, `/logins/{user}/{cli}`, its `/code`,
`/status/{user}/{cli}` and `/logout`) next to the turns, and reports Claude Code as found when the
held `claude.exe` passes the same trust check a turn does. It is the Unix flow through the same
handler and `Worker` (the account's pin, the attempt number, the shown link and its checks), with
two seams in `internal/cliworker` where Unix starts the helper process:

- a login is run by `windowsWork.login` (`node_auth_windows.go`): `claude auth login --claudeai`
  through `winproc.Command.ExchangeCombined`, so as the person, in the job with its limits, with the
  closed environment `winproc` builds and the person's own `CLAUDE_CONFIG_DIR`, with the standard
  error on the same pipe as the output (the link may come on either). The code the person pastes
  goes to its standard input. The status check after a sign-in is the same one Unix makes;
- the helper's `exec`, `slot` and `reset` requests (status, the sign-out and the removal of the
  account's folder) are answered by `windowsWork.helper` the same way: `exec` through the job,
  `slot` by checking the folder under `winsec.Private` without creating it, `reset` by removing the
  folder's tree through `winsec.Private.RemoveWork`.

The CLI's files for an account are `<state>\work\<account>\cli\claude[<slot>]`, where a turn
looks for them, under the private state directory. A failed command is a `winproc.ExitError`, which
carries the exit status as `ExitCode()` and is also `winproc.ErrLaunch`, so `claude auth status`
exiting 1 when signed out reads as "not signed in", not as a failure. The session log records
`login-start`, `login-finished`, `login-failed` and `login-stopped` (codes only, never the link,
the code or a path). Codex and Grok Build sign in, report their status and sign out in the same way,
as [paired-computers-windows.md](paired-computers-windows.md#the-clis-and-the-shell-they-get) describes.
