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

# svipul-addjob runs in the worker's container and takes the broker from
# the worker's config, /snmp.toml.

docker compose up -d --wait
[ -n "${KEEP:-}" ] || trap 'docker compose down -v' EXIT
worker=$(docker compose ps -q worker)

# An order is done when the queue is empty. It stays unacknowledged while
# it runs and while the worker waits before its one requeue.
settle() {
	sleep 1
	for _ in $(seq 120); do
		# rabbitmqctl can hang; time it out and ask again.
		n=$(docker compose exec -T rabbitmq timeout 10 rabbitmqctl -q --no-table-headers list_queues messages | tr -d '[:space:]')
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
	docker compose exec -T worker /svipul/svipul-addjob -f /snmp.toml "docs/examples/orders/vm/$name.json" 2>/dev/null
	settle
	docker logs "$worker" >"$out/all.out" 2>"$out/all.log"
	tail -n +$((seen_out + 1)) "$out/all.out" >"$out/$name.out"
	tail -n +$((seen_log + 1)) "$out/all.log" >"$out/$name.log"
	seen_out=$(wc -l <"$out/all.out")
	seen_log=$(wc -l <"$out/all.log")
	grep -E ' (OK|FAIL) ' "$out/$name.log" | sed "s/^/$name: /"
	if grep -q ' FAIL ' "$out/$name.log" || ! grep -q ' OK ' "$out/$name.log"; then
		echo "$name: want an OK line and no FAIL line, see $out/$name.log" >&2
		exit 1
	fi
	# These have no result: two are about the map only, one asks for a
	# process that is not there, one matches nothing.
	case $name in build-cache | clear-cache | simple-hrSWRunPerMem | software-installed) continue ;; esac
	if ! [ -s "$out/$name.out" ]; then
		echo "$name: OK, but the worker sent no result" >&2
		exit 1
	fi
done

# A walk of an OID we have no MIB for stays below that OID. The agent has
# much more than this under .1.3.6.1.4.1, the nearest parent we do know.
in=$(grep -c '"\.1\.3\.6\.1\.4\.1\.2021\.4\.' "$out/walk-no-mib.out" || true)
all=$(grep -c '"\.1\.3\.6\.1\.4\.1\.' "$out/walk-no-mib.out" || true)
if [ "$in" -eq 0 ] || [ "$in" -ne "$all" ]; then
	echo "walk-no-mib: $in of $all values are below .1.3.6.1.4.1.2021.4" >&2
	exit 1
fi

# A result keyed on OIDs is sent once. Skogul's dictsplit sent it once for
# each OID (G18).
n=$(grep -c '"timestamp"' "$out/simple-numeric.out" || true)
if [ "$n" -ne 1 ]; then
	echo "simple-numeric: the result was sent $n times, want once" >&2
	exit 1
fi

# simple-hrSWRunPerMem asks for a process the agent does not have. The
# result is empty and Skogul refuses to send it. The device answered, so
# the order is OK all the same, and the log says what was not sent.
log=$out/simple-hrSWRunPerMem.log
if ! grep 'send failed' "$log" | sed 's/^/simple-hrSWRunPerMem: /' | grep .; then
	echo "simple-hrSWRunPerMem: want a 'send failed' line" >&2
	exit 1
fi

# software-installed looks for a package in a table that is empty on
# Alpine. Nothing is wrong with the agent, so the order is OK, and the log
# says that nothing matched.
log=$out/software-installed.log
if ! grep 'no element matches' "$log" | sed 's/^/software-installed: /' | grep .; then
	echo "software-installed: want a 'no element matches' line" >&2
	exit 1
fi

# An order without a mode is dropped where it is decoded: the log says so,
# and no listener runs it.
docker compose exec -T worker /svipul/svipul-addjob -f /snmp.toml docs/snmpd-testing/docker/no-mode.json 2>/dev/null
settle
docker logs "$worker" 2>&1 >/dev/null | tail -n +$((seen_log + 1)) >"$out/no-mode.log"
seen_log=$(docker logs "$worker" 2>&1 >/dev/null | wc -l)
if ! grep 'order for "vm-lol1" has no mode' "$out/no-mode.log" | sed 's/^/no-mode: /' | grep . ||
	grep -E ' (OK|FAIL) ' "$out/no-mode.log"; then
	echo "no-mode: the order was not dropped where it is decoded" >&2
	exit 1
fi

# The worker has to find the broker again on its own after a restart, and
# run an order posted after it.
docker compose restart rabbitmq
for _ in $(seq 120); do
	[ "$(docker logs "$worker" 2>&1 | grep -c 'Listening for orders')" -ge 2 ] && break
	sleep 1
done
docker compose exec -T worker /svipul/svipul-addjob -f /snmp.toml docs/examples/orders/vm/get-sysName.0.json 2>/dev/null
settle
docker logs "$worker" 2>&1 >/dev/null | tail -n +$((seen_log + 1)) >"$out/broker-restart.log"
if ! grep -E ' OK ' "$out/broker-restart.log" | sed 's/^/broker-restart: /' | grep .; then
	echo "broker-restart: the worker ran no order after the broker restart" >&2
	exit 1
fi
