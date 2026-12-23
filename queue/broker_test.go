/*
 * svipul queue tests, a broker to run them against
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

package queue

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"slices"
	"testing"
	"time"
)

// rabbit is a broker that speaks as much AMQP 0-9-1 as this package uses,
// so the tests can see what a real one is asked for.
type rabbit struct {
	url string
	did chan string // what the clients did, in order
	// orders has the orders to deliver on each connection that consumes.
	// When they are answered the connection is lost, except for the last.
	orders [][]string
	// answer is what a published order is met with: ack, nack, return (no
	// such queue), refuse (no access) or nothing at all. With stall the
	// broker stops reading before it has all of the order.
	answer string
}

// start listens on a free port. It does so for as long as the tests run,
// since Serve never returns.
func (r *rabbit) start(t *testing.T) {
	t.Helper()
	l, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r.url = "amqp://" + l.Addr().String()
	r.did = make(chan string, 100)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			r.serve(conn) // one at a time
		}
	}()
}

// want fails the test unless the clients did just this next.
func (r *rabbit) want(t *testing.T, events ...string) {
	t.Helper()
	for _, want := range events {
		select {
		case got := <-r.did:
			if got != want {
				t.Fatalf("the broker saw %q, want %q", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("the broker saw nothing, want %q", want)
		}
	}
}

// The frame types.
const (
	frameMethod = 1
	frameHeader = 2
	frameBody   = 3
)

func u16(v uint16) []byte      { return binary.BigEndian.AppendUint16(nil, v) }
func u32(v uint32) []byte      { return binary.BigEndian.AppendUint32(nil, v) }
func u64(v uint64) []byte      { return binary.BigEndian.AppendUint64(nil, v) }
func shortstr(s string) []byte { return append([]byte{byte(len(s))}, s...) }
func longstr(s string) []byte  { return append(u32(uint32(len(s))), s...) }

// fields takes a payload apart from the front.
type fields []byte

func (f *fields) take(n int) []byte {
	b := (*f)[:n]
	*f = (*f)[n:]
	return b
}
func (f *fields) u8() byte      { return f.take(1)[0] }
func (f *fields) u16() uint16   { return binary.BigEndian.Uint16(f.take(2)) }
func (f *fields) u32() uint32   { return binary.BigEndian.Uint32(f.take(4)) }
func (f *fields) u64() uint64   { return binary.BigEndian.Uint64(f.take(8)) }
func (f *fields) short() string { return string(f.take(int(f.u8()))) }

// serve is one connection, with one channel.
func (r *rabbit) serve(conn net.Conn) {
	defer conn.Close()
	frame := func(kind byte, channel uint16, payload ...[]byte) {
		p := slices.Concat(payload...)
		_, _ = conn.Write(slices.Concat([]byte{kind}, u16(channel), u32(uint32(len(p))), p, []byte{0xce}))
	}
	method := func(channel, class, id uint16, args ...[]byte) {
		frame(frameMethod, channel, append([][]byte{u16(class), u16(id)}, args...)...)
	}
	content := func(body string) {
		frame(frameHeader, 1, u16(60), u16(0), u64(uint64(len(body))), u16(0))
		frame(frameBody, 1, []byte(body))
	}

	_, _ = io.ReadFull(conn, make([]byte, 8)) // the protocol and its version
	method(0, 10, 10, []byte{0, 9}, u32(0), longstr("PLAIN"), longstr("en_US"))
	var published string // the order on its way in
	var tag uint64       // of the last order published
	unanswered := 0
	for {
		head := make(fields, 7)
		if _, err := io.ReadFull(conn, head); err != nil {
			return
		}
		kind, channel, size := head.u8(), head.u16(), head.u32()
		f := make(fields, size+1)
		if _, err := io.ReadFull(conn, f); err != nil {
			return
		}
		if kind == frameHeader && r.answer == "stall" {
			time.Sleep(3 * time.Second)
			return
		}
		switch kind {
		case frameHeader:
			f.take(12) // class, weight and size
			if flags := f.u16(); flags != 0x8140 {
				r.did <- fmt.Sprintf("properties %#x", flags)
				return
			}
			published += fmt.Sprintf(" as %s, ttl %s", f.short(), f.short())
			if age := time.Since(time.Unix(int64(f.u64()), 0)); age < 0 || age > 5*time.Second {
				published += fmt.Sprintf(", posted %v ago", age)
			}
			continue
		case frameBody:
			r.did <- fmt.Sprintf("%s: %s", published, f[:size])
			tag++
			switch r.answer {
			case "ack":
				method(1, 60, 80, u64(tag), []byte{0})
			case "nack":
				method(1, 60, 120, u64(tag), []byte{0})
			case "return":
				method(1, 60, 50, u16(312), shortstr("NO_ROUTE"), shortstr(""), shortstr(Name))
				content(string(f[:size]))
				method(1, 60, 80, u64(tag), []byte{0})
			case "refuse":
				method(1, 20, 40, u16(403), shortstr("ACCESS_REFUSED"), u16(60), u16(40))
			}
			continue
		case frameMethod:
		default: // a heartbeat
			continue
		}
		switch class, id := f.u16(), f.u16(); [2]uint16{class, id} {
		case [2]uint16{10, 11}: // connection.start-ok
			method(0, 10, 30, u16(0), u32(0), u16(0))
		case [2]uint16{10, 40}: // connection.open
			method(0, 10, 41, shortstr(""))
		case [2]uint16{10, 50}: // connection.close
			method(0, 10, 51)
		case [2]uint16{20, 10}: // channel.open
			method(channel, 20, 11, longstr(""))
		case [2]uint16{20, 40}: // channel.close
			method(channel, 20, 41)
		case [2]uint16{50, 10}: // queue.declare
			f.u16()
			r.did <- fmt.Sprintf("declare %s, flags %#b", f.short(), f.u8())
			method(channel, 50, 11, shortstr(Name), u32(0), u32(0))
		case [2]uint16{85, 10}: // confirm.select
			method(channel, 85, 11)
		case [2]uint16{60, 10}: // basic.qos
			f.u32()
			r.did <- fmt.Sprintf("prefetch %d, global %d", f.u16(), f.u8())
			method(channel, 60, 11)
		case [2]uint16{60, 20}: // basic.consume
			f.u16()
			queue, consumer := f.short(), f.short()
			r.did <- fmt.Sprintf("consume %s, flags %#b", queue, f.u8())
			method(channel, 60, 21, shortstr(consumer))
			for i, order := range r.orders[0] {
				method(channel, 60, 60, shortstr(consumer), u64(uint64(i+1)), []byte{0}, shortstr(""), shortstr(Name))
				content(order)
			}
			unanswered = len(r.orders[0])
			r.orders = r.orders[1:]
		case [2]uint16{60, 40}: // basic.publish
			f.u16()
			exchange, key := f.short(), f.short()
			published = fmt.Sprintf("publish to %q %s, flags %#b", exchange, key, f.u8())
		case [2]uint16{60, 80}: // basic.ack
			r.did <- "ack"
			unanswered--
			if unanswered == 0 && len(r.orders) > 0 {
				return
			}
		}
	}
}
