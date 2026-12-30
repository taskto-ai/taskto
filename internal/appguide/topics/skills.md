title: Skills
summary: Written instructions the agent follows for a kind of task, of a person, a team space or the whole workspace.
screens: settings/skills, admin/skills
tools: list_skills, read_skill

A skill is a named, described set of instructions in plain text, such as how the team writes a status report. The agent gets a short index of eligible skills and can read the instructions when a task fits. Check a skill's text before installing it from the gallery.

- A person's own skills are under **Settings**, Your skills.
- A team space's skills belong to that space, for the people who can read it.
- The workspace's skills are under **Workspace admin**, This workspace's skills, written by admins.

In a private chat, type `/` and part of a skill's name. Tab inserts a request you can edit before sending. The agent checks access when it reads the instructions. A shared conversation hides the owner's skills even if everyone else can only read.

When enabled skills share a name, a skill pinned to the chat's folder comes first, then a personal skill, a team space's and finally the workspace's. The chat's selection and workspace policy can further limit what the agent can use. A skill grants no extra permissions.

Tools: `list_skills` and `read_skill`.
