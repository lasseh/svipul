==========================
Testing against Junos labs
==========================

``make agenttest`` runs the worker against net-snmp. This page covers the
next step that R22 in ``docs/adr/0001-design-rules.md`` asks for: the same
worker against real Junos SNMP agents, the vJunos nodes netlab runs on
c-lab-srv-1. vJunos runs the Junos SNMP daemon and fills the real
interface, BGP, LLDP and Juniper tables. It is not slow hardware, though.
Timings from these labs are not the evidence R8 asks for before request
sizes change. The EX3300 orders in ``docs/examples/orders/ex`` are still
needed for that.

Everything on this page was run on 2026-12-06. The results are at the end.
``junos-telemetry/README.rst`` covers writing SNMP into junos-telemetry's
tables, next to its gNMI data.

The lab server
==============

``c-lab-srv-1.netops.vegvesen.no`` (146.2.194.121) is set up by the
``netlab`` role in the netops-infra repository. That role's README explains
netlab on this server. Everyone works as the shared ``netlab`` account::

	ssh netlab@c-lab-srv-1.netops.vegvesen.no

The node management networks are bridges on that host: ``nl_mgmt_<id>``,
with 192.168.<id>.0/24 and fd00:df:1ab:<id>::/64. Nothing else can reach
them, so svipul runs on the lab server. containerlab writes every node into
the server's ``/etc/hosts`` as ``clab-ml-<id>-<node>``, with both
addresses.

The target is ``netops-lab``: lab 14, in ``/opt/netlab/labs/netops-lab``.
It has ten Junos nodes on four builds:

=============== ============= ======================= ================
Device          Junos         Nodes (netops-)         192.168.14.x
=============== ============= ======================= ================
vjunos-router   26.2R1.7      router-1, router-2      101, 103
vjunos-router   23.4R2-S2.1   router-3, -4, -5        105, 106, 107
vptx (Evolved)  26.2R1.7-EVO  evo-1, evo-2            102, 108
vjunos-switch   26.2R1.7      switch-1, -2, -3        104, 109, 110
=============== ============= ======================= ================

- Every node runs OSPF, iBGP (AS 65014) and LLDP, and has
  ``system management-instance``: the management port is in ``mgmt_junos``.
- It is also netops-automation's lab. Those workers commit changes to it
  as merges, so a community added here survives them, unless a change
  deletes ``snmp`` or rolls back past it. Some nodes carry test values in
  ``snmp location`` and ``contact``, so sysLocation and sysContact can
  change during a run. Do not take the lab down or restart it for a test.
- ``junos-gnmi`` (lab 16, 192.168.16.101-103) is the second choice. It has
  a 26.2 router, a 23.4 router and a 26.2 switch, and the junos-telemetry
  collector uses it. The same template works there.
- The netlab role's README lists a vJunos 26.2 fault: an fxp0 that stops
  sending. On 2026-12-06 one SSH login to netops-router-3 timed out while
  ``netlab connect`` to it worked, and the first two SNMP requests to
  netops-router-4 got no answer. When a node stops answering during a
  test, check it with ``snmpget`` before blaming svipul.
- Only the vPTX nodes (evo-1, evo-2) answer on their IPv6 management
  address. To the vjunos-router and vjunos-switch nodes, ping and SNMP
  over IPv6 time out from the server, although fxp0 has the address. IPv6
  tests use netops-evo-1, ``fd00:df:1ab:14::8``.

Step 1: svipul on the server
============================

The server has Docker but no Go. Build on your machine, from the top of
this repository, and copy only what the worker reads::

	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o netlab-bin/ ./cmd/svipul-snmp ./cmd/svipul-addjob
	rsync -a --delete mibs docs netlab-bin netlab@c-lab-srv-1.netops.vegvesen.no:svipul/

``GOARCH`` matters: on an ARM Mac, ``GOOS=linux`` alone gives arm64.

net-snmp is the reference: what svipul returns is compared with it. Build
it once on the server as an image::

	docker build -t svipul-netsnmp - <<'EOF'
	FROM alpine
	RUN apk add --no-cache net-snmp-tools
	EOF
	alias snmp='docker run --rm --network host svipul-netsnmp'

Step 2: SNMP on the nodes
=========================

``svipul-snmp.j2`` next to this page is a netlab custom configuration. It
sets a read-only v2c community, ``svipul-lab``, answered in ``mgmt_junos``
to clients on the lab management networks, with ``routing-instance``
under the community and ``routing-instance-access``, as Junos documents
for this case.

All four builds answer the plain ``svipul-lab`` with the whole device:
every interface, BGP peer and LLDP neighbour. ``mgmt_junos@svipul-lab``
answers too, but with the view of that instance only: fxp0 and fxp0.0 in
ifTable, and ``mgmt_junos@`` in front of sysName. svipul uses the plain
form, as ``lab.toml`` sets it.

Start with one node, and check that the config landed before blaming the
community::

	cd /opt/netlab/labs/netops-lab
	cp ~/svipul/docs/netlab-testing/svipul-snmp.j2 .
	netlab config svipul-snmp.j2 --limit netops-router-1
	netlab connect -q netops-router-1 show configuration snmp
	snmp snmpget -v2c -c svipul-lab 192.168.14.101 .1.3.6.1.2.1.1.5.0

If it does not answer, check ``show snmp statistics`` on the node
(``netlab connect netops-router-1``). Then one node of each other build
(``--limit netops-router-3,netops-evo-1,netops-switch-1``), then all nodes
(no ``--limit``). IPv6 works on the vPTX nodes only::

	snmp snmpget -v2c -c svipul-lab 'udp6:[fd00:df:1ab:14::8]' .1.3.6.1.2.1.1.5.0

``netlab config`` does not last past ``netlab down``. To keep it, add
``svipul-snmp`` to each node's ``config:`` list in ``topology.yml``, next
to ``lab-logins``. That file is kept by hand: the netlab role never writes
under ``/opt/netlab/labs``. It was not changed on 2026-12-06, so the
community is gone after the next ``netlab down``.

