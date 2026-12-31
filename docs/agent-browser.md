# Agent browser: a browser per user, a live view and hand-over

The agent can use a real browser for the user, and the user can step in when a site needs
them. This note is the design. It builds on the CLI workers' OS boundary
([cli-workers.md](cli-workers.md)): the browser runs in the same worker, as the same
Unix user, under the same rules.

The design in short:

- a headed browser on a virtual display per user;
- a channel to the browser that only that user can open;
- a live view over VNC, shown with noVNC in the page;
- an "ask for help" step with Take over, Done and Not now;
- stopping the browser when idle.

## What the user gets

- **A personal browser.** It has its own profile, kept between runs: cookies, logins and
  history. It runs headed on a virtual display, since sites block headless browsers more often.
- **A live view of it in the page.** It is a VNC stream drawn by noVNC, not a screenshot loop.
  The user can look on while the agent works, or take over with mouse and keyboard. While they have
  taken over, the agent can't move the browser ([below](#who-has-the-browser)).
- **Hand-over.** On a login, captcha or 2FA the agent calls `browser_help` and ends its turn.
  The owner is [notified](api.md#notifications) when the chat isn't in front.
  The page shows a card with **Take over** (opens the live view), **Done** and **Not now**.
  Done or Not now sends a message to the conversation, so the agent carries on from there.
  The card says in one line that the agent is waiting; what Done and Not now do is the
  description of each button. Exactly one button is the primary action: Take over while the
  live view is available, Done once the person has taken over (or when there is no live view).
  Sending the reply gives the browser back.
- **A testing browser.** It is clean and headless, with no profile: a new temporary one each
  time it starts, deleted when it stops. It is for trying apps, with nothing of the user's in it.

Both stop after a few idle minutes (default 5) and start again on the next request. An open
live view counts as use.

A live view lasts as long as the login that opened it. The session is checked when the
WebSocket opens, and again every few seconds while it is open (`auth.Service.WatchSession`), and
the auth service also ends the views of an account at once when it is disabled and of a login when
it is signed out or replaced by a password change or reset: a closed login can't go on typing into
the user's browser.

## Processes and the OS boundary

```
browser page ── WebSocket /api/me/browser/live (session, Origin check) ──▶ Go server
                                                                            │
         container mode: HTTP upgrade on the worker's socket (only the server opens it)
         local mode:     the worker in the server process
                                                                            ▼
                                                                         worker (Go)
              helper as the user (taskto cli-helper), one per process ──────┤
                                                                            ▼
   Xvfb :N ◀── Chromium (CDP on fds 3/4: a pipe the worker holds) ── x11vnc ── <home>/r/vnc.sock
```

- **Everything runs as the user's Unix user.** The worker starts Xvfb, Chromium and x11vnc
  through the helper, like a CLI turn. The helper prepares the user's browser directories and
  execs the program with a clean environment. The worker, as root, never opens a path in a
  home, so a user's symlinks can't steer it. There is no sudo and no setuid program, and a
  browser process has no capabilities.
- **Per-user directories** are in the user's own directory (mode 700). `browser/profile/` is
  the personal profile. `r/`, beside `browser/` in the home, holds the X cookie, the VNC socket and the browser's
  `$TMPDIR` (Chromium's singleton socket): a short path, since a Unix socket's is at most 104
  bytes on macOS and 108 on Linux. `browser/testing-*/`
  is the testing browser's throwaway profile.
- **Driving the browser.** Go speaks the Chrome DevTools Protocol to Chromium over
  `--remote-debugging-pipe`, a pipe the worker holds. Chromium has no debugging port, so no
  other process can reach it.
  - Playwright isn't used. It would need Node in the worker and a debugging endpoint. The
    rules allow no new Node service, and a TCP port in a shared container is reachable by every
    user.
  - The CDP client is small: commands, replies and the few events we wait for.
- **The display** is Xvfb with `-displayfd` to choose a free display. `-auth` takes a random
  cookie in `r/` (mode 600). `-nolisten tcp -nolisten local` leaves no TCP socket
  and no abstract socket, and an abstract socket has no permissions. The socket in
  `/tmp/.X11-unix` is world-reachable, as on any system, but it refuses a client without the
  cookie (checked: another user's X setup is refused).
- **VNC.** x11vnc serves the display on `r/vnc.sock` only: `-unixsock`,
  `-rfbport 0` and `-rfbportv6 -1`. With `-rfbport 0` alone, and even with `-noipv6`, x11vnc
  0.9.17 still listens on TCP 5900 over IPv6, where any user could connect (checked). The
  isolation tests check that the browser's processes listen on no TCP port. There is no VNC
  password: the socket's directory (mode 700) is the lock.
- **The live view's bridge.** For each live view the worker starts the helper as the user. The
  helper connects to the user's own `vnc.sock` and copies bytes between it and its stdin and
  stdout. The worker joins that to the server's connection.
  - The browser page never reaches the worker. Its WebSocket ends at the Go server, which
    checks the session and the Origin, then asks the worker for that user's stream.
  - Cross-site WebSocket hijacking is blocked by the Origin check. The upgrade is a GET, which
    the CSRF guard doesn't cover.
- **Chromium's sandbox.** Inside the worker container, Chromium runs with `--no-sandbox`. Its
  sandbox needs user namespaces, which Docker's default seccomp profile refuses to an
  unprivileged container, and `no-new-privileges` rules out the setuid sandbox. So a renderer
  exploit gets the user's Unix user: exactly what a CLI turn already has, inside the same
  boundary. That includes everything in the user's own directory, their CLI logins among
  them, but nothing of another user's, nor the worker's root (no capabilities, no setuid
  program). In local mode the sandbox stays on.
- **Profile lock.** Chromium refuses a profile whose `SingletonLock` names another host, which
  a recreated container is. The worker guarantees one personal browser per user, so the helper
  removes stale `Singleton*` files before it starts Chromium.
- **Stopping.** `Browser.close` over CDP first, so cookies are written. Then each process
  group gets SIGTERM, and SIGKILL after 5 s. The worker records the groups like turns. When it
  starts, it stops what an earlier worker left: by uid in container mode, by recorded group in
  local mode.
- **Limits.** At most `-browser-max` browsers run at once (default 4). A start over the cap
  stops the least recently used browser that has no live view open. If every one has a live
  view, it is refused. At most 4 live views of one browser are open at once.

## Modes

- **`-browser`** (default `off`) turns the feature on. It needs CLI workers, since the worker
  is the boundary. It is usable under the same rule as they are: container mode, or local mode
  on a one-user instance (`local-unsafe` for development). The mode is settled once, at start,
  before the browser is checked: with no `-cli-workers` set, `-browser` takes the default
  (`local`), and on a server that could act as root, where the default is `off`, the server
  refuses to start and asks for `-cli-workers container`. An explicit `-cli-workers off` with
  `-browser` is accepted as it always was.
- **Container mode.** The worker image adds Debian's `chromium`, `xvfb`, `x11vnc` and
  `fonts-liberation`. The worker reports whether it has them (`GET /available`).
- **Local mode.** The browsers run in the server process (`browser.LocalHost`), as its own OS
  user, in each user's CLI directory (`<data>/cli/h<home>/browser`, [cli-workers.md](cli-workers.md#accounts-and-their-homes)). That is the same boundary
  the helper gives CLIs in this mode, which is none between users, hence the one-user rule.
  - The personal browser needs `chromium` (or `chromium-browser`), `Xvfb` and `x11vnc` on the
    PATH. The testing browser needs only Chromium.
  - On macOS only the testing browser can work, through `-browser-chromium` pointing at a
    Chromium or Chrome binary.
  - The sandbox stays on, so a server running as root can't start Chromium in this mode.

- **Computer mode** (a person's own paired computer, behind the operator's `-paired-computers`).
  Each person chooses where their agent browser runs: this server (the modes above), or one of their
  own confirmed computers (in the browser panel of a conversation). The choice is read from
  the database on every call; choosing a computer asks for the password again (and the second-step
  code), choosing the server asks nothing. The browser then runs on that computer as its own
  Chrome, headed on the person's screen, with a dedicated profile that keeps its logins on that
  computer, behind a filter that refuses that computer's local network and private addresses (a public
  address that the network routes into a private one isn't recognised). There is no live view: the
  panel says "Running on" the computer, the hand-over card says to look at its window, and the
  tools' notes (`browser_help`, the sign-in note) say the page was raised in the browser window on
  the person's own computer; no note names the computer. An offline, removed or display-less
  computer is answered with its own code (`browser_node_offline`, `browser_node_gone`,
  `browser_no_display`), and nothing falls back to the server's browser. How it works and what it
  trusts is in [paired-computers.md](paired-computers.md#the-browser-on-a-node).
- **Desktop host** (`browser.DesktopHost`, the node's browser on a person's own computer; see
  [paired-computers.md](paired-computers.md#the-browser-on-a-node)). It runs one
  Chrome or Chromium, found by `browser.FindChrome` (an absolute path that, after links, is not
  under the working directory, not writable by group or others, and owned by root or the user;
  the host checks it again before each launch and each version probe), with the sandbox on and no
  Xvfb, x11vnc or live view. The personal browser is headed on the display the host's `Display`
  function gives (a closed list of variables, of which `DISPLAY` or `WAYLAND_DISPLAY` must be one) and is
  unavailable without one, and it leaves Chrome's own choice of where sign-ins are encrypted (the
  desktop's keyring) alone; the testing browser is headless with a throwaway profile and the basic
  store, as it keeps nothing. Every directory under
  the state directory is checked (a real directory, the user's, mode 700, never a link) and the
  files in them are opened through an `os.Root`. Password saving and autofill are turned off in
  the profile's preferences before every start; the other settings, numbers included, are kept as
  they were, and preferences too large to read stop the start instead of being replaced. Downloads go to a fixed folder per browser kind,
  and files there older than 7 days are removed by `SweepDownloads`. A headed personal browser
  stops 30 minutes after the last agent action, the testing one after 5. A tab whose page is not
  `http`, `https` or `about:blank` (browser-internal pages, `file:`) is refused by `browser_snapshot`,
  `browser_click`, `browser_type`, `browser_press` and `browser_help`, on every host, and
  `browser_tabs` lists it by its scheme alone. The snapshot script reads the page's own scheme again (a tab that moved to such a page after
  the check is answered as no tab, nothing is read), a click cancelled after the button was pressed
  releases it, and the search for an installed Chrome says why a candidate was refused (a program
  others can change, a folder it can't read) instead of only that none was found.

  **Process records and leftovers.** Each browser kind has a record in the state directory's
  `browser` folder, `personal.pid` or `testing.pid` (the process group, the leader's start time, the
  boot id, the profile path and the identity of the lock file (device and inode); written through a temporary file, synced
  and renamed, and read back strictly: anything else than one small regular file with those five
  fields, each once, is a damaged record and refuses the start, nothing is signalled), and an
  exclusive lock, `personal.lock` or `testing.lock`, that the host holds while the browser runs and
  that the system drops when the process dies; the record carries the identity of the lock file it
  was published under, and the running host keeps that file open, so no other file can have it:
  a lock file that was replaced while a browser still runs, even by a copy of the same bytes, is
  noticed. A recorded group that is still the recorded one is then not signalled and the start is
  refused (`ErrLockReplaced`); the person stops it or removes the record. A host also refuses a
  second claim of a kind it holds, so a refused call never replaces its bookkeeping. Record keys
  must be exactly the five names, each once. Chrome never runs before its record is on disk: it starts as a shell that waits for a
  byte on a private pipe, and only then replaces itself with Chrome (same process, same start time,
  environment cleared to the closed list), so a node that dies first leaves nothing running. The
  launch is in its own session, so no other process of the node can join its group. Before each
  start (and in `StopLeftovers`, for the node's own start) the host takes the lock, so a record of
  a browser that another live process owns is never touched, and then looks at the record: another
  boot, a group that is gone, or a leader with another start time only drops the record and signals
  nothing; the recorded group with its leader still running is stopped (`TERM`, a grace period,
  then `KILL` only after the group is shown again to be the recorded one: a leader that is gone or
  can't be read at that moment is not signalled, the record is kept and the start refused); a group whose leader is gone
  but that still has members is not signalled, because nothing shows it is the recorded one: the
  start waits for the grace period for it to end (Chrome's helpers exit with the browser process,
  and a node killed with `SIGKILL` leaves them a moment), and if it is still there the record is
  kept and the start is refused; an unreadable state (a permission error that the next paragraph
  doesn't explain) keeps the record and refuses too. Only the
  recorded group number is ever signalled, never a name. When a browser stops, the Manager stops
  the whole group even after the leader has exited, and the record and the lock go only once the
  group is gone; a group that survives `KILL` keeps its record, and the lock is released all the
  same: the kept record, not the lock, makes the next host check the group again and refuse an
  unverified start. A record larger than the 1 KiB it may be read back at (a very long state
  path) is never published: the start fails before Chrome is released. The boot id is the boot
  session (`/proc/sys/kernel/random/boot_id`, `kern.bootsessionuuid`), which a change of the
  clock does not move. The profile's `Singleton*` files are
  removed only after that sweep, and only when `SingletonLock` names a process of this computer
  that no longer exists (`hostname-pid`, split at the last hyphen); a live process, another
  computer's name, a malformed value or an unknown state keep them and refuse the start
  (`ErrProfileInUse`), for the testing profile too. The Chrome version probe runs in its own process
  group, which is killed when the probe fails, on its deadline or when a child holds its output.
  A real or effective user id of root, or two that differ, refuses every path that can sweep
  (`Start`, `StopLeftovers` and `Clean`). Limits: a signal can race the death of the last group
  member and the reuse of its number (as every process-number tool can); a record is a file the
  person's own processes can write, and the host never runs as root, so a forged record can at most
  stop another process of the same user; a lock file and its record both removed while the browser
  runs leave nothing to sweep, and the profile's own `SingletonLock` still refuses a second Chrome;
  the state directory replaced by the person's own processes between the claim and the launch
  (Chrome opens its profile by path, as on every host); a Chrome that someone else starts on this profile, or a
  process that leaves the session on purpose, is outside what the host can see.

  **Processes that are ending, on macOS.** A signal to a group whose last processes are exiting or
  dead is answered there with "not permitted" (`EPERM`), the same answer as for a live process of
  another user, until the system has finished with them. In 257 measured stops of a real Chrome on a
  loaded Intel Mac this happened 3 times: one renderer was left, already exiting, and was gone
  0.6, 5.9 and 10.0 seconds after the stop had returned; no live process was left. So on `EPERM` the host reads the
  group's processes (`kern.proc.pgrp`) and calls the group **ending** only when there is at least one
  and each is dead, or marked as exiting and this user's. Both facts are needed: a process is marked
  as exiting while its other threads may still run, and the system stops finding it for signals only
  once its last thread has left the program, so together they show that no code of it runs any more.
  Anything else, an unreadable list included, stays unknown. A stop gives an ending group its grace
  to go and then counts it as ended: the testing browser's record and profile are removed. The personal
  browser's record is kept, because the system may not have closed the process's files in the
  profile yet: the next start gives the group the grace period to go, and then goes on.

## The server itself is out of reach

The agent asks its person before it does certain things, and the person answers in the web app. An
agent's browser that is signed in to the same server could give that answer itself. So the agent's
browsers, the personal and the testing one, can't use the server they work for, in two lines.

**1. The connection.** `browser.Own` ([`internal/browser/own.go`](../internal/browser/own.go)) is the
list of the server's own addresses, each a host and a port. Another site still opens, and so does
another port of the same host, with one exception: a public URL on port 443 refuses port 80 of that
host too, since it usually only redirects there. In local mode the port the server listens on is
refused on every loopback address (all of `127.0.0.0/8`, `::1`, `localhost` and names under it), even
when another program is listening on one of them. An IPv4 address is refused in its IPv6 form
(`::ffff:127.0.0.1`) too. An own address is refused where the connection is made, so it doesn't
matter whether the address was typed, linked, redirected to, or asked for by a frame, a script, a
WebSocket or a worker:

| Where the browser runs | What is refused | Where |
|---|---|---|
| Local mode | the public URL, and on the port the server listens on: the loopback names and addresses, the machine's name and its addresses | Chromium's own resolver (`--host-resolver-rules`) |
| The CLI worker | the public URL | the same |
| The CLI worker, [routed through a computer](#routing-through-a-paired-computer) | the public URL | the server, before the computer is asked (`internal/nodes/homeroute_serve.go`) |
| A paired computer | the public URL | the filter in front of Chrome, which already refuses private addresses |

The server sends its list to the worker and to a computer with each request (`X-Taskto-Own-Address`);
an entry that isn't a host and a port is refused, so it can't carry another rule. An own address that
a tool asks for is refused before a browser starts, and a tool whose tab ends on one answers the same
`browser_own_server`, in words that tell the agent to use its taskto tools instead. A server with no
public URL blocks only its local addresses, and only in local mode.

**2. The sign-in.** A list of addresses can't be complete: the server may answer under a name it
doesn't know, or on the address of a proxy that other sites share. And a profile may hold a sign-in
from before this rule. So before every tool except `browser_tabs`, the server asks the browser which
taskto sign-ins it holds. The browser answers with SHA-256 hashes of the session cookies' values,
from every window, private ones included, whatever address they were made under. The ones that are
sessions of this server are ended, for whichever account, with an `agent_browser_login_ended` event,
and the tool is refused once with `browser_own_login`. The next call goes on. A sign-in to another
taskto server isn't one of this server's sessions and is left alone.

What was made with that sign-in ends in the same transaction: the desktop app's sign-ins approved
with it, the access tokens and assistants' connections made with it, what those desktop sign-ins made
in turn, and a desktop code or an assistant's approval not used yet. The event says how many, and each
token is also an `access_token_revoked` in its own workspace's log. Each of them remembers the session
that made it (`made_by`), which no route returns. A sign-in that ends in any other way, such as signing
out, expiry or a password change, leaves what it made as it is.

The server asks again after the tool, without starting a browser that was stopped meanwhile. A
sign-in that the tool caused is ended at once, and the answer is `browser_own_login` in words that
say the action may have happened. The two looks and the action between them are one turn: the calls
for one person's browser, from whichever chat, wait for each other, as long as each call itself may
last ([`internal/agentbrowser/turns.go`](../internal/agentbrowser/turns.go)). The tabs' list, the
other browser, starting and stopping the browser and watching the live view don't wait for a turn.
[Taking control](#who-has-the-browser) in the live view does.

If the browser can't answer before an action, nothing is done: a computer whose taskto program is
older than this rule gets `browser_node_outdated` until it is updated, and an older CLI worker
`browser_worker_outdated`.

**What stays uncovered.**

- The server's pages can still be opened under a name or address it doesn't know. Only its public
  pages and the sign-in page are there. With `sign_in_host_check` on `refuse`, which a new server with
  a public URL starts with, nobody can sign in there at all
  ([install.md](install.md#the-addresses-people-sign-in-at)). While it only warns, or with no public
  URL, a sign-in there is ended before the agent's next action, with the exception below.
- What a sign-in there made before the server remembered it has no link, so it stays until the person ends
  it in their settings. So does what it made if that sign-in was signed out, or replaced in the same
  browser, before the server found it: by a new sign-in, a desktop sign-in finished there, or a
  password change or reset.
- Anything else done with that sign-in stays: a new password, an invitation, a computer paired. The
  person is [told](#what-the-person-is-told) and undoes what they didn't mean to happen. A token or a
  connected assistant the person already had can't be given more with the sign-in alone: that asks for
  the password ([api.md](api.md#patch-apiworkspacesworkspacetokenstoken)).
- A sign-in is found when its reply has arrived. One whose reply arrives between the look and the
  action can still be used for that one action, and only on an address of the server that the first
  line doesn't refuse. It is ended right after the action.
- Behind a system proxy, in local mode or where a managed Chrome policy sets one, the proxy resolves
  the names, so the first line doesn't cover the public URL there. The second line still does.
- A page [published](publishing.md) by this server can't be opened by its agents' browsers.
- After a change of the public URL or of `sign_in_hosts`, a browser that is already running keeps the old list until it
  stops. The second line covers that time.
- This is about the agent's browser only. A coding agent's shell runs as the same system user as that
  browser and, on the person's own computer, as the person: a command that is allowed there can read
  what that user can read, a browser's files included
  ([agent-safety.md](agent-safety.md#3-permission-prompts-unless-the-user-turns-them-off)).

### What the person is told

Each sign-in that is ended makes one notification (`sign_in_found`) for the person whose sign-in it was,
in the transaction that ends it: without the notice nothing ends, and a sign-in that is already gone makes
none. It says that a sign-in was ended and leads to **Settings → Sessions**. A push says no more than
that, and it is never emailed. A person who is in no workspace gets the report without a notification.

The report there ([`GET /api/me/found-sign-ins`](api.md#get-apimefound-sign-ins)) says when the sign-in
was made, how many desktop sign-ins and tokens ended with it, and what it did, each action with the
screen where it is undone or whom to ask. The actions are grouped by kind with their number, and every group
and every older report can be read to its end, so a sign-in can't hide one action behind many others. Nothing more is undone by the server. A report is kept for 180
days.

What it did is read from the [audit log](audit.md): since migration 0407 an event keeps the internal id
of the login it was made with, or of the login that made the access token it was made with
(`audit_events.session`, which no route returns). A desktop sign-in that ends in another way hands its
events to the login that made it. The report holds the events of the found login and of everything that
ended with it, only those where the person is the actor, and names only things of their own.

A change of "allow everything" says whether it was turned on or off and opens the chat it was changed in,
whose id the event keeps since migration 0410 (`audit_events.conversation_id`, which no admin reads). For an
older event, and for a chat that was deleted, is in Trash or can't be opened by the person any more, the report
says so and has no link. The other actions about a chat open it under the same conditions, and otherwise lead to
Conversations, where Trash is.

It can't show everything, and says so:

- anything done before the server had migration 0407 or began to record that kind of action, or older than
  the audit log is kept;
- what was read;
- changes that aren't audited: messages, documents (skills kept in folders included), boards, files, apps and
  app records; the settings of a single chat, such as its model, account or skill folder; and the person's
  name, language, time zone, notification choices, desktops, Home and the names of their accounts and
  computers. What stays and changes what the agent does later is audited, without its text or name: their own
  skills and agents, allowed folder skills, memory notes, the defaults of new chats, routines and the order of
  their coding agent accounts;
- what an agent, a chat or a routine started then did by itself, and what finished in the background
  later, such as a computer that completed its pairing;
- a sign-in that was signed out, or replaced in the same browser, before the server found it: it is never
  found, so there is no report.

## Routing through a paired computer

The server switches it on only when it runs `-paired-computers` and `-browser`: `cmd/taskto` then
installs the route wrapper (`agentbrowser.WithRoutes`) in place of the guard that only enforces a
saved choice, and, with the container worker and a `unix:` `-cli-proxy-listen`, serves `home.sock`
in the proxy's directory under the server's drain (a start waits for the worker to make the
directory; shutting down ends every open stream and every connection that has not finished its
preface, and removes the socket). Without both switches the browser behaves as it did and a saved
choice is still refused. A routed start also needs the chosen computer to report the home
connection (`X-Taskto-Home-Connection` on its health reply, kept with the tunnel that sent it) and
the socket to be served; enabling needs the same, except that a computer that is offline can be
chosen. The check is made when a start is admitted, from one tunnel's state; a start that passed
and then meets an older computer that replaced the tunnel launches a browser whose every connection
the server refuses (`502`), never one that goes direct. Losing the report is not a revocation: the
browser's grant stays, and its connections work again on the next tunnel that reports it.

`browser.Manager` can start the personal browser with a route: `Start`, `Do` and `OpenLive` take
`browser.WithRoute(secret)` (32 bytes), and a worker takes it as the `X-Taskto-Route` header
(base64) on routes of their own, `/browser/users/{user}/routed/start`, `…/routed/do` and
`…/routed/live`: the plain routes refuse the header and the routed ones require it. Nothing sets
one but the server's own route wrapper (below): no host except the CLI worker's can route
(`routeHost`, which `LocalHost` and the desktop host are not), and a routed start is refused with
`route_unavailable` unless the server serves `home.sock`. What the manager keeps:

- Only the personal browser routes; a route on the testing browser is a bad request.
- A route is the secret's SHA-256 on the session. A request whose route differs from the running
  session's stops that session and starts a new one (`Start`, and `Do` other than `tabs`); `OpenLive`
  and `Do` with `tabs` refuse with `route_changed` instead. A request that was waiting for a session
  another route replaced gets `route_changed`, never the other route's browser.
- A routed start starts the relay (the `route` program) first, with a listening socket on `127.0.0.1`
  that the manager made and keeps open until the session's processes have all stopped, so no other
  process can bind the port Chromium trusts when the relay dies. Chromium gets
  `--proxy-server`, `--proxy-bypass-list=<-loopback>`, `--webrtc-ip-handling-policy=disable_non_proxied_udp`
  and a resolver rule that leaves the proxy as its only way to a name. The WebRTC flag is
  `--webrtc-ip-handling-policy`, not `--force-webrtc-ip-handling-policy`: with the second a page's
  WebRTC still sent STUN datagrams from the machine's own address (the real-Chromium test fails
  without the first); the resolver rule has no effect the test can observe, even with a resolver
  listening, and stays as the second line behind the proxy. The relay is told Chromium's
  process group, must confirm it before the session is ready, and the session ends when the relay
  exits: its live views are closed, a live view still dialling is cancelled, and Chromium's whole
  process group is stopped before the port is released. A start that can't do all of this fails,
  and it returns only after everything it started has stopped, so it never leaves a browser without
  the route; a start whose relay died or that was stopped while it ran is a failure too. Whatever
  fails in a routed start, the requester gets one closed message (`the browser could not start with
  its route`); the detail goes to the server's log. A live view's connection to the worker is closed
  with the session, even when its client has stopped reading.
- The secret reaches the relay only through the host (`ProcSpec.Route`, which is never in the
  helper's JSON), and is cleared from the manager once the relay has it.
- A worker says whether it can route (`GET /browser/route`), and the server's `Remote` asks before it
  sends a routed request, so a worker that doesn't know the header is never sent one; a routed
  request also goes to a path an older worker doesn't have, so a worker replaced after the question
  answers `404`, which is `route_unavailable`, and never runs the request as a direct one.
  `GET /browser/users/{user}/route` gives the Unix user the relay runs as.

### The setting

`PUT /api/me/browser/route` ([api.md](api.md#put-apimebrowserroute)) stores the choice in
`browser_routes` (one row per person, naming one of their own computers) and is wired only where
`agentbrowser.Service.WithRoutes` is called. It wraps the server's `browser.Browsers`, so every entry
that can start or attach to the personal browser (`Start`, `Do`, `OpenLive`) goes through one
admission:

- No row: no route option, and the manager replaces a routed session. A row that can't be read, or
  that can't be used (the computer was removed, left its last workspace, the account is disabled), is a
  refusal, never a direct browser. The only way back to the server's address is the person's own choice.
- A saved choice is kept even where the setting isn't served: `cmd/taskto` always installs
  `WithSavedRoutesGuard`, which reads `browser_routes` on every admission and refuses
  (`browser_route_unavailable`) a person who has a row (or when the table can't be read), for the
  server started without paired computers, or with a database restored from one that had them. A
  person with no row browses as before.
- A person holds a lock: a change waits for the admissions in flight and every admission after the
  commit sees the new row, so no start slips between the stop and the commit.
- The worker's Unix user (`GET …/route`) is asked before each grant, the grant comes from
  `nodes.Service` (one per person and computer, 24 hours), and the secret is kept in the server's
  memory for the grant's life, since the manager compares it on every request. A running browser with
  another route is replaced by `Start` and `Do` and stopped then retried for the tabs and the live
  view, so no session with another route survives.
- An explicit stop, a change of the setting, a disabled or deleted account, a membership removed and a
  removed computer revoke the grant at once; a personal stop and its revoke are one step against the
  person's admissions, so a stop's reply can't revoke the grant of a browser started meanwhile, and a
  membership loss while a first grant is being issued ends that grant too. A browser the worker ended (idle, eviction, crash) leaves a
  grant that carries nothing, since its relay ended with it, until the next admission replaces it or its
  expiry.
- A direct request that the server gave up on (its client left) can still reach the worker after the
  stop that enabling makes, and start a direct browser there. No admission can use it: the next
  start replaces it and a tool call or a live view stops it first, and it ends when idle; it is a
  window of an idle process, not of the person's browsing.
- A grant the server refuses because of another person's revocation in the same instant is issued
  again (a bounded number of times) while the person's computer still qualifies, and is "gone" only when
  its row doesn't.
- The route works only where two things are on: the server serves the home connection socket (the
  operator's switches) and the chosen computer has switched the home connection on its own
  side (it mounts the `CONNECT` handler and reports it). Where either is missing, enabling is refused
  with `browser_route_unavailable` or a routed browser's connections fail; none connects directly.

### The relay in the worker

The relay is `taskto cli-helper route`, run as the person's own Unix user in the CLI worker, one
per routed browser start. It is the only process that reads what the page-driven browser sends.

- **It starts safe, then gets its secret.** The helper makes itself non-dumpable (checked) and
  refuses to run as root, with no override, before it prints `ready`; `no_new_privs` is set on every
  thread. Only then does the worker write the request (the secret and the path of `home.sock`) on its
  input, which is a socket pair, so a command of the same person can't reopen it through
  `/proc/<pid>/fd` as it could a pipe. The relay closes the input and its output once it has the
  request. The secret is never in an argument, the environment, a file, a log or a reply.
- **`home.sock` is the server's.** The worker takes its path from the directory of `-proxy-socket`,
  and the route is unavailable unless that directory and the socket are owned by the server's user,
  the socket is a socket (not a link), and the directory isn't writable by group or others.
- **Who may use it.** The relay accepts only a connection of Chromium's own Unix session. Before it
  reads a byte of the head (so a peer that isn't Chromium holds one of the 64 slots for no longer than
  the check, never for the head's 5 s), it looks up the connecting socket by its own inode in `/proc/net/tcp`, then the reverse entry, both ESTABLISHED,
  owned by the relay's uid, and then every process that holds that socket must be in the session the
  manager named (`Setsid`: the worker starts a routed Chromium as the leader of its own Unix session,
  so a command of the same person can't join it). A table or a process it can't read, a socket nobody
  visible holds and a holder outside the session are all a refusal, with no reply. A same-uid command
  outside Chromium's session is refused, like another user's.
- **What it carries.** Only `CONNECT host:port`, one request, no body, no `Content-Length`,
  `Transfer-Encoding` or `Upgrade`, no byte after the head, a head under 8 KiB in 5 s. Anything else
  is closed (after the check above: nobody who isn't Chromium gets a reply) or answered `403`; a plain
  `http://` request is `403`. It sends the preface (`internal/homewire`, which the
  server reads) to `home.sock`, reads one status byte, answers `200`, `403`, `502` or `503`, and
  then copies both ways, passing half-closes on, closing both sides when either ends or when nothing
  moves for 5 minutes. At most 64 connections are open at once.
- **The real-Chromium test** (`TestIsolationBrowserRealChromiumRoutedThroughTheRelay`, in the CI job
  of the real browser, with a resolver and a UDP listener it points the container's resolver file at (it skips outside a
  container, so a direct run never rewrites a machine's), loopback
  listeners, and its own test authority in the person's NSS database): an https page through the
  relay loads, the origin sees only the node's connection, the loopback names and ports go to the relay
  and are refused there, a listening origin gets nothing direct, no datagram of the page's WebRTC
  leaves the host's address and the resolver sees none, and when the relay is killed the whole
  browser ends. It is also what showed that a routed Chromium must be the leader of its own Unix
  session and that its network service's sockets are visible in `/proc` (as in the worker, with
  `--no-sandbox`).
- **Fail closed.** If the table can't be read, the self-test (the relay connects to itself and must
  find its own uid and session) fails or Chromium's session isn't confirmed, the relay exits
  before it confirms to the manager and the start fails. Valid browsing that the check can't
  attribute to Chromium fails at the relay; nothing falls back to a direct connection.

### In the web app

The control is in the browser panel of a conversation, under the choice of where the browser runs
(`web/src/browser/BrowserRoute.tsx`), so the two read as one place: "The agent browser runs on" says
which machine runs Chrome, and "The agent browser connects from" says whose address the server-side
browser's traffic leaves from. It is drawn only when the person's session reports `computers` and
`GET /api/me/browser` carries `route` (the server serves the setting), and only while the browser runs on
this server, or, to turn a saved choice off, whenever a computer is chosen; a browser on a computer
is already at home. In that case the list holds only "This server's address" and the saved computer, so
the only change it can make is turning the route off.

- Choosing a computer asks for the password again, and the second-step code when the account has one,
  and sends `PUT /api/me/browser/route` once with `node_id`, `password` and, only when typed, `code`;
  what was typed is cleared as it is sent. Choosing "This server's address" sends `{"node_id": null}`
  and asks nothing. Choosing the computer already chosen sends nothing. The panel then reads the status
  again and leaves the take-over view, since the server stops the browser when the setting changes.
- It says what the computer sees (the host and port of every site; a port it allows can carry plain
  text; its local network is refused unless allowed on that computer), and that the browser is *set
  to use* it, not that it can't leave another way (see "Fail closed" above).
- `route.state` is shown as it is: `routed` names the computer, `offline` and `gone` say the browser
  won't start and never starts from the server's address, and both can be turned off. When `available`
  is false and no route is saved (`direct`) the choice is closed, with a line that says the server can't
  do it; with no computer serving a workspace it says to pair one. A routed choice whose `available` is
  false says the browser can't start through it now (the server can't do it, or the computer's taskto
  doesn't offer the home connection) and can still be turned off. If the person's computers can't be
  listed the control says so and offers to try again; a refusal is shown from its code, and an answer
  with no known code, or none at all, from a plain translated line, never the server's text. A computer that is offline can be
  chosen, with a warning that the browser starts when it is back.
- Each answer of the route has a translated text (`errors.<code>`): the password and second-step codes,
  `node_not_found`, `browser_route_unavailable`, `browser_route_node_gone`, `browser_route_node_offline`
  and `browser_busy`. A computer's name is shown as text, never as markup.

## Deleting an account

The purge of a deleted account ([install.md](install.md#privacy-and-account-deletion)) has a step for
the person's browsers, `browser` in `purge_cleanups`, done before the CLI worker's directory (which
holds the browser's directory) is removed. It calls `Manager.Forget`, in the server process in local
mode or over the worker's socket in container mode (`POST /browser/users/{user}/forget`, only the server
can open it), and:

1. refuses every start of the user's browsers, personal and testing, from the first moment
   (`ErrAccountClosing`, `browser_account_closing`), and keeps refusing as long as the Manager runs: an
   account's id is never given to another account;
2. closes the user's open live views;
3. stops their browsers like an idle stop does (Chromium closed over DevTools, then each process group
   SIGTERM and SIGKILL), and waits for every one, a browser still starting and one already stopping
   included;
4. only then removes the browser directory, the personal profile in it, through the host: in local
   mode by the server, in container mode by the helper as the user's own Unix user
   (`browser-purge`), since the worker never opens a path in a home.

The step is done only when the processes are gone and the files removed. If the worker doesn't
answer, a process doesn't stop in time or a file can't be removed, the step stays recorded with the
reason `browser_failed` and is tried again every ten minutes. Other users' browsers are not touched. A
worker that restarts forgets the refusal, and then the account being switched off is what keeps its
browser from starting.

## Who has the browser

A person has one personal browser for all their chats, and every click, key or new tab of the agent
brings its own tab to the front. So while the person types in the live view, a tool of any of their
chats could pull another tab under their keys, and a password would land there. **Take over** prevents
that: it is a state the server knows, not only a switch in the page.

**The order.** The page asks for control over the live view's own WebSocket and sends no click or key
until the server says it has it. From the request on, no new acting tool starts. The server answers
only when the acting tool that was running has ended. If that tool's caller had left before it ended
(a stopped turn, a timeout), the server waits 3 more seconds, since the browser may still be busy with
it. Meanwhile the panel says that the agent is finishing its current step, and that this can take a minute
or more: a slow page may hold a step for 35 seconds, and a page that hangs may add 30.

**Windows a page opens late.** After a click or a key press Chromium lets the page open a window for about
5 seconds, and that window comes to the front. So after `browser_click`, `browser_type` and
`browser_press`, from any chat, the server waits 5.5 seconds more before it confirms control. The agent's
own next tool doesn't wait for this. A page that nobody clicked can't open a window: Chromium blocks it. Two
cases are left to the person: a window that their own click opens, and a site they allowed in the browser's
settings to open windows at any time.

**A page that hangs with an input.** A click, text or key that a page didn't answer is given up, but the page
may still handle it when it wakes, and open its window then. So control also waits for every such page, in
whatever chat the input was sent, until one of these happens:

- the page answers, and 5.5 seconds have passed since;
- its tab is closed;
- it crashes or shows a message of its own (`alert`, `confirm`), and 5.5 seconds have passed since;
- **30 seconds** have passed since the input was given up and the page has still not answered. The server then
  closes that tab, even one the person opened, and opens an empty one if it was the last. What was typed in
  that page is lost, but it can't come in front of the person's typing, and it doesn't lock them out.

If such a tab can't be closed, or the browser doesn't say, control is refused: the live view closes, and the
person can reconnect and ask again. One case is left: a page that shows a message while an older input still
waits behind it may handle that input after the person answers the message. The code is
[`calm.go`](../internal/browser/calm.go).

**What waits.** `browser_open`, `browser_navigate`, `browser_click`, `browser_type`, `browser_press`,
`browser_close` and `browser_help`, from every chat of that person, on their personal browser on the
server. Such a call waits up to 10 seconds, so a short look by the person goes unnoticed. After that it is
refused with `409 browser_user_in_control`, in words that tell the agent to do something else or to end
its turn, and nothing was done. `browser_tabs` and `browser_snapshot` go on: they never change the tab in
front. The testing browser and a browser on a person's own computer have no live view, so control
never concerns them.

**How control ends:**

| What happens | How |
|---|---|
| **Give the browser back**, a reply sent from the help card, or a message to the agent in that chat (not a note) | The page stops its input, then says so |
| The panel or the page is closed, or the connection drops | The view's connection ends |
| The page or the network goes silent without closing | The server asks every 5 seconds; after 30 seconds with no word from the page it closes the view |
| The login ends, the account is disabled, or the browser moves to a computer | The live view is closed |
| No click, key, scroll or pointer movement for 5 minutes | The server says so; the page stops its input, answers and goes on watching. A page that doesn't answer within 5 seconds has its view closed |

When the server ends control itself, it closes the view first, so a page can't type on without the
guard. The agent's tools start again half a second after control ended, time for the last keys to
reach the page they were meant for. With two live views in control, both must give it back. Control is in
memory only: a restart of the server closes every live view.

Five minutes is long enough to fetch a code from a phone, and it's the same time after which an
unused browser stops. The code is [`turns.go`](../internal/agentbrowser/turns.go) and
[`control.go`](../internal/agentbrowser/control.go); the messages are in
[api.md](api.md#get-apimebrowserlive).

The server trusts the page to say when it takes control. So a live view opens only for a page that names
the version of these messages, the WebSocket subprotocol `taskto-live-2`. A page left open from before this
rule is refused: its live view shows as closed until the page is reloaded. A change that makes an older page
unsafe needs a new version.

**The keyboard.** When a person takes over, the focus moves from the button to the live view, so Space or
Enter pressed while they wait doesn't press the same button again, which by then gives the browser back. To
cancel, they go back to that button (Shift+Tab) or click it. When control arrives, the browser gets the keys only
if the focus is still in the view or on nothing. Someone who went on writing a message keeps writing there, and
clicks the view when ready. Neither move scrolls the page. Both notices, that control is coming and that it is
there, are announced to screen readers.

**A page that stops answering.** A snapshot, click, text, key press or hand-over that gets no answer from
its page within 20 seconds ends with "the page stopped answering". The tab may have crashed, or the page may
show a message of its own (`alert`, `confirm`) that waits for an answer, so the agent is told to load it
again or to ask the person with `browser_help`. A click, text or key may have worked before the page went
silent: the agent is told so, and to take a snapshot before it repeats anything. A site that sends no answer
to `browser_open` or `browser_navigate` within 20 seconds is given up too, and the loading is stopped. A
wait for a page to load ends after 15 seconds even when the page crashes meanwhile. So one dead tab doesn't
hold up the person's other chats, or a person taking over, for as long as a tool call may last.

## The agent's tools

They are in `internal/agenttools/tools.json`, run by `internal/agentbrowser`, and listed in
[agent-tools.md](agent-tools.md#the-browser-tools).

- **Who has them.** They are for the conversation agent only (`conversation_only`), not over
  MCP: the hand-over belongs to a conversation. The sidecar offers them only while `-browser`
  is on.
- **Whose browser.** Every call acts on the conversation owner's browser; the owner comes from
  the capability, never from an argument.

| Tool | What it does |
|---|---|
| `browser_tabs` | The open tabs: id, title, URL, and whether the agent opened it. A tab whose page is not `http`, `https` or `about:blank` is listed by its scheme alone |
| `browser_open` | Opens a URL in a new tab, starting the browser if needed (`browser`: `personal` or `testing`) |
| `browser_navigate` | Loads a URL in a tab. It may move a tab of the person's that shows a browser-internal page to a web address |
| `browser_snapshot` | The page as text: title, URL, visible text, and interactive elements with refs. A page with a password field, in the personal browser, comes with a note to call `browser_help`. Refused on a tab whose page is not `http`, `https` or `about:blank` |
| `browser_click` | Clicks the element with a ref (real mouse events at its centre). Same refusal on a non-web tab |
| `browser_type` | Types text into the element with a ref, optionally pressing Enter. Same refusal on a non-web tab |
| `browser_press` | Presses a key (Enter, Tab, Escape, arrows, Backspace). Same refusal on a non-web tab |
| `browser_close` | Closes a tab the agent opened. The user's own tabs are left alone |
| `browser_help` | Asks the user to take over (login, captcha, 2FA) and brings the tab to the front. Same refusal on a non-web tab. On a computer the note says the page was raised in the browser window there, and there is no live view |

- **Pages stay with the owner.** Every tool above except `browser_close` returns a page's title,
  URL or text (an action returns the tab it acted on), so on the personal browser each is
  refused in a conversation that anyone else can read (`403 conversation_browser_private`),
  before and after the call. A successful one marks the conversation, which then can't be
  shared, copied or published, and the results of all these tools are withheld from a reader's
  entries and live stream. The result is built and size-checked first and the mark is made
  last, in one conditional write that also finds a reader, so a result that is refused leaves
  no mark. The codes are in [api.md](api.md).
- **Not this server.** No tool can use the server the agent works for, and a sign-in to it in the
  browser is ended first ([above](#the-server-itself-is-out-of-reach)).
- **Refs** live in a CDP isolated world, out of the page scripts' reach. They are the last
  snapshot's. A ref from before a navigation is refused with "take a new snapshot".
- **Not done on purpose:** no flags or scripts to hide automation, no captcha solving, no
  storing passwords for the agent. The user signs in themselves, in the live view.
- **CLI conversations** (Claude Code, Codex, Grok) get these tools over MCP, with a token
  for each turn, while `-browser` is on ([cli-tools.md](cli-tools.md)). `browser_tabs`,
  `browser_snapshot` and `browser_help` don't ask; the others ask the conversation's owner, as
  any write does. A CLI's `browser_help` shows the same card, kept with its turn.

## Checked with a real model

`make browser-handover-e2e` (`web/e2e/browser-handover.e2e.mjs`) runs the hand-over end to
end with a real model. It is opt-in (`TASKTO_HANDOVER_E2E=1`) and never runs in CI, since it
builds and runs the Compose stack and calls a model.

- **The stack.** Container mode with `-browser` on, built from the checkout. A fake site with a
  login (`web/e2e/fakelogin.mjs`) runs in the CLI worker's network namespace, so the browser
  reaches it on `127.0.0.1:8000` whatever network the worker is on. Its dashboard shows a random
  access code, only after signing in with a password only the test knows.
- **The model.** It is a provider account of whoever runs the test, on an OpenAI-compatible gateway:
  `TASKTO_HANDOVER_E2E_BASE_URL`, `TASKTO_HANDOVER_E2E_KEY_FILE` and `TASKTO_HANDOVER_E2E_MODEL`.
  The key goes from its file to taskto's API only. `TASKTO_HANDOVER_E2E_RELAY=1` relays TCP to the
  gateway from the host, for a Docker VM that can't reach it (a VM-based Docker and a gateway only on the LAN); TLS
  still ends at the gateway.
- **The user.** Playwright drives the web app in Chromium:
  - it asks the agent for the access code, saying nothing about signing in;
  - it waits for `browser_help`'s card, and checks the agent hasn't tried to sign in;
  - it presses Take over and signs in through noVNC: a click on the username field, then keys;
  - it presses Done, says it signed in, and waits for the agent's answer, which must hold the code.
  The site's log must show exactly one sign-in, the user's.
- **Teardown.** The containers, volumes, network and built images all go, unless
  `TASKTO_HANDOVER_E2E_KEEP_IMAGES=1`.

Results on 2026-11-19/20, arm64 (Docker in a VM), with a gateway to providers' free tiers:

| Model | Result |
|---|---|
| `auto` (the gateway's router) | Passed four times in a row, in 16 to 47 s, the last two with the worker on its own network. The model opened the site, took a snapshot, called `browser_help` (reason login), and ended its turn. After Done it took a new snapshot and answered with the code |
| `gpt-oss-120b` | Passed once in an earlier manual run of the same flow. In the next run, before the note below, it pressed Sign in on the empty form and then asked for the password in the chat. A later run hit the gateway's daily quota (429) |
| `llama-3.3-70b`, `mistral-small-3.2-24b`, `deepseek-v4-flash` | The gateway answered 429 after one or two calls. This is the free tiers' quota, not the code |

On 2026-12-28, amd64, the same flow with OpenCode 2.4.1 on its free default model instead of a gateway's, behind the
Compose install's Caddy over HTTPS: passed. The card showed, the live view ran over `wss`, the sign-in through it
worked, and after the reply OpenCode answered with the code. Before that day an OpenCode turn showed no card
([cli-tools.md](cli-tools.md#permissions)).

What it changed:

- **A note with sign-in pages.** `browser_help`'s description alone wasn't enough for every model.
  A snapshot of the personal browser with a password field now comes with a note: call
  `browser_help`, don't ask for the password in the chat, and don't submit the form.
- **Chromium offers to save the password.** After the user signs in, Chromium's password manager
  asks to save it in the personal profile. The agent never sees that prompt's contents, but the
  saved password would sit in the profile, on the worker's disk. Turning the password manager off
  for the personal browser is an open follow-up.

## API

All under `/api/me/browser`, for the signed-in user's own browser only, like
`/api/me/cli-accounts` (details in [api.md](api.md)):

- `GET /api/me/browser`: whether it is enabled (and why not), whether each browser is running,
  the tabs, and when it stops if idle;
- `POST /api/me/browser/start` and `POST /api/me/browser/stop` (`{"browser": "personal"}`, and an
  optional `"where"` that the web app sends so a confirmation given for one place never acts on
  another);
- `PUT /api/me/browser/route`: sends the personal browser through a paired computer's home
  connection, or back (the password again to turn it on); not served yet, since the server doesn't
  wire the routing backend until a later slice;
- `GET /api/me/browser/live`: the live view's WebSocket (binary RFB, and text messages about
  [control](#who-has-the-browser)). It checks the session,
  checks that the Origin is this server, and needs the personal browser to be running. The view
  lasts as long as the login that opened it: signing that login out, from any browser, closes it
  at once, and a session that ended some other way closes it within seconds (`auth.WatchSession`).

Every route has a test that one user can't see or reach another's browser. The isolation tests
(root, Linux) cover what one user's process tries against another's:

- the VNC socket;
- the X display without the cookie;
- the profile;
- signalling the browser;
- a TCP port.

## Licences

| Component | Licence | How it is used |
|---|---|---|
| Chromium (Debian `chromium`) | BSD-3-Clause, with third-party parts under their own licences (in its `copyright` file) | A separate program in the worker image |
| Xvfb (Debian `xvfb`) | MIT/X11 | A separate program |
| x11vnc | GPL-2.0 | A separate program, not linked: talked to over a socket |
| noVNC 1.7.0 (`@novnc/novnc`) | MPL-2.0 (pako inside it: MIT) | Its unmodified `core/` and `vendor/` files are copied to `web/dist/vendor/novnc/` with `LICENSE.txt`, and loaded as ES modules. They are not bundled into our code |
| `golang.org/x/net/websocket` | BSD-3-Clause | The live view's WebSocket. Already in the module graph |

Chromium is used rather than Google Chrome:

- Chrome's terms don't let us ship it in our image;
- Debian builds Chromium for amd64 and arm64 with security updates;
- the cost is what Debian's build leaves out. Measured on 2026-12-28 in the worker image (Chromium 156,
  amd64):

  | Plays | Doesn't |
  |---|---|
  | H.264 with AAC (a clip was decoded), MP3, VP8, VP9, AV1 and Opus | HEVC (H.265): the sound plays, with no picture |
  | Encrypted media with the open Clear Key | Widevine and PlayReady, so no video of the streaming services that need DRM |

  So ordinary video sites work. Paid film, series and music streaming that protects its media doesn't,
  and a few sites treat Chromium differently from Chrome.

## Slices

1. This note.
2. `internal/browser`: the CDP client, tabs and page actions, the per-user manager with idle
   stop and the cap. It runs Chromium directly, and has tests against a real Chromium in an
   opt-in CI job.
3. Container mode:
   - the helper's browser ops and the VNC bridge;
   - the worker's routes and the server's client;
   - the image's packages;
   - the isolation tests as root.
4. The server:
   - `/api/me/browser` and the live view's WebSocket;
   - the agent's browser tools;
   - `-browser`;
   - cross-user tests and docs.
5. The web app:
   - the live view with noVNC;
   - the browser panel in a conversation, with its choice of where the browser runs and the control
     for routing it through a paired computer;
   - the help card.

## Open questions

Defaults taken, still open to change:

1. **Off by default.** An agent that browses with the user's logins is a choice an operator
   makes, so `-browser` is opt-in.
2. **Network reach.** The browser reaches what the worker container reaches, as the CLIs'
   shells do: the internet and the server's per-turn proxy, nothing else. The
   worker is on a network of its own, closed to the other services, the host and its LAN
   ([cli-workers.md](cli-workers.md#the-workers-network)).
3. **A persistent profile per user, shared by their conversations.** It keeps the user's
   logins between conversations, at the cost of one conversation seeing what another left
   there, so it is a trade-off rather than a safe default. The testing browser is the clean
   alternative.
4. **Headed, not hidden.** Chromium runs headed because sites block headless browsers more often. Nothing
   tries to hide automation.
