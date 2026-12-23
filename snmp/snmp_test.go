/*
 * svipul snmp order tests
 *
 * Copyright (c) 2026 Lasse
 * Author(s):
 *  - Lasse
 *
 * This library is free software; you can redistribute it and/or
 * modify it under the terms of the GNU Lesser General Public
 * License as published by the Free Software Foundation; either
 * version 2.1 of the License, or (at your option) any later version.
 *
 * This library is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the GNU
 * Lesser General Public License for more details.
 *
 * You should have received a copy of the GNU Lesser General Public
 * License along with this library; if not, write to the Free Software
 * Foundation, Inc., 51 Franklin Street, Fifth Floor, Boston, MA
 * 02110-1301  USA
 */

package snmp_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/netip"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/gosnmp/gosnmp"
	"github.com/lasseh/svipul"
	"github.com/telenornms/skogul"

	"github.com/lasseh/svipul/omap"
	"github.com/lasseh/svipul/smierte"
	"github.com/lasseh/svipul/snmp"
)

func TestMain(m *testing.M) {
	mibs := []string{"SNMPv2-MIB", "IF-MIB", "HOST-RESOURCES-MIB"}
	if err := smierte.Init(mibs, []string{"../mibs/modules"}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// fakeAgent stands in for session.Session, so no order here touches the
// network. It is an agent that has vars and answers Get and BulkWalk from
// them. It counts what it is asked for.
type fakeAgent struct {
	vars      []gosnmp.SnmpPDU
	community string // of the last session opened
	sessions  int    // opened
	closed    int    // and finalized
	walks     int
	inGet     func() // called from inside a Get, if set
}

func (a *fakeAgent) connect(_, community string, _ bool) (snmp.Session, error) {
	a.sessions++
	a.community = community
	return a, nil
}

// engine gives an Engine that talks to the fake agent and looks no name
// up: the targets here are made up.
func (a *fakeAgent) engine() *snmp.Engine {
	return &snmp.Engine{
		Connect: a.connect,
		Resolve: func(string) ([]netip.Addr, error) { return nil, nil },
	}
}

func (a *fakeAgent) Finalize() {
	a.closed++
}

// BulkWalk gives what the agent has below each node, as session.BulkWalk
// does.
func (a *fakeAgent) BulkWalk(nodes []smierte.Node, cb func(pdu gosnmp.SnmpPDU) error) error {
	a.walks++
	for _, n := range nodes {
		below := "." + n.WalkFrom() + "."
		for _, v := range a.vars {
			if !strings.HasPrefix(v.Name, below) {
				continue
			}
			if err := cb(v); err != nil {
				return err
			}
		}
	}
	return nil
}

// Get gives the nodes the agent has and leaves out the rest, as
// session.Get does with what an agent answers NoSuchInstance for.
func (a *fakeAgent) Get(nodes []smierte.Node, cb func(pdu gosnmp.SnmpPDU) error) error {
	if a.inGet != nil {
		a.inGet()
	}
	for _, n := range nodes {
		for _, v := range a.vars {
			if v.Name != "."+n.Qualified {
				continue
			}
			if err := cb(v); err != nil {
				return err
			}
		}
	}
	return nil
}

const chromium = "chromium_115.0.5790.170-1~deb11u1_amd64"

// What the fake agent has: a cut of what the Linux VM behind the examples
// in docs/API.rst answers, with the values typed as gosnmp hands them over.
var agentVars = []gosnmp.SnmpPDU{
	{Name: ".1.3.6.1.2.1.1.1.0", Value: []byte("Linux debian11")}, // sysDescr
	{Name: ".1.3.6.1.2.1.1.5.0", Value: []byte("debian11")},       // sysName

	{Name: ".1.3.6.1.2.1.2.2.1.1.1", Value: 1}, // ifIndex
	{Name: ".1.3.6.1.2.1.2.2.1.1.2", Value: 2},
	{Name: ".1.3.6.1.2.1.2.2.1.2.1", Value: []byte("lo")}, // ifDescr
	{Name: ".1.3.6.1.2.1.2.2.1.2.2", Value: []byte("Red Hat, Inc. Device 0001")},
	{Name: ".1.3.6.1.2.1.2.2.1.3.1", Value: 24}, // ifType
	{Name: ".1.3.6.1.2.1.2.2.1.3.2", Value: 6},
	{Name: ".1.3.6.1.2.1.2.2.1.6.1", Value: []byte{}}, // ifPhysAddress
	{Name: ".1.3.6.1.2.1.2.2.1.6.2", Value: []byte{0x52, 0x54, 0x00, 0xcb, 0x64, 0x19}},
	{Name: ".1.3.6.1.2.1.2.2.1.8.1", Value: 1}, // ifOperStatus
	{Name: ".1.3.6.1.2.1.2.2.1.8.2", Value: 1},

	{Name: ".1.3.6.1.2.1.31.1.1.1.1.1", Value: []byte("lo")}, // ifName
	{Name: ".1.3.6.1.2.1.31.1.1.1.1.2", Value: []byte("enp1s0")},
	{Name: ".1.3.6.1.2.1.31.1.1.1.6.1", Value: uint64(2990)}, // ifHCInOctets
	{Name: ".1.3.6.1.2.1.31.1.1.1.6.2", Value: uint64(89793731)},

	{Name: ".1.3.6.1.2.1.25.6.3.1.1.32", Value: 32}, // hrSWInstalledIndex
	{Name: ".1.3.6.1.2.1.25.6.3.1.1.340", Value: 340},
	{Name: ".1.3.6.1.2.1.25.6.3.1.2.32", Value: []byte(chromium)}, // hrSWInstalledName
	{Name: ".1.3.6.1.2.1.25.6.3.1.2.340", Value: []byte("zlib1g_1.2.11_amd64")},
	{Name: ".1.3.6.1.2.1.25.6.3.1.3.32", Value: ".0.0"},                                             // hrSWInstalledID
	{Name: ".1.3.6.1.2.1.25.6.3.1.4.32", Value: 4},                                                  // hrSWInstalledType
	{Name: ".1.3.6.1.2.1.25.6.3.1.5.32", Value: []byte{0x07, 0xe7, 8, 7, 15, 30, 56, 0, '+', 2, 0}}, // hrSWInstalledDate
}

// captureLog gives what is logged from here to the end of the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logged bytes.Buffer
	was := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(was) })
	return &logged
}

