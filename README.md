<p align="center">
  <img src="web/public/icons/icon.svg" width="72" height="72" alt="taskto.ai logo">
</p>

<h1 align="center">taskto.ai</h1>

<p align="center">
  <strong>A self-hosted workspace where people and AI agents work together on knowledge, tasks and small apps.</strong>
</p>

<p align="center">
  <a href="https://github.com/taskto-ai/taskto/stargazers">
    <img src="https://img.shields.io/github/stars/taskto-ai/taskto?style=flat&logo=github" alt="GitHub stars">
  </a>
  <a href="https://github.com/taskto-ai/taskto/releases">
    <img src="https://img.shields.io/github/v/release/taskto-ai/taskto?style=flat&logo=github" alt="GitHub release">
  </a>
  <a href="LICENSE">
    <img src="https://img.shields.io/badge/licence-MIT-555" alt="MIT licence">
  </a>
  <a href="https://taskto.ai/docs/">
    <img src="https://img.shields.io/badge/docs-taskto.ai%2Fdocs-555" alt="Documentation">
  </a>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/board-dark.png">
    <source media="(prefers-color-scheme: light)" srcset="docs/images/board.png">
    <img src="docs/images/board.png" alt="A taskto.ai board with Backlog, To do, Doing, Review and Done columns" width="100%">
  </picture>
  <br>
  <sub>Boards for everyone's tasks, personal and per team, shared by people and agents.</sub>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/phone-dark.png">
    <source media="(prefers-color-scheme: light)" srcset="docs/images/phone.png">
    <img src="docs/images/phone.png" alt="A taskto.ai board on a phone" width="300">
  </picture>
  <br>
  <sub>Installable from the browser, with an offline shell.</sub>
</p>

taskto.ai is an open-source, self-hosted workspace for one person or a whole company. It runs
as one Go binary with the web app inside, a Node.js sidecar for the agent runtime, and SQLite.
Isolation between users, workspaces and spaces is checked on every route, agents never run as
root, and no secret reaches an agent's environment ([docs/agent-safety.md](docs/agent-safety.md)).

> **Status: early development.** It runs, and the [install guide](docs/install.md) sets up a
> server behind HTTPS with backups, but expect breaking changes before a first release.

## What you get

- **A knowledge base:** Markdown documents and files in spaces, private or shared. Each space is a
  git repository with its history, and search covers full text and, optionally, semantics.
- **An agent that works with it:** a chat agent that reads and writes the knowledge base, works
  the boards and builds apps. Use the model providers you choose, the official Claude Code, Codex
  and Grok Build CLIs signed in with each user's own account, or OpenCode with its free models or a
  key.
- **Boards for everyone:** personal and per-team task boards that people and agents share.
- **Personal apps:** small tools with their own data, built by asking the agent and checked
  against a fixed component catalog.
- **Dictation and voice:** dictation on a local speech model by default, spoken replies, and MCP
  access for your own agents.
- **An app on your phone:** installable from the browser (Add to Home Screen), with an offline
  shell, on a server with HTTPS ([docs/pwa.md](docs/pwa.md)).
- **Single sign-on:** Google, Authentik or any OpenID Connect provider, for the people an admin
  invited, set up by the operator ([docs/sso.md](docs/sso.md)).
- **Languages:** English and Brazilian Portuguese so far, built to take more
  ([docs/i18n.md](docs/i18n.md)).

## A closer look

<table>
  <tr valign="top">
    <td width="50%">
      <img src="docs/images/apps.png" alt="The Apps list with apps built by the agent">
      <br>
      <sub>Apps you build by asking the agent.</sub>
    </td>
    <td width="50%">
      <img src="docs/images/library.png" alt="A whiteboard in Files & Docs next to its document list">
      <br>
      <sub>Documents, files and whiteboards in spaces, each with its history.</sub>
    </td>
  </tr>
</table>

## Quick start

You need Docker with Compose v2. There are two ways to start, and both begin the same way:

```sh
git clone https://github.com/taskto-ai/taskto.git taskto && cd taskto
```

| | Path 1: a workspace and its first chat | Path 2: the same, with CLI workers |
|---|---|---|
| Needs CLI workers | no: no worker container is made | yes: the `cli-worker` container |
| Needs a model provider | yes: you add one (below) | no: OpenCode's free models, which its service offers to anyone, answer; Claude Code, Codex and Grok Build need each person's own subscription |
| Fits | one person or a team that brings its own AI service | people who want the official coding CLIs on their own accounts |

The [`worker-network` CI job](.github/workflows/ci.yml) runs
[`deploy/install-start-test.sh`](deploy/install-start-test.sh) to start both setups
from clean volumes and check that the server answers `/healthz`.

### Path 1: a workspace and its first chat

```sh
docker compose up -d                  # builds the image, listens on 127.0.0.1:8080
curl http://127.0.0.1:8080/healthz
docker compose logs taskto | grep setup_token
```

The first build takes a few minutes. `/healthz` answers `200` with `"status":"ok"`,
`"database":"ok"` and the `version`, and `"agent":"ready"` once the agent runtime is up (it is
`starting` for a moment first).

1. Open <http://localhost:8080> and create the first account with the setup token from the log,
   and the first workspace.
