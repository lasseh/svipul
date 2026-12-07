#!/usr/bin/env bash
# Usage: compare.sh TARGET ADDRESS SNMP_HOST GNMI_HOST|- IFACE...
#
# Holds svipul's SQL rows up against the device's own counters. Reads the
# ge-0/0/* interfaces from the CLI, posts one order for TARGET, reads the
# CLI again, and prints each SQL value beside the CLI field it maps to:
# "same" when both CLI reads and the value are equal, "within" when the
# value lies between the reads, else "DIFFERS". A CLI field that one of
# the reads does not have is "MISSING". GNMI_HOST's newest
# non-null value per column is up to a minute older (10 s samples, and
# its clock runs behind), so it is "older" when at or below the CLI.
#
# Every run first checks those verdicts on fixed values, one of them
# wrong on purpose. With no arguments it does that, prints the usage
# and exits 2; a failed check exits 1.
#
# Run from ~/svipul on c-lab-srv-1 with SSHPASS set to the nodes' admin
# password, the worker running and nothing else posting orders, so the
# newest SNMP row is this order's.
set -euo pipefail

# One tab-separated row per interface and column, from the two CLI reads
# ($1, $2), the SNMP row ($3) and the gNMI values ($4, or null).
#
# Which CLI field each column is: octets and unicast were found on quiet
# up ports. The other columns were 0 there, as were dozens of CLI fields,
# so they are mapped by name, and the drops fields are a guess.
verdicts() {
	jq -nr --argjson b "$1" --argjson a "$2" --argjson s "$3" --argjson g "$4" '
		{in_octets: "ts.input-bytes", out_octets: "ts.output-bytes",
		 in_unicast_pkts: "mac.input-unicasts", out_unicast_pkts: "mac.output-unicasts",
		 in_multicast_pkts: "mac.input-multicasts", out_multicast_pkts: "mac.output-multicasts",
		 in_broadcast_pkts: "mac.input-broadcasts", out_broadcast_pkts: "mac.output-broadcasts",
		 in_errors: "in.input-errors", out_errors: "out.output-errors",
		 in_discards: "in.input-drops", out_discards: "out.output-drops"} as $map
		| def judge($v; $lo; $hi): if $v == null then "-" elif $lo == null or $hi == null then "MISSING"
			elif $lo == $v and $v == $hi then "same"
			elif $lo <= $v and $v <= $hi then "within" else "DIFFERS" end;
		def older($v; $lo; $hi): if $v == null then "-" elif $lo == $v and $v == $hi then "same"
			elif $v <= $hi then "older" else "DIFFERS" end;
		$s | keys[] as $i | $map | to_entries[] | .key as $c | .value as $f
		| $s[$i][$c] as $v | $b[$i][$f] as $lo | $a[$i][$f] as $hi | ($g // {})[$i][$c] as $gv
		| [$i, $c, $f, "cli \($lo)..\($hi)", "snmp \($v) \(judge($v; $lo; $hi))",
			"gnmi \($gv // "-") \(older($gv; $lo; $hi))"]
		| @tsv'
}

# The self-check: a match, a value between the reads, an older one, a
# planted difference, a missing value and a CLI field missing from the
# first read must each get their verdict. jq sorts null below every
# number, so without its own verdict the last one would be "within".
want=$(printf '%s\t%s\t%s\n' \
	in_octets 'snmp 10 same' 'gnmi 10 same' \
	out_octets 'snmp 15 within' 'gnmi 5 older' \
	in_unicast_pkts 'snmp 25 DIFFERS' 'gnmi 25 DIFFERS' \
	out_unicast_pkts 'snmp null -' 'gnmi - -' \
	in_multicast_pkts 'snmp 15 MISSING' 'gnmi - -')
got=$(verdicts '{"p":{"ts.input-bytes":10,"ts.output-bytes":10,"mac.input-unicasts":10}}' \
	'{"p":{"ts.input-bytes":10,"ts.output-bytes":20,"mac.input-unicasts":20,"mac.input-multicasts":20}}' \
	'{"p":{"in_octets":10,"out_octets":15,"in_unicast_pkts":25,"in_multicast_pkts":15}}' \
	'{"p":{"in_octets":10,"out_octets":5,"in_unicast_pkts":25}}' | cut -f2,5,6 | sed -n 1,5p)
[ "$got" = "$want" ] || { printf '%s: self-check failed, got:\n%s\n' "$0" "$got" >&2; exit 1; }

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
./netlab-bin/svipul-addjob -f docs/netlab-testing/junos-telemetry/lab.toml "$order" 2>/dev/null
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

verdicts "$before" "$after" "$s" "$g" | column -t -s $'\t'
jq -nr --argjson b "$before" --argjson st "$st" '
	$st | keys[] as $i | [$i, "state", "snmp oper \($st[$i].oper) speed \($st[$i].speed) desc \($st[$i].description)",
		"cli oper \($b[$i].oper) speed \($b[$i].speed) desc \($b[$i].description)"] | @tsv' | column -t -s $'\t'
