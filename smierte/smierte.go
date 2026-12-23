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

While this is based on gomib, we should try to hide as much as that as
possible because it's not unlikely that it'll be switched. It was once:
until December 2026 this was gosmi.
*/
package smierte

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gosnmp/gomib"
	"github.com/gosnmp/gomib/mib"
	"github.com/lasseh/svipul"
)

// Node is a rendered SMI node, e.g.: the result of a lookup.
type Node struct {
	Key       string      // original input key, kept for posterity
	Name      string      // sysName
	Numeric   string      // 1.3.6.1.2.1.1.5 // root, no leading dot
	Qualified string      // 1.3.6.1.2.1.1.5.0 // "full", with index, no leading dot
	Lookedup  bool        // True if key was not a pure OID
	obj       *mib.Object // nil for a node that is no OBJECT-TYPE
	leaf      bool        // a column or a scalar: what follows it is an index
}

// mibs is every module Init loaded. gomib does not change it after the
// load, so all the workers read it at once without a lock.
var mibs *mib.Mib

var numericOID = regexp.MustCompile("^[0-9.]+$")

// Init loads MIB files from disk and a hard-coded list of modules.
//
// The paths are searched first, in order, then the places net-snmp and
// libsmi keep MIBs and SMIPATH. A path that does not exist is skipped, as
// gosmi did: of the two defaults, mibs/modules is relative to where the
// worker was started, and only an installed worker has
// /usr/share/svipul/mibs.
func Init(inmodules, paths []string) error {
	var sources []gomib.Source
	for _, path := range paths {
		src, err := gomib.Dir(path)
		if errors.Is(err, fs.ErrNotExist) {
			svipul.Logf("mib path %s does not exist, skipped", path)
			continue
		}
		if err != nil {
			return fmt.Errorf("mib path %s: %w", path, err)
		}
		svipul.Debugf("mib path added: %s", path)
		sources = append(sources, src)
	}
	m, err := gomib.Load(context.Background(),
		gomib.WithSource(sources...),
		gomib.WithSystemPaths(),
		gomib.WithModules(inmodules...))
	if err != nil {
		// gomib's error names the modules it did not find; name the paths
		// too, since a wrong MibPaths looks like a missing module.
		return fmt.Errorf("module load failed (MibPaths %v): %w", paths, err)
	}
	mibs = m
	svipul.Debugf("Loaded SMI modules: %s", strings.Join(inmodules, ", "))
	svipul.Logf("Loaded %d SMI modules", len(inmodules))
	return nil
}

