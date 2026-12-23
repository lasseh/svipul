===========
svipul-snmp
===========

-----------
Svipul SNMP
-----------

:Manual section: 1
:Authors: Kristian Lyngstøl
:Date: 18.10.2023
:Version: 0.1.0-dirty

SYNOPSIS
========

::

        svipul-snmp [-f string] [-debug]

DESCRIPTION
===========

Svipul is a toolset for collecting data from network devices. svipul-snmp
details the SNMP collector/poller.

Svipul listens to instructions, called orders, on a RabbitMQ queue and
sends the results on with Skogul. API.rst, among the documentation that is
installed with it, describes the orders and the results.

It is in heavy development. Expect significant changes.



OPTIONS
=======

-f string
        configuration file to read (default: "/etc/svipul/snmp.toml")

-debug
  	enable debug

FILES
=====

/etc/svipul/snmp.toml
        the configuration file

/etc/svipul/output.d/
        the Skogul configuration the results leave through
        (``OutputConfig``)

/usr/share/svipul/mibs/, /usr/local/share/svipul/mibs/
        the MIB modules. ``mibs/modules`` below the working directory is
        looked in first (``MibPaths``), and after these the directories
        net-snmp and libsmi read MIBs from

SEE ALSO
========

* svipul-addjob(1)

BUGS
====

Yes.

See https://github.com/lasseh/svipul for more.

COPYRIGHT
=========

This document is licensed under the same license as Svipul itself. See
LICENSE for details.

* Copyright 2023 Telenor Norge AS
