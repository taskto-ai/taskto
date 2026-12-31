title: Conversations with the agent
summary: Starting a conversation, attaching files, sharing it with people who read and suggest or who post, answering the agent's questions, child conversations, and which engine answers.
screens: conversations, routines, settings/chat-defaults, settings/memory, settings/providers, settings/cli-accounts
tools: open_in_app, propose_memory, run_app_command, search_conversations, show_settings, update_my_settings

A conversation is a chat with the agent. It belongs to the person who started it.

## Starting one

Open **Conversations** and start a new one, or use the palette's **New conversation** command (`run_app_command` with `new_conversation`). Type the message, or dictate it where the workspace has dictation set up.

## Which engine answers

The message box has a model chooser. It lists models from personal and workspace provider accounts (**Settings**, AI and voice). Depending on the setup, it can also offer Claude Code, Codex, Grok Build, OpenCode and Antigravity. Manage personal logins under **Your coding agents**. OpenCode also offers free models without a login.

If the selected model becomes unavailable before it answers, the owner can choose **Answer with another model…** or **Try again** when the model is back.

## What a new chat starts with

The message box shows the agent, the model and, for a coding agent, the permission before the first message. The person can keep any of them with **Use for new chats** in its menu, or set them all under **Settings**, **Chat defaults**, for this workspace. When a default can't be used, the chat uses another and says so. **Show agent activity**, on the same screen, decides whether the agent's steps are collapsed, open while it works or hidden. `show_settings` reads these defaults and `update_my_settings` changes them, except the permission.

## What the agent remembers

Memory is off until the person turns it on in **Settings**, **Memory**, for this workspace. Then, in a private chat they started on a model of the server, the agent may propose a short note with `propose_memory`. A card shows the exact text: **Remember** saves it, **Edit** changes it first, **No** drops it: no other chat gets it, though the chat where it was proposed still holds what the agent wrote. Nothing is remembered without that press, and the agent can't change or delete a note. Don't propose a password or a key: the check for them can miss one. The person's next chats start with their notes, and **Notes at the start**, in a chat's menu, lists them. Coding agents, routines, apps and models on a person's computer never get them. In a chat where the agent looked at mail or a calendar, it can't propose a note.

Deleting a note or turning memory off takes it out of the next requests. What the agent already wrote in a chat stays there and can still influence that chat.

A chat that started with notes can't be shared, copied or published, even after the notes are deleted. The same holds for its child chats and for a chat that gets its text. To share a chat, turn memory off before starting it.

## What the agent did

A coding agent's work shows as a list of steps: what it said, and one line for each tool it used. Long input is folded. **Show raw output** has the text as it was written.

## Files

A message may carry up to 10 files of the person's own My files. While a conversation has such files, nobody else can read it.

## What the agent may do

The agent works with the person's access and nothing more: the spaces they read, the boards and apps they may change. A workspace's agent policy may deny a kind of tool or make the agent ask first.

Coding agents normally ask before they act. The owner answers in the conversation. Only the owner can turn those questions off, for one conversation or as their default for new chats. No tool can change either setting.

For changes to cards, boards, documents and apps that the server recognizes, the question describes the action and names the item when available. Open **Details** to check the tool and its input. Commands appear above **Details**. **Allow this request** permits the action once. **Deny** refuses it.

The agent's browser can't open the taskto.ai server the agent works for, and a sign-in to that server found in it is ended. Answer the agent's questions and change settings in your own browser.

Antigravity cannot ask for permission. Its turn fails unless the owner has chosen **Allow everything** for the conversation.

## Mail and calendar

A person can let the agent read the Gmail and Google Calendar they connected under **Settings**, **Cloud files**. It is off in every chat until its owner chooses **Mail and calendar** in the chat's menu, and it works only with the built-in agent, in a private chat the owner started. The agent can search and read mail and list events. It can't send, change or delete anything, or open attachments. No tool can turn this on.

Any mail search, message read or calendar look-up that gets an answer changes the chat for good, even one that finds nothing: the chat can't be shared, copied or published, and the agent asks the owner before every action that does more than read. It also can't be linked in another chat, the agent can't propose or change a routine there, and a child chat it opens follows the same rules. The menu entry isn't in a chat that is shared.

## Child conversations

The agent can open private child conversations only for a message where the person ticked **Allow child conversations for this message**. The parent chat shows each one's state, agent and reply, and the person answers there. **Stop all** ends the parent and its children.

- **Server model** (the chat's): for documents, or when the child may need to ask for information.
- **Coding agent account for child conversations**: the person's own Claude Code or Codex on the server's worker, for code or commands when the request says everything. It gets no documents, taskto tools or skills, can't ask for information, and always asks permission: only the person can allow or deny. **Take back** stops the children on it.

A child that failed or was stopped says why when known. An interrupted one isn't run again on its own.

## Sharing

The owner can invite other workspace members with one of two kinds of access, chosen in **Share**. Only the owner can change the model, answer permission questions or invite others.

- **Read and suggest** (a viewer): follows the chat live and can choose **Suggest a message to** the owner. The agent's tools stay on.
- **Post, agent's tools off** (a participant): sends messages straight to the agent and can stop a turn.

The owner sees how many **Suggested messages** wait in one line above the message box (at the top in a low window) and opens them with **Review**. The agent gets one only if the owner chooses **Send**, or **Edit** and then **Send**. It then runs as the owner's message, with the owner's access. **Dismiss** removes it. Mentions in a suggested message are plain text, also after an edit: to use one, the owner writes their own message. Characters that don't show appear as codes such as ⟨U+202E⟩. A viewer can have 5 suggestions waiting, sees whether each was sent, and can't change or take one back. No tool can send or dismiss a suggestion.

While anyone else can read the chat, even without posting, the agent can't use the owner's skills, cloud files or the pages of their personal browser there, and files can't be attached.

A chat that holds text only its owner may read, such as cloud files, pages of the personal browser, or files of their own that they attached or linked in the chat, can't be shared. Neither can a chat that uses a skill folder. The same is true of a chat that gets that text from another one: through a link to it, a search of earlier conversations, or a conversation the agent opened. The conversation shows a notice when this is the case. The way to share is a new conversation without that text.

A chat in which the agent itself read a private document of the owner, without the owner attaching or linking it, can still be shared. Its readers don't see that step, but they do see the agent's replies, which may quote the document. **Share** warns the owner, and only the owner, when this happened or may have: they should check the replies first.

While anyone else may post, the agent's tools are off for everyone, including the owner. A chat using a coding agent or a model on a paired computer can have viewers only.

## Finding an old one

The list in Conversations, the palette, and `search_conversations` for the person's own earlier conversations.
