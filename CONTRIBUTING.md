# Contributing to taskto.ai

Thanks for helping. Bug reports, fixes, docs, translations and features are all welcome.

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
| `make check` | what CI runs: lint, `go test -tags dbguard ./...` (the tag ends a test run in which a goroutine takes a second database connection while it holds one, [docs/architecture.md](docs/architecture.md#one-database-connection-at-a-time)), the translation and stylesheet checks, the web and agent builds and their tests |
| `make pre-push` | everything CI's Go, web and lint jobs run, for a change that reaches across the code: refuses a branch behind `origin/main`, then `make check` and CI's other lint steps (macOS and Windows lint and vet, the reference scan, ShellCheck, gitleaks on the branch's commits) |
| `make lint` | golangci-lint (Go) and Biome (TypeScript) |
| `make fmt` | format Go and TypeScript, and apply the linters' safe fixes |
| `make build` | the web app and the agent, then `bin/taskto` with the web app embedded |
| `make dev-server`, `make dev-web` | the development server and the web app's dev server |
| `make agent-it` | integration tests with the real agent sidecar, as CI runs them |
| `make dictation-e2e` | dictation in a real Chromium with the real local model (~700 MB, ~11 min); not run by CI |
| `make browser-handover-e2e` | the agent browser's hand-over with a real model on an OpenAI-compatible gateway, in Docker; not run by CI |

Before every push, rebase on the latest `main` and run the checks of what you touched (see
"Sending a change"). CI runs the full suites, and tests that need root or Docker (the CLI
workers' isolation, the worker's network, backups, the agent browser); `.github/workflows/`
has how each one runs, so you can reproduce a failure locally.

## Sending a change

1. Fork the repository and branch from `main`.
2. Keep each pull request about one thing. There is no size limit. When several changes
   belong together, share one draft PR. Have one contributor integrate the commits on the
   branch, check the combined change and mark the PR ready for review. Keep unrelated work
   separate so it can ship or be reverted on its own.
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
6. Before every push, rebase on the latest `main` and check what your change touches, which
   should take minutes. CI runs the full suites in parallel, so don't run them locally first:
   ```sh
   git fetch origin && git rebase origin/main
   # Go: the changed packages; in a slow one, add -run with the touched tests
   gofmt -l cmd internal
   go tool -modfile=tools/go.mod golangci-lint run ./internal/<package>/...
   go test -tags dbguard ./internal/<package>/...
   GOOS=windows go vet ./internal/<package>/...     # files of another system; or GOOS=darwin
   # web/ and agent/
   pnpm run lint
   pnpm --filter @taskto/web run i18n
   pnpm --filter @taskto/web run typecheck
   pnpm --filter @taskto/web exec vitest run src/<folder>
   # always
   go run .github/scripts/refguard.go
   gitleaks git --no-banner --redact --config .gitleaks.toml --log-opts="origin/main..HEAD" .
   ```
   Add `-race` where concurrency changed, and the one end to end test your change adds or
   alters. Say in the description what you ran. For a change that reaches across the code, or
   to reproduce a failure, there are `make pre-push`, `make agent-it` and `make web-e2e`. If a
   job fails in CI, fix it with the same checks and push again.
7. Open a pull request against `main`:
   - a conventional title: `feat:`, `fix:`, `docs:`, `chore:`, `refactor:`, `test:`;
   - a description that says what changed, why, and how you checked it;
   - a reason for any new dependency: we keep them few.
8. Get one independent review (a maintainer or a Pi coding agent) by default. There is no
   need to wait for CodeRabbit. Check each finding against the code, fix it or reply with
   a reason, and resolve the thread once answered. Verify fixes with relevant checks; ask
   for targeted follow-up where correctness remains uncertain. Another full review is
   needed only for substantial changes after review or unresolved serious concerns.
   Routine fixes, rebases and CI-only changes do not require another review or a fresh
   approval; a round with no findings is not a requirement. Every job your change selected
   must be green, also those that aren't required checks (Playwright, and the macOS or
   Windows jobs for their code), and review threads resolved, before squash-merging into
   `main`. The GitHub merge queue is off.

## Which checks run

Every PR runs the secret scan and reference check. The [CI workflow](.github/workflows/ci.yml)
uses at most six runners at once per run. Platform, packaging, browser and image workflows
have their own runners and wait for a ready PR.

- **Draft** — [Quick checks](.github/scripts/ci-quick.sh) build the server and run short
  tests for changed Go packages under `cmd/` and `internal/`. Edits confined to `testdata/`,
  `*_darwin.go`, `*_windows.go` or their `*_darwin_test.go` and `*_windows_test.go`
  counterparts skip that build and those tests. The four slow
  packages compile and run tests in changed test files. Web or agent changes get Biome,
  type checks and edited unit tests.
  The draft result has its own name and cannot satisfy the required Go check.
- **Ready for review** — Marking a PR ready runs the checks for its whole diff against
  `main`, even without a new commit. Pushing to a ready PR runs them again. Convert it
  back to a draft if more development is needed.
- **Documentation only** — Markdown under `docs/` and the top-level project guides use
  quick checks. Go tests in files naming a changed guide run with the database guard.
  The install and configuration guides also run the web settings test. Deployment
  runbooks, embedded help and mixed changes still follow the normal path rules.
- **Merged** — Each push to `main` gets the full suite unless a newer commit supersedes it.
  Releases and the host updater require successful CI on the exact commit.

[The path rules](.github/scripts/ci-scope.sh) combine checks across files. For example,
changing a web component and the worker firewall runs both sets of checks.

| Change in a ready pull request | Checks added |
| --- | --- |
| Web component or stylesheet | Biome, web and agent build and tests, Playwright |
| Web unit test alone | Biome, web and agent build and tests |
| Agent source | Go tests, Biome, web and agent build and tests, agent integration |
| Worker firewall or network probe | Go tests, ShellCheck and the Docker network test |
| Go test or fixture | Go tests and lint, plus the affected package's specialist jobs, such as the race detector for CLI accounts |
| Server code or embedded files | Go tests, lint, Windows builds and tests, race detector, integration jobs and Playwright |

The Go and web tests read some of each other's files, including translations and shared
fixtures. Those changes run both sets of tests. Outside quick checks, when the Go suite
is skipped, Lint runs the tests that check those dependencies. Files specific to Windows
or macOS skip the Linux server integrations. Native macOS tests run in a separate workflow.

Workflow changes and unknown paths select everything on a ready PR. A missing or
empty diff always selects everything. If path selection fails, all checks run and the
required `Go (test, build)` check fails. That check also rejects a skipped job that the
path rules selected. Other jobs skipped by
their conditions still report to GitHub and satisfy their required checks.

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
