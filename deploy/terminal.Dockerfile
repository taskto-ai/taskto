FROM --platform=$BUILDPLATFORM golang:1.27.4-trixie@sha256:f18c3d73a184fb0582828510722e723b63a93f7188d11dd223d9be6f6880e65d AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY internal/ internal/
COPY cmd/terminal-worker/ cmd/terminal-worker/
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w" -o /out/taskto-terminal ./cmd/terminal-worker

FROM debian:bookworm-slim@sha256:e67eeead736ff7bbe258ef088bff683635c561b1fcfefad0806c1df4ab49ce0e
RUN find / -xdev -perm /6000 -type f -exec chmod a-s {} + \
 && mkdir /terminal-homes /run/taskto-terminal && chmod 711 /run/taskto-terminal
COPY --from=build /out/taskto-terminal /usr/local/bin/taskto-terminal
ENTRYPOINT ["/usr/local/bin/taskto-terminal"]
