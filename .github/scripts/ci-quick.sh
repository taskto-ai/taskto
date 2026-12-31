#!/usr/bin/env bash
# Quick feedback in the lint job. The ready run checks the whole PR again.
# Bash 3.2 on macOS has no mapfile and treats empty arrays as unset.
set -eo pipefail
: "${RUNNER_TEMP:?}" "${WEB:?}" "${DRAFT:?}"
git diff --name-only --no-renames -z HEAD^1 HEAD > "$RUNNER_TEMP/quick-paths"
docs="$RUNNER_TEMP/doc-paths"
: > "$docs"
packages=()
slow=()
tests=()
web=()
agent=()
while IFS= read -r -d '' file; do
  case "$file" in
    */testdata/* | *_darwin.go | *_darwin_test.go | *_windows.go | *_windows_test.go) continue ;;
    docs/*.md)
      # Also find filepath.Join("..", "..", "docs", "api.md").
      printf '%s\n"docs", "%s"\n' "$file" "${file#docs/}" >> "$docs" ;;
    go.mod | go.sum) slow+=(./cmd/taskto) ;;
    cmd/*.go | internal/*.go)
      dir="./${file%/*}"
      case "$dir" in
        ./cmd/taskto | ./internal/apps | ./internal/cliworker | ./internal/db)
          slow+=("$dir")
          if [[ "$file" == *_test.go && -f "$file" ]]; then tests+=("$file"); fi ;;
        *) if compgen -G "$dir/*.go" > /dev/null; then packages+=("$dir"); fi ;;
      esac ;;
    web/*.test.ts | web/*.test.tsx)
      if [[ -f "$file" ]]; then web+=("./${file#web/}"); fi ;;
    agent/*.test.ts)
      if [[ -f "$file" ]]; then agent+=("./${file#agent/}"); fi ;;
  esac
done < "$RUNNER_TEMP/quick-paths"

# Run the tests in files naming a changed guide, including when a helper
# reads it. A missing guide is still in the diff. No match means prose only.
if [[ -s "$docs" ]]; then
  matches="$RUNNER_TEMP/doc-tests"
  git grep -Flz -f "$docs" -- 'cmd/*_test.go' 'internal/*_test.go' ':!cmd/taskto/ci_*_test.go' > "$matches" || [[ $? == 1 ]]
  if [[ -s "$matches" ]]; then
    files=()
    dirs=()
    while IFS= read -r -d '' file; do
      files+=("$file")
      dirs+=("./${file%/*}")
    done < "$matches"
    names=$(sed -nE 's/^func (Test[A-Za-z0-9_]+)\(.*/\1/p' "${files[@]}" | paste -s -d '|' -)
    [[ -n "$names" ]]
    go test -tags dbguard -run "^($names)$" "${dirs[@]}"
  fi
  if [[ "$WEB" == true ]]; then
    pnpm --filter @taskto/web exec vitest run src/settings/server.test.tsx
  fi
fi
if [[ "$DRAFT" != true ]]; then exit 0; fi

if (( ${#packages[@]} + ${#slow[@]} )); then
  go build -o "$RUNNER_TEMP/taskto" ./cmd/taskto
fi
if (( ${#slow[@]} )); then
  # Compile the slow packages and run tests from changed files only.
  pattern='^$'
  if (( ${#tests[@]} )); then
    names=$(sed -nE 's/^func (Test[A-Za-z0-9_]+)\(.*/\1/p' "${tests[@]}" | paste -s -d '|' -)
    pattern="^($names)$"
  fi
  go test -tags dbguard -short -timeout 8m -run "$pattern" "${slow[@]}"
fi
if (( ${#packages[@]} )); then
  # go list filters out build-tag-only directories. A missing dependency
  # or a broken package still fails the build or test.
  targets=$(go list -tags dbguard -e -f '{{if or .GoFiles .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' "${packages[@]}")
  if [[ -n "$targets" ]]; then
    unique=()
    while IFS= read -r target; do unique+=("$target"); done < <(sort -u <<< "$targets")
    go test -tags dbguard -short -timeout 10m "${unique[@]}"
  fi
fi
if [[ "$WEB" == true ]]; then
  pnpm run typecheck
  if (( ${#web[@]} )); then pnpm --filter @taskto/web exec vitest run "${web[@]}"; fi
  if (( ${#agent[@]} )); then pnpm --filter @taskto/agent exec vitest run "${agent[@]}"; fi
fi
