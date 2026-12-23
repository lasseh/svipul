/*
 * svipul session tests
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

package session

import (
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"
	"github.com/lasseh/svipul/smierte"
)

// ifEntry is the table the tests read. The columns below it need no MIB:
// a Node that has only a Qualified name is asked for as it is.
const ifEntry = "1.3.6.1.2.1.2.2.1"

// agent is an SNMP agent on a loopback port. It has the value 1 for each of
// oids and answers GET and GETBULK for them as RFC 3416 says.
type agent struct {
	oids   []string                                        // in OID order, with a leading dot
	limit  int                                             // the most values in an answer to a GETBULK, 0 for no limit
	answer func(req *gosnmp.SnmpPacket) *gosnmp.SnmpPacket // instead of reply, if set; nil is no answer

	mu    sync.Mutex
	asked []int // the number of OIDs in each request
}

// table gives an agent that has rows rows in each of the columns 1 to
// columns of ifEntry.
func table(columns, rows int) *agent {
	a := &agent{}
	for c := range columns {
		for r := range rows {
			a.oids = append(a.oids, fmt.Sprintf(".%s.%d.%d", ifEntry, c+1, r+1))
		}
	}
	return a
}

// arcs is an OID as numbers, which compare in the order an agent has them.
func arcs(oid string) []int {
	parts := strings.Split(strings.TrimPrefix(oid, "."), ".")
	n := make([]int, 0, len(parts))
	for _, s := range parts {
		i, _ := strconv.Atoi(s)
		n = append(n, i)
	}
	return n
}

// reply is what a well-behaved agent answers.
func (a *agent) reply(req *gosnmp.SnmpPacket) *gosnmp.SnmpPacket {
	r := &gosnmp.SnmpPacket{}
	at := make([]string, len(req.Variables))
	for i, v := range req.Variables {
		at[i] = v.Name
	}
	if req.PDUType == gosnmp.GetRequest {
		for _, oid := range at {
			v := gosnmp.SnmpPDU{Name: oid, Type: gosnmp.NoSuchInstance}
			if slices.Contains(a.oids, oid) {
				v.Type, v.Value = gosnmp.Integer, 1
			}
			r.Variables = append(r.Variables, v)
		}
		return r
	}
	for range req.MaxRepetitions {
		for i := range at {
			if a.limit > 0 && len(r.Variables) == a.limit {
				return r
			}
			v := gosnmp.SnmpPDU{Name: at[i], Type: gosnmp.EndOfMibView}
			next, found := slices.BinarySearchFunc(a.oids, arcs(at[i]), func(o string, from []int) int {
				return slices.Compare(arcs(o), from)
			})
			if found {
				next++
			}
			if next < len(a.oids) {
				v = gosnmp.SnmpPDU{Name: a.oids[next], Type: gosnmp.Integer, Value: 1}
			}
			at[i] = v.Name
			r.Variables = append(r.Variables, v)
		}
	}
	return r
}

// session starts the agent and gives a session to it, set up as init does
// it but for the port.
func (a *agent) session(t *testing.T, once bool) *Session {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0") //nolint:noctx // loopback, closed when the test ends
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	if a.answer == nil {
		a.answer = a.reply
	}
	go func() {
		buf := make([]byte, 65535)
		dec := &gosnmp.GoSNMP{Version: gosnmp.Version2c, MaxOids: gosnmp.MaxOids}
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			req, err := dec.SnmpDecodePacket(slices.Clone(buf[:n]))
			if err != nil {
				t.Errorf("the agent cannot read a request: %v", err)
				continue
			}
			a.mu.Lock()
			a.asked = append(a.asked, len(req.Variables))
			a.mu.Unlock()
			r := a.answer(req)
			if r == nil {
				continue
			}
			r.Version, r.Community, r.PDUType, r.RequestID = req.Version, req.Community, gosnmp.GetResponse, req.RequestID
			b, err := r.MarshalMsg()
			if err != nil {
				t.Errorf("the agent cannot write an answer: %v", err)
				continue
			}
			if _, err := pc.WriteTo(b, from); err != nil {
				return
			}
		}
	}()
	s, err := NewSession("127.0.0.1", "public", once)
	if err != nil {
		t.Fatal(err)
	}
	s.Finalize() // it goes to port 161
	s.S.Port = uint16(pc.LocalAddr().(*net.UDPAddr).Port)
	if err := s.S.Connect(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Finalize)
	return s
}

// impatient makes s give up on an answer sooner, for the tests that get none.
func impatient(s *Session) *Session {
	s.S.Timeout = 50 * time.Millisecond
	s.S.ExponentialTimeout = false
	return s
}

// requests gives the number of OIDs in each request so far.
func (a *agent) requests() []int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.asked)
}

// columns gives a node for each of these columns of ifEntry.
func columns(cols ...int) []smierte.Node {
	nodes := make([]smierte.Node, 0, len(cols))
	for _, c := range cols {
		nodes = append(nodes, smierte.Node{Qualified: fmt.Sprintf("%s.%d", ifEntry, c)})
	}
	return nodes
}

// collect gives a callback that counts how often each OID comes.
func collect() (got map[string]int, cb func(gosnmp.SnmpPDU) error) {
	got = make(map[string]int)
	return got, func(pdu gosnmp.SnmpPDU) error {
		got[pdu.Name]++
		return nil
	}
}

// wantOnce fails the test unless got is each of oids once.
func wantOnce(t *testing.T, got map[string]int, oids []string) {
	t.Helper()
	for _, o := range oids {
		if got[o] != 1 {
			t.Errorf("%s came %d times, want once", o, got[o])
		}
	}
	if len(got) != len(oids) {
		t.Errorf("got %d values, want %d", len(got), len(oids))
	}
}

// instances gives a node for each value the agent has.
func (a *agent) instances() []smierte.Node {
	nodes := make([]smierte.Node, 0, len(a.oids))
	for _, o := range a.oids {
		nodes = append(nodes, smierte.Node{Qualified: o[1:]})
	}
	return nodes
}

// A GET asks for at most 50 OIDs at a time (R8), and leaves out what the
// agent does not have.
func TestGet(t *testing.T) {
	a := table(4, 30)
	s := a.session(t, false)
	got, cb := collect()
	nodes := append(a.instances(), smierte.Node{Qualified: ifEntry + ".1.999"})
	if err := s.Get(nodes, cb); err != nil {
		t.Fatal(err)
	}
	wantOnce(t, got, a.oids)
	if want := []int{50, 50, 21}; !slices.Equal(a.requests(), want) {
		t.Errorf("OIDs per request: %v, want %v", a.requests(), want)
	}
}

// A walk of a column gives its rows and no more, whether another column
// follows it or it is the last thing the agent has (G14).
func TestWalkColumn(t *testing.T) {
	for _, col := range []int{1, 2} {
		a := table(2, 35)
		s := a.session(t, false)
		got, cb := collect()
		if err := s.BulkWalk(columns(col), cb); err != nil {
			t.Fatal(err)
		}
		wantOnce(t, got, a.oids[(col-1)*35:col*35])
		if n := len(a.requests()); n != 4 {
			t.Errorf("column %d: %d requests for 35 rows, want 4", col, n)
		}
	}
}

// ErrNoAnswer is for a target nothing has answered from. Once it has
// answered, a request that is lost is an ordinary error (D15).
func TestErrNoAnswer(t *testing.T) {
	requests := map[string]func(*Session, func(gosnmp.SnmpPDU) error) error{
		"get":  func(s *Session, cb func(gosnmp.SnmpPDU) error) error { return s.Get(columns(1), cb) },
		"walk": func(s *Session, cb func(gosnmp.SnmpPDU) error) error { return s.BulkWalk(columns(1), cb) },
	}
	for name, request := range requests {
		t.Run(name, func(t *testing.T) {
			_, cb := collect()
			a := &agent{answer: func(*gosnmp.SnmpPacket) *gosnmp.SnmpPacket { return nil }}
			if err := request(impatient(a.session(t, false)), cb); !errors.Is(err, ErrNoAnswer) {
				t.Errorf("nothing answered: error is %v, want ErrNoAnswer", err)
			}
			if n := len(a.requests()); n != 2 {
				t.Errorf("%d requests sent, want 2: one and its retry", n)
			}

			a = &agent{answer: func(*gosnmp.SnmpPacket) *gosnmp.SnmpPacket { return nil }}
			s := impatient(a.session(t, true))
			if err := request(s, cb); !errors.Is(err, ErrNoAnswer) {
				t.Errorf("nothing answered: error is %v, want ErrNoAnswer", err)
			}
			if n := len(a.requests()); n != 1 {
				t.Errorf("%d requests sent on a session with one try, want 1", n)
			}

			// From the first answer on it retries like any other (D10).
			a = table(1, 1)
			answers := 1
			a.answer = func(req *gosnmp.SnmpPacket) *gosnmp.SnmpPacket {
				if answers == 0 {
					return nil
				}
				answers--
				return a.reply(req)
			}
			s = a.session(t, true)
			if err := s.Get(a.instances(), cb); err != nil {
				t.Fatal(err)
			}
			if err := request(impatient(s), cb); err == nil || errors.Is(err, ErrNoAnswer) {
				t.Errorf("the target went away: error is %v, want one that is not ErrNoAnswer", err)
			}
			if n := len(a.requests()); n != 3 {
				t.Errorf("%d requests sent, want 3: the one answered, one more and its retry", n)
			}
		})
	}
}

// An agent that cannot fit the answer in one packet is asked for less, and
// the rest of the order starts from what it could take (D18).
func TestGetTooBig(t *testing.T) {
	a := table(4, 30)
	a.answer = func(req *gosnmp.SnmpPacket) *gosnmp.SnmpPacket {
		if len(req.Variables) > 20 {
			return &gosnmp.SnmpPacket{Error: gosnmp.TooBig}
		}
		return a.reply(req)
	}
	s := a.session(t, false)
	got, cb := collect()
	if err := s.Get(a.instances(), cb); err != nil {
		t.Fatal(err)
	}
	wantOnce(t, got, a.oids)
	if want := []int{50, 25, 12, 12, 12, 12, 12, 12, 12, 12, 12, 12}; !slices.Equal(a.requests(), want) {
		t.Errorf("OIDs per request: %v, want %v", a.requests(), want)
	}
}

// An error the agent answers with fails the order and says which OID it is
// about.
func TestGetErrorNamesTheOID(t *testing.T) {
	tests := []struct {
		name  string
		err   gosnmp.SNMPError
		index uint8
		oids  int
		want  string
	}{
		{"index given", gosnmp.GenErr, 3, 5, "GenErr at ." + ifEntry + ".1.3"},
		{"no index", gosnmp.GenErr, 0, 5, "GenErr"},
		{"index past the end", gosnmp.GenErr, 6, 5, "GenErr"},
		{"too big, and nothing left to split", gosnmp.TooBig, 0, 1, "TooBig at ." + ifEntry + ".1.1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := table(1, tc.oids)
			a.answer = func(*gosnmp.SnmpPacket) *gosnmp.SnmpPacket {
				return &gosnmp.SnmpPacket{Error: tc.err, ErrorIndex: tc.index}
			}
			_, cb := collect()
			err := a.session(t, false).Get(a.instances(), cb)
			if err == nil || !strings.HasSuffix(err.Error(), "response error: "+tc.want) {
				t.Errorf("error is %v, want one that ends in %q", err, tc.want)
			}
			if n := len(a.requests()); n != 1 {
				t.Errorf("%d requests sent, want 1", n)
			}
		})
	}
}

// A walk of several OIDs gives every value below them, and asks for none
// twice.
func TestWalkSeveral(t *testing.T) {
	const cols, rows = 16, 48
	all := make([]int, 0, cols)
	for c := range cols {
		all = append(all, c+1)
	}
	tests := []struct {
		name     string
		nodes    []smierte.Node
		limit    int // on the values in an answer
		want     int // different values
		requests int // 0 is any number
	}{
		{"columns next to each other", columns(all...), 0, cols * rows, 5},
		{"columns apart", columns(1, 3, 5, 7), 0, 4 * rows, 5},
		{"answers with fewer values than columns", columns(1, 3, 5, 7), 3, 4 * rows, 0},
		{"a table and a column of it", append(columns(5), smierte.Node{Qualified: ifEntry}), 0, cols * rows, 0},
		{"a column and its table", append([]smierte.Node{{Qualified: ifEntry}}, columns(5)...), 0, cols * rows, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := table(cols, rows)
			a.limit = tc.limit
			got, cb := collect()
			if err := a.session(t, false).BulkWalk(tc.nodes, cb); err != nil {
				t.Fatal(err)
			}
			if len(got) != tc.want {
				t.Errorf("got %d different values, want %d", len(got), tc.want)
			}
			if n := len(a.requests()); tc.requests > 0 && n != tc.requests {
				t.Errorf("%d requests, want %d", n, tc.requests)
			}
		})
	}
}

// More OIDs than fit in one request are walked in turns.
func TestWalkManyColumns(t *testing.T) {
	a := table(70, 3)
	all := make([]int, 0, 70)
	for c := range 70 {
		all = append(all, c+1)
	}
	got, cb := collect()
	if err := a.session(t, false).BulkWalk(columns(all...), cb); err != nil {
		t.Fatal(err)
	}
	wantOnce(t, got, a.oids)
	if n := slices.Max(a.requests()); n > 50 {
		t.Errorf("a request had %d OIDs, want at most 50", n)
	}
}

// An agent that does not move forward would be asked for ever, holding the
// listener and the target. The walk fails instead.
func TestWalkFails(t *testing.T) {
	one := func(v gosnmp.SnmpPDU) *gosnmp.SnmpPacket {
		return &gosnmp.SnmpPacket{Variables: []gosnmp.SnmpPDU{v}}
	}
	tests := []struct {
		name   string
		answer *gosnmp.SnmpPacket // from the second request on
		want   string
	}{
		{
			"the same value again",
			one(gosnmp.SnmpPDU{Name: "." + ifEntry + ".1.10", Type: gosnmp.Integer, Value: 1}),
			"does not come after ." + ifEntry + ".1.10",
		},
		{
			"an earlier value, later as text",
			one(gosnmp.SnmpPDU{Name: "." + ifEntry + ".1.9", Type: gosnmp.Integer, Value: 1}),
			"does not come after ." + ifEntry + ".1.10",
		},
		{"no values and no error", &gosnmp.SnmpPacket{}, "without values"},
		{"an error", &gosnmp.SnmpPacket{Error: gosnmp.GenErr, ErrorIndex: 1}, "GenErr at ." + ifEntry + ".1.10"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := table(1, 35)
			a.answer = func(req *gosnmp.SnmpPacket) *gosnmp.SnmpPacket {
				if len(a.requests()) == 1 {
					return a.reply(req)
				}
				return tc.answer
			}
			_, cb := collect()
			s := a.session(t, false)
			// Without a check in BulkWalk only this ends the walk.
			stop := time.AfterFunc(2*time.Second, s.Finalize)
			defer stop.Stop()
			err := s.BulkWalk(columns(1), cb)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error is %v, want one with %q", err, tc.want)
			}
		})
	}
}
