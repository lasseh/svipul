/*
 * svipul SNMP session logic
 *
 * Copyright (c) 2023 Telenor Norge AS
 * Author(s):
 *  - Kristian Lyngstøl <kly@kly.no>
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

// Package session is the SNMP side of svipul: GET and bulk walk against
// one target, on top of gosnmp.
package session

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"
	"github.com/lasseh/svipul"
	"github.com/lasseh/svipul/smierte"
)

// ErrNoAnswer is in the error of a request that got nothing back on a
// session where nothing has answered yet: the target may not be reachable
// this way at all.
var ErrNoAnswer = errors.New("no answer")

// Session is an SNMP connection to one target.
type Session struct {
	S         *gosnmp.GoSNMP
	Target    string
	Community string
	answered  bool // a request has been answered on this session
}

// unanswered marks the error of a request that got nothing back, as long
// as nothing has answered on the session.
func (s *Session) unanswered(err error) error {
	if s.answered {
		return err
	}
	return fmt.Errorf("%w (%w)", err, ErrNoAnswer)
}

// heard notes that a request was answered. A session that started with one
// try per request retries like any other from here: see NewSession.
func (s *Session) heard() {
	s.answered = true
	s.S.Retries = retries
}

// retries is how many times a request is sent again when nothing answers.
const retries = 1

func (s *Session) init(once bool) error {
	gs := gosnmp.GoSNMP{
		Port:               161,
		Transport:          "udp",
		Community:          s.Community,
		Version:            gosnmp.Version2c,
		Timeout:            time.Duration(3) * time.Second,
		Retries:            retries,
		ExponentialTimeout: true,
		MaxOids:            gosnmp.MaxOids,
	}
	if once {
		gs.Retries = 0
	}
	gs.Target = s.Target
	err := gs.Connect()
	if err != nil {
		return fmt.Errorf("snmp connect: %w", err)
	}
	s.S = &gs
	svipul.Debugf("%s: session to %s", s.Target, gs.Conn.RemoteAddr())
	return nil
}

// Finalize closes the connection.
func (s *Session) Finalize() {
	s.S.Conn.Close()
}

// maxOids is the most OIDs one request asks for (R8).
const maxOids = 50

// errTooBig is an agent that could not fit the answer in one packet.
var errTooBig = errors.New("the answer is too big")

// Get uses SNMP Get to fetch precise OIDs. It splits them into requests of
// up to maxOids. If the agent says that an answer would be too big, it is
// asked for half as many at a time from there on (D18).
func (s *Session) Get(nodes []smierte.Node, cb func(pdu gosnmp.SnmpPDU) error) error {
	if len(nodes) < 1 {
		return fmt.Errorf("refusing to carry out GET for 0 nodes")
	}
	oids := make([]string, 0, len(nodes))
	for _, a := range nodes {
		on := a.Numeric
		if a.Qualified != "" {
			on = a.Qualified
		}
		oids = append(oids, "."+on)
	}
	if oids[0] == "." {
		return fmt.Errorf("corrupt oid-lookup, probably a bug. oids[0] is blank: nodes: %#v", nodes)
	}
	runs := 0
	for size := maxOids; len(oids) > 0; runs++ {
		n := min(size, len(oids))
		err := s.get(oids[:n], cb)
		if errors.Is(err, errTooBig) {
			size = n / 2
			svipul.Debugf("%s: answer to a GET for %d oids is too big, asking for %d", s.Target, n, size)
			continue
		}
		if err != nil {
			return fmt.Errorf("oid get failed: %w", err)
		}
		oids = oids[n:]
	}
	svipul.Debugf("run for %d oids finished in %d iterations", len(nodes), runs)
	return nil
}

// responseError is the error an agent answered a request for oids with, and
// the OID it is about when the agent tells.
func responseError(r *gosnmp.SnmpPacket, oids []string) error {
	i := int(r.ErrorIndex)
	if len(oids) == 1 {
		i = 1
	}
	if i < 1 || i > len(oids) {
		return fmt.Errorf("response error: %s", r.Error)
	}
	return fmt.Errorf("response error: %s at %s", r.Error, oids[i-1])
}

func (s *Session) get(oids []string, cb func(pdu gosnmp.SnmpPDU) error) error {
	result, err := s.S.Get(oids)
	if err != nil {
		return fmt.Errorf("Get failed: %w", s.unanswered(err))
	}
	s.heard()
	if result.Error == gosnmp.TooBig && len(oids) > 1 {
		return errTooBig
	}
	if result.Error != gosnmp.NoError {
		return responseError(result, oids)
	}
	for _, pdu := range result.Variables {
		if pdu.Type == gosnmp.EndOfMibView {
			return fmt.Errorf("issues with pdu (oids: %v), type: %v, pdu: %v", oids, pdu.Type, pdu)
		} else if pdu.Type == gosnmp.NoSuchObject || pdu.Type == gosnmp.NoSuchInstance {
			svipul.Debugf("got no such object/no such instance when looking for oid. Ignoring. pdu: %v", pdu)
			continue
		}
		found := false
		for _, o := range oids {
			if strings.HasPrefix(pdu.Name, o) {
				found = true
				break
			}
		}
		if found {
			err = cb(pdu)
			if err != nil {
				return fmt.Errorf("callback returned error: %w", err)
			}
		} else {
			svipul.Logf("Invalid pdu returned? WAT: %s", pdu.Name)
		}

	}
	return nil
}

// column is one of the OIDs of a walk, and how far the walk has come.
type column struct {
	root string // walk what is below this
	last string // the last OID the agent gave, root before the first
	done bool   // there is nothing more below root
}

// BulkWalk uses SNMP GetBulk to fetch one or more column/table, calling cb
// for each pdu received.
//
// The agent answers with rounds of one value for each OID in the request,
// in the same order (RFC 3416, 4.2.3), so a value's place in the answer
// tells which column it is for. The answer may be cut short anywhere. A
// column that got nothing is asked for again from where it was.
func (s *Session) BulkWalk(nodes []smierte.Node, cb func(pdu gosnmp.SnmpPDU) error) error {
	open := make([]*column, 0, len(nodes))
	for _, a := range nodes {
		root := "." + a.WalkFrom()
		if root == "." {
			return fmt.Errorf("corrupt oid-lookup, probably a bug. An oid is blank: nodes: %#v", nodes)
		}
		open = append(open, &column{root: root, last: root})
	}
	iterations := 0
	hits := 0
	for ; len(open) > 0; iterations++ {
		asked := open[:min(maxOids, len(open))]
		oids := make([]string, 0, len(asked))
		for _, c := range asked {
			oids = append(oids, c.last)
		}
		result, err := s.S.GetBulk(oids, 0, 10)
		if err != nil {
			return fmt.Errorf("GetBulk failed after %d iterations: %w", iterations, s.unanswered(err))
		}
		s.heard()
		if result.Error != gosnmp.NoError {
			return responseError(result, oids)
		}
		// Without this the same question would be asked for ever.
		if len(result.Variables) == 0 {
			return fmt.Errorf("walk of %s answered without values", oids[0])
		}
		for i, pdu := range result.Variables {
			c := asked[i%len(asked)]
			if c.done {
				continue
			}
			if pdu.Type == gosnmp.NoSuchObject || pdu.Type == gosnmp.NoSuchInstance {
				return fmt.Errorf("walk issues with pdu, type: %v", pdu.Type)
			}
			if pdu.Type == gosnmp.EndOfMibView || !strings.HasPrefix(pdu.Name, c.root+".") {
				c.done = true
				continue
			}
			// Compared with what was asked for and not with the value
			// before it: an agent may have a few rows out of order and
			// still move forward.
			if asked := oids[i%len(asked)]; !after(pdu.Name, asked) {
				return fmt.Errorf("the agent does not move forward: %s does not come after %s", pdu.Name, asked)
			}
			c.last = pdu.Name
			if err := cb(pdu); err != nil {
				return fmt.Errorf("callback returned error: %w", err)
			}
			hits++
		}
		open = slices.DeleteFunc(open, func(c *column) bool { return c.done })
	}
	svipul.Debugf("BulkWalk for %d oids done in %d iterations with %d hits", len(nodes), iterations, hits)
	return nil
}

// after reports whether the OID a comes after b in the order an agent has
// them: .1.10 comes after .1.9, and .1.9.1 after .1.9.
func after(a, b string) bool {
	for a != "" && b != "" {
		var x, y string
		x, a, _ = strings.Cut(a, ".")
		y, b, _ = strings.Cut(b, ".")
		// No leading zeros, so a longer number is a bigger one.
		if c := cmp.Or(cmp.Compare(len(x), len(y)), cmp.Compare(x, y)); c != 0 {
			return c > 0
		}
	}
	return a != ""
}

// NewSession connects to target with the given community. With once, a
// request that gets no answer is not sent again, until something has
// answered: from then on the session retries like any other. That is for
// a target that may not be reachable this way at all (D10).
func NewSession(target, community string, once bool) (*Session, error) {
	var s Session
	s.Target = target
	s.Community = community
	err := s.init(once)
	if err != nil {
		return nil, err
	}
	return &s, nil
}
