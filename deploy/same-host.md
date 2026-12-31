# Install TaskTo beside an existing reverse proxy

Keep the panel in charge of ports 80 and 443, certificates and routing. Run TaskTo as a
separate Compose project in `/srv/taskto`. The proxy sends traffic to
`http://taskto-upstream:8080` on a dedicated Docker network. The host updater uses
`127.0.0.1:8080` (or the loopback port you select) and checks the public HTTPS address too. No new public port is needed.

This guide covers one Linux server. The commands in this file run as root **on that
server**. The numbered steps in the [installation runbook](INSTALL.md) run from your
checkout over SSH. Back up the proxy configuration first and pick a maintenance window.
Changing the proxy's networks can briefly interrupt every site it serves. Record a working
URL on another site so you can check it again.

## Before you start

- Point the TaskTo hostname at the existing proxy. The host itself must resolve it and
  reach it over HTTPS. Keep the existing HTTP redirect and certificate resolver.
- Check the [sizing guide](../docs/sizing.md) for spare RAM, CPU and disk alongside the
  panel. Allow room for a second set of images and a backup. Use the panel's Docker
  installation. Leave its daemon, firewall rules and other Compose projects in place.
- Check that `/srv/taskto`, the Compose project name `taskto`, the network name
  `taskto-edge`, the bridge name `taskto-worker` and the chosen loopback port are free. Compare
  `ip route` and Docker's networks with TaskTo's default `172.29.80.0/24` and the subnet
  below. Choose non-overlapping addresses before continuing.
- Confirm the server has Bash, curl, jq, OpenSSL, CA certificates, iptables, systemd
  and the Docker Compose plugin. Keep the panel on its supported versions and check
  that the host receives security updates.
- Check both Compose commands. Some packages support waiting on `up` alone. The updater
  uses `start` for the new version and for rollback. Docker Compose 5.8.1 passed both
  checks in the test installation. Ubuntu's Compose 2.40.3 lacked the second flag.

```sh
docker compose up --help | grep -- --wait-timeout
docker compose start --help | grep -- --wait-timeout
ss -Hltn 'sport = :8080 or sport = :18080 or sport = :8081'
docker network ls
```

Both flag checks should print a match. If either flag is missing, upgrade the Compose
plugin through your panel's supported packages first. Choose a free loopback port.
Leave 8081 unused on the host. Step 13 checks that the CLI proxy stays inside the worker.

## Connect the proxy

