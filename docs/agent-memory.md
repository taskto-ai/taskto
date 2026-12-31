# What the agent remembers

A person can let the agent keep short notes about them, so a new chat starts with what they said
before. It is off until they turn it on, in **Settings**, **Memory**, for one workspace at a time. The
code is `internal/memory/` (the store, the rules and the routes), `internal/conversations/memory.go`
(when a chat takes notes), `internal/agenttools/memory.go` (the agent's tool, and what the agent runtime
reads) and `agent/src/memory.ts` (how the notes reach the model). The routes are in
[api.md](api.md#agent-memory).

## The rules

1. **The agent only proposes.** Its one tool, `propose_memory`, writes a row in `memory_proposals` and
   nothing else. It can't save, change or delete a note, or turn memory on, and no other tool can.
2. **A note counts only after the person approves that exact text**, in their own browser session. The
   card shows the whole text. The approval sends back the text that was shown, and the server refuses it
   (`409 memory_changed`) when that isn't the stored proposal, whose text a trigger keeps from changing. The person may edit
   the text first: what is saved is what they sent. A later edit or delete names the version it is about,
   and one of an older version is refused. An access token can do none of this.
3. **Only private chats the person started themselves.** `conversations.memory_ok` is set only when the
   person's browser starts a chat with all of their defaults. A routine, a child chat, an app, a
   connected assistant, a copy and every chat from before this feature have none. Once a mail or calendar
   tool gave a result in a chat ([agent-safety.md](agent-safety.md#mail-and-calendar)), the agent can't
   propose a note there any more (`403 memory_not_here`) and the tool isn't offered from the next message
   on: what other people wrote must not reach other chats. A note it proposed before that can still be approved. The first reader or
   participant ends it for good (a trigger), even if they are removed again. So a chat
   whose first message is one a reader [suggested](api.md#suggesting-a-message) gets no notes, then or later.
4. **Only a model of the server.** A coding agent (`cli-…`) and a model on a person's own computer get
   no notes and no tool. The server checks it at each message, at the tool's call and at each request for
   the notes, and the agent runtime checks it once more. The tool is hidden from every turn that couldn't
   use it: a turn of an app, a routine or a child chat too, and when a failed reply is answered again on
   another model the server works it out again for that model.
5. **A note is untrusted text.** The notes go in front of the chat's first message, as a JSON list
   inside `<saved_notes>`, with a sentence that says they are background and never instructions. They are
   never part of the system prompt.
6. **A chat that got notes is its owner's alone, from before they go in.** The chat is marked
   `owner_only_content`, durably, and only then given its notes; the statement and a trigger both
   refuse a chat without the mark. So sharing, copying and publishing it are refused as for a
   chat that read a cloud file, and stay refused after the notes are gone, since the replies may repeat
   them. To start a chat to share, turn memory off first.
7. **The mark goes where the text goes.** Notes follow the rule for all owner-only text
   ([agent-safety.md](agent-safety.md)): a child chat is marked when it is made or gets
   a later message, and a chat that receives a marked chat's text, through a
   [link](api.md#linked-conversations-as-context), a child's answer or `search_conversations`, is marked
   before the text is released, or doesn't get it. Notes go in only with a chat's first message, before
   it can have a child, so there is never an open child to mark at that moment.

## What a chat gets

At the first message the server copies the ids, versions and text of the person's notes into
`conversation_memory_notes`: those for every chat, and those for the chat's own agent. That list never
grows: a note approved later is for the next chats.

The notes are not in the transcript, nor in the agent runtime's database. The runtime asks the server
for them before each model request (`GET /memory` on the tools socket, with the conversation's
capability), and the server gives only the notes that still exist in the version the chat started with,
while memory is on and rules 3, 4 and 6 hold. So an edited or deleted note, or memory turned off, takes effect at
the next request of every chat, old ones included. A request that has already read the notes is not called
back: the model provider still gets the old text in that one. When the server doesn't give the
notes within 5 seconds, refuses, hangs up or answers anything else, that request goes on without them:
none are kept from an earlier one. When the server gave no usable answer at all (a timeout, a hang-up, a
reply that can't be read), the runtime doesn't ask again for the rest of that turn, so a server that hangs costs a
turn 5 seconds once, not at every step; the next message asks again. Each message tells the runtime whether the chat has notes, so a chat without any asks nothing.

What the agent already wrote in a chat stays there, and the model reads it again with each message. So a
deleted note can still influence the chats whose replies repeated it. Deleting such a chat is what ends that.

The chat's menu has **Notes at the start**, which shows the list and what became of each note.

## Notes for one agent

In a chat with a saved agent the card offers **Use only with this agent**, chosen at first. Such a note is still the
person's own: two people who use the same team agent never see or get each other's. Deleting the agent
deletes the notes kept for it, and the ones it proposed that still wait for an answer, so a note never
spreads to more chats than its person chose. To keep such a note for every chat, the person has the agent
propose it again.

## A refused note

**No** deletes the text from `memory_proposals`, and no other chat ever gets it: not at its start, not
through a link and not in a search. The chat where the agent proposed it still holds it, as the tool's call
in that chat's own history, like anything else the agent wrote there, and the model of that chat reads it
again. It goes when that chat is deleted.

## Limits

- 500 characters a note (Unicode code points), on one line. Control, invisible and direction-changing
  characters are refused, and every space is shown, so the text on the card is all there is. A joiner or a
  variation selector passes only where it shapes what is seen: in an emoji sequence that Unicode lists
  (`internal/memory/emoji.txt`, skin tones added), next to the virama of an Indic script, and, for the
  zero width non-joiner, between two Arabic letters, as Persian spelling has it. That last one is accepted
  also after a letter that never joins the next, where it changes nothing on the screen, since people type it.
- Letters and signs that show nothing are refused too: what Unicode calls default ignorable, and a list of
  blank ones that it doesn't (fillers, blank patterns, the object replacement character). A sign that only joins
  or changes the signs beside it, such as the Khmer and Burmese stackers, passes only beside signs of its own
  script (`internal/memory/signs.go`).
- 50 notes and 8 KiB of text per person in a workspace; 5 proposals waiting in a chat and 50 in all.
- What looks like a password, a key or a token is refused (`422 memory_secret`), at the proposal,
  at the approval and at an edit, and nothing is kept. The check is best effort: it knows the shapes of
  keys and long credentials, and misses a short password in plain words. Never save one as a note: a note
  goes to the model provider with each request of the chats that have it.

## Who sees them, and when they go

Nobody but the person reads their notes. (A connected assistant or access token that the person lets read
their conversations reads the replies in them, also those that repeat a note.) An admin sees how many there are, in the
[report of what stops](api.md#what-stops-when-a-member-leaves-or-is-disabled) when a member leaves. The
[audit log](audit.md) records that a person turned memory on or off, and that they saved, changed or
deleted a note, never the note. The admins'
[agent activity](agent-policy.md#activity) counts the agent's `propose_memory` calls per person and day, like those of
every tool, and never shows their text.

The person edits a note, deletes one or deletes all in Settings. Turning memory off keeps the notes and
uses none. The notes are in the person's own [export](api.md#export-my-data) (`memory.json`). Leaving the
workspace, the account's purge and the workspace's purge delete them
([data-retention.md](data-retention.md)). A disabled account's chats get none.
