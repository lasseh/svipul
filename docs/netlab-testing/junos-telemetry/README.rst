==================================
SNMP into junos-telemetry's tables
==================================

junos-telemetry collects gNMI into TimescaleDB, and netops-monitor is
meant to show what its API serves. This test puts svipul's SNMP data in
the same tables, so a device polled over SNMP looks to the API like one
streamed over gNMI. The API stands in for netops-monitor, which has no
code yet. Nothing in junos-telemetry or netops-monitor was changed:
``snmp-interface.sql`` is applied by hand to a lab copy of the database,
and is the draft of what a junos-telemetry migration would hold.

Run on 2026-12-06 on c-lab-srv-1, against lab 16
(``/opt/netlab/labs/junos-gnmi``): r1 (vJunos-router 26.2), r2
(vJunos-router 23.4) and sw1 (vJunos-switch 26.2). The jvision dial-out
path (the Skogul sidecar) was not run.

The files
=========

``snmp-interface.sql``
    Allows ``mode = 'snmp'`` on ``devices``, adds ``snmp_interface()`` and
    its roles, and seeds three devices: sw1 on SNMP only, and r1-snmp and
    r2-snmp, which are r1 and r2 polled again into rows of their own, to
    compare with the same routers' gNMI rows. The function copies
    migration 0007's dial-out model: SECURITY DEFINER, owned by a NOLOGIN
    role with only the grants it needs, EXECUTE as the login's only right.
    It never raises, since one error would roll back the whole order in
    Skogul's SQL sender. Bad input, unknown hosts and devices not in mode
    ``snmp`` are skipped silently.

``output/default.json``
    The worker's Skogul config. One ``SELECT snmp_interface(...)`` per
    interface (``dictsplit`` on the GetElements result), and a print
    sender. The three ``replace`` transformers map lab names to device
    rows: ``clab-ml-16-r1`` and ``-r2`` to ``r1-snmp`` and ``r2-snmp``,
    ``clab-ml-16-sw1`` to ``sw1``, and ``192.168.16.101`` to ``r1``, the
    gNMI device, for check V5.

``lab.toml``
    Worker config. The connection string has no password; the worker
    gets it from ``PGPASSWORD``, which lib/pq reads.

``compose.override.yml``
    Puts junos-telemetry's collector on the host network. A container on
    a compose bridge cannot reach the netlab management bridges.

``../../examples/orders/lab/interface-counters.json``
    The order: GetElements of ifName, ifAlias, ifHighSpeed, ifOperStatus,
    the 64-bit octet and packet counters, errors and discards, for
    ``ge|xe|et-x/y/z`` and ``lo0``.

``load.sh``
    Starts a bounded rapid ping between two nodes, in tmux.

``compare.sh``
    Reads ports from the CLI, posts one order, reads the CLI again, and
    prints each SQL value beside the CLI field it maps to, for SNMP and
    gNMI. See "Under load" below.

What the function writes, beside what gNMI writes for the same interface:

``interface_counters``
    Octets, unicast, multicast and broadcast packets, errors, discards.
    ``in_pkts``, FCS errors and carrier transitions stay NULL; IF-MIB has
    no counter that means the same. ``oper_status`` stays NULL, as gNMI
    leaves it.

