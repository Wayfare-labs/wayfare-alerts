#!/usr/bin/env bash
# Runs publish-feed.sh against a repository on this disk.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
remote=$tmp/remote.git
git init --quiet --bare "$remote"
commits() { git -C "$remote" rev-list --count feed; }
want() { [ "$1" = "$2" ] || { echo "FAIL: $3: got $1, want $2" >&2; exit 1; }; }

echo '<feed>1</feed>' >"$tmp/a"
"$here/publish-feed.sh" "$tmp/a" "$remote"
want "$(commits)" 1 "the first feed makes the branch"
"$here/publish-feed.sh" "$tmp/a" "$remote"
want "$(commits)" 1 "the same feed makes no commit"
echo '<feed>2</feed>' >"$tmp/a"
"$here/publish-feed.sh" "$tmp/a" "$remote"
want "$(commits)" 2 "a new feed is added after the old one"
want "$(git -C "$remote" show feed:feed.atom)" '<feed>2</feed>' "the branch holds the new feed"

echo '<feed>' >"$tmp/a"
if "$here/publish-feed.sh" "$tmp/a" "$remote" 2>/dev/null; then want published refused "half a feed"; fi
echo '<feed>3</feed>' >"$tmp/a"
if "$here/publish-feed.sh" "$tmp/a" "$tmp/nowhere" 2>/dev/null; then want published refused "no remote"; fi
want "$(commits)" 2 "a refusal changes nothing"
echo "publish-feed: ok"
