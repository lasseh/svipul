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
	"regexp"
	"strings"
	"testing"

	"github.com/lasseh/svipul"
)

func TestParseConfig(t *testing.T) {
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
		{`MaxMapAge="1h"`, false},
		{"MaxMapAge=3600\n", true}, // 3600 nanoseconds: every order would walk
		{"Worker=20\n", true},
		{`Community="secret"`, true},
		// Without quotes the parser quotes what it found instead of text.
		{"DefaultCommunity=secret\n", true},
		{"Workers=1\nDefaultCommunity=\"secret\n", true},
	}
	for _, tc := range tests {
		t.Run(tc.toml, func(t *testing.T) {
			svipul.Config = saved
			f := filepath.Join(t.TempDir(), "snmp.toml")
			if err := os.WriteFile(f, []byte(tc.toml), 0o600); err != nil {
				t.Fatal(err)
			}
			err := svipul.ParseConfig(f)
			if (err != nil) != tc.wantErr {
				t.Errorf("ParseConfig error = %v, wantErr %v", err, tc.wantErr)
			}
			if err != nil && strings.Contains(err.Error(), "secret") {
				t.Errorf("ParseConfig error %q has the value of the key in it", err)
			}
		})
	}
}

// The configs in the repo load, and so does each line that is commented out
// in the one the packages install.
func TestConfigsInTheRepo(t *testing.T) {
	saved := svipul.Config
	t.Cleanup(func() { svipul.Config = saved })
	files := []string{}
	for _, dir := range []string{"docs/examples", "docs/netlab-testing", "docs/netlab-testing/*"} {
		found, err := filepath.Glob(dir + "/*.toml")
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, found...)
	}
	b, err := os.ReadFile("docs/examples/snmp.toml")
	if err != nil {
		t.Fatal(err)
	}
	all := filepath.Join(t.TempDir(), "uncommented.toml")
	keys := regexp.MustCompile(`(?m)^# ?(\w+ ?=)`).ReplaceAll(b, []byte("$1"))
	if err := os.WriteFile(all, keys, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, f := range append(files, all) {
		svipul.Config = saved
		// A list is decoded into the array that is there, which is the
		// one with the defaults.
		svipul.Config.MibPaths, svipul.Config.MibModules = nil, nil
		if err := svipul.ParseConfig(f); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}
