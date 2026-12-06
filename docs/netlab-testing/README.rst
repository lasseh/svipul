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

Nothing on this page has been run yet (2026-12-06). Step 2 finds out which
SNMP configuration the nodes answer to. Correct this page with what it
shows.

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
  ``netlab connect`` to it worked. When a node stops answering during a
  test, check it with ``snmpget`` before blaming svipul.

Step 1: svipul on the server
============================

The server has Docker but no Go. Build on your machine, from the top of
this repository, and copy only what the worker reads::

	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o netlab-bin/ ./cmd/svipul-snmp ./cmd/svipul-addjob
	rsync -aR --delete mibs docs netlab-bin netlab@c-lab-srv-1.netops.vegvesen.no:svipul/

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
to clients on the lab management networks. Junos documents
``routing-instance`` under a community, and ``routing-instance-access``,
for this case. What it does not settle is whether a client then sends
``svipul-lab`` or ``mgmt_junos@svipul-lab``. This step finds that out, on
each build.

Start with one node::

	cd /opt/netlab/labs/netops-lab
	cp ~/svipul/docs/netlab-testing/svipul-snmp.j2 .
	netlab config svipul-snmp.j2 --limit netops-router-1
	snmp snmpget -v2c -c svipul-lab 192.168.14.101 .1.3.6.1.2.1.1.5.0
	snmp snmpget -v2c -c mgmt_junos@svipul-lab 192.168.14.101 .1.3.6.1.2.1.1.5.0
	grep netops-router-1 /etc/hosts
	snmp snmpget -v2c -c svipul-lab 'udp6:[fd00:df:1ab:14::3]' .1.3.6.1.2.1.1.5.0

The last command takes the IPv6 address that ``grep`` prints. If neither
form answers, check ``show snmp statistics`` on the node (``netlab connect
netops-router-1``). Then try the community with ``clients`` directly under
it, without the ``routing-instance`` block.

Repeat on one node of each other build (``--limit netops-router-3``,
``netops-evo-1``, ``netops-switch-1``), then all nodes (no ``--limit``).
Write down here which form each build takes. If it is
``mgmt_junos@svipul-lab``, set that in ``lab.toml``.

``netlab config`` does not last past ``netlab down``. To keep it, add
``svipul-snmp`` to each node's ``config:`` list in ``topology.yml``, next
to ``lab-logins``.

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

The worker runs as a plain process, so it resolves the ``clab-ml-*`` names
from the server's ``/etc/hosts`` and reaches the management bridges::

	cd ~/svipul
	./netlab-bin/svipul-snmp -f docs/netlab-testing/lab.toml >out.json 2>worker.log

From a second session, post an order and read the result::

	cat >/tmp/get.json <<'EOF'
	{
		"target": "clab-ml-14-netops-router-1",
		"mode": "Get",
		"oids": ["sysName.0", "sysDescr.0", "sysObjectID.0"]
	}
	EOF
	cd ~/svipul
	./netlab-bin/svipul-addjob -broker amqp://svipul:svipul@127.0.0.1:5672/ /tmp/get.json
	grep -E ' (OK|FAIL) ' worker.log
	tail -n 1 out.json

``svipul-addjob -sleep 60s <orders>`` posts the same orders every minute.
That is the shell scheduler of R4. Orders written for the tests below go in
``docs/examples/orders/lab/`` (R21).

To stop, press Ctrl-C in the worker's session and run
``docker stop svipul-rabbitmq``. ``--rm`` removes the container.

Step 4: what to test
====================

Run each order on one node of each build: netops-router-1, -router-3,
-evo-1 and -switch-1. Check the result against ``snmp snmpwalk`` (or
``snmpget``) for the same OIDs: the same rows and the same values, apart
from counters that moved. The codes below are for referring to the tests.
Each test names the ADR rule or known gap it checks.

Correctness: what only a real Junos agent shows.

T1 Get
	sysName.0, sysDescr.0, sysUpTime.0 and sysObjectID.0, first by name,
	then by numeric OID, then with ``"result"`` set to ``Resolve`` and to
	``OID``. Passes when the values match snmpget, names come back as names
	and numbers as numbers (R10), and sysObjectID is the numeric text under
	``.1.3.6.1.4.1.2636`` (G15).

T2 Walk
	ifTable and ifXTable. Passes when the ifIndex rows are the ones
	snmpwalk returns and the order ends OK. Record the run time and row
	count for each build.

T3 GetElements on Junos interface names
	The OID list of ``docs/examples/orders/ex/elements.json``, with the
	physical pattern ``^(ge|xe|et)-[0-9]+/[0-9]+/[0-9]+$``, then the
	logical pattern ``\.[0-9]+$``. Passes when the elements are those
	``show interfaces terse`` lists for the pattern, ifOperStatus reads
	``up(1)``, ifPhysAddress is a MAC address and the counters are numbers
	(R13).

