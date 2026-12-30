title: Personal apps and the app builder
summary: Building an app by asking the agent, drafts and publishing, templates and the gallery, roles, and an app's records.
screens: apps
tools: app_catalog, list_apps, show_app, create_app, update_app, publish_app, list_app_templates, install_app_template, list_gallery_apps, install_gallery_app, duplicate_app, list_app_actions, run_app_action, list_app_rows, query_app_rows, show_app_roles, run_app_command, open_in_app

An app is a small tool of the person's or the team's own: a screen, a collection of records, and actions. It lives in a space. An app in Personal is the person's, and an app in a team space is the team's.

## Building one

Open **Apps** and choose **Build an app** (`run_app_command` with `build_app`). The builder has the agent's conversation beside a preview of the draft. Say what the app should do, and the agent saves a draft. The preview runs on sample rows that are never stored. On a phone, a switch changes between Build and Preview.

Tools: `app_catalog` says what an app may be made of, and `create_app` and `update_app` save the draft.

## Drafts and releases

Changes are saved to the **draft**. People use the **live release**, which changes only when someone who may publish the app publishes the draft. An app that uses an outside service, or reads data beyond its own records, needs a workspace admin's approval before it can be published.

## Starting from something

**Browse templates** (`run_app_command` with `browse_templates`) lists the bundled starter templates, and the gallery lists verified apps when the server's operator has set one up. Both install a draft only. A bundled template is installed in English or Brazilian Portuguese (`locale` of `install_app_template`): use the language the person uses the app in. An app can also be copied (`duplicate_app`).

## Using an app

Open the app from Apps, from a pin in the sidebar, or from its widget on Home. `list_app_actions` lists what the live release lets the person do, and `run_app_action` does it exactly as the app's own button would.

## Roles

An app in a team space has roles that decide who sees and changes which records (`show_app_roles`).

## Opening one for the person

`open_in_app` with `app` opens an app in a new tab of their desk.
