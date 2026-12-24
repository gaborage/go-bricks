package messaging

import (
	"errors"
	"sync"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/require"
)

var errNoScriptedChannel = errors.New("fake connection: no channel left in the script")

// fakeConnection is the in-memory adapter of the broker port: each Channel call
// yields the script's channel for that open, counted from zero, and fails once
// the script answers nil.
type fakeConnection struct {
	mu          sync.Mutex
	script      func(n int) *fakeChannel
	opened      int
	closed      int
	notifyClose chan *amqp.Error
}

func newFakeConnection(channels ...*fakeChannel) *fakeConnection {
	return &fakeConnection{script: func(n int) *fakeChannel {
		if n >= len(channels) {
			return nil
		}
		return channels[n]
	}}
}

func (f *fakeConnection) Channel() (amqpChannel, error) {
	// Outside the lock: a script may close the client, which closes f.
	ch := f.script(f.channelsOpened())
	if ch == nil {
		return nil, errNoScriptedChannel
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened++
	return ch, nil
}

func (f *fakeConnection) NotifyClose(c chan *amqp.Error) chan *amqp.Error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notifyClose = c
	return c
}

// closeFromBroker reports a connection close to the client.
func (f *fakeConnection) closeFromBroker() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notifyClose <- &amqp.Error{Code: amqp.ConnectionForced, Reason: "CONNECTION_FORCED"}
}

func (f *fakeConnection) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed++
	return nil
}

func (f *fakeConnection) channelsOpened() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opened
}

func (f *fakeConnection) closeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

// waitClientReady waits until the client is ready on the given generation.
func waitClientReady(t *testing.T, c *AMQPClientImpl, generation uint64) {
	t.Helper()
	require.Eventually(t, func() bool {
		gen, ready := c.channelGeneration()
		return ready && gen == generation
	}, closeReturnTimeout, time.Millisecond, "client never became ready on generation %d", generation)
}