2. Give the agent a model, which is this path's prerequisite: in Settings → AI services, add an
   account: the address of an OpenAI-compatible service (usually ending in `/v1`), its key and
   the models to offer, or **Use OpenCode Go** with a key from an OpenCode Go subscription.
   Without an AI service the chat says none is set up. A model on this machine needs no key:
   [Ollama in the same project](docs/install.md#ollama-in-the-same-project), or an operator's
   providers file ([docs/agent-providers.md](docs/agent-providers.md)).
3. Open Conversations, start one and ask something.

### Path 2: with CLI workers

The CLIs run in a worker container of their own, each person's as a Unix user of their own,
away from the server's data ([docs/cli-workers.md](docs/cli-workers.md)). Prerequisites: the
worker reaches the internet (it is on a network of its own, and on a Linux Docker host
`sudo deploy/worker-firewall.sh add` keeps it from the host and your LAN:
[docs/install.md](docs/install.md#cli-workers)), and, for Claude Code, Codex or Grok Build,
a subscription of the person's own.

```sh
echo TASKTO_CLI_WORKERS=container >> .env
docker compose --profile cli up -d --build
curl http://127.0.0.1:8080/healthz
docker compose ps cli-worker
docker compose logs taskto | grep setup_token
```

Set up the owner as in path 1. On a server with no operator providers file, a conversation then
starts on OpenCode's free models, with no AI service and no key, until you connect one. To use Claude Code, Codex or
Grok Build, each person signs in in Settings → Coding agents; a workspace's shared accounts for
them ([docs/account-switching.md](docs/account-switching.md)) use API keys. OpenCode is the
exception to that list: it has no sign-in and no shared account, only its free models or a key a
person imports ([docs/agent-providers.md](docs/agent-providers.md#opencode-in-the-cli-worker)).

To serve it over HTTPS, add local models and backups, or run the published images
(`ghcr.io/taskto-ai/taskto`, no build needed), follow [docs/install.md](docs/install.md).
[deploy/INSTALL.md](deploy/INSTALL.md) is a step-by-step install on a fresh Ubuntu VM. Every
setting is in the [configuration reference](docs/configuration.md).

## Documentation

The [official documentation](https://taskto.ai/docs/) has guides for users and operators.
Technical references are listed below.

| | |
|---|---|
| [docs/architecture.md](docs/architecture.md) | how it fits together |
| [docs/install.md](docs/install.md) | install, HTTPS, backups, upgrades and the automatic updates |
| [docs/server-settings.md](docs/server-settings.md) | changing the server's settings from the app, in plain words |
| [docs/recovery.md](docs/recovery.md) | the server is lost: from there to people working again on a new machine |
| [docs/configuration.md](docs/configuration.md) | every flag, environment variable and config-file key, the health check, the agent runtime and the backup commands |
| [docs/agent-providers.md](docs/agent-providers.md) | model providers: the operator's file, accounts, the CLI workers' providers and OpenCode |
| [docs/releasing.md](docs/releasing.md) | cutting a release, and what makes servers take it |
| [docs/pwa.md](docs/pwa.md) | the installable app: manifest, offline shell, service worker, updates, phones |
| [docs/templates.md](docs/templates.md) | the bundled app templates (expense tracker, equipment checkout, inspection), installing them and duplicating apps |
| [docs/record-store.md](docs/record-store.md) | the record store: saved collections of a space and of its apps, who may see which record, its routes and its tools |
| [docs/web-e2e.md](docs/web-e2e.md) | the web app's end to end tests: what they cover, how to run them, and the traces a failure leaves |
| [docs/offline.md](docs/offline.md) | apps offline: downloads, the durable outbox for records made offline, sync, sign-out and revocation |
| [docs/sso.md](docs/sso.md) | single sign-on with Google, Authentik or any OpenID Connect provider |
| [docs/chat-attachments.md](docs/chat-attachments.md) | files attached in the chat box: where they go, who may attach, what the agent gets |
| [docs/skills.md](docs/skills.md) | skills: named instructions for the agent, of a person, a space or the workspace, and what they are not |
| [docs/audit.md](docs/audit.md) | the audit log of security and admin actions: what is recorded, never recorded, and for how long |
| [docs/api.md](docs/api.md) | the HTTP API |
| [docs/mcp.md](docs/mcp.md) | using it from your own agents (Claude Code, Codex, any MCP client) with an access token |
| [docs/cli-workers.md](docs/cli-workers.md), [docs/account-switching.md](docs/account-switching.md), [docs/cli-tools.md](docs/cli-tools.md) | the official CLIs on users' own accounts, with taskto's tools |
| [docs/agent-safety.md](docs/agent-safety.md), [docs/agent-browser.md](docs/agent-browser.md) | what agents may do, and the agent's browser |
| [docs/paired-computers.md](docs/paired-computers.md) | pairing a person's own computer as a worker: threat model, tunnel and slices |
| [docs/desktop-app.md](docs/desktop-app.md) | the desktop app for Windows, macOS and Linux (design and a prototype): its windows, trust boundary, sign-in, local connections and slices |
| [docs/local-models.md](docs/local-models.md) | a model on the person's own computer, served by Ollama, LM Studio or another OpenAI-compatible program, for the built-in agent (the computer's and the server's side; the screens are a design) |
| [docs/dictation.md](docs/dictation.md), [docs/speech.md](docs/speech.md), [docs/i18n.md](docs/i18n.md) | dictation, spoken replies, and languages |
| [docs/credits.md](docs/credits.md) | third-party models and their licences |

## Development

Needs Go (version in `go.mod`), Node 22.19+ and the pnpm version in `package.json`
(`packageManager`).

```sh
make install      # JavaScript dependencies
make check        # what CI runs: lint, tests, web + agent build
make fmt          # format Go and TypeScript
make dev-server   # Go server on 127.0.0.1:8080, with the agent runtime
make dev-web      # web app with hot reload, proxying the API to the Go server
make build        # bin/taskto, with the web app inside
```

[CONTRIBUTING.md](CONTRIBUTING.md) has the rest: how to send a change, and how to add a
language. Report security issues privately, as [SECURITY.md](SECURITY.md) says.

## Licence

[MIT](LICENSE)
