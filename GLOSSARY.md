# Svipul

Svipul collects data from large numbers of network devices without hurting
the devices. This repository holds the SNMP collector and the tool that
publishes orders to it.

## Language

**Order**:
One JSON message that names one target and says what to fetch from it.
_Avoid_: Job, request

**Issuer**:
Whatever publishes orders.
_Avoid_: Client, caller

**Element**:
One of the things a table on a device has a row for, such as an interface,
known by its key. A `GetElements` order says which elements it wants.
_Avoid_: Row, instance

**Collector**:
A program that takes orders for one collection protocol. `svipul-snmp` is
the SNMP collector.
_Avoid_: Poller

**Worker**:
One running collector process.
_Avoid_: Instance

**Listener**:
One of the routines inside a worker that take orders off the queue and run
them. The `Workers` setting counts these.
_Avoid_: Thread