// Lookup looks up an oid, either a name (sysName, sysName.0) or numbers,
// with or without a leading dot. Numbers that are not in the loaded MIBs
// give the nearest parent that is, and fail if none is: gomib has no
// node for ccitt (0) or joint-iso-ccitt (2).
//
// There is no cache in front of gomib. A lookup is well under a
// microsecond (BenchmarkLookup), nothing next to an SNMP round trip, and
// every PDU name is looked up, so a cache grows by one entry per instance
// the devices have.
func Lookup(item string) (Node, error) {
	var ret Node
	ret.Key = item
	match := numericOID.MatchString(item)
	var n *mib.Node
	endy := ""
	if match {
		oid, err := mib.ParseOID(item)
		if err != nil {
			return ret, fmt.Errorf("unable to resolve OID to string: %w", err)
		}
		ret.Lookedup = false
		n = mibs.LongestPrefixByOID(oid)
	} else {
		ret.Lookedup = true
		// This is to allow looking up sysName.0 - it's probably
		// not very close to perfect.
		splitty := strings.Split(item, ".")
		n = mibs.Node(splitty[0])
		if len(splitty) > 1 {
			endy = "." + strings.Join(splitty[1:], ".")
		}
	}
	// The root has no name: then nothing loaded covers a numeric OID.
	if n == nil || n.IsRoot() {
		return ret, fmt.Errorf("no MIB node for %s", item)
	}
	ret.Numeric = n.OID().String()
	ret.Qualified = ret.Numeric + endy
	ret.Name = n.Name()
	ret.obj = n.Object()
	ret.leaf = n.Kind() == mib.KindColumn || n.Kind() == mib.KindScalar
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
//
// The forms are the ones gosmi gave: up(1), 80[pause(0)], 2C 6B F5 DA 22
// C0. A value whose Go type does not fit the MIB, BITS sent as an integer
// say, is passed on as it came. Everything else is a number, an IpAddress
// or an OID, which gosnmp already gives in the form we send.
func (n *Node) Value(v any) any {
	if n.obj == nil || n.obj.Type() == nil {
		// No MIB says what this is, so all there is to go by is the bytes.
		if b, ok := v.([]byte); ok {
			return textOrHex(b)
		}
		return v
	}
	switch n.obj.Type().EffectiveBase() {
	case mib.BaseBits:
		if b, ok := v.([]byte); ok {
			return bits(b, n.obj.EffectiveBits())
		}
	case mib.BaseOctetString, mib.BaseOpaque:
		b, ok := v.([]byte)
		if !ok {
			return v
		}
		if n.obj.EffectiveDisplayHint() != "" {
			if s, ok := n.obj.FormatOctets(b, mib.HexLower); ok {
				// Only a hint for text leaves a NUL in: the one that
				// ends a C string. It is no part of the text, and
				// Postgres takes no string that has one (D20).
				return strings.TrimRight(s, "\x00")
			}
			return hex(b) // a hint that does not fit an OCTET STRING
		}
		// Text such as hrSWInstalledName stays text. Other bytes, such
		// as the MAC in lldpRemChassisId, get hex: as a string, JSON
		// would turn them into U+FFFD (G19).
		if s, ok := address(n.obj.Type(), b); ok && !text(b) {
			return s
		}
		return textOrHex(b)
	default:
		if i, ok := v.(int); ok {
			if enums := n.obj.EffectiveEnums(); len(enums) > 0 {
				return label(enums, int64(i))
			}
		}
	}
	return v
}

// maxBits is the most bytes bits gives names for. BITS are a few bytes in
// every MIB. A name for each bit is about 130 times the size of the value,
// and an agent can send a packet full of them.
const maxBits = 64

// bits gives the bytes in hex and the names of the bits that are set:
// 80[pause(0)]. Bit 0 is the high bit of the first byte.
func bits(b []byte, named []mib.NamedValue) string {
	if len(b) == 0 {
		return ""
	}
	if len(b) > maxBits {
		return hex(b)
	}
	var set []string
	for i := range 8 * len(b) {
		if b[i/8]&(0x80>>(i%8)) != 0 {
			set = append(set, label(named, int64(i)))
		}
	}
	return hex(b) + "[" + strings.Join(set, " ") + "]"
}

// label is the name of v with v after it, up(1), or unknown(9) when the
// MIB has no name for v.
func label(named []mib.NamedValue, v int64) string {
	name := "unknown"
	for _, nv := range named {
		if nv.Value == v {
			name = nv.Label
			break
		}
	}
	return fmt.Sprintf("%s(%d)", name, v)
}

// address gives an InetAddress of 4 or 16 bytes in the form of
// InetAddressIPv4 or InetAddressIPv6, as gosmi did. The type has no
// DISPLAY-HINT, because which kind of address it holds is in another
// column; the length tells the two apart.
func address(t *mib.Type, b []byte) (string, bool) {
	for ; t != nil; t = t.Parent() {
		if t.Name() != "InetAddress" {
			continue
		}
		switch len(b) {
		case 4:
			return mib.FormatOctets("1d.1d.1d.1d", b, mib.HexLower)
		case 16:
			return mib.FormatOctets("2x:2x:2x:2x:2x:2x:2x:2x", b, mib.HexLower)
		}
	}
	return "", false
}

// textOrHex keeps text and gives anything else as hex.
func textOrHex(b []byte) string {
	if text(b) {
		return string(b)
	}
	return hex(b)
}

// hex is bytes the way snmpwalk shows a Hex-STRING: 2C 6B F5 DA 22 C0.
func hex(b []byte) string {
	return fmt.Sprintf("% X", b)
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
