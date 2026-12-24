---
status: accepted
---

# Design rules for working on Svipul

Svipul was designed and written by Kristian Lyngstøl (kly). This ADR writes
down the design thinking found in his code, docs and commit messages as rules,
so later changes stay inside it. Each rule is tagged **stated** (kly wrote it
down; source given) or **inferred** (read out of the code; confirm before
leaning on it). Where the code breaks a rule, see *Known gaps*: a gap is a bug
to fix, not a precedent to copy.

This repository is a fork of `telenornms/svipul` and is maintained on its own
(D1). Staying mergeable with upstream is not a constraint. Staying inside
kly's design is.

## What Svipul is for

Svipul collects data from large numbers of network devices without hurting the
devices. This repository holds one piece of that: `svipul-snmp`, a collector
that takes an **order** (one JSON message naming one target) from a RabbitMQ
queue,
runs it against the device over SNMP, and hands the result to Skogul, which is
embedded as a library. `svipul-addjob` publishes order files to the queue.

The worker has no device list, no schedule and no storage. The scheduler,
inventory, HTTP API, state database and lock service drawn in
`docs/pollng.drawio.png` are separate components; most do not exist here.

The core idea: Svipul is shaped by the systems that use it. An **issuer**
(whatever publishes orders) sends the smallest message that says what it
wants, gets the answer in the form it asked for, tagged with its own ID,
delivered wherever Skogul is configured to send it. The worker stays small and
replaceable. Anything that needs knowledge of the wider system stays outside it.

## Rules

### Scope of the worker

- **R1. The worker executes orders. It does not decide what or when to poll.**
  No target lists, schedules, intervals or per-device config in the worker.
  Orders are ephemeral: polling every N minutes means posting an order every N
  minutes. This is what keeps workers stateless and interchangeable, so
  capacity is added by starting more of them.
  *Stated: README "design goals"; `docs/API.rst` "Basic order".*
- **R2. One order is one target and one message.** Batching and splitting
  belong to the issuer (`svipul-api` splits arrays; the worker does not).
  *Stated: `docs/API.rst` "svipul-api".*
