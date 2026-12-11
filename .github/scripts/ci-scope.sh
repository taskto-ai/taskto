#!/bin/sh
# Which halves of CI a pull request needs, from the paths it changes (one per line on stdin).
# Prints "go=<true|false>" and "web=<true|false>", for $GITHUB_OUTPUT.
#
# A path that is only Go (or only the web app) needs only that half. Anything this script
# doesn't name runs both, and so does an empty list. The two trees read each other's files,
# so those files run both halves:
#   - the web tests and i18n check read these Go files (cmd/taskto/ci_scope_test.go checks
#     that every Go file they read is listed here);
#   - the Go tests read the web app's translations and generated types, the agent's files
#     and the docs.
set -eu

go=false
web=false

while IFS= read -r path; do
  case "$path" in
    .github/* | CONTRIBUTING.md | cmd/taskto/ci_gate_test.go | cmd/taskto/ci_scope_test.go)
      web=true
      ;;
    web/src/api.gen.ts | web/src/i18n/locales/*)
      go=true
      web=true
      ;;
    web/*)
      web=true
      ;;
    agent/*)
      go=true
      web=true
      ;;
    docs/install.md)
      go=true
      web=true
      ;;
    docs/* | *.md)
      go=true
      ;;
    internal/apierr/codes.go | internal/auth/locale.go | internal/audit/schema.go | internal/serversettings/registry.go | internal/serversettings/defaults_test.go | internal/apps/data_sources.go)
      go=true
      web=true
      ;;
    internal/apps/testdata/* | internal/apps/templates/* | internal/desk/testdata/* | internal/datasource/testdata/* | internal/conversations/testdata/* | internal/agenttools/*)
      go=true
      web=true
      ;;
    internal/* | cmd/* | deploy/*)
      go=true
      ;;
    *)
      go=true
      web=true
      ;;
  esac
done

if [ "$go" = false ] && [ "$web" = false ]; then
  go=true
  web=true
fi

echo "go=$go"
echo "web=$web"
