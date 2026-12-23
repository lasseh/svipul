/*
 * svipul map
 *
 * Copyright (c) 2022 Telenor Norge AS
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

// Package omap maps a table's index to one of its columns and back, e.g.
// ifIndex to ifName.
package omap

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gosnmp/gosnmp"
	"github.com/lasseh/svipul"
	"github.com/lasseh/svipul/smierte"
)

// DefaultKey is the column a map is built from when an order names none.
const DefaultKey = "ifName"

// OMap is a two-way map of index to name, the typical case is ifIndex to
// ifName, but can be anything.
type OMap struct {
	idxToName map[string]string
	nameToIdx map[string]string
	Oid       smierte.Node // OID used to build the map, e.g.: ifName
	Timestamp time.Time    // When was the map created?
}

// Name returns the name of the element with index idx, or "" if the map
// has no such element.
func (m *OMap) Name(idx string) string {
	return m.idxToName[idx]
}

// Indexes returns the index of every element whose name matches at least
// one of patterns. The patterns are regular expressions and are not
// anchored. The order of the result is not defined.
func (m *OMap) Indexes(patterns []string) ([]string, error) {
	res := make([]*regexp.Regexp, 0, len(patterns))
	for _, p := range patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("invalid element pattern %q: %w", p, err)
		}
		res = append(res, re)
	}
	var idxs []string
	for name, idx := range m.nameToIdx {
		for _, re := range res {
			if re.MatchString(name) {
				idxs = append(idxs, idx)
				break
			}
		}
	}
	return idxs, nil
}

// Cache holds the maps built so far, per target and key column. Every
// worker shares one. Its zero value is ready for use.
type Cache struct {
	mu   sync.Mutex
	maps map[string]map[string]*OMap
}

// Get returns the map for target and key. It builds the map through w if
// there is none, or if the one it has is older than MaxMapAge. A map with
// nothing in it is not kept.
func (c *Cache) Get(target, key string, w Walker) (*OMap, error) {
	c.mu.Lock()
	m := c.maps[target][key]
	if m != nil && time.Since(m.Timestamp) > svipul.Config.MaxMapAge {
		svipul.Logf("Deleting aged out omap for %s", target)
		delete(c.maps[target], key)
		m = nil
	}
	c.mu.Unlock()
	if m != nil {
		return m, nil
	}
	// Not under c.mu: the walk is slow, and the host lock already keeps
	// other workers off this target.
	m, err := BuildOMap(w, key)
	if err != nil {
		return nil, fmt.Errorf("failed to build map on %s: %w", key, err)
	}
	// The device may have answered while it was starting. Kept, the empty
	// map would match nothing until it aged out. For a device that has no
	// such rows this costs one short walk per order.
	if len(m.idxToName) == 0 {
		return m, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.maps == nil {
		c.maps = make(map[string]map[string]*OMap)
	}
	if c.maps[target] == nil {
		c.maps[target] = make(map[string]*OMap)
	}
	c.maps[target][key] = m
	return m, nil
}

// Clear drops the map for a target/key combo. If the key is blank, ALL
// maps for that target are dropped.
func (c *Cache) Clear(target, key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if key == "" {
		svipul.Logf("Deleting all maps for %s on request", target)
		delete(c.maps, target)
		return
	}
	if c.maps[target] != nil {
		svipul.Logf("Deleting `%s'-map for %s on request", key, target)
		delete(c.maps[target], key)
		return
	}
	svipul.Logf("Map `%s' for %s not found while trying to clear chache. Nothing to do. Wohoo!", key, target)
}

// Walker is an interface for performing a BulkWalk, without having to
// worry about the underlying session. Today, only the session-subpackage
// and session.Session type implements it. It's tied to both a Node and a
// gosnmp.SnmpPDU type, so it is SNMP-only. That is why it lives here, with
// its one user, and not in the root package that all collectors share.
type Walker interface {
	BulkWalk(node []smierte.Node, cb func(pdu gosnmp.SnmpPDU) error) error
}

// BuildOMap walks the column oid through w and returns the map built from
// what came back.
func BuildOMap(w Walker, oid string) (*OMap, error) {
	m := &OMap{}
	var err error
	m.idxToName = make(map[string]string)
	m.nameToIdx = make(map[string]string)
	m.Timestamp = time.Now()
	m.Oid, err = smierte.Lookup(oid)
	if err != nil {
		return nil, fmt.Errorf("lookup of oid %s failed: %w", oid, err)
	}
	err = w.BulkWalk([]smierte.Node{m.Oid}, m.walkCB)
	since := time.Since(m.Timestamp).Round(time.Millisecond * 100)
	if err == nil {
		svipul.Debugf("omap built with %d elements in %s", len(m.idxToName), since.String())
	}
	return m, err
}

// index is what follows the key column in the OID of pdu, and whether pdu
// is in that column at all. It does not go by the MIBs: a key they do not
// cover works the same.
func (m *OMap) index(pdu gosnmp.SnmpPDU) (string, bool) {
	return strings.CutPrefix(pdu.Name, "."+m.Oid.WalkFrom()+".")
}

// IsKey says whether n is the key column.
func (m *OMap) IsKey(n smierte.Node) bool { //nolint:gocritic // hugeParam: for slices.ContainsFunc
	return n.WalkFrom() == m.Oid.WalkFrom()
}

// elementName is a value of the key column as the name of an element, and
// whether it can be one.
func elementName(value any) (string, bool) {
	switch v := value.(type) {
	case string:
		return v, true
	case []byte:
		// The NUL that ends a C string is not part of the name.
		return strings.TrimRight(string(v), "\x00"), true
	}
	return "", false
}

// ErrStale is in the error Check gives for a map that no longer fits the
// device.
var ErrStale = errors.New("the map is out of date")

// Check compares pdu with the map, and says whether it is a value of the key
// column. If it is and its index had another name when the map was built, the
// device has given its rows new indexes, and every name in the map is in
// doubt.
func (m *OMap) Check(pdu gosnmp.SnmpPDU) (isKey bool, err error) {
	idx, isKey := m.index(pdu)
	was, known := m.idxToName[idx]
	is, ok := elementName(pdu.Value)
	if !known || !ok || is == was {
		return isKey, nil
	}
	return isKey, fmt.Errorf("%w: index %s was %q and is %q", ErrStale, idx, was, is)
}

func (m *OMap) walkCB(pdu gosnmp.SnmpPDU) error {
	idx, ok := m.index(pdu)
	if !ok {
		return fmt.Errorf("%s is not in the key column %s", pdu.Name, m.Oid.Key)
	}
	ifN, ok := elementName(pdu.Value)
	if !ok {
		return fmt.Errorf("key column %s has a non-string value at %s: %T", m.Oid.Key, pdu.Name, pdu.Value)
	}
	m.idxToName[idx] = ifN
	m.nameToIdx[ifN] = idx
	return nil
}
