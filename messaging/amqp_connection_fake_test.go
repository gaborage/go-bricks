package messaging

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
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

// TestAMQPClientReopensAClosedChannelOnTheSameConnection drives a client from
// dial to ready, closes its channel, and pins that the client opens the next
// channel on the connection it already has.
func TestAMQPClientReopensAClosedChannelOnTheSameConnection(t *testing.T) {
	first, second := &fakeChannel{}, &fakeChannel{}
	conn := newFakeConnection(first, second)
	var dials atomic.Int32
	swapDialFunc(t, func(string) (amqpConnection, error) { dials.Add(1); return conn, nil })

	c := NewAMQPClient(amqpHost, &stubLogger{})
	t.Cleanup(func() { closeAndWaitForReconnect(c) })
	waitClientReady(t, c, 1)

	first.notifyCloseCh <- &amqp.Error{Code: amqp.NotFound, Reason: "NOT_FOUND"}
	waitClientReady(t, c, 2)

	channel, err := c.readyChannel()
	require.NoError(t, err)
	assert.Same(t, second, channel)
	assert.Equal(t, 2, conn.channelsOpened())
	assert.Equal(t, int32(1), dials.Load(), "a channel close must not redial")

	require.NoError(t, c.Close())
	waitSignal(t, c.reconnectDone, "reconnect goroutine to exit")
	assert.Equal(t, 1, conn.closeCount())
}

// TestVendorConnectionChannelErrorYieldsNilInterface compares with == because
// assert.Nil also passes a typed nil, the value the adapter must not return.
func TestVendorConnectionChannelErrorYieldsNilInterface(t *testing.T) {
	conn, err := serveFakeBroker(-1)
	require.NoError(t, err)
	require.NoError(t, conn.Close())

	ch, err := conn.Channel()

	require.ErrorIs(t, err, amqp.ErrClosed)
	if ch != nil {
		t.Fatalf("a failed open must yield a nil interface, got a typed nil %T", ch)
	}
}
