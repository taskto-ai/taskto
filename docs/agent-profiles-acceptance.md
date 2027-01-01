# Agent profile acceptance checks

Use synthetic accounts and data. Record the revision, model, browser, language,
theme and viewport with each result. For failures, record the steps and the first
turn that differed from the expected result. Mark any unrun combinations explicitly.

## Run the checks

Install the [web test dependencies](web-e2e.md#running-them) and Chromium.
Run on an unprivileged development account from the repository root.

```sh
make build
pnpm --filter @taskto/web exec playwright test -c playwright.manual.config.mjs agent-profiles.e2e.mjs
make agent-it
make check
make web-e2e
```

The [browser scenarios](../web/e2e/agent-profiles.e2e.mjs) start a new server
per test. They use a real sidecar with CLI workers off. The scripted model can
echo a question, return its private system prompt or call a tool. A second
provider runs on loopback and records the messages the model receives. It always
answers “Draft ready.” This keeps private guidance out of the transcript, so a
test can distinguish a new disclosure from a visible earlier message.

The [CLI server test](../cmd/taskto/cliworkers_it_test.go) runs as part of
`make agent-it`. It uses a fake Claude executable and inspects the actual prompts
and session arguments received by the process. No live service is involved.

## First use and independent copies

- In an empty workspace, [preview all five starters](agent-profiles.md#try-a-starter)
  in English and pt-BR, light and dark, at desktop width and on a 320 px touch screen.
  Check the personal audience, editable instructions, default skill mode,
  horizontal fit and touch controls. Cancel each preview. The saved list, picker
  and personal export must be empty.
- Save Sales assistant unchanged and choose **New chat**. Verify the draft
  selection, submitted profile ID, saved instructions and prompt. The scripted
  test checks that the prompt asks for missing figures.
- Save another copy after a name conflict. Change one saved copy and compare
  the other, the original chat and a new starter preview. Start a chat from
  **Start blank** with custom guidance. Compare the saved profiles with the ZIP.

## Skills and access

The built-in assistant, **Assistant**, provides the control. In the Sales space, the admin is
a writer and the second account is a workspace member with read access.

| Skill | Source | Expected instruction |
| --- | --- | --- |
| `sales-tone` | Member only | Keep the proposal short. |
| `sales-rate` | Sales | Ask for the unit price. |
| `sales-terms` | Workspace | Confirm the currency. |
| `sales-rate` | Approved file under `Quotes/.agents/skills` | Use the rate for this folder. |

Compare the slash picker, available skills API, prompt index, `list_skills` and
`read_skill`. All skills should match the standard control. Selected skills must
reflect current contents and disappear on access loss. An empty selection admits
only explicit folder pins. Revoke the pin and check the same chat again. The
folder binding still forbids sharing. Use separate chats for the sharing checks.

The [tool tests](../internal/agenttools/skills_test.go) also check shadowed,
disabled, deleted and recreated skills. The [folder tests](../internal/skills/folders_test.go)
check precedence over a same-name selected skill.

## Sharing and resumption

Repeat with personal, team and company profiles. For built-in chats the member
owns the chat and shares it with the admin. For the CLI the admin owns the chat.

1. Confirm the first private turn receives the selected skill and original
   guidance. Edit, disable and delete the source. Check the old snapshot and
   new choices separately.
2. Share with a viewer. Check the guest’s list, conversation, header and copy.
   Only the owner should see the profile. A viewer cannot post.
3. Promote the viewer to participant on a built-in chat. Check both senders’
   model inputs while shared. Neither should include profile guidance or skills.
   A CLI chat must refuse the promotion with `conversation_shared_cli`.
4. Remove the guest. Verify access ends and the copy starts standard. After
   removing a participant, check the skill picker while tools are on hold. Once
   queued work finishes, the owner’s first private turn should receive the
   original guidance and eligible skills. Check the restored picker too.
   Check that the CLI starts new sessions in both directions and omits repeated
   guidance on an unchanged resume.

The [conversation tests](../internal/conversations/agent_profile_test.go) cover
internal starts, retries and child inheritance. The [sidecar tests](../internal/agentrt/guidance_it_test.go)
cover order, size, control characters, persistence and clearing. The
[CLI tests](../internal/cliaccounts/guidance_test.go) add model choice, approvals,
account changes, fallback and skill withdrawal across scripted workers.

## Exports and lifecycle

Inspect both personal ZIPs and the workspace ZIP after a viewer copies a chat.
Compare manifest counts, file locations, instructions and ordered skill IDs.
Edit and disable a profile after using it. Check the new instructions in
`agents.json` and the original instructions and ordered skill IDs in the owner’s
exported chat. Neither the viewer’s copy nor the workspace ZIP should contain
the private guidance. The [server tests](../internal/server/agentprofiles_export_test.go)
add an inaccessible team, a second workspace and removal checks. Check
[creator deletion](../internal/accountdeletion/agentprofiles_test.go) and
[permissions, limits and audit redaction](../internal/server/agentprofiles_test.go)
as well.

## Checks requiring separate evidence

- With an authorized model, ask Sales assistant to quote ten seats without
  giving a price. It should request the unit price and currency before quoting.
  Reply “USD 12 per seat” in the same chat. Check for a subtotal of USD 120
  and no invented terms. Scripted replies cannot establish
  whether a model follows the instructions.
- Check legibility and keyboard navigation. Verify that model changes and
  mentions remain independent of the picker.
- Change a bundled starter in a test build. Open a fresh draft and compare its
  new text with the unchanged saved copies and previous snapshots.
- Record which CLI products were exercised with a real provider. A scripted
  worker establishes what the server sends and which session it requests.