To remove it from a node, log in with ``netlab connect <node>`` and run::

	configure
	delete snmp community svipul-lab
	delete snmp routing-instance-access
	commit and-quit

Step 3: running the worker
==========================

RabbitMQ in Docker, published on the loopback only. Port 5672 was free on
2026-12-06::

	docker run -d --rm --name svipul-rabbitmq -p 127.0.0.1:5672:5672 \
		-e RABBITMQ_DEFAULT_USER=svipul -e RABBITMQ_DEFAULT_PASS=svipul \
		rabbitmq:alpine

Wait for ``Server startup complete`` in ``docker logs svipul-rabbitmq``
(a few seconds). The worker runs as a plain process, so it resolves the
``clab-ml-*`` names from the server's ``/etc/hosts`` and reaches the
management bridges. Run it in tmux, so it outlives the SSH session::

	cd ~/svipul
	tmux new-session -d -s svipul-worker \
		"./netlab-bin/svipul-snmp -f docs/netlab-testing/lab.toml >>out.json 2>>worker.log"

The orders for the tests below are in ``docs/examples/orders/lab/``, all
aimed at netops-router-1 (R21). ``run.sh`` next to this page posts one of
them, aimed at the targets you name, waits until each has ended, and
saves what the worker logged and sent to ``results/<order>.log`` and
``.json``::

	cd ~/svipul
	docs/netlab-testing/run.sh get-system
	docs/netlab-testing/run.sh elements clab-ml-14-netops-router-1 clab-ml-14-netops-router-3 \
		clab-ml-14-netops-evo-1 clab-ml-14-netops-switch-1
	jq -c '.metrics[] | [.metadata.target, .data.ifName, .data.ifOperStatus]' results/elements.json

Do not truncate ``out.json`` or ``worker.log`` while the worker runs: it
keeps writing at its old offset.
``svipul-addjob -f docs/netlab-testing/lab.toml -sleep 60s <orders>``
posts the same orders every minute. That is the shell scheduler of R4.

To stop, press Ctrl-C in the worker's session and run
``docker stop svipul-rabbitmq``. ``--rm`` removes the container.

Step 4: what to test
====================

Run each order on one node of each build: netops-router-1, -router-3,
-evo-1 and -switch-1. Check the result against ``snmp snmpwalk`` (or
``snmpget``) for the same OIDs: the same rows and the same values, apart
from counters that moved. The codes below are for referring to the tests.
Each test names the ADR rule or known gap it checks, and the order in
``docs/examples/orders/lab/`` it uses.

A script that compares two outputs proves nothing until it has reported
a difference. Give it one planted on purpose first, and only then trust
its "same". ``junos-telemetry/compare.sh`` does that at the start of
every run.

The net-snmp image has the standard MIBs of alpine, which lack BGP4-MIB,
LLDP-MIB and Juniper's: give net-snmp numeric OIDs for those. With
``-Oq`` it prints enums without their number (``up``, where svipul sends
``up(1)``) and MAC octets without a leading zero (``2:a``). The groups of
a ``2x`` hint lose their leading zeros as well (``e00:65ff``, where svipul
sends ``0e00:65ff``, D17). Remove these differences before a ``diff``.

Correctness: what only a real Junos agent shows.

T1 Get
	sysName.0, sysDescr.0, sysUpTime.0 and sysObjectID.0, first by name,
	then by numeric OID, then with ``"result"`` set to ``Resolve`` and to
	``OID``. Passes when the values match snmpget, names come back as names
	and numbers as numbers (R10), and sysObjectID is the numeric text under
	``.1.3.6.1.4.1.2636`` (G15). Orders ``get-system``,
	``get-system-numeric``, ``get-system-oid``,
	``get-system-numeric-resolve``.

T2 Walk
	ifTable and ifXTable. Passes when the ifIndex rows are the ones
	snmpwalk returns and the order ends OK. Record the run time and row
	count for each build. Order ``walk-if``.

T3 GetElements on Junos interface names
	The OID list of ``docs/examples/orders/ex/elements.json``, with the
	physical pattern ``^(ge|xe|et)-[0-9]+/[0-9]+/[0-9]+$``, then the
	logical one, the same with ``\.[0-9]+`` before the ``$``. Passes when
	the elements and values are those snmpwalk gives for the pattern,
	ifPhysAddress is a MAC address and the counters are numbers (R13).
	Orders ``elements``, ``elements-logical``.

T4 The interface map
	The same GetElements order twice within MaxMapAge: the second does not
	walk ifName again (debug log). Then BuildMap and ClearMap as
	``docs/API.rst`` describes them. Then add a unit to a port the node
	does not use, and run the order with a pattern that matches it. Passes
	when the new unit is missing until ClearMap or MaxMapAge, then present
	(R15). Delete the unit afterwards. Orders ``elements-logical``,
	``build-map``, ``clear-map``. ge-0/0/11 on netops-router-1 has no
	config; two netlab templates add and remove its unit 0::

		interfaces {
		    ge-0/0/11 {
		        unit 0 {
		            description svipul-t4;
		            family inet;
		        }
		    }
		}

		interfaces {
		    ge-0/0/11 {
		        delete: unit 0;
		    }
		}

	``netlab config <file> --limit netops-router-1`` applies each one.

T5 Elements that match nothing
	``"elements": ["^nosuch-"]``. When this was run it failed as "GET for 0
	nodes" and was requeued (G5), and the test passed by showing that on
	Junos. G5 is fixed since: the order is acked and logged, as L5 below
	shows on Junos. Order ``elements-nomatch``.

T6 A key other than ifName
	bgpPeerState, bgpPeerFsmEstablishedTime and bgpPeerInUpdates with
	``"key": "bgpPeerRemoteAddr"`` and ``"elements": [".*"]``: the index is
	an IP address. Passes with one element per iBGP peer in
	``show bgp summary``, in state ``established(6)``. Order
	``bgp-peers``; net-snmp reads bgpPeerState as
	``.1.3.6.1.2.1.15.3.1.2``.

