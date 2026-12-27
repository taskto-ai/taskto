# syntax=docker/dockerfile:1
#
# taskto.ai in one image: the Go server with the web app inside it, and the agent runtime's
# Node.js sidecar, which the server starts and supervises (-agent). See docs/install.md.
#
#   docker build -t taskto .
#
# The base images are pinned by tag and by digest (the multi-arch index), so a rebuild uses
# the same bases; bump both together. The runtime base is distroless: Node.js and nothing
# else, no shell or package manager, running as the nonroot user (65532).

# The JavaScript build: the web app, and the agent sidecar with its production dependencies.
# They have no native modules, so this runs on the build machine's platform for any target.
FROM --platform=$BUILDPLATFORM node:24.22.3-trixie-slim@sha256:af02d57b57719b9657a45199a79264a9437940cd55b3c7b3fc99615654f124a0 AS js
WORKDIR /src
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
COPY web/package.json web/
COPY web/zod-v3/ web/zod-v3/
COPY agent/package.json agent/
# The pnpm version is the one in package.json's packageManager, the single pin.
RUN npm install -g --no-fund --no-audit "pnpm@$(node -p "require('./package.json').packageManager.split('@')[1].split('+')[0]")" \
 && pnpm install --frozen-lockfile
COPY web/ web/
COPY agent/ agent/
# The web app's type check covers its tests, which share fixtures with the Go server: the
# catalog's test data and the bundled app templates (web/src/dockerfile.test.ts checks that
# every directory of internal/ the web app imports is copied here).
COPY internal/apps/testdata/ internal/apps/testdata/
COPY internal/apps/templates/ internal/apps/templates/
COPY internal/agenttools/ internal/agenttools/
# The web app is built knowing the release it belongs to, the same VERSION the Go build below
# reports, so a tab compares the server's replies with its own build and not with the first reply
# it happens to see (docs/pwa.md). Without a VERSION it does the latter.
ARG VERSION
RUN VITE_TASKTO_VERSION="$VERSION" pnpm run build \
 && pnpm --filter @taskto/agent deploy --prod --legacy /tmp/agent \
 && mkdir -p /out/data /out/removals-log /out/agent && cp -R /tmp/agent/package.json /tmp/agent/node_modules agent/dist /out/agent/

# The Go build, cross-compiled for the target platform, with the web app embedded.
FROM --platform=$BUILDPLATFORM golang:1.27.4-trixie@sha256:f18c3d73a184fb0582828510722e723b63a93f7188d11dd223d9be6f6880e65d AS go
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY --from=js /src/web/dist/ internal/webui/dist/
ARG TARGETOS TARGETARCH
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/taskto ./cmd/taskto \
 && CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -tags nospeechlib -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/taskto-backup ./cmd/taskto

