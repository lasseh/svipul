Svipul
======

Svipul is a set of tools for gathering data from network devices. Today,
only through SNMP. In the future, the architecture should support multiple
protocols for collection.

The design goals of Svipul are, roughly:

- Scale horizontally, support massive scaling
- Shield network hardware from accidental or intentional flooding
- Theoretically replace all use cases of SNMP data collection
- Stateless worker(s), no concept of a set list of machines/boxes (e.g.:
  dynamically configured targets)
- Modularized architecture, no tight coupling.

This repository contains the SNMP worker and a simple convenience tool for
manually adding orders. The first parts written.

It is a fork of https://github.com/telenornms/svipul, which Kristian
Lyngstøl wrote at Telenor Norge AS, and is maintained on its own at
https://github.com/lasseh/svipul.

The worker relies on RabbitMQ to queue orders for individual polling-jobs.

The SNMP worker uses Skogul (https://github.com/telenornms/skogul) to
transmit the results. Skogul supports a large number of different protocols
and transformations, making Svipul storage-agnostic. It is built with our
fork, https://github.com/lasseh/skogul, which has fixes that upstream does
not.

Testing
-------

Install go, make and RabbitMQ. The ``go`` line in ``go.mod`` is the oldest
Go that builds this; Go 1.21 or newer downloads that version on its own.

Run ``make``.

Start rabbitmq, and ``./svipul-snmp -f docs/examples/testing.toml``.

``docs/API.rst`` describes the orders and what comes back.

Test stuff with ``./svipul-addjob -f docs/examples/testing.toml
docs/examples/orders/...`` (or make your own order). It takes the broker
from the same config file as ``svipul-snmp``.

The default binary uses localhost and guest:guest for authentication of
rabbitmq, but this can be configured.

To do something reasonable with the output, you can configure the
skogul-part. See skogul's documentation for details. Svipul works by using
the skogul handler named "svipul", and otherwise uses everything you can do
with Skogul (except set up other receivers, because why would you?).

Releases
--------

A release on GitHub holds an RPM and a tarball of the same installed
tree, for hosts without rpm, both for x86_64. Both put the MIBs in
``/usr/share/svipul/mibs``, the configs in ``/etc/svipul`` and the unit
``svipul-snmp.service`` in ``/usr/lib/systemd/system``. The unit runs as
user ``svipul``. The RPM creates it and makes ``/etc/svipul/snmp.toml``,
which holds the broker's password, ``0640 root:svipul``. After a tarball
or ``make install`` you do both yourself, as root, before you start the
unit::

        useradd -r -U -d /var/lib/svipul -s /usr/sbin/nologin svipul
        chgrp svipul /etc/svipul/snmp.toml
        systemctl daemon-reload

A tarball replaces what is in ``/etc/svipul`` with the examples, so leave
that out when you upgrade: ``tar -C / --exclude=./etc -xzf svipul-....tar.gz``.
``make install`` leaves configs that are there alone. It installs under
``/usr/local`` unless you set ``PREFIX``.

To make one:

1. Add an entry for the version at the top of ``docs/NEWS``, in the
   format of the ones below it, and commit it.
2. ``make release VERSION=vX.Y.Z``. It checks that the tree is clean,
   that ``docs/NEWS`` has the entry, that the tag is new and that ``make
   check`` passes, then makes the tag.
3. ``git push origin vX.Y.Z``. ``.github/workflows/release.yml`` builds
   the RPM on the newest AlmaLinux and the tarball, and makes the
   release, with the ``docs/NEWS`` entry as its notes.

Current feature-set and stability
---------------------------------

Most of the work so far has gone into making the SNMP worker stable, fast
and support a set of key features. All other components are, at the moment,
non-existent. But because Svipul sends the results with Skogul and can take
orders, it is still fully possible to use it for SNMP polling.

The worker currently has the following basic features:

- A single worker will only ever perform a single request for a given
  target at a time: If multiple orders to poll a target is received at the
  same time, only one will be carried out on a worker. In the future, this
  exclusivity will be extended to include all workers. Until then, run one
  worker per queue, and set ``Workers`` for more orders at a time.
- Fetch data using GET or BULK WALK
- Parse MIB files (using gomib). Standard mibs are bundled. Others can be
  configured.
- SMI: You can request data by numeric OID or logical name, or a mix.
- Optimized "table gets"/GET element: If fetching data from a table, e.g.
  ifTable, Svipul can build a name<->index cache and fetch each counter
  with precise GET, even using regular expressions to match the elements in
  the table, e.g.: fetch ifHCInOctets/ifHCOutOctets for interfaces matching
  ge-.* and et-.*.
- Stateless, so it can scale horizontally once the lock is shared

Stability and performance
-------------------------

Svipul is still considered experimental, but is slowly being put into
limited production.

We do not currently have hard data on how fast it is, or how stable. But
tests indicate that it is fast.

But if you are considering using it in production, you should probably
expect some surprises. Through the entire 0.1.x release, basically
everything can change.

Basic design
------------

Design is subject to change, massively.

.. image:: docs/pollng.drawio.png

The basic concept is to have independent pollers that listen for tasks on a
queue. A locking service is needed too, but not (currently) shown. The
locking service is to prevent independent pollers from working on the same
device.

Each poller then uses Skogul to report back. This initial implementation
has Skogul embeded, thus an external one is not strictly speaking needed.

Where the results go is up to the Skogul config. In the drawing that is an
exchange on RabbitMQ, where multiple listeners can wait for them.

Each component is meant to be largely independent, and the design is meant
as a reference design where one need not implement all of it for it to be
useful. E.g.: You can get away with a simple poller, a shell script for
scheduler and skogul writing to influxDB directly if need be, using what
already exists today.

Name
----

Svipul is a Valkyrie. Valkyries are cool. Working name until recently was
tpoll, but it just changed.
