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
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"net/url"
	"time"

	"github.com/lasseh/svipul"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/telenornms/skogul"
	sconfig "github.com/telenornms/skogul/config"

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
// the svipul handler.
func (e *Collector) Run(o *snmp.Order) error {
	m, err := e.SNMP.Run(*o)
	if err != nil || m == nil {
		return err
	}
	c := skogul.Container{}
	c.Metrics = append(c.Metrics, m)

	err = e.Skogul.Handlers["svipul"].Handler.TransformAndSend(&c)
	if err != nil {
		return fmt.Errorf("send failed: %w", err)
	}
	return nil
}

// job is an order and the delivery it came in, which is what gets acked.
type job struct {
	snmp.Order
	delivery amqp.Delivery
}

func (e *Collector) Listener(c chan job, name string) {
	svipul.Debugf("Starting listener %s...", name)
	for order := range c {
		now := time.Now()
		err := e.Run(&order.Order)
		since := time.Since(now).Round(time.Millisecond * 10)
		if err != nil {
			requeue := true
			if order.delivery.Redelivered {
				requeue = false
			}
			svipul.Logf("[%2s]: %-15s FAIL %s: %s (requeue: %v)", name, order, since.String(), err, requeue)
			if requeue {
				delayR := rand.IntN(10)
				d := time.Second*1 + time.Second*time.Duration(delayR)
				svipul.Debugf("Sleeping %v before NACK/requeue", d)
				time.Sleep(d)
			}
			err2 := order.delivery.Nack(false, requeue)
			if err2 != nil {
				svipul.Logf("NAck failed: %s", err2)
			}

		} else {
			svipul.Logf("[%2s]: %-15s OK %s", name, order, since.String())
			err2 := order.delivery.Ack(false)
			if err2 != nil {
				svipul.Logf("Ack failed: %s", err2)
			}
		}
	}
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
	e := Collector{}
	err := e.Init(svipul.Config.OutputConfig)
	if err != nil {
		svipul.Fatalf("Couldn't initialize collector: %s", err)
	}
	c := make(chan job)
	for i := range svipul.Config.Workers {
		go e.Listener(c, fmt.Sprintf("%d", i))
		time.Sleep(time.Microsecond * 20)
	}
	svipul.Logf("Started %d workers", svipul.Config.Workers)
	amURL, err := url.Parse(svipul.Config.Broker)
	if err != nil {
		svipul.Fatalf("Can't parse broker url: %s", err)
	}
	svipul.Debugf("Connecting to broker: %v", amURL.Redacted())
	for {
		err := consume(c)
		svipul.Logf("%s. Trying the broker again in %v.", err, reconnectDelay)
		time.Sleep(reconnectDelay)
	}
}

// reconnectDelay is the wait before a new attempt to reach the broker.
const reconnectDelay = 5 * time.Second

// consume connects to the broker and hands orders to c until the connection
// is lost or cannot be set up. It always returns an error.
//
// amqp091's own Recovery is not used: it keeps the Channel, so an ack for an
// order taken before the loss would reach the new channel with a delivery tag
// that channel never issued.
func consume(c chan<- job) error {
	conn, err := amqp.Dial(svipul.Config.Broker)
	if err != nil {
		return fmt.Errorf("can't connect to broker: %w", err)
	}
	defer conn.Close()

	ch, err := conn.Channel()
	if err != nil {
		return fmt.Errorf("can't get channel: %w", err)
	}
	defer ch.Close()
	closed := ch.NotifyClose(make(chan *amqp.Error, 1))
	err = ch.Qos(svipul.Config.Workers+1, 0, true)
	if err != nil {
		return fmt.Errorf("can't set qos: %w", err)
	}

	q, err := ch.QueueDeclare(
		"svipul", // name
		true,     // durable: RabbitMQ 4.4 refuses a queue that is neither durable nor exclusive
		false,    // delete when unused
		false,    // exclusive
		false,    // no-wait
		nil,      // arguments
	)
	if err != nil {
		return fmt.Errorf("can't declare queue: %w", err)
	}

	msgs, err := ch.Consume(
		q.Name, // queue
		"",     // consumer
		false,  // auto-ack
		false,  // exclusive
		false,  // no-local
		false,  // no-wait
		nil,    // args
	)
	if err != nil {
		return fmt.Errorf("can't register consumer: %w", err)
	}
	svipul.Logf("Listening for orders")
	for d := range msgs {
		order := job{delivery: d}
		err = json.Unmarshal(d.Body, &order.Order)
		if err != nil {
			svipul.Logf("order json unmarshal: %s", err)
			if err2 := d.Reject(false); err2 != nil {
				svipul.Logf("Reject failed: %s", err2)
			}
			continue
		}
		c <- order
	}
	// The library reports the reason before it closes msgs. There is none
	// when only the consumer was cancelled, as when the queue is deleted.
	select {
	case reason := <-closed:
		if reason != nil {
			return fmt.Errorf("lost the broker: %w", reason)
		}
	default:
	}
	return errors.New("lost the broker: no more orders from the queue")
}
