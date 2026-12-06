/*
 * svipul snmp address family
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

package snmp

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/gosnmp/gosnmp"
	"github.com/lasseh/svipul"

	"github.com/lasseh/svipul/session"
	"github.com/lasseh/svipul/smierte"
)

// lookupTimeout bounds the lookup of a target name. It is done inside the
// host lock, and the dial that did it before had this limit.
const lookupTimeout = 3 * time.Second

// open gives the session an order is carried out over. A target that is a
// name with both address families is asked over IPv6 first, and over IPv4
// if that gets no answer. The worker remembers the silence, and goes
// straight to IPv4 for that target after it (D10). Any other target is
// left to the dialer.
func (e *Engine) open(target, community string) (Session, error) {
	v6, v4, both := e.families(target)
	if !both {
		return e.connect(target, community, false)
	}
	if e.wasSilent6(target) {
		svipul.Debugf("%s: over IPv4 (%s), IPv6 gave no answer earlier", target, v4)
		return e.connect(v4.String(), community, false)
	}
	over4 := func() (Session, error) {
		e.mu.Lock()
		if e.silent6 == nil {
			e.silent6 = make(map[string]time.Time)
		}
		e.silent6[target] = time.Now()
		e.mu.Unlock()
		svipul.Logf("%s: no answer over IPv6 (%s), using IPv4 (%s)", target, v6, v4)
		return e.connect(v4.String(), community, false)
	}
	sess, err := e.connect(v6.String(), community, true)
	if err != nil {
		// Not even a socket: this host has no IPv6 route, say.
		return over4()
	}
	svipul.Debugf("%s: over IPv6 (%s)", target, v6)
	return &v6first{Session: sess, over4: over4}, nil
}

// wasSilent6 says whether the target gave no answer over IPv6 less than
// MaxMapAge ago. The silence is a cache with the age limit the maps have.
func (e *Engine) wasSilent6(target string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	at, silent := e.silent6[target]
	if silent && time.Since(at) > svipul.Config.MaxMapAge {
		delete(e.silent6, target)
		return false
	}
	return silent
}

// forgetSilent6 makes the next order for the target try IPv6 again.
func (e *Engine) forgetSilent6(target string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.silent6, target)
}

// v6first is the session of an order for a target with both address
// families. It starts over IPv6. If a request gets nothing back before
// anything has answered there, it moves to IPv4 and sends that request
// again.
type v6first struct {
	Session                         // the one in use
	over4   func() (Session, error) // opens the IPv4 one; nil once it is in use
}

func (s *v6first) Get(nodes []smierte.Node, cb func(gosnmp.SnmpPDU) error) error {
	return s.send(func(over Session) error { return over.Get(nodes, cb) })
}

func (s *v6first) BulkWalk(nodes []smierte.Node, cb func(gosnmp.SnmpPDU) error) error {
	return s.send(func(over Session) error { return over.BulkWalk(nodes, cb) })
}

// send sends a request, a Get or a BulkWalk. session.ErrNoAnswer is what
// says that nothing has answered over IPv6, so no value has reached the
// request's callback either. An agent that answers with an error has
// answered: that error is the order's.
func (s *v6first) send(req func(over Session) error) error {
	err := req(s.Session)
	if s.over4 == nil || !errors.Is(err, session.ErrNoAnswer) {
		return err
	}
	v4, err := s.over4()
	s.over4 = nil
	if err != nil {
		return err
	}
	s.Finalize() // the IPv6 one
	s.Session = v4
	return req(v4)
}

// families gives the first address of each family a target name has, and
// whether it has both. An address is not looked up: the issuer chose.
func (e *Engine) families(target string) (v6, v4 netip.Addr, both bool) {
	if !svipul.Config.IPv6First {
		return v6, v4, false
	}
	if _, err := netip.ParseAddr(target); err == nil {
		return v6, v4, false
	}
	resolve := e.Resolve
	if resolve == nil {
		resolve = func(name string) ([]netip.Addr, error) {
			ctx, cancel := context.WithTimeout(context.Background(), lookupTimeout)
			defer cancel()
			return net.DefaultResolver.LookupNetIP(ctx, "ip", name)
		}
	}
	// A name that does not resolve is the dialer's to complain about.
	addrs, _ := resolve(target)
	for _, a := range addrs {
		a = a.Unmap()
		if a.Is4() && !v4.IsValid() {
			v4 = a
		}
		if a.Is6() && !v6.IsValid() {
			v6 = a
		}
	}
	return v6, v4, v6.IsValid() && v4.IsValid()
}
