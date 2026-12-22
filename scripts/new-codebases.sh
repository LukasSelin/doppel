#!/usr/bin/env bash
#
# The study in examples/new-codebases.md, in the order its rules require:
#
#   scripts/new-codebases.sh select [-x "<owner>/<name>: <reason>"]...
#   scripts/new-codebases.sh judge
#   scripts/new-codebases.sh summary
#
# select walks frame.tsv in its fixed order and writes every decision to
# selection.tsv, until TARGET repositories are accepted or the frame ends. It
# reads commit counts, function counts and list lengths, never what happened to
# a pair. A run that is interrupted picks up at the next undecided repository.
# -x withdraws a repository nobody can clone, or one that cannot be run, and
# records why; the walk then takes the next in order. It refuses once any window
# of that repository is judged.
#
# judge ranks and judges every accepted window. It refuses while the document is
# a draft, while the selection is incomplete, and while selection.tsv or the
# code that judges differs from what is committed. A window over two hours or
# out of memory is recorded in not-run.tsv; any other failure stops the run.
# Windows already judged or recorded are skipped, so it can be re-run.
#
# summary is `historylabel repo-summary`, which prints nothing until every
# accepted window is judged or recorded.
#
# Like cost-study.sh and rolling-origin.sh, whose rules it applies unchanged,
# the git walk stays outside the doppel module.
#
# In the environment, for a rehearsal on other data: STUDY_DIR (where frame.tsv
# is and everything is written), STUDY_DOC, BASE_URL, TARGET, MAX_FUNCTIONS,
# UNIT_TIMEOUT, and DOPPEL_HISTORY as for the other scripts.
set -euo pipefail

usage() {
  echo "usage: $0 select [-x '<owner>/<name>: <reason>']... | judge | summary" >&2
  exit 2
}

MODULE=$(cd "$(dirname "$0")/.." && pwd)
CACHE=$(go env GOCACHE)/..
HIST_ROOT="${DOPPEL_HISTORY:-$CACHE/doppel-git-history}"
mkdir -p "$HIST_ROOT"
HIST_ROOT=$(cd "$HIST_ROOT" && pwd)
export DOPPEL_HISTORY="$HIST_ROOT"
# A repository that is gone must fail, not ask for a password.
export GIT_TERMINAL_PROMPT=0
STUDY_DIR=$(cd "${STUDY_DIR:-$MODULE/examples/new-codebases}" && pwd)
STUDY_DOC="${STUDY_DOC:-$MODULE/examples/new-codebases.md}"
BASE_URL="${BASE_URL:-https://github.com}"
TARGET="${TARGET:-30}"
MAX_FUNCTIONS="${MAX_FUNCTIONS:-20000}"
UNIT_TIMEOUT="${UNIT_TIMEOUT:-7200}"

# The pre-registered constants. MIN_UNIT is rolling-origin.sh's own admission
# rule, for the commits in a window and for the pairs doppel lists at its start.
CUTOFF="2026-12-01T00:00:00Z"
MIN_UNIT=100

FRAME="$STUDY_DIR/frame.tsv"
SELECTION="$STUDY_DIR/selection.tsv"
ROOTS="$STUDY_DIR/excluded-roots.tsv"
NOT_RUN="$STUDY_DIR/not-run.tsv"

. "$MODULE/scripts/history-clone.sh"

die() { echo "new-codebases: $*" >&2; exit 1; }

# corpus_of <owner>/<name>: the name its files take.
corpus_of() { printf '%s' "${1/\//__}"; }

# column <file> <key column> <key> <column>: one field, by header name.
column() {
  awk -F'\t' -v kc="$2" -v key="$3" -v c="$4" '
    NR == 1 { for (i = 1; i <= NF; i++) at[$i] = i; next }
    $at[kc] == key { print $at[c]; exit }' "$1"
}

accepted_count() { awk -F'\t' '$4 == "accepted"' "$SELECTION" | wc -l | tr -d ' '; }

# undecided: the frame rows with no decision yet, in order.
undecided() {
  awk -F'\t' 'NR == FNR { if (FNR > 1) done[$2] = 1; next }
    FNR > 1 && $6 == "-" && !($2 in done)' "$SELECTION" "$FRAME" | sort -t "$(printf '\t')" -k1,1n
}

# ---------------------------------------------------------------- select

# record <order> <repo> <decision> <reason>: one row, from the decision's
# variables. No field is ever empty: a tab-separated read would close the gap.
record() {
  printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s' "$1" "$2" "$(corpus_of "$2")" "$3" "$4" \
    "${WINDOWS:--}" "${PIN:--}" "${PIN_DATE:--}" "${FUNCTIONS:--}" >> "$SELECTION"
  local k
  for k in 1 2 3; do
    printf '\t%s\t%s\t%s' "${T[$k]:--}" "${COMMITS[$k]:--}" "${PAIRS[$k]:--}" >> "$SELECTION"
  done
  printf '\t%s\n' "${ROOT_LIST:--}" >> "$SELECTION"
  echo "$2: $3$([ "$4" = - ] || echo ", $4")" >&2
}

