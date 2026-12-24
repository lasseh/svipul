Svipul API
==========

The Svipul API works by accepting orders over a RabbitMQ queue, and sending
the reply using Skogul (as a library).

The queue
---------

Orders are published to the default exchange with the routing key
``svipul``. The worker declares the queue ``svipul`` as durable. Anything
else that declares it has to declare it the same way, or RabbitMQ refuses
the declaration. Only the queue is durable. Orders are not persistent: they
are gone if the broker restarts, and they expire after their TTL.

The broker does not tell you when it refuses an order, unless you ask. Turn
on publisher confirms and set ``mandatory``, as ``svipul-addjob`` does, to
hear of a user without write access and of a queue that is not there.

A worker that loses the broker, or cannot reach it at start, tries again
every 5 seconds until it is back. Orders it was running when the broker
went away are redelivered if the broker still has them. Such an order runs
twice, and it is dropped if the second run fails.

Older versions declared the queue without durable, which RabbitMQ 4.4
refuses. A broker that still holds that queue refuses the durable one too
(``PRECONDITION_FAILED - inequivalent arg 'durable'``), so delete it once
before starting the new worker: ``rabbitmqctl delete_queue svipul``. Orders
waiting in it are lost, and an old worker that is still running exits.

Who may publish
---------------

Svipul does not check who an order is from. The users and permissions of
the broker are the only control, and whoever can publish can:

- read the worker's ``DefaultCommunity``: an order without ``Community``
  sends it to the target the order names, whatever host that is
- have the worker ask any host it can reach
- use up the worker's memory, since nothing limits how much one order asks
  for

So let only those publish who may read ``snmp.toml`` as well (D23 in
``adr/0001-design-rules.md``). Whoever can post orders to an API in front of
the queue is one of them.

An account that only publishes needs write access to the exchange
``amq.default``. ``svipul-addjob`` also declares the queue, so it needs
configure access to ``svipul``, and with that the account can delete the
queue too::

        rabbitmqctl set_permissions issuer '^svipul$' '^amq\.default$' '^$'

Such an account can't read the orders of others, which may have communities
in them. It can still do all of the above.


``svipul-api``
--------------

Most user-interaction is probably going through an external API, one such
is the currently proprietary Svipul-API, from now written as ``svipul-api``.
The ``svipul-api`` offers a HTTP API to add orders.

While ``svipul-api`` is a separate code base, the only practical difference
for end-users is that it allows you to post multiple orders as a single
array of JSON objects.

E.g., the core API of Svipul would accept an order over RabbitMQ looking
like::

        {
                "target": "vm-lol1",
                "id": "somethingRandomForEachRequest",
                "mode": "Get",
                "oids": [ ".1.3.6.1.2.1.1.5.0", ".1.3.6.1.2.1.1.1.0"]
        }

To post multiple orders, you need to post multiple messages with one order
per message to RabbitMQ.

The exact same order over ``svipul-api`` would look like::

        [
                {
                        "target": "vm-lol1",
                        "id": "somethingRandomForEachRequest",
                        "mode": "Get",
                        "oids": [ ".1.3.6.1.2.1.1.5.0", ".1.3.6.1.2.1.1.1.0"]
                }
        ]

To post multiple orders through ``svipul-api``, you could either post
multiple HTTP requests with one order, or a single HTTP request with an
array of orders. In the latter case ``svipul-api`` will take
responsibility for splitting it up into individual messages.

The remainder of this API documentation is written as if ``svipul-api``
does not exist, and deals only with the individual orders.

Basic order
-----------

The core mechanic of Svipul revolve around orders. An order is an
instruction to do some work related to a single host. Orders are ephemeral
and if you want a device polled every Nth minute, you need to post an order
every Nth minute.

Svipul will avoid sending multiple requests to the same device at the same
time. Failed requests are retried exactly once at a randomized delay,
between 1 and 10 seconds later, with the one exception below. There is no
guarantee that the request will succeed after this. Future version may provide better error reporting, but
current version do not.

