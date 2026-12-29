package messaging

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// declareOrderRounds repeats each case on a fresh registry, so that a walk in map
// order cannot pass by luck.
const declareOrderRounds = 40

// orderRecordingClient records every declare in one sequence, the refused ones
// included, and refuses the names listed in refused.
type orderRecordingClient struct {
	*simpleMockAMQPClient
	refused map[string]bool
	steps   []string
}

func (c *orderRecordingClient) record(step, name string) error {
	c.steps = append(c.steps, step+" "+name)
	if c.refused[name] {
		return errors.New("refused by the broker")
	}
	return nil
}

func (c *orderRecordingClient) DeclareExchange(_ context.Context, exchange *ExchangeDeclaration) error {
	if exchange.Passive {
		return c.record("verify", exchange.Name)
	}
	return c.record("exchange", exchange.Name)
}

func (c *orderRecordingClient) DeclareQueue(_ context.Context, queue *QueueDeclaration) error {
	return c.record("queue", queue.Name)
}

func (c *orderRecordingClient) BindQueue(_ context.Context, binding *BindingDeclaration) error {
	return c.record("bind", binding.Queue)
}

// declareUnsortedTopology declares one topology, registered out of name order, on a fresh
// registry and returns the declares in the order the broker saw them.
func declareUnsortedTopology(t *testing.T, refused map[string]bool) ([]string, error) {
	t.Helper()
	client := &orderRecordingClient{
		simpleMockAMQPClient: &simpleMockAMQPClient{isReady: true},
		refused:              refused,
	}
	registry := NewRegistry(client, &stubLogger{})
	for _, name := range []string{"d.events", "a.events", "c.events"} {
		registry.RegisterExchange(&ExchangeDeclaration{Name: name, Type: ExchangeTypeTopic, Durable: true})
	}
	registry.RegisterExchange(NewExternalExchange("b.partner"))
	for _, name := range []string{"c.queue", "a.queue", "d.queue", "b.queue"} {
		registry.RegisterQueue(&QueueDeclaration{Name: name, Durable: true})
	}
	for _, queue := range []string{"d.queue", "a.queue", "c.queue"} {
		registry.RegisterBinding(&BindingDeclaration{Queue: queue, Exchange: "a.events", RoutingKey: "created"})
	}
	err := registry.DeclareInfrastructure(t.Context())
	return client.steps, err
}

// TestRegistryDeclareInfrastructureFollowsNameOrder pins the startup order: exchanges by name,
// with external ones among the owned, then queues by name, then bindings as registered. A
// refusal ends the declare at the first refused name.
func TestRegistryDeclareInfrastructureFollowsNameOrder(t *testing.T) {
	tests := []struct {
		name      string
		refused   map[string]bool
		wantSteps []string
		wantErr   string
	}{
		{
			name: "every_declaration_accepted",
			wantSteps: []string{
				"exchange a.events", "verify b.partner", "exchange c.events", "exchange d.events",
				"queue a.queue", "queue b.queue", "queue c.queue", "queue d.queue",
				"bind d.queue", "bind a.queue", "bind c.queue",
			},
		},
		{
			name:      "two_exchanges_refused",
			refused:   map[string]bool{"d.events": true, "b.partner": true},
			wantSteps: []string{"exchange a.events", "verify b.partner"},
			wantErr:   "failed to declare exchange b.partner",
		},
		{
			name:    "two_queues_refused",
			refused: map[string]bool{"d.queue": true, "b.queue": true},
			wantSteps: []string{
				"exchange a.events", "verify b.partner", "exchange c.events", "exchange d.events",
				"queue a.queue", "queue b.queue",
			},
			wantErr: "failed to declare queue b.queue",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				for range declareOrderRounds {
					steps, err := declareUnsortedTopology(t, tt.refused)

					assert.Equal(t, tt.wantSteps, steps)
					if tt.wantErr == "" {
						require.NoError(t, err)
						continue
					}
					require.ErrorContains(t, err, tt.wantErr)
				}
			})
		})
	}
}
