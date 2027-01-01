title: Routines
summary: A message sent to the agent on a schedule, each run its own conversation, and why a routine the agent proposes starts paused.
screens: routines, admin/routines
tools: list_routines, propose_routine, update_routine, pause_routine, open_in_app

A routine sends a message to the agent on a schedule, for example every weekday morning at 8. Each run opens its own conversation of the routine's owner.

## Where

**Routines** opens from Conversations. It lists the person's routines with their next and last run, and has **New routine**.

## Dates

Choose **Once** for a single date, time and time zone. A missed one-time run starts when the server comes back. For a repeating routine, the optional **End date** includes that whole day in the routine's time zone. After that day there is no catch-up. The last scheduled run ends the schedule even if it fails. **Run now** still works. To resume, first edit the schedule to give it another future run.

## Proposed by the agent

`propose_routine` saves a routine for the person and `update_routine` changes one. Either way the routine is **paused** afterwards: the person turns it on themselves in Routines, because a routine runs with their access while they are away. In a chat on Claude Code or Codex no card appears: the routine waits in **Conversations → Routines**. `pause_routine` prevents future scheduled runs. **Run now** skips the check command and leaves the schedule alone. It also works for a routine you paused yourself, unless a run is still in progress or a limit prevents it.

## On Claude Code or Codex

Where the server runs coding agents in its worker container, a routine can use the person's own Claude Code or Codex login, chosen under **Model** in the routine's form with one of their accounts connected on this server. The form says why when one can't be used, and so does the routine's page if that happens after it was accepted. The agent can propose Claude Code or Codex with `runs_on`, never the account. **Review and accept** shows the instructions, the schedule, the account and what a run may use. The person chooses the account there and then **Accept this routine and account**, then **Resume** or **Run now**. Changing the instructions, check, schedule, model or account, or signing in again, needs a new acceptance. Only the person can accept, never the agent.

When the agent asks for permission, the routine shows **Needs you** and the time to answer by: **Answer** opens the run's conversation, with the question. A question waits up to 40 minutes, and waiting doesn't use the run's 30 minutes. If nobody answers, the run is stopped and shows **Approval expired**, which doesn't count as a failure for the guardrails.

Such a run may read without asking: the person's spaces, other chats, connected cloud files, shared computer folders and the files in its working folder, with simple commands that only read. The coding agent’s built-in web search and page reading tools are off. If the agent wants to run a command such as `curl` to read a web page, it asks first. The owner's check command runs before each scheduled run without asking. It asks before anything else it does, and **allow everything** can't be chosen while it is going. It uses the same files and taskto tools as the person's chat, without their browser or the workspace's connectors. It never switches accounts. If a restart interrupts it, the run ends saying that its effects are unknown and is not repeated: check what it did.

When the account reaches its usage limit, the run waits for the reset only if the person turned on **Wait for the usage limit to reset and continue automatically** in **Settings → Coding agents**; otherwise it fails and says so. A waiting run shows the time of its next attempt and can be ended with **Stop waiting**. It waits up to five times, an hour each time when the reset time is unknown, and the waiting doesn't use its 30 minutes. It goes on with the same account in the same session, and is told to check what it already did. It never waits while someone else can read its conversation, and sharing it ends the wait. If the session is gone, the run ends: work may already have been done, so check it. Occurrences that come due while it waits are skipped.

A run that ended as **Approval expired** or **Effects unknown** has **Review and continue** in the run history, until the routine's next run or for 7 days. It shows what was asked and what the agent had done. The chat must be private to continue. The new attempt uses the same chat and asks for every permission again. A paused routine stays paused. Only the person can do this, in the app, never the agent.

## After a restore

When the server is restored from a backup, every active routine is paused, because changes made after the backup may be undone. Each owner gets a notice that opens **Routines**: check each routine, then choose **Resume** on those still wanted. An admin can't turn them on for their owner.

## Guardrails

A run is skipped while the previous one still works. The routine pauses itself and tells its owner after five consecutive failures or 100 agent calls in 24 hours.

Under **Workspace admin → Routines**, an admin can turn an individual routine off or on and see its schedule and results. The admin list leaves out prompts, check commands and their output.
