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

The one concession it has is that it adds Debug/Debugf which evaluates if
we've turned on debugging. This makes calls to svipul.Debug() very fast
when it's disabled. This makes it unproblematic to add debug-logging in
high-traffic code that would otherwise risk slowing down regular
non-debugging code.
*/

import (
	"fmt"
	"log"
	"os"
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

// Log writes a message, formatted like fmt.Sprint.
func Log(v ...any) {
	log.Output(2, fmt.Sprint(v...))
}

// Logf writes a message, formatted like fmt.Sprintf.
func Logf(format string, v ...any) {
	log.Output(2, fmt.Sprintf(format, v...))
}

// Logln writes a message, formatted like fmt.Sprintln.
func Logln(v ...any) {
	log.Output(2, fmt.Sprintln(v...))
}

// Fatal is Log followed by exit status 1.
func Fatal(v ...any) {
	log.Output(2, fmt.Sprint(v...))
	os.Exit(1)
}

// Fatalf is Logf followed by exit status 1.
func Fatalf(format string, v ...any) {
	log.Output(2, fmt.Sprintf(format, v...))
	os.Exit(1)
}

// Fatalln is Logln followed by exit status 1.
func Fatalln(v ...any) {
	log.Output(2, fmt.Sprintln(v...))
	os.Exit(1)
}

// Debug is Log, but only when Config.Debug is set.
func Debug(v ...any) {
	if Config.Debug {
		log.Output(2, fmt.Sprint(v...))
	}
}

// Debugf is Logf, but only when Config.Debug is set.
func Debugf(format string, v ...any) {
	if Config.Debug {
		log.Output(2, fmt.Sprintf(format, v...))
	}
}

// Debugln is Logln, but only when Config.Debug is set.
func Debugln(v ...any) {
	if Config.Debug {
		log.Output(2, fmt.Sprintln(v...))
	}
}