Values the device does not have are left out of the result, and the order is
not a failed one. The worker's log says how many: ``OK 40ms (2 of 34 values
missing)``.

Set the ``timestamp`` property of the AMQP message to the time you post the
order. The log then says how long the order waited for a listener, in whole
seconds and from one second up: ``OK 40ms (waited 12s)``. Orders that wait close to their TTL mean
that others expire, and those leave no trace in the log.

A request has failed when the device gave no usable answer. A result that
cannot be sent on, for example because the database is down, is not a
failed request: the worker logs it, the result is lost, and the device is
not asked again.

The worker waits 10 seconds for a result to be taken, by a database that
has stopped answering say. Then it logs that and goes on with the next
order. Such a result is not lost yet: it is stored if the database
answers again before the ``timeout`` of the sql sender, 60 seconds in the
output config for PostgreSQL and 20 if it is not set. While as many results as the worker has listeners
(``Workers``) wait like that, every further result is logged and lost.

The exception is a request that got no answer from the device at all. It
is not retried: the worker waited 9 seconds or more to find that out, and a
second attempt would keep the requests for other devices waiting as long
again.

A device that gives no answer still holds one of the worker's listeners
for those 9 seconds. That sets how many such devices one round of orders
can have: about three for each listener within an order's 30 seconds,
so about 30 with the default ``Workers=10``. Measured with 31, the orders
for the devices that did answer ran 27 seconds after they were posted.
With more of them, expect such orders to expire before a listener is
free; that was not measured. A higher ``Workers`` raises the number.

An order is expressed as a JSON object.

All possible fields in an order are::

	Target    string   // Host/target
	Oids      []string // OIDs, also accepts logical names (e.g.: ifName)
	Elements  []string // Elemnts, if GetElements mode. Elements == interfaces (could be other in the future)
	Key       string   // Map key to use for looking up elements
	Mode      Mode     // What mode to use, required
	Community string   `json:",omitempty"` // Community to use, blank == figure it out yourself/use default (meaning depends on issuer)
	ID        string   `json:",omitempty"`
	Result    ResolveM // Auto (default) = resolve based on input, OID = leave OIDs unresolved, Resolve = try to resolve

Target and Community is considered sufficiently explained above.

An OID is a number or a name from the loaded MIBs, and names are case
sensitive. Get asks for exactly what is given, so the OID needs its index:
``sysName.0`` for something there is one of, ``ifHCInOctets.10`` for a row
of a table. Without it (``sysName``) there is no such value on the device,
and the result is empty. For GetElements it is the other way around: give
the column (``ifHCInOctets``), and the worker adds the index.

A field that is not in this list is ignored, and the worker logs the name
of the first one: an order with ``comunity`` is run with the default
community.

A device can only have one order running at a time. An order for a target
that is busy does not wait for it. It fails, and is tried once more like
any other failed order. Two orders for one device posted at the same time
can therefore cost you one of them: put what you want in one order, or
spread them out.

Always use the same target for the same device. The worker goes by the
text: it takes ``sw1`` and ``sw1.example.com`` for two devices, polls them
at the same time and keeps a map for each.

A target is a name or an address. A name that has both an IPv6 and an IPv4
address is asked over IPv6 first, once, with a timeout of 3 seconds. If
nothing comes back, the same request is carried out over IPv4, and the
worker goes straight to IPv4 for that target for the time ``MaxMapAge``
sets, an hour by default, or until a ClearMap for it. An answer that is an
error is an answer: the request fails and is not sent again over IPv4. To
choose the address family yourself, use the address as the target. With
``IPv6First=false`` in the worker's configuration the system's resolver
chooses, as it did before.

ID is reflected back into the metadata of the result and has no other
function than to allow a caller to identify the result of its request.