# excluded_roots: the root commits of every repository the frame leaves out and
# of every ladder rung, once, so a candidate that began as a fork of one is
# seen. The clones hold commits only.
excluded_roots() {
  [ -f "$ROOTS" ] || printf 'repo\troot\n' > "$ROOTS"
  local repo url dir
  {
    awk -F'\t' 'NR > 1 && $6 != "-" { print $2 }' "$FRAME"
    awk '/Repo:/ { gsub(/[",]/, "", $2); sub(/^https:\/\/github.com\//, "", $2); sub(/\.git$/, "", $2); print $2 }' \
      "$MODULE/internal/bench/corpora.go"
  } | sort -u > "$WORK/excluded"
  while read -r repo; do
    grep -q "^$repo	" "$ROOTS" && continue
    url="$BASE_URL/$repo"
    dir="$WORK/roots"
    echo "reading the root commits of $repo" >&2
    git clone -q --bare --filter=tree:0 "$url" "$dir" || die "could not clone $repo"
    git -C "$dir" rev-list --max-parents=0 HEAD | sort | sed "s|^|$repo	|" >> "$ROOTS"
    rm -rf "$dir"
  done < "$WORK/excluded"
}

# shared_root: "<sha> <repo>" for the first of $ROOT_LIST that an excluded or an
# accepted repository also has.
shared_root() {
  {
    awk -F'\t' 'NR > 1 { print $2, $1 }' "$ROOTS"
    awk -F'\t' 'NR > 1 && $4 == "accepted" { n = split($NF, r, ","); for (i = 1; i <= n; i++) print r[i], $2 }' "$SELECTION"
  } | awk -v mine="$ROOT_LIST" 'BEGIN { n = split(mine, m, ","); for (i = 1; i <= n; i++) want[m[i]] = 1 }
    $1 in want { print; exit }'
}

# admission <commit> <function limit>: sets N_FUNCTIONS and N_PAIRS for the tree.
admission() {
  local wt="$WORK/tree" out="$WORK/admission.json" ok=0
  rm -f "$out"
  git -C "$HIST" -c core.longpaths=true worktree add --detach -q "$wt" "$1"
  (cd "$MODULE/internal/bench" && DOPPEL_BENCH_ADMISSION_AT="$wt" DOPPEL_BENCH_ADMISSION_OUT="$out" \
    DOPPEL_BENCH_ADMISSION_MAX="$2" "$WORK/bench.test" -test.run '^TestAdmissionAt$' -test.timeout 120m) \
    > "$WORK/admission.log" 2>&1 && ok=1
  git -C "$HIST" worktree remove --force "$wt"
  if [ "$ok" -eq 0 ] || [ ! -s "$out" ]; then
    cat "$WORK/admission.log" >&2
    die "$REPO: could not count the tree at ${1:0:9}; if it cannot be run at all, withdraw it with -x"
  fi
  N_FUNCTIONS=$(sed -n 's/^ "functions": \(-\{0,1\}[0-9]*\),\{0,1\}$/\1/p' "$out")
  N_PAIRS=$(sed -n 's/^ "doppel": \(-\{0,1\}[0-9]*\),\{0,1\}$/\1/p' "$out")
}

