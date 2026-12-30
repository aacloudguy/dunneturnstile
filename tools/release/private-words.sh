# Sourced by check-public.sh and check-built.sh: the publisher's own private words (names,
# accounts, machines). They stay out of this repository, because a public list of them
# would publish them. The file, one word or phrase per line:
#
#   ~/.config/dunnelearn/private-words.txt
#
#   # a comment
#   some name            looked for in the source and in the built apps
#   source: some word    looked for in the source only
WORDS_FILE="${DUNNE_PRIVATE_WORDS:-$HOME/.config/dunnelearn/private-words.txt}"

# need_words <0|1>: with 1, a missing or empty list is an error, not a note.
need_words() {
  if [ -f "$WORDS_FILE" ] && [ -n "$(private_words source)" ]; then return 0; fi
  if [ "$1" = 1 ]; then echo "✗ no private words in $WORDS_FILE (see tools/release/private-words.sh)" >&2; exit 1; fi
  echo "• no private word list here: checking the general patterns only"
}

# private_words <source|built>: the words for that check, one per line.
private_words() {
  [ -f "$WORDS_FILE" ] || return 0
  if [ "$1" = source ]; then sed -E 's/^source:[[:space:]]*//' "$WORDS_FILE"; else grep -v '^source:' "$WORDS_FILE" || true; fi \
    | tr -d '\r' | sed -E 's/[[:space:]]+$//' | grep -vE '^(#|$)' || true
}