The Mode defines how Svipul will carry out this specific order. Not all
mode requires/uses all the other fields in an order. The possible modes
are::

	Walk                    // Do a walk
	Get                     // Get just these oids
	GetElements             // Get these specific oids, but per elements
	BuildMap                // Build an OMap
	ClearMap                // Clear the OMap cache

The JSON representation is case in-sensitive.

Every order has to have a mode. An order without one is treated like JSON
that does not parse: the worker logs it and drops it. It is not run and not
retried.

Output
------

The result/output of Svipul is sent using Skogul, which means there is a
large degree of variety. In theory, the result could be stored to files
using GOB encoding, sent over HTTPS using Influx-encoding or any number of
methods. Describing all possible output-formats is beyond the scope of this
document, see Skogul for the full documentation.

The documentation here provides examples of un-transformed JSON output. The
most common transformation applied will be splitting nested data of, e.g.,
GetElements into individual metrics.

If you store the results in InfluxDB, anything referred to as Metadata is
available as tags, and the rest is data. For PostgreSQL there is an example
in ``docs/examples/output-junos-telemetry/``.

An OCTET STRING is sent as text or as hex. With a ``DISPLAY-HINT`` in the
MIB it is printed as the hint says: ``36:e9:f1:4f:ab:45`` for
``ifPhysAddress``. NULs at the end of a hinted text are left out. Without
a hint, or for an OID that no loaded MIB covers, it is sent as text when it
reads as text, meaning valid UTF-8 where every character is printable or
white space. Anything else is sent as hex bytes: ``lldpRemChassisId`` gives
``2C 6B F5 DA 22 C0``. Text with a control character in it, such as a
trailing NUL, is hex too when there is no hint. Six printable bytes are
sent as text even when they are a MAC address.

GET
---

Parameters used: `Target`, `Oids`, `Mode`, `Community`, `Result`, `ID`

Typically used to fetch data that is not part of a table. E.g.:
``sysName.0``, ``sysUpTime.0``, etc.

Example::

        {
                "target": "vm-lol1",
                "id": "somethingRandomForEachRequest",
                "mode": "Get",
                "oids": [ "sysName.0"]
        }

Result::

        {
          "metrics": [
            {
              "timestamp": "2023-10-09T15:22:57.092894205+02:00",
              "metadata": {
                "id": "somethingRandomForEachRequest",
                "target": "vm-lol1"
              },
              "data": {
                "0": {
                  "sysName": "debian11"
                }
              }
            }
          ]
        }

One request asks for up to 50 OIDs, and an order with more is split. A
device that says that the answer would be too big (``tooBig``) is asked for
half as many at a time for the rest of the order.

This polls `vm-lol1` for ``sysName.0``. Fully numeric OIDs can also be
used::

        {
                "target": "vm-lol1",
                "id": "somethingRandomForEachRequest",
                "mode": "Get",
                "oids": [ ".1.3.6.1.2.1.1.5.0", ".1.3.6.1.2.1.1.1.0"]
        }

Result::

        {
          "metrics": [
            {
              "timestamp": "2023-10-09T15:23:37.092673394+02:00",
              "metadata": {
                "id": "somethingRandomForEachRequest",
                "target": "vm-lol1"
              },
              "data": {
                ".1.3.6.1.2.1.1.1.0": "Linux debian11 5.10.0-23-amd64 #1 SMP Debian 5.10.179-3 (2023-07-27) x86_64",
                ".1.3.6.1.2.1.1.5.0": "debian11"
              }
            }
          ]
        }

If ``Result`` is not set, the result will be provided to best match the
input, though this is not guaranteed if a mix of numeric and symbolic OIDs
are used.

This behavior can be overridden. If you want numeric IDs, set ``"Result":
"OID"``, if you want symbolic names, set ``"Result": "Resolve"``. Example::

        {
                "target": "vm-lol1",
                "id": "somethingRandomForEachRequest",
                "mode": "Get",
                "oids": [ ".1.3.6.1.2.1.1.5.0", ".1.3.6.1.2.1.1.1.0"],
                "result": "Resolve"
        }

