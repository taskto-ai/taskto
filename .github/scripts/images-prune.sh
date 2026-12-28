#!/usr/bin/env bash
# Deletes the container images of main's earlier commits from the GitHub Container Registry, so
# that only the images of main's head and of the releases (v* tags) are kept. Run once a day by
# .github/workflows/images-prune.yml (docs/install.md#prebuilt-images).
#
# It deletes nothing at all unless main's head has passed CI and has its image in every package:
# until then, an earlier commit's images are what a server that follows main can install.
# It deletes only a version whose every tag is a full commit SHA and that was published before
# the head's own image, so the head's, and that of a commit merged while this runs, are left alone. A version with a release's tag, any other tag, or no tag is never deleted.
#
# Environment:
#   GH_TOKEN       a token that may delete the packages (the workflow's own GITHUB_TOKEN)
#   GH_REPO        owner/repository, the owner being the organisation the packages belong to
#   DRY_RUN        true: say what would be deleted, and delete nothing
#   PAUSE_SECONDS  between two deletions (default 1), to stay within GitHub's limits
set -euo pipefail
export LC_ALL=C

packages="taskto taskto-cli-worker taskto-backup taskto-oauth-broker taskto-terminal"
owner=$(printf '%s' "${GH_REPO:?}" | cut -d/ -f1 | tr '[:upper:]' '[:lower:]')
sha='^[0-9a-f]{40}$'
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

read_head() { gh api "repos/$GH_REPO/git/ref/heads/main" --jq .object.sha; }
head=$(read_head)
[[ $head =~ $sha ]] || { echo "::error::can't read main's head"; exit 1; }
passed=$(gh api "repos/$GH_REPO/actions/workflows/ci.yml/runs?head_sha=$head&event=push&status=success" --jq .total_count)
if ! [ "$passed" -ge 1 ]; then
	echo "CI hasn't passed on main's head, $head: nothing is deleted"
	exit 0
fi

# Every package is read, and has main's head, before anything is deleted from any of them.
for p in $packages; do
	gh api --paginate "orgs/$owner/packages/container/$p/versions?per_page=100" \
		--jq '.[] | {id, created_at, tags: .metadata.container.tags}' >"$work/$p"
	since=$(jq -rs --arg head "$head" '[.[] | select(.tags | index($head)) | .created_at] | first // ""' "$work/$p")
	if [ -z "$since" ]; then
		echo "$p has no image of main's head, $head: nothing is deleted"
		exit 0
	fi
	jq -r --arg sha "$sha" --arg since "$since" '
		select((.tags | length) > 0 and all(.tags[]; test($sha)) and .created_at < $since)
		| "\(.id) \(.tags[0])"' "$work/$p" >"$work/$p.old"
done

# A commit merged since the head was read may have published an image before the head's own, which
# then looks like an earlier commit's: main has moved by then, so the next run does it.
if [ "$(read_head)" != "$head" ]; then
	echo "main moved while the images were read: nothing is deleted"
	exit 0
fi

failed=0
for p in $packages; do
	echo "$p: $(wc -l <"$work/$p.old") of $(wc -l <"$work/$p") images are of earlier commits"
	while read -r id tag; do
		echo "$p:$tag (version $id)"
		[ "${DRY_RUN:-false}" != true ] || continue
		if ! gh api --method DELETE "orgs/$owner/packages/container/$p/versions/$id" >/dev/null </dev/null; then
			echo "::warning::can't delete $p:$tag"
			failed=$((failed + 1))
		fi
		sleep "${PAUSE_SECONDS:-1}"
	done <"$work/$p.old"
done
[ "$failed" -eq 0 ] || { echo "::error::$failed images couldn't be deleted"; exit 1; }
