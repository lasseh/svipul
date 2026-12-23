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
	"errors"
	"fmt"
	"log"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"
	"github.com/lasseh/svipul"
	"github.com/telenornms/skogul"
	sconfig "github.com/telenornms/skogul/config"

	"github.com/lasseh/svipul/queue"
	"github.com/lasseh/svipul/session"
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

// sysNameOrder is the order these tests run. It loads the MIB the order
// needs.
func sysNameOrder(t *testing.T) *snmp.Order {
	t.Helper()
	if err := smierte.Init([]string{"SNMPv2-MIB"}, []string{"../../mibs/modules"}); err != nil {
		t.Fatal(err)
	}
	return &snmp.Order{Target: "sw1", Mode: snmp.Get, Oids: []string{"sysName.0"}}
}

// The device answered, so the order is done whatever the output does. A
// failed order is requeued, and that polls the device again (D12).
func TestRunAcksWhenSendFails(t *testing.T) {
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
	_, err = c.Run(sysNameOrder(t))
	if err != nil {
		t.Errorf("Run failed the order: %v", err)
	}
	if got := logged.String(); !strings.Contains(got, "sw1") || !strings.Contains(got, "send failed") {
		t.Errorf("log is %q, want the target and that the send failed", got)
	}
}

// silent is a target that nothing answers from.
type silent struct{ device }

func (silent) Get([]smierte.Node, func(gosnmp.SnmpPDU) error) error {
	return fmt.Errorf("request timeout: %w", session.ErrNoAnswer)
}

// An order that got no answer is not put back on the queue: the second run
// would hold a listener as long as the first, and orders for targets that
// do answer wait behind it (D15). Any other failure is still requeued.
func TestRunDoesNotRequeueWithoutAnAnswer(t *testing.T) {
	order := sysNameOrder(t)
	c := Collector{}
	c.SNMP.Resolve = func(string) ([]netip.Addr, error) { return nil, nil }

	c.SNMP.Connect = func(_, _ string, _ bool) (snmp.Session, error) { return silent{}, nil }
	_, err := c.Run(order)
	if !errors.Is(err, queue.ErrNoRequeue) || !strings.Contains(err.Error(), "no answer") {
		t.Errorf("error is %v, want one that is not requeued and says nothing answered", err)
	}

	c.SNMP.Connect = func(_, _ string, _ bool) (snmp.Session, error) { return nil, errors.New("no such host") }
	_, err = c.Run(order)
	if err == nil || errors.Is(err, queue.ErrNoRequeue) {
		t.Errorf("error is %v, want one that is requeued", err)
	}
}

// stuck is an output that takes a result and says nothing until it is
// released, as a database that hangs does.
type stuck struct {
	release chan struct{}
	got     atomic.Int32
}

func (s *stuck) Send(*skogul.Container) error {
	s.got.Add(1)
	<-s.release
	return nil
}

// stamp gives the metrics a time, which Skogul wants before it sends. The
// "now" transformer would do it, and the race detector reports it.
type stamp struct{}

func (stamp) Transform(c *skogul.Container) error {
	now := time.Now()
	for _, m := range c.Metrics {
		m.Time = &now
	}
	return nil
}

// An output that does not come back holds the listener for the send limit
// and no longer. Once every listener has a send waiting there, further
// results are dropped at once, and sent again when the output is back
// (D16).
func TestRunDoesNotWaitForAStuckOutput(t *testing.T) {
	limit, workers := sendLimit, svipul.Config.Workers
	sendLimit, svipul.Config.Workers = 20*time.Millisecond, 2
	var logged bytes.Buffer
	was := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() {
		sendLimit, svipul.Config.Workers = limit, workers
		log.SetOutput(was)
	})

	out, err := sconfig.Bytes([]byte(`{
		"handlers": {"svipul": {"parser": "skogul", "transformers": [], "sender": "nowhere"}},
		"senders": {"nowhere": {"type": "null"}}
	}`))
	if err != nil {
		t.Fatalf("output config: %v", err)
	}
	output := &stuck{release: make(chan struct{})}
	h := &out.Handlers["svipul"].Handler
	h.Transformers, h.Sender = []skogul.Transformer{stamp{}}, output

	c := Collector{Skogul: out}
	c.SNMP.Connect = func(_, _ string, _ bool) (snmp.Session, error) { return device{}, nil }
	c.SNMP.Resolve = func(string) ([]netip.Addr, error) { return nil, nil }
	order := sysNameOrder(t)
	run := func() {
		t.Helper()
		done := make(chan error)
		go func() {
			_, err := c.Run(order)
			done <- err
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run failed the order: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Run is waiting for the output")
		}
	}

	for range 3 {
		run()
	}
	// A send that was given up on may not have reached the output yet.
	for start := time.Now(); output.got.Load() < 2 && time.Since(start) < 5*time.Second; {
		time.Sleep(time.Millisecond)
	}
	if got := output.got.Load(); got != 2 {
		t.Errorf("the output was handed %d results, want 2: one for each listener", got)
	}
	if got := logged.String(); strings.Count(got, "sw1: send not done after 20ms") != 2 ||
		strings.Count(got, "sw1: send failed: 2 sends are waiting") != 1 {
		t.Errorf("log is %q, want two sends given up on and one result dropped", got)
	}

	close(output.release)
	for start := time.Now(); output.got.Load() < 3; time.Sleep(time.Millisecond) {
		if time.Since(start) > 5*time.Second {
			t.Fatal("no result reached the output after it came back")
		}
		run()
	}
}
