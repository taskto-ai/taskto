# Paired computers on macOS

> **Status: built (2026-12-17), with the owner's answers to its [questions](#decided-by-the-owner)
> (2026-12-15). Every slice is on `main`: `sudo taskto node install`, `update`, `uninstall`, `doctor`
> and `pair`, and the supervisor, gate and node the daemon starts, work on macOS 14 or later on Apple
> silicon. Developer ID signing and notarization are later; the text below is the design the code
> follows, and [What was built, and how it differs](#what-was-built-and-how-it-differs) lists where it
> does not.**

The only build is `darwin/arm64`: macOS 14 or later on Apple silicon. Intel Macs and older releases are
not supported.

[paired-computers.md](paired-computers.md) describes a paired computer and builds it on Linux with
systemd. [paired-computers-windows.md](paired-computers-windows.md) is the Windows port. This note is
the macOS port, and it is shorter than that one because macOS is Unix: sockets, modes, uids, `flock`,
`O_NOFOLLOW`, `openat` and process groups carry over, so most of the code moves from `*_linux.go` to a
shared build tag and stays as it is. Read the main note first; this one says only what changes. Where a
rule of the main note is not mentioned it holds as it is: the credential is never on the person's side,
the server enforces the owner's approvals, the filter stands in front of Chrome, replies from a node are
untrusted, and the root supervisor keeps the scope of [the 2026-11-29
decision](paired-computers.md#decided-by-the-owner) (no secret, starts the gate and the node, nothing
else).

## The design in short

- The **supervisor** is a launchd daemon in the `system` domain (`ai.taskto.node`), root, the
  counterpart of the systemd unit. The **gate** runs as a hidden role account (`_taskto-node`) that
  nobody can sign in to, started by the supervisor with a socketpair. State lives under
  `/Library/Application Support/taskto`, which is root's.
- The **node runs in the person's own graphical session**, as the person, and only while that session
  exists. The two things a paired Mac is for, the CLIs' logins (the macOS Keychain) and a Chrome that
  shows a window, exist only there. The supervisor starts it through launchd's own `gui/<uid>` domain, so
  the Keychain and the window server are the person's, and reads its process id from launchd, which is
  root's and cannot be forged by the person.
- The gate and the node talk over **a socket the gate listens on, which serves only the process launchd
  says is the node**: its process id and start time (`LOCAL_PEERPID`, `kern.proc`) and its uid
  (`LOCAL_PEERCRED`). macOS has no per-message `SCM_CREDENTIALS`, so the link is checked once, at accept,
  and the socket is not inherited by anything else ([Local IPC](#local-ipc)).
- The node is made **not attachable** by `PT_DENY_ATTACH` (measured: [spike results](#spike-results)) and
  by the hardened runtime without `get-task-allow`, which Apple documents as refusing a debugger with
  System Integrity Protection on (not measurable on a hosted runner, which has it off, so it is checked on
  a real Mac before slice 8 merges). Unlike Linux's Yama there is a short interval between `exec` and the
  `PT_DENY_ATTACH` call, and the node holds no secret in it. The supervisor starts only a binary whose code
  signature has the runtime flag and no `get-task-allow`.
- macOS has no `no_new_privs`, no `Pdeathsig` and no mount namespace. The gate's home is hidden with a
  sandbox profile, a dying node is noticed with `kqueue`, and the weaker parts are said plainly
  ([What is weaker](#what-is-weaker-than-on-linux)).

## Every Linux file and what macOS does with it

Classes: **A** moves unchanged, by renaming to `_unix.go` with `//go:build linux || darwin` (not plain
`unix`: the BSDs are not supported, and their `!linux` stubs must keep answering "needs Linux or macOS");
**A\*** moves, with the one named difference split into a few lines of `_linux.go` and `_darwin.go`;
**B** needs a darwin counterpart, the Linux file staying `_linux.go`; **C** does not apply, and the
entry says what replaces it. A `_linux_test.go` follows its file; the tests that need Linux itself (a
container, `/proc`, `killuid`) stay Linux, and the macOS counterparts are named in [the slices](#slices).
The counts are 45 files in `internal/nodes`, 6 in `cmd/taskto`, 6 in `internal/cliworker` and 2 in
`internal/browser`.

### `internal/nodes`

| File | Class | macOS mechanism |
|---|---|---|
| `account_witness_linux.go` | B | `statx` birth time, inode and Btrfs subvolume become `Stat_t.Birthtimespec`, the inode and `Statfs_t.Fsid`; the passwd lookup becomes the account's `GeneratedUID` read from Directory Services (a stable identity like Windows' SID, which the Linux witness had to approximate) |
| `display_linux.go` | C | none needed: the node is already in the person's session, which has a window server. A small `session_darwin.go` checks that `gui/<uid>` exists instead |
| `doctor_linux.go` | B | launchd, the signature, Directory Services ([Doctor](#doctor-state-and-logs)) |
| `gate_bootstrap_linux.go` | B | no namespaces, capabilities, `close_range` or `setresuid`: `setgroups`, `setgid`, `setuid`, descriptors above the socket closed by a loop, the ids read back from `kern.proc`, then the sandboxed exec ([Accounts](#accounts-and-dropping-privilege)) |
| `gate_credential_write_linux.go` | A\* | `Renameat2(RENAME_NOREPLACE)` becomes `renameatx_np(RENAME_EXCL)` (`unix.RenameatxNp`), the rest is `Linkat`, `Flock` and `Fstatat`; `fsync` becomes `F_FULLFSYNC` ([Files](#files-and-paths)) |
| `gate_entry_linux.go` | A\* | `SO_DOMAIN` does not exist: the family is the `SockaddrUnix` that `Getpeername` returns; the metadata path is a per-OS constant |
| `gate_filesystem_linux.go` | C | the mount namespace and the empty tmpfs over the person's home become a sandbox profile that denies reads under `/Users` and `/Volumes`, applied by `sandbox-exec` at exec ([Accounts](#accounts-and-dropping-privilege)) |
| `gate_identity_linux.go` | A | `Poll` and `Read` on a pipe |
| `gate_launch_linux.go` | A\* | as `gate_entry_linux.go` (`SO_DOMAIN`), and the program path |
| `gate_metadata_linux.go` | B | no `memfd` and no seals: the supervisor fills an anonymous pipe with the metadata (at most 4096 bytes, which a pipe holds) and closes its end; the gate reads it once into memory and checks `S_IFIFO` and the length |
| `gate_pair_linux.go` | A\* | `O_PATH` and `PIPEFS_MAGIC` become `F_GETFL` and `S_IFIFO` from `fstat` |
| `gate_record_linux.go` | A | no system call |
| `gate_runtime_linux.go` | B | `Getresuid` and `Getresgid`, `PR_GET_NO_NEW_PRIVS` and the socket-domain check: the saved ids come from `kern.proc` (`SysctlKinfoProc`), the no-new-privs check is dropped (C), the descriptor checks stay |
| `gate_serve_linux.go` | A | no system call |
| `gate_state_linux.go` | A\* | `O_PATH` becomes `O_RDONLY\|O_DIRECTORY\|O_NOFOLLOW`; `GateStatePath` is per OS |
| `gate_status_linux.go` | A | `openat`, `renameat`, `unlinkat`, `fstat` and `O_NOFOLLOW` all exist |
| `handoff_linux.go` | C | Yama does not exist; `CheckHandoffPolicy` on macOS checks the hardened runtime ([Node protection](#the-node-cannot-be-attached-to)) |
| `home_connect_mount_linux.go` | A | no system call |
| `home_peer_linux.go` | B | `SO_PEERCRED` becomes `LOCAL_PEERCRED` (`unix.GetsockoptXucred`) |
| `install_files_linux.go` | A\* | `/proc/self/fd/N` path forms are replaced by descriptor-relative calls; `fsyncFile` becomes `F_FULLFSYNC`; the root-owned ancestor check accepts `/Library` and the firmlinks of the data volume and resolves `/var` to `/private/var` first |
| `install_linux.go` | B | systemd, `/etc/passwd`, `/proc/self/exe`, Yama and the `/run` lock become the plist and `launchctl`, Directory Services, `os.Executable`, the signature check and a lock in the install directory; the terminal check uses `TIOCGETA` |
| `installer_accounts_linux.go` | B | `/etc/passwd` becomes `dscl` reads ([Accounts](#accounts-and-dropping-privilege)) |
| `installer_dirs_linux.go` | A | `mkdirat`, `fsync` |
| `installer_gate_state_linux.go` | A\* | the setgid bit is not used (BSD semantics give a new file its directory's group), so its check is per OS |
| `installer_setup_linux.go` | B | the person's lookup becomes `dscl` |
| `lifecycle_linux.go` | A | no system call |
| `node_browser_linux.go` | A | signals only |
| `node_child_linux.go` | B | `SO_PASSCRED`, `O_PATH` and the inherited-descriptor checks become the connect-and-identify handshake ([Local IPC](#local-ipc)) |
| `node_cli_linux.go` | A\* | the search directories (`/usr/bin`, `/usr/local/bin`) become the macOS ones (`/opt/homebrew/bin`, `~/.local/bin`), and a trusted CLI is owned by the person or root and closed to others (Homebrew's prefix is the person's on a Mac) |
| `node_launch_linux.go` | B | `Credential` in `SysProcAttr` works, but the node is started through launchd in the person's session ([Service and installation](#service-and-installation)); the program path is per OS |
| `node_privilege_linux.go` | A | `Geteuid`, `Getuid` |
| `node_ready_linux.go` | B | `PR_SET_DUMPABLE` and the `/proc/self/task` tracer scan become `PT_DENY_ATTACH`, the `csops` status of the node itself and `P_TRACED` from `kern.proc` |
| `pair_control_linux.go` | A\* | `SO_PEERCRED` becomes `LOCAL_PEERCRED`; `/run/taskto-node` becomes `/private/var/run/taskto-node`; the rest (`flock`, `lstat`, `O_NOFOLLOW`) is unchanged |
| `pair_lifecycle_linux.go` | A | no system call |
| `pair_relay_linux.go` | A | `Poll` on pipes |
| `peer_auth_linux.go` | B | `SCM_CREDENTIALS` with `SO_PASSCRED` does not exist; replaced by the accept-time check |
| `peer_frame_linux.go` | B | as above; the frame reader loses the per-message credential and keeps its length, deadline and rights checks (no `SCM_RIGHTS` is accepted) |
| `peer_stream_linux.go` | B | as above |
| `readiness_linux.go` | A | calls the node protection above |
| `supervise_loop_linux.go` | A | the doubling wait |
| `supervisor_entry_linux.go` | A | `Geteuid` |
| `supervisor_install_linux.go` | A | `linkat`, `unlinkat` and the metadata bytes |
| `supervisor_ipc_linux.go` | A\* | `SOCK_CLOEXEC` and `SO_PASSCRED` do not exist: `socketpair` under `syscall.ForkLock`, then `FD_CLOEXEC`; the supervisor-to-gate pair stays, and the peer is checked with `LOCAL_PEERCRED` (root) |
| `supervisor_metadata_linux.go` | A\* | `O_PATH` as above; the metadata path is per OS |
| `handoff_other.go`, `home_peer_other.go` (the `!linux` stubs) | A | their tag becomes `!linux && !darwin` |

### `cmd/taskto`

| File | Class | macOS mechanism |
|---|---|---|
| `gate_bootstrap_linux.go`, `gate_runtime_linux.go`, `node_browser_linux.go`, `node_cli_linux.go`, `node_installer_linux.go`, `node_settings_linux.go` | A | dispatch and flags only (signals, no system call of their own); they move with the `nodes` package |
| `gate_bootstrap_other.go`, `gate_runtime_other.go`, `node_installer_other.go` (`!linux` stubs) | A | `!linux && !darwin` (slice 15). `gate_bootstrap_unix.go`, `gate_protected_unix.go` and the Linux command tests (renamed `_unix_test.go`) are shared files with a `linux \|\| darwin` tag, with a small per-OS file for what differs (`gate_protected_linux.go`, `gate_protected_darwin.go`); the Linux account commands `internal-node-installer` and `internal-node-setup` stay Linux's, and a Mac is told to run `sudo taskto node install` |

### `internal/cliworker` and `internal/browser`

| File | Class | macOS mechanism |
|---|---|---|
| `cliworker/dup_linux.go` | A | already covered: `dup_other_unix.go` (`unix && !linux`) uses `Dup2` |
| `cliworker/heldprog_linux.go` | B | `O_PATH` and exec through `/proc/self/fd/N` do not exist, and macOS has no `fexecve`. The check (owned by the person or root, closed to others, a regular file) is done on a descriptor, and the program is then started by path with its device, inode and signature read again immediately before; a window the Linux code does not have, said in [What is weaker](#what-is-weaker-than-on-linux). Spike 3 may find a better way |
| `cliworker/isolation_linux.go` | C | the container worker's per-user isolation (`setuid` per user, `pidfd`, killing a uid): a node never isolates users, and a macOS `local` mode is one user. It stays Linux, and `isolation_other.go` stays |
| `cliworker/nnp_linux.go` | C | no `no_new_privs` on macOS (`nnp_other.go` is already a no-op); the refusals of root and passwordless `sudo` stay, and doctor says so |
| `cliworker/peer_linux.go` | B | `SO_PEERCRED` becomes `LOCAL_PEERCRED` |
| `cliworker/proc_linux.go` | B | `proc_darwin.go` exists (`kern.proc` start time, `kqueue` wait). `Pdeathsig` has no counterpart: the helper watches the node's pid with `EVFILT_PROC`/`NOTE_EXIT` and ends its process group, after checking `getppid()` once registered so a parent that died first is noticed |
| `browser/proc_linux.go` | C | no `Pdeathsig`: Chrome started with `--remote-debugging-pipe` exits when the pipe closes, which a test must show, and the node's record file and start sweep end one that outlived a killed node |
| `browser/procstart_linux.go` | A | `procstart_darwin.go` exists (the boot id is `kern.bootsessionuuid`, the start time comes from `kern.proc`) |

Everything outside these files that has a `!linux` stub (`internal/cliworker/*_other.go`) is already
correct on macOS and changes only where a slice above says so.

## What is weaker than on Linux

Said once here and again where it matters:

- No `no_new_privs`: a setuid program on the Mac (`sudo`, `su`) is not neutralised for the gate or a CLI.
  The gate's account is in no group, is in no sudoers rule (doctor checks), and has no shell; the node
  refuses root and passwordless `sudo` as on Linux.
- No per-message credential on the link: the peer is checked at accept, and the socket is not
  inherited. A process of the person's uid cannot take the node's end (no `task_for_pid`, no attach), but
  nothing re-proves it message by message.
- No parent-death signal: a node killed with `SIGKILL` leaves its CLI's helper to notice with `kqueue`,
  which is a short delay and, for a helper killed before it registered, a gap. So a macOS restart ends a
  turn `revoked` and never replays it, as the main note says.
- A held program cannot be started by descriptor (above), so the check and the exec are not one step.
- The gate's hidden home depends on `sandbox-exec`, which Apple has deprecated but not removed. The
  boundary is the account, not the profile (the profile is a second wall); doctor reports whether it was
  applied.

## Service and installation

**One launchd daemon.** `taskto node install`, run with `sudo` from a terminal like the Linux one (it
refuses without a terminal), writes `/Library/LaunchDaemons/ai.taskto.node.plist` (`root:wheel`, `0644`,
which launchd requires) and loads it with `launchctl bootstrap system <plist>`. The plist is generated
from a fixed template and holds: `Label` `ai.taskto.node`; `ProgramArguments` the installed program,
`node`, `supervise`; `RunAtLoad` and `KeepAlive` true; `ThrottleInterval` 10; `UserName` root;
`WorkingDirectory` `/var/empty`; `Umask` 63 (`077`); `AbandonProcessGroup` false, so stopping the
service ends the gate and any node child; `StandardOutPath` and `StandardErrorPath` the one log file.
No `EnvironmentVariables`, no `Sockets`, no `WatchPaths`. Doctor compares the file with the template
byte for byte, so a drop-in-like change is a failure. `launchctl bootout system/ai.taskto.node` stops
and unloads it; `launchctl kickstart -k` restarts it for an update.

**Not `SMAppService`.** Registering through the framework needs an app bundle and `cgo`. The plist route
shows the person the same "Background Items" notice on macOS 14 and later (the daemon appears under
System Settings, General, Login Items and Extensions), and the person can switch it off there. Doctor
reads `launchctl print-disabled system` and says `disabled-by-person` and not `failed`.

**Why not a LaunchAgent for everything.** A per-user agent would have no gate: the credential would
sit where the person's own uid can read it, which the main note forbids.

**The node in the person's session.** A second plist, `/Library/Application Support/taskto/node/ai.taskto.node.session.plist`
(`root:wheel`, `0644`), kept in the node's root-owned directory and not in `/Library/LaunchAgents`, which launchd
loads into every user who signs in (the node would then start for people who are not the recorded one, and an
uninstall would have to find it in every session), defines the node as an agent of the Aqua session, with `RunAtLoad` true (so loading it starts it, and nothing is ever kickstarted), no
`KeepAlive`, `LimitLoadToSessionType` `Aqua`, `ProgramArguments` the installed program, `node`,
`run`, and `EnvironmentVariables` that set `GOCOVERDIR`, `GODEBUG`, `GOGC`, `GOMAXPROCS`, `GOMEMLIMIT` and
`GOTRACEBACK` to nothing and `PATH` to `/usr/bin:/bin:/usr/sbin:/sbin`. The supervisor, as root, runs `launchctl bootstrap gui/<uid> <the installed plist>` for the recorded person when
`gui/<uid>` exists, which starts it, and `bootout` to stop it, and reads the node's pid from `launchctl print gui/<uid>/ai.taskto.node.session` (launchd
says it, and it is root's). The pid and its start time (`kern.proc`) are what it gives the gate, but only after the supervisor has
bound that pid to the installed program ([below](#binding-the-pid-to-the-installed-program)). This is
the mechanism launchd has for "a program as this person in this session", and it avoids having a root
process reach into the person's Mach bootstrap namespace. The person can `bootout` the job, which is a
denial of service the supervisor answers by starting it again, and can start the same program under
another label, which the gate refuses because its pid is not the one launchd gave the supervisor. The
node builds its environment from nothing: the plist overrides the six settings the Go runtime reads before any
code of the node runs (a `launchctl setenv GOGC off` of the person's would otherwise reach it), and
`taskto node run` clears the whole environment first thing and keeps only the fixed `PATH`, so nothing the
session holds reaches the node or what it starts (`DYLD_*` is ignored by the hardened runtime anyway).

**Binding the pid to the installed program.** launchd names the pid of whatever job holds the label, and
the person's uid can `bootout` the job and `bootstrap` its own plist under the same label in `gui/<uid>`, so
the label, the flags of the binary and a matching start time prove nothing about which program runs. The
supervisor therefore reads the facts from the kernel about that very pid, and hands the pid to the gate only
when all of them match what the install recorded:

- the executable's path from `proc_pidpath`, equal to the installed copy's path;
- the code directory hash of the running process (`csops(CS_OPS_CDHASH)` on the pid) equal to the cdhash
  `daemon.json` records for the installed copy and to the supervisor's own, which is a hash of the program's
  content, so a replacement cannot carry it without being the same program (`csops(CS_OPS_STATUS)` for the runtime
  flag stays, as an extra). The path's device and inode are not compared: two `lstat` calls of a pathname say nothing
  about the vnode the process runs, and the cdhash of the running process does;
- the arguments from `kern.procargs2`, exactly `node run`, and the job's own plist path from `launchctl print`,
  exactly `/Library/Application Support/taskto/node/ai.taskto.node.session.plist` (root's, `root:wheel`, `0644`;
  slice 10 reads this path, not one under `/Library/LaunchAgents`);
- the start time and the pid version (the audit token's) read before and after those reads are the same, and
  `launchctl print` read again afterwards still names the same pid and plist, so a pid that was reused between the
  job's answer and the kernel's was not taken for the node.

Before the node is started at all, any job of the same label, from whichever plist, is booted out of
`gui/<uid>`, and the installed plist is started by one `launchctl bootstrap gui/<uid> <the installed plist>` with no
`kickstart`: a `kickstart -k` of a job that the person replaced between the supervisor's look at its plist path and the
kick would run the person's program before the binding could refuse it. If that bootstrap finds the label loaded
(the person loaded a job of their own in the moment between the removal and the bootstrap), it fails, which is a
failed start: the job is booted out and the supervisor tries again later. A failed start, a start
that does not show the job running in time and a refused binding each boot the job out again, with up to three
tries and a check that it is gone, and the error says when it still is.

The same copy started with other arguments, or from a plist of the person's, fails the arguments and plist
checks. The check is repeated on every restart of the node, and the gate accepts only the identity (pid and
start time) the supervisor sent after it. The facts are read by pid and are not trusted from a file or a name.
That `csops` and `proc_pidpath` answer for another uid's pid from root, and that a same-label replacement is
refused, are tested in slice 10 and named in [Spikes](#spikes).

**Fallback** (the spike showed root can bootstrap into `gui/<uid>`, so this is not built unless something later breaks it): `launchctl asuser <uid>` runs a
root `taskto node enter`, which drops to the person (`setgid`, `setuid`, read back) and execs
`node run`; the pid is then the one the supervisor started, and the rest is unchanged. Slice 10 builds
one and keeps the other behind the same interface.

**While the person is signed in.** The supervisor polls `launchctl print gui/<uid>` every five seconds
(no framework needed), before each start and for as long as the pair runs. The node starts when the session exists
and the account witnesses are checked again, with a check that the supervisor was not stopped, after the gate's runtime
directory is made and the job of the label is removed and immediately before the bootstrap (an account replaced while the supervisor
waited for the sign-in, or while the start was prepared, is not started), and the node and the gate are both stopped when the session is gone (or
when three polls in a row cannot say). A locked
screen, a sleeping display and a session pushed to the background by fast user switching all keep
running; a sign-out ends the node. As on Windows, a node with no sign-in would have no Keychain logins
and no Chrome, so it is not built, and the web app says a turn ends when the person signs out.

**Keeping the Mac awake.** While a turn or a browser is running the node holds an idle-sleep assertion
with `/usr/bin/caffeinate -i -w <node pid>` (never the display), and releases it when none is.

**Install steps**, each safe to repeat, in the order of the [Linux install](paired-computers.md#install-and-uninstall-linux-systemd):

1. preflight, which changes nothing: macOS 14 or later on Apple silicon; refuse when an account or group named
   `_taskto-node`, a plist, a state directory or a loaded job of that label exists that no complete
   record describes; an installed Mac is told to run `taskto node update` or to uninstall;
2. write the intent record `/Library/Application Support/taskto/node/install.json` (root only, written
   and synced before anything else is made): a random install id, the account's name, the **chosen ids**
   (user and group, from the id search), **a `GeneratedUID` for each of the two records** (random,
   uppercase, the form Directory Services uses) and the phase `account`; then make the group and the
   user, each created with its saved `GeneratedUID` as its first write, then the install id in its
   `Comment`, then the other attributes; then check both and move the phase to `recorded`. **Recovery**
   of an install that stopped anywhere in that step: the next `install` and `uninstall` read the intent
   record and look the account up by the recorded name. A record is this install's own only when its
   `GeneratedUID` is the saved one; the `Comment` is a second check and never enough alone. A record
   of that name whose `GeneratedUID` is not the saved one is refused and never adopted or removed,
   whatever its `Comment`, ids or other attributes, except the one case below. `dscl` makes a record
   and sets its first attribute in two Directory Services calls, so a stop between them leaves a
   record that holds only what Directory Services sets on a bare create (`RecordName`, a
   `GeneratedUID` of its own, `RecordType`, `AppleMetaNodeLocation` and the native `record_daemon_version` (a number) and, for a user only, the native
   `accountPolicyData` (a property list that holds nothing but a `creationTime`, matched in its exact
   form), a closed list, each with the value it must have): the orphan of this install's own interrupted create. It is adopted (its
   `GeneratedUID` is saved to the intent record first, then the install goes on, or `uninstall`
   removes it by that value) only when the intent record exists, the name is the recorded one, the
   intent says this record's create was issued (see the creation state below) and, for the user, the
   group is already this install's own. A record of the name that is there before the create was
   issued, such as a bare group another tool made after an install stopped right after it saved the
   intent, is foreign whatever it holds: it is refused and kept by install and uninstall. A group with no user (stopped between the
   two creates) is completed the same way. No intent record with an account that has the name is a
   foreign account and is refused, as in preflight;
3. record the person's `GeneratedUID`, uid, home and the home's birth time and filesystem id, and the
   gate's, in `accounts.json` (written with no replace);
4. copy the running program (the file the install itself runs) to
   `/Library/Application Support/taskto/node/libexec/taskto`, root-owned, `0755`, every ancestor
   root-owned and closed; check its signature; strip the quarantine attribute if present; verify
   `get-task-allow` is absent and the runtime flag is set (re-sign the copy ad hoc with
   `codesign --force --options runtime -s -` when the release was not signed, [the signing
   decision](#decided-by-the-owner)), and sync the signed copy to disk before its SHA-256 is recorded or it
   is published, so a power loss never leaves a recorded hash for bytes that were not written;
5. prepare the gate's state directory, exclude it from Time Machine and Spotlight ([Files](#files-and-paths));
6. write the two plists and load the daemon; the supervisor starts the gate and, when the person's session
   exists, the node.

`taskto node update` replaces the copy by rename and rewrites each service file whose template changed: it first
records the new hashes with the old ones as `prior_services`, then replaces a file only when it has the recorded or the
prior hash, so an update stopped between the two finishes on its retry, and `prior_services` is cleared only when the
update is recorded done. It then runs `launchctl kickstart -k` on the daemon (a `bootout` and a `bootstrap` instead
when the daemon's plist changed, since a kickstart keeps the plist launchd loaded) and then, for
the recorded person, `bootout` of `ai.taskto.node.session` when `gui/<uid>` exists (a node
that runs a turn is stopped as on a restart: the turn ends `revoked`, [the main note's restart
rule](paired-computers.md)), and refuses a downgrade, as on Linux. The update never starts the node: the new
supervisor refuses to start one while the record says an update is unfinished, so the update clears `updating`
and then waits until the supervisor has started the node, bound it and handed it to the gate. The wait has one
elapsed bound of 90 seconds, which is a deadline that every `launchctl` probe and every sleep gets what is left of, so a
probe that stalls cannot hold it longer. Success needs, on two checks in a row, that the daemon and the session
job each run the new cdhash, the session job from the installed plist with the arguments `node run`, **and** that the
supervisor's readiness record (`ready.json` in the node's directory, below) names that cdhash, the pids of the two
jobs' processes, and the same start time and pid version for each, read from the kernel now. It does not return
success before that, and a failure puts `updating` back. A person with no session gets the new program at their next sign-in, because the plist names the
installed path. As a rule that holds in between, the gate accepts a node only when its cdhash is the installed copy's, so an old node
cannot pair with a new gate; it is closed and the supervisor restarts it. A failed verification stops the
stack and alerts, as on Linux. `taskto node uninstall` boots out both jobs, removes the plists, the gate state and the
account only if its `GeneratedUID` is the recorded one, and the copy, in that order; every step is safe
to run twice.

Built in slice 9 (`internal/nodes/daemon_darwin.go` and the files beside it; the commands are wired by
slice 15):

- **Records.** `install.json` and `accounts.json` are slice 6's. The install adds `daemon.json` (root's,
  `0600`, strict form): a random install id, the phase (`files`, then `loaded`), the label, the person's
  login and uid, the version and the cdhash of the installed copy, the cdhash an unfinished update was
  moving to, the SHA-256 of each file the install wrote (the two plists and the rotation entry) and of
  the program copy (`program`, with `updating_program` for the copy a run is about to put in place; the
  second is saved before the copy is published, and the next run makes it the first when the file is that
  one). A file of those names that is there and whose hash is not recorded is somebody else's: a run of
  the install or the update refuses it (`errUnrecorded`) and never replaces it, the uninstall never
  removes it, and a file whose hash is recorded may be replaced. A new file is published by a
  no-replace rename (`renameatx_np` with `RENAME_EXCL`), so one that appeared after the check is
  refused too. For
  each of five paths the install makes, `supervisor.json`, the gate's state directory, the log, the
  control directory and the gate's runtime directory `/private/var/run/taskto-gate`, the record holds a state that is saved, and synced, **before** the path can be made:
  `creating` (`metadata`, `state_dir`, `log`) or, for the control directory, which launchd's loading of
  the daemon plist may create, and the gate's runtime directory, which the supervisor makes when it first starts a node, `expected` (`control`, `gate_runtime`); `made` follows when the install saw it made
  (the runtime directory stays `expected`). A
  path whose state is `creating` or `expected` is checked for what it must be (a regular file of root's
  with one link, or a directory of root's, and for the gate's state also the gate's own range of
  uids; never a link) and then claimed by the next run of the install, or removed by the uninstall; a path
  that is there with no state, at the start or when its step comes, is somebody else's: the install
  refuses it (`errUnrecorded`) and the uninstall never removes it. It records only type and owner, not
  device and inode, because the point is to find what an interrupted run made, not to prove it is the same
  object. The record is saved, in the phase `files`, before anything else is made, and the hashes before
  the files they name. A second lock, `.daemon.lock`, is held for the whole of an install, update or
  uninstall (the accounts keep their own `.lock`), so a second one is refused (`errInstallBusy`).
- **What an install refuses.** Not root or not a terminal, a Mac that is not macOS 14 or later on Apple
  silicon, System Integrity Protection off (before anything is made), an account with a user-mode node, a
  Background Item that `launchctl print-disabled system` lists as disabled, a record in the phase `loaded`
  (`errAlreadyInstalled`), and, with no record, any plist, rotation entry, program copy or state directory
  of the node's names or a loaded job of its label (`errUnrecorded`, which also covers `supervisor.json`, the log, the control directory and the gate's runtime directory), and it makes
  nothing of its own before it refuses. An install that stopped at any step is run again to the end.
- **The closed runners.** `launchctl` takes only `print`, `print-disabled`, `bootstrap`, `bootout` and
  `kickstart`; `codesign` only `--verify --strict`, `-d --verbose=4`, `-d --entitlements :-` and
  `--force --options runtime --identifier ai.taskto.node -s -`, each with one absolute path last; both run
  with a fixed environment, a timeout and a 64 KiB output limit. The identifier is fixed so that the same
  program signed twice has the same cdhash, and "already this program" can be told.
- **The program being installed.** The installer copies the file it is running, so it opens that file
  (`openProtectedRunningProgram`) only when it cannot be replaced by anyone but root while it is copied:
  the resolved path and every directory above it are root's and closed to the group and others by mode
  and by access list, the file is root's and closed the same way, the file opened is the file the path
  names (device and inode) and the file the process started from (taken at start), else the install
  refuses and says to run it from a location only root can write. Every access list is read with the
  `getattrlist` reader the CLI worker uses (`cliworker.PathWritableByACL`); an entry that allows write,
  append, add_file, add_subdirectory, delete, delete_child, writeattr, writeextattr, writesecurity or
  chown, or a list that cannot be read, refuses (deny and inherit-only entries do not). The same reader
  is applied to every directory `ensureRootDirectory` checks, to the install directories as they are
  opened and to the program copy.
- **The copy.** Written to a staging name in the root-owned `libexec` directory, checked and re-signed ad
  hoc with the runtime flag when it has none (or has `get-task-allow`, or no valid signature), stripped of
  the quarantine attribute, renamed to the installed name (with no replacement when nothing is there, over
  a file only when its hash is recorded), and checked again by cdhash. The install
  loads the daemon only and waits until `launchctl print` shows it running and the running process's
  cdhash (`csops`) is the copy's; the node in the session is started by the supervisor (slice 10), and
  the plist for it is written, in the node's directory, not loaded, and the person's session is the only
  one it is ever bootstrapped into (`launchctl bootstrap gui/<recorded uid> <path>`).
- **The readiness record.** `ready.json` (root's, `0600`, strict form, replaced atomically) is written by the
  supervisor, in the node's directory, only after it has bound the node and the gate has been handed it: the cdhash
  of the installed copy, the node's pid, start time and pid version, and the supervisor's own (the daemon's). The
  supervisor removes it before it stops the node, when the pair ends for any reason and when it starts a run, and the
  uninstall removes it with the other records (`ownedRecordNames`), so the node's directory can be removed. A record
  whose processes are gone, or are other processes with the same pid, is not readiness; the update and "already this
  one" read it only together with the checks of the two jobs.
- **Update** (`Update`) clears the installer's staging files, refuses a downgrade by release number (a
  build that is not a release number is let through), stages and checks the new copy. When the new copy
  is the recorded one it says "already this one" only after it has checked the installed file's cdhash
  and that the daemon, and the node in the session when `gui/<uid>` exists, run that cdhash and the readiness
  record names them (the same check the wait uses); otherwise it
  goes on as for a new program. It records the new cdhash as `updating`, renames it into place,
  restarts the daemon (`kickstart -k`, or `bootstrap` when an earlier failed update left it unloaded) and
  then, when `gui/<uid>` of the recorded person exists, boots out the session node. As slice 9 built it the update
  then bootstrapped and kickstarted the node itself and returned success when both jobs' running processes had
  the new cdhash; the paragraph below is what slice 10 left of that, and success now also needs the supervisor's readiness record. In "already this one" the daemon's
  is read first, then the session domain and the node's job are probed, and the daemon's is read again
  after both probes, before "already this one" is said (a job that stopped in between is a failure; so is a
  daemon that exits while the session is probed). Slice 10 changed the order: the update restarts the daemon,
  boots the node's job out, checks the daemon, clears `updating`, and then waits for the supervisor to start and
  bind the node ([above](#install-steps)). A failure of the restart, of any check after the rename (the program is
  then under the installed name but not verified) or of that wait is an error that stops both jobs, daemon first, and
  waits for its process to be gone (and says when it could not confirm both are no longer loaded), puts `updating`
  back, and running the update again finishes it. A
  `launchctl print` answers "absent" only with status 112 (no such domain) or 113 (no such service);
  an over-long listing is "present", and any other failure, a time-out included, is an error, so an
  update cannot finish while the state of a job is not known.
  The update checks the session job's plist path and arguments as well as its cdhash; the full binding of
  [above](#binding-the-pid-to-the-installed-program) is the supervisor's.
- **Uninstall** reads the daemon's process identity (pid, start time and pid version) before it boots the daemon
  out (the supervisor, which would start the node again) and waits for positive evidence that that process exited:
  its pid is gone, or the pid now has another start time or pid version. A failure to read the identity is an error, and
  so is a probe that cannot say (a code-signing probe's failure is not evidence). Then the node in the session (and checks that neither is still
  loaded), removes each file of the install only when its hash is the recorded one (a changed file is
  `errServiceChanged` and stays), the log only when the record says the install made it, and its
  rotations (`<log>.0.bz2` and so on) only when the record says the log was `made` and the rotation
  entry is there with the recorded hash (the entry is removed last, so a run that stopped goes on the
  same way; an install refuses to create the log while any `<log>.N.bz2` is there, so every archive an uninstall removes came from the install's own rotation), then the gate's state, the control directory and the gate's runtime directory (with its lock and
  socket, so a reinstall with another gate uid does not meet a lock of the old one) only when the record says
  the install made or expected them (and they are directories of root's or of the gate's account, not links), then
  the accounts, which check first, through `directoryAccounts.beforeRemoval`, that no file of the gate's
  uid is left in the state directory, then the copy of the program only when the record holds its hash
  (otherwise `errProgramChanged`, and the file stays), and last `supervisor.json` when the record says the
  install made it, the install records and the node's directory. Every installer staging file
  (`.taskto-staging-…`, the one name every installer temporary file in the node's directory and in the
  service directories has, removed after a type and owner check) is cleared first, before any record is
  read, and at the start of an install and of an update as well. A staging name that has a second link
  is removed only when that other link is `supervisor.json`, `daemon.json` or one of the three service
  files (the leftover of a publish that was interrupted between its two steps; the publish itself is a
  no-replace rename now, so it leaves one name), and the final name is kept. A file in the node's directory that the install did not make keeps that directory, so
  the uninstall ends with `errNodeDirLeft` and the marker of a protected install stays, rather than
  saying it removed everything. Every step is safe to run twice, and an uninstall with no `daemon.json`
  removes only what the account records name.
- **Log.** `/Library/Logs/taskto-node.log` (root, `0600`) with an `/etc/newsyslog.d/<label>.conf` entry
  (5 files of 1000 KiB, bzip2). launchd keeps its descriptor on the file it opened, so a rotated log
  would be written to until the daemon restarts. The supervisor (slice 10) therefore opens the log itself
  (`O_NOFOLLOW` and `O_NONBLOCK`, so a FIFO reaches the type check and never blocks the open; a regular
  root-owned file with one link) and puts it on its standard output and error, and looks at the log's device
  and inode once a second and opens it again when they changed or the file is gone. The entry carries the `N`
  flag and no pid file, so newsyslog signals nothing: a pid file that went stale could point it at an unrelated
  process, and the supervisor has no signal handler for rotation.
- **Tests.** `TestPrivileged…` in `daemon_privileged_darwin_test.go` run the real thing on the hosted
  VM with labels, plists, logs, rotation entries and directories named `taskto-ci-…`, two built fake node
  programs (`internal/nodes/testdata/fakenode`, linked with different `main.build` strings so they have
  different cdhashes), and the runner as the person; the leftovers script lists and boots out
  `taskto-ci-` jobs of the system domain and of the runner's session as well. They also stop an install
  right after it made each of its four paths, and run it again or uninstall it, and check that a path
  that appeared after the first record is refused and kept, that staging files are cleared (also the second
  name of a published record), that a program or service file with no recorded hash is refused by a second
  try of the install and left by the uninstall, that rotated logs of a run that never wrote the rotation
  entry are kept, that a published root file is one name when the run stops right after the publish, and
  that the session plist is not in `/Library/LaunchAgents`.

## Accounts and dropping privilege

**The hidden role account** is made with `dscl` (not `sysadminctl`, which makes login accounts with home
directories and a password prompt). As root, for a name `_taskto-node`:

`dscl . -create /Users/_taskto-node`, with `UniqueID`, `PrimaryGroupID` (the same number as the user's),
`UserShell /usr/bin/false`, `NFSHomeDirectory /var/empty`, `RealName`, `IsHidden 1`, `Password '*'`,
`Comment` the install id; and `dscl . -create /Groups/_taskto-node` with `PrimaryGroupID`. It is added
to no group, `admin` and `staff` included (the system still lists it in `everyone`, `localaccounts` and
`_lpoperator` by nesting, which doctor expects and nothing else). The leading underscore is macOS's convention for role
accounts.

- **Id range.** The **last** free number from 399 down to 300 (changed by the spike: Apple's own
  accounts already use 300 to 308 on macOS 15 and 26 and grow upward with each release), the same for the
  user and the group, and refused when none is free. `IsHidden` keeps the account off the login window and
  out of Users & Groups.
- **Reading, not writing, after the install.** Every later check reads with `dscl -plist . -read`, one
  attribute per call, by absolute path, with a fixed argument vector, no shell and `LC_ALL=C`
  (`internal/nodes/dscl_darwin.go`). The plain text form joins the values of an attribute that holds
  several with spaces on one line (a `NFSHomeDirectory` of `/Users/alice` and `backup` reads as
  `/Users/alice backup`), so the property list is read instead: a single `dict` with the one key
  asked for (`dsAttrTypeStandard:` plus the name, or `dsAttrTypeNative:IsHidden` for `IsHidden`,
  which is how `dscl` stores it) and an `array` of `string`s, parsed with the standard library's
  `encoding/xml` and no property list library. An attribute the record has not set is an empty
  `dict`. A read that wants one value (every attribute of the gate's records, the person's id, group,
  home and `GeneratedUID`, the `GeneratedUID` of a record) refuses an array of more than one
  string; only the existence check, which reads `RecordName`, accepts several (a record may have
  aliases). Anything else is refused: a repeated or other key, a non-string value, an empty value or
  array, a control character, a comment, text outside the elements, a second root, more than 64
  values and more than 64 KiB. A missing record is the command's exit status 56. The program never
  runs a shell.
- **The id** is chosen from the numbers of `dscl . -list /Users UniqueID` and `/Groups
  PrimaryGroupID` together, because the user and the group share one number and the groups already
  hold some of the top of the range (macOS 15 has groups at 395 to 399): the last number from 399
  down to 300 that neither list holds. The chosen number is written to `install.json` before anything
  else is made, so it can go stale across a crash or while another provisioner works. It is checked
  again against every user and group other than the gate's own (by name) before **either record is
  created**, before each id attribute is written and, last, after both records were verified and
  immediately before success is reported and the witness is written, and a holder is an error
  (`errIDTaken`), never a silent change: a retry that finds its number taken refuses before it makes
  anything new. Only when no record of either name exists yet is a stale number picked again and
  recorded again.
- **The records** of an install are `install.json` (the intent: a random install id, the name, the
  user's and group's id, the phase `account`, the two `GeneratedUID`s as they are recorded and each
  record's creation state, the group's first; in the phase `recorded`, when everything was made and checked, both; written with no
  replace, then replaced atomically each time one is added) and `accounts.json` (the witness, which
  gains the person's `GeneratedUID`, uid and home and the gate's `GeneratedUID`).
  - **Creation state.** The intent holds a state for each record, and a `GeneratedUID` that matches
    counts as ownership **only in the state `created`**:
    - none, until its create is about to be issued; a record that exists in this state is never ours;
    - `creating`, saved and synced immediately before the `dscl . -create <path> GeneratedUID <uuid>`
      is run, so a record that exists in this state may be the orphan of that very create or a
      foreign record whose `GeneratedUID` the create overwrote; a matching `GeneratedUID` proves
      nothing yet;
    - `created`, saved and synced right after the whole-record bare check passes (the closed set of
      a bare create and our `GeneratedUID`), and **before any further write to the record or any
      deletion of it**. An adopted bare orphan has its `GeneratedUID` and `created` saved together in
      one intent write;
    - `foreign`, saved when that check fails.

    While a record's state is `creating`, **install (a retry) and uninstall each run the whole-record
    bare check first**: a pass saves `created` and goes on; a fail saves `foreign` and refuses; a
    read error, or an answer too large or not well formed, refuses and changes nothing (the state
    stays `creating`, and so does the check at the next try, even when saving `foreign` failed); only
    a well-formed answer that is not a bare create saves `foreign`. When the record is absent while
    its state is `creating`, a new `GeneratedUID` is saved before the create is issued again, since a
    foreign record that our earlier create overwrote may have been renamed and still hold the old one. A record in the state `foreign` is refused and never
    deleted by a retry or by `uninstall`, even when it carries our `GeneratedUID`. An intent with any
    record `foreign` makes **install refuse** (`errForeignAccount`, run `uninstall` first), even when
    the clashing name is gone, because a renamed record keeps the `GeneratedUID` our create gave it.
    `uninstall` refuses while a `foreign` record's name is still there; once it is gone (removed or
    renamed) it never touches that record, replaces that record's `GeneratedUID` in the intent with a
    new one and clears its state (saved before anything else is deleted), removes what is ours and
    the intent, and a fresh install chooses new `GeneratedUID`s. A phase `recorded` intent has both
    states `created`.
  - **Order.** The two `GeneratedUID`s are chosen and saved in `install.json` (synced) before any
    `dscl` write. For each record (the group, then the user) the first write is the create with the
    saved `GeneratedUID` (`dscl . -create <path> GeneratedUID <uuid>`), then the install id in the
    `Comment`, then the rest. A record is the install's own when its `GeneratedUID` is the one
    saved and its state is `created`. A record of the name with another `GeneratedUID` is foreign (another provisioner may have
    made it, with a `GroupMembership` and no `Comment`, or with a copy of ours) and is refused and
    kept, in the phase `recorded` as `errAccountReplaced`; uninstall refuses it too. The one
    exception is the bare orphan of the step above. A reinstall of the phase `recorded` decides for
    **both** records, before it writes anything or changes the intent, whether each is missing or
    replaced; either is `errAccountReplaced` and nothing is repaired, re-numbered or re-saved.
  - **Recovery.** A retry reads the identity of each record (its `GeneratedUID`, `Comment` and every
    attribute the install sets) in **one** `dscl -plist -read` call, so a replacement between two
    reads cannot mix them, and refuses (`errAccountReplaced` in the phase `recorded`,
    `errForeignAccount` before it), before it writes anything, when one differs; then it completes
    what is missing, attribute by attribute, each write bracketed by a read of the record's
    `GeneratedUID` (before and after), and checks the whole of both records at the end, before the
    phase becomes `recorded`.
  - **Lock.** Install and uninstall each hold an exclusive, non-blocking `flock` on `.lock` in the
    root-owned state directory for the whole operation, so a second one is refused
    (`errInstallBusy`) and an uninstall can never erase the intent of an install that is running.
    The lock file is opened read-write with `O_NOFOLLOW` and refused unless it is a regular,
    root-owned `0600` file with one link. The descriptor is passed to every `dscl` child
    (`ExtraFiles`), and a `flock` belongs to the open file description, so it is held until the last
    child exits as well: an installer that dies while `dscl` is still writing does not free the lock
    for another install to race that child. Every `dscl` output is read through a 64 KiB limit; a
    child that writes more is killed and its answer refused.
  - Only names that start `_taskto-` are ever touched (`_taskto-ci-` in the tests).
- **Removal** reads the `GeneratedUID` of the user and of the group and refuses, changing nothing, when
  either is not the recorded one (a record counts as ours only in the `created` state; one still
  `creating` is first settled by the whole-record check, as above), then
  deletes the user and then the group, each after a read of its own `GeneratedUID` made right before
  its delete, and checks that each is gone (`dscl -delete` of a record that is already gone answers
  status 185, not 56, so a failed delete is followed by a read: absent is fine, present returns the
  delete's error, a failed read is an error); it checks that no
  file of the uid is left in the gate's state directory (it removes that first).
- **The window `dscl` leaves.** `dscl` has no compare-and-set: every write and delete is by name, so
  between the read that proves a record ours and the write or delete that follows, a root process
  that deleted our record and made another of the name would have the write or delete land on the
  replacement. The install narrows the window and does not close it: it reads the `GeneratedUID`
  immediately before each delete and before and after each attribute write, deletes the user and the
  group each right after its own check, and verifies after the fact that what it wrote is the
  recorded record, stopping and reporting `errAccountReplaced` when it is not (the replacement is not
  deleted, and an attribute that already landed on it is left as it is, not guessed at). Another
  root process racing the installer is outside the threat model, which is about processes of the
  person and the program's own mistakes; the lock, the order and these checks remove those. **What
  stays:** a root process that deliberately races our reserved name between our interrupted bare
  create and the retry can leave a bare record of its own that the retry takes for the orphan (it
  holds nothing a bare create does not, so it is indistinguishable from ours); it is adopted and then
  removed like ours. Nothing it holds beyond a bare create is ever adopted, and nothing is adopted as
  an orphan before the intent says its create was issued. The same race at the create itself:
  `dscl -create` of an existing record only sets the attribute, so a record another tool makes after
  our absence check receives our `GeneratedUID` in place of its own. The install therefore reads the
  whole record in one `dscl -plist -read` right after its create and requires the closed set of a
  bare create with our `GeneratedUID`; anything else (a `GroupMembership`, another `Comment`, an id
  the install did not write, or any other attribute) makes it save the record as `foreign` in the
  intent, change nothing more and report `errNameClash`, which tells the person to resolve the clash
  and run `taskto node uninstall` and install again. The other tool's own `GeneratedUID` is lost to
  that overwrite and is not restored. If that read fails, or the process stops before it, or saving
  `foreign` fails, the state stays `creating` and the next install or uninstall runs the same check
  before it trusts the `GeneratedUID` (see the creation state), so a record our create overwrote is
  never claimed, completed or deleted because it now carries our value. **What stays:** a foreign
  record that holds nothing a bare create does not cannot be told from ours and is claimed.
- **The first run of `dscl` may prompt.** macOS 14 and later can ask the person to let their terminal
  administer the computer. The install says so in one line before it runs. A hosted runner showed no
  prompt, but it has no person and no consent database, so this stays open until a real Mac runs it.

**Dropping to the gate.** The Linux bootstrap's steps, with what macOS has: open and check the person's
home descriptor, `setgroups([])`, `setgid`, `setuid` (macOS `setuid` as root sets real, effective and
saved), read the ids back from `kern.proc` (real, effective, saved, groups: nothing left), try `seteuid(0)`
and require it to fail, mark every descriptor above the socket `FD_CLOEXEC`, found by listing the descriptors the process
actually has open (`proc_info` `PROC_PIDLISTFDS`; a loop to the descriptor limit misses a descriptor above a
lowered limit, which Darwin keeps) and verified by listing them again just before the exec, **except** the metadata reservation (closed after its read) and the two pairing pipes
(`gatePairRequestFD`, `gatePairReplyFD`), which are checked (`F_GETFL` access mode, `S_IFIFO`) and left
open across the exec, as on Linux (`gate_pair_linux.go`; the gate sets `FD_CLOEXEC` again when it claims them), and exec through `/usr/bin/sandbox-exec` with a profile that denies reads and writes under
`/Users` and `/Volumes` and the person's home (a world-writable directory there is no drop box) (the Linux code's hidden home), the credential directory excepted; every path in the
profile is a resolved one (`/private/tmp`, not `/tmp`: a profile naming the link denies nothing). The gate keeps
no capability to check, so that step is dropped, and `no_new_privs` is not available (C).
Built in slice 7: macOS keeps the effective group as the first entry of the group list, so after
`setgroups([])` then `setgid` the list is exactly the gate's group, and "nothing left" means that one
entry. The account witness (`verifyAccountsOnHome`) is not part of this slice: it needs the `dscl`
reads of slice 6 and is wired by slice 10.

## The node cannot be attached to

Linux needs `PR_SET_DUMPABLE` plus Yama and a scan for tracers, because a process can be attached in the
interval before it protects itself. On macOS the kernel decides at `exec` for the hardened runtime, but
the part measured to work is `PT_DENY_ATTACH`, which the node calls itself, so a same-uid process might
attach in the interval before it. What closes the interval is the hardened runtime, which was measured to
refuse a same-uid debugger from the start **with SIP on** ([Spike results](#spike-results)); with SIP off
that is not measured, so **install, doctor and the supervisor refuse a Mac with SIP off** (`csrutil status`
read by absolute path, closed parser; [Decided by the owner](#decided-by-the-owner), pending the owner's
answer). `P_TRACED` says only that a trace is in progress now, and a read after a detach shows nothing of an earlier
attach, so it is a current-state check and not a record of the interval:

- the program is signed with the hardened runtime (`CS_RUNTIME`) and **without**
  `com.apple.security.get-task-allow`, so `task_for_pid` is refused to the same uid for a process that
  was never debuggable, and `DYLD_*` and injected libraries are ignored;
- the node calls `ptrace(PT_DENY_ATTACH)` as its first act;
- before it reports ready, the node reads its own code-signing status with `csops(CS_OPS_STATUS)` and
  refuses to run without `CS_RUNTIME` or with `CS_GET_TASK_ALLOW`, and reads `P_TRACED` from its own
  `kern.proc` entry (a trace in progress now is refused; an earlier one is not detectable, which is why SIP on is required);
- the supervisor starts a node only from the installed copy and checks the same flags from the
  outside before it gives the gate the node's pid.

`task_for_pid` needs root, as the main note says. Root can still read anything, and the main note's
[threat model](paired-computers.md#threat-model) does not claim otherwise. Where the binary cannot
carry the runtime flag, doctor says so and the node does not start.

## Local IPC

- **Supervisor to gate.** The supervisor makes a `socketpair`, gives the gate one end, and, as on Linux,
  keeps the metadata off the filesystem (the pipe above). The gate reads `LOCAL_PEERCRED` once: root.
  `LOCAL_PEERCRED` on a socketpair reports the creator (root) for both ends, as BSD does (measured), so
  this check proves who made the pair and the inherited descriptor is the proof of the peer.
- **Gate to node.** The supervisor makes `/private/var/run/taskto-gate` before it starts the node job (every
  directory above it is checked as below, it is opened without following a link at any component and made, chowned,
  and set to `0755` through the descriptor, and its access list is checked: owned by `_taskto-node`, never a link), so
  the node never meets it half made, and the gate creates
  `gate.sock` in it and listens on it. The socket's mode is `0666`:
  who may connect is decided by the gate and not by the file. For each accepted connection it reads
  `LOCAL_PEERCRED` (uid must be the person's) and `LOCAL_PEERPID`, then compares the pid, its start
  time (`kern.proc`) and its pid version (the audit token's) with the ones the supervisor gave it from launchd, then reads `LOCAL_PEERPID` a
  second time, which must give the same pid (the call fails with `ENOTCONN` once the peer has closed, so a
  pid that exited and was reused in between cannot pass), and closes the connection at once
  when they differ, with no byte read. It serves the first match and closes the listener. A process of the
  same uid that connects first, or floods the socket, is closed in the time it takes to read two
  numbers; the node retries until its deadline. The node's own descriptor is `FD_CLOEXEC` and is never
  passed to a child.
- **Ancestors of the gate directory.** Every directory above `/private/var/run/taskto-gate` must be root's,
  closed to others by its mode bits and by its access list: an ancestor whose ACL has an allow entry for
  write, add_file, add_subdirectory, delete_child, writeattr, writeextattr, writesecurity or chown, or whose
  ACL cannot be read, is refused (read with the same `getattrlist` reader the CLI worker uses).
- **The node's side** (`node_child_darwin.go`) inherits nothing: launchd starts it with no descriptor
  but the standard three, so it makes its own connection, after its protection (`PT_DENY_ATTACH`, the
  privilege check) and within the handshake timeout, retrying every 50 ms while the gate is not yet
  listening (no directory, no socket, a refused connection, a peer that closed). It does not take the gate's
  uid from the directory, the socket or the peer, because `/private/var/run` is `root:daemon` `0775`: a process
  of the `daemon` group can make that directory and a listener first, and then the directory, the socket,
  `LOCAL_PEERCRED` and the audit token would all name the same wrong uid. The uid is **pinned** from what only
  root can change, the system's own user database, once per connect: the uid of the account `_taskto-node` read
  from the local directory node (`dscl . -read /Users/_taskto-node UniqueID`, absolute path, `LC_ALL=C`, one
  exactly formed line) with its group list (`id -G _taskto-node`). It is refused unless it is in the gate range
  (300 to 399), is not root and is not the node's own uid; an account that is not found, or an answer that is
  not that exact form, is a refusal at once. The lookup is an injectable function (`nodeGateDial.gate`), so the
  install record's recorded ids (slice 6) or the supervisor's handoff (slice 9) can replace it, and the range
  is checked on whatever it returns. Every attempt checks that the path has no link and no ancestor that
  anything but root can change (an ancestor that `wheel` or `daemon` may write is accepted only when the pinned
  gate account is in no group of an ancestor it can write; being accepted is not trust, the pinned uid is), that the
  directory is a directory **owned by the pinned uid**, mode `0755`, and that `gate.sock` is a socket of that
  same owner; any other result is a refusal at once, not a retry. After connecting it makes its descriptor
  `FD_CLOEXEC` (and reads the flag back), then requires `LOCAL_PEERCRED` and `LOCAL_PEERTOKEN` to name the
  directory's owner, a pid that is not its own and whose start time exists, and the same pid on a second
  `LOCAL_PEERPID` read; it writes no byte before that. The handshake is the compatibility frames both
  ways and one acknowledgement byte from the node (the Linux per-message credential bytes have no
  counterpart), refusing a frame with a descriptor or with data after it (every read holds `syscall.ForkLock` for read across its `recvmsg` and the `FD_CLOEXEC` and close of each descriptor that arrived, because macOS has no `MSG_CMSG_CLOEXEC` and a CLI forked in between would inherit it); then the node sweeps what an
  earlier run left, reads the pairing pin frame and serves, as on Linux (`serveHandshaken`). One entry per
  process claims the link.
- **The pairing control socket** (`pair_control_linux.go`) keeps its rule, a root-owned `0700`
  directory of its own, `/private/var/run/taskto-node`, **never the gate's directory** (the two rules
  conflict: the gate's must be gate-owned and the control directory root's), and a peer check, with
  `LOCAL_PEERCRED` and the `/private/var/run` path (the `/var` link is resolved before
  the "no link on the path" check, so that check is not weakened).
- **The home connection's Unix socket** (`home_listen_unix.go`) is unchanged; its peer check is
  `home_peer_darwin.go`.

## Files and paths

| What | Linux | macOS |
|---|---|---|
| installed program | `/usr/local/libexec/taskto/taskto` | `/Library/Application Support/taskto/node/libexec/taskto` |
| the supervisor's metadata, records | `/etc/taskto/node/` | `/Library/Application Support/taskto/node/` |
| gate state (credential) | `/var/lib/taskto/node-gate` | `/Library/Application Support/taskto/node-gate.noindex` (gate-owned, `0700`) |
| pairing control socket directory | `/run/taskto-node` | `/private/var/run/taskto-node` (root, `0700`) |
| gate-to-node socket directory | in the socketpair (no path) | `/private/var/run/taskto-gate` (gate, `0755`) |
| log | `journalctl -u taskto-node` | `/Library/Logs/taskto-node.log` (root, `0600`; rotated by an `/etc/newsyslog.d/` entry the install writes) |
| the person's node state | `~/.local/state/taskto/node` | `~/Library/Application Support/taskto/node` |
| the node's Chrome profile | under the node state | under the node state |

**Why `/Library`.** It is root's on every Mac, and the "every ancestor root-owned" rule holds there without exceptions. Homebrew on Apple silicon lives in `/opt/homebrew`, which is the person's, so the installed program never goes near it.

**Atomic writes.** `fsync` on macOS does not reach the disk: the directory and file syncs become
`fcntl(F_FULLFSYNC)`. The no-replace rename becomes `renameatx_np` with `RENAME_EXCL`. `O_PATH`, `openat2`
and `RESOLVE_*` do not exist: the code already opens each component with `openat` and `O_NOFOLLOW`,
which is what stays, and the path resolver first resolves `/var`, `/tmp` and `/etc` (links into
`/private`) in the expected prefix only.

**The gate's state is protected by** its account (`0700`, owned by `_taskto-node`), FileVault when the
person has it on (the install notes whether it is, and does not require it), and two exclusions that
macOS needs and Linux does not: Time Machine and Spotlight. The install sets the Time Machine exclusion
(the `com.apple.metadata:com_apple_backup_excludeItem` attribute, as `tmutil addexclusion` does), so the
credential does not leave the Mac on a backup disk that other people can read. Spotlight is kept out by
the directory's name: it ends in `.noindex`, which current macOS honours for a folder (a
`.metadata_never_index` file inside it is ignored since macOS 10.14). Doctor checks the attribute and the
name. System Integrity Protection does not cover `/Library/Application Support`,
and the design does not rely on it. The macOS Keychain is not used for the credential: as the main note
says, a per-user store is no boundary against that user.

## The agent browser

There is no display to discover: the node is in the person's session, so Chrome shows a window there, and
`display_linux.go`'s cookie and socket checks have nothing to do. The node finds Chrome in
`/Applications/Google Chrome.app` and `~/Applications` (a signed application with Google's team id, checked
with `codesign`), keeps the dedicated profile, starts it with `--remote-debugging-pipe` on descriptors 3 and
4 (the same flag) and keeps the filter, the guard and the four network flags. Chrome's own sandbox needs
nothing the node must grant. The person may be asked by macOS for permission the first time Chrome
touches the screen or microphone, which a browser turn does not do. Where there is no session (a headless
test), the testing browser runs headless as on Linux.

*Built as* (slice 14): `internal/browser/chrome_signature_darwin.go`. Every Chrome the node finds or starts
(`trustedChrome`, so the search, the `--chrome` setting and the launch itself) must be the main executable of
an `.app` bundle that `/usr/bin/codesign --verify --deep` accepts against the requirement `anchor apple generic
and certificate leaf[subject.OU] = "EQHXZ8M8AV"` (Google's team id), run with an empty environment, from `/`
and within 30 seconds; anything else, a Chromium build or a script in the search path included, is refused with
the closed detail `not_signed`, which the browser panel translates. The session check is `browser.AquaSession`
(`launchctl managername` says `Aqua`), the orphan sweep is `DesktopHost.StopLeftovers` with the process start
read through `kern.proc`, and the profile and the private folders live in the node's state directory, as on
Linux. The tests that start the real Chrome (`desktop_real_darwin_test.go`, `node_kill_real_darwin_test.go`)
run when `TASKTO_MACOS_BROWSER_IT=1`, which the macOS workflow sets after making sure the runner has Google
Chrome: the private-address refusals through a real Chrome behind the filter and the guard, Chrome ending
when its DevTools pipe closes, and Chrome's whole group ending when a node killed with `SIGKILL` leaves it.

## The CLIs

The CLIs are the same programs. The login is in the person's Keychain on macOS (the main note's open
question 4 keeps its default: a node signs in once in its own config directory), and a node in the person's
session can use it. Reading `~/Documents`, `~/Desktop` and `~/Downloads` is gated by the person's
privacy settings (TCC); the prompt names the responsible program, so the first turn that reads such a
folder asks the person once, and a program re-signed ad hoc at each update asks again ([the signing decision](#decided-by-the-owner)). `taskto node doctor` says which folders a node may read and never
tries to.

The replay rule's platform value is `darwin`: a restart ends a turn `revoked`, never `lost`, so nothing
is replayed (the main note's [lost-turn rule](paired-computers.md) requires `linux` for a replay).

## Doctor, state and logs

`taskto node doctor` keeps the Linux checks' names where the idea is the same, with the macOS test:

| Check | macOS |
|---|---|
| `platform` | macOS 14 or later on `arm64` (`kern.osproductversion`, `hw.optional.arm64`), launchd is process 1 |
| `service` | `launchctl print system/ai.taskto.node` shows it running, with the installed program's path |
| `unit` | the plist equals the template; owner `root:wheel`, `0644`, no link on the path; no other loaded job runs the same program |
| `background-items` | `launchctl print-disabled system` does not list the label as disabled |
| `program` | the installed copy is the recorded one (its cdhash and its SHA-256 are `daemon.json`'s, not the running doctor's: the install re-signs its copy, so the original binary has another cdhash); a valid signature with the runtime flag and no `get-task-allow`; root's, exactly mode `0755`; ancestors root-owned and closed; no quarantine attribute |
| `accounts` | the gate's `dscl` record matches the record: `GeneratedUID`, ids in range, hidden, no shell, no group but the three nested ones, not in a sudoers rule (`sudo -l -U`); the person's matches too |
| `gate-state` | the directory and the credential are the gate's, `0700` and `0600`, not links; excluded from Time Machine and Spotlight |
| `session` | `gui/<uid>` exists; the node job is loaded and has a pid launchd gave |
| `sandbox` | the gate's profile was applied (the gate says so over its pipe), or `not-applied` |
| `server` | as on Linux |
| `tunnel` | as on Linux |

A doctor without root says `needs-admin` for the root-only checks and never `ok`. It reads logs only from
the one file above, and writes fixed codes, never a path or a name.

Built in slice 11 (`internal/nodes/doctor_darwin.go`, `doctor_report_darwin.go`; `nodes.Doctor`, wired to
the command by slice 15):

- **The checks** are the table's, in this order: `platform`, `sip` (the owner's rule, read like the
  install does), `records` (`daemon.json`, `install.json`, `supervisor.json` and `accounts.json` all
  present, a finished install with no update under way, agreeing, and each recorded digest (the program's, both
  plists' and the rotation entry's) equal to the file on disk), `service`, `unit`, `background-items`, `program`, `accounts`,
  `gate-state`, `log`, `session`, `sandbox`, `server` and `tunnel`. `records`, `service`, `unit`,
  `background-items`, `program`, `accounts`, `gate-state` and `session` are root-only; every check that needs the
  records is `not-checked` when `records` fails.
- **Results** are `ok`, `failed`, `needs-admin`, `not-checked` and `disabled-by-person` (the daemon is
  switched off in Login Items and Extensions; it is not a failure). Every line is a fixed sentence per
  check; no line holds a path, a name or an error's text. `--json` gives one code and result per check.
- **`program`** judges the installed copy against the record, never against the doctor's own executable:
  its cdhash equals `daemon.json`'s `cdhash`, its SHA-256 equals `program`, its signature verifies with the
  runtime flag and no `get-task-allow`, and its whole mode is exactly `0755` (a setuid, setgid or sticky bit
  fails, in the doctor and in install's and update's own check of the copy).
- **`unit`** compares both plists with the template byte for byte (owner, group, mode, no link, and no
  access-list entry that grants write, `PathWritableByACL`), refuses a session plist in `/Library/LaunchAgents`, and fails when a process
  other than the daemon's, the node's and their descendants (or the doctor itself) runs the installed program
  (`kern.proc.all`, `kern.procargs2`), or when a plist in `/Library/LaunchDaemons`, `/Library/LaunchAgents` or
  the person's `~/Library/LaunchAgents` has the installed program as its effective executable, which finds a
  job that is loaded but not running. Each plist is read through `plutil -convert xml1 -o -` (so a binary plist
  is read too) and parsed as XML, and the executable is `Program`, else the first of `ProgramArguments`, compared
  after resolving links; a path written with a character reference is found, and a plist that only
  names the program as a data argument is not. A plist that cannot be read or parsed, or is over 32 KiB, fails.
- **`accounts`** runs the install's own whole-record check on the gate's user and group, reads the groups
  with `id -Gn` (only the three nested ones, the sharepoint group macOS nests every local account in, and
  the account's own), reads `sudo -n -l -U` for a rule, and compares the person's record with the witness.
- **`service`, `session`, `gate-state` and `log`.** `service` also needs the installed copy's cdhash to be the
  recorded one. `session` needs the loaded job to be the installed one: its `path` the session plist in the
  node's directory (not a job of the same label from a plist of the person's), its `program` the installed
  program and its `arguments` exactly the program, `node` and `run`, besides the process's cdhash being the recorded one. `gate-state` and `log` refuse any access-list entry that allows something (`ls -lde`), since
  a `0600` file with a read entry is not private. `launchctl print-disabled system` is read once per
  run, and a daemon switched off in Login Items and Extensions makes `background-items`, `service` and
  `session` all say `disabled-by-person`, even when the daemon runs and even when nobody is signed in. A
  listing that is not complete (no `disabled services = {` header, no closing `}`, a line that is not an
  entry, a state that is not `enabled`, `disabled`, `true` or `false`, the label with two states) is
  unknown: `background-items` fails, and `service` and `session` judge the daemon on their own facts.
- **`sudo -n -l -U`** is the plan's read of the account's sudo rules. sudo may write its own log or audit
  record for the query; it changes no setting, and the doctor runs it only as root.
- **Not as the table says.** A gate with no credential yet is `not-checked` (pairing is not an install
  fault). `sandbox` is `not-checked` until the supervisor records whether the gate's profile was applied
  (slice 10 owns that fact); with a record it is `ok` or `failed`. `tunnel` is `not-checked`, as on Linux,
  and the JSON report has no `status` object, because the gate's status file is read by slice 10's code.
- **Tests.** The unprivileged tests change one thing of a good fixture at a time and expect the check to
  fail; the privileged tests (`doctor_privileged_darwin_test.go`) make each cause on a real install (a changed
  plist, a plist with a write entry, a setuid program, a quarantined copy, an account in the `admin` group, a
  sudoers rule, the Time Machine exclusion removed, a fake `print-disabled`, a stray process, a session plist in
  `/Library/LaunchAgents`, a stopped node and daemon, a readable log) and render the report for each: the expected
  fixed line appears once, every other check has its expected line, and no path or name leaks. The doctor
  runs from the original build, which the install re-signed, not from the installed copy.

## Risks

- **Gatekeeper and quarantine.** A downloaded binary carries a quarantine attribute, and a program run by
  launchd from it can be refused. The install strips the attribute from its own copy. A release signed
  with a Developer ID and notarized avoids the prompt for the file the person downloads
  ([the signing decision](#decided-by-the-owner)).
- **TCC and Background Items change between macOS releases.** The doctor's tests are against the
  macOS the runner has; the floor is 14 and anything older is refused.
- **`launchctl` is a text interface.** The parts used (`print`, `print-disabled`, `bootstrap`, `bootout`,
  `kickstart`) are the supported ones, read through a closed parser, and a failure to parse is a doctor
  failure, never a pass.
- **A root supervisor on a laptop** is the main note's decision, unchanged.

## Decided by the owner

The owner answered the questions of the first draft on 2026-12-15.

- **Signing.** The release is signed ad hoc with the hardened runtime for now (the Go linker signs arm64
  binaries and the release workflow adds the flag), and the install re-signs its copy when the flag is
  missing. TCC may ask again after an update. Developer ID and notarization come later, as a change to
  slice 15 only.
- **Sleep.** An idle-sleep assertion only while a turn or the browser runs, never the display.
- **Platform.** macOS 14 or later, Apple silicon only. `darwin/arm64` is the only build; Intel is not
  supported and no slice builds or tests it.
- **A node while nobody is signed in.** No: it runs only while the person's session exists.
- **The gate's sandbox profile.** Applied, with doctor reporting when it could not be.
- **The role account's ids.** ~~The first free number in 300 to 399.~~ Changed after the spike: the last free
  number from 399 down to 300, because Apple's own accounts already fill 300 to 308 and grow upward.
- **The node's start.** A LaunchAgent in `gui/<uid>` that the supervisor starts; `launchctl asuser` only
  if spike 1 requires it.
- **Managed Macs** whose profile forbids new accounts or Background Items are not supported; doctor says
  which. A configuration profile that pre-approves the daemon is not built.
- **Uninstall** leaves the node's state under `~/Library` and names it in the output.

- **System Integrity Protection is required** (owner, 2026-12-16). The hardened runtime's refusal of a
  same-uid debugger is measured only with SIP on, so install, doctor and the supervisor refuse a Mac with
  SIP off and say why. The tests that need a Mac with SIP off (every privileged job on a hosted runner)
  read it through an interface that a test replaces; there is no flag or setting for a person to turn the
  requirement off, and the end-to-end job of slice 15 runs the real check against a fake `csrutil` reply.
- **CI stays on free hosted Apple silicon** (owner, 2026-12-17). Hosted arm64 runners are sometimes given
  to no job for hours. The macOS jobs stay there anyway: not on a paid larger runner, not on Intel, and
  never on a machine of our own. Since 2026-12-18 (owner) they run on `macos-26`, the newer of the two
  hosted arm64 images, after `macos-15` gave no runner to three runs of main in a row. The release's
  `node-darwin` job runs on the same image, so a release made during such a gap waits for a runner. CI macOS limits the queue instead: a newer
  push to a pull request or to main cancels the older run, and its last job,
  `.github/scripts/macos-runner-report.sh`, names each job GitHub gave no runner in the run's summary and
  as a warning, so such a run isn't read as a failed test. A job that ran and failed still fails it.
  Since 2026-12-28 (owner) a pull request runs them only when it touches code they cover: the packages
  they test and those a paired computer's program is made of. A push to main starts them for any Go
  change, so a break through a shared package shows there, in that run or in a later one that replaced it.

## Spikes

Before the slices that depend on them, as a short note appended to this one (not a merged pull request of
code). Each was to run on a real Mac, then on a hosted runner. They ran on hosted runners only, with
[the results below](#spike-results); what a hosted runner cannot show is listed there and still needs one
run on a real Mac.

1. **launchd and sockets.** Can root `bootstrap` and `kickstart` a job in `gui/<uid>` and read its pid;
   does a process there reach the Keychain and a window; what does `LOCAL_PEERCRED` and `LOCAL_PEERPID`
   report on a socketpair and on a connected socket; does `launchctl asuser` keep the pid; do `csops(CS_OPS_CDHASH)`, `proc_pidpath` and `kern.procargs2` answer from root for a
   pid of another uid, and is a same-label replacement in `gui/<uid>` refused by them. Decides
   slices 4, 5 and 10.
2. **`dscl` and consent.** Does making an account with `dscl` prompt on 14 and 15; does a hidden
   account with `UserShell /usr/bin/false` run a launchd-started process; does `sandbox-exec` with the
   profile start the gate. Decides slices 6 and 7.
3. **Programs and signatures.** Does `csops` through a raw syscall report `CS_RUNTIME` for the node itself;
   does a hardened-runtime process refuse `task_for_pid` and `lldb -p` from the same uid; is there a
   `/dev/fd/N` exec that works for a Mach-O file. Decides slices 8 and 12.

## Spike results

Run on 2026-12-15 with throwaway probes on GitHub-hosted runners (a branch and a draft pull request,
closed without merging). Environment: `macos-15-intel`, macOS 15.8.3 (24H241), image `macos15
20261207.0896.2`, and `macos-26-intel`, macOS 26.7.3 (25G342), image `macos26 20261208.0923.1`; both
x86_64, user `runner` (uid 501, admin, passwordless `sudo`), **System Integrity Protection disabled**,
Gatekeeper on. Every other result below is the same on the two images unless said.

- **No Apple silicon and no macOS 14.** `macos-14` (arm64) is "not supported" by GitHub any more, and the
  `macos-15` and `macos-26` arm64 jobs were never given a runner in six attempts over three hours (queued
  15 minutes, then cancelled for capacity). So nothing here ran on `arm64` or on 14. The mechanisms are
  the same system calls on both architectures, with two exceptions that need arm64: the Go linker's own
  ad-hoc signature (it signs only arm64, so on x86_64 `csops` showed an unsigned binary) and the
  architecture check. **Impact:** slice 2's CI job must be one of `macos-15` or `macos-26` (arm64) and may
  wait in a queue for capacity; the plan says no slice tests Intel and that decision is unchanged, but
  `macos-15-intel` and `macos-26-intel` are the images that were available and are what a stopgap for
  the privileged tests would use, which is the owner's call. The floor of 14 is unverified.

| Mechanism | Result | What it changes in the design |
|---|---|---|
| Root `bootstrap` + `kickstart` of a job into `gui/<uid>` | **confirmed.** The runner has an Aqua session (`loginwindow`, `WindowServer`, console owner `runner`, `gui/501` of type `login`). Root loaded a plist from `/Library/LaunchAgents` into it, the job ran as uid 501 with `managername` `Aqua` and the person's `login.keychain-db` as its default keychain | none; the `launchctl asuser` fallback is not needed. Reading a secret from the Keychain and opening a window were not tried |
| Pid from `launchctl print gui/<uid>/<label>` | **confirmed.** One `pid = N` line, equal to the pid the job wrote for itself, with `state = running` | the closed parser reads that line; `launchctl print` also lists `state = active` and `name` lines, so the key is matched at the start of a line only |
| `launchctl asuser <uid>` | **confirmed, with a caveat.** The command keeps the pid it starts and puts it in the Aqua session, but still as **root** (uid 0) | the fallback must drop to the person itself, as the plan says (`setgid`, `setuid`, read back); it is not a way to get the person's uid |
| `LOCAL_PEERCRED` on a socketpair | **confirmed.** `unix.GetsockoptXucred(fd, 0, 1)` works. Both ends report the **creator's** uid and groups (root's when root made the pair) | as the plan's first guess: the gate reads root, which proves who made the pair, and the descriptor handoff is the real proof |
| `LOCAL_PEERCRED` on a connected socket | **confirmed.** The accepted side reports the connector's uid, the connecting side the listener's, in every combination of root and the person | none |
| `LOCAL_PEERPID` | **works, with a condition.** Level 0, option 2, via `unix.GetsockoptInt`. On a socketpair both ends report the creator's pid. On a connected socket each side reports the other's pid, but the accepted side gets `ENOTCONN` once the peer has closed (the credential still reads) | **changes slice 4.** The gate reads the pid twice around the start-time check and fails closed on `ENOTCONN`; a client that connects and closes at once is refused, which is the wanted result. Slice 4's tests add that case |
| `dscl . -create` of a hidden role account, as root, non-interactive | **confirmed.** Under `sudo` with no terminal it took 1 to 3 seconds and showed no prompt. `UserShell /usr/bin/false`, `IsHidden 1`, `Password '*'` and `NFSHomeDirectory /var/empty` read back as set | the consent prompt is **not checkable** on a runner (no person, no consent database): it stays a risk, and the install keeps its one-line warning |
| Ids 300 to 399 | **refuted as written.** Apple's accounts occupy 300 to 304, 306 and 307 on macOS 15 and 300 to 308 on 26 (one more each release) | **changes a decision of the owner's** ("the first free number in 300 to 399"): the install takes the **last** free number from 399 down, so a later macOS release does not claim the number the account holds. [Accounts](#accounts-and-dropping-privilege) and slice 6 say so |
| Account properties and groups | **confirmed, two corrections.** `IsHidden` reads back as `dsAttrTypeNative:IsHidden: 1`. `id` shows the account in `everyone` (12), `localaccounts` (61) and `_lpoperator` (100) though it was added to no group (`dseditgroup -o checkmember` agrees: nesting). `sudo -l -U` says it may not run sudo | the parser accepts the `dsAttrTypeNative:` key, and doctor's "no group" means "none but those three" |
| Delete cleanly, `GeneratedUID` readable | **confirmed.** `GeneratedUID` read before the delete; user and group deleted with `dscl -delete` (exit 0), `id` and `dscl -read` then report no such record, and a search by that `GeneratedUID` finds nothing | none |
| A launchd daemon run as the hidden account | **confirmed.** A `system` daemon with `UserName` set to it ran `/usr/bin/id` as that uid | none |
| `sandbox-exec` with a small profile | **confirmed on 15 and 26, no deprecation output.** A `file-read*` deny on a subpath made `cat` fail with `Operation not permitted`; a deny on `/Users` made `ls /Users` fail; the account dropped by `sudo -u` then `sandbox-exec` ran under the profile. A profile that names `/tmp` denied **nothing** (the path is a link to `/private/tmp`) | **changes slice 7:** profile paths are resolved before they are written. A process under a profile cannot exec a setuid program (`sudo` got `EPERM`), which helps. Stacking a second profile failed on 15 and worked on 26, so the design does not rely on either |
| `csops` through a raw syscall | **confirmed.** `syscall.Syscall6(169, pid, 0, &status, 4, 0, 0)` returns the flags of the caller and of another pid. A binary signed with `codesign -s - -o runtime` shows `CS_RUNTIME` (0x10000), plus `CS_VALID` and `CS_SIGNED`; adding the `get-task-allow` entitlement adds 0x4. `codesign -d` shows `flags=0x10002(adhoc,runtime)` | none. The status word has no ad-hoc bit; read `CS_RUNTIME` and `CS_GET_TASK_ALLOW` only. The unsigned-to-signed default of the Go linker is arm64-only and **not checked** |
| `ptrace(PT_DENY_ATTACH)` from Go | **confirmed.** `syscall.Syscall6(26, 31, 0, 0, 0, 0, 0)` returned success. After it `lldb -p` as the same uid failed with `attach failed: lost connection`, while the same `lldb` attached to the same program without the call. A `ptrace` attach by the same uid or by root made the attacher itself die with `SIGSEGV` | `PT_DENY_ATTACH` stays the measured control |
| Hardened runtime without `get-task-allow` refusing a same-uid debugger | **confirmed on a Mac with SIP on** (Apple silicon, macOS 27.3, SIP enabled, Developer Mode off), and **not checkable on a hosted runner** (SIP is off there, and `lldb` attached to a hardened program). On the Mac, `lldb -p` as the same uid against a Go program signed `codesign -s - -o runtime` was refused at once (`Not allowed to attach to process`). Against the same program with only the linker's ad-hoc signature, the attach did not fail but waited for an administrator's authorization, which a script cannot give and a person might. | The runtime flag stays required: with SIP on it closes the attach from the person's own processes without any prompt the person could be tricked into approving. `PT_DENY_ATTACH` stays as well, for the interval before the check. The hosted job still cannot prove this, so slice 8 tests the flag's presence there and this result stands for the refusal |
| Exec from a held descriptor | **refuted.** `execve("/dev/fd/N")` on a descriptor of a Mach-O file (0755 and 0444) and of a script gives `EACCES`, though `stat` calls it a regular file, and `libsystem_kernel` has no `fexecve` | the alternative is the plan's: check on the descriptor (`fstat`, owner, mode), exec by path from a root-owned closed directory, and read device, inode and signature again right before. The window stays for a CLI in a person-owned directory (Homebrew), as [What is weaker](#what-is-weaker-than-on-linux) says |

## Slices

Each is one pull request, standing on `main` on its
own, with a macOS build that still says "needs Linux" for every `taskto node` command until the last slice.
CI runs on GitHub-hosted runners only. The Linux job adds `GOOS=darwin GOARCH=arm64 go build ./...` and
`GOOS=darwin GOARCH=arm64 go vet ./...` (no cgo is used) in slice 1, so a macOS build break is caught before any macOS
job exists. `macos-latest` (Apple silicon, so the same architecture as the only build) is a hosted VM with passwordless `sudo`; it is reset after every run, so the
privileged tests create their own accounts with a `_taskto-ci-` prefix and remove them in a cleanup
(and in an `if: always()` step), and a test that needs a graphical session first asserts whether the runner
has one and fails, never skips, when it is not what the test says it is.

1. **Move the portable code to shared tags.** The A and A\* files of the table, renamed from `_linux.go`
   to `_unix.go` with `//go:build linux || darwin`; their `_linux_test.go` follow; the per-OS pieces split
   out (`platform_linux.go`, `platform_darwin.go`: the paths, `O_PATH`, the socket-domain check, a stub
   for each B symbol that returns one fixed error so the package builds on macOS); `!linux` stubs become
   `!linux && !darwin` in `nodes`, `cliworker` and `browser` (not in `cmd/taskto`). **No behaviour change.**
   Tested by the existing Linux tests, unchanged and green, plus the darwin `build` and `vet` on the Linux
   job and a test that every stubbed macOS symbol returns the same fixed error. About 300 lines of new
   production code; the rest is renames. Depends on nothing.
2. **A macOS CI job.** `macos-15` or `macos-26` (arm64; `macos-14` is gone and arm64 capacity was missing for
   hours in the spike, so the job tolerates a long queue): build, vet and `go test` for `internal/nodes`, `internal/cliworker`,
   `internal/browser`, `internal/lockfile` and `internal/privcheck` as the runner's own user, and fixes for
   the moved tests that assumed Linux (`/proc`, a path, a tmpfs). Tested by the job. About 150 lines. Depends on 1.
3. **Darwin file primitives and paths.** `F_FULLFSYNC`, `renameatx_np`, the ancestor check with the
   `/private` links, the per-OS path constants, the birth-time and filesystem-id half of the account
   witness, the Time Machine exclusion (Spotlight is kept out by the `.noindex` name of the directory, made in slice 9). Tested in the macOS job on APFS: a link in an
   ancestor, a hard link, a rename onto an existing name, a crash between write and rename (the
   interrupted-write tests the Linux code has), the exclusion attribute set and read back. About 450 lines.
   Depends on 1.
4. **Peer identity and the link, the listening side.** `LOCAL_PEERCRED` and `LOCAL_PEERPID` helpers
   (`home_peer_darwin.go`, `cliworker/peer_darwin.go`), the gate's listener, the accept check against pid,
   start time and uid, the frame reader without per-message credentials, the supervisor's socketpair.
   Tested in the macOS job with a second process of the same uid as the attacker: it connects and is
   closed with no byte read, floods the socket and cannot starve the real peer, a client that connects and
   closes at once is refused on `ENOTCONN`, and the right peer is served; the wrong pid, a reused pid with another start time and a wrong uid (as root, via a created
   account) are refused. About 700 lines. Depends on 1 and spike 1.
5. **The node's side of the link and the pairing control socket.** `node_child_darwin.go` (connect with
   retry, no inherited descriptor, `FD_CLOEXEC`), `pair_control` peer check and path. Tested as slice 4,
   plus a full gate and node handshake in one process tree, and a CLI child that cannot use the node's
   descriptor. About 500 lines. Depends on 4.
6. **Accounts through Directory Services.** The `dscl` runner and its closed parser, the account made and
   removed by `GeneratedUID`, the id-range search, the person's lookup, the intent record and
   `accounts.json`, the witness's `GeneratedUID`. Tested in the privileged job against the real
   directory: make, a name clash with a foreign account refused, a repeat, a crash between the two
   `dscl` creates, **a stop after a record is made bare and before anything else is written, then an install that adopts it and an uninstall that removes it**, a bare record that is there before its create was issued refused and kept, a record another tool makes between the absence check and our create refused, marked and never deleted, a same-named account with another `GeneratedUID` (whatever its comment or ids, or with no comment at all) refused and kept, a lock that a `dscl` child outlives, an install and an uninstall that refuse while the other holds the lock, a reinstall that compares both `GeneratedUID`s and finds a missing recorded account before it writes, an id that went stale, removal that refuses an account whose `GeneratedUID` differs, the id taken from the top of
   300 to 399, the output parser against fixtures with hostile values and with the `dsAttrTypeNative:` key. About 650 lines. Depends on 3 and spike 2.
7. **Dropping to the gate.** `gate_bootstrap_darwin.go`, `gate_runtime_darwin.go`, the pipe for the
   metadata, the descriptor loop, the id check through `kern.proc`, the sandbox profile and its exec.
   Tested in the privileged job as root with a created account: the ids are the gate's after the drop,
   `seteuid(0)` fails, no descriptor above the socket is left except the two pairing pipes, which a pairing request and reply cross, and a fourth pipe or a socket in their place is refused, the profile denies a read of a file in a
   created "home" (named by its resolved path), and the gate refuses a non-pipe metadata descriptor. About 600 lines. Depends on 1, 3.
8. **Node protection.** `ProtectNodeForHandoff` and `CheckHandoffPolicy` for macOS: `PT_DENY_ATTACH`,
   `csops`, `P_TRACED`, and the supervisor's check from the outside. Tested in the macOS job: a build
   signed with the runtime flag passes; an ad-hoc build without the flag, and one with `get-task-allow`,
   are refused; a second process of the same uid cannot attach to the node after `PT_DENY_ATTACH`. That
   a hardened-runtime program refuses a same-uid debugger **with SIP on** was checked once on a real Mac
   ([Spike results](#spike-results)); a hosted runner cannot. About 450 lines. Depends on 1 and the spike results. Can be built in parallel with 4 to 7.
9. **The daemon: install, update, uninstall.** The plist templates, `launchctl` through a closed runner,
   the copy of the program and its signature checks, the install records, the steps and their repeats.
   Tested in the privileged job, end to end on the hosted VM: install, the daemon is running, a second
   install is refused, update by rename that restarts the daemon and the session node and returns success only when both run the new cdhash (a failed second restart is an error), uninstall removes only what the records name, each step run twice, SIP off refused,
   the log rotation entry. About 750 lines. Depends on 3, 6.
10. **The supervisor: start the gate and the node, in the person's session.** The session poll, the
    agent plist (kept by slice 9 in the node's directory, not in `/Library/LaunchAgents`) and `bootstrap`/`kickstart`/`bootout`, the pid from `launchctl print`, the doubling restart,
    the `caffeinate` assertion, and the `launchctl asuser` fallback behind one interface. Tested in the
    privileged job with a fake gate and node programs (the supervisor's `lifecycle` tests the Linux code
    has): a session appearing and ending, the node killed and restarted, a node started under another label
    refused by the gate; the same program started under the same label from a plist of the person's, with other arguments and with a copied binary, refused by the pid binding (path, inode, cdhash, arguments, plist path); an update that restarts the session node and a node of the old cdhash refused by the gate. About 750 lines. Depends on 4, 5, 7, 8, 9 and spike 1.
    *Built as:* the poll is the wait for `gui/<uid>` before each start and for as long as the pair runs (the
    node's exit ends a run, and `kqueue` `NOTE_EXIT` on the pid bound by the supervisor notices it; the end of the
    session stops both children); any job under the label is booted out first and the installed plist is then started by one
    `bootstrap` (its `RunAtLoad` is true; there is no `kickstart`, and a label that is loaded again at the bootstrap is a failed start), so a node left by an earlier supervisor never keeps a dead link and a job the person swapped in cannot be
    kicked; the account witnesses and the stop check come after the runtime directory and the removal, right before that bootstrap; the binding adds
    the process's pid version (`proc_info`, the audit token's) and the process-protection check of slice 8 to the
    facts above, and the gate is given the node's pid, start time and pid version through the environment the
    bootstrap builds, and serves only the process that matches all three and the person's uid; no node is
    started while the install record says an update is unfinished (the supervisor starts it after the update clears
    the record, and the update waits for it); the cdhash compared is the one in `daemon.json` and the
    supervisor's own, which is the installed copy's because launchd started it from there (the installed file's
    inode is not compared); every launch has one teardown, which boots the job out with bounded tries and returns
    the stop error; every pair run has one owner of its end (`runNodePairWith`), with one deadline, `pairStopWait`, that
    covers the stop and the exit of the other child, a stop that is still running at the deadline is cancelled and ended
    before the run returns (so a later run never has its job booted out by an earlier one), and on every outcome the watcher
    and the descriptor of the node's end are closed and the readiness record is removed; the pair never waits for the exit
    of a child it failed to stop. After the gate is handed the node the supervisor writes the readiness record that the update
    waits for ([above](#install-steps)). A real session cannot be made or ended on a hosted runner, so the session
    appearing and ending is tested against a fake `launchctl`, and the rest against the real one. The
    `launchctl asuser` fallback is not built, since the spike showed `bootstrap gui/<uid>` works.
11. **Doctor.** The check table above, the log, `needs-admin`. Tested in the privileged job: each check
    passes on a good install and fails with its one fixed line when its cause is made (a changed plist, a
    quarantined copy, an account in a group, the Time Machine exclusion removed, Background Items disabled
    in a fake `print-disabled`), and no output holds a path or a name. About 600 lines. Depends on 9; the
    checks for 7 and 8 land with their slices' functions, so it depends on those too.
12. **The CLI's process side.** `dieWithParent`'s replacement (the helper's `kqueue` watch of the node's
    pid, with the `getppid()` check), the held program on a descriptor, the search directories and the
    trusted-CLI rule, the platform value `darwin`. Tested with the fake CLIs in `internal/cliworker/clitest`
    in the macOS job: kill the node and the helper ends its group within a bounded time; a helper whose
    parent is already gone exits at once; a program replaced between check and start is refused where the
    window can be tested. About 600 lines. Depends on 1; can be built in parallel with 3 to 8.
13. **A CLI turn on a macOS node.** The node's CLI factory and the working folder on macOS, the replay rule
    for `darwin` (a restart ends `revoked`). Tested end to end through the real tunnel and a fake server, as
    `node_cli_e2e_linux_test.go` does, with the fake CLIs, plus a node restart that must not replay. About
    400 lines. Depends on 5, 10, 12.
    *Built as:* the node's CLI factory, its search directories, its working folder (`State/work` unless the
    settings name one) and the sweep of a group an earlier run left were already shared by `linux || darwin`
    from slices 1 and 12, so the slice is the proof: the end-to-end tests of a turn through the tunnel (the
    tool relay, the token kept out of the CLI's environment and files, a revoke that ends the turn) run on
    macOS in both the gate-served and the user-mode node, the sweep test runs on both systems (a recorded
    group is ended with no server), and the server's replay table pins that a node paired as `darwin` ends a
    restarted turn `revoked` whatever it reports, `previous` included.
14. **The browser on a macOS node.** Chrome's discovery and signature check, the session check in place of
    display discovery, the orphan sweep for a killed node, the profile path. The filter and the guard keep
    their tests. Tested in the macOS job with the real Chrome the runner has, headless where it has no
    session: the `--remote-debugging-pipe` descriptors, Chrome exiting when the pipe closes, the private-address
    refusals through a real Chrome. About 450 lines. Depends on 1, 10.
15. **Wire the commands, sign and document (built).** `cmd/taskto` stubs become `!linux && !darwin` so `taskto node`
    works on macOS; the release workflow's ad-hoc macOS signing with the runtime flag, for `darwin/arm64`
    only (Developer ID and notarization come later); the `docs/install.md` section; this note and the
    main note move from design to status. Tested by one end-to-end job on `macos-latest`: install, pair
    against a fake server, a CLI turn, uninstall, run twice; and the release workflow's own dry run produces
    a binary whose signature shows the runtime flag. About 300 lines. Depends on all.

**Parallel groups** (a slice starts when everything in earlier groups it names is on `main`):

| Group | Slices | Starts after |
|---|---|---|
| A | 1 | nothing |
| B | 2, 3, 8, 12 | 1 |
| C | 4, 6, 7 | 1 (4 needs spike 1; 6 and 7 need 3 and spikes 2, 3) |
| D | 5, 9 | 4; 3 and 6 |
| E | 10, 11 | 4, 5, 7, 8, 9 (11 needs 9, 7 and 8 only) |
| F | 13, 14 | 10 (13 also 5 and 12) |
| G | 15 | all |

Slices 13 and 14 touch different files and can be written at once. Slices 2, 3, 8 and 12 touch different files and can be written at once; slices 4, 6 and 7 touch different
files and the same package, so they merge in any order.

## What was built, and how it differs

Slice 15 wired the commands and added the release signing and the full-install job. Where it is not
what the slice's text said:

- **`sudo taskto node update`.** The update is the daemon's, so it takes root: `taskto node update` run
  as the person is the user mode's update, and run with `sudo` it is this note's. Linux's protected node
  has no update command, so there root's `update` is still refused.
- **The release's program is signed on a Mac.** `codesign` is the only thing that can set the runtime flag, so the
  Release workflow's `node-darwin` job builds and signs `darwin/arm64` on a macOS runner with
  `.github/scripts/node-darwin-build.sh` (ad hoc, `--options runtime`, the identifier `ai.taskto.node`, checked
  for a valid signature, the flag and no `get-task-allow`) and hands it to `node-assets`, which refuses to
  pack `darwin/arm64` from anything else: the signing job outputs the SHA-256 of the program it verified, and
  `node-release.sh` runs `nodepack verify-darwin` (`internal/darwinsign`, which reads the signature itself on
  the Linux runner) on the exact bytes, which refuses a different digest, a file that is not a Mach-O program for
  Apple silicon, one with no code signature or page hashes that no longer match it, no hardened runtime, another
  identifier, `get-task-allow`, and a program built with `taskto_ci_sip`. The signed program is kept as an
  artifact for 30 days, because the `node-release` environment waits for a reviewer
  ([releasing.md](releasing.md#the-nodes-assets)). CI macOS runs the same script as a dry run and the packer's
  reader on its result, and on the same program changed by a byte. The install still re-signs its copy when
  the flag is missing.
- **The full-install job.** `go-macos-full-install` installs the node for real on a hosted runner
  (`internal/nodes/full_install_darwin_test.go`, `.github/scripts/macos-e2e-tests.sh`): a program built
  with the CI-only build tag `taskto_ci_sip` (`internal/nodes/sip_ci_darwin.go`, which only points the
  System Integrity Protection check at a fake `csrutil` that says "enabled", since a hosted runner has it off and
  the system's own `csrutil` cannot be replaced) installs the daemon, so the real supervisor starts the real gate as
  `_taskto-node` and the real node in the runner's session, and the gate hands the node its tunnel to a
  server in the test; a turn runs a fake CLI on the node and the test reads the fake's own record (the person's
  uid, the prompt, a working directory in the person's home) and the turn's login-required event; the node is
  killed, the test waits for a different tunnel reservation of a different process, and a second turn runs on it;
  `doctor` runs; uninstall removes everything; the whole run is done twice, and an install of a program built
  without the tag is shown refused. No release is built with that tag, and a test checks that. The test
  names the script requires are listed in the script, and a pass of another name does not stand for one of them.
- **The person in the full-install job is the runner, with its passwordless `sudo` taken away.** The node
  refuses to start for an account that can run a command as root without a password
  (`internal/privcheck`), and a hosted runner's account can, so installing the node for it can never reach
  the gate. A separate standard user without `sudo` would be the cleaner person, but the supervisor starts the
  node in `gui/<uid>`, the graphical domain of a user who is logged in at the console, and a hosted runner has one
  console session, the runner's. No way to give a second account a session inside a job was found (it
  would need that account to log in at the console, and the VM cannot be restarted into an automatic login in the
  middle of a job), so the job does not depend on one, and nothing here claims the second account was tried
  on a runner. So the job takes `NOPASSWD` out of every sudoers file for
  the length of the test (`.github/scripts/macos-without-sudo.sh`: the originals kept in a root-owned directory and
  put back when the command ends, each rewrite checked by `visudo`, and the run fails unless `sudo -n true` as the
  runner fails and `sudo -n -l` lists no `NOPASSWD`), which makes the runner what a person's account is on a real
  Mac, an administrator who types a password for `sudo`. The test then runs as root, which is what
  `sudo taskto node install` is, and the job needs no password. The refusal in the program is not relaxed or
  bypassed, so the real supervisor, gate, node and tunnel run in the one graphical session there is. The
  script runs the command in the background and waits for it, so a cancellation's `TERM`, `INT` or `HUP` puts the
  rules back at once (bash would run a trap only after a foreground command ended), every file is replaced by
  renaming a complete copy made beside it, and the job's step that always runs (`macos-without-sudo.sh --restore`)
  puts the rules back from a backup a killed run left, independent of the test's process. Before it installs,
  the job claims the node's production names (`macos-ci-leftovers.sh claim-install`): it refuses a runner where
  a job, account or path of the node is already there, and otherwise records the claim in
  `/private/var/db/taskto-ci-install.claim`. Its last steps check that nothing of the install is left and, if the
  test died, remove it under its production names (`macos-ci-leftovers.sh clean-install`, asked for by this job
  alone, and only when the claim is there; without it the production names are left alone), and the script
  uninstalls through a terminal (`script`) before it removes the staged program, only when the claim is there,
  and keeps the program if the install is still there. The test claims the person's `~/Library/Application
  Support/taskto` for each round (it fails if the folder is already there) and removes it at the round's end, so the
  second round starts with no node state of the first one's server and no call log.

## Spike results

Run on 2026-12-15 with throwaway probes on GitHub-hosted runners (a branch and a draft pull request,
closed without merging). Environment: `macos-15-intel`, macOS 15.8.3 (24H241), image `macos15
20261207.0896.2`, and `macos-26-intel`, macOS 26.7.3 (25G342), image `macos26 20261208.0923.1`; both
x86_64, user `runner` (uid 501, admin, passwordless `sudo`), **System Integrity Protection disabled**,
Gatekeeper on. Every other result below is the same on the two images unless said.

- **No Apple silicon and no macOS 14.** `macos-14` (arm64) is "not supported" by GitHub any more, and the
  `macos-15` and `macos-26` arm64 jobs were never given a runner in six attempts over three hours (queued
  15 minutes, then cancelled for capacity). So nothing here ran on `arm64` or on 14. The mechanisms are
  the same system calls on both architectures, with two exceptions that need arm64: the Go linker's own
  ad-hoc signature (it signs only arm64, so on x86_64 `csops` showed an unsigned binary) and the
  architecture check. **Impact:** slice 2's CI job must be one of `macos-15` or `macos-26` (arm64) and may
  wait in a queue for capacity; the plan says no slice tests Intel and that decision is unchanged, but
  `macos-15-intel` and `macos-26-intel` are the images that were available and are what a stopgap for
  the privileged tests would use, which is the owner's call. The floor of 14 is unverified.

| Mechanism | Result | What it changes in the design |
|---|---|---|
| Root `bootstrap` + `kickstart` of a job into `gui/<uid>` | **confirmed.** The runner has an Aqua session (`loginwindow`, `WindowServer`, console owner `runner`, `gui/501` of type `login`). Root loaded a plist from `/Library/LaunchAgents` into it, the job ran as uid 501 with `managername` `Aqua` and the person's `login.keychain-db` as its default keychain | none; the `launchctl asuser` fallback is not needed. Reading a secret from the Keychain and opening a window were not tried |
| Pid from `launchctl print gui/<uid>/<label>` | **confirmed.** One `pid = N` line, equal to the pid the job wrote for itself, with `state = running` | the closed parser reads that line; `launchctl print` also lists `state = active` and `name` lines, so the key is matched at the start of a line only |
| `launchctl asuser <uid>` | **confirmed, with a caveat.** The command keeps the pid it starts and puts it in the Aqua session, but still as **root** (uid 0) | the fallback must drop to the person itself, as the plan says (`setgid`, `setuid`, read back); it is not a way to get the person's uid |
| `LOCAL_PEERCRED` on a socketpair | **confirmed.** `unix.GetsockoptXucred(fd, 0, 1)` works. Both ends report the **creator's** uid and groups (root's when root made the pair) | as the plan's first guess: the gate reads root, which proves who made the pair, and the descriptor handoff is the real proof |
| `LOCAL_PEERCRED` on a connected socket | **confirmed.** The accepted side reports the connector's uid, the connecting side the listener's, in every combination of root and the person | none |
| `LOCAL_PEERPID` | **works, with a condition.** Level 0, option 2, via `unix.GetsockoptInt`. On a socketpair both ends report the creator's pid. On a connected socket each side reports the other's pid, but the accepted side gets `ENOTCONN` once the peer has closed (the credential still reads) | **changes slice 4.** The gate reads the pid twice around the start-time check and fails closed on `ENOTCONN`; a client that connects and closes at once is refused, which is the wanted result. Slice 4's tests add that case |
| `dscl . -create` of a hidden role account, as root, non-interactive | **confirmed.** Under `sudo` with no terminal it took 1 to 3 seconds and showed no prompt. `UserShell /usr/bin/false`, `IsHidden 1`, `Password '*'` and `NFSHomeDirectory /var/empty` read back as set | the consent prompt is **not checkable** on a runner (no person, no consent database): it stays a risk, and the install keeps its one-line warning |
| Ids 300 to 399 | **refuted as written.** Apple's accounts occupy 300 to 304, 306 and 307 on macOS 15 and 300 to 308 on 26 (one more each release) | **changes a decision of the owner's** ("the first free number in 300 to 399"): the install takes the **last** free number from 399 down, so a later macOS release does not claim the number the account holds. [Accounts](#accounts-and-dropping-privilege) and slice 6 say so |
| Account properties and groups | **confirmed, two corrections.** `IsHidden` reads back as `dsAttrTypeNative:IsHidden: 1`. `id` shows the account in `everyone` (12), `localaccounts` (61) and `_lpoperator` (100) though it was added to no group (`dseditgroup -o checkmember` agrees: nesting). `sudo -l -U` says it may not run sudo | the parser accepts the `dsAttrTypeNative:` key, and doctor's "no group" means "none but those three" |
| Delete cleanly, `GeneratedUID` readable | **confirmed.** `GeneratedUID` read before the delete; user and group deleted with `dscl -delete` (exit 0), `id` and `dscl -read` then report no such record, and a search by that `GeneratedUID` finds nothing | none |
| A launchd daemon run as the hidden account | **confirmed.** A `system` daemon with `UserName` set to it ran `/usr/bin/id` as that uid | none |
| `sandbox-exec` with a small profile | **confirmed on 15 and 26, no deprecation output.** A `file-read*` deny on a subpath made `cat` fail with `Operation not permitted`; a deny on `/Users` made `ls /Users` fail; the account dropped by `sudo -u` then `sandbox-exec` ran under the profile. A profile that names `/tmp` denied **nothing** (the path is a link to `/private/tmp`) | **changes slice 7:** profile paths are resolved before they are written. A process under a profile cannot exec a setuid program (`sudo` got `EPERM`), which helps. Stacking a second profile failed on 15 and worked on 26, so the design does not rely on either |
| `csops` through a raw syscall | **confirmed.** `syscall.Syscall6(169, pid, 0, &status, 4, 0, 0)` returns the flags of the caller and of another pid. A binary signed with `codesign -s - -o runtime` shows `CS_RUNTIME` (0x10000), plus `CS_VALID` and `CS_SIGNED`; adding the `get-task-allow` entitlement adds 0x4. `codesign -d` shows `flags=0x10002(adhoc,runtime)` | none. The status word has no ad-hoc bit; read `CS_RUNTIME` and `CS_GET_TASK_ALLOW` only. The unsigned-to-signed default of the Go linker is arm64-only and **not checked** |
| `ptrace(PT_DENY_ATTACH)` from Go | **confirmed.** `syscall.Syscall6(26, 31, 0, 0, 0, 0, 0)` returned success. After it `lldb -p` as the same uid failed with `attach failed: lost connection`, while the same `lldb` attached to the same program without the call. A `ptrace` attach by the same uid or by root made the attacher itself die with `SIGSEGV` | `PT_DENY_ATTACH` stays the measured control |
| Hardened runtime without `get-task-allow` refusing a same-uid debugger | **confirmed on a Mac with SIP on** (Apple silicon, macOS 27.3, SIP enabled, Developer Mode off), and **not checkable on a hosted runner** (SIP is off there, and `lldb` attached to a hardened program). On the Mac, `lldb -p` as the same uid against a Go program signed `codesign -s - -o runtime` was refused at once (`Not allowed to attach to process`). Against the same program with only the linker's ad-hoc signature, the attach did not fail but waited for an administrator's authorization, which a script cannot give and a person might. | The runtime flag stays required: with SIP on it closes the attach from the person's own processes without any prompt the person could be tricked into approving. `PT_DENY_ATTACH` stays as well, for the interval before the check. The hosted job still cannot prove this, so slice 8 tests the flag's presence there and this result stands for the refusal |
| Exec from a held descriptor | **refuted.** `execve("/dev/fd/N")` on a descriptor of a Mach-O file (0755 and 0444) and of a script gives `EACCES`, though `stat` calls it a regular file, and `libsystem_kernel` has no `fexecve` | the alternative is the plan's: check on the descriptor (`fstat`, owner, mode), exec by path from a root-owned closed directory, and read device, inode and signature again right before. The window stays for a CLI in a person-owned directory (Homebrew), as [What is weaker](#what-is-weaker-than-on-linux) says |

## Slices

Each is one pull request, standing on `main` on its
own, with a macOS build that still says "needs Linux" for every `taskto node` command until the last slice.
CI runs on GitHub-hosted runners only. The Linux job adds `GOOS=darwin GOARCH=arm64 go build ./...` and
`GOOS=darwin GOARCH=arm64 go vet ./...` (no cgo is used) in slice 1, so a macOS build break is caught before any macOS
job exists. `macos-latest` (Apple silicon, so the same architecture as the only build) is a hosted VM with passwordless `sudo`; it is reset after every run, so the
privileged tests create their own accounts with a `_taskto-ci-` prefix and remove them in a cleanup
(and in an `if: always()` step), and a test that needs a graphical session first asserts whether the runner
has one and fails, never skips, when it is not what the test says it is.

1. **Move the portable code to shared tags.** The A and A\* files of the table, renamed from `_linux.go`
   to `_unix.go` with `//go:build linux || darwin`; their `_linux_test.go` follow; the per-OS pieces split
   out (`platform_linux.go`, `platform_darwin.go`: the paths, `O_PATH`, the socket-domain check, a stub
   for each B symbol that returns one fixed error so the package builds on macOS); `!linux` stubs become
   `!linux && !darwin` in `nodes`, `cliworker` and `browser` (not in `cmd/taskto`). **No behaviour change.**
   Tested by the existing Linux tests, unchanged and green, plus the darwin `build` and `vet` on the Linux
   job and a test that every stubbed macOS symbol returns the same fixed error. About 300 lines of new
   production code; the rest is renames. Depends on nothing.
2. **A macOS CI job.** `macos-15` or `macos-26` (arm64; `macos-14` is gone and arm64 capacity was missing for
   hours in the spike, so the job tolerates a long queue): build, vet and `go test` for `internal/nodes`, `internal/cliworker`,
   `internal/browser`, `internal/lockfile` and `internal/privcheck` as the runner's own user, and fixes for
   the moved tests that assumed Linux (`/proc`, a path, a tmpfs). Tested by the job. About 150 lines. Depends on 1.
3. **Darwin file primitives and paths.** `F_FULLFSYNC`, `renameatx_np`, the ancestor check with the
   `/private` links, the per-OS path constants, the birth-time and filesystem-id half of the account
   witness, the Time Machine exclusion (Spotlight is kept out by the `.noindex` name of the directory, made in slice 9). Tested in the macOS job on APFS: a link in an
   ancestor, a hard link, a rename onto an existing name, a crash between write and rename (the
   interrupted-write tests the Linux code has), the exclusion attribute set and read back. About 450 lines.
   Depends on 1.
4. **Peer identity and the link, the listening side.** `LOCAL_PEERCRED` and `LOCAL_PEERPID` helpers
   (`home_peer_darwin.go`, `cliworker/peer_darwin.go`), the gate's listener, the accept check against pid,
   start time and uid, the frame reader without per-message credentials, the supervisor's socketpair.
   Tested in the macOS job with a second process of the same uid as the attacker: it connects and is
   closed with no byte read, floods the socket and cannot starve the real peer, a client that connects and
   closes at once is refused on `ENOTCONN`, and the right peer is served; the wrong pid, a reused pid with another start time and a wrong uid (as root, via a created
   account) are refused. About 700 lines. Depends on 1 and spike 1.
5. **The node's side of the link and the pairing control socket.** `node_child_darwin.go` (connect with
   retry, no inherited descriptor, `FD_CLOEXEC`), `pair_control` peer check and path. Tested as slice 4,
   plus a full gate and node handshake in one process tree, and a CLI child that cannot use the node's
   descriptor. About 500 lines. Depends on 4.
6. **Accounts through Directory Services.** The `dscl` runner and its closed parser, the account made and
   removed by `GeneratedUID`, the id-range search, the person's lookup, the intent record and
   `accounts.json`, the witness's `GeneratedUID`. Tested in the privileged job against the real
   directory: make, a name clash with a foreign account refused, a repeat, a crash between the two
   `dscl` creates, **a stop after a record is made bare and before anything else is written, then an install that adopts it and an uninstall that removes it**, a bare record that is there before its create was issued refused and kept, a record another tool makes between the absence check and our create refused, marked and never deleted, a same-named account with another `GeneratedUID` (whatever its comment or ids, or with no comment at all) refused and kept, a lock that a `dscl` child outlives, an install and an uninstall that refuse while the other holds the lock, a reinstall that compares both `GeneratedUID`s and finds a missing recorded account before it writes, an id that went stale, removal that refuses an account whose `GeneratedUID` differs, the id taken from the top of
   300 to 399, the output parser against fixtures with hostile values and with the `dsAttrTypeNative:` key. About 650 lines. Depends on 3 and spike 2.
7. **Dropping to the gate.** `gate_bootstrap_darwin.go`, `gate_runtime_darwin.go`, the pipe for the
   metadata, the descriptor loop, the id check through `kern.proc`, the sandbox profile and its exec.
   Tested in the privileged job as root with a created account: the ids are the gate's after the drop,
   `seteuid(0)` fails, no descriptor above the socket is left except the two pairing pipes, which a pairing request and reply cross, and a fourth pipe or a socket in their place is refused, the profile denies a read of a file in a
   created "home" (named by its resolved path), and the gate refuses a non-pipe metadata descriptor. About 600 lines. Depends on 1, 3.
8. **Node protection.** `ProtectNodeForHandoff` and `CheckHandoffPolicy` for macOS: `PT_DENY_ATTACH`,
   `csops`, `P_TRACED`, and the supervisor's check from the outside. Tested in the macOS job: a build
   signed with the runtime flag passes; an ad-hoc build without the flag, and one with `get-task-allow`,
   are refused; a second process of the same uid cannot attach to the node after `PT_DENY_ATTACH`. That
   a hardened-runtime program refuses a same-uid debugger **with SIP on** was checked once on a real Mac
   ([Spike results](#spike-results)); a hosted runner cannot. About 450 lines. Depends on 1 and the spike results. Can be built in parallel with 4 to 7.
9. **The daemon: install, update, uninstall.** The plist templates, `launchctl` through a closed runner,
   the copy of the program and its signature checks, the install records, the steps and their repeats.
   Tested in the privileged job, end to end on the hosted VM: install, the daemon is running, a second
   install is refused, update by rename that restarts the daemon and the session node and returns success only when both run the new cdhash (a failed second restart is an error), uninstall removes only what the records name, each step run twice, SIP off refused,
   the log rotation entry. About 750 lines. Depends on 3, 6.
10. **The supervisor: start the gate and the node, in the person's session.** The session poll, the
    agent plist (kept by slice 9 in the node's directory, not in `/Library/LaunchAgents`) and `bootstrap`/`kickstart`/`bootout`, the pid from `launchctl print`, the doubling restart,
    the `caffeinate` assertion, and the `launchctl asuser` fallback behind one interface. Tested in the
    privileged job with a fake gate and node programs (the supervisor's `lifecycle` tests the Linux code
    has): a session appearing and ending, the node killed and restarted, a node started under another label
    refused by the gate; the same program started under the same label from a plist of the person's, with other arguments and with a copied binary, refused by the pid binding (path, inode, cdhash, arguments, plist path); an update that restarts the session node and a node of the old cdhash refused by the gate. About 750 lines. Depends on 4, 5, 7, 8, 9 and spike 1.
    *Built as:* the poll is the wait for `gui/<uid>` before each start and for as long as the pair runs (the
    node's exit ends a run, and `kqueue` `NOTE_EXIT` on the pid bound by the supervisor notices it; the end of the
    session stops both children); any job under the label is booted out first and the installed plist is then started by one
    `bootstrap` (its `RunAtLoad` is true; there is no `kickstart`, and a label that is loaded again at the bootstrap is a failed start), so a node left by an earlier supervisor never keeps a dead link and a job the person swapped in cannot be
    kicked; the account witnesses and the stop check come after the runtime directory and the removal, right before that bootstrap; the binding adds
    the process's pid version (`proc_info`, the audit token's) and the process-protection check of slice 8 to the
    facts above, and the gate is given the node's pid, start time and pid version through the environment the
    bootstrap builds, and serves only the process that matches all three and the person's uid; no node is
    started while the install record says an update is unfinished (the supervisor starts it after the update clears
    the record, and the update waits for it); the cdhash compared is the one in `daemon.json` and the
    supervisor's own, which is the installed copy's because launchd started it from there (the installed file's
    inode is not compared); every launch has one teardown, which boots the job out with bounded tries and returns
    the stop error; every pair run has one owner of its end (`runNodePairWith`), with one deadline, `pairStopWait`, that
    covers the stop and the exit of the other child, a stop that is still running at the deadline is cancelled and ended
    before the run returns (so a later run never has its job booted out by an earlier one), and on every outcome the watcher
    and the descriptor of the node's end are closed and the readiness record is removed; the pair never waits for the exit
    of a child it failed to stop. After the gate is handed the node the supervisor writes the readiness record that the update
    waits for ([above](#install-steps)). A real session cannot be made or ended on a hosted runner, so the session
    appearing and ending is tested against a fake `launchctl`, and the rest against the real one. The
    `launchctl asuser` fallback is not built, since the spike showed `bootstrap gui/<uid>` works.
11. **Doctor.** The check table above, the log, `needs-admin`. Tested in the privileged job: each check
    passes on a good install and fails with its one fixed line when its cause is made (a changed plist, a
    quarantined copy, an account in a group, the Time Machine exclusion removed, Background Items disabled
    in a fake `print-disabled`), and no output holds a path or a name. About 600 lines. Depends on 9; the
    checks for 7 and 8 land with their slices' functions, so it depends on those too.
12. **The CLI's process side.** `dieWithParent`'s replacement (the helper's `kqueue` watch of the node's
    pid, with the `getppid()` check), the held program on a descriptor, the search directories and the
    trusted-CLI rule, the platform value `darwin`. Tested with the fake CLIs in `internal/cliworker/clitest`
    in the macOS job: kill the node and the helper ends its group within a bounded time; a helper whose
    parent is already gone exits at once; a program replaced between check and start is refused where the
    window can be tested. About 600 lines. Depends on 1; can be built in parallel with 3 to 8.
13. **A CLI turn on a macOS node.** The node's CLI factory and the working folder on macOS, the replay rule
    for `darwin` (a restart ends `revoked`). Tested end to end through the real tunnel and a fake server, as
    `node_cli_e2e_linux_test.go` does, with the fake CLIs, plus a node restart that must not replay. About
    400 lines. Depends on 5, 10, 12.
    *Built as:* the node's CLI factory, its search directories, its working folder (`State/work` unless the
    settings name one) and the sweep of a group an earlier run left were already shared by `linux || darwin`
    from slices 1 and 12, so the slice is the proof: the end-to-end tests of a turn through the tunnel (the
    tool relay, the token kept out of the CLI's environment and files, a revoke that ends the turn) run on
    macOS in both the gate-served and the user-mode node, the sweep test runs on both systems (a recorded
    group is ended with no server), and the server's replay table pins that a node paired as `darwin` ends a
    restarted turn `revoked` whatever it reports, `previous` included.
14. **The browser on a macOS node.** Chrome's discovery and signature check, the session check in place of
    display discovery, the orphan sweep for a killed node, the profile path. The filter and the guard keep
    their tests. Tested in the macOS job with the real Chrome the runner has, headless where it has no
    session: the `--remote-debugging-pipe` descriptors, Chrome exiting when the pipe closes, the private-address
    refusals through a real Chrome. About 450 lines. Depends on 1, 10.
15. **Wire the commands, sign and document (built).** `cmd/taskto` stubs become `!linux && !darwin` so `taskto node`
    works on macOS; the release workflow's ad-hoc macOS signing with the runtime flag, for `darwin/arm64`
    only (Developer ID and notarization come later); the `docs/install.md` section; this note and the
    main note move from design to status. Tested by one end-to-end job on `macos-latest`: install, pair
    against a fake server, a CLI turn, uninstall, run twice; and the release workflow's own dry run produces
    a binary whose signature shows the runtime flag. About 300 lines. Depends on all.

**Parallel groups** (a slice starts when everything in earlier groups it names is on `main`):

| Group | Slices | Starts after |
|---|---|---|
| A | 1 | nothing |
| B | 2, 3, 8, 12 | 1 |
| C | 4, 6, 7 | 1 (4 needs spike 1; 6 and 7 need 3 and spikes 2, 3) |
| D | 5, 9 | 4; 3 and 6 |
| E | 10, 11 | 4, 5, 7, 8, 9 (11 needs 9, 7 and 8 only) |
| F | 13, 14 | 10 (13 also 5 and 12) |
| G | 15 | all |

Slices 13 and 14 touch different files and can be written at once. Slices 2, 3, 8 and 12 touch different files and can be written at once; slices 4, 6 and 7 touch different
files and the same package, so they merge in any order.

## What was built, and how it differs

Slice 15 wired the commands and added the release signing and the full-install job. Where it is not
what the slice's text said:

- **`sudo taskto node update`.** The update is the daemon's, so it takes root: `taskto node update` run
  as the person is the user mode's update, and run with `sudo` it is this note's. Linux's protected node
  has no update command, so there root's `update` is still refused.
- **The release's program is signed on a Mac.** `codesign` is the only thing that can set the runtime flag, so the
  Release workflow's `node-darwin` job builds and signs `darwin/arm64` on a macOS runner with
  `.github/scripts/node-darwin-build.sh` (ad hoc, `--options runtime`, the identifier `ai.taskto.node`, checked
  for a valid signature, the flag and no `get-task-allow`) and hands it to `node-assets`, which refuses to
  pack `darwin/arm64` from anything else: the signing job outputs the SHA-256 of the program it verified, and
  `node-release.sh` runs `nodepack verify-darwin` (`internal/darwinsign`, which reads the signature itself on
  the Linux runner) on the exact bytes, which refuses a different digest, a file that is not a Mach-O program for
  Apple silicon, one with no code signature or page hashes that no longer match it, no hardened runtime, another
  identifier, `get-task-allow`, and a program built with `taskto_ci_sip`. The signed program is kept as an
  artifact for 30 days, because the `node-release` environment waits for a reviewer
  ([releasing.md](releasing.md#the-nodes-assets)). CI macOS runs the same script as a dry run and the packer's
  reader on its result, and on the same program changed by a byte. The install still re-signs its copy when
  the flag is missing.
- **The full-install job.** `go-macos-full-install` installs the node for real on a hosted runner
  (`internal/nodes/full_install_darwin_test.go`, `.github/scripts/macos-e2e-tests.sh`): a program built
  with the CI-only build tag `taskto_ci_sip` (`internal/nodes/sip_ci_darwin.go`, which only points the
  System Integrity Protection check at a fake `csrutil` that says "enabled", since a hosted runner has it off and
  the system's own `csrutil` cannot be replaced) installs the daemon, so the real supervisor starts the real gate as
  `_taskto-node` and the real node in the runner's session, and the gate hands the node its tunnel to a
  server in the test; a turn runs a fake CLI on the node; the node is killed and the supervisor starts it again;
  `doctor` runs; uninstall removes everything; the whole run is done twice, and an install of a program built
  without the tag is shown refused. No release is built with that tag, and a test checks that.
- **What the job does not show.** The fake CLI is not signed in, so the turn ends with its "please log in" answer: it
  shows the turn reached the program on the node, started in the person's folder, not an answer. A Keychain login and a
  Chrome window need a person, and the hardened runtime's refusal of a debugger with System Integrity Protection on
  was checked once on a real Mac ([Spike results](#spike-results)).
