title: The desk: tabs and split panes
summary: Keeping several screens open at once as tabs and panes, opening a link beside the current screen, and how an agent opens a tab.
screens: home
tools: open_in_app, run_app_command, list_app_screens

The desk is the main area of the app. It can hold several screens at once: tabs in a pane, and panes split side by side.

- **Shift+click** a link to open it beside the current screen.
- Drag a tab to reorder it or to move it to another pane. A tab's menu also moves it, and splits the pane to the side or below.
- Each workspace has a main desktop and room for 20 named desktops. The layouts follow you across devices. Each device remembers which desktop you opened there.
- Use a folder's menu to save it to this desktop. Removing a saved link leaves the folder, conversation or app intact.

On a narrow screen the desk shows one tab at a time, with a switcher.

## From an agent

`open_in_app` opens a screen as a **new tab** of the desk in every window of the app the person is looking at, and leaves their other tabs as they are. It never opens a browser tab or window. Where a desk has no room for another tab, or on a narrow screen, the window shows a notice with a button that opens the screen, and nothing the person is looking at is replaced until they press it. When the person has no window of the app open, nothing opens, and the tool returns the link to give them instead. The `windows` number it returns is how many windows it was sent to, not a confirmation that a tab opened.

`run_app_command` runs one of the command palette's commands in those windows: a new conversation, the app builder, the templates, or the light, dark or system theme. The theme is kept by each browser, so it changes only where the command ran. Send `new_conversation` once: each call starts another conversation.

Both act only for the person whose agent it is. They work in a chat that person started, outside routines, app runs and delegated chats. An access token may use them only when its owner turned on **Open screens and change settings via MCP** for it, in Settings, Access tokens.
