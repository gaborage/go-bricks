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
// yields the next scripted channel, and fails once the script runs out.
type fakeConnection struct {
	mu       sync.Mutex
	channels []*fakeChannel
	opened   int
	closed   int
}

func newFakeConnection(channels ...*fakeChannel) *fakeConnection {
	return &fakeConnection{channels: channels}
}

func (f *fakeConnection) Channel() (amqpChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.opened == len(f.channels) {
		return nil, errNoScriptedChannel
	}
	ch := f.channels[f.opened]
	f.opened++
	return ch, nil
}

func (f *fakeConnection) NotifyClose(c chan *amqp.Error) chan *amqp.Error { return c }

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
