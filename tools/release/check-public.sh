#!/bin/bash
# Refuses a repository that isn't fit to publish: private words, local paths, home addresses, tokens. It reads
# what git tracks now and everything that was ever committed, messages included, because the history is public too.
#   tools/release/check-public.sh [--need-words]
# The publisher's own private words come from a file outside the repository (private-words.sh).
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"; cd "$here/../.."
. "$here/private-words.sh"
need=0; [ "${1:-}" != --need-words ] || need=1
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
export LC_ALL=C
git grep -I -h -e '' -- . > "$tmp/now"
git log --all -p --format='%an %ae %cn %ce%n%B' > "$tmp/history"
fail=0
look() { # look WHAT <grep options>: says where, never what
  local what=$1; shift
  for part in now history; do
    n=$(grep -a -i -c "$@" "$tmp/$part" || true)
    [ "$n" = 0 ] || { echo "✗ $what: $n lines in the $([ $part = now ] && echo files || echo history)"; fail=1; }
  done
}
# The [brackets] keep each pattern from matching its own line.
look "a home folder or disk" -E -e '/User[s]/[a-z0-9]' -e '/Volume[s]/[a-z0-9]' -e '[a-z]:\\User[s]\\[a-z0-9]'
look "a 10.x address" -E -e '(^|[^0-9.])10[.][0-9]+[.][0-9]+[.][0-9]+([^0-9.]|$)'
look "a personal e-mail address" -E -e '@(gmail|googlemail|icloud|me|mac|outlook|hotmail|live|yahoo|gmx|proton|protonmail)[.][a-z]'
look "a token" -E -e '(token|secret)["'"'"' :=]+[0-9a-f]{40,}'
need_words "$need"
private_words source > "$tmp/words"
[ ! -s "$tmp/words" ] || look "a private word" -F -f "$tmp/words"
[ "$fail" = 0 ] || exit 1
echo "✓ fit to publish ($(git ls-files | wc -l | tr -d ' ') files, $(git rev-list --all --count) commits)"
