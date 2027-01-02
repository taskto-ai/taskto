# App templates

Starter apps come with the server. A template is only a **definition** (the same JSON as
any app's, checked by the same catalog): installing one makes a new app of your own in the space
you choose, as a draft, with no records, photos or history, and nobody's roles but the ones the
template names for you. Nothing is live until you try the draft and publish it, the ordinary way.
Installing the same template twice makes two apps that share nothing.

Where to start: **Apps → Start from a template** (also on the builder's first page). Pick a
template, give it a name, choose where it lives (your **private space** unless you choose a
shared one) and, for a template that makes cards, a board you may write. The draft opens with a
preview on sample data, a board picker if one is still needed, and the publish panel that says
who will be able to use the app and what it can read and change.

The bundled files are in [`internal/apps/templates/`](../internal/apps/templates/): JSON with a
`template_version` (`1`, or `2` when the definition has a calculated field, see
[docs/gallery.md](gallery.md#the-catalog)), an `id`, its own `version`, a `name`, a `description`, a
`recommended_space`, optional `roles` and the `definition`. A Go test checks every one against the
catalog, so a template that doesn't validate fails the build. An installed template is in the installer's
[language](#languages), English or Brazilian Portuguese. The API is in
[docs/api.md](api.md#templates-and-copies).

Each template draws a few **icons**: a plus in the button that starts a new record (the Server
monitor's, in the button that logs an incident) and an arrow in each Back button. Like every app's,
they are SVG paths in the definition on a 24 by 24 view box ([docs/api.md](api.md#the-definition), Icons),
drawn in the text's colour, and decoration beside a label, so they need no name of their own. Version 2
of each template added them; an app installed from version 1 has none, and keeps working as it was.

The first screen of a template starts with its content: the page's header already shows the app's icon
and name, so the screen doesn't draw them again (a test checks every template). Where an app has views of its own (the
Sales pipeline's table and calendar, the Reminders' calendar), the button that adds a record comes first,
primary, in one row with the buttons that switch view, which are quiet. On a Kanban board the whole card
opens its record, with the card's title as the way in from the keyboard, and the move menu stays; the
total of a `sum` summary in a Stat is written with the reader's thousands separator and two decimals.
Like every change to a template, these reach new installs, and apps whose definition is updated to the new
one; an app installed before keeps its own definition and doesn't change by itself (the board's card and the
Stat's number are the web app's drawing, so they apply to every app that has one).

## Languages

A template is installed in the language the installer uses the app in: from the web app the one on
screen, from a [starter pack](starter-packs.md) the one the admin chose for the pack, and from the agent's tool
or the API the `locale` of the request (English when it is left out). What a person reads is in that language:
the screens' text, buttons and labels, the choices' names, the Home widgets and the pin, the default name, and
the text an effect writes to a card, a notification or a payment page. From then on it is an app like any other, in
that one language: it doesn't change when the person's language does, or for a colleague who uses another.

The **definition** is the English file, `<id>.json`. Its Portuguese is `pt-BR/<id>.json`, beside it:

- `name` and `description`, the same as the picker's in the web app's
  `locales/pt-BR/apps/templates.json` (a web test compares them);
- `text`, each English text with its translation. Text that is the same in both, such as `EUR`, is there too, so
  nothing stays in English unnoticed;
- `places`, only where one English word needs two translations: `Open` is *Abrir* on a button and *Em aberto* over
  a count. A place is `<screen>/<component id>.label`, `.text` or `.options.0`, `field.<name>.<choice>`,
  `action.<name>.effects.0.title`, `reminder.<name>`, `widget.<id>`, `widget.<id>.<summary>` or `pin`.

The server puts the text into the definition when it loads the templates, and touches nothing else: record fields,
choices' stored values, component ids, action names and rules are the same in both, and so are the records.
A missing translation, one of a text the template no longer has, or one whose `{{field}}` holes differ fails the
Go tests, and so does a template whose two languages differ in anything but displayed text.
The gallery's apps have the one language their author wrote.

## The templates

### Expense tracker (for your private space)

Description, amount, date, a category and up to three **photos of the receipt**. Screens: the
list with this month's total, a form, and a record's detail with the receipt. A **Home widget**
shows the month's total and the all-time total (the `month_of` summary counts the rows dated in
the current calendar month, UTC); the app also offers a navigation pin.

Version 3 shows an amount with two decimals in the list and the detail, as the month's total does. An app
installed from an older version keeps its own screens; only a new install has them.

The install dialog says, before anything is made, when the space it goes to already has an app of
that name among the apps the installer can read, archived ones included (the check ignores case and
surrounding spaces; it only warns, since two apps may share a name; a list that can't be read, or
one that comes back after the login changed, or whose body can't be read, says nothing and doesn't stop the install; the request names the account that opened the dialog). Install
waits until that list has come back, and while it is disabled it says what is missing: a board, a
name or a space, or that it is still checking.

Who sees what: the receipt is read as its record is. In a private space that is you alone. In a
shared space the install gives you the builder, publisher and user roles and every other member
the user role, so **each person reads and changes only their own expenses and photos**: another
member's request for your photo is answered as if it weren't there.

### Reminders (for your private space)

Keep a title, date, optional time and notes for each reminder. The list shows open reminders and
an open count; the calendar places all reminders, including completed ones, on their dates.
Marking one done cancels its notification. Without a time, the reminder is due at 09:00 in
your time zone. The Home widget shows the open count and a pin opens the app.

In a shared space the installer receives the builder, publisher and user roles and other
members receive the user role, so each person can read and change only their own reminders.

### Equipment checkout (for a shared space)

A **barcode** field for the item's tag (scanned with the camera where the browser can, and always
typed), who took it, the date, its condition, and a status of *out* or *returned* with the date
it came back (required once it is returned). A Home widget counts the items checked out.

Who sees what: the install gives you the builder, publisher and data manager roles, and every
other member the user role. A **user** reads and changes their own records only, and the counts
they see are over those; a **data manager** reads and changes them all. Change who holds which
role afterwards in the app's **Roles** panel. If the installer later leaves the space and nobody
else holds the builder role, the app has nobody to manage its roles: a workspace admin can then
open the **Roles** panel and give someone the builder role (and, if needed, the data manager
role). Once the app has a builder again, the admin has only the roles assigned to them.

### Inspection (for a shared space, with a board)

A site, a result (*pass* or *fail*), notes that are **required when it fails** (`required_when`),
up to five **photos**, the **place** (a location taken when you submit) and the inspector's **signature**. A failed
inspection runs an **effect** that makes exactly one card, in the *To do* column of the board you
chose at install time, with the site, the notes and the record's number: however often the
submit is repeated, and never for a pass. A **Home widget** counts the open failures and the
inspections done; *Mark as fixed* closes a failure, which lowers the count.

The board must be one you may write, in a space of the same workspace; the server refuses any
other, and checks again when the card is made (the effect runs as the person who submits, and
only if they may write the board then). The roles are the space's own: everyone who may write it
reads and adds inspections.

### Invoicing (for your private space, with a payments account)

Invoices with a number, a customer, an amount, a currency (EUR, USD, GBP or BRL) and a status:
*Draft*, *Sent*, *Paid* or *Refunded*. Screens: the list with the count waiting for payment, a form,
and an invoice's detail. **Send invoice** makes a payment page at the payment provider and puts its
address on the invoice; when the customer pays, the invoice becomes *Paid* with the date, and when
the payment is refunded in full, *Refunded*. A payment is recorded whatever the invoice's status was
edited to meanwhile: an invoice put back to *Draft* while its link could still be paid, and then
paid, shows *Paid* with the date, since the money arrived. A sent invoice offers **Replace an expired link**, which
makes a new page only once the old one has expired at the provider (until then it puts the same
address back). Editing an invoice in the records view never asks for a link: the template has an edit
action without effects, which the records view uses. While an invoice's link may still be paid (or
is still being made), its amount and currency can't be changed by any edit; once the link has expired,
they can, and **Replace an expired link** then asks the new amount. A **Home widget** counts the invoices waiting
for payment and the paid ones.

It is the one template that reaches outside TaskTo.AI, and it does so without naming anything: its
definition declares a **slot** called `payments` of the kind `payments` ([integrations.md](integrations.md#apps-and-approval)),
two actions with a `create_payment_link` effect on that slot (sending, and replacing an expired link,
both only for a *Sent* invoice), and what a payment may write (the status
and the date; *Refunded* for a refund in full), whatever the invoice's status. It holds no
provider, no address, no account, no key and no limit, which are the admin's. So:

- **Installing it binds nothing.** The draft opens with the slot unapproved. Until a workspace admin
  has connected a payments account, allowed the space and approved the app's contract, the app
  can't be published; the builder's preview works at once, on sample data, and never calls the
  provider.
- **A copy is the same.** Installing it twice, or duplicating an installed one, gives apps with no
  approval, no records, no payment links and no secrets, each asking for its own approval.
- The roles are the space's own: the template gives nobody an app role, so in a shared space it is
  a good fit for a team that is fine with everyone who can write the space seeing every invoice, and
  otherwise one to install in a private space.
- The currencies it offers must also be on the admin's list for the account: an invoice in another
  currency is refused when it is sent, with a message that names the currency.

The whole setup, from the provider's keys to the first paid invoice, is in
[integrations.md](integrations.md#taking-payments-a-guide). The template's contract hash is pinned in
`internal/apps/templates_invoicing_test.go`, so a change to what it sends or writes is made on purpose.
Such a change reaches new installs, and apps whose definition is updated to the new one (whose next
release then asks for a new approval); an app installed before keeps its own definition and its
approval, and doesn't change by itself.

### Inbox (for a shared space, with a messaging account)

Every WhatsApp and Instagram message sent to your business becomes a record with its channel, sender, text,
the date it arrived and a status: *New*, *Open*, *Reply queued* or *Closed*. Screens: the list (a table,
newest first, with the count of *New* messages) and a message's detail, with a reply box. A **Home widget** counts
the messages waiting.

**Replies.** Ask the agent: "Suggest replies to my new Inbox messages". It reads the messages (`query_app_rows`) and
runs the app's `suggest_reply` action on each, which only writes the *Suggested reply*. On a message, **Use the
suggestion** copies it into the reply box, you change it as you like, and **Send the reply on WhatsApp** sends it.
Nothing is sent unless a person presses that button: the agent's `run_app_action` refuses an action with a
`send_message` effect (`app_action_needs_person`, [agent-tools.md](agent-tools.md)), and the button is shown for
WhatsApp messages only. A reply goes to the number the message came from (the server keeps it from the inbound
message; editing the address on the record changes nothing) and is at most once ([integrations.md](integrations.md#replying-the-send_message-effect)).
*Reply queued* says that a reply was asked for; **Last reply sent** is filled in only after the provider accepted the
message (a provider's acceptance, not its delivery). If the send failed it stays empty and the entry shows as failed
in the app's effects. Pressing send again with the same text and nothing else changed does nothing; sending again
after the status was changed sends again. What is sent is the reply as it was when the person pressed send: an edit
afterwards, by anyone, changes the record and not that message.

**What it needs.** Its `messages` slot is bound to one messaging account (Meta's WhatsApp and Instagram,
[integrations.md](integrations.md#whatsapp-meta-cloud-api)) that an admin connected, allowed for the space and approved
for this app; until then it can't be published. Installing binds nothing. The installer holds the builder, publisher and
data manager roles and every other member the data manager role, so everyone in the space reads every message (a message
has no creator, so a role that sees only its own records would see none). Instagram messages arrive but can't be answered
from here yet, and email is not offered: both wait for the reply and mail slots. The contract's hash is pinned in
`internal/apps/templates_inbox_test.go`.

### My usage (for your private space)

Your storage against your quota, the tokens you used today and over the last 30 days, how close
your own CLI accounts are to their 5-hour and weekly limits, and when the next limit that is
already high resets. A chart draws input and output tokens, stacked, for each of the last 30 days.
A **Notes** tab is a short list for what you changed. A **Home widget** opens the dashboard, and
the app offers a navigation pin.

It declares two slots and nothing else: `storage` of the kind `storage_usage` (used, quota and
percent) and `ai` of the kind `ai_usage` (the daily series, today's tokens, the 30-day total, the
two limit percents and the reset time) ([data-sources.md](data-sources.md)). It holds no query, no
address and no one's id, which the server fills in from whoever opened the app. So:

- **Installing it binds nothing.** The draft opens with both slots unapproved. Until a workspace
  admin has approved both, the app can't be published; the builder's preview works at once, on
  sample data, and never reads anyone's storage or tokens. Approving one slot is not enough.
- **A copy is the same.** Installing it twice, or a second person installing their own, gives apps
  with no approval and no notes, each asking for its own approval.
- **A quota of 0 is no limit.** The storage source leaves the percent out in that case, and the
  quota figure is 0. The dashboard says so next to the figure.
- **The numbers are only the viewer's.** Storage is that person's private space. Tokens are that
  person's own turns in this workspace. The limits are that person's own CLI accounts, never a
  shared account's and never another member's. Whoever built or approved the app does not change
  whose numbers it shows.
- The roles are the space's own: the template gives nobody an app role, so a private space, where
  only you open it, is where it belongs.

## Server monitor

The **server monitor** is for the person who operates the server, and the picker says so. It is
listed to every member. The recommended place is that person's **private space**. It names no
roles, so a shared space follows the space's own rules.

The screen shows CPU %, memory used and its total, disk used and its total, and the load, then
three charts of the last hour: CPU as a line, memory as an area, and the network as a line with
two series. A note under the network chart says that those figures are the server's own
interfaces, not the whole host. Below that is the incident log (what happened, the date, notes)
and the form that adds one. A Home widget opens that screen, and a navigation pin does too.

It reads the server through one data-source slot, `host`, of kind `host_metrics`
([data-sources.md](data-sources.md#host-metrics)): CPU, memory and disk now, the one-minute load,
and CPU, memory and network over the last hour. Installing makes a draft and approves nothing:

- Anyone who can write a space can install it.
- Approving the slot is refused to a workspace admin who is not the operator (`operator_only`).
- The app cannot be published until that approval exists.
- A member who opens a shared copy, and anyone else who is not the operator, sees no figures:
  the slot is unavailable. The operator of an approved, published copy sees the numbers. They
  refresh while the app is open, on the same interval as every other data source.

Nothing in the template names a host, a path or an interface.

## Sales pipeline

Install the sales pipeline in a shared space so the team can read every deal. Members with
write access can add, edit, move or delete any deal in the app. Review the app's Roles settings
to limit who can change other people's deals.

Each deal keeps its client, contact, value, stage, next step, closing date, instalment totals
and notes in one collection. Open a deal to enter its closing date and set its stage in one save,
or save the date before moving the deal to Won or Lost on the board. The pipeline, table and
calendar show the same deals. The table includes the currency and the next step with its due date.
Home offers both a summary and the pipeline screen.

Values in different currencies are added together without conversion. The totals and chart are labelled accordingly.

## Duplicate as template

On the Apps page, **Duplicate as template** copies an app's **definition** into a new app of a
space you may write (your private space by default). It is for anyone who may view the app: those
who may design or publish copy its draft, everyone else its live release. It copies the
definition and nothing else:

- no records, photos or signatures, no history, no deleted records;
- no roles from the source (the copy is unrestricted, so the space's own rules decide, and its
  creator has the roles the creator of any new app has), no Home placements or defaults, no
  releases;
- no effect's queued or finished work;
- no approval of an outside service, payment link or payment event: an app that asks for a
  [payments account](integrations.md#apps-and-approval) asks an admin again.

An effect aimed at a board you can't write, or in another workspace, is **cleared**: the effect stays, and the copy can't be
published until you choose a board (the same picker as for the inspection template). Boards you
can write are kept.

## Trying them end to end

You need a signed-in user, and, for the inspection, a board (Boards → a board of your private or a
shared space). A new user can do all of this with no setup beyond an account:

1. **Apps → Start from a template → Expense tracker → Install as a draft.** Try the preview, add
   an expense, then **Publish**. Open the app, add an expense with a receipt photo, and put the
   **Expenses** widget on your Home page. In a shared space, a second member who adds their own
   expense can't see yours nor fetch your photo.
2. **Equipment checkout** in a shared space with a second member: each of you checks out an item;
   you (a data manager) see both, they see their own; return one from its detail screen.
3. **Inspection**: choose the board while installing, publish, submit a failing inspection with
   notes, a place and a signature, and watch exactly one card appear on the board and the widget's
   *Open failures* go up. Submit one that passes: no card, the count doesn't move. Mark the failure
   as fixed: the count goes down.
4. **Duplicate as template** on any of them, into your private space, and check the copy is empty.
5. **Invoicing** needs a payments account, so it is tried by hand with the provider's test mode, as
   [integrations.md](integrations.md#trying-an-integration-by-hand) says; without one you can install
   it, try the preview and see that publishing asks for an admin's approval.
6. **Inbox** needs a messaging account, so it is tried by hand as the WhatsApp guide in
   [integrations.md](integrations.md#whatsapp-meta-cloud-api) says; without one you can install it, try the preview and
   see that publishing asks for an admin's approval.
7. **My usage** in your private space: install it and see that publishing asks for an admin's
   approval of both of the things it reads. Approve both (an admin who may publish does it in one
   step), publish, and check the storage, the token counts, the limit percents and the chart are
   yours. A second member who installs their own copy sees their numbers.

8. **Reminders** in your private space: install and publish it, add a reminder for two minutes
   from now and check your inbox when it is due. Mark another reminder done before it is due
   and check that it remains on the calendar without sending a notification.

9. **Sales pipeline** in a shared space: publish it, add a deal and move it between stages. Set a closing date before moving it to Won or Lost; check the summaries, chart, table, calendar and Home widget. A second space member can read and move the deal.

What needs a **real device**: the camera (receipt photos, and scanning the equipment tag), the
position and the signature pad's touch drawing. In a desktop browser the photo comes from a file,
the position can be typed, the signature typed as a name and the tag typed: the automated tests
(`go test ./internal/apps`, `pnpm --filter @taskto/web test`) cover those paths with uploaded
pictures and stored values, and not the hardware. The position and the camera also need HTTPS
(see [docs/pwa.md](pwa.md)) on anything but `localhost`.

## For agents

The agent has `list_app_templates`, `install_app_template` and `duplicate_app`
([agent-tools.md](agent-tools.md#the-tools)), which do what the routes above do for the
conversation's owner and with exactly their access: a new **draft**, never published, with no
records, roles or secrets of a source, and effect targets the owner can't write cleared. A
template's own role assignments go to the owner as the template defines, and the agent has no
tool to choose or change roles; `show_app_roles` only reads them. Only a person with the publish
capability publishes. It can also read an app's effects, releases and roles to diagnose it
(`list_app_effects`, `list_app_releases`, `show_app_roles`), as far as the owner's own roles let
them. The agent still builds apps of its own with `create_app` and `update_app`, and the bundled
templates' definitions are good examples to ask it for.

Apps from a signed gallery can also be installed as independent drafts; see [gallery installation](gallery.md#installing-and-adapting-an-app).

### Team tasks

A shared Kanban tracks tasks by status, with an owner name, due date, priority and notes. Members can work on every task. The board and Home widget show open tasks and those due today; today is the viewer's current day, in the time zone their browser reports (UTC when it reports none). For dedicated team boards with assigned members, see [Boards](architecture.md).

### Daily report

Members can read everyone's reports and create and edit their own. Each report records a date, name, completed work, next steps, blockers and an optional mood. The report list, count and Home screen widget show the viewer's current day (their browser's time zone; UTC when it reports none). The chart shows the last 14 days, ending today. In a private space, only its owner has access.

## Installed by a starter pack

A [starter pack](starter-packs.md#applying-the-apps) installs a bundled template the same way the install route does, as an independent draft
with no records, and changes nothing about it: only the template's own roles are given, a board the template needs is the pack's own,
nothing is published, approved or bound, and installing it by hand later still makes a second app. The pack only remembers, by the app's id, that
it made the app, so applying the pack again never installs it twice, even when the app was renamed, and never again when it was archived.
A template with no roles, an integration slot or a data source cannot be installed by a pack.
