/*
 * svipul log-wrappers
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

package svipul

/*
log.go is largely a wrapper around log for now, mainly so I can start doing
regular calls to log without having to worry about future-proofing it.

Add wrappers on demand.

The one concession it has is that it adds Debugf which evaluates if we've
turned on debugging. This makes calls to svipul.Debugf() very fast
when it's disabled. This makes it unproblematic to add debug-logging in
high-traffic code that would otherwise risk slowing down regular
non-debugging code.
*/

import (
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"unicode"
)

// Init sets the log format: time only, or time, file and line when
// Config.Debug is set.
func Init() {
	d := log.Default()
	if Config.Debug {
		d.SetFlags(log.Ltime | log.Lshortfile)
	} else {
		d.SetFlags(log.Ltime)
	}

}

// Logf writes a message, formatted like fmt.Sprintf.
func Logf(format string, v ...any) {
	log.Output(2, line(format, v...))
}

// line formats a message, and writes a control character the way Go does in
// a string: a newline is \n. What issuers and devices send ends up in the
// log, and with a newline in it that could pass for a line of its own.
func line(format string, v ...any) string {
	s := fmt.Sprintf(format, v...)
	if !strings.ContainsFunc(s, unicode.IsControl) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) {
			b.WriteString(strings.Trim(strconv.QuoteRune(r), "'"))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Fatalf is Logf followed by exit status 1.
func Fatalf(format string, v ...any) {
	log.Output(2, line(format, v...))
	os.Exit(1)
}

// Debugf is Logf, but only when Config.Debug is set.
func Debugf(format string, v ...any) {
	if Config.Debug {
		log.Output(2, line(format, v...))
	}
}