T4 The interface map
	The same GetElements order twice within MaxMapAge: the second does not
	walk ifName again (debug log). Then BuildMap and ClearMap as
	``docs/API.rst`` describes them. Then add a unit to a port the node
	does not use, and run the order with a pattern that matches it. Passes
	when the new unit is missing until ClearMap or MaxMapAge, then present
	(R15). Delete the unit afterwards.

T5 Elements that match nothing
	``"elements": ["^nosuch-"]``. Today this fails as "GET for 0 nodes" and
	is requeued (G5). Passes when the run shows that on Junos, or the fixed
	behaviour once G5 is fixed.

T6 A key other than ifName
	bgpPeerState, bgpPeerFsmEstablishedTime and bgpPeerInUpdates with
	``"key": "bgpPeerRemoteAddr"`` and ``"elements": [".*"]``: the index is
	an IP address. Passes with one element per iBGP peer in
	``show bgp summary``, in state ``established(6)``.

T7 BITS from a textual convention (G16)
	lldpLocSysCapSupported and lldpLocSysCapEnabled
	(LldpSystemCapabilitiesMap), and a walk of lldpRemTable. G16 was only
	seen with a made-up value. This records what Junos sends and what
	svipul makes of it, next to the bit names snmpget prints.

T8 Juniper OIDs without a MIB (G17, G18)
	Walk ``.1.3.6.1.4.1.2636.3.1.13.1`` (jnxOperatingTable) with
	``"result": "OID"``. Passes when every value is below that OID (G17).
	Count the copies of the metric in ``out.json``: with the default
	output's ``dictsplit`` there is one per OID while G18 stands.

T9 Juniper's own MIBs
	Download Juniper's MIB package for 26.2, put its directory in
	``MibPaths`` and add JUNIPER-SMI and JUNIPER-MIB to ``MibModules`` in a
	copy of ``lab.toml``. MibModules replaces the default list, so copy that
	list from ``config.go`` first. Then Get jnxOperatingCPU and
	jnxOperatingTemp by name, and GetElements on the jnxOperatingTable with
	``"key": "jnxOperatingDescr"``, whose index has four parts. Passes when
	the worker starts, which means gosmi parsed the files, and the names
	resolve to the values T8 returned.

Behaviour: load, failures and the rules that protect devices.

T10 The host lock (R6)
	Post the T2 walk five times at once for one target (one
	``svipul-addjob`` call, five copies of the file). Passes when two runs
	never overlap: one runs, the others fail with "target still locked" and
	are requeued once, 1 to 10 s later (R7). A requeued order runs if the
	lock is free by then, and is dropped if not. Then post it
	once each under three names of one node: the clab name, its IPv4
	address and its IPv6 address. All three run at once. That is expected,
	because the lock is keyed on the target string; it is why an issuer
	uses one name per device.

T11 All nodes at once
	One T3 order per node, all ten posted together, with the default ten
	workers. Passes when all ten are OK and the total time is close to the
	slowest node rather than the sum. Record the time per build.

T12 Failures
	A target with no node behind it (192.168.14.200), and netops-router-1
	with ``"community": "wrong"``. Passes when each one fails after the
	session timeout (3 s, one retry, exponential), is requeued once after
	1 to 10 s, then dropped (R7), and when neither ``worker.log`` nor
	``out.json`` shows the community (R12, R18). If step 2 found the
	``mgmt_junos@`` form, check that form too.

T13 IPv6 (G7)
	Get on a node's IPv6 address, then on its clab name, which has both
	addresses. Passes when the literal works or fails with a clear error.
	For the name, record which family the request used
	(``sudo tcpdump -ni nl_mgmt_14 udp port 161``). G7 says the family
	cannot be chosen; this shows which one is used.

T14 Soak
	``svipul-addjob -sleep 60s`` with one T3 order per node, for two hours.
	Passes with no FAIL except from a node that fails snmpget too, worker
	memory (``ps -o rss``) flat after the first MaxMapAge, and each map
	rebuilt once per MaxMapAge (debug log).

Output: only once the production target is confirmed.

T15 InfluxDB end to end
	An output config with Skogul's InfluxDB sender, writing to
	``influxdb:latest`` on the server, then the T3 and T14 orders. Passes
	when the Counter64 counters are stored. Skogul writes unsigned values
	with a ``u`` suffix, which InfluxDB 2 accepts and 1.x rejects, so this
	is worth running only against the major production uses.
