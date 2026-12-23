/*
 * svipul log tests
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
	"bytes"
	"log"
	"strings"
	"testing"

	"github.com/lasseh/svipul"
)

// Text from an order or a device must not be able to look like a line of
// its own (audit F3).
func TestLogfKeepsToOneLine(t *testing.T) {
	var logged bytes.Buffer
	was, flags := log.Writer(), log.Flags()
	log.SetOutput(&logged)
	log.SetFlags(log.Lshortfile)
	t.Cleanup(func() { log.SetOutput(was); log.SetFlags(flags) })

	svipul.Logf("[ 0]: %s OK", "sw1\n12:00:00 [ 1]: målepunkt\r\x1b[2K'\t")
	got := logged.String()
	if want := `[ 0]: sw1\n12:00:00 [ 1]: målepunkt\r\x1b[2K'\t OK` + "\n"; !strings.HasSuffix(got, want) {
		t.Errorf("log is %q, want it to end in %q", got, want)
	}
	// With Debug on a line names the file that logged it.
	if !strings.HasPrefix(got, "log_test.go:") {
		t.Errorf("log is %q, want it to name the caller's file", got)
	}
}
