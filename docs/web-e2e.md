# Web app end to end tests

The web app has unit tests (Vitest, in `web/src/`), and on top of them a handful of
**end to end tests**: a real Chromium, driven by [Playwright](https://playwright.dev), against the
real server binary with the web app built into it. They are the only tests that cross every layer
at once: the built bundle, the service worker, the HTTP API, SQLite and the knowledge base's git
repository.

The `web-e2e` job in [CI](../.github/workflows/ci.yml) runs on every push to `main`.
For a pull request or a merge group it runs when the combined changes touch the web app,
the browser scenarios or the Linux server they drive, including embedded files and
migrations. Web unit tests, Go tests, agent files, docs, deployment scripts and Go files
specific to macOS or Windows can change on their own without starting Chromium. Workflow
changes, unknown paths and missing or failed change detection run the suite in full.
See [the path rules](../.github/scripts/ci-scope.sh).

They need **no model and no network** beyond downloading the browser, and one scenario (`agent-approvals.e2e.mjs`) starts the
agent runtime with its scripted model, which `make build` has built, and so runs with `-unsafe-privileged-agents` when
`TASKTO_UNSAFE_PRIVILEGED_AGENTS=true` is set, as the hosted CI runner (whose user has passwordless sudo) and a development
machine with it need.

## What they cover

Each file in `web/e2e/app/` is one area. Every scenario starts a **server of its own** on a fresh
data directory (`127.0.0.1`, a free port, plain-http cookies) and a fresh browser, so scenarios
share nothing and can run in any order and in parallel.

| File | Scenario |
|---|---|
| `auth.e2e.mjs` | First-run setup with the setup token from the server's log (a wrong token is refused), the owner's session across a reload, logging out, a wrong password refused, logging back in; and setup closed once the owner exists; and the same setup on a 390 px and a 320 px touch phone, where `setUp` ends on the app bar because the sections are in the closed drawer |
| `home.e2e.mjs` | At 320 px, add a built-in Home shortcut without any apps, see the choice after a reload, and remove it while a placed app widget stays. On a desk, preserve a first-message draft after errors and a reload, retry with the same request ID, open the new conversation, and find it from Recent conversations on Home. |
| `knowledge.e2e.mjs` | Create a document, edit it, see both changes (and the creation) in its history, open a change as a highlighted diff and compare the first version with the current one, restore the first version; and a Word file built in the test with `jszip`, uploaded through the API and shown in its sandboxed preview frame (current and an older version), with no console errors besides Chromium's note about the blocked script that Playwright's own tracing injects; and, on a 390 px touch screen, a document’s history keeps each version’s View, Changes, Compare with current and Restore buttons inside its row and the screen, each 44 px high; and, on a 320 px touch phone, the editor’s save-conflict notice keeps both of its buttons inside the screen; and Files & Docs header's New menu opens its document, whiteboard and upload forms by keyboard, with the title unclipped from 1000 px down to 320 px, and its title, New menu and More menu on one row at 390 px |
| `whiteboard.e2e.mjs` | A person draws, attaches an arrow, writes several lines, undoes and pastes, and it is all there after a reload; two people change one whiteboard at once, one of them offline for a while, nothing is lost and the pointer of one is drawn over the other's board; a reader sees a whiteboard of the first format with everything on it and can't change it; no whiteboard feature contacts another host, with Chinese typed in every font and a PNG and an SVG exported; the list of shapes reads, moves, edits, orders, deletes, undoes and adds by keyboard alone; an image is refused with a message however it comes, and by the API; on a 390 px touch phone every button of the canvas and of the list is at least 44 px and on the screen; a whiteboard made from Files & Docs opens as an empty board; and a board's drawing area is at least 90% of its page's width and at least 200 px high at 1440 and 390 px (a second rule that shrank it was invisible to the jsdom tests); a change made offline is saved after the board is closed inside the app and the connection returns, with a message; a stroke of 45,000 points is saved whole, and a pattern that would freeze the page is drawn plain; and a file that is not a whiteboard says so when opened |
| `boards.e2e.mjs` | On the private space's personal board: add a card, move it from *To do* to *Doing* to *Done*, comment on it, and see it in place after a reload |
| `board-scroll-cue.e2e.mjs` | At 1024 px a board wider than its pane (five columns, a 728 px pane) fades its scrolling edge, the same fade the tables use: at the start toward the end, at both edges in the middle and at the end toward the start, in light and dark and left to right and right to left (`lang` and `dir` set as the app sets them); a board that fits at 1920 px has no fade, and resizing the window adds and drops it |
| `apps.e2e.mjs` | Install the Expense tracker template as a draft, publish it, add a record to the live app, and check the server stored it as the owner's; open the app in its own window (which has no way to reach the page that opened it, and is reused by a second click, while one that went to another origin is left alone and the app opens in a new window) and at its address, signed in, and not found by someone else; and install every bundled template that needs no board through the API: one whose draft declares an integration slot is refused publishing (`app_integration_unapproved`), every other one publishes (the rule the screens seed relies on); and an app whose icon is four joined pictographs, wider than its avatar, which the avatar clips to its own box; and, as the one-person admin, an app whose draft reads the viewer's storage use, which is not offered a plain publish, is approved and published in one step from its row's Publish dialog, and then shows a number; and a form published from the app's panel (its Publish button, then Set up a public form…) as a public link, filled in by a visitor with no session and no cookie, who sees the thank-you, with the record stored under the link's own attribution and the publisher's one notice in the inbox; and, on a 390 px touch screen, an app’s photo buttons and its signature’s Draw and Type choices are 44 px high; and, on a 320 px phone, an app whose date input has a 160-character label, whose Records and history panel keeps its field list and a date filter's Remove button inside the panel; and, in a short window, a refused submit of the expense form shows its error in view with focus on it and the field it names marked invalid, and the saved record says "Saved." |
| `apps-polish.e2e.mjs` | On a 390 px and a 320 px touch screen, the app builder's bar, its chat header (Voice message, Share, Rename and Archive wrap instead of leaving the screen) and its composer keep every control inside the screen and 44 px high and wide (the conversation is answered by the test, since no agent runs), and at 320 px in Portuguese with a larger text size the chat header's buttons wrap inside the screen; a published app's header keeps its Edit with AI link and puts the records, "Open in a new window" and "Open in a new tab" in a More actions menu at 1440, 820 and 390 px, one row each, and at 1440 px beside a very long app name, and the app and template pages log no `MarkdownDirective` warning; and the new reminder form keeps Back and Add on one row on a phone; and a draft that was never published, opened from the Apps list by its name, shows the Publish panel, and publishing from it makes release 1 live |
| `offline.e2e.mjs` | Download that app for offline use, load the page with no connection (the service worker serves the app, which opens the offline view), add a record there, see it kept on the device, then go back online and check that it reached the server; the same app's own address, loaded with no connection, opens that app and not the list, and its "Open in taskto.ai" link then leaves it for the list |
| `markdown-input.e2e.mjs` | The `MarkdownInput` editor in a published app, with what jsdom can't show: formatting from the toolbar and the shortcuts is one native undo step (and redo), undo still works after a round trip through Preview, bold and italic leave marks the preview draws as bold and italic (paragraphs marked one by one, `*` inside a word), a record stored with Windows line breaks is formatted, changed between list kinds, undone and redone, typed in the middle of (the caret stays) and at a trailing line break, edited around four-byte characters, undone after a paste and a toolbar edit, and pasted over with the same visible text and then dictated into, and saved with its Windows line breaks, a paste over such a record counts what came in and saves at the field's limit, italic over lines that use both markers takes them off instead of nesting them, a dictation (a fake microphone, the transcription held by the test) that finishes while Preview is open ends up in the text, a field's microphone sits on the field's label row (a text field's) or tabs row (the editor's) and inside the screen at 1280 and 390 px, never alone under it, a label of 100 unbroken letters at 320 px, 20 px text and right to left wraps without running under it, and with no connection its reason takes a row below the field while the microphone stays on the label's row, and a failed dictation's error and that reason don't overlap at 390 px, and a failed check stays on screen in Preview; the server refuses an editor bound to a literal, another field's path or a record the screen doesn't show |
| `app-rings.e2e.mjs` | A sample app with a control of each kind the renderer draws, launched and as a Home widget, at 1440 and 390px: Tab through every control and check that its focus ring (and the primary button's lift) is whole, never cut by a box around it that clips or scrolls |
| `shell-breakpoint.e2e.mjs` | A dialog with typed text, open on a wide desk (one pane, and a two-pane desk), is the same open modal dialog with the same text after the window crosses the 900 px breakpoint down to 700, up, and across the tablet and phone widths and back, and the page it is in is the node that was there |
| `desk.e2e.mjs` | On a wide screen, build a desk of two panes and three tabs from the sidebar, the new-tab and split buttons, and see the same panes and tabs after a reload and in a second browser of the same person; Back moves the focused tab to its previous page; another member's desk is one pane with Home; below the wide breakpoint no tabs are drawn, with one tab there is no Tabs button at 390 and 820 px and the account menu's Desks entry opens the desk switcher (switch, create in a dialog, 60-character names), and the button appears with the second tab; on a 901 px touch screen with six panes every tab and button, the shown tab's menu button included, is 44 px, inside its pane and not covered, a tap on a menu button opens the menu, and the chevron of a tab that isn't shown stays tucked away; closing a tab from the keyboard leaves the focus on a tab, or on the pane when the strip goes; with one tab the page starts at the top of the window at 1440x900 and 390x844, with no desk row or strip; dragging a tab onto the end edge of its pane splits the pane there with the tab in the new half, and the split is the same after a reload; a Back that a page refuses, from a tab that is in another pane, leaves the address, the focus and the history entry as they were; a save queued behind a conflict, a save sent at pagehide while an older one is on its way (and the older one's refusal arriving while its reply is still out), an older reply that arrives late, and a conflict from the workspace that was left never overwrite or ask anything wrongly; Shift+click on a sidebar link opens the page in a new pane that takes the focus, a document's Open beside button opens it in another pane, and below the wide breakpoint that button is not drawn |
| `offline-line.e2e.mjs` | With the browser offline (Playwright's offline mode), the conversations, boards, Files & Docs and settings pages each show one “You’re offline” line directly above the page and under the app bar on a 390 px phone, with the sidebar where it was, and drop it when the connection returns; a card that can't be added offline keeps its title, shows the network error, and the error goes with the line when back online; a desk layout that can't be saved offline raises no toast and is sent when the connection returns |
| `loading-shift.e2e.mjs` | With the desk's layout held back, the desk switcher's row is already in the sidebar, named "Your main desktop", and Home does not move when the layout arrives, the page's title and a skeleton that fills the page are drawn meanwhile, and a desk that was saved with two tabs, reloaded with its layout held back, gets no placeholder in the sidebar and Home stays where the loaded desk puts it (the test waits for the save first: a reload inside the save's 800 ms delay is only a keepalive request that races the reloaded page's read); and Home, Conversations, Boards, Files & Docs and Apps, with every API answer 700 ms late, each shift their layout by less than 0.1 (Chromium's layout-shift entries) and leave the sidebar's Home link where it was first drawn |
| `conversation-steady.e2e.mjs` | A conversation page that holds still, with the events stream replaced by a fake that the test feeds (the conversation is answered by the test, since no agent runs): the message box has the same height and place idle and while the agent works at 320, 390 and 1440 px, with no control outside it; Send is one menu with Send now and Send when done, each explained, beside Stop and Dictate; the day line is drawn while the reply streams and, at 390 and 1440 px, nothing above the reply moves when it ends; a reader who scrolled up is not pulled down, sees a New text below button (44 px high on touch, announced once) when text arrives or the reply ends below them, which jumps to the end by keyboard, resumes following and goes away, and is never drawn at rest or while following |
| `conversation-attach.e2e.mjs` | Attaching files to a conversation adds the chip row and, once per person in a browser, one line (`Saved in My files under Chat uploads.`), never a paragraph or a disclosure, at 390 and 1440 px: one file, then one again, then five grow the box by no more than their chip row (and the line only the first time, not again after a reload), the info button on the chip row (44 px on touch) opens a dialog with every rule (where files go, quota, deletion, sharing, owner, the limit of ten, what the agent reads) that stays inside the screen and gives focus back on Escape, and, with files attached, the message box keeps its height and place while the agent works at 320, 390 and 1440 px |
| `settings.e2e.mjs` | A refused save of an integration is seen in its dialog and keeps what was typed, at 1440 and 390 px; and, on a touch screen, the inbox page and the settings tabs that held small controls (General, Integration approvals and events, CLI accounts, About) have every link, button and field 44 px high at 390 px, the two filters’ choices neither overlap nor fall under 44 px at 320 px, and the section picker is set off from the page that scrolls under it by a line, room and its own background, shows the page's name in full and puts the title within 220 px of the top at 390 px; and at 820, 901, 937, 1024 and 1200 px a Settings and a Workspace admin page is folded into the picker or at least 640 px wide, with the audit log's date on one line; and the row of pages under a grouped destination (AI and voice, Security, Server health) stays inside a 320 px screen and is walked with the arrow keys, Home and End; and the operator's Server admin save an SMTP server with its sender and a storage quota (the values stay after a reload, a refused port shows at its field, focus returns to Edit, nothing wider than the screen at 1440, 320 and 320 px right to left), have every edit control 44 px on a 390 px touch screen, and list every setting of the configuration reference at 1440, 390 and 320 px (and 320 px right to left) with the words that stand for no fixed value and nothing wider than the screen, and on a 320 px touch screen every row's Details disclosure is 44 px wide and high on each of the five pages; and the local dictation model's choice lists each model with its size and state, shows what saving would do for the one picked, keeps everything inside the screen (44 px on a touch screen) and sends no request until Save, at 1440 px, 390 px and 320 px right to left |
| `space-deletion.e2e.mjs` | In Settings → Shared spaces, an admin's Delete on a space asks for its name typed exactly and the password (the button waits for both), then the space shows its pending deletion with no Delete or Unarchive; Cancel deletion refuses a wrong password and, with the right one, restores the space unarchived |
| `legal-holds.e2e.mjs` | In Settings → Audit log → Legal holds, an admin places a hold on a shared space with a label and the password, sees it in the list, and the space's settings say it is under hold; releasing it shows that nothing would be removed, takes the password and moves it to the released list, and the note goes; a hold on a range of the audit log waits for an end after its start |
| `workspace-deletion.e2e.mjs` | In Server admin → Workspaces, the operator has no Delete for the setup workspace, is refused a wrong password, and requests the deletion of another workspace with its typed name and the password; the row says it is suspended and who asked, the workspace's routes answer `workspace_suspended`, its page and the switcher show it as suspended, and cancelling with the password again makes it active, with Delete back and its page open |
| `space-retention.e2e.mjs` | In Settings → Shared spaces → Manage, an admin gives a space a shorter window for its deleted records: days that aren't shorter than the server's can't be previewed, the preview comes first, a wrong password is refused and saves nothing, and with the right one the window is kept (checked in the API) and shown with who set it; choosing to follow the server again clears it |
| `audit-retention.e2e.mjs` | In Settings → Audit log → Retention, an admin gives the workspace a shorter window for its audit events: days under 30 or not shorter than the server's can't be previewed, the preview comes first, a wrong password is refused and saves nothing, and with the right one the window is kept (checked in the API) and shown with who set it; choosing to follow the server again clears it |
| `starter-packs.e2e.mjs` | In Settings → Starter packs, an admin previews `team-basics` in English and Brazilian Portuguese with the full skill text and glossary terms, chooses items by keyboard (a board brings its space) and applies them, checking in the API that the space has only the admin as a member, its app has no records and the skill starts turned off; applying again shows everything as applied, keeps Apply unavailable, makes nothing new, and the dialog fits 390 px; a member has no entry and is refused by the routes |
| `touch-targets.e2e.mjs` | On an 820 px touch tablet every disclosure summary of the skills, access tokens and audit log pages is at least 44 px high and still opens and closes; and the heading Files & Docs focuses after a search draws no outline at 820 and 1440 px while the next control reached by Tab still shows its ring |
| `skills.e2e.mjs` | Settings → Skills at 1280 and 390px (the phone with a touch screen): add one's own skill through the dialog and its preview, switch it off, edit its title and remove it, checking each step in the API, that the workspace's skills stay empty, and that the row and the dialog fit the width and every control is 44px high on touch |
| `effort.e2e.mjs` | The chat box's effort chip, next to the model chip, with a model whose name is a long unbroken string (the models and the conversation are answered by the test, since no agent runs), on a 320 px touch phone in light, on a 320 px phone right to left in dark and on a 390 px phone in dark, all with 20 px text: the chip and its four-choice menu stay inside the screen, both are 44 px high, Escape closes the menu and gives focus back to the chip, and picking High sends one `PATCH` with `effort: "high"` and shows it on the chip |
| `publish.e2e.mjs` | With the server's public address set: an admin turns public links on in Settings, a document is published from its menu, and its link is opened in a second browser with no session at 1280 and 390px (no shell, no cookie, the page's headers, a link to another document as plain text, nothing wider than the screen); an edit stays private until Update, and a withdrawn link shows the unavailable page |
| `agent-approvals.e2e.mjs` | With the scripted model: an admin ticks "Ask the person every time for Write tools" on the Agent policy page and it is kept after a reload; the owner's chat call of `write_doc` shows the question card and writes nothing until the owner answers; Allow writes the document once (one commit), Deny writes nothing; with the conversation set to allow everything the question is still asked; a member and another admin get `404` for the conversation, its question list and its answer, and the owner's answer is the one that counts; a routine's call is refused, recorded on its run with its reason and shown in the run history, and writes nothing; and the activity page counts the questions, allows, denial and the one refusal |
| `computer-terminal.e2e.mjs` | With a real node (`web/e2e/computer.mjs`) paired through the page: a wrong password doesn't turn terminals on and the right one does; the desk says that they are off at the computer until `taskto node terminal on` is run there and **Check again** is pressed; a terminal opens in a shared folder, runs a command and leaves the folder with `cd ..`; the keyboard leaves it; a reload goes back to it with its output; a second login can't attach to it; `exit` says why it ended; and in Brazilian Portuguese a terminal ends when it is turned off at the computer. No output is in the browser's storage. The node runs in a namespace where a temporary directory is the account's home, so it never touches the real one; where that isn't possible the scenario is skipped, except on GitHub's runner, whose own home it uses. The scenarios with a node take turns there and leave that home unpaired and without their folder |
| `computer-sign-in.e2e.mjs` | With the same kind of real node and a fake `claude` on it whose first sign-in fails and whose next one asks a question taskto doesn't know: the failed sign-in in Settings → CLI accounts offers a terminal, names the switch that is off and, once it is on, asks for the password; the question is answered in the terminal, which shows only the sign-in and ends with it; a wrong answer leaves the account signed out and says so, and the right one, in a second terminal with no password asked again, shows the account as connected on that computer with no terminal left open |

`web/e2e/support.mjs` has what they share: starting the server, a scenario wrapper, first-run
setup through the screen, the template's install and its expense form. The other files in
`web/e2e/` (`dictation.e2e.mjs`, `browser-handover.e2e.mjs`) are manual ones that need a model or
Docker and never run in CI.

## Running them

```sh
pnpm install --frozen-lockfile   # once, and after the lockfile changes
make web-e2e
```

builds the server with the web app (`make build`), installs Playwright's Chromium and runs the
suite. The tests themselves take about fifteen seconds; the build and the browser download are most of a first run. With the server already
built and Chromium installed, run only the tests:

```sh
pnpm --filter @taskto/web run e2e                          # all
cd web && node --test "e2e/app/boards.e2e.mjs"              # one file
cd web && node --test --test-name-pattern=offline "e2e/app/*.e2e.mjs"   # by name
```

Settings, all optional:

- `TASKTO_WEB_E2E_BIN`: the server binary to test, instead of `bin/taskto`.
- `TASKTO_WEB_E2E_RESULTS`: where a failure's files go, instead of `web/e2e-results/`.

## When a scenario fails

The scenario writes, to `web/e2e-results/<scenario>/`, a Playwright **trace** (`trace.zip`: every
action, DOM snapshots and screenshots, the network) and a **screenshot** of each open page, and
prints the browser's console errors and the end of the server's log. Open the trace with

```sh
pnpm --filter @taskto/web exec playwright show-trace e2e-results/<scenario>/trace.zip
```

In CI the folder is kept as the **`web-e2e-results`** artifact of the run for 14 days, only when
the job fails.

## Writing a scenario

- Use `scenario(name, async (s) => { const { page, context, server } = s; … })` from `support.mjs`, and
  `setUp(s)` to make the owner through the setup screen. Don't share a server between scenarios.
- Find things the way a person does, by role and by the English label (`getByRole`,
  `getByLabel`), which the `t()` keys in `web/src/i18n/locales/en/` give. The browser's
  language is English. Don't use CSS classes where a role or a label exists.
- Wait for what the person would see (`waitFor()`, a `getByText`), never for a fixed time.
- A click that makes a page navigate again, to the address it is already at, is a navigation
  `waitForURL` has already seen: it returns at once on the old document, and the next
  `evaluate` fails with "Execution context was destroyed" when the new one commits. Start
  waiting for the page's `framenavigated` before the click, then for its `load` after it
  (`reopenInWindow` in `apps.e2e.mjs`).
- Check what the server stored through the API (`api(context, …)` uses the browser's own session),
  not only what the screen shows.
- Keep one scenario to a few seconds: they run on most pull requests, and the CI job's budget is
  15 minutes, browser download included.
- Nothing here may reach the network or need a secret.

### Delegating work to conversations

After `make build`, run `cd web && node --test e2e/delegation.e2e.mjs` with
Chromium installed on an unprivileged development machine. This separate test
starts the real server and the test entry of the Node sidecar with its scripted
model. No provider account is needed. It delegates three jobs through the
composer, defers a child's question, answers it and checks the combined result,
changed files, nesting and back link, including after a reload.

### Agent profiles and standard chats

After the same build, run `node --test web/e2e/agent-profiles.e2e.mjs` from the
repository root. These separate [profile scenarios](agent-profiles-acceptance.md)
use the built-in sidecar, its scripted model and a local test provider that
records the prompts it receives. They exercise starter previews, new chats,
skills, sharing with a second account, copies and ZIP exports. They need no
external provider or login. The CLI tests run separately under `make agent-it`.