T7 BITS from a textual convention (G16)
	lldpLocSysCapSupported and lldpLocSysCapEnabled
	(LldpSystemCapabilitiesMap), and a walk of lldpRemTable. G16 was only
	seen with a made-up value. This records what Junos sends and what
	svipul makes of it. Orders ``lldp-caps``, ``walk-lldp-rem``; net-snmp
	reads the two as ``.1.0.8802.1.1.2.1.3.5.0`` and ``.6.0``, and the
	table as ``.1.0.8802.1.1.2.1.4.1``.

T8 Juniper OIDs without a MIB (G17, G18)
	Walk ``.1.3.6.1.4.1.2636.3.1.13.1`` (jnxOperatingTable) with
	``"result": "OID"``. Passes when every value is below that OID (G17).
	Count the copies of the metric in ``out.json``: there is one. Before
	D24 the default output's ``dictsplit`` gave one per OID (G18). Order
	``walk-jnx-operating``.

T9 Juniper's own MIBs
	Juniper's MIB package, put its directory in ``MibPaths`` and add
	JUNIPER-SMI and JUNIPER-MIB to ``MibModules`` in a copy of
	``lab.toml``. MibModules replaces the default list, so copy that list
	from ``config.go`` first. No URL for a 26.2 package was found on
	2026-12-06; the 23.4 one is public and has the same jnxOperatingTable::

		https://www.juniper.net/documentation/software/junos/junos234/juniper-mibs-23.4R1.10.zip

	The worker finds a module by the name inside its file, so
	``JuniperMibs`` goes in as it is. Then Get jnxOperatingCPU and
	jnxOperatingTemp by name, and GetElements on the jnxOperatingTable with
	``"key": "jnxOperatingDescr"``, whose index has four parts. Passes when
	the worker starts, which means the files parsed, and the names
	resolve to the values T8 returned. Orders ``jnx-operating-get``,
	``jnx-operating-elements``.

	The run of 2026-12-06 used gosmi, which finds a module by file name,
	so ``mib-jnx-smi.txt`` and ``mib-jnx-chassis.txt`` were copied as
	``JUNIPER-SMI`` and ``JUNIPER-MIB``. With gomib it ran as above
	(L12).

Behaviour: load, failures and the rules that protect devices.

T10 The host lock (R6)
	Post the T2 walk five times at once for one target (one
	``svipul-addjob`` call, five copies of the file). Passes when two runs
	never overlap: one runs, the others fail with "target still locked" and
	are requeued once, 1 to 10 s later (R7). A requeued order runs if the
	lock is free by then, and is dropped if not. Then post it
	once each under three names of netops-evo-1: the clab name,
	192.168.14.102 and fd00:df:1ab:14::8. All three run at once. That is
	expected, because the lock is keyed on the target string; it is why an
	issuer uses one name per device. Order ``walk-if``.

T11 All nodes at once
	One T3 order per node, all ten posted together, with the default ten
	workers: first after a ClearMap on each, then again with the maps
	cached. Passes when all ten are OK and the total time is close to the
	slowest node rather than the sum. Record the time per build. Orders
	``clear-map``, ``elements``.

T12 Failures
	A target with no node behind it (192.168.14.200), and netops-router-1
	with ``"community": "wrong"``. Passes when each one fails after the
	session timeout (3 s, one retry, exponential), is requeued once after
	1 to 10 s, then dropped (R7), and when neither ``worker.log`` nor
	``out.json`` shows the community (R12, R18). Orders
	``get-unreachable``, ``get-wrong-community``. Since D15 such an order
	is dropped the first time and not requeued.

T13 IPv6 (G7)
	Get on netops-evo-1's IPv6 address, then on its clab name, which has
	both addresses. Passes when the literal works or fails with a clear
	error. For the name, record which family the request used
	(``sudo tcpdump -ni nl_mgmt_14 udp port 161``). G7 says the family
	cannot be chosen; this shows which one is used. Order ``get-system``.
	Since this was run, a name with both addresses is asked over IPv6
	first (D10): L2 and L3 below.

T14 Soak
	``svipul-addjob -sleep 60s`` with one T3 order per node, for two hours,
	in tmux under ``timeout 2h``, with the worker's RSS written down once a
	minute in another. Passes with no FAIL except from a node that fails
	snmpget too, worker memory (``ps -o rss``) flat after the first
	MaxMapAge, and each map rebuilt once per MaxMapAge (debug log).

T15 InfluxDB end to end
	``output-influx/`` next to this page sends to both InfluxDB and stdout.
	Start InfluxDB with the org, bucket and token it expects, and the
	worker with a copy of ``lab.toml`` whose ``OutputConfig`` is
	``docs/netlab-testing/output-influx``::

		docker run -d --rm --name svipul-influxdb -p 127.0.0.1:8086:8086 \
			-e DOCKER_INFLUXDB_INIT_MODE=setup \
			-e DOCKER_INFLUXDB_INIT_USERNAME=svipul \
			-e DOCKER_INFLUXDB_INIT_PASSWORD=svipul-lab \
			-e DOCKER_INFLUXDB_INIT_ORG=svipul \
			-e DOCKER_INFLUXDB_INIT_BUCKET=svipul \
			-e DOCKER_INFLUXDB_INIT_ADMIN_TOKEN=svipul-lab-token \
			influxdb:latest

	Then the T3 and T14 orders. Passes when the Counter64 counters are
	stored. Skogul writes unsigned values with a ``u`` suffix, which
	InfluxDB 2 accepts and 1.x rejects, so the result holds only for the
	major ``influxdb:latest`` was that day; production's is not confirmed.

Results, 2026-12-06
===================

svipul at e2c84a1, on lab 14 with the community on all ten nodes, the
default ``lab.toml`` (ten workers, MaxMapAge 1h) and RabbitMQ 4.4.1.

