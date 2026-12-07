#!/bin/sh
# run.sh [-w SECONDS] ORDER [TARGET...]
#
# Posts docs/examples/orders/lab/ORDER.json once for each TARGET, in place
# of the order's own target (clab-ml-14-netops-router-1), or once as it is.
# Waits until every order has ended (OK, or FAIL with requeue: false) or
# SECONDS have passed (default 60), then saves the new lines of worker.log
# and out.json to results/ORDER.log and results/ORDER.json and prints the
# OK and FAIL lines. When the wait ran out it says so on stderr: orders
# are still running then. Run it from the top of the svipul tree on the lab
# server, next to a worker started as the README shows.
w=60
if [ "$1" = -w ]; then w=$2; shift 2; fi
order=docs/examples/orders/lab/$1.json
name=$1
shift
[ -f "$order" ] || { echo "no order $order" >&2; exit 1; }
[ $# -eq 0 ] && set -- clab-ml-14-netops-router-1
mkdir -p results
dir=$(mktemp -d)
i=0
for t in "$@"; do
	i=$((i + 1))
	sed "s/clab-ml-14-netops-router-1/$t/" "$order" >"$dir/$i.json"
done
lines=$(wc -l <worker.log)
bytes=$(stat -c %s out.json)
./netlab-bin/svipul-addjob -broker amqp://svipul:svipul@127.0.0.1:5672/ "$dir"/*.json 2>/dev/null
rm -r "$dir"
timeout "$w" sh -c "until [ \$(tail -n +$((lines + 1)) worker.log | grep -c -E ' OK |requeue: false') -ge $# ]; do sleep 0.5; done" ||
	echo "run.sh: not every order had ended after $w s" >&2
sleep 0.5
tail -n +$((lines + 1)) worker.log >"results/$name.log"
tail -c +$((bytes + 1)) out.json >"results/$name.json"
grep -E ' (OK|FAIL) ' "results/$name.log"
