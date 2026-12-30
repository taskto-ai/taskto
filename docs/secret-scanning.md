# Secret scanning of uploads

A workspace admin can have the server look for secrets in what people and agents save to the
workspace's spaces. It is off by default. The scan is built into the server: a closed list of
patterns in Go, no external engine and no dependency, and nothing leaves the server.

## The setting

`Settings → General → Secret scanning of uploads`, or `PUT /api/workspaces/{workspace}/upload-scan`
([API](api.md#upload-secret-scanning)):

| Mode | A file that holds a secret |
|---|---|
| `off` (default) | is saved as it always was, with no scan |
| `warn` | is saved, and the reply carries `secret_findings` (kind and line); the web app tells the person |
| `block` | is refused with `422 upload_secret_found` (kind, line of the first finding and path) and nothing is written |

Only an admin changes it, and every change is audited as `upload_scan_changed` with the old and new
mode ([audit log](audit.md)). The mode of one workspace never applies to another. It applies to the
workspace's private and shared spaces alike.

## What is scanned

The whole content of every file kept in git, whatever its type, saved through the knowledge base:
uploads, edits in the editor, the copy route, chat attachments (they are uploads to the owner's
private space), documents the agent writes, and a CLI working folder's save. A file is scanned as it
is saved, and only that version. The same files are scanned however they are sent, as JSON or as raw bytes.

In a CLI working folder's save, `block` refuses only the files that hold a secret, and the others are
saved. In `warn` mode the files are saved. Either way the turn's file summary carries the kind and line
of what was found, at most five for each file (the first one for a refused file), and never the matched
text ([API](api.md#files-saved-by-a-cli-turn)). The chat says it on the file's row under the reply, to
the conversation's owner only.

Files saved by the clean-up of a working folder between turns are scanned too, and refused on `block`,
but on `warn` a warning about them isn't shown in the chat. A refusal there may be said by the next turn,
without the kind and line.

A coding agent's rename reaches the save as a deleted file and a new one. On `block`, renaming a file
that already holds a secret refuses the new name. A versioned file's old name is removed, and can be
restored from the space's deleted documents. A file kept outside git can't be restored, so it stays under its
old name, and the chat says so ([what a refusal keeps](cli-files.md#saving-three-versions-of-each-file)).

Not scanned, and said so here rather than reported as clean:

- app photos and other files an app keeps;
- large files, audio, video and heavy binaries, which are kept outside git;
- whiteboards, whose snapshots the server writes;
- documents the server itself writes for an app's effect or a skill's installation;
- history: a file saved before the setting was turned on stays as it is.

## What it looks for

`private_key` (a PEM private key block with a body), `aws_access_key`, `github_token`, `gitlab_token`,
`slack_token`, `stripe_key` (live keys only), `google_api_key`, `ai_provider_key`, `npm_token` and
`sendgrid_key`. Each rule needs a distinctive prefix and shape, so ordinary text, test keys and the
documented example AWS key do not match. A generic high-entropy search is not used, because it
produces too many false positives to block on.

## What is never kept

The matched value is never stored, logged, put in an error, a reply or an audit event: a finding is
its kind and its line. In `warn` mode the file itself is saved, as the person asked, so the secret is in
the space; the scan does not remove it. `block` is the way to keep it out.
