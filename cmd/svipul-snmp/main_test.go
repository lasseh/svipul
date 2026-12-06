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

// The example output configs must load and carry the handler Collector.Init
// requires. Loading opens no connection, so this says nothing about the
// database the second one writes to.
func TestExampleOutputConfig(t *testing.T) {
	for _, dir := range []string{"output", "output-junos-telemetry"} {
		c, err := sconfig.Path("../../docs/examples/" + dir + "/")
		if err != nil {
			t.Fatalf("%s: load: %v", dir, err)
		}
		if c.Handlers["svipul"] == nil {
			t.Errorf("%s: no svipul handler", dir)
		}
	}
}