``telemetry_generic``
    ``/interfaces/interface/state/oper-status`` (IF-MIB's seven values
    under OpenConfig's names: UP, DOWN, ...) and
    ``/interfaces/interface/state/high-speed`` (Mb/s), tagged
    ``interface/name`` and ``sensor: snmp``, where the API reads them.

``interfaces``
    One row per interface; ``description`` from ifAlias.

Setting it up
=============

Everything lives in ``~/jt-lab`` on the server.

1. rsync junos-telemetry to ``~/jt-lab/src``, without ``.git``, ``bin``
   and ``deploy/envs/*``. Copy ``deploy/envs/junos-lab`` to
   ``deploy/envs/svipul-lab`` and change two things in its
   ``config.yaml``: ``listen: "127.0.0.1:18080"`` (taillight holds 8080)
   and the database ``host: 127.0.0.1``. Its ``targets.yaml`` lists r1
   and r2 at 192.168.16.101 and .102, port 9339. sw1 is left out, so it
   has no gNMI.
2. Write ``~/jt-lab/.env``, mode 0600: ``JT_ENV=svipul-lab``,
   ``JT_UID``, ``JT_GID``, and random ``JT_DB_PASSWORD``,
   ``JT_API_DB_PASSWORD``, ``JT_SKOGUL_DB_PASSWORD`` and
   ``SVIPUL_DB_PASSWORD``. The compose file needs the Skogul one even
   with the sidecar off.
3. Start the stack::

       docker compose -p jt-lab --env-file .env \
           -f src/deploy/docker-compose.yml -f compose.override.yml up -d --build

   The API listens on 127.0.0.1:8081.
4. Apply the SQL as postgres, then make the login::

       docker exec -i jt-lab-timescaledb-1 psql -U postgres -d telemetry \
           -v ON_ERROR_STOP=1 < ~/svipul/docs/netlab-testing/junos-telemetry/snmp-interface.sql

   ``CREATE ROLE svipul LOGIN PASSWORD '...' CONNECTION LIMIT 50 IN ROLE
   snmp_ingest``. The limit is D22 in the ADR, and newer than the runs
   of 2026-12-06 and 2026-12-07 below: they had none. Nor did they have
   ``maxconns`` and ``timeout`` in the output config (D24). Use
   ``docker exec`` without ``-i`` for anything after it in the same
   script; with ``-i`` it reads the rest of a heredoc.
5. SNMP on lab 16 as in step 2 of ``../README.rst``, community
   ``svipul-lab``.
6. Start RabbitMQ as in ``../README.rst``, then from ``~/svipul``::

       PGPASSWORD=... ./netlab-bin/svipul-snmp -f docs/netlab-testing/junos-telemetry/lab.toml
       svipul-addjob -sleep 60s -f docs/netlab-testing/junos-telemetry/lab.toml r1.json r2.json sw1.json

   with the order's target replaced by ``clab-ml-16-r1`` and so on.
7. For traffic: ``ping 10.1.0.2 rapid size 1400 count 5000000`` on r1
   gives about 7.4 Mb/s each way on ge-0/0/0.

Results
=======

28 orders over eight minutes, all OK in 50–100 ms, no SQL errors in the
worker log.

V1, rows in all three tables.
    sw1, r1-snmp and r2-snmp each got 13 interfaces (ge-0/0/0 to 11 and
    lo0), and per interface and poll one ``interface_counters`` row, one
    oper-status row and one high-speed row.

V2, the same interfaces.
    r1-snmp has exactly the 13 interface names that r1 has counter rows
    for over gNMI.

V3, the same counters.
    r1's clock was 35–36 s behind the server, and r2's 26–28 s; the lab
    has no NTP. gNMI rows carry device time, SNMP rows poll time. With
    r1's gNMI samples moved 35.5 s forward, every SNMP sample of in and
    out octets and unicast packets on ge-0/0/0, ge-0/0/1 and lo0 (7
    polls each) lies between the gNMI samples on either side of it. Over
    the same five minutes, rates from ``interface_counters_1m``:

    ============  ============  ============  =============
    ge-0/0/0      in Mb/s       out Mb/s      in unicast/s
    ============  ============  ============  =============
    r1 (gNMI)     7.366         7.395         641.5
    r1-snmp       7.320         7.380         639.9
    ============  ============  ============  =============

    On down ports, gNMI's unicast is another port's, and SNMP's is 0;
    see "Down ports" below.

V4, the API serves them alike.
    The device list shows sw1, r1-snmp and r2-snmp as ``up`` with a
    current ``last_sample``. ``/api/v1/devices/{id}/interfaces`` returns
    the same ten keys for r1, r1-snmp and sw1. The SNMP devices fill more
    of them: ``oper_status`` UP/DOWN and ``speed_bps`` 1000000000, where
    r1 over gNMI gives null for both (this gNMI profile has no physical
    oper-status, and r1 sent no high-speed; r2 does). sw1's ge-0/0/0 shows its
    description ``probe-a`` from ifAlias. ``counters``, ``traffic`` and
    the SSE ``stream`` give the same shape for SNMP and gNMI devices.

V5, the mode gate.
    An order for 192.168.16.101, which the output maps to ``r1`` (mode
    ``gnmi``), was OK and wrote nothing: zero rows tagged ``sensor:
    snmp`` on r1.

Under load, against the device
==============================

The checks above hold SNMP up against gNMI. These hold both up against
the device's own counters, ``show interfaces ge-0/0/* extensive |
display json``, read just before and just after svipul polls. The load
is ``load.sh``: Junos rapid pings over r1–r2 and r1–sw1, each bounded by
a count. Run on 2026-12-06, 17:20 to 17:45 UTC.

``compare.sh`` made every comparison, with the verdicts it has in
2804837. Its output is in ``~/svipul/results/jt`` on c-lab-srv-1:
``burst-*.txt`` for the known number of packets,
``load-NN-<device>.txt`` for each poll under load, and ``load-all.tsv``
with those 36 in one table. The self-check came later and its jq
program is the same, line for line.

Which CLI field is which column.
    On quiet up ports, where the two CLI reads were equal, the octets
    were equal to exactly one CLI field each, in SNMP and gNMI alike.
    Unicast matched the MAC section (``input-unicasts`` and
    ``input-packets`` alike; output also ``traffic-statistics``). The
    other columns were 0, as were dozens of CLI fields, so they are
    mapped by name only. That is the mapping ``compare.sh`` uses:

    =========================  ============================================
    SQL column                 CLI field
    =========================  ============================================
    ``in_octets``              ``traffic-statistics/input-bytes``
    ``in_unicast_pkts``        ``ethernet-mac-statistics/input-unicasts``
    multicast, broadcast       ``ethernet-mac-statistics``, by name
    ``in_errors``              ``input-error-list/input-errors``, by name
    ``in_discards``            ``input-error-list/input-drops``, by name
    =========================  ============================================

    The ``out_`` columns likewise.

Down ports.
    On every down port of all three devices, Junos's MAC statistics carry
    the unicast counts of an up port (r1: ge-0/0/1's; r2 and sw1:
    ge-0/0/0's), while its traffic statistics and MAC ``input-packets``
    read 0. SNMP gives 0. gNMI follows ``input-unicasts``, so it reports
    unicast traffic, and under load a unicast rate, on ports that are
    down. Seen on 23.4 and 26.2, router
    and switch. Whether real hardware does the same is not known.

A known number of packets.
    30000 pings of 1000 bytes from sw1 to r1, all answered, on a link
    that was otherwise quiet. Change in each counter across the burst:

    ===========================  ==========  ==========  ==========
    Counter                      CLI         SNMP        gNMI
    ===========================  ==========  ==========  ==========
    sw1 ge-0/0/0 out unicast     30005       30005       \-
    sw1 ge-0/0/0 out octets      31261426    31261426    \-
    r1 ge-0/0/1 in unicast       30005       30005       30006
    r1 ge-0/0/1 in octets        30841426    30841426    30841426
    r1 ge-0/0/1 out unicast      30021       30020       30019
    r1 ge-0/0/1 out octets       30843017    30843017    30842674
    ===========================  ==========  ==========  ==========

    The 5 to 21 packets beyond 30000 are background traffic such as
    LLDP. The gNMI column differs by its older samples. r1 counts 1028 bytes for a
    1000-byte ping both ways, the IP packet; sw1 counts 1042 on output,
    with the Ethernet header, and 1028 on input. SNMP and gNMI give what
    the device counts, so the two ends of one link differ by 1.4% in
    bytes.

Every poll under load.
    Three streams for ten minutes: 64 bytes r2 to r1 (980 packets/s),
    and 1400 and 200 bytes between sw1 and r1 (1280 packets/s, 8.5 Mb/s
    each way). ``compare.sh`` posted every order: 36 polls, all OK, 564
    values. Against the CLI reads around each poll:

    - Octets, 94 values: 80 equal to the CLI or between its two reads, 14
      behind it by up to 6.1 s of traffic. None ahead.
    - Unicast, 94 values: 17 equal or between, 68 ahead of the CLI's MAC
      count by up to 5.4 s of traffic, 9 behind by up to 3.9 s.
    - Multicast, broadcast, errors and discards, 376 values: all equal.

    vJunos updates its counters every few seconds, and the CLI's traffic
    statistics, its MAC statistics and the SNMP agent each see a copy of
    a different age. A direct ``snmpget`` between two equal CLI reads
    came back 3–4 s of traffic behind them. Junos's ``snmp
    stats-cache-lifetime`` may be what sets the agent's part; not
    checked.

    Rates over the same six minutes (polls 3 to 9), CLI and SNMP from the
    values around and in those polls, gNMI from its rows with the clock
    offset taken out:

    ==========================  ==========  ==========  ==========
    Rate                        CLI         SNMP        gNMI
    ==========================  ==========  ==========  ==========
    r1 ge-0/0/0 in, b/s         724909      724909      723787
    r1 ge-0/0/1 in, b/s         8517578     8517578     8503429
    r1 ge-0/0/1 in, unicast/s   1275        1282        1284
    r2 ge-0/0/0 in, b/s         724971      725050      727064
    r2 ge-0/0/0 out, b/s        833756      833794      833649
    sw1 ge-0/0/0 in, b/s        8477762     8477762     \-
    ==========================  ==========  ==========  ==========

State of every port.
    All 36 ge ports of the three devices, quiet: SNMP's oper-status,
    speed and description equal the CLI's on every one.

The rows themselves.
    949 SNMP counter rows from 73 polls: no counter ever went down, no
    NULL in any of the twelve columns the function fills, 13 rows on
    every poll, and one oper-status and one high-speed row each.

Multicast and broadcast cannot be checked on vJunos.
    100 pings each to 10.1.0.7, the /30's broadcast address, and to
    224.0.0.1 were answered, and counted as unicast by the device. Its
    multicast and broadcast counters stay 0, and so do SNMP's.

Errors and discards were never non-zero: ping does not make them.

One lesson for ``load.sh``: a Junos ping outlives an ssh client killed
without a terminal. The first run's client was stopped at about 17:10;
its ping was still running on r1 at 17:16 (``show system processes
extensive`` on r1, and the input rate of the port it went out on). When it
ended has no record. The next look at r1's processes, at 17:27, found only
the ping ``load.sh`` had started a minute before.

Before production
=================

None of this is done; it belongs to junos-telemetry.

1. A migration with what ``snmp-interface.sql`` holds, without the lab
   devices.
2. ``inventory.parseMode`` to accept ``snmp``, and ``subscribe.dialIn``
   to keep only ``gnmi`` targets; today it drops only ``skogul``.
3. svipul's poll interval at 60 s or less. The API's current rate reads
   the last three minutes of ``interface_counters_1m`` and needs two
   samples in them. With every poll there were three; with a 5-minute
   interval there were none, and the rate would be null.
4. svipul's order target must be the ``devices.hostname`` (or an FQDN of
   it). The lab uses ``replace`` transformers only because netlab's
   names differ.
5. SNMP rows carry poll time, not device time as junos-telemetry's D4
   asks. With NTP on the devices this does not matter.
6. The login ``svipul`` with the limit it gets in step 4 above (D22 in the
   ADR). The collector's ``EnsureLogin`` makes logins without one, and
   leaves one that is set alone, so if it makes this login::

       ALTER ROLE svipul CONNECTION LIMIT 50;

   svipul has up to ``Workers`` connections open when the database is
   slow. Postgres takes 100, three of them for superusers, and the
   collector, the API and Grafana are set to 28 in all. The output config
   stops at 40 connections, and a send that finds them all in use waits
   (``maxconns``, D24). Keep that below the role's limit: a send over the
   role's is lost, and the worker logs ``send failed`` with ``too many
   connections for role``.
7. The checks under "Check on real hardware" below.

``../../examples/output-junos-telemetry/default.json`` is the output
config for production (D8 in the ADR): ``output/default.json`` here
without the print sender and the lab's ``replace`` transformers. It
expects the worker on the database's own host, since junos-telemetry's
compose publishes PostgreSQL on 127.0.0.1 only, and the password in
``PGPASSWORD``. Every order goes through it. See "The production config"
below for its run.

Check on real hardware
======================

All of the above ran on vJunos. These four results may come from vJunos
itself, so check them on a real Junos device before netops-monitor shows
the data. ``compare.sh`` reads ge-0/0/* ports and the lab's database, so
change those two for a real device.

1. gNMI's unicast counters on down ports. On vJunos a down port reports
   another port's unicast counts ("Down ports" above). If hardware does
   the same, a chart of gNMI unicast would show traffic on ports that
   are down.
2. Multicast and broadcast. vJunos counts both as unicast, so their
   columns stayed 0 and are mapped to the CLI by name only.
3. Errors and discards. Ping does not produce them, so they stayed 0.
   Mapping discards to ``input-drops`` and ``output-drops`` is a guess.
4. How old each reader's counters are. vJunos refreshes them every few
   seconds, and SNMP was up to 6 s of traffic off the CLI. Hardware may
   refresh at another rate. Read ``snmp stats-cache-lifetime`` there.

Not tested: other domains (CPU and memory, LLDP, BGP, optics), more than
three devices, and lo0 against the CLI (``compare.sh`` reads only ge
ports).

The production config
=====================

Run on 2026-12-06 at 23:59 CET with svipul at 2331ba2, the database of
the jt-lab stack alone (no collector, no API), and a copy of ``lab.toml``
whose ``OutputConfig`` is ``docs/examples/output-junos-telemetry``. The
order's target has to be a ``devices.hostname`` there, so the lab
database got three more rows in mode ``snmp``: ``clab-ml-16-sw1``,
``clab-ml-16-r1`` and ``clab-ml-16-r2``. They and what was written for
them are still in the lab database. The scripts and logs are in
``~/svipul/results/lab-checks`` on the server (``lc4.sh``, ``lc5.sh``).
The config ran again on 2026-12-07 with its tag named ``element``: see
"A database that hangs" below.

The worker started and listened. ``interface-counters`` for
``clab-ml-16-sw1`` was ``OK`` and gave 13 rows in ``interface_counters``,
13 ``oper-status`` and 13 ``high-speed`` rows in ``telemetry_generic``,
and 13 rows in ``interfaces``, ge-0/0/0 with its description ``probe-a``.

Orders of another shape for the same device. None gave an error from
the output:

- ``walk-jnx-operating``, a walk keyed on OIDs, and ``get-system`` wrote
  nothing. They carry no ``ifName``, so the function skips every call.
  Posted together, one of the two was refused because the other held
  the target's lock, and was ``OK`` on the requeue. Posted again one at
  a time, both were ``OK``. No row either time.
- ``walk-if``, a walk of ifTable and ifXTable, wrote 35 rows in
  ``interface_counters``, 70 in ``telemetry_generic`` and 22 new rows in
  ``interfaces``, where ``interface-counters`` wrote 13: the walk has no
  ``elements`` to pick ports with. Its rows carry ``ifName``, and that is
  all the function asks for. So what ends up in the tables is decided by
  which orders are posted, not by this config.

A database that is down
=======================

Check L4 of ``../README.rst``, 2026-12-07 at 00:00 CET, same setup.
``svipul-addjob -sleep 10s`` posted ``interface-counters`` for sw1, r1
and r2, and ``docker stop jt-lab-timescaledb-1`` took the database away
for 61 s. ``tcpdump -ni nl_mgmt_16 udp dst port 161`` counted the
requests.

====================  ======  ====  ===========  =============
\                     Orders  FAIL  send failed  SNMP requests
====================  ======  ====  ===========  =============
Before, 32 s          12 OK   0     0            60
Database down, 61 s   18 OK   0     18           90
After, 38 s           9 OK    0     0            45
====================  ======  ====  ===========  =============

Every order was ``OK`` in at most 80 ms and nothing was requeued: five
requests per order all the way, so each device was polled once per
order. Each order during the stop logged one line, ``clab-ml-16-r2: send
failed: sending metrics failed: sender failed: beginning database
transaction failed: dial tcp 127.0.0.1:5432: connect: connection
refused``. ``interface_counters`` has 39 rows per 10 s before the stop,
none for the minute of it, and 39 again from the first order after the
start. The worker was not restarted.

A database that hangs
=====================

Check L9 of ``../README.rst``, 2026-12-07 from 08:50 to 08:54 CET, svipul
at 7230b9c, same setup (``lc8.sh``; logs in
``~/svipul/results/lab-checks-2/dbhang``). The output config is the one
with the tag named ``element`` (D13). One ``interface-counters`` order
each for sw1, r1 and r2 first: all ``OK``, 13 rows each in
``interface_counters``.

Then ``svipul-addjob -sleep 10s`` posted the three orders, and ``docker
pause jt-lab-timescaledb-1`` froze the database for 92 s, 08:51:49 to
08:53:21. A paused container still accepts connections and answers
nothing. ``rabbitmqctl list_queues messages messages_unacknowledged``
ran every 10 s.

====================  ======  ====  =============
\                     Orders  FAIL  SNMP requests
====================  ======  ====  =============
Before, 32 s          12 OK   0     60
Paused, 92 s          0       0     50
After, 49 s           31 OK   8     105
====================  ======  ====  =============

During the pause ten orders polled their device, the last at 08:52:27,
and each then waited in the send. That is every listener. From then on
the worker sent no SNMP request, for 54 s. Its log has no line from
08:51:47 to 08:53:22: an order is logged when it ends. The queue then
held 20 orders, 11 of them unacknowledged: the ten that waited, one more
the worker had been handed (it prefetches ``Workers+1``), and the nine
posted in the last 30 s. Older ones expired there. ``lc8.log`` labels the
two numbers "ready unacked"; they are the total and the unacknowledged.

One second after the unpause the ten sends finished: ``OK`` after 54.7 s
to 1 m 24.7 s. Their 130 rows are in ``interface_counters`` with the time
of the poll: the 10 s from 08:51:50 to 08:52:20 hold 39, 39, 39 and 13
rows. So nothing that was polled was lost. The orders still in the queue
then ran at once, several for one device, and eight were refused for the
host lock: seven were requeued and one was dropped. Of the 51 orders
posted, 43 were ``OK`` and one was dropped. The other seven have no line
in the log: they expired in the queue. The worker was not restarted.

Read in the source, not run: Skogul's ``sql`` sender opens its
transaction without a timeout (``sender/sql.go``, v0.32.5), so a send
waits for as long as the database says nothing. G23 in the ADR. The fork
that svipul is built with since D24 has a time limit.

Not tested: a database that is slow but answers, and a hang of more than
94 s, the longest in L16.

The send time limit
===================

Check L10 of ``../README.rst``, 2026-12-07 from 09:15 to 09:25 CET, svipul
at 6d8be7c, which waits 10 s for a send (D16, in fc48c8e). Same setup and orders as
above: three orders every 10 s, ten listeners (``lc9.sh``; logs in
``~/svipul/results/lab-checks-3``). The database stopped answering three
times:

- Paused: ``docker pause`` for 92 s, 09:16:52 to 09:18:24, as in L9.
- Locked: ``LOCK TABLE interface_counters IN ACCESS EXCLUSIVE MODE`` held
  in a ``psql`` session for 62 s, 09:20:03 to 09:21:05.
- Locked, with ``statement_timeout=5000`` added to the ``connstr`` of the
  output config, for 62 s, 09:22:47 to 09:23:49.

The numbers are for the time the database did not answer. "Not done" is
a send the worker stopped waiting for, "dropped" a result it did not
send, and "send error" a send the database refused.

==========================  ======  ============  =======  ===========  =============
\                           Orders  Not done      Dropped  Send error   SNMP requests
==========================  ======  ============  =======  ===========  =============
Paused, 92 s                27 OK   10            17       0            135
Locked, 62 s                18 OK   10            8        0            90
Locked, with the timeout    15 OK   0             0        15           90
==========================  ======  ============  =======  ===========  =============

Paused and locked went the same way. Every order was ``OK`` and polled
its device with five requests, all the way. The first ten were ``OK``
after 10.02 to 10.05 s with ``send not done after 10s, no longer waiting
for it``. From the eleventh on, 38 s in, each was ``OK`` in 20 to 50 ms
with ``send failed: 10 sends are waiting for the output, result
dropped``. The queue was empty from about 50 s in, where L9 had 20
orders in it. While the table was locked the database had ten connections of the
svipul user, all waiting for the lock.

The ten sends that were not waited for finished when the database
answered again, without a log line. Their 130 rows are in
``interface_counters`` with the time of the poll, both times: 39, 39, 39
and 13 rows in the 10 s from 09:17:00 to 09:17:30, and from 09:20:10 to
09:20:40. The script's own count of the rows failed, so they were counted
by hand at 09:27, with the query and its result in ``rows.txt`` beside
the logs. The results that were dropped left no rows: nothing from
09:17:40 to 09:18:20, and nothing at 09:20:50 and 09:21:00. After that
every order was ``OK`` with 39 rows per 10 s. The worker was not
restarted between the two.

With ``statement_timeout=5000`` the database ended each send after 5 s:
15 orders were ``OK`` after 5.02 to 5.07 s with ``send failed: ... pq:
canceling statement due to statement timeout (57014)``. The limit of the
worker was never reached, three connections waited for the lock, and
none of the 15 results was stored. The last three orders of the lock
were polled 4 s before it ended. Their sends were still waiting then,
they were ``OK`` after 4.18 s at 09:23:49, and their 39 rows are stored.
The table has their 15 requests and counts their ``OK`` as after the
lock. So the setting works through the ``connstr``, and in this run it
stored three of 18 results where the worker's limit alone stored ten. It
is not in the packaged config. What it would add is an end to a
statement that never finishes on a database that still answers, and
that was not run.

In the 32 s before the pause r1 gave no answer to two orders, 12 s and
9 s, and both were dropped without a requeue (D15). The order between
them was refused twice for the host lock. The fourth was ``OK``. So that
time has 26 rows per 10 s and not 39. Why r1 gave no answer was not
looked into.

Not tested: a ``statement_timeout`` above 10 s, and ``lock_timeout``.
A hang that never ends would have kept the ten sends, and dropped every
result until the worker was restarted. The next section has the build
where a send ends after 60 s.

The time limit of the fork
==========================

Check L16 of ``../README.rst``, 2026-12-24 from 13:57 to 14:09 CET, svipul
at 26913c2, which is built with our fork of Skogul (D24). Same setup and
orders as above, with the packaged output config: ``maxconns`` 40 and
``timeout`` 60 s. The scripts are ``db.sh`` and ``db2.sh`` in
``~/svipul-fork/scripts``, the logs and captures in
``~/svipul-fork/l16/results/db``. The database stopped answering five
times:

- Paused: ``docker pause`` for 93 s, 13:58:13 to 13:59:46.
- Locked, 63 s: the table locked as in L10, 14:00:56 to 14:01:59.
- Locked, 94 s: the same for longer than the limit, 14:06:56 to 14:08:30.
- Role limit 5: locked for 41 s, with ``CONNECTION LIMIT 5`` on the role
  and no ``maxconns`` in the output config.
- Role limit 5, ``maxconns`` 4: the same with that in the output config,
  for 42 s.

The numbers are for the orders posted while the database did not answer.
"Stored" is counted in ``interface_counters``, 13 rows for each order.
"Send error" is a send that ended with an error, "dropped" a result that
came while ten sends waited.

===========================  ======  ======  ==========  =======
\                            Orders  Stored  Send error  Dropped
===========================  ======  ======  ==========  =======
Paused, 93 s                 27      9       9           9
Locked, 63 s                 18      10      0           8
Locked, 94 s                 27      9       9           9
Role limit 5, 41 s           12      5       7           0
Role limit 5, maxconns 4     12      10      0           2
===========================  ======  ======  ==========  =======

Paused, the first nine sends ended 60 s after they began, with ``send
failed: ... beginning database transaction failed: read tcp ...: i/o
timeout``. None took twice the limit, which D24 says is possible. Their
places went to new results at once: from 13:59:21 on, eight of nine were
stored. The tenth send began at 13:58:51, was 55 s old when the database
came back, and was stored too. In L10 a pause as long stored the first ten
results of 27 and dropped the 17 after them. So over 90 s the limit does
not store more, it stores later ones. What it is for is a longer hang,
where L10's ten sends would have held their places to the end. That was not
run.

The lock of 63 s ended before any send was 60 s old, so it went as in L10.

The lock of 94 s did what the pause did, with the same numbers. The nine
sends that ended had waited 60 s for the lock, and Postgres logged
``canceling statement due to user request`` for each at that second
(``postgres.log``). In
the worker's log three of them say ``i/o timeout`` and six say what
Postgres said. Just before the lock ended the database had nine
connections of the svipul user, all waiting for it: the sends that were
still inside their 60 s. So with a locked table a send that ends leaves no
connection behind that counts against the role's limit. While the database
was paused they could not be counted.

With a role limit of 5 and no ``maxconns``, five sends held the five
connections and the next seven failed at once with ``pq: too many
connections for role "svipul" (53300)``. With ``maxconns`` 4 the database
had four connections of the svipul user, the sends after them waited in
the worker, and none failed. The two dropped came when ten waited (D16).

While the database was away every order polled its device, five requests
each. Outside of that two orders got no answer over SNMP and were dropped
(D15). sw1 was silent for 12 s from 13:57:51, its first order of the run.
It runs 26.2, where X3 only saw this with 23.4. r1 got a request at
14:04:08 and the retry 3 s later, answered neither, and answered the next
order at 14:04:18.

Cleaning up
===========

``docker compose -p jt-lab ... stop`` stops the stack and keeps the
data; ``down -v`` removes it. ``~/jt-lab/.env`` holds the database
passwords and ``~/jt-lab/src/deploy/envs/svipul-lab/pki/collector`` the
lab's gNMI client key and the gnmi user's password, both 0600. Remove
``~/jt-lab`` when the test is no longer needed.
