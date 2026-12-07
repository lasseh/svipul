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
	"errors"
	"fmt"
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

// Get uses SNMP Get to fetch precise OIDs. it will split it into
// multiple requests if there are more nodes than max-oids.
func (s *Session) Get(nodes []smierte.Node, cb func(pdu gosnmp.SnmpPDU) error) error {
	if len(nodes) < 1 {
		return fmt.Errorf("refusing to carry out GET for 0 nodes")
	}
	oids := make([]string, 0, len(nodes))
	originals := make([]string, 0, len(nodes))
	for _, a := range nodes {
		on := a.Numeric
		if a.Qualified != "" {
			on = a.Qualified
		}
		numeric := fmt.Sprintf(".%s", on)
		oids = append(oids, numeric)
		originals = append(originals, numeric)
	}
	if len(oids) < 1 || oids[0] == "." || originals[0] == "." {
		return fmt.Errorf("corrupt oid-lookup, probably a bug. oids[0] is blank: nodes: %#v", nodes)
	}
	runs := 0
	for i := 0; i < len(oids); i += 50 {
		end := min(i+50, len(oids))
		err := s.get(oids[i:end], cb)
		if err != nil {
			return fmt.Errorf("oid get failed: %w", err)
		}
		runs++
	}
	svipul.Debugf("run for %d oids finished in %d iterations", len(oids), runs)
	return nil
}

func (s *Session) get(oids []string, cb func(pdu gosnmp.SnmpPDU) error) error {
	originals := oids
	result, err := s.S.Get(oids)
	if err != nil {
		return fmt.Errorf("Get failed: %w", s.unanswered(err))
	}
	s.heard()
	if result.Error != gosnmp.NoError {
		return fmt.Errorf("response error: %s", result.Error)
	}
	for _, pdu := range result.Variables {
		if pdu.Type == gosnmp.EndOfMibView {
			return fmt.Errorf("issues with pdu (oids: %v), type: %v, pdu: %v", oids, pdu.Type, pdu)
		} else if pdu.Type == gosnmp.NoSuchObject || pdu.Type == gosnmp.NoSuchInstance {
			svipul.Debugf("got no such object/no such instance when looking for oid. Ignoring. pdu: %v", pdu)
			continue
		}
		found := false
		for _, o := range originals {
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

// BulkWalk uses SNMP GetBulk to fetch one or more column/table, calling cb
// for each pdu received.
func (s *Session) BulkWalk(nodes []smierte.Node, cb func(pdu gosnmp.SnmpPDU) error) error {
	oids := make([]string, 0, len(nodes))
	originals := make([]string, 0, len(nodes))
	for _, a := range nodes {
		numeric := fmt.Sprintf(".%s", a.WalkFrom())
		oids = append(oids, numeric)
		originals = append(originals, numeric)
	}
	iterations := 0
	misses := 0
	hits := 0
	if oids[0] == "." || originals[0] == "." {
		return fmt.Errorf("corrupt oid-lookup, probably a bug. oids[0] is blank")
	}
	for ; len(oids) > 0; iterations++ {
		revmap := make(map[string]string)
		result, err := s.S.GetBulk(oids, 0, 10)
		if err != nil {
			return fmt.Errorf("GetBulk failed after %d iterations: %w", iterations, s.unanswered(err))
		}
		s.heard()
		oids = make([]string, 0, 5)
		if result.Error != gosnmp.NoError {
			return fmt.Errorf("response error: %s", result.Error)
		}
		for _, pdu := range result.Variables {
			if pdu.Type == gosnmp.EndOfMibView {
				// The agent has nothing after this OID: the column is done.
				continue
			}
			if pdu.Type == gosnmp.NoSuchObject || pdu.Type == gosnmp.NoSuchInstance {
				return fmt.Errorf("walk issues with pdu, type: %v", pdu.Type)
			}
			found := false
			for _, o := range originals {
				if strings.HasPrefix(pdu.Name, o+".") {
					found = true
					revmap[o] = pdu.Name
					break
				}
			}
			if !found {
				misses++
			} else {
				err = cb(pdu)
				if err != nil {
					return fmt.Errorf("callback returned error: %w", err)
				}
				hits++
			}
		}
		for _, r := range revmap {
			oids = append(oids, r)
		}
	}
	svipul.Debugf("BulkWalk for %d oids done in %d iterations with %d misses and %d hits", len(nodes), iterations, misses, hits)
	return nil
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
