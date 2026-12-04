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
	"testing"

	"github.com/gosnmp/gosnmp"
	"github.com/telenornms/svipul/smierte"
)

func TestWalkCB(t *testing.T) {
	const ifName = "1.3.6.1.2.1.31.1.1.1.1"
	tests := []struct {
		name    string
		value   interface{}
		want    string
		wantErr bool
	}{
		{"string", "ge-0/0/1", "ge-0/0/1", false},
		{"octet string", []byte("ge-0/0/1"), "ge-0/0/1", false},
		{"integer column", 5, "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := &OMap{
				IdxToName: make(map[string]string),
				NameToIdx: make(map[string]string),
				Oid:       smierte.Node{Key: "ifName", Numeric: ifName},
			}
			err := m.walkCB(gosnmp.SnmpPDU{Name: "." + ifName + ".501", Value: tc.value})
			if (err != nil) != tc.wantErr {
				t.Fatalf("walkCB error = %v, wantErr %v", err, tc.wantErr)
			}
			if got := m.IdxToName["501"]; got != tc.want {
				t.Errorf("IdxToName[501] = %q, want %q", got, tc.want)
			}
		})
	}
}
