# Agent profiles

An agent profile saves instructions you want to reuse, such as how to prepare a quote.
You choose the model separately. Start with **Standard assistant** for a chat without a profile.
To start every new chat with a profile, choose it beside the message box, open that menu again and
choose **Use for new chats**, or set it in **Settings → Chat defaults**. It applies to you, in that workspace.
Your own agent can set it too, when you ask ([mcp.md](mcp.md#the-app-itself)).

## Try a starter

1. Open **Settings → AI and voice → Agents**. Under **Personal**, choose **New agent**.
2. Choose **Sales assistant** and use **Preview** to read the guidance. Leave
   **All available skills** selected and choose **Save agent**. You can use the draft
   as it is, even in a workspace with no skills.
3. Choose **New chat** on the saved agent. Check the agent and the model, then ask
   “Can you draft a quote for ten seats?” Without a price list, the assistant should
   ask for the unit price and currency. Reply “USD 12 per seat” and check for a
   subtotal of USD 120. Review the figures and terms before sending the quote.

| Starter | What to give it | What to expect |
| --- | --- | --- |
| Sales assistant | Customer needs and any known prices | Questions about missing figures, then a subtotal or a full proposal on request |
| Customer support | A customer message and any support procedure | A draft reply that flags unresolved issues and avoids promising a refund or deadline |
| HR assistant | A question and a policy it can read | A plain-language answer citing the policy, with individual exceptions referred to HR |
| Project manager | Meeting notes or a board it can read | Progress, blockers and next steps, with suggestions separate from assignments |
| Personal assistant | Priorities, deadlines and constraints | A short plan and questions about competing deadlines |

Each agent you create from a starter is an independent copy. Give a second copy a different
short name. If the name is taken, change it and save again. The editor keeps the rest of
your draft. Editing one copy leaves the starter and other copies alone.

To write your own, choose **New agent → Start blank**. Add a title, a short name
such as `quote-writer`, and a one-line description. Choose an icon and write any
guidance you want in **Instructions**. For example, “Flag missing prices and dates.
Ask me before suggesting alternatives.” Review the audience and skills, then choose
**Save agent**. Cancelling a draft creates nothing.

## Choose who can use it

People who can use a shared profile can read its instructions. Leave sensitive details
out of shared guidance. Manage personal and team profiles in **Settings** and company
profiles in **Workspace admin**. In either place, open **AI and voice → Agents**.
Choose **New agent** in the group whose members should be able to use it. A team
profile belongs to one shared space. A company profile belongs to one workspace.

| Audience | Who can use it | Who can manage it | Skills you can select |
| --- | --- | --- | --- |
| Personal | You in this workspace | You | Your own skills, skills in spaces you can read, and workspace skills |
| Team | Readers of the shared space | Writers while the space is active | Skills from that space or the workspace |
| Company | Everyone in this workspace | Workspace admins | Workspace skills |

A profile gives the built-in assistant or a CLI model advice about how to work.
Your direct request takes precedence over that advice. A profile cannot grant access
to a space, tool, model or account, or change approval requirements. Use
[workspace policy](agent-policy.md) to enforce restrictions.

## Choose skills and a model

**All available skills** uses the skills available to the person starting the chat.
**Only selected skills** narrows that list. Leave the selection empty to include no
ordinary skills. An approved [folder skill](skills.md#folder-skills) can still take
priority in a private chat bound to its folder.

A chat remembers which skills you selected. It reads the current instructions of each
skill you can still use. If a selected skill is disabled, deleted, hidden by another
skill or no longer accessible, it drops out. A different skill with the same name
doesn’t take its place.

In a new chat, choose an enabled profile from the agent menu. Check the team name
if two profiles look alike. You can change the agent in the draft without changing
the model or any model mentions. Once the chat exists, start a new one to switch
agents or pick up changes to the profile.

## What stays with a chat

The chat keeps a snapshot of the profile’s title, icon, instructions and skill choices.
As the owner, open the agent in the chat header to review it. Editing a profile affects
new chats. Disable it to remove it from new choices while keeping it for later, or
delete it to remove the saved profile. Existing chats keep their snapshots. A private
child chat normally inherits its parent’s snapshot.

**Sharing a chat is separate from sharing a profile.** While anyone else can read
the chat, only the owner can see its profile details. New turns omit the profile
guidance and skills for everyone, including the owner. When the last reader or
participant leaves, the next private owner turn uses the saved guidance again
once any queued participant work finishes. After a participant leaves, the slash
menu can stay empty until you send that first private message.
A reader’s or participant’s copy starts with **Standard assistant** and uses the
copier’s available skills in private.

Review the transcript before sharing. Earlier messages and replies can still reveal
details from the guidance, and a copy can include that text. Chats bound to a skill
folder stay private, even after you revoke the folder skill. CLI chats allow readers
only. The CLI starts a separate session for shared turns and another when you return
to private chat. The visible conversation history can still travel with those turns.

## Export saved profiles

[Export my data](api.md#export-my-data) includes your saved personal profiles for
that workspace in `agents.json`, including disabled profiles. Each chat you own also
includes its original instructions and ordered skill choices in `conversation.agent`
if you chose a profile. They remain in your export even after you delete the profile
or if the transcript is unavailable. A workspace admin’s
[workspace export](api.md#post-apiworkspacesworkspaceexportworkspace) includes
company profiles at the top level and accessible team profiles in their space folders.
Empty groups have no file. Unused starters and cancelled drafts are absent. Treat
downloads as private because saved profiles include their instructions.
