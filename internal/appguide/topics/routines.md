title: Routines
summary: A message sent to the agent on a schedule, each run its own conversation, and why a routine the agent proposes starts paused.
screens: routines
tools: list_routines, propose_routine, update_routine, pause_routine, open_in_app

A routine sends a message to the agent on a schedule, for example every weekday morning at 8. Each run opens its own conversation of the routine's owner.

## Where

**Routines** opens from Conversations. It lists the person's routines with their next and last run, and has **New routine**.

## Proposed by the agent

`propose_routine` saves a routine for the person and `update_routine` changes one. Either way the routine is **paused** afterwards: the person turns it on themselves in Routines, because a routine runs with their access while they are away. `pause_routine` stops one.

## Guardrails

A run is skipped while the previous one still works. A routine that fails several times in a row, or makes very many agent calls in a day, pauses itself and tells its owner. A workspace admin sees the members' routines in Workspace admin and can pause them all.
