/*
 * svipul snmp orders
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

// Package snmp is the order of the SNMP collector and the carrying out of
// it: an Order goes in, and what the target answered comes back as one
// Skogul metric. Where orders come from and where results go is up to the
// caller.
package snmp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gosnmp/gosnmp"
	"github.com/lasseh/svipul"
	"github.com/telenornms/skogul"

	"github.com/lasseh/svipul/inventory"
	"github.com/lasseh/svipul/omap"
	"github.com/lasseh/svipul/session"
	"github.com/lasseh/svipul/smierte"
)

// task is tied to a single SNMP run/walk and a single host.
type task struct {
	OMap   *omap.OMap    // Engine populates uniquely for each target
	Metric skogul.Metric // New metric for each run.
	Result ResolveM
	got    int // values received
	names  int // those of them that are in the key column
}

// Engine is semi-global state for SNMP, including the cache of OMaps. All
// workers share one. Its zero value is ready for use.
type Engine struct {
	maps omap.Cache // looked up/built omaps

	mu      sync.Mutex
	silent6 map[string]time.Time // targets that gave no answer over IPv6, and when

	// Connect opens the session an order is carried out over. Leave it nil
	// for session.NewSession. The tests put a fake agent here.
	Connect func(target, community string, once bool) (Session, error)

	// Resolve gives the addresses of a target that is a name. Leave it nil
	// for the system's resolver. The tests put a fake one here.
	Resolve func(name string) ([]netip.Addr, error)
}

// Session is the SNMP an order is carried out over: one connection to one
// target. session.Session is the real one. Like omap.Walker, which is part
// of it, it is tied to both a Node and a gosnmp.SnmpPDU.
type Session interface {
	omap.Walker
	Get(nodes []smierte.Node, cb func(pdu gosnmp.SnmpPDU) error) error
	Finalize()
}

func (e *Engine) connect(target, community string, once bool) (Session, error) {
	if e.Connect != nil {
		return e.Connect(target, community, once)
	}
	return session.NewSession(target, community, once)
}

// Run starts an SNMP session for a target and collects the specified oids.
// If the order has a key or elements, it uses an omap, building it on
// demand. The result is handed back, not sent anywhere. BuildMap and
// ClearMap have no result: for them the metric is nil. The same holds for
// a GetElements order whose elements match nothing.
//
// A Get or GetElements order can ask for values the target does not have.
// That is no failure. The string says how many are missing, for the log.
//
// TODO: This needs to be split up and possibly refactored. It's a bit of a
// beast.
func (e *Engine) Run(o Order) (*skogul.Metric, string, error) { //nolint:gocritic // hugeParam: by value, Run defaults o.Key on its own copy
	if err := o.check(); err != nil {
		return nil, "", err
	}
	host, err := inventory.LockHost(o.Target)
	if err != nil {
		return nil, "", fmt.Errorf("unable to acquire host lock: %w", err)
	}
	defer host.Unlock()
	if o.Mode == ClearMap {
		e.maps.Clear(o.Target, o.Key)
		e.forgetSilent6(o.Target)
		return nil, "", nil
	}
	// Without this the order would end as a GET for 0 nodes. It also
	// means the GetElements case below always has a map.
	if o.Mode == GetElements && len(o.Elements) == 0 {
		return nil, "", fmt.Errorf("GetElements order without elements")
	}
	if o.Key == "" && (len(o.Elements) > 0 || o.Mode == BuildMap) {
		svipul.Debugf("a map is needed, but no key provided. Assuming %s", omap.DefaultKey)
		o.Key = omap.DefaultKey
	}

	community := host.Community
	if o.Community != "" {
		community = o.Community
	}
	sess, err := e.open(o.Target, community)
	if err != nil {
		return nil, "", fmt.Errorf("session creation failed: %w", err)
	}
	defer sess.Finalize()
	svipul.Debugf("%s - starting run", o.Target)

	if o.Mode == BuildMap {
		e.maps.Clear(o.Target, o.Key)
		_, err = e.maps.Get(o.Target, o.Key, sess)
		return nil, "", err
	}

	t := task{}
	if o.Key != "" {
		t.OMap, err = e.maps.Get(o.Target, o.Key, sess)
		if err != nil {
			return nil, "", err
		}
	}

	lookedup := false
	m := make([]smierte.Node, 0, len(o.Oids))
	for _, arg := range o.Oids {
		nym, err := smierte.Lookup(arg)
		if err != nil {
			return nil, "", fmt.Errorf("unable to look up oid: %w", err)
		}
		m = append(m, nym)
		if nym.Lookedup {
			lookedup = true
		}
	}
	if o.Result == Auto {
		if lookedup {
			t.Result = Resolve
		} else {
			t.Result = OID
		}
	} else {
		t.Result = o.Result
	}
	if len(m) < 1 {
		return nil, "", fmt.Errorf("trying to start rul with 0 oids?")
	}
	t.Metric.Metadata = make(map[string]any)
	t.Metric.Metadata["target"] = o.Target
	if o.ID != "" {
		t.Metric.Metadata["id"] = o.ID
	}
	t.Metric.Data = make(map[string]any)
	asked := 0 // values, when the order says how many
	switch o.Mode {
	case GetElements:
		var idxs []string
		idxs, err = t.OMap.Indexes(o.Elements)
		if err != nil {
			return nil, "", err
		}
		// Nothing is wrong with the device: the map was read and the names
		// are not there. Failing the order would only ask it again (G5).
		if len(idxs) == 0 {
			svipul.Logf("%s: no element matches %q", o.Target, o.Elements)
			return nil, "", nil
		}
		nym := make([]smierte.Node, 0, len(m)*len(idxs))
		for _, oid := range m {
			for _, idx := range idxs {
				nynode := oid
				nynode.Qualified += fmt.Sprintf(".%s", idx)
				nym = append(nym, nynode)
			}
		}
		asked = len(nym)
		err = sess.Get(nym, t.bwCB)
		// An index in the map that has no name any more: the interface is
		// gone, or has moved. This order is done, and the next one finds out.
		if err == nil && t.names < len(idxs) && slices.ContainsFunc(m, t.OMap.IsKey) {
			e.maps.Clear(o.Target, o.Key)
		}
	case Walk:
		err = sess.BulkWalk(m, t.bwCB)
	case Get:
		asked = len(m)
		err = sess.Get(m, t.bwCB)
	default:
		return nil, "", fmt.Errorf("unsupported mode")
	}
	// The values so far may be under the wrong name, so none are sent. The
	// queue runs a failed order once more, and that run builds the map anew.
	if errors.Is(err, omap.ErrStale) {
		e.maps.Clear(o.Target, o.Key)
	}
	if err != nil {
		return nil, "", fmt.Errorf("snmp get/walk failed: %w", err)
	}
	note := ""
	if missing := asked - t.got; missing > 0 {
		note = fmt.Sprintf("%d of %d values missing", missing, asked)
	}
	return &t.Metric, note, nil
}

// bwCB is the callback used for each PDU received during an SNMP GET of
// some sort. It looks the PDU up once, and stores the decoded value under
// the name and element that gave.
func (t *task) bwCB(pdu gosnmp.SnmpPDU) error {
	if t.OMap != nil {
		isKey, err := t.OMap.Check(pdu)
		if err != nil {
			return err
		}
		if isKey {
			t.names++
		}
	}
	t.got++
	n, err := smierte.Lookup(pdu.Name)
	if err != nil {
		svipul.Logf("PDU/Node lookup failed during callback: %v", err)
	}
	v := n.Value(pdu.Value)
	if t.Result == OID {
		t.Metric.Data[pdu.Name] = v
		return nil
	}
	var name = pdu.Name
	var element = ""

	if err == nil {
		name = n.Name
		element = n.Index()
		if element == "" {
			svipul.Logf("trailer-issues: %s vs %v", n.Numeric, pdu)
			element = "0"
		} else if t.OMap != nil {
			if en := t.OMap.Name(element); en != "" {
				element = en
			}
		}
	}

	if t.Metric.Data[element] == nil {
		t.Metric.Data[element] = make(map[string]any)
	}
	(t.Metric.Data[element].(map[string]any))[name] = v
	return nil
}

// Order is the central object for kicking Svipul into action. An order
// always operates on a target (a host/switch, either IP address or
// hostname) and using a mode. Depending on the mode, Svipul can either
// request OIDS from the target system, build table/element maps or clear
// the map cache. There are more than one method of getting OIDS.
//
// OIDs can be provided either as a list of numeric IDs, or by the symbolic
// names. E.g.: .1.3.6.1.2.1.1.5.0 is valid, but so are ifHCInOctets and
// ifHCInOctets.10.
//
// If the Elements array is populated, an element map will be used to fetch
// oids for the matching elements. More plainly: Elements can match
// interface names and then Svipul will build up GET requests for the
// provided OIDs for each index.
//
// If Key is provided, that is used as the Key to build an element map. By
// default, ifName is used, making the defaults suitable for looking up
// OIDS under ifTable and ifXTable.
//
// Community is the community to use to connect to the host.
//
// ID is an optional identification which is not used by Svipul at all, but
// included in the result to allow a caller to match the order to the
// result.
//
// Result determines how the result is formatted. By default, it will try
// to match the input. E.g.: If numeric OIDs were used in the input, that's
// used in the output. If symbolic names were used, that's used for the
// result by default. This behavior can be overridden by providing "oid" to
// leave OIDs unresolved and "Resolve" to attempt to always resolve them.
type Order struct {
	Target    string   // Host/target
	Oids      []string // OIDs, also accepts logical names (e.g.: ifName)
	Elements  []string // Elemnts, if GetElements mode. Elements == interfaces (could be other in the future)
	Key       string   // Map key to use for looking up elements
	Mode      Mode     // What mode to use, required
	Community string   `json:",omitempty"` // Community to use, blank == figure it out yourself/use default (meaning depends on issuer)
	ID        string   `json:",omitempty"`
	Result    ResolveM // Auto (default) = resolve based on input, OID = leave OIDs unresolved, Resolve = try to resolve
}

func (o Order) String() string {
	return o.Target
}

// check refuses an order that says too little or too much about what it
// wants: one without a mode (D7), and one with elements in a mode that does
// not use them, which would get everything there is (D21).
func (o *Order) check() error {
	if o.Mode == 0 {
		return fmt.Errorf("order for %q has no mode", o.Target)
	}
	if len(o.Elements) > 0 && o.Mode != GetElements {
		return fmt.Errorf("order for %q has elements, and only GetElements uses them", o.Target)
	}
	return nil
}

// UnmarshalJSON reads an order, and refuses one that check does not take.
// The queue drops what does not decode, so such an order never reaches a
// device.
//
// A field an order does not have is logged and otherwise ignored. A
// misspelled community would else be as good as left out, and the device
// asked with the default one.
func (o *Order) UnmarshalJSON(b []byte) error {
	type plain Order // has no UnmarshalJSON, so this does not call itself
	if err := json.Unmarshal(b, (*plain)(o)); err != nil {
		return err
	}
	strict := json.NewDecoder(bytes.NewReader(b))
	strict.DisallowUnknownFields()
	if err := strict.Decode(new(plain)); err != nil {
		svipul.Logf("order for %q: %s, ignored", o.Target, err)
	}
	return o.check()
}

// ResolveM is how the OIDs in a result are written.
type ResolveM int

// What an order can have as Result.
const (
	Auto ResolveM = iota
	OID
	Resolve
)

// UnmarshalJSON reads a ResolveM from its name. Case does not matter.
func (r *ResolveM) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	s = strings.ToLower(s)
	switch s {
	case "auto":
		*r = Auto
	case "oid":
		*r = OID
	case "resolve":
		*r = Resolve
	default:
		return fmt.Errorf("invalid resolver mode: %s", s)
	}
	return nil
}

// MarshalJSON writes a ResolveM as its name.
func (r ResolveM) MarshalJSON() ([]byte, error) {
	switch r {
	case Auto:
		return []byte("\"Auto\""), nil
	case OID:
		return []byte("\"OID\""), nil
	case Resolve:
		return []byte("\"Resolve\""), nil
	default:
		return []byte("\"\""), fmt.Errorf("invalid resolve mode %d", r)
	}
}

// Mode is what an order asks for.
type Mode int

// What an order can have as Mode. The zero value is none of them: an order
// has to say what it asks for (D7).
const (
	Walk        Mode = iota + 1 // Do a walk
	Get                         // Get just these oids
	GetElements                 // Get these specific oids, but per elements
	BuildMap                    // Build an OMap
	ClearMap                    // Clear the OMap cache
)

// UnmarshalJSON reads a Mode from its name. Case does not matter.
func (m *Mode) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	s = strings.ToLower(s)
	switch s {
	case "walk":
		*m = Walk
	case "get":
		*m = Get
	case "getelements":
		*m = GetElements
	case "buildmap":
		*m = BuildMap
	case "clearmap":
		*m = ClearMap
	default:
		return fmt.Errorf("invalid mode: %s", s)
	}
	return nil
}

// MarshalJSON writes a Mode as its name.
func (m Mode) MarshalJSON() ([]byte, error) {
	switch m {
	case Walk:
		return []byte("\"Walk\""), nil
	case Get:
		return []byte("\"Get\""), nil
	case GetElements:
		return []byte("\"GetElements\""), nil
	case BuildMap:
		return []byte("\"BuildMap\""), nil
	case ClearMap:
		return []byte("\"ClearMap\""), nil
	default:
		return []byte("\"\""), fmt.Errorf("invalid mode %d", m)
	}
}
