#!/bin/sh
# check-architecture.sh — dependency-boundary gate.
#
# Enforces the boundaries written in AGENTS.md and docs/ARCHITECTURE.md:
#   * the Agent never imports the control plane or a platform database driver;
#   * no gRPC / Kafka / NATS / HTTP-framework stack;
#   * no cross-repository relative module replace;
#   * protocol, GPU and signing stay independent of the transport/runtime layer.
#
# Usage:
#   check-architecture.sh
#   check-architecture.sh --self-test
set -eu
set -f

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
# shellcheck source=lib.sh
. "$here/lib.sh"
root=$(CDPATH= cd -- "$here/../.." && pwd)
agent_dir=${AGENT_GO_DIR:-$root/agent-go}
self_test=0

while [ $# -gt 0 ]; do
	case "$1" in
	--self-test) self_test=1 && shift ;;
	--agent-go) agent_dir=${2:?--agent-go needs a path} && shift 2 ;;
	-h | --help)
		sed -n '2,16p' "$0"
		exit 0
		;;
	*)
		printf 'unknown argument: %s\n' "$1" >&2
		exit 2
		;;
	esac
done

FORBIDDEN_IMPORTS='github.com/nexus-grid/control-plane
github.com/0xRouteAI/NEXUS-GRID
google.golang.org/grpc
github.com/segmentio/kafka-go
github.com/nats-io
github.com/gin-gonic
github.com/labstack/echo
github.com/gofiber
github.com/jackc/pgx
github.com/lib/pq'

FORBIDDEN_MODULES="$FORBIDDEN_IMPORTS
github.com/gorilla/rpc
go.etcd.io"

# forbidden_internal_for prints the internal imports a package must not take.
forbidden_internal_for() {
	case "$1" in
	internal/protocol) printf 'internal/' ;;
	internal/gpu) printf 'internal/engine internal/catalogclient internal/protocol internal/signing internal/wsclient internal/teitest' ;;
	internal/signing) printf 'internal/engine internal/catalogclient internal/wsclient internal/teitest' ;;
	internal/engine) printf 'internal/wsclient internal/signing' ;;
	internal/config) printf 'internal/' ;;
	internal/catalogclient) printf 'internal/engine internal/wsclient internal/gpu internal/signing' ;;
	internal/teitest) printf 'internal/engine internal/wsclient internal/gpu internal/signing internal/config internal/catalogclient' ;;
	esac
}

