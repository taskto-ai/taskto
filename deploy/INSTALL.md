# Installing taskto.ai on a fresh Ubuntu VM, step by step

This is a runbook for an agent, or a person, installing one taskto.ai server on a fresh
Ubuntu VM over SSH, from the published images. The examples use **https://tasks.example.com**;
everything specific comes from the inputs below. The general self-host guide, with the
reasons behind each setting, is [docs/install.md](../docs/install.md). This file doesn't
repeat it; it links to it.

**Already running a proxy on this host?** Start with [the same-host guide](same-host.md).
It uses only the steps that leave your panel, Docker installation and public listeners in place.

How to follow it:

- Run the steps in order. Each step has a **Run** block and a **Check** block. Go on only
  when the check prints `OK`. When a check fails, stop and report what it printed.
- Every step can be run again safely. To resume, start at the first step whose check fails.
- Blocks run **on your machine**, in a checkout of this repository. Paste each one whole, into bash or
  zsh (the default on a Mac), with no shell setting to change. The ones that act on
  the VM pipe a script through `vm`, which runs it as root over SSH (defined in step 0).
  Each block starts with `. ~/.config/taskto-install.env`, so it works in a fresh shell.
- Inside a `vm` script, give `</dev/null` to any command that could read its input
  (`docker compose exec`, `docker run`): the script itself is that input, and the command
  would swallow the rest of it.
- Never print a secret: the setup token, the admin password, the backup repository's
  address and password and, with a private registry, its pull token stay in files. Don't
  `cat` them, don't echo them, don't paste them in an issue, a chat or a log.
- Don't set `TASKTO_INSECURE_COOKIES` or `TASKTO_UNSAFE_PRIVILEGED_AGENTS`, or put the CLI
  workers in `local` or `local-unsafe` mode, anywhere. They are for development
  ([agent-safety.md](../docs/agent-safety.md)), and steps 6 and 12 fail if one is set.

There are three network layouts. Choose one with `TASKTO_MODE`:

| `TASKTO_MODE` | When | TLS | The server listens on |
|---|---|---|---|
| `caddy` | The VM has its own public IP, with ports 80 and 443 open to it | The bundled Caddy, with a Let's Encrypt certificate | `127.0.0.1:8080`, and Caddy on `:80` and `:443` |
| `traefik` | A Traefik on another machine forwards the domain to the VM | Traefik | `127.0.0.1:8080`, and `<TASKTO_LAN_IP>:80` in plain HTTP, open to Traefik's address only |
| `local-proxy` | [An existing proxy on this host](same-host.md) | The existing proxy | `127.0.0.1:8080` by default (set `TASKTO_PORT` to change it) and an internal Docker network |

## Inputs

Get the values from whoever asked for the install and whoever brought up the VM. Nothing
here is a secret. The published images are public, so no token is needed to pull them.

