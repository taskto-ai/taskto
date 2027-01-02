# Installing taskto.ai

taskto.ai runs as one container: the Go server, with the web app inside it, and the agent
runtime's Node.js sidecar, which the server starts and supervises. Its data lives in one
volume. This guide takes you from nothing to a server behind HTTPS, with backups, in a few
minutes. It is the same for one person or a company: a company invites its people after
setup.

You need Docker with Compose (v2), and for HTTPS a domain name pointing at the machine with
ports 80 and 443 open. What the server did on two measured machines, and what has not been
tested, is on [sizing](sizing.md#tested-profiles).

> **One server process per data directory.** Exactly one `taskto` server uses a data
> directory (the `/data` volume) at a time. Agents, scripts and people may read the spaces'
> files under `workspaces/`, but never write their git repositories: every change goes
> through the server, which lets one writer at a time change a space, checks each change
> against the version it was based on, and keeps the search index in step. A second
> process writing the same repositories races the server and can lose or corrupt changes.
>
> The server enforces it. Before it opens anything in the data directory it locks
> `taskto.lock` there, and holds the lock until it exits, however it exits. A second
> server on the same directory (two containers on one volume, with `--scale` or a second
> Compose project pointed at `taskto_data`) exits at once with `data directory /data is
> in use by another taskto process (pid N)`. The lock is the kernel's (`flock`), not the
> file: the file stays after the server stops or crashes, and is no obstacle to the next
> one. Don't count on it across machines that share a network filesystem: run one server
> per data directory, on one host.

## 1. Start it

```sh
git clone https://github.com/taskto-ai/taskto.git taskto && cd taskto
docker compose up -d
```

This builds the image (`Dockerfile`) and starts it. The server listens on
`127.0.0.1:8080` only, so nothing outside this machine can reach it yet. Check it:

```sh
curl http://127.0.0.1:8080/healthz
```

It answers `{"agent":"ready","database":"ok","status":"ok","version":"dev"}`, among other fields.

`agent` is `starting` for a moment, then `ready`. The first build takes a few minutes.

`/healthz` answers as soon as the database does: it says the process is alive. After a restart the
server still counts each space's storage, catches the search index up and finishes unsaved whiteboards
in the background. `ready` in the same reply is `true` once all of that has finished its first pass, and
`warming` names what is left (`knowledge_counters`, `search_sync`, `whiteboard_recovery`). A proxy or a
script that should wait for a complete server asks `GET /healthz/ready` instead: `503` while anything is
warming, `200` after, with no login and nothing but those closed words in the body. It is
optional: the Compose healthcheck, the updater and the runbook keep asking `/healthz`, whose status code
doesn't depend on it. A task that fails is tried again a few times; if it still fails it is listed in `failed` (and the
server logs why) and no longer holds `ready` back, so a failed task never keeps the install out of service. Read
`failed` in the same replies and the log when it is not empty.

Compose reads settings for itself from a `.env` file next to `compose.yaml`. Name the
version you run there (the one you checked out, here with `git checkout v0.1.0`); it tags the image and is
what `/healthz` reports:

```ini
# .env
TASKTO_VERSION=v0.1.0
```

What the image does:

- runs as a non-root user (65532), on a read-only root filesystem, with no Linux
  capabilities (`compose.yaml`);
- keeps everything in the `/data` volume (`taskto_data`): the database, the agent's
  database, `server.key` (which encrypts the provider API keys stored in the database), and
  the spaces' files under `workspaces/`;
