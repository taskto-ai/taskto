# Paired computers on Windows

> **Status.** The Windows binary runs a paired computer **in user mode**, as the person and with
> no administrator rights (`taskto node install`, `pair`, `serve`, `unpair`, `uninstall` and
> `doctor`, and the keeper `taskto-node.exe`; see
> [paired-computers-user-mode.md](paired-computers-user-mode.md#windows-a-per-user-startup-entry)).
> In user mode, Claude Code, Codex and Grok Build turns, sign-in, status and sign-out, shared folders and
> the agent browser are wired, and [the person's own terminal](terminal.md#windows-as-built); the real Codex and Grok Build programs have not been checked on Windows.
> **The protected install runs no agent yet.** Its node connects, answers health and mounts the shared-folder routes, but it offers no
> CLI, so no turn runs on it, and it does not serve the browser. `install` and `doctor` say so.
> `taskto node folder` is refused there, so the only folders it can offer are those a user-mode install
> left in `node.json` (an uninstall without `--forget` keeps that file), and an offered folder still does
> nothing until the person shares it on the server. This is
> deliberate until the checks in [Before the protected install runs a
> CLI](#before-the-protected-install-runs-a-cli) are done; a person who wants agents on Windows uses user mode.
> The **protected install** is wired as far as its lifecycle: from an elevated terminal,
> `taskto node install --protected` makes the hidden `taskto-node` account, the records, the
> program copy in `%ProgramFiles%` and the `LocalSystem` service `taskto-node`
> (`taskto node supervise`), which answers the control pipe and follows the signed-in
> person's session; `taskto node update`, `uninstall` and `doctor` act on it whenever
> `%ProgramData%\taskto\node` exists. `install`, `update` and `uninstall` refuse outside an
> elevated console; `doctor` is read-only and needs no console (so it can be piped or run by a
> script), and outside an elevated process it reports `needs-admin` for what it cannot read. A
> completed uninstall removes that directory, which is what returns the commands to user mode.
> The service now **launches** what it supervises. For the signed-in person it starts the gate
> as `taskto-node` (a batch-type S4U logon through `LsaLogonUser`, made by the `LocalSystem` service with
> `SeTcb`, a primary token whose own list lets the person query it, a kill-on-close job, and
> only the request, reply, ready and bootstrap pipes inherited, listed by handle, and each process
> in its job from its creation), sends the gate the pipe's name through the bootstrap pipe (so the
> name is on no command line before the pipe exists), waits for the gate to report that its pipe
> exists, then starts the node suspended in the person's session
> with their token (`WTSQueryUserToken`), the process and thread lists, the token's default
> list and a job, gives the gate the node's identity through the bootstrap pipe, and resumes
> it. `taskto node gate` and `taskto node run --pipe --previous` are those two programs; they
> refuse anything the service did not start. The pair ends together: a gate that exits ends the
> node, a node that exits ends the gate, a sign-out or session change ends both, and the doubling
> restart delay applies. **Pairing and the default.** From an elevated console, `taskto node
> pair --server <url> [--code <code>] [--name <name>]` sends the code through the supervisor's
> control pipe (one request per connection, answered only to an elevated administrator's token
> after the handshake that pins the supervisor's process) to the gate, which redeems it and keeps
> the credential; the person's account never sees it, and the console prints the same fixed
> status lines as on Linux and macOS. An unelevated `pair` refuses with a fixed line before it asks for anything; the code is read with console echo off (restored on every exit, Ctrl+C included), and `--code` is accepted as on Linux and macOS, with the same warning that a command line is seen by others. The control pipe reads whole messages only (message read mode, 4096 bytes at most); a handshake and a request in one message, or a longer one, are refused before the handler. A
> plain `taskto node install` (or `install --user`) always means the user-mode install, from any
> console. An elevated console can't make one safely: the token may be another account's, whose
> files and startup entry it would write. So there it changes nothing and says to run it in a
> normal terminal or to add `--protected`. Only `taskto node install --protected` makes the
> protected install (it prints the consent text first, and refuses while a user-mode install exists
> for the account, which `taskto node uninstall --forget` from a console that is not elevated
> removes). Where a protected install exists, whole or half-finished, a plain `install` is refused
> and says so, and `update`, `uninstall` and `doctor` still act on it. **Logs and the doctor.** The
> supervisor writes a closed list of events to the Windows event log (source `taskto-node`: ids 10
> to 15, `gate_started`, `gate_refused`, `gate_ended`, `node_started`, `node_refused`,
> `node_ended`; no name, path, address or secret), and `doctor` adds three lines for an elevated
> run: `gate-process` and `node-session` (the supervisor says over the control pipe whether it
> is running the gate and the node in the person's session, so both fail while nobody is signed
> in) and `node-state` (the person's `taskto\node` folder under their Local AppData, as the supervisor resolves it with the person's token so a redirected folder is the one checked, is absent or theirs and
> private; it fails while nobody is signed in). Settings → Computers shows the doctor's lines ([paired-computers.md](paired-computers.md)). Four more
> lines are built, in the protected install's doctor and, apart from the first, in the user mode's: `process-protection`
> (a live probe, elevated runs only, since the control pipe is the administrators': the supervisor asks, with a one-byte `P` request, and answers
> `1`, `2`, `0` or `3` (held, broken, no node running, could not run). It runs the probe itself, impersonating the person's own session token on a thread, and
> `2` is when that token can open the node's process for `PROCESS_VM_WRITE`, `PROCESS_DUP_HANDLE` or `PROCESS_QUERY_LIMITED_INFORMATION`, or any of its threads for `THREAD_SUSPEND_RESUME` or
> `THREAD_SET_CONTEXT`; the doctor says `failed` for `2`, `ok` for `1` and `not-checked` for any other answer or no answer, and `needs-admin` for an ordinary run), `desktop` (the session has the interactive window station and desktop the browser needs),
> `chrome` (found and passing the trusted-program check) and `git` (Git for Windows' `cmd\git.exe` and `bin\bash.exe` found in one
> trusted install folder); the last three are `not-checked`, never `failed`, when missing. A Windows
> end-to-end test (a plain install refused with nothing made, the protected install, the service running and starting its programs, a pairing
> attempt through the control pipe, a second install
> refused, update twice, uninstall that removes only the recorded account) runs on
> `windows-latest` in `windows-stack.yml`, and the supervisor's launch tests run as
> `LocalSystem` there, with test-made local accounts for the person and the gate. The server
> and the other commands still refuse to start on Windows. The remaining slices describe the
> design with the [owner's decisions](#decided-by-the-owner) of 2026-12-15.

[paired-computers.md](paired-computers.md) describes a paired computer and builds it on Linux with
systemd. This note is the Windows port, written the way that note was: before any code, with every
Linux mechanism the node relies on named, and its Windows equivalent, or the statement that there is
none and what to do instead. Read the main note first; this one only says what changes. Where a
rule of the main note is not mentioned, it holds as it is (the credential never on the person's
side, the server enforcing the owner's approvals, the filter in front of Chrome, the replies from a
node being untrusted).

The owner said on 2026-12-12 that macOS and Windows are both needed, since most people do not use
Linux. Windows is the harder port, because three things the design leans on have no direct
counterpart: a second user that a root service starts with `setuid`, a kernel that kills a child
when its parent dies and a file mode that says who may open a file. Windows has better answers to
two of those (jobs, access control lists) and a different shape for the third (a service cannot show
a window).

## The design in short

- The node is **the person's own sign-in session's process**, started by a small service. A Windows
  service lives in session 0 and cannot show a window, and the person's Chrome and their CLIs' logins
  (which Windows protects with keys derived from the person's own sign-in) exist only in the
  person's session. So the node runs there, as the person, and only while they are signed in.
- The **gate** runs as a dedicated, hidden local account (`taskto-node`) that nobody can sign in to,
  as on Linux. The **supervisor** is a Windows service running as `LocalSystem`, the counterpart of
  the root supervisor, with the same narrow scope ([Decided by the
  owner](paired-computers.md#decided-by-the-owner)): it holds no secret, starts the gate and the
  node and nothing else.
- Process trees are owned by **job objects** with kill-on-close. This is stronger than Linux's
  `Pdeathsig`: the kernel ends every process of a turn when the node's handle to the job closes, for
  any reason the node ends, including `TerminateProcess`. It is cleanup, never proof that a turn's
  processes are gone: a lost turn is replayed only after a reboot, and otherwise ends
  ([below](#process-trees-and-kill-on-parent-death)).
- **Access control lists** replace modes and uids: a file or a directory is private when its owner is
  one security identifier (SID) and its list, which is protected from inheritance, names only that
  SID, `SYSTEM` and the Administrators.
- The node is made **undebuggable by its own account** with a security descriptor on the process,
  given when the process is created. No interval exists in which a process of the same account can
  open it, which is the gap Linux has to close with Yama.
- The gate and the node talk over **a named pipe the gate creates first, which says nothing to a
  client until the kernel's own facts about that client match the node the supervisor started**
  (its process id and creation time, its SID, its session, not elevated). Handles cannot be
  inherited from session 0 into the person's session, and Linux's per-message `SCM_CREDENTIALS` do
  not exist on Windows. No secret is passed to the node: a command line and an environment can
  be read by the person's processes, so nothing in them proves anything.
- The agent browser is the person's Chrome, in their session, behind the same loopback filter. It
  needs no display discovery.
- The node **refuses to run elevated**, and refuses an account where a program can become
  administrator without asking (User Account Control (UAC) turned off or set to elevate silently),
  which is the Windows form of the passwordless `sudo` refusal.

## Every Linux mechanism and its Windows equivalent

| Linux mechanism (where) | Windows | Section |
|---|---|---|
| systemd unit, root supervisor (`supervisor_install_unix.go`, `lifecycle_unix.go`, `supervise_loop_unix.go`) | a Windows service, `LocalSystem`, one process, restarted by the service manager's failure actions | [Service](#service-and-installation) |
| `useradd taskto-node`, no shell, no groups (`installer_accounts_linux.go`) | a local account with a password nobody knows, in no group, denied every sign-in right, hidden from the sign-in screen | [Accounts](#accounts-and-dropping-privilege) |
| the supervisor's `setuid` to the person and to the gate (`node_launch_linux.go`, `gate_launch_unix.go`) | `CreateProcessAsUser` with a token: the person's from `WTSQueryUserToken`, the gate's from an S4U logon | [Accounts](#accounts-and-dropping-privilege) |
| `PR_SET_DUMPABLE` and Yama (`node_ready_linux.go`, `handoff_linux.go`) | a security descriptor on the node's process, set at creation | [The node cannot be attached to](#the-node-cannot-be-attached-to) |
| `no_new_privs` (`cliworker/nnp_linux.go`) | none; a restricted token and the refusal of an account that elevates silently, said plainly as weaker | [Accounts](#accounts-and-dropping-privilege) |
| refuses root, passwordless `sudo` and `doas` (`internal/privcheck`) | refuses an elevated token, UAC off, and UAC set to elevate without a prompt | [Accounts](#accounts-and-dropping-privilege) |
| process groups, `Setpgid`, `Pdeathsig`, `killpg` (`cliworker/proc_unix.go`, `proc_linux.go`, `browser/proc_unix.go`) | job objects with kill-on-close | [Process trees](#process-trees-and-kill-on-parent-death) |
| `boot_id`, `/proc/<pid>/stat` start time, `waitid` (`cliworker/proc_linux.go`, `browser/procstart_linux.go`) | the node's own instance id, `GetProcessTimes`, `WaitForSingleObject` | [Process trees](#process-trees-and-kill-on-parent-death) |
| mode bits and uid checks (`node_state_unix.go`, `desktop_files.go`, `heldprog_linux.go`) | owner SID and the list's entries | [Files](#files-permissions-links-and-atomic-writes) |
| `O_NOFOLLOW`, `os.Root`, `openat2` (`installer_dirs_unix.go`, `gate_state_unix.go`) | `os.Root`, and an open that does not follow a reparse point, then a check of the final path | [Files](#files-permissions-links-and-atomic-writes) |
| `link`/`rename` into place, `fsync` of the directory (`gate_credential_write_unix.go`, `desktop_files.go` `atomicWrite`) | a temporary file, `FlushFileBuffers`, `MoveFileEx` with write-through, with no replace where the Linux code does not replace | [Files](#files-permissions-links-and-atomic-writes) |
| `statx` birth time, inode, Btrfs subvolume (`account_witness_linux.go`) | the person's SID and the profile's file id and creation time | [Files](#files-permissions-links-and-atomic-writes) |
| `flock` (`internal/lockfile`, `browser/proc_unix.go`) | an exclusive open, or `LockFileEx`, on a handle that is not inheritable | [Files](#files-permissions-links-and-atomic-writes) |
| `memfd` with seals for the supervisor's metadata (`gate_metadata_linux.go`) | an anonymous pipe, or a file only `SYSTEM` can read | [IPC](#local-ipc) |
| `socketpair`, descriptors 3 to 6, `SCM_CREDENTIALS` (`peer_*_linux.go`, `supervisor_ipc_unix.go`) | a named pipe created before the node exists, whose client is checked once against the kernel's facts about the node | [IPC](#local-ipc) |
| the root-only control socket, `SO_PEERCRED` (`pair_control_unix.go`) | a named pipe with an access list for Administrators, and the client's token read through impersonation | [IPC](#local-ipc) |
| the approval hook's Unix socket in the state directory (`home_listen_unix.go`) | an `AF_UNIX` socket in a private directory, as Windows 10 and later support it | [IPC](#local-ipc) |
| `Setsid`, the X11 or Wayland display and its cookie (`display_linux.go`) | none needed: the node is already in the person's session | [Browser](#the-agent-browser) |
| Chrome's `--remote-debugging-pipe` on descriptors 3 and 4 (`browser/chrome.go`, `cdp.go`) | the same flag with inherited handles | [Browser](#the-agent-browser) |
| `journalctl -u taskto-node` | the Windows event log, with the same fixed codes | [Doctor](#doctor-state-and-logs) |
| `/etc/taskto/node`, `/var/lib/taskto/node-gate`, `~/.local/state/taskto/node` | `%ProgramData%\taskto\...` for the root and the gate, `%LOCALAPPDATA%\taskto\node` for the person | [Doctor](#doctor-state-and-logs) |
| `/usr/local/libexec/taskto/taskto` | `%ProgramFiles%\taskto\node\taskto.exe` | [Service](#service-and-installation) |
| Linux 5.11, Yama, systemd as first process (`doctor_linux.go`) | Windows 10 22H2, Windows 11 or Windows Server 2022 or later, the service manager, the process descriptor | [Doctor](#doctor-state-and-logs) |

## Service and installation

[The supervisor package](../internal/winsupervisor) implements session selection, a service
handler and the suspended node start. It checks the sign-in SID as well as the session
number so a reused session cannot continue an earlier login. The gate receives the node's
identity before the first thread resumes. The process and thread have separate lists so a
process-query right cannot accidentally become a thread right. A volatile key is created
atomically under protected, system-owned registry keys before launch. Tests use a
temporary user key, a simulated stream of service events and two filtered processes. They
do not register or start a service. The service entry (`taskto node supervise`) runs the
session watcher and the control pipe; it also starts the gate and the node, as the
status above says.

**A service, not a per-user task.** A scheduled task or a `Run` key that starts `taskto node run` in
the person's session would work, and would have no gate: the credential would have to be somewhere
the person's own account can read, which the main note forbids and for which it allows no fallback
([The credential's boundary](paired-computers.md#the-credentials-boundary-the-gate)). A task that
runs as `SYSTEM` and starts the node is the supervisor under another name, with a less inspectable
setup, so the design uses the service manager itself.

**The supervisor** is `taskto node supervise` run as a Windows service named `taskto-node`
(`golang.org/x/sys/windows/svc`, already in `go.mod`'s family; no new dependency), `LocalSystem`,
start type automatic, failure actions that restart it after one, five and thirty seconds and reset the
count after a day. It makes the same promises as the root supervisor of the main note and no more: it
holds no secret and no conversation, reads no network and no file of the person's, runs no CLI or
model's command, starts the gate and the node and restarts either with the same doubling wait. The
scope of [the 2026-11-29 decision](paired-computers.md#decided-by-the-owner) is not widened, but it
is worth saying what the privilege costs here. `WTSQueryUserToken`, which the supervisor needs to
start a process in the person's session, requires `SeTcbPrivilege`, and `CreateProcessAsUser`
requires `SeAssignPrimaryTokenPrivilege`; `SeTcb` is as strong as `SYSTEM`. There is no smaller
service account that can do it. The owner accepted root for the same reason on Linux and macOS, and
this is the same question again ([open question 1](#decided-by-the-owner)).

**Why the node waits for a sign-in.** The node is started by the supervisor when a session of the
recorded person exists and is stopped when it ends. The supervisor registers for session changes
(`SERVICE_CONTROL_SESSIONCHANGE`: sign-in, sign-out, connect, disconnect, lock and unlock), reads the
session's user SID, and starts the node only for the SID the install recorded. A locked or
disconnected session keeps running, so the node keeps working while the screen is locked. A sign-out
ends it. The reason the node cannot run with nobody signed in: a service can get a token for the
person without their password (an S4U logon), but that token has no logon secret, and Windows then
cannot decrypt anything protected with the person's keys: the CLIs' stored logins and Chrome's
saved cookies (DPAPI), which is the whole reason to run on the person's computer. A node as the
person with no sign-in is therefore a node that has none of what makes it useful, and it is not
built. The consequence is plain and the web app says it: a turn on a computer ends when the person
signs out ([open question 2](#decided-by-the-owner)).

**The install**, `taskto node install --protected`, run from a terminal that is **elevated** (Run as
administrator), with the person's name taken from the signed-in user rather than from `SUDO_USER`.
UAC's consent prompt is the counterpart of `sudo`'s password: the command checks that the process is
elevated and that a console is attached, and nothing more. The person is never `SYSTEM`,
`taskto-node` or an account that is not a local or domain user with a profile. The installer
requires a local or Active Directory user SID. Entra-only accounts are unsupported.
One named mutex
(`Global\taskto-node-install`) allows one install or uninstall at a time. The steps, each safe to
repeat, the same order as [the Linux install](paired-computers.md#install-and-uninstall-linux-systemd):

1. **preflight, which changes nothing**: refuse when an account or a group named `taskto-node`
   exists that this install does not own (an intent record, below, names the ones it owns), when
   gate state or a service of that name exists and no complete record describes them, or when a
   supervisor started by hand still answers on the control pipe; an installed computer is refused
   here and told to run `taskto node update` ([Updates](#service-and-installation)) or to uninstall;
2. write the **intent record** `%ProgramData%\taskto\node\install.json` (readable by `SYSTEM` and
   the Administrators only, made with a protected list): a random install id, the account's name and
   the phase `account`. Then make the account with that id in its comment, and as soon as the
   account exists write its SID into the record (phase `recorded`). Windows lets the install do one
   thing Linux could not: it can tell its own account from another administrator's, by the record
   and not by the name alone;
3. record the person's SID, profile path and the profile's file id, and the gate's SID, in
   `%ProgramData%\taskto\node\accounts.json`, written with a rename that does not replace one, then
   prepare the gate's state directory and set the intent record's phase to `prepared`;
4. copy the running program (the file the install itself runs) to
   `%ProgramFiles%\taskto\node\taskto.exe` through a temporary file in the same directory, flushed and
   renamed with `MoveFileEx`; every directory above must be owned by `SYSTEM`, `TrustedInstaller` or
   the Administrators and not writable by anyone else, or the install stops;
5. create the service with `CreateService`, then set its security descriptor to administrators-only,
   so a standard user can neither stop nor reconfigure it (the Windows counterpart of a unit file in
   `/etc` that only root writes; the service manager has no drop-ins, so the Linux check for a
   `.service.d` directory has no counterpart and is not needed);
6. check the account, gate state, program and service again before starting. Only after
   the service is running and the final checks pass does the intent become `done`.

The [service operations](../internal/wininstall/scm_windows.go) create a disabled
service with the installation ID in its display name. Setup applies the protected list
and restart policy, stages the Application event source under a name containing that ID,
then renames the key without replacing an existing source. Changing the display name
and enabling automatic start happen in one service manager call. The completed name
retains the ID. A retry can distinguish this setup from an already disabled service
during removal. Removal disables restart before stopping and checks for the stopped
state before deleting the event source and service. A service marked for deletion can
remain until other programs release their handles. Retry after those handles close.

The [recovery logic](../internal/wininstall/recovery_windows.go) takes an inventory before
any changes. The [Windows provisioner](../internal/wininstall/machine_windows.go) exposes
`InstallLocal` and `UninstallLocal` inside the Go package. Each step checks the intent,
local account, gate state, program and service again. A foreign group, a control pipe
without the verified service, an unexpected binary, an unsafe gate directory or a
changed service stops the operation. A service with no program, or a completed record
with no service, requires investigation. Setup binds the signed-in person across
steps. Removal still requires an elevated terminal when the person is no longer
available. `taskto node install --protected`, `uninstall` and `update` call these functions
from an elevated console, `update` reading the installed program's version by running it
with `-version` after its owner and ancestors are checked.

[The Windows installation records](../internal/wininstall) use the terminal's session number
to ask Windows for the signed-in person's domain and user name. This matters when elevation
requires another account's credentials. The profile path comes from the profile list and
its witness includes the volume, the 128-bit file ID and creation time. A retried install
checks both the account and the profile before completing an earlier intent. The tests use
temporary directories, substitute account and service operations, and read-only Windows
queries. A separate authorized Windows machine is still needed to verify real local
account policy, cross-account NTFS permissions, service configuration and deletion,
LocalSystem startup, the control handshake and S4U across interactive sign-in and reboot.
A source build needs the supervisor entry point before the service can start.

**An install that stopped half way** is recovered by running `taskto node install --protected` again or
`taskto node uninstall`; both read the intent record first. With phase `account` and no SID, the
account is the one whose comment is the record's install id, if any exists (a crash after the
account was made and before its SID was written is the only way into this state); with a SID, it is
the one with that SID. Either way the account is **ours**, and a retry resumes at the first step not
marked done, while uninstall removes the account, then the record. An account named `taskto-node`
with no record, or whose comment and SID match no record, is somebody else's and both commands refuse
it and say so. The record can be written only by an administrator, who owns the computer, so this
trusts no one the rest of the design does not.

**Uninstall** first marks the intent `removing` and records the SID if an account has
only been identified by comment. Install cannot resume from this phase. Uninstall
disables and stops the service, removes the event source and service, then removes
the private gate files and directory and the program copy. Removal refuses unexpected
gate entries, reparse points and hard links. The control pipe has no file. It then removes the `taskto-node` account if its
SID, or for a half-finished install its comment, is the recorded one (the Linux command prints two
commands because it cannot tell). After a final check that the resources are gone,
it removes `accounts.json` and then the intent, each through its checked handle.
An interruption between those removals leaves enough information to finish.
Last, it removes the records' directory
`%ProgramData%\taskto\node` if nothing else is in it (a foreign file stops it with the
conflict error), which is the sign the install is gone; running uninstall again finishes that
step if it was interrupted. The shared `%ProgramData%\taskto` folder stays.
It does not remove the computer from the server: that is Settings.

**Updates.** Windows cannot overwrite or delete a running program, but it can rename it.
`taskto node update` (elevated, a terminal) is its own command, not the install run again, and it
**keeps the account, the gate's state and the credential**, so the computer stays paired. It runs a
**preflight that changes nothing** first: the service, the account's SID and the gate's directory
match the complete records, the install is not half-finished, the new program passes the checks
of step 4 (a file the running command opened, a version that is not older: it never downgrades) and
the preflight's findings are the same fixed lines doctor prints. The [Windows update helper](../internal/wininstall) verifies the recorded profile and
checks the service handle before any stop. It requires a protected list granting full
service rights to LocalSystem and Administrators alone, the expected account, quoted
program and arguments, no dependencies, automatic start, and only the three prescribed
restarts with a daily reset. It stages two
flushed copies in the checked program directory, the replacement and the current binary as
`taskto.exe.old`. It refuses a preexisting staging file or backup. When stopping a running
service, it holds a handle to the process and waits for both the stopped status and
process exit before swapping files. It replaces the installed file
with one write-through move, so the installed name is never absent. The same service process
must stay running for two seconds within the startup deadline. On failure, the helper stops the
replacement, restores the backup by another write-through move, and restarts the old
program. If it cannot stop the replacement or restore the binary, it preserves the backup
for recovery and reports the failure. An update killed
part way is recovered by the next `taskto node update`, before it runs the installed program for
its version, and an uninstall by itself discards the staging files. `taskto.exe` is only ever
replaced by one write-through move of a whole, flushed file, so a leftover `taskto.exe.new`
means the swap never happened and a leftover `taskto.exe.old` with no `.new` means it did.
Recovery starts the service on the installed program and removes the staging files only after
that start is observed; if the start of a swapped program fails, a copy of the old program is
put back (the old file stays as the marker) and started, and the old file is removed only after
that start. So a kill or a failed start at any point leaves a marker, and the next run converges
to a running service. An installed program that cannot report its version does not block the
update: the version is then unknown, the replacement must still be a release version, and the
comparison is skipped. The native tests use real temporary files and a simulated
service, and the end-to-end test updates a real one on a hosted runner. An update with the node
running in a person's session has not been tested.

The gate and the node refuse each other
when their versions differ, as before. The download and its trust: the program is signed with an
Authenticode certificate ([open question 5](#decided-by-the-owner)). The signature is for
Windows's SmartScreen and for antivirus reputation, and the supervisor does not use it as a boundary
(a source build is a valid node, as on Linux). A packaged installer (an MSI or a `winget` entry) is a
later slice that wraps the same command.

## Accounts and dropping privilege

**The gate's account.** `taskto-node` is a local account made with `NetUserAdd`, with a random
password that is thrown away rather than stored, no group, `UF_DONT_EXPIRE_PASSWD`, a hidden entry in
the sign-in screen's `SpecialAccounts\UserList`, and rights set with the local security authority:
`SeDenyInteractiveLogonRight`, `SeDenyRemoteInteractiveLogonRight` and `SeDenyNetworkLogonRight`
denied, and `SeBatchLogonRight` granted to this account only. Nobody can sign in as it
interactively, remotely or over the network, and the supervisor does not need the password
because it asks the authority for the token directly: an **S4U logon** (`LsaLogonUser` with
the MSV1_0 S4U message, the **batch** logon type and no password), which `SYSTEM` may do,
followed by `DuplicateTokenEx` to a primary token and `CreateProcessAsUser`. The spike's
outcome, measured on `windows-latest` as `LocalSystem` against a local account made for the
test: the authority refuses the S4U logon with the **service** type (`0xc00000a7`, as it does
with the interactive type), which is why the first design could not be built; it refuses the
batch type without `SeBatchLogonRight` or with `SeDenyBatchLogonRight` (`0xc000015b`); and it
grants the batch type with the right. The owner chose the batch type on 2026-12-17. The
password stays random and thrown away, and there is no LSA-secret fallback. What the token
guarantees, and what it does not: the account's password is unknown to everyone, so no logon of
any type with a password can succeed; the S4U logon loads no profile and carries no credentials
for other computers; the deny rights above are listed and checked by `doctor`; and the token is
an ordinary one (not elevated, a medium integrity level, none of the privileged groups, only the
privileges of an ordinary user), which a test checks in the gate itself. Installs made with the
first installer's rights (all four denied, batch denied instead of granted) are moved to this
set by `taskto node update`, and `taskto node uninstall` accepts either set and checks the
rights before it changes anything.

The [account operations](../internal/wininstall/protection_windows.go) put the recovery
comment in the creation request, leave the new account disabled, remove only the default
local Users membership by SID and verify protection before enabling it. A retry refuses
unexpected memberships, rights or a conflicting sign-in screen value. Removal disables the
account before clearing its setting and rights. Windows deletes a local user by name, so
the installer resolves the SID once more immediately before deletion. As with other
administrator-owned objects, this assumes no competing administrator changes it during
the call. Tests simulate mutations. Local account policy, the sign-in screen and S4U
still need verification on an authorized Windows machine.

**The node's token.** The supervisor takes the person's session token with `WTSQueryUserToken`. For
an account in Administrators, UAC splits the token in two: a limited one and an elevated one. The node
must run with the **limited** one. At startup it refuses elevation, a full token and UIAccess.
It accepts only `SeChangeNotifyPrivilege`, `SeShutdownPrivilege`, `SeUndockPrivilege`,
`SeIncreaseWorkingSetPrivilege` and `SeTimeZonePrivilege`. Any other privilege, even
when disabled, prevents startup. It also refuses an integrity level above medium.
The node checks group SIDs and refuses tokens that enable Administrators, Backup Operators, Server
Operators, Account Operators, Print Operators, Network Configuration Operators, Hyper-V
Administrators, Remote Management Users, and the domain's Domain Admins, Enterprise Admins and
Schema Admins. The groups every interactive token holds
(`Everyone`, `Authenticated Users`, `Users`, `INTERACTIVE`, `LOCAL` and the sign-in's own SID) are
allowed, and so is a **deny-only** Administrators entry, which is what a limited token has. That is
the default of [open question 4](#decided-by-the-owner), option (b); under option (a) a
deny-only Administrators entry is refused too, and the list is the same otherwise (this is the counterpart of `OpenNodeState`'s refusal of uid 0
and of `node_privilege_unix.go`). A copy of the node's token with `CreateRestrictedToken` (flag
`DISABLE_MAX_PRIVILEGE`, and the Administrators group set to deny-only if present) is what every CLI
starts under, so a command a model runs holds no privilege the person's everyday limited token does
not, and holds fewer.

**The refusals, the Windows form of "no passwordless sudo".** The Linux node refuses a computer where
`sudo` needs no password, because a command an injected prompt runs could then become root. On
Windows the equivalent holds when the person's account is an administrator and UAC is off
(`EnableLUA` is 0), or is set to elevate without asking (`ConsentPromptBehaviorAdmin` is 0): a
program can then take the elevated token with no prompt. The node refuses to start there and
`doctor` says which setting. **The limit, said plainly:** Microsoft does not treat UAC as a security
boundary, and a program running as an administrator's limited token has known routes to the elevated
one that need no prompt (auto-elevating programs, a COM server, a scheduled task). So on a computer
whose person is an Administrator, the guarantee is weaker than `sudo` with a password. The owner
chose to accept it ([question 4](#decided-by-the-owner), option b): the node refuses only UAC off and
silent elevation, and the consent text and `doctor` say that an injected command may gain
administrator rights without a prompt. Refusing every computer whose person is in Administrators
was the strict form, and most laptops have exactly that. The macOS note already accepts a weaker form than
Linux for the same reason ([What is weaker than on
Linux](paired-computers.md#what-runs-as-which-user)).

**`no_new_privs`.** Windows has no setuid program, so the thing the flag stops does not exist in the
same form. What replaces it is what is listed above (a restricted token, the refusal of silent
elevation) and a job with the UI limits below. There is no flag to set and the note does not claim
parity.

**AppContainer and low integrity: not used for the CLIs.** An AppContainer, or a low integrity
level, would keep a CLI out of the person's files, and the person's files are what a paired computer
is for ([What runs as which user](paired-computers.md#what-runs-as-which-user)). A CLI and its tools
(git, a compiler, a package manager, ssh) expect the whole profile, and an AppContainer would need
an access list entry on every path they touch. A job with limits is the boundary that is worth
having. Chrome's own sandbox uses restricted tokens, jobs and AppContainer for its renderers and is
left on, as on Linux ([Chrome's sandbox stays on](paired-computers.md#the-browser-on-a-node)); our
job around Chrome nests with Chrome's (nested jobs work from Windows 8) and carries no UI limit.
An AppContainer could still be right for the gate, which reads no file of the person's, but its
dedicated account already does what it would, and it is not planned.

### The node cannot be attached to

Linux closes the node to the person's other processes with `PR_SET_DUMPABLE=0`, after a window that
needs Yama to close ([Must hold before the gate ships](paired-computers.md#must-hold-before-the-gate-ships)).
Windows closes it at creation. `CreateProcessAsUser` takes a security descriptor for the new
process, and the supervisor gives the node's process one whose list grants `SYSTEM` full access and
grants **nothing** to the person's SID but `SYNCHRONIZE` (enough to wait for it). It does not grant
`PROCESS_QUERY_LIMITED_INFORMATION`: that right is enough to read a process's command line with
`NtQueryInformationProcess` (`ProcessCommandLineInformation`) on current Windows, so a process of
the person holding it could read the node's arguments, and the design therefore **keeps nothing
in the node's command line or environment that matters** ([IPC](#local-ipc)) and also withholds
the right. The gate's SID is granted `SYNCHRONIZE` and `PROCESS_QUERY_LIMITED_INFORMATION`, so it
can read the node's creation time and wait on it. An `OWNER RIGHTS` entry (`S-1-3-4`) with no
rights keeps the owner from rewriting the list, since the owner would otherwise hold `WRITE_DAC`.
Without `PROCESS_VM_READ`, `PROCESS_VM_WRITE`, `PROCESS_VM_OPERATION`, `PROCESS_CREATE_THREAD`,
`PROCESS_DUP_HANDLE`, `PROCESS_SET_INFORMATION` and `PROCESS_TERMINATE`, another process of the
person cannot read or write its memory, inject a thread or a library, take a handle out of it or
kill it. The same descriptor is passed for the process's **primary thread** in the same
`CreateProcessAsUser` call (`lpThreadAttributes`), with `THREAD_SUSPEND_RESUME`,
`THREAD_SET_CONTEXT`, `THREAD_GET_CONTEXT`, `THREAD_TERMINATE` and `THREAD_IMPERSONATE` among the
rights it withholds, since a thread opened by its id could be suspended or redirected without the
process's rights. Threads the node creates later (Go's runtime makes them with no attributes) take
the **default list of the token** instead, so the supervisor sets `TokenDefaultDacl` of the
node's token to the same restrictive list before the launch (and so every thread, event, pipe and
job the node creates defaults to it); the token copy a CLI starts under gets the person's ordinary
default list back, so the CLIs' processes are not protected from the person. Opening the node's
token needs `PROCESS_QUERY_INFORMATION` or `PROCESS_QUERY_LIMITED_INFORMATION` with a token right
on the token's own list, which the first withholds and the second does not grant. There is no
interval in which the person's account can open the process or a thread: the lists are there
before the first instruction runs. Two consequences:

- A process of the person **cannot kill the node** (Linux: `SIGKILL` is a denial of service the
  supervisor repairs). It is better here, and not a requirement; the supervisor ends it through its
  own handle.
- The node's own children are a different matter. They are created by the node, get the default
  descriptor of the token, and are not protected from the person, which is right.

What it does not stop, and the main note says the same of root: an elevated process, `SYSTEM` and the
kernel. Doctor proves the descriptor with a live probe rather than reading the file: it opens the
node's process as the person for `PROCESS_VM_WRITE` and `PROCESS_DUP_HANDLE`, and every thread of
it (listed through a snapshot) for `THREAD_SUSPEND_RESUME` and `THREAD_SET_CONTEXT`, and expects
`ACCESS_DENIED` ([Doctor](#doctor-state-and-logs)). The macOS design signs the binary with the
hardened runtime; Windows needs no signature for this, so a source build works.

## Process trees and kill on parent death

**Implementation status.** [winproc](../internal/winproc) provides the Windows process launcher.
The Windows CLI exchange and the Chrome launcher use it, for both kinds of Chrome profile. The launcher attaches a job at creation with
`PROC_THREAD_ATTRIBUTE_JOB_LIST`, so even a crash before resume leaves the suspended process
in the job. The program and all directory components stay open until launch returns. Only
duplicates of the specified standard streams and, for Chrome, its two pipe handles can pass to
the child. The caller owns the streams, closes stdin before a graceful stop, and closes the
tree even on normal exit. Wait observes the leader. Stop also waits up to five seconds for
the job to report zero active processes. Chrome removes its temporary profile after stopping
the job. At startup it holds the testing lock and clears leftover private profiles with
generated names. The hosted tests exercise a real
process tree and job limits. A signed-in session, Chrome itself and the pinned CLIs need
separate tests.

**The mechanism.** Each turn gets a job object (`CreateJobObject`) with
`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`, no `BREAKAWAY_OK` and no `SILENT_BREAKAWAY_OK`, and the CLI is
started suspended (`CREATE_SUSPENDED`), put in the job at creation and only then
resumed. Everything it starts is in the job, and nothing can leave it. The node holds the **only
handle** to the job, not inheritable. When the node ends for any reason (a crash, a sign-out, the
supervisor's `TerminateProcess`), the kernel closes the handle and ends the whole tree. This is the
counterpart of `Setpgid` for grouping and of `Pdeathsig` for death, and unlike `Pdeathsig` it does
not depend on which thread started the process, and it is not lost across an `exec`. It replaces
`newGroup`, `signalGroup`, `groupExists` and `dieWithParent` (`internal/cliworker/proc_unix.go`,
`proc_linux.go`, and `internal/browser/proc_unix.go`). `internal/cliworker/proc_other.go` is today's
placeholder for `!unix`.

The same job carries the **UI limits** that stand in for what the Linux helper cannot do: `HANDLES`
(no use of user handles outside the job), `DESKTOP` (no new desktops), `EXITWINDOWS`, `SYSTEMPARAMETERS`,
`GLOBALATOMS` and `WRITECLIPBOARD`. Reading the clipboard stays allowed, because tools use it, and the
note says so ([open question 6](#decided-by-the-owner)). The job's other limits are an active
process count (a fork bomb) and a memory ceiling the person can change in the node's settings.

**Stopping a turn.** There is no `SIGTERM`. A turn is stopped by closing its standard input and, if
the CLI is a console program, a `CTRL_BREAK` sent to a new process group
(`CREATE_NEW_PROCESS_GROUP`), then `TerminateJobObject` after the same grace period as `sigTerm` and
`sigKill` have on Linux (`proc_unix.go`). The CLIs write their session state as they go, as on Linux,
so a hard stop loses at most the last step.

**The answer to the macOS note's "a restart ends a turn instead of replaying it".** On macOS the
helper can be cut off before it wrote its record, with nothing that kills its child, so the server
cannot know the old CLI is gone and refuses to replay it (`TestOnlyAChangedBootEndsALostRow`, and
[the durability notes](paired-computers.md)). On Windows the kernel ends every process of
a turn's job when the node's handle closes, but **it does not promise when**: `TerminateProcess` is
asynchronous (a process with pending I/O exits only when it completes or is cancelled), a closed
kill-on-close job and `TerminateJobObject` act as `TerminateProcess` on each member with no wait, and
the node's exit being visible says nothing of the members'. So the job is **cleanup, never proof**.
The design takes the simplest rule that fails closed:

- **A lost turn is replayed only after a reboot.** The proof of a reboot is a **volatile registry
  key**: the supervisor creates `HKLM\SOFTWARE\taskto\node\running` with `REG_OPTION_VOLATILE`
  (Windows keeps a volatile key in memory only and documents that it is not preserved when the system
  restarts), with a list that only `SYSTEM` may write. The order is fixed: before starting any node
  the supervisor first reads whether the key is there, then creates it (or keeps it) and flushes it,
  and only then starts the node; if the key cannot be created, no node starts. So every node that has
  ever run since the last restart ran with the key in place, and a supervisor that crashes between
  the read and the start leaves a key that says `unknown` next time, never `gone`. No key at that
  first read means the system restarted since any node ran, so every process of the old session is
  gone, and the node is started with `--previous gone`. A key
  that is there, whatever it holds, or a key it cannot read, means `--previous unknown`: the node
  crashed or was restarted, the supervisor crashed or was restarted, the person signed out, or a
  Fast Startup shutdown, which hibernates the kernel and so keeps volatile keys too. No boot time is
  read: `SystemTimeOfDayInformation` is reserved for internal use, and a time can move with the
  clock.
- **What the node says.** The node reports `previous` in `/health`. The server replays a `lost` turn
  only on `gone`; on `unknown` the row ends `revoked`, as a macOS restart does today. A node is
  untrusted by the server (its `boot` is its own claim too), so this field adds no trust the Linux boot
  id did not have; it is a different source of the same claim.
- **Each turn keeps its job** with kill-on-close, so that a stopped or lost turn's processes are
  ended as soon as the kernel gets to it. Nothing reads the job to decide anything: no list of
  members, no count, no completion message.
- **Later improvement, to check in the spike:** a documented barrier that proves every member has
  exited would allow replay without a reboot. Until one is found and tested, there is none.

A `lost` turn on Windows is therefore replayed far less often than on Linux (a reboot is the only
case), which costs the person a turn's replay after a crash and no more. It is the same outcome as
macOS in every case but a reboot. The three things the Linux code reads from `/proc` still need a
Windows source:

- **the boot value** (`bootID`, which the server records at start and compares at the next
  `/health`): not the computer's boot time. With Fast Startup, the default, a shutdown is a
  hibernation of the kernel and the boot time does not change across it, so a changed boot time would
  miss a restart. The value is the **node process's own instance**: a random id the node makes at
  start, held in memory, next to its process creation time (`GetProcessTimes`). It changes whenever
  the node restarts, which is what the server wants to know, which
  names the node's own restart for the server's records, while only `--previous gone` (above) lets a
  turn be replayed;
- **the start time of a process** (`startTime`, to tell a pid's reuse): `GetProcessTimes` creation
  time, which is exact to 100 ns and not reused with a pid;
- **waiting for the leader** (`waitLeader`'s `waitid(WNOWAIT)`): `WaitForSingleObject` on a process
  handle the node keeps open, which also means the pid cannot be reused while it is held.

The server checks that both instance IDs are known and different. It accepts a loss for replacement when the platform is
`linux`, or `windows` with `previous` equal to `gone`; macOS stays out until it has a kill it can
prove. A test starts a node with the volatile key removed, standing in for a reboot, and sees
`--previous gone` and a replay; and sees `--previous unknown`, a row ended `revoked` and no replay
after a node crash, a supervisor restart with the key still there, a supervisor killed right after it created the key and before the node started, and a sign-out; and that no node starts when the key cannot be created ([Slices](#proposed-slices)).

The server also refuses a replay when the computer reports another platform than it paired with,
and it reads the health reply as strictly as the tunnel's admission does: protocol 1 and every field
present, `previous` only from Windows. **Servers ship first.** A server older than this check refuses
a health reply that carries `previous` at tunnel admission, so a Windows node sends the field only once
the servers it pairs with have this version; until then it leaves `previous` out and its lost turns end
`revoked`.

**What escapes a job, said plainly.** A command can ask the task scheduler, a service or a COM server
to start a program; that program is a child of another process, not of the job. The same is true on
Linux of a command that starts a unit with `systemd-run --user` and escapes the process group. The
rule is the same: a turn's own tree is what ends, a deliberate escape is the permission prompt's job.

## Files: permissions, links and atomic writes

The file helpers are implemented in [internal/winsec](../internal/winsec). The caller supplies a trusted absolute directory on a local drive, with the drive
letter in upper case and the spelling stored on disk. A file name is one component. The package
checks every directory component for reparse points and holds the directories open without
delete sharing while it works, so none of them can be renamed or removed. They all allow write
sharing: Windows can add the new name of an atomic write, and nobody is kept from saving a file in one
of them meanwhile, such as `node.json` while the session's log is written, or another installer's
folder in `Program Files` during a machine update. The directory ACL still controls who can write, and a directory that has something in it,
as each one above the file has, can't be made a junction. The walk rejects case-sensitive directories, where two spellings of
one name could coexist. A future caller handling a space's files still needs its space root.

`Private.EnsureDir` makes or checks the last directory. `Private.Open`, `Create`, `Lock`,
`WriteNew` and `Replace` check that directory and the file against the supplied owner. Set
`Gate` for gate state to exclude Administrators. `OpenOwned` checks the containing directory
and the held file against the less restrictive rule below. The caller checks any additional
trusted installation directories with `CheckOwnedDir`. Closing the file returned by `Lock`
releases the lock. `ERROR_SHARING_VIOLATION` from `Lock` means that the lock file itself is open
elsewhere, normally by the lock's holder. A folder that another program keeps from being opened, such
as while it renames or removes it, is waited for up to two seconds, and then `Lock` fails with
`ErrFolderBusy`, so a busy folder never reads as a node that is already running. The keeper goes on
waiting for such a folder instead of ending, and a node that can't read its pairing record because of
one tries again.

The Windows file protection job runs `go test -count=1 -v ./internal/winsec` on a hosted
Windows runner. The native tests require NTFS and an elevated account able to create symbolic
links and a temporary volume mount point. They fail if those fixtures cannot be made.

### Shared folders on NTFS

`taskto node folder add|list|remove` work on Windows as they do on Linux and macOS
([paired-computers.md](paired-computers.md#shared-folders)): the list is the `folders` section of
`node.json`, changed under the exclusive handle on `.node.lock`
(`internal/nodes/node_folders_windows.go`), and the session mounts `/folders/` on the worker API
behind the paired user and identity (`internal/nodes/session_windows.go`,
`TestWindowsSessionServesSharedFolders`). What differs is how a folder is admitted, in
`nodefolders.Guard.Admit` (`internal/nodefolders/guard_windows.go`), which runs on every request:

- **The identity is the volume serial number and the file ID**, which is what `os.SameFile` compares
  on Windows, between the directory `os.Root` opened, the directory the saved path names now, the
  state directory and every directory above it. The directories above are walked from the final path
  of the held handle (`GetFinalPathNameByHandle`), which has no link in it and cannot change while the
  handle is open. Each of those directories is reopened and its identity compared with the held one, the first
  by volume serial number and file ID and the others by their own final path, and any mismatch refuses the
  folder (`TestWindowsAdmissionRefusesAResolvedPathThatIsNotTheHeldDirectory`). The saved path is never what is walked, since a swap can retarget it after the open
  (`TestWindowsAdmissionChecksTheHeldDirectoryAndNotTheCurrentPath`). A folder that holds the
  state, sits inside it or is the state is refused
  (`TestWindowsFolderAboveAndBelowTheStateAreRefused`, `TestWindowsFolderThatTouchesTheStateIsRefused`).
- **No link in any step of the saved path.** `winsec.CheckPlainDir` opens every prefix with
  `FILE_FLAG_OPEN_REPARSE_POINT` and refuses a reparse point, which is a junction, a symbolic
  link or a volume mount point, and refuses a path whose final name is not the one written (an 8.3 name,
  a `subst` drive, a network drive) (`TestPlainDirectory`, `TestPlainDirectoryRefusesLinks`,
  `TestWindowsJunctionToTheStateIsRefused`, `TestWindowsSymbolicLinkToTheStateIsRefused`,
  `TestWindowsFolderBehindAJunctionedParentIsRefused`, `TestWindowsFolderBehindALinkInAMiddleComponentIsRefused`,
  `TestWindowsFolderNamedByAShortNameIsRefused`, `TestWindowsFolderOnAVolumeMountPointIsRefused`).
  A folder is a path on a drive letter (`C:\...`), never a UNC path or a `\\?\` one
  (`TestWindowsFolderPathsNeedADriveAndPlainNames`). A link inside a folder is not followed out of it by
  `os.Root`, as on the other systems.
- **Names are checked as one component each.** A name from the server, and the folder's own path, is
  refused with `invalid` when it has an alternate data stream (`a.txt:hidden`, `a.txt::$DATA`), a
  reserved device name (`NUL`, `con.txt`, `COM1`), a trailing dot or space, or any of `\ / : * ? " < > |`
  (`winsec.CheckComponent`, `TestWindowsAlternateStreamsAndReservedNamesAreRefused`); a file with
  such a name is not listed. Unlike the state's own names, a `~` is allowed, since a person's files have
  them, and an 8.3 alias of the upload area is still refused because the check compares what is opened.
- **A file is published by a hard link that refuses to replace**, or where a link is not possible by a
  rename relative to the destination directory's handle that refuses to replace
  (`NtSetInformationFile`, `FileRenameInformation`), both without rebuilding a path, so a parent swapped for a junction
  after the staging publishes nothing outside the folder
  (`TestWindowsCommitNeverPublishesThroughASwappedParent`). The staged file is closed before it is
  renamed or removed, since Windows will not rename an open file. An interrupted upload resumes at the offset the node
  holds (`TestWindowsInterruptedUploadResumes`), and a read-only folder takes no write and gets no
  staging area (`TestWindowsReadOnlyFolderTakesNoWrite`).

The tests run on the Windows runner, on NTFS, in the job "Shared folders on NTFS" of
`.github/workflows/ci.yml`, and fail if a junction, a symbolic link or a volume mount point cannot be made.

**What "private" means.** On Linux `privateOfThisUser` is mode 0700 and the owner's uid
(`node_state_unix.go`, `desktop_files.go`), `ownedNotWritable` the same without write
(`installer_dirs_unix.go`), and the held program must be root's or the person's and not writable by
group or other (`heldprog_linux.go`). On Windows these become checks on the object's **owner SID** and
its **discretionary access list**, read from the handle (`GetSecurityInfo`), never from the path:

- `private`: the owner is the expected SID (the person's, or the gate's), the list is
  protected from inheritance (`SE_DACL_PROTECTED`), and its entries are only allow entries for that
  SID, `SYSTEM` and the Administrators. A deny entry, `Everyone`, `Users`, `Authenticated Users`, a
  group the person is in, or an entry for another account fails. Administrators are allowed because
  an administrator owns the computer, as root does.
- `owned, not writable`: the owner is `SYSTEM`, `TrustedInstaller`, the Administrators or the
  expected SID, and no entry gives write, delete, `WRITE_DAC` or `WRITE_OWNER` to anyone else.
- A file or directory is **made private by being created private**: a file is created with
  `CreateFile`, and a directory with `CreateDirectory` (or `CreateDirectoryEx`), each passing a
  security descriptor with a protected list in its `SECURITY_ATTRIBUTES` (`CreateFile` cannot make a
  directory); a directory that already exists is not created again but opened
  (`FILE_FLAG_BACKUP_SEMANTICS`, no reparse point followed) and checked. So there is no interval
  between creation and a `chmod`, and the Linux code has the same property by creating with the mode.
  Go's `os` cannot pass a descriptor, so this is `windows` calls and `os.NewFile`, in one small package (a `winsec`
  helper) that every `_windows.go` file uses, so no code builds a path or a descriptor on its own.

**Names.** `access.SafeJoin` and `access.OpenRoot` already keep file names from meeting
`filepath.Join` ([AGENTS.md](../AGENTS.md)). On Windows the names have more ways to mean something
else, and the helper refuses all of them in a model's or a person's name: reserved device names
(`CON`, `NUL`, `COM1` and the rest, with or without an extension), a trailing dot or space, a colon (an
alternate data stream, `file:stream`), a short 8.3 name's tilde form, a name differing only in case
from another, and a path that begins with `\\?\`, `\\.\` or a drive-relative form (`C:name`). The
check is a closed refusal, one error code, and its tests belong to the slice that makes the helper.

**Links.** `O_NOFOLLOW` has no flag. A symbolic link, a junction (a directory reparse point made with
no privilege) and a mount point are all **reparse points**. The helper opens with
`FILE_FLAG_OPEN_REPARSE_POINT` (and `FILE_FLAG_BACKUP_SEMANTICS` for a directory), reads
`GetFileInformationByHandle`'s attributes, refuses any reparse point where the Linux code refuses a
link, and compares `GetFinalPathNameByHandle` to the expected path once the handle is held. Go's
`os.Root` handles reparse points on Windows and is used for the same walks as on Linux; the slice
that uses it first checks, on a real volume, that a junction and a mount point inside the root are
refused. The Linux code also checks a file's **link count** (a hard link to a secret): the Windows
number is `NumberOfLinks`, from the same call.

**Atomic writes.** `atomicWrite` (`desktop_files.go`) and the credential's write
(`gate_credential_write_unix.go`: a new mode-0600 file, synced, renamed into the directory without
replacing one, then the directory synced) become: create a temporary file in the same directory with
a private descriptor, write, `FlushFileBuffers`, then `MoveFileEx` with `MOVEFILE_WRITE_THROUGH`,
and with `MOVEFILE_REPLACE_EXISTING` only where the Linux code replaces. Without that flag
`MoveFileEx` fails if the target exists, which is the "does not replace one" the credential needs.
**There is no `fsync` of a directory** on Windows; NTFS's journal and the write-through flag are what
there is. The credential's rule, "a credential whose directory sync failed is removed with a checked
unlink that is synced in turn", keeps its shape with the write-through rename in the place of the
directory sync, and the [accepted limit](paired-computers.md#taskto-node-doctor---server-url) is the
same one, which the owner accepted for Windows too ([question 7](#decided-by-the-owner)).
A file open for reading by an antivirus program can make a rename fail for a moment: the code
retries a rename a small, bounded number of times, and the failure it reports is the same fixed one.

**Account continuity.** The Linux witness (login, uid, home's inode and birth time, Btrfs subvolume)
exists because a uid and a path can be reused (`account_witness_linux.go`). A Windows account has a
**SID** that is never reused: a deleted and recreated account has a new one, so the check is
stronger than Linux's and simpler. The install records the person's SID and the gate's SID, the
profile directory from the profile list, and the profile's file id (`FileIdInfo`, 128 bits) with its
creation time. Before every start of the gate and the node the supervisor checks the same things.
A person whose domain account is renamed keeps their SID, and the node keeps working, which a
login-name check would not.

**Locks.** `flock` (`internal/lockfile/lockfile_unix.go`, the profile's lock in
`browser/proc_unix.go`) becomes an exclusive open of the lock file with a share mode of zero on a
non-inheritable handle, or `LockFileEx`. It is released when the process ends, as `flock` is, and a
child does not inherit it. The server's own lockfile is not part of this work, since the server
does not run on Windows. Chrome's own profile lock is a file in the profile directory that Chrome
keeps open; the stale-lock clearing of `clearProfileLocks` and `profileLockStale`
(`desktop_procs.go`) is rewritten for that file's name and for an open that fails with a sharing
violation while the browser runs.

**Where things live.** The Linux paths have exact Windows counterparts, each with an access list:

| What | Linux | Windows |
|---|---|---|
| the program the supervisor runs | `/usr/local/libexec/taskto/taskto` | `%ProgramFiles%\taskto\node\taskto.exe` |
| supervisor's records (`supervisor.json`, `accounts.json`) | `/etc/taskto/node/` | `%ProgramData%\taskto\node\`, readable by `SYSTEM` and the Administrators only |
| the gate's state, the credential | `/var/lib/taskto/node-gate/` | `%ProgramData%\taskto\node-gate\`, owned by `taskto-node`, list: that SID and `SYSTEM` only (not the Administrators: an administrator who wants it can take ownership, and doctor says the file is not intact then) |
| the control pipe and its lock | `/run/taskto-node/` | `\\.\pipe\taskto-node-control`, no file |
| the node's state, logs, CLI config, browser profile | `~/.local/state/taskto/node` | `%LOCALAPPDATA%\taskto\node`, never the roaming profile (`%APPDATA%`), which a domain syncs to a server |

`%ProgramData%` lets standard users create files by default, so each directory under it is made with
a protected list at creation. Preflight leaves a missing `taskto` directory untouched.
When the installer begins, it creates this parent with write access for Administrators
and SYSTEM. Authenticated users can traverse it and check its permissions. A preexisting
directory must pass the ownership and write access checks before the installer uses it.

## Local IPC

The [Windows pipe transport](../internal/winpipe) is implemented separately from the
supervisor. A listener preallocates four local instances and serves one authenticated
connection. It closes the others, cancels pending I/O on shutdown and gives up after 32
rejections. The launcher must retain the process handles, supply trusted launch identities
and replace both peers if admission fails. The control listener requires LocalSystem. The
native tests use the same account for two different processes, a filtered child and the
runner's own session. They exercise token and process comparisons independently of the
public listener's separate refusal of session zero. The tests cannot establish that a
separate gate account can query a protected node or that the node can query the gate's
token. Both directions still require a service test. The control listener keeps its
instances for the service's life (`Listener.Serve`): each is disconnected after its client
closes and connected again, so a run of probes (the install makes several) never meets a
missing pipe name.

Four uses of a local channel in the node, each with a different need:

1. **The gate and the node** (the socketpair, `peer_*_linux.go`, `supervisor_ipc_unix.go`).
   The Linux property is that **the gate has no socket**: nothing of the person's uid can connect,
   because the only peer is an end that only the supervisor held. Windows cannot give the node an end
   that way: the supervisor is in session 0 and the node in the person's session, and handles do not
   pass across sessions by inheritance, so `PROC_THREAD_ATTRIBUTE_HANDLE_LIST` is not a way to hand the
   node anything (it works for the gate, which is in the supervisor's own session). The property is
   weakened here and the note says so: the gate **does listen on a named pipe** that any process of
   the person can open and find. What keeps it safe is that the gate tells a connection nothing and
   reads nothing until the connection is shown to be the node, from facts the kernel supplies and a
   process of the person cannot forge, and **no secret is needed or passed**. The command line and
   the environment of the node can be read by a process of the person (see the descriptor above), so
   the pipe's name there is public and proves nothing.
   - The order is fixed. The supervisor picks a random pipe name and starts the gate with it, through
     an inherited, listed handle. The gate creates the pipe (`FILE_FLAG_FIRST_PIPE_INSTANCE`,
     `PIPE_REJECT_REMOTE_CLIENTS`, a few instances) and reports ready. Only then does the supervisor
     start the node, suspended, with the name on its command line, and send the gate the node's
     process id and creation time. The name therefore exists nowhere a person can read before the
     pipe does, so it cannot be taken first, and a later `CreateNamedPipe` of the same name is refused
     because the first instance's list grants the person's SID connect rights and **not**
     `FILE_CREATE_PIPE_INSTANCE`. A process of the person that connects can only wait to be refused.
   - The gate **sends nothing and acts on nothing until every check has passed**, in this order. (1)
     It asks the kernel who opened the connection (`GetNamedPipeClientProcessId`, which names the
     process that called the open; the node opens the pipe itself, so that is the node) and
     requires the id and the creation time (`GetProcessTimes`, through the access the node's list
     gives the gate) to be those the supervisor sent. (2) Only then it reads one **preface of fixed
     size**, with a short deadline, into a buffer it parses no further than its length: untrusted,
     acted on in no way, and discarded; its purpose is that the client has really sent its open's
     first bytes before the gate asks the kernel for the next thing, since
     `ImpersonateNamedPipeClient` needs a message read from the pipe. (3) Then it calls
     `ImpersonateNamedPipeClient` (at the level the node's open allows) and, reverting after, requires
     the recorded SID, the node's session, a token that is not elevated, and that no earlier connection
     has passed. (4) Only then does it send its first byte and read a frame. A connection that fails
     at any step is closed and counted, and the instances the real node needs are kept. A process of
     the person can still occupy instances by connecting and idling, a denial of service the deadline
     and the count bound, as it could kill the node on Linux; the supervisor replaces both with a new
     pipe name if the gate reports it exhausted.
   - The node checks the gate the other way. It opens the pipe, asks `GetNamedPipeServerProcessId`
     and compares the creation time and SID of that process with the ones the supervisor recorded
     for the gate in the node's launch file under `%ProgramData%\taskto`. The supervisor creates
     it without replacement after the suspended start, writable by `SYSTEM` and readable by the
     person. It holds the pipe name and both identities, no secret. Before opening the pipe the
     node checks the exact owner and access list and compares its own process id, creation time,
     session and SID with the record. The supervisor holds the file open for the launch, and
     the kernel deletes it on last close. The name was
     not available to anyone before the gate had the pipe, so no one else can answer.
   - Chrome's pipe is not part of this: the node starts Chrome in its own session, where inheritance
     works ([The agent browser](#the-agent-browser)).
2. **What replaces the per-message credentials.** Linux makes the gate check, on every read, that
   the sender's pid, uid and gid are the node's (`peer_frame_linux.go`). A pipe has no per-message
   credentials, so the check moves to the connection, made once, as above. The frame reader, the
   numbering and the limits of [The link between the gate and the
   node](paired-computers.md#the-link-between-the-gate-and-the-node) are unchanged, with the
   per-message credential check removed and the identity frame (`taskto-gate-id`: pid, uid, gid)
   carrying the process id, the session id and the SID. This is weaker than Linux in two ways: the
   check is made once and not per message, and the pipe can be found. It leans on two things: the
   node's descriptor, which stops another process of the person from taking the pipe's handle out of
   the node or injecting into it ([above](#the-node-cannot-be-attached-to)), and the kernel's
   process id of the client, which cannot be set by the client. A process of the person that
   connects gets nothing and takes nothing.
3. **The pairing control channel** (the root-only Unix socket, `pair_control_unix.go`). A named pipe,
   `\\.\pipe\taskto-node-control`, with an access list of `SYSTEM` and the Administrators, in
   message mode and with `PIPE_REJECT_REMOTE_CLIENTS`. The supervisor reads the client's identity
   with `ImpersonateNamedPipeClient` and checks that the token is **elevated** and a member of the
   Administrators, the counterpart of `SO_PEERCRED`'s uid 0, then reverts. The request frame and the
   fixed status replies of [How a pairing code reaches the gate](paired-computers.md#how-a-pairing-code-reaches-the-gate)
   are unchanged. One owner of the pipe's name, as the lock file gave the socket one: the first
   instance is made with `FILE_FLAG_FIRST_PIPE_INSTANCE`, which fails for a second server.
4. **The approval hook and the relay** (a Unix socket in the node's own state directory, and the
   loopback relay with its token). Both are between processes of one account, where a mode is the
   only guard on Linux. On Windows an `AF_UNIX` socket works from Windows 10 1803 and Go's `net`
   supports it, so the approval hook keeps the socket and its private directory. Its limits are
   real and listed: the path is at most 108 bytes (the `DesktopPaths` shortening in
   `desktop_files.go` already handles that), there is no abstract namespace, no descriptor passing, a
   crash leaves the socket file behind as on Linux, and the peer's process id is available only
   from a recent build, so the code does not use it. If a build is too old for it, `doctor` says so.
   The relay on loopback with a token is unchanged. A named pipe with the person's SID in its list
   is the alternative, and needs a dependency (`go-winio`, which is already an indirect one) or
   `x/sys/windows` calls of our own; it is only worth it if `AF_UNIX` proves flaky behind
   endpoint-protection software.

**Windows gate state and tunnel.** The gate checks that its current SID is the expected local
`taskto-node` account in session zero before opening state. It creates a lock during redemption
and reads, publishes a new credential without replacement, and writes only the tunnel
state code and the time to its private status file. In user mode that file, the person's own, also has the
server's address and the computer's number there. Pairing replies carry a sequence, status and optional
confirmation phrase. The ordinary node verifies its token, the pipe server and the exact build
version before the existing link protocol begins. The gate uses the same outbound tunnel,
approval relay, account pin and revocation logic as Linux. Native tests exercise the file and
tunnel paths using a test directory and loopback server. Pairing goes from an
elevated console through the supervisor's control pipe to the gate, as the status above says.
The native launch-file tests use a temporary owner and a second SID. Reading that file as
the signed-in person while the real service holds it still needs an interactive test.

The supervisor's launch metadata (`memfd` with seals, `gate_metadata_linux.go`) has no Windows
analogue and does not need one: the metadata is a file under `%ProgramData%` that only `SYSTEM` can
write, or the inherited pipe the supervisor writes before it closes its end (the gate is in the supervisor's
session, so inheritance works for it), whichever the slice
that builds it finds simpler.

**Windows node session.** The [session](../internal/nodes/session_windows.go) starts only
after authentication and version agreement. The command-line reboot result must match the
supervisor's launch file. Health carries it and the process instance across reconnects.
The node opens a private directory under the signed-in user's local application data,
locks it for one session before connecting to the gate, and requires the gate's account
pin before serving health.
The session mounts the worker's turn, permission and file routes with the same user and identity
checks as on Linux. In the protected install the node is given no CLI program, so these routes run no turn
(see [Before the protected install runs a CLI](#before-the-protected-install-runs-a-cli)). The login routes (`POST /logins`, `GET` and `DELETE /logins/{user}/{cli}`, `POST /logins/{user}/{cli}/code`, `GET /status/{user}/{cli}` and `POST /logout`) are mounted. The browser API is mounted in user mode only, with no sites, so
the home-network relay is not active. Revocation ends the
tunnel and prevents new streams. The node stays halted until the supervisor ends it.

`logs/session.log` contains UTC timestamps and fixed session, turn, permission and file events, with a 256 KiB
limit and one rotated copy. If an existing log exceeds the limit, rotation keeps its
first 256 KiB. A write failure at startup or on a connectivity change ends the session.
The log can miss short transitions between observations. A failed log write prevents the
action or permission reply and ends the session. No name, prompt, tool input, token or
command output goes in the log. Site logging still depends on browser integration. Tests use
temporary NTFS state and a loopback server.

## The agent browser

**Implementation status.** The user-mode node serves the browser: its session wraps the
worker's handler with the browser API once the paired account is known, with the private node
state directory, a discovered Chrome and no approved sites, and keeps the handler across
reconnects. The browser stops on revocation and on session exit, which cancels open relays and
closes both browsers. The protected install's node does not mount it. Neither reads a Chrome
path or a site list from local settings yet, so home internet for the server browser is off on
Windows.

The personal browser requires an active, nonzero session on `WinSta0\Default`.
The existing server checks approvals and sends the same handover action that raises
the tab on Linux. The user signs in directly there. The browser manager closes it
after 30 minutes without an action. Testing remains headless with a fresh profile
and a five-minute idle limit. Status reads extend neither timer.

Home internet for the server browser is optional. An empty site list advertises no
capability and refuses CONNECT. Each entry is one exact ASCII DNS hostname.
Case and a final dot are immaterial. Each CONNECT must match before DNS lookup,
including a fresh request after a redirect. No wildcard, implicit subdomain, IP
literal, URL, LAN override or extra port is accepted. The relay uses absolute DNS
names, public addresses only, ports 80 and 443, the paired identity and the existing
stream limits. The check covers the CONNECT destination, not the contents of TLS.
The server still requires the owner's separate route selection and reauthentication.
Stop the old handler before changing the list.

Hosted checks exercise temporary NTFS profiles, simulated desktop states, a synthetic
handover, localhost HTTP/2 streams and a headless Chrome with a synthetic password field.
**Unverified on a person's desktop** are window visibility and foreground focus,
sign-in persistence after Chrome rewrites its profile, lock and remote-desktop transitions,
and cleanup on sign-out. A headed check must use an authorized Windows session and
confirm the ordinary Chrome profile is untouched. The full paired runtime, download
sweep and UDP checks remain outstanding.

Everything about the browser's rules in [The browser on a node](paired-computers.md#the-browser-on-a-node)
holds: Chrome, a dedicated profile, its own sandbox on, driven over a pipe only the node holds, no
debugging port, no live view, behind the filter. What changes is how it starts.

- **Display and session 0.** On Linux the node discovers an X11 or Wayland display and its cookie
  (`internal/nodes/display_linux.go`) because the node may be a system service with no display. On
  Windows the node **is** in the person's interactive session, on `WinSta0\Default`, so Chrome opens
  a window on their screen with no discovery. What cannot work is the same program started by the
  supervisor: a service in session 0 has no desktop the person can see (session 0 isolation, since
  Vista), so the supervisor never starts Chrome and never tries. `DesktopHost.CanShow` becomes
  "the node's session id is not 0 and the session has a window station"; a node that is somehow in
  session 0 refuses to start a headed browser with the existing fixed refusal. A **disconnected**
  remote session still runs, but Chrome cannot paint, and the browser answers
  `browser_no_display` instead of waiting. A locked session paints nothing for the person, and
  works for the agent.
- **Finding Chrome** (`browser.FindChrome`, `trustedChrome`, `chrome.go`): the install locations
  are `%ProgramFiles%\Google\Chrome\Application\chrome.exe`, the 32-bit equivalent under
  `%ProgramFiles(x86)%`, and a per-user install in `%LOCALAPPDATA%\Google\Chrome\Application`.
  There is no `--chrome` flag on Windows yet. A program is trusted when its owner and list pass the
  `owned, not writable` check above, which a per-user install passes as the person's own file.
  Microsoft Edge is a Chromium and an acceptable choice for a person who has no Chrome, but it is not
  searched for by default: its sign-in integration with the person's Microsoft account is the kind of
  thing the main note keeps out of the node, and a change of default is the owner's call ([open
  question 8](#decided-by-the-owner)).
- **The pipe to Chrome.** `--remote-debugging-pipe` on Windows does not use descriptors 3 and 4. Chrome
  reads the two handle values from `--remote-debugging-io-pipes=<read>,<write>`, and the handles must
  be inherited by exactly that process. The node creates two anonymous pipes, marks only Chrome's
  ends inheritable, and passes them in the handle list attribute (`SysProcAttr.AdditionalInheritedHandles`
  in the Go standard library). The `cdp.go` transport is unchanged over the node's two ends. A
  dedicated spike confirms the flag's exact form for the Chrome versions we pin before the slice is
  written.
- **The profile** is `%LOCALAPPDATA%\taskto\node\browser\profile`, with the private-directory check
  above (`winsec.Private.HoldDir`). A private binding file ties it to the paired user and
  identity. A nonempty profile with no binding or a different binding is refused. Locks
  are separate for personal and testing. Launch refuses Windows registry policies that
  override the browser's user data directory or proxy and fails closed if those policy
  names cannot be read. The node disables password saving and autofill
  before each launch and directs downloads into the private browser directory. Chrome
  manages the encrypted cookies in the person's own Windows session.
- **The filter and the guard** (`filter.go`, `guard.go`, `netflags.go`) are portable Go and Chrome's
  own flags, and need nothing but a Windows run of their tests. A loopback listener on Windows is
  subject to the firewall prompt only for a listener on a non-loopback address, which the filter
  never opens. The refusal ranges are `egress.Special`'s, and the check on the connected socket's
  real peer works the same through `net.Dialer.Control`. A Windows-specific entry in the list of
  refused addresses is **needed**: the `\\.\pipe` names and a name that resolves to the computer's
  own NetBIOS or `localhost` forms are covered by resolving then checking the address, as before, and
  the test sends them.
- **Process ownership** is the job object above, with no UI limit, and the record file
  (`desktop_procs.go`, `<kind>.pid` with a group id, boot value and start time) keeps its shape with
  the job's name or a process handle in place of a process group. `StopLeftovers` after a crash is
  not needed for the tree (the job already ended it) but is for the profile lock and the record.
- **Downloads and the sweep** (`SweepDownloads`) need the reparse-point care above and the rule that
  a file Chrome still has open cannot be deleted.

## The CLIs and the shell they get

**Turn transport.** The user-mode node runs Claude Code over the stream protocol below; Codex and
Grok Build use the line protocol described later in this section. The tests run a synthetic
program that speaks a bounded subset of Claude Code's stream JSON protocol. The node sends the prompt through stdin,
asks the owner about each supported control request, and binds each answer to the original
tool input. A request for unprompted access is downgraded. Unrecognized control messages,
repeated requests, oversized permission inputs and malformed replies fail closed.
The CLI receives only a per-turn local relay token in `TASKTO_TOOLS_TOKEN` when using
taskto tools. The server token stays in the relay and the server still checks each call.

A pending question survives a short tunnel outage in the same process. The existing
ten-minute grace, turn deadline, cancellation, stop-before-start and revocation rules apply.
For a new turn the server applies the owner's account switching preferences first. If the
selected computer is a Windows node that is already offline, the server sends a waiting
notice and waits up to eleven minutes within the request. A stop, an ended request or lost
access ends the wait. On reconnect the server checks the account generation, access,
model revision and CLI availability again before preparing files or starting the turn.
The wait cannot move a turn to another account. It creates no durable queue.

### Before the protected install runs a CLI

`RunWindowsNode` gives the worker no program, so the protected node offers no CLI. Before it is given
any, verify on a real Windows computer, for each CLI: the pinned version, its login storage and shell,
the provider's complete approval coverage, and the signed-in session lifecycle (the service starting
the node in a person's session, a sign-out, a session change and a restart). The synthetic tests
establish none of those properties, and a hosted runner cannot: its interactive token is a full
administrator's, which the node refuses. The accounts are already decided: the node and its CLIs run
as the signed-in person, with the CLIs' own logins kept in the node's private state. The browser on
the protected node waits for the same session check.

### How a CLI starts

The helper (`taskto cli-helper`, `internal/cliworker/helper.go`) starts each CLI through the same
steps on Windows with the Unix pieces replaced: no `Setpgid`, no `execve` (Windows has no `exec`
that replaces a process, so the helper starts the CLI as a child inside the turn's job and waits for
it, passing its exit code), no `dup2` of descriptors, standard handles passed explicitly.

The Windows job package also has a bidirectional exchange for a CLI. It requires an ordinary
token and private configuration, temporary and working directories. Only the three standard
handles go to the CLI. The two pipes have the user's private access list and standard error
goes to the null device. On cancellation, a protocol error or leader exit, the exchange ends
the job and checks for remaining members before returning. That check is for cleanup while
this node holds the job. It never supplies reboot evidence or permits a replacement turn.
The native test uses a filtered process and a copy of the test binary in a temporary folder.

**The environment is built from nothing, as on Linux, and Windows needs more in it.** A process with
an empty environment often fails to start, so the closed list is: `SystemRoot`, `windir`,
`SystemDrive`, `ComSpec`, `PATHEXT`, `USERNAME`, `USERPROFILE`, `HOMEDRIVE`, `HOMEPATH`, `LOCALAPPDATA`,
`APPDATA`, `ProgramFiles`, `ProgramFiles(x86)`, `ProgramData`, `TEMP` and `TMP` (a private directory
of the turn, not the person's), `PATH` built from a fixed list (the system directories, the CLI's own
directory, the Git for Windows directory) and the CLI's own configuration variable pointing at the
node's own config directory under `%LOCALAPPDATA%\taskto\node\cli`. Names are case-insensitive on
Windows, so the builder drops a duplicate that differs only in case rather than letting the
person's own win. No variable of the server, the gate or the credential is in it, and a test lists
them.

**Programs.** A CLI is a path the helper resolves and **holds open** before it starts it (the
counterpart of `openHeldProgram`, `heldprog_linux.go`), with the owner-and-list check above, and it
starts it by absolute path, never by a name searched on `PATH` (Windows searches the current
directory first for some calls; Go's `exec` refuses that, and the helper does not rely on it).
Two Windows hazards need their own refusals:

- **Batch shims.** A CLI installed with npm is `claude.cmd`, a batch file, and arguments given to a
  batch file are parsed by `cmd.exe` in ways that let a crafted argument run something else. The
  helper never starts a `.cmd` or `.bat` with an argument that came from the server or a model:
  the pinned CLIs are started as the executable or the Node program that the shim calls, and the
  install of a CLI that offers only a shim is refused with a fixed reason.
- **Long command lines and quoting.** The limit is about 32,000 characters and Windows hands the
  program one string; the helper keeps prompts in a file, as it already does (`prompt.txt`), and builds the
  string with the standard library's own quoting.

**Codex and Grok Build on the node.** Both run through the same job, environment, working folder and
file protocol as Claude Code, with these differences.

- *Discovery.* The node looks for `%USERPROFILE%\.local\bin\codex.exe` and `grok.exe`, as for
  `claude.exe`, and never for a `.cmd` or `.bat` shim. The same held-program owner-and-list check
  decides whether the program may start, and a CLI is reported to the server as found only when that
  check passes and its approval hook can be set up (below). Antigravity is never offered
  (`CLI.OnComputer`), and OpenCode is not run.
- *Environment.* Built from nothing as above, with `CODEX_HOME` or `GROK_HOME` pointing at
  `cli\<cli><slot>` in the node's private state, and for Grok `GROK_DISABLE_AUTOUPDATER=1`. The
  per-turn local relay token goes in `TASKTO_TOOLS_TOKEN` for either, and the server's token never
  does. The node writes the CLI's `hooks.json` and `config.toml` (Codex) or `config.toml` (Grok) into
  that folder before each turn, replacing what was there, through the private-directory writer.
- *Permission prompts.* Neither CLI asks the node over its standard streams, so each one's
  `PreToolUse` hook runs `taskto cli-approve`, which asks the node over an `AF_UNIX` socket in
  `approve\` under the node's state (a random name per session, removed when the session ends). The
  owner answers in the web app as for Claude, and a conversation's request to allow everything is
  downgraded to asking, as on Unix computers. The hook is a command line that a shell may parse (Codex)
  or a program and arguments (Grok), so the node writes the 8.3 names of the program and the socket and
  offers the two CLIs only when those names contain nothing but letters, digits and `_.:~\-`; with 8.3
  names switched off on a volume whose path has a space, they are not offered. The socket path is at
  most 100 bytes.
- *The prompt.* Codex reads it from standard input, which the node closes after writing it. Grok reads a
  `prompt.txt` the node writes into the turn's private temporary folder, which is removed with the turn.
- *Trust domain.* In user mode every process of the person's account is in one trust domain, as for
  Claude on Windows and for every CLI on the Linux and macOS user modes. The CLI's configuration
  folder, its hook file and the approval socket are writable or reachable by that account, and the socket
  takes the CLI and session named in the request, so neither is an operating-system boundary against
  the account itself, and neither claims to be. The executable check guards against a shim and against
  the file changing between the check and the launch, and it accepts a program the account can replace in
  `.local\bin` for the same reason. What still holds is on the server: its access checks, its refusal of
  allow-all on a computer, and its own rules for each call. The protected install keeps the
  computer's credential away from the account, but it runs no CLI yet, and its CLIs will run as the
  person too.
- *Private files.* The prompt file and the turn's temporary folder are emptied through held handles
  when the turn ends, however it ends, and a cleanup that fails fails the turn with a fixed message.
  The tools relay is started when any offered CLI needs it, so a computer with only Codex or only Grok
  runs turns with taskto's tools.
- *Replay.* A resumed session that the CLI no longer has is retried once as a new one under the rules of
  the other computers: Codex only while it has not yet named a session, Grok only with the fallback
  session the server sent, and the conversation's fresh prompt in place of the resumed one.
- *Sign-in, status and sign-out.* `login --device-auth` runs in the node's own folder for the CLI, with
  its output read for the link and code; Codex's status is `login status`, whose exit code 1 means not
  signed in, and Grok's is whether `auth.json` is in the folder; sign-out runs the CLI's `logout` and
  then empties and removes the folder through held handles, so a junction in it is never followed.
- *Not done.* Codex's usage limits and last-call figures, which the helper reads from its rollout files on
  other computers, are not read on Windows, and the shell each CLI needs is still the CLI's concern.
  Codex's own Windows sandbox, its hooks' shell and Grok Build's Windows build are to be verified on a
  real computer before the pinned versions are said to run there.

**The shell.** There is no `sh`. Each CLI's tools need one, and this is the CLI's concern and not
the node's: Claude Code runs its shell tool through Git for Windows's bash, Codex through
PowerShell, and Grok Build through whatever it brings. The node adds no shell of its own and builds
no shell string from a prompt or a name. What it does: `doctor` reports whether Git for Windows is
present in a location that passes the trusted-program check, and the **capability list the node
tells the server** leaves a CLI out when what it needs is missing, so the server never offers the
person a CLI their computer cannot run. The first slice that runs a CLI checks the pinned versions
of Claude Code, Codex and Grok Build in `deploy/cli-workers.json` for a Windows build, for their
login's storage (a file in their config directory, or Credential Manager, which a dedicated config
directory may or may not turn off) and for their own sandboxes, and any CLI that has no usable
Windows form is not offered, and the note is updated with that.

**The CLI's own login** is the node's own, as on Linux ("sign in once more in its own config
directory"): the person's everyday `.claude` or `.codex` is not touched ([open question
4](paired-computers.md#open-questions-for-the-owner) of the main note).

**Jobs and the stop** are as in [Process trees](#process-trees-and-kill-on-parent-death). Windows uses the same server-side working copy, access checks and file protocol as
Linux. Under the private node state, `work` contains one directory per hash of the pinned
user and identity. A conversation there uses `c<number>\files`. The server can supply only
relative names. There is no path to an arbitrary local or cloud-synced directory. A transfer
reserves its conversation against turns and other transfers until the request ends. A
revocation or session shutdown cancels active transfers.

The node checks each component against the shared and Windows name rules, holds the
conversation directory, and checks opened Windows handles for redirections, aliases,
ownership and link count. The node creates directories and publishes each uploaded file
privately. Each file is flushed and renamed independently, so a failed batch can leave prior
files in place. Collection hashes files through held handles. A bad entry, unreadable folder
or exceeded limit aborts the collection without a final report, so the server cannot apply a
partial listing as deletions. Cleanup marks verified files and empty directories for
deletion through the handles themselves. File events record only the operation or failure.

## Doctor, state and logs

The read-only [installation checks](../internal/wininstall/doctor_windows.go) cover the OS
build, UAC policy, current ordinary token, installed program permissions and contents,
running service and configuration, account records, profile identity and the hidden
account setting. The gate-rights check requires the recorded local SID, an enabled standard
account with a non-expiring password, no local groups and exactly the four deny rights.
Doctor opens the service only for query and read-control. It checks the running
image, session and LocalSystem identity and asks the control pipe for its handshake.
The event source and the service display name must match the install ID. An
elevated process cannot stand in for the signed-in user, so its token check remains
`not-checked`. An ordinary run skips privileged reads and reports `needs-admin`.
The elevated gate-state check validates the gate's directory and file lists. The
credential line checks only that the private, single-link file has a size from 1 to
1024 bytes. It never reads the credential. Both checks use backup access on a temporary
thread token. Creating and removing the gate also require restore access. The
[storage operations](../internal/wininstall/storage_windows.go) refuse unexpected files,
links and leftover update copies. Run setup and removal from the same build in a separate
directory whose files and ancestors only administrators, SYSTEM or TrustedInstaller can
change. A missing or different copy fails the program check.
The installation line is `needs-admin installation` for an ordinary user. For an
administrator, `ok install-complete` describes the intent only. The account, program,
service and credential have separate results. A failed installation line identifies
the last recorded phase without printing the record.

| Code | Meaning |
|---|---|
| `install-missing` | No intent exists. |
| `install-account` | Creation is pending or the account SID has yet to be recorded. |
| `install-recorded` | The SID is recorded. Account protection or gate setup may be incomplete. |
| `install-prepared` | The program, service or its startup still needs verification. |
| `uninstall-pending` | Removal has begun. Only removal can resume. |
| `install-invalid` | The records or their permissions could not be verified. |

The checks the table below names and the install does not yet make report `not-checked`.
`taskto node doctor` prints these checks when a protected install exists.

`taskto node doctor [--server <url>]` keeps its contract: read-only, one fixed line per check, no
path, number or text from a file, and an exit code of the failures. Its codes `ok`, `failed`,
`not-checked` stay; `needs-root` is spelled `needs-admin` on Windows (the web app's list of
translated words gains one entry). The checks:

| Linux check | Windows check |
|---|---|
| systemd runs, first process is `systemd` | the service manager answers and the service `taskto-node` exists |
| Linux 5.11 or later | Windows 10 22H2, Windows 11 or Windows Server 2022 or later (jobs with nesting, `AF_UNIX`, S4U), by build number |
| Yama `ptrace_scope` of 1 or more | **a live probe**: the person's own token cannot open the running node's process for `PROCESS_VM_WRITE`, `PROCESS_DUP_HANDLE` or `PROCESS_QUERY_LIMITED_INFORMATION`, or any of its threads for `THREAD_SUSPEND_RESUME` or `THREAD_SET_CONTEXT`; the check fails when it can |
| the installed program is root's, nobody else writes it, bytes equal the running program | the same through owner and list, and equal bytes |
| the unit file is exactly this version's, with no drop-in | the service's configuration is exactly this version's (binary path, account `LocalSystem`, start type, failure actions, no dependencies), and its security descriptor lets only administrators change it |
| `taskto-node` exists, is not root, is not the caller | the account exists, its SID is the recorded one, it is in no group, it is not an administrator, it has the four deny rights and it is hidden |
| (not present) | the person is not elevated now; UAC is on; for an administrator, UAC does not elevate without asking ([above](#accounts-and-dropping-privilege)) |
| (not present) | the node would run in a session that has a window station (for the browser); Chrome is found and passes the program check; Git for Windows is found for the CLIs that need it |
| root-only: the recorded accounts match; the gate's state directory is the gate's and private; the gate holds a credential; the supervisor answers on the control socket | elevated only: the same, by SID and list; the control pipe accepted the connection and closed it |
| the server's `/healthz` through the egress rules | unchanged |
| the last tunnel state is `not-checked` | unchanged |

Doctor that is not elevated cannot read `%ProgramData%\taskto\node` or the gate's directory, and
prints `needs-admin` for those lines, never `ok`, as before. It adds nothing to a line that comes
from a path, a name or an error's text.

**Antivirus.** A program that starts processes under another account, injects a handle and refuses
inspection by the same user is what endpoint protection looks for, and Windows Defender, or a
company's product, may block it or quarantine the program. The install does not add an exclusion and
never changes the person's antivirus settings. It does not make the program evade detection:
the signature and the plain behaviour are the answer, and `doctor` says "the program was changed or
removed" when the copy is missing, which is how a quarantine looks.

**Logs.** `journalctl -u taskto-node` becomes the Windows event log (source `taskto-node`, the
Application log, `golang.org/x/sys/windows/svc/eventlog`) for the supervisor and the gate, with a
closed list of event ids and no path, name, address or credential, as the Linux log's lines have
none. The node's own log is a file in `%LOCALAPPDATA%\taskto\node\logs`, owned by the person, with a
size cap and rotation, the same content as on Linux. The event source is registered by the install
and removed by the uninstall.

## Risks

- **S4U depends on policy.** The batch-type S4U logon works on `windows-latest` with the batch right
  and is refused without it; a machine whose policy refuses it is not supported
  ([open question 3](#decided-by-the-owner)).
- **The elevation story is weaker than `sudo` with a password.** An administrator's limited token
  can reach the elevated one without a prompt by known routes ([open question 4](#decided-by-the-owner)).
- **Session 0 and session changes are fiddly.** Starting a process into the right session, across
  fast user switching, remote desktop, a locked screen and a sign-out in the middle of a start,
  is where bugs live. The supervisor reads the session id from the token it holds and starts
  nothing if it changed; its tests use a fake of the session API.
- **Two things CI cannot do on a hosted runner.** The runner's own user is an elevated
  administrator, and its session is not interactive in the way a person's is, so the tests of the
  refusal of elevation, of the person's own limited token, and of a window on a desktop need
  either a fake or a harness that makes a second local account and a limited token
  (`CreateRestrictedToken` with the `LUA_TOKEN` flag makes a filtered token from an elevated one
  and is what the tests start a child with). The end to end run of the service starting the node in
  a real session may only be provable on a real Windows computer; the slice that needs it says so,
  and until then it is a documented manual check, as the macOS design has.
- **Antivirus and endpoint protection.** See above.
- **Windows build coverage.** The required Go check includes a native Windows amd64 job and
  cross-builds on Ubuntu for both architectures. Only the native job exercises Windows paths,
  line endings and case-insensitive names. Arm64 has build and vet coverage only.
- **The CLIs' Windows forms may be second class.** Whether each pinned CLI behaves on Windows as it
  does on Linux is an unknown until the spike; a CLI may be unavailable there at first.
- **No Windows server install.** This note is about the computer a person pairs, not about the
  server, which stays Linux (its container and the Compose install). Only `taskto node` and its
  helper are built for Windows.

## Decided by the owner

The owner answered these on 2026-12-15:

- **1, the supervisor as `LocalSystem`:** yes, as on Linux, with the same narrow scope.
- **2, the node runs only while the person is signed in:** yes.
- **4, people who are Administrators:** option **(b)**. Accept them, refuse only when UAC is off or
  elevation is silent, say in the consent text that on Windows an injected command may gain
  administrator rights without a prompt, and add a doctor line for it.
- **3, how the supervisor gets the gate's token (2026-12-17):** a **batch-type S4U logon**, with
  `SeBatchLogonRight` granted to `taskto-node` only (replacing its batch deny) and the network,
  interactive and remote-interactive denies kept. The spike showed the service-type S4U logon is
  refused on the runner (`0xc00000a7`). The password stays random and discarded, and there is no
  LSA-secret fallback; if a machine refuses the batch logon, the node is not supported there.
- **5 to 10:** the defaults below hold. For 7, the same acceptance as
  on Linux, with the write-through rename standing in for a directory sync. For 10, keep.

The questions as they were asked, with their defaults:

1. **The supervisor as `LocalSystem`.** It needs `SeTcb` and `SeAssignPrimaryToken` to start a
   process in the person's session and as the gate's account, as strong as root. The 2026-11-29
   decision accepted a root supervisor on these terms for Linux and macOS. **Default: the same
   decision holds for Windows, with the same scope.** Confirm?
2. **The node runs only while the person is signed in.** A sign-out ends their turns on that
   computer (a reply says so, and the server replaces the turn when they sign in again, within the
   existing replay rules). The alternative, a node with no sign-in, has no access to the logins and
   the cookies that Windows protects with the person's keys, so it is not offered. **Default: only
   while signed in.** Right?
3. **How the supervisor gets the gate's token.** The note proposes an S4U logon, with no stored
   password, and falls back to a password kept in an LSA secret if the spike shows S4U does not
   work. Is a stored password, readable only by `SYSTEM`, acceptable as the fallback, when the main
   note's rule is that the person's computer holds no secret outside the gate?
4. **People who are Administrators.** UAC is not a security boundary, and most people's own
   account is an administrator. Options: **(a)** refuse a computer whose person is in
   Administrators, which makes the node unusable for most laptops; **(b)** accept it, refuse only
   UAC off and silent elevation, and say in the consent text that on Windows an injected command may
   gain administrator rights without a prompt; **(c)** ask the person to use a standard account for
   it. **Default: (b), with the text and a doctor line.** Which?
5. **Signing.** An Authenticode certificate (cost, and who holds the key) makes the program
   installable without SmartScreen's warning and improves antivirus reputation. It is not a
   boundary. **Default: sign the release build; an unsigned source build still works.**
6. **Clipboard.** The job blocks writing the clipboard and allows reading it, because tools read it.
   An agent can then read what the person copied. Block reads too (some tools break)? **Default:
   allow reads.**
7. **The credential's accepted limit** (a removal that did not reach the disk) was accepted for
   Linux ([the main note](paired-computers.md#taskto-node-doctor---server-url)); on Windows the
   rename with write-through is the closest thing to a directory sync. Same acceptance?
8. **Edge as a browser.** Search only for Chrome, or also Edge (installed on every Windows
   computer, so a person with no Chrome could use a browser at once)? **Default: Chrome only, `--chrome`
   to choose another.**
9. **Windows on Arm and Windows Server.** Build for `windows/arm64` as well as `amd64` from the
   start, and support Server 2022 (no interactive person, so only with a remote desktop session)?
   **Default: both architectures, Server only as far as it works, no promise.**
10. **Domain-joined and managed computers.** A group policy can forbid new local accounts, deny
    service logon rights or disable S4U. Like Linux without administrator rights, the node is **not
    supported** where the install cannot be made, with a doctor line that says which. Keep?

## Proposed slices

This is the plan as it was written, with notes on what was built; the status at the top of this page
says what works now.

Each is one pull request, standing on `main`. CI runs on **GitHub-hosted** `windows-latest`
runners only (never a self-hosted runner); the runner is an elevated administrator and not a
person's session, so a test that needs anything else makes it itself, as said under
[Risks](#risks). `go vet` and `go build` for `windows/amd64` and `windows/arm64` also run on the
Linux job, so a build break is caught there.

1. **Build and CI for Windows (implemented).** The GitHub-hosted jobs build `./cmd/taskto` and
   vet the command, agent runtime, CLI worker, browser and node packages. The Windows job tests
   the portable protocol and browser checks and the command refusals. In this slice each `taskto node`
   command exited with status 1; the later slices made them work.
   The Windows build accepts `-version` and refuses all other work before touching any state.
2. **`winsec`: owners, lists, private directories, safe opens.** One package for the SID helpers,
   the `private` and `owned, not writable` checks, creating a file or directory private, opening
   without following a reparse point, the names refusal, the atomic write and the exclusive lock.
   Tested on `windows-latest` against a real NTFS volume: a junction, a symbolic link, a mount point,
   an alternate data stream, a reserved name, a hard link, a list with `Everyone`, and a rename
   against a held file. About 600 lines.
3. **Jobs and the CLI helper's process side.** `proc_windows.go` for the CLI worker and the browser:
   the job with kill-on-close and the UI limits, the environment builder, the restricted token, the
   instance value, `GetProcessTimes` and the wait, the stop sequence, and the held-program check for a
   CLI and its `.cmd` refusal. Tested with the fake CLIs of `internal/cliworker/clitest`: a child
   and a grandchild are in the job; closing the **node's handle ends them**
   (close the node's handle and show the grandchild is ended; the job is cleanup and no replay test depends on it); a command cannot
   break away; the environment has exactly the closed list. About 650 lines.
4. **Privilege checks (implemented separately).** The node's own token checks (elevated, elevation type, privileges, groups),
   the UAC settings read, `internal/privcheck` for Windows. `Ordinary` checks the token alone.
   `CheckNode` also requires a nonzero session and a readable UAC policy that prompts. A filtered
   child on a hosted runner tests token handling only. The signed-in session and machine policy
   still need checking together on an interactive computer. Native coverage includes the following: on the runner the elevated token is
   refused; a child started with a `LUA_TOKEN`-filtered token passes; registry reads are behind an
   interface and the three settings are table tested. About 350 lines.
5. **The link between the gate and the node.** The pipe created before the node, the identity
   frame with a process id, session and SID, the connection check against the kernel's facts, the frame reader without
   per-message credentials, and the control pipe with its elevation check. Tested in one process
   tree on the runner, with a second process of the same account as the attacker: it connects and is
   refused without receiving a byte, is closed at the deadline and cannot starve the real node of
   an instance; it cannot create a second instance of the name; it cannot learn the name before the
   pipe exists; a client with a wrong process id, creation time, SID, session or an elevated token
   is refused, **and the real node passes every step and is served**; and **it reads the node's command line and environment with the strongest access
   it can get and finds nothing that lets it pass the gate's check**. Slice 6 adds that
   it cannot open the node for `PROCESS_QUERY_LIMITED_INFORMATION`.
   About 700 lines.
6. **The node's process descriptor and the supervisor's starts.** Starting the node in a given
   session with the person's token and the process, thread and default lists, the volatile key and `--previous gone` or `unknown`, starting the gate with the S4U token (the
   spike's outcome, a batch-type logon, is above; there is no fallback, by the owner's decision), the session watcher,
   the doubling restart. Tested: on the runner a second local account made by the test stands in
   for the person, a child in its own token cannot `OpenProcess` the node for `VM_WRITE`,
   `DUP_HANDLE`, `TERMINATE` or `QUERY_LIMITED_INFORMATION`, and a call of `NtQueryInformationProcess` for the command line on a handle it opened with the most it can get fails; session changes are driven through a fake of the session API.
   About 750 lines.
7. **The service and the install (wired; the gate and the node launch).** `taskto node install --protected`,
   `supervise`, `update`, `uninstall` and `doctor` are wired and tested end to end on
   `windows-latest`; the supervisor now starts the gate (a batch-type S4U token, the inherited
   pipes, `taskto node gate`) and the node (`taskto node run`); `taskto node pair` through the control pipe, the event log and the `--protected` flag are built (see the status above); what remains is an end-to-end run of the node in a
   person's session on the runner (its interactive token is a full administrator's, which the
   node refuses). `svc` for `taskto-node`, `CreateService`, the account made with
   the deny rights, the records with SIDs and the profile's id, the copy of the program, `uninstall`,
   the update by rename. Tested end to end on `windows-latest` as an elevated user: install, the
   service starts, uninstall removes the account only when its SID is the recorded one and the
   state, and a second install is refused; every step run twice. About 750 lines.
8. **Doctor, state and logs (partly built: the event log, the live probes of the gate and the node, the node's state check).** The check table above, the event log, the node's state under
   `%LOCALAPPDATA%` with its private checks. Tested: each check passes on a good install and fails
   with the one fixed line when its cause is made (a drop of the SID, a changed list, UAC off in a
   fake registry), and a doctor with no elevation says `needs-admin` and never `ok`. About 600 lines.
9. **The CLI turn on a Windows node.** The platform value for the replay rule, the helper's
   start sequence, the capability list that leaves a CLI out when its needs are not met, the working
   folder of files with the names refusal. Tested with the fake CLIs end to end through the real
   tunnel and a fake server, as `node_cli_e2e_linux_test.go` does, plus the replay on a node restart.
   About 700 lines.
10. **The browser on a Windows node.** Chrome's discovery, the handle form of the pipe, the profile
    and its checks, the session check, the job, the record file. The filter, the guard and the
    network flags keep their tests, run on Windows. Tested: the real-Chrome tests of the Browser
    workflow, run on `windows-latest` where Chrome is installed, headless where the runner has no
    window (the pinned Chrome version and the pipe flag are checked in that run), and the
    private-address refusals through a real Chrome. About 700 lines.
11. **Packaging and the notes.** The signed build in the release workflow (when the owner decides),
    the installer entry point and a `winget` manifest if wanted, the `docs/install.md` section, and
    this note moved from design to status. Tested: the release workflow's own run produces a signed
    `.exe` that `Get-AuthenticodeSignature` accepts. About 300 lines.

A **spike** before slice 5: S4U against the supervisor; `--remote-debugging-io-pipes` on the pinned
Chrome; which of the three CLIs run on Windows and how they store a login; and whether a hosted
runner's session lets `WTSQueryUserToken` and a window work. Its output is a short note appended to
this one; it is not a pull request of code that merges.

## Notes on the native operations

The installer's Go code carries no comments; what a reader would otherwise find beside a call is
here.

- **Entry points.** `InstallLocal` and `UninstallLocal` are the only entry points to the native
  operations. They go through the same terminal check and exclusive lock as the recovery engine.
  `taskto node install --protected` and `uninstall` dispatch to them. The terminal's user and the installation stay fixed across
  every platform call. Removal needs only an elevated administrator, even if the original person
  can no longer sign in.
- **Messages.** The doctor never prints a string from a record or from the operating system, only
  its fixed lines.
- **Event source.** The registry values match `eventlog.InstallAsEventCreate` plus the owning
  installation. A staging key can contain a prefix of these writes after an interruption.
  `RegRenameKey` with a nil subkey renames the open key without replacement.
- **The account.** `USER_INFO_1` supplies the comment in the same SAM operation as the creation.
  `LG_INCLUDE_INDIRECT` catches indirect membership in an administrative group. The account's
  flags are the `USER_INFO_23` ones (normal account, password does not expire); Windows may also
  set `UF_SCRIPT` on a local user, and a subset of the rights is accepted during an interrupted
  setup or removal, never an additional right. `NetUserDel` takes a name, so the name is resolved
  again after the last cleanup step.
- **The service.** The display name and the disabled start are written in `CreateService` itself,
  and one `ChangeServiceConfig` switches the name and the start type together at commit. The
  security descriptor is applied first: only an initial, stopped, disabled service may still have
  the SCM's default descriptor, and a foreign owner or non-administrative management rights are
  rejected even there. A service trigger can start the service outside the configured start
  policy, so the check refuses one. The hosted runner has no paired computer service, so its
  tests use query handles only. The supervisor check only asks whether the name exists and never
  connects to an unverified server.
- **The gate directory.** It is prepared with a disposable thread token: neither the process token
  nor the gate's ACL changes, and a locked goroutine that exits retires its thread, including when
  reverting the impersonation fails. The test uses a protected parent in the test directory and
  the runner's own SID.
- **The gate's files.** `InspectGate` reads file metadata only, and a missing credential is normal
  before pairing. With backup access an empty DACL could pass the ordinary privacy check even
  though neither the gate nor SYSTEM could use the object, so the exact list is required. Every
  checked file is held until the whole inventory has passed, and the walk never recurses, follows a
  link or deletes a later occupant by name. `RemoveInstalled` compares and retires the protected
  program copy on one handle.
- **The provisioner test** exercises the concrete provisioner against temporary NTFS paths; the
  SAM, LSA, session, service, event source and pipe operations are all substitutes.
- **Update preflight.** The program directory's every ancestor up to the drive root, and the
  running executable's every ancestor, must be owned by Administrators with the same checks as
  install (`checkOwnedAncestors`); a failure is `ErrConflict` before anything is staged or the
  service is touched. A service that is already stopping is handled like one the update stops: the
  process handle is taken from the first query that shows a process, and the files are replaced
  only after both the stopped status and the process's exit.
