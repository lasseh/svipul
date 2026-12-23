/*
 * svipul queue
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

/*
Package queue is the RabbitMQ side of svipul: the queue that orders are
posted to and taken from. svipul-addjob posts with it, and a collector takes
orders off it and runs them.

An order that fails is put back on the queue once, after 1 to 10 seconds,
and dropped if it fails again. What is not an order at all is dropped at
once, and so is an order that failed with an error marked by NoRequeue.

When the connection to the broker goes away, the orders that are running
are not acknowledged yet, and the acks for them fail when they are done.
The broker hands them out again, marked as redelivered, if they have not
expired by then. So an order can run twice, and it is dropped if the second
run fails.
*/
package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lasseh/svipul"
	amqp "github.com/rabbitmq/amqp091-go"
)

// Name is the queue the orders are on.
const Name = "svipul"

// reconnectDelay is the wait before a new attempt to reach the broker. It
// is a variable so the tests do not have to wait.
var reconnectDelay = 5 * time.Second

// requeueDelay gives the wait before a failed order goes back on the
// queue. It is a variable so the tests do not have to wait.
var requeueDelay = func() time.Duration {
	delayR := rand.IntN(10)
	return time.Second*1 + time.Second*time.Duration(delayR)
}

// publishTimeout is how long the broker has to take an order. It is a
// variable so the tests do not have to wait.
var publishTimeout = 5 * time.Second

// Queue is a connection to the broker, with the queue declared.
type Queue struct {
	conn     *amqp.Connection
	ch       *amqp.Channel
	closed   chan *amqp.Error // why the broker closed the channel
	returned chan amqp.Return // an order the broker had no queue for
}

// Address gives the host and port of a broker from its URL, for the log. The
// error for a URL we cannot use does not say what is wrong with it: what the
// parser says quotes the URL, and with it the password.
func Address(broker string) (string, error) {
	uri, err := amqp.ParseURI(broker)
	// An @ after the first / ? or # means that the password had one of
	// those in it, and that the host is what came before it.
	_, rest, _ := strings.Cut(broker, "://")
	if i := strings.IndexAny(rest, "/?#"); i >= 0 && strings.Contains(rest[i:], "@") {
		err = errors.New("password not escaped")
	}
	if err != nil {
		return "", errors.New("can't use the broker url: it has to be amqp://user:password@host:port/, " +
			"with / ? # % and space in the user and password as %2F %3F %23 %25 %20")
	}
	return net.JoinHostPort(uri.Host, strconv.Itoa(uri.Port)), nil
}

// Open connects to the broker and declares the queue. Everything that uses
// the queue declares it here, since RabbitMQ refuses a declaration that is
// not the same as the one the queue was made with.
func Open(broker string) (*Queue, error) {
	if _, err := Address(broker); err != nil {
		return nil, err
	}
	conn, err := amqp.Dial(broker)
	if err != nil {
		return nil, fmt.Errorf("can't connect to broker: %w", err)
	}
	ch, err := conn.Channel()
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("can't get channel: %w", err)
	}
	_, err = ch.QueueDeclare(
		Name,  // name
		true,  // durable: RabbitMQ 4.4 refuses a queue that is neither durable nor exclusive
		false, // delete when unused
		false, // exclusive
		false, // no-wait
		nil,   // arguments
	)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("can't declare queue: %w", err)
	}
	// Without this the broker says nothing about an order it refuses.
	if err := ch.Confirm(false); err != nil {
		conn.Close()
		return nil, fmt.Errorf("can't ask for confirms: %w", err)
	}
	return &Queue{
		conn:     conn,
		ch:       ch,
		closed:   ch.NotifyClose(make(chan *amqp.Error, 1)),
		returned: ch.NotifyReturn(make(chan amqp.Return, 1)),
	}, nil
}

// reason is why the broker closed the channel, or nil if it gave none. The
// library reports it before it ends what was waiting for the channel.
func (q *Queue) reason() error {
	select {
	case r := <-q.closed:
		if r != nil {
			return r
		}
	default:
	}
	return nil
}

// Close ends the connection to the broker.
func (q *Queue) Close() {
	q.ch.Close()
	q.conn.Close()
}

// Publish posts one order and waits until the broker has put it on the
// queue. The order is not persistent, and it is gone when ttl has passed
// whether a collector took it or not.
func (q *Queue) Publish(order []byte, ttl time.Duration) error {
	// One timeout per publish: a shared one would end every loop after 5
	// seconds.
	ctx, cancel := context.WithTimeout(context.Background(), publishTimeout)
	defer cancel()
	// The library looks at ctx before it writes and not after, so a write
	// that the broker does not read is ended by closing the connection.
	stalled := time.AfterFunc(publishTimeout, func() { _ = q.conn.CloseDeadline(time.Now()) })
	sent, err := q.ch.PublishWithDeferredConfirmWithContext(ctx,
		"",    // exchange
		Name,  // routing key
		true,  // mandatory: hand it back if the queue is gone
		false, // immediate
		amqp.Publishing{
			ContentType: "text/json",
			Timestamp:   time.Now(), // for the worker's log
			Expiration:  fmt.Sprintf("%d", ttl.Milliseconds()),
			Body:        order,
		})
	stalled.Stop()
	if err != nil {
		return err
	}
	taken, err := sent.WaitContext(ctx)
	if err != nil {
		return fmt.Errorf("no answer from the broker: %w", err)
	}
	if !taken {
		if reason := q.reason(); reason != nil {
			return reason
		}
		return errors.New("the broker did not take the order")
	}
	select {
	case r, ok := <-q.returned:
		if ok { // or the connection was lost after the order was taken
			return fmt.Errorf("the broker returned the order: %s", r.ReplyText)
		}
	default:
	}
	return nil
}

