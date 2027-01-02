# Integrations

A workspace can connect an account at an outside service, so a personal app can ask for a
payment link and be told the payment happened. An **integration** is the admin's connection to
one provider account: its credentials, its limits and the spaces that may use it. The first kind
of integration is **payments**.

The page has two parts. [Taking payments: a guide](#taking-payments-a-guide) is for the admin who
connects the account and the person who builds or uses the app, in plain words and in the order you
do things. Everything after it is the reference: what the server does and the rules it keeps, for
whoever changes the code or needs to know exactly. The routes are in [api.md](api.md#integrations).

## Taking payments: a guide

By the end of this guide an invoice in your own app has a **Send invoice** button. Pressing it makes
a payment page at Stripe and puts its address on the invoice; the customer pays there, with a card
number that only Stripe ever sees; and the invoice then shows **Paid**, with the date, by itself.

Who does what:

- **An admin** of the workspace connects the Stripe account, sets its limits, says which spaces may
  use it and approves each app that wants to.
- **Whoever builds the app** (you, or the agent for you) starts from the **Invoicing** template or
  describes a payments app, tries it and asks for the approval.
- **Everyone with access to the app** just uses it.

On a one-person install you are all three, and the steps below are short.

**What works today.** Payments work with **Stripe** and **Square**; the steps below are written for
Stripe, and [Square](#square) says where it differs. Refunds are made in the provider, not in TaskTo
(see [Refunds](#refunds)). Two things want the server to have a public address: customers coming
back to a page of yours (optional), and the invoice marking itself paid at once (see
[step 2](#2-tell-stripe-where-to-send-events)); without one, Stripe payments are still found by
[polling](#reconciliation-polling), and Square payments are not (Square has no polling here).

### 1. Connect your Stripe account

Do this first in Stripe's **test mode** ([step 3](#3-test-mode-and-live-mode) says why).

1. In Stripe's dashboard (its menus move now and then, and its own documentation is the reference
   for where things are), create a **secret key** (a restricted key works too, if it may create and
   read Checkout Sessions and Payment Links and read the account). It starts with `sk_test_` or
   `rk_test_`. A key that starts with `pk_` is a *publishable* key, which can't do this: TaskTo
   refuses it.
2. In TaskTo, **Workspace admin → Integrations → Connect a service**. Choose Stripe, give the account a
   name, and paste the key. The server seals it with its own key the moment it arrives. From then on
   nobody can see it again, not you, not another admin, not an app, not the agent: the screen only
   says the key is **set**. To change it you enter a new one.
3. Set the **limits**: the largest amount one payment may ask for (in the currency's smallest unit:
   cents for euros) and the currencies it may ask in. An app can't raise them; a payment above the
   limit, or in another currency, is refused before Stripe is asked. Allow every currency your
   invoices use (the template offers EUR, USD, GBP and BRL).
4. Press **Check**. It tells you that the saved credentials open and the settings are right. It does
   **not** call Stripe, so it can't tell you the key is valid at Stripe: the first payment link does.
5. In **Spaces**, tick the spaces whose apps may use the account. A new account has none, so no app
   can use it yet. (Approving an app, in [step 4](#4-install-the-invoicing-app-and-approve-it), can
   also allow that app's space.)

### 2. Tell Stripe where to send events

Stripe tells TaskTo about a payment by calling an address of this integration's own. You set that up
once per integration, in Stripe.

1. The server needs a **public address** (`-public-url`) and its reverse proxy has to forward
   `POST /hooks/*` ([the install guide](install.md#webhooks-from-payment-providers) has the
   details, including a tunnel for a server at home). Once it is set, the integration's card in
   TaskTo shows **Register this address at the provider**, followed by an address ending in a long
   random id.
2. In Stripe, **Developers → Webhooks → Add endpoint**. Paste the address. Choose **these** events,
   which are all TaskTo reads, and the **snapshot** payload style:
   `checkout.session.completed`, `checkout.session.async_payment_succeeded`,
   `checkout.session.async_payment_failed`, `checkout.session.expired` and `charge.refunded`.
   Others are harmless: TaskTo answers them and drops them.
3. Stripe shows the endpoint's **signing secret**, which starts with `whsec_`. Paste it into the
   integration's **Webhook signing secret** in TaskTo. Without it every delivery is refused: that is
   how TaskTo knows a message really came from Stripe and wasn't made up by someone who found the
   address.

Each integration has its own address and so its own signing secret, and no two integrations may use
the same one (TaskTo refuses it). When you roll the secret at Stripe, enter the new one here: the old
one keeps working for a day, so deliveries Stripe signed before the change aren't lost.

**Without a public address** the payment links are still made: the customer pays, and stays on a
confirmation page Stripe hosts. Stripe can't reach your server, but the server asks Stripe about
the open payments itself ([reconciliation polling](#reconciliation-polling), always on): the invoice
marks itself paid when a poll finds the payment (the wait between reads of one link grows from a
minute to 30 minutes), not at once as a webhook would. To have it at once, use a tunnel that forwards `POST /hooks/*` to the server and
give `-public-url` its address.

### 3. Test mode and live mode

A Stripe key is for **test mode** (fake money, Stripe's test cards) or **live mode** (real money),
and TaskTo reads which from the key. The integration's card says **Test mode** or **Live mode: real
money**.

- **Try everything in test mode first**, end to end, with the invoicing app: a test key, a test
  webhook endpoint and Stripe's test cards. Test and live are separate worlds at Stripe, each with
  its own endpoints and signing secrets: register the address in each one you use.
- **Make live a second integration**, with its own live key and its own endpoint. To move an app
  from one to the other, revoke its approval, ask again and approve it with the live integration.
  Don't swap a test key for a live one in the same integration. The server refuses such a swap
  (`integration_mode_change_refused`, which says how many) while any payment link made in the current
  mode may still be paid: that link's events and its polling are of the current mode, and its payment
  could no longer be checked or recorded, above all on a server without a public address, which learns
  of payments by polling alone. Once those links are paid or expired (or, for one whose outcome is
  unknown, an admin has confirmed that none exists), the swap is accepted, and a payment event of the
  other mode than a link's is ignored on purpose (money of one mode never marks a record of the other).
  A new key of the same mode (a rotation) is accepted at any time.
- Never paste a live key anywhere but here, and never use one to try the software out.

### 4. Install the invoicing app and approve it

1. **Apps → Start from a template → Invoicing.** Choose a space (your private one, unless the
   invoices are a team's). It installs as a **draft**: no records, no roles and no account. It is
   a template, so it is only a definition, and it works with whichever payments account the admin
   connects.
2. The draft has the screens of an invoice: a number, a customer, an amount, a currency and a
   status (*Draft*, *Sent*, *Paid*, *Refunded*), the paid date and the address of the payment page.
   **Send invoice** makes the payment link. Editing an invoice (in its records view, or by the
   agent through the edit action) never asks Stripe for anything: only **Send invoice** and
   **Replace an expired link** do, and only for a *Sent* invoice. When the customer pays, the status becomes *Paid* and
   the date is filled in; when the payment is refunded in full, it becomes *Refunded*. The
   builder's preview shows what a link would ask ("Create a payment link of 120.00 EUR") and never
   calls Stripe or needs an account.
3. An app that asks for a payment link can't be published until an admin approves **exactly what it
   asks for**. In the publish panel, under **Outside services**, you read it in plain words (the
   fields it sends to Stripe, which of its records a payment may change and how, the currencies it
   asks in) and press the button to ask for approval.
4. Enabled workspace admins receive a notification, and the Workspace admin entry counts waiting requests for outside services and data sources. The admin opens **Workspace admin → Outside services → App requests**. The request shows the app's and the space's
   names, who asked and what it asks, and nothing of the app's records: that is why an app in
   somebody's private space can be approved at all. The admin **approves** it by choosing the
   integration (and, if the space isn't allowed yet, allowing it there) or confirms **Turn down**.
5. Publish. If you are the admin, **Approve and publish** does the three steps in one with the same
   words on screen.

What an approval is, and isn't:

- It is for a version of what the app asks, identified by a hash of it. Reworded text doesn't need a
  new one; sending another field, writing another field or value, asking in another currency or
  from another action does. The live version stays approved while the next draft waits.
- **A copy has none.** Installing the template again, or duplicating an app, gives an app that asks
  again. So the template can't send anyone's money anywhere by being copied.
- An admin can **revoke** an approval, switch the integration off or take a space away, and the app
  stops making links and having payments written to its records at once. It stays online. What it
  doesn't stop is a payment page already open at Stripe: a customer who has the address can still
  pay there, because the page is Stripe's. That payment is real money and is never dropped:
  - **Approval revoked, or the space taken away**: Stripe's message arrives, and the payment is kept
    as a *failed* event with a reason, the admins are notified, and the invoice is left as it is.
    Once the app is approved again (or the money refunded at Stripe), an admin retries the event
    ([When an event can't be applied](#when-an-event-cant-be-applied)).
  - **Integration switched off**: its webhook address answers every delivery with `404`, as if it
    didn't exist, and nothing is stored. Stripe treats that as a failed delivery and tries again for
    up to three days (in live mode; less in test mode). Switch it back on within that and the payment
    arrives; after that, resend the event from Stripe's dashboard.

  If no more payments should be taken, also expire the open Checkout Sessions (or deactivate the
  Payment Links) in Stripe.

### 5. Send an invoice

1. Open an invoice and press **Send invoice**. The invoice becomes *Sent* and, a moment later, the
   server writes the payment page's address on it. The open invoice doesn't refresh by itself:
   close it and open it again (or reload the page) to see the address. You send that address to
   your customer yourself, however you like: TaskTo doesn't email it.
2. The customer pays on Stripe's page. TaskTo never sees the card.
3. Stripe tells the server. TaskTo checks the signature, checks the amount and the currency are
   exactly what the link asked, and then marks the invoice **Paid** with the date. The record's
   history shows who did it: the integration, not a person. Here too an invoice that is open on
   your screen shows the change once you open it again.

If a link isn't made, the person who pressed the button sees why, in words ("The amount is above the
…", "The payment provider didn't accept this integration's key"), and retries it from the app's
**Effects** panel once it is fixed. Amounts are exact: more decimals than the currency has, zero, or negative amounts are refused,
and never rounded.

**One payable link per invoice.** An invoice never has two pages that could both be paid. Whenever
an invoice asks for its link again (it was sent again after going back to *Draft*, or its link is
replaced), the server first looks at every link the invoice already has, whatever release, field
or account it was made for: if one can still be paid, is still being made, or its outcome is
unknown, the same link is used again and nothing new is made (a link for another amount fails with a
message instead, until the old one expires). Only when each link is one that Stripe says has expired,
or one that was paid, is a new one made. A payment that arrives is always written to the invoice,
whatever its status was edited to meanwhile: an invoice put back to *Draft* and then paid shows
*Paid*.

**The amount stays while the link may be paid.** While an invoice's link is open, still being made or
its outcome is unknown, its amount and its currency can't change, from the invoice's screen, the
records explorer, the agent, an event's rule or any other action, and no release of the app may
read them otherwise (a field's type changed, say): the customer would pay the old amount for an
invoice that says another. Everything else on the invoice can change. Once Stripe says the link expired (it
tells TaskTo, which needs the public address), change the amount and use **Replace an expired link**:
the new link asks the new amount. A send that failed before it made anything, and is retried after
the amount changed, makes nothing for the old amount: send the invoice again.

**An expired link.** With a public address the payment page is a Stripe Checkout Session, which
Stripe closes after 24 hours. A customer who comes later finds a closed page, and the invoice stays
*Sent*. The invoice offers **Replace an expired link**: it clears the address on the invoice and asks
for the link again. If Stripe says the old page has expired, exactly one new page is made and its
address is written on the invoice; if the old page can still be paid, the same address is put back
and nothing is made. (Reopen the invoice to see the result.) Without a public address the link is a
Stripe Payment Link, which takes one payment and doesn't expire by itself, so it is never replaced
this way.

**A declined card** is not a failure: the customer can try another card on the same page.

### Refunds

TaskTo doesn't refund. You refund in Stripe's dashboard, and Stripe tells TaskTo. A refund of the
**whole** payment marks the invoice *Refunded*. A **partial** refund changes nothing in TaskTo,
because the invoice isn't refunded yet; the refund that completes it does. (The status is the only
thing TaskTo changes; the money moves in Stripe.) Stripe may tell a full refund before the payment
it undoes: the refund then waits, shown as *waiting* in the events panel, for up to 72 hours, and
is applied right after the payment is; if the payment hasn't arrived by then, the refund fails and
the admins are told (see [Applying events](#applying-events) for the exact rule).

### When a payment's outcome is unknown

Sometimes TaskTo asks Stripe for a payment link and doesn't learn whether Stripe made one: the
connection dropped, or Stripe answered with an error after starting the work. Making another link
could leave **two payable links for one invoice**, so TaskTo never does that by guessing. In order:

1. **It looks for the link by itself**, for up to six hours: it asks Stripe whether a link carrying
   its reference exists, and if one does and can still be paid, uses it. Nobody needs to do anything.
   The person who pressed the button sees that the server is still looking.
2. **If six hours pass without an answer**, the action fails with a message that says the outcome is
   unknown, and the admins have a decision to make.
3. **The admin checks Stripe, by the attempt's reference.** The admin list of unresolved payment
   links gives, for each attempt, the reference TaskTo sent with it (the API's list returns it, and
   the integration's settings screen shows it). In Stripe's dashboard, find the object carrying
   **exactly** that reference: a Checkout Session's `client_reference_id` (a server with a public
   address), or a Payment Link's metadata `taskto_ref` (a server without one). Never decide from the
   amount, the time or the product name alone: another invoice, or another attempt of this one, can
   look the same, and a wrong "none" makes a second payable link.
   - **One carries the reference.** Tell the person who pressed the button to retry that payment
     (it is listed, failed, in the app's **Effects** panel). A retry only looks and adopts: if the
     object can still be paid it becomes the invoice's link and its address is written on the
     invoice; if it is a completed Checkout Session or an inactive Payment Link, the retry stops
     with a message that the link was paid or can't be used, and makes nothing (a person reconciles
     it in Stripe).
   - **None carries it, after searching both lists in the integration's account and mode.** The
     admin confirms that no link exists. A confirmation queues **exactly one** new attempt under a
     new reference, and runs the entry again as the person who first pressed the button, with the
     access they have now (if they lost access to the app, it fails and makes nothing). If that
     attempt's outcome is unknown too, the admin decides again. The server refuses the confirmation
     when it saw anything of the attempt at Stripe.
   - **Anything ambiguous** (an object you can't match to the reference, a list you couldn't read
     whole, a mode you aren't sure of): don't confirm. Leave it unresolved; nothing more is made
     while it is.
4. **If the customer paid anyway** while it was undecided, the payment is real money and is applied
   as usual: the invoice becomes *Paid*, and the stuck action ends without making a link.

The list of payments waiting for an admin's decision, and the confirmation, are routes of the API
(the integration's settings screen shows the list and its references too): [the list](api.md#get-apiworkspacesworkspaceintegrationsintegrationpayment-linksunresolved) and
[the confirmation](api.md#confirm-that-no-payment-link-exists). Only an admin can use them, only for
spaces the admin manages (somebody's private space is theirs), and the confirmation is written to the
audit log. The agent has no tool for either.

### When an event can't be applied

Money that arrives is never dropped quietly. An event that can't be applied (the app is offline, its
approval was revoked, the record was deleted, the amount isn't what the link asked) is kept with a
reason, every admin of the workspace gets a notification that says an integration's payment needs an
admin, and nothing is changed in the app. After fixing the cause, an admin retries the event through
[the API](api.md#post-apiworkspacesworkspaceintegrationsintegrationeventseventretry). Only an event in
the *failed* state can be retried; one that was applied or ignored stays as it is. A second payment
of an invoice that is already paid is never applied: it is recorded and shown to the admin, who
refunds it at Stripe.

### What TaskTo never does with your keys

- It never shows a key again, to anyone, after you enter it: not in the screen, the API, a log or an
  error message.
- It never gives a key to an app, a record, a template, the agent, a tool, an MCP client or an agent's
  environment. A person's own agent can read nothing about an account.
- It never lets an app or a model choose where a call goes. Providers are a fixed list in the server,
  each with fixed addresses, and a definition has no place for an address, a header or a key: an app
  only says *what it wants* (a link for this amount) and the server asks the account an admin chose.
- From Stripe's messages it never stores a card number, the payer's email or name, or the body: it
  reads only typed fields (ids, the reference, the amount, when it happened) and keeps a link, the
  provider's id and the amount it asked for. What you type into a record is your own data and is
  stored like any record: the template's *Customer* is free text and can hold an email, and the
  payment page's text sends the invoice's number and customer to Stripe (what an admin approves
  says so).
- It never calls Stripe from a test or from CI: tests run against a fake. You are the one who tries
  it for real, in test mode ([trying it by hand](#trying-an-integration-by-hand)).
- **Backups.** A backup holds the server's key (`server.key`) next to the sealed keys, so a backup
  is as sensitive as the keys themselves: keep it private and encrypted
  ([install.md](install.md#backups)). **After restoring a backup on another machine, rotate your
  keys:** create new ones at Stripe, enter them here, and delete the old. If the server's key isn't
  the one that sealed a key, **Check** says so and you enter it again.

## What exists today

- The **closed registry** of providers, in the server's code ([Providers](#providers)).
- **Integrations**: an admin connects an account, changes it, switches it off and on, and
  removes it, in Workspace admin → Integrations or through the API.
- **Sealed, write-only credentials** ([Secrets](#secrets)).
- **Limits** the admin sets, never an app: the largest amount of one payment and the
  currencies a payment may ask for.
- **Allowed spaces**: which spaces' apps may use an integration. A new integration has none.
- The **webhook route**, `POST /hooks/<public id>`, which verifies a provider's signature and
  keeps the event ([Webhooks and the public URL](#webhooks-and-the-public-url)), and the worker
  that applies what it keeps to the apps' records ([Applying events](#applying-events)).
- The **egress policy** for calls to providers and the **request builder** that pins each
  adapter's hosts ([Egress](#egress)).
- **Audit events** for every change ([audit.md](audit.md)).
- **Integrations that move no money** (kind `files`): an admin configures the workspace's OAuth
  client with a `client_id` and a sealed `client_secret` ([OAuth clients](#oauth-clients)).
  Members can connect their own [Google Drive accounts](#google-drive).

- **Messages** (kind `messages`): a verified delivery of a messaging provider is stored once as
  normalized messages and a worker hands each to the apps connected to the integration
  ([Messages](#messages)). No provider is registered yet and no app is connected to one yet.

- **Slots in an app's definition**, the **contract** the server works out from them and the
  **approval** by an admin of that contract's hash, which a publish and a rollback need
  ([Apps and approval](#apps-and-approval)).

- **Payment links**: the `create_payment_link` effect makes a hosted payment page at Stripe or
  Square and writes its address to the record ([Payment links](#payment-links); Square's adapter
  is described in [Square](#square)).

- **Applying events**: a verified payment event marks the record of its payment link paid (or
  refunded) as the integration, and only as the app's approved contract allows
  ([Applying events](#applying-events)).

- **Reconciliation polling**: a worker that is always on reads the open links at the provider and
  applies what it finds as a webhook's event is applied, which is what marks a record paid on a
  server with no public address ([Reconciliation polling](#reconciliation-polling)).

## Concepts

| Term | Meaning |
|---|---|
| **Provider** | An entry of the registry in Go (`stripe`, `square`): the secrets and settings it needs, its fixed API hosts, the kinds it implements. |
| **Kind** | A closed class of operations an app may use. `files` (a provider whose accounts are people's own, reached by OAuth; nothing an app can use yet) and `payments`: create a payment link, and four normalized events (`payment.succeeded`, `payment.expired`, `payment.failed`, `payment.refunded`). |
| **Integration** | A workspace admin's connection to one provider account: sealed secrets, settings, limits, the spaces that may use it, and a random `public_id` for its webhook address. |
| **Slot** | A name in an app's definition (`payments`) of a kind. It holds no id and no secret; the admin binds it to an integration when approving the app. |
| **Contract** | What the server derives from an app's draft for one slot: what it sends out and which fields the provider's events may write. An admin approves one by its hash. |
| **Approval** | An admin's decision, for one app, slot and contract hash, naming the integration the slot uses. |

An app never names a provider or an integration, and nothing in a definition, an action or
an effect holds a URL, a header, a method, a body, a secret or a limit. The providers are a
closed registry, not data: an operator, an admin or an app can't add one.

## Providers

The registry is the list in `internal/integrations/registry.go`. Each provider says:

- its **kinds**: `payments` for both;
- its **secrets**: Stripe takes an `api_key` (required) and a `webhook_secret`; Square takes
  an `api_key` (required) and a `webhook_secret`. The webhook secret is optional because an
  install without a public URL never receives a webhook (payments are then reconciled by [polling](#reconciliation-polling));
- its **settings**, which are short identifiers or choices, never a URL or free text: Stripe
  has none; Square has `environment` (`sandbox` or `production`) and `location_id`;
- how to **recognise its credentials**: a Stripe secret key starts with `sk_` or `rk_` (a
  restricted key) and `test_` or `live_`, a webhook secret with `whsec_`. A publishable key
  (`pk_`) is refused where a secret one is needed. The check is of the shape only, it never
  asks Stripe, and an error never quotes the value;
- its **mode**, `test` or `live`: read from the Stripe key's prefix and from Square's
  `environment`: Stripe's label can't disagree with its key, and Square's reflects the configured
  environment, not a proof that the stored token belongs to it (nothing asks Square until its
  first call), so replace the token when the environment changes;
- its **API hosts**, constants of the adapter (`api.stripe.com`; Square's production host or
  its sandbox host, by `environment`), and the **API version** it is written against and sends
  with every call (`Stripe-Version`, `Square-Version`);
- how long it **keeps an idempotency key** (`KeyKept`): Stripe documents at least 24 hours, which
  the server relies on for 23; Square publishes no period, so its keys are never relied on: a
  call whose outcome is unknown is never sent again under its key ([Square](#square)).

A new provider is a change of code and tests, never a migration: the `provider` column is
validated in Go.

## Secrets

- Credentials are sealed with the server's key (`internal/serverkey`, AES-256-GCM) with
  associated data that names the workspace, the integration (its row id, which is never
  reused, and its public id) and the secret, so a sealed value copied to another row,
  workspace or name doesn't open.
- They are **write-only**. The API answers `"set"` or `"not set"` for each. A secret is
  replaced by sending a new one and can't be read or removed; to stop using an account,
  switch the integration off or remove it.
- The clear value exists between the request and sealing, and between opening a sealed value
  and a call to the provider. In code it is a `Secret`, which prints as `[redacted]` through
  `fmt`, `slog`, JSON and `%#v`; the one way to the value is `Reveal()`. The audit log records
  that a secret was set or changed, never what it is; errors carry codes, never a value or a
  provider's text; a test greps the logs and every reply for the credentials it used.
- A replaced webhook secret keeps verifying events for a day, so events the provider signed
  before the change took effect there aren't refused. Two integrations never share a webhook
  secret (current or still-valid previous), whatever their workspaces, so a signature opens one
  integration only.
- **Backups.** A backup holds `server.key` next to the sealed values, so a backup is as
  sensitive as the credentials. Restic encrypts it ([install.md](install.md#backups)). After
  restoring to another machine, rotate each credential at its provider and here. If the key
  is not the one that sealed a secret, a [check](#checking-a-connection) says so and the
  admin sets it again.
- Credentials never reach the agent, MCP, a record, a template, a log or an agent's
  environment. No tool or route reads one.

## OAuth clients

Some providers (a file store, a mailbox) can only be reached with OAuth. The admin registers the
workspace's OAuth client for such a provider once, as an integration of a kind that isn't
`payments`. Each person connects their own account to it, so what they see through TaskTo is what
that account may see ([OAuth connections](#oauth-connections)).

- The provider is a registry entry of kind `files` that implements `OAuthProvider`: the two
  addresses of its authorization and token endpoints are constants of the adapter, and each must be
  `https`, with no port or user name, on a host the adapter lists in `Hosts` for the integration's
  settings. A provider that breaks this is refused when an integration of it is created, and when
  settings are changed to a value that moves its hosts; no address is ever a setting.
- The client's id is the setting `client_id` (a short identifier: letters, digits, `.`, `_`, `-`,
  up to 128 characters, never a URL). It isn't secret. The client's secret is the secret
  `client_secret`: sealed like every secret ([Secrets](#secrets)), write-only, `"set"` or
  `"not set"` in every reply.
- An integration that moves no money has no limits. Its row stores a ceiling of 1 and the currency
  `XXX` (ISO 4217's "no currency"), which nothing reads, because `integrations` is the parent of
  too many tables to rebuild; the API leaves both out, and a request that sends either is refused
  (`integration_limit_invalid`).
- A secret's name is checked in Go against the provider's own list (`secretSpec`); the table only
  checks its shape (1 to 40 of `a-z`, `0-9` and `_`, starting with a letter), so a provider can
  have secrets a payments provider doesn't.
- An OAuth client has no webhook address and no webhook secret: its hook address answers `404`
  like an address that doesn't exist, and nothing is stored.
- Every change is audited with the same actions as any integration. The details say only that the
  client secret was set or changed.

## Messages

An integration of the kind `messages` brings what people send to the business (an email, a
WhatsApp or Instagram message) into taskto. It moves no money, so it has no limits and its
view shows none ([OAuth clients](#oauth-clients) explains the placeholder limits the schema
keeps for such an integration). This part is the provider-independent half: the adapters
that read each channel and the apps' side that writes a record come after it.

**The route.** A messages provider implements `MessageReceiver`: the same `VerifyWebhook` as a
payments provider, and `NormalizeMessages`, which turns the verified body into closed, typed
`inbound.Message`s (channel, the provider's message id and thread key, sender address and name,
subject, text, number of attachments, time). The route is the same as for payments
([Webhooks and the public URL](#webhooks-and-the-public-url)): limits before any lookup, the
signature verified over the raw bytes before anything is parsed, one `404` for every refusal
and nothing stored for one. After the signature, each message is checked (UTF-8, lengths in
bytes, the closed channel list, no control characters); one that fails is skipped and counted in
a log line with the integration's id, and a delivery of more than 100 messages is refused with
`webhook_too_large`, so a provider retries it in smaller parts. The accepted messages are
stored in one transaction that also checks again that the integration is still enabled, in the
same mode and with the same webhook secrets as when the signature was verified.

**The queue.** `integration_messages` keeps each message once per integration and provider
message id: a replayed delivery adds no row. The raw body is never stored. The sender's
address and name, the subject and the text are kept only while the message is `pending` or
`running`; when it ends (`applied`, `ignored` or `failed`) they are set to `NULL`, and the
schema refuses a finished row that still has them, so the text lives in the record an app made
from it and nowhere else. What is left of a finished message (ids, state, time, a code) is
deleted 30 days after it arrived, or 90 days when it failed. A message that is still `pending` or
`running` is deleted on that same 90-day window, whether or not the integration is enabled, so a
disabled integration does not keep the sender's address, name, subject or text any longer than a
failed event. One that arrived inside the window waits, and runs when the integration is enabled
again. A replay of a provider's delivery after the row is gone is stored as new, which is why
providers' retry windows are shorter.

**The worker.** `StartMessages` takes at most 100 messages in a pass and then wakes itself, so the
hourly purge always gets its turn. It takes a message with a lease (two minutes), tries it up to five
times with a backoff of 5 seconds doubling to 5 minutes, and ends it `failed` after that. A
worker that lost its lease can't settle the message. Messages of a disabled integration are not
taken: they wait, and run when it is enabled again, unless the retention sweep has already deleted
them. The worker asks `inbound.Targets` for the
apps connected to the integration, for the integration's own workspace only, leaves out those
approved after a mailbox message arrived ([Where reading starts](#where-reading-starts)), and calls
`inbound.Writer` once for each. Every call carries a `Write.Done`, which the writer calls inside
the transaction that makes its record: for every target but the last it only checks that this
try still holds the message's lease, and for the last it also ends the message. Each `Done`
rejects only its own transaction: a target that lost the lease, or whose integration was removed,
writes nothing, but a record an earlier target had already committed stays. A retry then calls
the earlier targets again with the same `MessageID`, which a writer uses as its idempotency key.
A message that no app takes ends `ignored` with `integration_message_no_app`, and one that
every app refuses (`inbound.ErrRefused`) ends `ignored` with `integration_message_refused`.
One that cannot be stored because the storage quota has no room for it ends `failed` at once with
`integration_message_app_full`, and the workspace's admins are told with the same notification
a payment that needs an admin uses. The apps service is the `Targets` and the `Writer`
([Messages into records](#messages-into-records)).

**What is not logged.** A log line of this path carries ids and counts only: never a message's
address, name, subject or text.

## Messages into records

An app declares a slot of kind `messages` and, on `message.received`, which of its fields each
part of a message fills (`channel`, `from_address`, `from_name`, `subject`, `body`, `thread_key`,
`received_at`, `occurred_at`, `attachment_count`) or a literal, the same `{"from"}` / `{"value"}`
shape payments use. The inbound handler has no `only_if`. Each incoming message becomes a
record. A string that holds `body` may be shorter than a message; the contract's `truncates`
lists that field and the length kept, and the text is cut on a character boundary when the
record is written. The live contract's operation is `receive`.

An admin approves that contract and binds it to a messages integration, the same approval a
payments slot has. `MessageTargets` then lists the apps of that integration's workspace whose
live release still has the approval and can use the integration (the app is published and
online, the integration is on and allowed in the app's space). The check runs again inside the
write. Revoking the approval, switching the integration off, archiving the app or removing its
space stops new records at once. Records already written stay. An app that moves to another
space loses the approval, so its messages stop too.

Each message becomes one new record, written by the integration (`created_system` and the
history's `actor_system` are `integration:<id>`, and `created_by` stays empty). The same
provider message id for the same app and integration writes nothing the second time; the first
record is the one returned. What was received (`channel`, and `reply_to`, the sender's address)
is kept on `app_message_receipts` beside the record, and that row is deleted with the record
when the retention sweep removes it. A person editing the record's address does not change
`reply_to`. The insert uses the collection's checks and the app's row and size limits. A full
app fails the message as above.

In a shared space a record with no creator is read only by roles that read every record of the
app (a reader, a data manager, and a builder or publisher). The role that reads only its own
records does not see it. The contract summary says so. Another member of the workspace still
cannot read an app in someone else's private space.

### Replying: the `send_message` effect

A draft may declare a `send_message` effect for a messages slot. Its `to_field` and
`channel_field` must be populated by that slot from `from_address` and `channel`, and
its `text_field` must be a string with a `max_length` of at most 4096. The optional
`sent_at_field` names a date or timestamp string field (no handler of the slot may set it: only the
send's completion writes it), and `when` is an ordinary
condition. The text sent is the one in `text_field` when the action ran, kept in the queued entry, so a later
edit of the record does not change what goes out. The effect has no literal text, URL or address: the recipient is the address
the integration itself wrote. The approval contract records these fields and the action,
and the admin's approval screen says what is sent, how long it may be, to whom and when.

**What is supported.** Three channels. WhatsApp replies to a phone number or to a business-scoped user ID, through an integration of the
`meta` provider that has an access token, the WhatsApp phone number ID and the pinned
Graph version. Instagram replies to the account a direct message came from, through an
integration of the `meta` provider that has an access token, the Instagram account ID, the
pinned Graph version; with a WhatsApp phone number ID as well, an `instagram_access_token` ([Instagram replies](#instagram-replies)).
Email replies to the address a message arrived from, through a mailbox
integration (`email_imap`) with complete outgoing settings ([Email replies](#email-replies-outgoing-mail-of-a-mailbox)).
An integration reports only its own channels: a mailbox never reports WhatsApp and a Meta
integration never reports email. A Meta integration with a WhatsApp phone number ID reports WhatsApp, and Instagram too when it
has an Instagram account ID and a readable `instagram_access_token`; WhatsApp is always listed first. Without that token an Instagram record on it is refused with its own code
(`integration_instagram_reply_unsupported`) before anything leaves the server, the reservation is released, and the same
entry can be tried again once the token is set.

**Which channels an approval allows.** When an integration reports more than one channel, a reply goes out only on a channel the
app's contract names. A channel field that is a choice names them in its options (which are part of the approved contract, so
publishing or rolling back an app whose choice leaves one out is refused with `app_reply_channel_unavailable`). A channel field that
accepts any text is how releases approved before this existed are written: it keeps its replies on the first reported channel,
WhatsApp, and a record of another channel is refused with `integration_message_refused`, nothing sent and the reservation
released. The sender applies this to the credentials it reads for that very send, the ones that choose the host and the
token, so a channel the integration gains while the reply waits (a token set a moment earlier, or a WhatsApp number added
to an Instagram-only integration) is not used by a release that accepts any text. To reply on both, an app declares the field as a choice that lists both channels and is approved again; the
approval screen lists the channels the field names.

**Business-scoped contacts.** A WhatsApp contact whose message carried no phone number is known by the
business-scoped user ID in the message's `from_user_id`, kept as the record's address `bsuid:<id>`. The reply
is sent as Meta documents it (the Cloud API's send guide and its business-scoped user IDs page): the ID goes in the
request's `recipient` field and `to` is left out. The ID must have Meta's form, two capital letters, a period and up
to 128 letters or digits (a parent ID has `ENT.` after the period), and is sent whole; anything else is refused as
`integration_message_refused` before any request, as are empty or oversized text and a missing phone number ID, whichever form the recipient has. The inbound webhook accepts an ID up to 160 characters, so a documented ID with the longest suffix is received as well as sent. Meta scopes the ID to a business portfolio, so a number of another
portfolio can't reach it, and answers 131062 when it doesn't accept the ID for the message: on a 4xx that ends the
entry as `integration_business_scoped_reply_unsupported`, definite, and on a phone-number send 131062 is not
read. The recipient is still the receipt's address only.

**Where it is checked.**

- Publishing, and rolling back to a release, with a `send_message` effect is refused
  (`409 app_reply_channel_unavailable`) unless the slot's approved integration can reply
  now on a supported channel, on top of the approval itself: for a mailbox that is complete
  outgoing settings and an app password the server can open, in the app's workspace and
  space (the same test the send uses, so a mailbox the send would refuse is never accepted);
  and the effect's `channel_field`, when it is a choice, must hold the channel the
  integration replies on, because otherwise no record of that channel could arrive. An app
  without the effect never asks. The answer is a snapshot taken at publish: the send
  reads the integration again when it runs.
- The action's transaction pins the space, the approved contract, the bound integration
  and the exact effect into the queued entry. The reply check reads the destination from
  the original inbound receipt, requires the record's address and channel to match it,
  refuses ambiguous matches and rechecks the condition of the effect in the approved live
  action. A person who edits the record's address changes nothing: the message goes to
  the receipt's address or nowhere (`integration_message_refused`).
- The worker reserves the effect in the durable send ledger in the same transaction as the
  grant check, before it calls the sender. A replay returns the recorded outcome
  without sending again or re-evaluating the condition. A reply can be sent only through
  the integration's allowed spaces, in its own workspace.

**What happens after.** After a recorded success, a separate completion step rechecks the
grant, binding, access and receipt in the record's write transaction and writes only the
approved `sent_at` field as the integration (`integration:<id>`, action `message.sent`),
using the persisted attempt's end time (or its UTC date for a date field). A replay
adds no history, and an older success cannot overwrite a newer completed write to the
same record and field. A refused or failed completion leaves the durable send outcome
intact, and the worker grants bounded extra attempts to finish a recorded success
without calling the provider again. If an expired lease leaves an unknown outcome and the
original send later records success, the outbox resumes completion for that same effect.

**Delivery is at most once.** Meta has no idempotency key. A transport failure, an
unreadable answer or a response that does not prove an outcome leaves the entry failed with
`integration_outcome_unknown`, and the ledger keeps it uncertain: neither the worker nor a
manual retry of the entry sends it again. The person who ran the action checks the chat (on email, the customer: the mailbox's Sent folder may not show a reply that was delivered, and the server does not make the Sent copy after an unknown outcome) and, only if sure the reply did not arrive, changes the reply text a little and runs **Send reply** again,
which is a new action and a new send (the same text again changes nothing, so it queues
nothing). A failed entry whose send ended, unknown or refused, is not offered a retry, and
retrying it is refused (`409 app_effect_not_retryable`): it could only repeat the outcome. So a reply can be lost, and after that manual step it can reach the customer twice;
it is never sent twice without a person's decision. A sender may mark a failure definite
only when it knows no message was sent (a refusal before the request, `190` for an access
token Meta did not accept, `131047` for a closed window). The worker reads the approval, the space, the actor's access and the record again after it has written the reservation and before the request leaves, and sends the text of that last read. If that read refuses (a revoked approval, a lost space), the reservation is released: no request left, the entry ends with the refusal's code and can be retried; if the actor's account is disabled, the entry waits like other queued work. A revocation in the moments between that read and the request leaving can't be stopped, because the request can't wait inside a database transaction: the request can still go out, and if the provider accepts it, the entry ends `integration_unavailable` when it is completed.

**The 24-hour window.** Meta delivers free-form text only within 24 hours of the customer's
last message. Outside it Meta answers error 131047. Only when that answer comes with a 4xx status is it read as
a closed window: the entry then fails for good with its own code, `integration_message_window_closed`, the ledger
records a definite failure, the entry is not offered a retry, and taskto doesn't send approved templates yet. The same
error with a 5xx status, or inside a 200, is not read as a closed window and leaves the outcome unknown
(`integration_outcome_unknown`). If the process stops after the ledger records the failure and before the entry is
updated, the entry is finished from the ledger as `integration_message_refused`, because the ledger keeps no code.

The text, the recipient and the provider's answer are never written to logs, the audit log
or an entry's error: an entry carries a code only. The app's own `sent_at` field is the only
record of the send; the provider's message id stays in the send ledger.

## OAuth connections

### Gmail and Google Calendar

Create a separate integration for each service in **Outside services**. Select
`google_gmail` or `google_calendar` and use the workspace's own OAuth web client
with the callback below. Both start switched off. An admin chooses spaces and
switches each integration on. In **Settings → Cloud files**, each member can
connect, check and disconnect each account independently. Disconnect deletes local tokens.
Revoking the Google app at Google can affect other services using that client.
Managed sign-in is available only for Drive. These connections grant no file tools.
The built-in agent reads messages and events only in a private chat whose owner turned
that on for it ([agent-safety.md](agent-safety.md#mail-and-calendar)).

Each custom Google request asks for `openid`, `email` and exactly one read scope.
The [Gmail](https://developers.google.com/workspace/gmail/api/auth/scopes) scope
`gmail.readonly` and Drive's `drive.readonly` are restricted.
[Calendar](https://developers.google.com/workspace/calendar/api/auth) uses the
sensitive `calendar.readonly` scope. Check Data Access in the Cloud console.
Google's [internal-use exception](https://developers.google.com/identity/protocols/oauth2/production-readiness/restricted-scope-verification)
requires an organization-owned project, an Internal audience and use only within
that Workspace or Cloud Identity organization. Organization approval may still
apply. A hosted domain setting alone does not qualify.

The server checks explicit grants at exchange and refresh, accepting Google's
userinfo email alias. A missing scope field means the requested set at exchange
and the previously recorded grant at refresh. An explicit empty, narrower or
wider set fails. A refused refresh requires reconnecting.

### Google Drive

Configure an HTTPS public URL. Create a Google OAuth web client with `<public-url>/oauth/callback` as an authorized redirect
URI. In the workspace's integrations, select `google_drive`, enter the client ID and secret,
and allow the spaces where members may connect. An optional `hosted_domain` restricts connections
to a Google Workspace domain. TaskTo verifies that domain against the connected Google account.

TaskTo requests read-only access to Drive and a verified Google account identity. Drive read-only
is a restricted Google scope. Use an Internal OAuth app for a Google Workspace organization.
External production clients may need Google's verification and assessment. Testing mode is
limited to named test users, and Google normally expires their refresh tokens after seven days.

A member's browser starts the connection through the connect API. After Google redirects back,
the member confirms the connection on TaskTo. The confirmation uses PKCE and single-use state
tied to the browser session. TaskTo refuses grants that exceed the requested scopes. Client
changes or loss of access before saving cancel the connection attempt. If Google already
granted access, TaskTo discards the unsaved credentials. The grant can remain in the person's
Google Account, where the person can remove it.

Members connect and reconnect their own accounts under Settings → Connections. Files links there
when a connection is missing or expired. Connection status is only available to the signed-in
member for an integration allowed in a space they can read.

#### Manual Google Drive smoke test

Use a test Google account and a separately configured OAuth client; never put credentials in CI.
Allow the integration in a readable space, then open Settings → Connections and connect the account.
Confirm the Google consent and TaskTo confirmation screens, return to Settings, and check that the
connection is shown as connected. Open Files, browse a folder, search, preview a document and send
it to a conversation. Sign in as a second member and verify that the first member's connection and
files are not available. Revoke the test grant in Google, exercise Files until renewal fails, and
verify that Settings offers reconnect. Reconnect and confirm browsing works again.

A person's connection to an OAuth integration is theirs alone: it is a row of
`integration_connections` (the integration, the person, the provider's id of the account, the
label they read, the scopes, a state of `active` or `refresh_failed`) and a row of
`integration_connection_tokens` (one sealed value).

- The tokens (access, refresh, type) are one JSON value sealed with the server key under data
  that names the workspace, the integration (its row id and public id), the person, the
  connection and the word `tokens`. A value copied to another person's or another connection's
  row, or to another workspace or integration, doesn't open. No route returns a token, an
  administrator included; the admin's reply holds no connection.
- `Service.TokenFor(ctx, workspace, integration, user)` is the only way in Go to a person's token.
  It answers (as `integration_connection_not_found`, `404`, for everything below) only for the
  person whose connection it is, in the workspace and for the integration it was made for: another
  person, an administrator who isn't that person, another integration, another workspace, a person
  who is no longer a member, a disabled account and a disabled integration get nothing.
- The returned `oauth2.TokenSource` renews an access token that ends within thirty seconds, one at
  a time per connection (a wait ends with the caller's context), at the provider's token address
  through the egress policy, with the workspace's client. The renewed tokens replace the old ones
  only if the connection is still the very one that was renewed: a connection that was removed,
  made again or ended while the provider answered is never overwritten. A renewal the caller
  gave up on after the provider answered is still stored, because the provider may have replaced
  the refresh token. `invalid_grant` marks the connection `refresh_failed` and answers
  `integration_connection_expired` (`409`) from then on, with no further call to the provider,
  until the person connects again; any other failure of the provider is `502`
  (`integration_provider_refused` or `integration_provider_unreachable`) and leaves the
  connection as it was. An error never carries a token, the client secret or what the provider
  said.
- A file source that answers `401` to a file request (Google Drive or Microsoft Graph refusing the
  access token itself, never Microsoft's signed download link, which carries no token) doesn't end
  the connection at once, since the refresh token may still be good (a clock that drifted, a
  token that ran out during a long read). The request takes the connection's lock: if the stored
  token is still the refused one, it renews it once (a managed connection through the broker);
  if another request or a reconnect has already replaced it, it uses that one, so requests
  refused at the same time renew once between them. It then tries the call once more. Only a
  second `401`, or a refused renewal, ends the connection (`refresh_failed`, and
  `integration_connection_expired`, `409`, from then on, on the Files routes and the agent's
  file tools alike, with nothing served), and a request renews at most once. Only the very
  token that was refused is ended: a connection made again while the request ran is kept, and
  that request answers `files_not_connected`. A `403` (a file unshared, or Drive's per-user rate
  limit), a `404` (a file deleted), a `429`, a `5xx`, a body cut short or a page that isn't whole
  JSON end only that request (`integration_provider_refused`, or `files_item_not_found` for a
  `404`): no part of what arrived is served, nothing is kept to serve instead, and the
  connection stays as it was.
- A connection ends with what made it possible: the person's account deletion (the purge deletes
  the user, which deletes the rows), leaving the workspace (a trigger, whatever code ends the
  membership), the integration's removal, and the admin's change of the client: a new client id, a
  new client secret, or settings that move the provider's hosts end every person's connection to
  that integration, in the same transaction, because a token belongs to the client that asked for
  it. The `integration_updated` event says how many (`connections_removed`), never whose.

### Refreshing a managed Google connection

A connection made through the TaskTo broker rather than the workspace's own OAuth client is
sealed on the instance with a `managed` mark. The instance holds the person's refresh token,
and only the broker holds the shared Google client secret, so the instance never renews a
managed connection at Google itself. The instance refreshes through a broker only when the
operator named one ([managed Google sign-in](#managed-google-sign-in)); without one, or when
the connection was made through a different broker than the one now named, a managed
connection that ends is `integration_connection_expired` (and the connection status says
`reconnect`) and the person connects again, as before. A managed connection is sealed with the
address of the broker that issued it, and its refresh token is sent to that broker only.

- The instance calls the broker's `POST /refresh` with `{"refresh_token": "…"}` over HTTPS, on
  the egress client with no redirects, the reply bounded to 32 KiB. The refresh token is the
  only credential of the call: the broker and the instance share no other secret, the same as
  for the consent handoff, whose result is gated by the one-time `poll` value alone.
- The broker keeps nothing of the request. It exchanges the token at Google's pinned token
  address with its client secret, answers with the access token, the refresh token (the one it
  was given when Google sends no new one), the token type, the absolute expiry and the granted
  scopes, and writes no log of any of it. The request is `application/json`, at most 40 KiB
  (a token is at most 16 KiB of visible ASCII, which the instance sends with only quotes and
  backslashes escaped), with no query and no unknown field; anything else is a plain
  `400 invalid request`, and a broker whose provider cannot refresh answers `404`. A grant
  Google refuses is `400` with `{"error":"invalid_grant"}`; every other failure is a bare
  `502`, `503` or `429` with a fixed word, never a word of what Google said.
- The broker limits the route: 60 requests a minute per client address (an IPv6 address counts
  as its /64) and 1200 in all, `429` with `Retry-After` past that, and at most 16 calls
  to Google at a time (4 from one address, shared with the consent callback), `503` past that.
  The client address is the socket's peer unless the peer is a proxy the operator listed in the
  broker's `-trusted-proxies` (empty by default), whose `X-Forwarded-For` is then believed; a
  forwarded header from anyone else is ignored. Behind a proxy that is not listed, every
  request has the proxy's address and all of them share the one 60-a-minute bucket of that
  address. Why that is the default, and how the broker is run, is in
  [the OAuth broker](oauth-broker.md).
- On the instance the renewal is the custom connection's, one at a time per connection, with
  the same compare-and-swap: the new tokens replace the old only if the connection is still the
  very one that was renewed. The renewed token keeps the `managed` mark and the connection's
  scopes, keeps the old refresh token when none comes back, and is refused (`502`, nothing
  stored) if its expiry is not in the future or is more than a year away.
- Only a refused grant marks the connection `refresh_failed`, so the person is asked to connect
  again. A broker that is down, over its limit or answering badly is
  `integration_provider_unreachable` (`502`), leaves the connection as it was, and the next use
  tries again.
- A refresh is not an audit event. Apart from the broker's own success answer to the instance,
  which carries the tokens, neither token is ever in a reply, a log or an error: the instance's
  own routes answer only with the fixed error codes, and the sealed credential is never
  returned.
- The instance saves a renewal, or marks a connection for reconnect, only while the
  connection, its integration (enabled), the person's account and their membership are still
  as they were when the broker was called: the write itself checks them, so a change made
  during the call is never overwritten.
- A stored refresh token the instance cannot send (not visible ASCII, or over 16 KiB) is not a
  refused grant: it is `integration_provider_unreachable`, and the connection stays active.
  The consent handoff refuses such tokens before they are stored.

### Managed Google sign-in

Off by default. When the operator sets `managed_oauth_url` (`-managed-oauth-url`,
`TASKTO_MANAGED_OAUTH_URL`: the `https` origin of a TaskTo broker, see
[the OAuth broker](oauth-broker.md)), a member can connect their own Google Drive by signing in to
Google, without using the workspace's OAuth client. An admin still creates the Google Drive integration and allows it in a space; with the setting on, creating it needs no client ID and secret (leave both empty, and give no domain restriction), and the integration then offers only managed sign-in. An integration with its own client offers only that client in Settings → Connections. Without the setting the two routes below do not
exist and nothing else changes: members connect only through the workspace's own client. The
broker's calls go through the integration egress policy (`public` by default) and follow no
redirect, and carry the server's credential for the broker (below): the broker answers only
instances whose operator it issued one to.

The credential (`<instance id>.<secret>`, issued by hand by the broker's operator, [see the
broker](oauth-broker.md#instance-credentials)) is set by this server's operator through
`PUT …/managed-oauth/credential` ([the API](api.md#managed-sign-in-credential)). It is stored once for the
server, sealed with the server key and bound to the broker address it was set for, so changing `managed_oauth_url`
leaves it "not set" and it is never sent to another address. Without a credential, or when the broker refuses it,
a start or a confirmation is `409 integration_managed_credential` and a renewal of a connection is "unreachable":
the connection and its sealed tokens stay as they were, and it renews once the credential is fixed.

- `POST /api/workspaces/{workspace}/integrations/{integration}/managed-connect` starts a
  handoff for the signed-in member and answers `{"handoff", "url"}`: `url` is Google's consent
  address, which the member opens in their own browser. `handoff` is a random value of the
  instance's own; the broker's secret `poll` value never leaves the instance.
- After consenting, the member returns to the TaskTo tab and confirms:
  `POST …/managed-connect/{handoff}/finish`. `202 {"state":"pending"}` means Google has not
  finished (confirm again); `200 {"state":"connected"}` means the connection is saved. Nothing
  is saved before this confirmation.
- Both routes need a browser session of a member of the workspace (an access token is refused,
  `403 token_refused`), the integration to be Google Drive, enabled and allowed in a space the
  member can read, and the usual cross-site protection of `POST`s under `/api`. They act only
  on the caller's own connection. A handoff belongs to one workspace, integration, person and
  login: no one else, and no other login of the same person, can finish it.
- A member has one handoff per integration: a new start replaces the earlier one, and a start
  while the earlier is being polled or started is `429 integration_oauth_state`. A member may
  start six handoffs in ten minutes (a start the broker could not make does not count). A start that is refused leaves the earlier handoff usable.
- The instance checks the session, the membership, the space access and the integration again
  before it asks the broker and again in the transaction that saves the connection, together
  with a record of the integration as it was at the start. The connection and its
  `integration_connection_created` audit event are written in one transaction, by the
  member; a pending, refused, expired or failed confirmation writes neither.
- An integration that limits accounts to a domain (`hosted_domain`) refuses managed sign-in with
  `409 integration_managed_unavailable`, at the start and at the confirmation, because the
  broker cannot check the account's domain. Use the workspace's own client there.
- The broker's answers become fixed codes with no provider text: an expired or unknown handoff
  `integration_oauth_state`, a refused authorization `integration_oauth_refused`, a broker that
  cannot be reached or answers badly `integration_provider_unreachable`. A confirmation that
  fails ends the handoff; the member starts again. A request refused because another confirmation is in progress, or because the handoff is not the caller's, changes nothing. A consent address that contains the
  broker's `poll` value is refused.
- Known limits: the handoff lives in the server's memory, so a restart before the confirmation
  loses it (and the broker's one-time result expires there); the instance saves the account as
  `managed`, and the account's email, read from Google Drive with the new access token (one call, at most
  4 KiB, shown only to that member in Settings → Connections), is saved as the connection's label; when
  Google does not answer or gives something that is not an address, the connection is saved with no
  label. The member opens the consent address themselves and in their own browser, and confirms before
  anything is saved, so the account is shown only afterwards; "Use another Google account" starts again; Settings → Connections offers "Sign in with Google" from the last status reply it read
  (`managed_available`); the start route itself checks the integration again but accepts an
  integration that has its own client, so a member who calls it directly, or whose status was read
  before an admin added a client, can still connect through the broker, for their own account only. The
  status reply is read in two steps (the integration, then the caller's connection), so a client
  rotation that lands between them can pair the earlier connection's account with the earlier
  flags, never another member's; a custom-client attempt and a managed one
  for the same connection do not see each other, and the later one to finish replaces the
  earlier connection.

## Who may do what

- Every route that manages integrations is **admin only** and **session only**. An access
  token, and so MCP, is refused. The routes are all under the workspace of the request; an
  integration of another workspace is `404`. Settings are the workspace's, not the server's,
  so an admin of any workspace manages that workspace's integrations: there are no operator
  routes.
- An admin may allow their own private space and the workspace's shared spaces, whether or not
  they are a member of them. Another person's private space, or another workspace's, is `404`
  and nothing changes: the admin never needs to read it, and no reply shows it: an integration
  lists only the allowed spaces the caller manages, and counts the others. A change of the
  list changes only the caller's own subset, so one admin can't take away another's private
  space. The database refuses an allowance across workspaces, on insert and on update.
- A space an app's approval allowed (the admin ticked "allow the space" when approving) is the
  approval's: it is marked in the integration's settings and goes with the approval. Saving the
  settings' list never makes it the admin's; only naming it in `keep`, which the settings offer
  as "Keep after the approval ends", does, and that is an audit event of its own.
- Anyone who can read a space sees which integrations are allowed there, with a name, kind and
  status. No secret, no webhook address, no limit, no provider.
- The name, provider and workspace of an integration, and its `public_id`, never change (the
  database refuses it).

## Limits

The admin sets, on the integration, the largest amount of one payment (a whole number of the
currency's smallest unit, up to a trillion) and 1 to 20 currencies from the server's closed list.
The list has each currency's number of decimals in the provider's API, which is how a payment's
amount is converted exactly, never rounded. That is Stripe's unit, which isn't always ISO 4217's:
COP, HUF and IDR have two decimals, and ISK is written with two that are always `00` (5 ISK is
500), so an ISK amount must be whole (`currency.WholeUnitsOnly`, which `currency.Minor` enforces: a preview refuses what the run would). These limits are not in a definition and no app can raise them.

## Gates

An integration is **usable** in a space when it exists in the workspace, isn't switched off and
the space is allowed. `Service.Usable` is that question, and the code that calls a provider for
an app asks it at every call, so switching an integration off or removing a space stops the
app at once. Removing an integration is refused while an approval of an app names it.

## Apps and approval

Data an app reads from the server beyond its own records follows the same rule, with approvals of
its own: [data-sources.md](data-sources.md).

An app declares what it uses of an outside service in the `integrations` block of its definition
([api.md](api.md#integrations-of-an-app)), strictly checked when it is saved: a slot of a kind, the
effect that asks for a payment link, and for each event of the kind the fields it may set, with a
literal or one of a closed list of values the server takes from the verified event. The definition
has no place for a URL, a redirect, a header, a secret, a provider, an integration id or a limit;
those are the admin's, on the integration.

**The contract** is computed by the server from the draft, never sent by a client: the kind, the
operations the app asks for, the record fields it sends out (names only), the currencies, the events
it handles, for each field the integration may write the literals and sources it may write, and the
rules that gate them, for each payment link the action that asks and what it does (insert, update
or delete: it decides who may trigger it), its amount, its currency, its `when` and whether its
description names the record's id, and the constraints of every field the integration reads, writes
or is gated by (type, whether it is required, length, bounds, options, a barcode's format, whether a
captured value may be replaced, an attachment's limits, and its calculation), and the fields those depend on through a
`required_when` or a calculation, followed all the way, so an amount that is calculated another way needs a new approval. It has no wording, so a
changed description that names the same fields needs no new approval; sending another field or the
record's id, writing another field or value, writing a value in another event, asking in another
currency or from another action, changing what the action does, loosening a field's constraints
(a higher maximum, another option, no barcode format), dropping a `when`, or loosening a rule does. Its
SHA-256 is the contract's **hash**.

**Approval is by hash, through a queue.**

1. The person who may publish the app reads the slot's contract and **requests** its approval,
   naming the hash they read; the request is refused if the slot's contract hash has changed since.
2. A workspace admin sees the queue: the app's and its space's names, who asked and the
   contract. Nothing of the app or its records is in it, which is why an app in another person's
   private space, which an admin can't open, is approved the same way.
3. The admin **approves**, choosing an integration of the workspace of the right kind that is switched
   on, or **rejects**. Approving may also allow the app's space for the integration when the admin
   says so: the space is the one the request is in, which an admin can't otherwise allow when it is
   another person's private space. Approving a request is how they consent to that app using the
   integration there. The space stays allowed while an approval needs it: revoking the last approval
   that allowed it takes it back (as does the app's moving or deletion), while a space an admin
   allowed in the integration's settings stays.
   A contract asked for again after a rejection or a revocation is a new request, with its own id and
   its own place in the queue; the old one keeps its decision.
4. **Publish and rollback refuse** (`app_integration_unapproved`) a release with a slot whose contract
   has no approval whose integration is still switched on and allowed in the space. The check runs
   under the write lock, next to the check of the effects' targets. A rollback is checked for the
   release it returns to.
5. The code that uses an integration for an app asks again each time (`Service.Binding`): the app is
   online, its live release declares the slot, that release's contract is approved, the integration is
   on and the space allowed. An admin who **revokes** an approval, switches the integration off or
   removes the space stops the app's use of the integration at once; the app stays online.

An approval is for the next draft as much as the live release: the live release's stays approved
while the draft's is decided. In a one-person install the publisher is the admin: requesting,
approving and publishing are the same person's three calls, which the web app offers as one
"approve and publish" step.

**In the web app.**

- **The app builder's publish panel** has an "Outside services" part when the draft declares a slot:
  each slot with what the app asks of it in plain words (the contract: the fields it sends out, the
  payment links it asks for, what action triggers each and when, the text they send out, what each
  event the service reports may write to a record, and what each field involved may hold: its type,
  whether it may be left empty, its limits and options, never the app's own wording), where its
  approval stands (not asked for yet, waiting for an admin, approved,
  turned down, revoked, or approved but not usable now because the integration was switched off or the
  space taken away) and, for someone who may publish the app, a button to ask for the approval. The
  slots are the draft's, which the agent writes: to change what an app asks, ask the agent in the
  conversation. Publishing is not offered while a slot has no usable approval; the server refuses it
  all the same (`app_integration_unapproved`).
- **An admin who may publish the app** has no separate request: the panel offers "Approve and publish",
  a dialog with the same words, a choice of the workspace's integrations of the kind that are switched
  on, a line that says that continuing approves exactly what is listed and publishes it (and, when the
  integration isn't allowed in the space yet, that approving allows it there while an approval needs
  it), and then the request, the approval and the publish as three calls in that order. A request that
  already waits is approved as it is, never asked for twice; a contract that was turned down or revoked
  is asked for anew, and it is the new request's id that is approved. A step the server refuses (a
  request decided meanwhile) reads the slots again, so a retry starts from what the server holds.
- **Workspace admin → Outside services** is one entry in the admin navigation, with a row of three
  pages under its title: **Services** (the integrations), **App requests** and **Service activity**.
  Each page keeps its own address (`/admin/integrations`, `/admin/integration-approvals`,
  `/admin/integration-events`), so every link, bookmark and notification that names one still opens
  it, and the entry stays current on all three. Every page stays in the settings search and the
  command palette.
- **Workspace admin → Outside services → App requests** (admins only: the tab isn't listed for anyone else, and the server
  refuses its routes) is the queue: Waiting, Approved, Turned down and Revoked, each request with the
  app and space (shown as **Personal** for a personal space), who asked and when, and, in
  a dialog, the contract in the same words. An admin can approve a waiting request with an integration
  or confirm turning it down. Revoking a live release's approval stops the release from using the
  integration at once. The confirmation says whether the release uses the approval and whether
  revoking it also removes the space's grant. If someone else decides a request first, the dialog
  closes and the queue explains what happened and reloads. To keep a space's grant after its approval
  ends, use the integration's own spaces dialog (Workspace admin →
  Integrations, "Keep … after the approval ends"), which the queue points to and doesn't repeat. The
  admin reads no app and no record: the screen has only what the requester submitted.
- **Workspace admin → Outside services → Service activity** (admins only, like the queue) is what became of an integration's
  provider events ([applying events](#applying-events)): for the integration chosen, its events newest
  first, filtered by state (failed, ignored, applied, waiting), each with its kind, amount, time, mode
  and state, and the reason an ignored or failed one wasn't applied, in the words of its code; a second
  payment and an amount that doesn't match are named so. A failed event has a Retry button, which calls
  the retry route and shows the server's refusal under the event (an event that is no longer failed
  reads the list again). An event holds no record, app or space, so none is shown. Above them, **Payment
  links to check** lists the unresolved payment links of the spaces the admin manages
  (`payment-links/unresolved`): each with its amount, record, app, space and the time its outcome became
  unknown, what to look for in the Stripe account (in the account and mode the link was first asked in:
  `client_reference_id` on a Checkout Session, `metadata[taskto_ref]` on a Payment Link, the reference
  of every attempt, which the screen lists under each payment: each attempt's reference in a read-only
  monospace field with a copy button, the field to search for that kind of object, any object seen (and
  whether it was checked against the payment), the account and mode it was made under and when it was
  first sent, so the admin searches by reference and falls back to amount and time only where the
  provider can't be searched by it; a link that is found is left alone and the person who ran the action retries it, not the payer), and, once
  the wait ended, a "Confirm no link exists" button behind a confirmation that says it queues one more
  attempt, which may adopt a link that exists or fail, and plainly that if a link does exist the payer
  ends up with two and could pay twice. A lookup that stopped for another reason (the integration's
  account changed) is "Lookup stopped", with the reason in words and no button. Cancelling sends
  nothing. A retry the server refuses because the event isn't failed any more stays said in the events
  section after the list is read again. The screen asks only for the one integration's events
  and links, the workspace's spaces' names and the provider registry.
- **The builder's preview** says what a payment link would ask for from the sample record ("Create a
  payment link", simulated, the sum in the currency) and calls no service, opens no secret and needs
  no approval.

**What the agent can do.** The read-only tool `list_integrations`
([agent-tools.md](agent-tools.md#the-tools)) lists the integrations allowed in a space (name, kind and
status: never an id, a provider, a key, a limit or another space) and, for an app the user may design or
publish, the slots its draft declares with the status of their approval. The agent writes the
declaration into a draft like any other JSON; it can't request, approve, bind or read anything about an
account.

**Copies carry nothing.** Approvals belong to an app, not to a definition. A duplicate and an
installed template have the slots and no approval, and can't be published until their own contract
is approved, so a template works with whichever integration the admin binds. Moving an app to
another space deletes its approvals, as it drops its roles: they were given for the old space.
Records, and in later changes payments and events, are never copied.

## Checking a connection

`POST …/check` looks at what the server holds: the provider's required secrets are set and
open with the server's key, and the settings are the provider's. It also says when another
integration's webhook secret was found shared with another (`integration_webhook_secret_shared`,
which names neither the integration nor its workspace; the other holder may have changed theirs
since): such a secret verifies no delivery and must be replaced. It does
**not** call the provider yet (`remote` is `false` in the answer). It answers `200` with `ok`, or
with a code, and never with a provider's reply. The one harmless call that proves the credentials work
comes with the first change that calls a provider.

## Egress

Calls to providers go through their own egress policy, `-integration-egress` /
`TASKTO_INTEGRATION_EGRESS`, **`public` by default**: the address of every connection is
checked after name resolution, so loopback, private, link-local and metadata addresses are
refused, and a redirect is an answer, never followed. An empty flag or file entry is `public` too (an empty
environment variable is not set, so the file's value stays), and a value that can't be parsed
stops the server at start: nothing falls back to a wider policy.

Besides, every adapter has constant API hosts, and the **request builder** (`Client`) refuses
any URL whose host the adapter doesn't own (a look-alike, a sibling, a port, a plain `http`
URL, an address, credentials in the URL, an empty port, a host with any non-ASCII character
such as a look-alike whose Unicode case mapping equals an adapter's host) before the dialer is reached. Only the Go server
calls providers; the agent runtime never does. Tests reach a fake provider through a
constructor option that no setting can set.

The policy never lists provider names: a listed name is trusted wherever it resolves, which
would switch the address check off. `any` is there for a trusted network, and a server that
reaches the internet only through a mandatory proxy needs it, since a restricted policy
ignores the environment's proxy.

## Payment links

An app's action may declare a `create_payment_link` effect that names a slot of kind `payments`
([Apps and approval](#apps-and-approval)). When the action runs, the effect is queued in the app's
outbox in the same transaction as the record's change, and the outbox worker does it as the user who
acted, with that user's access then (`docs/api.md`, [Payment links](api.md#payment-links)). It
re-checks that the live release still asks for exactly this link and has an approved contract for it
(the action and its kind, the amount field and its bounds, the currency and where it is read from, the
rule the record must meet, where the link goes), that the integration is switched on and allowed in
the app's space, and the admin's limits. These are read in one snapshot before the provider is asked
(the app's place, the approval, and the user's access through the same read transaction, so no check
mixes two instants), and again in the transaction that writes the link, with the user's access: what
changes while the provider answers stops the write. An entry runs only in the space it was queued in:
moving an app clears its approvals, and what an admin approves again in the new space is not what the
entry asked of the old one, so the entry fails with `app_effect_space_changed` and the payment is
started again. A record edited so that it no longer meets the action's condition (`when`) before the
link is asked for fails the entry with `integration_condition_changed`, which says so (nothing was
created; no admin is needed). One edited so while the provider makes the link fails it with
`integration_condition_changed_link_kept`: the link exists at the provider and is not written to the
record, and it stays with the entry's reference, so a payment on it is still recorded (and, since the
app's rule then leaves the record as it is, the admins are told). Retrying the entry once the record
meets the condition again writes that same link, and so does running the action again (the record's
earlier link that may still be paid is given again: see one payable link per record below). And
an entry that wrote its link and stopped before it was noted done, whose condition reads the link's
own field (for example "no payment id yet"), finds its own link on the record and ends done. The
link's write also checks, in its transaction, that the integration's key is of the mode the link was
made in: one replaced by a key of the other mode while the call was out fails the entry with
`integration_account_changed`, and the record doesn't get the old mode's link. The mode the call
holds is also checked in the transaction that writes the call ahead, under the same lock as an admin's
change of the key: a key of the other mode that was saved before it stops the call, which never
leaves (`integration_account_changed`, nothing recorded as sent), and one saved after it finds the call
written ahead, a payable attempt, and is refused (`integration_mode_change_refused`). The key and
settings the call holds are checked there as well: any change of them since they were read (a
rotation of the same account's key, another account's key of the same mode) stops this try before
anything is written, and the entry starts again from the integration's current key, reading its
account again: the same account goes on with the new key, another account (or merchant) fails with
`integration_account_changed`, nothing sent, and the old account's key never goes out. It makes
the link at the provider with the integration's key, which is opened only for the call; and it writes
the link and its id to the two fields the effect names through the system writer, in no way a user's
write.

- **Two shapes, by whether the server has a public URL.** Both are one line item with the exact
  amount and the description as the product's name, made once under the reference's token.
  - *With `-public-url`: a Checkout Session in payment mode* (`POST /v1/checkout/sessions`):
    `client_reference_id` set to the reference's token, and the server's own `success_url` and
    `cancel_url`. A session expires by itself after Stripe's default of 24 hours (its limit), so a
    payer who comes later finds an expired page, and sending the invoice again makes a new link.
  - *Without it: a Payment Link* (`POST /v1/payment_links`) with `after_completion[type]` set to
    `hosted_confirmation`, so the payer stays on a confirmation page Stripe hosts and no URL of ours
    is sent; `restrictions[completed_sessions][limit]` set to `1`, so an invoice's link can't be
    paid twice; and the token in the link's `metadata` (`taskto_ref`), which Stripe copies to the
    session of the payment. A Payment Link takes no `client_reference_id` in the API, so the token is
    also in the link's address (`?client_reference_id=<token>`), the way Stripe documents for it,
    which reaches `checkout.session.completed`. A link doesn't expire by itself, and the payments of
    one are found at Stripe by listing Checkout Sessions with `payment_link=<plink id>`. The record's
    `id_field` gets the link's `plink_…` id instead of a session's `cs_…`.

  Stripe's documentation relied on (checked against the pinned version): Create a Checkout Session
  (<https://docs.stripe.com/api/checkout/sessions/create>: `success_url` is "required conditionally",
  and every hosted example sets one, so a session without one is not relied on), Create a payment link
  (<https://docs.stripe.com/api/payment-link/create>: `after_completion`, `restrictions`,
  `line_items[].price_data`, `metadata` copied to the link's sessions), the Payment Links API guide
  (<https://docs.stripe.com/payment-links/api>), Track a payment link
  (<https://docs.stripe.com/payment-links/url-parameters>: the `client_reference_id` URL parameter) and
  List Checkout Sessions (<https://docs.stripe.com/api/checkout/sessions/list>: the `payment_link`
  filter).

  **Paid status without a public URL** can't come from a webhook, which Stripe can't deliver to such a
  server. It comes from [reconciliation polling](#reconciliation-polling), which is always on: the
  server asks Stripe about each open link and applies what it finds as a webhook's event is applied.

  The API version is pinned in code (`integrations.StripeAPIVersion`, sent in the
  `Stripe-Version` header; the version Stripe's documentation lists as current when the adapter was
  written) and is raised by a change of code with its tests, never by configuration.
- **Exact money.** Minor units from a closed currency table, never a rounded number: more decimals
  than the currency has, zero or less, above the integration's ceiling, or a currency the integration
  doesn't list are each refused, with a code that says which, before anything is made. The limits
  (and that the integration is on and allowed in the space) are read again for every call: in the
  transaction that writes the call ahead, which holds the write lock, so a change of the limits commits
  either before it (and refuses the call) or after it; and once more right before the call leaves, so a
  change committed after the write-ahead still stops a call that hasn't left, which is then noted as
  one that never ran. A try that moves on from an expired key to a new one is refused by a ceiling
  lowered meanwhile. A change committed after that last check applies from the next call: the last
  check and the request leaving can't be one step, since the request goes to an outside service, so
  a call already past the check goes out as it was checked. The money limits (the ceiling, the currencies) never stop the lookup of a key whose
  outcome is unknown: its object, if it turns up, is the link, and the key is not asked again past them
  (the entry waits on the lookup, then fails with `integration_outcome_unknown` for an admin). The
  integration must still be on and allowed in the app's space: one switched off, taken from the space
  or deleted fails the entry with `integration_unavailable` before anything is looked for. A record that
  stops meeting the action's condition while a key's outcome is unknown doesn't stop the lookup either:
  the entry is never told "nothing was created" while a call may have made something.
- **One payable link per record.** An outbox entry has one reference, and a record asks for its link
  again with a new entry (an action that runs the effect after an edit, an invoice sent again, an
  expired link replaced). So an entry that has no reference of its own first reads **every** earlier
  reference of the record, whatever field the link was written to, whatever slot, integration or
  release it was made under (a release may write the link to another field, a slot may be bound to
  another integration since, and a server before migration 0063 could leave several references of one
  record), and makes a new one only when nothing of any of them can be paid:
  - *It has a link that isn't finished* (finished: confirmed expired, or paid on that very link, which
    for a Stripe Payment Link is a payment through a Checkout Session opened from it, kept as
    `integration_refs.paid_link_id`): its state is read at Stripe. **Open** (a Payment Link: active),
    the same link is given again and written back, and nothing is made; if it asks other money than the
    new entry, reads the same money from other fields, or the record has a second open one, the entry
    fails with `integration_link_still_open`. **Expired**, the reference is marked expired, but only
    once nothing else of it can be paid: every key of the reference is looked up again by its token (a
    lost answer may have left a second object under the same token, which was never the saved link), and
    if any object of any of those tokens may still be paid the entry fails with
    `integration_link_still_open` and the reference stays as it was; run the action again once that
    object has expired. The same lookup guards a reference already ended by an event
    (`checkout.session.expired` for the saved link), which no longer lets a new link be made on its own.
    A lookup that can't be finished makes nothing (the entry's failure, tried again). **Settled**
    (complete, or an inactive Payment Link), it no longer counts if the reference knows it was paid;
    otherwise `integration_link_already_paid`, for a person. A read that fails makes nothing (the
    entry's failure, tried again). A reference made under another integration, account or mode can't
    be read with the key now: the entry fails with `integration_changed` or
    `integration_account_changed` for an admin. A reference paid on another key's object (one an admin
    confirmed away, paid after all) still has its own link on record, which may be open, so it isn't
    finished; such a link, read open, stops the entry with `integration_link_already_paid`; read
    expired, that is kept on the reference (`link_expired_at`, as is Stripe's
    `checkout.session.expired` for it) while its payment stays as it was settled. A link given again
    takes the slot of the entry that gives it (the live release's, bound to the same integration); only
    a newer entry than the one that last moved it does (`slot_effect_id`), so one a release behind that
    resumes late never moves it back. A payment of a link whose slot a release renamed, before any
    entry gave it again, is written through the one slot of the live release bound to the link's
    integration (and fails for the admins if there are none, or several).
  - *It is still being made, or its outcome is unknown*: the new entry **takes it** (the reference's
    `effect_id` becomes the new entry's) and goes on resolving it as its own, under every rule below:
    it waits on the reconciliation, adopts what the earlier call made, or fails with
    `integration_outcome_unknown` for an admin, whose confirmation then names the new entry. A reference
    under which no call ever ran (every call refused before it ran, or none sent) holds nothing at
    Stripe: it is removed, in the transaction that makes the new one, which also stops a call another
    try was about to write ahead under it (the write-ahead needs the reference). A reference whose
    every key is confirmed to have left nothing payable (its object seen expired, or an admin's
    confirmation that it made none), though the try that learned it stopped before it moved on, holds
    nothing either: it is retired (marked expired, its keys kept) and a new reference is made for the
    money the entry asks now; a retired reference takes no key again, from its own entry or a try still
    running: its next key's row is made only while the reference can still note a link, in the same
    statement. A reference held by an entry newer than the one asking is left to it: the older entry
    waits and is then superseded. A reference taken over moves to the slot of the entry that takes it.
    Two such references of one record can't both be taken: the entry fails with
    `integration_outcome_unknown` for an admin.
  - *It was paid before it learned its link, or was retired*: it no longer counts.

  The reads at Stripe happen before the transaction (which holds the write lock from its start), and
  the transaction reads the record's references again: if one that may be paid wasn't checked, the
  entry reads them again. So two entries of one record never both make a link.
- **The money stays while a link may be paid.** A change of a record's amount or currency (the fields
  an app's `create_payment_link` effects read) is refused with `422 app_payment_link_open`, in the
  change's own transaction, while an entry of the effect waits to run or a reference of the record may
  still be paid: one with a link that isn't known expired and wasn't paid on that very link, or one with
  none yet that has a key whose outcome is unknown or that made something. Every write of a record is
  checked: a person's, an action's, the agent's, and a system write (an event's rule that sets a field).
  The fields are those the live release's effects read and those each waiting entry and each such
  reference was read from (`integration_refs.amount_field` and `currency_field`), so a release that
  stops asking for links doesn't free them; a reference made before migration 0063 whose entry was
  cleaned up doesn't say its fields, and locks every field any release of the app read money from. A
  publish or a rollback is refused the same way when its release would read the money of such a
  record otherwise than the live release does (a field retyped, a currency no longer offered).
  A verified `checkout.session.expired` of a session that carries the token of a key whose outcome is
  unknown (its create answer was lost) resolves that key as expired, and only that key: the reference
  is left to its entry, and the money is free once no key of it may have made something. Like every
  expiry that ends a key or a reference, it is proven first: every key of the reference is looked up
  by its token at the provider (in the reference's own account and mode), and nothing moves on while
  another object of any of those tokens may still be paid (a lost answer can leave two sessions under
  one token). The event is then tried again with its backoff (`integration_link_still_open`, and
  `failed` for an admin to retry after the attempts), the key stays unresolved and the money stays
  locked; once every object has ended, the retry moves it on. The same proof stands before the end
of a kept link is noted on a reference that was paid on another object, and the object the reference
was paid on counts as settled, not as one that may still be paid, and so does any other object of the
token that completed (it can't be paid again): while any other object of the token may be paid, that is
one still open, the end isn't noted, the event is tried again with its backoff (`integration_link_still_open`)
and the record's money stays locked. Once every other object has ended, the next try notes the kept link
ended and the money is released, with no admin step, but only while the event is still being tried: it
has five tries, a short growing wait apart. If another object is still open after the fifth, the event
becomes `failed`, the admins are told, and the money stays locked, since nothing tries that event again
on its own (the reference is paid, so the reconciliation polling doesn't read it either). An admin retries
the failed event (Workspace admin → Outside services → Service activity, **Retry**, or
[the API](api.md#post-apiworkspacesworkspaceintegrationsintegrationeventseventretry)) once the other
object has ended or been expired at the provider: the retry gives the event five tries again, and the one that
finds every object ended notes the kept link and releases the money. If one is still open, the event fails
again the same way. A failed event is purged 90 days after it arrived, and a retry doesn't move that
time, so both have to happen before then: the other object ended or expired at the provider, and an admin's
**Retry** of the failed event. Once the event is purged, a retry answers `integration_event_not_found` and the
money stays locked. A completed
object's own payment is not this rule's business: when its event comes it is a second payment on a paid reference and the admins are told as
below (`integration_event_second_payment`); if it never comes, nothing tells them, and the payment shows
only at Stripe. What a field holds is compared as well as the money read from it, so a field
  whose type a release changed stays locked too. An open link is given again only to an entry that
  reads its money from the fields the link's was read from; another gets `integration_link_still_open`.
  So a link is never paid at an amount the record no longer says, and the payment
  is always written to a record that asks it, with one exception the server can't see: an admin who
  confirms that no link exists when one does (see [When a payment's outcome is unknown](#when-a-payments-outcome-is-unknown)).
  The confirmation counts as the admin's word, as it does for the new key it allows, so the amount
  may change after it; if that link is paid after all, the payment settles the reference for the amount it
  was made with, and the admin reconciles it. An entry retried after the money changed (it failed
  before it made anything) fails with `integration_amount_changed` and makes nothing.
- **Once, through crashes: a write-ahead log of keys.** The entry's reference (`integration_refs`) is
  unique by the outbox entry and keeps the provider's answer. It has **keys**
  (`integration_ref_attempts`), one at a time: each a Stripe `Idempotency-Key` with a random token of
  its own, which the call puts in the object (`client_reference_id`, or a Payment Link's
  `metadata[taskto_ref]`) and Stripe's events echo back. The first key's token is the reference's;
  a payment of a later key finds the reference by that key's token. The owner's rule is that a
  reference never risks a second payable link, so the server never decides after the fact that a call
  didn't reach Stripe:
  - *Written ahead.* Before every call under a key, the call is recorded on the key (`sends`, and the
    time the key was first sent), durably, and that record is never taken back. A crash between the
    record and the call, or between the call and its answer being noted, leaves the key as a call
    that may have run.
  - *Sent once.* The HTTP client never resends the call by itself (a later try of the entry may ask
    the same key again within its window, below, and never a new key without an admin's
    confirmation): Go's transport would resend a
    request with an `Idempotency-Key` on a new connection when a reused one breaks, and report the
    second copy's failed dial, though the first reached Stripe. The body is made one that can't be
    read again, which stops that, and whether a call may have left is told by whether a connection was
    ever handed to it, not by the error.
  - *Resolved only by evidence.* A key is resolved by an answer (`2xx`) whose object is then read at
    Stripe; by a lookup that finds an object carrying the key's own token (never another key's: an
    expired session of an earlier key says nothing of a later one); or by an answer Stripe documents
    as given before the call ran: a `429` whose code is `rate_limit` or `lock_timeout`
    (<https://docs.stripe.com/rate-limits#object-lock-timeouts>), a `409` whose code is
    `idempotency_key_in_use` (another request with the key is still running), and a call that never got
    a connection. Those count as clean (`clean_sends`), and the same key is asked again later, never a
    new one.
  - *Everything else leaves the outcome unknown*: any other `4xx` (Stripe saves the result of a request
    whose execution began under its key, a refusal included:
    <https://docs.stripe.com/error-low-level#content-errors>), a `5xx` (indeterminate:
    <https://docs.stripe.com/error-low-level#server-errors>), a `408`, a `409` or `429` of another kind,
    a timeout, a dropped connection, an answer that can't be read, an object whose state can't be read.
- **An unknown outcome is never answered with a second link.** Stripe says not to "retry with a new
  idempotency key until you've resolved the original outcome". A reference whose key's outcome is
  unknown **never gets a new key by itself**:
  - *Each try resolves the key if it can.* An object an answer named (kept on the key before its state
    is read) is read again; otherwise the account is listed (the Checkout Sessions of any status
    created since the reference, matched on `client_reference_id`, or the Payment Links, active or
    not, newest first, matched on `metadata[taskto_ref]`; neither has a filter for them and the search
    API doesn't cover them) for an object of the key's token. An object that is open (an active link)
    and asks the amount and the currency of the payment is adopted as if a call had answered it, after
    its state is read. One that doesn't ask them, a completed session and an inactive link (deactivated,
    or at its limit of payments) are never given to a payer and stop the entry
    (`integration_link_already_paid` or the provider's refusal): nothing else is made, and a person
    reconciles the payment.
  - *Then the same key is asked again*, with the same parameters, while Stripe still keeps it (23 hours
    from the key's first call; Stripe keeps keys at least 24): Stripe answers with what the first call
    made (an object, or the failure it kept), or runs the call if it never ran. Past that window the
    key is never called again, since Stripe may have forgotten it and would run it a second time; the
    window is checked again just before the call leaves, after it is written ahead, and bounds the
    call: one that hasn't left when the window closes never does. A clock that reads earlier than the
    key's first call relies on no window. A provider that documents no window (Square) is never asked
    again under a key whose outcome is unknown. So after an unknown outcome a call is never sent under a
    **new** key without an admin's confirmation; the **same** key is sent again only within its window,
    where Stripe gives back whatever the first call made and can't make a second object.
  - *Failures tell nothing and end nothing.* A lookup or a call that fails (a `5xx`, a timeout, a
    listing that isn't a whole list or holds more than a lookup reads: 20 pages of 100, newest first),
    and a failed read of whose account the key is or of an object's state, leave the outcome as it was,
    whatever the failure, the key refused (`401`) included: any page of the lookup, a Payment Link's
    line items, the read of the account and of the state alike. An object a lookup finds is kept on its
    key before its state is read, as an answer's is, and so is one it finds carrying the key's token and
    can't adopt, in every case: a Payment Link whose line items can't be read (its amount can't be
    checked), or an object that asks another amount or currency. Such an object is kept *unchecked*: it
    is never adopted as it is, the same key isn't asked again on top of it, and it blocks a new key and an
    admin's "none exists" as any object on record does. Only a later lookup that reads and checks it
    adopts it (an open object asking the payment's amount and currency); until then the entry waits as
    below, and then fails for a person, with the admins' list naming the object (`object_id`). The entry waits half
    the time the outcome has been unknown, at least 30 seconds and at most 30 minutes (it shows
    `integration_link_lookup_pending`; these waits don't use up its tries), for at most **6 hours**
    from when the outcome became unknown (`outcomeWait`), and nothing ends that early.
  - *Then a person decides.* If the 6 hours end unresolved, the entry fails with
    `integration_outcome_unknown`, which tells an admin to check the Stripe account for an object of
    the reference (a Payment Link's `metadata.taskto_ref`, a Checkout Session's `client_reference_id`)
    and then either
    - *adopt one*: if the link is there, the person who acted retries the entry; it looks again and
      adopts the link (it fails again at once if it still sees none); or
    - *confirm that none exists*: an admin of the workspace confirms "no link exists, create a new
      one" (`POST /api/workspaces/{workspace}/integrations/{integration}/payment-links/{effect}/confirm-no-link`,
      [api.md](api.md#confirm-that-no-payment-link-exists)), the only way to a new key for such a
      reference. The key is recorded as abandoned (its record stays), **exactly one** new key is
      allowed, the entry is queued again as it was (the person who acted, with the access they have
      then), and the confirmation is in the audit log (`integration_new_link_allowed`). It names the
      attempt the admin checked (`attempt_seq` and `attempt_sends`, as the list showed them), and is
      refused (`integration_link_attempt_changed`) if the reference is on another key by then or another
      call went out under the key since (the entry was retried): what the admin checked is not all that
      may be at the provider. It is refused
      (`integration_link_not_confirmable`), in the transaction that would allow the new key, when the
      server saw anything of the reference that contradicts "none exists" (a key with an object on
      record: an answer named one, or a lookup found one carrying its token, whether or not it could check
      it; the admins' list names that object, `object_id`, for a person to check at Stripe) or any key of it was already resolved (seen
      expired, or abandoned by an earlier confirmation). So it is possible once per reference, for its
      first key: if the new key's call too has an unknown outcome, the entry fails with
      `integration_outcome_unknown` again and a person reconciles it in the Stripe account. A key also
      moves on by itself (from one seen expired) only while every key of the reference left nothing a
      payer can use. The
      admins' list of what waits for a decision is
      `GET …/integrations/{integration}/payment-links/unresolved`, which lists each payment's attempts
      too (every key of the reference, oldest first: its reference, the kind of object, any object
      seen, the account and mode, when it was first sent; never a key of the provider's account or
      anything sealed). Both routes cover only the spaces the
      admin manages (a private space's payments are not another admin's to decide).
- **Nothing is saved as the link until its state is read.** What a call answers, and above all what
  Stripe replays for a key it kept, is the object as it was made: a Checkout Session replayed a day
  later still says it is open. So before an object is saved as the link, whether a call made it, a
  replay returned it or the lookup adopted it, it is retrieved (`GET /v1/checkout/sessions/{id}`,
  `GET /v1/payment_links/{id}`) and saved only if a payer can use it now: an `open` session, an
  `active` Payment Link. An expired session is never given; its key is accounted for (it made that
  session and nothing else), so the reference moves on to the next key by itself, and the call is made
  under it. Only a session in `payment` mode (the one mode the calls make) is one of ours, whether a
  lookup lists it or its state is read: one of the token in another mode is refused and never adopted.
  And a key with an object on record moves on only when that very object is seen expired: an expired
  session of its token with another id says nothing of the one on record, and the entry waits. Before
  an object's expiry moves a key on at all, the key's token is looked up again: the key moves on only
  when that lookup is whole and finds no object of the token a payer could still use (one whose answer
  was lost, beside the one that expired); otherwise the entry waits, and then fails with
  `integration_outcome_unknown` for an admin. Several expired sessions of one token are no obstacle to
  that lookup: when every one of them has expired, none a payer could use, the key moves on, whether
  the sessions were found by the lookup or one of them is on record. A completed session and an inactive link stop the entry with
  `integration_link_already_paid`. If the state can't be read, the object stays on the key and the
  outcome stays unknown (above).
- **A saved link is read again before it is given again.** An entry done again after its link was
  saved (its try stopped before the record held the link, or the entry runs once more) gets the
  saved link only if its state, read again at the provider in the reference's own account and mode
  (another account's or mode's key is refused with `integration_account_changed` and reads nothing),
  still says a payer can use it. One that
  expired or was paid since, or that the reference's own verified events ended, is not given, and
  nothing else is made for the entry: it stops with `integration_link_already_paid` for a person to
  reconcile. A read that fails gives nothing and makes nothing, and the entry tries again.
- **A reference belongs to its account and its request.** When the reference is made, the integration
  reads the account its key belongs to (`GET /v1/account`, which with no id answers the account of the
  key; <https://docs.stripe.com/api/accounts/retrieve>, so the key must be allowed to read it) and
  keeps the account's id with the mode of the key (test or live: one Stripe account answers both keys
  with the same id, and a test key doesn't see what a live one made), the integration, and the two
  pages of the request (or none) as the first try asked them.
  A retry sends the same parameters, which Stripe requires of a retry under a key, and looks among
  the same kind of objects (Checkout Sessions or Payment Links), whatever the server's public URL is
  by then. If the integration's key has been replaced by another account's, or by the same account's
  key of the other mode, while a reference has no object, nothing is looked for or made in the new
  account or mode, where an object the old one made could
  not be found: the entry fails with `integration_account_changed` and the reference is left as it is.
  Its old link is neither cancelled nor known to be unpaid, so an admin reconciles the original
  payment in the old account first (paid: nothing is recreated; not paid: the old link is made unable
  to take payment), and only then runs the action again (a new entry, a new reference). A
  reference is only ever used under the integration that made it, with its link or without
  (`integration_changed` otherwise, wherever the reference is found), so a record is never written
  with a link of an integration that is no longer the slot's; the same reconciliation applies.
- **The newest entry wins, and what is sent is what was approved.** Entries are done in the order they
  were queued, but one tried again later could write its link after a newer entry for the same record
  and fields wrote its own. An entry for which a newer one exists (same record, either of the same two fields, any
  state, kept apart from the entries so that cleaning them up doesn't lose it) asks the provider for nothing and writes nothing, and ends done with a result that says it
  was superseded; the check is made again in the transaction that writes the link. And an entry's
  description names the fields it was filled from: the live contract must still name each of them (and
  the record's id, if it was in the text), or the entry fails as no longer approved
  (`integration_unavailable`); wording alone is not in the contract.
- **The server's own pages, or none.** With `-public-url` the payer comes back to
  `<public URL>/payment/done` or `/payment/cancelled`, web app pages that show a short message and
  call nothing; without it the payer stays on Stripe's confirmation page and no URL of ours is sent.
  A new reference takes the server's address at that moment and keeps it for its tries.
  A definition can't name a URL, so no app can send a payer elsewhere.
- **A preview never calls the network**: it says what the link would ask and refuses an amount the
  currency can't hold, with no integration, key or reference.
- **The key stays in the call.** It is not in a reply, a record, an entry's result, the reference,
  the audit log or a log line; a failure is a code, never the provider's words.

## Webhooks and the public URL

Each integration has a random 128-bit `public_id`, and its webhook address is
`<public URL>/hooks/<public_id>`. The settings page shows it when the server has
`-public-url`; without one it says that webhooks are unavailable and that reconciling payments
without them isn't built yet. The id is the only thing in the path, and it holds no secret: the
signature is the authentication. The reverse proxy must forward `GET /hooks/*` and `POST /hooks/*` (and nothing
more has to be exposed for payments; [install](install.md#webhooks-from-payment-providers)).
The route is in [api.md](api.md#post-hookspublic_id).

**Square signs over the address.** Square's signature covers the notification URL as well as the
body, so a delivery verifies only against the exact address registered at Square. The server keeps
the address it showed when the admin saved the webhook signing secret (`webhook_registered_url`),
and verifies Square's deliveries against that one (or the current one, when none was recorded),
made from the public URL and never from the request's `Host`. When the server's public URL changes
afterwards, the integration's `webhook_url_changed` is `true` and the settings page says so: the
provider still sends to, and Square still signs over, the old address. The admin registers the new
address at the provider and saves the signing secret again (the same one is fine), which records
the new address and clears the warning. The same warning shows for Stripe, whose deliveries also
keep going to the old address. Each secret is verified over the address it was saved for: when a
new secret replaces one, the replaced secret keeps the address it was saved for
(`webhook_previous_registered_url`), so during the day it keeps verifying, Square's deliveries
signed with it over the old address are accepted, and it never verifies over the new address,
nor the new secret over the old one.

What a delivery goes through, in this order, each step cheaper than the next:

1. **Limits and size.** A limit per client address, counted before anything is looked up (so a
   limit says nothing of which ids exist), and a body of at most 256 KiB. The limit per id is
   counted only once the signature has verified, so unsigned requests, from anywhere, can't use
   up the quota of an integration's real deliveries.
2. **The integration**, by `public_id`: enabled, of a provider that receives webhooks, with a
   webhook secret. An id that is none of these is not turned away here: step 3 runs for it
   anyway.
3. **The signature, over the raw bytes, before any parsing**: constant-time comparison against
   the current webhook secret and, for a day after an admin replaces it, the previous one; the
   provider's timestamp tolerance applies (Stripe: five minutes; Square: the event's
   `created_at`, a day back and five minutes ahead, [below](#square)). A delivery for an integration is only ever checked
   against that integration's own secrets, so a valid signature of one integration opens no
   other, in this workspace or another. For this to hold, **no two integrations share a webhook
   secret**: setting or replacing one that another integration (in any workspace) uses as its
   current secret, or as a previous one that hasn't expired, is refused with
   `integration_webhook_secret_reused`, which says nothing of whose it is. The test is a lookup
   of a **fingerprint** stored beside each webhook secret: an HMAC of it under a key derived
   from the server key (`internal/serverkey`), so the database holds neither the secret nor a
   plain hash that could be tried against guesses, and nothing is opened under the write lock.
   A database from before the check can hold the same secret twice; the server fingerprints
   those secrets when it starts, and a secret that **more than one integration holds is used for
   none of them**: deliveries signed with it are the plain `404` for each, nothing is stored,
   and each integration's [check](#checking-a-connection) says so (without naming the other
   one) until **each** has a fresh secret from its provider. The server records the secret's
   fingerprint as found shared (`integration_shared_secrets`, written at start and by every
   change or removal that could take a copy away), so a secret that was ever shared is never
   used again for any integration: when one holder rotates, or is removed, the other keeps
   refusing, because the secret is known to the first's workspace, and no integration may be
   given it again (`integration_webhook_secret_reused`). A rotation doesn't keep such a secret
   as the previous one either.

   Every well-formed signature costs the same work: the body is MAC'd against exactly two keys,
   the current and the previous secret, and a slot with none holds a random key of the server's
   own that nobody has, whose match is never counted even so. An id with no usable secret (unknown, disabled, shared or with none) is
   verified against a random secret the server made, so the work over the body is the same and
   the result is thrown away. A header that isn't well formed is refused before any MAC, for
   every id alike.

   What this does **not** hide: finding an id's integration is a database read that an id that
   doesn't exist skips, so how long a refusal takes can still tell an existing id from one that
   doesn't, to a client that measures it finely enough and repeats it (the address limit bounds
   how often). That an id exists is not a secret worth much on its own, since a delivery is
   authenticated by its signature, never by the id; what matters is that the answer, the log and
   the MACs over the body say nothing of it, which tests pin.
4. **One answer for every refusal**: an unknown id, a disabled integration, no webhook secret, a
   bad or old signature and a valid signature of another integration are all the same `404`,
   after the same work. The route logs nothing of a refusal, no id and no reason: the
   integration's [check](#checking-a-connection) is where an admin sees a secret that doesn't
   open.
5. **Normalizing.** The provider's adapter reads the body into closed, typed fields
   (`Event`: the provider's event id, one of four normalized kinds, the server-issued token the
   provider echoed back, the provider's object and payment ids, the amount in minor units, the
   currency, when it happened) and none of the free text around them: a payer's name, email
   and notes are never decoded, so there is nowhere for them to go. A type the server doesn't
   act on is answered `200` and not stored, since a provider disables an endpoint that
   answers errors.
6. **Storing once.** `integration_events` has `UNIQUE (integration_id, provider_event_id)` and the
   insert is `ON CONFLICT DO NOTHING`: a replay inside the tolerance, or a provider's retry, is
   answered `200` like the first delivery and changes nothing. The body is never stored, only
   its SHA-256 for support. Older than the tolerance, a replay is refused at step 3. The write
   happens in one transaction that first checks again that the integration is still enabled, of
   the same mode and with the webhook secrets the delivery was verified against: a delivery
   that was in flight when an admin disabled the integration or rotated its secret stores
   nothing (not even `last_event_at`) and is refused like any other.

   Events are purged after a time (below), and the purge forgets their ids: a provider's retry
   of an event that was purged, signed afresh, is stored again. **Whatever applies events must
   be idempotent**: the same provider event may reach it twice, and the second must change
   nothing.

A stored event is applied after the answer, by the **event worker**: leased to one worker at a
time (a lease that runs out, because the server died, gives the event to the next try), at most
five tries with growing waits, and finished events are purged after 30 days (failed ones after
90). The apply step is [below](#applying-events): until the server sets one, events wait in
`pending`, untouched.

## Applying events

The event worker hands each stored event to the apps. It is the only code that reads what a
provider said and changes what an app holds, so it believes little:

- **The record is found through a token the server issued, and nothing else.** A ref has one token
  for each of its idempotency keys (`integration_ref_attempts`; the first key's is the ref's own),
  and a payment echoes the token of the key whose object was paid, which is a later key's after an
  earlier one expired or was given up, so any of them finds the ref. A token no key of any ref
  carries names nothing (`integration_event_ref_unknown`, ignored). The provider's metadata,
  descriptions and ids name no record, app or space. The ref
  (`integration_refs`) belongs to one integration, which must be the event's (another's token
  names nothing: `integration_event_ref_unknown`, ignored), and to one mode of the provider's
  account, which must be the mode of the event (`livemode`): money of the other mode is ignored
  (`integration_event_mode_mismatch`). The mode compared is the ref's, never the integration's
  now: the webhook route stores every signed event whatever mode the integration has, so a payment
  made on a live link before an admin replaced the key with a test one is still recorded against its
  live ref.
- **A refund carries no token of ours.** It is mapped through the payment (the payment intent)
  that the ref learned from the verified event that paid it, in the event's own integration.
  Stripe tells events in no set order, so a full refund can arrive before the payment it undoes. A
  refund of a payment no ref has been paid by **waits for that payment** (`pending`,
  `integration_event_payment_unknown`) when the payment may still be one of this integration's: a
  verified event of the integration told the payment with one of our tokens, or a ref of the
  integration that isn't paid yet asks exactly the amount, currency and mode the refund gives back
  (a ref is made before its payment, and the payment before its refund). It is tried again on a
  growing wait (30 seconds to 30 minutes) that uses up none of its tries, and the payment's own
  apply makes it due at once, so the invoice ends refunded. It waits for **72 hours** from when it
  arrived, the time Stripe retries a webhook it couldn't deliver; then it **fails** with the same
  code, and the admins are told. A payment that applies after that still tries its failed refund
  again. Any other refund is of a payment this integration never made a link for, and is ignored
  (`integration_event_ref_unknown`): it changes no record.
- **Money is checked exactly.** The amount (in the smallest unit) and the currency must equal what
  the ref asked for, else the event is **failed** with `integration_amount_mismatch`, not applied and
  shown to the admins; a refund must be in the ref's currency and not above what was paid. Only a
  refund of **all** of the payment moves the ref and the record to refunded: a partial one is ignored
  (`integration_event_partial_refund`), since the invoice isn't refunded yet, and the full one
  that completes it is applied (Stripe's `charge.refunded` reports the total refunded so far).
- **The ref's state only moves forward**: `creating`, `open` or `failed` (and `expired`, since money
  is never turned away for the state it finds) to `paid`; `creating` or `open` to `expired` or `failed`;
  `paid` to `refunded`. The change is a conditional `UPDATE … WHERE state IN (…)` made in the
  transaction that writes the record, so the state and the record change together or not at all. An
  event that finds the ref already there is a **duplicate** (`integration_event_duplicate`), one that
  finds it past there is **late** (`integration_event_late`), both ignored.
- **A ref whose link's outcome is unknown** (the provider never said whether a call under the ref's
  current key made the link, so the ref is `creating` with no object and its entry only looks for it;
  "unknown" is a property of that key's row, not of the ref) can still be paid: a payer may have used
  a link the server never heard of. A verified paid event for a token of any of the ref's keys is real
  money and applies once, as for any ref: the record is marked paid, the ref takes the event's object
  as its own if the event names one and no other ref has it, and the key the payment came through,
  if it had no outcome, becomes `settled` (the other keys keep theirs). The paid ref leaves the
  admin's list of unresolved links, and confirming that no link exists finds nothing to decide,
  whichever key the payment came through, so no new key is allowed. The entry that asked for the link
  then stops with `integration_link_already_paid` and makes no link: the record is paid, and there
  is no address to write. An end that is not money (`expired`, `failed`) is not applied to a ref with
  no object (`integration_event_late`): the entry's lookup may still adopt the link. Nor is one for an
  object that isn't the ref's link, such as the session of an earlier key that expired, since the
  ref has moved on to a link of a later key that is still open (`integration_event_late`).
- **A second payment** on a ref that was paid, by another payment, is never applied: it is
  recorded in `integration_ref_duplicates` (kept as long as the ref, unlike the event, once per
  payment) and the admins are told (`integration_event_second_payment`, ignored); the row and the
  event's end are one transaction, and the same second payment told again (after the purge) is a
  duplicate, with no second notification. Two paid events
  are the same payment when both name the same payment (the payment intent), or, when either names
  none, the same object; two that can't be told apart by either id are two payments, so a payment
  is never taken for a repeat because both lack an id.
- **Re-checked when it is applied**, in the transaction that writes, against the live release: the
  app is online and its space isn't archived, its live release declares the slot, the release's
  contract is approved, the integration is switched on and allowed in the space, and it is the
  integration the ref was made under. Otherwise the event is **failed** with
  `integration_event_unavailable`, `integration_event_integration_changed` or
  `integration_event_app_offline`, the ref stays as it was, and the admins are told. A record that is
  gone is `integration_event_record_gone`. A failed event is **retried** by an admin once what is
  wrong is fixed ([api.md](api.md#post-apiworkspacesworkspaceintegrationsintegrationeventseventretry)).
  Money that arrives is never dropped silently: an event ends applied, ignored with a reason, or
  failed with a reason an admin sees.
- **What is written** is the contract's handler for the event: its declared fields, its literals and
  the sources it names (`occurred_at`, `paid_at`, `amount`, `currency`, `payment_id`), under its
  `only_if` rule, as it holds of the record then. A rule that doesn't hold writes nothing; the ref is
  still settled, since the money arrived, and an admin is told when it was a payment
  (`integration_event_condition_unmet`, ignored). An event for which the app declares no handler
  settles the ref and writes nothing (`integration_event_no_handler`, ignored). `receipt_url` is
  never written: Stripe's checkout events carry none, and the adapter keeps no text. The write
  still goes through `Collection.Fits`; a record it would make invalid is refused with nothing
  changed (`integration_event_record_refused`, failed). The history's actor is the integration, the
  action the normalized event, and no effect is queued (there is no user to run it as).
- **Idempotent.** The store forgets an event when it is purged, and the provider's retry of it is
  stored again, so the same event can arrive a second time long after the first. The second finds the
  ref where the first left it, is a duplicate and changes nothing: a person's later edit of the record
  isn't undone by it. An event's own outcome (applied, or ignored because the app's rule didn't hold
  or it has no handler) is stored in the transaction that moves the ref and writes the record, so a
  worker that stops after that commit leaves an event that is ended, with its reason, and never one
  a later try would find settled and take for a duplicate. Only the claim that holds the event
  writes: a worker whose lease ran out has its write rolled back.
- **The admins** are told (an inbox notification of the kind `integration_event`, to each admin of
  the workspace, naming the integration and nothing of the payment) of every failed event, of a
  second payment and of a payment the app's rule left unrecorded. The event's end and the debt of
  its notification (one per end, so a later end never replaces an earlier one's) are stored
  together, and the notification is written by a step of its own, after every ten events and once
  the queue is empty: one that can't be written is tried again every minute until it is, and never
  holds back the event or the events after it. An event that still owes one is not purged. An admin lists an integration's
  events and retries a failed one through [the API](api.md#get-apiworkspacesworkspaceintegrationsintegrationevents); an
  event shows its kind, amount, state and code, never the app or record, since an admin has no read
  access to a private app's records. A notification to the record's creator is not sent.

## Reconciliation polling

A server with no public address can't receive webhooks, and one that has an address can miss one. So
a worker of its own (`StartPolling`, in the server process, always on, whether or not there is a public
URL) reads the objects of the refs that are still open and feeds what it finds through the same path a
webhook's event takes. It never reads an event feed: it retrieves the objects the server made.

- **Only an adapter that polls.** A provider is polled only when its adapter implements
  `PaymentPoller`. Square's doesn't: the worker holds a Square integration's refs and reads nothing of
  them, so a Square payment is learnt only from its webhook, which needs a public URL.
- **Same path, so once.** A finding is stored in `integration_events` as an event of the source `poll`
  with the id `poll:<object>:<state>` (`poll:cs_…:paid`, `poll:cs_…:expired`): once per integration, by
  the table's unique key. The event worker then applies it with [the same step](#applying-events) as a
  webhook's, so the same checks hold (the ref's token, mode, integration and exact money, the app's
  approval as of that moment) and the ref's conditional state change is what makes a payment apply
  once, whether the webhook, the poll or both tell it: the second is ignored as a duplicate. A poll
  doesn't move `last_event_at`, which tells an admin that webhooks arrive.
- **What it reads.** For a Checkout Session, its status and payment status (`complete` and `paid`:
  paid; `expired`: the link ended; a delayed payment that hasn't settled: nothing yet). For a Payment
  Link, the link's completed sessions (`payment_link` filter), each paid one a payment. The answer is
  checked against Stripe's shapes as a webhook's is, and nothing a payer typed is decoded or kept. A refund of a paid
  ref is not polled: a ref that is paid, expired, failed or refunded is no longer open, and the
  webhook tells a refund.
- **Dated when it happened.** A polled payment is dated by the provider's own time of the payment,
  read in the same request, as its webhook event is: a payment made at 23:59:30 and found at 00:00:10
  is `occurred_at` 23:59:30, and an invoice's `paid_at` is the day it was paid. For Stripe the read
  asks for the session's PaymentIntent and its latest Charge as objects (`expand[]` of
  `payment_intent.latest_charge`, `data.payment_intent.latest_charge` for a link's list), and the
  time is the Charge's `created`, when the payer's payment was made (for a card, when it succeeded;
  for a delayed method such as a bank debit, when the debit was started, which can be days before
  the webhook's `checkout.session.async_payment_succeeded`). Only when the provider gives no time (a
  session with no charge, or an adapter whose provider says none) is a payment dated by when the poll
  found it, and so is an expiry: Stripe gives no time of an expiry the server asked for early (a
  session's `expires_at` stays the time it was due to expire). The [contract
  suite](#the-end-to-end-isolation-and-contract-suites) requires the payment's time of every adapter that polls.
- **Read-only.** A poll never makes, changes or deletes anything at the provider.
- **Its own key, its own mode.** A ref is read with its own integration's key only, in that
  integration's workspace, and only while the key is of the mode the ref was made in (a test ref is
  never read with a live key, nor a live ref with a test key). A ref's app and its approval must still
  allow it (the integration on and allowed in the app's space, the app online with its approved
  contract bound to this integration); otherwise nothing is sent to Stripe for it and it is looked at
  again after five minutes. An integration that is disabled is not read for at all.
- **Polite.** After each read a ref waits longer: a minute, then double, up to 30 minutes; where
  webhooks arrive too (a public URL and a webhook secret) the poll is a safety net, 30 minutes doubling
  to six hours. An integration is read at most 20 times a minute, whatever the number of its open
  refs, the ones that waited longest first. A `429` holds all of the integration's reads for the wait
  Stripe's `Retry-After` asked for (a minute at least, an hour at most) and counts as no read of the
  ref. A new ref is read for the first time a minute after it was made.
- **It stops.** A ref that isn't open is never read. One older than 30 days is not read any more (a
  Payment Link doesn't expire by itself), though it stays open: a payment made after that arrives by
  webhook or not at all.

### What the adapter was written against (Stripe)

Pinned from Stripe's public documentation on the day the adapter was written, and implemented in
`internal/integrations/stripe_webhook.go`. A change of any of it is a change of
code and of this section; the real-provider check is manual and never in CI.

- **Signature.** The `Stripe-Signature` header is comma-separated `name=value` entries: `t`, the
  Unix seconds at which Stripe signed this delivery, and one `v1` per active signing secret
  (two while a rolled secret is still valid). `v0` is a fake signature of sandbox events and the
  `secret`, `destination` and `payload` entries are debug metadata that "aren't covered by the
  HMAC": all are ignored, as is any entry the adapter doesn't know. Only `v1` authenticates:
  the hex HMAC-SHA256 of `<t>.<exact body>`, keyed with the signing secret's text as it is,
  `whsec_` prefix included. A header with no `t`, two of them or no `v1` is refused, as is more
  than one `Stripe-Signature` header.
- **Tolerance.** Five minutes between `t` and the server's clock, which Stripe's own libraries
  use by default (and never 0, which turns the check off). The server also refuses a timestamp
  that far *ahead*. A retried event is signed afresh by Stripe, with a new `t`.
- **Rotation.** Stripe can keep a rolled secret valid for up to seven days. The previous secret
  verifies for one day after an admin replaces it in TaskTo.AI, which is enough for the provider
  to have switched; after it only the new one does.
- **Delivery.** A non-2xx answer or a redirect is a failed delivery, retried for up to three
  days in live mode. Events repeat and "aren't in order", and Stripe says to find duplicates by
  event id and to answer 2xx before doing any work, which is why an event is stored and
  answered, and applied later.
- **Events** (snapshot events, the format of an endpoint registered with
  `event_payload=snapshot`). One Stripe type is authoritative for each normalized event; the
  rest of what Stripe sends for one payment is ignored.

  | Normalized | Stripe's event | Notes |
  |---|---|---|
  | `payment.succeeded` | `checkout.session.completed` with `payment_status` `paid`, and `checkout.session.async_payment_succeeded` | Of one session exactly one of them says `paid`: a delayed payment method's first event says `unpaid` and is ignored. |
  | `payment.expired` | `checkout.session.expired` | |
  | `payment.failed` | `checkout.session.async_payment_failed` | A declined card is not a failure: the payer may try another on the same page and the session stays open, so `payment_intent.payment_failed` and `charge.failed` are ignored. |
  | `payment.refunded` | `charge.refunded` | Partial refunds too: the amount is what has been refunded so far (`amount_refunded`). |

  A session event must be a one-time payment (`mode` `payment`) that carries a
  `client_reference_id` of the shape of a token the server issues (32 lowercase hex digits):
  that is how a payment is mapped to what the server made, and a session without one (another
  use of the same Stripe account) is not ours. A charge has no such reference: its event
  carries the payment intent's id, which the same verified session events carry, so the apply
  step can map a refund through it; a charge with no payment intent is not stored. Ids are checked against Stripe's shapes (`evt_`, `cs_test_`
  or `cs_live_`, `ch_`, `pi_`), the currency is three lower-case letters and the amount a
  whole number above zero; an event that isn't of the shape is answered `200` and not stored.
  An event of live money for an integration in test mode, or the other way round, is stored like
  any other: the apply step compares it with the mode of the reference it names, so it settles a
  reference made in its own mode (one made before the key was replaced) and is ignored
  (`integration_event_mode_mismatch`) against any other.

### Square

The adapter is `internal/integrations/square.go` and `square_webhook.go`, written against Square's
published API specification (`github.com/square/connect-api-specification`, release `2026-11-18`,
the source of [Square's API reference](https://developer.squareup.com/reference/square)) and its
guides, as read on the day it was written. The code comments cite each page; a change of any of it
is a change of code and of this section.

- **Version and hosts.** Every call sends `Square-Version: 2026-11-18`
  (`integrations.SquareAPIVersion`). The host is `connect.squareupsandbox.com` or
  `connect.squareup.com`, by the integration's `environment`, a choice and never a URL.
- **Payment links** ([CreatePaymentLink](https://developer.squareup.com/reference/square/checkout-api/create-payment-link)):
  one order of one ad hoc line (the app's description, quantity 1, the exact amount) at the
  integration's `location_id`. The link asks exactly that amount: every checkout option that would
  let a buyer pay another is sent and false (`allow_tipping`, `enable_coupon`, `enable_loyalty`;
  Square shows a seller's coupons and loyalty rewards unless they are turned off), and
  `shipping_fee` and `app_fee_money` are never sent. The fake Square refuses a link without them. The key's token is the `idempotency_key`, the
  order's `reference_id` and the link's `payment_note`, which Square copies to the payment
  ("After processing the payment, Square adds this note to the resulting Payment as well as the
  post payment confirmation email"): the note is how a payment's events carry the token back, and
  the payer sees it, a 32-digit reference, in their confirmation email. With a public URL the payer
  is sent back to the server's done page (`checkout_options.redirect_url`; Square has no cancel
  page); without one they stay on Square's confirmation. A link is paid once ("The buyer can use
  the payment link only once"), its order going from `DRAFT` to `OPEN` with a tender, and never
  expires ([Quick Pay Checkout](https://developer.squareup.com/docs/checkout-api/quick-pay-checkout)).
  Its address must be on `sandbox.square.link` or `square.link`, by environment.
- **Its state** is read through the link's order (`GET /v2/orders/{id}`): `DRAFT` or `OPEN` with no
  tender is open; a tender, `COMPLETED` or `CANCELED` (a deleted link,
  [Manage checkout](https://developer.squareup.com/docs/checkout-api/manage-checkout)) is settled,
  for a person to reconcile.
- **Lookup by token.** Square's list of payment links has no filter, so a lookup reads every page
  (up to 20 of up to 1000 links) for the link whose `payment_note` is the key's token, and adopts it
  only if its order asks the same amount and currency with the same `reference_id`. More pages than
  that is `CallLookupIncomplete`, which tells nothing: the key stays unknown.
- **Idempotency** ([Idempotency](https://developer.squareup.com/docs/build-basics/common-api-patterns/idempotency)):
  the same key and request return the first successful answer, the same key with another request
  is `IDEMPOTENCY_KEY_REUSED`. Square publishes no period for which a key is kept, so a key whose
  outcome is unknown is never asked again: it is only looked for by its token, and never replaced
  by a new one without an admin ([Payment links](#payment-links)). A call that certainly never left is
  not unknown, and is sent again under the same key.
- **Errors** ([Handling errors](https://developer.squareup.com/docs/build-basics/handling-errors)):
  Square documents no answer as given before the request ran (not even `429`, after which "Square
  might temporarily stop processing your requests"), so every answer to a creation that isn't a
  success leaves its outcome unknown: `401` and `403` are the credentials, `408`, `429` and `5xx`
  may pass, any other `4xx` is a refusal. Only a request that never left is not executed.
- **Signature** ([Validate notifications](https://developer.squareup.com/docs/webhooks/step3validate)):
  `x-square-hmacsha256-signature` is the Base64 HMAC-SHA256, keyed with the subscription's
  signature key, of the notification URL followed by the exact body (Square's SDKs, whose
  known answers a test checks, do the same). It is compared in constant time, against two keys
  as Stripe's is.
- **Time.** No header carries a signed time; the event's `created_at`, inside the signed body, is
  read once the signature matched. Square retries a failed delivery "for up to 24 hours after the
  originating event" with the same `event_id`, in no guaranteed order
  ([Webhooks overview](https://developer.squareup.com/docs/webhooks/overview)), so a delivery is
  accepted up to 24 hours and 5 minutes after its event and 5 minutes ahead of it. A replay inside
  that window is stopped by the event's id, stored once, and by the ref's state, which only moves
  forward.
- **Mode.** Square's events don't say whether they are of the sandbox; each environment has its own
  subscriptions and signature keys, so a delivery that verified is of the integration's mode.
- **Events.** Square has no event per outcome, only a payment's creation and its updates, so the
  payment's own fields decide:

  | Normalized | Square's event | Notes |
  |---|---|---|
  | `payment.succeeded` | `payment.created` or `payment.updated` of a `COMPLETED` payment that has refunded nothing and whose `note` is a token the server issues | Square may tell one payment more than once; the ref's state change applies it once. The amount is the payment's `total_money`. |
  | `payment.refunded` | `payment.updated` of a `COMPLETED` payment with `refunded_money` above zero | What has been refunded so far, mapped to the ref through the payment's id. `refund.created` and `refund.updated` carry one refund's own amount, not the total, and are ignored. |

  `APPROVED` and `PENDING` payments aren't paid yet, and a `FAILED` or `CANCELED` one leaves the link
  open for the payer to try again, so none is an event; a Square link never expires. The buyer's
  email, address and card are never decoded.

## The fakes tests use

`internal/integrations/testprovider` is what the tests of the cards that call a provider run
against, so none of them needs a network:

- **A fake Stripe**, an in-process HTTP server for the endpoints the integration uses: Checkout
  Sessions (create, retrieve, list, expire), Payment Links, the events list and a harmless
  balance call. Its lists work as Stripe's do (newest first, with `limit` and the cursors, and `created`
  and `status` on sessions, `active` on links). It answers with the shapes of Stripe's API at the version the adapter pins
  (`integrations.StripeAPIVersion`; a test checks that the two agree), refuses unknown
  parameters, wrong keys, other versions and bodies that aren't form-encoded, and keeps
  idempotency keys as Stripe documents for API v1: the same key and parameters get the saved
  answer (`Idempotent-Replayed: true`), the same key with other parameters is an
  `idempotency_error`, and keys are forgotten after 24 hours. A test makes it fail on demand (a
  server error, rate limiting with `Retry-After`, a refusal, a revoked key, a timeout, a dropped
  connection), before the work is done or after it, the case where a retry must find the object
  that was already made. A test plays the payer (pay, delayed payment, declined attempt,
  expiry, refund), and the fake makes the events Stripe sends for each, several for one payment.
- **A sender of signed webhook events**, to a URL or straight to an `http.Handler`: the
  `Stripe-Signature` header in Stripe's format (`t=…,v1=…`, HMAC-SHA256 over `t.body`), signed
  with the right secret, a wrong one, an old or future timestamp, two secrets (a rotation), the
  v0 test scheme only, no signature or a malformed one, or a body changed after signing; and
  duplicate, replayed (the same bytes and the same signature), delayed, reversed and shuffled
  deliveries.
- The clock is a constructor option of both (`ManualClock` moves time by hand), and the fake's
  host reaches the adapter only through the request builder's test option
  (`integrations.WithTestEndpoint`), never through configuration. The keys and secrets in it are
  obvious fakes. Nothing in the server imports the package, and a test in `cmd/taskto` fails if
  its binary links it.
- **A fake Square** (`testprovider/square.go`): payment links (create, list with a cursor and a page
  size a test sets, retrieve), orders and the merchant, at `Square-Version` `2026-11-18`, refusing
  another version, a wrong token, unknown fields and another location. It keeps idempotency keys as
  Square documents (the same request gets the first answer, another is `IDEMPOTENCY_KEY_REUSED`),
  fails on demand before or after doing the work, and plays the payer (pay once, refund in parts,
  delete a link) with the events Square sends for each, signed over the notification URL.

## The end-to-end, isolation and contract suites

Three groups of tests run in CI's Go job, with no real network:

- **Invoice to paid** (`internal/server/payments_e2e_test.go`): the server's whole mux, SQLite, the apps'
  outbox worker, the integrations' event worker and a clock the test moves, with the fake Stripe on a
  socket and its signed events sent over HTTP to the real `/hooks/` route. An admin connects the
  integration and approves an app's contract, a member sends an invoice, one payment link is made and
  written to the record by the integration, the payer pays, and the invoice is paid with the history
  saying the integration did it; then a replay, the same payment under another event id, an event that
  arrives late, a payment of another amount and a partial and a whole refund.
- **Isolation** (`internal/server/payments_isolation_test.go`): another workspace, a private space, an
  event of one integration or app with another's token, a revoked approval, a disabled integration, a
  test-mode event for a live reference, a definition with a URL, header, redirect or secret, a contract
  that wasn't approved, an amount above the admin's ceiling, and the secrets never being in an answer, a
  log or a row. Each shows that the thing that must not cross is there to cross: the record left alone is
  one that a payment would have changed.
- **The adapter contract** (`internal/integrations/contract_test.go`): what every payments adapter must do,
  written once in terms of the adapter interfaces and the normalized shapes: a link made once for a
  token and refused for the same token with other terms, found by its token, its state read live,
  a webhook's signature, time tolerance and rotation, and a payment, expiry and refund each read as one
  event with the ref's token and the exact amount, nothing a payer typed in it; and of an adapter that
  polls (`PaymentPoller`), a payment read back dated by the provider's time of it, the time its webhook
  event carries, not the time of the read. An adapter runs it by giving a `paymentsFixture` (its
  adapter, a client for its fake, the fake's payer, expiry and refund, and a clock it can move);
  `contract_stripe_test.go` is Stripe's and `contract_square_test.go` Square's, and
  `TestTheContractSuiteNoticesABrokenAdapter` runs the cases against adapters broken on purpose, to show
  they fail. A provider that signs its time inside the body (Square) re-signs a body with its time
  moved, and one that retries for a day gives its own window (`Tolerance`, `Ahead`).

## Trying an integration by hand

CI never calls a real provider: tests run against the fake. **Check** only looks at what the
server holds (the secrets are set and open, the settings are valid) and says nothing about
whether the provider accepts the credentials. The fake can't know if Stripe changed, so before a
release that touches the adapter, and whenever the pinned API version is raised, somebody tries it
against the real Stripe, **by hand and never in CI** (as `make dictation-e2e` is never in CI), in
its **test mode**, with test keys of their own created at Stripe (Square: its **sandbox**, with a
sandbox access token, the sandbox location's id and a webhook subscription's signature key, as
[Square](#square) says). Never use live keys to try the software, and never paste a key into an
issue, a chat, a log or a commit.

The smoke test, on a server with a public address that forwards `POST /hooks/*` (or a tunnel to it),
and takes about twenty minutes:

1. **Connect.** Workspace admin → Integrations → Connect a service: Stripe, a test secret key, a ceiling
   and the currency you will use, and your own private space allowed. **Check** says the credentials
   open (and, in the API, that `remote` is `false`: Stripe wasn't asked).
2. **Webhook.** In Stripe's test mode add an endpoint at the address the card shows, with the five
   events of [step 2](#2-tell-stripe-where-to-send-events), and paste its `whsec_` signing secret.
3. **Install and approve.** Install the Invoicing template in your private space, request the
   approval, approve it with the integration and publish (or **Approve and publish**).
4. **Pay.** Add an invoice of a small amount in an allowed currency, press **Send invoice**, and see
   the address appear. Open it and pay with Stripe's test card `4242 4242 4242 4242`: the invoice
   becomes *Paid* with today's date, and its history says the integration did it. In Stripe, the
   webhook endpoint shows the deliveries answered `200`.
5. **Replay.** Resend the same event from Stripe's dashboard: nothing changes.
6. **Refund.** Refund the whole payment in Stripe: the invoice becomes *Refunded*. Try a partial
   refund on another invoice: it stays *Paid*.
7. **Expiry.** Make a payment page and press **Replace an expired link** while it is still open:
   the same address comes back (reopen the invoice) and Stripe has no new session. Then expire it
   (Stripe's API has an "expire a Checkout Session" call, or wait a day): the invoice stays *Sent*;
   **Replace an expired link** now gives one new address that can be paid, and Stripe has exactly
   one new session. Edit the invoice's customer in the records view: nothing is asked of Stripe.
8. **Without the public address.** Stop forwarding `/hooks/*` and clear `-public-url`, restart, send
   an invoice: a link is made on a confirmation page Stripe hosts, the payment is taken, and the
   invoice becomes *Paid* only when the next [poll](#reconciliation-polling) finds the payment (the
   first read of a new link is a minute after it was made, and each later one waits longer), not at
   once. Then set `-public-url` again, forward `POST /hooks/*` again and restart: the next step needs
   Stripe's deliveries.
9. **Revoke.** Send an invoice and keep its address, then revoke the approval: **Send invoice** now
   fails with a message that says an admin must approve it. Pay the address you kept: Stripe still
   takes the payment, and it waits as a failed event for an admin, with the invoice still *Sent*.
   Approve the app again and retry the event: the invoice becomes *Paid*.
10. **Clean up.** Switch the integration off or delete it, and delete the test keys and endpoint at
    Stripe.

Record what you saw and any Stripe screen or event that differed from this page.

## Not here, on purpose

- **No model-authored HTTP call.** An app, an effect or an action never holds a URL.
- **No card data in taskto.** Hosted checkout only; taskto will keep a link, a provider's
  object id and the amount it asked for.
- **No raw webhook bodies** are stored, only normalized fields and a hash.
- No refunds, payouts, subscriptions or customer records.

### Reading Google Drive files

Workspace admin → Outside services shows whether a Drive connection uses the workspace's
Google app or managed sign-in, and flags when managed sign-in is unavailable. Google sign-in
requests read-only access to Drive files (`drive.readonly`), identity (`openid`) and the
account's email address (`email`). These describe the consent request for a connection.
Settings → Cloud files shows the sign-in method and grants recorded for your own connected
account. For managed sign-in TaskTo records the Drive read permission. A workspace Google
app may also record the identity and email permissions. Other members cannot see your grants.

A member with a connected Google Drive account can list, search and preview files through
`POST /api/workspaces/{workspace}/files/{integration}/items`, `POST …/items/search`
and `POST …/items/{id}/content`, each with a JSON body. They are POSTs, not GETs, because each
use is counted for the workspace's admins (see below) and a GET writes nothing: the CSRF guard
refuses a request without `Content-Type: application/json`, so another site can't make a
member's browser count a use. These routes require a browser session and an integration
allowed in a space the member can read; they use only that member's connection. A list's
body is `{"folder": "…", "page": "…"}` (folder default `root`); a search's is
`{"q": "…", "scope": "…", "page": "…"}` with a query of 1–200 characters; a preview's is `{}`.
Results include a continuation token in `next`, sent back as `page`. If the connection changes
while a request is fetching results, retry the request with the current connection.

Previews are limited to 10 MiB. Google documents, spreadsheets and presentations are
exported as plain text, CSV and PDF respectively. Only PNG, JPEG, GIF, WebP and PDF
are served inline; all other content is an attachment. Every response containing file
bytes has a sandbox content security policy and disables MIME sniffing. The routes do
not write to Drive or copy files into a space.

A browser session can send a file reference to its owner's conversation with
`POST /api/workspaces/{workspace}/files/{integration}/items/{id}/send` and
`{"conversation_id": 123, "request_id": "drive-send-1"}`. The response is `202` with the
usual conversation submission. Reuse the optional request ID when retrying the same send.
The server checks the caller's connection and current access again after fetching metadata.
The message contains the file reference and the agent can read it using the owner's
connection, only in a conversation nobody else can read: once anyone else can read it, the file
tools are refused (`conversation_file_sources_private`). A conversation that holds text read from a
file (a `read_file` or `search_files` result) can't be shared, copied or published, and its readers
never receive those results in the entries or the live stream.

Conversations that existed before that rule are classified from their history, and all unmarked ones
once more by the upgrade that made the mark follow text between conversations (a background
pass at start, and on demand, under the conversation's gate, when one is shared, copied or
published; the "can it be shared" read only reports and writes nothing): a conversation is marked
when it holds a file-source result, a personal-browser result, a CLI turn that may have used these
tools, an input that recorded a file or a private citation, a message, a note or a title that links to a
personal file, a copy whose source was never checked (below), or an entry the scan can't read, and when it is
bound to a skill folder.
It is also marked when it received text of a conversation that is marked, that is gone, or that is
itself not classified yet and would be marked: one linked in a message, one in a result of
`search_conversations`, a child whose answer its agent read, or the parent that opened it. A result
that doesn't say which conversations it holds counts as private, and so does a CLI turn that used one
of those tools, since its history has only the tools' names. A conversation that received only
ordinary text stays unmarked. The sources are read before the conversation's gate is taken, each
history once per pass, so a person can go on using a conversation while its sources are read. A browser result counts as the testing
browser's only when the call that precedes it in the same turn names that browser and no other call
of the turn has its id; any other result, including one whose call is missing, is personal. A CLI
turn is clean only on evidence: the list of tools the turn ran (`details.tools`, written by the
sidecar, with `toolsPartial` when it can't be complete, for example after a replay), or, for a turn
written before that list existed, a successful turn whose whole transcript (under its 64 KiB cap)
names none of them; a failed, truncated or unreadable legacy turn is held. A copy
is flattened with no reference to its source. One made before copies were checked has an unknown
provenance (`unchecked_copy`), so it is held for readers like any other marked conversation until its
owner reviews it. One made since then was checked when it was made, and is judged by its other entries.

A conversation is classified clean only when its runtime is idle and the end of its history is the
one the scan started at; otherwise it stays pending (held) and the next pass tries again.
Conversations that other people read or that have a public link come first, and one that was busy is
tried again after every 50 others. While the agent runtime is down the pass stops and nothing is
counted. A conversation whose own history can't be read, although the runtime reads others, is named
in the server's log, sharing, copying or publishing it is refused with `409 conversation_unreadable`,
and after three such passes in one run of the server it is marked, so the ones that received its text
can settle. A source is judged from its history as it is, also while it is working. When that
can't be done, its text is left out and the receiving conversation gets no mark. Until a
conversation is classified it can't gain readers, and its readers see the questions only. For a
conversation that was already shared and is marked, its readers see everything before the first
such entry and, from that entry on, no assistant reply, tool result (of any tool, in the entries
and in the live stream), or compaction summary, in the entries, the live stream, the messages, the
shared transcript and the shared search; the owner sees all of it. A reader's view of an input is
its typed text, never the expanded model content or the linked conversations and files it carries.
Readers' messages and transcripts are always built from the entries, never from the runtime's
message list, so what they see does not depend on the mark. A public link to a conversation is
served only while the conversation is classified and unmarked, so a link made before the upgrade
stops until the pass has cleared it.

What a held conversation's readers see is its owner's choice, and until it is made the hold stays
(nothing is shown by default). When classification holds a conversation that is shared, its owner
is told once by a `conversation_held_parts` notification (a reference, with no content: only that
a shared conversation has hidden parts and needs a choice; a conversation held before this
notification existed is told about at the first start after the upgrade, through the same path, and
only once either way; the inbox and push only, never mail), and the conversation says a choice is
waiting (`held_parts_pending`). The owner either stops sharing it, which removes every reader through
the usual removal and its audit event, or confirms in a dialog that says what readers will then see
and keeps sharing: the replies the hold withheld are shown to the readers it has (never the file
sources' results, the browser's pages or compaction summaries, which no reader ever sees). Showing is
recorded as `conversation_held_parts_shown`, is stored with the conversation and ends when the last
reader is removed. It does not restore a public link, which stays stopped until the owner publishes
again, a separate act; it does not let anyone else read the conversation, which can't be shared again
while it holds this content; and a copy made before the upgrade, held from its first entry for want of
a source to compare with, has the same choice, since its owner can read all of it.

#### Provenance of what the agent read

Every result of the agent's `search_files` and `read_file` tools, for Google Drive and for Microsoft
files alike, carries where it came from: its `ref` (`drive:<integration>:<id>`, built from the id the
provider returned), `source` (the integration's display name), `modifiedAt` (the file's modified time
as the provider reported it, in UTC with milliseconds, or `null` when the provider reported none or
something that isn't an RFC 3339 time: never a made-up value) and `retrievedAt` (when the server got
the answer). The tool descriptions ask the agent to cite the ref and the source in an answer that uses
the text.

A conversation records which files its agent read with `read_file` and got text from (a PDF or a
presentation, which returns only a request to export it, is not listed): the ref, the source, the
modified time and the retrieval time, never the file's name, text or link (`conversation_file_reads`,
at most 1,000 per conversation, the oldest dropped). The server writes the row after the read has
marked the conversation as holding owner-only content and, when the workspace policy makes the call
need the owner's approval, after that approval has been checked again, and only while the conversation
is still its owner's alone (not shared, archived, trashed or held), so a read that is refused at any of
those steps records nothing and returns no text, and a read whose row can't be written is refused (the
conversation stays marked). When the same file is read again, the row keeps the newest read's source,
modified time and retrieval time, even if an older read finishes later. A search records nothing, and a
read with no conversation (an access token's `/mcp` call) carries the same fields and records nothing. The agent has no tool that writes the
list. Only the conversation's owner reads it, through
[`GET …/conversations/{conversation}/file-reads`](api.md#get-apiworkspacesworkspaceconversationsconversationfile-reads)
and the conversation's **Cloud sources** menu item; the rows go with the conversation (its deletion, the
trash expiry and the account purge through the conversation's cascade; the workspace purge removes them
in batches of their own before it removes the conversations, so no batch of conversations cascades to an
unbounded number of rows).

The Files pane creates a new conversation and sends the file reference in separate
requests. If you leave the workspace after creation, the empty conversation can
still appear in your conversation list.

Before rolling back to a version without the Files pane, remove Files tabs from
saved desk layouts. Those versions reject saved layouts containing the Files route.

### What admins see of cloud file use

The workspace's admins see, in Workspace admin → Agent activity, how many times each member
reached a cloud file source, per day and per source (Google Drive, or OneDrive and SharePoint),
by what they did: listed a folder, searched, read a file or sent one to a chat. It is counted the
same way whether the member used the Files pane, the agent in their own conversation or their own
agent through [MCP](mcp.md), and members are told so in their own AI settings. Admins never see
which files, folders, references or search words, and never the text.

Each use is counted once, by the server, after the provider answered and the caller's connection
and access were checked again (`internal/integrations/files_count.go`); for an agent tool or an MCP
call, only once `agenttools` delivers the result, after its own checks that follow the provider's
answer (the conversation still its owner's alone, the read recorded in its list, an approval's
recheck), so a call those refuse counts nothing: a folder listed or a search
made through `POST …/items` and `POST …/items/search`, or through the `search_files` tool, a file
read through `POST …/items/{id}/content` or the `read_file` tool (a PDF the agent is told to ask for
as text counts, since its metadata was read), and a file sent to a chat through
`POST …/items/{id}/send` once the conversation accepted the message. Only the first page of a list
or a search counts, the request with no `page`: the next pages are the same use. A send retried
with the same `request_id` that the conversation answers as the submission it already holds counts
once. A call that was refused or failed counts nothing: a
member without a connection, an integration not allowed in a space they read, a connection that
changed mid-call, a file the provider doesn't show the caller, a file the agent can't read as text,
a send the conversation refused. `list_file_sources` reads no file and is not counted. The agent's
`read_file` of a sent file is a read of its own, so a file sent and then read by the agent counts
one send and one read.

The counts are rows of `agent_activity_daily` (migration 0365: kinds `file_list`, `file_search`,
`file_read` and `file_send`, named by the provider, `google_drive` or `microsoft_files`, which the
table checks), never [audit](audit.md) events: they are numbers per person and day like the agent's
tool calls, kept 400 days and removed with the account or the workspace
([agent-policy.md](agent-policy.md#activity)). A failure to count is logged with the use and the
provider only and never changes the reply.

### Inbound email body normalization

The email parser keeps the first eligible plain-text part. If the message has no
plain-text part, it uses the first eligible HTML part as text and strips scripts
and styles. Related MIME parts contribute body text only from their root.
Additional inline text parts are discarded. Attachments are counted and their
contents are discarded.

### IMAP connection check

The `email_imap` messages provider accepts a DNS host, port 993, a login, a folder
(defaulting to `INBOX`) and an app password. Changing the host or login requires entering
the app password again. Email has no single provider host, so this
is the one provider whose host a workspace admin supplies. The default `public` integration
egress policy rejects private, loopback and metadata addresses. Explicit host or address
allowlists and the `any` policy can permit those destinations. Those operator settings
apply across workspaces, including to mailbox hosts that workspace admins choose.
The admin check connects over verified TLS, logs in and examines the folder read-only;
it does not change the mailbox. Microsoft 365 requires OAuth and cannot use an app
password with this provider.

The server polls enabled mailboxes with an approved app target every two minutes. A
mailbox with no such app is not connected to; the server looks in its own database every
five seconds whether it has one by now, so its first poll follows the approval (or, for an
app approved before it is published, the publication) within seconds. Approving never
contacts the mail server. Failed polls retry after two minutes, doubling up to one hour; a
successful poll resets the delay. The schedule is held in memory and starts again when the
server restarts.

#### Where reading starts

An app gets the mail that the mailbox received from its approval on, and none from before it.
The start is the time of the approval, which is stored, and not the mailbox's end at the first
poll, so mail that arrives between the two is read however late that poll is: after a restart,
or once a mail server that didn't answer is back.

A mailbox is read once for all of its apps, from the earliest start among them, and each message
is then handed only to the apps approved by the time it arrived. So a second app never gets mail
from before its own approval, not after an outage and not while the first one's older mail is
still being read.

Whether a message came before an approval is told by order where the server knows it, and by time
only where it doesn't, because this server's clock can be corrected. Each integration numbers its
approvals as they are given (`integrations.mail_approvals`,
`app_integration_approvals.mail_approval`):

- A poll that reads to the mailbox's end notes the newest approval there was when it began
  (`integration_cursors.caught_up_approval`). Mail read after it came in after those approvals, so
  their apps get it whatever date it has.
- A message keeps that number and the newest approval when it was stored
  (`integration_messages.covered_approval`, `newest_approval`). An app approved later than that never
  gets it, however long it waits to be handed on.
- For an approval in between, the time the mail server got the message (`arrived_at`) is compared
  with the time of the approval.

The transaction that writes the app's record checks this again with the approval in force then. An
approval withdrawn and given again just before the write counts from the new one.

- **The approval counts, not the publication.** An app approved a while before it is published
  gets the mail that waited in between once it is live. The exception is a mailbox that another
  app reads already: what was read before the publication isn't read again for the new app.
  The connection form and the approval screen say so; publishing right after approving avoids it.
- **The first poll** searches by date from the day before the start, reads the `INTERNALDATE`
  of what it finds (when the mail server got the message) and passes over what is older than
  the start. A mail server that gives no such time fails the poll, which saves nothing.
- **Two clocks.** An approval is in this server's time and `INTERNALDATE` in the mail server's, to
  the second. If the clocks differ, an app's start is off by that much, until the first poll
  after its approval that reads to the mailbox's end: with a mail server that is behind, mail
  that arrived right after the approval can be passed over, and with one that is ahead, mail
  from right before it can be read. From then on the app gets the mail whatever date it has, a
  message moved into the folder included.
- **A clock set back after an approval.** When this server's clock ran ahead at an approval and is
  then corrected, the approval lies in the future. The first poll after the publication that reads
  to the mailbox's end moves the app's start to that poll's beginning
  (`app_integration_approvals.covers_since`): the app gets the mail that comes in after the poll,
  and may miss what came in before it. While a message that the earlier start would bring the app
  waits to be handed on, the start stays, and the next poll tries again.
- **A new contract** of an app that reads the mailbox is not a new start: publishing it, or rolling
  back to it, keeps the start of the release it replaces (`app_integration_approvals.covers_since`),
  under another slot name too. An approved draft that was never live doesn't count, and neither
  does a release whose approval was revoked or was for another mailbox.
- **Revoked and approved again.** The app starts at the new approval: mail from the time
  between isn't handed to it, whatever other approvals it has. If the live version's approval is
  withdrawn and another version that is still approved goes live, mail from in between arrives,
  because that approval was in force, unless another app read the mailbox meanwhile.
- **The app's space taken off the mailbox and given back** leaves the approval standing: mail
  from the time between is read when the space is allowed again. The same goes for an app that
  was archived. If another app read the mailbox meanwhile, that mail isn't read again.
- **Switched off and on.** The position stays, and mail that came in while the mailbox was off
  is read when it is on again.
- **Another host, port, login or folder** drops the position, since it may be another mailbox:
  reading starts at the change (`integrations.mailbox_since`) or at the approval, whichever is
  later. Any other setting, such as those for replies, and a new app password keep the position.
  When this server's clock ran ahead at the change and is then corrected, the change lies in the
  future. The next approval or poll moves it to its own time, since the change came before it. Mail
  that came in before that may be missed.
- **A new UIDVALIDITY** means the mail server has reset its message numbers. The search
  starts again on the UTC day before the last poll that reached the mailbox's end. For
  example, if that poll began on Monday and the server comes back on Thursday, the search
  starts on Sunday. If the clock was set back, the search still includes yesterday. Each
  app gets mail only from its own start. If no poll has reached the end yet, reading
  resumes from the original start.

  The cursor saves the beginning of that poll (`integration_cursors.last_full_poll_at`)
  only to choose the search date. Older versions saved the time of the last batch, which
  may have stopped partway through the mailbox. If the numbers reset before the first
  full poll after an upgrade, the poller searches from the original start so it can find
  mail still waiting in that backlog.

Two polls at once can't make a record twice: the cursor is saved with its version, and only
one of them saves, together with the messages it read.

#### Refusals and limits

A credential refusal notifies the current workspace admins once per failure streak. A successful
poll clears the streak in the transaction that advances the cursor. The notice contains no
server response or credentials.

The polling client examines the mailbox read-only, searches within bounded UID windows,
and uses `BODY.PEEK` for message content. For messages above 1 MiB, it reads bounded headers
and MIME structure for the attachment count and records `(message too large)` as the body.
The session has a time limit and a total response byte limit. Mail that exceeds the
header limit or cannot be normalized is skipped, with its mailbox UID and UIDVALIDITY
recorded in the server log.

A poll has 20 seconds in all, from connecting to the last message, and reads at most 20
messages. When the time runs out, or the connection fails, part-way:

- **What was read is kept.** The messages read so far and the position of the first one that
  wasn't are saved in one transaction, and the next poll, two minutes later, goes on from there.
  A slow server with a backlog is caught up over several polls, and no message is recorded twice.
  The arrival times of a first poll are asked for in small batches, so what is older than the
  start is passed over bit by bit too.
- **Nothing was read** when the first waiting message is the one that fails. The position stays
  and the poll counts as failed, with the longer waits above. The message is never skipped, since
  a server that is slow for a while would lose mail that way, so the mail after it waits.
- **The admins are told** when the same message stops three polls in a row: one notification
  (`mailbox_stalled`) to each current workspace admin, with the integration's name and nothing of
  the message; its UID is in the server log. Moving the message out of the folder lets the mail
  after it through at the next poll, which can be up to an hour away. A poll that saves its
  position ends the count (`integration_mailbox_stalls`), so a later stop is told again.

A poll that can't connect, sign in or search saves nothing and is only retried.

After a UIDVALIDITY change, the poller reads again from the day before the last poll
that reached the end, even after a long outage. It keeps that search date across batches.
Each date search covers at most 65,536 UIDs. Even when none match, the poller saves its
place so the next poll can search the next range.

A usable Message-ID prevents a second record while the app keeps the first record's receipt.
If the retention sweep removes a deleted record and its receipt, and the message has also
expired from the queue, a reset can import it again. Without a usable Message-ID, the
poller identifies mail by UIDVALIDITY and UID, so a reset can import it again even while
the receipt remains.

### Email replies (outgoing mail of a mailbox)

A mailbox integration (`email_imap`) can also send. Three optional settings turn it on, and
they are all or none: `smtp_host` (a DNS name, never an address), `smtp_port` (`465` or `587`)
and `from_address` (one bare address, with no display name, which must be an address the
mail server lets this login send from). Without them the mailbox only receives, and a reply
that reaches it fails with `integration_message_send_unavailable` before any connection is
made. The login and app password are the IMAP ones, so changing the IMAP host, the login or
`smtp_host` asks for the app password again: a saved password is never sent to a server an
admin only typed in.

The sender is `Service.SendMessage` of `internal/integrations`, the same entry the WhatsApp
sender has. A mailbox with the three settings and its app password reports the `email` reply
channel (`Service.ReplyChannels`, which uses the same completeness test as the send), so a
release with a `send_message` effect can be published and rolled back to; a mailbox whose
saved password the server cannot open reports none. The approval screen says what an email
reply sends and to whom before an admin approves it. The integrations list tells an admin which
mailboxes can reply (`email_replies`, [API](api.md#integrations)): on for a switched-on mailbox with complete outgoing
settings and a saved app password, and "Receives only" for one without them.

- **Recipient.** The mail goes only to the address the message arrived from, read from the
  record's receipt (`app_message_receipts.reply_to`, for this app, integration and record, channel
  `email`) when the mail is sent. If the request's address differs from the receipt, the
  receipt is missing or is not an email's, or the address is anything but one bare address
  (a control, format or line-separator character in it is refused too),
  nothing is sent and no connection is made (`integration_message_refused`). No other
  recipient, copy or blind copy exists.
- **Connection.** Port `465` is implicit TLS and `587` is STARTTLS; no other port is
  used and a connection is never in the clear, with certificates verified. The connection goes
  through the integrations' egress policy, so under the default `public` policy a
  `smtp_host` that resolves to a private or loopback address is refused. The mailbox's
  password is opened for the call only and is not in any error, log or audit row.
- **Threading.** The reply's subject is `Re: ` and the original subject (as stored on the
  receipt, cut to 200 bytes; a subject that already starts with `Re:` is kept as it is).
  `In-Reply-To` and `References` carry the customer's `Message-ID` when it is a well-formed
  `<local@host>` and are left out when it is not. Every id is checked before it is written and
  a line break in any header value is refused; a long subject is folded so no line of the
  message passes 998 bytes. The text is plain, at most 4096 characters.
- **Outcome.** SMTP has no idempotency key. A failure before the message text was
  sent (connection, TLS, sign-in, a refused sender or recipient, a refused `DATA` command) is a
  definite failure with a code (`integration_unreachable`,
  `integration_credentials_refused`, `integration_message_refused`). Any error once the text started
  to go (a write error, a lost or refused answer to the end of the text, a time limit or a
  cancellation) is an unknown outcome: the send ledger records it as such, the entry fails
  with `integration_outcome_unknown` and the message is never sent again by the server. Once the server has accepted the end of the text
  (`250`), the reply counts as sent: an error of the `QUIT` that follows is ignored. The
  mailbox is checked again once the server has granted the text (its `354` answer), before the first byte of it is written, so one disabled or removed from the
  space while the send waited on the server is not sent through (`integration_unavailable`).
  The mailbox's outgoing settings and password are read again at the same moment and must be
  what the send started with: removed or changed since, nothing is sent (`integration_unavailable`).
  The trade-off is the one WhatsApp replies have: a reply can be lost, or sent twice after a
  person chooses to send again, but never twice silently. As with WhatsApp, a revocation of the
  app's approval in the moments between the worker's last read and the mail leaving can't be
  stopped, and a crash after the server's `250` and before the entry is updated leaves the
  entry unknown and the record unstamped, never resent.
  A failure before the text goes is definite and settles the send: the entry can't be retried,
  and after the cause is fixed the person runs **Send reply** again with the text changed a
  little.
- **Sent folder.** After a successful send the server tries to add the same message to the
  mailbox's Sent folder over IMAP (the folder the server marks `\Sent`, asked for with the
  `SPECIAL-USE` return option when the server advertises it, from the ordinary list otherwise.
  The server's capabilities are asked for after the sign-in, because some servers announce
  `SPECIAL-USE` only then, and a server that refuses that command is taken at what it announced
  before; nothing is done when the mailbox has no folder marked `\Sent`), byte for byte what was
  mailed. The IMAP attempt gets at most half of the time the caller has left. This copy is best effort: when it fails the reply was still sent, the
  outcome stays a success and nothing is sent again.
- **Check.** An admin's check of the mailbox also connects to the SMTP server, signs in and
  quits, without sending, when the three settings are present. A refused sign-in is
  `integration_credentials_refused`.

The reply goes to the address the parser read from `From`. When the parser had to change that
address (it drops control and replacement characters and cuts one that is too long), the
receipt keeps no address (`unknown`) and the reply is refused, so a reply never goes to an
address the sender did not write. Receipts written before this rule are not rechecked. A
receipt is tied to its integration by ID: editing a mailbox in place to another account keeps
its old receipts, and replies to those records leave from the new account.

The receipt keeps the subject of an arriving email (`app_message_receipts.subject`, NULL for
one that arrived before the column and for other channels). It is text from the sender and is
used only as the reply's subject line; it is never logged or audited.

### OneDrive and SharePoint

The `microsoft_files` provider can browse the signed-in person's OneDrive root and
explicitly configured SharePoint libraries and read item metadata. The optional
`sharepoint_libraries` setting is a comma-separated list of up to 20 distinct Graph
drive IDs (at most 200 characters each and 2048 for the list). The Sites folder lists
those IDs and opens only configured library roots. An empty setting lists no libraries.
The list controls library discovery and scoped search. Direct folder, metadata,
and content requests use the signed-in person's delegated Graph permissions,
including for a valid item ID in a library outside the list. Limit Microsoft
access through the user's OneDrive and SharePoint permissions and control TaskTo
access through the integration's allowed spaces.
Shared-with-me navigation, provider-specific web controls, and live tenant
verification remain open.

The reader uses the documented [drive children](https://learn.microsoft.com/en-us/graph/api/driveitem-list-children?view=graph-rest-1.0),
[item metadata](https://learn.microsoft.com/en-us/graph/api/driveitem-get?view=graph-rest-1.0)
routes. Paging extracts only a skip token and rebuilds the Graph request.

Microsoft Files OAuth requests delegated `User.Read` (required by
Graph's `/me`), `Files.Read.All` and `Sites.Read.All`, plus `openid`, `email` and
`offline_access`. Microsoft describes the two delegated read permissions as limited to
what the signed-in user can access and as not requiring admin consent by default; tenant
consent policies can still require an administrator. `organizations` admits work or school
accounts, `common` also admits personal Microsoft accounts, and a tenant GUID restricts
sign-in to that tenant. Set `client_id` to the Entra app's application ID and configure
its `client_secret` through the integration's credential form. The Entra app must support
the selected account types and register `<public-url>/oauth/callback` as a web redirect URI.

Before rolling back to a TaskTo version without Microsoft Files, remove its
integrations while running a version that supports them if you want to discard
their local connections. The old binary cannot use or update the Microsoft Files
integration, but a rollback can leave its sealed connection tokens in the database.
Revoke the grants in Microsoft Entra or the connected Microsoft account to end
provider-side consent. Deleting an integration in TaskTo removes local connections.
See Microsoft's [user API permissions](https://learn.microsoft.com/en-us/graph/api/user-get?view=graph-rest-1.0),
[permissions reference](https://learn.microsoft.com/en-us/graph/permissions-reference), and
[identity platform endpoints](https://learn.microsoft.com/en-us/entra/identity-platform/v2-protocols-oidc).

### Microsoft Files search

The Microsoft Files adapter can search the signed-in person's OneDrive using
Graph's delegated driveItem search (work or school and personal accounts). It can also
search one known SharePoint library drive at a time via `/drives/{drive-id}/root/search`.
The drive is supplied by the caller, validated, and used with each result's item ID; a
conflicting parent drive ID is refused. Search runs within one library at a time.
The shared Files search route accepts the configured library root ID as the optional `scope`
query parameter. Scoped continuation tokens carry a query and scope digest to detect
accidental reuse. Every request still checks access and the configured roots. The agent's
`search_files` tool also accepts `scope`. Pass the returned `next` as `page` with the
same query and scope, and pass item references to `read_file` unchanged.
Results and response size are bounded, and paging rebuilds the request using only
the skip token. The reader escapes the OData search term before encoding it as one
path segment. The web Files pane still needs a library search control.
SharePoint-wide search remains unfinished:
Microsoft Search's documented driveItem examples include results without
`parentReference.driveId`, which is required to address an item with the existing
Graph identity. A reliable way to obtain that identity is needed before enabling
that surface. The Microsoft Search query API also does not support delegated
personal Microsoft accounts.

References: [driveItem search](https://learn.microsoft.com/en-us/graph/api/driveitem-search?view=graph-rest-1.0),
[Microsoft Search for files](https://learn.microsoft.com/en-us/graph/search-concept-files), and
[search query permissions](https://learn.microsoft.com/en-us/graph/api/search-query?view=graph-rest-1.0).

### Microsoft Graph content downloads

Set `download_hosts` to a comma-separated list of up to 20 exact HTTPS download
hostnames, without spaces. Choose the hosts for the deployment. Microsoft documents
a preauthenticated redirect but does not publish a closed inventory of download
hosts. Use DNS hostnames only. The provider refuses wildcards, URL paths, ports,
and suffix matches.
The same integration egress policy applies to both requests, and should allow only
public addresses in production. Graph's authorization is sent only to Graph; the
approved download request has no authorization header and cannot redirect again.
Responses are bounded by the caller's limit. See Microsoft's [download content
API](https://learn.microsoft.com/en-us/graph/api/driveitem-get-content?view=graph-rest-1.0).


### WhatsApp (Meta Cloud API)

#### Two of Meta's rules to know before you connect

Both changed in 2026. Meta's pages below were read on 2027-01-01. Meta can change them, so read them again before you rely on this.

**General-purpose AI assistants.** Meta's [terms for the WhatsApp Business Platform](https://www.facebook.com/legal/Meta-Terms-for-WhatsApp-Business-Platform) (section 4.7, last modified 2026-09-23) bar providers and developers of AI from using the platform, directly or indirectly, when the AI is the main thing offered and not incidental. General-purpose assistants are one of the named examples. Meta alone decides who is an AI provider and when the AI is the main thing, and section 5.3 lets it suspend or end an account's access for a breach. Its [page for AI providers](https://developers.facebook.com/documentation/business-messaging/whatsapp/pricing/ai-providers) allows general-purpose assistants only where the law requires Meta to. It lists the markets by the country of the WhatsApp user who gets the message: Brazil, the United Kingdom, Türkiye, the European Union countries, Iceland, Liechtenstein and Norway. A provider applies to Meta for access there. Meta charges it for each service message to users in Brazil and the United Kingdom, at rates on that page, and doesn't charge it in the other listed markets. So don't connect a number in order to offer a general-purpose assistant on WhatsApp outside those markets. taskto can't tell you whether Meta counts your use as one: ask Meta if you aren't sure.

**Replies cost money after the first 1,000.** A reply an app sends with `send_message` is what Meta calls a service message: free-form, and inside the 24 hours after the customer's last message. By Meta's [pricing page](https://developers.facebook.com/documentation/business-messaging/whatsapp/pricing), since 2026-10-01 each business phone number has 1,000 delivered service messages a month free, and Meta charges for each one after that, at a rate that depends on the market. Unused ones don't carry over. Without a payment method on the account that sends them (Meta's page calls it the Messaging account), Meta stops delivering service messages once the free ones are used. Add one in Meta's [Billing Hub](https://business.facebook.com/latest/billing_hub/) before you rely on replies. taskto doesn't count these messages or read Meta's delivery statuses, so if Meta accepts a reply and then doesn't deliver it, taskto still marks the reply as done. The pricing page also lists what stays free, such as conversations that start from an ad that opens WhatsApp, and eligible governments and non-profits.

#### Connect the number

Create a Meta business app with the WhatsApp product and a WhatsApp Business account and test phone number. Create a business System User token with `whatsapp_business_messaging` and `whatsapp_business_management`, and obtain the app's App secret. In taskto, connect the Meta messages integration with that token, App secret, the WhatsApp **phone number ID**, and Graph API version `v27.0`. Allow the spaces containing the intended app; approve and publish an app with a messages slot connected to this integration.

Set the server's public URL and configure its reverse proxy to forward both `GET /hooks/*` and `POST /hooks/*`. In the Meta app's WhatsApp webhook configuration, enter the callback address and verify token shown in taskto, verify the subscription, then subscribe to the `messages` field. With the System User token, call `POST /v27.0/{WABA_ID}/subscribed_apps` on Graph to subscribe the app to the WhatsApp Business Account. Check that `GET /v27.0/{WABA_ID}/subscribed_apps` lists the app. Use the business account ID for these calls. Send a text from a permitted test recipient to the test number and confirm a record appears in the approved app. To reply, add a `send_message` effect to the app ([Replying](#replying-the-send_message-effect)), approve and publish it, and run it on a record whose message arrived within 24 hours. Production use also requires Meta's app review, business verification and number setup as applicable. Never put the access token or App secret in a card or log.

The adapter checks Meta's `X-Hub-Signature-256` HMAC with the app secret and accepts the previous secret during rotation. It ignores messages older than seven days, delivery statuses, and other phone number IDs; message IDs deduplicate retries. Media is represented as one attachment without downloading it. When Meta supplies only a business-scoped sender ID, taskto keeps it as a `bsuid:` address. To receive messages from a different number, create a separate integration so queued messages remain tied to the original number. Replies go to a WhatsApp phone number or to a business-scoped `bsuid:` contact ([Replying](#replying-the-send_message-effect)); a reply to a phone number never uses the `recipient` field.

#### What the adapter was written against (Meta)

Graph API `v27.0`, the current version in Meta's [Graph API changelog](https://developers.facebook.com/docs/graph-api/changelog/) checked 2026-12-02; WhatsApp Cloud API webhook `messages` payload and subscription verification. Live acceptance requires the Meta configuration above and a real test message; synthetic tests do not verify Meta account setup.


### Instagram direct messages (Meta)

Connect a Meta integration with the Instagram professional account ID, access token and app secret; at least one of the WhatsApp phone number ID and Instagram account ID is required. For Instagram Login, configure the Instagram product and grant `instagram_business_basic` and `instagram_business_manage_messages`. Subscribe to the `messages` webhook field using the callback address and verify token shown in taskto, and subscribe the professional account as described by Meta. With Facebook Login, the professional account must be linked to a Facebook Page and the applicable permission is `instagram_manage_messages`. Meta App Review and the appropriate access level are required for accounts beyond the app's own testers. Allow the space and approve and publish its app's messages slot as above.

The adapter accepts messages only for the configured account, ignores echoes and deleted messages, and counts attachments without downloading them. Sender names are not kept. Replies to Instagram are described under [Instagram replies](#instagram-replies). You can add an Instagram account to an existing WhatsApp integration for the same Meta app. Once set, a receiving account stays fixed to keep queued messages tied to that account.

If an approved app excludes Instagram from its channel choices, it refuses the
record and notifies workspace admins. Include Instagram in the app's channel
choices before enabling DM delivery to that app.

Before rolling back to a version without Instagram support, pause the Instagram
subscription in Meta and drain queued DMs on the current version. During a
mixed-version rollout, route Instagram callbacks to a version that supports
them. Earlier versions can acknowledge a signed Instagram callback without
storing its messages and reject Instagram settings on edits. Resume the
subscription after upgrading and confirm a test DM creates a record.

#### Instagram replies

A reply to a direct message is sent through Meta's Instagram API with Instagram Login: `POST
https://graph.instagram.com/v27.0/<instagram_account_id>/messages` with `Authorization: Bearer <access token>` and the
body `{"recipient":{"id":"<Instagram-scoped ID>"},"message":{"text":"..."}}`. The account ID in the path is the
integration's own `instagram_account_id` (the account that received the message), never a value from the record. The
recipient is the address the receipt of the record holds (`ig:<id>`), checked as for WhatsApp. The text must be valid
UTF-8 and at most 1000 bytes (the contract's `max_length` counts characters, so a longer text that fits in it is
refused, with nothing sent). The answer must be `200` with a `message_id` (and the same `recipient_id`, when it gives one)
to count as sent.

What an integration needs for this, and why it is narrower than for WhatsApp:

- The token used must be an **Instagram User access token** with `instagram_business_manage_messages`, for a person who may
  send from the professional account. On an Instagram-only integration that is its `access_token`. The WhatsApp System User
  token is a different token, so an integration that also has a WhatsApp phone number ID keeps its `access_token` for WhatsApp
  and takes the Instagram token in the optional secret `instagram_access_token` (write-only like the others, sealed with the
  server key bound to the integration and the name, never audited, shown as "set" or "not set"). It is accepted only when
  the integration has both an Instagram account ID and a WhatsApp phone number ID, can be given in the request that adds the
  second account, and can be replaced but not removed. Each token goes in its own field: the two may never be equal, and one
  request can't put the stored token of one channel in the other's field. Adding a WhatsApp phone number ID to an
  Instagram-only integration requires a new `access_token` (the WhatsApp one), different from the stored one
  (`integration_secret_required`); to keep Instagram replies the same request sends the old Instagram token as
  `instagram_access_token`, because otherwise the integration has none until one is set. If a stored token can't be opened
  (for example after the server key was lost), a request that replaces only the other one is refused with
  `integration_secret_unreadable`, so replace both in one request. An unreadable Instagram token affects only Instagram: WhatsApp
  replies, the channel list of WhatsApp and signed incoming messages keep working, and the integration's check reports the secret.
  Changing either token is recorded in the audit log as `provider_secret`, as the other secrets are, without any value.
  Before rolling back to a version that doesn't know `instagram_access_token`, replace it if it can't be opened: such a
  version refuses an unreadable stored secret for the whole integration, WhatsApp included.
  The WhatsApp account ID and the Instagram account ID can't be changed once set, so a different one is a new integration.
- Each send uses only its own channel's host and token: WhatsApp sends the `access_token` to `graph.facebook.com`, Instagram sends
  its token to `graph.instagram.com`, and the client of each send refuses the other host. An integration that has both accounts
  owns both hosts; one with a single account owns only that account's. A token of the wrong kind (for example a Facebook Page
  token) is refused by Meta (code 190) and the entry fails with `integration_credentials_refused`. A queued reply uses the token
  held when it is sent, so a rotation between queueing and sending is used by it, as for WhatsApp.
- Facebook Login (a Page access token on `graph.facebook.com`) is not supported.

Meta delivers a reply only after the customer has written to the account, inside the standard messaging window ("for
most user actions, it lasts 24 hours"; 7 days from the first message after a Click-to-Direct ad, and a separate 7-day
Human Agent window for tagged replies, which taskto doesn't use). taskto does not count the window: Meta refuses a
reply outside it. Meta's [Messenger Platform error table](https://developers.facebook.com/docs/messenger-platform/error-codes)
lists code 10 with subcodes `2534022` and `2018278` as "sent outside of allowed window", `100`/`2534014` "No matching
Instagram user" and `200`/`2534041` "The account owner has disabled access to instagram direct messages"; the table does
not say which of these an Instagram Login call returns, so they are accepted as a refusal only in a `4xx` answer with
that exact code and subcode, as `integration_message_refused`, and code `190` as `integration_credentials_refused`. Any
other answer, a `5xx` that carries one of these codes, an unreadable body, a `200` without a usable `message_id`, a `200` whose `message_id` contains the token used for the call
(nothing of it is kept) and a lost connection leave the outcome unknown (`integration_outcome_unknown`, never sent again), exactly as for WhatsApp.
Live acceptance, including which error a closed window returns, is a separate check with a real account.

#### What the adapter was written against (Instagram)

Graph API `v27.0`; Meta's [Instagram Login messaging API](https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/messaging-api/) and [webhooks documentation](https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/webhooks/), checked 2026-12-02. Replies: Meta's [Instagram Login messaging API](https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/messaging-api/) (endpoint, host, token and body, checked 2026-12-03), the [Messenger Platform for Instagram, send a message](https://developers.facebook.com/docs/messenger-platform/instagram/features/send-message) (the Facebook Login variant, not used) and the [error table](https://developers.facebook.com/docs/messenger-platform/error-codes), checked 2026-12-03. Live acceptance requires a configured professional account, subscription and a real test DM and reply; synthetic tests cannot verify Meta setup.
