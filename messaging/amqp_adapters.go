package messaging

import (
	"context"
	"sync"

	amqp "github.com/rabbitmq/amqp091-go"
)

// amqpConnection is the connection side of the broker port. It yields the
// port's own amqpChannel, so an in-memory connection can hand the client an
// in-memory channel.
type amqpConnection interface {
	Channel() (amqpChannel, error)
	NotifyClose(c chan *amqp.Error) chan *amqp.Error
	Close() error
}

type amqpChannel interface {
	Confirm(noWait bool) error
	Qos(prefetchCount, prefetchSize int, global bool) error
	PublishWithContext(ctx context.Context, exchange, key string, mandatory, immediate bool, msg amqp.Publishing) error
	Consume(queue, consumer string, autoAck, exclusive, noLocal, noWait bool, args amqp.Table) (<-chan amqp.Delivery, error)
	QueueDeclare(name string, durable, autoDelete, exclusive, noWait bool, args amqp.Table) (amqp.Queue, error)
	ExchangeDeclare(name, kind string, durable, autoDelete, internal, noWait bool, args amqp.Table) error
	// ExchangeDeclarePassive VERIFIES an exchange instead of creating it: the
	// broker answers declare-ok when one of that name exists and 404 NOT_FOUND
	// when it does not, ignoring every other field. It is how an EXTERNAL
	// exchange — one another service owns — is checked (ADR-119).
	ExchangeDeclarePassive(name, kind string, durable, autoDelete, internal, noWait bool, args amqp.Table) error
	QueueBind(name, key, exchange string, noWait bool, args amqp.Table) error
	NotifyClose(c chan *amqp.Error) chan *amqp.Error
	NotifyPublish(confirm chan amqp.Confirmation) chan amqp.Confirmation
	// NotifyReturn registers a basic.return listener; amqp091 drops a return
	// that no listener takes.
	NotifyReturn(c chan amqp.Return) chan amqp.Return
	// GetNextPublishSeqNo returns the DeliveryTag that the broker will assign
	// to the next call to PublishWithContext on this channel. Capturing this
	// BEFORE publish lets us correlate the confirmation that comes back later
	// to the specific publish that issued it, instead of consuming the first
	// confirmation off a shared channel (which cross-contaminates ACKs when
	// multiple publishes are in flight concurrently).
	GetNextPublishSeqNo() uint64
	Close() error
}

// vendorConnection is the production adapter over the amqp091 connection.
type vendorConnection struct{ conn *amqp.Connection }

var (
	_ amqpConnection = vendorConnection{}
	_ amqpChannel    = (*amqp.Channel)(nil)
)

func dialVendorConnection(url string) (amqpConnection, error) {
	conn, err := amqp.Dial(url)
	if err != nil {
		return nil, err
	}
	return vendorConnection{conn: conn}, nil
}

// Channel returns an explicit nil beside an error: a typed nil in an
// amqpChannel would read as an open channel.
func (v vendorConnection) Channel() (amqpChannel, error) {
	ch, err := v.conn.Channel()
	if err != nil {
		return nil, err
	}
	return ch, nil
}

func (v vendorConnection) NotifyClose(c chan *amqp.Error) chan *amqp.Error {
	return v.conn.NotifyClose(c)
}

func (v vendorConnection) Close() error { return v.conn.Close() }

// Pluggable dialer for tests
var (
	amqpDialMu   sync.RWMutex
	amqpDialFunc = dialVendorConnection
)

func setAmqpDialFunc(f func(string) (amqpConnection, error)) {
	amqpDialMu.Lock()
	amqpDialFunc = f
	amqpDialMu.Unlock()
}

func getAmqpDialFunc() func(string) (amqpConnection, error) {
	amqpDialMu.RLock()
	f := amqpDialFunc
	amqpDialMu.RUnlock()
	return f
}