- **R3. Orders arrive on the queue only. Results leave through Skogul only.**
  The worker opens no listening port and contains no storage backend, output
  format or transport code. A new destination or format is a Skogul config
  change on the handler named `svipul`.
  *Stated: README ("making Svipul storage-agnostic"; "except set up other
  receivers, because why would you?"). "No listening port" is inferred from
  the security zones in the diagram.*
- **R4. Every component must be useful alone.** The only contracts are the
  order JSON on the queue and the Skogul result. A shell script plus
  `svipul-addjob` must stay a valid scheduler; Skogul writing straight to a
  database must stay a valid backend. The worker must run with nothing but a
  broker and a Skogul config.
  *Stated: README "Basic design" ("a reference design where one need not
  implement all of it for it to be useful").*
- **R5. One collector binary per collection protocol.** `svipul-snmp` is the
  SNMP collector. Another collection protocol (gNMI etc.) is a new
  `cmd/svipul-<proto>` with the same order-in, Skogul-out contract, not a
  mode of `svipul-snmp`. Code shared between collectors lives in the root
  package, or in a package of its own next to it, as the host locks
  (`inventory`) and the queue (`queue`) do. IPv4 and IPv6 are not collection
  protocols: address family is handled inside each collector.
  *That other collection protocols are intended is stated: README ("the
  architecture should support multiple protocols for collection"), `doc.go`,
  and the diagram, which names gNMI. No other protocol has a plan or code.
  One binary each is inferred from the diagram ("Collector A/B/X: Different
  collector techs") and the rename `worker` → `svipul-snmp` in 68f5812, and
  confirmed by D5.*

### Protecting the device

- **R6. Never more than one request in flight per target.**
  `inventory.LockHost` is taken before anything touches the device, and an
  order for a locked target fails instead of waiting. Every code path that
  talks to a device goes through this lock. It is per process today; the
  planned extension to all workers goes through the `inventory` package. The
  lock and the OMap cache are keyed on the order's target string, so an
  issuer uses one name per device.
  *Stated: README design goals ("Shield network hardware from accidental or
  intentional flooding") and feature list.*
- **R7. Drop work rather than pile it up.** A failed order is requeued once
  after a random 1–10 s delay, then dropped. An order whose target gave no
  answer at all is dropped at once (D15), and so is a result when
  `Workers` sends already wait for the output (D16). Orders are not
  persistent:
  `svipul-addjob` publishes them with a TTL (default 30 s) and without the
  persistent flag, and a worker prefetches only `Workers+1` messages. The
  queue itself is declared durable, only because RabbitMQ 4.4 refuses a queue
  that is neither durable nor exclusive (D6); a broker restart keeps the queue
  and drops the orders. Do not add unbounded retries, in-process queues,
  persistent orders or delivery guarantees. A missed poll is repaired by the
  next order; a backlog reaches the device all at once. The retry count and
  delay are tuning and may change, as long as retries stay few and bounded.
  Telling the issuer that an order failed is reporting, not a delivery
  guarantee, and is wanted (G4).
  *Retry-once is stated (`docs/API.rst`). Kept as a principle by D3. The
  reasoning is inferred from the queue settings, now in `queue/queue.go`;
  kly declared the queue non-durable, which D6 changed.*
- **R8. Walk rarely, GET precisely.** Walks are slow on network hardware. The
  normal path is `GetElements`: walk one key column once, cache the
  name↔index map, then send exact GETs. New polling features follow that shape
  (discover infrequently, fetch exactly). Request sizes stay bounded (50 OIDs
  per GET, 10 max-repetitions, 1 retry, 3 s timeout); change them only after
  testing on slow hardware. An agent that finds a GET too big for one answer
  is asked for half (D18).
  *Stated: `docs/API.rst` "Walk" and "GetElements"; diagram note on the
  inventory looper.*

### Contract with issuers

- **R9. A minimal order must work. Every knob is optional.** Defaults: key
  `ifName`, community from the worker, result format matching the input, mode
  and result names case-insensitive, maps built on demand and aged out without
  help. `BuildMap`, `ClearMap`, `Result` and `Community` exist for issuers
  that want control and must never become required. A new order field follows
  the same pattern: its zero value gives sensible behaviour.
  *Stated per feature in `docs/API.rst`; the general rule is my summary.*
- **R10. Answer in the form the issuer asked.** Numeric OIDs in, numeric out;
  names in, names out; `Result` overrides. Do not change a default to
  something "better": add an override.
  *Stated: `Order` doc comment in `snmp/snmp.go`.*
- **R11. The issuer owns correlation. Svipul echoes `ID` and tracks nothing.**
  Result metadata stays flat and small (`target`, `id`) so Skogul transformers
  can work on it. The order is deliberately not embedded in the result
  (0bee6c6). Working assumption from `docs/API.rst`: metadata becomes tags,
  data becomes fields.
  *Stated.*
- **R12. An order may leave credentials out, and the worker fills them in.**
  A blank `Community` means "figure it out": `inventory.LockHost` returns the
  host with its credentials, and a community in the order overrides that.
  Today `LockHost` gives every host the one `DefaultCommunity` from the
  config, so a device with a different community needs it in the order.
  Where per-device credentials should come from is left open on purpose
  (D4): the `inventory` package doc points at the worker, the diagram puts
  the inventory database next to the scheduler. Keep both paths working, and
  add new credential types (SNMPv3) to `inventory.Host` with the same
  order-level override. Credentials never appear in logs or results (the
  order stopped being embedded in the result in 0bee6c6).
  *Inferred: `inventory/inventory.go`; comment on `Order.Community`. Kept as
  is by D4.*

### Output

- **R13. Decode, do not interpret.** The worker does the decoding that needs
  MIBs so consumers need none: enums, bits and DisplayHint strings are
  rendered (`up(1)`, MAC addresses); numbers stay numbers, and an OID value
  stays the numeric text it came as. It computes no rates, deltas,
  thresholds or state changes. That is downstream work.
  *Decoding is stated (85e25b6, comment on `Node.Value`). "No interpretation"
  is inferred.*
- **R14. One order gives one metric shaped `data[element][name] = value`.**
  Splitting into per-interface metrics, renaming and timestamping are Skogul
  transformers (`dictsplit`, `now` in `docs/examples/output/default.json`),
  not worker code.
  *Stated: 0bee6c6.*

### State

- **R15. Worker state is a disposable cache.** Everything a worker holds
  (OMaps, loaded MIBs, host locks, which targets gave no answer over IPv6)
  is in memory and can be rebuilt from the device, the MIB files or the
  next order. Killing a worker loses at most the orders in flight. Nothing
  is written to disk and no worker depends on another worker's memory. A
  cache gets an age limit and an explicit clear.
  *Stated: README ("Stateless worker(s)"); `MaxMapAge`; `ClearMap`.*

### Code

- **R16. Wrap third-party libraries thinly, and only when needed.** The MIB
  library sits behind `smierte` because kly expected to replace it, and
  gomib did replace gosmi with no change outside `smierte`; `log` sits behind
  `svipul.Log*` so call sites survive a change; `omap` takes its own `Walker`
  interface, not a session. Add wrappers on demand. SNMP-only types live in
  the SNMP packages (`Node` in `smierte`, `Walker` in `omap`, `Order` in
  `snmp`). The root package holds only what every collector shares (R5).
  *Stated: comments in `smierte/smierte.go` and `log.go`. The placement of the
  types is ours: kly kept `Node` and `Walker` in `common.go` to avoid an
  import cycle and noted there that `Walker` was "rather strongly connected
  to SNMP atm". They moved in f25364e. He kept `Order` in the worker's
  `package main`.*
- **R17. Do not abstract against how a dependency really works.** gosmi was
  global, so `smierte` is global (cb2bb1b). gomib is not, but a process
  loads one set of MIBs, so it stayed that way. When a simpler mechanism
  makes a workaround unnecessary, delete the workaround (f660729). Prefer
  the plain version.
  *Stated in those commit messages.*
- **R18. Logging: one line per order, debug free when off, no secrets.** Keep
  the `[listener]: target OK|FAIL duration` line as the operational log. What
  there is to say about an order that went well, such as values that are
  missing, goes in parentheses at the end of that line. Use `svipul.Debugf`
  in hot paths. Redact credentials (da1ca18).
  *Stated: `log.go`.*
- **R19. Config is one TOML file with compiled-in defaults that run out of
  the box. No new command-line flags.** A new setting is a field in
  `svipul.conf` with a working default and a commented entry in
  `docs/examples/snmp.toml`. The standard MIBs are committed for the same
  reason.
  *Stated: 69c9821, 87293fc.*

### Project

- **R20. Say what is unfinished.** README, man pages ("BUGS: Yes."), NEWS and
  comments say plainly what is missing, uncertain or likely to change. Keep
  doing that: note shortcuts and doubts in a comment where they are, and do
  not present experimental behaviour as stable. 0.1.x promises no stability.
  A test result in the docs names the run that showed it (the command, log
  or query). What no run showed goes under "Not tested".
  *Stated throughout. The rule for test results is ours, from 2026-12-06:
  the write-ups of the netlab tests were corrected three times for saying
  more than their runs showed (e2c84a1, 425e3ee, and 2804837 before it was
  amended).*
- **R21. The API is `docs/API.rst` plus the example orders.** A change to
  order fields, modes or result shape updates `docs/API.rst` and adds or
  updates an order under `docs/examples/orders/` in the same change. A release
  gets a `docs/NEWS` entry in the existing heading format
  (`build/release-notes.sh` parses it). `make release` refuses to tag
  without it, and the release on GitHub takes its notes from it. Project
  docs are reStructuredText.
  *Inferred from practice.*
- **R22. Verify against a real agent, including a slow one.** Unit tests cover
  pure logic, and the session against an agent of their own on a loopback
  port (`session/session_test.go`). Behaviour is checked by running example orders against snmpd
  (`docs/snmpd-testing/`; `make agenttest` does it in docker) and, where
  possible, real switch hardware. Host aliases fake many devices for lock
  testing. The gate is `make check` (tests under the race detector, vet,
  golangci-lint, which checks the format too, and docutils parsing every
  `.rst` file). `make hooks` makes git run it before each commit.
  `.github/workflows/check.yml` runs it and `make agenttest` on each push,
  and `release.yml` builds the packages.
  *Stated: `docs/examples/orders/README.rst`, `docs/snmpd-testing/README.rst`.*
- **R23. Licence and headers stay.** LGPL-2.1, also for the fork. Every Go
  file carries the licence header with copyright and author; new files get
  one. Existing copyright and author lines are never removed.

## Known gaps

Places where the code does not meet the rules. Fix them; do not copy them.
Codes are not reused. Fixed, and gone from the list:

- 2026-12-04: G1, G9, G11 and G12 (3215dd5, 5b38fe2, 05751d6, 7e3caf7).
- 2026-12-05: G2 (the worker tries the broker again every 5 seconds, D2),
  G8 (the man pages and `docs/API.rst` say what the code does), G10 (the
  module path is `github.com/lasseh/svipul`) and G14 (a walk ends at
  `EndOfMibView` instead of failing). Half of G5: an invalid element pattern
  fails the order and each pattern is compiled once. The map cache moved
  from `cmd/svipul-snmp` into `omap` in the same change (upstream issue 4).
  G13: the lookup cache in `smierte` is gone. A lookup takes about 0.6
  microseconds, so every PDU name goes straight to gosmi. Decoding a value
  and finding the index moved into `smierte` in the same change
  (`Node.Value`, `Node.Index`), and nothing outside it imports gosmi (R16).
  G15: a value of type OBJECT IDENTIFIER is sent on as the text gosnmp
  gives (`.1.3.6.1.4.1.8072.3.2.10`), not as a blank string. Half of G16:
  BITS from a textual convention were blank too and are hex now. A BITS
  value that does not arrive as bytes is passed on as it came; gosmi
  panicked on it, which ends the process. G17: a walk of an OID that no
  loaded MIB covers starts at that OID (`Node.WalkFrom`). It started at the
  nearest parent that is known: an order for `.1.3.6.1.4.1.2021.4`, 23 OIDs
  on the test agent, walked `.1.3.6.1.4.1` and returned 1269 (R8).
- 2026-12-06: half of G7. `Order`, `Mode` and `ResolveM` moved out of
  `cmd/svipul-snmp` into the package `snmp`, so other programs can import
  them. Carrying out an order moved with them (`snmp.Engine.Run`): an order
  goes in and the result comes back as a metric, so the examples in
  `docs/API.rst` are tests that need no network, broker or Skogul config.
  The worker keeps the queue and the sending. The order type is the SNMP
  collector's own; another collector gets its own (R5, R16).

  G19: an OCTET STRING with no DISPLAY-HINT is sent as text only if it reads
  as text: valid UTF-8, every character printable or white space. net-snmp
  makes that test per byte and ASCII only, so snmpwalk shows non-ASCII text
  as Hex-STRING where svipul keeps it. Anything else is hex, the form gosmi
  gives without a hint (`2C 6B F5 DA 22 C0`). `lldpRemChassisId` from Junos
  arrived as `,k` and U+FFFD before. A MAC address of six printable bytes
  still reads as text. Only the subtype column tells, and reading it is
  interpretation (R13).

  G6: an order without `mode` ran as a walk, because `Walk` was the zero
  value of `Mode`. Now it does not decode, so the queue drops it like bad
  JSON (D7), and `Run` refuses a Go caller's order without a mode before it
  asks for a session. `make agenttest` posts such an order (`no-mode`) and
  fails unless the worker logs which target it was for and runs nothing.
  Seen on Junos: L1 in `docs/netlab-testing/README.rst`.

  G21: a result that could not be sent failed its order, so the order was
  requeued and the device polled a second time although it had answered.
  Read in the code when the output for production was decided (D8). Now the
  order is acked and the failed send is logged with the target (D12). `make
  agenttest` fails unless `simple-hrSWRunPerMem`, whose empty result Skogul
  refuses, has no FAIL line and a `send failed` line. Seen on Junos with
  the database stopped for a minute: L4.

  The rest of G5: a `GetElements` order whose elements match nothing failed
  as "GET for 0 nodes" and was requeued, although nothing is wrong with the
  device (T5 in `docs/netlab-testing/README.rst` shows that on Junos). Now
  the order is acked, the log names the target and the elements, and nothing
  is sent. `make agenttest` fails unless `software-installed`, whose table
  is empty on Alpine, has no FAIL line and a `no element matches` line.
  Seen on Junos: L5.

  The address family in G7: the session was opened on the target's name, so
  Go's resolver chose, and on the netlab lab a name with both addresses was
  polled over IPv4 (T13 in `docs/netlab-testing/README.rst`). Now a name
  with both families is asked over IPv6 first, with one try of 3 s. If that
  gets nothing back, the same order runs over IPv4, and the target goes
  straight to IPv4 until `MaxMapAge` has passed or a `ClearMap` for it
  (D10). An agent that answers with an error has answered, and stays on
  IPv6. A device that is down is remembered like one that is silent over
  IPv6 only, so it is polled over IPv4 for up to that long after it is back.
  What it costs (R8): the first order for a target that is down takes about
  12 s, 3 s over IPv6 and then the 9 s it took before; while the target is
  remembered it is 9 s again. A name with one family is looked up twice per
  order now, before it was once, each lookup with a limit of 3 s.
  `IPv6First=false` in `snmp.toml` gives the old behaviour. The tests fake
  the resolver and the device (`snmp/family_test.go`); seen on Junos in
  L2 and L3, and with the setting off in L8.
- 2026-12-07: G23. A database that accepted the connection and then said
  nothing stopped the worker. Skogul's `sql` sender waits without a
  timeout, the send was inside the listener, and after `Workers` orders
  every listener waited. With the lab database paused for 92 s, ten orders
  polled their device, and the worker then sent no request for 54 s and
  logged nothing until the pause was over (L9 in
  `docs/netlab-testing/README.rst`). D12 covers a send that fails, not one
  that does not come back. Now a listener waits 10 s for the send and
  takes its next order (D16). `TestRunDoesNotWaitForAStuckOutput` in
  `cmd/svipul-snmp` has an output that takes a result and says nothing.
  Seen with the database paused and with its table locked: L10.
- 2026-12-07: G16. `smierte` uses gomib in place of gosmi, which has had
  no release since 2022. gomib keeps the numbers of the bits in a textual
  convention, so the byte 0x28 that Junos sends for `lldpLocSysCapEnabled`
  (T7) decodes as `28[bridge(2) router(4)]` and `LacpState` has its names:
  13 objects in the default modules. `smierte_test.go` pins it, and lab
  14 showed it on 2026-12-07 (L11 in `docs/netlab-testing/README.rst`).
  Comparing the two on every object of the default modules found two
  more faults of gosmi, gone with it. A `2x:` hint lost an odd last byte,
  and the 93 objects of IEEE8021-PAE-MIB (802.1X) had no OID. gosmi also
  wrote each group of a `2x:` hint with as few digits as it could, two
  at the least, where gomib writes four (`ipv6InterfaceIdentifier` was
  `200:5eff:fe00:5301`, now `0200:5eff:fe00:5301`). That is a choice,
  and D17 makes it. The comparison was a program run on 2026-12-07 and
  not committed, as it needs gosmi: the old
  and the new `Node.Value` on all 6384 objects with 29 values each, and
  every name gosmi knew looked up in both. `smierte_test.go` pins the
  forms. Besides the faults, these changed. An InetAddress that is
  neither 4 nor 16 bytes is hex, where gosmi guessed (`116.104.48.0` for
  `eth0` and a NUL), and gosmi's same guess for a type named
  `IpV4orV6Addr`, which no bundled MIB has, is gone. A value whose Go type
  does not fit the MIB is passed on as it came for every type, not only
  BITS; a NULL is null, where an enum or an OCTET STRING made a blank or
  `<nil>` of it. gomib has no `joint-iso-ccitt` (2), so an order for an
  OID below it that no loaded MIB covers, 2.5.4.3 say, fails where gosmi
  gave the bare root. A MIB path that is a file fails
  the start; one that does not exist is skipped, as before. Lookups take
  no lock: gomib does not change its MIBs after the load, and
  `TestLookupConcurrent` decodes as well as looks up under the race
  detector.
  JUNIPER-SMI and JUNIPER-MIB from the T9 package give the same OIDs and
  enums as with gosmi, without renamed files. T9 passed with them in lab
  14 the same day (L12).
- 2026-12-24: G18. A result keyed on OIDs (`"result": "OID"`, or numeric
  OIDs and no `result`) was sent once per OID when the output config has a
  `dictsplit`, as `docs/examples/output/default.json` does. Two OIDs gave
  two copies of the metric (`simple-numeric`), and a walk of
  `jnxOperatingTable` on Junos 150, 348 on Evolved (T8). Upstream's
  `dictsplit` appends the whole metric for every value that is not a
  dictionary. Our fork of Skogul does it once, and svipul is built with
  that now (D24). `make agenttest` fails unless `simple-numeric` is sent
  once.

- **G3.** The host lock is per process (`inventory/inventory.go:39`). Two
  workers can poll the same target at once (R6). D9: one worker per queue
  until that changes.
- **G4.** Issuers get no error report. Bad JSON is rejected and a failed order
  is dropped after one retry; both are only logged. kly lists better error
  reporting as future work (`docs/API.rst`). By R3 a failure report leaves
  through Skogul like any other result.
- **G7.** SNMP v2c on UDP/161 is hard-coded (`session/session.go`). It
  stays the only version: no device needs SNMPv3 (D11).

G20 was read in the code on 2026-12-06, while G19 was fixed. No run has
shown it: no order so far keys on such a column.

- **G20.** A map key that is not text is kept as a string of its bytes
  (`omap/map.go`, `walkCB`), the form G19 took away from values. The key
  is the name a `GetElements` result is filed under, so an order keyed on
  a column of bytes, `lldpRemChassisId` say, would get names that JSON
  turns into U+FFFD (R13).

G22 was measured on the netlab lab on 2026-12-06 and again, with D15, on
2026-12-07 (L6 and L7 in `docs/netlab-testing/README.rst`).

- **G22.** Orders for targets that do not answer keep the others from
  running. A failed order holds its listener for the attempt, 9 s, and for
  the 1–10 s sleep before its one requeue (R7). With ten listeners, 31
  such orders posted ahead of orders for ten nodes that answer held every
  listener past the 30 s an order has: none of the ten ran. Mixed three to
  one, six of ten ran, the last after 28 s. A name with both address
  families adds 3 s the first time (D10). D15 takes the requeue away from
  such orders. With it all ten ran in both mixes: 27 s after the post
  when the 31 came first, 3 s before they would have expired. That moves
  the limit and does not remove it: every silent target still holds a
  listener for 9 s, and about three of them per listener fill the 30 s.

## Decisions

Made by Lasse on 2026-12-04.

- **D1 (answers Q1).** This is a hard fork. There is no write access to the
  telenornms organisation any longer, so this repository is the maintained
  version. The module path is the repository's home,
  `github.com/lasseh/svipul`.
- **D2 (answers Q3).** Broker loss is handled inside the worker by
  reconnecting, which is what kly's comment at that spot intended ("Some day,
  we'll handle this"). Exiting and relying on systemd is not the mechanism.
- **D3 (answers Q4, delegated to Claude).** R7 is a principle, not a
  placeholder. Polls are periodic, so a late result is worth little and a
  retry lands on a device that is already struggling. Error reporting (G4) is
  added on top of R7, not instead of it.
- **D4 (answers the R12 half of Q2).** Credentials stay as they are: one
  worker default plus an order-level override. No per-device credential
  source is built until a real inventory exists.
- **D5 (answers the R5 half of Q2).** R5 stands: one collector binary per
  collection protocol.
- **D6.** The `svipul` queue is declared durable (0e4662a), because RabbitMQ
  4.4 refuses a queue that is neither durable nor exclusive. Orders stay
  transient, so R7 holds. A broker that still holds the old queue needs
  `rabbitmqctl delete_queue svipul` once, and an issuer that declares the
  queue itself must declare it durable.

Made by Lasse on 2026-12-06. The terms worker, listener and collector are
in `GLOSSARY.md` since the same day.

- **D7 (answers G6).** An order without `mode` is rejected like bad JSON:
  logged, and not retried. It ran as a walk only because `Walk` is the
  first value of `Mode`. No doc gave mode a default, and a walk is the
  dearest way to read a field that was left out (R8). R9 stands: mode is
  what the order asks for, not a knob.
- **D8.** In production the results go to junos-telemetry's database,
  through Skogul's `sql` sender, as tested in lab 16
  (`docs/netlab-testing/junos-telemetry/`). InfluxDB is not a target.
  The output config is `docs/examples/output-junos-telemetry/`. It ran
  against the lab copy of the database on 2026-12-06 ("The production
  config" there). junos-telemetry needs the changes listed under "Before
  production" there first.
- **D9 (answers G3, for now).** One worker per queue. Capacity comes from
  `Workers`, the number of listeners in it. R1 still means capacity to
  grow by starting more workers. That waits for a lock all workers share
  (R6).
- **D10 (answers the address half of G7).** A target name with both
  address families is polled over IPv6 first. If the first request gets no
  answer, the same order runs over IPv4, and the worker remembers that for
  the target for `MaxMapAge`, an hour by default, the age limit maps have.
  A device that never answers over IPv6 costs one timeout per `MaxMapAge`.
  Only an answer shows that a device can be reached over UDP. This is one
  setting in `snmp.toml`, on by default (R19). There is no order field: an
  issuer that wants one family for a device sends the address as the
  target.
- **D11.** SNMP v2c is the only version. No device needs SNMPv3, so that
  half of G7 stays a gap and nothing is built for it (D4).
- **D12 (answers G21).** A result that cannot be sent does not fail its
  order. The order is acked and the failed send is logged. That sample is
  lost, and the next order repairs it (R7).
- **D13.** The tag `dictsplit` adds is named `element`, in the packaged
  output config and in the two configs for junos-telemetry. Made by Lasse
  on 2026-12-07. `dictsplit` makes the tag from each top-level key of the
  result's data. `make agenttest` shows what that is: the element's key
  for a GetElements order (`eth0`, or an address with the key
  `ipAdEntAddr`), the index for a walk without a key, and `0` for a GET
  of `sysName.0`. The name was `ifName` in the packaged config, beside a
  field of that name, and `ifIndex` in the other two. Nothing reads the
  tag: the query for junos-telemetry's database takes the name from the
  data. That config wrote its rows with the new name in lab 16 on
  2026-12-07 (L9).

  The first D13, of 2026-12-06, named the tag `ifIndex`. It rested on T15
  in `docs/netlab-testing/README.rst`, which had what the tag holds wrong,
  and was not built.
- **D14 (on G18).** Lasse fixes G18 later. The bug is in Skogul's
  `dictsplit`, and nothing changes in svipul for it. With the output
  of D8 the copies end as calls the database function skips. Seen in lab
  16 on 2026-12-06: a walk keyed on OIDs was OK and wrote no row. Fixed in
  the fork of Skogul, which svipul has with D24.
- **D15 (answers G22 in part).** An order whose target gave no answer at
  all is not requeued. Made by Lasse on 2026-12-07. The second run held a
  listener for 9 s more, after the 1–10 s sleep, for the same result. The
  next order repairs a missed poll (R7). Every other failure is requeued
  once as before: a target that is locked, an agent that answers with an
  error, a walk that stops after its first answer. "No answer" is any
  failed request on a session nothing has answered on yet
  (`session.ErrNoAnswer`), so a request the worker could not send counts
  too. The cost: a target
  that misses one request and would have answered the next loses that
  sample, where it was only late before (L3 in
  `docs/netlab-testing/README.rst` saw two such on Junos 23.4, and X3
  there has a capture of a node in that state). Seen on Junos on
  2026-12-07: L7. The soak of 2026-12-24 lost 12 of 1200 samples that way
  (L17).
- **D16 (answers G23).** A listener waits 10 s for the output to take a
  result, then logs that and takes its next order. Made by Lasse on
  2026-12-07. The order is acked as in D12. The worker does not stop the
  send: it goes on by itself, and the result is stored if the output comes
  back. The `sql` sender has a time limit for that since D24. At most `Workers` sends wait
  for the output at a time. A result that comes when that many wait is
  dropped with a log line (R7), so a worker holds no more than `Workers`
  results and database connections however long the output hangs. The
  cost: the first `Workers` orders after the output stops each hold a
  listener for the 10 s, and the count includes sends still inside their
  10 s, so with five sends hung only five listeners can send at a time.
  The limit is not a setting. Seen in lab 16 on 2026-12-07 (L10 in
  `docs/netlab-testing/README.rst`), with the database paused and with
  its table locked: the first ten orders took 10 s each, the rest were
  `OK` at once with their result dropped, and the ten sends stored their
  rows when the database answered. `statement_timeout` in the `connstr`
  was tried there too and is not in the packaged config: at 5 s it stored
  three of the 18 results of a 62 s lock, where the limit alone stored
  ten.
- **D17.** A `2x` display hint is written in full, with four hex digits
  in each group, and so is an InetAddress of 16 bytes:
  `0e00:65ff:fe08:ef00`, `0000:0000:0000:0000:0000:0000:0000:0000`. That
  is what gomib gives. Lab 14 showed on 2026-12-07 that the three tools
  disagree: net-snmp drops the leading zeros (`e00:65ff:fe08:ef00`,
  `0:0:0:0:0:0:0:0`), and gosmi kept two digits (`00:00:00:00:00:00:00:00`).
  Lasse chose the full form. `smierte_test.go` pins it, so a gomib upgrade
  that changes it fails there.

Made by Lasse on 2026-12-23, on the findings of a review of the whole
repository.

- **D18.** An agent that answers a GET with `tooBig` is asked for half as
  many OIDs, down to one, for the rest of that request. The order failed
  before, also on its second run, so such a device was never polled.
  `genErr` still fails the order. It says that something is wrong with the
  agent and not what, and asking for less has not been seen to help. The
  error names the OID.
- **D19.** When an order asks for the key column, the name in the answer is
  compared with the map. If it is not the same, the device has given its
  rows new indexes: the map is dropped and the order fails, so nothing is
  sent under the wrong name and the one retry gets a new map. An index that
  gives no name at all is an interface that has moved or is gone. Nothing is
  wrong with the rest of the answer, so it is sent, and the map is dropped
  for the next order. It costs no request, and a walk only when something
  has changed. An order without the key column has nothing to compare and is
  sent as before.
- **D20.** Values that reached the database wrong are changed. The NULs at
  the end of a text with a display hint go, since Postgres takes no string
  with one. An OCTET STRING that no loaded MIB covers is text or hex, by the
  rule of G19. It was base64.
- **D21.** What we can tell is a mistake is refused. `elements` in an order
  that is not GetElements is, like an order without a mode (D7), and so is a
  key we do not know in the config file. A field we do not know in an order
  is only logged: an issuer may be newer than the worker. That is a line of
  its own next to the one of R18, since it is seen before a listener has the
  order.
- **D22.** The database protects its other users from svipul with a
  `CONNECTION LIMIT` on svipul's role. Skogul opens one connection for each
  send, up to `Workers` of them (D16), and at 100 Postgres has none left for
  anybody else. A send over the limit fails and its result is lost, so the
  output config has a lower limit of its own, where a send waits (D24).
- **D23.** An issuer is trusted like the one who runs the worker. An order
  names any target, and the worker sends its own community there when the
  order has none (R12), so an issuer can read it. Nothing caps what an order
  asks for or how many maps a worker keeps either, so orders can use up its
  memory. In production the broker listens on the loopback address only and
  has one account. The password is in `snmp.toml`, next to the community, so
  the ones who can publish are the ones who can read that file: root and the
  group `svipul`. The issuer has to run on that host, as one of them, also
  the one for all of the devices. Before one runs anywhere else, two things
  are needed: an account of its own on the broker that only publishes, and a
  list in the worker of the targets an order may name.

Made by Lasse on 2026-12-24. The two numbers in it are Claude's.

- **D24 (answers G18 and the rest of D22).** svipul is built with our fork
  of Skogul, `github.com/lasseh/skogul`, through a `replace` in `go.mod`.
  Upstream's newest release, v0.32.5, lacks three things svipul needs: the
  fix for G18, a limit on the connections of the `sql` sender, and a time
  limit on its sends. The fork keeps upstream's module path, so the imports
  do not change. The cost: `go install` of svipul from outside the
  repository refuses a `replace`, a program that imports our packages gets
  upstream's Skogul unless it has the same line, and `make upgrade` needs a
  line of its own for it. That line takes the newest tag of the fork, not a
  branch.

  The output config for production has `maxconns` 40, ten below the 50 the
  role gets (D22). The ten are for connections Postgres has not closed yet
  and for a person with `psql`. There are never more than `Workers` sends
  (D16), so it does nothing at the default of 10 and matters from 41 on. It
  has `timeout` 60 s, and Skogul's default is
  20. A send that is not done by then is stopped and its result lost, where
  it was stored however long the database had been away. In return a database
  that never answers again does not hold the sends for as long as the worker
  runs. While the database hangs, each send holds one of the `Workers`
  places of D16 for the 60 s, and a listener for the first 10 of them. So
  the listeners lose up to a sixth of their time, and all of them can wait
  in the same 10 s. With 20 s it would be half. Against a server that stops
  answering, Skogul can take twice the limit, and they lose less.

  Tried against Postgres 18.6 on 2026-12-24 with a program that was not
  committed. It used the fork's `sql` sender alone, and each send called a
  function that stores a row and takes 0.3 s. The role's limit was 5, and 20
  sends came at once: 15 were lost without `maxconns`, with `too many
  connections for role`, and none with 4. With the table locked, and with
  the server paused, the sends ended at a limit of 3 s, and the next ones
  were stored when it was back. Seen in lab 16 the same day (L16 in
  `docs/netlab-testing/README.rst`), with `Workers` at 10. The database was
  paused for 93 s, and its table locked for 94 s. Both times the first nine
  sends ended after 60 s, none after twice that, and eight of the nine
  results polled after that were stored. That is nine of 27 with the tenth
  send, where L10 stored the first ten without the limit. With the role at
  5 and `maxconns` at 4 no send was refused; without it seven of twelve
  were.