T1 Pass on all four builds
	The values match snmpget. sysObjectID is ``.1.3.6.1.4.1.2636.1.1.1.2.108``
	on both router builds, ``.555`` on vPTX and ``.102`` on the switch. The
	two orders keyed on OIDs sent four copies of the metric each (G18).

T2 Pass
	The same ifIndex rows and number of values as snmpwalk:

	============ ==== ====== ========
	Build        Rows Values Run time
	============ ==== ====== ========
	router 26.2  67   2747   470 ms
	router 23.4  66   2706   440 ms
	vPTX 26.2    46   1886   450 ms
	switch 26.2  60   2460   430 ms
	============ ==== ====== ========

T3 Pass
	Twelve physical and twelve logical interfaces on each build. All ten
	columns compared (name, both statuses, speed, type, MAC, descr, alias,
	ifInErrors, ifOutQLen) equal net-snmp's once the formats are made the
	same. 40 to 70 ms with the map built in the run, 20 to 30 ms without.

T4 Pass
	The second order did not walk ifName. A new unit, ge-0/0/11.0 (ifIndex
	561), was missing while the map was cached and present after ClearMap
	and BuildMap. Junos removed ge-0/0/11.16386 when unit 0 was added, so
	there were still twelve. With the unit deleted again and the map stale,
	the 17 OIDs of index 561 came back NoSuchInstance, were logged and
	skipped, and the order was OK with eleven; ge-0/0/11.16386, now index
	551, was missing until the map was rebuilt.

T5 As G5 says
	"refusing to carry out GET for 0 nodes", requeued after 3 s, dropped.

T6 Pass
	Nine peers on each node, all ``established(6)``, the set snmpwalk and
	``show bgp summary`` give. bgpPeerFsmEstablishedTime is 2079260 s, the
	3w3d 1:34 the CLI shows.

T7 G16 seen on a device, and a new gap (G19)
	Every build sends one byte, 0x28, for both capability objects: bridge(2)
	and router(4). svipul sends ``"28"``. lldpRemTable has the rows and
	values snmpwalk gives (nine neighbours on router-1, two on the
	others), but lldpRemChassisId, a MAC address in an LldpChassisId,
	which has no DISPLAY-HINT, arrives in the JSON as ``,k`` and U+FFFD
	characters: the bytes are lost (G19).

	Run again with G19 fixed (1613627), the same order on the same four
	nodes: all 15 chassis IDs are the hex that ``snmpwalk -Ox`` gives for
	lldpRemChassisId (``2C 6B F5 DA 22 C0``), and every other
	lldpRemTable value equals the first run's. The two runs are
	``results/walk-lldp-rem.e2c84a1.json`` and
	``results/walk-lldp-rem.json`` on the lab server.

T8 Pass for G17, G18 at scale
	150 OIDs on the router and switch builds and 348 on vPTX, all under
	the requested OID and the same set snmpwalk gives. Each order sent one
	copy of the metric per OID: 150 and 348 copies.

T9 Pass
	With the 23.4R1.10 JUNIPER-SMI and JUNIPER-MIB the worker started and
	the names resolved with the four-part index (``9.1.0.0`` is Routing
	Engine 0). GetElements keyed on jnxOperatingDescr found Routing Engine 0
	and the FPC on every build. Buffer and temperature equal net-snmp's; CPU
	moves between reads.

T10 Pass
	Of five walks of router-1, one ran and four failed "target still
	locked" and were requeued after 1, 1, 3 and 6 s. The runs started at
	:28, :29, :31 and :34, half a second each, never at once. Two requeued
	orders came back in the same second: one ran, the other found the lock
	taken and was dropped. The three names of evo-1 ran in the same second,
	650 to 690 ms each against 450 ms alone.

T11 Pass, with one blip
	With the maps cleared, nine nodes were OK in 50 to 160 ms. router-4's
	map build got no answer to its GetBulk or the retry (9 s), was requeued
	after 3 s and was OK in 60 ms: 12.6 s for all ten. Its agent counted
	no dropped request: ``netlab connect -q netops-router-4 show snmp
	statistics`` gave 84 packets in, 84 out and 0 for every kind of drop.
	Those are counters since the agent started, and the output was not
	saved. Five more cold runs were OK in 40 to 50 ms, and the other nodes
	polled for the first time had no such trouble. X3 below has a capture
	of a node that gives no answer. With the maps cached, all ten were OK in 20 to
	50 ms, 1.0 s in all. Per node, from ``worker.log``:

	============ ====================== ==============
	Build        Maps cleared           Maps cached
	============ ====================== ==============
	router 26.2  50, 50 ms              30, 30 ms
	router 23.4  50, 70 ms; router-4    20, 20, 20 ms
	             9 s, then 60 ms
	vPTX 26.2    70, 160 ms             40, 30 ms
	switch 26.2  70, 70, 60 ms          40, 50, 50 ms
	============ ====================== ==============

T12 Pass
	Each attempt took 9 s (3 s, then 6 s), was requeued once, after 10 and
	4 s, then dropped: 28 s from post to drop, near ``svipul-addjob``'s
	30 s TTL. A failing order holds its worker for the attempt and the
	sleep before the requeue. A wrong community looks like a dead host:
	Junos does not answer it. Neither community appears in ``worker.log``
	or ``out.json``.

T13 Pass
	The IPv6 literal works on evo-1. For a clab name svipul used IPv4, on
	evo-1 and router-1 both, although ``getent ahosts`` lists the IPv6
	address first. The capture is ``/tmp/t13.pcap.txt`` on the lab server:
	``sudo tcpdump -lni nl_mgmt_14 -c 4 "udp port 161 and (host ...)"``
	around one ``get-system`` order for each name, and it holds a request
	and an answer over IPv4 for each node, at 15:03:10 and 15:03:11. On
	this lab a name with both addresses meant IPv4 (G7). Why Go's resolver
	chose IPv4 was not looked into: RFC 6724, which puts IPv4 ahead of ULA
	IPv6 (``fd00::/8``), is a likely reason, not one a run showed.

