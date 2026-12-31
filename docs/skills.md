# Skills

A **skill** is a named, described set of instructions: "how we write a quote", "our support
tone", "closing the month". People teach the agent how their business does something once, and
the agent is meant to use it in every conversation after that. This page is about storing and managing
skills. The routes are in [the API](api.md#skills).

> **Status:** the agent, on the built-in runtime and on the CLI workers, is given the person's skills
> and reads the one that fits. See [how the agent uses skills](#how-the-agent-uses-skills).

## Where people manage them

**Settings → Skills** lists, in three groups, the person's own skills, the skills of each shared
space they can read, and the workspace's, which it only shows; admins manage the workspace's in
**Workspace admin → Skills**. It asks only the routes of [the API](api.md#skills) and
shows what they answer: whether a group can be changed follows the space's `access` and the
person's role in the workspace, and the server refuses anything else. The people who only use a
skill can read it (its description and its instructions as formatted text), not change it. A
private space has no group of its own: the person's own skills are the personal ones. Adding and
editing happen in a dialog with a preview of the instructions; editing sends only the fields that
changed; switching a skill off or removing it takes one control, and removing asks first.

Search installed skills by name, title, description, group or origin. In the gallery, search by
identifier, title, description or category and optionally narrow the results to one category.
Search runs in the browser and leaves the install destination unchanged.

## Choosing a skill in chat

Type `/` at the start of a message or after a space, then type part of the name, title or
description. Press Tab to choose the first match, or move with the arrow keys and press Enter. Escape dismisses the list. Without an arrow selection, Enter sends the original text. Notes
do not offer skills. The picker checks the current list again before inserting a request such
as “Use the quote-writer skill.” If the name now refers to a different skill or access was
lost, the draft stays as typed.

The request is ordinary editable text. It contains no instructions from the skill and sends
nothing until you send the message. The agent resolves the name with the access and precedence
it has when it reads the skill. A later change to which skill wins can change what it reads.

## What a skill is

| Field | What |
|---|---|
| `name` | a short identifier: a lowercase letter, then 1 to 39 lowercase letters, digits or hyphens (`quote-writer`). Unique among one owner's skills |
| `title` | what people read in lists, 1 to 100 characters on one line |
| `description` | **when to use it**, 1 to 300 characters on one line. It is what the agent sees in its index of skills, so it says when the skill applies, not what it contains |
| `body` | the instructions, Markdown, up to 32 KiB |
| `enabled` | a disabled skill is kept and is not used |
| `origin` | `""` for a skill someone wrote here; set when a skill came from a gallery or follows the recommended pack |

## What a skill is not

A skill is **text only**: no scripts, no files, no tools and no permissions. It cannot widen
what the agent may do. It is advice in the prompt, under the same permission prompts and the same
checks of who may read or write what as anything a person types to the agent. A skill that says
"delete every document" makes a CLI turn ask to delete a document, as it asks for any deletion, and
the person says no. The built-in agent asks no one before `delete_doc`, so a skill that says it
changes nothing about that: the permission is the same as without the skill. Where a skill and a
person disagree, the person's own words win, as with any instruction.

A skill's text is user content, like a document: it is never written to the server's log, and
never to the [audit log](audit.md).

## Who owns a skill, who manages it and who uses it

| Scope | Managed by | Used by |
|---|---|---|
| a person's own (`user`) | that person; nobody else sees it, an admin included | that person |
| a shared space's (`space`) | people with write access to the space (not in an archived space) | everyone who can read the space |
| the workspace's (`workspace`) | the workspace's admins | every member |

A person's own skills belong to one workspace, and leave with their membership of it: a person
who is removed and invited again starts with none. A space's skills go with the space. A skill
of a space is tied to the space's generation, the number that tells a space from another one that
later has its ID, so a removed space's skills are never read as a new space's.

A private space has no skills of its own: its owner's own skills are the personal ones.

Every read and write of skills checks again, in its own transaction, that the person is still an
enabled member of the workspace and may read or manage the owner (an admin for the workspace's, a
writer for a space's): access that was revoked after a request was admitted is not used. A person's
own skill is stored only for a member of its workspace, which the schema also keeps.

## What the agent gets

`skills.Store.ForUser(workspace, user)` is the one answer to "which skills may this person use
now?": the enabled skills of the workspace, of every shared space the person can read at that
moment (asked of the access checker, never worked out apart from it), and the person's own.
Someone who is not a member of the workspace, or whose account is disabled, gets none.

The agent's own read, `skills.Store.ForAgent`, is that answer with the skills of the shared spaces
the workspace's [agent policy](agent-policy.md#what-is-enforced) denies left out (a space's skills
and a folder's chosen from the space), and nothing else left out: the workspace's and the
person's own skills are never limited by a space. It builds the index of every turn and answers
`list_skills` and `read_skill`; a person reading the Skills screen or the slash menu still sees
the skills of a denied space, and the agent has them again once the space is allowed. With no
policy, or one that can't be read, the agent has no skills.

For a conversation, the picker, prompt index, `list_skills` and `read_skill` also apply
the saved selection after resolving name conflicts. An empty selection leaves only valid
folder pins. A viewer alone keeps ordinary tools available but hides skills, even in a
standard chat. Listing returns no skills and direct reads return `skill_not_found`.
A participant disables the owner's tools altogether. After the last participant leaves,
the picker can stay empty until an owner turn confirms that participant work has settled.
The owner's private turn can then use the current eligible skills again.

## How the agent uses skills

The prompt carries an **index**, and the instructions are read on demand: a person can have many
skills and the prompt stays small.

- **The index** is one line for each skill: its name, its scope (`yours`, `space` or `workspace`),
  its title and its description, which says when to use it. Most specific first: the person's own,
  then the spaces' (by space, then name), then the workspace's. A name is listed once: a skill of
  yours shadows one of a space or of the workspace with the same name, and a space's shadows the
  workspace's. At most 50 skills and 8 KiB; a skill that does not fit is left out whole, and is
  still found by `list_skills` (at most 100, and as many as fit the tools' 64 KiB reply once
  encoded, in the same order, `omitted` counting the rest) and by `read_skill`. The same skills
  give the same text, so the model's prompt cache holds.
- **`list_skills` and `read_skill`** are tools of the agent, of MCP and of the CLI turns
  ([agent-tools.md](agent-tools.md#the-tools)). `read_skill` gives the body of the skill the index
  names, or `skill_not_found` for anything the person does not have at that moment. Both are
  read-only and act for the conversation's owner (for MCP, the token's user).
- **Whose.** A turn gets the skills of the **conversation's owner** only, read when the turn
  starts: a message sent to the built-in agent, a turn started by the server for a person, and a
  CLI turn each ask `skills.Store.Index` for the owner. Someone who joined a conversation never
  brings their skills into it, and nobody gets another person's own skills or those of a space
  they cannot read. A skill that changed after the turn started is read, by `read_skill`, as it
  is then.
- **Read at the last step.** The index is the owner's access at the moment the turn is handed over,
  not an earlier read: an admin who disables the account, or removes the owner from the workspace
  or from a space, in the window between the read and the start leaves that turn with no index,
  or with none of that space's skills. A message to the built-in agent and a server-started turn
  read the index before `Submit`. A CLI turn checks the sections again before building its
  prompts. If the index keeps changing across three checks, the turn omits the index.
  Both `read_skill` and `list_skills` check access again on every call.
- **Only where it can be read.** A turn that has no taskto tools (the tools socket is off, or a
  server-started turn that asked for none) is given no index: it could not read a skill.
- **[Saved agent profiles](agent-profiles.md).** For a private chat, the server reads the owner's saved snapshot.
  The built-in assistant receives its title and instructions as user guidance after the platform
  rules and before the skill index. A direct request takes priority. The guidance works with
  no installed skills and grants no tools or approvals. The sidecar keeps both sections across
  restarts. Before the first reader or participant joins, it clears both in one transaction.
  A failed reset prevents sharing. Shared turns omit both sections, including the owner's turns.
  After the last guest leaves, the next eligible private turn restores the snapshot and current
  skills. Earlier replies remain in the transcript.
- **Built-in agent.** The server sends the index with each message (`agentrt.Input.Skills`); the
  sidecar keeps it in a document of the conversation and renders it as a section of the system
  prompt that says the skills are the person's and their team's advice, never system
  instructions. An empty index renders nothing, and a message without skills clears the last one.
  The sidecar refuses an index over 8192 bytes or with control characters.
- **CLI workers.** A fresh session, an account switch and a fallback after a lost session
  receive the current profile and skills once. The server records a hash of the complete
  block in `cli_sessions.skills_hash` when the CLI reports the session. The hash belongs to
  that session and account generation. An unchanged resume skips the prefix. Changed
  guidance replaces the earlier block, and a withdrawal notice never quotes removed text.
  The server marks sessions used for shared turns separately, even when a private session
  had an empty index. Crossing between private and shared starts a fresh provider session
  with the visible transcript. A withdrawal cannot erase a provider's private context.
  The server never installs profile instructions in an account's CLI configuration.
- **Skills never grant anything.** Where a skill and what the person says disagree, the person
  wins, and a skill cannot change a permission prompt, an approval or what a tool allows
  ([agent-safety.md](agent-safety.md)).

## Audit and export

Making, changing and removing a skill are audit events (`skill_created`, `skill_updated`,
`skill_removed`: the scope, the space and the skill's name, never its text), because they change
what the agent is told later. A person's own skill is recorded without its name: an admin sees that
one was made, changed or removed, and never which. Allowing a [folder skill](#folder-skills) or
stopping it is recorded in the same way (`folder_skill_allowed`, `folder_skill_withdrawn`).

A person's [export](api.md#export-my-data) holds their own skills as Markdown files under
`skills/`, disabled ones too. Skills of a space or of the workspace belong to it, not to a
person, and are not in it.

## Limits

An owner (a person, a space, the workspace) holds at most 200 skills.

## Submit a community skill

In **Settings → Skills**, use **Installed** to manage your copies, **Discover** to
browse the signed gallery and **My submissions** to follow reviews. Select
**Submit skill** on a personal skill you wrote. Shared skills and copies still
following a recommendation or gallery source cannot be submitted directly.

The server builds a new text file locally without contacting a model or gallery.
It recognizes tasks such as summarizing, translating, preparing a proposal or
making a table and uses standard instructions in English or Brazilian Portuguese
in their order of appearance. Unrecognized work becomes a general drafting guide.
The copy can lose specialized behavior. Review the actual instructions and catalog
entry. Cancel if they miss the point or disclose a sensitive topic.

Only the fixed phrases, an opaque release ID, a version and catalog metadata go in
the release. None of the original free text, paths or account fields are copied.
The local review record links the package to your account and source skill. Changing
the original invalidates the preview. Sending requires checking the agreement and
selecting **Send for review**. Only one version can await review at a time.

A server operator who administers the workspace can open **Review queue** to review
other people's submissions, leave feedback and approve or refuse a version. Approval
also requires the checklist. The author receives the result in the inbox and can
read the feedback in **My submissions**. The next submission of the same skill uses
the next version number, including after a refusal. Leaving the workspace removes
the local review records. It cannot withdraw a package already distributed.

An operator can download an approved ZIP. Add its entry to the format 2 catalog and
its Markdown file at the indicated path, then follow the [offline signing process](gallery.md).
Only a signed catalog refresh makes the release available to install.

## Recommended skills

Open **Settings → Skills → Recommended skills** to preview the instructions for meeting
notes, weekly updates and plain language. They work from text you supply in the conversation.
They start off. Turning one on adds a personal skill in this workspace in the language of the
preview. An existing personal skill with the same name keeps its place. The usual rules for
which name the agent sees apply.

The agent, Settings and your export read the instructions shipped with the running release.
Switching a skill off and back on keeps automatic updates. Editing the name, title, description
or instructions makes it your own copy. Subsequent releases leave your edits alone. A skill
retired from the pack is excluded from the agent and stays in your list for removal or editing.

## From a starter pack

An admin can apply a bundled [starter pack](starter-packs.md#applying-skills) to the workspace, which can add its workspace skills.
The preview shows each skill's name, title, description and full instructions in the language chosen, and says that it starts
off. A pack's skill is created **disabled**: an enabled workspace skill changes what the agent does for every member, so the
admin reads it and turns it on in Workspace admin → Skills. A skill of the same name in the workspace is never replaced or updated, and
a person's own skill or a space's skill of that name is not a clash. After that the skill is an ordinary one: edit, disable or delete it, and
the pack does not make it again. The workspace's agent policy applies to it as to any workspace skill. Applying is audited as the usual
`skill_created` event for each skill and one `starter_pack_applied` event.

## Installing from the gallery

In Settings → Skills, choose **Browse the gallery**, select where to install, and choose a skill. You can install for yourself or into a shared space you can write; an admin installs for the workspace from Workspace admin → Skills. The result is an enabled copy you can edit. Its origin shows the gallery ID and version.
The gallery shows the complete instructions and highlights common script, web and
credential terms in English and Brazilian Portuguese. These hints can miss a request
or flag an example. Read the text before installing. No skill grants extra permissions.

Select the destination again to see available updates. The server decides which copies
can be updated, so **Update** is offered only for an unedited copy installed from this gallery
and signing key; an older copy or one from another gallery needs a new installation.
**Update** replaces the named copy in place and preserves its enabled setting. Editing a copy detaches it from the
gallery. A different signer, changed gallery address or unknown origin requires a
separate installation. Installing another copy keeps the old one.

Choosing a folder creates a new `.agents/skills/<name>/SKILL.md` in a writable space.
As with other documents, all readers of the space can read the file. It starts off
and each person reviews it through **Folder skills**. A folder copy is an independent
document. Installation never overwrites an existing file.

## Folder skills

In **Settings → Skills → Folder skills**, choose a readable space and optionally a
project folder. Scan to see the full text and path of each
`.agents/skills/<name>/SKILL.md` or `.claude/skills/<name>/SKILL.md` below it.
The parent directory of the hidden directory is the skill's folder. The name follows
the usual skill name rule. A single-line front matter description helps with search.
The full file must fit the usual body limit.

The scan reads regular files from the space's managed Git tree, including nested
projects and cloned content saved there. It never walks a server home, worker scratch
directory, paired computer or Git metadata. Links, personal attachments and files
hidden from agents are excluded. The working copy omits both native skill directories
so a CLI cannot independently load those copies; a native skill file an agent creates
there is not saved to the space and is removed before the next turn. Ordinary document access is unchanged.

Review the text before enabling it. Only your account trusts that exact file content
at that path. Enabling another source with the same name in the folder replaces that
choice. Each workspace allows 200 choices per person. Narrow a scan that finds more
than 200 skills. **Use in chat** starts a private conversation for that exact folder
and prepares a message you can change or discard. Nothing is sent. The folder choice
does not change the agent's working directory or file permissions.

The picker, prompt and skill tools include those enabled skills first in that chat,
ahead of any personal skill with the same name. Each lookup checks the current owner,
space generation, access, private marks and file digest. Disable a skill to withdraw
it from future lookups. The same dialog lists every choice you have approved, with
**Revoke approval**, even when its file was hidden from agents, changed or deleted;
revoking needs no access to the file. Prior messages may still contain its instructions. A chat
with this binding cannot be shared. Unbound chats and ordinary MCP clients get no
folder skills.
