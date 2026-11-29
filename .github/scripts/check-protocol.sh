#!/bin/sh
# check-protocol.sh — protocol fixture gate.
#
# The wire fixtures are the public contract with the control plane. They are
# outside this task's writable paths, so this gate pins their bytes in
# .github/protocol-fixtures.sha256 and refuses a checkout where they changed
# without a deliberate manifest update. Cross-repository byte parity is checked
# by the platform repository's "Wire fixtures vs public miner" job, which clones
# this repository.
#
# Usage:
#   check-protocol.sh
#   check-protocol.sh --self-test
#
# Update the manifest deliberately (and review the fixture diff):
#   find agent-go/internal/protocol/testdata/wire -type f | sort | xargs sha256sum \
#     > .github/protocol-fixtures.sha256
set -eu

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
# shellcheck source=lib.sh
. "$here/lib.sh"
root=$(CDPATH= cd -- "$here/../.." && pwd)
manifest=${PROTOCOL_MANIFEST:-$root/.github/protocol-fixtures.sha256}
wire=${WIRE_DIR:-$root/agent-go/internal/protocol/testdata/wire}
self_test=0

while [ $# -gt 0 ]; do
	case "$1" in
	--self-test) self_test=1 && shift ;;
	--manifest) manifest=${2:?--manifest needs a path} && shift 2 ;;
	--wire-dir) wire=${2:?--wire-dir needs a path} && shift 2 ;;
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

# verify_manifest DIR MANIFEST — MANIFEST paths are relative to DIR.
verify_manifest() {
	(cd "$1" && sha256sum --status -c "$2")
}

self_test() {
	new_temp_dir
	tmp=$TEMP_DIR
	CHECK_STATUS=0

	if [ ! -d "$wire" ] || [ -z "$(ls -A "$wire")" ]; then
		gate_fail "self-test: wire fixture directory is missing or empty: $wire"
		return 1
	fi
	mkdir -p "$tmp/fixtures"
	cp "$wire"/* "$tmp/fixtures/"
	(
		cd "$tmp/fixtures"
		find . -type f | sed 's#^\./##' | sort | xargs sha256sum >"$tmp/manifest.sha256"
	)

	if verify_manifest "$tmp/fixtures" "$tmp/manifest.sha256"; then
		gate_pass "self-test: intact fixtures accepted"
	else
		gate_fail "self-test: intact fixtures rejected"
		CHECK_STATUS=1
	fi

	target=$(find "$tmp/fixtures" -type f | sort | head -n 1)
	printf '\n tampered\n' >>"$target"
	if verify_manifest "$tmp/fixtures" "$tmp/manifest.sha256" >/dev/null 2>&1; then
		gate_fail "self-test: tampered fixture accepted"
		CHECK_STATUS=1
	else
		gate_pass "self-test: tampered fixture rejected"
	fi

	rm -f "$target"
	if verify_manifest "$tmp/fixtures" "$tmp/manifest.sha256" >/dev/null 2>&1; then
		gate_fail "self-test: missing fixture accepted"
		CHECK_STATUS=1
	else
		gate_pass "self-test: missing fixture rejected"
	fi

	[ "$CHECK_STATUS" -eq 0 ]
}

if [ "$self_test" -eq 1 ]; then
	self_test
	exit $?
fi

[ -f "$manifest" ] || {
	gate_fail "missing manifest: $manifest"
	exit 1
}
[ -d "$wire" ] || {
	gate_fail "missing wire fixture directory: $wire"
	exit 1
}

expected=$(grep -c . "$manifest" || true)
actual=$(find "$wire" -type f | wc -l | tr -d ' ')
if [ "$expected" -ne "$actual" ]; then
	gate_fail "manifest pins $expected file(s) but $actual fixture(s) exist; regenerate it deliberately"
	exit 1
fi

if verify_manifest "$root" "$manifest"; then
	gate_pass "wire fixtures match the pinned checksums ($actual files)"
else
	gate_fail "wire fixtures differ from $manifest"
	exit 1
fi

command -v go >/dev/null 2>&1 || {
	gate_fail "go is required to run the protocol tests"
	exit 2
}
if (cd "$root/agent-go" && go test -count=1 ./internal/protocol/...); then
	gate_pass "protocol package tests"
else
	gate_fail "protocol package tests"
	exit 1
fi
