/*
 * svipul snmp address family tests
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
	"errors"
	"fmt"
	"log"
	"net/netip"
	"reflect"
	"strings"
	"testing"

	"github.com/gosnmp/gosnmp"
	"github.com/lasseh/svipul"

	"github.com/lasseh/svipul/session"
	"github.com/lasseh/svipul/smierte"
	"github.com/lasseh/svipul/snmp"
)

// dual stands in for the resolver and for a device with an address in each
// family. The device answers over IPv4, and over IPv6 unless err6 is set.
type dual struct {
	addrs        []netip.Addr // what the name resolves to
	err6         error        // what a request over IPv6 fails with, if set
	unreachable6 bool         // no session can be opened over IPv6
	lookups      int
	dials        []string // what was connected to and how, in order
	opened       int
	finalized    int
}

// errSilent is what a session gives when nothing answers.
var errSilent = fmt.Errorf("request timeout: %w", session.ErrNoAnswer)

// IPv4 comes first here: the worker has to pick IPv6 whatever the order.
func bothFamilies() *dual {
	return &dual{addrs: []netip.Addr{netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("2001:db8::1")}}
}

func (d *dual) resolve(string) ([]netip.Addr, error) {
	d.lookups++
	return d.addrs, nil
}

func (d *dual) connect(target, _ string, once bool) (snmp.Session, error) {
	how := "retry"
	if once {
		how = "once"
	}
	d.dials = append(d.dials, target+" "+how)
	var err error
	if strings.Contains(target, ":") {
		if d.unreachable6 {
			return nil, errors.New("network is unreachable")
		}
		err = d.err6
	}
	d.opened++
	return &dualSession{d: d, err: err}, nil
}

func (d *dual) engine() *snmp.Engine {
	return &snmp.Engine{Connect: d.connect, Resolve: d.resolve}
}

// wantDials fails the test unless the connections so far are these.
func (d *dual) wantDials(t *testing.T, want ...string) {
	t.Helper()
	if !reflect.DeepEqual(d.dials, want) {
		t.Errorf("connected to %q, want %q", d.dials, want)
	}
}

type dualSession struct {
	d   *dual
	err error // what every request fails with, if set
}

func (s *dualSession) Finalize() { s.d.finalized++ }

func (s *dualSession) Get(_ []smierte.Node, cb func(gosnmp.SnmpPDU) error) error {
	if s.err != nil {
		return s.err
	}
	return cb(gosnmp.SnmpPDU{Name: ".1.3.6.1.2.1.1.5.0", Value: []byte("sw1")})
}

func (s *dualSession) BulkWalk(nodes []smierte.Node, cb func(gosnmp.SnmpPDU) error) error {
	return s.Get(nodes, cb)
}

const getSysName = `{"target": "sw1", "mode": "Get", "oids": ["sysName.0"]}`

// answered runs an order that has to come back with the device's sysName.
func answered(t *testing.T, e *snmp.Engine, order string) {
	t.Helper()
	m, err := run(t, e, order)
	if err != nil {
		t.Fatalf("the order failed: %v", err)
	}
	if got := fmt.Sprint(m.Data); !strings.Contains(got, "sw1") {
		t.Errorf("result is %s, want the device's sysName", got)
	}
}

// A name with both address families is asked over IPv6, with one try: an
// answer is the only thing that shows the device can be reached that way
// (D10).
func TestIPv6First(t *testing.T) {
	d := bothFamilies()
	answered(t, d.engine(), getSysName)
	d.wantDials(t, "2001:db8::1 once")
}

// When nothing answers over IPv6, the same order runs over IPv4, and the
// next order for the target goes straight there (D10). The first request
// of an order is a GET or a walk.
func TestIPv4WhenIPv6IsSilent(t *testing.T) {
	orders := map[string]string{
		"get":  getSysName,
		"walk": `{"target": "sw1", "mode": "Walk", "oids": ["sysName"]}`,
	}
	for name, order := range orders {
		t.Run(name, func(t *testing.T) {
			d := bothFamilies()
			d.err6 = errSilent
			e := d.engine()
			answered(t, e, order)
			d.wantDials(t, "2001:db8::1 once", "192.0.2.1 retry")
			answered(t, e, order)
			d.wantDials(t, "2001:db8::1 once", "192.0.2.1 retry", "192.0.2.1 retry")
			if d.finalized != d.opened {
				t.Errorf("%d sessions opened, %d finalized", d.opened, d.finalized)
			}
		})
	}
}

// The silence is a cache like the maps: it has their age limit, and a
// ClearMap for the target forgets it (R15).
func TestIPv6AgainAfter(t *testing.T) {
	forget := map[string]func(t *testing.T, e *snmp.Engine){
		"ClearMap": func(t *testing.T, e *snmp.Engine) {
			if _, err := run(t, e, `{"target": "sw1", "mode": "ClearMap"}`); err != nil {
				t.Fatal(err)
			}
		},
		"MaxMapAge": func(t *testing.T, _ *snmp.Engine) {
			was := svipul.Config.MaxMapAge
			svipul.Config.MaxMapAge = -1 // everything is older than this
			t.Cleanup(func() { svipul.Config.MaxMapAge = was })
		},
	}
	for name, f := range forget {
		t.Run(name, func(t *testing.T) {
			d := bothFamilies()
			d.err6 = errSilent
			e := d.engine()
			answered(t, e, getSysName)
			f(t, e)
			answered(t, e, getSysName)
			d.wantDials(t, "2001:db8::1 once", "192.0.2.1 retry", "2001:db8::1 once", "192.0.2.1 retry")
		})
	}
}

// Only a name with both families is looked at. An address is the issuer's
// choice, and a name with one family has nothing to choose between. With
// the setting off nothing is looked up, as before D10.
func TestTargetLeftToTheDialer(t *testing.T) {
	const name = "sw1"
	v4 := []netip.Addr{netip.MustParseAddr("192.0.2.1")}
	tests := []struct {
		name    string
		target  string
		addrs   []netip.Addr
		off     bool
		lookups int
	}{
		{"IPv4 address", "192.0.2.1", nil, false, 0},
		{"IPv6 address", "2001:db8::1", nil, false, 0},
		{"name with one family", name, v4, false, 1},
		{"name that does not resolve", name, nil, false, 1},
		{"setting off", name, bothFamilies().addrs, true, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.off {
				svipul.Config.IPv6First = false
				t.Cleanup(func() { svipul.Config.IPv6First = true })
			}
			d := &dual{addrs: tc.addrs}
			answered(t, d.engine(), `{"target": "`+tc.target+`", "mode": "Get", "oids": ["sysName.0"]}`)
			d.wantDials(t, tc.target+" retry")
			if d.lookups != tc.lookups {
				t.Errorf("%d lookups, want %d", d.lookups, tc.lookups)
			}
		})
	}
}

// A worker without an IPv6 route cannot even open the session. That is
// silence too: the order runs over IPv4 without waiting.
func TestIPv4WhenIPv6DoesNotConnect(t *testing.T) {
	d := bothFamilies()
	d.unreachable6 = true
	e := d.engine()
	answered(t, e, getSysName)
	answered(t, e, getSysName)
	d.wantDials(t, "2001:db8::1 once", "192.0.2.1 retry", "192.0.2.1 retry")
}

// The log says which family an order went over: in the debug log for each
// order, and for everyone when a target is moved to IPv4.
func TestLogSaysWhichFamily(t *testing.T) {
	var logged bytes.Buffer
	was := log.Writer()
	log.SetOutput(&logged)
	svipul.Config.Debug = true
	t.Cleanup(func() {
		log.SetOutput(was)
		svipul.Config.Debug = false
	})
	said := func(want string) {
		t.Helper()
		if got := logged.String(); !strings.Contains(got, want) {
			t.Errorf("log is %q, want %q in it", got, want)
		}
		logged.Reset()
	}

	d := bothFamilies()
	e := d.engine()
	answered(t, e, getSysName)
	said("sw1: over IPv6 (2001:db8::1)")
	d.err6 = errSilent
	answered(t, e, getSysName)
	said("sw1: no answer over IPv6 (2001:db8::1), using IPv4 (192.0.2.1)")
	answered(t, e, getSysName)
	said("sw1: over IPv4 (192.0.2.1)")
}

// An agent that answers with an error has answered. The order fails as it
// would over IPv4, the device is not asked a second time, and the next
// order tries IPv6 again (D10).
func TestErrorAnswerIsAnAnswer(t *testing.T) {
	d := bothFamilies()
	d.err6 = errors.New("response error: genErr")
	e := d.engine()
	for range 2 {
		if _, err := run(t, e, getSysName); err == nil || !strings.Contains(err.Error(), "genErr") {
			t.Errorf("error is %v, want the agent's", err)
		}
	}
	d.wantDials(t, "2001:db8::1 once", "2001:db8::1 once")
}
