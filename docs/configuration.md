# Configuration reference

`bin/taskto` (the `taskto` of the container image) is the whole server: the HTTP API, the web
app and the database. It keeps its data in one directory (`./data` by default), with the SQLite
database in `taskto.db`, and brings the database schema up to date when it starts. This page
lists every setting it takes, the config file, the health check, the agent runtime and the
other `taskto` commands. To install it, see [install.md](install.md).
Most of these are easier to change in the app: [Changing the server's settings](server-settings.md) is the
guide in plain words.

## Settings

The flags, their environment variables and their config-file keys are defined in
`internal/config/config.go`, and `taskto -h` prints them with their usage text. A test
(`TestConfigurationReferenceListsEverySetting`) fails when a setting the server accepts is
missing from the table below or its environment variable or config-file key differs, and the
tests of the Server admin screen read its "From the screen" column.

Each setting can be given as a flag, an environment variable or a line in a config
file. A flag beats an environment variable, which beats the config file, which beats
the default.

| Flag | Environment | Config file | Default | What it does | From the screen |
|---|---|---|---|---|---|
| `-addr` | `TASKTO_ADDR` | `addr` | `127.0.0.1:8080` | address to listen on | never |
| `-data-dir` | `TASKTO_DATA_DIR` | `data_dir` | `data` | where the database and other data live | never |
| `-insecure-cookies` | `TASKTO_INSECURE_COOKIES` | `insecure_cookies` | `false` | send the session cookie over plain http (local development only) | never |
| `-audit-log-stdout` | `TASKTO_AUDIT_LOG_STDOUT` | `audit_log_stdout` | `false` | also write every audit event to standard output as one JSON line with the fields of the audit export, for a log shipper ([audit.md](audit.md#forwarding-to-a-siem)) | yes |
| `-trusted-proxies` | `TASKTO_TRUSTED_PROXIES` | `trusted_proxies` | | reverse proxies whose `X-Forwarded-For` gives the client's address: comma-separated IP addresses or CIDR prefixes ([install.md](install.md#the-clients-address-behind-a-proxy)) | yes |
| `-sso-providers` | `TASKTO_SSO_PROVIDERS` | `sso_providers` | | the single sign-on providers file, JSON ([sso.md](sso.md)); needs `-public-url`. The screen never sets this path: it saves providers as sealed rows of its own, which a host's file or pin of this setting overrides | not yet |
| `-public-url` | `TASKTO_PUBLIC_URL` | `public_url` | | the server's external `https` origin, such as `https://taskto.example.com`, which the links in email, single sign-on's redirect URIs and integrations' webhook addresses are built on (the reverse proxy must forward `POST /hooks/*`; a change saved through the server settings route applies after a restart) | yes |
| `-sign-in-hosts` | `TASKTO_SIGN_IN_HOSTS` | `sign_in_hosts` | | host names people may sign in at besides `-public-url`'s: comma-separated exact names, each with its port when that isn't 443 or 80, at most 20, no wildcards ([install.md](install.md#the-addresses-people-sign-in-at)). The agent's browsers can't open them either. A change applies after a restart | yes |
| `-sign-in-host-check` | `TASKTO_SIGN_IN_HOST_CHECK` | `sign_in_host_check` | `warn` | what happens to a sign-in under any other host name: `warn` (it works, and the name is logged and shown in Server admin) or `refuse`. Does nothing without `-public-url`. A new server that starts with a public URL saves `refuse` for itself ([install.md](install.md#the-addresses-people-sign-in-at)) | yes |
| `-disable-password-login` | `TASKTO_DISABLE_PASSWORD_LOGIN` | `disable_password_login` | `false` | turn password logins off, so everyone signs in with a provider; as a flag it needs `-sso-providers` (providers saved on the screen are turned on from the screen's settings, not by this flag). The screen turns it on only for an operator who signed in with a provider that will start again ([sso.md](sso.md#turning-passwords-off)), and leaves it to the host when the host names the providers | yes |
| `-workspace-creation` | `TASKTO_WORKSPACE_CREATION` | `workspace_creation` | `admins` | who may create more workspaces than setup's: `admins` (an admin of any workspace), `anyone` (everyone signed in) or `off` ([install.md](install.md#who-may-create-a-workspace)) | yes |
| `-provider-egress-workspace` | `TASKTO_PROVIDER_EGRESS_WORKSPACE` | `provider_egress_workspace` | `any` | where workspaces' provider accounts may connect: `any`, `public`, or a comma-separated list of `public`, hosts, IP addresses and CIDR prefixes ([install.md](install.md#where-provider-accounts-may-connect)) | yes |
| `-provider-egress-personal` | `TASKTO_PROVIDER_EGRESS_PERSONAL` | `provider_egress_personal` | `any` | the same for members' personal provider accounts | yes |
| `-smtp-host` | `TASKTO_SMTP_HOST` | `smtp_host` | | the SMTP server that sends the server's email; empty means no email ([install.md](install.md#email)) | yes |
| `-smtp-port` | `TASKTO_SMTP_PORT` | `smtp_port` | `587`, `465` or `25` | the SMTP server's port, by `-smtp-security` | yes |
| `-smtp-security` | `TASKTO_SMTP_SECURITY` | `smtp_security` | `starttls` | `starttls`, `tls` (implicit TLS) or `none` (a trusted local relay, with no sign-in) | yes |
| `-smtp-from` | `TASKTO_SMTP_FROM` | `smtp_from` | | the sender: an address, or `Name <address>`; needed with `-smtp-host` | yes |
| `-smtp-username` | `TASKTO_SMTP_USERNAME` | `smtp_username` | | the user to sign in as; goes with `-smtp-password-file` | yes |
| `-smtp-password-file` | `TASKTO_SMTP_PASSWORD_FILE` | `smtp_password_file` | | the file the SMTP password is read from at startup (an absolute path); when it is set the host pins the password, and without it the password can be saved through the server settings route, sealed, and is never shown | not yet |
| `-smtp-egress` | `TASKTO_SMTP_EGRESS` | `smtp_egress` | `any` | where the SMTP connection may go, as the provider accounts' policy above | yes |
| `-integration-egress` | `TASKTO_INTEGRATION_EGRESS` | `integration_egress` | `public` | where calls to integrations' providers (Stripe, Square) may go: `public` (addresses checked on every connection), `any`, or a list as for the provider accounts' policy above ([integrations.md](integrations.md#egress)) | yes |
| `-managed-oauth-url` | `TASKTO_MANAGED_OAUTH_URL` | `managed_oauth_url` | | the `https` address of a managed Google sign-in broker; empty means off, and members connect Google Drive only through the workspace's own OAuth client ([oauth-broker.md](oauth-broker.md)) | yes |
| `-app-gallery-url` | `TASKTO_APP_GALLERY_URL` | `app_gallery_url` | | the `https` address of a signed app gallery's catalog; empty means no gallery; needs `-app-gallery-key` ([gallery.md](gallery.md)) | yes |
| `-app-gallery-key` | `TASKTO_APP_GALLERY_KEY` | `app_gallery_key` | | the base64 Ed25519 public key the catalog is signed with; two, comma-separated, while the gallery changes its key | yes |
| `-app-gallery-egress` | `TASKTO_APP_GALLERY_EGRESS` | `app_gallery_egress` | `public` | where the gallery fetch may go, as the integrations' policy above | yes |
| `-paired-computers` | `TASKTO_PAIRED_COMPUTERS` | `paired_computers` | `false` | let members pair their own computers to this server; the reverse proxy must pass WebSocket upgrades on `/node/tunnel` ([paired-computers.md](paired-computers.md)) | yes |
| `-computer-terminals` | `TASKTO_COMPUTER_TERMINALS` | `computer_terminals` | `false` | let people open a terminal on their own paired computer, where its owner turned that on at the computer and in Settings ([paired-computers.md](paired-computers.md#a-terminal-on-the-computer)). Requires `-paired-computers` | yes |
| `-update-status-dir` | `TASKTO_UPDATE_STATUS_DIR` | `update_status_dir` | | where the host's updater writes the status operators see in Server admin → Updates and backups (read-only; an absolute path; [install.md](install.md#automatic-updates)) | never |
| `-update-request-dir` | `TASKTO_UPDATE_REQUEST_DIR` | `update_request_dir` | | where Update now (Server admin → Updates and backups) puts its request for the host's updater to take (writable; an absolute path; [install.md](install.md#update-now)) | never |
| `-capacity-report-dir` | `TASKTO_CAPACITY_REPORT_DIR` | `capacity_report_dir` | | where the host's collector writes the capacity report that Server admin → Capacity reads (read-only; an absolute path; [install.md](install.md#capacity-report)) | never |
| `-restore-drill-dir` | `TASKTO_RESTORE_DRILL_DIR` | `restore_drill_dir` | | where the host's restore drill writes `drill.json`, whose last result Server admin → Capacity shows (read-only; an absolute path; [install.md](install.md#restore-drill-report)) | never |
| `-removals-log-dir` | `TASKTO_REMOVALS_LOG_DIR` | `removals_log_dir` | | the directory of the removals log: every member removed and account disabled or deleted, which `taskto restore` replays so they stay out (writable; an absolute path outside the data directory; empty is off, and then a restore needs `-without-removals-log`; [install.md](install.md#the-removals-log)) | never |
| `-agent` | `TASKTO_AGENT` | `agent` | `false` | run the agent runtime (see below) | yes |
| `-agent-node` | `TASKTO_AGENT_NODE` | `agent_node` | `node` | Node.js executable for the agent runtime, looked up in `PATH` unless it is a path | never |
| `-agent-entry` | `TASKTO_AGENT_ENTRY` | `agent_entry` | see below | the agent runtime's entry point | never |
| `-agent-providers` | `TASKTO_AGENT_PROVIDERS` | `agent_providers` | | the operator's model providers file ([agent-providers.md](agent-providers.md)), offered to everyone before the providers users and workspaces add; without it, only the providers people add and the CLI workers | never |
| `-cli-workers` | `TASKTO_CLI_WORKERS` | `cli_workers` | `local`, or `off` where the server could act as root | run conversations on the users' own Claude Code, Codex and Grok Build logins, on Antigravity (`container` only), and on OpenCode, which uses its free models or a key the person imports ([cli-workers.md](cli-workers.md#opencode-accounts)): `off`, `container` (a worker of its own, see `-cli-worker-socket`), `local` (one-user instances only) or `local-unsafe` (development) ([cli-workers.md](cli-workers.md)) | yes |
| `-terminals` | `TASKTO_TERMINALS` | `terminals` | `false` | Personal desk shells in a [dedicated worker](cli-workers.md#isolated-terminal-worker). Requires container CLI workers and refuses the unsafe override. | yes |
| `-local-terminals` | `TASKTO_LOCAL_TERMINALS` | `local_terminals` | `false` | Let the one person of this server open a shell of the server's own account, from a browser on this same machine ([cli-workers.md](cli-workers.md#terminals-in-local-mode)). The server refuses to start unless `-cli-workers local` is set by name, `-addr` is a loopback address, `-public-url` is empty and the unsafe override is off. | never |
| `-local-terminal-folders` | `TASKTO_LOCAL_TERMINAL_FOLDERS` | `local_terminal_folders` | | Folders such a shell may start in besides the home folder: up to 32 absolute paths, separated by commas (so a path with a comma can't be named), without links in them. | never |
| `-cli-worker-socket` | `TASKTO_CLI_WORKER_SOCKET` | `cli_worker_socket` | | the CLI worker's socket; needed with `-cli-workers container` | never |
| `-cli-proxy-listen` | `TASKTO_CLI_PROXY_LISTEN` | `cli_proxy_listen` | `127.0.0.1` on a free port with `local` and `local-unsafe`; none with `container` | where the per-turn proxy listens (workspaces' shared CLI accounts, and taskto's tools for CLI turns), apart from the public address: `host:port`, or `unix:/path` in container mode, for the worker to relay (a `unix:` listener is accepted and unused with `off`, which is how Compose passes it, and refused with `local` and `local-unsafe`; [account-switching.md](account-switching.md)) | never |
| `-cli-proxy-url` | `TASKTO_CLI_PROXY_URL` | `cli_proxy_url` | its listen address with `local` and `local-unsafe` | the per-turn proxy as the CLIs reach it, such as `http://127.0.0.1:8081`; needs `-cli-proxy-listen`; in container mode it is required whenever `-cli-proxy-listen` is set, TCP or `unix:`, and with a `unix:` listener it is the worker's relay's URL | never |
| `-cli-files-max-files` | `TASKTO_CLI_FILES_MAX_FILES` | `cli_files_max_files` | `5000` | most files a CLI conversation's working folder of the person's files holds, from 1 to 7000; the rest aren't written and the CLI is told which ([cli-files.md](cli-files.md)) | yes |
| `-cli-files-max-bytes` | `TASKTO_CLI_FILES_MAX_BYTES` | `cli_files_max_bytes` | `512MiB` | most bytes that working folder holds, in bytes or with KiB, MiB or GiB | yes |
| `-cli-files-max-file` | `TASKTO_CLI_FILES_MAX_FILE` | `cli_files_max_file` | `100MiB` | largest file written to that working folder or saved back from it, never over the knowledge base's file limit | yes |
| `-cli-files-per-person` | `TASKTO_CLI_FILES_PER_PERSON` | `cli_files_per_person` | `3` | working folders kept per person, from 1 to 50; past it the oldest is saved and removed | yes |
| `-cli-files-seconds` | `TASKTO_CLI_FILES_SECONDS` | `cli_files_seconds` | `120` | seconds a call that writes or collects a working folder may take, from 1 to 900 | yes |
| `-browser` | `TASKTO_BROWSER` | `browser` | `false` | give the agent a browser per user, with a live view and hand-over for logins; it runs with `-cli-workers` `off` (in the server's own process), `container`, `local` or `local-unsafe`; with `-cli-workers` unset on a server that could act as root, where CLI workers default to `off`, the server refuses to start with it ([agent-browser.md](agent-browser.md)) | yes |
| `-browser-chromium` | `TASKTO_BROWSER_CHROMIUM` | `browser_chromium` | `chromium` | the agent browser's Chromium in local mode, looked up in `PATH`; by default `chromium`, then `chromium-browser` | never |
| `-unsafe-privileged-agents` | `TASKTO_UNSAFE_PRIVILEGED_AGENTS` | `unsafe_privileged_agents` | `false` | development only: start the agent runtime and `local` CLI workers even when the server runs as root or has a passwordless `sudo` ([agent-safety.md](agent-safety.md)) | never |
| `-kb-max-file-size` | `TASKTO_KB_MAX_FILE_SIZE` | `kb_max_file_size` | `2GiB` | largest file of any kind in the knowledge base (bytes, or with `KiB`, `MiB`, `GiB`) | yes |
| `-kb-large-file-size` | `TASKTO_KB_LARGE_FILE_SIZE` | `kb_large_file_size` | `50MiB` | files other than Markdown over this size are kept out of git, unversioned, as audio, video and heavy binaries such as archives always are; also the largest Markdown document ([api.md](api.md#unversioned-files)) | yes |
| `-kb-max-repo-size` | `TASKTO_KB_MAX_REPO_SIZE` | `kb_max_repo_size` | `1GiB` | cap on each space's knowledge-base repository, history included (unversioned files' bytes aside) | yes |
| `-kb-max-unversioned-size` | `TASKTO_KB_MAX_UNVERSIONED_SIZE` | `kb_max_unversioned_size` | `20GiB` | cap on the bytes of each space's unversioned files together | yes |
| `-storage-quota-workspace` | `TASKTO_STORAGE_QUOTA_WORKSPACE` | `storage_quota_workspace` | unlimited | most each workspace may store in all its spaces together, knowledge base and app photos (bytes, or with `KiB`, `MiB`, `GiB`); writes over it are refused ([quotas.md](quotas.md)) | yes |
| `-storage-quota-user` | `TASKTO_STORAGE_QUOTA_USER` | `storage_quota_user` | unlimited | most each member's private space may store, in each workspace they belong to ([quotas.md](quotas.md)) | yes |
| `-record-max-kib` | `TASKTO_RECORD_MAX_KIB` | `record_max_kib` | `64` | largest record of the record store, in KiB, from 1 to 1024; a larger create or update is refused ([record-store.md](record-store.md#limits)) | yes |
| `-record-page-size` | `TASKTO_RECORD_PAGE_SIZE` | `record_page_size` | `100` | most records of the record store in one page of a list, from 1 to 1000 ([record-store.md](record-store.md#limits)) | yes |
| `-space-deletion-days` | `TASKTO_SPACE_DELETION_DAYS` | `space_deletion_days` | `30` | days, from 1 to 365, between a request to delete a shared space, or a whole workspace, and the earliest the purge may start; a space is archived and a workspace suspended at once, and an admin (the operator, for a workspace) can cancel until then ([install.md](install.md#deleting-a-shared-space), [install.md](install.md#deleting-a-workspace)) | yes |
| `-account-deletion-days` | `TASKTO_ACCOUNT_DELETION_DAYS` | `account_deletion_days` | `14` | days, from 1 to 365, a deleted account is kept, switched off, before what it owned alone is purged; an operator can cancel until then ([install.md](install.md#privacy-and-account-deletion)) | yes |
| `-search-vector-cache` | `TASKTO_SEARCH_VECTOR_CACHE` | `search_vector_cache` | `1GiB` | most memory semantic search keeps vectors in, or `off`; a passage of 768 dimensions takes about 3 KiB, so 200,000 take about 600 MiB. Spaces that don't fit are read from the database at each search, about 25 times slower | yes |
| `-dictation-local` | `TASKTO_DICTATION_LOCAL` | `dictation_local` | `parakeet-v3` | the server's speech model for workspaces using the `local` engine (the workspace default; an admin can also choose the hosted API or an installed add-on): `parakeet-v3`, `whistle` or `off`; downloaded on first use ([install.md](install.md#dictation)) | yes |
| `-dictation-cache` | `TASKTO_DICTATION_CACHE` | `dictation_cache` | `<data-dir>/cache/dictation` | where the local speech model's files are kept | never |
| `-speech-local` | `TASKTO_SPEECH_LOCAL` | `speech_local` | `off` | the server's voice for spoken replies in workspaces using the `local` engine: `off` (the default; you opt in) or `supertonic`; downloaded on first use ([speech.md](speech.md#the-local-voice)) | yes |
| `-speech-cache` | `TASKTO_SPEECH_CACHE` | `speech_cache` | `<data-dir>/cache/speech` | where the local voice's files are kept | never |
| `-addons-dir` | `TASKTO_ADDONS_DIR` | `addons_dir` | `<data-dir>/addons` | where the operator installs add-ons such as Desert Ant Voz ([install.md](install.md#dictation)) | never |
| `-audit-retention` | `TASKTO_AUDIT_RETENTION` | `audit_retention` | `365` | days, from 1 to 36500, the audit log keeps its events, or `off` to stop deleting them by age (a workspace's events still go when it is deleted; [audit.md](audit.md)) | yes |
| `-app-deleted-retention` | `TASKTO_APP_DELETED_RETENTION` | `app_deleted_retention` | `90` | days, from 1 to 36500, a deleted record of an app or of the record store stays restorable; after them it and its history are removed, or `off` to keep them for ever ([install.md](install.md#deleted-records-of-apps)) | yes |
| `-session-lifetime` | `TASKTO_SESSION_LIFETIME` | `session_lifetime` | `43200` | minutes, from 60 to 43200 (30 days), a login session lasts from its creation; a shorter value ends the sessions older than it ([install.md](install.md#session-lifetime-and-idle-timeout)) | yes |
| `-session-idle-timeout` | `TASKTO_SESSION_IDLE_TIMEOUT` | `session_idle_timeout` | `off` | minutes, from 15 to 43200, a login session may go unused before it ends, or `off` for no idle limit; a shorter value ends the sessions idle for longer ([install.md](install.md#session-lifetime-and-idle-timeout)) | yes |
| `-access-token-max-days` | `TASKTO_ACCESS_TOKEN_MAX_DAYS` | `access_token_max_days` | `off` | days, from 1 to 365, an access token may last from its creation, or `off` for no cap (today's behaviour); while it is set a token with no expiry or a later one is refused, and one older than the cap is refused with `401`; a shorter value ends the tokens older than it ([install.md](install.md#access-token-lifetime)) | yes |
| `-max-concurrent-turns` | `TASKTO_MAX_CONCURRENT_TURNS` | `max_concurrent_turns` | `off` | agent turns this server runs at once, from 1 to 100000000, or `off` for no limit (today's behaviour); it counts every person's turns together, built-in agent and CLI, and sits beside the per-account caps of the CLI workers, never instead of them; a turn over it is refused with `429 instance_turns_busy`, and lowering it never stops a running turn ([sizing.md](sizing.md#per-instance-limits)) | yes |
| `-max-open-streams` | `TASKTO_MAX_OPEN_STREAMS` | `max_open_streams` | `off` | live event streams this server keeps open at once, from 1 to 100000000, or `off` for no limit (today's behaviour); it counts the conversations' streams and the live resources' (whiteboards, presence) of every person together, beside the 16 per person; a stream over it is refused with `429 instance_streams_full`, and lowering it never closes an open stream ([sizing.md](sizing.md#per-instance-limits)) | yes |
| `-search-max-documents` | `TASKTO_SEARCH_MAX_DOCUMENTS` | `search_max_documents` | `off` | documents the search index holds, from 1 to 100000000, or `off` for no limit (today's behaviour); past it a new document is left out of the index (never removed from it, and an edit of an indexed one is always kept) and a search says `corpus_full` in its notices; lowering it removes nothing ([sizing.md](sizing.md#per-instance-limits)) | yes |
| `-push-contact` | `TASKTO_PUSH_CONTACT` | `push_contact` | `https://taskto.ai` | how browsers' push services can reach whoever runs the server (the VAPID contact): a `mailto:` or `https:` URL ([install.md](install.md#web-push-notifications)) | yes |
| `-config` | `TASKTO_CONFIG` | | | config file to read | never |
| `-version` | | | `false` | Print the version and exit | — |

## The config file

The config file is a small subset of TOML: `key = value` lines, strings in double
quotes, `true`/`false`, and `#` comments.

```toml
# taskto.toml
addr = "0.0.0.0:8080"
data_dir = "/var/lib/taskto"
```

## Health

`GET /healthz` reports the version, whether the database answers, and the agent runtime's
state (`agent`: `off`, `starting`, `ready` or `stopped`). It returns 503 when the database
doesn't answer; the agent runtime doesn't change the status, because the server works
without it. `ready`, `warming` and `failed` in the same reply, and `GET /healthz/ready`, say whether the
start-up work (storage counters, search sync, whiteboard recovery) has finished, and which task still failed after its retries
([api.md](api.md#get-healthzready)).

## The agent runtime

The agent runs in a Node.js sidecar (`agent/`, Node 22.19+) that the server starts,
restarts when it exits, and stops. It is off by default, and `make dev-server` turns it on. The container image sets `TASKTO_AGENT_DEFAULT=true`,
which makes on the default without fixing it: Server admin can turn the agent off, and `-agent` or `TASKTO_AGENT` on the host still wins.
`TASKTO_AGENT_DEFAULT` has no flag and no config-file key.
It keeps its state in the data directory: its database in `agent/agent.db`, its socket
in `agent/run/agent.sock`, in a directory only the server's user may enter, and the
providers file the server writes for it, `agent/providers.json`, with its API keys in
`agent/keys/`. None of these is configured separately. A Unix socket path can't be longer than 103 bytes, so if the data
directory's path is too long the server stops and says so: choose a shorter one.

Without `-agent-entry`, the server looks for `agent/dist/index.js` (built by
`pnpm --filter @taskto/agent build`) next to its binary, one directory above it (as with
`bin/taskto` in a checkout), then in the working directory. If the Node.js executable, the
entry point or the providers file is missing, the server doesn't start. The sidecar's
stdin is a pipe from the server, and it exits when that closes, so it never outlives the
server, even one killed with `kill -9`.

The data directory also holds `server.key`, which encrypts the provider API keys stored in
the database. Without it those keys are lost, and with both anyone can read them: `taskto
backup` includes it, so keep backups as private as the server and encrypt them before they
leave the machine.

## First start

On first start the server has no users, and prints a one-time setup token to its log.
`POST /api/setup` with that token creates the owner and the first workspace, so only
someone who can read the server's log can set it up. The owner invites the rest. Serve it
over HTTPS: the session cookie is `Secure`. See [install.md](install.md) and
[api.md](api.md).

## Signing in to a coding agent from the command line

`taskto cli-login <claude|codex|grok> [-account n] [-config file] [-data-dir dir]` finishes a coding
agent's sign-in on a server with `-cli-workers local`, beside the running server
([cli-workers.md](cli-workers.md#signing-in-from-the-command-line-in-local-mode)).

## Backups and maintenance commands

`taskto backup [-config file] [-data-dir dir] [-uncompressed] FILE|-` writes a consistent
snapshot of the data directory while the server runs: SQLite databases through `VACUUM
INTO`, other files (`server.key`, the spaces) as they are; `-uncompressed` writes a plain
tar, for restic. `taskto restore [-config file] [-data-dir dir] [-verify [-report FILE] [-sample N] [-require-sealed]] FILE|-` restores one into
an empty data directory. Both find the data directory as the server does, and the
[removals log](install.md#the-removals-log): a backup carries a copy of it, and
`taskto restore-removals-log [-config file] [-data-dir dir] [-removals-log-dir dir] [-set-aside] FILE|-`
puts the copy of a backup in the log's directory, for a
[restore on a new machine](install.md#restore-on-a-new-machine). The install
guide sets up backups the server can't delete: restic into an append-only rest-server, or
a bucket with object lock, with pruning done elsewhere. `taskto backup-schedule` sends one
there every night, retries a failed night, and keeps the outcome where admins see it
(Server admin → Updates and backups) and monitoring can (`/healthz/backup`). Its settings are flags or
variables, not lines of the config file:

| Variable | Flag | Default | What |
|---|---|---|---|
| `TASKTO_BACKUP_AT` | `-at` | `03:15` | the time of the nightly backup, `HH:MM` in UTC, and where `-every` counts from |
| `TASKTO_BACKUP_EVERY` | `-every` | nightly | how often to back up instead: `1h` or more, dividing a day evenly |
| `TASKTO_BACKUP_RETRIES` | `-retries` | `6`; `3` with `-every` | how many times a failed backup is tried again |
| `TASKTO_BACKUP_RETRY_EVERY` | `-retry-every` | `1h`; a twelfth of the interval with `-every` | the time between tries |
| `TASKTO_BACKUP_TIMEOUT` | `-timeout` | `4h`; twice the interval, `4h` at most, with `-every` | how long one backup may take |

See [install.md](install.md#backups).

`taskto conversations check` finds conversations the server and the agent runtime disagree
about, and `taskto conversations -lost -orphans clean` removes them. See
[install.md](install.md#conversations-out-of-step-with-the-agent-runtime).
`taskto agent-compact` compacts the agent runtime's database by hand, with the server
stopped, when it is too large for the runtime to compact at its start. See
[install.md](install.md#privacy-and-account-deletion).