# decide <default branch>: applies the rules to $REPO in the document's order
# and sets DECISION and REASON with every number behind them.
decide() {
  DECISION=rejected REASON="" WINDOWS="" PIN="" PIN_DATE="" FUNCTIONS="" ROOT_LIST=""
  T=() COMMITS=() PAIRS=()
  local k shared pin_ts
  PIN=$(history_before "origin/$1" "$CUTOFF")
  if [ -z "$PIN" ]; then
    REASON="no commit on $1 by the cutoff"
    return
  fi
  PIN_DATE=$(git -C "$HIST" log -1 --format=%cs "$PIN")
  ROOT_LIST=$(git -C "$HIST" rev-list --max-parents=0 "$PIN" | sort | paste -sd, -)
  shared=$(shared_root)
  if [ -n "$shared" ]; then
    REASON="shares root commit ${shared:0:9} with ${shared#* }"
    return
  fi

  "$MODULE/scripts/rolling-origin.sh" -l -c "$CORPUS" -r "$BASE_URL/$REPO" -p "$PIN" -k "1 2 3" -o "$WORK" \
    > "$WORK/origins.log" 2>&1 || { cat "$WORK/origins.log" >&2; die "$REPO: could not list its windows"; }
  for k in 1 2 3; do
    T[$k]=$(column "$WORK/$CORPUS.origins.tsv" k "$k" since)
    COMMITS[$k]=$(column "$WORK/$CORPUS.origins.tsv" k "$k" go_commits)
  done
  pin_ts=$(git -C "$HIST" log -1 --format=%ct "$PIN")
  if [ "${T[1]}" != "$(history_before "$PIN" $((pin_ts - 2 * 365 * 86400)))" ] || [ "${COMMITS[1]}" -lt "$MIN_UNIT" ]; then
    REASON="under $MIN_UNIT Go commits in the last two years"
    return
  fi
  if [ "${COMMITS[2]}" -lt "$MIN_UNIT" ]; then
    REASON="${COMMITS[2]} Go commits in window 2"
    return
  fi

  for k in 1 2 3; do
    [ "${COMMITS[$k]}" -ge "$MIN_UNIT" ] || continue
    admission "${T[$k]}" "$([ "$k" -eq 1 ] && echo "$MAX_FUNCTIONS")"
    [ "$k" -eq 1 ] && FUNCTIONS=$N_FUNCTIONS
    if [ "$k" -eq 1 ] && [ "$N_FUNCTIONS" -gt "$MAX_FUNCTIONS" ]; then
      REASON="$N_FUNCTIONS functions at T_1"
      return
    fi
    PAIRS[$k]=$N_PAIRS
    if [ "$N_PAIRS" -ge "$MIN_UNIT" ]; then
      WINDOWS="${WINDOWS:+$WINDOWS }$k"
    elif [ "$k" -le 2 ]; then
      REASON="doppel lists $N_PAIRS pairs at T_$k"
      WINDOWS=""
      return
    fi
  done
  DECISION=accepted
}

# withdraw "<owner>/<name>: <reason>"
withdraw() {
  local repo="${1%%:*}" reason="${1#*:}" order corpus
  reason=$(printf '%s' "$reason" | tr '\t\n' '  ' | sed 's/^ *//; s/ *$//')
  order=$(column "$FRAME" repo "$repo" order)
  corpus=$(corpus_of "$repo")
  [ -n "$order" ] && [ "$order" != "-" ] || die "$repo is not a candidate in $FRAME"
  [ -n "$reason" ] && [ "$reason" != "$repo" ] || die "-x needs a reason: '<owner>/<name>: <reason>'"
  if compgen -G "$STUDY_DIR/$corpus.o*.size-outcomes.json" > /dev/null; then
    die "$repo has a judged window and can no longer be withdrawn"
  fi
  if [ -n "$(column "$SELECTION" repo "$repo" decision)" ]; then
    awk -F'\t' -v OFS='\t' -v r="$repo" -v why="$reason" '$2 == r { $4 = "withdrawn"; $5 = why } { print }' \
      "$SELECTION" > "$WORK/selection" && mv "$WORK/selection" "$SELECTION"
    echo "$repo: withdrawn, $reason" >&2
    return
  fi
  T=() COMMITS=() PAIRS=() WINDOWS="" PIN="" PIN_DATE="" FUNCTIONS="" ROOT_LIST=""
  record "$order" "$repo" withdrawn "$reason"
}

select_main() {
  local withdrawals=() opt w order branch rest fresh
  while getopts ":x:" opt; do
    case "$opt" in
      x) withdrawals+=("$OPTARG") ;;
      *) usage ;;
    esac
  done
  WORK=$(mktemp -d)
  trap 'rm -rf "$WORK"' EXIT
  if [ ! -f "$SELECTION" ]; then
    {
      printf 'order\trepo\tcorpus\tdecision\treason\twindows\tpin\tpin_date\tfunctions_t1'
      printf '\tt%s\tcommits%s\tpairs%s' 1 1 1 2 2 2 3 3 3
      printf '\troots\n'
    } > "$SELECTION"
  fi
  for w in ${withdrawals[@]+"${withdrawals[@]}"}; do withdraw "$w"; done
  excluded_roots
  go test -C "$MODULE" -c -o "$WORK/bench.test" ./internal/bench/

  undecided > "$WORK/undecided"
  while IFS=$'\t' read -r order REPO branch rest; do
    [ "$(accepted_count)" -lt "$TARGET" ] || break
    CORPUS=$(corpus_of "$REPO")
    HIST="$HIST_ROOT/$CORPUS"
    fresh=1
    # An older clone may stop short of the cutoff and would move the pin.
    if [ -d "$HIST/.git" ]; then
      fresh=0
      git -C "$HIST" fetch -q origin || die "could not fetch $REPO"
    fi
    history_clone "$BASE_URL/$REPO" "origin/$branch" ||
      die "could not clone $REPO; if it is gone, withdraw it with -x '$REPO: <reason>'"
    decide "$branch"
    record "$order" "$REPO" "$DECISION" "${REASON:--}"
    # Only a clone this run made is removed, and only when nothing needs it.
    if [ "$DECISION" != accepted ] && [ "$fresh" -eq 1 ]; then rm -rf "$HIST"; fi
  done < "$WORK/undecided"
  echo "$(accepted_count) of $TARGET accepted, $(($(wc -l < "$SELECTION") - 1)) decided; $SELECTION" >&2
}