T14 Pass, with ten blips like T11's
	15:06 to 17:06, 1200 orders, 120 per node. With nine requeues that
	made 1209 runs, and 1199 of them were OK in 20 to 100 ms. Ten runs
	timed out on both tries (9 s). All ten were on the router and switch
	builds, which had 960 of the orders. None were on vPTX, which had
	240. Nine were OK when requeued 2 to 10 s later. router-2's requeue at
	16:31 timed out too and was dropped (R7); its next order, a minute
	later, was OK. No snmpget ran alongside, so the pass criterion's check
	is not met to the letter. Each node answered again within a minute,
	and the blips came only from the vJunos builds. Nothing in this run
	showed whether the node or the path lost the requests. X3 below has a
	capture.

	Worker RSS (``ps -o rss``) had a median of 72.6 MiB in the first ten
	minutes, and 74.4 MiB in the last ten minutes of each hour. It ranged
	from 64.5 to 76.8 MiB. At the end the worker had seven files open: one
	socket, the AMQP connection. The queue was empty, with nothing
	unacked. Six maps were built in the first run. The other four were
	still cached from T15's run a minute before. All ten aged out at
	16:06:03 and were rebuilt once in that run. The open files are from
	``ls -l /proc/<pid>/fd``, the queue from ``rabbitmqctl list_queues name
	messages messages_unacknowledged consumers`` (``svipul 0 0 1``), both
	at 17:08 and not saved. InfluxDB holds an ``ifHCInOctets`` point per
	interface, twelve per OK run: a Flux ``count()`` of that field per
	target from 15:05 to 17:07 gave 1440 for nine nodes and 1428 for
	router-2. The worker log of the soak was ``/tmp/soak.log``, which is
	gone; the RSS samples are in ``results/soak/rss``.

T15 Pass on InfluxDB v2.10.1
	That was ``influxdb:latest`` that day. Twelve ifHCInOctets points per
	node from T3; the Counter64, Counter32 and Gauge32 values are stored as
	``unsignedLong``, the rest as strings. The tags are ``target`` and
	``ifName``, and the data has a string field ``ifName`` too. InfluxDB 2
	keeps both. Whether 3.x refuses a name used for a tag and a field was
	not run and has no source in the session that wrote this.
	Production's major is still not confirmed.

	This said until 2026-12-06 that the tag holds the ifIndex. The run
	listed the tag keys, not their values, so it did not show that. The
	example output's ``dictsplit`` makes the tag from each top-level key
	of the result's data. In ``make agenttest`` that is the name for a
	GetElements order (``eth0``), the index for a walk without a key
	(``1``) and ``0`` for a GET of ``sysName.0``. Nobody has read the
	tag's values back from the lab's InfluxDB. Since 2026-12-07 the
	packaged config names the tag ``element`` (D13);
	``output-influx/default.json`` here is the config of this run and
	keeps ``ifName``.

The fixes of 2026-12-06, on the lab
===================================

svipul at 2331ba2, which has the four fixes below, on labs 14 and 16 with
ten listeners and RabbitMQ as in step 3. Run on 2026-12-06 from 23:51 to
00:03 CET the next day. The scripts that posted the orders (``lc1.sh`` to
``lc5.sh``), the worker logs and the captures are in
``~/svipul/results/lab-checks`` on the server.
``sudo tcpdump -ni nl_mgmt_14 udp port 161`` ran beside L1 to L3.

L1 An order without a mode (D7). Pass
	``{"target": "clab-ml-14-netops-router-1", "id": "no-mode", "oids":
	["sysName.0"]}``. One log line: ``order json unmarshal: order for
	"clab-ml-14-netops-router-1" has no mode``. No packet on UDP 161, and
	the queue was empty afterwards, so nothing was requeued.

L2 IPv6 first (D10). Pass
	``get-system`` for ``clab-ml-14-netops-evo-1``, a name with both
	addresses on a node that answers over IPv6. One request and one
	answer, both over IPv6 (``fd00:df:1ab:14::8``), ``OK 0s``. T13 had
	IPv4 for this name.

L3 IPv4 when IPv6 gives no answer (D10). Pass
	``get-system`` for ``clab-ml-14-netops-router-1``, twice. The first
	order logged ``no answer over IPv6 (fd00:df:1ab:14::3), using IPv4
	(192.168.14.101)`` 3 s after it started, and was ``OK 3s``. The second,
	5 s later, went straight to IPv4: ``OK 0s``.

	The capture has only the IPv4 requests. A second capture of everything
	to and from router-5 and router-2 shows why: the server sends three
	neighbour solicitations for the node's IPv6 address, gets no
	advertisement, and never sends the request. All eleven vJunos-router
	and vJunos-switch nodes of the two labs were moved to IPv4 after 3 s
	over IPv6. The two vPTX nodes were polled over IPv6.

	Two orders failed after 12 s, for netops-router-3 (in L5) and
	netops-router-5 (in L6): after the 3 s over IPv6, the map build got no
	answer over IPv4 either, for 9 s. Both were OK on the requeue, which
	went straight to IPv4, and a repeat on router-5 was answered at once.
	T11 saw the same blip on a map build for router-4, before this change.
	All three nodes run 23.4. X3 below has a capture of it.

L4 A database that is down (D12). Pass
	See "A database that is down" in ``junos-telemetry/README.rst``.

L5 Elements that match nothing (G5). Pass
	``elements-nomatch`` for router-1, router-3, evo-1 and switch-1. Each
	logged ``no element matches ["^nosuch-"]`` and was ``OK``. T5 had "GET
	for 0 nodes" and a requeue. router-3's first try is the 12 s failure
	under L3.

