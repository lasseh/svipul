/*
 * svipul config tests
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

package svipul_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lasseh/svipul"
)

func TestParseConfigWorkers(t *testing.T) {
	saved := svipul.Config
	t.Cleanup(func() { svipul.Config = saved })
	tests := []struct {
		toml    string
		wantErr bool
	}{
		{"", false}, // the default is 10
		{"Workers=1\n", false},
		{"Workers=0\n", true},
		{"Workers=-1\n", true},
	}
	for _, tc := range tests {
		t.Run(tc.toml, func(t *testing.T) {
			svipul.Config = saved
			f := filepath.Join(t.TempDir(), "snmp.toml")
			if err := os.WriteFile(f, []byte(tc.toml), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := svipul.ParseConfig(f); (err != nil) != tc.wantErr {
				t.Errorf("ParseConfig error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}
