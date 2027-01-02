# The demo company

`taskto-demo` fills an empty workspace with a made-up company, **Alderfrost Kitchen Services**, so
TaskTo can be shown to someone, tried out or photographed with believable content. It installs and
repairs the kitchens of restaurants, cafés and schools.

Everything in it is invented. The addresses end in `.example`, a domain that is reserved and never
receives mail, and the loader refuses any other.

## Load it

From the TaskTo checkout, build the tool and get the [official gallery](https://github.com/taskto-ai/gallery)
at the commit used by [CI](../.github/workflows/ci.yml).

```sh
go build -o bin/taskto-demo ./cmd/taskto-demo
git clone https://github.com/taskto-ai/gallery.git ../gallery
git -C ../gallery checkout --detach "$(awk '/repository: taskto-ai\/gallery/ {getline; print $2}' .github/workflows/ci.yml)"
export TASKTO_GALLERY_SOURCE="$(cd ../gallery && pwd)"
```

The loader reads the demo's apps and skills from this local checkout before it creates passwords
or contacts the server. Choose one of the two ways in.

**On a server that is in use**, the company gets a workspace of its own beside the others:

1. Create a new workspace named exactly `Alderfrost Kitchen Services`, and leave it empty.
   If only the final "s" is missing, the loader corrects the name once it has checked the rest.
2. In it, invite `maya@alderfrost.example` as an **admin**, and copy the link.
3. Save the link in a file, and run:

```sh
bin/taskto-demo -url https://taskto.example.com \
  -invite-file ~/demo/invite -passwords ~/demo/passwords.json -remove-inviter
```

`-remove-inviter` takes the person who sent the invitation out of the demo workspace at the end, so
that their name isn't in the demo. They lose access to that workspace only.

**On a new server** that nobody has set up, the company becomes its first workspace:

```sh
bin/taskto-demo -url http://127.0.0.1:8080 \
  -setup-token-file ~/demo/setup-token -passwords ~/demo/passwords.json
```

| Flag | What it does |
|---|---|
| `-passwords` | The people's passwords, as JSON. The file is made with random ones, readable by you only, when it isn't there. Keep it outside the repository |
| `-repo` | The TaskTo checkout with `demo/`. The current directory by default |
| `-gallery` | The gallery checkout with `manifest.json`, `apps/` and `skills/`. Defaults to `TASKTO_GALLERY_SOURCE` |
| `-today` | The day the story is told on, `YYYY-MM-DD`. Today by default |

The tool speaks to the server's [API](api.md) only, as a person in a browser would. It needs `https`
for a server on another machine.

## What the loader never does

- It fills **new, empty workspaces only**. One with another name (a missing final "s" aside),
  a shared space or other members is refused: nothing is added to it, and Maya, who had to join to look, leaves it again. Her account stays.
- It removes **only the person who was there when it began**, and only with `-remove-inviter`.
- It never changes or deletes an earlier copy.
- It sends no mail, and adds no AI service, coding agent or computer.

For the invented people only, it confirms the notice about what admins see and closes the setup checklist, so
neither covers the first screen.

If it stops half way, delete that workspace and start again with a new one. On a new server, whose first
workspace can't be deleted, start again with an empty data directory.

## Show it

Sign in as **Maya Okafor**, the operations manager, in a browser profile of its own. She belongs to
demo workspaces only, so nothing else on the server can appear on the screen.

| Person | Role | Spaces |
|---|---|---|
| Maya Okafor | Operations manager, admin | All |
| Daniel Reyes | Founder | Company, Sales, Finance |
| Priya Nair | Service coordinator | Company, Service |
| Tom Whitlock | Lead technician | Company, Service |
| Lucía Fernández | Sales | Company, Sales |
| Sam Bouchard | Bookkeeper | Company, Finance |

One story runs through the content: **Juniper Street Bistro opens in two weeks, and its walk-in
cooler is failing for the second time.** The answer is spread over the cooler's manual, the last visit
report, the quote and the supplier's terms, so the agent has something real to find. The agent needs
an [AI service](agent-providers.md) in the workspace.

Tom can't open Sales or Finance. The loader checks that at the end of every run.

The story in five steps, about ten minutes with the talking:

1. **Ask.** As Maya, in a new chat: "What do we know about the cooler at Juniper Street?"
2. **Act.** In the same chat: "Make a job for Tom tomorrow and draft a message to the customer." Then open
   Boards and choose **Service jobs**: Boards opens on Maya's own empty board the first time.
3. **See it on site.** As Tom, on a phone: Inspections → New inspection. Choose Fail, add a photo and sign.
   The failure becomes a card on Service jobs.
4. **Build.** As Maya: Apps → Build an app, "I need an app to log refrigerant refills", in the team space
   Service. The draft takes about a minute.
5. **Trust.** As Tom: Finance isn't listed, and "What is our margin on the Juniper Street job?" finds nothing.

Keep the order: after step 3 the agent may update the failed inspection's card in step 2 instead of adding
a job. Sign Maya in on one browser only, because her open pages follow her to every browser she uses. A few
more real questions beforehand fill her list of conversations, such as "Which invoices are still open, and
which one should Sam chase first?"

## Start fresh

Dates in the content are relative, so the bistro always opens two weeks after the day it was loaded.
The server stamps everything with the time it was loaded, so load a new copy before showing it again
after a while: create another workspace, invite Maya, and use the **same passwords file**. Then
[delete the old workspace](install.md#deleting-a-workspace). Maya sees both in the workspace switcher until
you do.

## Change the content

The content is in [`demo/alderfrost/`](../demo/alderfrost/company.json): `company.json` has the people,
and each space has a folder with `space.json` (boards, cards, apps, records) and its documents in
`docs/`. Apps come from the [templates](templates.md) and from the [official gallery](https://github.com/taskto-ai/gallery).

Text can use these placeholders:

| Placeholder | Becomes |
|---|---|
| `{{date:+3}}` | The date three days later, `2026-01-15` |
| `{{day:-2}}` | The day two days earlier, `Monday, January 12` |
| `{{at:-2 09:30}}` | That day at 09:30 UTC, for a captured time |
| `{{year}}` | The year |
| `{{name:tom}}`, `{{mention:tom}}` | A person's name, or a mention that notifies them |
| `{{signature}}` | In a signature field, a drawn signature of whoever adds the record |

A relative date that falls on a weekend moves to the next working day, or to the one before for a day in
the past. Today stays today. `go test ./internal/democompany` checks the placeholders, the links between
documents, and that every file is listed.