- runs the agent runtime unless it is turned off (`TASKTO_AGENT_DEFAULT=true`, a default that Server admin
  or `TASKTO_AGENT` can change); without a providers file or a provider
  account it has no model yet (see [Models](#models));
- is based on a distroless Node.js image: no shell or package manager inside.

### Prebuilt images

Instead of building, you can run the public images the project's CI publishes
(`.github/workflows/images.yml`) to the GitHub Container Registry, under the `taskto-ai`
organisation:

| Image | What |
|---|---|
| `ghcr.io/taskto-ai/taskto` | the server |
| `ghcr.io/taskto-ai/taskto-cli-worker` | the [CLI worker](#cli-workers) |
| `ghcr.io/taskto-ai/taskto-terminal` | the [terminal worker](cli-workers.md#isolated-terminal-worker), which runs beside the CLI worker |
| `ghcr.io/taskto-ai/taskto-backup` | the [backup job](#backups) |
| `ghcr.io/taskto-ai/taskto-oauth-broker` | the managed sign-in [broker](oauth-broker.md), for whoever offers that sign-in; no instance runs it, and the updater never pulls it |

- Each commit on `main` is tagged with its full SHA, and each release with its version tag
  (`v0.2.0`). Tags are immutable: CI never pushes a tag that exists, so a tag always means
  the same image. There is no `latest`; pin the tag you run.
- Releases' images are kept. Of `main`, only the newest commit's are: once a day
  `.github/workflows/images-prune.yml` deletes those of earlier commits, after the newest has
  passed CI and has all its images. A server that runs an earlier commit goes on with the image
  it has, but can't pull it again, so pin a release unless you follow `main`. If CI builds a
  deleted commit's images again, they are new builds under the same tag.
- They are built for linux/amd64.
- `/healthz` reports the tag as the version.

Point Compose at them with the registry path, its trailing `/` included, and the tag, then
pull instead of building:

```ini
# .env
TASKTO_IMAGE_PREFIX=ghcr.io/taskto-ai/
TASKTO_VERSION=v0.1.0
```

```sh
docker compose pull taskto
docker compose up -d --no-build
```

For the other images, add their profiles to the pull: `docker compose --profile cli --profile backup pull`.

The images are public, so pulling needs no login. If you publish them to a private
registry of your own instead (`.github/scripts/images.sh` builds and pushes them to any
registry), set `TASKTO_IMAGE_PREFIX` to it and `docker login` with a **read-only** token
before you pull.

The Compose file still needs to match the image: use the `compose.yaml` of the same
commit or tag. [deploy/INSTALL.md](../deploy/INSTALL.md) is a step-by-step install of
published images on a fresh Ubuntu VM, written for an agent to run over SSH, behind the
bundled Caddy or another machine's reverse proxy. For an existing reverse proxy on this same server,
follow [the shared-server instructions](../deploy/same-host.md).

Settings are `TASKTO_*` environment variables (every one is in the [configuration reference](configuration.md#settings)). Put
them in `compose.override.yaml`, which Compose reads next to `compose.yaml`:

```yaml
# compose.override.yaml
services:
  taskto:
    environment:
      TASKTO_AGENT_PROVIDERS: /config/providers.json
```

## 2. Set up the owner

A fresh server has no accounts. The first account is the owner, admin of the first
workspace. So that nobody else who reaches a fresh server can claim it, setup needs a
**setup token**: a random token the server prints to its log at startup while no account
exists, and only someone who can read the log has it.

```sh
docker compose logs taskto | grep setup_token
```

The line ends with the token, as in `INFO first-run setup: ... setup_token=Zm9vYmFy...`.

Then open the web app (`http://localhost:8080` on the machine itself, or your HTTPS
address once [step 3](#3-https) is done): a fresh server shows its setup screen, which asks
for the token, your name, email and password, and the first workspace's name. Or create
the owner with the API:

```sh
curl -sS http://127.0.0.1:8080/api/setup \
  -H 'Content-Type: application/json' \
  -d '{"email": "you@example.com", "name": "Your Name", "password": "at least 12 characters",
       "workspace_name": "Home", "setup_token": "<the token from the log>"}'
```

- A missing or wrong token gets `403`; once setup is done, every setup gets `409`.
- The token works once. It changes every time the server restarts, and a server that has
  accounts prints none.
- The log keeps the line, but the token is useless once setup is done.

The owner then invites everyone else ([API](api.md#invites)). With
[single sign-on](#single-sign-on), an invited person can sign in with Google or Authentik
instead of choosing a password.

Everyone changes their own password in **Settings → Security**, with their current one;
that signs them out everywhere else. Someone who lost theirs asks an admin for a reset link
(**Workspace admin → Members**, then **Create password reset link**), which works once, for 24 hours; the admin sends the
link. An admin can make one only for a member whose every workspace they administer
([API](api.md#passwords)). Once [email](#email) is set up, the login page also offers
**Forgot your password?**, which emails the person the same kind of link.

## 3. HTTPS

Browsers only send the session cookie over HTTPS: it is `Secure` and named
`__Host-taskto_session`. So serve taskto.ai over HTTPS, through a reverse proxy. (On the
machine itself, `http://localhost:8080` works in browsers that treat localhost as secure,
such as Chrome and Firefox.)

The `insecure_cookies` setting turns this off for plain-http development on localhost. It
is for development only: never set it on a server others use, since the session cookie
would then travel in clear text.

### With the bundled Caddy

`compose.yaml` has Caddy in the `https` profile. It gets and renews a certificate for your
domain by itself (`deploy/Caddyfile`):

```ini
# .env
TASKTO_DOMAIN=tasks.example.com
```

```sh
docker compose --profile https up -d
```

Open `https://tasks.example.com`. Caddy passes the `Host` header through, sets
`X-Forwarded-For` to the client's address, and doesn't buffer the agent's streamed replies.

### The client's address behind a proxy

Failed logins are limited per client address ([API](api.md#post-apilogin)). Behind a proxy,
every request comes from the proxy, so the server must be told which proxies it may believe
about the real address: `TASKTO_TRUSTED_PROXIES`, a comma-separated list of IP addresses or
CIDR prefixes (`trusted_proxies` in a config file, `-trusted-proxies` as a flag).

- Only when the direct peer is a trusted proxy does the server read `X-Forwarded-For`. It
  takes the right-most address that isn't a trusted proxy: each proxy appends the address it
  received the request from, so everything left of that can be made up by the client.
- From any other peer, `X-Forwarded-For` is ignored.
- Without trusted proxies (the default), the client is whoever connects.

`compose.yaml` gives Caddy a fixed address, `172.29.80.10`, on the project's network, and
sets `TASKTO_TRUSTED_PROXIES` to it; no other container can get that address. If the
`172.29.80.0/24` subnet collides with one of your networks, change the subnet, Caddy's
address and `TASKTO_TRUSTED_PROXIES` together.

### Another reverse proxy

nginx, Traefik, HAProxy or a load balancer work the same way. The proxy must:

- terminate HTTPS and forward to the server's port;
- pass the original `Host` header (the server compares it with the browser's `Origin` to
  refuse cross-site requests, and with [its own names](#the-addresses-people-sign-in-at) before it
  accepts a sign-in);
- append the client's address to `X-Forwarded-For`;
- not buffer responses, since agent replies stream;
- pass WebSocket upgrades (`Connection: Upgrade`, `Upgrade: websocket`) on `GET /node/tunnel`, over
  HTTP/1.1, for paired computers ([paired-computers.md](paired-computers.md#the-tunnel)), and keep
  the connection open as long as the computer stays paired (no short idle timeout: the server pings
  the connection every 30 seconds).

Then set `TASKTO_TRUSTED_PROXIES` to the proxy's address as the server sees it, and nothing
broader. For nginx:

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_buffering off;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection $connection_upgrade;
    proxy_read_timeout 1h;
}
```

with `map $http_upgrade $connection_upgrade { default upgrade; "" close; }` in the `http` block.

A proxy on the host reaching a published port shows up with the address of Docker's bridge
gateway, which can be shared with other local traffic; prefer running the proxy in the
Compose project, as the bundled Caddy does.

### The addresses people sign in at

With a public URL set, a server can refuse to sign anyone in under any other host name. Another DNS
name that happens to point at the same machine then opens the sign-in page and nothing more. This
also keeps the [agent's browser](agent-browser.md#the-server-itself-is-out-of-reach) from signing in
to the server it works for under a name the server didn't know about.

**The server's own names** are:

- the host name and port of the public URL (`public_url`);
- the names in `sign_in_hosts` (`-sign-in-hosts`, `TASKTO_SIGN_IN_HOSTS`): exact host names or
  addresses, comma-separated, at most 20, no wildcards, such as `tasks.example.net,tasks.lan:8443`;
- `localhost` and the loopback addresses, on any port, always. So a tunnel is a way in whatever is
  configured, for signing in with a password: `ssh -L 8080:127.0.0.1:8080 server`, then `http://localhost:8080`.

Names are compared without regard to case, a trailing dot or the way an international name or an
IPv6 address is written. No port, 80 and 443 count as the same; any other port has to match. The address
the server listens on isn't one of its names: browsers don't keep the `Secure` session cookie over plain
http there. List it if you do serve HTTPS on it.

**What happens under another name** is `sign_in_host_check` (`-sign-in-host-check`,
`TASKTO_SIGN_IN_HOST_CHECK`):

- `warn`, the default: signing in works. Each such name is logged once per start and listed under the
  setting in *Server admin → Accounts and sign-in*: at most 20 names, only those a real sign-in used, kept
  in memory, with nothing about who used them.
- `refuse`: no login is made, and the cookie of an existing one isn't accepted. The page says which address
  to open, with a link that keeps the page asked for (an invitation, a password reset). A refused sign-in
  uses nothing up: the invitation, reset link or code still works at the right address. Live pages open
  under another name end within a minute of the change. Signing out always works.

**A new server refuses from the start** when it has a public URL the first time it starts: before
anyone has set it up, it saves `refuse` for itself. **An upgraded server keeps signing people in** at
every name it did before, and only warns. To turn the refusal on:

1. Look at the names listed under **Sign-ins at any other address**, after a few days of normal use.
2. Add those you want to keep to **Other addresses people may sign in at**, and restart. That list, like
   the public URL, is read at start, so that the sign-in check and the agent's browsers always agree.
3. Set **Sign-ins at any other address** to refuse. It applies at once.

A server set up without a public URL also stays at `warn` when it is given one later. Without a public
URL there is no check at all.

Each change asks for the operator's password. One that would refuse the very address it is made from is
not saved. If you are shut out anyway (the domain is gone, say), use the tunnel above, or set
`TASKTO_SIGN_IN_HOST_CHECK=warn` on the host and start the server again: the host's value wins over the
saved one. Neither helps someone who signs in only through a provider while the public URL is down, since the
provider sends the browser back there: turn passwords on at the host if they are off
([sso.md](sso.md#turning-passwords-off)) and make a reset link for the tunnel's address, with
`-url http://localhost:8080` ([locked out](#locked-out)).

**Behind a reverse proxy** the name is the one in the `Host` header the server receives, so the proxy
has to pass the browser's on. `X-Forwarded-Host` and `Forwarded` are never read, not even from a
trusted proxy: a proxy that sends its own upstream name as `Host` has to be changed, as the check of the
`Origin` header already requires. When the public URL has a port other than 443, the `Host` header must
carry it: in nginx that is `proxy_set_header Host $http_host`, since `$host` drops the port.

**What it covers.** The check is in two places every sign-in passes: where a login is made and where
its cookie is read. For everything the server answers:

| | Under another name, with `refuse` |
|---|---|
| Password, two-factor code, first setup, invitation, reset link | refused, at the server's own names only |
| [Single sign-on](sso.md) | finishes at the public URL only, as before: that is where the provider sends the browser back. Another name in `sign_in_hosts` is for passwords; a provider sign-in started there ends with "expired" and starts over at the public URL |
| [The desktop app](desktop-app.md#signing-in) | the browser approves with its login, so at an own name. The app's window signs in at the address set in the app, which has to be an own name too; refused, the code isn't used up |
| [An assistant's](mcp.md) consent page | needs a login, so at an own name. The addresses assistants are told are the public URL's |
| Access tokens, `/mcp`, `/oauth/register` and `/oauth/token` | not checked: they carry a token or a code, never the cookie |
| [Paired computers](paired-computers.md) and `/node/tunnel` | not checked: a computer proves itself with its own key |
| [SCIM](scim.md), and webhooks under `/hooks` | not checked: a token or the provider's signature |
| [Published links](publishing.md) under `/p`, and custom domains | public ones and those with a password open under any name. A link for workspace members only, or skipping the password as a member, needs a login, so an own name |
| Health checks (`/healthz…`) and the app's files | not checked: no login is read |
| The coding CLIs' proxy and the agent runtime's socket | not checked: internal listeners with a token per turn |
| `local` mode, and the development server | open on loopback, so always accepted; with no public URL there is nothing to check |

### Restricting access by client address

The server has no allowlist of client addresses of its own: a reverse proxy in front of it
refuses every other address before a request reaches the server. This limits who can reach the
whole app, including its login page and admin screens, or the `/mcp` endpoint alone; it comes on
top of sign-in and the audit log and replaces neither. The proxy must decide on the address of
the connection it accepted, or one that a proxy you trust forwarded, never on one a client can
write (an `X-Forwarded-For` that arrives from outside your proxy is not one).

The examples allow `203.0.113.0/24` and `198.51.100.7`; write your own.

**The whole site.** Everything is refused except the callers that cannot be on your network: a
payment provider's webhooks (`/hooks/*`) and a directory's SCIM client (`/scim/v2/*`). Leave out
the paths of a feature you don't use. Public links (`/p/*`) are read by people outside, and so
are the web app's files they load, so with public links on this form doesn't fit; restrict
`/mcp` (next) instead.

Caddy (`deploy/Caddyfile`, inside the site block, before `reverse_proxy`):

```caddyfile
@outside {
	not client_ip 203.0.113.0/24 198.51.100.7
	not path /hooks/* /scim/v2/*
}
respond @outside "Forbidden" 403
```

nginx (inside `server`, replacing the `location /` of [Another reverse
proxy](#another-reverse-proxy)):

```nginx
location ~ ^/(hooks|scim/v2)/ {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
}
location / {
    allow 203.0.113.0/24;
    allow 198.51.100.7;
    deny all;
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_buffering off;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection $connection_upgrade;
    proxy_read_timeout 1h;
}
```

**Only the admin routes** is not offered as a recipe. The server decides who is an admin, and
the admin routes are many, spread over families of their own that change from version to
version; a list of them in a proxy's configuration would fail open, silently, for every route a
later version adds. Restrict the whole site, and the `/mcp` endpoint where tokens are used, as
below.

**`/mcp` and access tokens.** A token works from wherever its holder is, so restrict where
agents may connect from. For the `/mcp` endpoint alone (the CLI turns' `/cli-mcp` is on a
listener of its own, never behind this proxy):

```caddyfile
@mcp {
	path /mcp
	not client_ip 198.51.100.7
}
respond @mcp "Forbidden" 403
```

```nginx
location = /mcp {
    allow 198.51.100.7;
    deny all;
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_buffering off;
    proxy_http_version 1.1;
    proxy_read_timeout 1h;
}
```

The same tokens also open other routes (the REST API, the audit export's `audit:read` token), so
to bind tokens to an address everywhere, use the whole-site form.

**Which address the proxy sees.**

- Caddy's `client_ip` is the address of the connection, or, when it comes from a proxy listed in
  the `trusted_proxies` option, the client address that proxy forwarded; Caddy's `remote_ip` never
  honours that option, so don't use it behind another proxy or a CDN. nginx's `allow` reads the
  address of the connection. If another proxy or a CDN is in front of yours, tell yours to believe
  it, for that proxy's own addresses only (Caddy's `trusted_proxies` global option; nginx's
  `set_real_ip_from` and `real_ip_header X-Forwarded-For`).
- A container reached through a published port can show the client as Docker's gateway address
  (see above). Test a rule from an address it should refuse, and read the proxy's access log,
  before relying on it.
- The server's own `TASKTO_TRUSTED_PROXIES` (above) is a separate setting: it makes the client
  address in the login limits and the audit log right, and does not make this restriction work.
  Set both.
- IPv6 clients have addresses of their own: list them, or the proxy refuses them.

**If you lock yourself out.** The restriction is only in the proxy's configuration; nothing is
locked in the data.

1. Reach the host (SSH or its console) from an address it allows.
2. Correct or remove the rule in the proxy's configuration (for the bundled Caddy,
   `deploy/Caddyfile`) and reload it: `docker compose exec caddy caddy reload --config
   /etc/caddy/Caddyfile`, or `nginx -t && nginx -s reload`.
3. To work meanwhile, skip the proxy: `compose.yaml` publishes the server on `127.0.0.1:8080` of
   the host only, so `ssh -L 8080:127.0.0.1:8080 <host>` and `http://localhost:8080` on your own
   computer reach it directly. Browsers treat `localhost` as secure, so the sign-in cookie works.

Keep a second allowed address (a VPN or a fixed office address), so one change of address is not
a lock-out, and test a change from an allowed and from a refused address before you close your
session on the host.

### Webhooks from payment providers

A payment provider (Stripe) tells the server about a payment by calling an address of the
integration's own, `https://<your domain>/hooks/<id>`, which Workspace admin → Integrations shows
(see [integrations.md](integrations.md#webhooks-and-the-public-url)). Two things make it work:

- **`-public-url`** (`TASKTO_PUBLIC_URL`, the server's external https origin) is set. Without it
  the settings page says webhooks are unavailable, and no address is shown.
- **The reverse proxy forwards `POST /hooks/*`** to the server. The bundled Caddy and the nginx
  block above forward every path, so nothing more is needed. A proxy that exposes only some
  paths needs this one, and nothing else of the server has to be reachable for payments:

  ```nginx
  location /hooks/ {
      limit_except POST { deny all; }
      proxy_pass http://127.0.0.1:8080;
      proxy_set_header Host $host;
      proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
  }
  ```

  Don't put a login, a client certificate or an IP allowlist other than the provider's own in
  front of it: the provider can't answer one. The provider's **signature** is what
  authenticates a delivery, and it is checked by the server.

The provider calls the address from the internet, so it must be able to reach it over HTTPS:
a server on a private network, behind a VPN or with a firewall that admits only some
addresses can't receive payment updates. For Stripe, create the endpoint with the **Snapshot**
payload style; the **Thin** style carries no event data, so taskto can't use it.

For [WhatsApp](integrations.md#whatsapp-meta-cloud-api), allow `GET` as well as `POST` on
`/hooks/` so Meta can verify its subscription. Those requests have their own rate limits.

The route reads at most 256 KiB for payment deliveries and 3 MiB for Meta deliveries, answers `404` for everything that isn't an authentic delivery
(a wrong id and a wrong signature look the same), and limits requests per client address and
per id. The limit by address uses the address the server finds for the client, so set
`TASKTO_TRUSTED_PROXIES` as [above](#the-clients-address-behind-a-proxy): behind a proxy that
isn't trusted every request, the provider's and anyone's, counts against the proxy's address,
and a flood of bad requests can hold back real deliveries.

A server without a public address (a laptop, a home server) works without webhooks: the
provider's events don't reach it and payments are reconciled by polling the provider, which the
server always does for open payments ([integrations](integrations.md#reconciliation-polling)). A tunnel (Cloudflare Tunnel, Tailscale Funnel, ngrok) that forwards
`POST /hooks/*` to the server gives the same instant updates without opening the server; give
`-public-url` the tunnel's address.

### The app on phones and computers

taskto.ai is an installable web app (a PWA): from the browser, a person can add it to a phone's
Home Screen or a computer's apps, where it opens in a window of its own
([docs/pwa.md](pwa.md) has the design). It works in a plain browser tab too; nothing here is
required for that.

Installing, and the offline shell, need a **secure context**: browsers run service workers
only on pages served over HTTPS (or from `localhost`). So a server people install from needs
what step 3 already asks for:

- **A certificate the devices trust.** A public one (Caddy's, or Let's Encrypt) just works. A
  self-signed or private-CA certificate must be installed on each phone and computer first;
  when the browser shows a certificate warning, it won't register the worker or offer to
  install, and iOS won't keep the Home Screen app's login.
- **The app at the root of its host** (`https://tasks.example.com/`, not under a path): the
  manifest's start URL and scope are `/`.
- **A proxy that leaves `/sw.js` and `/manifest.webmanifest` alone.** The server sends them
  with `Cache-Control: no-cache`; a proxy or CDN must not cache them (or the app won't learn of
  a new version), nor answer for the server's routes (`/api`, `/mcp`, `/healthz`).

Each person installs from **Settings → Help → Install the app**, which says what to do on
their device:

- **iPhone and iPad (Safari):** the Share button, then **Add to Home Screen**. iOS has no
  install prompt a page can start.
- **Android (Chrome and others):** the browser's menu, then **Install app** or **Add to Home
  screen**; Chrome may also offer an **Install taskto.ai** button there.
- **Computers (Chrome, Edge):** the install icon at the end of the address bar. Safari: **File →
  Add to Dock**.

Only the app's own files (the screens, scripts and icons) are kept for offline use. Nothing
from `/api` is cached by the worker: a person's conversations, documents, boards and apps
always come from the server, so offline the app opens and says it can't reach it.

An upgrade of the server ([Upgrade and rollback](#upgrade-and-rollback)) reaches open apps
as a small prompt, **taskto.ai was updated**, with **Reload** and **×** (Update later).
The page is never reloaded for anyone: they update when they have saved their work.

### Web Push notifications

Notifications always appear in each person's **inbox** (in the sidebar, with its unread count). **Web Push**
is an optional extra on top: a person turns it on, per device, in **Settings → Notifications**,
and only then does that device get a prompt when something new arrives while taskto.ai is closed.
Nothing about it is required: with push off, unavailable or blocked, every workflow works, and a
push is never the way anything is synced. The server makes its VAPID key pair by itself the first
time it starts (the private key is sealed in the database with `server.key`, so a backup needs both,
as for the other sealed secrets); nothing needs configuring, except, if you like, who the push
services may contact:

- **Contact.** Every push carries a contact (the VAPID subject, RFC 8292) that a push service may
  use to reach whoever runs the server. It is `https://taskto.ai` unless you set `-push-contact`,
  `TASKTO_PUSH_CONTACT` or `push_contact` in the config file (in that order of precedence) to a
  `mailto:` address or an `https:` URL of your own, such as `mailto:ops@example.org`. Anything else
  is refused at start.

What the server needs to send a push:

- **Outbound HTTPS to the browsers' push services**, directly: Google's for Chrome and Android,
  Mozilla's for Firefox, Apple's for Safari and the iPhone's Home Screen app. Which one a device
  uses is its browser's choice; the address is in the subscription the browser gives. Port 443
  out, to public addresses. The server connects under the **egress policy for public addresses
  only**, and that isn't configurable: an endpoint is an address a person's browser reported, so
  loopback, private, link-local, CGNAT and metadata addresses are refused on every connection
  (checked after DNS resolution, as for [provider accounts](#where-provider-accounts-may-connect)),
  and redirects aren't followed. A subscription's address is checked against the same policy when a
  browser registers it (the person is told it isn't allowed), as well as on every push. It doesn't use the `HTTP_PROXY` and `HTTPS_PROXY` variables: a
  network that only lets servers out through a proxy needs a transparent one, or an allowance
  for the push services' addresses.
- **DNS** for those names, as for any outbound call.
- **A secure connection for the web app itself** (step 3): browsers offer push only to a page
  on HTTPS, and to a service worker.

When the server can't reach a push service, people see no difference except the missing prompt:
notifications are still made, still shown in the inbox, and the badge still counts them. A push
that fails with a busy or unreachable service is tried again up to five times over about forty
minutes, then dropped, and the log says `a push service didn't answer` with the service's host
(never the subscription's address, which is a capability). A push the service refuses (`400`,
`401`, `403`, `413`), or to an address the egress policy refuses, is dropped at once, and the log
says so. A service that answers `404` or `410` for a subscription has ended it: the server removes
it. A subscription is also removed when its person signs out of that browser, when its session
ends (expired sessions are swept every hour, and no push is sent to one in the meantime), and when
they leave their last workspace. Finished pushes and old notifications are purged on a schedule of
their own, which a long queue of pushes doesn't hold up.

On an iPhone or iPad, push works only for taskto.ai **installed on the Home Screen** (iOS 16.4 or
later), as in the install steps above: the settings page says so, and in a Safari tab the inbox
is all there is. The page tells the person when their browser has blocked notifications, and how to
allow them.

### Server monitor

An app can show the server's CPU, memory, disk and network over the last hour (the `host_metrics`
data source). There is nothing to configure: the server reads `/proc` and the data volume's
free space as its own user, with no new mount, capability or Docker access, and only the server's
operator can approve such an app or see its figures. Inside the container the CPU and memory are the
host's and the network is the server container's own; see [data-sources.md](data-sources.md#host-metrics).

### Where provider accounts may connect

Workspace admins add provider accounts for the workspace, and every member can add
personal ones ([Models](#models)), with any base URL. The server then calls that URL with
the account's key: to test the account, for the search index's embeddings, and, through
the agent runtime, for conversations. That is what lets people use an Ollama on their own
machine or a model on the LAN; but it also lets anyone who can add an account make the
server reach addresses that only the server can: a cloud's metadata service
(`169.254.169.254`), an admin interface, anything on the company network.

The **egress policy** limits that, separately for workspaces' accounts and personal
ones:

| Setting | Config file | Flag |
|---|---|---|
| `TASKTO_PROVIDER_EGRESS_WORKSPACE` | `provider_egress_workspace` | `-provider-egress-workspace` |
| `TASKTO_PROVIDER_EGRESS_PERSONAL` | `provider_egress_personal` | `-provider-egress-personal` |

Each is one of:

- `any` (the default): no limit. Right for a single-user install, or a team that trusts
  everyone who can add an account.
- `public`: public addresses only. Loopback, private (`10/8`, `172.16/12`,
  `192.168/16`), link-local (with the metadata services), unique-local (`fc00::/7`),
  CGNAT (`100.64/10`), multicast, documentation and other reserved ranges are refused,
  IPv4 and IPv6, including IPv6 addresses that carry one of those IPv4 addresses.
- a comma-separated allowlist of host names, IP addresses and CIDR prefixes, which may
  include `public`: `public, ollama.internal, 10.20.0.0/16`. A host name allows every
  address it resolves to, so list only names whose DNS you control; an address or prefix
  allows exactly that.

Tighten it when the server runs where it can reach things its users shouldn't: in a cloud
(the metadata service hands out the machine's credentials), or on a company network.
Typically: `public` for personal accounts, and `public` plus the hosts of your own model
servers for workspaces' accounts, which only admins add:

```yaml
# compose.override.yaml
services:
  taskto:
    environment:
      TASKTO_PROVIDER_EGRESS_PERSONAL: public
      TASKTO_PROVIDER_EGRESS_WORKSPACE: public, ollama
```

(`ollama` is the bundled [Ollama](#ollama-in-the-same-project), on the project's network.)

How it holds:

- Addresses are checked after DNS resolution, on every connection, by the server and the
  agent runtime alike. A name that resolves to a public address first and a private one
  later (DNS rebinding) is refused the second time, before anything is sent.
- Redirects aren't followed, and the policy's calls don't use `HTTP_PROXY`/`HTTPS_PROXY`,
  since a proxy would make the connection the server can't check.
- Saving an account, or changing its base URL, that the policy forbids is refused with a
  message that says so. After a policy is tightened, accounts saved before still exist:
  testing one says the policy refuses it, a conversation using it fails with that message,
  and so does semantic search, which falls back to full text and says why.
- The operator's own providers file (`TASKTO_AGENT_PROVIDERS`) isn't limited: the operator
  chose those endpoints. An entry may set its own `egress` list
  ([agent-providers.md](agent-providers.md#schema)).

The policy is read at startup: restart the server to change it.

### Email

The server can send email: the settings page's test message, the password reset a person asks for
on the login page, the invitations an admin chooses to email, and the notifications that later
features add. It is **off until the operator names an SMTP
server**, and works the same for one person or a company: there is one SMTP server for the whole
server, set here, never per workspace. Without it nothing changes:
reset and invite links are still passed on by hand.

**The links in a message are built on `public_url`** (`-public-url`, `TASKTO_PUBLIC_URL`: the
server's external address, `https://taskto.example.com`), never on the address a request came
to, which someone asking for a reset email could choose. Without `public_url` the server
doesn't email links: it says so in its log at startup, the login page doesn't offer **Forgot
your password?**, and the invite dialog doesn't offer to email.

**Payment links use it, and work without it.** With `public_url`, the pages a payer returns to from
Stripe's payment page, `<public_url>/payment/done` and `/payment/cancelled`, are the server's own and
are built on it. Without one a [payment link](integrations.md#payment-links) is still made, and the
payer stays on a confirmation page Stripe hosts; but Stripe can't send webhooks to such a server, so
paid status comes from polling Stripe. The two pages need no session, so a
reverse proxy that exposes only what payers must reach forwards those two paths and `/assets/*`,
where the web app's scripts, styles and fonts are (the two pages are the web app's, and without them
the payer sees a blank page), and `POST /hooks/*` once webhooks are used.

| Setting | Flag / environment | |
|---|---|---|
| `smtp_host` | `-smtp-host`, `TASKTO_SMTP_HOST` | The SMTP server, a name or address without a port (an IPv6 address is written `2001:db8::25` or `[2001:db8::25]`). Empty means no email. |
| `smtp_port` | `-smtp-port`, `TASKTO_SMTP_PORT` | `587` with `starttls`, `465` with `tls`, `25` with `none`, unless set. |
| `smtp_security` | `-smtp-security`, `TASKTO_SMTP_SECURITY` | `starttls` (the default: the connection is upgraded to TLS before anything is sent, and a server that doesn't offer it is refused), `tls` (implicit TLS) or `none` (a relay on the same host or network you trust, **with no sign-in**: a user name and password are never sent without TLS, to any host, `localhost` too, so `none` with `smtp_username` stops the server at startup). The server's certificate is always checked. |
| `smtp_from` | `-smtp-from`, `TASKTO_SMTP_FROM` | The sender of every message: `taskto@example.com` or `taskto <taskto@example.com>`. Required with `smtp_host`; use an address your SMTP server may send as. |
| `smtp_username` | `-smtp-username`, `TASKTO_SMTP_USERNAME` | The account to sign in as (`PLAIN` or `LOGIN`). Leave out for a relay that lets the server send without signing in. |
| `smtp_password_file` | `-smtp-password-file`, `TASKTO_SMTP_PASSWORD_FILE` | The absolute path of a file holding the password, which goes with `smtp_username`. |
| `smtp_egress` | `-smtp-egress`, `TASKTO_SMTP_EGRESS` | Where the connection may go: `any` (the default), `public`, or a comma-separated list of `public`, hosts, addresses and CIDR prefixes, as for [provider accounts](#where-provider-accounts-may-connect). Every connection is checked after name resolution. An internal relay on a private address needs it listed here, or `any`. |
| `integration_egress` | `-integration-egress`, `TASKTO_INTEGRATION_EGRESS` | Where calls to [integrations](integrations.md)' providers may go: `public` (the default, and what an empty value means: every connection's address is checked after name resolution, so loopback, private, link-local and metadata addresses are refused), `any`, or a list as for [provider accounts](#where-provider-accounts-may-connect). Don't list a provider's name: a listed name is trusted wherever it resolves, which switches the address check off, and each adapter already pins its own hosts. A restricted policy ignores the environment's proxy, so a server that reaches the internet only through a mandatory proxy needs `any`. |
| `managed_oauth_url` | `-managed-oauth-url`, `TASKTO_MANAGED_OAUTH_URL` | The `https` origin of a TaskTo managed Google sign-in broker, with no credentials, path, query or fragment, and a TCP port from 1 to 65535 if it names one. Empty, the default, means off: members connect Google Drive only through the workspace's own OAuth client, and no managed route exists. When set, members can connect through the broker ([integrations](integrations.md#managed-google-sign-in)), and the broker is called through the integration egress policy, with the credential the operator sets for it ([managed sign-in credential](api.md#managed-sign-in-credential)). A value that is not an `https` origin, or whose port is out of range, stops the server at startup. |
| `app_gallery_url` | `-app-gallery-url`, `TASKTO_APP_GALLERY_URL` | The `https` address of a signed [app gallery](gallery.md)'s catalog (the directory that holds `catalog.json`), with no credentials, query or fragment, at most 2048 characters. Empty, the default, means no gallery. There is no built-in gallery: the operator opts in. Needs `app_gallery_key`, or the server stops at startup. |
| `app_gallery_key` | `-app-gallery-key`, `TASKTO_APP_GALLERY_KEY` | The base64 Ed25519 public key (32 bytes) the catalog is signed with; two, comma-separated, while the gallery changes its key. A catalog signed by no listed key is refused and the one already stored stays. Needs `app_gallery_url`. |
| `app_gallery_egress` | `-app-gallery-egress`, `TASKTO_APP_GALLERY_EGRESS` | Where the gallery's fetches may go: `public` (the default, and what an empty value means), `any`, or a list as for [provider accounts](#where-provider-accounts-may-connect). Redirects are never followed. Needs `app_gallery_url`. |
| `update_status_dir` | `-update-status-dir`, `TASKTO_UPDATE_STATUS_DIR` | The directory where the host's updater writes the status admins see in Server admin → Server health → Updates and backups, an absolute path. The server only reads it. The Compose install sets it to the read-only mount of the updater's `public` directory ([automatic updates](#automatic-updates)); empty, the page says no updater is shown. |
| `update_request_dir` | `-update-request-dir`, `TASKTO_UPDATE_REQUEST_DIR` | The directory where Update now (Server admin → Server health → Updates and backups) puts its request for the host's updater to take, an absolute path. The one place of the updater's that the server writes: the Compose install mounts the updater's `request` directory there, read-write ([Update now](#update-now)); empty, the button says it is unavailable. |
| `restore_drill_dir` | `-restore-drill-dir`, `TASKTO_RESTORE_DRILL_DIR` | The directory where the host's restore drill writes `drill.json`, whose last result Server admin → Capacity shows in the Recovery panel, an absolute path. The server only reads it, and only a regular file owned by root, at most 4096 bytes, never through a link ([restore drill report](#restore-drill-report)). The Compose install sets it to the read-only `/restore-drill` mount; empty, the panel says no drill was recorded. |
| `removals_log_dir` | `-removals-log-dir`, `TASKTO_REMOVALS_LOG_DIR` | The directory of the [removals log](#the-removals-log), an absolute path outside the data directory: the members removed, accounts disabled and deletions asked for, written before the change counts, which `taskto restore` makes again in an older backup. The Compose install sets it to `/removals-log`, the server's own volume `taskto_removals-log`; empty, there is no log and a restore needs `-without-removals-log`. |
| `capacity_report_dir` | `-capacity-report-dir`, `TASKTO_CAPACITY_REPORT_DIR` | The directory where the host's collector writes `report.json`, which Server admin → Capacity reads for the update archives, their filesystem and Docker's images, an absolute path. The server only reads it, and only a regular file owned by root, at most 4096 bytes, never through a link ([capacity report](#capacity-report)). The Compose install sets it to the read-only `/capacity-report` mount; empty, those figures say they are not measured. |
| `audit_log_stdout` | `-audit-log-stdout`, `TASKTO_AUDIT_LOG_STDOUT` | Also writes every audit event to the server's standard output as one JSON line, with the fields of the [audit export](audit.md#exporting-the-log) and nothing more, for a log shipper ([audit.md](audit.md#forwarding-to-a-siem)). Off by default; read at start, never changed from the settings screen. |

**The password comes from a file, or is saved on the server.** A password file is read when the
server starts, kept only in memory, and is never logged, never returned by the API (the settings
page says only whether the server signs in) and never in an error. A file that is missing,
unreadable or empty stops the server at startup, naming the file. The two variables that name the
account (`TASKTO_SMTP_USERNAME`, `TASKTO_SMTP_PASSWORD_FILE`) are removed from the server's
environment once read, so the agent runtime and the CLI workers never inherit them.

**Or save it on the server**, with no access to the host, on Server admin (each email setting the host leaves open has its **Edit** button there, and one the host sets says **Set on the host** instead; the password is never shown, saving a new one replaces it and **Remove it** clears it; **Send a test email** sits under them) or through the route below: the operator saves
`smtp_host`, `smtp_from`, `smtp_port`, `smtp_security`, `smtp_username`, `smtp_egress` and the
password ([`PATCH /api/workspaces/{workspace}/server-settings`](api.md#patch-apiworkspacesworkspaceserver-settings)),
and the server **rebuilds its mailer at once, with no restart**. A message that is being sent when
the change lands finishes on the server it started with; the next one uses the new settings. What
the email ledger promises doesn't change: a notification mail that was submitted, or whose answer
was lost, is never submitted again, whichever server is current, and clearing the SMTP host pauses
mail that no worker has picked up yet (it goes out when email is on again, if it hasn't expired), cancels
a mail that was being made when the host was cleared, and leaves a summary for its next run. A summary whose outcome the server could not record (a crash or a failed database write after the relay
answered, or after a clear) is taken as possibly submitted and is not sent again, even if that means one summary is
skipped: the ledger prefers a missing summary to a repeated one. The same checks as at
startup run when a value is saved, together: `smtp_host` needs `smtp_from`, a user name and a
password go together, `none` security with a user name is refused, and nothing is written when one
fails. A saved value never stops the server from starting: if the saved values stop passing the
checks after a host change, they are all ignored, with a line in the log that names the problem and
never a value. **A file the host names always wins:** with `smtp_password_file` set, the password is
pinned to it and can't be saved, and any host-set `smtp_*` value is shown as set on
the host and can't be changed there. A saved value only completes what the host leaves open: a
host `smtp_username` still needs the host's `smtp_password_file`.

**The saved password** is sealed with `server.key` in the database (as the push keys and the API
keys are), is write-only (the API says `set` or `not set`), and appears in no reply, log line,
error or audit event (an event says only that the password changed). The server doesn't put it in
the environment, the arguments or the files of the agent runtime or of any CLI turn, and a test
runs a real CLI turn that dumps its own environment, arguments and directory and finds nothing of
it. What that does **not** say: the database and `server.key` sit in the data directory, so a
process running as the server's own Unix user can read both, as it can read every other secret
sealed there. That is true of the agent runtime in every mode and of CLI workers in `local` mode,
which is only for one trusted person; in `container` mode (the Compose install) the CLI workers
can't see the data directory at all ([agent-safety.md](agent-safety.md)).

**`public_url`** can be saved through the same route, and applies **after a restart**: the links in
email, the single sign-on redirect addresses, publishing and payment pages are built on it when the
server starts. It must be an `https` origin with a host name (`http` only for `localhost` or a loopback address with
`insecure_cookies`). While it is waiting for a restart the settings list marks it (`pending_restart`), and the server keeps
using the old one for everything, including the name it says hello with to the SMTP server. On a
server with single sign-on the host has to set `public_url` itself, so it is pinned and a save is
refused.

This used to read "the password is never a setting", and the email settings "nothing in the
database". Both were true while every setting of the server came from the host, which had no place
to keep a secret: a password in a flag or an environment variable shows in process listings and
shell history. The [server settings screen](#server-settings-screen) changes the premise: it has a
table in the database, where a secret is sealed, and is never read back out.

With Compose, put the password in a file next to the project, mount it read-only, and set the
variables in `.env`. The container runs as `65532`, so the file must be readable by that user:

```sh
mkdir -p smtp && printf '%s' 'the-smtp-password' > smtp/password
sudo chown -R 65532:65532 smtp && sudo chmod 700 smtp && sudo chmod 600 smtp/password
```

```yaml
# compose.override.yaml
services:
  taskto:
    volumes:
      - ./smtp:/etc/taskto/smtp:ro
```

```ini
# .env
TASKTO_SMTP_HOST=smtp.example.com
TASKTO_SMTP_FROM=taskto <taskto@example.com>
TASKTO_SMTP_USERNAME=mailer-account
TASKTO_SMTP_PASSWORD_FILE=/etc/taskto/smtp/password
```

The password file's path is the one the container sees.

Then `docker compose up -d taskto` (a change to `.env` needs the container recreated). The server's
log says `outgoing email is on`, with the host, port and security, never the account.

**Check it:** an admin opens Server admin → Address and email, which shows the server, the port, how it
is secured and the sender (the sender is shown to the operators, the admins of the first workspace; the user name and the
password never are, so give the account a name that isn't also the sender's address if you
would rather not show it), and presses **Send a test email**. The message goes to the admin's own
address, in their language, and nowhere else. If it fails, the page says at which step (the
connection, the TLS upgrade, the sign-in, or the server refusing the message); the server's own
reply is not shown, since it can name internal hosts or repeat what was sent: the log
(`mail: the test email failed`) has the step and the reply's number only, and never the server's
words. The test is limited to one a person every 30 seconds, and three at once on the server.

**Notification email.** With an SMTP server **and** `public_url` (the server's external origin, as
for [single sign-on](sso.md); the links in a mail go there), people can choose in Settings →
Notifications to be emailed about a kind of notification as it happens, or in one summary a day. It
is off for everyone until they choose, and a mail says only what happened and links back, never what
a card or an app holds ([pwa.md](pwa.md#email)). Before the first notification mail to an address,
its owner opens a confirmation link sent to it. Without the SMTP server or the public URL the
choices say so and nothing is sent.

Messages are plain text with a simple HTML alternative, translated into the recipient's language
(the one they picked, else their workspace's default, else English), with their texts in the
binary (`internal/mail/locales`, one file per language). A language without a message uses
English for it.

### Single sign-on

People can sign in with Google, Authentik or any other OpenID Connect provider, once the
operator lists it in a providers file. Only people with an account or a pending invite get in;
nobody signs up by signing in. [sso.md](sso.md) has the provider-by-provider setup, how to
restrict who may sign in, and the security notes.

With Compose, put the providers file and the secrets it names in a directory next to the
project, mount it read-only, and set the three variables in `.env`. The container runs as
`65532`, so the files must be readable by that user: owned by
it with mode `600`, in a directory it can traverse:

```sh
sudo chmod 600 sso/* && sudo chown -R 65532:65532 sso && sudo chmod 700 sso
```

The files' modes are set first: once `sso` is `65532`'s alone with mode `700`, your own shell
can no longer expand `sso/*`.

The host directory above it (the project directory) must let `65532` reach `sso`: at least
execute permission for others. Keep the mount `:ro`. The public address must be
the `https` one people use, since it makes the redirect URIs you register at the provider:

```yaml
# compose.override.yaml
services:
  taskto:
    volumes:
      - ./sso:/etc/taskto/sso:ro
```

```ini
# .env
TASKTO_SSO_PROVIDERS=/etc/taskto/sso/providers.json   # as the container sees it
TASKTO_PUBLIC_URL=https://tasks.example.com
# TASKTO_DISABLE_PASSWORD_LOGIN=true                  # once a provider works: no passwords
```

The redirect URI for a provider with the id `google` is
`https://tasks.example.com/api/sso/google/callback`. A client secret named by
`{"env": "VAR"}` has to be set in the server's environment too (`environment:` in the
override), which is why `{"file": …}`, read from the mounted directory, is preferred. Restart the server
after changing the file (`docker compose up -d taskto` after a change to `.env` or the override, which recreates the container; `restart` keeps the old environment). Turning passwords off leaves the owner signing in through the provider
with the email they set up with ([sso.md](sso.md#turning-passwords-off)).

### Who may create a workspace

Setup makes the first workspace. People make more with "New workspace" in the workspace
switcher, as far as the operator lets them (`-workspace-creation`, `TASKTO_WORKSPACE_CREATION`,
`workspace_creation` in the config file):

| Value | Who may |
|---|---|
| `admins` (the default) | anyone who is an admin of at least one workspace, so the owner, and whoever they make an admin |
| `anyone` | every signed-in person, members of other workspaces included |
| `off` | nobody: the server keeps the workspace setup made |

Whoever creates a workspace is its first admin and the only person in it; they invite the
others. A workspace shares nothing with the others: its members, spaces, boards, apps,
documents and tokens belong to it, and the person who made it is no admin of any other
because of it. `anyone` suits a server that is a small community of people each with
workspaces of their own; on a company's server, leave `admins` or turn it `off`, so no
one outside the admins adds workspaces to your storage. A person who is a member of
workspaces only, or of none (they were removed from theirs), can't create one under `admins`.
If the server has an [organization](api.md#organization), its default creation mode is also applied to the
members of its workspaces, and the stricter of the two modes wins: a default of `off` or `admins` narrows `anyone`
for them, and never widens the server's setting. Changing the setting needs a restart (`docker compose up -d taskto` after editing `.env`),
and workspaces already made stay as they are. Each creation is in the audit log
(`workspace_created`), on the new workspace's own log, not the first's. Whatever the setting, one
account can create at most 10 workspaces and 5 an hour, so a single session can't fill the server.

**Operators.** The people who run the server are the admins of the workspace setup made (the
first one; a stored marker, not an id). Only they see what belongs to the whole server in
Settings: the backups' status (which can name the backup host) and the outgoing email. The admins
of a workspace someone else created, with `anyone`, don't, and their requests for those get `403`
(`operator_only`). Everything else an admin does is inside their own workspace.

```ini
# .env
TASKTO_WORKSPACE_CREATION=anyone   # admins (default), anyone or off
```

### Two-factor login

Anyone can turn on a second step for their password login in **Settings → Security**, under
**Password and two-factor**: a six-digit code from an authenticator app (any TOTP app: Aegis, 1Password, Google
Authenticator, Authy, a hardware key's OATH), and ten single-use recovery codes to print or keep
in a password manager. There is nothing to configure: it needs `server.key`, which the server
makes on first run. What to know as the operator:

- **Back up `server.key` with the database.** The secrets are sealed with it. A restore with
  a different key leaves every user's secret unreadable, so their logins fail at the code until
  an admin clears it (Workspace admin → Members → **Clear two-factor**) and they turn it on again.
  Restore the `server.key` that goes with the database. If it is lost and no admin who may clear
  the member can sign in (an owner who is the only admin, say), use the stopped-server recovery
  below.
- **A lost phone and lost recovery codes** is an admin's job: Workspace admin → Members → *Clear
  two-factor* for that member. It works under the rule for a password reset link: only
  an admin of every workspace the member belongs to may do it, and the member's sessions end.
  The member then signs in with their password and turns it on again. An owner who is the
  only admin and lost both has to restore from a backup, or edit the database: delete their
  rows in `user_totp`, `user_recovery_codes` and `login_challenges`, with the server stopped.
- **Signing in with a provider has no second step**: the provider's own sign-in is trusted
  as it is. Ask the provider for two-factor login if you want it there
  ([sso.md](sso.md#two-factor-login)). Access tokens and the CLI turns have none either.
- The authenticator's clock must agree with the server's: codes are accepted for the current
  30-second step and the one either side, so a difference of up to 30 seconds always works, and
  a larger one only depending on where in a step the two clocks are. Keep the server's clock
  right (NTP).

### Paired computers

A member can pair their own computer with their account, so the agent can work there
([paired-computers.md](paired-computers.md)). The server does not offer it unless you turn it on, in
**Server admin → AI and voice → Agents and tools** ([restart](#restarting-the-server) when it asks) or on the host, which then
decides for the screen:

```ini
# .env
TASKTO_PAIRED_COMPUTERS=true   # off by default; -paired-computers, or paired_computers in the config file
```

With it on the server serves `POST /node/pair`, `POST /node/connect`, `GET /node/tunnel` and the
signed-in person's own `/api/me/nodes` routes, and Settings shows a **Computers** tab to every member.
What to know as the operator:

- **Who may pair.** Any signed-in member, for their own computer only, with their current password
  and, when they use it, their second-step code, each time they make a code and each time they confirm
  a computer. An account that signs in only through a provider has no password and cannot pair.
  **Pairing a computer means trusting this server, and so you, with the person's computer**, as the
  consent text in Settings says. There is no per-workspace switch yet (it is an open question in
  [paired-computers.md](paired-computers.md#open-questions-for-the-owner)): turning this on is for the
  whole server.
- **The reverse proxy must pass WebSocket upgrades on `GET /node/tunnel`** and keep the connection
  open ([above](#another-reverse-proxy)). The bundled Caddy does.
- **Macs.** A member's Mac can be paired too: macOS 14 or later on Apple silicon only, installed from
  the node's release assets ([paired-computers-macos.md](paired-computers-macos.md)). The release's
  program is signed ad hoc with the hardened runtime, not notarized, so macOS may ask the person to
  allow it once; the protected install (`sudo taskto node install`) needs System Integrity Protection
  on and says so when it is off.
- Turning it off again stops serving the routes; the paired computers stay in the database, and
  turning it on again picks them up.
- **Terminals on computers** are a switch of their own beside it, off by default and used from the next
  start:

  ```ini
  # .env
  TASKTO_COMPUTER_TERMINALS=true   # needs TASKTO_PAIRED_COMPUTERS=true; -computer-terminals
  ```

  It lets a member open a shell on their own computer from the desk, once they turned that on at the
  computer (`taskto node terminal on`) and, with their password, in Settings. You can't open one on
  someone else's computer, but what they type and see passes through this server's memory. It is
  never logged, stored or audited ([paired-computers.md](paired-computers.md#a-terminal-on-the-computer)).
- Stopping the server ends every computer's tunnel; a stop that cannot end them within the
  shutdown wait is reported as the other background work is, and keeps the data directory locked.

### Server settings screen

**New to this?** [Changing the server's settings](server-settings.md) is the short guide, in plain words.
This section is the reference: exactly what the screen does and refuses.

Every setting in the [configuration reference](configuration.md#settings)'s table is a flag, an environment variable or a config-file
line. The server settings screen is where an operator sees them and, setting by setting
as releases switch them on, changes them. **The screen, Server admin, lists
every setting; the settings the [configuration reference](configuration.md#settings) marks `yes`, and the SMTP password, have an Edit button**
(a text box, a number, a size, a choice or a switch, by the kind of setting), and the rest answer
`server_setting_not_editable`.
The route that saves a value is
[`PATCH /api/workspaces/{workspace}/server-settings`](api.md#patch-apiworkspacesworkspaceserver-settings).
Only the server's operator (an admin of the
workspace setup made) sees the page and its entry in the navigation, and can read the list, with a
login and never an access token, and nothing about it is per workspace:
[`GET /api/workspaces/{workspace}/server-settings`](api.md#get-apiworkspacesworkspaceserver-settings)
lists every setting with its value, where the value comes from and whether the screen could change
it, and the page shows each one so, with its default and whether a change needs a restart. The settings are in seven groups: address and email,
accounts and sign-in, storage and retention, network access, agents and tools, voice, and the read-only Installation. A setting that has no fixed value shows a word in place
of one: *Unlimited* for the two storage quotas, *Detected automatically* for what the server looks up
when it starts (the agent runtime's entry point, Chromium, the CLI proxy's address and URL),
*Off* where blank means the feature is off, *None* and *Not set* otherwise. Sizes are written in
one binary unit (*2 GiB*, *50 MiB*) and where connections may go in words (*Public internet
only*, *Anywhere, including your private network*); a row's info button gives the saved value. The configuration reference's table
says, for each setting, whether the screen can change it: `yes`, `not yet`, or `never`.

**Editing.** Edit opens the setting's own control; Save sends that one change (a batch for the pairs
that need each other: the SMTP server with its sender, the SMTP user with its password), and Use the
default clears a saved value. A refusal is shown at the field, in words, and nothing is saved. A setting
the host pins has no Edit button and says where the host sets it. A saved setting says whether it is in
use now or after the server restarts. **The limits, quotas and retentions ask first.** Saving a storage quota or a knowledge-base repository or
unversioned-files cap asks the server's [preview](api.md#post-apiworkspacesworkspaceserver-settingsimpact)
before it sends the save. When the new value is lower, a dialog says how many workspaces, private spaces or
spaces it puts over it (counts only), that nothing is removed, that a write which adds to what is over is
refused and that people can still delete, though deleting a document leaves its older versions in history; Cancel sends no save. A higher value, or the same, is saved at once. Saving any of the three retentions
(`audit_retention`, `app_deleted_retention`, `account_deletion_days`) asks the preview too: a shorter one
opens a dialog with what the next cleanup would remove, per kind and by counts only (audit events, deleted
app records, up to; accounts already waiting for their deletion keep their date, and the new number applies only
to deletions asked for after the save), and Shorten and save sends the preview's receipts with the save. If the
server counts more than was shown (it refuses with `server_setting_confirmation_required`), the screen says so,
previews again and asks again with the new numbers; nothing is saved without the confirmation of the numbers
it shows. A longer retention, or off, is saved at once. The large-file size can only be raised on the screen, and
says so; a lower value is refused in words. The search vector cache says it takes effect after a restart
before it is saved. **The local speech models** (`dictation_local`, `speech_local`) open a choice of each model
the server lists and *Off*, with each model's size for this server's platform and its state: downloaded, downloading
with a progress bar, not downloaded, failed, or unavailable on this server (an unsupported build, with the
platform; it can't be picked). Picking a model sends nothing: when it isn't downloaded the screen says that saving
starts the download of its size, and the save is what starts it, once ([dictation](dictation.md#the-local-model-from-the-screen),
[speech](speech.md#the-local-voice)); *Off* removes no file. While a model downloads, the screen
refreshes its progress every few seconds while the page is visible and stops when every download has finished.

**The SMTP password is write-only**: the screen shows *Set* or
*Not set*, never the value, never fills the box in, and forgets what was typed the moment it is sent.
A guarded setting (the egress policies, and trusted proxies once its preview is on the screen) asks for the operator's own password, and the
second-step code if the account has one, with the save; when the change widens access the server asks for
a phrase and the screen shows it to type. Saving the public address asks first, because it changes the
links in the emails the server sends and where sign-in sends people back, and it takes effect after a
restart. **Send a test email** sits under the email settings: it goes to the operator's own address
through the mailer as just saved, with the same limits as the API's (one per person every 30 seconds,
three at once on the server).

`disable_password_login` is guarded too and has a control of its own on the screen, **Sign in with a password**, which is on unless passwords are disabled. Turning the switch off, which disables password sign-in, first reads how many members have a password and no provider linked, shows that number in a confirmation, reads the number again once it is accepted and asks again, with the new number, when it moved, and only then sends the change with the operator's password; a save whose answer is lost (the connection drops or the server fails) reads the settings again and shows the new value when it was stored; turning the switch back on asks only for the password. It turns on only for an operator who signed in with a provider that will start again in this session: otherwise the screen says to sign in with one of the providers first and offers a button for each one in use, which brings the operator back to this screen. An operator whose account has no password leaves the password empty and confirms with a sign-in through a provider made in the last five minutes, with the same buttons. The switch is the host's, and read-only on the screen, when the host sets it or names the providers ([docs/sso.md](sso.md#turning-passwords-off-from-the-screen)).

**The host wins.** A value set by a flag, an environment variable or the config file is pinned: the
screen says it is fixed where the server is started, names which of the three set it behind the setting's info button, and can't change it. A value
saved on the screen applies only while nothing pins its setting, so an existing install behaves
exactly as before, and an operator can lock a setting from the host. If the host pins a setting
after a value was saved, the saved value stays in the database and does nothing.

**The host still has to start by itself.** The server checks the host's own settings first, as it
always did. A value saved on the screen is laid on top, and can't complete a host setting that needs
it: `sso_providers` set by the host still needs a `public_url` set by the host.

**A saved value can't stop the server from starting.** A value is checked as a start checks it when
it is saved, and refused if it would stop one; a saved value that fails later (a release that
retired an option, a host that now pins a setting it depended on) is ignored with a line in the log
that names the setting and never its value, and the screen marks it. If the saved values together
fail the checks, none of them is used, except the saved network restrictions and the three retentions that pass on their own (below).

**Most limits apply at once, without a restart**: who may create a workspace, the push contact, the
knowledge base's four size limits, the two storage quotas and the two local speech models are handed to the part of the server that
uses them the moment the save commits, and the next request, upload or push sees them. So are the
account deletion period (for deletions asked for afterwards) and the two retentions, whose cleanups read
the saved value for each batch. `search_vector_cache`
is saved and waits for a restart ("takes effect after a restart"). **Lowering a limit or a quota removes
nothing**: what is already stored stays and stays readable. A lower storage quota refuses only a write that
adds to a space or workspace already over it ([quotas](quotas.md#what-is-refused)). A lower file size limit
refuses any new upload or replacement above it, even a replacement smaller than the file it replaces. A
lower repository size refuses every change that adds to a repository already over it (a new
document, a replacement, a restore, a move) until the value is raised or the space is back under it; a
deletion is still admitted there, though it does not by itself bring a space back under the cap: the
repository cap counts git's bytes only, a deleted document's older versions stay in history and a deletion adds a
commit, and an unversioned file's bytes are not counted by this cap at all (they count against the quotas and the
unversioned-files cap). To bring a space under a lowered repository cap, raise the cap or take old versions out of
history ([api.md](api.md#taking-a-files-old-versions-out-of-history)). **The knowledge base's large-file size can only be raised
from the screen**: a file of a versioned kind that is between the new size and the old one would leave git
at its next upload, and its old versions with it, so a lower size (or a lower maximum file size that lowers
it, or clearing it to a lower default) is refused with `would_shorten_history`; the host's own flag is not
held to this. A size saved from the screen is at most 1 PiB.

**Choosing a local speech model** (`dictation_local`, `speech_local`) applies to the next request. A model
that isn't downloaded yet starts its download when the save commits, the same pinned, sha256-checked download
a first use starts ([dictation](dictation.md#the-local-model-from-the-screen),
[speech](speech.md#the-local-voice)), and the list says the model's size for this
platform and where its download is, so the operator sees what the choice costs. Each model has one engine
for as long as the server runs: choosing it again, choosing `off` and then it again, or saving anything else
never starts a second download. **`off` removes nothing**: the files stay in the cache and a download that
is running goes on; it only stops the server using the model. A choice saved on the screen whose download
had not finished when the server stopped is resumed when it starts again (files already checked are kept); a
model chosen by the host or left at its default is downloaded on first use, as before. A model with no build
for the server's platform can be chosen and is listed as unavailable, with the platform.

**Lowering a retention does remove data, so it asks first.** (A shorter `session_lifetime` or `session_idle_timeout` asks the same way and ends sessions instead: [Session lifetime and idle timeout](#session-lifetime-and-idle-timeout); a shorter `access_token_max_days` ends access tokens: [Access token lifetime](#access-token-lifetime).) A shorter `audit_retention`,
`app_deleted_retention` or `account_deletion_days` (`off` is the longest; a clear counts by its default)
is saved only with the receipt of a preview of that exact change
([`POST …/server-settings/impact`](api.md#post-apiworkspacesworkspaceserver-settingsimpact)), which says how
many audit events and deleted app records the next cleanup would remove, and that no account moves: the
server counts again when it saves and refuses a receipt for another change, another operator, a value that
changed since, or a count that has grown. A raise needs none. The first cleanup after a lowering removes
only what was past the new value at the moment of the save, so what ages past it later waits for the next
one; every cleanup batch reads the saved value in its own transaction, so `off` saved meanwhile stops the
next batch and a raise to another finite value moves its cutoff back (what is older than the new value is still removed). A host that pins a finite retention is swept at its own value, never at the bound of a screen lowering saved before. A saved retention that passes on its own stays in effect when another saved value breaks the combination, so it never turns on later without its preview. A pass that stops before it reaches the saved moment (its clock earlier than the save) leaves the bound for the next one. A deletion asked for takes its grace from the write that stores its date, not from a value set after a save.

**A change waits for a restart** unless the setting says otherwise. The screen marks a setting
whose saved value is not the one the running server uses until the server starts again, and a
secret that was saved, replaced or cleared since the start in the same way, and offers to
[restart the server](#restarting-the-server). The SMTP password is the exception: it is used as soon as it is saved and never waits for a restart.

**Never changed from the screen**, whatever a later release does: `addr`, `data_dir`,
`insecure_cookies`, the paths of the agent runtime (`agent_node`, `agent_entry`, `agent_providers`), the CLI
worker's socket and the CLI proxy's settings, `browser_chromium`, `local_terminals` and its folders, `unsafe_privileged_agents`, the updater's two directories, the local models' caches, `addons_dir`
and `config`. The screen can't change how the process starts, and nothing read before the database
opens can come from it.

**Secrets** are sealed with `server.key` in the `server_settings` table, bound to their name, so a
backup needs the key as for the other sealed values. They are write-only: the screen can say
that one is set, replace it or clear it, and no route, log line, error or audit event ever carries
its value. A secret whose sealed value can't be opened (a restored database with another
`server.key`) reads as not set.

**Every change is an [audit event](audit.md)**, `server_setting_changed`, in the setup workspace:
who, which setting and, for a setting whose values are numbers, sizes or words of a fixed list,
the value before and after; for text a person types and for a secret, only that it changed.

**`sign_in_hosts` and `sign_in_host_check` are guarded** in the same way ([the addresses people sign in
at](#the-addresses-people-sign-in-at)).

**The network group is guarded.** `trusted_proxies`, `provider_egress_workspace`,
`provider_egress_personal`, `integration_egress` and the three `app_gallery_*` settings can be changed from the screen by the operator
only, and each change asks for the operator's own password (and second-step code) again, checked in
the write itself, so a left-open browser can't change them. An operator with no password (a provider-only
account) can't change them yet; the host's flags stay the way. They apply after a restart. The host
still wins: a setting set by flag, variable or file stays as the host set it, which is how
an install pins `integration_egress` to `public`. Two changes ask for more. Widening an egress policy
(`any`, a listed host name, or a private, loopback, link-local or cloud metadata address or range) means
accounts and integrations can reach the host's private network, so the server asks for the typed phrase
`allow private network`. A wrong `trusted_proxies` makes every client look like one address and breaks
the login limits, so a preview route tells the operator what address the server would read for the current request,
and the server checks that same address again when it saves, and trusting an address the list did not
cover needs the phrase `trust these addresses`. If a later start finds the saved values don't pass
the checks together, the saved network restrictions that pass on their own still apply (the gallery's three
settings together, since each needs the others), so an unrelated bad value never turns provider egress back
to `any`.

**On the screen, the guarded settings ask in this order.** Each editor asks for your password (and the
second-step code, when the account has one) beside the value, and keeps the Save button off until the password is typed.
The password isn't kept after a try: after a refusal you type it again. Trusted proxies add a step: the
button first says **Check the address**, and the screen shows the address the server would read for you with
the new list, the one it reads now, the address your connection comes from and how the forwarded header was
used (ignored, read, or unusable). Only then does it say **Save**, and it sends that address with the save, so
the server can compare it again. A list that reads no usable address behind a listed proxy can't be saved (every
visitor would look like the proxy), and changing the list after the check asks for a new check. A list that
trusts addresses the old one did not cover also asks for the phrase the check names. Going back to the default
checks the address of the empty list the same way. An egress policy asks for its typed phrase only when the server
says the change widens it, and explains that widening lets accounts reach the host's private network; narrowing
needs only the password. The gallery's address, key and egress policy are one editor and one save; while the server
fetches and checks the catalog the screen says so, and a catalog that doesn't verify is refused with its reason
(it couldn't be fetched, its signature, its expiry, its format, an app or skill in it, an older catalog than the one
trusted, or settings that changed meanwhile). **Turn the gallery off** clears the three together.

**The app gallery is checked before it is saved.** Changing `app_gallery_url`, `app_gallery_key` or
`app_gallery_egress` makes the server fetch the new gallery's catalog and check it as a refresh does (its
signature, expiry, format, every app and skill file), through the egress policy being saved, after the
password and every other check and before anything is written. A catalog that doesn't verify refuses the
change, and the stored catalog and the running gallery stay. The server also won't go back to an older
catalog of the same gallery: a new key, another egress policy or turning the gallery off and on again keep
the floor the stored catalog set, and only a different gallery address may start lower. The change applies
after a restart: until then the old gallery's apps and skills stay listed, and the first refresh after the
restart replaces them together with the new gallery's, which must not be older than the catalog that was
checked. A gallery that the host sets with a flag, a variable or the config file stays as the host set it,
and a saved change the host's pins no longer allow at a start is dropped without effect. To turn the gallery
off, clear the address, the keys and the policy together.

**More switches ask for the password too**, since they widen what people, agents or programs reach: `paired_computers`,
`computer_terminals`, `browser`, `agent`, `cli_workers`, `terminals`, `audit_log_stdout` and the text of `managed_oauth_url`.
They apply after a restart. A combination that would do nothing is
refused with the reason: terminals on computers need paired computers, paired computers can't be turned
off while those terminals are on, the browser and the desktop terminals need the CLI workers, and the CLI workers can't be
turned off while either is on.

**What isn't installed can't be turned on.** `cli_workers` and `terminals` each need a container that only a
person on the host starts. The server asks that container each time the page is read and again when the switch
is saved. Until it answers, the page says *Not installed*, shows the command to copy, and has no Edit button.
The screen can choose the worker container or off, never the `local` modes: where the host names no worker
socket, `cli_workers` is only shown. A saved value the screen wouldn't accept is ignored at the start. The agent can be turned on only where its program is found and the server isn't privileged
([agent-safety.md](agent-safety.md)).

**Single sign-on providers can be saved by the operator too**, on the screen's **Sign-in providers** list or through the API, as sealed rows of their own, by the same guarded
gate ([sso.md](sso.md#providers-saved-by-the-operator)). A host that names a providers file (`sso_providers`, even
with an empty flag or config line) keeps them: its file is used and the rows are left alone. They apply after a restart.

When a release switches a setting on, the part of the server that reads it is built after the saved
values are laid over the host's, so the setting really applies, and where it can change while the server
runs, the saved value is handed to it at once; the settings that are read before the database opens can't
be switched on.

## Models

Users and workspaces add their own model providers through the API, with their keys
stored encrypted ([provider accounts](agent-providers.md#provider-accounts)); they take
effect without a restart. As the operator you can also give everyone providers with a
providers file ([agent-providers.md](agent-providers.md)), mounted into the container.
Without either, the agent has no model, and the chat asks for one to be set up, unless
[CLI workers](#cli-workers) are on: chats then start on OpenCode's free models, an outside service, and
the setup list on Home says so and keeps **Connect an AI service** open. Once a workspace has a service
of its own, its new chats start there ([the order](api.md#the-default-model)).

### Restarting the server

A saved server setting that waits for a restart, and a value set on the host (in `.env`, in the
flags or in the config file), is used only once the server starts again.

**From the screen.** After you save such a setting, Server admin says which changes wait and offers
**Restart now** ([the plain guide](server-settings.md#restart-from-the-page)). The server first repeats
the checks of a start: its program, the host's flags, environment and config file with the saved
values over them, and the agent runtime's programs. If one fails the server
keeps running, the page says which kind of problem it is and the log has the detail. Otherwise it
[stops as it always does](#stopping-the-server) and its process becomes the new server: the same process
number, flags and environment. So it works the same in a container, under a service manager and for a
binary you started yourself, and taskto.ai needs no access to Docker or to the service manager for it.
A stop asked for meanwhile (`docker compose stop`, SIGTERM) still stops it. It can't:

- **read a changed `.env` or flag:** the process keeps the environment it was started with. It does read
  the config file again.
- **move to another address or data directory:** that is refused, since the page couldn't follow. So is a
  server that listens on a port the system picks (port 0).
- **update taskto.ai:** use [Update now](#update-now) or the [upgrade steps](#upgrade-and-rollback).

**On the host.** How to restart depends on how the server runs:

- **Compose install:** after editing `.env` or the override, run `docker compose up -d taskto`. It
  recreates the container with the new environment; `docker compose restart taskto` keeps the old
  environment, so it suits a change to a mounted file but not to `.env`.
- **A service manager** (such as systemd) or **a binary you start yourself:** restart that service
  or process the way you stop and start it for an update.

The screen shows a saved value that waits as "Saved for next restart" and keeps showing it until
the server runs with it. A setting the host sets cannot be saved from the screen; its row's Details say
which variable or flag to change.

### Ollama in the same project

The `ollama` profile runs [Ollama](https://ollama.com) next to the server, reachable as
`http://ollama:11434` on the project's network only. Create `providers.json`:

```json
{
  "providers": [
    {
      "id": "ollama",
      "kind": "openai-compatible",
      "name": "Ollama",
      "baseUrl": "http://ollama:11434/v1",
      "models": [{ "id": "llama3.2:3b", "name": "Llama 3.2 3B", "contextWindow": 131072 }]
    }
  ]
}
```

and mount it:

```yaml
# compose.override.yaml
services:
  taskto:
    environment:
      TASKTO_AGENT_PROVIDERS: /config/providers.json
    volumes:
      - ./providers.json:/config/providers.json:ro
```

```sh
docker compose --profile ollama up -d
docker compose exec ollama ollama pull llama3.2:3b
```

The server reads this file when it starts: after changing it, restart the server
(`docker compose restart taskto`). An API key goes in a file or variable the file points
to, never in the file itself.

## CLI workers

Conversations can run on the official Claude Code, Codex and Grok Build CLIs (and, only with `-cli-workers container`, Antigravity), signed in
with each user's own subscription, and on OpenCode, with its free models or a key a person
connects ([cli-workers.md](cli-workers.md)). It is off by default.

- `-cli-workers local` (`TASKTO_CLI_WORKERS=local`) runs the CLIs found on the server's
  `PATH`, as the server's own OS user, each taskto user in their own directory under
  `<data>/cli/`. There is **no OS boundary between users** in this mode: a user's CLI, or a
  command it runs, can read other users' CLI logins and the server's data, `server.key`
  included. So it works only while the server has a single user (a personal install), and
  is refused once a second user joins.
  - For OpenCode accounts (below), install `opencode` for the server's OS user and put it on the
    server's `PATH` before the server starts: the version pinned in `deploy/cli-workers.json`,
    checked against its sha256, as [cli-workers.md](cli-workers.md#installing-opencode) shows.
- `-cli-workers local-unsafe` drops that check, for development only.
- `-cli-workers container` is the mode for teams. The CLIs run in a worker container of
  their own, each taskto user's as a Unix user of their own (uid 100000 + the user's ID),
  with no capabilities and no setuid program to escalate with. The worker container never
  sees the server's data. The server reaches it on a socket only the server's user can open
  (`-cli-worker-socket`).

With Compose:

```sh
sudo deploy/worker-firewall.sh add
docker compose --profile cli up -d --build
```

Then turn on **CLI workers** in Server admin → AI and voice → Agents and tools and restart from the page. To
choose it on the host instead, put `TASKTO_CLI_WORKERS=container` in `.env`; the page then can't change it. Put
`COMPOSE_PROFILES=cli` in `.env` too (with the profiles already there, separated by commas), so that a later plain
`docker compose up -d` keeps the worker. The profile also starts the small container of
[desktop terminals](cli-workers.md#isolated-terminal-worker), which does nothing until they are turned on.

- The `cli-worker` service is built from the same Dockerfile (`--target cli-worker`). It
  installs the Claude Code, Codex, Grok Build and OpenCode versions pinned in
  `deploy/cli-workers.json`, each checked against its sha256. They never update
  themselves: a taskto.ai release moves them (`deploy/cli-workers.sh bump`). OpenCode runs
  conversations on its free models with no sign-in, which is where new chats start until an AI service is
  [connected](api.md#the-default-model), or on an API key a person connects in
  Settings → Coding agents; it has no shared workspace accounts
  ([agent-providers.md](agent-providers.md#opencode-in-the-cli-worker),
  [cli-workers.md](cli-workers.md#opencode-accounts)).
- It runs as root with only `SETUID`, `SETGID`, `CHOWN` and `KILL` (to make the users and
  run their CLIs as them) and `no-new-privileges`. Its memory and CPUs are capped by
  `TASKTO_CLI_WORKER_MEMORY` (default `4g`) and `TASKTO_CLI_WORKER_CPUS` (default `2`).
- Each user's CLI logins and sessions are on the `cli-homes` volume, which `taskto backup`
  doesn't cover. If it is lost, users sign in again, and their conversations start new CLI
  sessions with the conversation so far. The worker keeps each account's files in a home of its
  own, by an identity the account keeps for good and no other is ever given, never by its user
  number: after a restore of the server's data gives a number again, the new person gets a new,
  empty home and never someone else's logins ([cli-workers.md](cli-workers.md#accounts-and-their-homes)).
  At every start the server tells the worker which accounts exist, and the worker removes the
  homes of the others.
- The worker needs the internet to reach Anthropic, OpenAI and xAI. The server's egress
  policies don't apply to it. It reaches the internet and nothing else: it is alone on a
  network of its own (`worker`, the bridge `taskto-worker`), so the other services don't
  answer it, and `deploy/worker-firewall.sh`, run as root on the Docker host, keeps it from
  the host and every non-public address, your LAN included
  ([cli-workers.md](cli-workers.md#the-workers-network)). Run `sudo
  deploy/worker-firewall.sh add` before `docker compose --profile cli up`, and again after
  each boot (before Docker starts: [deploy/INSTALL.md](../deploy/INSTALL.md), step 8, has a
  systemd unit for it); `check` says whether the rules are in. It asks public DNS resolvers,
  since yours may be on your LAN.
- With `-browser` (`TASKTO_BROWSER=true`, or Server admin → AI and voice → Agents and tools) the agent gets a browser per user, with a live view
  and hand-over for logins ([agent-browser.md](agent-browser.md)). It is off by default, and
  needs CLI workers. The worker image has its programs: Debian's Chromium, Xvfb and x11vnc.
  In local mode they are found on the `PATH`; `-browser-chromium` names another Chromium. Each user's browser runs as their Unix user, with
  its profile in their directory on `cli-homes`. `taskto cli-worker -browser-idle 5m` sets how
  long a browser runs unused, and `-browser-max 4` how many run at once. Chromium takes
  about 300–500 MB each, so raise `TASKTO_CLI_WORKER_MEMORY` with `-browser-max`.

### One installation per CLI worker

The CLI worker's volume (`cli-homes`) belongs to one taskto installation: the first server whose
census reaches it ([cli-workers.md](cli-workers.md#one-installation)). A restore of the same
server's data is the same installation. A new data directory (a move to another host, a fresh
install) is another: the worker refuses its census, deletions and new accounts until an operator
hands the volume over (`taskto cli-worker trust-server -boot <boot> -installation <installation>`,
with both values from Server admin → Server health → Updates and backups or the server's log; [cli-workers.md](cli-workers.md#authority-lost)
has the steps). Stop the old server before the new one starts, and never run two copies of one
data directory against one worker: to the worker they are one installation.

### Upgrading to account homes

The version that keys the CLI worker's files by each account's identity (account homes,
[cli-workers.md](cli-workers.md#accounts-and-their-homes)) changes the worker's directory once:

- **Container mode** (`-cli-workers container`): keep the worker's `-uid-base` for this upgrade
  (changing it needs a new, empty worker volume: the worker doesn't start when a directory from
  before belongs to a uid the new base would give a new account). The directories the worker made
  before (`/homes/u<number>`) are removed at the first start, never handed to anyone, since nothing on
  the volume can tell an upgrade from a restore of the server's data that gave numbers again.
  Each person loses, once, their **CLI sign-ins** (they sign in to Claude Code, Codex and Grok
  Build again in Settings), the **working files** the CLIs left in their conversations'
  directories, and their **agent browser's personal profile** (its cookies and sign-ins to
  websites). Conversations themselves are the server's and stay: their next CLI turn starts a new
  session with the conversation so far.
- **Local mode** (`-cli-workers local`): no file is lost. The first request of each account moves
  its directory (`<data>/cli/u<number>`) to its home, once, and a stop in the middle is finished
  by the next request. A conversation's working directory moves with it, and Claude Code finds a
  session by its working directory: a conversation's next turn may start a new CLI session with
  the conversation so far instead of resuming the one from before the upgrade.

To go back to an older version afterwards, the steps depend on the mode.

**Container mode:** start the older version with the worker on a
**new, empty** `cli-homes` volume and keep the upgraded one aside (detached, not mounted by
anything): an older worker reads directories by user number and must never see the homes. People
sign in to their CLIs again on the older version. **Upgrading again does not bring the kept
volume back.** The database you rolled back to is from before account homes: it has no account
identities and no installation, and upgrading it again makes new ones, which none of the kept
homes has, and the kept volume belongs to the first upgrade's installation, so the worker would
refuse it. After the second upgrade the worker starts on the empty volume, and people sign in to
their CLIs once more. The kept volume is usable only with the database it goes with: to get those
homes back, restore the backup the upgraded server made (the one from right before the rollback)
instead of upgrading the rolled-back data again, and give that server the kept volume. Keep it
detached until you have decided, and delete it then.

**Local mode:** the CLI files are in the data directory, so the backup from before the upgrade
already holds `<data>/cli` as the older version left it, matched to its database. In local mode,
leave the restored `<data>/cli` as it is: the older version finds everyone's sign-ins and files
there, and upgrading again moves them to homes as the first upgrade did. Don't move it aside, and
there is no worker volume to keep. What the CLIs did after the upgrade is in the upgraded data
directory, which the rollback replaces; it comes back only by restoring the upgraded server's own
backup, the one from right before the rollback, instead.

### Agents never run as root

Agents read text other people wrote, so the server keeps them from ever acting as root
([agent-safety.md](agent-safety.md)):

- With the agent runtime or `local` CLI workers on, the server refuses to start as root, or
  as a user for whom `sudo -n true` (or `doas -n true`) works without a password. A sudo
  password cached in your terminal counts: run `sudo -k` first. A check that doesn't finish refuses
  too, and says to try again. The image runs as `65532`,
  which has no sudo.
- The `cli-worker` refuses to start if its image has a setuid or setgid program, and every
  CLI runs with `no_new_privs`.
- `-unsafe-privileged-agents` (`TASKTO_UNSAFE_PRIVILEGED_AGENTS=true`) turns both refusals
  into warnings, for development only (a throwaway VM where you are root, say). Never set it
  on a server people use.

### Shared accounts and their proxy

A workspace's admins can add **shared CLI accounts**: an API key per CLI that members' turns
use ([account-switching.md](account-switching.md)). They are never a subscription login,
which the providers' terms forbid sharing. The key stays in the server. A turn on a shared
account points its CLI at the server's **proxy** with a token for that turn, and the proxy
adds the key to its requests.

- The proxy has a listener of its own, never the public one: `-cli-proxy-listen`
  (`TASKTO_CLI_PROXY_LISTEN`). `-cli-proxy-url` (`TASKTO_CLI_PROXY_URL`) is its address as the
  CLIs reach it.
- In `local` mode it listens on `127.0.0.1`, on a free port, unless you set it otherwise.
- In `container` mode the Compose file sets `unix:/run/taskto-cli/proxy/proxy.sock`, a socket
  in the volume the server and the worker share, and `http://127.0.0.1:8081`, where the
  worker relays it to its CLIs. The worker's network has no route to the server, so the
  proxy has no network address at all.
- Without a proxy, shared accounts can be added, but turns on them are refused and say why.
- The same listener serves taskto's own tools (the knowledge base, boards, apps and the agent
  browser) to every CLI turn, at `/cli-mcp`, with a token for that turn
  ([cli-tools.md](cli-tools.md)). Without a proxy, CLI turns get no taskto tools, and the
  server says so in its log at start.
- The proxy connects to the accounts' addresses under the workspace accounts' egress
  policy (`-provider-egress-workspace`).

## Dictation

The chat box's microphone sends speech to the server, which turns it into text
([dictation.md](dictation.md)). Every workspace uses the **local model** unless a
workspace admin picks the hosted API (with a speech-to-text API key) in Workspace admin → Dictation;
a key alone doesn't switch to it. The local model runs on this server, so speech never
leaves it.

**The local model** is `-dictation-local` (`TASKTO_DICTATION_LOCAL`):

| Value | Model | Languages | Download | Memory while dictating |
|---|---|---|---|---|
| `parakeet-v3` (default) | Parakeet TDT 0.6B v3 (NVIDIA, CC-BY-4.0), int8, on sherpa-onnx 2.0.2 (Apache-2.0) | 25 European languages, Portuguese included | about 700 MB | about 1.2 GB |
| `whistle` | Whistle (Cactus Compute, Apache-2.0) on the Cactus runtime 4.0 (Apache-2.0) | en, de, fr, es, it, nl, pl | about 18 MB | small |
| `off` | none: dictation needs an admin to pick the hosted API, with a key | | | |

- The files are **not in the image**. The first dictation that needs them downloads them
  from GitHub and Hugging Face. Each file is pinned to a fixed release or commit and checked
  against its sha256. A file that doesn't match is discarded. Until the files are ready,
  dictation answers "downloading" with its progress.
- The files are kept in `-dictation-cache` (default `<data>/cache/dictation`), outside the
  knowledge base. They can be fetched again at any time, so a backup can leave that
  folder out.
- **Without internet**, copy the cache folder from a machine where the download ran. The
  files are checked by their hashes, so the copy is verified as well.
- Each dictation runs the model in a child process: in a process group of its own, with a
  clean environment (no keys, `CACTUS_TELEMETRY=0`, `DO_NOT_TRACK=1`) and a 5-minute
  limit. The model is in memory only while it transcribes, and one dictation runs at a
  time, so plan for the memory above once, not per user. On an M-series Mac, Parakeet
  transcribed 48 seconds of speech in 2.4 seconds on 2 threads, loading the model included.
- It runs on Linux x86-64 and arm64 (the image included) and on macOS arm64. Elsewhere,
  dictation needs an admin to pick the hosted API, with a key.
- The download doesn't go through the provider egress policies. Those cover endpoints that
  people type in; this download only reaches the fixed URLs in the server's code.

**An API key** is set per workspace (Workspace admin → Dictation). Any endpoint that speaks
OpenAI's `/audio/transcriptions` works, such as OpenAI, Groq or a self-hosted server. Calls
to it follow the egress policy of workspaces' provider accounts
([above](#where-provider-accounts-may-connect)).

### The Desert Ant Voz add-on

Voz (Desert Ant Labs) is a speech model under a source-available licence, so taskto.ai
doesn't ship it. You can install it yourself:

- **Before you install it, read its licence** (<https://license.desertant.com/>):
  - its licence check contacts Desert Ant Labs every time the model loads, and it can't be
    turned off;
  - each server counts as an install;
  - attribution is required. taskto.ai shows it on the About page while a workspace uses Voz.
- Install Voz's SDK and model, then put an executable at `<addons_dir>/desertant-voz/transcribe`
  (`-addons-dir`, default `<data>/addons`). The server looks for it when it starts.
- The program's contract:
  - it reads a WAV file (16-bit PCM, mono, 16 kHz) on standard input;
  - it may get `--language <code>`, which it may ignore;
  - it writes `{"text": "…"}` on standard output and exits 0.
- It runs like the local model: a child process, a clean environment, one dictation at a
  time. A clean environment isn't a sandbox: the program runs as the server's OS user and
  can read whatever the server can, `server.key` and the database included. Install only a
  program you trust, and keep `addons_dir` writable only by you.
- Then a workspace admin chooses it in Workspace admin → Dictation, after confirming the licence
  notice.

A sketch of the program with Voz's Node SDK and `onnxruntime-node`, both installed next to
it, not tested here (the image has Node at `/nodejs/bin/node`):

```js
#!/nodejs/bin/node
// <addons_dir>/desertant-voz/transcribe
import * as ort from "onnxruntime-node";
import { Voz } from "@desert-ant-labs/voz";

const chunks = [];
for await (const c of process.stdin) chunks.push(c);
const wav = Buffer.concat(chunks);
const voz = await Voz.load({ ort });
const result = await voz.transcribe(wav.buffer.slice(wav.byteOffset, wav.byteOffset + wav.length));
process.stdout.write(JSON.stringify({ text: result.text }));
```

## Spoken replies

The server's own voice for reading the agent's replies aloud ([speech.md](speech.md)) is
`-speech-local` (`TASKTO_SPEECH_LOCAL`, `speech_local`): `off` (the default) or `supertonic`; the
voice is yours to opt in to, once you have read its licence (below).
Supertonic 3 (Supertone Inc., OpenRAIL-M, int8) runs on sherpa-onnx 2.0.2 (Apache-2.0) in 31
languages, Portuguese and English included, on Linux x64 and arm64 and macOS arm64. With `off`,
a workspace's admin can still pick a hosted API in Settings.

- The runtime (about 30 MB) and the model (about 130 MB) are **not in the image**. The first
  play that needs them downloads them from GitHub, each file pinned to a release and checked
  against its sha256; a file that doesn't match is discarded, and until they are ready the
  answer is "downloading" with its progress. The download goes through the workspace provider
  egress policy (`-provider-egress-workspace`), so a restricted policy must allow `github.com` and
  `release-assets.githubusercontent.com`. The installed files are checked again against their
  recorded sha256 when the server starts and whenever one changes on disk, and a changed file is
  downloaded again.
- The server must not run as root: the voice's process is refused then (as the agent sidecar is),
  and on Linux it starts with `no_new_privs`.
- They are kept in `-speech-cache` (`TASKTO_SPEECH_CACHE`, default `<data>/cache/speech`),
  outside the knowledge base: a backup can leave that folder out. **Without internet**, copy it
  from a machine with the same operating system and architecture where the download ran (the
  runtime is a native build, and an install made for another platform is downloaded again).
- Read the model's licence first (<https://huggingface.co/Supertone/supertonic-3/blob/main/LICENSE>):
  it limits some uses.
- A reply is made into speech by one process at a time, with a clean environment, killed after
  60 seconds. The reply is written to a file in a private per-job directory (the directory and the
  file are readable only by the server's user) and removed when the job ends. The process reads
  that file. The reply is not on the command line of that process, or of any process it starts.

## What the operator is responsible for

TaskTo is open-source software that you run yourself. Whoever runs an install, the operator (in a company,
usually the employer), is responsible for the legal side of running it. That includes:

- telling your staff what the product records about them and what admins can see, and when to tell them
  ([below](#privacy-and-account-deletion) lists the facts to say about the agent activity view and the adoption
  report; the [audit log](audit.md#what-is-recorded) records other actions with the person who made them and
  their client address, which admins read too);
- consulting a works council or other staff representation where that applies;
- deciding whether a data protection impact assessment or another assessment is needed, and making it;
- writing your privacy notice and any other notice you have to give;
- choosing the purposes you keep and use the data for, and keeping to them;
- the controller and processor roles of your organisation, of anyone who runs the install for you, and of the
  providers you connect (model providers, mail, push, single sign-on);
- whether to place a [legal hold](#legal-holds-and-retention-windows), and whether to tell the people whose content
  it covers: TaskTo does not notify them when a hold is placed or released, though a person learns of a hold when
  it refuses something they try, such as deleting a held file.

What TaskTo does is document what it collects, where it keeps it and when it deletes it
([Data retention and deletion](data-retention.md)), and give you the switches to decide with: retention windows,
legal holds, the [agent policy](agent-policy.md), the adoption report's smallest group size. It gives no legal
advice, does not decide for you whether a law or an agreement applies where you operate, and claims no
certification and no compliance with any law or standard.

## Privacy and account deletion

A person can delete their own account, and only they can ([api.md](api.md#deleting-an-account)):
that is the one way personal data leaves the server. An admin who removes a member from a workspace
leaves the account, and what it owns, as it is. This is what happens, and what doesn't.
[Data retention and deletion](data-retention.md) lists every table of the database with the rule that
deletes its rows (with the account, with a space, by a sweep, or never), and what no rule reaches.

**What admins see of agent use.** A workspace's admins can read the daily agent activity of that workspace
([api.md](api.md#agent-activity)): the workspace's totals always, and each member's by name only once an admin
has turned on the view by name, which is off until then ([agent-policy.md](agent-policy.md#activity)). The
figures are the turns and tokens, the engine, how many times
each tool was called, how many calls a policy rule refused, and whether routines are on or paused. Each member's spending cap and month's estimated cost stay visible to admins
whatever the switch says ([budgets.md](budgets.md)).
It is counts and names of tools and rules only, never a conversation's title, prompt or reply, a tool's
arguments, a document, or a conversation's id, and a member's own conversations stay readable by that
member alone. Each time an admin opens this view, the workspace's [audit log](audit.md) records that they did, and for how many days, never at whom.

Admins also see an [adoption report](adoption.md), with no name in it: for the workspace and for each SCIM directory
group of at least the smallest size they set (5 unless they raise it), how many people there are and how many
used the agent, the turns and tokens, and how many
conversations, apps and cards were created and by whom or how. A smaller group, and a figure that would name or
isolate a few people, is shown as "fewer than" and never as a number or a zero. The threshold keeps a report that is
shared beyond the admin from naming anyone; it does not stop an admin who also reads each group's members and each
member's activity by name from combining them ([adoption](adoption.md#who-sees-it) says so). Each opening of the report is recorded as
`adoption_report_viewed`, with the number of days and nothing else. Nothing in the report is sent anywhere by
the server. An admin can download the same figures as a JSON or CSV file for the period on the page, with the same
"fewer than" rule, and each download is recorded as `adoption_report_exported`, with the format and the number of days.

The web app tells every member all of this itself, in their own Settings → AI and voice. It also shows each member a shorter notice
about the agent activity view where they first use the agent, and again each time the view by name is turned on or off: whether it is on,
that the counts are kept 400 days and that each opening is recorded. Each member can read their own counts, the ones admins
can see for them, in Settings → AI and voice → Activity. Both views read figures the
server already keeps for accounting, kept 400 days and removed with the account.

**For your own privacy notice.** Tell your members, in your own words, that:

- workspace admins can see the workspace's daily agent counts and, only while the view by name is on, each member's by name;
  whether it is on in their workspace; and that the activity view records that it was opened but not whom it was about;
- each member can see their own counts, the same ones, at any time;
- admins can also see totals for the workspace and for each directory group of at least the smallest size, with
  no name, what those totals hold (people and agent users, turns and tokens, and what people created), and the
  smallest group size you set;
- none of it holds a conversation, prompt, reply, document or file name, and nothing is sent out of the server;
- the figures are kept 400 days, and a person's rows stay for that time if they only leave the workspace and are
  removed when their account is deleted.

This is monitoring of a person's work, which some countries and works councils regulate, and the product does not
decide for you whether a notice, a consultation or an agreement is needed where you operate. Nothing here says
the product is compliant with any law ([what the operator is responsible for](#what-the-operator-is-responsible-for)).

**Grace period.** The account is switched off at once and kept for `-account-deletion-days`
(`TASKTO_ACCOUNT_DELETION_DAYS`, `account_deletion_days`; default 14, at most 365). During it an
operator can cancel the deletion in Workspace admin → Members ("Accounts waiting to be deleted"); the
person can't sign in, but nothing is lost. It ends with the purge, which a server that was off at
the time runs when it starts again. Telling people the period, and that an operator can cancel, is
part of your own privacy notice: the web app says it where a person deletes their account. The operator
can change the period on the Server screen or through the server settings API (unless the host pins it) and it applies at once,
but only to deletions asked for afterwards: an account already waiting keeps its date. A shorter period
removes nothing now, and still asks for the preview's receipt like the other retentions
([below](#server-settings-screen)).

**What the purge deletes** (what the person owned alone): their private spaces in every workspace
(documents and unversioned files, personal boards, private apps with their records and photos), their
conversations (with the agent runtime's records of them), their CLI logins and shared-account
mappings and everything the CLI worker kept for them (including the agent browser's profile), the
agent runtime's providers file and key files (which hold their provider accounts), their unfinished
photo uploads in shared apps, their access tokens, sessions, push subscriptions, notification
settings, email ledger, two-factor data, single sign-on identities, their connections to OAuth integrations with the tokens sealed in them, the invitations to their
address, the search index's rows for all of it, their daily agent usage rows and agent activity counters, and the account.

A private space's files go under the knowledge base's own lock for that space, with the apps'
photo writes in it held too: a write already under way finishes first, and one that comes after
is refused as a space that isn't there, so nothing of the space is written again once it is
removed. A call that had found the space before the purge is told from a space made later with the
same number (the database can give a purged space's number again) by its generation, and its row
is checked once more under the lock, so it can't make the directory again either. The generation is
a number no space has twice: a counter in the database (`space_generations`) gives each new space
the next one, and never goes down, so it doesn't depend on the clock the way a creation time does.
The counter is in the database, which a restore brings back together with the data directory, so
the two are always consistent; spaces made after the backup are gone with it, and their numbers
may be given again. The directory is renamed aside in one step and then deleted, so a server that stops in the
middle leaves no half-deleted repository at the space's path; the purge's next try deletes what
was left. A removal that comes late, for a space that is no longer the one with the number, leaves
the directory alone, since the files there are the new space's.

**What stays: what they made for others.** Cards, comments, documents and app records in shared
spaces, and the audit log, stay, shown as "Deleted user", and so do the photos of shared apps' records
(even when an unfinished move of the app had left their files in the person's private space: the purge
finishes it first) and what the apps' effects did, without who. A comment's mention of them stops
naming anyone, and no account is ever given their user number again. The person's name and address are replaced
in the shared spaces' git history (a history rewrite, in every shared space of the server, so a space
of a workspace they had left is covered too), and in the audit log. A person who wants their
contributions to shared spaces gone too asks the space's admins to delete them as content; that
is a decision about the workspace's records, not an account's.

**What a purge can't reach.**

- **Backups.** A backup made before the purge still holds the data. They age out by your
  [retention](#backups) (restic's `forget`/`prune`, or deleting old archives): say in your privacy
  notice how long that is. And a **restore** brings back the accounts the backup had: re-run the
  deletions of the accounts that were deleted after it (the log, if kept, says which), or a
  restored account that was purged is a live one again. A restore also brings back the
  [legal holds](#legal-holds-and-retention-windows) as the backup had them.
- **Steps that wait for the agent runtime or the CLI workers.** Pi Durable, the runtime, has no way
  to delete a conversation, so the purge **retires** each one (its work stops and the runtime refuses
  it from then on) and has the runtime **purge** its records, in `<data>/agent/agent.db`. What is
  deleted there is overwritten with zeros in the file, whoever deletes it: the purge, and the
  runtime's own work as it goes (input withdrawn from a queue, a document's older versions), since
  every connection the runtime opens sets SQLite's `secure_delete`; the purge ends by emptying the
  write-ahead log. A database written by a version before this one can still hold what was deleted
  then: the runtime compacts it once (`VACUUM`) when it next starts, before it serves, if it is at
  most 256 MiB and the disk has room for twice its size. It is recorded done only once the
  write-ahead log is empty too; when it can't be finished (a reader such as a backup holds the log,
  or SQLite fails: the disk full, the file read-only), the log says it is deferred, the runtime
  starts all the same, and it is tried again at the next start. A larger one is left as it is, and
  the log says so at each start: compact it by hand. Stop the server and everything else that reads
  `agent.db` first, the backup schedule and any backup or `sqlite3` shell still running included
  (`docker compose down` stops the schedule when its profile is in `COMPOSE_PROFILES`), then run
  `docker compose run --rm taskto agent-compact` (outside Docker, `taskto agent-compact -data-dir
  <data>`), which needs room on the disk for twice the database's size (`VACUUM` builds a copy
  and SQLite can need that much beside the original). It refuses while a server or
  the runtime has the data directory, rewrites the database (`VACUUM`), empties the write-ahead
  log, and records the compaction only when SQLite says the log was emptied: when a reader still
  holds it, what was deleted may still be in it, so it says so, records nothing and exits with an
  error; stop that reader and run it again. Don't record it by hand. Removed files' blocks on the disk
  itself are the file system's (see SQLite and the filesystem below).
  It also rewrites the runtime's providers file, stops the
  person's agent browsers (none starts meanwhile, and their live views close) and, once their
  processes are gone, removes their profile, and then removes the CLI worker's directory of the
  person, which is left alone while a browser step is still recorded: the account's home in
  `<data>/cli/` if the local worker ever ran here, and
  the worker container's own copy if the container worker ever did, which only that worker can
  remove, so that step waits for a start with `-cli-workers container` (a start in local mode doesn't
  clear it). The server records each kind of worker it starts (`cli_worker_history`); an install that
  never ran CLI workers has no such step. For an install from before that record, and after a
  **restore**, the history is unknown: the accounts that existed then wait for both. The record
  keeps a kind once it has run, even if you switch the mode later (a server that stops doesn't
  say for good that a kind will never run again), so accounts made after a switch still get its
  step. The log says what the waiting steps wait for (`waits_for=cli_worker_container`, with the
  number of accounts). If the worker container's volume (`cli-homes`) is gone for good, its copies
  went with it: start the server once with `-cli-workers container` and the worker container on
  a new, empty volume, and each waiting step closes (the worker's removal of a directory that
  doesn't exist succeeds). Don't delete the steps by hand: the container step is the only record
  that a person's files may still be in a volume. Each
  step is recorded before it is done (the `purge_cleanups` table) and removed from the record when it
  is: with the agent runtime or the CLI workers **off**, the account is deleted and the steps that
  need them stay recorded, and are done by the next start with them on and every ten minutes. The log
  says "purged an account, with steps still to do" while any is left, and the audit event's
  `cleanups_pending` says how many (the providers file's rewriting, which is done after the account
  is gone, is one). If the runtime is on and fails, the purge fails and is tried again; the runtime
  answers `503` while another connection holds its database, so a purge isn't acknowledged until
  the write-ahead log, which can still hold the transcript, is empty. What failed is in `last_error`
  of `purge_cleanups`, as a fixed word (`sidecar_busy`, `sidecar_refused`, `sidecar_unreachable`,
  `cli_worker_failed`, `browser_failed`, `file_remove_failed`, `provider_reload_failed`, `provider_key_not_removed`),
  with an HTTP status when the runtime answered one, and never the text of the error, which can hold
  what a person wrote; the providers' step stays recorded while a removed account's key file is
  still on disk.
- **Model providers and CLI vendors.** What a conversation sent to a provider is theirs to delete.
- **SQLite and the filesystem.** Deleted rows are overwritten as the database is reused, and
  deleted files are only unlinked; use disk encryption if remnants matter to you.
- **Authorship you didn't give to the server.** Text a person typed into another person's
  document or comment (a quotation of their name) is content, not authorship.

## Legal holds and retention windows

What a legal hold and a retention window reach, for the admin who places one and the operator who writes the privacy
notice. [Data retention and deletion](data-retention.md#what-a-legal-hold-and-a-retention-window-reach) has the full
statement and [the API](api.md#legal-holds) the routes; this is the short form.

- **A retention window deletes; it never keeps.** The server's windows are the audit log's (365 days by default), the
  deleted records of apps and the record store's (90 days by default, [above](#deleted-records-of-apps)) and the
  account's grace period. A shared space can be given a shorter window for its deleted records
  ([API](api.md#space-retention)); the deleted-record cleanup applies the shorter of the two. Workspace admins set it
  in Settings → Shared spaces → Manage → Deleted records, which previews the count first and asks for their password.
  A workspace can likewise keep its audit events for fewer days than the server does, never fewer than 30
  ([API](api.md#audit-retention)): admins set it in Settings → Audit log → Retention, which previews the count first and
  asks for their password, says that changes to the setting and legal hold events follow the server's value only, and
  says that a legal hold on a range of the log wins.
- **Documents have no retention window.** Nothing removes a document or its history on a schedule. An admin's removal
  of old versions does, and a legal hold refuses it.
- **A legal hold stops the server's own deletion of what it covers.** A workspace admin places it on a shared space or
  on a range of the workspace's audit log, after proving their password again, and releases it the same way. A held
  space keeps its deleted records, their history, its records' photo files, the images of its whiteboards, the old versions of its files and the
  bytes of its unversioned files, and can't be deleted; a held audit range keeps its events. A release that would let
  anything be removed asks first for the receipt of a preview, and the first sweep after it removes at most what the
  preview counted.
- **A hold doesn't stop change.** Edits, soft deletes, moves, restores and archiving still work, and the earlier text
  of an edited card isn't kept.
- **Private spaces and conversations can't be held.** They are a person's own.
- **A hold doesn't stop an account's deletion.** The purge still removes the person's private data and replaces their
  name and address in the commits of a held space and in the audit log. That rewrite changes the held space's commit
  ids, so the purge's audit event says how many held spaces it rewrote (`held_spaces_rewritten`).
- **Backups are not reached.** A hold doesn't keep a backup longer, and no window shortens one. Align your
  [backup retention](#backups) with what you promise, since a backup keeps what a purge, a sweep or a deletion removed
  until it is pruned.
- **A hold is not protection from the operator.** Whoever controls the host, the database or the data directory can
  change them.

**A restore loses the holds placed after the backup.** `taskto restore` brings back the database as the backup had it,
and it clears only logins, access tokens, reset links, provisioning credentials and the like
([restore](#restore)), not holds. So a hold placed after the backup is gone, and a hold released after it is in force
again. The server doesn't pause its sweeps after a restore: the audit log's sweep runs when it starts, and the
deleted-record sweep does too and then every ten minutes. Before you restore, list the holds in force from the running
server (Settings → Workspace admin → Audit log → Legal holds, or [the list of holds](api.md#get-apiworkspacesworkspacelegal-holds)), and as soon as the restored
server is up, place again the ones that are missing and release the ones that came back. What a missing hold covered
and is already past its window can be removed before then, and a removal is not undone by placing the hold again.

## Session lifetime and idle timeout

A login session lasts 30 days from its creation and never longer. The operator can narrow that for the whole server, in Server admin → Sign-in or with the host's settings (`-session-lifetime` and `-session-idle-timeout`, [configuration.md](configuration.md)):

- `session_lifetime`, in minutes from 60 to 43200 (30 days, the default and today's behaviour): a session older than this, counted from its creation, is refused with `401` on its next request, however much it is used.
- `session_idle_timeout`, in minutes from 15 to 43200, or `off` (the default): a session not used for this long is refused with `401` on its next request.

A refused session's cookie is inert and the person signs in again. Connections that stay open with a session (an event stream, the agent browser's live view) end within seconds; they do not count as use, so an open tab does not keep a session alive. Neither value lengthens a session: a new lifetime only applies to what it ends sooner, and a session ended by a lower value does not come back when the value is raised again. Access tokens are not sessions and are not affected by either value.

**How precise the idle timeout is.** The server does not write to the database on every request: a session's last use is recorded on a request at least a minute after the one before. A session is therefore ended up to a minute earlier than the timeout counted from its last request, and the smallest timeout is 15 minutes. The lifetime is exact.

**Lowering either value ends sessions, so it asks first**, as the retentions do: the screen shows how many sessions the change would end (a count, never a name) and Shorten and save sends the preview's receipt with the save ([api.md](api.md#shorter-retentions-and-sessions)). The server counts again when it saves and refuses a receipt for another change, another operator, a value that changed since, or a count that has grown (`server_setting_confirmation_required`). Raising a value, or turning the idle timeout off, needs none. The sessions the change ends are deleted in the same transaction as the save, and the change is recorded as the audit event `session_policy_changed` with the old and the new value ([audit.md](audit.md)).

## Access token lifetime

An access token has the expiry its owner gave it, or none. The operator can cap that for the whole server, in Server admin → Sign-in or with the host's setting (`-access-token-max-days`, [configuration.md](configuration.md)): `access_token_max_days`, from 1 to 365, or `off` (the default, and today's behaviour).

While it is set:

- **Making a token** with no expiry, or one later than the cap from now, is refused with `400` `token_expiry_over_limit` (and the cap in days). The server never shortens an expiry to fit: the person chooses a shorter one. This holds for every way a token is made, an assistant's approval over OAuth included (it asks for 30 days, so a cap under 30 days refuses it).
- **Using a token** older than the cap, counted from its creation, is refused with `401` `token_invalid` on the API and on `/mcp`, whatever expiry it was given. A token within the cap works as before.
- The web app's token form offers only the expiries within the cap and says what the limit is.

A token the cap has ended is not a session and not an expiry the owner chose: it is gone, and the owner makes a new one. Raising or removing the cap never brings an ended token back: every save of `access_token_max_days` also deletes, in the same transaction, the tokens past the shortest of the old and the new cap, so a token the old cap already refused is deleted at the moment it could have come back, with no receipt (it was already dead, and the preview of a shorter cap counts it with the rest). While a cap is set, a token past it is not listed, and making a token deletes the ones past the cap first so they never use up the member's limit. A host that changes the setting by restarting with another value (a pinned setting) does not pass through a save: lowering it that way refuses the older tokens at once, but they come back if the next restart raises or removes it, so change a pinned cap through a save when old tokens matter.

**Lowering the cap ends tokens, so it asks first**, as the retentions and the session policy do: the screen shows how many tokens the change would end (a count, never a name or an owner), and Shorten and save sends the preview's receipt with the save ([api.md](api.md#shorter-retentions-and-sessions)). Setting a cap from `off` counts as lowering it. The server counts again when it saves and refuses a receipt for another change, another operator, a value that changed since, or a count that has grown (`server_setting_confirmation_required`). Raising the cap, or turning it off, needs none. The tokens it ends are deleted in the same transaction as the save, and the change is recorded as the audit event `server_setting_changed` with the old and the new value ([audit.md](audit.md)); the tokens' owners are not notified, and a person's own sessions are not affected.

## Deleted records of apps

Deleting a record of an [app](api.md#apps) is soft: the record stays, with its history, and
whoever may change it can [restore it](api.md#post-appsapprecordsrecordrestore). To keep that from
growing the database for ever (a loop of inserts and deletes, by a person, an access token or the
agent, would), the server removes a deleted record, with its history and its photos, once it
has been deleted longer than the retention window: **90 days** unless you set it.
A deleted record of the [record store](record-store.md) is kept and removed the same way, by the
same window and in the same pass.

```sh
taskto -app-deleted-retention 30
```

`TASKTO_APP_DELETED_RETENTION=30` and `app_deleted_retention = "30"` in the config file do the same, and
`off` keeps deleted records for ever.

The setting is the server's, for every app of every workspace, and the ceiling of a shared space's own window: a
workspace admin can set a shorter one for a space ([API](api.md#space-retention)), and that space then keeps its deleted
records, those of its apps and of its record collections, for the shorter of the two. The sweep and the preview's
count both use each space's own value, and the first sweep under a new window cuts off at the moment the admin
confirmed it, as the first sweep under a shorter server value does. When the operator shortens the server's value to a
space's window or below it, that window is cleared in the same save, and recorded in the audit log of the space's
workspace, so raising the server's value later brings nothing back; a window still shorter than the new value stays.
The operator can change it through the
Server screen or the server settings API (unless the host pins it) without a restart; a shorter window removes records at
the next sweep, so the change needs the receipt of its preview, which counts the records it would remove
(the screen shows the counts and asks, [server settings screen](#server-settings-screen)). A sweep runs when the server
starts and every ten minutes, in batches of 200 records so that nobody's writes wait on it, and
logs how many records it removed. What it does and doesn't touch:

- Only records deleted before the window are removed. A live record is never touched, and
  restoring a record inside the window starts its time again if it is deleted later.
- A record with an effect (a card, a document) still waiting to run is kept until it has run.
- The id of a record the sweep removes is never given to another, so a change still queued on a
  phone for it can't land on a different record of the app.
- The receipts of the operations that made a record, which let a phone that was offline send a
  change again safely, are kept for their own 30 days whatever the window, so a late replay is
  answered as it would be (its record may be gone: [docs/offline.md](offline.md)).
- A removed record's photos are removed with it: their rows at once, their files by the next
  sweep of files no row knows, within a day.
- Backups made before a record was removed still hold it until they are pruned.
- Independently of the window, a record's history keeps its newest 500 versions, so a record
  edited in a loop is bounded as well; the oldest versions, the first, are dropped as new ones are
  made. The record's own data is never affected.

Deleted records are not counted against [storage quotas](quotas.md), which count files, photos
and the knowledge base: the window is what bounds them.

## Deleting a shared space

A workspace admin can ask to delete a shared space ([API](api.md#deleting-a-shared-space)), after typing the space's
name and proving their password again. The request archives the space at once (read-only for everyone, agents included; the request and the cancel are audited as their own events, not as an archive) and
keeps it for a **grace period**, 30 days unless you set `-space-deletion-days` (`TASKTO_SPACE_DELETION_DAYS`,
`space_deletion_days`, 1 to 365, also in Server admin; read at start, so a change needs a restart, and one pending request keeps the date it was
given). Any admin of the workspace can cancel until the purge starts, which restores the space as it was before the request;
the cancel records who did it. A legal hold in force on the space refuses the request. A hold placed during the grace
period doesn't cancel the request: the purge, when it runs, refuses a held space.

After the grace period a scheduled job purges the space: its files (git, LFS and uploads), search index, boards and cards,
apps and their records and photos, record collections, skills, pins, publications and whiteboards with their images, and the space itself.
It starts only once a backup that **started and finished after** the request has succeeded, read from the status of the
[backup schedule](#backups) (`<data>/backup-schedule/status.json`), and never while a legal hold covers the space. Set up
the backup schedule before an admin needs this: with none, or with no success of a backup that began after the request, the purge waits, and the
deletion's `purge_blocked` says why ([API](api.md#the-purge-of-a-deleted-shared-space)). A hold placed during the grace
period keeps the purge from starting; a hold placed while it runs stops it before its next batch and leaves the space
half removed (archived, and still being purged) until the hold is released, when it resumes by itself. The space is
in the backup taken before the purge, so a restore of that backup brings it back.

## Deleting a workspace

The server's operator can ask to delete a whole workspace ([API](api.md#deleting-a-workspace)), after typing its name and
proving their password again (and a two-factor code when it is on). The operator needs no membership in that workspace (Server
admin lists every workspace), and the workspace the server was set up with can never be deleted. The request **suspends the workspace at once**: its members are
refused in it (their accounts and their other workspaces are untouched), its access tokens stop working, its live streams
and conversation streams end, nobody can join it by an invite, its agents (a running turn's tools too), routines, scheduled
jobs and the apps' effects are held (they wait, and run again if the request is cancelled, as a disabled account's do),
and its notifications are no longer rendered, pushed or mailed, and nothing but the operator's cancel and a workspace admin's [legal hold](api.md#legal-holds)
works in it. The grace period is the same as for a shared space: 30 days unless you set `-space-deletion-days`
(`TASKTO_SPACE_DELETION_DAYS`, `space_deletion_days`, 1 to 365, also in Server admin; read at start, so a change needs a restart, and one pending
request keeps the date it was given). The operator can cancel until the purge starts, which restores the workspace as it
was. A legal hold in force anywhere in the workspace refuses the request.

After the grace period a scheduled job purges the workspace ([API](api.md#the-purge-of-a-deleted-workspace)): every shared
and private space (files, search index, boards, apps and records, and the rest, as for a shared space), the workspace's
directory under `<data>/workspaces/`, and then the workspace itself with everything it owned (memberships, invitations,
policies, integrations and their sealed secrets, budgets, prices, usage, SCIM and directory settings, the legal holds' ledger
and its audit events). It starts only once a backup that **started and finished after** the request has succeeded, read from
the [backup schedule](#backups)'s status, and never while any legal hold is in force in the workspace: set up the backup
schedule before the operator needs this, because with none the purge waits (the request's `purge_blocked` says why). From
the moment it starts, the cancel is refused. A hold placed while it runs stops it before its next batch, and it resumes by
itself when the hold is released. Its steps outside the database (the agent runtime's copies of the conversations and the
providers file the agent reads) are retried until they succeed, and a runtime that is down delays them and not the purge.
A turn running on a member's paired computer, a child turn not yet aborted, or a coding agent turn that started without its
owner keeps the purge waiting (`cleanups_pending`) until the computer or the worker confirms it stopped or the abort is
sent. If a computer never comes back, ask its owner to remove it (unpair it) in
Settings → Computers: the purge then stops waiting for it (the server can't stop a process still running there; the
computer's credential is revoked). The CLI's own session files in the members' CLI homes are not removed, as when a
conversation is deleted. A coding agent turn whose CLI worker doesn't answer, or that is left from before coding agents were
switched off, has a reason of its own (`cli_worker_away`): [below](#when-the-cli-worker-is-gone-for-good).
While the request is pending, SCIM, the directory pull, the organization's admins' membership writes and an app's scheduled
actions stop for that workspace, so nothing new accumulates in it. Members' accounts are never deleted by it (a person with no workspace left is left to the
account rules), and the workspace the server was set up with can't be purged. The request, the cancel and the end are audited
in the setup workspace's log, since the deleted workspace's own log goes with it; the workspace is in the backup taken before
the purge, so a restore of that backup brings it back.

### When the CLI worker is gone for good

A coding agent turn that started without its owner counts as running until the CLI worker confirms that it ended. If you
switched coding agents off or removed the worker for good, nobody can confirm, and a workspace that is being deleted waits.
**Server admin → Workspaces** then shows how many turns are left, with **Declare runs gone**.

Two ways need no declaration, and are better when you can use them:

- The worker is only stopped or restarting: start it again. It confirms within seconds.
- You removed its container but can run it again: start it on a new, empty volume with `-cli-workers container`. A worker that
  doesn't know a turn confirms that it isn't running.

Declaring is safe once the worker's container is **stopped and removed** on the host, so that none of its processes can still
run, and it won't be started again. Do it in this order:

1. Switch coding agents off (`-cli-workers off`) and restart the server.
2. Stop and remove the worker's container. Don't only delete its socket: the server would take the worker for removed
   while its processes go on.
3. Under **Server admin → Workspaces**, choose **Declare runs gone** and prove your password again.

The server asks at the worker's socket (`-cli-worker-socket`, which Compose always sets) for 45 seconds, once a second, and
refuses when the worker answers at any of them: a worker that is only stopping closes its socket first, while its processes can go on for a
while. A proxy in front of the server that gives up on a request sooner ends the check, and nothing is declared. The server also refuses when it
can't tell, for example with no socket set, a folder it can't open or a link left at the socket's path. Set the socket
to where the worker had it, in a folder that exists, and try again.

The turns are recorded as work that may have run. What they changed outside the server stays, and the work never starts again by itself. It covers
every workspace of the server and can't be undone. A turn on a paired computer is never included: its owner unpairs
the computer. If the worker comes back after all, the server stops those turns there as soon as it uses the worker again
(`-cli-workers container`), and shows none of their output. A page that was still following such a turn stops showing it, and the
turn's changes to the working folder are not saved when it ends.

While coding agents are still in `container` mode, a purge also needs the worker to remove the working folders it kept for the
workspace's conversations, and waits with `files_not_removed` before it gets to the turns. A removed worker is one possible cause of that
reason, not the only one (a disk that refuses a removal is another), and the declaration doesn't end that wait. Switching coding agents off (step 1) does, also with
paired computers on: the purge then forgets the copies on the server's own worker, and still waits for a paired computer that is offline.
The copies themselves stay in the worker's volume (`cli-homes`) until you remove it.

## Backups

What to do when the machine is gone is in the [recovery runbook](recovery.md). Read its first part
while everything still works: it says what to keep somewhere else.

`taskto backup` writes a snapshot of the data directory. It runs while the server does:

- every SQLite database (the server's `taskto.db`, the agent's `agent/agent.db`) is copied
  with SQLite's `VACUUM INTO`, a consistent copy of one moment, rather than the live files;
- every other file under the data directory is copied as is: `server.key`, the spaces'
  files with the knowledge base's unversioned files (large files, audio and video, and heavy binaries, whose
  bytes are in each space's `workspaces/<id>/spaces/<id>/.git/lfs/objects/`,
  [api.md](api.md#unversioned-files)), and the CLI homes of `-cli-workers local` under
  `cli/`;
- each space's repository (`.git`) is copied so that writes never wait and a restore always
  verifies, even while people save, upload and remove old versions. The backup reads the
  space's references first (the loose ones, then `packed-refs`, so a reference packed
  meanwhile isn't lost; `.lock` and `.tmp` files are ignored, and a half-written one is read
  again), then pins every Git object and unversioned file's bytes in a staged copy inside the
  data directory (`.backup-*`, removed at the end of the backup, whether it worked or not), so
  a file the server removes later (the bytes of a replaced large file, objects dropped by
  taking old versions out of history) can't leave the copy. It then checks the staged copy
  alone: it has the `main` branch if the live repository has it, every commit, tree and blob
  that any of its references reaches exists (blobs by their presence, not their content), and
  every unversioned file the head names has its bytes. A file that was listed and was gone
  when it was pinned counts as a change too. When any of that fails, the space is staged
  again, with a short wait between tries, up to 30 times and for at most three minutes,
  before the backup fails with "try again". Reading a file that fails with an input/output
  error is not a change: the backup fails with that error at once. The check walks the whole
  history once per try (about three seconds for 6,000 commits on a laptop; trees and blobs
  shared by commits are checked once), so a space with a very long history lengthens the backup.
  A copy is therefore the space as of a moment during the backup, and the databases are as of
  their own moment: the search index and the whiteboards' operation log live in the database, so
  they are as consistent with it as the snapshot is, and a whiteboard replays its log over the
  document it finds. A whiteboard's images are files of the space: one the server removed meanwhile is
  skipped, and one whose row the database's copy didn't have yet, or had while the image was being saved
  or removed, gets its row again when its board is opened or by the hourly cleanup;
- the copy says what it leaves out and what it can't mend. `.git/lfs/tmp` (uploads in progress)
  is left out, and so are the journal of a history rewrite that is under way (`taskto-rewrite`)
  and its temporary file: the journal only lets the server finish deleting objects that no
  reference reaches, and the copy is checked from its references alone, so a copy taken
  mid-rewrite is either the history before it or the one after it, may hold objects nothing
  reaches, and verifies without the journal. A repository that is already damaged (the live
  repository itself fails the same check twice with its references unchanged between the
  reads, so it isn't just being written) is still backed up as it is, because a damaged copy is
  better than none: `taskto backup` says which repository on standard error, and when the
  nightly schedule ran it, the status (Settings > About, and `damaged_repositories` in the
  backup status) names it until a later backup finds none; if the status can't be written, the
  backup fails instead of leaving the status to say there are none. A repository that is damaged
  and also keeps being written changes its references between the two reads, so it is never
  decided to be damaged: it is staged again until the three minutes are over, and the backup
  fails with "try again" instead of reporting it. A space removed while the backup ran
  (a purge, or a space set aside) is left out, and `taskto backup` says so;
- a file that is removed after the backup listed it fails the backup, as every other
  inconsistency does, except a temporary file of a space (a name ending in `.tmp` or `.lock`,
  starting with `tmp_`, or `.git/taskto-pending`), the files of a space that was removed
  meanwhile, and nothing else: a vanished `server.key`, database or any other file is an error;
- where the filesystem can't hard-link (another filesystem, some network and FUSE mounts), the
  repository's objects and unversioned files are copied into the staged copy instead, one
  space at a time, so the data directory needs free room for the largest space's objects and
  large files on top of the backup's other temporary files, and each new try copies them again.
  The backup checks that room before it copies, and fails at once, saying how much it needs,
  when it isn't there; `taskto backup` says how many files were linked and how many copied;
- the agent's socket and the server's lock file (`taskto.lock`) are left out, and so are
  symbolic links (it says which);
- so are `agent/providers.json` and `agent/keys/`, which the server writes afresh from the
  database at every start and which hold the provider accounts' keys in clear;
- so is `cache/`, which holds only what can be downloaded again (the dictation models);
- a copy of the [removals log](#the-removals-log) goes in the archive right after the database
  (`taskto-removals.log`), when the command knows where the log is (`TASKTO_REMOVALS_LOG_DIR`), so
  a restore [on a new machine](#restore-on-a-new-machine) can still keep out who was removed. It is
  read after the database's copy was taken, so it is never older than the database beside it, and
  only what two reads, a moment apart, agree on is kept, without a line that is half written. A log
  that can't be read doesn't fail the backup: the data is saved, and the backup says so
  ([below](#every-night-retried-and-watched));
- the archive is a tar, gzipped unless you pass `-uncompressed`. Its first entry is a
  manifest (`taskto-backup.json`, the version and the time) and its last counts the
  entries, so a restore refuses an archive that was cut short; that last entry also holds
  the number of rows of every table of each database as the snapshot had them (the backup
  runs one `count(*)` per table on its snapshot, and fails if a database can't be counted, so an
  archive never silently lacks a database's counts), which
  `taskto restore -verify` compares ([Restore](#restore)), and an older restore, which
  reads only the entry count, reads such an archive as before.

Only the data volume and the copy of the removals log are backed up. Other volumes are left out: Caddy's certificates and
Ollama's models can be made again, and the CLI worker's `cli-homes` (container mode) holds
the users' CLI logins, which they sign in to again (see [CLI workers](#cli-workers)).

```sh
docker compose exec -T taskto taskto backup - > taskto-$(date +%Y%m%d-%H%M%S).tar.gz
```

`-T` matters: without it the archive goes through a terminal and is ruined (the command
refuses to write to a terminal). Outside Docker, `taskto backup FILE` writes FILE, owner-only,
and refuses a file that exists or one inside the data directory.

The archive holds password hashes, sessions, and `server.key` next to the provider keys it
encrypts, so whoever has the archive can read those keys: keep it as private as the server,
and encrypt it before it leaves the machine.

That includes the keys of [payment integrations](integrations.md#secrets): a payment provider's
secret key and webhook signing secret are sealed with `server.key`, and the archive holds both.
After restoring a backup **on another machine**, treat those keys as exposed to whoever handled the
archive: create new ones at the provider, enter them in Workspace admin → Integrations, and delete the old
ones. (Restoring on the same machine, from your own backup, is not a reason to rotate.) A restore
with a `server.key` other than the one that sealed them leaves the keys unreadable: **Check** says
so, and you enter them again.

A backup is a copy of one moment, and later changes don't reach it. When a file's old
versions are [taken out of a space's history](api.md#taking-a-files-old-versions-out-of-history),
the archives and restic snapshots taken before still hold them, until they expire
(`TASKTO_BACKUP_KEEP`, [below](#3-removing-old-snapshots-on-the-backup-host-only)) or you
remove them on the backup host.

### Backups the server can't delete

A backup on the server's own disk goes with the server. A copy sent elsewhere with keys
that can also delete it (an `rclone` or `aws s3` script with a full-access key) goes with
it too, if someone takes over the server: whoever has root there, or an agent that
escapes, has those keys and can erase the history before anyone notices. So the setup
here splits the keys:

- **The server can only add.** It sends each snapshot to a [restic](https://restic.net)
  repository through [rest-server](https://github.com/restic/rest-server) in
  `--append-only` mode, which refuses to delete or overwrite anything (except restic's own
  lock files), whoever asks. The server's user can add snapshots and read them; nothing it
  holds removes one.
- **Deleting happens elsewhere.** Old snapshots are removed on the backup host, by a job
  that opens the repository's files directly. That access never exists on the server.
- **restic encrypts** everything before it leaves the server, with the repository's
  password, and stores unchanged data once: a daily snapshot costs about what changed that
  day. (That's why the server sends a plain tar, `taskto backup -uncompressed`: a gzipped
  one would be new data every time.)

Two machines, then: the taskto.ai server, and a **backup host** that it can reach and that
nothing on the server can log in to. The files for each are in this repository:
`compose.yaml`'s `backup` service on the server, `deploy/backup-host/compose.yaml` on the
backup host.

#### 1. The backup host

Any machine with Docker and room for the backups: a NAS, a small server, a VPS from
another provider than the server's. Copy `deploy/backup-host/` there and start it, with the
host's own private address in place of `10.0.0.30` (where to listen, see below; for an address on
the internet, set up [TLS](#tls-on-the-backup-host) before you start it). `create_user` makes the
server's user and asks for its password; the restart makes rest-server read it:

```sh
cd deploy/backup-host
echo 'TASKTO_BACKUP_ADDR=10.0.0.30' >> .env
docker compose up -d
docker compose exec rest-server create_user taskto
docker compose restart rest-server
```

To set it with no prompt, from a file that holds only the password:

```sh
docker compose exec -T rest-server htpasswd -iB /data/.htpasswd taskto < password-file
docker compose restart rest-server
```

`--append-only` and `--private-repos` are fixed in that file: each user has its own
repository (`/taskto/` for the user `taskto`) and none can delete. Settings go in a `.env`
next to it:

| Variable | Default | What |
|---|---|---|
| `TASKTO_BACKUP_REPOS` | `repos` (a volume) | where the repositories live: a volume name, or a path such as `/srv/restic` |
| `TASKTO_BACKUP_ADDR` | none: required | the address rest-server's port is published on: the backup host's address on the private network, or `0.0.0.0` (every interface) with TLS and a firewall |
| `TASKTO_BACKUP_PORT` | `8000` | the port rest-server listens on |
| `TASKTO_BACKUP_TLS` | none | rest-server's TLS flags, for example `--tls --tls-cert /data/tls/cert.pem --tls-key /data/tls/key.pem` (paths inside the repositories' directory) |
| `TASKTO_BACKUP_USER` | `taskto` | the repository the prune job works on |
| `TASKTO_BACKUP_KEEP` | `90d` | how long the prune job keeps snapshots |

**Let only the taskto.ai server reach the port, and use TLS unless the network between
the two is private.** Either a private network (WireGuard, Tailscale) with `TASKTO_BACKUP_ADDR` set to the
backup host's address on it, or `0.0.0.0` with TLS and a firewall rule for the server's
address. There is no default, so the choice is made on purpose.
Without TLS, the append-only user's password crosses the network in clear. Whoever catches
it can add snapshots and download the repository's files, but not read them: restic
encrypts everything on the server, and the repository's password never crosses the
network. They can't delete anything either.

##### TLS on the backup host

rest-server won't start with TLS until it has its certificate, so copy it in **before the first
start**. You need a certificate for the backup host's name, with its chain, and its key, from a public
authority such as Let's Encrypt: restic on the server trusts those only. In `deploy/backup-host`, with the two
files there as `cert.pem` and `key.pem`:

```sh
echo 'TASKTO_BACKUP_ADDR=0.0.0.0' >> .env
echo 'TASKTO_BACKUP_TLS=--tls --tls-cert /data/tls/cert.pem --tls-key /data/tls/key.pem' >> .env
for f in cert.pem key.pem; do
  docker compose run --rm --no-deps -T --entrypoint sh rest-server \
    -c "umask 077; mkdir -p /data/tls; cat > /data/tls/$f" < "$f"
done
docker compose up -d
```

The loop writes into the repositories' volume (or the path in `TASKTO_BACKUP_REPOS`) with a
container that only copies. Then make the user as above, and use `rest:https://` and the certificate's
name in the repository's address. Don't name a user `tls`: its repository would be that directory.
After each renewal, run the loop again and `docker compose restart rest-server`.

#### 2. The server

On the taskto.ai server, next to `compose.yaml`, put the repository's address (with the
append-only user) and a password for the repository in `backup/`. Both are placeholders
here; `backup/` is in `.gitignore`, and nothing else in the checkout holds them:

```sh
install -d -m 700 backup
printf '%s\n' 'rest:https://taskto:<append-only-password>@backup.example.com:8000/taskto/' > backup/repository
openssl rand -base64 32 > backup/password
chmod 600 backup/*
sudo chown -R 65532:65532 backup
docker compose run --rm -T backup init
docker compose run --rm -T backup
```

`openssl` makes the repository's password. The files belong to 65532, the user the backup
job runs as. `init` creates the repository, and the last line makes the first backup.

**Save the repository's password and address somewhere other than the server** (a
password manager): without the password nobody can read the backups, you included, and if
the server is lost, so is its copy.

`docker compose run --rm -T backup` runs `restic backup --stdin-from-command -- taskto
backup -uncompressed -`: restic runs `taskto backup` itself, and saves a snapshot only if
it finishes cleanly. It reads the data volume beside the running server. To run it every
night, turn on the schedule (next section).

Other restic commands work the same way: `docker compose run --rm backup snapshots`
lists the snapshots, and `docker compose run --rm backup check` checks the repository.
`forget` and `prune` fail here with `403 Forbidden`: that's the point.

Outside Docker, install restic 0.17 or later and run the same with the binary:

```sh
export RESTIC_REPOSITORY_FILE=/etc/taskto/backup/repository RESTIC_PASSWORD_FILE=/etc/taskto/backup/password
restic backup --host=taskto --tag=taskto --stdin-filename=taskto.tar \
  --stdin-from-command -- taskto backup -uncompressed -data-dir /var/lib/taskto -
```

#### Every night, retried, and watched

The `backup-schedule` service runs `taskto backup-schedule`: the same image, files and
backup as above, every night. Turn it on with its profile. If `.env` already has a
`COMPOSE_PROFILES`, add `backup-schedule` to it, after a comma, instead of running the first line. The
last line makes one backup now, recorded like the nightly ones:

```sh
echo 'COMPOSE_PROFILES=backup-schedule' >> .env
docker compose up -d
docker compose run --rm -T backup-schedule -now
```

- **When.** Every night at `TASKTO_BACKUP_AT` (in `.env`, `HH:MM` in UTC; `03:15` by
  default). A backup is stopped after `TASKTO_BACKUP_TIMEOUT` (`4h`).
- **Retries.** A failed night is tried again every `TASKTO_BACKUP_RETRY_EVERY` (`1h`), up to
  `TASKTO_BACKUP_RETRIES` (`6`) times; then it waits for the next night. A night the
  schedule didn't get to (the machine was off, the container stopped) is backed up as soon
  as it runs again.
- **The marker.** The schedule keeps how it went in the data volume, in
  `backup-schedule/status.json`: the last success, the last error, the night's failures, the
  next backup and when a success is due. Retries go by it, so a restart neither forgets a
  failed night nor retries it sooner. A backup leaves it out. It also keeps how long the last
  success took and how much it read and added (`last_duration_seconds`, `last_bytes`,
  `last_added_bytes`, from restic's summary), so the length of your backup window is a number you
  can read; a figure restic didn't report, or a status written before they were kept, shows as unknown, and a failed
  attempt keeps the last success's.
- **When the backup host is down**, restic would retry for many minutes. The schedule first
  checks that the repository answers (`restic cat config`, two minutes at most), and only
  then starts the backup, so an outage writes nothing to the server's disk. What a backup
  that was killed left in the data volume (its databases' copies, in `.backup-*`) is
  removed after the failure, and by the next backup.
- **A backup without its removals log.** When the data was saved but not a good copy of the
  [removals log](#the-removals-log), the backup counts (it isn't tried again, and the next is on
  time), but it isn't shown as good: the status is `incomplete`, with a code in
  `removals_log_problem`, on the screen, at `/healthz/backup` (still `200`) and in the job's log,
  until a backup carries one. The codes: `removals_log_not_configured` (the job isn't told where
  the log is), `removals_log_missing` (there is no log there: is that the server's directory, and
  has the server started since?), `removals_log_invalid` (it can't be read),
  `removals_log_other_installation` (it is another server's), and `removals_log_behind` or
  `removals_log_too_short` (it doesn't match the database, so the server isn't writing this one; the
  copy is sent all the same).
- **Seeing it.** Admins see the last successful backup with its duration and size, the last error and the next backup
  in **Server admin → Server health → Updates and backups**. Monitoring asks `https://<domain>/healthz/backup`: `200` while
  backups are on time, `503` once a night is missed (no success by an hour after its last
  retry was due) or when no schedule runs ([api.md](api.md#backups)). It says when, never
  why: the error stays with the admins. On the server, the file itself:
  `docker compose run --rm --no-deps -T --entrypoint cat backup-schedule /data/backup-schedule/status.json`.

##### Every hour instead

A lost server costs up to a day of work with a nightly backup, and about an hour with an hourly one
([sizing](sizing.md#how-much-can-be-lost-rpo)). Set the interval in `.env` and start the schedule again:

```sh
echo 'TASKTO_BACKUP_EVERY=1h' >> .env
docker compose up -d
docker compose logs --tail 5 backup-schedule
```

The log says `backup schedule: started`, with `interval=1h0m0s`.

- **When.** `TASKTO_BACKUP_EVERY` is `1h` or more and must divide a day evenly (`1h`, `2h`, `6h`, `12h`):
  anything else is refused, with the reason in the schedule's log. The backups count from
  `TASKTO_BACKUP_AT`, so with `03:15` an hourly one runs at a quarter past every hour. Unset (or `24h`),
  the schedule is the nightly one above.
- **Retries and timeout** follow the interval unless you set them: 3 retries, a twelfth of the interval
  apart (5 minutes for `1h`), and a timeout of twice the interval, 4 hours at most (2 hours for `1h`).
  The retries must end within five sixths of the interval, so if `.env` has a night's
  `TASKTO_BACKUP_RETRIES` or `TASKTO_BACKUP_RETRY_EVERY`, remove them. An hour whose retries all fail is
  tried again at the next hour.
- **Backups never overlap.** One that outlasts its interval delays the next, which starts as soon as it
  ends. If yours take most of an hour, choose a longer interval. Make the first backup, which sends
  everything, before you set an hourly interval, or set a longer `TASKTO_BACKUP_TIMEOUT` until it is done.
- **When it is late.** `/healthz/backup` answers `503` once no backup has succeeded by an hour after the
  next one's last retry was due: with `1h`, 2 hours and 15 minutes after the scheduled time of the last
  one that succeeded. A backup that ends after the next scheduled time counts from that later time, so if
  the ones after it fail, the `503` comes an hour later. One missed hour shows as `failing` and not as `503`
  only if the next hour's backup is done within 15 minutes of its scheduled time: if yours take longer,
  choose a longer interval.
- **Turning it on.** The deadline moves to the new interval with the first try. If that one fails, and the
  last nightly backup is already older than the new deadline allows, `/healthz/backup` answers `503` at
  once, until a backup succeeds.
- **On the backup host**, 90 days of hourly backups are about 2,160 snapshots
  ([how long to keep them](#3-removing-old-snapshots-on-the-backup-host-only)).
- **On the server**, restic keeps its cache in the schedule container's memory (`/tmp`), and each backup adds
  about 24 KB to it for every GiB of data: with hourly backups about 0.6 MB a day per GiB, so 10 GiB of
  data take about 170 MB in a month. Starting the container again empties it (`docker compose restart
  backup-schedule`), as an update does.
- **Updates.** An update that replaces the backup image stops a backup that is running. It counts as
  failed and is retried. The updater's own backup before an update is separate and doesn't change.

If you ran `backup-schedule -now` from cron to get this, remove the cron job.

Outside Docker, run `taskto backup-schedule -data-dir /var/lib/taskto` as a service of its
own, as the server's user, with restic on its `PATH`, the two `RESTIC_*_FILE` variables
above and `TASKTO_REMOVALS_LOG_DIR` as the server has it (a systemd unit with `Restart=always`):
without that last one the job can't find the removals log, and says so on every backup. `taskto backup-schedule -h` lists its flags,
which the `TASKTO_BACKUP_*` variables set too.

How much a schedule can lose, and how long a restore takes, is on
[sizing](sizing.md#recovery-how-much-can-be-lost-and-how-long-a-restore-takes).

#### 3. Removing old snapshots, on the backup host only

```sh
cd deploy/backup-host
install -d -m 700 prune
printf '%s\n' '<repository-password>' > prune/password && chmod 600 prune/password
docker compose run --rm prune snapshots
flock -n /run/lock/taskto-backup-prune.lock docker compose run --rm -T prune
docker compose run --rm prune check
```

The prune job keeps every snapshot from the last `TASKTO_BACKUP_KEEP` (`--keep-within`),
and only that. Don't switch it to `--keep-last`, `--keep-daily` and the like: whoever
takes over the server can't delete snapshots, but can add fake ones with made-up times,
and those rules would then pick the fakes and forget the real ones. With `--keep-within`
the real ones stay for the whole window, so the window is how long you have to notice a
takeover. If you suspect one, stop pruning until you have looked.

The same goes for `--keep-within-hourly` and `--keep-within-daily`, which look like the way to thin out
[hourly backups](#every-hour-instead): they keep the last snapshot of each hour or day, and a fake dated
a minute before midnight is the last one of its day. So hourly backups are all kept for the whole window.
That costs little beyond the data that changed: about 24 KB a snapshot for every GiB of data, so about 5%
more after 90 days. In a test repository of 2,160 hourly snapshots of 64 MiB, on a local disk, removing a
week of them, listing them and checking the repository took 1 to 2 seconds each. If the disk fills, shorten
`TASKTO_BACKUP_KEEP`, which also shortens how far back you can restore.

(To keep the server's password off the backup host as well, give the backup host a key of
its own: `docker compose run --rm prune key add`, then put the new password in
`prune/password`.)

On a Linux backup host with systemd, the supplied timer can run this job weekly. It is
off until you enable it. It runs on Sunday at 18:00 UTC. On a normal night that is long
after the default 03:15 UTC backup and its retries, but no fixed time is always clear of
them: with the defaults (`TASKTO_BACKUP_TIMEOUT=4h`, one hour between retries) a night in
which every attempt runs to its timeout has its fourth attempt start around 18:20 UTC. So
the prune doesn't depend on the clock: it runs with `--retry-lock=6h`, which makes restic
wait up to six hours for the repository's lock instead of failing at once when a backup
holds it. A backup that starts while the prune holds the lock fails at once and the
schedule retries it, so check both jobs if you see a lock conflict. If you change
`TASKTO_BACKUP_AT`, `TASKTO_BACKUP_TIMEOUT` or the retries, choose a cleanup time that
leaves their window clear. Hourly backups leave no such window: a cleanup that is still running at a
quarter past fails that hour's backup, whose retries go on for 15 minutes, and the next hour's follows.
`/healthz/backup` turns `503` only if the cleanup keeps the lock for more than about an hour.

The timer never wakes the machine (`WakeSystem=false`) and has `Persistent=false`, so a
host that was powered off at 18:00 does not catch up when it boots: the cleanup waits for
the next Sunday. A host that was only suspended or hibernated is different: systemd keeps
running its calendar timer, so the cleanup that came due while it slept runs once when it
wakes (a monotonic timer would not count the time asleep; this one is a calendar timer).
That late run is safe, since it takes the same lock, but if you don't want a cleanup right
after a NAS wakes, keep the host from sleeping on Sundays or disable the timer and run the
cleanup by hand.

Keep the backup host's Compose file, `.env` and `prune/password` together in a stable
directory. Install the units on the **backup host**, and change `WorkingDirectory` in
the installed service to that directory (the default is `/srv/taskto-backup-host`): in the editor
that `systemctl edit` opens, add `[Service]` and `WorkingDirectory=/absolute/path/to/backup-host`.

```sh
sudo install -m 644 taskto-backup-prune.service taskto-backup-prune.timer /etc/systemd/system/
sudo systemctl edit taskto-backup-prune.service
sudo systemctl daemon-reload
sudo systemctl enable --now taskto-backup-prune.timer
systemctl list-timers taskto-backup-prune.timer
systemctl status taskto-backup-prune.timer taskto-backup-prune.service
journalctl -u taskto-backup-prune.service
```

Run the install commands from the directory containing the shipped unit files. To change
the time, use `sudo systemctl edit taskto-backup-prune.timer` and add a `[Timer]` section
with an empty `OnCalendar=` followed by your chosen `OnCalendar=...`; reload systemd
and restart the timer. The service takes a host-local lock, so another invocation using
the same lock cannot overlap. For a manual cleanup use `sudo systemctl start
taskto-backup-prune.service`, or run `flock -n /run/lock/taskto-backup-prune.lock docker
compose run --rm -T prune` from the Compose directory. That command and the service need
`flock` from util-linux on the host (`/usr/bin/flock` in the service; a minimal or NAS
Docker host may not have it: install it, with `apt install util-linux` or `apk add flock`,
or, if it is somewhere else, set the path in a drop-in of the service with an empty
`ExecStart=` followed by your own). Without it, use `sudo systemctl start` on a host that
has systemd, and don't run the job by hand beside the timer. A lock conflict fails and appears
in the journal; investigate it rather than starting an unlocked cleanup. Other manual or
cron jobs must use that same lock. To pause cleanup, disable the timer with `sudo systemctl
disable --now taskto-backup-prune.timer`; this does not stop a job already running.
The lock file is owned by the user that first creates it; run manual commands with
appropriate permissions (for example, with `sudo` if the service created it). The timer
runs the one repository selected by the backup host's `.env`.

#### For one person

- The backup host can be anything you own that isn't the server: a NAS or a mini PC at
  home, or a cheap VPS at another provider. A private network between the two (Tailscale,
  WireGuard) saves setting up TLS and opening a port.
- Back up daily (the schedule above). Enable the weekly cleanup above or prune by hand
  a few times a year, after a look at `snapshots`; a full disk is the only reason to hurry.
- Keep the repository's password in your password manager, and try a restore once (below),
  so you know it works before you need it.

#### For a company

- Run the backup host under different people and credentials than the server: no SSH key,
  password or automation on the server opens a shell on the backup host, and its admins
  aren't the server's. A takeover of one then doesn't reach the other.
- Turn on TLS (`TASKTO_BACKUP_TLS`, or a reverse proxy in front of rest-server) and allow
  only the servers' addresses through the firewall.
- One rest-server can hold several servers' backups: a user per server (`create_user
  taskto-eu`), each with its own repository. Run the prune job per repository
  (`flock -n /run/lock/taskto-backup-prune.lock env TASKTO_BACKUP_USER=taskto-eu docker compose run --rm -T prune`).
- If a day's work is too much to lose, [back up every hour](#every-hour-instead). Snapshots of
  unchanged data are small.
- Point your monitoring at `/healthz/backup`, so a missed backup pages someone, and have it read
  `status` too: a backup without its [removals log](#the-removals-log) is `incomplete` and still
  answers `200`.
- Schedule cleanup on the backup host, weekly, and keep the window long enough to notice a
  takeover (the 90-day default, or longer).
- Watch that backups arrive, from the backup host, where the server can't silence it. With
  `TASKTO_BACKUP_REPOS=/srv/restic`, in `/etc/cron.daily/taskto-backup-check`:

  ```sh
  find /srv/restic/taskto/snapshots -type f -mmin -1560 | grep -q . || echo "No taskto.ai backup in 26 hours"
  ```

  With hourly backups, run it hourly and look back three hours: `-mmin -180`.

- Practise a restore every quarter, on a machine that isn't production (below). A
  snapshot is only known good once it has been restored.
- For a second copy, sync the backup host's repositories to object storage with object
  lock (next section), from the backup host.

#### Or: S3-compatible storage with object lock

Without a second machine, a bucket with object lock does the same job: S3, R2, B2 and
MinIO support it. The server's key can write, but the storage keeps every version until
its retention ends, and the server's key can't remove versions. restic writes its own
files only once, so this works with restic as is, but restic doesn't manage the lock: the
bucket does. Set it up with the provider's own tools:

- a bucket with **versioning** and **object lock**, with a default retention (compliance
  mode, so not even an admin key shortens it), say 30 days;
- a key for the server that may only `ListBucket`, `GetObject`, `PutObject` and
  `DeleteObject`, the last for restic's lock files. On a versioned bucket, deleting only
  hides an object behind a delete marker; its versions stay. Not `DeleteObjectVersion`,
  `BypassGovernanceRetention`, or any `PutBucket*`, `PutObjectRetention` or
  `PutLifecycleConfiguration`;
- a lifecycle rule that removes versions once they are hidden and older than the
  retention: that, not the server, is what frees space;
- pruning (`restic forget --keep-within … --prune`) from another machine, with a key that
  stays there.

On the server, point `backup/repository` at the bucket (`s3:https://s3.example.com/my-bucket/taskto`),
and give restic the key in a file, through `compose.override.yaml`:

```yaml
# compose.override.yaml
services:
  backup:
    environment:
      AWS_SHARED_CREDENTIALS_FILE: /run/taskto-backup/aws-credentials
```

What this guards less well than rest-server: whoever takes over the server can still hide
every object behind delete markers, and the data then lasts only until the lifecycle rule
removes the hidden versions. Recovering means removing the markers with an admin key. Set
the rule long enough to notice, and watch the bucket as you would the backup host. This
setup isn't covered by the project's tests; rest-server is.

### Restore

`taskto restore` writes a backup, gzipped or plain, into an **empty** data directory, and
checks every database it restores (`PRAGMA integrity_check`). It refuses a directory with
anything in it (a `taskto.lock` left on its own doesn't count), an archive that isn't a
taskto.ai backup or was cut short, and paths that would leave the directory. Stop the
server first: restore takes the data directory's lock, so it refuses a directory a server
runs on, and a server started on the directory before the restore is done is refused. A
restore that fails removes what it wrote, so the directory is empty for the next try. One that was
killed before it finished can't: delete that directory's content and restore again, and never start
a server on it, since its logins may still work and its routines may not be paused.

**Check what was restored: `-verify`.** `taskto restore -verify [-report FILE] [-sample N] [-require-sealed] FILE|-`
restores and then checks the data, still holding the data directory's lock and before the steps
below change the database, and times each step. It is read-only on the restored data.

| Step code | What it checks |
|---|---|
| `extract` | the time to write the archive's files (the restore's own work) |
| `integrity` | `PRAGMA integrity_check` of every database, all of its lines |
| `foreign_keys` | `PRAGMA foreign_key_check` of every database finds nothing |
| `schema_version` | the database's newest migration isn't newer than this binary's |
| `sealed_values` | `server.key` opens one sealed value (the first by id) of each of four families that has one: provider keys, integration secrets, single sign-on secrets and SCIM tokens; every other sealed value is not probed. The counts say how many opened, how many are unreadable and how many families have no value (a family whose table an older schema lacks counts as having none) |
| `row_counts` | every table of every database has the row count the backup recorded; `skipped` for an archive made before the counts existed and for one whose counts leave out a database (`uncounted_databases`), never `pass` |
| `repositories` | for a sample of spaces (20, or `-sample N`, spread over all of them): the repository opens, `HEAD` resolves, and every blob's content hashes to its object id; a space whose directory is missing fails when the search index holds documents of it, and is `absent` when nothing is indexed |
| `large_objects` | for the same spaces: every Git LFS pointer in `HEAD` has its object in the space's storage, with the pointer's size and SHA-256 |
| `whiteboard_images` | every image of a whiteboard the database has as saved has its file, with the recorded size, in all spaces and not only the sample. `images` counts them, `missing` and `wrong_size` fail the step, and `unneeded` counts lost files of images over a week old that no version or unsaved change needs: the server may have removed them while the backup ran. The bytes aren't hashed. `skipped` for a schema from before the images |
| `search_index` | the full-text index opens and a term of an indexed document finds it; `skipped` when the index is empty or an older schema has no index |
| `removals_log` | the [removals log](#the-removals-log) was read and the removals it holds after the backup were made again; its counts are `log` (1 when a log was read, 0 with `-without-removals-log`), `records`, `after_backup`, `applied`, `unchanged`, `skipped`, `reversed` (a disable or deletion request undone after it, so not made again), `left_without_admin` (the workspaces the replay left with no admin, also a warning) and `deletions_delayed` (the pending deletions put off to the restore time plus the grace period, also counted with `-without-removals-log`); `skipped` with `-without-removals-log` and when the log no longer reached the backup |

The report is JSON on standard error, or in the new file `-report FILE`. The file is created, owner-only
and never replacing anything (`O_EXCL`, so an existing file or a symbolic link is refused), before
anything is restored: a missing directory, an existing file, a link or a path inside the data directory
(compared after the links of its directory are resolved) is refused and nothing is restored. If the
report can't be written at the end, the step lines are still printed and the command fails. It has the format, `ok`, the total and each step's code,
result (`pass`, `fail`, `skipped` or `unreadable`), duration in milliseconds and counts, and
`warnings`, each a closed code with a count that fails nothing: `removals_left_no_admin` (the
[removals log](#the-removals-log)'s replay left that many workspaces with no admin); it never
holds a name, path, address or content. The command exits non-zero when a check fails, and leaves the
restored data in place so you can look at it. A server key that isn't the backup's is not a failed
check by itself: the step says `unreadable`, the command says that the provider keys, integration
secrets and tokens must be set again (or the matching `server.key` put back), and it exits non-zero
only with `-require-sealed`.

What it proves is that the files came back whole and the data agrees with itself and with the backup:
no database is damaged or newer than the binary, nothing was lost from a table, the sampled repositories
and large files are intact, search works and the key matches. It doesn't prove that every space is
intact (only the sample), that the content is what people expect, that the CLI homes, the agent
runtime's data or Docker volumes outside the data directory are present, or that the server serves
traffic: start one on the restored directory for that (the drill below does).

**Everyone signs in again after a restore.** A server ends a login by deleting its row, so a
backup made before that still holds it, and a restore could bring back a session that was signed
out, revoked by a password change, or a browser's that kept its cookie. So `taskto restore` empties
the restored database's browser sessions (and the push subscriptions bound to them), access tokens,
password reset links and half-done two-factor logins before any server starts on it. People sign
in again, and make new access tokens for their agents and scripts; an admin makes new reset links.
What a restore leaves is the account's state as of the backup, which holds no revocation: pending
invitations (they expire, and accepting one needs the address's own account), and the password
and two-factor codes, which are as the backup had them (a person who changed them since changes
them again).

**Coding agents get their files again.** The CLI worker's volume and paired computers keep the
working folders they had, which are newer than the restored database. The restore marks them to be
removed and sent again at each conversation's next turn, so a document the restore brought back isn't
taken for one an agent deleted. What an agent wrote there and was not in the backup is not saved.

**Work that a coding agent does on its own is not repeated.** What ran after the backup is not known, so
the restore ends the runs of [routines on a coding agent](api.md#routines-on-a-coding-agent) that were unfinished in the backup.
Their owners get a notice for each run it ended, and should check what
the agent had already done. A [child chat](api.md#delegated-conversations) on a coding agent ends the same way, but one on the
built-in agent that was queued or starting in the backup goes on, and may repeat what it did after the backup.

**Every routine is paused.** A backup holds each [routine](api.md#routines) as it was, so one that its owner
paused, edited or deleted later would be active again in its old form. `taskto restore` therefore
pauses every active routine in the restored database, before any server can start on it. Each owner gets one notice
per workspace, which opens their routines: they check each one and turn on those they still want. An admin
can't do it for them. A routine that was already paused keeps its state and its reason. A run of the
built-in agent whose message was not sent yet is dropped, and one already sent is followed to its end and never sent again; if the
restored agent doesn't know that message, the run ends as failed, with what it did unknown. Each workspace's
audit log gets one `routines_paused_by_restore` event with the number of routines. Restarting the server pauses
nothing again. Every restore does it anew, also of a backup made after an earlier one, since a routine may
have been changed after that backup too. A backup from a version without this pause gets the pause and the
notice, but its routines show as paused with no reason, an admin can turn on those of the built-in agent,
and no audit event is recorded.

**Removals made after the backup are made again.** A backup holds the members, accounts and
shared-space memberships as they were when it was made, so a member removed, an account disabled or
an account deletion asked for after it would come back with it. The server writes each of those to
the [removals log](#the-removals-log), outside the data directory, before the change counts, and
`taskto restore` reads it before it writes anything and makes every removal after the backup again,
through the server's own code, in the restored database: the member is removed again, the account
disabled again, the deletion asked for again (and an account that was purged is due for its purge at
once). A removal of something the backup never had is skipped, and one that is already so is
counted as unchanged, so a second restore of the same backup does the same. Each workspace's audit
log gets one `removals_replayed` event, with no actor and counts only, and the command prints the
counts, never a name or an address.

Without a log it can read (no directory configured, no file, a file it can't read, a log of another
installation, or one whose oldest records were dropped after the backup: the codes
`removals_log_missing`, `removals_log_invalid`, `removals_log_other_installation` and
`removals_log_too_short`), the restore refuses with the code and restores nothing. Pass
`-without-removals-log` to restore anyway: the people removed after the backup are back, so remove
them again by hand. A restore that takes the flag records `restore_without_removals_log`, with the
code, in each workspace's audit log. A log that no longer reaches the backup is still replayed, as far
as it goes, with the flag.

**Provisioning credentials are issued again after a restore.** An admin revokes a workspace's SCIM
token, or disconnects its Google directory, by deleting the row, so a backup made before that still
holds the credential and a restore would bring it back to life. So `taskto restore` deletes every
workspace's SCIM token and directory connection from the restored database, in one transaction with
an audit event in each workspace that had one (`scim_token_revoked`, `directory_disconnected`, with
no actor, since no one is signed in). Nothing calls out to Google, so a connection's grant stays
until its admin removes the client's access in their Google account. Each admin then sees the token
as **not set** and the directory as **not connected**, and makes a new token
([SCIM](scim.md#the-token)) or connects again ([directory sync](directory-sync.md#the-connection));
the people already provisioned stay as the backup had them.

**The CLI worker's homes are tidied at the next start.** The `cli-homes` volume isn't in the
backup, so it may hold the CLI logins, files and browser profiles of people who had user numbers
after the backup, which the restored server gives again. None of it is ever handed to someone else:
the worker keeps each account's files in a home of its own, by the account's identity, so a person
given one of those numbers gets a new, empty home from their first request, before anything is
tidied. At its next start the server tells the worker which accounts exist, and the worker removes
the homes of the others ([cli-workers.md](cli-workers.md#accounts-and-their-homes)).

**A backup from before account homes** (made by a version before migration `0062`, which gives
each account its identity and the server its installation) has neither: when the upgraded server
restores it, the migration makes new ones, which no home on the worker's volume has, and the
volume belongs to the installation from before the restore. The worker then refuses the restored
server's census, deletions and new accounts as another installation's
([cli-workers.md](cli-workers.md#one-installation)). The homes on the volume can't be used with
that database: start the worker on a new, empty `cli-homes` volume (keep the old one aside,
detached, if you may want its files: they go only with the database they came from), and in
container mode everyone signs in to their CLIs once more and loses the CLIs' working files and the
agent browser's personal profile (their conversations stay, from the backup). Nothing reaches
anyone else's: it is the safe outcome of a backup that can't say who had which home.

**Legal holds are as the backup had them.** A restore doesn't touch them: a hold placed after the backup is gone, a hold
released after it is in force again, and the sweeps run when the server starts. Place the missing holds again and
release the ones that came back as soon as the server is up ([what a hold reaches](#legal-holds-and-retention-windows)).

From an archive file:

`docker compose down` stops the backup schedule too when its profile is in `.env`'s
`COMPOSE_PROFILES`; it uses the data volume, which can't be removed while it runs. The
`docker compose up -d` at the end starts again the profiles `COMPOSE_PROFILES` names: with the CLI
worker container, keep `cli` among them (or add `--profile cli`), or the server waits for a worker
that isn't there, and the CLIs and the agent browser answer `cli_worker_not_ready` until it starts.

The first line stops the server and keeps the volumes (never add `-v`). The second removes the data
you are replacing: be sure, or keep it (the end of this section says how).

```sh
docker compose down
docker volume rm taskto_data
docker compose run --rm -T taskto restore - < taskto-20260102-030405.tar.gz
docker compose up -d
```

Remove only `taskto_data`, never `taskto_removals-log`: the restore reads the removals log from it
(the `taskto` service mounts it, with `TASKTO_REMOVALS_LOG_DIR`). It is the best log there is, since
it also holds what was removed after the last backup. A new machine has none: put the backup's copy
there first ([below](#restore-on-a-new-machine)).

From the restic repository: take the snapshot out first, then replace the data with it. On
a new machine, follow [the steps below](#restore-on-a-new-machine) instead. `snapshots` lists them: put
one's ID in place of `latest` to restore that one. The archive holds everything, unencrypted, so the
last line removes it.

```sh
umask 077
docker compose run --rm backup snapshots
docker compose run --rm -T backup dump latest /taskto.tar > taskto-restore.tar
docker compose down
docker volume rm taskto_data
docker compose run --rm -T taskto restore - < taskto-restore.tar
docker compose up -d
rm taskto-restore.tar
```

To keep the current data aside instead of removing it, copy the volume first
(`docker run --rm -v taskto_data:/from -v taskto_old:/to alpine cp -a /from/. /to/`).

Outside Docker: `taskto restore -data-dir /var/lib/taskto-new -removals-log-dir /var/lib/taskto-removals FILE`, or
`restic dump latest /taskto.tar | taskto restore -data-dir /var/lib/taskto-new -removals-log-dir /var/lib/taskto-removals -`, then
point the server at the new directory (with the same `removals_log_dir`). A server with no
removals log configured needs `-without-removals-log` instead.

#### Restore on a new machine

**The server is lost and people are waiting?** Follow the [recovery runbook](recovery.md), which goes
from proving that the old server is stopped to people working again. This section is the reference for
its restore step.

When the server's machine is lost, its removals log is lost with it, and the copy in the
repository takes its place. **Take the log from the newest snapshot, whichever snapshot you
restore the data from**: the newest one knows of every removal up to the last backup, an older one
only of those before it. Put `backup/` back first (from your password manager); the server's user is
enough, since it can read. If a server already ran on the new machine, stop its backup schedule
before it backs up (`docker compose stop backup-schedule`), and name the lost server's snapshots by
their IDs, not `latest`, which may be the new, empty server's.

`snapshots` lists them. Put the newest one's ID in place of `NEWEST-ID`, and the ID of the one to restore,
often the same, in place of `RESTORE-ID`. The data volume that is removed is the new, empty server's,
and only once the log is in place. Both archives hold everything, unencrypted, so the last line removes them.

```sh
umask 077
docker compose run --rm backup snapshots
docker compose run --rm -T backup dump NEWEST-ID /taskto.tar > taskto-newest.tar
docker compose run --rm -T backup dump RESTORE-ID /taskto.tar > taskto-restore.tar
docker compose down
docker compose run --rm -T taskto restore-removals-log -set-aside - < taskto-newest.tar
docker volume rm taskto_data
docker compose run --rm -T taskto restore - < taskto-restore.tar
docker compose up -d
rm taskto-newest.tar taskto-restore.tar
```

`taskto restore-removals-log` writes only the log directory, needs the server stopped, and never
loses a better log: one of the same installation that holds as much as the backup's or more is
kept, and nothing changes. A log of another installation, such as the one the new machine's empty
server began, or a damaged one, is refused unless you pass `-set-aside`, which keeps it beside as
`removals.log.aside-<time>`. If it stops with `removals_log_diverged`, stop too, before you remove
any data: see [When the two logs differ](#when-the-two-logs-differ). Outside Docker, give both commands the server's directories
(`-removals-log-dir`, `-data-dir`) and the archive's file.

**What the restore can't know.** A person removed, disabled or deleted on the lost server after its
last backup is in no snapshot and in no log: they are back, and `taskto restore` says so, with the
time (`removals are known only up to …`). It says the same when the log ends before the backup you
restore. Once the new server has started on the restored data, the log is its own, and its backups
say so: restoring one of them has nothing to warn about. A backup the lost server made still warns,
however late it was made, also when you had set the new server up before, as a rehearsal. Before you let
people in, check the members, the disabled accounts and the pending deletions against what was
done after that time, and remove those people again. If you forward the audit log
([audit.md](audit.md#forwarding-to-a-siem)), its last events list them.

**When the newest snapshot carries no log** (`the backup carries no removals log`), it was made
while the backups were `incomplete`, or by a version from before backups carried one. Go back from
the newest snapshot, one at a time, to the newest one that carries a log and take the log from that
one; still restore the data from the snapshot you chose. When the data is newer than the log, the
restore says from when on it can't know: check by hand from that time. A log can also
be carried and incomplete (`restore-removals-log` warns, with `removals_log_behind` or
`removals_log_too_short`): the backup read a log its server wasn't writing. It is known only up to
its last record, which the warning names, and not up to the backup. With no log in any snapshot,
restore with `-without-removals-log` and remove again by hand whoever was removed after the backup.

#### When the two logs differ

`taskto restore-removals-log` stops with `removals_log_diverged`, also with `-set-aside`, when the
log already there and the backup's are of the same installation and each may hold removals the other
lacks. It happens when a server was restored without the lost server's log
(`-without-removals-log`) and has removed people since: both logs then number different removals
alike, and neither is complete. It also happens when this server began its log again, because the
old one was lost or ended before the database. The command has changed nothing. Delete neither log,
and decide first whose data you want.

**This server's data.** Leave its log where it is, and don't take the lost server's: its removals
have numbers that this server's data already counts as done, so a restore would skip them. Remove
by hand everyone who was removed, disabled or asked to be deleted on the lost server after the backup
this server was restored from.

**The lost server's data:**

1. Start the server again if it was running, and note from its audit log
   (**Workspace admin → Audit log**) who was removed, disabled or asked to be deleted since its log
   began: since it was restored, or since the log was lost.
2. Stop it, and move its log aside. In the Compose install:

   ```sh
   docker compose down
   docker run --rm -v taskto_removals-log:/log alpine mv /log/removals.log /log/removals.log.differs
   ```

3. Run `restore-removals-log` again. Once it has put the log in place, remove this server's data
   (`docker volume rm taskto_data`) and restore a backup that the **lost** server made.
4. Remove again by hand the people you noted in step 1, before you let people in.

**Practise it.** On any machine with the binary (not production), restore with `-verify` into a
scratch directory (`taskto restore -verify -data-dir /tmp/drill -without-removals-log FILE`, or
`-removals-log-dir` with a copy of the log; its step times are the
figures for how long your restore takes) and start a server on it: `taskto -data-dir /tmp/drill -addr 127.0.0.1:8099`.
Sign in, look at a few spaces, stop it and delete the directory. The project's own test of
this setup (`TASKTO_BACKUP_IT=1 go test -run TestAppendOnlyBackupAndRestore ./cmd/taskto/`,
with restic and rest-server installed) does the same with real restic and rest-server:
the server's user is refused when it deletes, the backup host's prune works, the
latest snapshot restores into a server that starts, and on an empty machine, from the repository
alone, a member removed before the last backup stays out, also from an older snapshot.

### The removals log

A backup can't hold what happened after it, and a restore that brought back a removed member, a
disabled account or an account whose deletion was asked for would give access back to someone who
lost it. The server keeps a log of those removals outside the data directory, and `taskto restore`
makes them again ([above](#restore)).

**What it holds.** One line per removal, of a closed list of kinds: `member_removed` (by an admin,
SCIM, the directory sync, an org admin or the member leaving), `space_member_removed` (a shared
space's member removed, by hand or by a directory group), `account_disabled`,
`account_deletion_requested` and `account_purged`, and two reversals, `account_enabled` and
`account_deletion_cancelled`. Each line has only numbers and a code: the log's
position, the kind, the workspace's and the account's ids, the space's id and the membership's or
space's generation (so a later membership with the same ids is never touched), and the time in UTC.
Never a name, an address, a token or a reason. The file starts with the installation's id, so a log
of another server is refused. Access tokens, SCIM tokens and directory connections aren't in it: a
restore ends all of them anyway.

**What it doesn't hold.** Only the losses above are logged. A restore brings back, as the backup
had them: a role lowered after the backup (an admin made a member, a shared space's editor made a
viewer), an org admin's role withdrawn, a conversation's share ended, and an app's roles changed.
The log holds the loss of membership and of the account only; those changes are for a person to
make again after a restore.

**What a replay makes again.** Every removal after the backup, in order, with two rules:

- A reversal grants nothing. An account enabled again, or a deletion cancelled, after the backup
  only keeps the replay from making the disable, or the deletion request, that came before it; an
  account the backup holds disabled stays disabled, and a deletion the backup holds pending stays
  pending, until a person acts. A disable or deletion asked for again after the reversal is made
  again.
- A deletion request made again is due the grace period (`-account-deletion-days`) after the
  replay, never at once, however long ago it was asked for: the operator can still cancel it. An
  account purged after the backup is purged again at the next start.

**Deletions a restore puts off.** A deletion the backup holds pending may have been cancelled
after it, and the cancellation only keeps the replay from asking for it again: the backup's own
request stays, with the backup's purge time, which may have passed. So `taskto restore`, with the
log or with `-without-removals-log`, moves every pending deletion whose purge hasn't started and is
due before the restore time plus the grace period to the restore time plus the grace period, in the
transaction that replays the log (or records the restore without it). It only delays: it cancels
nothing and gives nothing back, a deletion already due later keeps its time, and a purge already
started goes on, since part of it can't be undone. The purge job the backup holds may still run at
its old time; it finds its request not yet due and moves itself to the new time. The operator then
has the grace period to cancel again by hand ([`DELETE …/account-deletions/{user}`](api.md#delete-apiworkspacesworkspaceaccount-deletionsuser)) what was
cancelled after the backup. The restore says how many it put off, as a count, and records it as
`deletions_delayed` in the restore's audit event of each workspace the account is a member of
(`removals_replayed`, or `restore_without_removals_log`), with no id or name; `-verify`'s
`removals_log` step counts it too. A server started on a data directory put back by other means than
`taskto restore` puts nothing off.

A member removed after the backup and invited back later is removed by the replay: a restore loses
what happened after its backup, including the invitation, and the member is invited again.

**When it is written.** In the transaction of the change itself, a trigger keeps the removal, and
the commit writes it to the log and syncs the file (`fsync`) before the transaction commits; a log
that can't be written fails the change, so no removal counts as done without its line. A write
that fails part-way is cut back off the file before the change fails; when that can't be done
either, the server refuses every later removal (`removals_log_unwritable`, in its log) until it is
restarted on a log it can write. A crash, or a commit that fails after the line was written, can
leave a line for a change that never committed: the next start of the server makes that removal
(it finds the line after its database's position), as does a restore, and it only ever removes
access. A removal made outside a transaction, which the server's own code doesn't do, waits in the
database until the next flush, every 30 seconds, and at the latest the next start. The log's position is the database's own counter, which the
backup holds, so a restore replays exactly the lines after its backup. At start the server checks
the log against its database: it makes the lines the database is missing (a database put back by
hand), refuses a log of another installation or one that no longer reaches the database, and
starts a new log when the database is ahead of it.

**Where.** `removals_log_dir` (`-removals-log-dir`, `TASKTO_REMOVALS_LOG_DIR`, never changeable from
the screen), an absolute path outside the data directory and not holding it; the server makes it,
owner-only, with `removals.log` in it. In the Compose install it is the volume `taskto_removals-log`,
mounted read-write at `/removals-log` into the server only, apart from the data volume a restore
replaces. The backup job mounts it read-only at the same place, to send a copy with each backup; the
job, the updater and the restore drill never write it, and `deploy/safety-check.sh` refuses any
other mount of it. It finds the volume by its name, so a bind
mount of the volume's directory on the host (under Docker's own directory) isn't caught: don't
make one. With no setting there is no log (a binary
run by hand, a development server): the server says so at start, and a restore needs
`-without-removals-log`.

**How long.** Once a day the server drops the lines older than 400 days, longer than the backups
are kept (90 days by default), and the file then says from which position it holds every line; a
restore of a backup older than that is refused as `removals_log_too_short`. The file never grows past 256 MiB: before a line would take
it there, the server drops its oldest lines, keeping about half, and logs how many; a restore of a
backup older than what it still holds then needs `-without-removals-log`. A file over 256 MiB,
which this version never writes, is refused as `removals_log_invalid`. Removing the volume, or the file, loses it: the next start
begins a new log, and a restore of a backup made before that needs `-without-removals-log`.

**The log is on the server's machine, and a copy is in every backup.** Losing the machine loses the
log, and the newest backup's copy takes its place
([Restore on a new machine](#restore-on-a-new-machine)). Each snapshot carries its own copy, so the
backup host's cleanup, which always keeps the newest snapshot, keeps the newest copy as long as that
snapshot carries one. Backups that stay `incomplete` for longer than the cleanup's window (90 days
by default) leave no copy at all, so put an `incomplete` status right when it shows. Only the
removals made after the last backup that carried the log are lost with the machine, so the backups'
interval is how much of it you can lose.

**A server that refuses to start over it** says which code: `removals_log_other_installation` (the
log is another server's: point `removals_log_dir` at this one's), `removals_log_too_short` (the
database is older than the log reaches, as when one was put back by hand from an old copy),
`removals_log_invalid` (the file is damaged) or `removals_log_unwritable` (the server can't create
or write the directory or the file: they must be the server's own user's, `65532` in the Compose
install, with the directory `0700`; the server's image makes the volume so, and a directory made
by hand, or a volume whose files were copied in as root, needs `chown 65532:65532` and `chmod 700`). Restore with `taskto restore` instead, which handles
the first two, or, to accept that the removals the log can't give back are lost, move `removals.log`
aside: the server then begins a new one.

**A replay that leaves a workspace with no admin.** A replay removes whoever the log says was
removed, the last admin of a workspace too: the backup can't know who was made an admin after it.
`taskto restore` then says `warning removals_left_no_admin: N workspaces ...` with their ids, the
server logs it the same way when its own start replays the log, and `-verify`'s report lists it
under `warnings` with the count. When that workspace is the
server's first one, the server has no operator left. Give an admin back from the host, with the
server stopped (the command takes the data directory's lock):

```sh
docker compose run --rm --no-deps taskto grant-admin -workspace 1 owner@example.com
```

`taskto grant-admin -workspace ID EMAIL` makes an existing account that isn't disabled or being
deleted an admin of that workspace, adding it as a member when it isn't one, records
`admin_granted_by_host` in that workspace's audit log, and prints only the address and the id it
was given. The warning names the workspaces' ids; the server's first workspace, whose admins are
its operators, is `1`.

## Conversations out of step with the agent runtime

The server records who owns each conversation; the agent runtime (`<data>/agent/`) keeps
their content. A backup holds both, so a restore keeps them in step. They can drift apart
two ways:

- **Lost:** the server has a conversation the agent runtime doesn't, because its data was
  wiped or restored on its own. The conversation's routes answer `410` and the server logs
  `the agent runtime doesn't have a recorded conversation`, with both IDs. Its content is
  gone.
- **Orphaned:** the agent runtime has a conversation the server never recorded, because
  recording it failed right after the agent runtime created it (logged as `recording a new
  conversation failed`). Nobody can reach it.

`taskto conversations check` lists both, by ID only (titles are private to their owners), and
`taskto conversations clean` repairs them: `-lost` deletes the server's rows of lost
conversations, in one transaction, and `-orphans` retires orphaned ones in the agent
runtime. If the agent runtime has none of the server's conversations, `-lost` refuses
until you add `-all`: that is what a wiped agent runtime looks like, but also a listing
gone wrong, so check which before deleting every conversation. Retiring stops the
conversation's work, and from then on the agent runtime refuses the conversation. Its records
stay in the agent runtime's database, which never deletes. A conversation the agent runtime
created less than 10 minutes ago isn't taken for an orphan, because the server may still be
recording it. Both commands talk to the agent runtime of the running server, so run them
while it runs with the agent runtime on:

```sh
docker compose exec taskto taskto conversations check
docker compose exec taskto taskto conversations -lost -orphans clean
```

Outside Docker, add `-data-dir` (or `-config`) as for `taskto backup`.

## Slow database writes

SQLite lets one write transaction run at a time. Every other write waits in line for it, up to 5
seconds (`busy_timeout`), and a write that waits longer fails with `database is busy: the write waited
its whole time for its turn`, or, when another process holds the lock, `database is locked
(SQLITE_BUSY)`. A write transaction that holds the lock for a second or more is therefore worth
knowing about, so the server logs one line at warn level for each, through its normal log:

```
WARN slow write transaction held=1.342s caller="internal/clifiles.(*Service).inTx service.go:88 < internal/cliaccounts.(*Service).StartTurn turn.go:141 < ..."
```

`held` is how long the transaction ran from its start to its commit or rollback, and `caller`
is where in the server's code it began (up to three frames, function and file:line). The line
holds nothing else: no SQL, no values, no names or IDs. A read-only transaction is never
logged, and nothing is logged for a transaction shorter than a second, so a healthy server
writes none. If you see these lines together with `database is busy` or `database is locked`
errors, the `caller` names the code that held the lock; report it with the line.

## Stopping the server

On SIGTERM or SIGINT (what `docker compose stop`, `down` and a restart send) the server stops
taking requests and shuts down in bounded steps, so that nothing writes the data directory
after it lets go of it:

| Step | At most |
|---|---|
| Requests finish on their own, then are ended | 10 s |
| The handlers that ignored that are waited for | 5 s |
| The conversations' background work (usage recording, marking a turn's end) is cancelled and waited for, so none of it writes after the database closes | 5 s |
| The whiteboards' last snapshots | 10 s |
| The emails the server accepted | 10 s |
| The CLI workers' proxy | 10 s |
| The scheduler's running jobs | 10 s |
| The agent runtime: SIGTERM, then SIGKILL after 15 s, and its tools calls | 20 s |

The bounded steps add up to 80 s at most, and a quiet server stops in well under a second. The
server also waits, with no time limit, for the audit cleanup and the attachment sweep to return
after they are cancelled; both return as soon as they are, but if either one did not, the stop
would take longer than 80 s. Docker kills a
container that is still running when its stop grace period ends, and its default is 10 s, so
`compose.yaml` sets `stop_grace_period: 100s` for the server. Keep it at least that long if you
override it in `compose.override.yaml`; the update script takes the setting as it is.

If something still runs when its time is up (a handler that doesn't stop), the server logs it,
leaves the database open for it and exits with an error. The data directory's lock stays held
until the process is gone, so a second server or `taskto restore` is refused until then.
SQLite recovers its write-ahead log on the next start. The same shutdown follows when the
listener fails: the server drains, then exits with the listener's error.

## Upgrade and rollback

The database schema changes only through migrations, which the server applies when it
starts, each in a transaction. They are append-only: a released migration is never
edited, so every server's database is the same as a fresh one at the same version. A server
refuses to start on a database that has migrations it doesn't know, that is, one a newer
version has written: an older binary never runs on a schema it doesn't understand.

So an upgrade can't be undone in place; the way back is the backup taken before it. A server
installed with [deploy/INSTALL.md](../deploy/INSTALL.md) upgrades itself every night
([Automatic updates](#automatic-updates)); when an upgrade fails after the new server has
started, it stops and tells you, and the way back is the by-hand one that follows.

**Saved chat profiles.** Migration 0329 marks the first server that enforces each chat’s
saved skill selection. A binary that only knows the profile tables in 0328 refuses this
database. Restore the matching pre-upgrade backup for a rollback. Removing the migration
record would let the older server offer skills the owner excluded.

**The adoption report's floor of 5.** Migration 0370 raises a workspace's smallest group size of
3 or 4 to 5 and drops the minutes per turn of the removed time-saved estimate, for good. A binary
that only knows 0369 refuses this database, and going back to it means restoring the matching
pre-upgrade backup, which brings back the old size and minutes and loses what was written since.
There is no other way back to the old values.

**CLI sign-ins after the upgrade to account homes.** From the version in which the CLI worker keeps
each account's files in a home of its own ([Upgrading to account homes](#upgrading-to-account-homes)),
a container worker no longer hands over a directory it made before: nothing can tell an upgrade
from a restore made by an older version. So after that upgrade each person signs in to their CLIs
once more (Settings → CLI accounts), and loses the CLIs' working files and the agent browser's
personal profile; their conversations go on, with new CLI sessions. In local mode every file is
kept (a conversation's next turn may still start a new CLI session). **Going back** from that version to an older one, in container mode, the older worker must
start on a new, empty `cli-homes` volume: the roll back below says how.

**Upgrade**, say from v0.1.0 to v0.2.0:

```sh
docker compose exec -T taskto taskto backup - > before-v0.2.0.tar.gz
git fetch --tags && git checkout v0.2.0
```

Set `TASKTO_VERSION=v0.2.0` in `.env`, then:

```sh
docker compose up -d --build
docker compose logs taskto | grep 'applied migration'
```

With [prebuilt images](#prebuilt-images) (`TASKTO_IMAGE_PREFIX` set in `.env`, and logged
in if the registry is private), check out the same tag for its `compose.yaml`, then `docker compose
pull` and `docker compose up -d --no-build` instead of `--build`. Without the prefix,
`pull` would look for the images on Docker Hub, where they aren't published.

The old image stays as `taskto:v0.1.0` until you remove it.

**Roll back** to v0.1.0 with the data from before the upgrade (anything written since is
lost). Set `TASKTO_VERSION=v0.1.0` in `.env` first. The commands run as one script that stops at
the first one that fails (`bash -euo pipefail`): nothing after a failed step runs, so a volume is
never emptied after its copy failed. If v0.1.0 is from before
[account homes](#upgrading-to-account-homes) and the CLI workers run in container mode, the older
worker must start on a new, empty `cli-homes` volume: an older worker reads directories by user
number and must never see the homes. Set `HOMES=1` for that (in container mode only): the script
then takes a backup of the upgraded server (`after-v0.2.0.tar.gz`) while it still runs. If that
file already exists, the script stops before it changes anything and tells you: it never writes
over a backup, and never picks a second name, so move the old one away first. Otherwise it writes
`after-v0.2.0.tar.gz.partial`, checks it (`gzip -t`: the script stops if it is empty or
damaged), and renames it into place, stopping if the rename did nothing or the
backup in place doesn't pass the same check (a directory there does not). It then stops the whole
deployment, the CLI
worker container too (`--profile cli`, whether or not `COMPOSE_PROFILES` names it), with the
upgraded version's own `compose.yaml`, and only then checks out the old one. It keeps the
upgraded volume aside, in a new volume named for the time (`taskto_cli-homes_kept_<time>`,
mounted by nothing), and empties the one the worker mounts only once the copy has succeeded,
before anything starts. That backup is the only one that matches the kept volume: keep the two
together.

```sh
HOMES=0
bash -euo pipefail -s "$HOMES" <<'EOF'
if [ "$1" = 1 ]; then PROFILE="--profile cli"; else PROFILE=""; fi
if [ "$1" = 1 ]; then
  AFTER=after-v0.2.0.tar.gz
  if [ -e "$AFTER" ]; then echo "$AFTER already exists: move it away first" >&2; exit 1; fi
  docker compose exec -T taskto taskto backup - > "$AFTER.partial" </dev/null
  gzip -t "$AFTER.partial"
  mv -n "$AFTER.partial" "$AFTER"
  test ! -e "$AFTER.partial"
  gzip -t "$AFTER"
fi
docker compose $PROFILE down </dev/null
git checkout v0.1.0
docker volume rm taskto_data </dev/null
docker compose $PROFILE build </dev/null
docker compose run --rm -T taskto restore - < before-v0.2.0.tar.gz
if [ "$1" = 1 ]; then
  KEPT="taskto_cli-homes_kept_$(date +%Y%m%d%H%M%S)"
  docker run --rm </dev/null -v taskto_cli-homes:/from -v "$KEPT":/to alpine cp -a /from/. /to/
  docker run --rm </dev/null -v taskto_cli-homes:/homes alpine find /homes -mindepth 1 -maxdepth 1 -exec rm -rf {} +
  echo "the upgraded worker's volume is kept in $KEPT; its server's backup is $AFTER"
fi
docker compose $PROFILE up -d </dev/null
EOF
```

`HOMES=1` is for container mode only. Upgrading the rolled-back data again doesn't bring the kept
volume back: that data gets new account identities and a new installation, which the kept homes
don't have ([Upgrading to account homes](#upgrading-to-account-homes)). The kept volume goes back
only with the upgraded server's own backup, `after-v0.2.0.tar.gz`, the one file the script took
right before the rollback. In local mode,
leave the restored `<data>/cli` as it is, with `HOMES=0`: the backup from before the upgrade
holds it as the older version left it, matched to its database, so people keep their CLI
sign-ins and files from then.

The base images are pinned by digest in the `Dockerfile`, so rebuilding a version uses the
same bases; their security updates come with new versions.

The agent runtime's database follows the same rule: it is in the same backup, and restored
with it.

## Automatic updates

A server from [deploy/INSTALL.md](../deploy/INSTALL.md) keeps itself on the latest release.
`taskto-update` (`deploy/taskto-update.sh`) is a program of the host, not of the server: a
systemd timer runs it every night (at `TASKTO_UPDATE_AT`, UTC, spread by up to half an hour,
and when the VM was off at that time, at the next start). It uses what the install already
has (bash, curl, jq, `docker compose`, `flock`), and nothing gives the server container the
Docker socket. It asks GitHub's public API what is newest, so it needs no token.

It does the safe common case, and nothing else: when it can't be certain, it refuses, says
so in its status and the journal, and leaves the server as it was.

**What is "latest".** `TASKTO_UPDATE_CHANNEL` in `/etc/taskto/install.env`:

- `release` (the default): the newest GitHub Release named `vMAJOR.MINOR.PATCH`, not a draft
  or a pre-release, whose three images are published. A release whose images aren't there yet
  isn't available: the next run looks again. How to cut one: [releasing.md](releasing.md).
- `main`: the newest commit on `main` whose CI passed, that descends from the one installed,
  and whose images are published (after a burst of merges the newest commit has a full CI run and most commits in between have no green run and are passed over; an older run that checked `main` before the next merge can still finish and pass, so the updater takes the newest commit whose CI passed). **`main` ignores releases and the `manual-upgrade: true` marker**:
  it takes every merge that passed CI, with no gate and nobody deciding, so a change that
  needs a person (a new required setting, a step on the host) reaches the server as it is merged. It is for a server you use to try what is about to be released, not for
  one that people depend on; the checks and the way back below are the same.
- `off`: nothing runs by itself.

`TASKTO_UPDATE_REPO` (default `taskto-ai/taskto`) is the repository it reads, for a fork.
A version is exactly `vMAJOR.MINOR.PATCH`, with no leading zeros, no pre-release suffix and no
build metadata; anything else isn't a release to it, and `--to` refuses it. Versions compare
as decimal strings, by length and then by digits, so `v1.10.0` is newer than `v1.9.0`. It
never downgrades and never "updates" to the version it is on.

**What it leaves to a person.** Each of these ends the run as `skipped` or `blocked` with the
reason in the status; none changes anything.

- *A hold.* While `/etc/taskto/update.hold` exists, no automatic run updates. Make it with
  `touch`, remove it to go on.
- *A release that needs a person.* A release whose notes have the line `manual-upgrade: true`
  isn't installed, nor is any later release while this install is older than it. The updater
  reads every page of the releases down to the installed version, and if a page can't be
  read it does nothing (it fails closed). Follow the notes, then `taskto-update --to vX.Y.Z`.
- *A version that changes the worker's firewall.* If the new version's
  `deploy/worker-firewall.sh` differs from the installed one, the updater skips it ("the
  worker firewall changed: update by hand") and never restarts the firewall's unit itself.
  Install the new script and apply it as step 8 of the runbook does, then `taskto-update --to`.
  The firewall's rules must also be in place, in every run before the update and after it;
  if they aren't, the update isn't made.
- *An update that was interrupted.* A run that is stopped half way (a crash, a reboot, a kill)
  leaves `/var/lib/taskto-update/transaction`, written before the first change. While it
  exists, nothing runs (not even `--to`; the status says `interrupted`, with the phase, the
  backup and where the old files are): the files may be on either version. Look at it, put it
  right with [Upgrade and rollback](#upgrade-and-rollback) and the `previous/` files and the
  backup it names, then run `taskto-update --clear-block`.
- *A server that isn't the version on record.* If `/healthz` answers as another version than
  `/srv/taskto/.env` says, or doesn't answer, the run reports it and does nothing (for another
  version it also writes the `blocked` file, which stays until `taskto-update --clear-block`
  removes it).
- *An update that failed after the new server started, or whose way back failed.* See
  [When an update fails](#when-an-update-fails): the stack is stopped (or left as it is),
  and nothing runs again until a person has restored the backup and cleared it.

**Looking without installing.** `taskto-update --check` chooses the version a run would install,
on the same channel and with the same rules (on `release` the newest release whose images are
published, and whether it, or a release it passes, says `manual-upgrade: true`; on `main` the
newest green descendant whose images are published), and does nothing else: it pulls no image
(it asks the registry only whether the images are there), changes nothing on the install, writes
no run's status and sends no notification. It publishes what it found as `available` (the
version, its commit, when it was published (on `main`, when the commit became main's, not when
it was written), and whether a person must install it, with the
repository the updater reads, `TASKTO_UPDATE_REPO`, for the link to the notes) and when it
looked. `taskto-update-check.timer` runs it every six hours, and every run refreshes it too. It
never waits for a run, nor keeps one from starting: while a run holds the lock, it records what
it found and the run publishes it when it ends. What it found holds only while the install is on
the version it was found from, and when it can't tell (GitHub's API didn't answer) what it found
before stays.

`taskto-update --dry-run` chooses and checks and changes nothing on the install (it does pull
the images, to check them, and logs in to a private registry for that, with a Docker config of
its own that is removed after, so the operator's isn't changed; it makes no backup directory);
`taskto-update --to VERSION` (a release tag or a full commit SHA) installs that version,
whatever the hold, the channel and the manual-upgrade marker say, but never an older one, and
never over an interrupted or stopped update.

**One run**, with a lock so two never overlap:

1. *Resolve and check, before touching anything.* The tag becomes one commit SHA, through the
   API, and every file of the new version (its `compose.yaml`, `deploy/Caddyfile`, the
   firewall script and `deploy/safety-check.sh`) is fetched at that SHA, never by a tag or a
   branch. It then checks, and refuses with nothing changed if any of this fails:
   - the Compose inputs are the plain ones: `compose.yaml`, and `compose.override.yaml` when
     it exists, and no other Compose file in `/srv/taskto` (`compose.yml`, `compose.override.yml`,
     `docker-compose.yml`, `docker-compose.yaml`, `docker-compose.override.yml`,
     `docker-compose.override.yaml`) and no `COMPOSE_FILE` in `.env` or the environment,
     since Compose would read those as well. An install with any is refused, and updated by
     hand. Every Compose call of the updater (the check of the new settings, `create`, `start`,
     `stop` and the way back) is given the same explicit `--project-name`, `--env-file` and one
     `-f` list, so what starts is what was checked;
   - the images the running containers use are on this machine, by their ids (what the
     running server, worker and, if it runs, the nightly backup have, not what a tag points
     at now); they are kept under `taskto-update-rollback:<image>` tags before the update
     changes anything, so that a moved version tag or a plain `docker image prune` (dangling
     images) can't take them. They do **not** protect the images from `docker image prune -a`
     or `docker system prune -a`: an image no container uses is removed whatever its tags. So
     don't prune images while an update is blocked (the way back, and a person's rollback,
     need them), and not before you have decided not to roll back;
   - the data volume is mounted at `/data` as the running server has it (never a name
     assumed): the same Docker volume, the same `volume.subpath` and the same read-only
     setting, in this install's Compose settings and in the new ones, for the server and for
     every service of taskto's, the backup services too, which are rendered with their
     profiles on even when they are off. A candidate that mounts the data differently is
     refused. So is one with an anonymous volume;
   - every named volume the new settings use exists already, or is one the release adds: its own
     `compose.yaml` mounts it, it is a plain local volume (not external, no driver options), and
     this install's present settings don't use it. The run's log names it, and `docker compose
     create` makes it, empty, at the switch, after the backup; a rollback leaves it. Any other
     missing volume is refused: one that only `compose.override.yaml` adds or renames (make it
     first), and one this install already uses, whose data is gone;
   - the new settings, rendered with this install's `.env` and `compose.override.yaml`, run
     only the images it checks (an override that swaps in another image, or an older one of
     taskto's, is refused); all three images are pulled by tag and refused unless their
     `org.opencontainers.image.revision` label is that SHA, and their ids are recorded (the
     switch checks, right before it starts anything, that the tags still have them); every
     other image of the enabled services (Caddy's, pinned by digest) is pulled too, since the
     switch pulls nothing;
   - the safety rules hold in those settings, **before anything is started**:
     `deploy/safety-check.sh --static` checks the rendered new settings with the same rules as
     runbook step 12 does on the running containers (the server's user is 65532, no
     privileged container, `cap_drop: ALL`, `no-new-privileges`, no capability added to the
     server and only the worker's four to the worker, no development switch or secret in
     either environment, CLI workers in container mode, the worker with none of the server's
     data, no host path or Docker socket, and on its own network, the firewall's bridge; and
     the two ways to get mounts without naming them: no service with `volumes_from`, and no
     config or secret mounted into the worker; the user rule is the running check's, exactly
     `65532:65532`). The rule about the updater's own files (the server may see only its
     public directory, read-only, and can't write that) is about where a path leads, not how it
     is spelled: every host path the server would mount, whether a bind mount, a named volume's
     `device` or a file a config or a secret is made from, is resolved first (symbolic links
     followed, `.` and `..` worked out), and the options of a volume that exists already, or is
     external, are read from Docker (`docker volume inspect`), since a volume keeps the options
     it was made with whatever the Compose file says. The running check does the same, so what
     is refused before the new server starts is what would be refused after;
   - the public address answers as the current version before anything changes (Caddy's HTTPS
     address from this machine, or in `traefik` mode the LAN port and `https://<domain>/healthz`
     as a visitor reaches it): a broken proxy isn't the update's to fix;
   - the disk, the worker's firewall (its unit and rules), and `docker compose config` with the
     new file; a setting the new file needs that isn't there stops it here, and the status
     says which.
2. *Back up* into `/var/backups/taskto/before-update-from-<old>-to-<new>-<time>.tar.gz`
   (root only, mode 600; it holds `server.key`). Then it writes the record,
   `/var/lib/taskto-update/transaction` (old and new version and commit, phase, backup,
   volume, where the old files are kept), which stays until the run ends in a success or a
   revert, and after a stop until a person clears it.
3. *Switch*: the old files are kept in `/var/lib/taskto-update/previous/`, the new ones and
   `TASKTO_VERSION` (in `/srv/taskto/.env` and `/etc/taskto/install.env`) put in, the tags
   checked once more, and then, since a tag can move at any moment before the containers
   exist: `docker compose create` (the containers are made, nothing runs), a check that
   **each container was made from the image id that was verified** for its service (a
   container made from another image is removed, and the old version is put back), and only
   then `docker compose start`. When `deploy/Caddyfile` changed, with the HTTPS profile on,
   Caddy is recreated too, since it reads the file once. The way back is made and checked the
   same way, against the ids the old containers had.
4. *Check the server*: `/healthz` is `ok` at the new version with its agent runtime ready (or off, if an operator turned it off)
   (and so is the proxy: `https://<domain>/healthz`, from this host), the services run, the
   firewall's rules are in, and `deploy/safety-check.sh`, the very script runbook step 12
   runs, holds in the running containers (what the static check can't see: a setuid program
   in the worker's image, the network Docker made).
5. *After a success*, and only then, the updater's own older backups are pruned: the newest
   three by the time in their names (regular files with the updater's name only, never this
   run's), and nothing else in that directory, nor the nightly backups. It also tries to remove
   older version tags it recorded from its own successful image pulls, keeping the running and
   previous versions and their rollback images. Images from older updater versions, failed runs,
   dry runs, changed tags, and images Docker refuses to remove can remain. It logs each removal;
   it never prunes all unused images. No image cleanup runs on a blocked or failed update.

**What operators see.** Server admin → Server health → Updates and backups shows the operators (the admins of the workspace the
server's setup made, who run it; an admin of a workspace someone made later doesn't see it)
the version the server runs, the version on record in `.env`, the updater's channel and hold,
its last run and last change (the result, when, the versions, a reason, whether it made a
backup), and, while the install waits for a person, what to do: a stopped or interrupted
update (`taskto-update --clear-block`, once the install is put right) or a release that needs
steps by hand (`taskto-update --to VERSION`). When the updater has found a newer version
(`taskto-update --check`, above), the page says **Update available: <version> (published
<date>)**, next to Update now, with a link to what it brings, which the server builds from the
updater's repository and the versions only: the release's page on GitHub on the `release`
channel, or the comparison of the version on record with the new commit on `main`. A version
that needs a person is badged so, with the `taskto-update --to` command that installs it once its
notes are followed; with nothing newer it says the server is up to date, and when the updater
last looked. The same is at
[`GET /api/workspaces/{workspace}/updates`](api.md). The server gets it without gaining any
power over the host (the one thing it can do is [ask for a run](#update-now)): on every run (and each night a stop is still waiting) the updater writes
a copy of its status, made for this, to `/var/lib/taskto-update/public/status.json`
(`needs_person` in it is what the page's alert is made of), and `compose.yaml` mounts that one
directory into the server, **read-only**, at `/update-status` (`TASKTO_UPDATE_STATUS_DIR`).

The copy is **structured, never prose**: results and reasons are words of a closed list
(`reason_code` in the updater), versions are checked to be versions, and a backup is only
"made". It has no backup path, registry host, volume name or path of the updater's record, no
image digests, and nothing from the updater's own state (the transaction, the old files, the
address a notification goes to); those stay in the host's journal (`journalctl -u
taskto-update`) and in `/var/lib/taskto-update/status.json`, which the server can't see. The
server checks every word again when it reads. The server can't write there, run the updater,
or reach Docker, and `deploy/safety-check.sh` fails an install whose server can see anything
else of `/var/lib/taskto-update`, or can write there, by whatever path or link.

The directory is the updater's alone. If you move it (`TASKTO_UPDATE_PUBLIC` in `/etc/taskto/install.env`, which every run of the
updater reads, by hand or by the timer, with `TASKTO_UPDATE_STATUS_SOURCE` in `.env` set to
the same path), it may be anywhere, but the
updater writes there only if the directory is **owned by root, with every directory above it
owned by root and not writable by its group or others** (a symbolic link on the way must be
root's too, and where it leads is checked the same way); otherwise it logs why and publishes
nothing, and the update itself goes on. The file is made by a new temporary file the updater
creates in that directory (`mktemp`, never a name it could be guessed) and moved into place, so
nothing the server could plant is ever written through, and the safety check refuses a server
that mounts that directory (or one above or inside it) writable, however it is reached. Docker
makes the directory on its own if it isn't there yet (root's, readable by the server). On a
machine that isn't a host install (a try-out with `docker compose up`), point
`TASKTO_UPDATE_STATUS_SOURCE` at any directory you can mount; with no status in it the page
shows only the server's version, as it does when the server wasn't told a directory at all. A
status older than three days is called stale: the updater writes it on every run, so its timer
isn't running.

**The updater of an existing host must be reinstalled once.** The updater is a script of the
host (`/usr/local/sbin/taskto-update`), and the timer runs the copy that is there: updating the
server, by hand or by an older updater, doesn't update it. A host whose updater predates the
status never writes one, so the page has nothing to show, and says "the updater on this host is
too old to report" (a server that is a release, with the status directory set up, and no status
in it). So the first release that has this status needs one more step on every host that was
set up before it: **runbook step 16, run again** (its Run and its Check, from a checkout of that
release), which puts the release's `taskto-update`, its service and timer on the host, makes
the public directory and ends with `taskto-update --publish-status` on the host, which writes
the first copy at once, without checking for an update, instead of at the next night's run. On
the `main` channel, whose servers run a commit and not a tag, do the same from a checkout of
the commit the host runs (`TASKTO_VERSION` in `/srv/taskto/.env`) or a newer one, with
`TASKTO_VERSION` in `~/.config/taskto-install.env` set to it for the step: a `main` host that
isn't reinstalled keeps its old updater, however far it updates the server.

The same goes for the release that added `taskto-update --check` and its timer: until step 16 is
run again from it (or a newer version), the host has no check timer and its updater publishes no
`available`, so the page shows no available update, only what the last run did.

### Update now

Server admin → Server health → Updates and backups has an **Update now** button for the operators. It asks the host's updater to
do what its nightly run would do, now: install the newest version of its configured channel,
with the same checks, the backup and the way back. It is a request, and **the request carries
nothing**: no version, no repository, no flag. A compromised server can ask for an update to
what the channel already offers, and nothing else, and every gate of the nightly run holds for it:

- a hold (`/etc/taskto/update.hold`), a release whose notes say `manual-upgrade: true` (and every
  later one), a worker firewall that changed, an update that was stopped or interrupted, a server
  that isn't the version on record, and the channel off, each end the run as `skipped`, `blocked`
  or `interrupted`, with the reason in the status, and the page says why and that
  `taskto-update --to VERSION` on the host is how to install anyway, once it is dealt with;
- with `TASKTO_UPDATE_CHANNEL=off` the button is unavailable, and the path unit below is off.

How it goes, and what keeps the server from gaining power over the host:

1. The server writes **one small file**, `update-now`, into a directory of its own,
   `/var/lib/taskto-update/request` (`TASKTO_UPDATE_REQUEST_DIR` in the server; `compose.yaml`
   mounts `${TASKTO_UPDATE_REQUEST_SOURCE}` at `/update-request`, read-write). It is made by a
   temporary file in that directory and a hard link, so it appears whole or not at all, and a
   second one can't replace it: one request waits at a time, and none is taken while a run is
   changing the install. Its content is a time and a random nonce, no secret. The request is an
   [audit event](audit.md) (`server_update_requested`), committed before the file is made visible
   to the host (it is written under another name first), so no update happens without its record.
   This event records the operator's intent, not delivery or installation. If publication fails
   after the commit, the API reports an error and the intent remains in the audit log; a crash
   in that window can also leave only the intent. Hidden temporary files are never replayed on
   restart. The operator can retry; the host's status reports whether a request actually ran.
2. `taskto-update-request.path` (a systemd path unit) starts `taskto-update-request.service`
   when that file exists, which runs `taskto-update --requested`. Under the updater's lock it
   **renames the file out of the directory first** (so nothing the server can change there is
   read or followed), looks at what it is, and removes it, so it can't start again by itself. A
   request that isn't a regular file of at most 512 bytes (a link, a directory, a fifo, a large
   file) is removed and ignored, and so is one whose whole content isn't the one fixed line the
   server writes (a time and a nonce). The content is only ever matched against that pattern; it is
   never used as an argument. Then it is the nightly run.
3. The host ignores a request within ten minutes of the last requested run, and the same request
   twice (the page says so); a request that comes while the nightly run is going waits for it.
4. The status copy the server reads has what the page needs: whether this host can take a
   request (`requests.supported`: the directory is in place and the path unit is on), whether a
   run is going on (`running`), which runs were requested, and what became of the last request
   (`requests.last`, which also covers one turned away before it ran). While it runs the server
   restarts, and the page keeps asking and shows the result once it answers again.

The request directory is **the one place of the updater's the server may write.**
`deploy/safety-check.sh` fails an install where the server mounts it in any other way, any other
path of the updater's, or where any service but the server (the CLI worker above all) mounts it or
a directory that holds it or is inside it, however the path is spelled. The updater reads it only
if it is a real directory (never a link), owned by the server's uid (65532), on the same
filesystem as the updater's state, and under directories only root can write. A host that doesn't
have it (installed before the button) keeps working: the button says the host can't take a
request yet, and **runbook step 16, run again**, installs the path unit and makes the directory.
Docker makes a missing source directory itself, as root's, which the server can't write, so
the host reports it as not in place.

### Capacity report

Server admin can show a few figures of the host that the server's container cannot see: how many
update archives the updater keeps and their size, how much room the filesystem of that directory
has, and the size of Docker's images. The server cannot measure them (it has no view of the host's
backup directory and no Docker socket), so a small **collector on the host** measures them and
writes numbers to a file the server reads. It is optional: without it those figures say they are
not measured.

- `deploy/taskto-capacity.sh` (`/usr/local/sbin/taskto-capacity`) is started by
  `taskto-capacity.timer` every 15 minutes, as root, on the host. It writes
  `/var/lib/taskto-capacity/report/report.json` (`TASKTO_CAPACITY_REPORT` in
  `/etc/taskto/install.env` moves the directory, with `TASKTO_CAPACITY_REPORT_SOURCE` in `.env`
  set to the same path), in one step, from a temporary file, so the server sees the old report or
  the new one. It first checks the directory, every directory above it and every link on the way
  (root's, and nobody else's to write), and makes no directory and changes no permission before
  that has passed: a path it refuses is left exactly as it was and the unit fails.
- `compose.yaml` mounts that directory into the server **read-only** at `/capacity-report`. It is a
  directory of its own, apart from the updater's `public` and `request` directories. The server
  never runs the collector, the updater or Docker, and `deploy/safety-check.sh` fails an install
  where the server mounts the directory any other way (writable, a directory above it or inside
  it), where what the server has at `/capacity-report` isn't exactly that directory, read-only,
  where another service mounts it, or where it is, holds or is inside the updater's directories.
- The report has the number and logical size of the updater's own archives (and of partial files an
  interrupted backup left), the total and available bytes of the filesystem they are on, a time,
  and the size `docker system df` gives for all images. It has no name, path or image name. An
  archive's logical size is not the disk it takes or what removing it would free, and Docker's size
  counts every image of the host, shared layers once: neither is advice to remove anything, and the
  collector removes nothing. The archive filesystem may not be the data filesystem, so its
  figures are not compared with that one's.
- Server admin → Capacity shows the report's time, the archives as a count and their logical size,
  the archive filesystem's total and available space with its own warning at 10% available, and the
  images as one figure. The server calls a report **stale** when it is more than an hour old (it shows
  the figures marked old, with their time, and raises no warning from them), **invalid** when it breaks
  the format, is not root's or is not a regular file, and **missing** when there is none; it never shows
  an old value as current. The format and every rule the reader
  keeps are in [capacity-report.md](capacity-report.md).

Install or update it with **runbook step 16, run again** (its "The capacity report" part): a host
set up before this release has no collector, and the server shows nothing from it until it is
installed. The step needs no Docker socket in the server; the only new thing in the server's
environment is `TASKTO_CAPACITY_REPORT_DIR`, which `compose.yaml` sets to the read-only mount.

### Restore drill report

Server admin → Capacity shows, in its Recovery panel, when a restore of the backup was last proven and
how long it took. The server cannot do that itself (it has no Docker and no access to the backup
repository), so the **host** runs the drill (runbook step 17) and leaves one small file of numbers,
`drill.json`, in `/var/lib/taskto-restore-drill/report` (`TASKTO_RESTORE_DRILL_REPORT` in
`/etc/taskto/install.env` moves the directory, with `TASKTO_RESTORE_DRILL_SOURCE` in `.env` set to the
same path). `compose.yaml` mounts that directory into the server **read-only** at `/restore-drill`
(`TASKTO_RESTORE_DRILL_DIR`), in a directory of its own, apart from the updater's and the capacity
report's. The server never runs the drill, Docker or restic; `deploy/safety-check.sh` fails an
install where the server mounts it any other way, where another service mounts it, or where it is,
holds or is inside the updater's or the capacity report's directory. A host that has never run a drill
has no such directory: the mount asks for it explicitly (`create_host_path`), so Docker makes it as
root's, mode 755, and the server starts; the drill later writes into it as root. The same holds for the
capacity report's directory. The format, the states (current,
stale after 45 days, missing, invalid, unavailable) and every rule of the reader are in
[restore-drill-report.md](restore-drill-report.md). The drill is optional: without it the panel says
no drill was recorded.

The drill is `/usr/local/sbin/taskto-restore-drill` (`deploy/taskto-restore-drill.sh`, installed by
runbook step 17), run as root on the host. It fetches the latest snapshot into a staging directory of
its own (`TASKTO_RESTORE_DRILL_WORK` in `/etc/taskto/install.env`, default
`/var/lib/taskto-restore-drill/work`, root's, mode 700, emptied at the end), restores it into a scratch
volume with `taskto restore -verify -require-sealed` in a container with no network, starts a server on
the copy (no network, no agent runtime, no variable but `TASKTO_AGENT=false`), checks that it is healthy
and has an owner, and removes everything it made, named `taskto-restore-drill-<run>` and labelled
`ai.taskto.restore-drill`; a run that was killed leaves such things behind, and the next run removes
those, and only those. It never mounts the report directory into a container: it writes `drill.json`
itself afterwards, in the way the capacity collector writes `report.json`, and refuses to run when the
report or staging directory, or one above it, isn't root's or can be written by others. It exits 0 only
for a drill that passed. It needs the disk of the archive and of one more copy of the data.

Run it by hand with `sudo taskto-restore-drill`, and turn on the monthly run (the first of the month at
about 03:30, with up to an hour's delay; the server calls a report old after 45 days) with:

```sh
sudo systemctl enable --now taskto-restore-drill.timer
```

`systemctl list-timers taskto-restore-drill.timer` shows the next run and `journalctl -u
taskto-restore-drill` its lines. `sudo systemctl disable --now taskto-restore-drill.timer` turns it off.

## When an update fails

What happens depends on one fact: did the **new server start**? A new server may have run
migrations, and an older one can't read what a newer one wrote.

- **Before it started** (a failed pull or check, the static safety check, `docker compose up`
  failing before the server's container ran): nothing of the data was touched. The updater puts
  the old files, `.env` and images back (the images by the ids the running containers had),
  starts the old version, checks it with its own safety script, records the release as failed
  (so it isn't tried again every night), and reports `rolled-back`. If putting the old version
  back fails too, it stops as below, with `rollback-failed`.
- **After it started** (the server isn't healthy, a safety rule or the proxy check fails on
  the running containers, or `start` fails once the server has run): the updater **turns off
  the restart policies** of the project's containers (`docker update --restart=no`, so that a
  reboot or a restart of Docker can't start the new version on the data it may have changed),
  **stops the stack** (`docker compose stop`, never `down`, never removing a volume) and
  checks that nothing is running, keeps the pre-update backup, writes the `blocked` marker and
  keeps the transaction record, and reports `stopped` loudly: the status, the journal and the
  notification say which backup to restore, and in which data volume (the one recorded in the
  transaction, never a name assumed). If it can't confirm that nothing runs, the result is
  `stop-failed`, not `stopped`, and says to stop the stack by hand now; the record keeps that
  phase, so each blocked night repeats the instruction until you clear the stop. If the
  restart policies couldn't be turned off (or the containers couldn't be listed to do it), the
  report says so, and never that they are off. The containers' restart
  policies stay off until they are made again: the Rollback's steps remove the containers and
  step 9 makes them again, with the Compose file's policies. It does
  **not** restore data, empty or copy a volume, or put anything back: it can't know what the
  new version did to the data. A person does, by hand: restore the backup named in the report
  with [Upgrade and rollback](#upgrade-and-rollback) (and
  [Rollback](../deploy/INSTALL.md#rollback) in the runbook), start the old version, check it
  and run `taskto-update --clear-block`.

A release that was put back (`rolled-back`) is recorded as failed, durably (a file of its own,
flushed and moved into place), **before** the transaction record is removed. If it can't be
recorded (`/var/lib/taskto-update` isn't writable), the record stays, the result is
`rolled-back` with exit status 2, and the next runs are blocked, so the release can't be tried
again unseen: make the directory writable and run `taskto-update --clear-block`, which records
the release first and refuses while it can't.

While `/var/lib/taskto-update/transaction` exists nothing runs again, not even `--to`; every
run says it is blocked (and notifies, below). It is the record that blocks: if the `blocked`
marker can't be written, the record alone still does. `taskto-update --clear-block` removes
both, and only if the server is healthy and answers as the version in `/srv/taskto/.env`
(which is also the version in `/etc/taskto/install.env`), the worker's firewall rules are in,
and the safety rules hold in the running containers (the updater fetches the rules of the
version that runs, at its commit, and runs them as it does after an update; it refuses, and
says which, when it can't). The release that was being installed is then recorded as not to be
tried again by itself (unless it is the version now running, because a person finished the
update by hand). Or remove `/var/lib/taskto-update/transaction` and
`/var/lib/taskto-update/blocked`, and the checks are yours.

**Alerts.** The unit fails (`systemctl status taskto-update`), and the status and the journal
say why. For a message somewhere you will see, put one URL in
`/etc/taskto/update-notify-url` (optional; root only, mode 600, since a webhook address is a
secret; `install -m 600 /dev/null /etc/taskto/update-notify-url` and write the address into it).
On every outcome but `up-to-date`, `skipped` and a dry run (so also `updated`, `failed`,
`rolled-back`, `stopped`, `stop-failed`, `rollback-failed`, `interrupted` and every `blocked`
night after a stop) the updater POSTs a small JSON body to it:

```json
{"result":"stopped","from":"v0.2.0","to":"v0.3.0","reason":"…","backup":"/var/backups/taskto/…tar.gz","text":"taskto-update: stopped, v0.2.0 to v0.3.0: … (backup: …)"}
```

`text` is the same in a sentence, which Slack-compatible webhooks (Slack, Mattermost,
Rocket.Chat, Discord's `/slack` address) show as the message. [ntfy](https://ntfy.sh) takes
the body as the message (it shows the JSON; put its topic in the address). Anything that
accepts a JSON POST works, and `result`, `from`, `to`, `reason` and `backup` are the generic
format. An `https://` address is the one to use: the address, which may hold a secret, and the
message are sent as they are, so an `http://` one (accepted, for a receiver on a network you
trust) sends them in the clear. The address is read from the file and given to `curl` on its
standard input, never in a command line (`ps` can't show it), and never logged; a notification has a short timeout
(5 s to connect, 10 s in all), is best effort, and never changes the outcome: a webhook that is
down only leaves "the notification wasn't delivered" in the journal.

**Where to look.** `/var/lib/taskto-update/status.json` has the last run: when, `result`
(`updated`, `up-to-date`, `skipped`, `failed`, `rolled-back`, `stopped`, `stop-failed`,
`rollback-failed`, `blocked`, `interrupted` or `cleared`), `from`, `to`, the commit (`sha`), the `reason`, the `backup` file, the
images' `digests`, and `last_change`, the last run that changed or tried to change anything.
Each run's one-line summary is in the journal: `journalctl -u taskto-update`. The unit fails
(and `systemctl status taskto-update` shows it) when a run failed, rolled back, stopped, or is
blocked. Admins don't see it in the web app yet; the server doesn't read the host's files.
Point monitoring at `/healthz`, which reports the version, and at the unit. `/healthz/ready` is for a proxy that
should wait for the start-up work to finish; the updater doesn't use it.

**By hand.** `taskto-update --to` is the same steps for a version you choose. To go back to an
older version yourself, follow [Upgrade and rollback](#upgrade-and-rollback) with the backup
in `/var/backups/taskto`, and `touch /etc/taskto/update.hold` first, or the next night's run
takes the newer release again. An install whose version has no updater (or no
`deploy/safety-check.sh`) can't be updated by the updater: update it by hand once
([deploy/INSTALL.md](../deploy/INSTALL.md#updates), "By hand").

The updater is a file on the host, put there by step 16 of the runbook from the version that
was installed then. A later version's fixes to it arrive when you run that step again.

## Locked out

If you cannot sign in and neither email reset, another workspace admin, nor a sign-in provider is available, a person authorized to administer the server host can issue a password reset link. Host access grants authority to reset any enabled account, including accounts in multiple workspaces. Treat the link as a password: anyone holding it can use it. It expires after 24 hours and works once; issuing another link invalidates the previous one.

Stop the server first and wait for it to exit. The command takes the same data directory lock and refuses to run while the server holds it. For the Compose installation, from the installation directory:

```sh
docker compose stop taskto
docker compose run --rm --no-deps -T taskto password-reset -url https://taskto.example.com person@example.com
docker compose up -d taskto
```

Use the actual browser origin and account email. Outside Compose, stop the server and run `taskto password-reset -data-dir /path/to/data -url https://taskto.example.com person@example.com` as the server's user, then start the server again. If the server uses a config file, add `-config /path/to/config`. Open the printed link privately after the server has restarted. Password sign-in must be enabled for the link to work.

If the page says that the server signs people in only at another address, open that address, or see [the addresses people sign in at](#the-addresses-people-sign-in-at): a tunnel to `localhost` always works for signing in with a password.

Resetting the password does not remove two-factor authentication. If enabled, enter an authenticator code or an unused recovery code after resetting the password. Recovery when both the authenticator and recovery codes are lost is not covered by this procedure.

When no account is an admin of a workspace any more (for instance after a restore whose [removals log](#the-removals-log) removed the last one), the same host access gives one back: stop the server as above and run `taskto grant-admin -workspace ID EMAIL` (in Compose, `docker compose run --rm --no-deps -T taskto grant-admin -workspace 1 person@example.com`). It makes that existing, enabled account an admin of the workspace, adding it as a member if needed, and records `admin_granted_by_host` in that workspace's audit log. An admin of the server's first workspace is its operator.
