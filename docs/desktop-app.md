# The desktop app

> **Status: design, with a prototype in `desktop/`.** The [owner's decisions](#decided-by-the-owner)
> are of 2026-12-24. An independent review of the design the same day asked for changes, which are in
> it. The [prototype's results](#what-the-prototype-showed) say what was tried on which system. The
> toolkit is a recommendation until the whole list of slice 1 passes on all three. The app
> [updates itself](#updates) from releases; its packages are not signed with a certificate yet.

A person can pair their computer today, but what runs there is a background program with no window:
it is installed with copied commands and seen only in Settings → Computers. This note designs one
app for Windows, macOS and Linux that shows taskto itself (chat, boards, files), shows and controls
what taskto does on this computer, and adds three kinds of local connection.

It builds on [paired-computers-user-mode.md](paired-computers-user-mode.md) and
[paired-computers.md](paired-computers.md). A rule of theirs that is not mentioned here holds.

## The design in short

- **taskto comes first.** Starting the app, starting it again and pressing its tray icon show the server's web app: chat,
  boards, files. This computer, the local panel, is one press away and never in front by itself, except for what needs an answer.
- **The app is the local client.** It carries the node of today and runs `taskto node serve` as its own
  child process: the node works in the background while the app runs, and ends when the app quits or
  crashes. Only a [background job](paired-computers-user-mode.md#background-jobs-on-the-node) goes on
  without it. There is no separate service to install.
- **The service stays for computers with no desktop**, such as a home server.
- **Two kinds of page, never mixed.** The **local panel** is bundled with the app and may call the
  app's Go code. The **taskto window** shows the server's web app in a process of its own, a plain
  system webview that can call nothing local.
- **Nothing runs as administrator.** The app refuses to start elevated, asks for no elevation, and has
  no button for it.
- **The server can never turn on a local switch.** Folders, terminals, MCP servers, local services
  and private server addresses are changed at the computer only.
- **Signing in uses the person's own browser** where a provider needs it, and comes back with a
  one-time code.
- **The server program does not change shape:** no cgo and no desktop toolkit in `cmd/taskto`.

## What the person sees

| Part | What it holds |
|---|---|
| taskto window | the web app of the server the person chose; **This computer** is a button in its frame |
| Tray icon | connected, working, paused, offline, needs attention; open taskto, open This computer, pause, quit |
| This computer | connection, running work, your own agents, folders, CLI sign-ins, browser, terminal switch, MCP servers, local services, checks, logs, updates |

- **What a start shows** (*built*):

| Start | What opens |
|---|---|
| with a saved server, or a second start | the taskto window; This computer stays hidden |
| with no server yet | one page that asks for the server's address, and then opens the taskto window, where the person signs in |
| by a pairing link, also while the app runs | This computer, with the question |
| after an update while the app ran | what was open before it |
| after an update [on quit or at a start](#on-quit-and-at-the-next-start) | the same as any start |
| hidden | nothing; with `-open`, the taskto window |

- The first page takes an address without `https://` too. It has **Quit** and a way to This computer, and nothing else.
- **A client that is refused at launch** doesn't put This computer in front of taskto: the tray says why. With no taskto window it does open, as when the
  person starts the client from the tray.
- **The tray icon** opens taskto when it is pressed on Windows and Linux, and its menu with the other button. On macOS a press opens the
  menu, as in other apps, and the app's icon in the Dock opens taskto.
- **Quit** ends the node and takes the computer offline. Turns, sign-ins, terminals and the agent's browsers
  end with it. A background job doesn't: it has a supervisor of its own and runs until it ends, reaches its
  time limit or is stopped. A stop asked in taskto while the computer is offline waits until it is back, so a
  job that shouldn't go on is stopped before quitting. While any of these runs, Quit asks first and says how
  many end and how many jobs go on; Cancel changes nothing, and a second Quit opens no second question. A
  logout, a shutdown or a signal never waits for the question.
- **A turn the person agreed to end is over**, as with the conversation's own Stop: it doesn't run again when the
  app next starts, and the conversation says that it was stopped on the computer it ran on. That holds also when
  the server couldn't be reached: it hears it when the computer is back
  ([paired-computers.md](paired-computers.md#a-turn-ended-on-the-computer)). Only a yes to the question does this, which
  the panel's **Restart** after a changed setting asks too. A crash, a
  lost connection, a logout, a shutdown, a signal and an update by itself leave the turn as a restart does, and it
  is [resumed](cli-workers.md#stopping-and-resuming) where the server can tell that nothing of it still runs.
- **Stop client**, and **Stop** in This computer, do the same to running work as Quit. Both ask
  first in the same words, with Cancel as the default, and don't ask when nothing runs. Only one question of the
  tray, Quit's, Stop client's or that of [Restart to update](#updates), is open at a time. A restart from the panel, after a changed setting, asks only about work that ends, and a yes ends the turns for good too.
- **Closing This computer** hides it: the tray icon says that the app still runs. **Closing the taskto window** ends
  that window's process; the client goes on, and opening it again keeps the sign-in. A taskto window that
  ends with an error brings This computer up.
- **Pause** refuses new work and lets running work finish ([below](#pause-and-running-work)). It lasts
  until the person resumes, also across restarts.
- **On a Linux desktop with no tray**, This computer holds everything the tray does. While the taskto window is open, the button in its
  frame leads there, and closing This computer goes back to taskto. Closing the taskto window with This computer hidden brings This computer up, and closing the last
  of the two is the same as Quit. The toolkit doesn't say whether there is a tray, so the app asks the desktop's tray service whether it
  shows icons, and the bus whether this app's own icon is on it. If the tray goes away while both windows are closed, This computer comes back within about 10 seconds.
- With `-paired-computers` off on the server, or before pairing, the taskto window still works. The panel says that
  such a server offers no pairing ([how it knows](#pairing)).

### The tray's states

*Built.* The first line of the menu and the tooltip say the state in words, with the reason and how much runs. Each
icon has a shape of its own, so no state is told by colour alone; macOS gets template images. The first row
that fits wins:

| State | When |
|---|---|
| Needs attention | the client stopped with an error (a refused start too); a pairing link waits for an answer; not paired; not accepted on the server yet, or with no workspace there; removed on the server; account disabled; pairing damaged; the app and the server don't match; connected, but [the account check](#checks-before-work) failed and new work is refused, paused or not |
| Offline | the client doesn't run, or has no connection, also while work goes on or it is paused |
| Paused | paused, also while running work finishes |
| Working | something runs |
| Connected | none of these |

Beside an installed service the app runs no client, and the tray tells of the service instead:

| The service | State | What it says |
|---|---|---|
| runs, and its link is up | connected | through the installed service |
| runs, and its link is down | offline | the installed service is not connected |
| runs, and the server refuses it | needs attention | the same reasons as for the app's own client |
| installed, and not known to run | needs attention | the installed service does not seem to run |
| the protected install | offline, in shape only | this computer has the protected install, so the app runs nothing |

Whether the service is paused or refuses new work, and what it runs, is not shown there. A start that failed for another reason needs attention too.

A computer that waits to be accepted and one that serves no workspace share the reason `no_workspaces`, since the
person fixes both in the same place, and an older app or node already knows the word. Once a client heard it, it keeps
saying so between tries, and also when the server no longer knows the computer, as after the 10 minutes a waiting one is kept;
a client started after that says only that it is offline. A server from before this answer leaves a waiting computer offline too.

The tray follows the client's own reports, and reads the tunnel's status file every 5 seconds. Its words and the
app's own dialogs are in English and Brazilian Portuguese, by the system's language (`desktop/tray/words.json`).

## Processes and trust

| Process | Holds | May call |
|---|---|---|
| `taskto node serve --with-app`, the app's child | the node's credential, the tunnel, the turns | as today |
| the app: tray and local panel | nothing secret | the node's settings and commands, start and stop; it reads what the node prints |
| `taskto-desktop -window <server>`, the app's child | the web session's cookie, in a store of its own | the server only |

**Why a child process** and not code inside the app: a fault in the webview can't corrupt the tunnel,
the node stays free of cgo, and it is the program that is already tested.

**A child ends with the app through its standard input.** The app holds the only writing end of a pipe,
and writes only three orders to it: the [two of an update](#updates), hold new work and resume, and *end*, which it
writes right before it closes the pipe when the person agreed that running work ends. The node then settles its turns as
stopped, which takes a few seconds at most, whether or not the server answers. An older node ignores the order, and an older app
never writes it: the turn is then treated as after a crash. When the app quits it closes the pipe; when it crashes or is killed the
system does. The child reads the end of the pipe, stops as it does for a signal, and exits by itself
after 30 seconds (the window: 5) if stopping hangs. It is one mechanism for a normal quit and a crash, the
same on every system, with no process number to check and nothing to miss when the app is gone before the
child looks. The turns' own processes end with the node, as today; a background job's don't.
On Windows the node gets no job object from the app, because its CLI jobs carry limits that don't nest.

`--with-app` also turns the node's own updater off: the app and the node are one package. An update
asked for from the server is not carried out by such a node. The server shows it as behind, and says that
the app that runs it is what to update.

The app never reads the node's credential and never uses it to show the web app: it is for the
routes under `/node/` only. The web session is an ordinary session, listed and ended in Settings.

### The taskto window

- The process has **no toolkit, no bridge, no bundled page and no message handler**: it is the
  system's webview in a plain window (WebKitGTK, WKWebView, WebView2). There is nothing local to
  reach, whatever the page does. It takes four orders from the app: *show*, *end*, *open* with a path of its own server
  ([below](#signing-in)), and *computer* with [which paired computer this is](#which-computer-the-page-is-on).
  On Linux the window also runs a script of its own in the page when files are dragged over it or pasted
  ([below](#files-and-folders-from-this-computer)); the page gets no way to call back. On every system it asks the page one
  yes-or-no question, on Linux and macOS in a script world apart from the page's own, when a [link for the app](#a-pressed-link-for-the-app) is pressed.
- **What it may tell the app is a closed list of words**, one on a line of its standard output, compared whole
  ([below](#the-windows-words)). A native control in the window's frame says them, or the window itself for one of two
  links that the person pressed, never the page.
- **One server for its whole life**, given when it starts. Another server is another process.
- It shows that origin only: pages, frames, redirects and new windows elsewhere are refused, and a link
  the person clicks opens in the system browser. If the rule can't be set, the window doesn't open, and
  a build without a rule for its system opens none.
- **On Linux the page runs in WebKit's sandbox**, which WebKit leaves off unless the app asks: the page's
  process then sees none of the person's files. It needs `bwrap` and `xdg-dbus-proxy`, and a system that lets
  `bwrap` use user namespaces. Where it doesn't start, the window says so and doesn't open, rather than
  open without it. WebKit's environment variable that turns its sandbox off is removed first. Ubuntu 24.04 and later restrict user namespaces, so the package (slice 6) depends on both
  programs and brings the AppArmor profile that allows them, and one for the node that refuses them. The AppImage can't bring one: where the system
  asks for it, its window refuses to open.
- **A window that can't open says why**, in a message of its own, and its process ends.
- **A new window opens in place.** One for the server's own page replaces the page; a blank one is ignored,
  since it would replace taskto with nothing. So an app's own small window (**Open in window**) doesn't open
  here until slice 5 gives the window real popups.
- **On macOS the system chooses where the window's cookies are kept**, by the program's name or bundle
  identifier. The package (slice 6) sets an identifier that never changes, or an update signs people out.
- This is about what is **shown**. The page can still send requests, as in any browser, and WebView2
  sends the request of a refused page before it refuses it.
- **Permissions:** the microphone is asked for, the camera and location are refused. Notifications are
  asked for on Linux and Windows. Downloads are saved where the person or the system's webview says.

#### The window's words

*Built.*

| Word | Said by | What the app does |
|---|---|---|
| `sign_in` | a button beside it, once the server says it has the [sign-in hand-off](#signing-in) | opens the sign-in in the system browser |
| `this_computer` | the button in the window's frame: in the header bar on Linux, in the title bar and the app's menu on macOS, in the menu bar on Windows | shows This computer |
| `pair <link>` | a press on a `taskto://pair` link of the window's own server, in its own page ([below](#a-pressed-link-for-the-app)) | shows This computer, which asks whether to connect |
| `folders` | a press on the link `taskto://folders` in its own server's page, checked in the same way | shows This computer at its shared folders, and changes nothing |

- **The page can't say one.** It has no message handler and no script reaches the frame. An address never becomes a word by being opened: `taskto://` is refused like any other
  address elsewhere, and only a person's press on a link of the closed list (`passesOn` in `desktop/window_pair.go`) is passed on. The page's own processes don't get the channel either: before the webview starts, the window's process keeps
  the pipe to itself, closed to what it starts, and points its standard output at the log.
- **The app takes nothing else.** A line that isn't exactly a word of the list, with a space, an argument or too many bytes, is dropped.
  The link after `pair` is read again by the app as strictly as one from outside (`parsePairLink`), must name the server of that
  window, be written exactly as the app writes it, and have at most 1024 bytes.
- **To add a word:** a constant in `desktop/window_words.go`, what the app does in the `windowWords` table where `desktop/main.go` makes the window, and a native
  source that calls `sayTo`. A word that carries a value needs a check of its own in `wordListener`, as strict as `parsePairLink` is for a link.
- **To add an order** in the other direction: a line that `tasktoWindow` writes and `followOrders` in `desktop/window.go` knows. The window checks
  an address in it against its own server again.

#### A pressed link for the app

*Built.* The window passes a link on only when all of this holds, and refuses the address like any other in every case:

1. The link is a well-formed `taskto://pair` link that names the window's own server, or is exactly `taskto://folders`, which carries
   no value; and the page shown is that server's.
2. The system's webview says that a person started it, by a link and not by a redirect. On macOS, where the webview tells no
   press from a script's `click()`, it is a mouse button or a Return key pressed in the last second.
3. The window's own script, in a world the page can't change, finds that very link under the pointer or with the keyboard's focus in the **top** page. So a frame's
   link isn't passed on, and neither is one that a script follows while the person presses something else. A page that first moves the focus to a
   link of its own for the app is stopped by the second check on Linux, and isn't told apart on macOS and Windows. It gains nothing there: it could have drawn that link under the pointer.

| System | The person's press | The script's world |
|---|---|---|
| Linux | a clicked link with a user gesture, not redirected | a named world of its own |
| macOS | an activated link from the main frame to the main frame, with a mouse button or Return | the app's world |
| Windows | a navigation the user started, not redirected; frames have an event of their own, which passes nothing on | the page's own world: WebView2 offers no other here, so a hostile page of the server could answer yes, but only after a real press in it |

**The window's own scripts must not count as a press.** A webview runs a script that its program gives it as if the person had just acted, and
a page can wait for what that script changes and follow its own link in that moment. So no script of the window hands the page a gesture:

| System | What a plain call does | What the window does |
|---|---|---|
| Linux, macOS | WebKit passes the gesture on to what the script causes: the page's observers, their promises, and timers of up to a second | [the computer's number](#which-computer-the-page-is-on) is set in the task of a `MessageChannel` message, which has no gesture. The yes-or-no question changes nothing a page can see |
| Windows | `ExecuteScript` makes the whole page count as just used for some seconds, so a question after one press could also have kept that alive | both scripts go through DevTools' `Runtime.evaluate` with `userGesture: false`; `ExecuteScript` isn't used |

The script for [dragged and pasted files](#files-and-folders-from-this-computer) on Linux runs in the window's own world and tells the page of a drag and of
the drop in such a task too, so dragging a file across the window lets the page do nothing as the person. It can't run in the page's world: a page could
put a `MessageChannel` or an `elementFromPoint` of its own in place there, and be called with the gesture. Two calls keep the gesture: the click that opens the
script's own file input after a drop that the page takes, which needs one and which the page doesn't see, and a paste, which the person's own keys began.

A page of the person's own server can still draw such a link itself and get it pressed. That is why the app then asks, with the
server and the account, in a window no page can draw in. `taskto://folders` only brings This computer forward: choosing and sharing
a folder stay presses there. From outside the window the app takes `taskto://pair` only.

The pairing link holds the one-time code. It goes through the pipe between the window and the app, then to the client's standard input: never
to a command line, a log or a file. The app logs only that a pairing link arrived.

The local panel's process keeps a gate as a second guard: the bundled pages and the toolkit's runtime
answer only the panel's window id, which the toolkit sets and a page can't.

This is what keeps a hostile server, or an injection in the web app, from sharing a folder or
turning on a terminal.

### Files and folders from this computer

**One file or folder** goes to a conversation or to Files & Docs with the web app's own file picker and drops, and needs no
pairing. The page gets what the person chose and nothing else.

On Windows and macOS the system's webview does all of it. On Linux the picker works as it is, but WebKitGTK gives a page
no dropped file at all: it turned that off, in the sandbox and out of it, until it can tell a person's drop from one a page made up
(webkit.org/b/271957). So the window takes the drop itself (`desktop/drop_linux.*`):

1. It takes a drag only when it comes from another program and holds only this computer's files. A drag that began in the page, or in another
   WebKit page, and a dragged link go to WebKit as before, so a page can't name a file and have the person "drop" it.
2. While the drag is over the window, two scripts tell the page's elements, as a browser would, and the pointer shows whether they take it.
   `drop_linux.js` runs in the window's own world, takes the gesture away and opens the file input. `drop_page_linux.js` is in every page from its start
   and makes the page's drag, drop and paste events, which another world can't fill in. A page can call or change that second one: it gets no gesture there, and no file but those it is given.
3. On the drop, the window lists what was dropped: at most 1000 files and folders, and never through a link inside a folder, into a
   hidden folder or into `node_modules`, `vendor`, `venv` or `__pycache__`. What is left out is still named, so the web app can say so.
4. The script opens a file input, and the window answers that one request with the listed files instead of a dialog. This is
   the grant that WebKit's own picker makes, one file at a time. No folder is opened to the sandbox, the page's process
   sees none of them on disk, and the grant is used once and ends with the drop. The page is asked once more before that: an element that
   takes no drop gets nothing, and no grant is made.

**Pasting on Linux** is withheld in the same way, so the window does that too (`desktop/paste_linux.c`), with the same list and the same grant:

- Only a press of the keys for Paste in the window starts it, and those can't come from a page. The menu's **Paste** gives the page no file.
- Only what a file manager copied counts. The window reads the file manager's own kind of clipboard entry (`x-special/gnome-copied-files`,
  `x-special/mate-copied-files` or `application/x-kde4-urilist`), which no page can write, and never a plain list of addresses: a page can
  put `file:///…` there itself, or get the person to copy a link to it.
- Pastes and drops are given to the page one at a time, in order, so the files of one are never taken for another's.
- If the page doesn't take the files, the paste goes on as an ordinary one, with the text the file manager gives.

A folder dropped on a conversation or pasted into it attaches the files in it, up to the message's limit ([chat-attachments.md](chat-attachments.md)).

**A standing shared folder** needs the pairing. In **This computer**, *Choose a folder…* opens the system's folder dialog; the choice is
shown, and *Share folder* runs `taskto node folder add` with it. Choosing alone shares nothing, and the server can neither open the dialog nor add a folder.
**My files** has the way there: **Share a folder from this computer**, a `taskto://folders` link, shown only in a taskto window that
[says it knows the link](#how-the-page-knows-the-app) and when the server has paired computers on.

### Pause and running work

*Built.* An earlier version of this note planned a socket in the state directory, or a named pipe on
Windows. Neither is needed, and without them there is no address for an agent's command to call.

**Running work goes from the node to the app, on its standard output.** A node started with `--with-app`
prints a line, `taskto-activity` and a JSON object, when something changed, looking every 2 seconds. It
says whether the computer is paused and what runs: the kind (`turn`, `job`, `sign_in`, `terminal`,
`browser`, `model`), a name (the CLI, which browser, or the model program) and when it started. It holds no prompt, output, title,
command, path, token or credential, and at most 32 entries. The app checks every line against the same
closed shape (`internal/nodeactivity`); any other line goes to the log it shows. When the client ends,
the list is cleared.

**Pause is a setting of the computer**, `"paused": true` in `node.json`, changed there by
`taskto node pause` and `taskto node resume`, which the app's button runs. The node reads it each time
work would start, so it takes effect at once and outlives a restart. A file that can't be read counts
as paused. The server can't change it.

| | While paused |
|---|---|
| A new turn, job, sign-in or terminal | refused |
| The agent's browser | not started; one that is open goes on |
| A [model on the computer](paired-computers.md#a-model-on-the-computer) | no new call; a reply that runs is finished |
| Shared folders | no listing, no new read or upload; one that began is finished (a read, while its parts come less than 5 minutes apart) |
| The home connection | no new connection; one that is open goes on |
| What runs already | goes on, and can be watched, answered and stopped |

A request to start something that already runs finds it, paused or not, so a lost reply never leaves work
that nobody follows. The server answers a person or an agent with `node_paused`; a turn fails and says
that the computer is paused, and a job is marked as failed.

The server copies a turn's documents into the conversation's working folder before it asks for the turn, so
a turn that is refused can still have updated that folder. The node doesn't refuse those copies, because the
same request removes the documents of a space the person can no longer read, which a pause must not hold up.

A command an agent runs has the person's uid, so it can edit `node.json`,
as it can today ([what is weaker](paired-computers-user-mode.md#what-is-weaker-than-the-protected-install)).
Pause is a way to stop taking work, not a boundary against such a command.

**Going back to an older program.** One from before this step refuses a `node.json` with `paused`, and
stays offline. The key is there only while paused, so resume first.

## Administrator rights

[agent-safety.md](agent-safety.md#1-never-root-never-sudo) holds. What the app guarantees:
**it never asks for administrator rights, never starts an agent with them, refuses the setups known to
give them away, and says what it can't prevent.** It does not promise that nothing on the computer can
ever gain them: a command the person approves runs as the person, with everything their account can do.

1. **The app refuses to start elevated**, before it opens a window, makes a file or starts the node: as
   root, with `sudo`, or with an elevated or unverifiable Windows token, also one inherited from an
   installer. It says so in one message and exits. The node checks for itself as well.
2. **The node refuses unsafe accounts**, as today, and the panel shows its reason:

| System | The node refuses |
|---|---|
| Linux, macOS | root; a `sudo` that works without a password for everything, also from a cached password; any passwordless `doas`; passwordless `sudo` rules that are too wide, or that nobody accepted here ([restricted mode](#restricted-mode)) |
| Windows | an elevated token; UAC off or silent; an administrator group or privilege in the token |

3. **There is one exception, and the person makes it at the computer**: exact passwordless `sudo` rules, such
   as those a Linux desktop ships for DNS, themes, locale and time zone. The program holds no list of rules
   it trusts. Each such rule changes the system as root, and allowing one means trusting its program and
   every later version, so the person reads the exact list and accepts it, removes the rules, or uses the app without the
   node. An accepted computer works in [restricted mode](#restricted-mode).
4. **The taskto window works anyway.** A refused node costs the local connections, not chat, boards or files.
5. **No "run as administrator" approval.** An agent that needs it is refused, and the person runs the
   command themselves, in their own terminal.
6. **Asked again before work**: the node checks its own identity and token before each turn, job,
   terminal, browser and sign-in, which is cheap. The `sudo` probe stays at start and every 30 minutes:
   it runs a program, writes to the system's log and can refresh a cached password
   ([Checks before work](#checks-before-work)).
7. **What stays possible.** On Linux a CLI has `no_new_privs`, so `sudo` fails inside a turn, but a program
   started through the person's own service manager doesn't inherit that. macOS has no such switch. On
   Windows an administrator's ordinary token is not a standard account: UAC is not a security boundary.
   The pairing page keeps its warning, and a standard account is the stronger choice.

### Restricted mode

*Built*, for the user-mode node on Linux and macOS. The server's sidecar, its `local` CLI workers, the container
worker and a protected install refuse a passwordless `sudo` as before, with no exception.

**What can be accepted.** The node reads `sudo -n -l` whole and strictly. A line, tag or header it doesn't
know, or an answer longer than it reads, is refused and never shown as narrow. These are refused too, whatever the person would answer:

- root, a `sudo -n true` that works (a rule for everything, or [a cached password](#checks-before-work)),
  `NOPASSWD` for `ALL`, for any user, `!authenticate`, `exempt_group`, any passwordless `doas`, and a check that didn't finish;
- a rule that lets the caller choose the environment: the `SETENV` tag, or a `setenv`, `!env_reset` or
  `env_keep` default for a variable that steers a program;
- no `secure_path`, or one with a directory that others than root can change;
- a program that isn't named by one exact path (a wildcard, a regular expression, a directory), or whose
  file, a link on the way to it, or a directory above it can be changed by others than root;
- a program that starts others or takes over the system: shells, interpreters, editors, pagers, `env`, `find`,
  `su`; and package managers, `tee`, `cp`, `systemctl`, `docker` and the like when their arguments are left open.

The last point is a list of known programs. It stops the usual mistakes, and it doesn't prove that a program
that isn't on it is harmless: the person judges that.

**What is compared** is a SHA-256 over the whole parsed answer: the real path of `sudo`, every default, every rule in
its order with its run-as user, tags, command and arguments, negations and rules that do ask for a password
included, and whether the account is in the `docker` group. Any difference is a changed list, also when rules
went away.

**The `docker` group alone** is accepted the same way. Whoever can use Docker is root in effect, so an account in the
group with no passwordless rule isn't refused, but it is shown in this step and nothing pairs or runs until the
person accepts it. The computer then works in restricted mode too. This holds for a computer that was paired before
the check existed: it takes no new work until its person accepts. Groups that can't be read count as a check that
didn't finish. Rootless Docker and Podman need no such group and aren't looked for.

**How it is accepted.** The panel shows the rules, the defaults and the docker group, and **Accept this
list**; in a terminal it is `taskto node sudo-rules accept`, which shows the same and asks for the word
`accept`. Both name the list that was shown, and the node inspects the account again and refuses if it isn't that
list any more. A cached password is refused there too, so nobody accepts more than the real rules. Pairing from
the app stops for it before the code is used. The node must be stopped: the app stops its own client and starts it
again, and a service is stopped by the person first.

**Where it is kept.** `sudo-rules.json` in the node's state directory holds the hash and the time. The node reads
it once, when it starts, so a file that changes under a running node widens nothing. No route and no message of
the server reads or writes it. Removing the pairing removes it.

**What restricted mode does to each kind of work:**

| Work | In restricted mode |
|---|---|
| Turns | agents [ask](agent-safety.md#3-permission-prompts-unless-the-user-turns-them-off) before they run a command or change anything. Reading files and simple read-only commands don't ask, by the worker's small policy for Codex and Grok Build and by Claude Code's own rules; a command that starts with `sudo` or `doas` is never read-only for the worker's policy. A turn that allows everything is refused by the computer, whatever the server sends and whatever `--allow-unprompted` says, and by the server first, with `node_asks_always`. A conversation set to allow everything keeps the setting, and doesn't run there until it asks |
| taskto's own tools in a turn there | a change asks, also in a conversation that allows everything |
| Background jobs | only one its person approved starts. The server says so with the job, and the computer refuses one that doesn't |
| Terminals, sign-ins | as before: the person types there, and each has its own switch or password |
| The browser, shared folders | as before: neither starts a command, and each has its own consent |

**When the list changes while work runs**, the node ends its turns and background jobs and starts nothing until
the list is accepted. The person's own terminals, sign-ins and open browser are left to them. The node looks
every 30 seconds whether the sudoers files, their directory, the groups or `doas.conf` were touched, and then
asks `sudo` at once; otherwise the 30-minute probe finds it. Rules that grew to everything end the work
too. A cached password alone, or a check that didn't finish, holds new work only, as [below](#checks-before-work).

**Versions.** An older node knows no restricted mode and refuses such an account. A newer node under an older
server refuses turns that allow everything and jobs without the approval mark by itself. The computer says that
it is restricted in a header of its health answer, and a server that can't tell (no connection, an unknown
node) treats the computer as one that asks.

**What this can't prevent.** An agent's command runs as the same Unix user as the person, so the acceptance
is a safeguard of an intact node and no wall ([what is weaker](paired-computers-user-mode.md#what-is-weaker-than-the-protected-install)):

- A command the person allowed can use the accepted rules where nothing stops it. On Linux `no_new_privs` keeps `sudo`
  from working inside a turn; a program started through the person's service manager doesn't have it, and macOS has no such thing.
- Such a command could stop the node, write `sudo-rules.json` and start it again. The accept command refuses on
  Linux when it was started without the right to gain privileges, as every agent's command and web terminal is,
  and while a node runs. That stops a quiet acceptance by the straight way, not a determined program.
- The accepted programs are trusted as they are and as their package updates them. The hash covers the
  rules, not the programs' content.
- An edit inside a file of `/etc/sudoers.d` changes no time the 30-second look sees, so it can take the
  30-minute probe. With `listpw=always` in the sudoers file, `sudo -n -l` asks for a password and shows no rule, which
  reads as an account without any; it was so before restricted mode.
- Only the `docker` group is looked for. Other groups that amount to root, such as `lxd`, `incus` or `disk`, are not.

### Checks before work

*Built*, for the user-mode node, which is the one the app starts.

| | Right before each piece of work | At start and every 30 minutes |
|---|---|---|
| Linux, macOS | the process still has the one uid and gid it started with, and neither uid is root | also `sudo` and `doas` |
| Windows | the token and the UAC policy, all that the start checks; it starts no program | nothing more |

The check sits where [the pause](#pause-and-running-work) does, so it covers the same work, shared folders
and the home connection included. A turn that waited for others to finish is checked again when its place is
free, also on a paused computer: a pause lets that turn run, an account that isn't ordinary doesn't. A
paused computer that is asked for new work says that it is paused, whatever its account.

**When a check fails, nothing new starts and what runs goes on**, as with a pause. Two things also
end turns and jobs: a [changed list of sudo rules](#restricted-mode), and root without a password that came to
stay, by a `sudo` or `doas` rule and not by a password the person typed. On Linux and macOS a
process keeps the identity it was started with, so ending it takes no right away, and an agent's work isn't
lost because its person typed a password for `sudo` in another window. On Linux `no_new_privs` still keeps a running turn
from using `sudo`. On macOS nothing does: a running turn could use a cached password until it ends, which
was already so between two starts of the node. On Windows, once UAC is off or raises programs without
asking, a program of an administrator's account can take the elevated token with no prompt, so a turn that
runs when the policy changes may gain rights until it ends. Its commands still ask the person unless they allowed
everything, and the person can stop it. A start that is repeated finds what already runs.

The server answers `node_account_unsafe`; a turn fails and says why, and a job is marked as failed. The
node writes the exact reason in its log, on the computer only. The app's panel shows that log.

**The tray and the panel say that this computer refuses new work, and why**, and never call it a pause;
`paused` is only the person's pause, or settings that can't be read. The node started by the app asks the
check every 2 seconds, with [what runs](#pause-and-running-work), and when the answer changes it prints
a line of its own, `taskto-refuses-work` and one word:

| Word | Why |
|---|---|
| `passwordless` | `sudo` or `doas` works without a password, or its rules are too wide to accept |
| `rules` | the list of passwordless `sudo` rules isn't the one accepted here, or none was accepted ([restricted mode](#restricted-mode)) |
| `uac` | User Account Control is off, or raises programs without asking |
| `account` | the account has administrator rights, or may have, or is not the one the node started as |
| `unchecked` | the check could not finish |
| `nothing` | the check passes again |

It is not a field of the `taskto-activity` line because an app reads that line strictly: an older one would
drop the whole line, and with it the pause and what runs. An older app puts the new line in its log. An
app that doesn't know a word still says that new work is refused, and an older node prints no such line.

[Settings → Computers](#settings--computers) says that the computer refuses new work, and leaves the reason to
the computer.

Moving from the installed service starts no work, so reading the service's state, removing it and finishing
a move that was cut off never ask this check. The client the app starts afterwards is checked as at any start.

**Why 30 minutes.** `sudo -n true` renews a cached password, so a probe more frequent than the cache's
life, 5 to 15 minutes by default, would keep it alive and never pass again. At 30 minutes the password has
expired by the next probe and work starts again without a restart. The price is that a passwordless rule
added while the node runs is found up to 30 minutes later. Where sudo's `timestamp_timeout` is 30 minutes
or more, the probe itself keeps a cached password alive, and work stays held until `sudo -k`.

Only a `sudo` or `doas` that ran and exited with an error is a "no", or one that isn't installed or that
this account may not execute. A probe that could not start, was killed or didn't finish in its 4 seconds
counts as failed, never lifts an earlier refusal, and is repeated after 5 minutes. Restarting the node asks
at once.

**A cached password and a rule for everything both make `sudo -n true` work.** The node then asks
`sudo -k -n true`, which leaves the cached password out for that one command and neither renews nor forgets it (sudo's
manual, and its source for upstream and for macOS). If that works too, it is a rule, and work ends. If it
doesn't, a password is cached: the node still reads the list, and ends the work only if the list isn't the accepted
one. `doas` has no such question, so only a readable `doas.conf` with a `persist` rule and the word `nopass`
nowhere counts as a remembered password. When the second question gets no answer, the node takes it as a rule: root
without a password is proven at that moment, and ending a turn costs less than letting it go on with it.

**A protected install is unchanged:** it checks at start.

## Pairing

The typed code is for a server or a computer where the link doesn't work. The panel keeps it aside, under **Pair with a code**.

1. In the taskto window, the person presses **Connect this computer** in Settings → Computers and gives their
   password, as today (*built*, for [an app that says it is one](#how-the-page-knows-the-app)).
2. The page shows a link to `taskto://pair` with the server's address and the one-time code, and the person clicks
   it (*built*). It is a link of its own, never opened by a script: the password's answer comes later than the click
   that sent it, and the window is to pass on only what a person clicked.
3. This computer comes to the front (*built*). It shows the server's address, [the whole account](#whose-code-it-is) that gets the computer and what pairing allows, and
   asks. Any page can open such a link, so nothing is paired before that answer.
4. When the person accepts, the app redeems the code and starts the node. The panel shows the check phrase.
5. The person confirms the phrase and the workspaces on the server, as today.

**A server that offers no pairing** (`-paired-computers` is off, the default) is told apart before a code is asked
of it: when the person has entered the address, and again before a code or a link is used, so the code isn't sent there. The app
asks for `GET /node/tunnel` and, only if that is a web page, `GET /healthz`, with no code, credential or cookie, and follows
no redirect. A web page and taskto's own health answer together mean that pairing is off; the panel then
says so, and that the server's operator can turn it on. Anything else (another site, no connection, a wrong code) says nothing here and
gets the client's own message on pairing. The address can be saved either way, for the taskto window.

**A computer that already has the user-mode service** is moved over once, with the person's consent
(*built*): the panel says that a service runs taskto here, and its **Move to this app** button runs
`taskto node service remove`, which removes the service and keeps the pairing, folders and sign-ins
([what it does](paired-computers-user-mode.md#removing-only-the-service)), and then starts the app's own
client. `taskto node uninstall` removes the pairing too, so this is a step of its own. Two nodes can't
run at once, since the second finds `serve.lock` taken, so before each start the app asks
`taskto node service status --json`, and beside a service it starts nothing and shows the state. The
state comes with `active`, whether the service really runs. A service that is installed and not known to
run, as after a move that was cut off right after the stop, is shown as such, with a **Finish moving to
this app** button. Every start asks first: at launch, from the tray, after pairing and after a move. One that is
refused from the tray opens the panel, and so does one at launch when the taskto window isn't open. The panel shows one problem, the first of these: why the last
start was refused or failed, while no client of the app runs; what the client said when it ended with an error;
that the server's address could not be saved. A problem that the notice about the service already explains is not
shown a second time; it is when the service's state can't be read. While no client of its own runs, the app
asks for the service's state again every minute, so what it shows follows the service. The
move is refused while work runs, whether the service or the app's own client runs it. For a protected
install the panel is read-only: neither the app nor the command changes it.

### How the page knows the app

*Built, on Linux, macOS and Windows.* The taskto window, and no other window of the app, adds `taskto-desktop/<version> taskto-folders/1` to the end of its webview's own User-Agent, after a space. The second mark
says that the window passes `taskto://folders` on; an app from before it gets no such link. The page
takes that as a hint only: it decides which button is shown, and the server never reads it. The mark is a
promise that the window passes a [pressed pairing link](#a-pressed-link-for-the-app) on and that the app names the account, since the page
then offers that link and tells the person to check both. So a system whose window can't do that must not send it. An app from before the mark gets the code and the commands.

In an ordinary browser the page has no such link: a browser with no program for `taskto://` may replace the page
with an error, and a page can't ask first. It shows the code and the commands, and says that the code can be entered
in the app, in This computer under **Pair with a code**. In the taskto window, **Pair another computer** gives the same code and commands.

An account with no password can't pair, so the page says that and asks for none.

### Which computer the page is on

*Built.* The page lists the computer it runs on first and calls it *This computer*: in Settings → Computers, where a coding login
runs, in a chat's account and model menus, and where a terminal in a shared folder is opened. The value takes one way, and nothing comes back:

1. The server names the computer to its own node, in the header `X-Taskto-Node` of the answer to `POST /node/connect`. The node keeps
   the number beside the server's address in `status.json`.
2. The app reads that file every 5 seconds and writes `computer <id>` to the window's pipe when it changed. It writes `computer none` when this
   computer isn't paired or is paired with another server than the window's, and `computer` with nothing after it when it can't tell.
3. The window takes a number or `none` only, and sets the attribute `data-taskto-computer` on the top page's root element, at once and after each load, in a way that [gives the page no gesture](#a-pressed-link-for-the-app). The
   script asks for the page's own `location.origin` first, so no other origin gets it, and it never runs in a frame. No message handler or
   function is added for the page to call.
4. The page reads it only in the app, and takes it only when it is one of the computers the server lists for the person who is signed in. So a
   value for another account changes nothing.

**It is a hint for words and order.** No request carries it as a proof and the server never asks for it. A page that sets the attribute itself changes a label.

| Older | What happens |
|---|---|
| server, or node | no number is known, so the app says nothing |
| app | the page sees no attribute |
| page | it doesn't read the attribute |

In each case the page goes by what it [remembered](paired-computers.md#choosing-a-computers-agent-in-a-chat) when the person connected the computer from it, as before.
Beside a protected install the app can't read the gate's files, so that computer keeps its name only.

### From a chat

**Connect this computer** is also in the account menu of a new chat and in the model menu of a conversation. When the
computer is accepted the menu comes back with its coding agents, and one that isn't signed in is signed in from there
([paired-computers.md](paired-computers.md#choosing-a-computers-agent-in-a-chat)). This is the person's own login doing
the chat's work; [Your own agents](#your-own-agents) is the other direction, their agents reading taskto.

### Whose code it is

A hostile page could offer a code of someone else's account on the right server, and the computer would then serve
that person. `taskto node pair-account --server <url> --json`, with the code on standard input, asks
`POST /node/pair/account` ([api.md](api.md#post-nodepairaccount)), which doesn't use the code up. The answer has a
`state` ([its shape](paired-computers.md#answers-for-a-program)): `valid` with the account's address, `refused`
or `unsupported`. The code goes to the client on standard input.

*Built.* What This computer shows, and what the person can do besides **Not now**:

| Case | It says | The person can |
|---|---|---|
| the link names the saved server | the server and the whole address of the account, asked for by itself | connect |
| the link names another server | that this isn't the saved server and nothing was sent to it | continue, which only asks whose account it is; then connect |
| the code was used, expired or isn't valid | so, and where to make a new one | nothing |
| the server is too old to say | that it can't say whose account it is | connect |
| the server offers no pairing | so, and that its operator can turn it on; the code isn't sent | nothing |
| the question failed | why, in the client's words | try again |
| the computer is already paired | with which server; nothing is asked of any | nothing |

**Not now** never sends a pairing request, and stops a question that is still running. The app itself refuses to accept a link whose account
it hasn't asked about, whatever the panel's page does. A newer link replaces the older one with its question, and must be
read again before it can be accepted.

## Signing in

A password sign-in works in the taskto window. Google refuses sign-in in embedded windows, so single
sign-on, passkeys and a password manager go through the system browser. *Built.*

**Sign in with your browser** is a button in the taskto window's frame, beside **This computer** (on macOS also in the app's menu).
It is there because the page [can't say a word to the app](#the-windows-words), and in the frame it is beside the sign-in page,
an ended session or a page that didn't load. The app doesn't know whether someone is signed in, so the button stays after a sign-in too;
pressed then, it can switch the account. The window's process asks `GET /api/login/methods`, with no cookie, until the server
answers, every 15 seconds, and shows the button only for `desktop_sign_in: true`: an older server never gets it, nor does an address at which the
server [refuses sign-ins](install.md#the-addresses-people-sign-in-at).

One sign-in is one transaction: it belongs to the server of the window it was asked in, ends after five minutes,
on **Cancel** in the browser, on a change of server, when the taskto window is closed or when the app quits, and pressing the
button again replaces it. If the browser can't be started, the app says so and offers to try again.

1. The app makes a random verifier and a random transaction id, 32 bytes each, listens on `127.0.0.1` on a port
   the system picks, and opens in the system browser
   `<server>/desktop/sign-in#challenge=<SHA-256 of the verifier>&state=<transaction id>&port=<port>`.
   The three values are unpadded base64url and a plain number; any other form is refused.
2. The person signs in there, however the server allows, and approves **Sign in to the desktop app**. The page
   names the account and can switch to another.
3. The server makes a code: single use, 60 seconds, bound to the challenge, kept as a keyed hash.
4. The browser goes to `http://127.0.0.1:<port>/signin?code=<code>&state=<transaction id>`, or with
   `error=access_denied` in place of the code. The app takes one `GET` of exactly that form with its own transaction id,
   answers `303` to `<server>/desktop/done`, which tells the person to go back to the app, and stops listening. Another state, path,
   method or `Host`, a repeated value or one more is a `404` and doesn't end the wait.
5. The app writes the order *open* with `/desktop/exchange#code=<code>&verifier=<verifier>` to its window's standard input, never to a command
   line, a log or the panel. The window adds its own server and refuses anything that isn't a path there. The page removes both from the
   address, says which account they sign in and asks. On a yes it posts them and gets its session. The code is used up
   in the same write that makes the session. Neither is ever logged.

The [routes](api.md#signing-in-to-the-desktop-app) have the limits and refusals.

**Why a loopback address and not `taskto://signin`:**

| | `http://127.0.0.1:<port>` | `taskto://signin` |
|---|---|---|
| With no package installed | works | nothing opens the link |
| Who receives it | the program that holds the port, which is the app while it waits | whichever program registered the scheme last |
| What the browser asks | nothing | whether to open another program, in words of its own |
| Which copy of the app | the one that asked | the system may start a second one, which has to hand the link over |
| What it costs | the code is in the browser's history, used up and useless without the verifier; the browser must run on the same computer | – |

The page sends a port, never an address, so there is nothing to parse and no other place the code could go.
`taskto://` stays for pairing.

**A link from someone else.** Whoever has an account could approve a sign-in of their own and send its exchange
link to another person, who would then work in the sender's account. In the app the transaction id stops that: an answer
that isn't of the running transaction is dropped. In an ordinary browser nothing can tell the link from a real one, so
the exchange page signs nobody in by itself: it names the account, and the one that would be signed out, and waits for a yes.
The other way round, an approval page someone else opens sends the code to the person's own computer, never to the sender.

A code taken by another program is useless without the verifier. What this doesn't stop is a program already running
as the person that asks for a sign-in of its own; the approval page says to continue only after asking in the app.

The new session keeps how and when the person signed in, so the two-factor requirement and the session policy hold, it ends
when the browser's sign-in would have, and it is no fresh sign-in for what asks for one. To start a new period, the person
chooses **Use another account** on the approval page and signs in again. A code ends with the browser's session. Once made, the app's
session is one of its own: signing out in one leaves the other. Only a browser sign-in that the server
finds and ends in the agent's browser takes the app's along ([agent-browser.md](agent-browser.md#the-server-itself-is-out-of-reach)).
Making and using a code are audited.

## Local connections

### What the node does today

Folders, CLI sign-ins, the browser, jobs and terminals move into the panel with no change of rule.

**The app reads no printed sentence** (*built*). It asks `taskto node` with
[`--json`](paired-computers.md#answers-for-a-program), and an answer with a missing, unknown, repeated or
malformed field is refused whole, as `reply_invalid`. What the client writes on its standard error is shown as it
is; the app's own errors are one code word each, which the panel turns into a sentence: `paired`,
`offer_changed`, `phrase_missing` (the computer is paired, but its phrase could not be read),
`link_invalid`, `server_invalid`, `code_invalid`, `reply_invalid`, `client_failed`, `not_saved` and
`window_failed`. Once the computer is paired, `Pair` answers with the phrase even when the server's address could
not be saved or the client did not start. That problem is the `problem` of `Overview`, a code word too, until a
later save or start succeeds; when both failed, the client's comes first.

**Settings** (*built*) are what `taskto node settings show --json` lists, so the panel shows only those the node
on that system reads. An empty value is a setting nobody set, and setting an empty value clears it. On Windows they
are `browser.chrome`, `browser.allow_lan`, `cli.tunnel_grace`, `cli.keep_awake` and `updates`: that node has
no working folder to choose, never allows everything, takes no uploads and has no home connection.

### Your own agents

*Built.* The panel's **Access** tab adds taskto's [`/mcp`](mcp.md#connect-with-oauth) to the Claude Code and Codex
installed on this computer, for when the person uses them on their own, and removes it again. It is the other
direction of everything else here: nothing runs for the server, so it needs no pairing and no node, and works
beside a service, a protected install or a node that [refuses work](#administrator-rights).

- **The agent signs in itself, with OAuth.** The app runs the agent's own `mcp` commands, and the person approves
  in the browser. No token is in a command, a file the app writes or an environment variable, and the app never
  sees one. There is no fallback to a pasted token.
- **The question shows what will run**: each command as it is run, the file it changes, and that what the agent
  reads goes to that agent's model.
- **An entry named `taskto` is never replaced unasked.** One with another address, scope, program or a header or
  token set by hand counts as another entry. It is shown, without its arguments, query or secrets, and can be
  replaced but not removed here. Each change names the entry that was shown by a hash and the server; if either is
  different by then, nothing is changed.
- **What the server offers is asked first**: `GET /.well-known/oauth-protected-resource/mcp`, with no cookie or
  credential, must name this very address. A server with no public `https` origin has no such page, and the panel
  says so. A server at a private address is asked too, since only the agent on this computer talks to it.
- **Programs are run by absolute path, with fixed arguments and no shell**, from `~/.local/bin`, the system's
  folders and then `PATH`, in an empty folder of the app's, so that no project's settings are read. On Linux and macOS one
  that another account could change is not run. On Windows only an `.exe` is; an npm install, which is a `.cmd`
  script, is said to be one.
- **Claude Code signs in only on a terminal**, so the app gives it one of its own that nobody sees (a
  pseudo-console on Windows) and throws away what it prints. Codex needs none.
- **One change runs at a time.** A sign-in waits up to 10 minutes and ends when the person cancels or the app
  quits. One that was declined leaves the entry, with a **Sign in** button.
- **What an agent may do is what the approval page offers**, a [restricted assistant](mcp.md#restricted-assistants):
  reading documents, and [writing them, using boards and using apps](mcp.md#what-a-connection-may-change), each a
  choice of its own that is off until the person turns it on there. The app neither makes nor sees that choice.
- **Removing ends nothing on the server**: the panel says to revoke the approval in Settings → Access tokens.

Claude Code has no machine-readable `mcp get`, so its text is read strictly: an answer without the fields the app knows
is "Not known", and nothing is changed. Entries that only one project has are not looked for.

### Local MCP servers

- The person adds a server in the panel: a program with arguments, or an address on this computer.
  The taskto server can't add, change or start one; it sees names and tool names.
- The node starts it and relays it beside taskto's own tools, so its configuration and secrets are
  in no CLI's settings, environment or command line. `--strict-mcp-config` stays.
- It is offered only to CLI turns on this computer, not to the built-in agent, `/mcp` or a turn
  elsewhere.
- Every call asks through the CLI's permission prompt, also in a conversation that allows everything:
  the relay refuses a call that carries no answer. Results enter the conversation, so they reach
  the taskto server and the model's provider. The panel says so when a server is added.
- A local server runs as the person and is as trusted as any program they start.

### Localhost and databases

A CLI's commands on this computer already reach localhost: there is no network wall in a node. What
is refused today is the agent's **browser**, whose only switch, `browser.allow_lan`, opens whole
private ranges.

- The panel gets a list of **local services**: an exact address and port with a name. The browser's
  filter allows those and nothing else private, checked on the connected socket. Removing one ends its
  open connections.
- The node's own ports (relay, filter, approval hook) can't be added.
- **Databases go through a local MCP server.** taskto builds no database client and stores no
  database password. The panel recommends a read-only database account.

### Local models

The built-in agent answering with a model that Ollama, LM Studio or another program serves on this computer is described in
[local-models.md](local-models.md). The panel's **Local models**, in Access, sets, checks and turns off the
program ([as built](local-models.md#the-screens-as-built)).

### Direct link to the server

The node dials public addresses and loopback, so a server on the same machine works today. A server
at a private address is refused.

- The person may allow **one** server at a private address, in the panel, while pairing. The
  permission is for that host only and is removed with the pairing.
- HTTPS is still required outside loopback, with a certificate the computer trusts. There is no
  "ignore certificate" switch.
- A redirect to another host is refused, as today. The same origin is used for pairing, the tunnel and
  every reconnection.

## Toolkit

| | For | Against |
|---|---|---|
| **Wails v3** (recommended, for the panel and tray) | Go; tray, menus and one local window; stable since October 2026 | young; needs cgo on macOS and Linux; gives every window its bridge, so it doesn't show the server's pages |
| Tauri v2 | mature, explicit permissions per window | adds Rust to a Go project |
| Electron | the same Chromium everywhere | large; ships and patches a browser; a Node process with full rights |

- The app is a Go module of its own in `desktop/`, so the toolkit is not in the server's `go.mod` and
  `go test ./...` needs no webview headers.
- The taskto window uses the system's webview directly: a small host per system in `desktop/window_*`. On
  Windows it takes only the core of the WebView2 binding: the generated part crashes at start on
  64-bit Windows.
- **Advisories, checked on 2026-12-24:** none is open for Wails 3.2.0 or the WebView2 binding. Most of the
  published ones are holes in the bridge between a page and the app, which the taskto window doesn't have.
- If the panel fails slice 1 on some system, Tauri is compared next, then Electron. The window's host stays.
- The panel is React in `web/src/desktopPanel/`, with the web app's components and its own messages
  (*built*). It is a second Vite build (`web/vite.panel.config.ts`, `make desktop-panel`) into
  `desktop/panel/dist`, which the app embeds. The server's build has none of it. It calls the app through
  `bridge.ts` only, which refuses a reply of another shape, and makes no request to a server.

## Releases

- **Packages:** a signed and notarized `.dmg` (Apple silicon), a signed per-user installer for
  Windows (x64, arm64), AppImage and `.deb` for Linux (x64, arm64).
- The app comes from the same release as the node but has **a manifest of its own**, signed with the
  same keys, so nodes already installed read theirs unchanged.
- The app and the node it carries are one package with one version. The node's own updater is off when
  the app runs it.
- The Release workflow builds the packages, checks each on its system, signs the manifest and uploads both
  ([releasing.md](releasing.md#the-desktop-apps-assets)). Signing certificates are needed before the public release.
- **Preview packages** are *built*: the same five, unsigned (ad hoc on macOS), kept as artifacts of a workflow run and never
  published by it ([releasing.md](releasing.md#preview-packages-of-the-desktop-app)). Certificates and
  notarization are what is left of slice 6.

### Updates

*Built.* The app looks for a release half a minute after it starts, once a day after that with some jitter, and when the person
chooses **Check now**. The address and the two keys it trusts are in the program: no flag, variable or
file changes them.

**What it takes.** `desktop-manifest.json` names the product, the version, the node's protocol, when it was published and expires,
and each package's kind, system, architecture, name, size and SHA-256. Its signature is checked before the
file is read, and covers a label of the app's own in front of the bytes, so a node's manifest signed with the
same key is never the app's, nor the reverse. The rules are the node's: never an older version, never another
major version or protocol by itself (the panel links to the release), nothing expired. A preview may move to any
release, a development build never updates, and a release without packages of the app is not an error.

The panel shows a small plane while checking and downloading. It lands when the package is ready.
During installation the plane flies until the app closes. After the new version passes its startup
health check, the panel shows the installed version with a landing until the next update check.

**When it fails.** The app looks again after an hour, then after two, four and so on up to a day. A package that
isn't the file the manifest names, or that isn't an app of that version, is refused after three tries, also across
restarts, until the person chooses **Check now** or another version is out, and so is one whose installation fails three
times for no known reason. What may pass is never a reason to refuse a version, before the installation or during it: no
network, a full disk, files in use, or a tool of the system that failed. On Windows a failed installer counts as a full
disk when less than 256 MiB are free. A version that started and wasn't healthy is refused at once, unless the disk
is full. A download has no time limit for as long as bytes arrive (6 hours in all): it ends when
nothing came for a minute.

**When.** The package is downloaded and checked in the background. While the app runs (for the rest, [below](#on-quit-and-at-the-next-start)), it installs it by itself only while
the taskto window is closed and the node is quiet. It orders the node to **hold**: the node refuses new work
of every kind, looks twice for turns, jobs, sign-ins, terminals, browsers and file transfers, and answers whether
anything runs. A transfer, in a shared folder or a conversation's working folder, counts while a request is open
and for 30 seconds after the last one, so an update doesn't fall between two chunks. One that pauses for longer can be
cut: an upload resumes at the bytes the computer holds ([paired-computers.md](paired-computers.md#resumable-uploads)),
and a read fails and is asked for again. What can't be read, and a node that doesn't answer, count as busy, and a
busy node goes on as before. While the node is held, the app looks at the window and at the switch once more, and keeps
the window from opening until it has ended. **Restart to update** doesn't wait for the window, and asks the question of Quit when something runs; a yes ends the turns for good there too. An update by itself installs only while nothing runs, and never gives that order. During a file transfer it says so and asks the person to try again. On Windows a background
job uses the node's program, so the update waits for it. A switch in the panel, on at first, turns the daily check
and the installation by itself off. If the settings file can't be read, updates are off and the panel says so. A hold is not a pause: the person's pause is neither changed nor lost, and the tray, the panel and the server are told of neither a pause nor a [refusal](#checks-before-work). New work asked for in that moment is answered like during a pause.

A node that [refuses new work for its account](#checks-before-work) can still be held, but it runs only because it was started before: started again, the same check may stop it. So the app doesn't install by itself then, and says why; it does once the check passes again. **Restart to update** works at once, and the new version is not judged by whether that node starts.

#### On quit and at the next start

The taskto window is normally open, so an update that is ready doesn't wait for it to be closed.

- **When the person quits**, the app holds the node in the same way and, when nothing runs, hands the update over before it ends.
  The app stays ended. Only a person's Quit does this: the one of the tray, the panel, the app menu or the Dock, and closing the last window where there is no tray. A logout, a
  shutdown, a signal and a crash never begin an installation. Quit waits at most 10 seconds for the answer, and then ends without the update.
  After a yes that ends running turns, and beside a background job, nothing is installed: the next start looks again.
- **At the next start**, before any window opens, the app installs an update that was left ready. It keeps the
  signed manifest beside the package (`ready.json`), and checks the signature, the expiry, the protocol, the version and the package's hash
  again, with no network. The app must be of the version and in the place it was prepared for. It then asks `taskto node running --json`
  what the computer runs with no node, which on every system includes background jobs. Work that can't be read is work. With no node running there
  is no file transfer to wait for.
- **The switch** for automatic updates applies to both, and so does everything the app [can't replace](#updates) today.
- **A version installed on quit is not proven yet.** At the person's next start it hands itself to the helper, which starts it, watches
  it and puts the earlier version back if it isn't healthy, as after any update. If the helper can't start, the new version opens
  unwatched, and the third such start that isn't healthy puts the earlier one back. So does a start by a pairing link, since the link would be lost on the way.
- **What fails on quit** opens nothing. The earlier version stays, and the next start says why.
- **A start while the update is being installed** leaves a mark and ends, and the app opens when the installation is over.
- **A start while the app is quitting**, up to those 10 seconds, isn't lost: the app remembers it, with its pairing link, opens no window
  while it ends, and starts itself again once it has ended. If an update was handed over by then, that start is the one of the line above, and
  a pairing link that came with it is lost: the person presses it again in the browser, since the app writes its one-time code to no file.
- **An update is begun once at a start.** If that fails, the app opens and tries again after its usual wait, never at every start.
- A node that refuses new work doesn't hold these two back: the node ends with the app or doesn't run yet, so the update restarts nothing. The new version is not judged by that node.

A shutdown right after Quit can still cut the installation off. On Windows the helper asks the system whether it is shutting down before it replaces
anything, and leaves the update to the next start if so. Linux and macOS replace the app in one step, so a whole app is there at any moment. An installation cut
off before it replaced anything is done at the next start. One cut off later is undone, by the next start or on Windows by the next sign-in, and
tried again after an hour, since the version is not at fault.

#### How it is installed

The app starts a copy of itself, which outlives it, waits until the app and its node have ended, checks the
package's hash again and replaces the app. It keeps the earlier version, starts the new one, and waits until
the panel has drawn itself and, if the node ran before and took new work, the node runs again. If that doesn't happen it puts the
earlier version back and starts it, and that version is not tried again until the person asks.
Quitting waits up to 5 seconds for a preparation to clean up, while the node ends. If the disk is so full that not even the journal can be written, the earlier version still starts.
A journal in the app's settings folder (on Windows `%LOCALAPPDATA%\taskto-desktop\updates`) says how far an
update got, so the next start finishes or undoes one that was cut off. The pairing, the settings and the web
session are in other folders, which no step touches.

On Windows a program that has a file open, such as a virus scanner or another process of the app, can refuse its replacement for a
moment. So the rename that puts the journal, the other small files and the settings in place, and each file of the earlier version when it is put back,
is tried again for 2 seconds while the system says that access is denied or the file is in use. Any other error fails at once. Until the
rename succeeds the old file stays as it was.

| Package | What is replaced |
|---|---|
| AppImage | the file it was started from, by one rename |
| Windows | the programs, by the installer without its windows; the next sign-in finishes an update that was cut off |
| macOS | the whole `taskto.app`, swapped in one step for the one in the disk image. It is unpacked from the image whose hash was just checked, never from an earlier copy, after `codesign` accepted it and found the same identifier, and the same team once there is one |
| `.deb` | nothing: only an administrator can. The panel shows the commands and links to the release |

The app says so, and replaces nothing, where it can't: started from the disk image, from the temporary place macOS runs a
downloaded app from, or from a folder the person can't write.

**Limits.**

- Without a certificate, the trust in an update is the release key alone. A file the app downloads itself carries no mark of
  the web, so SmartScreen and Gatekeeper are not expected to ask again; Smart App Control may refuse the new version,
  which then goes back. macOS asks for the microphone again after each update, since an ad hoc signature gives the
  app no lasting identity.
- On macOS, and during an installation on every system, a start by a pairing link may lose the link: press it again.
- On Windows an installer that was cut off can leave no app to start until the next sign-in puts the earlier one back.
- On Linux and macOS a power cut during the first start of a version that can't start at all leaves that version in
  place, and the person installs the app again. The earlier version is the file `previous`
  in the updates folder on Linux, and on macOS the hidden folder `.taskto-desktop-update` beside the app.
- CI updates real packages on Linux (AppImage), Windows (x64) and macOS, back from a broken version, on quit, and at the start after the app was killed. No test logs out or shuts a computer down. The Windows
  installer for arm64, the `.deb`'s message, a version that hangs and a node with work are covered by unit tests only.
- An AppImage on a system without FUSE needs `APPIMAGE_EXTRACT_AND_RUN=1` or `--appimage-extract-and-run`; the update keeps that way of starting.

## Settings → Computers

*Built, except the names of MCP servers and local services, which come with slices 8 and 9.*

The server shows what the node reports: whether it is paused, what it runs, whether the desktop app runs
it, and its version. The node answers on a **route of its own**, `GET /activity/users/{user}`, behind the
paired user and identity, however it was started: replies are decoded strictly, so a new field in an old
one would break older servers. Whether the computer [refuses new work](#checks-before-work) came later: the
server asks for it with the header `X-Taskto-Activity: refuses`, and only then does the node add the field
`refuses`. An older server doesn't ask and gets the old reply; an older node ignores the header, and its
page says nothing of a refusal. A [model's reply](local-models.md) is asked for in the same way
(`X-Taskto-Activity: model`). The running items have the closed shape of
[running work](#pause-and-running-work).

The server asks when the page does (`GET /api/me/nodes/{node}/activity`,
[api.md](api.md#get-apimenodesnodeactivity)), waits 5 seconds at most, and keeps nothing. An older node
answers `404` and shows as not reporting, never as idle. The page asks again every 10 seconds while its tab
is visible, with one request at a time that it gives up after 8 seconds. Hiding the tab cancels the request
and clears the report, so old work never shows as current. It says that a pause is changed only at the computer, and has no button for it.

## Slices

The first release is slices 1 to 7. Slices 8 to 10 don't depend on each other.

| # | Title | Depends on |
|---|---|---|
| 1 | Design, prototype, refusal of administrator rights, the window's own process, ending with the app, CI | — |
| 2 | Node: pause and running work (*built*), checks before work (*built*), moving from the service (*built*), machine-readable pairing and checks (*built*), the Windows settings (*built*) | 1 |
| 3 | App: tray and This computer (the tray, the pause button, the list of running work and the React panel are *built*), with the server's activity route, paused state and Settings → Computers (*built*) | 2 |
| 4 | Pairing from a link and the sign-in hand-off, with a package that registers the link | 3 |
| 5 | The whole web app in the window: popups, uploads, downloads, notifications, microphone | 1, 4 |
| 6 | Packages and signing (packages and the signed manifest are *built*; certificates and notarization are not) | 4 |
| 7 | Updates (*built*) | 6 |
| 8 | Local MCP servers | 3 |
| 9 | Local services in the browser's filter | 3 |
| 10 | A server at a private address | 4 |

### 1. Prototype

Code in `desktop/`, run on real Windows, macOS and Linux machines. It passes when, on all three:

- a page in the taskto window can't reach Go code, tried by calling the toolkit's message handlers
  directly;
- the session survives a restart, and live updates, uploads, downloads and the microphone work;
- `taskto://` links reach the app when it is running and when it is not;
- the tray works, on GNOME and KDE too, or the window replaces it.

If the first point fails, or two others do, the toolkit choice is reopened.

#### What the prototype showed

Each check used a page made to attack the app: it calls every bridge it knows, frames, opens and moves
to another address, follows a redirect there, and asks for the camera.

| Check | Linux | Windows 11 | macOS |
|---|---|---|---|
| The page finds a bridge or reaches the panel | no | no | no |
| The page shows another address (frame, popup, redirect, script) | no | no | no |
| The sign-in cookie is kept after a restart | yes | yes | yes |
| Killing the app ends the client and the window | yes | yes | yes, with a stand-in client |
| A normal end of the window and of the client | clean | clean | clean, with a stand-in client |
| A blank popup, and a new window for the server's own page | ignored; opens in place | ignored; opens in place | ignored; opens in place |
| The page's process sees the person's files | no, in WebKit's sandbox | not tried | not tried |
| The webview can't start | a message, and the window ends | a message, and the window ends | not tried |
| Started elevated | refused, with the reason | refused, with the reason | the tests only |

Linux: Wayland and WebKitGTK 4.1, on a headless display. Windows: 11 Enterprise in a virtual machine, as
a standard account in its desktop session, and as an administrator for the refusal. macOS: 27.3 on Apple
silicon, in its desktop session: the windows took the keyboard's focus, and typing, copying and pasting
worked, with keys and clicks sent from inside the app. Its account has `sudo` without a password: the real client refused to start and the panel showed why, and a
stand-in that waits as the client does took its place.

An earlier build on Linux also paired with a real taskto server from a `taskto://` argument, handed a second
launch's link to the running app and quit from the tray menu. It showed the server's pages in a toolkit window:
without the gate, the attacking page changed the app's settings. That is why the window has its own process.

**Not tested:** outside links pressed with VoiceOver; single sign-on, uploads, downloads, live updates,
the microphone and notifications; Windows on ARM (it compiles). What the prototype left open and the packages
have shown since is [below](#what-the-preview-packages-showed).

**The tray and Quit** were tried on Linux on a headless display, with a stand-in client: each state in a real tray,
the question answered both ways, a signal while it was open, a desktop with no tray, and a tray that went away.
A logout while the question is open is not tried on Windows or macOS.

**What Quit does to a turn** was tried on Linux, in a container with a virtual display, a real taskto server and a
stand-in for the Claude Code CLI, by the app's own windows. Quit and Stop with a turn running, Quit with the server
frozen, Quit with the server gone until later, and Quit with a background job beside the turn: each time the client ended within
about 2 seconds, the turn was stopped and did not run again after the next start, and the job went on. After the
app was killed, and after a `SIGTERM` as at a logout, the turn ran again. On Windows and macOS only the tests ran.

**taskto first** was tried on Linux only, in containers with a virtual X11 display and a stand-in page as the server: the first page, a start with a saved server and its kept
cookie, the button in the frame, a second start, a pairing link while the app ran and as its first start, a killed window, and each window closed, with a
tray and without one. The page tried to say the word by every handler, the console, an address and made-up clicks. Pressing the button on macOS, and Wayland, were not tried.

**The panel** was tried in the app's own window on Linux, on a headless display, in English and Brazilian
Portuguese, light and dark, with a stand-in for the client, the service and the pairing, and the real `taskto node`
for the rest: a pairing link and a second one that replaces it, pausing, a shared folder, the checks, a start refused beside
a service, Quit and Stop with a turn and background jobs running, a move refused, finished and cut off, the protected install, and the window closed to the tray and shown again.

**Files and folders** were tried on Linux only, in a container with Arch Linux, WebKitGTK 2.54.3 and a real taskto server, with a small
GTK program as the place the files were dragged from, not a real file manager:

| Check | Before | Now |
|---|---|---|
| The file picker (paperclip) | works | works |
| A file dropped on a conversation and on My files | nothing happens | attached; uploaded (X11) |
| A folder dropped on a conversation and on My files | nothing happens | its files attached; uploaded with its subfolders (X11) |
| A file, a folder and a link dropped on a test page, on Wayland (sway) | not tried | files and folder arrive; the link goes to WebKit as before |
| Names with spaces and accents, a 60 MB file, a folder with a link and `.git` in it | not tried | arrive; the link and `.git` are left out and named |
| A page that starts a drag of a `file://` address, takes no drop, or asks for files again after one | not tried | gets no file |
| The dropped folder on disk, seen from the page's process | not tried | not there |
| A file copied in another program and pasted | nothing happens | arrives (X11 and Wayland) |
| **Choose a folder…** in the panel: closed, and chosen and shared | – | shares nothing; shared read only (X11) |

On Windows and macOS none of this was tried. From the code, the picker and drops are the webview's own, WebView2 leaves drops from
outside on unless told otherwise, and the macOS window answers the page's request for files with the system's panel; the panel's
folder dialog is the toolkit's.
A real file manager was not tried either. Since then the drop, the paste and the pages that make one up are run by CI in the installed package on
Ubuntu 24.04 (X11), again with a small GTK program as the other program. Pasting was tried by hand on Wayland too, in a headless sway with `wl-copy`: a copied
file arrives. There the page saw no paste of a copied link, before this change either, so that case is checked on X11 only.

**Known gaps:** a paired computer has no way to unpair in the panel, which shows the command instead. On Linux the
panel takes its language from the system's locale, which must be installed, and doesn't read `LANGUAGE`, as the tray does:
the two can then differ.

#### What the preview packages showed

The packages of one preview build (`0.0.0-preview.12.g187b425c732c`), installed as a person would and driven from
outside through the window, the tray and `taskto://` links, against a real taskto server and with a stand-in for the
Claude Code CLI. **None of this ran on a person's own computer.** Linux is containers with a virtual X11 display:
Debian 13 with KDE Plasma 6 and Ubuntu 24.04 with GNOME Shell. Windows (x64, a standard account) and macOS (26, Apple
silicon) are GitHub's hosted runners, with packages built there from the same source.

| Check | Linux, in containers | Windows, hosted runner | macOS, hosted runner |
|---|---|---|---|
| The package installs and the panel is painted | yes: `.deb` on both, AppImage on Ubuntu | yes | yes |
| The system opens a `taskto://` link in the app | yes | yes | yes |
| Pairing, with the same phrase on both sides | yes | yes | yes |
| A turn; **Pause** refuses a new one and **Resume** takes it | yes | yes | yes |
| Quit with a turn: the question, Cancel keeps all, agreeing ends the app, the client and the CLI | yes | yes | yes |
| The button that Return presses in that question | Cancel | No | **Quit** |
| The ended turn after the next start | **runs again** | doesn't, within 30 s | doesn't, within 30 s |
| A background job outlives Quit and is seen again | yes | not tried | yes |
| After a restart of the app: same pairing, online by itself | yes | yes | yes |
| The window closed, and shown by a second start | yes | yes | yes |
| **Open taskto.ai** shows the window | yes | **no: it stays hidden** | yes |
| The window is still signed in after a restart | yes | yes, with `-window` started by hand | yes |
| The icon's states, its menu, Pause and Quit from it | yes, on KDE and GNOME | not tried | yes |
| Cmd+Q, and **Quit** in the Dock's menu, ask with work running | – | – | yes |
| A logout with work running | not tried | not tried | a simulated logout event only: ends with no question, the job stays |

Also on Linux: the server's **Your computers** followed what ran, paused and stopped; a move from the installed
service kept the pairing, and was refused while a turn ran; pairing and sign-in outlived a restart of the container. In the
Ubuntu container about half of the starts showed a blank window, and so did a plain WebKitGTK window with none of taskto's code; on a
hosted Ubuntu 24.04 runner, with the same WebKitGTK, the panel was painted in 20 of 20 starts.

**Faults found:**

- On Windows the app starts the web window hidden, so **Open taskto.ai** shows nothing.
- On Linux a turn that Quit ended ran again when the app next started, though the question says that it ends. *Fixed since:*
  the app tells the node that the person ended the work, and the turn is settled as stopped.
- On macOS Return in the Quit question ends the work; on the other two it keeps it.
- On all three a computer that waits to be accepted showed as **Offline**, not as needing attention. Fixed since, with a server that has the fix too.

The hidden web window is *fixed since:* the app gives its children no console instead of asking Windows to hide their
windows, and lets the window come to the front. The package's check opens the window from the panel and the tray.

**Not tried:** any of it on a person's own computer; the first start of an unsigned package past SmartScreen and
Gatekeeper; the icon in the Windows notification area (the runner showed no icon of a second account, a stand-in's
included); a background job on Windows; a real sign-out or restart of Windows, macOS or a Linux desktop with work running; a real CLI's sign-in;
Wayland with the packages; AppArmor, which the containers don't enforce.

`make desktop` builds the panel and the app into `bin/`, beside `bin/taskto` from `make build`. The app alone
is built in `desktop/`, with a placeholder page when the panel isn't built. The `production` tag leaves out
the toolkit's developer tools and its development server, which an environment variable could otherwise
point the panel at:

```sh
go build -tags gtk3,production -o ../bin/taskto-desktop .                        # Linux, with the headers of WebKitGTK 4.1
go build -tags production -o ../bin/taskto-desktop .                             # macOS
go build -tags production -ldflags=-H=windowsgui -o ../bin/taskto-desktop.exe .  # Windows
```

CI builds and tests it on all three (`.github/workflows/desktop.yml`).

## Tests that prove each rule

| Rule | Test |
|---|---|
| An agent is connected and removed with exactly the commands shown, and Claude Code on a terminal | `TestAnAgentIsConnectedAndRemovedWithTheCommandsShown`, `web/src/desktopPanel/LocalAgents.test.tsx` |
| An entry that isn't taskto's is replaced only as shown, and its secrets are not | `TestAnEntryThatPointsElsewhereIsReplacedOnlyAsShown` |
| No agent is changed for another server, or for one without sign-in for agents | `TestNothingIsChangedForAnotherServerThanTheOneShown`, `TestAServerWithoutSignInForAgentsChangesNothing`, `TestOnlyAServerThatNamesItsOwnAddressOffersSignIn` |
| An agent's sign-in can be stopped and ends with the app | `TestAWaitingSignInIsStoppedAndRunsAlone` |
| A program others can change, or a script, is not run | `TestAProgramOthersCanChangeIsNotRun`, `TestAnAgentThatIsOnlyAScriptIsSaidToBeOne` (Windows) |
| The server's pages reach nothing local | a page calls every known bridge entry point; nothing runs |
| The panel's process answers the panel only | `TestOnlyThePanelReachesTheApp` |
| The window stays on its server, and a blank popup replaces nothing | `TestTheWindowStaysOnItsServer`, and the attacking page on each system |
| A server with an international name is the one the webview reports | `TestAServerWithAnInternationalNameIsTheOneTheWebviewReports` |
| On Linux the window needs a working sandbox | `TestTheWindowNeedsAWorkingSandbox`, `TestTheEnvironmentCannotSwitchTheSandboxOff`; that the page's process is in it is checked by hand |
| A webview that fails is explained and ends the window | `TestAWebviewThatFailsIsExplainedAndEndsTheWindow` (Windows) |
| A node the app started has no updater of its own | `TestANodeTheAppStartedNeverUpdatesItself`, `TestOnlyTheFirstWordSaysTheAppStartedTheNode` |
| The window is its own process, one per server | `TestTheTasktoWindowIsAProcessOfItsOwn` |
| A start with a saved server shows taskto and keeps This computer hidden; with none it asks for the address only | `TestTheAppStartsWithTasktoAndKeepsThisComputerHidden`, `TestTheFirstAddressIsSavedThenOpenedAndThePageGoes`; `web/src/desktopPanel/PanelApp.test.tsx`, "with no server…"; on Windows `desktop/packaging/check/windows-open.ps1` |
| The app takes only the closed words from the window | `TestOnlyTheClosedWordsReachTheApp` |
| The page and its processes can't say a word | `TestOnlyTheFramesControlCanSpeakToTheApp`; a page that tries, in `.github/scripts/windowcheck`, on each system in CI |
| Only a press on a link in the server's own top page is passed on | `.github/scripts/windowcheck` with `-press`, which presses for real a pairing link, the link to the folders, a link in a frame, one in a frame for the top page, one that redirects and one a script follows: on Linux and macOS in CI, on Linux also with the focus moved to a pairing link. On Windows CI presses the link in the installed app, and that page tries the rest with no press. With no press, on each system: a page that follows its link, under the pointer or focused, the moment the window sets its attribute, in a microtask and up to 1.2 seconds later, before and after a reload. `TestTheAppsScriptGivesThePageNoGesture`, `TestOnlyAYesAnswersThePairingQuestion` (Windows) |
| A pairing link reaches the app only if it is exact, short and for the window's own server | `TestOnlyAPairingLinkToTheWindowsOwnServerReachesTheApp`, `TestTheLongestServerNameStillFitsTheWord`, `TestTheWindowAsksOnlyForItsOwnServersPageAndLink`, `TestTheScriptHoldsTheAddressAsTextOnly` |
| The window's marks are ones the page knows | `TestTheWindowsMarkIsOneThePageKnows`; `web/src/files/myFiles.test.tsx`, "the way to share a folder…" |
| The way to the folders shows them and does nothing else | `TestThePressedWayToTheFoldersShowsThemEachTime`, `TestTheWindowAsksOnlyForItsOwnServersPageAndLink`, `web/src/desktopPanel/PanelApp.test.tsx`, "each press on the way to the folders…" |
| The app names this computer only to the window of the server it is paired with | `TestTheAppNamesItsComputerOnlyForTheServerItIsPairedWith`, `TestTheWindowIsToldItsComputerOnceAndAgainWhenItChanges` |
| The window puts only a computer's number, or none, on its own server's top page | `TestOnlyAComputersNumberReachesThePageAndOnlyItsOwnServers`; `.github/scripts/windowcheck` in the real window, also after a reload and not in a frame, on each system in CI |
| On Windows a protected install's status file names neither the server nor the computer | `TestWindowsUserStatusNamesTheServerAndTheComputerAndAProtectedOneDoesNot`, `TestWindowsGateReconnectAndStop` |
| The page takes it only in the app, and only for one of the person's own computers | `web/src/settings/hereComputer.test.tsx`, "nothing changes for…", "what the app says wins…" |
| A server and a node of other versions still connect | `TestAServerThatNamesTheComputerOrNotIsConnectedToAlike`, `TestOnlyOnePlainNumberNamesTheComputer` |
| The app looks up an account by itself only on the saved server | `TestALinkToTheSavedServerShowsItsAccountByItself`, `TestALinkToAnotherServerSendsNothingUntilThePersonAgrees`, `TestAPairedComputerAsksNobodyAboutALink` |
| Dismissing a link sends no pairing request | `TestDismissingALinkNeverPairs`, `TestALinkDismissedWhileTheServerIsAskedSendsNoCode` |
| Only a link whose account was asked about can be accepted, and the rest is said plainly | `TestOnlyAKnownAnswerAboutALinkCanBeAccepted`, `TestAFailedQuestionAboutALinkCanBeAskedAgain`, `web/src/desktopPanel/Whose.test.tsx` |
| A window that went by itself is noticed, one the app closed is not | `TestTheAppHearsOfAWindowThatWentByItselfOnly` |
| On Windows **Open taskto.ai** shows a painted window, a second press brings it to the front, and the node has no console | `desktop/packaging/check/windows-open.ps1`, on the installed package; `TestAChildHasNoConsoleAndItsWindowIsNotHidden` (Windows) |
| A drop on Linux gives the page only what was dropped | `TestADropListsOnlyWhatWasDropped`, `TestADroppedFolderNeverLeadsOutOfItself`, `TestADropThatIsTooLargeStopsJustPastTheLimit`, `TestADroppedFileThatCannotBeReadIsNamedAndNotGiven`; CI drops a file on the installed app's window |
| A page can't make up a drop or a paste, and a grant is used once | `.github/scripts/windowcheck` with `-files`, on Linux in CI: a page that drags or copies a `file://` address of its own, one pasted from a copied link, and a page that makes the events itself and asks for files again after a real one, and five pastes in quick succession, which each arrive |
| A drag over the window lets the page do nothing as the person | `.github/scripts/windowcheck` with `-files drop`, on Linux in CI: the page has text selected and tries to copy it, which WebKit allows only with a gesture, at each event of the drag and of the drop and from built-in functions it has replaced |
| A page that takes no drop gets no file | `.github/scripts/windowcheck` with `-files drop_refused`, on Linux in CI |
| Choosing a folder shares nothing by itself | `TestTheFolderPickerSharesNothingByItself`, `web/src/desktopPanel/PanelApp.test.tsx`, "folders: empty…" |
| Nothing starts elevated | `TestAnElevatedStartIsRefusedAndExplained`, `TestElevatedIDs`, `TestWindowsRunnerToken` |
| The tray says one of five states, in words and in shape | `TestTheTrayShowsOneOfFiveStates`, `TestTheTrayTextSaysTheStateAndHowMuchRuns`, `TestEveryTrayStateHasAShapeOfItsOwn`, `TestTheTrayIsReadAgainOnAnEventAndByItself` |
| The app starts no client beside a service, and a refused start opens the panel | `TestTheAppStartsNoClientBesideAService`, `TestLaunchAndTheTrayStartOnlyThroughThePanel`, `TestARefusedStartOpensThePanel`, `TestARefusedLaunchStaysBehindTaskto` |
| The panel shows one problem, and it follows the service | `TestARefusedStartIsShownBeforeAnOlderFault`, `TestTheProblemFollowsTheServiceItNames`, `TestPairingBesideAServiceShowsThePhraseAndStartsNoClient` |
| A computer that waits to be accepted needs attention, and never reads as offline between tries | `TestAPendingComputerIsToldItWaitsAndAnUnknownCredentialNothing`, `TestAComputerThatWaitsToBeAcceptedNeverReadsAsOffline`, `TestTheTrayShowsOneOfFiveStates`, `web/src/desktopPanel/PanelApp.test.tsx`, "a computer that waits to be accepted…" |
| A server without pairing is said to be one, and nothing else is | `TestOnlyATasktoServerWithoutPairingIsSaidToOfferNone`, `TestTheServerBinaryDoesNotMountThePairingRoutes`, `web/src/desktopPanel/PanelApp.test.tsx`, "a server without pairing…" |
| Asking about pairing sends nothing private, and the code never goes to a server without it | `TestAskingWhetherAServerPairsSendsNothingPrivate`, `TestAServerThatOffersNoPairingNeverGetsTheCodeAndStillOpens` |
| The tray says nothing untrue beside a service | `TestTheTrayTellsTheTruthBesideAService`, `TestTheTrayReadsTheServicesOwnLink` |
| Stop client asks what the panel's Stop asks, only while something runs, and never beside Quit's question | `TestStopFromTheTrayAsksBeforeItEndsWork`, `TestStopAsksWhatThePanelsStopAsks` |
| Quit asks only while something runs, once | `TestQuitAsksOnlyWhileSomethingRuns`, `TestQuitAsksWhenOnlyJobsRun`, `TestASecondQuitOpensNoSecondQuestion` |
| A start while the app quits opens it again once it has ended, with nothing of the start but its pairing link | `TestAStartWhileTheAppQuitsOpensItAgainOnceItHasEnded`, `TestTheAppStartsAgainAsTheProgramThePersonStarted` |
| Quit and Stop say what ends and which jobs go on, in both languages | `TestTheQuestionSaysWhatEndsAndWhatKeepsRunning`; `web/src/desktopPanel/PanelApp.test.tsx`, "Stop with…" and "a restart asks…" |
| Only a person's yes ends the turns for good, by Quit, Stop client, Stop, the panel's Restart after a changed setting or Restart to update | `TestOnlyThePersonsYesTellsTheNodeThatTheWorkEndsForGood`, `TestAYesIsForgottenWhenTheClientStartsAgain`, `TestOnlyAnAppThatSaysSoEndsTheTurnsForGood`; `web/src/desktopPanel/PanelApp.test.tsx`, "stopping while work runs…" and "a restart asks…" |
| A node whose turns don't end is still gone 30 seconds after its app | `TestTheLimitRunsEvenWhenTheTurnsNeverEnd` |
| A turn ended that way never runs again, also when the server couldn't be reached; one that a crash or a logout cut off does | `TestATurnThePersonEndedOnTheComputerIsStoppedAndNeverRunsAgain`, `TestATurnAPersonEndedIsStoppedAlsoForTheNextNode`, `TestATurnThatACrashOrALogoutCutOffStillRunsAgain` |
| A job outlives the node, and a stop asked while the computer is away is sent when it is back | `TestAJobOutlivesTheEngineThatStartedIt`, `TestAStopAskedWhileTheComputerIsOfflineIsSentWhenItReturns` |
| A service problem is said once, and always when the service can't be read | `web/src/desktopPanel/PanelApp.test.tsx`, "is said once…", "is still shown when…" |
| The Mac's menu and its shortcut ask too | `TestTheAppMenusQuitIsNotTheSystemsOwn`, `TestTheMacMenusQuitIsNotTheSystemsOwn` (macOS) |
| Enter never ends the work on Windows | `TestEnterKeepsTheWorkAndOnlyYesEndsIt` (Windows) |
| The system's own quit never waits for the question | `TestAQuitFromTheSystemNeverWaitsForTheQuestion`; a signal with the question open is checked by hand |
| With no tray, the app can still be reached and quit | `TestATrayCountsOnlyWhereADesktopShowsIt`, `TestClosingThisComputerNeverLeavesAnAppNobodyCanReach`, `TestAWindowIsShownAgainOnceTheTrayIsGone`, `TestWithNoTrayOneWindowIsAlwaysInReach`, `TestThePanelCanQuitAndKnowsOfTheTray` |
| The tray and the dialogs speak both languages | `TestBothLanguagesHaveEveryWord`, `TestTheSystemsLanguageIsChosen` |
| Stopping the client never waits for the app's own menu | `TestAStopNeverWaitsForTheOneItTells` |
| The client ends with the app | `TestTheNodeEndsWithTheAppThatStartedIt`, `TestAnAppThatIsAlreadyGoneEndsTheNodeAtOnce` |
| The person accepts the pairing they were shown | `TestPairingTakesTheOfferShownOnceAndGivesTheCodeOnStdin` |
| The app reads only the answers it knows, and shows the client's own words as they are | `TestEveryReplyHoldsOnlyTheFieldsOfItsList`, `TestAnythingElseIsRefused`, `TestAnAnswerThePanelDoesNotKnowIsRefused`, `TestTheClientsOwnWordsAreShownAsTheyAre`, `TestTheAppsOwnErrorsAreCodeWords` |
| The pairing code is never an argument of the app's client, and a pairing with no readable phrase still runs | `TestPairingAnswersAPersonInWordsAndAProgramInJSON`, `TestAPairingWithNoReadablePhraseStillStartsTheClient` |
| The phrase is shown even when the save or the start after pairing fails, and the problem is too | `TestAPairedComputersPhraseIsShownWhateverFailsAfterIt` |
| A computer whose node the app runs has no failed check for the service it doesn't need | `TestDoctorWithNoInstallSaysTheAppRunsTheNode`, `TestWindowsUserDoctorWithNoInstallSaysTheAppRunsTheNode`, `TestWindowsUserDoctorFailsForHalfAnInstall` |
| A sign-in state the computer did not see is unknown | `TestASignInStateIsUnknownUnlessItWasSeen`, `TestAStatusThatCannotBeReadIsAnError`, `TestTheComputerSaysWhichAccountsAreSignedIn` |
| The Windows node reads the settings it lists, and refuses the others | `TestWindowsUserSettingsAreReadWhenTheNodeStarts`, `TestWindowsUserSettingsRefuseWhatTheWindowsNodeDoesNotReadAndWhatIsNotValid` |
| The page offers the link only in the app, after the password, and waits for a click on it | `web/src/settings/connectComputer.test.tsx`, "in the app the password comes first…", "an ordinary browser gets…", "only the app's own mark…" |
| The link that Settings makes is one the app reads | `web/src/settings/connectComputer.test.tsx`, "the link holds…", `TestPairLinks` |
| A code says its own account to whoever holds it, and is not used up | `TestACodeSaysItsOwnAccountWhoeverAsksAndIsNotUsed` |
| Every bad code gets one answer, and a browser can't ask | `TestEveryBadCodeGetsTheSameAnswer`, `TestAskingForAnAccountIsLimitedApartFromPairing` |
| The app hears only the closed answer about a code, which is never an argument | `TestTheComputerTakesOnlyTheClosedAnswerAboutACode`, `TestTheAccountOfACodeIsAskedWithTheCodeOnStdinOnly` |
| An account with no password is told that it can't pair | `web/src/settings/connectComputer.test.tsx`, "an account with no password…" |
| A link alone changes nothing | `web/src/desktopPanel/PanelApp.test.tsx`, "an offered link does nothing until it is answered…" |
| A link that replaces the one being read can't be accepted by the press that was coming | `web/src/desktopPanel/PanelApp.test.tsx`, "an offer that changes to…" |
| Nothing is paired, started or switched while the app can't tell whether a service runs here | `web/src/desktopPanel/PanelApp.test.tsx`, "until the app knows whether a service runs here…" |
| Every check of the client has a name, and a fix where it gives one, in both languages | `TestTheDesktopPanelNamesEveryCheck` |
| The panel keeps the strict policy, and has nothing inline | `TestThePanelHasTheStrictPolicyAndNothingInline`, `web/src/desktopPanel/build.test.ts` |
| The panel is built with its own words on every system, and a build without them fails | `web/src/desktopPanel/build.test.ts`, and the build itself (`web/vite.panel.config.ts`) |
| The panel makes no request, and the server doesn't ship it | `web/src/desktopPanel/build.test.ts` |
| The app builds without the panel | `TestTheAppShowsThePlaceholderUntilThePanelIsBuilt` |
| A package never carries the placeholder page | `TestADesktopPackageNeverCarriesThePlaceholderPage`, `TestThePanelIsBuiltOnceForEveryDesktopPackage` |
| An installed app's panel shows this computer | `desktop/packaging/check/`, on each system in CI, by the line the app logs when the panel first asks for the tray, which it does only after it has shown the state (`TestThePanelsFirstQuestionAfterItShowedTheComputerIsSaidOnce`, `TestTheInstallChecksWaitForThePanelsOwnWords`); on Linux also by a picture of the screen |
| A service is moved only with consent, and a protected install is read-only | `web/src/desktopPanel/PanelApp.test.tsx` |
| The panel shows the service as it is now: after a move that failed, once it is gone, and when the window is shown again | `web/src/desktopPanel/PanelApp.test.tsx`, "a move that stops half-way…", "once a service is gone…", "a window shown again…" |
| Every code word of the app has a message in both languages | `TestTheAppsOwnErrorsAreCodeWords`, `web/src/desktopPanel/wording.test.ts` |
| The app takes one answer of its own sign-in, and a wrong one doesn't end the wait | `TestAnythingButTheOneAnswerIsRefusedAndTheWaitGoesOn`, `TestOnlyOneAnswerIsTaken`, `TestARefusalInTheBrowserEndsTheSignIn` |
| A sign-in waits on this computer only, and ends with its time, server, window and app | `TestASignInWaitsOnlyOnThisComputerAndOnAnOrdinaryPort`, `TestASignInEnds`, `TestASignInEndsAfterItsTime`, `TestTheAppEndsASignInWithItsServerItsWindowAndItself`, `TestABrowserThatDoesNotOpenLeavesNothingWaiting` |
| The code and the verifier reach the window through its pipe only | `TestTheAppsWindowIsSentToTheExchangePageThroughItsPipeOnly`, `TestASignInInTheBrowserEndsInTheWindow`, `TestTheAppSendsAPathToTheWindowOfThatServerOnly` |
| The window opens paths of its own server only | `TestTheWindowOpensPathsOfItsOwnServerOnly` |
| Only a server that has the hand-off gets the button | `TestOnlyAServerThatOffersItGetsTheControl`, `TestTheControlWaitsForAServerThatIsAwayAndIsOfferedOnce`, `TestLoginMethodsOfferTheDesktopSignInOnlyWhereItsRoutesAre` |
| A sign-in code is single use and bound | replayed, expired and with another verifier: each refused |
| The app is told no content | `TestAReportHoldsKindsNamesAndTimesOnly`, `TestOtherOutputIsNotAReport` |
| The app shows what runs now, and nothing once the client ended | `TestTheAppIsToldOnlyWhatChanged`, `TestANewSessionReplacesWhatTheOneBeforeItReported`, `TestWhatTheClientRunsIsShownWhileItRuns` |
| Every node reports what it runs, to its own person only | `TestANodeRunAsAServiceReportsWhatItRunsToItsPersonOnly`, `TestAnotherPersonNeverSeesWhatMyComputerRuns` |
| An older, offline or silent computer never reads as idle | `TestAnOlderNodeIsNotReportedAndNeverIdle`, `TestAComputerThatIsNotConnectedIsNoError`, `TestAComputerThatHangsIsNotWaitedFor`, `computerActivity.test.tsx` |
| The server takes only the closed shape from a node | `TestAReplyOutsideTheClosedShapeIsNeverShown` |
| Pause refuses new work and ends none | `TestAPausedComputerStartsNoTurnAndFinishesTheOneItRuns`, `TestAPausedComputerStartsNoJobAndFinishesTheOneItRuns`, `TestAPausedComputerStartsNoSignIn`, `TestAPausedComputerOpensNoTerminalAndKeepsTheOneThatIsOpen`, `TestAPausedComputerStartsNoBrowserAndKeepsTheOneThatIsOpen`, `TestAPausedComputerStartsNoFileWorkAndFinishesWhatBegan`, `TestAnUploadThatBeganBeforeThePauseOutlivesALostLink`, `TestAPausedComputerOpensNoHomeConnectionAndKeepsTheOneThatIsOpen` |
| The node that is served reads the pause for each kind of work | `TestTheServedNodeRefusesEveryKindOfNewWorkWhileItsSettingsSayPaused`, `TestTheNodeTheCommandBuildsFollowsThePause`, `TestWindowsNodeRefusesEveryKindOfNewWorkWhileItsSettingsSayPaused` |
| An installed package opens `taskto://`, keeps the window in its sandbox, and removing it keeps the pairing, settings and web session | `desktop/packaging/check/`, on each system in CI; `TestDesktopPackagesNeverRemoveWhatThePersonHas` |
| On Ubuntu the node and what it starts get no user namespace from the app's profile | `desktop/packaging/check/linux.sh`, `TestTheNodeOfTheDebGetsNoUserNamespaces` |
| A pull request's build is never offered as the preview | `TestAPullRequestsDesktopBuildIsNeverOfferedAsThePreview` |
| An app's manifest is taken only with a pinned key's signature, for the right product, unexpired | `TestOnlyAPinnedKeysSignatureOfTheseBytesIsTaken`, `TestANodesManifestIsNeverTheAppsNorTheReverse`, `TestAManifestTheAppMustNotTakeIsRefused` |
| A package with another hash or size is never kept or installed | `TestAPackageThatIsNotTheSignedOneIsNeverKept`, `TestADownloadThatDoesNotMatchIsNeverInstalled` |
| The app never goes back to an older version, and a development build never updates | `TestTheAppNeverGoesBackAndAPreviewTakesTheFirstRelease`, `TestADevelopmentBuildNeverAsks` |
| A release without the app's packages is quiet | `TestAReleaseWithoutPackagesOfTheAppIsToldApart`, `TestACheckEndsInTheStateItsAnswerMeans` |
| An update waits for work, and unreadable work is work | `TestAnUpdateWaitsForWorkAndForTheWindow`, `TestUnreadableWorkCountsAsBusy`, `TestABusyOrSilentClientIsNotHeld`, `TestTheAppsHoldIsRefusedWhileAnythingRuns`, `TestTheAppsHoldWaitsForATransferBetweenItsChunks`, `TestTheNodesFileRoutesHoldAnUpdateBack` |
| What changes while the node is held stops the update, and the window stays shut | `TestWhatChangedWhileTheNodeWasHeldStopsTheUpdate`, `TestTheWindowStaysShutDuringAnUpdate` |
| A version that keeps failing is not downloaded for ever, and a full disk refuses none | `TestAVersionThatKeepsFailingIsTakenLessOftenAndThenRefused`, `TestAFullDiskIsNotTheReleasesFault`, `TestAnInstallationThatFailedForNowIsTriedAgainLater`, `TestADiskThatIsFullIsNotTheNewVersionsFault`, `TestAProgramThatFailedIsToldFromABadPackage` |
| Quitting lets a preparation clean up, but not for long | `TestQuittingWaitsForThePreparationButNotForLong` |
| Settings that can't be read turn updates off, and are saved whole | `TestSettingsThatCantBeReadTurnUpdatesOff`, `TestSettingsAreSavedWhole` |
| macOS installs the app of the checked image | `TestTheAppInstalledIsTheOneInTheCheckedImage`, `TestAnImageIsDetachedWhenThePreparationIsCutOff` |
| With a full disk, or no FUSE, the earlier version still comes back | `TestTheEarlierVersionStartsWhenTheJournalCantBeSaved`, `TestAnUpdateThatCantBeUndoneStillStartsTheApp`, `TestANewVersionThatHangsEndsWithAllItStarted` |
| A held node starts nothing new | `TestAHeldNodeRefusesNewWorkUntilTheAppResumesIt`, `TestTheServedNodeAnswersTheAppsHold` |
| A hold is told neither as a pause nor as a refusal, and a node that refuses work can be held | `TestANodeThatRefusesWorkForItsAccountIsStillHeldAndSaysBothApart`, `TestAHeldNodeRefusesNewWorkUntilTheAppResumesIt`, `TestTheAppHearsAHoldAndARefusalApart` |
| An update by itself never restarts a node that refuses work, and a person's restart blames no version for it | `TestAnUpdateByItselfNeverRestartsANodeThatMayNotStartAgain`, `TestAPersonsRestartUpdatesANodeThatRefusesWork`, `TestANewVersionIsHealthyOnceItsPanelAndClientAnswer` |
| Restart to update, Quit and Stop client open one question between them | `TestRestartQuitAndStopHaveOneQuestionBetweenThem` |
| A ready update is installed on Quit, and at the next start | `TestAReadyUpdateIsInstalledWhenThePersonQuits`, `TestAReadyUpdateIsInstalledAtTheNextStart`, `TestQuitInstallsBeforeTheAppEnds`; real packages in `updatecheck` |
| Work, the switch and the end of the session hold both back | `TestWhatHoldsAReadyUpdateBackOnQuitAndAtTheNextStart`, `TestTheComputerIsAtRestOnlyWhenTheNodeSaysSo`, `TestTheRunningClientsHoldDecidesOnQuit`, `TestABackgroundJobIsWorkAlsoWithNoNodeAndNoService`, `TestTheRunningWorkIsPrintedOnlyWhenItWasRead` |
| A start checks a kept update like a new one | `TestAStartInstallsOnlyWhatPassesEveryCheckAgain`, `TestAKeptReleaseIsCheckedAgainLikeANewOne` |
| After Quit the app stays ended, and Quit never hangs | `TestAfterAQuitTheAppStaysEndedAndItsNextStartProvesTheNewVersion`, `TestAnAppImageInstalledOnQuitStartsOnlyWhenThePersonOpensIt`, `TestAHandOverForgetsAnEarlierWishToOpenTheApp`, `TestQuitNeverWaitsForAnInstallationThatHangs` |
| What fails on quit or at a start leaves an app that opens, and nothing loops | `TestAnInstallationThatFailsOnQuitOpensNothingAndTheNextStartSaysWhy`, `TestAVersionInstalledOnQuitThatDoesNotStartGoesBackAndOpensTheEarlierOne`, `TestAnInstallationThatCantBeginLeavesTheAppUsable`, `TestANewVersionThatNobodyWatchesIsTriedTwiceAtMost`, `TestAHelperThatCantStartNeverKeepsTheAppFromOpening` |
| A start during an installation opens the app after it | `TestAStartDuringTheInstallationOnQuitOpensTheAppAfterIt`, `TestAStartThatWaitedForTheHelperTakesOverFromIt` |
| An installation the system cuts off is not the version's fault | `TestAnInstallationOnQuitThatTheSystemCutsOffIsTriedAgainLater` |
| On Windows a file that is briefly in use is replaced once it is free, within a limit, and the old one stays until then | `TestAFileThatIsReadIsReplacedOnceTheReaderLetsGo`, `TestARenameThatCantPassIsTriedOnce`, `TestAFileThatCantTakeItsPlaceLeavesTheOldOne`; `internal/winsec`: `TestAHeldFileIsTriedAgainUntilItIsFree`, `TestAnyOtherFailureEndsTheWaitAtOnce`, `TestAFileThatStaysHeldEndsTheWaitWithItsOwnError` |
| A failed or interrupted update returns to the earlier version | `TestAFailedUpdateReturnsToTheEarlierVersion`, `TestAnInterruptedReplacementIsUndone`, `TestWhatTheNextStartDoesWithAnUnfinishedUpdate`, `TestAnAppImageIsReplacedAndABrokenOneIsTakenBack` |
| A real package updates itself and comes back from a broken version, keeping the pairing and settings | `desktop/packaging/check/update.sh` and `windows.ps1` with `.github/scripts/updatecheck`, on each system in CI |
| A `.deb` is never touched | `TestADebIsOnlyExplained` |
| A shipped app has one source and the pinned keys only | `TestAPackageNeverTakesUpdatesFromTheTestSource` |
| Only checked packages are signed, in the signing environment, with the manifest last | `TestTheDesktopAppIsSignedOnlyAfterItWasBuiltAndCheckedApart`, `TestOnlyTheCheckedDesktopPackagesAreSigned`, `TestTheReleaseSignsExactlyTheSevenPackages` |
| A computer with no WebView2 is told so | `TestAMissingWebView2IsExplained` |
| Settings that can't be read are paused | `TestSettingsThatCannotBeReadPauseTheComputer` |
| A turn refused by a pause leaves nothing open on the server | `TestAPausedComputerFailsTheTurnPlainlyAndLeavesNoneOpen` |
| Each kind of work is refused once the account is not an ordinary one, and what runs goes on | the same tests, each run for the pause and for the account; `TestAComputerWithAnUnsafeAccountStartsNoFileWork`, `TestATurnThatWaitedForItsPlaceIsCheckedAgainBeforeItStarts`, `TestWindowsNodeBrowserDoesNotStartAndTheNodeServesOnWhenThePrivilegeCheckFailsAfterSetup` |
| The identity check starts no program, and `sudo` is asked at the slow interval only | `TestTheIdentityCheckStartsNoProgram`, `TestTheServedUserNodeAsksItsIdentityBeforeWorkAndSudoAtTheSlowInterval`, `TestTheSlowCheckStopsNewWorkUntilItPassesAgain`, `TestTheSlowCheckOutlastsACachedSudoPassword`, `TestOnlyTheOrdinaryAccountTheNodeStartedAsIsAccepted` |
| Rules that grew to everything end running work, and a cached password alone doesn't | `TestWhatSudoAnswersDecidesWhetherRunningWorkEnds`, `TestACachedPasswordIsToldApartFromRulesForEverything`, `TestARememberedDoasPasswordIsToldApartFromItsRules` |
| A command that starts with `sudo` or `doas` always asks, by the worker's policy | `TestAnEscalatedCommandIsNeverReadOnly` |
| The tray and the panel say that new work is refused, and why | `TestTheTrayShowsOneOfFiveStates`, `TestTheTrayNeverCallsARefusalAPause`, `TestAClientThatRefusesWorkReachesTheTray`, `TestEachFailedCheckHasAReasonTheAppKnows`, `TestTheOverviewSaysWhyNewWorkIsRefusedWhileTheClientRuns`; `web/src/desktopPanel/PanelApp.test.tsx`, "a refusal for…" |
| An app or a server of another version still reads what the node says | `TestARefusalIsALineOfItsOwnThatAnOlderAppOnlyLogs`, `TestAReasonOfANewerNodeIsStillARefusal`, `TestTheAppIsToldWhyNewWorkIsRefusedOnALineOfItsOwn`, `TestANodeRunAsAServiceReportsWhatItRunsToItsPersonOnly` |
| A failed account check is not reported as a pause | `TestTheServerShowsARefusalAndNeverAsAPause`, `TestAFailedAccountCheckIsNotReportedAsAPause`, `TestANodeRunAsAServiceReportsWhatItRunsToItsPersonOnly`, `TestWindowsNodeRefusesEveryKindOfNewWorkWhileItsSettingsSayPaused` |
| Moving keeps the pairing, and a cut-off move is finished by running it again | `TestRemovingTheServiceKeepsThePairingByteForByte`, `TestARemovalCutOffAfterAnyStepIsFinishedByRunningItAgain`, `TestWindowsUserServiceRemovalKeepsThePairingByteForByte`, `TestWindowsUserServiceRemovalCutOffAfterAnyStepIsFinishedByRunningItAgain` |
| A protected install, another program's service and running work are left alone | `TestARefusedRemovalChangesNothing`, `TestWindowsUserServiceRemovalThatIsRefusedChangesNothing`, `TestTheMoveNeverCutsOffTheAppsOwnWork` |
| Running work is read where the node keeps it | `TestTheRemovalSeesTheLiveWorkInTheDirectoriesTheNodeUses`, `TestWindowsTerminalTurnAndJobAreSeenByTheServiceRemoval`, `TestWindowsLineTurnRecordsOneEnd` |
| A service that doesn't run is never said to run, and a client that didn't start is explained | `TestTheServiceStatusSaysWhetherTheServiceRunsAndNeverGuessesThatItDoes`, `TestWindowsUserServiceStatusSaysWhetherTheKeeperRuns`, `TestAServiceThatDoesNotRunIsToldApartAndTheMoveFinishesIt`, `TestTheOverviewKeepsWhyTheClientDidNotStart` |
| The old node has ended before its files go | `TestTheRemovalWaitsForTheOldNodeToLeaveItsLock` |
| The app starts no second client, and moves nothing unasked | `TestTheAppStartsNoClientBesideAService`, `TestPairingBesideAServiceShowsThePhraseAndStartsNoClient`, `TestAMoveThatIsRefusedStartsNoClient` |
| Local services are exact | the next port, a rebinding name and the node's own ports are refused |
| MCP secrets stay in the node | they are searched for in the CLI's environment, arguments and files |
| A private server is one host | another private host and a bad certificate are refused |

## Decided by the owner

On 2026-12-24:

1. **Local connections** cover what the node does today, local MCP servers, localhost and databases,
   and a direct link to a server on the same machine or network.
2. **Signing:** both Apple (Developer ID, notarized) and Windows, before the public release. This
   replaces "unsigned for now" in the user-mode note for the app.
3. **Macs:** Apple silicon only.
4. **The app is the base and the local client folds into it:** the client runs in the background while
   the app runs.
5. **The first release holds everything in one app:** chat, boards and files as well as the local
   controls.

6. **Administrator rights** must be handled on every system: [refused](#administrator-rights). The
   one exception came later: exact `sudo` rules the person accepts at the computer, in [restricted mode](#restricted-mode).

## Open questions for the owner

Each has a default the slices take unless the owner says otherwise.

1. **Are the three new local connections in the first release?** Default: no, right after it.
2. **One server or several in the app?** Default: one. A node is paired with one server.
3. **Start the app at sign-in?** Default: ask once when pairing, on. Without it the computer is offline
   until the person opens the app.
