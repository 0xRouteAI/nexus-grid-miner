#!/bin/sh
# check-compose.sh — Compose topology gate (requires Docker Compose and Python 3).
#
# Verifies, for each supported model profile:
#   * exactly the agent plus that model's inference service start;
#   * the agent serves the same MODEL as the profile;
#   * the bootstrap override downloads weights without starting the agent;
#   * the inference network is internal, inference services publish no ports,
#     and the agent joins both inference and egress.
#
# Usage:
#   check-compose.sh
#   check-compose.sh --self-test
set -eu
set -f

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
# shellcheck source=lib.sh
. "$here/lib.sh"
root=$(CDPATH= cd -- "$here/../.." && pwd)
self_test=0

while [ $# -gt 0 ]; do
	case "$1" in
	--self-test) self_test=1 && shift ;;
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

# The chat profile's model slug (LocalAI serves it); tts/image use the
# profile name itself as MODEL.
chat_model=${MODEL_NAME:-qwen3-8b}

require_tools() {
	command -v docker >/dev/null 2>&1 || {
		gate_fail "docker is required (with the compose plugin)"
		return 2
	}
	docker compose version >/dev/null 2>&1 || {
		gate_fail "docker compose is required"
		return 2
	}
	command -v python3 >/dev/null 2>&1 || {
		gate_fail "python3 is required"
		return 2
	}
}

# topology_problem JSON — prints violations and returns non-zero on them.
topology_problem() {
	printf '%s' "$1" | python3 -c '
import json
import sys

cfg = json.load(sys.stdin)
errors = []
network = cfg.get("networks", {}).get("inference", {})
if network.get("internal") is not True:
    errors.append("inference network must be internal")
for name in ("embeddings", "reranker"):
    service = cfg.get("services", {}).get(name)
    if service and service.get("ports"):
        errors.append(name + " must not publish ports")
agent = cfg.get("services", {}).get("agent", {})
networks = agent.get("networks", {}) or {}
if "inference" not in networks or "egress" not in networks:
    errors.append("agent must join both inference and egress networks")
if errors:
    for error in errors:
        print("  " + error, file=sys.stderr)
    sys.exit(1)
'
}

# check_topology LABEL JSON
check_topology() {
	if topology_problem "$2"; then
		gate_pass "$1 topology"
		return 0
	fi
	gate_fail "$1 topology"
	return 1
}

self_test() {
	require_tools || return $?
	new_temp_dir
	tmp=$TEMP_DIR
	CHECK_STATUS=0

	cat >"$tmp/good.yml" <<'EOF'
services:
  agent:
    image: busybox
    networks: [inference, egress]
  embeddings:
    image: busybox
    networks: [inference]
networks:
  inference:
    internal: true
  egress: {}
EOF
	cat >"$tmp/bad.yml" <<'EOF'
services:
  agent:
    image: busybox
    networks: [inference]
  embeddings:
    image: busybox
    ports: ["80:80"]
    networks: [inference]
networks:
  inference: {}
EOF

	good_json=$(docker compose -f "$tmp/good.yml" config --format json)
	bad_json=$(docker compose -f "$tmp/bad.yml" config --format json)

	if topology_problem "$good_json"; then
		gate_pass "self-test: valid topology accepted"
	else
		gate_fail "self-test: valid topology rejected"
		CHECK_STATUS=1
	fi
	if topology_problem "$bad_json" 2>/dev/null; then
		gate_fail "self-test: invalid topology was accepted"
		CHECK_STATUS=1
	else
		gate_pass "self-test: invalid topology rejected"
	fi

	[ "$CHECK_STATUS" -eq 0 ]
}

if [ "$self_test" -eq 1 ]; then
	self_test
	exit $?
fi

require_tools || exit $?
[ -f "$root/docker-compose.yml" ] || {
	gate_fail "docker-compose.yml not found in $root"
	exit 1
}

# Render in a temporary project directory so the gate never creates or reads a
# developer's real .env. The services use "env_file: .env", which Compose
# requires to exist even for `config`.
new_temp_dir
compose_dir=$TEMP_DIR/compose
mkdir -p "$compose_dir"
cp "$root/docker-compose.yml" "$root/docker-compose.bootstrap.yml" "$compose_dir/"
cp "$root/.env.example" "$compose_dir/.env"
compose() {
	(cd "$compose_dir" && COMPOSE_PROFILES=$model MODEL_NAME=$want_model docker compose "$@")
}
compose_bootstrap() {
	(cd "$compose_dir" && COMPOSE_PROFILES=$model MODEL_NAME=$want_model \
		docker compose -f docker-compose.yml -f docker-compose.bootstrap.yml "$@")
}

status=0
for model in chat tts; do
	case "$model" in
	chat)
		want_services="agent localai"
		want_profile_service="localai"
		want_model=$chat_model
		;;
	tts)
		want_services="agent tts"
		want_profile_service="tts"
		want_model=$model
		;;
	esac

	services=$(compose config --services | sort | tr '\n' ' ' | sed 's/ *$//')
	assert_eq "$model services" "$want_services" "$services" || status=1

	json=$(compose config --format json)
	agent_model=$(printf '%s' "$json" | python3 -c '
import json
import sys
print(json.load(sys.stdin)["services"]["agent"]["environment"]["MODEL"])
')
	assert_eq "$model agent MODEL" "$want_model" "$agent_model" || status=1

	check_topology "$model" "$json" || status=1

	bootstrap=$(compose_bootstrap config --services | sort | tr '\n' ' ' | sed 's/ *$//')
	assert_eq "$model bootstrap services" "$want_profile_service" "$bootstrap" || status=1
done

exit "$status"
