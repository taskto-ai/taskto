title: Notifications
summary: The inbox, and the optional email and push notifications each person chooses for themselves.
screens: notifications, settings/notifications
tools: open_in_app, comment_card

The **inbox** lists what needs the person: a mention on a card, a card assigned to them, something an app sent, a request of a connected assistant, a paused routine, a long chat that finished, failed or stopped, a child conversation's question or an agent's request for permission, or an agent that needs them in the browser.

The notice about a long chat goes only to the chat's owner, for a message whose answer took at least three minutes, and not when the chat was in front of them at the end or they have already answered. A routine's run gives only the routine's own notice.

A question or a permission request gives one notice. For a child conversation it opens the parent chat, where the person answers. It isn't sent while that chat is in front of them, and a chat that ends while a child waits for them sends no notice of its end.

- **Email** is off by default. Under **Settings → Notification settings**, choose instant email, a daily summary or neither for each eligible kind in this workspace. The summary gives an unread count and links to the inbox. It works only where the server's operator has set up outgoing email, and only to an address its owner confirmed.
- **Push** notifications can be turned on in a browser or the installed app, on that device. Delivery can be late or missed, so check the inbox for anything outstanding.

In the inbox, a notification is written when the person reads it, from what they may read at that moment, so it can name the card, document or record it is about. An email or a push never carries the data of a record: it says what happened and links to it.

To notify someone from an agent, use `comment_card` with a mention such as `@[Name](user:ID)`. A typed name alone sends no notification.
