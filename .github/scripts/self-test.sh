#!/bin/sh
# self-test.sh — negative controls for every gate.
#
# Each gate is a checker; this runs the counter-examples that prove it rejects
# violations, so "green" cannot mean "the checker only ever prints PASS".
# CI runs this on every PR.
set -eu
set -f

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
status=0

for gate in check-scope check-architecture check-protocol check-compose; do
	printf '\n== %s --self-test ==\n' "$gate"
	if sh "$here/$gate.sh" --self-test; then
		:
	else
		printf '%s self-test failed\n' "$gate" >&2
		status=1
	fi
done

if [ "$status" -eq 0 ]; then
	printf '\nall gate self-tests passed\n'
else
	printf '\nself-tests failed\n' >&2
fi
exit "$status"