# ----------------------------------------------------------------- judge

# committed <path>...: every path is tracked and no different from HEAD.
committed() {
  local dir
  dir=$(git -C "$(dirname "$1")" rev-parse --show-toplevel 2>/dev/null) || return 1
  git -C "$dir" ls-files --error-unmatch "$@" > /dev/null 2>&1 && git -C "$dir" diff --quiet HEAD -- "$@"
}

judge_main() {
  [ $# -eq 0 ] || usage
  grep -q 'Status: DRAFT' "$STUDY_DOC" && die "$STUDY_DOC is still a draft: nothing is judged before it is registered"
  [ -f "$SELECTION" ] || die "no $SELECTION: run select first"
  if [ "$(accepted_count)" -lt "$TARGET" ] && [ -n "$(undecided)" ]; then
    die "the selection is incomplete: $(accepted_count) of $TARGET accepted and the frame has more"
  fi
  committed "$SELECTION" || die "$SELECTION is not committed as it stands"
  committed "$MODULE/internal" "$MODULE/scripts" || die "internal/ or scripts/ differs from what is committed"
  local dupl
  dupl=$(command -v dupl || echo "$(go env GOPATH)/bin/dupl")
  go version -m "$dupl" 2>/dev/null | awk '$1 == "mod" && $3 == "v1.1.0" { ok = 1 } END { exit !ok }' ||
    die "dupl v1.1.0 not found: go install github.com/mibk/dupl@v1.1.0"

  [ -f "$NOT_RUN" ] || printf 'corpus\tk\treason\n' > "$NOT_RUN"
  WORK=$(mktemp -d)
  trap 'rm -rf "$WORK"' EXIT
  local order repo corpus decision reason windows pin rest k file status why
  while IFS=$'\t' read -r order repo corpus decision reason windows pin rest; do
    [ "$decision" = accepted ] || continue
    for k in $windows; do
      file="$corpus.o$k.size-outcomes.json"
      [ -f "$STUDY_DIR/$file" ] && continue
      awk -F'\t' -v c="$corpus" -v k="$k" '$1 == c && $2 == k { f = 1 } END { exit !f }' "$NOT_RUN" && continue
      echo "judging $repo window $k" >&2
      status=0
      timeout "$UNIT_TIMEOUT" "$MODULE/scripts/rolling-origin.sh" -s size -k "$k" -c "$corpus" \
        -r "$BASE_URL/$repo" -p "$pin" -o "$WORK" < /dev/null > "$WORK/log" 2>&1 || status=$?
      if [ "$status" -eq 0 ] && [ -s "$WORK/$file" ]; then
        mv "$WORK/$file" "$STUDY_DIR/$file"
        continue
      fi
      if [ "$status" -eq 124 ]; then
        why="over $UNIT_TIMEOUT seconds"
      elif [ "$status" -eq 137 ] || grep -qE 'signal: killed|out of memory|cannot allocate memory' "$WORK/log"; then
        why="out of memory"
      else
        cat "$WORK/log" >&2
        die "$repo window $k failed ($status); fix the cause and run judge again"
      fi
      printf '%s\t%s\t%s\n' "$corpus" "$k" "$why" >> "$NOT_RUN"
      echo "$repo window $k: not run, $why" >&2
    done
  done < "$SELECTION"
  echo "every accepted window is judged or recorded; commit $STUDY_DIR, then run summary" >&2
}

# --------------------------------------------------------------- summary

summary_main() {
  [ $# -eq 0 ] || usage
  local args=(-selection "$SELECTION" -dir "$STUDY_DIR" -out "$STUDY_DIR/summary.md")
  [ -f "$NOT_RUN" ] && args+=(-not-run "$NOT_RUN")
  go run -C "$MODULE/scripts/historylabel" . repo-summary "${args[@]}"
  echo "wrote $STUDY_DIR/summary.md" >&2
}

[ $# -ge 1 ] || usage
command=$1
shift
case "$command" in
  select) select_main "$@" ;;
  judge) judge_main "$@" ;;
  summary) summary_main "$@" ;;
  *) usage ;;
esac