Result::

        {
          "metrics": [
            {
              "timestamp": "2023-10-09T15:26:43.892432176+02:00",
              "metadata": {
                "id": "somethingRandomForEachRequest",
                "target": "vm-lol1"
              },
              "data": {
                "0": {
                  "sysDescr": "Linux debian11 5.10.0-23-amd64 #1 SMP Debian 5.10.179-3 (2023-07-27) x86_64",
                  "sysName": "debian11"
                }
              }
            }
          ]
        }

Walk
----

Parameters used: `Target`, `Oids`, `Mode`, `Community`, `Result`, `ID`,
`Key`

Does a bulkwalk, which is generally slow. Typical use case: Discovery,
one-offs.

A walk gives what is below each OID in the order, also when no loaded MIB
covers the OID. An index on a column or a scalar is ignored: ``ifName.501``
walks all of ``ifName``.

With a ``Key`` the elements are named by that column, as in GetElements, and
not by their index. Get does the same with a ``Key``. A walk with
``Elements`` is refused: it gives all there is, so they would do nothing.

Example::

        {
                "target": "vm-lol1",
                "mode": "Walk",
                "oids": ["ifTable", "ifXTable"]
        }

Result::

        {
          "metrics": [
            {
              "timestamp": "2023-10-09T15:28:26.592024002+02:00",
              "metadata": {
                "target": "vm-lol1"
              },
              "data": {
                "1": {
                  "ifAdminStatus": "up(1)",
                  "ifAlias": "",
                  "ifConnectorPresent": "false(2)",
                  "ifCounterDiscontinuityTime": 0,
                  "ifDescr": "lo",
                  "ifHCInBroadcastPkts": 0,
                  "ifHCInMulticastPkts": 0,
                  "ifHCInOctets": 2990,
                  "ifHCInUcastPkts": 30,
                  "ifHCOutBroadcastPkts": 0,
                  "ifHCOutMulticastPkts": 0,
                  "ifHCOutOctets": 2990,
                  "ifHCOutUcastPkts": 30,
                  "ifHighSpeed": 10,
                  "ifInBroadcastPkts": 0,
                  "ifInDiscards": 0,
                  "ifInErrors": 0,
                  "ifInMulticastPkts": 0,
                  "ifInNUcastPkts": 0,
                  "ifInOctets": 2990,
                  "ifInUcastPkts": 30,
                  "ifInUnknownProtos": 0,
                  "ifIndex": 1,
                  "ifLastChange": 0,
                  "ifMtu": 65536,
                  "ifName": "lo",
                  "ifOperStatus": "up(1)",
                  "ifOutBroadcastPkts": 0,
                  "ifOutDiscards": 0,
                  "ifOutErrors": 0,
                  "ifOutMulticastPkts": 0,
                  "ifOutNUcastPkts": 0,
                  "ifOutOctets": 2990,
                  "ifOutQLen": 0,
                  "ifOutUcastPkts": 30,
                  "ifPhysAddress": "",
                  "ifPromiscuousMode": "false(2)",
                  "ifSpecific": ".0.0",
                  "ifSpeed": 10000000,
                  "ifType": "softwareLoopback(24)"
                },
                "2": {
                  "ifAdminStatus": "up(1)",
                  "ifAlias": "",
                  "ifConnectorPresent": "true(1)",
                  "ifCounterDiscontinuityTime": 0,
                  "ifDescr": "Red Hat, Inc. Device 0001",
                  "ifHCInBroadcastPkts": 0,
                  "ifHCInMulticastPkts": 0,
                  "ifHCInOctets": 89793731,
                  "ifHCInUcastPkts": 52464,
                  "ifHCOutBroadcastPkts": 0,
                  "ifHCOutMulticastPkts": 0,
                  "ifHCOutOctets": 2841057,
                  "ifHCOutUcastPkts": 18283,
                  "ifHighSpeed": 0,
                  "ifInBroadcastPkts": 0,
                  "ifInDiscards": 9354,
                  "ifInErrors": 0,
                  "ifInMulticastPkts": 0,
                  "ifInNUcastPkts": 0,
                  "ifInOctets": 89793731,
                  "ifInUcastPkts": 52464,
                  "ifInUnknownProtos": 0,
                  "ifIndex": 2,
                  "ifLastChange": 305,
                  "ifMtu": 1500,
                  "ifName": "enp1s0",
                  "ifOperStatus": "up(1)",
                  "ifOutBroadcastPkts": 0,
                  "ifOutDiscards": 0,
                  "ifOutErrors": 0,
                  "ifOutMulticastPkts": 0,
                  "ifOutNUcastPkts": 0,
                  "ifOutOctets": 2841057,
                  "ifOutQLen": 0,
                  "ifOutUcastPkts": 18283,
                  "ifPhysAddress": "52:54:00:cb:64:19",
                  "ifPromiscuousMode": "false(2)",
                  "ifSpecific": ".0.0",
                  "ifSpeed": 0,
                  "ifType": "ethernetCsmacd(6)"
                }
              }
            }
          ]
        }

