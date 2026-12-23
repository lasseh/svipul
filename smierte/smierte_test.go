/*
 * svipul smierte tests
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

package smierte_test

import (
	"bytes"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/lasseh/svipul/smierte"
)

func TestMain(m *testing.M) {
	mods := []string{"IF-MIB", "SNMPv2-MIB", "HOST-RESOURCES-MIB", "EtherLike-MIB", "IP-MIB", "IEEE8023-LAG-MIB", "LLDP-MIB", "IP-FORWARD-MIB", "ALARM-MIB", "IEEE8021-PAE-MIB"}
	// A path that does not exist is skipped, like mibs/modules in a worker
	// started outside a checkout.
	if err := smierte.Init(mods, []string{"no-such-dir", "../mibs/modules"}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// A wrong MibPaths looks like a missing module, so the error names both.
func TestInitNamesWhatItMissed(t *testing.T) {
	err := smierte.Init([]string{"NO-SUCH-MIB"}, []string{"/nonexistent"})
	if err == nil {
		t.Fatal("Init loaded a module that does not exist")
	}
	for _, want := range []string{"NO-SUCH-MIB", "/nonexistent"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Init error %q does not name %s", err, want)
		}
	}
}

// What an agent sends is the form with a leading dot.
func TestIndex(t *testing.T) {
	tests := []struct {
		about string
		in    string
		name  string
		index string
	}{
		{"scalar from an agent", ".1.3.6.1.2.1.1.5.0", "sysName", "0"},
		{"scalar by name", "sysName.0", "sysName", "0"},
		{"single index", ".1.3.6.1.2.1.31.1.1.1.6.501", "ifHCInOctets", "501"},
		{"single index by name", "ifHCInOctets.501", "ifHCInOctets", "501"},
		{"no leading dot", "1.3.6.1.2.1.2.2.1.10.501", "ifInOctets", "501"},
		{"multi-part index", ".1.3.6.1.2.1.4.20.1.1.10.0.0.1", "ipAdEntAddr", "10.0.0.1"},
		{"oid outside the loaded MIBs", ".1.3.6.1.4.1.2636.3.1.13.1.5.9.1.0.0", "enterprises", "2636.3.1.13.1.5.9.1.0.0"},
		{"column, nothing after it", ".1.3.6.1.2.1.31.1.1.1.18", "ifAlias", ""},
		{"column by name", "ifName", "ifName", ""},
	}
	for _, tt := range tests {
		t.Run(tt.about, func(t *testing.T) {
			n, err := smierte.Lookup(tt.in)
			if err != nil {
				t.Fatalf("Lookup(%q): %v", tt.in, err)
			}
			if n.Name != tt.name {
				t.Errorf("Lookup(%q).Name = %q, want %q", tt.in, n.Name, tt.name)
			}
			if got := n.Index(); got != tt.index {
				t.Errorf("Lookup(%q).Index() = %q, want %q", tt.in, got, tt.index)
			}
		})
	}
}

// gomib has no node for joint-iso-ccitt (2), and answers with the root of
// everything, which has no name and no OID.
func TestLookupWithoutAnyParent(t *testing.T) {
	for _, oid := range []string{".2.16.578", "2.16.578", ".2"} {
		if n, err := smierte.Lookup(oid); err == nil {
			t.Errorf("Lookup(%q) gave %q, want an error", oid, n.WalkFrom())
		}
	}
}

// A walk must not start higher up than what was asked for, and an index
// on a column or scalar has never narrowed a walk.
func TestWalkFrom(t *testing.T) {
	tests := []struct {
		about string
		in    string
		want  string
	}{
		{"column", "ifDescr", "1.3.6.1.2.1.2.2.1.2"},
		{"column with an index", "ifDescr.501", "1.3.6.1.2.1.2.2.1.2"},
		{"scalar with an index, numeric", ".1.3.6.1.2.1.1.1.0", "1.3.6.1.2.1.1.1"},
		{"table", "ifXTable", "1.3.6.1.2.1.31.1.1"},
		{"numeric, no MIB for it", ".1.3.6.1.4.1.2021.4", "1.3.6.1.4.1.2021.4"},
		{"by name, no MIB for the rest", "enterprises.2021.10", "1.3.6.1.4.1.2021.10"},
		{"column we do not know in a table we do", ".1.3.6.1.2.1.2.2.1.99", "1.3.6.1.2.1.2.2.1.99"},
		// gosmi had no OID for anything in IEEE8021-PAE-MIB.
		{"column under iso.std (802.1X)", "dot1xPaePortNumber", "1.0.8802.1.1.1.1.1.2.1.1"},
	}
	for _, tt := range tests {
		t.Run(tt.about, func(t *testing.T) {
			n, err := smierte.Lookup(tt.in)
			if err != nil {
				t.Fatalf("Lookup(%q): %v", tt.in, err)
			}
			if got := n.WalkFrom(); got != tt.want {
				t.Errorf("Lookup(%q).WalkFrom() = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// The values are of the Go types gosnmp gives: int for Integer, uint for
// Counter32 and Gauge32, uint32 for TimeTicks, uint64 for Counter64,
// []byte for OctetString and string for IpAddress and OIDs.
func TestValue(t *testing.T) {
	mac := []byte{0x36, 0xe9, 0xf1, 0x4f, 0xab, 0x45}
	macOID := "ifPhysAddress.501"
	sw := "busybox-1.37"
	swOID := "hrSWInstalledName.3"
	chassisOID := "lldpRemChassisId.600763.531.10"
	agentOID := ".1.3.6.1.4.1.8072.3.2.10"
	nextHopOID := "inetCidrRouteNextHop.1"
	jnxOID := ".1.3.6.1.4.1.2636.3.1.13.1.5.9.1.0.0"
	tests := []struct {
		about string
		oid   string
		in    any
		want  any
	}{
		{"enum", "ifOperStatus.501", 1, "up(1)"},
		{"enum, value not in the MIB", "ifOperStatus.501", 9, "unknown(9)"},
		{"bits", "dot3ControlFunctionsSupported.7", []byte{0x80}, "80[pause(0)]"},
		{"bits from a textual convention", "dot3adAggPortActorAdminState.7", []byte{0xa0, 0x01}, "A0 01[lacpActivity(0) aggregation(2) unknown(15)]"},
		// What every Junos build in the netlab lab sends (G16).
		{"bits from a textual convention, LLDP", "lldpLocSysCapEnabled.0", []byte{0x28}, "28[bridge(2) router(4)]"},
		{"bits sent as an integer", "dot3ControlFunctionsSupported.7", 128, 128},
		{"oid stays as it came", "sysObjectID.0", agentOID, agentOID},
		{"octet string with DisplayHint 1x:", macOID, mac, "36:e9:f1:4f:ab:45"},
		{"octet string with DisplayHint 255a", "sysName.0", []byte("sw1"), "sw1"},
		// 2x in full (D17). gosmi gave 200:5eff:fe00:5301, net-snmp
		// gives the same.
		{"octet string with DisplayHint 2x:", "ipv6InterfaceIdentifier.2", []byte{0x02, 0x00, 0x5e, 0xff, 0xfe, 0x00, 0x53, 0x01}, "0200:5eff:fe00:5301"},
		{"InetAddress of four bytes", nextHopOID, []byte{198, 51, 100, 7}, "198.51.100.7"},
		{"InetAddress of sixteen bytes", nextHopOID, []byte{0x20, 0x01, 0x0d, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1}, "2001:0db8:0000:0000:0000:0000:0000:0001"},
		{"InetAddress of another length", nextHopOID, []byte{192, 0, 2, 1, 0, 0, 0, 3}, "C0 00 02 01 00 00 00 03"},
		{"Opaque", "alarmActiveVariableOpaqueVal.1", []byte{0x01, 0x02}, "01 02"},
		{"octet string without DisplayHint", swOID, []byte(sw), sw},
		{"octet string without DisplayHint, as string", swOID, sw, sw},
		{"octet string without DisplayHint, text with a tab", swOID, []byte("målepunkt\t1"), "målepunkt\t1"},
		{"octet string without DisplayHint, text with a newline", swOID, []byte("line 1\nline 2"), "line 1\nline 2"},
		// A control character makes it hex, the NUL that ends a C string included.
		{"octet string without DisplayHint, text with a trailing NUL", swOID, []byte("eth0\x00"), "65 74 68 30 00"},
		// The known limit: six printable bytes read as text, MAC address or not.
		{"octet string without DisplayHint, a MAC of printable bytes", chassisOID, []byte("012ABC"), "012ABC"},
		// netops-router-1's neighbour in the netlab lab (G19).
		{"octet string without DisplayHint, not UTF-8", chassisOID, []byte{0x2c, 0x6b, 0xf5, 0xda, 0x22, 0xc0}, "2C 6B F5 DA 22 C0"},
		{"octet string without DisplayHint, UTF-8 but not text", chassisOID, []byte{0x00, 0x1b, 0x21, 0x3a, 0x4b, 0x5c}, "00 1B 21 3A 4B 5C"},
		{"IpAddress", "ipAdEntAddr.192.0.2.1", "192.0.2.1", "192.0.2.1"},
		{"Counter32 stays a number", "ifInOctets.501", uint(42), uint(42)},
		{"Counter64 stays a number", "ifHCInOctets.501", uint64(1 << 40), uint64(1 << 40)},
		{"Integer with DisplayHint d stays a number", "ifIndex.501", 501, 501},
		{"TimeTicks stay a number", "sysUpTime.0", uint32(12345), uint32(12345)},
		{"node without a type", "ifTable", 5, 5},
		// What no MIB covers is text or hex too. As bytes it became base64
		// in the JSON (D20).
		{"no MIB, text", jnxOID, []byte("midplane"), "midplane"},
		{"no MIB, bytes", jnxOID, []byte{0x2c, 0x6b, 0xf5, 0xda, 0x22, 0xc0}, "2C 6B F5 DA 22 C0"},
		{"no MIB, a number", jnxOID, 41, 41},
		// A NUL from a C string is not part of the text, and Postgres
		// takes no string that has one (D20).
		{"DisplayHint 255a, trailing NULs", "ifDescr.501", []byte("eth0\x00\x00"), "eth0"},
		{"DisplayHint 1x:, ends in a zero byte", macOID, []byte{0x36, 0xe9, 0xf1, 0x4f, 0xab, 0x00}, "36:e9:f1:4f:ab:00"},
	}
	for _, tt := range tests {
		t.Run(tt.about, func(t *testing.T) {
			n, err := smierte.Lookup(tt.oid)
			if err != nil {
				t.Fatalf("Lookup(%q): %v", tt.oid, err)
			}
			if got := n.Value(tt.in); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Lookup(%q).Value(%#v) = %#v, want %#v", tt.oid, tt.in, got, tt.want)
			}
		})
	}

	// A failed lookup gives a Node that leaves values alone.
	n, err := smierte.Lookup("noSuchThing")
	if err == nil {
		t.Fatalf("Lookup(noSuchThing) worked: %v", n)
	}
	if got := n.Value(7); got != 7 {
		t.Errorf("Value(7) on a failed lookup = %#v, want 7", got)
	}
}

// Real BITS are a few bytes. A device that sends a packet full of them does
// not get a name for each bit: 65000 bytes became 8 MB.
func TestValueLongBits(t *testing.T) {
	n, err := smierte.Lookup("dot3adAggPortActorAdminState.7")
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{64, 65, 65000} {
		s, ok := n.Value(bytes.Repeat([]byte{0xff}, size)).(string)
		if !ok {
			t.Fatalf("BITS of %d bytes did not give a string", size)
		}
		if named := strings.Contains(s, "["); named != (size <= 64) {
			t.Errorf("BITS of %d bytes: named bits is %v", size, named)
		}
		if !strings.HasPrefix(s, "FF FF") {
			t.Errorf("BITS of %d bytes does not start with its hex", size)
		}
	}
}

// Every worker looks up and decodes at once, with no lock. Run with -race,
// this fails if either writes to anything the others read.
func TestLookupConcurrent(t *testing.T) {
	names := []string{"ifInDiscards", "ifInErrors", "ifOutDiscards", "ifOutErrors", "ifHCOutOctets", "ifAlias", "ifDescr", "ifType", "ifMtu", "ifSpeed", "ifAdminStatus", "ifLastChange"}
	// One of each way Value decodes: a DisplayHint, an enum, BITS from a
	// textual convention and an InetAddress.
	values := []struct {
		oid string
		in  any
	}{
		{"ifPhysAddress.501", []byte{0x36, 0xe9, 0xf1, 0x4f, 0xab, 0x45}},
		{"ifAdminStatus.501", 1},
		{"lldpLocSysCapEnabled.0", []byte{0x28}},
		{"inetCidrRouteNextHop.1", []byte{198, 51, 100, 7}},
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for _, name := range names {
				n, err := smierte.Lookup(name)
				if err != nil {
					t.Errorf("Lookup(%q): %v", name, err)
					return
				}
				if _, err := smierte.Lookup("." + n.Numeric + ".501"); err != nil {
					t.Errorf("Lookup(%q) by number: %v", name, err)
				}
			}
			for _, v := range values {
				n, err := smierte.Lookup(v.oid)
				if err != nil {
					t.Errorf("Lookup(%q): %v", v.oid, err)
					return
				}
				n.Value(v.in)
			}
		})
	}
	wg.Wait()
}

// What one PDU costs. This is why Lookup has no cache.
func BenchmarkLookup(b *testing.B) {
	for b.Loop() {
		if _, err := smierte.Lookup(".1.3.6.1.2.1.31.1.1.1.6.501"); err != nil {
			b.Fatal(err)
		}
	}
}