Use **one** of the following layouts. Only TaskTo and the reverse proxy belong on this
network. Never attach TaskTo to the panel's general application network. Keep the CLI
worker on its own bridge with the [worker firewall](INSTALL.md#step-8-the-workers-network).
TaskTo and the worker need no Docker socket.

### Standalone Traefik

Create a bridge with its automatic address pool above the proxy's fixed IP.

```sh
docker network create --driver bridge --subnet 172.30.86.0/24 \
  --ip-range 172.30.86.128/25 taskto-edge
```

Add the following entries to Traefik's Compose configuration. Keep its existing networks
and mounts. If it previously had no networks listed, include `default: {}` as well.
Apply the change to the proxy service in its own project.

```yaml
services:
  traefik:
    networks:
      taskto-edge:
        ipv4_address: 172.30.86.10
networks:
  taskto-edge:
    external: true
```

Use `TASKTO_PROXY_IP=172.30.86.10`. The example route below uses the file provider. If
needed, mount a configuration directory read-only at `/dynamic` in Traefik and enable
`--providers.file.directory=/dynamic` and `--providers.file.watch=true`. Use your actual
HTTPS entry point, often `websecure`.

### Coolify with Traefik

Coolify 4.7.13 used port 8080 for its Traefik proxy. Keep that listener and set
`TASKTO_PORT=18080` for TaskTo. The upstream URL still uses 8080 inside Docker.

Create the bridge from the standalone instructions. Merge the same network entries into
the **existing** proxy configuration in Coolify, keeping the `coolify` network. With
the generated Compose file, the equivalent is to save just that network fragment as
`/data/coolify/proxy/docker-compose.override.yml` and run the following in that directory.
Merge with an existing override if present.

```sh
cd /data/coolify/proxy
docker compose config --quiet
docker compose up -d --wait
docker network inspect taskto-edge --format '{{range .Containers}}{{.Name}} {{.IPv4Address}}{{println}}{{end}}'
```

Check that `coolify-proxy` has `172.30.86.10`. Use `TASKTO_PROXY_IP=172.30.86.10`.
Place the route below in `/data/coolify/proxy/dynamic/taskto.yaml`. The tested proxy
used `https` and `letsencrypt`. A panel rebuild that supplies an explicit Compose file
can skip the override. Keep the network in the panel's saved proxy configuration and
repeat the address check after rebuilding.

### Easypanel

On a single-node Swarm, Easypanel runs Traefik as a service. A replacement task gets a
new IP. Give the proxy and TaskTo an overlay of their own. Check the service name first.

```sh
docker service ls
docker network create --driver overlay --attachable --subnet 172.30.87.0/28 taskto-edge
docker service update --network-add taskto-edge --detach=false easypanel-traefik
```

Use `TASKTO_PROXY_IP=172.30.87.0/28`. TaskTo trusts forwarded addresses from that whole
subnet, so keep other workloads off it. On the tested Easypanel installation with Traefik
3.7.13, the watched directory was `/etc/easypanel/traefik/config/`, the entry point
was `https` and the resolver was `letsencrypt`. Leave `main.yaml` under panel control.
After a panel upgrade, check the service still has the network and reattach it if the
panel recreated the service without it.

## Install TaskTo

1. Follow steps 0 and 1 of the [runbook](INSTALL.md), setting `TASKTO_MODE=local-proxy`,
   `TASKTO_LAN_IP=` and the `TASKTO_PROXY_IP` above. Use a version with a
   `local-proxy` updater. Set `TASKTO_PORT=18080` for Coolify or any host already using
   8080. Supply the public hostname as `TASKTO_DOMAIN`.
2. Skip the fresh-machine steps 2 through 4. Continue with steps 5 and 6.
   The override generated in step 6 joins only the server to `taskto-edge` and gives
   it the alias `taskto-upstream`. The bundled Caddy profile stays off.
3. If you want paired computers, add `TASKTO_PAIRED_COMPUTERS=true` to
   `/srv/taskto/.env` after step 6 and repeat that edit if you regenerate the file.
   See [paired computers](../docs/paired-computers.md).
4. Run steps 7 through 9. Skip step 10. There is no LAN listener to protect. Run the
   setup and checks in steps 11 through 13 over SSH. The owner can sign in through
   the browser and change the password once the public address passes step 14.
   Keep the panel’s management ports restricted to administrators.

## Route the whole hostname

Put a separate `taskto.yaml` in the proxy's watched directory. Replace the example
hostname, entry point and certificate resolver with those of a working site. For a
certificate already loaded by the proxy, use `tls: {}` instead of the resolver block.

```yaml
http:
  routers:
    taskto:
      rule: Host(`tasks.example.com`)
      entryPoints: [https]
      service: taskto
      tls:
        certResolver: letsencrypt
      middlewares: [taskto-headers]
  middlewares:
    taskto-headers:
      headers:
        stsSeconds: 31536000
  services:
    taskto:
      loadBalancer:
        servers:
          - url: http://taskto-upstream:8080
```

Keep the original host and the forwarded client address. Traefik handles WebSocket
upgrades automatically. Leave buffering off and keep the entire host on this route,
including `/node/connect`, `/node/tunnel` and conversation event streams. An extra
panel sign-in page on those paths prevents the computer from connecting.

## Check the installation and an update

```sh
cd /srv/taskto
docker network inspect taskto-edge --format '{{range .Containers}}{{.Name}} {{.IPv4Address}}{{println}}{{end}}'
docker compose port taskto 8080
port=$(docker compose port taskto 8080 | cut -d: -f2)
curl -fsS "http://127.0.0.1:$port/healthz" | jq '{status,version,agent}'
curl -fsS https://tasks.example.com/healthz | jq '{status,version,agent}'
```

Expect the proxy and server, plus Docker's own endpoints, on the private network.
Expect `127.0.0.1:8080` or `127.0.0.1:18080` for Coolify. Both responses must give the same
version and `ok`. Check the other site you recorded earlier. Run the public address
checks in step 14, then have the owner sign in and change the generated password as
described in step 11. Complete steps 15 through 18, including the backup, the host
updater and a restore drill.

Send a chat message that produces a long answer and check that text arrives while the
answer is still being written. With pairing enabled, pair a computer, confirm it and check
that it appears online. A successful pairing alone only tests HTTP.

For an available newer version, run `taskto-update --dry-run --to VERSION` first.
After checking the backup and the planned version, run `taskto-update --to VERSION`.
Repeat both health checks, the chat and the online check. A failed public check before
the update leaves the running server alone. If a change fails after startup, follow the
[rollback instructions](INSTALL.md#rollback) before clearing the block.

For a 502, check that the proxy still belongs to `taskto-edge` and that the server
has its alias. If the proxy change affects another site, remove just the new route and
restore the proxy's previous network settings. Leave TaskTo's data volumes intact.