While this is a tempting thing to use, be aware that walk is generally very
slow on network hardware.

GetElements
-----------

Parameters used: `Target`, `Oids`, `Mode`, `Community`, `Result`, `ID`,
`Key`, `Elements`

A work horse, used to fetch data from a table using plain GET requests of
up to 50 OIDs each. It will build and cache a map of elements to indexes
based on a key behind the scenes. If no key is provided "ifName" is assumed.

The key column must hold strings (octet strings, IP addresses or OIDs). An
order whose key names a numeric column, such as ``ifIndex``, fails. The key
can be a numeric OID that no loaded MIB covers. The device is asked for a
new map with every order for as long as its key column is empty.

Example::

        {
                "target": "vm-lol2",
                "mode": "GetElements",
                "oids": ["ifHighSpeed", "ifType", "ifName", "ifDescr", "ifAlias", "ifOperStatus", "ifAdminStatus", "ifLastChange", "ifPhysAddress", "ifHCInOctets", "ifHCOutOctets", "ifInDiscards", "ifOutDiscards", "ifInErrors", "ifOutErrors", "ifInUnknownProtos", "ifOutQLen" ],
                "elements": ["e.*"]
        }

Result::

        {
          "metrics": [
            {
              "timestamp": "2023-10-09T16:22:33.192380088+02:00",
              "metadata": {
                "target": "vm-lol2"
              },
              "data": {
                "enp1s0": {
                  "ifAdminStatus": "up(1)",
                  "ifAlias": "",
                  "ifDescr": "Red Hat, Inc. Device 0001",
                  "ifHCInOctets": 102571068,
                  "ifHCOutOctets": 3707596,
                  "ifHighSpeed": 0,
                  "ifInDiscards": 11085,
                  "ifInErrors": 0,
                  "ifInUnknownProtos": 0,
                  "ifLastChange": 305,
                  "ifName": "enp1s0",
                  "ifOperStatus": "up(1)",
                  "ifOutDiscards": 0,
                  "ifOutErrors": 0,
                  "ifOutQLen": 0,
                  "ifPhysAddress": "52:54:00:cb:64:19",
                  "ifType": "ethernetCsmacd(6)"
                }
              }
            }
          ]
        }

Behind the scenes, Svipul will first do a Walk for ``ifName`` and map index
to ``ifName``. This is cached. Then, a regular expression match for ``e.*``
is executed to build precise requests for each OID requested. In this
example, only a single device matched.

Each element is a regular expression and is not anchored: ``e`` matches
every name with an e in it, ``^e`` only those that start with one. An
order with an element that is not a valid regular expression fails, and
so does a GetElements order with no elements at all. An order whose
elements match no name on the device does not fail: the worker logs that
nothing matched and sends no result. The names are those of the cached
map, so a name newer than the map is not matched until the map is built
again (see BuildMap and ClearMap below).

