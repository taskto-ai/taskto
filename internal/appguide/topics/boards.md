title: Boards and cards
summary: The personal board, team boards, cards with comments and mentions, moving, blocking and archiving them.
screens: boards
tools: list_boards, list_cards, show_card, create_card, update_card, move_card, comment_card, set_blocked, archive_card, restore_card, create_board, update_board, list_members, search_cards, open_in_app

Each person has a **personal board** in their Personal space, and a team space can have several **team boards**.

## Cards

A card has a title, a body, a column, and optionally an assignee, labels, linked documents and conversations. New cards go last in the backlog unless told otherwise. Drag a card to another column or position, or open it to edit it.

An open card shows its status, assignee and due date first, then its description. Labels, a blocked reason, documents and conversations take a row only once they are set: the **Add** line offers the ones that aren't.

Tools: `list_boards`, `list_cards`, `show_card`, `create_card`, `update_card`, `move_card`. A card is changed with the version last read. Use `list_members` with the board's space to find an assignee who can see it. Assigning a card to the agent marks work for it. The assignment alone starts no work and grants no access.

## The thread

Every card has a comment thread. Mention a person in a comment to notify them: `comment_card` takes a mention as `@[Name](user:ID)`.

## Blocked cards

A card can say why it is blocked and which cards of the board it waits for (`set_blocked`).

## Archive

An archived card leaves the board's columns and can be brought back (`archive_card`, `restore_card`). Restoring puts a card last in its former column unless you choose another. Archiving a team board makes it read-only until someone unarchives it (`update_board`). A personal board stays active.

## Team boards

A team board is added to a team space (`create_board`); a Personal space has only its personal board.

## Opening one for the person

`open_in_app` with `board` opens a board, and with a `card_id` the card on it.