// run carries out an order given the way it comes off the queue.
func run(t *testing.T, e *snmp.Engine, order string) (*skogul.Metric, error) {
	t.Helper()
	var o snmp.Order
	if err := json.Unmarshal([]byte(order), &o); err != nil {
		t.Fatalf("order does not parse: %v", err)
	}
	m, _, err := e.Run(o)
	return m, err
}

// sameJSON reports whether a and b are the same JSON value.
func sameJSON(t *testing.T, a, b []byte) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		t.Fatalf("%v in %s", err, a)
	}
	if err := json.Unmarshal(b, &y); err != nil {
		t.Fatalf("%v in %s", err, b)
	}
	return reflect.DeepEqual(x, y)
}

// The orders and results of docs/API.rst, cut down to what the fake agent
// has. A result is the metric as JSON, without the timestamp Skogul adds.
// An order with no result has a blank one.
func TestRun(t *testing.T) {
	tests := []struct {
		name  string
		order string
		want  string
	}{
		{
			"get by name",
			`{"target": "vm-lol1", "id": "somethingRandomForEachRequest", "mode": "Get", "oids": ["sysName.0"]}`,
			`{"metadata": {"id": "somethingRandomForEachRequest", "target": "vm-lol1"},
			  "data": {"0": {"sysName": "debian11"}}}`,
		},
		{
			"get by number",
			`{"target": "vm-lol1", "id": "x", "mode": "Get", "oids": [".1.3.6.1.2.1.1.5.0", ".1.3.6.1.2.1.1.1.0"]}`,
			`{"metadata": {"id": "x", "target": "vm-lol1"},
			  "data": {".1.3.6.1.2.1.1.1.0": "Linux debian11", ".1.3.6.1.2.1.1.5.0": "debian11"}}`,
		},
		{
			"get by number, result Resolve",
			`{"target": "vm-lol1", "mode": "Get", "oids": [".1.3.6.1.2.1.1.5.0", ".1.3.6.1.2.1.1.1.0"], "result": "Resolve"}`,
			`{"metadata": {"target": "vm-lol1"},
			  "data": {"0": {"sysDescr": "Linux debian11", "sysName": "debian11"}}}`,
		},
		{
			"get by name, result OID, in lower case",
			`{"target": "vm-lol1", "mode": "get", "oids": ["sysName.0"], "result": "oid"}`,
			`{"metadata": {"target": "vm-lol1"},
			  "data": {".1.3.6.1.2.1.1.5.0": "debian11"}}`,
		},
		{
			"walk",
			`{"target": "vm-lol1", "mode": "Walk", "oids": ["ifTable", "ifXTable"]}`,
			`{"metadata": {"target": "vm-lol1"},
			  "data": {
			    "1": {"ifIndex": 1, "ifDescr": "lo", "ifType": "softwareLoopback(24)", "ifPhysAddress": "",
			          "ifOperStatus": "up(1)", "ifName": "lo", "ifHCInOctets": 2990},
			    "2": {"ifIndex": 2, "ifDescr": "Red Hat, Inc. Device 0001", "ifType": "ethernetCsmacd(6)",
			          "ifPhysAddress": "52:54:00:cb:64:19", "ifOperStatus": "up(1)", "ifName": "enp1s0",
			          "ifHCInOctets": 89793731}}}`,
		},
		{
			"walk by number",
			`{"target": "vm-lol1", "mode": "Walk", "oids": [".1.3.6.1.2.1.31.1.1.1.1"]}`,
			`{"metadata": {"target": "vm-lol1"},
			  "data": {".1.3.6.1.2.1.31.1.1.1.1.1": "lo", ".1.3.6.1.2.1.31.1.1.1.1.2": "enp1s0"}}`,
		},
		{
			"elements, key left out",
			`{"target": "vm-lol2", "mode": "GetElements", "elements": ["e.*"],
			  "oids": ["ifType", "ifName", "ifPhysAddress", "ifOperStatus", "ifHCInOctets"]}`,
			`{"metadata": {"target": "vm-lol2"},
			  "data": {"enp1s0": {"ifType": "ethernetCsmacd(6)", "ifName": "enp1s0",
			                      "ifPhysAddress": "52:54:00:cb:64:19", "ifOperStatus": "up(1)",
			                      "ifHCInOctets": 89793731}}}`,
		},
		{
			"elements with a key",
			`{"target": "vm-lol2", "mode": "GetElements", "key": "hrSWInstalledName", "elements": [".*chrom.*"],
			  "oids": ["hrSWInstalledIndex", "hrSWInstalledName", "hrSWInstalledID", "hrSWInstalledType", "hrSWInstalledDate"]}`,
			`{"metadata": {"target": "vm-lol2"},
			  "data": {"` + chromium + `": {
			    "hrSWInstalledIndex": 32, "hrSWInstalledName": "` + chromium + `", "hrSWInstalledID": ".0.0",
			    "hrSWInstalledType": "application(4)", "hrSWInstalledDate": "2023-8-7,15:30:56.0,+2:0"}}}`,
		},
		{
			"elements, result OID",
			`{"target": "vm-lol2", "mode": "GetElements", "elements": ["^enp"], "oids": ["ifName", "ifOperStatus"], "result": "OID"}`,
			`{"metadata": {"target": "vm-lol2"},
			  "data": {".1.3.6.1.2.1.31.1.1.1.1.2": "enp1s0", ".1.3.6.1.2.1.2.2.1.8.2": "up(1)"}}`,
		},
		{"build map", `{"target": "vm-lol2", "mode": "BuildMap", "key": "ifName"}`, ""},
		{"clear map", `{"target": "vm-lol2", "mode": "ClearMap", "key": "ifName"}`, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := &fakeAgent{vars: agentVars}
			m, err := run(t, a.engine(), tc.order)
			if err != nil {
				t.Fatal(err)
			}
			if a.closed != a.sessions {
				t.Errorf("%d sessions opened, %d finalized", a.sessions, a.closed)
			}
			if tc.want == "" {
				if m != nil {
					t.Errorf("got a result from an order that has none: %v", m)
				}
				return
			}
			got, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			if !sameJSON(t, got, []byte(tc.want)) {
				t.Errorf("result is\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}

func TestRunFails(t *testing.T) {
	tests := []struct {
		name  string
		order string
		want  string // part of the error
	}{
		{"no oids", `{"target": "vm-lol1", "mode": "Get"}`, "0 oids"},
		{"unknown name", `{"target": "vm-lol1", "mode": "Get", "oids": ["noSuchThing.0"]}`, "unable to look up oid"},
		{"elements left out", `{"target": "vm-lol2", "mode": "GetElements", "oids": ["ifType"]}`, "without elements"},
		{
			"element that is no regular expression",
			`{"target": "vm-lol2", "mode": "GetElements", "oids": ["ifType"], "elements": ["e("]}`,
			"invalid element pattern",
		},
		{
			"key that is in no MIB",
			`{"target": "vm-lol2", "mode": "GetElements", "oids": ["ifType"], "elements": ["e"], "key": "noSuchColumn"}`,
			"failed to build map",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := &fakeAgent{vars: agentVars}
			m, err := run(t, a.engine(), tc.order)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error is %v, want one with %q", err, tc.want)
			}
			if m != nil {
				t.Errorf("got a result from an order that failed: %v", m)
			}
			if a.closed != a.sessions {
				t.Errorf("%d sessions opened, %d finalized", a.sessions, a.closed)
			}
		})
	}
}

// Elements that match nothing are not a failed order: the map was read and
// the names are not there. A failed order is requeued, and that asks the
// device again for nothing (G5).
func TestElementsMatchNothing(t *testing.T) {
	logged := captureLog(t)
	gets := 0
	a := &fakeAgent{vars: agentVars, inGet: func() { gets++ }}
	m, err := run(t, a.engine(),
		`{"target": "vm-lol2", "mode": "GetElements", "oids": ["ifType"], "elements": ["^et-"]}`)
	if err != nil {
		t.Errorf("the order failed: %v", err)
	}
	if m != nil {
		t.Errorf("got a result although nothing matched: %v", m)
	}
	if gets != 0 {
		t.Errorf("%d GETs sent, want none", gets)
	}
	if got := logged.String(); !strings.Contains(got, "vm-lol2") || !strings.Contains(got, "no element matches") {
		t.Errorf("log is %q, want the target and that no element matches", got)
	}
}

// A Go caller can leave the mode out too. Run refuses that before it asks
// for a session, so nothing reaches the device (D7).
func TestRunRefusesNoMode(t *testing.T) {
	a := &fakeAgent{vars: agentVars}
	e := a.engine()
	m, _, err := e.Run(snmp.Order{Target: "vm-lol1", Oids: []string{"sysName.0"}})
	if err == nil || !strings.Contains(err.Error(), `"vm-lol1" has no mode`) {
		t.Errorf("error is %v, want one that names the target and the missing mode", err)
	}
	if m != nil {
		t.Errorf("got a result from an order without a mode: %v", m)
	}
	if a.sessions != 0 {
		t.Errorf("%d sessions opened, want none", a.sessions)
	}
}

// BuildMap and ClearMap have no result. What they do shows in what the
// orders after them cost: a map that is there saves GetElements a walk.
func TestMapOrders(t *testing.T) {
	const (
		build    = `{"target": "vm-lol2", "mode": "BuildMap"}`
		clearMap = `{"target": "vm-lol2", "mode": "ClearMap"}`
		elements = `{"target": "vm-lol2", "mode": "GetElements", "oids": ["ifType"], "elements": ["e"]}`
	)
	steps := []struct {
		order string
		walks int // by the agent so far, after the order
	}{
		{build, 1},
		{elements, 1}, // has the map BuildMap left
		{build, 2},    // BuildMap walks again, map or not
		{clearMap, 2},
		{elements, 3}, // builds the map itself
		{elements, 3},
	}
	a := &fakeAgent{vars: agentVars}
	e := a.engine()
	for i, s := range steps {
		if _, err := run(t, e, s.order); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		if a.walks != s.walks {
			t.Errorf("step %d: %d walks so far, want %d", i, a.walks, s.walks)
		}
	}
	// ClearMap has nothing to ask the target.
	if a.sessions != len(steps)-1 {
		t.Errorf("%d sessions opened, want %d", a.sessions, len(steps)-1)
	}
}

// What the target does not have is not in the result, and the note is what
// tells: an old switch has no ifHC counters, and the order is OK.
func TestRunNotesWhatIsMissing(t *testing.T) {
	tests := []struct {
		name string
		o    snmp.Order
		want string
	}{
		{"nothing", snmp.Order{Mode: snmp.Get, Oids: []string{"sysDescr.0"}}, ""},
		{"one of two", snmp.Order{Mode: snmp.Get, Oids: []string{"sysName.0", "sysLocation.0"}}, "1 of 2 values missing"},
		{"the name of a scalar without .0", snmp.Order{Mode: snmp.Get, Oids: []string{"sysName"}}, "1 of 1 values missing"},
		{
			"a column for two elements",
			snmp.Order{Mode: snmp.GetElements, Oids: []string{"ifType", "ifHCOutOctets"}, Elements: []string{"."}},
			"2 of 4 values missing",
		},
		{"a walk asks for no number of values", snmp.Order{Mode: snmp.Walk, Oids: []string{"ifTable", "ifMtu"}}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.o.Target = "vm-lol2"
			_, note, err := (&fakeAgent{vars: agentVars}).engine().Run(tc.o)
			if err != nil {
				t.Fatal(err)
			}
			if note != tc.want {
				t.Errorf("note is %q, want %q", note, tc.want)
			}
		})
	}
}

// swapped is what the agent has once lo and enp1s0 have traded indexes.
func swapped() []gosnmp.SnmpPDU {
	vars := slices.Clone(agentVars)
	for i, v := range vars {
		switch v.Name {
		case ".1.3.6.1.2.1.31.1.1.1.1.1":
			vars[i].Value = []byte("enp1s0")
		case ".1.3.6.1.2.1.31.1.1.1.1.2":
			vars[i].Value = []byte("lo")
		}
	}
	return vars
}

// A device that numbers its interfaces anew gives another interface's
// counters under the old index. An order that asks for the key column shows
// that: it fails, so nothing is sent under the wrong name, and the map is
// dropped, so its second run gets it right (D19).
func TestInterfacesRenumbered(t *testing.T) {
	const order = `{"target": "vm-lol2", "mode": "GetElements", "oids": ["ifName", "ifHCInOctets"], "elements": ["^enp1s0$"]%s}`
	for name, tc := range map[string]struct{ result, want string }{
		"by name": {"", `{"enp1s0": {"ifName": "enp1s0", "ifHCInOctets": 2990}}`},
		"by OID":  {`, "result": "OID"`, `{".1.3.6.1.2.1.31.1.1.1.1.1": "enp1s0", ".1.3.6.1.2.1.31.1.1.1.6.1": 2990}`},
	} {
		t.Run(name, func(t *testing.T) {
			a := &fakeAgent{vars: agentVars}
			e := a.engine()
			if _, err := run(t, e, fmt.Sprintf(order, tc.result)); err != nil {
				t.Fatal(err)
			}
			a.vars = swapped()
			m, err := run(t, e, fmt.Sprintf(order, tc.result))
			if !errors.Is(err, omap.ErrStale) || !strings.Contains(err.Error(), `index 2 was "enp1s0" and is "lo"`) {
				t.Errorf("error is %v, want one that says which name moved", err)
			}
			if m != nil {
				t.Errorf("got a result with the wrong interface in it: %v", m.Data)
			}
			m, err = run(t, e, fmt.Sprintf(order, tc.result))
			if err != nil {
				t.Fatalf("the second run failed: %v", err)
			}
			got, err := json.Marshal(m.Data)
			if err != nil {
				t.Fatal(err)
			}
			if !sameJSON(t, got, []byte(tc.want)) {
				t.Errorf("the second run gave %s, want %s", got, tc.want)
			}
			if a.walks != 2 {
				t.Errorf("%d walks, want 2: one for each map", a.walks)
			}
		})
	}
}

// An interface can also leave its index to nobody. There is no name to
// compare then, only one that is missing. The order is done, and the next one
// gets a new map.
func TestInterfaceMovedToNewIndex(t *testing.T) {
	const order = `{"target": "vm-lol2", "mode": "GetElements", "oids": ["ifName", "ifHCInOctets"], "elements": ["^enp1s0$"]}`
	a := &fakeAgent{vars: agentVars}
	e := a.engine()
	if _, err := run(t, e, order); err != nil {
		t.Fatal(err)
	}
	a.vars = slices.Clone(agentVars)
	for i, v := range a.vars {
		if base, moved := strings.CutSuffix(v.Name, ".2"); moved {
			a.vars[i].Name = base + ".7"
		}
	}
	if _, err := run(t, e, order); err != nil {
		t.Errorf("the order with the old index failed: %v", err)
	}
	m, err := run(t, e, order)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(m.Data)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"enp1s0": {"ifName": "enp1s0", "ifHCInOctets": 89793731}}`; !sameJSON(t, got, []byte(want)) {
		t.Errorf("the next order gave %s, want %s", got, want)
	}
	// And a map that fits is kept.
	if _, err := run(t, e, order); err != nil {
		t.Fatal(err)
	}
	if a.walks != 2 {
		t.Errorf("%d walks, want 2", a.walks)
	}
}

// The worker has a community for orders that bring none (R12).
func TestCommunity(t *testing.T) {
	a := &fakeAgent{vars: agentVars}
	e := a.engine()
	if _, err := run(t, e, `{"target": "vm-lol1", "mode": "Get", "oids": ["sysName.0"]}`); err != nil {
		t.Fatal(err)
	}
	if a.community != svipul.Config.DefaultCommunity {
		t.Errorf("community is %q, want the default %q", a.community, svipul.Config.DefaultCommunity)
	}
	if _, err := run(t, e, `{"target": "vm-lol1", "mode": "Get", "oids": ["sysName.0"], "community": "other"}`); err != nil {
		t.Fatal(err)
	}
	if a.community != "other" {
		t.Errorf("community is %q, want the one in the order", a.community)
	}
}

// An order for a target that is being polled fails. It does not wait (R6).
func TestOneOrderPerTarget(t *testing.T) {
	const (
		order = `{"target": "sw1", "mode": "Get", "oids": ["sysName.0"]}`
		other = `{"target": "sw2", "mode": "Get", "oids": ["sysName.0"]}`
	)
	a := &fakeAgent{vars: agentVars}
	e := a.engine()
	a.inGet = func() {
		a.inGet = nil
		if _, err := run(t, e, order); err == nil {
			t.Error("a second order ran while the first had the target")
		}
		if _, err := run(t, e, other); err != nil {
			t.Errorf("order for another target: %v", err)
		}
	}
	if _, err := run(t, e, order); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, e, order); err != nil {
		t.Errorf("order after the first was done: %v", err)
	}
}

// The example orders are the API reference next to docs/API.rst, so each
// one must parse.
func TestExampleOrders(t *testing.T) {
	dir := os.DirFS("../docs/examples/orders")
	files, err := fs.Glob(dir, "*/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no example orders found: %v", err)
	}
	for _, f := range files {
		t.Run(f, func(t *testing.T) {
			b, err := fs.ReadFile(dir, f)
			if err != nil {
				t.Fatal(err)
			}
			logged := captureLog(t)
			var o snmp.Order
			if err := json.Unmarshal(b, &o); err != nil {
				t.Errorf("unmarshal: %v", err)
			}
			if logged.Len() > 0 {
				t.Errorf("reading it logged %q", logged)
			}
		})
	}
}

// The queue drops what does not decode, so this is where an order without
// a mode ends, before anything asks the device (D7).
func TestOrderRejectsNoMode(t *testing.T) {
	var o snmp.Order
	err := json.Unmarshal([]byte(`{"target": "vm-lol1", "oids": ["sysName.0"]}`), &o)
	if err == nil || !strings.Contains(err.Error(), `"vm-lol1" has no mode`) {
		t.Errorf("error is %v, want one that names the target and the missing mode", err)
	}
}

// Elements filter nothing but a GetElements order. A walk with elements gave
// the whole table (D21).
func TestOrderRejectsElementsWithoutAUse(t *testing.T) {
	for _, mode := range []string{"Walk", "Get", "BuildMap", "ClearMap"} {
		var o snmp.Order
		err := json.Unmarshal([]byte(`{"target": "vm-lol1", "mode": "`+mode+`", "oids": ["ifTable"], "elements": ["^ge-"]}`), &o)
		if err == nil || !strings.Contains(err.Error(), `"vm-lol1" has elements`) {
			t.Errorf("%s: error is %v, want one that names the target and the elements", mode, err)
		}
	}
	_, _, err := (&fakeAgent{}).engine().Run(snmp.Order{Target: "vm-lol1", Mode: snmp.Walk, Elements: []string{"."}})
	if err == nil || !strings.Contains(err.Error(), "has elements") {
		t.Errorf("error is %v from Run, want one about the elements", err)
	}
}

// An order with a field we do not know runs, and the log names the field.
func TestOrderLogsUnknownField(t *testing.T) {
	logged := captureLog(t)
	var o snmp.Order
	if err := json.Unmarshal([]byte(`{"target": "vm-lol1", "mode": "Get", "oids": ["sysName.0"], "comunity": "x"}`), &o); err != nil {
		t.Fatal(err)
	}
	if o.Mode != snmp.Get || len(o.Oids) != 1 {
		t.Errorf("the rest of the order was not read: %+v", o)
	}
	if got := logged.String(); !strings.Contains(got, `"vm-lol1"`) || !strings.Contains(got, `"comunity"`) {
		t.Errorf("log is %q, want the target and the field", got)
	}
}

func TestOrderRejectsUnknownMode(t *testing.T) {
	var o snmp.Order
	if err := json.Unmarshal([]byte(`{"Target":"x","Mode":"bogus"}`), &o); err == nil {
		t.Error("expected an error for an unknown mode")
	}
}
