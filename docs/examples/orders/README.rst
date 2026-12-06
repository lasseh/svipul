This directory contains a set of orders I use to test svipul, and it
changes along with development.

While some of this can be used as reference, there are no guarantees that
this is up to date or complete.

The vm/ directory points at - you guessed it - a vm I have running
Linux/Debian. The ex/ directory points to orders for my Juniper EX3300
switch.

The lab/ directory holds the orders of the tests in
docs/netlab-testing/README.rst, aimed at netops-router-1 in the vJunos lab
on c-lab-srv-1; docs/netlab-testing/run.sh aims them at other nodes.

I mainly develop against two machines on a day-to-day basis, each of which
has a number of host-names (hello /etc/hosts) for testing reasons.

vm-lolX is a Debian virtual machine.

ex-lolX is a Juniper EX3300 48-porter switch.

The vm is fast, the EX is.... well, it's a good test system.
