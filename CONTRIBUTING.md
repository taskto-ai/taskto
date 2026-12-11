# Contributing to taskto.ai

Thanks for helping. Bug reports, fixes, docs, translations and features are all welcome.
For anything larger than a fix, open an issue first so we can agree on the approach before
you spend time on it.

By taking part you agree to the [Code of Conduct](CODE_OF_CONDUCT.md). Report security
issues privately, as [SECURITY.md](SECURITY.md) says, never in a public issue.

## Set up

You need:

- Go, the version in `go.mod`;
- Node.js 22.19 or newer;
- pnpm, the version in `packageManager` in `package.json` (`npx pnpm@<that version>` works
  if you don't have it);
- Docker, for the container tests and the Compose stack (optional for most changes).

```sh
make install      # JavaScript dependencies
make dev-server   # the Go server on 127.0.0.1:8080, data in ./data, with the agent runtime
make dev-web      # in another terminal: the web app with hot reload, proxying the API
```

The first start prints a setup token in the server's log; open the web app and create the
first account with it.

## Make targets

| Target | What it does |
|---|---|
| `make check` | what CI runs: lint, `go test ./...`, the translation and stylesheet checks, the web and agent builds and their tests |
| `make lint` | golangci-lint (Go) and Biome (TypeScript) |
| `make fmt` | format Go and TypeScript, and apply the linters' safe fixes |
| `make build` | the web app and the agent, then `bin/taskto` with the web app embedded |
| `make dev-server`, `make dev-web` | the development server and the web app's dev server |
| `make agent-it` | integration tests with the real agent sidecar, as CI runs them |
| `make dictation-e2e` | dictation in a real Chromium with the real local model (~700 MB, ~11 min); not run by CI |
| `make browser-handover-e2e` | the agent browser's hand-over with a real model on an OpenAI-compatible gateway, in Docker; not run by CI |

Run `make check` before you push. CI also runs tests that need root or Docker (the CLI
workers' isolation, the worker's network, backups, the agent browser) and a secret scan;
`.github/workflows/` has how each one runs, if you want to run one locally.

## Sending a change

1. Fork the repository and branch from `main`.
2. Keep the change small and about one thing. Several small pull requests are easier to
   review than one large one. A pull request changes at most **800 lines of production
   code**, counted over the changes GitHub shows for the pull request by CI's "Pull request
   size" check, leaving out tests (`_test.go`, `.test.ts(x)`, `testdata/`, `e2e/`,
   `web/src/test/` and the test helper packages), generated files, lock files,
   translations (`locales/`) and Markdown. Over that, split the work into pull requests that
   each stand on `main` and keep it working: the schema and storage first, then the routes,
   then the screens; or one behaviour at a time behind code nothing calls yet. A maintainer
   can allow a larger one, such as a mechanical change across the tree, with the
   `size-exception` label. The check counts with the counter `main` has (its job checks out
   the pull request's base, never the pull request's code), so a pull request can't change
   its own limit or rules; the workflow file itself comes from the pull request, so a change
   to `.github/workflows/pr-size.yml` or `.github/scripts/prsize/` is checked in review. It
   reads the label each time the pull request is pushed or
   labelled; the merge queue doesn't count again, so a maintainer removes the label before
   the pull request is queued, not after.
3. Say in the description which rules the change keeps and which test fails when each
   rule's guard is removed (the template's "Rules this PR keeps"). Reviewers check the
   change against those rules.
4. Follow [AGENTS.md](AGENTS.md): it has the layout and the rules every change keeps,
   among them:
   - every new API checks the caller's access, and has a test for a cross-user attempt;
   - every string people see is translated (`t()`, and a key in the feature's file under `locales/en/`);
   - schema changes are new migrations, never edits to a merged one;
   - no secrets in the repository, an agent's environment or a log.
5. Add or update tests, and the docs the change touches (`docs/api.md` for the API).
6. Open a pull request against `main`:
   - a conventional title: `feat:`, `fix:`, `docs:`, `chore:`, `refactor:`, `test:`;
   - a description that says what changed, why, and how you checked it;
   - a reason for any new dependency: we keep them few.
7. Get one independent review (a maintainer or CodeRabbit) by default. Check each finding
   against the code, fix it or reply with a reason, and resolve the thread once answered.
   Verify fixes with relevant checks; ask for targeted follow-up where correctness remains
   uncertain. Another full review is needed only for substantial changes after review or
   unresolved serious concerns. Routine fixes, rebases and CI-only changes do not require
   another review or a fresh approval; a round with no findings is not a requirement.
   Required CI must be green and review threads resolved before entering the merge queue.
   The queue checks the combined changes against current `main` and squash-merges them.

CI runs only what a pull request can reach: a change to the web app alone skips the Go
jobs, and a change to Go test code, docs or deploy scripts alone skips the web and end to end
jobs. The end to end tests drive the server built with the web app in it, so they also run
for every file that server is built from (its Go code, embedded files and migrations).
`.github/scripts/ci-scope.sh` lists the paths; the web tests and the Go tests read each
other's files, so those files, `.github/`, the module and package files, the translations
and any path the script doesn't know run everything. Every required check still reports:
a skipped job counts as passed. When the job that decides what to skip didn't succeed,
nothing is skipped and `Go (test, build)` fails. Pushes to `main` and the merge queue's
entries always run everything. A change that touches only the web app still runs the Go
tests that check the web sources against the Go tree, in the Lint job.

Docs and code comments explain the reasoning in the repository itself: don't refer to
outside notes, chats or tickets that a reader can't open. CI's reference check
(`.github/scripts/refguard.go`) fails on an issue number written with a hash sign in the
tree; link the issue in the pull request's description instead.

## Adding a language

Translations are folders in `web/src/i18n/locales/`, one per language, named by its BCP 47
tag, each with a JSON file per feature area. In short ([docs/i18n.md](docs/i18n.md#adding-a-language) has the details):

1. Copy the folder `web/src/i18n/locales/pt-BR/` to `web/src/i18n/locales/<tag>/` (`de`, `fr`,
   `es-419`, `zh-Hans`, `ar`).
2. Translate the values. Keep the keys, the `{placeholders}` and the `<tags>` exactly as
   they are, and give each plural message the forms the language has. Keys you leave out
   show in English.
3. Run `pnpm --filter @taskto/web run i18n`: it fails on a broken file and lists what is
   left untranslated.
4. Open a pull request. Someone who reads the language reviews it.

The app picks the folder up by its name and lays right-to-left scripts out on its own.

## Licence

taskto.ai is under the [MIT licence](LICENSE). By contributing, you agree that your
contribution is licensed under it too.