# The CLI worker (docs/cli-workers.md), a second image: `docker build --target cli-worker`.
# Compose builds it for the cli profile. It runs the official Claude Code, Codex and Grok Build
# CLIs, and Antigravity, pinned with their sha256 in deploy/cli-workers.json, each user's as a Unix user of
# their own. Native binaries: no Node.js here. OpenCode is installed from the same pins for
# its account setup only; no conversation runs a turn on it yet.
FROM debian:trixie-slim@sha256:a72b4433de1cf7d6bae0c4cee74d0547f58601a643b3375f070c51600d63b6b2 AS cli-fetch
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl jq \
 && rm -rf /var/lib/apt/lists/*
COPY deploy/cli-workers.json deploy/cli-workers.sh /src/
ARG TARGETARCH
# A download whose sha256 isn't the manifest's fails the build.
RUN sh /src/cli-workers.sh install "$TARGETARCH" /out/bin

FROM debian:trixie-slim@sha256:a72b4433de1cf7d6bae0c4cee74d0547f58601a643b3375f070c51600d63b6b2 AS cli-worker
# What the CLIs' tools run: a shell, git, ripgrep, the usual tools. tini reaps orphans: a CLI's
# background process outlives it, and a PID 1 that never reaps leaves zombies.
# The agent browser (docs/agent-browser.md): Debian's Chromium (BSD-3-Clause and its third-party
# licences, in /usr/share/doc/chromium*/copyright), Xvfb and x11vnc (GPL-2.0), separate programs
# the worker starts as each user. /tmp/.X11-unix is root's and sticky, so no user can take it.
RUN apt-get update && apt-get install -y --no-install-recommends \
      bash ca-certificates curl git less openssh-client procps ripgrep tini unzip xz-utils \
      chromium fonts-liberation x11vnc xvfb \
 && rm -rf /var/lib/apt/lists/* \
 # No setuid or setgid programs: a CLI user must have nothing to escalate with.
 && find / -xdev -perm /6000 -type f -exec chmod a-s {} + \
 && mkdir -p /homes /run/taskto-cli /tmp/.X11-unix && chmod 711 /homes /run/taskto-cli && chmod 1777 /tmp/.X11-unix
COPY --from=cli-fetch /out/bin/ /usr/local/bin/
COPY --from=go /out/taskto /usr/local/bin/taskto
# Belt and braces: the worker builds each CLI's environment from nothing and sets these itself,
# OpenCode's included (internal/cliworker/opencodeguard.go). What stops a CLI updating itself is
# that the binaries are root-owned.
ENV DISABLE_AUTOUPDATER=1 GROK_DISABLE_AUTOUPDATER=1 OPENCODE_DISABLE_AUTOUPDATE=1
VOLUME /homes
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/taskto", "cli-worker"]

# The backup job, a second image: `docker build --target backup`. Compose builds it for the
# backup profile (docs/install.md#backups). restic stores each snapshot `taskto backup`
# makes in an append-only repository; the image's entrypoint is restic's. It runs as the
# server's user, to read the data volume, and makes a new volume owned by that user, as the
# server's image does, for a restore into a fresh one; the removals log's directory is there for
# the same reason, since either container may be the first to mount that volume. Its taskto is built with -tags
# nospeechlib: the speech loader needs glibc's libdl, which this Alpine image does not have.
FROM restic/restic:0.19.1@sha256:136600b6ff6843d61d355f7f71f460a166429f35de6fd11b568fece3c9a4d510 AS backup
COPY --from=go /out/taskto-backup /usr/local/bin/taskto
COPY --from=js --chown=65532:65532 --chmod=700 /out/data/ /data/
COPY --from=js --chown=65532:65532 --chmod=700 /out/removals-log/ /removals-log/
ENV TASKTO_DATA_DIR=/data \
    RESTIC_CACHE_DIR=/tmp/restic-cache
USER 65532:65532
VOLUME /data

# The OAuth broker's image (docs/oauth-broker.md), a fourth image: `docker build --target
# oauth-broker`. The broker is a subcommand of the one binary and needs none of the rest of the
# server's image: no Node.js, no agent runtime, no web app. This builds the binary without the
# web app (the Go build works without it) and without the speech loader, which needs glibc, and
# runs it on a static base with no shell, no libc and no package manager, as the nonroot user.
# It declares no volume: the broker keeps nothing on disk.
FROM --platform=$BUILDPLATFORM golang:1.27.4-trixie@sha256:f18c3d73a184fb0582828510722e723b63a93f7188d11dd223d9be6f6880e65d AS go-broker
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
ARG TARGETOS TARGETARCH
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -tags nospeechlib -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/taskto ./cmd/taskto

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5 AS oauth-broker
COPY --from=go-broker /out/taskto /app/bin/taskto
USER 65532:65532
ENTRYPOINT ["/app/bin/taskto", "oauth-broker"]

# The terminal worker (docs/cli-workers.md#isolated-terminal-worker), a fifth image: `docker build
# --target terminal`. Compose runs it beside the CLI worker: offline shells for the desk, with
# Bash, the base system's tools and a binary that has the terminals and nothing else of the
# server's. No setuid or setgid program, as in the CLI worker.
FROM --platform=$BUILDPLATFORM golang:1.27.4-trixie@sha256:f18c3d73a184fb0582828510722e723b63a93f7188d11dd223d9be6f6880e65d AS go-terminal
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY internal/ internal/
COPY cmd/terminal-worker/ cmd/terminal-worker/
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w" -o /out/taskto-terminal ./cmd/terminal-worker

FROM debian:bookworm-slim@sha256:e67eeead736ff7bbe258ef088bff683635c561b1fcfefad0806c1df4ab49ce0e AS terminal
RUN find / -xdev -perm /6000 -type f -exec chmod a-s {} + \
 && mkdir /terminal-homes /run/taskto-terminal && chmod 711 /run/taskto-terminal
COPY --from=go-terminal /out/taskto-terminal /usr/local/bin/taskto-terminal
ENTRYPOINT ["/usr/local/bin/taskto-terminal"]

FROM gcr.io/distroless/nodejs24-debian13:nonroot@sha256:6abfcb367ebc291572c774c1592a986be2ab26a2486f73093401327495a5962a
COPY --from=go /out/taskto /app/bin/taskto
COPY --from=js /out/agent/ /app/agent/
# The data directory belongs to the nonroot user, owner-only; a new volume mounted on it
# starts as a copy of it, with the same owner and mode. So does the removals log's directory
# (docs/install.md#the-removals-log), a volume of its own in compose.yaml.
COPY --from=js --chown=65532:65532 --chmod=700 /out/data/ /data/
COPY --from=js --chown=65532:65532 --chmod=700 /out/removals-log/ /removals-log/
ENV PATH=/app/bin:/nodejs/bin:/usr/local/bin:/usr/bin:/bin \
    TASKTO_ADDR=0.0.0.0:8080 \
    TASKTO_DATA_DIR=/data \
    TASKTO_AGENT_DEFAULT=true \
    TASKTO_AGENT_NODE=/nodejs/bin/node \
    TASKTO_AGENT_ENTRY=/app/agent/dist/index.js
USER 65532:65532
VOLUME /data
EXPOSE 8080
# No shell or curl in the image: Node.js asks /healthz.
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
  CMD ["/nodejs/bin/node", "-e", "fetch('http://127.0.0.1:8080/healthz').then(r => process.exit(r.ok ? 0 : 1), () => process.exit(1))"]
ENTRYPOINT ["/app/bin/taskto"]
