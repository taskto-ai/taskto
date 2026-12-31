#!/bin/sh
# One changed path per line, relative to the checkout. Combine the requirements
# of both sides of renames and of every change in a merge group.
set -eu

go=false
web=false
e2e=false
golint=false
race=false
windows=false
agent=false
isolation=false
service=false
network=false
install=false
backup=false

# A production change can affect every test that runs the server. The web
# checks also read specific Go files, guarded by cmd/taskto/ci_scope_test.go.
server() {
  go=true
  golint=true
  e2e=true
  race=true
  windows=true
  agent=true
  isolation=true
  service=true
  network=true
  install=true
  backup=true
}

# Shared helpers and fixtures can affect any test of their package.
go_test() {
  go=true
  golint=true
  case "$1" in
    internal/serversettings/defaults_test.go | internal/apps/testdata/* | internal/desk/testdata/* | internal/datasource/testdata/* | internal/conversations/testdata/* | internal/credscan/testdata/* | internal/mention/testdata/* | internal/whiteboard/scene/testdata/* | internal/speech/testdata/*) web=true ;;
  esac
  case "$1" in
    internal/cliaccounts/*) race=true; agent=true ;;
    internal/conversations/*) race=true; agent=true ;;
    internal/agentrt/*) agent=true; windows=true ;;
    internal/providers/* | internal/routines/*) agent=true ;;
    cmd/taskto/*) agent=true; backup=true; windows=true ;;
    internal/cliworker/*) isolation=true; windows=true ;;
    internal/nodes/*agent_it_*) agent=true; isolation=true; service=true; windows=true ;;
    internal/nodes/*) isolation=true; service=true; windows=true ;;
    internal/win*/* | internal/privcheck/* | internal/browser/* | internal/nodefolders/*) windows=true ;;
  esac
}

docs=true
seen=false
while IFS= read -r path; do
  seen=true
  case "$path" in
    docs/*.md | README.md | CONTRIBUTING.md | CODE_OF_CONDUCT.md | SECURITY.md | AGENTS.md | CLAUDE.md) ;;
    *) docs=false ;;
  esac
  case "$path" in
    .github/*)
      server
      web=true
      ;;
    web/src/api.gen.ts | web/src/api.ts | web/src/settings/serverSettings.gen.ts | web/src/i18n/locales/* | web/src/desktopPanel/locales/* | web/src/settings/areas.ts | web/src/palette/actions.ts | web/src/routePath.ts | web/src/routines/RoutinesPage.tsx)
      go=true
      web=true
      e2e=true
      ;;
    web/src/*.test.ts | web/src/*.test.tsx)
      web=true
      ;;
    web/*)
      web=true
      e2e=true
      ;;
    agent/*)
      go=true
      web=true
      agent=true
      ;;
    docs/install.md | docs/configuration.md)
      go=true
      web=true
      ;;
    deploy/worker-firewall.sh | deploy/worker-network-test.sh)
      go=true
      network=true
      ;;
    deploy/install-start-test.sh)
      go=true
      install=true
      ;;
    deploy/*)
      go=true
      ;;
    desktop/panel/*)
      go=true
      golint=true
      web=true
      ;;
    desktop/*)
      go=true
      golint=true
      ;;
    .golangci.yml)
      golint=true
      ;;
    internal/loadtest/* | cmd/taskto-load/*)
      go=true
      golint=true
      agent=true
      backup=true
      ;;
    internal/apierr/codes.go | internal/auth/locale.go | internal/audit/actions.go | internal/audit/schema.go | internal/serversettings/registry.go | internal/apps/data_sources.go | internal/apps/templates/* | internal/agenttools/tools.json | internal/mail/locales/* | internal/starterpacks/bundled/*)
      server
      web=true
      ;;
    internal/cliaccounts/budget.go | internal/cliaccounts/nodewait.go | internal/cliaccounts/turns.go | internal/cliworker/nodehandler.go | internal/cliworker/nodeworker.go | internal/cliworker/permissions.go | internal/cliworker/turn.go | internal/cliworker/worker.go)
      server
      web=true
      ;;
    internal/webui/placeholder/* | internal/webui/dist/* | internal/appguide/topics/*)
      server
      ;;
    internal/*/testdata/* | cmd/*/testdata/*)
      go_test "$path"
      ;;
    internal/*_windows.go | cmd/*_windows.go | internal/*_windows_test.go | cmd/*_windows_test.go)
      windows=true
      ;;
    internal/*_darwin.go | cmd/*_darwin.go | internal/*_darwin_test.go | cmd/*_darwin_test.go)
      golint=true
      ;;
    internal/*_test.go | cmd/*_test.go)
      go_test "$path"
      ;;
    docs/* | *.md)
      go=true
      ;;
    internal/agenttools/*)
      server
      web=true
      ;;
    internal/* | cmd/*)
      server
      ;;
    *)
      server
      web=true
      ;;
  esac
done

# Quick checks still use the web flag to install the JS tools in lint.
# An empty diff and a push to main take the full suite.
quick=false
if [ "$seen" = false ]; then
  server
  web=true
elif [ "${1:-ready}" = draft ] || { [ "${1:-ready}" = ready ] && [ "$docs" = true ]; }; then
  quick=true
  go=false
  e2e=false
  golint=false
  race=false
  windows=false
  agent=false
  isolation=false
  service=false
  network=false
  install=false
  backup=false
fi

echo "quick=$quick"
echo "go=$go"
echo "web=$web"
echo "e2e=$e2e"
echo "golint=$golint"
echo "race=$race"
echo "windows=$windows"
echo "agent=$agent"
echo "isolation=$isolation"
echo "service=$service"
echo "network=$network"
echo "install=$install"
echo "backup=$backup"
