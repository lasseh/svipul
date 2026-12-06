#!/usr/bin/env bash
# Usage: compare.sh TARGET ADDRESS SNMP_HOST GNMI_HOST|- IFACE...
#
# Holds svipul's SQL rows up against the device's own counters. Reads the
# ge-0/0/* interfaces from the CLI, posts one order for TARGET, reads the
# CLI again, and prints each SQL value beside the CLI field it maps to:
# "same" when both CLI reads and the value are equal, "within" when the
# value lies between the reads, else "DIFFERS". GNMI_HOST's newest
# non-null value per column is up to a minute older (10 s samples, and
# its clock runs behind), so it is "older" when at or below the CLI.
#
# Run from ~/svipul on c-lab-srv-1 with SSHPASS set to the nodes' admin
# password, the worker running and nothing else posting orders, so the
# newest SNMP row is this order's.
set -euo pipefail
[ $# -ge 5 ] || { echo "usage: $0 TARGET ADDRESS SNMP_HOST GNMI_HOST|- IFACE..." >&2; exit 2; }
target=$1 addr=$2 snmp=$3 gnmi=$4
shift 4

sql() { docker exec jt-lab-timescaledb-1 psql -U postgres -d telemetry -XtAc "$1"; }

# Every counter and state field of the named interfaces, flat and numeric.
cli() {
	sshpass -e ssh -n -q -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null "admin@$addr" \
		'show interfaces ge-0/0/* extensive | display json' | jq -c --args '
		def flat($o; $p): ($o[0] // {}) | to_entries
			| map(select(.value | type == "array") | select(.value[0].data != null)
				| {key: ($p + .key), value: (.value[0].data | tonumber? // .)}) | from_entries;
		[.["interface-information"][0]["physical-interface"][]
			| select(.name[0].data as $n | $ARGS.positional | index($n))
			| {(.name[0].data): ({oper: .["oper-status"][0].data, speed: .speed[0].data,
				description: (.description[0].data // null)}
				+ flat(.["traffic-statistics"]; "ts.") + flat(.["ethernet-mac-statistics"]; "mac.")
				+ flat(.["input-error-list"]; "in.") + flat(.["output-error-list"]; "out."))}] | add' "$@"
}

# The newest row per interface, or with $3 the newest non-null value per
# column over the last two minutes, which is what gNMI's partial rows need.
rows() {
	local names
	names=$(printf "'%s'," "$@")
	sql "SELECT json_object_agg(name, r) FROM (SELECT DISTINCT ON (i.name) i.name, to_jsonb(c) - 'device_id' - 'interface_id' AS r
		FROM interface_counters c JOIN interfaces i USING (interface_id) JOIN devices d ON d.device_id = c.device_id
		WHERE d.hostname = '$host' AND i.name IN (${names%,}) ORDER BY i.name, c.time DESC) x"
}
newest() {
	local names
	names=$(printf "'%s'," "$@")
	sql "SELECT json_object_agg(name, r) FROM (SELECT i.name, jsonb_agg(to_jsonb(c) - 'device_id' - 'interface_id' ORDER BY c.time DESC) AS r
		FROM interface_counters c JOIN interfaces i USING (interface_id) JOIN devices d ON d.device_id = c.device_id
		WHERE d.hostname = '$host' AND i.name IN (${names%,}) AND c.time > now() - interval '2 minutes' GROUP BY i.name) x" |
		jq -c 'map_values(reduce .[] as $r ({}; ($r | with_entries(select(.value != null))) + .))'
}
state() {
	local names
	names=$(printf "'%s'," "$@")
	sql "SELECT json_object_agg(name, s) FROM (SELECT i.name, jsonb_build_object('description', i.description,
		'oper', (SELECT value_str FROM telemetry_generic g WHERE g.device_id = d.device_id AND g.tags->>'interface/name' = i.name
			AND g.sensor_path = '/interfaces/interface/state/oper-status' ORDER BY time DESC LIMIT 1),
		'speed', (SELECT value_int FROM telemetry_generic g WHERE g.device_id = d.device_id AND g.tags->>'interface/name' = i.name
			AND g.sensor_path = '/interfaces/interface/state/high-speed' ORDER BY time DESC LIMIT 1)) AS s
		FROM interfaces i JOIN devices d USING (device_id) WHERE d.hostname = '$host' AND i.name IN (${names%,})) x"
}

order=$(mktemp)
trap 'rm -f "$order"' EXIT
sed "s/clab-ml-14-netops-router-1/$target/" docs/examples/orders/lab/interface-counters.json >"$order"
n=$(wc -l <results/jt/worker.log)

before=$(cli "$@")
./netlab-bin/svipul-addjob -broker amqp://svipul:svipul@127.0.0.1:5672/ "$order" 2>/dev/null
timeout 20 sh -c "until tail -n +$((n + 1)) results/jt/worker.log | grep -q ' OK \| FAIL '; do sleep 0.2; done"
after=$(cli "$@")
tail -n +$((n + 1)) results/jt/worker.log | grep ' OK \| FAIL '

host=$snmp
s=$(rows "$@")
st=$(state "$@")
g=null
if [ "$gnmi" != - ]; then
	host=$gnmi
	g=$(newest "$@")
fi

# Which CLI field each column is: found on quiet up ports, where each was
# equal to exactly one of these. Discards were 0 everywhere, so the drops
# fields are a guess.
jq -nr --argjson b "$before" --argjson a "$after" --argjson s "$s" --argjson g "$g" '
	{in_octets: "ts.input-bytes", out_octets: "ts.output-bytes",
	 in_unicast_pkts: "mac.input-unicasts", out_unicast_pkts: "mac.output-unicasts",
	 in_multicast_pkts: "mac.input-multicasts", out_multicast_pkts: "mac.output-multicasts",
	 in_broadcast_pkts: "mac.input-broadcasts", out_broadcast_pkts: "mac.output-broadcasts",
	 in_errors: "in.input-errors", out_errors: "out.output-errors",
	 in_discards: "in.input-drops", out_discards: "out.output-drops"} as $map
	| def judge($v; $lo; $hi): if $v == null then "-" elif $lo == $v and $v == $hi then "same"
		elif $lo <= $v and $v <= $hi then "within" else "DIFFERS" end;
	def older($v; $lo; $hi): if $v == null then "-" elif $lo == $v and $v == $hi then "same"
		elif $v <= $hi then "older" else "DIFFERS" end;
	$s | keys[] as $i | $map | to_entries[] | .key as $c | .value as $f
	| $s[$i][$c] as $v | $b[$i][$f] as $lo | $a[$i][$f] as $hi | ($g // {})[$i][$c] as $gv
	| [$i, $c, $f, "cli \($lo)..\($hi)", "snmp \($v) \(judge($v; $lo; $hi))",
		"gnmi \($gv // "-") \(older($gv; $lo; $hi))"]
	| @tsv' | column -t -s $'\t'
jq -nr --argjson b "$before" --argjson st "$st" '
	$st | keys[] as $i | [$i, "state", "snmp oper \($st[$i].oper) speed \($st[$i].speed) desc \($st[$i].description)",
		"cli oper \($b[$i].oper) speed \($b[$i].speed) desc \($b[$i].description)"] | @tsv' | column -t -s $'\t'