| Variable | Example | What |
|---|---|---|
| `TASKTO_SSH` | `deploy@203.0.113.10` | How you SSH to the VM. That user needs passwordless `sudo`. |
| `TASKTO_MODE` | `caddy` | `caddy`, `traefik` or `local-proxy` (above). |
| `TASKTO_DOMAIN` | `tasks.example.com` | The public hostname. |
| `TASKTO_VERSION` | `v0.1.0` or a full 40-character commit SHA | The image tag to install: normally the newest on the [releases page](https://github.com/taskto-ai/taskto/releases). It must be published (see [Images](#images)), and be a commit of this repository. |
| `TASKTO_REGISTRY` | `ghcr.io/taskto-ai` | Where the images are: the registry host and the organisation that publishes them, with no trailing `/`. Change it only for a fork or a private registry. |
| `TASKTO_ADMIN_EMAIL` | `owner@example.com` | The first account, the owner and admin of the first workspace. |
| `TASKTO_ADMIN_NAME` | `Owner` | Their name. |
| `TASKTO_WORKSPACE` | `taskto` | The first workspace's name. |
| `TASKTO_PORT` | `8080` | Loopback port for the host checks. Choose a free one such as `18080` if a panel already uses 8080. |
| `TASKTO_LAN_IP` | `10.0.0.20` | `traefik` only: the VM's private address, the one Traefik forwards to. |
| `TASKTO_PROXY_IP` | `10.0.0.2` | For `local-proxy`, use the [dedicated proxy address or subnet](same-host.md). For `traefik`, use Traefik's address as the VM sees it. Only it may reach the port, and only it is trusted for `X-Forwarded-For`. |
| `TASKTO_CLI_WORKER_MEMORY` | `6g` | The CLI worker's memory cap. The CLIs take 250–400 MB each, and the agent browser 300–500 MB each. |
| `TASKTO_CLI_WORKER_CPUS` | `3` | The CLI worker's CPUs. |
| `TASKTO_BROWSER` | `true` | The agent browser ([agent-browser.md](../docs/agent-browser.md)). |
| `TASKTO_BACKUP_DIR` | `$HOME/.config/taskto-backup` | A directory **on your machine**, mode 700, for the backups (step 15): `repository`, the backup repository's address with its append-only user, `rest:https://<user>:<password>@<backup-host>:8000/<user>/`, from whoever runs the backup host ([docs/install.md](../docs/install.md#backups-the-server-cant-delete)); `password`, the repository's password, which step 15 makes if it isn't there; and, only if the backup host asks for a TLS client certificate, `client.pem`, that certificate and its key in one PEM file, from whoever runs the backup host. All mode 600. `none` only for an install that nobody outside a private network can reach. |
| `TASKTO_BACKUP_AT` | `03:15` | When the nightly backup starts, `HH:MM` in UTC. |
| `TASKTO_BACKUP_EVERY` | empty | Back up this often instead of nightly, counted from `TASKTO_BACKUP_AT`: `1h` for every hour ([docs/install.md](../docs/install.md#every-hour-instead)). Empty: every night. |
| `TASKTO_UPDATE_CHANNEL` | `release` | What the VM updates itself to (step 16, [docs/install.md](../docs/install.md#automatic-updates)): `release`, the newest GitHub Release; `main`, the newest commit whose CI passed; or `off`. |
| `TASKTO_UPDATE_AT` | `04:30` | When the nightly update starts, `HH:MM` in UTC, spread by up to half an hour. Leave an hour or more after the nightly backup. With hourly backups no time is clear of them: an update that stops a running backup only makes it be tried again. |
| `TASKTO_UPDATE_REPO` | `taskto-ai/taskto` | The GitHub repository the updater reads releases from, `OWNER/NAME`. Change it only for a fork. |

The sizes in the table are for a VM of 4 cores and 12 GB. The rest is the server's: its own
process, the agent runtime and, while someone dictates, the speech model (about 1.2 GB). For
another VM, start from these:

| VM | `TASKTO_CLI_WORKER_MEMORY` | `TASKTO_CLI_WORKER_CPUS` |
|---|---|---|
| 6 GB, 2 to 4 cores (the smallest step 2 accepts) | `3g` | `2`, or `1` with 2 cores |
| 8 GB, 4 cores | `4g` | `2` |
| 12 GB, 4 cores | `6g` | `3` |

They are caps, not reservations: half the memory, and at least one core left for the server. With
`3g`, expect a few coding agents or browsers at once, not a whole team's. To change them later,
edit the inputs and run steps 0, 1, 6 and 9 again.

## Images

CI publishes five public images (`.github/workflows/images.yml`,
[docs/install.md](../docs/install.md#prebuilt-images)):
`<registry>/taskto`, `<registry>/taskto-cli-worker`, `<registry>/taskto-terminal`,
`<registry>/taskto-backup` and `<registry>/taskto-oauth-broker`. This install uses the first four;
the last is a separate service that it doesn't need ([docs/oauth-broker.md](../docs/oauth-broker.md)). A
commit on `main` is tagged with its full SHA, a release with its version tag, and a tag is
never pushed twice, so `TASKTO_VERSION` always means the same image. They are amd64 only.
To see what is published, look at the organisation's **Packages** page on GitHub, or at the
Images job of the commit's CI run.

> **A private registry instead.** If you build and push the images to a registry that needs
> a login, set two more inputs in step 0: `TASKTO_REGISTRY_USER`, the user of a **read-only**
> pull token, and `TASKTO_PULL_TOKEN_FILE`, a file on your machine holding that token, mode
> 600. Step 5 then copies the token to the VM, and step 7 logs in with it for each pull.
> With the public images, leave both empty and step 5 only makes sure no token is left.

## Step 0: inputs, on your machine

**Before it**, unless `TASKTO_BACKUP_DIR` is `none`: make that directory (mode 700) and write
the repository's address into its `repository` file (mode 600). The Check below looks for both.

This runbook needs a domain that people reach over HTTPS: it has no mode for a server without
one.

**Run**: fill in the values, then write the file. It holds no secret.

```sh
mkdir -p ~/.config && umask 077 && cat > ~/.config/taskto-install.env <<'EOF'
TASKTO_SSH=deploy@203.0.113.10
TASKTO_MODE=caddy
TASKTO_DOMAIN=tasks.example.com
TASKTO_VERSION=v0.1.0
TASKTO_REGISTRY=ghcr.io/taskto-ai
# Only for a private registry (see Images); empty for the public images:
TASKTO_REGISTRY_USER=
TASKTO_PULL_TOKEN_FILE=
TASKTO_ADMIN_EMAIL=owner@example.com
TASKTO_ADMIN_NAME='The Owner'
TASKTO_WORKSPACE=taskto
TASKTO_PORT=8080
TASKTO_LAN_IP=
TASKTO_PROXY_IP=
TASKTO_CLI_WORKER_MEMORY=6g
TASKTO_CLI_WORKER_CPUS=3
TASKTO_BROWSER=true
# Backups (step 15): the directory with the repository's address and password, or none.
TASKTO_BACKUP_DIR=$HOME/.config/taskto-backup
TASKTO_BACKUP_AT=03:15
TASKTO_BACKUP_EVERY=
# Automatic updates (step 16): release, main or off; and when, in UTC.
TASKTO_UPDATE_CHANNEL=release
TASKTO_UPDATE_AT=04:30
TASKTO_UPDATE_REPO=taskto-ai/taskto

# Runs its standard input as root on the VM, stopping at the first error.
vm() { ssh -o BatchMode=yes -o ConnectTimeout=15 "$TASKTO_SSH" sudo -n bash -euo pipefail -s; }
EOF
```

**Check**: it prints `OK` only when every input is good; otherwise the first problem.

```sh
. ~/.config/taskto-install.env
(
fail() { echo "FAIL: $*"; exit 1; }
for v in TASKTO_SSH TASKTO_MODE TASKTO_DOMAIN TASKTO_VERSION TASKTO_REGISTRY \
  TASKTO_ADMIN_EMAIL TASKTO_ADMIN_NAME TASKTO_WORKSPACE \
  TASKTO_CLI_WORKER_MEMORY TASKTO_CLI_WORKER_CPUS TASKTO_BROWSER; do
  [ -n "$(eval "printf %s \"\${$v:-}\"")" ] || fail "$v is empty"
done
printf '%s\n' "${TASKTO_PORT:-8080}" | grep -Eq '^[1-9][0-9]{0,4}$' && [ "${TASKTO_PORT:-8080}" -le 65535 ] || fail "choose a numeric TASKTO_PORT from 1 to 65535"
case "$TASKTO_MODE" in
  caddy) ;;
  traefik) [ -n "$TASKTO_LAN_IP" ] && [ -n "$TASKTO_PROXY_IP" ] || fail "traefik needs TASKTO_LAN_IP and TASKTO_PROXY_IP" ;;
  local-proxy) [ -n "$TASKTO_PROXY_IP" ] && [ -z "${TASKTO_LAN_IP:-}" ] || fail "local-proxy needs TASKTO_PROXY_IP and an empty TASKTO_LAN_IP" ;;
  *) fail "unknown TASKTO_MODE: $TASKTO_MODE" ;;
esac
printf '%s' "$TASKTO_VERSION" | grep -Eq '^(v[0-9A-Za-z._-]+|[0-9a-f]{40})$' || fail "TASKTO_VERSION isn't a v* tag or a full SHA"
case "$TASKTO_REGISTRY" in
  */) fail "TASKTO_REGISTRY ends with /" ;;
esac
if [ -n "${TASKTO_PULL_TOKEN_FILE:-}${TASKTO_REGISTRY_USER:-}" ]; then
  [ -n "${TASKTO_PULL_TOKEN_FILE:-}" ] && [ -n "${TASKTO_REGISTRY_USER:-}" ] || fail "a private registry needs both TASKTO_REGISTRY_USER and TASKTO_PULL_TOKEN_FILE"
  [ -s "$TASKTO_PULL_TOKEN_FILE" ] || fail "no pull token in $TASKTO_PULL_TOKEN_FILE"
  [ "$(stat -c %a "$TASKTO_PULL_TOKEN_FILE" 2>/dev/null || stat -f %Lp "$TASKTO_PULL_TOKEN_FILE")" = 600 ] || fail "$TASKTO_PULL_TOKEN_FILE isn't mode 600"
fi
git fetch -q --tags origin
git cat-file -e "$TASKTO_VERSION^{commit}" 2>/dev/null || fail "$TASKTO_VERSION isn't a commit of this repository"
git cat-file -e "${TASKTO_VERSION}:compose.yaml" && git cat-file -e "${TASKTO_VERSION}:deploy/Caddyfile" || fail "$TASKTO_VERSION has no compose.yaml or deploy/Caddyfile"
git show "${TASKTO_VERSION}:compose.yaml" | grep -q 'TASKTO_IMAGE_PREFIX' || fail "$TASKTO_VERSION's compose.yaml predates published images"
git cat-file -e "${TASKTO_VERSION}:deploy/worker-firewall.sh" || fail "$TASKTO_VERSION predates the CLI worker's own network"
if [ "$TASKTO_MODE" = local-proxy ]; then
  git show "${TASKTO_VERSION}:deploy/taskto-update.sh" | grep -q local-proxy || fail "this version of the updater lacks local-proxy support"
fi
mode() { stat -c %a "$1" 2>/dev/null || stat -f %Lp "$1"; }
case "${TASKTO_BACKUP_DIR:-}" in
  "") fail "TASKTO_BACKUP_DIR is empty: an install open to the internet has backups (see Inputs)" ;;
  none) echo "WARN: no backups: only for an install nobody outside a private network can reach" ;;
  *)
    [ -d "$TASKTO_BACKUP_DIR" ] && [ "$(mode "$TASKTO_BACKUP_DIR")" = 700 ] || fail "$TASKTO_BACKUP_DIR isn't a directory of mode 700"
    [ -s "$TASKTO_BACKUP_DIR/repository" ] || fail "no repository address in $TASKTO_BACKUP_DIR/repository: write it there first (TASKTO_BACKUP_DIR in the table above)"
    for f in repository password client.pem; do
      [ ! -e "$TASKTO_BACKUP_DIR/$f" ] || [ "$(mode "$TASKTO_BACKUP_DIR/$f")" = 600 ] || fail "$TASKTO_BACKUP_DIR/$f isn't mode 600"
    done
    grep -Eq '^rest:https?://[^/@]+@[^/]+/[^/]+/$' "$TASKTO_BACKUP_DIR/repository" || fail "$TASKTO_BACKUP_DIR/repository isn't rest:https://<user>:<password>@<host>:<port>/<user>/"
    if [ -e "$TASKTO_BACKUP_DIR/client.pem" ]; then
      grep -q -- '-----BEGIN CERTIFICATE-----' "$TASKTO_BACKUP_DIR/client.pem" && grep -Eq -- '-----BEGIN ([A-Z]+ )?PRIVATE KEY-----' "$TASKTO_BACKUP_DIR/client.pem" \
        || fail "$TASKTO_BACKUP_DIR/client.pem doesn't hold a certificate and its key"
      grep -q '^rest:https://' "$TASKTO_BACKUP_DIR/repository" || fail "a client certificate needs an https:// repository"
    fi
    printf '%s' "${TASKTO_BACKUP_AT:-}" | grep -Eq '^([01][0-9]|2[0-3]):[0-5][0-9]$' || fail "TASKTO_BACKUP_AT isn't HH:MM"
    printf '%s\n' "${TASKTO_BACKUP_EVERY:-}" | grep -Eq '^((1|2|3|4|6|8|12|24)h)?$' || fail "TASKTO_BACKUP_EVERY isn't empty, 1h, 2h, 3h, 4h, 6h, 8h, 12h or 24h"
    [ -z "${TASKTO_BACKUP_EVERY:-}" ] || git show "${TASKTO_VERSION}:compose.yaml" | grep -q 'TASKTO_BACKUP_EVERY:' || fail "$TASKTO_VERSION predates TASKTO_BACKUP_EVERY"
    git show "${TASKTO_VERSION}:compose.yaml" | grep -q '^  backup-schedule:' || fail "$TASKTO_VERSION predates the nightly backups"
    ;;
esac
case "${TASKTO_UPDATE_CHANNEL:-}" in
  off) ;;
  release|main)
    printf '%s' "${TASKTO_UPDATE_AT:-}" | grep -Eq '^([01][0-9]|2[0-3]):[0-5][0-9]$' || fail "TASKTO_UPDATE_AT isn't HH:MM"
    git cat-file -e "${TASKTO_VERSION}:deploy/taskto-update.sh" && git cat-file -e "${TASKTO_VERSION}:deploy/safety-check.sh" \
      || fail "$TASKTO_VERSION predates the automatic updates: set TASKTO_UPDATE_CHANNEL=off, or install a newer version"
    ;;
  *) fail "TASKTO_UPDATE_CHANNEL is '${TASKTO_UPDATE_CHANNEL:-}', not release, main or off" ;;
esac
printf '%s' "${TASKTO_UPDATE_REPO:-taskto-ai/taskto}" | grep -Eq '^[A-Za-z0-9_-][A-Za-z0-9_.-]*/[A-Za-z0-9_-][A-Za-z0-9_.-]*$' || fail "TASKTO_UPDATE_REPO isn't OWNER/NAME"
[ -f deploy/safety-check.sh ] || fail "this checkout has no deploy/safety-check.sh, which step 12 runs: use a newer checkout of the runbook"
echo OK
)
```

## Step 1: the inputs, on the VM

The VM keeps the inputs it needs in `/etc/taskto/install.env` (no secrets), so the later
steps and the firewall unit read them there. This is also the first time you reach the VM.

**Run**:

```sh
. ~/.config/taskto-install.env
q() { printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")"; }
TASKTO_BACKUPS=on TASKTO_BACKUP_CLIENT_CERT=off
[ "$TASKTO_BACKUP_DIR" != none ] || TASKTO_BACKUPS=off
[ "$TASKTO_BACKUPS" = off ] || [ ! -e "$TASKTO_BACKUP_DIR/client.pem" ] || TASKTO_BACKUP_CLIENT_CERT=on
{
  echo 'install -d -m 755 /etc/taskto'
  echo "cat > /etc/taskto/install.env.new <<'VARS'"
  for v in TASKTO_MODE TASKTO_DOMAIN TASKTO_VERSION TASKTO_REGISTRY TASKTO_REGISTRY_USER \
    TASKTO_ADMIN_EMAIL TASKTO_ADMIN_NAME TASKTO_WORKSPACE TASKTO_PORT TASKTO_LAN_IP TASKTO_PROXY_IP \
    TASKTO_CLI_WORKER_MEMORY TASKTO_CLI_WORKER_CPUS TASKTO_BROWSER TASKTO_BACKUPS TASKTO_BACKUP_AT TASKTO_BACKUP_EVERY \
    TASKTO_BACKUP_CLIENT_CERT TASKTO_UPDATE_CHANNEL TASKTO_UPDATE_AT TASKTO_UPDATE_REPO; do
    echo "$v=$(q "$(eval "printf %s \"\${$v:-}\"")")"
  done
  echo 'VARS'
  echo 'chmod 644 /etc/taskto/install.env.new && mv /etc/taskto/install.env.new /etc/taskto/install.env'
} | vm
```

If `vm` fails here, SSH or passwordless `sudo` doesn't work for `TASKTO_SSH`: that is for
whoever brought up the VM.

**Check**:

```sh
. ~/.config/taskto-install.env
vm <<'EOF'
. /etc/taskto/install.env
[ -n "$TASKTO_VERSION" ] && [ -n "$TASKTO_MODE" ] && echo OK
EOF
```

## Step 2: the VM fits

For `local-proxy`, use the [same-host preflight](same-host.md) instead of steps 2 through 4.

**Run**: nothing to change. This step only looks.

**Check**:

```sh
. ~/.config/taskto-install.env
vm <<'EOF'
. /etc/taskto/install.env
. /etc/os-release
fail() { echo "FAIL: $*"; exit 1; }
[ "$ID" = ubuntu ] && case "$VERSION_ID" in 22.04|24.04|26.04) true ;; *) false ;; esac || fail "not Ubuntu 22.04, 24.04 or 26.04: $PRETTY_NAME"
[ "$(dpkg --print-architecture)" = amd64 ] || echo "WARN: $(dpkg --print-architecture): the published images are amd64 only"
[ "$(nproc)" -ge 2 ] || fail "fewer than 2 CPUs"
[ "$(awk '/MemTotal/ {print int($2/1048576)}' /proc/meminfo)" -ge 5 ] || fail "less than 6 GB of memory"
[ "$(df -BG --output=avail / | tail -1 | tr -dc 0-9)" -ge 25 ] || fail "less than 25 GB free on /"
for p in docker.io podman-docker docker-compose; do
  if dpkg -s "$p" >/dev/null 2>&1; then fail "$p is installed; this install uses Docker's own packages"; fi
done
if [ "$TASKTO_MODE" = caddy ]; then
  addrs=$(getent ahostsv4 "$TASKTO_DOMAIN" | awk '{print $1}' | sort -u)
  [ -n "$addrs" ] || fail "$TASKTO_DOMAIN doesn't resolve"
  for a in $addrs; do ip -4 -o addr show | grep -q " $a/" || fail "$TASKTO_DOMAIN resolves to $a, which isn't on this VM"; done
  for p in 80 443; do
    if ss -Hltnp "sport = :$p" | grep -v -e docker-proxy -e '"caddy"' | grep -q .; then fail "port $p is taken: $(ss -Hltnp "sport = :$p")"; fi
  done
else
  ip -4 -o addr show | grep -q " $TASKTO_LAN_IP/" || fail "$TASKTO_LAN_IP isn't on this VM"
  if ss -Hltnp "sport = :80" | grep -v docker-proxy | grep -q .; then fail "port 80 is taken: $(ss -Hltnp 'sport = :80')"; fi
fi
echo OK
EOF
```

In `traefik` mode the DNS name points at Traefik, so it isn't checked here. For a VM with
4 cores and 12 GB the sizes in the inputs fit; for a smaller one, [Inputs](#inputs) has a table.

## Step 3: system updates

Security updates install themselves (Ubuntu's `unattended-upgrades`, security origins only:
Docker's packages aren't among them, so the daemon doesn't restart on its own).

**Run**:

```sh
. ~/.config/taskto-install.env
vm <<'EOF'
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq ca-certificates curl gnupg jq openssl unattended-upgrades >/dev/null
printf '%s\n' 'APT::Periodic::Update-Package-Lists "1";' 'APT::Periodic::Unattended-Upgrade "1";' > /etc/apt/apt.conf.d/20auto-upgrades
systemctl enable --now unattended-upgrades >/dev/null 2>&1
EOF
```

**Check**:

```sh
. ~/.config/taskto-install.env
vm <<'EOF'
command -v jq curl openssl >/dev/null && systemctl is-active -q unattended-upgrades \
  && grep -q 'Unattended-Upgrade "1"' /etc/apt/apt.conf.d/20auto-upgrades && echo OK
EOF
```

## Step 4: Docker

Docker Engine and the Compose plugin from Docker's own repository, its signing key checked
against Docker's published fingerprint. Container logs rotate, and stay on the VM.

**Run**:

```sh
. ~/.config/taskto-install.env
vm <<'EOF'
export DEBIAN_FRONTEND=noninteractive
install -m 0755 -d /etc/apt/keyrings
if [ ! -s /etc/apt/keyrings/docker.asc ]; then
  curl -fsSL https://download.docker.com/linux/ubuntu/gpg -o /etc/apt/keyrings/docker.asc.new
  gpg --show-keys --with-colons /etc/apt/keyrings/docker.asc.new | grep -q '^fpr:::::::::9DC858229FC7DD38854AE2D88D81803C0EBFCD88:$' \
    || { echo "FAIL: Docker's key has an unexpected fingerprint"; rm -f /etc/apt/keyrings/docker.asc.new; exit 1; }
  mv /etc/apt/keyrings/docker.asc.new /etc/apt/keyrings/docker.asc
fi
chmod a+r /etc/apt/keyrings/docker.asc
. /etc/os-release
echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/ubuntu ${UBUNTU_CODENAME:-$VERSION_CODENAME} stable" > /etc/apt/sources.list.d/docker.list
apt-get update -qq
apt-get install -y -qq docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin >/dev/null
# Log rotation, merged into any daemon.json already there.
mkdir -p /etc/docker
[ -s /etc/docker/daemon.json ] || echo '{}' > /etc/docker/daemon.json
want=$(jq -S '. + {"log-driver": "local", "log-opts": {"max-size": "20m", "max-file": "5"}}' /etc/docker/daemon.json)
if [ "$(jq -S . /etc/docker/daemon.json)" != "$want" ]; then
  printf '%s\n' "$want" > /etc/docker/daemon.json.new && mv /etc/docker/daemon.json.new /etc/docker/daemon.json
  systemctl restart docker
fi
systemctl enable --now docker containerd >/dev/null 2>&1
EOF
```

**Check**:

```sh
. ~/.config/taskto-install.env
vm <<'EOF'
docker version --format 'docker {{.Server.Version}}'
docker compose version
[ "$(docker info --format '{{.LoggingDriver}}')" = local ] && systemctl is-enabled -q docker && echo OK
EOF
```

## Step 5: the pull token (private registry only)

The published images are public. With them, `TASKTO_PULL_TOKEN_FILE` is empty: this step
removes any token an earlier install left, and its check prints `OK`.

With a private registry, the VM pulls with a **read-only** token, kept in
`/etc/taskto/registry-token`, which only root can read. It is used for each pull and logged
out after, so it isn't left in Docker's config.

**Run**: the token goes from your file to the VM's without being shown.

```sh
. ~/.config/taskto-install.env
if [ -n "${TASKTO_PULL_TOKEN_FILE:-}" ]; then
  ssh -o BatchMode=yes "$TASKTO_SSH" \
    'sudo -n sh -c "umask 077; mkdir -p /etc/taskto; cat > /etc/taskto/registry-token.new && mv /etc/taskto/registry-token.new /etc/taskto/registry-token"' \
    < "$TASKTO_PULL_TOKEN_FILE"
else
  echo 'rm -f /etc/taskto/registry-token' | vm
fi
```

**Check**: with a token, the file is root's, mode 600, not empty, and the token works,
without printing it; without one, there is no token file.

```sh
. ~/.config/taskto-install.env
vm <<'EOF'
. /etc/taskto/install.env
if [ -z "${TASKTO_REGISTRY_USER:-}" ]; then
  [ ! -e /etc/taskto/registry-token ] || { echo "FAIL: a token is left in /etc/taskto/registry-token"; exit 1; }
  echo OK
  exit 0
fi
[ "$(stat -c '%U %a' /etc/taskto/registry-token)" = "root 600" ] && [ -s /etc/taskto/registry-token ] || { echo "FAIL: /etc/taskto/registry-token"; exit 1; }
host=${TASKTO_REGISTRY%%/*}
docker login "$host" -u "$TASKTO_REGISTRY_USER" --password-stdin < /etc/taskto/registry-token >/dev/null
docker logout "$host" >/dev/null
echo OK
EOF
```

## Step 6: the Compose project

`/srv/taskto` holds the `compose.yaml` and `deploy/Caddyfile` of `TASKTO_VERSION`, copied
from your checkout, and two files written from the inputs:

- `.env`, Compose's settings: which images, which profiles (`cli`, `https` for Caddy, and
  `backup-schedule` for the nightly backups), the domain, CLI workers in container mode, the
  worker's size, the backups' time;
- `compose.override.yaml`: the egress policies (both `public`, so nobody's provider
  account can reach the VM's private network or a metadata service:
  [docs/install.md](../docs/install.md#where-provider-accounts-may-connect)), in
  `traefik` mode the LAN port and the trusted proxy
  ([docs/install.md](../docs/install.md#the-clients-address-behind-a-proxy)), and, when
  the backup host asks for a client certificate, restic's `RESTIC_TLS_CLIENT_CERT` for the
  two backup services (the file itself comes in step 15).

**Run**:

```sh
. ~/.config/taskto-install.env
vm <<'EOF'
install -d -m 755 /srv/taskto /srv/taskto/deploy
EOF
for f in compose.yaml deploy/Caddyfile; do
  git show "${TASKTO_VERSION}:$f" | ssh -o BatchMode=yes "$TASKTO_SSH" "sudo -n sh -c 'cat > /srv/taskto/$f.new && chmod 644 /srv/taskto/$f.new && mv /srv/taskto/$f.new /srv/taskto/$f'"
done
vm <<'EOF'
. /etc/taskto/install.env
cd /srv/taskto
profiles=cli
[ "$TASKTO_MODE" = caddy ] && profiles=cli,https
if [ "${TASKTO_BACKUPS:-}" = on ]; then
  profiles=$profiles,backup-schedule
  # The repository's address and password go here in step 15, readable by the backups only.
  install -d -m 700 -o 65532 -g 65532 backup
fi
cat > .env.new <<ENV
# Written by deploy/INSTALL.md (step 6); change the inputs and run the step again.
COMPOSE_PROFILES=$profiles
TASKTO_IMAGE_PREFIX=$TASKTO_REGISTRY/
TASKTO_VERSION=$TASKTO_VERSION
TASKTO_DOMAIN=$TASKTO_DOMAIN
TASKTO_PORT=${TASKTO_PORT:-8080}
TASKTO_CLI_WORKERS=container
TASKTO_BROWSER=$TASKTO_BROWSER
TASKTO_CLI_WORKER_MEMORY=$TASKTO_CLI_WORKER_MEMORY
TASKTO_CLI_WORKER_CPUS=$TASKTO_CLI_WORKER_CPUS
TASKTO_BACKUP_AT=${TASKTO_BACKUP_AT:-03:15}
TASKTO_BACKUP_EVERY=${TASKTO_BACKUP_EVERY:-}
ENV
{
  echo '# Written by deploy/INSTALL.md (step 6); change the inputs and run the step again.'
  echo 'services:'
  echo '  taskto:'
  echo '    environment:'
  echo '      TASKTO_PROVIDER_EGRESS_PERSONAL: public'
  echo '      TASKTO_PROVIDER_EGRESS_WORKSPACE: public'
  if [ "$TASKTO_MODE" = traefik ]; then
    echo "      TASKTO_TRUSTED_PROXIES: \"$TASKTO_PROXY_IP\""
    echo '    ports:'
    echo "      - \"$TASKTO_LAN_IP:80:8080\""
  elif [ "$TASKTO_MODE" = local-proxy ]; then
    echo "      TASKTO_TRUSTED_PROXIES: \"$TASKTO_PROXY_IP\""
    echo '      TASKTO_PAIRED_COMPUTERS: ${TASKTO_PAIRED_COMPUTERS:-false}'
    echo '    networks:'
    echo '      default: {}'
    echo '      edge:'
    echo '        aliases: [taskto-upstream]'
  fi
  if [ "${TASKTO_BACKUPS:-}" = on ] && [ "${TASKTO_BACKUP_CLIENT_CERT:-}" = on ]; then
    for s in backup backup-schedule; do
      echo "  $s:"
      echo '    environment:'
      echo '      RESTIC_TLS_CLIENT_CERT: /run/taskto-backup/client.pem'
    done
  fi
  if [ "$TASKTO_MODE" = local-proxy ]; then
    echo 'networks:'
    echo '  edge:'
    echo '    external: true'
    echo '    name: taskto-edge'
  fi
} > compose.override.yaml.new
chmod 644 .env.new compose.override.yaml.new
mv .env.new .env
mv compose.override.yaml.new compose.override.yaml
EOF
```

**Check**: the files match the checkout, and Compose reads what was meant.

```sh
. ~/.config/taskto-install.env
(
for f in compose.yaml deploy/Caddyfile; do
  [ "$(git show "${TASKTO_VERSION}:$f" | shasum -a 256 | cut -c1-64)" = "$(ssh -o BatchMode=yes "$TASKTO_SSH" sha256sum /srv/taskto/$f | cut -c1-64)" ] \
    || { echo "FAIL: /srv/taskto/$f differs from $TASKTO_VERSION"; exit 1; }
done
) && vm <<'EOF'
. /etc/taskto/install.env
cd /srv/taskto
fail() { echo "FAIL: $*"; exit 1; }
cfg=$(docker compose config --format json)
[ "$(jq -r '.services.taskto.image' <<<"$cfg")" = "$TASKTO_REGISTRY/taskto:$TASKTO_VERSION" ] || fail "taskto image"
[ "$(jq -r '.services["cli-worker"].image' <<<"$cfg")" = "$TASKTO_REGISTRY/taskto-cli-worker:$TASKTO_VERSION" ] || fail "cli-worker image"
# A version from before the terminals' published image has none to check.
! grep -q 'taskto-terminal:' compose.yaml || [ "$(jq -r '.services["terminal-worker"].image' <<<"$cfg")" = "$TASKTO_REGISTRY/taskto-terminal:$TASKTO_VERSION" ] || fail "terminal-worker image"
[ "$(jq -r '.services.taskto.environment.TASKTO_CLI_WORKERS' <<<"$cfg")" = container ] || fail "CLI workers aren't in container mode"
[ "$(jq -r '.services.taskto.environment.TASKTO_PROVIDER_EGRESS_PERSONAL' <<<"$cfg")" = public ] || fail "egress"
if [ "$TASKTO_MODE" = caddy ]; then
  jq -e '.services.caddy' <<<"$cfg" >/dev/null || fail "no caddy service in the https profile"
  caddy_ip=$(jq -r '[.services.caddy.networks[]?.ipv4_address // empty][0] // empty' <<<"$cfg")
  [ -n "$caddy_ip" ] && [ "$(jq -r '.services.taskto.environment.TASKTO_TRUSTED_PROXIES' <<<"$cfg")" = "$caddy_ip" ] || fail "trusted proxy isn't Caddy's fixed address"
elif [ "$TASKTO_MODE" = local-proxy ]; then
  jq -e --arg ip "$TASKTO_PROXY_IP" --arg port "${TASKTO_PORT:-8080}" '
    (.services.caddy == null) and (.services.taskto.environment.TASKTO_TRUSTED_PROXIES == $ip)
    and (.networks.edge.external == true and .networks.edge.name == "taskto-edge")
    and (.services.taskto.networks.edge.aliases | index("taskto-upstream") != null)
    and (.services["cli-worker"].networks | keys == ["worker"])
    and (.services.taskto.ports | length == 1 and .[0].host_ip == "127.0.0.1" and .[0].target == 8080 and .[0].published == $port)
  ' <<<"$cfg" >/dev/null || fail "check the local proxy network, trusted address and ports"
else
  jq -e '.services.caddy' <<<"$cfg" >/dev/null && fail "caddy is on in traefik mode"
  [ "$(jq -r '.services.taskto.environment.TASKTO_TRUSTED_PROXIES' <<<"$cfg")" = "$TASKTO_PROXY_IP" ] || fail "trusted proxy isn't Traefik"
  jq -e --arg ip "$TASKTO_LAN_IP" '.services.taskto.ports[] | select(.host_ip == $ip and .published == "80" and .target == 8080)' <<<"$cfg" >/dev/null || fail "no $TASKTO_LAN_IP:80 port"
fi
jq -e '.services[].ports[]? | select(.target == 8081)' <<<"$cfg" >/dev/null && fail "the CLI proxy's port is published"
if [ "${TASKTO_BACKUPS:-}" = on ]; then
  [ "$(jq -r '.services["backup-schedule"].image' <<<"$cfg")" = "$TASKTO_REGISTRY/taskto-backup:$TASKTO_VERSION" ] || fail "no backup-schedule service with the backup image"
  [ "$(jq -r '.services["backup-schedule"].environment.TASKTO_BACKUP_AT' <<<"$cfg")" = "${TASKTO_BACKUP_AT:-03:15}" ] || fail "the backups' time"
  [ "$(jq -r '.services["backup-schedule"].environment.TASKTO_BACKUP_EVERY // ""' <<<"$cfg")" = "${TASKTO_BACKUP_EVERY:-}" ] || fail "the backups' interval"
  [ "$(stat -c '%u:%g %a' backup)" = "65532:65532 700" ] || fail "/srv/taskto/backup isn't 65532's, mode 700"
  want=null
  [ "${TASKTO_BACKUP_CLIENT_CERT:-}" = on ] && want=/run/taskto-backup/client.pem
  for s in backup backup-schedule; do
    [ "$(docker compose --profile backup --profile backup-schedule config --format json | jq -r --arg s "$s" '.services[$s].environment.RESTIC_TLS_CLIENT_CERT')" = "$want" ] \
      || fail "$s's RESTIC_TLS_CLIENT_CERT isn't $want"
  done
fi
grep -rqiE 'insecure|unsafe|local-unsafe' .env compose.override.yaml && fail "a development switch is set"
[ -s /etc/taskto/registry-token ] && grep -rqF -f /etc/taskto/registry-token /srv/taskto && fail "the pull token is in /srv/taskto"
echo OK
EOF
```

## Step 7: the images

**Run**:

```sh
. ~/.config/taskto-install.env
vm <<'EOF'
. /etc/taskto/install.env
cd /srv/taskto
# A private registry only: the public images need no login.
if [ -n "${TASKTO_REGISTRY_USER:-}" ]; then
  host=${TASKTO_REGISTRY%%/*}
  docker login "$host" -u "$TASKTO_REGISTRY_USER" --password-stdin < /etc/taskto/registry-token >/dev/null
  trap 'docker logout "$host" >/dev/null' EXIT
fi
docker compose pull --quiet
docker compose --profile backup pull --quiet backup
EOF
```

**Check**: each image is there, for this VM's architecture, built from `TASKTO_VERSION`.
Note the digests in your report.

```sh
. ~/.config/taskto-install.env
vm <<'EOF'
. /etc/taskto/install.env
arch=$(dpkg --print-architecture)
names="taskto taskto-cli-worker taskto-backup"
# A version from before the terminals' published image has none to pull.
! grep -q 'taskto-terminal:' /srv/taskto/compose.yaml || names="$names taskto-terminal"
for name in $names; do
  ref="$TASKTO_REGISTRY/${name}:${TASKTO_VERSION}"
  docker image inspect "$ref" >/dev/null 2>&1 || { echo "FAIL: $ref isn't pulled"; exit 1; }
  [ "$(docker image inspect --format '{{.Architecture}}' "$ref")" = "$arch" ] || { echo "FAIL: $ref isn't $arch"; exit 1; }
  [ "$(docker image inspect --format '{{index .Config.Labels "org.opencontainers.image.version"}}' "$ref")" = "$TASKTO_VERSION" ] || { echo "FAIL: $ref's version label"; exit 1; }
  docker image inspect --format '{{index .RepoDigests 0}}' "$ref"
done
echo OK
EOF
```

## Step 8: the worker's network

The CLI worker, and the agent browser in it, reach the internet and the server's per-turn
proxy, nothing else ([cli-workers.md](../docs/cli-workers.md#the-workers-network)).
`compose.yaml` puts the worker alone on a network of its own, which keeps it from the other
services. `deploy/worker-firewall.sh` closes the rest to it: this VM itself and every address
that isn't public (the LAN, a cloud's metadata service). A unit puts the rules in before Docker
starts, so the worker never runs without them; Docker doesn't touch them.

**Run**:

```sh
. ~/.config/taskto-install.env
git show "${TASKTO_VERSION}:deploy/worker-firewall.sh" | ssh -o BatchMode=yes "$TASKTO_SSH" \
  "sudo -n sh -c 'cat > /usr/local/sbin/taskto-worker-firewall.new && chmod 755 /usr/local/sbin/taskto-worker-firewall.new && mv /usr/local/sbin/taskto-worker-firewall.new /usr/local/sbin/taskto-worker-firewall'"
vm <<'EOF'
cat > /etc/systemd/system/taskto-worker-firewall.service <<'UNIT'
[Unit]
Description=taskto.ai: the CLI worker's network reaches the internet only
Before=docker.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/local/sbin/taskto-worker-firewall add
ExecStop=/usr/local/sbin/taskto-worker-firewall del

[Install]
WantedBy=multi-user.target docker.service
UNIT
systemctl daemon-reload
systemctl enable taskto-worker-firewall >/dev/null 2>&1
systemctl restart taskto-worker-firewall
EOF
```

**Check**: the script is this version's, the unit runs, every rule is in once, and Compose
puts the worker on its own network only.

```sh
. ~/.config/taskto-install.env
(
[ "$(git show "${TASKTO_VERSION}:deploy/worker-firewall.sh" | shasum -a 256 | cut -c1-64)" = "$(ssh -o BatchMode=yes "$TASKTO_SSH" sha256sum /usr/local/sbin/taskto-worker-firewall | cut -c1-64)" ] \
  || { echo "FAIL: /usr/local/sbin/taskto-worker-firewall differs from $TASKTO_VERSION's"; exit 1; }
) && vm <<'EOF'
fail() { echo "FAIL: $*"; exit 1; }
systemctl is-active -q taskto-worker-firewall && systemctl is-enabled -q taskto-worker-firewall || fail "the unit"
/usr/local/sbin/taskto-worker-firewall check || fail "the rules"
cfg=$(cd /srv/taskto && docker compose config --format json)
[ "$(jq -c '.services["cli-worker"].networks | keys' <<<"$cfg")" = '["worker"]' ] || fail "the worker isn't on its own network only"
[ "$(jq -r '.networks.worker.driver_opts["com.docker.network.bridge.name"]' <<<"$cfg")" = taskto-worker ] || fail "the worker's bridge isn't taskto-worker, the firewall's"
jq -e '.services.taskto.networks | has("worker")' <<<"$cfg" >/dev/null && fail "the server is on the worker's network"
echo OK
EOF
```

Step 13 checks it live, from the worker. The proof in CI is `deploy/worker-network-test.sh`.

## Step 9: start

**Run**: `--wait` returns once the server's health check passes. In `traefik` mode, a Caddy
left from an earlier `caddy` install is removed first: Compose leaves the services of a
profile that is no longer on, and Caddy would keep port 80.

```sh
. ~/.config/taskto-install.env
vm <<'EOF'
. /etc/taskto/install.env
cd /srv/taskto
[ "$TASKTO_MODE" = caddy ] || docker compose --profile https rm --stop --force caddy
docker compose up -d --no-build --pull never --remove-orphans --wait --wait-timeout 300
EOF
```

**Check**: the server is healthy at the right version, its agent runtime is ready, and the
CLI worker (and Caddy) run.

```sh
. ~/.config/taskto-install.env
vm <<'EOF'
. /etc/taskto/install.env
cd /srv/taskto
TASKTO_PORT=${TASKTO_PORT:-8080} timeout 120 bash -c 'until curl -fsS http://127.0.0.1:${TASKTO_PORT:-8080}/healthz | jq -e ".agent == \"ready\"" >/dev/null; do sleep 2; done' || { echo "FAIL: the agent runtime isn't ready"; docker compose logs --tail 50 taskto | grep -v setup_token; exit 1; }
h=$(curl -fsS http://127.0.0.1:${TASKTO_PORT:-8080}/healthz)
echo "$h"
[ "$(jq -r .status <<<"$h")" = ok ] && [ "$(jq -r .version <<<"$h")" = "$TASKTO_VERSION" ] || { echo "FAIL: /healthz"; exit 1; }
services="taskto cli-worker"
[ "$TASKTO_MODE" = caddy ] && services="$services caddy"
for s in $services; do
  [ "$(docker compose ps --format '{{.State}}' "$s")" = running ] || { echo "FAIL: $s isn't running"; docker compose logs --tail 30 "$s"; exit 1; }
done
if [ "$TASKTO_MODE" = traefik ]; then
  [ -z "$(docker compose --profile https ps -q caddy)" ] || { echo "FAIL: Caddy runs in traefik mode"; exit 1; }
  curl -fsS "http://$TASKTO_LAN_IP/healthz" >/dev/null || { echo "FAIL: nothing on $TASKTO_LAN_IP:80"; exit 1; }
fi
echo OK
EOF
```

Never paste the server's log into an issue or a report as is: until setup is done it holds the
setup token. Filter it out (`grep -v setup_token`), as above.

## Step 10: only Traefik reaches the LAN port (`traefik` mode)

Docker's published ports bypass `ufw`, so the rule goes in Docker's `DOCKER-USER` chain:
connections to `TASKTO_LAN_IP:80` from anywhere but `TASKTO_PROXY_IP` are dropped. A small
unit puts it back whenever Docker starts. The rule carries a comment, so running the step
again after the addresses change replaces it. In `caddy` mode the step removes the unit, if
an earlier `traefik` install left one.

**Run**:

```sh
. ~/.config/taskto-install.env
vm <<'EOF'
. /etc/taskto/install.env
if [ "$TASKTO_MODE" != traefik ]; then
  if [ -e /etc/systemd/system/taskto-lan-firewall.service ]; then
    systemctl disable --now taskto-lan-firewall >/dev/null 2>&1
    rm -f /etc/systemd/system/taskto-lan-firewall.service /usr/local/sbin/taskto-lan-firewall
    systemctl daemon-reload
  fi
  echo "caddy mode: no LAN port"; exit 0
fi
cat > /usr/local/sbin/taskto-lan-firewall <<'SH'
#!/bin/sh
# Written by deploy/INSTALL.md (step 10): only the reverse proxy may reach taskto's LAN port.
set -eu
. /etc/taskto/install.env
tag="taskto-lan-firewall"
remove() {
  iptables -S DOCKER-USER | grep -- "--comment $tag" | sed 's/^-A /-D /' | while read -r r; do
    # shellcheck disable=SC2086
    iptables $r
  done
}
case "${1:-add}" in
add)
  remove
  # The connection's original source and destination, so replies match as well as requests.
  iptables -I DOCKER-USER 1 -p tcp -m conntrack --ctorigdst "$TASKTO_LAN_IP" --ctorigdstport 80 \
    ! --ctorigsrc "$TASKTO_PROXY_IP" -m comment --comment "$tag" -j DROP
  ;;
del) remove ;;
esac
SH
chmod 755 /usr/local/sbin/taskto-lan-firewall
cat > /etc/systemd/system/taskto-lan-firewall.service <<'UNIT'
[Unit]
Description=taskto.ai: only the reverse proxy reaches the LAN port
After=docker.service
PartOf=docker.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/local/sbin/taskto-lan-firewall add
ExecStop=/usr/local/sbin/taskto-lan-firewall del

[Install]
WantedBy=docker.service
UNIT
systemctl daemon-reload
systemctl enable taskto-lan-firewall >/dev/null 2>&1
systemctl restart taskto-lan-firewall
EOF
```

**Check**: exactly one such rule, for the current addresses, and the unit runs.

```sh
. ~/.config/taskto-install.env
vm <<'EOF'
. /etc/taskto/install.env
if [ "$TASKTO_MODE" != traefik ]; then
  iptables -S DOCKER-USER 2>/dev/null | grep -q taskto-lan-firewall && { echo "FAIL: a LAN rule is left"; exit 1; }
  echo OK; exit 0
fi
systemctl is-active -q taskto-lan-firewall && systemctl is-enabled -q taskto-lan-firewall || { echo "FAIL: the unit"; exit 1; }
rules=$(iptables -S DOCKER-USER | grep -- taskto-lan-firewall)
[ "$(printf '%s\n' "$rules" | wc -l)" = 1 ] || { echo "FAIL: not exactly one rule"; iptables -S DOCKER-USER; exit 1; }
# Each part on its own: iptables versions differ in option order and in a /32 suffix.
for part in "! --ctorigsrc $TASKTO_PROXY_IP(/32)? " "--ctorigdst $TASKTO_LAN_IP(/32)? " "--ctorigdstport 80 " "-j DROP"; do
  printf '%s\n' "$rules" | grep -Eq -- "$part" || { echo "FAIL: the rule lacks '$part'"; iptables -S DOCKER-USER; exit 1; }
done
echo OK
EOF
```

The proof that it lets Traefik through is step 14: the public address works.

## Step 11: the owner's account

A fresh server has no account, and only someone who can read its log can create the first
one ([docs/install.md](../docs/install.md#2-set-up-the-owner)). This step does it with
`TASKTO_ADMIN_EMAIL`, and a random password that it keeps in `/etc/taskto/admin-password`,
readable by root only. Neither the password nor the setup token is printed.

**Run**:

```sh
. ~/.config/taskto-install.env
vm <<'EOF'
. /etc/taskto/install.env
cd /srv/taskto
if [ "$(curl -fsS http://127.0.0.1:${TASKTO_PORT:-8080}/api/setup | jq -r .needed)" != true ]; then
  echo "setup is already done"; exit 0
fi
[ -s /etc/taskto/admin-password ] || (umask 077; openssl rand -base64 24 | tr -d '\n' > /etc/taskto/admin-password)
setup_token() { docker compose logs --no-color --no-log-prefix taskto | sed -n 's/.*setup_token=\([^ ]*\).*/\1/p' | tail -1; }
token=$(setup_token)
if [ -z "$token" ]; then
  # The line rotated out of the log: the server prints a new token each time it starts
  # without an account.
  docker compose restart taskto >/dev/null
  TASKTO_PORT=${TASKTO_PORT:-8080} timeout 120 bash -c 'until curl -fsS http://127.0.0.1:${TASKTO_PORT:-8080}/healthz >/dev/null 2>&1; do sleep 2; done'
  token=$(setup_token)
fi
[ -n "$token" ] || { echo "FAIL: no setup token in the log"; exit 1; }
code=$(jq -n --arg email "$TASKTO_ADMIN_EMAIL" --arg name "$TASKTO_ADMIN_NAME" --arg ws "$TASKTO_WORKSPACE" \
    --rawfile password /etc/taskto/admin-password --arg token "$token" \
    '{email: $email, name: $name, password: $password, workspace_name: $ws, setup_token: $token}' \
  | curl -sS -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' --data-binary @- http://127.0.0.1:${TASKTO_PORT:-8080}/api/setup)
[ "$code" = 201 ] || { echo "FAIL: setup answered $code"; exit 1; }
echo "setup done"
EOF
```

**Check**: setup is closed, and the owner can sign in with a cookie that is `Secure`,
`HttpOnly` and `__Host-`. (Once the owner has changed the password and deleted the file,
as below, only the first part runs.)

```sh
. ~/.config/taskto-install.env
vm <<'EOF'
. /etc/taskto/install.env
[ "$(curl -fsS http://127.0.0.1:${TASKTO_PORT:-8080}/api/setup | jq -r .needed)" = false ] || { echo "FAIL: setup is still open"; exit 1; }
if [ -s /etc/taskto/admin-password ]; then
  headers=$(jq -n --arg email "$TASKTO_ADMIN_EMAIL" --rawfile password /etc/taskto/admin-password '{email: $email, password: $password}' \
    | curl -sS -D - -o /dev/null -H 'Content-Type: application/json' --data-binary @- http://127.0.0.1:${TASKTO_PORT:-8080}/api/login)
  grep -q '^HTTP/[0-9.]* 200' <<<"$headers" || { echo "FAIL: the owner can't sign in with /etc/taskto/admin-password (if they changed it, they delete the file): $(head -1 <<<"$headers")"; exit 1; }
  grep -i '^set-cookie: __Host-taskto_session=' <<<"$headers" | grep -i '; secure' | grep -qi '; httponly' || { echo "FAIL: the session cookie isn't __Host-, Secure and HttpOnly"; exit 1; }
fi
echo OK
EOF
```

**Hand the password to the owner** by telling them where it is, never what it is. It was
made by this install, and anyone who could read the VM as root had it, so the owner
replaces it at once. Tell them to:

1. read it themselves, on the VM (they run this, not you, with the install's `TASKTO_SSH` in place
   of `deploy@203.0.113.10`):

   ```sh
   ssh deploy@203.0.113.10 sudo cat /etc/taskto/admin-password
   ```

2. sign in at `https://TASKTO_DOMAIN` with `TASKTO_ADMIN_EMAIL` and that password;
3. in **Settings → Security**, change it to one of their own, kept in their password
   manager. The generated one stops working, and any other session is signed out;
4. delete the file:

   ```sh
   ssh deploy@203.0.113.10 sudo rm /etc/taskto/admin-password
   ```

If they lose their password later, another admin makes them a reset link (**Workspace admin →
Members**, then **Create password reset link** for that person, [api.md](../docs/api.md#passwords)). The server has no other way
back into an account, so an owner who is the only admin should make a second one.

Everyone else joins by invitation from the owner (Workspace admin → Members). There is no open
sign-up. Read the next section before sending the first invitation.

### Before inviting people: chats already use an outside AI service

**Chats work as soon as the owner signs in, before anyone connects an AI service.** This install
turns the coding agents on (`TASKTO_CLI_WORKERS=container`, step 6), and one of them, OpenCode,
offers free models that need no account and no key. They run on OpenCode's own service on the
internet, not on your server. Unless you gave the server a model of its own in a
[providers file](../docs/install.md#models), a new chat starts on them until an AI service is connected.

Home's setup list says so: **Connect an AI service** stays open, with a note that chats are ready on
OpenCode's free models, an outside service. It is done once you connect a service, sign in to a coding
agent or add a shared account for one.

**Once a service is connected for the workspace**, every member's new chats start on it instead, and it is
what they cost. A chat that exists keeps its model, and so does a person who chose the free models as their own default. The
whole order is in [api.md](../docs/api.md#the-default-model). If the agent policy's model list leaves
the connected service out, new chats go back to the free models only when the list names them; otherwise they are refused. Over
a spending cap, messages are refused and the chat stays on the service.

**What is sent there**, for each message in such a chat:

- the message, and earlier messages when OpenCode has no session to continue;
- the instructions of the agent profile chosen for the chat, and a note about the files it has;
- whatever the agent reads while it works: documents, cards and records it looks up, files it
  opens, web pages and the output of commands. It can look up what the chat's owner can read,
  without the paths [hidden from agents](../docs/cli-files.md#private-hidden-from-every-agent).

TaskTo asks for OpenCode's default model and doesn't choose which model that is or which company
runs it. What the service keeps, and for how long, is in OpenCode's own terms: read them before people
put anything confidential in a chat. The server's egress settings don't cover this traffic, which
leaves from the coding agents' container.

**To turn it off in a workspace**, sign in as its admin, open **Workspace admin → Agent policy**, and
in **Models the agent may use** list the models you do allow, one per line, without
`cli-opencode/default`. For example, for Claude Code and Codex only:

```text
cli-claude/default
cli-claude/opus
cli-claude/sonnet
cli-claude/haiku
cli-codex/default
```

- An empty list allows every model, OpenCode's free ones included.
- A model of an AI service that you connected is `ws<workspace number>-<service name>/<model>`, such
  as `ws1-acme/small`.
- It applies from the next message, in chats that already exist too.
- Each workspace has its own list, and a new one starts with none. `TASKTO_WORKSPACE_CREATION=off`
  keeps people from making more ([who may create one](../docs/install.md#who-may-create-a-workspace)).
- **Don't allow a person's own Coding agents sign-in**, on the same page, turns the free models off too,
  with every sign-in of a person's own to a coding agent.

**To turn it off on the whole server**, turn off every coding agent, and the agent browser with
them, once step 13 has passed:

```sh
. ~/.config/taskto-install.env
vm <<'EOF'
cd /srv/taskto
sed -i 's/^TASKTO_CLI_WORKERS=.*/TASKTO_CLI_WORKERS=/' .env
docker compose up -d --no-build --pull never --wait --wait-timeout 300
EOF
```

Chats then need an AI service that you connect, and the setup list shows that step as open. Step 6
writes the setting back, so run this again after it. The checks of steps 6 and 13 expect the coding
agents on, and fail while they are off. An operator can turn them on again in **Server admin → AI and
voice → Agents and tools**.

## Step 12: the agent safety rules, in the running containers

[agent-safety.md](../docs/agent-safety.md) and the rules in [AGENTS.md](../AGENTS.md) are
enforced by the code; this checks the install left them on. The checks are one script,
`deploy/safety-check.sh`, which the updater runs too, after every update and every rollback,
so the two can't drift: the server runs as 65532; both containers have `cap_drop: ALL`,
`no-new-privileges` and aren't privileged; the server has no capability added and the worker
exactly `SETUID`, `SETGID`, `CHOWN` and `KILL`; the worker has no setuid program, doesn't see
the server's data, has no host path or Docker socket, and is on its own network (the
firewall's bridge) only; no development switch and no secret is in either environment; and
the server's own environment has `TASKTO_CLI_WORKERS=container` (or leaves it empty with the worker's
socket named, when Server admin can choose only the worker container or off); and the server's
[removals log](../docs/install.md#the-removals-log) is at `/removals-log`, a named volume of its
own (`taskto_removals-log`, writable, never the data volume) that no other service mounts, except
the backup job, once, read-only, at the same place.

**Run**: nothing to change.

**Check**: from this checkout's copy of the script, so it is the runbook's own rules that
apply.

```sh
. ~/.config/taskto-install.env
vm < deploy/safety-check.sh
```

## Step 13: the open-internet checklist

Before the address is given to anyone, each of these holds. Steps 6, 11 and 12 checked most
of them; this runs the rest against the live server.

| | What | Where it's checked |
|---|---|---|
| 1 | No open sign-up: the first account needs the setup token, then setup answers `409`; everyone else comes by invitation | here, and step 11 |
| 2 | Failed logins are limited: 30 per client address, 10 per email from one address, 100 per email, per 15 minutes ([api.md](../docs/api.md#post-apilogin)) | step 14, through the public address |
| 3 | The session cookie is `Secure`, `HttpOnly`, `__Host-`; no `insecure_cookies` | steps 6, 11, 12 |
| 4 | HTTPS only, with HSTS | step 14 |
| 5 | The client's address comes from the one trusted proxy: Caddy's fixed address, or `TASKTO_PROXY_IP`, which in `traefik` mode is also the only address let through | steps 6, 10, 14 |
| 6 | [Agent safety](../docs/agent-safety.md): no agent as root or with sudo, `no_new_privs`, no setuid programs, no secrets in agents' environments, permission prompts on (the default, `ask`; only a conversation's owner turns them off, for that conversation) | step 12 |
| 7 | CLI workers in container mode only; the worker never sees the server's data | steps 6, 12 |
| 8 | Provider accounts can't reach private addresses (egress `public`) | step 6 |
| 9 | No passwordless root for anyone's agents; no shared subscription logins (shared CLI accounts are API keys, behind the proxy); the images are public, so updates need no credential (with a private registry, a read-only pull token in a root-only file, never a source token); backups go to an append-only repository the server can't delete from (below) | steps 5, 12, 15 |
| 10 | Only the expected ports listen: 22, Caddy's 80/443 (or `TASKTO_LAN_IP:80`), and TaskTo on loopback at `TASKTO_PORT`. The CLI proxy (8081) is never published | here |
| 11 | The CLI worker and the agent browser reach the internet and the per-turn proxy, nothing else: not the server, Ollama or another service, not this VM, its LAN or a metadata service | step 8, and here |

**Run**: nothing to change.

**Check**:

```sh
. ~/.config/taskto-install.env
vm <<'EOF'
. /etc/taskto/install.env
fail() { echo "FAIL: $*"; exit 1; }
[ "$(curl -sS -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' -d '{}' http://127.0.0.1:${TASKTO_PORT:-8080}/api/setup)" = 409 ] || fail "setup isn't closed"
code=$(curl -sS -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' -d '{"token":"not-an-invite","name":"x","password":"not a real password"}' http://127.0.0.1:${TASKTO_PORT:-8080}/api/invites/accept)
case "$code" in 4??) ;; *) fail "a made-up invite answered $code" ;; esac
listening=$(ss -Hltn | awk '{print $4}' | sort -u)
echo "$listening" | grep -q ':8081$' && fail "the CLI proxy's port listens on the host"
echo "$listening" | grep -E ":${TASKTO_PORT:-8080}$" | grep -vqE "^127[.]0[.]0[.]1:${TASKTO_PORT:-8080}$" && fail "the TaskTo port listens beyond loopback"
echo "$listening"
# From the worker, as a CLI's user would: what it must reach, and real listeners it mustn't.
cd /srv/taskto
w=$(docker compose ps -q cli-worker)
reach() { docker exec -u 65534:65534 "$w" timeout 5 bash -c "exec 3<>/dev/tcp/$1/$2" </dev/null >/dev/null 2>&1; }
server_ip=$(docker inspect -f '{{(index .NetworkSettings.Networks "taskto_default").IPAddress}}' "$(docker compose ps -q taskto)")
gateway=$(docker network inspect -f '{{(index .IPAM.Config 0).Gateway}}' taskto_worker)
vm_ip=$(ip -4 route get 1.1.1.1 | sed -n 's/.* src \([0-9.]*\).*/\1/p')
[ "$(docker exec -u 65534:65534 "$w" curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8081/cli-proxy/v1/models </dev/null)" = 401 ] || fail "the worker doesn't reach the per-turn proxy"
reach api.anthropic.com 443 || fail "the worker doesn't reach the internet"
reach "$server_ip" 8080 && fail "the worker reaches the server"
reach "$gateway" 22 && fail "the worker reaches this VM's SSH through its gateway"
reach "$vm_ip" 22 && fail "the worker reaches this VM's SSH on $vm_ip"
[ "$TASKTO_MODE" = traefik ] && reach "$TASKTO_LAN_IP" 80 && fail "the worker reaches the LAN port"
reach 169.254.169.254 80 && fail "the worker reaches the metadata service's address"
echo OK
EOF
```

Read the listening addresses it prints: anything you don't expect is a finding.

## Step 14: the public address

**Run**: nothing to change. In `traefik` mode, Traefik must already route the domain to
`http://TASKTO_LAN_IP:80` (that is part of bringing up the VM). It must pass the `Host` header
through (the default), not buffer responses, add HSTS
(`Strict-Transport-Security: max-age=31536000`) and redirect HTTP to HTTPS.

With Traefik's file provider, this does all of it. Put it in the directory Traefik watches
(`--providers.file.directory`), with your domain, your `TASKTO_LAN_IP` in `url`, and the names of
your own entry points (`web` for port 80, `websecure` for 443) and certificate resolver:

```yaml
http:
  routers:
    taskto:
      rule: Host(`tasks.example.com`)
      entryPoints: [websecure]
      service: taskto
      middlewares: [taskto-hsts]
      tls:
        certResolver: letsencrypt
    taskto-http:
      rule: Host(`tasks.example.com`)
      entryPoints: [web]
      service: taskto
      middlewares: [taskto-https]
  middlewares:
    taskto-hsts:
      headers:
        stsSeconds: 31536000
    taskto-https:
      redirectScheme:
        scheme: https
        permanent: true
  services:
    taskto:
      loadBalancer:
        servers:
          - url: http://10.0.0.20:80
```

Traefik passes `Host`, the client's address and WebSockets on by itself, and doesn't buffer unless a
middleware tells it to.

**Check**, on your machine. It also tries the login limit through the proxy: ten failed logins for a
made-up address answer `401`, and the eleventh `429`. That uses 11 of your own address's 30 failed
attempts for 15 minutes; the owner's account isn't touched.

```sh
. ~/.config/taskto-install.env
(
fail() { echo "FAIL: $*"; exit 1; }
h=$(curl -fsS --max-time 20 "https://$TASKTO_DOMAIN/healthz") || fail "https://$TASKTO_DOMAIN/healthz doesn't answer, or its certificate isn't valid"
echo "$h"
printf '%s' "$h" | grep -q "\"version\":\"$TASKTO_VERSION\"" || fail "the public address serves another version"
curl -sSI --max-time 20 "https://$TASKTO_DOMAIN/" | grep -qi '^strict-transport-security: max-age=' || fail "no HSTS header"
curl -sSI --max-time 20 "http://$TASKTO_DOMAIN/" | grep -qE '^HTTP/[0-9.]+ 30[18]' || fail "http:// doesn't redirect to https://"
email="limit-check-$(date +%s)@example.invalid"
codes=""
for i in $(seq 1 11); do
  codes="$codes $(curl -sS -o /dev/null -w '%{http_code}' --max-time 20 -H 'Content-Type: application/json' \
    -d "{\"email\":\"$email\",\"password\":\"not the password\"}" "https://$TASKTO_DOMAIN/api/login")"
done
[ "$codes" = " 401 401 401 401 401 401 401 401 401 401 429" ] || fail "failed logins answered$codes, not ten 401 then 429"
echo OK
)
```

Then open `https://TASKTO_DOMAIN` in a browser: the sign-in page loads, and the certificate
is valid. If `curl` fails on the certificate in `caddy` mode, Caddy may still be getting
it: `docker compose logs caddy` on the VM shows why (DNS, port 80 closed, or Let's
Encrypt's rate limit).

## Step 15: backups

An install open to the internet backs up every night to a repository the server can only
add to: restic, through rest-server in append-only mode on **a backup host**, another
machine under other credentials ([docs/install.md](../docs/install.md#backups-the-server-cant-delete)).
Whoever runs the backup host gives you the repository's address with its append-only user,
which you keep in `$TASKTO_BACKUP_DIR/repository`. This step copies it and the repository's
password to the VM (`/srv/taskto/backup/`, readable by the backups only) without showing
them, creates the repository the first time, and runs the first backup. From then on the
`backup-schedule` service, started in step 9, backs up every night at `TASKTO_BACKUP_AT`
UTC and retries a failed night hourly, six times, or as often as `TASKTO_BACKUP_EVERY` says.

**The repository's password and address are kept off the VM.** They are in
`$TASKTO_BACKUP_DIR` on your machine; the owner puts both in their password manager. Without
the password nobody can read the backups, and if the VM is lost, so is its copy.

**The backup host's certificate.** For an `https://` repository, the backup host needs its
certificate in place before its first start: [docs/install.md](../docs/install.md#tls-on-the-backup-host)
has the commands. It must be one that public authorities sign (Let's Encrypt, for example), since
this install has no place for a private authority's.

**Run**: it first checks that the VM's settings agree with `$TASKTO_BACKUP_DIR` about a client
certificate, in Compose (step 6) and in the schedule's container (step 9), and changes nothing until
they do. Each file then goes to the VM as `<file>.new`, and they are switched in together once all of
them are there, so a failed copy leaves the files the backups use as they were. Without a client
certificate here, none is left on the VM.

```sh
. ~/.config/taskto-install.env
if [ "$TASKTO_BACKUP_DIR" = none ]; then
  echo "backups are off: say so in the report"
else
  (umask 077; [ -s "$TASKTO_BACKUP_DIR/password" ] || openssl rand -base64 32 > "$TASKTO_BACKUP_DIR/password")
  files="repository password" cert=off ok=yes
  [ ! -e "$TASKTO_BACKUP_DIR/client.pem" ] || { files="$files client.pem"; cert=on; }
  inuse=$(vm <<'EOF'
cd /srv/taskto
cfg=$(docker compose config --format json | jq -r '.services["backup-schedule"].environment.RESTIC_TLS_CLIENT_CERT // empty')
s=$(docker compose ps -a -q backup-schedule)
[ -n "$s" ] || exit 1
run=$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$s" | sed -n 's/^RESTIC_TLS_CLIENT_CERT=//p')
echo "$([ -n "$cfg" ] && echo on || echo off)/$([ -n "$run" ] && echo on || echo off)"
EOF
  ) || inuse=unknown
  if [ "$inuse" = unknown ]; then
    echo "FAIL: can't read the backups' settings on the VM: has step 9 created backup-schedule?"; ok=no
  elif [ "$inuse" != "$cert/$cert" ]; then
    echo "FAIL: client.pem was added or removed since steps 1, 6 and 9 ran: run them again, then this step"; ok=no
  fi
  for f in $(printf '%s\n' "$files"); do
    [ "$ok" = yes ] || break
    ssh -o BatchMode=yes "$TASKTO_SSH" \
      "sudo -n sh -c 'umask 077; cat > /srv/taskto/backup/$f.new && chown 65532:65532 /srv/taskto/backup/$f.new'" \
      < "$TASKTO_BACKUP_DIR/$f" || { echo "FAIL: copying $f to the VM"; ok=no; }
  done
  if [ "$ok" = yes ]; then
    { echo 'cd /srv/taskto/backup'
      for f in $(printf '%s\n' "$files"); do echo "mv $f.new $f"; done
      [ "$cert" = on ] || echo 'rm -f client.pem'
    } | vm || { echo "FAIL: switching the new files in on the VM"; ok=no; }
  else
    echo 'rm -f /srv/taskto/backup/*.new' | vm || true
  fi
  [ "$ok" = yes ] && vm <<'EOF'
cd /srv/taskto
# The repository is created the first time. One that is there already (a reinstall) is
# kept, and opens only with its own password: init then fails, and the step stops.
timeout 300 docker compose run --rm -T backup cat config </dev/null >/dev/null 2>&1 \
  || docker compose run --rm -T backup init </dev/null
docker compose run --rm -T backup-schedule -now </dev/null
EOF
fi
```

The schedule has run since step 9, so if a backup came due before this step gave it the
password, that failure is on record. Its text stays in `last_error` after the first good
backup; `status` is what says how the backups are.

If the first backup fails, `docker compose logs backup-schedule` and the error it printed
say why: most often the backup host's firewall, its TLS certificate, a missing or wrong
client certificate (`client.pem`, for a backup host that asks for one), or a wrong user or
password in `repository`. A `client.pem` added or removed after step 1 reaches restic only once steps
1, 6 and 9 have run again: this step first compares it with Compose's settings and the
running schedule, and stops, changing nothing, until they agree. Once they do, a removed one is removed from the
VM too.

If the backup host's prune job opens the repository with a key of its own
([docs/install.md](../docs/install.md#3-removing-old-snapshots-on-the-backup-host-only)),
and its admins would rather add it from this side than hold the repository's password,
they send the new key on standard input, never as an argument, to
`docker compose run --rm -T backup key add --new-password-file /dev/stdin` in `/srv/taskto`
on the VM. The append-only server accepts a new key; it can't remove one.

**Check**: the files are the backups' only, the schedule runs unprivileged, the last backup
succeeded, and the backup host refuses a delete from this VM. The delete is of a made-up
snapshot: an append-only server answers `403`; one that isn't answers `404`, so nothing is
deleted either way.

```sh
. ~/.config/taskto-install.env
vm <<'EOF'
. /etc/taskto/install.env
fail() { echo "FAIL: $*"; exit 1; }
if [ "${TASKTO_BACKUPS:-}" != on ]; then echo "backups are off"; echo OK; exit 0; fi
cd /srv/taskto
[ "$(stat -c '%u:%g %a' backup)" = "65532:65532 700" ] || fail "backup/ isn't 65532's, mode 700"
files="repository password"
cert=""
if [ "${TASKTO_BACKUP_CLIENT_CERT:-}" = on ]; then
  files="$files client.pem"
  cert="--cert backup/client.pem"
fi
for f in $files; do
  [ -s "backup/$f" ] && [ "$(stat -c '%u:%g %a' "backup/$f")" = "65532:65532 600" ] || fail "backup/$f isn't 65532's, mode 600"
done
grep -qrF -f backup/password .env compose.yaml compose.override.yaml /etc/taskto/install.env && fail "the repository's password is in a Compose file"
s=$(docker compose ps -q backup-schedule)
[ -n "$s" ] && [ "$(docker inspect -f '{{.State.Running}}' "$s")" = true ] || fail "the backup schedule isn't running"
docker inspect --format '{{.Config.User}} {{json .HostConfig.CapDrop}} {{.HostConfig.ReadonlyRootfs}}' "$s" \
  | grep -q '^65532:65532 \["ALL"\] true$' || fail "the backup schedule isn't unprivileged"
h=$(curl -sS http://127.0.0.1:${TASKTO_PORT:-8080}/healthz/backup)
echo "$h"
[ "$(jq -r .status <<<"$h")" = ok ] || fail "the last backup didn't succeed, or saved the data without its removals log (incomplete): docker compose logs backup-schedule"
url=$(sed -n 's|^rest:||p' backup/repository | head -1)
zeros=$(printf '0%.0s' $(seq 64))
# shellcheck disable=SC2086 # $cert is empty, or two words.
code=$(printf 'url = "%s/snapshots/%s"\n' "${url%/}" "$zeros" | curl -sS -o /dev/null -w '%{http_code}' $cert -X DELETE -K -)
[ "$code" = 403 ] || fail "the backup host answered $code to a delete from this VM, not 403: it isn't append-only"
echo OK
EOF
```

The server's operators (the admins of its first workspace) also see the last backup, the last error
and the next backup in **Server admin → Server health → Updates and backups**. Point the owner's monitoring at `https://TASKTO_DOMAIN/healthz/backup`: it answers
`503` once a night is missed ([docs/install.md](../docs/install.md#every-night-retried-and-watched)),
or within hours with `TASKTO_BACKUP_EVERY` ([when](../docs/install.md#every-hour-instead)).

## Step 16: automatic updates

The VM keeps itself on the latest release ([docs/install.md](../docs/install.md#automatic-updates)):
`/usr/local/sbin/taskto-update`, a script of the host, run every night at `TASKTO_UPDATE_AT`
UTC by a systemd timer. It does the safe common case and leaves the rest to a person: it
checks the new version, files and images from one commit, before touching anything, backs up
into `/var/backups/taskto` (the last three kept), switches and checks the server. Before the
switch it checks the new Compose settings against the safety rules without starting anything,
and refuses what breaks one. If anything fails before the new server has started, it puts the
old version back; if it fails after, the new server may have changed the data, so it **stops
the stack, keeps the backup, and alerts**, and a person restores the backup by hand (the
[Rollback](#rollback) section): the updater never restores data or touches a volume. It never
downgrades, and it leaves to a person a release whose notes say `manual-upgrade: true`, a
version that changes the worker's firewall, and an update that was interrupted or stopped. It needs only what the earlier steps installed, and the server container never
gets the Docker socket. With `TASKTO_UPDATE_CHANNEL=off` this step removes the timer and the
request path unit and keeps the script, for `taskto-update --to`, when `TASKTO_VERSION` has one.

It also makes **Update now** work (Server admin → Server health → Updates and backups, for the server's operators; [docs/install.md](../docs/install.md#update-now)):
a systemd path unit, `taskto-update-request.path`, starts `taskto-update --requested` when the
server puts its request, one small file, in `/var/lib/taskto-update/request`, the one directory
of the updater's that `compose.yaml` mounts into the server read-write (and that
`deploy/safety-check.sh` lets only the server have). The request names no version and no
argument; the run is the nightly run, with its gates (a hold, `manual-upgrade`, the channel off).
This step makes that directory, owned by the server's uid (65532), on the same filesystem as
`/var/lib/taskto-update`.

**The VM itself must reach the public address.** In `traefik` and `local-proxy` modes the updater asks for
`https://<domain>/healthz` from the VM before it changes anything, and leaves the update alone
when nothing answers: check that the VM resolves the domain and that your proxy accepts it.

For an existing proxy on this host, the updater accepts `TASKTO_MODE=local-proxy` in
`/etc/taskto/install.env`. Set `TASKTO_DOMAIN` in `/srv/taskto/.env` and leave the
`https` profile off. The updater checks both loopback and public HTTPS before the
update, after startup and after a rollback. Only remote Traefik needs a LAN port.
Follow the [same-host guide](same-host.md) for the proxy network and the installation
steps to use on an existing host.

**This step is required again on a VM set up before the release that added the update status
to Server admin → Server health → Updates and backups.** The updater is a script of the VM, and its timer runs the copy that is
there; updating the server (by hand, or by an older updater) never updates it, and an updater
that predates the status never writes one, so the page says "the updater on this host is too
old to report". For that release: set `TASKTO_VERSION` in `~/.config/taskto-install.env` to it
(on the `main` channel, to the commit the VM runs, `TASKTO_VERSION` in `/srv/taskto/.env`, or a
newer one), and run this step's Run and Check from a checkout of it. The Run ends by writing
the first status at once (`taskto-update --publish-status` on the VM, which looks for no
update and changes nothing), so the page doesn't wait for the next night; to do only that by
hand, run `sudo taskto-update --publish-status`. Afterwards each run writes it, and the same page
shows it to the server's operators.

**This step is required again, too, on a VM set up before the release that added Update now:** it
installs the request path unit and makes the request directory, and until it is run the button
says the host can't take a request yet.

It also installs **the check for a newer version**: `taskto-update-check.timer` runs
`taskto-update --check` every six hours, which chooses the version a run would install (the same
channel, the same rules, `manual-upgrade` included), pulls no image, changes nothing, and
publishes what it found, so Server admin → Server health → Updates and backups says "Update available" with the release notes
before the nightly run (or Update now) installs it. **This step is required again on a VM set up
before the release that added it**: until then the page shows no available update.

**Run**: every file is taken out of git and checked before anything is sent, so a version
without the script never puts an empty file on the VM. Such a version is only for
`TASKTO_UPDATE_CHANNEL=off`, and the step is then skipped. The units of the check for a newer version
came later than the rest: a version without them installs without them.

```sh
. ~/.config/taskto-install.env
if ! git cat-file -e "${TASKTO_VERSION}:deploy/taskto-update.sh" 2>/dev/null; then
  [ "${TASKTO_UPDATE_CHANNEL:-}" = off ] || { echo "FAIL: $TASKTO_VERSION has no deploy/taskto-update.sh: update by hand to a version that has it (the Updates section below, \"By hand\"), or set TASKTO_UPDATE_CHANNEL=off"; false; }
  echo "SKIP: $TASKTO_VERSION predates the updater and updates are off"
else
  (
  set -e
  d=$(mktemp -d) || exit 1
  trap 'rm -rf "$d"' EXIT
  for f in taskto-update.sh taskto-update.service taskto-update.timer taskto-update-request.service taskto-update-request.path taskto-update-check.service taskto-update-check.timer; do
    case $f in
    taskto-update-check.*) git cat-file -e "${TASKTO_VERSION}:deploy/$f" 2>/dev/null || { echo "NOTE: $TASKTO_VERSION has no deploy/$f: no check timer (Server admin → Server health → Updates and backups shows no available update)"; continue; } ;;
    esac
    git show "${TASKTO_VERSION}:deploy/$f" > "$d/$f" || exit 1
    [ -s "$d/$f" ] || { echo "FAIL: deploy/$f of $TASKTO_VERSION is empty"; exit 1; }
  done
  ssh -o BatchMode=yes "$TASKTO_SSH" "sudo -n sh -c 'cat > /usr/local/sbin/taskto-update.new && chmod 755 /usr/local/sbin/taskto-update.new && mv /usr/local/sbin/taskto-update.new /usr/local/sbin/taskto-update'" < "$d/taskto-update.sh" || exit 1
  for u in taskto-update.service taskto-update.timer taskto-update-request.service taskto-update-request.path taskto-update-check.service taskto-update-check.timer; do
    [ -e "$d/$u" ] || continue
    ssh -o BatchMode=yes "$TASKTO_SSH" "sudo -n sh -c 'cat > /etc/systemd/system/$u.new && chmod 644 /etc/systemd/system/$u.new && mv /etc/systemd/system/$u.new /etc/systemd/system/$u'" < "$d/$u" || exit 1
  done
  ) && vm <<'EOF'
. /etc/taskto/install.env
install -d -m 755 /var/lib/taskto-update /var/lib/taskto-update/public
# The updater writes the status for the server there only while it and every directory above it are root's and nobody else's to write. A moved directory (TASKTO_UPDATE_PUBLIC) is set in /etc/taskto/install.env, which the updater reads on every run, this one too.
# The request directory: the server's uid owns it (Docker makes a missing one as root's, which the server can't write, and the updater then reports it as not in place), and it stays on the same filesystem as the updater's state. A moved one (TASKTO_UPDATE_REQUEST, with TASKTO_UPDATE_REQUEST_SOURCE in /srv/taskto/.env) is set in /etc/taskto/install.env, which the updater reads too.
req=${TASKTO_UPDATE_REQUEST:-/var/lib/taskto-update/request}
install -d -m 755 -o 65532 -g 65532 "$req"
if [ "${TASKTO_UPDATE_CHANNEL:-release}" = off ]; then
  systemctl disable --now taskto-update.timer taskto-update-request.path taskto-update-check.timer >/dev/null 2>&1 || true
else
  install -d -m 755 /etc/systemd/system/taskto-update.timer.d
  printf '[Timer]\nOnCalendar=\nOnCalendar=*-*-* %s:00 UTC\n' "${TASKTO_UPDATE_AT:-04:30}" > /etc/systemd/system/taskto-update.timer.d/at.conf
  systemctl daemon-reload
  systemctl enable --now taskto-update.timer >/dev/null 2>&1
  install -d -m 755 /etc/systemd/system/taskto-update-request.path.d
  printf '[Path]\nPathExists=\nPathExists=%s/update-now\n' "$req" > /etc/systemd/system/taskto-update-request.path.d/dir.conf
  systemctl daemon-reload
  systemctl enable --now taskto-update-request.path >/dev/null 2>&1
  [ ! -e /etc/systemd/system/taskto-update-check.timer ] || systemctl enable --now taskto-update-check.timer >/dev/null 2>&1
fi
# Last, so that it sees the path unit: the first status for Server admin → Server health → Updates and backups, which says whether this host can take a request.
/usr/local/sbin/taskto-update --publish-status || echo "WARN: the first status for Server admin → Server health → Updates and backups wasn't written (the lines above say why)"
# And what is available next, at once rather than at the check timer's next run (it pulls and changes nothing).
[ "${TASKTO_UPDATE_CHANNEL:-release}" = off ] || [ ! -e /etc/systemd/system/taskto-update-check.timer ] || /usr/local/sbin/taskto-update --check || echo "WARN: the first look for a newer version failed (the lines above say why); the timer tries again"
EOF
fi
```

(`TASKTO_UPDATE_REPO` went to `/etc/taskto/install.env` in step 1, where the updater reads it.)

**Check**: the script is this version's, and a dry run, which chooses a version and checks it
(it pulls the images, to check them, but changes nothing on the install), succeeds; the timer
is on, or off if the channel is.

```sh
. ~/.config/taskto-install.env
if ! git cat-file -e "${TASKTO_VERSION}:deploy/taskto-update.sh" 2>/dev/null; then
  [ "${TASKTO_UPDATE_CHANNEL:-}" = off ] && echo "OK (skipped: updates are off, and $TASKTO_VERSION has no updater)"
else
(
[ "$(git show "${TASKTO_VERSION}:deploy/taskto-update.sh" | shasum -a 256 | cut -c1-64)" = "$(ssh -o BatchMode=yes "$TASKTO_SSH" sha256sum /usr/local/sbin/taskto-update | cut -c1-64)" ] \
  || { echo "FAIL: /usr/local/sbin/taskto-update differs from $TASKTO_VERSION's"; exit 1; }
) && vm <<'EOF'
. /etc/taskto/install.env
fail() { echo "FAIL: $*"; exit 1; }
if [ "${TASKTO_UPDATE_CHANNEL:-release}" = off ]; then
  systemctl is-enabled -q taskto-update.timer 2>/dev/null && fail "the timer is on, and updates are off"
  systemctl is-enabled -q taskto-update-request.path 2>/dev/null && fail "the request path unit is on, and updates are off"
  systemctl is-enabled -q taskto-update-check.timer 2>/dev/null && fail "the check timer is on, and updates are off"
  echo OK; exit 0
fi
systemctl is-active -q taskto-update.timer && systemctl is-enabled -q taskto-update.timer || fail "the timer"
systemctl is-active -q taskto-update-request.path && systemctl is-enabled -q taskto-update-request.path || fail "the request path unit (Update now)"
# The check timer, where this version has one (Step 16's Run installs it then).
if [ -e /etc/systemd/system/taskto-update-check.timer ]; then
  systemctl is-active -q taskto-update-check.timer && systemctl is-enabled -q taskto-update-check.timer || fail "the check timer (Update available)"
  jq -e 'has("looked")' /var/lib/taskto-update/public/status.json >/dev/null || fail "the host's status doesn't say when the updater last looked for a newer version: run taskto-update --check and read what it says"
fi
req=${TASKTO_UPDATE_REQUEST:-/var/lib/taskto-update/request}
[ "$(stat -c %u "$req")" = 65532 ] && [ ! -L "$req" ] || fail "$req isn't a directory of uid 65532 (the server's)"
jq -e '.requests.supported == true' /var/lib/taskto-update/public/status.json >/dev/null || fail "the host's status says it can't take an update request: the request directory or the path unit isn't in place"
systemctl list-timers taskto-update.timer taskto-update-check.timer --no-pager | sed -n 1,3p
/usr/local/sbin/taskto-update --dry-run || fail "the dry run: the lines above say why"
echo OK
EOF
fi
```

**The capacity report** ([docs/capacity-report.md](../docs/capacity-report.md)): Server admin can show the update
archives' count and size, the room on their filesystem and the size of Docker's images, which the
server's container can't measure. `taskto-capacity.timer` runs `/usr/local/sbin/taskto-capacity`
every 15 minutes, as root: it writes numbers only, in one step, to
`/var/lib/taskto-capacity/report/report.json`, a directory of its own (root's, with every directory
above it root's and nobody else's to write), which `compose.yaml` mounts into the server
**read-only**. The server never runs it, Docker or the updater, and `deploy/safety-check.sh` fails
an install where the server has that directory any other way or another service has it at all. It
removes and prunes nothing. A moved directory (`TASKTO_CAPACITY_REPORT` in `/etc/taskto/install.env`,
with `TASKTO_CAPACITY_REPORT_SOURCE` in `/srv/taskto/.env` the same) works the same. **Required again
on a VM set up before the release that added it**: until then the server shows nothing from it.

**Run**:

```sh
. ~/.config/taskto-install.env
if ! git cat-file -e "${TASKTO_VERSION}:deploy/taskto-capacity.sh" 2>/dev/null; then
  echo "SKIP: $TASKTO_VERSION has no deploy/taskto-capacity.sh: no capacity report"
else
  (
  set -e
  d=$(mktemp -d) || exit 1
  trap 'rm -rf "$d"' EXIT
  for f in taskto-capacity.sh taskto-capacity.service taskto-capacity.timer; do
    git show "${TASKTO_VERSION}:deploy/$f" > "$d/$f" || exit 1
    [ -s "$d/$f" ] || { echo "FAIL: deploy/$f of $TASKTO_VERSION is empty"; exit 1; }
  done
  ssh -o BatchMode=yes "$TASKTO_SSH" "sudo -n sh -c 'cat > /usr/local/sbin/taskto-capacity.new && chmod 755 /usr/local/sbin/taskto-capacity.new && mv /usr/local/sbin/taskto-capacity.new /usr/local/sbin/taskto-capacity'" < "$d/taskto-capacity.sh" || exit 1
  for u in taskto-capacity.service taskto-capacity.timer; do
    ssh -o BatchMode=yes "$TASKTO_SSH" "sudo -n sh -c 'cat > /etc/systemd/system/$u.new && chmod 644 /etc/systemd/system/$u.new && mv /etc/systemd/system/$u.new /etc/systemd/system/$u'" < "$d/$u" || exit 1
  done
  ) && vm <<'EOF'
. /etc/taskto/install.env
# No directory is made here: the collector checks what exists (root's, every directory above it and every link on the way, and nobody else's to write) and only then makes what is missing, as root's, 755; a path it refuses is left exactly as it was.
systemctl daemon-reload
systemctl enable --now taskto-capacity.timer >/dev/null 2>&1
# The first report at once, rather than at the timer's next run.
/usr/local/sbin/taskto-capacity || echo "WARN: the first capacity report wasn't written (the lines above say why); the timer tries again"
EOF
fi
```

**Check**: the script is this version's, the timer is on, and the report is there, root's, and a
report of the format (only its fields, numbers only, and its time within the hour).

```sh
. ~/.config/taskto-install.env
if ! git cat-file -e "${TASKTO_VERSION}:deploy/taskto-capacity.sh" 2>/dev/null; then
  echo "OK (skipped: $TASKTO_VERSION has no capacity report)"
else
(
[ "$(git show "${TASKTO_VERSION}:deploy/taskto-capacity.sh" | shasum -a 256 | cut -c1-64)" = "$(ssh -o BatchMode=yes "$TASKTO_SSH" sha256sum /usr/local/sbin/taskto-capacity | cut -c1-64)" ] \
  || { echo "FAIL: /usr/local/sbin/taskto-capacity differs from $TASKTO_VERSION's"; exit 1; }
) && vm <<'EOF'
. /etc/taskto/install.env
fail() { echo "FAIL: $*"; exit 1; }
systemctl is-active -q taskto-capacity.timer && systemctl is-enabled -q taskto-capacity.timer || fail "the capacity timer"
dir=${TASKTO_CAPACITY_REPORT:-/var/lib/taskto-capacity/report}
[ "$(stat -c %u "$dir")" = 0 ] && [ ! -L "$dir" ] && [ $((8#$(stat -c %a "$dir") & 8#022)) -eq 0 ] || fail "$dir isn't a directory of root's that only root can write"
[ "$(stat -c %u "$dir/report.json")" = 0 ] && [ ! -L "$dir/report.json" ] || fail "$dir/report.json isn't a file of root's"
jq -e --argjson now "$(date +%s)" '
  def n: type == "number" and . == floor and . >= 0 and . <= 9007199254740991;
  keys - ["version","collected","archives","archive_filesystem","docker_images_bytes"] == []
  and .version == 1 and (.collected | type == "string" and test("^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$"))
  and ((.collected | fromdateiso8601) > $now - 3600) and ((.collected | fromdateiso8601) < $now + 300)
  and ((if has("archives") then .archives else {count: 0, bytes: 0, partial_count: 0, partial_bytes: 0} end) | type == "object" and keys == ["bytes","count","partial_bytes","partial_count"] and all(.[]; n))
  and ((if has("archive_filesystem") then .archive_filesystem else {total_bytes: 1, available_bytes: 0} end) | type == "object" and keys == ["available_bytes","total_bytes"] and all(.[]; n) and .total_bytes >= 1 and .available_bytes <= .total_bytes)
  and ((if has("docker_images_bytes") then .docker_images_bytes else 0 end) | n)' "$dir/report.json" >/dev/null || fail "$dir/report.json isn't a current report of the format in docs/capacity-report.md"
systemctl list-timers taskto-capacity.timer --no-pager | sed -n 1,3p
echo OK
EOF
fi
```

**Optional: an alert.** The unit fails when a run fails, and the status and the journal say
why, but nobody reads a journal. To be told, put one address in `/etc/taskto/update-notify-url`
on the VM: a [ntfy](https://ntfy.sh) topic, a Slack-compatible (Slack, Mattermost, Rocket.Chat)
or any other webhook. The updater POSTs it a small JSON body, `{"result","from","to","reason",
"backup","text"}`, on every outcome but up-to-date, skipped and a dry run, best effort and with
a short timeout, and a failed notification never changes what the run did. The address may be
a secret, so it is a file only root reads, never a command-line argument. On the VM, make the file,
then write the address in it as its one line, such as `https://ntfy.sh/your-topic`:

```sh
sudo install -m 600 -o root -g root /dev/null /etc/taskto/update-notify-url
sudoedit /etc/taskto/update-notify-url
```

Use an `https://` address: an `http://` one (accepted, for a receiver on a network you trust)
sends the address, secret included, and the message in the clear. It is optional, so no check here depends on it; the format is in
[docs/install.md](../docs/install.md#when-an-update-fails).

**Update now.** Server admin → Server health → Updates and backups has an Update now button for the server's operators. When nothing needs
attention it is inside the closed row **Software is up to date**: open the row. It asks
the updater above for one run, now, with no version: the newest of the channel, under the same
gates as the nightly run (a hold, `manual-upgrade`, an interrupted or stopped update, the
channel off), with the same backup and the same way back. The server only writes a request file
in `/var/lib/taskto-update/request`; `taskto-update-request.path` starts `taskto-update
--requested`, whose journal is `journalctl -u taskto-update-request`. The page says why a request
wasn't done, and `taskto-update --to VERSION` on the VM is how to install anyway. The server
restarts during the update, and the page reconnects.

To hold updates for a while, make `/etc/taskto/update.hold` on the VM (`touch`), and remove it
to go on. The last run's result is in `/var/lib/taskto-update/status.json`, each run's line
in `journalctl -u taskto-update`, and the server's operators see it in **Server admin → Server health → Updates and backups** (a
structured copy, codes and versions only, in `/var/lib/taskto-update/public/`, which the server
mounts read-only). To run one by hand: `sudo taskto-update`, or `sudo
taskto-update --to vX.Y.Z`. What the updater leaves to a person, and what to do then, is in
[docs/install.md](../docs/install.md#automatic-updates) and, for a stopped update, the
[Rollback](#rollback) section below.

## Step 17: the restore drill

A backup is known good only once it has been restored. The drill is a script on the host,
`taskto-restore-drill` ([docs/restore-drill-report.md](../docs/restore-drill-report.md)): it takes the
latest snapshot out of the repository, restores it into a scratch volume with `taskto restore -verify
-require-sealed` (every database's integrity and foreign keys, its row counts against the ones the backup
recorded, a sample of spaces' repositories and large files, the search index, and that the sealed secrets
open with the restored `server.key`, each step timed) in a container with **no network**, starts a server
on it with no network and no agent runtime, checks that it is healthy and holds the owner's account, and
removes everything it made, also when a step fails. The drill container is given no production secret and
never sees the live data; what it makes is named `taskto-restore-drill-<run>`, and it removes only that.
The restore container also reads the install's [removals log](../docs/install.md#the-removals-log)
(the volume `taskto_removals-log`, mounted read-only) and makes the removals after the snapshot
again, as a real restore does; it never writes the log.
It writes the result as numbers and one result code to
`/var/lib/taskto-restore-drill/report/drill.json`, a directory of its own (root's, with every directory
above it root's and nobody else's to write), which `compose.yaml` mounts into the server **read-only** so
Server admin → Capacity can show it; the script writes it after the containers have ended, never through
one, and `deploy/safety-check.sh` fails an install where any container but the server mounts it. A moved
directory (`TASKTO_RESTORE_DRILL_REPORT` in `/etc/taskto/install.env`, with
`TASKTO_RESTORE_DRILL_SOURCE` in `/srv/taskto/.env` the same) works the same. It needs free disk for the
archive and for one more copy of the data. The monthly timer (`taskto-restore-drill.timer`) is optional and
is installed here and left off; [docs/install.md](../docs/install.md#restore-drill-report) says how to turn
it on. Run it again after any change to the backup host.

**Run**:

```sh
. ~/.config/taskto-install.env
if ! git cat-file -e "${TASKTO_VERSION}:deploy/taskto-restore-drill.sh" 2>/dev/null; then
  echo "SKIP: $TASKTO_VERSION has no deploy/taskto-restore-drill.sh: run the drill by hand as docs/install.md describes"
else
  (
  set -e
  d=$(mktemp -d) || exit 1
  trap 'rm -rf "$d"' EXIT
  for f in taskto-restore-drill.sh taskto-restore-drill.service taskto-restore-drill.timer; do
    git show "${TASKTO_VERSION}:deploy/$f" > "$d/$f" || exit 1
    [ -s "$d/$f" ] || { echo "FAIL: deploy/$f of $TASKTO_VERSION is empty"; exit 1; }
  done
  ssh -o BatchMode=yes "$TASKTO_SSH" "sudo -n sh -c 'cat > /usr/local/sbin/taskto-restore-drill.new && chmod 755 /usr/local/sbin/taskto-restore-drill.new && mv /usr/local/sbin/taskto-restore-drill.new /usr/local/sbin/taskto-restore-drill'" < "$d/taskto-restore-drill.sh" || exit 1
  for u in taskto-restore-drill.service taskto-restore-drill.timer; do
    ssh -o BatchMode=yes "$TASKTO_SSH" "sudo -n sh -c 'cat > /etc/systemd/system/$u.new && chmod 644 /etc/systemd/system/$u.new && mv /etc/systemd/system/$u.new /etc/systemd/system/$u'" < "$d/$u" || exit 1
  done
  ) && vm <<'EOF'
. /etc/taskto/install.env
systemctl daemon-reload
[ "${TASKTO_BACKUPS:-}" = on ] || { echo "backups are off: no drill"; exit 0; }
# The drill's own lines say what it did; it exits non-zero for any result but passed.
/usr/local/sbin/taskto-restore-drill || { echo "FAIL: the drill didn't pass: the lines above say why, and drill.json has its result code"; exit 1; }
EOF
fi
```

**Check**: the script is this version's, the drill passed today, `drill.json` is the format's and root's, and
nothing of the drill is left.

```sh
. ~/.config/taskto-install.env
if ! git cat-file -e "${TASKTO_VERSION}:deploy/taskto-restore-drill.sh" 2>/dev/null; then
  echo "OK (skipped: $TASKTO_VERSION has no restore drill script)"
else
(
[ "$(git show "${TASKTO_VERSION}:deploy/taskto-restore-drill.sh" | shasum -a 256 | cut -c1-64)" = "$(ssh -o BatchMode=yes "$TASKTO_SSH" sha256sum /usr/local/sbin/taskto-restore-drill | cut -c1-64)" ] \
  || { echo "FAIL: /usr/local/sbin/taskto-restore-drill differs from $TASKTO_VERSION's"; exit 1; }
) && vm <<'EOF'
. /etc/taskto/install.env
fail() { echo "FAIL: $*"; exit 1; }
if [ "${TASKTO_BACKUPS:-}" != on ]; then echo OK; exit 0; fi
dir=${TASKTO_RESTORE_DRILL_REPORT:-/var/lib/taskto-restore-drill/report}
[ "$(stat -c %u "$dir")" = 0 ] && [ ! -L "$dir" ] && [ $((8#$(stat -c %a "$dir") & 8#022)) -eq 0 ] || fail "$dir isn't a directory of root's that only root can write"
[ "$(stat -c %u "$dir/drill.json")" = 0 ] && [ ! -L "$dir/drill.json" ] || fail "$dir/drill.json isn't a file of root's"
jq -e --argjson now "$(date +%s)" '
  def n: type == "number" and . == floor and . >= 0 and . <= 9007199254740991;
  keys - ["version","collected","result","snapshot_age_seconds","fetch_ms","restore_ms","verify_ms","healthy_ms","bytes"] == []
  and .version == 1 and (.collected | type == "string" and test("^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$"))
  and (.result | IN("passed","no_snapshot","restore_failed","verify_failed","not_healthy","no_owner","cleanup_failed","interrupted"))
  and ([.snapshot_age_seconds, .fetch_ms, .restore_ms, .verify_ms, .healthy_ms, .bytes] | map(select(. != null)) | all(n))
  and (.result != "passed" or ([.snapshot_age_seconds, .fetch_ms, .restore_ms, .verify_ms, .healthy_ms, .bytes] | all(. != null)))' "$dir/drill.json" >/dev/null \
  || fail "$dir/drill.json isn't a report of the format in docs/restore-drill-report.md"
jq -e --argjson now "$(date +%s)" '.result == "passed" and ((.collected | fromdateiso8601) > $now - 86400) and ((.collected | fromdateiso8601) < $now + 300)' "$dir/drill.json" >/dev/null \
  || fail "$dir/drill.json doesn't record a drill that passed in the last day"
docker ps -a --format '{{.Names}}' | grep -q '^taskto-restore-drill-' && fail "a container of the drill is left"
docker volume ls -q | grep -q '^taskto-restore-drill-' && fail "a volume of the drill is left"
echo OK
EOF
fi
```

## Optional app and skill gallery

Leave this off unless the operator supplied a trusted HTTPS directory and its
Ed25519 public key through an independent channel. In server settings, enter
`app_gallery_url` and `app_gallery_key`, keep public egress and confirm the
[verified change](../docs/gallery.md#changing-the-gallery-from-the-screen).
Restart the server during the agreed maintenance window. Open the app gallery
and refresh it. Check that the expected sequence appears and the catalog has
time left before expiry. The server never needs the signing key.

## Step 18: report

To whoever asked for the install, report: the mode, `TASKTO_VERSION`, the image digests from step 7,
the `/healthz` line, that every check printed `OK` (or which didn't, and why), and where
the owner's password is (`/etc/taskto/admin-password`, root-only). For the backups: the
`/healthz/backup` line from step 15, the drill's line from step 17, the time they run, and
that the repository's address and password are in `TASKTO_BACKUP_DIR` on your machine, for
the owner's password manager; or that backups are off, and why. For the updates: the channel
and the time, the `taskto-update --dry-run` line from step 16, and whether an alert address is set
(not the address); or that they are off, and why. No tokens, passwords,
repository addresses, private addresses or log excerpts with the setup token.

## Updates

Automatic, by default: step 16's `taskto-update` takes the newest release every night, with
a backup first; if the new version fails before it has started, it puts the old one back, and
if it fails after, it stops and alerts and you restore the backup (the [Rollback](#rollback)
section) ([docs/install.md](../docs/install.md#automatic-updates)). What it did is in
`/var/lib/taskto-update/status.json` and `journalctl -u taskto-update`. The manual steps
below are for a hold (`touch /etc/taskto/update.hold` stops the nightly runs; remove it to
go on), for what the updater leaves to a person (a release whose notes say
`manual-upgrade: true`, a version that changes `deploy/worker-firewall.sh`: run step 8 with
it first, then `taskto-update --to`; an interrupted or stopped update, below; a server that
isn't the version on record: [docs/install.md](../docs/install.md#automatic-updates)), and for
an install with updates off. A version before the updater (no `deploy/taskto-update.sh` or
`deploy/safety-check.sh`) is updated once by the steps below, which also install the updater
(step 16).

Migrations only go forward: once a newer version has started on the data, an older one
won't ([docs/install.md](../docs/install.md#upgrade-and-rollback)). So every update starts
with a backup on the VM, and a rollback means restoring it.

**The simple way**: on the VM, `sudo taskto-update --dry-run`, then `sudo taskto-update --to
vX.Y.Z` (or a full commit SHA). It does everything below, with the same checks and the same
automatic rollback, whatever the hold, the channel and the `manual-upgrade` marker say. It
refuses an older version than the one running.

**An updater from before it could add a volume** (`grep -q volumes_ok
/usr/local/sbin/taskto-update` finds nothing) refuses every version that has the
[removals log](../docs/install.md#the-removals-log), whose volume `taskto_removals-log` it doesn't
find: Server admin → Server health → Updates and backups says the new version's Compose settings couldn't be used
with this install, and `journalctl -u taskto-update -u taskto-update-request` names the volume. An
update never replaces the updater itself, so do this once, on the VM: make the volume, empty, as
Compose would,

```sh
sudo docker volume create --label com.docker.compose.project=taskto \
  --label com.docker.compose.volume=removals-log taskto_removals-log
```

then check and install the version by name, `VERSION` being its tag (`vX.Y.Z`) or, on the `main`
channel, its full commit SHA:

```sh
sudo taskto-update --dry-run --to VERSION
sudo taskto-update --to VERSION
```

Naming it matters for a release marked `manual-upgrade: true`: **Update now** and `taskto-update`
with no `--to` skip it, volume or not. Follow the notes of every marked release up to it first. Then
run step 16 again with the new version, which installs its updater.

**An updater from before the agent could be turned off in Server admin** (`grep -q
TASKTO_UPDATE_AGENT_OFF /usr/local/sbin/taskto-update` finds nothing) refuses every update while the
built-in agent is off, or will be after the next restart, and changes nothing: it would take the agent
for broken. Don't turn the agent off while such an updater is installing an update: it checks before it
starts, and one turned off after that stops the server. Run step 16 again
with the version the VM runs, which installs its updater.

**An updater from before the terminal worker had a published image** (`grep -q
TASKTO_UPDATE_TERMINAL_IMAGE /usr/local/sbin/taskto-update` finds nothing, and the check above finds
its line) refuses the version that brings that image and changes nothing: it would take the image for a
tag that moved. Run step 16 with that newer version, then update.

**The version the VM runs is the updater's, not your inputs file's.** After an automatic
update `~/.config/taskto-install.env` is behind: before you run any step again, set its
`TASKTO_VERSION` to what the VM runs (`ssh "$TASKTO_SSH" grep TASKTO_VERSION
/etc/taskto/install.env`). Step 1 would otherwise write the old version back.

**By hand**, for an install that doesn't use the updater:

1. Back up, on the VM, into a directory only root reads. The archive holds everything,
   `server.key` included:

   ```sh
   . ~/.config/taskto-install.env
   vm <<'EOF'
   . /etc/taskto/install.env
   install -d -m 700 /var/backups/taskto
   cd /srv/taskto
   f="/var/backups/taskto/before-update-from-$TASKTO_VERSION-$(date +%Y%m%d-%H%M%S).tar.gz"
   (umask 077; docker compose exec -T taskto taskto backup - </dev/null > "$f")
   ls -l "$f"
   EOF
   ```

2. Set `TASKTO_VERSION` in `~/.config/taskto-install.env` to the new tag.
3. Run steps 0, 1, 6, 7, 8 and 9, then 12, 13, 14 and 15, each with its check. (And step 16, to
   bring the updater itself to this version.)
4. The previous images stay on the VM until you remove them (`docker image prune -a`, once
   you won't roll back). Don't prune images while an update is blocked: the way back and a
   rollback need them (the updater's `taskto-update-rollback` tags don't protect an image from
   `docker image prune -a`, which removes every image no container uses, whatever its tags).

## Rollback

**The updater never restores data.** What it does when an update fails depends on whether the
new server had started (a new server may have migrated the data, which an older one can't read):

- *Before it started* (a failed check, the static safety check, a `docker compose up` that
  failed before the server's container ran): it puts the old files, `.env` and images back,
  starts the old version and checks it. The data was never touched. The release is recorded as
  failed and isn't tried again. Nothing to do; read the status to see why.
- *After it started*: it turns off the restart policies of the project's containers (`docker
  update --restart=no`, so a reboot can't start them), runs `docker compose stop` and checks
  that nothing runs, keeps the backup it took before, writes
  `/var/lib/taskto-update/blocked`, keeps `/var/lib/taskto-update/transaction` and fails the
  unit, with the status `stopped` (`stop-failed`, with an instruction to stop the stack by hand
  now, when it couldn't confirm the stop). Don't prune images while an update is blocked. The report (`/var/lib/taskto-update/status.json`, the journal,
  and the alert if step 16 set one) names the backup to restore. Nothing runs again, not even
  `--to`, until you have restored it and cleared the stop (below). If putting the old version
  back fails too (`rollback-failed`), the same. A run that was killed half way
  (`interrupted`) leaves the record too, and is put right the same way: the files in
  `/srv/taskto` may be on either version, so look, and the old ones are in
  `/var/lib/taskto-update/previous/`.

To go back to the version before, by hand, with the data from the backup taken before the
update (the updater's are `/var/backups/taskto/before-update-from-<old>-to-<new>-<time>.tar.gz`,
the last three kept; the exact file is in the report), anything written since is lost. Put a
hold first, or once cleared the next night's run takes the newer release again unless it was
the one that failed (a failed release isn't tried again by itself, but a newer one is):
`touch /etc/taskto/update.hold` on the VM.

1. Set `TASKTO_VERSION` back in `~/.config/taskto-install.env`, and run steps 0, 1, 6, 7 and 8.
2. Replace the data with the backup, on the VM. `BACKUP` is the file the report names. The
   data is the volume the update recorded (`.volume` in `/var/lib/taskto-update/transaction`,
   and `.subpath` when `/data` is a subdirectory of it; the report names them too), whatever
   its name. With no such record, the volume (and the subpath, if there is one) is the one the
   server's container has at `/data`, which the script looks up; if that can't be told either,
   set `VOLUME` (and `SUBPATH`) yourself. The volume is never removed: it may hold more than
   the data (a subpath leaves its other directories alone), and Docker can't mount a subpath
   that isn't there. The data in place is copied to a volume of its own, emptied, and the backup
   restored into it, where the server mounts it.

   ```sh
   . ~/.config/taskto-install.env
   vm <<'EOF'
   BACKUP=/var/backups/taskto/before-update-from-v0.1.0-20260101-030405.tar.gz
   cd /srv/taskto
   VOLUME= SUBPATH=   # only for a rollback with no record, when the lookup below can't tell
   TX=/var/lib/taskto-update/transaction
   RECORDED=$(jq -r '.volume // empty' "$TX" 2>/dev/null || true)
   if [ -n "$RECORDED" ]; then
     VOLUME=$RECORDED
     SUBPATH=$(jq -r '.subpath // empty' "$TX")
   fi
   if [ -z "$VOLUME" ]; then
     server=$(docker compose ps -aq taskto)
     VOLUME=$(docker inspect --format '{{range .Mounts}}{{if eq .Destination "/data"}}{{.Name}}{{end}}{{end}}' "$server")
     SUBPATH=$(docker inspect --format '{{range .HostConfig.Mounts}}{{if eq .Target "/data"}}{{with .VolumeOptions}}{{.Subpath}}{{end}}{{end}}{{end}}' "$server")
   fi
   [ -n "$VOLUME" ] || { echo "FAIL: no data volume: set VOLUME (and SUBPATH) to the server's /data"; exit 1; }
   [ -s "$BACKUP" ] || { echo "FAIL: no $BACKUP"; exit 1; }
   DATA="type=volume,src=$VOLUME,dst=/data${SUBPATH:+,volume-subpath=$SUBPATH}"
   KEPT="${VOLUME}_rolled_back_$(date +%Y%m%d%H%M%S)"
   docker compose down
   docker run --rm </dev/null --mount "$DATA" -v "$KEPT":/to alpine cp -a /data/. /to/
   docker run --rm </dev/null --mount "$DATA" alpine find /data -mindepth 1 -maxdepth 1 -exec rm -rf {} +
   docker compose run --rm --no-deps -T taskto restore - < "$BACKUP"
   EOF
   ```

   The command has no `-verify` because 1.0 doesn't know it and would refuse, with the data already
   emptied. When you go back to 1.1 or later, `restore -verify -` also
   [checks what was restored](../docs/install.md#restore).

   The restore reads the [removals log](../docs/install.md#the-removals-log) from the
   `taskto_removals-log` volume, which the rollback leaves alone (never remove or empty it), and
   makes again the removals made after the backup. A version from before the log doesn't read it;
   the next upgrade's first start does. If the restore refuses with a `removals_log_*` code,
   [docs/install.md](../docs/install.md#restore) says what each means; add `-without-removals-log`
   after `restore` only if you accept that the people removed since the backup come back.
   If it says `warning removals_left_no_admin`, a workspace has no admin left (the backup's admin
   was removed after it, and whoever replaced them isn't in the backup); with the server still
   stopped, give one back with `docker compose run --rm --no-deps taskto grant-admin -workspace ID
   EMAIL` for an account the backup holds (`-workspace 1` is the server's first workspace, whose
   admins are its operators), before step 9's `docker compose up -d`.

   The data you replaced is kept in a `<volume>_rolled_back_*` volume; remove it once
   you are sure. (`docker compose down` removes the containers the updater left stopped, and
   step 9's `docker compose up -d` makes them again with the Compose file's restart policies,
   which the updater turned off on the stopped ones.)
3. If the version you go back to is from before account homes (the version that keeps each CLI
   account's files in a home of its own, [docs/install.md](../docs/install.md#upgrading-to-account-homes))
   and the CLI workers run in container mode, give the older worker a new, empty `cli-homes`
   volume, and keep the upgraded one aside, mounted by nothing: an older worker reads directories
   by user number and must never see the homes. Before step 9, with everything still down from
   step 2. The volume is the Compose project's `cli-homes`, as the Compose file names it (the
   containers that mounted it are gone by now); set `HOMES` yourself only if that can't tell:

   ```sh
   . ~/.config/taskto-install.env
   vm <<'EOF'
   cd /srv/taskto
   HOMES=   # only when the lookup below can't tell
   if [ -z "$HOMES" ]; then
     HOMES=$(docker compose --profile cli config --format json | jq -r '.volumes["cli-homes"].name // empty')
   fi
   [ -n "$HOMES" ] || { echo "FAIL: no cli-homes volume: set HOMES to the worker's /homes volume"; exit 1; }
   docker volume inspect "$HOMES" >/dev/null || { echo "FAIL: no volume $HOMES"; exit 1; }
   docker run --rm </dev/null -v "$HOMES":/from -v "${HOMES}_kept_$(date +%Y%m%d%H%M%S)":/to alpine cp -a /from/. /to/
   docker run --rm </dev/null -v "$HOMES":/homes alpine find /homes -mindepth 1 -maxdepth 1 -exec rm -rf {} +
   EOF
   ```

   The worker's volume is then empty (it is kept, emptied, as the data's is); people sign in to
   their CLIs again on the older version. Upgrading this rolled-back data again does **not** bring
   the kept volume back: that database has no account identities or installation, and gets new
   ones the kept homes don't have, so after the next upgrade people sign in to their CLIs once
   more, on the empty volume. The kept volume is usable only with the upgraded server's own backup,
   the one from right before this rollback: restore that backup instead of upgrading again if you
   want the homes, and give it the kept volume. Keep it detached until you have decided.
4. Run step 9, then 12, 13, 14 and 15.
5. Clear the stop, once the old version runs and the data is right. This removes the record
   and the marker, if the server is healthy and answers as the version in `/srv/taskto/.env`
   (it refuses otherwise, and says why); the release that failed is then not tried again by
   itself. Or, if you would rather, remove `/var/lib/taskto-update/transaction` and
   `/var/lib/taskto-update/blocked` yourself.

   ```sh
   . ~/.config/taskto-install.env
   vm <<'EOF'
   /usr/local/sbin/taskto-update --clear-block
   EOF
   ```

   If you finished the update the other way (the new version is right, and you made it run),
   set `TASKTO_VERSION` to it in both files, check it, and clear the stop the same way.

## Backups

Steps 15 and 17 set them up and prove a restore. After that:

- The schedule runs by itself; admins see how it does in **Server admin → Server health → Updates and backups**, and
  `/healthz/backup` answers `503` once a night, or with `TASKTO_BACKUP_EVERY` an interval, is missed. An update pulls the new backup image
  with the others (the updater does, or step 7), and restarts the schedule on it (the updater's
  `docker compose up`, or step 9). The updater's own backups in `/var/backups/taskto` are
  never the scheduled ones, and it never touches those.
- Run the drill (step 17) every month: turn its timer on ([docs/install.md](../docs/install.md#restore-drill-report)), or run it by hand every few months.
- Only the backup host's prune job (`deploy/backup-host/`) deletes snapshots; nothing on
  the VM can ([docs/install.md](../docs/install.md#3-removing-old-snapshots-on-the-backup-host-only)).
- To move the backups' time or make them hourly, change `TASKTO_BACKUP_AT` or `TASKTO_BACKUP_EVERY` and
  run steps 0, 1, 6 and 9.
- To recover after losing the VM, follow [docs/recovery.md](../docs/recovery.md): it starts with
  proof that the old VM is stopped, uses this runbook's steps for the new one without starting an
  empty server, and restores with the same `TASKTO_BACKUP_DIR` (the repository's address and
  password, kept off the VM for this). Read its "Before you need it" now.
