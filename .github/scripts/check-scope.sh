#!/bin/sh
# check-scope.sh — PR path-scope gate.
#
# Every changed file must be covered by the task's declared allowlist. The
# allowlist comes from --allowed, --allowed-file, ALLOWED_PATHS, or the last
# "Allowed-Paths:" line in PR_BODY (the PR template asks for that line).
#
# A spec ending in "/" is a directory prefix; other specs are shell globs.
# ".env", private keys and similar paths are rejected even when declared.
#
# Usage:
#   check-scope.sh --base origin/main --head HEAD
#   ALLOWED_PATHS="AGENTS.md .github/ Taskfile.yml" check-scope.sh --base origin/main
#   PR_BODY="$PR_BODY" check-scope.sh --base "$BASE_SHA" --head "$HEAD_SHA"
#   check-scope.sh --self-test
set -eu
# Changed paths are iterated as words; never pathname-expand them.
set -f

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
# shellcheck source=lib.sh
. "$here/lib.sh"
root=$(CDPATH= cd -- "$here/../.." && pwd)

base=origin/main
head=HEAD
allowed=${ALLOWED_PATHS:-}
changed_files=
self_test=0

while [ $# -gt 0 ]; do
	case "$1" in
	--self-test) self_test=1 && shift ;;
	--base) base=${2:?--base needs a ref} && shift 2 ;;
	--head) head=${2:?--head needs a ref} && shift 2 ;;
	--allowed) allowed=${2:?--allowed needs a list} && shift 2 ;;
	--allowed-file) allowed=$(cat "${2:?--allowed-file needs a path}") && shift 2 ;;
	--changed-file) changed_files="${changed_files}${2:?--changed-file needs a path}
" && shift 2 ;;
	-h | --help)
		sed -n '2,20p' "$0"
		exit 0
		;;
	*)
		printf 'unknown argument: %s\n' "$1" >&2
		exit 2
		;;
	esac
done

# allowed_from_body prints the first "Allowed-Paths:" line of a PR body.
# The template puts the declaration on the first line; taking the first match
# (not the last) means a later prose mention or a fenced example such as
# `ALLOWED_PATHS=x check-scope.sh ...` cannot silently override the scope.
allowed_from_body() {
	printf '%s\n' "${1:-}" | tr -d '\r' |
		grep -i '^[[:space:]]*Allowed-Paths:' | head -n 1 |
		sed 's/^[^:]*:[[:space:]]*//' || true
}

# Pull the declaration out of the PR body when the caller did not pass one.
if [ -z "$allowed" ] && [ -n "${PR_BODY:-}" ]; then
	allowed=$(allowed_from_body "$PR_BODY")
fi

# scope_check ALLOWLIST FILE_LIST
# Prints violations and returns non-zero when any file is out of scope.
scope_check() {
	allowlist=$1
	files=$2
	status=0

	if [ -z "$(printf '%s' "$allowlist" | tr -d '[:space:]')" ]; then
		gate_fail "no Allowed-Paths declared"
		return 1
	fi

	for spec in $(split_words "$allowlist"); do
		if ! normalize_path "$spec" >/dev/null; then
			gate_fail "invalid Allowed-Paths entry: $spec"
			status=1
		fi
	done
	[ "$status" -eq 0 ] || return 1

	checked=0
	for file in $files; do
		checked=$((checked + 1))
		if ! normalize_path "$file" >/dev/null; then
			gate_fail "invalid changed path: $file"
			status=1
			continue
		fi
		if is_hard_denied "$file"; then
			gate_fail "protected path must not be committed: $file"
			status=1
			continue
		fi
		matched=0
		for spec in $(split_words "$allowlist"); do
			if path_matches "$file" "$spec"; then
				matched=1
				break
			fi
		done
		if [ "$matched" -eq 0 ]; then
			gate_fail "outside Allowed-Paths: $file"
			status=1
		fi
	done

	if [ "$status" -ne 0 ]; then
		printf 'Allowed-Paths: %s\n' "$allowlist" >&2
		return 1
	fi
	gate_pass "$checked changed file(s) within Allowed-Paths"
	return 0
}

self_test() {
	good="AGENTS.md .github/ Taskfile.yml"
	all_good="AGENTS.md
.github/scripts/check-scope.sh
Taskfile.yml"
	mixed="AGENTS.md
agent-go/internal/protocol/frame.go"
	hidden=".env"

	if scope_check "$good" "$all_good" >/dev/null; then
		gate_pass "self-test: declared paths accepted"
		status_good=0
	else
		gate_fail "self-test: declared paths rejected"
		status_good=1
	fi

	if scope_check "$good" "$mixed" >/dev/null 2>&1; then
		gate_fail "self-test: out-of-scope path was accepted"
		status_bad=1
	else
		gate_pass "self-test: out-of-scope path rejected"
		status_bad=0
	fi

	if scope_check "$good" "$hidden" >/dev/null 2>&1; then
		gate_fail "self-test: .env was accepted"
		status_secret=1
	else
		gate_pass "self-test: .env rejected"
		status_secret=0
	fi

	if scope_check "" "$all_good" >/dev/null 2>&1; then
		gate_fail "self-test: empty allowlist was accepted"
		status_empty=1
	else
		gate_pass "self-test: empty allowlist rejected"
		status_empty=0
	fi

	if scope_check "../etc/" "$all_good" >/dev/null 2>&1; then
		gate_fail "self-test: traversal allowlist was accepted"
		status_traversal=1
	else
		gate_pass "self-test: traversal allowlist rejected"
		status_traversal=0
	fi

	# A PR body quotes gate output in fenced examples, and the gate itself
	# prints the rejected allowlist. Only the leading declaration may define
	# scope.
	body_declared="AGENTS.md .github/ Taskfile.yml"
	body_with_example="Allowed-Paths: $body_declared

\$ check-scope.sh --changed-file agent-go/x
FAIL  outside Allowed-Paths: agent-go/x
Allowed-Paths: .github/"
	if assert_eq "self-test: first declaration wins over later example" \
		"$body_declared" "$(allowed_from_body "$body_with_example")"; then
		status_body=0
	else
		status_body=1
	fi

	[ $((status_good + status_bad + status_secret + status_empty + status_traversal + status_body)) -eq 0 ]
}

if [ "$self_test" -eq 1 ]; then
	self_test
	exit $?
fi

if [ -n "$changed_files" ]; then
	files=$(printf '%s' "$changed_files" | sed '/^$/d')
else
	cd "$root"
	if ! files=$(git diff --name-only "$base" "$head" | sed '/^$/d'); then
		gate_fail "git diff $base $head failed (fetch the base commit first)"
		exit 1
	fi
fi

scope_check "$allowed" "$files"
