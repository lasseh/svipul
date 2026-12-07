/*
 * svipul add-jobb-to-queue dummy
 *
 * Copyright (c) 2023 Telenor Norge AS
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

// svipul-addjob publishes order files to the svipul queue, once or in a
// loop.
package main

import (
	"flag"
	"os"
	"time"

	"github.com/lasseh/svipul"
	"github.com/lasseh/svipul/queue"
)

var sleeptime = flag.Duration("sleep", -time.Second, "sleep between iterations, negative value means only one execution")
var delay = flag.Duration("delay", -time.Second, "delay between individual orders, negative value means only one execution")
var expire = flag.Duration("ttl", 30*time.Second, "expiry time. Minimum: 1ms")

func main() {
	// The broker comes from the worker's config, so its password is on
	// no command line.
	configFile := flag.String("f", "/etc/svipul/snmp.toml", "snmp config file")
	flag.Parse()
	if expire.Milliseconds() < 1 {
		svipul.Fatalf("TTL must be at least 1ms")
	}
	args := flag.Args()
	if len(args) == 0 {
		svipul.Fatalf("no order-file supplied")
	}
	bs := make([][]byte, 0, len(args))
	for _, fil := range args {
		b, err := os.ReadFile(fil)
		if err != nil {
			svipul.Fatalf("failed to read order: %s", err)
		}
		bs = append(bs, b)
	}
	if err := svipul.ParseConfig(*configFile); err != nil {
		svipul.Fatalf("Couldn't parse config: %s", err)
	}
	q, err := queue.Open(svipul.Config.Broker)
	if err != nil {
		svipul.Fatalf("%s", err)
	}
	defer q.Close()
	svipul.Debugf("expire: %s", expire)
	for {
		for idx, b := range bs {
			err = q.Publish(b, *expire)
			if err != nil {
				svipul.Fatalf("failed to publish a message: %s", err)
			}
			svipul.Logf("Sent %d bytes", len(b))
			if *delay > 0 && idx < len(bs)-1 {
				svipul.Logf("Sleeping before next order: %s", delay)
				time.Sleep(*delay)
			}
		}
		if *sleeptime < 0 {
			svipul.Logf("negative sleeptime, exiting after 1 publish")
			return
		}
		svipul.Logf("Sleeping %s", sleeptime)
		time.Sleep(*sleeptime)
	}
}
