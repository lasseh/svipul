/*
 * svipul snmp worker tests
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

package main

import (
	"testing"

	sconfig "github.com/telenornms/skogul/config"
)

// The shipped output config must load and carry the handler Collector.Init
// requires.
func TestExampleOutputConfig(t *testing.T) {
	c, err := sconfig.Path("../../docs/examples/output/")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if c.Handlers["svipul"] == nil {
		t.Error("example output config has no svipul handler")
	}
}
