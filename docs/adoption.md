# Adoption report: what it counts and what it never shows

The adoption report tells a workspace how many of its people use the agent, in numbers that name no one. It is read
inside the server and nothing it computes leaves the server: `internal/adoption` imports no `internal/egress`,
`internal/mail`, `internal/notifications`, `net/http` or `net/smtp`, directly or through another taskto package.

## The settings

Two settings belong to a workspace and are changed by its admins ([API](api.md#adoption-settings)). Neither names a
person, and a change is audited as `adoption_settings_changed` ([audit log](audit.md)).

| Setting | Meaning | Default | Range |
|---|---|---|---|
| Smallest group size | The number of people a group, and each figure about it, needs before the report shows a number. Below it the report shows "fewer than N" and no count. | 5 | 3 to 1000 |
| Minutes per turn | How many minutes one agent turn is taken to save, for the time-saved estimate. It is an estimate the admin chooses, not a measurement, and the report labels it so. | unset | 1 to 240 |

The floor of 3 is fixed in the code (`adoption.MinGroupFloor`) and in the table's check, so no setting, request or
database edit can lower it. With the minutes unset the report shows no time-saved figure at all, not zero.

A workspace that never saved them has the defaults and `version` `0`; reading them writes nothing. A save is checked
against the `version` that was read, so two admins editing at once never overwrite each other silently.
