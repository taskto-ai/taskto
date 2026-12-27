# The OAuth broker

The broker is the one process that holds a shared Google OAuth client secret, so that a
person on a self-hosted TaskTo can connect their own Google Drive by signing in to Google
([managed Google sign-in](integrations.md#managed-google-sign-in)) without the workspace
making a Google Cloud project of its own. It is operated by whoever offers that sign-in to
instances (the TaskTo project for its own, or a company for its own servers), on a machine of
its own. An instance reaches it only if its operator sets `-managed-oauth-url`, on the host or in Server admin, to the
broker's address; without that nothing changes on the instance.

It is `taskto oauth-broker`, a subcommand of the one binary, and it is not part of an
instance's install: the instance's `compose.yaml` and its updater never start, update or
check it. It has an image of its own, `taskto-oauth-broker` (about a fifth the size of the
server's: the binary alone, on a static base with no shell, no Node.js, no agent runtime and no
web app), published with each release beside the server's.

## What it sees and keeps

- It sees the Google authorization code and the tokens Google returns for it (when it
  exchanges the code), and a refresh token when an instance asks it to renew one. It sees no
  Drive file and asks Google for no file.
- It keeps nothing durable. A started handoff and the one-time result of its consent are in
  memory for at most the handoff lifetime (10 minutes by default), and a result is given out
  once. A restart drops all of them; the people whose handoff was dropped start again.
- It logs no request, reply, address, code, state, poll value, token or account. It writes a
  start line and, when the HTTP server reports an error, one fixed line without the error's
  text. Its own and Caddy's logs hold no request data (see
  [Logs](#logs-and-monitoring)).
- Google receives the member's consent and account; the instance holds the member's sealed
  connection.

## Running it

```sh
taskto oauth-broker \
  -origin https://broker.example.com \
  -google-client-id-file /run/secrets/google_client_id \
  -google-client-secret-file /run/secrets/google_client_secret \
  -instance-tokens-file /run/secrets/instance_tokens \
  -trusted-proxies 172.29.90.10
```

| Flag | Variable | What |
|---|---|---|
| `-origin` | `TASKTO_OAUTH_BROKER_ORIGIN` | The broker's own public `https` origin, with no path, query or credentials. The Google callback is `<origin>/callback`, and it must be registered at Google exactly so. Required. |
| `-google-client-id-file` | `TASKTO_OAUTH_BROKER_GOOGLE_CLIENT_ID_FILE` | A file holding the OAuth client ID. Required. |
| `-google-client-secret-file` | `TASKTO_OAUTH_BROKER_GOOGLE_CLIENT_SECRET_FILE` | A file holding the OAuth client secret. Required. |
| `-instance-tokens-file` | `TASKTO_OAUTH_BROKER_INSTANCE_TOKENS_FILE` | A file listing the instances that may use the broker, and the hash of each one's secret ([instance credentials](#instance-credentials)). Required: without it the broker does not start. |
| `-listen` | `TASKTO_OAUTH_BROKER_LISTEN` | The address to listen on, plain HTTP, behind the reverse proxy. Default `127.0.0.1:8090`. |
| `-metrics-listen` | `TASKTO_OAUTH_BROKER_METRICS_LISTEN` | An address to serve the [counters of refused requests](#logs-and-monitoring) on, as `GET /metrics`, on a listener of its own. Off by default; never the `-listen` address. It has no login: bind it where only your monitor can reach it. |
| `-trusted-proxies` | `TASKTO_OAUTH_BROKER_TRUSTED_PROXIES` | The reverse proxy's address, whose `X-Forwarded-For` is believed. None by default. Nothing broader than a /24 (IPv4) or /64 (IPv6) is accepted. |
| `-capacity` | `TASKTO_OAUTH_BROKER_CAPACITY` | How many handoffs it holds. Default 4000, at most 20000, and at least what the start allowance fills in one lifetime (below). |
| `-lifetime` | `TASKTO_OAUTH_BROKER_LIFETIME` | How long a handoff lives. Default `10m`, at most `15m`. |
| `-health` | | Asks the running broker (on its `-listen` address) whether it is up, and exits 0 or 1. It needs no other setting and reads no file. |

A flag wins over its variable. No flag or variable takes a credential: the client ID and
secret and the instances' hashes are read from their files, once, at start, and the broker never prints, logs or
returns them. Its messages about a setting never repeat the value that was given.

The broker serves `POST /start`, `GET /callback`, `POST /result` and `POST /refresh` (the three
`POST`s need an instance's credential, `GET /callback` does not) (see
[the broker's README](../internal/oauthbroker/README.md)) and `GET /healthz`, which answers
`ok` and nothing else; every other path is `404`. It calls only Google's pinned
token endpoint, through the `public` egress policy (no private address, no environment proxy,
no redirect).

### The secret files

Each file holds one value and an optional final newline. The broker refuses a file that is
missing, is not a regular file (a directory, a pipe or a device: a pipe with a writer and
nothing written would otherwise block the start), is readable by its group or others, is empty, is over 4 KiB, or holds
anything but printable ASCII; it checks the file it opened, not its path, and reads at most
4 KiB. Make them owner-only, owned by the user the container
runs as (65532):

```sh
install -d -m 0700 -o 65532 -g 65532 secrets
install -m 0400 -o 65532 -g 65532 /dev/stdin secrets/google_client_id       # paste, Ctrl-D
install -m 0400 -o 65532 -g 65532 /dev/stdin secrets/google_client_secret
```

Compose's file secrets are mounted from the host file as it is, so a file the container's
user can't open stops the broker at start (it says which file can't be opened and nothing
else). The secret files are given to the broker and to no other service.

## Instance credentials

Each instance that may use the broker has a credential that the broker's operator issues by
hand. The broker knows an instance by an id and the SHA-256 of its secret; the instance sends
`Authorization: Bearer <id>.<secret>` on every call to `/start`, `/result` and `/refresh`.

- **The credential** is `<id>.<secret>`. The id is 1 to 40 characters of `a-z`, `0-9` and `-`,
  not starting with `-`; the secret is 32 to 128 characters of `A-Za-z0-9_-`, random (at least
  128 bits). One grammar is used by the broker and by the instance's setting
  (`internal/brokercred`).
- **The file** (`-instance-tokens-file`) has one line per instance, `<id> <hash>` with one
  space, where the hash is the lowercase hex SHA-256 of the secret's ASCII bytes (the part
  after the dot, not the whole credential). Blank lines and lines starting with `#` are
  ignored. It is read once at start by the same checks as the Google files (a regular file,
  owner-only, opened and checked as one file), up to 256 KiB. The broker does not start, and
  says which line is wrong without repeating it, when the file is missing, unreadable, empty of
  instances, holds a character that isn't printable ASCII, has a line that isn't `<id> <hash>`,
  repeats an id or a hash, or lists more than 1000 instances.
- **Issuing** one (as the user that owns the file, on the broker's machine):

  ```sh
  id=acme-prod
  secret=$(openssl rand -hex 32)
  { sudo awk 1 secrets/instance_tokens; printf '%s %s\n' "$id" "$(printf %s "$secret" | sha256sum | cut -d' ' -f1)"; } |
    sudo install -m 0400 -o 65532 -g 65532 /dev/stdin secrets/instance_tokens.new
  sudo mv secrets/instance_tokens.new secrets/instance_tokens
  printf 'give this to the instance'"'"'s operator: %s.%s\n' "$id" "$secret"
  docker compose up -d --force-recreate broker
  ```

  `awk 1` copies the file and ends its last line with a newline when it has none, so the new line is never
  joined to the one before it. The file belongs to the broker's user and is mode 0400, so a plain `>>` by anyone else fails;
  the new file is made whole, owner-only and owned by 65532, and renamed over the old one, so
  the broker never sees a half-written list.

  The operator of that instance sets it in the instance's settings (`PUT
  /api/workspaces/{workspace}/managed-oauth/credential`, [the API](api.md#managed-sign-in-credential));
  the instance keeps it sealed and never shows it again. The broker keeps only the hash.
- **Revoking** one: write the file again without its line (`sudo grep -v '^acme-prod ' secrets/instance_tokens`
  into a new owner-only file, as above) and recreate the broker. A restart costs the handoffs of the
  last few minutes, as any restart does. The file is not re-read while the broker runs.
  Replace the file by writing a new owner-only file beside it and renaming it over the old
  one, then recreate the container: a recreated broker with the new file refuses the removed
  instance at once, and a start without the file doesn't happen.
- **Which routes:** `/start` and `/refresh` and `/result` need it; `/callback` is the member's
  browser and never can, and `/healthz` needs none. `/start` spends the shared start
  allowance and the store; `/refresh` has the broker add the Google client secret to a refresh
  token it was handed, so without a credential it would be a way to use the shared client; and
  `/result` keeps a revoked instance from collecting what it started.
- **What a refusal looks like:** a missing, malformed, unknown, revoked or wrong credential,
  or two `Authorization` headers, is the same `401` with `WWW-Authenticate: Bearer`. The check
  compares the hash of the presented secret with the listed one in constant time (an id that
  isn't listed is compared with a fixed one), and happens before every limit, so a request
  with no valid credential never uses any allowance, and the limits below are unchanged.
  Unknown paths and methods are still `404`. A refused credential is counted in the metrics (`reason="unauthorized"`, by route only, never
  by instance) and is not logged: nothing of a request is.
- **Upgrading** a broker that ran without credentials: it no longer starts without the file,
  so every instance that uses it needs a credential first. Issue them, put the file in place
  (`secrets/instance_tokens`, owner-only), add the file's secret to the Compose project (it
  is in `deploy/oauth-broker/compose.yaml`), have each instance's operator set theirs, then
  recreate the broker. Until an instance has set its credential, its members get an error
  that says so and nothing else changes for them. **Rolling back** to a broker image from
  before credentials would accept everyone again: stop the broker instead.

## Behind a reverse proxy: whose address is the client's

The broker limits by client address, and behind a proxy the socket's peer is the proxy.
Decision: **the broker believes `X-Forwarded-For` only from the addresses in
`-trusted-proxies`, which is empty by default.**

- With none listed, the key is the socket's address, whatever headers a request carries; a
  forwarded header is ignored (not refused: an instance behind its own outbound proxy may send
  one). Anyone can write a header, so believing one from anyone would let a single client mint
  a new bucket per request and drive the shared Google client far past every per-address
  limit. The cost of leaving the setting empty behind a proxy is the other way round: every
  client shares the proxy's one bucket, so they are slowed down together, and nothing
  else is exposed. That is the safer failure, so it is the default.
- With the proxy's address listed, a request from that address is keyed by the client address
  in `X-Forwarded-For`: the header's fields are read in the order they arrived, from the right,
  skipping addresses that are themselves trusted, and the first other address is the client. A
  missing, malformed, empty or all-trusted chain falls back to the proxy's own address (one
  shared bucket, never a bucket someone chose); the walk stops at the first address that is not
  trusted, so an entry to its left, valid or not, is never read. An IPv6 client counts as its /64, after the
  trust is decided on the full address.
- The reference deployment turns it on: Caddy has a fixed address on the project's own network,
  outside the pool the other containers draw from, and the broker trusts exactly that address.
  Caddy sets `X-Forwarded-For` to the address it saw and drops what the client sent, as long as
  its own `trusted_proxies` is not set: never set it in that Caddyfile. (Checked against the
  pinned Caddy: a request carrying two forged `X-Forwarded-For` fields reaches the upstream
  with one field, Caddy's peer.)
- Behind more than one proxy, list every proxy address; a CDN's addresses are ranges of
  many machines, so do not list one unless its documentation says it overwrites the header.

## Limits

Every route is limited, per client address and in all, over one-minute windows. A request over
a limit is `429` with `Retry-After`. The total is taken before the address, and an address
that is refused gives its share of the total back, so one address cannot use up the total, and
an address that was never seen does not get a window once the total is gone.

An instance that is told `429` on `/result` keeps its handoff and asks again, so a busy
window delays a sign-in and never ends it. A handoff lives for its lifetime from the moment
its start was admitted, not from the moment it was stored.

| Route | Per address | In all |
|---|---|---|
| `/start` | 30 a minute | 300 a minute |
| `/callback` | 60 a minute | 600 a minute |
| `/result` | 240 a minute | 6000 a minute |
| `/refresh` | 60 a minute | 1200 a minute |

Calls to Google (a callback's exchange and a refresh) also share a budget: 16 at a time in all
and 4 at a time from one address, `503` with `Retry-After` past that. A callback takes its place
before it uses up its state, so one refused for the budget can be tried again, from any address.

The store holds `-capacity` handoffs for `-lifetime`. The start allowance can never fill it:
a fixed one-minute window lets 300 starts in at the end of a window and 300 at the start of the
next, so a lifetime of *n* minutes can hold 300 × (*n* + 1) of them, and the broker refuses to
start with a smaller capacity (3300 at 10 minutes). The memory that costs is at most the
capacity times 32 KiB for results, so the reference Compose file limits the container to 512 MiB.
A handoff that nobody collects is dropped by a sweep every minute, with no request needed.

The start allowance is used only by instances that hold a credential, because `/start`
needs one: a flood of requests with none uses no allowance. The limits are still per client
address and in all, not per instance, so instances behind one address share its share; a limit
per instance id is a later step. `/callback` is the member's browser and stays anonymous. A
flood of connections, or of requests that carry no valid credential, is for the edge (the
host's firewall, a CDN) to absorb, not the broker.

## Deploying

`deploy/oauth-broker/` is a Compose project of its own: the broker, and Caddy for HTTPS with a
certificate it obtains itself. It runs the published `taskto-oauth-broker` image of a release
(its entrypoint is `taskto oauth-broker`, so Compose gives it no command), or builds the same
image from a checkout of that release (`docker build --target oauth-broker .`). The first time
a release is published, its package on ghcr.io is private until someone sets it to public.

1. A machine with Docker Compose, ports 80 and 443 open, and the domain's DNS pointing at it.
2. The Google side (once, by the owner of the Google Cloud project): an OAuth client of type
   *Web application*, with `https://<domain>/callback` as its one authorized redirect URI, and
   the consent screen with the `drive.readonly` scope (and `openid` and `email`). Google's
   verification of that scope, and any security assessment it asks for, must be done before
   the sign-in is offered to people outside the project's test users.
3. The two Google secret files, as above, and `secrets/instance_tokens`, the instances' file
   ([instance credentials](#instance-credentials)), made the same way (`install -m 0400 -o 65532
   -g 65532 /dev/stdin secrets/instance_tokens`).
4. Put the three non-secret settings in a `.env` file in `deploy/oauth-broker/`, where Compose
   reads them for this command and for every later one (`ps`, a rotation, an upgrade), and
   start it from that directory:

   ```sh
   printf '%s\n' TASKTO_BROKER_DOMAIN=broker.example.com TASKTO_VERSION=<release> \
     TASKTO_IMAGE_PREFIX=ghcr.io/taskto-ai/ > .env
   docker compose up -d
   ```

5. Check it: `curl -s https://<domain>/healthz` says `ok`; `docker compose ps` shows the
   broker healthy (its health check is `taskto oauth-broker -health`).
6. On an instance, set `managed_oauth_url` to `https://<domain>`, and have its operator set the
   credential issued for it ([instance credentials](#instance-credentials)).

**Exactly one broker per origin.** Handoffs live in memory, so a second broker behind the same
domain, or a rollout that has two at once, would get a callback for a handoff it never saw
and the person would see an error. The Compose project has one broker and no replicas;
`docker compose up -d` replaces its container by stopping the old one first (up to 40 seconds:
it finishes the requests it has for 20 seconds, then closes what is left). A restart, an
upgrade or a rotation therefore costs the handoffs of the last few minutes: those people
start again. A renewal of an existing connection is not lost: the instance keeps its refresh
token and tries again.

The container has no published port. Caddy reaches the broker's listener over the project's network, and any
container on that network can connect to the metrics port too, so attach only your monitor to it. The container has a
read-only filesystem, no capabilities, `no-new-privileges`, no volume, and limits on memory
and processes. The image declares no volume and holds no shell, so there is nothing writable
to mount and nothing to log in to; to look inside it, run a second container on the project's
network.

## Logs and monitoring

- The broker's output is its start and stop lines. Caddy's log excludes the reverse proxy's
  error entries and the access log: when the broker is down, Caddy's default error entry for
  a callback would hold the whole address, with its one-time code and its state (checked
  against the pinned Caddy: with the exclusion, a request to a broker that is down leaves no
  line holding its query; without it, one line holds it).
- Because nothing about requests is logged, the answers that mean trouble are counted instead (a `401` for a refused credential, a `429`, `502` or `503`).
  With `-metrics-listen` set (the reference Compose file does: port 9190, on the project's
  network, published nowhere, and never one Caddy forwards to), `GET /metrics` on that address
  gives `taskto_oauth_broker_refusals_total{route,reason,status}` in the Prometheus text format:
  how many requests the broker refused since it started, by route (`start`, `callback`,
  `result`, `refresh`) and by reason.

  | Reason | Status | What it means |
  |---|---|---|
  | `unauthorized` | 401 | `/start`, `/result` or `/refresh` came with no credential the broker lists: an instance whose credential was revoked or mistyped, or anyone else; a steady count from the same machine is worth a look at the edge |
  | `limited_address` | 429 | one address went over its limit; a few are normal, a steady count is one client misbehaving or, behind a proxy not listed in `-trusted-proxies`, every client sharing one bucket |
  | `limited_total` | 429 | the whole route's allowance was used up; the broker is busy or being used up by many addresses |
  | `upstream_busy` | 503 | too many calls to Google at once; Google is slow, or one address is sending many |
  | `store_full` | 503 | `/start` found the handoff store full: more people signing in than `-capacity` holds |
  | `unavailable` | 503 | a start or a callback could not be finished (the provider gave no usable address, or the handoff ended while Google was asked) |
  | `provider_unreachable` | 502 | `/refresh` got no usable answer from Google |

  Every series is listed, at 0 until it happens, and the counters hold no address, token or
  other request data: the labels are these closed lists, nothing else. They are in memory and
  start again at 0 with the process (`rate()` and `increase()` treat that as a reset). Anyone
  who can reach the port can read them, which tells them how busy the broker is and nothing
  more, so keep it off the public network. To scrape it from the same machine, run the
  monitor on the project's network: `docker run --rm --network taskto-oauth-broker_default
  <image with wget or curl> <command> http://broker:9190/metrics`. Alert on a steady rise of
  `store_full` (raise `-capacity` within its limits) and of `provider_unreachable`.
- A broker that is down shows nowhere in its counters. Watch from outside: probe `https://<domain>/healthz` from a service
  that is not on this machine and alert when it does not say `ok`, alert when the container
  restarts (`docker compose ps`, or the host's own monitor), and watch the certificate's
  expiry. A broker that answers `/healthz` but never gives a result is found by the owner's
  periodic sign-in test (below), not by these.

## Key rotation and incidents

- **The client secret** (a routine rotation, or it may have been seen): in the Google Cloud
  console add a second client secret, write it to `secrets/google_client_secret`, run
  `docker compose up -d --force-recreate broker`, check `/healthz` and one sign-in, then
  disable the old secret. The client ID is not rotated: Google ties a refresh token to the
  client ID, so a new ID would end every member's connection. (Confirm in the real-account
  test before launch that a renewal still works after a secret rotation.)
- **The broker's machine may have been entered:** it held the client secret, and in memory the
  handoffs of the last few minutes. Stop it, rotate the secret as above on a clean machine,
  and tell the owner of the Google project; tokens it handed out during that time are the
  members' own, and each member can revoke them in their Google account's security page.
- **A member's connection may be misused:** it lives on the instance, sealed; disconnect it
  there. The broker holds nothing to revoke.
- **Google disables the client** (verification lapses, abuse report): `POST /refresh` answers
  `502`, and consent fails; instances show their members "provider unreachable" and keep the
  connections; fix the client at Google. Custom clients on instances are unaffected.

## What is not here

- Google's verification of `drive.readonly`, the consent screen's privacy policy, and a real
  account's sign-in test through a deployed broker: the owner's, before anyone outside the
  project can use it.
- Limits per instance id (the credential makes them possible; today's limits are kept), and
  reading the instances' file again without a restart.
