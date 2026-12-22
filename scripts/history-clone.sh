#!/usr/bin/env bash
#
# Sourced, never run: where a history script finds its corpus, shared by
# cost-study.sh, rolling-origin.sh, history-labels.sh and new-codebases.sh. A ladder corpus takes
# its URL and pin from the bench manifest, the one place they are written down.
# Any other repository is named on the command line, so a study can read a
# codebase the ladder does not hold without adding a rung to it.
#
# The caller sets MODULE, CORPUS and HIST first.

# manifest_field <Field>: $CORPUS's value in the ladder manifest, else nothing.
manifest_field() {
  awk -v n="\"$CORPUS\"" -v f="$1" \
    '$0 ~ "Name:" && index($0, n) {on=1} on && $0 ~ f":" {gsub(/[",]/, "", $2); print $2; exit}' \
    "$MODULE/internal/bench/corpora.go"
}

# history_clone <url> <pin>: a full-history clone at $HIST that holds the pin.
# --no-checkout: these scripts read objects, never the working tree, and a
# checkout is where Windows fails — moby's testdata paths exceed MAX_PATH.
history_clone() {
  if [ ! -d "$HIST/.git" ]; then
    echo "cloning full history of $CORPUS into $HIST" >&2
    mkdir -p "$(dirname "$HIST")"
    git clone -q --no-checkout "$1" "$HIST"
  elif ! git -C "$HIST" cat-file -e "$2^{commit}" 2>/dev/null; then
    git -C "$HIST" fetch -q origin
  fi
  if ! git -C "$HIST" cat-file -e "$2^{commit}" 2>/dev/null; then
    echo "$CORPUS: $HIST does not hold the pin $2" >&2
    return 1
  fi
}

# history_before <commit> <date or epoch>: the latest first-parent ancestor of
# commit, itself included, committed at or before then. Nothing when there is
# none. Every T in the outcome studies is this.
history_before() {
  git -C "$HIST" rev-list --first-parent -1 --before="$2" "$1"
}
