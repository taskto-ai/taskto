title: Search
summary: Finding documents, cards, app records and earlier conversations, in the app and with tools.
screens: knowledge, conversations
tools: search_docs, search_cards, search_records, search_conversations

Search covers only what the person can read at that moment.

- **Documents**: full text, in every space the person reads or in one. A workspace may also turn on semantic search, which sends text to a model provider only for the spaces that consented to it. Tool: `search_docs`.
- **Cards**: the words of a card's title, body and comments. Tool: `search_cards`.
- **App records**: the text values of records you may read under the app's roles. Only fields in the live release are searched. Drafts and archived apps are excluded. Tool: `search_records`.
- **Conversations**: your own chats, including archived ones. Personal search covers titles and the newest 256 KiB of user and assistant text per chat. Tool: `search_conversations`.

For a chat someone else shared with you, submit a phrase in **Shared with me**. This separate search looks through the full message history you can read. It skips tools, notes and file contents.

In the app, the search of Files & Docs finds documents, and the command palette (Ctrl+K, or ⌘K on a Mac) also finds spaces, boards, cards, apps, records, your own conversations, screens and commands. Palette searches use text only and never send your query to an embeddings provider.