// ErrNoRequeue is in every error that NoRequeue has marked.
var ErrNoRequeue = errors.New("not put back on the queue")

// NoRequeue marks err as the error of an order that a second run would
// not help. The order is dropped when it fails with it.
func NoRequeue(err error) error { return noRequeueError{err} }

type noRequeueError struct{ error }

func (e noRequeueError) Unwrap() error   { return e.error }
func (noRequeueError) Is(err error) bool { return err == ErrNoRequeue }

// job is an order and the delivery it came in, which is what gets acked.
type job[T any] struct {
	order    T
	delivery amqp.Delivery
}

// Serve takes orders off the queue and runs handle for each, with workers
// of them going at a time. T is what an order is decoded into. What handle
// has to say about an order that went well goes in the log. Serve does not
// return: when the broker is lost, or was not there to begin with, it
// tries again every 5 seconds.
func Serve[T any](broker string, workers int, handle func(*T) (note string, err error)) {
	c := make(chan job[T])
	for i := range workers {
		go listener(c, fmt.Sprintf("%d", i), handle)
		time.Sleep(time.Microsecond * 20)
	}
	svipul.Logf("Started %d workers", workers)
	for {
		err := consume(broker, workers, c)
		svipul.Logf("%s. Trying the broker again in %v.", err, reconnectDelay)
		time.Sleep(reconnectDelay)
	}
}

// listener runs the orders that come on c, and acks each one or puts it
// back.
func listener[T any](c <-chan job[T], name string, handle func(*T) (note string, err error)) {
	svipul.Debugf("Starting listener %s...", name)
	for order := range c {
		now := time.Now()
		age := waited(order.delivery.Timestamp, now)
		note, err := handle(&order.order)
		since := time.Since(now).Round(time.Millisecond * 10)
		if err != nil {
			requeue := !order.delivery.Redelivered && !errors.Is(err, ErrNoRequeue)
			svipul.Logf("[%2s]: %-15v FAIL %s: %s (requeue: %v)%s", name, &order.order, since.String(), err, requeue, notes(age))
			if requeue {
				d := requeueDelay()
				svipul.Debugf("Sleeping %v before NACK/requeue", d)
				time.Sleep(d)
			}
			err2 := order.delivery.Nack(false, requeue)
			if err2 != nil {
				svipul.Logf("NAck failed: %s", err2)
			}

		} else {
			svipul.Logf("[%2s]: %-15v OK %s%s", name, &order.order, since.String(), notes(note, age))
			err2 := order.delivery.Ack(false)
			if err2 != nil {
				svipul.Logf("Ack failed: %s", err2)
			}
		}
	}
}

// waited says how long ago an order was posted, for the log: near the TTL,
// the worker is falling behind, and the orders that expired before a
// listener was free leave no trace here. It is blank if the issuer did not
// set the timestamp of the message, which is in whole seconds, and for less
// than a second.
func waited(posted, now time.Time) string {
	age := now.Sub(posted).Truncate(time.Second)
	if posted.IsZero() || age <= 0 {
		return ""
	}
	return fmt.Sprintf("waited %v", age)
}

// notes puts what there is to say about an order in parentheses.
func notes(s ...string) string {
	s = slices.DeleteFunc(s, func(n string) bool { return n == "" })
	if len(s) == 0 {
		return ""
	}
	return " (" + strings.Join(s, ", ") + ")"
}

// consume connects to the broker and hands orders to c until the connection
// is lost or cannot be set up. It always returns an error.
//
// amqp091's own Recovery is not used: it keeps the Channel, so an ack for an
// order taken before the loss would reach the new channel with a delivery tag
// that channel never issued.
func consume[T any](broker string, workers int, c chan<- job[T]) error {
	q, err := Open(broker)
	if err != nil {
		return err
	}
	defer q.Close()
	err = q.ch.Qos(workers+1, 0, false)
	if err != nil {
		return fmt.Errorf("can't set qos: %w", err)
	}

	msgs, err := q.ch.Consume(
		Name,  // queue
		"",    // consumer
		false, // auto-ack
		false, // exclusive
		false, // no-local
		false, // no-wait
		nil,   // args
	)
	if err != nil {
		return fmt.Errorf("can't register consumer: %w", err)
	}
	svipul.Logf("Listening for orders")
	feed(msgs, c)
	// There is none when only the consumer was cancelled, as when the queue
	// is deleted.
	if reason := q.reason(); reason != nil {
		return fmt.Errorf("lost the broker: %w", reason)
	}
	return errors.New("lost the broker: no more orders from the queue")
}

// feed decodes what comes on msgs and hands it to c, until msgs is closed.
// What does not decode is rejected, and does not go back on the queue.
func feed[T any](msgs <-chan amqp.Delivery, c chan<- job[T]) {
	for d := range msgs {
		order := job[T]{delivery: d}
		err := json.Unmarshal(d.Body, &order.order)
		if err != nil {
			svipul.Logf("order json unmarshal: %s", err)
			if err2 := d.Reject(false); err2 != nil {
				svipul.Logf("Reject failed: %s", err2)
			}
			continue
		}
		c <- order
	}
}
