/*
 * svipul map tests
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

package omap

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"
	"github.com/lasseh/svipul"
	"github.com/lasseh/svipul/smierte"
)

// The maps are built from ifName and ifDescr, so IF-MIB is all the tests
// need.
func TestMain(m *testing.M) {
	if err := smierte.Init([]string{"IF-MIB"}, []string{"../mibs/modules"}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

const (
	ge0 = "ge-0/0/0"
	ge1 = "ge-0/0/1"
)

// fakeWalker answers every walk with the same names, as the octet strings
// an agent sends, under index 1 and up. It counts the walks.
type fakeWalker struct {
	names []string
	err   error
	walks atomic.Int32
}

func (f *fakeWalker) BulkWalk(nodes []smierte.Node, cb func(pdu gosnmp.SnmpPDU) error) error {
	f.walks.Add(1)
	if f.err != nil {
		return f.err
	}
	for i, name := range f.names {
		pdu := gosnmp.SnmpPDU{Name: fmt.Sprintf(".%s.%d", nodes[0].WalkFrom(), i+1), Value: []byte(name)}
		if err := cb(pdu); err != nil {
			return err
		}
	}
	return nil
}

func TestWalkCB(t *testing.T) {
	const ifName = "1.3.6.1.2.1.31.1.1.1.1"
	key, err := smierte.Lookup("ifName")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		value   any
		want    string
		wantErr bool
	}{
		{"string", ge1, ge1, false},
		{"octet string", []byte(ge1), ge1, false},
		{"octet string with a trailing NUL", []byte(ge1 + "\x00"), ge1, false},
		{"integer column", 5, "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := &OMap{
				idxToName: make(map[string]string),
				nameToIdx: make(map[string]string),
				Oid:       key,
			}
			err := m.walkCB(gosnmp.SnmpPDU{Name: "." + ifName + ".501", Value: tc.value})
			if (err != nil) != tc.wantErr {
				t.Fatalf("walkCB error = %v, wantErr %v", err, tc.wantErr)
			}
			if got := m.Name("501"); got != tc.want {
				t.Errorf("Name(501) = %q, want %q", got, tc.want)
			}
		})
	}
}

// A key that no MIB covers works like one that is known: its index is what
// follows the key, not what follows the nearest parent that has a name.
func TestBuildOMapWithoutAMIB(t *testing.T) {
	const jnxOperatingDescr = ".1.3.6.1.4.1.2636.3.1.13.1.5"
	m, err := BuildOMap(&fakeWalker{names: []string{"midplane", "PEM 0"}}, jnxOperatingDescr)
	if err != nil {
		t.Fatal(err)
	}
	got, err := m.Indexes([]string{"^PEM"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"2"}; !slices.Equal(got, want) {
		t.Errorf("Indexes = %q, want %q", got, want)
	}
}

func TestCheck(t *testing.T) {
	m, err := BuildOMap(&fakeWalker{names: []string{ge0, ge1 + "\x00"}}, "ifName")
	if err != nil {
		t.Fatal(err)
	}
	const ifName, ifDescr = ".1.3.6.1.2.1.31.1.1.1.1", ".1.3.6.1.2.1.2.2.1.2"
	tests := []struct {
		name  string
		oid   string
		value any
		stale bool
	}{
		{"the same name", ifName + ".1", []byte(ge0), false},
		{"the same name, with the NUL the map left out", ifName + ".2", []byte(ge1 + "\x00"), false},
		{"another name", ifName + ".1", []byte(ge1), true},
		{"an index the map does not have", ifName + ".3", []byte(ge1), false},
		{"another column", ifDescr + ".1", []byte("uplink"), false},
		{"no value to compare", ifName + ".1", nil, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			isKey, err := m.Check(gosnmp.SnmpPDU{Name: tc.oid, Value: tc.value})
			if errors.Is(err, ErrStale) != tc.stale {
				t.Errorf("Check = %v, want stale: %v", err, tc.stale)
			}
			if want := strings.HasPrefix(tc.oid, ifName+"."); isKey != want {
				t.Errorf("Check says key column: %v, want %v", isKey, want)
			}
		})
	}
}

func TestIndexes(t *testing.T) {
	w := &fakeWalker{names: []string{ge0, ge1, "xe-0/1/0", "lo0"}}
	m, err := BuildOMap(w, "ifName")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name     string
		patterns []string
		want     []string
		wantErr  string
	}{
		{"one pattern", []string{"^ge-"}, []string{"1", "2"}, ""},
		{"not anchored", []string{"0/1"}, []string{"2", "3"}, ""},
		{"two patterns", []string{"^xe-", "^lo"}, []string{"3", "4"}, ""},
		{"two patterns match one name", []string{"^lo0$", "lo"}, []string{"4"}, ""},
		{"no match", []string{"^et-"}, nil, ""},
		{"no patterns", nil, nil, ""},
		{"invalid pattern", []string{"^ge-", "xe-("}, nil, `invalid element pattern "xe-("`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := m.Indexes(tc.patterns)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Indexes error = %v, want one with %s", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("Indexes(%q) = %q, want %q", tc.patterns, got, tc.want)
			}
		})
	}
}

func TestCacheGet(t *testing.T) {
	w := &fakeWalker{names: []string{ge0, ge1}}
	var c Cache
	m, err := c.Get("sw1", "ifName", w)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Name("2"); got != ge1 {
		t.Errorf("Name(2) = %q, want %q", got, ge1)
	}
	if _, err := c.Get("sw1", "ifName", w); err != nil {
		t.Fatal(err)
	}
	if n := w.walks.Load(); n != 1 {
		t.Errorf("walks after a cache hit = %d, want 1", n)
	}

	m.Timestamp = time.Now().Add(-2 * svipul.Config.MaxMapAge)
	if _, err := c.Get("sw1", "ifName", w); err != nil {
		t.Fatal(err)
	}
	if n := w.walks.Load(); n != 2 {
		t.Errorf("walks after the map aged out = %d, want 2", n)
	}
}

// A map without a row is not kept. The device may have been asked while it
// was starting, and would match nothing until the map aged out.
func TestCacheGetEmptyMap(t *testing.T) {
	w := &fakeWalker{}
	var c Cache
	if _, err := c.Get("sw1", "ifName", w); err != nil {
		t.Fatal(err)
	}
	w.names = []string{ge0}
	m, err := c.Get("sw1", "ifName", w)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Name("1"); got != ge0 {
		t.Errorf("Name(1) = %q, want %q: the empty map was kept", got, ge0)
	}
}

// A map that could not be built is not kept: the next order walks again.
func TestCacheGetFailedBuild(t *testing.T) {
	w := &fakeWalker{err: errors.New("timeout")}
	var c Cache
	if _, err := c.Get("sw1", "ifName", w); err == nil {
		t.Fatal("expected an error from a failed walk")
	}
	w.err = nil
	if _, err := c.Get("sw1", "ifName", w); err != nil {
		t.Fatal(err)
	}
	if n := w.walks.Load(); n != 2 {
		t.Errorf("walks = %d, want 2", n)
	}
	if _, err := c.Get("sw1", "noSuchColumn", w); err == nil {
		t.Error("expected an error for a key that is in no MIB")
	}
}

func TestCacheClear(t *testing.T) {
	w := &fakeWalker{names: []string{ge0}}
	var c Cache
	get := func(target, key string) {
		t.Helper()
		if _, err := c.Get(target, key, w); err != nil {
			t.Fatal(err)
		}
	}
	wantWalks := func(want int32) {
		t.Helper()
		if n := w.walks.Load(); n != want {
			t.Errorf("walks = %d, want %d", n, want)
		}
	}
	c.Clear("sw1", "ifName") // nothing cached yet
	get("sw1", "ifName")
	get("sw1", "ifDescr")
	get("sw2", "ifName")
	wantWalks(3)

	c.Clear("sw1", "ifName")
	get("sw1", "ifDescr") // still cached
	wantWalks(3)
	get("sw1", "ifName") // built again
	wantWalks(4)

	c.Clear("sw1", "") // a blank key clears every map of the target
	get("sw2", "ifName")
	wantWalks(4)
	get("sw1", "ifName")
	get("sw1", "ifDescr")
	wantWalks(6)
}

// Workers on different targets share the cache. Only fails reliably under
// the race detector, which make test turns on.
func TestCacheConcurrentTargets(t *testing.T) {
	log.SetOutput(io.Discard)
	defer log.SetOutput(os.Stderr)

	w := &fakeWalker{names: []string{ge0}}
	var c Cache
	var wg sync.WaitGroup
	for i := range 8 {
		target := fmt.Sprintf("sw%d", i)
		wg.Go(func() {
			for range 200 {
				if _, err := c.Get(target, "ifName", w); err != nil {
					t.Error(err)
					return
				}
				c.Clear(target, "")
			}
		})
	}
	wg.Wait()
}