L6 Targets that do not answer. Measured, and a gap: G22
	31 orders for targets that do not answer: a GET for each of
	192.168.14.201 to .230, where there is no host, and one for
	``clab-ml-16-r2`` with a wrong community, a name with both families.
	Ten ``elements`` orders, one for each node of lab 14. Each mix was
	posted by one ``svipul-addjob``, so its orders all expired 30 s after
	the post.

	==================================  ========  =======================
	Order of the post                   Nodes OK  Seconds after the post
	==================================  ========  =======================
	The ten for the nodes alone         10 of 10  0 to 3; router-5 20
	The 31 first, then the ten          0 of 10   none ran
	Mixed, three silent to one node     6 of 10   0, 0, 10, 23, 27 and 28
	==================================  ========  =======================

	In the third row the name came first, then three silent targets and
	one node, ten times. A silent target holds a listener for its 9 s
	attempt (12 s the first time for the name with both families) and for
	the 1 to 10 s the listener sleeps before the requeue. In the second
	row the queue was empty 44 s after the post. By then twenty of the
	silent orders had failed once and ten of those twice, and no listener
	had been free for a node's order inside its 30 s. In the first row
	five nodes were moved to IPv4: four were OK 3 s late, and router-5
	failed once, as under L3.

The second run, 2026-12-07
==========================

Labs 14 and 16 on 2026-12-07 from 08:11 to 08:54 CET, ten listeners,
RabbitMQ as in step 3. X3 ran first, with the worker of the section above.
The rest ran with svipul at 7230b9c, which drops an order that got no
answer (D15) and names the tag ``element`` (D13). The scripts (``lc6.sh``
to ``lc8.sh``) are in ``~/svipul/results/lab-checks`` on the server, the
logs and captures in ``results/x3`` and ``results/lab-checks-2``.

X3 Why a 23.4 node gives no answer. Found for a node left alone for hours
	Ten rounds from 08:11 to 08:46 (``lc6.sh``), each with a ``ClearMap``
	and an ``interface-counters`` order, which builds the map, for
	router-3, router-4 and router-5 (23.4) and for router-1 and switch-1
	(26.2). The script waited 20, 20, 60, 60, 180, 180, 300, 300 and 600 s
	between the rounds, so the orders of one round were posted 60 to 641 s
	after those of the round before (``run.log``). Rounds 2, 4, 6 and 8
	used the IPv4 address, the others the name. ``tcpdump -ni nl_mgmt_14
	"(arp or icmp6 or udp port 161) and (host ...)"`` ran for the 40 s of
	each round (``r1.cap`` to ``r10.cap``). The last worker before this
	had stopped at 23:57 the evening before. Whether anything else sent
	the nodes a packet in those eight hours is not known.

	In the first rounds the three 23.4 nodes answered nothing: router-5
	for 72 s after the first request, router-4 for 76 s and router-3 for
	135 s. The requests left the server. In the captures of that time the
	server asked for each node's MAC address 10 to 16 times and got one
	reply, just before the node's first SNMP answer. The nodes asked for
	the server's MAC address 3 to 7 times, and the captures have the
	server's reply to each. So the node sent and did not take in, ARP included,
	and no request svipul could have sent would have been answered.
	router-1 and switch-1, left alone as long, answered the first request
	within 4 ms.

	Once a node had answered it kept answering. Rounds 4 to 10 had 21
	orders for the 23.4 nodes, the last ones 340 and 641 s after the
	orders before them. All were ``OK`` with every request answered.

	The 12 s failures under L3 look the same in the worker log of that
	run, with shorter silences. router-3 got an snmpget from ``lc1.sh`` at
	23:51, its order of 23:52:32 got no answer, and the requeue was ``OK``
	at 23:52:52. router-5 got one from ``lc2.sh`` seconds before its order
	of 23:54:47 got no answer, and the requeue was ``OK`` at 23:55:07.
	When either node had last been sent a packet before that is not in
	the logs, and no capture ran. The ten timeouts of T14's soak are not
	explained by this: every node was polled once a minute there.

L7 Targets that do not answer, with D15. Pass for the mixes of L6
	The orders and the three posts of L6 again (``lc7.sh``).

	==================================  ========  ================================
	Order of the post                   Nodes OK  Seconds after the post
	==================================  ========  ================================
	The ten for the nodes alone         10 of 10  0 to 3
	The 31 first, then the ten          10 of 10  all at 27
	Mixed, three silent to one node     10 of 10  0, 0, 9 (four), 18 (three), 27
	==================================  ========  ================================

	Each of the 31 silent orders failed once, with ``(requeue: false)``,
	and none ran a second time. The queue was empty 40 s after the second
	post, where it was 44 s in L6, and 37 s after the third. In the second
	row
	the ten ran 3 s before they would have expired, so 31 silent targets
	is about what ten listeners carry inside the 30 s of an order (G22).
	More than 31 was not run.

L8 ``IPv6First=false``. Pass
	The worker with ``lab.toml`` plus ``IPv6First=false``, and
	``get-system`` for ``clab-ml-14-netops-evo-1`` twice. Both were ``OK
	0s``. The capture has two requests and two answers, all over IPv4
	(``192.168.14.102``), and the debug log has ``session to
	192.168.14.102:161`` and no line about IPv6. L2 had IPv6 for this
	name.

L9 A database that hangs. A gap: G23
	See "A database that hangs" in ``junos-telemetry/README.rst``.

L10 The send time limit (D16). Pass, 2026-12-07 at 09:15 CET
	L9 again with svipul at 6d8be7c, and the same with a locked table.
	Every order polled its device while the database did not answer, and
	the ten results the worker stopped waiting for were stored when it
	did. See "The send time limit" in ``junos-telemetry/README.rst``.

The two script changes of 2026-12-07 ran in the same pass. ``run.sh -w 3
get-system 192.168.14.201``, a target that does not answer, printed
``run.sh: not every order had ended after 3 s``; ``run.sh -w 20
get-system clab-ml-14-netops-evo-1`` printed the ``OK`` line and no such
line. ``junos-telemetry/compare.sh`` without arguments printed its usage
and left with 2 on the server's jq 1.7, so its self-check passed there.

The gomib run, 2026-12-07
=========================