# check_imports TABLE OUT — TABLE is "importPath|space-separated imports".
check_imports() {
	table=$1
	out=$2
	: >"$out"
	while IFS= read -r line; do
		[ -n "$line" ] || continue
		case "$line" in
		*'|'*) ;;
		*)
			printf 'malformed package table line: %s\n' "$line" >>"$out"
			continue
			;;
		esac
		pkg=${line%%|*}
		imports=${line#*|}
		for imp in $imports; do
			for bad in $FORBIDDEN_IMPORTS; do
				case "$imp" in
				"$bad" | "$bad"/*) printf '%s imports %s (forbidden dependency)\n' "$pkg" "$imp" >>"$out" ;;
				esac
			done
			for bad in $(forbidden_internal_for "$pkg"); do
				case "$bad" in
				*/)
					case "$imp" in "$bad"*) printf '%s imports %s (forbidden package direction)\n' "$pkg" "$imp" >>"$out" ;; esac
					;;
				*)
					case "$imp" in
					"$bad" | "$bad"/*) printf '%s imports %s (forbidden package direction)\n' "$pkg" "$imp" >>"$out" ;;
					esac
					;;
				esac
			done
		done
	done <"$table"
	[ ! -s "$out" ]
}

# check_gomod FILE OUT.
check_gomod() {
	gomod=$1
	out=$2
	: >"$out"
	modules=$(sed -n 's/^[[:space:]]*\([^[:space:]]*\)[[:space:]]\{1,\}v[^[:space:]]*.*$/\1/p' "$gomod")
	for mod in $modules; do
		for bad in $FORBIDDEN_MODULES; do
			case "$mod" in
			"$bad" | "$bad"/*) printf 'go.mod requires %s (forbidden dependency)\n' "$mod" >>"$out" ;;
			esac
		done
	done
	relative=$(grep -nE '^[[:space:]]*replace[[:space:]].*=>[[:space:]]*\.\.?/' "$gomod" || true)
	if [ -n "$relative" ]; then
		printf 'go.mod has a relative replace:\n%s\n' "$relative" >>"$out"
	fi
	[ ! -s "$out" ]
}

# check_case LABEL TABLE_LINE — self-test helper; TEMP_DIR and CHECK_STATUS are
# globals set by self_test.
check_case() {
	label=$1
	line=$2
	printf '%s\n' "$line" >"$TEMP_DIR/bad.table"
	if check_imports "$TEMP_DIR/bad.table" "$TEMP_DIR/v"; then
		gate_fail "self-test: $label was accepted"
		CHECK_STATUS=1
	else
		gate_pass "self-test: $label rejected"
	fi
}

self_test() {
	new_temp_dir
	tmp=$TEMP_DIR
	CHECK_STATUS=0

	cat >"$tmp/good.table" <<'EOF'
internal/protocol|encoding/json
internal/gpu|internal/config
internal/engine|internal/catalogclient internal/config internal/protocol
internal/wsclient|internal/engine internal/gpu internal/protocol internal/signing
EOF
	if check_imports "$tmp/good.table" "$tmp/v"; then
		gate_pass "self-test: allowed dependency graph accepted"
	else
		gate_fail "self-test: allowed dependency graph rejected"
		CHECK_STATUS=1
	fi

	check_case "protocol -> transport" 'internal/protocol|internal/wsclient'
	check_case "engine -> session" 'internal/engine|internal/wsclient'
	check_case "gpu -> protocol" 'internal/gpu|internal/protocol'
	check_case "platform database driver" 'internal/engine|github.com/jackc/pgx/v5'
	check_case "gRPC" 'internal/wsclient|google.golang.org/grpc'
	check_case "control-plane import" 'internal/engine|github.com/nexus-grid/control-plane/internal/api'

	cat >"$tmp/good.mod" <<'EOF'
module example.com/miner

go 1.24.0

require github.com/gorilla/websocket v1.5.3
EOF
	if check_gomod "$tmp/good.mod" "$tmp/v"; then
		gate_pass "self-test: clean go.mod accepted"
	else
		gate_fail "self-test: clean go.mod rejected"
		CHECK_STATUS=1
	fi

	cat >"$tmp/bad.mod" <<'EOF'
module example.com/miner

go 1.24.0

require (
	google.golang.org/grpc v1.0.0
	github.com/jackc/pgx/v5 v5.0.0
)

replace github.com/example/lib => ../lib
EOF
	if check_gomod "$tmp/bad.mod" "$tmp/v"; then
		gate_fail "self-test: forbidden go.mod accepted"
		CHECK_STATUS=1
	else
		gate_pass "self-test: forbidden go.mod rejected"
	fi

	[ "$CHECK_STATUS" -eq 0 ]
}

if [ "$self_test" -eq 1 ]; then
	self_test
	exit $?
fi

command -v go >/dev/null 2>&1 || {
	gate_fail "go is required"
	exit 2
}
[ -f "$agent_dir/go.mod" ] || {
	gate_fail "no go.mod under $agent_dir"
	exit 2
}

new_temp_dir
tmp=$TEMP_DIR
if ! (cd "$agent_dir" && go list -f '{{.ImportPath}}|{{join .Imports " "}}' ./... |
	sed 's#github.com/0xRouteAI/nexus-grid-miner/agent-go/##g' >"$tmp/imports"); then
	gate_fail "go list failed"
	exit 1
fi
[ -s "$tmp/imports" ] || {
	gate_fail "go list produced no packages"
	exit 1
}

status=0
if check_imports "$tmp/imports" "$tmp/violations"; then
	gate_pass "package boundaries ($(wc -l <"$tmp/imports") packages)"
else
	while IFS= read -r violation; do gate_fail "$violation"; done <"$tmp/violations"
	status=1
fi

if check_gomod "$agent_dir/go.mod" "$tmp/violations"; then
	gate_pass "go.mod dependencies"
else
	while IFS= read -r violation; do gate_fail "$violation"; done <"$tmp/violations"
	status=1
fi

exit "$status"
