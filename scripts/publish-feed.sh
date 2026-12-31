#!/usr/bin/env bash
# Commits FILE as feed.atom on the `feed` branch of REMOTE, if it changed.
#
#   scripts/publish-feed.sh FILE REMOTE
#
# The branch holds nothing but the feed. It is never force-pushed: if somebody
# else pushed first, this fails and the next run tries again.
set -euo pipefail
file=$(realpath "$1") remote=$2
grep -q '</feed>' "$file" || { echo "publish-feed: $file is not a finished feed" >&2; exit 1; }

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
git init --quiet --initial-branch=feed "$work"
cd "$work"
git config user.name 'github-actions[bot]'
git config user.email '41898282+github-actions[bot]@users.noreply.github.com'

# Asking what exists is separate from fetching it, so that a network failure is
# not mistaken for a branch that is not there yet.
heads=$(git ls-remote "$remote" refs/heads/feed)
if [ -n "$heads" ]; then
  git fetch --quiet --depth 1 "$remote" refs/heads/feed
  git reset --quiet --hard FETCH_HEAD
fi
cp "$file" feed.atom
git add feed.atom
if git rev-parse --quiet --verify HEAD >/dev/null && git diff --cached --quiet; then
  echo "publish-feed: nothing new"
  exit 0
fi
git commit --quiet --message "Update the alert feed"
git push --quiet "$remote" HEAD:refs/heads/feed
echo "publish-feed: published"