Lab 14 on 2026-12-07 from 09:34 to 11:43 CET, ten listeners, RabbitMQ in
a container of its own on port 5673. Two builds that differ only by the
move to gomib: svipul at fb8fe7e (gosmi) and at 8e6fedf (gomib), each in
a tree of its own under ``~/svipul-gomib`` on the server. Neither has
D15 or D16, which came to main while the branch was out, so a target that
gives no answer is still requeued once. The scripts are in
``~/svipul-gomib/scripts``, the diffs in ``~/svipul-gomib/cmp``.

L11 The same orders on gosmi and gomib (G16, D17). Pass
	Thirteen of the orders in ``docs/examples/orders/lab``
	(``ab-orders.sh`` names them), a walk of ``mib-2`` and a walk of
	``.1.0.8802``, for router-1, router-3, evo-1 and switch-1, posted to
	the gosmi worker and then to
	the gomib worker. ``compare.sh`` writes each result as target,
	element, name and value, numbers by type only since counters move,
	and diffs the two. It plants a difference first and fails if that is
	not found. Ten orders gave the same. The others differ where G16 and
	D17 say:

	- ``lldpLocSysCapSupported``, ``lldpLocSysCapEnabled`` and the same
	  two in every row of ``lldpRemTable``: ``"28"`` before,
	  ``"28[bridge(2) router(4)]"`` now.
	- ``entStateAlarm``: ``"80"`` is ``"80[unknown(0)]"`` and ``"02"`` is
	  ``"02[indeterminate(6)]"``. ``unknown`` is the name of bit 0.
	- ``dot1xPaeSystemAuthControl`` on router-1, router-3 and switch-1.
	  gosmi named it ``ieee802dot1mibs`` with the index ``1.1.1.1.0``;
	  gomib has its name and the index ``0``. Junos sends 0, which the
	  enum does not have, so it is ``unknown(0)``.
	- ``ipv6IfIdentifier`` and ``ipv6RouteNextHop`` in full (D17):
	  ``e00:df0:65:7600`` is ``0e00:0df0:0065:7600``.

	The rest of what differs differed as much between two runs of the
	gomib worker (``control.sh``): ``hrSystemDate``, the rows of
	``sysApplElmtRunTable`` and ``tcpConnTable``, and column 19 of
	jnxOperatingTable on evo-1. ``snmpget -Ox`` read the same bytes for
	the objects above (``netsnmp.sh``). Seen with both builds, so not
	changed here: an order with ``"result": "OID"`` sends an OCTET STRING
	as base64, ``bWlkcGxhbmU=`` for a jnxOperatingDescr of ``midplane``.
	(Later: the missing MIB did that, not the ``OID``. Such a value is
	text or hex since D20.)

L12 T9 with gomib. Pass
	The gomib worker with the default modules plus JUNIPER-SMI and
	JUNIPER-MIB, and the ``JuniperMibs`` directory of the 23.4R1.10
	package in ``MibPaths`` as it comes (``jnx.toml``). It started, and
	``jnx-operating-get`` and ``jnx-operating-elements`` were ``OK`` on
	the four nodes. The maps keyed on jnxOperatingDescr had 5 elements,
	and 12 on evo-1.

L13 T10 to T13 and L1 to L3 with gomib. Pass
	``behave.sh``, with the gomib worker just started. Of five walks of
	router-1 at once one ran, four failed on the host lock, and those ran
	one after the other when requeued. evo-1 by its name, its IPv4 and
	its IPv6 address ran at once (T10). A ``ClearMap`` for each of the
	ten nodes and two elements orders were ``OK``, the second without a
	new map (T11). A target with no node and a wrong community failed
	after 9 s, and once more when requeued, as a build without D15 does
	(T12). evo-1 by name was polled over IPv6 (L2, T13). router-1 by name
	went to IPv4 after 3 s, and straight to IPv4 the second time (L3). An
	order without a mode was rejected (L1).

L14 T14 with gomib. Pass, with nine blips and a rise at the end
	The gomib worker, just started, from 09:43 to 11:43 (``soak.sh``,
	``rss.sh``), with ``elements.json`` of ``docs/examples/orders/lab``
	for each node once a minute: 1200 orders, 120 per node, all OK in the
	end. Nine runs timed out on both tries (9 s), all on the router and
	switch builds, and each was OK when requeued. None was dropped. As on
	2026-12-06, no snmpget ran alongside. 1184 runs were OK in 20 to 80
	ms and 16 in about 3 s: the eight router and switch nodes gave no
	answer over IPv6 at the start, and again when their maps aged out,
	and went to IPv4 (D10).

	Worker RSS (``ps -o rss``) had a median of 76.2 MiB in the first ten
	minutes, and 77.0 MiB in the last ten minutes of each hour: 75.8 in
	the first hour, 79.0 in the second. It stayed between 76 and 78 MiB
	from 09:47 to 11:30, across the rebuild of the maps, then rose to 81.8
	MiB by 11:42, and was 73.0 MiB at 11:43, a minute after the last
	order. T14 of 2026-12-06, a gosmi build, had 72.6 and 74.4 MiB. The
	worker had seven files open in 112 of the 122 samples, and never more
	than nine after the first. The ten maps were built at 09:43, aged out
	at 10:43:03 and were rebuilt the next second. At the end the queue
	was empty with nothing unacked (``svipul 0 0 1``). The samples and the
	worker log are in ``~/svipul-gomib/gomib/results/soak``.

The fork run, 2026-12-24
========================

Labs 14 and 16 on 2026-12-24 from 13:57 CET, svipul at 26913c2: gomib, D15
to D20, and our fork of Skogul at v0.32.5-lasseh.3 (D24) in one build. Ten
listeners. Each lab had a tree of its own, ``~/svipul-fork/l14`` and
``l16`` on the server, and a RabbitMQ of its own, on ports 5673 and 5674.
The scripts are in ``~/svipul-fork/scripts``.

