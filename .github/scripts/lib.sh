#!/bin/sh
# Shared helpers for the repository gates.
#
# The gates are intentionally POSIX sh + coreutils so CI (ubuntu-latest) and a
# WSL/Linux checkout run exactly the same code. They are read-only: each script
# inspects the working tree and exits non-zero on a violation.

set -eu

gate_pass() { printf 'PASS  %s\n' "$*"; }
# gate_fail only reports; callers set their own exit status. It deliberately
# returns success so a failure report is not itself an unhandled command under
# `set -e`.
gate_fail() { printf 'FAIL  %s\n' "$*" >&2; return 0; }

# trim removes leading and trailing ASCII whitespace.
trim() {
	printf '%s' "${1:-}" | sed 's/^[[:space:]]*//;s/[[:space:]]*$//'
}

# normalize_path validates a repository-relative path and prints it.
# Rejects empty paths, absolute paths, backslash separators and "." / ".."
# segments. Returns non-zero on invalid input.
normalize_path() {
	path=$(trim "${1:-}")
	[ -n "$path" ] || return 1
	case "$path" in
	/* | *\\*) return 1 ;;
	esac
	case "/$path/" in
	*/../* | */./*) return 1 ;;
	esac
	printf '%s' "$path"
}

# path_matches PATH SPEC
# A spec ending in "/" is a directory prefix. Any other spec is matched as a
# shell glob, so "*.md" and exact paths both work.
path_matches() {
	path=${1:-}
	spec=${2:-}
	[ -n "$path" ] && [ -n "$spec" ] || return 1
	case "$spec" in
	*/)
		case "$path" in "$spec"*) return 0 ;; esac
		;;
	*)
		# Intentional unquoted expansion: $spec is a glob.
		case "$path" in $spec) return 0 ;; esac
		;;
	esac
	return 1
}

# is_hard_denied fails closed for paths that must never be committed by an
# agent, even if a task allowlist names them.
is_hard_denied() {
	case "${1:-}" in
	.env | .env.local | *.pem | *.key | *.p12 | id_rsa* | */id_rsa* | .git/*)
		return 0
		;;
	esac
	return 1
}

# split_words splits a comma/semicolon/whitespace separated list into lines.
split_words() {
	printf '%s' "${1:-}" | tr ',;' '  ' | tr '\t' ' ' | tr -s ' ' '\n' | sed '/^$/d'
}

# assert_eq LABEL WANT GOT records a self-test assertion.
assert_eq() {
	label=$1
	want=$2
	got=$3
	if [ "$want" = "$got" ]; then
		gate_pass "$label"
		return 0
	fi
	gate_fail "$label: want [$want] got [$got]"
	return 1
}

# expect_exit LABEL WANT STATUS records an expected exit status.
expect_exit() {
	label=$1
	want=$2
	got=$3
	assert_eq "$label (exit $want)" "$want" "$got"
}

# new_temp_dir sets TEMP_DIR to a fresh directory and registers cleanup.
# Call it directly (not in a command substitution, which would run the EXIT
# trap inside the subshell and delete the directory immediately).
new_temp_dir() {
	TEMP_DIR=$(mktemp -d)
	# Single-quoted so $TEMP_DIR expands at trap time, not now.
	trap 'rm -rf "$TEMP_DIR"' EXIT
}
