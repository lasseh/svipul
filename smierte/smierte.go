/*
 * svipul smi-pain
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

/*
Package smierte handles loading MIB files and modules (SMI)-stuff. The name
is a play on SMI and smerte (pain), because this is such a painful process.

While this is based on gosmi, we should try to hide as much as that as
possible because it's not unlikely that it'll be switched.
*/
package smierte

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/lasseh/svipul"
	"github.com/sleepinggenius2/gosmi"
	"github.com/sleepinggenius2/gosmi/models"
	"github.com/sleepinggenius2/gosmi/types"
)

// Node is a rendered SMI node, e.g.: the result of a lookup.
type Node struct {
	Key       string // original input key, kept for posterity
	Name      string // sysName
	Numeric   string // 1.3.6.1.2.1.1.5 // root, no leading dot
	Qualified string // 1.3.6.1.2.1.1.5.0 // "full", with index, no leading dot
	Lookedup  bool   // True if key was not a pure OID
	typ       *models.Type
	leaf      bool // a column or a scalar: what follows it is an index
}

// lock is held around gosmi: it fills in parts of its tree the first time
// a node is looked up, so it is not safe from several workers at once.
var lock sync.Mutex

var numericOID = regexp.MustCompile("^[0-9.]+$")

// Init loads MIB files from disk and a hard-coded list of modules.
func Init(inmodules, paths []string) error {
	gosmi.Init()

	for _, path := range paths {
		svipul.Debugf("mib path added: %s", path)
		gosmi.AppendPath(path)
	}
	loaded := 0
	var modules []string
	for _, module := range inmodules {
		moduleName, err := gosmi.LoadModule(module)
		if err != nil {
			// gosmi drops a path that does not exist without a word, so
			// name the paths: a wrong MibPaths looks like a missing module.
			return fmt.Errorf("module load for %s failed (MibPaths %v): %w", module, paths, err)
		}
		modules = append(modules, moduleName)
		loaded++
	}
	svipul.Debugf("Loaded SMI modules: %s", strings.Join(modules, ", "))
	svipul.Logf("Loaded %d SMI modules", loaded)
	return nil
}

// Lookup looks up an oid, either a name (sysName, sysName.0) or numbers,
// with or without a leading dot. Numbers that are not in the loaded MIBs
// give the nearest parent that is.
//
// There is no cache in front of gosmi. A lookup is well under a
// microsecond (BenchmarkLookup), nothing next to an SNMP round trip, and
// every PDU name is looked up, so a cache grows by one entry per instance
// the devices have.
func Lookup(item string) (Node, error) {
	var ret Node
	ret.Key = item
	match := numericOID.MatchString(item)
	lock.Lock()
	defer lock.Unlock()
	var err error
	var n gosmi.SmiNode
	endy := ""
	if match {
		var oid types.Oid
		oid, err = types.OidFromString(item)
		if err != nil {
			return ret, fmt.Errorf("unable to resolve OID to string: %w", err)
		}
		ret.Lookedup = false
		n, err = gosmi.GetNodeByOID(oid)
	} else {
		ret.Lookedup = true
		// This is to allow looking up sysName.0 - it's probably
		// not very close to perfect.
		splitty := strings.Split(item, ".")
		n, err = gosmi.GetNode(splitty[0])
		if len(splitty) > 1 {
			endy = "." + strings.Join(splitty[1:], ".")
		}
	}
	if err != nil {
		return ret, fmt.Errorf("gosmi.GetNode failed: %w", err)
	}
	ret.Numeric = n.RenderNumeric()
	ret.Qualified = ret.Numeric + endy
	ret.Name = n.Render(types.RenderName)
	ret.typ = n.Type
	ret.leaf = n.Kind == types.NodeColumn || n.Kind == types.NodeScalar
	if match {
		index := 0
		if item[0] == '.' {
			index++
		}
		ret.Qualified = item[index:]
	}
	return ret, nil
}

// Index is what follows the node's own OID in what was looked up: "0" for
// sysName.0, "501" for ifName.501, and blank when nothing follows. For an
// OID outside the loaded MIBs it is everything below the parent that was
// found.
func (n *Node) Index() string {
	return strings.TrimPrefix(strings.TrimPrefix(n.Qualified, n.Numeric), ".")
}

// WalkFrom is the OID a walk for this node starts at, with no leading dot.
// For a column or a scalar that is the node itself, whatever index was
// given: sysName.0 and ifName.501 walk as they always have. For anything
// else it is the OID as it was asked for. The node may then be no more
// than the nearest parent we have a MIB for, and walking from there is
// far more than was ordered.
func (n *Node) WalkFrom() string {
	if n.leaf {
		return n.Numeric
	}
	return n.Qualified
}

// Value decodes v, a value as gosnmp hands it over for this node.
//
// The decoding is a bit finnicky. We only want to use the "formatted"
// stuff for types that require rendering, while numbers should be left
// intact. And then there's OctetString where we DO want to use DisplayHint
// if present. If it isn't present, text stays text, because the default
// (hex) is atrocious for text, and anything else gets that default (G19).
func (n *Node) Value(v any) any {
	if n.typ == nil {
		return v
	}
	// On the wire BITS are bytes and an enum is an integer, and gosmi
	// gets both wrong when the two do not agree with the MIB.
	_, octets := v.([]byte)
	switch {
	case n.typ.BaseType == types.BaseTypeEnum && octets:
		// BITS from a textual convention (LacpState), which gosmi
		// calls an enum and formats to a blank. It has the names
		// of the bits but not their numbers, so this is the hex of
		// the bytes without names, which beats the wrong names.
		return models.GetBitsFormatted(v, models.FormatAll).Formatted
	case n.typ.BaseType == types.BaseTypeBits && !octets:
		// A device that sends something else for BITS. gosmi panics
		// on it, and that would take every worker down.
		return v
	}
	foo := n.typ.FormatValue(v)
	switch n.typ.BaseType {
	case types.BaseTypeObjectIdentifier:
		// gosmi has nothing for OIDs and formats them to a blank.
		// gosnmp already gives them as text.
		return v
	case types.BaseTypeUnknown, types.BaseTypeEnum, types.BaseTypeBits, types.BaseTypePointer:
		return foo.Formatted
	case types.BaseTypeOctetString:
		if n.typ.Format != "" {
			return foo.Formatted
		}
		switch raw := foo.Raw.(type) {
		case string:
			return raw
		case []uint8:
			// Text such as hrSWInstalledName stays text. Other
			// bytes, such as the MAC in lldpRemChassisId, get
			// gosmi's hex: as a string, JSON would turn them into
			// U+FFFD (G19).
			if text(raw) {
				return string(raw)
			}
			return foo.Formatted
		default:
			return foo.Formatted
		}
	default:
		return v
	}
}

// text tells whether b reads as text: valid UTF-8, every rune printable or
// white space. A control character fails it, the NUL that ends a C string
// included. net-snmp makes the same test per byte, ASCII only, so it
// shows non-ASCII text as Hex-STRING where this keeps it. Six printable
// bytes of a MAC address still pass. Ranging over bytes that are not UTF-8
// gives U+FFFD, which is printable, so validity is checked first.
func text(b []byte) bool {
	return utf8.Valid(b) && !bytes.ContainsFunc(b, func(r rune) bool {
		return !unicode.IsPrint(r) && !unicode.IsSpace(r)
	})
}