A device can give its rows new indexes, after a reboot say, and the map is
then wrong. Have the key itself among the ``oids``, as ``ifName`` in the
example. The worker compares it with the map. If an index has got another
name, the order fails, nothing is sent, and the one retry builds a new map.
If an index has no name any more, what is there is sent, and the next order
builds a new map. Without the key in the order there is nothing to compare,
and values can come out under the name of another element until the map is
built again.

An other example, using ``hrSWInstalledTable``::

        {
                "target": "vm-lol2",
                "mode": "GetElements",
                "oids": [ "hrSWInstalledIndex", "hrSWInstalledName", "hrSWInstalledID","hrSWInstalledType", "hrSWInstalledDate" ],
                "key": "hrSWInstalledName",
                "elements": [".*chrom.*"]
        }

Result::

        {
          "metrics": [
            {
              "timestamp": "2023-10-09T16:24:57.193007456+02:00",
              "metadata": {
                "target": "vm-lol2"
              },
              "data": {
                "chromium-common_115.0.5790.170-1~deb11u1_amd64": {
                  "hrSWInstalledDate": "2023-8-7,15:30:56.0,+2:0",
                  "hrSWInstalledID": ".0.0",
                  "hrSWInstalledIndex": 33,
                  "hrSWInstalledName": "chromium-common_115.0.5790.170-1~deb11u1_amd64",
                  "hrSWInstalledType": "application(4)"
                },
                "chromium-sandbox_115.0.5790.170-1~deb11u1_amd64": {
                  "hrSWInstalledDate": "2023-8-7,15:30:56.0,+2:0",
                  "hrSWInstalledID": ".0.0",
                  "hrSWInstalledIndex": 34,
                  "hrSWInstalledName": "chromium-sandbox_115.0.5790.170-1~deb11u1_amd64",
                  "hrSWInstalledType": "application(4)"
                },
                "chromium_115.0.5790.170-1~deb11u1_amd64": {
                  "hrSWInstalledDate": "2023-8-7,15:30:56.0,+2:0",
                  "hrSWInstalledID": ".0.0",
                  "hrSWInstalledIndex": 32,
                  "hrSWInstalledName": "chromium_115.0.5790.170-1~deb11u1_amd64",
                  "hrSWInstalledType": "application(4)"
                },
                "libchromaprint1_1.5.0-2_amd64": {
                  "hrSWInstalledDate": "2022-3-2,13:11:59.0,+1:0",
                  "hrSWInstalledID": ".0.0",
                  "hrSWInstalledIndex": 339,
                  "hrSWInstalledName": "libchromaprint1_1.5.0-2_amd64",
                  "hrSWInstalledType": "application(4)"
                }
              }
            }
          ]
        }

In this case, the first request took 90ms, because it built a cache first
(and a Linux VM is fast). The table is quite large, with several thousand
entries. But subsequent requests took 20-30ms. This speed-up is far more
prominent in network hardware.

BuildMap
--------

Parameters used: `Target`, `Community`, `Key`

BuildMap explicitly builds and caches a map for later use, e.g., ifName
<->index.

Example::

        {
                "target": "vm-lol2",
                "mode": "BuildMap",
                "key": "ifName"
        }

There is no result, but the map is cached, to be used by GetElements later.

Note that this is NOT required - if no map exists when GetElements is
called, it will be built (and cached) on demand!

FIXME: Future versions will include explicit TTL support. For now, things
are cached for an hour, configurable on startup.

ClearMap
--------

Parameters used: `Target`, `Community`, `Key`

Explicitly clears the map cache for a target/key combination. The opposite
of what BuildMap does. Without a key, every map of the target is cleared.
With or without a key, the worker also forgets that the target gave no
answer over IPv6, and tries IPv6 first again.

Example::

        {
                "target": "vm-lol2",
                "mode": "ClearMap",
                "key": "ifName"
        }

Not required for regular use since things will automatically time out, and
issuing BuildMap will always update the cache.

