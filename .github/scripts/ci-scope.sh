#!/bin/sh
# Which halves of CI a pull request needs, from the paths it changes (one per line on stdin).
# Prints "go=<true|false>", "web=<true|false>" and "e2e=<true|false>", for $GITHUB_OUTPUT:
#   go   the Go tests and the jobs that run Go code;
#   web  the web app's and the agent's typecheck, build and tests;
#   e2e  the end to end tests, which run the browser against the server built with the web app
#        in it, so they need what the web app needs and also every file the server is built
#        from (its Go code, its embedded files and its migrations).
#
# A path that is only Go test code, a doc or a deploy script needs only the Go half. Anything
# this script doesn't name runs everything, and so does an empty list. The two trees read
# each other's files, so those files run both halves:
#   - the web tests and i18n check read these Go files (cmd/taskto/ci_scope_test.go checks
#     that every Go file they read is listed here);
#   - the Go tests read the web app's translations and generated types, the agent's files
#     and the docs.
set -eu

go=false
web=false
e2e=false

while IFS= read -r path; do
  case "$path" in
    .github/*)
      go=true
      web=true
      e2e=true
      ;;
    web/src/api.gen.ts | web/src/settings/serverSettings.gen.ts | web/src/i18n/locales/*)
      go=true
      web=true
      e2e=true
      ;;
    web/*)
      web=true
      e2e=true
      ;;
    agent/*)
      go=true
      web=true
      e2e=true
      ;;
    docs/install.md | docs/configuration.md)
      go=true
      web=true
      ;;
    docs/* | *.md)
      go=true
      ;;
    internal/apierr/codes.go | internal/auth/locale.go | internal/audit/schema.go | internal/serversettings/registry.go | internal/apps/data_sources.go | internal/apps/templates/* | internal/agenttools/* | internal/mail/locales/*)
      go=true
      web=true
      e2e=true
      ;;
    internal/webui/placeholder/* | internal/webui/dist/*)
      go=true
      e2e=true
      ;;
    internal/serversettings/defaults_test.go | internal/apps/testdata/* | internal/desk/testdata/* | internal/datasource/testdata/* | internal/conversations/testdata/* | internal/credscan/testdata/*)
      go=true
      web=true
      ;;
    *_test.go | */testdata/* | deploy/*)
      go=true
      ;;
    internal/* | cmd/*)
      go=true
      e2e=true
      ;;
    *)
      go=true
      web=true
      e2e=true
      ;;
  esac
done

if [ "$go" = false ] && [ "$web" = false ] && [ "$e2e" = false ]; then
  go=true
  web=true
  e2e=true
fi

echo "go=$go"
echo "web=$web"
echo "e2e=$e2e"
