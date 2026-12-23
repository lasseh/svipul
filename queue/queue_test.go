/*
 * svipul queue tests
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

package queue

import (
	"bytes"
	"errors"
	"log"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// What can become of a delivery.
const (
	acked    = "ack"
	requeued = "back on the queue"
	dropped  = "dropped"
)

// fakeBroker stands in for the broker's side of a delivery: it notes what
// each one is answered with, by its tag.
type fakeBroker struct {
	mu      sync.Mutex
	answers map[uint64]string
}

func (b *fakeBroker) answer(tag uint64, requeue bool) error {
	what := dropped
	if requeue {
		what = requeued
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.answers[tag] += what
	return nil
}

func (b *fakeBroker) Ack(tag uint64, _ bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.answers[tag] += acked
	return nil
}

func (b *fakeBroker) Nack(tag uint64, _, requeue bool) error {
	return b.answer(tag, requeue)
}

func (b *fakeBroker) Reject(tag uint64, requeue bool) error {
	return b.answer(tag, requeue)
}

type testOrder struct {
	Target    string
	Fail      bool
	NoRequeue bool
}

// What the queue does with an order once it is off the queue, with no
// broker: the deliveries are made up, and go through the decoding and the
// listener that Serve uses.
func TestOrders(t *testing.T) {
	wait := requeueDelay
	requeueDelay = func() time.Duration { return 0 }
	t.Cleanup(func() { requeueDelay = wait })

	tests := []struct {
		name        string
		body        string
		redelivered bool
		want        string
	}{
		{"order that runs", `{"target": "a"}`, false, acked},
		{"order that fails", `{"target": "b", "fail": true}`, false, requeued},
		{"order that fails the second time", `{"target": "c", "fail": true}`, true, dropped},
		{"order that runs the second time", `{"target": "d"}`, true, acked},
		{"order that fails and is not worth a second run", `{"target": "e", "fail": true, "norequeue": true}`, false, dropped},
		{"not an order", `{"target": `, false, dropped},
	}
	broker := &fakeBroker{answers: make(map[uint64]string)}
	msgs := make(chan amqp.Delivery, len(tests))
	for i, tc := range tests {
		msgs <- amqp.Delivery{
			Acknowledger: broker,
			DeliveryTag:  uint64(i),
			Redelivered:  tc.redelivered,
			Body:         []byte(tc.body),
		}
	}
	close(msgs)

	var ran []string
	handle := func(o *testOrder) (string, error) {
		ran = append(ran, o.Target)
		if o.NoRequeue {
			return "", NoRequeue(errors.New("nothing answered"))
		}
		if o.Fail {
			return "", errors.New("it failed")
		}
		return "a note", nil
	}
	c := make(chan job[testOrder])
	var wg sync.WaitGroup
	wg.Go(func() { listener(c, "0", handle) })
	feed(msgs, c)
	close(c)
	wg.Wait()

	for i, tc := range tests {
		if got := broker.answers[uint64(i)]; got != tc.want {
			t.Errorf("%s: it was %q, want %q", tc.name, got, tc.want)
		}
	}
	if want := []string{"a", "b", "c", "d", "e"}; !slices.Equal(ran, want) {
		t.Errorf("orders that ran: %q, want %q", ran, want)
	}
}

func (o *testOrder) String() string { return o.Target }

// A password with a character that has to be escaped breaks the URL, and
// the parser quotes what it choked on. No part of it may reach the log
// (audit F2).
func TestAddress(t *testing.T) {
	for broker, want := range map[string]string{
		"amqp://guest:guest@localhost:5672/": "localhost:5672",
		"amqp://u:p%2Fw@rabbit/":             "rabbit:5672",
		"amqps://u:p@w@[2001:db8::1]/":       "[2001:db8::1]:5671",
	} {
		if got, err := Address(broker); err != nil || got != want {
			t.Errorf("Address(%q) = %q, %v, want %q", broker, got, err, want)
		}
	}
	for _, broker := range []string{
		"amqp://u:s3cr/3t@rabbit/",
		"amqp://u:s3cr?3t@rabbit/",
		"amqp://u:s3cr#3t@rabbit/",
		"amqp://u:s3cr%3t@rabbit/",
		"amqp://u:s3cr 3t@rabbit/",
		"u:s3cr3t@rabbit",
		// Everything up to the slash looks like a host and a port.
		"amqp://s3cr:33/3t@rabbit/",
		"",
	} {
		got, err := Address(broker)
		if err == nil {
			t.Errorf("Address(%q) = %q, want an error", broker, got)
			continue
		}
		_, openErr := Open(broker)
		for _, err := range []error{err, openErr} {
			if err == nil || strings.Contains(err.Error(), "s3cr") || strings.Contains(err.Error(), "3t") {
				t.Errorf("error for %q is %v, want one without the password", broker, err)
			}
		}
	}
}

// The line an order gets in the log (R18): what the handler has to say, and
// how long the order was on the queue when the issuer set the time.
func TestLogLine(t *testing.T) {
	var logged bytes.Buffer
	was, flags := log.Writer(), log.Flags()
	log.SetOutput(&logged)
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(was); log.SetFlags(flags) })

	tests := []struct {
		name string
		age  time.Duration // 0 is no timestamp
		note string
		err  error
		want string
	}{
		{"nothing to say", 0, "", nil, "[ 0]: sw1             OK 0s\n"},
		{"a note", 0, "1 of 2 values missing", nil, "[ 0]: sw1             OK 0s (1 of 2 values missing)\n"},
		{"posted a while ago", 25 * time.Second, "", nil, "[ 0]: sw1             OK 0s (waited 25s)\n"},
		{"both", 25 * time.Second, "2 of 4 values missing", nil, "[ 0]: sw1             OK 0s (2 of 4 values missing, waited 25s)\n"},
		{"a failure", 25 * time.Second, "", NoRequeue(errors.New("no")), "[ 0]: sw1             FAIL 0s: no (requeue: false) (waited 25s)\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logged.Reset()
			d := amqp.Delivery{Acknowledger: &fakeBroker{answers: make(map[uint64]string)}}
			if tc.age > 0 {
				d.Timestamp = time.Now().Add(-tc.age)
			}
			c := make(chan job[testOrder], 1)
			c <- job[testOrder]{order: testOrder{Target: "sw1"}, delivery: d}
			close(c)
			listener(c, "0", func(*testOrder) (string, error) { return tc.note, tc.err })
			if got := logged.String(); got != tc.want {
				t.Errorf("log is %q, want %q", got, tc.want)
			}
		})
	}
}

// docs/API.rst promises a retry between 1 and 10 seconds later.
func TestRequeueDelay(t *testing.T) {
	for range 200 {
		if d := requeueDelay(); d < time.Second || d > 10*time.Second {
			t.Fatalf("a failed order would wait %v, want 1 to 10 seconds", d)
		}
	}
}