L15 T2, T3, T6 to T13, L1 to L3, L5 with the fork build. Pass, T3 and T7 in part
	``l14.sh``, one minute from 13:57:49 with a worker that had just
	started; output in ``l14/l14.log``, each order's log and result in
	``l14/results``. The four nodes are router-1, router-3, evo-1 and
	switch-1. What was new since L12 and L13, or differed from them:

	- T2 and T3. ``cmp.py`` holds ``walk-if`` and ``elements`` up against
	  net-snmp's walk of the two tables. The walks had the same rows and the
	  same number of values: 67 and 2747 on router-1, 66 and 2706 on
	  router-3, 46 and 1886 on evo-1, 60 and 2460 on switch-1. The 13
	  columns it compares by value had no difference, and neither had the 10
	  of them that ``elements`` asks for, for the 12 ports of each node. It
	  plants a difference in each node's walk first and stops if that is not
	  seen.
	- T3 and T7 in part: ``elements-logical`` and ``walk-lldp-rem`` did not
	  run.
	- T8. ``walk-jnx-operating`` gave one metric for each node, with 150
	  values and 348 on evo-1, all below the OID. G18 is gone. Texts such as
	  ``Single Chassis`` came as text and dates as hex, not as base64 (D20).
	- T9. Description, buffer and temperature of Routing Engine 0 are what
	  the walk of T8 returned. CPU moves between reads.
	- T10. Of five walks of router-1 at once, one ran and four found the
	  lock taken. Two of those were requeued after the same 4 s: one ran and
	  the other was dropped, as in T10 of 2026-12-06. The rest ran one after
	  the other.
	- T12. The target with no node and the wrong community failed once each,
	  after 9 s, with ``(requeue: false)`` (D15). Neither community is in
	  ``worker.log`` or ``out.json``.

	router-3, router-4, router-5 and switch-2 answered after 11 s of an
	snmpget every 3 s, the others within one second. The worker started
	after that.

L16 The time limit on a send (D24). Pass
	L9 and L10 again: the database paused for 93 s, and its table locked for
	63 and for 94 s. With 93 and 94 s the sends that waited ended after 60 s,
	nine each time, and new results took their places. The tenth began 55 s
	before the database came back, so it was stored. With a ``CONNECTION
	LIMIT`` of 5 on the role, sends were refused without ``maxconns`` and
	none with 4. The numbers are in "The time limit of the fork" in
	``junos-telemetry/README.rst``.

L17 T14 with the fork build. Memory flat, twelve orders lost
	A worker started for it, from 13:59 to 16:04 (``soak.sh``), with
	``elements.json`` for each node once a minute for two hours: 1200
	orders, 120 per node. 1188 were OK, all but 16 of them in 20 to 130 ms.
	The 16 took 3 s, the move to IPv4 of the eight router and switch nodes
	(D10), once at the start and once an hour later. Lab 16's runs went on
	beside it until 14:09.

	Twelve orders got no answer in 9 s, on seven of the eight router and
	switch nodes and never two in a row for a node. L14 had nine such and
	T14 ten. Those were requeued, and all but one were OK then. With D15
	they are not, so the sample is lost: one in a hundred here. T14 passes
	with no FAIL except from a node that fails snmpget too, and no snmpget
	ran alongside, so that is not shown.

	Memory did not rise as in L14. The worker ran with ``GODEBUG=gctrace=1``.
	After the first ten minutes the live heap was 19 to 21 MB to the end, in
	the 30 lines of the trace that the worker's own log lines did not cut.
	RSS crept from a median of 77.2 MiB (14:09 to 14:49) to 78.7 MiB in the
	last ten minutes, 79.8 at the most, and fell to 67.3 after the last
	order. The highest sample, 81.2, came in the first ten minutes. So
	nothing piles up in the heap. The rise at the end of L14 did not come
	back, so what it was is not shown either.

	The ten maps aged out at 14:59:22 and were rebuilt in the same run. The
	worker had seven files open in 114 of 126 samples and eight in ten. At
	the end the queue was empty with nothing unacked. The samples, the
	worker log and the queue are in ``l14/results/soak``.

X4 Why a start time from vPTX is no date. The device sends text
	In L11 ``sysApplElmtRunTimeStarted`` of evo-1 came as
	``20079-118-32,49:50`` and ``12344-58-51,...`` from both builds. The
	object is a DateAndTime, which is binary. ``snmpbulkwalk -Onx`` of
	``.1.3.6.1.2.1.54.1.2.3.1.5`` on 2026-12-24 read text from evo-1 and
	evo-2, as ``ps`` prints a start time: ``4E 6F 76 20 31 32`` is ``Nov
	12``, in 277 of the 295 rows of each, and ``31 35 3A 30 35 3A 30 34`` is
	``15:05:04``. The display hint makes ``20079-118-32,49:50`` of ``Nov
	12``, and a time that starts with ``08:3`` becomes ``12344-58-51``.
	router-1 and switch-1 send a proper date, ``07 EA 0B 0C ...``. The four
	walks are in ``l14/results/n3``.

Not tested
==========

- An agent that answers ``tooBig`` (D18), and a device that gives its rows
  new indexes while the worker has its map (D19). Nothing in L15 to L17
  caused either. Tests in ``session/session_test.go`` and
  ``snmp/snmp_test.go`` do.
- A node that answers over IPv6 and then stops, an agent that answers the
  first request with an error, and a session that started with one try
  losing a later packet. No run on a device has shown them. Tests in
  ``snmp/family_test.go`` and ``session/session_test.go`` do.
- How long a 23.4 node has to be left alone before it goes silent as in
  X3. Ten minutes was not enough. A night was, if nothing else on the
  server polled the nodes in it.
- What raised the worker's memory in the last twelve minutes of L14. L17
  had no such rise, and a flat heap.
- What lost the requests in the soaks (T14, L14, L17).
- More than 31 silent targets in one round with D15 (L7).
- A database that never answers again, and one that is slow but answers.
  94 s was the longest (L16).
- Why Go's resolver chose IPv4 for a name with both families (T13).
- Whether InfluxDB 3.x takes a name used for a tag and a field (T15).
  InfluxDB is not a target (D8).
- Real hardware, and a slow device (R22). Every node here is a VM.
