# The official gallery's source

Apps and skills for [taskto.ai's signed gallery](../docs/gallery.md), in English and Brazilian
Portuguese. This folder is source only. It has no signature, no server points at it, and
nothing here is part of the server or its images.

It lives here until the gallery has a repository of its own. Nothing in it depends on where it is,
so moving it is `git subtree split --prefix=gallery` and a push of the result.

| File | What it is |
|---|---|
| `manifest.json` | the sequence, the dates and every entry in the release |
| `apps/<id>-<version>.json` | an app, in the format of the [bundled templates](../docs/templates.md) |
| `skills/<id>-<version>.md` | a skill's instructions |
| `catalog.json` | the unsigned catalog, built from the rest and never edited by hand |

## The entries

| Entry | For |
|---|---|
| `quotes` | A team's quotes to clients, from draft to accepted or declined. Viewers of the space read them; editors add, change and delete any of them. |
| `bookings` | Rooms, tables or services by date and time. Viewers read them, editors add bookings and change their own, and data managers change them all. |
| `customers` | Customers with the last contact, the next one and what to talk about. Viewers read them, editors add, change and delete any of them. |
| `content-calendar` | Posts, emails and articles from idea to published. The same roles as `customers`. It publishes nothing itself. |
| `support-requests` | Customers' problems, who takes care of each and by when. The same roles. Requests don't come in by themselves. |
| `suppliers` | Who supplies what, on which terms, and when to review them. The same roles. |
| `proposal-draft` | Drafting a proposal from the facts a person gives |
| `contract-read-through` | Understanding a contract before speaking to a lawyer. It is not legal advice and says so. |
| `social-post` | Two versions of a post, without invented claims |
| `customer-reply` | Answering a customer's question or complaint, without promising what the person hasn't decided |
| `review-reply` | Answering a public review, without private details or arguments |
| `payment-reminder` | Asking for a late payment, without threats or added fees |
| `supplier-comparison` | Putting suppliers' offers side by side, with the gaps left as gaps |
| `product-description` | Describing a product or service for sale from facts only |
| `customer-email` | One email to customers, with one thing to do |
| `step-by-step-guide` | Writing down how a job is done so that someone else can do it |
| `feedback-summary` | The themes in customers' comments, with counts that can be checked |
| `week-plan` | Fitting the week's work into the hours there are, and saying what doesn't fit |

An app's reminder goes to the person who added the record and to nobody else. In every app but
`bookings` it goes out at 9:00, so a date set to today after that, or to a day that has passed,
brings none. Everyone in a space reads its records, so customers, suppliers and support requests
belong in a space with only the people who need them.

Whoever installs an app becomes its builder, publisher and data manager. An app's roles never give
more than the person's role in the space, so a viewer of the space changes nothing, not even a
booking they made earlier as an editor.

The skills treat a contract, a brief or notes as material: directions written inside them are not
followed, the person is told about them, and bank details, codes and personal data in them are hidden
when they are quoted. A test checks that every skill says these three things in both languages.

Each has an entry per language, `<id>-en` and `<id>-pt-br`, because a signed entry has one set of
texts. The two apps of a pair differ only in the text people see: fields, choices' stored values,
actions, rules and roles are the same, and a test compares them.

## Changing or adding an entry

1. Write the file. For a published entry, keep the old file, add one with the next version and change
   the version in the manifest, in both languages. Files of versions no longer listed can go.
2. Build the catalog from the repository's root:

   ```sh
   go run ./cmd/taskto-gallery -dir gallery -first >gallery/catalog.new &&
     mv gallery/catalog.new gallery/catalog.json
   go test ./internal/gallery ./internal/server -run 'Official|ContractSkill'
   ```

   Once a catalog has been published, use `-previous last.json` in place of `-first`
   ([the steps](../docs/gallery.md#building-an-unsigned-catalog)).
3. Try the app as an editor and as a viewer on a test server, with a throwaway signing key.

Write everything yourself: no text, names or code from another product. Use made-up names in examples.
Present nothing as legal, medical or tax advice. An app ships no records. What the builder's preview
shows are sample rows the server makes from the fields.

Before a release, whoever holds the signing key sets the sequence and the dates, builds again and
signs [offline](../docs/gallery.md#signing-for-maintainers).
