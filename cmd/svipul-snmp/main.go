/*
 * svipul test program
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

// PS: While this started with a gosnmp walk-example, basically nothing is
// left of that, which is why I just removed the original copyright header,
// if you happen to be reading the git log.
package main

import (
	"errors"
	"flag"
	"fmt"
	"net/url"
	"runtime/debug"

	"github.com/lasseh/svipul"
	"github.com/telenornms/skogul"
	sconfig "github.com/telenornms/skogul/config"

	"github.com/lasseh/svipul/queue"
	"github.com/lasseh/svipul/session"
	"github.com/lasseh/svipul/smierte"
	"github.com/lasseh/svipul/snmp"
)

// Collector is what the workers share: the SNMP engine that carries out the
// orders, and the Skogul config their results leave through.
type Collector struct {
	Skogul *sconfig.Config // output
	SNMP   snmp.Engine     // carries out the orders, has the cache of OMaps
}

// Init reads configuration and whatnot for the collector.
func (e *Collector) Init(sc string) error {
	var err error
	e.Skogul, err = sconfig.Path(sc)
	if err != nil {
		return fmt.Errorf("skogul-config failed loading: %w", err)
	}
	if e.Skogul.Handlers["svipul"] == nil {
		return fmt.Errorf("missing svipul handler in skogul config")
	}
	err = smierte.Init(svipul.Config.MibModules, svipul.Config.MibPaths)
	if err != nil {
		svipul.Fatalf("failed to load mibs: %s", err)
	}
	return nil
}

// Run carries out an order and sends the result, if the order has one, to
// the svipul handler. A result that cannot be sent is logged and lost: it
// does not fail the order.
func (e *Collector) Run(o *snmp.Order) error {
	m, err := e.SNMP.Run(*o)
	if errors.Is(err, session.ErrNoAnswer) {
		// A second run would hold a listener as long as this one did, and
		// orders for targets that do answer wait behind it (D15).
		return queue.NoRequeue(err)
	}
	if err != nil || m == nil {
		return err
	}
	c := skogul.Container{}
	c.Metrics = append(c.Metrics, m)

	// The device answered, so the order is done. Failing it here would
	// requeue it and poll the device again for nothing (D12).
	err = e.Skogul.Handlers["svipul"].Handler.TransformAndSend(&c)
	if err != nil {
		svipul.Logf("%s: send failed: %s", o.Target, err)
	}
	return nil
}

func main() {
	var configFile string
	flag.BoolVar(&svipul.Config.Debug, "debug", false, "enable debug")
	flag.StringVar(&configFile, "f", "/etc/svipul/snmp.toml", "snmp config file")
	flag.Parse()
	if err := svipul.ParseConfig(configFile); err != nil {
		svipul.Fatalf("Couldn't parse config: %s", err)
	}
	svipul.Debugf("Read config file: %s", configFile)
	svipul.Init()
	// go build stamps the git tag, or a pseudo-version off it.
	if bi, ok := debug.ReadBuildInfo(); ok {
		svipul.Logf("svipul-snmp %s", bi.Main.Version)
	}
	e := Collector{}
	err := e.Init(svipul.Config.OutputConfig)
	if err != nil {
		svipul.Fatalf("Couldn't initialize collector: %s", err)
	}
	amURL, err := url.Parse(svipul.Config.Broker)
	if err != nil {
		svipul.Fatalf("Can't parse broker url: %s", err)
	}
	svipul.Debugf("Connecting to broker: %v", amURL.Redacted())
	queue.Serve(svipul.Config.Broker, svipul.Config.Workers, e.Run)
}
