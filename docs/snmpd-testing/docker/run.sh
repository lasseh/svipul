#!/bin/sh
# Posts every order in docs/examples/orders/vm to a worker that talks to
# snmpd and RabbitMQ in docker, one order at a time, and saves what the
# worker wrote for each: <order>.out is the Skogul output, <order>.log is
# the worker log.
#
# usage: run.sh <dir with linux svipul-snmp and svipul-addjob> <output dir>
#
# KEEP=1 leaves the containers running afterwards.
set -eu

SVIPUL_BIN=$(cd "${1:?usage: run.sh <bin dir> <output dir>}" && pwd)
mkdir -p "${2:?usage: run.sh <bin dir> <output dir>}"
out=$(cd "$2" && pwd)
export SVIPUL_BIN
cd "$(dirname "$0")"

broker=amqp://svipul:svipul@rabbitmq:5672/

docker compose up -d --wait
[ -n "${KEEP:-}" ] || trap 'docker compose down -v' EXIT
worker=$(docker compose ps -q worker)

# An order is done when the queue is empty. It stays unacknowledged while
# it runs and while the worker waits before its one requeue.
settle() {
	sleep 1
	for _ in $(seq 120); do
		n=$(docker compose exec -T rabbitmq rabbitmqctl -q --no-table-headers list_queues messages | tr -d '[:space:]')
		[ "$n" = 0 ] && return
		sleep 0.5
	done
	echo "queue did not drain" >&2
	exit 1
}

seen_out=0
seen_log=0
for order in ../../examples/orders/vm/*.json; do
	name=$(basename "$order" .json)
	docker compose exec -T worker /svipul/svipul-addjob -broker "$broker" "docs/examples/orders/vm/$name.json" 2>/dev/null
	settle
	docker logs "$worker" >"$out/all.out" 2>"$out/all.log"
	tail -n +$((seen_out + 1)) "$out/all.out" >"$out/$name.out"
	tail -n +$((seen_log + 1)) "$out/all.log" >"$out/$name.log"
	seen_out=$(wc -l <"$out/all.out")
	seen_log=$(wc -l <"$out/all.log")
	grep -E ' (OK|FAIL) ' "$out/$name.log" | sed "s/^/$name: /"
done
