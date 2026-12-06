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
    rows: ``clab-ml-16-r1`` to ``r1-snmp``, ``clab-ml-16-sw1`` to ``sw1``,
    and ``192.168.16.101`` to ``r1``, the gNMI device, for check V5.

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

   ``CREATE ROLE svipul LOGIN PASSWORD '...' IN ROLE snmp_ingest``. Use
   ``docker exec`` without ``-i`` for anything after it in the same
   script; with ``-i`` it reads the rest of a heredoc.
5. SNMP on lab 16 as in step 2 of ``../README.rst``, community
   ``svipul-lab``.
6. Start RabbitMQ as in ``../README.rst``, then from ``~/svipul``::

       PGPASSWORD=... ./netlab-bin/svipul-snmp -f docs/netlab-testing/junos-telemetry/lab.toml
       svipul-addjob -sleep 60s -broker amqp://svipul:svipul@127.0.0.1:5672/ r1.json r2.json sw1.json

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

    On ge-0/0/2 to 11, which are down, gNMI sends ge-0/0/1's unicast
    counters (21463 to 21483) and SNMP sends 0. The device shows both:
    ``show interfaces ge-0/0/5 extensive`` gives 0 output packets and
    "Unicast packets 21484 88972". That is vJunos, not svipul.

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

Not tested: the database being down while svipul writes, other domains
(CPU and memory, LLDP, BGP, optics), and more than three devices.

Cleaning up
===========

``docker compose -p jt-lab ... stop`` stops the stack and keeps the
data; ``down -v`` removes it. ``~/jt-lab/.env`` holds the database
passwords and ``~/jt-lab/src/deploy/envs/svipul-lab/pki/collector`` the
lab's gNMI client key and the gnmi user's password, both 0600. Remove
``~/jt-lab`` when the test is no longer needed.
