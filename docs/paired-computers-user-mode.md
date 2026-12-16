# Paired computers in user mode: a node that runs as the person

> **Status: design, with a slice plan and the [owner's decisions](#decided-by-the-owner) of
> 2026-12-16. Nothing here is built yet.** This is the first install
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
- a node runs only the three CLIs (Claude Code, Codex, Grok Build). The server never sends a
  command line, a path or an argument;
- the CLIs' permission prompts stay on, and `allow_all` is refused unless the person allowed it
  on that computer;
- the working folder stays confined (`os.Root`, the names check, the read-only policy of
  `internal/cliworker/policy.go`);
- the browser is driven over Chrome's DevTools pipe, behind the loopback `Filter` and `Guard`,
  which refuse private addresses. There is no debugging port;
- the tunnel's protocol stays as it is: `POST /node/connect`, a ticket, `GET /node/tunnel`,
  HTTP/2 with the server as the client, the pin frame, one tunnel per node and no eviction of a
  healthy one, and revocation that ends the tunnel at once with the `stop` frame;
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

1. refuse root and a passwordless `sudo` or `doas`, as `checkNodePrivileges` does today
   (`internal/privcheck`). On Windows, refuse an elevated token and an account where UAC is off
   or elevates silently ([Windows](paired-computers-windows.md#accounts-and-dropping-privilege));
2. open the person's node state directory (`OpenNodeState`, unchanged) and refuse to start if a
   protected install exists on the computer ([One computer, one install](#one-computer-one-install));
3. run the node's start sweep (`NodeOptions.Sweep`), which stops what an earlier run left;
4. make `a, b := net.Pipe()`;
5. start `gateTunnel{load: userRecordLoader(state), relay: productionGateRelay(load), …}.run(ctx, a)`
   in a goroutine. `load` reads the record from the person's state directory with the person's
   uid and gid. The status keeper writes `status.json` beside it;
6. on `b`, read the pin and call `opts.serve(ctx, b)`, which is today's code;
7. end the process when either half ends. The service manager starts it again, as the
   supervisor does today.

There is no socketpair, no `SCM_CREDENTIALS`, no compatibility exchange (one binary, so one
version), no identity frame, no `PR_SET_DUMPABLE` handoff and no `TracerPid` check. These exist
to keep a same-uid process away from the credential, and in user mode the credential is already
the person's. The protected entry keeps all of them. User mode doesn't call them.

`net.Pipe` is synchronous, supports deadlines, and is what the link's tests already use
(`link_harness_test.go`). The link's limits (a 32 KiB frame, 20 seconds per frame, the 90-second
write limit, and the 256 KiB queue per tunnel) hold as they are. A test runs the in-process pair
against the server's real routes ([Slices](#slices), 1).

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
| `taskto-node.exe` (Windows only) | the person | the keeper: starts `taskto.exe node serve` with no window, in a kill-on-close job, and restarts it |

### One computer, one install

A computer has a user-mode node or a protected one, never both for the same person. `taskto
node install` as the person refuses when the protected install's metadata exists
(`/etc/taskto/node` on Linux, and its counterparts on macOS and Windows). `sudo taskto node
install` refuses when the person it would record has a user-mode service or a user-mode
credential. Moving from one to the other means uninstalling, installing and pairing again.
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
63, and `StandardOutPath` and `StandardErrorPath` set to `/dev/null` (the node writes its own
capped log). There are no `EnvironmentVariables`. The install loads it with `launchctl bootstrap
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
  the **keeper**. It holds a per-user lock (an exclusive open of `<state>\keeper.lock`), creates a
  job with `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`, starts `taskto.exe node serve` in it with
  `CREATE_NO_WINDOW`, and starts it again after it exits, with the protected supervisor's
  doubling wait (`supervise_loop_unix.go`'s schedule, from one second to thirty). When the keeper
  ends, the job ends the node and everything the node started.

The Run value is `"%LOCALAPPDATA%\taskto\node\bin\taskto-node.exe" keep`, written with
`REG_EXPAND_SZ` quoting by the standard library, never built from a user string. The install
starts the keeper at once with `CREATE_BREAKAWAY_FROM_JOB` and no window. Uninstall signals the
keeper (a named event in the person's session namespace that only the person's SID may open),
waits for it, and then removes the value and the files. The node runs while the person is signed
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
  from where the computer last connected."* The protected install's text is unchanged.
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
  of `.cmd` shims).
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
- **macOS:** no discovery. The node is in the Aqua session, and `DiscoverDisplay` on darwin
  returns an empty environment instead of today's "unsupported". Chrome is found in
  `/Applications` (already in `chrome.go`) and in `~/Applications`.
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

On the server, the conversation's file preparation sends any file over 32 MiB this way. After a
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
  one scheduler job of kind `node.wake` for that node. The job runs each open wait of that node,
  oldest first, through `conversations.Service` as a new turn of the owner, with the origin key
  `node-wait:<id>`, so a repeated run starts nothing twice. Before each turn it checks again, in
  the job's own transaction: the owner still owns the conversation and its account is enabled;
  the conversation's CLI slot is still placed on that node; the node still serves the
  conversation's workspace; and the wait hasn't expired. If any check fails, the wait ends with a
  reason and no turn starts.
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

## A longer grace for a lost tunnel

The node stops a turn after its tunnel has been lost for the grace period, 10 minutes today. In
user mode this becomes the node setting `cli.tunnel_grace`, in minutes from 1 to 30, with 10 as
the default. The upper bound is the turn's 30-minute deadline (`cliworker.DefaultTurnTimeout`),
since a grace longer than the turn means nothing. The node reports the value in `GET /health`
as `grace_seconds`, a new field that the server's strict health reader learns in the same slice.
The server's wait budget for an offline computer becomes the reported grace plus one minute,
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
5. wait until no turn runs, for at most 6 hours, then replace the program copy with a new file and
   a no-replace rename. On Windows the running `taskto.exe` is renamed to `taskto.exe.old` first,
   and the old copy is removed at the next start;
6. exit, so the service manager or the keeper starts the new program.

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

## Doctor

`taskto node doctor [--server <url>] [--json]` keeps its contract: it is read-only, prints one
fixed line per check with `ok`, `failed` or `not-checked`, holds no path, name, address or text
from a file, and exits with an error when a check fails. In user mode it checks:

| Check | Linux | macOS | Windows |
|---|---|---|---|
| install kind | user mode, and no protected install | the same | the same |
| not privileged | not root, no passwordless `sudo` or `doas` | the same | not elevated; UAC on and not silent |
| program | the copy exists, is the person's, and nobody else writes it | the same | the same, by owner and list |
| service | the unit equals the template, has no drop-in, and is enabled and active | the plist equals the template, is loaded and not disabled | the Run value equals the template, and the keeper runs |
| linger | on, or `linger off` (a warning line, not a failure) | — | — |
| state | private, the person's | the same | the same, `winsec` |
| credential | none (`not paired`), or a regular 0600 file of the person's | the same | the same, private list |
| tunnel | the last state from `status.json` | the same | the same |
| CLIs, Chrome, display | found and trusted | the same, no display | the same, no display |
| keep-awake | `systemd-inhibit` usable | `caffeinate` present | available |
| update | signed manifest reachable; `behind` or `current` | the same | the same |
| server | `/healthz` through the egress rules | the same | the same |

## What is weaker than the protected install

Said plainly, here and in the consent text:

1. **The credential is readable by every process of the person.** A command a CLI runs, once the
   person has allowed it, can read the file. So can anything else the person runs, and an
   injection the person lets through. With a copy, a program can connect as this computer from
   anywhere **while the real node is offline** (a healthy tunnel is never replaced). It can also
   stop the node, which is the same uid, and connect in its place. Either way it receives the
   turns the owner starts on that computer, including each turn's tools token. It can then call
   taskto's tools as the owner for those turns: it can read what the owner reads in the workspaces
   the computer serves, but the server still asks the owner before anything is changed. It never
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

**The mitigations:** removing the computer in Settings revokes the credential at once (the
tunnel ends within about a second, and a copy is then useless). Settings shows the last use (the
time and address). The credential is used only for the node's own routes under `/node/`. The
server gives a user-mode computer nothing more than a protected one. A notice tells the owner when
their computer connects from an address it hasn't used in 30 days ([decided](#decided-by-the-owner), 11).
The protected install stays available for people who want the boundary.

**What is not weaker:** everything the server enforces (the list at the top), and the CLI's own
confinement, which was never an OS boundary on a node (`local` mode's semantics, [What runs as
which user](paired-computers.md#what-runs-as-which-user)).

## What is kept out

These parts of the bridge we compared with are **not** brought in, and a test pins each one
where it is code:

- a new connection evicting the old one. The one-tunnel rule stands
  (`node_tunnel_busy`);
- arbitrary commands. The node's API has no "run this" route, and the server sends no command line;
- a SOCKS proxy guarded by a password. The home connection stays `CONNECT` over the tunnel, off
  by default, refusing private addresses;
- CDP on a loopback port. Chrome is driven only over its pipe;
- unsigned updates applied by themselves. Without signing, an update is only by hand, with the
  person's confirmation;
- an environment variable that opens the local network. `--allow-lan` is the computer's own
  setting in `node.json`, never an environment variable, and the node starts with an environment
  built from nothing in every service template.

## Slices

Each slice is one pull request of up to about 2000 lines of production code (tests, generated
files, translations and Markdown don't count). That is allowed with the `size-exception` label.
Each stands on `main` on its own, with its tests, on GitHub-hosted runners only: `ubuntu-latest`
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
| 1 | User-mode node core: `taskto node serve`, the in-process link, `taskto node pair` as the person, the install kind on the server | ~1600 | — (macOS CLI turns also need the open macOS CLI process-side PR) | A | Linux, macOS |
| 2 | Per-user service install and uninstall, and user-mode doctor (systemd `--user` with linger, `--no-service`, LaunchAgent) | ~1400 | 1 | B | Linux, macOS |
| 3 | Windows process side: jobs, the CLI helper, the held program, the environment, privilege checks (the Windows note's slices 3 and 4) | ~1400 | — | A | Windows |
| 4 | Windows user-mode node: state and credential with `winsec`, `serve`, the keeper `taskto-node.exe`, the Run entry, doctor, CLI turns end to end | ~1800 | 1, 3 | B | Windows |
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
  job folds into the node](#how-the-gates-job-folds-into-the-node). It also adds
  `userRecordLoader` (today's `readGateRecord` over the person's state directory with
  `os.Getuid`/`Getgid`), the status keeper writing into that directory, and the refusal when a
  protected install exists. `GateStatePath` becomes a parameter instead of a constant.
- `cmd/taskto`: `taskto node serve` and `taskto node pair` as the person (with `sudo`, `pair` is
  the protected path, as today). The node command files move from `_linux.go` to
  `//go:build linux || darwin`. On darwin, `DiscoverDisplay` returns an empty environment, and
  Chrome is also looked for in `~/Applications`.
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
  answering. The credential file is 0600, and a file with another mode, owner or a link is
  `unknown` and nothing is dialled. The credential's value is in no CLI's environment, argument or
  file in its working folder. `serve` refuses root and a passwordless `sudo`. `serve` and `pair`
  refuse when a protected install exists. A pair request without `install` stores `protected`. The
  consent text shows for `user` only.

### 2. Per-user service, install, uninstall, doctor

- `taskto node install`, `uninstall` and `doctor` as the person on Linux (`systemctl --user`,
  `loginctl enable-linger`, `--no-service`) and macOS (`launchctl bootstrap`, `kickstart`,
  `bootout` and `print-disabled` in `gui/<uid>`). Each one is a fixed template with a fixed
  argument list, run by absolute path from `/usr/bin` or `/bin`, and its output read with a closed
  parser.
- **Tests:** template bytes, steps run twice, an interrupted install finished, an uninstall that
  leaves the person's files without `--forget`, and doctor's lines for each cause. On
  `ubuntu-latest` a real `systemd --user` runs under `loginctl enable-linger runner`, with the
  service started, killed and restarted. On macOS (a developer's Mac, and the best-effort job when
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
- **Tests on `windows-latest`:** the in-process pair end to end as in slice 1 (pair, connect, a
  CLI turn with the fake CLIs, the revoke). The keeper restarts a killed node, and its exit ends
  the node's job. The Run value and the files are removed by uninstall. The runner's elevated token
  is refused, and a child started with a `LUA_TOKEN`-filtered token passes (the Windows note's
  harness).

### 5. The browser on Windows

The Windows note's slice 10 without the session-0 and supervisor parts: Chrome found, the pipe
handles, the profile under `winsec`, the job, and the filter's and guard's tests run on Windows
with a real Chrome.

### 6. Releases for nodes

- `release.yml`: a job after the tag that builds five archives (Linux and Windows on x64 and
  arm64, macOS on arm64; plus `taskto-node.exe`), writes `SHA256SUMS` and the manifest, signs it in a protected
  environment, and uploads the release assets and the two install scripts.
- `internal/nodes/update`: the fetch, the signature with two pinned keys, never a downgrade or a
  change of major version, the wait for no turn, and the replacement on each OS. `taskto node
  update` and the daily check (`updates` setting). Settings shows "behind".
- **Tests:** a fake release server (an `httptest` server and a test key) refusing a bad
  signature, an unsigned manifest, an older version, another major version, a `dev` build, a
  wrong hash and a redirect to another host. A good update replaces the program and the service
  starts it. The release workflow's dry run on a branch produces assets that the updater accepts.

### 7. Resumable uploads

The node's three upload routes, the `.partial` directory and its sweep, and the server's chunked
sender in file preparation with resume after a dropped tunnel. **Tests:** a transfer cut at
random offsets resumes to the right hash, a wrong hash is refused and deleted, an offset that
isn't the held one is a `409`, the cap holds, a name the names rules refuse is refused, and a
partial file is never visible in the files folder.

### 8. Connection events

`node_waits`, its routes, the wake job and its checks, and the notification. The notice of a new
address. Keeping awake on the three systems. `cli.tunnel_grace`, `grace_seconds` in `/health`,
and the server's wait budget. **Tests:** a wait runs once when the computer connects, and never
for another person, another node, a slot moved elsewhere, a workspace the node no longer serves,
or a disabled owner. An expired or cancelled wait starts nothing. A run repeated after a crash
starts no second turn. The inhibitor is held only while a turn runs and is released when the node
is killed. A reported grace above 30 minutes is refused by the health reader, and the wait budget
never passes the row's deadline.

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
   they mean the protected install (Linux today). One command name, the mode chosen by whether it
   runs as root.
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
