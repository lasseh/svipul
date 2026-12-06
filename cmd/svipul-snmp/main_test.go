/*
 * svipul snmp worker tests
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

package main

import (
	"bytes"
	"log"
	"net/netip"
	"strings"
	"testing"

	"github.com/gosnmp/gosnmp"
	sconfig "github.com/telenornms/skogul/config"

	"github.com/lasseh/svipul/smierte"
	"github.com/lasseh/svipul/snmp"
)

// The example output configs must load and carry the handler Collector.Init
// requires. Loading opens no connection, so this says nothing about the
// database the second one writes to.
func TestExampleOutputConfig(t *testing.T) {
	for _, dir := range []string{"output", "output-junos-telemetry"} {
		c, err := sconfig.Path("../../docs/examples/" + dir + "/")
		if err != nil {
			t.Fatalf("%s: load: %v", dir, err)
		}
		if c.Handlers["svipul"] == nil {
			t.Errorf("%s: no svipul handler", dir)
		}
	}
}

// device answers every GET with one sysName.
type device struct{}

func (device) BulkWalk([]smierte.Node, func(gosnmp.SnmpPDU) error) error { return nil }
func (device) Finalize()                                                 {}
func (device) Get(_ []smierte.Node, cb func(gosnmp.SnmpPDU) error) error {
	return cb(gosnmp.SnmpPDU{Name: ".1.3.6.1.2.1.1.5.0", Type: gosnmp.OctetString, Value: []byte("sw1")})
}

// An output that fails every send. Skogul refuses the metric for having no
// time, and forwardfail would fail it if it got that far. There is no "now"
// transformer to give it one: Skogul's cached clock is read without
// atomics, which the race detector reports.
const brokenOutput = `{
	"handlers": {"svipul": {"parser": "skogul", "transformers": [], "sender": "broken"}},
	"senders": {"broken": {"type": "forwardfail", "next": "nowhere"}, "nowhere": {"type": "null"}}
}`

// The device answered, so the order is done whatever the output does. A
// failed order is requeued, and that polls the device again (D12).
func TestRunAcksWhenSendFails(t *testing.T) {
	if err := smierte.Init([]string{"SNMPv2-MIB"}, []string{"../../mibs/modules"}); err != nil {
		t.Fatal(err)
	}
	out, err := sconfig.Bytes([]byte(brokenOutput))
	if err != nil {
		t.Fatalf("output config: %v", err)
	}
	var logged bytes.Buffer
	was := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(was) })

	c := Collector{Skogul: out}
	c.SNMP.Connect = func(_, _ string, _ bool) (snmp.Session, error) { return device{}, nil }
	c.SNMP.Resolve = func(string) ([]netip.Addr, error) { return nil, nil }
	err = c.Run(&snmp.Order{Target: "sw1", Mode: snmp.Get, Oids: []string{"sysName.0"}})
	if err != nil {
		t.Errorf("Run failed the order: %v", err)
	}
	if got := logged.String(); !strings.Contains(got, "sw1") || !strings.Contains(got, "send failed") {
		t.Errorf("log is %q, want the target and that the send failed", got)
	}
}
